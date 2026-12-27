package app

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"slices"
	"strconv"

	"github.com/xuri/excelize/v2"
)

// A drag is a stable rotation: the source goes to the target and each
// intervening item moves by one. It never overwrites the target.
func (a worksheetShift) moveIndex(pos int) int {
	switch {
	case pos == a.from:
		return a.at
	case a.from < pos && pos <= a.at:
		return pos - 1
	case a.at <= pos && pos < a.from:
		return pos + 1
	}
	return pos
}

// Move the original OOXML records as units. A pass through displayed values
// would lose rich text, exact numeric values, styles, widths and row heights.
// The ordinary axis plan then repairs formulas against their old coordinates.
func (a worksheetShift) move(data []byte, f *excelize.File) ([]byte, error) {
	idx, err := f.GetSheetIndex(a.sheet)
	if err != nil || idx < 0 || a.from <= 0 || a.at <= 0 {
		return nil, unsafeWorksheetAxis()
	}
	links, err := workbookLinks(data)
	if err != nil {
		return nil, err
	}
	link := links[f.WorkBook.Sheets.Sheet[idx].ID]
	if link.Target == "" {
		return nil, unsafeWorksheetAxis()
	}
	return rewriteWorkbookXML(data, link.Target, func(raw []byte) ([]byte, error) {
		if complexWorksheet.Match(raw) || bytes.Contains(raw, []byte("tablePart")) {
			return nil, unsafeWorksheetAxis()
		}
		if !a.row {
			raw, err = a.reorderXML(raw, "col")
			if err != nil {
				return nil, err
			}
		}
		return a.reorderXML(raw, "row")
	})
}

type worksheetRecord struct {
	pos  int
	body []byte
}

var worksheetMoveAttrs = regexp.MustCompile(`\s+(r|spans|min|max)\s*=\s*(?:"[^"]*"|'[^']*')`)

// Only rewrite known address attributes in the start tag. Cell content is
// never searched for address-like text.
func worksheetMoveTag(tag []byte, attr string, value string) []byte {
	return worksheetMoveAttrs.ReplaceAllFunc(tag, func(found []byte) []byte {
		name, _, _ := bytes.Cut(found, []byte("="))
		if string(bytes.TrimSpace(name)) != attr {
			return found
		}
		if value == "" {
			return nil
		}
		return []byte(" " + attr + `="` + value + `"`)
	})
}

func (a worksheetShift) reorderXML(raw []byte, kind string) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var records []worksheetRecord
	var first, after int64
	for {
		start := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		el, ok := token.(xml.StartElement)
		if !ok || el.Name.Local != kind {
			continue
		}
		if len(records) == 0 {
			first = start
		} else if len(bytes.TrimSpace(raw[after:start])) != 0 {
			return nil, unsafeWorksheetAxis()
		}
		headerEnd := d.InputOffset()
		if err = d.Skip(); err != nil {
			return nil, err
		}
		after = d.InputOffset()
		attr := func(name string) string {
			for _, v := range el.Attr {
				if v.Name.Space == "" && v.Name.Local == name {
					return v.Value
				}
			}
			return ""
		}
		header := raw[start:headerEnd]
		body := raw[headerEnd:after]
		var pos int
		switch kind {
		case "col":
			lo, _ := strconv.Atoi(attr("min"))
			hi, _ := strconv.Atoi(attr("max"))
			interval := worksheetSpan{first: worksheetAddress{col: lo}, last: worksheetAddress{col: hi}}
			if lo < 1 || hi > excelize.MaxColumns || !a.shift(&interval) {
				return nil, unsafeWorksheetAxis()
			}
			pos = interval.first.col
			header = worksheetMoveTag(header, "min", strconv.Itoa(pos))
			header = worksheetMoveTag(header, "max", strconv.Itoa(interval.last.col))
		case "row":
			pos, _ = strconv.Atoi(attr("r"))
			if pos < 1 || pos > excelize.TotalRows {
				return nil, unsafeWorksheetAxis()
			}
			if a.row {
				if a.moveIndex(pos) == pos {
					records = append(records, worksheetRecord{pos, raw[start:after]})
					continue
				}
				pos = a.moveIndex(pos)
				header = worksheetMoveTag(header, "r", strconv.Itoa(pos))
			} else {
				// The optional spans field describes the old physical column order.
				header = worksheetMoveTag(header, "spans", "")
			}
			// Keep the enclosing tag when decoding cells so self-closing rows,
			// namespace declarations and the row end tag remain well formed.
			expanded := append(slices.Clone(header), body...)
			moved, err := a.reorderXML(expanded, "c")
			if err != nil {
				return nil, err
			}
			records = append(records, worksheetRecord{pos, moved})
			continue
		case "c":
			ref, ok := addressOf(attr("r"))
			if !ok || ref.col == 0 || ref.row == 0 {
				return nil, unsafeWorksheetAxis()
			}
			if a.row {
				ref.row = a.moveIndex(ref.row)
			} else {
				ref.col = a.moveIndex(ref.col)
			}
			pos = ref.col
			header = worksheetMoveTag(header, "r", ref.String())
		}
		records = append(records, worksheetRecord{pos, append(slices.Clone(header), body...)})
	}
	if len(records) == 0 {
		return raw, nil
	}
	slices.SortFunc(records, func(x, y worksheetRecord) int { return x.pos - y.pos })
	var out bytes.Buffer
	out.Grow(len(raw))
	out.Write(raw[:first])
	for i, record := range records {
		if i > 0 && records[i-1].pos == record.pos {
			return nil, unsafeWorksheetAxis()
		}
		out.Write(record.body)
	}
	out.Write(raw[after:])
	return out.Bytes(), nil
}
