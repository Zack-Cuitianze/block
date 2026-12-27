package app

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const animationPanelWidth float32 = 246

type slideAnimationPanel struct {
	open     bool
	index    int
	selected string
	controls [8]bui.DropdownSelectState
	list     ui.ListState
}

func (a *slideAnimationPanel) dropdownOpen() bool {
	if a.open {
		for i := range a.controls {
			if a.controls[i].Open {
				return true
			}
		}
	}
	return false
}

func (w *slideDeck) timeline() *office.Timeline {
	p := &w.pages[w.current]
	if p.timeline == nil {
		t := w.pkg.Animations(p.root)
		p.timeline = &t
		p.transitionLocked = protectedTransition(p.root)
	}
	return p.timeline
}

func animationOption(value, zh, en string) bui.SelectOption {
	return bui.SelectOption{Value: value, Label: theme.Tr(zh, en)}
}

func effectOptions() []bui.SelectOption {
	return []bui.SelectOption{
		animationOption("fade", "淡入", "Fade in"),
		animationOption("fly", "飞入", "Fly in"),
		animationOption("wipe", "擦入", "Wipe in"),
		animationOption("zoom", "缩放进入", "Zoom in"),
		animationOption("appear", "出现", "Appear"),
		animationOption("motion", "运动路径", "Motion path"),
		animationOption("spin", "旋转", "Spin"),
		animationOption("grow", "放大", "Grow"),
		animationOption("shrink", "缩小", "Shrink"),
		animationOption("fadeOut", "淡出", "Fade out"),
		animationOption("flyOut", "飞出", "Fly out"),
		animationOption("wipeOut", "擦除", "Wipe out"),
		animationOption("zoomOut", "缩放退出", "Zoom out"),
		animationOption("appearOut", "消失", "Disappear"),
	}
}

func animationName(kind string, options []bui.SelectOption) string {
	for _, v := range options {
		if kind == v.Value {
			return v.Label
		}
	}
	return theme.Tr("原有效果", "Original effect")
}

func motionOptions() []bui.SelectOption {
	return []bui.SelectOption{
		animationOption("M 0 0 L 0.2 0 E", "向右", "Right"),
		animationOption("M 0 0 L -0.2 0 E", "向左", "Left"),
		animationOption("M 0 0 L 0 -0.2 E", "向上", "Up"),
		animationOption("M 0 0 L 0 0.2 E", "向下", "Down"),
		animationOption("M 0 0 C 0 -0.2 0.2 -0.2 0.2 0 E", "弧线", "Arc"),
		animationOption("M 0 0 L 0.2 0 L 0 0 E", "往返", "Out and back"),
	}
}

func animationSeconds(ms int) string {
	return strconv.FormatFloat(float64(ms)/1000, 'f', -1, 64) + theme.Tr(" 秒", " s")
}

func animationTimes(zero bool) []bui.SelectOption {
	var opts []bui.SelectOption
	for _, ms := range []int{0, 100, 200, 250, 300, 500, 750, 1000, 1250, 1500, 2000, 2500, 3000, 4000, 5000, 7500, 10000} {
		if ms == 0 && !zero {
			continue
		}
		opts = append(opts, bui.SelectOption{Value: strconv.Itoa(ms), Label: animationSeconds(ms)})
	}
	return opts
}

func (a *slideAnimationPanel) choose(c *ui.Context, index int, title, current, placeholder string, options []bui.SelectOption) string {
	pal := theme.Ocean()
	ui.Row(c).FillWidth().Height(theme.HeightControl).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
		ui.Text(c, title).Width(60).SingleLine().FontSize(theme.FontBody).TextColor(pal.TextSecondary)
		bui.DropdownSelect(c, "ppt-anim-select-"+strconv.Itoa(index), &current, options, &a.controls[index], placeholder)
	})
	return current
}

func (w *slideDeck) saveTimeline(s *TabSurface, next []office.Animation, index int) {
	page := w.pages[w.current].root
	s.queueOfficeLayout(func(e *office.Editor) { e.SetAnimations(page, next) }, func(content officeContent) {
		deck := content.(*slideDeck)
		a := &deck.panel
		a.index = index
		if index >= 0 && index < len(next) {
			a.selected = next[index].Target
			s.office.selected = nil
			deck.selected = a.selected
			a.list.ScrollIntoView(index)
		}
	})
}

func (w *slideDeck) renderAnimationPanel(c *ui.Context, s *TabSurface, compact bool, height float32) {
	t, a, pal := w.timeline(), &w.panel, theme.Ocean()
	effects := t.Effects
	canvas := w.pages[w.current].canvas
	if canvas == nil {
		return
	}
	if a.selected == "" && w.selected == "" && a.index >= 0 && a.index < len(effects) {
		// Opening an existing timeline should identify its target on the slide.
		w.selected = effects[a.index].Target
		c.Invalidate()
	}
	names := make(map[string]string, len(canvas.objects))
	for _, obj := range canvas.objects {
		name := obj.name
		if name == "" {
			name = theme.Tr("对象 ", "Shape ") + obj.id
		}
		names[obj.id] = name
	}
	if a.selected != w.selected {
		a.selected = w.selected
		if a.index < 0 || a.index >= len(effects) || effects[a.index].Target != a.selected {
			a.index = slices.IndexFunc(effects, func(fx office.Animation) bool { return fx.Target == a.selected })
			if a.index >= 0 {
				a.list.ScrollIntoView(a.index)
			}
		}
	}
	if a.index >= len(effects) {
		a.index = len(effects) - 1
	}
	has := a.index >= 0
	canAdd := t.Editable && w.selectedObject() != nil && len(effects) < office.MaxSlideEffects
	root := ui.Column(c.Key("ppt-animation-panel")).Shrink(0).Background(pal.Paper).Clip()
	if compact {
		root.FillWidth().Height(216)
	} else {
		root.Width(animationPanelWidth).FillHeight()
	}
	options := effectOptions()
	root.Children(func() {
		ui.Row(c).PaddingX(theme.Space10).FillWidth().Height(theme.HeightControl + theme.Space8).AlignItems(ui.Center).Gap(theme.Space4).Children(func() {
			ui.Text(c, theme.Tr("动画窗格", "Animation pane")).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine()
			ui.Box(c).Grow(1)
			if officeButton(c, "ppt-panel-preview", icons.FileSlides, theme.Tr("预览动画", "Preview animations")) && s.finishOfficeEdit() {
				w.startPreview(c, s.office)
			}
			if officeButton(c, "ppt-panel-close", icons.Close, theme.Tr("关闭动画窗格", "Close animation pane")) {
				a.open = false
				c.Invalidate()
			}
		})
		bui.Divider(c)
		bui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(theme.Space8, theme.Space10).Gap(theme.Space6).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
					if bui.ActionButton(c, "ppt-anim-add", theme.Tr("添加动画", "Add effect"), nil, bui.ButtonGhost, !canAdd).KeepFocus().Clicked() {
						next := append(slices.Clone(effects), office.Animation{Target: w.selected, Kind: "fade", Start: office.OnClick, Duration: 500})
						w.saveTimeline(s, next, len(effects))
					}
					ui.Box(c).Grow(1)
					action := func(id string, glyph icons.Icon, title string, disabled bool) bool {
						return bui.IconButton(c, glyph, bui.IconButtonOptions{ID: "ppt-anim-" + id, Tooltip: title, Label: title, Size: theme.HeightCompact, Disabled: !has || !t.Editable || disabled}).KeepFocus().Clicked()
					}
					dir := 0
					if action("up", icons.ArrowUp, theme.Tr("提前播放", "Move earlier"), a.index <= 0) {
						dir = -1
					}
					if action("down", icons.ArrowDown, theme.Tr("延后播放", "Move later"), a.index >= len(effects)-1) {
						dir = 1
					}
					if dir != 0 {
						next := slices.Clone(effects)
						i, j := a.index, a.index+dir
						next[i], next[j] = next[j], next[i]
						w.saveTimeline(s, next, j)
					}
					if action("remove", icons.Trash, theme.Tr("移除动画", "Remove effect"), false) {
						w.saveTimeline(s, slices.Delete(slices.Clone(effects), a.index, a.index+1), min(len(effects)-2, a.index))
					}
				})
				if !t.Editable || !canAdd && len(effects) == 0 {
					hint := theme.Tr("先在幻灯片中选择一个对象。", "Select an object on the slide.")
					if !t.Editable {
						hint = theme.Tr("本页含特殊动画设置，保留原时序，仅供预览。", "Advanced timing is preserved. Preview only.")
					}
					ui.Text(c, hint).FillWidth().FontSize(theme.FontSmall).TextColor(pal.TextSecondary).Wrap()
				}
				if len(effects) > 0 {
					list := ui.List(c.Key("ppt-effects-list"), &a.list, len(effects), func(i int) {
						fx := effects[i]
						name := names[fx.Target]
						if name == "" {
							name = theme.Tr("对象 ", "Shape ") + fx.Target
						}
						label := strconv.Itoa(i+1) + "  " + animationName(fx.Kind, options) + "  " + name
						row := ui.ButtonBase(c.Key("ppt-effect-" + strconv.Itoa(i))).FillWidth().Height(theme.HeightCompact).PaddingX(theme.Space8).Gap(theme.Space8).AlignItems(ui.Center).Label(label).Cursor(ui.CursorPointer)
						bui.ListRowSurface(row, i == a.index, row.Hovered())
						row.Children(func() {
							bui.FadeText(c, label).Grow(1).MinWidth(0).TextColor(pal.Text).FontSize(theme.FontBody)
							hint := theme.Tr("自动", "Auto")
							if fx.ClickGroup > 0 {
								when := theme.Tr("单击", "Click")
								switch fx.Start {
								case office.WithPrevious:
									when = theme.Tr("同时", "With")
								case office.AfterPrevious:
									when = theme.Tr("之后", "After")
								}
								hint = fmt.Sprintf(theme.Tr("第%d组 %s", "Group %d %s"), fx.ClickGroup, when)
							}
							if fx.Trigger != "" && fx.Start == office.OnClick {
								source := names[fx.Trigger]
								if source == "" {
									source = fx.Trigger
								}
								hint = theme.Tr("点击 ", "Click ") + source
							}
							bui.FadeText(c, hint).MaxWidth(85).Shrink(0).TextColor(pal.TextSecondary).FontSize(theme.FontSmall)
						})
						if row.Clicked() && s.finishOfficeEdit() {
							a.index = i
							w.selected, a.selected = fx.Target, fx.Target
							s.office.selected = nil
							c.Invalidate()
						}
					}).FillWidth().Height(min(max(80, min(165, height*.26)), float32(len(effects))*theme.HeightCompact))
					bui.AutoHideScrollbars(c, list)
				}
				if has && t.Editable {
					i := a.index
					fx := effects[i]
					old := fx
					fx.Kind = a.choose(c, 0, theme.Tr("效果", "Effect"), fx.Kind, animationName(fx.Kind, options), options)
					if fx.Kind != old.Kind {
						fx.Path, fx.Direction = "", ""
						if fx.Kind == "motion" {
							fx.Path = motionOptions()[0].Value
						}
						if fx.Duration <= 1 {
							fx.Duration = 500
						}
					}
					if fx.Kind == "motion" {
						fx.Path = a.choose(c, 1, theme.Tr("路径", "Path"), fx.Path, theme.Tr("自定义路径", "Custom path"), motionOptions())
					} else if fx.Kind == "fly" || fx.Kind == "flyOut" || fx.Kind == "wipe" || fx.Kind == "wipeOut" {
						title := theme.Tr("来源", "From")
						if strings.HasSuffix(fx.Kind, "Out") {
							title = theme.Tr("去向", "To")
						}
						fx.Direction = a.choose(c, 1, title, fx.Direction, theme.Tr("原方向", "Original"), []bui.SelectOption{
							animationOption("l", "左侧", "Left"), animationOption("r", "右侧", "Right"),
							animationOption("u", "顶部", "Top"), animationOption("d", "底部", "Bottom"),
						})
					}
					fx.Start = a.choose(c, 2, theme.Tr("开始", "Start"), fx.Start, "", []bui.SelectOption{
						animationOption(office.OnClick, "单击时", "On click"), animationOption(office.WithPrevious, "与上一动画同时", "With previous"), animationOption(office.AfterPrevious, "上一动画之后", "After previous"),
					})
					if !strings.HasPrefix(fx.Kind, "appear") {
						fx.Duration, _ = strconv.Atoi(a.choose(c, 3, theme.Tr("持续时间", "Duration"), strconv.Itoa(fx.Duration), animationSeconds(fx.Duration), animationTimes(false)))
					}
					fx.Delay, _ = strconv.Atoi(a.choose(c, 4, theme.Tr("延迟", "Delay"), strconv.Itoa(fx.Delay), animationSeconds(fx.Delay), animationTimes(true)))
					if fx != old {
						next := slices.Clone(effects)
						next[i] = fx
						w.saveTimeline(s, next, i)
					}
				}
				bui.Divider(c)
				w.transitionControls(c, s)
			})
		})
	})
}

func (w *slideDeck) transitionControls(c *ui.Context, s *TabSurface) {
	page := w.pages[w.current].root
	if w.pages[w.current].transitionLocked {
		ui.Text(c, theme.Tr("原切换效果受保护", "Original transition protected")).TextColor(theme.Ocean().TextSecondary).FontSize(theme.FontSmall)
		return
	}
	t := page.Child("transition")
	kind := transitionName(t)
	choice := w.panel.choose(c, 5, theme.Tr("切换", "Transition"), kind, theme.Tr("原切换", "Original"), []bui.SelectOption{
		animationOption("", "无", "None"), animationOption("fade", "淡入", "Fade"),
		animationOption("push-l", "向左推入", "Push left"), animationOption("push-r", "向右推入", "Push right"), animationOption("push-u", "向上推入", "Push up"), animationOption("push-d", "向下推入", "Push down"),
		animationOption("wipe-r", "向右擦除", "Wipe right"), animationOption("wipe-l", "向左擦除", "Wipe left"), animationOption("zoom-in", "缩放", "Zoom"),
	})
	if choice != kind {
		w.transition(s, choice, "")
	}
	if kind != "" && t.Attr("dur") == "" {
		speed := t.Attr("spd")
		if speed == "" {
			speed = "fast"
		}
		value := w.panel.choose(c, 6, theme.Tr("速度", "Speed"), speed, "", []bui.SelectOption{
			animationOption("fast", "快速", "Fast"), animationOption("med", "中速", "Medium"), animationOption("slow", "慢速", "Slow"),
		})
		if value != speed {
			w.transition(s, kind, value)
		}
	}
	current := t.Attr("advTm")
	times := animationTimes(false)
	times = append([]bui.SelectOption{animationOption("", "手动换页", "Manual")}, times...)
	if advance := w.panel.choose(c, 7, theme.Tr("换页", "Advance"), current, current+" ms", times); advance != current {
		s.queueOfficeLayout(func(e *office.Editor) {
			if advance == "" {
				e.RemoveAttr(t, "advTm")
				e.SetAttr(t, "advClick", "1")
			} else {
				wrapper := e.Ensure(page, "p:transition", "timing", "extLst")
				e.SetAttr(wrapper, "advTm", advance)
			}
		}, nil)
	}
}

func transitionName(t *office.Node) string {
	if t == nil || len(t.Children) == 0 {
		return ""
	}
	n := t.Children[0]
	if dir := n.Attr("dir"); dir != "" {
		return n.Local + "-" + dir
	}
	return n.Local
}

func (w *slideDeck) transition(s *TabSurface, kind, speed string) {
	page := w.pages[w.current].root
	s.queueOfficeLayout(func(e *office.Editor) {
		if protectedTransition(page) {
			e.Fail(errors.New(theme.Tr("请在 PowerPoint 中编辑声音或兼容模式切换效果。", "Edit sound or compatibility transitions in PowerPoint.")))
			return
		}
		t := e.Ensure(page, "p:transition", "timing", "extLst")
		if speed != "" {
			e.SetAttr(t, "spd", speed)
			return
		}
		for _, child := range t.Children {
			e.Delete(child)
		}
		if kind == "" {
			if t.Attr("advTm") == "" && t.Attr("advClick") == "" && t.Attr("dur") == "" {
				e.Delete(t)
			}
			return
		}
		tag, dir, _ := strings.Cut(kind, "-")
		n := e.Append(t, "p:"+tag)
		if dir != "" {
			e.SetAttr(n, "dir", dir)
		}
	}, nil)
}
