package ai

import (
	"fmt"
	"math"
	"strings"
	"time"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

type streamChromeKey struct{}
type codeBlockCopiedKey struct{}
type composerRimCacheKey struct{}

type thinkTimingEntry struct {
	active   bool
	lastTick time.Time
	duration time.Duration
}

type streamChromeState struct {
	thinkTiming        map[string]*thinkTimingEntry
	codeTheme          *codeed.Theme
	codeThemeDark      bool
	codeThemeSkinID    string
	codeThemeSet       bool
	lastReplyRevealing bool
}

type composerRimCache struct {
	panelWidth float32
	rect       ui.Rect
	rad        float32
	path       *ui.Path
}

func ensureStreamChrome(panel ui.Element) *streamChromeState {
	return ui.Local(panel, streamChromeKey{}, func() streamChromeState {
		return streamChromeState{
			thinkTiming: make(map[string]*thinkTimingEntry),
		}
	})
}

func aiMarkdownReveal() *markdown.Reveal {
	return &markdown.Reveal{
		Unit:    markdown.ByWord,
		CatchUp: 95 * time.Millisecond,
		Fade:    135 * time.Millisecond,
	}
}

func aiResolvedCodeFont() string {
	return theme.ResolvedCodeFont()
}

func aiCodeEditorTheme(pal theme.Palette, chrome *streamChromeState) *codeed.Theme {
	skinID := ""
	if skin := theme.ActiveSkin(); skin != nil {
		skinID = skin.ID
	}
	if chrome != nil && chrome.codeThemeSet && chrome.codeThemeDark == pal.Dark && chrome.codeThemeSkinID == skinID && chrome.codeTheme != nil {
		return chrome.codeTheme
	}
	ct := &codeed.Theme{
		Background:        pal.CodeBlockBG,
		Text:              pal.Text,
		LineNumber:        pal.GutterText,
		ActiveLineNumber:  pal.Text,
		ActiveLine:        pal.CodeLine,
		Selection:         pal.SelectionBG,
		InactiveSelection: pal.SelectionBG.Alpha(0.55),
		Cursor:            pal.Accent,
		Match:             pal.FindMatch,
		CurrentMatch:      pal.FindActive,
		IndentGuide:       pal.Hairline,
		ActiveIndentGuide: pal.BtnBorder,
		WrapGuide:         pal.Hairline,
		Error:             pal.Danger,
		Warning:           pal.Warning,
		Info:              pal.Accent,
		Added:             pal.Success,
		Deleted:           pal.Danger,
		Modified:          pal.Accent,
	}
	set := func(c ui.Color, kinds ...codeed.TokenKind) {
		for _, k := range kinds {
			ct.Tokens[k].Color = c
		}
	}
	set(pal.SyntaxKeyword, codeed.TokenKeyword, codeed.TokenOperator)
	set(pal.SyntaxType, codeed.TokenType)
	set(pal.SyntaxFunction, codeed.TokenFunction, codeed.TokenMeta)
	set(pal.SyntaxKey, codeed.TokenProperty, codeed.TokenAttribute, codeed.TokenHeading)
	set(pal.SyntaxLiteral, codeed.TokenConstant)
	set(pal.SyntaxNumber, codeed.TokenNumber)
	set(pal.SyntaxString, codeed.TokenString, codeed.TokenEscape, codeed.TokenRegexp, codeed.TokenLink, codeed.TokenCode)
	set(pal.SyntaxTag, codeed.TokenTag)
	set(pal.SyntaxComment, codeed.TokenComment)
	set(pal.DiffAddFG, codeed.TokenInserted)
	set(pal.DiffDelFG, codeed.TokenDeleted)
	set(pal.Danger, codeed.TokenInvalid)
	ct.Tokens[codeed.TokenComment].Italic = false
	ct.Tokens[codeed.TokenHeading].Bold = true
	ct.Tokens[codeed.TokenStrong].Bold = true
	ct.Tokens[codeed.TokenEmphasis].Italic = true
	if chrome != nil {
		chrome.codeTheme = ct
		chrome.codeThemeDark = pal.Dark
		chrome.codeThemeSkinID = skinID
		chrome.codeThemeSet = true
	}
	return ct
}

func aiMarkdownTheme(pal theme.Palette, m chatMetrics, chrome *streamChromeState) *markdown.Theme {
	return &markdown.Theme{
		FontSize:       m.font,
		CodeFont:       aiResolvedCodeFont(),
		LineHeight:     m.lineHeight(),
		CodeLineHeight: 1.55,
		Text:           pal.Text,
		Muted:          pal.TextSecondary,
		Link:           pal.Accent,
		Strong:         pal.Text,
		StrongWeight:   theme.WeightTitle,
		Code:           pal.Text,
		CodeBackground: pal.InlineCodeBG,
		CodeSize:       0.88,
		BlockSpacing:   0.95,
		ItemSpacing:    0.35,
		ListIndent:     1.45,
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.30, Weight: theme.WeightTitle, Color: pal.Text, Top: 1.25, Bottom: 0.45, Rule: false},
			{Size: 1.16, Weight: theme.WeightTitle, Color: pal.Text, Top: 1.15, Bottom: 0.40, Rule: false},
			{Size: 1.05, Weight: theme.WeightTitle, Color: pal.Text, Top: 1.05, Bottom: 0.35, Rule: false},
			{Size: 1.00, Weight: theme.WeightTitle, Color: pal.Text, Top: 0.95, Bottom: 0.30, Rule: false},
			{Size: 0.96, Weight: theme.WeightTitle, Color: pal.Text, Top: 0.95, Bottom: 0.30, Rule: false},
			{Size: 0.92, Weight: theme.WeightTitle, Color: pal.TextSecondary, Top: 0.95, Bottom: 0.30, Rule: false},
		},
		QuoteBar:            pal.QuoteBar,
		QuoteBarWidth:       2,
		QuoteText:           pal.TextSecondary,
		Rule:                pal.Hairline,
		CodeBlockBackground: pal.CodeBlockBG,
		CodeBlockBorder:     pal.Hairline,
		CodeBlockRadius:     theme.RadiusLG,
		CodeBlockPadding:    0.85,
		CodeColors:          aiCodeEditorTheme(pal, chrome),
		TableBorder:         pal.Hairline.Alpha(0.5),
		TableHeader:         pal.Text.Alpha(0), // the zero color would fall back to mygo's gray
		TableCellPadding:    [2]float32{0.7, 0.5},
	}
}

func (c *Controller) renderAICodeBlock(cUI *ui.Context, b *markdown.CodeBlockView) {
	if c.renderDeepUICodeBlock(cUI, b) {
		return
	}
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	cardKey := fmt.Sprintf("ai-code-%d", b.Index)
	card := ui.Column(cUI.Key(cardKey)).FillWidth().
		Background(pal.CodeBlockBG).
		Clip()
	if glassShell {
		card.Radius(theme.RadiusMenuG).Border(0.5, pal.Glass(false).SettingsCardBorder)
	} else {
		card.Border(1, pal.Hairline).Radius(theme.RadiusLG)
	}
	card.Role(ui.RoleGroup)

	copiedUntilPtr := ui.Local(card, codeBlockCopiedKey{}, func() time.Time {
		return time.Time{}
	})
	now := cUI.Now()
	copied := !copiedUntilPtr.IsZero() && now.Before(*copiedUntilPtr)

	lang := strings.TrimSpace(b.Language)
	if lang == "" {
		lang = "code"
	}

	card.Children(func() {
		head := ui.Row(cUI).FillWidth().Height(theme.HeightCompact).
			Padding(0, theme.Space8, 0, theme.Space12).Gap(theme.Space6).
			AlignItems(ui.Center)
		if !glassShell {
			head.BorderWidth(0, 0, 1, 0).BorderColor(pal.Hairline)
		}
		head.Children(func() {
			icons.Draw(cUI, icons.TbCode, theme.IconInline, pal.DuoIconColors(pal.TextSecondary))
			bui.FadeText(cUI, lang).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
				TextColor(pal.TextSecondary).Grow(1).MinWidth(0)

			copyLabel := theme.Tr("复制", "Copy")
			copyIcon := icons.Copy
			copyFG := pal.TextSecondary
			if copied {
				copyLabel = theme.Tr("已复制", "Copied")
				copyIcon = icons.Check
				copyFG = pal.Accent
			}
			copyBtn := ui.ButtonBase(cUI.Key("ai-code-copy-"+cardKey)).
				Height(theme.HeightMicro).Padding(0, theme.Space6).Gap(theme.Space4).
				AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).
				Label(copyLabel)
			hovered := copyBtn.Hovered()
			pressed := copyBtn.Pressed()
			bg := ui.Transparent
			if pressed {
				bg = pal.Selected
			} else if hovered {
				bg = pal.Hover
			}
			bui.AnimateSurfaceColors(copyBtn, bg, ui.Transparent, true)
			copyBtn.Children(func() {
				icons.Draw(cUI, copyIcon, theme.IconMicro, pal.DuoIconColors(copyFG))
				ui.Text(cUI, copyLabel).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
					TextColor(copyFG).SingleLine()
			})
			if copyBtn.Clicked() {
				c.mu.Lock()
				c.cancelPendingClipboardLocked()
				c.mu.Unlock()
				cUI.WriteClipboard(b.Code())
				*copiedUntilPtr = now.Add(1200 * time.Millisecond)
				cUI.After(1200 * time.Millisecond)
			}
		})

		ui.Box(cUI).FillWidth().Padding(theme.Space4, 0, 0, 0).Children(func() {
			b.Body(cUI)
		})
	})
}

func drawScrollEdgeMasks(wrap ui.Element, scrollState *ui.ScrollState, pal theme.Palette) {
	wrap.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 || scrollState == nil {
			return
		}
		y := scrollState.Y
		maxY := scrollState.MaxY
		if maxY <= 0 {
			return
		}
		const edgeH float32 = 24
		h := min(edgeH, r.H*0.5)
		if h <= 0 {
			return
		}
		if y > 2 {
			alpha := min((y-2)/edgeH, 1)
			topRect := ui.Rect{X: r.X, Y: r.Y, W: r.W, H: h}
			p.FillGradient(topRect, ui.LinearGradient{
				Angle: 180,
				From:  pal.Paper.Alpha(alpha),
				To:    pal.Paper.Alpha(0),
			}, 0)
		}
		rem := maxY - y
		if rem > 2 {
			alpha := min((rem-2)/edgeH, 1)
			botRect := ui.Rect{X: r.X, Y: r.Y + r.H - h, W: r.W, H: h}
			p.FillGradient(botRect, ui.LinearGradient{
				Angle: 180,
				From:  pal.Paper.Alpha(0),
				To:    pal.Paper.Alpha(alpha),
			}, 0)
		}
	})
}

func roundRectStrokePath(x, y, w, h, rad float32) *ui.Path {
	p := &ui.Path{}
	if w <= 0 || h <= 0 {
		return p
	}
	r := min(max(rad, 0), min(w, h)*0.5)
	p.MoveTo(x+r, y)
	p.LineTo(x+w-r, y)
	if r > 0 {
		const k float32 = 0.55228475
		c := r * k
		p.CubeTo(x+w-r+c, y, x+w, y+r-c, x+w, y+r)
		p.LineTo(x+w, y+h-r)
		p.CubeTo(x+w, y+h-r+c, x+w-r+c, y+h, x+w-r, y+h)
		p.LineTo(x+r, y+h)
		p.CubeTo(x+r-c, y+h, x, y+h-r+c, x, y+h-r)
		p.LineTo(x, y+r)
		p.CubeTo(x, y+r-c, x+r-c, y, x+r, y)
	} else {
		p.LineTo(x+w, y)
		p.LineTo(x+w, y+h)
		p.LineTo(x, y+h)
	}
	p.Close()
	return p
}

func applyComposerStreamingRim(cUI *ui.Context, shell ui.Element, pal theme.Palette, streaming bool, panelWidth float32, glass bool) {
	target := float32(0)
	if streaming {
		target = 1
	}
	alpha := shell.AnimateTo("ai-composer-rim", target, ui.Animation{
		Duration:  220 * time.Millisecond,
		NonMotion: true,
	})
	if alpha <= 0.005 {
		return
	}
	cache := ui.Local(shell, composerRimCacheKey{}, func() composerRimCache {
		return composerRimCache{}
	})
	ais := pal.AISurface()
	baseBorder := ais.ComposerBorder
	secondaryHue := pal.SyntaxType
	composerRadius := theme.RadiusXL
	if glass {
		composerRadius = theme.RadiusSlab
	}

	gradient := func(now time.Time) ui.ConicGradient {
		const periodMs int64 = 2800
		phase := float32(now.UnixMilli()%periodMs) / float32(periodMs)
		angle := phase * 360
		return ui.ConicGradient{
			Angle: angle,
			Oklab: true,
			Stops: []ui.GradientStop{
				{Color: baseBorder.Alpha(0), At: 0.00},
				{Color: pal.Accent.Alpha(0.32 * alpha), At: 0.14},
				{Color: pal.Accent.Alpha(0.88 * alpha), At: 0.28},
				{Color: secondaryHue.Alpha(0.72 * alpha), At: 0.40},
				{Color: baseBorder.Alpha(0), At: 0.56},
				{Color: baseBorder.Alpha(0), At: 1.00},
			},
		}
	}
	// Rebuilding the full path mask at each width crowds the glyph atlas.
	// During layout changes draw the same ring as a native rounded border.
	// Return to paint-only animation as soon as the width is stable.
	changing := cache.panelWidth > 0 && cache.panelWidth != panelWidth
	cache.panelWidth = panelWidth
	if changing {
		inset := float32(0)
		if glass {
			inset = -theme.GlassBorderWidth
		}
		rim := ui.Box(cUI.Key("ai-composer-live-rim")).Absolute().IgnoreInput(true).
			Left(inset).Top(inset).Right(inset).Bottom(inset).Radius(composerRadius)
		if cUI.Preferences().ReduceMotion {
			rim.Border(1, pal.Accent.Alpha(0.65*alpha))
		} else {
			rim.Border(1.25, ui.Transparent).BorderConicGradient(gradient(cUI.Now()))
		}
		cUI.AnimationFrame()
		return
	}
	shell.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 2 || r.H <= 2 {
			return
		}
		const inset float32 = 0.5
		rad := max(composerRadius-inset, 0)
		if cache.path == nil || cache.rect != r || cache.rad != rad {
			cache.rect = r
			cache.rad = rad
			cache.path = roundRectStrokePath(r.X+inset, r.Y+inset, r.W-inset*2, r.H-inset*2, rad)
		}
		if p.Preferences().ReduceMotion {
			p.StrokePath(cache.path, 1, pal.Accent.Alpha(0.65*alpha))
			return
		}
		p.StrokePathConicGradient(cache.path, 1.25, gradient(p.Now()))
		p.AnimationFrame()
	})
}

func updateThinkTiming(chrome *streamChromeState, turnKey string, now time.Time, activelyThinking bool) int {
	if chrome == nil {
		return 0
	}
	entry := chrome.thinkTiming[turnKey]
	if entry == nil {
		entry = &thinkTimingEntry{}
		chrome.thinkTiming[turnKey] = entry
	}
	if activelyThinking {
		if !entry.active {
			entry.active = true
			entry.lastTick = now
		} else {
			if d := now.Sub(entry.lastTick); d > 0 && d < 30*time.Second {
				entry.duration += d
			}
			entry.lastTick = now
		}
	} else if entry.active {
		if d := now.Sub(entry.lastTick); d > 0 && d < 30*time.Second {
			entry.duration += d
		}
		entry.active = false
	}
	if entry.duration <= 0 {
		return 0
	}
	secs := int(math.Round(entry.duration.Seconds()))
	if secs == 0 && entry.duration >= 300*time.Millisecond {
		secs = 1
	}
	return secs
}

type processToolTag struct {
	Title  string
	Detail string
}

func formatProcessHeadline(steps []model.ProcessStep, outcome string, thinkSecs int, wantTags bool) (headline string, toolTags []processToolTag) {
	thinkCount := 0
	toolCount := 0
	for _, st := range steps {
		if st.Kind == model.ToolKindThink {
			thinkCount++
			continue
		}
		toolCount++
		if !wantTags || len(toolTags) >= 4 {
			continue
		}
		title := strings.TrimSpace(st.Title)
		detail := ""
		if title == "" {
			detail = plainInline(st.Detail, nil, false)
		}
		if title != "" || detail != "" {
			toolTags = append(toolTags, processToolTag{
				Title:  title,
				Detail: detail,
			})
		}
	}

	toolSuffix := ""
	if toolCount > 0 {
		if !theme.IsEn() {
			toolSuffix = fmt.Sprintf("%d 次工具", toolCount)
		} else if toolCount == 1 {
			toolSuffix = "1 tool"
		} else {
			toolSuffix = fmt.Sprintf("%d tools", toolCount)
		}
	}
	appendTools := func(base string) string {
		if toolSuffix == "" {
			return base
		}
		return base + " · " + toolSuffix
	}

	if outcome == "failed" {
		return appendTools(theme.Tr("执行失败", "Execution failed")), toolTags
	}
	if outcome == "stopped" {
		return appendTools(theme.Tr("已停止", "Stopped")), toolTags
	}

	switch {
	case thinkCount > 0 && thinkSecs > 0:
		headline = appendTools(fmt.Sprintf(theme.Tr("思考了 %d 秒", "Thought for %ds"), thinkSecs))
	case thinkCount > 0:
		headline = appendTools(theme.Tr("已思考", "Thought"))
	case toolCount > 0:
		if !theme.IsEn() {
			headline = fmt.Sprintf("%d 次工具调用", toolCount)
		} else if toolCount == 1 {
			headline = "1 tool call"
		} else {
			headline = fmt.Sprintf("%d tool calls", toolCount)
		}
	default:
		if !theme.IsEn() {
			headline = fmt.Sprintf("%d 步执行完成", len(steps))
		} else if len(steps) == 1 {
			headline = "1 step completed"
		} else {
			headline = fmt.Sprintf("%d steps completed", len(steps))
		}
	}
	return headline, toolTags
}

func recentThinkPreviewLines(raw string) []string {
	end := len(raw)
	for end > 0 && (raw[end-1] == ' ' || raw[end-1] == '\t' || raw[end-1] == '\n' || raw[end-1] == '\r') {
		end--
	}
	if end == 0 {
		return nil
	}
	var out [2]string
	found := 0
	for end > 0 && found < 2 {
		nl := strings.LastIndexByte(raw[:end], '\n')
		line := strings.TrimSpace(raw[nl+1 : end])
		if line != "" {
			out[found] = line
			found++
		}
		if nl < 0 {
			break
		}
		end = nl
	}
	if found == 0 {
		return nil
	}
	if found == 1 {
		return []string{out[0]}
	}
	return []string{out[1], out[0]}
}

func renderThinkingLive(cUI *ui.Context, pal theme.Palette, turnKey string, preview string, thinkSecs int) {
	renderThinkingLiveInner(cUI, pal, turnKey, preview, thinkSecs, false)
}

func renderThinkingLiveInner(cUI *ui.Context, pal theme.Palette, turnKey string, preview string, thinkSecs int, inRail bool) {
	slot := ui.Column(cUI.Key("ai-process-live-" + turnKey)).FillWidth().Gap(theme.Space2)
	bui.Probe(slot, "ai-process-live")
	slot.Children(func() {
		hdr := ui.Row(cUI.Key("ai-process-live-think-hdr-" + turnKey)).FillWidth().Height(theme.HeightCompact).
			Gap(theme.Space8).AlignItems(ui.Center)
		if inRail {
			hdr.PaddingX(theme.Space6)
		} else {
			hdr.PaddingX(0)
		}
		hdr.Children(func() {
			bui.ThinkOrbitLoader(cUI, theme.IconInline, pal.TextSecondary)
			bui.ShimmerText(cUI, theme.Tr("正在思考…", "Thinking…"), theme.FontBody, theme.WeightControl, pal.TextSecondary, pal.Text)
			if thinkSecs > 0 {
				ui.Text(cUI, fmt.Sprintf("%ds", thinkSecs)).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.Placeholder).SingleLine().Shrink(0)
			}
		})
		if lines := recentThinkPreviewLines(preview); len(lines) > 0 {
			prevBox := ui.Column(cUI.Key("ai-process-live-think-preview-" + turnKey)).
				AlignSelf(ui.Stretch).MinWidth(0).Gap(theme.Space2).Clip()
			if inRail {
				prevBox.Padding(0, theme.Space8, theme.Space2, theme.Space24+theme.Space4)
			} else {
				prevBox.Margin(0, 0, 0, theme.Space6).
					BorderWidth(0, 0, 0, 1.5).BorderColor(pal.Hairline).
					Padding(theme.Space2, 0, theme.Space2, theme.Space12+theme.Space2)
			}
			prevBox.Children(func() {
				for i, ln := range lines {
					bui.LiveFadeText(cUI.Key(fmt.Sprintf("ai-think-ln-%s-%d", turnKey, i)), ln).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary.Alpha(0.78)).
						FillWidth()
				}
			})
		}
	})
}

func streamInstantSettle() bool {
	return bui.IsProbeEnabled()
}

var streamingFollowScroll = ui.Animation{
	Duration: 110 * time.Millisecond,
	Ease:     ui.EaseOut,
}

func streamingScrollAnimation() *ui.Animation {
	if bui.IsProbeEnabled() {
		return nil
	}
	return &streamingFollowScroll
}

// SeedScenePreview populates an in-memory conversation for offscreen scene
// snapshots ("ai" and "ai-stream") without writing to disk.
func (c *Controller) SeedScenePreview(streaming bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.mockResponder = true
	if !c.providerCfg.Enabled || !builtinReady(normalizeProviderConfig(c.providerCfg)) {
		c.providerCfg = model.AIProviderConfig{
			Enabled:  true,
			Provider: "deepseek",
			Protocol: model.ProtocolOpenAI,
			BaseURL:  "https://api.deepseek.com/v1",
			APIKey:   "sk-preview-shot",
			Model:    "deepseek-chat",
		}
	}
	c.open = true
	c.historyOpen = false
	c.deckOpen = false
	c.lightboxOpen = false
	c.draftText = ""
	c.pickerDismissed = false

	const previewConvID uint64 = 900001
	steps := []model.ProcessStep{
		{
			ID:     "think-1",
			Kind:   model.ToolKindThink,
			Title:  "梳理流墨纸面与细环流光实现边界",
			Detail: "先确认 Ocean Paper 的圆角、字号与色彩 token，再把代码块顶栏复制状态和输入框 1px 细环流光全部收进 ui.Local 状态里，避免污染持久层。",
			Done:   true,
		},
		{
			ID:       "read-1",
			Kind:     model.ToolKindRead,
			Title:    "读取样式基线",
			Detail:   "Ocean Paper.md",
			ToolName: "readPage",
			FileRef:  "Ocean Paper",
			Done:     true,
		},
		{
			ID:       "run-1",
			Kind:     model.ToolKindRun,
			Title:    "校验设计令牌",
			Detail:   "lint_design.py",
			ToolName: "runCheck",
			Done:     true,
		},
	}

	turn1Answer := strings.Join([]string{
		"已读取 **Ocean Paper.md** 的设计约束，核心纸面与容器规则如下：",
		"",
		"- **主纸面与层级**：对话区直接使用 `pal.Paper` 与 `theme.FontBody`，取消多余卡片底框以保持阅读呼吸感。",
		"- **圆角与描边**：代码块与过程胶囊统一采用 `theme.RadiusLG` / `theme.RadiusSM` 配合 `1px` `pal.Hairline` 细描边。",
		"- **字体与间距**：正文行高 `1.62`、代码块等宽行高 `1.55`，列表缩进 `1.45em`，标题移除底线改为克制字阶。",
	}, "\n")

	turn2Answer := strings.Join([]string{
		"### 流墨纸面与细环流光要点",
		"",
		"已按 **Ocean Paper** 规范将流式渲染与控件边界统一到 `stream_chrome.go`：",
		"",
		"- **流墨渐显**：`markdown.ByWord` 配合 `320ms` 追赶与 `420ms` 淡入，取消标题底线。",
		"- **轻量代码块**：保留 `b.Body(cUI)` 原生跨块选区与语法高亮，顶栏支持即时复制反馈。",
		"- **1px 细环流光**：在 `ai-composer-shell` 边框线巡航，静止时零重绘。",
		"",
		"```go",
		"func renderStreamHint(shell ui.Element, pal theme.Palette, active bool) {",
		"\talpha := shell.AnimateTo(\"ai-composer-rim\", boolToFloat(active), rimAnim)",
		"\tif alpha <= 0.005 { return }",
		"\tshell.DrawOver(func(p *ui.Painter, r ui.Rect) {",
		"\t\tp.StrokePathConicGradient(cachedRimPath(r), 1.25, conicGradient(pal, alpha))",
		"\t})",
		"}",
		"```",
		"",
		"结论：过程摘要在正文输出后自动收拢为低噪单行入口，长列表滚动时边缘显现 `24px` 柔化纸面。",
	}, "\n")

	msgs := []model.ChatMessage{
		{
			Role:    "user",
			Content: "先帮我看一下 Ocean Paper.md 里的卡片圆角和描边规范。",
		},
		{
			Role:    "assistant",
			Content: turn1Answer,
			Sources: []model.SourceNote{{Title: "Ocean Paper", Path: "Ocean Paper.md"}},
		},
		{
			Role:    "user",
			Content: "帮我落地流墨纸面和输入框 1px 细环流光，并给出关键 Go 代码示例与验证要点。",
		},
	}

	if !streaming {
		msgs = append(msgs, model.ChatMessage{
			Role:    "assistant",
			Content: turn2Answer,
			Process: steps,
			Sources: []model.SourceNote{{Title: "Ocean Paper", Path: "Ocean Paper.md"}},
		})
	}

	conv := model.Conversation{
		ID:       previewConvID,
		Title:    "流墨纸面与细环流光预览",
		Backend:  model.BackendBuiltin,
		Messages: msgs,
	}

	replaced := false
	for i := range c.convs {
		if c.convs[i].ID == previewConvID {
			c.convs[i] = conv
			replaced = true
			break
		}
	}
	if !replaced {
		c.convs = append(c.convs, conv)
	}
	c.currentID = previewConvID
	delete(c.expandedProcess, fmt.Sprintf("%d-0", previewConvID))
	delete(c.expandedProcess, fmt.Sprintf("%d-2", previewConvID))

	st := c.ensureRunStateLocked(previewConvID)
	st.turnError = ""
	st.turnErrorSettings = false
	st.sentDraft = nil
	st.sentSelection = nil
	st.resetPartialLocked()
	if streaming {
		st.streaming = true
		st.partialSteps = steps
		st.partialText.WriteString(turn2Answer)
	} else {
		st.streaming = false
	}

	c.scrollToBottom = true
	c.scrollToBottomForce = true
	c.streamCache = nil
}

// SeedModelDeckPreview opens the composer model picker with two provider
// groups so offscreen scene shots can check group header spacing.
func (c *Controller) SeedModelDeckPreview() {
	c.SeedScenePreview(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.backendModels[model.BackendBuiltin] = []ModelOption{
		{Value: "deepseek::deepseek-flash", Label: "deepseek-flash", Group: "DeepSeek"},
		{Value: "deepseek::deepseek-v4-pro", Label: "deepseek-v4-pro", Group: "DeepSeek"},
		{Value: "openai::r/deepseek-flash", Label: "r/deepseek-flash", Group: "OpenAI 兼容"},
		{Value: "openai::r/claude-haiku-5-5", Label: "r/claude-haiku-5-5", Group: "OpenAI 兼容"},
		{Value: "openai::r/claude-sonnet-5-5", Label: "r/claude-sonnet-5-5", Group: "OpenAI 兼容"},
	}
	c.rebuildVisibleModelsLocked(model.BackendBuiltin)
	c.modelStatus[model.BackendBuiltin] = "ok"
	c.deckOpen = true
}

// SeedModelManagerPreview seeds Settings > AI Agent with realistic API providers
// and local agents plus preloaded models so offscreen scene shots can verify
// the anchored lightweight model manager popover.
func (c *Controller) SeedModelManagerPreview() {
	c.mu.Lock()
	defer c.mu.Unlock()
	on := true
	off := false
	c.mockResponder = true
	c.providerCfg = model.AIProviderConfig{
		Enabled:       true,
		Provider:      "openai",
		Protocol:      model.ProtocolOpenAI,
		BaseURL:       "http://127.0.0.1:3425",
		APIKey:        "sk-demo-key",
		Model:         "r/claude-sonnet-5-5",
		ProviderOrder: []string{"deepseek", "openai"},
		Providers: map[string]model.ProviderProfile{
			"deepseek": {
				Name:         "DeepSeek",
				Protocol:     model.ProtocolOpenAI,
				BaseURL:      "https://api.deepseek.com/v1",
				Enabled:      &off,
				PinnedModels: []string{"deepseek-chat"},
			},
			"openai": {
				Name:         "OpenAI 兼容",
				Protocol:     model.ProtocolOpenAI,
				BaseURL:      "http://127.0.0.1:3425",
				APIKey:       "sk-demo-key",
				Model:        "r/claude-sonnet-5-5",
				Enabled:      &on,
				PinnedModels: []string{"Claude Sonnet 5.5", "GPT-6.2 Astra"},
				HiddenModels: []string{"Gemini 4 Hydrogen", "GPT-6 Luna", "Claude Fable 5.2"},
			},
		},
	}
	c.settingsExpandedProv = "openai"
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	c.backendsCfg.Adapters[string(model.BackendBuiltin)] = model.AIBackendAdapterOptions{Enabled: &on}
	c.backendsCfg.Adapters[string(model.BackendPi)] = model.AIBackendAdapterOptions{
		Added:        true,
		Enabled:      &on,
		PinnedModels: []string{"Claude Sonnet 5.5"},
		HiddenModels: []string{"Grok 4.7"},
	}
	c.backendsCfg.Adapters[string(model.BackendAgy)] = model.AIBackendAdapterOptions{
		Added:        true,
		Enabled:      &on,
		PinnedModels: []string{"Gemini 4 Neon"},
		HiddenModels: []string{"Claude Sonnet 5.5"},
	}
	c.backendStatuses[model.BackendPi] = BackendStatus{State: BackendStateReady, Version: "1.8.0"}
	c.backendStatuses[model.BackendAgy] = BackendStatus{State: BackendStateReady, Version: "1.5.28"}
	c.providerModels["deepseek"] = []ModelOption{
		{Value: "deepseek-chat", Label: "DeepSeek V3.2"},
		{Value: "deepseek-reasoner", Label: "DeepSeek R2"},
	}
	c.providerModels["openai"] = []ModelOption{
		{Value: "Claude Sonnet 5.5", Label: "Claude Sonnet 5.5"},
		{Value: "GPT-6.2 Astra", Label: "GPT-6.2 Astra"},
		{Value: "Claude Opus 5.5", Label: "Claude Opus 5.5"},
		{Value: "Claude Haiku 5.5", Label: "Claude Haiku 5.5"},
		{Value: "Grok 4.7", Label: "Grok 4.7"},
		{Value: "Gemini 4 Hydrogen", Label: "Gemini 4 Hydrogen"},
		{Value: "GPT-6 Luna", Label: "GPT-6 Luna"},
		{Value: "Claude Fable 5.2", Label: "Claude Fable 5.2"},
	}
	c.providerModelStat["deepseek"] = "ready"
	c.providerModelStat["openai"] = "ready"
	c.backendModels[model.BackendPi] = []ModelOption{
		{Value: "Claude Sonnet 5.5", Label: "Claude Sonnet 5.5"},
		{Value: "GPT-6.2 Astra", Label: "GPT-6.2 Astra"},
		{Value: "Claude Haiku 5.5", Label: "Claude Haiku 5.5"},
		{Value: "Grok 4.7", Label: "Grok 4.7"},
	}
	c.backendModels[model.BackendAgy] = []ModelOption{
		{Value: "Gemini 4 Neon", Label: "Gemini 4 Neon"},
		{Value: "Gemini 4 Hydrogen", Label: "Gemini 4 Hydrogen"},
		{Value: "Claude Opus 5.5", Label: "Claude Opus 5.5"},
		{Value: "Claude Sonnet 5.5", Label: "Claude Sonnet 5.5"},
	}
	c.rebuildVisibleModelsLocked(model.BackendPi)
	c.modelStatus[model.BackendPi] = "ready"
	c.rebuildVisibleModelsLocked(model.BackendAgy)
	c.modelStatus[model.BackendAgy] = "ready"
	c.annotCfg = model.AnnotationConfig{
		Backend:  model.BackendBuiltin,
		Provider: "openai",
		Model:    "openai::Claude Sonnet 5.5",
		Thinking: "medium",
	}
}

// SeedAgyModelDeckPreview opens the composer model picker on the Agy backend
// with folded base models and dynamic per-model thinking levels for offscreen
// visual verification.
func (c *Controller) SeedAgyModelDeckPreview(modelID, thinking string) {
	c.SeedScenePreview(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	on := true
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	c.backendsCfg.Selected = model.BackendAgy
	c.backendsCfg.Adapters[string(model.BackendClaude)] = model.AIBackendAdapterOptions{Added: true, Enabled: &on}
	c.backendsCfg.Adapters[string(model.BackendCodex)] = model.AIBackendAdapterOptions{Added: true, Enabled: &on}
	c.backendsCfg.Adapters[string(model.BackendAgy)] = model.AIBackendAdapterOptions{
		Added:         true,
		Enabled:       &on,
		Model:         modelID,
		ThinkingLevel: thinking,
	}
	c.backendStatuses[model.BackendClaude] = BackendStatus{State: BackendStateReady, Version: "2.1"}
	c.backendStatuses[model.BackendCodex] = BackendStatus{State: BackendStateReady, Version: "0.42"}
	c.backendStatuses[model.BackendAgy] = BackendStatus{State: BackendStateReady, Version: "1.0"}
	c.selectBackendLocked(model.BackendAgy)
	fourLevels := []ThinkingOption{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High"},
		{Value: "xhigh", Label: "XHigh"},
	}
	threeLevels := []ThinkingOption{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High"},
	}
	c.backendModels[model.BackendAgy] = []ModelOption{
		{Value: "gemini-4-neon", Label: "Gemini 4 Neon", ThinkingManaged: true, ThinkingLevels: fourLevels},
		{Value: "gemini-4-carbon", Label: "Gemini 4 Carbon", ThinkingManaged: true, ThinkingLevels: threeLevels},
		{Value: "gemini-4-hydrogen", Label: "Gemini 4 Hydrogen", ThinkingManaged: true, ThinkingLevels: fourLevels},
		{Value: "gemini-pro-orchestrator-neon", Label: "Orchestrator (Neon)", ThinkingManaged: true},
		{Value: "gemini-pro-orchestrator", Label: "Orchestrator (Carbon)", ThinkingManaged: true},
		{Value: "gemini-pro-orchestrator-argon", Label: "Orchestrator (Argon)", ThinkingManaged: true},
		{Value: "claude-opus-5-5", Label: "Claude Opus 5.5", ThinkingManaged: true, ThinkingLevels: threeLevels},
		{Value: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5", ThinkingManaged: true, ThinkingLevels: threeLevels},
	}
	c.rebuildVisibleModelsLocked(model.BackendAgy)
	c.modelStatus[model.BackendAgy] = "ready"
	c.deckOpen = true
}

// SeedPluginPreview opens the AI panel in Plugin Workshop mode for offscreen
// visual verification (empty state when withResult is false, or completed
// plugin card state when withResult is true).
func (c *Controller) SeedPluginPreview(withResult bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.mockResponder = true
	if !c.providerCfg.Enabled || !builtinReady(normalizeProviderConfig(c.providerCfg)) {
		c.providerCfg = model.AIProviderConfig{
			Enabled:  true,
			Provider: "deepseek",
			Protocol: model.ProtocolOpenAI,
			BaseURL:  "https://api.deepseek.com/v1",
			APIKey:   "sk-preview-shot",
			Model:    "deepseek-chat",
		}
	}
	c.open = true
	c.historyOpen = false
	c.deckOpen = false
	c.lightboxOpen = false
	c.draftText = ""
	c.pickerDismissed = false

	if !withResult {
		c.currentID = 0
		c.draftPluginMode = true
		c.streamCache = nil
		return
	}

	const previewPluginConvID uint64 = 900002
	steps := []model.ProcessStep{
		{ID: "p-1", Kind: model.ToolKindRun, Title: "执行本机命令", Detail: "提取 Cooool Agent Nyx 主题配色", ToolName: "runShell", Done: true},
		{ID: "p-2", Kind: model.ToolKindRead, Title: "查阅插件参考", Detail: "themes", ToolName: "get_plugin_guide", Done: true},
		{ID: "p-3", Kind: model.ToolKindWrite, Title: "构建并安装插件", Detail: "nyx-theme", ToolName: "install_dev_plugin", Done: true},
		{ID: "p-4", Kind: model.ToolKindRead, Title: "自检插件状态", Detail: "nyx-theme", ToolName: "get_plugin_status", Done: true},
	}
	conv := model.Conversation{
		ID:      previewPluginConvID,
		Title:   "Nyx 暗夜主题皮肤",
		Mode:    model.ConvModePlugin,
		Backend: model.BackendBuiltin,
		Messages: []model.ChatMessage{
			{
				Role:    "user",
				Content: "学习 /Applications/Cooool Agent.app 的 Nyx 主题做一个同款皮肤",
			},
			{
				Role:       "tool",
				ToolCallID: "call-install",
				Content:    `{"ok":true,"id":"nyx-theme","installed":true}`,
				Process:    steps,
				PluginCard: &model.PluginInstallCard{
					PluginID:        "nyx-theme",
					DisplayName:     "Nyx 暗夜主题",
					Summary:         "复刻 Cooool Agent Nyx 深浅配色与柔和边框层级。",
					Installed:       true,
					HasSettingsPage: true,
				},
			},
			{
				Role:    "assistant",
				Content: "已为你做好并安装 **Nyx 暗夜主题**。点击上方卡片的「查看插件」即可启用和微调配色。",
			},
		},
	}
	replaced := false
	for i := range c.convs {
		if c.convs[i].ID == previewPluginConvID {
			c.convs[i] = conv
			replaced = true
			break
		}
	}
	if !replaced {
		c.convs = append(c.convs, conv)
	}
	c.currentID = previewPluginConvID
	c.draftPluginMode = false
	delete(c.expandedProcess, fmt.Sprintf("%d-0", previewPluginConvID))
	c.scrollToBottom = true
	c.scrollToBottomForce = true
	c.streamCache = nil
}

// SeedSlashPickerPreview populates the AI composer with `/` and realistic
// workspace skills (including YAML folded block-scalar descriptions) for
// offscreen layout inspection.
func (c *Controller) SeedSlashPickerPreview(selectedIdx int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.mockResponder = true
	c.providerCfg.Enabled = true
	if !builtinReady(normalizeProviderConfig(c.providerCfg)) {
		c.providerCfg = model.AIProviderConfig{
			Enabled:  true,
			Provider: "deepseek",
			Protocol: model.ProtocolOpenAI,
			BaseURL:  "https://api.deepseek.com/v1",
			APIKey:   "preview-only-key",
			Model:    "deepseek-chat",
		}
	}
	c.open = true
	c.currentID = 0
	c.draftPluginMode = false
	c.historyOpen = false
	c.deckOpen = false
	c.lightboxOpen = false
	c.draftText = "/"
	c.pickerDismissed = false
	c.pickerInjected = true
	c.pickerLoading = false
	c.pickerSkills = []model.SkillSpec{
		parseSkillMarkdown("skills/orchestration/SKILL", "---\nname: orchestration\ndescription: >-\n  分派 Orca worker 并收回结果。在独立的 Orca worker 智能体里跑任务，再把结果收回来。\n---\n# orchestration\n"),
		parseSkillMarkdown("skills/paseo/SKILL", "---\nname: paseo\ndescription: >-\n  查阅 Paseo 用法。Paseo 参考说明，用来管理主机、项目、工作区、工作区脚本、智能体与定时任务。\n---\n# paseo\n"),
		parseSkillMarkdown("skills/reframe/SKILL", "---\nname: reframe\ndescription: 教术语并改写需求。把描述正在构建之物的专业术语拆解清楚，再重新表述成可执行方案。\n---\n# reframe\n"),
		parseSkillMarkdown("skills/sharpen/SKILL", "---\nname: sharpen\ndescription: 把任务做深再改写提示。让任务更深入，而不是更发散。\n---\n# sharpen\n"),
		parseSkillMarkdown("skills/ship/SKILL", "---\nname: ship\ndescription: PR 全链路：审查远程 GitHub、GitLab 或 Gitee 的 PR、MR、Issue，依据真实远端差异识别合并风险。\n---\n# ship\n"),
	}
	c.pickIndex = max(selectedIdx, 0)
	c.pickerCache.valid = false
	c.streamCache = nil
}
