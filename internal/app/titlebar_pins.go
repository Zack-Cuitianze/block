package app

import (
	"slices"
	"testing"
	"time"

	"block/internal/model"
	"block/internal/plugins"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type titlebarPin struct {
	button           plugins.ResolvedTitlebarButton
	progress, offset float32
	leaving          bool
}

type titlebarPins struct {
	items          []titlebarPin
	divider, delta float32
}

// Keep the animation on the persistent bar, including while the buttons are
// reparented into the open drawer. Only the final inline list consumes budget.
func planGlassPins(bar ui.Element, p TitlebarProps, vpW, availW float32) *titlebarPins {
	pins := ui.Local(bar, "inline-plugins", func() titlebarPins { return titlebarPins{} })
	inline, _, _ := splitPluginTitlebarButtons(p, vpW, availW)
	items := pins.items
	sameSlots := len(inline) == len(items)
	for i := range items {
		items[i].leaving = true
	}
	for i, button := range inline {
		id := pluginButtonSlotID(button)
		index := slices.IndexFunc(items, func(item titlebarPin) bool {
			return pluginButtonSlotID(item.button) == id
		})
		if index < 0 {
			sameSlots = false
			items = slices.Insert(items, i, titlebarPin{button: button})
			if bar.LayoutBounds().H > 0 {
				bar.Jump("pin:"+id, 0)
			}
		} else {
			items[index].leaving = false
		}
	}
	// Sort only the live entries. A removed slot contracts where it was.
	for i, j := 0, 0; i < len(items); i++ {
		if !items[i].leaving {
			items[i].button = inline[j]
			j++
		}
	}
	pins.divider, pins.delta = 0, 0
	motion := ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.CubicBezier(0.42, 0, 0.58, 1)}
	pins.items = items[:0]
	for i, item := range items {
		id := pluginButtonSlotID(item.button)
		// Only a reorder needs an offset. Insertions and removals already
		// move their neighbours by animating the occupied space.
		pos := float32(i)
		item.offset = 0
		if !sameSlots || testing.Testing() {
			bar.Jump("pin-order:"+id, pos)
		} else {
			item.offset = (bar.AnimateTo("pin-order:"+id, pos, motion) - pos) * (theme.GlassCapsuleBtnSize + theme.Space2)
		}
		target := float32(1)
		if item.leaving {
			target = 0
			if p.MenuState.HoverPluginSlotID == id {
				p.MenuState.HoverPluginSlotID = ""
			}
		}
		item.progress = target
		if !testing.Testing() {
			item.progress = bar.AnimateTo("pin:"+id, target, motion)
		}
		if item.progress <= 0 && item.leaving {
			continue
		}
		pins.items = append(pins.items, item)
		pins.delta += (item.progress - target) * (theme.GlassCapsuleBtnSize + theme.Space2)
		pins.divider = min(1, pins.divider+item.progress)
	}
	dividerTarget := float32(0)
	if len(inline) > 0 {
		dividerTarget = 1
	}
	dividerCost := 1 + 3*theme.Space2
	if p.PluginToolbarPosition == model.PluginToolbarAfterAI && resolveTitlebarSurface(p) != SurfaceEmpty {
		dividerCost *= 2
	}
	pins.delta += (pins.divider - dividerTarget) * dividerCost
	return pins
}

func (pins *titlebarPins) render(c *ui.Context, p TitlebarProps, before, after bool) {
	if pins.divider <= 0 {
		return
	}
	// Both the slot and the gap beside it yield space. At rest this is the
	// original 28 px button and 1 px hairline with 2 px margins on each side.
	slot := func(id string, w, t, offset float32, leaving bool, draw func()) {
		alpha := smoothStep((t - 0.7) / 0.3)
		box := ui.Row(c.Key(id)).Width(w*t).Height(theme.GlassCapsuleBtnSize).Shrink(0).
			Margin(0, -theme.Space2*(1-t), 0, 0).AlignItems(ui.Center).
			Opacity(alpha).IgnoreInput(leaving || t < 1)
		if offset != 0 {
			box.Translate(offset, 0).IgnoreInput(true)
		}
		if t < 1 {
			box.ClipX()
		}
		box.Children(func() {
			ui.Row(c).Absolute().Top(0).Bottom(0).Right(0).Width(w).AlignItems(ui.Center).
				Translate(theme.Space4*(1-alpha), 0).Children(draw)
		})
	}
	divider := func(id string) {
		slot(id, 1+2*theme.Space2, pins.divider, 0, true, func() {
			ui.Box(c).Size(1, 14).MarginX(theme.Space2).Background(theme.Ocean().BtnBorder)
		})
	}
	if before {
		divider("before-plugins")
	}
	for _, item := range pins.items {
		if item.progress <= 0 {
			continue
		}
		b := item.button
		slot("pin-slot:"+pluginButtonSlotID(b), theme.GlassCapsuleBtnSize, item.progress, item.offset, item.leaving, func() {
			props := p
			if item.leaving || item.progress < 1 {
				b.Tooltip = ""
				props.MenuState, props.OnPluginButton, props.OnReorderPluginButton = nil, nil, nil
			}
			renderPluginTitlebarButton(c, props, b)
		})
	}
	if after {
		divider("after-plugins")
	}
}
