package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

const (
	maxLocalFileBytes      = 48 * 1024
	maxLocalLineScanBytes  = 4 * 1024 * 1024
	defaultShellTimeoutSec = 30
	maxShellTimeoutSec     = 120
	maxShellOutputBytes    = 32 * 1024
)

// PluginToolSpec describes one Block plugin MCP tool exposed to AI backends in plugin mode.
type PluginToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// PluginCardState holds live status for rendering a plugin result card in the AI stream.
type PluginCardState struct {
	ID              string
	DisplayName     string
	Summary         string
	Installed       bool
	Enabled         bool
	HasSettingsPage bool
}

// PluginToolBridge connects package ai to Block's plugin supervisor without creating an import cycle.
type PluginToolBridge interface {
	PluginToolSpecs() []PluginToolSpec
	CallPluginTool(name string, rawArgs json.RawMessage) (string, bool)
	PluginSystemPrompt(locale string, withLocalTools, directTools bool) string
	EnsureLocalMCPPromptContext(locale string) string
	OpenPluginSettings(pluginID string)
	PluginCardState(pluginID string) PluginCardState
}

var pluginMCPToolNames = []string{
	"get_plugin_guide",
	"list_installed_plugins",
	"run_plugin_command",
	"list_dev_plugins",
	"install_dev_plugin",
	"get_plugin_status",
	"reload_plugin",
	"open_plugin_settings",
}

// SetPluginBridge registers the host plugin bridge used by Plugin Workshop mode.
func (c *Controller) SetPluginBridge(bridge PluginToolBridge) {
	c.mu.Lock()
	c.pluginBridge = bridge
	c.mu.Unlock()
}

// IsChatReady reports whether AI is enabled and at least one backend—either an
// API provider or a local AI Agent—is configured and ready to use.
func (c *Controller) IsChatReady() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.providerCfg.Enabled {
		return false
	}
	return len(c.configuredBackendsLocked()) > 0
}

// OpenPluginCreator opens the AI panel in a fresh Plugin Workshop draft, optionally prefilled with an idea.
func (c *Controller) OpenPluginCreator(prefillIdea string) {
	draft := ""
	if idea := strings.TrimSpace(prefillIdea); idea != "" {
		draft = formatPluginIdeaDraft(idea)
	}
	c.openPluginCreatorWithDraft(draft)
}

func (c *Controller) openPluginCreatorWithDraft(rawDraft string) {
	c.mu.Lock()
	c.saveTabDraftLocked()
	delete(c.tabDrafts, 0)
	delete(c.runs, 0)
	c.currentID = 0
	c.draftPluginMode = true
	if !c.isBackendConfiguredLocked(c.backendsCfg.Selected) {
		if configured := c.configuredBackendsLocked(); len(configured) > 0 {
			c.backendsCfg.Selected = configured[0]
			if err := c.writeJSONFile("ai-backends.json", c.backendsCfg); err != nil {
				files.LogWarnf("ai: write ai-backends.json failed: %v", err)
			}
		}
	}
	c.scrollToBottom = false
	c.scrollToBottomForce = false
	c.draftText = rawDraft
	if rawDraft != "" {
		c.composerSelectEnd = true
	}
	c.draftRefs = nil
	c.draftSkills = nil
	c.draftAttachments = nil
	c.resetInlineAttachmentStateLocked()
	c.retryDraft = nil
	c.historyOpen = false
	c.deckOpen = false
	c.lightboxOpen = false
	c.pickIndex = 0
	c.pickerDismissed = false
	wasOpen := c.open
	if c.providerCfg.Enabled {
		c.open = true
		c.preferOpen = true
		c.openExplicit = true
	}
	onOpenChanged := c.onOpenChanged
	openNow := c.open
	c.composerEpoch++
	c.composerHandle.Focus()
	c.persistActiveDraftLocked()
	shouldRefresh := c.open && !c.mockResponder
	c.mu.Unlock()
	if !wasOpen && openNow && onOpenChanged != nil {
		onOpenChanged(true)
	}
	if shouldRefresh {
		c.refreshPanelModelsAsync(false)
	}
	c.requestRedraw()
}

func (c *Controller) triggerCreatePluginFromPicker(token string) string {
	c.mu.RLock()
	draft := c.draftText
	c.mu.RUnlock()
	rest := strings.TrimSpace(strings.TrimSuffix(draft, token))
	c.openPluginCreatorWithDraft(rest)
	return rest
}

func formatPluginIdeaDraft(idea string) string {
	return fmt.Sprintf(theme.Tr("做一个「%s」插件", `Build a "%s" plugin`), strings.TrimSpace(idea))
}

func (c *Controller) prefillPluginIdea(idea string) {
	idea = strings.TrimSpace(idea)
	if idea == "" {
		return
	}
	c.mu.Lock()
	c.draftText = formatPluginIdeaDraft(idea)
	c.composerSelectEnd = true
	c.pickerDismissed = false
	c.pickIndex = 0
	c.composerEpoch++
	c.composerHandle.Focus()
	c.saveTabDraftLocked()
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) isCurrentPluginModeLocked() bool {
	if conv := c.findConvLocked(c.currentID); conv != nil {
		return conv.Mode == model.ConvModePlugin
	}
	return c.draftPluginMode
}

func pluginLocale() string {
	if theme.IsEn() {
		return "en"
	}
	return "zh"
}

func isKnownPluginToolName(name string) bool {
	for _, n := range pluginMCPToolNames {
		if name == n {
			return true
		}
	}
	return false
}

func isPluginToolForBridge(name string, bridge PluginToolBridge) bool {
	if isKnownPluginToolName(name) {
		return true
	}
	if bridge == nil {
		return false
	}
	for _, spec := range bridge.PluginToolSpecs() {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func localUnsandboxedToolDefinitions() []any {
	fn := func(name, desc string, params map[string]any) map[string]any {
		return map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": desc,
				"parameters":  params,
			},
		}
	}
	return []any{
		fn("readLocalFile", "无沙箱读取本机任意路径的文本文件（支持 ~ 展开）。大文件可用 startLine（从 1 开始）和 lineCount 分段读取，单次最多返回约 48KB。", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":      map[string]any{"type": "string", "description": "本机文件路径（支持绝对路径或 ~ 开头路径）"},
				"startLine": map[string]any{"type": "integer", "description": "起始行号（从 1 开始），省略时从第 1 行开始"},
				"lineCount": map[string]any{"type": "integer", "description": "最多读取的行数，省略时尽可能多读（受 48KB 上限约束）"},
			},
			"required": []string{"path"},
		}),
		fn("runShell", "无沙箱执行本机 Shell 命令（macOS/Linux 使用 zsh/sh，Windows 使用 PowerShell），默认 30 秒超时（上限 120 秒），返回 exitCode、合并输出（最多 32KB）与 timedOut。", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":    map[string]any{"type": "string", "description": "要执行的命令内容"},
				"workDir":    map[string]any{"type": "string", "description": "可选工作目录（支持 ~ 展开）"},
				"timeoutSec": map[string]any{"type": "integer", "description": "超时秒数（默认 30，最大 120）"},
			},
			"required": []string{"command"},
		}),
	}
}

func executeReadLocalFile(ctx context.Context, args map[string]any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rawPath, _ := args["path"].(string)
	path := expandHomePath(rawPath)
	if path == "" {
		return "", errors.New(theme.Tr("请提供要读取的文件路径", "File path is required"))
	}
	startLine, _, err := parseOptionalPositiveInt(args, "startLine")
	if err != nil {
		return "", errors.New(theme.Tr("startLine 必须是正整数", "startLine must be a positive integer"))
	}
	if startLine <= 0 {
		startLine = 1
	}
	lineCount, _, err := parseOptionalPositiveInt(args, "lineCount")
	if err != nil {
		return "", errors.New(theme.Tr("lineCount 必须是正整数", "lineCount must be a positive integer"))
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New(theme.Tr("目标路径是目录，请用 runShell 列出目录内容", "Path is a directory; list it with runShell instead"))
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 64*1024)
	var out strings.Builder
	var scannedBytes int64
	totalLines := 0
	endLine := startLine - 1
	collectedLines := 0
	hasMore := false
	truncated := false
	stopCollecting := false
	canCountAll := info.Size() <= maxLocalLineScanBytes

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			scannedBytes += int64(len(line))
			totalLines++
			if !stopCollecting && totalLines >= startLine {
				if strings.IndexByte(line, 0) >= 0 {
					return "", errors.New(theme.Tr("文件包含二进制内容，无法按文本读取", "File appears to be binary and cannot be read as text"))
				}
				if lineCount > 0 && collectedLines >= lineCount {
					hasMore = true
					stopCollecting = true
				} else if out.Len()+len(line) > maxLocalFileBytes {
					if out.Len() == 0 {
						clipped := truncateUTF8Bytes(line, maxLocalFileBytes)
						out.WriteString(clipped)
						endLine = totalLines
						collectedLines++
					}
					hasMore = true
					truncated = true
					stopCollecting = true
				} else {
					out.WriteString(line)
					endLine = totalLines
					collectedLines++
				}
			} else if stopCollecting && !canCountAll {
				hasMore = true
				break
			}
			if stopCollecting && scannedBytes > maxLocalLineScanBytes {
				hasMore = true
				break
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", readErr
		}
	}

	content := out.String()
	if !utf8.ValidString(content) {
		return "", errors.New(theme.Tr("文件不是有效的 UTF-8 文本", "File is not valid UTF-8 text"))
	}
	if endLine < startLine {
		endLine = totalLines
	}
	res := map[string]any{
		"path":       path,
		"content":    content,
		"startLine":  startLine,
		"endLine":    endLine,
		"totalLines": totalLines,
		"hasMore":    hasMore,
	}
	if truncated {
		res["truncated"] = true
	}
	return marshalJSON(res), nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type limitedShellBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedShellBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remain := b.limit - b.buf.Len()
	if remain <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remain {
		_, _ = b.buf.Write(p[:remain])
		b.truncated = true
		return len(p), nil
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

func (b *limitedShellBuffer) String() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw := b.buf.Bytes()
	if !utf8.Valid(raw) {
		raw = bytes.ToValidUTF8(raw, []byte("\uFFFD"))
	}
	return string(raw), b.truncated
}

func executeRunShell(ctx context.Context, args map[string]any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		return "", errors.New(theme.Tr("请提供要执行的命令", "Command is required"))
	}
	timeoutSec, hasTimeout, err := parseOptionalPositiveInt(args, "timeoutSec")
	if err != nil {
		return "", errors.New(theme.Tr("timeoutSec 必须是正整数", "timeoutSec must be a positive integer"))
	}
	if !hasTimeout || timeoutSec <= 0 {
		timeoutSec = defaultShellTimeoutSec
	}
	if timeoutSec > maxShellTimeoutSec {
		timeoutSec = maxShellTimeoutSec
	}

	workDir := ""
	if rawDir, _ := args["workDir"].(string); strings.TrimSpace(rawDir) != "" {
		workDir = expandHomePath(rawDir)
		info, statErr := os.Stat(workDir)
		if statErr != nil || !info.IsDir() {
			return "", errors.New(theme.Tr("workDir 不存在或不是目录", "workDir does not exist or is not a directory"))
		}
	} else if home, homeErr := os.UserHomeDir(); homeErr == nil && home != "" {
		workDir = home
	}

	cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cmdCtx, "powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	} else {
		shellBin := "/bin/sh"
		shellFlag := "-c"
		if _, statErr := os.Stat("/bin/zsh"); statErr == nil {
			shellBin = "/bin/zsh"
			shellFlag = "-lc"
		}
		cmd = exec.CommandContext(cmdCtx, shellBin, shellFlag, command)
	}
	cmd.Env = append(envWithout(os.Environ(), "PATH"), "PATH="+enrichedPATH())
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.WaitDelay = 2 * time.Second
	hideCLIConsole(cmd)

	outBuf := &limitedShellBuffer{limit: maxShellOutputBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf

	runErr := cmd.Run()
	output, truncated := outBuf.String()
	timedOut := errors.Is(cmdCtx.Err(), context.DeadlineExceeded)
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if timedOut {
			exitCode = -1
		} else {
			return "", runErr
		}
	}
	res := map[string]any{
		"exitCode": exitCode,
		"output":   output,
		"timedOut": timedOut,
	}
	if truncated {
		res["truncated"] = true
	}
	return marshalJSON(res), nil
}

func parsePluginInstallCard(rawJSON string, bridge PluginToolBridge) *model.PluginInstallCard {
	var payload struct {
		OK              bool   `json:"ok"`
		ID              string `json:"id"`
		DisplayName     string `json:"display_name"`
		Summary         string `json:"summary"`
		Installed       bool   `json:"installed"`
		ApprovalStatus  string `json:"approval_status"`
		NeedsConfirm    bool   `json:"needs_permission_confirmation"`
		HasSettingsPage bool   `json:"has_settings_page"`
	}
	if json.Unmarshal([]byte(rawJSON), &payload) != nil || !payload.OK {
		return nil
	}
	pluginID := strings.TrimSpace(payload.ID)
	if pluginID == "" {
		return nil
	}
	card := &model.PluginInstallCard{
		PluginID:        pluginID,
		DisplayName:     strings.TrimSpace(payload.DisplayName),
		Summary:         strings.TrimSpace(payload.Summary),
		Installed:       payload.Installed,
		AwaitingConfirm: payload.NeedsConfirm || payload.ApprovalStatus == "awaiting_user_confirmation",
		HasSettingsPage: payload.HasSettingsPage,
	}
	if bridge != nil {
		st := bridge.PluginCardState(pluginID)
		if card.DisplayName == "" && strings.TrimSpace(st.DisplayName) != "" {
			card.DisplayName = strings.TrimSpace(st.DisplayName)
		}
		if card.Summary == "" && strings.TrimSpace(st.Summary) != "" {
			card.Summary = strings.TrimSpace(st.Summary)
		}
		if !card.HasSettingsPage && st.HasSettingsPage {
			card.HasSettingsPage = st.HasSettingsPage
		}
		if st.Installed && !card.Installed {
			card.Installed = true
			card.AwaitingConfirm = false
		}
	}
	if card.DisplayName == "" {
		card.DisplayName = pluginID
	}
	return card
}

func (c *Controller) renderPluginEmptyState(cUI *ui.Context, pal theme.Palette, fullscreen bool, minH float32) {
	c.mu.RLock()
	centered := c.emptyCentered
	c.mu.RUnlock()

	col := ui.Column(cUI.Key("ai-plugin-empty-state")).FillWidth().AlignItems(ui.Center)
	if centered {
		col.Justify(ui.End).Padding(theme.Space16, theme.Space16, theme.Space24, theme.Space16)
	} else {
		col.Center().Padding(theme.Space24, theme.Space16)
	}
	if minH > 0 {
		col.MinHeight(minH)
	}
	bui.Probe(col, "ai-plugin-empty-state")

	ideas := []string{
		theme.Tr("暖色护眼主题皮肤", "Warm eye-care theme"),
		theme.Tr("状态栏实时字数统计", "Live word count in status bar"),
		theme.Tr("编辑区淡网格背景", "Subtle grid editor background"),
	}

	colWidth := theme.EmptyActionWidth
	if fullscreen {
		colWidth = theme.EmptyStateWidth
	}
	glassShell := theme.GlassShellEnabled()

	col.Children(func() {
		ui.Column(cUI).FillWidth().MaxWidth(colWidth).AlignItems(ui.Center).Gap(theme.Space10).Children(func() {
			ui.Box(cUI).
				Size(theme.SettingsRowHeight, theme.SettingsRowHeight).
				Radius(theme.RadiusXL).
				Background(pal.Shell).
				Border(1, pal.Hairline).
				Center().
				Children(func() {
					icons.Draw(cUI, icons.Sparkles, theme.StoreIconGlyphSize, pal.DuoIconColors(pal.Accent))
				})

			ui.Text(cUI, theme.Tr("创建插件", "Create plugin")).
				FontSize(theme.FontHeading).
				FixedLineHeight(theme.LineHeading).
				FontWeight(theme.WeightTitle).
				TextColor(pal.Text).
				TextAlign(ui.Center)

			ui.Column(cUI).FillWidth().MaxWidth(theme.EmptyActionWidth).Gap(theme.Space6).Margin(theme.Space8, 0, 0, 0).Children(func() {
				for idx, idea := range ideas {
					ideaText := idea
					btnID := fmt.Sprintf("ai-plugin-idea-%d", idx)
					btn := ui.ButtonBase(cUI.Key(btnID)).
						FillWidth().
						MinHeight(theme.HeightControl).
						Padding(theme.Space6, theme.Space12).
						Gap(theme.Space8).
						AlignItems(ui.Center).
						Justify(ui.SpaceBetween).
						Radius(theme.RadiusMD).
						Cursor(ui.CursorPointer).
						Label(ideaText)
					hovered := btn.Hovered()
					pressed := btn.Pressed()
					if glassShell {
						bui.GlassControlSurface(btn, hovered, pressed, false)
					} else {
						bg := pal.Paper
						if pressed {
							bg = pal.Selected
						} else if hovered {
							bg = pal.Hover
						}
						bui.AnimateSurfaceColors(btn, bg, pal.Hairline, true)
					}
					bui.TactileCard(btn, hovered, pressed, false, false)
					bui.Probe(btn, btnID)
					btn.Children(func() {
						iconTint := pal.TextSecondary
						if hovered || pressed {
							iconTint = pal.Accent
						}
						icons.DrawAnimated(cUI, icons.Sparkles, theme.IconMicro, pal.DuoIconColors(iconTint), hovered || pressed).Shrink(0)
						bui.FadeText(cUI, ideaText).
							FontSize(theme.FontBody).
							FixedLineHeight(theme.LineBody).
							TextColor(pal.Text).
							Grow(1).
							MinWidth(0)
						icons.DrawAnimated(cUI, icons.ArrowRight, theme.IconMicro, pal.HoverIconColors(hovered || pressed), hovered || pressed).Shrink(0)
					})
					if btn.Clicked() {
						c.prefillPluginIdea(ideaText)
					}
				}
			})
		})
	})
}
