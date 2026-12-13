package collab

import (
	"crypto/rand"
	"encoding/binary"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/reearth/ygo/crdt"
)

const ytextRootName = "md"

// CRDTDocument wraps a pure-Go ygo CRDT document synchronized over encrypted Yjs updates.
type CRDTDocument struct {
	mu       sync.Mutex
	doc      *crdt.Doc
	text     *crdt.YText
	rawMD    string // exact Y.Text, distinct from the repaired editor representation
	lastMD   string
	pending  [][]byte
	revision uint64 // includes CRDT-only changes such as tombstones
}

const maxYjsClientIDMask = uint64(0x0000FFFFFFFFFFFF) // keep strictly within Yjs 53-bit varuint safe range

func randomCRDTClientID() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return (binary.BigEndian.Uint64(b[:]) & maxYjsClientIDMask) | 1
}

// NewCRDTDocument creates a fresh CRDT document initialized with optional Markdown text.
func NewCRDTDocument(clientID uint64, initialMD string) *CRDTDocument {
	clientID &= maxYjsClientIDMask
	if clientID == 0 {
		clientID = randomCRDTClientID()
	}
	d := &CRDTDocument{revision: 1}
	d.bind(crdt.New(crdt.WithClientID(crdt.ClientID(clientID)), crdt.WithGC(true)))
	if initialMD != "" {
		d.doc.Transact(func(tx *crdt.Transaction) {
			d.text.Insert(tx, 0, initialMD, nil)
		}, "init")
		d.rawMD, d.lastMD = initialMD, initialMD
	}
	return d
}

func (d *CRDTDocument) bind(doc *crdt.Doc) {
	d.doc, d.text = doc, doc.GetText(ytextRootName)
	doc.OnUpdate(func(u []byte, origin any) {
		if origin == "local" || origin == "merge-disk" {
			cp := make([]byte, len(u))
			copy(cp, u)
			d.pending = append(d.pending, cp)
		}
	})
}

// Markdown returns the current CRDT Markdown string.
func (d *CRDTDocument) Markdown() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rawMD
}

// SetBaseSyncedMD records the last text synchronized with the editor model
// without rewriting the CRDT (prevents normalization ping-pong loops).
func (d *CRDTDocument) SetBaseSyncedMD(md string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastMD = md
}

// StateVector returns encoded Yjs state vector bytes (clocks only, zero content).
func (d *CRDTDocument) StateVector() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return crdt.EncodeStateVectorV1(d.doc)
}

// EncodeStateAsUpdate returns the full Yjs state update (or diff against remoteSV).
func (d *CRDTDocument) EncodeStateAsUpdate(remoteSV []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(remoteSV) > 0 {
		sv, err := crdt.DecodeStateVectorV1(remoteSV)
		if err == nil {
			return crdt.EncodeStateAsUpdateV1(d.doc, sv), nil
		}
	}
	return crdt.EncodeStateAsUpdateV1(d.doc, nil), nil
}

// SnapshotState encodes the full Yjs doc binary snapshot (for disk fork merges & caching).
func (d *CRDTDocument) SnapshotState() []byte {
	snap, _ := d.snapshotSince(0)
	return snap
}

// Compare and encode under the same lock. Identical Markdown is not enough
// to tell whether a peer has integrated a deletion or other metadata.
func (d *CRDTDocument) snapshotSince(rev uint64) ([]byte, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if rev != 0 && d.revision == rev {
		return nil, rev
	}
	return crdt.EncodeStateAsUpdateV1(d.doc, nil), d.revision
}

// LoadSnapshot applies a stored snapshot into this document with "init" origin (no outgoing echo).
func (d *CRDTDocument) LoadSnapshot(snap []byte) error {
	if len(snap) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.stageUpdatesLocked([][]byte{snap}); err != nil {
		return err
	}
	d.revision++
	d.rawMD = d.text.ToString()
	d.lastMD = d.rawMD
	return nil
}

// CommitLocalMarkdown diffs nextMD against the current CRDT text and produces
// the incremental Yjs update bytes if anything changed.
func (d *CRDTDocument) CommitLocalMarkdown(nextMD string) ([]byte, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cur := d.rawMD
	// Use lastMD only to avoid spurious commits when editor normalizes cleanly;
	// actual CRDT edits always diff against cur so positions stay exact.
	if nextMD == d.lastMD || nextMD == cur {
		d.lastMD = nextMD
		return nil, false
	}
	pos, del, ins := DiffUTF16(cur, nextMD)
	if del == 0 && ins == "" {
		d.lastMD = cur
		return nil, false
	}
	d.pending = nil
	d.revision++
	d.doc.Transact(func(tx *crdt.Transaction) {
		if del > 0 {
			d.text.Delete(tx, pos, del)
		}
		if ins != "" {
			d.text.Insert(tx, pos, strings.Clone(ins), nil)
		}
	}, "local")
	d.rawMD = d.text.ToString()
	d.lastMD = d.rawMD
	if len(d.pending) == 0 {
		return nil, false
	}
	if len(d.pending) == 1 {
		u := d.pending[0]
		d.pending = nil
		return u, true
	}
	merged, err := crdt.MergeUpdatesV1(d.pending...)
	d.pending = nil
	if err != nil {
		return crdt.EncodeStateAsUpdateV1(d.doc, nil), true
	}
	return merged, true
}

// ApplyRemoteUpdate integrates a decrypted Yjs V1 update from another peer.
// Returns the updated Markdown string and whether the rendered text actually changed.
func (d *CRDTDocument) ApplyRemoteUpdate(update []byte) (md string, changed bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(update) == 0 {
		return d.rawMD, false, nil
	}
	d.revision++
	if err := crdt.ApplyUpdateV1(d.doc, update, "remote"); err != nil {
		before := d.rawMD
		d.rawMD = d.text.ToString()
		return before, false, err
	}
	return d.remoteTextLocked()
}

// A failed update may already have integrated some items. Build the join
// state separately, including local tombstones and offline edits. Only
// replace the document and its update listener after the whole log succeeds.
func (d *CRDTDocument) stageUpdatesLocked(updates [][]byte) error {
	next := crdt.New(crdt.WithClientID(d.doc.ClientID()), crdt.WithGC(true))
	next.GetText(ytextRootName)
	if d.revision > 1 || d.rawMD != "" {
		local := crdt.EncodeStateAsUpdateV1(d.doc, nil)
		if err := crdt.ApplyUpdateV1(next, local, "init"); err != nil {
			return err
		}
	}
	for _, update := range updates {
		if len(update) != 0 {
			if err := crdt.ApplyUpdateV1(next, update, "remote"); err != nil {
				return err
			}
		}
	}
	d.bind(next)
	return nil
}

// A joining peer only observes the final document. Merge the update log
// before materializing and repairing Markdown once. If a log cannot be
// merged, let the decoder process it in the original order.
func (d *CRDTDocument) applyRemoteUpdates(updates [][]byte) (string, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(updates) == 0 {
		return d.rawMD, false, nil
	}
	if len(updates) > 2 {
		if merged, err := crdt.MergeUpdatesV1(updates...); err == nil {
			updates = [][]byte{merged}
		}
	}
	if err := d.stageUpdatesLocked(updates); err != nil {
		return d.rawMD, false, err
	}
	d.revision++
	return d.remoteTextLocked()
}

func (d *CRDTDocument) remoteTextLocked() (string, bool, error) {
	before := d.rawMD
	d.rawMD = d.text.ToString()
	if d.rawMD == before {
		return before, false, nil
	}
	d.lastMD = RepairConcurrentMarkdown(d.rawMD)
	return d.lastMD, true, nil
}

// ForkAndMergeDisk merges an external on-disk Markdown edit (originating from baseStateSnap -> diskMD)
// into the active collaborative CRDT document without discarding remote peers' edits.
func (d *CRDTDocument) ForkAndMergeDisk(baseStateSnap []byte, diskMD string) (mergedMD string, outgoingUpdate []byte, changed bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var baseDoc *crdt.Doc
	var baseText *crdt.YText
	forkID := randomCRDTClientID()
	baseDoc = crdt.New(crdt.WithClientID(crdt.ClientID(forkID)), crdt.WithGC(true))
	baseText = baseDoc.GetText(ytextRootName)

	if len(baseStateSnap) > 0 {
		if err := crdt.ApplyUpdateV1(baseDoc, baseStateSnap, "fork-init"); err != nil {
			return "", nil, false, err
		}
	} else {
		// Fall back to current snapshot if caller didn't capture S0
		snap := crdt.EncodeStateAsUpdateV1(d.doc, nil)
		_ = crdt.ApplyUpdateV1(baseDoc, snap, "fork-init")
	}

	baseStr := baseText.ToString()
	if baseStr == diskMD {
		return d.rawMD, nil, false, nil
	}
	pos, del, ins := DiffUTF16(baseStr, diskMD)
	baseDoc.Transact(func(tx *crdt.Transaction) {
		if del > 0 {
			baseText.Delete(tx, pos, del)
		}
		if ins != "" {
			baseText.Insert(tx, pos, strings.Clone(ins), nil)
		}
	}, "disk")

	svBefore := crdt.EncodeStateVectorV1(d.doc)
	beforeLive := d.rawMD
	forkState := crdt.EncodeStateAsUpdateV1(baseDoc, nil)
	d.revision++
	err = crdt.ApplyUpdateV1(d.doc, forkState, "remote")
	d.rawMD = d.text.ToString()
	if err != nil {
		return beforeLive, nil, false, err
	}
	afterLive := d.rawMD
	sv, err := crdt.DecodeStateVectorV1(svBefore)
	if err != nil {
		outgoingUpdate = crdt.EncodeStateAsUpdateV1(d.doc, nil)
	} else {
		outgoingUpdate = crdt.EncodeStateAsUpdateV1(d.doc, sv)
	}
	d.lastMD = afterLive
	return afterLive, outgoingUpdate, afterLive != beforeLive || len(outgoingUpdate) > 0, nil
}

// EncodeRelativeCursor encodes a UTF-16 offset into Yjs RelativePosition bytes.
func (d *CRDTDocument) EncodeRelativeCursor(u16Offset int) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := d.text.Len()
	if u16Offset < 0 {
		u16Offset = 0
	}
	if u16Offset > n {
		u16Offset = n
	}
	assoc := 0
	if u16Offset == n {
		assoc = -1
	}
	rp := crdt.CreateRelativePositionFromIndex(d.text, u16Offset, assoc)
	return crdt.EncodeRelativePosition(rp)
}

// ResolveRelativeCursor decodes a peer's RelativePosition back to a current UTF-16 offset.
func (d *CRDTDocument) ResolveRelativeCursor(encoded []byte) (int, bool) {
	if len(encoded) == 0 {
		return 0, false
	}
	rp, err := crdt.DecodeRelativePosition(encoded)
	if err != nil {
		return 0, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	abs, ok := crdt.ToAbsolutePosition(d.doc, rp)
	if !ok {
		return 0, false
	}
	return abs.Index, true
}

// DiffUTF16 computes the single contiguous common-prefix/common-suffix diff between a and b
// returning UTF-16 start offset, deleted UTF-16 code units, and inserted UTF-8 string.
func DiffUTF16(a, b string) (pos, del int, ins string) {
	if a == b {
		return 0, 0, ""
	}
	// Compare bytes, then round each end out to a complete code point.
	// A UTF-16 offset counts supplementary runes twice. No UTF-32 copies
	// of either document are needed for a one-character edit.
	p := 0
	const stride = 64
	for p+stride <= min(len(a), len(b)) && a[p:p+stride] == b[p:p+stride] {
		p += stride
	}
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	for p > 0 && p < len(a) && !utf8.RuneStart(a[p]) {
		p--
	}
	i, j := len(a), len(b)
	for i-p >= stride && j-p >= stride && a[i-stride:i] == b[j-stride:j] {
		i -= stride
		j -= stride
	}
	for i > p && j > p && a[i-1] == b[j-1] {
		i--
		j--
	}
	for i < len(a) && !utf8.RuneStart(a[i]) {
		i++
		j++
	}
	ins = b[p:j]
	if !utf8.ValidString(ins) {
		ins = string([]rune(ins))
	}
	return UTF16Len(a[:p]), UTF16Len(a[p:i]), ins
}

func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func UTF16LenRunes(r []rune) int {
	n := 0
	for _, ch := range r {
		if ch > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// RepairConcurrentMarkdown repairs benign concurrent formatting boundary splits
// (such as concurrent bold edits leaving dangling unmatched `**` outside code blocks).
func RepairConcurrentMarkdown(src string) string {
	if !strings.Contains(src, "*") {
		return src
	}
	var out strings.Builder
	inFence := false
	start, copied := 0, 0
	for line := range strings.SplitSeq(src, "\n") {
		end := start + len(line)
		start = end + 1
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || !unbalancedBold(line) {
			continue
		}
		if copied == 0 {
			out.Grow(len(src) + 16)
		}
		out.WriteString(src[copied:end])
		out.WriteString("**")
		copied = end
	}
	if copied == 0 {
		return src
	}
	out.WriteString(src[copied:])
	return out.String()
}

// Count non-overlapping pairs as if backtick spans had been removed.
func unbalancedBold(line string) bool {
	i := strings.IndexByte(line, '*')
	if i < 0 {
		return false
	}
	if !strings.Contains(line, "`") {
		return strings.Count(line[i:], "**")%2 != 0
	}
	odd, star, code := false, false, false
	for i := range len(line) {
		if line[i] == '`' {
			code = !code
		} else if !code {
			if line[i] == '*' && star {
				odd = !odd
				star = false
			} else {
				star = line[i] == '*'
			}
		}
	}
	return odd
}
