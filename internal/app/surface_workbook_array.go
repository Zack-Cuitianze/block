package app

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/xuri/efp"
	"github.com/xuri/excelize/v2"
)

// Excel stores the # operator as a function. Keep quoted literals, table
// specifiers and sheet labels intact, even if they contain an address.
var worksheetSpillRef = regexp.MustCompile(`"(?:[^"]|"")*"|\[[^\]]*\]|(?:'(?:[^']|'')+'!|[\pL\pN_.]+!)?\$?[A-Za-z]{1,3}\$?[0-9]+#|'(?:[^']|'')*'`)
var worksheetArrayCall = regexp.MustCompile(`(?i)\b(?:FILTER|UNIQUE|SORT|SORTBY|SEQUENCE|TAKE|DROP|CHOOSECOLS|CHOOSEROWS|HSTACK|VSTACK|TOCOL|TOROW|TRANSPOSE|ANCHORARRAY)\s*\(`)

func worksheetSpillReferences(expr string) string {
	if !strings.Contains(expr, "#") {
		return expr
	}
	return worksheetSpillRef.ReplaceAllStringFunc(expr, func(s string) string {
		if !strings.HasSuffix(s, "#") {
			return s
		}
		return "_xlfn.ANCHORARRAY(" + s[:len(s)-1] + ")"
	})
}

// Preserve array constants, quoted sheet names and structured references.
// Rebuilding such formulas from generic tokens would lose braces and @.
var worksheetStoredCall = regexp.MustCompile(`(?i)"(?:[^"]|"")*"|'(?:[^']|'')*'|\[[^\]]*\]|\b(?:_xlfn\.)?(?:_xlws\.)?[A-Za-z][A-Za-z0-9_.]*\(`)
var worksheetStoredSpill = regexp.MustCompile(`(?i)"(?:[^"]|"")*"|'(?:[^']|'')*'|\b_xlfn\.ANCHORARRAY\(((?:'(?:[^']|'')+'!|[\pL\pN_.]+!)?\$?[A-Z]{1,3}\$?[0-9]+)\)`)

func prettySpillFormula(value string) string {
	if !worksheetArrayCall.MatchString(value) {
		return value
	}
	value = worksheetStoredSpill.ReplaceAllStringFunc(value, func(s string) string {
		m := worksheetStoredSpill.FindStringSubmatch(s)
		if m[1] != "" {
			return m[1] + "#"
		}
		return s
	})
	return worksheetStoredCall.ReplaceAllStringFunc(value, func(s string) string {
		if strings.HasSuffix(s, "(") && strings.HasPrefix(strings.ToUpper(s), "_XLFN.") {
			return strings.TrimPrefix(strings.ToUpper(s[6:]), "_XLWS.")
		}
		return s
	})
}

func storedWorksheetFormula(expr string) string {
	return worksheetStoredCall.ReplaceAllStringFunc(expr, func(s string) string {
		if !strings.HasSuffix(s, "(") {
			return s
		}
		switch strings.ToUpper(s[:len(s)-1]) {
		case "FILTER", "SORT":
			return "_xlfn._xlws." + strings.ToUpper(s)
		case "UNIQUE", "SEQUENCE", "SORTBY", "TAKE", "DROP", "CHOOSECOLS", "CHOOSEROWS", "HSTACK", "VSTACK", "TOCOL", "TOROW", "ANCHORARRAY", "XLOOKUP", "XMATCH", "LET", "IFS", "SWITCH", "MAXIFS", "MINIFS", "CONCAT", "TEXTJOIN", "TEXTBEFORE", "TEXTAFTER", "IFNA", "FORECAST.LINEAR":
			return "_xlfn." + strings.ToUpper(s)
		}
		return s
	})
}

// Distinguish a text identifier such as "001" from the number 1 even when
// sorting, filtering and passing the result on to a second expression.
type arrayCell struct {
	kind byte
	text string
}
type sheetArray struct {
	width int
	cells []arrayCell
}

func (a sheetArray) rows() int {
	if a.width == 0 {
		return 0
	}
	return len(a.cells) / a.width
}
func (a sheetArray) at(y, x int) arrayCell { return a.cells[y*a.width+x] }
func (a sheetArray) transpose() sheetArray {
	h := a.rows()
	out := sheetArray{h, make([]arrayCell, len(a.cells))}
	for i, v := range a.cells {
		out.cells[(i%a.width)*h+i/a.width] = v
	}
	return out
}
func (v arrayCell) number() (float64, bool) {
	if v.kind == 0 {
		return 0, true
	}
	if v.kind == 'b' {
		if v.text == "TRUE" {
			return 1, true
		}
		return 0, true
	}
	x, err := strconv.ParseFloat(v.text, 64)
	return x, err == nil && !math.IsInf(x, 0) && !math.IsNaN(x)
}
func (v arrayCell) compare(b arrayCell) int {
	if v.kind == 0 || b.kind == 0 {
		if v.kind == 's' || b.kind == 's' {
			return strings.Compare(strings.ToUpper(v.text), strings.ToUpper(b.text))
		}
		x, _ := v.number()
		y, _ := b.number()
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	}
	if v.kind != b.kind {
		return strings.IndexByte("nsbe", v.kind) - strings.IndexByte("nsbe", b.kind)
	}
	if v.kind == 'n' {
		x, _ := v.number()
		y, _ := b.number()
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	}
	return strings.Compare(strings.ToUpper(v.text), strings.ToUpper(b.text))
}
func (a sheetArray) integer(def int) (int, bool) {
	if len(a.cells) == 0 {
		return def, true
	}
	if len(a.cells) != 1 {
		return 0, false
	}
	v, ok := a.cells[0].number()
	if !ok || math.Abs(v) > excelize.TotalRows || math.Trunc(v) != v {
		return 0, false
	}
	return int(v), true
}
func arrayNumber(n float64) arrayCell {
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return arrayCell{'e', "#NUM!"}
	}
	return arrayCell{'n', strconv.FormatFloat(n, 'g', -1, 64)}
}
func arrayScalar(value arrayCell) sheetArray { return sheetArray{1, []arrayCell{value}} }
func arrayError(name string) sheetArray      { return arrayScalar(arrayCell{'e', name}) }
func arrayValueError() sheetArray            { return arrayError("#VALUE!") }
func (a sheetArray) failed() bool            { return len(a.cells) == 1 && a.cells[0].kind == 'e' }

func (c *worksheetCalculation) arraySize(rows, cols int) bool {
	if cols <= 0 || rows <= 0 || rows > csvMaxRows || cols > csvMaxColumns || rows*cols > c.remaining {
		return false
	}
	c.remaining -= rows * cols
	return true
}

// Split at the last operator of the lowest precedence at this depth.
// Recover the original token grouping for LET, boolean masks and arithmetic.
func arrayOperator(tokens []efp.Token) int {
	pos, best, level := -1, 8, 0
	for i, t := range tokens {
		switch t.TSubType {
		case efp.TokenSubTypeStart:
			level++
		case efp.TokenSubTypeStop:
			level--
		}
		if level != 0 || t.TType != efp.TokenTypeOperatorInfix || i == 0 {
			continue
		}
		var priority int
		switch t.TValue {
		case "=", "<>", ">", "<", ">=", "<=":
			priority = 1
		case "&":
			priority = 2
		case "+", "-":
			priority = 3
		case "*", "/":
			priority = 4
		case "^":
			priority = 5
		default:
			continue
		}
		if priority <= best {
			pos, best = i, priority
		}
	}
	return pos
}

func (c *worksheetCalculation) arrayBinary(left, right sheetArray, op string) sheetArray {
	if left.width == 0 || right.width == 0 {
		return sheetArray{}
	}
	h, w := max(left.rows(), right.rows()), max(left.width, right.width)
	if left.rows() != right.rows() && min(left.rows(), right.rows()) != 1 || left.width != right.width && min(left.width, right.width) != 1 {
		return arrayValueError()
	}
	if !c.arraySize(h, w) {
		return sheetArray{}
	}
	out := sheetArray{w, make([]arrayCell, h*w)}
	bytes := 0
	for i := range out.cells {
		a, b := left.at(i/w%left.rows(), i%w%left.width), right.at(i/w%right.rows(), i%w%right.width)
		if a.kind == 'e' {
			out.cells[i] = a
			continue
		}
		if b.kind == 'e' {
			out.cells[i] = b
			continue
		}
		switch op {
		case "=", "<>", "<", ">", "<=", ">=":
			d := a.compare(b)
			yes := op == "=" && d == 0 || op == "<>" && d != 0 || op == "<" && d < 0 || op == ">" && d > 0 || op == "<=" && d <= 0 || op == ">=" && d >= 0
			out.cells[i] = arrayCell{'b', strings.ToUpper(strconv.FormatBool(yes))}
		case "&":
			bytes += len(a.text) + len(b.text)
			if len(a.text)+len(b.text) > 32767 || bytes > 8<<20 {
				return sheetArray{}
			}
			out.cells[i] = arrayCell{'s', a.text + b.text}
		default:
			x, ok := a.number()
			y, ok2 := b.number()
			if !ok || !ok2 {
				out.cells[i] = arrayCell{'e', "#VALUE!"}
				continue
			}
			switch op {
			case "+":
				x += y
			case "-":
				x -= y
			case "*":
				x *= y
			case "^":
				x = math.Pow(x, y)
			case "/":
				if y == 0 {
					out.cells[i] = arrayCell{'e', "#DIV/0!"}
					continue
				}
				x /= y
			default:
				return sheetArray{}
			}
			out.cells[i] = arrayNumber(x)
		}
	}
	return out
}

// Only these aggregate and element-wise calls are evaluated here. The
// ordinary scalar evaluator may ignore errors inside a range.
func nativeArrayCall(name string) bool {
	switch name {
	case "ARRAY", "ARRAYROW", "IF", "IFERROR", "IFNA", "ISERROR", "ISNA", "ROWS", "COLUMNS", "SUM", "AVERAGE", "MIN", "MAX", "COUNT", "COUNTA", "PRODUCT", "INDEX", "NA":
		return true
	}
	return worksheetArrayCall.MatchString(name + "(")
}

func (c *worksheetCalculation) arrayConditional(fn string, args []sheetArray) sheetArray {
	if len(args) < 2 || len(args) > 3 || fn != "IF" && len(args) != 2 {
		return arrayValueError()
	}
	if fn == "IF" && len(args) == 2 {
		args = append(args, arrayScalar(arrayCell{'b', "FALSE"}))
	}
	h, w := 1, 1
	for i, a := range args {
		if a.width == 0 {
			args[i] = arrayScalar(arrayNumber(0))
			continue
		}
		h, w = max(h, a.rows()), max(w, a.width)
	}
	if len(args[0].cells) == 1 {
		v := args[0].cells[0]
		if fn == "IF" {
			if v.kind == 'e' {
				return args[0]
			}
			n, ok := v.number()
			if !ok {
				return arrayValueError()
			}
			if n != 0 {
				return args[1]
			}
			return args[2]
		}
		if v.kind == 'e' && (fn == "IFERROR" || v.text == "#N/A") {
			return args[1]
		}
		return args[0]
	}
	if !c.arraySize(h, w) {
		return sheetArray{}
	}
	out := sheetArray{w, make([]arrayCell, h*w)}
	for i := range out.cells {
		get := func(a sheetArray) arrayCell {
			row, col := i/w, i%w
			if a.rows() == 1 {
				row = 0
			}
			if a.width == 1 {
				col = 0
			}
			if row >= a.rows() || col >= a.width {
				return arrayCell{'e', "#N/A"}
			}
			return a.at(row, col)
		}
		v := get(args[0])
		if fn == "IF" {
			if v.kind != 'e' {
				if n, ok := v.number(); !ok {
					v = arrayCell{'e', "#VALUE!"}
				} else if n != 0 {
					v = get(args[1])
				} else {
					v = get(args[2])
				}
			}
		} else if v.kind == 'e' && (fn == "IFERROR" || v.text == "#N/A") {
			v = get(args[1])
		}
		out.cells[i] = v
	}
	return out
}

func (c *worksheetCalculation) arrayEval(ref worksheetRef, tokens []efp.Token, depth int) sheetArray {
	if len(tokens) == 0 || c.remaining <= 0 || depth > 64 {
		return sheetArray{}
	}
	c.remaining--
	if i := arrayOperator(tokens); i > 0 {
		return c.arrayBinary(c.arrayEval(ref, tokens[:i], depth+1), c.arrayEval(ref, tokens[i+1:], depth+1), tokens[i].TValue)
	}
	t := tokens[0]
	if t.TType == efp.TokenTypeSubexpression && len(tokens) > 2 {
		return c.arrayEval(ref, tokens[1:len(tokens)-1], depth+1)
	}
	if t.TType == efp.TokenTypeOperatorPrefix && t.TValue == "-" {
		return c.arrayBinary(arrayScalar(arrayNumber(0)), c.arrayEval(ref, tokens[1:], depth+1), "-")
	}
	if tokens[len(tokens)-1].TValue == "%" && tokens[len(tokens)-1].TType == efp.TokenTypeOperatorPostfix {
		return c.arrayBinary(c.arrayEval(ref, tokens[:len(tokens)-1], depth+1), arrayScalar(arrayNumber(100)), "/")
	}
	if len(tokens) == 1 {
		switch t.TSubType {
		case efp.TokenSubTypeRange:
			span, ok := c.resolve(ref, t.TValue)
			if !ok {
				return sheetArray{}
			}
			return c.arrayRange(ref, span, depth)
		case efp.TokenSubTypeText:
			return arrayScalar(arrayCell{'s', t.TValue})
		case efp.TokenSubTypeLogical:
			return arrayScalar(arrayCell{'b', strings.ToUpper(t.TValue)})
		case efp.TokenSubTypeNumber:
			v, err := strconv.ParseFloat(t.TValue, 64)
			if err == nil {
				return arrayScalar(arrayNumber(v))
			}
		}
		return sheetArray{}
	}
	if t.TType != efp.TokenTypeFunction {
		return sheetArray{}
	}
	fn := functionName(t)
	args, end := worksheetArgs(tokens, 0)
	if len(args) == 0 || end != len(tokens)-1 {
		return sheetArray{}
	}
	if fn == "ANCHORARRAY" && len(args) == 1 && len(args[0]) == 1 {
		span, ok := c.resolve(ref, args[0][0].TValue)
		if !ok || span.multi {
			return sheetArray{}
		}
		target, ok := c.arrayRef(ref, span)
		if !ok {
			return sheetArray{}
		}
		if c.spill.expr[target] == "" {
			return arrayError("#REF!")
		}
		return c.resolveSpill(target, depth+1)
	}
	if !nativeArrayCall(fn) && !worksheetArrayCall.MatchString(formulaText(tokens)) {
		raw, ok := c.evaluateAt(ref, formulaText(tokens), csvPoint{}, depth+1)
		if !ok {
			return sheetArray{}
		}
		return arrayScalar(arrayRaw(raw))
	}
	in := make([]sheetArray, len(args))
	for i, arg := range args {
		if len(arg) == 0 {
			continue
		}
		in[i] = c.arrayEval(ref, arg, depth+1)
		if in[i].width == 0 {
			return sheetArray{}
		}
		if in[i].failed() {
			switch fn {
			case "IF", "IFERROR", "IFNA", "ISERROR", "ISNA", "COUNT", "COUNTA", "HSTACK", "VSTACK", "ARRAY", "ARRAYROW":
			case "FILTER":
				if i != 2 {
					return in[i]
				}
			default:
				return in[i]
			}
		}
	}
	return c.arrayFunc(fn, in)
}

func arrayRaw(raw string) arrayCell {
	if raw == "TRUE" || raw == "FALSE" {
		return arrayCell{'b', raw}
	}
	if n, err := strconv.ParseFloat(raw, 64); err == nil {
		return arrayNumber(n)
	}
	return arrayCell{'s', raw}
}

func (c *worksheetCalculation) arrayRef(ref worksheetRef, span worksheetSpan) (worksheetRef, bool) {
	if span.sheet != "" {
		index, err := c.f.GetSheetIndex(span.sheet)
		if err != nil || index < 0 {
			return worksheetRef{}, false
		}
		ref.sheet = c.f.GetSheetName(index)
	}
	ref.cell, _ = excelize.CoordinatesToCellName(span.first.col, span.first.row)
	return ref, ref.cell != ""
}

func (c *worksheetCalculation) arrayRange(ref worksheetRef, span worksheetSpan, depth int) sheetArray {
	target, ok := c.arrayRef(ref, span)
	h, w := span.last.row-span.first.row+1, span.last.col-span.first.col+1
	if !ok || !c.arraySize(h, w) {
		return sheetArray{}
	}
	c.resolveSpillInputs(target.sheet, span.last.row, span.last.col, depth)
	out := sheetArray{w, make([]arrayCell, h*w)}
	for i := range out.cells {
		target.cell, _ = excelize.CoordinatesToCellName(span.first.col+i%w, span.first.row+i/w)
		if c.spill.expr[target] != "" {
			a := c.resolveSpill(target, depth+1)
			if len(a.cells) == 0 {
				return sheetArray{}
			}
			out.cells[i] = a.cells[0]
			continue
		}
		if v, ok := c.spill.projected[target]; ok {
			out.cells[i] = v
			continue
		}
		if expr, err := c.f.GetCellFormula(target.sheet, target.cell); err != nil {
			return sheetArray{}
		} else if expr != "" {
			if !c.local(target, depth+1) {
				return sheetArray{}
			}
			if v, ok := c.spill.projected[target]; ok {
				out.cells[i] = v
				continue
			}
			raw, err := c.f.CalcCellValue(target.sheet, target.cell, excelize.Options{RawCellValue: true})
			if err != nil {
				return sheetArray{}
			}
			out.cells[i] = arrayRaw(raw)
			continue
		}
		raw, err := c.f.GetCellValue(target.sheet, target.cell, excelize.Options{RawCellValue: true})
		if err != nil {
			return sheetArray{}
		}
		kind, err := c.f.GetCellType(target.sheet, target.cell)
		if err != nil {
			return sheetArray{}
		}
		switch kind {
		case excelize.CellTypeSharedString, excelize.CellTypeInlineString:
			out.cells[i] = arrayCell{'s', raw}
		case excelize.CellTypeBool:
			out.cells[i] = arrayCell{'b', strings.ToUpper(strconv.FormatBool(raw == "1" || strings.EqualFold(raw, "true")))}
		case excelize.CellTypeError:
			out.cells[i] = arrayCell{'e', raw}
		default:
			if raw != "" {
				out.cells[i] = arrayRaw(raw)
			}
		}
	}
	return out
}

func (c *worksheetCalculation) arrayFunc(fn string, args []sheetArray) sheetArray {
	a := args[0]
	h, w := a.rows(), a.width
	intArg := func(i, def int) (int, bool) {
		if i >= len(args) {
			return def, true
		}
		return args[i].integer(def)
	}
	boolArg := func(i int) (bool, bool) { n, ok := intArg(i, 0); return n != 0, ok }
	switch fn {
	case "NA":
		return arrayError("#N/A")
	case "IF", "IFERROR", "IFNA":
		return c.arrayConditional(fn, args)
	case "ISERROR", "ISNA":
		if len(args) != 1 || w == 0 || !c.arraySize(h, w) {
			return sheetArray{}
		}
		out := sheetArray{w, make([]arrayCell, h*w)}
		for i, v := range a.cells {
			out.cells[i] = arrayCell{'b', strings.ToUpper(strconv.FormatBool(v.kind == 'e' && (fn == "ISERROR" || v.text == "#N/A")))}
		}
		return out
	case "SEQUENCE":
		if len(args) > 4 {
			return arrayValueError()
		}
		r, ok := intArg(0, 1)
		k, ok2 := intArg(1, 1)
		if !ok || !ok2 || r <= 0 || k <= 0 {
			return arrayValueError()
		}
		if !c.arraySize(r, k) {
			return arrayError("#SPILL!")
		}
		vals := [2]float64{1, 1}
		for i := 2; i < len(args); i++ {
			if len(args[i].cells) == 0 {
				continue
			}
			if len(args[i].cells) != 1 {
				return arrayValueError()
			}
			vals[i-2], ok = args[i].cells[0].number()
			if !ok {
				return arrayValueError()
			}
		}
		out := sheetArray{k, make([]arrayCell, r*k)}
		for i := range out.cells {
			out.cells[i] = arrayNumber(vals[0] + float64(i)*vals[1])
		}
		return out
	case "HSTACK", "VSTACK", "ARRAY", "ARRAYROW":
		horizontal := fn == "HSTACK" || fn == "ARRAYROW"
		height, width := 0, 0
		for _, m := range args {
			if m.width == 0 {
				return arrayValueError()
			}
			if horizontal {
				width += m.width
				height = max(height, m.rows())
			} else {
				height += m.rows()
				width = max(width, m.width)
			}
		}
		if !c.arraySize(height, width) {
			return sheetArray{}
		}
		out := sheetArray{width, make([]arrayCell, height*width)}
		for i := range out.cells {
			out.cells[i] = arrayCell{'e', "#N/A"}
		}
		base := 0
		for _, m := range args {
			for i, v := range m.cells {
				out.cells[base+i/m.width*width+i%m.width] = v
			}
			if horizontal {
				base += m.width
			} else {
				base += m.rows() * width
			}
		}
		return out
	}
	if w == 0 {
		return arrayValueError()
	}
	switch fn {
	case "FILTER":
		if len(args) < 2 || len(args) > 3 {
			return arrayValueError()
		}
		mask := args[1]
		columns := mask.rows() == 1 && mask.width == w && w > 1
		if columns {
			a = a.transpose()
			h, w = w, h
		}
		if len(mask.cells) != h || mask.rows() != 1 && mask.width != 1 {
			return arrayValueError()
		}
		out := sheetArray{width: w}
		for i, v := range mask.cells {
			if v.kind == 'e' {
				return arrayScalar(v)
			}
			flag, ok := v.number()
			if !ok {
				return arrayValueError()
			}
			if flag != 0 {
				out.cells = append(out.cells, a.cells[i*w:(i+1)*w]...)
			}
		}
		if len(out.cells) == 0 {
			if len(args) == 3 && args[2].width > 0 {
				return args[2]
			}
			return arrayError("#CALC!")
		}
		if columns {
			return out.transpose()
		}
		return out
	case "SORT", "UNIQUE", "SORTBY":
		columns, ok := boolArg(3)
		if fn == "SORTBY" {
			if len(args) < 2 {
				return arrayValueError()
			}
			columns, ok = args[1].rows() == 1 && args[1].width > 1, true
		} else if fn == "UNIQUE" {
			columns, ok = boolArg(1)
		}
		if !ok {
			return arrayValueError()
		}
		if columns {
			a = a.transpose()
		}
		out := a.order(fn, args)
		if columns && out.width > 0 {
			return out.transpose()
		}
		return out
	case "TRANSPOSE":
		if len(args) != 1 {
			return arrayValueError()
		}
		return a.transpose()
	case "CHOOSECOLS", "CHOOSEROWS", "TAKE", "DROP":
		return c.selectArray(fn, args)
	case "TOCOL", "TOROW":
		if len(args) > 3 {
			return arrayValueError()
		}
		ignore, ok := intArg(1, 0)
		byCol, ok2 := boolArg(2)
		if !ok || !ok2 || ignore < 0 || ignore > 3 {
			return arrayValueError()
		}
		if byCol {
			a = a.transpose()
		}
		out := sheetArray{width: 1}
		for _, v := range a.cells {
			if v.kind != 0 || ignore&1 == 0 {
				if v.kind != 'e' || ignore&2 == 0 {
					out.cells = append(out.cells, v)
				}
			}
		}
		if len(out.cells) == 0 {
			return arrayError("#CALC!")
		}
		if fn == "TOROW" {
			out.width = len(out.cells)
		}
		return out
	case "ROWS", "COLUMNS":
		if len(args) != 1 {
			return arrayValueError()
		}
		if fn == "ROWS" {
			return arrayScalar(arrayNumber(float64(h)))
		}
		return arrayScalar(arrayNumber(float64(w)))
	case "SUM", "AVERAGE", "MIN", "MAX", "COUNT", "COUNTA", "PRODUCT":
		count, n := 0, 0.0
		for _, m := range args {
			for _, v := range m.cells {
				if fn == "COUNTA" {
					if v.kind != 0 {
						count++
					}
					continue
				}
				if v.kind == 'e' && fn != "COUNT" {
					return arrayScalar(v)
				}
				if v.kind != 'n' {
					continue
				}
				x, _ := v.number()
				switch fn {
				case "MIN":
					if count == 0 || x < n {
						n = x
					}
				case "MAX":
					if count == 0 || x > n {
						n = x
					}
				case "PRODUCT":
					if count == 0 {
						n = 1
					}
					n *= x
				default:
					n += x
				}
				count++
			}
		}
		if fn == "AVERAGE" {
			if count == 0 {
				return arrayError("#DIV/0!")
			}
			n /= float64(count)
		}
		if fn == "COUNT" || fn == "COUNTA" {
			n = float64(count)
		}
		return arrayScalar(arrayNumber(n))
	case "INDEX":
		r, ok := intArg(1, 1)
		k, ok2 := intArg(2, 1)
		if !ok || !ok2 || len(args) > 3 || r < 0 || k < 0 || r > h || k > w {
			return arrayError("#REF!")
		}
		if r == 0 && k == 0 {
			return a
		}
		if r == 0 {
			return c.selectArray("CHOOSECOLS", []sheetArray{a, args[2]})
		}
		if k == 0 {
			return c.selectArray("CHOOSEROWS", []sheetArray{a, args[1]})
		}
		return arrayScalar(a.at(r-1, k-1))
	}
	return sheetArray{}
}

func (c *worksheetCalculation) selectArray(fn string, args []sheetArray) sheetArray {
	if len(args) < 2 {
		return arrayValueError()
	}
	a := args[0]
	cols := fn == "CHOOSECOLS"
	if cols {
		a = a.transpose()
	}
	h, w := a.rows(), a.width
	var indexes []int
	if fn == "DROP" || fn == "TAKE" {
		if len(args) > 3 {
			return arrayValueError()
		}
		for i := 1; i < len(args); i++ {
			if args[i].width == 0 {
				continue
			}
			if i == 2 {
				a = a.transpose()
			}
			size := a.rows()
			n, ok := args[i].integer(0)
			if !ok {
				return arrayValueError()
			}
			if n == 0 {
				return arrayError("#CALC!")
			}
			start, end := 0, size
			if fn == "DROP" {
				if n > 0 {
					start = n
				} else {
					end += n
				}
			} else if n > 0 {
				end = min(n, size)
			} else {
				start = max(0, size+n)
			}
			if start >= end {
				return arrayError("#CALC!")
			}
			a.cells = a.cells[start*a.width : end*a.width]
			if i == 2 {
				a = a.transpose()
			}
		}
		return a
	}
	for _, arg := range args[1:] {
		for _, v := range arg.cells {
			i, ok := arrayScalar(v).integer(0)
			if !ok || i == 0 || i > h || i < -h {
				return arrayValueError()
			}
			if i < 0 {
				i += h + 1
			}
			indexes = append(indexes, i-1)
			if len(indexes) > csvMaxRows {
				return sheetArray{}
			}
		}
	}
	if !c.arraySize(len(indexes), w) {
		return sheetArray{}
	}
	out := sheetArray{width: w}
	for _, i := range indexes {
		out.cells = append(out.cells, a.cells[i*w:(i+1)*w]...)
	}
	if cols {
		return out.transpose()
	}
	return out
}

func (a sheetArray) order(fn string, args []sheetArray) sheetArray {
	var indexes []int
	h, w := a.rows(), a.width
	if fn == "UNIQUE" {
		if len(args) > 3 {
			return arrayValueError()
		}
		once := 0
		if len(args) == 3 {
			var ok bool
			if once, ok = args[2].integer(0); !ok {
				return arrayValueError()
			}
		}
		counts := map[string]int{}
		keys := make([]string, h)
		size := 0
		for i := range h {
			var b strings.Builder
			for _, v := range a.cells[i*w : (i+1)*w] {
				size += len(v.text) + 4
				if size > 16<<20 {
					return sheetArray{}
				}
				b.WriteByte(v.kind)
				b.WriteString(strconv.Quote(strings.ToUpper(v.text)))
			}
			keys[i] = b.String()
			counts[keys[i]]++
		}
		for i, key := range keys {
			if counts[key] > 0 && (once == 0 || counts[key] == 1) {
				indexes = append(indexes, i)
				counts[key] = 0
			}
		}
		if len(indexes) == 0 {
			return arrayError("#CALC!")
		}
	} else {
		type key struct {
			src        sheetArray
			index, dir int
		}
		keys := []key{}
		if fn == "SORT" {
			if len(args) > 4 {
				return arrayValueError()
			}
			col, dir := 1, 1
			var ok bool
			if len(args) > 1 {
				if col, ok = args[1].integer(1); !ok || col < 1 || col > w {
					return arrayValueError()
				}
			}
			if len(args) > 2 {
				if dir, ok = args[2].integer(1); !ok || dir != 1 && dir != -1 {
					return arrayValueError()
				}
			}
			keys = append(keys, key{a, col - 1, dir})
		} else {
			for i := 1; i < len(args); i += 2 {
				m := args[i]
				if len(m.cells) != h || m.width != 1 && m.rows() != 1 {
					return arrayValueError()
				}
				dir := 1
				if i+1 < len(args) {
					var ok bool
					if dir, ok = args[i+1].integer(1); !ok || dir != 1 && dir != -1 {
						return arrayValueError()
					}
				}
				keys = append(keys, key{sheetArray{1, m.cells}, 0, dir})
			}
		}
		indexes = make([]int, h)
		for i := range indexes {
			indexes[i] = i
		}
		slices.SortStableFunc(indexes, func(i, j int) int {
			for _, k := range keys {
				a, b := k.src.at(i, k.index), k.src.at(j, k.index)
				if a.kind == 0 && b.kind != 0 {
					return 1
				}
				if b.kind == 0 && a.kind != 0 {
					return -1
				}
				if d := a.compare(b); d != 0 {
					return d * k.dir
				}
			}
			return 0
		})
	}
	out := sheetArray{w, make([]arrayCell, 0, len(indexes)*w)}
	for _, i := range indexes {
		out.cells = append(out.cells, a.cells[i*w:(i+1)*w]...)
	}
	return out
}
