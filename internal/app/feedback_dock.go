package app

import (
	"github.com/egoist/mygo/ui"

	"block/internal/icons"
	"block/internal/theme"
	blockui "block/internal/ui"
)

// The feedback chat shares the right-hand dock with the AI panel and plugin
// panels: one of them shows at a time, and the newest one opened wins.

// syncFeedbackDock settles who owns the right dock this frame: feedback that
// just opened closes the AI and plugin panels; an AI or plugin panel opened
// while feedback shows closes feedback.
func (w *Workspace) syncFeedbackDock() {
	open := w.modals.IsFeedbackOpen()
	aiOpen := w.ai != nil && w.ai.IsOpen()
	pluginOpen := w.pluginUI != nil && w.pluginUI.hasOpenPanel()
	switch {
	case open && !w.feedbackDockOpen:
		if aiOpen {
			w.ai.SetOpen(false)
		}
		if pluginOpen {
			w.pluginUI.closePanelLocal("", "")
		}
		w.edgeFloat.DismissAll(w)
	case open && (aiOpen || pluginOpen):
		w.modals.CloseFeedback()
		open = false
	}
	w.feedbackDockOpen = open
}

func (w *Workspace) feedbackPanelWidth() float32 {
	if w.feedbackPanelW <= 0 {
		return ClampChatWidth(ChatDefaultW)
	}
	return ClampChatWidth(w.feedbackPanelW)
}

func (w *Workspace) renderFeedbackDock(c *ui.Context, open bool, layout ShellLayout, gap float32, handoff blockui.DockHandoff, wrap func(ui.Element) ui.Element) float32 {
	return blockui.DockPanelGapHandoff(c, "docked-feedback-slot", open, layout.ChatWidth, gap, true, false, handoff, func() {
		pal := theme.Ocean()
		blockui.DockResizeHandle(c, "feedback-panel-resize", layout.ChatWidth, layout.ChatMaxWidth, func(width float32) {
			clamped := ClampChatWidth(width)
			if w.feedbackPanelW != clamped {
				w.feedbackPanelW = clamped
				w.scheduleSaveFeedbackPanelWidth(clamped)
			}
		})
		host := ui.Row(c.Key("feedback-panel-host")).FillHeight().Shrink(0)
		if wrap != nil {
			host = wrap(host)
		}
		host.Children(func() {
			glassShell := theme.GlassShellEnabled()
			glassEdges := glassShell && !theme.GlassUsesOpaqueSurface(c.Preferences())
			col := ui.Column(c.Key("feedback-side-panel")).FillHeight().Width(layout.ChatWidth).Shrink(0).TextColor(pal.Text)
			if !glassShell {
				col.Background(pal.Paper)
			}
			blockui.Probe(col, "feedback-side-panel")
			col.Children(func() {
				blockui.DockHeader(c, "feedback-panel-header", glassEdges, false).Children(func() {
					viewingLog := w.modals.IsFeedbackViewingLog()
					title := theme.Tr("反馈", "Feedback")
					if viewingLog {
						if w.modals.IsFeedbackLogIncluded() {
							title = theme.Tr("将要发送的日志", "Log to be sent")
						} else {
							title = theme.Tr("诊断日志", "Diagnostic log")
						}
					}
					blockui.DockTitle(c, title, false)
					ui.Spacer(c)
					btnSize, btnRad := float32(0), float32(0)
					if glassShell {
						btnSize, btnRad = theme.GlassCapsuleBtnSize, theme.RadiusPill
					}
					renderAction := func() {
						if viewingLog {
							backBtn := blockui.IconButton(c, icons.ArrowLeft, blockui.IconButtonOptions{
								ID:      "feedback-log-back",
								Label:   theme.Tr("返回反馈", "Back to feedback"),
								Tooltip: theme.Tr("返回", "Back"),
								Size:    btnSize,
								Radius:  btnRad,
							})
							if backBtn.Clicked() {
								w.modals.CloseFeedbackLog()
							}
							return
						}
						closeBtn := blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
							ID:      "feedback-panel-close",
							Label:   theme.Tr("关闭反馈", "Close feedback"),
							Tooltip: theme.Tr("关闭", "Close"),
							Size:    btnSize,
							Radius:  btnRad,
						})
						if closeBtn.Clicked() {
							w.modals.CloseFeedback()
						}
					}
					if glassShell {
						blockui.GlassCapsuleSurface(
							ui.Row(c.Key("feedback-panel-header-capsule")).Shrink(0).PaddingX(theme.Space4).Gap(theme.Space2).AlignItems(ui.Center),
						).Children(renderAction)
					} else {
						renderAction()
					}
				})
				padTop := float32(0)
				if glassEdges {
					padTop = theme.GlassTopOverlayClear
				}
				w.modals.RenderFeedbackPanel(c, padTop)
			})
		})
	})
}
