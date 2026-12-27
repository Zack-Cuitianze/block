package app

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"

	"github.com/xuri/excelize/v2"
)

// An omitted prohibition can become a permission if rewritten as false.
// Keep original workbook and worksheet protections and protected ranges.
type workbookGuardXML struct {
	start, end int64
	body       []byte
}

func guardXML(raw []byte) (workbookGuardXML, error) {
	var span workbookGuardXML
	if !bytes.Contains(raw, []byte("Protection")) && !bytes.Contains(raw, []byte("protectedRanges")) {
		return span, nil
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			return span, nil
		}
		if err != nil {
			return span, err
		}
		switch e := tok.(type) {
		case xml.StartElement:
			if depth == 1 && (e.Name.Local == "sheetProtection" || e.Name.Local == "workbookProtection" || e.Name.Local == "protectedRanges") {
				if err = d.Skip(); err != nil {
					return span, err
				}
				if span.start == 0 {
					span.start = start
				}
				span.end = d.InputOffset()
				span.body = raw[span.start:span.end]
			} else {
				if span.start != 0 && depth == 1 {
					// The protection elements are adjacent in SpreadsheetML.
					// Preserve any comments or whitespace between them, but
					// never capture the contents of subsequent sheet elements.
					return span, nil
				}
				depth++
			}
		case xml.EndElement:
			depth--
		}
	}
}

// Large sheets can live outside the XML cache.
func (b *workbookView) readProtection(f *excelize.File, links map[string]workbookLink) error {
	b.guards = make(map[string][]byte)
	add := func(key string, data []byte) error {
		span, err := guardXML(data)
		if span.body != nil {
			b.guards[key] = bytes.Clone(span.body)
		}
		return err
	}
	if v, ok := f.Pkg.Load("xl/workbook.xml"); ok {
		raw, _ := v.([]byte)
		if err := add("xl/workbook.xml", raw); err != nil {
			return err
		}
	}
	for _, sheet := range f.WorkBook.Sheets.Sheet {
		link := links[sheet.ID]
		if !strings.HasSuffix(link.Type, "/worksheet") {
			continue
		}
		v, _ := f.Pkg.Load(link.Target)
		raw, _ := v.([]byte)
		if raw == nil {
			var err error
			raw, err = worksheetXML(b.data, f, sheet.Name)
			if err != nil {
				return err
			}
		}
		if err := add(link.Target, raw); err != nil {
			return err
		}
	}
	return nil
}

func (b *workbookView) keepProtection(data []byte) ([]byte, error) {
	if len(b.guards) == 0 {
		return data, nil
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	changes := make(map[string][]byte)
	found := 0
	for _, entry := range z.File {
		old, ok := b.guards[entry.Name]
		if !ok {
			continue
		}
		found++
		raw, err := workbookPart(entry)
		if err != nil {
			return nil, err
		}
		span, err := guardXML(raw)
		if err != nil {
			return nil, err
		}
		if span.body == nil {
			return nil, unsafeWorksheetAxis()
		}
		if bytes.Equal(span.body, old) {
			continue
		}
		fixed := make([]byte, 0, len(raw)+len(old)-len(span.body))
		fixed = append(fixed, raw[:span.start]...)
		fixed = append(fixed, old...)
		changes[entry.Name] = append(fixed, raw[span.end:]...)
	}
	if found != len(b.guards) {
		return nil, unsafeWorksheetAxis()
	}
	if len(changes) == 0 {
		return data, nil
	}
	return replaceWorkbookParts(data, changes)
}
