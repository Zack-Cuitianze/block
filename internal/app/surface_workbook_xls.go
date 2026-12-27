package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"unicode/utf16"

	"block/internal/files"
	"block/internal/theme"
	"github.com/extrame/xls"
	"github.com/richardlehane/mscfb"
	"github.com/xuri/excelize/v2"
)

// Only Save As can create a file. The values-only path never emits formulas.
func convertLegacyWorkbook(data []byte) ([]byte, error) {
	return new(legacyWorkbookWriter).convert(data)
}

func convertFormattedXLS(data []byte) (out []byte, skipped int, err error) {
	out, skipped, _, err = convertXLSWithDetails(data)
	return
}

func convertXLSWithDetails(data []byte) (out []byte, skipped int, examples []string, err error) {
	w := legacyWorkbookWriter{formulas: true}
	out, err = w.convert(data)
	return out, w.skipped, w.examples, err
}

type legacyWorkbookWriter struct {
	src                        *xls.WorkBook
	dst                        *excelize.File
	colors                     []string
	styles                     map[uint16]int
	formulas                   bool
	refs                       *legacyReferences
	examples                   []string
	errorCells                 map[string]map[string]string
	skipped, fields, textBytes int
}

func (w *legacyWorkbookWriter) convert(data []byte) (converted []byte, err error) {
	defer func() {
		if recover() != nil {
			converted = nil
			err = errLegacyWorkbook
		}
	}()
	if int64(len(data)) > files.PreviewLimit {
		return nil, worksheetLimit()
	}
	stream, offsets, date1904, err := legacyWorkbookStream(data)
	if err != nil {
		return nil, err
	}
	src, err := xls.OpenReader(bytes.NewReader(data), "")
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if len(offsets) == 0 || len(offsets) != src.NumSheets() {
		return nil, errLegacyWorkbook
	}
	dst := excelize.NewFile()
	defer dst.Close()
	if err = dst.SetWorkbookProps(&excelize.WorkbookPropsOptions{Date1904: &date1904}); err != nil {
		return nil, err
	}
	w.src, w.dst = src, dst
	w.colors, err = legacyPalette(stream)
	if err != nil {
		return nil, err
	}
	w.styles = make(map[uint16]int)
	w.errorCells = make(map[string]map[string]string)
	if w.formulas && !src.Is5ver {
		w.refs = legacyWorkbookRefs(stream, src.SheetNames())
	}
	// Finish selecting and hiding sheets before streaming their XML.
	visible := -1
	hidden := map[string]bool{}
	for i := range offsets {
		sheet := src.GetSheet(i)
		if sheet == nil || sheet.Name == "" {
			return nil, errLegacyWorkbook
		}
		if i == 0 {
			err = dst.SetSheetName("Sheet1", sheet.Name)
		} else {
			_, err = dst.NewSheet(sheet.Name)
		}
		if err != nil {
			return nil, err
		}
		if dst.GetSheetName(i) != sheet.Name {
			return nil, errLegacyWorkbook
		}
		if sheet.Visibility != xls.WorkSheetVisible {
			hidden[sheet.Name] = sheet.Visibility == xls.WorkSheetVeryHidden
		} else if visible < 0 || sheet.Selected {
			visible = i
		}
	}
	if visible < 0 {
		return nil, errLegacyWorkbook
	}
	dst.SetActiveSheet(visible)
	for name, veryHidden := range hidden {
		if err = dst.SetSheetVisible(name, false, veryHidden); err != nil {
			return nil, err
		}
	}
	for i, offset := range offsets {
		if err = w.writeSheet(stream[offset:], src.GetSheet(i)); err != nil {
			return nil, err
		}
	}
	out, err := dst.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	if int64(out.Len()) > files.PreviewLimit {
		return nil, worksheetLimit()
	}
	return w.restoreErrors(out.Bytes())
}

func (w *legacyWorkbookWriter) style(index uint16) (int, error) {
	if id, ok := w.styles[index]; ok {
		return id, nil
	}
	id, err := legacyStyle(w.src, w.dst, w.colors, w.src.Style(index))
	if err == nil {
		w.styles[index] = id
	}
	return id, err
}

type legacySheet struct {
	values           map[csvPoint]any
	formulas, shared map[csvPoint][]byte
	rows             map[int]excelize.RowOpts
	protected        bool
	errorCells       map[string]string
}

// StreamWriter accepts a formula and its typed cache together. SetCellFormula
// would turn a numeric/boolean cache or a shared-string index into text.
func (w *legacyWorkbookWriter) writeSheet(stream []byte, sheet *xls.WorkSheet) error {
	data, err := w.readSheet(stream, sheet.Name)
	if err != nil {
		return err
	}
	writer, err := w.dst.NewStreamWriter(sheet.Name)
	if err != nil {
		return err
	}
	if len(data.errorCells) != 0 {
		w.errorCells[fmt.Sprintf("xl/worksheets/sheet%d.xml", writer.SheetID)] = data.errorCells
	}
	seen := 0
	for r := 0; r <= int(sheet.MaxRow); r++ {
		row := sheet.Row(r)
		opts := data.rows[r]
		if row.IsEmpty() && opts == (excelize.RowOpts{}) {
			continue
		}
		if row.LastCol() > csvMaxColumns {
			return worksheetLimit()
		}
		n := min(csvMaxColumns, row.LastCol()+1)
		w.fields += n
		if w.fields > csvMaxFields {
			return worksheetLimit()
		}
		cells := make([]any, n)
		for c := row.FirstCol(); c < n; c++ {
			p := csvPoint{r, c}
			cell := excelize.Cell{Value: data.values[p]}
			if cell.Value == nil {
				if text := row.Col(c); text != "" {
					cell.Value = text
				}
			}
			style, styled := row.Style(c)
			if record := data.formulas[p]; record != nil {
				seen++
				// A following STRING replaces the reader's cell, including its XF.
				style.Index, styled = binary.LittleEndian.Uint16(record[4:]), true
				// Some BIFF writers store a literal error as PtgErr(#N/A)
				// with the actual error in the cached result. It has no inputs.
				literalError := len(record) == 24 && binary.LittleEndian.Uint16(record[20:]) == 2 &&
					record[22] == 0x1c && record[23] == 0x2a && record[6] == 2 && binary.LittleEndian.Uint16(record[12:]) == 0xffff
				if w.formulas && !literalError {
					if !w.src.Is5ver && (!data.protected || w.formulaVisible(style.Index)) {
						cell.Formula = data.formula(record, p, w.refs)
					}
					if cell.Formula == "" {
						w.skipped++
						if len(w.examples) < 3 {
							w.examples = append(w.examples, sheet.Name+"!"+csvLetter(c)+strconv.Itoa(r+1))
						}
					}
				}
				if cell.Value == nil && cell.Formula == "" {
					cell.Value = theme.Tr("公式无缓存结果", "No cached formula result")
				}
			}
			if styled {
				cell.StyleID, err = w.style(style.Index)
				if err != nil {
					return err
				}
			}
			if cell.Value == nil && cell.Formula == "" && cell.StyleID == 0 {
				continue
			}
			// Inline strings can expand greatly when a shared value is repeated.
			if text, ok := cell.Value.(string); ok {
				if len(text) > excelize.TotalCellChars && len(utf16.Encode([]rune(text))) > excelize.TotalCellChars {
					return worksheetLimit()
				}
				w.textBytes += len(text)
			}
			w.textBytes += len(cell.Formula)
			if w.textBytes > 96<<20 {
				return worksheetLimit()
			}
			cells[c] = cell
		}
		if err = writer.SetRow("A"+strconv.Itoa(r+1), cells, opts); err != nil {
			return err
		}
	}
	if seen != len(data.formulas) {
		return errLegacyWorkbook
	}
	for _, merged := range sheet.MergedCells() {
		first, _ := excelize.CoordinatesToCellName(int(merged.FirstCol())+1, int(merged.FirstRow())+1)
		last, _ := excelize.CoordinatesToCellName(int(merged.LastCol())+1, int(merged.LastRow())+1)
		if err = writer.MergeCell(first, last); err != nil {
			return err
		}
	}
	return writer.Flush()
}

// A converted copy must not expose a protected sheet's hidden formulas.
func (w *legacyWorkbookWriter) formulaVisible(index uint16) bool {
	if int(index) >= len(w.src.Xfs) {
		return false
	}
	xf, ok := w.src.Xfs[index].(*xls.Xf8)
	return ok && xf.Type&2 == 0
}

var errLegacyWorkbook = errors.New("invalid or unsupported XLS workbook")

func legacyWorkbookStream(data []byte) ([]byte, []int, bool, error) {
	ole, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return nil, nil, false, err
	}
	for _, entry := range ole.File {
		if entry.Name != "Workbook" && entry.Name != "Book" {
			continue
		}
		if entry.Size <= 0 || entry.Size > int64(len(data)) {
			return nil, nil, false, errLegacyWorkbook
		}
		stream, err := io.ReadAll(io.LimitReader(entry, entry.Size))
		if err != nil || int64(len(stream)) != entry.Size {
			return nil, nil, false, errLegacyWorkbook
		}
		var offsets []int
		var date1904 bool
		err = readBIFF(stream, func(code uint16, v []byte) error {
			switch code {
			case 0x002f:
				return errLegacyWorkbook // FILEPASS
			case 0x0022:
				date1904 = len(v) >= 2 && binary.LittleEndian.Uint16(v) == 1
			case 0x0085: // BOUNDSHEET
				if len(v) < 6 || v[5] != 0 {
					return errLegacyWorkbook
				}
				pos := int(binary.LittleEndian.Uint32(v))
				if pos < 0 || pos >= len(stream) {
					return errLegacyWorkbook
				}
				offsets = append(offsets, pos)
			}
			return nil
		})
		return stream, offsets, date1904, err
	}
	return nil, nil, false, errLegacyWorkbook
}

func readBIFF(stream []byte, visit func(uint16, []byte) error) error {
	for len(stream) >= 4 {
		code := binary.LittleEndian.Uint16(stream)
		n := int(binary.LittleEndian.Uint16(stream[2:]))
		if n > len(stream)-4 {
			return errLegacyWorkbook
		}
		if code == 0x000a {
			return nil
		} // EOF
		if err := visit(code, stream[4:4+n]); err != nil {
			return err
		}
		stream = stream[4+n:]
	}
	return errLegacyWorkbook
}

func (w *legacyWorkbookWriter) readSheet(stream []byte, sheet string) (*legacySheet, error) {
	s := &legacySheet{
		values: make(map[csvPoint]any), rows: make(map[int]excelize.RowOpts),
		formulas: make(map[csvPoint][]byte), shared: make(map[csvPoint][]byte),
		errorCells: make(map[string]string),
	}
	le := binary.LittleEndian
	var props excelize.SheetPropsOptions
	var window, pane []byte
	var lastFormula csvPoint
	var text []uint16
	remaining := 0
	err := readBIFF(stream, func(code uint16, v []byte) error {
		if remaining != 0 && code != 0x003c {
			return errLegacyWorkbook
		}
		switch code {
		case 0x023e: // WINDOW2
			window = v
		case 0x0041: // PANE
			pane = v
		case 0x0012: // PROTECT
			s.protected = len(v) < 2 || le.Uint16(v) != 0
		case 0x0225: // DEFAULTROWHEIGHT, in twips
			if len(v) >= 4 {
				height := float64(le.Uint16(v[2:])) / 20
				if height > 0 && height <= excelize.MaxRowHeight {
					props.DefaultRowHeight = &height
				}
			}
		case 0x0055, 0x0099: // DEFCOLWIDTH (characters), STANDARDWIDTH (1/256)
			if len(v) >= 2 {
				width := float64(le.Uint16(v))
				if code == 0x0099 {
					width /= 256
				} else if props.DefaultColWidth != nil {
					return nil
				}
				if width > 0 && width <= excelize.MaxColumnWidth {
					props.DefaultColWidth = &width
				}
			}
		case 0x0208: // ROW
			if len(v) >= 14 {
				row := excelize.RowOpts{Hidden: v[12]&0x20 != 0, OutlineLevel: int(v[12] & 7)}
				height := le.Uint16(v[6:])
				if height&0x8000 == 0 && height != 0 {
					row.Height = min(float64(height)/20, excelize.MaxRowHeight)
				}
				if len(v) >= 16 && v[12]&0x80 != 0 {
					id, err := w.style(le.Uint16(v[14:]) & 0xfff)
					if err != nil {
						return err
					}
					row.StyleID = id
				}
				s.rows[int(le.Uint16(v))] = row
			}
		case 0x007d: // COLINFO
			if len(v) >= 10 {
				return w.columns(sheet, v)
			}
		case 0x04bc: // SHRFMLA follows the first FORMULA in a shared range.
			if len(v) >= 10 {
				s.shared[lastFormula] = v
			}
		case 0x0207, 0x003c: // STRING and its CONTINUE records
			if code == 0x0207 {
				f := s.formulas[lastFormula]
				if w.src.Is5ver || f == nil || f[6] != 0 || le.Uint16(f[12:]) != 0xffff {
					return nil
				}
				if len(v) < 3 || le.Uint16(v) > excelize.TotalCellChars {
					return errLegacyWorkbook
				}
				remaining, v = int(le.Uint16(v)), v[2:]
				text = text[:0]
			} else if remaining == 0 {
				return nil
			}
			if len(v) == 0 || v[0] > 1 {
				return errLegacyWorkbook
			}
			size := 1 + int(v[0])
			v = v[1:]
			n := min(remaining, len(v)/size)
			text = appendLegacyChars(text, v[:n*size], size)
			remaining -= n
			if remaining == 0 {
				s.values[lastFormula] = string(utf16.Decode(text))
			}
		case 0x0203, 0x0006, 0x0205, 0x027e, 0x00bd:
			if len(v) < 6 {
				return errLegacyWorkbook
			}
			p := csvPoint{int(le.Uint16(v)), int(le.Uint16(v[2:]))}
			if p.col >= csvMaxColumns {
				return worksheetLimit()
			}
			switch code {
			case 0x0203, 0x0006: // NUMBER or cached FORMULA
				if len(v) < 14 {
					return errLegacyWorkbook
				}
				if code == 0x0006 {
					if s.formulas[p] != nil {
						return errLegacyWorkbook
					}
					s.formulas[p], lastFormula = v, p
					if le.Uint16(v[12:]) == 0xffff {
						if v[6] == 1 {
							s.values[p] = v[8] != 0
						} else if v[6] == 2 {
							return s.setError(p, v[8])
						}
						break // text is stored in a following STRING
					}
				}
				s.values[p] = math.Float64frombits(le.Uint64(v[6:]))
			case 0x0205: // BOOLERR
				if len(v) < 8 {
					return errLegacyWorkbook
				}
				if v[7] != 0 {
					return s.setError(p, v[6])
				}
				s.values[p] = v[6] != 0
			case 0x027e, 0x00bd: // RK or MULRK
				for at := 6; at+4 <= len(v); at += 6 {
					bits := le.Uint32(v[at:])
					number := math.Float64frombits(uint64(bits&^3) << 32)
					if bits&2 != 0 {
						number = float64(int32(bits) >> 2)
					}
					if bits&1 != 0 {
						number /= 100
					}
					s.values[p] = number
					p.col++
				}
			}
		}
		if len(s.values) > csvMaxFields || len(s.formulas) > csvMaxFields {
			return worksheetLimit()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if remaining != 0 {
		return nil, errLegacyWorkbook
	}
	if err := w.sheetView(sheet, window, pane); err != nil {
		return nil, err
	}
	return s, w.dst.SetSheetProps(sheet, &props)
}

func (w *legacyWorkbookWriter) sheetView(sheet string, window, pane []byte) error {
	if len(window) < 2 {
		return nil
	}
	grid := window[0]&2 != 0
	if err := w.dst.SetSheetView(sheet, 0, &excelize.ViewOptions{ShowGridLines: &grid}); err != nil {
		return err
	}
	// A non-frozen PANE uses distances, not row and column counts.
	if window[0]&8 == 0 || len(pane) < 9 {
		return nil
	}
	le := binary.LittleEndian
	x, y := int(le.Uint16(pane)), int(le.Uint16(pane[2:]))
	row, col := int(le.Uint16(pane[4:])), int(le.Uint16(pane[6:]))
	if x == 0 && y == 0 || max(x, col) >= csvMaxColumns || pane[8] > 3 {
		return nil
	}
	topLeft, err := excelize.CoordinatesToCellName(max(x, col)+1, max(y, row)+1)
	if err != nil {
		return err
	}
	active := []string{"bottomRight", "topRight", "bottomLeft", "topLeft"}[pane[8]]
	return w.dst.SetPanes(sheet, &excelize.Panes{
		Freeze: true, XSplit: x, YSplit: y, TopLeftCell: topLeft, ActivePane: active,
	})
}

func appendLegacyChars(text []uint16, v []byte, size int) []uint16 {
	for len(v) >= size {
		u := uint16(v[0])
		if size == 2 {
			u = binary.LittleEndian.Uint16(v)
		}
		text = append(text, u)
		v = v[size:]
	}
	return text
}

func (w *legacyWorkbookWriter) columns(sheet string, v []byte) error {
	le := binary.LittleEndian
	first, last := int(le.Uint16(v)), min(int(le.Uint16(v[2:])), csvMaxColumns-1)
	if first > last {
		return nil
	}
	start, end := csvLetter(first), csvLetter(last)
	width := min(float64(le.Uint16(v[4:]))/256, excelize.MaxColumnWidth)
	if err := w.dst.SetColWidth(sheet, start, end, width); err != nil {
		return err
	}
	if id, err := w.style(le.Uint16(v[6:])); err != nil {
		return err
	} else if id != 0 {
		if err := w.dst.SetColStyle(sheet, start+":"+end, id); err != nil {
			return err
		}
	}
	if level := v[9] & 7; level != 0 {
		for col := first; col <= last; col++ {
			if err := w.dst.SetColOutlineLevel(sheet, csvLetter(col), level); err != nil {
				return err
			}
		}
	}
	if v[8]&1 != 0 || width == 0 {
		return w.dst.SetColVisible(sheet, start+":"+end, false)
	}
	return nil
}

// BIFF8's custom palette replaces entries starting at 8. The eight system
// colors and the remainder use the same indices as an OOXML workbook.
func legacyPalette(stream []byte) ([]string, error) {
	colors := slices.Clone(excelize.IndexedColorMapping[:64])
	err := readBIFF(stream, func(code uint16, b []byte) error {
		if code != 0x0092 {
			return nil
		}
		if len(b) < 2 {
			return errLegacyWorkbook
		}
		n := int(binary.LittleEndian.Uint16(b))
		if n > 56 || len(b) < 2+4*n {
			return errLegacyWorkbook
		}
		for i := range n {
			at := 2 + 4*i
			colors[i+8] = fmt.Sprintf("%02X%02X%02X", b[at], b[at+1], b[at+2])
		}
		return nil
	})
	return colors, err
}

func legacyStyle(src *xls.WorkBook, dst *excelize.File, colors []string, style xls.CellStyle) (int, error) {
	out := excelize.Style{}
	background := -1
	autoForeground := false
	if style.Format != "" && style.Format != "General" {
		out.CustomNumFmt = &style.Format
	}
	if int(style.Index) < len(src.Xfs) {
		if xf, ok := src.Xfs[style.Index].(*xls.Xf8); ok {
			// FONT 4 is reserved and omitted in the BIFF record stream.
			font := int(xf.Font)
			if font > 4 {
				font--
			}
			if xf.Font != 4 && font < len(src.Fonts) {
				out.Font = legacyFont(src.Fonts[font], colors)
			}
			if pattern, fg := int(xf.Linecolor>>26), int(xf.Groundcolor&127); pattern > 0 && pattern <= 18 && fg <= 64 {
				out.Fill = excelize.Fill{Type: "pattern", Pattern: pattern}
				if fg < len(colors) {
					out.Fill.Color = []string{colors[fg]}
				}
				if pattern > 1 {
					background = int(xf.Groundcolor >> 7 & 127)
					if fg == 64 {
						autoForeground = true
						out.Fill.Color = []string{colors[0]}
					}
				}
			}
			out.Border = legacyBorders(xf, colors)
			align := &excelize.Alignment{
				Horizontal: []string{"", "left", "center", "right", "fill", "justify", "centerContinuous", "distributed"}[xf.Align&7],
				WrapText:   xf.Align&8 != 0, JustifyLastLine: xf.Align&128 != 0,
				Indent: int(xf.Ident & 15), ShrinkToFit: xf.Ident&16 != 0,
			}
			if v := (xf.Align >> 4) & 7; v <= 4 {
				align.Vertical = []string{"top", "center", "bottom", "justify", "distributed"}[v]
			}
			if xf.Rotation <= 180 || xf.Rotation == 255 {
				align.TextRotation = int(xf.Rotation)
			}
			if direction := xf.Ident >> 6; direction <= 2 {
				align.ReadingOrder = uint64(direction)
			}
			out.Alignment = align
		}
	}
	if out.CustomNumFmt == nil && out.Font == nil && out.Alignment == nil && out.Fill.Type == "" && len(out.Border) == 0 {
		return 0, nil
	}
	id, err := dst.NewStyle(&out)
	if err != nil || background < 0 {
		return id, err
	}
	// NewStyle accepts only a foreground color for patterns. Complete the
	// fill before another XF with the same foreground can be deduplicated.
	fillID := dst.Styles.CellXfs.Xf[id].FillID
	fill := dst.Styles.Fills.Fill[*fillID].PatternFill
	bg := *fill.FgColor
	if autoForeground {
		fill.FgColor.RGB, fill.FgColor.Indexed = "", 64 // system foreground
	}
	if background < len(colors) {
		bg.RGB = "FF" + colors[background]
	} else {
		bg.RGB, bg.Indexed = "", 65 // system background
	}
	fill.BgColor = &bg
	return id, nil
}

func legacyFont(in xls.Font, colors []string) *excelize.Font {
	info := in.Info
	if info == nil {
		return nil
	}
	f := &excelize.Font{Bold: info.Bold >= 700, Italic: info.Flag&2 != 0, Strike: info.Flag&8 != 0}
	if info.Underline != 0 {
		f.Underline = "single"
		if info.Underline&0x0f == 2 {
			f.Underline = "double"
		}
	}
	if int(info.Color) < len(colors) {
		f.Color = colors[info.Color]
	}
	if info.Height > 0 && info.Height <= excelize.MaxFontSize*20 {
		f.Size = float64(info.Height) / 20
	}
	if len(utf16.Encode([]rune(in.Name))) <= excelize.MaxFontFamilyLength {
		f.Family = in.Name
	}
	if info.Escapement == 1 {
		f.VertAlign = "superscript"
	} else if info.Escapement == 2 {
		f.VertAlign = "subscript"
	}
	return f
}

func legacyBorders(xf *xls.Xf8, colors []string) []excelize.Border {
	var borders []excelize.Border
	add := func(side string, line, color uint32) {
		line, color = line&15, color&127
		if line == 0 || line > 13 {
			return
		}
		if int(color) >= len(colors) {
			color = 0 // automatic foreground
		}
		borders = append(borders, excelize.Border{Type: side, Style: int(line), Color: colors[color]})
	}
	a, b := xf.Linestyle, xf.Linecolor
	add("left", a, a>>16)
	add("right", a>>4, a>>23)
	add("top", a>>8, b)
	add("bottom", a>>12, b>>7)
	if a&(1<<30) != 0 {
		add("diagonalDown", b>>21, b>>14)
	}
	if a&(1<<31) != 0 {
		add("diagonalUp", b>>21, b>>14)
	}
	return borders
}
