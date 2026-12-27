package modals

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/media"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var appQuitting atomic.Bool

// SetAppQuitting marks whether the application is in the middle of quitting,
// so resident hidden windows (Quick Note, Search Window) allow close instead
// of calling PreventDefault and aborting Cmd+Q.
func SetAppQuitting(quitting bool) {
	appQuitting.Store(quitting)
}

// IsAppQuitting reports whether an application quit is currently in progress.
func IsAppQuitting() bool {
	return appQuitting.Load()
}

const (
	quickSlotCount      = 5
	quickHotkeyDebounce = 180 * time.Millisecond
	quickNoticeTTL      = 3 * time.Second
	quickBoundsDebounce = 250 * time.Millisecond
	quickDefaultWidth   = 440
	quickDefaultHeight  = 520
	quickMinWidth       = 380
	quickMinHeight      = 320

	quickMinZoomPct     = 70
	quickMaxZoomPct     = 200
	quickStepZoomPct    = 10
	quickDefaultZoomPct = 100
)

type quickMeta struct {
	Names  []string `json:"names"`
	Active int      `json:"active"`
}

type quickSessionHost struct {
	q *QuickNoteController
}

func (h *quickSessionHost) ActiveNotebook() string {
	if h.q.host != nil {
		return h.q.host.ActiveNotebook()
	}
	return ""
}

func (h *quickSessionHost) Notebooks() []string {
	if h.q.host != nil {
		return h.q.host.Notebooks()
	}
	return nil
}

func (h *quickSessionHost) ActiveNotePath() string {
	return h.q.slotFilePath(h.q.ActiveSlot())
}

func (h *quickSessionHost) ListNotebookFiles(root string) ([]model.FileEntry, error) {
	if h.q.host != nil {
		return h.q.host.ListNotebookFiles(root)
	}
	return nil, nil
}

func (h *quickSessionHost) IgnoredDirs() map[string]struct{} {
	return searchIgnoredDirs(h.q.host)
}

func (h *quickSessionHost) SearchWorkspace(query string, allNotebooks bool) ([]model.SearchHit, error) {
	if h.q.host != nil {
		return h.q.host.SearchWorkspace(query, allNotebooks)
	}
	return nil, nil
}

func (h *quickSessionHost) ReadNote(absPath string) (string, error) {
	if h.q.host != nil {
		return h.q.host.ReadNote(absPath)
	}
	b, err := os.ReadFile(absPath)
	return string(b), err
}

func (h *quickSessionHost) WriteNote(absPath string, content string) error {
	if h.q.host != nil {
		return h.q.host.WriteNote(absPath, content)
	}
	return os.WriteFile(absPath, []byte(content), 0o644)
}

func (h *quickSessionHost) OpenNote(absPath string, lineHint int) error {
	if h.q.host != nil {
		return h.q.host.OpenNote(absPath, lineHint)
	}
	return nil
}

func (h *quickSessionHost) OpenNoteAt(absPath string, lineHint, colHint int) error {
	if h.q.host != nil {
		if ph, ok := h.q.host.(interface {
			OpenNoteAt(absPath string, lineHint, colHint int) error
		}); ok {
			return ph.OpenNoteAt(absPath, lineHint, colHint)
		}
		return h.q.host.OpenNote(absPath, lineHint)
	}
	return nil
}

func (h *quickSessionHost) OpenClassifiedAt(target model.VerifiedFileTarget, cf model.ClassifiedFile, lineHint, colHint int) error {
	if h.q.host != nil {
		if ch, ok := h.q.host.(interface {
			OpenClassifiedAt(target model.VerifiedFileTarget, cf model.ClassifiedFile, lineHint, colHint int) error
		}); ok {
			return ch.OpenClassifiedAt(target, cf, lineHint, colHint)
		}
		return h.OpenNoteAt(target.AbsPath, lineHint, colHint)
	}
	return nil
}

func (h *quickSessionHost) PrepareClassifiedTarget(target model.VerifiedFileTarget) (model.PreparedTabTarget, error) {
	if h.q.host != nil {
		if ph, ok := h.q.host.(interface {
			PrepareClassifiedTarget(target model.VerifiedFileTarget) (model.PreparedTabTarget, error)
		}); ok {
			return ph.PrepareClassifiedTarget(target)
		}
	}
	return model.PreparedTabTarget{TabPath: target.AbsPath, Verified: target}, nil
}

func (h *quickSessionHost) ApplyPreparedClassifiedAt(prep model.PreparedTabTarget, cf model.ClassifiedFile, lineHint, colHint int) error {
	if h.q.host != nil {
		if ph, ok := h.q.host.(interface {
			ApplyPreparedClassifiedAt(prep model.PreparedTabTarget, cf model.ClassifiedFile, lineHint, colHint int) error
		}); ok {
			return ph.ApplyPreparedClassifiedAt(prep, cf, lineHint, colHint)
		}
		return h.OpenClassifiedAt(prep.Verified, cf, lineHint, colHint)
	}
	return nil
}

func (h *quickSessionHost) PrepareRevealDirectory(absPath string) model.PreparedDirectoryTarget {
	if h.q.host != nil {
		if ph, ok := h.q.host.(interface {
			PrepareRevealDirectory(absPath string) model.PreparedDirectoryTarget
		}); ok {
			return ph.PrepareRevealDirectory(absPath)
		}
	}
	return model.PreparedDirectoryTarget{AbsPath: absPath}
}

func (h *quickSessionHost) ApplyPreparedRevealDirectory(prep model.PreparedDirectoryTarget) {
	if h.q.host != nil {
		if ph, ok := h.q.host.(interface {
			ApplyPreparedRevealDirectory(prep model.PreparedDirectoryTarget)
		}); ok {
			ph.ApplyPreparedRevealDirectory(prep)
			return
		}
	}
	h.RevealDirectory(prep.AbsPath)
}

func (h *quickSessionHost) RunOnMain(fn func()) bool {
	if h.q.host != nil {
		if ah, ok := h.q.host.(interface{ RunOnMain(func()) bool }); ok {
			return ah.RunOnMain(fn)
		}
	}
	return false
}

func (h *quickSessionHost) RevealPath(absPath string) {
	if h.q.host != nil {
		if rh, ok := h.q.host.(interface{ RevealPath(string) }); ok {
			rh.RevealPath(absPath)
		}
	}
}

func (h *quickSessionHost) OpenInBrowser(absPath string) {
	if bh, ok := h.q.host.(interface{ OpenInBrowser(string) }); ok {
		bh.OpenInBrowser(absPath)
	}
}

func (h *quickSessionHost) JumpToHeading(absPath, anchor string) {
	if hh, ok := h.q.host.(interface{ JumpToHeading(absPath, anchor string) }); ok {
		hh.JumpToHeading(absPath, anchor)
	}
}

func (h *quickSessionHost) OpenStagedCopy(staged, original string) {
	if dh, ok := h.q.host.(interface{ OpenStagedCopy(staged, original string) }); ok {
		dh.OpenStagedCopy(staged, original)
	}
}

func (h *quickSessionHost) RevealDirectory(absPath string) {
	if h.q.host != nil {
		if dh, ok := h.q.host.(interface{ RevealDirectory(string) }); ok {
			dh.RevealDirectory(absPath)
			return
		}
		if rh, ok := h.q.host.(interface{ RevealPath(string) }); ok {
			rh.RevealPath(absPath)
		}
	}
}

func (h *quickSessionHost) NotifyPathError(msg string) {
	h.q.setNotice(msg, false)
	if h.q.host != nil {
		if nh, ok := h.q.host.(interface{ NotifyPathError(string) }); ok {
			nh.NotifyPathError(msg)
		}
	}
}

func (h *quickSessionHost) FlushNoteForExternalWrite(string) error { return nil }
func (h *quickSessionHost) NotifyExternalFileChanged(string)       {}
func (h *quickSessionHost) OpenSettings(tab string) {
	if h.q.host != nil {
		h.q.host.OpenSettings(tab)
	}
}
func (h *quickSessionHost) RequestRedraw() {
	h.q.Invalidate()
}

// QuickNoteController manages the standalone 5-slot Quick Note floating panel.
type QuickNoteController struct {
	dataDir string
	host    model.WorkspaceHost
	codec   model.MarkdownCodec

	// Optional workspace persistence & notification hooks.
	CreateNote                       func(path, content string) error
	OnSavedNote                      func(path string)
	OnSummonSearch                   func()
	OnShowRequested                  func()
	OnHidden                         func()
	GetGlobalSearchShortcut          func() string
	GetQuickShortcut                 func() string
	GetQuickZoom                     func() float32
	OnQuickZoomChanged               func(zoom float32)
	GetQuickBounds                   func() *model.SavedWindowBounds
	OnQuickBoundsChanged             func(b model.SavedWindowBounds)
	OnLastFormatColorsChange         func(colors model.LastFormatColors)
	OnRenderMarkdownCodeBlocksChange func(enabled bool)

	mu                       sync.Mutex
	diskMu                   sync.Mutex
	slotPending              [quickSlotCount]bool
	slotRev                  [quickSlotCount]uint64
	writeSeq                 [quickSlotCount]atomic.Uint64
	metaWriteSeq             atomic.Uint64
	win                      *mygo.Window
	initialized              bool
	visible                  bool
	activeSlot               int
	slots                    [quickSlotCount]string
	slotDisk                 [quickSlotCount]string
	slotDiskKnown            [quickSlotCount]bool
	slotFileEnsured          [quickSlotCount]bool
	names                    [quickSlotCount]string
	metaDirty                bool
	sessions                 [quickSlotCount]*editor.Session
	sessHost                 *quickSessionHost
	renaming                 bool
	renameBuf                string
	renameSelectAll          bool
	lastTrigger              time.Time
	wheelAccum               float32
	lastWheelEvent           time.Time
	lastWheelSwitch          time.Time
	aiDisabled               bool
	lastFormatColors         *model.LastFormatColors
	renderMarkdownCodeBlocks bool
	inlineAIRespond          func(ctx context.Context, ctxBefore, orig, draft, instruction string, onDelta func(string)) (string, error)
	zoom                     float32
	notice                   string
	savedFlash               bool
	noticeUntil              time.Time
	noticeSeq                uint64
	noticeTimer              *time.Timer
	savedBounds              *model.SavedWindowBounds
	boundsTimer              *time.Timer
	syncTimer                *time.Timer
	saveFlashAt              time.Time
}

// NewQuickNoteController creates a QuickNoteController backed by `dataDir/quick`.
// Disk loading and editor session construction happen lazily on first access so
// app startup never parses 5 Quick Note files before the main window opens.
func NewQuickNoteController(dataDir string, host model.WorkspaceHost, codec model.MarkdownCodec) *QuickNoteController {
	if codec == nil {
		codec = markdown.NewCodec()
	}
	q := &QuickNoteController{
		dataDir: dataDir,
		host:    host,
		codec:   codec,
		zoom:    1.0,
		names: [quickSlotCount]string{
			defaultQuickSlotName(0),
			defaultQuickSlotName(1),
			defaultQuickSlotName(2),
			defaultQuickSlotName(3),
			defaultQuickSlotName(4),
		},
	}
	q.sessHost = &quickSessionHost{q: q}
	return q
}

func (q *QuickNoteController) ensureInitializedLocked() {
	if q.initialized {
		return
	}
	q.initialized = true
	q.loadFromDisk()
	q.initSessionsLocked()
	if sess := q.sessions[q.activeSlot]; sess != nil {
		sess.EnsureEditorFocus()
	}
}

func (q *QuickNoteController) initSessionsLocked() {
	for i := 0; i < quickSlotCount; i++ {
		slotIdx := i
		doc := q.codec.Parse(q.slots[i])
		sess := editor.NewSession(q.slotFilePath(i), doc, q.codec, q.sessHost)
		sess.SetMinimal(true)
		sess.SetDataDir(q.dataDir)
		sess.SetAIEnabled(!q.aiDisabled)
		sess.SetLastFormatColors(q.lastFormatColors)
		sess.OnLastFormatColorsChange = func(colors model.LastFormatColors) {
			cp := colors
			q.mu.Lock()
			q.lastFormatColors = &cp
			sessions := q.sessions
			cb := q.OnLastFormatColorsChange
			q.mu.Unlock()
			for _, other := range sessions {
				if other != nil && other != sess {
					other.SetLastFormatColors(&cp)
				}
			}
			if cb != nil {
				cb(cp)
			}
		}
		sess.SetRenderMarkdownCodeBlocks(q.renderMarkdownCodeBlocks)
		sess.OnRenderMarkdownCodeBlocksChange = func(enabled bool) {
			q.mu.Lock()
			q.renderMarkdownCodeBlocks = enabled
			sessions := q.sessions
			cb := q.OnRenderMarkdownCodeBlocksChange
			q.mu.Unlock()
			for _, other := range sessions {
				if other != nil && other != sess {
					other.SetRenderMarkdownCodeBlocks(enabled)
				}
			}
			if cb != nil {
				cb(enabled)
			}
		}
		sess.SetInlineAIStreamResponder(q.inlineAIRespond)
		sess.OnPickImages = func(blockID model.BlockID, replace bool) {
			q.pickImagesForSlot(slotIdx, blockID, replace)
		}
		q.sessions[i] = sess
	}
}

// SetLastFormatColors updates the remembered text/background colors across all Quick Note slots.
func (q *QuickNoteController) SetLastFormatColors(colors *model.LastFormatColors) {
	var cp *model.LastFormatColors
	if colors != nil {
		c := *colors
		cp = &c
	}
	q.mu.Lock()
	q.lastFormatColors = cp
	sessions := q.sessions
	q.mu.Unlock()
	for _, sess := range sessions {
		if sess != nil {
			sess.SetLastFormatColors(cp)
		}
	}
}

// SetRenderMarkdownCodeBlocks updates the Markdown code block rendering preference across all Quick Note slots.
func (q *QuickNoteController) SetRenderMarkdownCodeBlocks(enabled bool) {
	q.mu.Lock()
	q.renderMarkdownCodeBlocks = enabled
	sessions := q.sessions
	q.mu.Unlock()
	for _, sess := range sessions {
		if sess != nil {
			sess.SetRenderMarkdownCodeBlocks(enabled)
		}
	}
	q.Invalidate()
}

// SetInlineAIStreamResponder configures the Inline AI responder for all Quick Note editor slots.
func (q *QuickNoteController) SetInlineAIStreamResponder(fn func(ctx context.Context, ctxBefore, orig, draft, instruction string, onDelta func(string)) (string, error)) {
	q.mu.Lock()
	q.inlineAIRespond = fn
	sessions := q.sessions
	q.mu.Unlock()
	for _, sess := range sessions {
		if sess != nil {
			sess.SetInlineAIStreamResponder(fn)
		}
	}
}

// SetAIEnabled updates the AI controls in every Quick Note slot.
func (q *QuickNoteController) SetAIEnabled(enabled bool) {
	q.mu.Lock()
	q.aiDisabled = !enabled
	sessions := q.sessions
	q.mu.Unlock()
	for _, sess := range sessions {
		if sess != nil {
			sess.SetAIEnabled(enabled)
		}
	}
	q.Invalidate()
}

// Undo may report clean against the previous saved revision while a newer
// write is in flight. Keep its replacement pending until disk confirms it.
func (q *QuickNoteController) prepareSlotWriteLocked(slot int) bool {
	sess := q.sessions[slot]
	if sess == nil || (!sess.Dirty() && !q.slotPending[slot]) {
		return false
	}
	if sess.Dirty() || sess.DocRev() != q.slotRev[slot] {
		q.slots[slot] = q.codec.Serialize(sess.Doc())
		q.slotRev[slot] = sess.DocRev()
	}
	if !q.slotPending[slot] && q.slotDiskKnown[slot] && q.slotDisk[slot] == q.slots[slot] {
		sess.MarkSavedIfUnchanged(q.slotRev[slot], q.slots[slot])
		return false
	}
	return true
}

func (q *QuickNoteController) syncSessionToDiskLocked(slot int) error {
	if !q.prepareSlotWriteLocked(slot) {
		return nil
	}
	if err := q.saveSlotLocked(slot); err != nil {
		q.notice, q.savedFlash = err.Error(), false
		return err
	}
	q.sessions[slot].MarkSavedIfUnchanged(q.slotRev[slot], q.slots[slot])
	return nil
}

func defaultQuickSlotName(slot int) string {
	if slot == 0 {
		return theme.Tr("灵感", "Ideas")
	}
	return ""
}

func isDefaultQuickSlotName(slot int, name string) bool {
	trimmed := strings.TrimSpace(name)
	return trimmed == "" ||
		isLegacyAutoQuickSlotName(slot, trimmed) ||
		(slot == 0 && (trimmed == "灵感" || trimmed == "Ideas"))
}

// isLegacyAutoQuickSlotName matches the "速记 N" names earlier versions wrote to
// names.json for every slot; they load as unnamed (slot 0 keeps its default).
func isLegacyAutoQuickSlotName(slot int, name string) bool {
	trimmed := strings.TrimSpace(name)
	return trimmed == fmt.Sprintf("速记 %d", slot+1) || trimmed == fmt.Sprintf("Quick %d", slot+1)
}

func (q *QuickNoteController) quickDir() string {
	if strings.TrimSpace(q.dataDir) == "" {
		return ""
	}
	return filepath.Join(q.dataDir, "quick")
}

func (q *QuickNoteController) slotFilePath(slot int) string {
	dir := q.quickDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, fmt.Sprintf("slot-%d.md", slot+1))
}

func (q *QuickNoteController) ensureSlotFileLocked(slot int) {
	if slot < 0 || slot >= quickSlotCount || q.slotFileEnsured[slot] {
		return
	}
	p := q.slotFilePath(slot)
	if p == "" {
		return
	}
	q.slotFileEnsured[slot] = true
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
		_ = f.Close()
		q.slotDisk[slot] = ""
		q.slotDiskKnown[slot] = true
	}
}

func (q *QuickNoteController) ensureSlotFileAsyncLocked(slot int) {
	if slot < 0 || slot >= quickSlotCount || q.slotFileEnsured[slot] {
		return
	}
	p := q.slotFilePath(slot)
	if p == "" {
		return
	}
	q.slotFileEnsured[slot] = true
	go func() {
		q.diskMu.Lock()
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			err = f.Close()
		}
		q.diskMu.Unlock()

		q.mu.Lock()
		defer q.mu.Unlock()
		if err == nil && !q.slotDiskKnown[slot] && !q.slotPending[slot] {
			q.slotDisk[slot] = ""
			q.slotDiskKnown[slot] = true
		} else if err != nil && !errors.Is(err, os.ErrExist) {
			q.slotFileEnsured[slot] = false
		}
	}()
}

func (q *QuickNoteController) syncSessionToDiskAsyncLocked(slot int) {
	if q.win == nil {
		q.syncSessionToDiskLocked(slot)
		return
	}
	if !q.prepareSlotWriteLocked(slot) {
		return
	}
	sess := q.sessions[slot]
	content := q.slots[slot]
	rev := q.slotRev[slot]
	seq := q.writeSeq[slot].Add(1)
	q.slotPending[slot] = true
	go func() {
		err := q.writeSlotFile(slot, content, seq)
		// Never wait for the controller or the main thread under diskMu.
		mygo.RunOnMain(func() {
			q.mu.Lock()
			defer q.mu.Unlock()
			if q.writeSeq[slot].Load() != seq || q.sessions[slot] != sess {
				return
			}
			if err != nil {
				q.notice, q.savedFlash = err.Error(), false
				return
			}
			q.confirmSlotWriteLocked(slot)
			if !sess.MarkSavedIfUnchanged(rev, content) {
				sess.SyncDiskSavedMarkdown(content)
				if sess.Dirty() {
					q.syncSessionToDiskAsyncLocked(slot)
				}
			}
		})
	}()
}

func (q *QuickNoteController) saveMetaAsyncLocked() {
	meta := quickMeta{Names: append([]string(nil), q.names[:]...), Active: q.activeSlot}
	seq := q.metaWriteSeq.Add(1)
	go func() {
		if err := q.writeMeta(meta, seq); err != nil {
			return
		}
		q.mu.Lock()
		if q.metaWriteSeq.Load() == seq {
			q.metaDirty = false
		}
		q.mu.Unlock()
	}()
}

func (q *QuickNoteController) loadFromDisk() {
	dir := q.quickDir()
	if dir == "" {
		return
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "names.json")); err == nil {
		var meta quickMeta
		if json.Unmarshal(raw, &meta) == nil {
			for i := 0; i < quickSlotCount; i++ {
				if i >= len(meta.Names) {
					continue
				}
				switch name := strings.TrimSpace(meta.Names[i]); {
				case !isLegacyAutoQuickSlotName(i, name):
					q.names[i] = name
				case i > 0:
					q.names[i] = ""
				}
			}
			if meta.Active >= 0 && meta.Active < quickSlotCount {
				q.activeSlot = meta.Active
			}
		}
	}
	for i := 0; i < quickSlotCount; i++ {
		if b, err := os.ReadFile(q.slotFilePath(i)); err == nil {
			q.slots[i] = string(b)
			q.slotDisk[i] = q.slots[i]
			q.slotDiskKnown[i] = true
			q.slotFileEnsured[i] = true
		}
	}
	q.ensureSlotFileLocked(q.activeSlot)
}

func (q *QuickNoteController) saveMetaLocked() error {
	meta := quickMeta{Names: q.names[:], Active: q.activeSlot}
	if err := q.writeMeta(meta, q.metaWriteSeq.Add(1)); err != nil {
		return err
	}
	q.metaDirty = false
	return nil
}

func (q *QuickNoteController) writeMeta(meta quickMeta, seq uint64) error {
	dir := q.quickDir()
	if dir == "" {
		return errors.New("missing Quick Note data directory")
	}
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	q.diskMu.Lock()
	defer q.diskMu.Unlock()
	if q.metaWriteSeq.Load() != seq {
		return nil
	}
	return files.WriteFileAtomic(filepath.Join(dir, "names.json"), b, 0o644)
}

func (q *QuickNoteController) saveSlotLocked(slot int) error {
	q.slotPending[slot] = true
	if err := q.writeSlotFile(slot, q.slots[slot], q.writeSeq[slot].Add(1)); err != nil {
		return err
	}
	q.confirmSlotWriteLocked(slot)
	return nil
}

func (q *QuickNoteController) confirmSlotWriteLocked(slot int) {
	q.slotDisk[slot] = q.slots[slot]
	q.slotDiskKnown[slot] = true
	q.slotFileEnsured[slot] = true
	q.slotPending[slot] = false
}

func (q *QuickNoteController) writeSlotFile(slot int, content string, seq uint64) error {
	p := q.slotFilePath(slot)
	if p == "" {
		return errors.New("missing Quick Note data directory")
	}
	q.diskMu.Lock()
	defer q.diskMu.Unlock()
	if q.writeSeq[slot].Load() != seq {
		return nil
	}
	_, err := files.WriteNoteAtomic(p, content)
	return err
}

func isFiniteFloat32(vals ...float32) bool {
	for _, v := range vals {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

func displayWorkArea(d mygo.Display) mygo.Rectangle {
	if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		return d.WorkArea
	}
	return d.Bounds
}

func displayOverlapArea(a, b mygo.Rectangle) int64 {
	x1 := max(a.X, b.X)
	y1 := max(a.Y, b.Y)
	x2 := min(a.X+a.Width, b.X+b.Width)
	y2 := min(a.Y+a.Height, b.Y+b.Height)
	if x2 <= x1 || y2 <= y1 {
		return 0
	}
	return int64(x2-x1) * int64(y2-y1)
}

func findDisplayForSavedBounds(saved model.SavedWindowBounds, displays []mygo.Display) (mygo.Display, bool) {
	if len(displays) == 0 {
		return mygo.Display{}, false
	}
	if saved.DisplayID != nil {
		wantID := *saved.DisplayID
		for _, d := range displays {
			if uint32(d.ID) == wantID {
				return d, true
			}
		}
	} else {
		r := mygo.Rectangle{
			X:      int(math.Round(float64(saved.X))),
			Y:      int(math.Round(float64(saved.Y))),
			Width:  int(math.Round(float64(saved.Width))),
			Height: int(math.Round(float64(saved.Height))),
		}
		var bestArea int64
		var best mygo.Display
		for _, d := range displays {
			area := displayOverlapArea(displayWorkArea(d), r)
			if area > bestArea {
				bestArea = area
				best = d
			}
		}
		if bestArea > 0 {
			return best, true
		}
	}
	for _, d := range displays {
		if d.Primary {
			return d, true
		}
	}
	return displays[0], true
}

func resolveQuickWindowBoundsFromDisplays(saved *model.SavedWindowBounds, displays []mygo.Display, cursor *mygo.Point) (mygo.Rectangle, bool) {
	return resolveFloatingWindowBoundsFromDisplays(saved, displays, cursor, quickDefaultWidth, quickDefaultHeight, quickMinWidth, quickMinHeight)
}

func resolveFloatingWindowBoundsFromDisplays(saved *model.SavedWindowBounds, displays []mygo.Display, cursor *mygo.Point, defaultW, defaultH, minW, minH int) (mygo.Rectangle, bool) {
	if saved != nil &&
		isFiniteFloat32(saved.X, saved.Y, saved.Width, saved.Height) &&
		saved.Width > 0 && saved.Height > 0 {
		width := max(saved.Width, float32(minW))
		height := max(saved.Height, float32(minH))
		x := saved.X
		y := saved.Y

		if d, ok := findDisplayForSavedBounds(*saved, displays); ok {
			area := displayWorkArea(d)
			dx, dy := float32(area.X), float32(area.Y)
			dw, dh := float32(area.Width), float32(area.Height)
			if dw >= float32(minW) {
				width = min(width, dw)
			}
			if dh >= float32(minH) {
				height = min(height, dh)
			}
			minX := dx - width + 80
			maxX := max(dx+dw-80, minX)
			minY := dy
			maxY := max(dy+dh-60, minY)
			x = min(max(x, minX), maxX)
			y = min(max(y, minY), maxY)
		}

		return mygo.Rectangle{
			X:      int(math.Round(float64(x))),
			Y:      int(math.Round(float64(y))),
			Width:  int(math.Round(float64(width))),
			Height: int(math.Round(float64(height))),
		}, true
	}

	if len(displays) > 0 {
		target := displays[0]
		found := false
		if cursor != nil {
			for _, d := range displays {
				b := d.Bounds
				if cursor.X >= b.X && cursor.X < b.X+b.Width && cursor.Y >= b.Y && cursor.Y < b.Y+b.Height {
					target = d
					found = true
					break
				}
			}
		}
		if !found {
			for _, d := range displays {
				if d.Primary {
					target = d
					break
				}
			}
		}
		area := displayWorkArea(target)
		if area.Width > 0 && area.Height > 0 {
			w := min(defaultW, max(area.Width, minW))
			h := min(defaultH, max(area.Height, minH))
			return mygo.Rectangle{
				X:      area.X + max((area.Width-w)/2, 0),
				Y:      area.Y + max((area.Height-h)/2, 0),
				Width:  w,
				Height: h,
			}, false
		}
	}

	return mygo.Rectangle{Width: defaultW, Height: defaultH}, false
}

// Restore the initial layout on the window's display, even when the pointer is elsewhere.
func resetFloatingWindowBounds(win *mygo.Window, width, height, minW, minH int, persist func(*mygo.Window)) {
	if win == nil || !mygo.App.IsReady() {
		return
	}
	display := mygo.Screen.DisplayMatching(win.Bounds())
	rect, _ := resolveFloatingWindowBoundsFromDisplays(nil, []mygo.Display{display}, nil, width, height, minW, minH)
	win.SetBounds(rect)
	persist(win)
}

func isRectVisibleOnDisplays(r mygo.Rectangle, displays []mygo.Display) bool {
	if len(displays) == 0 {
		return true
	}
	for _, d := range displays {
		a := displayWorkArea(d)
		iw := min(a.X+a.Width, r.X+r.Width) - max(a.X, r.X)
		ih := min(a.Y+a.Height, r.Y+r.Height) - max(a.Y, r.Y)
		if iw >= min(80, r.Width) && ih >= min(60, r.Height) {
			return true
		}
	}
	return false
}

func captureQuickWindowBounds(win *mygo.Window) (model.SavedWindowBounds, bool) {
	return captureFloatingWindowBounds(win, 320, 260)
}

func captureFloatingWindowBounds(win *mygo.Window, minW, minH int) (model.SavedWindowBounds, bool) {
	if win == nil {
		return model.SavedWindowBounds{}, false
	}
	r := win.Bounds()
	if r.Width < minW || r.Height < minH {
		return model.SavedWindowBounds{}, false
	}
	b := model.SavedWindowBounds{
		X:      float32(r.X),
		Y:      float32(r.Y),
		Width:  float32(r.Width),
		Height: float32(r.Height),
	}
	if mygo.App.IsReady() {
		d := mygo.Screen.DisplayMatching(r)
		if d.ID != 0 || d.Bounds.Width > 0 {
			did := uint32(d.ID)
			b.DisplayID = &did
		}
	}
	return b, true
}

func (q *QuickNoteController) currentSavedBounds() *model.SavedWindowBounds {
	q.mu.Lock()
	var cached *model.SavedWindowBounds
	if q.savedBounds != nil {
		cp := *q.savedBounds
		cached = &cp
	}
	getFn := q.GetQuickBounds
	q.mu.Unlock()
	if cached != nil {
		return cached
	}
	if getFn != nil {
		return getFn()
	}
	return nil
}

func (q *QuickNoteController) resolveBounds() (mygo.Rectangle, bool) {
	saved := q.currentSavedBounds()
	if !mygo.App.IsReady() {
		return resolveQuickWindowBoundsFromDisplays(saved, nil, nil)
	}
	displays := mygo.Screen.Displays()
	pt := mygo.Screen.CursorScreenPoint()
	return resolveQuickWindowBoundsFromDisplays(saved, displays, &pt)
}

func quickBoundsEqual(a, b *model.SavedWindowBounds) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.X != b.X || a.Y != b.Y || a.Width != b.Width || a.Height != b.Height ||
		a.Maximized != b.Maximized || a.Fullscreen != b.Fullscreen {
		return false
	}
	if a.DisplayID == nil || b.DisplayID == nil {
		return a.DisplayID == nil && b.DisplayID == nil
	}
	return *a.DisplayID == *b.DisplayID
}

func (q *QuickNoteController) persistBoundsNow(win *mygo.Window) {
	b, ok := captureQuickWindowBounds(win)
	if !ok {
		return
	}
	q.mu.Lock()
	prev := q.savedBounds
	getBounds := q.GetQuickBounds
	if prev == nil && getBounds != nil {
		prev = getBounds()
	}
	if quickBoundsEqual(prev, &b) {
		q.mu.Unlock()
		return
	}
	cp := b
	if b.DisplayID != nil {
		did := *b.DisplayID
		cp.DisplayID = &did
	}
	q.savedBounds = &cp
	onBounds := q.OnQuickBoundsChanged
	q.mu.Unlock()
	if onBounds != nil {
		onBounds(cp)
	}
}

func (q *QuickNoteController) scheduleSaveBounds() {
	q.mu.Lock()
	if !q.visible || q.win == nil {
		q.mu.Unlock()
		return
	}
	if q.boundsTimer != nil {
		q.boundsTimer.Reset(quickBoundsDebounce)
		q.mu.Unlock()
		return
	}
	q.boundsTimer = time.AfterFunc(quickBoundsDebounce, func() {
		mygo.RunOnMain(func() {
			q.mu.Lock()
			q.boundsTimer = nil
			vis := q.visible
			w := q.win
			q.mu.Unlock()
			if vis && w != nil {
				q.persistBoundsNow(w)
			}
		})
	})
	q.mu.Unlock()
}

// AttachDesktop registers the standalone floating Quick Note panel window.
// Red-light close is intercepted as Hide() so the main window is unaffected.
func (q *QuickNoteController) AttachDesktop() {
	q.mu.Lock()
	already := q.win != nil
	q.mu.Unlock()
	if already {
		return
	}

	create := func() {
		q.mu.Lock()
		if q.win != nil {
			q.mu.Unlock()
			return
		}
		q.ensureInitializedLocked()
		q.mu.Unlock()

		rect, hasExplicit := q.resolveBounds()

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:             theme.Tr("速记", "Quick note"),
			X:                 rect.X,
			Y:                 rect.Y,
			Width:             rect.Width,
			Height:            rect.Height,
			MinWidth:          quickMinWidth,
			MinHeight:         quickMinHeight,
			Hidden:            true,
			Panel:             quickWindowUsesPanel,
			AlwaysOnTop:       true,
			SkipTaskbar:       true,
			DisableMinimize:   true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			TitleBarStyle:     mygo.TitleBarHidden,
			HideWindowButtons: true,
			BackgroundColor:   "light-dark(#ffffff, #181818)",
			Content:           ui.View(q.RenderView),
			Page:              mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
		})
		if hasExplicit || rect.X != 0 || rect.Y != 0 {
			win.SetBounds(rect)
		}
		configureQuickWindow(win)
		win.OnFocus(func() {
			EnsureWindowSurfaceFocus(win)
			q.mu.Lock()
			sess := q.sessions[q.activeSlot]
			q.mu.Unlock()
			if sess != nil {
				sess.EnsureEditorFocus()
			}
			win.Invalidate()
		})
		win.OnMove(func() { q.scheduleSaveBounds() })
		win.OnResize(func() { q.scheduleSaveBounds() })
		win.OnFileDrop(func(e *mygo.FileDropEvent) {
			if e != nil && len(e.Paths) > 0 {
				q.ImportDroppedFiles(e.Paths)
			}
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			if IsAppQuitting() {
				return
			}
			e.PreventDefault()
			q.Hide()
		})
		win.OnClosed(func() {
			q.mu.Lock()
			if q.win == win {
				q.win = nil
				q.visible = false
			}
			q.mu.Unlock()
		})

		q.mu.Lock()
		q.win = win
		vis := q.visible
		q.mu.Unlock()
		if vis {
			showAndFocusQuickWindow(win)
		}
	}

	if mygo.App.IsReady() {
		create()
	} else {
		mygo.App.WhenReady(create)
	}
}

// Invalidate requests a redraw of the Quick Note window and refreshes its localized title.
func (q *QuickNoteController) Invalidate() {
	q.mu.Lock()
	win := q.win
	q.mu.Unlock()
	if win != nil {
		win.Invalidate()
	}
}

// RefreshStyle updates the Quick Note window title and invalidates its surface after theme/font changes.
func (q *QuickNoteController) RefreshStyle() {
	q.mu.Lock()
	win := q.win
	q.mu.Unlock()
	if win != nil {
		win.SetTitle(theme.Tr("速记", "Quick note"))
		win.Invalidate()
	}
}

// IsVisible reports whether the Quick Note panel is currently visible.
func (q *QuickNoteController) IsVisible() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.visible
}

// IsFocused reports whether the Quick Note panel currently has keyboard focus.
func (q *QuickNoteController) IsFocused() bool {
	q.mu.Lock()
	win := q.win
	vis := q.visible
	q.mu.Unlock()
	return vis && win != nil && win.IsFocused()
}

// Show displays and focuses the Quick Note panel, restoring/clamping its cross-screen bounds.
func (q *QuickNoteController) Show() {
	if q.OnShowRequested != nil {
		q.OnShowRequested()
	}
	q.mu.Lock()
	q.ensureInitializedLocked()
	q.visible = true
	q.ensureSlotFileAsyncLocked(q.activeSlot)
	sess := q.sessions[q.activeSlot]
	win := q.win
	q.mu.Unlock()

	if sess != nil {
		sess.EnsureEditorFocus()
	}
	if win == nil && mygo.App.IsReady() {
		q.AttachDesktop()
		return
	}
	if win != nil {
		rect, hasExplicit := q.resolveBounds()
		cur := win.Bounds()
		offScreen := mygo.App.IsReady() && !isRectVisibleOnDisplays(cur, mygo.Screen.Displays())
		if offScreen || hasExplicit && (absInt(cur.X-rect.X) > 2 || absInt(cur.Y-rect.Y) > 2 || absInt(cur.Width-rect.Width) > 2 || absInt(cur.Height-rect.Height) > 2) {
			win.SetBounds(rect)
		}
		showAndFocusQuickWindow(win)
		win.Invalidate()
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Hide flushes the active slot and hides the Quick Note panel without closing the app.
func (q *QuickNoteController) Hide() {
	q.mu.Lock()
	if !q.initialized {
		q.visible = false
		q.mu.Unlock()
		return
	}
	wasVisible := q.visible
	q.visible = false
	if q.boundsTimer != nil {
		q.boundsTimer.Stop()
		q.boundsTimer = nil
	}
	if q.syncTimer != nil {
		q.syncTimer.Stop()
		q.syncTimer = nil
	}
	win := q.win
	q.mu.Unlock()

	if win != nil {
		if wasVisible {
			q.persistBoundsNow(win)
		}
		win.Hide()
	}

	q.mu.Lock()
	if win != nil {
		q.syncSessionToDiskAsyncLocked(q.activeSlot)
		if q.metaDirty {
			q.saveMetaAsyncLocked()
		}
	} else {
		q.syncSessionToDiskLocked(q.activeSlot)
		if q.metaDirty {
			q.saveMetaLocked()
		}
	}
	q.mu.Unlock()
	if wasVisible && q.OnHidden != nil {
		q.OnHidden()
	}
}

// Flush supersedes unconfirmed writes, including callbacks still queued on
// the main thread. Never wait here for a main-thread callback to run.
func (q *QuickNoteController) Flush() error {
	q.mu.Lock()
	if !q.initialized {
		q.mu.Unlock()
		return nil
	}
	if q.boundsTimer != nil {
		q.boundsTimer.Stop()
		q.boundsTimer = nil
	}
	if q.syncTimer != nil {
		q.syncTimer.Stop()
		q.syncTimer = nil
	}
	var saveErr error
	for i := range q.sessions {
		saveErr = errors.Join(saveErr, q.syncSessionToDiskLocked(i))
	}
	if q.metaDirty {
		saveErr = errors.Join(saveErr, q.saveMetaLocked())
	}
	win := q.win
	vis := q.visible
	q.mu.Unlock()

	if win != nil && vis {
		q.persistBoundsNow(win)
	}
	return saveErr
}

// Toggle toggles the Quick Note panel: if already visible AND focused (or in headless mode),
// hides it; if visible in the background without focus, brings it to focus (matching thinkly-fast).
func (q *QuickNoteController) Toggle() {
	q.mu.Lock()
	vis := q.visible
	win := q.win
	q.mu.Unlock()

	if !vis {
		q.Show()
		return
	}
	if win != nil && mygo.App.IsReady() && (!win.IsVisible() || !win.IsFocused()) {
		q.Show()
		return
	}
	q.Hide()
}

// TriggerHotkey toggles the panel with a built-in 180ms debounce window.
// Returns false when called again within 180ms of the previous accepted trigger.
func (q *QuickNoteController) TriggerHotkey() bool {
	now := time.Now()
	q.mu.Lock()
	if !q.lastTrigger.IsZero() && now.Sub(q.lastTrigger) < quickHotkeyDebounce {
		q.mu.Unlock()
		return false
	}
	q.lastTrigger = now
	q.mu.Unlock()

	q.Toggle()
	return true
}

// Session returns the minimal block editor Session for the active Quick Note slot.
func (q *QuickNoteController) Session() *editor.Session {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitializedLocked()
	return q.sessions[q.activeSlot]
}

// OpenFind triggers find or find-and-replace in the active Quick Note slot.
func (q *QuickNoteController) OpenFind(replace bool) {
	q.mu.Lock()
	q.ensureInitializedLocked()
	sess := q.sessions[q.activeSlot]
	win := q.win
	q.mu.Unlock()
	if sess == nil {
		return
	}
	if replace {
		sess.OpenFindReplace()
	} else if !sess.OpenMindMapFind() {
		sess.ToggleFind()
	}
	if win != nil {
		win.Invalidate()
	}
}

// HandleZoomShortcut routes zoom shortcuts to a focused MindMap block in the
// active Quick Note slot first, falling back to Quick Note panel zoom.
func (q *QuickNoteController) HandleZoomShortcut(mode int) {
	q.mu.Lock()
	sess := q.sessions[q.activeSlot]
	win := q.win
	q.mu.Unlock()
	// A focused map also resets, but must not swallow the window reset.
	mapHandled := sess != nil && sess.HandleMindMapZoom(mode)
	if mapHandled && mode != 0 {
		if win != nil {
			win.Invalidate()
		}
		return
	}
	switch {
	case mode > 0:
		q.StepZoom(quickStepZoomPct)
	case mode < 0:
		q.StepZoom(-quickStepZoomPct)
	default:
		q.ResetZoom()
	}
}

// Text returns the Markdown text of the currently active Quick Note slot.
func (q *QuickNoteController) Text() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitializedLocked()
	q.syncSessionToDiskLocked(q.activeSlot)
	return q.slots[q.activeSlot]
}

// SetText updates the active Quick Note slot text, refreshes its block editor, and persists it to disk.
func (q *QuickNoteController) SetText(s string) {
	q.mu.Lock()
	q.ensureInitializedLocked()
	slot := q.activeSlot
	q.slots[slot] = s
	if sess := q.sessions[slot]; sess != nil {
		sess.SetDoc(q.codec.Parse(s))
		q.slotRev[slot] = sess.DocRev()
		sess.EnsureEditorFocus()
	}
	if err := q.saveSlotLocked(slot); err != nil {
		q.notice, q.savedFlash = err.Error(), false
	}
	win := q.win
	q.mu.Unlock()

	if win != nil {
		win.Invalidate()
	}
}

// ActiveSlot returns the currently selected Quick Note slot index (0..4).
func (q *QuickNoteController) ActiveSlot() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ensureInitializedLocked()
	return q.activeSlot
}

// ImportDroppedFiles imports local images, videos, and arbitrary attachment files into the active Quick Note slot.
func (q *QuickNoteController) ImportDroppedFiles(paths []string) int {
	q.mu.Lock()
	q.ensureInitializedLocked()
	slot := q.activeSlot
	q.ensureSlotFileLocked(slot)
	sess := q.sessions[slot]
	win := q.win
	q.mu.Unlock()

	if sess == nil {
		return 0
	}
	n := sess.ImportFiles(paths, 0, false)
	if n > 0 {
		q.mu.Lock()
		q.syncSessionToDiskLocked(slot)
		q.mu.Unlock()
		if win != nil {
			win.Invalidate()
		}
	}
	return n
}

// ImportDroppedImages imports local image files into the active Quick Note slot.
func (q *QuickNoteController) ImportDroppedImages(paths []string) int {
	q.mu.Lock()
	q.ensureInitializedLocked()
	slot := q.activeSlot
	q.ensureSlotFileLocked(slot)
	sess := q.sessions[slot]
	win := q.win
	q.mu.Unlock()

	if sess == nil {
		return 0
	}
	n := sess.ImportImageFiles(paths, 0, false)
	if n > 0 {
		q.mu.Lock()
		q.syncSessionToDiskLocked(slot)
		q.mu.Unlock()
		if win != nil {
			win.Invalidate()
		}
	}
	return n
}

func (q *QuickNoteController) pickImagesForSlot(slot int, blockID model.BlockID, replace bool) {
	if !mygo.App.IsReady() {
		return
	}
	q.mu.Lock()
	win := q.win
	q.mu.Unlock()
	go func() {
		paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
			Title:    theme.Tr("导入图片", "Import image"),
			Multiple: true,
			Filters: []mygo.FileFilter{
				{
					Name:       theme.Tr("图片", "Images"),
					Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif"},
				},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		mygo.RunOnMain(func() {
			q.mu.Lock()
			q.ensureSlotFileLocked(slot)
			sess := q.sessions[slot]
			win := q.win
			q.mu.Unlock()
			if sess == nil {
				return
			}
			if sess.ImportImageFiles(paths, blockID, replace) > 0 {
				q.mu.Lock()
				q.syncSessionToDiskLocked(slot)
				q.mu.Unlock()
				if win != nil {
					focusQuickWindow(win)
					win.Invalidate()
				}
			}
		})
	}()
}

// OnWheelScroll switches Quick Note slots from standard vertical/horizontal scroll deltas
// (mygo ui.InputScroll convention: positive DY scrolls down -> next slot; negative DY -> previous slot).
func (q *QuickNoteController) OnWheelScroll(delta float32) int {
	return q.OnShiftScroll(-delta)
}

// OnShiftScroll accumulates scroll deltas (16px threshold, 160ms cooldown)
// and switches slots: negative delta advances to the next slot, positive moves to the previous one.
func (q *QuickNoteController) OnShiftScroll(delta float32) int {
	if math.Abs(float64(delta)) < 0.5 {
		return q.ActiveSlot()
	}
	now := time.Now()
	q.mu.Lock()
	expired := !q.lastWheelEvent.IsZero() && now.Sub(q.lastWheelEvent) > 180*time.Millisecond
	if expired || (q.wheelAccum != 0 && delta*q.wheelAccum < 0) {
		q.wheelAccum = 0
	}
	q.lastWheelEvent = now
	if !q.lastWheelSwitch.IsZero() && now.Sub(q.lastWheelSwitch) < 160*time.Millisecond {
		active := q.activeSlot
		q.mu.Unlock()
		return active
	}
	q.wheelAccum += delta
	if math.Abs(float64(q.wheelAccum)) < 16 {
		active := q.activeSlot
		q.mu.Unlock()
		return active
	}
	step := 1
	if q.wheelAccum > 0 {
		step = quickSlotCount - 1
	}
	q.wheelAccum = 0
	q.lastWheelSwitch = now
	next := (q.activeSlot + step) % quickSlotCount
	q.mu.Unlock()

	q.switchSlot(next)
	return next
}

func (q *QuickNoteController) switchSlot(slot int) {
	if slot < 0 || slot >= quickSlotCount {
		return
	}
	q.mu.Lock()
	q.ensureInitializedLocked()
	q.finishRenameLocked(true)
	if q.activeSlot != slot {
		q.syncSessionToDiskAsyncLocked(q.activeSlot)
		q.activeSlot = slot
		q.metaDirty = true
		q.ensureSlotFileAsyncLocked(slot)
		q.noticeSeq++
		if q.noticeTimer != nil {
			q.noticeTimer.Stop()
			q.noticeTimer = nil
		}
		q.notice = ""
		q.savedFlash = false
		q.noticeUntil = time.Time{}
		q.saveMetaAsyncLocked()
	}
	sess := q.sessions[slot]
	win := q.win
	q.mu.Unlock()

	if sess != nil {
		sess.EnsureEditorFocus()
	}
	if win != nil {
		win.Invalidate()
	}
}

// IsRenaming reports whether the active slot's header name is being edited inline.
func (q *QuickNoteController) IsRenaming() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.renaming
}

func (q *QuickNoteController) beginRename() {
	q.mu.Lock()
	q.renaming = true
	q.renameBuf = q.names[q.activeSlot]
	q.renameSelectAll = true
	q.mu.Unlock()
	q.Invalidate()
}

func (q *QuickNoteController) finishRenameLocked(save bool) {
	if !q.renaming {
		return
	}
	if save {
		q.names[q.activeSlot] = strings.TrimSpace(q.renameBuf)
		q.metaDirty = true
		q.saveMetaLocked()
	}
	q.renaming = false
	q.renameBuf = ""
	q.renameSelectAll = false
}

// commitRename leaves inline rename mode and hands the keyboard back to the editor.
func (q *QuickNoteController) commitRename(save bool) {
	q.mu.Lock()
	if !q.renaming {
		q.mu.Unlock()
		return
	}
	q.finishRenameLocked(save)
	sess := q.sessions[q.activeSlot]
	q.mu.Unlock()
	if sess != nil {
		sess.EnsureEditorFocus()
	}
	q.Invalidate()
}

func (q *QuickNoteController) slotHasContentLocked(slot int) bool {
	if sess := q.sessions[slot]; sess != nil {
		return hasNonEmptyQuickDoc(sess.Doc())
	}
	return strings.TrimSpace(q.slots[slot]) != ""
}

func hasNonEmptyQuickDoc(doc *model.Doc) bool {
	if doc == nil || len(doc.Blocks) == 0 {
		return false
	}
	if len(doc.Blocks) > 1 {
		return true
	}
	b := doc.Blocks[0]
	if strings.TrimSpace(b.PlainText()) != "" {
		return true
	}
	switch b.Kind {
	case model.BlockImage, model.BlockDivider, model.BlockTable, model.BlockCode, model.BlockRawHTML:
		return true
	}
	return false
}

// SaveToNotebook exports the active slot's Markdown as a new note inside the active notebook.
func (q *QuickNoteController) SaveToNotebook() (string, error) {
	q.mu.Lock()
	q.ensureInitializedLocked()
	slot := q.activeSlot
	if err := q.syncSessionToDiskLocked(slot); err != nil {
		q.mu.Unlock()
		q.setNotice(err.Error(), false)
		return "", err
	}
	name := q.names[slot]
	raw := q.slots[slot]
	sess := q.sessions[slot]
	rev, seq := sess.DocRev(), q.writeSeq[slot].Load()
	doc := sess.Doc().Clone()
	q.mu.Unlock()

	if strings.TrimSpace(raw) == "" {
		msg := theme.Tr("速记为空，无需保存", "Quick note is empty")
		q.setNotice(msg, false)
		return "", errors.New(msg)
	}

	folder := q.targetNotebookFolder()
	if folder == "" {
		msg := theme.Tr("请先在主窗口选择文件夹", "Choose a folder in the main window first")
		q.setNotice(msg, false)
		return "", errors.New(msg)
	}

	path := q.slotFilePath(slot)
	before, err := os.Lstat(path)
	if err != nil {
		q.setNotice(err.Error(), false)
		return "", err
	}
	if err := q.copyReferencedAssetsToNotebook(doc, folder); err != nil {
		q.setNotice(err.Error(), false)
		return "", err
	}

	title := quickNoteTitle(slot, name, raw)
	outPath, err := q.createUniqueQuickNoteFile(folder, title, raw)
	if err != nil {
		q.setNotice(err.Error(), false)
		return "", err
	}

	// A newer edit, slot switch or replacement during export must survive.
	q.mu.Lock()
	if q.activeSlot == slot && q.sessions[slot] == sess && sess.DocRev() == rev && q.writeSeq[slot].Load() == seq {
		q.writeSeq[slot].Add(1)
		q.diskMu.Lock()
		_, _, _, err = files.WriteNoteConditionalFingerprintChecked(path, "", files.TextFingerprint(raw, false), before)
		q.diskMu.Unlock()
		if err == nil {
			q.slots[slot] = ""
			q.confirmSlotWriteLocked(slot)
			q.saveFlashAt = time.Now()
			sess.SetDoc(q.codec.Parse(""))
			sess.EnsureEditorFocus()
		}
	}
	q.mu.Unlock()
	if err != nil {
		err = fmt.Errorf(theme.Tr("笔记已创建，速记未清空：%w", "Note created, quick note could not be cleared: %w"), err)
		q.setNotice(err.Error(), false)
		return outPath, err
	}
	q.setNotice(theme.Tr("已存入 ", "Saved to ")+filepath.Base(outPath), true)
	if q.OnSavedNote != nil {
		q.OnSavedNote(outPath)
	}
	return outPath, nil
}

func (q *QuickNoteController) copyReferencedAssetsToNotebook(doc *model.Doc, notebookFolder string) error {
	qDir := q.quickDir()
	source, err := os.OpenRoot(qDir)
	if err != nil {
		return err
	}
	defer source.Close()
	dest, err := os.OpenRoot(notebookFolder)
	if err != nil {
		return err
	}
	defer dest.Close()

	seen := make(map[string]bool)
	copyRel := func(rawRef string) {
		if rawRef == "" || err != nil {
			return
		}
		rel, pathErr := media.RelativePath(qDir, rawRef)
		if pathErr != nil {
			if strings.HasPrefix(strings.TrimPrefix(filepath.ToSlash(rawRef), "./"), "assets/") {
				err = pathErr
			}
			return
		}
		if !strings.HasPrefix(rel, "assets"+string(filepath.Separator)) || seen[rel] {
			return
		}
		seen[rel] = true
		if copyErr := copyQuickFile(source, dest, rel); copyErr != nil {
			err = fmt.Errorf(theme.Tr("无法转存附件 %s：%w", "Could not copy attachment %s: %w"), rel, copyErr)
		}
	}
	copySpans := func(spans []model.Span) {
		for _, sp := range spans {
			copyRel(sp.ImageSrc)
			copyRel(sp.Link)
		}
	}
	for _, b := range doc.Blocks {
		copyRel(b.ImageSrc)
		copyRel(b.ImagePoster)
		copySpans(b.Spans)
		if b.Table != nil {
			for _, row := range b.Table.Rows {
				for _, cell := range row {
					copySpans(cell.Spans)
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyQuickFile(source, dest *os.Root, name string) error {
	info, err := source.Stat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > media.MaxImportBytes {
		return media.ErrInvalid
	}
	in, err := source.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := dest.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}

	// Never overwrite a namesake. Check both new and existing copies against
	// the entire source, including the byte count if it shrinks during read.
	out, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	hash := sha256.New()
	var writer io.Writer = hash
	if out != nil {
		writer = io.MultiWriter(out, hash)
	}
	n, err := io.Copy(writer, io.LimitReader(in, info.Size()+1))
	if n != info.Size() {
		err = errors.Join(err, io.ErrUnexpectedEOF)
	}
	if out != nil {
		created, statErr := out.Stat()
		err = errors.Join(err, statErr, out.Sync(), out.Close())
		if err != nil && created != nil {
			if current, statErr := dest.Lstat(name); statErr == nil && os.SameFile(created, current) {
				_ = dest.Remove(name)
			}
		}
	}
	if err != nil {
		return err
	}

	target, err := dest.Lstat(name)
	if err != nil {
		return err
	}
	mismatch := errors.New(theme.Tr("同名附件内容不一致", "Attachment contents differ"))
	if !target.Mode().IsRegular() || target.Size() != n {
		return mismatch
	}
	check, err := dest.Open(name)
	if err != nil {
		return err
	}
	defer check.Close()
	copied := sha256.New()
	size, err := io.Copy(copied, io.LimitReader(check, n+1))
	if err != nil {
		return err
	}
	if size != n || !bytes.Equal(hash.Sum(nil), copied.Sum(nil)) {
		return mismatch
	}
	unchanged := func(root *os.Root, before os.FileInfo) bool {
		after, err := root.Stat(name)
		return err == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
	}
	if !unchanged(source, info) || !unchanged(dest, target) {
		return errors.New(theme.Tr("转存期间附件已更改", "Attachment changed during copy"))
	}
	return nil
}

func (q *QuickNoteController) targetNotebookFolder() string {
	if q.host == nil {
		return ""
	}
	if active := strings.TrimSpace(q.host.ActiveNotebook()); active != "" {
		if st, err := os.Stat(active); err == nil && st.IsDir() {
			return active
		}
	}
	for _, nb := range q.host.Notebooks() {
		nb = strings.TrimSpace(nb)
		if nb == "" {
			continue
		}
		if st, err := os.Stat(nb); err == nil && st.IsDir() {
			return nb
		}
	}
	return ""
}

func (q *QuickNoteController) setNotice(text string, flash bool) {
	q.mu.Lock()
	q.notice = text
	q.savedFlash = flash
	q.noticeSeq++
	seq := q.noticeSeq
	if q.noticeTimer != nil {
		q.noticeTimer.Stop()
		q.noticeTimer = nil
	}
	if text != "" || flash {
		q.noticeUntil = time.Now().Add(quickNoticeTTL)
		q.noticeTimer = time.AfterFunc(quickNoticeTTL, func() {
			q.clearNoticeIfSeq(seq)
		})
	} else {
		q.noticeUntil = time.Time{}
	}
	win := q.win
	q.mu.Unlock()

	if win != nil {
		win.Invalidate()
	}
}

func (q *QuickNoteController) clearNoticeIfSeq(seq uint64) {
	q.mu.Lock()
	if q.noticeSeq != seq {
		q.mu.Unlock()
		return
	}
	q.notice = ""
	q.savedFlash = false
	q.noticeUntil = time.Time{}
	q.noticeTimer = nil
	win := q.win
	q.mu.Unlock()

	if win != nil {
		win.Invalidate()
	}
}

func snapQuickZoomPct(val float32) int {
	if math.IsNaN(float64(val)) || math.IsInf(float64(val), 0) || val <= 0 {
		return quickDefaultZoomPct
	}
	pct := int(math.Round(float64(val * 100)))
	pct = max(quickMinZoomPct, min(pct, quickMaxZoomPct))
	snapped := ((pct + 5) / 10) * 10
	return max(quickMinZoomPct, min(snapped, quickMaxZoomPct))
}

func (q *QuickNoteController) currentZoom() float32 {
	if q.GetQuickZoom != nil {
		if z := q.GetQuickZoom(); z > 0 {
			return float32(snapQuickZoomPct(z)) / 100.0
		}
	}
	q.mu.Lock()
	z := q.zoom
	q.mu.Unlock()
	if z <= 0 {
		return 1.0
	}
	return float32(snapQuickZoomPct(z)) / 100.0
}

// StepZoom adjusts Quick Note editor zoom in 10% increments within [70%, 200%].
func (q *QuickNoteController) StepZoom(deltaPct int) float32 {
	cur := snapQuickZoomPct(q.currentZoom())
	next := max(quickMinZoomPct, min(cur+deltaPct, quickMaxZoomPct))
	return q.setQuickZoom(float32(next) / 100.0)
}

// ResetZoom restores both the Quick Note zoom and window layout.
func (q *QuickNoteController) ResetZoom() float32 {
	zoom := q.setQuickZoom(1)
	q.mu.Lock()
	win := q.win
	q.mu.Unlock()
	resetFloatingWindowBounds(win, quickDefaultWidth, quickDefaultHeight, quickMinWidth, quickMinHeight, q.persistBoundsNow)
	return zoom
}

func (q *QuickNoteController) setQuickZoom(z float32) float32 {
	z = float32(snapQuickZoomPct(z)) / 100.0
	q.mu.Lock()
	q.zoom = z
	win := q.win
	q.mu.Unlock()
	if q.OnQuickZoomChanged != nil {
		q.OnQuickZoomChanged(z)
	}
	if win != nil {
		win.Invalidate()
	}
	return z
}

func quickNoteTitle(slot int, slotName, content string) string {
	if !isDefaultQuickSlotName(slot, slotName) {
		if clean := sanitizeQuickTitle(slotName); clean != "" {
			return clean
		}
	}
	body := stripQuickFrontmatter(content)
	if strings.TrimSpace(body) == "" {
		body = content
	}
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimLeft(strings.TrimSpace(line), "#>-* ")
		if clean := sanitizeQuickTitle(trimmed); clean != "" {
			return clean
		}
	}
	return theme.Tr("速记", "Quick note")
}

func stripQuickFrontmatter(src string) string {
	if !strings.HasPrefix(src, "---\n") && !strings.HasPrefix(src, "---\r\n") {
		return src
	}
	rest := src[4:]
	if idx := strings.Index(rest, "\n---"); idx >= 0 {
		after := rest[idx+4:]
		if nl := strings.IndexByte(after, '\n'); nl >= 0 {
			return after[nl+1:]
		}
		return ""
	}
	return src
}

func sanitizeQuickTitle(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range raw {
		switch r {
		case '/', '\\', ':', '\x00', '\n', '\r', '*', '?', '"', '<', '>', '|':
			continue
		}
		b.WriteRune(r)
		count++
		if count >= 40 {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	out = strings.TrimLeft(out, ".")
	out = strings.TrimSpace(out)
	if !utf8.ValidString(out) {
		return ""
	}
	return out
}

func (q *QuickNoteController) createUniqueQuickNoteFile(folder, title, content string) (string, error) {
	if q.CreateNote == nil {
		return "", errors.New(theme.Tr("笔记本不可用", "Notebook unavailable"))
	}
	for n := 0; n < 200; n++ {
		name := title + ".md"
		if n > 0 {
			name = fmt.Sprintf("%s %d.md", title, n+1)
		}
		cand := filepath.Join(folder, name)
		if err := q.CreateNote(cand, content); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		return cand, nil
	}
	return "", errors.New(theme.Tr("无法分配唯一笔记名称", "Could not allocate a unique note name"))
}

// RenderView renders the standalone Quick Note panel UI.
func (q *QuickNoteController) RenderView(c *ui.Context) {
	theme.WithSurface("paper", func() {
		q.renderViewPaper(c)
	})
}

func (q *QuickNoteController) renderViewPaper(c *ui.Context) {
	pal := theme.Ocean()
	qn := pal.QuickNote()
	uiTheme := pal.ToUITheme("")
	uiTheme.ScrollbarStyle = bui.StandardScrollbarStyle(pal)
	c.SetTheme(&uiTheme)
	c.SetMenuPresentation(ui.PopoverMenus)

	q.mu.Lock()
	q.ensureInitializedLocked()
	activeSlot := q.activeSlot
	sess := q.sessions[activeSlot]
	q.mu.Unlock()

	if !theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyQ) {
		if mygo.App.IsReady() {
			mygo.App.Quit()
		}
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyW) || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyF4)) {
		q.Hide()
		return
	}
	if q.GetQuickShortcut != nil {
		if mods, key, ok := bui.ParseShortcut(q.GetQuickShortcut()); ok && c.Shortcut(mods, key) {
			q.TriggerHotkey()
			return
		}
	}
	// A focused MindMap owns ⌘1/2/3 (view switch); only yield Esc while the
	// MindMap has an active cancelable edit, popup, find bar, gesture, or zoom.
	mindMapFocused := sess != nil && sess.HasMindMapFocus(c)
	mindMapOwnsEsc := sess != nil && sess.HasMindMapEscapeOwner(c)
	if !mindMapOwnsEsc && c.Shortcut(0, ui.KeyEscape) {
		if q.IsRenaming() {
			q.commitRename(false)
		} else if sess != nil && sess.DismissTransientOverlay() {
			q.syncActiveSlotIfDirty()
			return
		} else {
			q.Hide()
			return
		}
	}
	globalSearch := false
	if q.GetGlobalSearchShortcut != nil {
		if mods, key, ok := bui.ParseShortcut(q.GetGlobalSearchShortcut()); ok {
			globalSearch = c.Shortcut(mods, key)
		}
	}
	if globalSearch || c.Shortcut(ui.Cmd, ui.KeyP) ||
		c.Shortcut(ui.Cmd|ui.Alt, ui.KeyK) ||
		c.Shortcut(ui.Cmd|ui.Shift, ui.KeyK) ||
		c.Shortcut(ui.Cmd, ui.KeyK) {
		if q.OnSummonSearch != nil {
			q.OnSummonSearch()
		}
		return
	}
	// Leave ⌘1..⌘5 to the MindMap view switcher while a MindMap is focused.
	if !mindMapFocused {
		for slot, key := range [quickSlotCount]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5} {
			if c.Shortcut(ui.Cmd, key) {
				q.switchSlot(slot)
			}
		}
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyS) {
		_, _ = q.SaveToNotebook()
	}

	zoom := q.currentZoom()
	mindMapZoomOwner := sess != nil && sess.HasMindMapZoomOwner(c)
	if c.Shortcut(ui.Cmd, ui.KeyEqual) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual) {
		if mindMapZoomOwner && sess.HandleMindMapZoomContext(c, 1) {
			c.Invalidate()
		} else {
			zoom = q.StepZoom(quickStepZoomPct)
		}
	} else if c.Shortcut(ui.Cmd, ui.KeyMinus) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyMinus) {
		if mindMapZoomOwner && sess.HandleMindMapZoomContext(c, -1) {
			c.Invalidate()
		} else {
			zoom = q.StepZoom(-quickStepZoomPct)
		}
	} else if mindMapZoomOwner && (c.Shortcut(ui.Cmd|ui.Shift, ui.Key0) || c.Shortcut(ui.Cmd|ui.Alt, ui.Key0)) {
		if sess.HandleMindMapZoomContext(c, 2) {
			c.Invalidate()
		}
	} else if c.Shortcut(ui.Cmd, ui.Key0) {
		if mindMapZoomOwner {
			sess.HandleMindMapZoomContext(c, 0)
		}
		zoom = q.ResetZoom()
	}
	if c.Zoom() != zoom {
		c.SetZoom(zoom)
	}

	now := time.Now()
	q.mu.Lock()
	if (q.notice != "" || q.savedFlash) && !q.noticeUntil.IsZero() && !now.Before(q.noticeUntil) {
		q.notice = ""
		q.savedFlash = false
		q.noticeUntil = time.Time{}
		q.noticeSeq++
		if q.noticeTimer != nil {
			q.noticeTimer.Stop()
			q.noticeTimer = nil
		}
	}
	activeSlot = q.activeSlot
	sess = q.sessions[activeSlot]
	notice := q.notice
	savedFlash := q.savedFlash
	noticeUntil := q.noticeUntil
	saveFlashAt := q.saveFlashAt
	renaming := q.renaming
	slotNames := q.names
	var slotOccupied [quickSlotCount]bool
	for i := range slotOccupied {
		slotOccupied[i] = q.slotHasContentLocked(i)
	}
	q.mu.Unlock()

	if (notice != "" || savedFlash) && !noticeUntil.IsZero() {
		if rem := noticeUntil.Sub(now); rem > 0 {
			c.After(rem)
		}
	}

	winW, winH := c.Size()
	if winW <= 0 {
		winW = quickDefaultWidth
	}
	if winH <= 0 {
		winH = quickDefaultHeight
	}
	const headerHeight = theme.QuickHeaderHeight
	editorW, editorH := winW, winH-headerHeight
	if sess != nil {
		sess.SetMinCanvasHeight(max(editorH, 0))
	}

	var qnSkin *theme.ThemeSkinQuickNote
	if skin := theme.ActiveSkin(); skin != nil {
		qnSkin = skin.QuickNote
	}

	borderAccent := ui.Transparent
	if qnSkin != nil && strings.TrimSpace(qnSkin.BorderAccent) != "" {
		if accent, err := theme.ParseHexColor(qnSkin.BorderAccent); err == nil {
			borderAccent = accent
		}
	}
	paperEdge := pal.Hairline
	if borderAccent.A > 0 {
		paperEdge = borderAccent
	}
	root := ui.Column(c.Key("quick-note-root")).Fill().TextColor(pal.Text).Clip().
		Background(pal.Paper).Border(theme.QuickPaperBorderWidth, paperEdge)
	if qnSkin != nil && strings.TrimSpace(qnSkin.FlashAccent) != "" && !saveFlashAt.IsZero() && !c.Preferences().ReduceMotion {
		if el := now.Sub(saveFlashAt).Seconds(); el >= 0 && el < 0.9 {
			if flashColor, err := theme.ParseHexColor(qnSkin.FlashAccent); err == nil {
				root.DrawOver(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 2 || r.H <= 2 {
						return
					}
					el := p.Now().Sub(saveFlashAt).Seconds()
					if el < 0 || el >= 0.9 {
						return
					}
					alpha := float32(1.0 - el/0.9)
					p.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, flashColor.Alpha(0.75*alpha), 0, 2)
					p.AnimationFrame()
				})
			}
		}
	}
	bui.Probe(root, "quick-note-root")
	root.Children(func() {
		headerBG := pal.Paper
		headerDark := pal.Dark
		if qnSkin != nil && strings.TrimSpace(qnSkin.HeaderTint) != "" {
			if tint, err := theme.ParseHexColor(qnSkin.HeaderTint); err == nil {
				headerBG = tint
				lum := (0.299*float64(tint.R) + 0.587*float64(tint.G) + 0.114*float64(tint.B)) / 255.0
				headerDark = lum <= 0.5
			}
		}
		// Slim integrated drag strip: slot name, centered 1..5 ruler pager, save and close.
		header := ui.Row(c.Key("quick-header")).FillWidth().Height(headerHeight).Shrink(0).
			Padding(0, theme.QuickHeaderPadRight, 0, theme.QuickHeaderPadLeft).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).KeepFocus().Background(headerBG)
		if borderAccent.A > 0 {
			header.BorderWidth(0, 0, 1, 0).BorderColor(borderAccent.Alpha(0.35))
		}
		bui.ApplyUIFontFeatures(header)
		header.DragWindow()
		bui.Probe(header, "quick-header")
		header.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.Momentum {
				return false
			}
			if ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 {
				return false
			}
			if sess != nil && sess.HasScrollablePopupOpen() {
				return false
			}
			axis := ev.DY
			if math.Abs(float64(ev.DX)) > math.Abs(float64(ev.DY)) {
				axis = ev.DX
			}
			if math.Abs(float64(axis)) < 0.5 {
				return false
			}
			q.OnWheelScroll(axis)
			return true
		})
		header.Children(func() {
			badgeText := ""
			if qnSkin != nil {
				badgeText = strings.TrimSpace(qnSkin.BadgeText.Resolve(string(theme.Language())))
			}
			// Left: slot name (click to rename inline) plus the optional skin badge.
			// The width cap keeps the center free for the pager.
			leftRow := ui.Row(c.Key("quick-header-left")).AlignItems(ui.Center).Gap(theme.Space6).
				MaxWidthPercent(32).MinWidth(0)
			leftRow.Children(func() {
				if renaming {
					q.renderRenameInput(c)
				} else {
					q.renderRenameButton(c, strings.TrimSpace(slotNames[activeSlot]))
				}
				if badgeText != "" {
					badgeFG := pal.TextSecondary
					badgeBG := pal.Hover
					if headerDark && !pal.Dark {
						badgeFG = ui.Hex("#e8dec6")            // design:allow dark skin header badge
						badgeBG = ui.RGBA(255, 255, 255, 0.12) // design:allow dark skin header badge
					}
					if qnSkin != nil && strings.TrimSpace(qnSkin.BorderAccent) != "" {
						if accent, err := theme.ParseHexColor(qnSkin.BorderAccent); err == nil {
							badgeFG = accent
							badgeBG = accent.Alpha(0.14)
						}
					}
					badge := ui.Row(c.Key("quick-skin-badge")).Height(20).PaddingX(theme.Space8).AlignItems(ui.Center).
						Radius(theme.RadiusPill).Background(badgeBG).Shrink(1).MinWidth(0)
					badge.Children(func() {
						bui.FadeText(c, badgeText).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(badgeFG).
							Shrink(1).MinWidth(0)
					})
				}
			})

			// Center: 1..5 ruler pager inside a pass-through layer so drag & side actions work.
			ui.Row(c.Key("quick-pager-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Center().PassThrough().Children(func() {
				q.renderPager(c, activeSlot, slotNames, slotOccupied)
			})
			q.renderHeaderActions(c, savedFlash)
		})

		// Minimal full-featured Block Markdown editor per slot.
		editorBox := ui.Box(c.Key(fmt.Sprintf("quick-editor-slot-%d", activeSlot))).
			Grow(1).FillWidth().Clip().Transition(bui.SurfaceStageTransition())
		bui.Probe(editorBox, "quick-note-editor")
		editorBox.Children(func() {
			if sess != nil {
				sess.Render(c, editorW, false)
			}
		})
	})

	q.scheduleSyncActiveSlot()

	if notice != "" {
		dotColor := pal.Warning
		if savedFlash {
			dotColor = qn.NoticeDot
		}
		noticeRow := ui.Row(c.Key("quick-notice")).Absolute().
			Right(theme.QuickNoticeInset).Bottom(theme.QuickNoticeInset).Height(theme.QuickNoticeHeight).
			MaxWidth(min(360, max(winW-2*theme.QuickNoticeInset, 1))).PaddingX(theme.Space10).
			Gap(theme.Space6).AlignItems(ui.Center).Radius(theme.RadiusPill).
			Background(qn.NoticeBG).Border(theme.QuickPaperBorderWidth, qn.NoticeBorder).
			Transition(bui.TooltipFadeTransition())
		bui.Elevate(noticeRow, theme.ElevationPopover)
		noticeRow.Children(func() {
			ui.Box(c.Key("quick-notice-dot")).Size(theme.QuickNoticeDotSize, theme.QuickNoticeDotSize).Shrink(0).
				Radius(theme.RadiusPill).Background(dotColor)
			ui.Text(c, notice).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(qn.NoticeText).
				MinWidth(0).SingleLine().Ellipsis("…")
		})
		bui.ApplyUIFontFeatures(noticeRow)
		bui.Probe(noticeRow, "quick-notice")
	}
}

func (q *QuickNoteController) renderRenameInput(c *ui.Context) {
	pal := theme.Ocean()
	// Match the name button's text inset, including the input border.
	const border = 1
	const pad = theme.Space6 - border
	box, in := bui.InputWell(c, "quick-rename-box", pad, pad, func() ui.Element {
		return ui.TextInputBase(c.Key("quick-rename-input"), &q.renameBuf).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).
			TextColor(pal.Text).CaretColor(pal.Accent).PlaceholderColor(pal.Placeholder).
			Placeholder(theme.Tr("便签名称", "Note name")).Label(theme.Tr("便签名称", "Note name")).
			MaxLength(16).AutoFocus().OnTextKey(bui.TakeHostChord)
	})
	box.Size(theme.QuickRenameWidth, theme.QuickRenameHeight).MinWidth(0).KeepFocus().
		Radius(theme.RadiusSM).Background(pal.QuickNote().RenameInputBG).Border(border, pal.InputFocusBorder())
	if q.renameSelectAll {
		q.renameSelectAll = false
		in.SetTextSelection(0, utf8.RuneCountInString(q.renameBuf))
	}
	bui.InputEditMenu(in)
	bui.Probe(in, "quick-rename-input")
	submitted := !in.Composing() && in.Submitted()
	if submitted || in.FocusLeft() {
		q.commitRename(true)
	}
}

func (q *QuickNoteController) renderRenameButton(c *ui.Context, name string) {
	pal := theme.Ocean()
	qn := pal.QuickNote()
	color := qn.RenameText
	if name == "" {
		name = theme.Tr("未命名", "Untitled")
		color = color.Alpha(theme.QuickRenameEmptyOpacity)
	}
	btn := ui.ButtonBase(c.Key("quick-rename-btn")).Height(theme.QuickRenameHeight).PaddingX(theme.Space6).
		AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).MinWidth(0).Shrink(1).
		KeepFocus().Label(theme.Tr("修改便签名称", "Rename note"))
	bui.Tooltip(c, btn, theme.Tr("点击修改页名", "Click to rename"))
	if btn.Hovered() {
		btn.Background(qn.SlotHoverBG)
		color = pal.Text
	}
	btn.Children(func() {
		bui.FadeText(c, name).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).TextColor(color).
			MinWidth(0).Shrink(1)
	})
	bui.Probe(btn, "quick-rename-btn")
	bui.TrackClick(btn, "quick-rename-btn", false)
	if btn.Clicked() {
		q.beginRename()
	}
}

// renderPager draws the 1..5 ruler: click or press-and-slide switches slots,
// an accent bar marks the active one and a dot marks slots that hold content.
func (q *QuickNoteController) renderPager(c *ui.Context, active int, names [quickSlotCount]string, occupied [quickSlotCount]bool) {
	qn := theme.Ocean().QuickNote()
	pager := ui.Row(c.Key("quick-pager")).AlignItems(ui.Center).Gap(theme.QuickSlotGap).KeepFocus()
	bui.Probe(pager, "quick-pager")
	pager.Children(func() {
		for slot := range quickSlotCount {
			isActive := slot == active
			slotID := fmt.Sprintf("quick-slot-%d", slot)

			color, weight := qn.SlotEmptyFG, theme.WeightRegular
			switch {
			case isActive:
				color, weight = qn.SlotActiveFG, theme.WeightTitle
			case occupied[slot]:
				color, weight = qn.SlotOccupiedFG, theme.WeightControl
			}

			pageName := fmt.Sprintf(theme.Tr("速记页 %d", "Note %d"), slot+1)
			btn := ui.ButtonBase(c.Key(slotID)).Size(theme.QuickSlotWidth, theme.QuickSlotHeight).Center().
				Padding(0, 0, theme.QuickSlotLabelPadBottom, 0).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).
				KeepFocus().Role(ui.RoleTab).AccessSelected(isActive).Label(pageName)
			if !isActive && btn.Hovered() {
				btn.Background(qn.SlotHoverBG)
			}

			tip := pageName
			if name := strings.TrimSpace(names[slot]); name != "" {
				tip = name
			}
			bui.RichTooltip(c, btn, bui.TooltipSpec{
				Placement: bui.TooltipBelow,
				Rows: []bui.TooltipRow{{
					Trigger:  tip,
					Shortcut: bui.FormatShortcutDisplay(fmt.Sprintf("cmd-%d", slot+1)),
				}},
			})

			btn.Children(func() {
				bui.ApplyUIFontFeatures(ui.Text(c, fmt.Sprintf("%d", slot+1)).
					FontSize(theme.FontSmall).FontWeight(weight).TextColor(color).SingleLine(), "tnum")
				if isActive {
					ui.Box(c.Key(slotID+"-bar")).Absolute().
						Left((theme.QuickSlotWidth-theme.QuickSlotActiveBarW)/2).Bottom(theme.QuickSlotActiveBarY).
						Size(theme.QuickSlotActiveBarW, theme.QuickSlotActiveBarH).
						Radius(theme.RadiusPill).Background(qn.SlotActiveFG).Opacity(1)
				} else if occupied[slot] {
					ui.Box(c.Key(slotID+"-dot")).Absolute().
						Left((theme.QuickSlotWidth-theme.QuickSlotDotSize)/2).Bottom(theme.QuickSlotDotY).
						Size(theme.QuickSlotDotSize, theme.QuickSlotDotSize).
						Radius(theme.RadiusPill).Background(qn.SlotOccupiedDot).Opacity(1)
				}
			})
			bui.Probe(btn, slotID)
			bui.TrackClick(btn, slotID, false)

			target := -1
			if btn.Clicked() {
				target = slot
			}
			// The pressed number keeps the pointer: map its x onto the ruler.
			if button, ok := btn.PressedButton(); ok && button == 0 {
				x, _, _ := btn.PointerPosition()
				step := theme.QuickSlotWidth + theme.QuickSlotGap
				target = slot + int(math.Floor(float64((x+theme.QuickSlotGap/2)/step)))
			}
			if target >= 0 && target < quickSlotCount && target != q.ActiveSlot() {
				q.switchSlot(target)
				c.Invalidate()
			}
		}
	})
}

// renderHeaderActions draws the monochrome save-to-note and hide buttons.
func (q *QuickNoteController) renderHeaderActions(c *ui.Context, savedFlash bool) {
	qn := theme.Ocean().QuickNote()
	action := func(id, label, tip, shortcut string, glyph icons.Icon, iconSize float32, tint ui.Color) ui.Element {
		btn := ui.ButtonBase(c.Key(id)).Size(theme.HeightChrome, theme.HeightChrome).Shrink(0).Center().
			Radius(theme.RadiusSM).Cursor(ui.CursorPointer).KeepFocus().Label(label)
		bui.RichTooltip(c, btn, bui.TooltipSpec{
			Placement: bui.TooltipBelow,
			Rows:      []bui.TooltipRow{{Trigger: tip, Shortcut: shortcut}},
		})
		hovered := btn.Hovered()
		if hovered {
			btn.Background(qn.ActionIconHoverBG)
			if tint == qn.ActionIconFG {
				tint = qn.ActionIconHoverFG
			}
		}
		bui.TactileButton(btn, hovered, btn.Pressed(), false)
		btn.Children(func() {
			icons.DrawStroke(c, glyph, iconSize, tint)
		})
		bui.TrackClick(btn, id, false)
		return btn
	}
	ui.Row(c.Key("quick-header-right")).AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
		label := theme.Tr("存入正式笔记", "Save to note")
		tip, shortcut := label, bui.FormatShortcutDisplay("cmd-shift-s")
		glyph, tint := icons.TrayIn, qn.ActionIconFG
		if savedFlash {
			tip, shortcut = theme.Tr("已存入正式笔记", "Saved to note"), ""
			glyph, tint = icons.Check, qn.SaveSuccessFG
		}
		saveBtn := action("quick-save", label, tip, shortcut, glyph, theme.QuickActionIconSize, tint)
		saveBtn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			bui.RecordBounds("quick-save", r)
			bui.RecordBounds("save-to-note", r)
		})
		if saveBtn.Clicked() {
			_, _ = q.SaveToNotebook()
		}

		closeBtn := action("quick-close", theme.Tr("关闭", "Close"), theme.Tr("收起小窗", "Hide quick note"), "Esc",
			icons.Close, theme.QuickCloseIconSize, qn.ActionIconFG)
		bui.Probe(closeBtn, "quick-close")
		if closeBtn.Clicked() {
			q.Hide()
		}
	})
}

const quickSyncDebounce = 300 * time.Millisecond

func (q *QuickNoteController) scheduleSyncActiveSlot() {
	q.mu.Lock()
	slot := q.activeSlot
	sess := q.sessions[slot]
	if sess == nil || !sess.Dirty() {
		q.mu.Unlock()
		return
	}
	if testing.Testing() || q.win == nil || bui.IsProbeEnabled() {
		q.syncSessionToDiskLocked(slot)
		q.mu.Unlock()
		return
	}
	if q.syncTimer != nil {
		q.syncTimer.Reset(quickSyncDebounce)
		q.mu.Unlock()
		return
	}
	q.syncTimer = time.AfterFunc(quickSyncDebounce, func() {
		mygo.RunOnMain(func() {
			q.syncActiveSlotAsync()
		})
	})
	q.mu.Unlock()
}

func (q *QuickNoteController) syncActiveSlotAsync() {
	q.mu.Lock()
	if q.syncTimer != nil {
		q.syncTimer.Stop()
		q.syncTimer = nil
	}
	slot := q.activeSlot
	if sess := q.sessions[slot]; sess != nil && sess.Dirty() {
		q.syncSessionToDiskAsyncLocked(slot)
	}
	q.mu.Unlock()
}

func (q *QuickNoteController) syncActiveSlotIfDirty() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.syncTimer != nil {
		q.syncTimer.Stop()
		q.syncTimer = nil
	}
	slot := q.activeSlot
	if sess := q.sessions[slot]; sess != nil && sess.Dirty() {
		q.syncSessionToDiskLocked(slot)
	}
}
