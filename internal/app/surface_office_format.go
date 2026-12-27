package app

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type officeFormatting struct {
	start, end int
	menu       string
	cursor     int
	reveal     bool
	size       bui.DropdownSelectState
}
type officeStyle struct {
	bold, italic, under, strike bool
	align, color, font          string
	size                        int
}

// Prefer the first selected run, not the first run of the whole document.
func (v *officeView) properties() officeStyle {
	p := v.selected
	if p == nil {
		return officeStyle{}
	}
	var pr *office.Node
	pos := 0
	for _, r := range p.Descendants("r") {
		if r.Space != p.Space || r.Child("t") == nil {
			continue
		}
		pos += utf8.RuneCountInString(v.runText(r.Child("t")))
		pr = r.Child("rPr")
		if pos > v.format.start || v.format.start == v.format.end {
			break
		}
	}
	pp := p.Child("pPr")
	if w, ok := v.content.(*wordDocument); ok {
		f := w.format(p, w.width, 1, false, false)
		w.inherit(wordVal(pr, "rStyle"), func(style *office.Node) { wordRun(&f.span, style.Child("rPr")) })
		wordRun(&f.span, pr)
		align := "left"
		if f.align == ui.Center {
			align = "center"
		} else if f.align == ui.End {
			align = "right"
		} else if f.justify {
			align = "both"
		}
		return officeStyle{bold: f.span.Weight >= theme.WeightTitle, italic: f.span.Italic, under: f.span.Underline, strike: f.span.Strikethrough, align: align, color: wordVal(pr, "color"), font: pr.Child("rFonts").Attr("ascii"), size: int(f.span.Size*.75 + .5)}
	}
	align := map[string]string{"ctr": "center", "r": "right", "just": "both", "l": "left"}[pp.Attr("algn")]
	if align == "" {
		align = "left"
	}
	if pr == nil {
		pr = pp.Child("defRPr")
	}
	state := officeStyle{bold: slideOn(pr.Attr("b")), italic: slideOn(pr.Attr("i")), under: pr.Attr("u") != "" && pr.Attr("u") != "none", strike: pr.Attr("strike") != "" && pr.Attr("strike") != "noStrike", align: align, font: pr.Child("latin").Attr("typeface"), color: pr.Child("solidFill").Child("srgbClr").Attr("val"), size: wordInt(pr, "sz") / 100}
	deck := v.content.(*slideDeck)
	page := &deck.pages[deck.current]
	if page.canvas == nil {
		page.canvas = deck.layout(page.root)
	}
	for _, shape := range page.canvas.shapes {
		for _, para := range shape.paragraphs {
			if para.node != p {
				continue
			}
			span := para.base
			pos := 0
			for _, r := range para.runs {
				pos += utf8.RuneCountInString(v.runText(r.node))
				span = r.span
				if pos > v.format.start || v.format.start == v.format.end {
					break
				}
			}
			state.bold = span.Weight >= theme.WeightTitle
			state.italic, state.under, state.strike = span.Italic, span.Underline, span.Strikethrough
			if state.size == 0 {
				state.size = int(span.Size + .5)
			}
			if para.align == ui.Center {
				state.align = "center"
			} else if para.align == ui.End {
				state.align = "right"
			}
			return state
		}
	}
	return state
}

func (s *TabSurface) officeFormat(key, value string) {
	v := s.office
	p := v.selected
	if p == nil || !v.pkg.Editable(p) {
		return
	}
	start, end := v.format.start, v.format.end
	if v.active != p {
		start, end = 0, 0
	}
	if key == "sz" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 6 || n > 400 {
			return
		}
		if _, word := v.content.(*wordDocument); word {
			n *= 2
		} else {
			n *= 100
		}
		value = strconv.Itoa(n)
	}
	if v.layout != nil {
		return
	}
	s.queueOfficeLayout(nil, func(_ officeContent) {
		if v.selected != nil && start < end {
			v.active, v.value, v.focus = v.selected, v.text(v.selected), true
			v.format.start, v.format.end = start, end
		}
	})
	if v.layout != nil {
		v.layout.format = func(e *office.Editor, anchor *office.Node) { e.Format(anchor, start, end, key, value) }
	}
}

func (v *officeView) menuButton(c *ui.Context, id string, icon icons.Icon, title string, disabled bool, items func() []bui.MenuItemSpec) {
	f := &v.format
	button := bui.IconButton(c, icon, bui.IconButtonOptions{ID: id, Label: title, Tooltip: title, Size: theme.HeightCompact, Disabled: disabled, Active: f.menu == id}).KeepFocus()
	if button.Clicked() {
		if f.menu == id {
			f.menu = ""
		} else {
			f.menu = id
			f.cursor = -1
		}
		c.Invalidate()
	}
	if f.menu != id || disabled {
		return
	}
	closeMenu := func() { f.menu = ""; c.Invalidate() }
	rows := items()
	for i, r := range rows {
		if r.OnClick != nil {
			rows[i].OnClick = func() { closeMenu(); r.OnClick() }
		}
	}
	bui.WithMenuScale(1, func() {
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: id + "-menu", Spec: bui.PlaceBelow(button.Bounds()), Width: bui.MenuPx(198), Items: rows, Cursor: &f.cursor, RevealCursor: &f.reveal, OnClose: closeMenu})
	})
}

type officeFormatAction struct {
	key, value string
	icon       icons.Icon
	name       string
	active     bool
}

func (s *TabSurface) renderOfficeFormat(c *ui.Context, width float32) {
	v := s.office
	disabled := v.selected == nil || !v.pkg.Editable(v.selected)
	state := v.properties()
	toggle := func(b bool) string {
		if b {
			return "0"
		}
		return "1"
	}
	actions := []officeFormatAction{
		{"b", toggle(state.bold), icons.TbBold, theme.Tr("加粗", "Bold"), state.bold},
		{"i", toggle(state.italic), icons.TbItalic, theme.Tr("斜体", "Italic"), state.italic},
		{"u", toggle(state.under), icons.TbUnderline, theme.Tr("下划线", "Underline"), state.under},
		{"align", "left", icons.AlignLeft, theme.Tr("左对齐", "Align left"), state.align == "left"},
		{"align", "center", icons.AlignCenter, theme.Tr("居中对齐", "Center"), state.align == "center"},
		{"align", "right", icons.AlignRight, theme.Tr("右对齐", "Align right"), state.align == "right"},
		{"strike", toggle(state.strike), icons.TbStrike, theme.Tr("删除线", "Strikethrough"), state.strike},
	}
	count := 0
	if width >= 140 {
		count = 3
	}
	if width >= 245 {
		count = 6
	}
	if width >= 375 {
		count = 7
	}
	if width >= 335 && disabled {
		ui.Text(c, theme.Tr("字号", "Size")).Width(46).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary).SingleLine()
	} else if width >= 335 {
		var options []bui.SelectOption
		for _, sz := range officeSizes() {
			options = append(options, bui.SelectOption{Value: sz, Label: sz})
		}
		value := strconv.Itoa(state.size)
		if state.size > 0 && !slices.Contains(officeSizes(), value) {
			options = append(options, bui.SelectOption{Value: value, Label: value})
		}
		d := &v.format.size
		d.Borderless, d.FitTrigger, d.MenuWidth = true, true, 86
		if bui.DropdownSelect(c, "office-font-size", &value, options, d, theme.Tr("字号", "Size")) {
			s.officeFormat("sz", value)
		}
	}
	for i, a := range actions[:count] {
		if i == 3 {
			bui.VDivider(c, theme.LineSmall)
		}
		label := a.name
		if disabled {
			label = theme.Tr("选择文字后", "Select text to ") + a.name
		}
		if bui.IconButton(c, a.icon, bui.IconButtonOptions{ID: "office-style-" + a.key + "-" + strconv.Itoa(i), Label: a.name, Tooltip: label, Active: a.active, Disabled: disabled, Size: theme.HeightCompact}).KeepFocus().Clicked() {
			s.officeFormat(a.key, a.value)
		}
	}
	colors := func() []bui.MenuItemSpec {
		var rows []bui.MenuItemSpec
		for _, v := range [][3]string{{"1E2530", "墨黑", "Ink"}, {"FFFFFF", "白色", "White"}, {"64748B", "灰色", "Slate"}, {"B83538", "红色", "Red"}, {"D06A1C", "橙色", "Orange"}, {"147360", "绿色", "Green"}, {"225EBD", "蓝色", "Blue"}, {"7341A8", "紫色", "Purple"}} {
			col, _ := theme.ParseHexColor("#" + v[0])
			rows = append(rows, bui.MenuItemSpec{ID: "ink-" + v[0], Label: theme.Tr(v[1], v[2]), Checked: strings.EqualFold(state.color, v[0]), CustomIcon: func(c *ui.Context, size float32, _ theme.IconColors) {
				ui.Box(c).Size(size, size).Radius(theme.RadiusXS).Background(col).Border(1, theme.Ocean().BtnBorder)
			}, OnClick: func() { s.officeFormat("color", v[0]) }})
		}
		return rows
	}
	if width >= 170 {
		v.menuButton(c, "office-ink", icons.TbPalette, theme.Tr("文字颜色", "Text color"), disabled, colors)
	}
	v.menuButton(c, "office-font", icons.TbType, theme.Tr("文字与段落格式", "Text and paragraph formatting"), disabled, func() []bui.MenuItemSpec {
		var rows []bui.MenuItemSpec
		separate := func() {
			if len(rows) > 0 {
				rows = append(rows, bui.MenuItemSpec{Separator: true})
			}
		}
		for i, a := range actions[count:] {
			rows = append(rows, bui.MenuItemSpec{ID: "format-" + strconv.Itoa(i), Label: a.name, Icon: &a.icon, Checked: a.active, OnClick: func() { s.officeFormat(a.key, a.value) }})
		}
		if _, word := v.content.(*wordDocument); word {
			rows = append(rows, bui.MenuItemSpec{ID: "justify", Label: theme.Tr("两端对齐", "Justify"), Checked: state.align == "both", OnClick: func() { s.officeFormat("align", "both") }})
		} else {
			for _, n := range []int{100, 125, 150, 200} {
				rows = append(rows, bui.MenuItemSpec{ID: "space-" + strconv.Itoa(n), Label: theme.Tr("行距 ", "Line spacing ") + strconv.Itoa(n) + "%", OnClick: func() { s.officeFormat("spacing", strconv.Itoa(n*1000)) }})
			}
		}
		separate()
		for _, font := range []string{"PingFang SC", "Microsoft YaHei", "SimSun", "Arial", "Calibri", "Georgia", "Times New Roman"} {
			rows = append(rows, bui.MenuItemSpec{ID: "font-" + font, Label: font, Checked: state.font == font, OnClick: func() { s.officeFormat("font", font) }})
		}
		if width < 170 {
			separate()
			rows = append(rows, colors()...)
		}
		if width < 335 {
			separate()
			for _, sz := range officeSizes() {
				rows = append(rows, bui.MenuItemSpec{ID: "size-" + sz, Label: sz + " pt", Checked: strconv.Itoa(state.size) == sz, OnClick: func() { s.officeFormat("sz", sz) }})
			}
		}
		return rows
	})
}

func officeSizes() []string {
	return []string{"8", "9", "10", "11", "12", "14", "16", "18", "20", "22", "24", "28", "32", "36", "40", "44", "48", "54", "60", "72", "96"}
}
