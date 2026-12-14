package ui

import (
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// FolderTileSpec describes a single folder tile in a settings grid.
type FolderTileSpec struct {
	ID, Name, FullName string
	Shown              bool
	Note               string
}

// FolderTileGrid renders a 3-column equal-width grid for folder tiles.
func FolderTileGrid(c *ui.Context, id string, children func()) ui.Element {
	return ui.Grid(c.Key(id)).
		Columns(theme.FolderTileColumns).
		Gap(theme.Space12).
		FillWidth().
		Children(children)
}

// FolderTile renders a folder card with a hover/focus-revealed remove button.
func FolderTile(c *ui.Context, s FolderTileSpec) (removed bool) {
	pal := theme.Ocean()
	tile := ui.Column(c.Key(s.ID + "-tile")).
		Height(theme.FolderTileHeight).
		FillWidth().
		Padding(theme.Space16).
		Justify(ui.SpaceBetween).
		Radius(theme.RadiusXL)

	hov := tile.Hovered()
	bg := pal.Card
	bd := ui.Transparent
	hasBorder := false
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		hasBorder = true
		bd = g.SettingsCardBorder
		if pal.Dark {
			bg = pal.Hover.Over(g.SettingsCardBG)
			if hov {
				bg = pal.Selected.Over(g.SettingsCardBG)
			}
		} else {
			bg = pal.Paper
			if hov {
				bg = pal.Hover.Over(pal.Paper)
			}
		}
		tile.Border(theme.GlassBorderWidth, bd)
	} else if hov {
		bg = pal.Hover
	}
	AnimateSurfaceColors(tile, bg, bd, hasBorder)

	if s.FullName != "" && (s.FullName != s.Name || utf8.RuneCountInString(s.Name) > 16) {
		RichTooltip(c, tile, TooltipSpec{
			Rows: []TooltipRow{{Trigger: s.FullName}},
		})
	}

	removeOpacity := float32(0)
	if hov || tile.FocusWithin() {
		removeOpacity = 1
	}

	// A fully transparent button is not painted, so its probe is recorded here.
	tile.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		RecordBounds(s.ID, ui.Rect{X: r.X + r.W - theme.Space8 - theme.HeightControl, Y: r.Y + theme.Space8, W: theme.HeightControl, H: theme.HeightControl})
	})

	tile.Children(func() {
		icons.Draw(c, icons.Folder, theme.FolderTileGlyph, pal.LitDuoIconColors(pal.Accent))
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			ui.Text(c, s.Name).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightRegular).TextColor(pal.Text).
				SingleLine().MinWidth(0).Shrink(1).Ellipsis("…").TruncateMiddle()
			if s.Shown {
				ui.Text(c, theme.Tr("显示", "Shown")).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightRegular).TextColor(pal.TextSecondary).
					SingleLine().Shrink(0)
			}
			if s.Note != "" {
				ui.Text(c, s.Note).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightRegular).TextColor(pal.TextSecondary).
					SingleLine().Shrink(0)
			}
		})
		ui.Box(c).Absolute().Top(theme.Space8).Right(theme.Space8).Opacity(removeOpacity).Children(func() {
			del := IconButton(c, icons.Close, IconButtonOptions{
				ID:       s.ID,
				Size:     theme.HeightControl,
				IconSize: theme.IconInline,
				Label:    theme.Tr("移除", "Remove") + " " + s.Name,
			})
			if del.Clicked() {
				removed = true
			}
		})
	})
	return removed
}

// FolderAddTile renders a dashed add-folder tile and optionally records its bounds into anchor.
func FolderAddTile(c *ui.Context, id, label string, anchor *ui.Rect) (clicked bool) {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(id)).
		Height(theme.FolderTileHeight).
		FillWidth().
		Padding(theme.Space16).
		Radius(theme.RadiusXL).
		Center().
		Gap(theme.Space6).
		Cursor(ui.CursorPointer).
		Label(label)

	hov := btn.Hovered()
	prs := btn.Pressed()
	bg := ui.Transparent
	if prs {
		bg = pal.Selected
	} else if hov {
		bg = pal.Hover
	}
	AnimateSurfaceColors(btn, bg, ui.Transparent, false)

	// One DrawOver per element: dashed border, probe bounds, and optional menu anchor.
	btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.StrokeDashed(r, pal.BtnBorder, theme.RadiusXL, 1)
		RecordBounds(id, r)
		if anchor != nil {
			*anchor = r
		}
	})

	btn.Children(func() {
		icons.DrawAnimated(c, icons.Plus, theme.IconAction, pal.DuoIconColors(pal.Accent), hov || prs)
		ui.Text(c, theme.Tr("添加", "Add")).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			FontWeight(theme.WeightControl).TextColor(pal.Accent).
			SingleLine()
	})
	return btn.Clicked()
}

// FolderInputTile renders an inline folder-name input tile and returns the TextInput element.
func FolderInputTile(c *ui.Context, id string, draft *string, placeholder, label string) ui.Element {
	pal := theme.Ocean()
	var in ui.Element
	tile := ui.Column(c.Key(id + "-tile")).
		Height(theme.FolderTileHeight).
		FillWidth().
		Padding(theme.Space16).
		Justify(ui.SpaceBetween).
		Radius(theme.RadiusXL).
		Background(pal.Card)
	tile.Children(func() {
		icons.Draw(c, icons.Folder, theme.FolderTileGlyph, pal.LitDuoIconColors(pal.Accent))
		// Unstyled input: the tile itself is the field frame.
		in = ui.TextInputBase(c.Key(id), draft).
			Placeholder(placeholder).
			PlaceholderColor(pal.Placeholder).
			Label(label).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.Text).CaretColor(pal.Accent).
			Height(theme.LineBody).Padding(0).FocusRing(false).
			FillWidth().MinWidth(0).AutoFocus()
		InputEditMenu(in)
		Probe(in, id)
	})
	if in.Focused() {
		tile.Border(1, ui.Transparent)
		ApplyInputFocusHalo(tile)
	} else {
		tile.Border(1, pal.InputFocusBorder())
	}
	return in
}
