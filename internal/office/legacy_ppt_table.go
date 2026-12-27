package office

import (
	"fmt"
	"math"
	"slices"
)

type pptTable struct {
	x, y  []int
	cells []pptCell
}

type pptCell struct {
	source *pptBox
	span   pptRect // in grid slots
	edges  [4]pptProps
}

// A PowerPoint 97 table is a marked group of cell rectangles and separate
// lines. Require complete, unambiguous coverage before replacing the group.
// Arbitrary diagrams, overlaid pictures or stray text stay in the drawing.
func (s *pptShape) table() *pptTable {
	if s.props[0x39f]&1 == 0 {
		return nil
	}
	var t pptTable
	for _, b := range s.children {
		c := b.shape
		if c == nil || len(c.children) != 0 || c.props[4] != 0 || c.props[0x104] != 0 || c.props[0x186] != 0 {
			return nil
		}
		switch c.kind {
		case 1:
			if b.w <= 0 || b.h <= 0 {
				return nil
			}
			t.x, t.y = append(t.x, b.x, b.x+b.w), append(t.y, b.y, b.y+b.h)
		case 20:
			if b.text != "" || (b.w == 0) == (b.h == 0) {
				return nil
			}
		default:
			return nil
		}
	}
	slices.Sort(t.x)
	slices.Sort(t.y)
	t.x, t.y = slices.Compact(t.x), slices.Compact(t.y)
	cols, rows := len(t.x)-1, len(t.y)-1
	if cols < 1 || rows < 1 || cols > 10000/rows || s.rows != 0 && s.rows != rows ||
		t.x[0] != s.group.x || t.y[0] != s.group.y || t.x[cols] != s.group.x+s.group.w || t.y[rows] != s.group.y+s.group.h {
		return nil
	}
	t.cells = make([]pptCell, cols*rows)
	// Some writers use one line per cell, others one per entire row/column.
	// Bound repeated work even if the input contains many coincident lines.
	budget := 4 * len(t.cells)
	for i := range s.children {
		b := &s.children[i]
		left, l := slices.BinarySearch(t.x, b.x)
		right, r := slices.BinarySearch(t.x, b.x+b.w)
		top, u := slices.BinarySearch(t.y, b.y)
		bottom, d := slices.BinarySearch(t.y, b.y+b.h)
		if !l || !r || !u || !d || right < left || bottom < top {
			return nil
		}
		if b.shape.kind == 1 {
			for row := top; row < bottom; row++ {
				for col := left; col < right; col++ {
					c := &t.cells[row*cols+col]
					if c.source != nil {
						return nil
					}
					c.source = b
					c.span = pptRect{left, top, right - left, bottom - top}
				}
			}
			continue
		}
		budget -= right - left + bottom - top
		if budget < 0 {
			return nil
		}
		for col := left; col < right; col++ {
			if top > 0 {
				t.cells[(top-1)*cols+col].edges[3] = b.shape.props
			}
			if top < rows {
				t.cells[top*cols+col].edges[2] = b.shape.props
			}
		}
		for row := top; row < bottom; row++ {
			if left > 0 {
				t.cells[row*cols+left-1].edges[1] = b.shape.props
			}
			if left < cols {
				t.cells[row*cols+left].edges[0] = b.shape.props
			}
		}
	}
	for _, c := range t.cells {
		if c.source == nil {
			return nil
		}
	}
	return &t
}

func (w *pptSlideWriter) table(t *pptTable, rect pptRect, s pptShape) error {
	w.begin("graphicFrame", "GraphicFrame", rect, s, 0)
	w.out.WriteString(`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr/><a:tblGrid>`)
	_, _, cx, cy := s.anchor(rect)
	// Round cumulative positions so column widths still sum to the frame.
	size := func(edges []int, i int, extent int64) int64 {
		scale := float64(extent) / float64(edges[len(edges)-1]-edges[0])
		at := func(j int) int64 { return int64(math.Round(float64(edges[j]-edges[0]) * scale)) }
		return max(1, at(i+1)-at(i))
	}
	cols := len(t.x) - 1
	for col := range cols {
		fmt.Fprintf(&w.out, `<a:gridCol w="%d"/>`, size(t.x, col, cx))
	}
	w.out.WriteString(`</a:tblGrid>`)
	for row := 0; row < len(t.y)-1; row++ {
		fmt.Fprintf(&w.out, `<a:tr h="%d">`, size(t.y, row, cy))
		for col := range cols {
			if err := w.tableCell(&t.cells[row*cols+col], row, col); err != nil {
				return err
			}
		}
		w.out.WriteString(`</a:tr>`)
	}
	w.out.WriteString(`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`)
	return nil
}

func (w *pptSlideWriter) tableCell(c *pptCell, row, col int) error {
	if w.out.Len() > maxXML {
		return errLimit
	}
	span := c.span
	w.out.WriteString(`<a:tc`)
	if col != span.x {
		w.out.WriteString(` hMerge="1"`)
	} else if span.w > 1 {
		fmt.Fprintf(&w.out, ` gridSpan="%d"`, span.w)
	}
	if row != span.y {
		w.out.WriteString(` vMerge="1"`)
	} else if span.h > 1 {
		fmt.Fprintf(&w.out, ` rowSpan="%d"`, span.h)
	}
	b := c.source
	w.out.WriteString(`><a:txBody><a:bodyPr/><a:lstStyle/>`)
	if row == span.y && col == span.x && b.text != "" {
		if err := w.paragraphs(b.pptText); err != nil {
			return err
		}
	} else {
		w.out.WriteString(`<a:p/>`)
	}
	p := b.shape.props
	fmt.Fprintf(&w.out, `</a:txBody><a:tcPr anchor="%s"`, p.anchorText())
	w.margins(p, [4]string{"marL", "marT", "marR", "marB"})
	w.out.WriteString(">")
	for i, key := range []string{"lnL", "lnR", "lnT", "lnB"} {
		if edge := c.edges[i]; edge != nil && edge.enabled(0x1ff, 8, true) {
			w.line(key, edge)
		} else {
			fmt.Fprintf(&w.out, `<a:%s><a:noFill/></a:%s>`, key, key)
		}
	}
	if p.enabled(0x1bf, 16, true) {
		w.fill(p, 0x181, w.schemeColor(4))
	} else {
		w.out.WriteString(`<a:noFill/>`)
	}
	w.out.WriteString(`</a:tcPr></a:tc>`)
	return nil
}
