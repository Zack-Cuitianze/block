package app

import (
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"block/internal/office"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

type wordFormat struct {
	span                                    ui.Span
	before, after, left, right, line, first float32
	justify                                 bool
	align                                   ui.Align
}

func (w *wordDocument) format(p *office.Node, width, z float32, cell, aside bool) wordFormat {
	pal := theme.Ocean()
	f := wordFormat{span: ui.Span{Size: theme.FontEditor, Color: pal.Text}, after: theme.Space6, line: 1.45}
	if aside {
		f.span.Color = pal.TextSecondary
		f.span.Size = theme.FontBody
	}
	id := w.styleID(p)
	f.properties(w.defaults.Child("pPrDefault").Child("pPr"))
	wordRun(&f.span, w.defaults.Child("rPrDefault").Child("rPr"))
	switch strings.ToLower(strings.ReplaceAll(id, " ", "")) {
	case "title":
		f.span.Size, f.span.Weight, f.after = theme.FontDisplay, theme.WeightTitle, theme.Space16
	case "heading1", "heading2", "heading3", "heading4", "heading5", "heading6":
		f.span.Size, f.span.Weight, f.before = theme.FontHeading, theme.WeightTitle, theme.Space12
		if strings.HasSuffix(id, "1") {
			f.span.Size = theme.FontPage
		}
		if strings.HasSuffix(id, "2") {
			f.span.Size = theme.FontSettingsTitle
		}
	}
	w.inherit(id, func(st *office.Node) { f.properties(st.Child("pPr")); wordRun(&f.span, st.Child("rPr")) })
	if cell {
		f.before, f.after = 0, 0
	}
	f.properties(p.Child("pPr"))
	f.before, f.after = min(f.before, 8*theme.Space24)*z, min(f.after, 8*theme.Space24)*z
	f.left, f.right = min(f.left*z, width*.6), min(f.right*z, width*.3)
	f.first = min(f.first*z, (width-f.left-f.right)*.6)
	return f
}

func (f *wordFormat) properties(pr *office.Node) {
	if pr == nil {
		return
	}
	switch wordVal(pr, "jc") {
	case "center":
		f.align, f.justify = ui.Center, false
	case "end", "right":
		f.align, f.justify = ui.End, false
	case "start", "left", "both", "distribute":
		f.align = ui.Start
		f.justify = wordVal(pr, "jc") == "both" || wordVal(pr, "jc") == "distribute"
	}
	if ind := pr.Child("ind"); ind != nil {
		f.left = max(0, float32(max(wordInt(ind, "start"), wordInt(ind, "left"))-wordInt(ind, "hanging"))/15)
		f.right = max(0, float32(max(wordInt(ind, "end"), wordInt(ind, "right")))/15)
		f.first = max(0, float32(wordInt(ind, "firstLine"))/15)
	} else if num := pr.Child("numPr"); num != nil {
		f.left = max(f.left, float32(wordInt(num.Child("ilvl"), "val"))*theme.Space16)
	}
	if bg, ok := wordColor(pr.Child("shd").Attr("fill"), true); ok {
		f.span.Background = bg
	}
	sp := pr.Child("spacing")
	if sp.Attr("before") != "" {
		f.before = max(0, float32(wordInt(sp, "before"))/15)
	}
	if sp.Attr("after") != "" {
		f.after = max(0, float32(wordInt(sp, "after"))/15)
	}
	if line := wordInt(sp, "line"); line > 0 {
		if mode := sp.Attr("lineRule"); mode == "exact" || mode == "atLeast" {
			f.line = float32(line) / (15 * f.span.Size)
		} else {
			f.line = float32(line) / 240 * 1.2
		}
		f.line = min(3, max(1.15, f.line))
	}
}

func wordColor(val string, background bool) (ui.Color, bool) {
	if len(val) != 6 {
		return ui.Transparent, false
	}
	color, err := theme.ParseHexColor("#" + val)
	if err != nil {
		return ui.Transparent, false
	}
	if theme.IsDark() {
		pal := theme.Ocean()
		if background {
			color = color.Mix(pal.Paper, 0.82)
		} else if (int(color.R)*3 + int(color.G)*6 + int(color.B)) < 1350 {
			color = color.Mix(pal.Text, 0.70)
		}
	}
	return color, true
}

func wordRun(span *ui.Span, r *office.Node) {
	if r == nil {
		return
	}
	if v := r.Child("b"); v != nil {
		span.Weight = theme.WeightRegular
		if wordOn(v) {
			span.Weight = theme.WeightTitle
		}
	}
	if v := r.Child("i"); v != nil {
		span.Italic = wordOn(v)
	}
	if v := r.Child("u"); v != nil {
		span.Underline = wordOn(v)
	}
	if v := r.Child("strike"); v != nil {
		span.Strikethrough = wordOn(v)
	}
	if n := wordInt(r.Child("sz"), "val"); n > 0 {
		// Word sizes are half points. One point is 96/72 DIPs.
		span.Size = float32(min(800, max(2, n))) * 2 / 3
	}
	if fonts := r.Child("rFonts"); fonts != nil {
		name := fonts.Attr("ascii")
		if east := fonts.Attr("eastAsia"); east != "" && east != name {
			name = strings.Trim(east+", "+name, ", ")
		}
		if name != "" && len(name) < 256 {
			span.Font = name + ", " + theme.ResolvedEditorFont()
		}
	}
	if col, ok := wordColor(wordVal(r, "color"), false); ok {
		span.Color = col
	}
	if col, ok := wordColor(r.Child("shd").Attr("fill"), true); ok {
		span.Background = col
	}
	if h := wordVal(r, "highlight"); h != "" && h != "none" {
		col, ok := theme.ResolveNamedBG(strings.ToLower(strings.TrimPrefix(h, "dark")), theme.IsDark())
		if !ok {
			col = theme.Ocean().SelectionBG
		}
		span.Background = col
	}
	if pos := wordVal(r, "vertAlign"); pos == "superscript" || pos == "subscript" {
		span.BaselineShift = span.Size / 3
		if pos == "subscript" {
			span.BaselineShift = -span.Size / 6
		}
		span.Size *= 0.8
	}
}

// Each page uses the same shaped lines for pagination, drawing, image
// handles and hit testing. Only the visible pages need to retain glyphs.
type wordParagraph struct {
	layout           *ui.TextLayout
	fieldText        string
	format           wordFormat
	graphics         []wordGraphic
	breaks           []wordBreak
	clear            map[int]string
	afterBreak       bool
	start, windowEnd int
	extras           []ui.TextInputRange
	height           float32
}

type wordBreak struct {
	at   int
	page bool
}

func (w *wordDocument) typeset(s *TabSurface, p *office.Node, width float32, paper wordPaper, cell, aside bool, start int, folio wordFolio) wordParagraph {
	z := paper.scale
	f := w.format(p, width, z, cell, aside)
	width = max(1, width-f.left-f.right)
	result := wordParagraph{format: f, start: start}
	var spans []ui.Span
	var offset int
	hasRun, hasText := false, false
	var pending string
	var fields map[*office.Node]string
	var fieldText strings.Builder
	if folio.number > 0 {
		fields = w.fields(folio, p)
	}
	extra := func(text string) {
		result.extras = append(result.extras, ui.TextInputRange{Start: offset, End: offset + wordUnits(text)})
	}

	add := func(span ui.Span, text string) {
		if text == "" {
			return
		}
		if fields != nil {
			fieldText.WriteString(text)
		}
		before := offset
		offset += wordUnits(text)
		if offset <= start {
			return
		}
		if before < start {
			// The previous column ended on a shaped line boundary.
			for i, r := range text {
				if before >= start {
					text = text[i:]
					break
				}
				before += utf16.RuneLen(r)
			}
		}
		span.Text = text
		span.Size *= z
		span.BaselineShift *= z
		spans = append(spans, span)
	}
	// Markers, drawings and hard page breaks take up display space but are
	// not editable characters in the source paragraph.
	display := func(span ui.Span, text string) {
		extra(text)
		add(span, text)
	}
	// A page break that ends a paragraph is handled by the next row.
	// Only split a shaped line when this paragraph actually continues.
	begin := func(span ui.Span) {
		if pending != "" {
			display(span, "\n")
			if offset > start {
				result.breaks = append(result.breaks, wordBreak{at: offset - start, page: pending == "page"})
			} else if offset == start {
				result.afterBreak = true
			}
			pending = ""
		}
		hasRun = true
	}
	if marker := w.markers[p]; marker != "" {
		display(f.span, marker+"  ")
	}
	var visit func(*office.Node, ui.Span)
	visit = func(parent *office.Node, span ui.Span) {
		for _, n := range parent.Children {
			switch n.Local {
			case "r":
				run := span
				props := n.Child("rPr")
				if wordOn(props.Child("vanish")) {
					continue
				}
				w.inherit(wordVal(props, "rStyle"), func(style *office.Node) { wordRun(&run, style.Child("rPr")) })
				wordRun(&run, props)
				visit(n, run)
			case "hyperlink":
				link := span
				link.Color, link.Underline = theme.Ocean().Accent, true
				visit(n, link)
			case "ptab":
				begin(span)
				display(span, "\t")
			case "fldChar", "fldSimple":
				if field, ok := fields[n]; ok {
					hasText = true
					begin(span)
					display(span, field)
				} else if n.Local == "fldSimple" {
					visit(n, span)
				}
			case "t", "tab", "br", "cr":
				if field, ok := fields[n]; ok {
					hasText = true
					begin(span)
					add(span, field)
				} else if n.Local == "br" && (n.Attr("type") == "page" || n.Attr("type") == "column") {
					if hasRun {
						pending = n.Attr("type")
					}
				} else if text := s.office.runText(n); text != "" {
					hasText = true
					begin(span)
					add(span, text)
					if n.Local == "br" && offset > start {
						switch clear := n.Attr("clear"); clear {
						case "left", "right", "all":
							if result.clear == nil {
								result.clear = make(map[int]string)
							}
							result.clear[offset-start] = clear
						}
					}
				}
			case "noBreakHyphen":
				begin(span)
				display(span, "‑")
			case "drawing", "pict", "object":
				graphic, ok := wordGraphicFor(n, width, z)
				if !ok {
					if n.Find("txbxContent") == nil {
						alt := n.Find("docPr").Attr("descr")
						if alt == "" {
							alt = theme.Tr("嵌入对象无法预览", "Embedded object unavailable")
						}
						display(span, alt)
					}
					continue
				}
				graphic.inline = graphic.inline || cell
				if graphic.inline {
					scale := min(1, width/graphic.box.W, paper.bodyHeight()/graphic.box.H)
					graphic.box.W *= scale
					graphic.box.H *= scale
					begin(span)
					if offset >= start {
						result.graphics = append(result.graphics, graphic)
						spans = append(spans, ui.Span{Text: "\uFFFC", ObjectWidth: graphic.box.W, ObjectHeight: graphic.box.H})
					}
					if fields != nil {
						fieldText.WriteString("\uFFFC")
					}
					extra("\uFFFC")
					offset++
				} else {
					begin(span)
					graphic.index = offset
					if start == 0 {
						result.graphics = append(result.graphics, graphic)
					}
				}
			case "footnoteReference", "endnoteReference":
				num := span
				num.Size *= 0.8
				num.BaselineShift = num.Size / 3
				display(num, n.Attr("id"))
			case "rPr", "pPr", "del", "moveFrom", "Fallback", "p":
				continue
			default:
				visit(n, span)
			}
		}
	}
	visit(p, f.span)
	if !hasText {
		// An edited, formerly empty w:p may not contain a w:t yet.
		add(f.span, s.office.text(p))
	}
	result.fieldText = fieldText.String()
	if len(spans) == 0 {
		add(f.span, " ")
	}
	if start > 0 {
		f.first, f.before = 0, 0
		result.format = f
	}
	font := ui.Font{Family: theme.ResolvedEditorFont(), Size: f.span.Size * z, LineHeight: f.line}
	shape := ui.TextShape{Width: width, Align: f.align, Justify: f.justify, Indent: f.first}
	// A long paragraph in unequal columns can change width hundreds of
	// times. Shape enough lines for this sheet plus lookahead, instead of
	// reshaping every remaining glyph for every column.
	if start > 0 && len(result.graphics) == 0 {
		for size := 2048; size < 4*(offset-start); size *= 2 {
			window, end := wordSpanWindow(spans, size)
			if end == 0 {
				break
			}
			layout := ui.ShapeRichTextWith(window, font, shape)
			if _, height := layout.Size(); height > paper.height*2 && len(layout.Lines()) > 1 {
				result.layout, result.windowEnd = layout, start+end
				break
			}
		}
	}
	if result.layout == nil {
		result.layout = ui.ShapeRichTextWith(spans, font, shape)
	}
	_, textHeight := result.layout.Size()
	result.height = max(textHeight+f.before+f.after, theme.LineBody*z)
	if len(result.graphics) != 0 {
		objects := result.layout.Objects()
		for i, g := range result.graphics {
			if g.inline && len(objects) > 0 {
				result.graphics[i].box = objects[0].Rect
				objects = objects[1:]
			}
		}
	}
	return result
}

func wordSpanWindow(spans []ui.Span, budget int) ([]ui.Span, int) {
	var units int
	for i, span := range spans {
		if len(span.Text) > budget {
			for budget > 0 && !utf8.RuneStart(span.Text[budget]) {
				budget--
			}
			if budget == 0 {
				return spans[:i], units
			}
			out := slices.Clone(spans[:i+1])
			out[i].Text = span.Text[:budget]
			return out, units + wordUnits(out[i].Text)
		}
		units += wordUnits(span.Text)
		budget -= len(span.Text)
	}
	return spans, 0
}

// Find operates on paragraphs. A single paragraph may span dozens of pages.
// Use the same UTF-16 coordinates as the shaper to reveal the matching line.
func (w *wordDocument) locate(s *TabSurface) {
	p := w.pending
	if p == nil {
		return
	}
	w.pending, w.scrollTarget, w.match = nil, nil, nil
	row, ok := w.anchor[p]
	if !ok || w.rows[row].pageIndex < 0 {
		return
	}
	find := &s.office.find
	from, to := -1, -1
	if find.open && find.match() == p && find.query != "" {
		text, query := strings.ToLower(s.office.text(p)), strings.ToLower(find.query)
		if start := strings.Index(text, query); start >= 0 {
			from = wordUnits(text[:start])
			to = from + wordUnits(query)
		}
	}
	var last *ui.TextLayout
	var marks []ui.Rect
	for idx := w.rows[row].pageIndex; idx < len(w.pages); idx++ {
		page := &w.pages[idx]
		found := false
		for i, part := range page.pieces {
			if part.row != row {
				continue
			}
			found = true
			for _, box := range w.lineAt(s, page, part, false).boxes {
				if box.node != p {
					continue
				}
				_, offset, h := part.clip(box)
				if h <= 0 {
					continue
				}
				if w.scrollTarget == nil {
					w.targetPage, w.targetPiece, w.scrollTarget = idx, i, p
					w.list.ScrollIntoView(idx)
				}
				if from < 0 {
					return
				}
				t := box.text
				if last != t.layout {
					last = t.layout
					a, b := from, to
					for _, e := range t.extras {
						if a >= e.Start {
							a += e.End - e.Start
						}
						if b > e.Start {
							b += e.End - e.Start
						}
					}
					marks = nil
					if b > t.start && (t.windowEnd == 0 || a < t.windowEnd) {
						marks = t.layout.SelectionRects(ui.TextInputRange{Start: max(0, a-t.start), End: max(0, b-t.start)})
					}
				}
				if len(marks) == 0 {
					continue
				}
				y := marks[0].Y + t.format.before
				if y+.01 >= offset && y < offset+h {
					w.targetPage, w.targetPiece, w.scrollTarget, w.match = idx, i, p, marks
					w.list.ScrollIntoView(idx)
					return
				}
			}
		}
		if !found && w.scrollTarget != nil {
			return
		}
	}
}
func wordUnits(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

type wordSelection struct {
	p        *office.Node
	instance uint64
	from, to int
	pressed  bool
}

// Layout offsets are UTF-16 and include synthetic symbols such as list
// markers and column breaks. The paragraph input uses source rune indexes.
func (t wordParagraph) sourceUnits(at int) int {
	n := at
	for _, e := range t.extras {
		n -= max(0, min(at, e.End)-e.Start)
	}
	return max(0, n)
}

func (t wordParagraph) hit(x, y, offset float32) int {
	return t.start + t.layout.IndexAt(ui.Point{X: x - t.format.left, Y: y + offset - t.format.before})
}

func (w *wordDocument) setCaret(el ui.Element, p *office.Node, t wordParagraph, text string, offset float32) {
	w.caretNode = nil
	x, y, ok := el.PointerPosition()
	if !ok {
		return
	}
	at := t.hit(x, y, offset)
	n := t.sourceUnits(at)
	w.caretAfterBreak = t.afterBreak && t.start == at
	for _, br := range t.breaks {
		if t.start+br.at == at {
			w.caretAfterBreak = true
			break
		}
	}
	w.caretNode, w.caretRune = p, 0
	for _, r := range text {
		n -= utf16.RuneLen(r)
		if n < 0 {
			break
		}
		w.caretRune++
	}
}

func (sel *wordSelection) selectText(c *ui.Context, s *TabSurface, el ui.Element, p *office.Node, t wordParagraph, offset float32) []ui.Rect {
	el.Focusable().Cursor(ui.CursorText)
	// One header node can appear on multiple pages with a different
	// resolved value. Only the selected instance may handle Copy.
	id := el.ID()
	_, _, dragging := el.Dragged()
	_, _, ended := el.DragEnded()
	if dragging || ended || el.Pressed() {
		x, y, _ := el.PointerPosition()
		at := t.hit(x, y, offset)
		if sel.instance != id || sel.p != p || !sel.pressed {
			*sel = wordSelection{p: p, instance: id, from: at, pressed: true}
			el.Focus()
		}
		sel.to = at
		if ended {
			sel.pressed = false
		}
	} else if sel.instance == id && sel.p == p && el.Focused() {
		sel.pressed = false
	}
	if sel.instance != id || p != sel.p || sel.from == sel.to {
		return nil
	}
	a, b := min(sel.from, sel.to), max(sel.from, sel.to)
	svc := c.Services()
	el.HandleInput(func(ev ui.InputEvent) bool {
		if !filePreviewCopy(ev) {
			return false
		}
		// List markers and drawing placeholders have layout offsets but no
		// corresponding characters in the source text.
		source := s.office.text(p)
		from, to := t.sourceUnits(a), t.sourceUnits(b)
		if t.fieldText != "" {
			// Generated page numbers have no matching source range, and
			// their cached text may belong to another page.
			source, from, to = t.fieldText, a, b
		}
		units := utf16.Encode([]rune(source))
		text := string(utf16.Decode(units[min(from, len(units)):min(to, len(units))]))
		if t.fieldText != "" {
			text = strings.ReplaceAll(text, "\uFFFC", "")
		}
		if text != "" {
			svc.WriteClipboard(text)
		}
		return true
	})
	return t.layout.SelectionRects(ui.TextInputRange{Start: max(0, a-t.start), End: max(0, b-t.start)})
}
