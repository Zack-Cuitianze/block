package app

import (
	"block/internal/icons"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// The editor builds before the glass titlebar. Hand this frame's FindBar to
// the header, never copy it to another frame or another tab.
type sourceFindFrame struct {
	inCapsule, open bool
	bounds          ui.Rect
	bar             *codeed.FindBar
}

func (frame *sourceFindFrame) render(c *ui.Context, bar ui.Element, f *codeed.FindBar) {
	frame.open = true
	if frame.inCapsule {
		bar.Hidden(true)
		frame.bar = f
		return
	}
	frame.bounds = bar.Bounds()
	blockui.WithMenuScale(1, func() { renderSourceFindBar(c, bar, f) })
}

// Only presentation survives closing, scoped to the originating editor.
type sourceFindView struct {
	query, status, compose   string
	composing, invalid       bool
	sensitive, regex         bool
	matches                  int
	focusReplace, focusQuery bool
}

type sourceFindCapsule struct {
	view                          *sourceFindView
	bar                           *codeed.FindBar
	limit, shown, input, controls float32
	options, arrows, count        bool
}

func (frame *sourceFindFrame) attach(outer ui.Element, host *TitlebarProps) {
	if host == nil {
		return
	}
	view := ui.Local(outer, "source-find-view", func() sourceFindView { return sourceFindView{} })
	f := frame.bar
	frame.bar = nil
	if f != nil {
		view.query = *f.Query()
		view.sensitive, view.regex = *f.CaseSensitive(), *f.Regexp()
		view.status, view.matches, view.invalid = sourceFindStatus(f)
	} else {
		view.compose, view.composing = "", false
		view.focusReplace, view.focusQuery = false, false
	}
	cap := &sourceFindCapsule{bar: f, view: view}
	host.sourceFind = cap
	host.FindActive = func() bool { return f != nil }
	host.FindWidth = cap.width
	host.RenderFind = cap.render
}

// Give up navigation first on a narrow pane. Enter and Shift+Enter remain
// available even when the arrows cannot fit.
func (cap *sourceFindCapsule) width(c *ui.Context, maxInput float32) float32 {
	v := cap.view
	const base = theme.Space10 + theme.GlassCapsuleBtnSize
	const optionW = 2*theme.HeightMicro + 2*theme.Space4 + theme.Space2
	const arrowW = 2 * theme.GlassCapsuleBtnSize
	room := max(0, cap.limit-base-3*theme.Space24)
	countW := blockui.FindCapsuleCountWidth(c, v.status)
	cap.controls = 0
	if cap.options = room >= optionW; cap.options {
		cap.controls += optionW
	}
	if cap.count = countW > 0 && room >= cap.controls+countW; cap.count {
		cap.controls += countW
	}
	if cap.arrows = v.matches > 0 && room >= cap.controls+arrowW; cap.arrows {
		cap.controls += arrowW
	}
	cap.input = min(blockui.FindCapsuleInputWidth(c, v.query, v.compose, v.composing, maxInput),
		max(0, cap.limit-base-cap.controls))
	return base + cap.input + cap.controls
}

func (cap *sourceFindCapsule) render(c *ui.Context, live bool, _ float32) {
	v, f := cap.view, cap.bar
	pal := theme.Ocean()
	const size = theme.GlassCapsuleBtnSize
	row := ui.Row(c.Key("source-find-capsule")).Width(cap.shown).Shrink(0).
		AlignItems(ui.Center).Padding(0, 0, 0, theme.Space10)
	blockui.Probe(row, "source-find-bar")
	if live {
		sourceFindShortcuts(row, f)
	}
	row.Children(func() {
		// Keep the start of the query in view throughout the reveal. Only
		// expose additional tools once their entire hit area fits.
		room := max(0, cap.shown-size-theme.Space10)
		// Let the input absorb a text-width change. The switches remain
		// visible and anchored when an IME composition gets longer.
		input := min(room, max(min(cap.input, blockui.FindCapsuleMinInput), room-cap.controls))
		if live {
			cap.renderInput(c, input)
		} else {
			text, color := v.query, pal.Text
			if text == "" {
				text, color = theme.Tr("查找…", "Find…"), pal.Placeholder
			}
			ui.Row(c).Width(input).ClipX().Shrink(0).Children(func() {
				ui.Text(c, text).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(color).SingleLine()
			})
		}
		button := func(id string, glyph icons.Icon, label, shortcut string) bool {
			return blockui.IconButton(c, glyph, blockui.IconButtonOptions{
				ID: id, Label: label, Tooltip: label, Shortcut: shortcut, ChromeHover: true,
				Size: size, Radius: theme.RadiusPill, IconSize: theme.IconInline,
			}).KeepFocus().Clicked() && live
		}
		space := room - input
		alpha := smoothStep((space - cap.controls + theme.Space8) / theme.Space8)
		ui.Row(c.Key("source-find-controls")).Width(space).Shrink(0).AlignItems(ui.Center).
			Justify(ui.End).ClipX().Opacity(alpha).IgnoreInput(!live || alpha < 1).Children(func() {
			if cap.options {
				sensitive, regex := &v.sensitive, &v.regex
				if live {
					sensitive, regex = f.CaseSensitive(), f.Regexp()
				}
				ui.Row(c).PaddingX(theme.Space4).Gap(theme.Space2).Shrink(0).Children(func() {
					sourceFindOptions(c, sensitive, regex)
				})
				if live && (*sensitive != v.sensitive || *regex != v.regex) {
					c.Invalidate()
				}
			}
			if cap.count {
				color := pal.TextSecondary
				if v.invalid {
					color = pal.Danger
				}
				blockui.FindCapsuleCount(c, v.status, color)
			}
			if cap.arrows {
				if button("source-find-prev", icons.ChevronUp, theme.Tr("上一处", "Previous match"), shortcutLabel("⇧↩", "Shift+Enter")) {
					f.Previous()
					c.Invalidate()
				}
				if button("source-find-next", icons.ChevronDown, theme.Tr("下一处", "Next match"), shortcutLabel("↩", "Enter")) {
					f.Next()
					c.Invalidate()
				}
			}
		})
		if button("source-find-close", icons.Close, theme.Tr("关闭查找", "Close find"), "Esc") {
			f.Close()
			c.Invalidate()
			return
		}
		if live && f.Replacing() {
			blockui.RegisterCornerDockItem(c, blockui.CornerDockEditor, blockui.CornerDockItem{
				Key: "source-find-replace", Order: blockui.CornerDockOrderFindBar,
				UnderlayHeight: func(float32) float32 { return blockui.FindBarHeight(false) },
				Render: func(c *ui.Context) {
					bar := ui.Column(c.Key("source-find-replace-bar")).Padding(theme.Space4, theme.Space4, theme.Space4, theme.Space12+theme.Space2).
						TransformOrigin(1, 0).Transition(blockui.PopoverSpringTransitionDir(0, -4))
					blockui.FloatingSurface(bar, blockui.FloatingFindBar).Radius(theme.RadiusPill)
					bar.Children(func() { renderSourceReplaceRow(c, f, v) })
				},
			})
		}
	})
}

func (cap *sourceFindCapsule) renderInput(c *ui.Context, width float32) {
	v, f := cap.view, cap.bar
	in := sourceQueryInput(c, f, width).Shrink(0)
	// Observe sees pre-edit text and host shortcuts even when the native
	// text field consumes them before an OnTextKey handler could run.
	canReplace := f.CanReplace()
	in.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputCompose:
			v.compose = ev.Text
		case ui.InputText:
			v.compose = ""
		case ui.InputKeyDown:
			if canReplace && !v.composing &&
				((theme.IsMacOS() && ev.Key == ui.KeyF && ev.Mods == ui.Cmd|ui.Alt) ||
					(!theme.IsMacOS() && ev.Key == ui.KeyH && ev.Mods == ui.Cmd)) {
				v.focusReplace = true
			}
		}
	})
	if v.composing = in.Composing(); !v.composing {
		v.compose = ""
	}
	in.OnTextKey(blockui.WithHostChords(func(k ui.TextKey) bool {
		if !v.composing && k.Key == ui.KeyTab && k.Mods == 0 {
			v.focusReplace = canReplace
			return true
		}
		return false
	}))
	if v.focusReplace && canReplace {
		f.SetReplacing(true)
	}
	if v.focusQuery {
		in.Focus()
		v.focusQuery = false
	}
	if in.Changed() || in.Submitted() {
		// The source view already observed the buffer earlier in this frame.
		c.Invalidate()
	}
}
