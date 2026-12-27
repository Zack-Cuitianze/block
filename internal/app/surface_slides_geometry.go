package app

import (
	"strconv"

	"block/internal/office"
	"github.com/egoist/mygo/ui"
)

type slideVectorPath struct {
	commands     []slideVectorCommand
	fill, stroke bool
}

type slideVectorCommand struct {
	op     string
	points [3]ui.Point
}

// The path coordinate system is independent of the shape's drawing extent.
// Keep control points normalized and unclamped for curves outside the box,
// resizing, group transforms and hit testing.
func customSlidePaths(geom *office.Node) []slideVectorPath {
	var paths []slideVectorPath
	for _, n := range geom.Child("pathLst").All("path") {
		width, height := slideCoord(n, "w"), slideCoord(n, "h")
		if width <= 0 || height <= 0 || len(n.Children) == 0 || n.Children[0].Local != "moveTo" {
			continue
		}
		path := slideVectorPath{fill: n.Attr("fill") != "none", stroke: n.Attr("stroke") == "" || slideOn(n.Attr("stroke"))}
		for _, node := range n.Children {
			command, ok := slideVectorOp(node, float64(width), float64(height))
			if !ok {
				// An unrecognized guide or unsupported instruction must not
				// turn the remainder of a curve into a line to the origin.
				path.commands = nil
				break
			}
			path.commands = append(path.commands, command)
		}
		if len(path.commands) > 1 {
			paths = append(paths, path)
		}
	}
	return paths
}

func slideVectorOp(n *office.Node, width, height float64) (slideVectorCommand, bool) {
	cmd := slideVectorCommand{op: n.Local}
	var count int
	switch n.Local {
	case "moveTo", "lnTo":
		count = 1
	case "quadBezTo":
		count = 2
	case "cubicBezTo":
		count = 3
	case "close":
		count = 0
	default:
		return cmd, false
	}
	if len(n.Children) != count {
		return cmd, false
	}
	for i, pt := range n.Children {
		x, e1 := strconv.ParseInt(pt.Attr("x"), 10, 64)
		y, e2 := strconv.ParseInt(pt.Attr("y"), 10, 64)
		if pt.Local != "pt" || e1 != nil || e2 != nil {
			return cmd, false
		}
		cmd.points[i] = ui.Point{X: float32(float64(x) / width), Y: float32(float64(y) / height)}
	}
	return cmd, true
}

func (p *slideVectorPath) path(r ui.Rect, flipH, flipV bool) *ui.Path {
	path := &ui.Path{}
	if flipH {
		r.X += r.W
		r.W = -r.W
	}
	if flipV {
		r.Y += r.H
		r.H = -r.H
	}
	point := func(pt ui.Point) (float32, float32) { return r.X + pt.X*r.W, r.Y + pt.Y*r.H }
	for _, op := range p.commands {
		x, y := point(op.points[0])
		switch op.op {
		case "moveTo":
			path.MoveTo(x, y)
		case "lnTo":
			path.LineTo(x, y)
		case "quadBezTo":
			a, b := point(op.points[1])
			path.QuadTo(x, y, a, b)
		case "cubicBezTo":
			a, b := point(op.points[1])
			c, d := point(op.points[2])
			path.CubeTo(x, y, a, b, c, d)
		case "close":
			path.Close()
		}
	}
	return path
}
