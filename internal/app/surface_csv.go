package app

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// The editor owns the bytes. The sheet only holds a projection of one
// immutable snapshot, including edits that have not finished saving.
type csvView struct {
	separator       byte
	fixedSeparator  bool // A plugin-declared separator takes precedence over file preferences.
	manualSeparator bool
	separatorMenu   bui.DropdownSelectState

	ready    *csvSheet
	target   *csvPoint
	find     csvFind
	noHeader bool
	version  uint64
	buffer   *codeed.Buffer
	pending  <-chan *csvSheet
	sheet    *csvSheet
	edit     *csvCellEdit
	dirty    atomic.Bool
}

func defaultCSVSeparator(path string) byte {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv":
		return ','
	case ".tsv":
		return '\t'
	default:
		return 0
	}
}

func newCSVView(path string) *csvView {
	sep := defaultCSVSeparator(path)
	if sep == 0 {
		return nil
	}
	if pref := files.GetNoteViewState(path).CSVSeparator; pref != "" {
		return &csvView{separator: pref[0], manualSeparator: true}
	}
	return &csvView{separator: sep}
}

type csvSheet struct {
	focused          bool
	canSelect        func(csvPoint) bool
	display          map[csvPoint]string // XLSX results only. Source and edit offsets always use rows.
	separator        byte
	quoteSeparators  bool
	reveal           bool
	generation       int
	dragTarget       int
	editHeader       int
	selectedHeader   int // 1-based table column, zero for body cells
	rows             [][]string
	starts           []int // record starts in the normalized source buffer
	columns          []ui.TableColumn
	order            []int
	header, expanded bool
	list             ui.ListState
	selected         ui.Selection[int]
	cursor           int
	sort, applied    ui.SortOrder
	tooLarge         bool
	badLine          int
}

func (s *TabSurface) csvSnapshot() *csvSheet {
	v := s.csv
	// CSV field offsets and Buffer.Edit must use the same LF-normalized bytes.
	buf := s.ensureCodeState().Buffer
	if v.edit != nil {
		return v.sheet
	}
	snap := buf.Snapshot()
	next := v.ready
	v.ready = nil
	if v.buffer != buf || v.version != snap.Version() {
		v.buffer, v.version, v.pending = buf, snap.Version(), nil
		next, v.target = nil, nil
		// Detect once per open or manual reset. Edits and undo must keep
		// using the same separator even when a cell gains punctuation.
		sep := v.separator
		detect := v.sheet == nil && !v.manualSeparator && !v.fixedSeparator && s.book == nil
		parse := func() *csvSheet {
			return parseCSVProjection(snap.Slice(0, snap.Len()), sep, detect)
		}
		switch {
		case int64(snap.Len()) > files.PreviewLimit:
			next = &csvSheet{tooLarge: true}
		case snap.Len() > files.HighlightLimit && s.OnRedraw != nil:
			// Each job owns its channel. A new version drops any stale result.
			done, redraw := make(chan *csvSheet, 1), s.OnRedraw
			v.pending = done
			go func() {
				done <- parse()
				redraw()
			}()
		default:
			next = parse()
		}
	}
	if v.pending != nil {
		select {
		case next = <-v.pending:
			v.pending = nil
		default:
			return nil
		}
	}
	if next != nil {
		if next.separator != 0 {
			v.separator = next.separator
		}
		next.header = len(next.rows) > 1 && !v.noHeader
		// An edit can introduce punctuation that would change the detected
		// format on reopen, especially in a one-column or nonstandard file.
		next.quoteSeparators = s.book == nil && !v.fixedSeparator && !v.manualSeparator &&
			(v.separator != defaultCSVSeparator(s.Path) || len(next.columns) == 2)
		if s.book != nil && (s.Source.ReadOnly || s.book.current().guard != nil) {
			part := s.book.current()
			if guard := part.guard; guard != nil && (guard.NoSelectLocked || guard.NoSelectUnlocked) {
				next.canSelect = part.selectionAllowed
			}
			for i := range next.columns {
				next.columns[i].Fixed = true
			}
		}
		if old := v.sheet; old != nil && len(next.rows) > 0 {
			next.expanded = old.expanded
			if len(next.columns) == len(old.columns) {
				next.list.Columns = old.list.Columns
				if len(next.rows) == len(old.rows) {
					next.sort = old.sort
				}
			}
			next.arrange()
			if v.target != nil {
				next.choose(*v.target)
			} else if row, col, ok := old.activeCell(); ok {
				next.choose(csvPoint{row, col})
			}
		} else if v.target != nil && len(next.rows) > 0 {
			next.arrange()
			next.choose(*v.target)
		}
		v.target = nil
		v.find.sheet = nil
		v.sheet = next
	}
	return v.sheet
}

const (
	csvMaxFields  = 1_000_000
	csvMaxRows    = 250_000
	csvMaxColumns = 256
)

// MyGo virtualizes rows, but creates every column of each visible row.
// Reject an oversized projection as a whole, never show a partial file.
func parseDelimitedSheet(text string, separator byte) *csvSheet {
	base := len(text)
	text = strings.TrimPrefix(text, "\ufeff")
	base -= len(text)
	// An extremely wide record allocates field offsets before Read returns.
	// Bound that allocation even for a file consisting entirely of delimiters.
	if strings.Count(text, string(separator)) >= csvMaxFields {
		return &csvSheet{tooLarge: true}
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = rune(separator)
	r.FieldsPerRecord = -1
	g := &csvSheet{cursor: -1, separator: separator}
	cols, fields := 0, 0
	for {
		offset := r.InputOffset()
		row, err := r.Read()
		// encoding/csv skips blank physical lines between records. Restore
		// them without interpreting newlines inside a quoted field as rows.
		skipped := text[offset:r.InputOffset()]
		for len(skipped) > 0 && (skipped[0] == '\n' || strings.HasPrefix(skipped, "\r\n")) {
			if len(g.rows) >= csvMaxRows {
				return &csvSheet{tooLarge: true}
			}
			g.starts = append(g.starts, base+int(offset))
			n := strings.IndexByte(skipped, '\n') + 1
			offset += int64(n)
			skipped = skipped[n:]
			g.rows = append(g.rows, nil)
			cols = max(cols, 1)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			line := 1
			if e, ok := err.(*csv.ParseError); ok {
				line = e.Line
			}
			return &csvSheet{badLine: line}
		}
		cols = max(cols, len(row))
		fields += len(row)
		if cols > csvMaxColumns || fields > csvMaxFields || len(g.rows) >= csvMaxRows {
			return &csvSheet{tooLarge: true}
		}
		g.starts = append(g.starts, base+int(offset))
		g.rows = append(g.rows, row)
	}
	if len(g.rows) == 0 {
		// A first editable cell for an empty file. Opening it writes nothing.
		g.starts = []int{base}
		g.rows = [][]string{nil}
		cols = 1
	}
	g.columns = append(g.columns, ui.TableColumn{ID: "row", Title: "#", RowHeader: true, Fixed: true, Width: 64, Align: ui.End})
	for col := 0; col < cols; col++ {
		width := float32(72)
		for _, row := range g.rows[:min(len(g.rows), 80)] {
			if col >= len(row) {
				continue
			}
			w := float32(32)
			for _, ch := range row[col] {
				w += theme.FontBody * 0.58
				if ch >= utf8.RuneSelf {
					w += theme.FontBody * 0.45
				}
				if w >= 320 {
					break
				}
			}
			width = max(width, min(w, 320))
		}
		g.columns = append(g.columns, ui.TableColumn{ID: strconv.Itoa(col), Width: width, MinWidth: 56, Sortable: true})
	}
	return g
}

func csvLetter(col int) string {
	name := ""
	for col >= 0 {
		name = string(rune('A'+col%26)) + name
		col = col/26 - 1
	}
	return name
}

func (g *csvSheet) value(row, col int) string {
	if row < 0 || row >= len(g.rows) || col < 0 || col >= len(g.rows[row]) {
		return ""
	}
	return g.rows[row][col]
}

// Keep extreme field lengths out of one-line layout. The expanded value
// and clipboard read the complete field, including embedded newlines.
func csvLine(value string) string {
	if len(value) > 1024 {
		end := 1024
		for !utf8.RuneStart(value[end]) {
			end--
		}
		value = value[:end] + "…"
	}
	return strings.ReplaceAll(strings.ReplaceAll(value, "\r", " "), "\n", " ↵ ")
}

func (g *csvSheet) headerCount() int {
	if g.header {
		return 1
	}
	return 0
}

func (g *csvSheet) arrange() {
	start := g.headerCount()
	if len(g.order) == len(g.rows)-start && g.applied == g.sort {
		return
	}
	g.generation++
	g.dragTarget = -1
	g.applied = g.sort
	g.selected.Clear()
	g.selectedHeader = 0
	g.cursor = -1
	g.list = ui.ListState{Selection: &g.selected, Selected: &g.cursor, CellSelect: true, Sort: &g.sort,
		RowHeight: theme.HeightControl, Columns: g.list.Columns}
	for i := range g.columns[1:] {
		title := csvLetter(i)
		if g.header && strings.TrimSpace(g.value(0, i)) != "" {
			title = csvLine(g.value(0, i))
		}
		g.columns[i+1].Title = title
	}
	g.order = make([]int, len(g.rows)-start)
	for i := range g.order {
		g.order[i] = i + start
	}
	if g.sort.Column == "" {
		return
	}
	col, _ := strconv.Atoi(g.sort.Column)
	// Compare numeric columns numerically. Mixing numeric and text comparisons
	// pair by pair would make the ordering non-transitive.
	numbers := make([]float64, len(g.rows))
	for _, r := range g.order {
		value := g.displayValue(r, col)
		if value == "" {
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			numbers = nil
			break
		}
		numbers[r] = n
	}
	slices.SortStableFunc(g.order, func(a, b int) int {
		left, right := g.displayValue(a, col), g.displayValue(b, col)
		// Missing fields and blank rows stay last in either direction.
		if left == "" || right == "" {
			return strings.Compare(right, left)
		}
		var result int
		if numbers != nil {
			result = cmp.Compare(numbers[a], numbers[b])
		} else {
			result = strings.Compare(left, right)
		}
		if g.sort.Descending {
			return -result
		}
		return result
	})
}

func (g *csvSheet) copy(svc ui.Services) string {
	rows, cols := g.selectedCells()
	if len(rows) == 0 || len(cols) == 0 {
		return ""
	}
	text := g.selectionText(rows, cols)
	worksheetLatestTextClipboard.Store(nil)
	svc.WriteClipboard(text)
	return text
}

// Keep selection order consistent between clipboard and plugins, including
// sorted records and the optional header.
func (g *csvSheet) selectedCells() ([]int, []int) {
	cols := g.selectedCols()
	rows := slices.Sorted(g.selected.All())
	for i, row := range rows {
		rows[i] = g.order[row]
	}
	if g.headerSelected() {
		rows, cols = []int{0}, []int{g.selectedHeader - 1}
	}
	return rows, cols
}

func (g *csvSheet) selectionText(rows, cols []int) string {
	if len(rows) == 0 || len(cols) == 0 {
		return ""
	}
	if len(rows) == 1 && len(cols) == 1 {
		value := g.displayValue(rows[0], cols[0])
		if !strings.ContainsAny(value, "\n\t") {
			return value
		}
	}
	var out strings.Builder
	w := csv.NewWriter(&out)
	w.Comma = '\t'
	record := make([]string, len(cols))
	for _, r := range rows {
		for i, col := range cols {
			record[i] = g.displayValue(r, col)
		}
		if len(record) == 1 && record[0] == "" {
			// A blank last line is otherwise indistinguishable from a
			// terminating newline when pasted into another range.
			w.Flush()
			out.WriteString("\"\"\n")
		} else {
			_ = w.Write(record)
		}
	}
	w.Flush()
	return strings.TrimSuffix(out.String(), "\n")
}

func (s *TabSurface) pasteClipboardCSV(g *csvSheet, svc ui.Services) {
	if s.book != nil && s.pasteFormula(g, svc) {
		return
	}
	s.pasteCSV(g, svc.ReadClipboard())
}

func (s *TabSurface) cutCSV(g *csvSheet, svc ui.Services) {
	if s.book != nil && s.book.current().guard != nil {
		rows, cols := g.selectedCells()
		for _, r := range rows {
			for _, c := range cols {
				if err := s.book.current().canEditCell(csvPoint{r, c}); err != nil {
					s.setSourceSaveStatus(err.Error())
					return
				}
			}
		}
	}
	if s.book != nil {
		if s.cutFormula(g, svc) {
			return
		}
		rows, cols := g.selectedCells()
		if needsClipboardTextEscape(g, rows, cols) {
			s.copyCSV(g, svc)
			if s.book.clipboard == nil || s.book.clipboard.key == "" {
				s.setSourceSaveStatus(theme.Tr("剪贴板无法保留文本类型，原单元格已保留。", "The clipboard cannot preserve the text type. Cells were kept."))
				return
			}
			s.csvAction(g, csvClear, g.point(), true)
			return
		}
	}
	text := g.copy(svc)
	if text == "" {
		return
	}
	if strings.ReplaceAll(svc.ReadClipboard(), "\r\n", "\n") != text {
		if s.OnNotify != nil {
			s.OnNotify(theme.Tr("无法写入剪贴板，选区内容已保留。", "Could not copy to the clipboard. Cells were kept."), "error")
		}
		return
	}
	s.csvAction(g, csvClear, g.point(), true)
}

func (s *TabSurface) renderCSV(c *ui.Context) {
	s.applyPendingSaveResult()
	pal := theme.Ocean()
	g := s.csvSnapshot()
	if g == nil {
		ui.Box(c).Fill().Center().Children(func() { bui.SparkleLoader(c, theme.IconRow, pal.TextSecondary, pal.Accent) })
		return
	}
	if len(g.rows) == 0 {
		msg := theme.Tr("表格内容为空", "Empty table")
		if g.tooLarge {
			msg = theme.Tr("超出表格预览范围，请切换到原文查看完整内容。", "This file exceeds the table preview limits. Switch to Source for the full text.")
		}
		if g.badLine > 0 {
			msg = fmt.Sprintf(theme.Tr("第 %d 行引号格式有误，请切换到原文检查。", "Check the quotes on line %d in Source."), g.badLine)
		}
		ui.Column(c).Fill().Children(func() {
			if s.book == nil && !s.csv.fixedSeparator {
				ui.Row(c).FillWidth().Padding(theme.Space4, theme.Space8).Justify(ui.End).Children(func() {
					s.renderCSVSeparator(c)
				})
			}
			s.renderFilePreviewError(c, msg)
		})
		return
	}
	if g.editHeader > 0 {
		g.header = false
		g.arrange()
		g.choose(csvPoint{0, g.editHeader - 1})
		if e := s.startCSVEdit(g); e != nil {
			e.header = true
		} else {
			g.header = true
		}
		g.editHeader = 0
	}
	g.arrange()
	g.enforceCellSelection()
	s.csvMenus(g, c.Services())
	g.list.CellsStyle = ui.CellsStyle{Cell: pal.SelectionBG, CellText: pal.SelectionFG, Row: pal.Accent.Alpha(0.05), Stripe: pal.Text.Alpha(0.022)}
	g.list.HeaderCell = func(cell ui.Element, col int) {
		cell.Background(pal.Shell).BorderWidth(0, 1, 0, 0).BorderColor(pal.Hairline)
		if col > 0 && g.header {
			if g.headerSelected() && g.selectedHeader == col {
				cell.Background(pal.SelectionBG).Border(1, pal.Accent)
			}
			bui.Tooltip(c, cell, g.columns[col].Title)
		}
	}
	stage := ui.Column(c.Key("csv-sheet:" + s.Path)).Fill().MinWidth(0).Clip().Background(pal.Paper)
	// A switch to an existing tab bypasses the input's usual blur frame.
	grid := s.csv
	stage.OnUnmount(func() {
		if s.csv == grid && grid.edit != nil {
			s.finishCSVEdit()
		}
	})
	stage.Children(func() {
		s.renderCSVTools(c, g)
		if s.csv.sheet != g {
			return // A delimiter change invalidated this projection.
		}
		var activeBounds ui.Rect
		hoverRow := -1
		canDrag := (s.book == nil || s.book.current().guard == nil) && !s.Source.ReadOnly && s.csv.edit == nil && g.sort.Column == ""

		label := theme.Tr("CSV 表格", "CSV table")
		if s.book != nil {
			label = theme.Tr("工作表 ", "Worksheet ") + s.book.active
		} else if g.separator == '\t' {
			label = theme.Tr("TSV 表格", "TSV table")
		}
		table := s.csvGrid(c, g, func(row, col int) {
			rec := g.order[row]
			box := ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).BorderWidth(0, 1, 1, 0).BorderColor(pal.Hairline).IgnoreInput(true)
			if canDrag && rec == g.dragTarget {
				box.Background(pal.Accent.Alpha(0.15))
			}
			if col == 0 {
				if canDrag {
					grip := ui.Box(c).Absolute().Left(theme.Space2).Top(0).Bottom(0).Width(theme.Space20).Center().Cursor(ui.CursorGrab).Drag(csvRowDrag{g, rec})
					grip.Children(func() { icons.Duo(c, icons.Drag, theme.IconInline, grip.Dragging()) })
					bui.Tooltip(c, grip, theme.Tr("拖动调整行顺序", "Drag to move row"))
					_, y, _ := box.PointerPosition()
					if y >= 0 && y < box.LayoutBounds().H {
						hoverRow = rec
					}
				}
				ui.Text(c, strconv.Itoa(rec+1)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
				return
			}
			// The pinned header follows the body scroller. Reveal its column
			// through the first data row without selecting that row.
			active := row == g.cursor && g.list.Cells.Cursor == g.columns[col].ID
			if active {
				activeBounds = box.LayoutBounds()
			}
			if g.reveal && (active || row == 0 && g.selectedHeader == col && g.headerSelected()) {
				if s.book == nil {
					box.ScrollIntoView(ui.ScrollIntoViewOptions{Animation: &bui.SpringTactile})
				} else {
					box.ScrollIntoView()
				}
				g.reveal = false
			}
			if e := s.csv.edit; e != nil && e.row == rec && e.col == col-1 {
				e.render(c)
				s.csv.dirty.Store(e.value != e.original)
				return
			}
			value := csvLine(g.displayValue(rec, col-1))
			text := ui.Text(c, value).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).SingleLine().Ellipsis("…").MinWidth(0)
			if s.book != nil {
				s.book.current().paintCell(g, row, col, value, box, text, &pal)
			}
		}).Label(label)
		if g.enforceCellSelection() {
			c.Invalidate()
		}
		if canDrag {
			old := g.dragTarget
			g.dragTarget = -1
			if drag, over := ui.DragOver[csvRowDrag](table); over && drag.sheet == g && drag.row != hoverRow {
				g.dragTarget = hoverRow
			}
			if drag, ok := ui.Drop[csvRowDrag](table); ok && drag.sheet == g && hoverRow >= 0 {
				s.csvMoveRow(g, drag.row, hoverRow)
			}
			if old != g.dragTarget {
				c.Invalidate()
			}
		}
		g.focused = table.Focused()
		if table.Changed() && len(g.list.Columns.Order) > 0 && !s.Source.ReadOnly {
			if s.book == nil || canDrag {
				s.csvMoveColumns(g)
			} else {
				g.list.Columns.Order = nil
			}
			c.Invalidate()
		}
		// Only a single selected cell accepts typing. Keep the IME candidate
		// window at that cell until the committed text opens the editor.
		if !s.Source.ReadOnly && s.csv.edit == nil && g.singleCell() {
			b := table.LayoutBounds()
			table.TextCaret(ui.Rect{
				X: min(max(0, activeBounds.X-b.X+theme.Space8), max(0, b.W-1)),
				Y: min(max(0, activeBounds.Y-b.Y), max(0, b.H-theme.HeightControl)),
				W: 1, H: theme.HeightControl,
			})
		}
		bui.Probe(table, "csv-grid")
		svc := c.Services()
		table.HandleInput(func(ev ui.InputEvent) bool {
			if filePreviewCopy(ev) {
				s.copyCSV(g, svc)
				return true
			}
			return s.csvTableInput(g, svc, ev)
		})
		if s.focusPending {
			s.focusPending = false
			if s.shortcutsAllowed {
				table.Focus()
			}
		}
		if table.Submitted() {
			if s.Source.ReadOnly {
				g.expanded = !g.expanded
			} else {
				s.startCSVEdit(g)
			}
			c.Invalidate()
		}
		if g.sort != g.applied {
			c.Invalidate()
		}
		bui.Divider(c)
		s.renderCSVBar(c, g, stage.LayoutBounds().W)
		if e := s.csv.edit; e != nil {
			row, col, ok := g.activeCell()
			switch {
			case e.cancel:
				s.csv.clearEdit()
				table.Focus()
				c.Invalidate()
			case e.submit || !ok || row != e.row || col != e.col || g.sort != g.applied || len(g.order) != len(g.rows)-g.headerCount():
				if !s.finishCSVEdit() {
					e.submit = false
					return
				}
				if e.tab != 0 && (s.book == nil || !s.book.current().moveInput(g, e.tab)) {
					g.moveColumn(e.tab)
				}
				if e.refocus || ok && (row != e.row || col != e.col) {
					s.RequestFocus()
				}
				c.Invalidate()
			}
		}
		if len(g.rows) > 1 && (s.csv.edit == nil || !s.csv.edit.header) {
			s.csv.noHeader = !g.header
		}
	})
}

func (s *TabSurface) csvGrid(c *ui.Context, g *csvSheet, cell func(int, int)) ui.Element {
	table := func() ui.Element {
		return ui.Table(c.Key("csv-grid"), &g.list, g.columns, len(g.order), cell).MinHeight(0).Grow(1)
	}
	if s.book != nil || !c.Preferences().ReduceMotion || !s.csv.find.open {
		return table().FillWidth().MinWidth(0)
	}
	// MyGo 0.9's immediate List reveal moves vertically only. Let a
	// horizontal scroller reveal wide matches when motion is disabled.
	var width float32
	for _, col := range g.columns {
		w := col.Width
		if custom, ok := g.list.Columns.Widths[col.ID]; ok {
			w = custom
		}
		width += max(w, col.MinWidth)
	}
	var grid ui.Element
	bui.ScrollHorizontal(c).FillWidth().Grow(1).MinHeight(0).MinWidth(0).Children(func() {
		grid = table().MinWidth(width).FillHeight()
	})
	return grid
}

func (s *TabSurface) renderCSVBar(c *ui.Context, g *csvSheet, width float32) {
	pal := theme.Ocean()
	value, address := "", ""
	editable := !s.Source.ReadOnly
	var hint string
	if row, col, ok := g.activeCell(); ok {
		address = csvLetter(col) + strconv.Itoa(row+1)
		value = g.editValue(row, col)
		if s.book != nil {
			part, p := s.book.current(), csvPoint{row, col}
			if part.hiddenInput(p) || !part.selectionAllowed(p) {
				value = ""
			}
			if part.guard != nil && editable {
				editable = part.formInput(p)
				hint = theme.Tr("已锁定", "Locked")
				if editable {
					hint = theme.Tr("可填写", "Unlocked")
				}
			}
		}
	}
	if e := s.csv.edit; e != nil {
		value = e.value
	}
	ui.Row(c).FillWidth().Height(theme.HeightControl + theme.Space4).Shrink(0).PaddingX(theme.Space10).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		if address != "" {
			ui.Text(c, address).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Accent).Shrink(0)
			bui.VDivider(c, theme.LineSmall)
			ui.Text(c, csvLine(value)).FontSize(theme.FontBody).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if e := s.csv.edit; e != nil {
				if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "csv-cancel", Tooltip: theme.Tr("取消编辑", "Cancel edit")}).KeepFocus().Clicked() {
					e.cancel = true
				}
				if bui.IconButton(c, icons.Check, bui.IconButtonOptions{ID: "csv-commit", Tooltip: theme.Tr("确认修改", "Apply edit")}).KeepFocus().Clicked() {
					e.submit, e.refocus = true, true
				}
				return
			}
			if hint != "" && width >= 430 {
				ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
			}
			if s.book != nil && editable && g.singleCell() {
				s.renderWorksheetList(c, g, g.point())
			}
			if editable && bui.IconButton(c, icons.Pencil, bui.IconButtonOptions{ID: "csv-edit", Tooltip: theme.Tr("编辑单元格", "Edit cell")}).Clicked() {
				s.startCSVEdit(g)
				c.Invalidate()
			}
			glyph, tip := icons.ChevronUp, theme.Tr("展开单元格", "Expand cell")
			if g.expanded {
				glyph, tip = icons.ChevronDown, theme.Tr("收起单元格", "Collapse cell")
			}
			if bui.IconButton(c, glyph, bui.IconButtonOptions{ID: "csv-expand", Tooltip: tip}).Clicked() {
				g.expanded = !g.expanded
				c.Invalidate()
			}
			if bui.IconButton(c, icons.Copy, bui.IconButtonOptions{ID: "csv-copy", Tooltip: theme.Tr("复制选区", "Copy selection")}).Clicked() {
				s.copyCSV(g, c.Services())
			}
		} else {
			ui.Box(c).Grow(1)
		}
		if g.sort.Column != "" {
			if bui.IconButton(c, icons.Refresh, bui.IconButtonOptions{ID: "csv-unsort", Tooltip: theme.Tr("恢复原始顺序", "Restore original order")}).Clicked() {
				g.sort = ui.SortOrder{}
				c.Invalidate()
			}
		}
		if s.book == nil && len(g.rows) > 1 && bui.Checkbox(c, "csv-header", theme.Tr("首行作表头", "First row as header"), &g.header, false) {
			c.Invalidate()
		}
		if width >= 590 && s.book == nil {
			bui.VDivider(c, theme.LineSmall)
			ui.Text(c, fmt.Sprintf(theme.Tr("%d 行  %d 列", "%d rows  %d columns"), len(g.rows), len(g.columns)-1)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
		}
		if s.book != nil && s.Source.ReadOnly {
			ui.Text(c, theme.Tr("工作表只读", "Read-only worksheet")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
		}
	})
	if g.expanded && address != "" {
		bui.Divider(c)
		bui.Scroll(c.Key("csv-value:" + address)).FillWidth().Height(theme.LineBody*5 + theme.Space16).Shrink(0).Children(func() {
			ui.Text(c, value).FillWidth().Padding(theme.Space8, theme.Space12).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).Wrap().Selectable()
		})
	}
}
