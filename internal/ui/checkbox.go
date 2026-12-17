package ui

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"block/internal/icons"
	"block/internal/theme"
)

// Checkbox renders an Ocean Paper check box with its label: a 16px box that
// fills with the accent and draws its tick when checked. It reports whether
// the value changed this frame.
func Checkbox(c *ui.Context, id, label string, value *bool, disabled bool) bool {
	pal := theme.Ocean()
	prev := *value
	if id != "" {
		c.Key(id)
	}
	cursor := ui.CursorPointer
	if disabled {
		cursor = ui.CursorDefault
	}
	row := ui.CheckboxBase(c, value).Row().AlignItems(ui.Center).Gap(theme.Space8).MinWidth(0).
		Cursor(cursor).Disabled(disabled).DimDisabled(false).Label(label)
	hovered := row.Hovered() && !disabled
	pressed := row.Pressed() && !disabled
	glassMode := theme.GlassShellEnabled()
	if glassMode {
		glassControlFocus(row, pal, ui.Transparent)
	}
	if disabled {
		row.Opacity(theme.DisabledOpacity)
	}
	row.Children(func() {
		CheckboxMark(c, *value, hovered, pressed, false)
		ui.Text(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.Text).SingleLine().MinWidth(0)
	})
	if id != "" {
		Probe(row, id)
	}
	if *value != prev {
		trackToggle(id, *value)
	}
	return *value != prev
}

// CheckboxMark draws just the 16px check box (or, with radio, a round dot
// indicator) for rows that are themselves the click target, such as option
// lists where the whole row toggles. Checkbox uses it for its own box.
func CheckboxMark(c *ui.Context, checked, hovered, pressed, radio bool) ui.Element {
	pal := theme.Ocean()
	glassMode := theme.GlassShellEnabled()
	bg, bd := pal.Card, pal.BtnBorder
	switch {
	case checked && pressed:
		bg, bd = pal.AccentPressed, pal.AccentPressed
	case checked && hovered:
		bg, bd = pal.AccentHover, pal.AccentHover
	case checked:
		bg, bd = pal.Accent, pal.Accent
	case hovered:
		bd = pal.BtnBorder.Mix(pal.Text, 0.25)
	}
	box := ui.Box(c).Size(theme.CheckboxSize, theme.CheckboxSize).Shrink(0).Radius(theme.RadiusXS).Center()
	if radio {
		box.Radius(theme.RadiusPill)
	}
	tickColor := pal.AccentText
	if glassMode {
		g := pal.Glass(false)
		if checked {
			bg = bg.Alpha(0.92)
			tickColor = pal.GlassTextColor(tickColor, bg)
		} else {
			bg = glassControlBackground(g, hovered, pressed, false)
			bd = g.ControlBorder
			if hovered || pressed {
				bd = pal.BtnBorder.Mix(pal.Text, 0.20)
			}
		}
		applyGlassControlColors(box, pal, c.Preferences(), bg, bd)
	} else {
		AnimateSurfaceColors(box, bg, bd, true)
	}
	TactileButton(box, hovered, pressed, false)
	box.Children(func() {
		target := float32(0)
		if checked {
			target = 1
		}
		p := SpringTo(box, "cbTick", target)
		if p <= 0.02 {
			return
		}
		var mark ui.Element
		if radio {
			mark = ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(tickColor)
		} else {
			mark = icons.Draw(c, icons.Check, theme.IconMicro, pal.MinimalIconColors(tickColor))
		}
		mark.Opacity(min(p, 1)).Scale(0.6+0.4*p, 0.6+0.4*p)
	})
	return box
}

// TodoBoxOptions describes the state of a TodoBox.
type TodoBoxOptions struct {
	Checked bool
	Hovered bool
	Pressed bool
	// ReadOnly keeps an interactive box still under the pointer.
	ReadOnly bool
	// Static draws the box without springs, for previews.
	Static bool
	// Scale follows the editor zoom; 0 means 1.
	Scale float32
	// Overlay adds extra children, such as probe layers.
	Overlay func()
}

// TodoBox styles el as the task-list box shared by note body, mind map outline
// and every Markdown preview: 16px, RadiusSM, quiet ring and an accent tick.
// The caller owns the key, margins and clicks. Settings and dialogs use Checkbox.
func TodoBox(c *ui.Context, el ui.Element, opts TodoBoxOptions) ui.Element {
	pal := theme.Ocean()
	scale := opts.Scale
	if scale <= 0 {
		scale = 1
	}
	size := theme.CheckboxSize * scale
	hovered, pressed := opts.Hovered && !opts.ReadOnly, opts.Pressed && !opts.ReadOnly
	el.Size(size, size).Shrink(0).Center().Radius(theme.RadiusSM * scale)

	bg, bd := pal.TodoBG, pal.TodoRing
	if opts.Checked || hovered {
		bd = pal.TodoRingHover
	}
	if opts.Checked && hovered {
		bg = pal.Selected
	}
	tick := float32(0)
	if opts.Checked {
		tick = 1
	}
	if opts.Static {
		el.Background(bg).Border(1, bd)
	} else {
		AnimateSurfaceColors(el, bg, bd, true)
		TactileButton(el, hovered, pressed, opts.ReadOnly)
		tick = el.AnimateTo("todoChk", tick, SpringTactile)
	}
	el.Children(func() {
		if opts.Overlay != nil {
			opts.Overlay()
		}
		if tick <= 0.01 {
			return
		}
		mark := ui.Box(c).Center().Opacity(min(tick, 1))
		if s := 0.55 + 0.45*tick; math.Abs(float64(s-1)) > 0.001 {
			mark.Scale(s, s)
		}
		mark.Children(func() {
			colors := pal.MinimalIconColors(pal.Accent)
			if opts.Static {
				icons.Draw(c, icons.Check, theme.IconMicro*scale, colors)
				return
			}
			icons.DrawAnimated(c, icons.Check, theme.IconMicro*scale, colors, hovered || pressed || opts.Checked)
		})
	})
	return el
}

// ProgressBar renders a determinate progress track of the given height.
// percent is 0–100; the fill eases toward it so chunked updates read as one
// continuous movement. Failed draws the fill in the danger color.
func ProgressBar(c *ui.Context, id string, percent, height float32, failed bool) ui.Element {
	pal := theme.Ocean()
	fill := pal.Accent
	if failed {
		fill = pal.Danger
	}
	return ProgressBarWithColor(c, id, percent, height, fill)
}

// ProgressBarWithColor renders a determinate progress track with an explicit
// semantic fill color.
func ProgressBarWithColor(c *ui.Context, id string, percent, height float32, fill ui.Color) ui.Element {
	pal := theme.Ocean()
	percent = max(0, min(percent, 100))
	radius := theme.RadiusPill
	if height <= 2 {
		radius = 0
	}
	trackBG, fill := progressTrackColors(c, pal, fill)
	track := ui.Box(c.Key(id)).FillWidth().Height(height).Shrink(0).Radius(radius).
		Background(trackBG).Clip().Role(ui.RoleProgress)
	shown := SpringTo(track, "pbPct", percent)
	track.Children(func() {
		ui.Box(c).WidthPercent(max(0, min(shown, 100))).Height(height).Radius(radius).Background(fill).Opacity(1)
	})
	return track
}

const indeterminateBarCycle = 1400 * time.Millisecond

// ProgressBarIndeterminate renders a smooth sweeping track for active stages
// whose item count is not yet known (e.g. connecting or scanning remote state).
func ProgressBarIndeterminate(c *ui.Context, id string, height float32, fill ui.Color) ui.Element {
	pal := theme.Ocean()
	radius := theme.RadiusPill
	if height <= 2 {
		radius = 0
	}
	trackBG, fill := progressTrackColors(c, pal, fill)
	reduceMotion := theme.GlassShellEnabled() && c.Preferences().ReduceMotion
	return ui.Box(c.Key(id)).FillWidth().Height(height).Shrink(0).Radius(radius).
		Background(trackBG).Clip().Role(ui.RoleProgress).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		segW := r.W * 0.34
		t := float32(0.35)
		if !testing.Testing() && !reduceMotion {
			ms := indeterminateBarCycle.Milliseconds()
			raw := float32(p.Now().UnixMilli()%ms) / float32(ms)
			// Ease in-out sweep across the full width.
			t = 0.5 - 0.5*float32(math.Cos(float64(raw)*math.Pi))
			p.AnimationFrameRate(60)
		}
		x := r.X - segW + (r.W+segW)*t
		x0 := max(x, r.X)
		x1 := min(x+segW, r.X+r.W)
		if x1 <= x0 {
			return
		}
		barR := ui.Rect{X: x0, Y: r.Y, W: x1 - x0, H: r.H}
		rad := min(radius, min(barR.W, r.H)*0.5)
		p.Fill(barR, fill, rad)
	})
}

func progressTrackColors(c *ui.Context, pal theme.Palette, fill ui.Color) (ui.Color, ui.Color) {
	if !theme.GlassShellEnabled() {
		return pal.Hairline, fill
	}
	track := pal.Glass(false).SegmentTrackBG
	if theme.GlassUsesOpaqueSurface(c.Preferences()) {
		track = track.Over(pal.Card)
		fill = pal.GlassTextColor(fill, track)
	}
	return track, fill
}
