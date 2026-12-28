package app

import (
	"fmt"
	"regexp"
	"strings"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type csvTool struct {
	action csvAction
	icon   icons.Icon
	label  string
}

func csvTools() []csvTool {
	return []csvTool{
		{csvAbove, icons.RowInsertAbove, theme.Tr("在上方插入行", "Insert row above")},
		{csvBelow, icons.RowInsertBelow, theme.Tr("在下方插入行", "Insert row below")},
		{csvDeleteRows, icons.RowDelete, theme.Tr("删除选中行", "Delete selected rows")},
		{csvLeft, icons.ColInsertLeft, theme.Tr("在左侧插入列", "Insert column left")},
		{csvRight, icons.ColInsertRight, theme.Tr("在右侧插入列", "Insert column right")},
		{csvDeleteCols, icons.ColDelete, theme.Tr("删除选中列", "Delete selected columns")},
		{csvClear, icons.Eraser, theme.Tr("清空选区", "Clear contents")},
	}
}

func (s *TabSurface) csvMenus(g *csvSheet, svc ui.Services) {
	g.list.CellMenu = func(m *ui.Menu, row, col int) {
		if s.csv.sheet != g || s.csv.edit != nil || row < 0 || row >= len(g.order) {
			return
		}
		p := csvPoint{g.order[row], max(0, col-1)}
		if g.canSelect != nil && !g.canSelect(p) {
			return
		}
		if !g.list.CellSelected(row, col) {
			g.choose(p)
		}
		allowed := !s.Source.ReadOnly && (s.book == nil || s.book.current().formInput(p))
		if allowed && m.Item(theme.Tr("编辑单元格", "Edit cell")).Chosen() {
			g.choose(p)
			s.startCSVEdit(g)
		}
		if m.Item(theme.Tr("复制", "Copy")).Chosen() {
			s.copyCSV(g, svc)
		}
		if s.pluginMenu != nil {
			s.pluginMenu(m)
		}
		if s.Source.ReadOnly {
			return
		}
		if allowed && m.Item(theme.Tr("剪切", "Cut")).Chosen() {
			s.cutCSV(g, svc)
		}
		if allowed && m.Item(theme.Tr("粘贴", "Paste")).Chosen() {
			s.pasteClipboardCSV(g, svc)
		}
		for i, tool := range csvTools() {
			if !s.book.axisToolAllowed(tool.action, p) {
				continue
			}
			if i%3 == 0 {
				m.Separator()
			}
			if m.Item(tool.label).Chosen() {
				s.sheetAction(g, tool.action, p, true, svc)
			}
		}
	}
	if s.Source.ReadOnly {
		return
	}
	g.list.HeaderMenu = func(m *ui.Menu, col int) {
		if col <= 0 || s.csv.sheet != g || s.csv.edit != nil {
			return
		}
		p := csvPoint{g.headerCount(), col - 1}
		if m.Item(theme.Tr("选择整列", "Select column")).Chosen() {
			g.choose(p)
			for i := range g.order {
				g.selected.Add(i)
			}
			s.RequestFocus()
		}

		if g.header && m.Item(theme.Tr("编辑表头", "Edit header")).Chosen() {
			// HeaderMenu runs inside Table's own layout pass. Rebuilding its
			// ListState there invalidates the columns the table is walking.
			g.editHeader = col
			svc.Invalidate()
		}
		m.Separator()
		for _, tool := range csvTools()[3:6] {
			if s.book.axisToolAllowed(tool.action, p) && m.Item(tool.label).Chosen() {
				s.sheetAction(g, tool.action, p, false, svc)
			}
		}
	}
}

func (s *TabSurface) renderCSVTools(c *ui.Context, g *csvSheet) {
	pal := theme.Ocean()
	f := &s.csv.find
	tools := ui.Row(c).FillWidth().Shrink(0).Height(theme.HeightControl + theme.Space4).PaddingX(theme.Space8).Gap(theme.Space4).AlignItems(ui.Center)
	tools.Children(func() {
		canEdit := !s.Source.ReadOnly
		if b := s.book; b != nil {
			width := tools.LayoutBounds().W
			canEdit = canEdit && !b.adding && !b.renaming && !b.deleting && width >= 640
			if canEdit {
				width -= 7*(theme.HeightCompact+theme.Space4) + theme.Space24
			}
			s.renderWorksheetTabs(c, width)
			if canEdit {
				bui.VDivider(c, theme.LineSmall)
			}
		}
		if canEdit {
			bui.ScrollHorizontal(c).MinWidth(0).Shrink(1).FillHeight().Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				for i, tool := range csvTools() {
					if i > 0 && i%3 == 0 {
						bui.VDivider(c, theme.LineSmall)
					}
					needsSelection := s.book != nil || tool.action == csvDeleteRows || tool.action == csvDeleteCols || tool.action == csvClear
					disabled := s.csv.edit != nil || !s.book.axisToolAllowed(tool.action, g.point()) || g.headerSelected() || g.selected.Len() == 0 && needsSelection
					if bui.IconButton(c, tool.icon, bui.IconButtonOptions{ID: "csv-" + string(tool.action), Tooltip: tool.label, Disabled: disabled, Size: theme.HeightCompact}).KeepFocus().Clicked() {
						s.sheetAction(g, tool.action, g.point(), true, c.Services())
						c.Invalidate()
					}
				}
			})
		}
		ui.Box(c).Grow(1)
		if s.book == nil && !s.csv.fixedSeparator {
			if tools.LayoutBounds().W >= 520 {
				ui.Text(c, theme.Tr("分隔符", "Delimiter")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
			}
			s.renderCSVSeparator(c)
		}
		if bui.IconButton(c, icons.FindSearch, bui.IconButtonOptions{ID: "csv-find", Tooltip: theme.Tr("查找单元格", "Find cells"), Active: f.open}).Clicked() {
			if f.open {
				f.open = false
				s.RequestFocus()
			} else {
				s.OpenFind(false)
			}
			c.Invalidate()
		}
	})
	bui.Divider(c)
	if !f.open {
		return
	}
	ui.Row(c).FillWidth().Shrink(0).Padding(theme.Space4, theme.Space8).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
		frame, in := bui.TextInput(c, &f.query, bui.TextInputOptions{ID: "csv-query", Label: theme.Tr("查找单元格", "Find cells"), Placeholder: theme.Tr("查找单元格", "Find cells")})
		frame.Grow(1).MinWidth(0)
		if f.focus {
			in.Focus().SetTextSelection(0, len([]rune(f.query)))
			f.focus = false
		}
		in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				f.open = false
				s.RequestFocus()
			case ui.KeyEnter:
				f.step = 1
				if k.Mods == ui.Shift {
					f.step = -1
				}
			default:
				return false
			}
			return true
		}))
		if s.csv.edit == nil {
			f.scan(g)
		}
		if f.query != "" {
			ui.Text(c, fmt.Sprintf("%d / %d", f.index+1, len(f.matches))).TextColor(pal.TextSecondary).FontSize(theme.FontSmall).SingleLine()
		}
		for _, step := range []int{-1, 1} {
			glyph, tip := icons.ChevronUp, theme.Tr("上一个", "Previous")
			if step > 0 {
				glyph, tip = icons.ChevronDown, theme.Tr("下一个", "Next")
			}
			if bui.IconButton(c, glyph, bui.IconButtonOptions{ID: fmt.Sprintf("csv-find-%d", step), Tooltip: tip, Disabled: len(f.matches) == 0}).KeepFocus().Clicked() {
				f.step = step
			}
		}
		if !s.Source.ReadOnly && bui.ActionButton(c, "csv-replace-toggle", theme.Tr("替换", "Replace"), nil, bui.ButtonGhost, false).Clicked() {
			f.replace = !f.replace
			// Only calculated values change the match set in replace mode.
			if g.display != nil {
				f.sheet = nil
				f.scan(g)
			}
		}
		if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "csv-find-close", Tooltip: theme.Tr("关闭查找", "Close find")}).Clicked() {
			f.open = false
			s.RequestFocus()
			c.Invalidate()
		}
		if f.step != 0 {
			if n := len(f.matches); n > 0 {
				f.index = (f.index + f.step + n) % n
				g.choose(f.matches[f.index])
			}
			f.step = 0
		}
	})
	if f.replace && !s.Source.ReadOnly {
		ui.Row(c).FillWidth().Padding(theme.Space4, theme.Space8).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
			frame, in := bui.TextInput(c, &f.value, bui.TextInputOptions{ID: "csv-replacement", Label: theme.Tr("替换为", "Replace with"), Placeholder: theme.Tr("替换为", "Replace with")})
			frame.Grow(1).MinWidth(0)
			disabled := len(f.matches) == 0 || s.csv.edit != nil
			if bui.ActionButton(c, "csv-replace-one", theme.Tr("替换当前", "Replace current"), nil, bui.ButtonSecondary, disabled).Clicked() || in.Submitted() && !disabled {
				s.replaceCSV(g, false)
			}
			if bui.ActionButton(c, "csv-replace-all", theme.Tr("全部替换", "Replace all"), nil, bui.ButtonSecondary, disabled).Clicked() {
				s.replaceCSV(g, true)
			}
		})
	}
	bui.Divider(c)
}

type csvFind struct {
	open, replace, focus  bool
	query, value, scanned string
	sheet                 *csvSheet
	generation            int
	pattern               *regexp.Regexp
	matches               []csvPoint
	index, step           int
}

func (f *csvFind) scan(g *csvSheet) {
	if f.sheet == g && f.scanned == f.query && f.generation == g.generation {
		return
	}
	// A replacement or a mode switch invalidates the scan. The selected
	// source cell can still identify the next hit even after a re-sort.
	row, col, selected := g.activeCell()
	keep := selected && f.scanned == f.query
	f.sheet, f.scanned, f.generation = g, f.query, g.generation
	f.index, f.matches = -1, f.matches[:0]
	if f.query == "" {
		return
	}
	var err error
	f.pattern, err = regexp.Compile("(?i)" + regexp.QuoteMeta(f.query))
	if err != nil {
		return
	}
	// Spill results may extend beyond the last input on a sparse row.
	var ends map[int]int
	if !f.replace && len(g.display) > 0 {
		ends = make(map[int]int)
		for p := range g.display {
			if p.row < len(g.rows) && p.col >= len(g.rows[p.row]) {
				ends[p.row] = max(ends[p.row], p.col+1)
			}
		}
	}
	scanRow := func(i int) {
		for j := 0; j < max(len(g.rows[i]), ends[i]); j++ {
			if g.canSelect != nil && !g.canSelect(csvPoint{i, j}) {
				continue
			}
			value := g.value(i, j)
			if g.display != nil {
				value = strings.TrimPrefix(value, "'")
			}
			// A calculated result can be found but must not be replaced as literal text.
			if f.pattern.MatchString(value) || !f.replace && g.display != nil && f.pattern.MatchString(g.displayValue(i, j)) {
				if keep && i == row && j == col {
					f.index = len(f.matches)
				}
				f.matches = append(f.matches, csvPoint{i, j})
			}
		}
	}
	if g.header {
		scanRow(0)
	}
	for _, i := range g.order {
		scanRow(i)
	}
	if len(f.matches) > 0 {
		f.index = max(0, f.index)
		g.choose(f.matches[f.index])
	}
}

func (s *TabSurface) replaceCSV(g *csvSheet, all bool) {
	f := &s.csv.find
	if f.sheet != g || f.index < 0 || f.index >= len(f.matches) {
		return
	}
	p := f.matches[f.index]
	hits := f.matches
	if !all {
		hits = []csvPoint{p}
		// Use the next hit in the original display order. In particular, a
		// replacement may itself contain the query and match again.
		p = f.matches[(f.index+1)%len(f.matches)]
	}
	err := s.changeCSV(g, p, false, func(lines []string) []string {
		last, budget := -1, int(files.PreviewLimit)
		var fields []string
		for _, hit := range hits {
			if last != hit.row {
				if last >= 0 {
					lines[last] = strings.Join(fields, string(g.separator))
				}
				last = hit.row
				fields = g.tokens(lines[last])
			}
			value := fields[hit.col]
			quoted := strings.HasPrefix(value, "\"")
			if quoted {
				value = strings.ReplaceAll(value[1:len(value)-1], `""`, `"`)
			}
			// The spreadsheet's quote escape is not part of the
			// visible text. A Find/Replace must not strip it and
			// accidentally promote a literal into a formula.
			literal := s.book != nil && strings.HasPrefix(value, "'")
			if literal {
				value = value[1:]
			}
			var b strings.Builder
			for {
				loc := f.pattern.FindStringIndex(value)
				if loc == nil {
					break
				}
				budget -= len(f.value) + loc[0]
				if budget < 0 {
					s.csvLimit()
					return nil
				}
				b.WriteString(value[:loc[0]])
				b.WriteString(f.value)
				value = value[loc[1]:]
			}
			b.WriteString(value)
			replaced := b.String()
			if literal && replaced != "" {
				replaced = "'" + replaced
			}
			fields[hit.col] = g.encodeField(replaced, quoted)
		}
		lines[last] = strings.Join(fields, string(g.separator))
		return lines
	})
	if err == nil && !all && s.csv.ready == nil {
		// Replacing text by itself leaves the projection intact.
		f.sheet = nil
	}
}

type csvRowDrag struct {
	sheet *csvSheet
	row   int
}

// Table menus run while the grid is laying out. Replacing its workbook
// inside the callback would discard the ListState still in use.
type worksheetAxis struct {
	op       string
	at, from int
}

func (s *TabSurface) sheetAction(g *csvSheet, action csvAction, p csvPoint, selection bool, svc ui.Services) {
	if s.book == nil || action == csvClear {
		s.csvAction(g, action, p, selection)
		return
	}
	if !s.book.axisToolAllowed(action, p) || s.Source.ReadOnly || s.csv.sheet != g || s.csv.edit != nil || s.book.axis != nil || s.csv.version != s.csv.buffer.Version() {
		return
	}
	if selection && (action == csvDeleteRows && len(g.selectedRows()) > 1 || action == csvDeleteCols && len(g.selectedCols()) > 1) {
		s.setSourceSaveStatus(theme.Tr("请每次删除一行或一列。", "Select one row or column to delete."))
		return
	}
	switch action {
	case csvAbove:
		s.book.axis = &worksheetAxis{op: "insert_row", at: p.row + 1}
	case csvBelow:
		s.book.axis = &worksheetAxis{op: "insert_row", at: p.row + 2}
	case csvDeleteRows:
		s.book.axis = &worksheetAxis{op: "delete_row", at: p.row + 1}
	case csvLeft:
		s.book.axis = &worksheetAxis{op: "insert_column", at: p.col + 1}
	case csvRight:
		s.book.axis = &worksheetAxis{op: "insert_column", at: p.col + 2}
	case csvDeleteCols:
		s.book.axis = &worksheetAxis{op: "delete_column", at: p.col + 1}
	}
	svc.Invalidate()
}
