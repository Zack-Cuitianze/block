package pluginui

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"block/internal/icons"
	"block/internal/modals"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	storedata "block/store"
	"github.com/egoist/mygo/ui"
)

const storeHeroAutoAdvance = 5 * time.Second

type storeHeroSpec struct {
	PluginID string
	Tone     theme.StoreHeroTone
}

// storeHeroTones cycles through featured slides in store/featured.json order.
var storeHeroTones = []theme.StoreHeroTone{theme.StoreHeroToneOcean, theme.StoreHeroToneAmber, theme.StoreHeroToneViolet}

type storeHeroSlide struct {
	spec storeHeroSpec
	card storeCard
}

var storeHeroCatalog = loadStoreHeroCatalog()

var bundledHeroes = func() map[string]*ui.SVG {
	out := make(map[string]*ui.SVG)
	for _, spec := range storeHeroCatalog {
		data := plugins.BuiltinHero(spec.PluginID)
		if len(data) == 0 {
			data, _ = storedata.Heroes.ReadFile("heroes/" + spec.PluginID + ".svg")
		}
		if len(data) > 0 {
			if svg, err := ui.ParseSVG(data); err == nil {
				out[spec.PluginID] = svg
			}
		}
	}
	return out
}()

func loadStoreHeroCatalog() []storeHeroSpec {
	var ids []string
	if err := json.Unmarshal(storedata.FeaturedJSON, &ids); err != nil {
		return nil
	}
	specs := make([]storeHeroSpec, 0, len(ids))
	for i, id := range ids {
		specs = append(specs, storeHeroSpec{PluginID: id, Tone: storeHeroTones[i%len(storeHeroTones)]})
	}
	return specs
}

type storeArtKey struct {
	url     string
	version string
}

var storeArtSlots = make(chan struct{}, 4)

// storeArtSVG returns store/<filename> from the installed package when present,
// otherwise fetches it from the plugin repository in the background.
func (ctrl *Controller) storeArtSVG(c *ui.Context, entry plugins.StoreAppEntry, filename string) *ui.SVG {
	if svg := ctrl.installedArtSVG(entry.ID, filename); svg != nil {
		return svg
	}
	if filename == "hero.svg" {
		if svg, ok := bundledHeroes[entry.ID]; ok {
			return svg
		}
	}
	ref := entry.ArtworkBaseURL()
	if ref == nil {
		return nil
	}
	ref.Path += filename
	key := storeArtKey{url: ref.String(), version: entry.Version}
	ctrl.storeArtMu.Lock()
	defer ctrl.storeArtMu.Unlock()
	if svg, found := ctrl.storeArt[key]; found {
		return svg
	}
	if len(ctrl.storeArt) >= 256 {
		return nil
	}
	if ctrl.storeArt == nil {
		ctrl.storeArt = make(map[storeArtKey]*ui.SVG)
	}
	ctrl.storeArt[key] = nil
	services := c.Services()
	go func() {
		storeArtSlots <- struct{}{}
		defer func() { <-storeArtSlots }()
		data, err := fetchStoreArt(ref, 512<<10)
		if err != nil {
			return
		}
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return
		}
		ctrl.storeArtMu.Lock()
		ctrl.storeArt[key] = svg
		ctrl.storeArtMu.Unlock()
		services.Invalidate()
	}()
	return nil
}

// fetchStoreArt races jsDelivr against raw.githubusercontent.com so domestic
// unproxied users and overseas users both get the fastest reachable SVG.
func fetchStoreArt(ref *url.URL, limit int64) ([]byte, error) {
	return fetchRepositoryMedia(context.Background(), ref, limit)
}

func (ctrl *Controller) installedArtSVG(id, filename string) *ui.SVG {
	if ctrl.sup == nil || id == "" {
		return nil
	}
	inst, ok := ctrl.sup.GetInstalled(id)
	if !ok || inst.InstallDir == "" {
		return nil
	}
	full := filepath.Join(inst.InstallDir, "store", filename)
	key := storeArtKey{url: full, version: inst.Manifest.Version}
	ctrl.storeArtMu.Lock()
	defer ctrl.storeArtMu.Unlock()
	if svg, found := ctrl.storeArt[key]; found {
		return svg
	}
	if ctrl.storeArt == nil {
		ctrl.storeArt = make(map[storeArtKey]*ui.SVG)
	}
	var svg *ui.SVG
	if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() && st.Size() <= 512<<10 {
		if data, err := os.ReadFile(full); err == nil {
			svg, _ = ui.ParseSVG(data)
		}
	}
	ctrl.storeArt[key] = svg
	return svg
}

// pluginIconArt returns the store icon for an installed plugin (local package first, then repository).
func (ctrl *Controller) pluginIconArt(c *ui.Context, m plugins.Manifest) *ui.SVG {
	return ctrl.storeArtSVG(c, plugins.StoreAppEntry{ID: m.ID, Repo: m.Repo, Version: m.Version}, "icon.svg")
}

func renderStorePluginIcon(
	c *ui.Context,
	ctrl *Controller,
	entry plugins.StoreAppEntry,
	boxSize, glyphSize, radius float32,
	fallbackBG, fallbackBorder ui.Color,
	fallbackColors theme.IconColors,
	active bool,
) {
	if svg := ctrl.storeArtSVG(c, entry, "icon.svg"); svg != nil {
		ui.Image(c, svg.WithDark(theme.IsDark())).Size(boxSize, boxSize).Shrink(0)
		return
	}
	box := ui.Box(c).Size(boxSize, boxSize).Shrink(0).Center().Radius(radius).Background(fallbackBG)
	if fallbackBorder.A > 0 {
		box.Border(1, fallbackBorder)
	}
	box.Children(func() {
		DrawDuoSpecAnimated(c, entry.Icon, glyphSize, fallbackColors, active)
	})
}

func resolveStoreHeroSlides(ctrl *Controller) []storeHeroSlide {
	if ctrl == nil {
		return nil
	}
	base := ctrl.storeBase()
	if len(base.items) == 0 {
		return nil
	}
	byID := make(map[string]storeBaseItem, len(base.items))
	for _, it := range base.items {
		if it.entry.DownloadURL != "" {
			byID[it.entry.ID] = it
		}
	}
	slides := make([]storeHeroSlide, 0, len(storeHeroCatalog))
	for _, spec := range storeHeroCatalog {
		it, ok := byID[spec.PluginID]
		if !ok {
			continue
		}
		slides = append(slides, storeHeroSlide{
			spec: spec,
			card: storeCard{
				entry:       it.entry,
				installed:   it.installed,
				downloads:   it.downloads,
				isInstalled: it.isInstalled,
				source:      it.source,
			},
		})
	}
	return slides
}

func renderStoreHero(
	c *ui.Context,
	ctrl *Controller,
	locale, installingID string,
	onSelectTab func(nextTab string),
) {
	slides := resolveStoreHeroSlides(ctrl)
	if len(slides) == 0 {
		return
	}
	idx := ctrl.storeHeroIndex
	if idx < 0 || idx >= len(slides) {
		idx = 0
		ctrl.storeHeroIndex = 0
	}
	now := c.Now()
	if ctrl.storeHeroLastSwitch.IsZero() {
		ctrl.storeHeroLastSwitch = now
	}

	slide := slides[idx]
	dir := ctrl.storeHeroDir
	if dir == 0 {
		dir = 1
	}
	entry := slide.card.entry
	pal := theme.Ocean()
	hc := pal.StoreHero(slide.spec.Tone)
	name := entry.Name.Resolve(locale)
	summary := strings.TrimSpace(entry.Summary.Resolve(locale))
	busy := ctrl.sup.IsInstalling(entry.ID)
	hasSettings := slide.card.isInstalled &&
		slide.card.installed.Manifest.HasSettingsPage() &&
		entry.ID != plugins.DiagnosticsPluginID

	wrap := ui.Column(c.Key("app-store-hero")).FillWidth().MinWidth(0).Gap(theme.Space10)
	bui.Probe(wrap, "app-store-hero")

	cardHovered := false
	pagerHovered := false
	autoActive := len(slides) > 1 && !ctrl.storeHeroPaused && installingID == "" && !c.Preferences().ReduceMotion
	// The countdown fill is read as the pager paints, so the 5-second fill
	// repaints the capsule alone instead of building the window every frame.
	countdownAt := func(now time.Time) (float32, bool) {
		elapsed := ctrl.storeHeroElapsed
		if ctrl.storeHeroLive {
			elapsed += max(now.Sub(ctrl.storeHeroLastSwitch), 0)
		}
		return min(max(float32(elapsed)/float32(storeHeroAutoAdvance), 0), 1), ctrl.storeHeroLive
	}

	wrap.Children(func() {
		card := ui.ButtonBase(c.Key("app-store-hero-card")).
			FillWidth().MinWidth(0).Height(theme.StoreHeroHeight).
			Radius(theme.RadiusXL).Clip().Cursor(ui.CursorPointer).Label(name).
			ChildExit(bui.CarouselSlideExit(dir))
		hovered, pressed := card.Hovered(), card.Pressed()
		cardHovered = hovered || pressed

		bgStart := card.AnimateColor("heroBgS", hc.BGStart, bui.HeroSurfaceFade)
		bgMid := card.AnimateColor("heroBgM", hc.BGMid, bui.HeroSurfaceFade)
		bgEnd := card.AnimateColor("heroBgE", hc.BGEnd, bui.HeroSurfaceFade)
		glowPrimary := card.AnimateColor("heroGlowP", hc.GlowPrimary, bui.HeroSurfaceFade)
		glowSecondary := card.AnimateColor("heroGlowS", hc.GlowSecondary, bui.HeroSurfaceFade)
		progressAccent := card.AnimateColor("heroProgAcc", hc.AccentBG, bui.HeroSurfaceFade)
		targetBorder := hc.Border
		if hovered || pressed {
			targetBorder = hc.HoverBorder
		}
		borderCol := card.AnimateColor("heroBorder", targetBorder, bui.FadeColor)

		card.Draw(func(p *ui.Painter, bounds ui.Rect) {
			p.FillGradient(bounds, ui.LinearGradient{
				Angle: 128,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: bgStart, At: 0},
					{Color: bgMid, At: 0.52},
					{Color: bgEnd, At: 1},
				},
			}, theme.RadiusXL)
			p.FillRadialGradient(bounds, ui.RadialGradient{
				Center: ui.Point{X: 0.78, Y: 0.28},
				Radius: max(bounds.W*0.46, bounds.H*1.15),
				Oklab:  true,
				Stops: []ui.GradientStop{
					{Color: glowPrimary, At: 0},
					{Color: glowPrimary.Alpha(0), At: 1},
				},
			}, theme.RadiusXL)
			p.FillRadialGradient(bounds, ui.RadialGradient{
				Center: ui.Point{X: 0.16, Y: 0.90},
				Radius: max(bounds.W*0.34, bounds.H*0.95),
				Oklab:  true,
				Stops: []ui.GradientStop{
					{Color: glowSecondary, At: 0},
					{Color: glowSecondary.Alpha(0), At: 1},
				},
			}, theme.RadiusXL)
			p.Stroke(bounds, borderCol, theme.RadiusXL, 1)
		})

		glassShell := theme.GlassShellEnabled()
		var cardW float32
		showArt := true
		if !glassShell {
			cardW = card.Bounds().W
			showArt = cardW <= 0 || cardW >= theme.StoreHeroMinArtWidth
		}
		var heroArt *ui.SVG
		if showArt {
			heroArt = ctrl.storeArtSVG(c, entry, "hero.svg")
		}

		actionHandled := false
		actionHovered := false

		card.Children(func() {
			inner := ui.Row(c.Key("app-store-hero-slide-"+entry.ID)).
				Absolute().Fill().MinWidth(0).
				Padding(theme.StoreHeroPadY, theme.StoreHeroPadX).
				Gap(theme.Space20).AlignItems(ui.Center).Justify(ui.SpaceBetween).
				Transition(bui.CarouselSlideTransition(dir))

			inner.Children(func() {
				// Left editorial copy and action column.
				copyCol := ui.Column(c).Grow(1).MinWidth(0).FillHeight().Justify(ui.SpaceBetween).Gap(theme.Space12)
				if showArt {
					copyCol.MaxWidth(theme.StoreHeroCopyMaxW)
					if glassShell {
						copyCol.Basis(theme.StoreHeroCopyMaxW)
					}
				}
				copyCol.Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space12).Children(func() {
						ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space12).AlignItems(ui.Center).Children(func() {
							sc := pal.StoreCard()
							renderStorePluginIcon(
								c, ctrl, entry,
								theme.StoreHeroIconSize, theme.StoreIconGlyphSize, theme.RadiusLG,
								sc.IconBG, sc.IconBorder, pal.DuoIconColors(pal.Text), false,
							)
							ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
								bui.FadeText(c, name).
									FontSize(theme.FontPage).FixedLineHeight(theme.LinePage).
									FontWeight(theme.WeightTitle).TextColor(pal.Text).
									MinWidth(0).Shrink(1)
								if storeAppIsBeta(entry, slide.card.installed, slide.card.isInstalled) {
									bui.BetaBadge(c, true)
								}
								if slide.card.installed.NeedsUpdate {
									renderPluginUpdateRequired(c)
								}
							})
						})
						if summary != "" {
							ui.Text(c, summary).
								FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
								TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
						}
					})

					actions := ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center)
					if glassShell {
						actions.Wrap()
					}
					actions.Children(func() {
						pHandled, pHovered := renderStoreHeroPrimaryAction(c, ctrl, slide.card, hc, busy, hasSettings, installingID, onSelectTab)
						if pHandled {
							actionHandled = true
						}
						if pHovered {
							actionHovered = true
						}
						dHandled, dHovered := renderStoreHeroDetailButton(c, ctrl, slide.card, hc)
						if dHandled {
							actionHandled = true
						}
						if dHovered {
							actionHovered = true
						}
					})
				})

				if showArt {
					artW := theme.StoreHeroArtMaxW
					if cardW > 0 {
						avail := cardW - theme.StoreHeroPadX*2 - theme.Space20 - theme.StoreHeroCopyMaxW
						if avail < artW {
							artW = max(avail, min(cardW*0.44, theme.StoreHeroArtMaxW))
						}
					}
					artH := artW * (220.0 / 460.0)
					if artH > theme.StoreHeroArtH {
						artH = theme.StoreHeroArtH
						artW = artH * (460.0 / 220.0)
					}
					artBox := ui.Box(c.Key("app-store-hero-art-" + entry.ID)).Center().PassThrough().
						Transition(bui.CarouselArtParallaxTransition(dir))
					if glassShell {
						artBox.Basis(0).Grow(1).MinWidth(0).MaxWidth(artW).
							Height(artH).MaxHeightPercent(100).Clip()
					} else {
						artBox.Size(artW, artH).Shrink(0)
					}
					hoverTarget := float32(0)
					if hovered && !c.Preferences().ReduceMotion {
						hoverTarget = 1
					}
					artLift := card.AnimateTo("heroArtHover", hoverTarget, bui.TreeDrawerOpen)
					if artLift > 0.001 {
						artBox.Translate(0, -2.5*artLift).Scale(1+0.02*artLift, 1+0.02*artLift)
					}
					artBox.Children(func() {
						if heroArt != nil {
							image := ui.Image(c, heroArt.WithDark(theme.IsDark()))
							if glassShell {
								image.Fill().MinWidth(0).Fit(ui.Contain)
							} else {
								image.Size(artW, artH)
							}
							return
						}
						DrawDuoSpecAnimated(c, entry.Icon, min(artW, artH, theme.StoreHeroFallbackGlyph), pal.DuoIconColors(hc.AccentBG), false)
					})
				}
			})
		})

		bui.Probe(card, "app-store-hero-card")
		if !actionHandled && !actionHovered && card.Clicked() {
			ctrl.closeStoreMenus()
			ctrl.openStoreReadme(entry, slide.card.installed)
			c.Invalidate()
		}

		if len(slides) > 1 {
			navRow := ui.Row(c.Key("app-store-hero-nav")).
				FillWidth().MinWidth(0).Gap(theme.Space8).
				AlignItems(ui.Center).Justify(ui.Center)
			navRow.Children(func() {
				prevBtn := bui.IconButton(c, icons.ChevronLeft, bui.IconButtonOptions{
					ID:       "app-store-hero-prev",
					Label:    theme.Tr("上一个推荐", "Previous featured"),
					Tooltip:  theme.Tr("上一个推荐", "Previous featured"),
					Variant:  bui.IconPlain,
					Size:     theme.IconButtonBox,
					IconSize: theme.IconInline,
				})
				if prevBtn.Hovered() {
					pagerHovered = true
				}
				if prevBtn.Clicked() {
					ctrl.selectStoreHero((idx-1+len(slides))%len(slides), -1, true, now)
					c.Invalidate()
				}

				pager := bui.DotPager(c, bui.DotPagerOptions{
					PagerID:          "app-store-hero-pager",
					IDPrefix:         "app-store-hero-dot",
					Count:            len(slides),
					Active:           idx,
					CountdownMode:    true,
					CountdownRunning: autoActive,
					CountdownAt:      countdownAt,
					AccentColor:      progressAccent,
					SlotTooltip: func(slot int) *bui.TooltipSpec {
						if slot < 0 || slot >= len(slides) {
							return nil
						}
						return &bui.TooltipSpec{
							Rows: []bui.TooltipRow{{Trigger: slides[slot].card.entry.Name.Resolve(locale)}},
						}
					},
					OnSelect: func(slot int) {
						if slot == idx {
							return
						}
						stepDir := 1
						if slot < idx {
							stepDir = -1
						}
						ctrl.selectStoreHero(slot, stepDir, true, now)
						c.Invalidate()
					},
				})
				if pager.Hovered() {
					pagerHovered = true
				}

				nextBtn := bui.IconButton(c, icons.ChevronRight, bui.IconButtonOptions{
					ID:       "app-store-hero-next",
					Label:    theme.Tr("下一个推荐", "Next featured"),
					Tooltip:  theme.Tr("下一个推荐", "Next featured"),
					Variant:  bui.IconPlain,
					Size:     theme.IconButtonBox,
					IconSize: theme.IconInline,
				})
				if nextBtn.Hovered() {
					pagerHovered = true
				}
				if nextBtn.Clicked() {
					ctrl.selectStoreHero((idx+1)%len(slides), 1, true, now)
					c.Invalidate()
				}
			})
		}
	})

	// Gentle auto-advance only while untouched, unhovered, and motion is allowed.
	ctrl.storeHeroLive = false
	if autoActive {
		if cardHovered || pagerHovered {
			ctrl.storeHeroLastSwitch = now
		} else {
			if delta := now.Sub(ctrl.storeHeroLastSwitch); delta > 0 {
				ctrl.storeHeroElapsed += delta
			}
			ctrl.storeHeroLastSwitch = now
			if ctrl.storeHeroElapsed >= storeHeroAutoAdvance {
				ctrl.selectStoreHero((idx+1)%len(slides), 1, false, now)
				c.Invalidate()
			} else {
				ctrl.storeHeroLive = true
				c.After(storeHeroAutoAdvance - ctrl.storeHeroElapsed)
			}
		}
	}
}

func renderStoreHeroPrimaryAction(
	c *ui.Context,
	ctrl *Controller,
	card storeCard,
	hc theme.StoreHeroColors,
	busy, hasSettings bool,
	installingID string,
	onSelectTab func(nextTab string),
) (handled, hovered bool) {
	pal := theme.Ocean()
	entry := card.entry
	hasUpdate := card.isInstalled && entry.ID != plugins.DiagnosticsPluginID && storeEntryHasUpdate(entry, card.installed)
	updating, done, prog, startedAt := ctrl.storeUpdateState(c, entry, card.installed, card.isInstalled)

	if hasUpdate || updating || done {
		pluginBusy := ctrl.sup.IsPluginBusyAnyNotebook(entry.ID)
		disabled := (installingID != "" && !updating) || (pluginBusy && !updating)
		btn := bui.UpdateActionButton(c, bui.UpdateActionOptions{
			ID:              "app-store-hero-primary-" + entry.ID,
			Label:           theme.Tr("更新", "Update"),
			BusyLabel:       theme.Tr("更新中", "Updating"),
			DoneLabel:       theme.Tr("已更新", "Updated"),
			Disabled:        disabled,
			Updating:        updating,
			Done:            done,
			Progress:        prog,
			StartedAt:       startedAt,
			Height:          theme.HeightControl,
			PaddingX:        theme.Space16,
			Radius:          theme.RadiusMD,
			CustomBG:        hc.AccentBG,
			CustomHoverBG:   hc.AccentHoverBG,
			CustomPressedBG: hc.AccentPressedBG,
			CustomFG:        hc.AccentFG,
		})
		hovered = btn.Hovered()
		if btn.Clicked() && !updating && !done && !disabled {
			handled = true
			ctrl.closeStoreMenus()
			ctrl.RequestInstallEntry(entry, ctrl.clearPluginState)
		}
		return handled, hovered
	}

	if card.isInstalled && hasSettings {
		btn := renderStoreHeroSurfaceButton(c, "app-store-hero-primary-"+entry.ID, theme.Tr("打开", "Open"), hc, busy)
		hovered = btn.Hovered()
		if btn.Clicked() && !busy {
			handled = true
			ctrl.closeStoreMenus()
			if onSelectTab != nil {
				onSelectTab(modals.TabPluginPrefix + entry.ID)
			} else {
				ctrl.openStoreReadme(entry, card.installed)
				c.Invalidate()
			}
		}
		return handled, hovered
	}

	if card.isInstalled {
		pill := ui.Row(c.Key("app-store-hero-installed-"+entry.ID)).
			Height(theme.HeightControl).PaddingX(theme.Space12).Gap(theme.Space6).
			Radius(theme.RadiusMD).Background(hc.SurfaceBtnBG).Border(1, hc.SurfaceBtnBorder).
			AlignItems(ui.Center).Shrink(0)
		pill.Children(func() {
			icons.Draw(c, icons.Check, theme.IconInline, pal.MinimalIconColors(pal.TextSecondary))
			ui.Text(c, theme.Tr("已安装", "Installed")).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
		})
		return false, pill.Hovered()
	}

	label := theme.Tr("安装", "Install")
	if busy {
		label = theme.Tr("安装中", "Installing")
	}
	disabled := installingID != "" && !busy
	btn := renderStoreHeroAccentButton(c, "app-store-hero-primary-"+entry.ID, label, hc, false, disabled, busy)
	hovered = btn.Hovered()
	if btn.Clicked() && !busy && !disabled {
		handled = true
		ctrl.closeStoreMenus()
		ctrl.RequestInstallEntry(entry, ctrl.clearPluginState)
	}
	return handled, hovered
}

func renderStoreHeroAccentButton(
	c *ui.Context,
	id, label string,
	hc theme.StoreHeroColors,
	leadingDot, disabled, loading bool,
) ui.Element {
	btn := ui.ButtonBase(c.Key(id)).
		Height(theme.HeightControl).PaddingX(theme.Space16).Gap(theme.Space6).
		Radius(theme.RadiusMD).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Label(label)
	if disabled {
		btn.Disabled(true).Opacity(theme.DisabledOpacity)
	} else {
		btn.Cursor(ui.CursorPointer)
	}
	hovered := !disabled && btn.Hovered()
	pressed := !disabled && btn.Pressed()
	bg := hc.AccentBG
	if pressed {
		bg = hc.AccentPressedBG
	} else if hovered {
		bg = hc.AccentHoverBG
	}
	bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	bui.TactileButton(btn, hovered, pressed, false)
	btn.Children(func() {
		if leadingDot && !loading {
			ui.Box(c).Size(theme.StoreStatusDotSize, theme.StoreStatusDotSize).
				Shrink(0).Radius(theme.RadiusPill).Background(hc.AccentFG)
		}
		ui.Text(c, label).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			FontWeight(theme.WeightControl).TextColor(hc.AccentFG).SingleLine()
	})
	bui.Probe(btn, id)
	return btn
}

func renderStoreHeroSurfaceButton(
	c *ui.Context,
	id, label string,
	hc theme.StoreHeroColors,
	disabled bool,
) ui.Element {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(id)).
		Height(theme.HeightControl).PaddingX(theme.Space12).Gap(theme.Space6).
		Radius(theme.RadiusMD).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Label(label)
	if disabled {
		btn.Disabled(true).Opacity(theme.DisabledOpacity)
	} else {
		btn.Cursor(ui.CursorPointer)
	}
	hovered := !disabled && btn.Hovered()
	pressed := !disabled && btn.Pressed()
	bg := hc.SurfaceBtnBG
	if hovered || pressed {
		bg = hc.SurfaceBtnHoverBG
	}
	bui.AnimateSurfaceColors(btn, bg, hc.SurfaceBtnBorder, true)
	bui.TactileButton(btn, hovered, pressed, false)
	btn.Children(func() {
		ui.Text(c, label).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
	})
	bui.Probe(btn, id)
	return btn
}

func renderStoreHeroDetailButton(
	c *ui.Context,
	ctrl *Controller,
	card storeCard,
	hc theme.StoreHeroColors,
) (handled, hovered bool) {
	label := theme.Tr("查看详情", "Details")
	btn := renderStoreHeroSurfaceButton(c, "app-store-hero-detail-"+card.entry.ID, label, hc, false)
	hovered = btn.Hovered()
	if btn.Clicked() {
		handled = true
		ctrl.closeStoreMenus()
		ctrl.openStoreReadme(card.entry, card.installed)
		c.Invalidate()
	}
	return handled, hovered
}
