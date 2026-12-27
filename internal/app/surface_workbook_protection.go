package app

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"github.com/xuri/excelize/v2"
)

// Workbook structure and cell permissions have independent scopes.
// Keep the original protection nodes on disk, including all unknown flags.
type worksheetGuard struct {
	Sheet            bool `xml:"sheet,attr"`
	NoSelectLocked   bool `xml:"selectLockedCells,attr"`
	NoSelectUnlocked bool `xml:"selectUnlockedCells,attr"`
	NoInsertRows     bool `xml:"insertRows,attr"`
	NoInsertColumns  bool `xml:"insertColumns,attr"`
	NoDeleteRows     bool `xml:"deleteRows,attr"`
	NoDeleteColumns  bool `xml:"deleteColumns,attr"`
	outside          bool
	lockedRows       map[int]bool
	lockedColumns    [csvMaxColumns]bool
	lockedRowStyle   bool
}

func (part *workbookSheet) readGuard(raw []byte) error {
	if !bytes.Contains(raw, []byte("sheetProtection")) {
		return nil
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "sheetProtection" {
			continue
		}
		g := &worksheetGuard{Sheet: true, NoInsertRows: true, NoInsertColumns: true, NoDeleteRows: true, NoDeleteColumns: true}
		if err = d.DecodeElement(g, &e); err != nil {
			return err
		}
		if g.Sheet {
			g.lockedRows = make(map[int]bool)
			part.guard = g
			// Even a sheet without writable cells may allow inserting rows.
			part.readOnly = g.NoInsertRows && g.NoInsertColumns
		}
		return nil
	}
}

// Fall back to the named style if the cell has no override. The default
// is locked, including <protection hidden="1"/> and missing style IDs.
func worksheetAccessAt(f *excelize.File, id int) (unlocked, hidden bool) {
	s := f.Styles
	xf := s.CellXfs.Xf[id]
	protection := xf.Protection
	if xf.ApplyProtection != nil && !*xf.ApplyProtection || protection == nil && xf.ApplyProtection == nil {
		protection = nil
		if base := xf.XfID; base != nil && *base >= 0 && s.CellStyleXfs != nil && *base < len(s.CellStyleXfs.Xf) {
			protection = s.CellStyleXfs.Xf[*base].Protection
		}
	}
	if protection != nil {
		unlocked = protection.Locked != nil && !*protection.Locked
		hidden = protection.Hidden != nil && *protection.Hidden
	}
	return
}

const hiddenFormulaMarker = "\uFFFC"

func (part *workbookSheet) hiddenInput(p csvPoint) bool {
	return part.guard != nil && part.styles.face(p).hidden
}

func (part *workbookSheet) formInput(p csvPoint) bool {
	if part.guard == nil {
		return !part.readOnly
	}
	face := part.styles.face(p)
	return face.unlocked && !part.guard.NoSelectUnlocked
}

func (part *workbookSheet) selectionAllowed(p csvPoint) bool {
	if part.guard == nil {
		return true
	}
	if part.styles.face(p).unlocked {
		return !part.guard.NoSelectUnlocked
	}
	return !part.guard.NoSelectLocked
}

func (part *workbookSheet) canSelectCells(rows, cols []int) bool {
	if part.guard == nil {
		return true
	}
	for _, r := range rows {
		for _, c := range cols {
			if !part.selectionAllowed(csvPoint{r, c}) {
				return false
			}
		}
	}
	return true
}

func protectedEditError() error {
	return errors.New(theme.Tr("单元格已锁定，请在可填写的单元格中编辑。", "This cell is locked. Choose an unlocked cell to edit."))
}

// MyGo updates its table selection directly for pointer and range gestures.
// Validate it before any command or formula bar uses the new coordinates.
func (g *csvSheet) enforceCellSelection() bool {
	if g.canSelect == nil || g.selected.Len() == 0 {
		return false
	}
	cols := g.selectedCols()
	for i := range g.selected.All() {
		for _, col := range cols {
			if !g.canSelect(csvPoint{g.order[i], col}) {
				g.selected.Clear()
				g.cursor = -1
				g.list.Cells = ui.ColumnRange{}
				return true
			}
		}
	}
	return false
}

func (g *csvSheet) navigateProtected(key ui.Key) bool {
	dr, dc := 0, 0
	switch key {
	case ui.KeyLeft:
		dc = -1
	case ui.KeyRight:
		dc = 1
	case ui.KeyUp:
		dr = -1
	case ui.KeyDown:
		dr = 1
	default:
		return false
	}
	i, col := g.cursor+dr, g.point().col+dc
	if g.cursor < 0 {
		i, col = 0, 0
	}
	for i >= 0 && i < len(g.order) && col >= 0 && col < len(g.columns)-1 {
		p := csvPoint{g.order[i], col}
		if g.canSelect(p) {
			g.choose(p)
			break
		}
		i, col = i+dr, col+dc
	}
	return true
}

func (part *workbookSheet) axisAllowed(op string, index int) bool {
	if part.readOnly {
		return false
	}
	g := part.guard
	if g == nil {
		return true
	}
	switch op {
	case "insert_row":
		return !g.NoInsertRows
	case "insert_column":
		return !g.NoInsertColumns
	case "delete_row", "delete_column":
		row := op == "delete_row"
		if g.outside || row && g.NoDeleteRows || !row && g.NoDeleteColumns || index < 1 {
			return false
		}
		// Deletion requires an unlocked axis, not just a visible unlocked region.
		ss := &part.styles
		if len(ss.faces) == 0 {
			return false
		}
		if row {
			id, ok := ss.rows[index-1]
			return ok && ss.faces[id].unlocked && !g.lockedRows[index-1]
		}
		return index <= csvMaxColumns && !g.lockedRowStyle && !g.lockedColumns[index-1] && ss.faces[ss.columns[index-1]].unlocked
	}
	return false
}

func (b *workbookView) axisToolAllowed(action csvAction, p csvPoint) bool {
	if b == nil {
		return true
	}
	part := b.current()
	if part.readOnly {
		return false
	}
	switch action {
	case csvAbove, csvBelow:
		return part.axisAllowed("insert_row", p.row+1)
	case csvLeft, csvRight:
		return part.axisAllowed("insert_column", p.col+1)
	case csvDeleteRows:
		return part.axisAllowed("delete_row", p.row+1)
	case csvDeleteCols:
		return part.axisAllowed("delete_column", p.col+1)
	case csvClear:
		return part.formInput(p)
	}
	return false
}

// Traverse input fields in display order, even on sorted sheets.
func (part *workbookSheet) moveInput(g *csvSheet, step int) bool {
	if part.guard == nil || part.readOnly || !g.singleCell() {
		return false
	}
	w := len(g.columns) - 1
	if w < 1 {
		return false
	}
	n := g.cursor*w + g.point().col + step
	for scanned := 0; n >= 0 && n < len(g.order)*w && scanned < csvMaxFields; scanned++ {
		p := csvPoint{g.order[n/w], n % w}
		if part.formInput(p) && part.canEditCell(p) == nil {
			g.choose(p)
			return true
		}
		n += step
	}
	return true
}
