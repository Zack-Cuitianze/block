package app

import (
	"errors"
	"fmt"
	"strings"

	"block/internal/plugins"
)

func (h *pluginHostUI) PluginTable(id string, req plugins.TableRequest, valid func() bool) (any, error) {
	var result any
	var err error
	if e := h.onMainWait(func() {
		if !valid() {
			err = plugins.ErrNoteConflict
			return
		}
		t, e := h.w.pluginFileTarget()
		if e != nil || t.grid == nil {
			err = errors.New("no active table")
			return
		}
		if req.Expected != "" && t.token() != req.Expected {
			err = plugins.ErrNoteConflict
			return
		}
		if req.Op == "" {
			result, err = t.readTable(req)
			return
		}
		if t.surf.Source.ReadOnly || t.st.ReadOnly {
			err = errors.New("table is read-only")
			return
		}
		err = t.editTable(id, req)
		if err == nil {
			result = map[string]bool{"ok": true}
			h.w.RequestRedraw()
		}
	}); e != nil {
		return nil, e
	}
	return result, err
}

func (t pluginFileTarget) readTable(req plugins.TableRequest) (any, error) {
	g := t.grid
	r, c := req.Row, req.Column
	if r == 0 && c == 0 {
		p := g.point()
		r, c = p.row+1, p.col+1
	}
	nr, nc := req.Rows, req.Columns
	if nr == 0 {
		nr = 1
	}
	if nc == 0 {
		nc = 1
	}
	if r < 1 || c < 1 || nr < 1 || nc < 1 || nr > 4096 || nc > csvMaxColumns || nr*nc > 4096 || r > len(g.rows)-nr+1 || c > len(g.columns)-nc {
		return nil, errors.New("table range exceeds sheet or 4096 cells")
	}
	values, display := make([][]string, nr), make([][]string, nr)
	size := 0
	for i := 0; i < nr; i++ {
		values[i], display[i] = make([]string, nc), make([]string, nc)
		for j := 0; j < nc; j++ {
			row, col := r-1+i, c-1+j
			values[i][j], display[i][j] = g.value(row, col), g.displayValue(row, col)
			size += len(values[i][j]) + len(display[i][j])
			if size > 4<<20 {
				return nil, errors.New("range exceeds 4 MiB")
			}
		}
	}
	sheet := ""
	if t.surf.book != nil {
		sheet = t.surf.book.active
	}
	return map[string]any{"sheet": sheet, "row": r, "column": c, "row_count": len(g.rows), "column_count": len(g.columns) - 1,
		"values": values, "display": display, "has_header": g.header, "read_only": t.st.ReadOnly, "selection_token": t.token()}, nil
}

// Selection edits must never spill into adjacent cells. The explicit table
// API can expand a sheet, whereas editor.insert stays within the selection.
func (t pluginFileTarget) replaceCells(id, mode, text string) error {
	g := t.grid
	rows, cols := g.selectedCells()
	if len(rows) == 0 || len(cols) == 0 {
		return errors.New("select cells first")
	}
	var data [][]string
	if len(rows) == 1 && len(cols) == 1 {
		if mode == "insert" {
			text = g.value(rows[0], cols[0]) + text
		}
		data = [][]string{{text}}
	} else {
		if mode == "insert" {
			return errors.New("select one cell to append text")
		}
		parsed := parseDelimitedSheet(text, '\t')
		if parsed.tooLarge || parsed.badLine != 0 || len(parsed.rows) != len(rows) {
			return errors.New("expected one TSV record per selected row")
		}
		data = parsed.rows
		for i, row := range data {
			if len(row) == 0 && len(cols) == 1 {
				data[i] = []string{""}
				continue
			}
			if len(row) != len(cols) {
				return errors.New("TSV must match the selected cells")
			}
		}
	}
	return t.setTableCells(id, rows, cols, data)
}

func (t pluginFileTarget) setTableCells(id string, rows, cols []int, data [][]string) error {
	s, g := t.surf, t.grid
	s.cancelAndWaitAsyncSave()
	s.pluginEditSource = id
	defer func() { s.pluginEditSource = "" }()
	for _, row := range data {
		if len(row) != len(cols) {
			return errors.New("ragged cell values")
		}
		for _, v := range row {
			if strings.ContainsRune(v, 0) {
				return errors.New("NUL is not a cell value")
			}
		}
	}
	return s.changeCSV(g, csvPoint{rows[0], cols[0]}, false, func(lines []string) []string {
		for i, r := range rows {
			for len(lines) <= r {
				lines = append(lines, "")
			}
			fields := g.tokens(lines[r])
			for j, c := range cols {
				for len(fields) <= c {
					fields = append(fields, "")
				}
				fields[c] = g.encodeField(data[i][j], strings.HasPrefix(fields[c], "\""))
			}
			lines[r] = strings.Join(fields, string(g.separator))
		}
		return lines
	})
}

func (t pluginFileTarget) editTable(id string, req plugins.TableRequest) error {
	s, g := t.surf, t.grid
	if req.Op == "set" {
		if len(req.Values) == 0 || len(req.Values[0]) == 0 {
			return errors.New("expected cell values")
		}
		nr, nc := len(req.Values), len(req.Values[0])
		if nr > 4096 || nc > csvMaxColumns || nr*nc > 4096 || req.Row < 1 || req.Column < 1 || req.Row > csvMaxRows-nr+1 || req.Column > csvMaxColumns-nc+1 {
			return errors.New("invalid table edit range")
		}
		rows, cols := make([]int, nr), make([]int, nc)
		for i := range rows {
			rows[i] = req.Row - 1 + i
		}
		for j := range cols {
			cols[j] = req.Column - 1 + j
		}
		return t.setTableCells(id, rows, cols, req.Values)
	}
	var action csvAction
	var index, limit int
	p := g.point()
	switch req.Op {
	case "insert_row", "delete_row":
		if req.Column != 0 {
			return errors.New("specify row only")
		}
		index, limit = req.Row, len(g.rows)
		p.row = index - 1
		action = csvDeleteRows
		if req.Op == "insert_row" {
			action = csvAbove
			limit++
		}
	case "insert_column", "delete_column":
		if req.Row != 0 {
			return errors.New("specify column only")
		}
		index, limit = req.Column, len(g.columns)-1
		p.col = index - 1
		action = csvDeleteCols
		if req.Op == "insert_column" {
			action = csvLeft
			limit++
		}
	default:
		return fmt.Errorf("unknown table operation %q", req.Op)
	}
	if index < 1 || index > limit {
		return errors.New("invalid row or column")
	}
	s.cancelAndWaitAsyncSave()
	s.pluginEditSource = id
	defer func() { s.pluginEditSource = "" }()
	if s.book != nil {
		return s.changeWorksheetAxis(req.Op, index)
	}
	return s.csvAction(g, action, p, false)
}
