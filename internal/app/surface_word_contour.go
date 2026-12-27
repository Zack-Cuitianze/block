package app

import (
	"cmp"
	"slices"
	"strconv"

	"block/internal/office"
	"github.com/egoist/mygo/ui"
)

// Word stores wrap points in a 21600 × 21600 coordinate system independent
// of the drawing extent. A closing line back to wp:start may be implicit.
// Retain the original XML even when a contour is too large or malformed.
const wordWrapGrid = 21600

type wordContour []ui.Point

func wordWrapContour(frame *office.Node) wordContour {
	mode := frame.Child("wrapTight")
	if mode == nil {
		mode = frame.Child("wrapThrough")
	}
	polygon := mode.Child("wrapPolygon")
	if polygon == nil || len(polygon.Children) < 3 || len(polygon.Children) > 8192 {
		return nil
	}
	path := make(wordContour, 0, len(polygon.Children))
	for i, p := range polygon.Children {
		if i == 0 && p.Local != "start" || i > 0 && p.Local != "lineTo" {
			return nil
		}
		x, errX := strconv.ParseInt(p.Attr("x"), 10, 32)
		y, errY := strconv.ParseInt(p.Attr("y"), 10, 32)
		if errX != nil || errY != nil {
			return nil
		}
		path = append(path, ui.Point{X: float32(x) / wordWrapGrid, Y: float32(y) / wordWrapGrid})
	}
	// Degenerate paths do not enclose any text exclusion.
	var area float64
	a := path[len(path)-1]
	for _, b := range path {
		area += float64(a.X)*float64(b.Y) - float64(b.X)*float64(a.Y)
		a = b
	}
	if area == 0 {
		return nil
	}
	return path
}

func (path wordContour) project(r ui.Rect) (wordContour, ui.Rect) {
	points := make(wordContour, len(path))
	var l, t, b, right float32
	for i, p := range path {
		x, y := r.X+p.X*r.W, r.Y+p.Y*r.H
		points[i] = ui.Point{X: x, Y: y}
		if i == 0 {
			l, right, t, b = x, x, y, y
		}
		l, right, t, b = min(l, x), max(right, x), min(t, y), max(b, y)
	}
	return points, ui.Rect{X: l, Y: t, W: right - l, H: b - t}
}

// Let clicks through to text occupying a concavity of the drawing.
func (path wordContour) hit(x, y float32, bounds ui.Rect) bool {
	x, y = (x-bounds.X)/bounds.W, (y-bounds.Y)/bounds.H
	inside := false
	a := path[len(path)-1]
	for _, b := range path {
		if (a.Y > y) != (b.Y > y) && x < a.X+(y-a.Y)*(b.X-a.X)/(b.Y-a.Y) {
			inside = !inside
		}
		a = b
	}
	return inside
}

type wordInterval struct{ left, right float32 }

// Project the occupied polygon over the *entire* line height. The union
// consists of the clipped edges plus the filled intervals of a horizontal
// cut: at any x not crossed by an edge, the whole strip is inside or outside.
// This avoids sampling gaps at thin corners or slanted edges.
func (a wordExclusion) intervals(y, end float32) []wordInterval {
	if len(a.path) == 0 {
		return []wordInterval{{a.X, a.X + a.W}}
	}
	y, end = y-a.bottom, end+a.top
	middle := (y + end) / 2
	var blocked []wordInterval
	var cuts []float32
	// One OOXML path can contain several cycles linked by a segment
	// traversed in both directions. Such a connector has no filled area.
	// Cancel it before projecting edges, not just in the scanline parity.
	type edge struct{ p, q ui.Point }
	edges := make(map[edge]bool)
	for i, p := range a.path {
		q := a.path[(i+1)%len(a.path)]
		if p.Y > q.Y || p.Y == q.Y && p.X > q.X {
			p, q = q, p
		}
		if p != q && q.Y > y && p.Y < end {
			k := edge{p, q}
			edges[k] = !edges[k]
		}
	}
	for k, present := range edges {
		if !present {
			continue
		}
		p, q := k.p, k.q
		l, r := p.X, q.X
		if p.Y != q.Y {
			x := func(v float32) float32 { return p.X + (v-p.Y)*(q.X-p.X)/(q.Y-p.Y) }
			l, r = x(max(y, p.Y)), x(min(q.Y, end))
			if a.through && p.Y <= middle && middle < q.Y {
				cuts = append(cuts, x(middle))
			}
		}
		blocked = append(blocked, wordInterval{min(l, r) - a.left, max(l, r) + a.right})
	}
	if len(blocked) == 0 {
		return nil
	}
	if !a.through {
		// Tight wraps around the outside only, even at an open notch.
		for _, span := range blocked[1:] {
			blocked[0].left = min(blocked[0].left, span.left)
			blocked[0].right = max(blocked[0].right, span.right)
		}
		return blocked[:1]
	}
	slices.Sort(cuts)
	for i := 1; i < len(cuts); i += 2 {
		blocked = append(blocked, wordInterval{cuts[i-1] - a.left, cuts[i] + a.right})
	}
	slices.SortFunc(blocked, func(x, y wordInterval) int { return cmp.Compare(x.left, y.left) })
	merged := blocked[:1]
	for _, span := range blocked[1:] {
		last := &merged[len(merged)-1]
		if span.left <= last.right {
			last.right = max(last.right, span.right)
		} else {
			merged = append(merged, span)
		}
	}
	return merged
}
