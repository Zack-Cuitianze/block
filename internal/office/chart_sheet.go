package office

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

type chartCell struct {
	sheet    string
	row, col int
}
type chartEntry struct {
	text    string
	numeric bool
}

// Accept one continuous horizontal or vertical A1 range. A name, external
// book or different point count is never guessed from the cache position.
func chartAddress(formula string, index, length int) (chartCell, bool) {
	pos := strings.LastIndexByte(formula, '!')
	if pos < 1 || len(formula) > 512 || strings.ContainsAny(formula, "[]") {
		return chartCell{}, false
	}
	sheet := formula[:pos]
	if sheet[0] == '\'' {
		if len(sheet) < 2 || sheet[len(sheet)-1] != '\'' {
			return chartCell{}, false
		}
		sheet = strings.ReplaceAll(sheet[1:len(sheet)-1], "''", "'")
	}
	first, last, span := strings.Cut(formula[pos+1:], ":")
	if !span {
		last = first
	}
	x, y, e1 := excelize.CellNameToCoordinates(first)
	u, v, e2 := excelize.CellNameToCoordinates(last)
	if e1 != nil || e2 != nil || u < x || v < y || (u != x && v != y) || (u-x+v-y+1) != length {
		return chartCell{}, false
	}
	if x == u {
		y += index
	} else {
		x += index
	}
	return chartCell{strings.ToLower(sheet), y, x}, true
}

func openEmbeddedSheet(data []byte) (*Package, error) {
	p, err := openArchive(data)
	if err != nil || p.ReadOnly {
		return nil, ErrChartSource
	}
	root := p.parts[p.Main].root
	if root.Local != "workbook" || !officeNamespace(root.Space, "spreadsheetml") || root.Child("workbookProtection") != nil {
		return nil, ErrChartSource
	}
	return p, nil
}

func updateEmbeddedSheet(data []byte, changes map[chartCell]chartEntry, calculate ChartCalculator) ([]byte, error) {
	p, err := openEmbeddedSheet(data)
	if err != nil {
		return nil, err
	}
	sheets := map[string]string{}
	for _, s := range p.parts[p.Main].root.Child("sheets").All("sheet") {
		key := strings.ToLower(s.Attr("name"))
		if _, found := sheets[key]; found {
			return nil, ErrChartSource
		}
		sheets[key] = p.Rel(s.Part, s.RelID())
	}
	bySheet := map[string][]chartCell{}
	for cell := range changes {
		bySheet[cell.sheet] = append(bySheet[cell.sheet], cell)
	}
	out, _, err := p.Layout(nil, func(e *Editor) {
		for name, cells := range bySheet {
			root, err := p.XML(sheets[name])
			if err != nil || root.Local != "worksheet" || root.Child("sheetProtection") != nil || root.Child("sheetData") == nil {
				e.Fail(ErrChartSource)
				return
			}
			if err = extendChartDimension(e, root.Child("dimension"), cells); err != nil {
				e.Fail(err)
				return
			}
			if err = patchSheet(e, root.Child("sheetData"), cells, changes); err != nil {
				e.Fail(err)
				return
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return refreshChartFormulas(out, changes, calculate)
}

// Streaming readers stop at the declared bounds, even if the chart range
// already extends into blank rows or columns beyond the current data.
func extendChartDimension(e *Editor, d *Node, cells []chartCell) error {
	if d == nil {
		return nil
	}
	first, last, ok := strings.Cut(d.Attr("ref"), ":")
	if !ok {
		last = first
	}
	l, t, err1 := excelize.CellNameToCoordinates(first)
	r, b, err2 := excelize.CellNameToCoordinates(last)
	if err1 != nil || err2 != nil {
		return ErrChartSource
	}
	for _, c := range cells {
		l, t = min(l, c.col), min(t, c.row)
		r, b = max(r, c.col), max(b, c.row)
	}
	start, _ := excelize.CoordinatesToCellName(l, t)
	end, _ := excelize.CoordinatesToCellName(r, b)
	if start == "" || end == "" {
		return ErrChartSource
	}
	if start != first || end != last {
		e.SetAttr(d, "ref", start+":"+end)
	}
	return nil
}

// Patch only actual cells. Retain formatting and other zip parts, even
// ones that a workbook importer would not represent in its data model.
func patchSheet(e *Editor, grid *Node, cells []chartCell, changes map[chartCell]chartEntry) error {
	slices.SortFunc(cells, func(a, b chartCell) int {
		if a.row != b.row {
			return cmp.Compare(a.row, b.row)
		}
		return cmp.Compare(a.col, b.col)
	})
	// Array members can store only a cached value. The defining formula
	// and its protected rectangle live in a different cell.
	for _, formula := range grid.Descendants("f") {
		if formula.Attr("t") != "array" && formula.Attr("t") != "dataTable" {
			continue
		}
		start, end, ok := strings.Cut(formula.Attr("ref"), ":")
		if !ok {
			end = start
		}
		l, t, err1 := excelize.CellNameToCoordinates(start)
		r, b, err2 := excelize.CellNameToCoordinates(end)
		if err1 != nil || err2 != nil || l > r || t > b {
			return ErrChartSource
		}
		i, _ := slices.BinarySearchFunc(cells, t, func(c chartCell, row int) int { return cmp.Compare(c.row, row) })
		for ; i < len(cells) && cells[i].row <= b; i++ {
			if c := cells[i].col; c >= l && c <= r {
				return ErrChartFormula
			}
		}
	}
	rows := grid.All("row")
	ri := 0
	for len(cells) > 0 {
		row := cells[0].row
		var line *Node
		for ri < len(rows) {
			n, err := strconv.Atoi(rows[ri].Attr("r"))
			if err != nil {
				return ErrChartSource
			}
			if n == row {
				line = rows[ri]
				ri++
				break
			}
			if n > row {
				line = e.Insert(grid, rows[ri], "x:row")
				break
			}
			ri++
		}
		if line == nil {
			line = e.Append(grid, "x:row")
		}
		if line.Attr("r") == "" {
			e.SetAttr(line, "r", strconv.Itoa(row))
		}
		columns := line.All("c")
		ci := 0
		for len(cells) > 0 && cells[0].row == row {
			address := cells[0]
			cells = cells[1:]
			var cell *Node
			for ci < len(columns) {
				col, r, err := excelize.CellNameToCoordinates(columns[ci].Attr("r"))
				if err != nil || r != row {
					return ErrChartSource
				}
				if col == address.col {
					cell = columns[ci]
					ci++
					break
				}
				if col > address.col {
					cell = e.Insert(line, columns[ci], "x:c")
					break
				}
				ci++
			}
			if cell == nil {
				cell = e.Insert(line, line.Child("extLst"), "x:c")
			}
			if cell.Attr("r") == "" {
				ref, err := excelize.CoordinatesToCellName(address.col, row)
				if err != nil {
					return ErrChartSource
				}
				e.SetAttr(cell, "r", ref)
			}
			if cell.Child("f") != nil {
				return ErrChartFormula
			}
			if cell.Attr("cm") != "" || cell.Attr("vm") != "" {
				return ErrChartSource
			}
			value := changes[address]
			e.Delete(cell.Child("is"))
			e.Delete(cell.Child("v"))
			if value.text == "" {
				e.RemoveAttr(cell, "t")
			} else if value.numeric {
				e.SetAttr(cell, "t", "n")
				e.SetText(e.Insert(cell, cell.Child("extLst"), "x:v"), value.text)
			} else {
				// A shared string can also appear outside the plotted range.
				e.SetAttr(cell, "t", "inlineStr")
				t := e.Append(e.Insert(cell, cell.Child("extLst"), "x:is"), "x:t")
				e.SetAttr(t, "xml:space", "preserve")
				e.SetText(t, value.text)
			}
		}
	}
	return nil
}
