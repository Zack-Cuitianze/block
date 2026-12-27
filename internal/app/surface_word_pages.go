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
	pieces []wordPiece
}

type wordPiece struct {
	row                 int
	top, offset, height float32
}

type wordBox struct {
	ui.Rect
	node *office.Node
	text wordParagraph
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

func (w *wordDocument) layoutRow(s *TabSurface, index int, paper wordPaper) wordLine {
	row := &w.rows[index]
	width, z := paper.bodyWidth(), paper.scale
	var out wordLine
	if row.para != nil {
		t := w.typeset(s, row.para, width, z, false, row.aside != "")
		out.height = t.height
		out.boxes = []wordBox{{ui.Rect{W: width, H: t.height}, row.para, t}}
		return out
	}
	x, width := row.tableBounds(paper)
	out.height = min(row.minHeight*z, paper.bodyHeight())
	for _, cell := range row.cells {
		cw := cell.width * width
		pad := min(theme.Space6*z, cw/12)
		y := theme.Space4 * z
		for _, p := range cell.paras {
			inner := max(1, cw-2*pad)
			t := w.typeset(s, p, inner, z, true, row.aside != "")
			out.boxes = append(out.boxes, wordBox{ui.Rect{X: x + pad, Y: y, W: inner, H: t.height}, p, t})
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

// A paragraph can occupy several pages. Keep slices of its original layout
// instead of synthesising a different editable paragraph at every page edge.
func (w *wordDocument) paginate(s *TabSurface, width, z float32) {
	w.pages = nil
	w.cache = make(map[int]wordLine)
	w.width = width
	w.ink, w.zoom, w.epoch = theme.Ocean().Text, z, theme.FontEpoch()
	var page *wordPage
	var y float32
	var section *office.Node
	var paper wordPaper
	for i := range w.rows {
		r := &w.rows[i]
		if i == 0 || section != r.section {
			section = r.section
			paper = wordPaperFor(section, width, z)
		}
		start := func() {
			w.pages = append(w.pages, wordPage{wordPaper: paper})
			page = &w.pages[len(w.pages)-1]
			y = 0
		}
		if page == nil || r.page || page.wordPaper != paper {
			start()
		}
		line := w.layoutRow(s, i, paper)
		if i < 96 {
			w.cache[i] = line
		}
		emit := func(from, to float32) {
			if from == 0 {
				r.pageIndex = len(w.pages) - 1
			}
			page.pieces = append(page.pieces, wordPiece{i, paper.top + y, from, to - from})
			y += to - from
		}
		usable := paper.bodyHeight()
		if r.para == nil {
			// Keep a table row intact. A row taller than a sheet is allowed to
			// stretch that sheet; none of its text is hidden below a clip.
			if y > 0 && y+line.height > usable {
				start()
			}
			page.height = max(page.height, paper.top+line.height+paper.bottom)
			emit(0, line.height)
			continue
		}
		t := line.boxes[0].text
		if y+line.height <= usable && len(t.breaks) == 0 {
			emit(0, line.height)
			continue
		}
		from := float32(0)
		breaks := t.breaks
		for k, l := range t.layout.Lines() {
			force := len(breaks) > 0 && l.Start >= breaks[0]
			if force {
				breaks = breaks[1:]
			}
			top := l.Rect.Y + t.format.before
			if force || y+top+l.Rect.H-from > usable {
				if k > 0 && top > from {
					emit(from, top)
					from = top
				}
				if y > 0 {
					start()
				}
			}
		}
		page.height = max(page.height, paper.top+y+line.height-from+paper.bottom)
		emit(from, line.height)
	}
	if s.office.find.open && w.pending == nil {
		w.pending = s.office.find.match()
	}
}

func (w *wordDocument) lineAt(s *TabSurface, index int, paper wordPaper) wordLine {
	line, ok := w.cache[index]
	if !ok {
		line = w.layoutRow(s, index, paper)
		w.cache[index] = line
	}
	return line
}

// Expand only the active sheet's transient display, never the stored
// pagination. A multiline editor must not cover the next paragraph or cell.
func (w *wordDocument) editSpace(s *TabSurface, index int, page *wordPage) (*wordPage, int, wordLine) {
	active := s.office.active
	row, ok := w.anchor[active]
	if active == nil || !ok {
		return page, -1, wordLine{}
	}
	for i, part := range page.pieces {
		if part.row != row {
			continue
		}
		line := w.lineAt(s, row, page.wordPaper)
		if w.editPage != index && line.height > part.height {
			break
		}
		for j, b := range line.boxes {
			if b.node != active {
				continue
			}
			extra := max(theme.HeightControl, officeEditorHeight(s.office.value, b.W)) - min(b.H, part.height)
			if extra <= 0 {
				break
			}
			line.boxes = slices.Clone(line.boxes)
			line.boxes[j].H += extra
			for k := j + 1; k < len(line.boxes) && line.boxes[k].X == b.X; k++ {
				line.boxes[k].Y += extra
			}
			line.height += extra
			adjusted := *page
			adjusted.pieces = slices.Clone(page.pieces)
			adjusted.pieces[i].height += extra
			for j := i + 1; j < len(adjusted.pieces); j++ {
				adjusted.pieces[j].top += extra
			}
			last := adjusted.pieces[len(adjusted.pieces)-1]
			adjusted.height = max(adjusted.height, last.top+last.height+page.bottom)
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
		}
		w.locate(s)
		first, last := w.list.Visible()
		if len(w.cache) > 240 {
			for i := range w.cache {
				idx := w.rows[i].pageIndex
				if idx < first-1 || idx > last+1 {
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
					for i, piece := range page.pieces {
						line := editing
						if i != expanded {
							line = w.lineAt(s, piece.row, page.wordPaper)
						}
						w.drawPiece(c, s, sheet, page, index, piece, line)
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

func (w *wordDocument) drawPiece(c *ui.Context, s *TabSurface, sheet ui.Element, page *wordPage, idx int, part wordPiece, line wordLine) {
	row := &w.rows[part.row]
	paper := page.wordPaper
	pal := theme.Ocean()
	top := part.top - part.offset
	if row.para == nil {
		x, width := row.tableBounds(paper)
		x += paper.left
		for _, cell := range row.cells {
			cw := cell.width * width
			box := ui.Box(c).Absolute().Top(top).Left(x).Size(cw, line.height).Border(1, pal.BtnBorder).IgnoreInput(true)
			if color, ok := wordColor(cell.fill, true); ok {
				box.Background(color)
			}
			x += cw
		}
	}
	if row.aside != "" && (part.row == 0 || w.rows[part.row-1].aside != row.aside) && part.offset == 0 {
		label := map[string]string{"header": theme.Tr("页眉", "Header"), "footer": theme.Tr("页脚", "Footer"), "footnote": theme.Tr("脚注", "Footnotes"), "endnote": theme.Tr("尾注", "Endnotes")}[row.aside]
		ui.Text(c, label).Absolute().Left(theme.Space4).Top(top).MaxWidth(max(1, paper.left-theme.Space8)).SingleLine().FontSize(theme.FontMeta).TextColor(pal.TextSecondary).IgnoreInput(true)
	}
	for _, box := range line.boxes {
		p, t := box.node, box.text
		x, y := paper.left+box.X, top+box.Y
		h := min(part.height, box.H)
		el := s.office.paragraph(c, p).Absolute().Left(x).Top(y + part.offset).Width(box.W).MinWidth(0)
		var marks []ui.Rect
		if s.office.find.open && s.office.find.match() == p {
			marks = w.match
		}
		if w.scrollTarget == p && w.targetPage == idx {
			if len(marks) > 0 {
				r := marks[0]
				ui.Box(c).Absolute().Left(x).Top(y+t.format.before+r.Y).Size(1, r.H).IgnoreInput(true).ScrollIntoView()
			} else {
				el.ScrollIntoView()
			}
			w.scrollTarget = nil
		}
		if !s.office.pkg.Editable(p) {
			el.Role(ui.RoleText).Label(structureExcerpt(s.office.text(p)))
			if s.office.pkg.ReadOnly {
				marks = append(marks, w.selection.selectText(c, s, el, p, t, part.offset)...)
			}
		}
		editing := s.office.editing(p) && (w.editPage == idx || line.height <= part.height)
		if editing {
			el.Background(pal.Paper).ZIndex(5)
			el.Children(func() { s.office.editor(c, p) })
			for _, g := range t.graphics {
				w.drawObject(c, s, page, part, box, g)
			}
			continue
		}
		if s.office.next == p && el.Clicked() {
			w.editPage = idx
		}
		el.Height(h).Draw(func(painter *ui.Painter, b ui.Rect) {
			painter.Clip(b, 0, func() {
				ox, oy := b.X+t.format.left, b.Y+t.format.before-part.offset
				for _, mark := range marks {
					mark.X += ox
					mark.Y += oy
					painter.Fill(mark, pal.SelectionBG, theme.RadiusXS)
				}
				painter.TextLayout(t.layout, ox, oy, t.format.span.Color)
			})
		})
		for _, g := range t.graphics {
			w.drawObject(c, s, page, part, box, g)
		}
	}
	if !s.office.pkg.ReadOnly {
		w.blockGrip(c, s, sheet, page, part)
		if row.first {
			w.tableHandles(c, s, page, part)
		}
	}
}
