package app

import (
	"errors"
	"slices"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (w *slideDeck) pageTools(c *ui.Context, s *TabSurface, width float32) {
	v := s.office
	preview := &v.show
	if v.playing {
		w.previewTools(c, s, width)
		return
	}
	if v.pkg.ReadOnly {
		if officeButton(c, "ppt-preview", icons.FileSlides, theme.Tr("预览动画", "Preview animations")) {
			w.startPreview(c, v)
		}
		return
	}
	if preview.confirm {
		ok, _ := bui.ConfirmDialog(c, &preview.confirm, bui.ConfirmDialogOptions{
			ID: "office-remove-page", Title: theme.Tr("删除这张幻灯片？", "Delete this slide?"),
			Description:  theme.Tr("本页的对象和备注也会移除。", "Objects and notes on this slide will be removed."),
			ConfirmLabel: theme.Tr("删除", "Delete"), Danger: true})
		if ok {
			w.editPage(s, true)
		}
		return
	}
	v.menuButton(c, "office-pages", icons.FileSlides, theme.Tr("幻灯片与动画", "Slides and animations"), false, func() []bui.MenuItemSpec {
		var items []bui.MenuItemSpec
		add := func(id, title string, disabled bool, fn func()) {
			items = append(items, bui.MenuItemSpec{ID: id, Label: title, Disabled: disabled, OnClick: fn})
		}
		add("ppt-preview", theme.Tr("预览动画", "Preview animations"), false, func() {
			if s.finishOfficeEdit() {
				w.startPreview(c, v)
			}
		})
		add("ppt-timeline", theme.Tr("动画窗格", "Animation pane"), false, func() {
			w.mode = 0
			w.panel.open = true
			c.Invalidate()
		})
		page := w.pages[w.current].root
		ids, editable := v.pkg.FadeSequence(page)
		o := w.selectedObject()
		label := theme.Tr("为对象添加淡入", "Fade in object")
		if !editable {
			label = theme.Tr("在动画窗格调整原时序", "Adjust timing in the animation pane")
		} else if o != nil && slices.Contains(ids, o.id) {
			label = theme.Tr("移除此对象的淡入", "Remove object fade")
		} else if o == nil {
			label = theme.Tr("选中对象后添加淡入", "Select an object to fade in")
		}
		add("ppt-object-fade", label, !editable || o == nil, func() {
			s.queueOfficeLayout(func(e *office.Editor) { e.ToggleFade(page, o.id) }, nil)
		})
		locked := protectedTransition(page)
		name := theme.Tr("淡入切换", "Fade transition")
		if locked {
			name = theme.Tr("原切换效果受保护", "Protected transition")
		}
		add("ppt-fade", name, locked, func() { w.transition(s, "fade", "") })
		add("ppt-no-effect", theme.Tr("取消切换效果", "Remove transition"), locked || page.Child("transition") == nil, func() { w.transition(s, "", "") })
		items = append(items, bui.MenuItemSpec{Separator: true})
		add("ppt-new", theme.Tr("新建幻灯片", "New slide"), false, func() { w.editPage(s, false) })
		add("ppt-delete", theme.Tr("删除幻灯片…", "Delete slide…"), len(w.pages) < 2, func() { preview.confirm = true })
		items[len(items)-1].Danger = true
		return items
	})
}

func (w *slideDeck) editPage(s *TabSurface, remove bool) {
	current := w.current
	s.queueOfficeLayout(func(e *office.Editor) {
		if err := e.ChangeSlide(current, remove); err != nil {
			e.Fail(errors.New(theme.Tr("无法安全修改此页。请检查引用、分节或自定义放映。", "Cannot safely change this slide. Check links, sections or custom shows.")))
		}
	}, func(content officeContent) {
		d := content.(*slideDeck)
		if !remove {
			current++
		}
		d.selectPage(min(current, len(d.pages)-1))
		d.mode = 0
		d.clearObject()
		s.office.selected = nil
	})
}

func protectedTransition(page *office.Node) bool {
	if len(page.All("transition")) > 1 {
		return true
	}
	for _, n := range page.Descendants("transition") {
		if n.Space != page.Space || n.Parent() != page || n.Find("sndAc") != nil || n.Find("extLst") != nil {
			return true
		}
		for _, child := range n.Children {
			switch child.Local {
			case "blinds", "checker", "circle", "dissolve", "comb", "cover", "cut", "diamond", "fade",
				"newsflash", "plus", "pull", "push", "random", "randomBar", "split", "strips", "wedge", "wheel", "wipe", "zoom":
			default:
				return true
			}
			if child.Space != page.Space || len(child.Children) > 0 {
				return true
			}
		}
		if len(n.Children) > 1 {
			return true
		}
	}
	return false
}
