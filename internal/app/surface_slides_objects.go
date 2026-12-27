package app

import (
	"errors"
	"math"
	"strconv"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// A table has many painted cells, a group has many shapes, but each is
// positioned by one transform in the slide's top-level shape tree.
type slideObject struct {
	node, source                                       *office.Node
	id, name                                           string
	box                                                ui.Rect
	angle                                              float32
	lockedMove, lockedSize, lockedAspect, lockedRotate bool
}

func (v *slideCanvas) addObject(n, xf *office.Node, box ui.Rect) *slideObject {
	// Never edit a master, a layout, or only one branch of AlternateContent.
	if n.Parent() == nil || n.Parent().Local != "spTree" || box.W < 0 || box.H < 0 || box.W+box.H <= 0 || box.W+box.H > 1e6 {
		return nil
	}
	meta := n.Find("cNvPr")
	id := meta.Attr("id")
	if id == "" {
		return nil
	}
	nv := meta.Parent()
	locks := slideFirst(nv.Find("spLocks"), nv.Find("picLocks"), nv.Find("graphicFrameLocks"), nv.Find("grpSpLocks"), nv.Find("cxnSpLocks"))
	if slideOn(locks.Attr("noSelect")) {
		return nil
	}
	o := &slideObject{node: n, source: xf, id: id, name: meta.Attr("name"), box: box,
		angle:        slideNumber(xf, "rot", 0) / 60000,
		lockedMove:   slideOn(locks.Attr("noMove")),
		lockedSize:   slideOn(locks.Attr("noResize")) || box.W == 0 || box.H == 0,
		lockedRotate: slideOn(locks.Attr("noRot")) || n.Local == "graphicFrame",
		lockedAspect: slideOn(locks.Attr("noChangeAspect"))}
	v.objects = append(v.objects, o)
	return o
}

func (w *slideDeck) clearObject() {
	w.selected = ""
	w.gesture = slideGesture{}
}

func (w *slideDeck) restore(previous officeContent) {
	old, ok := previous.(*slideDeck)
	if !ok || old.current < 0 || old.current >= len(old.pages) {
		return
	}
	w.mode = old.mode
	w.panel.open = old.panel.open
	w.panel.index = old.panel.index
	next := min(old.current, len(w.pages)-1)
	for i, p := range w.pages {
		if p.root.Part == old.pages[old.current].root.Part {
			w.selected = old.selected
			next = i
			break
		}
	}
	w.current = next
	w.rail.ScrollIntoView(next)
}

func (w *slideDeck) selectedObject() *slideObject {
	if w.selected != "" && w.current < len(w.pages) {
		if canvas := w.pages[w.current].canvas; canvas != nil {
			for _, o := range canvas.objects {
				if o.id == w.selected {
					return o
				}
			}
		}
	}
	return nil
}

func (w *slideDeck) editEnabled(s *TabSurface) bool {
	return s.office.content == w && !s.office.pkg.ReadOnly && !s.office.legacy && !s.office.playing
}

// Outline selections and undo can restore a paragraph without visiting the
// object on the canvas. Follow it back to its top-level shape or group.
func (w *slideDeck) syncSelection(p *office.Node) {
	if p == nil || p.Part != w.pages[w.current].root.Part {
		return
	}
	for n := p; n != nil; n = n.Parent() {
		if parent := n.Parent(); parent != nil && parent.Local == "spTree" {
			w.selected = n.Find("cNvPr").Attr("id")
			return
		}
	}
}

func (w *slideDeck) selectObject(s *TabSurface, o *slideObject, p *office.Node) {
	if p == nil {
		if w.selected == o.id && s.office.selected != nil {
			return
		}
		p = o.node.Find("p")
		if w.panel.open && p != nil && s.office.text(p) == "" {
			// A shape's empty text placeholder is not the animation target.
			p = nil
		}
	}
	w.selected = o.id
	s.office.selected = p
}

func slideUnits(value float32) string {
	return strconv.FormatInt(int64(math.Round(float64(value)*12700)), 10)
}

func (o *slideObject) transform(e *office.Editor) *office.Node {
	n := o.node
	var xf *office.Node
	switch n.Local {
	case "graphicFrame":
		xf = e.Ensure(n, "p:xfrm", "graphic", "extLst")
	case "grpSp":
		xf = n.Child("grpSpPr").Child("xfrm")
	default:
		prop := e.Ensure(n, "p:spPr", "style", "txBody", "extLst")
		xf = e.Ensure(prop, "a:xfrm", "prstGeom", "custGeom", "noFill", "solidFill", "gradFill", "blipFill", "pattFill", "grpFill", "ln", "effectLst", "effectDag", "scene3d", "sp3d", "extLst")
	}
	if xf != o.source {
		// Instantiating a placeholder on a slide must not alter the master or
		// silently lose a reflected/rotated transform inherited from its layout.
		for _, k := range []string{"flipH", "flipV", "rot"} {
			if x := o.source.Attr(k); x != "" {
				e.SetAttr(xf, k, x)
			}
		}
	}
	return xf
}

func (o *slideObject) writeBounds(e *office.Editor, r ui.Rect, turn bool) {
	xf := o.transform(e)
	if xf == nil {
		e.Fail(errors.New(theme.Tr("无法定位对象。", "Cannot locate this object.")))
		return
	}
	off := e.Ensure(xf, "a:off", "ext", "chOff", "chExt")
	ext := e.Ensure(xf, "a:ext", "chOff", "chExt")
	for _, field := range []struct {
		node            *office.Node
		key             string
		value, previous float32
	}{
		{off, "x", r.X, o.box.X}, {off, "y", r.Y, o.box.Y}, {ext, "cx", r.W, o.box.W}, {ext, "cy", r.H, o.box.H},
	} {
		if field.value != field.previous || field.node.Attr(field.key) == "" {
			e.SetAttr(field.node, field.key, slideUnits(field.value))
		}
	}
	if turn {
		angle := int64(slideNumber(o.source, "rot", 0))
		e.SetAttr(xf, "rot", strconv.FormatInt((angle+90*60000)%(360*60000), 10))
	}
	if o.node.Local != "graphicFrame" || r.W == o.box.W && r.H == o.box.H {
		return
	}
	// PowerPoint also reads table column widths and row heights directly.
	// Round cumulative edges, so the last edge still lands on the new extent.
	tbl := o.node.Find("tbl")
	scaleGrid := func(nodes []*office.Node, key string, extent float32) {
		total := float64(0)
		for _, n := range nodes {
			total += max(1, float64(slideNumber(n, key, 1)))
		}
		pos, prev := float64(0), int64(0)
		for _, n := range nodes {
			pos += max(1, float64(slideNumber(n, key, 1)))
			edge := int64(math.Round(pos / total * float64(extent) * 12700))
			e.SetAttr(n, key, strconv.FormatInt(max(1, edge-prev), 10))
			prev = edge
		}
	}
	if r.W != o.box.W {
		scaleGrid(tbl.Child("tblGrid").All("gridCol"), "w", r.W)
	}
	if r.H != o.box.H {
		scaleGrid(tbl.All("tr"), "h", r.H)
	}
}

func (w *slideDeck) setBounds(s *TabSurface, o *slideObject, box ui.Rect, turn bool) {
	if !w.editEnabled(s) || o == nil || box == o.box && !turn || turn && o.lockedRotate {
		return
	}
	if turn {
		box = w.bounded(box, o.angle+90)
	}
	s.queueOfficeLayout(func(e *office.Editor) { o.writeBounds(e, box, turn); o.followConnections(e, box, turn) }, nil)
}

func (w *slideDeck) addObject(s *TabSurface, title string, rect ui.Rect, edit bool, build func(*office.Editor, *office.Node, string, string, ui.Rect)) {
	if !w.editEnabled(s) {
		return
	}
	tree := slideTree(w.pages[w.current].root)
	if tree == nil {
		return
	}
	nextID := uint64(1)
	for _, m := range tree.Descendants("cNvPr") {
		id, _ := strconv.ParseUint(m.Attr("id"), 10, 32)
		nextID = max(nextID, id+1)
	}
	id := strconv.FormatUint(nextID, 10)
	rect.X, rect.Y = (w.width-rect.W)/2, (w.height-rect.H)/2
	if last := w.selectedObject(); last != nil && last.box.W == rect.W && last.box.H == rect.H {
		if last.box.X+rect.W+18 <= w.width && last.box.Y+rect.H+18 <= w.height {
			rect.X, rect.Y = last.box.X+18, last.box.Y+18
		}
	}
	s.queueOfficeLayout(func(e *office.Editor) {
		if nextID > math.MaxUint32 {
			e.Fail(errors.New(theme.Tr("当前幻灯片无法添加更多对象。", "Cannot add another object to this slide.")))
			return
		}
		build(e, tree, id, title+" "+id, rect)
	}, func(content officeContent) {
		deck := content.(*slideDeck)
		deck.mode = 0
		deck.selected = id
		for _, n := range slideTree(deck.pages[deck.current].root).Children {
			if n.Find("cNvPr").Attr("id") == id {
				p := n.Find("p")
				s.office.selected = p
				if edit {
					s.office.next = p
				}
				break
			}
		}
	})
}

func (w *slideDeck) layerObject(s *TabSurface, o *slideObject, front bool) {
	if !w.editEnabled(s) || o == nil {
		return
	}
	tree := slideTree(w.pages[w.current].root)
	before := tree.Child("extLst")
	var first, last *office.Node
	for _, n := range tree.Children {
		switch n.Local {
		case "nvGrpSpPr", "grpSpPr", "extLst":
			continue
		}
		if first == nil {
			first = n
		}
		last = n
	}
	if front && o.node == last || !front && o.node == first {
		return
	}
	if !front {
		before = first
	}
	s.queueOfficeLayout(func(e *office.Editor) { e.Move(o.node, tree, before) }, nil)
}

func (w *slideDeck) deleteObject(s *TabSurface, o *slideObject) {
	if !w.editEnabled(s) || o == nil {
		return
	}
	root := w.pages[w.current].root
	s.queueOfficeLayout(func(e *office.Editor) {
		ids := map[string]bool{}
		for _, meta := range o.node.Descendants("cNvPr") {
			ids[meta.Attr("id")] = true
		}
		// A missing target can invalidate the timing tree in PowerPoint. Do not
		// silently remove a build, connector, or an animation with the shape.
		for _, kind := range []string{"spTgt", "bldP", "bldDgm", "bldOleChart", "bldGraphic", "stCxn", "endCxn"} {
			for _, ref := range root.Descendants(kind) {
				if ids[ref.Attr("spid")] || ids[ref.Attr("id")] {
					if slideInside(ref, o.node) {
						continue
					}
					e.Fail(errors.New(theme.Tr("请先在动画窗格移除对象动画，或解除连接线关联。", "Remove the effects in the animation pane or disconnect the attached lines first.")))
					return
				}
			}
		}
		e.Delete(o.node)
	}, func(content officeContent) { content.(*slideDeck).clearObject(); s.office.selected = nil })
}

func (w *slideDeck) movePage(s *TabSurface, from, to int) {
	if !w.editEnabled(s) || from == to || from < 0 || from >= len(w.pages) || to < 0 || to >= len(w.pages) {
		return
	}
	s.queueOfficeLayout(func(e *office.Editor) {
		if e.MoveSlide(from, to) != nil {
			e.Fail(errors.New(theme.Tr("分节信息与幻灯片不匹配，无法安全换序。", "Slide order conflicts with the section list.")))
		}
	}, nil)
}

func slideInside(n, parent *office.Node) bool {
	for ; n != nil; n = n.Parent() {
		if n == parent {
			return true
		}
	}
	return false
}

// Connector transforms store both endpoints in addition to the attachment
// IDs. Transform the attached endpoint with its shape and leave the other
// endpoint stationary, including when the moving shape is a group.
func (o *slideObject) followConnections(e *office.Editor, box ui.Rect, turn bool) {
	tree := o.node.Parent()
	ids := map[string]bool{o.id: true}
	if o.node.Local == "grpSp" {
		for _, n := range o.node.Descendants("cNvPr") {
			ids[n.Attr("id")] = true
		}
	}
	for _, line := range tree.Descendants("cxnSp") {
		if line == o.node || slideInside(line, o.node) {
			continue
		}
		props := line.Child("nvCxnSpPr").Child("cNvCxnSpPr")
		start, end := ids[props.Child("stCxn").Attr("id")], ids[props.Child("endCxn").Attr("id")]
		if !start && !end {
			continue
		}
		xf := line.Child("spPr").Child("xfrm")
		off, ext := xf.Child("off"), xf.Child("ext")
		if off == nil || ext == nil || line.Parent() != tree || slideOn(props.Child("cxnSpLocks").Attr("noMove")) || slideOn(props.Child("cxnSpLocks").Attr("noResize")) {
			e.Fail(errors.New(theme.Tr("连接线已锁定或位于另一个组合内，无法安全移动。", "A connector is locked or inside a separate group.")))
			return
		}
		ww, hh := slidePoints(ext, "cx", 0), slidePoints(ext, "cy", 0)
		cx, cy := slidePoints(off, "x", 0)+ww/2, slidePoints(off, "y", 0)+hh/2
		if slideOn(xf.Attr("flipH")) {
			ww = -ww
		}
		if slideOn(xf.Attr("flipV")) {
			hh = -hh
		}
		dx, dy := slideVector(ww/2, hh/2, slideNumber(xf, "rot", 0)/60000)
		project := func(x, y float32, move bool) (float32, float32) {
			if !move {
				return x, y
			}
			u, v := slideVector(x-o.box.X-o.box.W/2, y-o.box.Y-o.box.H/2, -o.angle)
			if o.box.W > 0 {
				u *= box.W / o.box.W
			}
			if o.box.H > 0 {
				v *= box.H / o.box.H
			}
			angle := o.angle
			if turn {
				angle += 90
			}
			u, v = slideVector(u, v, angle)
			return u + box.X + box.W/2, v + box.Y + box.H/2
		}
		x1, y1 := project(cx-dx, cy-dy, start)
		x2, y2 := project(cx+dx, cy+dy, end)
		e.RemoveAttr(xf, "rot")
		e.SetAttr(xf, "flipH", strconv.FormatBool(x1 > x2))
		e.SetAttr(xf, "flipV", strconv.FormatBool(y1 > y2))
		e.SetAttr(off, "x", slideUnits(min(x1, x2)))
		e.SetAttr(off, "y", slideUnits(min(y1, y2)))
		e.SetAttr(ext, "cx", slideUnits(max(x2-x1, x1-x2)))
		e.SetAttr(ext, "cy", slideUnits(max(y2-y1, y1-y2)))
	}
}
