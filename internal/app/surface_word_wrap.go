package app

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type wordExclusion struct {
	ui.Rect
	side string
}

type wordPlacement struct {
	g   wordGraphic
	row int
	col wordColumn
	top float32
}

func (g wordGraphic) at(p *wordPage, col wordColumn, anchorY float32) ui.Rect {
	r := g.box
	fit := min(1, p.width/r.W, p.height/r.H)
	r.W, r.H = r.W*fit, r.H*fit
	x, y := g.frame.Child("positionH"), g.frame.Child("positionV")
	left, right := p.left, p.right
	if x.Attr("relativeFrom") == "column" {
		left, right = col.left, p.width-col.left-col.width
	}
	r.X = wordAnchorPosition(x, col.left, p.left, p.width, left, right, r.W, p.scale)
	r.Y = wordAnchorPosition(y, anchorY, p.top, p.height, p.top, p.bottom, r.H, p.scale)
	if wordOnAttr(g.frame, "simplePos") {
		pos := g.frame.Child("simplePos")
		r.X = float32(wordInt(pos, "x")) * p.scale / 9525
		r.Y = float32(wordInt(pos, "y")) * p.scale / 9525
	}
	r.X = max(0, min(p.width-r.W, r.X))
	r.Y = max(0, min(p.height-r.H, r.Y))
	return r
}

// DrawingML square wrapping uses the object's bounds plus four explicit
// distances. Tight and through use the same conservative outer rectangle
// when a custom contour is present.
func (f *wordFlow) place(p wordPlacement) {
	g := p.g
	a := g.frame
	if wordOnAttr(a.Child("docPr"), "hidden") {
		return
	}
	f.page.placements = append(f.page.placements, p)
	for _, kind := range []string{"wrapTopAndBottom", "wrapSquare", "wrapTight", "wrapThrough"} {
		n := a.Child(kind)
		if n == nil {
			continue
		}
		r := g.at(f.page, p.col, p.top)
		distance := func(key string) float32 {
			source := a
			if n.Attr(key) != "" {
				source = n
			}
			return float32(max(0, wordInt(source, key))) * f.page.scale / 9525
		}
		left, top := distance("distL"), distance("distT")
		r.X -= left
		r.Y -= top
		r.W += left + distance("distR")
		r.H += top + distance("distB")
		side := n.Attr("wrapText")
		if kind == "wrapTopAndBottom" {
			side = "neither"
		}
		f.floats = append(f.floats, wordExclusion{r, side})
		if f.fixed == nil && !f.reflow && (r.Y < f.y || f.col > 0) {
			for _, part := range f.page.pieces {
				if !f.doc.rows[part.row].running() && part.top < r.Y+r.H && r.Y < part.top+part.height && part.area.left < r.X+r.W && r.X < part.area.left+part.area.width {
					f.reflow = true
					break
				}
			}
		}
		break
	}
}

// Find the free horizontal interval and next vertical boundary. Text
// resumes at full column width immediately after the last exclusion.
func (f *wordFlow) clearance() (wordColumn, float32) {
	col := f.columns[f.col]
	stop := f.limit
	for _, a := range f.floats {
		if a.X >= col.left+col.width || a.X+a.W <= col.left || a.Y+a.H <= f.y {
			continue
		}
		if a.Y > f.y {
			stop = min(stop, a.Y)
			continue
		}
		stop = min(stop, a.Y+a.H)
		left, right := a.X-col.left, col.left+col.width-(a.X+a.W)
		switch {
		case a.side == "neither":
			col.width = 0
		case a.side == "left" || a.side != "right" && left > right:
			col.width = left
		default:
			col.left = a.X + a.W
			col.width = right
		}
		if col.width < theme.Space24*f.page.scale {
			col.width = 0
			break
		}
	}
	return col, stop
}
