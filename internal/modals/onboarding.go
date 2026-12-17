package modals

import (
	"time"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const onboardingPanelWidth = float32(352)

// OnboardingActions are the workspace operations the first-run guide needs.
type OnboardingActions struct {
	Preview func(*ui.Context, model.AppState, string, float32)
	// ChooseFolder opens the native folder picker and reports the pick on the main thread.
	ChooseFolder func(picked func(path string))
	// OpenNotebook switches to the folder, creating nothing itself.
	OpenNotebook func(path string) error
}

// NeedsOnboarding reports whether the first-run guide still owns the window.
// It never covers a profile that already has a notebook.
func NeedsOnboarding(st model.AppState) bool {
	return st.Onboarding > 0 && st.Folder == "" && len(st.Notebooks) == 0
}

func (m *Manager) RenderOnboarding(c *ui.Context, act OnboardingActions) {
	pal := theme.Ocean()
	st := m.currentState()
	winW, _ := c.Size()
	showPreview := winW >= onboardingPanelWidth+360

	ui.Row(c.Key("onboarding")).Fill().Background(pal.Paper).Children(func() {
		panel := ui.Column(c.Key("onboarding-panel")).FillHeight().Shrink(0).
			Padding(2*theme.Space24, theme.Space24, theme.Space24, theme.Space24).Gap(theme.Space24)
		if showPreview {
			panel.Width(onboardingPanelWidth)
		} else {
			panel.Grow(1).MinWidth(0)
		}
		panel.Children(func() {
			m.onboardingLook(c, st)
			ui.Box(c).Grow(1)
			m.onboardingFooter(c, act)
		})
		if showPreview {
			folder := theme.Tr("我的笔记", "My Notes")
			act.Preview(c, st, folder, winW-onboardingPanelWidth)
		}
	})
}

func onboardingHeading(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(theme.FontSettingsTitle).FixedLineHeight(theme.LineSettingsTitle).
		FontWeight(theme.WeightTitle).TextColor(theme.Ocean().Text)
}

func (m *Manager) onboardingLook(c *ui.Context, st model.AppState) {
	pal := theme.Ocean()
	onboardingHeading(c, theme.Tr("选一个喜欢的样子", "Pick a look you like"))

	all, keys := m.appearanceChoices()
	choices := all[:1]
	for _, choice := range all[1:] {
		// Offer the two layouts only; color themes stay in Settings.
		if s := choice.Skin; s != nil && s.ShellStyle == "solid" && !s.ChromeDark && len(s.Light)+len(s.Dark)+len(s.Surfaces) == 0 {
			choices = append(choices, choice)
			break
		}
	}
	ui.Row(c.Key("onboarding-themes")).FillWidth().Gap(theme.Space12).Children(func() {
		for _, choice := range choices {
			id := "onboarding-theme-default"
			if choice.ID != "" {
				id = "onboarding-theme-solid"
			}
			active := keys[0] == choice.ID && keys[1] == choice.ID
			btn := ui.ButtonBase(c.Key(id)).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).
				Padding(theme.Space12, theme.Space8).Radius(theme.RadiusMenuG).Cursor(ui.CursorPointer).Label(choice.Label)
			bg, edge := pal.SettingsBG, pal.Hairline
			if active {
				bg, edge = pal.Selected.Over(pal.Paper), pal.SelectedBorder
			} else if btn.Hovered() || btn.Pressed() {
				bg = pal.Hover.Over(bg)
			}
			btn.Background(bg).Border(theme.GlassBorderWidth, edge)
			bui.Probe(btn, id)
			btn.Children(func() {
				ui.Column(c).AlignItems(ui.Center).Gap(theme.Space4).Children(func() {
					ui.Row(c).Children(func() {
						for _, dark := range []bool{false, true} {
							ui.Box(c).Size(56, 56).Draw(func(p *ui.Painter, r ui.Rect) {
								paintSwatch(p, r, choice.Swatch(dark), pal, false, false, dark)
							})
						}
					})
					t := bui.FadeText(c, choice.Label).MinWidth(0).FontSize(theme.FontBody).TextColor(pal.Text)
					if active {
						t.FontWeight(theme.WeightTitle)
					} else {
						t.FontWeight(theme.WeightControl)
					}
				})
			})
			if btn.Clicked() && !active && m.PluginHost != nil {
				m.themePickError = m.PluginHost.SelectTheme(false, choice.ID) != nil
				if !m.themePickError {
					m.themePickError = m.PluginHost.SelectTheme(true, choice.ID) != nil
				}
				m.requestRedraw()
			}
		}
	})
	if m.themePickError {
		ui.Text(c, theme.Tr("无法应用主题，请重试。", "Could not apply theme. Please try again.")).FontSize(theme.FontSmall).TextColor(pal.Danger)
	}

	row := func(label string, control func()) {
		ui.Row(c).FillWidth().Height(theme.HeightLarge).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space12).Children(func() {
			ui.Text(c, label).FontSize(theme.FontBody).TextColor(pal.Text).SingleLine()
			control()
		})
	}
	ui.Column(c.Key("onboarding-display")).FillWidth().Gap(theme.Space4).Children(func() {
		if theme.WindowGlassSupported() {
			glassOn := st.WindowGlassOn()
			label := theme.Tr("窗口透明", "Translucency")
			row(label, func() {
				if theme.WindowGlassNeedsRestart(glassOn) {
					ui.Text(c, theme.Tr("重启后生效", "Applies after restart")).
						FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
				}
				if bui.Switch(c, "onboarding-window-glass", label, &glassOn) {
					on := glassOn
					m.mutateState(func(s *model.AppState) { s.WindowGlass = &on })
				}
			})
		}
		fullWidth := st.FullWidth
		fullWidthLabel := theme.Tr("全宽正文", "Full-Width Text")
		row(fullWidthLabel, func() {
			if bui.Switch(c, "onboarding-full-width", fullWidthLabel, &fullWidth) {
				on := fullWidth
				theme.SetFullWidth(on)
				m.mutateState(func(s *model.AppState) { s.FullWidth = on })
			}
		})
		showTitle := st.ShowNoteTitleOn()
		showTitleLabel := theme.Tr("页面顶部显示标题", "Show Note Title at Top")
		row(showTitleLabel, func() {
			if bui.Switch(c, "onboarding-show-title", showTitleLabel, &showTitle) {
				on := showTitle
				m.mutateState(func(s *model.AppState) { s.ShowNoteTitle = &on })
			}
		})
		modes := []model.LineHeightMode{model.LineHeightTight, model.LineHeightNormal, model.LineHeightLoose}
		lhIdx := 1
		for i, mode := range modes {
			if st.LineHeight == mode {
				lhIdx = i
			}
		}
		row(theme.Tr("行高", "Line Height"), func() {
			if bui.SegmentedControl(c, "onboarding-lh-seg", &lhIdx, []bui.SegmentOption{
				{ID: "onboarding-lh-tight", Label: theme.Tr("紧凑", "Compact")},
				{ID: "onboarding-lh-normal", Label: theme.Tr("标准", "Standard")},
				{ID: "onboarding-lh-loose", Label: theme.Tr("宽松", "Relaxed")},
			}) {
				picked := modes[lhIdx]
				edFont, cdFont, _ := theme.Typography()
				theme.SetTypography(edFont, cdFont, picked)
				m.mutateState(func(s *model.AppState) { s.LineHeight = picked })
			}
		})
	})
}

func (m *Manager) onboardingFooter(c *ui.Context, act OnboardingActions) {
	if m.onboardErr {
		ui.Text(c, theme.Tr("无法打开这个文件夹，请重新选择。", "Could not open this folder. Please choose another.")).FontSize(theme.FontSmall).TextColor(theme.Ocean().Danger)
	}
	finish := func() {
		m.mutateState(func(s *model.AppState) { s.Onboarding = 0 })
		m.onboardDone = true
		m.requestRedraw()
	}
	ui.Row(c.Key("onboarding-footer")).FillWidth().Gap(theme.Space8).Children(func() {
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "onboarding-left", Label: theme.Tr("跳过", "Skip"), Style: bui.ButtonSecondary, Height: theme.HeightLarge, PaddingX: theme.Space16}).Clicked() {
			finish()
		}
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "onboarding-next", Label: theme.Tr("选择笔记文件夹", "Choose notes folder"), Style: bui.ButtonPrimary, Height: theme.HeightLarge, Grow: 1}).Clicked() && act.ChooseFolder != nil {
			act.ChooseFolder(func(path string) {
				if path == "" || !NeedsOnboarding(m.currentState()) {
					return
				}
				if act.OpenNotebook == nil || act.OpenNotebook(path) != nil {
					m.onboardErr = true
					m.requestRedraw()
					return
				}
				finish()
			})
		}
	})
}

// Start on the first workspace frame so opening a large folder never eats the transition.
func (m *Manager) renderOnboardingCompletion(c *ui.Context) {
	if !m.onboardDone {
		return
	}
	if m.onboardStart.IsZero() {
		m.onboardStart = c.Now()
	}
	elapsed := c.Now().Sub(m.onboardStart)
	if elapsed >= 900*time.Millisecond || c.Preferences().ReduceMotion {
		m.onboardDone = false
		m.onboardStart = time.Time{}
		return
	}
	c.AnimationFrame()
	ease := func(t float32) float32 { t = min(max(t, 0), 1); return t * t * (3 - 2*t) }
	ms := float32(elapsed) / float32(time.Millisecond)
	enter, exit := ease(ms/300), ease((ms-540)/360)
	scale := 0.82 + 0.18*enter + 0.09*exit
	pal := theme.Ocean()
	ui.Column(c.Key("onboarding-complete")).Absolute().Left(0).Right(0).Top(0).Bottom(0).ZIndex(100).Center().Gap(theme.Space12).Background(pal.Paper).Opacity(1 - exit).Children(func() {
		ui.Image(c.Key("onboarding-logo"), aboutLogo()).Size(80, 80).TransformOrigin(0.5, 0.5).Scale(scale, scale).Opacity(enter)
		ui.Text(c, theme.Tr("设置完成", "All set")).FontSize(theme.FontSettingsTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).Opacity(ease((ms - 100) / 250))
	})
}
