package app

import (
	"fmt"
	"strings"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	// Responsive titlebar breakpoints: evaluated against both viewport width and
	// remaining width after subtracting the left cell (sidebar/traffic lights) and
	// right window-control inset (Windows/Linux), so wide docked sidebars never crowd
	// out built-in tools or tabs.
	titlebarNarrowBreakpoint float32 = 720
	titlebarNarrowAvailW     float32 = 520
	titlebarTightAvailW      float32 = 420
)

type pluginButtonDragItem struct {
	SlotID   string
	FromTray bool
}

func solidTitlebarTrailing(rightInset float32) float32 {
	if theme.IsMacOS() {
		return theme.TitleBarActionTrailing()
	}
	if rightInset > 0 {
		return rightInset + theme.Space8
	}
	return 0
}

func titlebarAvailableWidth(vpW, leftW, rightInset float32) float32 {
	if vpW <= 0 {
		return 0
	}
	return max(vpW-leftW-solidTitlebarTrailing(rightInset), 1)
}

func isNarrowTitlebar(vpW, availW float32) bool {
	if vpW <= 0 {
		return false
	}
	return vpW < titlebarNarrowBreakpoint || (availW > 0 && availW < titlebarNarrowAvailW)
}

// isTightTitlebar reports when even secondary non-note clusters (like the image/SVG zoom
// pill) must fold into the page menu so tabs and built-in tools keep breathing room.
func isTightTitlebar(availW float32) bool {
	return availW > 0 && availW < titlebarTightAvailW
}

func cleanSlotList(slots []string, skip map[string]bool) []string {
	if len(slots) == 0 {
		return nil
	}
	out := make([]string, 0, len(slots))
	seen := make(map[string]bool, len(slots))
	for _, raw := range slots {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] || (skip != nil && skip[id]) {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// partitionPluginButtons splits visible plugin buttons into pinned and unpinned lists:
// explicit unpinned wins, then explicit pinned, and all remaining buttons default to pinned.
func partitionPluginButtons(buttons []plugins.ResolvedTitlebarButton, pinned, unpinned []string) (pinnedList, unpinnedList []plugins.ResolvedTitlebarButton, pinnedSet map[string]bool) {
	pinnedSet = make(map[string]bool, len(buttons))
	if len(buttons) == 0 {
		return nil, nil, pinnedSet
	}
	bySlot := make(map[string]plugins.ResolvedTitlebarButton, len(buttons))
	order := make([]string, 0, len(buttons))
	for _, b := range buttons {
		slot := pluginButtonSlotID(b)
		if slot == "" {
			continue
		}
		if _, exists := bySlot[slot]; !exists {
			order = append(order, slot)
		}
		bySlot[slot] = b
	}

	unpinnedOrder := cleanSlotList(unpinned, nil)
	unpinnedSkip := make(map[string]bool, len(unpinnedOrder))
	for _, id := range unpinnedOrder {
		unpinnedSkip[id] = true
	}
	pinnedOrder := cleanSlotList(pinned, unpinnedSkip)

	placed := make(map[string]bool, len(bySlot))
	for _, id := range pinnedOrder {
		if b, ok := bySlot[id]; ok {
			pinnedList = append(pinnedList, b)
			pinnedSet[id] = true
			placed[id] = true
		}
	}
	for _, id := range unpinnedOrder {
		if b, ok := bySlot[id]; ok {
			unpinnedList = append(unpinnedList, b)
			placed[id] = true
		}
	}
	for _, id := range order {
		if placed[id] {
			continue
		}
		b := bySlot[id]
		pinnedList = append(pinnedList, b)
		pinnedSet[id] = true
	}
	return pinnedList, unpinnedList, pinnedSet
}

func materializePluginSlotLists(pinned, unpinned []string, buttons []plugins.ResolvedTitlebarButton) (nextPinned, nextUnpinned []string, pinnedSet map[string]bool) {
	pinnedList, unpinnedList, pinnedSet := partitionPluginButtons(buttons, pinned, unpinned)
	nextPinned = make([]string, 0, len(pinnedList))
	nextUnpinned = make([]string, 0, len(unpinnedList))
	live := make(map[string]bool, len(pinnedList)+len(unpinnedList))
	for _, b := range pinnedList {
		id := pluginButtonSlotID(b)
		nextPinned = append(nextPinned, id)
		live[id] = true
	}
	for _, b := range unpinnedList {
		id := pluginButtonSlotID(b)
		nextUnpinned = append(nextUnpinned, id)
		live[id] = true
	}
	// Preserve stale (disabled/uninstalled) plugin preferences without duplicating live ones.
	staleUnpinned := cleanSlotList(unpinned, live)
	staleUnpinnedSet := make(map[string]bool, len(staleUnpinned))
	for _, id := range staleUnpinned {
		staleUnpinnedSet[id] = true
		nextUnpinned = append(nextUnpinned, id)
	}
	skipForPinned := make(map[string]bool, len(live)+len(staleUnpinnedSet))
	for id := range live {
		skipForPinned[id] = true
	}
	for id := range staleUnpinnedSet {
		skipForPinned[id] = true
	}
	for _, id := range cleanSlotList(pinned, skipForPinned) {
		nextPinned = append(nextPinned, id)
		pinnedSet[id] = true
	}
	return nextPinned, nextUnpinned, pinnedSet
}

func removeSlotFromList(list []string, slotID string) []string {
	out := make([]string, 0, len(list))
	for _, id := range list {
		if id != slotID {
			out = append(out, id)
		}
	}
	return out
}

func insertSlotInList(list []string, slotID, targetSlotID string, after bool) []string {
	if targetSlotID != "" {
		for i, id := range list {
			if id == targetSlotID {
				idx := i
				if after {
					idx = i + 1
				}
				out := make([]string, 0, len(list)+1)
				out = append(out, list[:idx]...)
				out = append(out, slotID)
				out = append(out, list[idx:]...)
				return out
			}
		}
	}
	if after {
		return append(list, slotID)
	}
	out := make([]string, 0, len(list)+1)
	out = append(out, slotID)
	out = append(out, list...)
	return out
}

// TogglePinnedPluginSlot moves slotID between pinned and unpinned lists with no cap.
func TogglePinnedPluginSlot(pinned, unpinned []string, buttons []plugins.ResolvedTitlebarButton, slotID string) (nextPinned, nextUnpinned []string) {
	slotID = strings.TrimSpace(slotID)
	if slotID == "" {
		return pinned, unpinned
	}
	curPinned, curUnpinned, pinnedSet := materializePluginSlotLists(pinned, unpinned, buttons)
	if pinnedSet[slotID] {
		nextPinned = removeSlotFromList(curPinned, slotID)
		nextUnpinned = insertSlotInList(removeSlotFromList(curUnpinned, slotID), slotID, "", false)
		return nextPinned, nextUnpinned
	}
	nextUnpinned = removeSlotFromList(curUnpinned, slotID)
	nextPinned = insertSlotInList(removeSlotFromList(curPinned, slotID), slotID, "", true)
	return nextPinned, nextUnpinned
}

// ReorderPluginSlot moves slotID to the target list (pinned or unpinned) relative to targetSlotID.
func ReorderPluginSlot(pinned, unpinned []string, buttons []plugins.ResolvedTitlebarButton, slotID, targetSlotID string, after, targetPinned bool) (nextPinned, nextUnpinned []string) {
	slotID = strings.TrimSpace(slotID)
	targetSlotID = strings.TrimSpace(targetSlotID)
	if slotID == "" {
		return pinned, unpinned
	}
	curPinned, curUnpinned, _ := materializePluginSlotLists(pinned, unpinned, buttons)
	nextPinned = removeSlotFromList(curPinned, slotID)
	nextUnpinned = removeSlotFromList(curUnpinned, slotID)
	if targetPinned {
		nextPinned = insertSlotInList(nextPinned, slotID, targetSlotID, after)
	} else {
		nextUnpinned = insertSlotInList(nextUnpinned, slotID, targetSlotID, after)
	}
	return nextPinned, nextUnpinned
}

// splitPluginTitlebarButtons partitions plugin buttons into pinned vs unpinned,
// budgets only pinned buttons against free titlebar width, and places width-overflowed pinned
// buttons ahead of unpinned buttons in tray.
func splitPluginTitlebarButtons(p TitlebarProps, vpW, availW float32) (inline, tray []plugins.ResolvedTitlebarButton, pinnedSet map[string]bool) {
	pinnedList, unpinnedList, pinnedSet := partitionPluginButtons(p.PluginButtons, p.PinnedPluginSlots, p.UnpinnedPluginSlots)
	limit := 0
	if p.MenuState != nil {
		limit = min(p.MenuState.pluginInlineN, len(pinnedList))
	}
	inline = pinnedList[:limit]
	overflowCount := len(pinnedList) - limit
	if overflowCount > 0 || len(unpinnedList) > 0 {
		tray = make([]plugins.ResolvedTitlebarButton, 0, overflowCount+len(unpinnedList))
		tray = append(tray, pinnedList[limit:]...)
		tray = append(tray, unpinnedList...)
	}
	return inline, tray, pinnedSet
}

// pluginCenterNeed is the center cell width the tabs/title keep before plugin buttons
// may claim the rest; multiple tabs keep their full titles, so plugins fold first.
func pluginCenterNeed(p TitlebarProps) float32 {
	if m := p.MenuState; m != nil && len(p.Tabs) > 1 && m.tabsNeedW > 0 {
		return m.tabsNeedW
	}
	switch n := len(p.Tabs); {
	case n == 0:
		return 140
	case n == 1:
		return 260
	default:
		return min(float32(n)*tabMinW+float32(theme.ChromeBoxSize)+12, 420)
	}
}

func pluginButtonSlotID(b plugins.ResolvedTitlebarButton) string {
	if b.SlotID != "" {
		return b.SlotID
	}
	return plugins.PluginTitlebarSlotID(b.PluginID, b.ID)
}

func pluginButtonLabel(b plugins.ResolvedTitlebarButton) string {
	return nonEmptyOr(b.Tooltip, b.ID)
}

// renderPageMoreExtensionsSection renders the sticky bottom "Extensions" tray inside
// the page-more menu, supporting click, keyboard highlight, pin/unpin, and drag-and-drop.
func renderPageMoreExtensionsSection(
	c *ui.Context,
	p TitlebarProps,
	tray []plugins.ResolvedTitlebarButton,
	pinnedSet map[string]bool,
	navItems []blockui.MenuItemSpec,
	trayStartIdx int,
	hasAbove bool,
	availW float32,
) {
	if len(tray) == 0 {
		return
	}
	pal := theme.Ocean()
	vpW, _ := c.Size()
	narrow := isNarrowTitlebar(vpW, availW)

	if hasAbove {
		blockui.MenuRow(c, blockui.MenuItemSpec{Separator: true}, false)
	}

	extSection := ui.Column(c.Key("page-more-extensions")).FillWidth().Shrink(0).Gap(theme.MenuGap)
	rowHandledDrop := false
	nextHoveredSlot := ""
	trayMaxH := float32(5)*theme.MenuItemHeight + float32(4)*theme.MenuGap

	extSection.Children(func() {
		ui.Row(c.Key("page-more-extensions-header")).FillWidth().Shrink(0).
			Padding(theme.Space4, theme.Space10, theme.Space2, theme.Space10).AlignItems(ui.Center).
			Children(func() {
				ui.Text(c, theme.Tr("拓展", "Extensions")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightControl).TextColor(pal.MenuMuted).SingleLine()
			})

		blockui.Scroll(c).FillWidth().MaxHeight(trayMaxH).Children(func() {
			ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
				for i, raw := range tray {
					b := raw
					slotID := pluginButtonSlotID(b)
					navIdx := trayStartIdx + i
					pinned := pinnedSet[slotID]
					kbActive := p.MenuState != nil && navIdx == p.MenuState.MenuCursor
					rowKey := "titlebar-plugin-menu-row:" + slotID
					row := ui.Row(c.Key(rowKey)).FillWidth().Height(theme.MenuItemHeight).
						Padding(0, theme.Space6-1, 0, theme.Space10-1).Gap(theme.Space6).
						AlignItems(ui.Center).Radius(theme.RadiusMD)
					blockui.RevealOnHighlight(row, kbActive)
					if kbActive && p.MenuState != nil && p.MenuState.MenuRevealCursor {
						blockui.RevealActiveItem(row)
					}

					dropOver := false
					dropAfter := false
					if p.OnReorderPluginButton != nil {
						if dragged, over := ui.DragOver[pluginButtonDragItem](row); over && dragged.SlotID != "" && dragged.SlotID != slotID {
							dropOver = true
							bRect := row.Bounds()
							if _, py, hasPos := row.PointerPosition(); hasPos && bRect.H > 0 {
								dropAfter = py >= bRect.H*0.5
							}
						}
						if dropped, ok := ui.Drop[pluginButtonDragItem](row); ok && dropped.SlotID != "" && dropped.SlotID != slotID {
							rowHandledDrop = true
							after := dropAfter
							bRect := row.Bounds()
							if _, py, hasPos := row.PointerPosition(); hasPos && bRect.H > 0 {
								after = py >= bRect.H*0.5
							}
							p.OnReorderPluginButton(dropped.SlotID, slotID, after, p.MenuState.ToolDrawerOpen && pinned)
						}
					}

					rowHover := (navIdx < len(navItems) && !navItems[navIdx].SuppressHover) && row.Hovered()
					if rowHover {
						nextHoveredSlot = slotID
					}
					rowBG, rowBorder := ui.Transparent, ui.Transparent
					switch {
					case b.Active && kbActive:
						rowBG, rowBorder = pal.Selected, pal.Accent
					case b.Active:
						rowBG = pal.Selected
					case rowHover || kbActive:
						rowBG = pal.MenuHover
					}
					blockui.AnimateSurfaceColors(row, rowBG, rowBorder, true)
					if dropOver {
						after := dropAfter
						accent := pal.Accent
						row.DrawOver(func(pt *ui.Painter, r ui.Rect) {
							y := r.Y
							if after {
								y = r.Y + r.H - 2
							}
							pt.Fill(ui.Rect{X: r.X + 4, Y: y, W: max(r.W-8, 8), H: 2}, accent, 1)
						})
					}

					row.Children(func() {
						label := pluginButtonLabel(b)
						selID := "titlebar-plugin-menu:" + slotID
						sel := ui.ButtonBase(c.Key(selID)).Grow(1).MinWidth(0).FillHeight().Gap(theme.Space8).
							AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).Label(label)
						if p.MenuState != nil && (p.OnReorderPluginButton != nil || p.OnSetPluginToolbarPosition != nil) {
							p.MenuState.PluginDragGate.Attach(sel, "tray:"+slotID, pluginButtonDragItem{SlotID: slotID, FromTray: true}, blockui.DefaultDragThreshold)
						}
						sel.Children(func() {
							ic := pal.DuoIconColors(pal.MenuIcon)
							pluginui.DrawTitlebarIcon(c, b, theme.IconRow, ic, b.Active || rowHover || kbActive)
							blockui.FadeText(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
								TextColor(pal.Text).Grow(1).MinWidth(0)
							badge := strings.TrimSpace(b.Badge)
							if badge != "" {
								if isDotBadge(badge) {
									ui.Box(c).Size(6, 6).Shrink(0).Radius(theme.RadiusPill).Background(pal.Accent)
								} else {
									ui.Box(c).Height(16).MinWidth(16).PaddingX(theme.Space4).Shrink(0).
										Center().Radius(theme.RadiusPill).Background(pal.Accent).
										Children(func() {
											ui.Text(c, badge).FontSize(theme.FontMicro).LineHeight(1).
												FontWeight(theme.WeightControl).TextColor(pal.AccentText).SingleLine()
										})
								}
							}
							if b.Active {
								icons.DrawAnimated(c, icons.Check, theme.IconMenuCheck, pal.MinimalIconColors(pal.Text), rowHover || kbActive)
							}
						})
						blockui.Probe(sel, selID)
						if sel.Clicked() && navIdx < len(navItems) && navItems[navIdx].OnClick != nil {
							navItems[navIdx].OnClick()
						}
						if len(b.Menu) > 0 {
							more := blockui.IconButton(c, icons.More, blockui.IconButtonOptions{ID: "plugin-tray-actions:" + slotID, Label: theme.Tr("更多操作", "More Actions"), Tooltip: theme.Tr("更多操作", "More Actions"), Size: theme.TreeMoreBtnSize, IconSize: theme.IconInline})
							if more.Clicked() || sel.RightClicked() || (kbActive && c.Shortcut(0, ui.KeyRight)) {
								m := p.MenuState
								trigger := m.MenuTrigger
								m.Close()
								m.PluginCtxOpen, m.PluginCtxInCapsule, m.PluginCtxSlotID, m.PluginCtxAnchor, m.MenuTrigger = true, false, slotID, more.Bounds(), trigger
							}
						}
						if p.OnTogglePinPlugin != nil {
							var pinA11y, pinTip string
							if pinned {
								pinA11y = fmt.Sprintf(theme.Tr("取消固定「%s」", "Unpin %s"), label)
								if narrow {
									pinTip = theme.Tr("取消固定（窗口加宽后常驻顶栏）", "Unpin (shown inline when wider)")
								} else {
									pinTip = theme.Tr("取消固定", "Unpin from Titlebar")
								}
							} else {
								pinA11y = fmt.Sprintf(theme.Tr("固定「%s」到顶栏", "Pin %s to Titlebar"), label)
								pinTip = theme.Tr("固定到顶栏", "Pin to Titlebar")
							}
							pinBtn := blockui.IconButton(c, icons.Pin, blockui.IconButtonOptions{
								ID:          "titlebar-plugin-pin:" + slotID,
								Label:       pinA11y,
								Tooltip:     pinTip,
								Shortcut:    "P",
								Size:        theme.TreeMoreBtnSize,
								IconSize:    theme.IconInline,
								Radius:      theme.RadiusSM,
								Active:      pinned,
								ActiveStyle: blockui.ActiveAccentFlat,
								AlwaysDuo:   pinned,
							}).KeepFocus()
							if pinBtn.Clicked() {
								p.OnTogglePinPlugin(slotID)
							}
						}
					})
				}
			})
		})
	})

	if !rowHandledDrop && p.OnReorderPluginButton != nil {
		if dropped, ok := ui.Drop[pluginButtonDragItem](extSection); ok && dropped.SlotID != "" {
			p.OnReorderPluginButton(dropped.SlotID, "", true, false)
		}
	}
	if p.MenuState != nil {
		p.MenuState.HoverPluginSlotID = nextHoveredSlot
	}
}

func renderPluginContextMenu(c *ui.Context, p TitlebarProps, scrim ui.Element, availW float32) {
	vpW, _ := c.Size()
	slotID := p.MenuState.PluginCtxSlotID
	_, _, pinned := splitPluginTitlebarButtons(p, vpW, availW)
	var target *plugins.ResolvedTitlebarButton
	for i := range p.PluginButtons {
		if pluginButtonSlotID(p.PluginButtons[i]) == slotID {
			target = &p.PluginButtons[i]
			break
		}
	}
	if target == nil {
		p.MenuState.Close()
		return
	}
	var items []blockui.MenuItemSpec
	for _, pm := range target.Menu {
		pmItem := pm
		spec := blockui.MenuItemSpec{
			ID:       "titlebar-plugin-ctx-custom:" + pmItem.PluginID + "/" + pmItem.ID,
			Label:    pmItem.Title,
			Shortcut: pmItem.Shortcut,
			OnClick: func() {
				p.MenuState.Close()
				if p.OnPluginMenuItem != nil {
					p.OnPluginMenuItem(pmItem)
				}
			},
		}
		if len(pmItem.Icon.StrokePaths) > 0 {
			icSpec := pmItem.Icon
			spec.CustomIcon = func(c *ui.Context, size float32, colors theme.IconColors) {
				pluginui.DrawDuoSpec(c, icSpec, size, colors)
			}
		}
		items = append(items, spec)
	}
	if p.OnTogglePinPlugin != nil {
		if len(items) > 0 {
			items = append(items, blockui.MenuItemSpec{Separator: true})
		}
		icPin := icons.Pin
		pinLabel := theme.Tr("固定到顶栏", "Pin to Titlebar")
		if pinned[slotID] {
			pinLabel = theme.Tr("取消固定", "Unpin from Titlebar")
		}
		items = append(items, blockui.MenuItemSpec{
			ID:    "titlebar-plugin-ctx-pin",
			Label: pinLabel,
			Icon:  &icPin,
			OnClick: func() {
				saved := p.OnTogglePinPlugin(slotID)
				if saved {
					p.MenuState.MenuTrigger = &p.MenuState.ToolDrawerTrigger
				}
				p.MenuState.CloseAndRestoreFocus(c)
			},
		})
	}
	if len(items) == 0 {
		p.MenuState.Close()
		return
	}
	renderTitlebarAnchoredMenu(c, p, scrim, titlebarMenuSpec{
		Key:            "titlebar-plugin-ctx-menu",
		Anchor:         p.MenuState.PluginCtxAnchor,
		InGlassCapsule: p.MenuState.PluginCtxInCapsule,
		AlignRight:     true,
		Width:          204,
		Items:          items,
	})
}
