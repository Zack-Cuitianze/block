package office

import (
	"bytes"
	"strings"

	"github.com/xuri/excelize/v2"
)

// Use the same bounded local calculation policy as the spreadsheet grid.
// The calculation handle is disposable. Only cached results, never lowered
// formulas from this handle, are copied to the actual chart workbook.
type ChartCalculator func(*excelize.File) func(sheet, cell string) (string, error)

type chartFormula struct {
	address   chartCell
	name, ref string
	cell      *Node
}

func refreshChartFormulas(data []byte, changes map[chartCell]chartEntry, calculate ChartCalculator) (out []byte, err error) {
	p, err := openEmbeddedSheet(data)
	if err != nil {
		return nil, err
	}
	var formulas []chartFormula
	for _, sheet := range p.parts[p.Main].root.Child("sheets").All("sheet") {
		name := sheet.Attr("name")
		root, err := p.XML(p.Rel(sheet.Part, sheet.RelID()))
		if err != nil {
			return nil, ErrChartSource
		}
		for _, f := range root.Child("sheetData").Descendants("f") {
			c := f.Parent()
			if c.Local != "c" || len(formulas) >= 8192 || f.Attr("t") == "array" || f.Attr("t") == "dataTable" || root.Child("sheetProtection") != nil {
				return nil, ErrChartRecalc
			}
			col, row, err := excelize.CellNameToCoordinates(c.Attr("r"))
			if err != nil {
				return nil, ErrChartSource
			}
			formulas = append(formulas, chartFormula{chartCell{strings.ToLower(name), row, col}, name, c.Attr("r"), c})
		}
	}
	if len(formulas) == 0 {
		return data, nil
	}
	if calculate == nil {
		return nil, ErrChartRecalc
	}
	defer func() {
		if recover() != nil {
			out = nil
			err = ErrChartRecalc
		}
	}()
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: maxExpanded, UnzipXMLSizeLimit: maxXML})
	if err != nil {
		return nil, ErrChartRecalc
	}
	defer f.Close()
	eval := calculate(f)
	out, _, err = p.Layout(nil, func(e *Editor) {
		for _, item := range formulas {
			value, err := eval(item.name, item.ref)
			numeric := item.cell.Attr("t") != "str"
			if err != nil || !validChartText(value) || numeric && !validNumber(value) {
				e.Fail(ErrChartRecalc)
				return
			}
			v := item.cell.Child("v")
			if v != nil && v.Text == value {
				continue
			}
			if v == nil {
				v = e.Insert(item.cell, item.cell.Child("extLst"), "x:v")
			}
			e.SetText(v, value)
			changes[item.address] = chartEntry{value, numeric}
		}
	})
	return out, err
}
