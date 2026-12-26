package app

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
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
	source, noHeader bool
	version          uint64
	buffer           *codeed.Buffer
	pending          <-chan *csvSheet
	sheet            *csvSheet
}

type csvSheet struct {
	rows             [][]string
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
	var buf *codeed.Buffer
	var version uint64
	text := s.Source.Text
	size := len(text)
	if s.code != nil {
		buf = s.code.Buffer
		version, size = buf.Version(), buf.Len()
	}
	if v.buffer != buf || v.version != version || v.sheet == nil && v.pending == nil {
		v.buffer, v.version, v.pending = buf, version, nil
		v.sheet = nil
		if int64(size) > files.PreviewLimit {
			v.sheet = &csvSheet{tooLarge: true}
		} else {
			var snap codeed.Snapshot
			if buf != nil {
				snap = buf.Snapshot()
			}
			parse := func() *csvSheet {
				if buf != nil {
					text = snap.Slice(0, snap.Len())
				}
				return parseCSVSheet(text)
			}
			if redraw := s.OnRedraw; size > files.HighlightLimit && redraw != nil {
				// Each job owns its channel. A newer buffer cannot consume a stale result.
				done := make(chan *csvSheet, 1)
				v.pending = done
				go func() { done <- parse(); redraw() }()
			} else {
				v.sheet = parse()
			}
		}
	}
	if v.pending != nil {
		select {
		case v.sheet = <-v.pending:
			v.pending = nil
		default:
			return nil
		}
	}
	v.sheet.header = len(v.sheet.rows) > 1 && !v.noHeader
	return v.sheet
}

// MyGo virtualizes rows, but creates every column of each visible row.
// Reject an oversized projection as a whole, never show a partial file.
func parseCSVSheet(text string) *csvSheet {
	text = strings.TrimPrefix(text, "\ufeff")
	// An extremely wide record allocates field offsets before Read returns.
	// Bound that allocation even for a file consisting entirely of commas.
	const maxFields = 1_000_000
	const maxRows = 250_000
	if strings.Count(text, ",") >= maxFields {
		return &csvSheet{tooLarge: true}
	}
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	g := &csvSheet{cursor: -1}
	cols, fields := 0, 0
	for {
		offset := r.InputOffset()
		row, err := r.Read()
		// encoding/csv skips blank physical lines between records. Restore
		// them without interpreting newlines inside a quoted field as rows.
		skipped := text[offset:r.InputOffset()]
		for len(skipped) > 0 && (skipped[0] == '\n' || strings.HasPrefix(skipped, "\r\n")) {
			if len(g.rows) >= maxRows {
				return &csvSheet{tooLarge: true}
			}
			skipped = skipped[strings.IndexByte(skipped, '\n')+1:]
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
		if cols > 256 || fields > maxFields || len(g.rows) >= maxRows {
			return &csvSheet{tooLarge: true}
		}
		g.rows = append(g.rows, row)
	}
	if len(g.rows) == 0 {
		return g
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

func (g *csvSheet) arrange() {
	start := 0
	if g.header {
		start = 1
	}
	if len(g.order) == len(g.rows)-start && g.applied == g.sort {
		return
	}
	g.applied = g.sort
	g.selected.Clear()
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
		value := g.value(r, col)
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
		left, right := g.value(a, col), g.value(b, col)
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

func (g *csvSheet) copy(svc ui.Services) {
	ids := g.list.SelectedColumns()
	rows := slices.Sorted(g.selected.All())
	if len(rows) == 0 || len(ids) == 0 {
		return
	}
	cols := make([]int, len(ids))
	for i, id := range ids {
		cols[i], _ = strconv.Atoi(id)
	}
	if len(rows) == 1 && len(cols) == 1 {
		svc.WriteClipboard(g.value(g.order[rows[0]], cols[0]))
		return
	}
	var out strings.Builder
	w := csv.NewWriter(&out)
	w.Comma = '\t'
	record := make([]string, len(cols))
	for _, r := range rows {
		for i, col := range cols {
			record[i] = g.value(g.order[r], col)
		}
		_ = w.Write(record)
	}
	w.Flush()
	svc.WriteClipboard(strings.TrimSuffix(out.String(), "\n"))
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
		msg := theme.Tr("CSV 内容为空", "Empty CSV")
		if g.tooLarge {
			msg = theme.Tr("超出表格预览范围，请切换到原文查看完整内容。", "This file exceeds the table preview limits. Switch to Source for the full text.")
		}
		if g.badLine > 0 {
			msg = fmt.Sprintf(theme.Tr("第 %d 行引号格式有误，请切换到原文检查。", "Check the quotes on line %d in Source."), g.badLine)
		}
		bui.EmptyStage(c, pal.Paper, theme.EmptyActionWidth, func() { bui.EmptyLead(c, msg) })
		return
	}
	g.arrange()
	g.list.CellsStyle = ui.CellsStyle{Cell: pal.SelectionBG, CellText: pal.SelectionFG, Row: pal.Accent.Alpha(0.05), Stripe: pal.Text.Alpha(0.022)}
	g.list.HeaderCell = func(cell ui.Element, col int) {
		cell.Background(pal.Shell).BorderWidth(0, 1, 0, 0).BorderColor(pal.Hairline)
		if col > 0 && g.header {
			bui.Tooltip(c, cell, g.columns[col].Title)
		}
	}
	stage := ui.Column(c.Key("csv-sheet:" + s.Path)).Fill().MinWidth(0).Clip().Background(pal.Paper)
	stage.Children(func() {
		table := ui.Table(c.Key("csv-grid"), &g.list, g.columns, len(g.order), func(row, col int) {
			rec := g.order[row]
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).BorderWidth(0, 1, 1, 0).BorderColor(pal.Hairline).IgnoreInput(true)
			if col == 0 {
				ui.Text(c, strconv.Itoa(rec+1)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
				return
			}
			ui.Text(c, csvLine(g.value(rec, col-1))).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).SingleLine().Ellipsis("…").MinWidth(0)
		}).FillWidth().Grow(1).MinHeight(0).MinWidth(0).Label(theme.Tr("CSV 表格", "CSV table"))
		bui.Probe(table, "csv-grid")
		svc := c.Services()
		table.HandleInput(func(ev ui.InputEvent) bool {
			copyKey := ev.Mods == ui.Cmd && ev.Key == ui.KeyC || ev.Mods == ui.Ctrl && ev.Key == ui.KeyInsert
			if ev.Kind == ui.InputCommand && ev.Text == "copy" || ev.Kind == ui.InputKeyDown && copyKey {
				g.copy(svc)
				return true
			}
			return false
		})
		if s.focusPending {
			s.focusPending = false
			if s.shortcutsAllowed {
				table.Focus()
			}
		}
		if table.Submitted() {
			g.expanded = !g.expanded
			c.Invalidate()
		}
		if g.sort != g.applied {
			c.Invalidate()
		}
		bui.Divider(c)
		g.renderBar(c, stage.LayoutBounds().W)
		if len(g.rows) > 1 {
			s.csv.noHeader = !g.header
		}
	})
}

func (g *csvSheet) renderBar(c *ui.Context, width float32) {
	pal := theme.Ocean()
	value, address := "", ""
	if col, err := strconv.Atoi(g.list.Cells.Cursor); err == nil && g.cursor >= 0 && g.cursor < len(g.order) && g.selected.Has(g.cursor) {
		row := g.order[g.cursor]
		address = csvLetter(col) + strconv.Itoa(row+1)
		value = g.value(row, col)
	}
	ui.Row(c).FillWidth().Height(theme.HeightControl + theme.Space4).Shrink(0).PaddingX(theme.Space10).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		if address != "" {
			ui.Text(c, address).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Accent).Shrink(0)
			bui.VDivider(c, theme.LineSmall)
			ui.Text(c, csvLine(value)).FontSize(theme.FontBody).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			glyph, tip := icons.ChevronUp, theme.Tr("展开单元格", "Expand cell")
			if g.expanded {
				glyph, tip = icons.ChevronDown, theme.Tr("收起单元格", "Collapse cell")
			}
			if bui.IconButton(c, glyph, bui.IconButtonOptions{ID: "csv-expand", Tooltip: tip}).Clicked() {
				g.expanded = !g.expanded
				c.Invalidate()
			}
			if bui.IconButton(c, icons.Copy, bui.IconButtonOptions{ID: "csv-copy", Tooltip: theme.Tr("复制选区", "Copy selection")}).Clicked() {
				g.copy(c.Services())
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
		if len(g.rows) > 1 && bui.Checkbox(c, "csv-header", theme.Tr("首行作表头", "First row as header"), &g.header, false) {
			c.Invalidate()
		}
		if width >= 590 {
			bui.VDivider(c, theme.LineSmall)
			ui.Text(c, fmt.Sprintf(theme.Tr("%d 行  %d 列", "%d rows  %d columns"), len(g.rows), len(g.columns)-1)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
		}
	})
	if g.expanded && address != "" {
		bui.Divider(c)
		bui.Scroll(c.Key("csv-value:" + address)).FillWidth().Height(theme.LineBody*5 + theme.Space16).Shrink(0).Children(func() {
			ui.Text(c, value).FillWidth().Padding(theme.Space8, theme.Space12).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).Wrap().Selectable()
		})
	}
}
