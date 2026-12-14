package pluginui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"block/internal/icons"
	"block/internal/modals"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/mod/semver"
)

const storeDetailMenuTargetPrefix = "store:"

// CloseTitlebarOverlays dismisses any open plugin titlebar menu or error detail popover.
func (c *Controller) CloseTitlebarOverlays() bool {
	had := c.titlebarMenuOpen || c.titlebarErrOpen
	c.titlebarMenuOpen = false
	c.titlebarMenuTarget = ""
	c.titlebarMenuCursor = -1
	c.titlebarErrOpen = false
	c.titlebarErrPluginID = ""
	c.titlebarErrNotebook = ""
	return had
}

// RenderTitlebarLeading renders the unified Settings titlebar breadcrumb for
// plugin pages ("设置 / <Plugin> [Beta]") and App Store detail pages
// ("← 应用商店 / <Plugin> [Beta]"). Returns true when handled.
func (c *Controller) RenderTitlebarLeading(ctx *ui.Context, tab string, _ func(nextTab string)) bool {
	if c.sup == nil {
		return false
	}
	pal := theme.Ocean()
	if modals.IsStoreTab(tab) {
		entry, installedApp, isInstalled, _, ok := c.resolveStoreDetailState()
		if !ok {
			return false
		}
		locale := c.sup.Locale()
		isBeta := storeAppIsBeta(entry, installedApp, isInstalled)
		row := ui.Row(ctx.Key("store-tb-crumb")).Fill().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space6).Padding(0, theme.Space16, 0, theme.Space10).DragWindow()
		row.Children(func() {
			backBtn := ui.ButtonBase(ctx.Key("store-tb-back")).Height(theme.HeightChrome).
				Padding(0, theme.Space6, 0, theme.Space4).Gap(theme.Space2).
				AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Shrink(0).
				Label(theme.Tr("返回应用商店", "Back to App Store"))
			hov := backBtn.Hovered()
			prs := backBtn.Pressed()
			bg := ui.Transparent
			fg := pal.TextSecondary
			if prs {
				bg = pal.ShellChrome().Hover
				fg = pal.Text
			} else if hov {
				bg = pal.ShellChrome().Hover
				fg = pal.Text
			}
			bui.AnimateSurfaceColors(backBtn, bg, ui.Transparent, false)
			backBtn.Children(func() {
				icons.DrawAnimated(ctx, icons.ChevronLeft, theme.IconInline, pal.HoverIconColors(hov || prs), hov || prs)
				ui.Text(ctx, theme.Tr("应用商店", "App Store")).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
					TextColor(fg).SingleLine()
			})
			bui.Probe(backBtn, "store-tb-back")
			if backBtn.Clicked() {
				c.CloseTitlebarOverlays()
				c.closeStoreReadme()
				ctx.Invalidate()
			}

			ui.Text(ctx, "/").FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
			ui.Text(ctx, entry.Name.Resolve(locale)).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightTitle).
				TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			if isBeta {
				bui.BetaBadge(ctx, true)
			}
		})
		return true
	}

	pluginID, ok := strings.CutPrefix(tab, modals.TabPluginPrefix)
	if !ok || pluginID == "" {
		return false
	}
	inst, found := c.sup.GetInstalled(pluginID)
	title := pluginID
	isBeta := false
	if found {
		title = inst.Manifest.Name.Resolve(c.sup.Locale())
		isBeta = inst.Manifest.Beta
	}
	row := ui.Row(ctx.Key("plugin-tb-crumb-" + pluginID)).Fill().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space6).PaddingX(theme.Space16).DragWindow()
	row.Children(func() {
		ui.Text(ctx, theme.Tr("设置", "Settings")).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
		ui.Text(ctx, "/").FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
		ui.Text(ctx, title).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightTitle).TextColor(pal.Text).
			Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if isBeta {
			bui.BetaBadge(ctx, true)
		}
	})
	return true
}

// RenderTitlebarTrailing renders the unified right-hand titlebar controls for
// plugin pages and App Store detail pages.
func (c *Controller) RenderTitlebarTrailing(ctx *ui.Context, tab string, onSelectTab func(nextTab string)) {
	if c.sup == nil {
		return
	}
	if modals.IsStoreTab(tab) {
		if c.storeDetailOpen() {
			c.renderStoreDetailTitlebarTrailing(ctx, onSelectTab)
		} else {
			// 商店列表：搜索、创建插件、导入与开发都放进系统顶栏右侧。
			renderStoreHeaderExtras(ctx, c, true)
		}
		return
	}
	pluginID, ok := strings.CutPrefix(tab, modals.TabPluginPrefix)
	if !ok || pluginID == "" {
		return
	}
	inst, found := c.sup.GetInstalled(pluginID)
	if !found {
		return
	}
	c.renderPluginTitlebarTrailing(ctx, pluginID, inst, onSelectTab)
}

func (c *Controller) renderStoreDetailTitlebarTrailing(ctx *ui.Context, onSelectTab func(nextTab string)) {
	entry, installedApp, isInstalled, installingID, ok := c.resolveStoreDetailState()
	if !ok {
		return
	}
	busy := c.sup.IsInstalling(entry.ID)
	glass := theme.GlassShellEnabled()
	actionH, pad := theme.HeightCompact, float32(0)
	row := ui.Row(ctx.Key("store-detail-tb-actions-" + entry.ID)).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0)
	hasUpdate := isInstalled && storeEntryHasUpdate(entry, installedApp)
	if glass {
		if isInstalled && (installedApp.Manifest.HasSettingsPage() || installedApp.NeedsUpdate || hasUpdate || entry.ID == plugins.DiagnosticsPluginID) {
			row.PaddingX(theme.Space4)
			pad = theme.Space8
		} else {
			actionH, pad = theme.GlassCapsuleHeight, theme.Space16
		}
	}
	row.Children(func() {
		if !isInstalled {
			lbl := theme.Tr("安装", "Install")
			if busy {
				lbl = theme.Tr("安装中…", "Installing…")
			}
			dlIc := icons.Download
			btn := bui.ActionButtonWithOptions(ctx, bui.ActionButtonOptions{
				ID:        "app-store-detail-install",
				Label:     lbl,
				Leading:   &dlIc,
				Style:     bui.ButtonPrimary,
				Height:    actionH,
				PaddingX:  pad,
				InCapsule: glass,
				Disabled:  installingID != "" && !busy,
				Loading:   busy,
			})
			if btn.Clicked() && !busy {
				var installed func(string)
				if entry.ID == plugins.CollaborationEntry().ID && entry.IsBundled() && onSelectTab != nil {
					installed = func(id string) {
						mygo.RunOnMain(func() {
							// Do not redirect someone who has already left the detail page.
							current, _, ok, _, open := c.resolveStoreDetailState()
							if open && ok && current.ID == id && modals.IsStoreTab(c.activeSettingsTab) {
								onSelectTab(modals.TabPluginPrefix + id)
							}
						})
					}
				}
				c.RequestInstallEntry(entry, installed)
			}
			return
		}

		if entry.ID == plugins.DiagnosticsPluginID {
			txt := ui.Text(ctx, theme.Tr("已内置于 Block", "Built into Block")).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				TextColor(theme.Ocean().TextSecondary).SingleLine()
			if theme.GlassShellEnabled() {
				txt.PaddingX(theme.Space8)
			}
			return
		}

		if installedApp.NeedsUpdate {
			renderPluginUpdateRequired(ctx)
		}
		updating, done, prog, startedAt := c.storeUpdateState(ctx, entry, installedApp, true)
		pluginBusy := c.sup.IsPluginBusyAnyNotebook(entry.ID)
		if updating || done {
			bui.UpdateActionButton(ctx, bui.UpdateActionOptions{
				ID:          "app-store-detail-update",
				InCapsule:   glass,
				Label:       theme.Tr("更新", "Update"),
				BusyLabel:   theme.Tr("更新中", "Updating"),
				DoneLabel:   theme.Tr("已更新", "Updated"),
				CompactText: true,
				Updating:    updating,
				Done:        done,
				Progress:    prog,
				StartedAt:   startedAt,
				Height:      theme.HeightCompact,
				MinWidth:    theme.StoreCardActionWidth,
				PaddingX:    theme.Space8,
				Radius:      theme.RadiusPill,
			})
		} else if hasUpdate {
			opts := titlebarIconOptions("app-store-detail-update", theme.Tr("更新", "Update"))
			opts.RestColor = theme.Ocean().Accent
			opts.Disabled = installingID != "" || pluginBusy
			if bui.IconButton(ctx, icons.ArrowUp, opts).Clicked() && !opts.Disabled {
				c.RequestInstallEntry(entry, c.clearPluginState)
			}
		}

		if installedApp.Manifest.HasSettingsPage() {
			opts := titlebarIconOptions("app-store-detail-open", theme.Tr("打开设置", "Open Settings"))
			openBtn := bui.IconButton(ctx, icons.Sliders, opts)
			if openBtn.Clicked() && onSelectTab != nil {
				c.CloseTitlebarOverlays()
				c.closeStoreReadme()
				onSelectTab(modals.TabPluginPrefix + entry.ID)
			}

			target := storeDetailMenuTargetPrefix + entry.ID
			c.renderMoreMenuTrigger(ctx, "store-detail-more-"+entry.ID, target, c.sup.StoreBusy())
			return
		}

		uninstBusy := c.sup.IsPluginUninstalling(entry.ID)
		uninstLbl := theme.Tr("卸载", "Uninstall")
		if uninstBusy {
			uninstLbl = theme.Tr("卸载中…", "Uninstalling…")
		}
		trashIc := icons.Trash
		uninstDisabled := c.sup.StoreBusy() || uninstBusy || pluginBusy
		uninstBtn := bui.ActionButtonWithOptions(ctx, bui.ActionButtonOptions{
			ID:        "app-store-detail-uninstall",
			Label:     uninstLbl,
			Leading:   &trashIc,
			Style:     bui.ButtonDanger,
			Height:    actionH,
			PaddingX:  pad,
			InCapsule: glass,
			Disabled:  uninstDisabled,
			Loading:   uninstBusy,
		})
		if uninstBtn.Clicked() && !uninstDisabled {
			c.CloseTitlebarOverlays()
			c.uninstallPlugin(entry.ID, nil)
		}
	})
}

// storeEntryHasUpdate reports whether the store offers a newer version than the installed one.
func storeEntryHasUpdate(entry plugins.StoreAppEntry, inst plugins.InstalledApp) bool {
	if inst.Dev {
		return false
	}
	return entry.DownloadURL != "" && strings.TrimSpace(entry.Version) != "" &&
		semver.Compare("v"+strings.TrimPrefix(entry.Version, "v"), "v"+strings.TrimPrefix(inst.Manifest.Version, "v")) > 0
}

func (c *Controller) renderPluginTitlebarTrailing(
	ctx *ui.Context,
	pluginID string,
	inst plugins.InstalledApp,
	onSelectTab func(nextTab string),
) {
	c.activeSettingsTab = modals.TabPluginPrefix + pluginID
	vs, starting, failed, live := c.pluginVisualState(pluginID, inst)
	declarative := inst.Manifest.IsDeclarativeOnly()
	uninstBusy := c.sup.IsPluginUninstalling(pluginID) || vs.BusyAction == "__uninstall__"
	pluginBusyAny := c.sup.IsPluginBusyAnyNotebook(pluginID)
	actionRunning := !uninstBusy && vs.BusyAction != "" && (live || (inst.Enabled && vs.BusyAction == "__retry_note_saved__"))
	canCancel := actionRunning && c.sup.CanCancelAction(pluginID)
	uninstErr := strings.TrimSpace(c.sup.UninstallError(pluginID))

	errDetail := resolvePluginErrorDetail(vs, uninstErr)
	hasError := !uninstBusy && (uninstErr != "" || failed || (live && !actionRunning && errDetail != ""))
	if !hasError && c.titlebarErrOpen && c.titlebarErrPluginID == pluginID {
		c.titlebarErrOpen = false
		c.titlebarErrPluginID = ""
		c.titlebarErrNotebook = ""
	}

	primaryAct, _ := splitHeaderActions(vs.Page)
	fb := actionFeedbackFromView(vs)
	pal := theme.Ocean()
	vpW, _ := ctx.Size()
	narrowTitlebar := vpW > 0 && vpW < 860

	controls := ui.Row(ctx.Key("plugin-tb-controls-" + pluginID)).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0)
	glassShell := theme.GlassShellEnabled()
	if glassShell && vpW > 0 {
		controls.MaxWidth(vpW * 0.52).MinWidth(0).Gap(theme.Space6)
	}
	controls.Children(func() {
		hasLeadingContent := false

		// ② Status slot: strictly 1 item following priority:
		// Error > Starting > Running(empty) > Pending > Language extensions > Compact status > None.
		switch {
		case hasError:
			hasLeadingContent = true
			isWarning := !failed && uninstErr == "" && vs.BackgroundError != nil && vs.BackgroundError.Severity == "warning"
			c.renderTitlebarErrorPill(ctx, pluginID, shortPluginErrorLabel(failed, uninstErr != "", vs), errDetail, isWarning)
		case actionRunning:
			// Progress is integrated directly into the running primary action control.
		case starting:
			hasLeadingContent = true
			startRow := ui.Row(ctx.Key("plugin-tb-starting-" + pluginID)).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0)
			if glassShell {
				startRow.Padding(0, 0, 0, theme.Space6)
			}
			startRow.Children(func() {
				ui.Spinner(ctx).FontSize(theme.IconInline).TextColor(pal.Accent).Label(theme.Tr("启动中", "Starting"))
				ui.Text(ctx, theme.Tr("启动中…", "Starting…")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary).SingleLine()
			})
		case narrowTitlebar:
			// Keep breadcrumb, primary action, switch and overflow menu legible on narrow windows.
		case live && vs.PendingSaves > 0:
			hasLeadingContent = true
			c.renderTitlebarPendingStatus(ctx, pluginID, vs.PendingSaves)
		case declarative && inst.Enabled:
			if exts := formatLanguageExtensions(inst); exts != "" {
				hasLeadingContent = true
				extText := ui.Text(ctx, exts).Font("monospace").FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightMono).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
				if glassShell {
					extText.Padding(0, 0, 0, theme.Space6)
				}
			}
		case live:
			statusText, statusTone := resolvePluginTitlebarStatus(vs)
			if display, tip, ok := compactTitlebarStatus(statusText, statusTone); ok {
				hasLeadingContent = true
				renderTitlebarQuietStatus(ctx, display, tip, statusTone)
			}
		}

		// ③ Primary action slot: at most 1 button, locked to the lightweight ghost style
		// for all built-in and third-party plugins.
		// When a retried note.saved paused for confirmation, surface the plugin's primary action
		// (e.g. Sync Now / Confirm Sync) instead of trapping the user behind a repeating Retry Sync button.
		showRetryPrimary := hasError && !(vs.RetryKind == plugins.RetryKindNoteSaved && vs.SavePausedConfirm && live && primaryAct != nil)
		switch {
		case uninstBusy:
			hasLeadingContent = true
			status := ui.Row(ctx.Key("plugin-tb-uninstalling-" + pluginID)).Height(theme.HeightChrome).PaddingX(theme.Space8).
				Gap(theme.Space6).Radius(theme.RadiusSM).AlignItems(ui.Center).Shrink(0)
			if glassShell {
				bui.GlassControlSurface(status, false, false, false).Height(theme.GlassCapsuleBtnSize)
			} else {
				status.Background(pal.DangerSurface)
			}
			status.Children(func() {
				ui.Spinner(ctx).FontSize(theme.IconInline).TextColor(pal.Danger).Label(theme.Tr("卸载中", "Uninstalling"))
				ui.Text(ctx, theme.Tr("卸载中…", "Uninstalling…")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightControl).TextColor(pal.Danger).SingleLine()
			})
		case actionRunning:
			hasLeadingContent = true
			c.renderRunningActionPill(ctx, pluginID, vs, primaryAct, canCancel)
		case showRetryPrimary:
			hasLeadingContent = true
			retryLabel := resolvePluginRetryLabel(failed, uninstErr != "", vs)
			refIc := icons.Refresh
			retryDisabled := vs.Loading || (uninstErr != "" && pluginBusyAny)
			retryBtn := renderTitlebarGhostAction(ctx, titlebarGhostActionOpts{
				ID:       "plugin-tb-retry-" + pluginID,
				Label:    retryLabel,
				Leading:  &refIc,
				Disabled: retryDisabled,
			})
			if retryBtn.Clicked() && !retryDisabled {
				c.CloseTitlebarOverlays()
				switch {
				case uninstErr != "" || vs.RetryKind == plugins.RetryKindUninstall:
					c.uninstallPlugin(pluginID, func() {
						if onSelectTab != nil && c.activeSettingsTab == modals.TabPluginPrefix+pluginID {
							onSelectTab(modals.TabAppStore)
						}
					})
				case vs.RetryKind != plugins.RetryKindNone || failed:
					c.sup.RetryPluginAsync(pluginID)
				case vs.LastActionID != "" && (vs.LastActionWasHeader || isHeaderActionID(vs.Page, vs.LastActionID)):
					c.sup.TriggerActionAsync(pluginID, vs.LastActionID)
				case primaryAct != nil:
					c.sup.TriggerActionAsync(pluginID, primaryAct.ID)
				default:
					c.sup.ReloadPluginViewAsync(pluginID)
				}
			}
		case live && primaryAct != nil:
			hasLeadingContent = true
			b := *primaryAct
			isSuccess := fb.BusyAction == "" && fb.LastActionButtonActive && fb.LastActionID == b.ID && fb.LastActionTone == "success"
			tone := ""
			var leading *icons.Icon
			var leadingCustom func(size float32, colors theme.IconColors, active bool)
			if isSuccess {
				tone = "success"
				if fb.LastActionIcon != nil {
					leading, leadingCustom = resolveButtonIcon(ctx, fb.LastActionIcon)
				} else {
					chk := icons.Check
					leading = &chk
				}
			} else {
				if b.Variant == plugins.VariantDanger {
					tone = "danger"
				}
				leading, leadingCustom = resolveButtonIcon(ctx, b.Icon)
			}
			label := resolveActionButtonLabel(b, fb, false, isSuccess)
			btn := renderTitlebarGhostAction(ctx, titlebarGhostActionOpts{
				ID:            "plugin-hdr-act-" + pluginID + "-" + b.ID,
				Label:         label,
				Leading:       leading,
				LeadingCustom: leadingCustom,
				Tone:          tone,
				Disabled:      vs.Loading,
			})
			if btn.Clicked() && !vs.Loading {
				c.CloseTitlebarOverlays()
				c.sup.TriggerActionAsync(pluginID, b.ID)
			}
		}

		if hasLeadingContent {
			ui.Box(ctx).Size(1, 14).Background(pal.BtnBorder).MarginX(theme.Space2).Shrink(0)
		}

		if !inst.NeedsUpdate {
			// ④ Light enable switch (28x16, same as settings rows). Reflects actual
			// persisted enabled state; when startup failed, stays ON with error ring
			// so toggling OFF disables cleanly.
			renderSwitch := func() {
				switchVal := inst.Enabled
				phase := bui.SwitchIdle
				if starting {
					phase = bui.SwitchBusy
				} else if failed {
					phase = bui.SwitchError
				}
				if bui.SwitchWithOptions(ctx, bui.SwitchOptions{
					ID:          "plugin-hdr-enable-" + pluginID,
					Label:       theme.Tr("启用插件", "Enable Plugin"),
					Value:       &switchVal,
					Size:        bui.SwitchHero,
					Phase:       phase,
					ErrorKey:    vs.Error,
					AsyncEnable: !declarative,
					Disabled:    pluginBusyAny,
					Tooltip:     theme.Tr("启用或停用插件", "Enable or disable plugin"),
				}) {
					c.CloseTitlebarOverlays()
					c.sup.SetPluginEnabled(pluginID, switchVal)
				}
			}
			if glassShell && !hasLeadingContent {
				// Keep the 16pt switch concentric with the 36pt glass capsule (4 + 6 = 10pt left inset).
				ui.Row(ctx.Key("plugin-hdr-enable-pad-"+pluginID)).Padding(0, 0, 0, theme.Space6).AlignItems(ui.Center).Shrink(0).Children(renderSwitch)
			} else {
				renderSwitch()
			}
		}

		// ⑤ Unified "⋯" More menu trigger (lightweight chrome icon button).
		c.renderMoreMenuTrigger(ctx, "plugin-tb-more-"+pluginID, pluginID, uninstBusy)
	})
}

func (c *Controller) renderTitlebarErrorPill(ctx *ui.Context, pluginID, label, detail string, isWarning bool) {
	pal := theme.Ocean()
	open := c.titlebarErrOpen && c.titlebarErrPluginID == pluginID
	btn := ui.ButtonBase(ctx.Key("plugin-tb-error-" + pluginID)).Height(theme.HeightChrome).
		PaddingX(theme.Space8).Gap(theme.Space6).AlignItems(ui.Center).
		Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Shrink(0).Label(label)
	hov := btn.Hovered()
	prs := btn.Pressed()
	fg := pal.Danger
	bg := pal.DangerSurface
	if isWarning {
		fg = pal.Warning
		bg = pal.WarningSurface
	}
	bd := ui.Transparent
	hasBD := false
	switch {
	case open:
		bg = fg.Alpha(0.16)
		bd = fg.Alpha(0.45)
		hasBD = true
	case prs:
		bg = fg.Alpha(0.20)
	case hov:
		bg = fg.Alpha(0.14)
	}
	if theme.GlassShellEnabled() {
		bui.GlassControlSurface(btn, hov, prs, open).Height(theme.GlassCapsuleBtnSize)
		fg = pal.GlassTextColor(fg, pal.Glass(false).ControlBG)
	} else {
		bui.AnimateSurfaceColors(btn, bg, bd, hasBD)
	}
	bui.TactileButton(btn, hov, prs, false)
	if !open && detail != "" {
		bui.Tooltip(ctx, btn, theme.Tr("点击查看失败原因", "Click to view error details"))
	}
	btn.Children(func() {
		drawDangerAlertIcon(ctx, theme.IconInline, fg)
		ui.Text(ctx, label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
	})
	bui.Probe(btn, "plugin-tb-error-"+pluginID)
	if open {
		if b := btn.Bounds(); b.W > 0 {
			c.titlebarErrAnchor = b
		}
	}
	if btn.Clicked() {
		if open {
			c.titlebarErrOpen = false
			c.titlebarErrPluginID = ""
			c.titlebarErrNotebook = ""
		} else {
			c.titlebarMenuOpen = false
			c.titlebarMenuTarget = ""
			c.titlebarErrOpen = true
			c.titlebarErrPluginID = pluginID
			c.titlebarErrNotebook = c.sup.NotebookRoot()
			c.titlebarErrAnchor = btn.Bounds()
			c.titlebarErrScroll.Y = 0
			c.titlebarErrCopiedAt = time.Time{}
			c.titlebarErrAICopiedAt = time.Time{}
		}
	}
}

func drawDangerAlertIcon(ctx *ui.Context, size float32, col ui.Color) {
	ui.Box(ctx).Size(size, size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		cx := r.X + r.W*0.5
		cy := r.Y + r.H*0.5
		rad := min(r.W, r.H)*0.5 - 1
		if rad <= 0 {
			return
		}
		p.Stroke(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, col, rad, 1.5)
		stemW := float32(1.5)
		stemH := rad * 0.72
		p.Fill(ui.Rect{X: cx - stemW*0.5, Y: cy - stemH*0.68, W: stemW, H: stemH}, col, stemW*0.5)
		dot := float32(1.8)
		p.Fill(ui.Rect{X: cx - dot*0.5, Y: cy + rad*0.36, W: dot, H: dot}, col, dot*0.5)
	})
}

func (c *Controller) renderTitlebarPendingStatus(ctx *ui.Context, pluginID string, count int) {
	pal := theme.Ocean()
	suffix := theme.Tr(" 项待处理", " pending")
	row := ui.Row(ctx.Key("plugin-tb-pending-" + pluginID)).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0)
	if theme.GlassShellEnabled() {
		row.Padding(0, 0, 0, theme.Space6)
	}
	row.Children(func() {
		ui.Box(ctx).Size(theme.StoreStatusDotSize, theme.StoreStatusDotSize).
			Radius(theme.RadiusPill).Background(pal.Accent).Shrink(0)
		ui.Row(ctx).Gap(0).AlignItems(ui.Center).Children(func() {
			ui.Text(ctx, strconv.Itoa(count)).Font("monospace").FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightMono).TextColor(pal.Accent).SingleLine()
			ui.Text(ctx, suffix).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				TextColor(pal.Accent).SingleLine()
		})
	})
}

type titlebarGhostActionOpts struct {
	ID            string
	Label         string
	Leading       *icons.Icon
	LeadingCustom func(size float32, colors theme.IconColors, active bool)
	Tone          string // "", "success", "danger"
	Disabled      bool
}

// renderTitlebarGhostAction renders the unified lightweight ghost text button
// for all plugin titlebar primary/retry actions so every plugin shares one calm
// chrome style instead of heavy filled pills.
func renderTitlebarGhostAction(ctx *ui.Context, opts titlebarGhostActionOpts) ui.Element {
	pal := theme.Ocean()
	cursor := ui.CursorPointer
	if opts.Disabled {
		cursor = ui.CursorDefault
	}
	btn := ui.ButtonBase(ctx.Key(opts.ID)).Height(theme.HeightChrome).
		PaddingX(theme.Space8).Gap(theme.Space6).AlignItems(ui.Center).
		Radius(theme.RadiusSM).Cursor(cursor).Disabled(opts.Disabled).Shrink(0).Label(opts.Label)
	hov := btn.Hovered() && !opts.Disabled
	prs := btn.Pressed() && !opts.Disabled
	bg := ui.Transparent
	fg := pal.TextSecondary
	switch opts.Tone {
	case "success":
		fg = pal.Success
		if prs {
			bg = pal.Selected
		} else if hov {
			bg = pal.ShellChrome().Hover
		}
	case "danger":
		fg = pal.Danger
		if prs {
			bg = pal.Danger.Alpha(0.20)
		} else if hov {
			bg = pal.DangerSurface
		}
	default:
		if prs {
			bg = pal.Selected
			fg = pal.Text
		} else if hov {
			bg = pal.ShellChrome().Hover
			fg = pal.Text
		}
	}
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		btn.Height(theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill).Shrink(1).MinWidth(0)
		if hov || prs || btn.FocusVisible() {
			bui.GlassControlSurface(btn, hov, prs, false)
		}
		fg = pal.GlassTextColor(fg, pal.Glass(false).ControlBG)
		bui.Tooltip(ctx, btn, opts.Label)
	} else {
		bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	bui.TactileButton(btn, hov, prs, opts.Disabled)
	if opts.Disabled {
		btn.Opacity(theme.DisabledOpacity)
	}
	btn.Children(func() {
		if opts.Leading != nil {
			icons.DrawAnimated(ctx, *opts.Leading, theme.IconInline, pal.DuoIconColors(fg), hov || prs)
		} else if opts.LeadingCustom != nil {
			opts.LeadingCustom(theme.IconInline, pal.DuoIconColors(fg), hov || prs)
		}
		label := ui.Text(ctx, opts.Label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(fg).SingleLine().Ellipsis("…")
		if glassShell {
			label.Shrink(1).MinWidth(0)
		} else {
			label.MaxWidth(150)
		}
	})
	if opts.ID != "" {
		bui.Probe(btn, opts.ID)
	}
	return btn
}

// compactTitlebarStatus keeps warning/danger notices visible while collapsing
// normal idle status to a compact HH:MM timestamp (with full text on hover).
// Verbose normal status strings stay hidden so the titlebar remains quiet.
func compactTitlebarStatus(text, tone string) (display, tooltip string, ok bool) {
	s := strings.TrimSpace(text)
	if s == "" {
		return "", "", false
	}
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "danger", "error", "warning", "warn":
		return s, s, true
	}
	if hm := extractShortTime(s); hm != "" {
		return hm, s, true
	}
	return "", "", false
}

func extractShortTime(s string) string {
	isDigit := func(b byte) bool { return b >= '0' && b <= '9' }
	for i := 0; i+4 < len(s); i++ {
		if !isDigit(s[i]) || !isDigit(s[i+1]) || s[i+2] != ':' || !isDigit(s[i+3]) || !isDigit(s[i+4]) {
			continue
		}
		if i > 0 && isDigit(s[i-1]) {
			continue
		}
		if i+5 < len(s) && isDigit(s[i+5]) {
			continue
		}
		hh := (s[i]-'0')*10 + (s[i+1] - '0')
		mm := (s[i+3]-'0')*10 + (s[i+4] - '0')
		if hh <= 23 && mm <= 59 {
			return s[i : i+5]
		}
	}
	return ""
}

func renderTitlebarQuietStatus(ctx *ui.Context, display, tooltip, tone string) {
	pal := theme.Ocean()
	textCol := pal.TextSecondary
	dotCol, showDot := logToneDotColor(pal, tone)
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "danger", "error":
		textCol = pal.Danger
	case "warning", "warn":
		textCol = pal.Warning
	default:
		showDot = false
	}
	wrap := ui.Row(ctx).Height(theme.HeightChrome).PaddingX(theme.Space6).Gap(theme.Space6).
		AlignItems(ui.Center).MaxWidth(theme.PluginTitlebarStatusMaxW).MinWidth(0).Shrink(1)
	if strings.TrimSpace(tooltip) != "" {
		bui.WrappedTooltip(ctx, wrap, tooltip)
	}
	wrap.Children(func() {
		if showDot {
			ui.Box(ctx).Size(theme.StoreStatusDotSize, theme.StoreStatusDotSize).
				Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
		}
		ui.Text(ctx, display).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(textCol).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
	})
}

func (c *Controller) renderRunningActionPill(
	ctx *ui.Context,
	pluginID string,
	vs plugins.PluginViewState,
	primaryAct *plugins.UIButton,
	canCancel bool,
) {
	pal := theme.Ocean()
	actionID := vs.BusyAction
	var activeBtn *plugins.UIButton
	if actionID == "" && primaryAct != nil {
		actionID = primaryAct.ID
		activeBtn = primaryAct
	} else if primaryAct != nil && primaryAct.ID == actionID {
		activeBtn = primaryAct
	} else if vs.Page != nil {
		for i := range vs.Page.HeaderActions {
			if vs.Page.HeaderActions[i].ID == actionID {
				cp := vs.Page.HeaderActions[i]
				activeBtn = &cp
				break
			}
		}
	}
	verb, progressText := formatRunningActionLabel(actionID, activeBtn, vs)

	cursor := ui.CursorDefault
	if canCancel {
		cursor = ui.CursorPointer
	}
	padR := theme.Space8
	if canCancel {
		padR = theme.Space4
	}
	a11y := verb
	if progressText != "" {
		a11y += " " + progressText
	}
	if canCancel {
		a11y += theme.Tr("，点击取消", ", click to cancel")
	}

	pill := ui.ButtonBase(ctx.Key("plugin-tb-running-"+pluginID)).Height(theme.HeightChrome).
		Padding(0, padR, 0, theme.Space8).Gap(theme.Space6).
		AlignItems(ui.Center).Radius(theme.RadiusSM).
		Cursor(cursor).Disabled(!canCancel).DimDisabled(false).Shrink(0).Label(a11y)
	hov := pill.Hovered() && canCancel
	prs := pill.Pressed() && canCancel
	bg := ui.Transparent
	if prs {
		bg = pal.Selected
	} else if hov {
		bg = pal.ShellChrome().Hover
	}
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		bui.GlassControlSurface(pill, hov, prs, true).Height(theme.GlassCapsuleBtnSize).Shrink(1).MinWidth(0)
	} else {
		bui.AnimateSurfaceColors(pill, bg, ui.Transparent, false)
	}
	if canCancel {
		bui.TactileButton(pill, hov, prs, false)
		bui.Tooltip(ctx, pill, theme.Tr("点击取消当前任务", "Click to cancel task"))
	}
	pill.Children(func() {
		ui.Spinner(ctx).FontSize(theme.IconInline).TextColor(pal.Accent).Label(verb)
		label := ui.Text(ctx, verb).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine().Ellipsis("…")
		if glassShell {
			label.Shrink(1).MinWidth(0)
		} else {
			label.MaxWidth(150)
		}
		if progressText != "" {
			ui.Text(ctx, progressText).Font("monospace").FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightMono).TextColor(pal.Accent).SingleLine().Shrink(0)
		}
		if canCancel {
			chipBG := ui.Transparent
			sqCol := pal.Accent
			if prs {
				chipBG = pal.AccentPressed
				sqCol = pal.AccentText
			} else if hov {
				chipBG = pal.Accent
				sqCol = pal.AccentText
			}
			chip := ui.Box(ctx).Size(theme.PluginCancelChipSize, theme.PluginCancelChipSize).
				Radius(theme.RadiusSM).Center().Shrink(0)
			if glassShell {
				chip.Radius(theme.RadiusPill)
			}
			bui.AnimateSurfaceColors(chip, chipBG, ui.Transparent, false)
			chip.Children(func() {
				ui.Box(ctx).Size(theme.PluginCancelStopSize, theme.PluginCancelStopSize).
					Radius(theme.RadiusXS).Background(sqCol)
			})
		}
	})
	bui.Probe(pill, "plugin-tb-running-"+pluginID)
	if canCancel && pill.Clicked() {
		c.sup.CancelAction(pluginID)
	}
}

func titlebarIconOptions(id, label string) bui.IconButtonOptions {
	opts := bui.IconButtonOptions{
		ID: id, Label: label, Tooltip: label,
		Variant: bui.IconChrome, ChromeHover: true,
		Size: theme.HeightChrome, IconSize: theme.IconAction, Radius: theme.RadiusSM,
	}
	if theme.GlassShellEnabled() {
		opts.Size = theme.GlassCapsuleBtnSize
		opts.Radius = theme.RadiusPill
	}
	return opts
}

func (c *Controller) renderMoreMenuTrigger(ctx *ui.Context, id, target string, disabled bool) {
	open := c.titlebarMenuOpen && c.titlebarMenuTarget == target
	opts := titlebarIconOptions(id, theme.Tr("更多", "More"))
	opts.Tooltip = theme.Tr("更多操作", "More actions")
	opts.Active = open
	opts.ActiveStyle = bui.ActiveAccent
	opts.Disabled = disabled
	btn := bui.IconButton(ctx, icons.More, opts)
	if open {
		if b := btn.Bounds(); b.W > 0 {
			c.titlebarMenuAnchor = b
		}
	}
	if btn.Clicked() && !disabled {
		if open {
			c.titlebarMenuOpen = false
			c.titlebarMenuTarget = ""
			c.titlebarMenuCursor = -1
		} else {
			c.titlebarErrOpen = false
			c.titlebarErrPluginID = ""
			c.titlebarMenuOpen = true
			c.titlebarMenuTarget = target
			c.titlebarMenuAnchor = btn.Bounds()
			c.titlebarMenuCursor = -1
		}
	}
}

// RenderTitlebarOverlays draws the floating "⋯" More menu and Error detail
// popover inside the window's top Overlay layer.
func (c *Controller) RenderTitlebarOverlays(ctx *ui.Context, tab string, onSelectTab func(nextTab string)) {
	if c.sup == nil {
		return
	}
	if !c.titlebarMenuOpen && !c.titlebarErrOpen {
		return
	}

	scrim := ui.Box(ctx.Key("plugin-tb-overlay-scrim")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
	if scrim.OverlayShortcut(0, ui.KeyEscape) {
		c.CloseTitlebarOverlays()
		ctx.Invalidate()
		return
	}
	var surface ui.Element
	var hasSurface bool
	if c.titlebarErrOpen {
		surface, hasSurface = c.renderTitlebarErrorPopover(ctx, tab, onSelectTab)
	} else if c.titlebarMenuOpen {
		surface, hasSurface = c.renderTitlebarMoreMenu(ctx, tab, onSelectTab)
	}
	if scrim.Clicked() && (!hasSurface || !surface.Hovered()) {
		c.CloseTitlebarOverlays()
	}
}

func (c *Controller) renderTitlebarErrorPopover(ctx *ui.Context, tab string, _ func(nextTab string)) (ui.Element, bool) {
	pluginID, ok := strings.CutPrefix(tab, modals.TabPluginPrefix)
	if !ok || pluginID == "" || pluginID != c.titlebarErrPluginID || c.sup.NotebookRoot() != c.titlebarErrNotebook {
		c.titlebarErrOpen = false
		c.titlebarErrPluginID = ""
		c.titlebarErrNotebook = ""
		return ui.Element{}, false
	}
	inst, found := c.sup.GetInstalled(pluginID)
	if !found {
		c.titlebarErrOpen = false
		c.titlebarErrPluginID = ""
		c.titlebarErrNotebook = ""
		return ui.Element{}, false
	}
	vs, _, failed, _ := c.pluginVisualState(pluginID, inst)
	uninstErr := strings.TrimSpace(c.sup.UninstallError(pluginID))
	detail := resolvePluginErrorDetail(vs, uninstErr)
	if detail == "" && !failed {
		c.titlebarErrOpen = false
		c.titlebarErrPluginID = ""
		c.titlebarErrNotebook = ""
		return ui.Element{}, false
	}
	headline := shortPluginErrorLabel(failed, uninstErr != "", vs)
	if detail == "" {
		detail = theme.Tr("未能启动插件，请查看日志了解详情。", "Failed to start plugin. Open logs for details.")
	}
	headlineCol := theme.Ocean().Danger
	if !failed && uninstErr == "" && vs.BackgroundError != nil && vs.BackgroundError.Severity == "warning" {
		headlineCol = theme.Ocean().Warning
	}

	pal := theme.Ocean()
	vpW, _ := ctx.Size()
	popW := min(theme.PluginTitlebarPopoverW, max(vpW-theme.Space16, 1))
	anchor := c.titlebarErrAnchor
	if anchor.W <= 0 {
		anchor = ui.Rect{X: max(vpW-theme.PluginTitlebarPopoverW-theme.Space16, theme.Space8), Y: theme.Space8, W: theme.HeightChrome, H: theme.HeightChrome}
	}
	spec := bui.PlaceBelow(anchor).InGlassCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})

	var card ui.Element
	bui.FloatingMenuPanel(ctx, bui.FloatingMenuPanelOptions{
		ID:           "plugin-tb-err-popover-" + pluginID,
		Spec:         spec,
		Width:        popW,
		EstHeight:    200,
		MaxHeightCap: 320,
		NoPadding:    true,
		Role:         ui.RoleDialog,
		Inline:       true,
		DisableEsc:   true,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		card = panel
		panel.Padding(theme.Space16).Gap(theme.Space10)
		panel.Children(func() {
			ui.Text(ctx, headline).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightTitle).TextColor(headlineCol)

			bui.Scroll(ctx.Key("plugin-tb-err-scroll-"+pluginID), &c.titlebarErrScroll).
				FillWidth().MinWidth(0).MaxHeight(max(layout.MaxHeight-96, 80)).Children(func() {
				ui.Text(ctx, detail).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary)
			})

			copied := !c.titlebarErrCopiedAt.IsZero() && time.Since(c.titlebarErrCopiedAt) < 1500*time.Millisecond
			copyLabel := theme.Tr("复制详情", "Copy details")
			if copied {
				copyLabel = theme.Tr("已复制", "Copied")
			}
			aiCopied := !c.titlebarErrAICopiedAt.IsZero() && time.Since(c.titlebarErrAICopiedAt) < 1500*time.Millisecond
			aiCopyLabel := theme.Tr("复制报错给 AI", "Copy Error for AI")
			if aiCopied {
				aiCopyLabel = theme.Tr("已复制", "Copied")
			}
			actions := ui.Row(ctx).FillWidth().Gap(theme.Space12).AlignItems(ui.Center).Wrap()
			if theme.GlassShellEnabled() {
				actions.Gap(theme.Space6)
			}
			actions.Children(func() {
				aiCopyBtn := renderPopoverTextLink(ctx, "plugin-err-copy-ai-"+pluginID, aiCopyLabel)
				if aiCopyBtn.Clicked() {
					locale := c.localeString()
					pluginName := inst.Manifest.Name.Resolve(locale)
					if c.copyErrorReportForAI(ctx, pluginID, pluginName, headline, detail, c.recentFrontendErrorsForAI(pluginID)) {
						c.titlebarErrAICopiedAt = time.Now()
						sup := c.sup
						time.AfterFunc(1550*time.Millisecond, func() {
							if sup != nil {
								sup.NotifyRedraw()
							}
						})
					}
				}
				copyBtn := renderPopoverTextLink(ctx, "plugin-err-copy-"+pluginID, copyLabel)
				if copyBtn.Clicked() {
					ctx.Services().WriteClipboard(detail)
					c.titlebarErrCopiedAt = time.Now()
					sup := c.sup
					time.AfterFunc(1550*time.Millisecond, func() {
						if sup != nil {
							sup.NotifyRedraw()
						}
					})
				}
				logBtn := renderPopoverTextLink(ctx, "plugin-err-logs-"+pluginID, theme.Tr("打开日志", "Open logs"))
				if logBtn.Clicked() {
					c.CloseTitlebarOverlays()
					plugins.OpenLogFile()
				}
				if !inst.Manifest.IsDeclarativeOnly() && uninstErr == "" && (vs.Page == nil || vs.RetryKind != plugins.RetryKindNone) {
					reloadBtn := renderPopoverTextLink(ctx, "plugin-err-reload-"+pluginID, theme.Tr("重新加载", "Reload"))
					if reloadBtn.Clicked() {
						c.CloseTitlebarOverlays()
						c.sup.RestartPluginAsync(pluginID)
					}
				}
			})
		})
	})
	return card, true
}

func renderPopoverTextLink(ctx *ui.Context, id, label string) ui.Element {
	if theme.GlassShellEnabled() {
		return bui.SettingsTextAction(ctx, id, label, nil).Height(theme.HeightMicro)
	}
	pal := theme.Ocean()
	btn := ui.ButtonBase(ctx.Key(id)).Height(theme.HeightMicro).PaddingX(theme.Space4).
		Radius(theme.RadiusXS).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(label)
	fg := pal.Accent
	bg := ui.Transparent
	if btn.Pressed() {
		bg = pal.Selected
	} else if btn.Hovered() {
		bg = pal.Hover
	}
	bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	btn.Children(func() {
		ui.Text(ctx, label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
	})
	bui.Probe(btn, id)
	return btn
}

func (c *Controller) renderTitlebarMoreMenu(ctx *ui.Context, tab string, onSelectTab func(nextTab string)) (ui.Element, bool) {
	var items []bui.MenuItemSpec
	if modals.IsStoreTab(tab) {
		entry, _, isInstalled, installingID, ok := c.resolveStoreDetailState()
		if !ok || !isInstalled || c.titlebarMenuTarget != storeDetailMenuTargetPrefix+entry.ID {
			c.CloseTitlebarOverlays()
			return ui.Element{}, false
		}
		items = c.buildStoreDetailMoreMenuItems(ctx, entry, installingID)
	} else {
		pluginID, ok := strings.CutPrefix(tab, modals.TabPluginPrefix)
		if !ok || pluginID == "" || c.titlebarMenuTarget != pluginID {
			c.CloseTitlebarOverlays()
			return ui.Element{}, false
		}
		inst, found := c.sup.GetInstalled(pluginID)
		if !found {
			c.CloseTitlebarOverlays()
			return ui.Element{}, false
		}
		items = c.buildPluginMoreMenuItems(pluginID, inst, onSelectTab)
	}
	if len(items) == 0 {
		c.CloseTitlebarOverlays()
		return ui.Element{}, false
	}

	vpW, _ := ctx.Size()
	menuW := min(theme.PluginTitlebarMenuW, max(vpW-theme.Space16, 1))
	anchor := c.titlebarMenuAnchor
	if anchor.W <= 0 {
		anchor = ui.Rect{X: max(vpW-theme.HeightCompact-theme.Space12, theme.Space8), Y: theme.Space8, W: theme.HeightCompact, H: theme.HeightCompact}
	}
	spec := bui.PlaceBelow(anchor).InGlassCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	estH := bui.EstimateMenuHeight(items)

	var panel ui.Element
	bui.FloatingMenuPanel(ctx, bui.FloatingMenuPanelOptions{
		ID:           "plugin-tb-more-menu",
		Spec:         spec,
		Width:        menuW,
		EstHeight:    estH,
		MaxHeightCap: 360,
		Role:         ui.RoleMenu,
		Inline:       true,
		DisableEsc:   true,
	}, func(card ui.Element, layout bui.FloatingMenuLayout) {
		panel = card
		bui.NavigateMenu(ctx, card, items, &c.titlebarMenuCursor)
		card.Children(func() {
			bui.Scroll(ctx).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
				ui.Column(ctx).FillWidth().Gap(theme.MenuGap).Children(func() {
					for i, item := range items {
						row := bui.MenuRow(ctx, item, i == c.titlebarMenuCursor)
						if !item.Separator && !item.Disabled && row.Clicked() && item.OnClick != nil {
							item.OnClick()
						}
					}
				})
			})
		})
	})
	return panel, true
}

func (c *Controller) buildUninstallMenuItem(
	id, pluginID string,
	disabled bool,
	onAfter func(),
) bui.MenuItemSpec {
	uninstBusy := c.sup.IsPluginUninstalling(pluginID)
	uninstLbl := theme.Tr("卸载", "Uninstall")
	if uninstBusy {
		uninstLbl = theme.Tr("卸载中…", "Uninstalling…")
	}
	trashIc := icons.Trash
	return bui.MenuItemSpec{
		ID:       id,
		Label:    uninstLbl,
		Icon:     &trashIc,
		Danger:   true,
		Disabled: disabled || uninstBusy || c.sup.IsPluginBusyAnyNotebook(pluginID),
		OnClick: func() {
			c.CloseTitlebarOverlays()
			c.uninstallPlugin(pluginID, onAfter)
		},
	}
}

// buildMenubarToggleItem is a checked row that shows or hides a plugin's
// menu bar icons; ok is false for plugins without any.
func (c *Controller) buildMenubarToggleItem(id, pluginID string) (bui.MenuItemSpec, bool) {
	if !c.sup.HasMenubarItems(pluginID) {
		return bui.MenuItemSpec{}, false
	}
	shown := !c.sup.MenubarHidden(pluginID)
	return bui.MenuItemSpec{
		ID:      id,
		Label:   theme.Tr("在菜单栏显示图标", "Show in Menu Bar"),
		Checked: shown,
		OnClick: func() {
			c.CloseTitlebarOverlays()
			c.sup.SetMenubarHidden(pluginID, shown)
		},
	}, true
}

func (c *Controller) buildStoreDetailMoreMenuItems(
	ctx *ui.Context,
	entry plugins.StoreAppEntry,
	installingID string,
) []bui.MenuItemSpec {
	items := make([]bui.MenuItemSpec, 0, 3)
	if repo := strings.TrimSpace(entry.Repo); repo != "" && !strings.Contains(repo, "://") {
		linkIc := icons.LinkOpen
		items = append(items, bui.MenuItemSpec{
			ID:    "store-detail-menu-repo",
			Label: theme.Tr("打开项目主页", "Open Repository"),
			Icon:  &linkIc,
			OnClick: func() {
				c.CloseTitlebarOverlays()
				ctx.OpenURL("https://github.com/" + strings.TrimPrefix(repo, "/"))
			},
		})
		items = append(items, bui.MenuItemSpec{Separator: true})
	}
	if mb, ok := c.buildMenubarToggleItem("app-store-detail-menubar", entry.ID); ok {
		items = append(items, mb, bui.MenuItemSpec{Separator: true})
	}
	items = append(items, c.buildUninstallMenuItem("app-store-detail-uninstall", entry.ID, c.sup.StoreBusy(), nil))
	return items
}

func (c *Controller) buildPluginMoreMenuItems(
	pluginID string,
	inst plugins.InstalledApp,
	onSelectTab func(nextTab string),
) []bui.MenuItemSpec {
	vs, _, failed, live := c.pluginVisualState(pluginID, inst)
	declarative := inst.Manifest.IsDeclarativeOnly()
	uninstBusy := c.sup.IsPluginUninstalling(pluginID) || vs.BusyAction == "__uninstall__"
	pluginBusyAny := c.sup.IsPluginBusyAnyNotebook(pluginID)
	actionRunning := !uninstBusy && vs.BusyAction != "" && (live || (inst.Enabled && vs.BusyAction == "__retry_note_saved__"))

	items := make([]bui.MenuItemSpec, 0, 8)

	// 1. Header actions declared by the plugin (secondary actions, plus primary action if displaced by a retry button).
	if live && vs.Page != nil {
		primaryAct, secondaryActs := splitHeaderActions(vs.Page)
		uninstErr := strings.TrimSpace(c.sup.UninstallError(pluginID))
		errDetail := resolvePluginErrorDetail(vs, uninstErr)
		hasError := !uninstBusy && (uninstErr != "" || failed || (live && !actionRunning && errDetail != ""))
		primaryDisplaced := hasError && !(vs.RetryKind == plugins.RetryKindNoteSaved && vs.SavePausedConfirm)
		if primaryDisplaced && primaryAct != nil {
			b := *primaryAct
			ic := resolveBuiltInButtonIcon(b.Icon)
			items = append(items, bui.MenuItemSpec{
				ID:       "plugin-menu-act-" + pluginID + "-" + b.ID,
				Label:    b.Label,
				Icon:     ic,
				Danger:   b.Variant == plugins.VariantDanger,
				Disabled: vs.Loading || actionRunning || uninstBusy,
				OnClick: func() {
					c.CloseTitlebarOverlays()
					c.sup.TriggerActionAsync(pluginID, b.ID)
				},
			})
		}
		for _, act := range secondaryActs {
			b := act
			ic := resolveBuiltInButtonIcon(b.Icon)
			items = append(items, bui.MenuItemSpec{
				ID:       "plugin-menu-act-" + pluginID + "-" + b.ID,
				Label:    b.Label,
				Icon:     ic,
				Danger:   b.Variant == plugins.VariantDanger,
				Disabled: vs.Loading || actionRunning || uninstBusy,
				OnClick: func() {
					c.CloseTitlebarOverlays()
					c.sup.TriggerActionAsync(pluginID, b.ID)
				},
			})
		}
	}

	// 2. Scoped cancel for queued background note.saved tasks (if any).
	if live && vs.PendingSaves > 0 {
		stopIc := icons.Stop
		cancelLabel := theme.Tr("取消待处理任务", "Cancel pending tasks")
		items = append(items, bui.MenuItemSpec{
			ID:    "plugin-menu-cancel-pending-" + pluginID,
			Label: cancelLabel,
			Icon:  &stopIc,
			OnClick: func() {
				c.CloseTitlebarOverlays()
				c.sup.CancelPendingSaves(pluginID)
			},
		})
	}

	// 3. View in App Store detail (with mono version hint).
	verHint := ""
	if v := strings.TrimSpace(inst.Manifest.Version); v != "" {
		verHint = "v" + strings.TrimPrefix(v, "v")
	}
	pkgIc := icons.Package
	items = append(items, bui.MenuItemSpec{
		ID:    "plugin-menu-store-" + pluginID,
		Label: theme.Tr("在应用商店查看", "View in App Store"),
		Hint:  verHint,
		Icon:  &pkgIc,
		OnClick: func() {
			c.CloseTitlebarOverlays()
			c.openInstalledPluginReadme(inst)
			if onSelectTab != nil {
				onSelectTab(modals.TabAppStore)
			}
		},
	})

	// 4. Restart the sandbox of an enabled runtime plugin.
	if inst.Enabled && !declarative {
		refIc := icons.Refresh
		items = append(items, bui.MenuItemSpec{
			ID:       "plugin-menu-reload-" + pluginID,
			Label:    theme.Tr("重新加载", "Reload Plugin"),
			Icon:     &refIc,
			Disabled: vs.Loading || pluginBusyAny,
			OnClick: func() {
				c.CloseTitlebarOverlays()
				c.sup.RestartPluginAsync(pluginID)
			},
		})
	}

	// 5. Show or hide the plugin's menu bar icons.
	if mb, ok := c.buildMenubarToggleItem("plugin-menu-menubar-"+pluginID, pluginID); ok {
		items = append(items, mb)
	}

	// 6. Separator + Uninstall (danger, unified guard with App Store detail).
	if pluginID != plugins.DiagnosticsPluginID {
		items = append(items, bui.MenuItemSpec{Separator: true})
		items = append(items, c.buildUninstallMenuItem("plugin-hdr-uninstall-"+pluginID, pluginID, vs.Loading, func() {
			if onSelectTab != nil && c.activeSettingsTab == modals.TabPluginPrefix+pluginID {
				onSelectTab(modals.TabAppStore)
			}
		}))
	}

	return items
}

func estimatePluginMenuHeight(items []bui.MenuItemSpec) float32 {
	return bui.EstimateMenuHeight(items)
}

func splitHeaderActions(page *plugins.UIPage) (primary *plugins.UIButton, secondary []plugins.UIButton) {
	if page == nil || len(page.HeaderActions) == 0 {
		return nil, nil
	}
	primaryIdx := -1
	for i := range page.HeaderActions {
		if page.HeaderActions[i].Variant == plugins.VariantPrimary {
			primaryIdx = i
			break
		}
	}
	if primaryIdx < 0 {
		for i := range page.HeaderActions {
			if page.HeaderActions[i].Variant == plugins.VariantDanger {
				primaryIdx = i
				break
			}
		}
	}
	for i := range page.HeaderActions {
		b := page.HeaderActions[i]
		if i == primaryIdx {
			cp := b
			primary = &cp
			continue
		}
		secondary = append(secondary, b)
	}
	return primary, secondary
}

func resolvePluginErrorDetail(vs plugins.PluginViewState, uninstErr string) string {
	if uninstErr != "" {
		return uninstErr
	}
	if msg := strings.TrimSpace(vs.Error); msg != "" {
		return msg
	}
	if (vs.LastActionWasHeader || isHeaderActionID(vs.Page, vs.LastActionID)) &&
		strings.EqualFold(strings.TrimSpace(vs.LastActionTone), "danger") {
		if msg := strings.TrimSpace(vs.LastActionMessage); msg != "" {
			return msg
		}
		return theme.Tr("操作执行失败", "Action failed")
	}
	return ""
}

func findPageButton(page *plugins.UIPage, actionID string) *plugins.UIButton {
	if page == nil || actionID == "" {
		return nil
	}
	for i := range page.HeaderActions {
		if page.HeaderActions[i].ID == actionID {
			return &page.HeaderActions[i]
		}
	}
	for ci := range page.Cards {
		for ii := range page.Cards[ci].Items {
			for bi := range page.Cards[ci].Items[ii].Buttons {
				if page.Cards[ci].Items[ii].Buttons[bi].ID == actionID {
					return &page.Cards[ci].Items[ii].Buttons[bi]
				}
			}
		}
	}
	return nil
}

func shortPluginErrorLabel(failed, hasUninstErr bool, vs plugins.PluginViewState) string {
	if hasUninstErr || vs.RetryKind == plugins.RetryKindUninstall {
		return theme.Tr("卸载失败", "Uninstall failed")
	}
	if failed {
		return theme.Tr("启动失败", "Failed to start")
	}
	if vs.BackgroundError != nil && strings.TrimSpace(vs.BackgroundError.Label) != "" {
		return strings.TrimSpace(vs.BackgroundError.Label)
	}
	if lbl := strings.TrimSpace(vs.LastActionErrorLabel); lbl != "" {
		return lbl
	}
	if btn := findPageButton(vs.Page, vs.FailedActionID); btn != nil && strings.TrimSpace(btn.ErrorLabel) != "" {
		return strings.TrimSpace(btn.ErrorLabel)
	}
	if btn := findPageButton(vs.Page, vs.LastActionID); btn != nil && strings.TrimSpace(btn.ErrorLabel) != "" {
		return strings.TrimSpace(btn.ErrorLabel)
	}
	return theme.Tr("操作失败", "Error")
}

func resolvePluginRetryLabel(failed, hasUninstErr bool, vs plugins.PluginViewState) string {
	if hasUninstErr || vs.RetryKind == plugins.RetryKindUninstall {
		return theme.Tr("重试卸载", "Retry Uninstall")
	}
	if failed || vs.RetryKind == plugins.RetryKindReload {
		return theme.Tr("重新加载", "Reload")
	}
	if vs.BackgroundError != nil && strings.TrimSpace(vs.BackgroundError.RetryLabel) != "" {
		return strings.TrimSpace(vs.BackgroundError.RetryLabel)
	}
	if lbl := strings.TrimSpace(vs.LastActionRetryLabel); lbl != "" {
		return lbl
	}
	if btn := findPageButton(vs.Page, vs.FailedActionID); btn != nil && strings.TrimSpace(btn.RetryLabel) != "" {
		return strings.TrimSpace(btn.RetryLabel)
	}
	if btn := findPageButton(vs.Page, vs.LastActionID); btn != nil && strings.TrimSpace(btn.RetryLabel) != "" {
		return strings.TrimSpace(btn.RetryLabel)
	}
	return theme.Tr("重试", "Retry")
}

func hasDangerHeaderAction(page *plugins.UIPage) bool {
	if page == nil {
		return false
	}
	for _, b := range page.HeaderActions {
		if b.Variant == plugins.VariantDanger {
			return true
		}
	}
	return false
}

func resolvePluginTitlebarStatus(vs plugins.PluginViewState) (text, tone string) {
	headerAct := vs.LastActionWasHeader || isHeaderActionID(vs.Page, vs.LastActionID)
	cardAct := vs.LastActionID != "" && !headerAct && isCardActionID(vs.Page, vs.LastActionID)
	if headerAct && strings.TrimSpace(vs.LastActionMessage) != "" {
		text = strings.TrimSpace(vs.LastActionMessage)
		tone = vs.LastActionTone
	} else if !cardAct {
		text = strings.TrimSpace(vs.Notice)
		if text == "" && vs.Page != nil {
			text = strings.TrimSpace(vs.Page.Status)
		}
	} else if vs.Page != nil {
		pageSt := strings.TrimSpace(vs.Page.Status)
		if pageSt != "" && pageSt != strings.TrimSpace(vs.LastActionMessage) {
			text = pageSt
		}
	}
	// The enable switch already communicates enabled/disabled state; never repeat it.
	switch strings.ToLower(text) {
	case "已启用", "enabled", "已停用", "disabled":
		return "", ""
	}
	if tone == "" && text != "" && hasDangerHeaderAction(vs.Page) {
		tone = "warning"
	}
	return text, tone
}

func formatRunningActionLabel(actionID string, btn *plugins.UIButton, vs plugins.PluginViewState) (verb, progress string) {
	ap := vs.ActionProgress
	if ap.Label != "" {
		verb = ap.Label
	} else {
		var b plugins.UIButton
		if btn != nil {
			b = *btn
		} else {
			b = plugins.UIButton{ID: actionID}
		}
		verb = resolveActionButtonLabel(b, actionFeedbackFromView(vs), true, false)
	}
	switch {
	case ap.Total > 0:
		verb = strings.TrimSuffix(strings.TrimSuffix(verb, "…"), "...")
		progress = fmt.Sprintf("%d/%d", ap.Done, ap.Total)
	case ap.HasProgress:
		verb = strings.TrimSuffix(strings.TrimSuffix(verb, "…"), "...")
		pct := int(math.Round(ap.Progress * 100))
		progress = fmt.Sprintf("%d%%", max(min(pct, 100), 0))
	case vs.Page != nil && vs.Page.Progress != nil:
		verb = strings.TrimSuffix(strings.TrimSuffix(verb, "…"), "...")
		pct := int(math.Round(*vs.Page.Progress * 100))
		progress = fmt.Sprintf("%d%%", max(min(pct, 100), 0))
	}
	return verb, progress
}

func formatLanguageExtensions(inst plugins.InstalledApp) string {
	langs := plugins.ActiveLanguagesForPlugin(inst.Manifest.ID)
	if len(langs) == 0 {
		langs = plugins.LoadPluginLanguagesFromDir(inst.InstallDir, &inst.Manifest)
	}
	if len(langs) == 0 {
		return ""
	}
	seen := make(map[string]bool)
	tags := make([]string, 0, 4)
	add := func(s string) {
		t := strings.TrimSpace(s)
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		tags = append(tags, t)
	}
	for _, info := range langs {
		for _, ext := range info.Contrib.Extensions {
			add(ext)
		}
	}
	if len(tags) == 0 {
		for _, info := range langs {
			for _, fn := range info.Contrib.Filenames {
				add(fn)
			}
		}
	}
	if len(tags) == 0 {
		return ""
	}
	if len(tags) > 3 {
		return strings.Join(tags[:3], " ") + " +" + strconv.Itoa(len(tags)-3)
	}
	return strings.Join(tags, " ")
}

func (c *Controller) findCatalogEntry(pluginID string) *plugins.StoreAppEntry {
	if c.sup == nil {
		return nil
	}
	catalog := c.sup.Catalog()
	if catalog == nil {
		return nil
	}
	for i := range catalog.Apps {
		if catalog.Apps[i].ID == pluginID {
			e := catalog.Apps[i]
			return &e
		}
	}
	return nil
}

func (c *Controller) openInstalledPluginReadme(inst plugins.InstalledApp) {
	if entry := c.findCatalogEntry(inst.Manifest.ID); entry != nil {
		c.openStoreReadme(*entry, inst)
		return
	}
	synthetic := plugins.StoreAppEntry{
		ID:                inst.Manifest.ID,
		Category:          inst.Manifest.EffectiveCategory(),
		Name:              inst.Manifest.Name,
		Summary:           inst.Manifest.Summary,
		Version:           inst.Manifest.Version,
		Author:            inst.Manifest.Author,
		Repo:              inst.Manifest.Repo,
		Beta:              inst.Manifest.Beta,
		Permissions:       inst.Manifest.Permissions,
		PermissionReasons: plugins.ClonePermissionReasons(inst.Manifest.PermissionReasons),
		Icon:              inst.Manifest.Icon,
	}
	c.openStoreReadme(synthetic, inst)
}
