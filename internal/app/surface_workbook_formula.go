package app

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"block/internal/theme"
	"github.com/xuri/efp"
	"github.com/xuri/excelize/v2"
)

// The editor keeps the exact input for undo. Never replace an expression or
// typed value with a rounded result in the source buffer.
func (g *csvSheet) displayValue(row, col int) string {
	if v, ok := g.display[csvPoint{row, col}]; ok {
		return v
	}
	return g.value(row, col)
}

func (g *csvSheet) editValue(row, col int) string {
	if v := g.value(row, col); strings.HasPrefix(v, "=") {
		return v
	}
	return g.displayValue(row, col)
}

type worksheetFormula string

var externalFormula = regexp.MustCompile(`(?i)(?:\b(?:WEBSERVICE|HYPERLINK|RTD|DDE|CALL|REGISTER\.ID|IMAGE|STOCKHISTORY)\s*\(|[\[\]|])`)

func parseWorksheetFormula(expression string) (worksheetFormula, error) {
	expression = strings.TrimSpace(expression)
	if externalFormula.MatchString(expression) {
		return "", errors.New(theme.Tr("不支持外部链接或结构化引用公式。", "External links and structured references are unsupported."))
	}
	if len(expression) > 8192 && len(utf16.Encode([]rune(expression))) > 8192 {
		return "", errors.New(theme.Tr("公式超过 Excel 的长度限制。", "Formula exceeds Excel’s length limit."))
	}
	if len(worksheetTokens(expression)) == 0 {
		return "", errors.New(theme.Tr("公式不完整，请检查运算符、引号和括号。", "Check the formula’s operators, quotes and parentheses."))
	}
	return worksheetFormula(expression), nil
}

// Keep malformed input from propagating tokenizer exceptions into the UI.
func worksheetTokens(expression string) (tokens []efp.Token) {
	defer func() {
		if recover() != nil {
			tokens = nil
		}
	}()
	if expression == "" || len(expression) > 8192*4 || strings.HasPrefix(expression, "=") {
		return nil
	}
	p := efp.ExcelParser()
	tokens = p.Parse("=" + expression)
	if len(tokens) == 0 || p.InString || p.InPath || p.InRange {
		return nil
	}
	// Tokenization alone accepts malformed operator sequences such as 1+*2.
	// Empty function arguments are legal, empty parenthesized expressions are not.
	var stack []string
	expectValue := true
	for i, t := range tokens {
		emptyArg := i > 0 && (tokens[i-1].TType == efp.TokenTypeArgument || tokens[i-1].TSubType == efp.TokenSubTypeStart)

		switch t.TType {
		case efp.TokenTypeOperand:
			if !expectValue {
				return nil
			}
			expectValue = false
		case efp.TokenTypeFunction, efp.TokenTypeSubexpression:
			if t.TSubType == efp.TokenSubTypeStart {
				if !expectValue {
					return nil
				}
				stack = append(stack, t.TType)
			} else {
				if len(stack) == 0 || stack[len(stack)-1] != t.TType {
					return nil
				}
				if expectValue && (t.TType != efp.TokenTypeFunction || !emptyArg) {
					return nil
				}
				stack = stack[:len(stack)-1]
				expectValue = false
			}
		case efp.TokenTypeArgument:
			if len(stack) == 0 || stack[len(stack)-1] != efp.TokenTypeFunction || expectValue && !emptyArg {
				return nil
			}
			expectValue = true
		case efp.TokenTypeOperatorPrefix:
			if !expectValue {
				return nil
			}
		case efp.TokenTypeOperatorPostfix:
			if expectValue {
				return nil
			}
		case efp.TokenTypeOperatorInfix:
			if expectValue && t.TValue != "+" && t.TValue != "-" {
				return nil
			}
			expectValue = true
		default:
			return nil
		}
	}
	if len(stack) != 0 || expectValue {
		return nil
	}
	return tokens
}

// Read formatting from the committed workbook, never from a failed save.
func (part *workbookSheet) refreshValues(f *excelize.File, next *csvSheet) {
	for r, row := range next.rows {
		if r < len(part.saved.rows) && slices.Equal(row, part.saved.rows[r]) {
			continue
		}
		width := len(row)
		if r < len(part.saved.rows) {
			width = max(width, len(part.saved.rows[r]))
		}
		for c := range width {
			v := next.value(r, c)
			if v == part.saved.value(r, c) {
				continue
			}
			p := csvPoint{r, c}
			delete(part.display, p)
			delete(part.formulas, p)
			cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
			if formula, _ := f.GetCellFormula(part.state.Label, cell); formula != "" {
				part.formulas[p] = true
			} else if shown, err := f.GetCellValue(part.state.Label, cell); err == nil && shown != v {
				part.display[p] = shown
			}
		}
	}
}

func (part *workbookSheet) calculate(f *excelize.File) {
	if len(part.formulas) == 0 {
		return
	}
	calc := worksheetCalculation{f: f, checked: make(map[worksheetRef]bool), remaining: csvMaxFields}
	// Visit cells in sheet order, so hitting the calculation budget never
	// changes which results appear between redraws or reopens.
	for row, values := range part.saved.rows {
		for col, value := range values {
			p := csvPoint{row, col}
			if !strings.HasPrefix(value, "=") || !part.formulas[p] {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(col+1, row+1)
			part.display[p] = calc.result(part.state.Label, cell)
		}
	}
	part.grid.find.sheet = nil
}

type worksheetRef struct{ sheet, cell string }

type worksheetCalculation struct {
	f         *excelize.File
	checked   map[worksheetRef]bool
	remaining int
}

func (calc *worksheetCalculation) result(sheet, cell string) (shown string) {
	unavailable := theme.Tr("需在 Excel 中计算", "Calculate in Excel")
	defer func() {
		if recover() != nil {
			shown = unavailable
		}
	}()
	// An unsupported expression may still have a result calculated by Excel.
	// UpdateLinkedValue discards the cache after any edit in this workbook.
	fallback := func() string {
		if cached, err := calc.f.GetCellValue(sheet, cell); err == nil && cached != "" {
			return theme.Tr("上次计算 ", "Last calculated ") + cached
		}
		return unavailable
	}
	if !calc.local(worksheetRef{sheet, cell}, 0) {
		return fallback()
	}
	result, err := calc.f.CalcCellValue(sheet, cell)
	if err != nil {
		if strings.HasPrefix(err.Error(), "#") {
			return err.Error()
		}
		return fallback()
	}
	return result
}

// Recalculate only local functions with predictable work on the validated
// ranges. Expressions that resolve names dynamically or can create arbitrary
// arrays or long strings remain available for editing and Excel recalculation.
func localWorksheetFunction(name string) bool {
	switch strings.TrimPrefix(strings.ToUpper(name), "_XLFN.") {
	case "SUM", "SUMIF", "SUMIFS", "SUMPRODUCT", "PRODUCT", "SUBTOTAL", "AVERAGE", "AVERAGEIF", "AVERAGEIFS",
		"MIN", "MAX", "MINIFS", "MAXIFS", "MEDIAN", "SMALL", "LARGE", "COUNT", "COUNTA", "COUNTIF", "COUNTIFS", "COUNTBLANK",
		"IF", "IFERROR", "IFNA", "IFS", "SWITCH", "AND", "OR", "NOT", "TRUE", "FALSE", "ISBLANK", "ISNUMBER", "ISTEXT", "ISERROR", "ISNA",
		"ABS", "INT", "MOD", "SIGN", "SQRT", "POWER", "CEILING", "FLOOR", "ROUND", "ROUNDUP", "ROUNDDOWN", "TRUNC", "PI", "LOG", "LOG10", "LN", "EXP",
		"INDEX", "MATCH", "VLOOKUP", "HLOOKUP", "XLOOKUP", "LOOKUP", "CHOOSE", "ROW", "ROWS", "COLUMN", "COLUMNS",
		"DATE", "DATEVALUE", "TODAY", "NOW", "YEAR", "MONTH", "DAY", "WEEKDAY", "TIME", "HOUR", "MINUTE", "SECOND", "EDATE", "EOMONTH",
		"LEN", "TRIM", "UPPER", "LOWER", "LEFT", "MID", "RIGHT", "TEXT", "VALUE", "EXACT", "CONCAT", "CONCATENATE", "TEXTJOIN":
		return true
	}
	return false
}

// Excelize can silently substitute zero for a circular reference. Walk local
// A1 dependencies first, with a bounded budget. Other formulas stay intact.
func (calc *worksheetCalculation) local(ref worksheetRef, depth int) bool {
	if ok, seen := calc.checked[ref]; seen {
		return ok
	}
	if depth > 64 || calc.remaining <= 0 {
		return false
	}
	calc.remaining--
	expr, err := calc.f.GetCellFormula(ref.sheet, ref.cell)
	if err != nil {
		return false
	}
	if expr == "" {
		return true
	}
	calc.checked[ref] = false
	if externalFormula.MatchString(expr) {
		return false
	}
	tokens := worksheetTokens(expr)
	if len(tokens) == 0 {
		return false
	}
	for _, token := range tokens {
		if token.TType == efp.TokenTypeFunction && token.TSubType == efp.TokenSubTypeStart && !localWorksheetFunction(token.TValue) {
			return false
		}
		if token.TSubType != efp.TokenSubTypeRange {
			continue
		}
		name, span := ref.sheet, token.TValue
		if i := strings.LastIndexByte(span, '!'); i >= 0 {
			name, span = span[:i], span[i+1:]
			idx, err := calc.f.GetSheetIndex(name)
			if err != nil || idx < 0 {
				return false
			}
			name = calc.f.GetSheetName(idx)
		}
		start, end, multi := strings.Cut(strings.ReplaceAll(span, "$", ""), ":")
		if !multi {
			end = start
		}
		x, y, err := excelize.CellNameToCoordinates(start)
		if err != nil {
			return false
		}
		x2, y2, err := excelize.CellNameToCoordinates(end)
		if err != nil || x2 < x || y2 < y || int64(x2-x+1)*int64(y2-y+1) > int64(calc.remaining) {
			return false
		}
		for row := y; row <= y2; row++ {
			for col := x; col <= x2; col++ {
				cell, _ := excelize.CoordinatesToCellName(col, row)
				if !calc.local(worksheetRef{name, cell}, depth+1) {
					return false
				}
			}
		}
	}
	calc.checked[ref] = true
	return true
}
