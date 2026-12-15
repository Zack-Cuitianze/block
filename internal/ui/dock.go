package ui

import (
	"testing"
	"time"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// DockResizeHandle sits outside the clipped slab so its grip can fill the gap.
// Start dragging at the displayed width, even if the preferred width is larger.
func DockResizeHandle(c *ui.Context, id string, width, limit float32, setWidth func(float32)) {
	if limit < theme.AIPanelMinWidth {
		return
	}
	var changed bool
	if theme.GlassShellEnabled() {
		changed = SeamlessInvertResizeHandle(c, id, &width, theme.AIPanelMinWidth, limit, theme.AIPanelDefaultWidth)
	} else {
		changed = ResizeHandle(c, id, &width, theme.AIPanelMinWidth, limit, true, theme.AIPanelDefaultWidth)
	}
	if changed {
		setWidth(width)
		c.Invalidate()
	}
}

// DockHeader aligns the right-hand panels. Only glass panels share a row
// with the window controls. Solid panels start below the title bar.
func DockHeader(c *ui.Context, key string, overlay, fullscreen bool) ui.Element {
	return DockHeaderGlass(c, key, overlay, fullscreen, theme.GlassShellEnabled())
}

// DockHeaderGlass is DockHeader with an explicit glass-surface override, used
// by floating glass panels that stay translucent even on the classic solid shell.
func DockHeaderGlass(c *ui.Context, key string, overlay, fullscreen, glass bool) ui.Element {
	left, right, height := theme.Space16, theme.DockPanelInset, theme.DockHeaderHeight
	if glass {
		right, height = theme.GlassShellPad, theme.GlassTitlebarHeight
	}
	if fullscreen {
		tb := TitleBar(c)
		if !glass {
			height = max(theme.TitleBarHeight, tb.Height)
		}
		if tb.Left > 0 {
			if MacTrafficLightClear() {
				if glass {
					// In glass mode, the AI slab sits GlassShellPad inside the window.
					left = max(float32(76), tb.Left-theme.GlassShellPad+theme.Space8)
				} else {
					left = max(theme.TrafficLeadingMacOS, tb.Left+theme.Space12)
				}
			} else {
				inset := tb.Left + theme.Space12
				if glass {
					inset = max(theme.GlassShellPad, tb.Left-theme.GlassShellPad+theme.Space12)
				}
				left = max(left, inset)
			}
		}
		if theme.IsMacOS() && !glass {
			right = theme.TitleBarActionTrailing()
		} else if !theme.IsMacOS() && tb.Right > 0 {
			if glass {
				// Slab sits GlassShellPad inside the window; cancels the Space8 capsule gap.
				right = max(right, tb.Right)
			} else {
				right = tb.Right + theme.Space8
			}
		}
	}
	header := ui.Row(c.Key(key)).FillWidth().Height(height).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center)
	if glass && !fullscreen && WindowControlsDrawn() {
		if w, _ := c.Size(); w > 0 {
			if r := header.LayoutBounds(); r.W > 0 && r.Y < theme.GlassTitlebarHeight {
				edge := max(w-r.X-r.W, 0)
				right = max(right, TitleBar(c).Right-edge+theme.Space8)
			}
		}
	}
	header.Padding(0, right, 0, left)
	if !glass {
		header.Background(theme.Ocean().Paper)
	} else if overlay {
		header.Absolute().Top(0).Left(0).Right(0).ZIndex(5)
		if !fullscreen {
			header.PassThrough()
		}
	}
	if fullscreen {
		header.DragWindow()
	}
	return header
}

// DockTitle yields to the action buttons when the panel narrows.
func DockTitle(c *ui.Context, title string, fullscreen bool) {
	size, line := theme.FontBody, theme.LineBody
	if fullscreen {
		size, line = theme.FontTitle, theme.LineTitle
	}
	LiveFadeText(c, title).FontSize(size).FixedLineHeight(line).FontWeight(theme.WeightTitle).
		TextColor(theme.Ocean().Text).Shrink(1).MinWidth(0)
}

// DockPanel renders a docked side panel whose layout width eases open and
// shut along the OS-native dock curve (DockRevealTo), so the neighbouring
// columns glide with it instead of jumping. While it moves, content keeps its
// full width and slides in with the panel's inner edge; at rest the panel takes
// its content's natural width. Call it every frame, open or not, so a closing
// panel can finish leaving. Returns the clamped 0..1 open progress.
//
// Every expanding side panel (file tree, AI, plugin panels opened through the
// plugin API) goes through DockPanel, so they all share one motion. A slot
// that first mounts already open (a caller that only builds it while open, or
// a layout switch that rebuilds it) still grows in from nothing, except in a
// window's first moments, where panels just show.
// DockPanelGap is DockPanel with a gap on the side facing the main column that
// collapses together with the panel, so a closed panel leaves no stray gap.
func DockPanelGap(c *ui.Context, key string, open bool, width, gap float32, fromRight bool, content func()) float32 {
	return DockPanelGapSnap(c, key, open, width, gap, fromRight, false, content)
}

// DockPanelGapSnap is DockPanelGap with an optional snapMount flag: when true
// and the slot mounts already open (such as returning from fullscreen AI), it
// appears at full width immediately instead of sliding in from zero.
func DockPanelGapSnap(c *ui.Context, key string, open bool, width, gap float32, fromRight, snapMount bool, content func()) float32 {
	return DockPanelGapHandoff(c, key, open, width, gap, fromRight, snapMount, DockHandoff{}, content)
}

// DockHandoff describes one panel taking over a dock from another in the same
// frame (AI to feedback, say). Slots sharing a dock all get the same value:
// the leaving slot drops to nothing at once and the arriving one starts from
// From, the progress the dock had last frame, so the dock keeps its width
// instead of one panel closing while the other opens.
type DockHandoff struct {
	Active bool
	From   float32
}

// DockPanelGapHandoff is DockPanelGapSnap for slots that share one dock.
func DockPanelGapHandoff(c *ui.Context, key string, open bool, width, gap float32, fromRight, snapMount bool, handoff DockHandoff, content func()) float32 {
	return DockPanelHandoff(c, key, open, width+gap, fromRight, snapMount, handoff, func() {
		row := ui.Row(c.Key(key + "-gap")).Shrink(0).FillHeight()
		if fromRight {
			row.Padding(0, 0, 0, gap)
		} else {
			row.Padding(0, gap, 0, 0)
		}
		row.Children(content)
	})
}

func DockPanel(c *ui.Context, key string, open bool, width float32, fromRight bool, content func()) float32 {
	return DockPanelSnap(c, key, open, width, fromRight, false, content)
}

// DockPanelSnap is DockPanel with an optional snapMount flag to mount open at
// full width immediately without a slide-in animation.
func DockPanelSnap(c *ui.Context, key string, open bool, width float32, fromRight, snapMount bool, content func()) float32 {
	return DockPanelHandoff(c, key, open, width, fromRight, snapMount, DockHandoff{}, content)
}

// DockPanelHandoff is DockPanelSnap for slots that share one dock.
func DockPanelHandoff(c *ui.Context, key string, open bool, width float32, fromRight, snapMount bool, handoff DockHandoff, content func()) float32 {
	target := float32(0)
	if open {
		target = 1
	}
	slot := ui.Row(c.Key(key)).Shrink(0).FillHeight()
	if handoff.Active {
		from := float32(0)
		if open {
			from = min(max(handoff.From, 0), 1)
		}
		if seen := ui.Local(slot, "dockSeen", func() bool { return false }); seen != nil {
			*seen = true
		}
		slot.Jump("dockOpen", from)
	}
	p, entering := dockReveal(c, slot, open, snapMount)
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	if !entering && (slot.Settled("dockOpen") || almostZero(p-target, 0.0005)) {
		p = target
	}
	if p <= 0 && !entering {
		slot.Width(0)
		return 0
	}
	// The content keeps one element path at rest and in motion, so its state
	// (scroll, focus, hover) survives the panel opening and closing.
	moving := p < 1
	shown := width * p
	if moving {
		slot.Width(shown).Clip()
	}
	slot.Children(func() {
		inner := ui.Row(c.Key(key + "-content")).Shrink(0).FillHeight()
		if moving {
			inner.Width(width)
			if !fromRight {
				inner.Translate(shown-width, 0)
			}
		}
		inner.Children(content)
	})
	return p
}

// dockWarmup is how long after a window first builds a panel mounting open
// just shows, so launch and restored layouts do not slide in.
const dockWarmup = 400 * time.Millisecond

// dockReveal returns the slot's open progress, and whether it mounted open in
// this frame and starts growing in from nothing: its content is built even at
// zero width then, so a shared-element Match inside can start its flight.
func dockReveal(c *ui.Context, slot ui.Element, open, snapMount bool) (float32, bool) {
	if seen := ui.Local(slot, "dockSeen", func() bool { return false }); seen != nil && !*seen {
		*seen = true
		if open && !snapMount && !testing.Testing() && dockWindowWarm(c) {
			a := DockAnimation(true)
			slot.AnimateTo("dockOpen", 0, a) // mounts the channel closed
			return slot.AnimateTo("dockOpen", 1, a), true
		}
	}
	return DockRevealTo(slot, "dockOpen", open), false
}

// dockWindowWarm reports whether the window has been showing for dockWarmup.
func dockWindowWarm(c *ui.Context) bool {
	now := c.Now()
	if now.IsZero() {
		return false
	}
	born := ui.Local(c.Root(), "dockWindowBorn", func() time.Time { return now })
	return born != nil && now.Sub(*born) >= dockWarmup
}
