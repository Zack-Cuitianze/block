package app

import (
	"slices"
	"strconv"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (w *wordDocument) tools(c *ui.Context, s *TabSurface, width float32) {
	if s.office.pkg.ReadOnly || s.office.legacy {
		return
	}
	tip := theme.Tr("段落与页面布局", "Paragraph and page layout")
	button := bui.IconButton(c, icons.Sliders, bui.IconButtonOptions{ID: "word-layout", Tooltip: tip, Label: tip, Active: w.menu, Size: theme.HeightCompact}).KeepFocus()
	if button.Clicked() {
		w.menu = !w.menu
		w.menuCursor = -1
	}
	if !w.menu && !w.confirm {
		return
	}
	p := s.office.selected
	idx, selected := w.anchor[p]
	if !selected {
		p = nil
	}
	if w.confirm {
		yes, _ := bui.ConfirmDialog(c, &w.confirm, bui.ConfirmDialogOptions{
			ID: "word-delete", Title: theme.Tr("删除此段落？", "Delete this paragraph?"),
			Description:  theme.Tr("段落中的文字和图片也会删除。", "Text and pictures in this paragraph will also be removed."),
			ConfirmLabel: theme.Tr("删除", "Delete"), Danger: true})
		if yes && w.canDelete(s, p) {
			s.queueOfficeLayout(func(e *office.Editor) { e.Delete(p) }, nil)
		}
		return
	}
	var items []bui.MenuItemSpec
	closeMenu := func() { w.menu = false; c.Invalidate() }
	add := func(label string, checked bool, fn func()) {
		items = append(items, bui.MenuItemSpec{ID: "word-layout-" + strconv.Itoa(len(items)), Label: label, Checked: checked, OnClick: func() { closeMenu(); fn() }})
	}
	separator := func() { items = append(items, bui.MenuItemSpec{Separator: true}) }
	var block *office.Node
	section := w.body.Child("sectPr")
	if selected {
		block = w.rows[idx].block
		section = w.rows[idx].section
		if w.rows[idx].running() && w.editPage >= 0 && w.editPage < len(w.pages) {
			section = w.pages[w.editPage].section
		}
	}
	if selected && block.Parent() == w.body && w.picked != nil && w.rows[idx].para == p && s.office.pkg.Editable(p) && slices.Contains(p.Descendants("drawing"), w.picked) {
		g, ok := wordGraphicFor(w.picked, w.width, w.pickedScale)
		if ok && g.frame != nil && !wordOnAttr(g.frame, "locked") {
			for _, item := range []struct{ key, label string }{
				{"wrapSquare", theme.Tr("四周环绕", "Square wrapping")},
				{"wrapTight", theme.Tr("紧密环绕", "Tight wrapping")},
				{"wrapThrough", theme.Tr("穿越环绕", "Through wrapping")},
				{"wrapTopAndBottom", theme.Tr("上下环绕", "Top and bottom wrapping")},
				{"wrapNone", theme.Tr("不环绕", "No wrapping")},
			} {
				active := g.frame.Child(item.key) != nil
				add(item.label, active, func() {
					if active {
						return
					}
					w.changeWrap(s, g, item.key, "")
				})
			}
			if mode := wordWrapping(g.frame); mode != nil && mode.Attr("wrapText") != "" {
				separator()
				for _, side := range []struct{ key, label string }{
					{"bothSides", theme.Tr("文字在两侧", "Text on both sides")},
					{"left", theme.Tr("文字只在左侧", "Text on the left")},
					{"right", theme.Tr("文字只在右侧", "Text on the right")},
					{"largest", theme.Tr("文字在较宽一侧", "Text on the larger side")},
				} {
					active := mode.Attr("wrapText") == side.key
					add(side.label, active, func() {
						if !active {
							w.changeWrap(s, g, mode.Local, side.key)
						}
					})
				}
			}
			separator()
		}
	}
	if selected && block.Local == "tbl" && block.Parent() == w.body && w.rows[idx].first && !s.office.pkg.ComplexFieldCrossing(block) {
		if first := block.Child("tr"); first != nil {
			enabled := wordOn(first.Child("trPr").Child("tblHeader"))
			add(theme.Tr("跨页重复表头", "Repeat header row"), enabled, func() {
				s.queueOfficeLayout(func(e *office.Editor) {
					pr := e.Ensure(first, "w:trPr", "tc", "sdt")
					e.SetAttr(e.Ensure(pr, "w:tblHeader", "tblCellSpacing", "jc", "hidden", "trPrChange"), "w:val", strconv.FormatBool(!enabled))
				}, nil)
			})
			separator()
		}
	}
	if (block == nil || block.Parent() == w.body) && w.canInsertParagraph(s, block) {
		add(theme.Tr("插入段落", "Insert paragraph"), false, func() { w.addParagraph(s, block) })
	}
	if p != nil && s.office.pkg.Editable(p) {
		if w.canDelete(s, p) {
			add(theme.Tr("删除段落", "Delete paragraph"), false, func() { w.confirm = true })
			items[len(items)-1].Danger = true
		}
		if p.Parent() == w.body {
			enabled := wordOn(p.Child("pPr").Child("pageBreakBefore"))
			add(theme.Tr("段前分页", "Page break before"), enabled, func() {
				s.queueOfficeLayout(func(e *office.Editor) {
					pr := e.Ensure(p, "w:pPr", "r", "hyperlink", "bookmarkStart", "sdt", "fldSimple")
					flag := e.Ensure(pr, "w:pageBreakBefore", "numPr", "spacing", "ind", "jc", "rPr", "sectPr")
					e.SetAttr(flag, "w:val", strconv.FormatBool(!enabled))
				}, nil)
			})
		}
		separator()
		spacing := p.Child("pPr").Child("spacing")
		current := w.format(p, w.width, 1, w.rows[idx].para == nil, w.rows[idx].aside != "")
		for _, choice := range []struct {
			line  int
			label string
		}{
			{240, theme.Tr("单倍行距", "Single line spacing")},
			{360, theme.Tr("1.5 倍行距", "1.5 line spacing")},
			{480, theme.Tr("双倍行距", "Double line spacing")},
		} {
			add(choice.label, wordInt(spacing, "line") == choice.line && spacing.Attr("lineRule") == "auto", func() {
				s.queueOfficeLayout(func(e *office.Editor) {
					pr := e.Ensure(p, "w:pPr", "r", "hyperlink", "bookmarkStart", "sdt", "fldSimple")
					sp := e.Ensure(pr, "w:spacing", "ind", "jc", "rPr", "sectPr")
					e.SetAttr(sp, "w:lineRule", "auto")
					e.SetAttr(sp, "w:line", strconv.Itoa(choice.line))
				}, nil)
			})
		}
		for _, change := range []struct {
			key   string
			delta int
			label string
		}{
			{"before", 120, theme.Tr("增加段前间距", "Increase space before")},
			{"after", 120, theme.Tr("增加段后间距", "Increase space after")},
			{"space", 0, theme.Tr("清除段前段后间距", "Remove paragraph spacing")},
			{"left", 360, theme.Tr("增加缩进", "Increase indent")},
			{"left", -360, theme.Tr("减少缩进", "Decrease indent")},
		} {
			add(change.label, false, func() {
				s.queueOfficeLayout(func(e *office.Editor) {
					pr := e.Ensure(p, "w:pPr", "r", "hyperlink", "bookmarkStart", "sdt", "fldSimple")
					if change.key == "left" {
						indent := e.Ensure(pr, "w:ind", "jc", "rPr", "sectPr")
						n := max(wordInt(indent, "left"), wordInt(indent, "start"), int(current.left*15+.5))
						e.RemoveAttr(indent, "w:start")
						e.RemoveAttr(indent, "w:leftChars")
						e.SetAttr(indent, "w:left", strconv.Itoa(max(0, min(n+change.delta, 5400))))
					} else {
						sp := e.Ensure(pr, "w:spacing", "ind", "jc", "rPr", "sectPr")
						for _, key := range []string{"before", "after"} {
							if change.key != key && change.key != "space" {
								continue
							}
							e.RemoveAttr(sp, "w:"+key+"Autospacing")
							e.RemoveAttr(sp, "w:"+key+"Lines")
							n := 0
							if change.delta != 0 {
								base := current.before
								if key == "after" {
									base = current.after
								}
								n = min(2880, int(base*15+.5)+change.delta)
							}
							e.SetAttr(sp, "w:"+key, strconv.Itoa(n))
						}
					}
				}, nil)
			})
		}
	}
	if len(items) > 0 {
		separator()
	}
	size := section.Child("pgSz")
	wide := size.Attr("orient") == "landscape" || wordInt(size, "w") > wordInt(size, "h")
	setPaper := func(x, y int, horizontal bool) {
		s.queueOfficeLayout(func(e *office.Editor) {
			sec := section
			if sec == nil {
				sec = e.Ensure(w.body, "w:sectPr")
			}
			paper := e.Ensure(sec, "w:pgSz", "pgMar", "paperSrc", "pgBorders", "lnNumType", "pgNumType", "cols", "docGrid", "sectPrChange")
			if x <= 0 || y <= 0 {
				x, y = 12240, 15840
			}
			orientation := "portrait"
			if horizontal {
				orientation = "landscape"
			}
			if x > y != horizontal {
				x, y = y, x
			}
			e.SetAttr(paper, "w:orient", orientation)
			e.SetAttr(paper, "w:w", strconv.Itoa(x))
			e.SetAttr(paper, "w:h", strconv.Itoa(y))
			e.RemoveAttr(paper, "w:code")
		}, nil)
	}
	add(theme.Tr("纵向纸张", "Portrait"), !wide, func() { setPaper(wordInt(size, "w"), wordInt(size, "h"), false) })
	add(theme.Tr("横向纸张", "Landscape"), wide, func() { setPaper(wordInt(size, "w"), wordInt(size, "h"), true) })
	add(theme.Tr("A4 纸张", "A4 paper"), false, func() { setPaper(11906, 16838, wide) })
	add(theme.Tr("Letter 纸张", "Letter paper"), false, func() { setPaper(12240, 15840, wide) })
	separator()
	count := len(wordColumns(section, wordPaperFor(section, w.width, 1)))
	for i, label := range []string{theme.Tr("单栏", "One column"), theme.Tr("双栏", "Two columns"), theme.Tr("三栏", "Three columns")} {
		add(label, count == i+1, func() {
			if count == i+1 {
				return
			}
			s.queueOfficeLayout(func(e *office.Editor) {
				sec := section
				if sec == nil {
					sec = e.Ensure(w.body, "w:sectPr")
				}
				cols := e.Ensure(sec, "w:cols", "formProt", "vAlign", "noEndnote", "titlePg", "textDirection", "bidi", "rtlGutter", "docGrid", "printerSettings", "sectPrChange")
				for _, col := range cols.All("col") {
					e.Delete(col)
				}
				e.SetAttr(cols, "w:num", strconv.Itoa(i+1))
				e.SetAttr(cols, "w:equalWidth", "1")
				if cols.Attr("space") == "" {
					e.SetAttr(cols, "w:space", "720")
				}
			}, nil)
		})
	}
	separator()
	for _, m := range []struct {
		n     int
		label string
	}{
		{720, theme.Tr("窄页边距", "Narrow margins")},
		{1440, theme.Tr("普通页边距", "Normal margins")},
		{1800, theme.Tr("宽页边距", "Wide margins")},
	} {
		add(m.label, false, func() {
			s.queueOfficeLayout(func(e *office.Editor) {
				sec := section
				if sec == nil {
					sec = e.Ensure(w.body, "w:sectPr")
				}
				margin := e.Ensure(sec, "w:pgMar", "paperSrc", "pgBorders", "lnNumType", "pgNumType", "cols", "docGrid", "sectPrChange")
				for _, k := range []string{"top", "left", "bottom", "right"} {
					e.SetAttr(margin, "w:"+k, strconv.Itoa(m.n))
				}
				for _, k := range []string{"header", "footer"} {
					if margin.Attr(k) == "" {
						e.SetAttr(margin, "w:"+k, "720")
					}
				}
				if margin.Attr("gutter") == "" {
					e.SetAttr(margin, "w:gutter", "0")
				}
			}, nil)
		})
	}
	bui.WithMenuScale(1, func() {
		bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: "word-page-menu", Spec: bui.PlaceBelow(button.Bounds()), Width: bui.MenuPx(226), Items: items, Cursor: &w.menuCursor, RevealCursor: &w.menuReveal, OnClose: closeMenu})
	})
}

func (w *wordDocument) canDelete(s *TabSurface, p *office.Node) bool {
	if p == nil || p.Parent() != w.body || !s.office.pkg.Editable(p) || p.Child("pPr").Child("sectPr") != nil {
		return false
	}
	// Range endpoints and references can belong to content outside the paragraph.
	for _, key := range []string{"bookmarkStart", "bookmarkEnd", "commentRangeStart", "commentRangeEnd", "commentReference", "footnoteReference", "endnoteReference", "permStart", "permEnd"} {
		if p.Find(key) != nil {
			return false
		}
	}
	return true
}

func (w *wordDocument) canInsertParagraph(s *TabSurface, block *office.Node) bool {
	before := w.body.Child("sectPr")
	if block != nil {
		before = wordNext(block)
	}
	pkg := s.office.pkg
	if before == nil {
		return !pkg.ComplexFieldAfter(w.body)
	}
	return !pkg.ComplexFieldBefore(before)
}

func (w *wordDocument) addParagraph(s *TabSurface, block *office.Node) {
	if !w.canInsertParagraph(s, block) {
		return
	}
	before := w.body.Child("sectPr")
	if block != nil {
		before = wordNext(block)
	}
	pos := len(w.body.Children)
	if before != nil {
		pos = slices.Index(w.body.Children, before)
	}
	s.queueOfficeLayout(func(e *office.Editor) {
		e.Insert(w.body, before, "w:p")
	}, func(content officeContent) {
		doc, ok := content.(*wordDocument)
		if !ok || pos < 0 || pos >= len(doc.body.Children) {
			return
		}
		p := doc.body.Children[pos]
		if p.Local == "p" {
			s.office.selected, s.office.next = p, p
			doc.reveal(p)
		}
	})
}
