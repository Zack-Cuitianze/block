package app

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (s *TabSurface) renderOffice(c *ui.Context) {
	v := s.office
	if s.shortcutsAllowed && !c.FocusTakesText() && v.active == nil {
		switch {
		case c.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Cmd, ui.KeyY):
			s.officeHistory(true)
		case c.Shortcut(ui.Cmd, ui.KeyZ):
			s.officeHistory(false)
		}
	}
	ui.Column(c.Key("office:" + s.Path)).Fill().MinWidth(0).Clip().Background(theme.Ocean().Paper).Children(func() {
		s.renderOfficeTools(c)
		v.content.render(c, s)
	})
	// Finish handling input before replacing an editor or moving to another page.
	if v.cancel {
		v.endEdit()
		s.setSourceSaveStatus("")
		c.Invalidate()
	}
	if v.submit || v.next != nil {
		next := v.next
		v.next, v.submit = nil, false
		if s.finishOfficeEdit() && next != nil && v.pkg.Editable(next) {
			v.active, v.value, v.focus = next, v.text(next), true
			v.inlineActions = false
			v.find.open = false
		}
		c.Invalidate()
	}
}

func (v *officeView) paragraph(c *ui.Context, p *office.Node) ui.Element {
	el := ui.Column(c.Key(fmt.Sprintf("office-para-%p", p))).Radius(theme.RadiusSM)
	if v.active == p {
		el.Background(theme.Ocean().Accent.Alpha(0.12))
		return el
	}
	selected := v.find.open && p == v.find.match()
	if !v.pkg.Editable(p) {
		return bui.ListRowSurface(el, selected, false)
	}
	label := structureExcerpt(v.text(p))
	if label == "" {
		label = theme.Tr("空段落", "Empty paragraph")
	}
	el.Role(ui.RoleButton).Label(label).Focusable().Cursor(ui.CursorPointer)
	bui.ListRowSurface(el, selected, el.Hovered())
	if el.Clicked() {
		v.next = p
	}
	return el
}

func (v *officeView) editor(c *ui.Context, p *office.Node) {
	row := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space4)
	row.Children(func() {
		lines := min(5, 1+strings.Count(v.value, "\n")+utf8.RuneCountInString(v.value)/max(12, int(row.LayoutBounds().W/theme.FontBody)))
		field := bui.TextArea(c, &v.value, bui.TextAreaOptions{
			ID: fmt.Sprintf("office-input-%p", p), Label: theme.Tr("编辑段落", "Edit paragraph"),
			Height: float32(lines)*theme.LineBody + 2*theme.InputMultiLinePadY,
		}).Grow(1).MinWidth(0)
		field.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEscape && k.Mods == 0:
				v.cancel = true
			case k.Key == ui.KeyEnter && k.Mods == 0, k.Key == ui.KeyS && k.Mods == ui.Cmd:
				v.value, v.submit = k.Text(), true
			default:
				return false
			}
			return true
		}))
		if v.focus {
			end := utf8.RuneCountInString(v.value)
			field.Focus().SetTextSelection(end, end).ScrollIntoView()
			v.focus = false
		}
		v.dirty.Store(v.value != v.text(p))
		v.inlineActions = row.LayoutBounds().W >= theme.HeightControl*5
		if v.inlineActions {
			if officeButton(c, "office-save", icons.Check, theme.Tr("保存修改", "Save changes")) {
				v.submit = true
			}
			if officeButton(c, "office-cancel", icons.Close, theme.Tr("取消编辑", "Cancel editing")) {
				v.cancel = true
			}
		}
	})
}

func officeButton(c *ui.Context, id string, glyph icons.Icon, tip string) bool {
	return bui.IconButton(c, glyph, bui.IconButtonOptions{ID: id, Tooltip: tip, Label: tip, Size: theme.HeightCompact}).KeepFocus().Clicked()
}

func (s *TabSurface) renderOfficeTools(c *ui.Context) {
	v := s.office
	pal := theme.Ocean()
	bar := ui.Row(c.Key("office-tools")).FillWidth().Shrink(0).Height(theme.HeightControl + theme.Space4).PaddingX(theme.Space8).Gap(theme.Space4).AlignItems(ui.Center).Clip()
	bar.Children(func() {
		width := bar.LayoutBounds().W
		if width == 0 {
			if !v.awaitingLayout {
				c.AnimationFrame()
			}
			v.awaitingLayout = true
			width, _ = c.Size()
			width = min(width, theme.EditorStandardWidth)
		} else {
			v.awaitingLayout = false
		}
		if v.find.open {
			v.renderFind(c, width)
			return
		}
		_, word := v.content.(*wordDocument)
		name, glyph := "PowerPoint", icons.FileSlides
		if word {
			name, glyph = "Word", icons.FileWord
		}
		icons.Duo(c, glyph, theme.IconInline, true)
		ui.Text(c, name).FontSize(theme.FontBody).TextColor(pal.Text).SingleLine()
		hint := theme.Tr("点按文字即可编辑", "Click text to edit")
		if v.pkg.ReadOnly {
			hint = theme.Tr("只读", "Read-only")
		} else if v.active != nil {
			hint = theme.Tr("Enter 保存，Shift + Enter 换行", "Enter to save, Shift + Enter for a line break")
		}
		if width > 540 || v.pkg.ReadOnly {
			bui.VDivider(c, theme.LineSmall)
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
		}
		ui.Box(c).Grow(1)
		if v.active != nil && !v.inlineActions {
			if officeButton(c, "office-apply", icons.Check, theme.Tr("保存段落", "Save paragraph")) {
				v.submit = true
			}
			if officeButton(c, "office-discard", icons.Close, theme.Tr("放弃修改", "Discard changes")) {
				v.cancel = true
			}
		} else if !v.pkg.ReadOnly && width > 300 {
			if bui.ActionButton(c, "office-undo", theme.Tr("撤销", "Undo"), nil, bui.ButtonGhost, v.active != nil || len(v.undo) == 0).Clicked() {
				s.officeHistory(false)
				c.Invalidate()
			}
			if bui.ActionButton(c, "office-redo", theme.Tr("重做", "Redo"), nil, bui.ButtonGhost, v.active != nil || len(v.redo) == 0).Clicked() {
				s.officeHistory(true)
				c.Invalidate()
			}
		}
		if officeButton(c, "office-find", icons.FindSearch, theme.Tr("查找文字", "Find text")) {
			s.OpenFind(false)
			c.Invalidate()
		}
		tip := theme.Tr("可修改普通文字。复杂版式、图表和动画可能无法完整显示，原文件中的对象会保留。", "Edit ordinary text. Complex layouts, charts and animations may look different or be missing in the preview. Original objects are preserved.")
		if v.pkg.ReadOnly {
			tip = theme.Tr("已签名、受保护或启用修订的文件仅可查看。", "Signed, protected or tracked documents are read-only.")
		}
		bui.IconButton(c, icons.HelpCircle, bui.IconButtonOptions{ID: "office-info", Tooltip: tip, Label: tip, Size: theme.HeightCompact})
	})
	bui.Divider(c)
}

type officeFind struct {
	open, focus    bool
	query, scanned string
	hits           []*office.Node
	index, step    int
}

func (f *officeFind) match() *office.Node {
	if len(f.hits) == 0 {
		return nil
	}
	return f.hits[f.index]
}

func (v *officeView) renderFind(c *ui.Context, width float32) {
	f := &v.find

	status := ""
	if f.query != "" {
		status = fmt.Sprintf("%d / %d", min(f.index+1, len(f.hits)), len(f.hits))
	}
	find := bui.TitlebarFind{Query: f.query, Status: status, HasMatches: len(f.hits) > 0,
		Previous: func() { f.step = -1 }, Next: func() { f.step = 1 }, Close: func() { f.open = false },
		RenderInput: func(w float32) {
			frame, in := bui.TextInput(c, &f.query, bui.TextInputOptions{ID: "office-query", Label: theme.Tr("查找文字", "Find text"), Placeholder: theme.Tr("查找文字", "Find text")})
			frame.Width(w)
			if f.focus {
				in.Focus().SetTextSelection(0, utf8.RuneCountInString(f.query))
				f.focus = false
			}
			in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEscape:
					f.open = false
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
		},
	}
	find.Width(c, width, width, 0)
	find.Render(c, true, max(0, width-2*theme.Space8))
	if f.scanned != f.query {
		f.scanned = f.query
		f.hits = nil
		f.index = 0
		if q := strings.ToLower(f.query); q != "" {
			for _, p := range v.content.paragraphs() {
				if strings.Contains(strings.ToLower(v.text(p)), q) {
					f.hits = append(f.hits, p)
				}
			}
		}
		if p := f.match(); p != nil {
			v.content.reveal(p)
		}
		c.Invalidate()
	} else if n := len(f.hits); n > 0 && f.step != 0 {
		f.index = (f.index + f.step + n) % n
		v.content.reveal(f.match())
		c.Invalidate()
	}
	f.step = 0
}
