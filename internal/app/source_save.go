package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/theme"
	"github.com/egoist/mygo"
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
	recovery    *files.RecoveryDraft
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
	recovery        files.RecoveryDraft // serialized by the worker and cancelAndWaitAsyncSave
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
		recovery:    &s.saveState.recovery,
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
	if n != len(data) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

// strings.Reader.WriteTo calls WriteString. Keep recovery copies chunked
// even when the original editor has closed and only the saved text remains.
func (w *countedOutput) WriteString(text string) (int, error) {
	if len(text) <= 64<<10 {
		return w.Write([]byte(text))
	}
	n, err := io.Copy(w, io.LimitReader(strings.NewReader(text), int64(len(text))))
	return int(n), err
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
		input := &countedOutput{Writer: utf16}
		n, err := o.body.WriteTo(input)
		if err != nil {
			return dst.n, err
		}
		if n != input.n {
			return dst.n, io.ErrShortWrite
		}
		err = utf16.Close()
		return dst.n, err
	}
	headerLen := dst.n
	n, err := o.body.WriteTo(dst)
	if err == nil && dst.n-headerLen != n {
		err = io.ErrShortWrite
	}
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
		if p.stream && p.recovery != nil {
			// Capture the original encoding and complete text independently
			// of the failed destination, including any leading BOM.
			defer func() {
				if err == nil {
					p.recovery.Clear()
					*p.recovery = files.RecoveryDraft{}
					return
				}
				if snap == nil {
					body = strings.NewReader(text)
				}
				draft := sourceOutput{body: body, bom: p.bom}
				statusMsg = sourceSaveErrorText(err)
				if draftErr := p.recovery.Save(p.path, draft, p.expectedFP, p.encoding); draftErr != nil {
					label := theme.Tr("恢复草稿写入失败", "Could not save recovery draft")
					err = errors.Join(err, fmt.Errorf("%s: %w", label, draftErr))
					statusMsg += theme.Tr("；", "; ") + label + theme.Tr("：", ": ") + sourceSaveErrorText(draftErr)
				} else {
					label := theme.Tr("本地修改已保留为恢复草稿", "Local edits kept in a recovery draft")
					err = fmt.Errorf("%w; %s", err, label)
					statusMsg += theme.Tr("；", "; ") + label
				}
			}()
		}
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

// A new temporary file is used on each retry. Keep its random name out of
// the user-facing status so the same failure doesn't create duplicate alerts.
func sourceSaveErrorText(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return theme.Tr("没有写入权限", "Permission denied")
	case errors.Is(err, os.ErrNotExist):
		return theme.Tr("找不到文件或文件夹", "File or folder not found")
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && strings.HasPrefix(filepath.Base(pathErr.Path), ".block-tmp-") {
		return pathErr.Err.Error()
	}
	return err.Error()
}

func (s *TabSurface) setSourceSaveStatus(msg string) {
	if s.StatusMsg == msg {
		return
	}
	s.StatusMsg = msg
	if s.Source.Lightweight && !s.Source.BinaryPlist && s.code != nil && s.onSaveStatus != nil {
		s.onSaveStatus(msg)
	} else if msg != "" && s.OnNotify != nil {
		s.OnNotify(msg, "error")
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
	if res != nil || failure != "" {
		s.setSourceSaveStatus(failure)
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

// Offer a copy, never an automatic overwrite. This also works when the
// original has moved, become unreadable or changed since the failed save.
func (w *Workspace) offerRecoveryCopy() {
	w.mu.RLock()
	draft := w.recovery
	w.mu.RUnlock()
	if draft == nil {
		return
	}
	w.offerSourceCopy("save_recovery_copy", draft.Path, "", func() sourceOutput {
		text, bom := strings.CutPrefix(draft.Source, "\ufeff")
		return sourceOutput{body: strings.NewReader(text), bom: bom, encoding: draft.Encoding}
	}, func(saved bool) {
		if saved {
			w.clearRecoveredDraft(draft)
		} else {
			w.offerRecoveryCopy()
		}
	})
}

// Scope the alert to its editor, even for files sharing a basename or a
// still-pending startup recovery. A successful retry clears only this alert.
func (w *Workspace) showSourceSaveStatus(s *TabSurface, msg string) {
	if w.pluginUI == nil {
		return
	}
	id := fmt.Sprintf("save_source_copy_%p", s)
	w.pluginUI.dismissHostToastIf(func(t pluginToast) bool { return t.Action != nil && t.Action.ID == id })
	if msg == "" {
		return
	}
	buf, bom, enc := s.code.Buffer, s.Source.BOM, s.Source.Encoding
	w.offerSourceCopy(id, s.Path, msg, func() sourceOutput {
		return sourceOutput{body: buf.Snapshot(), bom: bom, encoding: enc}
	}, func(saved bool) {
		if !saved {
			w.RunOnMain(func() {
				if s.StatusMsg == msg && s.code != nil && s.code.Buffer == buf {
					w.showSourceSaveStatus(s, msg)
				}
			})
		}
	})
}

// Snapshot the live buffer on the button press. The user can continue
// editing while the native save dialog or the copy operation is running.
func (w *Workspace) offerSourceCopy(actionID, original, failure string, snapshot func() sourceOutput, finish func(bool)) {
	tone := "info"
	if failure != "" {
		tone = "error"
	}
	w.notifyBanner(plugins.ToastRequest{
		Message: fmt.Sprintf(theme.Tr("“%s”有未保存的修改", "Unsaved changes in “%s”"), filepath.Base(original)),
		Tone:    tone, Body: failure,
		Action: &plugins.ToastAction{ID: actionID, Label: theme.Tr("另存副本", "Save a copy")},
		OnAction: func() {
			source := snapshot()
			go func() {
				ext := filepath.Ext(original)
				path, err := files.SaveDialog(w.Window(), mygo.SaveDialogOptions{
					Title:             theme.Tr("另存恢复副本", "Save recovered copy"),
					DefaultPath:       strings.TrimSuffix(original, ext) + theme.Tr("（恢复）", " (Recovered)") + ext,
					CreateDirectories: true,
				})
				if err == nil && path != "" {
					err = writeRecoveryCopy(original, path, source)
					if err == nil {
						finish(true)
						w.notify(theme.Tr("已保存恢复副本", "Recovered copy saved"), "success")
						return
					}
				}
				if err != nil {
					w.notify(err.Error(), "error")
				}
				finish(false)
			}()
		},
	})
}

func writeRecoveryCopy(original, path string, src sourceOutput) error {
	newName := errors.New(theme.Tr("请选择新的文件名，原文件已保留", "Choose a new name. The original file was kept."))
	if filepath.Clean(path) == filepath.Clean(original) {
		return newName
	}
	err := files.WriteRecoveryCopy(path, src)
	if errors.Is(err, os.ErrExist) {
		return newName
	}
	return err
}
