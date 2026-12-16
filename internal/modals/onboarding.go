package modals

import (
	"os"
	"path/filepath"
	"strings"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	onboardingPages      = 2
	onboardingPanelWidth = float32(352)
)

// OnboardingActions are the workspace operations the first-run guide needs.
type OnboardingActions struct {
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

func onboardingNewFolder() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Documents", theme.Tr("Block 笔记", "Block Notes"))
}

func onboardingShortPath(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return filepath.Join("~", rest)
		}
	}
	return path
}

// RenderOnboarding draws the two-page first-run guide: look on page one,
// notes folder on page two, with a live window preview beside both.
func (m *Manager) RenderOnboarding(c *ui.Context, act OnboardingActions) {
	pal := theme.Ocean()
	st := m.currentState()
	page := min(max(st.Onboarding, 1), onboardingPages)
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
			m.onboardingProgress(c, page)
			if page == 1 {
				m.onboardingLook(c, st)
			} else {
				m.onboardingFolder(c, act)
			}
			ui.Box(c).Grow(1)
			m.onboardingFooter(c, page, act)
		})
		if showPreview {
			m.onboardingPreview(c, st, winW-onboardingPanelWidth)
		}
	})
}

func (m *Manager) onboardingProgress(c *ui.Context, page int) {
	pal := theme.Ocean()
	ui.Row(c.Key("onboarding-progress")).FillWidth().AlignItems(ui.Center).Gap(theme.Space12).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space4).Children(func() {
			for i := range onboardingPages {
				col := pal.Accent
				if i >= page {
					col = pal.Selected.Over(pal.Paper)
				}
				ui.Box(c).Grow(1).Basis(0).Height(theme.Space4).Radius(theme.RadiusPill).Background(col)
			}
		})
		ui.Text(c, []string{"1/2", "2/2"}[page-1]).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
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

func (m *Manager) onboardingFolder(c *ui.Context, act OnboardingActions) {
	pal := theme.Ocean()
	ui.Column(c).FillWidth().Gap(theme.Space8).Children(func() {
		onboardingHeading(c, theme.Tr("笔记放在哪里", "Where to keep your notes"))
		ui.Text(c, theme.Tr("笔记就是这个文件夹里的 Markdown 文件。", "Notes are the Markdown files in that folder.")).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary)
	})
	option := func(id, label, note string, glyph icons.Icon, selected bool) bool {
		btn := ui.ButtonBase(c.Key(id)).FillWidth().Height(60).PaddingX(theme.Space16).Gap(theme.Space12).
			AlignItems(ui.Center).Justify(ui.Start).Radius(theme.RadiusMenuG).Cursor(ui.CursorPointer).Label(label)
		hovered, pressed := btn.Hovered(), btn.Pressed()
		bui.ChoiceRowSurface(btn, selected, hovered, pressed, false)
		bui.Probe(btn, id)
		btn.Children(func() {
			icons.DrawAnimated(c, glyph, theme.IconAction, pal.DuoIconColors(pal.Accent), hovered || selected)
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
				ui.Text(c, label).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
				ui.Text(c, note).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
			})
		})
		return btn.Clicked()
	}
	ui.Column(c.Key("onboarding-folders")).FillWidth().Gap(theme.Space8).Children(func() {
		if dir := onboardingNewFolder(); dir != "" {
			if option("onboarding-folder-new", theme.Tr("新建笔记文件夹", "Create a notes folder"), onboardingShortPath(dir), icons.FolderPlus, m.onboardNew) {
				m.onboardNew, m.onboardErr = true, false
				m.requestRedraw()
			}
		}
		note := theme.Tr("支持 Obsidian 和 Typora 的文件夹", "Works with Obsidian and Typora folders")
		picked := !m.onboardNew && m.onboardFolder != ""
		if picked {
			note = onboardingShortPath(m.onboardFolder)
		}
		if option("onboarding-folder-open", theme.Tr("打开已有文件夹", "Open an existing folder"), note, icons.FolderOpen, picked) && act.ChooseFolder != nil {
			act.ChooseFolder(func(path string) {
				m.onboardFolder, m.onboardNew, m.onboardErr = path, false, false
				m.requestRedraw()
			})
		}
		if m.onboardErr {
			ui.Text(c, theme.Tr("无法使用这个文件夹，请换一个。", "Could not use this folder. Please pick another.")).
				FontSize(theme.FontSmall).TextColor(pal.Danger).Margin(theme.Space4, 0, 0, 0)
		}
	})
}

func (m *Manager) onboardingFooter(c *ui.Context, page int, act OnboardingActions) {
	ui.Row(c.Key("onboarding-footer")).FillWidth().Gap(theme.Space8).Children(func() {
		leftLabel, nextLabel := theme.Tr("跳过", "Skip"), theme.Tr("下一步", "Next")
		blocked := false
		if page > 1 {
			leftLabel, nextLabel = theme.Tr("上一步", "Back"), theme.Tr("开始写", "Start writing")
			blocked = !m.onboardNew && m.onboardFolder == ""
		}
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
			ID: "onboarding-left", Label: leftLabel, Style: bui.ButtonSecondary, Height: theme.HeightLarge, PaddingX: theme.Space16,
		}).Clicked() {
			m.mutateState(func(s *model.AppState) { s.Onboarding = page - 1 })
		}
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
			ID: "onboarding-next", Label: nextLabel, Style: bui.ButtonPrimary, Height: theme.HeightLarge, Grow: 1, Disabled: blocked,
		}).Clicked() && !blocked {
			if page < onboardingPages {
				m.mutateState(func(s *model.AppState) { s.Onboarding = page + 1 })
				return
			}
			dir := m.onboardFolder
			if m.onboardNew {
				dir = onboardingNewFolder()
				if os.MkdirAll(dir, 0o755) != nil {
					dir = ""
				}
			}
			if dir == "" || act.OpenNotebook == nil || act.OpenNotebook(dir) != nil {
				m.onboardErr = true
				m.requestRedraw()
				return
			}
			m.onboardFolder, m.onboardNew = "", false
			m.mutateState(func(s *model.AppState) { s.Onboarding = 0 })
		}
	})
}

// onboardingPreview is a small Block window that follows every choice. It is
// built from the same palette and editor type as the real one.
func (m *Manager) onboardingPreview(c *ui.Context, st model.AppState, paneW float32) {
	pal := theme.Ocean()
	glass := theme.GlassShellEnabled()
	clear := theme.WindowGlassSupported() && st.WindowGlassOn()
	w := min(float32(600), max(float32(260), paneW-4*theme.Space24))
	h := w * 0.76
	chrome := pal.ShellChrome()

	// Stand-in for the desktop behind a translucent window.
	desk := pal.Shell.Mix(pal.Accent, 0.22)
	ground, side := chrome.Ground, pal.Sidebar
	if glass {
		ground = pal.Shell.Mix(pal.Text, 0.04)
	}
	if clear {
		ground, side = desk.Mix(ground, 0.45), pal.Sidebar.Alpha(0.72)
	}
	folder := theme.Tr("我的笔记", "My Notes")
	if m.onboardNew {
		folder = theme.Tr("Block 笔记", "Block Notes")
	} else if m.onboardFolder != "" {
		folder = filepath.Base(m.onboardFolder)
	}
	noteTitle := theme.Tr("海边的周末", "Weekend by the Sea")
	sideW := w * 0.27
	pad, radius := float32(0), float32(0)
	if glass {
		pad, radius = theme.Space6, theme.RadiusLG
	}

	ui.Column(c.Key("onboarding-preview")).Grow(1).MinWidth(0).FillHeight().Center().Background(pal.SettingsBG).IgnoreInput(true).Children(func() {
		win := ui.Column(c.Key("onboarding-preview-window")).Width(w).Height(h).Shrink(0).Radius(theme.RadiusLG).Clip().
			Background(ground).Border(theme.GlassBorderWidth, pal.Hairline)
		bui.Elevate(win, theme.ElevationPopover)
		win.Children(func() {
			if !glass {
				// Classic shell: one titlebar, a full-height sidebar, and a paper
				// card inset on the right and bottom. No divider down the middle.
				ui.Row(c).FillWidth().Height(theme.TitleBarHeight).Shrink(0).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(sideW).Shrink(0)
					tab := ui.Row(c).Height(theme.Space24).PaddingX(theme.Space10).AlignItems(ui.Center).
						Radius(theme.RadiusSM).Background(chrome.Card).Border(theme.GlassBorderWidth, chrome.TabBorder)
					tab.Children(func() {
						ui.Text(c, noteTitle).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
					})
				})
			}
			ui.Row(c).Grow(1).MinHeight(0).FillWidth().Padding(pad).Gap(pad).Children(func() {
				ui.Column(c).Width(sideW).Shrink(0).FillHeight().Padding(theme.Space10, theme.Space6).Gap(theme.Space2).
					Radius(radius).Background(side).Clip().Children(func() {
					line := func(text string, selected, muted bool) {
						r := ui.Row(c).FillWidth().Height(theme.Space20).PaddingX(theme.Space6).AlignItems(ui.Center).Radius(theme.RadiusXS)
						fg := pal.Text
						if muted {
							fg = pal.TextSecondary
						}
						if selected {
							r.Background(pal.Selected)
						}
						r.Children(func() {
							ui.Text(c, text).FontSize(theme.FontMeta).TextColor(fg).SingleLine().Ellipsis("…")
						})
					}
					line(folder, false, true)
					line(noteTitle, true, false)
					line(theme.Tr("读书摘录", "Reading notes"), false, false)
					line(theme.Tr("买菜清单", "Groceries"), false, false)
				})
				paper := ui.Column(c).Grow(1).MinWidth(0).FillHeight()
				if !glass {
					paper.Padding(0, theme.SolidShellInset, theme.SolidShellInset, 0)
				}
				paper.Children(func() {
					card := ui.Column(c).Fill().Radius(radius).Background(pal.Paper).Clip().AlignItems(ui.Center)
					if !glass {
						card.Radius(theme.RadiusLG)
						bui.Elevate(card, theme.ElevationCard)
					}
					card.Children(func() {
						top := theme.Space20
						if glass {
							ui.Row(c).FillWidth().Padding(theme.Space8, theme.Space8, 0, theme.Space8).Children(func() {
								pill := ui.Row(c).Height(theme.Space24).PaddingX(theme.Space10).AlignItems(ui.Center).
									Radius(theme.RadiusPill).Background(pal.Paper).Border(theme.GlassBorderWidth, pal.Hairline)
								pill.Children(func() {
									ui.Text(c, noteTitle).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
								})
							})
							top = theme.Space12
						}
						measure := float32(0.62)
						if st.FullWidth {
							measure = 0.9
						}
						inset := float32(0)
						if !glass {
							inset = theme.SolidShellInset
						}
						bodyW := (w - sideW - 2*pad - inset) * measure
						font, size := theme.ResolvedEditorFont(), theme.FontSmall
						lead := size * st.LineHeight.Factor()
						ui.Column(c).Width(bodyW).Padding(top, 0, 0, 0).Gap(theme.Space8).Children(func() {
							if st.ShowNoteTitleOn() {
								ui.Text(c, noteTitle).Font(font).FontSize(theme.FontSettingsTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine()
							}
							ui.Text(c, theme.Tr(
								"天还没亮，渔船就出港了。我们沿着防波堤走到灯塔，风里有一点盐的味道。回来的路上买了刚出炉的面包，坐在台阶上分着吃完。",
								"The boats left before dawn. We walked the breakwater out to the lighthouse with salt on the wind, then shared warm bread on the steps on the way back.",
							)).Font(font).FontSize(size).FixedLineHeight(lead).TextColor(pal.Text)
							ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
								ui.Box(c).Size(theme.Space12, theme.Space12).Radius(theme.RadiusXS).Border(1, pal.BtnBorder)
								ui.Text(c, theme.Tr("订周六早上的船票", "Book Saturday’s early boat")).Font(font).FontSize(size).FixedLineHeight(lead).TextColor(pal.Text).SingleLine()
							})
						})
					})
				})
			})
		})
	})
}
