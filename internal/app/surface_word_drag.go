package app

import (
	"errors"
	"slices"
	"strconv"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type wordBlockDrag struct {
	doc *wordDocument
	row int
}

func wordNext(n *office.Node) *office.Node {
	if parent := n.Parent(); parent != nil {
		i := slices.Index(parent.Children, n)
		if i >= 0 && i+1 < len(parent.Children) {
			return parent.Children[i+1]
		}
	}
	return nil
}

func (w *wordDocument) blockGrip(c *ui.Context, s *TabSurface, sheet ui.Element, page *wordPage, part wordPiece) {
	row := &w.rows[part.row]
	if part.offset > 0 || (row.para == nil && !row.first) || row.block.Parent() != w.body || row.block.Child("pPr").Child("sectPr") != nil {
		return
	}
	if s.office.pkg.ComplexFieldCrossing(row.block) || row.para != nil && !s.office.pkg.Editable(row.para) {
		return
	}
	size := min(part.height, theme.Space24)
	tip := theme.Tr("拖动段落", "Move paragraph")
	if row.first {
		tip = theme.Tr("拖动表格", "Move table")
	}
	grip := ui.Box(c.Key("word-grip-"+strconv.Itoa(part.row))).Absolute().Left(max(0, part.column.left-size-theme.Space4)).Top(part.top).Size(size, size).Center().ZIndex(3).
		Label(tip).Cursor(ui.CursorGrab).Drag(wordBlockDrag{w, part.row})
	selected := false
	if k, ok := w.anchor[s.office.selected]; ok {
		selected = w.rows[k].block == row.block
	}
	if !selected && !grip.Hovered() && !grip.Dragging() {
		if !sheet.Hovered() {
			return
		}
		x, y, ok := sheet.PointerPosition()
		if !ok || y < part.top || y >= part.top+part.height || x < part.column.left-size-theme.Space4 || x > part.column.left+part.column.width {
			return
		}
	}
	grip.Children(func() { icons.Duo(c, icons.Drag, theme.IconInline, grip.Dragging()) })
	bui.Tooltip(c, grip, tip)
}

func (w *wordDocument) drop(c *ui.Context, s *TabSurface, sheet ui.Element, page *wordPage, viewport ui.Rect) {
	drag, dropped := ui.Drop[wordBlockDrag](sheet)
	if !dropped {
		var over bool
		drag, over = ui.DragOver[wordBlockDrag](sheet)
		if !over {
			return
		}
	}
	if drag.doc != w {
		return
	}
	src := &w.rows[drag.row]
	x, y, _ := sheet.PointerPosition()
	if !dropped {
		// A page can be much taller than its viewport. Reveal a point just
		// beyond the edge instead of jumping by an entire page.
		local := sheet.LayoutBounds().Y + y - viewport.Y
		edge := min(theme.Space24, viewport.H/5)
		step := float32(0)
		if local < edge {
			step = -1
		} else if local > viewport.H-edge {
			step = 1
		}
		if step != 0 {
			ui.Box(c).Absolute().Left(page.left).Top(y+step*(edge+theme.Space8)).Size(1, 1).IgnoreInput(true).ScrollIntoView()
			c.AnimationFrame()
		}
	}
	var before *office.Node
	var line float32
	var col wordColumn
	distance := float32(1e9)
	for _, p := range page.pieces {
		if w.rows[p.row].block.Parent() != w.body || p.repeated {
			continue
		}
		dx := max(0, p.column.left-x, x-p.column.left-p.column.width)
		dy := max(0, p.top-y, y-p.top-p.height)
		if d := dx*dx + dy*dy; d < distance {
			distance, col = d, p.column
		}
	}
	found := false
	// A table moves as one block. Never promise an insertion point
	// between two rows of a different table.
	for i := 0; i < len(page.pieces); {
		part := page.pieces[i]
		block := w.rows[part.row].block
		i++
		if part.repeated || part.column != col {
			continue
		}
		for i < len(page.pieces) && page.pieces[i].column == col && w.rows[page.pieces[i].row].block == block {
			part.height = max(part.height, page.pieces[i].top+page.pieces[i].height-part.top)
			i++
		}
		if block.Parent() != w.body {
			continue
		}
		found = true
		// A continuation, or a break carried by the destination itself,
		// has no editable gap at its top on this sheet.
		row := &w.rows[part.row]
		if part.offset == 0 && part.start == 0 && !row.breakBefore && (row.para != nil || row.first) && y < part.top+part.height/2 {
			before, line = block, part.top
			break
		}
		before, line = wordNext(block), part.top+part.height
	}
	if !found || src.block == before || before == wordNext(src.block) ||
		s.office.pkg.ComplexFieldBefore(before) || before == nil && s.office.pkg.ComplexFieldAfter(w.body) {
		return
	}
	if dropped {
		p := src.para
		if p == nil {
			p = src.block.Find("p")
		}
		s.office.selected = p
		s.queueOfficeLayout(func(e *office.Editor) {
			if wordCrossesRange(src.block) || s.office.pkg.ComplexFieldCrossing(src.block) {
				e.Fail(errors.New(theme.Tr("此处有跨段书签、批注或域，无法单独移动。", "This block belongs to a bookmark, comment or field spanning multiple blocks.")))
				return
			}
			e.Move(src.block, w.body, before)
		}, func(doc officeContent) {
			doc.reveal(s.office.selected)
		})
		c.Invalidate()
		return
	}
	ui.Box(c).Absolute().Left(col.left).Top(line).Size(col.width, theme.Space2).Background(theme.Ocean().Accent).ZIndex(4).IgnoreInput(true)
}

// Paired markers contained wholly in a moved paragraph or table travel
// together. Never detach one endpoint from the rest of its range.
func wordCrossesRange(block *office.Node) bool {
	for _, kind := range []string{"bookmark", "commentRange", "perm", "moveFromRange", "moveToRange", "customXmlInsRange", "customXmlDelRange"} {
		start, end := block.Descendants(kind+"Start"), block.Descendants(kind+"End")
		if len(start) != len(end) {
			return true
		}
		if len(start) == 0 {
			continue
		}
		balance := make(map[string]int)
		for _, n := range start {
			balance[n.Attr("id")]++
		}
		for _, n := range end {
			balance[n.Attr("id")]--
		}
		for _, v := range balance {
			if v != 0 {
				return true
			}
		}
	}
	depth := 0
	for _, n := range block.Descendants("fldChar") {
		switch n.Attr("fldCharType") {
		case "begin":
			depth++
		case "end":
			depth--
		case "separate":
			if depth == 0 {
				return true
			}
		}
		if depth < 0 {
			return true
		}
	}
	return depth != 0
}

func (w *wordDocument) tableHandles(c *ui.Context, s *TabSurface, page *wordPage, part wordPiece) {
	row := &w.rows[part.row]
	table := row.block
	if table.Parent() != w.body || len(row.cells) < 2 || s.office.pkg.ComplexFieldCrossing(table) {
		return
	}
	height := part.height
	for _, candidate := range page.pieces {
		if candidate.row > part.row && candidate.column == part.column && w.rows[candidate.row].block == table {
			height += candidate.height
		}
	}
	x, width := row.tableBounds(part.area.paper(page.wordPaper))
	x += part.area.left
	w.gridHandles(c, s, row, ui.Rect{X: x, Y: part.top, W: width, H: height})
}

func (w *wordDocument) gridHandles(c *ui.Context, s *TabSurface, row *wordRow, frame ui.Rect) {
	table := row.block
	if s.office.pkg.ComplexFieldCrossing(table) {
		return
	}
	x, width := frame.X, frame.W
	grid := table.Child("tblGrid").All("gridCol")
	if len(grid) != len(row.cells) {
		return
	}
	// A seam resizes the two adjacent columns. Do not synthesize or split
	// a grid across merged cells or omitted grid columns.
	for _, cell := range row.cells {
		if wordInt(cell.node.Child("tcPr").Child("gridSpan"), "val") > 1 {
			return
		}
	}
	for i := 1; i < len(row.cells); i++ {
		a, b := row.cells[i-1].width*width, row.cells[i].width*width
		x += a
		if min(a, b) <= theme.Space16 {
			continue
		}
		el := ui.Box(c).Absolute().Top(frame.Y).Left(x-theme.ResizeHitWidth/2).Size(theme.ResizeHitWidth, frame.H).ZIndex(2).
			Label(theme.Tr("调整列宽", "Resize column")).Cursor(ui.CursorResizeColumn).KeepFocus()
		dx, _, commit := w.drag.update(c, el, w.pointer)
		dx = max(theme.Space16-a, min(dx, b-theme.Space16))
		if el.Hovered() || el.Pressed() {
			ui.Box(c).Absolute().Left(x+dx).Top(frame.Y).Size(theme.Space2, frame.H).Background(theme.Ocean().Accent).ZIndex(3).IgnoreInput(true)
		}
		if commit && dx != 0 {
			widths := make([]int, len(grid))
			for j, n := range grid {
				widths[j] = max(1, wordInt(n, "w"))
			}
			total := widths[i-1] + widths[i]
			widths[i-1] = max(1, min(total-1, int(float32(total)*(a+dx)/(a+b)+.5)))
			widths[i] = total - widths[i-1]
			s.queueOfficeLayout(func(e *office.Editor) { wordGrid(e, table, grid, widths) }, nil)
		}
	}
}

func wordGrid(e *office.Editor, table *office.Node, grid []*office.Node, widths []int) {
	props := e.Ensure(table, "w:tblPr", "tblGrid", "tr")
	e.SetAttr(e.Ensure(props, "w:tblLayout", "tblCellMar", "tblLook", "tblCaption", "tblDescription", "tblPrChange"), "w:type", "fixed")
	for i, col := range grid {
		e.SetAttr(col, "w:w", strconv.Itoa(widths[i]))
	}
	for _, row := range table.All("tr") {
		col := max(0, wordInt(row.Child("trPr").Child("gridBefore"), "val"))
		for _, cell := range row.All("tc") {
			if col >= len(grid) {
				break
			}
			props := e.Ensure(cell, "w:tcPr", "p", "tbl")
			end := min(len(grid), col+max(1, wordInt(props.Child("gridSpan"), "val")))
			total := 0
			for ; col < end; col++ {
				total += widths[col]
			}
			size := e.Ensure(props, "w:tcW", "gridSpan", "hMerge", "vMerge", "tcBorders", "shd", "noWrap", "tcMar", "textDirection", "tcFitText", "vAlign")
			e.SetAttr(size, "w:type", "dxa")
			e.SetAttr(size, "w:w", strconv.Itoa(total))
		}
	}
}
