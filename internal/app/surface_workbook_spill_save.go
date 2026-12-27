package app

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"block/internal/theme"
	"github.com/xuri/excelize/v2"
)

// An edited source may shrink, grow or remove an array. Only invalidate
// owned caches when the formula or its inputs changed. Retain the original
// ref and child values for unmodified arrays and unsupported expressions.
func (b *workbookView) clearSpillChildren(f *excelize.File, calc *worksheetCalculation) error {
	slot := dynamicSlot(f)
	if slot == "" {
		return nil
	}
	budget := csvMaxFields
	supported := cachedSpillSupport(b.data)
	links, err := workbookLinks(b.data)
	if err != nil {
		return err
	}
	for i, sheet := range f.GetSheetList() {
		if !strings.HasSuffix(links[f.WorkBook.Sheets.Sheet[i].ID].Type, "/worksheet") {
			continue
		}
		raw, err := worksheetXML(b.data, f, sheet)
		if err != nil {
			return err
		}
		var merges []excelize.MergeCell
		checked := false
		err = visitSpills(raw, slot, func(rec spillFormula) error {
			if !rec.native {
				return nil
			}
			ref := worksheetRef{sheet, rec.cell}
			if !calc.cache.changed(ref) {
				if calc.local(ref, 0) {
					return nil
				}
				if rec.unsupported || !supported(ref) {
					if calc.preservedSpills == nil {
						calc.preservedSpills = make(map[worksheetRef]bool)
					}
					calc.preservedSpills[ref] = true
					return nil
				}
				// Drop the old range before assigning its new dynamic marker on write.
				if err := writeWorksheetValue(f, sheet, rec.cell, worksheetFormula(rec.expr)); err != nil {
					return err
				}
			}
			if rec.span.first == rec.span.last {
				return nil
			}
			if !checked {
				merges, err = f.GetMergeCells(sheet, true)
				if err != nil {
					return err
				}
				checked = true
			}
			// SetCellValue resolves merged children to their top-left cell, which
			// can be outside a malformed spill range. Leave the original untouched.
			for _, m := range merges {
				r, err := worksheetBounds(m.GetStartAxis(), m.GetEndAxis())
				if err != nil || r.first.row <= rec.span.last.row && r.last.row >= rec.span.first.row && r.first.col <= rec.span.last.col && r.last.col >= rec.span.first.col {
					return spillMetadataError()
				}
			}
			return rec.children(&budget, func(p csvPoint) error {
				cell, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
				return clearSpillCache(f, sheet, cell)
			})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

const dynamicMetadata = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<metadata xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:xda="http://schemas.microsoft.com/office/spreadsheetml/2017/dynamicarray">
<metadataTypes count="1"><metadataType name="XLDAPR" minSupportedVersion="120000" copy="1" pasteAll="1" pasteValues="1" merge="1" splitFirst="1" rowColShift="1" clearFormats="1" clearComments="1" assign="1" coerce="1" cellMeta="1"/></metadataTypes>
<futureMetadata name="XLDAPR" count="1"><bk><extLst><ext uri="{bdbb8cdc-fa1e-496e-a857-3c3f30c029c3}"><xda:dynamicArrayProperties fDynamic="1" fCollapsed="0"/></ext></extLst></bk></futureMetadata>
<cellMetadata count="1"><bk><rc t="1" v="0"/></bk></cellMetadata></metadata>`

func spillMetadataError() error {
	return errors.New(theme.Tr("请在 Excel 中修改包含特殊元数据的数组公式。", "Edit array formulas containing custom metadata in Excel."))
}

// Keep Excel's dynamic-array metadata, including its relationship. With a
// normal <f> but no cm flag, Excel may insert @ and calculate one value.
func (b *workbookView) writeSpillCells(data []byte) ([]byte, error) {
	part := b.current()
	needs := false
	if part.grid.ready != nil {
		for i, row := range part.grid.ready.rows {
			for j, v := range row {
				if strings.HasPrefix(v, "=") && v != part.saved.value(i, j) && worksheetArrayCall.MatchString(worksheetSpillReferences(v)) {
					needs = true
					break
				}
			}
			if needs {
				break
			}
		}
	}
	if !needs && !bytes.Contains(data, []byte("xl/metadata.xml")) {
		return data, nil
	}
	f, err := openWorkbook(data)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	links, err := workbookLinks(data)
	if err != nil {
		return nil, err
	}
	_, hasMeta := f.Pkg.Load("xl/metadata.xml")
	slot := dynamicSlot(f)
	if hasMeta && slot == "" {
		if needs {
			return nil, spillMetadataError()
		}
		return data, nil
	}
	if !hasMeta {
		slot = "1"
	}
	replacements := map[string][]byte{}
	for i, sheet := range f.GetSheetList() {
		link := links[f.WorkBook.Sheets.Sheet[i].ID]
		if !strings.HasSuffix(link.Type, "/worksheet") {
			continue
		}
		raw, err := worksheetXML(data, f, sheet)
		if err != nil {
			return nil, err
		}
		var edits map[string]bool
		if b.active == sheet {
			edits = map[string]bool{}
			for p, src := range part.spills {
				if p == src && part.grid.ready != nil && part.saved.value(p.row, p.col) != part.grid.ready.value(p.row, p.col) {
					addr, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
					edits[addr] = false
				}
			}
		}
		err = visitSpills(raw, slot, func(rec spillFormula) error {
			if rec.native {
				return nil
			}
			if edits == nil {
				edits = map[string]bool{}
			}
			edits[rec.cell] = true
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(edits) == 0 {
			continue
		}
		updated, err := rewriteSpillAnchors(raw, slot, edits)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(raw, updated) {
			replacements[link.Target] = updated
		}
	}
	if len(replacements) == 0 {
		return data, nil
	}
	if !hasMeta {
		replacements["xl/metadata.xml"] = []byte(dynamicMetadata)
		for _, r := range links {
			if strings.HasSuffix(r.Type, "/sheetMetadata") {
				return nil, spillMetadataError()
			}
		}
		id := "rIdBlockArrays"
		for i := 1; links[id].ID != ""; i++ {
			id = "rIdBlockArrays" + strconv.Itoa(i)
		}
		for name, tag := range map[string]string{
			"xl/_rels/workbook.xml.rels": `<Relationship Id="` + id + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sheetMetadata" Target="metadata.xml"/>`,
			"[Content_Types].xml":        `<Override PartName="/xl/metadata.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheetMetadata+xml"/>`,
		} {
			item, _ := f.Pkg.Load(name)
			raw, _ := item.([]byte)
			end := bytes.LastIndex(raw, []byte("</"))
			if end < 0 {
				return nil, spillMetadataError()
			}
			insert := append(bytes.Clone(raw[:end]), tag...)
			replacements[name] = append(insert, raw[end:]...)
		}
	}
	return replaceWorkbookParts(data, replacements)
}

// Copy unchanged ZIP members verbatim and append new relationships or parts
// in deterministic order. Callers have validated their own XML and names.
func replaceWorkbookParts(data []byte, replacements map[string][]byte) ([]byte, error) {
	if len(replacements) == 0 {
		return data, nil
	}
	pending := maps.Clone(replacements)
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	write := func(filename string) error {
		w, err := zw.Create(filename)
		if err != nil {
			return err
		}
		_, err = w.Write(replacements[filename])
		delete(pending, filename)
		return err
	}
	for _, entry := range archive.File {
		if _, found := replacements[entry.Name]; found {
			if _, ok := pending[entry.Name]; !ok {
				return nil, unsafeWorksheetAxis()
			}
			err = write(entry.Name)
		} else {
			err = zw.Copy(entry)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(pending)) {
		if err = write(name); err != nil {
			return nil, err
		}
	}
	if err = zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

var spillCellAttr = regexp.MustCompile(`\s+cm="\d+"`)
var spillFormulaAttrs = regexp.MustCompile(`\s+(?:t|ref)="[^"]*"`)

func rewriteSpillAnchors(raw []byte, slot string, edits map[string]bool) ([]byte, error) {
	var out bytes.Buffer
	var pending string
	d := xml.NewDecoder(bytes.NewReader(raw))
	last := int64(0)
	for {
		start := d.InputOffset()
		tok, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		t, ok := tok.(xml.StartElement)
		if !ok {
			if e, end := tok.(xml.EndElement); end && e.Name.Local == "c" {
				pending = ""
			}
			continue
		}
		tag := raw[start:d.InputOffset()]
		switch t.Name.Local {
		case "c":
			addr := spillAttr(t, "r")
			dynamic, ok := edits[addr]
			if !ok {
				continue
			}
			if cm := spillAttr(t, "cm"); cm != "" && cm != slot {
				return nil, spillMetadataError()
			}
			tag = spillCellAttr.ReplaceAll(tag, nil)
			if dynamic {
				if _, _, err := excelize.CellNameToCoordinates(addr); err != nil {
					return nil, err
				}
				tag = append(bytes.Clone(tag[:len(tag)-1]), ` cm="`+slot+`">`...)
				pending = addr
			}
		case "f":
			if pending == "" {
				continue
			}
			tag = spillFormulaAttrs.ReplaceAll(tag, nil)
			tag = append(bytes.Clone(tag[:len(tag)-1]), ` t="array" ref="`+pending+`">`...)
			pending = ""
		default:
			continue
		}
		out.Write(raw[last:start])
		out.Write(tag)
		last = d.InputOffset()
	}
	out.Write(raw[last:])
	return out.Bytes(), nil
}
