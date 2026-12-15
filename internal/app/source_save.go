package app

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"block/internal/files"
	"block/internal/model"
	codeed "github.com/egoist/mygo/ui/editor"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

const (
	// sourceAsyncSaveThreshold is the byte size above which keystroke export and
	// disk save are debounced and offloaded to a background goroutine.
	// Smaller files remain synchronous so direct readers of Source.Text see updates immediately.
	sourceAsyncSaveThreshold = 256 * 1024
	sourceSaveDebounce       = 250 * time.Millisecond
)

type sourceWriteParams struct {
	path        string
	bom         bool
	encoding    model.TextEncoding
	binaryPlist bool
	stream      bool
	expectedFP  int64
	binding     model.VerifiedFileTarget
	hasBind     bool
}

type sourceSaveResult struct {
	version     uint64
	text        string
	newFP       int64
	newInfo     os.FileInfo
	newID       string
	writtenSize int64
}

type sourceSaveState struct {
	mu              sync.Mutex
	timer           *time.Timer
	hasPending      bool
	pendingSnap     codeed.Snapshot
	pendingVer      uint64
	pendingParams   sourceWriteParams
	pendingOnRedraw func()
	running         bool
	doneCh          chan struct{}
	result          *sourceSaveResult // latest published version, even if a subsequent write failed
	failure         string
	diverged        bool // disk holds a version the buffer has since moved away from
}

func (s *TabSurface) hasUnsettledSave() bool {
	s.saveState.mu.Lock()
	defer s.saveState.mu.Unlock()
	return s.saveState.hasPending || s.saveState.running || s.saveState.result != nil || s.saveState.failure != "" || s.saveState.diverged
}

func (s *TabSurface) setSaveDiverged(v bool) {
	s.saveState.mu.Lock()
	s.saveState.diverged = v
	s.saveState.mu.Unlock()
}

func (s *TabSurface) captureWriteParams() sourceWriteParams {
	expectedFP := s.DiskFingerprint
	if expectedFP == 0 {
		expectedFP = files.SourceTextFingerprint(s.SavedText, s.Source.BOM, s.Source.Encoding)
	}
	var (
		binding model.VerifiedFileTarget
		hasBind bool
	)
	if s.GetBinding != nil {
		binding, hasBind = s.GetBinding()
	}
	return sourceWriteParams{
		path:        s.Path,
		bom:         s.Source.BOM,
		encoding:    s.Source.Encoding,
		binaryPlist: s.Source.BinaryPlist,
		stream:      s.Source.Lightweight && !s.Source.BinaryPlist,
		expectedFP:  expectedFP,
		binding:     binding,
		hasBind:     hasBind,
	}
}

// sourceOutput streams an immutable version of the entire buffer, including
// the individual line endings retained by the editor. No visible-range export.
type sourceOutput struct {
	body     io.WriterTo
	bom      bool
	encoding model.TextEncoding
}

type countedOutput struct {
	io.Writer
	n int64
}

func (w *countedOutput) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	w.n += int64(n)
	return n, err
}

func (o sourceOutput) WriteTo(w io.Writer) (int64, error) {
	dst := &countedOutput{Writer: w}
	if header := files.EncodeSourceText("", o.bom, o.encoding); len(header) != 0 {
		if _, err := dst.Write(header); err != nil {
			return dst.n, err
		}
	}
	if o.encoding == model.TextEncodingUTF16LE || o.encoding == model.TextEncodingUTF16BE {
		order := unicode.LittleEndian
		if o.encoding == model.TextEncodingUTF16BE {
			order = unicode.BigEndian
		}
		utf16 := transform.NewWriter(dst, unicode.UTF16(order, unicode.IgnoreBOM).NewEncoder())
		if _, err := o.body.WriteTo(utf16); err != nil {
			return dst.n, err
		}
		err := utf16.Close()
		return dst.n, err
	}
	_, err := o.body.WriteTo(dst)
	return dst.n, err
}

func writeSourceTextToDisk(p sourceWriteParams, text string, snap *codeed.Snapshot) (newFP int64, newInfo os.FileInfo, newID string, writtenSize int64, statusMsg string, err error) {
	var output io.WriterTo
	if p.binaryPlist {
		encoded, encErr := files.EncodeBinaryPlist(text)
		if encErr != nil {
			return 0, nil, "", 0, encErr.Error(), encErr
		}
		output = bytes.NewReader(encoded)
	} else {
		var body io.WriterTo = strings.NewReader(text)
		if snap != nil {
			body = snap
		}
		output = sourceOutput{body: body, bom: p.bom, encoding: p.encoding}
	}

	if p.hasBind && p.binding.ConfineRoot != "" {
		newFP, newInfo, newID, err = files.WriteStreamConditionalFingerprintInRoot(
			p.binding.ConfineRoot, p.binding.ConfineRel, output, p.expectedFP, p.binding.ConfineRootInfo, p.binding.FileInfo)
	} else {
		path := p.path
		if !p.hasBind {
			if st, lerr := os.Lstat(path); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
				path, err = filepath.EvalSymlinks(path)
				if err != nil {
					return 0, nil, "", 0, err.Error(), err
				}
			}
		}
		newFP, newInfo, newID, err = files.WriteStreamConditionalFingerprintChecked(path, output, p.expectedFP, p.binding.FileInfo)
	}
	if err != nil {
		files.LogErrorf("source save failed: path=%s err=%v", p.path, err)
		return 0, nil, "", 0, err.Error(), err
	}
	return newFP, newInfo, newID, newInfo.Size(), "", nil
}

func (s *TabSurface) scheduleAsyncSourceSave(snap codeed.Snapshot, ver uint64) {
	if s == nil || s.Source.ReadOnly {
		return
	}
	params := s.captureWriteParams()
	onRedraw := s.OnRedraw

	s.saveState.mu.Lock()
	// The worker may have finished after this frame applied its results.
	// Use its published inode even when that result hasn't reached the UI yet.
	if saved := s.saveState.result; saved != nil {
		params.expectedFP, params.binding.FileInfo = saved.newFP, saved.newInfo
	}
	s.saveState.hasPending = true
	s.saveState.pendingSnap = snap
	s.saveState.pendingVer = ver
	s.saveState.pendingParams = params
	s.saveState.pendingOnRedraw = onRedraw
	if s.saveState.timer != nil {
		s.saveState.timer.Reset(sourceSaveDebounce)
	} else {
		s.saveState.timer = time.AfterFunc(sourceSaveDebounce, s.kickAsyncSourceSave)
	}
	s.saveState.mu.Unlock()
}

func (s *TabSurface) kickAsyncSourceSave() {
	s.saveState.mu.Lock()
	s.saveState.timer = nil
	if !s.saveState.hasPending || s.saveState.running {
		s.saveState.mu.Unlock()
		return
	}
	s.saveState.running = true
	s.saveState.doneCh = make(chan struct{})
	s.saveState.mu.Unlock()

	go s.runAsyncSourceSave()
}

func (s *TabSurface) runAsyncSourceSave() {
	for {
		s.saveState.mu.Lock()
		if !s.saveState.hasPending {
			s.saveState.running = false
			ch := s.saveState.doneCh
			s.saveState.doneCh = nil
			s.saveState.mu.Unlock()
			if ch != nil {
				close(ch)
			}
			return
		}
		snap := s.saveState.pendingSnap
		s.saveState.pendingSnap = codeed.Snapshot{}
		ver := s.saveState.pendingVer
		params := s.saveState.pendingParams
		onRedraw := s.saveState.pendingOnRedraw
		s.saveState.hasPending = false
		s.saveState.mu.Unlock()

		var text string
		var stream *codeed.Snapshot
		if params.stream {
			stream = &snap
		} else {
			var sb strings.Builder
			sb.Grow(snap.Len())
			_, _ = snap.WriteTo(&sb)
			text = sb.String()
		}
		newFP, newInfo, newID, writtenSize, statusMsg, err := writeSourceTextToDisk(params, text, stream)

		s.saveState.mu.Lock()
		s.saveState.failure = statusMsg
		if err == nil {
			s.saveState.result = &sourceSaveResult{
				version: ver, text: text, newFP: newFP, newInfo: newInfo, newID: newID, writtenSize: writtenSize,
			}
			// A newer edit was scheduled while this version was writing.
			if s.saveState.hasPending {
				s.saveState.pendingParams.expectedFP = newFP
				s.saveState.pendingParams.binding.FileInfo = newInfo
			}
		}
		s.saveState.mu.Unlock()

		if onRedraw != nil {
			onRedraw()
		}
	}
}

func (s *TabSurface) applyPendingSaveResult() {
	if s == nil {
		return
	}
	s.saveState.mu.Lock()
	res, failure := s.saveState.result, s.saveState.failure
	s.saveState.result, s.saveState.failure = nil, ""
	s.saveState.mu.Unlock()
	if failure != "" && s.StatusMsg != failure {
		s.StatusMsg = failure
		if s.OnNotify != nil {
			s.OnNotify(failure, "error")
		}
	}
	if res == nil {
		return
	}
	if res.newInfo != nil && s.OnSavedIdentity != nil {
		s.OnSavedIdentity(res.newInfo, res.newID)
	}
	s.SavedText = res.text
	s.DiskFingerprint = res.newFP
	s.Source.DiskFingerprint = res.newFP
	s.FileSize = res.writtenSize
	s.StatusMsg = failure
	current := s.code != nil && s.code.Buffer != nil && s.code.Buffer.Version() == res.version
	s.setSaveDiverged(!current)
	if current {
		s.Source.Text = res.text
		s.code.Buffer.MarkSaved()
	}
}

func (s *TabSurface) cancelAndWaitAsyncSave() {
	if s == nil {
		return
	}
	s.saveState.mu.Lock()
	if s.saveState.timer != nil {
		s.saveState.timer.Stop()
		s.saveState.timer = nil
	}
	s.saveState.hasPending = false
	s.saveState.pendingSnap = codeed.Snapshot{}
	var ch chan struct{}
	if s.saveState.running {
		ch = s.saveState.doneCh
	}
	s.saveState.mu.Unlock()
	if ch != nil {
		<-ch
	}
	s.applyPendingSaveResult()
}

func (s *TabSurface) syncBufferToSource() {
	if s == nil || s.Source.ReadOnly || s.code == nil || s.code.Buffer == nil {
		return
	}
	var sb strings.Builder
	_, _ = s.code.Buffer.WriteTo(&sb)
	s.Source.Text = sb.String()
}
