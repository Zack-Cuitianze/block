package app

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/pdf"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	// Standard PDF 72pt -> 96 CSS DIP conversion for 100% actual size.
	pdfPointToDIP float32 = 96.0 / 72.0

	pdfMinZoom float32 = 0.25
	pdfMaxZoom float32 = 4.0

	// Keep enough decoded pages around the viewport for instant scrolling while
	// bounding bitmap memory on long documents.
	pdfMaxCachedPages  = 12
	pdfPrefetchMargin  = 1
	pdfMaxWorkers      = 2
	pdfRasterMinScale  = float32(2.0)
	pdfRescaleThreshold = 0.12

	pdfDockBottomClear = theme.GlassCapsuleHeight + theme.Space24 + theme.Space20
)

type pdfZoomMode uint8

const (
	pdfZoomFitWidth pdfZoomMode = iota
	pdfZoomFitPage
	pdfZoomManual
)

type pdfCachedPage struct {
	bitmap   *ui.Bitmap
	pixelW   int
	pixelH   int
	lastUsed uint64
}

type pdfPageSlot struct {
	index int
	w     float32
	h     float32
	top   float32
}

type pdfViewerState struct {
	mu        sync.Mutex
	started   bool
	loading   bool
	doc       pdf.Document
	loadErr   error
	pageSizes []pdf.PageSize

	cache    map[int]*pdfCachedPage
	inFlight map[int]uint64
	renderGen uint64
	useClock  uint64
	sem       chan struct{}

	scroll       ui.ScrollState
	zoomMode     pdfZoomMode
	currentPage  int
	lastScale    float32
	lastVPW      float32
	lastVPH      float32
	pendingPage      int
	hasPendingPg     bool
	restorePage      int
	hasRestorePage   bool
	restoreScrollY   float32
	hasRestoreScroll bool
	lastSavedPage    int
	lastSavedScrollY float32
	lastSavedZoom    string
	lastSavedScale   float32
	allSelected      bool
}

func (s *TabSurface) ensurePDFOpened(syncMode bool) {
	if s == nil || !s.IsPDF {
		return
	}
	st := &s.pdf
	st.mu.Lock()
	if st.started {
		st.mu.Unlock()
		return
	}
	st.started = true
	st.loading = true
	if st.cache == nil {
		st.cache = make(map[int]*pdfCachedPage)
	}
	if st.inFlight == nil {
		st.inFlight = make(map[int]uint64)
	}
	if st.sem == nil {
		st.sem = make(chan struct{}, pdfMaxWorkers)
	}
	path := s.Path
	onRedraw := s.OnRedraw
	st.mu.Unlock()

	openDoc := func() {
		doc, err := pdf.Open(path)
		var sizes []pdf.PageSize
		if err == nil && doc != nil {
			n := doc.PageCount()
			sizes = make([]pdf.PageSize, n)
			for i := 0; i < n; i++ {
				if sz, szErr := doc.PageSize(i); szErr == nil && sz.Width > 0 && sz.Height > 0 {
					sizes[i] = sz
				} else {
					sizes[i] = pdf.PageSize{Width: 612, Height: 792}
				}
			}
		} else if err != nil {
			files.LogWarnf("open native pdf failed: path=%s err=%v", path, err)
		}

		st.mu.Lock()
		if !st.started {
			// Surface was released while opening.
			st.mu.Unlock()
			if doc != nil {
				_ = doc.Close()
			}
			return
		}
		st.doc = doc
		st.loadErr = err
		st.pageSizes = sizes
		st.loading = false
		st.mu.Unlock()

		if !syncMode && onRedraw != nil {
			onRedraw()
		}
	}

	if syncMode {
		openDoc()
		return
	}
	go openDoc()
}

// releasePDF closes any open PDF document and frees all rasterized page bitmaps.
func (s *TabSurface) releasePDF() {
	if s == nil {
		return
	}
	s.persistViewState()
	st := &s.pdf
	st.mu.Lock()
	doc := st.doc
	st.doc = nil
	st.started = false
	st.loading = false
	st.loadErr = nil
	st.pageSizes = nil
	st.renderGen++
	for idx, entry := range st.cache {
		if entry != nil && entry.bitmap != nil {
			entry.bitmap.ReleasePixels()
		}
		delete(st.cache, idx)
	}
	clear(st.inFlight)
	st.mu.Unlock()

	if doc != nil {
		_ = doc.Close()
	}
}

// pdfMenuStats returns page count and page dimensions for the titlebar page menu.
func (s *TabSurface) pdfMenuStats() []PageMenuStat {
	if s == nil || !s.IsPDF {
		return nil
	}
	st := &s.pdf
	st.mu.Lock()
	n := len(st.pageSizes)
	var first pdf.PageSize
	if n > 0 {
		idx := st.currentPage
		if idx < 0 || idx >= n {
			idx = 0
		}
		first = st.pageSizes[idx]
	}
	st.mu.Unlock()
	if n <= 0 {
		return nil
	}
	var stats []PageMenuStat
	stats = append(stats, PageMenuStat{
		ID:    "page-stat-pdf-pages",
		Label: theme.Tr("页数", "Pages"),
		Value: fmt.Sprintf("%d", n),
	})
	if first.Width > 0 && first.Height > 0 {
		mmW := int(math.Round(float64(first.Width) * 25.4 / 72.0))
		mmH := int(math.Round(float64(first.Height) * 25.4 / 72.0))
		stats = append(stats, PageMenuStat{
			ID:    "page-stat-pdf-size",
			Label: theme.Tr("页面尺寸", "Page Size"),
			Value: fmt.Sprintf("%d × %d mm", mmW, mmH),
		})
	}
	return stats
}

func (s *TabSurface) effectivePDFScale(vpW, vpH, previewTop float32, pageSizes []pdf.PageSize) float32 {
	st := &s.pdf
	if st.zoomMode == pdfZoomManual {
		z := s.Zoom
		if z < pdfMinZoom {
			z = pdfMinZoom
		} else if z > pdfMaxZoom {
			z = pdfMaxZoom
		}
		return z
	}
	if len(pageSizes) == 0 {
		return 1.0
	}
	ref := pageSizes[0]
	if st.currentPage >= 0 && st.currentPage < len(pageSizes) {
		ref = pageSizes[st.currentPage]
	}
	baseW := max(ref.Width*pdfPointToDIP, 1)
	baseH := max(ref.Height*pdfPointToDIP, 1)
	availW := max(vpW-theme.Space24*2, 240)
	availH := max(vpH-previewTop-theme.Space20-pdfDockBottomClear, 240)

	var scale float32
	if st.zoomMode == pdfZoomFitPage {
		scale = min(availW/baseW, availH/baseH)
	} else {
		// Fit width: fill the reading column comfortably while capping ultra-wide
		// monitors so single pages don't blow up to blurry giant canvases.
		targetW := min(availW, 960)
		scale = targetW / baseW
	}
	if scale < pdfMinZoom {
		scale = pdfMinZoom
	} else if scale > pdfMaxZoom {
		scale = pdfMaxZoom
	}
	return scale
}

func (s *TabSurface) setPDFZoomManual(scale float32) {
	if s == nil {
		return
	}
	if scale < pdfMinZoom {
		scale = pdfMinZoom
	} else if scale > pdfMaxZoom {
		scale = pdfMaxZoom
	}
	s.Zoom = scale
	s.ZoomFitMode = false
	s.pdf.zoomMode = pdfZoomManual
	s.pdf.lastScale = scale
	s.FitScale = scale
	s.persistViewState()
}

func (s *TabSurface) setPDFZoomFit(mode pdfZoomMode) {
	if s == nil {
		return
	}
	s.pdf.zoomMode = mode
	s.ZoomFitMode = true
	s.Zoom = 1.0
	s.persistViewState()
}

func (s *TabSurface) handlePDFZoom(delta int) bool {
	if s == nil || !s.IsPDF || !pdf.NativeSupported() {
		return false
	}
	cur := s.pdf.lastScale
	if cur <= 0 {
		cur = s.Zoom
	}
	if cur <= 0 {
		cur = 1.0
	}
	switch {
	case delta > 0:
		s.setPDFZoomManual(cur * 1.15)
	case delta < 0:
		s.setPDFZoomManual(cur / 1.15)
	default:
		if s.pdf.zoomMode == pdfZoomManual && math.Abs(float64(cur-1.0)) < 0.01 {
			s.setPDFZoomFit(pdfZoomFitWidth)
		} else {
			s.setPDFZoomManual(1.0)
		}
	}
	return true
}

func (s *TabSurface) jumpPDFPage(target int) {
	if s == nil {
		return
	}
	st := &s.pdf
	st.mu.Lock()
	n := len(st.pageSizes)
	st.mu.Unlock()
	if n <= 0 {
		return
	}
	if target < 0 {
		target = 0
	} else if target >= n {
		target = n - 1
	}
	st.currentPage = target
	st.pendingPage = target
	st.hasPendingPg = true
}

func (s *TabSurface) requestPDFPageRender(index, pixelW, pixelH int, syncMode bool) *ui.Bitmap {
	st := &s.pdf
	st.mu.Lock()
	doc := st.doc
	if doc == nil || index < 0 || index >= len(st.pageSizes) {
		st.mu.Unlock()
		return nil
	}
	st.useClock++
	clock := st.useClock

	var cachedBmp *ui.Bitmap
	needsRender := true
	if entry, ok := st.cache[index]; ok && entry != nil && entry.bitmap != nil {
		entry.lastUsed = clock
		cachedBmp = entry.bitmap
		dw := math.Abs(float64(entry.pixelW-pixelW)) / math.Max(float64(pixelW), 1)
		dh := math.Abs(float64(entry.pixelH-pixelH)) / math.Max(float64(pixelH), 1)
		if dw <= pdfRescaleThreshold && dh <= pdfRescaleThreshold {
			needsRender = false
		}
	}
	if !needsRender {
		st.mu.Unlock()
		return cachedBmp
	}

	if syncMode {
		st.mu.Unlock()
		rgba, err := doc.RenderPage(index, pixelW, pixelH)
		if err != nil || rgba == nil {
			return cachedBmp
		}
		bmp := ui.NewBitmap(rgba)
		st.mu.Lock()
		if st.doc == doc {
			st.storeCachedPageLocked(index, bmp, pixelW, pixelH)
		} else {
			bmp.ReleasePixels()
		}
		st.mu.Unlock()
		return bmp
	}

	gen := st.renderGen
	if inflightGen, busy := st.inFlight[index]; busy && inflightGen == gen {
		st.mu.Unlock()
		return cachedBmp
	}
	st.inFlight[index] = gen
	sem := st.sem
	onRedraw := s.OnRedraw
	st.mu.Unlock()

	go func(idx, pw, ph int, myGen uint64, d pdf.Document) {
		sem <- struct{}{}
		defer func() { <-sem }()

		st.mu.Lock()
		if st.doc != d || st.renderGen != myGen {
			delete(st.inFlight, idx)
			st.mu.Unlock()
			return
		}
		st.mu.Unlock()

		rgba, err := d.RenderPage(idx, pw, ph)
		if err != nil || rgba == nil {
			st.mu.Lock()
			if st.inFlight[idx] == myGen {
				delete(st.inFlight, idx)
			}
			st.mu.Unlock()
			return
		}
		bmp := ui.NewBitmap(rgba)

		st.mu.Lock()
		if st.inFlight[idx] == myGen {
			delete(st.inFlight, idx)
		}
		if st.doc != d || st.renderGen != myGen {
			st.mu.Unlock()
			bmp.ReleasePixels()
			return
		}
		st.storeCachedPageLocked(idx, bmp, pw, ph)
		st.mu.Unlock()

		if onRedraw != nil {
			onRedraw()
		}
	}(index, pixelW, pixelH, gen, doc)

	return cachedBmp
}

func (st *pdfViewerState) storeCachedPageLocked(index int, bmp *ui.Bitmap, pixelW, pixelH int) {
	if st.cache == nil {
		st.cache = make(map[int]*pdfCachedPage)
	}
	if old, ok := st.cache[index]; ok && old != nil && old.bitmap != nil {
		old.bitmap.ReleasePixels()
	}
	st.useClock++
	st.cache[index] = &pdfCachedPage{
		bitmap:   bmp,
		pixelW:   pixelW,
		pixelH:   pixelH,
		lastUsed: st.useClock,
	}
	for len(st.cache) > pdfMaxCachedPages {
		oldestIdx := -1
		var oldestUse uint64
		for k, v := range st.cache {
			if k == index {
				continue
			}
			if oldestIdx == -1 || (v != nil && v.lastUsed < oldestUse) {
				oldestIdx = k
				if v != nil {
					oldestUse = v.lastUsed
				}
			}
		}
		if oldestIdx < 0 {
			break
		}
		if victim := st.cache[oldestIdx]; victim != nil && victim.bitmap != nil {
			victim.bitmap.ReleasePixels()
		}
		delete(st.cache, oldestIdx)
	}
}

func (s *TabSurface) renderPDFPreview(
	c *ui.Context,
	previewTop float32,
	onReveal func(path string),
	onOpenExternal func(path string),
) {
	pal := theme.Ocean()
	syncMode := testing.Testing() || blockui.IsProbeEnabled()
	s.ensurePDFOpened(syncMode)

	st := &s.pdf
	st.mu.Lock()
	loading := st.loading
	loadErr := st.loadErr
	pageSizes := st.pageSizes
	st.mu.Unlock()

	if loadErr != nil {
		s.renderPDFErrorStage(c, pal, loadErr, onReveal, onOpenExternal)
		return
	}

	canvasBG := pal.SettingsBG
	if pal.Dark {
		canvasBG = pal.Paper
	}

	root := ui.Box(c.Key("pdf-preview-stage")).Fill().MinWidth(0).MinHeight(0).Background(canvasBG)
	blockui.Probe(root, "pdf-preview-stage")
	root.Children(func() {
		if loading || len(pageSizes) == 0 {
			ui.Column(c.Key("pdf-loading-stage")).Fill().Center().Gap(theme.Space10).Children(func() {
				icons.Duo(c, icons.FilePdf, theme.EmptyMascotCompactSize, false)
				ui.Text(c, theme.Tr("正在打开 PDF…", "Opening PDF…")).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary)
			})
			return
		}

		vpW, vpH := previewStageSize(c, root)
		if vpW <= 0 {
			vpW = 900
		}
		if vpH <= 0 {
			vpH = 680
		}
		st.lastVPW = vpW
		st.lastVPH = vpH

		scale := s.effectivePDFScale(vpW, vpH, previewTop, pageSizes)
		if math.Abs(float64(scale-st.lastScale)) > 0.001 {
			st.lastScale = scale
		}
		s.FitScale = scale

		topPad := previewTop + theme.Space20
		bottomPad := pdfDockBottomClear
		if s.inlinePDF {
			bottomPad = theme.Space20
		}
		pageGap := theme.Space16

		slots := make([]pdfPageSlot, len(pageSizes))
		yCursor := topPad
		for i, sz := range pageSizes {
			dw := max(sz.Width*pdfPointToDIP*scale, 48)
			dh := max(sz.Height*pdfPointToDIP*scale, 48)
			slots[i] = pdfPageSlot{index: i, w: dw, h: dh, top: yCursor}
			yCursor += dh
			if i < len(pageSizes)-1 {
				yCursor += pageGap
			}
		}

		if st.hasRestoreScroll || st.hasRestorePage {
			if st.hasRestoreScroll && st.restoreScrollY > 0 {
				st.scroll.Y = st.restoreScrollY
			} else if st.hasRestorePage && st.restorePage >= 0 && st.restorePage < len(slots) {
				st.scroll.Y = max(slots[st.restorePage].top-topPad, 0)
			}
			st.hasRestoreScroll = false
			st.hasRestorePage = false
		}
		if st.hasPendingPg {
			target := st.pendingPage
			if target >= 0 && target < len(slots) {
				targetY := max(slots[target].top-topPad, 0)
				st.scroll.ScrollTo(st.scroll.X, targetY, ui.Animation{Duration: 180 * time.Millisecond})
			}
			st.hasPendingPg = false
		}

		// Handle keyboard navigation and clipboard shortcuts when no text field or sidebar owns focus.
		if s.shortcutsAllowed && !c.FocusTakesText() {
			mac := theme.IsMacOS()
			switch {
			case c.Shortcut(ui.Cmd, ui.KeyA):
				st.allSelected = true
				if s.OnNotify != nil {
					s.OnNotify(
						theme.Tr("已全选 PDF 文本，按 ", "Selected all PDF text — press ")+blockui.FormatShortcutDisplay("cmd-c")+theme.Tr(" 复制", " to copy"),
						"info",
					)
				}
				c.Invalidate()
			case c.Shortcut(ui.Cmd, ui.KeyC) || (!mac && c.Shortcut(ui.Ctrl, ui.KeyInsert)):
				st.mu.Lock()
				doc := st.doc
				st.mu.Unlock()
				if doc != nil {
					copyAll := st.allSelected
					st.allSelected = false
					var txt string
					if copyAll {
						txt, _ = doc.FullText()
					} else {
						txt, _ = doc.PageText(st.currentPage)
						if strings.TrimSpace(txt) == "" {
							txt, _ = doc.FullText()
						}
					}
					if strings.TrimSpace(txt) != "" {
						c.Services().WriteClipboard(txt)
						if s.OnNotify != nil {
							if copyAll {
								s.OnNotify(theme.Tr("已复制 PDF 全文", "Copied all PDF text"), "success")
							} else {
								s.OnNotify(theme.Tr("已复制当前页文本", "Copied current page text"), "success")
							}
						}
					} else if s.OnNotify != nil {
						s.OnNotify(theme.Tr("当前 PDF 页面没有可复制文本", "No selectable text found on this PDF page"), "info")
					}
				}
				c.Invalidate()
			case st.allSelected && c.Shortcut(0, ui.KeyEscape):
				st.allSelected = false
				c.Invalidate()
			case c.Shortcut(0, ui.KeyPageDown), c.Shortcut(0, ui.KeyRight), c.Shortcut(0, ui.KeySpace):
				if st.currentPage < len(slots)-1 {
					s.jumpPDFPage(st.currentPage + 1)
					c.Invalidate()
				}
			case c.Shortcut(0, ui.KeyPageUp), c.Shortcut(0, ui.KeyLeft), c.Shortcut(ui.Shift, ui.KeySpace):
				if st.currentPage > 0 {
					s.jumpPDFPage(st.currentPage - 1)
					c.Invalidate()
				}
			case c.Shortcut(0, ui.KeyDown):
				step := max(vpH*0.25, 120)
				st.scroll.ScrollTo(st.scroll.X, st.scroll.Y+step, ui.Animation{Duration: 120 * time.Millisecond})
				c.Invalidate()
			case c.Shortcut(0, ui.KeyUp):
				step := max(vpH*0.25, 120)
				st.scroll.ScrollTo(st.scroll.X, max(st.scroll.Y-step, 0), ui.Animation{Duration: 120 * time.Millisecond})
				c.Invalidate()
			case c.Shortcut(0, ui.KeyHome) || (mac && c.Shortcut(ui.Cmd, ui.KeyUp)) || (!mac && c.Shortcut(ui.Ctrl, ui.KeyHome)):
				s.jumpPDFPage(0)
				c.Invalidate()
			case c.Shortcut(0, ui.KeyEnd) || (mac && c.Shortcut(ui.Cmd, ui.KeyDown)) || (!mac && c.Shortcut(ui.Ctrl, ui.KeyEnd)):
				s.jumpPDFPage(len(slots) - 1)
				c.Invalidate()
			}
		}

		// Determine current page and visible window from scroll position.
		scrollY := st.scroll.Y
		viewTop := scrollY
		viewBottom := scrollY + vpH
		viewCenter := scrollY + vpH*0.45

		firstVis, lastVis := len(slots)-1, 0
		bestPage := st.currentPage
		bestDist := float32(math.MaxFloat32)
		for i, sl := range slots {
			slBottom := sl.top + sl.h
			if slBottom >= viewTop-vpH*0.5 && sl.top <= viewBottom+vpH*0.5 {
				if i < firstVis {
					firstVis = i
				}
				if i > lastVis {
					lastVis = i
				}
			}
			center := sl.top + sl.h*0.5
			dist := float32(math.Abs(float64(center - viewCenter)))
			if dist < bestDist {
				bestDist = dist
				bestPage = i
			}
		}
		if firstVis > lastVis {
			firstVis = 0
			lastVis = min(len(slots)-1, 1)
		}
		if !st.hasPendingPg && bestPage >= 0 && bestPage < len(slots) {
			if s.inlinePDF && st.currentPage != bestPage {
				c.Invalidate()
			}
			st.currentPage = bestPage
		}
		if !s.inlinePDF || (s.inlineNotePath != "" && s.inlineEmbedKey != "") {
			zMode := pdfZoomModeString(st.zoomMode)
			if st.currentPage != st.lastSavedPage ||
				math.Abs(float64(st.scroll.Y-st.lastSavedScrollY)) >= 2 ||
				zMode != st.lastSavedZoom ||
				(st.zoomMode == pdfZoomManual && math.Abs(float64(s.Zoom-st.lastSavedScale)) >= 0.005) {
				st.lastSavedPage = st.currentPage
				st.lastSavedScrollY = st.scroll.Y
				st.lastSavedZoom = zMode
				st.lastSavedScale = s.Zoom
				s.persistViewState()
			}
		}

		renderStart := max(firstVis-pdfPrefetchMargin, 0)
		renderEnd := min(lastVis+pdfPrefetchMargin, len(slots)-1)
		rasterScale := max(pdfRasterMinScale*max(c.Zoom(), 1.0), pdfRasterMinScale)

		scrollEl := blockui.ScrollBoth(c.Key("pdf-scroll"), &st.scroll).Fill().MinWidth(0).MinHeight(0)
		scrollEl.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputZoom && ev.Scale > 0 && math.Abs(float64(ev.Scale-1)) > 0.001 {
				next := s.effectivePDFScale(vpW, vpH, previewTop, pageSizes) * ev.Scale
				s.setPDFZoomManual(next)
				c.Invalidate()
				return true
			}
			if ev.Kind == ui.InputScroll && (ev.Mods&(ui.Super|ui.Ctrl)) != 0 && ev.DY != 0 {
				factor := float32(math.Exp(float64(-ev.DY) * 0.004))
				next := s.effectivePDFScale(vpW, vpH, previewTop, pageSizes) * factor
				s.setPDFZoomManual(next)
				c.Invalidate()
				return true
			}
			return false
		})
		scrollEl.Children(func() {
			ui.Column(c.Key("pdf-pages-column")).
				MinWidth(vpW).MinHeight(vpH).
				Padding(topPad, theme.Space24, bottomPad, theme.Space24).
				AlignItems(ui.Center).
				Gap(pageGap).
				Children(func() {
					for i, sl := range slots {
						var bmp *ui.Bitmap
						if i >= renderStart && i <= renderEnd {
							pxW := max(int(math.Round(float64(sl.w*rasterScale))), 1)
							pxH := max(int(math.Round(float64(sl.h*rasterScale))), 1)
							bmp = s.requestPDFPageRender(i, pxW, pxH, syncMode)
						}
						pageCard := ui.Box(c.Key(fmt.Sprintf("pdf-page-%d", i))).
							Size(sl.w, sl.h).Shrink(0).
							Radius(theme.RadiusSM).Clip().
							Background(pal.Card).
							Border(1, pal.Hairline)
						blockui.Elevate(pageCard, theme.ElevationCard)
						if bmp != nil {
							pageCard.Children(func() {
								ui.Image(c, bmp).Size(sl.w, sl.h)
							})
						}
					}
				})
		})

		if !s.inlinePDF {
			s.renderPDFToolbarDock(c, pal, len(slots), scale, onReveal, onOpenExternal)
		}
	})
}

func (s *TabSurface) renderPDFToolbarDock(
	c *ui.Context,
	pal theme.Palette,
	pageCount int,
	scale float32,
	onReveal func(path string),
	onOpenExternal func(path string),
) {
	st := &s.pdf
	glassMode := theme.GlassShellEnabled()
	btnSize := theme.GlassCapsuleBtnSize
	btnIcon := theme.IconInline
	modPrefix := "Ctrl+"
	if theme.IsMacOS() {
		modPrefix = "⌘"
	}

	dock := ui.Row(c.Key("pdf-toolbar-dock")).Absolute().
		Left(theme.Space12).Right(theme.Space12).Bottom(theme.Space16).
		Justify(ui.Center).AlignItems(ui.Center).PassThrough()
	dock.Children(func() {
		capsule := ui.Row(c.Key("pdf-toolbar-capsule")).
			Padding(0, theme.Space6, 0, theme.Space6).
			Gap(theme.Space2).
			AlignItems(ui.Center)
		if glassMode {
			blockui.ToolbarCapsule(c, capsule)
		} else {
			blockui.FloatingSurface(capsule, blockui.FloatingPopover).
				Height(theme.GlassCapsuleHeight).
				Radius(theme.RadiusPill)
		}
		blockui.Probe(capsule, "pdf-toolbar-capsule")
		capsule.Children(func() {
			// Group 1: Page navigation
			prevBtn := blockui.IconButton(c, icons.ChevronUp, blockui.IconButtonOptions{
				ID:           "pdf-prev-page",
				Tooltip:      theme.Tr("上一页", "Previous Page"),
				Shortcut:     "PgUp",
				TooltipAbove: true,
				Size:         btnSize,
				IconSize:     btnIcon,
				Radius:       theme.RadiusPill,
				Disabled:     st.currentPage <= 0,
			})
			if prevBtn.Clicked() {
				s.jumpPDFPage(st.currentPage - 1)
				c.Invalidate()
			}

			pageText := fmt.Sprintf("%d / %d", st.currentPage+1, pageCount)
			pageChip := blockui.Chip(c, blockui.ChipOptions{
				ID:    "pdf-page-indicator",
				Label: pageText,
				Style: blockui.ChipMuted,
			})
			blockui.TooltipShortcut(
				c,
				pageChip,
				fmt.Sprintf(theme.Tr("第 %d 页，共 %d 页（点击回到首页）", "Page %d of %d (click for first page)"), st.currentPage+1, pageCount),
				"Home",
			)
			if pageChip.Clicked() && st.currentPage > 0 {
				s.jumpPDFPage(0)
				c.Invalidate()
			}

			nextBtn := blockui.IconButton(c, icons.ChevronDown, blockui.IconButtonOptions{
				ID:           "pdf-next-page",
				Tooltip:      theme.Tr("下一页", "Next Page"),
				Shortcut:     "PgDn",
				TooltipAbove: true,
				Size:         btnSize,
				IconSize:     btnIcon,
				Radius:       theme.RadiusPill,
				Disabled:     st.currentPage >= pageCount-1,
			})
			if nextBtn.Clicked() {
				s.jumpPDFPage(st.currentPage + 1)
				c.Invalidate()
			}

			renderPDFToolbarDivider(c, pal)

			// Group 2: Zoom controls
			zoomOutBtn := blockui.IconButton(c, icons.TbMinus, blockui.IconButtonOptions{
				ID:           "pdf-zoom-out",
				Tooltip:      theme.Tr("缩小", "Zoom Out"),
				Shortcut:     modPrefix + "-",
				TooltipAbove: true,
				Size:         btnSize,
				IconSize:     btnIcon,
				Radius:       theme.RadiusPill,
				Disabled:     scale <= pdfMinZoom+0.001,
			})
			if zoomOutBtn.Clicked() {
				s.handlePDFZoom(-1)
				c.Invalidate()
			}

			pct := int(math.Round(float64(scale * 100)))
			zoomChip := blockui.Chip(c, blockui.ChipOptions{
				ID:    "pdf-zoom-reset",
				Label: fmt.Sprintf("%d%%", pct),
				Style: blockui.ChipDefault,
			})
			zoomResetLabel := theme.Tr("恢复 100%", "Actual Size (100%)")
			if st.zoomMode == pdfZoomManual && math.Abs(float64(scale-1.0)) < 0.01 {
				zoomResetLabel = theme.Tr("适应宽度", "Fit Width")
			}
			blockui.TooltipShortcut(c, zoomChip, zoomResetLabel, modPrefix+"0")
			if zoomChip.Clicked() {
				s.handlePDFZoom(0)
				c.Invalidate()
			}

			zoomInBtn := blockui.IconButton(c, icons.TbPlus, blockui.IconButtonOptions{
				ID:           "pdf-zoom-in",
				Tooltip:      theme.Tr("放大", "Zoom In"),
				Shortcut:     modPrefix + "+",
				TooltipAbove: true,
				Size:         btnSize,
				IconSize:     btnIcon,
				Radius:       theme.RadiusPill,
				Disabled:     scale >= pdfMaxZoom-0.001,
			})
			if zoomInBtn.Clicked() {
				s.handlePDFZoom(1)
				c.Invalidate()
			}

			fitTip := theme.Tr("适应整页", "Fit Page")
			if st.zoomMode == pdfZoomFitPage {
				fitTip = theme.Tr("适应宽度", "Fit Width")
			}
			fitBtn := blockui.IconButton(c, icons.Maximize, blockui.IconButtonOptions{
				ID:           "pdf-zoom-fit",
				Tooltip:      fitTip,
				TooltipAbove: true,
				Size:         btnSize,
				IconSize:     btnIcon,
				Radius:       theme.RadiusPill,
				Active:       st.zoomMode != pdfZoomManual,
			})
			if fitBtn.Clicked() {
				if st.zoomMode == pdfZoomFitWidth {
					s.setPDFZoomFit(pdfZoomFitPage)
				} else {
					s.setPDFZoomFit(pdfZoomFitWidth)
				}
				c.Invalidate()
			}

			renderPDFToolbarDivider(c, pal)

			// Group 3: Local file actions
			if onReveal != nil {
				revBtn := blockui.IconButton(c, icons.FolderReveal, blockui.IconButtonOptions{
					ID:           "pdf-reveal",
					Tooltip:      revealFileLabel(),
					TooltipAbove: true,
					Size:         btnSize,
					IconSize:     btnIcon,
					Radius:       theme.RadiusPill,
				})
				if revBtn.Clicked() {
					onReveal(s.Path)
				}
			}

			if onOpenExternal != nil {
				openBtn := blockui.IconButton(c, icons.LinkOpen, blockui.IconButtonOptions{
					ID:           "pdf-open-external",
					Tooltip:      theme.Tr("用默认应用打开", "Open in Default App"),
					TooltipAbove: true,
					Size:         btnSize,
					IconSize:     btnIcon,
					Radius:       theme.RadiusPill,
				})
				if openBtn.Clicked() {
					onOpenExternal(s.Path)
				}
			}
		})
	})
}

func renderPDFToolbarDivider(c *ui.Context, pal theme.Palette) {
	ui.Box(c).Width(1).Height(theme.IconAction).Shrink(0).
		Margin(0, theme.Space4, 0, theme.Space4).
		Background(pal.Hairline)
}

func (s *TabSurface) renderPDFErrorStage(
	c *ui.Context,
	pal theme.Palette,
	err error,
	onReveal func(path string),
	onOpenExternal func(path string),
) {
	reason := theme.Tr("无法预览此 PDF 文件，可使用默认应用打开。", "Unable to preview this PDF. You can open it in your default app.")
	switch {
	case errors.Is(err, pdf.ErrLocked):
		reason = theme.Tr("此 PDF 文件受密码保护，请在默认应用中打开查看。", "This PDF is password-protected. Open it in your default app to view.")
	case errors.Is(err, pdf.ErrEmpty):
		reason = theme.Tr("此 PDF 文件不包含可预览的页面。", "This PDF has no previewable pages.")
	}

	c.Key("pdf-preview-failed")
	stage := blockui.EmptyStage(c, pal.Paper, theme.EmptyStateWidth, func() {
		icons.Mascot(c, icons.MascotReadError, theme.EmptyMascotSize)
		blockui.EmptyHeading(c, filepath.Base(s.Path))
		blockui.EmptyLead(c, reason).MaxWidth(theme.EmptyActionWidth).MinWidth(0).Wrap()
		ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Wrap().Margin(theme.Space20, 0, 0, 0).Children(func() {
			if onOpenExternal != nil {
				icExt := icons.LinkOpen
				openBtn := blockui.ActionButton(c, "pdf-open-external-fallback", theme.Tr("用默认应用打开", "Open in Default App"), &icExt, blockui.ButtonPrimary, false)
				if openBtn.Clicked() {
					onOpenExternal(s.Path)
				}
			}
			if onReveal != nil {
				icRev := icons.FolderReveal
				revBtn := blockui.ActionButton(c, "pdf-reveal-fallback", revealFileLabel(), &icRev, blockui.ButtonSecondary, false)
				if revBtn.Clicked() {
					onReveal(s.Path)
				}
			}
		})
	})
	blockui.Probe(stage, "pdf-preview-failed")
}
