package mindmap

import "github.com/egoist/mygo/ui"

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
	if st.scene == nil && count >= sceneIndexThreshold && st.reflow.start.IsZero() {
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

// For branchCurve, vertical progress is t²(3−2t). Its inverse gives
// the parameter at which a branch crosses the viewport edge.
func branchT(y float32) float32 {
	lo, hi := float32(0), float32(1)
	for range 22 {
		mid := (lo + hi) / 2
		if mid*mid*(3-2*mid) < y {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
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
	// Horizontal speed is bounded by 1.5 * abs(dx) per unit t.
	t := branchT(ratio)
	step := 1 / max(1, 1.5*abs32(dx)*scale)
	a, b := max(0, t-step), min(1, t+step)
	// Convert the tolerance back to world Y so whole sibling runs can be skipped.
	y0 := py + (exit-py)/max(1e-15, a*a*(3-2*a))
	y1 := py + (exit-py)/(b*b*(3-2*b))
	*f = branchFan{n.Parent, n.Dir, min(y0, y1), max(y0, y1)}
	return false
}

// Long branches exhaust the path mask atlas while panning. Clip the
// parameter interval first, then use the GPU polyline path for opaque ink.
func strokeBranch(p *ui.Painter, x0, y0, x1, y1, endX, top, bottom, width float32, col ui.Color) {
	// At minimum zoom the entire bend spans less than two pixels.
	// A shared vertical stem stays within one pixel of the curve.
	if abs32(x1-x0) <= 2 {
		mid := (x0 + x1) / 2
		p.Line(x0, y0, mid, y0, width, col)
		p.Line(mid, clampFloat32(y0, top, bottom), mid, clampFloat32(y1, top, bottom), width, col)
		p.Line(mid, y1, endX, y1, width, col)
		return
	}
	lo, hi := float32(0), float32(1)
	if y0 != y1 {
		a, b := (top-y0)/(y1-y0), (bottom-y0)/(y1-y0)
		if a > b {
			a, b = b, a
		}
		if a > 0 {
			lo = branchT(a)
		}
		if b < 1 {
			hi = branchT(b)
		}
	}
	var pts [34][2]float32
	steps := min(32, 2+int((hi-lo)*min(30, abs32(x1-x0)*0.5)))
	mid := (x0 + x1) / 2
	for i := 0; i <= steps; i++ {
		t := lo + (hi-lo)*float32(i)/float32(steps)
		pts[i] = [2]float32{cubicBezier1D(x0, mid, mid, x1, t), y0 + (y1-y0)*t*t*(3-2*t)}
	}
	if hi == 1 && endX != x1 {
		steps++
		pts[steps] = [2]float32{endX, y1}
	}
	p.StrokePolyline(pts[:steps+1], width, col)
}

func (s *sceneIndex) marker(id string) *markerShape {
	for _, shape := range s.marks {
		if shape.ID == id {
			return shape
		}
	}
	return nil
}
