package app

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type slideEffect struct {
	id              string
	exit, appear    bool
	start, duration time.Duration
}
type slidePreview struct {
	page    *office.Node
	start   time.Time
	effects []slideEffect
	fade    bool
	confirm bool
}

func (w *slideDeck) pageTools(c *ui.Context, s *TabSurface, width float32) {
	v := s.office
	preview := &v.show
	if v.playing {
		if preview.page != w.pages[w.current].root {
			w.startPreview(c, v)
		}
		if officeButton(c, "ppt-stop", icons.Close, theme.Tr("退出预览", "Stop preview")) || c.Shortcut(0, ui.KeyEscape) {
			v.playing = false
			c.Invalidate()
		}
		if width > 395 {
			ui.Text(c, theme.Tr("动画预览", "Animation preview")).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
			if officeButton(c, "ppt-replay", icons.Refresh, theme.Tr("重新播放", "Replay")) {
				w.startPreview(c, v)
			}
		}
		if c.Shortcut(0, ui.KeyRight) {
			w.navigate(c, s, w.current+1)
		}
		if c.Shortcut(0, ui.KeyLeft) {
			w.navigate(c, s, w.current-1)
		}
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
		page := w.pages[w.current].root
		ids, editable := v.pkg.FadeSequence(page)
		o := w.selectedObject()
		label := theme.Tr("为对象添加淡入", "Fade in object")
		if !editable {
			label = theme.Tr("原动画仅可预览", "Preview existing effects only")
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
		add("ppt-fade", name, locked, func() { w.transition(s, true) })
		add("ppt-no-effect", theme.Tr("取消切换效果", "Remove transition"), locked || page.Child("transition") == nil, func() { w.transition(s, false) })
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
	for _, n := range page.Descendants("transition") {
		if n.Parent() != page || n.Find("sndAc") != nil {
			return true
		}
	}
	return false
}
func (w *slideDeck) transition(s *TabSurface, fade bool) {
	page := w.pages[w.current].root
	s.queueOfficeLayout(func(e *office.Editor) {
		t := page.Child("transition")
		if protectedTransition(page) {
			e.Fail(errors.New(theme.Tr("请在 PowerPoint 中编辑声音或兼容模式切换效果。", "Edit sound or compatibility transitions in PowerPoint.")))
			return
		}
		if !fade {
			e.Delete(t)
			return
		}
		t = e.Ensure(page, "p:transition", "timing", "extLst")
		for _, child := range t.Children {
			if child.Local != "extLst" {
				e.Delete(child)
			}
		}
		e.Insert(t, t.Child("extLst"), "p:fade")
	}, nil)
}

func (w *slideDeck) startPreview(c *ui.Context, v *officeView) {
	w.mode = 0
	v.playing = true
	root := w.pages[w.current].root
	v.selected = nil
	v.show = slidePreview{start: c.Now(), page: root, fade: root.Child("transition").Child("fade") != nil}
	var elapsed time.Duration
	for _, n := range root.Child("timing").Descendants("cTn") {
		kind := n.Attr("presetClass")
		if kind != "entr" && kind != "exit" {
			continue
		}
		if len(v.show.effects) >= 256 {
			break
		}
		id := n.Find("spTgt").Attr("spid")
		if id == "" {
			continue
		}
		effect := n.Find("animEffect")
		dur, _ := strconv.Atoi(effect.Find("cTn").Attr("dur"))
		if dur <= 0 {
			dur = 400
		}
		duration := time.Duration(min(5000, dur)) * time.Millisecond
		v.show.effects = append(v.show.effects, slideEffect{id: id, exit: kind == "exit", appear: effect == nil, start: elapsed, duration: duration})
		elapsed += duration
	}
	c.Invalidate()
}
func (s *TabSurface) slideObjectOpacity(c *ui.Context, n *office.Node) float32 {
	if !s.office.playing {
		return 1
	}
	p := &s.office.show
	elapsed := c.Now().Sub(p.start)
	alpha := float32(1)
	if p.fade && elapsed < 500*time.Millisecond {
		c.AnimationFrame()
		alpha = max(0, float32(elapsed)/float32(500*time.Millisecond))
	}
	if len(p.effects) == 0 {
		return alpha
	}
	id := n.Find("cNvPr").Attr("id")
	opacity, seen := float32(1), false
	for _, fx := range p.effects {
		if fx.id != id {
			continue
		}
		if elapsed < fx.start {
			c.AnimationFrame()
			if !seen && !fx.exit {
				opacity = 0
			}
			break
		}
		seen = true
		progress := float32(elapsed-fx.start) / float32(fx.duration)
		if progress < 1 {
			c.AnimationFrame()
		}
		if fx.appear && progress > 0 {
			progress = 1
		}
		if fx.exit {
			progress = 1 - progress
		}
		opacity = max(0, min(1, progress))
		if elapsed < fx.start+fx.duration {
			break
		}
	}
	return min(alpha, opacity)
}
