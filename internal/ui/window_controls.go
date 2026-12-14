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
	windowControlsMu        sync.RWMutex
	windowControlsHooks     *WindowControlHooks
	fullWindowCapsuleChrome atomic.Bool
)

// SetFullWindowCapsuleChrome records whether a full-window capsule header (such
// as fullscreen mindmap) currently owns the window's top bar. In solid shells
// this lifts the system/drawn controls onto the 52px capsule midline (Y=26).
func SetFullWindowCapsuleChrome(active bool) {
	fullWindowCapsuleChrome.Store(active)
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
	if theme.GlassShellEnabled() {
		// The titlebar capsules float GlassShellPad inside the paper card, which
		// itself sits GlassShellPad inside the window: match both insets so the
		// controls line up with them instead of straddling the card's corner.
		inset := 2 * theme.GlassShellPad
		return theme.GlassCapsuleBtnSize, theme.Space4, theme.Space2,
			inset, inset, theme.GlassCapsuleHeight, true
	}
	if fullWindowCapsuleChrome.Load() {
		inset := theme.GlassShellPad
		return theme.GlassCapsuleBtnSize, theme.Space4, theme.Space2,
			inset, inset, theme.GlassCapsuleHeight, true
	}
	return theme.ChromeBoxSize, 0, theme.Space2,
		(theme.TitleBarHeight - theme.ChromeBoxSize) / 2, theme.Space8, theme.ChromeBoxSize, false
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
	if theme.GlassShellEnabled() {
		const glassTrafficX = 22 // 14 points inside the sidebar slab
		return theme.GlassTitlebarHeight, glassTrafficX, theme.GlassShellPad + theme.GlassTitlebarHeight/2
	}
	if fullWindowCapsuleChrome.Load() {
		h := theme.GlassCapsuleHeight + 2*theme.GlassShellPad
		return h, theme.Space16, h / 2
	}
	return theme.TitleBarHeight, theme.TrafficX, theme.TitleBarHeight / 2
}

// WindowTitleBarHeight centers a full-width toolbar starting at the window's
// top edge. Unlike a toolbar inside a glass card, it has no outer padding.
func WindowTitleBarHeight() float32 {
	_, _, center := MainTitleBarGeometry()
	return 2 * center
}

// WindowTitleBarRow is shared by full-window views. Paint the divider inside
// the row so a bottom border doesn't shift the controls by half a point.
func WindowTitleBarRow(c *ui.Context) ui.Element {
	bar := ui.Row(c).FillWidth().Height(WindowTitleBarHeight()).Shrink(0).AlignItems(ui.Center)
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
			if theme.GlassShellEnabled() {
				row = GlassToolbarCapsuleSurface(row)
			} else {
				row = SolidCapsuleSurface(row)
			}
		}
		Probe(row, "window-controls")
		row.Children(func() {
			minBtn := IconButton(c, icons.Minus, IconButtonOptions{
				ID:          "window-minimize",
				Label:       theme.Tr("最小化", "Minimize"),
				Size:        btn,
				Radius:      radius,
				ChromeHover: true,
			})
			if minBtn.Clicked() && h.Minimize != nil {
				h.Minimize()
			}

			maxIcon, maxLabel := icons.WindowMax, theme.Tr("最大化", "Maximize")
			if maximized {
				maxIcon, maxLabel = icons.WindowRestore, theme.Tr("还原", "Restore")
			}
			maxBtn := IconButton(c, maxIcon, IconButtonOptions{
				ID:          "window-maximize",
				Label:       maxLabel,
				Size:        btn,
				Radius:      radius,
				ChromeHover: true,
			}).MaximizeButton()
			if maxBtn.Clicked() && h.ToggleMaximize != nil {
				h.ToggleMaximize()
			}

			closeBtn := IconButton(c, icons.Close, IconButtonOptions{
				ID:     "window-close",
				Label:  theme.Tr("关闭", "Close"),
				Size:   btn,
				Radius: radius,
				Danger: true,
			})
			if closeBtn.Clicked() && h.Close != nil {
				h.Close()
			}
		})
	})
}
