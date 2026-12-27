package app

import (
	"errors"

	"block/internal/plugins"
	"block/internal/theme"
)

// Called on the UI thread immediately before a plugin changes the workspace.
func (h *pluginHostUI) pluginWorkspaceAvailable() bool {
	w := h.w
	if win := w.Window(); win != nil && !win.IsFocused() {
		return false
	}
	if w.modals.IsSettingsOpen() || w.modals.HasActiveModal() || w.modals.IsRecordingShortcut() ||
		w.hasActivePluginModal() || w.HasCollabModalOpen() || w.palette.IsOpen() || w.IsPageHistoryOpen() || w.exportCtrl.IsOpen() ||
		w.sidebarUI.HasActiveOverlay() || w.activePluginStage() != nil || w.isVideoTheaterOpen() ||
		w.modals.IsFeedbackLightboxOpen() || (w.pluginsUI != nil && w.pluginsUI.IsStoreLightboxOpen()) ||
		(w.ai != nil && (w.ai.IsLightboxOpen() || (w.ai.IsOpen() && w.ai.IsFullscreen()))) {
		return false
	}
	sess := w.ActiveSession()
	return sess == nil || !sess.IsLightboxOpen()
}

// Keep the allowlist next to its UI preconditions. Never synthesize shortcuts
// or send unknown identifiers through the general menu dispatcher.
func (h *pluginHostUI) BuiltinCommands(id string, allowed func() bool) ([]plugins.CallableCommand, error) {
	var items []plugins.CallableCommand
	var result error
	if err := h.onMainWait(func() {
		w := h.w
		if !h.pluginWorkspaceAvailable() || (id != "" && !allowed()) {
			result = errors.New("command surface unavailable")
			return
		}
		sess := w.ActiveSession()
		note := sess != nil && !w.noteSourceActive(w.ActiveNotePath())
		if note && sess.MindMapBlocksPluginCommands() {
			result = errors.New("mind map interaction in progress")
			return
		}
		fullMap := note && sess.HasMindMapFullscreen()
		surf := w.ActiveSurface()
		find := sess != nil || surf != nil && (surf.ShowsSource() || surf.csv != nil && surf.csv.sheet != nil)
		commands := []struct {
			id, title string
			available bool
			run       func() bool
		}{
			{"toggle_sidebar", theme.Tr("显示或隐藏侧栏", "Toggle sidebar"), !fullMap, func() bool { w.ToggleSidebar(0); return true }},
			{"command_palette", theme.Tr("命令面板", "Command palette"), true, func() bool { w.ToggleCommandPalette(); return w.palette.IsOpen() }},
			{"find", theme.Tr("查找", "Find"), find, func() bool { return w.TriggerFind(false) }},
			{"zoom_in", theme.Tr("放大", "Zoom in"), true, func() bool { w.HandleZoomShortcut(1); return true }},
			{"zoom_out", theme.Tr("缩小", "Zoom out"), true, func() bool { w.HandleZoomShortcut(-1); return true }},
			{"zoom_reset", theme.Tr("重置缩放", "Reset zoom"), true, func() bool { w.HandleZoomShortcut(0); return true }},
		}
		for _, cmd := range commands {
			if id != "" {
				if cmd.id == id && cmd.available && cmd.run() {
					return
				}
				continue
			}
			item := plugins.CallableCommand{ID: cmd.id, Title: cmd.title, Available: cmd.available}
			if !cmd.available {
				item.Reason = "unavailable in current view"
			}
			items = append(items, item)
		}
		if id != "" {
			result = errors.New("built-in command unavailable")
		}
	}); err != nil {
		return nil, err
	}
	return items, result
}
