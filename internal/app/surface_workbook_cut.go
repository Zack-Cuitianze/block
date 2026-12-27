package app

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/xml"
	"io"
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/xuri/efp"
)

// Only an in-process cut can move a formula. The system clipboard keeps its
// normal plain-text representation for other apps. A fresh opaque marker
// distinguishes our cut from an unrelated clipboard write with the same value.
const cutFormulaFormat transfer.Format = "application/x-block-cell-cut"

type worksheetCut struct {
	key     string
	sheet   string
	version uint64
	src     csvPoint
}

func (s *TabSurface) cutFormula(g *csvSheet, svc ui.Services) bool {
	part := s.book.current()
	s.book.cut = nil
	rows, cols := g.selectedCells()
	containsFormula := false
	for _, row := range rows {
		for _, col := range cols {
			if part.formulas[csvPoint{row, col}] {
				containsFormula = true
				break
			}
		}
		if containsFormula {
			break
		}
	}
	if !containsFormula {
		return false
	}
	if len(rows) != 1 || len(cols) != 1 {
		s.setSourceSaveStatus(theme.Tr("请每次剪切一个公式单元格，原选区已保留。", "Cut one formula cell at a time. The selection is unchanged."))
		return true
	}
	p := csvPoint{rows[0], cols[0]}
	if _, err := part.checkEdit(p, ""); err != nil {
		s.setSourceSaveStatus(err.Error())
		return true
	}
	key := rand.Text()
	svc.WriteClipboardData(transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(g.displayValue(p.row, p.col))), transfer.Bytes(cutFormulaFormat, []byte(key)),
	)))
	marker, err := svc.ReadClipboardData(cutFormulaFormat).Read(cutFormulaFormat)
	if err != nil || string(marker) != key {
		s.setSourceSaveStatus(theme.Tr("剪贴板无法保留公式，请直接复制表达式。", "This clipboard cannot move a formula. Copy the expression directly."))
		return true
	}
	s.book.cut = &worksheetCut{key, s.book.active, s.csv.version, p}
	if s.OnNotify != nil {
		s.OnNotify(theme.Tr("在本表中粘贴后将移动公式。", "Paste on this sheet to move the formula."), "info")
	}
	return true
}

func (s *TabSurface) pasteFormula(g *csvSheet, svc ui.Services) bool {
	cut := s.book.cut
	if cut == nil {
		return false
	}
	marker, err := svc.ReadClipboardData(cutFormulaFormat).Read(cutFormulaFormat)
	if err != nil || string(marker) != cut.key {
		s.book.cut = nil
		return false
	}
	src, dst := cut.src, g.point()
	if cut.sheet != s.book.active || cut.version != s.csv.version || !g.singleCell() {
		s.setSourceSaveStatus(theme.Tr("请在原工作表中重新剪切并选择一个目标单元格。", "Cut again and select one destination cell on the original sheet."))
		return true
	}
	if dst == src {
		s.book.cut = nil
		return true
	}
	expression := g.value(src.row, src.col)
	typed, err := s.book.current().checkEdit(dst, expression)
	if err != nil {
		s.setSourceSaveStatus(err.Error())
		return true
	}
	if _, ok := typed.(worksheetFormula); !ok || !formulaMoveSafe(s.book.data, src, dst) {
		s.setSourceSaveStatus(theme.Tr("工作簿含关联或复杂引用，请在 Excel 中移动公式。原单元格已保留。", "Move linked or complex formulas in Excel. The original cell is unchanged."))
		return true
	}
	// Both edits go through the same validation, conditional save and undo.
	err = s.changeCSV(g, dst, false, func(lines []string) []string {
		set := func(p csvPoint, v string) {
			fields := g.tokens(lines[p.row])
			for len(fields) <= p.col {
				fields = append(fields, "")
			}
			fields[p.col] = g.encodeField(v, false)
			lines[p.row] = strings.Join(fields, string(g.separator))
		}
		set(src, "")
		set(dst, expression)
		return lines
	})
	if err == nil {
		s.book.cut = nil
	}
	return true
}

// Excel moves formulas without rebasing their relative references. Other
// formulas may need retargeting, including those on hidden sheets. Refuse
// the move when the original or destination address participates in a
// dependency we cannot safely rewrite; never clear the source speculatively.
func formulaMoveSafe(data []byte, src, dst csvPoint) bool {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return false
	}
	for _, entry := range archive.File {
		if !strings.HasPrefix(entry.Name, "xl/") || !strings.HasSuffix(entry.Name, ".xml") || entry.Name == "xl/sharedStrings.xml" {
			continue
		}
		raw, err := workbookPart(entry)
		if err != nil {
			return false
		}
		decoder := xml.NewDecoder(bytes.NewReader(raw))
		for {
			tok, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return false
			}
			el, ok := tok.(xml.StartElement)
			if !ok {
				continue
			}
			switch el.Name.Local {
			case "worksheetSource", "hyperlink", "tablePart":
				return false
			case "f", "formula", "formula1", "formula2", "definedName", "calculatedColumnFormula", "totalsRowFormula":
				var expr string
				if decoder.DecodeElement(&expr, &el) != nil {
					return false
				}
				if !formulaReferencesSafe(expr, src, dst) {
					return false
				}
			}
		}
	}
	return true
}

func formulaReferencesSafe(expr string, src, dst csvPoint) bool {
	tokens := worksheetTokens(strings.TrimPrefix(expr, "="))
	if len(tokens) == 0 {
		return false
	}
	for _, t := range tokens {
		if t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart && !localWorksheetFunction(t.TValue) {
			return false
		}
		if t.TSubType != efp.TokenSubTypeRange {
			continue
		}
		value := t.TValue[strings.LastIndexByte(t.TValue, '!')+1:]
		a, b, multi := strings.Cut(strings.ReplaceAll(value, "$", ""), ":")
		if !multi {
			b = a
		}
		span, err := worksheetBounds(a, b)
		if err != nil || span.first.row > span.last.row || span.first.col > span.last.col || span.contains(src) || span.contains(dst) {
			return false
		}
	}
	return true
}
