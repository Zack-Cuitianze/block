package mindmap

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const columnStem = 20

// Only the first two levels change direction. Deeper subtrees keep the same
// wrapping, sibling margins and editable horizontal branches as a logic map.
func placeColumns(root *Node, mode LayoutMode, placeChildren func(*Node, bool)) {
	root.X, root.Y, root.Dir = 0, 0, 1
	cursor := float32(0)
	timeline := mode == LayoutTimeline
	if timeline {
		cursor = root.W + layoutHGap
	}
	type column struct {
		dx    float32
		above bool
	}
	columns := make([]column, len(root.Children))
	above := false
	// Primary siblings in a frame or summary stay on the same side of the axis.
	var previous *Node
	var lift, drop float32
	for i, n := range root.Children {
		if timeline && !shareGroup(previous, n) {
			above = !above
		}
		previous = n
		n.X, n.Y, n.Dir = 0, 0, 1
		if n.IsOpen() {
			placeChildren(n, above)
		}
		// Measure the actual column, including folded counts, nested frames
		// and summary captions, before moving the next column into place.
		b := includeMarkers(n, subtreeBounds(n))
		n.SubH = b.Height()
		columns[i] = column{cursor - b.MinX, above}
		cursor += b.Width() + 36
		if above {
			lift = max(lift, b.MaxY)
		} else {
			drop = max(drop, -b.MinY)
		}
	}
	for i, n := range root.Children {
		dy := drop + layoutRootGap + root.H/2
		if timeline {
			dy = 44 + drop
			if columns[i].above {
				dy = -44 - lift
			}
		}
		shiftSubtree(n, columns[i].dx, dy)
	}
	if !timeline {
		first, last := root.Children[0], root.Children[len(root.Children)-1]
		root.X = (centerX(first) + centerX(last) - root.W) / 2
	}
}

func shareGroup(a, b *Node) bool {
	if a == nil {
		return false
	}
	for _, m := range a.Decor.Marks {
		if isGroupMark(m) {
			for _, other := range b.Decor.Marks {
				if m.ID == other.ID {
					return true
				}
			}
		}
	}
	return false
}

func centerX(n *Node) float32 { return n.X + n.W/2 }
func timelineEnd(root *Node) float32 {
	last := root.Children[len(root.Children)-1]
	return last.X + last.W + 36
}

func railY(root *Node) float32 {
	if root.layoutMode == LayoutTimeline {
		return root.Y
	}
	return root.Y + root.H/2 + layoutRootGap/2
}

// Each central topic owns a single shared rail, even when its first and
// last branches are both outside the visible part of a large map.
func paintRails(p *ui.Painter, root *Node, cam Camera, r ui.Rect, pal theme.Palette, preview *mapLook) {
	for _, t := range Topics(root) {
		if !t.layoutMode.columns() || !t.IsOpen() {
			continue
		}
		x := func(v float32) float32 { return r.X + (v-cam.X)*cam.Scale }
		y := r.Y + (railY(t)-cam.Y)*cam.Scale
		ink := pal.TextSecondary.Mix(pal.Paper, .22)
		width := max(1, t.paintLook(preview).weight(1.8*cam.Scale))
		if t.layoutMode == LayoutTimeline {
			start, end := x(t.X+t.W), x(timelineEnd(t))
			d := 7 * cam.Scale
			if start > r.X+r.W || end < r.X || y < r.Y-d || y > r.Y+r.H+d {
				continue
			}
			p.Line(max(r.X-width, start), y, min(end, r.X+r.W+width), y, width, ink)
			if end >= r.X && end-d <= r.X+r.W {
				p.StrokePolyline([][2]float32{{end - d, y - d}, {end, y}, {end - d, y + d}}, width, ink)
			}
		} else {
			cx := x(centerX(t))
			p.Line(cx, r.Y+(t.Y+t.H/2-cam.Y)*cam.Scale, cx, y, width, ink)
			left, right := x(centerX(t.Children[0])), x(centerX(t.Children[len(t.Children)-1]))
			if right > left && left < r.X+r.W && right > r.X {
				p.Line(max(r.X-width, left), y, min(right, r.X+r.W+width), y, width, ink)
			}
		}
	}
}

func columnLink(n *Node) bool {
	return n.layoutMode.columns() && (n.Depth == 1 || n.Depth == 2)
}

// The shared stem is deliberately excluded from hit testing.
func columnTip(n *Node) (x0, y0, x1, y1 float32) {
	parent := n.Parent
	if n.Depth == 2 {
		return parent.X - columnStem, n.Y, n.X, n.Y
	}
	x := centerX(n)
	y := n.Y - n.H/2
	if n.Y < parent.Y {
		y += n.H
	} else {
		// Stop at a named frame rather than cutting through its heading.
		for _, m := range n.Decor.Marks {
			if m.Kind == "frame" && m.Text != "" {
				y -= markPad + frameHeader
			}
		}
	}
	return x, railY(parent), x, y
}

func paintColumnLink(p *ui.Painter, n *Node, cam Camera, r ui.Rect, look mapLook, col ui.Color, progress float32, exportClip ui.Rect) {
	if progress <= 0 {
		return
	}
	z := cam.Scale
	a, b, u, v := columnTip(n)
	x, y := r.X+(a-cam.X)*z, r.Y+(b-cam.Y)*z
	ex, ey := r.X+(u-cam.X)*z, r.Y+(v-cam.Y)*z
	if n.Depth == 1 {
		if x < r.X-8*z || x > r.X+r.W+8*z {
			return
		}
		p.Line(x, y, x, lerpFloat32(y, ey, progress), max(1, look.weight(2.1*z)), col)
		if n.layoutMode == LayoutTimeline {
			d := max(2, 5*z)
			p.Fill(ui.Rect{X: x - d, Y: y - d, W: 2 * d, H: 2 * d}, col, d)
		}
		return
	}
	sx, sy := r.X+(n.Parent.X-cam.X)*z, r.Y+(n.Parent.Y-cam.Y)*z
	if ex < r.X || x > r.X+r.W || max(sy, y) < r.Y || min(sy, y) > r.Y+r.H {
		return
	}
	// Only the farthest child draws the shared stem. The other branches
	// attach to it without overpainting it at every row.
	siblings := n.Parent.Children
	last := siblings[len(siblings)-1]
	if y < sy {
		last = siblings[0]
	}
	if n != last && (y < r.Y-8*z || y > r.Y+r.H+8*z) {
		return
	}
	sy = clampFloat32(sy, r.Y-16*z, r.Y+r.H+16*z)
	y = clampFloat32(y, r.Y-16*z, r.Y+r.H+16*z)
	rad := min(8*z, abs32(y-sy)/2)
	if look == chartLook {
		rad = 0
	}
	if y < sy {
		rad = -rad
	}
	d := abs32(rad)
	if exportClip.W > 0 && col.A == 255 {
		// Keep the two bends of a long stem independent of the mask atlas.
		var buf [20][2]float32
		pts := buf[:0]
		bend := func(ax, ay, bx, by, cx, cy float32) {
			for i := 1; i <= 8; i++ {
				t := float32(i) / 8
				u := 1 - t
				pts = append(pts, [2]float32{u*u*ax + 2*u*t*bx + t*t*cx, u*u*ay + 2*u*t*by + t*t*cy})
			}
		}
		if n == last {
			pts = append(pts, [2]float32{sx, sy}, [2]float32{x + d, sy})
			bend(x+d, sy, x, sy, x, sy+rad)
		}
		pts = append(pts, [2]float32{x, y - rad})
		bend(x, y-rad, x, y, x+d, y)
		pts = append(pts, [2]float32{ex, y})
		paintExportSegments(p, pts, max(1, look.weight(1.6*z)), col, exportClip)
		return
	}
	var path ui.Path
	if n == last {
		path.MoveTo(sx, sy).LineTo(x+d, sy).QuadTo(x, sy, x, sy+rad).LineTo(x, y-rad)
	} else {
		path.MoveTo(x, y-rad)
	}
	path.QuadTo(x, y, x+d, y).LineTo(lerpFloat32(x+d, ex, progress), y)
	p.StrokePath(&path, max(1, look.weight(1.6*z)), col)
}

// The first row follows the rail. Above a timeline the nearest child is
// the last row of the stack. All deeper branches keep the usual arrow keys.
func (st *BlockState) navigateColumn(n *Node, key ui.Key) bool {
	switch n.Depth {
	case 0:
		if key != ui.KeyDown && key != ui.KeyUp {
			return false
		}
		if n.Folded && key == ui.KeyDown {
			st.opNavigate("out")
			return true
		}
		for _, child := range n.Children {
			if !n.Folded && (child.Y < n.Y) == (key == ui.KeyUp) {
				st.setSingleSelection(child.ID)
				st.EnsureVisiblePending = true
				return true
			}
		}
	case 1:
		switch key {
		case ui.KeyLeft, ui.KeyRight:
			i := n.IndexInParent()
			if key == ui.KeyLeft {
				i--
			} else {
				i++
			}
			if i >= 0 && i < len(n.Parent.Children) {
				st.setSingleSelection(n.Parent.Children[i].ID)
				st.EnsureVisiblePending = true
			} else if i < 0 && n.layoutMode == LayoutTimeline {
				st.opNavigate("in")
			}
			return true
		case ui.KeyUp, ui.KeyDown:
			above := n.Y < n.Parent.Y
			if above != (key == ui.KeyUp) {
				st.opNavigate("in")
			} else if above && n.IsOpen() {
				st.setSingleSelection(n.Children[len(n.Children)-1].ID)
				st.EnsureVisiblePending = true
			} else {
				st.opNavigate("out")
			}
			return true
		}
	case 2:
		siblings := n.Parent.Children
		if (key == ui.KeyUp && n.Y > n.Parent.Y && n == siblings[0]) ||
			(key == ui.KeyDown && n.Y < n.Parent.Y && n == siblings[len(siblings)-1]) {
			st.opNavigate("in")
			return true
		}
	}
	return false
}
