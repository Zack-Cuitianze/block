package ui

import (
	"runtime"
	"sync"
	"sync/atomic"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Windows' own caption buttons are flat 46×32 rectangles glued to the window
// corner with a square grey hover, out of place next to the floating capsules.
// The main window hides them (mygo.WindowOptions.HideWindowButtons) and draws
// these instead: a capsule in glass shells, plain chrome buttons in solid ones.

// WindowControlHooks connect the drawn controls to the host window.
type WindowControlHooks struct {
	IsMaximized    func() bool
	Minimize       func()
	ToggleMaximize func()
	Close          func()
}

var (
	windowControlsMu    sync.RWMutex
	windowControlsHooks *WindowControlHooks
	activeChrome        atomic.Int32
	windowControlsDark  atomic.Bool
)

type windowChrome int32

const (
	windowWorkspace windowChrome = iota
	windowPage
	windowCanvas
)

type chromeKey struct{}

func pendingChrome(c *ui.Context) *windowChrome {
	return ui.Local(c.Root(), chromeKey{}, func() windowChrome { return windowWorkspace })
}

// The last full-window surface mounted in paint order owns the system buttons.
// No workspace list of open pages is needed, even for stacked media previews.
func BeginWindowChrome(c *ui.Context) {
	*pendingChrome(c) = windowWorkspace
	SetWindowControlsDark(false)
}

func HasFullWindow(c *ui.Context) bool {
	return *pendingChrome(c) != windowWorkspace
}

func EndWindowChrome(c *ui.Context) {
	next := int32(*pendingChrome(c))
	if activeChrome.Swap(next) != next {
		c.Invalidate()
	}
}

// SetWindowControlsDark marks the current frame as displaying a dark full-window
// theater stage (image/video lightbox or video theater) so drawn Windows caption
// buttons render in dark media chrome even when the app theme is light.
func SetWindowControlsDark(active bool) {
	windowControlsDark.Store(active)
}

// FullWindowHeaderMetrics describes the header height and horizontal clearances
// for a full-window floating-capsule header across macOS, Windows, and Linux.
type FullWindowHeaderMetrics struct {
	Height   float32
	LeftPad  float32
	RightPad float32
	AvailW   float32
}

// FullWindowCapsuleHeaderMetrics aligns full-window 36px floating capsules with
// native or drawn window controls across macOS (traffic lights), Windows (drawn
// top-right capsule), Linux (GTK CSD on either side, or none), and OS fullscreen.
func FullWindowCapsuleHeaderMetrics(c *ui.Context, width, basePad float32) FullWindowHeaderMetrics {
	tb := TitleBar(c)
	baseH := theme.GlassCapsuleHeight + 2*theme.GlassShellPad
	hdrH := max(tb.Height, baseH)
	edgeInset := max(basePad, (hdrH-theme.GlassCapsuleHeight)/2)
	if !theme.IsMacOS() && !WindowControlsDrawn() && (tb.Left > 0 || tb.Right > 0) && tb.Height > 0 && tb.Height < baseH {
		// Linux GTK buttons centered in a shorter bar (e.g. 36px): trim top
		// padding to 6px so capsules sit close to the native controls' midline.
		hdrH = max(tb.Height, theme.GlassCapsuleHeight+2*theme.Space6)
		edgeInset = max(basePad, theme.Space6)
	}
	leftPad := edgeInset
	if tb.Left > 0 {
		if MacTrafficLightClear() {
			leftPad = max(theme.TrafficLeadingMacOS, tb.Left+theme.Space12)
		} else {
			leftPad = max(edgeInset, tb.Left+theme.Space12)
		}
	}
	rightPad := edgeInset
	if tb.Right > 0 {
		if WindowControlsDrawn() {
			rightPad = tb.Right + theme.Space8
		} else {
			rightPad = max(edgeInset, tb.Right+theme.Space12)
		}
	}
	availW := width
	if availW > 0 {
		availW = max(0, availW-tb.Left-tb.Right)
	}
	return FullWindowHeaderMetrics{
		Height:   hdrH,
		LeftPad:  leftPad,
		RightPad: rightPad,
		AvailW:   availW,
	}
}

// FramedCapsuleHeaderMetrics is FullWindowCapsuleHeaderMetrics for a header
// inside a card that sits GlassShellPad from every window edge. The metrics are
// relative to the card; winW is the window's width.
func FramedCapsuleHeaderMetrics(c *ui.Context, winW float32) FullWindowHeaderMetrics {
	pad := theme.GlassShellPad
	m := FullWindowCapsuleHeaderMetrics(c, winW, pad)
	m.Height = max(m.Height-2*pad, theme.GlassCapsuleHeight+2*pad)
	m.LeftPad = max(m.LeftPad-pad, pad)
	m.RightPad = max(m.RightPad-pad, pad)
	m.AvailW = max(m.AvailW-2*pad, 0)
	return m
}

// CustomWindowControls reports whether the main window draws its own
// minimize / maximize / close buttons instead of the system's.
func CustomWindowControls() bool { return runtime.GOOS == "windows" }

// SetWindowControlHooks registers the main window behind the drawn controls.
func SetWindowControlHooks(h WindowControlHooks) {
	windowControlsMu.Lock()
	windowControlsHooks = &h
	windowControlsMu.Unlock()
}

func currentWindowControlHooks() *WindowControlHooks {
	windowControlsMu.RLock()
	defer windowControlsMu.RUnlock()
	return windowControlsHooks
}

// WindowControlsDrawn reports whether the drawn window controls are on screen.
func WindowControlsDrawn() bool { return windowControlsShown() }

func windowControlsShown() bool {
	return CustomWindowControls() && currentWindowControlHooks() != nil && !isWindowFullscreen()
}

func windowControlsGeometry() (btn, padX, gap, top, right, h float32, capsule bool) {
	if theme.GlassShellEnabled() || windowChrome(activeChrome.Load()) == windowCanvas {
		// The titlebar capsules float GlassShellPad inside the paper card, which
		// itself sits GlassShellPad inside the window: match both insets so the
		// controls line up with them instead of straddling the card's corner.
		inset := 2 * theme.GlassShellPad
		return theme.GlassCapsuleBtnSize, theme.Space4, theme.Space2,
			inset, inset, theme.GlassCapsuleHeight, true
	}
	inset := float32(0)
	if windowChrome(activeChrome.Load()) == windowPage {
		inset = theme.GlassShellPad
	}
	return theme.ChromeBoxSize, 0, theme.Space2,
		inset + (theme.TitleBarHeight-theme.ChromeBoxSize)/2, inset + theme.Space8, theme.ChromeBoxSize, false
}

// windowControlsInset is the room the drawn controls take from the window's
// right edge, matching what c.TitleBar().Right reports for system buttons.
func windowControlsInset() float32 {
	btn, padX, gap, _, right, _, _ := windowControlsGeometry()
	return right + 2*padX + 3*btn + 2*gap
}

// MainTitleBarGeometry returns the row height, left edge of the first native
// button and the row's center line in unzoomed window coordinates.
func MainTitleBarGeometry() (height, trafficX, centerY float32) {
	if theme.GlassShellEnabled() || windowChrome(activeChrome.Load()) == windowCanvas {
		const glassTrafficX = 22 // 14 points inside the sidebar slab
		return theme.GlassTitlebarHeight, glassTrafficX, theme.GlassShellPad + theme.GlassTitlebarHeight/2
	}
	if windowChrome(activeChrome.Load()) == windowPage {
		return theme.TitleBarHeight, theme.TrafficX + theme.GlassShellPad, theme.GlassShellPad + theme.TitleBarHeight/2
	}
	return theme.TitleBarHeight, theme.TrafficX, theme.TitleBarHeight / 2
}

// WindowTitleBarHeight centers a full-width toolbar starting at the window's
// top edge. Unlike a toolbar inside a glass card, it has no outer padding.
func WindowTitleBarHeight() float32 {
	_, _, center := MainTitleBarGeometry()
	return 2 * center
}

// FullWindowTitleBar converts window-relative controls to card coordinates.
func FullWindowTitleBar(c *ui.Context) ui.TitleBar {
	tb := TitleBar(c)
	p := theme.GlassShellPad
	tb.Left = max(0, tb.Left-p)
	tb.Right = max(0, tb.Right-p)
	tb.Height = max(0, tb.Height-2*p)
	tb.Bottom = max(0, tb.Bottom-p)
	return tb
}

// WindowTitleBarRow is shared by full-window pages.
func WindowTitleBarRow(c *ui.Context) ui.Element {
	h := max(theme.TitleBarHeight, FullWindowTitleBar(c).Height)
	if theme.GlassShellEnabled() {
		h = theme.GlassTitlebarHeight
	}
	bar := ui.Row(c).FillWidth().Height(h).Shrink(0).AlignItems(ui.Center)
	if !theme.GlassShellEnabled() {
		pal := theme.Ocean()
		bar.Background(pal.Shell).InsetShadow(0, -1, 0, 0, pal.SidebarBorder)
	}
	return bar
}

var macLaunchTrafficX atomic.Int32

// SetMacLaunchTrafficX records the inset MyGo continues to report after a theme change.
func SetMacLaunchTrafficX(x int) { macLaunchTrafficX.Store(int32(x)) }

// TitleBar keeps content clear of the current native or drawn window controls.
func TitleBar(c *ui.Context) ui.TitleBar {
	tb := c.TitleBar()
	if runtime.GOOS == "darwin" && tb.Left > 0 {
		if launchX := macLaunchTrafficX.Load(); launchX > 0 {
			// MyGo reports the launch position in zoom-adjusted coordinates.
			// The native buttons retain their size and spacing at every zoom.
			_, x, center := MainTitleBarGeometry()
			tb.Left += (x - float32(launchX)) / c.Zoom()
			radius := tb.Bottom - tb.Height/2
			tb.Height = 2 * center
			tb.Bottom = center + radius
		}
		return tb
	}
	if tb.Right > 0 || !windowControlsShown() {
		return tb
	}
	tb.Right = windowControlsInset()
	band := WindowTitleBarHeight()
	tb.Height = max(tb.Height, band)
	tb.Bottom = max(tb.Bottom, band)
	return tb
}

// RenderWindowControls draws the window controls at the top-right corner,
// above every other layer, as the system's buttons sit.
func RenderWindowControls(c *ui.Context) {
	if !windowControlsShown() {
		return
	}
	h := currentWindowControlHooks()
	btn, padX, gap, top, right, height, capsule := windowControlsGeometry()
	darkStage := windowControlsDark.Load()
	radius := theme.RadiusMD
	if capsule {
		radius = theme.RadiusPill
	}
	maximized := h.IsMaximized != nil && h.IsMaximized()

	ui.Overlay(c, func() {
		c.Key("window-controls")
		row := ui.Row(c).Absolute().Top(top).Right(right).Height(height).
			PaddingX(padX).Gap(gap).AlignItems(ui.Center).ZIndex(100)
		if capsule {
			switch {
			case darkStage && theme.GlassShellEnabled():
				row = FloatingSurface(row, FloatingMediaToolbar)
			case darkStage:
				row = SolidMediaCapsuleSurface(row)
			case theme.GlassShellEnabled():
				row = GlassToolbarCapsuleSurface(row)
			default:
				row = SolidCapsuleSurface(row)
			}
		}
		Probe(row, "window-controls")
		row.Children(func() {
			var minBtn, maxBtn, closeBtn ui.Element
			maxIcon, maxLabel := icons.WindowMax, theme.Tr("最大化", "Maximize")
			if maximized {
				maxIcon, maxLabel = icons.WindowRestore, theme.Tr("还原", "Restore")
			}
			if darkStage {
				minBtn = renderDarkWindowControlButton(c, "window-minimize", icons.Minus, theme.Tr("最小化", "Minimize"), btn, radius, false)
				maxBtn = renderDarkWindowControlButton(c, "window-maximize", maxIcon, maxLabel, btn, radius, false).MaximizeButton()
				closeBtn = renderDarkWindowControlButton(c, "window-close", icons.Close, theme.Tr("关闭", "Close"), btn, radius, true)
			} else {
				minBtn = IconButton(c, icons.Minus, IconButtonOptions{
					ID:          "window-minimize",
					Label:       theme.Tr("最小化", "Minimize"),
					Size:        btn,
					Radius:      radius,
					ChromeHover: true,
				})
				maxBtn = IconButton(c, maxIcon, IconButtonOptions{
					ID:          "window-maximize",
					Label:       maxLabel,
					Size:        btn,
					Radius:      radius,
					ChromeHover: true,
				}).MaximizeButton()
				closeBtn = IconButton(c, icons.Close, IconButtonOptions{
					ID:     "window-close",
					Label:  theme.Tr("关闭", "Close"),
					Size:   btn,
					Radius: radius,
					Danger: true,
				})
			}
			if minBtn.Clicked() && h.Minimize != nil {
				h.Minimize()
			}
			if maxBtn.Clicked() && h.ToggleMaximize != nil {
				h.ToggleMaximize()
			}
			if closeBtn.Clicked() && h.Close != nil {
				h.Close()
			}
		})
	})
}

func renderDarkWindowControlButton(c *ui.Context, id string, icon icons.Icon, label string, size, radius float32, danger bool) ui.Element {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(id)).
		Size(size, size).Center().Radius(radius).
		Cursor(ui.CursorPointer).Label(label)
	hovered, pressed := btn.Hovered(), btn.Pressed()
	bg := ui.Transparent
	fg := pal.LightboxChromeMutedFG()
	if danger {
		if pressed {
			bg = theme.OceanDark.Danger.Alpha(0.32)
			fg = theme.OceanDark.MenuDangerFG
		} else if hovered {
			bg = theme.OceanDark.Danger.Alpha(0.20)
			fg = theme.OceanDark.MenuDangerFG
		}
	} else if pressed {
		bg = pal.LightboxChromeActive()
		fg = pal.LightboxChromeFG()
	} else if hovered {
		bg = pal.LightboxChromeHover()
		fg = pal.LightboxChromeFG()
	}
	if theme.GlassShellEnabled() {
		applyMediaControlColors(c, btn, pal, bg, ui.Transparent, true)
	} else {
		AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	btn.Children(func() {
		icons.Draw(c, icon, theme.IconChrome, pal.MonoIconColors(fg))
	})
	return btn
}
