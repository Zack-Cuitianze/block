package app

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

type legacyReferences struct {
	sheets    []string
	functions map[uint32]string
}

// An EXTERNSHEET index is not a sheet number. Keep its position even for
// unusable links, and only resolve SUPBOOK entries referring to this file.
func legacyWorkbookRefs(stream []byte, names []string) *legacyReferences {
	le := binary.LittleEndian
	var local []bool
	var ordinal uint32
	refs := &legacyReferences{functions: make(map[uint32]string)}
	valid := func(i int) bool {
		return i < len(names) && !strings.ContainsAny(names[i], "[]|:\r\n\x00")
	}
	err := readBIFF(stream, func(code uint16, v []byte) error {
		switch code {
		case 0x0018: // Lbl. PtgName uses a 1-based index including ordinary names.
			ordinal++
			if fn := legacyFutureFunction(v); fn != "" {
				refs.functions[ordinal] = fn
			}
		case 0x01ae: // SUPBOOK
			local = append(local, len(v) == 4 && le.Uint16(v[2:]) == 0x0401)
		case 0x0017: // EXTERNSHEET
			if len(v) < 2 || len(v) != 2+6*int(le.Uint16(v)) {
				return errLegacyWorkbook
			}
			for v = v[2:]; len(v) > 0; v = v[6:] {
				book, first, last := int(le.Uint16(v)), int(le.Uint16(v[2:])), int(le.Uint16(v[4:]))
				name := ""
				if book < len(local) && local[book] && first <= last && valid(first) && valid(last) {
					name = names[first]
					if first != last {
						name += ":" + names[last]
					}
				}
				refs.sheets = append(refs.sheets, name)
			}
		}
		return nil
	})
	if err != nil {
		return nil // ambiguous links must fall back to cached values
	}
	return refs
}

// Excel 2007 functions in BIFF8 use hidden workbook-scoped names with a
// #NAME? stub. Never import the definition or invoke an arbitrary named call.
func legacyFutureFunction(v []byte) string {
	le := binary.LittleEndian
	if len(v) < 17 || v[0]&0x3f != 0x0b || le.Uint16(v[4:]) != 2 || le.Uint16(v[8:]) != 0 || v[14] > 1 {
		return ""
	}
	width := 1 + int(v[14])
	end := 15 + int(v[3])*width
	if end+2 != len(v) || v[end] != 0x1c || v[end+1] != 0x1d {
		return ""
	}
	name := string(utf16.Decode(appendLegacyChars(nil, v[15:end], width)))
	switch strings.ToUpper(name) {
	case "_XLFN.IFERROR":
		return "IFERROR"
	case "_XLFN.SUMIFS":
		return "SUMIFS"
	case "_XLFN.COUNTIFS":
		return "COUNTIFS"
	case "_XLFN.AVERAGEIF":
		return "AVERAGEIF"
	case "_XLFN.AVERAGEIFS":
		return "AVERAGEIFS"
	}
	return ""
}

func validLegacyCall(name string, n int) bool {
	switch name {
	case "IFERROR":
		return n == 2
	case "AVERAGEIF":
		return n == 2 || n == 3
	case "COUNTIFS":
		return n >= 2 && n%2 == 0
	case "SUMIFS", "AVERAGEIFS":
		return n >= 3 && n%2 == 1
	}
	return false
}

// FORMULA and SHRFMLA both use a length-prefixed RPN token stream.
// PtgExp can also designate an array formula. Never expand it without a
// matching shared range, otherwise its cells would silently change meaning.
func (s *legacySheet) formula(record []byte, p csvPoint, refs *legacyReferences) string {
	le := binary.LittleEndian
	if len(record) < 22 {
		return ""
	}
	tokens := record[22:]
	n := int(le.Uint16(record[20:]))
	if n > len(tokens) {
		return ""
	}
	tokens = tokens[:n]
	if n == 5 && tokens[0] == 0x01 {
		anchor := csvPoint{int(le.Uint16(tokens[1:])), int(le.Uint16(tokens[3:]))}
		shared := s.shared[anchor]
		if len(shared) < 10 || p.row < int(le.Uint16(shared)) || p.row > int(le.Uint16(shared[2:])) ||
			p.col < int(shared[4]) || p.col > int(shared[5]) {
			return ""
		}
		n = int(le.Uint16(shared[8:]))
		if n > len(shared)-10 {
			return ""
		}
		tokens = shared[10 : 10+n]
	}
	return legacyFormulaText(tokens, p, refs)
}

// PtgRef and PtgArea already contain coordinates. Only RefN and AreaN
// encode their relative axes as offsets within the BIFF8 grid.
func legacyAddress(row, col uint16, p csvPoint, offsets bool) worksheetAddress {
	a := worksheetAddress{fixedRow: col&0x8000 == 0, fixedCol: col&0x4000 == 0}
	if offsets && !a.fixedRow {
		row += uint16(p.row)
	}
	if offsets && !a.fixedCol {
		col += uint16(p.col)
	}
	a.row, a.col = int(row)+1, int(col&255)+1
	return a
}

type legacyOperand struct {
	future   string // PtgName is valid only as the first argument to a future function
	text     string
	priority int
}

func (x legacyOperand) at(priority int) string {
	if x.priority < priority {
		return "(" + x.text + ")"
	}
	return x.text
}

var legacyOperators = [...]struct {
	text     string
	priority int
}{
	0x03: {"+", 3}, 0x04: {"-", 3}, 0x05: {"*", 4}, 0x06: {"/", 4}, 0x07: {"^", 5}, 0x08: {"&", 2},
	0x09: {"<", 1}, 0x0a: {"<=", 1}, 0x0b: {"=", 1}, 0x0c: {">=", 1}, 0x0d: {">", 1}, 0x0e: {"<>", 1},
}

// Decode complete expressions only. No free-form tokens from the file are
// copied into the formula: strings are quoted, references are reconstructed,
// and function IDs are allowlisted. Other names, add-ins and macro commands fail closed.
func legacyFormulaText(tokens []byte, p csvPoint, refs *legacyReferences) string {
	le := binary.LittleEndian
	if len(tokens) > 8192 {
		return ""
	}
	var stack []legacyOperand
	for len(tokens) != 0 {
		op := tokens[0]
		tokens = tokens[1:]
		if op >= 0x80 {
			return ""
		}
		if op >= 0x20 {
			op = op&0x1f | 0x20 // ignore result class (reference, value or array)
		}
		if op == 0x19 { // PtgAttr: optimized SUM or evaluation hints
			if len(tokens) < 3 {
				return ""
			}
			flag, n := tokens[0], int(le.Uint16(tokens[1:]))
			tokens = tokens[3:]
			switch flag {
			case 0x01, 0x02, 0x08, 0x40, 0x41: // volatile, IF, skip, whitespace
				continue
			case 0x04: // CHOOSE jump table
				if 2*(n+1) > len(tokens) {
					return ""
				}
				tokens = tokens[2*(n+1):]
				continue
			case 0x10: // SUM of one operand
			default:
				return ""
			}
		}
		expr := legacyOperand{priority: 9}
		size := len(stack)
		switch op {
		case 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e:
			if size < 2 || stack[size-2].text == "" || stack[size-1].text == "" {
				return ""
			}
			bin := legacyOperators[op]
			expr.priority = bin.priority
			expr.text = stack[size-2].at(bin.priority) + bin.text + stack[size-1].at(bin.priority+1)
			stack = stack[:size-2]
		case 0x12, 0x13, 0x14, 0x15:
			if size == 0 || stack[size-1].text == "" {
				return ""
			}
			x := stack[size-1]
			stack = stack[:size-1]
			switch op {
			case 0x12, 0x13:
				expr = legacyOperand{text: []string{"+", "-"}[op-0x12] + x.at(7), priority: 7}
			case 0x14:
				expr = legacyOperand{text: x.at(6) + "%", priority: 6}
			case 0x15:
				expr.text = "(" + x.text + ")"
			}
		case 0x16: // PtgMissArg
		case 0x17: // PtgStr
			if len(tokens) < 2 || tokens[1] > 1 {
				return ""
			}
			width := 1 + int(tokens[1])
			end := 2 + int(tokens[0])*width
			if end > len(tokens) {
				return ""
			}
			value := string(utf16.Decode(appendLegacyChars(nil, tokens[2:end], width)))
			expr.text = `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
			tokens = tokens[end:]
		case 0x1c, 0x1d: // PtgErr, PtgBool
			if len(tokens) < 1 {
				return ""
			}
			if op == 0x1c {
				expr.text = legacyErrors[tokens[0]]
				if expr.text == "" {
					return ""
				}
			} else if tokens[0] <= 1 {
				expr.text = []string{"FALSE", "TRUE"}[tokens[0]]
			} else {
				return ""
			}
			tokens = tokens[1:]
		case 0x1e: // PtgInt
			if len(tokens) < 2 {
				return ""
			}
			expr.text = strconv.Itoa(int(le.Uint16(tokens)))
			tokens = tokens[2:]
		case 0x1f: // PtgNum
			if len(tokens) < 8 {
				return ""
			}
			n := math.Float64frombits(le.Uint64(tokens))
			if math.IsNaN(n) || math.IsInf(n, 0) {
				return ""
			}
			expr.text = strconv.FormatFloat(n, 'G', -1, 64)
			tokens = tokens[8:]
		case 0x19, 0x21, 0x22: // AttrSum, Func, FuncVar
			id, argc := 4, 1
			if op != 0x19 {
				if op == 0x22 {
					if len(tokens) < 3 {
						return ""
					}
					argc, tokens = int(tokens[0]), tokens[1:]
				}
				if len(tokens) < 2 {
					return ""
				}
				id, tokens = int(le.Uint16(tokens)), tokens[2:]
			}
			if id >= len(legacyFunctions) {
				return ""
			}
			fn := legacyFunctions[id]
			if op == 0x21 {
				if fn.min != fn.max {
					return ""
				}
				argc = fn.min
			}
			if argc > size {
				return ""
			}
			params := stack[size-argc:]
			if id == 255 {
				if op != 0x22 || argc == 0 || !validLegacyCall(params[0].future, argc-1) {
					return ""
				}
				fn.name, params = params[0].future, params[1:]
			} else if fn.name == "" || argc < fn.min || argc > fn.max {
				return ""
			}
			args := make([]string, len(params))
			for i, arg := range params {
				if arg.future != "" {
					return ""
				}
				args[i] = arg.text
			}
			expr.text = fn.name + "(" + strings.Join(args, ",") + ")"
			stack = stack[:size-argc]
		case 0x23: // PtgName
			if refs == nil || len(tokens) < 4 {
				return ""
			}
			expr.future = refs.functions[le.Uint32(tokens)]
			if expr.future == "" {
				return ""
			}
			tokens = tokens[4:]
		case 0x24, 0x25, 0x2c, 0x2d, 0x3a, 0x3b: // Ref/Area, RefN/AreaN, Ref3d/Area3d
			var span worksheetSpan
			if op == 0x3a || op == 0x3b {
				if len(tokens) < 2 {
					return ""
				}
				idx := int(le.Uint16(tokens))
				if refs == nil || idx >= len(refs.sheets) || refs.sheets[idx] == "" {
					return ""
				}
				span.sheet, tokens = refs.sheets[idx], tokens[2:]
			}
			offsets := op == 0x2c || op == 0x2d
			if op&1 != 0 {
				if len(tokens) < 8 {
					return ""
				}
				span.first = legacyAddress(le.Uint16(tokens), le.Uint16(tokens[4:]), p, offsets)
				span.last = legacyAddress(le.Uint16(tokens[2:]), le.Uint16(tokens[6:]), p, offsets)
				span.multi = span.first != span.last || !strings.Contains(span.sheet, ":")
				tokens = tokens[8:]
			} else {
				if len(tokens) < 4 {
					return ""
				}
				span.first = legacyAddress(le.Uint16(tokens), le.Uint16(tokens[2:]), p, offsets)
				tokens = tokens[4:]
			}
			expr.text = span.String()
		default:
			return ""
		}
		if len(expr.text) > 8192*4 {
			return ""
		}
		stack = append(stack, expr)
	}
	if len(stack) != 1 || worksheetFormulaTooLong(stack[0].text) {
		return ""
	}
	return stack[0].text
}

var legacyErrors = map[byte]string{
	0: "#NULL!", 7: "#DIV/0!", 15: "#VALUE!", 23: "#REF!", 29: "#NAME?", 36: "#NUM!", 42: "#N/A",
}

// BIFF8 Ftab IDs and argument counts. PtgFunc omits the count for fixed arity.
var legacyFunctions = [...]struct {
	name     string
	min, max int
}{
	0: {"COUNT", 0, 30}, 1: {"IF", 2, 3}, 2: {"ISNA", 1, 1}, 3: {"ISERROR", 1, 1}, 4: {"SUM", 0, 30},
	5: {"AVERAGE", 1, 30}, 6: {"MIN", 1, 30}, 7: {"MAX", 1, 30}, 8: {"ROW", 0, 1}, 9: {"COLUMN", 0, 1},
	10: {"NA", 0, 0}, 11: {"NPV", 2, 30}, 12: {"STDEV", 1, 30}, 15: {"SIN", 1, 1}, 16: {"COS", 1, 1},
	17: {"TAN", 1, 1}, 18: {"ATAN", 1, 1}, 19: {"PI", 0, 0}, 20: {"SQRT", 1, 1}, 21: {"EXP", 1, 1},
	22: {"LN", 1, 1}, 23: {"LOG10", 1, 1}, 24: {"ABS", 1, 1}, 25: {"INT", 1, 1}, 26: {"SIGN", 1, 1},
	27: {"ROUND", 2, 2}, 28: {"LOOKUP", 2, 3}, 29: {"INDEX", 2, 4}, 31: {"MID", 3, 3}, 32: {"LEN", 1, 1},
	33: {"VALUE", 1, 1}, 34: {"TRUE", 0, 0}, 35: {"FALSE", 0, 0}, 36: {"AND", 1, 30}, 37: {"OR", 1, 30},
	38: {"NOT", 1, 1}, 39: {"MOD", 2, 2}, 46: {"VAR", 1, 30}, 48: {"TEXT", 2, 2},
	56: {"PV", 3, 5}, 57: {"FV", 3, 5}, 58: {"NPER", 3, 5}, 59: {"PMT", 3, 5}, 60: {"RATE", 3, 6},
	62: {"IRR", 1, 2}, 64: {"MATCH", 2, 3}, 65: {"DATE", 3, 3}, 66: {"TIME", 3, 3}, 67: {"DAY", 1, 1},
	68: {"MONTH", 1, 1}, 69: {"YEAR", 1, 1}, 70: {"WEEKDAY", 1, 2}, 71: {"HOUR", 1, 1}, 72: {"MINUTE", 1, 1},
	73: {"SECOND", 1, 1}, 74: {"NOW", 0, 0}, 76: {"ROWS", 1, 1}, 77: {"COLUMNS", 1, 1}, 82: {"SEARCH", 2, 3},
	86: {"TYPE", 1, 1}, 98: {"ASIN", 1, 1}, 99: {"ACOS", 1, 1}, 100: {"CHOOSE", 2, 30},
	101: {"HLOOKUP", 3, 4}, 102: {"VLOOKUP", 3, 4}, 105: {"ISREF", 1, 1}, 109: {"LOG", 1, 2},
	111: {"CHAR", 1, 1}, 112: {"LOWER", 1, 1}, 113: {"UPPER", 1, 1}, 114: {"PROPER", 1, 1}, 115: {"LEFT", 1, 2},
	116: {"RIGHT", 1, 2}, 117: {"EXACT", 2, 2}, 118: {"TRIM", 1, 1}, 119: {"REPLACE", 4, 4}, 120: {"SUBSTITUTE", 3, 4},
	121: {"CODE", 1, 1}, 124: {"FIND", 2, 3}, 126: {"ISERR", 1, 1}, 127: {"ISTEXT", 1, 1}, 128: {"ISNUMBER", 1, 1},
	129: {"ISBLANK", 1, 1}, 130: {"T", 1, 1}, 131: {"N", 1, 1}, 140: {"DATEVALUE", 1, 1}, 141: {"TIMEVALUE", 1, 1},
	162: {"CLEAN", 1, 1}, 167: {"IPMT", 4, 6}, 168: {"PPMT", 4, 6}, 169: {"COUNTA", 0, 30}, 183: {"PRODUCT", 0, 30},
	190: {"ISNONTEXT", 1, 1}, 193: {"STDEVP", 1, 30}, 194: {"VARP", 1, 30}, 197: {"TRUNC", 1, 2}, 198: {"ISLOGICAL", 1, 1},
	212: {"ROUNDUP", 2, 2}, 213: {"ROUNDDOWN", 2, 2}, 216: {"RANK", 2, 3}, 220: {"DAYS360", 2, 3}, 221: {"TODAY", 0, 0},
	227: {"MEDIAN", 1, 30}, 228: {"SUMPRODUCT", 1, 30}, 279: {"EVEN", 1, 1}, 285: {"FLOOR", 2, 2}, 288: {"CEILING", 2, 2},
	298: {"ODD", 1, 1}, 307: {"CORREL", 2, 2}, 309: {"FORECAST", 3, 3}, 311: {"INTERCEPT", 2, 2}, 315: {"SLOPE", 2, 2},
	321: {"SUMSQ", 0, 30}, 325: {"LARGE", 2, 2}, 326: {"SMALL", 2, 2}, 327: {"QUARTILE", 2, 2}, 328: {"PERCENTILE", 2, 2},
	330: {"MODE", 1, 30}, 336: {"CONCATENATE", 0, 30}, 337: {"POWER", 2, 2}, 342: {"RADIANS", 1, 1}, 343: {"DEGREES", 1, 1},
	344: {"SUBTOTAL", 2, 30}, 345: {"SUMIF", 2, 3}, 346: {"COUNTIF", 2, 2}, 347: {"COUNTBLANK", 1, 1}, 351: {"DATEDIF", 3, 3},
	367: {"VARA", 1, 30},
}
