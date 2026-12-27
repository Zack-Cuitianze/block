package app

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// Coordinates refer to the original record and field, never their sorted
// row or the current display order of the columns.
type csvCellEdit struct {
	row, col                int
	original, value         string
	version                 uint64
	tab                     int
	focus, replace, header  bool
	submit, cancel, refocus bool
}

func (g *csvSheet) headerSelected() bool {
	return g.header && g.selectedHeader > 0 && g.cursor < 0 && g.selected.Len() == 0
}

func (g *csvSheet) activeCell() (int, int, bool) {
	if g.headerSelected() {
		return 0, g.selectedHeader - 1, true
	}
	col, err := strconv.Atoi(g.list.Cells.Cursor)
	if err != nil || col < 0 || col >= len(g.columns)-1 || g.cursor < 0 || g.cursor >= len(g.order) || !g.selected.Has(g.cursor) {
		return 0, 0, false
	}
	return g.order[g.cursor], col, true
}

func (g *csvSheet) singleCell() bool {
	return g.selected.Len() == 1 && !g.list.Cells.All && g.list.Cells.Anchor == g.list.Cells.Cursor && g.selected.Has(g.cursor)
}

func (s *TabSurface) startCSVEdit(g *csvSheet) *csvCellEdit {
	v := s.csv
	row, col, ok := g.activeCell()
	if !ok || s.Source.ReadOnly || v.edit != nil || v.sheet != g || v.ready != nil || v.pending != nil || v.version != v.buffer.Version() {
		return nil
	}
	if g.headerSelected() {
		g.editHeader = g.selectedHeader
		return nil
	}
	if s.book != nil {
		if err := s.book.current().canEditCell(csvPoint{row, col}); err != nil {
			if s.OnNotify != nil {
				s.OnNotify(err.Error(), "warning")
			}
			return nil
		}
	}
	g.list.ScrollIntoView(g.cursor)
	initial := g.editValue(row, col)
	if s.book != nil && s.book.current().hiddenInput(csvPoint{row, col}) {
		initial = g.displayValue(row, col)
	}
	v.edit = &csvCellEdit{row: row, col: col, original: initial, value: initial, focus: true, version: v.version}
	return v.edit
}

// Move in displayed order, including after dragging a column header.
func (g *csvSheet) moveColumn(step int) {
	ids := g.list.Columns.Order
	if len(ids) == 0 {
		for _, col := range g.columns[1:] {
			ids = append(ids, col.ID)
		}
	}
	i := slices.Index(ids, g.list.Cells.Cursor) + step
	if i >= 0 && i < len(ids) && ids[i] != "row" {
		g.list.Cells = ui.ColumnRange{Cursor: ids[i], Anchor: ids[i]}
	}
}

func (v *csvView) clearEdit() {
	if v.edit.header {
		v.sheet.header = true
	}
	v.edit = nil
	v.dirty.Store(false)
}

func (e *csvCellEdit) render(c *ui.Context) {
	addr := csvLetter(e.col) + strconv.Itoa(e.row+1)
	field := bui.TextArea(c, &e.value, bui.TextAreaOptions{
		ID: "csv-edit-" + addr, Label: theme.Tr("编辑单元格 ", "Edit cell ") + addr,
		Height: theme.HeightControl,
	}).Grow(1).MinWidth(0).MarginX(-theme.Space8).Padding(theme.Space4, theme.Space6)
	field.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyEscape && k.Mods == 0:
			e.cancel = true
		case k.Key == ui.KeyEnter && k.Mods == 0, k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift):
			if k.Key == ui.KeyTab {
				e.tab = 1
				if k.Mods == ui.Shift {
					e.tab = -1
				}
			}
			e.value = k.Text()
			e.submit, e.refocus = true, true
		default:
			return false
		}
		return true
	}))
	if e.focus {
		e.focus = false
		n := utf8.RuneCountInString(e.value)
		start := 0
		if e.replace {
			start = n
		}
		field.Focus().SetTextSelection(start, n).ScrollIntoView()
	} else if field.FocusLeft() && !field.Composing() {
		e.submit = true
	}
}

// Locate the exact byte range using the decoded field lengths and the
// opening quote in the original record. LF normalization is shared with
// the buffer. Inside a quoted field every literal quote occupies two bytes.
func (g *csvSheet) replacement(snap codeed.Snapshot, e *csvCellEdit) codeed.Edit {
	fields := g.rows[e.row]
	start := g.starts[e.row]
	for i, field := range fields {
		quoted := start < snap.Len() && snap.Slice(start, start+1) == "\""
		end := start + len(field)
		if quoted {
			end += 2 + strings.Count(field, "\"")
		}
		if i == e.col {
			return codeed.Edit{Start: start, End: end, Text: g.encodeField(e.value, quoted || len(fields) == 1 && e.value == "")}
		}
		start = end + 1
	}
	// A short record has visible empty cells beyond its last delimiter.
	// Materialize only the missing columns up to the one being edited.
	if len(fields) > 0 {
		start--
	}
	padding := strings.Repeat(string(g.separator), e.col-max(0, len(fields)-1))
	padding = g.spillPadding(e.row, snap.Len(), snap.Len() > 0 && snap.Slice(snap.Len()-1, snap.Len()) != "\n") + padding
	return codeed.Edit{Start: start, End: start, Text: padding + g.encodeField(e.value, false)}
}

func (g *csvSheet) encodeField(value string, quoted bool) string {
	if g.quoteSeparators && strings.ContainsAny(value, csvSeparators) {
		quoted = true
	}
	if quoted || strings.IndexByte(value, g.separator) >= 0 || strings.ContainsAny(value, "\"\r\n") || strings.TrimSpace(value) != value {
		return "\"" + strings.ReplaceAll(value, "\"", "\"\"") + "\""
	}
	return value
}

// This step is also used by explicit save, tab close and quit. It never
// starts a second save while the workspace is already flushing the file.
func (s *TabSurface) applyCSVEdit() error {
	v := s.csv
	e := v.edit
	if !e.cancel && e.value != e.original {
		if s.Source.ReadOnly || s.code == nil || s.code.Buffer != v.buffer || v.buffer.Version() != e.version {
			return errors.New(theme.Tr("原文已变化，无法提交单元格。请先复制修改内容。", "Source changed. Copy your cell edit before continuing."))
		}
		edit := v.sheet.replacement(v.buffer.Snapshot(), e)
		if s.book != nil {
			if err := s.book.validateEdit(csvPoint{e.row, e.col}, e.value); err != nil {
				return err
			}
			if int64(v.buffer.Len()+len(edit.Text)-(edit.End-edit.Start)) > files.PreviewLimit {
				return worksheetLimit()
			}
		}
		v.buffer.Edit(edit)
	}
	v.clearEdit()
	return nil
}

func (s *TabSurface) finishCSVEdit() bool {
	if s.csv.edit == nil {
		return true
	}
	if err := s.applyCSVEdit(); err != nil {
		s.setSourceSaveStatus(err.Error())
		return false
	}
	s.saveChangedBuffer()
	return true
}

func (s *TabSurface) csvTableInput(g *csvSheet, svc ui.Services, ev ui.InputEvent) bool {
	if !s.shortcutsAllowed || s.Source.ReadOnly && (s.book == nil || len(s.book.undo)+len(s.book.redo) == 0) {
		return false
	}
	if e := s.csv.edit; e != nil {
		// More than one text event can arrive before the inline field is built.
		if e.focus && e.replace && ev.Kind == ui.InputText {
			e.value += ev.Text
			return true
		}
		return false
	}
	command := ""
	switch ev.Kind {
	case ui.InputCommand:
		command = ev.Text
	case ui.InputKeyDown:
		if ev.Mods == 0 && g.canSelect != nil && g.navigateProtected(ev.Key) {
			return true
		}
		switch {
		case ev.Key == ui.KeyZ && ev.Mods == ui.Cmd:
			command = "undo"
		case ev.Key == ui.KeyZ && ev.Mods == ui.Cmd|ui.Shift, ev.Key == ui.KeyY && ev.Mods == ui.Cmd:
			command = "redo"
		case ev.Key == ui.KeyV && ev.Mods == ui.Cmd:
			command = "paste"
		case ev.Key == ui.KeyX && ev.Mods == ui.Cmd:
			command = "cut"
		case (ev.Key == ui.KeyDelete || ev.Key == ui.KeyBackspace) && ev.Mods == 0:
			command = "delete"
		case ev.Key == ui.KeyTab && (ev.Mods == 0 || ev.Mods == ui.Shift) && s.book != nil && s.book.current().guard != nil:
			step := 1
			if ev.Mods == ui.Shift {
				step = -1
			}
			return s.book.current().moveInput(g, step)
		case ev.Key == ui.KeyF2 && ev.Mods == 0:
			return s.startCSVEdit(g) != nil || g.editHeader > 0
		}
	case ui.InputCompose:
		return !s.Source.ReadOnly && g.singleCell()
	case ui.InputText:
		if ev.Text != "" && g.singleCell() {
			if e := s.startCSVEdit(g); e != nil {
				e.value, e.replace = ev.Text, true
				return true
			}
		}
	}
	if s.book != nil && (command == "undo" || command == "redo") {
		if err := s.restoreWorkbook(command == "redo"); err != nil && s.OnNotify != nil {
			s.OnNotify(err.Error(), "error")
		}
		return true
	}
	if s.Source.ReadOnly {
		return false
	}
	switch command {
	case "undo", "redo":
		buf := s.csv.buffer
		if command == "undo" {
			buf.Undo()
		} else {
			buf.Redo()
		}
		s.saveChangedBuffer()
		s.RequestFocus()
		return true
	case "cut", "delete":
		if g.selected.Len() == 0 {
			return false
		}
		if command == "cut" {
			s.cutCSV(g, svc)
		} else {
			s.csvAction(g, csvClear, g.point(), true)
		}
		return true
	case "paste", "pasteAndMatchStyle":
		s.pasteClipboardCSV(g, svc)
		return true
	}
	return false
}
