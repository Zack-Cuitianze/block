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

// Other apps get ordinary text. Only the originating workbook can use the
// opaque marker to recover a formula or finish a cut.
const worksheetFormulaFormat transfer.Format = "application/x-block-cell-formula"

type worksheetClipboard struct {
	key     string
	sheet   string
	version uint64
	src     csvPoint
	cells   [][]worksheetClipboardCell // immutable snapshot; a cut just records src
}

type worksheetClipboardCell struct {
	text    string
	source  csvPoint
	formula bool
}

func (s *TabSurface) copyCSV(g *csvSheet, svc ui.Services) {
	if s.book == nil {
		g.copy(svc)
		return
	}
	s.book.clipboard = nil
	rows, cols := g.selectedCells()
	if !s.book.current().canSelectCells(rows, cols) {
		s.setSourceSaveStatus(protectedEditError().Error())
		return
	}
	if len(rows) == 0 || len(cols) == 0 || len(rows)*len(cols) > csvMaxFields || !s.book.current().hasFormula(rows, cols) {
		g.copy(svc)
		return
	}
	part := s.book.current()
	// The system clipboard always gets the visible values. Within this
	// workbook, include each spill source only once and leave its results
	// to the copied formula. A child copied without its source is a value.
	selectedRows := make(map[int]bool)
	var selectedCols [csvMaxColumns]bool
	if len(part.spills) > 0 {
		for _, r := range rows {
			selectedRows[r] = true
		}
		for _, c := range cols {
			selectedCols[c] = true
		}
	}
	clip := &worksheetClipboard{cells: make([][]worksheetClipboardCell, len(rows))}
	for i, r := range rows {
		clip.cells[i] = make([]worksheetClipboardCell, len(cols))
		for j, c := range cols {
			p := csvPoint{r, c}
			if src, spill := part.spills[p]; part.hiddenInput(p) || spill && src != p {
				if spill && src != p && selectedRows[src.row] && selectedCols[src.col] && !part.hiddenInput(src) && part.formulas[src] {
					continue
				}
				clip.cells[i][j] = worksheetClipboardCell{g.displayValue(r, c), p, false}
			} else {
				clip.cells[i][j] = worksheetClipboardCell{g.value(r, c), p, part.formulas[p]}
			}
		}
	}
	text := g.selectionText(rows, cols)
	if !s.markFormula(svc, clip, text) {
		svc.WriteClipboard(text)
	}
}

func (part *workbookSheet) hasFormula(rows, cols []int) bool {
	for _, r := range rows {
		for _, c := range cols {
			if part.formulas[csvPoint{r, c}] {
				return true
			}
		}
	}
	return false
}

func (s *TabSurface) markFormula(svc ui.Services, clip *worksheetClipboard, text string) bool {
	clip.key = rand.Text()
	svc.WriteClipboardData(transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(text)), transfer.Bytes(worksheetFormulaFormat, []byte(clip.key)),
	)))
	marker, err := svc.ReadClipboardData(worksheetFormulaFormat).Read(worksheetFormulaFormat)
	if err != nil || string(marker) != clip.key {
		return false
	}
	s.book.clipboard = clip
	return true
}

func (s *TabSurface) cutFormula(g *csvSheet, svc ui.Services) bool {
	part := s.book.current()
	s.book.clipboard = nil
	rows, cols := g.selectedCells()
	if !part.hasFormula(rows, cols) {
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
	if !s.markFormula(svc, &worksheetClipboard{sheet: s.book.active, version: s.csv.version, src: p}, g.displayValue(p.row, p.col)) {
		s.setSourceSaveStatus(theme.Tr("剪贴板无法保留公式，请直接复制表达式。", "This clipboard cannot move a formula. Copy the expression directly."))
		return true
	}
	if s.OnNotify != nil {
		s.OnNotify(theme.Tr("在本表中粘贴后将移动公式。", "Paste on this sheet to move the formula."), "info")
	}
	return true
}

func (s *TabSurface) pasteFormula(g *csvSheet, svc ui.Services) bool {
	clip := s.book.clipboard
	if clip == nil {
		return false
	}
	marker, err := svc.ReadClipboardData(worksheetFormulaFormat).Read(worksheetFormulaFormat)
	if err != nil || string(marker) != clip.key {
		s.book.clipboard = nil
		return false
	}
	if clip.cells != nil {
		if g.selected.Len() > 0 {
			s.pasteWorksheetCells(g, clip.cells)
		}
		return true
	}
	if !g.singleCell() {
		s.setSourceSaveStatus(theme.Tr("请选择一个目标单元格。", "Select one destination cell."))
		return true
	}
	src, dst := clip.src, g.point()
	if clip.sheet != s.book.active || clip.version != s.csv.version {
		s.setSourceSaveStatus(theme.Tr("请在原工作表中重新剪切。", "Cut again on the original sheet."))
		return true
	}
	if dst == src {
		s.book.clipboard = nil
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
		s.book.clipboard = nil
	}
	return true
}

// Translate every formula using its physical source and target coordinates.
// The entire rectangle is committed (and undone) in a single grid operation.
func (s *TabSurface) pasteWorksheetCells(g *csvSheet, cells [][]worksheetClipboardCell) {
	p, first := g.pasteOrigin()
	data := make([][]string, len(cells))
	for i, row := range cells {
		r := first + i
		if r < len(g.order) {
			r = g.order[r]
		}
		data[i] = make([]string, len(row))
		for j, cell := range row {
			value := cell.text
			if cell.formula {
				value = copyWorksheetFormula(value, csvPoint{r - cell.source.row, p.col + j - cell.source.col})
				if value == "" {
					s.setSourceSaveStatus(theme.Tr("无法安全调整公式引用，目标区域已保留。", "Cannot adjust formula references safely. The destination is unchanged."))
					return
				}
			} else if strings.HasPrefix(value, "=") {
				s.setSourceSaveStatus(theme.Tr("选区含以等号开头的纯文本，无法安全粘贴。", "The selection contains literal text starting with =. Paste canceled."))
				return
			}
			data[i][j] = value
		}
	}
	s.pasteCells(g, p, first, data)
}

// Rebase relative coordinates, preserving absolute anchors and quoted text.
func copyWorksheetFormula(formula string, delta csvPoint) string {
	if delta == (csvPoint{}) {
		return formula
	}
	tokens := worksheetTokens(strings.TrimPrefix(formula, "="))
	if len(tokens) == 0 {
		return ""
	}
	changed := false
	for i, t := range tokens {
		if t.TType == efp.TokenTypeFunction && functionName(t) == "ARRAY" {
			return ""
		}
		if t.TSubType != efp.TokenSubTypeRange {
			continue
		}
		r, ok := parseWorksheetSpan(t.TValue)
		if !ok {
			if strings.ContainsAny(t.TValue, ":!|@#") && !strings.Contains(t.TValue, "[") {
				return ""
			}
			continue
		}
		if !r.offset(delta) || strings.ContainsAny(r.sheet, ":[]") {
			return ""
		}
		if v := r.operand(); v != t.TValue {
			tokens[i].TValue = v
			changed = true
		}
	}
	if !changed {
		return formula
	}
	return "=" + formulaText(tokens)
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
	f, err := openWorkbook(data)
	if err != nil {
		return false
	}
	names := make(map[string]bool)
	for _, name := range f.GetDefinedName() {
		names[strings.ToUpper(name.Name)] = true
	}
	f.Close()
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
				if !formulaReferencesSafe(expr, src, dst, names) {
					return false
				}
			}
		}
	}
	return true
}

func formulaReferencesSafe(expr string, src, dst csvPoint, names map[string]bool) bool {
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
		// The corresponding definedName declarations are inspected as
		// separate expressions, including names on hidden worksheets.
		if names[strings.ToUpper(t.TValue)] {
			continue
		}
		span, ok := parseWorksheetSpan(t.TValue)
		contains := func(p csvPoint) bool {
			return (span.first.row == 0 || span.first.row <= p.row+1 && span.last.row >= p.row+1) && (span.first.col == 0 || span.first.col <= p.col+1 && span.last.col >= p.col+1)
		}
		if !ok || span.first.row > span.last.row || span.first.col > span.last.col || contains(src) || contains(dst) {
			return false
		}
	}
	return true
}
