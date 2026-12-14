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
	bui.SettingsRow(c, theme.Tr("外观模式", "Appearance mode"), func() {
		changed = bui.SettingsSegmented(c, "settings-theme-seg", &active, []bui.SegmentOption{
			{ID: "settings-theme-system", Label: theme.Tr("跟随系统", "System")},
			{ID: "settings-theme-light", Label: theme.Tr("浅色", "Light")},
			{ID: "settings-theme-dark", Label: theme.Tr("深色", "Dark")},
		})
	})
	return modes[active], changed
}

func (m *Manager) appearanceThemes(c *ui.Context, width float32) {
	var keys [2]string
	var choices []bui.SelectOption
	if m.PluginHost != nil {
		choices, keys, _ = m.PluginHost.ThemeChoices()
	}
	options := append([]bui.SelectOption{{ID: "theme-default", Label: theme.Tr("默认", "Default")}}, choices...)
	for i, id := range []string{"settings-theme-light-choice", "settings-theme-dark-choice"} {
		label := theme.Tr("浅色主题", "Light theme")
		if i == 1 {
			label = theme.Tr("深色主题", "Dark theme")
		}
		bui.SettingsRow(c, label, func() {
			if themeChoice(c, id, label, width, &keys[i], options, &m.themePickers[i]) && m.PluginHost != nil {
				m.themePickError = m.PluginHost.SelectTheme(i == 1, keys[i]) != nil
			}
		})
	}
	if m.themePickError {
		bui.SettingsRowFrame(ui.Row(c)).Children(func() {
			ui.Text(c, theme.Tr("无法应用主题，请重试。", "Could not apply theme. Please try again.")).
				FontSize(theme.FontSmall).TextColor(theme.Ocean().Danger)
		})
	}
}

func themeChoice(c *ui.Context, id, label string, width float32, key *string, options []bui.SelectOption, picker *bui.DropdownSelectState) bool {
	if len(options) <= 3 {
		needed, _ := c.MeasureText(0, ui.Span{Text: label, Size: theme.FontBody})
		needed += 2 * theme.Space16
		active := 0
		segments := make([]bui.SegmentOption, len(options))
		for i, opt := range options {
			if opt.Value == *key {
				active = i
			}
			w, _ := c.MeasureText(0, ui.Span{Text: opt.Label, Size: theme.FontBody})
			needed += max(2*theme.HeightCompact, w+2*theme.Space12)
			segments[i] = bui.SegmentOption{ID: id + "-" + opt.ID, Label: opt.Label}
		}
		if needed <= width {
			picker.Open = false
			if bui.SettingsSegmented(c, id, &active, segments) {
				*key = options[active].Value
				return true
			}
			return false
		}
	}
	return bui.DropdownSelect(c, id, key, options, picker, "")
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

// Keep both groups wide enough for English labels and a three-way control.
func appearanceColumns(c *ui.Context, width float32, columns ...func()) {
	if width < 786 {
		ui.Column(c).FillWidth().Gap(settingsGroupGap()).Children(func() {
			for _, render := range columns {
				render()
			}
		})
		return
	}
	ui.Row(c).FillWidth().Gap(theme.Space24).Children(func() {
		for _, render := range columns {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(render)
		}
	})
}
