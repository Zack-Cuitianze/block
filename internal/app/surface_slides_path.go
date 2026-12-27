package app

import (
	"math"
	"slices"
	"strconv"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type slideMotionSample struct {
	ui.Point
	length float32
}

// Measure distances on the real slide. A short segment, a long one and a
// curve can then share the same speed. M starts a disconnected subpath.
func motionSamples(points []office.MotionPoint, width, height float32) []slideMotionSample {
	var samples []slideMotionSample
	var cur, start ui.Point
	var length float32
	add := func(x, y float32, move bool) {
		if !move {
			length += float32(math.Hypot(float64((x-cur.X)*width), float64((y-cur.Y)*height)))
		}
		cur = ui.Point{X: x, Y: y}
		samples = append(samples, slideMotionSample{cur, length})
	}
	for i := 0; i < len(points); i++ {
		p := points[i]
		switch p.Command {
		case 'C':
			q, r, from := points[i+1], points[i+2], cur
			for j := 1; j <= 24; j++ {
				t := float32(j) / 24
				u := 1 - t
				add(u*u*u*from.X+3*u*u*t*p.X+3*u*t*t*q.X+t*t*t*r.X, u*u*u*from.Y+3*u*u*t*p.Y+3*u*t*t*q.Y+t*t*t*r.Y, false)
			}
			i += 2
		case 'M':
			add(p.X, p.Y, true)
			start = cur
		case 'Z':
			add(start.X, start.Y, false)
		default:
			add(p.X, p.Y, false)
		}
	}
	return samples
}

func motionAt(path []slideMotionSample, t float32) ui.Point {
	if len(path) == 0 {
		return ui.Point{}
	}
	d := t * path[len(path)-1].length
	i, _ := slices.BinarySearchFunc(path, d, func(p slideMotionSample, l float32) int {
		if p.length < l {
			return -1
		}
		if p.length > l {
			return 1
		}
		return 0
	})
	if i == 0 {
		return path[0].Point
	}
	if i >= len(path) || t == 1 {
		return path[len(path)-1].Point
	}
	a, b := path[i-1], path[i]
	f := (d - a.length) / (b.length - a.length)
	return ui.Point{X: a.X + (b.X-a.X)*f, Y: a.Y + (b.Y-a.Y)*f}
}

func editedMotion(points []office.MotionPoint) string {
	return office.FormatMotionPath(points)
}

type slidePathDrag struct {
	key      uint64
	from     ui.Point
	canceled bool
}

// Handle offsets are relative to the shape center, in unscaled slide units.
// A drag only writes the path once on release, as one undoable edit.
func (w *slideDeck) drawMotion(c *ui.Context, s *TabSurface, frame ui.Element, scale float32) {
	o := w.selectedObject()
	if o == nil || scale <= 0 {
		return
	}
	r := o.box
	if d := &w.gesture; d.started && d.object == o && !d.canceled {
		r = d.preview
	}
	unit := 1 / scale
	a := &w.panel
	if !a.open || a.index < 0 || a.index >= len(w.timeline().Effects) {
		return
	}
	effects := w.timeline().Effects
	fx := effects[a.index]
	if fx.Target != o.id || fx.Kind != "motion" || !fx.PathEditable || !fx.TimingEditable {
		return
	}
	points := office.MotionPath(fx.Path)
	if len(points) < 2 {
		return
	}
	pal := theme.Ocean()
	x, y := r.X+r.W/2, r.Y+r.H/2
	hit := theme.Space16 * unit
	if len(points) <= 128 {
		// A path can continue even beyond the viewport. In that case draw
		// a proxy inside its edge. Keep the original point untouched unless
		// the user actually drags the proxy.
		cw, ch := c.Size()
		b := frame.Bounds()
		left, top := -b.X*unit, -b.Y*unit
		right, bottom := left+cw*unit, top+ch*unit
		if w.viewport.W > 0 && w.viewport.H > 0 {
			mx, my := (w.viewport.W*unit-w.width)/2, (w.viewport.H*unit-w.height)/2
			left, top, right, bottom = -mx, -my, w.width+mx, w.height+my
		}
		for i, p := range points {
			if p.Command == 'Z' {
				continue
			}
			cx, cy := x+p.X*w.width, y+p.Y*w.height
			hx := max(left+hit/2, min(right-hit/2, cx))
			hy := max(top+hit/2, min(bottom-hit/2, cy))
			handle := ui.Box(c.Key("ppt-motion-point-"+strconv.Itoa(i))).Absolute().Left(hx-hit/2).Top(hy-hit/2).Size(hit, hit).Center().Cursor(ui.CursorGrab)
			dx, dy, held := handle.Dragged()
			d := &a.pathDrag
			if held && d.key != handle.ID() {
				*d = slidePathDrag{key: handle.ID(), from: ui.Point{X: w.pointer.X - dx, Y: w.pointer.Y - dy}}
			}
			if d.key == handle.ID() {
				if c.Shortcut(0, ui.KeyEscape) {
					d.canceled = true
				}
				if !w.pointer.outside && !d.canceled && !handle.PressCanceled() {
					u, v := w.pointer.X-d.from.X, w.pointer.Y-d.from.Y
					if (u*u+v*v)*w.scale*w.scale >= 9 {
						points[i].X += (u + hx - cx) / w.width
						points[i].Y += (v + hy - cy) / w.height
						handle.Translate(u, v)
						if _, _, end := handle.DragEnded(); end {
							next := slices.Clone(effects)
							next[a.index].Path = editedMotion(points)
							w.saveTimeline(s, next, a.index)
						}
						c.Invalidate()
					}
				}
				if !held {
					*d = slidePathDrag{}
				}
			}
			handle.Children(func() {
				ui.Box(c).Size(hit/2, hit/2).Radius(hit/4).Background(pal.Paper).Border(1.5*unit, pal.Accent).IgnoreInput(true)
			})
		}
	}
	ui.Box(c).Absolute().Left(0).Top(0).Fill().IgnoreInput(true).Draw(func(p *ui.Painter, r ui.Rect) {
		line := &ui.Path{}
		for i := 0; i < len(points); i++ {
			v := points[i]
			switch v.Command {
			case 'M':
				line.MoveTo(r.X+x+v.X*w.width, r.Y+y+v.Y*w.height)
			case 'L':
				line.LineTo(r.X+x+v.X*w.width, r.Y+y+v.Y*w.height)
			case 'C':
				b, z := points[i+1], points[i+2]
				line.CubeTo(r.X+x+v.X*w.width, r.Y+y+v.Y*w.height, r.X+x+b.X*w.width, r.Y+y+b.Y*w.height, r.X+x+z.X*w.width, r.Y+y+z.Y*w.height)
				i += 2
			case 'Z':
				line.Close()
			}
		}
		p.StrokePath(line, 1.3*unit, pal.Accent)
	})
}
