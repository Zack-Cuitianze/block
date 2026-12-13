package app

import (
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

const (
	// brandWebsiteURL is where the brand menu's "open website" row leads.
	brandWebsiteURL = "https://block.cooool.top"
	// brandMarkGap separates the brand wordmark from the sidebar toggle.
	brandMarkGap = 2
	// brandMenuHeaderH is the brand menu's single-line identity header (mark + name + version).
	brandMenuHeaderH = theme.MenuItemHeight
)

// Pinned controls take only the space left by the fixed rails and tab titles.
// The measured tail excludes last frame's optional controls, including dividers.
func planTitlebar(c *ui.Context, p TitlebarProps, width float32, glass bool) {
	m := p.MenuState
	if m == nil || p.InSettings || p.AIImmersive {
		return
	}
	gap, size := theme.Space4, float32(theme.ChromeBoxSize)
	if glass {
		gap, size = theme.Space2, theme.GlassCapsuleBtnSize
		nav := 2
		if !p.SidebarWide {
			nav++
		}
		width -= float32(nav)*(size+gap) - gap + 4*theme.Space4 + 2*theme.GlassShellPad
	}
	m.tabsNeedW = 0
	if len(p.Tabs) > 1 {
		m.tabsNeedW = multiTabStripChrome(len(p.Tabs))
		for _, tab := range measureTabStrip(c, p).tabs {
			m.tabsNeedW += tab.width
		}
	}
	fixed := size // drawer always available
	if resolveTitlebarSurface(p) != SurfaceEmpty {
		fixed += size + gap
	}
	budget := width - max(fixed, m.fixedTailW) - pluginCenterNeed(p)
	initial := budget
	divider := 1 + 2*theme.Space2 + gap
	m.showFeedback, m.showCollab, m.showAI = false, false, false
	collabLocked := p.CollabAnyActive && p.OnToggleCollab != nil
	if collabLocked {
		// A locked button still occupies its full width when the tabs overflow.
		// Clamping here would feed the deficit back into the fixed rail next frame.
		budget -= size + gap + divider
		m.showCollab = true
	}
	for _, id := range p.PinnedTools {
		cost := size + gap
		switch id {
		case toolCollab:
			if m.showCollab || resolveTitlebarSurface(p) != SurfaceNote || p.OnToggleCollab == nil {
				continue
			}
		case toolAI:
			if !p.AIEnabled {
				continue
			}
		case toolFeedback:
		default:
			continue
		}
		if !m.showFeedback && !m.showCollab && !m.showAI {
			cost += divider
		}
		if cost > budget {
			continue
		}
		budget -= cost
		switch id {
		case toolCollab:
			m.showCollab = true
		case toolAI:
			m.showAI = true
		case toolFeedback:
			m.showFeedback = true
		}
	}
	m.nextTailExtraW = initial - budget
	pinned, _, _ := partitionPluginButtons(p.PluginButtons, p.PinnedPluginSlots, p.UnpinnedPluginSlots)
	dividers := divider
	if p.PluginToolbarPosition == model.PluginToolbarAfterAI && resolveTitlebarSurface(p) != SurfaceEmpty {
		dividers += divider
	}
	m.pluginInlineN = min(len(pinned), max(0, int((budget-dividers)/(size+gap))))
	if m.pluginInlineN > 0 {
		cost := float32(m.pluginInlineN)*(size+gap) + dividers
		budget -= cost
		if p.PluginToolbarPosition != model.PluginToolbarLeftRail {
			m.nextTailExtraW += cost
		}
	}
	m.brandHidden = budget < blockui.AppMarkButtonWidth+brandMarkGap+gap
}

func titlebarBrandFits(_ *ui.Context, p TitlebarProps) bool {
	return p.MenuState == nil || !p.MenuState.brandHidden
}

// renderBrandMark draws the "cooool.top" brand button; leadingGap separates it
// from a preceding sidebar toggle when one sits to its left. While the glass
// sidebar slides shut, its header mark and the titlebar's collapsed-state mark
// share a frame; only the owner binds the menu trigger and anchor, since one
// handle bound to two controls in a build panics.
func renderBrandMark(c *ui.Context, p TitlebarProps, leadingGap float32, owner bool) {
	open := p.MenuState != nil && p.MenuState.BrandMenuOpen
	versionLabel := brandVersionLabel(p)
	a11yLabel := versionLabel
	firstRow := blockui.TooltipRow{Trigger: "Block"}
	if p.AppVersion != "" {
		firstRow.Badge = "v" + p.AppVersion
		firstRow.BadgeMono = true
	}
	rows := []blockui.TooltipRow{firstRow}
	switch {
	case p.HasUpdate:
		status := nonEmptyOr(p.UpdateTooltip, theme.Tr("有可用更新", "Update available"))
		a11yLabel = versionLabel + ", " + status
		rows = append(rows, blockui.TooltipRow{
			Trigger:     status,
			TriggerTone: blockui.TooltipToneAccent,
		})
	case p.UpdateChecking:
		checking := theme.Tr("正在检查更新…", "Checking for updates…")
		a11yLabel = versionLabel + ", " + checking
		rows = append(rows, blockui.TooltipRow{
			Detail: checking,
		})
	}
	spec := blockui.TooltipSpec{
		Placement: blockui.TooltipBelow,
		Rows:      rows,
	}
	btn := blockui.AppMarkButton(c, blockui.AppMarkOptions{
		Label:       a11yLabel,
		TooltipSpec: &spec,
		Active:      open,
		UpdateDot:   p.HasUpdate,
	})
	if leadingGap > 0 {
		btn.Margin(0, 0, 0, leadingGap)
	}
	if theme.GlassShellEnabled() && p.HasUpdate {
		pal := theme.Ocean()
		rim := titlebarBadgeRim(c, pal)
		if p.SidebarWide {
			rim = pal.Sidebar
		}
		btn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			blockui.RecordBounds("app-brand-mark", r)
			paintTitlebarBadgeDot(pt, r, theme.UpdaterBadgeDotSize, theme.Space2, pal.UpdaterColors().BadgeDot, rim)
		})
	}
	if !owner {
		return
	}
	if p.MenuState != nil {
		btn.Bind(&p.MenuState.BrandTrigger)
	}
	if b := btn.Bounds(); p.MenuState != nil && b.W > 0 {
		p.MenuState.BrandMenuAnchor = b
	}
	if btn.Clicked() && p.MenuState != nil {
		p.MenuState.Close()
		p.MenuState.BrandMenuOpen = !open
		if !open {
			p.MenuState.MenuTrigger = &p.MenuState.BrandTrigger
		}
	}
}

// renderHiddenMarkUpdateButton keeps the update hint reachable when the brand
// wordmark is hidden: a download glyph with a dot appears only while an update waits.
func renderHiddenMarkUpdateButton(c *ui.Context, p TitlebarProps, leadingGap float32) {
	status := nonEmptyOr(p.UpdateTooltip, theme.Tr("有可用更新", "Update available"))
	opts := blockui.IconButtonOptions{
		ID:          "titlebar-update",
		Size:        26,
		IconSize:    16,
		Label:       status,
		Tooltip:     status,
		ChromeHover: true,
	}
	if theme.GlassShellEnabled() {
		opts.Size = theme.GlassCapsuleBtnSize
		opts.Radius = theme.RadiusPill
	}
	btn := blockui.IconButton(c, icons.Download, opts)
	if leadingGap > 0 {
		btn.Margin(0, 0, 0, leadingGap)
	}
	pal := theme.Ocean()
	dot, size := pal.UpdaterColors().BadgeDot, theme.UpdaterBadgeDotSize
	rim := titlebarBadgeRim(c, pal)
	if theme.GlassShellEnabled() && p.SidebarWide {
		rim = pal.Sidebar
	}
	btn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		blockui.RecordBounds("titlebar-update", r)
		paintTitlebarBadgeDot(pt, r, size, theme.Space2, dot, rim)
	})
	if btn.Clicked() {
		if p.Update.Status == updater.StatusReady && p.OnInstallUpdate != nil {
			p.OnInstallUpdate()
		} else if p.OnOpenUpdater != nil {
			p.OnOpenUpdater()
		}
	}
}

func brandVersionLabel(p TitlebarProps) string {
	if p.AppVersion == "" {
		return "Block"
	}
	return "Block v" + p.AppVersion
}

// buildBrandMenuItems lists where the app comes from and how to keep it current.
func buildBrandMenuItems(c *ui.Context, p TitlebarProps) []blockui.MenuItemSpec {
	icSite := icons.LinkOpen
	icUpdate := icons.Refresh
	if p.HasUpdate {
		icUpdate = icons.Download
	}
	icStore := icons.Plug
	icAbout := icons.HelpCircle
	item := func(id, label, hint string, ic *icons.Icon, restoreFocus bool, fn func()) blockui.MenuItemSpec {
		return blockui.MenuItemSpec{ID: id, Label: label, Hint: hint, Icon: ic, OnClick: func() {
			if restoreFocus {
				p.MenuState.CloseAndRestoreFocus(c)
			} else {
				p.MenuState.Close()
			}
			if fn != nil {
				fn()
			}
		}}
	}
	updateLabel := p.UpdateMenuLabel
	if updateLabel == "" {
		switch {
		case p.HasUpdate:
			updateLabel = nonEmptyOr(p.UpdateTooltip, theme.Tr("有可用更新", "Update available"))
		case p.UpdateChecking:
			updateLabel = theme.Tr("正在检查更新…", "Checking for Updates…")
		default:
			updateLabel = theme.Tr("检查更新…", "Check for Updates…")
		}
	}
	items := []blockui.MenuItemSpec{
		item("brand-update", updateLabel, p.UpdateHint, &icUpdate, false, p.OnOpenUpdater),
		item("brand-website", theme.Tr("打开官网", "Open Website"), "", &icSite, true, func() { c.OpenURL(brandWebsiteURL) }),
		item("brand-plugin-store", theme.Tr("插件商店", "Plugin Store"), "", &icStore, false, p.OnOpenPluginStore),
		{Separator: true},
		item("brand-about", theme.Tr("关于 Block", "About Block"), "", &icAbout, false, p.OnOpenAbout),
	}
	return items
}

func renderBrandMenu(c *ui.Context, p TitlebarProps, scrim ui.Element) {
	pal := theme.Ocean()
	renderTitlebarAnchoredMenu(c, p, scrim, titlebarMenuSpec{
		Key:            "brand-menu",
		Anchor:         p.MenuState.BrandMenuAnchor,
		InGlassCapsule: !p.SidebarWide,
		Width:          SidebarDefaultW,
		Items:          buildBrandMenuItems(c, p),
		HeaderH:        brandMenuHeaderH + 7 + theme.MenuGap*2,
		Header: func() {
			ui.Row(c.Key("brand-menu-header")).FillWidth().Height(brandMenuHeaderH).Shrink(0).
				PaddingX(theme.Space10).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(theme.IconRow, theme.IconRow).Shrink(0).Center().Children(func() {
					blockui.AppMarkImage(c, theme.IconAction)
				})
				ui.Text(c, "Block").FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
					FontWeight(theme.WeightRegular).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine()
				if p.AppVersion != "" {
					ui.Text(c, "v"+p.AppVersion).Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
						TextColor(pal.MenuMuted).SingleLine().Shrink(0)
				}
			})
			blockui.MenuRow(c, blockui.MenuItemSpec{Separator: true}, false)
		},
	})
}

type titlebarMenuSpec struct {
	Key            string
	Anchor         ui.Rect
	InGlassCapsule bool
	AlignRight     bool
	Width          float32
	Items          []blockui.MenuItemSpec
	HeaderH        float32
	Header         func()
}

// renderTitlebarAnchoredMenu drops a keyboard-navigable menu card below a titlebar button.
func renderTitlebarAnchoredMenu(c *ui.Context, p TitlebarProps, scrim ui.Element, m titlebarMenuSpec) {
	vpW, vpH := c.Size()
	menuW := min(m.Width, max(vpW-16, 1))
	anchor := m.Anchor
	if anchor.W <= 0 {
		ax := float32(12)
		if m.AlignRight {
			ax = max(vpW-40, 8)
		}
		anchor = ui.Rect{X: ax, Y: 6, W: theme.ChromeBoxSize, H: theme.ChromeBoxSize}
	}
	spec := placeBelowTitlebarAnchor(anchor, m.InGlassCapsule)
	if m.AlignRight {
		spec = spec.WithAlignX(blockui.AlignX{Kind: blockui.AlignRight})
	}
	maxH := blockui.MaxHeightForSpec(spec, vpW, vpH, 360)
	popH := min(blockui.EstimateMenuHeight(m.Items)+m.HeaderH, maxH)
	pl := blockui.ResolvePlacement(spec, menuW, popH, vpW, vpH)

	c.Key(m.Key)
	card := blockui.ApplyPlacementMotion(blockui.MenuSurface(ui.Column(c).Absolute().Left(pl.X).Top(pl.Y).Width(menuW).MaxHeight(maxH).
		Focusable().FocusRing(false).AutoFocus().Role(ui.RoleMenu)), pl)
	navigateTitlebarMenu(c, card, m.Items, p.MenuState)
	blockui.Probe(card, m.Key)
	card.Children(func() {
		blockui.Scroll(c).FillWidth().MaxHeight(blockui.MenuInnerMaxHeight(maxH)).Children(func() {
			ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
				if m.Header != nil {
					m.Header()
				}
				for i, it := range m.Items {
					row := blockui.MenuRow(c, it, i == p.MenuState.MenuCursor)
					if i == p.MenuState.MenuCursor && p.MenuState.MenuRevealCursor {
						blockui.RevealActiveItem(row)
					}
				}
			})
		})
	})
	if scrim.OverlayShortcut(0, ui.KeyEscape) {
		p.MenuState.CloseAndRestoreFocus(c)
	} else if card.PressedOutside() {
		p.MenuState.Close()
	}
}
