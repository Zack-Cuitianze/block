package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/theme"
	"github.com/extrame/xls"
	"github.com/richardlehane/mscfb"
	"github.com/xuri/excelize/v2"
)

// BIFF workbooks are read-only. Convert the stored values in memory, then
// show them in the same grid. Only an explicit Save As can create an XLSX.
func convertLegacyWorkbook(data []byte) (converted []byte, err error) {
	defer func() {
		if recover() != nil {
			converted = nil
			err = errLegacyWorkbook
		}
	}()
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
	colors, err := legacyPalette(stream)
	if err != nil {
		return nil, err
	}
	styles := map[uint16]int{}
	visible := -1
	hidden := map[string]bool{}
	total := 0
	for i, offset := range offsets {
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
		if sheet.Visibility != xls.WorkSheetVisible {
			hidden[sheet.Name] = sheet.Visibility == xls.WorkSheetVeryHidden
		} else if visible < 0 || sheet.Selected {
			visible = i
		}
		// The public XLS reader returns formatted strings only. Recover raw numbers
		// and visibility from the corresponding worksheet's BIFF records.
		values, err := legacyCellValues(stream[offset:], dst, sheet.Name)
		if err != nil {
			return nil, err
		}
		for r := 0; r <= int(sheet.MaxRow); r++ {
			row := sheet.Row(r)
			if row == nil || row.IsEmpty() {
				continue
			}
			total += row.LastCol() + 1
			if row.LastCol() > csvMaxColumns || total > csvMaxFields {
				return nil, worksheetLimit()
			}
			for c := row.FirstCol(); c <= min(csvMaxColumns-1, row.LastCol()); c++ {
				addr, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if raw, ok := values[csvPoint{r, c}]; ok {
					// BIFF stores a text result in a following STRING record. When
					// neither record has a usable result, never silently drop a formula.
					if raw == nil {
						raw = row.Col(c)
						if raw == "" {
							raw = theme.Tr("公式无缓存结果", "No cached formula result")
						}
					}
					if err = dst.SetCellValue(sheet.Name, addr, raw); err != nil {
						return nil, err
					}
				} else if value := row.Col(c); value != "" {
					if err = dst.SetCellStr(sheet.Name, addr, value); err != nil {
						return nil, err
					}
				}
				if style, ok := row.Style(c); ok {
					id, exists := styles[style.Index]
					if !exists {
						id, err = legacyStyle(src, dst, colors, style)
						if err != nil {
							return nil, err
						}
						styles[style.Index] = id
					}
					if id != 0 {
						if err = dst.SetCellStyle(sheet.Name, addr, addr, id); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		for _, merged := range sheet.MergedCells() {
			first, _ := excelize.CoordinatesToCellName(int(merged.FirstCol())+1, int(merged.FirstRow())+1)
			last, _ := excelize.CoordinatesToCellName(int(merged.LastCol())+1, int(merged.LastRow())+1)
			if err = dst.MergeCell(sheet.Name, first, last); err != nil {
				return nil, err
			}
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
	out, err := dst.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	if int64(out.Len()) > files.PreviewLimit {
		return nil, worksheetLimit()
	}
	return out.Bytes(), nil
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

func legacyCellValues(stream []byte, dst *excelize.File, sheet string) (map[csvPoint]any, error) {
	values := map[csvPoint]any{}
	le := binary.LittleEndian
	err := readBIFF(stream, func(code uint16, v []byte) error {
		if len(v) < 6 {
			return nil
		}
		r, c := int(le.Uint16(v)), int(le.Uint16(v[2:]))
		p := csvPoint{r, c}
		switch code {
		case 0x0208: // ROW
			if len(v) >= 14 && v[12]&0x20 != 0 {
				return dst.SetRowVisible(sheet, r+1, false)
			}
		case 0x007d: // COLINFO
			if len(v) >= 10 && v[8]&1 != 0 && r <= c && r < csvMaxColumns {
				return dst.SetColVisible(sheet, csvLetter(r)+":"+csvLetter(min(c, csvMaxColumns-1)), false)
			}
		case 0x0203, 0x0006: // NUMBER or cached FORMULA
			if len(v) >= 14 {
				if code == 0x0006 && le.Uint16(v[12:]) == 0xffff {
					if v[6] == 1 {
						values[p] = v[8] != 0
					} else {
						values[p] = nil
					}
				} else {
					values[p] = math.Float64frombits(le.Uint64(v[6:]))
				}
			}
		case 0x0205: // BOOLERR
			if len(v) >= 8 && v[7] == 0 {
				values[p] = v[6] != 0
			}
		case 0x027e, 0x00bd: // RK or MULRK. Two low bits encode integer and /100.
			for at := 6; at+4 <= len(v); at += 6 {
				bits := le.Uint32(v[at:])
				number := math.Float64frombits(uint64(bits&^3) << 32)
				if bits&2 != 0 {
					number = float64(int32(bits) >> 2)
				}
				if bits&1 != 0 {
					number /= 100
				}
				values[p] = number
				p.col++
			}
		}
		if len(values) > csvMaxFields {
			return worksheetLimit()
		}
		return nil
	})
	return values, err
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
	if style.Format != "" && style.Format != "General" {
		out.CustomNumFmt = &style.Format
	}
	if int(style.Index) < len(src.Xfs) {
		if xf, ok := src.Xfs[style.Index].(*xls.Xf8); ok {
			font := int(xf.Font)
			// FONT 4 is reserved and omitted in the BIFF record stream.
			if font > 4 {
				font--
			}
			if xf.Font != 4 && font < len(src.Fonts) {
				in := src.Fonts[font]
				if info := in.Info; info != nil {
					f := &excelize.Font{Bold: info.Bold >= 700, Italic: info.Flag&2 != 0, Strike: info.Flag&8 != 0}
					if info.Underline != 0 {
						f.Underline = "single"
					}
					if int(info.Color) < len(colors) {
						f.Color = colors[info.Color]
					}
					if f.Bold || f.Italic || f.Strike || f.Underline != "" || f.Color != "" {
						if info.Height > 0 && info.Height <= 8180 {
							f.Size = float64(info.Height) / 20
						}
						if utf8.RuneCountInString(in.Name) <= 31 {
							f.Family = in.Name
						}
						out.Font = f
					}
				}
			}
			if fg := int(xf.Groundcolor & 127); xf.Linecolor>>26 == 1 && fg < len(colors) {
				out.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{colors[fg]}}
			}
			if h := xf.Align & 7; h >= 1 && h <= 3 {
				out.Alignment = &excelize.Alignment{Horizontal: []string{"", "left", "center", "right"}[h], WrapText: xf.Align&8 != 0}
			}
		}
	}
	if out.CustomNumFmt == nil && out.Font == nil && out.Alignment == nil && out.Fill.Type == "" {
		return 0, nil
	}
	return dst.NewStyle(&out)
}
