package app

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"block/internal/theme"
	"github.com/xuri/excelize/v2"
)

// The grid edits displayed strings. Retain the input type even after clearing
// a cell so undo restores the original number, date, boolean or text identifier.
type worksheetInput struct {
	kind   excelize.CellType
	sample string
	raw    float64
	date   *worksheetDate
}

type worksheetDate struct {
	layout   string
	original time.Time
}

func (part *workbookSheet) input(p csvPoint) worksheetInput {
	if p.row >= 0 && p.row < len(part.inputs) && p.col >= 0 && p.col < len(part.inputs[p.row]) {
		return part.inputs[p.row][p.col]
	}
	return worksheetInput{}
}

// Rows skips trailing empty cells, including preformatted entry fields.
// Resolve those styles only for cells being edited, not the entire rectangle.
func worksheetStyle(f *excelize.File, sheet, cell string) (*excelize.Style, error) {
	id, err := f.GetCellStyle(sheet, cell)
	if err != nil || id == 0 {
		return nil, err
	}
	return f.GetStyle(id)
}

var dateSymbols = strings.NewReplacer(
	"yyyy", "2006", "yy", "06", "mmmm", "January", "mmm", "Jan", "mm", "01", "m", "1", "dd", "02", "d", "2",
	"hh:mm:ss", "15:04:05", "h:mm:ss", "15:04:05", "hh:mm", "15:04", "h:mm", "15:04",
)

func worksheetDateLayout(style *excelize.Style) string {
	if style == nil {
		return ""
	}
	switch style.NumFmt {
	case 14:
		return "1/2/06"
	case 15:
		return "2-Jan-06"
	case 18:
		return "3:04 PM"
	case 19:
		return "3:04:05 PM"
	case 20:
		return "15:04"
	case 21:
		return time.TimeOnly
	case 22:
		return "1/2/06 15:04"
	}
	if style.CustomNumFmt == nil {
		return ""
	}
	code, _, _ := strings.Cut(strings.ToLower(*style.CustomNumFmt), ";")
	code = strings.NewReplacer("\\", "", `"`, "").Replace(code)
	switch code {
	case "h:mm", "hh:mm":
		return "15:04"
	case "h:mm:ss", "hh:mm:ss":
		return time.TimeOnly
	}
	if !strings.Contains(code, "yy") || !strings.Contains(code, "m") || strings.ContainsAny(code, "[]#%") {
		return ""
	}
	return dateSymbols.Replace(code)
}

// A new number format is part of the initiating cell edit. On undo the
// previous General style (including any existing colors) must return too.
type worksheetFormat struct {
	id    int
	value string
}

func (part *workbookSheet) emptyWorksheetValue(f *excelize.File, sheet, cell string, p csvPoint, value string) (any, error) {
	style, err := worksheetStyle(f, sheet, cell)
	if err != nil {
		return nil, err
	}
	var in worksheetInput
	if style != nil {
		code := ""
		if style.CustomNumFmt != nil {
			code = *style.CustomNumFmt
		}
		layout := worksheetDateLayout(style)
		switch {
		case style.NumFmt == 49 || code == "@":
			return value, nil
		case style.NumFmt == 9 || style.NumFmt == 10 || strings.Contains(code, "%"):
			in.kind, in.sample = excelize.CellTypeNumber, "0%"
		case layout != "":
			in.date = &worksheetDate{layout: layout}
		case style.NumFmt >= 5 && style.NumFmt <= 8 || style.NumFmt == 42 || style.NumFmt == 44:
			in.kind, in.sample = excelize.CellTypeNumber, "$0"
		case strings.ContainsAny(code, "¥￥$€£"):
			in.kind, in.sample = excelize.CellTypeNumber, code
		}
	}
	// Empty General cells can acquire a format from unambiguous input.
	// Respect explicit text and other number formats, including empty fields.
	if style == nil || style.NumFmt == 0 && (style.CustomNumFmt == nil || strings.EqualFold(*style.CustomNumFmt, "General")) {
		if raw, format := inferWorksheetFormat(value); format != "" && part.guard == nil {
			prior, err := f.GetCellStyle(sheet, cell)
			if err != nil {
				return nil, err
			}
			if style == nil {
				style = &excelize.Style{}
			}
			style.CustomNumFmt = &format
			id, err := f.NewStyle(style)
			if err != nil {
				return nil, err
			}
			if err = f.SetCellStyle(sheet, cell, cell, id); err != nil {
				return nil, err
			}
			if part.inferred == nil {
				part.inferred = make(map[csvPoint]worksheetFormat)
			}
			part.inferred[p] = worksheetFormat{id: prior, value: part.saved.value(p.row, p.col)}
			return raw, nil
		}
	}
	return in.parse(value)
}

func inferWorksheetFormat(value string) (any, string) {
	for _, layout := range []string{"15:04", time.TimeOnly} {
		if t, err := time.Parse(layout, value); err == nil {
			mask := "hh:mm"
			if layout == time.TimeOnly {
				mask = "hh:mm:ss"
			}
			h, m, s := t.Clock()
			return float64(h*3600+m*60+s) / 86400, mask
		}
	}
	for _, layout := range []string{"2006-1-2", "2006/1/2", "2006年1月2日"} {
		if date, err := time.Parse(layout, value); err == nil && date.Year() >= 1900 {
			return date, "yyyy-mm-dd"
		}
	}
	percentage := strings.HasSuffix(value, "%")
	i := strings.IndexAny(value, "¥￥$€£")
	if percentage && i >= 0 || !percentage && i < 0 {
		return nil, ""
	}
	n, ok := workbookNumber(value, value)
	if !ok {
		return nil, ""
	}
	decimal := ""
	if _, fraction, has := strings.Cut(value, "."); has {
		decimal = "." + strings.Repeat("0", len(strings.TrimRight(fraction, "%)")))
	}
	if percentage {
		return n, "0" + decimal + "%"
	}
	symbol := strings.SplitN(value[i:], "", 2)[0]
	format := `"` + symbol + `"#,##0` + decimal
	if strings.HasPrefix(value, "(") {
		format += ";(" + format + ")"
	}
	return n, format
}

func readWorksheetInput(f *excelize.File, sheet, cell, shown string) (worksheetInput, error) {
	kind, err := f.GetCellType(sheet, cell)
	if err != nil {
		return worksheetInput{}, err
	}
	in := worksheetInput{kind: kind, sample: shown}
	if kind == excelize.CellTypeUnset {
		// Numeric cells in Office often omit the type attribute.
		in.kind = excelize.CellTypeNumber
	}
	if in.kind != excelize.CellTypeNumber && in.kind != excelize.CellTypeDate {
		return in, nil
	}
	raw, err := f.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	if err != nil {
		return in, err
	}
	var d time.Time
	n, e := strconv.ParseFloat(raw, 64)
	if e == nil {
		in.raw = n
	} else if in.kind == excelize.CellTypeNumber {
		return in, e
	}
	if !strings.ContainsAny(shown, "-/年月:") {
		return in, nil
	}
	if e == nil && raw != shown && n >= 0 && n < 3000000 {
		d, _ = excelize.ExcelDateToTime(n, f.WorkBook.WorkbookPr != nil && f.WorkBook.WorkbookPr.Date1904)
	} else if kind == excelize.CellTypeDate {
		d, _ = time.Parse(time.RFC3339, raw)
		if d.IsZero() {
			d, _ = time.Parse(time.DateOnly, raw)
		}
	}
	// Match against the underlying date, not the apparent order of the
	// digits. This also handles workbooks using the 1904 date system.
	if !d.IsZero() {
		style, err := worksheetStyle(f, sheet, cell)
		if err != nil {
			return in, err
		}
		if layout := worksheetDateLayout(style); layout != "" {
			in.date = &worksheetDate{layout, d}
			return in, nil
		}
		for _, layout := range []string{
			time.DateOnly, "2006-1-2", "2006/01/02", "2006/1/2", "2006年1月2日",
			"01/02/06", "1/2/06", "01/02/2006", "1/2/2006", "02/01/06", "2/1/06", "02/01/2006",
			"2/1/2006", "01-02-06", "1-2-06", "2006-01", "2006/01", "2006-01-02 15:04:05", "2006-01-02 15:04",
			"01/02/2006 15:04", "1/2/2006 15:04", "02/01/2006 15:04", "2/1/2006 15:04",
		} {
			if d.Format(layout) == shown {
				in.date = &worksheetDate{layout, d}
				break
			}
		}
	}
	return in, nil
}

// Use Excel's leading apostrophe as a text escape in the editable
// projection. In particular, a literal "=1+1" must be distinguishable
// from the formula =1+1 in the buffer and its undo history.
func worksheetTextInput(value string) string {
	if strings.HasPrefix(value, "=") || strings.HasPrefix(value, "'") {
		return "'" + value
	}
	return value
}

func (in worksheetInput) parse(value string) (any, error) {
	if value == "" {
		return nil, nil
	}
	if strings.HasPrefix(value, "'") {
		return value[1:], nil
	}
	if strings.HasPrefix(value, "=") {
		// Undo must restore the original type and expression, including
		// existing formulas that Block does not evaluate.
		if value == in.sample {
			if in.kind == excelize.CellTypeFormula {
				return worksheetFormula(value[1:]), nil
			}
			return value, nil
		}
		return parseWorksheetFormula(value[1:])
	}
	// Undo of a rounded display value must restore the unrounded source.
	if in.kind == excelize.CellTypeNumber && value == in.sample {
		return in.raw, nil
	}
	if in.date != nil {
		d := in.date
		if value == in.sample && !d.original.IsZero() {
			return d.original, nil
		}
		if strings.HasPrefix(d.layout, "15:") || strings.HasPrefix(d.layout, "3:") {
			for _, layout := range []string{d.layout, "15:04", time.TimeOnly} {
				if t, err := time.Parse(layout, value); err == nil {
					h, m, sec := t.Clock()
					return float64(int(in.raw)) + float64(h*3600+m*60+sec)/86400, nil
				}
			}
			return nil, errors.New(theme.Tr("请按原格式或 HH:MM 输入时间。", "Enter a time in the original format or HH:MM."))
		}
		for _, layout := range []string{d.layout, time.DateOnly, "2006/1/2", "2006-1-2", "2006-1-2 15:04", "2006/1/2 15:04"} {
			v, err := time.Parse(layout, value)
			if err != nil {
				continue
			}
			y, m, day := v.Date()
			if layout == "2006-01" || layout == "2006/01" {
				day = min(d.original.Day(), time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day())
			}
			if !strings.Contains(layout, ":") {
				h, minute, sec := d.original.Clock()
				v = time.Date(y, m, day, h, minute, sec, d.original.Nanosecond(), time.UTC)
			}
			return v, nil
		}
		return nil, errors.New(theme.Tr("请按原格式或 YYYY-MM-DD 输入日期。", "Enter a date in the original format or YYYY-MM-DD."))
	}
	switch in.kind {
	case excelize.CellTypeBool:
		if strings.EqualFold(value, "true") || strings.EqualFold(value, "false") {
			return strings.EqualFold(value, "true"), nil
		}
		return nil, errors.New(theme.Tr("请输入 TRUE 或 FALSE。", "Enter TRUE or FALSE."))
	case excelize.CellTypeNumber, excelize.CellTypeUnset, excelize.CellTypeDate, excelize.CellTypeFormula:
		if n, ok := workbookNumber(in.sample, value); ok {
			return n, nil
		}
		if in.kind != excelize.CellTypeUnset && in.kind != excelize.CellTypeFormula {
			return nil, errors.New(theme.Tr("无法按原格式保存数值，请使用数字或在 Excel 中编辑。", "Cannot preserve this number format. Enter a number or edit it in Excel."))
		}
	}
	return value, nil
}

// Capture rich runs lazily, before the first write turns them into plain
// text. Undo can then restore their original boundaries and typefaces.
func (part *workbookSheet) writeCell(f *excelize.File, sheet, cell string, p csvPoint, text string, value any) error {
	in := part.input(p)
	if in.kind == excelize.CellTypeInlineString || in.kind == excelize.CellTypeSharedString {
		if _, seen := part.rich[p]; !seen && part.saved.value(p.row, p.col) == in.sample {
			runs, err := f.GetCellRichText(sheet, cell)
			if err != nil {
				return err
			}
			if len(runs) > 1 || len(runs) == 1 && runs[0].Font != nil {
				if part.rich == nil {
					part.rich = make(map[csvPoint][]excelize.RichTextRun)
				}
				part.rich[p] = runs
			}
		}
		if runs := part.rich[p]; part.replaying && text == in.sample && len(runs) > 0 {
			if err := f.SetCellValue(sheet, cell, nil); err != nil {
				return err
			}
			return f.SetCellRichText(sheet, cell, runs)
		}
	}
	return writeWorksheetValue(f, sheet, cell, value)
}

// Excelize's time.Time path builds a new style even for a formatted cell.
// It can change the date mask and add a second alpha prefix to an ARGB fill.
// Write only the serial number so the workbook keeps its original style.
func writeWorksheetValue(f *excelize.File, sheet, cell string, value any) error {
	if formula, ok := value.(worksheetFormula); ok {
		// SetCellFormula alone leaves the old literal or formula cache in <v>.
		if err := f.SetCellValue(sheet, cell, nil); err != nil {
			return err
		}
		return f.SetCellFormula(sheet, cell, string(formula))
	}
	date, ok := value.(time.Time)
	if !ok {
		return f.SetCellValue(sheet, cell, value)
	}
	uses1904 := f.WorkBook.WorkbookPr != nil && f.WorkBook.WorkbookPr.Date1904
	epoch := time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	if uses1904 {
		epoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if date.Before(epoch) {
		return errors.New(theme.Tr("日期早于此工作簿支持的起始日期。", "Date precedes this workbook’s date system."))
	}
	days := float64(date.Unix()-epoch.Unix())/86400 + float64(date.Nanosecond())/86400e9
	if !uses1904 && days >= 60 {
		// The 1900 date system reserves serial 60 for a fictitious leap day.
		days++
	}
	return f.SetCellFloat(sheet, cell, days, -1, 64)
}

// Preserve zero-prefixed identifiers and numbers beyond Excel's precision.
var worksheetNumber = regexp.MustCompile(`^([¥￥$€£]?)(-?(?:0|[1-9][0-9]*|[1-9][0-9]{0,2}(?:,[0-9]{3})+)(?:\.[0-9]+)?)(%?)$`)

func workbookNumber(old, value string) (float64, bool) {
	negative := strings.HasPrefix(value, "(") && strings.HasSuffix(value, ")")
	if negative {
		value = strings.TrimSpace(value[1 : len(value)-1])
	} else if strings.HasPrefix(value, "-") {
		value = strings.TrimSpace(value[1:])
		negative = true
	}
	m := worksheetNumber.FindStringSubmatch(value)
	if m == nil || !strings.Contains(old, m[1]) || !strings.Contains(old, m[3]) || negative && strings.HasPrefix(m[2], "-") {
		return 0, false
	}
	number := strings.ReplaceAll(m[2], ",", "")
	if len(strings.ReplaceAll(strings.TrimPrefix(number, "-"), ".", "")) > 15 {
		return 0, false
	}
	n, err := strconv.ParseFloat(number, 64)
	if strings.HasSuffix(strings.TrimRight(old, ") "), "%") {
		n /= 100
	}
	if negative {
		n = -n
	}
	return n, err == nil
}
