package app

import (
	"math"
	"strconv"
	"strings"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type wordGraphic struct {
	node, frame   *office.Node
	image         string
	chart, inline bool
	index         int
	box           ui.Rect
}

// A DrawingML extent is in EMUs (9,525 per DIP at 96 dpi). Pagination
// uses the size in the file, never decoding the images of hidden pages.
func wordGraphicFor(n *office.Node, width, z float32) (wordGraphic, bool) {
	g := wordGraphic{node: n, image: n.Find("blip").Attr("embed"), chart: n.Find("chart") != nil, inline: true}
	if g.image == "" {
		g.image = n.Find("imagedata").RelID()
	}
	if g.image == "" && !g.chart {
		return g, false
	}
	g.frame = n.Child("inline")
	if a := n.Child("anchor"); a != nil {
		g.frame = a
		g.inline = false
	}
	ext := g.frame.Child("extent")
	x, y := float32(wordInt(ext, "cx"))/9525, float32(wordInt(ext, "cy"))/9525
	if x <= 0 || y <= 0 {
		x, y = 192, 128
	}
	scale := z
	if g.inline {
		scale = min(z, width/x)
	}
	g.box = ui.Rect{W: x * scale, H: y * scale}
	return g, true
}

func wordAnchorPosition(n *office.Node, origin, margin, total, near, far, extent, z float32) float32 {
	if n == nil {
		return origin
	}
	size := total - near - far
	switch n.Attr("relativeFrom") {
	case "page":
		origin, size = 0, total
	case "margin":
		origin = margin
	case "column":
		origin = near
	case "leftMargin", "topMargin":
		origin, size = 0, near
	case "rightMargin", "bottomMargin":
		origin, size = total-far, far
	}
	if a := n.Child("align"); a != nil {
		switch a.Text {
		case "center":
			return origin + (size-extent)*.5
		case "bottom", "right", "outside":
			return origin + size - extent
		}
	}
	if pos := n.Child("posOffset"); pos != nil {
		emu, _ := strconv.ParseInt(strings.TrimSpace(pos.Text), 10, 32)
		origin += z * float32(emu) / 9525
	}
	return origin
}

type wordObjectDrag struct {
	target                  uint64
	origin                  ui.Point
	dx, dy                  float32
	active, cancel, outside bool
}

// A gesture updates only the preview until release, producing one undo
// entry and no partially written layout if the OS cancels a press.
func (d *wordObjectDrag) update(c *ui.Context, el ui.Element, point officePointer) (dx, dy float32, commit bool) {
	x, y, held := el.Dragged()
	if held {
		if d.target != el.ID() {
			*d = wordObjectDrag{target: el.ID(), origin: ui.Point{X: point.X - x, Y: point.Y - y}}
		}
		d.outside = point.outside
		if !d.outside {
			d.dx, d.dy = point.X-d.origin.X, point.Y-d.origin.Y
		}
		if d.dx*d.dx+d.dy*d.dy >= 9 {
			d.active = true
		}
		if d.active && c.Shortcut(0, ui.KeyEscape) {
			d.cancel = true
		}
		if d.active && !d.cancel {
			if x != 0 || y != 0 {
				c.Invalidate()
			}
			return d.dx, d.dy, false
		}
	} else if d.target == el.ID() {
		_, _, release := el.DragEnded()
		dx, dy, commit = d.dx, d.dy, d.active && release && !d.cancel && !d.outside && !el.PressCanceled()
		*d = wordObjectDrag{}
		if commit {
			return dx, dy, true
		}
	}
	return 0, 0, false
}

func (w *wordDocument) drawObject(c *ui.Context, s *TabSurface, page *wordPage, part wordPiece, box wordBox, g wordGraphic) {
	r := g.box
	y := box.Y + box.text.format.before + r.Y
	if g.inline && (y < part.offset || y >= part.offset+part.height) || !g.inline && (part.offset > 0 || part.start > 0) {
		return
	}
	row := &w.rows[part.row]
	r.X += part.area.left + box.X + box.text.format.left
	r.Y = part.top + y - part.offset
	if !g.inline {
		r = g.at(page, part.column, part.anchorY)
	}
	r.X = max(0, min(r.X, page.width-r.W))
	r.Y = max(0, min(r.Y, page.height-r.H))
	original := r
	if r.W < 1 || r.H < 1 {
		return
	}
	label := theme.Tr("图片", "Picture")
	if g.chart {
		label = theme.Tr("图表", "Chart")
	}
	if alt := g.frame.Child("docPr").Attr("descr"); alt != "" {
		label += " " + structureExcerpt(alt)
	}
	lock := g.frame.Child("docPr").Attr("hidden")
	if lock == "1" || lock == "true" {
		return
	}
	locked := g.frame.Attr("locked")
	editable := g.frame.Child("extent") != nil && s.office.pkg.Editable(box.node) && locked != "1" && locked != "true"
	noSize, noMove := !editable, !editable || row.para == nil || row.block.Parent() != w.body
	for _, tag := range []string{"graphicFrameLocks", "picLocks"} {
		n := g.frame.Find(tag)
		noSize = noSize || n.Attr("noResize") == "1" || n.Attr("noResize") == "true"
		noMove = noMove || n.Attr("noMove") == "1" || n.Attr("noMove") == "true"
	}
	el := ui.Box(c).Absolute().ZIndex(2).Label(label)
	if v := g.frame.Attr("behindDoc"); v == "1" || v == "true" {
		el.ZIndex(-1)
	}
	if editable {
		el.Role(ui.RoleButton).KeepFocus()
		if !noMove {
			el.Cursor(ui.CursorGrab)
			dx, dy, commit := w.drag.update(c, el, w.pointer)
			if dx != 0 || dy != 0 {
				r.X = max(0, min(r.X+dx, page.width-r.W))
				r.Y = max(0, min(r.Y+dy, page.height-r.H))
				el.Cursor(ui.CursorGrabbing)
				if commit && (original.X != r.X || original.Y != r.Y) {
					s.office.selected = box.node
					s.queueOfficeLayout(func(e *office.Editor) { g.move(e, r, page.scale) }, nil)
				}
			}
		}
		if el.Clicked() {
			// Saving invalidates the page and its row cache. Finish only after
			// the last piece has been drawn, like clicks on another paragraph.
			s.office.submit = true
			w.picked = g.node
			w.pickedAt, w.pickedScale = r, page.scale
			s.office.selected = box.node
			c.Invalidate()
		}
	} else {
		el.IgnoreInput(true)
	}
	marked := el.Hovered() || el.Pressed() || w.picked == g.node && s.office.selected == box.node
	el.Children(func() {
		if !noSize {
			size := theme.Space16
			grip := ui.Box(c).Absolute().Right(-size/2).Bottom(-size/2).Size(size, size).Center().ZIndex(3).
				Cursor(ui.CursorResizeNWSE).KeepFocus().Label(theme.Tr("拖动调整大小", "Drag to resize"))
			dx, dy, commit := w.drag.update(c, grip, w.pointer)
			if dx != 0 || dy != 0 {
				factor := 1 + (dx*r.W+dy*r.H)/(r.W*r.W+r.H*r.H)
				limit := min((page.width-r.X)/r.W, (page.height-r.Y)/r.H)
				if g.inline {
					limit = min(limit, (box.W-box.text.format.left-box.text.format.right)/r.W)
				}
				factor = max(min(1, theme.Space24/min(r.W, r.H)), min(factor, limit))
				r.W, r.H = r.W*factor, r.H*factor
				if commit && factor != 1 {
					s.office.selected = box.node
					s.queueOfficeLayout(func(e *office.Editor) { g.resize(e, r, page.scale) }, nil)
				}
			}
			if marked || grip.Hovered() || grip.Pressed() {
				marked = true
				grip.Children(func() {
					ui.Box(c).Size(theme.Space10, theme.Space10).Radius(theme.RadiusXS).Border(1, theme.Ocean().Paper).Background(theme.Ocean().Accent).IgnoreInput(true)
				})
			}
		}
		frame := ui.Box(c).Absolute().Left(0).Top(0).Size(r.W, r.H).IgnoreInput(true)
		frame.Children(func() {
			if g.chart && s.drawOfficeChart(c, g.node, ui.Rect{W: r.W, H: r.H}) {
				return
			}
			if img := s.office.image(g.node.Part, g.image); img != nil {
				ui.Image(c, img).Size(r.W, r.H).Fit(ui.Contain)
			} else {
				ui.Text(c, label).TextColor(theme.Ocean().TextSecondary).FontSize(theme.FontSmall).SingleLine().MaxWidth(r.W)
			}
		})
		if marked {
			ui.Box(c).Absolute().Left(0).Top(0).Size(r.W, r.H).IgnoreInput(true).Border(1, theme.Ocean().Accent)
		}
	})
	el.Left(r.X).Top(r.Y).Size(r.W, r.H)
}

func wordEMU(dip, z float32) string {
	return strconv.FormatInt(int64(math.Round(float64(dip/z)*9525)), 10)
}

func (g wordGraphic) resize(e *office.Editor, r ui.Rect, z float32) {
	for _, ext := range []*office.Node{g.frame.Child("extent"), g.frame.Find("xfrm").Child("ext")} {
		if ext == nil {
			continue
		}
		e.SetAttr(ext, "cx", wordEMU(r.W, z))
		e.SetAttr(ext, "cy", wordEMU(r.H, z))
	}
}

func (g wordGraphic) move(e *office.Editor, r ui.Rect, z float32) {
	g.position(e, r, z, "wrapNone")
}

func (g wordGraphic) position(e *office.Editor, r ui.Rect, z float32, wrap string) {
	a := g.frame
	if a.Local == "inline" {
		// Free placement in Word requires a floating anchor. Rename in place
		// so the drawing's original media, crop and extension data survive.
		e.Rename(a, "wp:anchor")
		for _, name := range []string{"behindDoc", "locked"} {
			e.SetAttr(a, name, "0")
		}
		for _, name := range []string{"layoutInCell", "allowOverlap"} {
			e.SetAttr(a, name, "1")
		}
		e.SetAttr(a, "relativeHeight", "251658240")
		wordSetWrap(e, a, wrap)
	}
	e.SetAttr(a, "simplePos", "0")
	simple := e.Ensure(a, "wp:simplePos", "positionH", "positionV", "extent")
	e.SetAttr(simple, "x", "0")
	e.SetAttr(simple, "y", "0")
	place := func(axis string, offset float32) {
		pos := e.Ensure(a, axis, "extent")
		e.SetAttr(pos, "relativeFrom", "page")
		e.Delete(pos.Child("align"))
		e.SetText(e.Ensure(pos, "wp:posOffset"), wordEMU(offset, z))
	}
	place("wp:positionH", r.X)
	place("wp:positionV", r.Y)
}

func wordSetWrap(e *office.Editor, a *office.Node, wrap string) {
	for _, key := range []string{"wrapNone", "wrapSquare", "wrapTopAndBottom", "wrapThrough", "wrapTight"} {
		if key != wrap {
			e.Delete(a.Child(key))
		}
	}
	mode := e.Ensure(a, "wp:"+wrap, "docPr", "cNvGraphicFramePr", "graphic")
	if wrap == "wrapSquare" {
		e.SetAttr(mode, "wrapText", "bothSides")
	}
}
