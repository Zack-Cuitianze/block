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

// Both layers are pinned to the same right edge. The source input is built
// from the first frame (including t=0), so typing never lands in the document.
func renderGlassTailCapsule(c *ui.Context, p TitlebarProps, capsule ui.Element, t, availW, navW float32) {
	m := p.MenuState
	live := p.FindActive != nil && p.FindActive()
	source := p.sourceFind != nil
	maxInput := titlebarFindMaxInput(availW)
	if source {
		// Use the real left rail, including the brand and pinned buttons.
		// Give back tab space before losing the input or its close button.
		room := availW - navW - 2*theme.GlassShellPad - 2*theme.Space4
		minimum := theme.Space10 + theme.GlassCapsuleBtnSize + 2*theme.Space24
		p.sourceFind.limit = max(theme.Space10+theme.GlassCapsuleBtnSize, min(room-2*theme.Space4, max(minimum, room-tabMinW)))
	}
	blockui.GlassToolbarCapsuleSurface(capsule.PaddingX(theme.Space4).AlignItems(ui.Center)).Children(func() {
		stage := ui.Row(c.Key("glass-cap-stage")).Shrink(0).FillHeight().AlignItems(ui.Center)
		drawFind := t > 0 || (source && live)
		var width, findW float32
		if drawFind {
			findW = p.FindWidth(c, maxInput)
			if t == 0 || (m != nil && m.findTailW <= 0) {
				stage.Jump("find-width", findW)
			}
			width = blockui.SpringPanelTo(stage, "find-width", findW)
			if t < 1 && m != nil && m.findTailW > 0 {
				width = m.findTailW + (width-m.findTailW)*t
			}
			stage.Width(width).ClipX()
		}
		stage.Children(func() {
			if t < 1 {
				layer := ui.Row(c.Key("glass-cap-tail-layer")).Shrink(0).AlignItems(ui.Center)
				if drawFind {
					end := float32(0.55)
					if source {
						end = 0.43
					}
					// Keep the toolbar at its intrinsic width even when the query is
					// shorter, or the user has resized the window while searching.
					layer.Absolute().Top(0).Bottom(0).Right(0).Margin(0, 0, 0, -availW).
						Opacity(1-smoothStep(t/end)).Translate(-findCapsuleSlide*t, 0).IgnoreInput(true)
				} else {
					layer.FillHeight()
				}
				if w := layer.LayoutBounds().W; w > 0 && m != nil && !live {
					m.findTailW = w
				}
				layer.Children(func() { renderTitlebarTail(c, p, 0, availW) })
			}
			if drawFind {
				if m != nil {
					m.railRemaining = findW - width
					if !live {
						m.railRemaining = m.findTailW - width
					}
				}
				fade := float32(0.3)
				if source {
					fade = 0.43
					findW = width
					p.sourceFind.shown = findW
				}
				layer := ui.Row(c.Key("glass-cap-find-layer")).Shrink(0).AlignItems(ui.Center).
					Absolute().Top(0).Bottom(0).Right(0).Width(findW).
					Opacity(smoothStep((t-fade)/(1-fade))).Translate(findCapsuleSlide*(1-t), 0).IgnoreInput(!live)
				layer.Children(func() { p.RenderFind(c, live, maxInput) })
			}
		})
	})
}

func smoothStep(x float32) float32 {
	x = min(1, max(0, x))
	return x * x * (3 - 2*x)
}
