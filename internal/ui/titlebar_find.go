package ui

import (
	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// TitlebarFind belongs to one frame. Both editors supply their own text
// bindings and commands. The surrounding chrome owns sizing and placement.
type TitlebarFind struct {
	Query, Compose, Status               string
	Composing, Invalid, HasMatches       bool
	CanReplace, Replacing                bool
	Bind                                 func(ui.Element)
	RenderInput                          func(width float32)
	RenderOptions                        func()
	ToggleReplace, Previous, Next, Close func()
	RenderReplace                        func()

	size, radius, lead, input, controls float32
	countW                              float32
	options, arrows                     bool
}

// Width reserves the query and close affordance before optional controls.
// Solid chrome combines the disclosure and magnifier into one button.
// The glass capsule already supplies its leading inset.
func (f *TitlebarFind) Width(c *ui.Context, maxInput, room, tabReserve float32) float32 {
	f.size, f.radius, f.lead = theme.GlassCapsuleBtnSize, theme.RadiusPill, theme.Space10
	if !theme.GlassShellEnabled() {
		f.size, f.radius, f.lead = theme.ChromeBoxSize, theme.RadiusSM, theme.IconInline+theme.Space8
		if f.CanReplace {
			f.lead = theme.HeightControl + theme.Space4
		}
	}
	const optionW = 2*theme.HeightMicro + 2*theme.Space4 + theme.Space2
	countW := FindCapsuleCountWidth(c, f.Status)
	base := f.lead + f.size
	minimum := base + 2*theme.Space24
	if !theme.GlassShellEnabled() {
		// Even beside wide window controls, keep a result message and
		// the switches needed to turn off an invalid regular expression.
		minimum = base + 3*theme.Space24 + countW
		if f.RenderOptions != nil {
			minimum += optionW
		}
	}
	limit := max(base, min(room-2*theme.Space4, max(minimum, room-tabReserve)))
	free := max(0, limit-base-3*theme.Space24)
	f.controls, f.countW = 0, 0
	if f.options = f.RenderOptions != nil && free >= optionW; f.options {
		f.controls += optionW
	}
	if countW > 0 && free >= f.controls+countW {
		f.countW = countW
		f.controls += countW
	}
	if f.arrows = f.HasMatches && free >= f.controls+2*f.size; f.arrows {
		f.controls += 2 * f.size
	}
	f.input = min(FindCapsuleInputWidth(c, f.Query, f.Compose, f.Composing, maxInput), max(0, limit-base-f.controls))
	return base + f.input + f.controls
}

// Render keeps the close button at the window edge while the input absorbs
// width changes. Never bind an input or an editor command on the way out.
func (f *TitlebarFind) Render(c *ui.Context, live bool, shown float32) {
	pal := theme.Ocean()
	id := "find-"
	if f.RenderOptions != nil {
		id = "source-find-"
	}
	row := ui.Row(c.Key(id + "capsule")).Width(shown).Height(theme.HeightCompact).Shrink(0).AlignItems(ui.Center)
	Probe(row, id+"bar")
	if live && f.Bind != nil {
		f.Bind(row)
	}
	button := func(key string, glyph icons.Icon, label, shortcut string) bool {
		return IconButton(c, glyph, IconButtonOptions{
			ID: id + key, Label: label, Tooltip: label, Shortcut: shortcut, ChromeHover: true,
			Size: f.size, Radius: f.radius, IconSize: theme.IconInline,
		}).KeepFocus().Clicked() && live
	}
	row.Children(func() {
		if theme.GlassShellEnabled() {
			row.Padding(0, 0, 0, f.lead)
		} else if f.CanReplace {
			glyph, label := icons.ChevronDown, theme.Tr("展开替换", "Show replace")
			if f.Replacing {
				glyph, label = icons.ChevronUp, theme.Tr("收起替换", "Hide replace")
			}
			toggle := IconButton(c, icons.FindSearch, IconButtonOptions{
				ID: id + "replace-toggle", Label: label, Tooltip: label, Shortcut: FormatShortcutDisplay(FindReplaceShortcut()),
				Size: f.size, IconSize: theme.IconInline, Radius: f.radius, ChromeHover: true,
			}).Width(theme.HeightControl).KeepFocus()
			toggle.Children(func() {
				icons.DrawStroke(c, glyph, theme.IconMicro, pal.TextSecondary)
			})
			if toggle.Clicked() && live {
				f.ToggleReplace()
				c.Invalidate()
			}
			ui.Box(c).Width(theme.Space4).Shrink(0)
		} else {
			ui.Row(c).Width(f.lead).Shrink(0).Children(func() {
				icons.DrawAnimated(c, icons.FindSearch, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), f.Query != "")
			})
		}
		room := max(0, shown-f.size-f.lead)
		input := min(room, max(min(f.input, FindCapsuleMinInput), room-f.controls))
		if live {
			f.RenderInput(input)
		} else {
			text, color := f.Query, pal.Text
			if text == "" {
				text, color = theme.Tr("查找…", "Find…"), pal.Placeholder
			}
			ui.Row(c).Width(input).ClipX().Shrink(0).Children(func() {
				ui.Text(c, text).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(color).SingleLine()
			})
		}
		space := room - input
		t := min(1, max(0, (space-f.controls+theme.Space8)/theme.Space8))
		ui.Row(c.Key(id + "controls")).Width(space).Shrink(0).AlignItems(ui.Center).
			Justify(ui.End).ClipX().Opacity(t * t * (3 - 2*t)).IgnoreInput(!live || t < 1).Children(func() {
			if f.options {
				f.RenderOptions()
			}
			if f.countW > 0 {
				color := pal.TextSecondary
				if f.Invalid {
					color = pal.Danger
				}
				FindCapsuleCount(c, f.Status, f.countW, color)
			}
			if f.arrows {
				if button("prev", icons.ChevronUp, theme.Tr("上一处", "Previous match"), FormatShortcutDisplay("shift-enter")) {
					f.Previous()
					c.Invalidate()
				}
				if button("next", icons.ChevronDown, theme.Tr("下一处", "Next match"), FormatShortcutDisplay("enter")) {
					f.Next()
					c.Invalidate()
				}
			}
		})
		if button("close", icons.Close, theme.Tr("关闭查找", "Close find"), "Esc") {
			f.Close()
			c.Invalidate()
			return
		}
		if live && f.RenderReplace != nil {
			f.RenderReplace()
		}
	})
}

// TitlebarReplaceBar is the only row that leaves the header. Solid uses
// chrome-sized actions and a small corner radius, glass uses its usual pill.
func TitlebarReplaceBar(c *ui.Context, id string) ui.Element {
	bar := ui.Column(c.Key(id)).TransformOrigin(1, 0).Transition(PopoverSpringTransitionDir(0, -theme.Space4))
	FloatingSurface(bar, FloatingFindBar)
	if theme.GlassShellEnabled() {
		return bar.Padding(theme.Space4, theme.Space4, theme.Space4, theme.Space12+theme.Space2).Radius(theme.RadiusPill)
	}
	return bar.Padding(theme.Space2, theme.Space2, theme.Space2, theme.Space10).Radius(theme.RadiusMD)
}

// TitlebarReplaceTop is measured from the editor viewport.
func TitlebarReplaceTop() float32 {
	if theme.GlassShellEnabled() {
		return CornerDockTopOffset(true)
	}
	return theme.Space4
}

func TitlebarReplaceHeight() float32 {
	if theme.GlassShellEnabled() {
		return FindBarHeight(false)
	}
	return theme.HeightCompact + 2*(theme.Space2+theme.FindBarBorderWidth)
}
