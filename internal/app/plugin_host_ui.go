package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"block/internal/ai"
	"block/internal/editor"
	"block/internal/icons"
	"block/internal/modals"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	pluginToastInfoDuration    = 4 * time.Second
	pluginToastWarningDuration = 6 * time.Second
	pluginToastMinResume       = 250 * time.Millisecond
	pluginToastVisibleMax      = 3
	// pluginToastQueueMax bounds queued toasts so a chatty plugin cannot
	// build an endless backlog while still allowing 4-tone showcase queues.
	pluginToastQueueMax = 6
	// pluginToastPerSourceMax bounds one plugin's share of the queue so it
	// can never push out app notices (save failures etc.) or other plugins.
	pluginToastPerSourceMax = 4
	// pluginToastPersistentPerSourceMax caps how many non-expiring (error or
	// action) banners a single plugin may keep on screen simultaneously.
	pluginToastPersistentPerSourceMax = 1
	// pluginToastPersistentPluginVisibleMax caps total non-expiring plugin
	// banners on screen so at least one visible slot always remains available.
	pluginToastPersistentPluginVisibleMax = pluginToastVisibleMax - 1
)

var errHostClosing = errors.New("host is shutting down")

type pluginToast struct {
	ID            uint64
	PluginID      string
	Message       string
	Body          string
	Tone          string
	Icon          *plugins.DuoIconSpec
	Action        *plugins.ToastAction
	ActionBinding *plugins.ToastActionBinding
	actionKey     string
	OnAction      func()
	remaining     time.Duration
	startedAt     time.Time
	hovered       bool
	timer         *time.Timer
}

type pluginDialogRef struct {
	PluginID string
	DialogID string
	Token    string
}

type pluginPanelRef struct {
	PluginID string
	PanelID  string
}

type pluginHostUI struct {
	systemReveal func()
	w            *Workspace

	noticeChecked   bool // UI thread only
	mu              sync.Mutex
	nextToastID     uint64
	nextDialogID    uint64
	visibleToastsQ  []pluginToast
	queuedToasts    []pluginToast
	activeDialog    *pluginDialogRef
	activePanel     *pluginPanelRef
	lastPanel       *pluginPanelRef
	panelWidthVal   float32
	editorHasFocus  bool
	editorFocusNote string
	// insertSource maps a note path to the plugin whose editor write is not
	// saved yet, so that plugin does not receive its own note.saved echo.
	insertSource map[string]string

	closing     chan struct{}
	closingOnce sync.Once
	closed      bool

	menubar *pluginMenubar // system tray icons of plugins
}

var (
	_ plugins.UIHost = (*pluginHostUI)(nil)
	_ plugins.AIHost = (*pluginHostUI)(nil)
)

func newPluginHostUI(w *Workspace) *pluginHostUI {
	initialW := ChatDefaultW
	if w != nil && w.state.PluginPanelWidth > 0 {
		initialW = ClampChatWidth(w.state.PluginPanelWidth)
	}
	h := &pluginHostUI{
		w:             w,
		panelWidthVal: initialW,
		insertSource:  map[string]string{},
		closing:       make(chan struct{}),
	}
	h.startMenubar()
	return h
}

// HostClosing unblocks plugin calls waiting on the UI thread and stops any
// active toast timers; the supervisor calls it before shutting runtimes down.
func (h *pluginHostUI) HostClosing() {
	h.closingOnce.Do(func() { close(h.closing) })
	h.mu.Lock()
	h.closed = true
	for i := range h.visibleToastsQ {
		if h.visibleToastsQ[i].timer != nil {
			h.visibleToastsQ[i].timer.Stop()
			h.visibleToastsQ[i].timer = nil
		}
	}
	for i := range h.queuedToasts {
		if h.queuedToasts[i].timer != nil {
			h.queuedToasts[i].timer.Stop()
			h.queuedToasts[i].timer = nil
		}
	}
	h.mu.Unlock()
	if h.w != nil && h.w.pluginsUI != nil {
		h.w.pluginsUI.ClearPermissionPrompts()
	}
	if h.menubar != nil {
		h.menubar.destroyAll()
	}
}

// onMainWait runs fn on the UI thread and waits for it, unless the host starts
// closing first. Plugin RPC goroutines use it for calls that return a result.
func (h *pluginHostUI) onMainWait(fn func()) error {
	if !mygo.App.IsReady() {
		h.w.headlessMainMu.Lock()
		defer h.w.headlessMainMu.Unlock()
		fn()
		return nil
	}
	select {
	case <-h.closing:
		return errHostClosing
	default:
	}
	done := make(chan struct{})
	go func() {
		mygo.RunOnMain(fn)
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-h.closing:
		return errHostClosing
	}
}

func (h *pluginHostUI) takeInsertSource(absPath string) string {
	key := filepath.Clean(absPath)
	h.mu.Lock()
	defer h.mu.Unlock()
	src := h.insertSource[key]
	delete(h.insertSource, key)
	return src
}

func (h *pluginHostUI) onMain(fn func()) {
	if mygo.App.IsReady() {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func normalizeToastTone(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "success":
		return "success"
	case "error", "danger":
		return "error"
	case "warning", "warn":
		return "warning"
	default:
		return "info"
	}
}

func toastDurationFor(tone string, hasAction bool) time.Duration {
	if hasAction || tone == "error" {
		return 0
	}
	if tone == "warning" {
		return pluginToastWarningDuration
	}
	return pluginToastInfoDuration
}

func cloneToastAction(a *plugins.ToastAction) *plugins.ToastAction {
	if a == nil {
		return nil
	}
	id := strings.TrimSpace(a.ID)
	label := strings.TrimSpace(a.Label)
	if id == "" || label == "" {
		return nil
	}
	cp := &plugins.ToastAction{ID: id, Label: label}
	if len(a.Payload) > 0 {
		if raw, err := json.Marshal(a.Payload); err == nil {
			var cloned map[string]any
			if json.Unmarshal(raw, &cloned) == nil {
				cp.Payload = cloned
			}
		}
		if cp.Payload == nil {
			cp.Payload = make(map[string]any, len(a.Payload))
			for k, v := range a.Payload {
				cp.Payload[k] = v
			}
		}
	}
	return cp
}

func cloneToastActionBinding(b *plugins.ToastActionBinding) *plugins.ToastActionBinding {
	if b == nil {
		return nil
	}
	cp := *b
	return &cp
}

func buildToastActionKey(a *plugins.ToastAction, b *plugins.ToastActionBinding, hasHostCallback bool) string {
	if a == nil && !hasHostCallback {
		return ""
	}
	var sb strings.Builder
	if hasHostCallback {
		sb.WriteString("host:")
	} else {
		sb.WriteString("plugin:")
	}
	if a != nil {
		if raw, err := json.Marshal(a); err == nil {
			sb.Write(raw)
		} else {
			sb.WriteString(a.ID)
			sb.WriteByte(':')
			sb.WriteString(a.Label)
		}
	}
	if b != nil {
		fmt.Fprintf(&sb, "|v=%s|ie=%d|nb=%s|ne=%d", b.PluginVersion, b.InstallEpoch, b.NotebookRoot, b.NotebookEpoch)
	}
	return sb.String()
}

func (h *pluginHostUI) Toast(req plugins.ToastRequest) plugins.ToastResult {
	return h.enqueueToast(req, "")
}

// CanPresentPluginUI arbitrates focus on the UI thread before a runtime request.
func (h *pluginHostUI) CanPresentPluginUI(pluginID, method string) bool {
	allowed := false
	err := h.onMainWait(func() {
		w := h.w
		if w.modals.HasActiveModal() || w.modals.IsRecordingShortcut() || w.HasCollabModalOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() {
			return
		}
		if stage := w.activePluginStage(); stage != nil && stage.PluginID != pluginID {
			return
		}
		switch method {
		case "host.ui.open_panel", "host.ui.toggle_panel":
			if w.modals.IsFeedbackOpen() || (w.ai != nil && w.ai.IsOpen() && (w.ai.IsStreaming() || w.ai.HasComposerDraft())) {
				return
			}
		case "host.ai.open_with_prompt":
			if w.modals.IsFeedbackOpen() {
				return
			}
		}
		if w.modals.IsSettingsOpen() && (method == "host.ai.open_with_prompt" || method == "host.editor.insert") {
			return
		}
		if h.hasDialog() && method != "host.editor.insert" {
			return
		}
		allowed = true
	})
	return err == nil && allowed
}

func (h *pluginHostUI) OpenPluginSettings(pluginID string) {
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return
	}
	h.onMain(func() {
		if h.systemReveal != nil {
			h.systemReveal()
		}
		h.w.OpenSettings(modals.TabPluginPrefix + id)
	})
}

func (h *pluginHostUI) enqueueToast(req plugins.ToastRequest, noticeID string) plugins.ToastResult {
	select {
	case <-h.closing:
		return plugins.ToastResult{}
	default:
	}
	msg := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(req.Message, "\r\n", "\n"), "\r", "\n"))
	if msg == "" {
		return plugins.ToastResult{}
	}
	body := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(req.Body, "\r\n", "\n"), "\r", "\n"))
	normTone := normalizeToastTone(req.Tone)
	var icCopy *plugins.DuoIconSpec
	if req.Icon != nil && len(req.Icon.StrokePaths) > 0 {
		cp := *req.Icon
		icCopy = &cp
	}
	actCopy := cloneToastAction(req.Action)
	bindingCopy := cloneToastActionBinding(req.ActionBinding)
	hasAction := actCopy != nil || req.OnAction != nil
	dur := toastDurationFor(normTone, hasAction)
	if req.PluginID == "" && req.Duration > 0 {
		dur = req.Duration
	}
	actKey := buildToastActionKey(actCopy, bindingCopy, req.OnAction != nil)

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return plugins.ToastResult{}
	}
	if noticeID != "" {
		if len(h.visibleToastsQ) != 0 || len(h.queuedToasts) != 0 {
			h.mu.Unlock()
			return plugins.ToastResult{}
		}
		h.noticeChecked = true
		if !claimReleaseNotice(h.w.dataDir, noticeID) {
			h.mu.Unlock()
			return plugins.ToastResult{}
		}
	}
	for i := range h.visibleToastsQ {
		t := &h.visibleToastsQ[i]
		if t.PluginID == req.PluginID && t.Message == msg && t.Body == body && t.Tone == normTone && t.actionKey == actKey {
			if icCopy != nil {
				t.Icon = icCopy
			}
			if req.OnAction != nil {
				t.OnAction = req.OnAction
			}
			t.remaining = dur
			if dur == 0 {
				if t.timer != nil {
					t.timer.Stop()
					t.timer = nil
				}
				t.startedAt = time.Time{}
			} else if !t.hovered {
				h.startVisibleToastTimerLocked(i)
			}
			h.mu.Unlock()
			h.w.RequestRedraw()
			return plugins.ToastResult{Shown: true}
		}
	}
	for i := range h.queuedToasts {
		t := &h.queuedToasts[i]
		if t.PluginID == req.PluginID && t.Message == msg && t.Body == body && t.Tone == normTone && t.actionKey == actKey {
			if icCopy != nil {
				t.Icon = icCopy
			}
			if req.OnAction != nil {
				t.OnAction = req.OnAction
			}
			t.remaining = dur
			if req.PluginID == "" {
				promoted := h.queuedToasts[i]
				h.queuedToasts = append(h.queuedToasts[:i], h.queuedToasts[i+1:]...)
				shown := h.insertHostToastLocked(promoted)
				h.mu.Unlock()
				h.w.RequestRedraw()
				return plugins.ToastResult{Shown: shown, Queued: !shown}
			}
			h.mu.Unlock()
			h.w.RequestRedraw()
			return plugins.ToastResult{Queued: true}
		}
	}

	if req.PluginID == "" {
		if len(h.visibleToastsQ)+len(h.queuedToasts) >= pluginToastQueueMax {
			_ = h.evictQueuedToastLocked(func(t pluginToast) bool { return t.PluginID != "" }) ||
				h.evictQueuedToastLocked(func(t pluginToast) bool { return t.Tone != "error" }) ||
				h.evictQueuedToastLocked(func(pluginToast) bool { return true })
		}
		h.nextToastID++
		toast := pluginToast{
			ID:            h.nextToastID,
			PluginID:      "",
			Message:       msg,
			Body:          body,
			Tone:          normTone,
			Icon:          icCopy,
			Action:        actCopy,
			ActionBinding: nil,
			actionKey:     actKey,
			OnAction:      req.OnAction,
			remaining:     dur,
		}
		shown := h.insertHostToastLocked(toast)
		h.mu.Unlock()
		h.w.RequestRedraw()
		return plugins.ToastResult{Shown: shown, Queued: !shown}
	}

	if h.countToastsLocked(req.PluginID) >= pluginToastPerSourceMax {
		if !h.evictQueuedToastLocked(func(t pluginToast) bool { return t.PluginID == req.PluginID }) {
			h.mu.Unlock()
			return plugins.ToastResult{}
		}
	}
	if len(h.visibleToastsQ)+len(h.queuedToasts) >= pluginToastQueueMax {
		// A plugin may only displace its own queued backlog.
		if !h.evictQueuedToastLocked(func(t pluginToast) bool { return t.PluginID == req.PluginID }) {
			h.mu.Unlock()
			return plugins.ToastResult{}
		}
	}
	h.nextToastID++
	toast := pluginToast{
		ID:            h.nextToastID,
		PluginID:      req.PluginID,
		Message:       msg,
		Body:          body,
		Tone:          normTone,
		Icon:          icCopy,
		Action:        actCopy,
		ActionBinding: bindingCopy,
		actionKey:     actKey,
		OnAction:      nil,
		remaining:     dur,
	}
	if h.canShowPluginToastLocked(toast) {
		h.visibleToastsQ = append(h.visibleToastsQ, toast)
		idx := len(h.visibleToastsQ) - 1
		if dur > 0 {
			h.startVisibleToastTimerLocked(idx)
		}
		h.mu.Unlock()
		h.w.RequestRedraw()
		return plugins.ToastResult{Shown: true}
	}
	h.queuedToasts = append(h.queuedToasts, toast)
	h.mu.Unlock()
	h.w.RequestRedraw()
	return plugins.ToastResult{Queued: true}
}

func (h *pluginHostUI) insertHostToastLocked(toast pluginToast) bool {
	if len(h.visibleToastsQ) < pluginToastVisibleMax {
		insertAt := 0
		for insertAt < len(h.visibleToastsQ) && h.visibleToastsQ[insertAt].PluginID == "" {
			insertAt++
		}
		h.visibleToastsQ = append(h.visibleToastsQ, pluginToast{})
		copy(h.visibleToastsQ[insertAt+1:], h.visibleToastsQ[insertAt:])
		h.visibleToastsQ[insertAt] = toast
		if toast.remaining > 0 {
			h.startVisibleToastTimerLocked(insertAt)
		}
		return true
	}
	// Preempt the last visible plugin toast back into the front of the queue so
	// critical host notifications (e.g. permission review) are never starved.
	demoteIdx := -1
	for i := len(h.visibleToastsQ) - 1; i >= 0; i-- {
		if h.visibleToastsQ[i].PluginID != "" {
			demoteIdx = i
			break
		}
	}
	if demoteIdx >= 0 {
		demoted := h.visibleToastsQ[demoteIdx]
		if demoted.timer != nil {
			demoted.timer.Stop()
			demoted.timer = nil
			if !demoted.startedAt.IsZero() && demoted.remaining > 0 {
				elapsed := time.Since(demoted.startedAt)
				demoted.remaining = max(demoted.remaining-elapsed, pluginToastMinResume)
			}
		}
		demoted.hovered = false
		demoted.startedAt = time.Time{}
		h.visibleToastsQ = append(h.visibleToastsQ[:demoteIdx], h.visibleToastsQ[demoteIdx+1:]...)

		insertAt := 0
		for insertAt < len(h.visibleToastsQ) && h.visibleToastsQ[insertAt].PluginID == "" {
			insertAt++
		}
		h.visibleToastsQ = append(h.visibleToastsQ, pluginToast{})
		copy(h.visibleToastsQ[insertAt+1:], h.visibleToastsQ[insertAt:])
		h.visibleToastsQ[insertAt] = toast
		if toast.remaining > 0 {
			h.startVisibleToastTimerLocked(insertAt)
		}

		// Place demoted plugin toast at the front of the plugin backlog (after queued host toasts).
		qInsert := 0
		for qInsert < len(h.queuedToasts) && h.queuedToasts[qInsert].PluginID == "" {
			qInsert++
		}
		h.queuedToasts = append(h.queuedToasts, pluginToast{})
		copy(h.queuedToasts[qInsert+1:], h.queuedToasts[qInsert:])
		h.queuedToasts[qInsert] = demoted

		for len(h.visibleToastsQ)+len(h.queuedToasts) > pluginToastQueueMax {
			if !h.evictQueuedToastLocked(func(t pluginToast) bool { return t.PluginID != "" }) {
				h.evictQueuedToastLocked(func(pluginToast) bool { return true })
			}
		}
		return true
	}

	// All visible slots are already occupied by host notifications; queue ahead of plugin backlog.
	qInsert := 0
	for qInsert < len(h.queuedToasts) && h.queuedToasts[qInsert].PluginID == "" {
		qInsert++
	}
	h.queuedToasts = append(h.queuedToasts, pluginToast{})
	copy(h.queuedToasts[qInsert+1:], h.queuedToasts[qInsert:])
	h.queuedToasts[qInsert] = toast
	return false
}

func (h *pluginHostUI) canShowPluginToastLocked(t pluginToast) bool {
	if len(h.visibleToastsQ) >= pluginToastVisibleMax {
		return false
	}
	if t.remaining == 0 {
		totalPersistentPlugins := 0
		samePluginPersistent := 0
		for _, v := range h.visibleToastsQ {
			if v.PluginID != "" && v.remaining == 0 {
				totalPersistentPlugins++
				if v.PluginID == t.PluginID {
					samePluginPersistent++
				}
			}
		}
		if samePluginPersistent >= pluginToastPersistentPerSourceMax {
			return false
		}
		if totalPersistentPlugins >= pluginToastPersistentPluginVisibleMax {
			return false
		}
	}
	return true
}

func (h *pluginHostUI) countToastsLocked(pluginID string) int {
	n := 0
	for _, t := range h.visibleToastsQ {
		if t.PluginID == pluginID {
			n++
		}
	}
	for _, t := range h.queuedToasts {
		if t.PluginID == pluginID {
			n++
		}
	}
	return n
}

// evictQueuedToastLocked drops the oldest queued (not yet visible) toast
// matching keep; visible banners are never evicted by plugin pressure.
func (h *pluginHostUI) evictQueuedToastLocked(match func(pluginToast) bool) bool {
	for i := range h.queuedToasts {
		if match(h.queuedToasts[i]) {
			if h.queuedToasts[i].timer != nil {
				h.queuedToasts[i].timer.Stop()
				h.queuedToasts[i].timer = nil
			}
			h.queuedToasts = append(h.queuedToasts[:i], h.queuedToasts[i+1:]...)
			return true
		}
	}
	return false
}

func (h *pluginHostUI) startVisibleToastTimerLocked(idx int) {
	if h.closed || idx < 0 || idx >= len(h.visibleToastsQ) {
		return
	}
	t := &h.visibleToastsQ[idx]
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if t.remaining <= 0 || t.hovered {
		return
	}
	id := t.ID
	t.startedAt = time.Now()
	var tm *time.Timer
	tm = time.AfterFunc(t.remaining, func() {
		h.expireToast(id, tm)
	})
	t.timer = tm
}

func (h *pluginHostUI) expireToast(id uint64, tm *time.Timer) {
	select {
	case <-h.closing:
		return
	default:
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	idx := -1
	for i := range h.visibleToastsQ {
		if h.visibleToastsQ[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 || h.visibleToastsQ[idx].timer != tm || h.visibleToastsQ[idx].hovered {
		h.mu.Unlock()
		return
	}
	h.removeVisibleToastAtLocked(idx)
	h.mu.Unlock()
	h.w.RequestRedraw()
}

func (h *pluginHostUI) setToastHovered(id uint64, hovered bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	idx := -1
	for i := range h.visibleToastsQ {
		if h.visibleToastsQ[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	t := &h.visibleToastsQ[idx]
	if t.hovered == hovered {
		return
	}
	t.hovered = hovered
	if hovered {
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
			if !t.startedAt.IsZero() && t.remaining > 0 {
				elapsed := time.Since(t.startedAt)
				t.remaining = max(t.remaining-elapsed, pluginToastMinResume)
			}
		}
		t.startedAt = time.Time{}
		return
	}
	if t.remaining > 0 {
		h.startVisibleToastTimerLocked(idx)
	}
}

// dismissHostToast removes the visible or queued host toast showing msg.
func (h *pluginHostUI) dismissHostToast(msg string) {
	h.dismissHostToastIf(func(t pluginToast) bool { return t.Message == msg })
}

func (h *pluginHostUI) dismissHostToastIf(match func(pluginToast) bool) {
	var id uint64
	h.mu.Lock()
	for _, list := range [][]pluginToast{h.visibleToastsQ, h.queuedToasts} {
		for _, t := range list {
			if t.PluginID == "" && match(t) {
				id = t.ID
			}
		}
	}
	h.mu.Unlock()
	if id != 0 {
		h.finishToast(id)
	}
}

func (h *pluginHostUI) finishToast(id uint64) {
	_, _ = h.takeToast(id)
}

func (h *pluginHostUI) takeToast(id uint64) (pluginToast, bool) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return pluginToast{}, false
	}
	for i := range h.visibleToastsQ {
		if h.visibleToastsQ[i].ID == id {
			taken := h.visibleToastsQ[i]
			taken.timer = nil
			h.removeVisibleToastAtLocked(i)
			h.mu.Unlock()
			h.w.RequestRedraw()
			return taken, true
		}
	}
	for i := range h.queuedToasts {
		if h.queuedToasts[i].ID == id {
			taken := h.queuedToasts[i]
			if taken.timer != nil {
				taken.timer.Stop()
			}
			taken.timer = nil
			h.queuedToasts = append(h.queuedToasts[:i], h.queuedToasts[i+1:]...)
			h.mu.Unlock()
			h.w.RequestRedraw()
			return taken, true
		}
	}
	h.mu.Unlock()
	return pluginToast{}, false
}

func (h *pluginHostUI) removeVisibleToastAtLocked(idx int) {
	if idx < 0 || idx >= len(h.visibleToastsQ) {
		return
	}
	if h.visibleToastsQ[idx].timer != nil {
		h.visibleToastsQ[idx].timer.Stop()
		h.visibleToastsQ[idx].timer = nil
	}
	h.visibleToastsQ[idx] = pluginToast{}
	h.visibleToastsQ = append(h.visibleToastsQ[:idx], h.visibleToastsQ[idx+1:]...)
	h.promoteQueuedLocked()
}

func (h *pluginHostUI) promoteQueuedLocked() {
	// Promote queued host notifications first.
	for len(h.visibleToastsQ) < pluginToastVisibleMax {
		found := -1
		for i := range h.queuedToasts {
			if h.queuedToasts[i].PluginID == "" {
				found = i
				break
			}
		}
		if found < 0 {
			break
		}
		next := h.queuedToasts[found]
		h.queuedToasts = append(h.queuedToasts[:found], h.queuedToasts[found+1:]...)
		h.insertHostToastLocked(next)
	}
	// Promote queued plugin notifications that satisfy persistent visibility caps.
	for len(h.visibleToastsQ) < pluginToastVisibleMax {
		found := -1
		for i := range h.queuedToasts {
			if h.queuedToasts[i].PluginID != "" && h.canShowPluginToastLocked(h.queuedToasts[i]) {
				found = i
				break
			}
		}
		if found < 0 {
			break
		}
		next := h.queuedToasts[found]
		h.queuedToasts = append(h.queuedToasts[:found], h.queuedToasts[found+1:]...)
		h.visibleToastsQ = append(h.visibleToastsQ, next)
		idx := len(h.visibleToastsQ) - 1
		if next.remaining > 0 && !next.hovered {
			h.startVisibleToastTimerLocked(idx)
		}
	}
}

func (h *pluginHostUI) visibleToasts() []pluginToast {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.visibleToastsQ)
	if n == 0 {
		return nil
	}
	out := make([]pluginToast, n)
	for i := 0; i < n; i++ {
		cp := h.visibleToastsQ[i]
		cp.timer = nil
		out[i] = cp
	}
	return out
}

func toastSingleLineText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func hasWindowTopRightControls(c *ui.Context) bool {
	if bui.WindowControlsDrawn() {
		return true
	}
	return !theme.IsMacOS() && bui.TitleBar(c).Right > 0
}

func (h *pluginHostUI) renderToast(c *ui.Context, dockID string) {
	if dockID == bui.CornerDockEditor {
		h.presentReleaseNotice(c)
	}
	visible := h.visibleToasts()
	if len(visible) == 0 {
		return
	}
	if dockID == "" {
		dockID = bui.CornerDockWindow
	}
	bui.RegisterCornerDockItem(c, dockID, bui.CornerDockItem{
		Key:   "global-toast-stack",
		Order: bui.CornerDockOrderToast,
		Render: func(c *ui.Context) {
			pal := theme.Ocean()
			glassShell := theme.GlassShellEnabled()
			colW := bui.CornerDockMaxWidth(c, dockID)
			if colW <= 0 {
				colW, _ = c.Size()
			}
			_, maxW := bui.ToastWidthBounds(colW)

			stack := ui.Column(c.Key("global-toast-layer")).
				MaxWidth(maxW).
				Gap(theme.Space10).
				AlignItems(ui.End).
				PassThrough()
			stack.Children(func() {
				for i, toast := range visible {
					t := toast
					toneCol := pal.Accent
					borderCol := pal.MenuBorder
					switch t.Tone {
					case "success":
						toneCol = pal.Success
					case "error":
						toneCol = pal.Danger
						borderCol = pal.Danger.Alpha(0.35)
					case "warning":
						toneCol = pal.Warning
					}

					hasBody := t.Body != ""
					hasAction := t.Action != nil || t.OnAction != nil
					msgText := toastSingleLineText(t.Message)
					actLabel := ""
					if hasAction {
						actLabel = theme.Tr("查看", "View")
						if t.Action != nil && strings.TrimSpace(t.Action.Label) != "" {
							actLabel = t.Action.Label
						}
					}

					// Persistent errors always need a dismiss button. Timed, plain
					// messages use the smaller, button-free presentation.
					isSingleRow := !hasBody && !hasAction && t.remaining > 0 && !strings.Contains(t.Message, "\n")
					if isSingleRow {
						textW, _ := c.MeasureText(0, ui.Span{Text: msgText, Size: theme.FontBody, Weight: theme.WeightControl})
						isSingleRow = textW+theme.ToastBannerIconBox+theme.Space8+2*theme.Space12+theme.Space2 <= maxW
					}
					motion := bui.ToastBannerTransition(!isSingleRow, c.Preferences().ReduceMotion)
					var card ui.Element
					if isSingleRow {
						card = ui.Row(c.Key(fmt.Sprintf("global-toast-%d", t.ID))).
							MaxWidth(maxW).
							MinHeight(theme.ToastBannerPillMinHeight).
							Padding(theme.Space6, theme.Space12).
							Gap(theme.Space8).
							AlignItems(ui.Center).
							Transition(motion)
						bui.FloatingSurface(card, bui.FloatingPopover)
						if glassShell {
							card.Radius(theme.RadiusPill)
							if t.Tone == "error" {
								card.Border(theme.GlassBorderWidth, borderCol)
							}
						} else {
							card.Border(1, borderCol)
						}
					} else {
						card = ui.Column(c.Key(fmt.Sprintf("global-toast-%d", t.ID))).
							Width(min(theme.ToastBannerWidth, maxW)).
							MinHeight(theme.ToastBannerMinHeight).
							Padding(theme.Space12, theme.Space10, theme.Space10, theme.Space12).
							Gap(theme.Space6).
							Transition(motion)
						bui.FloatingSurface(card, bui.FloatingPopover)
						if glassShell {
							card.Radius(theme.RadiusMenuG)
							if t.Tone == "error" {
								card.Border(theme.GlassBorderWidth, borderCol)
							}
						} else {
							card.Border(1, borderCol)
						}
					}

					if i == 0 {
						bui.Probe(card, "global-toast")
					} else {
						bui.Probe(card, fmt.Sprintf("global-toast-%d", t.ID))
					}
					if t.remaining > 0 {
						h.setToastHovered(t.ID, card.Hovered())
					}

					closeRadius := theme.RadiusSM
					if glassShell {
						closeRadius = theme.RadiusPill
					}

					renderIcon := func() {
						iconWrap := ui.Row(c).Size(theme.ToastBannerIconBox, theme.ToastBannerIconBox).
							AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
						iconWrap.Children(func() {
							if t.Icon != nil && len(t.Icon.StrokePaths) > 0 {
								ic := pal.TintedIconColors(toneCol)
								ic.Line = pal.Text
								pluginui.DrawDuoSpec(c, *t.Icon, theme.ToastBannerIconBox, ic)
							} else {
								ic := pal.TintedIconColors(toneCol)
								pluginui.DrawDuoSpec(c, plugins.ToastToneIconSpec(t.Tone), theme.ToastBannerIconBox, ic)
							}
						})
					}

					renderAction := func() {
						noShrink := float32(0)
						btn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
							ID:          fmt.Sprintf("global-toast-action-%d", t.ID),
							Label:       actLabel,
							Style:       bui.ButtonLink,
							CompactText: true,
							Height:      theme.ToastBannerActionHeight,
							PaddingX:    theme.Space4,
							Shrink:      &noShrink,
						})
						if btn.Clicked() {
							if taken, ok := h.takeToast(t.ID); ok {
								if taken.OnAction != nil {
									taken.OnAction()
								} else if taken.PluginID != "" && taken.Action != nil {
									if sup := h.w.Plugins(); sup != nil {
										sup.TriggerToastActionAsync(taken.PluginID, taken.Action.ID, taken.Action.Payload, taken.ActionBinding)
									}
								}
							}
						}
					}

					renderClose := func() {
						cls := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
							ID:       fmt.Sprintf("global-toast-close-%d", t.ID),
							Variant:  bui.IconPlain,
							Size:     theme.ToastBannerCloseSize,
							Radius:   closeRadius,
							IconSize: theme.IconMicro,
							Label:    theme.Tr("关闭提示", "Dismiss"),
						})
						cls.Margin(-theme.Space2, 0, 0, 0)
						if i == 0 {
							bui.Probe(cls, "global-toast-close")
						}
						if cls.Clicked() {
							h.finishToast(t.ID)
						}
					}

					card.Children(func() {
						if isSingleRow {
							renderIcon()
							ui.Text(c, msgText).
								FontSize(theme.FontBody).
								FixedLineHeight(theme.LineBody).
								FontWeight(theme.WeightControl).
								TextColor(pal.Text).
								Grow(1).
								MinWidth(0).
								SingleLine()
							return
						}

						ui.Row(c).FillWidth().Gap(theme.Space10).AlignItems(ui.Start).Children(func() {
							renderIcon()
							textGroup := ui.Column(c.Key(fmt.Sprintf("global-toast-text-%d", t.ID))).
								Grow(1).MinWidth(0).Gap(theme.Space4)
							textGroup.Children(func() {
								ui.Text(c, msgText).
									FontSize(theme.FontBody).
									FixedLineHeight(theme.LineBody).
									FontWeight(theme.WeightControl).
									TextColor(pal.Text).
									MinWidth(0).
									MaxLines(4)
								if hasBody {
									ui.Text(c, t.Body).
										FontSize(theme.FontSmall).
										FixedLineHeight(theme.LineSmall).
										FontWeight(theme.WeightRegular).
										TextColor(pal.TextSecondary).
										MinWidth(0).
										MaxLines(4)
								}
							})
							renderClose()
						})

						if hasAction {
							ui.Row(c).FillWidth().PaddingX(theme.ToastBannerIconBox + theme.Space10 - theme.Space4).AlignItems(ui.Center).Children(renderAction)
						}
					})
				}
			})
		},
	})
}

func (h *pluginHostUI) OpenDialog(pluginID, dialogID string, checkValid func() error) (string, error) {
	type res struct {
		token string
		err   error
	}
	ch := make(chan res, 1)
	if cerr := h.onMainWait(func() {
		if checkValid != nil {
			if verr := checkValid(); verr != nil {
				ch <- res{err: verr}
				return
			}
		}
		sup := h.w.Plugins()
		if sup == nil {
			ch <- res{err: errors.New("plugin host unavailable")}
			return
		}
		if _, ok := sup.Dialog(pluginID, dialogID); !ok {
			ch <- res{err: errors.New("unknown dialog")}
			return
		}
		h.mu.Lock()
		if h.activeDialog != nil {
			h.mu.Unlock()
			ch <- res{err: errors.New("close the current dialog first")}
			return
		}
		h.nextDialogID++
		tok := fmt.Sprintf("dlg-%d", h.nextDialogID)
		h.activeDialog = &pluginDialogRef{PluginID: pluginID, DialogID: dialogID, Token: tok}
		h.mu.Unlock()
		sup.ResetDialogView(pluginID, dialogID, tok)
		h.w.RequestRedraw()
		ch <- res{token: tok}
	}); cerr != nil {
		return "", cerr
	}
	r := <-ch
	return r.token, r.err
}

func (h *pluginHostUI) ActiveDialogToken(pluginID, dialogID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.activeDialog != nil && h.activeDialog.PluginID == pluginID && h.activeDialog.DialogID == dialogID {
		return h.activeDialog.Token
	}
	return ""
}

func (h *pluginHostUI) CloseDialog(pluginID, dialogID string) {
	h.onMain(func() {
		h.closeDialogLocal(pluginID, dialogID)
	})
}

func (h *pluginHostUI) closeDialogLocal(pluginID, dialogID string) {
	var closedPlugin, closedDialog string
	h.mu.Lock()
	if h.activeDialog == nil {
		h.mu.Unlock()
		return
	}
	if (pluginID == "" || h.activeDialog.PluginID == pluginID) &&
		(dialogID == "" || h.activeDialog.DialogID == dialogID) {
		closedPlugin = h.activeDialog.PluginID
		closedDialog = h.activeDialog.DialogID
		h.activeDialog = nil
	}
	h.mu.Unlock()
	if closedPlugin != "" && closedDialog != "" {
		if sup := h.w.Plugins(); sup != nil {
			sup.ResetDialogView(closedPlugin, closedDialog, "")
		}
	}
	h.w.RequestRedraw()
}

func (h *pluginHostUI) hasDialog() bool {
	h.mu.Lock()
	ref := h.activeDialog
	h.mu.Unlock()
	if ref == nil {
		return false
	}
	sup := h.w.Plugins()
	if sup == nil {
		return false
	}
	_, ok := sup.Dialog(ref.PluginID, ref.DialogID)
	return ok
}

func (h *pluginHostUI) renderDialog(c *ui.Context) {
	h.mu.Lock()
	ref := h.activeDialog
	h.mu.Unlock()
	if ref == nil {
		return
	}
	sup := h.w.Plugins()
	if sup == nil {
		h.closeDialogLocal("", "")
		return
	}
	dlg, ok := sup.Dialog(ref.PluginID, ref.DialogID)
	if !ok {
		h.closeDialogLocal(ref.PluginID, ref.DialogID)
		return
	}

	pal := theme.Ocean()
	open := true
	id := "plugin-dialog-" + dlg.PluginID + "-" + dlg.ID
	bui.Dialog(c, id, dlg.Title, &open, bui.ModalLayout{
		Width:    float32(dlg.Width),
		Centered: true,
	}, func() {
		ui.Column(c.Key(id + "-body")).FillWidth().Padding(theme.Space20).Gap(theme.Space16).
			Transition(bui.SurfaceStageTransition()).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space12).Children(func() {
				ui.Row(c).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					if len(dlg.Icon.StrokePaths) > 0 {
						pluginui.DrawDuoSpec(c, dlg.Icon, theme.IconRow, pal.DuoIconColors(pal.Text))
					}
					bui.FadeText(c, dlg.Title).
						FontSize(theme.FontTitle).
						FixedLineHeight(theme.LineTitle).
						FontWeight(theme.WeightTitle).
						TextColor(pal.Text).
						MinWidth(0).
						Shrink(1)
				})
				cls := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
					ID:      id + "-close",
					Label:   theme.Tr("关闭", "Close"),
					Tooltip: theme.Tr("关闭", "Close"),
				})
				if cls.Clicked() {
					open = false
				}
			})
			if h.w.pluginsUI != nil {
				h.w.pluginsUI.RenderSurface(c, dlg.PluginID, plugins.DialogSurface(dlg.ID))
			}
		})
	})
	if !open {
		h.closeDialogLocal(dlg.PluginID, dlg.ID)
	}
}

func (h *pluginHostUI) OpenNote(notebookRoot, relPath string, rootInfo os.FileInfo, content []byte, checkValid func() error) error {
	ch := make(chan error, 1)
	if err := h.onMainWait(func() {
		openErr := h.w.openRootValidatedNote(notebookRoot, relPath, rootInfo, content, checkValid)
		h.w.RequestRedraw()
		ch <- openErr
	}); err != nil {
		return err
	}
	return <-ch
}

func (h *pluginHostUI) setEditorFocus(notePath string, focused bool) {
	h.mu.Lock()
	h.editorFocusNote = notePath
	h.editorHasFocus = focused
	h.mu.Unlock()
}

func pluginSelectionToken(sess *editor.Session) string {
	path, rev, anchor, head, selected := sess.SelectionKey()
	key := fmt.Sprintf("%p/%q/%d/%#v/%#v/%t", sess, path, rev, anchor, head, selected)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func (h *pluginHostUI) EditorSelection() (plugins.EditorSelection, error) {
	type result struct {
		sel plugins.EditorSelection
		err error
	}
	ch := make(chan result, 1)
	if cerr := h.onMainWait(func() {
		var (
			out plugins.EditorSelection
			err error
		)
		defer func() { ch <- result{out, err} }()
		if h.w.modals != nil && h.w.modals.IsSettingsOpen() {
			err = errors.New("no active note editor")
			return
		}
		if (h.w.exportCtrl != nil && h.w.exportCtrl.IsOpen()) || h.w.IsPageHistoryOpen() {
			err = errors.New("no active note editor")
			return
		}
		activeTab := h.w.ActiveNotePath()
		if h.w.noteSourceActive(activeTab) || h.w.SurfaceFor(activeTab) != nil {
			var target pluginFileTarget
			target, err = h.w.pluginFileTarget()
			if err == nil {
				out, err = target.selection()
			}
			return
		}
		if activeTab == "" {
			err = errors.New("no active note editor")
			return
		}
		sess := h.w.SessionFor(activeTab)
		if sess == nil || !sess.IsMarkdownNote() || sess.HasMindMapFullscreen() {
			err = errors.New("no active note editor")
			return
		}
		noteRel := ""
		if sup := h.w.Plugins(); sup != nil {
			noteRel = sup.ActiveNoteRel()
		}
		h.mu.Lock()
		hasFocus := h.editorHasFocus && h.editorFocusNote == activeTab
		h.mu.Unlock()
		out = plugins.EditorSelection{
			Kind:     "markdown",
			Note:     noteRel,
			Token:    pluginSelectionToken(sess),
			Text:     sess.SelectedMarkdownForPlugin(),
			HasFocus: hasFocus,
		}
	}); cerr != nil {
		return plugins.EditorSelection{}, cerr
	}
	r := <-ch
	return r.sel, r.err
}

func (h *pluginHostUI) EditorInsert(pluginID, expectedRoot, expectedNote, mode, text, expectedSelection string, checkValid func() error) error {
	return h.applyPluginEditorEdit(pluginID, func(out *pluginEditOutcome) {
		if checkValid != nil {
			if verr := checkValid(); verr != nil {
				out.err = verr
				return
			}
		}
		if h.w.modals != nil && h.w.modals.IsSettingsOpen() {
			out.err = errors.New("no active note editor")
			return
		}
		if (h.w.exportCtrl != nil && h.w.exportCtrl.IsOpen()) || h.w.IsPageHistoryOpen() {
			out.err = errors.New("no active note editor")
			return
		}
		activeTab := h.w.ActiveNotePath()
		if activeTab == "" {
			out.err = errors.New("no active editor")
			return
		}
		activeRoot := strings.TrimSpace(h.w.State().Folder)
		if expectedRoot != "" {
			expAbs, errA := filepath.Abs(expectedRoot)
			actAbs, errB := filepath.Abs(activeRoot)
			if errA != nil || errB != nil || expAbs != actAbs {
				out.err = errors.New("active notebook changed")
				return
			}
		}
		if expectedNote != "" {
			if expectedRoot != "" {
				expTab := filepath.Clean(filepath.Join(expectedRoot, filepath.FromSlash(expectedNote)))
				if filepath.Clean(activeTab) != expTab {
					out.err = errors.New("active note changed")
					return
				}
			} else if sup := h.w.Plugins(); sup == nil || sup.ActiveNoteRel() != expectedNote {
				out.err = errors.New("active note changed")
				return
			}
		}
		// Source and table views have their own selection. Never consult
		// the hidden block session, even if a caller still holds its token.
		if h.w.noteSourceActive(activeTab) || h.w.SurfaceFor(activeTab) != nil {
			target, err := h.w.pluginFileTarget()
			if err == nil {
				err = target.insert(h, pluginID, mode, text, expectedSelection)
			}
			out.err = err
			return
		}
		sess := h.w.SessionFor(activeTab)
		if sess == nil || !sess.IsMarkdownNote() || sess.HasMindMapFullscreen() {
			out.err = errors.New("no active note editor")
			return
		}
		if expectedSelection != "" && expectedSelection != pluginSelectionToken(sess) {
			out.err = fmt.Errorf("selection changed: %w", plugins.ErrNoteConflict)
			return
		}
		rb := sess.CaptureHostEditRollback()
		replaceSelection := mode != "insert"
		if !sess.InsertMarkdown(text, replaceSelection) {
			out.err = errors.New("editor insert rejected")
			return
		}
		out.activeTab = activeTab
		out.sess = sess
		out.rollback = rb
	})
}

type pluginEditOutcome struct {
	err                  error
	activeTab            string
	sess                 *editor.Session
	docRev               uint64
	rollback             editor.HostEditRollback
	saveGen              uint64
	batch                []pendingSessionSave
	inFlight             bool
	stoppedAutoSaveTimer bool
	syncErr              error
	rolledBack           bool
}

// Only changes that set out.sess need a Markdown save. Selection changes
// and no-ops never flush unrelated edits or change save attribution.
func (h *pluginHostUI) applyPluginEditorEdit(pluginID string, edit func(*pluginEditOutcome)) error {
	ch := make(chan pluginEditOutcome, 1)
	if cerr := h.onMainWait(func() {
		var out pluginEditOutcome
		defer func() { ch <- out }()
		edit(&out)
		if out.err != nil || out.sess == nil {
			return
		}
		activeTab, sess := out.activeTab, out.sess
		out.docRev = sess.DocRev()
		h.mu.Lock()
		h.insertSource[filepath.Clean(activeTab)] = pluginID
		h.mu.Unlock()
		h.w.mu.Lock()
		virtual := h.w.draftTabs[activeTab]
		syncInline := h.w.win == nil || bui.IsProbeEnabled()
		if !virtual && !syncInline {
			if h.w.autoSaveTimer != nil {
				h.w.autoSaveTimer.Stop()
				h.w.autoSaveTimer = nil
				out.stoppedAutoSaveTimer = true
			}
			h.w.saveGeneration++
			out.saveGen = h.w.saveGeneration
			h.w.pluginInsertInFlight[activeTab]++
			out.inFlight = true
			out.batch = append(out.batch, pendingSessionSave{
				path: activeTab,
				sess: sess,
				rev:  out.docRev,
				md:   sess.Markdown(),
			})
		}
		h.w.mu.Unlock()
		if !virtual && syncInline {
			if err := h.w.flushSingleSessionNoRecovery(activeTab, out.docRev); err != nil {
				// Disk save conflicted/failed in headless mode: revert atomically
				// without touching redo history, in-progress annotation drafts, or existing recovery files.
				if sess.DocRev() == out.docRev && sess.RollbackHostEdit(out.rollback) {
					h.w.mu.Lock()
					if h.w.autoSaveTimer != nil {
						h.w.autoSaveTimer.Stop()
						h.w.autoSaveTimer = nil
					}
					h.w.saveGeneration++
					h.w.mu.Unlock()
					out.rolledBack = true
				}
				h.mu.Lock()
				delete(h.insertSource, filepath.Clean(activeTab))
				h.mu.Unlock()
				out.syncErr = err
			}
		}
		h.w.RequestRedraw()
	}); cerr != nil {
		return cerr
	}
	res := <-ch
	insertSucceeded := false
	if res.inFlight {
		defer func() {
			var reschedule bool
			h.w.mu.Lock()
			if n := h.w.pluginInsertInFlight[res.activeTab]; n <= 1 {
				delete(h.w.pluginInsertInFlight, res.activeTab)
			} else {
				h.w.pluginInsertInFlight[res.activeTab] = n - 1
			}
			deferred := h.w.autoSaveDeferred[res.activeTab]
			delete(h.w.autoSaveDeferred, res.activeTab)
			if s := h.w.sessions[res.activeTab]; s != nil && s.Dirty() && !h.w.draftTabs[res.activeTab] {
				if deferred || res.stoppedAutoSaveTimer || insertSucceeded {
					reschedule = true
				}
			} else if res.stoppedAutoSaveTimer {
				reschedule = true
			}
			h.w.mu.Unlock()
			if reschedule {
				_ = h.onMainWait(func() {
					h.w.flushOrScheduleDirtySessions()
				})
			}
		}()
	}
	if res.err != nil {
		return res.err
	}
	if res.syncErr != nil {
		if res.rolledBack {
			return fmt.Errorf("%w: disk save failed and editor insert was reverted: %v", plugins.ErrNoteConflict, res.syncErr)
		}
		return fmt.Errorf("%w: inserted into editor draft but disk save failed: %v", plugins.ErrNoteConflict, res.syncErr)
	}
	if len(res.batch) > 0 {
		errs, completed := h.w.runSessionSaves(res.saveGen, res.batch, true)
		saveErr := errs[res.activeTab]
		if saveErr == nil && !completed[res.activeTab] {
			saveErr = errors.New("disk save did not complete")
		}
		if saveErr != nil {
			rolledBack := false
			_ = h.onMainWait(func() {
				h.w.mu.RLock()
				sess := h.w.sessions[res.activeTab]
				h.w.mu.RUnlock()
				if sess != nil && sess == res.sess && sess.DocRev() == res.docRev && sess.RollbackHostEdit(res.rollback) {
					h.w.mu.Lock()
					if h.w.autoSaveTimer != nil {
						h.w.autoSaveTimer.Stop()
						h.w.autoSaveTimer = nil
					}
					h.w.saveGeneration++
					h.w.mu.Unlock()
					rolledBack = true
				}
				h.mu.Lock()
				delete(h.insertSource, filepath.Clean(res.activeTab))
				h.mu.Unlock()
				h.w.RequestRedraw()
			})
			if rolledBack {
				return fmt.Errorf("%w: disk save failed and editor insert was reverted: %v", plugins.ErrNoteConflict, saveErr)
			}
			return fmt.Errorf("%w: inserted into editor draft but disk save failed: %v", plugins.ErrNoteConflict, saveErr)
		}
		insertSucceeded = true
	}
	return nil
}

// Status reports host AI availability and capabilities for plugin host.ai.status calls.
func (h *pluginHostUI) Status() plugins.AIStatus {
	if h == nil || h.w == nil || h.w.ai == nil {
		return plugins.AIStatus{}
	}
	enabled := h.w.ai.Enabled()
	ready := enabled && h.w.ai.IsLiveProviderReady()
	streaming := enabled && h.w.ai.IsStreaming()
	if !ready {
		return plugins.AIStatus{
			Enabled:   enabled,
			Ready:     false,
			Streaming: streaming,
		}
	}
	proto, modelName := h.w.ai.DefaultModelInfo()
	hasProto := proto != ""
	return plugins.AIStatus{
		Enabled:        enabled,
		Ready:          true,
		Streaming:      streaming,
		Protocol:       proto,
		Model:          modelName,
		SupportsImages: hasProto,
		SupportsAudio:  proto == string(model.ProtocolOpenAI),
		SupportsTools:  hasProto,
		SupportsStream: hasProto,
	}
}

// Complete runs a single- or multi-turn completion via ai.Controller.CompleteMessages.
func (h *pluginHostUI) Complete(ctx context.Context, req plugins.AICompleteRequest) (plugins.AICompleteResult, error) {
	if h == nil || h.w == nil || h.w.ai == nil {
		return plugins.AICompleteResult{}, errors.New("host AI service unavailable")
	}
	if !h.w.ai.Enabled() {
		return plugins.AICompleteResult{}, errors.New(theme.Tr("AI Agent 已关闭", "AI Agent is off"))
	}
	if !h.w.ai.IsLiveProviderReady() {
		return plugins.AICompleteResult{}, errors.New(theme.Tr("AI 供应商尚未配置或未就绪", "AI provider is not configured or ready"))
	}
	apiReq := buildAICompletionRequest(req)
	res, err := h.w.ai.CompleteMessages(ctx, apiReq)
	if err != nil {
		return plugins.AICompleteResult{}, err
	}
	out := plugins.AICompleteResult{
		Text:         res.Text,
		Model:        res.Model,
		Thinking:     res.Thinking,
		FinishReason: res.FinishReason,
	}
	if len(res.ToolCalls) > 0 {
		out.ToolCalls = make([]plugins.AIToolCall, len(res.ToolCalls))
		for i, tc := range res.ToolCalls {
			out.ToolCalls[i] = plugins.AIToolCall{
				ID:        tc.ID,
				Name:      tc.Name,
				Arguments: tc.Arguments,
			}
		}
	}
	return out, nil
}

func buildAICompletionRequest(req plugins.AICompleteRequest) ai.CompletionRequest {
	var apiMsgs []map[string]any
	if len(req.Messages) > 0 {
		apiMsgs = make([]map[string]any, 0, len(req.Messages))
		for _, msg := range req.Messages {
			switch msg.Role {
			case "system":
				apiMsgs = append(apiMsgs, map[string]any{
					"role":    "system",
					"content": msg.Content,
				})
			case "tool":
				apiMsgs = append(apiMsgs, map[string]any{
					"role":         "tool",
					"tool_call_id": msg.ToolCallID,
					"content":      msg.Content,
				})
			case "assistant":
				m := map[string]any{
					"role":    "assistant",
					"content": msg.Content,
				}
				if len(msg.ToolCalls) > 0 {
					rawCalls := make([]map[string]any, 0, len(msg.ToolCalls))
					for _, tc := range msg.ToolCalls {
						args := tc.Arguments
						if strings.TrimSpace(args) == "" {
							args = "{}"
						}
						rawCalls = append(rawCalls, map[string]any{
							"id":   tc.ID,
							"type": "function",
							"function": map[string]any{
								"name":      tc.Name,
								"arguments": args,
							},
						})
					}
					m["tool_calls"] = rawCalls
				}
				apiMsgs = append(apiMsgs, m)
			default: // "user"
				if len(msg.Parts) > 0 {
					parts := make([]map[string]any, 0, len(msg.Parts)+1)
					if msg.Content != "" {
						parts = append(parts, map[string]any{"type": "text", "text": msg.Content})
					}
					for _, pt := range msg.Parts {
						switch pt.Type {
						case "text":
							parts = append(parts, map[string]any{"type": "text", "text": pt.Text})
						case "image":
							parts = append(parts, map[string]any{
								"type": "image_url",
								"image_url": map[string]any{
									"url": "data:" + pt.MimeType + ";base64," + pt.DataBase64,
								},
							})
						case "audio":
							parts = append(parts, map[string]any{
								"type": "input_audio",
								"input_audio": map[string]any{
									"data":   pt.DataBase64,
									"format": pt.Format,
								},
							})
						}
					}
					apiMsgs = append(apiMsgs, map[string]any{
						"role":    "user",
						"content": parts,
					})
				} else {
					apiMsgs = append(apiMsgs, map[string]any{
						"role":    "user",
						"content": msg.Content,
					})
				}
			}
		}
	} else {
		apiMsgs = make([]map[string]any, 0, 2)
		if strings.TrimSpace(req.SystemPrompt) != "" {
			apiMsgs = append(apiMsgs, map[string]any{"role": "system", "content": req.SystemPrompt})
		}
		apiMsgs = append(apiMsgs, map[string]any{"role": "user", "content": req.UserPrompt})
	}

	var apiTools []any
	if len(req.Tools) > 0 {
		apiTools = make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn := map[string]any{
				"name":       t.Name,
				"parameters": params,
			}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			apiTools = append(apiTools, map[string]any{
				"type":     "function",
				"function": fn,
			})
		}
	}

	var onDelta func(ai.CompletionDelta)
	if req.Stream && req.OnStream != nil {
		onDelta = func(d ai.CompletionDelta) {
			req.OnStream(plugins.AIStreamEvent{
				Delta:    d.Delta,
				Thinking: d.Thinking,
			})
		}
	}

	return ai.CompletionRequest{
		Messages: apiMsgs,
		Tools:    apiTools,
		Thinking: req.Thinking,
		OnDelta:  onDelta,
	}
}

// OpenWithPrompt opens a draft and leaves sending to the user.
func (h *pluginHostUI) OpenWithPrompt(req plugins.AIOpenPromptRequest) error {
	if h == nil || h.w == nil || h.w.ai == nil {
		return errors.New("host AI service unavailable")
	}
	if !h.w.ai.Enabled() {
		return errors.New(theme.Tr("AI Agent 已关闭", "AI Agent is off"))
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return errors.New("prompt is required")
	}

	ch := make(chan error, 1)
	if cerr := h.onMainWait(func() {
		if h.w.ai.HasComposerDraft() || h.w.ai.IsStreaming() {
			ch <- errors.New(theme.Tr("请先处理当前 AI 草稿或等待生成结束", "Finish your AI draft or wait for generation to end"))
			return
		}
		if noteRel := strings.TrimSpace(req.NotePath); noteRel != "" {
			nbRoot := strings.TrimSpace(h.w.State().Folder)
			if nbRoot == "" {
				ch <- errors.New("active notebook is unavailable")
				return
			}
			absRoot, err := filepath.Abs(nbRoot)
			if err != nil {
				ch <- err
				return
			}
			absNote := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(noteRel)))
			rel, err := filepath.Rel(absRoot, absNote)
			if err != nil || !filepath.IsLocal(rel) {
				ch <- errors.New("note path escapes active notebook")
				return
			}
			if err := h.w.OpenNote(absNote, 0); err != nil {
				ch <- err
				return
			}
		}
		h.w.tabMenu.Close()
		h.w.sidebarUI.ClosePopups()
		h.w.edgeFloat.DismissAll(h.w)
		h.closePanelLocal("", "")
		h.w.ai.SetOpen(true)
		h.w.ai.SetDraftText(prompt)
		h.w.RequestRedraw()
		ch <- nil
	}); cerr != nil {
		return cerr
	}
	return <-ch
}
