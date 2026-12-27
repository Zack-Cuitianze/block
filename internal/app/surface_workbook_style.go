package app

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"strconv"
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"github.com/xuri/excelize/v2"
)

// Styles are a display projection. Formatting still belongs to the original
// workbook, including formats the grid cannot draw.
type worksheetStyles struct {
	height, width int
	faces         []worksheetFace
	cells         map[uint32]uint16
	rows          map[int]uint16
	columns       [csvMaxColumns]uint16
}

type worksheetFace struct {
	fill, ink                       ui.Color
	unlocked, hidden                bool
	bold, italic, underline, strike bool
	horizontal, vertical            string
}

func worksheetColor(f *excelize.File, rgb string, index int, slot *int, tint float64) ui.Color {
	if index < 0 || index >= 64 && rgb == "" && slot == nil {
		return ui.Transparent
	}
	code := f.GetBaseColor(rgb, index, slot)
	// SpreadsheetML stores ARGB. In a cell the alpha byte is ignored,
	// including 00-prefixed RGB written by other spreadsheet applications.
	if len(code) == 8 {
		code = code[2:]
	}
	if len(code) != 6 {
		return ui.Transparent
	}
	if tint != 0 {
		code = excelize.ThemeColor(code, tint)[2:]
	}
	c, _ := theme.ParseHexColor("#" + code)
	return c
}

func worksheetFaceAt(f *excelize.File, id int) worksheetFace {
	var face worksheetFace
	s := f.Styles
	xf := s.CellXfs.Xf[id]
	if n := xf.FontID; n != nil && *n >= 0 && s.Fonts != nil && *n < len(s.Fonts.Font) {
		if font := s.Fonts.Font[*n]; font != nil {
			face.bold, face.italic = font.B.Value(), font.I.Value()
			face.underline = font.U != nil && font.U.Value() != "none"
			face.strike = font.Strike.Value()
			if c := font.Color; c != nil && !c.Auto {
				face.ink = worksheetColor(f, c.RGB, c.Indexed, c.Theme, c.Tint)
			}
		}
	}
	if n := xf.FillID; n != nil && *n >= 0 && s.Fills != nil && *n < len(s.Fills.Fill) {
		if fill := s.Fills.Fill[*n]; fill != nil && fill.PatternFill != nil && fill.PatternFill.PatternType == "solid" {
			c := fill.PatternFill.FgColor
			if c == nil {
				c = fill.PatternFill.BgColor
			}
			if c != nil && !c.Auto {
				face.fill = worksheetColor(f, c.RGB, c.Indexed, c.Theme, c.Tint)
			}
		}
	}
	if a := xf.Alignment; a != nil {
		face.horizontal, face.vertical = a.Horizontal, a.Vertical
	}
	if face.fill.A == 0 && face.ink == ui.RGB(0, 0, 0) { // design:allow Excel default foreground
		face.ink = ui.Transparent
	}
	return face
}

// Rows.Columns omits trailing empty cells, even when they have a fill. Read
// only actual cell references and row/column defaults. Probing the entire
// rectangle through GetCellStyle would materialize each missing cell.
func (part *workbookSheet) readCellStyles(raw []byte, f *excelize.File) error {
	if f.Styles == nil || f.Styles.CellXfs == nil || len(f.Styles.CellXfs.Xf) == 0 {
		return nil
	}
	s := &part.styles
	s.faces = make([]worksheetFace, min(1<<16, len(f.Styles.CellXfs.Xf)))
	custom := part.guard != nil
	for i := range s.faces {
		s.faces[i] = worksheetFaceAt(f, i)
		if part.guard != nil {
			s.faces[i].unlocked, s.faces[i].hidden = worksheetAccessAt(f, i)
		}
		if s.faces[i] != s.faces[0] {
			custom = true
		}
	}
	if !custom {
		return nil
	}
	recordInput := func(id uint16) {
		if part.guard != nil && !part.guard.NoSelectUnlocked && s.faces[id].unlocked {
			part.readOnly = false
		}
	}
	recordInput(0)
	s.cells = make(map[uint32]uint16)
	s.rows = make(map[int]uint16)
	d := xml.NewDecoder(bytes.NewReader(raw))
	r, c := -1, -1
	var inSheet bool
	for {
		token, err := d.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if end, ok := token.(xml.EndElement); ok && end.Name.Local == "sheetData" {
			return nil
		}
		elem, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		attr := func(key string) string {
			for _, a := range elem.Attr {
				if a.Name.Local == key && a.Name.Space == "" {
					return a.Value
				}
			}
			return ""
		}
		badStyle := false
		styleID := func(key string) uint16 {
			raw := attr(key)
			if raw == "" {
				return 0
			}
			n, err := strconv.ParseUint(raw, 10, 16)
			if err != nil || n >= uint64(len(s.faces)) {
				badStyle = true
				return 0
			}
			return uint16(n)
		}
		switch elem.Name.Local {
		case "col":
			start, _ := strconv.Atoi(attr("min"))
			end, _ := strconv.Atoi(attr("max"))
			id := styleID("style")
			if start > 0 && start <= csvMaxColumns && start <= end {
				recordInput(id)
				if s.faces[id].unlocked {
					s.width = max(s.width, min(end, csvMaxColumns))
				}
			}
			if part.guard != nil && end > csvMaxColumns {
				part.guard.outside = true
			}
			for i := max(1, start); i <= min(end, csvMaxColumns); i++ {
				s.columns[i-1] = id
			}
		case "sheetData":
			inSheet = true
		case "row":
			r++
			c = -1
			if n, err := strconv.Atoi(attr("r")); err == nil {
				r = n - 1
			}
			if attr("hidden") == "1" || attr("hidden") == "true" {
				part.hiddenRows[r] = true
			}
			if attr("s") != "" && attr("customFormat") != "0" && attr("customFormat") != "false" && r >= 0 && r < csvMaxRows {
				id := styleID("s")
				recordInput(id)
				s.rows[r] = id
				if part.guard != nil {
					if s.faces[id].unlocked {
						s.height = max(s.height, r+1)
					} else {
						part.guard.lockedRowStyle = true
					}
				}
			}
		case "c":
			if !inSheet || r < 0 || r >= csvMaxRows {
				if part.guard != nil {
					part.guard.outside = true
				}
				continue
			}
			c++
			if a := attr("r"); a != "" {
				x, y, err := excelize.CellNameToCoordinates(a)
				if err != nil || y != r+1 {
					if part.guard != nil {
						return worksheetLimit()
					}
					continue
				}
				c = x - 1
			}
			if part.guard != nil && (c < 0 || c >= csvMaxColumns) {
				part.guard.outside = true
			}
			if c >= 0 && c < csvMaxColumns && attr("s") != "" {
				// The dimension is optional. Explicitly styled blank cells
				// can be the only inputs in a protected form.
				s.height, s.width = max(s.height, r+1), max(s.width, c+1)
				id := styleID("s")
				recordInput(id)
				if part.guard != nil && !s.faces[id].unlocked {
					// Index exceptions once instead of walking the entire sheet on each redraw.
					part.guard.lockedRows[r] = true
					part.guard.lockedColumns[c] = true
				}
				s.cells[uint32(r*csvMaxColumns+c)] = id
			}
		}
		if badStyle && part.guard != nil {
			return worksheetLimit()
		}
	}
}

func (s *worksheetStyles) face(p csvPoint) worksheetFace {
	if len(s.faces) == 0 || p.col < 0 || p.col >= csvMaxColumns {
		return worksheetFace{}
	}
	id, ok := s.cells[uint32(p.row*csvMaxColumns+p.col)]
	if !ok {
		id, ok = s.rows[p.row]
	}
	if !ok {
		id = s.columns[p.col]
	}
	return s.faces[id]
}

// Preserve the author's colours unless that would make the text disappear
// against the app's dark paper or the selected fill.
var worksheetLinear = func() [256]float64 {
	var values [256]float64
	for i := range values {
		x := float64(i) / 255
		values[i] = x / 12.92
		if x > .04045 {
			values[i] = math.Pow((x+.055)/1.055, 2.4)
		}
	}
	return values
}()

func worksheetInk(ink, bg ui.Color) ui.Color {
	lum := func(c ui.Color) float64 {
		return .2126*worksheetLinear[c.R] + .7152*worksheetLinear[c.G] + .0722*worksheetLinear[c.B] + .05
	}
	b := lum(bg)
	readable := func(c ui.Color) bool {
		a := lum(c)
		return max(a, b) >= 3.5*min(a, b)
	}
	if readable(ink) {
		return ink
	}
	end := ui.RGB(255, 255, 255) // design:allow SpreadsheetML automatic ink
	if b > .229 {
		end = ui.RGB(0, 0, 0) // design:allow SpreadsheetML automatic ink
	}
	for _, step := range []float32{.25, .5, .75} {
		if c := ink.Mix(end, step); readable(c) {
			return c
		}
	}
	return end
}

func (part *workbookSheet) paintCell(g *csvSheet, row, col int, value string, box, text ui.Element, pal *theme.Palette) {
	p := csvPoint{g.order[row], col - 1}
	if part.hiddenRows[p.row] || part.hiddenCols[p.col] {
		return
	}
	face := part.styles.face(p)
	if face.fill.A != 0 || value != "" {
		selected := g.selected.Has(row) && g.list.CellSelected(row, col)
		if face.fill.A != 0 {
			bg := face.fill
			if selected {
				bg = bg.Mix(pal.Accent, .19)
			}
			box.Background(bg).ZIndex(-1)
			ink := face.ink
			if ink.A == 0 {
				ink = pal.Text
			}
			text.TextColor(worksheetInk(ink, bg))
		} else if !selected && face.ink.A != 0 {
			text.TextColor(worksheetInk(face.ink, pal.Paper))
		} else if !selected {
			text.TextColor(pal.Text)
		}
	}
	if value == "" {
		return
	}
	if face.bold {
		text.FontWeight(theme.WeightTitle)
	}
	if face.italic {
		text.Italic()
	}
	if face.underline {
		text.Underline()
	}
	if face.strike {
		text.Strikethrough()
	}
	switch face.vertical {
	case "top":
		text.AlignSelf(ui.Start)
	case "bottom":
		text.AlignSelf(ui.End)
	}
	align := ui.Start
	switch face.horizontal {
	case "center", "centerContinuous":
		align = ui.Center
	case "right":
		align = ui.End
	case "", "general":
		switch part.input(p).kind {
		case excelize.CellTypeNumber, excelize.CellTypeDate:
			align = ui.End
		case excelize.CellTypeBool, excelize.CellTypeError:
			align = ui.Center
		case excelize.CellTypeFormula, excelize.CellTypeUnset:
			if _, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
				align = ui.End
			}
		}
	}
	if align != ui.Start {
		text.Grow(1).TextAlign(align)
	}
}
