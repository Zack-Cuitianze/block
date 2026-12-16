package ui

import (
	"block/internal/icons"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// SendButtonOptions configures SendButton.
type SendButtonOptions struct {
	ID       string
	Label    string
	Enabled  bool
	Size     float32 // outer diameter, default theme.AIComposerActionSize
	IconSize float32 // arrow glyph, default theme.IconMicro
}

// SendButton is the round "send" button beside a composer input: an accent
// disc with an up arrow while there is something to send, muted otherwise.
// Callers still gate their action on Enabled.
func SendButton(c *ui.Context, opts SendButtonOptions) ui.Element {
	pal := theme.Ocean()
	if opts.ID != "" {
		c.Key(opts.ID)
	}
	size := opts.Size
	if size <= 0 {
		size = theme.AIComposerActionSize
	}
	glyph := opts.IconSize
	if glyph <= 0 {
		glyph = theme.IconMicro
	}
	btn := ui.ButtonBase(c).Size(size, size).Shrink(0).Center().Radius(theme.RadiusPill).
		Disabled(!opts.Enabled).DimDisabled(false).Label(opts.Label)
	hovered := opts.Enabled && btn.Hovered()
	pressed := opts.Enabled && btn.Pressed()
	bg, fg := pal.Selected, pal.TextSecondary
	if opts.Enabled {
		btn.Cursor(ui.CursorPointer)
		bg, fg = pal.Accent, pal.AccentText
		if pressed {
			bg = pal.AccentPressed
		} else if hovered {
			bg = pal.AccentHover
		}
	}
	AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	TactileButton(btn, hovered, pressed, !opts.Enabled)
	btn.Children(func() {
		icons.DrawAnimated(c, icons.ArrowUp, glyph, pal.MonoIconColors(fg), hovered || pressed)
	})
	if opts.ID != "" {
		Probe(btn, opts.ID)
	}
	return btn
}
