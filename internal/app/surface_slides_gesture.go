package app

import (
	"math"
	"strconv"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Dragged reports deltas in the target's axes, already transformed through
// the zoomed paper. Keep all geometry in points until writing the XML.
type slideGesture struct {
	target                          uint64
	origin                          ui.Point
	object                          *slideObject
	dx, dy                          float32
	preview                         ui.Rect
	outside                         bool
	started, canceled, snapX, snapY bool
}

func slideVector(x, y, degrees float32) (float32, float32) {
	if degrees == 0 {
		return x, y
	}
	sn, cs := math.Sincos(float64(degrees) * math.Pi / 180)
	return x*float32(cs) - y*float32(sn), x*float32(sn) + y*float32(cs)
}

func (w *slideDeck) bounded(r ui.Rect, angle float32) ui.Rect {
	// Keep at least a small grab area on the paper, including for a shape
	// that was deliberately placed partly outside it.
	sn, cs := math.Sincos(float64(angle) * math.Pi / 180)
	a, b := float32(math.Abs(cs)), float32(math.Abs(sn))
	width, height := a*r.W+b*r.H, b*r.W+a*r.H
	x, y := min(width, w.width, 12), min(height, w.height, 12)
	r.X = max(x-(width+r.W)/2, min(w.width-x+(width-r.W)/2, r.X))
	r.Y = max(y-(height+r.H)/2, min(w.height-y+(height-r.H)/2, r.Y))
	return r
}

func (w *slideDeck) updateGesture(hx, hy, angle float32, mods ui.Modifiers) {
	d := &w.gesture
	o := d.object
	r := o.box
	d.snapX, d.snapY = false, false
	if hx == 0 && hy == 0 {
		x, y := slideVector(d.dx, d.dy, angle)
		r.X += x
		r.Y += y
		if mods&ui.Alt == 0 {
			tol := min(8, 4/max(0.1, w.scale))
			if mid := (w.width - r.W) / 2; r.X >= mid-tol && r.X <= mid+tol && x != 0 {
				r.X = mid
				d.snapX = true
			}
			if mid := (w.height - r.H) / 2; r.Y >= mid-tol && r.Y <= mid+tol && y != 0 {
				r.Y = mid
				d.snapY = true
			}
		}
		d.preview = w.bounded(r, o.angle)
		return
	}
	dw, dh := d.dx*hx, d.dy*hy
	// Corners keep pictures and groups proportional. Edges resize ordinary
	// shapes on one axis. Shift constrains a free corner to its current ratio.
	minW, minH := min(r.W, 6), min(r.H, 6)
	dw = max(minW-r.W, min(dw, max(4*w.width, r.W)-r.W))
	dh = max(minH-r.H, min(dh, max(4*w.height, r.H)-r.H))
	if o.lockedAspect || hx != 0 && hy != 0 && (o.node.Local == "pic" || o.node.Local == "grpSp" || mods&ui.Shift != 0) {
		delta := dw / r.W
		if math.Abs(float64(dh/r.H)) > math.Abs(float64(delta)) {
			delta = dh / r.H
		}
		delta = max(minW/r.W-1, minH/r.H-1, min(delta, max(4*w.width/r.W-1, 0), max(4*w.height/r.H-1, 0)))
		dw, dh = r.W*delta, r.H*delta
	}
	// Move the centre by half the local change so the opposite corner stays
	// stationary in page space, even when the object is rotated.
	cx, cy := slideVector(hx*dw/2, hy*dh/2, o.angle)
	if !o.lockedMove {
		r.X += cx - dw/2
		r.Y += cy - dh/2
	}
	r.W += dw
	r.H += dh
	d.preview = w.bounded(r, o.angle)
}

// A paragraph keeps its normal click-to-edit action. A drag on that same
// text moves its containing shape; never open an editor on the drop frame.
func (w *slideDeck) track(c *ui.Context, s *TabSurface, el ui.Element, o *slideObject, p *office.Node, hx, hy, angle float32) {
	if o == nil || !w.editEnabled(s) {
		return
	}
	move := hx == 0 && hy == 0
	if move {
		if !o.lockedMove && p == nil {
			el.Cursor(ui.CursorGrab)
		}
		if p == nil && el.Clicked() && !w.gesture.started {
			if s.finishOfficeEdit() {
				w.selectObject(s, o, nil)
				c.Invalidate()
			}
		} else if p != nil && s.office.next == p && !w.gesture.started {
			w.selectObject(s, o, p)
		}
		w.objectMenu(s, el, o, c.Services())
	}
	if move && o.lockedMove || !move && o.lockedSize {
		return
	}
	dx, dy, held := el.Dragged()
	d := &w.gesture
	if held {
		// A native pointer can leave and re-enter the window without sending
		// every intervening move. Measure from the original grab on the stable
		// paper instead of summing deltas from a moving, rotated element.
		axes := angle
		if !move {
			axes = o.angle
		}
		if d.target != el.ID() || d.object != o {
			x, y := slideVector(dx, dy, axes)
			*d = slideGesture{target: el.ID(), object: o, preview: o.box, origin: ui.Point{X: w.pointer.X - x, Y: w.pointer.Y - y}}
		}
		d.outside = w.pointer.outside
		if d.canceled || d.outside {
			return
		}
		d.dx, d.dy = slideVector(w.pointer.X-d.origin.X, w.pointer.Y-d.origin.Y, -axes)
		if !d.started && (d.dx*d.dx+d.dy*d.dy)*w.scale*w.scale >= 9 {
			d.started = true
			w.selectObject(s, o, p)
		}
		if d.started {
			w.updateGesture(hx, hy, angle, c.Modifiers())
			if move {
				el.Cursor(ui.CursorGrabbing)
			}
			if dx != 0 || dy != 0 {
				c.Invalidate()
			}
		}
	} else if d.target == el.ID() && d.object == o {
		if d.started {
			if _, _, released := el.DragEnded(); released && !d.canceled && !d.outside && !el.PressCanceled() {
				w.setBounds(s, o, d.preview, false)
			}
			s.office.next = nil
			c.Invalidate()
		}
		*d = slideGesture{}
	}
}

func (w *slideDeck) objectKeys(c *ui.Context, s *TabSurface) {
	if !s.shortcutsAllowed || w.panel.dropdownOpen() || s.office.format.menu != "" || s.office.find.open || s.office.show.confirm {
		return
	}
	if w.panel.pathDrag.key != 0 {
		return
	}
	if d := &w.gesture; d.target != 0 {
		if d.started && c.Shortcut(0, ui.KeyEscape) {
			d.canceled = true
			d.preview = d.object.box
			d.snapX, d.snapY = false, false
			c.Invalidate()
		}
		return
	}
	if c.FocusTakesText() || s.office.active != nil {
		return
	}
	o := w.selectedObject()
	if o == nil {
		return
	}
	mods := c.Modifiers()
	if mods&^ui.Shift != 0 {
		return
	}
	step := float32(1)
	if mods&ui.Shift != 0 {
		step = 10
	}
	r := o.box
	switch {
	case c.Shortcut(0, ui.KeyEscape):
		w.clearObject()
		s.office.selected = nil
		c.Invalidate()
		return
	case c.Shortcut(0, ui.KeyDelete) || c.Shortcut(0, ui.KeyBackspace):
		w.deleteObject(s, o)
		return
	case c.Shortcut(0, ui.KeyEnter):
		if p := s.office.selected; p != nil && s.office.pkg.Editable(p) {
			s.office.next = p
		}
		return
	case o.lockedMove:
		return
	case c.Shortcut(mods, ui.KeyLeft):
		r.X -= step
	case c.Shortcut(mods, ui.KeyRight):
		r.X += step
	case c.Shortcut(mods, ui.KeyUp):
		r.Y -= step
	case c.Shortcut(mods, ui.KeyDown):
		r.Y += step
	default:
		return
	}
	w.setBounds(s, o, w.bounded(r, o.angle), false)
}

// Scale all table cells or children of a group against the same preview.
func (w *slideDeck) previewShape(shape *slideShape) slideShape {
	item := *shape
	if d := &w.gesture; d.started && !d.canceled && d.object == shape.object {
		original, preview := d.object.box, d.preview
		sx, sy := float32(1), float32(1)
		if original.W > 0 {
			sx = preview.W / original.W
		}
		if original.H > 0 {
			sy = preview.H / original.H
		}
		dx := shape.box.X - original.X + (shape.box.W-original.W)/2
		dy := shape.box.Y - original.Y + (shape.box.H-original.H)/2
		dx, dy = slideVector(dx, dy, -d.object.angle)
		dx, dy = slideVector(dx*sx, dy*sy, d.object.angle)
		item.box.W, item.box.H = shape.box.W*sx, shape.box.H*sy
		item.box.X, item.box.Y = preview.X+(preview.W-item.box.W)/2+dx, preview.Y+(preview.H-item.box.H)/2+dy
	}
	return item
}

func (w *slideDeck) drawSelection(c *ui.Context, s *TabSurface) {
	o := w.selectedObject()
	if o == nil || !w.editEnabled(s) || w.mode != 0 {
		return
	}
	r := o.box
	unit := 1 / max(w.scale, 0.001)
	pal := theme.Ocean()
	if d := &w.gesture; d.started && d.object == o && !d.canceled {
		r = d.preview
		if d.snapX {
			ui.Box(c).Absolute().Left((w.width - unit) / 2).Top(0).Height(w.height).Width(unit).Background(pal.Accent).IgnoreInput(true)
		}
		if d.snapY {
			ui.Box(c).Absolute().Top((w.height - unit) / 2).Left(0).Width(w.width).Height(unit).Background(pal.Accent).IgnoreInput(true)
		}
	}
	// Border and handles are siblings of the clipped contents, so resizing
	// starts on either side of the outline and never changes text padding.
	ui.Box(c.Key("slide-selection")).Absolute().Left(r.X).Top(r.Y).Size(max(r.W, unit), max(r.H, unit)).
		Rotate(o.angle).PassThrough().Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Fill().Border(1.5*unit, pal.Accent).IgnoreInput(true)
		if o.lockedSize {
			return
		}
		for i, h := range []struct {
			x, y   float32
			cursor ui.Cursor
		}{
			{-1, -1, ui.CursorResizeNWSE}, {1, -1, ui.CursorResizeNESW}, {-1, 1, ui.CursorResizeNESW}, {1, 1, ui.CursorResizeNWSE},
			{-1, 0, ui.CursorResizeEW}, {1, 0, ui.CursorResizeEW}, {0, -1, ui.CursorResizeNS}, {0, 1, ui.CursorResizeNS},
		} {
			if o.lockedMove && (h.x < 0 || h.y < 0) {
				continue
			}
			if (h.x == 0 || h.y == 0) && (o.lockedAspect || h.x == 0 && r.W < 36*unit || h.y == 0 && r.H < 36*unit) && w.gesture.target == 0 {
				continue
			}
			hit := theme.Space16 * unit
			// Leave the centre of even a tiny icon available for moving.
			dx := h.x * max(0, hit/2-r.W/4)
			dy := h.y * max(0, hit/2-r.H/4)
			grip := ui.Box(c.Key("slide-handle-"+strconv.Itoa(i))).Absolute().
				Left(r.W*(h.x+1)/2-hit/2+dx).Top(r.H*(h.y+1)/2-hit/2+dy).Size(hit, hit).Center().Cursor(h.cursor)
			w.track(c, s, grip, o, nil, h.x, h.y, 0)
			grip.Children(func() {
				dot := min(theme.Space8*unit, max(theme.Space4*unit, min(r.W, r.H)*.35))
				ui.Box(c).Absolute().Left((hit-dot)/2-dx).Top((hit-dot)/2-dy).Size(dot, dot).Background(pal.Paper).
					Border(1.5*unit, pal.Accent).Radius(theme.Space2 * unit).IgnoreInput(true)
			})
		}
	})
}
