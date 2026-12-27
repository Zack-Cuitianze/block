package office

import (
	"fmt"
	"slices"
	"strings"
)

type docRow struct {
	cells   []string
	edges   []int
	tc      []byte
	flags   string
	shading []string
}

type docTable struct {
	rows    []docRow
	cell    strings.Builder
	cells   []string
	size    int
	borders []byte
}

// sprmPItap specifies the nesting level. The inner table belongs to the
// current cell, between its preceding and following paragraphs.
type docTables []*docTable

func (ts *docTables) level(body *strings.Builder, depth int) (*docTable, error) {
	if depth < 0 || depth > 32 { // tbl/tr/tc per level, under the XML depth limit
		return nil, errLimit
	}
	for len(*ts) > depth {
		last := len(*ts) - 1
		t := (*ts)[last]
		*ts = (*ts)[:last]
		if last == 0 {
			return nil, t.write(body)
		}
		parent := (*ts)[last-1]
		before := parent.cell.Len()
		if err := t.write(&parent.cell); err != nil {
			return nil, err
		}
		parent.size += parent.cell.Len() - before
	}
	for len(*ts) < depth {
		*ts = append(*ts, &docTable{})
	}
	if depth == 0 {
		return nil, nil
	}
	return (*ts)[depth-1], nil
}

func (ts docTables) size() int {
	n := 0
	for _, t := range ts {
		n += t.size
	}
	return n
}

func (t *docTable) append(para string, mark bool) {
	t.size += len(para)
	t.cell.WriteString(para)
	if mark {
		t.cells = append(t.cells, t.cell.String())
		t.cell.Reset()
	}
}

// A cell may contain multiple paragraphs. TDefTable, on the separate row
// terminator, describes the entire row's cell boundaries in twips.
func (t *docTable) endRow(p docProps) error {
	if t.cell.Len() != 0 || len(t.cells) == 0 {
		return errInvalid
	}
	row := docRow{cells: t.cells}
	for i := range row.cells {
		row.shading = append(row.shading, p.cellShading(i))
	}
	if d := p[0xd608]; len(d) > 0 {
		n := int(d[0])
		if n != len(t.cells) || len(d) < 3+2*n {
			return errInvalid
		}
		for i := 0; i <= n; i++ {
			x := docI16(d[1+2*i:])
			if i > 0 && x <= row.edges[i-1] {
				return errInvalid
			}
			row.edges = append(row.edges, x)
		}
		row.tc = d[3+2*n:]
	}
	if len(t.rows) == 0 {
		t.borders = p[0xd605]
	}
	if p.value(0x3403) != 0 || p.value(0x3466) != 0 {
		row.flags = "<w:cantSplit/>"
	}
	if h := int(int16(p.value(0x9407))); h != 0 {
		rule := "atLeast"
		if h < 0 {
			rule, h = "exact", -h
		}
		row.flags += fmt.Sprintf(`<w:trHeight w:val="%d" w:hRule="%s"/>`, h, rule)
	}
	if p.value(0x3404) != 0 {
		row.flags += "<w:tblHeader/>"
	}
	t.rows = append(t.rows, row)
	t.cells = nil
	return nil
}

// MS-DOC splits Shd arrays into groups of 22 cells. Prefer the resolved
// RGB values (including style effects) over raw and older indexed colors.
func (p docProps) cellShading(i int) string {
	if i >= 63 {
		return ""
	}
	var fore, back string
	pattern := 0
	n := 10 * (i % 22)
	shd := p[[3]uint16{0xd612, 0xd616, 0xd60c}[i/22]]
	if len(shd) < n+10 {
		shd = p[0xd670+uint16(i/22)]
	}
	if len(shd) >= n+10 {
		s := shd[n:]
		if s[3] == 0 {
			fore = fmt.Sprintf("%X", s[:3])
		}
		if s[7] == 0 {
			back = fmt.Sprintf("%X", s[4:7])
		}
		pattern = docU16(s[8:])
	} else if old := p[0xd609]; len(old) >= 2*(i+1) {
		v := docU16(old[2*i:])
		if idx := v & 31; idx < len(docPalette) {
			fore = docPalette[idx]
		}
		if idx := (v >> 5) & 31; idx < len(docPalette) {
			back = docPalette[idx]
		}
		pattern = v >> 10
	}
	if pattern == 0 && back == "" || pattern == 0xffff {
		return ""
	}
	patterns := [...]string{"clear", "solid", "pct5", "pct10", "pct20", "pct25", "pct30", "pct40", "pct50", "pct60", "pct70", "pct75", "pct80", "pct90",
		"horzStripe", "vertStripe", "reverseDiagStripe", "diagStripe", "horzCross", "diagCross",
		"thinHorzStripe", "thinVertStripe", "thinReverseDiagStripe", "thinDiagStripe", "thinHorzCross", "thinDiagCross",
		0x25: "pct12", 0x26: "pct15", 0x2b: "pct35", 0x2c: "pct37", 0x2e: "pct45", 0x31: "pct55",
		0x33: "pct62", 0x34: "pct65", 0x39: "pct85", 0x3a: "pct87", 0x3c: "pct95"}
	if pattern >= len(patterns) || patterns[pattern] == "" {
		pattern = 0
	}
	if back == "" {
		back = "auto"
	}
	if fore == "" {
		fore = "auto"
	}
	return fmt.Sprintf(`<w:shd w:val="%s" w:color="%s" w:fill="%s"/>`, patterns[pattern], fore, back)
}

func (t *docTable) write(b *strings.Builder) error {
	if t.cell.Len() != 0 || len(t.cells) != 0 || len(t.rows) == 0 {
		return errInvalid
	}
	b.WriteString("<w:tbl>")
	if len(t.borders) >= 24 {
		b.WriteString("<w:tblPr><w:tblBorders>")
		for i, key := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
			side := t.borders[4*i:]
			style := map[byte]string{1: "single", 2: "thick", 3: "double", 6: "dotted", 7: "dashed", 8: "dotDash", 9: "dotDotDash"}[side[1]]
			if style != "" {
				fmt.Fprintf(b, `<w:%s w:val="%s" w:sz="%d"/>`, key, style, side[0])
			}
		}
		b.WriteString("</w:tblBorders></w:tblPr>")
	}
	var grid []int
	for _, row := range t.rows {
		grid = append(grid, row.edges...)
	}
	slices.Sort(grid)
	grid = slices.Compact(grid)
	b.WriteString("<w:tblGrid>")
	for i := 1; i < len(grid); i++ {
		fmt.Fprintf(b, `<w:gridCol w:w="%d"/>`, grid[i]-grid[i-1])
	}
	b.WriteString("</w:tblGrid>")
	for _, row := range t.rows {
		b.WriteString("<w:tr>")
		if row.flags != "" {
			b.WriteString("<w:trPr>" + row.flags + "</w:trPr>")
		}
		for i, cell := range row.cells {
			b.WriteString("<w:tc><w:tcPr>")
			if len(row.edges) > 0 {
				left, right := row.edges[i], row.edges[i+1]
				lo, _ := slices.BinarySearch(grid, left)
				hi, _ := slices.BinarySearch(grid, right)
				fmt.Fprintf(b, `<w:tcW w:type="dxa" w:w="%d"/>`, right-left)
				if hi-lo > 1 {
					fmt.Fprintf(b, `<w:gridSpan w:val="%d"/>`, hi-lo)
				}
				if len(row.tc) >= 20*(i+1) {
					switch row.tc[20*i] & 0x60 {
					case 0x60:
						b.WriteString(`<w:vMerge w:val="restart"/>`)
					case 0x20:
						b.WriteString(`<w:vMerge w:val="continue"/>`)
					}
				}
			}
			b.WriteString(row.shading[i])
			b.WriteString("</w:tcPr>")
			b.WriteString(cell)
			b.WriteString("</w:tc>")
			if b.Len() > maxXML {
				return errLimit
			}
		}
		b.WriteString("</w:tr>")
	}
	b.WriteString("</w:tbl>")
	*t = docTable{}
	return nil
}
