package export

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	exportPrefsFilename    = "export-preferences.json"
	optionsSidebarWidth    = float32(320)
	previewPadX            = float32(32)
	previewPadTop          = float32(36)
	previewPadBottom       = float32(36)
	exportPageWidth        = float32(816)
	watermarkDebounceDelay = 220 * time.Millisecond
)

type persistedPrefs struct {
	MonoLayout      model.MonoLayout   `json:"mono_layout,omitempty"`
	Format          model.ExportFormat `json:"format"`
	Style           model.ExportTheme  `json:"style"`
	LightStyle      model.ExportTheme  `json:"light_style"`
	DarkStyle       model.ExportTheme  `json:"dark_style"`
	ShowTitle       *bool              `json:"show_title"`
	Watermark       *bool              `json:"watermark"`
	WatermarkText   string             `json:"watermark_text,omitempty"`
	AIDeco          *bool              `json:"ai_deco,omitempty"`
	ExportDirectory string             `json:"export_directory,omitempty"`
}

// Controller manages the full-window A-Export preview stage, preferences, and multi-format export actions.
type Controller struct {
	mu       sync.Mutex
	dataDir  string
	onRedraw func()

	open         bool
	title        string
	notePath     string
	wholeDoc     *model.Doc
	selectionDoc *model.Doc
	useSelection bool

	format        model.ExportFormat
	monoLayout    model.MonoLayout
	style         model.ExportTheme
	lightStyle    model.ExportTheme
	darkStyle     model.ExportTheme
	showTitle     bool
	watermark     bool
	watermarkText string
	aiDeco        bool
	exportDir     string

	watermarkDebounceTimer *time.Timer
	watermarkPendingSave   bool
	thumbPrewarmW          float32
	thumbPrewarmH          float32

	aiReadyFn     func() bool
	aiCompleteFn  func(ctx context.Context, systemPrompt, userPrompt string) (string, error)
	aiCache       map[string]aiDecoCacheEntry
	aiCacheLoaded bool
	aiDecoKey     string
	aiDecoData    *model.ExportAIDeco
	aiHint        string
	aiGen         uint64
	aiDecoRev     uint64
	aiLoading     bool
	aiErr         string
	aiCancel      context.CancelFunc

	preview        *paperPreview
	previewScroll  ui.ScrollState
	previewErr     string
	previewRev     uint64
	previewCancel  context.CancelFunc
	previewRunning bool

	previewDocRev uint64

	previewDay       int64
	previewLanguage  model.LanguageMode
	recentPNG        *recentPNG
	previewFontEpoch uint64
	exportDataRev    uint64
	cachedExports    map[payloadKey]cachedExportPayload
	wordCount        int
	sizeKey          exportSizeKey
	sizeRunning      bool
	sizeCancel       context.CancelFunc
	sizeLabel        string
	pngSave          pngSaveState
	saving           bool
	pngCursor        int

	notice        string
	savedPath     string
	copied        bool
	actionRunning bool
	inputFocused  bool

	services ui.Services

	// Optional test hook for interactive save dialog when mygo.App is not running.
	OnSaveDialog func(dir, suggested string, done func(string))
}

// NewController creates a full-window export preview controller backed by dataDir.
// onRedraw may be called from a background worker.
func NewController(dataDir string, onRedraw func()) *Controller {
	c := &Controller{
		dataDir:    strings.TrimSpace(dataDir),
		onRedraw:   onRedraw,
		format:     model.ExportPNG,
		style:      model.ExportThemeMono,
		lightStyle: model.ExportThemeMono,
		darkStyle:  model.ExportThemeInk,
		showTitle:  true,
		watermark:  true,
	}
	c.loadPreferencesLocked()
	return c
}

func (c *Controller) loadPreferencesLocked() {
	if c.dataDir == "" {
		return
	}
	path := filepath.Join(c.dataDir, exportPrefsFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var p persistedPrefs
	if err := json.Unmarshal(data, &p); err != nil {
		return
	}
	if isSupportedFormat(p.Format) {
		c.format = p.Format
	}
	if p.ShowTitle != nil {
		c.showTitle = *p.ShowTitle
	}
	if p.Watermark != nil {
		c.watermark = *p.Watermark
	}
	c.watermarkText = strings.TrimSpace(p.WatermarkText)
	if p.AIDeco != nil {
		c.aiDeco = *p.AIDeco
	}
	c.monoLayout = p.MonoLayout.Normalized()
	c.lightStyle = NormalizeTheme(p.LightStyle)
	if c.lightStyle.IsDark() {
		c.lightStyle = DefaultThemeFor(false)
	}
	c.darkStyle = NormalizeTheme(p.DarkStyle)
	if !c.darkStyle.IsDark() {
		c.darkStyle = DefaultThemeFor(true)
	}
	if p.Style != "" {
		c.style = NormalizeTheme(p.Style)
	}
	if c.style.IsDark() {
		c.darkStyle = c.style
	} else {
		c.lightStyle = c.style
	}
	c.exportDir = strings.TrimSpace(p.ExportDirectory)
}

func (c *Controller) savePreferencesLocked() {
	if c.watermarkDebounceTimer != nil {
		c.watermarkDebounceTimer.Stop()
		c.watermarkDebounceTimer = nil
	}
	c.watermarkPendingSave = false
	if c.dataDir == "" {
		return
	}
	showTitle := c.showTitle
	watermark := c.watermark
	aiDeco := c.aiDeco
	p := persistedPrefs{
		MonoLayout:      c.monoLayout,
		Format:          c.format,
		Style:           c.style,
		LightStyle:      c.lightStyle,
		DarkStyle:       c.darkStyle,
		ShowTitle:       &showTitle,
		Watermark:       &watermark,
		WatermarkText:   strings.TrimSpace(c.watermarkText),
		AIDeco:          &aiDeco,
		ExportDirectory: c.exportDir,
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return
	}
	if err := files.WriteFileAtomic(filepath.Join(c.dataDir, exportPrefsFilename), append(raw, '\n'), 0o600); err != nil {
		files.LogWarnf("save export preferences failed: %v", err)
	}
}

// Flush cancels any pending watermark debounce timer and synchronously saves
// modified export preferences before application exit.
func (c *Controller) Flush() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.flushWatermarkPendingLocked()
	c.mu.Unlock()
}

func (c *Controller) notifyRedraw() {
	if c.onRedraw != nil {
		c.onRedraw()
	}
}

func (c *Controller) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open
}

func (c *Controller) Open(title, notePath string, wholeDoc *model.Doc, selectionDoc *model.Doc) {
	c.openPreview(title, notePath, wholeDoc, selectionDoc, false)
}

// OpenWithSelection previews the selection when available, falling back to the whole note.
func (c *Controller) OpenWithSelection(title, notePath string, wholeDoc, selectionDoc *model.Doc) {
	c.openPreview(title, notePath, wholeDoc, selectionDoc, true)
}

func (c *Controller) openPreview(title, notePath string, wholeDoc, selectionDoc *model.Doc, preferSelection bool) {
	c.mu.Lock()
	c.loadPreferencesLocked()
	c.open = true
	t := strings.TrimSpace(title)
	if t == "" && wholeDoc != nil {
		t = strings.TrimSpace(wholeDoc.Title())
	}
	if t == "" && notePath != "" {
		base := filepath.Base(notePath)
		t = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if t == "" {
		t = theme.Tr("未命名", "Untitled")
	}
	c.title = t
	c.notePath = notePath
	if wholeDoc != nil {
		c.wholeDoc = wholeDoc.Clone()
	} else {
		c.wholeDoc = nil
	}
	if selectionDoc != nil && len(selectionDoc.Blocks) > 0 {
		c.selectionDoc = selectionDoc.Clone()
	} else {
		c.selectionDoc = nil
	}
	c.useSelection = preferSelection && c.selectionDoc != nil
	c.wordCount = markdown.ExportWordCount(c.activeDocLocked())
	c.previewDocRev++
	c.preview = nil
	c.previewScroll = ui.ScrollState{}
	theme.EnsureBuiltinCodeFonts()
	c.previewFontEpoch = theme.FontEpoch()
	c.notice = ""
	c.savedPath = ""
	c.copied = false
	c.aiDecoKey = ""
	c.aiDecoData = nil
	c.aiHint = ""
	c.aiLoading = false
	c.aiErr = ""
	if c.aiCancel != nil {
		c.aiCancel()
		c.aiCancel = nil
	}
	style := c.style
	c.ensureAIDecoLocked()
	c.beginExportLocked()
	c.queuePreviewLocked()
	c.mu.Unlock()
	theme.EnsureExportFontsForFamilies(markdown.ThemeWebFontFamilies(style))
	c.notifyRedraw()
}

func (c *Controller) Close() {
	c.mu.Lock()
	if !c.open {
		c.mu.Unlock()
		return
	}
	c.flushWatermarkPendingLocked()
	c.keepRecentPNGLocked()
	c.open = false
	c.wholeDoc, c.selectionDoc = nil, nil
	c.preview = nil
	c.exportDataRev++
	c.pngSave = pngSaveState{}
	if c.sizeCancel != nil {
		c.sizeCancel()
	}
	if c.previewCancel != nil {
		c.previewCancel()
	}
	if c.aiCancel != nil {
		c.aiCancel()
		c.aiCancel = nil
	}
	c.aiLoading = false
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) ActiveFormat() model.ExportFormat {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.format
}

func (c *Controller) SetFormat(f model.ExportFormat) {
	if !isSupportedFormat(f) {
		return
	}
	c.mu.Lock()
	if c.format == f {
		c.mu.Unlock()
		return
	}
	wmChanged := c.watermark && formatSupportsWatermark(f) != formatSupportsWatermark(c.format)
	imageLayoutChanged := f == model.ExportPNG || c.format == model.ExportPNG
	c.format = f
	c.pngSave = pngSaveState{}
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.savePreferencesLocked()
	if formatSupportsAIDeco(f) {
		c.ensureAIDecoLocked()
	}
	if wmChanged || imageLayoutChanged || c.aiDeco {
		c.queuePreviewLocked()
	}
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) ActiveStyle() model.ExportTheme {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.style
}

func (c *Controller) SetStyle(s model.ExportTheme) {
	c.setPaper(s, "")
}

func (c *Controller) setPaper(s model.ExportTheme, layout model.MonoLayout) {
	s = NormalizeTheme(s)
	c.mu.Lock()
	if s != model.ExportThemeMono || c.format != model.ExportPNG || layout == "" {
		layout = c.monoLayout
	}
	if c.style == s && c.monoLayout.Normalized() == layout.Normalized() {
		c.mu.Unlock()
		return
	}
	c.monoLayout = layout.Normalized()
	c.style = s
	if s.IsDark() {
		c.darkStyle = s
	} else {
		c.lightStyle = s
	}
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.savePreferencesLocked()
	c.queuePreviewLocked()
	c.mu.Unlock()
	theme.EnsureExportFontsForFamilies(markdown.ThemeWebFontFamilies(s))
	c.notifyRedraw()
}

func (c *Controller) setDarkGroup(dark bool) {
	c.mu.Lock()
	if dark == c.style.IsDark() {
		c.mu.Unlock()
		return
	}
	next := c.lightStyle
	if dark {
		next = c.darkStyle
	}
	next = NormalizeTheme(next)
	if next.IsDark() != dark {
		next = DefaultThemeFor(dark)
	}
	c.style = next
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.savePreferencesLocked()
	c.queuePreviewLocked()
	c.mu.Unlock()
	theme.EnsureExportFontsForFamilies(markdown.ThemeWebFontFamilies(next))
	c.notifyRedraw()
}

func (c *Controller) UseSelection() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.useSelection
}

func (c *Controller) SetUseSelection(sel bool) {
	c.mu.Lock()
	if sel && c.selectionDoc == nil {
		c.mu.Unlock()
		return
	}
	if c.useSelection == sel {
		c.mu.Unlock()
		return
	}
	c.useSelection = sel
	c.wordCount = markdown.ExportWordCount(c.activeDocLocked())
	c.flushWatermarkPendingLocked()
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.aiDecoKey = ""
	c.aiDecoData = nil
	c.aiErr = ""
	c.ensureAIDecoLocked()
	c.queuePreviewLocked()
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) ShowTitle() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.showTitle
}

func (c *Controller) ToggleShowTitle() {
	c.mu.Lock()
	c.showTitle = !c.showTitle
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.savePreferencesLocked()
	c.queuePreviewLocked()
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) Watermark() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watermark
}

func (c *Controller) ToggleWatermark() {
	c.mu.Lock()
	c.watermark = !c.watermark
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.savePreferencesLocked()
	c.queuePreviewLocked()
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) WatermarkText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watermarkText
}

func (c *Controller) SetWatermarkText(text string) {
	c.mu.Lock()
	if c.watermarkText == text {
		c.mu.Unlock()
		return
	}
	c.watermarkText = text
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.watermarkPendingSave = true
	if c.watermarkDebounceTimer != nil {
		c.watermarkDebounceTimer.Stop()
	}
	c.watermarkDebounceTimer = time.AfterFunc(watermarkDebounceDelay, c.flushWatermarkDebounce)
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) flushWatermarkDebounce() {
	c.mu.Lock()
	if !c.watermarkPendingSave {
		c.mu.Unlock()
		return
	}
	c.watermarkPendingSave = false
	c.watermarkDebounceTimer = nil
	c.savePreferencesLocked()
	if c.open {
		c.queuePreviewLocked()
	}
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) flushWatermarkPendingLocked() {
	if c.watermarkDebounceTimer != nil {
		c.watermarkDebounceTimer.Stop()
		c.watermarkDebounceTimer = nil
	}
	if c.watermarkPendingSave {
		c.watermarkPendingSave = false
		c.savePreferencesLocked()
	}
}

func allPaperThemes() []model.ExportTheme {
	out := make([]model.ExportTheme, 0, len(lightThemes)+len(darkThemes))
	out = append(out, lightThemes...)
	out = append(out, darkThemes...)
	return out
}

func (c *Controller) prewarmThemeThumbs(w, h float32) {
	if w <= 0 || h <= 0 {
		return
	}
	c.mu.Lock()
	if c.thumbPrewarmW == w && c.thumbPrewarmH == h {
		c.mu.Unlock()
		return
	}
	c.thumbPrewarmW, c.thumbPrewarmH = w, h
	c.mu.Unlock()
	markdown.PrewarmThemeThumbs(allPaperThemes(), w, h, c.notifyRedraw)
}

func (c *Controller) AIDeco() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.aiDeco
}

func (c *Controller) ToggleAIDeco() {
	c.mu.Lock()
	if !c.isAIReadyLocked() {
		c.mu.Unlock()
		return
	}
	c.aiDeco = !c.aiDeco
	c.invalidateExportLocked()
	c.copied = false
	c.notice = ""
	c.savedPath = ""
	c.savePreferencesLocked()
	if c.aiDeco {
		c.ensureAIDecoLocked()
	} else {
		if c.aiCancel != nil {
			c.aiCancel()
			c.aiCancel = nil
		}
		c.aiGen++
		c.aiLoading = false
		c.aiErr = ""
	}
	c.queuePreviewLocked()
	c.mu.Unlock()
	c.notifyRedraw()
}

func (c *Controller) SavedPath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.savedPath
}

func (c *Controller) activeDocLocked() *model.Doc {
	if c.useSelection && c.selectionDoc != nil {
		return c.selectionDoc
	}
	return c.wholeDoc
}

func (c *Controller) renderPrefsLocked() model.ExportPreferences {
	showTitle := c.showTitle
	watermark := c.watermark && formatSupportsWatermark(c.format)
	aiDeco := c.aiDeco && formatSupportsAIDeco(c.format)
	var aiData *model.ExportAIDeco
	if aiDeco && c.aiDecoData != nil {
		aiData = cloneAIDeco(c.aiDecoData)
	}
	return model.ExportPreferences{
		MonoLayout:    c.monoLayout.Normalized(),
		Format:        c.format,
		Style:         c.style,
		LightStyle:    c.lightStyle,
		DarkStyle:     c.darkStyle,
		ShowTitle:     &showTitle,
		Watermark:     &watermark,
		WatermarkText: c.watermarkText,
		AIDeco:        &aiDeco,
		IncludeMeta:   showTitle,
		Width:         int(exportPageWidth),
		Title:         c.title,
		AIDecoData:    aiData,
	}
}

// Render builds the full-window A-Export preview UI.
func (c *Controller) Render(ctx *ui.Context) {
	c.mu.Lock()
	if !c.open {
		c.mu.Unlock()
		return
	}
	c.services = ctx.Services()
	if epoch := theme.FontEpoch(); epoch != c.previewFontEpoch {
		c.previewFontEpoch = epoch
		c.clearExportsLocked()
		c.queuePreviewLocked()
	}
	// Leave keyboard navigation and Escape to the size menu while it is open.
	c.syncSizeKeyLocked()
	resumeSave := c.pngSave.pending && c.sizeLabel != ""
	if resumeSave {
		c.pngSave.pending = false
		if c.pngSave.large {
			c.pngSave.menu = true
			c.pngCursor = 0
			resumeSave = false
		}
	}
	menuOpen := c.pngSave.menu
	inputFocused := c.inputFocused
	c.inputFocused = false
	c.mu.Unlock()
	if resumeSave {
		c.triggerSave()
	}
	if !inputFocused && !menuOpen {
		switch {
		case ctx.Shortcut(0, ui.KeyEscape):
			c.Close()
			return
		case ctx.Shortcut(ui.Cmd, ui.KeyC):
			c.triggerCopy()
		case ctx.Shortcut(ui.Cmd, ui.KeyS):
			c.triggerSave()
		case ctx.Shortcut(ui.Cmd, ui.KeyP):
			c.triggerPrint()
		}
	}

	c.mu.Lock()
	title := c.title
	format := c.format
	style := c.style
	useSelection := c.useSelection
	hasSelection := c.selectionDoc != nil
	showTitle := c.showTitle
	watermark := c.watermark
	watermarkText := c.watermarkText
	preview := c.preview
	previewErr := c.previewErr
	notice := c.notice
	savedPath := c.savedPath
	copied := c.copied
	busy := c.actionRunning || c.pngSave.pending
	metrics := c.metricsLocked()
	c.mu.Unlock()

	pal := theme.Ocean()
	bounds := bui.FullWindowBounds(ctx)
	vpW, vpH := bounds.W, bounds.H
	if vpW <= 0 {
		vpW = 1200
	}
	sideW := float32(optionsSidebarWidth)
	if vpW < 740 {
		sideW = 272
	}
	glassShell := theme.GlassShellEnabled()
	stageW := max(0, vpW-sideW)
	stageH := max(0, vpH-theme.TitleBarHeight)
	if glassShell {
		stageW = max(0, stageW-theme.GlassShellPad)
		stageH = vpH
	}

	ctx.Key("export-view")
	rootBG := pal.Shell
	if glassShell {
		rootBG = pal.Glass(false).ShellBG
	}
	root := ui.Column(ctx).Fill().Background(rootBG).TextColor(pal.Text).Label(theme.Tr("导出预览", "Export preview"))
	if glassShell {
		root.Gap(theme.GlassShellPad)
	}
	bui.Probe(root, "export-view")

	root.Children(func() {
		if !glassShell {
			c.renderHeader(ctx, pal, title, metrics, vpW)
		}
		row := ui.Row(ctx).FillWidth().Grow(1).MinHeight(0)
		if glassShell {
			row.Gap(theme.GlassShellPad)
		}
		row.Children(func() {
			c.renderStage(ctx, pal, preview, stageW, stageH, previewErr, title, metrics)
			c.renderSidebar(ctx, pal, format, style, useSelection, hasSelection, showTitle, watermark, watermarkText, notice, savedPath, copied, busy, sideW)
		})
	})
}

// Keep the same paper width for all note lengths.
func previewPaperSize(innerW float32, pw, ph int) (float32, float32) {
	if pw <= 0 || ph <= 0 {
		return 0, 0
	}
	w := min(exportPageWidth, max(0, innerW-2*previewPadX))
	return w, w * float32(ph) / float32(pw)
}

func (c *Controller) renderHeader(ctx *ui.Context, pal theme.Palette, title string, metrics exportMetrics, vpW float32) {
	tb := bui.FullWindowTitleBar(ctx)
	compact := vpW > 0 && vpW < 780
	showTrafficLights := bui.MacTrafficLightClear()
	leftLead := theme.Space12
	leftMinW := float32(140)
	if showTrafficLights {
		leftLead = max(theme.TrafficLeadingMacOS, tb.Left+theme.Space12)
		leftMinW = 200
	} else if tb.Left > 0 {
		leftLead = max(leftLead, tb.Left+theme.Space12)
		leftMinW = max(leftMinW, leftLead+theme.ChromeBoxSize+theme.Space16)
	}
	if compact {
		leftMinW = 0
	}

	bui.WindowTitleBarRow(ctx).DragWindow().Children(func() {
		// Left: macOS clearance + divider + export-back
		ui.Row(ctx).MinWidth(leftMinW).FillHeight().Shrink(0).AlignItems(ui.Center).
			Padding(0, 8, 0, leftLead).Gap(theme.Space10).Children(func() {
			if showTrafficLights {
				bui.VDivider(ctx, theme.Space16)
			}
			backBtn := bui.IconButton(ctx, icons.ArrowLeft, bui.IconButtonOptions{
				ID:      "export-back",
				Label:   theme.Tr("返回", "Back"),
				Tooltip: theme.Tr("返回", "Back"),
			})
			if backBtn.Clicked() {
				c.Close()
			}
		})

		// Center: icon + Title + 导出预览
		ui.Row(ctx).Grow(1).MinWidth(0).FillHeight().PaddingX(theme.Space8).Center().Gap(theme.Space8).Clip().DragWindow().Children(func() {
			icons.Draw(ctx, icons.Image, 18, pal.DuoIconColors(pal.TextSecondary))
			bui.FadeText(ctx, title).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(1).MinWidth(0)
			if !compact {
				bui.SemanticTag(ctx, bui.TagOptions{
					Label:   theme.Tr("导出预览", "Export preview"),
					Tone:    bui.TagAccent,
					Pill:    true,
					Compact: true,
				})
			}
		})

		// Right: export metrics and platform caption-button clearance
		rightPr := float32(12)
		if theme.IsMacOS() {
			rightPr = 16
		} else if tb.Right > 0 {
			rightPr = tb.Right + 8
		}
		ui.Row(ctx).MinWidth(leftMinW).FillHeight().Shrink(0).AlignItems(ui.Center).
			Justify(ui.End).Padding(0, rightPr, 0, theme.Space8).Children(func() {
			metrics.render(ctx, pal)
		})
	})
}

func (c *Controller) renderStage(ctx *ui.Context, pal theme.Palette, preview *paperPreview, viewportW, viewportH float32, previewErr string, title string, metrics exportMetrics) {
	glassShell := theme.GlassShellEnabled()
	stageBorder := glassShell && theme.GlassUsesOpaqueSurface(ctx.Preferences())
	padTop := previewPadTop
	borderPad := float32(0)
	statusMaxW := float32(520)
	if glassShell {
		padTop += theme.GlassTopOverlayClear
		if stageBorder {
			borderPad = 2
		}
		statusMaxW = min(statusMaxW, max(viewportW-borderPad-2*previewPadX, 0))
	}
	innerW := max(0, viewportW-borderPad)
	innerH := max(0, viewportH-borderPad)
	var drawW, drawH float32
	if preview != nil {
		drawW, drawH = previewPaperSize(innerW, preview.page.Width, preview.page.Height)
	}
	contentW := max(innerW, drawW+previewPadX*2)
	contentH := max(innerH, drawH+padTop+previewPadBottom)

	stageBG := pal.Export().StageBG
	stage := ui.Box(ctx).Grow(1).MinWidth(0).FillHeight().Background(stageBG)
	if glassShell {
		stage.Radius(theme.RadiusSlab).Clip()
		if stageBorder {
			stage.Border(1, pal.Glass(false).PaperBorder)
		}
	}
	stage.Children(func() {
		ctx.Key("export-stage")
		scroller := bui.ScrollBoth(ctx, &c.previewScroll).Fill().Label(theme.Tr("预览区", "Preview"))
		bui.Probe(scroller, "export-stage")
		scroller.Children(func() {
			inner := ui.Column(ctx).Size(contentW, contentH).Shrink(0).Center().
				Padding(padTop, previewPadX, previewPadBottom, previewPadX)
			inner.Children(func() {
				if preview != nil && drawW > 0 {
					paperWrap := bui.Elevate(
						ui.Box(ctx.Key("export-preview-card")).Size(drawW, drawH).Shrink(0).
							Transition(bui.SurfaceStageTransition()),
						theme.ElevationDialog,
					)
					paperWrap.Children(func() {
						c.drawPreview(ctx, preview, drawW, drawH, c.previewScroll.Y-padTop, innerH)
					})
				} else if previewErr != "" {
					errBox := ui.Box(ctx.Key("export-preview-err")).MaxWidth(statusMaxW).Padding(theme.Space16, theme.Space20).
						Transition(bui.SurfaceStageTransition())
					if glassShell {
						bui.GroupCardSurface(errBox).Border(0.5, pal.Danger.Alpha(0.5))
					} else {
						errBox.Radius(theme.RadiusXL).Background(pal.Paper).Border(1, pal.Danger.Alpha(0.5))
					}
					errBox.Children(func() {
						ui.Text(ctx, previewErr).FontSize(theme.FontBody).TextColor(pal.Danger)
					})
				} else {
					loadBox := ui.Box(ctx.Key("export-preview-loading")).MaxWidth(statusMaxW).Padding(theme.Space16, theme.Space20).
						Transition(bui.SurfaceStageTransition())
					if glassShell {
						bui.GroupCardSurface(loadBox)
					} else {
						loadBox.Radius(theme.RadiusXL).Background(pal.Paper).Border(1, pal.SidebarBorder)
					}
					loadBox.Children(func() {
						ui.Text(ctx, theme.Tr("正在生成预览…", "Rendering preview…")).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
					})
				}
			})
		})
		if glassShell {
			bui.GlassTopScrollEdge(ctx, "export-stage-top-edge", stageBG)
			tb := bui.TitleBar(ctx)
			leftLead := theme.GlassShellPad
			if bui.MacTrafficLightClear() {
				leftLead = max(float32(76), tb.Left-theme.GlassShellPad+theme.Space8)
			} else if tb.Left > 0 {
				leftLead = max(theme.GlassShellPad, tb.Left-theme.GlassShellPad+theme.Space12)
			}
			caption := theme.Tr("导出预览", "Export preview")
			titleW, _ := ctx.MeasureText(0, ui.Span{Text: title, Size: theme.FontSmall, Weight: theme.WeightControl})
			captionTextW, _ := ctx.MeasureText(0, ui.Span{Text: caption, Size: theme.FontSmall, Weight: theme.WeightControl})
			captionW := captionTextW + 2*theme.Space6
			dimW := metrics.width(ctx) + 2*theme.Space12
			chromeW := leftLead + theme.GlassShellPad + theme.GlassCapsuleHeight + 2*theme.Space8 + theme.IconRow + 2*theme.Space12 + 2*theme.Space6
			showTitle := chromeW+min(titleW, theme.Space24*2)+dimW <= viewportW
			showCaption := chromeW+titleW+captionW+dimW <= viewportW
			ui.Row(ctx.Key("export-glass-bar")).Absolute().Left(leftLead).Top(theme.GlassShellPad).Right(theme.GlassShellPad).
				Height(theme.GlassCapsuleHeight).Gap(theme.Space8).AlignItems(ui.Center).ZIndex(5).DragWindow().Children(func() {
				backCap := bui.GlassCapsuleSurface(
					ui.Row(ctx.Key("export-glass-back")).Shrink(0).PaddingX(theme.Space4).AlignItems(ui.Center),
				)
				backCap.Children(func() {
					backBtn := bui.IconButton(ctx, icons.ArrowLeft, bui.IconButtonOptions{
						ID:      "export-back",
						Label:   theme.Tr("返回", "Back"),
						Tooltip: theme.Tr("返回", "Back"),
						Size:    theme.GlassCapsuleBtnSize,
						Radius:  theme.RadiusPill,
					})
					if backBtn.Clicked() {
						c.Close()
					}
				})
				if showTitle {
					titleCap := bui.GlassCapsuleSurface(
						ui.Row(ctx.Key("export-glass-title")).Shrink(1).MinWidth(0).PaddingX(theme.Space12).Gap(theme.Space6).AlignItems(ui.Center).DragWindow(),
					)
					titleCap.Children(func() {
						icons.Draw(ctx, icons.Image, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
						bui.FadeText(ctx, title).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(1).MinWidth(0)
						if showCaption {
							bui.SemanticTag(ctx, bui.TagOptions{
								Label:   caption,
								Tone:    bui.TagAccent,
								Pill:    true,
								Compact: true,
							})
						}
					})
				}
				ui.Box(ctx).Grow(1).MinWidth(0).FillHeight().DragWindow()
				bui.GlassCapsuleSurface(
					ui.Row(ctx.Key("export-glass-metrics")).Shrink(0).PaddingX(theme.Space12).AlignItems(ui.Center),
				).Children(func() { metrics.render(ctx, pal) })
			})
		}
	})
}

func (c *Controller) renderSidebar(
	ctx *ui.Context,
	pal theme.Palette,
	format model.ExportFormat,
	style model.ExportTheme,
	useSelection bool,
	hasSelection bool,
	showTitle bool,
	watermark bool,
	watermarkText string,
	notice string,
	savedPath string,
	copied bool,
	busy bool,
	sideW float32,
) {
	glassShell := theme.GlassShellEnabled()
	sidebar := ui.Column(ctx.Key("export-sidebar")).Width(sideW).Shrink(0).FillHeight().
		Transition(bui.DockedPanelTransition(true))
	if glassShell {
		bui.GlassSlabSurface(sidebar, false)
		if !theme.IsMacOS() && bui.TitleBar(ctx).Right > 0 {
			sidebar.Padding(theme.GlassTopOverlayClear, 0, 0, 0)
		}
	} else {
		sidebar.Background(pal.Paper).BorderWidth(0, 0, 0, 1).BorderColor(pal.SidebarBorder)
	}
	sidebar.Children(func() {
		ctx.Key("export-options")
		scrollBody := bui.Scroll(ctx).FillWidth().Grow(1).MinHeight(0).Label(theme.Tr("导出选项", "Export options"))
		bui.Probe(scrollBody, "export-options")
		scrollBody.Children(func() {
			colGap := float32(18)
			if glassShell {
				colGap = theme.GlassGroupGap
			}
			ui.Column(ctx).FillWidth().Padding(theme.Space16).Gap(colGap).Children(func() {
				// 1. Format selector
				renderOptionSection(ctx, pal, theme.Tr("导出格式", "Format"), func() {
					c.renderFormatBar(ctx, pal, format)
				})

				// 2. Scope selector
				renderOptionSection(ctx, pal, theme.Tr("导出范围", "Scope"), func() {
					scopeIdx := 0
					if useSelection {
						scopeIdx = 1
					}
					if picked, changed := renderExportSegmented(ctx, pal, "export-scope", scopeIdx, []segChoice{
						{ID: "export-scope-whole", Label: theme.Tr("整篇笔记", "Full note"), Enabled: true},
						{ID: "export-scope-selection", Label: theme.Tr("选中导出", "Selection"), Enabled: hasSelection},
					}); changed {
						c.SetUseSelection(picked == 1)
					}
				})

				// 3. Paper Theme (Light/Dark + 2x3 swatch grid)
				renderOptionSection(ctx, pal, theme.Tr("纸面主题", "Paper theme"), func() {
					ui.Column(ctx).FillWidth().Gap(theme.Space8).Children(func() {
						darkIdx := 0
						if style.IsDark() {
							darkIdx = 1
						}
						if picked, changed := renderExportSegmented(ctx, pal, "export-appearance", darkIdx, []segChoice{
							{ID: "export-appearance-light", Label: theme.Tr("浅色", "Light"), Badge: strconv.Itoa(len(lightThemes)), Enabled: true},
							{ID: "export-appearance-dark", Label: theme.Tr("深色", "Dark"), Badge: strconv.Itoa(len(darkThemes)), Enabled: true},
						}); changed {
							c.setDarkGroup(picked == 1)
						}
						c.renderStyleGrid(ctx, pal, style, format)
					})
				})

				// 4. Page Elements (Show Title + Watermark)
				renderOptionSection(ctx, pal, theme.Tr("版面元素", "Page elements"), func() {
					elems := ui.Column(ctx).FillWidth()
					if !glassShell {
						elems.Padding(theme.Space2, theme.Space12).Radius(theme.RadiusXL).Background(pal.Shell).Border(1, pal.Hairline)
					}
					elems.Children(func() {
						stVal := showTitle
						if renderSwitchRow(ctx, pal, "export-title-toggle", theme.Tr("显示标题", "Show title"), &stVal) {
							c.ToggleShowTitle()
						}
						if formatSupportsWatermark(format) {
							ui.Column(ctx.Key("export-elem-watermark")).FillWidth().Children(func() {
								bui.Divider(ctx)
								wmVal := watermark
								if renderSwitchRow(ctx, pal, "export-watermark", theme.Tr("底部水印", "Watermark"), &wmVal) {
									c.ToggleWatermark()
								}
								if watermark {
									c.renderWatermarkInput(ctx, watermarkText)
								}
							})
						}
						if formatSupportsAIDeco(format) {
							ui.Column(ctx.Key("export-elem-ai-deco")).FillWidth().Children(func() {
								c.mu.Lock()
								aiDeco := c.aiDeco
								aiReady := c.isAIReadyLocked()
								aiLoading := c.aiLoading
								aiErr := c.aiErr
								aiHint := c.aiHint
								c.mu.Unlock()
								bui.Divider(ctx)
								aiVal := aiDeco && aiReady
								if renderSwitchRowDisabled(ctx, pal, "export-ai-deco", theme.Tr("AI 点缀", "AI accents"), &aiVal, !aiReady) {
									c.ToggleAIDeco()
								}
								if !aiReady {
									ui.Box(ctx.Key("export-ai-unready")).FillWidth().Padding(0, 0, theme.Space8, 0).Children(func() {
										ui.Text(ctx, theme.Tr("需先在设置里配置 AI", "Configure AI in Settings first")).
											FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
									})
								} else if aiDeco {
									c.renderAIDecoPrompt(ctx, pal, aiLoading, aiErr, aiHint)
								}
							})
						}
					})
				})
			})
		})

		// Pinned Footer
		footer := ui.Column(ctx).FillWidth().Shrink(0).Padding(theme.Space12, theme.Space16).Gap(theme.Space10).
			BorderWidth(1, 0, 0, 0)
		if glassShell {
			footer.BorderWidth(0.5, 0, 0, 0).BorderColor(pal.Glass(false).SlabBorder)
		} else {
			footer.Background(pal.Paper).BorderColor(pal.Hairline)
		}
		footer.Children(func() {
			if notice != "" {
				noticeRow := ui.Row(ctx.Key("export-footer-notice")).FillWidth().Padding(theme.Space8, theme.Space12).Gap(theme.Space8).AlignItems(ui.Center)
				if glassShell {
					bui.GroupCardSurface(noticeRow.Column().AlignItems(ui.Start))
				} else {
					noticeRow.Radius(theme.RadiusMD).Background(pal.Selected).Border(1, ui.Transparent)
				}
				noticeRow.Children(func() {
					msg := ui.Text(ctx, notice).FontSize(theme.FontBody).TextColor(pal.Text).MinWidth(0)
					if glassShell {
						msg.FillWidth().MaxLines(2)
					} else {
						msg.Grow(1).SingleLine().Ellipsis("…")
					}
					if savedPath != "" {
						ctx.Key("export-reveal")
						rev := ui.ButtonBase(ctx).Shrink(0).Cursor(ui.CursorPointer).
							Label("export-reveal")
						bui.TactileCard(rev, rev.Hovered(), rev.Pressed(), false, false)
						rev.Children(func() {
							ui.Text(ctx, revealLabel()).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
						})
						bui.Probe(rev, "export-reveal")
						if rev.Clicked() {
							c.revealSaved()
						}
					}
				})
			}

			ui.Column(ctx.Key("export-footer-actions")).FillWidth().Gap(theme.Space8).Children(func() {
				c.renderSaveButton(ctx, pal, format, busy)
				ui.Row(ctx).FillWidth().AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					copyIcon := icons.Copy
					copyLbl := theme.Tr("复制", "Copy")
					if copied {
						copyIcon = icons.Check
						copyLbl = theme.Tr("已复制", "Copied")
					}
					copyBtn := renderFooterButton(ctx, pal, "export-copy", copyLbl, copyIcon, false, busy)
					if copyBtn.Clicked() {
						c.triggerCopy()
					}

					printBtn := renderFooterButton(ctx, pal, "export-print", theme.Tr("打印", "Print"), "", false, busy).
						Tooltip(theme.Tr("打印当前文档", "Print document"))
					if printBtn.Clicked() {
						c.triggerPrint()
					}
				})
			})
		})
	})
}

func renderOptionSection(ctx *ui.Context, pal theme.Palette, title string, content func()) {
	if theme.GlassShellEnabled() {
		card := bui.GroupCardSurface(ui.Column(ctx).FillWidth().Padding(theme.GlassGroupPadY, theme.Space12).Gap(theme.Space8))
		card.Children(func() {
			ui.Text(ctx, title).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
			content()
		})
		return
	}
	ui.Column(ctx).FillWidth().Gap(theme.Space8).Children(func() {
		ui.Text(ctx, title).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
		content()
	})
}

type segChoice struct {
	ID      string
	Label   string
	Badge   string
	Enabled bool
}

func renderExportSegmented(ctx *ui.Context, pal theme.Palette, id string, active int, items []segChoice) (int, bool) {
	cur := active
	opts := make([]bui.SegmentOption, len(items))
	for i, it := range items {
		opts[i] = bui.SegmentOption{
			ID:       it.ID,
			Label:    it.Label,
			Badge:    it.Badge,
			Disabled: !it.Enabled,
		}
	}
	segmentOpts := bui.SegmentedControlOptions{
		FillWidth:   true,
		TrackHeight: 38,
	}
	changed := bui.SegmentedControlWithOptions(ctx, id, &cur, opts, segmentOpts)
	return cur, changed
}

func (c *Controller) renderFormatBar(ctx *ui.Context, pal theme.Palette, current model.ExportFormat) {
	formats := []struct {
		fmt   model.ExportFormat
		label string
	}{
		{model.ExportPNG, "PNG"},
		{model.ExportPDF, "PDF"},
		{model.ExportDOCX, "Word"},
		{model.ExportMarkdown, "MD"},
		{model.ExportHTML, "HTML"},
	}
	activeIdx := 0
	items := make([]segChoice, len(formats))
	for i, f := range formats {
		if f.fmt == current {
			activeIdx = i
		}
		items[i] = segChoice{
			ID:      "export-fmt-" + string(f.fmt),
			Label:   f.label,
			Enabled: true,
		}
	}
	if cur, changed := renderExportSegmented(ctx, pal, "export-format", activeIdx, items); changed && cur >= 0 && cur < len(formats) {
		c.SetFormat(formats[cur].fmt)
	}
}

func (c *Controller) renderMonoChoices(ctx *ui.Context, pal theme.Palette, active bool) {
	c.mu.Lock()
	current := c.monoLayout.Normalized()
	c.mu.Unlock()
	name := ThemeLabel(model.ExportThemeMono)
	ui.Column(ctx.Key("export-mono")).FillWidth().Padding(theme.Space6).Gap(theme.Space4).
		Radius(theme.RadiusLG).Background(pal.Paper).Border(theme.GlassBorderWidth, pal.BtnBorder).Children(func() {
		ui.Row(ctx).FillWidth().AlignItems(ui.Center).PaddingX(theme.Space4).Children(func() {
			ui.Text(ctx, name).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).Grow(1).MinWidth(0)
			if active {
				icons.DrawAnimated(ctx.Key("mono-check"), icons.Check, theme.IconInline, pal.MinimalIconColors(pal.Text), false)
			}
		})
		ui.Row(ctx).FillWidth().Gap(theme.Space4).Children(func() {
			for _, layout := range []model.MonoLayout{model.MonoA, model.MonoB, model.MonoC} {
				selected := active && current == layout
				id := "export-style-mono-" + string(layout)
				btn := ui.ButtonBase(ctx.Key(id)).Column().Width(0).Grow(1).MinWidth(0).AlignItems(ui.Center).
					Padding(theme.Space4).Gap(theme.Space4).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).
					Role(ui.RoleRadio).AccessSelected(selected).Label(name + " " + string(layout))
				bui.ChoiceRowSurface(btn, selected, btn.Hovered(), btn.Pressed(), false)
				btn.Children(func() {
					ui.Box(ctx.Key("thumb")).FillWidth().Height(theme.ExportThemeThumbHeight).Draw(func(p *ui.Painter, r ui.Rect) {
						markdown.PaintMonoThumb(p, r, layout, theme.RadiusSM)
						border, weight := pal.Export().ChipBorder, float32(1)
						if selected {
							border, weight = pal.Text, 2
						}
						p.Stroke(ui.Rect{X: r.X + weight/2, Y: r.Y + weight/2, W: r.W - weight, H: r.H - weight}, border, theme.RadiusSM-weight/2, weight)
					})
					fg, bg := pal.TextSecondary, ui.Transparent
					if selected {
						fg, bg = pal.Paper, pal.Text
					}
					ui.Box(ctx).PaddingX(theme.Space8).Radius(theme.RadiusLG).Background(bg).Children(func() {
						ui.Text(ctx, string(layout)).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg)
					})
				})
				bui.Probe(btn, id)
				if btn.Clicked() {
					c.setPaper(model.ExportThemeMono, layout)
				}
			}
		})
	})
}

func (c *Controller) renderStyleGrid(ctx *ui.Context, pal theme.Palette, current model.ExportTheme, format model.ExportFormat) {
	items := ThemeGroup(current.IsDark())
	ui.Column(ctx).FillWidth().Gap(theme.Space8).Children(func() {
		if format == model.ExportPNG && len(items) > 0 && items[0] == model.ExportThemeMono {
			c.renderMonoChoices(ctx, pal, current == model.ExportThemeMono)
			items = items[1:]
		}
		for row := 0; row < len(items); row += 2 {
			ui.Row(ctx).FillWidth().Gap(theme.Space8).Children(func() {
				for col := 0; col < 2 && row+col < len(items); col++ {
					st := items[row+col]
					if c.renderSwatchCard(ctx, pal, st, st == current) {
						c.SetStyle(st)
					}
				}
			})
		}
	})
}

type exportThemeSelectionMatch struct{ ctrl *Controller }

func renderExportThemeSelectionPill(ctx *ui.Context, match any) ui.Element {
	g := theme.Ocean().Glass(false)
	return ui.Box(ctx.Key("selection-pill")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
		Radius(theme.RadiusMenuG).Background(g.ListSelectedBG).Border(theme.GlassBorderWidth, g.ListSelectedBorder).
		IgnoreInput(true).ZIndex(-1).Transition(bui.SelectionPillTransition(match))
}

func (c *Controller) renderSwatchCard(ctx *ui.Context, pal theme.Palette, st model.ExportTheme, selected bool) bool {
	spec := ThemeSpec(st)
	glassShell := theme.GlassShellEnabled()
	id := "export-style-" + string(st)
	ctx.Key(id)
	btn := ui.ButtonBase(ctx).Column().Grow(1).MinWidth(0).
		Padding(theme.Space6).Gap(theme.Space6).
		Radius(theme.RadiusLG).Cursor(ui.CursorPointer).
		Role(ui.RoleRadio).AccessSelected(selected).Label(spec.Label)
	if glassShell {
		btn.Width(0).MinHeight(theme.ExportThemeTileHeight)
	} else {
		btn.Height(theme.ExportThemeTileHeight)
	}

	hovered := btn.Hovered()
	pressed := btn.Pressed()
	bg, bd := pal.Paper, pal.BtnBorder
	fg := pal.TextSecondary
	if selected {
		bg, bd = pal.Selected, pal.SelectedBorder
		fg = pal.Text
	} else if pressed {
		bg = pal.Selected
		fg = pal.Text
	} else if hovered {
		bg = pal.Hover
		fg = pal.Text
	}
	slidePill := glassShell && selected && bui.SlidesSelection(ctx)
	thumbRadius := theme.RadiusSM
	if glassShell {
		thumbRadius = theme.RadiusMD
		if slidePill {
			btn.Radius(theme.RadiusMenuG)
		} else if selected {
			bui.GlassListSelectedSurface(btn).Radius(theme.RadiusMenuG)
		} else {
			bui.GlassControlSurface(btn, hovered, pressed, false).Radius(theme.RadiusMenuG)
		}
	} else {
		bui.AnimateSurfaceColors(btn, bg, bd, true)
	}
	bui.TactileCard(btn, hovered, pressed, selected, false)

	chipBorder := pal.Export().ChipBorder

	btn.Children(func() {
		ui.Box(ctx.Key("swatch-thumb")).FillWidth().Height(theme.ExportThemeThumbHeight).Shrink(0).
			Radius(thumbRadius).
			Draw(func(p *ui.Painter, r ui.Rect) {
				c.prewarmThemeThumbs(r.W, r.H)
				markdown.PaintThemeThumb(p, r, st, thumbRadius)
				p.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}, chipBorder, max(thumbRadius-0.5, 0), 1)
			})
		ui.Row(ctx.Key("swatch-footer")).FillWidth().PaddingX(theme.Space4).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space4).Children(func() {
			label := ui.Text(ctx.Key("swatch-label"), spec.Label).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).Grow(1).MinWidth(0)
			if glassShell {
				label.FixedLineHeight(theme.LineSmall).MaxLines(2)
			} else {
				label.SingleLine().Ellipsis("…")
			}
			if selected {
				icons.DrawAnimated(ctx.Key("swatch-check"), icons.Check, theme.IconInline, pal.MinimalIconColors(pal.Text), hovered || pressed)
			}
		})
		if slidePill {
			renderExportThemeSelectionPill(ctx, exportThemeSelectionMatch{ctrl: c})
		}
	})
	bui.Probe(btn, id)
	return btn.Clicked()
}

func renderSwitchRow(ctx *ui.Context, pal theme.Palette, id, label string, value *bool) bool {
	return renderSwitchRowDisabled(ctx, pal, id, label, value, false)
}

func renderSwitchRowDisabled(ctx *ui.Context, pal theme.Palette, id, label string, value *bool, disabled bool) bool {
	var changed bool
	ui.Row(ctx.Key("export-row-" + id)).FillWidth().Height(40).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		col := pal.Text
		if disabled {
			col = pal.TextSecondary
		}
		ui.Text(ctx, label).FontSize(theme.FontBody).TextColor(col).SingleLine()
		changed = bui.TogglePill(ctx, id, label, value, disabled)
	})
	return changed
}

func (c *Controller) renderWatermarkInput(ctx *ui.Context, text string) {
	next := text
	focused := false
	ui.Box(ctx).FillWidth().Padding(0, 0, theme.Space10, 0).Children(func() {
		frame, in := bui.TextInput(ctx, &next, bui.TextInputOptions{
			ID:          "export-watermark-text",
			Placeholder: "cooool.top",
		})
		frame.FillWidth()
		focused = in.Focused()
	})
	if focused {
		c.mu.Lock()
		c.inputFocused = true
		c.mu.Unlock()
	}
	if next != text {
		c.SetWatermarkText(next)
	}
}

func (c *Controller) renderAIDecoPrompt(ctx *ui.Context, pal theme.Palette, loading bool, errMsg string, hint string) {
	next := hint
	regen := false
	focused := false
	ui.Column(ctx).FillWidth().Padding(0, 0, theme.Space10, 0).Gap(theme.Space8).Children(func() {
		ui.Row(ctx).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			frame, in := bui.TextInput(ctx, &next, bui.TextInputOptions{
				ID:          "export-ai-hint",
				Placeholder: theme.Tr("想怎么改？留空按默认", "Any request? Blank uses default"),
			})
			frame.Grow(1).MinWidth(0)
			focused = in.Focused()
			if in.Submitted() && !loading {
				regen = true
			}
			z := float32(0)
			btn := bui.ActionButtonWithOptions(ctx, bui.ActionButtonOptions{
				ID:               "export-ai-regen",
				Label:            theme.Tr("重新生成", "Regenerate"),
				Style:            bui.ButtonSecondary,
				Loading:          loading,
				Disabled:         loading,
				Height:           theme.InputHeight,
				Pill:             true,
				Shrink:           &z,
				SecondaryShellBG: true,
			})
			if btn.Clicked() && !loading {
				regen = true
			}
		})
		if loading {
			ui.Text(ctx, theme.Tr("生成中…", "Generating…")).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Accent).SingleLine()
		} else if errMsg != "" {
			ui.Text(ctx, errMsg).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
		}
	})
	if focused {
		c.mu.Lock()
		c.inputFocused = true
		c.mu.Unlock()
	}
	if next != hint || regen {
		c.mu.Lock()
		c.aiHint = next
		if regen {
			c.regenerateAIDecoLocked()
		}
		c.mu.Unlock()
		c.notifyRedraw()
	}
}

func renderFooterButton(ctx *ui.Context, pal theme.Palette, id, label string, glyph icons.Icon, primary, disabled bool) ui.Element {
	style := bui.ButtonSecondary
	if primary {
		style = bui.ButtonPrimary
	}
	var leading *icons.Icon
	if glyph != "" {
		g := glyph
		leading = &g
	}
	padX := theme.Space16
	if theme.GlassShellEnabled() {
		padX = theme.Space12
	}
	return bui.ActionButtonWithOptions(ctx, bui.ActionButtonOptions{
		ID:                 id,
		Label:              label,
		AccessibilityLabel: id,
		Leading:            leading,
		Style:              style,
		Disabled:           disabled,
		Height:             38,
		PaddingX:           padX,
		Grow:               1,
		SecondaryShellBG:   true,
	})
}

func isSupportedFormat(f model.ExportFormat) bool {
	switch f {
	case model.ExportPNG, model.ExportPDF, model.ExportDOCX, model.ExportMarkdown, model.ExportHTML, model.ExportZIP:
		return true
	default:
		return false
	}
}

func formatSupportsWatermark(f model.ExportFormat) bool {
	return f != model.ExportMarkdown && f != model.ExportZIP
}

func formatSupportsAIDeco(f model.ExportFormat) bool {
	return f == model.ExportPNG || f == model.ExportHTML
}

func exportExtension(f model.ExportFormat) string {
	switch f {
	case model.ExportPNG:
		return "png"
	case model.ExportPDF:
		return "pdf"
	case model.ExportDOCX:
		return "docx"
	case model.ExportHTML:
		return "html"
	case model.ExportZIP:
		return "zip"
	default:
		return "md"
	}
}

func saveButtonLabel(f model.ExportFormat) string {
	switch f {
	case model.ExportPNG:
		return theme.Tr("保存 PNG", "Save PNG")
	case model.ExportPDF:
		return theme.Tr("保存 PDF", "Save PDF")
	case model.ExportDOCX:
		return theme.Tr("保存 Word", "Save Word")
	case model.ExportHTML:
		return theme.Tr("保存 HTML", "Save HTML")
	case model.ExportZIP:
		return theme.Tr("保存 ZIP", "Save ZIP")
	default:
		return theme.Tr("保存 Markdown", "Save Markdown")
	}
}

func revealLabel() string {
	if theme.IsMacOS() {
		return theme.Tr("在访达中显示", "Reveal in Finder")
	}
	return theme.Tr("在文件管理器中显示", "Show in File Manager")
}

type exportSizeKey struct {
	rev, epoch uint64
	format     model.ExportFormat
}

type exportMetrics struct{ words, reading, size string }

func (c *Controller) currentSizeKeyLocked() exportSizeKey {
	return exportSizeKey{c.exportDataRev, c.previewFontEpoch, c.format}
}

// Explicit changes to the document or export options cancel any pending save.
// A background font or decoration refresh only restarts sizing.
func (c *Controller) invalidateExportLocked() {
	c.exportDataRev++
	c.clearExportsLocked()
	c.pngSave = pngSaveState{}
}

func (c *Controller) syncSizeKeyLocked() {
	key := c.currentSizeKeyLocked()
	if key != c.sizeKey {
		if c.sizeCancel != nil {
			c.sizeCancel()
		}
		c.sizeKey, c.sizeLabel = key, ""
		c.pngSave = pngSaveState{pending: c.pngSave.pending}
	}
}

func (c *Controller) metricsLocked() exportMetrics {
	c.syncSizeKeyLocked()
	key := c.sizeKey
	// Start the PNG as soon as its first visible strip is ready. Remaining
	// preview strips can paint in parallel using the same measured page.
	if c.sizeLabel == "" && !c.sizeRunning && !c.watermarkPendingSave && !c.actionRunning && c.activeDocLocked() != nil &&
		(!c.previewRunning || c.format == model.ExportPNG && c.currentPNGPageLocked() != nil) {
		c.sizeRunning = true
		if c.format == model.ExportPNG {
			go c.measureExportSize(key)
		} else {
			time.AfterFunc(350*time.Millisecond, func() { c.measureExportSize(key) })
		}
	}
	words := fmt.Sprintf(theme.Tr("%s 字", "%s words"), fmtInt(c.wordCount))
	if c.wordCount == 1 {
		words = theme.Tr("1 字", "1 word")
	}
	minutes := (c.wordCount + 239) / 240
	size := c.sizeLabel
	if c.pngSave.small {
		size = c.pngSave.smallLabel
	}
	if size == "" {
		size = theme.Tr("计算中…", "Sizing…")
	}
	return exportMetrics{words, fmt.Sprintf(theme.Tr("阅读约 %d 分钟", "~%d min read"), minutes), size}
}

// Only one background encode may run at a time. Discard stale results and
// let the next redraw schedule the latest options after rapid edits.
func (c *Controller) measureExportSize(key exportSizeKey) {
	c.mu.Lock()
	defer func() {
		c.sizeRunning = false
		c.sizeCancel = nil
		c.mu.Unlock()
		c.notifyRedraw()
	}()
	current := func() bool { return c.open && key == c.sizeKey && key == c.currentSizeKeyLocked() }
	if !current() || c.actionRunning {
		return
	}
	req := c.requestLocked()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.sizeCancel = cancel
	c.mu.Unlock()
	data, err := c.exportBytesContext(ctx, req, req.format)
	c.mu.Lock()
	if !current() || ctx.Err() != nil {
		return
	}
	if err != nil {
		c.sizeLabel = "—"
		return
	}
	n := len(data)
	c.sizeLabel = exportSizeLabel(req.format, n)
	if req.format != model.ExportPNG || n <= largePNGBytes {
		return
	}

	// Publish the original immediately. Its encoded bytes can already be
	// saved while the smaller alternative is rendered in the background.
	c.pngSave.large = true
	c.mu.Unlock()
	c.notifyRedraw()
	req.smallPNG = true
	small, err := c.exportBytesContext(ctx, req, req.format)
	c.mu.Lock()
	if !current() || ctx.Err() != nil {
		return
	}
	if err != nil || len(small) >= n {
		c.pngSave.smallFailed = true
		return
	}
	c.pngSave.smallLabel = exportSizeLabel(req.format, len(small))
}

func (m exportMetrics) width(ctx *ui.Context) float32 {
	w := float32(4*theme.Space6 + 2*theme.Space8)
	for _, label := range []string{m.words, m.reading, m.size} {
		tw, _ := ctx.MeasureText(0, ui.Span{Text: label, Size: theme.FontSmall, Weight: theme.WeightControl})
		w += tw
	}
	return w
}

func (m exportMetrics) render(ctx *ui.Context, pal theme.Palette) {
	ui.Row(ctx).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
		bui.SemanticTag(ctx, bui.TagOptions{Label: m.words, Tone: bui.TagNeutral, Compact: true, Pill: true})
		ui.Text(ctx, m.reading).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
		bui.SemanticTag(ctx, bui.TagOptions{Label: m.size, Tone: bui.TagNeutral, Compact: true, Pill: true})
	})
}

func fmtInt(n int) string {
	if n < 0 {
		n = 0
	}
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return string(out)
}

func suggestedExportFilename(title string, format model.ExportFormat) string {
	var clean strings.Builder
	for _, ch := range title {
		if ch < 0x20 || strings.ContainsRune(`/\:*?"<>|`, ch) {
			clean.WriteByte('-')
		} else {
			clean.WriteRune(ch)
		}
	}
	stem := strings.Trim(clean.String(), " \t\r\n.")
	if len(stem) > 180 {
		b := make([]byte, 0, 180)
		for _, ch := range stem {
			s := string(ch)
			if len(b)+len(s) > 180 {
				break
			}
			b = append(b, s...)
		}
		stem = strings.TrimRight(string(b), " \t\r\n.")
	}
	if stem == "" {
		stem = theme.Tr("未命名", "Untitled")
	}
	base := strings.ToUpper(strings.TrimSpace(strings.SplitN(stem, ".", 2)[0]))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CLOCK$":
		stem = "_" + stem
	default:
		if (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && len(base) == 4 && base[3] >= '1' && base[3] <= '9' {
			stem = "_" + stem
		}
	}
	return stem + "." + exportExtension(format)
}
