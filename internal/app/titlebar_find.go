package app

import (
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// findCapsuleSlide is how far the outgoing and incoming content travel while
// the tail capsule switches between the page actions and find.
const findCapsuleSlide = theme.Space10

// titlebarFindMaxInput caps the capsule's query field so the tabs keep room.
func titlebarFindMaxInput(availW float32) float32 {
	return min(max(availW*0.3, theme.Space24*3), 160)
}

// renderGlassTailCapsule draws the right capsule. t is 0 for the page actions,
// 1 for find; in between the capsule's width follows t while the actions fade
// out toward the left and find comes in from the right, both pinned to the
// capsule's fixed right edge. Closing runs the same motion backwards.
func renderGlassTailCapsule(c *ui.Context, p TitlebarProps, capsule ui.Element, t, availW float32) {
	m := p.MenuState
	maxInput := titlebarFindMaxInput(availW)
	moving := t > 0 && t < 1 && m != nil && p.RenderFind != nil
	if !moving && t > 0 && t < 1 {
		t = 1
	}
	blockui.GlassToolbarCapsuleSurface(capsule.PaddingX(theme.Space4).AlignItems(ui.Center)).Children(func() {
		stage := ui.Row(c.Key("glass-cap-stage")).Shrink(0).FillHeight().AlignItems(ui.Center)
		var findW float32
		if moving {
			findW = p.FindWidth(c, maxInput)
			tailW := m.findTailW
			if tailW <= 0 {
				tailW = findW
			}
			stage.Width(tailW + (findW-tailW)*t).ClipX()
		}
		live := p.FindActive != nil && p.FindActive()
		stage.Children(func() {
			if t < 1 {
				layer := ui.Row(c.Key("glass-cap-tail-layer")).Shrink(0).AlignItems(ui.Center)
				if moving {
					layer.Absolute().Top(0).Bottom(0).Right(0).
						Opacity(1-smoothStep(t/0.55)).Translate(-findCapsuleSlide*t, 0).IgnoreInput(live)
				} else {
					layer.FillHeight()
					if w := layer.Bounds().W; w > 0 && m != nil {
						m.findTailW = w
					}
				}
				layer.Children(func() { renderTitlebarTail(c, p, 0, availW) })
			}
			if t > 0 {
				// Pinned to the right edge at its full width, so the stage can
				// ease toward that width as the query and the count change.
				layer := ui.Row(c.Key("glass-cap-find-layer")).Shrink(0).AlignItems(ui.Center).
					Absolute().Top(0).Bottom(0).Right(0)
				if moving {
					layer.Width(findW).
						Opacity(smoothStep((t-0.3)/0.7)).Translate(findCapsuleSlide*(1-t), 0).IgnoreInput(!live)
				} else {
					w := p.FindWidth(c, maxInput)
					layer.Width(w)
					stage.Width(blockui.RevealTo(stage, "find-width", w)).ClipX()
				}
				layer.Children(func() { p.RenderFind(c, live, maxInput) })
			}
		})
	})
}

func smoothStep(x float32) float32 {
	x = min(1, max(0, x))
	return x * x * (3 - 2*x)
}
