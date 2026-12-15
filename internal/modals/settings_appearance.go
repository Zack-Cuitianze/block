package modals

import (
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (m *Manager) setAppearancePage(page string) {
	m.fontPickerOpen = ""
	m.accentPicker = bui.DropdownSelectState{FitTrigger: true, Borderless: true}
	m.appearancePage = page
	m.settingsScroll.ScrollTo(0, 0, ui.Animation{})
}

func appearancePageTitle(page string) string {
	switch page {
	case "fonts":
		return theme.Tr("字体与排版", "Fonts & Typography")
	case "system":
		return theme.Tr("界面与系统", "Interface & System")
	}
	return theme.Tr("外观", "Appearance")
}

var settingsNavOpenForBreadcrumb bool

// WithSettingsNavOpen records whether the settings navigation sidebar is
// currently visible while rendering the titlebar leading breadcrumb, so the
// "Settings" crumb only expands a collapsed/hidden sidebar.
func WithSettingsNavOpen(open bool, fn func() bool) bool {
	prev := settingsNavOpenForBreadcrumb
	settingsNavOpenForBreadcrumb = open
	defer func() { settingsNavOpenForBreadcrumb = prev }()
	return fn()
}

func (m *Manager) appearanceBreadcrumb(c *ui.Context, toggleNav func()) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	canExpandNav := !settingsNavOpenForBreadcrumb && toggleNav != nil
	padL, padR := theme.Space6, theme.Space6
	if glassShell {
		padL, padR = theme.Space16, theme.Space16
		if canExpandNav {
			// centerCap already provides Space4 (4px) horizontal inset, matching
			// the concentric (36-28)/2 = 4px margin around a 28px pill button.
			padL = 0
		}
	}
	titleWeight := theme.WeightRegular
	if glassShell {
		titleWeight = theme.WeightControl
	}
	ui.Row(c.Key("appearance-path")).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(theme.Space4).Padding(0, padR, 0, padL).DragWindow().Children(func() {
		crumb := func(id, label string, padX float32, click func()) {
			btnH := theme.HeightCompact
			if glassShell {
				btnH = theme.GlassCapsuleBtnSize
			}
			btn := ui.ButtonBase(c.Key(id)).Height(btnH).PaddingX(padX).Shrink(0).Center().Cursor(ui.CursorPointer).Label(label).Radius(theme.RadiusPill)
			hov, prs := btn.Hovered(), btn.Pressed()
			fg := pal.TextSecondary
			if hov || prs {
				fg = pal.Text
			}
			if glassShell {
				bui.GlassBareControlSurface(btn, hov, prs, false, true)
			} else {
				bg := ui.Transparent
				if hov || prs {
					bg = pal.ShellChrome().Hover
				}
				bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
			}
			bui.Probe(btn, id)
			btn.Children(func() { ui.Text(c, label).SingleLine().FontSize(theme.FontBody).TextColor(fg) })
			if btn.Clicked() {
				click()
			}
			ui.Text(c.Key(id+"-sep"), "/").FontSize(theme.FontBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
		}
		if canExpandNav {
			navPadX := theme.Space8
			if glassShell {
				navPadX = theme.Space10
			}
			crumb("settings-appearance-nav", theme.Tr("设置", "Settings"), navPadX, toggleNav)
		} else {
			ui.Text(c.Key("settings-appearance-nav-txt"), theme.Tr("设置", "Settings")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
			ui.Text(c.Key("settings-appearance-nav-sep"), "/").FontSize(theme.FontBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
		}
		if m.appearancePage != "" {
			crumb("settings-appearance-back", appearancePageTitle(""), theme.Space8, func() { m.setAppearancePage("") })
		}
		bui.FadeText(c.Key("appearance-crumb-title"), appearancePageTitle(m.appearancePage)).MinWidth(0).Shrink(1).FontSize(theme.FontBody).FontWeight(titleWeight).TextColor(pal.Text)
	})
}

func (m *Manager) appearanceLinks(c *ui.Context, st model.AppState) {
	pal := theme.Ocean()
	group := ui.Column(c.Key("appearance-options")).FillWidth().MinWidth(0)
	if !theme.GlassShellEnabled() {
		group.PaddingX(theme.Space16).Background(pal.SettingsBG).Radius(theme.RadiusMenuG).Border(theme.GlassBorderWidth, pal.Hairline)
	}
	group.Children(func() {
		bui.SettingsGroup(c, "", nil, func() {
			if !theme.SkinControlsColors() || theme.SkinUsesAppAccent() {
				bui.SettingsRow(c, theme.Tr("强调色", "Accent color"), func() {
					value := string(st.AccentColor)
					if bui.DropdownSelect(c, "settings-accent", &value, []bui.SelectOption{
						{ID: "settings-accent-blue", Value: string(model.AccentBlue), Label: theme.Tr("海洋蓝", "Ocean"), Swatch: theme.AccentSwatch(model.AccentBlue, pal.Dark)},
						{ID: "settings-accent-green", Value: string(model.AccentGreen), Label: theme.Tr("青野绿", "Meadow"), Swatch: theme.AccentSwatch(model.AccentGreen, pal.Dark)},
						{ID: "settings-accent-clay", Value: string(model.AccentClay), Label: theme.Tr("陶土橙", "Clay"), Swatch: theme.AccentSwatch(model.AccentClay, pal.Dark)},
					}, &m.accentPicker, "") {
						m.mutateState(func(s *model.AppState) { s.AccentColor = model.AccentColor(value) })
					}
				})
			}
			for _, page := range []string{"fonts", "system"} {
				id, label := "settings-appearance-"+page, appearancePageTitle(page)
				btn := bui.SettingsRowFrame(ui.ButtonBase(c.Key(id))).Height(theme.SettingsListRowHeight).Justify(ui.SpaceBetween).Cursor(ui.CursorPointer).Label(label)
				fg := pal.TextSecondary
				if btn.Hovered() || btn.Pressed() {
					fg = pal.Accent
				}
				bui.Probe(btn, id)
				btn.Children(func() {
					ui.Text(c, label).SingleLine().FontSize(theme.FontBody).TextColor(pal.Text)
					ui.Row(c).MinWidth(0).Shrink(1).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
						if page == "fonts" {
							font, _, line := theme.Typography()
							if font == "" {
								font = theme.Tr("默认", "Default")
							}
							height := theme.Tr("标准", "Standard")
							switch line {
							case model.LineHeightTight:
								height = theme.Tr("紧凑", "Compact")
							case model.LineHeightLoose:
								height = theme.Tr("宽松", "Relaxed")
							}
							bui.FadeText(c, font+" · "+height).MinWidth(0).Shrink(1).FontSize(theme.FontBody).TextColor(fg)
						}
						icons.Draw(c, icons.ChevronRight, theme.IconInline, pal.MonoIconColors(fg))
					})
				})
				if btn.Clicked() {
					m.setAppearancePage(page)
					m.requestRedraw()
				}
			}
		})
	})
}

func appearanceTypeSample(c *ui.Context, st model.AppState, lh model.LineHeightMode) {
	pal := theme.Ocean()
	bui.SettingsGroup(c, theme.Tr("排版预览", "Preview"), nil, func() {
		ui.Column(c.Key("type-sample")).FillWidth().MinWidth(0).Padding(theme.Space20).Gap(theme.Space6).Children(func() {
			if st.ShowNoteTitleOn() {
				ui.Text(c.Key("type-sample-title"), theme.Tr("山间手记", "Mountain notes")).Font(theme.ResolvedEditorFont()).FontSize(theme.FontSettingsTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text)
			}
			ui.Text(c.Key("type-sample-body"), theme.Tr("清晨六点，山谷还浸在雾里。\n沿着小路向前走，第一缕光落在屋顶。", "At six the valley is still in mist.\nThe first light falls on the rooftops.")).Font(theme.ResolvedEditorFont()).FontSize(theme.FontEditor).FixedLineHeight(theme.FontEditor * lh.Factor()).TextColor(pal.Text)
			ui.Text(c.Key("type-sample-code"), `const sunrise = "06:12";`).Font(theme.ResolvedCodeFont()).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
		})
	})
}

func (m *Manager) appearanceChoices() ([]theme.SkinChoice, [2]string) {
	choices := []theme.SkinChoice{{Label: theme.Tr("默认", "Default")}}
	if m.PluginHost == nil {
		return choices, [2]string{}
	}
	presets, keys := m.PluginHost.ThemeChoices()
	return append(choices, presets...), keys
}

func selectedPreviews(choices []theme.SkinChoice, keys [2]string) (out [2]theme.Palette) {
	for i, key := range keys {
		var skin *theme.ThemeSkinSpec
		for _, choice := range choices {
			if choice.ID == key {
				skin = choice.Skin
				break
			}
		}
		out[i] = theme.PreviewSkin(i == 1, skin)
	}
	return
}

func appearanceModePicker(c *ui.Context, current model.ThemeMode, preview [2]theme.Palette, width float32) (model.ThemeMode, bool) {
	pal := theme.Ocean()
	picked := current
	h := min(float32(132), max(float32(88), width*.192))
	ui.Column(c.Key("settings-mode")).FillWidth().Children(func() {
		bui.SettingsSectionTitle(c, theme.Tr("配色模式", "Color mode"), nil)
		ui.Row(c).FillWidth().Gap(theme.Space12).Children(func() {
			for i, mode := range []model.ThemeMode{model.ThemeSystem, model.ThemeLight, model.ThemeDark} {
				label := []string{theme.Tr("跟随系统", "System"), theme.Tr("浅色", "Light"), theme.Tr("深色", "Dark")}[i]
				id := "settings-theme-" + string(mode)
				btn := ui.ButtonBase(c.Key(id)).Grow(1).Basis(0).MinWidth(0).Height(h+theme.SettingsListRowHeight).Padding(theme.Space8, theme.Space8, 0, theme.Space8).Radius(theme.RadiusMenuG).Cursor(ui.CursorPointer).Label(label)
				bg, edge, fg := pal.SettingsBG, pal.Hairline, pal.TextSecondary
				if current == mode {
					bg, edge, fg = pal.Selected.Over(pal.Paper), pal.SelectedBorder, pal.Text
				} else if btn.Hovered() || btn.Pressed() {
					bg = pal.Hover.Over(bg)
				}
				btn.Background(bg).Border(theme.GlassBorderWidth, edge)
				bui.Probe(btn, id)
				btn.Children(func() {
					ui.Column(c).Fill().AlignItems(ui.Center).Children(func() {
						ui.Box(c).FillWidth().Height(h).Draw(func(p *ui.Painter, r ui.Rect) { paintMode(p, r, mode, preview) })
						ui.Row(c).Grow(1).Center().Children(func() {
							t := ui.Text(c, label).SingleLine().FontSize(theme.FontBody).TextColor(fg)
							if current == mode {
								t.FontWeight(theme.WeightTitle)
							}
						})
					})
				})
				if btn.Clicked() {
					picked = mode
				}
			}
		})
	})
	return picked, picked != current
}

func (m *Manager) appearanceThemes(c *ui.Context, width float32, choices []theme.SkinChoice, keys [2]string) {
	pal := theme.Ocean()
	cols := min(len(choices), max(1, int((width+theme.Space12)/190)))
	if width <= 0 {
		cols = min(3, len(choices))
	}
	ui.Column(c.Key("settings-theme")).FillWidth().Children(func() {
		bui.SettingsSectionTitle(c, theme.Tr("主题", "Themes"), nil)
		ui.Column(c).FillWidth().Gap(theme.Space12).Children(func() {
			for start := 0; start < len(choices); start += cols {
				ui.Row(c).FillWidth().Gap(theme.Space12).Children(func() {
					for col := 0; col < cols; col++ {
						i := start + col
						if i >= len(choices) {
							// Flex distributes space after padding and borders; reserve the
							// same inset in empty cells to align the last row.
							ui.Box(c).Grow(1).Basis(0).MinWidth(0).PaddingX(theme.Space8).Border(theme.GlassBorderWidth, ui.Transparent)
							continue
						}
						choice := choices[i]
						ui.Column(c.Key("theme-tile-"+choice.ID)).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space8).Padding(theme.Space16, theme.Space8, theme.Space12, theme.Space8).Background(pal.SettingsBG).Border(theme.GlassBorderWidth, pal.Hairline).Radius(theme.RadiusMenuG).Children(func() {
							ui.Row(c).Gap(theme.Space8).Children(func() {
								for side, key := range keys {
									dark := side == 1
									id, label := "settings-theme-light-", theme.Tr("浅色", "Light")
									if dark {
										id, label = "settings-theme-dark-", theme.Tr("深色", "Dark")
									}
									id += choice.ID
									if choice.ID == "" {
										id += "default"
									}
									label += " · " + choice.Label
									active := choice.ID == key
									btn := ui.ButtonBase(c.Key(id)).Size(72, 72).Center().Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(label)
									bui.Probe(btn, id)
									hover := btn.Hovered() || btn.Pressed()
									btn.Draw(func(p *ui.Painter, r ui.Rect) {
										paintSwatch(p, r, choice.Swatch(dark), pal, active, hover, dark)
									})
									bui.Tooltip(c, btn, label)
									if btn.Clicked() && !active && m.PluginHost != nil {
										m.themePickError = m.PluginHost.SelectTheme(dark, choice.ID) != nil
										m.requestRedraw()
									}
								}
							})
							bui.FadeText(c, choice.Label).MinWidth(0).MaxWidth(max(1, (width+theme.Space12)/float32(cols)-theme.Space12-theme.Space20)).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text)
						})
					}
				})
			}
			if m.themePickError {
				ui.Text(c, theme.Tr("无法应用主题，请重试。", "Could not apply theme. Please try again.")).FontSize(theme.FontSmall).TextColor(pal.Danger)
			}
		})
	})
}
