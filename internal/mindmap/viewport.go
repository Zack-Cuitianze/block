package mindmap

import (
	"github.com/egoist/mygo/ui"
	"math"
)

// Keep contiguous runs in paint order. Siblings and their subtrees are
// normally adjacent in world Y, even when one topic has thousands of children.
// Keep edge bounds separate: an offscreen child's curve can cross the viewport.
type sceneIndex struct {
	nodes      []*Node
	runs       []sceneRun
	byID       map[int]*Node
	marks      []*markerShape
	foldCounts map[*Node]int
}

type sceneRun struct {
	nodes, edges Bounds
	siblings     bool
}

const (
	sceneRunSize        = 32
	sceneIndexThreshold = 1024
	labelCacheThreshold = 32
)

func (b Bounds) union(o Bounds) Bounds {
	return Bounds{min(b.MinX, o.MinX), min(b.MinY, o.MinY), max(b.MaxX, o.MaxX), max(b.MaxY, o.MaxY)}
}

func nodeBounds(n *Node) Bounds {
	return Bounds{n.X, n.Y - n.H/2, n.X + n.W, n.Y + n.H/2}
}

// Build with the layout, before the first press. Animated rows keep
// changing positions until reflow finishes and must use live geometry.
func (st *BlockState) ensureSceneIndex(count int) {
	if st.scene == nil && count >= labelCacheThreshold && st.reflow.start.IsZero() {
		st.scene = indexScene(st.Root, count)
	}
}

func indexScene(root *Node, count int) *sceneIndex {
	s := &sceneIndex{nodes: make([]*Node, 0, count), byID: make(map[int]*Node, count), marks: markerShapes(root)}
	var visit func(*Node)
	visit = func(n *Node) {
		if !n.Virtual {
			s.byID[n.ID] = n
			b := nodeBounds(n)
			if n.Folded && len(n.Children) > 0 {
				if s.foldCounts == nil {
					s.foldCounts = make(map[*Node]int)
				}
				s.foldCounts[n] = n.DescendantCount()
				// The capsule is widest in world units at minimum zoom.
				x0, y0, x1, y1 := foldBadgeCoarseRect(n, minCameraScale, false)
				b = b.union(Bounds{x0, y0, x1, y1})
			}
			edge := b
			if p := n.Parent; p != nil && !p.Virtual {
				edge = edge.union(nodeBounds(p))
			}
			if len(s.nodes)%sceneRunSize == 0 {
				s.runs = append(s.runs, sceneRun{b, edge, !n.Folded})
			} else {
				r := &s.runs[len(s.runs)-1]
				prev := s.nodes[len(s.nodes)-1]
				r.siblings = r.siblings && !n.Folded && prev.Parent == n.Parent && prev.Dir == n.Dir
				r.nodes = r.nodes.union(b)
				r.edges = r.edges.union(edge)
			}
			s.nodes = append(s.nodes, n)
		}
		if !n.Folded {
			for _, ch := range n.Children {
				visit(ch)
			}
		}
	}
	visit(root)
	return s
}

func (s *sceneIndex) eachVisible(view Bounds, fan *branchFan, paint func(*Node)) {
	for i, r := range s.runs {
		b := r.nodes
		if fan != nil {
			b = r.edges
		}
		if !b.overlapsWithin(view, 1) {
			continue
		}
		start := i * sceneRunSize
		first := s.nodes[start]
		if fan != nil && r.siblings && fan.parent != nil && first.Parent == fan.parent &&
			first.Dir == fan.dir && r.nodes.MinY >= fan.low && r.nodes.MaxY <= fan.high {
			continue
		}
		for _, n := range s.nodes[start:min(start+sceneRunSize, len(s.nodes))] {
			paint(n)
		}
	}
}

func (st *BlockState) panScene() *sceneIndex {
	if st.cameraMoving() && st.layoutCacheValid && st.layoutCacheRoot == st.Root {
		return st.scene
	}
	return nil
}

func (st *BlockState) canvasNode(id int) *Node {
	if id == 0 {
		return nil
	}
	if s := st.panScene(); s != nil {
		if n := s.byID[id]; n != nil {
			return n
		}
	}
	return st.Root.FindByID(id)
}

// At a very wide fork, thousands of offscreen siblings can share a
// single pixel near their parent. Keep lines whose visible portions
// separate by at least one pixel. Always draw visible endpoints.
type branchFan struct {
	parent    *Node
	dir       int
	low, high float32
}

func (f *branchFan) overlaps(n *Node, dx, py, ny, scale float32, view Bounds) bool {
	if len(n.Parent.Children) < 128 || (ny >= view.MinY && ny <= view.MaxY) {
		return false
	}
	if f.parent == n.Parent && f.dir == n.Dir && ny >= f.low && ny <= f.high {
		return true
	}
	exit := view.MaxY
	if ny < view.MinY {
		exit = view.MinY
	}
	if ny == py {
		return false
	}
	ratio := (exit - py) / (ny - py)
	if ratio <= 0 || ratio >= 1 {
		return false
	}
	// Secondary branches share exactly the same stem outside the viewport.
	y0, y1 := exit+8, float32(1e30)
	if ny < view.MinY {
		y0, y1 = -1e30, exit-8
	}
	if n.Depth == 1 {
		// Primary quadratic has vertical progress 2t-t².
		t := 1 - float32(math.Sqrt(float64(1-ratio)))
		step := 1 / max(1, 2*abs32(dx)*scale)
		a, b := max(0, t-step), min(1, t+step)
		y0 = py + (exit-py)/max(1e-15, a*(2-a))
		y1 = py + (exit-py)/(b*(2-b))
	}
	*f = branchFan{n.Parent, n.Dir, min(y0, y1), max(y0, y1)}
	return false
}

// Use the same samples for drawing and hit testing, including mirrored branches.
// The first curve turns only once. Lower levels share a stem and two 8px bends.
func branchPoints(buf *[33][2]float32, x0, y0, x1, y1, z float32, primary, tuckRoot bool, clearance float32) [][2]float32 {
	pts := buf[:0]
	dx, dy := x1-x0, y1-y0
	sx, sy := float32(1), float32(1)
	if dx < 0 {
		sx = -1
	}
	if dy < 0 {
		sy = -1
	}
	if abs32(dy) < .01 || abs32(dx) < .01 {
		return append(pts, [2]float32{x0, y0}, [2]float32{x1, y1})
	}
	if primary {
		// Start under the root fill to meet its rounded edge without a gap.
		if tuckRoot {
			x0 -= sx * min(10*z, abs32(dx)*.15)
		}
		landing := x1 - sx*max(clearance, min(16*z, abs32(dx)*.25))
		for i := 0; i <= 31; i++ {
			t := float32(i) / 31
			pts = append(pts, [2]float32{lerpFloat32(x0, landing, t*(.42+.58*t)), lerpFloat32(y0, y1, t*(2-t))})
		}
		return append(pts, [2]float32{x1, y1})
	}
	stem := x0 + sx*min(20*z, abs32(dx)*.45)
	r := min(8*z, abs32(dy)/2, abs32(dx)*.22)
	pts = append(pts, [2]float32{x0, y0})
	for i := 0; i <= 5; i++ {
		t := float32(i) / 5
		pts = append(pts, [2]float32{stem - sx*r*(1-t)*(1-t), y0 + sy*r*t*t})
	}
	for i := 0; i <= 5; i++ {
		t := float32(i) / 5
		pts = append(pts, [2]float32{stem + sx*r*t*t, y1 - sy*r*(1-t)*(1-t)})
	}
	return append(pts, [2]float32{x1, y1})
}

func drawBranch(p *ui.Painter, x0, y0, x1, y1, z float32, primary bool, progress, width float32, col ui.Color, dashed bool, top, bottom float32, look mapLook, inset float32) {
	width = max(.75, look.weight(width))
	if progress <= 0 || max(y0,y1)<top || min(y0,y1)>bottom {
		return
	}
	var buf [33][2]float32
	pts := look.points(&buf, x0, y0, x1, y1, z, primary, inset)
	if progress < 1 {
		// Both coordinates are monotone, so Manhattan length needs no extra pass.
		remain := progress * (abs32(x1-pts[0][0]) + abs32(y1-y0))
		for i := 1; i < len(pts); i++ {
			a, b := pts[i-1], pts[i]
			dist := abs32(b[0]-a[0]) + abs32(b[1]-a[1])
			if dist > 0 && remain <= dist {
				t := remain / dist
				pts[i] = [2]float32{lerpFloat32(a[0], b[0], t), lerpFloat32(a[1], b[1], t)}
				pts = pts[:i+1]
				break
			}
			remain -= dist
		}
	}
	// Cull long offscreen runs before allocating a stroke mask.
	for len(pts) > 2 && (pts[1][1] < top && pts[0][1] < top || pts[1][1] > bottom && pts[0][1] > bottom) {
		pts = pts[1:]
	}
	for len(pts) > 2 {
		a, b := pts[len(pts)-2][1], pts[len(pts)-1][1]
		if !(a < top && b < top || a > bottom && b > bottom) {
			break
		}
		pts = pts[:len(pts)-1]
	}
	for _, i := range []int{0, len(pts) - 1} {
		j := 1
		if i != 0 {
			j = i - 1
		}
		a, b := pts[i], pts[j]
		y := clampFloat32(a[1], top, bottom)
		if y != a[1] && a[1] != b[1] {
			pts[i] = [2]float32{lerpFloat32(a[0], b[0], (y-a[1])/(b[1]-a[1])), y}
		}
	}
	if !dashed && col.A == 255 {
		p.StrokePolyline(pts, width, col)
		return
	}
	var path ui.Path
	path.Cap(ui.RoundCap).Join(ui.RoundJoin).MoveTo(pts[0][0], pts[0][1])
	for _, pt := range pts[1:] {
		path.LineTo(pt[0], pt[1])
	}
	if dashed {
		path.Dash(0, max(4.5*z, 3), max(3.5*z, 2.5))
	}
	p.StrokePath(&path, width, col)
}

func (s *sceneIndex) marker(id string) *markerShape {
	for _, shape := range s.marks {
		if shape.ID == id {
			return shape
		}
	}
	return nil
}
