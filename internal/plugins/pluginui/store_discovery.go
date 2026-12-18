package pluginui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// Recently updated plugins have their own update order, independent of directory sort.
// Undated local/bundled entries stay in the directory, never masquerade as recently updated.
func renderStoreNewArrivals(c *ui.Context, ctrl *Controller, view *storeViewSnapshot, locale, installingID string, onSelectTab func(string)) {
	cards := make([]storeCard, 0, len(view.cards))
	for _, card := range view.cards {
		if stamp := storeEntryDate(card.entry, storeSortUpdated); !stamp.IsZero() && !stamp.After(c.Now()) {
			cards = append(cards, card)
		}
	}
	featured := storeFeaturedCards(ctrl)
	if len(cards) == 0 && len(featured) == 0 {
		return
	}
	sort.SliceStable(cards, func(i, j int) bool {
		a, b := storeEntryDate(cards[i].entry, storeSortUpdated), storeEntryDate(cards[j].entry, storeSortUpdated)
		if !a.Equal(b) {
			return a.After(b)
		}
		return cards[i].entry.ID < cards[j].entry.ID
	})
	pal := theme.Ocean()
	title := theme.Tr("最近更新", "Recently updated")
	if len(featured) > 0 {
		title = theme.Tr("精选与最近更新", "Featured and updated")
	}
	ui.Column(c.Key("app-store-new")).FillWidth().MinWidth(0).Gap(theme.Space10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, title).FontSize(theme.FontHeading).
				FixedLineHeight(theme.LineHeading).FontWeight(theme.WeightTitle).TextColor(pal.Text)
			btn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
				ID: "app-store-new-all", Label: theme.Tr("查看全部", "View all"), Style: bui.ButtonGhost,
				Height: theme.HeightCompact, CompactText: true,
			})
			if btn.Clicked() {
				ctrl.closeStoreMenus()
				ctrl.setStoreSort(storeSortUpdated)
				ctrl.storeJumpToCatalog = true
			}
		})
		grid := ui.Column(c.Key("app-store-new-grid")).FillWidth().MinWidth(0).Gap(theme.Space10)
		width := grid.Bounds().W
		if len(featured) > 0 {
			shown := cards[:min(2, len(cards))]
			wide := width <= 0 || width >= 3*theme.StoreNewCardMinWidth+2*theme.Space10
			grid.Children(func() {
				ui.Row(c.Key("app-store-new-row-featured")).FillWidth().MinWidth(0).Gap(theme.Space10).Children(func() {
					renderStoreFeaturedCard(c, ctrl, featured, locale, installingID, onSelectTab)
					if wide {
						for _, card := range shown {
							renderStoreNewCard(c, ctrl, card, locale, installingID, onSelectTab)
						}
					}
				})
				if !wide && len(shown) > 0 {
					ui.Row(c.Key("app-store-new-row-recent")).FillWidth().MinWidth(0).Gap(theme.Space10).Children(func() {
						for _, card := range shown {
							renderStoreNewCard(c, ctrl, card, locale, installingID, onSelectTab)
						}
					})
				}
			})
			return
		}
		cols := 2
		if width > 0 && width < 2*theme.StoreNewCardMinWidth+theme.Space10 {
			cols = 1
		}
		shown := cards[:min(4, len(cards))]
		grid.Children(func() {
			for rowIdx := 0; rowIdx < len(shown); rowIdx += cols {
				end := min(rowIdx+cols, len(shown))
				ui.Row(c.Key("app-store-new-row-" + strconv.Itoa(rowIdx))).FillWidth().MinWidth(0).Gap(theme.Space10).Children(func() {
					for _, card := range shown[rowIdx:end] {
						renderStoreNewCard(c, ctrl, card, locale, installingID, onSelectTab)
					}
					for pad := end - rowIdx; pad < cols; pad++ {
						ui.Box(c).Basis(0).Grow(1).MinWidth(0)
					}
				})
			}
		})
	})
}

func storeAuthorLabel(card storeCard) string {
	if card.source == storeSourceOfficial {
		return theme.Tr("Block 官方", "Block official")
	}
	if author := strings.TrimSpace(card.entry.Author); author != "" {
		return author
	}
	return theme.Tr("社区", "Community")
}

func renderStoreNewCard(c *ui.Context, ctrl *Controller, card storeCard, locale, installingID string, onSelectTab func(string)) {
	pal := theme.Ocean()
	sc := pal.StoreCard()
	entry := card.entry
	id := "app-store-new-card-" + entry.ID
	box := ui.ButtonBase(c.Key(id)).Basis(0).Grow(1).MinWidth(0).Height(theme.StoreNewCardHeight).
		Padding(theme.Space10).Radius(theme.RadiusLG).Cursor(ui.CursorPointer).Label(entry.Name.Resolve(locale))
	bg := sc.BG
	hovered, pressed := box.Hovered(), box.Pressed()
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(box)
		bg = pal.Glass(false).SettingsCardBG
	}
	if hovered || pressed {
		bg = pal.Hover.Over(bg)
	}
	bui.AnimateSurfaceColors(box, bg, ui.Transparent, false)
	bui.TactileCard(box, hovered, pressed, false, false)
	handled, actionHovered := false, false
	box.Children(func() {
		ui.Column(c).Fill().MinWidth(0).Justify(ui.SpaceBetween).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				renderStorePluginIcon(c, ctrl, entry, theme.HeightCompact, theme.IconRow, theme.RadiusMD,
					sc.IconBG, sc.IconBorder, pal.DuoIconColors(pal.Text), hovered || pressed)
				ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
					bui.FadeText(c, entry.Name.Resolve(locale)).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
						FontWeight(theme.WeightTitle).TextColor(pal.Text).MinWidth(0)
					bui.FadeText(c, entry.Summary.Resolve(locale)).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).MinWidth(0)
				})
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				stamp := storeEntryDate(entry, storeSortUpdated)
				meta := ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, storeAuthorLabel(card)).MinWidth(0).Shrink(1).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
					if age := storeUpdateAge(c.Now(), stamp); age != "" {
						bui.SemanticTag(c, bui.TagOptions{Label: age, Compact: true})
					}
				})
				bui.Tooltip(c, meta, theme.Tr("更新于 ", "Updated ")+stamp.Local().Format("2006-01-02 15:04"))
				hasSettings := card.isInstalled && card.installed.Manifest.HasSettingsPage() && entry.ID != plugins.DiagnosticsPluginID
				handled, actionHovered = renderStoreCardAction(c, ctrl, card, ctrl.sup.IsInstalling(entry.ID), hasSettings,
					installingID, onSelectTab, "app-store-new-")
			})
		})
	})
	bui.Probe(box, id)
	if box.Clicked() && !handled && !actionHovered {
		ctrl.closeStoreMenus()
		ctrl.openStoreReadme(entry, card.installed)
		c.Invalidate()
	}
}

func storeUpdateAge(now, stamp time.Time) string {
	age := max(now.Sub(stamp), 0)
	if age < time.Hour {
		return theme.Tr("刚刚更新", "Just updated")
	}
	if age < 24*time.Hour {
		n := int(age / time.Hour)
		return theme.Tr(fmt.Sprintf("%d 小时前", n), fmt.Sprintf("%dh ago", n))
	}
	if age < 7*24*time.Hour {
		n := int(age / (24 * time.Hour))
		return theme.Tr(fmt.Sprintf("%d 天前", n), fmt.Sprintf("%dd ago", n))
	}
	return stamp.Local().Format("2006-01-02")
}
