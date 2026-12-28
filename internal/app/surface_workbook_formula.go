package app

import (
	"bytes"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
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
	if v := g.value(row, col); g.display != nil && strings.HasPrefix(v, "'") {
		return v // preserve the explicit text escape while editing
	}
	if v := g.value(row, col); strings.HasPrefix(v, "=") {
		if g.display != nil {
			return prettySpillFormula(v)
		}
		return v
	}
	return g.displayValue(row, col)
}

type worksheetFormula string

var worksheetString = regexp.MustCompile(`"(?:[^"]|"")*"`)
var externalFormula = regexp.MustCompile(`(?i)(?:\b(?:WEBSERVICE|HYPERLINK|RTD|DDE|CALL|REGISTER\.ID|IMAGE|STOCKHISTORY)\s*\(|\||\][^!(),+*/]*!)`)

func parseWorksheetFormula(expression string) (worksheetFormula, error) {
	expression = worksheetSpillReferences(strings.TrimSpace(expression))
	if externalFormula.MatchString(worksheetString.ReplaceAllString(expression, "")) {
		return "", errors.New(theme.Tr("不支持引用外部工作簿或在线资源。", "External workbooks and online resources are unsupported."))
	}
	if worksheetFormulaTooLong(expression) {
		return "", worksheetFormulaLimit()
	}
	if len(worksheetTokens(expression)) == 0 {
		return "", errors.New(theme.Tr("公式不完整，请检查运算符、引号和括号。", "Check the formula’s operators, quotes and parentheses."))
	}
	// Excel stores newer worksheet functions in the _xlfn namespace. Add it
	// only to newly typed calls, never to string literals or an existing XML
	// expression read from the workbook.
	expression = storedWorksheetFormula(expression)
	if worksheetFormulaTooLong(expression) {
		return "", worksheetFormulaLimit()
	}
	return worksheetFormula(expression), nil
}

func worksheetFormulaTooLong(expr string) bool {
	return len(expr) > 8192 && len(utf16.Encode([]rune(expr))) > 8192
}

func worksheetFormulaLimit() error {
	return errors.New(theme.Tr("公式超过 Excel 的长度限制。", "Formula exceeds Excel’s length limit."))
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
	expression = worksheetSpillReferences(expression)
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
				if !expectValue || len(stack) >= 64 {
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

func newWorksheetCalculation(f *excelize.File) *worksheetCalculation {
	return &worksheetCalculation{f: f, checked: make(map[worksheetRef]bool), remaining: csvMaxFields}
}

func (part *workbookSheet) calculate(calc *worksheetCalculation) {
	if len(part.formulas) == 0 && len(part.spills) == 0 {
		return
	}
	part.showSpills(calc)
	if len(part.formulas) == 0 {
		return
	}
	// Visit cells in sheet order, so hitting the calculation budget never
	// changes which results appear between redraws or reopens.
	for row, values := range part.saved.rows {
		for col := range values {
			p := csvPoint{row, col}
			if _, array := part.spills[p]; array || !part.formulas[p] {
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
	spill           *worksheetSpillPlan
	preservedSpills map[worksheetRef]bool
	cache           *worksheetCacheCheck
	scratch         string
	f               *excelize.File
	checked         map[worksheetRef]bool
	remaining       int
	names           map[worksheetRef]string
	tables          map[string]worksheetTable
	used            map[string]worksheetAddress
}

func (calc *worksheetCalculation) result(sheet, cell string) (shown string) {
	unavailable := theme.Tr("需在 Excel 中计算", "Calculate in Excel")
	defer func() {
		if recover() != nil {
			shown = unavailable
		}
	}()
	// An unsupported expression may still have a result calculated by Excel.
	// A stale cache is discarded when its input changes.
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
		"LEN", "TRIM", "UPPER", "LOWER", "LEFT", "MID", "RIGHT", "TEXT", "VALUE", "EXACT", "CONCAT", "CONCATENATE", "TEXTJOIN",
		"ISLOGICAL", "ISERR", "ISEVEN", "ISODD", "ISNONTEXT", "ISREF", "NA", "TYPE", "N", "T", "XOR", "ARRAY", "ARRAYROW",
		"DAYS", "DAYS360", "DATEDIF", "WEEKNUM", "ISOWEEKNUM", "NETWORKDAYS", "NETWORKDAYS.INTL", "YEARFRAC", "TIMEVALUE",
		"PROPER", "REPLACE", "FIND", "SEARCH", "CLEAN", "SUBSTITUTE", "CHAR", "CODE", "UNICODE", "UNICHAR", "TEXTBEFORE", "TEXTAFTER",
		"STDEV", "STDEV.P", "STDEV.S", "STDEVP", "VAR", "VARA", "VAR.P", "VAR.S", "VARP", "RANK", "RANK.EQ", "PERCENTILE", "PERCENTILE.INC", "PERCENTILE.EXC", "QUARTILE", "QUARTILE.INC", "QUARTILE.EXC", "MODE", "MODE.SNGL", "CORREL", "SLOPE", "INTERCEPT", "FORECAST", "FORECAST.LINEAR",
		"SUMSQ", "MROUND", "QUOTIENT", "EVEN", "ODD", "CEILING.MATH", "FLOOR.MATH", "SIN", "COS", "TAN", "ASIN", "ACOS", "ATAN", "RADIANS", "DEGREES",
		"NPV", "IRR", "XIRR", "XNPV", "PV", "FV", "PMT", "IPMT", "PPMT", "RATE", "NPER":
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
	if calc.cache != nil && calc.cache.changed(ref) {
		return false
	}
	expr, err := calc.f.GetCellFormula(ref.sheet, ref.cell)
	if err != nil {
		return false
	}
	if expr == "" {
		return true
	}
	calc.checked[ref] = false
	normalized, ok := calc.prepare(ref, expr, depth, csvPoint{})
	if !ok {
		return false
	}
	// The calculation handle belongs only to this read pass. These lowered
	// expressions never enter the edit buffer or the serialized workbook.
	if calc.cache == nil && normalized != expr && calc.f.SetCellFormula(ref.sheet, ref.cell, normalized) != nil {
		return false
	}
	calc.checked[ref] = true
	return true
}

func (calc *worksheetCalculation) prepare(ref worksheetRef, expr string, depth int, offset csvPoint) (string, bool) {
	if externalFormula.MatchString(worksheetString.ReplaceAllString(expr, "")) {
		return "", false
	}
	tokens := worksheetTokens(expr)
	if len(tokens) == 0 {
		return "", false
	}
	changed, arrays, spillError := false, false, false
	for _, t := range tokens {
		if t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart {
			name := functionName(t)
			if name == "ARRAY" {
				arrays = true
			}
			if name == "LET" || name == "XMATCH" {
				changed = true
			}
		}
	}
	if changed {
		limit := 8192
		tokens = lowerWorksheetCalls(tokens, nil, &limit)
		if len(tokens) == 0 {
			return "", false
		}
	}
	if strings.Contains(expr, "!") && strings.Contains(expr, ":") {
		expanded, ok := calc.expandSheetRanges(tokens)
		if !ok {
			return "", false
		}
		if expanded != nil {
			tokens, changed = expanded, true
		}
	}
	var functions []string
	for i, token := range tokens {
		if token.TType == efp.TokenTypeFunction {
			if token.TSubType == efp.TokenSubTypeStart {
				name := functionName(token)
				if calc.cache != nil {
					// Unknown functions may keep their last result only when all
					// operands are unchanged. Never evaluate them in this pass.
					switch name {
					case "INDIRECT", "OFFSET", "CELL", "INFO", "NOW", "TODAY", "RAND", "RANDBETWEEN":
						return "", false
					}
				} else if !localWorksheetFunction(name) {
					return "", false
				} else if name == "SUBSTITUTE" {
					// An empty search string or recursively expanding
					// replacement can make the evaluator loop or grow unbounded.
					args, _ := worksheetArgs(tokens, i)
					if len(args) < 3 || len(args[1]) != 1 || len(args[2]) != 1 {
						return "", false
					}
					from, to := args[1][0], args[2][0]
					if from.TSubType != efp.TokenSubTypeText || to.TSubType != efp.TokenSubTypeText || from.TValue == "" || len(to.TValue) > len(from.TValue) {
						return "", false
					}
				}
				functions = append(functions, name)
			} else if len(functions) > 0 {
				functions = functions[:len(functions)-1]
			}
		}
		if token.TSubType != efp.TokenSubTypeRange {
			continue
		}
		span, ok := parseWorksheetSpan(token.TValue)
		lower := !ok
		if !ok {
			if span, ok = calc.resolve(ref, token.TValue); !ok {
				return "", false
			}
		} else if offset != (csvPoint{}) {
			if !span.offset(offset) {
				return "", false
			}
			lower = true
		}
		sheet := ref.sheet
		if span.sheet != "" {
			idx, err := calc.f.GetSheetIndex(span.sheet)
			if err != nil || idx < 0 {
				return "", false
			}
			sheet = calc.f.GetSheetName(idx)
		}
		if span.first.row == 0 || span.first.col == 0 {
			// A whole-column SUM must not allocate all 1,048,576 cells.
			// Never trim when the number of blank cells affects the answer.
			if calc.cache != nil || len(functions) == 0 || !trimWorksheetRange(functions[len(functions)-1]) {
				return "", false
			}
			size := calc.usedExtent(sheet)
			if size.row == 0 {
				return "", false
			}
			if functions[len(functions)-1] == "INDEX" {
				// INDEX can explicitly request a blank cell beyond the used area.
				if i == 0 || functionName(tokens[i-1]) != "INDEX" {
					return "", false
				}
				args, _ := worksheetArgs(tokens, i-1)
				axis, limit := 1, excelize.TotalRows
				if span.first.col == 0 {
					axis, limit = 2, excelize.MaxColumns
				}
				if axis >= len(args) {
					return "", false
				}
				n, ok := calc.indexCoordinate(ref, args[axis], offset, depth)
				if !ok || n < 1 || n > limit {
					return "", false
				}
				if axis == 1 {
					size.row = max(n, size.row)
				} else {
					size.col = max(n, size.col)
				}
			}
			if span.first.row == 0 {
				span.first.row, span.last.row = 1, size.row
			}
			if span.first.col == 0 {
				span.first.col, span.last.col = 1, size.col
			}
			lower = true
		}
		if lower {
			changed = true
			tokens[i].TValue = span.operand()
		}
		x, y, x2, y2 := span.first.col, span.first.row, span.last.col, span.last.row
		if x2 < x || y2 < y || int64(x2-x+1)*int64(y2-y+1) > int64(calc.remaining) {
			return "", false
		}
		calc.resolveSpillInputs(sheet, y2, x2, depth)
		for row := y; row <= y2; row++ {
			for col := x; col <= x2; col++ {
				cell, _ := excelize.CoordinatesToCellName(col, row)
				target := worksheetRef{sheet, cell}
				if calc.spill != nil && calc.spill.projected[target].kind == 'e' {
					spillError = true
					continue
				}
				if !calc.local(target, depth+1) {
					return "", false
				}
				if calc.spill != nil && calc.spill.projected[target].kind == 'e' {
					spillError = true
				}
			}
		}
	}
	if calc.cache != nil {
		return expr, true
	}
	if spillError {
		// The scalar engine silently ignores error cells inside aggregates.
		// Resolve a supported consumer with typed operands, including IFERROR.
		for _, t := range tokens {
			if t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart && !nativeArrayCall(functionName(t)) {
				return "", false
			}
		}
		a := calc.arrayEval(ref, tokens, depth+1)
		if len(a.cells) != 1 {
			return "", false
		}
		v := a.cells[0]
		if v.kind == 'e' {
			if original, _ := calc.f.GetCellFormula(ref.sheet, ref.cell); original == expr {
				calc.spill.projected[ref] = v
			}
		}
		if v.kind == 'e' || v.kind == 's' {
			return `"` + strings.ReplaceAll(v.text, `"`, `""`) + `"`, true
		}
		return v.text, v.text != ""
	}
	expanded, ok := lowerWorksheetArrays(tokens)
	if !ok {
		return "", false
	}
	if expanded != nil {
		tokens, changed = expanded, true
	}
	macDates := calc.f.WorkBook.WorkbookPr != nil && calc.f.WorkBook.WorkbookPr.Date1904
	if macDates && !arrays {
		lowered := worksheetMacDates(tokens)
		return lowered, lowered != "" && len(lowered) <= 32768
	}
	if !changed {
		return expr, true
	}
	if arrays {
		return "", false
	}
	lowered := formulaText(tokens)
	return lowered, len(lowered) <= 32768
}

func trimWorksheetRange(fn string) bool {
	switch fn {
	case "SUM", "SUMIF", "SUMIFS", "AVERAGE", "AVERAGEIF", "AVERAGEIFS", "COUNT", "COUNTA", "MIN", "MINIFS", "MAX", "MAXIFS", "MEDIAN", "PRODUCT", "SUMSQ", "SUMPRODUCT", "SMALL", "LARGE", "XLOOKUP", "VLOOKUP", "HLOOKUP", "LOOKUP", "INDEX", "MATCH", "STDEV", "STDEV.P", "STDEV.S":
		return true
	}
	return false
}

func (c *worksheetCalculation) usedExtent(sheet string) worksheetAddress {
	if a, ok := c.used[sheet]; ok {
		return a
	}
	if c.used == nil {
		c.used = make(map[string]worksheetAddress)
	}
	c.used[sheet] = worksheetAddress{}
	rows, err := c.f.Rows(sheet)
	if err != nil {
		return worksheetAddress{}
	}
	defer rows.Close()
	a := worksheetAddress{col: 1, row: 1}
	for i := 1; rows.Next(); i++ {
		if i > csvMaxRows || c.remaining < 1 {
			return worksheetAddress{}
		}
		r, e := rows.Columns(excelize.Options{RawCellValue: true})
		if e != nil {
			return worksheetAddress{}
		}
		a.col, a.row = max(len(r), a.col), i
		c.remaining -= max(1, len(r))
	}
	if rows.Error() != nil {
		return worksheetAddress{}
	}
	c.used[sheet] = a
	return a
}

func functionName(t efp.Token) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.ToUpper(t.TValue), "_XLFN."), "_XLWS.")
}

// LET uses lexical scope. Expand once within a token budget so a sequence
// such as LET(x,1,y,x+x,z,y+y,...) cannot grow without bound.
func lowerWorksheetCalls(tokens []efp.Token, scope map[string][]efp.Token, budget *int) []efp.Token {
	var out []efp.Token
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case t.TSubType == efp.TokenSubTypeRange && scope[strings.ToUpper(t.TValue)] != nil:
			out = append(out, scope[strings.ToUpper(t.TValue)]...)
		case t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart && (functionName(t) == "LET" || functionName(t) == "XMATCH"):
			args, end := worksheetArgs(tokens, i)
			if len(args) < 2 {
				return nil
			}
			if functionName(t) == "XMATCH" {
				// XMATCH defaults to exact matches. MATCH defaults to approximate.
				if len(args) > 3 || len(args) == 3 && (len(args[2]) != 1 || args[2][0].TValue != "0") {
					return nil
				}
				t.TValue = "MATCH"
				out = append(out, t)
				for j, arg := range args[:2] {
					a := lowerWorksheetCalls(arg, scope, budget)
					if len(a) == 0 {
						return nil
					}
					if j == 0 {
						// MATCH treats * and ? as wildcards. An explicit equality
						// criterion requests the literal text, including for a lookup cell.
						out = append(out, efp.Token{TType: efp.TokenTypeOperand, TSubType: efp.TokenSubTypeText, TValue: "="}, efp.Token{TType: efp.TokenTypeOperatorInfix, TValue: "&"}, efp.Token{TType: efp.TokenTypeSubexpression, TSubType: efp.TokenSubTypeStart})
						out = append(out, a...)
						out = append(out, efp.Token{TType: efp.TokenTypeSubexpression, TSubType: efp.TokenSubTypeStop})
					} else {
						out = append(out, a...)
					}
					out = append(out, efp.Token{TType: efp.TokenTypeArgument, TValue: ","})
				}
				out = append(out, efp.Token{TType: efp.TokenTypeOperand, TSubType: efp.TokenSubTypeNumber, TValue: "0"}, tokens[end])
			} else {
				if len(args) < 3 || len(args)%2 == 0 {
					return nil
				}
				env := maps.Clone(scope)
				if env == nil {
					env = make(map[string][]efp.Token)
				}
				for j := 0; j < len(args); j += 2 {
					last := j == len(args)-1
					var name string
					if !last {
						if len(args[j]) != 1 || args[j][0].TSubType != efp.TokenSubTypeRange {
							return nil
						}
						name = strings.ToUpper(args[j][0].TValue)
						if _, address := parseWorksheetSpan(name); address {
							return nil
						}
					}
					val := lowerWorksheetCalls(args[min(j+1, len(args)-1)], env, budget)
					if len(val) == 0 {
						return nil
					}
					if len(val) > 1 {
						val = append([]efp.Token{{TType: efp.TokenTypeSubexpression, TSubType: efp.TokenSubTypeStart}}, val...)
						val = append(val, efp.Token{TType: efp.TokenTypeSubexpression, TSubType: efp.TokenSubTypeStop})
					}
					if last {
						out = append(out, val...)
					} else {
						env[name] = val
					}
				}
			}
			i = end
		default:
			out = append(out, t)
		}
		if len(out) > *budget {
			return nil
		}
	}
	*budget -= len(out)
	return out
}

func worksheetArgs(tokens []efp.Token, start int) (args [][]efp.Token, end int) {
	level, begin := 0, start+1
	for i := begin; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case t.TSubType == efp.TokenSubTypeStart:
			level++
		case t.TSubType == efp.TokenSubTypeStop:
			if level == 0 {
				return append(args, tokens[begin:i]), i
			}
			level--
		case t.TType == efp.TokenTypeArgument && level == 0:
			args = append(args, tokens[begin:i])
			begin = i + 1
		}
	}
	return nil, start
}

func (c *worksheetCalculation) indexCoordinate(ref worksheetRef, tokens []efp.Token, offset csvPoint, depth int) (int, bool) {
	if len(tokens) == 0 || depth > 64 {
		return 0, false
	}
	raw, ok := c.evaluateAt(ref, formulaText(tokens), offset, depth+1)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil
}

// Lower aggregations wherever they appear, including in arithmetic, LET,
// validation rules and nested calls. Never let an unevaluated array IF
// silently collapse to a single value in Excelize.
func lowerWorksheetArrays(tokens []efp.Token) ([]efp.Token, bool) {
	changed := false
	for i := len(tokens) - 1; i >= 0; i-- {
		t := tokens[i]
		if t.TType != efp.TokenTypeFunction || t.TSubType != efp.TokenSubTypeStart {
			continue
		}
		name := functionName(t)
		if name != "SUM" && name != "SUMPRODUCT" {
			continue
		}
		args, end := worksheetArgs(tokens, i)
		if len(args) == 0 || name == "SUMPRODUCT" && len(args) > 1 {
			continue
		}
		var parts []efp.Token
		expanded := false
		for j, arg := range args {
			if j > 0 {
				parts = append(parts, efp.Token{TType: efp.TokenTypeArgument, TValue: ","})
			}
			piece, ok := scalarWorksheetSum(t, arg, tokens[end])
			if !ok {
				return nil, false
			}
			if piece != nil {
				expanded = true
				parts = append(parts, piece...)
			} else {
				parts = append(parts, arg...)
			}
			if len(parts) > 8192 {
				return nil, false
			}
		}
		if !expanded {
			continue
		}
		if len(args) > 1 {
			parts = append(append([]efp.Token{t}, parts...), tokens[end])
		}
		if !changed {
			tokens = slices.Clone(tokens)
			changed = true
		}
		tokens = slices.Replace(tokens, i, end+1, parts...)
		if len(tokens) > 8192 {
			return nil, false
		}
	}
	var functions []string
	for _, t := range tokens {
		if t.TType == efp.TokenTypeFunction {
			if t.TSubType == efp.TokenSubTypeStart {
				functions = append(functions, functionName(t))
			} else if len(functions) > 0 {
				functions = functions[:len(functions)-1]
			}
		}
		if t.TSubType == efp.TokenSubTypeRange && len(functions) > 0 {
			if r, ok := parseWorksheetSpan(t.TValue); ok && r.multi {
				for j := len(functions) - 1; j >= 0; j-- {
					if worksheetRangeConsumer(functions[j]) {
						break
					}
					if functions[j] == "IF" || functions[j] == "IFERROR" || functions[j] == "IFS" {
						return nil, false
					}
				}
			}
		}
	}
	if changed {
		return tokens, true
	}
	return nil, true
}

// Ranges passed to an aggregate/lookup are a scalar result in the
// enclosing expression. They must not be split into individual elements.
func worksheetRangeConsumer(name string) bool {
	if trimWorksheetRange(name) {
		return true
	}
	switch name {
	case "ROWS", "COLUMNS", "COUNTIF", "COUNTIFS", "COUNTBLANK", "SUBTOTAL", "AND", "OR", "TEXTJOIN", "CORREL", "SLOPE", "INTERCEPT", "RANK", "RANK.EQ", "NPV", "IRR", "XIRR", "XNPV", "VAR", "VARA", "VAR.P", "VAR.S", "VARP", "STDEVP", "PERCENTILE", "PERCENTILE.INC", "PERCENTILE.EXC", "QUARTILE", "QUARTILE.INC", "QUARTILE.EXC", "MODE", "MODE.SNGL", "FORECAST", "FORECAST.LINEAR":
		return true
	}
	return false
}

// Excelize reduces array IF to a single value. For bounded, equally-shaped
// ranges lower SUM(IF(...)) and SUMPRODUCT(arithmetic) to scalar summands.
// Reject a shape mismatch instead of substituting a plausible-looking zero.
func scalarWorksheetSum(start efp.Token, arg []efp.Token, stop efp.Token) ([]efp.Token, bool) {
	if len(arg) < 2 {
		return nil, true
	}
	ranges := make(map[int]worksheetSpan)
	rows, cols := 0, 0
	for i := 0; i < len(arg); i++ {
		t := arg[i]
		if t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart {
			fn := functionName(t)
			if worksheetRangeConsumer(fn) {
				_, end := worksheetArgs(arg, i)
				if end <= i {
					return nil, false
				}
				i = end
				continue
			}
			switch fn {
			case "IF", "IFERROR", "IFNA", "ABS", "ROUND", "ROUNDUP", "ROUNDDOWN", "INT", "LEN", "UPPER", "LOWER", "ISNUMBER", "ISTEXT", "ISBLANK", "NOT":
			default:
				return nil, true
			}
		}
		if t.TSubType != efp.TokenSubTypeRange {
			continue
		}
		r, ok := parseWorksheetSpan(t.TValue)
		if !ok {
			return nil, false
		}
		if !r.multi {
			continue
		}
		h, w := r.last.row-r.first.row+1, r.last.col-r.first.col+1
		if rows != 0 && (h != rows || w != cols) {
			return nil, false
		}
		rows, cols = h, w
		ranges[i] = r
	}
	if len(ranges) == 0 {
		return nil, true
	}
	if rows*cols > 255 || rows*cols*(len(arg)+1) > 8192 {
		return nil, false
	}
	out := []efp.Token{start}
	out[0].TValue = "SUM"
	for y := range rows {
		for x := range cols {
			if x+y > 0 {
				out = append(out, efp.Token{TType: efp.TokenTypeArgument, TValue: ","})
			}
			base := len(out)
			out = append(out, arg...)
			for i, r := range ranges {
				r.first.row += y
				r.first.col += x
				r.multi = false
				out[base+i].TValue = r.operand()
			}
		}
	}
	return append(out, stop), true
}

// Work from the previous on-disk formula records, not from the visible sheet.
// A change on one sheet can invalidate an indirect dependency on another.
type worksheetCacheCheck struct {
	sheet         string
	before, after *csvSheet
}

func (c *worksheetCacheCheck) changed(ref worksheetRef) bool {
	if c.sheet != ref.sheet {
		return false
	}
	x, y, err := excelize.CellNameToCoordinates(ref.cell)
	return err != nil || c.before.value(y-1, x-1) != c.after.value(y-1, x-1)
}

func (b *workbookView) invalidateChangedResults(f *excelize.File, next *csvSheet) error {
	check := worksheetCacheCheck{b.active, b.current().saved, next}
	calc := newWorksheetCalculation(f)
	calc.cache = &check
	if err := b.clearSpillChildren(f, calc); err != nil {
		return err
	}
	links, err := workbookLinks(b.data)
	if err != nil {
		return err
	}
	for i, sheet := range f.GetSheetList() {
		target := links[f.WorkBook.Sheets.Sheet[i].ID]
		if !strings.HasSuffix(target.Type, "/worksheet") {
			continue
		}
		cached, _ := f.Pkg.Load(target.Target)
		raw, _ := cached.([]byte)
		if raw == nil {
			raw, err = worksheetXML(b.data, f, sheet)
			if err != nil {
				return err
			}
		}
		if !bytes.Contains(raw, []byte("<f")) && !bytes.Contains(raw, []byte(":f")) {
			continue
		}
		err = visitWorkbookFormulas(raw, func(cell, expr string, grouped bool) error {
			ref := worksheetRef{sheet, cell}
			if check.changed(ref) || calc.preservedSpills[ref] {
				return nil
			}
			old, err := f.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
			if err != nil || old == "" {
				return err
			}
			if calc.local(ref, 0) {
				return nil
			}
			// Clearing a shared/array formula via SetCellValue would split its group.
			if grouped || expr == "" {
				return unsafeWorksheetAxis()
			}
			return writeWorksheetValue(f, sheet, cell, worksheetFormula(expr))
		})
		if err != nil {
			return invalidateWorksheetResults(f)
		}
	}
	return f.SetCalcProps(&excelize.CalcPropsOptions{FullCalcOnLoad: new(true)})
}

// Excelize's date functions always use the 1900 epoch. In a 1904 workbook
// convert date operands to that epoch and date results back. Durations and
// times of day remain unchanged. This runs only on the evaluation image.
func worksheetMacDates(tokens []efp.Token) string {
	var b strings.Builder
	start := 0
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.TType != efp.TokenTypeFunction || t.TSubType != efp.TokenSubTypeStart {
			continue
		}
		inputs, result := 0, false
		switch functionName(t) {
		case "DATE", "DATEVALUE", "TODAY", "NOW":
			result = true
		case "YEAR", "MONTH", "DAY", "WEEKDAY", "WEEKNUM", "ISOWEEKNUM":
			inputs = 1
		case "EDATE", "EOMONTH":
			inputs, result = 1, true
		case "DAYS", "DAYS360", "DATEDIF", "YEARFRAC", "NETWORKDAYS", "NETWORKDAYS.INTL":
			inputs = 2
		default:
			continue
		}
		args, end := worksheetArgs(tokens, i)
		if end <= i || functionName(t) == "NETWORKDAYS" && len(args) > 2 || functionName(t) == "NETWORKDAYS.INTL" && len(args) > 3 {
			return ""
		}
		b.WriteString(formulaText(tokens[start:i]))
		if result {
			b.WriteByte('(')
		}
		b.WriteString(t.TValue + "(")
		for j, arg := range args {
			if j > 0 {
				b.WriteByte(',')
			}
			e := worksheetMacDates(arg)
			if len(arg) > 0 && e == "" {
				return ""
			}
			if j < inputs {
				e = "(" + e + "+1462)"
			}
			b.WriteString(e)
		}
		b.WriteByte(')')
		if result {
			b.WriteString("-1462)")
		}
		start, i = end+1, end
	}
	b.WriteString(formulaText(tokens[start:]))
	return b.String()
}
