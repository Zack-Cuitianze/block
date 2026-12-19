package ui

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	lightboxMinZoom        float32 = 0.25
	lightboxMaxZoom        float32 = 4.0
	lightboxZoomStep       float32 = 1.2
	lightboxPanStep        float32 = 80
	lightboxChromeIdleHide         = 2500 * time.Millisecond
)

// windowFullscreenCooldown blocks a new native fullscreen request while the
// previous macOS space transition may still be animating; toggling mid-transition
// can wedge the window server.
const windowFullscreenCooldown = 1500 * time.Millisecond

var (
	windowFullscreenMu  sync.RWMutex
	windowIsFullscreen  func() bool
	windowSetFullscreen func(bool)
	windowFullscreenAt  time.Time
)

// SetWindowFullscreenProvider registers host window fullscreen hooks so any
// RenderLightbox instance can enter or leave native OS fullscreen on demand.
func SetWindowFullscreenProvider(isFS func() bool, setFS func(bool)) {
	windowFullscreenMu.Lock()
	windowIsFullscreen = isFS
	windowSetFullscreen = setFS
	windowFullscreenMu.Unlock()
}

func hasWindowFullscreen() bool {
	windowFullscreenMu.RLock()
	ok := windowIsFullscreen != nil && windowSetFullscreen != nil
	windowFullscreenMu.RUnlock()
	return ok
}

func isWindowFullscreen() bool {
	windowFullscreenMu.RLock()
	fn := windowIsFullscreen
	windowFullscreenMu.RUnlock()
	if fn == nil {
		return false
	}
	return fn()
}

// MacTrafficLightClear reports whether the macOS traffic lights are on screen
// and need left clearance; they hide in full screen.
func MacTrafficLightClear() bool {
	return theme.IsMacOS() && !isWindowFullscreen()
}

func setWindowFullscreen(fs bool) {
	windowFullscreenMu.Lock()
	fn := windowSetFullscreen
	now := time.Now()
	if fn == nil || (!windowFullscreenAt.IsZero() && now.Sub(windowFullscreenAt) < windowFullscreenCooldown) {
		windowFullscreenMu.Unlock()
		return
	}
	windowFullscreenAt = now
	windowFullscreenMu.Unlock()
	fn(fs)
}

// LightboxItem describes one attachment, image, animated GIF, or video rendered inside RenderLightbox.
type LightboxItem struct {
	ID            string
	Name          string
	Meta          string
	MetaTags      []string
	IsImage       bool
	IsVideo       bool
	IsAnimation   bool
	Image         ui.ImageSource
	Video         *ui.VideoPlayer
	ImageW        int
	ImageH        int
	OpenURL       string
	TextPreview   string
	TextTruncated bool
	Unavailable   bool
	Loading       bool
	CanRemove     bool
}

// LightboxState holds the open/index/zoom/scroll/video state for RenderLightbox.
type LightboxState struct {
	Open          bool
	Index         int
	Zoom          float32
	FitMode       bool
	FitScale      float32
	Scroll        ui.ScrollState
	CopiedUntil   time.Time
	Video         VideoControlState
	VideoFillMode bool

	panDragging       bool
	panScrollStartX   float32
	panScrollStartY   float32
	panMoved          bool
	enteredFullscreen bool
	chromeLastActive  time.Time
	chromePointerX    float32
	chromePointerY    float32
	chromeHasPointer  bool
	toolbarHovered    bool
}

// LightboxCallbacks supplies optional actions triggered from the lightbox chrome.
type LightboxCallbacks struct {
	OnClose       func()
	OnSelect      func(index int)
	OnCopy        func(index int) bool
	OnReveal      func(index int)
	OnOpenURL     func(index int)
	OnRequestLoad func(index int)
	OnRemove      func(index int)
}

type lightboxLocalKey struct{}

type lightboxLocalState struct {
	mountedFrames int
	lastIndex     int
}

// ResetView restores fit-to-viewport zoom, clears pan/scroll state, and resets transient video UI state.
func (s *LightboxState) ResetView() {
	if s == nil {
		return
	}
	s.Zoom = 1.0
	s.FitMode = true
	s.FitScale = 0
	s.Scroll = ui.ScrollState{}
	s.VideoFillMode = false
	s.panDragging = false
	s.panMoved = false
	s.chromeLastActive = time.Time{}
	s.chromeHasPointer = false
	s.toolbarHovered = false
	s.Video.ResetTransient()
}

func clampLightboxZoom(z, minZoom float32) float32 {
	if minZoom <= 0 || minZoom > lightboxMinZoom {
		minZoom = lightboxMinZoom
	}
	if z < minZoom {
		return minZoom
	}
	if z > lightboxMaxZoom {
		return lightboxMaxZoom
	}
	return z
}

func effectiveMinZoom(fitScale float32) float32 {
	if fitScale > 0 && fitScale < lightboxMinZoom {
		return fitScale
	}
	return lightboxMinZoom
}

func lightboxRevealLabel() string {
	if theme.IsMacOS() {
		return theme.Tr("在访达中显示", "Reveal in Finder")
	}
	return theme.Tr("在文件管理器中显示", "Show in File Manager")
}

// lightboxTitlebarClearance returns the height of the hidden-titlebar window
// controls band (macOS traffic lights, Windows/Linux caption buttons), or 0
// in fullscreen and natively framed windows.
func lightboxTitlebarClearance(tb ui.TitleBar) float32 {
	clearance := max(tb.Bottom, tb.Height)
	if clearance <= 0 && (tb.Left > 0 || tb.Right > 0) {
		clearance = theme.HeightControl
	}
	return clearance
}

// RenderLightbox renders a full-window Ocean Paper attachment and image lightbox overlay.
func RenderLightbox(c *ui.Context, id string, st *LightboxState, items []LightboxItem, cb LightboxCallbacks) {
	RenderLightboxByIndex(c, id, st, len(items), func(i int) LightboxItem { return items[i] }, cb)
}

// RenderLightboxByIndex requests only the active item and visible thumbnails.
// Keep indices absolute so navigation can wrap or jump within a single frame.
func RenderLightboxByIndex(c *ui.Context, id string, st *LightboxState, count int, itemAt func(int) LightboxItem, cb LightboxCallbacks) {
	if st == nil || !st.Open || count <= 0 || itemAt == nil {
		return
	}
	if id == "" {
		id = "lightbox"
	}
	if st.Index < 0 {
		st.Index = 0
	} else if st.Index >= count {
		st.Index = count - 1
	}
	if st.Zoom <= 0 {
		st.Zoom = 1.0
	}

	pal := theme.Ocean()
	item := itemAt(st.Index)
	displayName := item.Name
	if displayName == "" {
		displayName = theme.Tr("未命名附件", "Untitled attachment")
	}
	multi := count > 1
	itemCanZoom := func(it LightboxItem) bool {
		if it.Loading || it.Unavailable || it.IsVideo {
			return false
		}
		return (it.IsImage && it.Image != nil) || (it.IsAnimation && it.Video != nil)
	}
	itemHasActiveVideo := func(it LightboxItem) bool {
		return it.IsVideo && it.Video != nil && !it.Loading && !it.Unavailable
	}
	itemHasVideoPoster := func(it LightboxItem) bool {
		return it.IsVideo && it.Video == nil && it.Image != nil && !it.Unavailable
	}
	closeLightbox := func() {
		if item.Video != nil {
			st.Video.EndPlayerBoost(item.Video)
		}
		if st.enteredFullscreen {
			st.enteredFullscreen = false
			if isWindowFullscreen() {
				setWindowFullscreen(false)
			}
		}
		st.Open = false
		if cb.OnClose != nil {
			cb.OnClose()
		}
	}

	toggleWindowFullscreen := func() {
		if !hasWindowFullscreen() {
			return
		}
		if isWindowFullscreen() {
			st.enteredFullscreen = false
			setWindowFullscreen(false)
		} else {
			st.enteredFullscreen = true
			setWindowFullscreen(true)
		}
	}

	selectItem := func(idx int) {
		if idx < 0 || idx >= count || idx == st.Index {
			return
		}
		if item.IsVideo && item.Video != nil {
			st.Video.EndPlayerBoost(item.Video)
			item.Video.Pause()
		}
		st.Index = idx
		st.ResetView()
		st.CopiedUntil = time.Time{}
		if cb.OnSelect != nil {
			cb.OnSelect(idx)
		}
	}

	panStage := func(dx, dy float32) {
		st.Scroll.X = min(max(st.Scroll.X+dx, 0), max(st.Scroll.MaxX, 0))
		st.Scroll.Y = min(max(st.Scroll.Y+dy, 0), max(st.Scroll.MaxY, 0))
	}

	stepZoom := func(factor float32) {
		minZ := effectiveMinZoom(st.FitScale)
		base := st.Zoom
		if st.FitMode && st.FitScale > 0 {
			base = st.FitScale
		}
		next := clampLightboxZoom(base*factor, minZ)
		if factor < 1 && next <= minZ+0.001 && st.FitScale > 0 && st.FitScale <= lightboxMinZoom {
			st.FitMode = true
			st.Zoom = 1.0
			st.Scroll = ui.ScrollState{}
			return
		}
		st.Zoom = next
		st.FitMode = false
	}

	setActualZoom := func() {
		st.FitMode = false
		st.Zoom = 1.0
		st.Scroll = ui.ScrollState{}
	}

	setFitZoom := func() {
		st.FitMode = true
		st.Zoom = 1.0
		st.Scroll = ui.ScrollState{}
		st.panDragging = false
		st.panMoved = false
	}

	ui.Overlay(c, func() {
		loadVideoIcons()
		layer := ui.Column(c.Key(id + "-layer")).
			Absolute().Left(0).Right(0).Top(0).Bottom(0).
			Modal().TabStop(false).FocusRing(false).Role(ui.RoleDialog).Label(displayName).
			Transition(lightboxLayerTransition())
		ApplyUIFontFeatures(layer)
		Probe(layer, id)
		card, bounds := mediaWindow(c, layer, id)
		card.Background(pal.LightboxScrim())
		Probe(card, id+"-scrim")

		local := ui.Local(layer, lightboxLocalKey{}, func() lightboxLocalState {
			return lightboxLocalState{lastIndex: -1}
		})
		indexChanged := local.lastIndex != st.Index
		local.lastIndex = st.Index

		now := c.Now()
		wakeChrome := func() {
			st.chromeLastActive = now
		}
		if st.chromeLastActive.IsZero() || indexChanged {
			wakeChrome()
		}
		if px, py, ok := layer.PointerPosition(); ok {
			if !st.chromeHasPointer || math.Abs(float64(px-st.chromePointerX)) > 1.0 || math.Abs(float64(py-st.chromePointerY)) > 1.0 {
				st.chromePointerX = px
				st.chromePointerY = py
				st.chromeHasPointer = true
				wakeChrome()
			}
		}

		// Keyboard shortcuts on the modal overlay.
		if layer.OverlayShortcut(0, ui.KeyEscape) {
			if st.enteredFullscreen && isWindowFullscreen() {
				st.enteredFullscreen = false
				setWindowFullscreen(false)
				wakeChrome()
				return
			}
			closeLightbox()
			return
		}
		if multi {
			if layer.OverlayShortcut(ui.Cmd, ui.KeyLeft) ||
				layer.OverlayShortcut(0, ui.KeyPageUp) ||
				layer.OverlayShortcut(0, ui.KeyBracketLeft) {
				selectItem((st.Index - 1 + count) % count)
				wakeChrome()
			} else if layer.OverlayShortcut(ui.Cmd, ui.KeyRight) ||
				layer.OverlayShortcut(0, ui.KeyPageDown) ||
				layer.OverlayShortcut(0, ui.KeyBracketRight) {
				selectItem((st.Index + 1) % count)
				wakeChrome()
			}
		}

		// Re-resolve active item in case Cmd+Arrow / PageUp / PageDown switched index.
		item = itemAt(st.Index)
		canZoom := itemCanZoom(item)
		activeVideo := itemHasActiveVideo(item)

		if activeVideo {
			if !st.Video.menuOpen {
				var onF func()
				if hasWindowFullscreen() {
					onF = func() {
						wakeChrome()
						toggleWindowFullscreen()
					}
				}
				handleVideoShortcuts(c, &layer, &layer, item.Video, &st.Video, true, onF, nil, nil)
			}
		} else {
			if hasWindowFullscreen() && layer.OverlayShortcut(0, ui.KeyF) && !c.ShortcutRepeated() {
				toggleWindowFullscreen()
				wakeChrome()
			}
			if canZoom && !st.FitMode && st.Scroll.MaxX > 0.5 {
				if layer.OverlayShortcut(0, ui.KeyLeft) {
					panStage(-lightboxPanStep, 0)
				} else if layer.OverlayShortcut(0, ui.KeyRight) {
					panStage(lightboxPanStep, 0)
				}
			} else if multi {
				if layer.OverlayShortcut(0, ui.KeyLeft) {
					selectItem((st.Index - 1 + count) % count)
				} else if layer.OverlayShortcut(0, ui.KeyRight) {
					selectItem((st.Index + 1) % count)
				}
			}

			if canZoom && !st.FitMode && st.Scroll.MaxY > 0.5 {
				if layer.OverlayShortcut(0, ui.KeyUp) {
					panStage(0, -lightboxPanStep)
				} else if layer.OverlayShortcut(0, ui.KeyDown) {
					panStage(0, lightboxPanStep)
				}
			} else if multi {
				if layer.OverlayShortcut(0, ui.KeyUp) {
					selectItem((st.Index - 1 + count) % count)
				} else if layer.OverlayShortcut(0, ui.KeyDown) {
					selectItem((st.Index + 1) % count)
				}
			}

			if item.IsAnimation && item.Video != nil {
				if (layer.Shortcut(0, ui.KeySpace) || layer.OverlayShortcut(0, ui.KeySpace)) && !c.ShortcutRepeated() {
					st.Video.TogglePlayPause(uiVideoTarget{p: item.Video}, c.Now())
				}
			}
		}

		if canZoom {
			if layer.OverlayShortcut(0, ui.KeyEqual) ||
				layer.OverlayShortcut(ui.Shift, ui.KeyEqual) ||
				layer.OverlayShortcut(ui.Cmd, ui.KeyEqual) ||
				layer.OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyEqual) {
				stepZoom(lightboxZoomStep)
			} else if layer.OverlayShortcut(0, ui.KeyMinus) || layer.OverlayShortcut(ui.Cmd, ui.KeyMinus) {
				stepZoom(1.0 / lightboxZoomStep)
			} else if layer.OverlayShortcut(0, ui.Key0) || layer.OverlayShortcut(ui.Cmd, ui.Key0) {
				setFitZoom()
			} else if layer.OverlayShortcut(0, ui.Key1) {
				setActualZoom()
			}
		}
		if cb.OnCopy != nil && layer.OverlayShortcut(ui.Cmd, ui.KeyC) && (canZoom || item.TextPreview != "" || item.OpenURL != "") {
			if cb.OnCopy(st.Index) {
				st.CopiedUntil = c.Now().Add(1500 * time.Millisecond)
				c.After(1505 * time.Millisecond)
			}
		}

		// Re-resolve active item if keyboard navigation switched index.
		item = itemAt(st.Index)
		displayName = item.Name
		if displayName == "" {
			displayName = theme.Tr("未命名附件", "Untitled attachment")
		}
		canZoom = itemCanZoom(item)
		activeVideo = itemHasActiveVideo(item)
		// Keep the stage and toolbar fixed as the poster gives way to playback.
		videoPosterPreview := itemHasVideoPoster(item)
		immersiveMedia := activeVideo || videoPosterPreview || canZoom
		if immersiveMedia {
			card.Background(pal.LightboxStageBG())
			SetWindowControlsDark(true)
		}

		chromeHidden := false
		if activeVideo && item.Video.Playing() &&
			!st.Video.Scrubbing && !st.Video.VolScrubbing && !st.Video.SpeedMenuOpen &&
			!st.Video.DockHovered && !st.toolbarHovered {
			idle := now.Sub(st.chromeLastActive)
			if idle >= lightboxChromeIdleHide {
				chromeHidden = true
			} else {
				c.After(lightboxChromeIdleHide - idle + 20*time.Millisecond)
			}
		}
		st.toolbarHovered = false

		vpWinW, vpWinH := bounds.W, bounds.H
		tb := TitleBar(c)
		titleClearance := lightboxTitlebarClearance(tb)
		hdrMetrics := mediaHeaderMetrics(c, bounds)
		isWinFS := isWindowFullscreen()
		canWinFS := hasWindowFullscreen()
		glassMode := theme.GlassShellEnabled()

		var (
			titleStripEl   ui.Element
			toolbarEl      ui.Element
			stageEl        ui.Element
			contentEl      ui.Element
			prevBtn        ui.Element
			nextBtn        ui.Element
			filmstripEl    ui.Element
			stageW         float32
			stageH         float32
			stagePadX      = theme.LightboxStagePad
			stagePadTop    = theme.LightboxStagePad
			stagePadBottom = theme.LightboxStagePad
			drawW          float32
			drawH          float32
		)

		headerH := hdrMetrics.Height
		filmstripBandH := theme.LightboxFilmstripThumb + theme.Space6*2 + theme.Space2 + theme.Space12
		if immersiveMedia {
			if activeVideo || videoPosterPreview {
				stagePadX = 0
				stagePadTop = 0
				stagePadBottom = 0
			} else {
				stagePadX = theme.Space12
				stagePadTop = theme.Space12
				stagePadBottom = theme.Space12
				if !chromeHidden {
					stagePadTop = headerH + theme.Space12
					if multi {
						stagePadBottom = filmstripBandH + theme.Space12
					}
				}
			}
		} else if multi {
			stagePadX = theme.LightboxStagePad + theme.HeightLarge
		}

		renderTopChrome := func() {
			darkChrome := immersiveMedia
			if darkChrome && chromeHidden {
				// Keep the hidden titlebar band draggable while controls are auto-hidden.
				if titleClearance > 0 {
					titleStripEl = ui.Row(c.Key(id+"-titlebar-strip")).
						FillWidth().Height(headerH).Shrink(0).
						Padding(0, tb.Right, 0, tb.Left)
					titleStripEl.Children(func() {
						ui.Box(c).Fill().DragWindow()
					})
				}
				return
			}

			titleFG := pal.Text
			mutedFG := pal.TextSecondary
			countBG := pal.Hover
			if darkChrome {
				titleFG = pal.LightboxChromeFG()
				mutedFG = pal.LightboxChromeMutedFG()
				countBG = pal.LightboxChromeHover()
			}

			toolbarH, actionGap := theme.GlassCapsuleHeight, theme.Space2

			renderLeftItems := func() {
				closeBtn := renderLightboxToolbarIcon(c, id+"-close", icons.Close, theme.Tr("关闭", "Close"), "esc", theme.GlassCapsuleBtnSize, theme.IconChrome, darkChrome, false, false, false)
				if closeBtn.Clicked() {
					closeLightbox()
				}

				leadIcon := icons.Note
				if item.IsVideo {
					leadIcon = icons.Video
				} else if item.IsImage || item.IsAnimation {
					leadIcon = icons.Image
				}
				leadColors := pal.DuoIconColors(mutedFG)
				if darkChrome {
					leadColors = pal.MonoIconColors(mutedFG)
				}
				icons.Draw(c, leadIcon, theme.IconAction, leadColors)

				ui.Text(c, displayName).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
					FontWeight(theme.WeightControl).TextColor(titleFG).
					SingleLine().Ellipsis("…").TruncateMiddle().Shrink(1).MinWidth(0)

				if tags := lightboxMetaTags(item); len(tags) > 0 {
					renderLightboxMetaTags(c, tags, true, mutedFG, countBG)
				}

				if multi {
					countText := fmt.Sprintf("%d / %d", st.Index+1, count)
					countEl := ui.Row(c.Key(id + "-count")).
						Height(theme.HeightMicro).PaddingX(theme.Space6).Shrink(0).
						Center().Radius(theme.RadiusPill).Background(countBG)
					countEl.Children(func() {
						ui.Text(c, countText).
							FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
							FontWeight(theme.WeightMono).TextColor(mutedFG).SingleLine()
					})
					Probe(countEl, id+"-count")
				}
			}

			renderRightItems := func() {
				itemKey := item.ID
				if itemKey == "" {
					itemKey = fmt.Sprintf("idx-%d", st.Index)
				}
				if canZoom {
					minZ := effectiveMinZoom(st.FitScale)
					effectiveZoom := clampLightboxZoom(st.Zoom, minZ)
					if st.FitMode {
						if st.FitScale > 0 {
							effectiveZoom = st.FitScale
						} else if item.ImageW > 0 && item.ImageH > 0 && vpWinW > 0 && vpWinH > 0 {
							estAvailW := max(vpWinW-2*stagePadX, 1)
							estAvailH := max(vpWinH-stagePadTop-stagePadBottom, 1)
							effectiveZoom = min(float32(1.0), min(estAvailW/float32(item.ImageW), estAvailH/float32(item.ImageH)))
							minZ = effectiveMinZoom(effectiveZoom)
						} else {
							effectiveZoom = 1.0
						}
					}
					pctText := fmt.Sprintf("%d%%", int(math.Round(float64(effectiveZoom*100))))

					zoomButtonH := theme.GlassCapsuleBtnSize
					zoomCluster := ui.Row(c.Key(id + "-zoom")).
						Height(zoomButtonH).AlignItems(ui.Center).Gap(theme.Space2)
					Probe(zoomCluster, id+"-zoom")

					zoomCluster.Children(func() {
						outBtn := renderLightboxToolbarIcon(c, id+"-zoom-out", icons.TbMinus, theme.Tr("缩小", "Zoom out"), "-", zoomButtonH, theme.IconInline, darkChrome, false, false, effectiveZoom <= minZ+0.001)
						if outBtn.Clicked() {
							stepZoom(1.0 / lightboxZoomStep)
						}

						pctBtn := ui.ButtonBase(c.Key(id + "-zoom-pct")).
							Height(zoomButtonH).PaddingX(theme.Space6).
							Center().Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(pctText)
						if glassMode {
							styleLightboxToolbarButton(c, pctBtn, pal, darkChrome, false, false)
						} else {
							bg := ui.Transparent
							if pctBtn.Pressed() {
								if darkChrome {
									bg = pal.LightboxChromeActive()
								} else {
									bg = pal.Selected
								}
							} else if pctBtn.Hovered() {
								if darkChrome {
									bg = pal.LightboxChromeHover()
								} else {
									bg = pal.Hover
								}
							}
							AnimateSurfaceColors(pctBtn, bg, ui.Transparent, false)
						}
						RichTooltip(c, pctBtn, TooltipSpec{
							Placement: TooltipBelow,
							Rows: []TooltipRow{{
								Trigger:  theme.Tr("切换 100% / 适应窗口", "Toggle 100% / fit"),
								Shortcut: "1",
							}},
						})
						pctBtn.Children(func() {
							ApplyUIFontFeatures(
								ui.Text(c, pctText).
									FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
									FontWeight(theme.WeightControl).TextColor(titleFG).SingleLine(),
								"tnum",
							)
						})
						Probe(pctBtn, id+"-zoom-pct")
						if pctBtn.Clicked() {
							if st.FitMode {
								setActualZoom()
							} else {
								setFitZoom()
							}
						}

						inBtn := renderLightboxToolbarIcon(c, id+"-zoom-in", icons.TbPlus, theme.Tr("放大", "Zoom in"), "=", zoomButtonH, theme.IconInline, darkChrome, false, false, effectiveZoom >= lightboxMaxZoom-0.001)
						if inBtn.Clicked() {
							stepZoom(lightboxZoomStep)
						}

						fitLabel := theme.Tr("适应", "Fit")
						fitBtn := ui.ButtonBase(c.Key(id+"-zoom-fit")).
							Height(zoomButtonH).PaddingX(theme.Space10).
							Center().Radius(theme.RadiusPill).
							Cursor(ui.CursorPointer).Label(fitLabel)
						if glassMode {
							styleLightboxToolbarButton(c, fitBtn, pal, darkChrome, st.FitMode, false)
						} else {
							bg := ui.Transparent
							if st.FitMode || fitBtn.Pressed() {
								if darkChrome {
									bg = pal.LightboxChromeActive()
								} else {
									bg = pal.Selected
								}
							} else if fitBtn.Hovered() {
								if darkChrome {
									bg = pal.LightboxChromeHover()
								} else {
									bg = pal.Hover
								}
							}
							AnimateSurfaceColors(fitBtn, bg, ui.Transparent, st.FitMode)
						}
						RichTooltip(c, fitBtn, TooltipSpec{
							Placement: TooltipBelow,
							Rows: []TooltipRow{{
								Trigger:  theme.Tr("适应窗口", "Fit to window"),
								Shortcut: "0",
							}},
						})
						fitBtn.Children(func() {
							fitFG := titleFG
							if !st.FitMode && !fitBtn.Hovered() && !fitBtn.Pressed() {
								fitFG = mutedFG
							}
							ui.Text(c, fitLabel).
								FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
								FontWeight(theme.WeightControl).TextColor(fitFG).SingleLine()
						})
						Probe(fitBtn, id+"-zoom-fit")
						if fitBtn.Clicked() {
							setFitZoom()
						}
					})
					div := VDivider(c, theme.ToolbarDividerHeight).MarginX(theme.Space2)
					if darkChrome {
						div.Background(pal.LightboxChromeBorder())
					}
				}

				isImageItem := !item.IsVideo && (item.IsImage || item.IsAnimation)
				canCopy := canZoom || item.TextPreview != "" || item.OpenURL != ""
				if cb.OnCopy != nil && canCopy {
					copiedActive := !st.CopiedUntil.IsZero() && now.Before(st.CopiedUntil)
					if copiedActive {
						if rem := st.CopiedUntil.Sub(now); rem > 0 {
							c.After(rem + 5*time.Millisecond)
						}
					}
					copyIcon := icons.Copy
					copyTip := theme.Tr("复制", "Copy")
					if item.IsVideo && item.OpenURL != "" {
						copyTip = theme.Tr("复制链接", "Copy link")
					}
					if copiedActive {
						copyIcon = icons.Check
						copyTip = theme.Tr("已复制", "Copied")
					}
					copyShortcut := ""
					if canZoom || item.OpenURL != "" {
						copyShortcut = "cmd-c"
					}
					copyBtn := renderLightboxToolbarIcon(c, id+"-copy-"+itemKey, copyIcon, copyTip, copyShortcut, theme.IconButtonBox, theme.IconAction, darkChrome, copiedActive, false, item.Unavailable || item.Loading)
					Probe(copyBtn, id+"-copy")
					if copyBtn.Clicked() {
						if cb.OnCopy(st.Index) {
							st.CopiedUntil = c.Now().Add(1500 * time.Millisecond)
							c.After(1505 * time.Millisecond)
						}
					}
				}

				if !isImageItem && cb.OnOpenURL != nil && item.OpenURL != "" {
					openBtn := renderLightboxToolbarIcon(c, id+"-open-url-"+itemKey, icons.LinkOpen, theme.Tr("在浏览器中打开", "Open in browser"), "", theme.IconButtonBox, theme.IconAction, darkChrome, false, false, false)
					Probe(openBtn, id+"-open-url")
					if openBtn.Clicked() {
						cb.OnOpenURL(st.Index)
					}
				}

				if cb.OnReveal != nil && !item.Unavailable {
					revBtn := renderLightboxToolbarIcon(c, id+"-reveal-"+itemKey, icons.FolderReveal, lightboxRevealLabel(), "", theme.IconButtonBox, theme.IconAction, darkChrome, false, false, false)
					Probe(revBtn, id+"-reveal")
					if revBtn.Clicked() {
						cb.OnReveal(st.Index)
					}
				}

				if canWinFS && !activeVideo && !isImageItem {
					fsGlyph := svgVidExpand
					fsTip := theme.Tr("系统全屏", "System fullscreen")
					if isWinFS {
						fsGlyph = svgVidExitExpand
						fsTip = theme.Tr("退出全屏", "Exit fullscreen")
					}
					fsBtn := renderLightboxToolbarSVG(c, id+"-fullscreen", fsGlyph, fsTip, "F", darkChrome, isWinFS)
					Probe(fsBtn, id+"-fullscreen")
					if fsBtn.Clicked() {
						wakeChrome()
						toggleWindowFullscreen()
					}
				}

				// Contextual keyboard/mouse shortcuts help button.
				helpBtn := renderLightboxToolbarIcon(c, id+"-help", icons.HelpCircle, "", "", theme.GlassCapsuleBtnSize, theme.IconChrome, darkChrome, false, false, false)
				helpBtn.Label(theme.Tr("快捷键", "Shortcuts"))
				if activeVideo {
					rows := []lightboxShortcutRow{
						{Label: theme.Tr("播放 / 暂停", "Play / pause"), Keys: []string{theme.Tr("空格", "Space")}},
						{Label: theme.Tr("后退 / 快进 5 秒", "Seek ±5s"), Keys: []string{"←", "→"}},
						{Label: theme.Tr("3x 倍速播放", "Hold for 3x"), Keys: []string{theme.Tr("按住 →", "Hold →"), theme.Tr("右键", "Right-click")}},
						{Label: theme.Tr("调节音量", "Volume"), Keys: []string{"↑", "↓"}},
						{Label: theme.Tr("静音 / 循环", "Mute / loop"), Keys: []string{"M", "R"}},
						{Label: theme.Tr("调节倍速", "Speed"), Keys: []string{"<", ">"}},
					}
					if canWinFS {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("系统全屏", "System fullscreen"),
							Keys:  []string{"F", theme.Tr("双击", "Double-click")},
						})
					}
					if multi {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("切换媒体", "Switch media"),
							Keys:  []string{FormatShortcutDisplay("cmd-left"), FormatShortcutDisplay("cmd-right")},
						})
					}
					rows = append(rows, lightboxShortcutRow{
						Label: theme.Tr("关闭预览", "Close"),
						Keys:  []string{"Esc"},
					})
					renderLightboxShortcutTooltip(c, helpBtn, theme.Tr("视频快捷键", "Video shortcuts"), rows, darkChrome)
				} else if canZoom {
					rows := []lightboxShortcutRow{
						{Label: theme.Tr("切换 100% / 适应窗口", "Toggle 100% / fit"), Keys: []string{theme.Tr("点击图片", "Click")}},
						{Label: theme.Tr("平移大图", "Pan image"), Keys: []string{theme.Tr("拖拽", "Drag")}},
						{Label: theme.Tr("缩放与复位", "Zoom & reset"), Keys: []string{"+", "-", "0", "1"}},
					}
					if multi {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("平移或切换", "Pan or switch"),
							Keys:  []string{"←", "→"},
						})
					} else {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("方向平移", "Pan zoomed"),
							Keys:  []string{"←", "→", "↑", "↓"},
						})
					}
					if item.IsAnimation && item.Video != nil {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("播放 / 暂停", "Play / pause"),
							Keys:  []string{theme.Tr("空格", "Space")},
						})
					}
					if canWinFS {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("系统全屏", "System fullscreen"),
							Keys:  []string{"F"},
						})
					}
					rows = append(rows, lightboxShortcutRow{
						Label: theme.Tr("关闭预览", "Close"),
						Keys:  []string{"Esc"},
					})
					renderLightboxShortcutTooltip(c, helpBtn, theme.Tr("预览快捷键", "Viewer shortcuts"), rows, darkChrome)
				} else {
					var rows []lightboxShortcutRow
					if multi {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("切换附件", "Switch item"),
							Keys:  []string{"←", "→"},
						})
					}
					if canWinFS {
						rows = append(rows, lightboxShortcutRow{
							Label: theme.Tr("系统全屏", "System fullscreen"),
							Keys:  []string{"F"},
						})
					}
					rows = append(rows, lightboxShortcutRow{
						Label: theme.Tr("关闭预览", "Close"),
						Keys:  []string{"Esc"},
					})
					renderLightboxShortcutTooltip(c, helpBtn, theme.Tr("预览快捷键", "Viewer shortcuts"), rows, darkChrome)
				}

				if item.CanRemove && cb.OnRemove != nil {
					remBtn := renderLightboxToolbarIcon(c, id+"-remove-"+itemKey, icons.Trash, theme.Tr("移除附件", "Remove attachment"), "", theme.IconButtonBox, theme.IconAction, darkChrome, false, true, false)
					Probe(remBtn, id+"-remove")
					if remBtn.Clicked() {
						cb.OnRemove(st.Index)
					}
				}
			}

			styleCapsule := func(el ui.Element) ui.Element {
				switch {
				case darkChrome && glassMode:
					return FloatingSurface(el, FloatingMediaToolbar)
				case darkChrome:
					return SolidMediaCapsuleSurface(el)
				case glassMode:
					return GlassCapsuleSurface(el)
				default:
					return SolidCapsuleSurface(el)
				}
			}

			toolbarTransition := lightboxChromeTransition()
			if !darkChrome {
				toolbarTransition = ModalSpringTransition()
			}
			toolbarEl = ui.Row(c.Key(id+"-toolbar")).FillWidth().Height(headerH).Shrink(0).
				Padding(0, hdrMetrics.RightPad, 0, hdrMetrics.LeftPad).Gap(theme.Space8).AlignItems(ui.Center).
				Transition(toolbarTransition).DragWindow()
			Probe(toolbarEl, id+"-toolbar")
			toolbarEl.Children(func() {
				leftCapsule := ui.Row(c.Key(id+"-toolbar-left")).Height(toolbarH).Shrink(1).MinWidth(0).
					Padding(0, theme.Space12, 0, theme.Space4).Gap(theme.Space8).AlignItems(ui.Center)
				styleCapsule(leftCapsule)
				Probe(leftCapsule, id+"-toolbar-left")
				leftCapsule.Children(renderLeftItems)

				ui.Box(c).Grow(1).Shrink(1).MinWidth(0).Height(headerH).DragWindow()

				rightCapsule := ui.Row(c.Key(id+"-toolbar-right")).Height(toolbarH).Shrink(0).
					PaddingX(theme.Space4).Gap(actionGap).AlignItems(ui.Center)
				styleCapsule(rightCapsule)
				Probe(rightCapsule, id+"-toolbar-right")
				rightCapsule.Children(renderRightItems)

				st.toolbarHovered = leftCapsule.Hovered() || rightCapsule.Hovered()
			})
		}

		renderFilmstrip := func() {
			if !multi || chromeHidden {
				return
			}
			thumbBG := pal.AISurface().MediaFrameBG
			thumbBorder := pal.Hairline
			if immersiveMedia {
				thumbBG = pal.LightboxStageBG()
				thumbBorder = pal.LightboxChromeBorder()
			}
			kind := FloatingLightboxCard
			if glassMode {
				thumbBG = pal.Glass(false).ControlBG
				if immersiveMedia {
					kind = FloatingMediaChrome
					thumbBG = pal.LightboxKeycapBG()
				}
			}
			ui.Row(c).FillWidth().Padding(0, theme.Space16, theme.Space12, theme.Space16).
				Justify(ui.Center).Shrink(0).Children(func() {
				filmstripEl = ui.Row(c.Key(id + "-filmstrip")).
					MaxWidth(max(vpWinW-2*theme.Space16, 1)).
					Padding(theme.Space6).
					Transition(ModalSpringTransition())
				if !glassMode && immersiveMedia {
					filmstripEl.Radius(theme.RadiusSlab).Background(pal.LightboxChromeBG()).Border(1, thumbBorder)
				} else {
					FloatingSurface(filmstripEl, kind)
				}
				Probe(filmstripEl, id+"-filmstrip")
				if filmstripEl.Hovered() {
					st.toolbarHovered = true
				}

				filmstripEl.Children(func() {
					stripScroll := ScrollHorizontal(c.Key(id + "-filmstrip-scroll")).Shrink(1).MinWidth(0)
					stripScroll.Children(func() {
						ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
							const filmstripHalfWindow = 20
							startIdx := max(0, st.Index-filmstripHalfWindow)
							endIdx := min(count, st.Index+filmstripHalfWindow+1)
							for i := startIdx; i < endIdx; i++ {
								it := itemAt(i)
								idx := i
								isSelected := idx == st.Index
								thumbID := fmt.Sprintf("%s-thumb-%d", id, idx)
								thumbLabel := it.Name
								if thumbLabel == "" {
									thumbLabel = fmt.Sprintf("#%d", idx+1)
								}

								borderW := float32(1)
								borderCol := thumbBorder
								if isSelected {
									borderW = 2
									borderCol = pal.Accent
								}

								thumb := ui.ButtonBase(c.Key(thumbID)).
									Size(theme.LightboxFilmstripThumb, theme.LightboxFilmstripThumb).Shrink(0).
									Center().Radius(theme.RadiusMD).
									Background(thumbBG).
									Border(borderW, borderCol).Clip().
									Cursor(ui.CursorPointer).
									Role(ui.RoleTab).AccessSelected(isSelected).Label(thumbLabel)
								if !isSelected && thumb.Hovered() {
									if immersiveMedia {
										thumb.Border(borderW, pal.LightboxChromeFG())
									} else {
										thumb.Border(borderW, pal.TextSecondary)
									}
								}
								if glassMode {
									thumb.Radius(theme.RadiusSlab - theme.Space6)
									if theme.GlassUsesOpaqueSurface(c.Preferences()) {
										thumb.Border(theme.GlassAccessibleBorderWidth, pal.GlassOutlineOn(thumbBG))
										if isSelected {
											thumb.BorderColor(pal.Accent)
										}
									}
									applyMediaControlColors(c, thumb, pal, thumbBG, ui.Transparent, immersiveMedia)
								}
								TactileCard(thumb, thumb.Hovered(), thumb.Pressed(), isSelected, false)

								thumb.Children(func() {
									switch {
									case it.IsImage && !it.IsAnimation && it.Image != nil && !it.Unavailable:
										ui.Image(c, it.Image).Fill().Fit(ui.Cover).Clip()
									case it.IsVideo && it.Image != nil && !it.Unavailable:
										ui.Image(c, it.Image).Fill().Fit(ui.Cover).Clip()
										badge := ui.Box(c).Absolute().Top(0).Right(0).Bottom(0).Left(0).Center().IgnoreInput(true)
										badge.Children(func() {
											pill := ui.Box(c).Size(theme.HeightMicro, theme.HeightMicro).Center().
												Radius(theme.RadiusPill).Background(pal.ImageOverlayBadgeBG())
											pill.Children(func() {
												if svgVidPlay != nil {
													ui.Icon(c, svgVidPlay).Size(theme.IconMicro, theme.IconMicro).TextColor(pal.ImageOverlayBadgeFG())
												}
											})
										})
									case it.Loading:
										ui.Spinner(c).FontSize(theme.IconInline).TextColor(pal.Accent)
									case it.IsVideo:
										if immersiveMedia {
											fg := pal.LightboxChromeMutedFG()
											if isSelected {
												fg = pal.LightboxChromeFG()
											}
											icons.Draw(c, icons.Video, theme.IconRow, pal.MonoIconColors(fg))
										} else {
											icons.Duo(c, icons.Video, theme.IconRow, isSelected)
										}
									default:
										glyph := icons.Note
										if it.IsImage || it.IsAnimation {
											glyph = icons.Image
										}
										if immersiveMedia {
											fg := pal.LightboxChromeMutedFG()
											if isSelected {
												fg = pal.LightboxChromeFG()
											}
											icons.Draw(c, glyph, theme.IconRow, pal.MonoIconColors(fg))
										} else {
											icons.Duo(c, glyph, theme.IconRow, isSelected)
										}
									}
								})
								Probe(thumb, thumbID)
								if isSelected && indexChanged {
									thumb.ScrollIntoView()
								}
								if thumb.Clicked() {
									selectItem(idx)
								}
							}
						})
					})
				})
			})
		}

		card.Children(func() {
			if !immersiveMedia {
				renderTopChrome()
			}

			// Central stage + floating prev/next navigation.
			stageWrap := ui.Box(c.Key(id + "-stage-wrap")).
				Grow(1).Shrink(1).FillWidth().MinWidth(0).MinHeight(0)
			if immersiveMedia {
				stageWrap.Fill()
			}

			if b := stageWrap.LayoutBounds(); b.W > 0 && b.H > 0 {
				stageW, stageH = b.W, b.H
			} else if immersiveMedia {
				stageW = max(vpWinW, 1)
				stageH = max(vpWinH, 1)
			} else {
				stageW = max(vpWinW, 1)
				chromeH := headerH + theme.Space12
				if multi {
					chromeH += theme.LightboxFilmstripThumb + theme.Space12*3 + theme.Space2
				}
				stageH = max(vpWinH-chromeH, 1)
			}

			stageWrap.Children(func() {
				stageEl = ScrollBoth(c.Key(id+"-stage"), &st.Scroll).Fill().MinWidth(0).MinHeight(0)
				Probe(stageEl, id+"-stage")

				stageEl.Children(func() {
					ui.Column(c).
						MinWidth(stageW).MinHeight(stageH).
						Padding(stagePadTop, stagePadX, stagePadBottom, stagePadX).
						Center().
						Children(func() {
							switch {
							case videoPosterPreview:
								vidKey := item.ID
								if vidKey == "" {
									vidKey = fmt.Sprintf("idx-%d", st.Index)
								}
								var onToggleFS func()
								if canWinFS {
									onToggleFS = func() {
										wakeChrome()
										toggleWindowFullscreen()
									}
								}
								var onRequestPlay func()
								if cb.OnRequestLoad != nil {
									idxCopy := st.Index
									onRequestPlay = func() {
										st.Video.PendingPlay = true
										cb.OnRequestLoad(idxCopy)
									}
								}
								bottomInset := float32(0)
								if multi {
									bottomInset = theme.LightboxFilmstripThumb + theme.Space12*2 + theme.Space8
								}
								topInset := theme.Space16
								if !chromeHidden {
									topInset = headerH + theme.Space12
								}
								contentEl = RenderVideoPlayer(c, nil, &st.Video, VideoPlayerOptions{
									ID:                 id + "-video-" + vidKey,
									Label:              displayName,
									StageWidth:         max(stageW, 240),
									StageHeight:        max(stageH, 180),
									InLightbox:         true,
									FillMode:           st.VideoFillMode,
									IsFullscreen:       isWinFS,
									ChromeHidden:       chromeHidden,
									TopInset:           topInset,
									BottomInset:        bottomInset,
									Poster:             item.Image,
									PosterLoading:      item.Loading,
									OnRequestPlay:      onRequestPlay,
									OnToggleFullscreen: onToggleFS,
									OnToggleFill: func() {
										st.VideoFillMode = !st.VideoFillMode
									},
									OnInteract: wakeChrome,
								})

							case item.Loading:
								msg := theme.Tr("正在加载预览…", "Loading preview…")
								if item.IsVideo {
									msg = theme.Tr("正在加载视频…", "Loading video…")
								}
								contentEl = renderLightboxStatusCard(c, id+"-card", pal, displayName, lightboxMetaTags(item),
									msg, true, item.IsImage || item.IsAnimation, item.IsVideo, nil)

							case item.Unavailable || (item.IsImage && !item.IsAnimation && item.Image == nil) || (item.IsAnimation && item.Video == nil):
								msg := theme.Tr("附件文件不可用或已被移动", "Attachment is unavailable or was moved")
								if item.IsVideo {
									msg = theme.Tr("视频无法播放", "Video unavailable")
								} else if item.IsImage || item.IsAnimation {
									msg = theme.Tr("图片无法加载", "Image unavailable")
								}
								var onOpen func()
								if cb.OnOpenURL != nil && item.OpenURL != "" {
									idxCopy := st.Index
									onOpen = func() { cb.OnOpenURL(idxCopy) }
								}
								contentEl = renderLightboxStatusCard(c, id+"-card", pal, displayName, lightboxMetaTags(item),
									msg, false, item.IsImage || item.IsAnimation, item.IsVideo, onOpen)

							case item.IsVideo && item.Video == nil:
								if cb.OnRequestLoad != nil {
									cb.OnRequestLoad(st.Index)
								}
								contentEl = renderLightboxStatusCard(c, id+"-card", pal, displayName, lightboxMetaTags(item),
									theme.Tr("正在加载视频…", "Loading video…"), true, false, true, nil)

							case activeVideo:
								vidKey := item.ID
								if vidKey == "" {
									vidKey = fmt.Sprintf("idx-%d", st.Index)
								}
								var onToggleFS func()
								if canWinFS {
									onToggleFS = func() {
										wakeChrome()
										toggleWindowFullscreen()
									}
								}
								bottomInset := float32(0)
								if multi {
									bottomInset = theme.LightboxFilmstripThumb + theme.Space12*2 + theme.Space8
								}
								topInset := theme.Space16
								if !chromeHidden {
									topInset = headerH + theme.Space12
								}
								contentEl = RenderVideoPlayer(c, item.Video, &st.Video, VideoPlayerOptions{
									ID:                 id + "-video-" + vidKey,
									Label:              displayName,
									StageWidth:         max(stageW, 240),
									StageHeight:        max(stageH, 180),
									InLightbox:         true,
									FillMode:           st.VideoFillMode,
									IsFullscreen:       isWinFS,
									ChromeHidden:       chromeHidden,
									TopInset:           topInset,
									BottomInset:        bottomInset,
									Poster:             item.Image,
									CaptureKeys:        true,
									OnToggleFullscreen: onToggleFS,
									OnToggleFill: func() {
										st.VideoFillMode = !st.VideoFillMode
									},
									OnInteract: wakeChrome,
								})

							case canZoom:
								iw, ih := float32(item.ImageW), float32(item.ImageH)
								if item.IsAnimation && item.Video != nil {
									vw, vh := item.Video.Size()
									if iw <= 0 && vw > 0 {
										iw = float32(vw)
									}
									if ih <= 0 && vh > 0 {
										ih = float32(vh)
									}
								} else if iw <= 0 || ih <= 0 {
									sw, sh := ui.ImageSize(item.Image)
									if iw <= 0 {
										iw = sw
									}
									if ih <= 0 {
										ih = sh
									}
								}
								if iw <= 0 {
									iw = 320
								}
								if ih <= 0 {
									ih = 240
								}

								availW := max(stageW-2*stagePadX, 1)
								availH := max(stageH-stagePadTop-stagePadBottom, 1)
								fitScale := min(float32(1.0), min(availW/iw, availH/ih))
								if fitScale <= 0 {
									fitScale = 0.01
								}
								st.FitScale = fitScale

								minZ := effectiveMinZoom(fitScale)
								effectiveZoom := clampLightboxZoom(st.Zoom, minZ)
								if st.FitMode {
									effectiveZoom = fitScale
								} else {
									st.Zoom = effectiveZoom
								}
								drawW = max(iw*effectiveZoom, 4)
								drawH = max(ih*effectiveZoom, 4)
								if drawW > availW && drawW <= availW+1 {
									drawW = availW
								}
								if drawH > availH && drawH <= availH+1 {
									drawH = availH
								}

								overflows := drawW > availW+1 || drawH > availH+1
								cursor := ui.CursorZoomIn
								if !st.FitMode {
									if overflows {
										if st.panDragging {
											cursor = ui.CursorGrabbing
										} else {
											cursor = ui.CursorGrab
										}
									} else {
										cursor = ui.CursorZoomOut
									}
								}
								imgKey := item.ID
								if imgKey == "" {
									imgKey = fmt.Sprintf("idx-%d", st.Index)
								}
								frame := ui.ButtonBase(c.Key(id + "-image-" + imgKey)).
									Shrink(0).
									Cursor(cursor).Label(displayName)
								Probe(frame, id+"-image")
								frame.Children(func() {
									if item.IsAnimation && item.Video != nil {
										ui.Video(c, item.Video).Size(drawW, drawH).Shrink(0).Clip().Label(displayName)
									} else {
										ui.Image(c, item.Image).Size(drawW, drawH).Shrink(0).Clip()
									}
								})
								dx, dy, dragging := frame.Dragged()
								if overflows && dragging {
									if !st.panDragging {
										st.panDragging = true
										st.panMoved = false
									}
									if math.Abs(float64(dx)) > 0.5 || math.Abs(float64(dy)) > 0.5 {
										st.panMoved = true
										st.Scroll.X = min(max(st.Scroll.X-dx, 0), max(st.Scroll.MaxX, 0))
										st.Scroll.Y = min(max(st.Scroll.Y-dy, 0), max(st.Scroll.MaxY, 0))
									}
								} else if st.panDragging {
									st.panDragging = false
								}
								if frame.Clicked() {
									if st.panMoved {
										st.panMoved = false
									} else {
										if st.FitMode {
											st.FitMode = false
											if math.Abs(float64(fitScale-1.0)) < 0.05 {
												st.Zoom = 2.0
											} else {
												st.Zoom = 1.0
											}
										} else {
											st.FitMode = true
											st.Zoom = 1.0
										}
										st.Scroll = ui.ScrollState{}
									}
								}
								contentEl = frame

							default:
								contentEl = renderLightboxFileCard(c, id, st, item, cb, pal, displayName, stageW-2*stagePadX, stageH-stagePadTop-stagePadBottom)
							}
						})
				})

				if multi && !chromeHidden {
					navSize := theme.HeightLarge
					navTop := max(stagePadTop+max(stageH-stagePadTop-stagePadBottom-navSize, 0)*0.5, theme.Space8)
					prevShortcut := "←"
					nextShortcut := "→"
					if activeVideo {
						prevShortcut = "cmd-left"
						nextShortcut = "cmd-right"
					}

					prevBtn = renderLightboxNavButton(c, id+"-prev", icons.ChevronLeft, navSize, theme.Tr("上一个", "Previous"), prevShortcut, immersiveMedia).
						Absolute().Left(theme.Space16).Top(navTop).
						Transition(lightboxChromeTransition())
					if !glassMode && !immersiveMedia {
						Elevate(prevBtn, theme.ElevationDialog)
					}
					if prevBtn.Hovered() {
						st.toolbarHovered = true
					}
					if prevBtn.Clicked() {
						selectItem((st.Index - 1 + count) % count)
					}

					nextBtn = renderLightboxNavButton(c, id+"-next", icons.ChevronRight, navSize, theme.Tr("下一个", "Next"), nextShortcut, immersiveMedia).
						Absolute().Right(theme.Space16).Top(navTop).
						Transition(lightboxChromeTransition())
					if !glassMode && !immersiveMedia {
						Elevate(nextBtn, theme.ElevationDialog)
					}
					if nextBtn.Hovered() {
						st.toolbarHovered = true
					}
					if nextBtn.Clicked() {
						selectItem((st.Index + 1) % count)
					}
				}
			})

			if immersiveMedia {
				ui.Column(c.Key(id + "-floating-top")).Absolute().Top(0).Left(0).Right(0).Children(func() {
					renderTopChrome()
				})
				if multi && !chromeHidden {
					ui.Column(c.Key(id + "-floating-bottom")).Absolute().Left(0).Right(0).Bottom(0).
						Transition(lightboxChromeTransition()).Children(func() {
						renderFilmstrip()
					})
				}
			} else {
				renderFilmstrip()
			}
		})

		clickedInteractive := (titleStripEl.Valid() && titleStripEl.PressedInside()) ||
			(toolbarEl.Valid() && toolbarEl.PressedInside()) ||
			(contentEl.Valid() && contentEl.PressedInside()) ||
			(prevBtn.Valid() && prevBtn.PressedInside()) ||
			(nextBtn.Valid() && nextBtn.PressedInside()) ||
			(filmstripEl.Valid() && filmstripEl.PressedInside())

		var stageBarAxes scrollAxes
		if canZoom && st.Scroll.MaxY > 0.5 {
			stageBarAxes |= axisVertical
		}
		if canZoom && st.Scroll.MaxX > 0.5 {
			stageBarAxes |= axisHorizontal
		}
		overStageScrollbar := stageBarAxes != 0 && stageEl.Valid() &&
			pointerOverScrollbarTrack(c, stageEl, stageBarAxes)

		if local.mountedFrames > 0 && card.PressedInside() && !clickedInteractive && !overStageScrollbar {
			closeLightbox()
		}
		local.mountedFrames++
	})
}

func lightboxLayerTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     140 * time.Millisecond,
		ExitDuration: 110 * time.Millisecond,
		Ease:         motionEase,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

func lightboxChromeTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     160 * time.Millisecond,
		ExitDuration: 140 * time.Millisecond,
		Ease:         motionEase,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

func renderLightboxToolbarIcon(
	c *ui.Context,
	id string,
	icon icons.Icon,
	tooltip string,
	shortcut string,
	size float32,
	iconSize float32,
	dark bool,
	active bool,
	danger bool,
	disabled bool,
) ui.Element {
	if !dark {
		if size <= 0 || size == theme.IconButtonBox {
			size = theme.GlassCapsuleBtnSize
		}
		if iconSize <= 0 || iconSize == theme.IconAction {
			iconSize = theme.IconChrome
		}
		return IconButton(c, icon, IconButtonOptions{
			ID:       id,
			Variant:  IconChrome,
			Size:     size,
			IconSize: iconSize,
			Radius:   theme.RadiusPill,
			Tooltip:  tooltip,
			Shortcut: shortcut,
			Active:   active,
			Danger:   danger,
			Disabled: disabled,
		})
	}
	pal := theme.Ocean()
	glassMode := theme.GlassShellEnabled()
	if size <= 0 || size == theme.IconButtonBox {
		size = theme.GlassCapsuleBtnSize
	}
	if iconSize <= 0 || iconSize == theme.IconAction {
		iconSize = theme.IconChrome
	}
	btn := ui.ButtonBase(c.Key(id)).
		Size(size, size).Shrink(0).Center().
		Radius(theme.RadiusPill).Label(tooltip)
	if !disabled {
		btn.Cursor(ui.CursorPointer)
	}
	bg := ui.Transparent
	fg := pal.LightboxChromeMutedFG()
	if disabled {
		fg = pal.LightboxChromeMutedFG().Alpha(0.42)
	} else if danger {
		if btn.Hovered() || btn.Pressed() {
			bg = pal.Danger.Alpha(0.18)
			fg = pal.Danger
		}
	} else if active {
		bg = pal.LightboxChromeActive()
		fg = pal.LightboxChromeFG()
	} else if btn.Pressed() {
		bg = pal.LightboxChromeActive()
		fg = pal.LightboxChromeFG()
	} else if btn.Hovered() {
		bg = pal.LightboxChromeHover()
		fg = pal.LightboxChromeFG()
	}
	if glassMode {
		btn.Shrink(0).Disabled(disabled).DimDisabled(false)
		styleLightboxToolbarButton(c, btn, pal, true, active, danger)
		if danger && !disabled && (btn.Hovered() || btn.Pressed()) {
			fg = theme.OceanDark.MenuDangerFG
		}
	} else {
		AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	if tooltip != "" {
		if shortcut != "" {
			RichTooltip(c, btn, TooltipSpec{
				Placement: TooltipBelow,
				Rows:      []TooltipRow{{Trigger: tooltip, Shortcut: shortcut}},
			})
		} else {
			Tooltip(c, btn, tooltip)
		}
	}
	btn.Children(func() {
		icons.Draw(c, icon, iconSize, pal.MonoIconColors(fg))
	})
	return btn
}

type lightboxShortcutRow struct {
	Label string
	Keys  []string
}

func renderLightboxShortcutTooltip(c *ui.Context, anchor ui.Element, title string, rows []lightboxShortcutRow, darkChrome bool) {
	if title == "" && len(rows) == 0 {
		return
	}
	var a11y []string
	if title != "" {
		a11y = append(a11y, title)
	}
	for _, r := range rows {
		if r.Label != "" {
			if len(r.Keys) > 0 {
				a11y = append(a11y, r.Label+": "+strings.Join(r.Keys, " "))
			} else {
				a11y = append(a11y, r.Label)
			}
		}
	}
	anchor.Description(strings.Join(a11y, theme.Tr("，", ", ")))

	pal := tooltipPalette(c)
	glassMode := theme.GlassShellEnabled()
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		width, height := c.Size()
		maxW := float32(360)
		minW := float32(272)
		if width > 2*theme.Space12 {
			maxW = min(maxW, width-2*theme.Space12)
			minW = min(minW, maxW)
		}

		padY, titleGap, rowGap := theme.Space12, theme.Space10, theme.Space8
		fullH := padY*2 + theme.LineSmall + titleGap + float32(len(rows))*(theme.HeightMicro+rowGap)
		if b := anchor.Bounds(); height > 0 && b.Y+b.H+theme.TooltipOffset+fullH > height {
			// Short window: tighten spacing so the last rows stay visible.
			padY, titleGap, rowGap = theme.Space6, theme.Space4, 0
		}

		bg := pal.TooltipBG
		border := pal.TooltipBorder
		titleFG := pal.TooltipPrimaryFG()
		labelFG := pal.TooltipSecondaryFG()
		keyBG := pal.Shell
		keyBorder := pal.BtnBorder
		keyFG := pal.TooltipPrimaryFG()
		if darkChrome {
			bg = pal.LightboxPopoverBG()
			border = pal.LightboxChromeBorder()
			titleFG = pal.LightboxChromeFG()
			labelFG = pal.LightboxChromeMutedFG()
			keyBG = pal.LightboxKeycapBG()
			keyBorder = pal.LightboxChromeBorder()
			keyFG = pal.LightboxChromeFG()
		}

		tip.Transition(ui.ElementTransition{
			Duration: 100 * time.Millisecond,
			Colors:   true,
			Enter:    &ui.Motion{},
			Exit:     &ui.Motion{},
		}).
			MinWidth(minW).MaxWidth(maxW).
			Padding(padY, theme.Space16).
			AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).
			Margin(theme.TooltipOffset, 0, 0, 0)
		ApplyUIFontFeatures(tip)

		if glassMode {
			kind := FloatingTooltip
			if darkChrome {
				kind = FloatingMediaTooltip
			} else {
				g := pal.Glass(false)
				keyBG, keyBorder = g.SegmentTrackBG, g.ControlBorder
			}
			FloatingSurface(tip, kind)
		} else {
			tip.Radius(theme.RadiusLG).Background(bg).Border(1, border).Clip()
			if darkChrome {
				ElevateLightboxPopover(tip)
			} else {
				Elevate(tip, theme.ElevationPopover)
			}
		}

		tip.Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(titleGap).Children(func() {
				if title != "" {
					ui.Text(c, title).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						FontWeight(theme.WeightTitle).TextColor(titleFG).SingleLine()
				}
				ui.Column(c).FillWidth().MinWidth(0).Gap(rowGap).Children(func() {
					for _, r := range rows {
						row := r
						ui.Row(c).FillWidth().MinWidth(0).
							AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space16).
							Children(func() {
								ui.Text(c, row.Label).
									FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
									FontWeight(theme.WeightRegular).TextColor(labelFG).
									SingleLine().Shrink(0)
								if len(row.Keys) > 0 {
									ui.Row(c).AlignItems(ui.Center).Gap(theme.Space4).Shrink(0).Children(func() {
										for _, k := range row.Keys {
											keyLabel := k
											key := ui.Row(c).Height(theme.HeightMicro).MinWidth(theme.HeightMicro).
												PaddingX(theme.Space6).Shrink(0).Center().Radius(theme.RadiusSM)
											if glassMode {
												applyMediaControlColors(c, key, pal, keyBG, keyBorder, darkChrome)
											} else {
												key.Background(keyBG).Border(1, keyBorder)
											}
											key.Children(func() {
												ShortcutLabel(c, keyLabel, ShortcutLabelStyle{
													FontSize:   theme.FontMeta,
													LineHeight: theme.LineMeta,
													FontWeight: theme.WeightMono,
													Color:      keyFG,
													IsShortcut: true,
												})
											})
										}
									})
								}
							})
					}
				})
			})
		})
	})
}

func renderLightboxToolbarSVG(
	c *ui.Context,
	id string,
	glyph *ui.SVG,
	tooltip string,
	shortcut string,
	dark bool,
	active bool,
) ui.Element {
	pal := theme.Ocean()
	glassMode := theme.GlassShellEnabled()
	size := theme.GlassCapsuleBtnSize
	btn := ui.ButtonBase(c.Key(id)).
		Size(size, size).Shrink(0).Center().
		Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(tooltip)
	bg := ui.Transparent
	fg := pal.TextSecondary
	if dark {
		fg = pal.LightboxChromeMutedFG()
		if active {
			bg = pal.LightboxChromeActive()
			fg = pal.LightboxChromeFG()
		} else if btn.Pressed() {
			bg = pal.LightboxChromeActive()
			fg = pal.LightboxChromeFG()
		} else if btn.Hovered() {
			bg = pal.LightboxChromeHover()
			fg = pal.LightboxChromeFG()
		}
	} else {
		if active {
			bg = pal.Selected
			fg = pal.Accent
		} else if btn.Pressed() {
			bg = pal.Selected
			fg = pal.Text
		} else if btn.Hovered() {
			bg = pal.Hover
			fg = pal.Text
		}
	}
	if glassMode {
		styleLightboxToolbarButton(c, btn, pal, dark, active, false)
	} else {
		AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	if tooltip != "" {
		if shortcut != "" {
			RichTooltip(c, btn, TooltipSpec{
				Placement: TooltipBelow,
				Rows:      []TooltipRow{{Trigger: tooltip, Shortcut: shortcut}},
			})
		} else {
			Tooltip(c, btn, tooltip)
		}
	}
	btn.Children(func() {
		if glyph != nil {
			ui.Icon(c, glyph).Size(theme.IconAction, theme.IconAction).TextColor(fg)
		}
	})
	return btn
}

func renderLightboxNavButton(
	c *ui.Context,
	id string,
	icon icons.Icon,
	size float32,
	tooltip string,
	shortcut string,
	dark bool,
) ui.Element {
	glassMode := theme.GlassShellEnabled()
	if !dark && !glassMode {
		return IconButton(c, icon, IconButtonOptions{
			ID:       id,
			Variant:  IconBordered,
			Size:     size,
			IconSize: theme.IconChrome,
			Radius:   theme.RadiusPill,
			Tooltip:  tooltip,
			Shortcut: shortcut,
		})
	}
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(id)).
		Size(size, size).Center().
		Radius(theme.RadiusPill).Cursor(ui.CursorPointer).
		Border(1, pal.LightboxChromeBorder()).Label(tooltip)
	bg := pal.LightboxChromeBG()
	fg := pal.LightboxChromeFG()
	if btn.Pressed() {
		bg = pal.LightboxChromeActive()
	} else if btn.Hovered() {
		bg = pal.ImageOverlayBadgeHoverBG()
	}
	if glassMode {
		kind := FloatingMediaChrome
		if !dark {
			kind, fg = FloatingPopover, pal.Text
		}
		FloatingSurface(btn, kind).Radius(theme.RadiusPill)
		if btn.Pressed() || btn.Hovered() {
			rim := fg.Alpha(0.35)
			if btn.Pressed() {
				rim = fg.Alpha(0.65)
			}
			btn.BorderColor(rim)
		}
		applyMediaControlColors(c, btn, pal, ui.Transparent, ui.Transparent, dark)
	} else {
		AnimateSurfaceColors(btn, bg, pal.LightboxChromeBorder(), false)
	}
	if tooltip != "" {
		RichTooltip(c, btn, TooltipSpec{
			Placement: TooltipBelow,
			Rows:      []TooltipRow{{Trigger: tooltip, Shortcut: shortcut}},
		})
	}
	btn.Children(func() {
		icons.Draw(c, icon, theme.IconChrome, pal.MonoIconColors(fg))
	})
	return btn
}

func styleLightboxToolbarButton(c *ui.Context, btn ui.Element, pal theme.Palette, dark, active, danger bool) {
	controlPalette := pal
	if dark {
		controlPalette = theme.OceanDark
	}
	g := controlPalette.Glass(false)
	hovered, pressed := btn.Hovered(), btn.Pressed()
	bg := glassGhostBackground(g, hovered, pressed, active)
	if danger && (hovered || pressed) {
		bg = glassToneBackground(controlPalette.Danger, hovered, pressed)
	}
	applyMediaControlColors(c, btn.Radius(theme.RadiusPill), pal, bg, ui.Transparent, dark)
}

func applyMediaControlColors(c *ui.Context, el ui.Element, pal theme.Palette, bg, border ui.Color, dark bool) {
	if dark {
		ground := pal.LightboxPopoverBG()
		ground.A = 255
		pal.Card, pal.Menu = ground, ground
	}
	applyGlassControlColors(el, pal, c.Preferences(), bg, border)
	glassControlFocus(el, pal, bg)
}

func lightboxMetaTags(item LightboxItem) []string {
	if len(item.MetaTags) > 0 {
		out := make([]string, 0, len(item.MetaTags))
		for _, t := range item.MetaTags {
			if s := strings.TrimSpace(t); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	if strings.TrimSpace(item.Meta) == "" {
		return nil
	}
	parts := strings.Split(item.Meta, "·")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func renderLightboxMetaTags(c *ui.Context, tags []string, glassMode bool, fg, bg ui.Color) {
	if len(tags) == 0 {
		return
	}
	rad := theme.RadiusXS
	if glassMode {
		rad = theme.RadiusPill
	}
	ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, tag := range tags {
			ui.Row(c).Height(theme.KeycapHeight).PaddingX(theme.Space6).
				Center().Radius(rad).Background(bg).Shrink(0).Children(func() {
				ui.Text(c, tag).
					Font("monospace").
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					FontWeight(theme.WeightMono).
					FontFeatures(append(theme.UIFontFeatures(), "tnum")...).
					TextColor(fg).SingleLine()
			})
		}
	})
}

func renderLightboxStatusCard(
	c *ui.Context,
	cardID string,
	pal theme.Palette,
	name string,
	metaTags []string,
	message string,
	loading bool,
	isImage bool,
	isVideo bool,
	onOpenURL func(),
) ui.Element {
	card := ui.Column(c.Key(cardID)).
		Width(theme.EmptyActionWidth).
		Padding(theme.Space24, theme.Space24, theme.Space24, theme.Space24).
		Gap(theme.Space10).AlignItems(ui.Center).
		Transition(ModalSpringTransition())
	FloatingSurface(card, FloatingLightboxCard)
	Probe(card, cardID)

	card.Children(func() {
		if loading {
			SparkleLoader(c, theme.IconChrome, pal.Accent, pal.AccentHover)
		} else {
			glyph := icons.Note
			if isVideo {
				glyph = icons.Video
			} else if isImage {
				glyph = icons.Image
			}
			icons.Duo(c, glyph, theme.EmptyMascotCompactSize, false)
		}
		ui.Text(c, name).
			FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
			FontWeight(theme.WeightTitle).TextColor(pal.Text).
			SingleLine().Ellipsis("…").TruncateMiddle().MaxWidth(theme.EmptyActionWidth - theme.Space24*2)
		if len(metaTags) > 0 {
			ui.Row(c.Key("lb-status-tags")).Gap(theme.Space6).AlignItems(ui.Center).Wrap().Children(func() {
				for _, tag := range metaTags {
					SemanticTag(c, TagOptions{Label: tag, Tone: TagNeutral, Mono: true, Compact: true})
				}
			})
		}
		ui.Text(c.Key("lb-status-msg"), message).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.TextSecondary)
		if !loading && onOpenURL != nil {
			ic := icons.LinkOpen
			btn := ActionButton(c, cardID+"-open-url", theme.Tr("在浏览器中打开", "Open in browser"), &ic, ButtonSecondary, false)
			if btn.Clicked() {
				onOpenURL()
			}
		}
	})
	return card
}

func renderLightboxFileCard(
	c *ui.Context,
	id string,
	st *LightboxState,
	item LightboxItem,
	cb LightboxCallbacks,
	pal theme.Palette,
	displayName string,
	maxStageW float32,
	maxStageH float32,
) ui.Element {
	cardID := id + "-card"
	if item.TextPreview != "" {
		cardW := min(theme.LightboxMaxTextWidth, max(maxStageW, 1))
		cardH := min(theme.LightboxMaxTextHeight, max(maxStageH, 1))
		card := ui.Column(c.Key(cardID)).
			Width(cardW).MaxHeight(cardH).Shrink(0).
			Clip().Transition(ModalSpringTransition())
		FloatingSurface(card, FloatingLightboxCard)
		Probe(card, cardID)

		card.Children(func() {
			textScrollKey := fmt.Sprintf("%s-text-scroll-%d", id, st.Index)
			textScroll := Scroll(c.Key(textScrollKey)).FillWidth().Grow(1).MinHeight(0)
			Probe(textScroll, id+"-text-scroll")
			textScroll.Children(func() {
				ui.Column(c).FillWidth().Padding(theme.Space16, theme.Space20, theme.Space16, theme.Space20).Children(func() {
					txt := ui.Text(c, item.TextPreview).
						FillWidth().MinWidth(0).
						Font("monospace").
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						FontWeight(theme.WeightMono).TextColor(pal.Text).
						Selectable()
					InputEditMenu(txt)
				})
			})

			if item.TextTruncated {
				Divider(c)
				footer := ui.Row(c).FillWidth().Padding(theme.Space8, theme.Space16, theme.Space8, theme.Space16).
					Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Shrink(0)
				if theme.GlassShellEnabled() {
					applyGlassControlColors(footer, pal, c.Preferences(), pal.Glass(false).SegmentTrackBG, ui.Transparent)
				} else {
					footer.Background(pal.Shell)
				}
				footer.Children(func() {
					ui.Text(c, theme.Tr("预览已截断，仅展示部分内容", "Preview truncated; showing partial content")).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).SingleLine().Shrink(1).MinWidth(0)

					if cb.OnReveal != nil && !item.Unavailable {
						revIc := icons.FolderReveal
						revBtn := ActionButtonWithOptions(c, ActionButtonOptions{
							ID:       id + "-text-reveal",
							Label:    lightboxRevealLabel(),
							Leading:  &revIc,
							Style:    ButtonGhost,
							Height:   theme.HeightMicro,
							PaddingX: theme.Space8,
						})
						if revBtn.Clicked() {
							cb.OnReveal(st.Index)
						}
					}
				})
			}
		})
		return card
	}

	cardW := min(theme.EmptyActionWidth, max(maxStageW, 1))
	card := ui.Column(c.Key(cardID)).
		Width(cardW).Shrink(0).
		Padding(theme.Space24, theme.Space24, theme.Space24, theme.Space24).
		Gap(theme.Space10).AlignItems(ui.Center).
		Transition(ModalSpringTransition())
	FloatingSurface(card, FloatingLightboxCard)
	Probe(card, cardID)

	card.Children(func() {
		icons.Duo(c, icons.Note, theme.EmptyMascotCompactSize, true)
		ui.Text(c, displayName).
			FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
			FontWeight(theme.WeightTitle).TextColor(pal.Text).
			SingleLine().Ellipsis("…").TruncateMiddle().MaxWidth(max(cardW-theme.Space24*2, 1))
		if tags := lightboxMetaTags(item); len(tags) > 0 {
			ui.Row(c.Key("lb-file-tags")).Gap(theme.Space6).AlignItems(ui.Center).Wrap().Children(func() {
				for _, tag := range tags {
					SemanticTag(c, TagOptions{Label: tag, Tone: TagNeutral, Mono: true, Compact: true})
				}
			})
		}
		ui.Text(c.Key("lb-file-msg"), theme.Tr("此文件暂不支持直接预览，可打开所在目录查看。", "Preview unavailable for this file type; open its folder to inspect.")).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(pal.TextSecondary)

		if cb.OnReveal != nil && !item.Unavailable {
			ic := icons.FolderReveal
			revBtn := ActionButton(c, id+"-text-reveal", lightboxRevealLabel(), &ic, ButtonSecondary, false)
			if revBtn.Clicked() {
				cb.OnReveal(st.Index)
			}
		}
	})
	return card
}
