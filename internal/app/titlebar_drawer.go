package app

import (
	"fmt"
	"slices"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	toolAI       = plugins.TitlebarSlotAI
	toolCollab   = "collab"
	toolFeedback = plugins.TitlebarSlotFeedback
)

// A narrow window can temporarily yield a pinned button without changing the preference.
func (p TitlebarProps) toolInline(id string, availW float32) bool {
	if p.MenuState == nil {
		return false
	}
	return (id == toolAI && p.MenuState.showAI) || (id == toolCollab && p.MenuState.showCollab) || (id == toolFeedback && p.MenuState.showFeedback)
}

func (p TitlebarProps) toggleToolPin(id string) {
	if p.OnSetPinnedTools == nil {
		return
	}
	if slices.Contains(p.PinnedTools, id) {
		p.OnSetPinnedTools(removeSlotFromList(p.PinnedTools, id))
	} else {
		p.OnSetPinnedTools(append(slices.Clone(p.PinnedTools), id))
	}
}

func (p TitlebarProps) feedbackHint() string {
	switch {
	case p.FeedbackOpen:
		return ""
	case p.FeedbackUnread:
		return theme.Tr("新回复", "New reply")
	case p.HasFeedbackDraft:
		return theme.Tr("草稿", "Draft")
	default:
		return ""
	}
}

func renderTitlebarTools(c *ui.Context, p TitlebarProps, availW float32, divider func()) {
	m := p.MenuState
	if m == nil {
		return
	}
	showCollab, showFeedback := p.toolInline(toolCollab, availW), p.toolInline(toolFeedback, availW)
	// The leading edge of the entire tool group remains the drop target regardless of pins.
	gap := float32(theme.Space4)
	if theme.GlassShellEnabled() {
		gap = theme.Space2
	}
	group := ui.Row(c.Key("titlebar-tool-group")).AlignItems(ui.Center).Shrink(0).Gap(gap)
	if p.OnSetPluginToolbarPosition != nil {
		if dragged, over := ui.DragOver[pluginButtonDragItem](group); over && dragged.SlotID != "" {
			accent := theme.Ocean().Accent
			group.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				pt.Fill(ui.Rect{X: r.X, Y: r.Y + 4, W: 2, H: max(r.H-8, 10)}, accent, 1)
			})
		}
		if dropped, ok := ui.Drop[pluginButtonDragItem](group); ok && dropped.SlotID != "" {
			if dropped.FromTray && p.OnReorderPluginButton != nil {
				p.OnReorderPluginButton(dropped.SlotID, "", true, true)
			}
			p.OnSetPluginToolbarPosition(model.PluginToolbarBeforeBuiltin)
		}
	}
	group.Children(func() {
		renderedCollab := false
		for _, id := range p.PinnedTools {
			if id == toolCollab && showCollab {
				renderTitlebarCollabButton(c, p)
				renderedCollab = true
			}
			if id == toolAI && m.showAI {
				renderAIButton(c, p)
			}
			if id == toolFeedback && showFeedback {
				renderFeedbackButton(c, p)
			}
		}
		if showCollab && !renderedCollab {
			renderTitlebarCollabButton(c, p)
		}
		if showCollab || showFeedback || m.showAI {
			c.Key("titlebar-tool-divider")
			divider()
		}
		renderToolDrawerButton(c, p, showCollab, showFeedback)
	})
}

func renderToolDrawerButton(c *ui.Context, p TitlebarProps, showCollab, showFeedback bool) {
	m := p.MenuState
	sharing := !showCollab && p.CollabAnyActive
	feedback := !showFeedback && p.feedbackHint() != ""
	label := theme.Tr("工具抽屉", "Tools")
	if sharing && p.CollabStatusText != "" {
		label += " · " + p.CollabStatusText
	}
	if feedback {
		label += theme.Tr(" · 反馈", " · Feedback") + " · " + p.feedbackHint()
	}
	opts := blockui.IconButtonOptions{
		ID: "titlebar-tools", Label: label, ChromeHover: true,
		Active: m.ToolDrawerOpen, ActiveStyle: blockui.ActiveAccentFlat,
	}
	if !m.ToolDrawerOpen {
		opts.Tooltip = label
	}
	if theme.GlassShellEnabled() {
		opts.Size, opts.Radius = theme.GlassCapsuleBtnSize, theme.RadiusPill
	}
	btn := blockui.IconButton(c, icons.ToolDrawer, opts)
	btn.Bind(&m.ToolDrawerTrigger)
	if b := btn.Bounds(); b.W > 0 {
		m.ToolDrawerAnchor = b
	}
	if !showCollab {
		// Anchor the collaboration panel to the drawer launcher when the icon is retracted.
		m.CollabAnchor = m.ToolDrawerAnchor
	}
	_, overflow, _ := splitPluginTitlebarButtons(p, 0, 0)
	attention := slices.ContainsFunc(overflow, func(b plugins.ResolvedTitlebarButton) bool { return b.Active || b.Badge != "" })
	if (sharing || feedback || attention) && !m.ToolDrawerOpen {
		pal := theme.Ocean()
		ring := titlebarBadgeRim(c, pal)
		btn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			blockui.RecordBounds("titlebar-tools", r)
			paintTitlebarBadgeDot(pt, r, 5.5, 3, pal.Accent, ring)
		})
	}
	if btn.Clicked() {
		wasOpen := m.ToolDrawerOpen
		m.Close()
		if !wasOpen {
			m.ToolDrawerOpen = true
			m.MenuTrigger = &m.ToolDrawerTrigger
		}
	}
}

type drawerToolDrag struct{ ID string }

type drawerTool struct {
	id, name string
	item     blockui.MenuItemSpec
}

func drawerTools(p TitlebarProps) []drawerTool {
	collabIcon := icons.Collab
	feedback, _ := plugins.BuiltinTitlebarSlotDef(toolFeedback)
	collabLabel := theme.Tr("协同工作", "Collaboration")
	collabHint := ""
	note := resolveTitlebarSurface(p) == SurfaceNote
	if p.CollabAnyActive {
		collabHint = p.CollabStatusText
	} else if !note {
		collabLabel = theme.Tr("协同工作（请先打开笔记）", "Collaboration (open a note first)")
	}
	tools := []drawerTool{
		{toolCollab, theme.Tr("协同工作", "Collaboration"), blockui.MenuItemSpec{
			ID: "tools-collab", Label: collabLabel, Hint: collabHint, Icon: &collabIcon, Checked: p.CollabAnyActive,
			Disabled: (!note && !p.CollabAnyActive) || p.OnToggleCollab == nil, OnClick: p.OnToggleCollab,
		}},
		{toolFeedback, feedback.UIText(), blockui.MenuItemSpec{
			ID: "tools-feedback", Label: feedback.UIText(), Icon: &feedback.Icon, Checked: p.FeedbackOpen,
			Hint: p.feedbackHint(), Disabled: p.OnToggleFeedback == nil, OnClick: p.OnToggleFeedback,
		}},
	}
	if p.OnToggleCollab == nil {
		tools = tools[1:]
	}
	if p.AIEnabled {
		ai, _ := plugins.BuiltinTitlebarSlotDef(toolAI)
		tools = append(tools, drawerTool{toolAI, ai.UIText(), blockui.MenuItemSpec{
			ID: "tools-ai", Label: ai.UIText(), Icon: &ai.Icon, Checked: p.AIOpen,
			Disabled: p.OnToggleAI == nil, OnClick: p.OnToggleAI,
		}})
	}
	rank := func(t drawerTool) int {
		if i := slices.Index(p.PinnedTools, t.id); i >= 0 {
			return i
		}
		return len(p.PinnedTools)
	}
	slices.SortStableFunc(tools, func(a, b drawerTool) int { return rank(a) - rank(b) })
	return tools
}

func renderToolDrawer(c *ui.Context, p TitlebarProps, availW float32) {
	m := p.MenuState
	expanded := theme.GlassShellEnabled()
	if expanded && !glassTitlebarHasRightCapsule(p) {
		m.Close()
		return
	}
	if expanded && !m.drawerExpanded {
		// The opening click was handled in the capsule. Render its controls only once per frame.
		c.Invalidate()
		return
	}
	tools := drawerTools(p)
	items := make([]blockui.MenuItemSpec, 0, len(tools)+2)
	for _, tool := range tools {
		it := tool.item
		action := it.OnClick
		it.OnClick = func() {
			m.Close()
			if action != nil {
				action()
			}
		}
		items = append(items, it)
	}
	pins, rest, pinned := partitionPluginButtons(p.PluginButtons, p.PinnedPluginSlots, p.UnpinnedPluginSlots)
	buttons := append(pins, rest...)
	start := len(items)
	for _, b := range buttons {
		items = append(items, blockui.MenuItemSpec{ID: "titlebar-plugin-menu:" + pluginButtonSlotID(b), Label: pluginButtonLabel(b), Checked: b.Active, OnClick: func() {
			if b.Panel == "" {
				m.CloseAndRestoreFocus(c)
			} else {
				m.Close()
			}
			if p.OnPluginButton != nil {
				p.OnPluginButton(b)
			}
		}})
	}
	anchor := m.ToolDrawerAnchor
	anchor.W = max(anchor.W, m.drawerRight-anchor.X)
	spec := placeBelowTitlebarAnchor(anchor, true).WithAlignX(blockui.AlignX{Kind: blockui.AlignRight})
	estimate := blockui.EstimateMenuHeight(items)
	if len(buttons) > 0 {
		estimate += theme.LineSmall + theme.Space16
	}
	width := float32(184)
	if len(buttons) > 0 || p.OnToggleCollab != nil {
		width = 264
	}
	headerH := float32(0)
	if expanded {
		anchor = m.drawerCapsule
		anchor.H = 0
		spec = blockui.PlaceBelow(anchor).WithGap(0).WithAlignX(blockui.AlignX{Kind: blockui.AlignRight})
		width = max(width, anchor.W, m.drawerHeaderW)
		headerH = theme.GlassCapsuleHeight + theme.Space4 + 1 - theme.MenuPadding
		estimate += headerH
	}
	progress := float32(1)
	panelW := width
	if expanded {
		progress = m.drawerProgress
		// Give the labels room before the rows fade in.
		widthProgress := 1 - (1-progress)*(1-progress)
		panelW = anchor.W + (width-anchor.W)*widthProgress
	}
	blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
		ID: "tool-drawer", Spec: spec, Inline: true, AutoFocus: m.ToolDrawerOpen,
		NoPadding: expanded, DisableMotion: expanded, DisableEsc: !m.ToolDrawerOpen,
		Width: blockui.MenuPx(panelW), EstHeight: estimate,
		OnClose: func() { m.CloseAndRestoreFocus(c) },
	}, func(card ui.Element, layout blockui.FloatingMenuLayout) {
		if m.ToolDrawerOpen {
			navigateTitlebarMenu(c, card, items, m)
		}
		pinKey := m.ToolDrawerOpen && card.OverlayShortcut(0, ui.KeyP) && !c.ShortcutRepeated()
		if pinKey && m.MenuCursor >= start && m.MenuCursor < start+len(buttons) && p.OnTogglePinPlugin != nil {
			p.OnTogglePinPlugin(pluginButtonSlotID(buttons[m.MenuCursor-start]))
		}
		if expanded {
			card.Padding(0, theme.MenuPadding, theme.MenuPadding*progress, theme.MenuPadding).Clip().AlignItems(ui.End)
			card.Radius(theme.GlassCapsuleHeight/2 + (theme.RadiusMenuG-theme.GlassCapsuleHeight/2)*progress)
		}
		card.Children(func() {
			if expanded {
				ui.Row(c).FillWidth().Height(theme.GlassCapsuleHeight).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
					header := ui.Row(c.Key("drawer-header")).FillHeight().Shrink(0)
					if w := header.LayoutBounds().W; w > 0 && m.drawerHeaderW != w+2*theme.MenuPadding {
						m.drawerHeaderW = w + 2*theme.MenuPadding
						c.Invalidate()
					}
					header.Children(func() { renderTitlebarTail(c, p, 0, availW) })
				})
			}
			renderBody := func() {
				if expanded {
					blockui.MenuDivider(c, theme.Ocean().Hairline, theme.Space2)
				}
				blockui.Scroll(c).FillWidth().MaxHeight(max(1, layout.InnerMaxHeight-headerH)).Children(func() {
					ui.Column(c).FillWidth().Gap(blockui.MenuPx(theme.MenuGap)).Children(func() {
						for i, tool := range tools {
							renderDrawerTool(c, p, tool, items[i], availW, i == m.MenuCursor, pinKey)
						}
						renderPageMoreExtensionsSection(c, p, buttons, pinned, items, start, true, availW)
						for i := start + len(buttons); i < len(items); i++ {
							blockui.MenuRow(c, items[i], i == m.MenuCursor)
						}
					})
				})
			}
			if !expanded {
				renderBody()
				return
			}
			// Keep rows at their final width while the outer surface reveals them.
			body := ui.Column(c.Key("drawer-body")).Width(width - 2*theme.MenuPadding).Shrink(0).Opacity(progress * progress)
			if progress < 1 {
				fullH := estimate
				if h := body.LayoutBounds().H; h > 0 {
					fullH = theme.GlassCapsuleHeight + h + theme.MenuPadding
				}
				card.Height(theme.GlassCapsuleHeight + (min(fullH, layout.MaxHeight)-theme.GlassCapsuleHeight)*progress)
			}
			body.Children(renderBody)
		})
		if m.ToolDrawerOpen && card.PressedOutside() {
			m.Close()
		}
	})
}

func renderDrawerTool(c *ui.Context, p TitlebarProps, tool drawerTool, item blockui.MenuItemSpec, availW float32, selected, pinKey bool) {
	row := ui.Row(c.Key("tool-row-" + tool.id)).FillWidth().AlignItems(ui.Center).Gap(theme.Space2).PaddingX(theme.Space2)
	row.Children(func() {
		button := blockui.MenuRow(c, item, selected).Basis(0).Grow(1).MinWidth(0)
		fixed := slices.Contains(p.PinnedTools, tool.id)
		locked := tool.id == toolCollab && p.CollabAnyActive
		if fixed && !locked && p.OnSetPinnedTools != nil {
			p.MenuState.PluginDragGate.Attach(button, "drawer-tool:"+tool.id, drawerToolDrag{tool.id}, blockui.DefaultDragThreshold)
			if drag, ok := ui.Drop[drawerToolDrag](row); ok && drag.ID != tool.id && slices.Contains(p.PinnedTools, drag.ID) {
				after := slices.Index(p.PinnedTools, drag.ID) < slices.Index(p.PinnedTools, tool.id)
				p.OnSetPinnedTools(insertSlotInList(removeSlotFromList(p.PinnedTools, drag.ID), drag.ID, tool.id, after))
			}
		}
		tip := fmt.Sprintf(theme.Tr("固定「%s」到顶栏", "Pin %s to titlebar"), tool.name)
		shortcut := "P"
		if locked {
			tip = theme.Tr("协同进行中，暂不可收回顶栏", "Stays in titlebar while collaborating")
			shortcut = ""
		} else if fixed {
			tip = fmt.Sprintf(theme.Tr("取消固定「%s」", "Unpin %s"), tool.name)
			if !p.toolInline(tool.id, availW) && !item.Disabled {
				tip += theme.Tr("（窗口加宽后显示）", " (shown when wider)")
			}
		}
		pinActive := fixed || locked
		pin := blockui.IconButton(c, icons.Pin, blockui.IconButtonOptions{
			ID: "tools-pin-" + tool.id, Tooltip: tip, Shortcut: shortcut, Size: theme.HeightChrome, IconSize: theme.IconInline,
			Active: pinActive, ActiveStyle: blockui.ActiveAccentFlat, AlwaysDuo: pinActive, Disabled: locked,
		}).KeepFocus()
		if !locked && (pin.Clicked() || (pinKey && (selected || p.MenuState.MenuCursor < 0 && row.Hovered()))) {
			p.toggleToolPin(tool.id)
		}
	})
}
