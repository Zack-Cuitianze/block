package app

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"github.com/xuri/efp"
	"github.com/xuri/excelize/v2"
)

func (part *workbookSheet) checkSpill(p csvPoint) error {
	if src, ok := part.spills[p]; ok && p != src {
		addr, _ := excelize.CoordinatesToCellName(src.col+1, src.row+1)
		return fmt.Errorf(theme.Tr("这是溢出结果，请在 %s 编辑公式。", "This is a spill result. Edit the formula in %s."), addr)
	}
	return nil
}

func (part *workbookSheet) isDynamicSpill(r worksheetRange) bool {
	src, ok := part.spills[r.first]
	return ok && src == r.first
}

// Identify the metadata slot rather than assuming cm=1. Other cell metadata
// and legacy Ctrl+Shift+Enter arrays do not grant permission to edit a group.
func dynamicSlot(f *excelize.File) string {
	item, ok := f.Pkg.Load("xl/metadata.xml")
	if !ok {
		return ""
	}
	var meta struct {
		Types []struct {
			Name string `xml:"name,attr"`
		} `xml:"metadataTypes>metadataType"`
		Cells []struct {
			Entries []struct {
				T int `xml:"t,attr"`
				V int `xml:"v,attr"`
			} `xml:"rc"`
		} `xml:"cellMetadata>bk"`
		Future []struct {
			Name    string `xml:"name,attr"`
			Entries []struct {
				Dynamic bool `xml:"fDynamic,attr"`
			} `xml:"bk>extLst>ext>dynamicArrayProperties"`
		} `xml:"futureMetadata"`
	}
	raw, _ := item.([]byte)
	if xml.Unmarshal(raw, &meta) != nil {
		return ""
	}
	for i, cell := range meta.Cells {
		if len(cell.Entries) != 1 {
			continue
		}
		e := cell.Entries[0]
		if e.T <= 0 || e.T > len(meta.Types) || meta.Types[e.T-1].Name != "XLDAPR" {
			continue
		}
		for _, future := range meta.Future {
			if future.Name == "XLDAPR" && e.V >= 0 && e.V < len(future.Entries) && future.Entries[e.V].Dynamic {
				return strconv.Itoa(i + 1)
			}
		}
	}
	return ""
}

func spillAttr(elem xml.StartElement, name string) string {
	for _, a := range elem.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// Excel's spill children are cached results, not ordinary input cells. Only
// discard those values if the anchor explicitly owns the span and its native
// metadata identifies a dynamic formula. Never erase a second formula.
type spillFormula struct {
	cell, expr          string
	span                worksheetRange
	native, unsupported bool
}

func visitSpills(raw []byte, slot string, visit func(spillFormula) error) error {
	if !bytes.Contains(raw, []byte("<f")) && !bytes.Contains(raw, []byte(":f")) || !worksheetArrayCall.Match(raw) && !bytes.Contains(raw, []byte("#")) {
		return nil
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var cell, cm string
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch tag := t.(type) {
		case xml.StartElement:
			if tag.Name.Local == "c" {
				cell, cm = spillAttr(tag, "r"), spillAttr(tag, "cm")
				continue
			}
			if tag.Name.Local != "f" || cell == "" {
				continue
			}
			var expr string
			if err := d.DecodeElement(&expr, &tag); err != nil {
				return err
			}
			expr = worksheetSpillReferences(expr)
			if !worksheetArrayCall.MatchString(worksheetString.ReplaceAllString(expr, "")) {
				continue
			}
			record := spillFormula{cell: cell, expr: expr}
			kind := spillAttr(tag, "t")
			if kind == "array" {
				if slot == "" || slot != cm {
					continue
				}
				start, end, hasEnd := strings.Cut(spillAttr(tag, "ref"), ":")
				if !hasEnd {
					end = start
				}
				span, err := worksheetBounds(start, end)
				if err != nil || start != cell || span.first.row > span.last.row || span.first.col > span.last.col || span.last.row >= csvMaxRows || span.last.col >= csvMaxColumns {
					continue
				}
				record.span, record.native = span, true
				record.unsupported = !knownSpillCalls(expr)
			} else if kind != "" && kind != "normal" || cm != "" && cm != slot {
				continue
			}
			if err := visit(record); err != nil {
				return err
			}
		case xml.EndElement:
			if tag.Name.Local == "c" {
				cell = ""
			}
		}
	}
}

// Keep the original range and its cache intact when the workbook relies
// on an Excel-only function nested inside an otherwise supported array.
func knownSpillCalls(expr string) bool {
	tokens := worksheetTokens(expr)
	for i, t := range tokens {
		if t.TSubType == efp.TokenSubTypeRange {
			if span, ok := parseWorksheetSpan(t.TValue); ok && (span.first.row == 0 || span.first.col == 0) {
				return false
			}
		}
		if t.TType != efp.TokenTypeFunction || t.TSubType != efp.TokenSubTypeStart {
			continue
		}
		name := functionName(t)
		if nativeArrayCall(name) || name == "LET" || name == "XMATCH" {
			continue
		}
		if !localWorksheetFunction(name) {
			return false
		}
		_, end := worksheetArgs(tokens, i)
		if end <= i || worksheetArrayCall.MatchString(formulaText(tokens[i:end+1])) {
			return false
		}
	}
	return len(tokens) > 0
}

func (f spillFormula) children(budget *int, visit func(csvPoint) error) error {
	if !f.native {
		return nil
	}
	r := f.span
	*budget -= (r.last.row - r.first.row + 1) * (r.last.col - r.first.col + 1)
	if *budget < 0 {
		return worksheetLimit()
	}
	for y := r.first.row; y <= r.last.row; y++ {
		for x := r.first.col; x <= r.last.col; x++ {
			p := csvPoint{y, x}
			if p != r.first {
				if err := visit(p); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// A syntactically supported formula may depend on an unavailable name,
// an unsupported operand or a dependency outside the calculation budget.
// Probe existing multi-cell caches in an isolated calculation image before
// treating a single cached value as disposable.
func cachedSpillSupport(data []byte) func(worksheetRef) bool {
	var supported map[worksheetRef]bool
	return func(ref worksheetRef) bool {
		if supported == nil {
			supported = make(map[worksheetRef]bool)
			f, err := openWorkbook(data)
			if err != nil {
				return false
			}
			defer f.Close()
			c := newWorksheetCalculation(f)
			c.spillIndex()
			for anchor, result := range c.spill.results {
				supported[anchor] = result.width > 0
			}
		}
		return supported[ref]
	}
}

func (part *workbookSheet) readSpillCells(data []byte, f *excelize.File, name string, records [][]string) error {
	slot := dynamicSlot(f)
	if slot == "" {
		return nil
	}
	raw, err := worksheetXML(data, f, name)
	if err != nil {
		return err
	}
	budget := csvMaxFields
	supported := cachedSpillSupport(data)
	return visitSpills(raw, slot, func(rec spillFormula) error {
		if rec.unsupported || !rec.native || rec.span.first == rec.span.last || !supported(worksheetRef{name, rec.cell}) {
			return nil
		}
		return rec.children(&budget, func(p csvPoint) error {
			if p.row >= len(records) || p.col >= len(records[p.row]) {
				return nil
			}
			cell, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
			if expr, err := f.GetCellFormula(name, cell); err != nil || expr != "" {
				return unsafeWorksheetAxis()
			}
			records[p.row][p.col] = ""
			return nil
		})
	})
}

// Only anchors above and to the left of a referenced range can produce
// values in it. Track pending rows per column in worksheet order.
type spillOrigin struct {
	ref worksheetRef
	row int
}
type worksheetSpillPlan struct {
	pending   map[string]map[int][]spillOrigin
	expr      map[worksheetRef]string
	results   map[worksheetRef]sheetArray
	projected map[worksheetRef]arrayCell
	blocked   map[string][]worksheetRange
}

func (c *worksheetCalculation) spillIndex() {
	if c.spill != nil {
		return
	}
	c.spill = &worksheetSpillPlan{
		pending:   make(map[string]map[int][]spillOrigin),
		expr:      make(map[worksheetRef]string),
		results:   make(map[worksheetRef]sheetArray),
		projected: make(map[worksheetRef]arrayCell),
		blocked:   make(map[string][]worksheetRange),
	}
	item, _ := c.f.Pkg.Load("xl/_rels/workbook.xml.rels")
	raw, _ := item.([]byte)
	var rels struct {
		Items []workbookLink `xml:"Relationship"`
	}
	if xml.Unmarshal(raw, &rels) != nil {
		return
	}
	targets := make(map[string]string)
	for _, v := range rels.Items {
		if !strings.HasSuffix(v.Type, "/worksheet") {
			continue
		}
		target := v.Target
		if !path.IsAbs(target) {
			target = path.Join("xl", target)
		}
		targets[v.ID] = strings.TrimPrefix(target, "/")
	}
	var order []worksheetRef
	budget := csvMaxFields
	slot := dynamicSlot(c.f)
	for _, sheet := range c.f.WorkBook.Sheets.Sheet {
		item, _ := c.f.Pkg.Load(targets[sheet.ID])
		raw, _ := item.([]byte)
		before := len(order)
		err := visitSpills(raw, slot, func(rec spillFormula) error {
			if rec.unsupported {
				return nil
			}
			ref := worksheetRef{sheet.Name, rec.cell}
			if x, y, err := excelize.CellNameToCoordinates(rec.cell); err == nil {
				if c.spill.pending[sheet.Name] == nil {
					c.spill.pending[sheet.Name] = make(map[int][]spillOrigin)
				}
				c.spill.pending[sheet.Name][x] = append(c.spill.pending[sheet.Name][x], spillOrigin{ref, y})
			}
			c.spill.expr[ref] = rec.expr
			order = append(order, ref)
			return rec.children(&budget, func(p csvPoint) error {
				addr, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
				return clearSpillCache(c.f, sheet.Name, addr)
			})
		})
		if err != nil {
			c.remaining = 0
			return
		}
		if before == len(order) {
			continue
		}
		merges, err := c.f.GetMergeCells(sheet.Name, true)
		if err != nil {
			c.remaining = 0
			return
		}
		for _, m := range merges {
			span, err := worksheetBounds(m.GetStartAxis(), m.GetEndAxis())
			if err == nil {
				c.spill.blocked[sheet.Name] = append(c.spill.blocked[sheet.Name], span)
			}
		}
		tables, _ := c.f.GetTables(sheet.Name)
		for _, t := range tables {
			start, end, ok := strings.Cut(t.Range, ":")
			if ok {
				if span, err := worksheetBounds(start, end); err == nil {
					c.spill.blocked[sheet.Name] = append(c.spill.blocked[sheet.Name], span)
				}
			}
		}
	}
	for _, ref := range order {
		c.resolveSpill(ref, 0)
	}
	c.spill.pending = nil
}

// Resolve potential producers before reading virtual children. A reference
// need not name the anchor (e.g. TRANSPOSE(D3:D4) with SEQUENCE in D2).
func (c *worksheetCalculation) resolveSpillInputs(sheet string, row, col, depth int) {
	if c.spill == nil || len(c.spill.pending[sheet]) == 0 || depth >= 46 {
		return
	}
	for x := 1; x <= min(col, csvMaxColumns); x++ {
		for len(c.spill.pending[sheet][x]) > 0 {
			queue := c.spill.pending[sheet][x]
			if queue[0].row > row {
				break
			}
			c.spill.pending[sheet][x] = queue[1:]
			c.resolveSpill(queue[0].ref, depth+1)
		}
	}
}

func clearSpillCache(f *excelize.File, sheet, cell string) error {
	if expr, err := f.GetCellFormula(sheet, cell); err != nil || expr != "" {
		return unsafeWorksheetAxis()
	}
	kind, err := f.GetCellType(sheet, cell)
	if err != nil {
		return err
	}
	raw, err := f.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	if err != nil || raw == "" && kind == excelize.CellTypeUnset {
		return err
	}
	return f.SetCellValue(sheet, cell, nil)
}

func (c *worksheetCalculation) resolveSpill(ref worksheetRef, depth int) (out sheetArray) {
	if a, ok := c.spill.results[ref]; ok {
		return a
	}
	if depth > 48 || c.remaining <= 0 {
		return sheetArray{}
	}
	c.spill.results[ref] = sheetArray{} // recursion sentinel
	defer func() {
		if recover() != nil {
			out = sheetArray{}
		}
	}()
	expr := c.spill.expr[ref]
	if externalFormula.MatchString(worksheetString.ReplaceAllString(expr, "")) {
		return sheetArray{}
	}
	maxTokens := 8192
	tokens := lowerWorksheetCalls(worksheetTokens(expr), nil, &maxTokens)
	a := c.arrayEval(ref, tokens, depth+1)
	if a.width == 0 {
		return sheetArray{}
	}
	x, y, err := excelize.CellNameToCoordinates(ref.cell)
	if err != nil {
		return sheetArray{}
	}
	right, bottom := x+a.width-1, y+a.rows()-1
	if x > csvMaxColumns || y > csvMaxRows || len(a.cells) > csvMaxFields-len(c.spill.projected) {
		return sheetArray{}
	}
	if right > csvMaxColumns || bottom > csvMaxRows || bottom*right > 4*csvMaxFields {
		a = arrayError("#SPILL!")
	}
	if len(a.cells) > 1 {
		for _, m := range c.spill.blocked[ref.sheet] {
			if m.first.col < right && m.first.row < bottom && m.last.col >= x-1 && m.last.row >= y-1 {
				a = arrayError("#SPILL!")
				break
			}
		}
	}
	for i := 1; i < len(a.cells); i++ {
		cell, _ := excelize.CoordinatesToCellName(x+i%a.width, y+i/a.width)
		target := worksheetRef{ref.sheet, cell}
		_, reserved := c.spill.projected[target]
		expr, err := c.f.GetCellFormula(ref.sheet, cell)
		raw, err2 := c.f.GetCellValue(ref.sheet, cell, excelize.Options{RawCellValue: true})
		kind, err3 := c.f.GetCellType(ref.sheet, cell)
		if reserved || expr != "" || raw != "" || kind == excelize.CellTypeSharedString || kind == excelize.CellTypeInlineString || err != nil || err2 != nil || err3 != nil {
			a = arrayError("#SPILL!")
			break
		}
	}
	// Publish to the calculation image only after the entire range is free.
	// This allows ordinary formulas such as SUM(E2:E8) to see spill results.
	for i, v := range a.cells {
		cell, _ := excelize.CoordinatesToCellName(x+i%a.width, y+i/a.width)
		target := worksheetRef{ref.sheet, cell}
		if v.kind == 0 {
			v = arrayNumber(0)
			a.cells[i] = v
		}
		c.spill.projected[target] = v
		var value any = v.text
		switch v.kind {
		case 'n':
			value, _ = v.number()
		case 'b':
			value = v.text == "TRUE"
		}
		if err := c.f.SetCellValue(ref.sheet, cell, value); err != nil {
			return sheetArray{}
		}
	}
	c.spill.results[ref] = a
	return a
}

func (part *workbookSheet) showSpills(c *worksheetCalculation) {
	for p, anchor := range part.spills {
		if p != anchor && !part.formulas[p] {
			delete(part.display, p)
		}
	}
	clear(part.spills)
	c.spillIndex()
	g := part.grid.ready
	if g == nil {
		g = part.grid.sheet
	}
	if g == nil {
		return
	}
	for ref, a := range c.spill.results {
		if ref.sheet != part.state.Label || a.width == 0 {
			continue
		}
		x, y, _ := excelize.CellNameToCoordinates(ref.cell)
		anchor := csvPoint{y - 1, x - 1}
		if part.spills == nil {
			part.spills = make(map[csvPoint]csvPoint)
		}
		for i, v := range a.cells {
			p := csvPoint{y - 1 + i/a.width, x - 1 + i%a.width}
			part.spills[p] = anchor
			if part.hiddenCols[p.col] || part.hiddenRows[p.row] {
				continue
			}
			addr, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
			shown, err := c.f.GetCellValue(ref.sheet, addr)
			if err != nil || v.kind == 'e' {
				shown = v.text
			}
			part.display[p] = shown
		}
		// Virtual rows share the end-of-buffer offset until first edited. They
		// expose the spill without committing blank strings to the document.
		for len(g.rows) < y+a.rows()-1 {
			g.rows = append(g.rows, nil)
			g.starts = append(g.starts, part.state.Buffer.Len())
		}
		for len(g.columns) < x+a.width {
			g.columns = append(g.columns, ui.TableColumn{ID: strconv.Itoa(len(g.columns) - 1), Width: 96, MinWidth: 56, Sortable: true})
		}
	}
}

// A spill can extend beyond the existing input buffer. Create physical
// records only when the user types beside one of those virtual rows.
func (g *csvSheet) spillPadding(row, end int, missingLF bool) string {
	if g.display == nil || row < 1 || g.starts[row] != end {
		return ""
	}
	first := row
	for first > 0 && g.starts[first-1] == end {
		first--
	}
	if missingLF {
		first--
	}
	return strings.Repeat("\n", row-first)
}
