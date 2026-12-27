package app

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/office"
	"block/internal/pdf"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// TitlebarSurfaceKind mirrors thinkly-fast's TitlebarSurface enum.
type TitlebarSurfaceKind uint8

const (
	SurfaceEmpty TitlebarSurfaceKind = iota
	SurfaceNote
	SurfaceImagePreview
	SurfaceSVG
	SurfaceHTML
	SurfaceCode
	SurfaceBlocked
	SurfaceMediaPreview
)

// TabSurface stores per-tab state for non-Markdown open files (raster images, SVG, HTML, media/PDF, code/text, or blocked).
type TabSurface struct {
	Path                 string
	Kind                 model.OpenKind
	Source               model.SourceFile
	HasSource            bool
	IsSVG                bool
	IsHTML               bool
	IsVideo              bool
	IsAudio              bool
	IsPDF                bool
	inlinePDF            bool
	inlineNotePath       string
	inlineEmbedKey       string
	PluginViewerPluginID string
	PluginViewerID       string
	PluginViewerEditable bool
	PluginViewerDirty    atomic.Bool
	SavedText            string
	DiskFingerprint      int64
	FileSize             int64
	BlockedReason        string
	uncertainEncoding    bool
	StatusMsg            string
	GetBinding           func() (model.VerifiedFileTarget, bool)
	OnSavedIdentity      func(newInfo os.FileInfo, newID string)
	pluginMenu           func(*ui.Menu)
	pluginEditSource     string

	SVGShowSource  bool
	HTMLShowSource bool
	HTMLPreviewRev uint64
	Zoom           float32
	ZoomFitMode    bool

	imgMu        sync.Mutex
	PreviewBytes []byte
	ImgSrc       ui.ImageSource
	ImgLoaded    bool
	ImgLoading   bool
	ImgErr       string
	OnRedraw     func()
	OnNotify     func(msg, kind string)
	svgMu        sync.Mutex
	svgParseGen  uint64
	SVGSrc       *ui.SVG
	SVGText      string
	SVGParsed    bool

	// FitScale is the scale Fit mode drew the preview at in the last frame,
	// shown as the titlebar zoom percentage.
	FitScale float32

	videoPlayer *ui.VideoPlayer
	videoCtrl   bui.VideoControlState
	videoFailed bool
	videoFill   bool
	// videoTheater is the tab player's true fullscreen mode.
	videoTheater bui.VideoTheaterState
	// videoCover is the poster frame shown before playback first starts; guarded by imgMu.
	videoCover      ui.ImageSource
	videoCoverAsked bool
	// videoPrev and videoNext are the neighbouring videos of the folder; guarded by imgMu.
	videoPrev, videoNext string
	videoSiblingsAsked   bool
	// OnOpenSiblingVideo swaps this tab over to another video of the folder.
	OnOpenSiblingVideo        func(from *TabSurface, path string)
	OnConvertWorkbook         func(path string, data []byte)
	OnFormatCopy              func(*TabSurface, string)
	converterHelp, converting bool
	OnConvertOffice           func(path string, data []byte)
	// GetVideoPrefs / OnVideoPrefsChanged persist default video playback preferences.
	GetVideoPrefs       func() (volume float64, hasVolume bool, muted bool, rate float64, fill bool)
	OnVideoPrefsChanged func(volume float64, muted bool, rate float64, fill bool)
	videoPrefInit       bool
	lastPrefVol         float64
	lastPrefMuted       bool
	lastPrefRate        float64
	lastPrefFill        bool
	// videoStart is applied to the next player this tab opens.
	videoStart         videoStartState
	videoResumeChecked bool
	videoProgressAt    time.Time
	videoWasPlaying    bool
	// videoOpenPos is where the open player started; videoMoved turns true once it has left there,
	// and only then is its position worth writing down.
	videoOpenPos time.Duration
	videoMoved   bool

	pdf            pdfViewerState
	book           *workbookView
	office         *officeView
	csv            *csvView
	structureView  *structureView
	mermaid        *mermaidView
	changes        *patchView
	showFileSource bool

	code             *codeed.State
	onSaveStatus     func(string)
	codeVersion      uint64
	codeLangGen      uint64
	longLineWrap     *bool // tab-local choice while the source contains very long lines
	statVersion      uint64
	statCharacters   int
	statLines        int
	scrollbars       bui.EditorScrollbars
	tabArrows        bui.EditorTabWhitespace
	findOpen         bool
	focusPending     bool
	shortcutsAllowed bool
	saveState        sourceSaveState
}

// NewTabSurface constructs a TabSurface from a ClassifiedFile.
func NewTabSurface(path string, cf model.ClassifiedFile) *TabSurface {
	return newTabSurfaceOpts(path, cf, false)
}

// NewTabSurfacePreloaded constructs a TabSurface from an already-verified and
// classified file without performing any fallback filesystem I/O on the UI thread.
func NewTabSurfacePreloaded(path string, cf model.ClassifiedFile) *TabSurface {
	return newTabSurfaceOpts(path, cf, true)
}

var htmlPreviewRevCounter atomic.Uint64

func nextHTMLPreviewRev() uint64 {
	return htmlPreviewRevCounter.Add(1)
}

// BumpHTMLPreviewRev advances this HTML surface's preview revision so the WebView reloads.
func (s *TabSurface) BumpHTMLPreviewRev() {
	if s == nil {
		return
	}
	s.HTMLPreviewRev = nextHTMLPreviewRev()
}

func newTabSurfaceOpts(path string, cf model.ClassifiedFile, preloaded bool) *TabSurface {
	var src model.SourceFile
	hasSource := cf.Source != nil
	if hasSource {
		src = *cf.Source
		if !src.ReadOnly && !src.Lightweight {
			if _, tag := plugins.ResolveCodeLanguageForFile(path); tag != "" {
				src.Language = tag
			}
		}
	}
	isSVG := files.IsSVGPath(path) || src.SVG
	isHTML := files.IsHTMLPath(path) || src.HTML || strings.EqualFold(src.Language, "html")
	if src.Lightweight {
		isSVG, isHTML = false, false
	}
	isVideo := files.IsVideoPath(path)
	isAudio := files.IsAudioPath(path)
	isPDF := files.IsPDFPath(path)
	var pluginViewerPluginID, pluginViewerID string
	var pluginViewerEditable bool
	spec, matched := files.MatchPath(path)
	if matched && spec.RendererKind == files.RendererPluginViewer {
		pluginViewerPluginID = spec.PluginID
		pluginViewerID = spec.ViewerID
		pluginViewerEditable = spec.Editable
	}
	nativeTable := matched && len(spec.TableSeparator) == 1 && hasSource && cf.Kind == model.OpenKindSource && !src.BinaryPlist
	if nativeTable {
		src.ReadOnly = src.ReadOnly || !spec.Editable
		isHTML, isSVG = false, false
	}
	fileSize := cf.RawSize
	if fileSize == 0 {
		switch {
		case hasSource:
			fileSize = int64(len(src.Text))
		case len(cf.PreviewBytes) > 0:
			fileSize = int64(len(cf.PreviewBytes))
		case !preloaded:
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				fileSize = info.Size()
			}
		}
	}
	diskFP := src.DiskFingerprint
	if hasSource && !src.ReadOnly && diskFP == 0 {
		diskFP = files.SourceTextFingerprint(src.Text, src.BOM, src.Encoding)
	}
	savedText := src.Text
	if src.ReadOnly {
		savedText = ""
	}
	var previewBytes []byte
	if !isSVG && !isHTML && !isVideo && !isAudio && !isPDF && len(cf.PreviewBytes) > 0 {
		previewBytes = cf.PreviewBytes
	}
	var htmlRev uint64
	if isHTML || isSVG || isVideo || isAudio || isPDF || pluginViewerID != "" {
		htmlRev = nextHTMLPreviewRev()
	}
	s := &TabSurface{
		Path:                 path,
		Kind:                 cf.Kind,
		Source:               src,
		HasSource:            hasSource,
		IsSVG:                isSVG,
		IsHTML:               isHTML,
		IsVideo:              isVideo,
		IsAudio:              isAudio,
		IsPDF:                isPDF,
		PluginViewerPluginID: pluginViewerPluginID,
		PluginViewerID:       pluginViewerID,
		PluginViewerEditable: pluginViewerEditable,
		HTMLPreviewRev:       htmlRev,
		SavedText:            savedText,
		DiskFingerprint:      diskFP,
		FileSize:             fileSize,
		BlockedReason:        cf.Reason,
		uncertainEncoding:    cf.UncertainEncoding,
		Zoom:                 1.0,
		ZoomFitMode:          true,
		PreviewBytes:         previewBytes,
	}
	if nativeTable {
		s.csv = &csvView{separator: spec.TableSeparator[0], fixedSeparator: true}
	} else if hasSource && cf.Kind == model.OpenKindSource && !isHTML && !isSVG && pluginViewerID == "" {
		s.csv = newCSVView(path)
		s.structureView = newStructureView(path)
		switch strings.ToLower(filepath.Ext(path)) {
		case ".mmd", ".mermaid":
			s.mermaid = &mermaidView{}
		case ".diff", ".patch":
			s.changes = &patchView{}
		}
	}
	if cf.Kind == model.OpenKindPreview && pluginViewerID == "" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".docx", ".pptx", ".doc", ".ppt":
			if err := s.loadOffice(); err != nil {
				s.DiskFingerprint = files.TextFingerprint(string(previewBytes), false)
				s.Kind = model.OpenKindBlocked
				s.PreviewBytes = nil
				s.BlockedReason = theme.Tr("无法完整打开此 Office 文件。请用默认应用检查文件是否损坏、加密或过大。", "Cannot read the complete Office file. Check for damage, encryption or size limits in the default app.")
				if err == office.ErrNoSlideText {
					s.BlockedReason = theme.Tr("未提取到幻灯片文字。请用默认应用查看原始画面。", "No slide text found. Use the default app to view the original slides.")
				}
			}
			return s
		}
	}
	if ext := strings.ToLower(filepath.Ext(path)); cf.Kind == model.OpenKindPreview && pluginViewerID == "" && (ext == ".xlsx" || ext == ".xls") {
		if err := s.loadWorkbook(); err != nil {
			s.DiskFingerprint = files.TextFingerprint(string(previewBytes), false)
			s.book, s.PreviewBytes = nil, nil
			s.Kind = model.OpenKindBlocked
			s.BlockedReason = theme.Tr("无法完整打开工作簿，请用默认应用检查。", "Cannot open the complete workbook. Check it in the default app.")
		}
		return s
	}
	s.restoreViewState()
	if isSVG {
		if !hasSource {
			if len(cf.PreviewBytes) > 0 {
				s.Source.Text = string(cf.PreviewBytes)
			} else if !preloaded && cf.Kind == model.OpenKindPreview && (cf.RawSize == 0 || cf.RawSize <= files.PreviewLimit) {
				if raw, over, err := files.ReadBoundedRegular(path, files.PreviewLimit); err == nil && !over {
					s.Source.Text = string(raw)
				}
			}
		}
		if len(s.Source.Text) <= svgAsyncParseThreshold {
			s.reparseSVG()
		}
	}
	return s
}

const svgAsyncParseThreshold = 64 * 1024

func (s *TabSurface) reparseSVG() {
	text := s.Source.Text
	s.svgMu.Lock()
	if s.SVGParsed && s.SVGText == text {
		s.svgMu.Unlock()
		return
	}
	s.svgParseGen++
	gen := s.svgParseGen
	s.SVGParsed = true
	s.SVGText = text
	onRedraw := s.OnRedraw
	if len(text) > svgAsyncParseThreshold && onRedraw != nil && !testing.Testing() && !bui.IsProbeEnabled() {
		s.svgMu.Unlock()
		go func(raw string, myGen uint64) {
			parsed, err := ui.ParseSVG([]byte(raw))
			s.svgMu.Lock()
			if s.svgParseGen == myGen {
				if err == nil {
					s.SVGSrc = parsed
				} else {
					s.SVGSrc = nil
				}
			}
			s.svgMu.Unlock()
			onRedraw()
		}(text, gen)
		return
	}
	s.svgMu.Unlock()

	parsed, err := ui.ParseSVG([]byte(text))
	s.svgMu.Lock()
	if s.svgParseGen == gen {
		if err == nil {
			s.SVGSrc = parsed
		} else {
			s.SVGSrc = nil
		}
	}
	s.svgMu.Unlock()
}

func (s *TabSurface) ensureImageLoaded() {
	s.imgMu.Lock()
	if s.ImgLoaded || s.ImgLoading {
		s.imgMu.Unlock()
		return
	}
	onRedraw := s.OnRedraw
	path := s.Path
	preBytes := s.PreviewBytes
	loadImage := func() (ui.ImageSource, string) {
		raw := preBytes
		if len(raw) == 0 {
			var over bool
			var err error
			raw, over, err = files.ReadBoundedRegular(path, files.PreviewLimit)
			if err != nil {
				return nil, err.Error()
			}
			if over {
				return nil, theme.Tr("文件超过预览大小上限", "File exceeds preview size limit")
			}
		}
		decoded, decErr := decodePreviewImage(raw)
		if decErr != nil {
			return nil, decErr.Error()
		}
		return decoded, ""
	}
	if onRedraw != nil && !testing.Testing() && !bui.IsProbeEnabled() {
		s.ImgLoading = true
		s.imgMu.Unlock()
		go func() {
			src, errStr := loadImage()
			s.imgMu.Lock()
			s.ImgLoading = false
			s.ImgLoaded = true
			s.ImgSrc = src
			s.ImgErr = errStr
			s.PreviewBytes = nil
			s.imgMu.Unlock()
			onRedraw()
		}()
		return
	}
	s.ImgLoaded = true
	s.imgMu.Unlock()

	src, errStr := loadImage()
	s.imgMu.Lock()
	s.ImgSrc = src
	s.ImgErr = errStr
	s.PreviewBytes = nil
	s.imgMu.Unlock()
}

// IsPluginViewer reports whether this surface is handled by a plugin file viewer.
func (s *TabSurface) IsPluginViewer() bool {
	return s != nil && s.PluginViewerPluginID != "" && s.PluginViewerID != ""
}

// UsesWebViewPreview reports whether this surface renders its preview inside a WebView.
func (s *TabSurface) UsesWebViewPreview() bool {
	if s == nil || s.Kind == model.OpenKindBlocked || s.book != nil || s.office != nil {
		return false
	}
	if s.IsPluginViewer() {
		return true
	}
	if s.IsHTML {
		return !s.HTMLShowSource || !s.HasSource
	}
	if s.IsVideo {
		return false
	}
	if s.IsPDF {
		return !pdf.NativeSupported()
	}
	if s.IsAudio {
		return true
	}
	if s.IsSVG {
		return !s.SVGShowSource || !s.HasSource
	}
	if s.Kind == model.OpenKindPreview {
		return files.IsAnimatedImagePath(s.Path) || s.FileSize > 4*1024*1024
	}
	return false
}

// TitlebarSurface maps this tab surface to its contextual titlebar tool set.
func (s *TabSurface) TitlebarSurface() TitlebarSurfaceKind {
	if s == nil {
		return SurfaceEmpty
	}
	switch s.Kind {
	case model.OpenKindBlocked:
		return SurfaceBlocked
	case model.OpenKindPreview:
		if s.IsPluginViewer() || s.IsVideo || s.IsAudio || s.IsPDF || s.book != nil || s.office != nil {
			return SurfaceMediaPreview
		}
		if s.IsSVG {
			return SurfaceSVG
		}
		if s.IsHTML {
			return SurfaceHTML
		}
		return SurfaceImagePreview
	case model.OpenKindSource:
		if s.IsSVG {
			return SurfaceSVG
		}
		if s.IsHTML {
			return SurfaceHTML
		}
		return SurfaceCode
	default:
		return SurfaceNote
	}
}

// IsEditableSource reports whether this surface carries editable text source.
func (s *TabSurface) IsEditableSource() bool {
	if s == nil || s.Source.ReadOnly {
		return false
	}
	return s.HasSource && (s.Kind == model.OpenKindSource || (s.Kind == model.OpenKindPreview && (s.IsSVG || s.IsHTML)))
}

// ShowsSource reports whether the surface currently displays its code editor
// rather than a preview.
func (s *TabSurface) ShowsSource() bool {
	switch {
	case s == nil || !s.HasSource || s.Kind == model.OpenKindBlocked:
		return false
	case s.IsSVG:
		return s.SVGShowSource
	case s.hasFilePreview():
		return s.showFileSource
	case s.IsHTML:
		return s.HTMLShowSource
	default:
		return s.Kind == model.OpenKindSource
	}
}

// IsDirty reports whether an editable source surface differs from its saved disk text.
func (s *TabSurface) IsDirty() bool {
	if s != nil && s.office != nil {
		return s.office.dirty.Load()
	}
	if s != nil && s.IsPluginViewer() {
		return s.PluginViewerDirty.Load()
	}
	if s == nil || (s.book == nil && !s.IsEditableSource()) {
		return false
	}
	// Callers may hold Workspace.mu, so a finished save is never applied here:
	// until the UI applies it, the surface simply counts as dirty.
	if s.csv != nil && s.csv.dirty.Load() {
		return true
	}
	if s.hasUnsettledSave() {
		return true
	}
	if s.code != nil && s.code.Buffer != nil {
		return s.code.Buffer.Modified()
	}
	if len(s.Source.Text) != len(s.SavedText) {
		return true
	}
	return s.Source.Text != s.SavedText
}

// ZoomPctString returns the formatted zoom percentage (e.g. "100%").
func (s *TabSurface) ZoomPctString() string {
	if s == nil || s.Zoom <= 0 {
		return "100%"
	}
	z := s.Zoom
	if s.ZoomFitMode && s.FitScale > 0 {
		z = s.FitScale
	}
	return fmt.Sprintf("%d%%", int(z*100+0.5))
}

// previewCaptionH is the height of the caption row (filename + dimensions badge)
// under an image preview plus the gap above it.
const (
	previewCaptionH    float32 = 20 + theme.Space10
	previewCaptionMinW float32 = 160
)

// previewStageSize returns the preview stage's own size from the previous frame:
// the pane between the sidebar and any side panels, not the whole window. Before
// the first layout it falls back to the window size.
func previewStageSize(c *ui.Context, stage ui.Element) (float32, float32) {
	if b := stage.LayoutBounds(); b.W > 0 && b.H > 0 {
		return b.W, b.H
	}
	return c.Size()
}

// fitPreviewScale returns the scale that fits an iw×ih preview inside a stage of
// stageW×stageH (padded by Space24, inside a card padded by cardPad with a 1px
// border, above a caption of captionH). Fit only shrinks, never enlarges.
func fitPreviewScale(iw, ih, stageW, stageH, cardPad, captionH float32) float32 {
	if iw <= 0 || ih <= 0 {
		return 1
	}
	chrome := 2*theme.Space24 + 2*(cardPad+1)
	availW := max(stageW-chrome, 1)
	availH := max(stageH-chrome-captionH, 1)
	return min(float32(1), min(availW/iw, availH/ih))
}

// ZoomStep multiplies preview zoom and exits Fit mode.
func (s *TabSurface) ZoomStep(factor float32) {
	if s == nil {
		return
	}
	if s.IsPDF && pdf.NativeSupported() {
		base := s.pdf.lastScale
		if base <= 0 {
			base = s.Zoom
		}
		if base <= 0 {
			base = 1.0
		}
		s.setPDFZoomManual(base * factor)
		return
	}
	base := s.Zoom
	if s.ZoomFitMode && s.FitScale > 0 {
		base = s.FitScale
	}
	z := base * factor
	if z < 0.1 {
		z = 0.1
	}
	if z > 8.0 {
		z = 8.0
	}
	s.Zoom = z
	s.ZoomFitMode = false
	s.persistViewState()
}

// ZoomActual resets zoom to 100% (1:1).
func (s *TabSurface) ZoomActual() {
	if s == nil {
		return
	}
	if s.IsPDF && pdf.NativeSupported() {
		s.setPDFZoomManual(1.0)
		return
	}
	s.Zoom = 1.0
	s.ZoomFitMode = false
	s.persistViewState()
}

// ZoomFit enables Fit-to-viewport mode.
func (s *TabSurface) ZoomFit() {
	if s == nil {
		return
	}
	if s.IsPDF && pdf.NativeSupported() {
		s.setPDFZoomFit(pdfZoomFitWidth)
		return
	}
	s.Zoom = 1.0
	s.ZoomFitMode = true
	s.persistViewState()
}

func pdfZoomModeString(m pdfZoomMode) string {
	switch m {
	case pdfZoomFitPage:
		return "fit_page"
	case pdfZoomManual:
		return "manual"
	default:
		return "fit_width"
	}
}

func parsePDFZoomMode(raw string) pdfZoomMode {
	switch strings.TrimSpace(raw) {
	case "fit_page":
		return pdfZoomFitPage
	case "manual":
		return pdfZoomManual
	default:
		return pdfZoomFitWidth
	}
}

func (s *TabSurface) restoreViewState() {
	if s == nil {
		return
	}
	if s.inlinePDF {
		if strings.TrimSpace(s.inlineNotePath) == "" || strings.TrimSpace(s.inlineEmbedKey) == "" {
			return
		}
		ev, ok := files.GetNoteViewState(s.inlineNotePath).Embeds[s.inlineEmbedKey]
		if !ok {
			return
		}
		mode := parsePDFZoomMode(ev.PDFZoom)
		s.pdf.zoomMode = mode
		if mode == pdfZoomManual && ev.PDFScale > 0 {
			z := min(max(ev.PDFScale, pdfMinZoom), pdfMaxZoom)
			s.Zoom = z
			s.ZoomFitMode = false
			s.pdf.lastScale = z
			s.FitScale = z
		} else {
			s.Zoom = 1.0
			s.ZoomFitMode = true
		}
		if ev.PDFPage > 0 {
			s.pdf.currentPage = ev.PDFPage
			s.pdf.restorePage = ev.PDFPage
			s.pdf.hasRestorePage = true
		}
		if ev.PDFScroll > 0 {
			s.pdf.restoreScrollY = ev.PDFScroll
			s.pdf.hasRestoreScroll = true
		}
		s.pdf.lastSavedPage = s.pdf.currentPage
		s.pdf.lastSavedScrollY = ev.PDFScroll
		s.pdf.lastSavedZoom = ev.PDFZoom
		s.pdf.lastSavedScale = s.Zoom
		return
	}
	if strings.TrimSpace(s.Path) == "" {
		return
	}
	nv := files.GetNoteViewState(s.Path)
	if s.hasFilePreview() {
		s.showFileSource = nv.SourceMode
	}
	if s.IsHTML && s.HasSource {
		s.HTMLShowSource = nv.SourceMode
	}
	if s.IsSVG && s.HasSource {
		s.SVGShowSource = nv.SourceMode
	}
	if s.IsPDF {
		mode := parsePDFZoomMode(nv.PDFZoomMode)
		s.pdf.zoomMode = mode
		if mode == pdfZoomManual && nv.Zoom > 0 {
			z := min(max(nv.Zoom, pdfMinZoom), pdfMaxZoom)
			s.Zoom = z
			s.ZoomFitMode = false
			s.pdf.lastScale = z
			s.FitScale = z
		} else {
			s.Zoom = 1.0
			s.ZoomFitMode = true
		}
		if nv.PDFPage > 0 {
			s.pdf.currentPage = nv.PDFPage
			s.pdf.restorePage = nv.PDFPage
			s.pdf.hasRestorePage = true
		}
		if nv.PDFScroll > 0 {
			s.pdf.restoreScrollY = nv.PDFScroll
			s.pdf.hasRestoreScroll = true
		}
		s.pdf.lastSavedPage = s.pdf.currentPage
		s.pdf.lastSavedScrollY = nv.PDFScroll
		s.pdf.lastSavedZoom = nv.PDFZoomMode
		s.pdf.lastSavedScale = s.Zoom
		return
	}
	if nv.Zoom > 0 {
		s.Zoom = min(max(nv.Zoom, 0.1), 8.0)
	}
	if nv.ZoomFit != nil {
		s.ZoomFitMode = *nv.ZoomFit
	}
}

func (s *TabSurface) persistViewState() {
	if s == nil {
		return
	}
	if s.inlinePDF {
		if strings.TrimSpace(s.inlineNotePath) == "" || strings.TrimSpace(s.inlineEmbedKey) == "" {
			return
		}
		notePath := s.inlineNotePath
		embedKey := s.inlineEmbedKey
		pdfPage := s.pdf.currentPage
		if s.pdf.hasRestorePage {
			pdfPage = s.pdf.restorePage
		}
		pdfPage = max(pdfPage, 0)
		pdfScroll := s.pdf.scroll.Y
		if s.pdf.hasRestoreScroll {
			pdfScroll = s.pdf.restoreScrollY
		}
		pdfScroll = max(pdfScroll, 0)
		pdfZoomModeStr := pdfZoomModeString(s.pdf.zoomMode)
		pdfScale := s.Zoom
		files.UpdateNoteViewState(notePath, func(nv *files.NoteViewState) {
			if nv.Embeds == nil {
				nv.Embeds = make(map[string]files.EmbedViewState)
			}
			ev := nv.Embeds[embedKey]
			ev.PDFPage = pdfPage
			ev.PDFScroll = pdfScroll
			if pdfZoomModeStr == "fit_width" {
				ev.PDFZoom = ""
				ev.PDFScale = 0
			} else {
				ev.PDFZoom = pdfZoomModeStr
				if pdfZoomModeStr == "manual" {
					ev.PDFScale = pdfScale
				} else {
					ev.PDFScale = 0
				}
			}
			nv.Embeds[embedKey] = ev
		})
		return
	}
	if strings.TrimSpace(s.Path) == "" {
		return
	}
	if s.IsVideo || s.IsAudio {
		return
	}
	path := s.Path
	isHTML, hasSource, htmlSrc := s.IsHTML, s.HasSource, s.HTMLShowSource
	isSVG, svgSrc := s.IsSVG, s.SVGShowSource
	hasPreview, fileSrc := s.hasFilePreview(), s.showFileSource
	isPDF := s.IsPDF
	zoom, zoomFit := s.Zoom, s.ZoomFitMode
	pdfPage := s.pdf.currentPage
	if s.pdf.hasRestorePage {
		pdfPage = s.pdf.restorePage
	}
	pdfScroll := s.pdf.scroll.Y
	if s.pdf.hasRestoreScroll {
		pdfScroll = s.pdf.restoreScrollY
	}
	pdfZoomModeStr := pdfZoomModeString(s.pdf.zoomMode)

	files.UpdateNoteViewState(path, func(nv *files.NoteViewState) {
		if isHTML && hasSource {
			nv.SourceMode = htmlSrc
		} else if isSVG && hasSource {
			nv.SourceMode = svgSrc
		} else if hasPreview {
			nv.SourceMode = fileSrc
		}
		if isPDF {
			if pdfZoomModeStr == "fit_width" {
				nv.PDFZoomMode = ""
				nv.Zoom = 0
				nv.ZoomFit = nil
			} else {
				nv.PDFZoomMode = pdfZoomModeStr
				if pdfZoomModeStr == "manual" {
					nv.Zoom = zoom
					f := false
					nv.ZoomFit = &f
				} else {
					nv.Zoom = 0
					nv.ZoomFit = nil
				}
			}
			nv.PDFPage = max(pdfPage, 0)
			if pdfScroll > 0 {
				nv.PDFScroll = pdfScroll
			} else {
				nv.PDFScroll = 0
			}
			return
		}
		if zoomFit && math.Abs(float64(zoom-1.0)) < 0.001 {
			nv.Zoom = 0
			nv.ZoomFit = nil
		} else {
			nv.Zoom = zoom
			zf := zoomFit
			nv.ZoomFit = &zf
		}
	})
}

// IsPreviewZoomActive reports whether this surface is currently displaying a zoomable image, SVG, or native PDF preview.
func (s *TabSurface) IsPreviewZoomActive() bool {
	if s == nil || s.book != nil || s.office != nil {
		return false
	}
	if s.IsVideo || s.IsAudio || s.IsHTML {
		return false
	}
	if s.IsPDF {
		return pdf.NativeSupported()
	}
	if s.IsSVG {
		return !s.SVGShowSource || !s.HasSource
	}
	return s.Kind == model.OpenKindPreview
}

// HandlePreviewZoom applies a zoom shortcut when this surface is showing an image, SVG, or native PDF preview.
// A zero delta restores the actual size.
func (s *TabSurface) HandlePreviewZoom(delta int) bool {
	if !s.IsPreviewZoomActive() {
		return false
	}
	if s.IsPDF {
		return s.handlePDFZoom(delta)
	}
	switch {
	case delta > 0:
		s.ZoomStep(1.2)
	case delta < 0:
		s.ZoomStep(1.0 / 1.2)
	default:
		s.ZoomActual()
	}
	return true
}

// SourceStatusLabel returns an exceptional status notice (e.g. read-only preview
// or transient error/status message) for titlebar display. Routine language and
// encoding metadata stay hidden to keep the titlebar uncluttered.
func (s *TabSurface) SourceStatusLabel() string {
	if s == nil {
		return ""
	}
	s.applyPendingSaveResult()
	if s.StatusMsg != "" {
		return s.StatusMsg
	}
	if s.Source.ReadOnly {
		return theme.Tr("只读", "Read-only")
	}
	if s.Kind == model.OpenKindPreview && (s.IsSVG || s.IsHTML) && !s.HasSource {
		return theme.Tr("只读预览", "Read-only")
	}
	return ""
}

// Render draws the non-Markdown file surface inside the main workspace column.
// Preview top clearance belongs to the scroll contents when the titlebar overlays it.
func (s *TabSurface) Render(
	c *ui.Context,
	previewTop float32,
	findHost *TitlebarProps,
	onReveal func(path string),
	onOpenExternal func(path string),
) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	previewBG := pal.Shell
	if glassShell {
		previewBG = pal.Paper
	}
	switch {
	case s.Kind == model.OpenKindBlocked:
		c.Key("blocked-file-view")
		box := bui.EmptyStage(c, pal.Paper, theme.EmptyStateWidth, func() {
			icons.Mascot(c, icons.MascotReadError, theme.EmptyMascotSize)
			bui.EmptyHeading(c, filepath.Base(s.Path))
			reason := s.BlockedReason
			if reason == "" {
				reason = theme.Tr("无法将此文件完整解码为文本。", "This file could not be fully decoded as text.")
			}
			lead := bui.EmptyLead(c, reason).MaxWidth(theme.EmptyActionWidth)
			actions := ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Wrap().Margin(theme.Space20, 0, 0, 0)
			if glassShell {
				lead.MinWidth(0).Wrap()
				bui.GroupCardSurface(actions).Padding(theme.Space8)
			}
			actions.Children(func() {
				if s.DiskFingerprint != 0 && s.FileSize <= files.PreviewLimit {
					switch strings.ToLower(filepath.Ext(s.Path)) {
					case ".doc", ".ppt", ".xls":
						s.legacyFormatButton(c)
					}
				}
				icRev := icons.FolderReveal
				revBtn := bui.ActionButton(c, "blocked-reveal", revealFileLabel(), &icRev, bui.ButtonSecondary, false)
				if revBtn.Clicked() && onReveal != nil {
					onReveal(s.Path)
				}
				icExt := icons.LinkOpen
				openBtn := bui.ActionButton(c, "blocked-open-external", theme.Tr("用默认应用打开", "Open in default app"), &icExt, bui.ButtonSecondary, false)
				if openBtn.Clicked() && onOpenExternal != nil {
					onOpenExternal(s.Path)
				}
			})
		})
		bui.Probe(box, "blocked-file-view")

	case s.IsSVG:
		if !s.SVGShowSource || !s.HasSource {
			if s.IsDirty() {
				_ = s.saveSource()
			}
			s.reparseSVG()
			c.Key("svg-preview-stage")
			stage := bui.ScrollBoth(c).Fill().Background(previewBG)
			bui.Probe(stage, "svg-preview-stage")
			if s.shortcutsAllowed && !c.FocusTakesText() && s.HasCopyableText() &&
				(c.Shortcut(ui.Cmd, ui.KeyC) || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyInsert))) {
				if txt := s.CurrentText(); txt != "" {
					c.Services().WriteClipboard(txt)
					if s.OnNotify != nil {
						s.OnNotify(theme.Tr("已复制 SVG 源码", "Copied SVG source"), "success")
					}
				}
			}
			stage.Children(func() {
				vpW, vpH := previewStageSize(c, stage)
				ui.Column(c).MinWidth(vpW).MinHeight(vpH).Padding(theme.Space24+previewTop, theme.Space24, theme.Space24, theme.Space24).Center().Gap(theme.Space12).Children(func() {
					card := ui.Column(c).Padding(theme.Space24).Center().Gap(theme.Space10)
					if glassShell {
						bui.GroupCardSurface(card)
					} else {
						bui.Elevate(card.Radius(theme.RadiusXL).Background(pal.Paper).Border(1, pal.Hairline), theme.ElevationDialog)
					}
					card.Children(func() {
						s.svgMu.Lock()
						svgSrc := s.SVGSrc
						s.svgMu.Unlock()
						if svgSrc != nil {
							iw, ih := ui.ImageSize(svgSrc)
							if iw <= 0 {
								iw = 240
							}
							if ih <= 0 {
								ih = 240
							}
							drawW, drawH := iw*s.Zoom, ih*s.Zoom
							if s.ZoomFitMode {
								scale := fitPreviewScale(iw, ih, vpW, vpH-previewTop, theme.Space24, 0)
								s.FitScale = scale
								drawW, drawH = iw*scale, ih*scale
							}
							ui.Image(c, svgSrc).Size(max(drawW, 4), max(drawH, 4))
						} else {
							icons.Duo(c, icons.FileSvg, 42, true)
							ui.Text(c, theme.Tr("SVG 预览不可用，可切换到源码编辑", "SVG preview unavailable — switch to Source")).
								FontSize(theme.FontBody).TextColor(pal.TextSecondary)
						}
					})
				})
			})
			return
		}
		s.renderSourceEditor(c, findHost)

	case s.IsVideo:
		s.renderVideoPreview(c, onOpenExternal)

	case s.IsPDF:
		s.renderPDFPreview(c, previewTop, onReveal, onOpenExternal)

	case s.office != nil:
		s.renderOffice(c)
	case s.book != nil:
		s.renderWorkbook(c)
	case s.Kind == model.OpenKindPreview && !s.IsHTML && !s.IsVideo && !s.IsAudio && !s.IsPDF:
		s.ensureImageLoaded()
		c.Key("image-preview-stage")
		stage := bui.ScrollBoth(c).Fill().Background(previewBG)
		bui.Probe(stage, "image-preview-stage")
		if s.shortcutsAllowed && !c.FocusTakesText() &&
			(c.Shortcut(ui.Cmd, ui.KeyC) || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyInsert))) {
			if err := copyImageFileToClipboard(s.Path, c.Services()); err != nil {
				if s.OnNotify != nil {
					s.OnNotify(fmt.Sprintf(theme.Tr("复制图片失败：%v", "Failed to copy image: %v"), err), "error")
				}
			} else if s.OnNotify != nil {
				s.OnNotify(theme.Tr("已复制图片", "Copied image"), "success")
			}
		}
		stage.Children(func() {
			vpW, vpH := previewStageSize(c, stage)
			ui.Column(c).MinWidth(vpW).MinHeight(vpH).Padding(theme.Space24+previewTop, theme.Space24, theme.Space24, theme.Space24).Center().Gap(theme.Space12).Children(func() {
				card := ui.Column(c).Padding(theme.Space16).Center().Gap(theme.Space10)
				if glassShell {
					bui.GroupCardSurface(card)
				} else {
					bui.Elevate(card.Radius(theme.RadiusXL).Background(pal.Paper).Border(1, pal.Hairline), theme.ElevationDialog)
				}
				card.Children(func() {
					s.imgMu.Lock()
					imgSrc := s.ImgSrc
					imgErr := s.ImgErr
					s.imgMu.Unlock()
					if imgSrc != nil {
						iw, ih := ui.ImageSize(imgSrc)
						if iw <= 0 {
							iw = 320
						}
						if ih <= 0 {
							ih = 240
						}
						drawW, drawH := iw*s.Zoom, ih*s.Zoom
						if s.ZoomFitMode {
							scale := fitPreviewScale(iw, ih, vpW, vpH-previewTop, theme.Space16, previewCaptionH)
							s.FitScale = scale
							drawW, drawH = iw*scale, ih*scale
						}
						ui.Image(c, imgSrc).Size(max(drawW, 4), max(drawH, 4))
						captionW := max(drawW, previewCaptionMinW)
						ui.Row(c).Width(captionW).Height(20).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, filepath.Base(s.Path)).
								FontSize(theme.FontBody).TextColor(pal.TextSecondary).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
							ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
								bui.MetaBadge(c, fmt.Sprintf("%d×%d", int(iw), int(ih)))
							})
						})
					} else {
						icons.Duo(c, icons.Image, 48, true)
						ui.Text(c, filepath.Base(s.Path)).FontSize(theme.FontTitle).FontWeight(theme.WeightControl).TextColor(pal.Text)
						if imgErr != "" {
							ui.Text(c, imgErr).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
						}
					}
				})
			})
		})

	case s.hasFilePreview():
		if findHost != nil {
			findHost.filePreview = !s.showFileSource
			findHost.filePreviewLabel = s.filePreviewLabel()
			findHost.onSelectFileSource = func(source bool) { s.selectFileSource(c, source) }
		}
		switch {
		case s.showFileSource:
			s.renderSourceEditor(c, findHost)
		case s.csv != nil:
			s.renderCSV(c)
		case s.structureView != nil:
			s.renderStructure(c)
		case s.mermaid != nil:
			s.renderMermaid(c)
		case s.changes != nil:
			s.renderChanges(c)
		}

	default: // OpenKindSource (HTML, JSON, code, plain text)
		s.renderSourceEditor(c, findHost)
	}
}

func (s *TabSurface) hasFilePreview() bool {
	return s.csv != nil || s.structureView != nil || s.mermaid != nil || s.changes != nil
}

func filePreviewCopy(ev ui.InputEvent) bool {
	copyKey := ev.Mods == ui.Cmd && ev.Key == ui.KeyC || ev.Mods == ui.Ctrl && ev.Key == ui.KeyInsert
	return ev.Kind == ui.InputCommand && ev.Text == "copy" || ev.Kind == ui.InputKeyDown && copyKey
}

func (s *TabSurface) filePreviewLabel() string {
	switch {
	case s.csv != nil:
		return theme.Tr("表格", "Table")
	case s.structureView != nil:
		return theme.Tr("结构", "Tree")
	case s.mermaid != nil:
		return theme.Tr("图表", "Diagram")
	default:
		return theme.Tr("差异", "Changes")
	}
}

func (s *TabSurface) selectFileSource(c *ui.Context, source bool) {
	if source && s.csv != nil && !s.finishCSVEdit() {
		return
	}
	if !source && s.findOpen && s.code != nil {
		s.code.Run(codeed.Cancel)
		s.findOpen = false
	}
	s.showFileSource = source
	s.persistViewState()
	s.RequestFocus()
	c.Invalidate()
}

func (s *TabSurface) renderFilePreviewError(c *ui.Context, msg string) {
	bui.EmptyStage(c, theme.Ocean().Paper, theme.EmptyActionWidth, func() {
		bui.EmptyLead(c, msg)
		if bui.ActionButton(c, "file-view-source", theme.Tr("查看原文", "Open source"), nil, bui.ButtonSecondary, false).Clicked() {
			s.selectFileSource(c, true)
		}
	})
}

func formatSnapshotTime(ts int64, format string) string {
	var tm time.Time
	if ts > 1e11 {
		tm = time.UnixMilli(ts)
	} else {
		tm = time.Unix(ts, 0)
	}
	return tm.Local().Format(format)
}

const (
	historyViewCacheCap       = 24
	historyDiffVirtThreshold  = 60
	historySyncSmallSnapBytes = 16 * 1024
)

type historyViewCacheEntry struct {
	text         string
	diffLines    []model.DiffLine
	cleanDoc     *model.Doc
	cleanPreview *editor.Session
	err          string
}

// PageHistoryView manages the full-window Page History stage (`app_history_view.rs` 1:1).
type PageHistoryView struct {
	Open             bool
	NotePath         string
	CurrentText      string
	IsReadOnly       bool
	ExternalConflict bool
	Entries          []model.HistorySnapshot
	SelectedID       string
	SelectedText     string
	DiffLines        []model.DiffLine
	Mode             string // "diff" or "clean"
	ConfirmOpen      bool
	ErrorMsg         string
	OnRedraw         func()
	OnModeChanged    func(mode string)

	lastStatCheck         time.Time
	lastStatMod           time.Time
	lastStatSize          int64
	hasStat               bool
	conflictCheckInFlight atomic.Bool
	cleanCachedText       string
	cleanCachedDoc        *model.Doc
	cleanPreview          *editor.Session
	cleanPreviewID        string
	cleanCodec            model.MarkdownCodec
	previewScroll         ui.ScrollState
	timelineScroll        ui.ScrollState
	revealSelected        bool
	diffHeights           []float32
	diffPrefix            []float32
	diffWidthBucket       int
	diffCacheID           string

	cacheMu    sync.Mutex
	cache      map[string]*historyViewCacheEntry
	cacheOrder []string
	inFlight   map[string]*historyViewCacheEntry
	loadGen    uint64
	loadedID   string
	confirmID  string
	loading    bool
	loadSnapFn func(id string) (string, error)
	diffFn     func(oldText, newText string) []model.DiffLine
}

// HistoryToast represents the undoable toast card docked at the top-right of the note pane after restoring a snapshot.
type HistoryToast struct {
	Active              bool
	NotePath            string
	Message             string
	UndoContent         string
	RestoredFingerprint int64
	CanUndo             bool
}

func (h *PageHistoryView) getCachedEntryLocked(id string) *historyViewCacheEntry {
	if h.cache == nil {
		return nil
	}
	entry, ok := h.cache[id]
	if !ok {
		return nil
	}
	for i, k := range h.cacheOrder {
		if k == id {
			copy(h.cacheOrder[i:], h.cacheOrder[i+1:])
			h.cacheOrder[len(h.cacheOrder)-1] = id
			break
		}
	}
	return entry
}

func (h *PageHistoryView) putCachedEntryLocked(id string, entry *historyViewCacheEntry) {
	if h.cache == nil {
		h.cache = make(map[string]*historyViewCacheEntry, historyViewCacheCap)
	}
	if _, exists := h.cache[id]; exists {
		h.cache[id] = entry
		h.getCachedEntryLocked(id)
		return
	}
	h.cache[id] = entry
	h.cacheOrder = append(h.cacheOrder, id)
	for len(h.cacheOrder) > historyViewCacheCap {
		oldID := h.cacheOrder[0]
		h.cacheOrder = h.cacheOrder[1:]
		if old := h.cache[oldID]; old != nil && old.cleanPreview != nil && old.cleanPreview != h.cleanPreview {
			old.cleanPreview.ClosePreview()
		}
		delete(h.cache, oldID)
	}
}

func (h *PageHistoryView) clearCacheLocked() {
	for _, entry := range h.cache {
		if entry != nil && entry.cleanPreview != nil {
			entry.cleanPreview.ClosePreview()
		}
	}
	h.cache = nil
	h.cacheOrder = nil
	h.inFlight = nil
	h.cleanPreview = nil
	h.cleanPreviewID = ""
}

func (h *PageHistoryView) applyCachedEntryLocked(id string, entry *historyViewCacheEntry) {
	if entry == nil {
		entry = &historyViewCacheEntry{}
	}
	h.loadedID = id
	h.ErrorMsg = entry.err
	h.SelectedText = entry.text
	h.DiffLines = entry.diffLines
	h.cleanCachedText = entry.text
	h.cleanCachedDoc = entry.cleanDoc
	if entry.cleanPreview != nil {
		h.cleanPreview = entry.cleanPreview
		h.cleanPreviewID = id
	} else {
		h.cleanPreview = nil
		h.cleanPreviewID = ""
	}
	h.loading = false
}

func (h *PageHistoryView) entrySizeByID(id string) int {
	for _, e := range h.Entries {
		if e.ID == id {
			return e.Size
		}
	}
	return 0
}

func (h *PageHistoryView) prefetchNeighborsLocked(centerID string, gen uint64) {
	if h.OnRedraw == nil || h.loadSnapFn == nil || len(h.Entries) <= 1 {
		return
	}
	cur := -1
	for i, e := range h.Entries {
		if e.ID == centerID {
			cur = i
			break
		}
	}
	if cur < 0 {
		return
	}
	offsets := [...]int{1, -1, 2, -2}
	for _, d := range offsets {
		ni := cur + d
		if ni < 0 || ni >= len(h.Entries) {
			continue
		}
		nid := h.Entries[ni].ID
		if nid == "" {
			continue
		}
		if _, cached := h.cache[nid]; cached {
			continue
		}
		if _, busy := h.inFlight[nid]; busy {
			continue
		}
		h.startAsyncLoadLocked(nid, gen, false)
	}
}

func (h *PageHistoryView) startAsyncLoadLocked(id string, gen uint64, activate bool) {
	if h.loadSnapFn == nil || id == "" {
		return
	}
	if h.inFlight == nil {
		h.inFlight = make(map[string]*historyViewCacheEntry, 8)
	}
	if _, busy := h.inFlight[id]; busy {
		return
	}
	entry := &historyViewCacheEntry{}
	h.inFlight[id] = entry
	loadSnap := h.loadSnapFn
	diffFn := h.diffFn
	curText := h.CurrentText
	onRedraw := h.OnRedraw
	go func() {
		txt, err := loadSnap(id)
		if err != nil {
			entry.err = err.Error()
		} else {
			entry.text = txt
			if diffFn != nil {
				entry.diffLines = diffFn(curText, txt)
			}
			entry.cleanDoc = markdown.ParseMarkdown(txt)
		}
		shouldRedraw := false
		h.cacheMu.Lock()
		if h.Open && h.loadGen == gen && h.inFlight[id] == entry {
			delete(h.inFlight, id)
			h.putCachedEntryLocked(id, entry)
			if h.SelectedID == id && h.loading {
				h.applyCachedEntryLocked(id, entry)
				shouldRedraw = true
				if activate {
					h.prefetchNeighborsLocked(id, gen)
				}
			}
		}
		h.cacheMu.Unlock()
		if shouldRedraw && onRedraw != nil {
			onRedraw()
		}
	}()
}

// OpenForNote opens the full-window Page History stage for `notePath`.
func (h *PageHistoryView) OpenForNote(
	notePath, currentText string,
	entries []model.HistorySnapshot,
	loadSnap func(id string) (string, error),
	diffFn func(oldText, newText string) []model.DiffLine,
) {
	h.cacheMu.Lock()
	h.clearCacheLocked()
	h.loadGen++
	h.loadSnapFn = loadSnap
	h.diffFn = diffFn

	h.Open = true
	h.NotePath = notePath
	h.CurrentText = currentText
	h.IsReadOnly = false
	h.hasStat = false
	h.lastStatCheck = time.Time{}
	if info, err := os.Stat(notePath); err == nil {
		if info.Mode().Perm()&0o200 == 0 {
			h.IsReadOnly = true
		}
		h.lastStatMod = info.ModTime()
		h.lastStatSize = info.Size()
		h.hasStat = true
		h.lastStatCheck = time.Now()
	}
	h.ExternalConflict = false
	h.Entries = append([]model.HistorySnapshot(nil), entries...)
	if h.Mode == "" {
		h.Mode = "diff"
	}
	h.ConfirmOpen = false
	h.confirmID = ""
	h.SelectedID = ""
	h.applyCachedEntryLocked("", nil)
	h.previewScroll = ui.ScrollState{}
	h.timelineScroll = ui.ScrollState{}
	h.revealSelected = false
	h.diffHeights = nil
	h.diffPrefix = nil
	h.diffWidthBucket = 0
	h.diffCacheID = ""
	h.cacheMu.Unlock()
	if len(h.Entries) > 0 {
		h.SelectVersion(h.Entries[0].ID, loadSnap, diffFn)
	}
}

// CheckExternalConflict checks whether the underlying file on disk changed since Page History was opened.
func (h *PageHistoryView) CheckExternalConflict() bool {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	if !h.Open || h.NotePath == "" {
		return false
	}
	if h.ExternalConflict {
		return true
	}
	now := time.Now()
	if !testing.Testing() && !bui.IsProbeEnabled() && !h.lastStatCheck.IsZero() && now.Sub(h.lastStatCheck) < 1500*time.Millisecond {
		return h.ExternalConflict
	}
	h.lastStatCheck = now
	if info, err := os.Stat(h.NotePath); err == nil {
		if h.hasStat && info.ModTime().Equal(h.lastStatMod) && info.Size() == h.lastStatSize {
			return h.ExternalConflict
		}
		h.lastStatMod = info.ModTime()
		h.lastStatSize = info.Size()
		h.hasStat = true
	}
	if h.OnRedraw != nil && !testing.Testing() && !bui.IsProbeEnabled() {
		if h.conflictCheckInFlight.CompareAndSwap(false, true) {
			gen := h.loadGen
			notePath := h.NotePath
			curText := h.CurrentText
			onRedraw := h.OnRedraw
			go func() {
				defer h.conflictCheckInFlight.Store(false)
				diskTxt, _, err := files.ReadNote(notePath)
				if err == nil && diskTxt != curText {
					h.cacheMu.Lock()
					if h.Open && h.loadGen == gen && h.NotePath == notePath && h.CurrentText == curText {
						h.ExternalConflict = true
					}
					h.cacheMu.Unlock()
					onRedraw()
				}
			}()
		}
		return h.ExternalConflict
	}
	diskTxt, _, err := files.ReadNote(h.NotePath)
	if err == nil && diskTxt != h.CurrentText {
		h.ExternalConflict = true
	}
	return h.ExternalConflict
}

// Close exits the full-window Page History stage.
func (h *PageHistoryView) Close() {
	h.cacheMu.Lock()
	h.loadGen++
	h.loading = false
	h.clearCacheLocked()
	h.Open = false
	h.ConfirmOpen = false
	h.confirmID = ""
	h.cacheMu.Unlock()
}

// SelectVersion loads and diffs a snapshot by ID.
func (h *PageHistoryView) SelectVersion(
	id string,
	loadSnap func(id string) (string, error),
	diffFn func(oldText, newText string) []model.DiffLine,
) {
	h.cacheMu.Lock()
	if loadSnap != nil {
		h.loadSnapFn = loadSnap
	}
	if diffFn != nil {
		h.diffFn = diffFn
	}
	h.SelectedID = id
	h.ConfirmOpen = false
	h.confirmID = ""
	h.previewScroll = ui.ScrollState{}
	if h.loadSnapFn == nil || id == "" {
		h.applyCachedEntryLocked("", nil)
		h.cacheMu.Unlock()
		return
	}
	gen := h.loadGen
	if cached := h.getCachedEntryLocked(id); cached != nil {
		h.applyCachedEntryLocked(id, cached)
		h.prefetchNeighborsLocked(id, gen)
		h.cacheMu.Unlock()
		return
	}

	h.applyCachedEntryLocked("", nil)
	h.loading = true
	useAsync := h.OnRedraw != nil && !testing.Testing() && !bui.IsProbeEnabled()
	if useAsync {
		// Fast sync path only when the snapshot is tiny (<= 16 KB) AND already warm in RAM.
		if sz := h.entrySizeByID(id); sz > 0 && sz <= historySyncSmallSnapBytes {
			if txt, ok := files.PeekHistorySnapshot(h.NotePath, id); ok {
				delete(h.inFlight, id)
				entry := &historyViewCacheEntry{text: txt}
				if h.diffFn != nil {
					entry.diffLines = h.diffFn(h.CurrentText, txt)
				}
				h.putCachedEntryLocked(id, entry)
				h.applyCachedEntryLocked(id, entry)
				h.prefetchNeighborsLocked(id, gen)
				h.cacheMu.Unlock()
				return
			}
		}
		h.startAsyncLoadLocked(id, gen, true)
		h.prefetchNeighborsLocked(id, gen)
		h.cacheMu.Unlock()
		return
	}
	delete(h.inFlight, id)
	curText := h.CurrentText
	ls := h.loadSnapFn
	df := h.diffFn
	h.cacheMu.Unlock()

	txt, err := ls(id)
	entry := &historyViewCacheEntry{}
	if err != nil {
		entry.err = err.Error()
	} else {
		entry.text = txt
		if df != nil {
			entry.diffLines = df(curText, txt)
		}
	}
	h.cacheMu.Lock()
	if h.loadGen == gen && h.SelectedID == id && h.loading {
		h.putCachedEntryLocked(id, entry)
		h.applyCachedEntryLocked(id, entry)
	}
	h.cacheMu.Unlock()
}

func (h *PageHistoryView) restoreCandidate() (id, text string, ok bool) {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	return h.SelectedID, h.SelectedText, h.Open && !h.loading && h.SelectedID != "" &&
		h.loadedID == h.SelectedID && !h.IsReadOnly && !h.ExternalConflict &&
		h.ErrorMsg == "" && h.SelectedText != h.CurrentText
}

func (h *PageHistoryView) ensureCleanPreview(padX float32) *editor.Session {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	if h.cleanPreview != nil && h.cleanPreviewID == h.SelectedID && h.cleanCachedText == h.SelectedText {
		h.cleanPreview.SetPreviewPadding(28, padX, 40, padX)
		return h.cleanPreview
	}
	if h.cleanCachedDoc == nil || h.cleanCachedText != h.SelectedText {
		h.cleanCachedText = h.SelectedText
		h.cleanCachedDoc = markdown.ParseMarkdown(h.SelectedText)
	}
	if h.cleanCodec == nil {
		h.cleanCodec = markdown.NewCodec()
	}
	pv := editor.NewNotePreview(h.NotePath, h.cleanCachedDoc, h.cleanCodec)
	pv.SetPreviewPadding(28, padX, 40, padX)
	pv.SetPreviewMaxWidth(theme.EditorStandardWidth)
	h.cleanPreview = pv
	h.cleanPreviewID = h.SelectedID
	if entry := h.cache[h.SelectedID]; entry != nil {
		entry.cleanDoc = h.cleanCachedDoc
		entry.cleanPreview = pv
	}
	return pv
}

// Navigate steps up (-1) or down (+1) in the snapshot timeline.
func (h *PageHistoryView) Navigate(
	delta int,
	loadSnap func(id string) (string, error),
	diffFn func(oldText, newText string) []model.DiffLine,
) {
	if len(h.Entries) == 0 || h.ConfirmOpen {
		return
	}
	cur := 0
	for i, e := range h.Entries {
		if e.ID == h.SelectedID {
			cur = i
			break
		}
	}
	next := cur + delta
	if next < 0 {
		next = 0
	}
	if next >= len(h.Entries) {
		next = len(h.Entries) - 1
	}
	if h.Entries[next].ID != h.SelectedID {
		h.SelectVersion(h.Entries[next].ID, loadSnap, diffFn)
		h.revealSelected = true
	}
}

func (h *PageHistoryView) selectedTimestamp() string {
	for _, e := range h.Entries {
		if e.ID == h.SelectedID {
			return formatSnapshotTime(e.Timestamp, "2006-01-02 15:04:05")
		}
	}
	return ""
}

// Render renders the full-window Page History stage (40px titlebar + split diff/clean preview + timeline + confirm dialog).
func (h *PageHistoryView) Render(
	c *ui.Context,
	onBack func(),
	onSelect func(id string),
	onNavigate func(delta int),
	onRetry func(),
	onConfirmRestore func(snapID, content string),
) {
	pal := theme.Ocean()
	tb := bui.FullWindowTitleBar(c)
	vpW := bui.FullWindowBounds(c).W
	if vpW <= 0 {
		vpW = 1100
	}
	narrowHist := vpW < 780
	leftLead := theme.Space12
	if bui.MacTrafficLightClear() {
		leftLead = max(theme.TrafficLeadingMacOS, tb.Left+theme.Space12)
	} else if tb.Left > 0 {
		leftLead = max(leftLead, tb.Left+theme.Space12)
	}
	trailingPad := theme.Space12
	if !theme.IsMacOS() && tb.Right > 0 {
		trailingPad = tb.Right + theme.Space8
	}

	c.Key("history-view")
	root := ui.Column(c).Fill().Background(pal.Paper)
	bui.Probe(root, "history-view")
	if root.Shortcut(0, ui.KeyEscape) {
		if h.ConfirmOpen {
			h.ConfirmOpen = false
		} else if onBack != nil {
			onBack()
		}
	}
	if root.Shortcut(0, ui.KeyUp) && onNavigate != nil {
		onNavigate(-1)
	}
	if root.Shortcut(0, ui.KeyDown) && onNavigate != nil {
		onNavigate(1)
	}
	conflict := h.CheckExternalConflict()
	selectedID, selectedText, canRestore := h.restoreCandidate()
	if !h.ConfirmOpen && !c.FocusTakesText() && selectedText != "" &&
		(c.Shortcut(ui.Cmd, ui.KeyC) || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyInsert))) {
		c.Services().WriteClipboard(selectedText)
	}

	root.Children(func() {
		glassShell := theme.GlassShellEnabled()
		bui.WindowTitleBarRow(c).Children(func() {
			left := ui.Row(c).FillHeight().Shrink(0).Padding(0, theme.Space12, 0, leftLead).AlignItems(ui.Center).Gap(theme.Space8).DragWindow()
			if !glassShell {
				left.BorderWidth(0, 1, 0, 0).BorderColor(pal.SidebarBorder)
			}
			left.Children(func() {
				backBtn := bui.IconButton(c, icons.ArrowLeft, bui.IconButtonOptions{
					ID:      "history-back",
					Tooltip: theme.Tr("返回", "Back"),
				})
				if backBtn.Clicked() && onBack != nil {
					onBack()
				}
			})

			center := ui.Row(c).Grow(1).MinWidth(16).FillHeight().PaddingX(theme.Space12).AlignItems(ui.Center).
				Justify(ui.SpaceBetween).Gap(theme.Space10).Clip().DragWindow()
			bui.Probe(center, "history-titlebar-drag")
			center.Children(func() {
				noteName := noteDisplayTitle(h.NotePath, false)
				pill := ui.Row(c).Height(theme.HeightCompact).PaddingX(theme.Space10).MaxWidth(360).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space8).
					Radius(theme.RadiusMD).Background(pal.Selected).Border(1, pal.Hairline)
				pill.Children(func() {
					bui.FadeText(c, noteName).
						FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(1).MinWidth(0)
					ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
						bui.MetaBadge(c, theme.Tr("历史", "History"))
					})
				})
				ts := h.selectedTimestamp()
				if ts != "" && !narrowHist {
					ui.Text(c, ts).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).Shrink(2).MinWidth(0).SingleLine().Ellipsis("…")
				}
			})

			right := ui.Row(c).FillHeight().Shrink(0).Padding(0, trailingPad, 0, 0).AlignItems(ui.Center).Gap(theme.Space8)
			right.Children(func() {
				modeIdx := 0
				if h.Mode == "clean" {
					modeIdx = 1
				}
				if bui.SegmentedControl(c, "history-mode-seg", &modeIdx, []bui.SegmentOption{
					{ID: "history-mode-diff", Label: theme.Tr("差异对比", "Diff")},
					{ID: "history-mode-clean", Label: theme.Tr("阅读视图", "Clean")},
				}) {
					if modeIdx == 1 {
						h.Mode = "clean"
					} else {
						h.Mode = "diff"
					}
					if h.OnModeChanged != nil {
						h.OnModeChanged(h.Mode)
					}
				}

				restoreHint := theme.Tr("恢复此版本", "Restore this version")
				switch {
				case h.IsReadOnly:
					restoreHint = theme.Tr("此页面只读，无法恢复。", "This page is read-only; cannot restore.")
				case conflict:
					restoreHint = theme.Tr("页面已更新，请重新对比。", "Page has been updated externally; please re-diff.")
				case selectedID != "" && selectedText == h.CurrentText:
					restoreHint = theme.Tr("与当前版本内容相同", "Identical to current version")
				}
				histIc := icons.History
				resBtn := bui.ActionButton(
					c,
					"history-restore",
					theme.Tr("恢复此版本", "Restore this version"),
					&histIc,
					bui.ButtonPrimary,
					!canRestore || h.ConfirmOpen,
				)
				if restoreHint != "" {
					bui.Tooltip(c, resBtn, restoreHint)
				}
				if resBtn.Clicked() && canRestore && !h.ConfirmOpen {
					h.confirmID = selectedID
					h.ConfirmOpen = true
				}
			})
		})

		// 2. Split body: Left preview + Right 268px timeline sidebar.
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			leftWrap := ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(pal.Paper)
			leftWrap.Children(func() {
				if conflict {
					bannerMarginX := theme.Space24
					if narrowHist {
						bannerMarginX = theme.Space16
					}
					ui.Row(c).FillWidth().MinWidth(0).Margin(theme.Space12, bannerMarginX, 0, bannerMarginX).Padding(theme.Space10, theme.Space12, theme.Space10, theme.Space12).
						Radius(theme.RadiusMD).Background(pal.Shell).Border(1, pal.Hairline).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space12).Children(func() {
						ui.Text(c, theme.Tr("页面已更新，请重新对比。", "Page has been updated externally; please re-diff.")).
							FontSize(theme.FontBody).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
						refIc := icons.Refresh
						reBtn := bui.ActionButton(c, "history-error-action", theme.Tr("重新对比", "Re-diff"), &refIc, bui.ButtonSecondary, false)
						if reBtn.Clicked() && onRetry != nil {
							onRetry()
						}
					})
				}

				previewPadX := float32(36)
				if narrowHist {
					previewPadX = 20
				}
				h.cacheMu.Lock()
				isLoading := h.loading
				errMsg := h.ErrorMsg
				selectedID := h.SelectedID
				diffLines := h.DiffLines
				h.cacheMu.Unlock()

				if h.Mode == "clean" && len(h.Entries) > 0 && errMsg == "" && !isLoading {
					cleanWrap := ui.Box(c.Key("history-clean-preview")).Grow(1).MinHeight(0).FillWidth().Background(pal.Paper)
					bui.Probe(cleanWrap, "history-preview")
					cleanW := cleanWrap.Bounds().W
					if cleanW <= 0 {
						timelineW := float32(268)
						if narrowHist {
							timelineW = 220
						}
						cleanW = max(vpW-timelineW, 240)
					}
					pv := h.ensureCleanPreview(previewPadX)
					cleanWrap.Children(func() {
						pv.Render(c, cleanW, true)
					})
					return
				}

				previewCol := bui.Scroll(c.Key("history-diff-scroll"), &h.previewScroll).Grow(1).MinHeight(0).FillWidth().Padding(theme.Space24, previewPadX, 2*theme.Space20, previewPadX).Background(pal.Paper)
				bui.Probe(previewCol, "history-preview")
				previewBounds := previewCol.Bounds()
				codeFont := theme.ResolvedCodeFont()
				previewCol.Children(func() {
					c.Key("history-stage:" + h.Mode)
					inner := ui.Column(c).FillWidth().MaxWidth(theme.EditorStandardWidth).Gap(theme.Space8).MarginX(0)
					inner.Children(func() {
						if len(h.Entries) == 0 {
							ui.Column(c).FillWidth().PaddingY(2 * theme.Space24).Center().Gap(theme.Space10).Children(func() {
								icons.Duo(c, icons.History, 36, true)
								ui.Text(c, theme.Tr("当前笔记还没有历史版本快照（保存修改后自动生成）", "No history snapshots recorded for this note yet.")).
									FontSize(theme.FontBody).TextColor(pal.TextSecondary)
							})
							return
						}
						if errMsg != "" {
							ui.Column(c).FillWidth().Padding(theme.Space16).Radius(theme.RadiusMD).Background(pal.DangerSurface).Gap(theme.Space8).Children(func() {
								ui.Text(c, errMsg).FontSize(theme.FontBody).TextColor(pal.Danger)
								retryBtn := bui.BtnRetry(c, "history-retry", bui.PresetOptions{})
								if retryBtn.Clicked() && onRetry != nil {
									onRetry()
								}
							})
							return
						}
						if isLoading {
							ui.Column(c).FillWidth().PaddingY(2 * theme.Space20).Center().Children(func() {
								ui.Text(c, theme.Tr("正在加载版本…", "Loading snapshot…")).
									FontSize(theme.FontBody).TextColor(pal.TextSecondary)
							})
							return
						}
						const estDiffRowPitch float32 = 34
						const diffRowGap float32 = 8
						nDiff := len(diffLines)
						widthBucket := int(previewBounds.W) / 8
						if len(h.diffHeights) != nDiff || h.diffCacheID != selectedID || h.diffWidthBucket != widthBucket {
							h.diffCacheID = selectedID
							h.diffWidthBucket = widthBucket
							h.diffHeights = make([]float32, nDiff)
							h.diffPrefix = make([]float32, nDiff+1)
							for i := 0; i < nDiff; i++ {
								h.diffHeights[i] = estDiffRowPitch
								h.diffPrefix[i+1] = h.diffPrefix[i] + estDiffRowPitch
							}
						}
						firstIdx, lastIdx := 0, nDiff
						if nDiff > historyDiffVirtThreshold && !bui.IsProbeEnabled() {
							vpH := previewBounds.H
							if vpH <= 0 {
								vpH = 900
							}
							scrollY := max(h.previewScroll.Y, 0)
							topTarget := max(scrollY-400, 0)
							botTarget := scrollY + vpH + 400
							firstIdx = sort.Search(nDiff, func(i int) bool { return h.diffPrefix[i+1] > topTarget })
							lastIdx = sort.Search(nDiff, func(i int) bool { return h.diffPrefix[i] >= botTarget })
							if lastIdx <= firstIdx {
								lastIdx = min(firstIdx+1, nDiff)
							}
						}
						if firstIdx > 0 {
							ui.Box(c.Key("hist-diff-top")).FillWidth().Height(max(h.diffPrefix[firstIdx]-diffRowGap, 0))
						}
						heightChanged := false
						for ix := firstIdx; ix < lastIdx; ix++ {
							dl := diffLines[ix]
							c.Key(fmt.Sprintf("hist-diff-%d", ix))
							prefix := "  "
							bg := ui.Transparent
							fg := pal.Text
							switch dl.Kind {
							case model.DiffInsert:
								prefix = "+ "
								bg = pal.DiffAddBG
								fg = pal.DiffAddFG
							case model.DiffDelete:
								prefix = "- "
								bg = pal.DiffDelBG
								fg = pal.DiffDelFG
							}
							row := ui.Row(c).FillWidth().MinWidth(0).Padding(theme.Space4, theme.Space10, theme.Space4, theme.Space10).Radius(theme.RadiusXS).Background(bg)
							row.Children(func() {
								ui.Text(c, prefix+dl.Text).Font(codeFont).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(fg).Grow(1).MinWidth(0)
							})
							if rb := row.Bounds(); rb.H > 0 {
								measured := rb.H + diffRowGap
								if math.Abs(float64(measured-h.diffHeights[ix])) > 0.5 {
									h.diffHeights[ix] = measured
									heightChanged = true
								}
							}
						}
						if heightChanged {
							for i := firstIdx; i < nDiff; i++ {
								h.diffPrefix[i+1] = h.diffPrefix[i] + h.diffHeights[i]
							}
						}
						if lastIdx < nDiff {
							botH := h.diffPrefix[nDiff] - h.diffPrefix[lastIdx]
							ui.Box(c.Key("hist-diff-bot")).FillWidth().Height(max(botH-diffRowGap, 0))
						}
					})
				})
			})

			// Right Timeline Sidebar.
			timelineW := float32(268)
			if narrowHist {
				timelineW = 220
			}
			c.Key("history-timeline")
			side := ui.Column(c).Width(timelineW).Shrink(0).FillHeight().Background(pal.Sidebar).
				BorderWidth(0, 0, 0, 1).BorderColor(pal.SidebarBorder).
				Transition(bui.DockedPanelTransition(true))
			bui.Probe(side, "history-timeline")
			side.Children(func() {
				ui.Row(c).FillWidth().Height(38).PaddingX(theme.Space12).AlignItems(ui.Center).Justify(ui.SpaceBetween).
					BorderWidth(0, 0, 1, 0).BorderColor(pal.Hairline).Children(func() {
					ui.Text(c, fmt.Sprintf("%s (%d)", theme.Tr("历史版本", "Snapshots"), len(h.Entries))).
						FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text)
				})
				bui.Scroll(c, &h.timelineScroll).Grow(1).MinHeight(0).FillWidth().Padding(theme.Space8).Children(func() {
					ui.Column(c).FillWidth().Gap(theme.Space4).Children(func() {
						for ix, entry := range h.Entries {
							entry := entry
							sel := entry.ID == h.SelectedID
							rowID := fmt.Sprintf("history-snap-%d", ix)
							c.Key(rowID)
							lbl := entry.SummaryLabel(theme.Language())
							if strings.TrimSpace(lbl) == "" {
								lbl = fmt.Sprintf("%d B", entry.Size)
							}
							btn := ui.ButtonBase(c).FillWidth().Padding(theme.Space8, theme.Space10, theme.Space8, theme.Space10).Radius(theme.RadiusMD).
								Cursor(ui.CursorPointer).Label(lbl).
								Transition(bui.CascadeItemTransition(ix, true))
							if sel && h.revealSelected {
								btn.ScrollIntoView()
								h.revealSelected = false
							}
							rowHover := btn.Hovered()
							rowPress := btn.Pressed()
							bui.ChoiceRowSurface(btn, sel, rowHover, rowPress, false)
							btn.Children(func() {
								col := ui.Column(c).FillWidth().Gap(theme.Space4)
								col.Children(func() {
									ts := formatSnapshotTime(entry.Timestamp, "01-02 15:04:05")
									ui.Text(c, ts).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
									bui.FadeText(c, lbl).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
								})
							})
							bui.Probe(btn, rowID)
							if btn.Clicked() && onSelect != nil {
								onSelect(entry.ID)
							}
						}
					})
				})
			})
		})
	})

	// 3. Restore confirmation modal overlay.
	title := fmt.Sprintf(theme.Tr("恢复到「%s」？", `Restore to "%s"?`), h.selectedTimestamp())
	bui.ModalCard(c, "history-confirm-modal", title, &h.ConfirmOpen, 400, 0, func() {
		ui.Column(c).FillWidth().Padding(theme.Space20).Gap(theme.Space12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text)
				btn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "history-restore-close", Label: theme.Tr("关闭", "Close")})
				if btn.Clicked() {
					h.ConfirmOpen = false
				}
			})
			ui.Text(c, theme.Tr("当前内容会保留在历史中。", "Current content will be retained in history.")).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
			ui.Row(c).FillWidth().Justify(ui.End).Gap(theme.Space8).Children(func() {
				cancelBtn := bui.BtnCancel(c, "history-cancel-restore", bui.PresetOptions{})
				if cancelBtn.Clicked() {
					h.ConfirmOpen = false
				}
				histIc := icons.History
				snapID, txt, ready := h.restoreCandidate()
				ready = ready && h.ConfirmOpen && h.confirmID == snapID
				okBtn := bui.ActionButton(c, "history-confirm-restore", theme.Tr("确认恢复", "Restore"), &histIc, bui.ButtonPrimary, !ready)
				if okBtn.Clicked() && ready {
					h.ConfirmOpen = false
					h.confirmID = ""
					if onConfirmRestore != nil {
						onConfirmRestore(snapID, txt)
					}
				}
			})
		})
	})
}

// RenderBanner registers the post-restore undo toast in the editor's top-right corner dock.
func (t *HistoryToast) RenderBanner(c *ui.Context, colW float32, onUndo func(), onDismiss func()) {
	if t == nil || !t.Active {
		return
	}
	bui.RegisterCornerDockItem(c, bui.CornerDockEditor, bui.CornerDockItem{
		Key:   "history-toast",
		Order: bui.CornerDockOrderToast + 1,
		Render: func(c *ui.Context) {
			pal := theme.Ocean()
			glassShell := theme.GlassShellEnabled()
			minW, maxW := bui.ToastWidthBounds(colW)
			card := ui.Row(c.Key("history-toast")).
				MinWidth(minW).
				MaxWidth(maxW).
				MinHeight(theme.ToastBannerPillMinHeight).
				Padding(theme.Space6, theme.Space8, theme.Space6, theme.Space12).
				Gap(theme.Space8).
				AlignItems(ui.Center).
				Transition(bui.ToastBannerTransition(t.CanUndo, c.Preferences().ReduceMotion))
			bui.FloatingSurface(card, bui.FloatingPopover)
			if glassShell {
				card.Radius(theme.RadiusPill)
			} else {
				card.Border(1, pal.MenuBorder)
			}
			bui.Probe(card, "history-toast")
			card.Children(func() {
				ui.Text(c, t.Message).
					FontSize(theme.FontBody).
					FixedLineHeight(theme.LineBody).
					FontWeight(theme.WeightControl).
					TextColor(pal.Text).
					Grow(1).
					MinWidth(0).
					MaxLines(2)
				ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					if t.CanUndo {
						undoIc := icons.TbReset
						undoBtn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
							ID:          "history-toast-undo",
							Label:       theme.Tr("撤销恢复", "Undo restore"),
							Leading:     &undoIc,
							Style:       bui.ButtonSecondary,
							CompactText: true,
							Pill:        glassShell,
							Height:      theme.ToastBannerActionHeight,
							PaddingX:    theme.Space10,
						})
						if undoBtn.Clicked() && onUndo != nil {
							onUndo()
						}
					}
					closeRadius := theme.RadiusSM
					if glassShell {
						closeRadius = theme.RadiusPill
					}
					closeBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
						ID:       "history-toast-dismiss",
						Variant:  bui.IconPlain,
						Size:     theme.ToastBannerCloseSize,
						Radius:   closeRadius,
						IconSize: theme.IconMicro,
						Label:    theme.Tr("关闭提示", "Dismiss"),
					})
					if closeBtn.Clicked() && onDismiss != nil {
						onDismiss()
					}
				})
			})
		},
	})
}
