package app

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strconv"

	"block/internal/files"
)

func (s *legacySheet) setError(p csvPoint, code byte) error {
	value := legacyErrors[code]
	if value == "" {
		return errLegacyWorkbook
	}
	if len(s.values) >= csvMaxFields {
		return worksheetLimit()
	}
	s.errorCells[csvLetter(p.col)+strconv.Itoa(p.row+1)] = value
	s.values[p] = value
	return nil
}

// Excelize's stream writer cannot emit error cells. Restore the type only
// where BIFF explicitly marked an error, never by matching a string like
// "#DIV/0!". Both error literals and formula caches affect dependent cells.
func (w *legacyWorkbookWriter) restoreErrors(data []byte) ([]byte, error) {
	if len(w.errorCells) == 0 {
		return data, nil
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	parts := make(map[string][]byte)
	for _, entry := range archive.File {
		cells := w.errorCells[entry.Name]
		if len(cells) == 0 {
			continue
		}
		raw, err := workbookPart(entry)
		if err != nil {
			return nil, err
		}
		parts[entry.Name], err = legacyErrorXML(raw, cells)
		if err != nil {
			return nil, err
		}
	}
	if len(parts) != len(w.errorCells) {
		return nil, errLegacyWorkbook
	}
	out, err := replaceWorkbookParts(data, parts)
	if int64(len(out)) > files.PreviewLimit {
		return nil, worksheetLimit()
	}
	return out, err
}

// The input is the stream writer's own worksheet. Re-encode just the marked
// cells, keeping their style and any formula, and copy everything else as-is.
func legacyErrorXML(raw []byte, cells map[string]string) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var out bytes.Buffer
	var last int64
	for len(cells) != 0 {
		start := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			return nil, errLegacyWorkbook
		}
		if err != nil {
			return nil, err
		}
		tag, ok := token.(xml.StartElement)
		if !ok || tag.Name.Local != "c" {
			continue
		}
		ref := spillAttr(tag, "r")
		value, marked := cells[ref]
		if !marked {
			continue
		}
		var cell struct {
			Ref     string `xml:"r,attr"`
			Style   int    `xml:"s,attr,omitempty"`
			Type    string `xml:"t,attr"`
			Formula string `xml:"f,omitempty"`
			Value   string `xml:"v"`
		}
		if err := d.DecodeElement(&cell, &tag); err != nil {
			return nil, err
		}
		cell.Type, cell.Value = "e", value
		out.Write(raw[last:start])
		if err := xml.NewEncoder(&out).EncodeElement(cell, xml.StartElement{Name: xml.Name{Local: "c"}}); err != nil {
			return nil, err
		}
		last = d.InputOffset()
		delete(cells, ref)
	}
	out.Write(raw[last:])
	return out.Bytes(), nil
}
