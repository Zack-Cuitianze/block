package modals

import (
	"bytes"
	_ "embed"
	"sync"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/webp"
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
	height := min(float32(182), max(float32(88), width/4.65))
	ui.Row(c.Key("settings-theme-panorama")).FillWidth().Height(height).
		Radius(theme.RadiusLG).Clip().Children(func() {
		for i := range 2 {
			appearanceCoast(c, i, theme.PreviewSkin(i == 1, skins[i]), decor, glass, width)
		}
	})
	ui.Row(c.Key("settings-theme-previews")).FillWidth().Gap(theme.Space24).Children(func() {
		for i, id := range []string{"settings-theme-light-choice", "settings-theme-dark-choice"} {
			label := theme.Tr("浅色主题", "Light theme")
			if i == 1 {
				label = theme.Tr("深色主题", "Dark theme")
			}
			var field ui.Element
			if width < 660 {
				field = ui.Column(c.Key(id + "-column")).Gap(theme.Space4)
			} else {
				field = ui.Row(c.Key(id + "-column")).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween)
			}
			field.Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(c, label).FontSize(theme.FontBody).TextColor(theme.Ocean().Text).SingleLine()
				if bui.DropdownSelect(c, id, &keys[i], options, &m.themePickers[i], "") && m.PluginHost != nil {
					m.themePickError = m.PluginHost.SelectTheme(i == 1, keys[i]) != nil
				}
			})
		}
	})
	if m.themePickError {
		ui.Text(c, theme.Tr("无法应用主题，请重试。", "Could not apply theme. Please try again.")).FontSize(theme.FontSmall).TextColor(theme.Ocean().Danger)
	}
}

// The offline C++ renderer supplies only the wordless landscape. The sample
// document stays native so language, theme skin, accent, and glass can update.
//
//go:embed artwork/appearance-coast-day.webp
var appearanceDay []byte

//go:embed artwork/appearance-coast-night.webp
var appearanceNight []byte

var appearanceCoastImages = sync.OnceValue(func() [2]ui.ImageSource {
	var images [2]ui.ImageSource
	for i, raw := range [][]byte{appearanceDay, appearanceNight} {
		if img, err := webp.Decode(bytes.NewReader(raw)); err == nil {
			images[i] = ui.NewBitmap(img)
		}
	}
	return images
})

func appearanceCoast(c *ui.Context, slot int, pal theme.Palette, decor, glass bool, width float32) {
	title, sample := theme.Tr("潮汐手记", "Tide notes"), theme.Tr("晨风吹过，帆影渐远。", "Sails drift at dawn.")
	align := ui.End
	if slot == 1 {
		title, sample = theme.Tr("夜航手记", "Night notes"), theme.Tr("灯塔亮了，海岸静下来。", "A light on the shore.")
		align = ui.Start
	}
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).FillHeight().AlignItems(align).Justify(ui.End).
		Padding(theme.Space8, theme.Space12).Background(pal.Sidebar).Clip().Children(func() {
		if img := appearanceCoastImages()[slot]; img != nil {
			ui.Image(c, img).Absolute().Top(0).Bottom(0).Left(0).Right(0).Fit(ui.Cover).IgnoreInput(true)
		}
		paper := pal.Paper
		if glass {
			paper = paper.Alpha(.94)
		}
		ui.Column(c).WidthPercent(57).MinWidth(0).Gap(theme.Space4).ZIndex(1).
			Background(paper).Border(theme.GlassBorderWidth, pal.Hairline).Radius(theme.RadiusMD).
			Padding(theme.Space8, theme.Space10).Children(func() {
			ui.Text(c, title).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).
				TextColor(pal.Text).SingleLine().MinWidth(0).Ellipsis("…")
			if width >= 640 {
				ui.Text(c, sample).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).
					SingleLine().MinWidth(0).Ellipsis("…")
			}
			if decor {
				ui.Box(c).WidthPercent(65).Height(theme.Space2).Radius(theme.RadiusPill).Background(pal.Accent)
			}
		})
	})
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

func appearanceTypeSample(c *ui.Context, width float32, lh model.LineHeightMode) {
	pal := theme.Ocean()
	bodyLine := theme.FontEditor * lh.Factor()
	bodySample := func() {
		ui.Column(c).MinWidth(0).FillWidth().Gap(theme.Space4).Children(func() {
			ui.Text(c, theme.Tr("海岸笔记", "Coastal notes")).Font(theme.ResolvedEditorFont()).
				FontSize(theme.FontEditor).FontWeight(theme.WeightTitle).TextColor(pal.Text)
			ui.Text(c, theme.Tr("晨光落在纸页。\n潮水轻拍岸边。", "Morning light falls across the page.\nThe tide laps at the shore.")).
				Font(theme.ResolvedEditorFont()).FontSize(theme.FontEditor).FixedLineHeight(bodyLine).
				TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
		})
	}
	codeSample := func() {
		ui.Column(c).MinWidth(0).FillWidth().Gap(theme.Space4).Children(func() {
			ui.Text(c, theme.Tr("代码示例", "Code sample")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
			ui.Text(c, `const theme = "ocean";`).Font(theme.ResolvedCodeFont()).FontSize(theme.FontBody).
				FixedLineHeight(theme.LineBody).TextColor(pal.Text).FillWidth().MinWidth(0)
		})
	}
	bui.SettingsGroup(c, theme.Tr("排版预览", "Typography preview"), nil, func() {
		var el ui.Element
		if width < 560 {
			el = ui.Column(c).FillWidth().Gap(theme.Space12)
		} else {
			el = ui.Row(c).FillWidth().Gap(theme.Space24)
		}
		el.Padding(theme.Space12, theme.Space4).Children(func() {
			if width < 560 {
				bodySample()
				codeSample()
				return
			}
			for _, sample := range []func(){bodySample, codeSample} {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(sample)
			}
		})
	})
}
