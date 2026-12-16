package ui

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// FullWindow mounts a full-window page. Its children just fill the available
// space. The drag surface is a sibling, never an ancestor of interactive content.
func FullWindow(c *ui.Context, id string) ui.Element {
	return fullWindow(c, id, windowPage, FullWindowBounds(c))
}

// FullWindowBounds is for views that need a size before the first layout pass.
func FullWindowBounds(c *ui.Context) ui.Rect {
	w, h := c.Size()
	p := theme.GlassShellPad
	return ui.Rect{X: p, Y: p, W: max(0, w-2*p), H: max(0, h-2*p)}
}

func FullWindowRadius() float32 {
	if theme.GlassShellEnabled() {
		return theme.RadiusSlab
	}
	return theme.RadiusLG
}

// FullWindowCanvas uses the taller floating toolbar shared by maps and media.
func FullWindowCanvas(c *ui.Context, id string) ui.Element {
	return fullWindow(c, id, windowCanvas, FullWindowBounds(c))
}

func fullWindow(c *ui.Context, id string, kind windowChrome, r ui.Rect) ui.Element {
	fullWindowGround(c, id, kind, 1)
	card := ui.Column(c.Key(id)).Absolute().Left(r.X).Top(r.Y).Width(r.W).Height(r.H).Clip()
	if r.X == 0 {
		return card
	}
	card.Radius(FullWindowRadius())
	pal := theme.Ocean()
	if !theme.GlassShellEnabled() {
		card.Shadow(0, 0, 0, 1, pal.Hairline) // design:allow outline ring, not elevation
	} else if theme.GlassUsesOpaqueSurface(c.Preferences()) {
		card.Shadow(0, 0, 0, theme.GlassBorderWidth, pal.Glass(false).PaperBorder) // design:allow outline ring, not elevation
	}
	return card
}

// FullWindowTransitionGround keeps the same drag target while a canvas is
// animating from an inline rect, without clipping a new rounded mask each frame.
func FullWindowTransitionGround(c *ui.Context, id string, progress float32) ui.Element {
	return fullWindowGround(c, id, windowCanvas, progress)
}

func fullWindowGround(c *ui.Context, id string, kind windowChrome, opacity float32) ui.Element {
	*pendingChrome(c) = kind
	ground := ui.Box(c.Key(id + "-ground")).Absolute().Left(0).Top(0).Right(0).Bottom(0).KeepFocus().DragWindow()
	if !theme.GlassShellEnabled() {
		theme.WithSurface("chrome", func() {
			ground.Background(theme.Ocean().ShellChrome().Ground.Alpha(opacity))
		})
	}
	return ground
}

// Keep the drag target inside the modal focus scope, but outside the area
// where a press dismisses the preview. Native fullscreen has no window to move.
func mediaWindow(c *ui.Context, layer ui.Element, id string) (ui.Element, ui.Rect) {
	r := FullWindowBounds(c)
	var card ui.Element
	layer.Children(func() {
		if isWindowFullscreen() {
			r.X, r.Y = 0, 0
			r.W, r.H = c.Size()
		}
		card = fullWindow(c, id+"-content", windowCanvas, r)
	})
	return card, r
}

func mediaHeaderMetrics(c *ui.Context, bounds ui.Rect) FullWindowHeaderMetrics {
	if bounds.X == 0 {
		return FullWindowCapsuleHeaderMetrics(c, bounds.W, theme.GlassShellPad)
	}
	return FramedCapsuleHeaderMetrics(c, bounds.W+2*bounds.X)
}
