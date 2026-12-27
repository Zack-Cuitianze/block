package app

import (
	"bytes"
	"encoding/xml"
	"strconv"
	"strings"

	"github.com/xuri/efp"
	"github.com/xuri/excelize/v2"
)

// A reference has two coordinate systems. Inserting a row shifts even
// absolute coordinates. Copying a validation rule shifts only relative ones.
type worksheetAddress struct {
	col, row           int // one-based; zero denotes a whole row/column
	fixedCol, fixedRow bool
}

func addressOf(cell string) (worksheetAddress, bool) {
	var a worksheetAddress
	if cell == "" {
		return a, false
	}
	fixed := cell[0] == '$'
	if fixed {
		cell = cell[1:]
	}
	n := 0
	for n < len(cell) && (cell[n] >= 'A' && cell[n] <= 'Z' || cell[n] >= 'a' && cell[n] <= 'z') {
		n++
	}
	if n > 0 {
		col, err := excelize.ColumnNameToNumber(cell[:n])
		if err != nil || col > excelize.MaxColumns {
			return a, false
		}
		a.col, a.fixedCol = col, fixed
		cell = cell[n:]
		if cell == "" {
			return a, true
		}
		fixed = cell[0] == '$'
		if fixed {
			cell = cell[1:]
		}
	}
	if len(cell) == 0 || cell[0] < '1' || cell[0] > '9' {
		return a, false
	}
	row, err := strconv.Atoi(cell)
	if err != nil || row > excelize.TotalRows {
		return a, false
	}
	a.row, a.fixedRow = row, fixed
	return a, true
}

func (a worksheetAddress) String() string {
	var s string
	if a.col > 0 {
		if a.fixedCol {
			s = "$"
		}
		s += csvLetter(a.col - 1)
	}
	if a.row > 0 {
		if a.fixedRow {
			s += "$"
		}
		s += strconv.Itoa(a.row)
	}
	return s
}

type worksheetSpan struct {
	sheet       string
	first, last worksheetAddress
	multi       bool
}

func splitReference(raw string) (string, string) {
	if i := strings.LastIndexByte(raw, '!'); i >= 0 {
		return raw[:i], raw[i+1:]
	}
	return "", raw
}

func parseWorksheetSpan(raw string) (worksheetSpan, bool) {
	name, body := splitReference(raw)
	start, end, multi := strings.Cut(body, ":")
	a, ok := addressOf(start)
	if !ok || !multi && (a.row == 0 || a.col == 0) {
		return worksheetSpan{}, false
	}
	b := a
	if multi {
		if b, ok = addressOf(end); !ok || (a.col == 0) != (b.col == 0) || (a.row == 0) != (b.row == 0) {
			return worksheetSpan{}, false
		}
	}
	return worksheetSpan{name, a, b, multi}, true
}

func qualifiedReference(sheet, ref string) string {
	if sheet == "" {
		return ref
	}
	return "'" + strings.ReplaceAll(sheet, "'", "''") + "'!" + ref
}

func (r worksheetSpan) operand() string {
	if r.sheet != "" {
		return r.sheet + "!" + r.coordinates()
	}
	return r.coordinates()
}
func (r worksheetSpan) String() string { return qualifiedReference(r.sheet, r.coordinates()) }

// Expand a 3-D argument such as Jan:Mar!B2 only in the temporary evaluator.
// The workbook keeps the endpoints so later inserts remain part of the sum.
// A sheet span used in arithmetic cannot be replaced by comma-separated args.
func (c *worksheetCalculation) expandSheetRanges(tokens []efp.Token) ([]efp.Token, bool) {
	var out []efp.Token
	var stack []string
	start := 0
	for i, t := range tokens {
		switch t.TSubType {
		case efp.TokenSubTypeStart:
			stack = append(stack, functionName(t))
		case efp.TokenSubTypeStop:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case efp.TokenSubTypeRange:
			name, addr := splitReference(t.TValue)
			first, last, multi := strings.Cut(name, ":")
			if !multi {
				continue
			}
			if len(stack) == 0 || i == 0 || i+1 >= len(tokens) ||
				tokens[i-1].TSubType != efp.TokenSubTypeStart && tokens[i-1].TType != efp.TokenTypeArgument ||
				tokens[i+1].TSubType != efp.TokenSubTypeStop && tokens[i+1].TType != efp.TokenTypeArgument {
				return nil, false
			}
			switch stack[len(stack)-1] {
			case "SUM", "PRODUCT", "AVERAGE", "COUNT", "COUNTA", "MAX", "MIN", "STDEV", "STDEVP", "STDEV.S", "STDEV.P", "VAR", "VARP", "VAR.S", "VAR.P":
			default:
				return nil, false
			}
			a, err1 := c.f.GetSheetIndex(first)
			b, err2 := c.f.GetSheetIndex(last)
			if err1 != nil || err2 != nil || a < 0 || b < 0 {
				return nil, false
			}
			out = append(out, tokens[start:i]...)
			for j := min(a, b); j <= max(a, b); j++ {
				if len(out) > 8190 {
					return nil, false
				}
				if j != min(a, b) {
					out = append(out, efp.Token{TType: efp.TokenTypeArgument, TValue: ","})
				}
				t.TValue = c.f.GetSheetName(j) + "!" + addr
				out = append(out, t)
			}
			start = i + 1
		}
	}
	if out == nil {
		return nil, true
	}
	return append(out, tokens[start:]...), true
}

func (r worksheetSpan) coordinates() string {
	s := r.first.String()
	if r.multi {
		s += ":" + r.last.String()
	}
	return s
}

func (r *worksheetSpan) offset(delta csvPoint) bool {
	for _, p := range []*worksheetAddress{&r.first, &r.last} {
		if p.col != 0 && !p.fixedCol {
			p.col += delta.col
			if p.col < 1 || p.col > excelize.MaxColumns {
				return false
			}
		}
		if p.row != 0 && !p.fixedRow {
			p.row += delta.row
			if p.row < 1 || p.row > excelize.TotalRows {
				return false
			}
		}
	}
	return true
}

// Reassemble only formulas whose operands changed. Tokenizing first keeps
// names inside quoted text and function names such as LOG10 out of ref edits.
func formulaText(tokens []efp.Token) string {
	var b strings.Builder
	for _, t := range tokens {
		switch {
		case t.TSubType == efp.TokenSubTypeText:
			b.WriteString(`"` + strings.ReplaceAll(t.TValue, `"`, `""`) + `"`)
		case t.TSubType == efp.TokenSubTypeRange:
			b.WriteString(qualifiedReference(splitReference(t.TValue)))
		case t.TSubType == efp.TokenSubTypeStart:
			b.WriteString(t.TValue + "(")
		case t.TSubType == efp.TokenSubTypeStop:
			b.WriteByte(')')
		default:
			b.WriteString(t.TValue)
		}
	}
	return b.String()
}

func (c *worksheetCalculation) named(sheet, id string) (string, bool) {
	if c.names == nil {
		c.names = make(map[worksheetRef]string)
		for _, n := range c.f.GetDefinedName() {
			scope := n.Scope
			if scope == "Workbook" {
				scope = ""
			}
			c.names[worksheetRef{strings.ToUpper(scope), strings.ToUpper(n.Name)}] = strings.TrimPrefix(n.RefersTo, "=")
		}
	}
	id = strings.ToUpper(id)
	v, ok := c.names[worksheetRef{strings.ToUpper(sheet), id}]
	if !ok {
		v, ok = c.names[worksheetRef{"", id}]
	}
	return v, ok
}

// Use the relationship-backed table range and its column metadata, not the
// displayed header, which can be hidden. Totals never belong to the data body.
type worksheetTable struct {
	Name        string `xml:"name,attr"`
	DisplayName string `xml:"displayName,attr"`
	Ref         string `xml:"ref,attr"`
	Header      *int   `xml:"headerRowCount,attr"`
	Totals      int    `xml:"totalsRowCount,attr"`
	Columns     []struct {
		Name string `xml:"name,attr"`
	} `xml:"tableColumns>tableColumn"`
	sheet string
}

func (c *worksheetCalculation) loadTables() {
	c.tables = make(map[string]worksheetTable)
	c.f.Pkg.Range(func(k, v any) bool {
		name, _ := k.(string)
		if strings.HasPrefix(name, "xl/tables/") && strings.HasSuffix(name, ".xml") {
			raw, _ := v.([]byte)
			var t worksheetTable
			if xml.NewDecoder(bytes.NewReader(raw)).Decode(&t) == nil {
				if t.Name == "" {
					t.Name = t.DisplayName
				}
				c.tables[strings.ToUpper(t.Name)] = t
			}
		}
		return true
	})
	for _, sheet := range c.f.GetSheetList() {
		tables, _ := c.f.GetTables(sheet)
		for _, entry := range tables {
			id := strings.ToUpper(entry.Name)
			if t, ok := c.tables[id]; ok {
				t.sheet = sheet
				c.tables[id] = t
			}
		}
	}
}

func (c *worksheetCalculation) tableRange(ref worksheetRef, raw string) (worksheetSpan, bool) {
	var r worksheetSpan
	name, field, ok := strings.Cut(raw, "[")
	if !ok || !strings.HasSuffix(field, "]") {
		return r, false
	}
	field = field[:len(field)-1]
	thisRow := strings.HasPrefix(field, "@")
	field = strings.TrimPrefix(field, "@")
	if field == "" || strings.ContainsAny(field, "[]#") {
		return r, false
	}
	if c.tables == nil {
		c.loadTables()
	}
	pos, valid := addressOf(ref.cell)
	for _, t := range c.tables {
		if t.sheet == "" || name != "" && !strings.EqualFold(name, t.Name) && !strings.EqualFold(name, t.DisplayName) {
			continue
		}
		r, ok = parseWorksheetSpan(t.Ref)
		if !ok || len(t.Columns) != r.last.col-r.first.col+1 {
			continue
		}
		if name == "" && (ref.sheet != t.sheet || !valid || pos.col < r.first.col || pos.col > r.last.col || pos.row < r.first.row || pos.row > r.last.row) {
			continue
		}
		r.sheet = t.sheet
		if t.Header == nil || *t.Header != 0 {
			r.first.row++
		}
		r.last.row -= t.Totals
		if thisRow {
			if !valid || pos.row < r.first.row || pos.row > r.last.row {
				return r, false
			}
			r.first.row, r.last.row, r.multi = pos.row, pos.row, false
		}
		for i, col := range t.Columns {
			if strings.EqualFold(col.Name, field) {
				r.first.col += i
				r.last.col = r.first.col
				return r, r.first.row <= r.last.row
			}
		}
	}
	return r, false
}

// A name is resolved in its worksheet scope first. Restrict range expansion to
// simple A1 spans or a table column; expressions never cause external reads.
func (c *worksheetCalculation) resolve(ref worksheetRef, raw string) (worksheetSpan, bool) {
	if strings.Contains(raw, "[") {
		return c.tableRange(ref, raw)
	}
	if span, ok := parseWorksheetSpan(raw); ok {
		return span, true
	}
	sheet, id := splitReference(raw)
	if sheet == "" {
		sheet = ref.sheet
	}
	expr, ok := c.named(sheet, id)
	if !ok {
		return worksheetSpan{}, false
	}
	ts := worksheetTokens(expr)
	if len(ts) != 1 || ts[0].TSubType != efp.TokenSubTypeRange {
		return worksheetSpan{}, false
	}
	r, ok := parseWorksheetSpan(ts[0].TValue)
	// A relative defined name has no stable origin in a different sheet.
	if !ok || r.sheet == "" {
		return r, false
	}
	return r, true
}
