package app

import (
	"slices"
	"strconv"

	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// Office measurements are twips, at 1,440 to the inch. Keep the physical
// paper, page margins, drawing extents and font sizes on the same scale.
type wordPaper struct {
	width, height, left, top, right, bottom, scale float32
}

func (p wordPaper) bodyWidth() float32  { return p.width - p.left - p.right }
func (p wordPaper) bodyHeight() float32 { return p.height - p.top - p.bottom }

func wordPaperFor(section *office.Node, available, zoom float32) wordPaper {
	size, margin := section.Child("pgSz"), section.Child("pgMar")
	dimension := func(key string, fallback int) float32 {
		v := wordInt(size, key)
		if v <= 0 {
			v = fallback
		}
		return float32(min(max(v, 2880), 31680)) / 15
	}
	width, height := dimension("w", 12240), dimension("h", 15840)
	if size.Attr("orient") == "landscape" && width < height {
		width, height = height, width
	}
	scale := min(zoom, max(1, available)/width)
	p := wordPaper{width: width * scale, height: height * scale, scale: scale}
	inset := func(key string, maxSide float32) float32 {
		n := 1440
		if margin.Attr(key) != "" {
			n = wordInt(margin, key)
		}
		return min(maxSide*.35, max(0, float32(n))*scale/15)
	}
	p.left, p.right, p.top, p.bottom = inset("left", p.width), inset("right", p.width), inset("top", p.height), inset("bottom", p.height)
	gutter := min(p.width*.2, max(0, float32(wordInt(margin, "gutter")))*scale/15)
	if wordOn(section.Child("rtlGutter")) {
		p.right += gutter
	} else {
		p.left += gutter
	}
	return p
}

type wordPage struct {
	wordPaper
	placements []wordPlacement
	pieces     []wordPiece
	rules      []ui.Rect
	folio      wordFolio
	section    *office.Node
}

type wordPiece struct {
	row                 int
	top, offset, height float32
	column, area        wordColumn
	anchorY             float32
	start               int
	cells               []wordSlice
	repeated            bool
}

type wordBox struct {
	ui.Rect
	node *office.Node
	text wordParagraph
	cell int
}

type wordLineKey struct {
	row, start   int
	width, scale float32
	folio        wordFolio
}

type wordLine struct {
	height float32
	boxes  []wordBox
}

func (w *wordDocument) invalidate() { w.pages = nil; w.cache = nil }

func (w *wordDocument) restore(previous officeContent) {
	if prev, ok := previous.(*wordDocument); ok {
		w.list = prev.list
		w.editPage = prev.editPage
	}
}

// Keep the same table geometry for shaping, painting and column grips.
// A percentage is stored in fiftieths of a percent, dxa in twips.
func (row *wordRow) tableBounds(paper wordPaper) (x, width float32) {
	props := row.block.Child("tblPr")
	size := props.Child("tblW")
	available := paper.bodyWidth()
	width = row.gridWidth * paper.scale
	switch size.Attr("type") {
	case "pct":
		width = float32(wordInt(size, "w")) * available / 5000
	case "dxa":
		width = float32(wordInt(size, "w")) * paper.scale / 15
	}
	if width <= 0 || width > available {
		width = available
	}
	switch wordVal(props, "jc") {
	case "center":
		x = (available - width) / 2
	case "end", "right":
		x = available - width
	default:
		x = min(available-width, max(0, float32(wordInt(props.Child("tblInd"), "w"))*paper.scale/15))
	}
	return x, width
}

func (w *wordDocument) layoutRow(s *TabSurface, index int, paper wordPaper, start int, folio wordFolio) wordLine {
	row := &w.rows[index]
	width, z := paper.bodyWidth(), paper.scale
	var out wordLine
	if row.para != nil {
		t := w.typeset(s, row.para, width, paper, false, row.aside != "", start, folio)
		out.height = t.height
		out.boxes = []wordBox{{ui.Rect{W: width, H: t.height}, row.para, t, 0}}
		return out
	}
	x, width := row.tableBounds(paper)
	out.height = min(row.minHeight*z, paper.bodyHeight())
	for k, cell := range row.cells {
		cw := cell.width * width
		pad := min(theme.Space6*z, cw/12)
		y := theme.Space4 * z
		for _, p := range cell.paras {
			inner := max(1, cw-2*pad)
			t := w.typeset(s, p, inner, paper, true, row.aside != "", 0, folio)
			out.boxes = append(out.boxes, wordBox{ui.Rect{X: x + pad, Y: y, W: inner, H: t.height}, p, t, k})
			y += t.height
		}
		out.height = max(out.height, y+theme.Space4*z)
		x += cw
	}
	j := 0
	for _, cell := range row.cells {
		j += len(cell.paras)
		if len(cell.paras) == 0 {
			continue
		}
		align := wordVal(cell.node.Child("tcPr"), "vAlign")
		if align != "center" && align != "bottom" {
			continue
		}
		last := out.boxes[j-1]
		gap := out.height - last.Y - last.H - theme.Space4*z
		if align == "center" {
			gap *= .5
		}
		for k := j - len(cell.paras); k < j; k++ {
			out.boxes[k].Y += gap
		}
	}
	return out
}

// Use the same geometry for pagination and painting. Reflowed spans can
// have different widths on either side of a picture or a column break.
func (w *wordDocument) lineKey(page *wordPage, part wordPiece) wordLineKey {
	var folio wordFolio
	if w.rows[part.row].running() {
		folio = page.folio
	}
	return wordLineKey{part.row, part.start, part.area.width, page.scale, folio}
}

func (w *wordDocument) lineAt(s *TabSurface, page *wordPage, part wordPiece, measure bool) wordLine {
	key := w.lineKey(page, part)
	if line, ok := w.cache[key]; ok {
		return line
	}
	line := w.layoutRow(s, part.row, part.area.paper(page.wordPaper), part.start, key.folio)
	if !measure || len(w.cache) < 96 {
		w.cache[key] = line
	}
	return line
}

func (r *wordRow) running() bool { return r.aside == "header" || r.aside == "footer" }

// Width, fonts and page settings can all change while the input field has
// focus. Keep it on the clicked fragment, or reveal its first surviving copy.
func (w *wordDocument) relocateEditor(s *TabSurface) {
	p := s.office.active
	row, ok := w.anchor[p]
	if !ok || w.rows[row].pageIndex < 0 {
		return
	}
	visible := func(page, index int) bool {
		if page < 0 || page >= len(w.pages) || index < 0 || index >= len(w.pages[page].pieces) {
			return false
		}
		cur := &w.pages[page]
		part := cur.pieces[index]
		if part.row != row {
			return false
		}
		for _, b := range w.lineAt(s, cur, part, false).boxes {
			if b.node == p {
				_, _, h := part.clip(b)
				return h > 0
			}
		}
		return false
	}
	if w.editNode == p && visible(w.editPage, w.editPiece) {
		return
	}
	for page := w.rows[row].pageIndex; page < len(w.pages); page++ {
		for index := range w.pages[page].pieces {
			if visible(page, index) {
				w.editPage, w.editPiece, w.editNode = page, index, p
				w.list.ScrollIntoView(page)
				return
			}
		}
	}
}

type wordSlice struct{ from, to float32 }

// A tall cell can be split at different line boundaries than its
// neighbours. Clip each paragraph to the row fragment on this sheet.
func (p wordPiece) clip(box wordBox) (y, offset, height float32) {
	a, b := p.offset, p.offset+p.height
	if len(p.cells) > 0 {
		a, b = p.cells[box.cell].from, p.cells[box.cell].to
	}
	start, end := max(a, box.Y), min(b, box.Y+box.H)
	return p.top + start - a, start - box.Y, end - start
}

func (w *wordDocument) editing(s *TabSurface, page, index int, part wordPiece, box wordBox) bool {
	if !s.office.editing(box.node) {
		return false
	}
	if w.editNode == box.node {
		return w.editPage == page && w.editPiece == index
	}
	return !part.repeated && w.rows[part.row].pageIndex == page && part.offset == 0 && part.start == 0
}

// Expand only the active sheet's transient display, never the stored
// pagination. A multiline editor must not cover the next paragraph or cell.
func (w *wordDocument) editSpace(s *TabSurface, index int, page *wordPage) (*wordPage, int, wordLine) {
	row, ok := w.anchor[s.office.active]
	if !ok {
		return page, -1, wordLine{}
	}
	for i, part := range page.pieces {
		if part.row != row {
			continue
		}
		line := w.lineAt(s, page, part, false)
		for j, b := range line.boxes {
			if !w.editing(s, index, i, part, b) {
				continue
			}
			_, _, visible := part.clip(b)
			if visible <= 0 {
				continue
			}
			extra := max(theme.HeightControl, officeEditorHeight(s.office.value, b.W)) - visible
			if extra <= 0 {
				return page, -1, wordLine{}
			}
			adjusted := *page
			adjusted.pieces = slices.Clone(page.pieces)
			p := &adjusted.pieces[i]
			p.height += extra
			if len(p.cells) > 0 {
				p.cells = slices.Clone(p.cells)
				p.cells[b.cell].to += extra
			}
			line.boxes = slices.Clone(line.boxes)
			line.boxes[j].H += extra
			for k := j + 1; k < len(line.boxes) && line.boxes[k].cell == b.cell; k++ {
				line.boxes[k].Y += extra
			}
			line.height += extra
			// Only push overlapping content below the editor. A neighbour in
			// another column must not move with it.
			adjusted.height = max(adjusted.height, p.top+p.height+page.bottom)
			for k := range adjusted.pieces {
				q := &adjusted.pieces[k]
				if i == k || q.top < p.top+part.height-.01 || q.column.left >= p.column.left+p.column.width-.01 || p.column.left >= q.column.left+q.column.width-.01 {
					continue
				}
				q.top += extra
				q.anchorY += extra
				adjusted.height = max(adjusted.height, q.top+q.height+page.bottom)
			}
			return &adjusted, i, line
		}
	}
	return page, -1, wordLine{}
}

func (w *wordDocument) render(c *ui.Context, s *TabSurface) {
	pal, z := theme.Ocean(), theme.Zoom()
	stage := ui.Column(c.Key("word:" + s.Path)).Fill().MinWidth(0).MinHeight(0).Clip().Background(pal.Shell)
	stage.Children(func() {
		viewport := stage.LayoutBounds().W
		if viewport <= 0 {
			if len(w.rows) > 512 {
				c.AnimationFrame()
				return
			}
			viewport, _ = c.Size()
			viewport = min(viewport, theme.EditorMaxOuterWidth*z)
			c.AnimationFrame()
		}
		gap := min(theme.Space16*z, viewport/40)
		width := max(1, viewport-2*gap)
		if len(w.rows) == 0 {
			bui.EmptyStage(c, pal.Paper, theme.EmptyStateWidth, func() {
				bui.EmptyLead(c, theme.Tr("此文档没有可预览的段落。", "This document has no paragraphs to display.")).Wrap()
			})
			return
		}
		if w.pages == nil || w.width != width || w.zoom != z || w.epoch != theme.FontEpoch() || pal.Text != w.ink {
			w.paginate(s, width, z)
			if s.office.find.open && s.office.find.scanned != s.office.find.query {
				c.Invalidate()
			}
		}
		w.locate(s)
		first, last := w.list.Visible()
		if len(w.cache) > 240 {
			// A single row can span many sheets. Keep the exact fragments
			// and running headers in view, even if their first page is gone.
			keep := make(map[wordLineKey]bool)
			for i := max(0, first-1); i <= min(last+1, len(w.pages)-1); i++ {
				for _, p := range w.pages[i].pieces {
					keep[w.lineKey(&w.pages[i], p)] = true
				}
			}
			for i := range w.cache {
				if !keep[i] {
					delete(w.cache, i)
				}
			}
		}
		list := ui.List(c.Key("word-pages"), &w.list, len(w.pages), func(index int) {
			page, expanded, editing := w.editSpace(s, index, &w.pages[index])
			ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(gap, 0, 0, 0).Children(func() {
				sheet := ui.Column(c).Size(page.width, page.height).Clip().Background(pal.Paper)
				bui.Elevate(sheet, theme.ElevationCard)
				sheet.Children(func() {
					if !s.office.pkg.ReadOnly {
						w.pointer = paperPointer(c, sheet, 1)
					}
					for _, rule := range page.rules {
						ui.Box(c).Absolute().Left(rule.X).Top(rule.Y).Size(rule.W, rule.H).Background(pal.BtnBorder).IgnoreInput(true)
					}
					for i, piece := range page.pieces {
						line := editing
						if i != expanded {
							line = w.lineAt(s, page, piece, false)
						}
						// A paragraph can appear in both columns of one page.
						// Give each visible piece a separate interaction scope.
						ui.Box(c.Key("word-piece-"+strconv.Itoa(i))).Absolute().Left(0).Top(0).Size(0, 0).Children(func() {
							w.drawPiece(c, s, sheet, page, index, i, piece, line)
						})
					}
					for i, p := range page.placements {
						// Draw once, even when its paragraph continues on another
						// sheet or has flowed entirely below the picture.
						part := wordPiece{row: p.row, column: p.col, anchorY: p.top}
						box := wordBox{node: w.rows[p.row].para}
						w.drawObject(c.Key("word-float-"+strconv.Itoa(i)), s, page, part, box, p.g)
					}
					if !s.office.pkg.ReadOnly {
						w.drop(c, s, sheet, page, stage.LayoutBounds())
					}
				})
				if index == len(w.pages)-1 {
					ui.Box(c).Height(gap)
				}
			})
		}).Fill().MinHeight(0).MinWidth(0).Label(theme.Tr("Word 文档", "Word document"))
		bui.AutoHideScrollbars(c, list)
		if len(w.pages) > 1 && first >= 0 {
			label := strconv.Itoa(min(len(w.pages), first+1)) + " / " + strconv.Itoa(len(w.pages))
			ui.Box(c).Absolute().Right(theme.Space12).Bottom(theme.Space8).IgnoreInput(true).Children(func() {
				bui.MetaBadge(c, label)
			})
		}
	})
}

func (w *wordDocument) drawPiece(c *ui.Context, s *TabSurface, sheet ui.Element, page *wordPage, idx, index int, part wordPiece, line wordLine) {
	row := &w.rows[part.row]
	paper := part.area.paper(page.wordPaper)
	pal := theme.Ocean()
	if row.para == nil {
		x, width := row.tableBounds(paper)
		x += paper.left
		for _, cell := range row.cells {
			cw := cell.width * width
			el := ui.Box(c).Absolute().Top(part.top).Left(x).Size(cw, part.height).Border(1, pal.BtnBorder).IgnoreInput(true)
			if colour, ok := wordColor(cell.fill, true); ok {
				el.Background(colour)
			}
			x += cw
		}
	}
	if row.aside != "" && (index == 0 || w.rows[page.pieces[index-1].row].aside != row.aside) && part.offset == 0 {
		label := map[string]string{"header": theme.Tr("页眉", "Header"), "footer": theme.Tr("页脚", "Footer"), "footnote": theme.Tr("脚注", "Footnotes"), "endnote": theme.Tr("尾注", "Endnotes")}[row.aside]
		if margin := page.left - theme.Space8; margin >= 2*theme.FontMeta {
			ui.Text(c, label).Absolute().Left(theme.Space4).Top(part.top).Width(margin).SingleLine().FontSize(theme.FontMeta).TextColor(pal.TextSecondary).IgnoreInput(true)
		}
	}
	for _, box := range line.boxes {
		p, t := box.node, box.text
		x := paper.left + box.X
		y, offset, h := part.clip(box)
		if h <= 0 {
			continue
		}
		for _, g := range t.graphics {
			if !g.inline && !row.running() {
				continue
			}
			local := part
			local.top, local.offset, local.height = y, offset, h
			inner := box
			inner.Y = 0
			w.drawObject(c, s, page, local, inner, g)
		}
		el := s.office.paragraph(c, p).Absolute().Left(x).Top(y).Width(box.W).MinWidth(0)
		var marks []ui.Rect
		if s.office.find.open && s.office.find.match() == p && idx == w.targetPage && index == w.targetPiece {
			marks = w.match
		}
		if w.scrollTarget == p && w.targetPage == idx && w.targetPiece == index {
			if len(marks) > 0 {
				r := marks[0]
				ui.Box(c).Absolute().Left(x).Top(y-offset+t.format.before+r.Y).Size(1, r.H).IgnoreInput(true).ScrollIntoView()
			} else {
				el.ScrollIntoView()
			}
			w.scrollTarget = nil
		}
		if !s.office.pkg.Editable(p) {
			el.Role(ui.RoleText).Label(structureExcerpt(s.office.text(p)))
			if s.office.pkg.ReadOnly {
				marks = append(marks, w.selection.selectText(c, s, el, p, t, offset)...)
			}
		}
		if w.editing(s, idx, index, part, box) {
			el.Background(pal.Paper).ZIndex(5)
			if s.office.focus && w.caretNode == p && w.caretAfterBreak {
				s.office.draft.PreferRunStart(s.office.pkg, p, w.caretRune)
			}
			el.Children(func() { s.office.editor(c, p) })
			continue
		}
		if s.office.next == p && el.Clicked() {
			w.picked = nil
			w.editPage, w.editPiece, w.editNode = idx, index, p
			w.setCaret(el, p, t, s.office.text(p), offset)
		}
		el.Height(h).Draw(func(painter *ui.Painter, b ui.Rect) {
			painter.Clip(b, 0, func() {
				ox, oy := b.X+t.format.left, b.Y+t.format.before-offset
				for _, mark := range marks {
					mark.X += ox
					mark.Y += oy
					painter.Fill(mark, pal.SelectionBG, theme.RadiusXS)
				}
				painter.TextLayout(t.layout, ox, oy, t.format.span.Color)
			})
		})
	}
	if !s.office.pkg.ReadOnly && part.start == 0 && part.offset == 0 {
		if !part.repeated {
			w.blockGrip(c, s, sheet, page, part)
		}
		if row.first {
			w.tableHandles(c, s, page, part)
		}
	}
}
