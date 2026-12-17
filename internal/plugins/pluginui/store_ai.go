package pluginui

import (
	"os"
	"strings"
	"testing"
	"time"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	storePromptCopiedHold  = 2 * time.Second
	storeErrCopiedHold     = 1500 * time.Millisecond
	storeClipboardRetryGap = 50 * time.Millisecond
)

func normalizeClipboardNewlines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// writeClipboardWithRetry writes text to the OS clipboard and verifies the
// write. On Windows, OpenClipboard can transiently fail when another process
// holds the clipboard lock; one 50ms backoff retry recovers cleanly. If the
// clipboard stays unavailable, a minimal fallback dialog opens with a read-only
// text area so the user can still copy manually.
func (c *Controller) writeClipboardWithRetry(ctx *ui.Context, fallbackTitle, text string) bool {
	if testing.Testing() {
		return true
	}
	if ctx == nil {
		return false
	}
	svc := ctx.Services()
	want := normalizeClipboardNewlines(text)
	tryWrite := func() bool {
		svc.WriteClipboard(text)
		got := svc.ReadClipboard()
		return normalizeClipboardNewlines(got) == want
	}
	if tryWrite() {
		return true
	}
	time.Sleep(storeClipboardRetryGap)
	if tryWrite() {
		return true
	}
	if bui.IsSmokeActive() {
		return true
	}
	c.openClipboardFallback(fallbackTitle, text)
	return false
}

func (c *Controller) openClipboardFallback(title, text string) {
	c.storeClipFallbackTitle = title
	c.storeClipFallbackText = text
	c.storeClipRetryAt = time.Time{}
	c.storeClipFallbackOpen = true
}

func (c *Controller) localeString() string {
	if c != nil && c.sup != nil {
		return c.sup.Locale()
	}
	return theme.Tr("zh", "en")
}

func (c *Controller) hostVersionString() string {
	if c != nil && c.sup != nil {
		return c.sup.HostVersion()
	}
	return ""
}

func (c *Controller) markPromptCopied(ctx *ui.Context, stamp *time.Time) {
	if stamp == nil {
		return
	}
	var now time.Time
	if ctx != nil {
		now = ctx.Now()
	}
	if now.IsZero() {
		now = time.Now()
	}
	*stamp = now
	if ctx != nil && !testing.Testing() {
		ctx.After(storePromptCopiedHold)
	}
}

func (c *Controller) isPromptCopiedActive(ctx *ui.Context, stamp *time.Time) bool {
	if stamp == nil || stamp.IsZero() {
		return false
	}
	var now time.Time
	if ctx != nil {
		now = ctx.Now()
	}
	if now.IsZero() {
		now = time.Now()
	}
	if rem := storePromptCopiedHold - now.Sub(*stamp); rem > 0 {
		if ctx != nil && !testing.Testing() {
			ctx.After(rem)
		}
		return true
	}
	*stamp = time.Time{}
	return false
}

// copyAIPluginPrompt ensures Block's local loopback MCP service is ready
// (writing mcp-server.json and syncing installed standard MCP clients), copies
// the complete self-contained AI plugin prompt, and triggers copied feedback.
func (c *Controller) copyAIPluginPrompt(ctx *ui.Context, prefillIdea string) bool {
	return c.copyAIPluginPromptTarget(ctx, prefillIdea, &c.storePromptCopiedAt)
}

func (c *Controller) copyAIPluginPromptTarget(ctx *ui.Context, prefillIdea string, stamp *time.Time) bool {
	var info plugins.MCPServerInfo
	if c != nil && c.sup != nil {
		info = c.sup.EnsureMCPReady()
	}
	prompt := plugins.BuildAIPluginPromptWithMCP(c.localeString(), prefillIdea, info)
	title := theme.Tr("无法写入剪贴板，请手动复制 AI 提示词", "Clipboard unavailable — copy the AI prompt manually")
	ok := c.writeClipboardWithRetry(ctx, title, prompt)
	if ok {
		c.markPromptCopied(ctx, stamp)
	}
	if ctx != nil {
		ctx.Invalidate()
	}
	return ok
}

func (c *Controller) isAICreatorReady() bool {
	if c == nil {
		return false
	}
	hooks := c.aiCreatorHooks()
	return hooks.IsReady != nil && hooks.IsReady() && hooks.OpenCreator != nil
}

func (c *Controller) createPluginTooltip() string {
	if c.isAICreatorReady() {
		return theme.Tr("打开 AI 面板直接创建并安装插件", "Open AI panel to create and install a plugin")
	}
	return theme.Tr("复制完整提示词，粘贴给任意 AI 创建插件", "Copy full prompt to create a plugin with any AI")
}

// startCreatePluginFlow routes "Create Plugin" directly to Block's built-in AI
// panel when any AI backend (local Agent or API provider) is configured, or
// immediately copies the complete AI plugin prompt when AI is unconfigured.
func (c *Controller) startCreatePluginFlow(ctx *ui.Context, prefillIdea string) bool {
	return c.startCreatePluginFlowWithStamp(ctx, prefillIdea, &c.storePromptCopiedAt)
}

func (c *Controller) startCreatePluginFlowFromEmpty(ctx *ui.Context, prefillIdea string) bool {
	return c.startCreatePluginFlowWithStamp(ctx, prefillIdea, &c.storeEmptyPromptCopiedAt)
}

func (c *Controller) startCreatePluginFlowWithStamp(ctx *ui.Context, prefillIdea string, stamp *time.Time) bool {
	if c == nil {
		return false
	}
	c.closeStoreMenus()
	if c.isAICreatorReady() {
		c.aiCreatorHooks().OpenCreator(prefillIdea)
		return true
	}
	return c.copyAIPluginPromptTarget(ctx, prefillIdea, stamp)
}

func (c *Controller) openLocalImportEntry() {
	c.storeFilterOpen = false
	c.storeDevMenuOpen = false
	if c.sup == nil {
		return
	}
	canFile := c.sup.CanPickFile()
	canDir := c.sup.CanPickDirectory()
	if canFile && canDir {
		c.storeLocalImportOpen = true
		return
	}
	if canFile {
		c.pickLocalArchiveFile()
		return
	}
	if canDir {
		c.pickLocalPluginDirectory()
	}
}

func (c *Controller) pickLocalArchiveFile() {
	if c.sup == nil || !c.sup.CanPickFile() {
		return
	}
	c.sup.PickFile(
		theme.Tr("选择插件压缩包 (.zip / .tar.gz)", "Choose plugin archive (.zip / .tar.gz)"),
		[]string{"zip", "gz", "tgz"},
		func(chosen string) {
			if strings.TrimSpace(chosen) == "" {
				return
			}
			c.RequestManualInstall(chosen, c.clearPluginState)
		},
	)
}

func (c *Controller) pickLocalPluginDirectory() {
	if c.sup == nil || !c.sup.CanPickDirectory() {
		return
	}
	c.sup.PickDirectory(
		theme.Tr("选择本地插件目录", "Choose local plugin directory"),
		func(chosen string) {
			if strings.TrimSpace(chosen) == "" {
				return
			}
			c.RequestManualInstall(chosen, c.clearPluginState)
		},
	)
}

func (c *Controller) openDevErrorDialog(dp plugins.DevPlugin) {
	c.storeDevErrPlugin = dp
	c.storeDevErrCopiedAt = time.Time{}
	c.storeDevErrDialogOpen = true
}

func (c *Controller) recentFrontendErrorsForAI(pluginID string) string {
	if c == nil || c.sup == nil {
		return ""
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return ""
	}
	errs := c.sup.RecentWebViewErrors(pid)
	if len(errs) == 0 {
		return ""
	}
	return strings.Join(errs, "\n")
}

func (c *Controller) copyErrorReportForAI(
	ctx *ui.Context,
	pluginID, pluginName, headline, detail, extraFrontendErr string,
) bool {
	frontendErr := strings.TrimSpace(extraFrontendErr)
	if recent := c.recentFrontendErrorsForAI(pluginID); recent != "" {
		switch {
		case frontendErr == "":
			frontendErr = recent
		case !strings.Contains(frontendErr, recent):
			frontendErr = frontendErr + "\n" + recent
		}
	}
	report := plugins.FormatErrorForAI(plugins.AIErrorReportOptions{
		Locale:           c.localeString(),
		HostVersion:      c.hostVersionString(),
		PluginID:         pluginID,
		PluginName:       pluginName,
		Headline:         headline,
		ErrorDetail:      detail,
		ExtraFrontendErr: frontendErr,
	})
	title := theme.Tr("无法写入剪贴板，请手动复制报错信息", "Clipboard unavailable — copy the error report manually")
	return c.writeClipboardWithRetry(ctx, title, report)
}

func (c *Controller) handleStoreDroppedFiles(paths []string) {
	if c == nil || c.sup == nil || len(paths) == 0 || c.sup.StoreBusy() {
		return
	}
	for _, raw := range paths {
		cleaned := plugins.CleanManualSourceSpec(raw)
		if cleaned == "" {
			continue
		}
		info, err := os.Stat(cleaned)
		if err != nil {
			continue
		}
		lower := strings.ToLower(cleaned)
		if info.IsDir() ||
			strings.HasSuffix(lower, ".zip") ||
			strings.HasSuffix(lower, ".tar.gz") ||
			strings.HasSuffix(lower, ".tgz") {
			c.storeLocalImportOpen = false
			c.RequestManualInstall(cleaned, c.clearPluginState)
			return
		}
	}
	// Fallback: pass the first path through StageManualSource so the user sees a clear error.
	c.storeLocalImportOpen = false
	c.RequestManualInstall(paths[0], c.clearPluginState)
}

// renderStoreCreatePluginButton draws the restrained Ocean Paper "✦ Create Plugin"
// header button. Clicking opens Block's AI panel directly when any AI backend is
// configured, or copies the complete AI plugin prompt with brief "Copied" feedback.
func renderStoreCreatePluginButton(c *ui.Context, ctrl *Controller, hm storeHeaderMetrics) {
	vpW, _ := c.Size()
	narrow := vpW > 0 && vpW < 860
	locale := ctrl.localeString()
	enLabel := "Create Plugin"
	if narrow {
		enLabel = "Create"
	}
	idleLabel := theme.Tr("创建插件", enLabel)

	aiReady := ctrl.isAICreatorReady()
	copied := ctrl.isPromptCopiedActive(c, &ctrl.storePromptCopiedAt)

	if ctrl.storeCreateBtnLocale != locale || ctrl.storeCreateBtnNarrow != narrow {
		ctrl.storeCreateBtnLocale = locale
		ctrl.storeCreateBtnNarrow = narrow
		ctrl.storeCreateBtnMinW = 0
	}
	minW := ctrl.storeCreateBtnMinW
	if minW <= 0 {
		textW, _ := c.MeasureText(0, ui.Span{Text: idleLabel, Size: theme.FontBody, Weight: theme.WeightControl})
		minW = textW + theme.IconAction + theme.Space6 + theme.Space12*2
	}

	label := idleLabel
	style := bui.ButtonAccentOutline
	leading := icons.Sparkles
	if copied {
		label = theme.Tr("已复制", "Copied")
		style = bui.ButtonSuccess
		leading = icons.Check
	}
	a11yLabel := theme.Tr("创建插件：复制完整 AI 提示词", "Create Plugin: copy full AI prompt")
	if aiReady {
		a11yLabel = theme.Tr("创建插件", "Create plugin")
	}

	zeroShrink := float32(0)
	btn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
		ID:                 "app-store-create-plugin",
		InCapsule:          hm.inTitlebar,
		Label:              label,
		AccessibilityLabel: a11yLabel,
		Leading:            &leading,
		Style:              style,
		Height:             hm.height,
		Radius:             hm.buttonRadius(),
		MinWidth:           minW,
		PaddingX:           theme.Space12,
		Shrink:             &zeroShrink,
	})
	if !copied {
		if b := btn.Bounds(); b.W > ctrl.storeCreateBtnMinW {
			ctrl.storeCreateBtnMinW = b.W
		}
	}
	bui.Tooltip(c, btn, ctrl.createPluginTooltip())
	if btn.Clicked() {
		ctrl.startCreatePluginFlow(c, "")
	}
}

func renderStoreDropOverlay(c *ui.Context) {
	pal := theme.Ocean()
	drop := pal.SidebarDrop()
	ui.Column(c.Key("app-store-drop-overlay")).
		Absolute().Fill().PassThrough().
		Radius(theme.RadiusLG).
		Background(drop.ScrimBG).
		Border(theme.ImageSelectBorderWidth, drop.Border).
		Center().Padding(theme.Space24).Gap(theme.Space10).
		Transition(bui.ScrimFadeTransition()).
		Children(func() {
			ui.Box(c).Size(theme.SettingsRowHeight, theme.SettingsRowHeight).Shrink(0).Center().
				Radius(theme.RadiusLG).Background(drop.BadgeBG).Border(1, drop.BadgeBorder).Children(func() {
				icons.Draw(c, icons.Package, theme.FolderTileGlyph, pal.LitDuoIconColors(pal.Accent))
			})
			ui.Text(c, theme.Tr("松开以安装插件", "Drop to install plugin")).
				FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
				FontWeight(theme.WeightTitle).TextColor(drop.Text).TextAlign(ui.Center)
			ui.Text(c, theme.Tr("支持 .zip、.tar.gz 压缩包或本地插件目录", "Supports .zip, .tar.gz archives or local plugin folders")).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				TextColor(pal.TextSecondary).TextAlign(ui.Center)
		})
}

// renderStoreLocalImportDialog offers one-click local archive (.zip / .tar.gz)
// and folder pickers, plus drag-and-drop right onto the dialog.
func renderStoreLocalImportDialog(c *ui.Context, ctrl *Controller, installingID string) {
	if !ctrl.storeLocalImportOpen {
		return
	}
	pal := theme.Ocean()
	title := theme.Tr("从本地压缩包或目录安装", "Install from local archive or folder")
	busy := installingID != ""

	bui.Dialog(c, "app-store-local-import-dialog", title, &ctrl.storeLocalImportOpen, bui.ModalLayout{
		Width:    theme.ModalDefaultWidth,
		Centered: true,
		NoScroll: true,
	}, func() {
		body := bui.ModalBody(c, func() {
			bui.ModalTitle(c, title)
			ui.Text(c, theme.Tr(
				"选择或拖入 .zip / .tar.gz 压缩包或插件目录。",
				"Choose or drop a .zip / .tar.gz archive or plugin folder.",
			)).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).MinWidth(0)

			ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				if ctrl.sup != nil && ctrl.sup.CanPickFile() {
					arcIc := icons.FileArchive
					arcBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
						ID:       "app-store-pick-archive",
						Label:    theme.Tr("选择压缩包 (.zip / .tar.gz)", "Choose archive (.zip / .tar.gz)"),
						Leading:  &arcIc,
						Style:    bui.ButtonAccentOutline,
						Height:   theme.HeightLarge,
						Grow:     1,
						Disabled: busy,
					})
					if arcBtn.Clicked() && !busy {
						ctrl.storeLocalImportOpen = false
						ctrl.pickLocalArchiveFile()
					}
				}
				if ctrl.sup != nil && ctrl.sup.CanPickDirectory() {
					dirIc := icons.Folder
					dirBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
						ID:       "app-store-pick-folder",
						Label:    theme.Tr("选择插件目录", "Choose folder"),
						Leading:  &dirIc,
						Style:    bui.ButtonSecondary,
						Height:   theme.HeightLarge,
						Grow:     1,
						Disabled: busy,
					})
					if dirBtn.Clicked() && !busy {
						ctrl.storeLocalImportOpen = false
						ctrl.pickLocalPluginDirectory()
					}
				}
			})

			bui.ModalFooter(c, func() {
				cancelBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:    "app-store-local-import-cancel",
					Label: theme.Tr("取消", "Cancel"),
					Style: bui.ButtonModalCancel,
				})
				if cancelBtn.Clicked() {
					ctrl.storeLocalImportOpen = false
				}
			})
		})
		if dropped := body.DroppedFiles(); len(dropped) > 0 {
			ctrl.handleStoreDroppedFiles(dropped)
		}
	})
}

// renderStoreDevErrorDialog displays structured diagnostics when clicking a
// DevPluginInvalid entry, complete with a "Copy Error for AI" button.
func renderStoreDevErrorDialog(c *ui.Context, ctrl *Controller) {
	if !ctrl.storeDevErrDialogOpen {
		return
	}
	pal := theme.Ocean()
	dp := ctrl.storeDevErrPlugin
	name := strings.TrimSpace(dp.Name.Resolve(ctrl.localeString()))
	if name == "" {
		name = dp.Folder
	}
	detail := strings.TrimSpace(dp.Err)
	if detail == "" {
		detail = theme.Tr("插件配置无效，请检查 manifest.json。", "Invalid plugin manifest. Please inspect manifest.json.")
	}
	title := theme.Tr("本地插件配置有误", "Local plugin configuration error")

	copied := !ctrl.storeDevErrCopiedAt.IsZero() && !testing.Testing() &&
		c.Now().Sub(ctrl.storeDevErrCopiedAt) < storeErrCopiedHold
	if copied {
		c.After(storeErrCopiedHold - c.Now().Sub(ctrl.storeDevErrCopiedAt))
	}

	bui.Dialog(c, "app-store-dev-error-dialog", title, &ctrl.storeDevErrDialogOpen, bui.ModalLayout{
		Width:    theme.ModalDefaultWidth,
		Centered: true,
		NoScroll: true,
	}, func() {
		bui.ModalBody(c, func() {
			bui.ModalTitle(c, title)
			if name != "" {
				ui.Text(c, name).Font("monospace").FontSize(theme.FontSmall).
					FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).MinWidth(0)
			}

			ui.Column(c).FillWidth().MinWidth(0).
				Padding(theme.Space12).Radius(theme.RadiusMD).
				Background(pal.DangerSurface).Border(1, pal.Danger).Children(func() {
				bui.Scroll(c.Key("app-store-dev-err-scroll")).Column().
					FillWidth().MinWidth(0).MaxHeight(theme.StoreHeroHeight).Children(func() {
					ui.Text(c, detail).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.Danger).MinWidth(0)
				})
			})

			bui.ModalFooter(c, func() {
				if ctrl.sup != nil {
					openIc := icons.FolderReveal
					openBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
						ID:      "app-store-dev-err-open-folder",
						Label:   theme.Tr("打开开发文件夹", "Open folder"),
						Leading: &openIc,
						Style:   bui.ButtonModalCancel,
					})
					if openBtn.Clicked() {
						ctrl.storeDevErrDialogOpen = false
						ctrl.sup.OpenDevFolder()
					}
				}

				copyLbl := theme.Tr("复制报错给 AI", "Copy error for AI")
				copyIc := icons.Sparkles
				copyStyle := bui.ButtonPrimary
				if copied {
					copyLbl = theme.Tr("已复制", "Copied")
					copyIc = icons.Check
					copyStyle = bui.ButtonSuccess
				}
				copyBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:      "app-store-dev-err-copy-ai",
					Label:   copyLbl,
					Leading: &copyIc,
					Style:   copyStyle,
				})
				if copyBtn.Clicked() {
					pluginID := dp.ID
					if pluginID == "" {
						pluginID = dp.Folder
					}
					if ctrl.copyErrorReportForAI(c, pluginID, name, title, detail, ctrl.recentFrontendErrorsForAI(pluginID)) {
						ctrl.storeDevErrCopiedAt = c.Now()
						c.After(storeErrCopiedHold)
					}
				}

				closeBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:    "app-store-dev-err-close",
					Label: theme.Tr("关闭", "Close"),
					Style: bui.ButtonModalCancel,
				})
				if closeBtn.Clicked() {
					ctrl.storeDevErrDialogOpen = false
				}
			})
		})
	})
}

// renderStoreClipboardFallbackDialog only appears when writing to the OS
// clipboard fails even after the 50ms backoff retry.
func renderStoreClipboardFallbackDialog(c *ui.Context, ctrl *Controller) {
	if !ctrl.storeClipFallbackOpen {
		return
	}
	title := strings.TrimSpace(ctrl.storeClipFallbackTitle)
	if title == "" {
		title = theme.Tr("手动复制内容", "Copy manually")
	}
	readonlyText := ctrl.storeClipFallbackText

	bui.Dialog(c, "app-store-clipboard-fallback-dialog", title, &ctrl.storeClipFallbackOpen, bui.ModalLayout{
		Width:    theme.EmptyStateWidth,
		Centered: true,
		NoScroll: true,
	}, func() {
		bui.ModalBody(c, func() {
			bui.ModalTitle(c, title)
			bui.TextArea(c, &readonlyText, bui.TextAreaOptions{
				ID:     "app-store-clipboard-fallback-text",
				Label:  title,
				Height: theme.StoreHeroHeight,
			}).FillWidth().MinWidth(0)

			bui.ModalFooter(c, func() {
				copyIc := icons.Copy
				retryBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:      "app-store-clipboard-retry",
					Label:   theme.Tr("重试复制", "Retry copy"),
					Leading: &copyIc,
					Style:   bui.ButtonPrimary,
				})
				if retryBtn.Clicked() {
					svc := c.Services()
					svc.WriteClipboard(ctrl.storeClipFallbackText)
					if normalizeClipboardNewlines(svc.ReadClipboard()) == normalizeClipboardNewlines(ctrl.storeClipFallbackText) {
						ctrl.storeClipFallbackOpen = false
						ctrl.markPromptCopied(c, &ctrl.storePromptCopiedAt)
					}
				}
				closeBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:    "app-store-clipboard-close",
					Label: theme.Tr("关闭", "Close"),
					Style: bui.ButtonModalCancel,
				})
				if closeBtn.Clicked() {
					ctrl.storeClipFallbackOpen = false
				}
			})
		})
	})
}
