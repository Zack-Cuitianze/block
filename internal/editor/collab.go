package editor

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"block/internal/blockview"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// CollabPeerOverlay describes one remote collaborator's live cursor/selection in canonical Markdown UTF-16 coordinates.
type CollabPeerOverlay struct {
	ClientID string
	Name     string
	ColorHex string
	Target   string
	Anchor   int
	Head     int
	ReadOnly bool
	LastSeen time.Time
}

type collabSessionState struct {
	readOnly bool
	peers    []CollabPeerOverlay
	mapped   []collabMappedPeer
	mapRev   uint64
	cursor   collabCursor
	docRev   uint64
	mdCache  string
	blkSpans []collabBlockSpan
}

type collabMappedPeer struct {
	peer         CollabPeerOverlay
	anchor, head Position
}

type collabCursor struct {
	rev                uint64
	focus              int
	anchor, head       Position
	anchorU16, headU16 int
	indexBlock         int
	steps              []collabRuneStep
}

type collabBlockSpan struct {
	u16Start int
	through  int
	mdText   string
	plain    string
}

var (
	collabMu       sync.RWMutex
	collabSessions = make(map[*Session]*collabSessionState)
)

func getCollabState(s *Session, create bool) *collabSessionState {
	if s == nil {
		return nil
	}
	collabMu.Lock()
	defer collabMu.Unlock()
	st, ok := collabSessions[s]
	if !ok && create {
		st = &collabSessionState{}
		collabSessions[s] = st
	}
	return st
}

// ClearCollabState releases any collaboration overlay state attached to s.
func (s *Session) ClearCollabState() {
	if s == nil {
		return
	}
	s.sharedBlocks = nil
	s.blockViews = blockPreviewState{}
	collabMu.Lock()
	delete(collabSessions, s)
	collabMu.Unlock()
}

// SetCollabReadOnly marks the editor session as read-only under a view-only invite.
func (s *Session) SetCollabReadOnly(readOnly bool) {
	if s == nil {
		return
	}
	st := getCollabState(s, readOnly)
	if st == nil {
		return
	}
	collabMu.Lock()
	st.readOnly = readOnly
	collabMu.Unlock()
}

// IsCollabReadOnly reports whether this session is locked by a view-only collaboration role.
func (s *Session) IsCollabReadOnly() bool {
	if s == nil {
		return false
	}
	collabMu.RLock()
	st := collabSessions[s]
	ro := st != nil && st.readOnly
	collabMu.RUnlock()
	return ro
}

// SetCollabPeers updates active remote peer cursors/selections shown inside the editor.
func (s *Session) SetCollabPeers(peers []CollabPeerOverlay) {
	if s == nil {
		return
	}
	st := getCollabState(s, len(peers) > 0)
	if st == nil {
		return
	}
	cp := make([]CollabPeerOverlay, len(peers))
	copy(cp, peers)
	collabMu.Lock()
	st.peers = cp
	st.mapped = nil
	collabMu.Unlock()
}

// CollabCursorUTF16 maps the local editor caret and selection into canonical Markdown UTF-16 offsets.
func (s *Session) CollabCursorUTF16() (anchor, head int, ok bool) {
	if s == nil || s.doc == nil || len(s.doc.Blocks) == 0 {
		return 0, 0, false
	}
	selected := s.hasNonEmptySelection()
	if !selected && (s.focusedBlock < 0 || s.focusedBlock >= len(s.doc.Blocks)) {
		return 0, 0, false
	}
	rev := s.DocRev()
	var last collabCursor
	collabMu.RLock()
	if st := collabSessions[s]; st != nil {
		last = st.cursor
		if last.rev != 0 && last.rev == rev && last.focus == s.focusedBlock && last.anchor == s.selAnchor && last.head == s.selHead {
			collabMu.RUnlock()
			return last.anchorU16, last.headU16, true
		}
	}
	collabMu.RUnlock()
	spans := s.collabBlockSpans()
	active := s.focusedBlock
	if selected {
		active = s.selHead.Block
	}
	var steps []collabRuneStep
	if last.rev == rev && last.indexBlock == active {
		steps = last.steps
	}
	mapPos := func(pos Position) int {
		idx := clampInt(pos.Block, 0, len(s.doc.Blocks)-1)
		if idx < 0 || idx >= len(spans) {
			return 0
		}
		sp := spans[idx]
		// An image without alt text and a divider have no text offsets. Use the
		// source boundaries so a drag across them survives the round trip.
		if s.hasMultiBlockSelection() && (s.collabAtomicBlock(idx) || s.doc.Blocks[idx].Kind == model.BlockTable) {
			if pos.Offset > 0 || (s.blockSelectionLen(idx) == 0 && idx == max(s.selAnchor.Block, s.selHead.Block)) {
				return sp.u16Start + utf16Len(strings.TrimRight(sp.mdText, "\r\n"))
			}
			return sp.u16Start
		}
		// Build checkpoints only on repeated movement in the same long
		// block. A new keystroke has a new revision and pays no setup cost.
		if idx == active && last.rev == rev && last.indexBlock == idx && len(sp.plain) >= 4096 && pos.Offset >= collabRuneStride {
			if steps == nil {
				steps = collabRuneSteps(sp.mdText, sp.plain)
			}
			i := min(pos.Offset/collabRuneStride, len(steps)-1)
			return sp.u16Start + steps[i].advance(sp.mdText, sp.plain, pos.Offset-i*collabRuneStride).units
		}
		return sp.u16Start + collabPlainRuneToMDU16(sp.mdText, sp.plain, pos.Offset)
	}
	if selected {
		anchor, head = mapPos(s.selAnchor), mapPos(s.selHead)
	} else {
		head = mapPos(Position{Block: s.focusedBlock, Offset: s.selHead.Offset})
		anchor = head
	}
	collabMu.Lock()
	if st := collabSessions[s]; st != nil {
		st.cursor = collabCursor{
			rev: rev, focus: s.focusedBlock, anchor: s.selAnchor, head: s.selHead,
			anchorU16: anchor, headU16: head, indexBlock: active, steps: steps,
		}
	}
	collabMu.Unlock()
	return anchor, head, true
}

// CollabSelectionInfo anchors nested objects to Markdown, independent of zoom and layout.
func (s *Session) CollabSelectionInfo() (blockIdx, focusOff, anchorIdx, anchorOff, u16Head, u16Anchor int, target string) {
	if s != nil && s.doc != nil && s.lightbox.Open {
		entries := s.collectDocMedia()
		if i := s.lightbox.Index; i >= 0 && i < len(entries) {
			entry := entries[i]
			idx := entry.blockIdx
			if idx >= 0 && idx < len(s.doc.Blocks) && s.doc.Blocks[idx].ID == entry.blockID {
				pos := s.collabBlockSpans()[idx].u16Start
				target := "block"
				if s.doc.Blocks[idx].Kind != model.BlockImage {
					target = "image:" + blockview.AssetKey(entry.src)
				}
				return idx, 0, idx, 0, pos, pos, target
			}
		}
	}
	if s != nil && s.inlineTitleWasFocused && s.canShowInlineTitle() {
		return 0, 0, 0, 0, 0, 0, fmt.Sprintf("title:%d:%d", s.inlineTitleSelStart, s.inlineTitleSelEnd)
	}
	if s != nil && s.doc != nil {
		// Grips keep the previous text focus while their menu is open.
		if s.tableMenuBlock != 0 {
			if idx := s.blockIndexByID(s.tableMenuBlock); idx >= 0 {
				if target := s.collabTableTarget(idx); target != "" {
					pos := s.collabBlockSpans()[idx].u16Start
					return idx, 0, idx, 0, pos, pos, target
				}
			}
		}
		idx := s.focusedBlock
		if s.hasNonEmptySelection() && s.selAnchor.Block == s.selHead.Block {
			idx = s.selHead.Block
		}
		if idx >= 0 && idx < len(s.doc.Blocks) && !s.hasMultiBlockSelection() {
			target = s.collabMindMapTarget(idx)
			if target == "" {
				target = s.collabTableTarget(idx)
			}
			if target == "" {
				target = s.collabObjectTarget(idx)
			}
			if target != "" {
				pos := s.collabBlockSpans()[idx].u16Start
				return idx, 0, idx, 0, pos, pos, target
			}
		}
	}
	u16A, u16H, ok := s.CollabCursorUTF16()
	if !ok {
		return 0, 0, 0, 0, -1, -1, ""
	}
	return s.focusedBlock, s.selHead.Offset, s.selAnchor.Block, s.selAnchor.Offset, u16H, u16A, ""
}

func (s *Session) markCollabInlineImage(box ui.Element, peers []CollabPeerOverlay, src string, pal theme.Palette) {
	if len(peers) == 0 {
		return
	}
	target := "image:" + blockview.AssetKey(src)
	for _, peer := range peers {
		if peer.Target == target {
			box.Border(theme.Space2, theme.CollabColor(peer.ColorHex, pal))
			return
		}
	}
}

func (s *Session) collabAtomicBlock(idx int) bool {
	switch s.doc.Blocks[idx].Kind {
	case model.BlockImage, model.BlockDivider:
		return true
	case model.BlockCode:
		return s.isPreviewOnlyCodeBlock(idx)
	}
	return false
}

func (s *Session) collabTargetPeers(idx int) []CollabPeerOverlay {
	peers := s.collabPeersSnapshot()
	if idx < 0 || len(peers) == 0 || s.doc == nil || idx >= len(s.doc.Blocks) {
		return nil
	}
	sp := s.collabBlockSpans()[idx]
	var out []CollabPeerOverlay
	for _, peer := range peers {
		if peer.Target == "" {
			lo, hi := min(peer.Anchor, peer.Head), max(peer.Anchor, peer.Head)
			if lo > sp.u16Start || hi <= sp.u16Start {
				continue
			}
			switch {
			case s.doc.Blocks[idx].Kind == model.BlockTable:
				peer.Target = "table:all"
			case s.collabAtomicBlock(idx):
				peer.Target = "block"
			default:
				continue
			}
		} else if peer.Head != sp.u16Start {
			continue
		}
		out = append(out, peer)
	}
	return out
}

// ApplyCollabRemoteDoc applies merged remote collaboration content without pushing onto the local undo stack.
// Existing undo/redo snapshots are rebased so Cmd+Z only reverts local edits while preserving remote changes.
func (s *Session) ApplyCollabRemoteDoc(doc *model.Doc, diskMarkdown string) {
	if s == nil || doc == nil {
		return
	}
	s.flushAnnotationEdit()
	s.persistAnnotations()
	s.rememberFolds()

	doc = normalizeDoc(doc)
	oldBlocks := s.doc.Blocks
	newOf := matchExternalBlocks(oldBlocks, doc.Blocks)
	focusKept := s.focusedBlock >= 0 && s.focusedBlock < len(newOf) && newOf[s.focusedBlock] >= 0
	focus := mapExternalIndex(s.focusedBlock, newOf, len(doc.Blocks))
	anchor := mapExternalPos(s.selAnchor, oldBlocks, doc.Blocks, newOf)
	head := mapExternalPos(s.selHead, oldBlocks, doc.Blocks, newOf)

	rebasedUndo := rebaseHistory(s.undoStack, s.doc, doc, newOf)
	rebasedRedo := rebaseHistory(s.redoStack, s.doc, doc, newOf)

	s.doc = doc
	s.focusedBlock = focus
	s.selAnchor, s.selHead = anchor, head
	if s.tableActiveBlock != 0 && s.blockIndexByIDFresh(s.tableActiveBlock) < 0 {
		s.tableActiveBlock = 0
	}
	if s.tableTextSelBlock != 0 && s.blockIndexByIDFresh(s.tableTextSelBlock) < 0 {
		s.tableTextSelBlock = 0
	}
	s.selAnchor, s.selHead = s.clampPos(s.selAnchor), s.clampPos(s.selHead)
	if s.focusedBlock < 0 {
		s.selAnchor, s.selHead = Position{}, Position{}
	}

	s.restoreFolds()
	clear(s.foldTails)
	clear(s.blockIdxCache)
	s.blockIdxRev = 0
	s.trailingPlus = false
	s.virtReady = false
	s.resetBlockDrag()
	s.firstLineDeleteArmed = false
	s.clearAutoConvertState()
	s.postEditCodeEdge = appUi.RichCodeEdgeNone

	s.annotations = nil
	s.annotLoadedPath = ""
	s.activeAnnotID = ""
	s.hoveredAnnotID = ""
	s.editingAnnotID = ""
	s.editingAnnotText = ""
	s.editingFocusPending = false
	s.ensureAnnotationsLoaded()

	s.undoStack = rebasedUndo
	s.redoStack = rebasedRedo
	s.bumpDocRev()
	s.publishSharedLayouts()
	if diskMarkdown != "" {
		s.savedMarkdown = diskMarkdown
		s.setDirty(s.Markdown() != diskMarkdown)
	} else {
		s.setDirty(true)
	}
	if s.focusedBlock >= 0 {
		s.multiSelFocusPending = s.needsDetachedSelectionFocus()
		s.selSyncPending = !s.multiSelFocusPending
		if !focusKept && !s.multiSelFocusPending {
			s.focusPending = true
			s.focusPreventScroll = true
		}
	}
	if s.findOpen {
		s.recomputeFind(false)
	}
}

// A local edit may return to exactly the content a peer replaced or
// deleted (A → Ax → A). Once an intermediate Ax has been preserved as a
// local insertion, reusing its index for the original A would resurrect it.
// For cell patches only the changed cell is available. Recheck the whole
// table if the cell could bring it back to the pre-merge state.
func (edit *textUndo) mayRestoreRemoteBase(before *model.Block) bool {
	if before == nil {
		return false
	}
	key := edit.cell
	if key.BlockID == 0 {
		return sameExternalBlock(&edit.block, before)
	}
	t := before.Table
	return t != nil && key.Row < len(t.Rows) && key.Col < len(t.Rows[key.Row]) && slices.Equal(edit.cellSpans, t.Rows[key.Row][key.Col].Spans)
}

// Rebase newest first. A text edit is relative to the next state, so an
// unchanged block only needs a new index. A structural edit or a conflict
// establishes a new base for the older records.
func rebaseHistory(stack []undoSnapshot, prevDoc, newDoc *model.Doc, prevToNew []int) []undoSnapshot {
	out := make([]undoSnapshot, len(stack))
	base, current, at := prevDoc, newDoc, len(stack)
	mapping := prevToNew
	var conflicts map[model.BlockID]*model.Block
	for i := len(stack) - 1; i >= 0; i-- {
		snap := stack[i]
		if snap.text != nil {
			edit := *snap.text
			if j := mapping[edit.index]; j >= 0 && !edit.mayRestoreRemoteBase(conflicts[edit.block.ID]) {
				edit.index, edit.block.ID = j, current.Blocks[j].ID
				if edit.cell.BlockID != 0 {
					edit.cell.BlockID = edit.block.ID
				}
				edit.cleanRaw, edit.cleanVerified = "", false
				edit.trailingLine = current.TrailingLine
				snap.text = &edit
				remapSnapshot(&snap, base.Blocks, current.Blocks, mapping)
				out[i] = snap
				continue
			}
			// Only materialize the intervening edits when a peer also
			// changed this block. Do not mutate a saved undo document.
			doc := *base
			doc.Blocks = slices.Clone(base.Blocks)
			for k := at - 1; k >= i; k-- {
				stack[k].text.apply(&doc)
			}
			snap.text, snap.Doc = nil, &doc
		}
		if i > 0 && conflicts == nil {
			// A full rebase can create new matches for locally modified blocks.
			// The common path of unrelated edits never needs this map.
			conflicts = make(map[model.BlockID]*model.Block)
			for p, j := range prevToNew {
				if j < 0 {
					b := &prevDoc.Blocks[p]
					conflicts[b.ID] = b
				}
			}
		}
		base, at = snap.Doc, i
		current, mapping = rebaseSnapshotForRemote(base, prevDoc, newDoc, prevToNew)
		snap.Doc = current
		remapSnapshot(&snap, base.Blocks, current.Blocks, mapping)
		out[i] = snap
	}
	return out
}

func remapSnapshot(snap *undoSnapshot, before, after []model.Block, mapping []int) {
	snap.FocusIdx = mapExternalIndex(snap.FocusIdx, mapping, len(after))
	snap.Anchor = mapExternalPos(snap.Anchor, before, after, mapping)
	snap.Head = mapExternalPos(snap.Head, before, after, mapping)
}

func rebaseSnapshotForRemote(snapshot, prevDoc, newDoc *model.Doc, prevToNew []int) (*model.Doc, []int) {
	snapToPrev := matchExternalBlocksPreserveIDs(snapshot.Blocks, prevDoc.Blocks)
	// A block present in both the local and remote document may be the
	// result of a local insertion or replacement. Only carry it over if
	// it was also present in the snapshot being restored.
	fromPrev := make([]bool, len(newDoc.Blocks))
	for _, j := range prevToNew {
		if j >= 0 {
			fromPrev[j] = true
		}
	}
	blocks := make([]model.Block, 0, max(len(snapshot.Blocks), len(newDoc.Blocks)))
	cursor := 0
	appendRemote := func(end int) {
		for ; cursor < end; cursor++ {
			if !fromPrev[cursor] {
				blocks = append(blocks, newDoc.Blocks[cursor].Clone())
			}
		}
	}
	nextAnchor := 0
	for i, p := range snapToPrev {
		switch {
		case p < 0:
			snapToPrev[i] = len(blocks)
			blocks = append(blocks, snapshot.Blocks[i].Clone())
		case prevToNew[p] >= 0:
			j := prevToNew[p]
			appendRemote(j)
			snapToPrev[i] = len(blocks)
			blocks = append(blocks, newDoc.Blocks[j].Clone())
			cursor = j + 1
		default:
			// The peer changed or deleted this block. Consume its replacement
			// up to the next unchanged block, at most once per changed run.
			nextAnchor = max(nextAnchor, p+1)
			for nextAnchor < len(prevToNew) && prevToNew[nextAnchor] < 0 {
				nextAnchor++
			}
			end := len(newDoc.Blocks)
			if nextAnchor < len(prevToNew) {
				end = prevToNew[nextAnchor]
			}
			appendRemote(end)
			snapToPrev[i] = -1
		}
	}
	appendRemote(len(newDoc.Blocks))
	if len(blocks) == 0 {
		blocks = append(blocks, model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph})
	}
	return &model.Doc{Blocks: blocks, TrailingLine: newDoc.TrailingLine}, snapToPrev
}

func (s *Session) collabPeersSnapshot() []CollabPeerOverlay {
	if s == nil {
		return nil
	}
	collabMu.RLock()
	st := collabSessions[s]
	if st == nil || len(st.peers) == 0 {
		collabMu.RUnlock()
		return nil
	}
	// SetCollabPeers replaces the immutable slice on each update.
	out := st.peers
	collabMu.RUnlock()
	return out
}

// Resolve each remote endpoint once per document and peer update. Both
// visible paragraph bands and remote caret overlays use this immutable slice.
func (s *Session) collabMappedPeers() []collabMappedPeer {
	rev := s.DocRev()
	collabMu.RLock()
	st := collabSessions[s]
	if st == nil || len(st.peers) == 0 {
		collabMu.RUnlock()
		return nil
	}
	if st.mapRev == rev && st.mapped != nil {
		out := st.mapped
		collabMu.RUnlock()
		return out
	}
	peers := st.peers
	collabMu.RUnlock()

	spans := s.collabBlockSpans()
	resolve := func(offset int) Position {
		i, off, ok := collabMDU16ToBlockRune(spans, s.doc, offset)
		if !ok {
			return Position{Block: -1}
		}
		return Position{Block: i, Offset: off}
	}
	out := make([]collabMappedPeer, 0, len(peers))
	for _, peer := range peers {
		if peer.Target != "" || peer.Head < 0 {
			continue
		}
		head := resolve(peer.Head)
		anchor := head
		if peer.Anchor != peer.Head {
			anchor = resolve(peer.Anchor)
		}
		out = append(out, collabMappedPeer{peer: peer, anchor: anchor, head: head})
	}
	collabMu.Lock()
	if len(st.peers) > 0 && &st.peers[0] == &peers[0] {
		st.mapped, st.mapRev = out, rev
	}
	collabMu.Unlock()
	return out
}

// CollabMarkdown shares one serialization with the cursor and peer map
// for this revision. A non-Markdown codec must retain its own wire format.
func (s *Session) CollabMarkdown() string {
	if _, ok := s.codec.(*markdown.Codec); !ok {
		return s.Markdown()
	}
	md, _ := s.collabSource()
	return md
}

func (s *Session) collabBlockSpans() []collabBlockSpan {
	_, spans := s.collabSource()
	return spans
}

func (s *Session) collabSource() (string, []collabBlockSpan) {
	if s == nil || s.doc == nil || len(s.doc.Blocks) == 0 {
		return "", nil
	}
	rev := s.DocRev()
	collabMu.RLock()
	st := collabSessions[s]
	if st != nil && st.docRev == rev && len(st.blkSpans) == len(s.doc.Blocks) {
		md, out := st.mdCache, st.blkSpans
		collabMu.RUnlock()
		return md, out
	}
	collabMu.RUnlock()

	source := markdown.MapSource(s.doc)
	md := source.Text
	type lineOffset struct{ bytes, units int }
	offsets := make([]lineOffset, 1, strings.Count(md, "\n")+2)
	var end lineOffset
	for line := range strings.SplitAfterSeq(md, "\n") {
		end.bytes += len(line)
		end.units += utf16Len(line)
		offsets = append(offsets, end)
	}
	spans := make([]collabBlockSpan, len(s.doc.Blocks))

	// Use SourceLine/SourceEndLine when populated cleanly; otherwise fall back to incremental block search.
	byteCursor := 0
	u16Cursor := 0
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		plain := collabBlockText(b)
		if first, last, ok := source.BlockLineRange(i); ok && first >= 1 && last >= first && last < len(offsets) {
			from, to := offsets[first-1], offsets[last]
			spans[i] = collabBlockSpan{
				u16Start: from.units,
				through:  to.units,
				mdText:   md[from.bytes:to.bytes],
				plain:    plain,
			}
			byteCursor, u16Cursor = to.bytes, to.units
			continue
		}
		probe := collabFirstLineSnippet(plain)
		startB := byteCursor
		startU := u16Cursor
		if probe != "" {
			if idx := strings.Index(md[byteCursor:], probe); idx >= 0 {
				// Rewind to start of that line so block markers (`# `, `- `) are included.
				hit := byteCursor + idx
				lineStart := strings.LastIndexByte(md[:hit], '\n') + 1
				if lineStart >= byteCursor {
					startB = lineStart
					startU = u16Cursor + utf16Len(md[byteCursor:startB])
				}
			}
		}
		endB := len(md)
		if nl := strings.IndexByte(md[startB:], '\n'); nl >= 0 {
			endB = startB + nl + 1
		}
		endU := startU + utf16Len(md[startB:endB])
		endU = min(endU, end.units)
		spans[i] = collabBlockSpan{
			u16Start: startU,
			through:  endU,
			mdText:   md[startB:endB],
			plain:    plain,
		}
		byteCursor = endB
		u16Cursor = endU
	}

	// A shared boundary belongs to the following block. Prefix maxima
	// preserve the first matching block even for overlapping HTML lines.
	for i := range spans {
		if i+1 < len(spans) && spans[i+1].u16Start <= spans[i].through {
			spans[i].through--
		}
		if i > 0 {
			spans[i].through = max(spans[i].through, spans[i-1].through)
		}
	}

	st = getCollabState(s, true)
	collabMu.Lock()
	st.docRev = rev
	st.mdCache = md
	st.blkSpans = spans
	collabMu.Unlock()
	return md, spans
}

func collabBlockText(b *model.Block) string {
	if b == nil {
		return ""
	}
	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		return b.Code
	}
	return b.PlainText()
}

func collabFirstLineSnippet(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[:nl]
	}
	n := 0
	for end := range s {
		if n == 24 {
			if !utf8.ValidString(s[:end]) {
				return string([]rune(s[:end]))
			}
			return s[:end]
		}
		n++
	}
	return s
}

func collabMDU16ToBlockRune(spans []collabBlockSpan, doc *model.Doc, u16Off int) (blockIdx, runeOff int, ok bool) {
	if len(spans) == 0 || doc == nil || len(doc.Blocks) == 0 || u16Off < 0 {
		return 0, 0, false
	}
	idx := sort.Search(len(spans), func(i int) bool { return spans[i].through >= u16Off })
	idx = min(idx, len(spans)-1)
	if idx < 0 || idx >= len(doc.Blocks) {
		return 0, 0, false
	}
	sp := spans[idx]
	relU16 := max(u16Off-sp.u16Start, 0)
	rOff := collabMDU16ToPlainRune(sp.mdText, sp.plain, relU16)
	return idx, rOff, true
}

const collabRuneStride = 256

// Each checkpoint records corresponding source and plain-text boundaries.
// Markdown markers consume UTF-16 units without advancing the displayed text.
type collabRuneStep struct {
	source, display, units int
}

func collabRuneStart(mdText, plain string) collabRuneStep {
	n := collabLeadingMarkerBytes(mdText, plain)
	return collabRuneStep{source: n, units: utf16Len(mdText[:n])}
}

func (p collabRuneStep) advance(mdText, plain string, n int) collabRuneStep {
	for n > 0 && p.source < len(mdText) && p.display < len(plain) {
		r, size := utf8.DecodeRuneInString(mdText[p.source:])
		p.source += size
		p.units += utf16.RuneLen(r)
		if next, width := utf8.DecodeRuneInString(plain[p.display:]); next == r {
			p.display += width
			n--
		}
	}
	return p
}

func collabRuneSteps(mdText, plain string) []collabRuneStep {
	p := collabRuneStart(mdText, plain)
	steps := []collabRuneStep{p}
	for p.source < len(mdText) && p.display < len(plain) {
		p = p.advance(mdText, plain, collabRuneStride)
		steps = append(steps, p)
	}
	return steps
}

func collabPlainRuneToMDU16(mdText, plain string, targetRune int) int {
	return collabRuneStart(mdText, plain).advance(mdText, plain, targetRune).units
}

func collabMDU16ToPlainRune(mdText, plain string, targetU16 int) int {
	if targetU16 <= 0 || mdText == "" {
		return 0
	}
	startB := collabLeadingMarkerBytes(mdText, plain)
	startU16 := utf16Len(mdText[:startB])
	if targetU16 <= startU16 {
		return 0
	}
	pi := 0
	u16 := startU16
	for _, r := range mdText[startB:] {
		if u16 >= targetU16 || plain == "" {
			return pi
		}
		if next, size := utf8.DecodeRuneInString(plain); r == next {
			plain = plain[size:]
			pi++
		}
		u16 += utf16.RuneLen(r)
	}
	return pi
}

func collabLeadingMarkerBytes(mdText, plain string) int {
	if plain == "" {
		return len(strings.TrimRight(mdText, "\r\n"))
	}
	r, size := utf8.DecodeRuneInString(plain)
	first := plain[:size]
	if r == utf8.RuneError && size == 1 {
		first = "\uFFFD"
	}
	// Strip standard block marker prefix on first line before matching plain runes.
	lineEnd := len(mdText)
	if nl := strings.IndexByte(mdText, '\n'); nl >= 0 {
		lineEnd = nl
	}
	line := mdText[:lineEnd]
	if strings.HasPrefix(strings.TrimSpace(line), "```") || strings.HasPrefix(strings.TrimSpace(line), "~~~") {
		return min(lineEnd+1, len(mdText))
	}
	trimmed := strings.TrimLeft(line, " >#")
	// Handle list markers (`- `, `* `, `+ `, `1. `, `- [ ] `, `- [x] `).
	for _, pfx := range []string{"- [x] ", "- [ ] ", "- ", "* ", "+ "} {
		if strings.HasPrefix(trimmed, pfx) {
			trimmed = strings.TrimPrefix(trimmed, pfx)
			break
		}
	}
	if dot := strings.Index(trimmed, ". "); dot > 0 && dot <= 4 {
		allDigit := true
		for i := 0; i < dot; i++ {
			if trimmed[i] < '0' || trimmed[i] > '9' {
				allDigit = false
				break
			}
		}
		if allDigit {
			trimmed = trimmed[dot+2:]
		}
	}
	offset := len(line) - len(trimmed)
	if !strings.HasPrefix(mdText[offset:], first) {
		if idx := strings.Index(mdText[offset:lineEnd], first); idx >= 0 && idx <= 4 {
			offset += idx
		}
	}
	return offset
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func (s *Session) collabHighlightBands(idx int, b *model.Block, pal theme.Palette) []appUi.RichBand {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return nil
	}
	var out []appUi.RichBand
	for _, mapped := range s.collabMappedPeers() {
		p := mapped.peer
		if p.Anchor == p.Head || mapped.anchor.Block < 0 || mapped.head.Block < 0 {
			continue
		}
		start, end := mapped.anchor, mapped.head
		if p.Anchor > p.Head {
			start, end = end, start
		}
		if idx < start.Block || idx > end.Block {
			continue
		}
		rlen := s.blockSelectionLen(idx)
		lo := 0
		if idx == start.Block {
			lo = clampInt(start.Offset, 0, rlen)
		}
		hi := rlen
		if idx == end.Block {
			hi = clampInt(end.Offset, lo, rlen)
		}
		if hi <= lo {
			continue
		}
		out = append(out, appUi.RichBand{
			Start:        lo,
			End:          hi,
			Fill:         theme.CollabSelectionColor(p.ColorHex, pal),
			Radius:       theme.RadiusXS,
			FullLineBand: true,
			TintOver:     true,
		})
	}
	return out
}

func drawCollabCodeBands(p *ui.Painter, r ui.Rect, layout *ui.TextLayout, text string, base int, bands []appUi.RichBand) {
	if layout == nil || len(bands) == 0 {
		return
	}
	length := utf8.RuneCountInString(text)
	for _, band := range bands {
		lo, hi := max(0, band.Start-base), min(length, band.End-base)
		if hi <= lo {
			continue
		}
		span := ui.TextInputRange{Start: utf8RuneToUTF16(text, lo), End: utf8RuneToUTF16(text, hi)}
		for _, rect := range layout.SelectionRects(span) {
			rect.X += r.X
			rect.Y += r.Y
			p.Fill(rect, band.Fill, theme.RadiusXS)
		}
	}
}

func (s *Session) renderCollabRemoteOverlays(c *ui.Context) {
	if s == nil || s.doc == nil || len(s.doc.Blocks) == 0 || s.previewMedia != nil || s.lightbox.Open {
		return
	}
	peers := s.collabMappedPeers()
	if len(peers) == 0 {
		return
	}
	vp := s.scrollRect
	if vp.W <= 0 || vp.H <= 0 {
		return
	}
	pal := theme.Ocean()
	type caretVisual struct {
		peer  CollabPeerOverlay
		rect  ui.Rect
		color ui.Color
		ink   ui.Color
	}
	var visuals []caretVisual
	for _, mapped := range peers {
		p := mapped.peer
		bIdx, rOff := mapped.head.Block, mapped.head.Offset
		if bIdx < 0 || bIdx >= len(s.doc.Blocks) || s.isBlockHiddenByFold(bIdx) {
			continue
		}
		blk := &s.doc.Blocks[bIdx]
		tr, hasTR := s.blockTextRect(blk.ID)
		if !hasTR || tr.W <= 0 || tr.H <= 0 {
			continue
		}
		var layout *ui.TextLayout
		var plain string
		if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
			if st := s.activeCodeView(blk); st != nil {
				ch := &st.chunks[st.chunkIndexForRune(rOff)]
				if !ch.painted {
					continue
				}
				plain = ch.text
				rOff -= ch.startRune
				tr = s.codeChunkRect(ch, tr)
				layout = ch.layout(tr.W, resolvedCodeFont(), s.codeFontSize())
			} else {
				plain = blk.Code
				layout = s.cachedShapeBlock(blk.ID, plain, nil, 0, resolvedCodeFont(), s.codeFontSize(), theme.WeightRegular, 1.5, tr.W, false)
			}
		} else if blk.Kind != model.BlockTable && blk.Kind != model.BlockImage && blk.Kind != model.BlockDivider {
			plain = blk.PlainText()
			fontSize, weight, lh := s.textMetrics(blk.Kind)
			layout = s.cachedShapeBlock(blk.ID, plain, blk.Spans, bIdx, resolvedEditorFont(), fontSize, weight, lh, tr.W, true)
		}
		if layout == nil {
			continue
		}
		u16Off := utf8RuneToUTF16(plain, clampInt(rOff, 0, utf8.RuneCountInString(plain)))
		cr := layout.Caret(u16Off)
		h := cr.H
		if h <= 0 {
			_, _, lh := s.textMetrics(blk.Kind)
			h = max(s.codeFontSize()*lh, 16)
		}
		winR := ui.Rect{
			X: tr.X + cr.X,
			Y: tr.Y + cr.Y,
			W: 2,
			H: h,
		}
		if winR.Y+winR.H < vp.Y || winR.Y > vp.Y+vp.H || winR.X < vp.X-8 || winR.X > vp.X+vp.W+8 {
			continue
		}
		col := theme.CollabColor(p.ColorHex, pal)
		visuals = append(visuals, caretVisual{
			peer:  p,
			rect:  winR,
			color: col,
			ink:   theme.CollabBadgeForeground(col),
		})
	}
	if len(visuals) == 0 {
		return
	}
	ui.Overlay(c, func() {
		for _, v := range visuals {
			name := strings.TrimSpace(v.peer.Name)
			if name == "" {
				name = "协作者"
			}
			if v.peer.ReadOnly {
				name += " · 只读"
			}
			keyBase := fmt.Sprintf("collab-caret-%s", v.peer.ClientID)
			// Vertical caret bar.
			ui.Box(c.Key(keyBase + "-bar")).
				Absolute().
				Left(v.rect.X).
				Top(v.rect.Y).
				Width(theme.Space2).
				Height(v.rect.H).
				Radius(theme.RadiusXS).
				Background(v.color).
				IgnoreInput(true)

			// Collaborator flag label anchored snugly above or below caret.
			labelTop := v.rect.Y - appUi.MenuPx(14)
			if labelTop < vp.Y+theme.Space2 {
				labelTop = v.rect.Y + v.rect.H + theme.Space2
			}
			ui.Row(c.Key(keyBase+"-tag")).
				Absolute().
				Left(clampFloat32(v.rect.X, vp.X+theme.Space4, max(vp.X+theme.Space4, vp.X+vp.W-appUi.MenuPx(140)))).
				Top(labelTop).
				Padding(0, theme.Space4).
				Radius(theme.RadiusXS).
				Background(v.color).
				AlignItems(ui.Center).
				IgnoreInput(true).
				Children(func() {
					ui.Text(c, name).
						FontSize(theme.FontMicro).
						FontWeight(theme.WeightControl).
						TextColor(v.ink).
						SingleLine()
				})
		}
	})
}
