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

// Hash the exact stream that supplied the page. Carry the incomplete UTF-8
// suffix into the next block. A paged read never buffers the rest of the note.
func notePage(root *os.Root, path string, offset int64, size int) ([]byte, int64, string, error) {
	f, _, err := openPluginFile(root, path)
	if err != nil {
		return nil, 0, "", err
	}
	defer f.Close()
	var page bytes.Buffer
	var total int64
	hash := sha256.New()
	buf := make([]byte, 128<<10)
	carry := 0
	for {
		n, err := f.Read(buf[carry:])
		if err != nil && err != io.EOF {
			return nil, 0, "", err
		}
		n += carry
		end := n
		if err != io.EOF && n > 0 {
			last := n - 1
			for last > 0 && !utf8.RuneStart(buf[last]) {
				last--
			}
			if !utf8.FullRune(buf[last:n]) {
				end = last
			}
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
		if err == io.EOF {
			break
		}
		carry = copy(buf, buf[end:n])
	}
	if offset > total {
		return nil, 0, "", errors.New("invalid byte offset")
	}
	data := page.Bytes()
	if len(data) > 0 {
		last := len(data) - 1
		for last > 0 && !utf8.RuneStart(data[last]) {
			last--
		}
		if !utf8.FullRune(data[last:]) {
			data = data[:last]
		}
	}
	return data, total, hex.EncodeToString(hash.Sum(nil)), nil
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
