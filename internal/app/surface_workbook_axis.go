package app

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"

	"github.com/xuri/efp"
	"github.com/xuri/excelize/v2"
)

// Capture addresses before Excelize adjusts references. Its insert/delete
// operations can change literals, move absolute endpoints inconsistently, or
// retain a reference to a different cell after a deletion.
type worksheetShift struct {
	sheet       string
	row, insert bool
	at, from    int
}

func (a worksheetShift) shift(r *worksheetSpan) bool {
	first, last := &r.first.col, &r.last.col
	limit := excelize.MaxColumns
	if a.row {
		first, last = &r.first.row, &r.last.row
		limit = excelize.TotalRows
	}
	if *first > *last {
		return false
	}
	if a.from > 0 {
		lo, hi := min(a.from, a.at), max(a.from, a.at)
		if *first <= lo && *last >= hi {
			return true
		}
		start, end := a.moveIndex(*first), a.moveIndex(*last)
		// A non-contiguous result cannot be expressed by one A1 interval.
		if end-start != *last-*first {
			return false
		}
		*first, *last = start, end
		return true
	}
	if a.insert {
		if *first >= a.at {
			*first++
		}
		if *last >= a.at {
			*last++
		}
		return *last <= limit
	}
	if *first == a.at && *last == a.at {
		return false
	}
	if *first > a.at {
		*first--
	}
	if *last >= a.at {
		*last--
	}
	return true
}

func (a worksheetShift) formula(sheet, expr string) (string, error) {
	if expr == "" {
		return "", nil
	}
	tokens := worksheetTokens(strings.TrimPrefix(expr, "="))
	if len(tokens) == 0 {
		return "", unsafeWorksheetAxis()
	}
	changed := false
	for i, t := range tokens {
		if t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart {
			switch functionName(t) {
			case "INDIRECT", "OFFSET", "ARRAY", "ARRAYROW":
				return "", unsafeWorksheetAxis()
			}
		}
		if t.TSubType != efp.TokenSubTypeRange {
			continue
		}
		span, ok := parseWorksheetSpan(t.TValue)
		if !ok {
			// Tables are only allowed on other sheets. Their structured
			// column names do not follow this sheet's A1 coordinates.
			if strings.Contains(t.TValue, "[") && strings.HasSuffix(t.TValue, "]") && !strings.ContainsAny(t.TValue, "!|") {
				continue
			}
			// LET variables and defined names are resolved by their declarations.
			if strings.ContainsAny(t.TValue, ":![]|@#") {
				return "", unsafeWorksheetAxis()
			}
			continue
		}
		name := span.sheet
		if name == "" {
			name = sheet
		}
		if name == "" || strings.ContainsAny(name, ":[]") {
			return "", unsafeWorksheetAxis()
		}
		if !strings.EqualFold(name, a.sheet) {
			continue
		}
		old := span
		if !a.shift(&span) {
			return "", unsafeWorksheetAxis()
		}
		if span != old {
			tokens[i].TValue = span.operand()
			changed = true
		}
	}
	if !changed {
		return expr, nil
	}
	updated := formulaText(tokens)
	if strings.HasPrefix(expr, "=") {
		updated = "=" + updated
	}
	if worksheetFormulaTooLong(updated) {
		return "", unsafeWorksheetAxis()
	}
	return updated, nil
}

type worksheetPlan struct {
	formulas map[worksheetRef]string
	names    []string
	rules    map[string][]*excelize.DataValidation
}

func (a worksheetShift) plan(data []byte, f *excelize.File) (*worksheetPlan, error) {
	p := &worksheetPlan{formulas: make(map[worksheetRef]string), rules: make(map[string][]*excelize.DataValidation)}
	links, err := workbookLinks(data)
	if err != nil {
		return nil, err
	}
	sheets := make(map[string]string)
	for i, name := range f.GetSheetList() {
		sheets[links[f.WorkBook.Sheets.Sheet[i].ID].Target] = name
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, entry := range archive.File {
		n := entry.Name
		if sheet, ok := sheets[n]; ok {
			raw, err := workbookPart(entry)
			if err != nil {
				return nil, err
			}
			// A table on another sheet does not move. Its own formulas
			// are checked separately below, including calculated columns.
			if complexWorksheet.Match(raw) || sheet == a.sheet && bytes.Contains(raw, []byte("tablePart")) {
				return nil, unsafeWorksheetAxis()
			}
			err = visitWorkbookFormulas(raw, func(cell, expr string, grouped bool) error {
				if grouped || expr == "" || len(p.formulas) >= 100000 {
					return unsafeWorksheetAxis()
				}
				if sheet == a.sheet {
					position, ok := parseWorksheetSpan(cell)
					if !ok {
						return unsafeWorksheetAxis()
					}
					if !a.shift(&position) {
						if a.insert {
							return unsafeWorksheetAxis()
						}
						return nil // the formula itself is being deleted
					}
					cell = position.String()
				}
				updated, err := a.formula(sheet, expr)
				if err != nil {
					return err
				}
				p.formulas[worksheetRef{sheet, cell}] = updated
				return nil
			})
			if err != nil {
				return nil, err
			}
			if bytes.Contains(raw, []byte("dataValidation")) {
				rules, err := worksheetValidationRules(f, sheet, raw)
				if err != nil {
					return nil, err
				}
				for _, rule := range rules {
					original := rule.Sqref
					if sheet == a.sheet {
						var updated []string
						for _, sq := range strings.Fields(rule.Sqref) {
							span, ok := parseWorksheetSpan(sq)
							if !ok {
								return nil, unsafeWorksheetAxis()
							}
							if a.shift(&span) {
								updated = append(updated, span.String())
							} else if a.insert || a.from > 0 {
								return nil, unsafeWorksheetAxis()
							}
						}
						if len(updated) == 0 {
							continue
						}
						rule.Sqref = strings.Join(updated, " ")
					}
					for _, v := range []*string{&rule.Formula1, &rule.Formula2} {
						value, err := a.formula(sheet, *v)
						if err != nil {
							return nil, err
						}
						if a.from > 0 && sheet == a.sheet && original == rule.Sqref && value != *v {
							// A relative validator across the rotated interval
							// can require several new anchors, not just one.
							return nil, unsafeWorksheetAxis()
						}
						if *v != "" {
							var escaped bytes.Buffer
							if err = xml.EscapeText(&escaped, []byte(value)); err != nil {
								return nil, err
							}
							*v = escaped.String()
						}
					}
					p.rules[sheet] = append(p.rules[sheet], rule)
				}
				if err = f.DeleteDataValidation(sheet); err != nil {
					return nil, err
				}
			}
		} else if strings.HasPrefix(n, "xl/tables/") {
			raw, err := workbookPart(entry)
			if err != nil {
				return nil, err
			}
			if _, err := adjustWorksheetXML(raw, a.sheet, ""); err != nil {
				return nil, unsafeWorksheetAxis()
			}
		} else if strings.HasPrefix(n, "xl/") && (strings.Contains(n, "/pivot") || strings.Contains(n, "/drawing") || strings.Contains(n, "/chart") || strings.Contains(n, "/comment") || strings.Contains(n, "/externalLinks/")) {
			return nil, unsafeWorksheetAxis()
		}
	}
	if defined := f.WorkBook.DefinedNames; defined != nil {
		for _, n := range defined.DefinedName {
			scope := ""
			if n.LocalSheetID != nil {
				scope = f.GetSheetName(*n.LocalSheetID)
			}
			expr, err := a.formula(scope, n.Data)
			if err != nil {
				return nil, err
			}
			p.names = append(p.names, expr)
		}
	}
	return p, nil
}

func (p *worksheetPlan) apply(f *excelize.File) error {
	for ref, expr := range p.formulas {
		current, err := f.GetCellFormula(ref.sheet, ref.cell)
		if err != nil || current == "" {
			return unsafeWorksheetAxis()
		}
		if current != expr {
			if err = f.SetCellFormula(ref.sheet, ref.cell, expr); err != nil {
				return err
			}
		}
	}
	for sheet, rules := range p.rules {
		for _, r := range rules {
			if err := f.AddDataValidation(sheet, r); err != nil {
				return err
			}
		}
	}
	if len(p.names) > 0 {
		names := f.WorkBook.DefinedNames
		if names == nil || len(names.DefinedName) != len(p.names) {
			return unsafeWorksheetAxis()
		}
		for i, expr := range p.names {
			names.DefinedName[i].Data = expr
		}
	}
	if len(p.formulas) > 0 {
		return invalidateWorksheetResults(f)
	}
	return nil
}

func visitWorkbookFormulas(raw []byte, visit func(cell, expr string, grouped bool) error) error {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var cell string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "c":
				cell = ""
				for _, a := range t.Attr {
					if a.Name.Local == "r" {
						cell = a.Value
					}
				}
			case "f":
				if cell == "" {
					return unsafeWorksheetAxis()
				}
				var expr string
				if err = d.DecodeElement(&expr, &t); err != nil {
					return err
				}
				if err = visit(cell, expr, len(t.Attr) > 0); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if t.Name.Local == "c" {
				cell = ""
			}
		}
	}
}
