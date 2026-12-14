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
	return bui.FloatingSurface(el, bui.FloatingPopover).Radius(theme.RadiusPill)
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

// mapBarWidth is the laid-out width of a mapBar holding icon buttons split by dividers.
func mapBarWidth(buttons, dividers int) float32 {
	return float32(buttons)*theme.GlassCapsuleBtnSize + float32(dividers)*(1+theme.Space4*2) +
		float32(buttons+dividers-1)*theme.Space2 + theme.Space4*2
}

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
				if active {
					if hasPeers {
						row.Background(pal.Selected.Mix(primaryPeer.Color, 0.16))
					} else {
						row.Background(pal.Selected)
					}
					fg = pal.Text
				} else if hasPeers {
					row.Background(theme.CollabSurfaceTint(primaryPeer.ColorHex, pal, anyPeerActive))
					fg = pal.Text
				} else if row.Hovered() || row.FocusWithin() {
					row.Background(pal.Hover)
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
							dots := ui.Row(c).AlignItems(ui.Center).Gap(2).Shrink(0)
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
						ui.Text(c, name).SingleLine().Ellipsis("…").FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).Shrink(1).MinWidth(0)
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

func (st *BlockState) selectionBarPosition(sel *Node, width float32) (float32, float32, bool) {
	lo, hi, top, bottom := sel.X, sel.X+sel.W, sel.Y-sel.H/2, sel.Y+sel.H/2
	if st.hasMultiSelect() {
		for _, n := range st.selection() {
			lo = min(lo, n.X)
			hi = max(hi, n.X+n.W)
			top = min(top, n.Y-n.H/2)
			bottom = max(bottom, n.Y+n.H/2)
		}
	}
	left, y := st.Camera.WorldToScreen(lo, top)
	right, b := st.Camera.WorldToScreen(hi, bottom)
	w, h := st.LastCanvasW, st.LastCanvasH
	if right < 0 || left > w || b < 0 || y > h || st.Camera.Scale <= 0 {
		return 0, 0, false
	}
	x := clampFloat32((left+right-width)/2, 6, max(6, w-width-6))
	minY := float32(6)
	maxY := max(minY, h-88)
	above := y - 48
	below := b + 14
	// Vertical spans the bar cannot cover: every other visible topic sharing its columns.
	const gap float32 = 6
	var taken [][2]float32
	walkMap(st.Root, func(n *Node) {
		if n.Virtual || n.ID == st.SelectedID || st.SelectedIDs[n.ID] {
			return
		}
		nx, ny := st.Camera.WorldToScreen(n.X, n.Y-n.H/2)
		nb := ny + n.H*st.Camera.Scale
		if nx < x+width && nx+n.W*st.Camera.Scale > x && nb > 0 && ny < h && isNodeVisibleInTree(n) {
			taken = append(taken, [2]float32{ny - gap - theme.GlassCapsuleHeight, nb + gap})
		}
	})
	free := func(yy float32) bool {
		if yy < minY || yy > maxY {
			return false
		}
		for _, span := range taken {
			if yy > span[0] && yy < span[1] {
				return false
			}
		}
		return true
	}
	// Stay centered over the selection and take the nearest gap, above first, so the bar never jumps sideways.
	for d := float32(0); above-d >= minY || below+d <= maxY; d += 8 {
		if free(above - d) {
			return x, above - d, true
		}
		if free(below + d) {
			return x, below + d, true
		}
	}
	return x, clampFloat32(above, minY, maxY), true
}

func (st *BlockState) renderMarkQuickBar(c *ui.Context, id string, cb Callbacks) {
	if cb.ReadOnly || st.selectedMarkID == "" || st.Root == nil || st.Camera.Scale <= 0 {
		return
	}
	shape := findMarkerShape(st.Root, st.selectedMarkID)
	if shape == nil {
		st.selectedMarkID = ""
		return
	}
	wr := shape.anchorWorldRect()
	left, top := st.Camera.WorldToScreen(wr.X, wr.Y)
	right, bot := st.Camera.WorldToScreen(wr.X+wr.W, wr.Y+wr.H)
	w, h := st.LastCanvasW, st.LastCanvasH
	if right < 0 || left > w || bot < 0 || top > h {
		return
	}
	btnCount := 2
	if shape.Kind != "frame" {
		btnCount = 3
	}
	barW := mapBarWidth(btnCount, 1)
	minY := float32(6)
	x := clampFloat32((left+right-barW)/2, 6, max(6, w-barW-6))
	y := top - 46
	if y < minY {
		y = min(bot+12, max(minY, h-88))
	}
	pal := theme.Ocean()
	bar := st.keepCanvasButtonFocus(c, ui.Row(c.Key("mm-mark-bar-"+id)).
		Absolute().Left(x).Top(y).Shrink(0).AlignItems(ui.Center).Gap(theme.Space2))
	mapBar(bar)
	bar.Children(func() {
		if shape.Kind != "frame" {
			editLbl := theme.Tr("编辑概要", "Edit summary")
			if shape.Kind == "relation" {
				editLbl = theme.Tr("编辑关联线说明", "Edit relation label")
			}
			editBtn := st.mapButton(c, "mm-mb-edit-"+id, icons.Pencil, editLbl, st.popup == shape.Kind && st.focusField)
			if editBtn.Clicked() {
				st.anchor = editBtn.Bounds()
				st.ctxDirect = false
				st.openMark(shape.mark)
				st.focusField = true
				c.Invalidate()
			}
		}
		styleLbl := theme.Tr("样式", "Style")
		styleBtn := st.mapButton(c, "mm-mb-style-"+id, icons.MapBrush, styleLbl, st.popup == shape.Kind && !st.focusField)
		if styleBtn.Clicked() {
			st.anchor = styleBtn.Bounds()
			st.ctxDirect = false
			st.openMark(shape.mark)
			st.focusField = false
			c.Invalidate()
		}
		mapDivider(c)
		delBtn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key("mm-mb-del-"+id)).
			Size(theme.GlassCapsuleBtnSize, theme.GlassCapsuleBtnSize).
			Radius(theme.RadiusPill).Center().Cursor(ui.CursorPointer).
			Label(theme.Tr("移除标记", "Remove annotation")))
		bui.Tooltip(c, delBtn, theme.Tr("移除标记", "Remove annotation"))
		fg := pal.Danger
		if fg.A == 0 {
			fg = pal.Warning
		}
		if delBtn.Hovered() || delBtn.Pressed() {
			delBtn.Background(fg.Alpha(0.14))
		}
		delBtn.Children(func() {
			icons.Draw(c, icons.Trash, theme.IconRow, pal.MonoIconColors(fg))
		})
		if delBtn.Clicked() {
			st.deleteSelectedMark(cb)
			st.focusCanvas(c, cb)
			c.Invalidate()
		}
	})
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

	spec := bui.PlaceBelow(st.anchor)
	switch mode {
	case "ctx-blank", "ctx-node":
		if st.ctxDirect {
			spec = bui.PlaceAtPoint(st.anchor.X, st.anchor.Y)
		} else {
			spec = bui.PlaceBelow(st.anchor)
		}
	case "sheet", "delete", "sheets", "style", "rename":
		spec = bui.PlaceAbove(st.anchor)
	}

	// --- Right-click blank canvas menu ---
	if mode == "ctx-blank" {
		if cb.ReadOnly {
			closePanel()
			return
		}
		plus := icons.TbPlus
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
							baseColor = branches[n.Branch%len(branches)]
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
						baseColor = branches[shape.branch%len(branches)]
					}
				}
				previewColor := baseColor
				if tone > 0 && tone <= len(branches) {
					previewColor = branches[tone-1]
				}

				if mode == "rename" || mode == "summary" || mode == "relation" {
					label := theme.Tr("重命名画布", "Rename sheet")
					placeholder := theme.Tr("画布名称", "Sheet name")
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
						if (input.Submitted() && !input.Composing() || ok.Clicked()) && (mode == "relation" || strings.TrimSpace(st.draft) != "") {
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
						if st.mapButton(c, id+"-panel-close", icons.Close, theme.Tr("关闭", "Close"), false).Clicked() {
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
						ui.Row(c).FillWidth().Gap(theme.Space4).Children(func() {
							for i := j; i < min(j+step, len(names)); i++ {
								idx := i
								btnH := theme.HeightControl + 6
								if mode == "frame" {
									btnH = theme.HeightControl + 16
								}
								btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-preset-%d", id, idx))).
									Height(btnH).Grow(1).MinWidth(0).Width(0).Radius(theme.RadiusSM).
									Center().Cursor(ui.CursorPointer).Label(names[idx])
								if idx == style {
									if mode == "frame" {
										btn.Background(pal.Selected)
									} else {
										btn.Background(pal.Selected).Border(1.2, pal.Accent)
									}
								} else if btn.Hovered() {
									btn.Background(pal.Hover)
								}
								bui.Tooltip(c, btn, names[idx])
								btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
									box := ui.Rect{X: r.X + 5, Y: r.Y + 5, W: r.W - 10, H: r.H - 10}
									if mode == "frame" {
										box = ui.Rect{X: r.X + 6, Y: r.Y + 6, W: r.W - 12, H: max(20, r.H-25)}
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
										capSpan := ui.Span{Text: names[idx], Size: theme.FontMicro, Weight: capWeight, Color: capCol}
										cw, _ := p.MeasureText(0, capSpan)
										p.RichText(r.X+(r.W-cw)/2, box.Y+box.H+4, 0, capSpan)
										if idx == style {
											const badge = float32(14)
											br := ui.Rect{X: r.X + r.W - badge - 2, Y: r.Y + 2, W: badge, H: badge}
											p.Fill(br, pal.Text, badge/2)
											p.Stroke(br, pal.Paper, badge/2, 1.5)
											var ck ui.Path
											ck.Cap(ui.RoundCap).Join(ui.RoundJoin)
											ck.MoveTo(br.X+4.1, br.Y+7.3).LineTo(br.X+6.2, br.Y+9.5).LineTo(br.X+10.0, br.Y+4.8)
											p.StrokePath(&ck, 1.6, pal.Paper)
										}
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
							dot := ui.Box(c).Size(24, 24).Radius(theme.RadiusPill).
								Background(pal.Paper.Mix(color, 0.28)).Border(1.5, color).Center()
							if active {
								dot.Children(func() {
									icons.Draw(c, icons.Check, theme.IconMicro, pal.MonoIconColors(pal.Text))
								})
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
			return bui.PlaceAtPoint(px, py)
		}
	}
	return fallback
}
