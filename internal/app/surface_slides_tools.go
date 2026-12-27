package app

import (
	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type slidePageDrag struct {
	deck  *slideDeck
	index int
}

func (w *slideDeck) slideDropTarget(c *ui.Context, s *TabSurface, button ui.Element, index int) {
	button.Drag(slidePageDrag{w, index})
	if button.Dragging() {
		button.Opacity(theme.DraggingOpacity)
	}
	position := func(from int) (int, bool) {
		after := from < index
		if _, y, over := button.PointerPosition(); over && button.Bounds().H > 0 {
			if offset := y - button.Bounds().H/2; offset > 1 || offset < -1 {
				after = offset > 0
			}
		}
		to := index
		if after {
			to++
		}
		if from < to {
			to--
		}
		return to, after
	}
	if src, ok := ui.DragOver[slidePageDrag](button); ok && src.deck == w && src.index != index {
		if to, after := position(src.index); to != src.index {
			accent := theme.Ocean().Accent
			button.DrawOver(func(p *ui.Painter, r ui.Rect) {
				y := r.Y
				if after {
					y += r.H
				}
				p.Line(r.X, y, r.X+r.W, y, theme.Space2, accent)
			})
		}
	}
	if src, ok := ui.Drop[slidePageDrag](button); ok && src.deck == w && src.index != index {
		to, _ := position(src.index)
		w.movePage(s, src.index, to)
		c.Invalidate()
	}
}

func (w *slideDeck) fillObject(s *TabSurface, o *slideObject, ink string) {
	if !w.editEnabled(s) || o == nil || o.node.Local != "sp" {
		return
	}
	s.queueOfficeLayout(func(e *office.Editor) {
		sp := e.Ensure(o.node, "p:spPr", "style", "txBody", "extLst")
		for _, name := range []string{"solidFill", "noFill", "gradFill", "pattFill", "grpFill"} {
			e.Delete(sp.Child(name))
		}
		fill := "a:solidFill"
		if ink == "" {
			fill = "a:noFill"
		}
		child := e.Ensure(sp, fill, "ln", "effectLst", "effectDag", "scene3d", "sp3d", "extLst")
		if ink != "" {
			e.SetAttr(e.Append(child, "a:schemeClr"), "val", ink)
		}
	}, nil)
}

func (w *slideDeck) actions(s *TabSurface, o *slideObject, svc ui.Services) []bui.MenuItemSpec {
	var items []bui.MenuItemSpec
	row := func(id, zh, en string, disabled bool, fn func()) {
		items = append(items, bui.MenuItemSpec{ID: "slide-" + id, Label: theme.Tr(zh, en), Disabled: disabled, OnClick: fn})
	}
	if o != nil && w.mode == 0 {
		row("front", "置于顶层", "Bring to front", false, func() { w.layerObject(s, o, true) })
		row("back", "置于底层", "Send to back", false, func() { w.layerObject(s, o, false) })
		row("center", "水平居中", "Center horizontally", o.lockedMove, func() { r := o.box; r.X = (w.width - r.W) / 2; w.setBounds(s, o, r, false) })
		row("middle", "垂直居中", "Center vertically", o.lockedMove, func() { r := o.box; r.Y = (w.height - r.H) / 2; w.setBounds(s, o, r, false) })
		if !o.lockedRotate {
			row("rotate", "向右旋转 90°", "Rotate right 90°", false, func() { w.setBounds(s, o, o.box, true) })
		}
		if o.node.Local == "sp" && o.node.Child("spPr").Child("blipFill") == nil {
			items = append(items, bui.MenuItemSpec{Separator: true})
			row("accent", "填充主题色", "Fill with theme accent", false, func() { w.fillObject(s, o, "accent1") })
			row("no-fill", "无填充", "No fill", false, func() { w.fillObject(s, o, "") })
		}
		row("delete", "删除对象", "Delete object", false, func() { w.deleteObject(s, o) })
		items[len(items)-1].Danger = true
		items = append(items, bui.MenuItemSpec{Separator: true})
	}
	row("insert-text", "插入文本框", "Insert text box", false, func() { w.insertObject(s, "text") })
	row("paste-picture", "粘贴图片", "Paste picture", false, func() { w.pastePicture(s, svc) })
	row("insert-table", "插入 3 × 3 表格", "Insert 3 × 3 table", false, func() { w.insertTable(s) })
	row("insert-rect", "插入矩形", "Insert rectangle", false, func() { w.insertObject(s, "rect") })
	row("insert-oval", "插入椭圆", "Insert ellipse", false, func() { w.insertObject(s, "ellipse") })
	row("insert-triangle", "插入三角形", "Insert triangle", false, func() { w.insertObject(s, "triangle") })
	if len(w.pages) > 1 {
		items = append(items, bui.MenuItemSpec{Separator: true})
		row("previous", "幻灯片前移", "Move slide earlier", w.current == 0, func() { w.movePage(s, w.current, w.current-1) })
		row("next", "幻灯片后移", "Move slide later", w.current+1 == len(w.pages), func() { w.movePage(s, w.current, w.current+1) })
	}
	return items
}

func (w *slideDeck) objectMenu(s *TabSurface, el ui.Element, o *slideObject, svc ui.Services) {
	bui.ContextMenu(el, func(m *ui.Menu) {
		if !w.editEnabled(s) {
			return
		}
		for _, a := range w.actions(s, o, svc) {
			if a.Separator {
				m.Separator()
				continue
			}
			item := m.Item(a.Label).Disabled(a.Disabled)
			if a.Danger {
				item.Danger()
			}
			if item.Chosen() {
				w.selectObject(s, o, nil)
				a.OnClick()
			}
		}
	})
}

func (w *slideDeck) tools(c *ui.Context, s *TabSurface, width float32) {
	if !w.editEnabled(s) {
		return
	}
	o := w.selectedObject()
	step := theme.HeightCompact + theme.Space4
	if width >= 2*step {
		if officeButton(c, "slide-new-text", icons.Text, theme.Tr("插入文本框", "Insert text box")) {
			w.insertObject(s, "text")
		}
	}
	id, icon, label := "slide-tools", icons.Plus, theme.Tr("插入与排列", "Insert and arrange")
	if o != nil {
		icon, label = icons.More, theme.Tr("排列与插入", "Arrange and insert")
		if width >= 3*step && officeButton(c, "slide-delete-object", icons.Trash, theme.Tr("删除对象", "Delete object")) {
			w.deleteObject(s, o)
		}
	}
	s.office.menuButton(c, id, icon, label, false, func() []bui.MenuItemSpec {
		return w.actions(s, o, c.Services())
	})
}
