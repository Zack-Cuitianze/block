package ui

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// TextInputOptions configures Block's styled single-line text input.
type TextInputOptions struct {
	ID          string
	Placeholder string
	Label       string
	Password    bool
	Disabled    bool
	AutoFocus   bool
	Height      float32
}

// TextAreaOptions configures Block's styled multi-line text area.
type TextAreaOptions struct {
	ID          string
	Placeholder string
	Label       string
	Disabled    bool
	AutoFocus   bool
	Height      float32
}

// TextInput renders a single-line form field: HeightCompact (28), RadiusSM,
// 1px BtnBorder, Space8 horizontal inset, FontBody text, Placeholder tint,
// and an accent border + translucent outer halo whenever focused (keyboard or pointer).
//
// It returns the frame (size it, lay it out) and the input inside it (read
// Changed, Focused, Submitted from it). See InputWell for why they are split.
func TextInput(c *ui.Context, value *string, opts TextInputOptions) (frame, in ui.Element) {
	pal := theme.Ocean()
	wellKey := ""
	if opts.ID != "" {
		wellKey = opts.ID + "-well"
	}
	frame, in = InputWell(c, wellKey, theme.InputPadX, theme.InputPadX, func() ui.Element {
		if opts.ID != "" {
			c.Key(opts.ID)
		}
		el := ui.TextInputBase(c, value).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.Text).CaretColor(pal.Accent).PlaceholderColor(pal.Placeholder).
			OnTextKey(TakeHostChord)
		if opts.Disabled {
			el.Disabled(true).DimDisabled(false)
		}
		if opts.Placeholder != "" {
			el.Placeholder(opts.Placeholder)
		}
		if opts.Label != "" {
			el.Label(opts.Label)
		}
		if opts.Password {
			el.Password()
		}
		if opts.AutoFocus {
			el.AutoFocus()
		}
		return el
	})
	h := opts.Height
	if h <= 0 {
		h = theme.InputHeight
	}
	frame.Height(h).Radius(theme.RadiusSM)
	StyleInputFrame(frame, in, theme.RadiusPill)
	if opts.Disabled {
		frame.Opacity(theme.DisabledOpacity)
	}
	InputEditMenu(in)
	if opts.ID != "" {
		Probe(frame, opts.ID)
	}
	return frame, in
}

// InputWell hosts a single-line input inside a row that owns the frame and
// the horizontal inset. MyGo clips an input's text to its border box, so when
// the input itself carries the padding a long value scrolls right up to the
// frame edge. With the inset on the well, text stops where the padding starts.
//
// build creates the input; InputWell strips its frame and padding and lets it
// fill the well. Give the returned well the size, background, border, radius
// and focus halo; keep text styling and input handling on the input.
func InputWell(c *ui.Context, key string, padLeft, padRight float32, build func() ui.Element) (well, in ui.Element) {
	if key != "" {
		c.Key(key)
	}
	well = ui.Row(c).Padding(0, padRight, 0, padLeft).AlignItems(ui.Center).Cursor(ui.CursorText)
	well.Children(func() {
		in = build().Padding(0).Background(ui.Transparent).BorderWidth(0).Radius(0).
			Grow(1).MinWidth(0).FillHeight().FocusRing(false)
	})
	if well.Clicked() {
		in.Focus()
	}
	return well, in
}

// StyleInputFrame paints the standard Block input frame (surface, border,
// placeholder contrast, and soft focus border + halo) onto frame based on the
// state of the hosted input element in (which may be frame itself for a bare
// input/textarea). Use this with InputWell so all custom inputs share one style.
func StyleInputFrame(frame, in ui.Element, glassRadius float32) ui.Element {
	pal := theme.Ocean()
	disabled := in.IsDisabled()
	focused := in.Focused() && !disabled
	hovered := frame.Hovered() && !disabled
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		bg := glassControlBackground(g, hovered, false, false)
		bd := g.ControlBorder
		if focused {
			if !pal.Dark {
				bg = g.ControlHoverBG
			}
			// Keep the 0.5px border slot transparent so layout never shifts;
			// ApplyInputFocusHalo paints the crisp 1px soft stroke and glow.
			bd = ui.Transparent
		} else if hovered {
			bd = g.ControlBorder.Mix(pal.Text, 0.10)
		}
		if glassRadius > 0 {
			frame.Radius(glassRadius)
		}
		glassSurfaceFill(frame, nil, bg, bg.Over(pal.Card)).
			Border(theme.GlassBorderWidth, bd)
		in.PlaceholderColor(pal.GlassTextColor(pal.TextSecondary, bg))
	} else {
		bg, bd := pal.InputSurfaceColors(focused, hovered)
		AnimateSurfaceColors(frame, bg, bd, false)
	}
	if focused {
		ApplyInputFocusHalo(frame)
	}
	return frame
}

// TextArea renders a multi-line form field sharing TextInput's RadiusSM corners,
// borderless tonal surface, FontBody typography, and focused outer halo.
func TextArea(c *ui.Context, value *string, opts TextAreaOptions) ui.Element {
	if opts.ID != "" {
		c.Key(opts.ID)
	}
	glassMode := theme.GlassShellEnabled()
	in := ui.TextAreaBase(c, value).OnTextKey(TakeHostChord)
	if opts.Disabled && glassMode {
		in.Disabled(true)
	}
	StyleTextArea(in, opts.Height)
	if opts.Placeholder != "" {
		in.Placeholder(opts.Placeholder)
	}
	if opts.Label != "" {
		in.Label(opts.Label)
	}
	if opts.Disabled {
		in.Disabled(true).DimDisabled(false).Opacity(theme.DisabledOpacity)
	}
	InputEditMenu(in)
	if opts.AutoFocus {
		in.AutoFocus()
	}
	AutoHideScrollbars(c, in)
	if opts.ID != "" {
		Probe(in, opts.ID)
	}
	return in
}

// StyleTextArea applies the standard multi-line input frame and focus halo to
// a TextAreaBase/TextArea element. Pass height > 0 to fix the box height.
func StyleTextArea(in ui.Element, height float32) ui.Element {
	pal := theme.Ocean()
	in.Padding(theme.InputMultiLinePadY, theme.InputPadX).Radius(theme.RadiusSM).
		FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
		TextColor(pal.Text).CaretColor(pal.Accent).PlaceholderColor(pal.Placeholder).
		FocusRing(false)
	if height > 0 {
		in.Height(height)
	}
	return StyleInputFrame(in, in, theme.RadiusListG)
}
