package app

import (
	"cmp"
	"slices"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// A nested table has its own grid, bounded by the parent cell's content
// width. The outer row still owns pagination. Project its descendants into
// the outer coordinate system exactly once per level, preserving source IDs.
func (w *wordDocument) tableLine(s *TabSurface, row *wordRow, paper wordPaper, folio wordFolio) wordLine {
	x, width := row.tableBounds(paper)
	z := paper.scale
	space := theme.Space4 * z
	out := wordLine{height: min(row.minHeight*z, paper.bodyHeight())}
	heights := make([]float32, len(row.cells))
	for k, cell := range row.cells {
		cw := cell.width * width
		pad := min(theme.Space6*z, cw/12)
		inner := max(1, cw-pad*2)
		y := space
		paragraphs := func(paras []*office.Node) {
			for _, p := range paras {
				t := w.typeset(s, p, inner, paper, true, row.aside != "", 0, folio)
				out.boxes = append(out.boxes, wordBox{ui.Rect{X: x + pad, Y: y, W: inner, H: t.height}, p, t, k})
				y += t.height
			}
		}
		at := 0
		for _, tbl := range cell.inner {
			paragraphs(cell.paras[at:tbl.first])
			at = tbl.end
			available := wordColumn{width: inner}.paper(paper)
			for i := range tbl.rows {
				r := &tbl.rows[i]
				line := w.tableLine(s, r, available, folio)
				dx, gridWidth := r.tableBounds(available)
				out.inner = append(out.inner, wordInnerRow{ui.Rect{X: x + pad + dx, Y: y, W: gridWidth, H: line.height}, r, k})
				for _, sub := range line.inner {
					sub.X, sub.Y, sub.cell = sub.X+x+pad, sub.Y+y, k
					out.inner = append(out.inner, sub)
				}
				for _, b := range line.boxes {
					b.X, b.Y, b.cell = b.X+x+pad, b.Y+y, k
					out.boxes = append(out.boxes, b)
				}
				y += line.height
			}
		}
		paragraphs(cell.paras[at:])
		heights[k] = y + space
		out.height = max(out.height, heights[k])
		x += cw
	}
	for i, cell := range row.cells {
		gap := out.height - heights[i]
		switch wordVal(cell.node.Child("tcPr"), "vAlign") {
		case "bottom":
		case "center":
			gap *= .5
		default:
			gap = 0
		}
		heights[i] = gap
	}
	for i := range out.inner {
		out.inner[i].Y += heights[out.inner[i].cell]
	}
	for i := range out.boxes {
		out.boxes[i].Y += heights[out.boxes[i].cell]
	}
	return out
}

func drawWordCells(c *ui.Context, row *wordRow, scale float32, rect ui.Rect) {
	x := rect.X
	table := row.block.Child("tblPr").Child("tblBorders")
	for i, cell := range row.cells {
		width := rect.W * cell.width
		el := ui.Box(c).Absolute().Top(rect.Y).Left(x).Size(width, rect.H).IgnoreInput(true)
		if colour, ok := wordColor(cell.fill, true); ok {
			el.Background(colour)
		}
		own := cell.node.Child("tcPr").Child("tcBorders")
		if own == nil && table == nil {
			el.Border(1, theme.Ocean().BtnBorder)
		} else {
			// Draw the table's shared seams once, on the top/left of the
			// following cell. Explicit cell edges (including nil) win.
			edge := func(side, alias, inside string, outside bool) *office.Node {
				if n := own.Child(side); n != nil {
					return n
				}
				if alias != "" {
					if n := own.Child(alias); n != nil {
						return n
					}
				}
				if !outside {
					return table.Child(inside)
				}
				if n := table.Child(side); n != nil {
					return n
				}
				return table.Child(alias)
			}
			borders := [4]*office.Node{
				edge("top", "", "insideH", row.first),
				edge("left", "start", "insideV", i == 0),
				edge("bottom", "", "", row.last),
				edge("right", "end", "", i == len(row.cells)-1),
			}
			el.Draw(func(p *ui.Painter, r ui.Rect) { drawWordBorders(p, r, borders, scale) })
		}
		x += width
	}
}

func drawWordBorders(p *ui.Painter, r ui.Rect, borders [4]*office.Node, scale float32) {
	for side, n := range borders {
		kind := n.Attr("val")
		if kind == "" || kind == "nil" || kind == "none" {
			continue
		}
		color, ok := wordColor(n.Attr("color"), false)
		if !ok {
			color = theme.Ocean().Text
		}
		// Widths are eighths of a point. Keep hairlines visible after zoom.
		width := max(.5, float32(min(96, wordInt(n, "sz")))*scale/6)
		size, length := r.H, r.W
		if side%2 == 1 {
			size, length = length, size
		}
		width = min(width, size)
		stroke := func(at, start, extent float32) {
			if side >= 2 {
				at = size - at - width
			}
			b := ui.Rect{X: r.X + start, Y: r.Y + at, W: extent, H: width}
			if side%2 == 1 {
				b = ui.Rect{X: r.X + at, Y: r.Y + start, W: width, H: extent}
			}
			p.Fill(b, color, 0)
		}
		switch kind {
		case "dotted", "dashed", "dashSmallGap":
			unit := max(1, width)
			dash, gap := unit*4, unit*2
			if kind == "dotted" {
				dash = unit
			} else if kind == "dashSmallGap" {
				gap = unit
			}
			for x := float32(0); x < length; x += dash + gap {
				stroke(0, x, min(dash, length-x))
			}
		default:
			if kind == "double" && width*3 <= size {
				stroke(width*2, 0, length)
			}
			stroke(0, 0, length)
		}
	}
}

// Grow the rows containing an active nested editor. Move content below
// those rows, leaving text in peer cells alongside the editor in place.
func (line *wordLine) expandEditor(j int, extra float32) {
	line.boxes = slices.Clone(line.boxes)
	line.inner = slices.Clone(line.inner)
	line.height += extra
	box := line.boxes[j]
	line.boxes[j].H += extra
	overlaps := func(a, b ui.Rect) bool { return a.X < b.X+b.W && b.X < a.X+a.W }
	parents := []ui.Rect{box.Rect}
	for _, inner := range line.inner {
		if inner.cell == box.cell && inner.Y <= box.Y && inner.Y+inner.H >= box.Y+box.H-.01 && overlaps(inner.Rect, box.Rect) {
			parents = append(parents, inner.Rect)
		}
	}
	below := func(rect ui.Rect) bool {
		for _, parent := range parents {
			if rect.Y >= parent.Y+parent.H-.01 && overlaps(rect, parent) {
				return true
			}
		}
		return false
	}
	for i := range line.inner {
		inner := &line.inner[i]
		if inner.cell != box.cell {
			continue
		}
		if slices.Contains(parents, inner.Rect) {
			inner.H += extra
		} else if below(inner.Rect) {
			inner.Y += extra
		}
	}
	for k := j + 1; k < len(line.boxes) && line.boxes[k].cell == box.cell; k++ {
		if below(line.boxes[k].Rect) {
			line.boxes[k].Y += extra
		}
	}
}

// Nested cells share their outer cell's vertical page slice. A safe cut
// must not pass through a line of a neighbouring cell. Merge overlapping
// line bands before searching for the last one that fits this page.
func (line wordLine) nestedCellEnds(cells int) [][]float32 {
	bands := make([][]wordSlice, cells)
	for _, b := range line.boxes {
		for _, l := range b.text.layout.Lines() {
			top := b.Y + b.text.format.before + l.Rect.Y
			bands[b.cell] = append(bands[b.cell], wordSlice{top, top + l.Rect.H})
		}
	}
	for _, r := range line.inner {
		end := r.Y + r.H
		bands[r.cell] = append(bands[r.cell], wordSlice{end, end})
	}
	result := make([][]float32, cells)
	for i, cell := range bands {
		slices.SortFunc(cell, func(a, b wordSlice) int { return cmp.Compare(a.from, b.from) })
		var ends []float32
		for _, band := range cell {
			if n := len(ends); n > 0 && band.from < ends[n-1]-.01 {
				ends[n-1] = max(ends[n-1], band.to)
			} else {
				ends = append(ends, band.to)
			}
		}
		result[i] = ends
	}
	return result
}

// Use one seam per grid, including on a page where the outer row is a
// continuation. Resize the nested table's actual grid without touching the
// parent's columns or changing the containing cell's width.
func (w *wordDocument) innerHandles(c *ui.Context, s *TabSurface, part wordPiece, inner []wordInnerRow) {
	var visible []wordInnerRow
	seen := make(map[*office.Node]int)
	for _, frame := range inner {
		y, _, h := part.clip(wordBox{Rect: frame.Rect, cell: frame.cell})
		if h <= 0 {
			continue
		}
		if i, ok := seen[frame.row.block]; ok {
			visible[i].H += h
			continue
		}
		frame.X += part.area.left
		frame.Y, frame.H = y, h
		seen[frame.row.block] = len(visible)
		visible = append(visible, frame)
	}
	for _, frame := range visible {
		// A content control may protect only an inner grid. Never turn a
		// cell's text edit permission into a structural edit of its wrapper.
		parent := frame.row.block.Parent()
		for parent != nil && (parent.Local == "tc" || parent.Local == "tr" || parent.Local == "tbl") {
			parent = parent.Parent()
		}
		if parent == w.body {
			w.gridHandles(c, s, frame.row, frame.Rect)
		}
	}
}
