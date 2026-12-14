package mindmap

import (
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"fmt"
	"github.com/egoist/mygo/ui"
	"strings"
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
	return st.keepCanvasButtonFocus(c, bui.IconButton(c, glyph, bui.IconButtonOptions{ID: key, Label: label, Tooltip: label, Size: theme.GlassCapsuleBtnSize, IconSize: theme.IconRow, Radius: theme.RadiusPill, Active: active}))
}
func (st *BlockState) structureTools(c *ui.Context, id string, labels bool, cb Callbacks) {
	pal := theme.Ocean()
	row := mapBar(ui.Row(c.Key("mm-structure-" + id)))
	row.Children(func() {
		for _, cmd := range []struct{ kind, label string }{{"relation", theme.Tr("关联线", "Relation")}, {"summary", theme.Tr("概要", "Summary")}, {"frame", theme.Tr("外框", "Frame")}} {
			key := "mm-" + cmd.kind + "-" + id
			glyph := icons.Icon("map-" + cmd.kind)
			active := st.tool == cmd.kind || st.popup == cmd.kind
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
			if btn.Clicked() {
				st.focusCanvas(c, cb)
				st.hand = false
				st.anchor = btn.Bounds()
				st.addMarker(cmd.kind, cb)
				c.Invalidate()
			}
		}
		mapDivider(c)
		if st.mapButton(c, "mm-add-root-"+id, "tb-plus", theme.Tr("新建中心主题", "New central topic"), false).Clicked() {
			st.resetTools()
			st.hand = false
			st.opAddTopic(nil, false, cb)
			c.Invalidate()
		}
	})
}
func (st *BlockState) renderTabs(c *ui.Context, id string, w float32, cb Callbacks) {
	if len(st.sheets) == 0 {
		return
	}
	pad := theme.Space10
	limit := w - 210
	if w < 430 {
		limit = w - 140
	}
	tabW := min(float32(112), max(72, limit-44))
	width := min(limit, tabW*float32(len(st.sheets))+46)
	bar := mapBar(ui.Row(c.Key("mm-tabs-" + id)).Absolute().Left(pad).Bottom(pad).Width(max(90, width)))
	bar.Children(func() {
		strip := ui.ScrollHorizontal(c.Key("mm-sheets-" + id)).Grow(1).Shrink(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Scrollbars(false).TrackScroll(&st.tabScroll)
		strip.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputScroll && ev.DY != 0 && st.tabScroll.MaxX > 0 {
				st.tabScroll.X = clampFloat32(st.tabScroll.X+ev.DY, 0, st.tabScroll.MaxX)
				return true
			}
			return false
		})
		strip.Children(func() {
			for i := range st.sheets {
				name := st.sheetName(i)
				key := fmt.Sprintf("mm-sheet-%s-%d", id, i)
				active := i == st.active
				row := ui.Row(c.Key(key)).Size(tabW, theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill).AlignItems(ui.Center).Shrink(0)
				pal := theme.Ocean()
				fg := pal.TextSecondary
				if active {
					row.Background(pal.Selected)
					fg = pal.Text
				} else if row.Hovered() {
					row.Background(pal.Hover)
				}
				row.Children(func() {
					btn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key(key+"-switch")).Grow(1).Shrink(1).MinWidth(0).FillHeight().PaddingX(theme.Space8).AlignItems(ui.Center).Label(name).Cursor(ui.CursorPointer))
					btn.Children(func() {
						ui.Text(c, name).SingleLine().Ellipsis("…").FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).Shrink(1).MinWidth(0)
					})
					if btn.Clicked() {
						st.sheetAction("go", i, cb)
						st.focusCanvas(c, cb)
						c.Invalidate()
					}
					if !cb.ReadOnly && (row.Hovered() || active && (st.popup == "sheet" || st.popup == "rename" || st.popup == "delete")) {
						more := st.mapButton(c, key+"-more", icons.More, theme.Tr("画布操作", "Sheet actions"), false)
						if more.Clicked() {
							st.sheetAction("go", i, cb)
							st.anchor = more.Bounds()
							st.popup = "sheet"
							c.Invalidate()
						}
					}
				})
			}
		})
		if !cb.ReadOnly {
			mapDivider(c)
			if st.mapButton(c, "mm-sheet-add-"+id, icons.TbPlus, theme.Tr("新建画布", "New sheet"), false).Clicked() {
				st.sheetAction("new", st.active, cb)
				st.tabScroll.ScrollTo(tabW*float32(st.active), 0, ui.Animation{})
				c.Invalidate()
			}
		}
	})
}
func (st *BlockState) canvasHint(c *ui.Context, id string, w float32) {
	var text string
	switch {
	case st.Panning:
		text = theme.Tr("正在平移，松开结束", "Panning · release to finish")
	case st.hand:
		text = theme.Tr("手形工具 · 左键拖动平移", "Hand · drag to pan")
	case st.tool == "siblings":
		text = theme.Tr("请选择相邻的同级主题", "Select adjacent siblings")
	case st.tool == "relation" && st.SelectedID != 0:
		text = theme.Tr("选择终点 · Esc 取消", "Choose destination · Esc to cancel")
	case st.tool != "":
		text = theme.Tr("选择主题 · Esc 取消", "Choose a topic · Esc to cancel")
	case st.boxSelectActive():
		text = theme.Tr("框选主题，松开完成", "Release to select")
	case st.effectiveCfg().ShowHints && st.LastCanvasFocused && w >= 800:
		text = theme.Tr("按住右键拖动平移", "Right-drag to pan")
	}
	if text == "" {
		return
	}
	bottom := float32(18)
	if w < 800 {
		bottom = 52
	}
	pal := theme.Ocean()
	ui.Row(c.Key("mm-drag-hint-" + id)).Absolute().Left(0).Right(0).Bottom(bottom).Center().IgnoreInput(true).Children(func() {
		ui.Text(c, text).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine().Background(pal.CodeBG).Padding(theme.Space4, theme.Space8).Radius(theme.RadiusPill)
	})
}
func (st *BlockState) selectionBarPosition(sel *Node) (float32, float32, bool) {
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
	width := float32(138)
	if len(sel.Children) > 0 {
		width += 30
	}
	if st.hasMultiSelect() {
		width = 80
	}
	x := clampFloat32((left+right-width)/2, 6, w-width-6)
	minY := float32(6)
	if w < 490 {
		minY = 48
	}
	above := y - 48
	free := func(x, y float32) bool {
		if y < minY || y > h-88 || x < 4 || x+width > w-4 {
			return false
		}
		ok := true
		walkMap(st.Root, func(n *Node) {
			if !ok || !isNodeVisibleInTree(n) {
				return
			}
			a, b := st.Camera.WorldToScreen(n.X, n.Y-n.H/2)
			if a < x+width && a+n.W*st.Camera.Scale > x && b < y+36 && b+n.H*st.Camera.Scale > y {
				ok = false
			}
		})
		return ok
	}
	for _, pos := range [][2]float32{{x, above}, {x, b + 12}, {right + 30, (y+b)/2 - 18}, {left - 30 - width, (y+b)/2 - 18}, {x, minY}, {x, h - 90}} {
		if free(pos[0], pos[1]) {
			return pos[0], pos[1], true
		}
	}
	return x, clampFloat32(above, minY, h-88), true
}
func (st *BlockState) showTools(c *ui.Context, id string, cb Callbacks) {
	mode := st.popup
	if mode == "" || cb.ReadOnly {
		return
	}
	closePanel := func() { st.resetTools(); st.focusCanvas(c, cb); c.Invalidate() }
	spec := bui.PlaceAbove(st.anchor)
	if mode != "sheet" && mode != "style" {
		spec = bui.PlaceBelow(st.anchor)
	}
	if mode == "sheet" || mode == "delete" {
		i := st.active
		var items []bui.MenuItemSpec
		add := func(op, label string, glyph icons.Icon, off bool) {
			items = append(items, bui.MenuItemSpec{ID: id + "-sheet-" + op, Label: label, Icon: &glyph, Disabled: off, Danger: op == "delete" || op == "confirm", OnClick: func() {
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
					st.tabScroll.ScrollTo(float32(st.active)*112, 0, ui.Animation{})
					closePanel()
				}
				c.Invalidate()
			}})
		}
		if mode == "delete" {
			add("delete", theme.Tr("确认删除画布", "Confirm deletion"), icons.Trash, false)
			add("cancel", theme.Tr("取消", "Cancel"), icons.Close, false)
		} else {
			add("rename", theme.Tr("重命名", "Rename"), icons.Pencil, false)
			add("copy", theme.Tr("创建副本", "Duplicate"), icons.Copy, false)
			add("left", theme.Tr("向左移动", "Move left"), icons.ArrowLeft, i == 0)
			add("right", theme.Tr("向右移动", "Move right"), icons.ArrowRight, i+1 == len(st.sheets))
			add("confirm", theme.Tr("删除画布", "Delete sheet"), icons.Trash, len(st.sheets) == 1)
		}
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-" + mode, Spec: spec, Width: bui.MenuPx(184), Items: items, OnDismiss: closePanel})
		return
	}
	pal := theme.Ocean()
	h := float32(224)
	if mode == "rename" {
		h = 104
	}
	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{ID: id + "-workspace-" + mode, Spec: spec, Width: bui.MenuPx(272), EstHeight: bui.MenuPx(h), OnClose: closePanel, Focusable: true}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		panel.Children(func() {
			col := ui.Column(c).FillWidth().Padding(theme.Space8).Gap(theme.Space8)
			col.Children(func() {
				var style, tone int
				var selected bool
				if mode == "style" {
					for _, n := range st.selection() {
						if !selected {
							style, tone = n.Decor.Style, n.Decor.Tone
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
					walkMap(st.Root, func(n *Node) {
						for _, m := range n.Decor.Marks {
							if m.ID == st.markID {
								style, tone = m.Style, m.Tone
							}
						}
					})
				}
				if mode == "rename" || mode == "summary" || mode == "relation" {
					label := theme.Tr("画布名称", "Sheet name")
					if mode == "summary" {
						label = theme.Tr("概要", "Summary")
					}
					if mode == "relation" {
						label = theme.Tr("关联说明", "Relation label")
					}
					ui.Text(c, label).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Text)
					row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space4)
					row.Children(func() {
						frame, input := bui.TextInput(c, &st.draft, bui.TextInputOptions{ID: id + "-workspace-input", Label: label, Placeholder: label})
						frame.Grow(1).Shrink(1).MinWidth(0)
						input.Bind(&st.field)
						if st.focusField {
							input.Focus()
							st.focusField = false
						}
						ok := st.mapButton(c, id+"-apply", icons.Check, theme.Tr("确定", "Apply"), false)
						if (input.Submitted() && !input.Composing() || ok.Clicked()) && (mode == "relation" || strings.TrimSpace(st.draft) != "") {
							if mode == "rename" {
								st.sheetAction("rename", st.active, cb)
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
					ui.Text(c, theme.Tr("预设样式", "Presets")).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Text)
					names := []string{theme.Tr("默认", "Default"), theme.Tr("浅底", "Tint"), theme.Tr("填色", "Solid"), theme.Tr("虚线", "Dashed"), theme.Tr("胶囊", "Pill"), theme.Tr("直角填色", "Square fill"), theme.Tr("圆角描边", "Round outline"), theme.Tr("直角描边", "Square outline")}
					if mode == "frame" {
						names = []string{theme.Tr("虚线", "Dashed"), theme.Tr("实线", "Solid"), theme.Tr("浅底", "Tint")}
					}
					for j := 0; j < len(names); j += 4 {
						ui.Row(c).FillWidth().Gap(theme.Space4).Children(func() {
							for i := j; i < min(j+4, len(names)); i++ {
								btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-preset-%d", id, i))).Height(theme.HeightControl).Grow(1).Width(0).Radius(theme.RadiusSM).Center().Cursor(ui.CursorPointer).Label(names[i])
								if i == style {
									btn.Border(1, pal.Accent)
								} else if btn.Hovered() {
									btn.Background(pal.Hover)
								}
								bui.Tooltip(c, btn, names[i])
								btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
									r.X += 5
									r.Y += 5
									r.W -= 10
									r.H -= 10
									col := pal.TextSecondary
									if tone > 0 && tone <= 6 {
										col = pal.MindMapBranchColors()[tone-1]
									}
									k := i
									if mode == "frame" {
										k = []int{3, 7, 1}[i]
									}
									if k > 0 {
										paintPreset(p, r, k, col, pal, 1)
									}
									fg := pal.Text
									if solidPreset(k) {
										fg = pal.Paper
									}
									span := ui.Span{Text: "Aa", Size: theme.FontSmall, Weight: theme.WeightControl, Color: fg}
									w, h := p.MeasureText(0, span)
									p.RichText(r.X+(r.W-w)/2, r.Y+(r.H-h)/2, 0, span)
								})
								if btn.Clicked() {
									st.editAppearance(i, -1, "", cb)
								}
							}
						})
					}
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, theme.Tr("颜色", "Color")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
					if st.mapButton(c, id+"-inherit", icons.TbReset, theme.Tr("跟随分支", "Inherit branch color"), tone == 0).Clicked() {
						st.editAppearance(-1, 0, "", cb)
					}
					if mode != "style" && st.mapButton(c, id+"-remove", icons.Trash, theme.Tr("移除标记", "Remove annotation"), false).Clicked() {
						st.editAppearance(-1, -1, "delete", cb)
						closePanel()
					}
				})
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
					for i, color := range pal.MindMapBranchColors() {
						label := fmt.Sprintf(theme.Tr("分支色 %d", "Branch color %d"), i+1)
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-tone-%d", id, i))).Size(theme.HeightCompact, theme.HeightCompact).Background(pal.Paper.Mix(color, .26)).Radius(theme.RadiusMD).Center().Cursor(ui.CursorPointer).Label(label)
						if tone == i+1 || btn.Hovered() {
							btn.Border(1, color)
						}
						if tone == i+1 {
							btn.Children(func() { icons.Draw(c, icons.Check, theme.IconAction, pal.MonoIconColors(pal.Text)) })
						}
						if btn.Clicked() {
							st.editAppearance(-1, i+1, "", cb)
						}
					}
				})
			})
		})
	})
}
