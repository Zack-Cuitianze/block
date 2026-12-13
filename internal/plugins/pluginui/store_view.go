package pluginui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"block/internal/icons"
	"block/internal/modals"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	storedata "block/store"
	"github.com/egoist/mygo/ui"
)

const (
	storeSourceOfficial   = "official"
	storeSourceReviewed   = "reviewed"
	storeSourceUnreviewed = "unreviewed"
	storeSortName         = "name"
	storeSortUpdated      = "updated"
	storeSortDownloads    = "downloads"
)

// storeHeaderMetrics sizes the store listing controls: full height in the
// standalone Settings body header, compact when they sit in the window titlebar.
type storeHeaderMetrics struct {
	height     float32
	radius     float32
	inTitlebar bool
}

func newStoreHeaderMetrics(inTitlebar bool) storeHeaderMetrics {
	m := storeHeaderMetrics{height: theme.HeightControl, radius: theme.RadiusMD, inTitlebar: inTitlebar}
	if inTitlebar {
		m.height = theme.HeightCompact
		if theme.GlassShellEnabled() {
			m.radius = theme.RadiusPill
		}
	}
	return m
}

// buttonRadius keeps the button presets' own corner unless the glass capsule asks for pills.
func (m storeHeaderMetrics) buttonRadius() float32 {
	if m.inTitlebar && theme.GlassShellEnabled() {
		return theme.RadiusPill
	}
	return 0
}

// menuGap is the distance from a header button to its menu. Inside the glass
// capsule the button sits inset from the rim, so the menu clears the rim too.
func (m storeHeaderMetrics) menuGap(anchor ui.Rect) float32 {
	if m.inTitlebar && theme.GlassShellEnabled() {
		return max((theme.GlassCapsuleHeight-anchor.H)*0.5, 0) + theme.Space6
	}
	return theme.Space6
}

// renderStoreHeaderExtras draws an Update All button (when updates exist) and
// one search field with an inline filter button; source and sort live together
// in the button's menu so the header stays light.
func renderStoreHeaderExtras(c *ui.Context, ctrl *Controller, inTitlebar bool) {
	pal := theme.Ocean()
	hm := newStoreHeaderMetrics(inTitlebar)
	refreshing, _, _, _ := ctrl.sup.StoreStatus()
	updatable := updatableStoreEntries(ctrl)
	batchUpdating, batchDone, batchProg, batchCompleted, batchTotal, batchStarted := ctrl.storeBatchUpdateState(c, len(updatable))
	if !refreshing && (batchUpdating || batchDone || len(updatable) > 0) {
		label := theme.Tr(fmt.Sprintf("一键更新 (%d)", len(updatable)), fmt.Sprintf("Update All (%d)", len(updatable)))
		busyLabel := theme.Tr("更新中", "Updating")
		if batchUpdating && batchTotal > 1 {
			step := min(batchCompleted+1, batchTotal)
			busyLabel = fmt.Sprintf("%d/%d", step, batchTotal)
		}
		allBusy := len(updatable) > 0
		for _, entry := range updatable {
			if !ctrl.sup.IsPluginBusyAnyNotebook(entry.ID) {
				allBusy = false
				break
			}
		}
		disabled := (ctrl.sup.StoreBusy() && !batchUpdating) || (!batchUpdating && !batchDone && allBusy)
		upAllBtn := bui.UpdateActionButton(c, bui.UpdateActionOptions{
			ID:        "app-store-update-all",
			InCapsule: inTitlebar,
			Label:     label,
			BusyLabel: busyLabel,
			DoneLabel: theme.Tr("已更新", "Updated"),
			Disabled:  disabled,
			Updating:  batchUpdating,
			Done:      batchDone,
			Progress:  batchProg,
			StartedAt: batchStarted,
			Height:    hm.height,
			Radius:    hm.buttonRadius(),
			PaddingX:  theme.Space12,
		})
		if inTitlebar && theme.GlassShellEnabled() {
			ui.Box(c).Width(1).Height(theme.IconInline).Shrink(0).Background(pal.Hairline)
		}
		if upAllBtn.Clicked() && !batchUpdating && !batchDone && !disabled && len(updatable) > 0 {
			ctrl.closeStoreMenus()
			ctrl.RequestUpdateAll(updatable, ctrl.clearPluginState)
		}
	}
	query := ctrl.storeQuery
	bg, _ := pal.InputSurfaceColors(ctrl.storeSearchFocused, false)
	glassShell := theme.GlassShellEnabled()
	field := ui.Row(c.Key("app-store-search-field")).Height(hm.height).
		Padding(0, theme.Space4, 0, theme.Space12).AlignItems(ui.Center).Gap(theme.Space4)
	if inTitlebar {
		// 顶栏右侧整体不收缩，按窗口宽度给搜索框定宽。
		fieldW := float32(220)
		if vpW, _ := c.Size(); vpW > 0 && vpW < 980 {
			fieldW = 160
		}
		field.Width(fieldW).Shrink(0)
	} else {
		field.Basis(240).Grow(1).Shrink(1).MinWidth(120).MaxWidth(theme.StoreSearchFieldWidth)
	}
	// 玻璃顶栏里外面的胶囊本身就是搜索框：里面不再套第二个圆角底，只留放大镜和一条分隔线。
	flatInCapsule := glassShell && inTitlebar
	switch {
	case flatInCapsule:
		field.Padding(0, 0, 0, theme.Space2).Gap(theme.Space6)
	case glassShell:
		bui.GlassControlSurface(field, field.Hovered(), false, ctrl.storeSearchFocused)
	default:
		field.Radius(hm.radius).Background(bg)
	}
	var filterBtn ui.Element
	field.Children(func() {
		if flatInCapsule {
			searchTint := pal.TextSecondary
			if ctrl.storeSearchFocused {
				searchTint = pal.Accent
			}
			icons.Draw(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(searchTint))
		}
		input := ui.TextInput(c.Key("app-store-search"), &query).
			Grow(1).MinWidth(0).Height(hm.height).
			Padding(0).FontSize(theme.FontBody).
			FixedLineHeight(theme.LineBody).TextColor(pal.Text).PlaceholderColor(pal.Placeholder).
			Background(ui.Transparent).Border(0, ui.Transparent).
			Label(theme.Tr("搜索插件或作者", "Search plugins or authors")).
			Placeholder(theme.Tr("搜索插件或作者", "Search plugins or authors"))
		bui.InputEditMenu(input)
		ctrl.storeSearchFocused = input.Focused()
		bui.Probe(input, "app-store-search")
		if input.Changed() {
			ctrl.storeQuery = query
		}

		filtered := ctrl.storeSource != "" || ctrl.storeSort != ""
		filterRadius := theme.RadiusSM
		if glassShell {
			filterRadius = theme.RadiusPill
		}
		filterSize := theme.StoreFilterButtonSize
		if inTitlebar {
			filterSize = hm.height - theme.Space4
		}
		filterBtn = bui.IconButton(c, icons.SortFilter, bui.IconButtonOptions{
			ID:          "app-store-filter",
			Size:        filterSize,
			IconSize:    theme.IconRow,
			Radius:      filterRadius,
			Tooltip:     theme.Tr("来源与排序", "Source & Sort"),
			Active:      ctrl.storeFilterOpen,
			ActiveStyle: bui.ActiveAccent,
			AlwaysDuo:   filtered,
		})
		if b := filterBtn.Bounds(); b.W > 0 {
			ctrl.storeFilterAnchor = b
		}
		if filterBtn.Clicked() {
			ctrl.storeDevMenuOpen = false
			ctrl.storeFilterOpen = !ctrl.storeFilterOpen
			ctrl.storeMenuFocusPending = ctrl.storeFilterOpen
			ctrl.storeFilterCursor = -1
		}
	})
	if flatInCapsule {
		ui.Box(c).Width(1).Height(14).Shrink(0).Margin(0, theme.Space2).Background(pal.Hairline)
	}
	renderStoreFilterMenu(c, ctrl, filterBtn, hm)
	renderStoreCreatePluginButton(c, ctrl, hm)
	renderStoreDevEntry(c, ctrl, hm)
	if ctrl.storeFilterOpen || ctrl.storeDevMenuOpen {
		bui.ReserveMenuNavKeys(c)
	}
}

// focusStoreMenu moves the focus into a store menu as it opens. Left on the
// button that opened it, Enter would press that button again instead of
// running the highlighted row.
func focusStoreMenu(ctrl *Controller, card ui.Element) {
	card.Focusable().TabStop(false).FocusRing(false)
	if ctrl.storeMenuFocusPending {
		ctrl.storeMenuFocusPending = false
		card.Focus()
	}
}

func renderStoreFilterMenu(c *ui.Context, ctrl *Controller, opener ui.Element, hm storeHeaderMetrics) {
	if !ctrl.storeFilterOpen || ctrl.storeFilterAnchor.W <= 0 {
		return
	}
	pick := func(target *string, value string) func() {
		return func() {
			*target = value
			ctrl.storeFilterOpen = false
		}
	}
	source, sortBy := ctrl.storeSource, ctrl.storeSort
	items := []bui.MenuItemSpec{
		{ID: "app-store-source-all", Label: theme.Tr("全部来源", "All sources"), Checked: source == "", OnClick: pick(&ctrl.storeSource, "")},
		{ID: "app-store-source-official", Label: theme.Tr("官方", "Official"), Checked: source == storeSourceOfficial, OnClick: pick(&ctrl.storeSource, storeSourceOfficial)},
		{ID: "app-store-source-reviewed", Label: theme.Tr("已审核", "Reviewed"), Checked: source == storeSourceReviewed, OnClick: pick(&ctrl.storeSource, storeSourceReviewed)},
		{ID: "app-store-source-unreviewed", Label: theme.Tr("社区", "Community"), Checked: source == storeSourceUnreviewed, OnClick: pick(&ctrl.storeSource, storeSourceUnreviewed)},
		{Separator: true},
		{ID: "app-store-sort-newest", Label: theme.Tr("最新上架", "Newest"), Checked: sortBy == "", OnClick: pick(&ctrl.storeSort, "")},
		{ID: "app-store-sort-updated", Label: theme.Tr("最近更新", "Recently updated"), Checked: sortBy == storeSortUpdated, OnClick: pick(&ctrl.storeSort, storeSortUpdated)},
		{ID: "app-store-sort-downloads", Label: theme.Tr("最多下载", "Most downloaded"), Checked: sortBy == storeSortDownloads, OnClick: pick(&ctrl.storeSort, storeSortDownloads)},
		{ID: "app-store-sort-name", Label: theme.Tr("按名称", "By name"), Checked: sortBy == storeSortName, OnClick: pick(&ctrl.storeSort, storeSortName)},
	}
	vpW, vpH := c.Size()
	menuW := min(theme.StoreFilterMenuWidth, max(vpW-theme.Space16, 1))
	estH := bui.EstimateMenuHeight(items)
	spec := bui.PlaceBelow(ctrl.storeFilterAnchor).
		WithAlignX(bui.AlignX{Kind: bui.AlignRight}).
		WithGap(hm.menuGap(ctrl.storeFilterAnchor))
	maxH := bui.MaxHeightForSpec(spec, vpW, vpH, 320)
	popH := min(estH, maxH)
	pl := bui.ResolvePlacement(spec, menuW, popH, vpW, vpH)

	ui.Overlay(c, func() {
		scrim := ui.Box(c.Key("app-store-filter-scrim")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		c.Key("app-store-filter-menu")
		card := bui.ApplyPlacementMotion(bui.MenuSurface(ui.Column(c).Absolute().Left(pl.X).Top(pl.Y).Width(menuW).MaxHeight(maxH).Role(ui.RoleMenu)), pl)
		focusStoreMenu(ctrl, card)
		bui.NavigateMenu(c, card, items, &ctrl.storeFilterCursor)
		bui.Probe(card, "app-store-filter-menu")
		card.Children(func() {
			for i, it := range items {
				bui.MenuRow(c, it, i == ctrl.storeFilterCursor)
			}
		})
		if scrim.OverlayShortcut(0, ui.KeyEscape) {
			ctrl.storeFilterOpen = false
			opener.Focus()
		} else if card.PressedOutside() {
			ctrl.storeFilterOpen = false
		}
	})
}

type storeCard struct {
	entry       plugins.StoreAppEntry
	installed   plugins.InstalledApp
	downloads   int
	isInstalled bool
	source      string
}

func renderStoreBody(c *ui.Context, ctrl *Controller, onSelectTab func(nextTab string)) {
	pal := theme.Ocean()
	locale := ctrl.sup.Locale()
	refreshing, installingID, storeErr, _ := ctrl.sup.StoreStatus()
	selectedCat := ctrl.storeCategoryValue()

	body := ui.Column(c.Key("app-store-body")).FillWidth().MinWidth(0).Gap(theme.Space24)
	fileDragOver := body.FileDragOver()

	body.Children(func() {
		if storeErr != "" {
			errCopied := !ctrl.storeErrorCopiedAt.IsZero() && !testing.Testing() &&
				c.Now().Sub(ctrl.storeErrorCopiedAt) < storeErrCopiedHold
			if errCopied {
				c.After(storeErrCopiedHold - c.Now().Sub(ctrl.storeErrorCopiedAt))
			}
			ui.Row(c.Key("app-store-error")).FillWidth().MinWidth(0).
				Padding(theme.Space10, theme.Space12).Gap(theme.Space8).Radius(theme.RadiusMD).
				Background(pal.DangerSurface).Border(1, pal.Danger).AlignItems(ui.Center).Justify(ui.SpaceBetween).
				Transition(bui.CascadeRowTransition(0)).Children(func() {
				ui.Text(c, storeErr).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Danger).Grow(1).MinWidth(0)

				zeroShrink := float32(0)
				copyLbl := theme.Tr("复制报错给 AI", "Copy Error for AI")
				copyIc := icons.Sparkles
				copyStyle := bui.ButtonSecondary
				if errCopied {
					copyLbl = theme.Tr("已复制", "Copied")
					copyIc = icons.Check
					copyStyle = bui.ButtonSuccess
				}
				copyBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:          "app-store-error-copy-ai",
					Label:       copyLbl,
					Leading:     &copyIc,
					Style:       copyStyle,
					CompactText: true,
					Height:      theme.HeightCompact,
					PaddingX:    theme.Space10,
					Shrink:      &zeroShrink,
				})
				if copyBtn.Clicked() {
					if ctrl.copyErrorReportForAI(c, "", "", theme.Tr("应用商店安装/加载错误", "App Store Install Error"), storeErr, ctrl.recentFrontendErrorsForAI(installingID)) {
						if !testing.Testing() {
							ctrl.storeErrorCopiedAt = c.Now()
							c.After(storeErrCopiedHold)
						}
					}
				}

				dismissBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
					ID:      "app-store-error-dismiss",
					Label:   theme.Tr("关闭提示", "Dismiss"),
					Variant: bui.IconPlain,
					Danger:  true,
				})
				if dismissBtn.Clicked() {
					ctrl.sup.ClearStoreMessage()
				}
			})
		}

		// Bundled themes and cached entries remain usable during refresh.
		if catalog := ctrl.sup.Catalog(); refreshing && (catalog == nil || len(catalog.Apps) == 0) {
			renderStoreSkeleton(c)
			if fileDragOver {
				renderStoreDropOverlay(c)
			}
			return
		}

		view := ctrl.storeView(locale)
		if strings.TrimSpace(ctrl.storeQuery) == "" && ctrl.storeSource == "" && selectedCat == "" {
			renderStoreNewArrivals(c, ctrl, view, locale, installingID, onSelectTab)
		}
		renderStoreCategoryTabs(c, ctrl, selectedCat, locale, view)

		list := view.cards
		if selectedCat != "" {
			list = make([]storeCard, 0, view.catCounts[selectedCat])
			for _, card := range view.cards {
				if card.entry.EffectiveCategory() == selectedCat {
					list = append(list, card)
				}
			}
		}

		if len(list) == 0 {
			renderStoreEmptyState(c, ctrl, selectedCat, locale)
			if fileDragOver {
				renderStoreDropOverlay(c)
			}
			return
		}

		renderStoreList(c, ctrl, list, locale, installingID, onSelectTab)

		if fileDragOver {
			renderStoreDropOverlay(c)
		}
	})
	if dropped := body.DroppedFiles(); len(dropped) > 0 {
		ctrl.handleStoreDroppedFiles(dropped)
	}
}

func renderStoreCategoryTabs(
	c *ui.Context,
	ctrl *Controller,
	selected plugins.Category,
	locale string,
	view *storeViewSnapshot,
) {
	pal := theme.Ocean()

	type catTabSpec struct {
		cat   plugins.Category
		key   string
		label string
	}
	countOf := func(cat plugins.Category) int {
		if cat == "" {
			return len(view.cards)
		}
		return view.catCounts[cat]
	}
	tabs := make([]catTabSpec, 0, 1+len(plugins.StoreCategories()))
	tabs = append(tabs, catTabSpec{
		cat:   "",
		key:   "all",
		label: theme.Tr("全部", "All"),
	})
	for _, cat := range plugins.StoreCategories() {
		tabs = append(tabs, catTabSpec{
			cat:   cat,
			key:   string(cat),
			label: plugins.CategoryLabel(cat, locale),
		})
	}

	glassShell := theme.GlassShellEnabled()
	bar := ui.Column(c.Key("app-store-cat-bar")).FillWidth().MinWidth(0).Gap(theme.Space12)
	bar.Children(func() {
		// 零高度绝对锚点：不占布局空间，跳转时滚到顶可让标题落在浮动顶栏下方。
		anchor := ui.Box(c.Key("app-store-cat-pad")).Absolute().Top(-theme.DockHeaderHeight).Left(0).Size(0, 0)
		if ctrl.storeJumpToCatalog {
			anchor.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
			ctrl.storeJumpToCatalog = false
		}
		ui.Text(c, theme.Tr("全部插件", "All plugins")).FontSize(theme.FontHeading).
			FixedLineHeight(theme.LineHeading).FontWeight(theme.WeightTitle).TextColor(pal.Text)
		ui.Row(c.Key("app-store-cat-tabs")).FillWidth().MinWidth(0).Gap(theme.Space4).Wrap().AlignItems(ui.Center).Children(func() {
			for _, t := range tabs {
				tab := t
				active := selected == tab.cat
				btnID := "app-store-cat-" + tab.key
				btn := ui.ButtonBase(c.Key(btnID)).
					Height(theme.HeightControl).PaddingX(theme.Space12).Gap(theme.Space6).
					AlignItems(ui.Center).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).
					Label(tab.label).Shrink(0)
				hovered := btn.Hovered()
				pressed := btn.Pressed()
				if glassShell {
					bui.GlassControlSurface(btn, hovered, pressed, active)
				} else if active || pressed {
					btn.Background(pal.Selected)
				} else if hovered {
					btn.Background(pal.Hover)
				}
				bui.TactileCard(btn, hovered, pressed, active, false)
				btn.Children(func() {
					lblColor := pal.TextSecondary
					if active || hovered || pressed {
						lblColor = pal.Text
					}
					ui.Text(c, tab.label).
						FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
						FontWeight(theme.WeightControl).TextColor(lblColor).SingleLine()
					if n := countOf(tab.cat); n > 0 {
						ui.Text(c, strconv.Itoa(n)).Font("monospace").
							FontSize(theme.FontMeta).FixedLineHeight(theme.LineBody).
							TextColor(pal.Placeholder).SingleLine()
					}
				})
				bui.Probe(btn, btnID)
				if btn.Clicked() {
					ctrl.setStoreCategory(tab.cat)
				}
			}
			ui.Box(c).Grow(1)
			ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, theme.Tr("排序", "Sort")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
				ctrl.storeSortSelect.Compact = true
				bui.DropdownSelect(c, "app-store-sort", &ctrl.storeSort, []bui.SelectOption{
					{Value: "", Label: theme.Tr("最新上架", "Newest")},
					{Value: storeSortUpdated, Label: theme.Tr("最近更新", "Recently updated")},
					{Value: storeSortDownloads, Label: theme.Tr("最多下载", "Most downloaded")},
					{Value: storeSortName, Label: theme.Tr("按名称", "By name")},
				}, &ctrl.storeSortSelect, "")
			})
		})
	})
}

func storeCardActionButton(
	c *ui.Context,
	id, label string,
	style bui.ActionButtonStyle,
	leadingDot, disabled, busy bool,
) ui.Element {
	return bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
		ID:          id,
		Label:       label,
		Style:       style,
		LeadingDot:  leadingDot,
		CompactText: true,
		Disabled:    disabled,
		Loading:     busy,
		Height:      theme.HeightCompact,
		MinWidth:    theme.StoreCardActionWidth,
		PaddingX:    theme.Space6,
	})
}

func (ctrl *Controller) storeUpdateState(
	c *ui.Context,
	entry plugins.StoreAppEntry,
	installed plugins.InstalledApp,
	isInstalled bool,
) (updating, done bool, progress float32, startedAt time.Time) {
	if ctrl.storeWasUpdating == nil {
		ctrl.storeWasUpdating = make(map[string]bool)
	}
	if ctrl.storeUpdateDoneAt == nil {
		ctrl.storeUpdateDoneAt = make(map[string]time.Time)
	}
	prog, start, active := ctrl.sup.InstallProgress(entry.ID)
	hasUpdate := isInstalled && entry.ID != plugins.DiagnosticsPluginID && storeEntryHasUpdate(entry, installed)
	if active && (hasUpdate || ctrl.storeWasUpdating[entry.ID]) {
		ctrl.storeWasUpdating[entry.ID] = true
		delete(ctrl.storeUpdateDoneAt, entry.ID)
		return true, false, prog, start
	}
	if ctrl.storeWasUpdating[entry.ID] {
		delete(ctrl.storeWasUpdating, entry.ID)
		if !testing.Testing() && isInstalled && !hasUpdate {
			ctrl.storeUpdateDoneAt[entry.ID] = c.Now()
		}
	}
	if doneAt, ok := ctrl.storeUpdateDoneAt[entry.ID]; ok {
		if rem := bui.UpdateDoneHoldDuration - c.Now().Sub(doneAt); rem > 0 && !testing.Testing() {
			c.After(rem)
			return false, true, 1, doneAt
		}
		delete(ctrl.storeUpdateDoneAt, entry.ID)
	}
	return false, false, 0, time.Time{}
}

func (ctrl *Controller) storeBatchUpdateState(
	c *ui.Context,
	updatableCount int,
) (updating, done bool, progress float32, completed, total int, startedAt time.Time) {
	prog, doneCnt, totalCnt, start, active := ctrl.sup.BatchUpdateProgress()
	if active {
		ctrl.storeBatchWasUpdating = true
		ctrl.storeBatchDoneAt = time.Time{}
		return true, false, prog, doneCnt, totalCnt, start
	}
	if ctrl.storeBatchWasUpdating {
		ctrl.storeBatchWasUpdating = false
		if !testing.Testing() && updatableCount == 0 {
			ctrl.storeBatchDoneAt = c.Now()
		}
	}
	if !ctrl.storeBatchDoneAt.IsZero() {
		if rem := bui.UpdateDoneHoldDuration - c.Now().Sub(ctrl.storeBatchDoneAt); rem > 0 && !testing.Testing() {
			c.After(rem)
			return false, true, 1, 0, 0, ctrl.storeBatchDoneAt
		}
		ctrl.storeBatchDoneAt = time.Time{}
	}
	return false, false, 0, 0, 0, time.Time{}
}

func renderStoreCardAction(
	c *ui.Context,
	ctrl *Controller,
	card storeCard,
	busy, hasSettings bool,
	installingID string,
	onSelectTab func(nextTab string),
	namespaces ...string,
) (actionHandled, actionHovered bool) {
	prefix := "app-store-"
	if len(namespaces) > 0 {
		prefix = namespaces[0]
	}
	pal := theme.Ocean()
	entry := card.entry
	hasUpdate := card.isInstalled && entry.ID != plugins.DiagnosticsPluginID && storeEntryHasUpdate(entry, card.installed)
	updating, done, prog, startedAt := ctrl.storeUpdateState(c, entry, card.installed, card.isInstalled)
	if hasUpdate || updating || done {
		pluginBusy := ctrl.sup.IsPluginBusyAnyNotebook(entry.ID)
		disabled := (installingID != "" && !updating) || (pluginBusy && !updating)
		upBtn := bui.UpdateActionButton(c, bui.UpdateActionOptions{
			ID:          prefix + "update-" + entry.ID,
			Label:       theme.Tr("更新", "Update"),
			DoneLabel:   theme.Tr("已更新", "Done"),
			CompactText: true,
			Disabled:    disabled,
			Updating:    updating,
			Done:        done,
			Progress:    prog,
			StartedAt:   startedAt,
			Height:      theme.HeightCompact,
			MinWidth:    theme.StoreCardActionWidth,
			PaddingX:    theme.Space8,
		})
		actionHovered = upBtn.Hovered()
		if upBtn.Clicked() && !updating && !done && !disabled {
			actionHandled = true
			ctrl.closeStoreMenus()
			ctrl.RequestInstallEntry(entry, ctrl.clearPluginState)
		}
		return actionHandled, actionHovered
	}
	if card.isInstalled && hasSettings {
		openBtn := storeCardActionButton(c, prefix+"open-"+entry.ID, theme.Tr("打开", "Open"), bui.ButtonSecondary, false, busy, busy)
		actionHovered = openBtn.Hovered()
		if openBtn.Clicked() && !busy {
			actionHandled = true
			ctrl.closeStoreMenus()
			if onSelectTab != nil {
				onSelectTab(modals.TabPluginPrefix + entry.ID)
			} else {
				ctrl.openStoreReadme(entry, card.installed)
				c.Invalidate()
			}
		}
		return actionHandled, actionHovered
	}
	if card.isInstalled {
		ui.Row(c.Key(prefix + "installed-" + entry.ID)).
			MinWidth(theme.StoreCardActionWidth).Height(theme.HeightCompact).
			PaddingX(theme.Space6).Gap(theme.Space4).Radius(theme.RadiusMD).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
			icons.Draw(c, icons.Check, theme.IconMicro, pal.MinimalIconColors(pal.TextSecondary))
			ui.Text(c, theme.Tr("已安装", "Installed")).FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).
				TextColor(pal.TextSecondary).SingleLine()
		})
		return false, false
	}

	label := theme.Tr("安装", "Install")
	if busy {
		label = theme.Tr("安装中", "Installing")
	}
	disabled := installingID != "" && !busy
	btn := storeCardActionButton(c, prefix+"install-"+entry.ID, label, bui.ButtonAccentOutline, false, disabled, busy)
	actionHovered = btn.Hovered()
	if btn.Clicked() && !busy && !disabled {
		actionHandled = true
		ctrl.closeStoreMenus()
		ctrl.RequestInstallEntry(entry, ctrl.clearPluginState)
	}
	return actionHandled, actionHovered
}

func renderStoreSource(c *ui.Context, author, source string, fadeBG ui.Color) {
	pal := theme.Ocean()
	if source == storeSourceOfficial {
		bui.SemanticTag(c, bui.TagOptions{
			Label:   theme.Tr("Block 官方", "Block Official"),
			Tone:    bui.TagAccent,
			Pill:    true,
			Compact: true,
			Leading: func(fg ui.Color) {
				DrawDuoSpec(c, plugins.AppStoreIconSpec(), theme.IconMicro, pal.DuoIconColors(fg))
			},
		})
		return
	}
	hasAuthor := strings.TrimSpace(author) != ""
	hasCommunity := source == storeSourceUnreviewed
	if !hasAuthor && !hasCommunity {
		return
	}
	ui.Row(c).MinWidth(0).Shrink(1).Height(theme.KeycapHeight).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
		if hasAuthor {
			renderStoreAuthor(c, author, fadeBG)
		}
		if hasCommunity {
			renderStoreUnreviewed(c)
		}
	})
}

func renderStoreUnreviewed(c *ui.Context) {
	bui.CommunityBadge(c, true)
}

func renderStoreAuthor(c *ui.Context, author string, bg ui.Color) {
	pal := theme.Ocean()
	if theme.GlassShellEnabled() {
		label := ui.Text(c, author).MinWidth(0).Shrink(1).FontSize(theme.FontMeta).
			FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
		bui.Tooltip(c, label, author)
		return
	}
	fullWidth, _ := c.MeasureText(0, ui.Span{Text: author, Size: theme.FontMeta})
	wrapper := ui.Box(c).MinWidth(0).MaxWidth(fullWidth).Shrink(1).Clip()
	wrapper.DrawOver(func(p *ui.Painter, bounds ui.Rect) {
		if bounds.W >= fullWidth {
			return
		}
		width := min(theme.StoreAuthorFadeWidth, bounds.W)
		fade := ui.Rect{X: bounds.X + bounds.W - width, Y: bounds.Y, W: width, H: bounds.H}
		p.FillGradient(fade, ui.LinearGradient{From: bg.Alpha(0), To: bg, Angle: 90}, 0)
	}).Children(func() {
		ui.Text(c, author).Width(fullWidth).Shrink(0).FontSize(theme.FontMeta).
			FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).SingleLine()
	})
	bui.Tooltip(c, wrapper, author)
}

func storeAppIsBeta(entry plugins.StoreAppEntry, installed plugins.InstalledApp, isInstalled bool) bool {
	if isInstalled {
		return installed.Manifest.Beta
	}
	return entry.Beta
}

func storeAppSource(ctrl *Controller, entry plugins.StoreAppEntry, installed plugins.InstalledApp, isInstalled bool) string {
	if storeAppIsOfficial(ctrl, entry, installed, isInstalled) {
		return storeSourceOfficial
	}
	if storeAppIsReviewed(ctrl, entry, installed, isInstalled) {
		return storeSourceReviewed
	}
	return storeSourceUnreviewed
}

func storeAppIsOfficial(ctrl *Controller, entry plugins.StoreAppEntry, installed plugins.InstalledApp, isInstalled bool) bool {
	if entry.IsBundled() {
		return !isInstalled || (ctrl != nil && ctrl.sup != nil && ctrl.sup.MatchesEntrySource(installed, entry))
	}
	if !isInstalled {
		return entry.Verified && plugins.IsOfficialRepo(entry.Repo)
	}
	if entry.Verified && plugins.IsOfficialRepo(entry.Repo) && installed.Dev &&
		strings.EqualFold(strings.TrimSpace(installed.Manifest.Repo), strings.TrimSpace(entry.Repo)) {
		return true
	}
	if ctrl == nil || ctrl.sup == nil || ctrl.sup.Store() == nil {
		return false
	}
	return ctrl.sup.Store().MatchesOfficialSource(installed, entry)
}

func storeAppIsReviewed(ctrl *Controller, entry plugins.StoreAppEntry, installed plugins.InstalledApp, isInstalled bool) bool {
	if !plugins.IsReviewedAuthorRepo(entry.Repo) {
		return false
	}
	if !isInstalled {
		return true
	}
	if ctrl == nil || ctrl.sup == nil || ctrl.sup.Store() == nil {
		return false
	}
	return ctrl.sup.Store().MatchesReviewedSource(installed, entry)
}

func buildStoreEntries(catalog *plugins.StoreIndex, installed []plugins.InstalledApp) []plugins.StoreAppEntry {
	var all []plugins.StoreAppEntry
	seen := make(map[string]bool)
	if catalog != nil {
		for _, app := range catalog.Apps {
			if app.ID == "" || seen[app.ID] || storedata.Blocklisted(app.ID, app.Repo) {
				continue
			}
			seen[app.ID] = true
			all = append(all, app)
		}
	}
	for _, inst := range installed {
		id := inst.Manifest.ID
		if id == "" || seen[id] || storedata.Blocklisted(id, inst.Manifest.Repo) {
			continue
		}
		seen[id] = true
		all = append(all, plugins.StoreAppEntry{
			App:               inst.Manifest.App,
			ID:                id,
			Category:          inst.Manifest.EffectiveCategory(),
			Name:              inst.Manifest.Name,
			Version:           inst.Manifest.Version,
			Beta:              inst.Manifest.Beta,
			Author:            inst.Manifest.Author,
			Repo:              inst.Manifest.Repo,
			Summary:           inst.Manifest.Summary,
			Permissions:       inst.Manifest.Permissions,
			PermissionReasons: plugins.ClonePermissionReasons(inst.Manifest.PermissionReasons),
			Surfaces:          inst.Manifest.Surfaces,
			FileExtensions:    inst.Manifest.DisplayFileExtensions(),
			Icon:              inst.Manifest.Icon,
		})
	}
	return all
}
