package pluginui

import (
	"encoding/json"
	"strconv"
	"time"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	storedata "block/store"
	"github.com/egoist/mygo/ui"
)

const storeFeaturedAutoAdvance = 5 * time.Second

var storeFeaturedTones = []theme.StoreHeroTone{theme.StoreHeroToneOcean, theme.StoreHeroToneAmber, theme.StoreHeroToneViolet}

var storeFeaturedIDs = func() []string {
	var ids []string
	_ = json.Unmarshal(storedata.FeaturedJSON, &ids)
	return ids
}()

// Featured plugins from store/featured.json that the current catalog can install.
func storeFeaturedCards(ctrl *Controller) []storeCard {
	base := ctrl.storeBase()
	byID := make(map[string]storeBaseItem, len(base.items))
	for _, it := range base.items {
		if it.entry.DownloadURL != "" {
			byID[it.entry.ID] = it
		}
	}
	cards := make([]storeCard, 0, len(storeFeaturedIDs))
	for _, id := range storeFeaturedIDs {
		if it, ok := byID[id]; ok {
			cards = append(cards, storeCard{entry: it.entry, installed: it.installed, downloads: it.downloads, isInstalled: it.isInstalled, source: it.source})
		}
	}
	return cards
}

// The featured slot shares the recently-updated shelf so the carousel adds no height.
func renderStoreFeaturedCard(c *ui.Context, ctrl *Controller, slides []storeCard, locale, installingID string, onSelectTab func(string)) {
	idx := ctrl.storeHeroIndex
	if idx < 0 || idx >= len(slides) {
		idx = 0
		ctrl.storeHeroIndex = 0
	}
	now := c.Now()
	if ctrl.storeHeroLastSwitch.IsZero() {
		ctrl.storeHeroLastSwitch = now
	}
	dir := ctrl.storeHeroDir
	if dir == 0 {
		dir = 1
	}
	card := slides[idx]
	entry := card.entry
	pal := theme.Ocean()
	sc := pal.StoreCard()
	hc := pal.StoreHero(storeFeaturedTones[idx%len(storeFeaturedTones)])
	autoActive := len(slides) > 1 && !ctrl.storeHeroPaused && installingID == "" && !c.Preferences().ReduceMotion

	box := ui.ButtonBase(c.Key("app-store-featured")).Basis(0).Grow(1.5).MinWidth(0).Height(theme.StoreNewCardHeight).
		Radius(theme.RadiusLG).Clip().Cursor(ui.CursorPointer).Label(entry.Name.Resolve(locale)).
		ChildExit(bui.CarouselSlideExit(dir))
	hovered, pressed := box.Hovered(), box.Pressed()
	bgStart := box.AnimateColor("featBgS", hc.BGStart, bui.HeroSurfaceFade)
	bgMid := box.AnimateColor("featBgM", hc.BGMid, bui.HeroSurfaceFade)
	bgEnd := box.AnimateColor("featBgE", hc.BGEnd, bui.HeroSurfaceFade)
	border := hc.Border
	if hovered || pressed {
		border = hc.HoverBorder
	}
	borderCol := box.AnimateColor("featBorder", border, bui.FadeColor)
	box.Draw(func(p *ui.Painter, bounds ui.Rect) {
		p.FillGradient(bounds, ui.LinearGradient{Angle: 100, Oklab: true, Stops: []ui.GradientStop{
			{Color: bgStart, At: 0}, {Color: bgMid, At: 0.52}, {Color: bgEnd, At: 1},
		}}, theme.RadiusLG)
		p.Stroke(bounds, borderCol, theme.RadiusLG, 1)
	})
	bui.TactileCard(box, hovered, pressed, false, false)

	handled, actionHovered, pagerHovered := false, false, false
	box.Children(func() {
		ui.Column(c.Key("app-store-featured-slide-"+entry.ID)).Absolute().Fill().MinWidth(0).Padding(theme.Space10).
			Justify(ui.SpaceBetween).Transition(bui.CarouselSlideTransition(dir)).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				renderStorePluginIcon(c, ctrl, entry, theme.HeightCompact, theme.IconRow, theme.RadiusMD,
					sc.IconBG, sc.IconBorder, pal.DuoIconColors(hc.AccentBG), hovered || pressed)
				ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						bui.FadeText(c, entry.Name.Resolve(locale)).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
							FontWeight(theme.WeightTitle).TextColor(pal.Text).MinWidth(0).Shrink(1)
						bui.SemanticTag(c, bui.TagOptions{Label: theme.Tr("精选", "Featured"), Compact: true})
					})
					bui.FadeText(c, entry.Summary.Resolve(locale)).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).MinWidth(0)
				})
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				if len(slides) > 1 {
					prev := bui.IconButton(c, icons.ChevronLeft, bui.IconButtonOptions{
						ID: "app-store-featured-prev", Label: theme.Tr("上一个精选", "Previous featured"),
						Tooltip: theme.Tr("上一个精选", "Previous featured"), Variant: bui.IconPlain,
						Size: theme.HeightCompact, IconSize: theme.IconInline,
					})
					if prev.Clicked() {
						ctrl.selectStoreHero((idx-1+len(slides))%len(slides), -1, true, now)
						c.Invalidate()
					}
					next := bui.IconButton(c, icons.ChevronRight, bui.IconButtonOptions{
						ID: "app-store-featured-next", Label: theme.Tr("下一个精选", "Next featured"),
						Tooltip: theme.Tr("下一个精选", "Next featured"), Variant: bui.IconPlain,
						Size: theme.HeightCompact, IconSize: theme.IconInline,
					})
					if next.Clicked() {
						ctrl.selectStoreHero((idx+1)%len(slides), 1, true, now)
						c.Invalidate()
					}
					pagerHovered = prev.Hovered() || next.Hovered()
					ui.Text(c, strconv.Itoa(idx+1)+" / "+strconv.Itoa(len(slides))).FontSize(theme.FontSmall).
						FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).SingleLine()
				}
				ui.Box(c).Grow(1)
				hasSettings := card.isInstalled && card.installed.Manifest.HasSettingsPage() && entry.ID != plugins.DiagnosticsPluginID
				handled, actionHovered = renderStoreCardAction(c, ctrl, card, ctrl.sup.IsInstalling(entry.ID), hasSettings,
					installingID, onSelectTab, "app-store-featured-")
			})
		})
	})
	bui.Probe(box, "app-store-featured")
	if box.Clicked() && !handled && !actionHovered && !pagerHovered {
		ctrl.closeStoreMenus()
		ctrl.openStoreReadme(entry, card.installed)
		c.Invalidate()
	}

	ctrl.storeHeroLive = false
	if !autoActive {
		return
	}
	if hovered || pressed {
		ctrl.storeHeroLastSwitch = now
		return
	}
	if delta := now.Sub(ctrl.storeHeroLastSwitch); delta > 0 {
		ctrl.storeHeroElapsed += delta
	}
	ctrl.storeHeroLastSwitch = now
	if ctrl.storeHeroElapsed >= storeFeaturedAutoAdvance {
		ctrl.selectStoreHero((idx+1)%len(slides), 1, false, now)
		c.Invalidate()
		return
	}
	ctrl.storeHeroLive = true
	c.After(storeFeaturedAutoAdvance - ctrl.storeHeroElapsed)
}
