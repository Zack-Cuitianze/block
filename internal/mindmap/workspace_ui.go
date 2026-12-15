package mindmap

import (
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// Reserve screen pixels for the tabs and zoom controls at every zoom level.
func fitWorkspace(bounds Bounds, w, h float32) Camera {
	top, bottom := float32(10), float32(52)
	if w < selectionBarHeaderMinW {
		top = 48
	}
	cam := FitCamera(bounds, w, max(1, h-top-bottom), 28, 12)
	cam.Y -= top / cam.Scale
	return cam
}

func (st *BlockState) dismissTools() bool {
	if st.popup != "" || st.tool != "" {
		st.resetTools()
		st.RequestFocus(true)
		return true
	}
	if st.hand && !st.Panning {
		st.hand = false
		return true
	}
	if st.selectedMarkID != "" {
		st.selectedMarkID = ""
		return true
	}
	return false
}

func mapBar(el ui.Element) ui.Element {
	el.AlignItems(ui.Center).PaddingX(theme.Space4).Shrink(0).Height(theme.GlassCapsuleHeight)
	if theme.GlassShellEnabled() {
		return bui.GlassCapsuleSurface(el)
	}
	return bui.SolidCapsuleSurface(el)
}

func mapDivider(c *ui.Context) {
	ui.Box(c).Size(1, theme.Space12).Margin(0, theme.Space4).Background(theme.Ocean().Hairline).Shrink(0)
}

func (st *BlockState) mapButton(c *ui.Context, key string, glyph icons.Icon, label string, active bool) ui.Element {
	return st.keepCanvasButtonFocus(c, bui.IconButton(c, glyph, bui.IconButtonOptions{
		ID:       key,
		Label:    label,
		Tooltip:  label,
		Size:     theme.GlassCapsuleBtnSize,
		IconSize: theme.IconRow,
		Radius:   theme.RadiusPill,
		Active:   active,
	}))
}

// Below this width the header has no room for the selection bar; it drops to the top of the canvas.
const selectionBarHeaderMinW float32 = 540

func zoomHUDWidth(w float32) float32 {
	if w >= 710 {
		return 180
	}
	if w >= 430 {
		return 120
	}
	return 66
}

type sheetTabDrag struct {
	blockID string
	idx     int
}

func (st *BlockState) renderTabs(c *ui.Context, id string, w, reserveRight, bottomOffset float32, cb Callbacks) float32 {
	if len(st.sheets) == 0 {
		return 0
	}
	pad := theme.Space10
	if bottomOffset <= 0 {
		bottomOffset = pad
	}
	room := max(float32(104), w-pad*2-reserveRight)
	if reserveRight > 0 {
		room = max(float32(104), room-12)
	}
	maxTabW := float32(132)
	if w < 660 {
		maxTabW = 96
	}
	maxTabW = min(maxTabW, max(72, room-48))
	tabWidths := make([]float32, len(st.sheets))
	tabShowMore := make([]bool, len(st.sheets))
	var totalStripW float32
	var activeLeft, activeW float32
	for i := range st.sheets {
		hasMore := !cb.ReadOnly && (i == st.active ||
			(st.menuSheetIdx == i && (st.popup == "sheet" || st.popup == "rename" || st.popup == "delete")))
		tabShowMore[i] = hasMore
		textW := fallbackLineWidth(st.sheetName(i), theme.FontSmall)
		peerExtra := float32(0)
		if nPeers := len(st.allSheetPeers[i]); nPeers > 0 {
			if nPeers == 1 {
				peerExtra = 12
			} else {
				peerExtra = 18
			}
		}
		var tw float32
		if hasMore {
			tw = clampFloat32(textW+peerExtra+theme.Space10+theme.GlassCapsuleBtnSize, 64, maxTabW+peerExtra)
		} else {
			tw = clampFloat32(textW+peerExtra+theme.Space10*2, 48, maxTabW+peerExtra)
		}
		tabWidths[i] = tw
		if i == st.active {
			activeLeft = totalStripW
			activeW = tw
		}
		totalStripW += tw
		if i > 0 {
			totalStripW += theme.Space2
		}
	}
	dividerW := float32(1) + theme.Space4*2
	trailingW := theme.Space4 * 2
	if !cb.ReadOnly {
		trailingW += dividerW + theme.GlassCapsuleBtnSize
	}
	overflow := totalStripW > room-trailingW && len(st.sheets) > 1
	if overflow {
		if cb.ReadOnly {
			trailingW += dividerW
		}
		trailingW += theme.GlassCapsuleBtnSize
	}
	barW := min(room, totalStripW+trailingW)
	if st.scrollActiveTab {
		st.scrollActiveTab = false
		stripVisible := max(float32(48), barW-trailingW)
		if totalStripW > stripVisible {
			maxScroll := max(float32(0), totalStripW-stripVisible)
			targetX := st.tabScroll.X
			if activeLeft < targetX {
				targetX = activeLeft
			} else if activeLeft+activeW > targetX+stripVisible {
				targetX = activeLeft + activeW - stripVisible
			}
			st.tabScroll.ScrollTo(clampFloat32(targetX, 0, maxScroll), 0, ui.Animation{})
		} else {
			st.tabScroll.ScrollTo(0, 0, ui.Animation{})
		}
	}
	bar := mapBar(ui.Row(c.Key("mm-tabs-" + id)).Absolute().Left(pad).Bottom(bottomOffset).Width(barW))
	bar.Children(func() {
		strip := ui.ScrollHorizontal(c.Key("mm-sheets-" + id)).Grow(1).Shrink(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Gap(theme.Space2).Scrollbars(false).TrackScroll(&st.tabScroll)
		strip.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputScroll && ev.DY != 0 && st.tabScroll.MaxX > 0 {
				st.tabScroll.X = clampFloat32(st.tabScroll.X+ev.DY, 0, st.tabScroll.MaxX)
				return true
			}
			return false
		})
		strip.Children(func() {
			pal := theme.Ocean()
			now := c.Now()
			if now.IsZero() {
				now = time.Now()
			}
			pulse := mindMapPulseFactor(now)
			for i := range st.sheets {
				name := st.sheetName(i)
				key := fmt.Sprintf("mm-sheet-%s-%d", id, i)
				active := i == st.active
				sPeers := st.allSheetPeers[i]
				hasPeers := len(sPeers) > 0
				var primaryPeer PeerSelection
				anyPeerActive := false
				if hasPeers {
					primaryPeer = sPeers[0]
					for _, sp := range sPeers {
						if sp.Editing || isMindMapPeerTargetLocking(sp) {
							anyPeerActive = true
							primaryPeer = sp
							break
						}
					}
				}
				row := ui.Row(c.Key(key)).Size(tabWidths[i], theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill).AlignItems(ui.Center).Shrink(0)
				fg := pal.TextSecondary
				hov := row.Hovered() || row.FocusWithin()
				if active {
					if hasPeers {
						row.Background(pal.Selected.Mix(primaryPeer.Color, 0.16))
					} else if theme.GlassShellEnabled() {
						bui.GlassBareControlSurface(row, hov, false, true, false)
					} else {
						row.Background(pal.Selected)
					}
					fg = pal.Text
				} else if hasPeers {
					row.Background(theme.CollabSurfaceTint(primaryPeer.ColorHex, pal, anyPeerActive))
					fg = pal.Text
				} else if hov {
					if theme.GlassShellEnabled() {
						bui.GlassBareControlSurface(row, true, false, false, true)
					} else {
						row.Background(pal.Hover)
					}
				}
				showMore := tabShowMore[i]
				canDrag := !cb.ReadOnly && len(st.sheets) > 1
				var dropEdge int // -1: left edge, +1: right edge, 0: none
				if canDrag {
					if dragged, over := ui.DragOver[sheetTabDrag](row); over && dragged.blockID == id {
						before := true
						if px, _, ok := row.PointerPosition(); ok {
							if bw := row.Bounds().W; bw > 0 {
								before = px < bw*0.5
							}
						}
						insertAt := i
						if !before {
							insertAt = i + 1
						}
						if insertAt != dragged.idx && insertAt != dragged.idx+1 {
							if before {
								dropEdge = -1
							} else {
								dropEdge = 1
							}
						}
					}
					if dropped, ok := ui.Drop[sheetTabDrag](row); ok && dropped.blockID == id {
						before := true
						if px, _, ok := row.PointerPosition(); ok {
							if bw := row.Bounds().W; bw > 0 {
								before = px < bw*0.5
							}
						}
						to := i
						if !before {
							to = i + 1
						}
						if dropped.idx < to {
							to--
						}
						if to != dropped.idx {
							st.resetTools()
							st.moveSheet(dropped.idx, to, cb)
							c.Invalidate()
						}
					}
				}
				if dropEdge != 0 || hasPeers {
					edge := dropEdge
					peerHighlight := hasPeers
					pPeer := primaryPeer
					pActive := anyPeerActive
					row.DrawOver(func(p *ui.Painter, r ui.Rect) {
						if peerHighlight && r.W > 2 && r.H > 2 {
							fr := ui.Rect{X: r.X + 0.75, Y: r.Y + 0.75, W: r.W - 1.5, H: r.H - 1.5}
							if pActive {
								p.Stroke(fr, theme.CollabGlowColor(pPeer.ColorHex, pal, true), theme.RadiusPill, 2.2+0.8*pulse)
								p.Stroke(fr, pPeer.Color, theme.RadiusPill, 1.5)
							} else {
								p.Stroke(fr, pPeer.Color.Alpha(0.75), theme.RadiusPill, 1.25)
							}
						}
						if edge != 0 {
							x := r.X
							if edge > 0 {
								x = r.X + r.W - 2
							}
							p.Fill(ui.Rect{X: x, Y: r.Y + 4, W: 2, H: max(4, r.H-8)}, pal.Accent, 1)
						}
					})
				}
				row.Children(func() {
					padRight := theme.Space10
					justify := ui.Center
					if showMore {
						padRight = theme.GlassCapsuleBtnSize
						justify = ui.Start
					}
					padLeft := theme.Space10
					if hasPeers {
						padLeft = theme.Space8
					}
					btn := ui.ButtonBase(c.Key(key+"-switch")).
						Grow(1).Shrink(1).MinWidth(0).FillHeight().
						Radius(theme.RadiusPill).
						Padding(0, padRight, 0, padLeft).
						AlignItems(ui.Center).Justify(justify).Gap(theme.Space4).
						Label(name).Cursor(ui.CursorPointer)
					if hasPeers {
						var tipLines []string
						for _, sp := range sPeers {
							pName := mindMapPeerDisplayName(sp.Name)
							sum, okSum := st.DescribeTarget(sp.Target)
							_, parsed, _ := parseMindMapTargetWithSheet(sp.Target)
							verb := theme.Tr("查看", "Viewing")
							if isMindMapPeerTargetLocking(sp) {
								if parsed.mode == "drag" {
									verb = theme.Tr("拖拽中", "Moving")
								} else {
									verb = theme.Tr("正在编辑", "Editing")
								}
							} else if sp.Editing {
								verb = theme.Tr("正在编写", "Editing")
							}
							if okSum && sum.HasNode && sum.NodeText != "" {
								tipLines = append(tipLines, fmt.Sprintf("%s · %s「%s」", pName, verb, sum.NodeText))
							} else {
								tipLines = append(tipLines, fmt.Sprintf("%s · %s", pName, verb))
							}
						}
						bui.Tooltip(c, btn, strings.Join(tipLines, "\n"))
					}
					if canDrag {
						st.tabDragGate.Attach(btn, key, sheetTabDrag{blockID: id, idx: i}, 8)
						if btn.Dragging() {
							row.Opacity(0.45)
						}
					}
					btn.Children(func() {
						if hasPeers {
							dots := ui.Row(c.Key("sheet-peers")).AlignItems(ui.Center).Gap(2).Shrink(0)
							dots.Children(func() {
								limit := min(len(sPeers), 2)
								for j := range limit {
									sp := sPeers[j]
									spActive := sp.Editing || isMindMapPeerTargetLocking(sp)
									d := ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(sp.Color).Shrink(0)
									if spActive {
										d.Border(1.5, sp.Color.Alpha(0.32+0.35*pulse))
									}
								}
							})
						}
						bui.FadeText(c.Key("sheet-name"), name).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).Shrink(1).MinWidth(0)
					})
					if !cb.ReadOnly && btn.DoubleClicked() {
						st.sheetAction("go", i, cb)
						st.menuSheetIdx = i
						st.anchor = row.Bounds()
						st.popup = "rename"
						st.draft = st.sheetName(i)
						st.focusField = true
						c.Invalidate()
					} else if btn.Clicked() {
						st.sheetAction("go", i, cb)
						st.focusCanvas(c, cb)
						c.Invalidate()
					}
					if showMore {
						more := bui.IconButton(c, icons.More, bui.IconButtonOptions{
							ID:       key + "-more",
							Label:    fmt.Sprintf(theme.Tr("%s的画布操作", "Sheet actions for %s"), name),
							Tooltip:  theme.Tr("画布操作", "Sheet actions"),
							Size:     theme.GlassCapsuleBtnSize,
							IconSize: theme.IconMicro,
							Radius:   theme.RadiusPill,
							Active:   st.popup == "sheet" && st.menuSheetIdx == i,
						}).Absolute().Right(0).Top(0)
						if more.Clicked() {
							st.sheetAction("go", i, cb)
							st.menuSheetIdx = i
							st.anchor = more.Bounds()
							st.popup = "sheet"
							c.Invalidate()
						}
					}
				})
			}
		})
		if overflow {
			mapDivider(c)
			listBtn := st.mapButton(c, "mm-sheet-list-"+id, icons.ChevronUp, theme.Tr("切换画布", "Switch sheet"), st.popup == "sheets")
			var otherSheetColor ui.Color
			hasOtherPeer := false
			for sIdx, sps := range st.allSheetPeers {
				if sIdx != st.active && len(sps) > 0 {
					otherSheetColor = sps[0].Color
					hasOtherPeer = true
					break
				}
			}
			if hasOtherPeer {
				dotCol := otherSheetColor
				listBtn.DrawOver(func(p *ui.Painter, r ui.Rect) {
					p.Fill(ui.Rect{X: r.X + r.W - 7, Y: r.Y + 2, W: 5, H: 5}, dotCol, theme.RadiusPill)
				})
			}
			if listBtn.Clicked() {
				if st.popup == "sheets" {
					st.resetTools()
				} else {
					st.resetTools()
					st.anchor = listBtn.Bounds()
					st.popup = "sheets"
				}
				c.Invalidate()
			}
		}
		if !cb.ReadOnly {
			if !overflow {
				mapDivider(c)
			}
			if st.mapButton(c, "mm-sheet-add-"+id, icons.TbPlus, theme.Tr("新建画布", "New sheet"), false).Clicked() {
				st.sheetAction("new", st.active, cb)
				st.tabScroll.ScrollTo(totalStripW, 0, ui.Animation{})
				c.Invalidate()
			}
		}
	})
	return barW
}

type selectionAction struct {
	key             string
	icon            icons.Icon
	label, shortcut string
	active, danger  bool
	run             func(btn ui.Element)
}

func (st *BlockState) selectionBarVisible(cb Callbacks) bool {
	if cb.ReadOnly || st.View != ViewMap || st.Root == nil || (!st.Fullscreen && !st.lastInlineFocused && st.popup == "" && st.tool == "") {
		return false
	}
	if st.selectedMarkID != "" {
		if scene := st.panScene(); scene != nil {
			return scene.marker(st.selectedMarkID) != nil
		}
		return findMarkerShape(st.Root, st.selectedMarkID) != nil
	}
	if st.selectedNode() == nil {
		return false
	}
	_, locked := st.lockedInSelection(false)
	return !locked
}

// renderSelectionBar is the only toolbar for the current selection, topic or annotation. It lives
// at the top center and never follows the selection, so it can't cover the map. Folding stays on
// the branch edge; edit, link and delete of topics stay in the right-click menu.
func (st *BlockState) renderSelectionBar(c *ui.Context, id string, cb Callbacks) {
	var groups [][]selectionAction
	if st.selectedMarkID != "" {
		groups = st.markActions(c, cb)
	} else {
		groups = st.topicActions(c, cb)
	}
	bar := st.keepCanvasButtonFocus(c, ui.Row(c.Key("mm-sel-bar-"+id)).Gap(theme.Space2))
	mapBar(bar)
	bar.Children(func() {
		for i, g := range groups {
			if i > 0 {
				c.Key(fmt.Sprintf("mm-sel-div-%d", i))
				mapDivider(c)
			}
			for _, a := range g {
				btn := st.keepCanvasButtonFocus(c, bui.IconButton(c, a.icon, bui.IconButtonOptions{
					ID:       "mm-qb-" + a.key + "-" + id,
					Label:    a.label,
					Tooltip:  a.label,
					Shortcut: a.shortcut,
					Size:     theme.GlassCapsuleBtnSize,
					IconSize: theme.IconRow,
					Radius:   theme.RadiusPill,
					Active:   a.active,
					Danger:   a.danger,
				}))
				if btn.Clicked() {
					if st.EditingID != 0 {
						st.finishEdit(true, cb)
					}
					a.run(btn)
					c.Invalidate()
				}
			}
		}
	})
}

func (st *BlockState) topicActions(c *ui.Context, cb Callbacks) [][]selectionAction {
	var groups [][]selectionAction
	if !st.hasMultiSelect() {
		sibling := theme.Tr("添加同级主题", "Add sibling topic")
		if n := st.selectedNode(); n != nil && n.IsTopic() {
			sibling = theme.Tr("新建中心主题", "New central topic")
		}
		groups = append(groups, []selectionAction{
			{key: "child", icon: icons.MapChild, label: theme.Tr("添加子主题", "Add child topic"), shortcut: "Tab",
				run: func(ui.Element) { st.resetTools(); st.opAddChild(cb) }},
			{key: "sibling", icon: icons.MapSibling, label: sibling, shortcut: mmShortcutLabel("↵", "Enter"),
				run: func(ui.Element) { st.resetTools(); st.opAddSibling(cb) }},
		})
	}

	allTasks := true
	count := len(st.SelectedIDs)
	if scene := st.panScene(); scene != nil && count > 1 {
		for id := range st.SelectedIDs {
			if n := scene.byID[id]; n == nil || n.Task == nil {
				allTasks = false
				break
			}
		}
	} else {
		nodes := st.selection()
		count = len(nodes)
		for _, n := range nodes {
			allTasks = allTasks && n.Task != nil
		}
	}
	taskLabel := theme.Tr("设为任务", "Set as task")
	if allTasks {
		taskLabel = theme.Tr("取消任务", "Remove task")
	}
	groups = append(groups, []selectionAction{
		{key: "task", icon: icons.Todo, label: taskLabel, active: allTasks,
			run: func(ui.Element) { st.toggleTasks(cb); st.focusCanvas(c, cb) }},
		{key: "style", icon: icons.MapBrush, label: theme.Tr("主题样式", "Topic style"), active: st.popup == "style",
			run: func(btn ui.Element) {
				open := st.popup != "style"
				st.resetTools()
				if open {
					st.anchor = btn.Bounds()
					st.popup = "style"
				}
			}},
	})

	marker := func(kind string, icon icons.Icon, label string) selectionAction {
		return selectionAction{key: kind, icon: icon, label: label, active: st.tool == kind, run: func(btn ui.Element) {
			st.focusCanvas(c, cb)
			st.anchor = btn.Bounds()
			st.ctxDirect = false
			st.addMarker(c.Now(), kind, cb)
			if st.tool == "relation" {
				st.showNotice(c.Now(), theme.Tr("点击另一个主题建立关联", "Click another topic to connect"))
			}
		}}
	}
	var marks []selectionAction
	if count <= 2 {
		marks = append(marks, marker("relation", icons.MapRelation, theme.Tr("关联线", "Relation")))
	}
	return append(groups, append(marks,
		marker("summary", icons.MapSummary, theme.Tr("概要", "Summary")),
		marker("frame", icons.MapFrame, theme.Tr("外框", "Frame")),
	))
}

func (st *BlockState) markActions(c *ui.Context, cb Callbacks) [][]selectionAction {
	m, ok := st.findMark(st.selectedMarkID)
	if !ok {
		return nil
	}
	open := func(focusField bool) func(ui.Element) {
		return func(btn ui.Element) {
			st.anchor = btn.Bounds()
			st.openMark(m)
			st.focusField = focusField
		}
	}
	var edit []selectionAction
	{
		label := theme.Tr("编辑概要", "Edit summary")
		if m.Kind == "frame" {
			label = theme.Tr("编辑外框标题", "Edit frame title")
		}
		if m.Kind == "relation" {
			label = theme.Tr("编辑关联线说明", "Edit relation label")
		}
		edit = append(edit, selectionAction{key: "mark-edit", icon: icons.Pencil, label: label, run: open(true)})
	}
	return [][]selectionAction{
		append(edit, selectionAction{key: "mark-style", icon: icons.MapBrush, label: theme.Tr("样式", "Style"), active: st.popup == m.Kind, run: open(false)}),
		{{key: "mark-del", icon: icons.Trash, label: theme.Tr("移除标记", "Remove annotation"), danger: true,
			run: func(ui.Element) { st.deleteSelectedMark(cb); st.focusCanvas(c, cb) }}},
	}
}

func (st *BlockState) showTools(c *ui.Context, id string, cb Callbacks) {
	mode := st.popup
	if mode == "" {
		return
	}
	if cb.ReadOnly && mode != "sheets" {
		return
	}
	closePanel := func() { st.resetTools(); st.focusCanvas(c, cb); c.Invalidate() }

	if mode == "looks" {
		st.renderLooks(c, id, cb, closePanel)
		return
	}
	spec := bui.PlaceBelow(st.anchor)
	switch mode {
	case "ctx-blank", "ctx-node", "ctx-mark":
		if st.ctxDirect {
			spec = bui.PlaceAtPoint(st.anchor.X, st.anchor.Y)
		} else {
			spec = bui.PlaceBelow(st.anchor)
		}
	case "sheet", "delete", "sheets", "rename":
		spec = bui.PlaceAbove(st.anchor).InCapsule()
	case "style", "frame", "summary", "relation":
		spec = bui.PlaceBelow(st.anchor).InCapsule()
	}

	// --- Right-click blank canvas menu ---
	if mode == "ctx-blank" {
		if cb.ReadOnly {
			closePanel()
			return
		}
		plus := icons.TbPlus
		palette := icons.TbPalette
		items := []bui.MenuItemSpec{
			{
				ID:    id + "-ctx-new-topic",
				Label: theme.Tr("新建中心主题", "New central topic"),
				Icon:  &plus,
				OnClick: func() {
					wx, wy := st.ctxWorldX, st.ctxWorldY
					st.resetTools()
					st.opAddTopicAt(wx, wy, cb)
					c.Invalidate()
				},
			},
		}
		items = append(items, bui.MenuItemSpec{ID: id + "-ctx-looks", Label: theme.Tr("导图风格", "Map style"), Icon: &palette, OnClick: func() { st.openLooks(st.anchor, cb); c.Invalidate() }})
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-ctx-blank", Spec: spec, Width: bui.MenuPx(196), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Right-click node menu (distinct from the selection bar) ---
	if mode == "ctx-node" {
		n := st.selectedNode()
		if n == nil {
			closePanel()
			return
		}
		single := !st.hasMultiSelect()
		var items []bui.MenuItemSpec
		if single {
			editIcon := icons.Pencil
			hasLink := strings.TrimSpace(n.Link) != ""
			linkWarn := hasLink && st.resolveLinkStatusCached(c.Now(), n.Link, cb) == LinkStatusBroken
			linkIcon := icons.TbLink
			linkLbl := theme.Tr("添加链接", "Add link")
			if linkWarn {
				linkIcon = icons.LinkOff
				linkLbl = theme.Tr("重连链接", "Fix link")
			} else if hasLink {
				linkIcon = icons.LinkEdit
				linkLbl = theme.Tr("编辑链接", "Edit link")
			}
			items = append(items,
				bui.MenuItemSpec{
					ID: id + "-node-edit", Label: theme.Tr("编辑主题", "Edit topic"), Icon: &editIcon, Shortcut: "F2",
					OnClick: func() { st.resetTools(); st.beginEdit(n, false); c.Invalidate() },
				},
				bui.MenuItemSpec{
					ID: id + "-node-link", Label: linkLbl, Icon: &linkIcon, Shortcut: mmShortcutLabel("⌘L", "Ctrl+L"),
					OnClick: func() {
						st.resetTools()
						if linkWarn {
							st.beginLinkEditBroken(n)
						} else {
							st.beginLinkEdit(n)
						}
						c.Invalidate()
					},
				},
				bui.MenuItemSpec{Separator: true},
			)
		}
		delIcon := icons.Trash
		items = append(items, bui.MenuItemSpec{
			ID: id + "-node-del", Label: theme.Tr("删除所选", "Delete selected"), Icon: &delIcon, Shortcut: "⌫", Danger: true,
			OnClick: func() {
				st.resetTools()
				st.opDeleteWithNotice(c.Now(), cb)
				st.focusCanvas(c, cb)
				c.Invalidate()
			},
		})
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-ctx-node", Spec: spec, Width: bui.MenuPx(204), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Right-click mark menu ---
	if mode == "ctx-mark" {
		m, ok := st.findMark(st.selectedMarkID)
		if !ok {
			closePanel()
			return
		}
		labelName := theme.Tr("关联线", "Relation")
		if m.Kind == "summary" {
			labelName = theme.Tr("概要", "Summary")
		} else if m.Kind == "frame" {
			labelName = theme.Tr("外框", "Frame")
		}
		var items []bui.MenuItemSpec
		{
			editIcon := icons.Pencil
			items = append(items, bui.MenuItemSpec{
				ID: id + "-mark-edit", Label: theme.Tr("编辑", "Edit ") + labelName, Icon: &editIcon,
				OnClick: func() {
					st.openMark(m)
					st.focusField = true
					c.Invalidate()
				},
			})
		}
		brushIcon := icons.MapBrush
		delIcon := icons.Trash
		items = append(items,
			bui.MenuItemSpec{
				ID: id + "-mark-style", Label: labelName + theme.Tr("样式", " style"), Icon: &brushIcon,
				OnClick: func() {
					st.openMark(m)
					st.focusField = false
					c.Invalidate()
				},
			},
			bui.MenuItemSpec{Separator: true},
			bui.MenuItemSpec{
				ID: id + "-mark-remove", Label: theme.Tr("移除", "Remove ") + labelName, Icon: &delIcon, Danger: true,
				OnClick: func() {
					st.deleteSelectedMark(cb)
					closePanel()
				},
			},
		)
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-ctx-mark", Spec: spec, Width: bui.MenuPx(196), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Overflow sheets switcher popup ---
	if mode == "sheets" {
		var items []bui.MenuItemSpec
		for i := range st.sheets {
			idx := i
			name := st.sheetName(idx)
			icon := icons.Diagram
			if idx == st.active {
				icon = icons.Check
			}
			peerHint := ""
			if sps := st.allSheetPeers[idx]; len(sps) > 0 {
				pName := mindMapPeerDisplayName(sps[0].Name)
				if len(sps) > 1 {
					peerHint = fmt.Sprintf("%s +%d", pName, len(sps)-1)
				} else if isMindMapPeerTargetLocking(sps[0]) {
					peerHint = pName + " · " + theme.Tr("编辑中", "Editing")
				} else {
					peerHint = pName
				}
			}
			items = append(items, bui.MenuItemSpec{
				ID:       fmt.Sprintf("%s-sheets-%d", id, idx),
				Label:    name,
				Shortcut: peerHint,
				Icon:     &icon,
				Checked:  idx == st.active,
				OnClick: func() {
					st.sheetAction("go", idx, cb)
					closePanel()
				},
			})
		}
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-sheets-menu", Spec: spec, Width: bui.MenuPx(248), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Sheet "…" action menu and delete confirmation ---
	if mode == "sheet" || mode == "delete" {
		i := st.menuSheetIdx
		if i < 0 || i >= len(st.sheets) {
			i = st.active
		}
		sheetTitle := st.sheetName(i)
		var items []bui.MenuItemSpec
		add := func(op, label string, glyph icons.Icon, off bool) {
			items = append(items, bui.MenuItemSpec{
				ID: id + "-sheet-" + op, Label: label, Icon: &glyph, Disabled: off, Danger: op == "delete" || op == "confirm",
				OnClick: func() {
					switch op {
					case "rename":
						st.popup = "rename"
						st.draft = st.sheetName(i)
						st.focusField = true
					case "confirm":
						st.popup = "delete"
					case "cancel":
						closePanel()
					default:
						st.sheetAction(op, i, cb)
						closePanel()
					}
					c.Invalidate()
				},
			})
		}
		if mode == "delete" {
			add("delete", fmt.Sprintf(theme.Tr("删除「%s」", "Delete \"%s\""), sheetTitle), icons.Trash, false)
			add("cancel", theme.Tr("取消", "Cancel"), icons.Close, false)
		} else {
			add("rename", theme.Tr("重命名", "Rename"), icons.Pencil, false)
			add("copy", theme.Tr("创建副本", "Duplicate"), icons.Copy, false)
			items = append(items, bui.MenuItemSpec{Separator: true})
			add("confirm", theme.Tr("删除画布", "Delete sheet"), icons.Trash, len(st.sheets) == 1)
		}
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-" + mode, Spec: spec, Width: bui.MenuPx(196), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Rename / Style / Frame / Summary / Relation panels ---
	pal := theme.Ocean()
	branches := pal.MindMapBranchColors()
	h := float32(236)
	if mode == "frame" {
		h = 318
	}
	if mode == "rename" {
		h = 104
	}
	panelW := bui.MenuPx(284)
	panelH := bui.MenuPx(h)
	if st.canvasRect.W > 0 && st.Camera.Scale > 0 && (mode == "style" || mode == "frame" || mode == "summary" || mode == "relation") {
		spec = st.avoidSelectionSpec(c, mode, spec, panelW, panelH)
	}
	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID:        id + "-workspace-" + mode,
		Spec:      spec,
		Width:     panelW,
		EstHeight: panelH,
		OnClose:   closePanel,
		Focusable: true,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		panel.Children(func() {
			col := ui.Column(c).FillWidth().Padding(theme.Space8).Gap(theme.Space8)
			col.Children(func() {
				var style, tone int
				var selected bool
				baseColor := branches[0]
				if mode == "style" {
					for _, n := range st.selection() {
						if !selected {
							style, tone = n.Decor.Style, n.Decor.Tone
							baseColor = sheetLook(st.Root).color(n, pal)
							selected = true
						} else {
							if n.Decor.Style != style {
								style = -1
							}
							if n.Decor.Tone != tone {
								tone = -1
							}
						}
					}
				} else {
					if shape := findMarkerShape(st.Root, st.markID); shape != nil {
						style, tone = shape.Style, shape.Tone
						baseColor = sheetLook(st.Root).color(shape.nodes[0], pal)
					}
				}
				previewColor := baseColor
				if tone > 0 && tone <= len(branches) {
					previewColor = branches[tone-1]
				}

				if mode == "rename" || mode == "frame" || mode == "summary" || mode == "relation" {
					label := theme.Tr("重命名画布", "Rename sheet")
					placeholder := theme.Tr("画布名称", "Sheet name")
					if mode == "frame" {
						label = theme.Tr("外框标题", "Frame title")
						placeholder = theme.Tr("输入标题（可留空）", "Title (optional)")
					}
					if mode == "summary" {
						label = theme.Tr("概要", "Summary")
						placeholder = theme.Tr("输入概要文字", "Summary text")
					}
					if mode == "relation" {
						label = theme.Tr("关联说明", "Relation label")
						placeholder = theme.Tr("输入关联说明（可留空）", "Relation label (optional)")
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, label).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Text)
						if st.mapButton(c, id+"-panel-close", icons.Close, theme.Tr("关闭", "Close"), false).Clicked() {
							closePanel()
						}
					})
					row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space4)
					row.Children(func() {
						frame, input := bui.TextInput(c, &st.draft, bui.TextInputOptions{ID: id + "-workspace-input", Label: label, Placeholder: placeholder})
						frame.Grow(1).Shrink(1).MinWidth(0)
						input.Bind(&st.field)
						if st.focusField {
							input.Focus()
							st.field.SelectAll(c)
							st.focusField = false
						}
						ok := st.mapButton(c, id+"-apply", icons.Check, theme.Tr("确定", "Apply"), false)
						if (input.Submitted() && !input.Composing() || ok.Clicked()) && (mode == "relation" || mode == "frame" || strings.TrimSpace(st.draft) != "") {
							if mode == "rename" {
								idx := st.menuSheetIdx
								if idx < 0 || idx >= len(st.sheets) {
									idx = st.active
								}
								st.sheetAction("rename", idx, cb)
							} else {
								st.editAppearance(-1, -1, "apply", cb)
							}
							closePanel()
						}
					})
					if mode == "rename" {
						return
					}
				}

				if mode == "style" || mode == "frame" {
					title := theme.Tr("预设样式", "Presets")
					if mode == "frame" {
						title = theme.Tr("外框样式", "Frame style")
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, title).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Text)
						if mode == "style" && st.mapButton(c, id+"-panel-close", icons.Close, theme.Tr("关闭", "Close"), false).Clicked() {
							closePanel()
						}
					})
					names := []string{
						theme.Tr("默认", "Default"),
						theme.Tr("浅色描边", "Tint"),
						theme.Tr("填色", "Solid"),
						theme.Tr("虚线", "Dashed"),
						theme.Tr("胶囊", "Pill"),
						theme.Tr("直角填色", "Square fill"),
						theme.Tr("圆角描边", "Round outline"),
						theme.Tr("直角描边", "Square outline"),
					}
					if mode == "frame" {
						names = []string{theme.Tr("虚线", "Dashed"), theme.Tr("实线", "Solid"), theme.Tr("浅底", "Tint")}
					}
					step := 4
					if mode == "frame" {
						step = 3
					}
					for j := 0; j < len(names); j += step {
						row := ui.Row(c).FillWidth().Gap(theme.Space4)
						if mode == "frame" {
							row.Padding(3).Gap(3).Radius(theme.RadiusMD).Background(pal.SegmentedTrackBG())
						}
						row.Children(func() {
							for i := j; i < min(j+step, len(names)); i++ {
								idx := i
								btnH := theme.HeightControl + 6
								if mode == "frame" {
									btnH = theme.HeightControl + 22
								}
								btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-preset-%d", id, idx))).
									Height(btnH).Grow(1).MinWidth(0).Width(0).Radius(theme.RadiusSM).
									Center().Cursor(ui.CursorPointer).Label(names[idx])
								if idx == style {
									if mode == "frame" {
										btn.Background(pal.SegmentedActiveBG()).Border(0.5, pal.SelectedBorder)
										bui.Elevate(btn, theme.ElevationRaised)
									} else {
										btn.Background(pal.Selected).Border(1, pal.SelectedBorder)
									}
								} else if btn.Hovered() {
									btn.Background(pal.Hover)
								}
								bui.Tooltip(c, btn, names[idx])
								btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
									box := ui.Rect{X: r.X + 5, Y: r.Y + 5, W: r.W - 10, H: r.H - 10}
									if mode == "frame" {
										box = ui.Rect{X: r.X + 6, Y: r.Y + 6, W: r.W - 12, H: max(22, r.H-28)}
										switch idx {
										case 0:
											p.Fill(box, previewColor.Alpha(0.06), theme.RadiusSM)
											dashedBox(p, box, theme.RadiusSM, 1.3, previewColor)
										case 1:
											p.Fill(box, pal.Paper, theme.RadiusSM)
											p.Stroke(box, previewColor, theme.RadiusSM, 1.3)
										default:
											p.Fill(box, previewColor.Alpha(0.18), theme.RadiusSM)
										}
										span := ui.Span{Text: "Aa", Size: theme.FontSmall, Weight: theme.WeightControl, Color: pal.Text}
										tw, th := p.MeasureText(0, span)
										p.RichText(box.X+(box.W-tw)/2, box.Y+(box.H-th)/2, 0, span)
										capCol := pal.TextSecondary
										capWeight := theme.WeightControl
										if idx == style {
											capCol = pal.Text
											capWeight = theme.WeightTitle
										}
										capSpan := ui.Span{Text: names[idx], Size: theme.FontSmall, Weight: capWeight, Color: capCol}
										cw, ch := p.MeasureText(0, capSpan)
										labelAreaTop := box.Y + box.H
										labelAreaH := (r.Y + r.H) - labelAreaTop
										p.RichText(r.X+(r.W-cw)/2, labelAreaTop+max(2, (labelAreaH-ch)/2), 0, capSpan)
										return
									}
									k := idx
									if k == 0 {
										p.Fill(box, pal.Paper, theme.RadiusSM)
										p.Stroke(box, previewColor, theme.RadiusSM, 1.2)
									} else {
										paintPreset(p, box, k, previewColor, pal, 1)
									}
									fg := pal.Text
									if solidPreset(k) {
										fg = pal.Paper
									}
									span := ui.Span{Text: "Aa", Size: theme.FontSmall, Weight: theme.WeightControl, Color: fg}
									tw, th := p.MeasureText(0, span)
									p.RichText(box.X+(box.W-tw)/2, box.Y+(box.H-th)/2, 0, span)
								})
								if btn.Clicked() {
									st.editAppearance(idx, -1, "", cb)
								}
							}
						})
					}
				}

				colorLabel := theme.Tr("主题颜色", "Topic color")
				if mode == "frame" {
					colorLabel = theme.Tr("边框颜色", "Frame color")
				} else if mode != "style" {
					colorLabel = theme.Tr("线条颜色", "Line color")
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, colorLabel).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
					rightCtrls := ui.Row(c).AlignItems(ui.Center).Gap(theme.Space4)
					rightCtrls.Children(func() {
						inhBtn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key(id+"-inherit")).
							Height(theme.HeightCompact).PaddingX(theme.Space6).Radius(theme.RadiusSM).
							Center().Cursor(ui.CursorPointer).Label(theme.Tr("跟随分支", "Inherit branch color")))
						if tone == 0 {
							inhBtn.Background(pal.Selected)
						} else if inhBtn.Hovered() {
							inhBtn.Background(pal.Hover)
						}
						inhBtn.Children(func() {
							ui.Text(c, theme.Tr("跟随分支", "Inherit")).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
						})
						if inhBtn.Clicked() {
							st.editAppearance(-1, 0, "", cb)
						}
					})
				})

				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
					colorNames := []string{
						theme.Tr("海蓝", "Ocean Blue"),
						theme.Tr("湖青", "Teal"),
						theme.Tr("松绿", "Pine Green"),
						theme.Tr("琥珀", "Amber"),
						theme.Tr("珊瑚", "Coral"),
						theme.Tr("紫罗兰", "Violet"),
					}
					for i, color := range branches {
						idx := i
						label := colorNames[idx%len(colorNames)]
						active := tone == idx+1
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-tone-%d", id, idx))).
							Size(theme.GlassCapsuleBtnSize, theme.GlassCapsuleBtnSize).
							Radius(theme.RadiusPill).Center().Cursor(ui.CursorPointer).Label(label)
						bui.Tooltip(c, btn, label)
						btn.Children(func() {
							if active {
								dot := ui.Box(c).Size(20, 20).Radius(theme.RadiusPill).
									Background(pal.Paper.Mix(color, 0.32)).Center()
								dot.Children(func() {
									icons.Draw(c, icons.Check, theme.IconMicro, pal.MonoIconColors(pal.Text))
								})
							} else {
								ui.Box(c).Size(22, 22).Radius(theme.RadiusPill).
									Background(pal.Paper.Mix(color, 0.28)).Border(1.2, color)
							}
						})
						if active {
							btn.Border(1.5, color)
						} else if btn.Hovered() {
							btn.Background(pal.Hover)
						}
						if btn.Clicked() {
							st.editAppearance(-1, idx+1, "", cb)
						}
					}
				})
			})
		})
	})
}

// avoidSelectionSpec keeps the style / mark editor panel from covering the selected
// nodes or annotation so live preset and color updates stay visible while picking.
func (st *BlockState) avoidSelectionSpec(c *ui.Context, mode string, fallback bui.PlacementSpec, pw, ph float32) bui.PlacementSpec {
	vpW, vpH := bui.MenuViewport(c)
	if vpW <= 0 || vpH <= 0 {
		return fallback
	}
	var target ui.Rect
	hasTarget := false
	if mode == "style" {
		nodes := st.selection()
		if len(nodes) > 0 {
			lo, hi, top, bot := nodes[0].X, nodes[0].X+nodes[0].W, nodes[0].Y-nodes[0].H/2, nodes[0].Y+nodes[0].H/2
			for _, n := range nodes[1:] {
				lo = min(lo, n.X)
				hi = max(hi, n.X+n.W)
				top = min(top, n.Y-n.H/2)
				bot = max(bot, n.Y+n.H/2)
			}
			sx0, sy0 := st.Camera.WorldToScreen(lo, top)
			sx1, sy1 := st.Camera.WorldToScreen(hi, bot)
			target = ui.Rect{X: st.canvasRect.X + sx0, Y: st.canvasRect.Y + sy0, W: sx1 - sx0, H: sy1 - sy0}
			hasTarget = true
		}
	} else if shape := findMarkerShape(st.Root, st.markID); shape != nil {
		wr := shape.anchorWorldRect()
		sx0, sy0 := st.Camera.WorldToScreen(wr.X, wr.Y)
		sx1, sy1 := st.Camera.WorldToScreen(wr.X+wr.W, wr.Y+wr.H)
		target = ui.Rect{X: st.canvasRect.X + sx0, Y: st.canvasRect.Y + sy0, W: sx1 - sx0, H: sy1 - sy0}
		hasTarget = true
	}
	if !hasTarget {
		return fallback
	}
	overlaps := func(x, y float32, r ui.Rect) bool {
		return x < r.X+r.W && x+pw > r.X && y < r.Y+r.H && y+ph > r.Y
	}
	cur := bui.ResolvePlacement(fallback, pw, ph, vpW, vpH)
	if !overlaps(cur.X, cur.Y, target) {
		return fallback
	}
	margin := bui.MenuPx(10)
	candidates := [][2]float32{
		{target.X + target.W + 18, target.Y - 12},
		{target.X - pw - 18, target.Y - 12},
		{target.X + (target.W-pw)/2, target.Y - ph - 52},
		{target.X + (target.W-pw)/2, target.Y + target.H + 40},
	}
	for _, pt := range candidates {
		px := clampFloat32(pt[0], margin, max(margin, vpW-pw-margin))
		py := clampFloat32(pt[1], margin, max(margin, vpH-ph-margin))
		if !overlaps(px, py, target) {
			return bui.PlaceAtPoint(px, py).WithGap(0)
		}
	}
	return fallback
}

func sheetDiffDotColor(sd *SheetDiff, dc theme.MindMapDiffColors) (ui.Color, bool) {
	if sd == nil || !sd.HasChanges() {
		return ui.Transparent, false
	}
	switch sd.Kind {
	case DiffAdded:
		return dc.TabAddDot, true
	case DiffDeleted:
		return dc.TabDelDot, true
	default:
		if sd.Stats.Added > 0 && sd.Stats.Modified == 0 && sd.Stats.Deleted == 0 {
			return dc.TabAddDot, true
		}
		if sd.Stats.Deleted > 0 && sd.Stats.Added == 0 && sd.Stats.Modified == 0 {
			return dc.TabDelDot, true
		}
		return dc.TabModDot, true
	}
}

func formatSheetDiffHint(sd *SheetDiff) string {
	if sd == nil || !sd.HasChanges() {
		return ""
	}
	var parts []string
	if sd.Stats.Added > 0 {
		parts = append(parts, fmt.Sprintf("+%d", sd.Stats.Added))
	}
	if sd.Stats.Modified > 0 {
		parts = append(parts, fmt.Sprintf("~%d", sd.Stats.Modified))
	}
	if sd.Stats.Deleted > 0 {
		parts = append(parts, fmt.Sprintf("-%d", sd.Stats.Deleted))
	}
	if len(parts) == 0 && sd.Name != sd.OldName {
		return theme.Tr("重命名", "Renamed")
	}
	return strings.Join(parts, " ")
}

func (st *BlockState) renderDiffTabs(c *ui.Context, id string, w, reserveRight, bottomOffset float32, diff *MapDiff, onSheet func(int)) float32 {
	if diff == nil || len(diff.Sheets) <= 1 {
		return 0
	}
	pal := theme.Ocean()
	dc := pal.MindMapDiff()
	active := diff.ActiveSheet()
	pad := theme.Space10
	if bottomOffset <= 0 {
		bottomOffset = pad
	}
	room := max(float32(104), w-pad*2-reserveRight)
	if reserveRight > 0 {
		room = max(float32(104), room-12)
	}
	maxTabW := float32(132)
	if w < 660 {
		maxTabW = 96
	}
	maxTabW = min(maxTabW, max(72, room-48))

	tabWidths := make([]float32, len(diff.Sheets))
	tabDotCols := make([]ui.Color, len(diff.Sheets))
	tabHasDot := make([]bool, len(diff.Sheets))
	var totalStripW float32
	var activeLeft, activeW float32
	for i := range diff.Sheets {
		name := diff.Sheets[i].DisplayName(i)
		textW := fallbackLineWidth(name, theme.FontSmall)
		dotCol, hasDot := sheetDiffDotColor(&diff.Sheets[i], dc)
		tabDotCols[i] = dotCol
		tabHasDot[i] = hasDot
		dotExtra := float32(0)
		if hasDot {
			dotExtra = theme.Space8
		}
		tw := clampFloat32(textW+dotExtra+theme.Space10*2, 48, maxTabW+dotExtra)
		tabWidths[i] = tw
		if i == active {
			activeLeft = totalStripW
			activeW = tw
		}
		totalStripW += tw
		if i > 0 {
			totalStripW += theme.Space2
		}
	}

	dividerW := float32(1) + theme.Space4*2
	trailingW := theme.Space4 * 2
	overflow := totalStripW > room-trailingW
	if overflow {
		trailingW += dividerW + theme.GlassCapsuleBtnSize
	}
	barW := min(room, totalStripW+trailingW)
	if st.scrollActiveTab {
		st.scrollActiveTab = false
		stripVisible := max(float32(48), barW-trailingW)
		if totalStripW > stripVisible {
			maxScroll := max(float32(0), totalStripW-stripVisible)
			targetX := st.tabScroll.X
			if activeLeft < targetX {
				targetX = activeLeft
			} else if activeLeft+activeW > targetX+stripVisible {
				targetX = activeLeft + activeW - stripVisible
			}
			st.tabScroll.ScrollTo(clampFloat32(targetX, 0, maxScroll), 0, ui.Animation{})
		} else {
			st.tabScroll.ScrollTo(0, 0, ui.Animation{})
		}
	}

	bar := mapBar(ui.Row(c.Key("mm-diff-tabs-" + id)).Absolute().Left(pad).Bottom(bottomOffset).Width(barW))
	bar.Children(func() {
		strip := ui.ScrollHorizontal(c.Key("mm-diff-sheets-" + id)).Grow(1).Shrink(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Gap(theme.Space2).Scrollbars(false).TrackScroll(&st.tabScroll)
		strip.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputScroll && ev.DY != 0 && st.tabScroll.MaxX > 0 {
				st.tabScroll.X = clampFloat32(st.tabScroll.X+ev.DY, 0, st.tabScroll.MaxX)
				return true
			}
			return false
		})
		strip.Children(func() {
			for i := range diff.Sheets {
				idx := i
				name := diff.Sheets[idx].DisplayName(idx)
				key := fmt.Sprintf("mm-diff-sheet-%s-%d", id, idx)
				isActive := idx == active
				hasDot := tabHasDot[idx]
				dotCol := tabDotCols[idx]

				row := ui.Row(c.Key(key)).Size(tabWidths[idx], theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill).AlignItems(ui.Center).Shrink(0)
				fg := pal.TextSecondary
				hov := row.Hovered() || row.FocusWithin()
				if isActive {
					if theme.GlassShellEnabled() {
						bui.GlassBareControlSurface(row, hov, false, true, false)
					} else {
						row.Background(pal.Selected)
					}
					fg = pal.Text
				} else if hov {
					if theme.GlassShellEnabled() {
						bui.GlassBareControlSurface(row, true, false, false, true)
					} else {
						row.Background(pal.Hover)
					}
				}
				row.Children(func() {
					padLeft := theme.Space10
					if hasDot {
						padLeft = theme.Space8
					}
					btn := ui.ButtonBase(c.Key(key+"-switch")).
						Grow(1).Shrink(1).MinWidth(0).FillHeight().
						Radius(theme.RadiusPill).
						Padding(0, theme.Space10, 0, padLeft).
						AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space4).
						Label(name).Cursor(ui.CursorPointer)
					if hint := formatSheetDiffHint(&diff.Sheets[idx]); hint != "" {
						bui.Tooltip(c, btn, name+" · "+hint)
					}
					btn.Children(func() {
						if hasDot {
							ui.Box(c.Key("diff-sheet-dot")).Size(5, 5).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
						}
						bui.FadeText(c.Key("diff-sheet-name"), name).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).Shrink(1).MinWidth(0)
					})
					if btn.Clicked() {
						st.switchDiffSheet(diff, idx, onSheet)
						c.Invalidate()
					}
				})
			}
		})
		if overflow {
			mapDivider(c)
			listBtn := st.mapButton(c, "mm-diff-sheet-list-"+id, icons.ChevronUp, theme.Tr("切换画布", "Switch sheet"), st.popup == "diff-sheets")
			var otherDot ui.Color
			hasOtherChange := false
			for i := range diff.Sheets {
				if i != active && tabHasDot[i] {
					otherDot = tabDotCols[i]
					hasOtherChange = true
					break
				}
			}
			if hasOtherChange {
				dotCol := otherDot
				listBtn.DrawOver(func(p *ui.Painter, r ui.Rect) {
					p.Fill(ui.Rect{X: r.X + r.W - 7, Y: r.Y + 2, W: 5, H: 5}, dotCol, theme.RadiusPill)
				})
			}
			if listBtn.Clicked() {
				if st.popup == "diff-sheets" {
					st.resetTools()
				} else {
					st.resetTools()
					st.anchor = listBtn.Bounds()
					st.popup = "diff-sheets"
				}
				c.Invalidate()
			}
		}
	})
	return barW
}

func (st *BlockState) renderDiffSheetsPopup(c *ui.Context, id string, diff *MapDiff, onSheet func(int)) {
	if st.popup != "diff-sheets" || diff == nil || len(diff.Sheets) <= 1 {
		return
	}
	closePanel := func() {
		st.resetTools()
		c.Invalidate()
	}
	active := diff.ActiveSheet()
	spec := bui.PlaceAbove(st.anchor).InCapsule()
	items := make([]bui.MenuItemSpec, 0, len(diff.Sheets))
	for i := range diff.Sheets {
		idx := i
		name := diff.Sheets[idx].DisplayName(idx)
		icon := icons.Diagram
		if idx == active {
			icon = icons.Check
		}
		items = append(items, bui.MenuItemSpec{
			ID:       fmt.Sprintf("%s-diff-sheets-%d", id, idx),
			Label:    name,
			Shortcut: formatSheetDiffHint(&diff.Sheets[idx]),
			Icon:     &icon,
			Checked:  idx == active,
			OnClick: func() {
				st.switchDiffSheet(diff, idx, onSheet)
				closePanel()
			},
		})
	}
	bui.FloatingMenuList(c, bui.FloatingMenuOptions{
		ID:        id + "-diff-sheets-menu",
		Spec:      spec,
		Width:     bui.MenuPx(248),
		Items:     items,
		OnDismiss: closePanel,
	})
}
