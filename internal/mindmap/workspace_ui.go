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
	if w < 490 {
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

func zoomHUDWidth(w float32) float32 {
	if w >= 710 {
		return 216
	}
	if w >= 430 {
		return 152
	}
	return 98
}

func (st *BlockState) structureTools(c *ui.Context, id string, labels bool, cb Callbacks) {
	pal := theme.Ocean()
	row := mapBar(ui.Row(c.Key("mm-structure-" + id)))
	row.Children(func() {
		cmds := []struct {
			kind  string
			label string
			hint  string
		}{
			{"relation", theme.Tr("关联线", "Relation"), theme.Tr("选择两个主题建立关联", "Choose two topics to connect")},
			{"summary", theme.Tr("概要", "Summary"), theme.Tr("为一个分支或相邻同级主题添加概要", "Add a summary to a branch or adjacent siblings")},
			{"frame", theme.Tr("外框", "Frame"), theme.Tr("框住一个分支或多个相邻主题", "Frame a branch or adjacent topics")},
		}
		var selMarkKind string
		if st.selectedMarkID != "" {
			if m, ok := st.findMark(st.selectedMarkID); ok {
				selMarkKind = m.Kind
			}
		}
		for _, cmd := range cmds {
			key := "mm-" + cmd.kind + "-" + id
			glyph := icons.Icon("map-" + cmd.kind)
			active := st.tool == cmd.kind || st.popup == cmd.kind || selMarkKind == cmd.kind
			var btn ui.Element
			if labels {
				btn = st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key(key)).Height(theme.GlassCapsuleBtnSize).PaddingX(theme.Space8).Radius(theme.RadiusPill).AlignItems(ui.Center).Gap(theme.Space4).Cursor(ui.CursorPointer).Label(cmd.label))
				fg := pal.TextSecondary
				if active {
					fg = pal.Accent
					btn.Background(pal.Selected)
				} else if btn.Hovered() {
					btn.Background(pal.Hover)
				}
				btn.Children(func() {
					icons.Draw(c, glyph, theme.IconRow, pal.MonoIconColors(fg))
					ui.Text(c, cmd.label).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
				})
			} else {
				btn = st.mapButton(c, key, glyph, cmd.label, active)
			}
			if btn.Hovered() {
				st.hoverHint = cmd.hint
			}
			if btn.Clicked() {
				st.focusCanvas(c, cb)
				st.hand = false
				st.anchor = btn.Bounds()
				st.ctxDirect = false
				st.addMarker(c.Now(), cmd.kind, cb)
				c.Invalidate()
			}
		}
		mapDivider(c)
		addBtn := st.mapButton(c, "mm-add-topic-"+id, icons.TbPlus, theme.Tr("添加主题", "Add topic"), st.popup == "insert")
		if addBtn.Clicked() {
			if st.popup == "insert" {
				st.resetTools()
			} else {
				st.resetTools()
				st.hand = false
				st.anchor = addBtn.Bounds()
				st.popup = "insert"
			}
			st.focusCanvas(c, cb)
			c.Invalidate()
		}
	})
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
	var totalStripW float32
	var activeLeft, activeW float32
	for i := range st.sheets {
		tw := fallbackLineWidth(st.sheetName(i), theme.FontSmall) + 38
		tw = clampFloat32(tw, 72, maxTabW)
		tabWidths[i] = tw
		if i == st.active {
			activeLeft = totalStripW
			activeW = tw
		}
		totalStripW += tw
		if i > 0 {
			totalStripW += 2
		}
	}
	trailingW := float32(12)
	if !cb.ReadOnly {
		trailingW += 40 // divider + add button
	}
	overflow := totalStripW > room-trailingW && len(st.sheets) > 1
	if overflow {
		trailingW += 30
	}
	barW := min(room, max(96, totalStripW+trailingW))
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
			for i := range st.sheets {
				name := st.sheetName(i)
				key := fmt.Sprintf("mm-sheet-%s-%d", id, i)
				active := i == st.active
				row := ui.Row(c.Key(key)).Size(tabWidths[i], theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill).AlignItems(ui.Center).Shrink(0)
				fg := pal.TextSecondary
				if active {
					row.Background(pal.Selected)
					fg = pal.Text
				} else if row.Hovered() || row.FocusWithin() {
					row.Background(pal.Hover)
				}
				showMore := !cb.ReadOnly && (row.Hovered() || row.FocusWithin() ||
					(st.menuSheetIdx == i && (st.popup == "sheet" || st.popup == "rename" || st.popup == "delete")))
				row.Children(func() {
					// Keep tab switch keyboard-focusable so Tab reveals the "…" menu button.
					padRight := theme.Space8
					if showMore {
						padRight = theme.GlassCapsuleBtnSize
					}
					btn := ui.ButtonBase(c.Key(key+"-switch")).
						Grow(1).Shrink(1).MinWidth(0).FillHeight().
						Radius(theme.RadiusPill).
						Padding(0, padRight, 0, theme.Space8).
						AlignItems(ui.Center).Justify(ui.Start).
						Label(name).Cursor(ui.CursorPointer)
					btn.Children(func() {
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

func (st *BlockState) canvasHint(c *ui.Context, id string, w, h, tabsWidth float32) {
	if st.View != ViewMap || st.popup != "" || st.EditingID != 0 || st.LinkNodeID != 0 || st.FindOpen || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil {
		return
	}
	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}
	if st.noticeText != "" && !st.noticeUntil.IsZero() {
		if now.Before(st.noticeUntil) {
			c.After(st.noticeUntil.Sub(now) + 16*time.Millisecond)
		} else {
			st.noticeText = ""
			st.noticeUntil = time.Time{}
		}
	}

	var text string
	glyph := icons.Icon("map-mouse")
	emphasized := false

	switch {
	case st.panState == "pan":
		glyph = icons.Icon("map-hand")
		emphasized = true
		if st.panRight {
			text = theme.Tr("正在平移，松开右键结束", "Panning · release right button to finish")
		} else {
			text = theme.Tr("正在平移，松开结束", "Panning · release to finish")
		}
	case st.panState == "pressed" || st.panState == "held":
		glyph = icons.Icon("map-hand")
		emphasized = true
		if st.panRight {
			text = theme.Tr("拖动平移，松开打开菜单", "Drag to pan, release for menu")
		} else {
			text = theme.Tr("拖动平移画布", "Drag to pan canvas")
		}
	case st.boxSelectActive():
		glyph = icons.Icon("map-frame")
		emphasized = true
		_, boxSet := st.boxSelectResult(st.BoxAdditive)
		cnt := len(boxSet)
		if cnt == 0 {
			if selID, _ := st.boxSelectResult(st.BoxAdditive); selID != 0 {
				cnt = 1
			}
		}
		text = fmt.Sprintf(theme.Tr("已框选 %d 个主题，松开完成", "%d topics selected · release to finish"), cnt)
	case st.noticeText != "":
		text = st.noticeText
	case st.hoverHint != "":
		text = st.hoverHint
	case st.tool != "":
		glyph = icons.Icon("map-" + st.tool)
		emphasized = true
		switch st.tool {
		case "relation":
			if st.SelectedID != 0 {
				text = theme.Tr("点选目标主题，Esc 取消", "Click destination topic · Esc to cancel")
			} else {
				text = theme.Tr("点选起点，再选择目标主题", "Click source topic, then destination")
			}
		case "summary":
			text = theme.Tr("点选要添加概要的分支", "Click a branch to add summary")
		case "frame":
			text = theme.Tr("点选要添加外框的分支", "Click a branch to add frame")
		default:
			text = theme.Tr("选择主题 · Esc 取消", "Choose a topic · Esc to cancel")
		}
	case st.hand:
		glyph = icons.Icon("map-hand")
		text = theme.Tr("手形工具已开启，左键拖动平移", "Hand tool active · left-drag to pan")
	default:
		text = theme.Tr("右键新建主题，按住拖动平移", "Right-click for menu · hold & drag to pan")
	}

	edge := theme.Space10
	leftEdge := tabsWidth + edge + 8
	rightEdge := w - zoomHUDWidth(w) - edge - 8
	space := rightEdge - leftEdge
	above := space < 244

	// Avoid overlapping the transient fullscreen "Esc to exit" banner with the idle hint.
	idleOnly := !emphasized && st.noticeText == "" && st.hoverHint == "" && !st.hand
	if idleOnly && st.Fullscreen && !st.fsAnimActive && !st.fsEscHintShown {
		return
	}
	// Avoid crowding ultra-compact inline cards with the ambient idle hint when lifted above the bars.
	if above && idleOnly && h < 260 {
		return
	}

	bottom := float32(16)
	if above {
		bottom = 52
	}
	pal := theme.Ocean()
	fg := pal.TextSecondary
	bg := pal.CodeBG.Alpha(0.92)
	if emphasized {
		fg = pal.Accent
		bg = pal.Selected
	}
	pill := ui.Row(c.Key("mm-drag-hint-" + id)).Absolute().Bottom(bottom).IgnoreInput(true)
	if above {
		pill.Left(0).Right(0).Justify(ui.Center)
	} else {
		pill.Left(leftEdge).Width(space).Justify(ui.Center)
	}
	pill.Children(func() {
		badge := ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Padding(theme.Space4, theme.Space10).Radius(theme.RadiusPill).Background(bg)
		if emphasized {
			badge.Border(1, pal.Accent.Alpha(0.28))
		}
		badge.Children(func() {
			if glyph != "" && st.noticeText == "" && st.hoverHint == "" {
				icons.Draw(c, glyph, theme.IconMicro, pal.MonoIconColors(fg))
			}
			ui.Text(c, text).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
		})
	})
}

func (st *BlockState) selectionBarPosition(sel *Node, btnCount int) (float32, float32, bool) {
	lo, hi, top, bottom := sel.X, sel.X+sel.W, sel.Y-sel.H/2, sel.Y+sel.H/2
	multi := st.hasMultiSelect()
	if multi {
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
	width := float32(btnCount)*theme.GlassCapsuleBtnSize + float32(max(btnCount-1, 0))*theme.Space2 + 9 + theme.Space4*2
	x := clampFloat32((left+right-width)/2, 6, max(6, w-width-6))
	minY := float32(6)
	if w < 490 {
		minY = 48
	}
	maxY := max(minY, h-88)
	above := y - 48
	below := b + 42
	if multi {
		below = b + 14
	}
	midY := (y+b)/2 - theme.GlassCapsuleHeight/2
	free := func(xx, yy float32) bool {
		if yy < minY || yy > maxY || xx < 4 || xx+width > w-4 {
			return false
		}
		ok := true
		walkMap(st.Root, func(n *Node) {
			if !ok || !isNodeVisibleInTree(n) || n.ID == st.SelectedID || st.SelectedIDs[n.ID] {
				return
			}
			a, ny := st.Camera.WorldToScreen(n.X, n.Y-n.H/2)
			if a < xx+width && a+n.W*st.Camera.Scale > xx && ny < yy+theme.GlassCapsuleHeight && ny+n.H*st.Camera.Scale > yy {
				ok = false
			}
		})
		return ok
	}
	candidates := [][2]float32{
		{x, above},
		{x - 42, above},
		{x + 42, above},
		{x - 84, above},
		{x + 84, above},
		{x, below},
		{right + 44, midY},
		{left - 44 - width, midY},
		{x, minY},
		{x, maxY},
	}
	for _, pos := range candidates {
		if free(pos[0], pos[1]) {
			return pos[0], pos[1], true
		}
	}
	return x, clampFloat32(above, minY, maxY), true
}

// renderQuickAddButtons draws the two blue "+" buttons beside a single selected topic:
// one on its outward branch edge to add a child, and one below it to add a sibling / central topic.
func (st *BlockState) renderQuickAddButtons(c *ui.Context, id string, sel *Node, cb Callbacks) {
	if sel == nil || cb.ReadOnly || st.hasMultiSelect() || st.Camera.Scale <= 0 {
		return
	}
	w, h := st.LastCanvasW, st.LastCanvasH
	left, top := st.Camera.WorldToScreen(sel.X, sel.Y-sel.H/2)
	right, bot := st.Camera.WorldToScreen(sel.X+sel.W, sel.Y+sel.H/2)
	cx := (left + right) * 0.5
	cy := (top + bot) * 0.5
	minY := float32(16)
	if w < 490 {
		minY = 52
	}
	maxY := h - 56

	pal := theme.Ocean()
	drawAdd := func(key string, x, y float32, tip, shortcut string, onClick func()) {
		if x < 16 || x > w-16 || y < minY || y > maxY {
			return
		}
		const hitSize float32 = 32
		const dotSize float32 = 22
		btn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key(key)).
			Absolute().Left(x-hitSize/2).Top(y-hitSize/2).Size(hitSize, hitSize).
			Center().Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(tip))
		bui.TooltipShortcut(c, btn, tip, shortcut)
		hov := btn.Hovered() || btn.Pressed()
		circle := dotSize
		if hov {
			circle = 24
		}
		btn.Children(func() {
			dot := ui.Box(c).Size(circle, circle).Radius(theme.RadiusPill).
				Background(pal.Accent).Border(2, pal.CodeBG).Center()
			if btn.Pressed() {
				dot.Background(pal.Accent.Mix(pal.Text, 0.16))
			}
			dot.Children(func() {
				icons.Draw(c, icons.TbPlus, theme.IconMicro, pal.MonoIconColors(pal.Paper))
			})
		})
		if btn.Clicked() {
			st.resetTools()
			onClick()
			c.Invalidate()
		}
	}

	dir := sel.Dir
	if dir == 0 {
		dir = 1
	}
	childX := right + 20
	if dir < 0 {
		childX = left - 20
	}
	if sel.Folded && len(sel.Children) > 0 {
		fb := nodeFoldBadgeAtScale(sel, st.Camera.Scale, false)
		fx0, _ := st.Camera.WorldToScreen(fb.x, fb.cy)
		fx1, _ := st.Camera.WorldToScreen(fb.x+fb.w, fb.cy)
		if dir >= 0 {
			childX = max(childX, fx1+18)
		} else {
			childX = min(childX, fx0-18)
		}
	}
	drawAdd("mm-qadd-child-"+id, childX, cy, theme.Tr("添加子主题", "Add child topic"), "Tab", func() {
		st.opAddChild(cb)
	})

	sibTip := theme.Tr("添加同级主题", "Add sibling topic")
	if sel.IsTopic() {
		sibTip = theme.Tr("新建中心主题", "New central topic")
	}
	drawAdd("mm-qadd-sibling-"+id, cx, bot+20, sibTip, "↵", func() {
		st.opAddSibling(cb)
	})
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
	barW := float32(btnCount)*theme.GlassCapsuleBtnSize + float32(btnCount-1)*theme.Space2 + 9 + theme.Space4*2
	minY := float32(6)
	if w < 490 {
		minY = 48
	}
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
		styleBtn := st.mapButton(c, "mm-mb-style-"+id, icons.Icon("map-brush"), styleLbl, st.popup == shape.Kind && !st.focusField)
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
	if cb.ReadOnly && mode != "ctx-blank" && mode != "zoom" && mode != "sheets" {
		return
	}
	closePanel := func() { st.resetTools(); st.focusCanvas(c, cb); c.Invalidate() }

	spec := bui.PlaceBelow(st.anchor)
	switch mode {
	case "ctx-blank", "ctx-node", "ctx-mark":
		if st.ctxDirect {
			spec = bui.PlaceAtPoint(st.anchor.X, st.anchor.Y)
		} else {
			spec = bui.PlaceBelow(st.anchor)
		}
	case "sheet", "delete", "sheets", "zoom", "style":
		spec = bui.PlaceAbove(st.anchor)
	case "rename":
		spec = bui.PlaceAbove(st.anchor)
	}

	// --- Right-click blank canvas menu ---
	if mode == "ctx-blank" {
		var items []bui.MenuItemSpec
		if !cb.ReadOnly {
			plus := icons.TbPlus
			items = append(items, bui.MenuItemSpec{
				ID:    id + "-ctx-new-topic",
				Label: theme.Tr("新建中心主题", "New central topic"),
				Icon:  &plus,
				OnClick: func() {
					wx, wy := st.ctxWorldX, st.ctxWorldY
					st.resetTools()
					st.opAddTopicAt(wx, wy, cb)
					c.Invalidate()
				},
			})
		}
		fitIcon := icons.Icon("map-fit")
		handIcon := icons.Icon("map-hand")
		handLbl := theme.Tr("切换到手形工具", "Switch to hand tool")
		if st.hand {
			handLbl = theme.Tr("切换到选择", "Switch to select")
		}
		items = append(items,
			bui.MenuItemSpec{
				ID:       id + "-ctx-fit",
				Label:    theme.Tr("适配画布", "Fit canvas"),
				Icon:     &fitIcon,
				Shortcut: mmShortcutLabel("⌘0", "Ctrl+0"),
				OnClick: func() {
					st.FitCanvas()
					closePanel()
				},
			},
			bui.MenuItemSpec{
				ID:    id + "-ctx-hand",
				Label: handLbl,
				Icon:  &handIcon,
				OnClick: func() {
					st.hand = !st.hand
					closePanel()
				},
			},
		)
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-ctx-blank", Spec: spec, Width: bui.MenuPx(212), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Insert menu from top "+" button ---
	if mode == "insert" {
		n := st.selectedNode()
		plus := icons.TbPlus
		childIcon := icons.Icon("map-child")
		sibIcon := icons.Icon("map-sibling")
		items := []bui.MenuItemSpec{
			{
				ID:    id + "-ins-root",
				Label: theme.Tr("新建中心主题", "New central topic"),
				Icon:  &plus,
				OnClick: func() {
					st.resetTools()
					st.opAddTopic(nil, false, cb)
					c.Invalidate()
				},
			},
			{
				ID:       id + "-ins-child",
				Label:    theme.Tr("添加子主题", "Add child topic"),
				Icon:     &childIcon,
				Shortcut: "Tab",
				Disabled: n == nil,
				OnClick: func() {
					st.resetTools()
					st.opAddChild(cb)
					c.Invalidate()
				},
			},
			{
				ID:       id + "-ins-sibling",
				Label:    theme.Tr("添加同级主题", "Add sibling topic"),
				Icon:     &sibIcon,
				Shortcut: "↵",
				Disabled: n == nil || n.IsTopic(),
				OnClick: func() {
					st.resetTools()
					st.opAddSibling(cb)
					c.Invalidate()
				},
			},
		}
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-insert", Spec: spec, Width: bui.MenuPx(212), Items: items, OnDismiss: closePanel})
		return
	}

	// --- Right-click node menu (and selection bar "…" menu) ---
	if mode == "ctx-node" {
		n := st.selectedNode()
		if n == nil {
			closePanel()
			return
		}
		single := !st.hasMultiSelect()
		var items []bui.MenuItemSpec
		if single {
			childIcon := icons.Icon("map-child")
			sibIcon := icons.Icon("map-sibling")
			sibLbl := theme.Tr("添加同级主题", "Add sibling topic")
			if n.IsTopic() {
				sibLbl = theme.Tr("新建中心主题", "New central topic")
			}
			editIcon := icons.Pencil
			linkIcon := icons.TbLink
			linkLbl := theme.Tr("添加链接", "Add link")
			if strings.TrimSpace(n.Link) != "" {
				linkLbl = theme.Tr("编辑链接", "Edit link")
			}
			items = append(items,
				bui.MenuItemSpec{
					ID: id + "-node-child", Label: theme.Tr("添加子主题", "Add child topic"), Icon: &childIcon, Shortcut: "Tab",
					OnClick: func() { st.resetTools(); st.opAddChild(cb); c.Invalidate() },
				},
				bui.MenuItemSpec{
					ID: id + "-node-sibling", Label: sibLbl, Icon: &sibIcon, Shortcut: "↵",
					OnClick: func() { st.resetTools(); st.opAddSibling(cb); c.Invalidate() },
				},
				bui.MenuItemSpec{Separator: true},
				bui.MenuItemSpec{
					ID: id + "-node-edit", Label: theme.Tr("编辑主题", "Edit topic"), Icon: &editIcon, Shortcut: "F2",
					OnClick: func() { st.resetTools(); st.beginEdit(n, false); c.Invalidate() },
				},
				bui.MenuItemSpec{
					ID: id + "-node-link", Label: linkLbl, Icon: &linkIcon, Shortcut: mmShortcutLabel("⌘L", "Ctrl+L"),
					OnClick: func() { st.resetTools(); st.beginLinkEdit(n); c.Invalidate() },
				},
			)
		}
		allTask := true
		for _, itemNode := range st.selection() {
			allTask = allTask && itemNode.Task != nil
		}
		taskLbl := theme.Tr("设为任务", "Set as task")
		if allTask {
			taskLbl = theme.Tr("取消任务", "Remove task")
		}
		taskIcon := icons.Todo
		items = append(items, bui.MenuItemSpec{
			ID: id + "-node-task", Label: taskLbl, Icon: &taskIcon, Shortcut: mmShortcutLabel("⌘⌥T", "Ctrl+Alt+T"),
			OnClick: func() { st.toggleTasks(cb); closePanel() },
		})
		if single && len(n.Children) > 0 {
			foldIcon := icons.FoldAll
			foldLbl := theme.Tr("折叠分支", "Collapse branch")
			if n.Folded {
				foldIcon = icons.UnfoldAll
				foldLbl = theme.Tr("展开分支", "Expand branch")
			}
			items = append(items, bui.MenuItemSpec{
				ID: id + "-node-fold", Label: foldLbl, Icon: &foldIcon, Shortcut: theme.Tr("空格", "Space"),
				OnClick: func() { st.opToggleFold(); closePanel() },
			})
		}
		brushIcon := icons.Icon("map-brush")
		items = append(items, bui.MenuItemSpec{
			ID: id + "-node-style", Label: theme.Tr("主题样式", "Topic style"), Icon: &brushIcon,
			OnClick: func() {
				st.popup = "style"
				st.markID = ""
				c.Invalidate()
			},
		})
		delIcon := icons.Trash
		items = append(items,
			bui.MenuItemSpec{Separator: true},
			bui.MenuItemSpec{
				ID: id + "-node-del", Label: theme.Tr("删除所选", "Delete selected"), Icon: &delIcon, Shortcut: "⌫", Danger: true,
				OnClick: func() {
					st.resetTools()
					st.opDeleteWithNotice(c.Now(), cb)
					st.focusCanvas(c, cb)
					c.Invalidate()
				},
			},
		)
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-ctx-node", Spec: spec, Width: bui.MenuPx(218), Items: items, OnDismiss: closePanel})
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
		if m.Kind != "frame" {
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
		brushIcon := icons.Icon("map-brush")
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

	// --- Zoom percentage popup menu ---
	if mode == "zoom" {
		plus := icons.TbPlus
		minus := icons.TbMinus
		reset := icons.Diagram
		fitIcon := icons.Icon("map-fit")
		items := []bui.MenuItemSpec{
			{ID: id + "-zm-in", Label: theme.Tr("放大", "Zoom in"), Icon: &plus, Shortcut: mmShortcutLabel("⌘+", "Ctrl+="), OnClick: func() { st.ZoomBy(1.2); closePanel() }},
			{ID: id + "-zm-out", Label: theme.Tr("缩小", "Zoom out"), Icon: &minus, Shortcut: mmShortcutLabel("⌘−", "Ctrl+-"), OnClick: func() { st.ZoomBy(1.0 / 1.2); closePanel() }},
			{ID: id + "-zm-100", Label: theme.Tr("实际大小", "Actual size"), Icon: &reset, Shortcut: "100%", OnClick: func() { st.ResetZoom(); closePanel() }},
			{ID: id + "-zm-fit", Label: theme.Tr("适配画布", "Fit canvas"), Icon: &fitIcon, Shortcut: mmShortcutLabel("⌘0", "Ctrl+0"), OnClick: func() { st.FitCanvas(); closePanel() }},
		}
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-zoom-menu", Spec: spec, Width: bui.MenuPx(196), Items: items, OnDismiss: closePanel})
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
			items = append(items, bui.MenuItemSpec{
				ID:      fmt.Sprintf("%s-sheets-%d", id, idx),
				Label:   name,
				Icon:    &icon,
				Checked: idx == st.active,
				OnClick: func() {
					st.sheetAction("go", idx, cb)
					closePanel()
				},
			})
		}
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-sheets-menu", Spec: spec, Width: bui.MenuPx(220), Items: items, OnDismiss: closePanel})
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
			add("left", theme.Tr("向左移动", "Move left"), icons.ArrowLeft, i == 0)
			add("right", theme.Tr("向右移动", "Move right"), icons.ArrowRight, i+1 == len(st.sheets))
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
									Height(btnH).Grow(1).Width(0).Radius(theme.RadiusSM).
									Center().Cursor(ui.CursorPointer).Label(names[idx])
								if idx == style {
									btn.Background(pal.Selected).Border(1.2, pal.Accent)
								} else if btn.Hovered() {
									btn.Background(pal.Hover)
								}
								bui.Tooltip(c, btn, names[idx])
								btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
									box := ui.Rect{X: r.X + 5, Y: r.Y + 5, W: r.W - 10, H: r.H - 10}
									if mode == "frame" {
										box.H = max(20, r.H-24)
									}
									k := idx
									if mode == "frame" {
										k = []int{3, 7, 1}[idx]
									}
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
									if mode == "frame" {
										capSpan := ui.Span{Text: names[idx], Size: theme.FontMicro, Weight: theme.WeightControl, Color: pal.TextSecondary}
										cw, _ := p.MeasureText(0, capSpan)
										p.RichText(r.X+(r.W-cw)/2, box.Y+box.H+3, 0, capSpan)
									}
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
						if mode != "style" {
							remBtn := st.mapButton(c, id+"-remove", icons.Trash, theme.Tr("移除标记", "Remove annotation"), false)
							if remBtn.Clicked() {
								st.editAppearance(-1, -1, "delete", cb)
								closePanel()
							}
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
