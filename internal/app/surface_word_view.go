package app

import (
	"strings"
	"unicode/utf8"

	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

func (w *wordDocument) render(c *ui.Context, s *TabSurface) {
	pal, z := theme.Ocean(), theme.Zoom()
	stage := ui.Column(c.Key("word:" + s.Path)).Fill().MinWidth(0).MinHeight(0).Clip().Background(pal.Shell)
	stage.Children(func() {
		viewport := stage.LayoutBounds().W
		if viewport <= 0 {
			viewport = w.width * z
		}
		gap := min(theme.Space16*z, viewport/50)
		width := min(w.width*z, viewport-2*gap)
		inset := min(w.margin*z, width/8, max(theme.Space16*z, (width-0.8*theme.EditorStandardWidth*z)/2))
		body := width - 2*inset
		if len(w.rows) == 0 {
			bui.EmptyStage(c, pal.Paper, theme.EmptyStateWidth, func() {
				bui.EmptyLead(c, theme.Tr("此文档没有可预览的段落。", "This document has no paragraphs to display.")).Wrap()
			})
			return
		}
		list := ui.List(c.Key("word-rows"), &w.list, len(w.rows), func(i int) {
			row := &w.rows[i]
			start := i == 0 || row.page
			end := i == len(w.rows)-1 || w.rows[i+1].page
			var top, bottom, before, after float32
			if start {
				top, before = min(inset, 2*theme.Space24*z), gap
			}
			if end {
				bottom = min(inset, 2*theme.Space24*z)
			}
			if i == len(w.rows)-1 {
				after = gap
			}
			ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(before, 0, after, 0).Children(func() {
				ui.Column(c).Width(width).MaxWidthPercent(100).MinWidth(0).Background(pal.Paper).Padding(top, inset, bottom, inset).Children(func() {
					if row.aside != "" && (i == 0 || w.rows[i-1].aside != row.aside) {
						w.aside(c, row.aside)
					}
					if row.para != nil {
						w.paragraph(c, s, row.para, body, false, row.aside != "")
					} else {
						w.tableRow(c, s, row, body)
						if !end && w.rows[i+1].para != nil {
							ui.Box(c).Height(theme.Space6 * z)
						}
					}
					if row.aside == "header" && (end || w.rows[i+1].aside != "header") {
						bui.Divider(c).MarginY(theme.Space12 * z)
					}
				})
			})
		}).Fill().MinHeight(0).MinWidth(0).Label(theme.Tr("Word 文档", "Word document"))
		bui.AutoHideScrollbars(c, list)
	})
}

func (w *wordDocument) aside(c *ui.Context, kind string) {
	var label string
	switch kind {
	case "header":
		label = theme.Tr("页眉", "Header")
	case "footer":
		label = theme.Tr("页脚", "Footer")
	case "footnote":
		label = theme.Tr("脚注", "Footnotes")
	case "endnote":
		label = theme.Tr("尾注", "Endnotes")
	}
	if kind != "header" {
		bui.Divider(c).MarginY(theme.Space12 * theme.Zoom())
	}
	ui.Text(c, label).FontSize(theme.FontSmall*theme.Zoom()).TextColor(theme.Ocean().TextSecondary).Margin(0, 0, theme.Space4*theme.Zoom(), 0)
}

func (w *wordDocument) tableRow(c *ui.Context, s *TabSurface, row *wordRow, width float32) {
	pal, z := theme.Ocean(), theme.Zoom()
	var top float32
	if row.first {
		top = 1
	}
	ui.Row(c).FillWidth().AlignItems(ui.Stretch).BorderWidth(top, 0, 1, 1).BorderColor(pal.BtnBorder).Children(func() {
		for _, cell := range row.cells {
			cellW := max(0, width-1) * cell.width
			pad := min(theme.Space6*z, cellW/12)
			col := ui.Column(c).Width(cellW).MinWidth(0).Padding(theme.Space4*z, pad).
				BorderWidth(0, 1, 0, 0).BorderColor(pal.BtnBorder).Clip()
			if bg, ok := wordColor(cell.fill, true); ok {
				col.Background(bg)
			}
			col.Children(func() {
				for _, p := range cell.paras {
					w.paragraph(c, s, p, max(1, cellW-2*pad-1), true, row.aside != "")
				}
			})
		}
	})
}

type wordFormat struct {
	span                             ui.Span
	before, after, left, line, first float32
	align                            ui.Align
}

func (w *wordDocument) paragraph(c *ui.Context, s *TabSurface, p *office.Node, width float32, cell, aside bool) {
	pal, z := theme.Ocean(), theme.Zoom()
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
	f.properties(p.Child("pPr"))
	f.before, f.after, f.left = min(f.before, 2*theme.Space24)*z, min(f.after, 2*theme.Space24)*z, min(f.left*z, width/3)
	if cell {
		f.before, f.after = 0, 0
	}
	el := s.office.paragraph(c, p).FillWidth().MinWidth(0).MinHeight(theme.LineBody*z).
		Padding(f.before, 0, f.after, f.left)
	el.Children(func() {
		if s.office.editing(p) {
			s.office.editor(c, p)
			return
		}
		w.content(c, s, p, f, width-f.left)
	})
}

func (f *wordFormat) properties(pr *office.Node) {
	if pr == nil {
		return
	}
	switch wordVal(pr, "jc") {
	case "center":
		f.align = ui.Center
	case "end", "right":
		f.align = ui.End
	case "start", "left", "both":
		f.align = ui.Start
	}
	if ind := pr.Child("ind"); ind != nil {
		f.left = max(0, float32(max(wordInt(ind, "start"), wordInt(ind, "left"))-wordInt(ind, "hanging"))/15)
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
		span.Size = min(4*theme.FontDisplay, max(theme.FontSmall, float32(n)*2/3))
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

// Keep run formatting and images in XML order. Build spans only while their
// paragraph is visible, reading edited text from the shared Office session.
func (w *wordDocument) content(c *ui.Context, s *TabSurface, p *office.Node, f wordFormat, width float32) {
	z := theme.Zoom()
	var spans []ui.Span
	var pictures map[int]ui.ImageSource
	var counted, offset int
	if f.first > 0 {
		spans = append(spans, ui.Span{Text: "\uFFFC", ObjectWidth: min(f.first*z, width/3), ObjectHeight: 1})
	}
	hasRun := false
	lineBreak := false
	add := func(span ui.Span, text string) {
		if text == "" {
			return
		}
		if lineBreak {
			text = "\n" + text
			lineBreak = false
		}
		span.Text = text
		span.Size *= z
		span.BaselineShift *= z
		spans = append(spans, span)
	}
	if marker := w.markers[p]; marker != "" {
		add(f.span, marker+"  ")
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
				add(span, "\t")
			case "t", "tab", "br", "cr":
				if n.Local == "br" && (n.Attr("type") == "page" || n.Attr("type") == "column") {
					lineBreak = hasRun
				} else {
					hasRun = true
					add(span, s.office.runText(n))
				}
			case "noBreakHyphen":
				add(span, "‑")
			case "drawing", "pict", "object":
				obj, img := wordPicture(s, n, width, z)
				if img == nil {
					add(obj, obj.Text)
					continue
				}
				if pictures == nil {
					pictures = make(map[int]ui.ImageSource)
				}
				// DrawObjects uses rune indices. Count text only up to each
				// image, and only on paragraphs that actually have one.
				for counted < len(spans) {
					offset += utf8.RuneCountInString(spans[counted].Text)
					counted++
				}
				pictures[offset] = img
				spans = append(spans, obj)
			case "footnoteReference", "endnoteReference":
				num := span
				num.Size *= 0.8
				num.BaselineShift = num.Size / 3
				add(num, n.Attr("id"))
			case "rPr", "pPr", "del", "moveFrom", "Fallback", "p":
				continue
			default:
				visit(n, span)
			}
		}
	}
	visit(p, f.span)
	if !hasRun {
		// An edited, formerly empty w:p may not contain a w:t yet.
		add(f.span, s.office.text(p))
	}
	if len(spans) == 0 {
		return
	}
	line := ui.RichText(c, spans...).FillWidth().MinWidth(0).Font(theme.ResolvedEditorFont()).
		FontSize(f.span.Size * z).TextColor(f.span.Color).PreserveSpaces().Wrap().LineHeight(f.line).TextAlign(f.align).IgnoreInput(true)
	if len(pictures) > 0 {
		line.DrawObjects(func(p *ui.Painter, at int, r ui.Rect) {
			if img := pictures[at]; img != nil {
				p.Image(img, r, ui.Contain)
			}
		})
	}
}

func wordPicture(s *TabSurface, n *office.Node, width, z float32) (ui.Span, ui.ImageSource) {
	id := n.Find("blip").Attr("embed")
	if id == "" {
		id = n.Find("imagedata").RelID()
		if id == "" && n.Find("txbxContent") != nil {
			return ui.Span{}, nil // its text is already present in the document
		}
	}
	img := s.office.image(n.Part, id)
	x, y := ui.ImageSize(img)
	if x <= 0 || y <= 0 {
		alt := n.Find("docPr").Attr("descr")
		if alt == "" {
			alt = theme.Tr("嵌入对象无法预览", "Embedded object unavailable")
		}
		return ui.Span{Text: alt, Color: theme.Ocean().TextSecondary, Size: theme.FontSmall}, nil
	}
	// A DrawingML extent is in EMUs (9,525 per DIP at 96 dpi).
	if ext := n.Find("extent"); wordInt(ext, "cx") > 0 && wordInt(ext, "cy") > 0 {
		x, y = float32(wordInt(ext, "cx"))/9525, float32(wordInt(ext, "cy"))/9525
	}
	scale := min(z, width/x, 2*theme.EditorMaxOuterWidth*z/y)
	return ui.Span{Text: "\uFFFC", ObjectWidth: x * scale, ObjectHeight: y * scale}, img
}
