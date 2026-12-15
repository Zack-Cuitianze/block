package app

import (
	"fmt"

	"block/internal/icons"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

const sourceFindInputW float32 = 180

func shortcutLabel(mac, other string) string {
	if theme.IsMacOS() {
		return mac
	}
	return other
}

func sourceFindShortcuts(bar ui.Element, f *codeed.FindBar) {
	if theme.IsMacOS() {
		if bar.Shortcut(ui.Cmd|ui.Shift, ui.KeyG) {
			f.Previous()
		} else if bar.Shortcut(ui.Cmd, ui.KeyG) {
			f.Next()
		}
	} else {
		if bar.Shortcut(ui.Shift, ui.KeyF3) {
			f.Previous()
		} else if bar.Shortcut(0, ui.KeyF3) {
			f.Next()
		}
	}
}

func sourceQueryInput(c *ui.Context, f *codeed.FindBar, width float32) ui.Element {
	pal := theme.Ocean()
	in := ui.TextInputBase(c.Key("source-find-input"), f.Query()).Width(width).Height(theme.HeightCompact).
		Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
		Placeholder(theme.Tr("查找…", "Find…")).PlaceholderColor(pal.Placeholder).Label("source-find-input").FocusRing(false)
	f.QueryInput(in)
	blockui.InputEditMenu(in)
	blockui.Probe(in, "source-find-input")
	return in
}

func sourceFindOptions(c *ui.Context, sensitive, regex *bool) {
	sourceFindOption(c, sensitive, "Aa", theme.Tr("区分大小写", "Match case"))
	sourceFindOption(c, regex, ".*", theme.Tr("正则表达式", "Regular expression"))
}

func sourceFindStatus(f *codeed.FindBar) (string, int, bool) {
	count, cur := f.Matches()
	switch {
	case f.Err() != nil:
		return theme.Tr("无效", "Invalid"), 0, true
	case *f.Query() == "":
		return "", 0, false
	case count == 0:
		return theme.Tr("无结果", "No results"), 0, false
	default:
		return fmt.Sprintf("%d / %d", cur+1, count), count, false
	}
}

// renderSourceFindBar replaces the code editor's stock find bar with a slim
// one matching the note find bar: one row, replace folded behind a chevron,
// only the case and regex options kept.
func renderSourceFindBar(c *ui.Context, bar ui.Element, f *codeed.FindBar) {
	pal := theme.Ocean()
	canReplace := f.CanReplace()
	padLeft := theme.Space10
	if canReplace {
		padLeft = theme.Space4
	}
	bar.Top(theme.Space8).Margin(0, theme.Space20, 0, theme.Space8).
		Padding(theme.Space4, theme.Space4, theme.Space4, padLeft)
	glassShell := theme.GlassShellEnabled()
	itemRadius := float32(0)
	if glassShell {
		// The source editor starts below the glass toolbar, including its gap.
		bar.Top(0).Margin(0, theme.GlassShellPad, 0, theme.GlassShellPad)
		itemRadius = theme.RadiusListG
	}
	blockui.FloatingSurface(bar, blockui.FloatingFindBar)
	bar.TransformOrigin(1, 0).Transition(blockui.PopoverSpringTransitionDir(0, -4))
	blockui.Probe(bar, "source-find-bar")
	sourceFindShortcuts(bar, f)
	bar.Children(func() {
		ui.Column(c).Gap(theme.Space4).Children(func() {
			ui.Row(c.Key("source-find-row")).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				if canReplace {
					glyph, label := icons.ChevronRight, theme.Tr("展开替换", "Show replace")
					if f.Replacing() {
						glyph, label = icons.ChevronDown, theme.Tr("收起替换", "Hide replace")
					}
					if blockui.IconButton(c, glyph, blockui.IconButtonOptions{
						ID: "source-find-replace-toggle", Label: label, Tooltip: label,
						Shortcut: shortcutLabel("⌥⌘F", "Ctrl+H"),
						Size:     theme.HeightControl, IconSize: theme.IconInline, Radius: itemRadius,
					}).Clicked() {
						f.SetReplacing(!f.Replacing())
					}
				}
				icons.DrawAnimated(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary), *f.Query() != "")

				in := sourceQueryInput(c, f, sourceFindInputW)
				if glassShell {
					in.Shrink(1).MinWidth(2 * theme.Space24)
				}
				in.OnTextKey(blockui.TakeHostChord)

				sourceFindOptions(c, f.CaseSensitive(), f.Regexp())
				countText, count, invalid := sourceFindStatus(f)
				countColor := pal.TextSecondary
				if invalid {
					countColor = pal.Danger
				}
				ui.Row(c).PaddingX(theme.Space6).AlignItems(ui.Center).Children(func() {
					blockui.ApplyUIFontFeatures(ui.Text(c, countText).FontSize(theme.FontMeta).TextColor(countColor).SingleLine(), "tnum")
				})

				ui.Box(c).Width(1).Height(theme.IconChrome).Margin(0, theme.Space2).Background(pal.SidebarBorder)

				if blockui.IconButton(c, icons.ChevronUp, blockui.IconButtonOptions{
					ID: "source-find-prev", Label: theme.Tr("上一处", "Previous match"), Tooltip: theme.Tr("上一处", "Previous match"),
					Shortcut: shortcutLabel("⇧↩", "Shift+Enter"),
					Size:     theme.HeightControl, IconSize: theme.IconInline, Radius: itemRadius, Disabled: count == 0,
				}).Clicked() {
					f.Previous()
				}
				if blockui.IconButton(c, icons.ChevronDown, blockui.IconButtonOptions{
					ID: "source-find-next", Label: theme.Tr("下一处", "Next match"), Tooltip: theme.Tr("下一处", "Next match"),
					Shortcut: shortcutLabel("↩", "Enter"),
					Size:     theme.HeightControl, IconSize: theme.IconInline, Radius: itemRadius, Disabled: count == 0,
				}).Clicked() {
					f.Next()
				}
				if blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
					ID: "source-find-close", Label: theme.Tr("关闭查找", "Close find"), Tooltip: theme.Tr("关闭查找", "Close find"),
					Shortcut: "Esc",
					Size:     theme.HeightControl, IconSize: theme.IconInline, Radius: itemRadius,
				}).Clicked() {
					f.Close()
				}
			})
			if canReplace && f.Replacing() {
				renderSourceReplaceRow(c, f, nil)
			}
		})
	})

	// This bar is drawn inside the source editor. Reserve its current rows
	// immediately, even on the first frame before its position is measured.
	h := blockui.FindBarHeight(canReplace && f.Replacing())
	bounds := bar.LayoutBounds()
	blockui.RegisterCornerDockItem(c, blockui.CornerDockEditor, blockui.CornerDockItem{
		Key:   "source-findbar-spacer",
		Order: blockui.CornerDockOrderFindBar,
		UnderlayHeight: func(top float32) float32 {
			if bounds.H > 0 {
				return max(bounds.Y+h-top, 0)
			}
			return h
		},
		Render: func(c *ui.Context) {
			ui.Box(c.Key("source-findbar-spacer")).Width(1).Height(h).PassThrough()
		},
	})
}

func renderSourceReplaceRow(c *ui.Context, f *codeed.FindBar, view *sourceFindView) {
	pal := theme.Ocean()
	ui.Row(c.Key("source-find-replace-row")).Gap(theme.Space4).AlignItems(ui.Center).
		Transition(blockui.CascadeItemTransition(0, true)).Children(func() {
		inputW, height := sourceFindInputW, theme.HeightControl
		if view == nil {
			ui.Box(c).Width(theme.HeightControl + theme.Space4 + theme.IconRow).Height(theme.IconRow)
		} else if theme.GlassShellEnabled() {
			inputW = 132
		} else {
			inputW, height = blockui.FindCapsuleMinInput, theme.HeightChrome
		}
		in := ui.TextInputBase(c.Key("source-find-replace-input"), f.Replacement()).Width(inputW).Height(theme.HeightCompact).
			Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
			Placeholder(theme.Tr("替换为…", "Replace…")).PlaceholderColor(pal.Placeholder).Label("source-find-replace-input").FocusRing(false)
		if theme.GlassShellEnabled() {
			in.Shrink(1).MinWidth(2 * theme.Space24)
		}
		f.ReplacementInput(in)
		if view == nil {
			in.OnTextKey(blockui.TakeHostChord)
		} else {
			sourceFindShortcuts(in, f)
			if !in.Submitted() && in.Shortcut(ui.Cmd, ui.KeyEnter) {
				f.ReplaceAll()
				c.Invalidate()
			}
			in.OnTextKey(blockui.WithHostChords(func(k ui.TextKey) bool {
				if k.Key == ui.KeyTab && k.Mods == ui.Shift {
					view.focusQuery = true
					return true
				}
				return false
			}))
			if view.focusReplace {
				in.Focus()
				view.focusReplace = false
			}
			if in.Submitted() {
				c.Invalidate()
			}
		}
		blockui.InputEditMenu(in)
		blockui.Probe(in, "source-find-replace-input")

		ui.Box(c).Grow(1)
		count, _ := f.Matches()
		none := count == 0
		replaceButton := func(id, label string) bool {
			btn := blockui.ActionButtonWithOptions(c, blockui.ActionButtonOptions{
				ID: id, Label: label, Style: blockui.ButtonGhost,
				Height: height, PaddingX: theme.Space8, RegularWeight: true, Disabled: none,
			})
			if view != nil {
				btn.KeepFocus()
			}
			return btn.Clicked()
		}
		if replaceButton("source-find-replace-one", theme.Tr("替换", "Replace")) {
			f.Replace()
			c.Invalidate()
		}
		if replaceButton("source-find-replace-all", theme.Tr("全部替换", "Replace all")) {
			f.ReplaceAll()
			c.Invalidate()
		}
	})
}

// sourceFindOption is a small text toggle for a search option; it keeps the
// keyboard in the query field.
func sourceFindOption(c *ui.Context, on *bool, label, tip string) {
	pal := theme.Ocean()
	b := ui.ToggleBase(c, on).Size(theme.HeightMicro, theme.HeightMicro).Center().Radius(theme.RadiusSM).
		Label(tip).KeepFocus().Cursor(ui.CursorPointer)
	color := pal.TextSecondary
	if theme.GlassShellEnabled() {
		blockui.Tooltip(c, b, tip)
	} else {
		b.Tooltip(tip)
	}
	blockui.ListRowSurface(b, *on, b.Hovered())
	if *on {
		color = pal.Accent
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(theme.FontMeta).TextColor(color).SingleLine()
	})
}
