package modals

import (
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func appearanceModePicker(c *ui.Context, current model.ThemeMode) (model.ThemeMode, bool) {
	modes := []model.ThemeMode{model.ThemeSystem, model.ThemeLight, model.ThemeDark}
	active := 0
	for i, mode := range modes {
		if mode == current {
			active = i
		}
	}
	changed := false
	bui.SettingsSectionTitle(c, theme.Tr("外观模式", "Appearance"), func() {
		changed = bui.SegmentedControl(c, "settings-theme-seg", &active, []bui.SegmentOption{
			{ID: "settings-theme-system", Label: theme.Tr("跟随系统", "System")},
			{ID: "settings-theme-light", Label: theme.Tr("浅色", "Light")},
			{ID: "settings-theme-dark", Label: theme.Tr("深色", "Dark")},
		})
	})
	return modes[active], changed
}

func (m *Manager) appearanceThemes(c *ui.Context, decor, glass bool, width float32) {
	var keys [2]string
	var skins [2]*theme.ThemeSkinSpec
	var choices []bui.SelectOption
	if m.PluginHost != nil {
		choices, keys, skins = m.PluginHost.ThemeChoices()
	}
	options := append([]bui.SelectOption{{ID: "theme-default", Label: theme.Tr("默认", "Default")}}, choices...)
	gap, height := theme.Space16, float32(120)
	if width > 0 && width < 640 {
		gap, height = theme.Space8, 88
	}
	ui.Row(c.Key("settings-theme-previews")).FillWidth().Gap(gap).Children(func() {
		for i, id := range []string{"settings-theme-light-choice", "settings-theme-dark-choice"} {
			shellGlass := !theme.SolidShellDefault()
			if skin := skins[i]; skin != nil && skin.ShellStyle != "" {
				shellGlass = skin.ShellStyle == "glass"
			}
			colors := theme.PreviewSkin(i == 1, skins[i])
			label := theme.Tr("浅色主题", "Light theme")
			if i == 1 {
				label = theme.Tr("深色主题", "Dark theme")
			}
			ui.Column(c.Key(id + "-column")).Basis(0).Grow(1).MinWidth(0).Gap(theme.Space8).Children(func() {
				ui.Box(c).FillWidth().Height(height).DrawOver(func(p *ui.Painter, r ui.Rect) {
					p.Clip(r, theme.RadiusLG, func() { drawModePreview(p, r, colors, decor, glass && shellGlass) })
				})
				var fields ui.Element
				if width > 0 && width < 660 {
					fields = ui.Column(c).FillWidth().Gap(theme.Space4)
				} else {
					fields = ui.Row(c).FillWidth().Gap(theme.Space6).AlignItems(ui.Center)
				}
				fields.Children(func() {
					ui.Text(c, label).FontSize(theme.FontBody).TextColor(theme.Ocean().Text).SingleLine().Shrink(0)
					if width <= 0 || width >= 660 {
						ui.Box(c).Grow(1)
					}
					if bui.DropdownSelect(c, id, &keys[i], options, &m.themePickers[i], "") && m.PluginHost != nil {
						m.themePickError = m.PluginHost.SelectTheme(i == 1, keys[i]) != nil
					}
				})
			})
		}
	})
	if m.themePickError {
		ui.Text(c, theme.Tr("无法应用主题，请重试。", "Could not apply theme. Please try again.")).FontSize(theme.FontSmall).TextColor(theme.Ocean().Danger)
	}
}

func drawModePreview(p *ui.Painter, r ui.Rect, pal theme.Palette, decor, glass bool) {
	sx, sy := r.W/244, r.H/102
	scale := min(sx, sy)
	x := func(v float32) float32 { return r.X + v*sx }
	y := func(v float32) float32 { return r.Y + v*sy }
	box := func(left, top, w, h, rad float32, color ui.Color) {
		p.Fill(ui.Rect{X: x(left), Y: y(top), W: w * sx, H: h * sy}, color, rad*scale)
	}
	disc := func(cx, cy, radius float32, color ui.Color) {
		a := radius * scale
		p.Fill(ui.Rect{X: x(cx) - a, Y: y(cy) - a, W: 2 * a, H: 2 * a}, color, a)
	}
	coast, sky := theme.OceanLight.Accent, theme.OceanLight.SelectionBG.Mix(theme.OceanLight.Paper, .22)
	sun := theme.OceanDark.Warning.Mix(theme.OceanLight.Paper, .32)
	if pal.Dark {
		coast, sky = theme.OceanDark.Accent, theme.OceanDark.IconLitFill.Mix(theme.OceanDark.Paper, .38)
		sun = sun.Mix(theme.OceanLight.Paper, .54)
	}
	p.Fill(r, sky, 0)
	disc(215, 22, 11, sun)
	if pal.Dark {
		disc(220, 18, 10, sky)
		disc(25, 27, 1, sun)
		disc(157, 13, 1, sun)
		disc(234, 16, 1, sun)
	}
	for i, top := range []float32{46, 57, 71} {
		var hill ui.Path
		hill.MoveTo(x(0), y(top)).QuadTo(x(30), y(top-18), x(72), y(top)).LineTo(x(160), y(top)).QuadTo(x(210), y(top+12), x(244), y(top-11)).LineTo(x(244), y(102)).LineTo(x(0), y(102)).Close()
		p.FillPath(&hill, sky.Mix(coast, []float32{.19, .34, .52}[i]))
	}
	box(212, 61, 16, 1.5, 1, sky)
	box(219, 66, 17, 1.5, 1, sky)
	box(11, 78, 18, 1.5, 1, sky)
	side := pal.Sidebar
	if glass {
		side = side.Alpha(.84)
	}
	box(37, 22, 170, 94, 8, theme.OceanDark.Paper.Alpha(.10))
	box(39, 21, 166, 94, 7, side)
	box(86, 24, 116, 91, 5, pal.Paper)
	for _, cx := range []float32{48, 55, 62} {
		disc(cx, 30, 2, pal.IconDetail)
	}
	box(44, 41, 37, 9, 3, pal.Accent.Alpha(.22))
	box(48, 44, 25, 3, 1.5, pal.Accent)
	for i, w := range []float32{19, 25, 16} {
		box(48, 56+float32(i)*11, w, 3, 1.5, pal.IconDetail.Alpha(.7))
	}
	if decor {
		box(39, 95, 47, 8, 2, coast.Alpha(.28))
		disc(75, 90, 3.5, sun)
	}
	box(99, 40, 42, 6, 2, pal.TextSecondary)
	for i, w := range []float32{85, 73, 82, 46} {
		box(99, 55+float32(i)*9, w, 4, 2, pal.TextSecondary.Alpha(.26))
	}
	box(99, 73, 25, 4, 2, pal.Accent)
}

func (m *Manager) appearanceAccent(c *ui.Context, st model.AppState) {
	pal := theme.Ocean()
	options := []struct {
		color     model.AccentColor
		id, label string
	}{
		{model.AccentBlue, "settings-accent-blue", theme.Tr("海洋蓝", "Ocean")},
		{model.AccentGreen, "settings-accent-green", theme.Tr("青野绿", "Meadow")},
		{model.AccentClay, "settings-accent-clay", theme.Tr("陶土橙", "Clay")},
	}
	for _, opt := range options {
		if opt.color == st.AccentColor {
			ui.Text(c, opt.label).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
		}
	}
	ui.Row(c.Key("settings-accent")).AlignItems(ui.Center).Children(func() {
		for _, opt := range options {
			color := theme.AccentSwatch(opt.color, pal.Dark)
			btn := ui.ButtonBase(c.Key(opt.id)).Size(theme.HeightControl+theme.Space8, theme.HeightControl+theme.Space8).Center().Cursor(ui.CursorPointer).Label(opt.label)
			ring := ui.Transparent
			if st.AccentColor == opt.color {
				ring = color
			} else if btn.Hovered() || btn.Pressed() {
				ring = color.Alpha(.42)
			}
			bui.Probe(btn, opt.id)
			btn.Children(func() {
				ui.Box(c).Size(theme.HeightControl, theme.HeightControl).Radius(theme.RadiusPill).Border(theme.Space2, ring).Center().Children(func() {
					ui.Box(c).Size(theme.Space20, theme.Space20).Radius(theme.RadiusPill).Background(color)
				})
			})
			bui.Tooltip(c, btn, opt.label)
			if btn.Clicked() && st.AccentColor != opt.color {
				m.mutateState(func(s *model.AppState) { s.AccentColor = opt.color })
			}
		}
	})
}

type appearanceField struct {
	label   string
	control func()
}

func appearanceFields(c *ui.Context, width float32, fields []appearanceField) {
	// Keep the longest translated label and the three motion choices on one line.
	minColumn := float32(264)
	if theme.Language() == model.LangEn {
		minColumn = 324
	}
	gap := 2 * theme.Space24
	ui.Column(c).FillWidth().Children(func() {
		for len(fields) > 0 {
			if len(fields) == 1 || width < 2*minColumn+gap {
				bui.SettingsRow(c, fields[0].label, fields[0].control)
				fields = fields[1:]
				continue
			}
			ui.Row(c).FillWidth().Gap(gap).Children(func() {
				for _, field := range fields[:2] {
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
						bui.SettingsRow(c, field.label, field.control)
					})
				}
			})
			fields = fields[2:]
		}
	})
}
