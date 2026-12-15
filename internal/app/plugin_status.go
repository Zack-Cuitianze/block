package app

import (
	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type statusOverflow struct {
	open, reveal bool
	cursor       int
}

func renderPluginStatusStrip(c *ui.Context, sup *plugins.Supervisor, getSelection, getFile func() string, scrollNote func(ui.InputEvent) bool) {
	if sup == nil {
		return
	}
	items := sup.StatusItems()
	if len(items) == 0 {
		return
	}
	pal := theme.Ocean()
	glass := theme.GlassShellEnabled()
	strip := ui.Column(c.Key("plugin-status-strip")).FillWidth().MinWidth(0).Shrink(0)
	if scrollNote != nil {
		strip.HandleInput(scrollNote)
	}
	if glass {
		strip.Padding(theme.Space4, theme.GlassShellPad, theme.GlassShellPad, theme.GlassShellPad)
	} else {
		strip.Background(pal.Paper)
	}
	run := func(it plugins.ResolvedStatusItem) {
		if it.Command == "" {
			return
		}
		cc := plugins.CommandContext{Note: sup.ActiveNoteRel(), Source: "status"}
		if getSelection != nil {
			cc.Selection = getSelection()
		}
		if getFile != nil {
			cc.File = getFile()
		}
		sup.RunCommandAsync(it.PluginID, it.Command, cc)
	}
	strip.Children(func() {
		pad, gap, h := theme.Space16, theme.Space12, theme.HeightChrome
		if glass {
			pad, gap, h = theme.Space4, theme.Space4, theme.GlassCapsuleBtnSize
		} else {
			ui.Box(c).FillWidth().Height(1).Background(pal.Hairline)
		}
		row := ui.Row(c.Key("plugin-status-row")).FillWidth().MinWidth(0).Height(h).PaddingX(pad).Gap(gap).AlignItems(ui.Center).Justify(ui.End).Clip()
		if glass {
			bui.GlassCapsuleSurface(row)
		}
		bui.Probe(row, "plugin-status-strip")
		menu := ui.Local(row, statusOverflow{}, func() statusOverflow { return statusOverflow{cursor: -1} })
		available := row.LayoutBounds().W - 2*pad
		if available <= 0 && row.LayoutBounds().W == 0 {
			c.Invalidate()
		}
		used := float32(0)
		limit := 0
		for i, it := range items {
			w, _ := c.MeasureText(0, ui.Span{Text: it.Text, Size: theme.FontMeta})
			w += 2*theme.Space6 + theme.Space2
			if it.Icon != nil {
				w += theme.IconInline + theme.Space4
			}
			if i > 0 {
				w += gap
			}
			extra := float32(0)
			if i < len(items)-1 {
				extra = h + gap
			}
			if used+w+extra > available {
				break
			}
			used += w
			limit++
		}
		if limit == len(items) {
			menu.open = false
		}
		row.Children(func() {
			for _, item := range items[:limit] {
				key := "plugin-status-" + item.PluginID + "-" + item.ID
				var el ui.Element
				if item.Command != "" {
					el = ui.ButtonBase(c.Key(key)).Label(item.Text).Cursor(ui.CursorPointer)
				} else {
					el = ui.Row(c.Key(key))
				}
				el.Height(h).Shrink(0).PaddingX(theme.Space6).Gap(theme.Space4).AlignItems(ui.Center).Radius(theme.RadiusPill)
				hover := item.Command != "" && (el.Hovered() || el.FocusVisible())
				fg := pal.TextSecondary
				if hover {
					fg = pal.Text
					bui.AnimateSurfaceColors(el, pal.Hover, ui.Transparent, false)
				}
				if item.Tooltip != "" {
					bui.RichTooltip(c, el, bui.TooltipSpec{Placement: bui.TooltipAbove, Rows: []bui.TooltipRow{{Trigger: item.Tooltip}}})
				}
				el.Children(func() {
					if item.Icon != nil {
						pluginui.DrawDuoSpec(c.Key("status-icon"), *item.Icon, theme.IconInline, pal.DuoIconColors(fg))
					}
					ui.Text(c.Key("status-text"), item.Text).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(fg).SingleLine()
				})
				bui.Probe(el, key)
				if item.Command != "" && el.Clicked() {
					run(item)
				}
			}
			if limit == len(items) {
				return
			}
			label := theme.Tr("更多状态", "More status items")
			more := bui.IconButton(c, icons.More, bui.IconButtonOptions{ID: "plugin-status-more", Label: label, Tooltip: label, Size: h, Active: menu.open})
			if more.Clicked() {
				menu.open = !menu.open
				menu.cursor = -1
			}
			if !menu.open {
				return
			}
			closeMenu := func() { menu.open = false; c.Invalidate() }
			list := make([]bui.MenuItemSpec, 0, len(items)-limit)
			for _, it := range items[limit:] {
				spec := bui.MenuItemSpec{ID: "status-overflow-" + it.PluginID + "-" + it.ID, Label: it.Text, Hint: it.Tooltip, HintFlex: true, Disabled: it.Command == "", OnClick: func() { closeMenu(); run(it) }}
				if it.Icon != nil {
					spec.CustomIcon = func(c *ui.Context, size float32, colors theme.IconColors) {
						pluginui.DrawDuoSpec(c, *it.Icon, size, colors)
					}
				}
				list = append(list, spec)
			}
			bui.WithMenuScale(1, func() {
				bui.FloatingMenuList(c, bui.FloatingMenuOptions{ID: "status-overflow", Spec: bui.PlaceAbove(more.Bounds()).WithAlignX(bui.AlignX{Kind: bui.AlignRight}), Width: bui.MenuPx(300), Items: list, Cursor: &menu.cursor, RevealCursor: &menu.reveal, OnClose: closeMenu})
			})
		})
	})
}
