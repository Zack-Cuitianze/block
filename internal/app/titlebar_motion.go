package app

import (
	"testing"
	"time"

	"block/internal/plugins"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

func renderFileTools(c *ui.Context, p TitlebarProps, surface TitlebarSurfaceKind, group string, availW float32, divider func()) bool {
	has := surface != SurfaceNote && renderNonNoteTitlebarChrome(c, p, surface, availW)
	plugins.ForEachTitlebarTailSlot(group, func(slot string) {
		switch slot {
		case plugins.TitlebarSlotWrap:
			has = renderSourceWrapButton(c, p, availW) || has
		case plugins.TitlebarSlotZoom:
			if has && divider != nil && !isTightTitlebar(availW) {
				divider()
			}
			id := "tb-img-zoom"
			if surface == SurfaceSVG {
				id = "tb-svg-zoom"
			}
			has = renderZoomCluster(c, id, p, availW) || has
		}
	})
	return has
}

// The content measures at its natural width, including localized labels.
// Only the viewport changes width. The drawer and More never move as a file
// gains or loses actions. An exit is a paint copy, never a live old command.
func renderAnimatedFileTools(c *ui.Context, p TitlebarProps, surface TitlebarSurfaceKind, group string, availW float32, divider func()) {
	_, gap := titlebarButtonMetrics()
	// Solid controls already have their own outlines. Keep the existing
	// single gap to the tools instead of adding the capsule's dividers.
	if !theme.GlassShellEnabled() {
		divider = nil
	}
	slot := ui.Row(c.Key("file-tools")).Shrink(0).FillHeight().Margin(0, -gap, 0, 0)
	prev := slot.LayoutBounds()
	snap := prev.H == 0 || c.Instant() || c.Preferences().ReduceMotion || testing.Testing()
	slot.Children(func() {
		mode := titlebarSurfaceMode(surface, p.SVGShowSource, p.HTMLShowSource, p.HTMLHasSource)
		tools := ui.Row(c.Key("file-tools:" + string(mode))).AlignItems(ui.Center).Shrink(0).Gap(gap).FillHeight()
		natural := tools.LayoutBounds()
		if !snap && natural.W > prev.W {
			p.fileClipLeft = natural.X + natural.W - prev.W
		}
		has := false
		tools.Children(func() {
			has = renderFileTools(c, p, surface, group, availW, divider)
			if has {
				if divider != nil {
					divider()
				}
				tools.Padding(0, gap, 0, 0)
			}
		})
		if !testing.Testing() && !c.Preferences().ReduceMotion {
			tools.Transition(ui.ElementTransition{
				Colors: true, Duration: 75 * time.Millisecond,
				Enter: &ui.Motion{X: theme.Space6, Opacity: 0}, Exit: &ui.Motion{X: theme.Space6, Opacity: 0},
			})
		}
		if snap {
			return
		}
		target := natural.W
		if !has {
			target = 0
		} else if natural.H == 0 {
			// Hold the old edge for one measurement, including on reversal.
			target = prev.W
			if p.MenuState != nil {
				p.MenuState.railMeasuring = true
			}
			tools.Opacity(0).IgnoreInput(true)
			c.Invalidate()
		}
		d := 220 * time.Millisecond
		if target < prev.W {
			d = 200 * time.Millisecond
		}
		shown := slot.AnimateTo("file-width", target, ui.Animation{Duration: d, Ease: ui.CubicBezier(.32, .12, .24, 1)})
		if slot.Settled("file-width") {
			shown = target
		}
		slot.Width(shown).ClipX()
		// An auto-sized absolute child normally measures against its shrinking
		// parent. Free the left margin so even a zero-width slot measures the
		// full row; the right inset and actual hit rectangles stay unchanged.
		tools.Absolute().Top(0).Bottom(0).Right(0).Margin(0, 0, 0, -availW)
		if m := p.MenuState; m != nil {
			// Subtract the in-flight difference from the measured tail so its
			// final size, never the animation, determines which pins fit.
			m.tailExtraW += shown - target
			m.railRemaining += target - shown
		}
	})
}

func (p TitlebarProps) revealFileTool(e ui.Element) {
	if p.fileClipLeft <= 0 {
		return
	}
	b := e.LayoutBounds()
	t := smoothStep((b.X - p.fileClipLeft + theme.Space10) / theme.Space10)
	if t < 1 {
		e.Opacity(t).Translate(theme.Space6*(1-t), 0).IgnoreInput(true)
	}
}
