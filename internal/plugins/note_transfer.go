package plugins

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Only trusted note tools use this path. Plugin RPCs retain maxPluginNote.
func readNoteBytes(root *os.Root, path string) ([]byte, error) {
	f, _, err := openPluginFile(root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// A desktop or a single stdio session can reuse the first full read. Keep
// only digests, never note bodies or open file descriptors. At most eight
// indexes of 1 MiB each. Very large notes still support streaming reads.
type notePaging struct {
	mu      sync.Mutex
	reads   [8]*noteReadIndex
	next    int
	cursors map[string]*noteCursor
}

type noteReadIndex struct {
	info      os.FileInfo
	changed   int64
	revision  string
	blockSize int
	sums      [][sha256.Size]byte
}

func sameNoteFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (p *notePaging) readIndex(info os.FileInfo, changed int64, expected string) *noteReadIndex {
	if p == nil || changed == 0 || expected == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, index := range p.reads {
		if index != nil && index.revision == expected && index.changed == changed && sameNoteFile(index.info, info) {
			return index
		}
	}
	return nil
}

// Read and verify every covered block against the digest made from the
// original stream, even on filesystems with coarse timestamps.
func (index *noteReadIndex) readPage(f *os.File, offset int64, size int) ([]byte, error) {
	total := index.info.Size()
	if offset > total {
		return nil, errors.New("invalid byte offset")
	}
	if offset == total {
		return nil, nil
	}
	end := total
	if size > 0 {
		end = offset + min(int64(size), total-offset)
	}
	var page bytes.Buffer
	step := int64(index.blockSize)
	buf := make([]byte, step)
	for pos := offset / step * step; pos < end; pos += step {
		block := buf[:min(total-pos, step)]
		if _, err := f.ReadAt(block, pos); err != nil || sha256.Sum256(block) != index.sums[pos/step] {
			return nil, ErrNoteConflict
		}
		start := max(offset-pos, 0)
		if pos <= offset && !utf8.RuneStart(block[start]) {
			return nil, errors.New("invalid UTF-8 byte offset")
		}
		page.Write(block[start:min(end-pos, int64(len(block)))])
	}
	return trimNotePage(page.Bytes()), nil
}

func trimNotePage(data []byte) []byte {
	if len(data) > 0 {
		last := len(data) - 1
		for last > 0 && !utf8.RuneStart(data[last]) {
			last--
		}
		if !utf8.FullRune(data[last:]) {
			data = data[:last]
		}
	}
	return data
}

func (p *notePaging) notePage(root *os.Root, path string, offset int64, size int, expected string) ([]byte, int64, string, error) {
	f, info, err := openPluginFile(root, path)
	if err != nil {
		return nil, 0, "", err
	}
	defer f.Close()
	changed := noteChangeTime(f)
	stable := func() bool {
		now, err := root.Lstat(path)
		return err == nil && sameNoteFile(info, now) && (changed == 0 || noteChangeTime(f) == changed)
	}
	if offset > 0 {
		if index := p.readIndex(info, changed, expected); index != nil {
			data, err := index.readPage(f, offset, size)
			if err != nil {
				return nil, 0, "", err
			}
			if !stable() {
				return nil, 0, "", ErrNoteConflict
			}
			return data, info.Size(), index.revision, nil
		}
	}

	// Hash and validate the entire stream before serving even its first
	// page. Chunk boundaries are fixed for ReadAt, independent of the
	// incomplete UTF-8 suffix carried into the next validation window.
	const maxSums = 1 << 15
	blockSize := 32 << 10
	for info.Size() > int64(blockSize)*maxSums && blockSize < 2<<20 {
		blockSize *= 2
	}
	var sums [][sha256.Size]byte
	if p != nil && changed != 0 && size > 0 && info.Size()-offset > int64(size) && info.Size() <= int64(blockSize)*maxSums {
		sums = make([][sha256.Size]byte, 0, 1+(info.Size()-1)/int64(blockSize))
	}
	var page bytes.Buffer
	var total int64
	hash := sha256.New()
	buf := make([]byte, blockSize+utf8.UTFMax)
	carry := 0
	for {
		n, err := io.ReadFull(f, buf[carry:carry+blockSize])
		eof := err == io.EOF || err == io.ErrUnexpectedEOF
		if err != nil && !eof {
			return nil, 0, "", err
		}
		if sums != nil && n > 0 {
			if len(sums) == cap(sums) {
				return nil, 0, "", ErrNoteConflict
			}
			sums = append(sums, sha256.Sum256(buf[carry:carry+n]))
		}
		n += carry
		end := n
		if !eof {
			end = len(trimNotePage(buf[:n]))
		}
		block := buf[:end]
		if !utf8.Valid(block) {
			return nil, 0, "", errors.New("note file is not valid UTF-8")
		}
		hash.Write(block)
		if start := max(offset-total, 0); start < int64(end) && (size == 0 || page.Len() < size) {
			if !utf8.RuneStart(block[start]) {
				return nil, 0, "", errors.New("invalid UTF-8 byte offset")
			}
			chunk := block[start:]
			if size != 0 {
				chunk = chunk[:min(len(chunk), size-page.Len())]
			}
			page.Write(chunk)
		}
		total += int64(end)
		if eof {
			break
		}
		carry = copy(buf, buf[end:n])
	}
	if offset > total {
		return nil, 0, "", errors.New("invalid byte offset")
	}
	revision := hex.EncodeToString(hash.Sum(nil))
	if total != info.Size() || !stable() || expected != "" && expected != revision {
		return nil, 0, "", ErrNoteConflict
	}
	if sums != nil {
		p.mu.Lock()
		p.reads[p.next] = &noteReadIndex{info: info, changed: changed, revision: revision, blockSize: blockSize, sums: sums}
		p.next = (p.next + 1) % len(p.reads)
		p.mu.Unlock()
	}
	return trimNotePage(page.Bytes()), total, revision, nil
}

func noteFileRevision(root *os.Root, path string) (string, error) {
	f, _, err := openPluginFile(root, path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type noteWriteArgs struct {
	Path             string  `json:"path"`
	Operation        string  `json:"operation,omitempty"`
	Anchor           string  `json:"anchor,omitempty"`
	SHA              string  `json:"expected_sha256,omitempty"`
	Content          *string `json:"content"`
	NotebookRoot     string  `json:"notebook_root,omitempty"`
	ExpectedRevision *string `json:"expected_revision,omitempty"`
	UploadID         string  `json:"upload_id,omitempty"`
	Offset           int64   `json:"offset,omitempty"`
	More             bool    `json:"more,omitempty"`
}

// A transfer belongs to one desktop instance. Only the final request reaches
// the revision guard and the editor. No partial note or temporary notebook file.
type noteTransfers struct {
	mu      sync.Mutex
	pending map[string]*noteTransfer
}
type noteTransfer struct {
	target string
	file   *os.File
	offset int64
	timer  *time.Timer
	linked bool
}

func (t *noteTransfers) discard(id string) {
	p := t.pending[id]
	delete(t.pending, id)
	if p.timer != nil {
		p.timer.Stop()
	}
	p.file.Close()
	if p.linked {
		os.Remove(p.file.Name())
	}
}

func (t *noteTransfers) accept(a *noteWriteArgs, root, path string) (string, error) {
	if len(a.SHA) != sha256.Size*2 {
		return "", errors.New("multipart writes require expected_sha256")
	}
	if _, err := hex.DecodeString(a.SHA); err != nil {
		return "", errors.New("invalid expected_sha256")
	}
	key, _ := json.Marshal([]any{root, path, a.SHA, a.ExpectedRevision})
	target := string(key)
	t.mu.Lock()
	defer t.mu.Unlock()
	id := a.UploadID
	p := t.pending[id]
	if id == "" && a.Offset == 0 && a.More {
		if len(t.pending) >= 8 {
			return "", errors.New("too many unfinished note transfers")
		}
		f, err := os.CreateTemp("", "block-note-*")
		if err != nil {
			return "", err
		}
		if t.pending == nil {
			t.pending = make(map[string]*noteTransfer)
		}
		id = rand.Text()
		// Unix can unlink immediately; a crash then leaves no plaintext file.
		// Platforms that keep open files linked remove them on close.
		p = &noteTransfer{target: target, file: f, linked: os.Remove(f.Name()) != nil}
		t.pending[id] = p
	} else if p == nil || p.target != target || p.offset != a.Offset {
		return "", errors.New("unknown, expired or out-of-order transfer; restart from original")
	}
	if _, err := p.file.WriteString(*a.Content); err != nil {
		t.discard(id)
		return "", err
	}
	p.offset += int64(len(*a.Content))
	if a.More {
		if p.timer != nil {
			p.timer.Stop()
		}
		var timer *time.Timer
		timer = time.AfterFunc(2*time.Minute, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.pending[id] == p && p.timer == timer {
				t.discard(id)
			}
		})
		p.timer = timer
		return marshalPrettyJSON(map[string]any{"upload_id": id, "next_offset": p.offset, "verified": false}), nil
	}
	defer t.discard(id)
	if _, err := p.file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var content strings.Builder
	if _, err := io.Copy(&content, p.file); err != nil {
		return "", err
	}
	*a.Content = content.String()
	return "", nil
}

// Stay well below the HTTP envelope ceiling even with JSON escaping.
const noteChunkBytes = 2 << 20

func forwardLargeNote(info mcpServerFilePayload, args json.RawMessage) (string, bool) {
	var a noteWriteArgs
	if err := decodeStrictCryptoParams(args, &a); err != nil || a.Content == nil || a.Operation != "" || a.Anchor != "" {
		return "invalid large note arguments", true
	}
	if a.More || a.UploadID != "" || a.Offset != 0 {
		return forwardNote(info, "write_note", args)
	}
	data := *a.Content
	if a.SHA == "" || a.SHA != noteRevision([]byte(data)) {
		return "complete expected_sha256 required", true
	}
	for pos := 0; pos < len(data); {
		end := pos + min(noteChunkBytes, len(data)-pos)
		for end < len(data) && !utf8.RuneStart(data[end]) {
			end--
		}
		part := data[pos:end]
		a.Content = &part
		a.More = end < len(data)
		raw, err := json.Marshal(a)
		if err != nil {
			return err.Error(), true
		}
		result, failed := forwardNote(info, "write_note", raw)
		if failed || !a.More {
			return result, failed
		}
		var ack struct {
			ID   string `json:"upload_id"`
			Next int64  `json:"next_offset"`
		}
		if json.Unmarshal([]byte(result), &ack) != nil || ack.ID == "" || ack.Next != int64(end) || a.UploadID != "" && a.UploadID != ack.ID {
			return fmt.Sprintf("unverified upload at byte %d; re-read before retry", end), true
		}
		a.UploadID = ack.ID
		a.Offset = ack.Next
		pos = end
	}
	return "missing content", true
}
