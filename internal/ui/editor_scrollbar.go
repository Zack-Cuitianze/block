package ui

import (
	"math"
	"time"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// Scrollbar spec "A+D": a 2px square, flush line inset by ScrollEdgeInset
// (1px) from the edge at rest; ScrollThumbHoverWidth (7px) at the same
// ScrollEdgeInset while the hot hit area is hovered or dragged. Identical on
// macOS / Windows / Linux.

// StandardScrollbarStyle is the resting style every window theme installs
// (uiTheme.ScrollbarStyle). Thumb / Hover / Active come from pal.
func StandardScrollbarStyle(pal theme.Palette) ui.ScrollbarStyle {
	style := ui.ScrollbarStyle{
		TrackWidth: theme.ScrollThumbWidth + 2*theme.ScrollEdgeInset,
		ThumbWidth: theme.ScrollThumbWidth,
		Square:     true,
		Flush:      true,
		MinLength:  32,
		Thumb:      pal.ScrollThumb,
		Hover:      pal.ScrollThumbHover,
		Active:     pal.ScrollThumbHover,
	}
	if theme.GlassShellEnabled() {
		style.Square = false
		style.Thumb = pal.ScrollThumbHover
		style.Hover = pal.TextSecondary.Alpha(0.75)
		style.Active = pal.TextSecondary
	}
	return style
}

// HotScrollbarStyle is StandardScrollbarStyle widened to
// theme.ScrollThumbHoverWidth while keeping the same ScrollEdgeInset.
func HotScrollbarStyle(pal theme.Palette) ui.ScrollbarStyle {
	s := StandardScrollbarStyle(pal)
	s.TrackWidth = theme.ScrollThumbHoverWidth + 2*theme.ScrollEdgeInset
	s.ThumbWidth = theme.ScrollThumbHoverWidth
	return s
}

func accessibleScrollbarStyle(style ui.ScrollbarStyle, pal theme.Palette, prefs ui.Preferences) ui.ScrollbarStyle {
	if theme.GlassShellEnabled() && theme.GlassUsesOpaqueSurface(prefs) {
		style.ThumbWidth = max(style.ThumbWidth, theme.Space4)
		style.TrackWidth = max(style.TrackWidth, style.ThumbWidth+2*theme.ScrollEdgeInset)
		style.Thumb = pal.TextSecondary
		style.Hover = pal.Text
		style.Active = pal.Text
	}
	return style
}

// EditorScrollbars gives a codeed.View wrapper the same scroll-only vertical
// scrollbar as AutoHideScrollbars while keeping codeed's NoScrollbars=true so
// line wrap width stays constant (right inset is always theme.ScrollGutter).
// The thumb is painted in wrapper's right gutter via DrawOver at
// theme.ScrollEdgeInset from wrapper's right edge.
type EditorScrollbars struct {
	initialized bool
	lastState   *codeed.State
	lastScrollY float64
	lastMaxY    float64
	showUntil   time.Time
	visible     bool
	hot         bool
	overBar     bool
	holdingBar  bool
	dragGrab    float32
	findOpen    bool
	lastBounds  ui.Rect
	lastWrapH   float64
	lastScale   float32
	hotWidth      float32
	hotAnimAt     time.Time
	fadeInAt      time.Time
	edFocused     bool
	refocusEditor bool
}

const (
	scrollFadeInDuration  = 80 * time.Millisecond
	scrollFadeOutDuration = 180 * time.Millisecond
)

// Prepare runs before codeed.View each frame. It disables codeed's built-in
// scrollbars so text wrap width never shifts and returns the constant wrapper
// padding (theme.ScrollGutter, 0) where EditorScrollbars paints the thumb.
func (h *EditorScrollbars) Prepare(c *ui.Context, st *codeed.State, findOpen bool) (right, bottom float32) {
	if c == nil || st == nil {
		return 0, 0
	}
	pal := theme.Ocean()
	now := c.Now()
	h.findOpen = findOpen

	vH, cH, canV := h.verticalMetrics(st, h.lastWrapH)
	maxY := max(cH-vH, 0)
	curY := st.ScrollY()
	if !h.initialized || h.lastState != st {
		h.initialized = true
		h.lastState = st
		h.lastScrollY = curY
		h.lastMaxY = maxY
		h.showUntil = time.Time{}
		h.visible = false
		h.hot = false
		h.overBar = false
		h.holdingBar = false
		h.dragGrab = 0
		h.hotWidth = 0
		h.hotAnimAt = time.Time{}
		h.fadeInAt = time.Time{}
	}

	maxYChanged := math.Abs(maxY-h.lastMaxY) > 0.5
	if math.Abs(curY-h.lastScrollY) > 0.1 {
		h.lastScrollY = curY
		if canV && (h.holdingBar || !maxYChanged) {
			h.showUntil = now.Add(ScrollHideDelay)
		}
	}
	h.lastMaxY = maxY
	if !canV {
		h.showUntil = time.Time{}
		h.overBar = false
		h.holdingBar = false
	}

	prevVisible := h.visible
	timedVisible := !h.showUntil.IsZero() && now.Before(h.showUntil)
	h.visible = canV && (timedVisible || h.holdingBar)
	if !prevVisible && h.visible {
		h.fadeInAt = now
	}
	h.hot = h.visible && (h.overBar || h.holdingBar)

	st.NoScrollbars = true
	st.KeepScrollbars = false
	st.Scrollbar = StandardScrollbarStyle(pal)
	return theme.ScrollGutter, 0
}

// Observe runs right after codeed.View with the padded wrapper whose right
// theme.ScrollGutter strip hosts the custom-drawn vertical scrollbar. It handles
// edge hover, thumb drag, track jump, gutter wheel forwarding, 750ms auto-hide,
// and painting via DrawOver.
func (h *EditorScrollbars) Observe(c *ui.Context, wrapper, ed ui.Element, st *codeed.State) {
	if c == nil || st == nil || !wrapper.Valid() {
		return
	}
	if h.refocusEditor {
		h.refocusEditor = false
		if ed.Valid() {
			ed.Focus()
		}
	}
	if ed.Valid() {
		h.edFocused = ed.Focused()
	} else {
		h.edFocused = false
	}
	now := c.Now()
	b := wrapper.Bounds()
	if b.W > 0 && b.H > 0 {
		h.lastBounds = b
	}
	if b.H > 0 {
		h.lastWrapH = float64(b.H)
	}

	win := ensureWindowScrollInput(c)
	primaryDown := win != nil && win.primaryDown
	if !primaryDown {
		h.holdingBar = false
	}

	pal := theme.Ocean()
	prefs := c.Preferences()
	restStyle := accessibleScrollbarStyle(StandardScrollbarStyle(pal), pal, prefs)
	hotStyle := accessibleScrollbarStyle(HotScrollbarStyle(pal), pal, prefs)
	hotTrackW := hotStyle.TrackWidth

	vH, cH, canV := h.verticalMetrics(st, float64(b.H))
	maxY := max(cH-vH, 0)
	curY := st.ScrollY()
	maxYChanged := math.Abs(maxY-h.lastMaxY) > 0.5
	if math.Abs(curY-h.lastScrollY) > 0.1 {
		h.lastScrollY = curY
		if canV && (h.holdingBar || !maxYChanged) {
			h.showUntil = now.Add(ScrollHideDelay)
		}
	}
	h.lastMaxY = maxY

	activeTimed := canV && !h.showUntil.IsZero() && now.Before(h.showUntil)
	overV, _ := pointerOverTrackEdges(wrapper, hotTrackW, activeTimed || h.holdingBar, false)

	wrapper.HandleInput(func(ev ui.InputEvent) bool {
		wb := h.lastBounds
		vH, cH, scrollable := h.verticalMetrics(st, float64(wb.H))
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 || !scrollable || (!h.visible && !h.holdingBar) || wb.W <= 0 || wb.H <= 0 || ev.X < wb.W-hotTrackW {
				return false
			}
			bar := verticalEditorScrollbar(ui.Rect{W: wb.W, H: wb.H}, vH, cH, st.ScrollY(), hotStyle)
			if !bar.Scrolls() {
				return false
			}
			t0, n := bar.Thumb()
			h.holdingBar = true
			if h.edFocused {
				h.refocusEditor = true
			}
			h.showUntil = ev.Time.Add(ScrollHideDelay)
			if ev.Y >= t0 && ev.Y <= t0+n {
				h.dragGrab = ev.Y - t0
			} else {
				h.dragGrab = n / 2
				st.SetScrollY(float64(bar.OffsetAt(ev.Y - h.dragGrab)))
				h.lastScrollY = st.ScrollY()
			}
			return true

		case ui.InputPointerMove:
			if !h.holdingBar {
				return false
			}
			bar := verticalEditorScrollbar(ui.Rect{W: wb.W, H: wb.H}, vH, cH, st.ScrollY(), hotStyle)
			if bar.Scrolls() {
				st.SetScrollY(float64(bar.OffsetAt(ev.Y - h.dragGrab)))
				h.lastScrollY = st.ScrollY()
			}
			h.showUntil = ev.Time.Add(ScrollHideDelay)
			return true

		case ui.InputPointerUp:
			if !h.holdingBar || (ev.Button != 0 && !ev.Canceled) {
				return false
			}
			h.holdingBar = false
			h.showUntil = ev.Time.Add(ScrollHideDelay)
			return true

		case ui.InputScroll:
			if !scrollable || ev.DY == 0 || wb.W <= 0 || ev.X < wb.W-theme.ScrollGutter {
				return false
			}
			before := st.ScrollY()
			st.SetScrollY(before + float64(ev.DY))
			if st.ScrollY() == before {
				return false
			}
			h.lastScrollY = st.ScrollY()
			h.showUntil = ev.Time.Add(ScrollHideDelay)
			return true
		}
		return false
	})

	if overV || h.holdingBar {
		h.showUntil = now.Add(ScrollHideDelay)
	}

	nextTimed := !h.showUntil.IsZero() && now.Before(h.showUntil)
	nextVisible := canV && (nextTimed || h.holdingBar)
	nextHot := nextVisible && (overV || h.holdingBar)

	changed := nextVisible != h.visible || nextHot != h.hot
	if !h.visible && nextVisible {
		h.fadeInAt = now
	}
	h.overBar = overV
	h.visible = nextVisible
	h.hot = nextHot

	wrapper.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if r.W > 0 && r.H > 0 {
			h.lastBounds = r
			h.lastWrapH = float64(r.H)
		}
		if sc := p.Scale(); sc > 0 {
			h.lastScale = sc
		}
		if !h.visible {
			return
		}
		vH, cH, scrollable := h.verticalMetrics(st, float64(r.H))
		if !scrollable {
			return
		}
		pNow := p.Now()
		reduceMotion := p.Preferences().ReduceMotion
		needFrame := false

		// Smooth hover width interpolation.
		targetW := restStyle.ThumbWidth
		if h.hot {
			targetW = hotStyle.ThumbWidth
		}
		if reduceMotion || h.hotWidth <= 0 || h.hotAnimAt.IsZero() {
			h.hotWidth = targetW
		} else if dt := pNow.Sub(h.hotAnimAt).Seconds(); dt > 0 {
			if dt > 0.1 {
				dt = 0.1
			}
			t := float32(1 - math.Exp(-dt*22))
			h.hotWidth += (targetW - h.hotWidth) * t
			if math.Abs(float64(targetW-h.hotWidth)) <= 0.1 {
				h.hotWidth = targetW
			} else {
				needFrame = true
			}
		} else if math.Abs(float64(targetW-h.hotWidth)) > 0.1 {
			needFrame = true
		}
		h.hotAnimAt = pNow

		style := restStyle
		if h.hot {
			style = hotStyle
		}
		style.ThumbWidth = h.hotWidth
		style.TrackWidth = h.hotWidth + 2*theme.ScrollEdgeInset

		// Smooth fade-in on appear and fade-out during the last scrollFadeOutDuration before auto-hide.
		alpha := float32(1)
		if !reduceMotion && !h.fadeInAt.IsZero() {
			elapsed := pNow.Sub(h.fadeInAt)
			if elapsed < scrollFadeInDuration {
				if elapsed < 0 {
					elapsed = 0
				}
				alpha *= float32(elapsed) / float32(scrollFadeInDuration)
				needFrame = true
			}
		}
		if !reduceMotion && !h.holdingBar && !h.overBar && !h.showUntil.IsZero() {
			rem := h.showUntil.Sub(pNow)
			if rem <= 0 {
				return
			}
			if rem < scrollFadeOutDuration {
				alpha *= float32(rem) / float32(scrollFadeOutDuration)
				needFrame = true
			} else {
				p.After(rem - scrollFadeOutDuration)
			}
		}
		if alpha < 1 {
			style.Thumb = style.Thumb.Alpha(alpha)
			style.Hover = style.Hover.Alpha(alpha)
			style.Active = style.Active.Alpha(alpha)
		}

		bar := verticalEditorScrollbar(r, vH, cH, st.ScrollY(), style)
		p.ScrollbarThumb(bar, ui.ScrollbarState{Hovered: h.hot})
		if needFrame {
			p.AnimationFrame()
		}
	})

	if changed {
		c.Invalidate()
	}
	if nextVisible && !h.findOpen && !overV && !h.holdingBar {
		scheduleScrollHideFrame(c, now, h.showUntil)
	}
}

func (h *EditorScrollbars) verticalMetrics(st *codeed.State, fallbackH float64) (viewH, contentH float64, canV bool) {
	if st == nil || st.Buffer == nil {
		return 0, 0, false
	}
	viewH = st.ViewportHeight()
	if viewH <= 0 {
		viewH = fallbackH
	}
	if viewH <= 0 {
		return 0, 0, false
	}
	snap := st.Buffer.Snapshot()
	total := st.LineTop(snap.LineCount())
	if !st.NoScrollPastEnd && !st.FitContent {
		fontSize := st.Font.Size
		if fontSize <= 0 {
			fontSize = 13
		}
		lhMult := st.LineHeight
		if lhMult <= 0 {
			lhMult = 1.5
		}
		scale := h.lastScale
		if scale <= 0 {
			scale = 1
		}
		lineH := math.Round(float64(fontSize*lhMult*scale)) / float64(scale)
		scrollMax := max(0, total-lineH)
		contentH = scrollMax + viewH
	} else {
		contentH = max(total, viewH)
	}
	return viewH, contentH, contentH > viewH+0.5
}

func verticalEditorScrollbar(box ui.Rect, viewH, contentH, scrollY float64, style ui.ScrollbarStyle) ui.Scrollbar {
	return ui.Scrollbar{
		Box:     box,
		View:    float32(viewH),
		Content: float32(contentH),
		Offset:  float32(scrollY),
		Style:   style,
	}
}
