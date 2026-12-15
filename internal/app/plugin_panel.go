package app

import (
	"errors"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (h *pluginHostUI) OpenPanel(pluginID, panelID string) {
	h.onMain(func() {
		_, _ = h.openPanelLocal(pluginID, panelID)
	})
}

func (h *pluginHostUI) ClosePanel(pluginID, panelID string) {
	h.onMain(func() {
		h.closePanelLocal(pluginID, panelID)
	})
}

func (h *pluginHostUI) TogglePanel(pluginID, panelID string) (bool, error) {
	type res struct {
		open bool
		err  error
	}
	ch := make(chan res, 1)
	if err := h.onMainWait(func() {
		open, terr := h.togglePanelLocal(pluginID, panelID)
		ch <- res{open: open, err: terr}
	}); err != nil {
		return false, err
	}
	r := <-ch
	return r.open, r.err
}

func (h *pluginHostUI) togglePanelLocal(pluginID, panelID string) (bool, error) {
	h.mu.Lock()
	isSame := h.activePanel != nil && h.activePanel.PluginID == pluginID && h.activePanel.PanelID == panelID
	h.mu.Unlock()
	if isSame {
		h.closePanelLocal(pluginID, panelID)
		return false, nil
	}
	return h.openPanelLocal(pluginID, panelID)
}

func (h *pluginHostUI) openPanelLocal(pluginID, panelID string) (bool, error) {
	sup := h.w.Plugins()
	if sup == nil {
		return false, errors.New("plugin host unavailable")
	}
	if _, ok := sup.Panel(pluginID, panelID); !ok {
		return false, errors.New("unknown or disabled panel")
	}
	ref := &pluginPanelRef{PluginID: pluginID, PanelID: panelID}
	h.mu.Lock()
	h.activePanel = ref
	h.lastPanel = ref
	h.mu.Unlock()

	if h.w.ai != nil && h.w.ai.IsOpen() {
		h.w.ai.SetOpen(false)
	}
	h.w.edgeFloat.DismissAll(h.w)
	h.w.RequestRedraw()
	return true, nil
}

func (h *pluginHostUI) closePanelLocal(pluginID, panelID string) {
	h.mu.Lock()
	if h.activePanel == nil {
		h.mu.Unlock()
		return
	}
	if (pluginID == "" || h.activePanel.PluginID == pluginID) &&
		(panelID == "" || h.activePanel.PanelID == panelID) {
		h.activePanel = nil
	}
	h.mu.Unlock()
	h.w.RequestRedraw()
}

func (h *pluginHostUI) isPanelActive(pluginID, panelID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activePanel != nil && h.activePanel.PluginID == pluginID && h.activePanel.PanelID == panelID
}

func (h *pluginHostUI) hasOpenPanel() bool {
	h.mu.Lock()
	ref := h.activePanel
	h.mu.Unlock()
	if ref == nil {
		return false
	}
	sup := h.w.Plugins()
	if sup == nil {
		return false
	}
	if _, ok := sup.Panel(ref.PluginID, ref.PanelID); !ok {
		h.mu.Lock()
		if h.activePanel == ref {
			h.activePanel = nil
		}
		h.mu.Unlock()
		return false
	}
	return true
}

func (h *pluginHostUI) panelWidth() float32 {
	h.mu.Lock()
	w := h.panelWidthVal
	h.mu.Unlock()
	return ClampChatWidth(w)
}

func (h *pluginHostUI) setPanelWidth(w float32) {
	clamped := ClampChatWidth(w)
	h.mu.Lock()
	changed := h.panelWidthVal != clamped
	h.panelWidthVal = clamped
	h.mu.Unlock()
	if changed && h.w != nil {
		h.w.scheduleSavePluginPanelWidth(clamped)
	}
}

func (h *pluginHostUI) currentOrClosingPanel() *pluginPanelRef {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.activePanel != nil {
		return h.activePanel
	}
	return h.lastPanel
}

type pluginPanelScrollKey struct{}

// renderDockedPanel must run every frame, open or not, so the shared dock
// motion animates a plugin panel opened or closed through the plugin API;
// wrap styles its surface (the glass slab) inside the moving slot.
func (h *pluginHostUI) renderDockedPanel(c *ui.Context, open bool, layout ShellLayout, gap float32, handoff blockui.DockHandoff, wrap func(ui.Element) ui.Element) float32 {
	return blockui.DockPanelGapHandoff(c, "docked-plugin-slot", open, layout.ChatWidth, gap, true, false, handoff, func() {
		ref := h.currentOrClosingPanel()
		if ref == nil {
			return
		}
		sup := h.w.Plugins()
		if sup == nil {
			return
		}
		panel, ok := sup.Panel(ref.PluginID, ref.PanelID)
		if !ok {
			return
		}
		pal := theme.Ocean()
		blockui.DockResizeHandle(c, "plugin-panel-resize", layout.ChatWidth, layout.ChatMaxWidth, h.setPanelWidth)
		host := ui.Row(c.Key("plugin-panel-host")).FillHeight().Shrink(0)
		if wrap != nil {
			host = wrap(host)
		}
		host.Children(func() {
			glassShell := theme.GlassShellEnabled()
			glassEdges := glassShell && !theme.GlassUsesOpaqueSurface(c.Preferences())
			col := ui.Column(c.Key("plugin-side-panel")).FillHeight().Width(layout.ChatWidth).Shrink(0).
				TextColor(pal.Text)
			if !glassShell {
				col.Background(pal.Paper)
			}
			blockui.Probe(col, "plugin-side-panel")
			col.Children(func() {
				const hdrHeight = theme.GlassTopOverlayClear
				blockui.DockHeader(c, "plugin-panel-header", glassEdges, false).Children(func() {
					if len(panel.Icon.StrokePaths) > 0 {
						pluginui.DrawDuoSpec(c, panel.Icon, theme.IconRow, pal.DuoIconColors(pal.Text))
					}
					blockui.DockTitle(c, panel.Title, false)
					ui.Spacer(c)
					renderActions := func() {
						btnSize := float32(0)
						btnRad := float32(0)
						if glassShell {
							btnSize = theme.GlassCapsuleBtnSize
							btnRad = theme.RadiusPill
						}
						closeBtn := blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
							ID:      "plugin-panel-close",
							Label:   theme.Tr("关闭面板", "Close panel"),
							Tooltip: theme.Tr("关闭", "Close"),
							Size:    btnSize,
							Radius:  btnRad,
						})
						if closeBtn.Clicked() {
							h.closePanelLocal(panel.PluginID, panel.ID)
						}
					}
					if glassShell {
						capRow := blockui.GlassCapsuleSurface(
							ui.Row(c.Key("plugin-panel-header-capsule")).Shrink(0).PaddingX(theme.Space4).Gap(theme.Space2).AlignItems(ui.Center),
						)
						capRow.Children(renderActions)
					} else {
						renderActions()
					}
				})

				body := ui.Scroll(c.Key("plugin-panel-body-" + panel.PluginID + "-" + panel.ID)).
					Grow(1).MinHeight(0).FillWidth()
				if glassEdges {
					scroll := ui.Local(body, pluginPanelScrollKey{}, func() ui.ScrollState { return ui.ScrollState{} })
					blockui.AutoHideScrollbars(c, body, scroll)
					if scroll.Y > theme.Space2 {
						blockui.GlassTopScrollEdge(c, "plugin-panel-top-edge", pal.Glass(false).SlabBG)
						if h := body.LayoutBounds().H; h > 0 {
							fadeStart := min((hdrHeight-theme.Space8)/h, 1)
							fadeEnd := min((hdrHeight+theme.Space12)/h, 1)
							body.MaskLinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
								{Color: ui.Transparent, At: 0}, {Color: ui.Transparent, At: fadeStart},
								{Color: pal.Text, At: fadeEnd}, {Color: pal.Text, At: 1},
							}})
						}
					}
				} else {
					blockui.AutoHideScrollbars(c, body).Padding(theme.Space12, theme.Space16)
				}
				renderBody := func() {
					if h.w.pluginsUI != nil {
						h.w.pluginsUI.RenderSurface(c, panel.PluginID, plugins.PanelSurface(panel.ID))
					}
				}
				body.Children(func() {
					if glassShell {
						padTop := theme.Space4
						if glassEdges {
							padTop += hdrHeight
						}
						ui.Column(c.Key("plugin-panel-content")).FillWidth().MinWidth(0).
							Padding(padTop, theme.GlassShellPad, theme.GlassShellPad, theme.GlassShellPad).
							Children(renderBody)
					} else {
						renderBody()
					}
				})
			})
		})
	})
}
