package ui

import (
	"fmt"
	"math"
	"testing"
	"time"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	updateSheenCycleMs   = 560
	updateFastAnimMs     = 120
	updateDoneHoldMs     = 340
	updateOptimisticTauS = 0.68
)

var updateProgressAnim = ui.Animation{
	Duration: updateFastAnimMs * time.Millisecond,
	Ease:     ui.CubicBezier(0.16, 1, 0.3, 1),
}

// UpdateActionOptions configures the refined App Store update button and its
// high-velocity progress-bar animation.
type UpdateActionOptions struct {
	ID                 string
	Label              string
	BusyLabel          string // optional prefix while updating (e.g. "更新中"); empty shows percentage only
	DoneLabel          string // optional completion label (e.g. "已更新"); empty shows checkmark only
	AccessibilityLabel string
	Disabled           bool
	Updating           bool
	Done               bool
	Progress           float32   // real backend progress in [0, 1]
	StartedAt          time.Time // when updating began (drives fast-start optimistic floor)
	Height             float32
	MinWidth           float32
	PaddingX           float32
	Radius             float32
	CompactText        bool
	InCapsule          bool

	// Optional surface override (used by themed Hero showcase cards).
	CustomBG        ui.Color
	CustomHoverBG   ui.Color
	CustomPressedBG ui.Color
	CustomFG        ui.Color
}

// UpdateDoneHoldDuration is the brief celebratory sweep window shown after a
// plugin finishes updating so fast updates still complete their 100% fill.
const UpdateDoneHoldDuration = updateDoneHoldMs * time.Millisecond

// UpdateActionButton renders a crisp solid-accent update button with a custom
// upward-upgrade disc glyph at rest, morphing in-place into a fast-feeling
// kinetic progress bar while updating and flashing a clean checkmark on finish.
func UpdateActionButton(c *ui.Context, opts UpdateActionOptions) ui.Element {
	pal := theme.Ocean()
	opts.InCapsule = opts.InCapsule && theme.GlassShellEnabled()
	if opts.InCapsule && !opts.Updating && !opts.Done {
		arrow := icons.ArrowUp
		return ActionButtonWithOptions(c, ActionButtonOptions{
			ID: opts.ID, Label: opts.Label, AccessibilityLabel: opts.AccessibilityLabel,
			Style: ButtonPrimary, Leading: &arrow, InCapsule: true, Disabled: opts.Disabled,
			Height: opts.Height, MinWidth: opts.MinWidth, PaddingX: opts.PaddingX,
			Radius: theme.RadiusPill, CompactText: opts.CompactText,
		})
	}
	uc := pal.UpdateActionColors()
	if opts.CustomBG.A > 0 {
		uc.BG = opts.CustomBG
		uc.HoverBG = opts.CustomHoverBG
		uc.PressedBG = opts.CustomPressedBG
		uc.FG = opts.CustomFG
		uc.BadgeDisc = opts.CustomFG.Alpha(0.22)
		uc.RailFill = opts.CustomBG
		uc.TrackBG = opts.CustomBG.Alpha(0.14)
		uc.TrackBorder = opts.CustomBG.Alpha(0.36)
		uc.FillStart = opts.CustomBG.Alpha(0.24)
		uc.FillEnd = opts.CustomBG.Alpha(0.44)
		uc.ProgressText = opts.CustomBG
	}

	if opts.ID != "" {
		c.Key(opts.ID)
	}
	activeProgress := opts.Updating || opts.Done
	isDisabled := opts.Disabled || activeProgress
	cursor := ui.CursorPointer
	if isDisabled {
		cursor = ui.CursorDefault
	}

	h := opts.Height
	if h <= 0 {
		h = theme.HeightControl
	}
	padX := opts.PaddingX
	if padX <= 0 {
		if opts.CompactText || h <= theme.HeightCompact {
			padX = theme.Space8
		} else {
			padX = theme.Space12
		}
	}
	radius := opts.Radius
	if radius <= 0 {
		if opts.CompactText || h <= theme.HeightCompact {
			radius = theme.RadiusSM
		} else if theme.GlassShellEnabled() {
			radius = theme.RadiusPill
		} else {
			radius = theme.RadiusMD
		}
	}
	gap := theme.Space6
	if opts.CompactText || h <= theme.HeightCompact {
		gap = theme.Space4
	}
	fontSize, lineHeight := theme.FontBody, theme.LineBody
	checkSize := theme.IconInline
	if opts.CompactText || h <= theme.HeightCompact {
		fontSize, lineHeight = theme.FontSmall, theme.LineSmall
		checkSize = theme.IconMicro
	}

	a11yLabel := opts.AccessibilityLabel
	if a11yLabel == "" {
		a11yLabel = opts.Label
	}

	btn := ui.ButtonBase(c).Height(h).PaddingX(padX).Gap(gap).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Radius(radius).Cursor(cursor).Disabled(isDisabled).DimDisabled(false).
		Label(a11yLabel)
	if opts.MinWidth > 0 {
		btn.MinWidth(opts.MinWidth)
	}
	hovered := !isDisabled && btn.Hovered()
	pressed := !isDisabled && btn.Pressed()

	if activeProgress {
		renderUpdateProgressSurface(c, btn, pal, uc, opts, radius, fontSize, lineHeight, checkSize)
	} else {
		renderUpdateIdleSurface(c, btn, pal, uc, opts, radius, hovered, pressed, fontSize, lineHeight)
	}

	if opts.ID != "" {
		Probe(btn, opts.ID)
	}
	return btn
}

func renderUpdateIdleSurface(
	c *ui.Context,
	btn ui.Element,
	pal theme.Palette,
	uc theme.UpdateActionPalette,
	opts UpdateActionOptions,
	radius float32,
	hovered, pressed bool,
	fontSize, lineHeight float32,
) {
	bg := uc.BG
	if pressed {
		bg = uc.PressedBG
	} else if hovered {
		bg = uc.HoverBG
	}
	fg := uc.FG
	if theme.GlassShellEnabled() {
		bg = bg.Alpha(0.96)
		applyGlassControlColors(btn, pal, c.Preferences(), bg, ui.Transparent)
		glassControlFocus(btn, pal, bg)
	} else {
		AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	TactileButton(btn, hovered, pressed, opts.Disabled)
	if opts.Disabled {
		btn.Opacity(theme.DisabledOpacity)
	}

	var lift float32
	if !testing.Testing() && !c.Preferences().ReduceMotion {
		targetLift := float32(0)
		if hovered && !pressed {
			targetLift = 1.25
		}
		lift = btn.AnimateTo("upGlyphLift", targetLift, SpringTactile)
	}

	glyphSize := theme.StoreUpdateGlyphSize
	discCol := fg.Alpha(0.22)
	btn.Children(func() {
		ui.Row(c.Key("update-idle-content")).Gap(theme.Space6).AlignItems(ui.Center).Justify(ui.Center).
			Transition(PanelContentSwapTransition()).Children(func() {
			drawUpdateGlyph(c, glyphSize, discCol, fg, lift)
			ui.Text(c, opts.Label).
				FontSize(fontSize).FixedLineHeight(lineHeight).
				FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
		})
	})
}

func renderUpdateProgressSurface(
	c *ui.Context,
	btn ui.Element,
	pal theme.Palette,
	uc theme.UpdateActionPalette,
	opts UpdateActionOptions,
	radius float32,
	fontSize, lineHeight, checkSize float32,
) {
	now := c.Now()
	target := computeFastUpdateTarget(opts.Progress, opts.StartedAt, now, opts.Done)
	shown := target
	if !testing.Testing() {
		shown = btn.AnimateTo("upProg", target, updateProgressAnim)
	}
	shown = min(max(shown, 0.06), 1)
	if opts.Updating && !opts.Done && !testing.Testing() && shown < 0.99 {
		c.After(updateFastAnimMs * time.Millisecond)
	}
	pct := int(math.Round(float64(shown * 100)))
	if opts.Done {
		pct = 100
	} else if pct >= 100 {
		pct = 99
	} else if pct < 1 {
		pct = 1
	}

	trackBG := uc.TrackBG
	borderCol := uc.TrackBorder
	textCol := uc.ProgressText
	fillStart := uc.FillStart
	fillEnd := uc.FillEnd
	railFill := uc.RailFill
	railTip := uc.RailTip
	sheen := uc.Sheen
	if opts.Done {
		trackBG = uc.DoneTrackBG
		borderCol = uc.DoneBorder
		textCol = uc.DoneBG
		fillStart = uc.DoneBG.Alpha(0.16)
		fillEnd = uc.DoneBG.Alpha(0.28)
		railFill = uc.DoneBG
	}
	if theme.GlassShellEnabled() && !pal.Dark {
		textCol = pal.GlassTextColor(textCol, fillEnd.Over(trackBG))
	}
	if opts.Done {
		btn.Role(ui.RoleStatus)
	} else {
		btn.Role(ui.RoleProgress)
	}
	if opts.InCapsule {
		textCol = pal.Text
		if opts.Done {
			textCol = pal.GlassTextColor(pal.Success, ui.Transparent)
		}
	} else {
		btn.Border(1, borderCol).Clip()
		reduceMotion := c.Preferences().ReduceMotion
		isDone := opts.Done
		railH := theme.StoreUpdateRailHeight
		btn.Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 {
				return
			}
			rad := min(radius, r.H*0.5)
			p.Clip(r, rad, func() {
				p.Fill(r, trackBG, 0)
				fillW := r.W * shown
				if fillW > 0 {
					fillRect := ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}
					p.FillGradient(fillRect, ui.LinearGradient{
						Angle: 90,
						From:  fillStart,
						To:    fillEnd,
					}, 0)

					// High-speed kinetic sheen racing left-to-right across the filled bar.
					if !isDone && !reduceMotion && !testing.Testing() {
						raw := float32(p.Now().UnixMilli()%updateSheenCycleMs) / float32(updateSheenCycleMs)
						u := 1 - float32(math.Pow(float64(1-raw), 2.2))
						bandW := max(r.W*0.46, 26)
						half := bandW * 0.5
						center := r.X - half + (fillW+bandW)*u
						p.Clip(fillRect, 0, func() {
							p.FillGradient(ui.Rect{X: center - half, Y: r.Y, W: half, H: r.H}, ui.LinearGradient{
								Angle: 90,
								From:  sheen.Alpha(0),
								To:    sheen,
							}, 0)
							p.FillGradient(ui.Rect{X: center, Y: r.Y, W: half, H: r.H}, ui.LinearGradient{
								Angle: 90,
								From:  sheen,
								To:    sheen.Alpha(0),
							}, 0)
						})
						p.AnimationFrameRate(60)
					}

					// Crisp solid speed rail along the bottom edge with a bright leading tip.
					railRect := ui.Rect{X: r.X, Y: r.Y + r.H - railH, W: fillW, H: railH}
					p.Fill(railRect, railFill, 0)
					if !isDone && fillW > 6 {
						tipW := min(fillW, float32(12))
						p.FillGradient(ui.Rect{X: r.X + fillW - tipW, Y: railRect.Y, W: tipW, H: railH}, ui.LinearGradient{
							Angle: 90,
							From:  railTip.Alpha(0),
							To:    railTip,
						}, 0)
					}
				}
			})
		})

	}
	btn.Children(func() {
		contentKey := "update-prog-content"
		if opts.Done {
			contentKey = "update-done-content"
		}
		ui.Row(c.Key(contentKey)).Gap(theme.Space4).AlignItems(ui.Center).Justify(ui.Center).
			Transition(PanelContentSwapTransition()).Children(func() {
			if opts.Done {
				icons.Draw(c.Key("update-done-icon"), icons.Check, checkSize, pal.MinimalIconColors(textCol))
				if opts.DoneLabel != "" {
					ui.Text(c.Key("update-done-label"), opts.DoneLabel).
						FontSize(fontSize).FixedLineHeight(lineHeight).
						FontWeight(theme.WeightControl).TextColor(textCol).SingleLine()
				}
				return
			}
			if opts.InCapsule {
				UpdateProgressRing(c.Key("update-prog-ring"), checkSize, pct)
			}
			if opts.BusyLabel != "" {
				ui.Text(c.Key("update-busy-label"), opts.BusyLabel).
					FontSize(fontSize).FixedLineHeight(lineHeight).
					FontWeight(theme.WeightControl).TextColor(textCol).SingleLine()
			}
			ui.Text(c.Key("update-prog-pct"), fmt.Sprintf("%d%%", pct)).Font("monospace").
				FontSize(fontSize).FixedLineHeight(lineHeight).
				FontWeight(theme.WeightControl).TextColor(textCol).SingleLine()
		})
	})
}

// UpdateProgressRing keeps progress visible without adding a second toolbar surface.
func UpdateProgressRing(c *ui.Context, size float32, percent int) {
	colors := theme.Ocean().UpdaterColors()
	ui.Box(c).Size(size, size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		const stroke = 1.5
		x, y := r.X+r.W/2, r.Y+r.H/2
		radius := (min(r.W, r.H) - stroke) / 2
		var circle ui.Path
		circle.Circle(x, y, radius)
		p.StrokePath(&circle, stroke, colors.ProgressTrack)
		if percent >= 100 {
			p.StrokePath(&circle, stroke, colors.ProgressFill)
		} else if percent > 0 {
			const circleSegments = 32
			sweep := float64(percent) * 2 * math.Pi / 100
			segments := (percent*circleSegments + 99) / 100
			var arc ui.Path
			arc.MoveTo(x, y-radius).Cap(ui.RoundCap)
			for i := 1; i <= segments; i++ {
				angle := sweep*float64(i)/float64(segments) - math.Pi/2
				arc.LineTo(x+radius*float32(math.Cos(angle)), y+radius*float32(math.Sin(angle)))
			}
			p.StrokePath(&arc, stroke, colors.ProgressFill)
		}
	})
}

func computeFastUpdateTarget(realProgress float32, startedAt, now time.Time, done bool) float32 {
	if done {
		return 1
	}
	if realProgress < 0 {
		realProgress = 0
	} else if realProgress > 0.98 {
		realProgress = 0.98
	}
	if testing.Testing() {
		if realProgress < 0.14 {
			return 0.14
		}
		return realProgress
	}
	elapsed := float64(0)
	if !startedAt.IsZero() {
		elapsed = now.Sub(startedAt).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
	}
	// Fast-start optimistic curve: launches immediately at 14%, surges smoothly
	// through the connection handshake, and asymptotes at 82% so real download
	// progress always takes the lead once bytes stream in.
	optimistic := float32(0.14 + 0.68*(1-math.Exp(-elapsed/updateOptimisticTauS)))
	if realProgress > optimistic {
		return realProgress
	}
	return optimistic
}

func drawUpdateGlyph(c *ui.Context, size float32, discCol, arrowCol ui.Color, lift float32) {
	ui.Box(c).Size(size, size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		s := min(r.W, r.H)
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		var disc ui.Path
		disc.Circle(cx, cy, s*0.5)
		p.FillPath(&disc, discCol)

		// Crisp optical upward arrow inside the frosted disc.
		k := s / 14.0
		dy := lift * k
		stroke := 1.55 * k
		var stem ui.Path
		stem.MoveTo(cx, cy+3.1*k-dy).LineTo(cx, cy-2.4*k-dy).Cap(ui.RoundCap)
		p.StrokePath(&stem, stroke, arrowCol)

		var head ui.Path
		head.MoveTo(cx-2.75*k, cy-0.15*k-dy).
			LineTo(cx, cy-2.9*k-dy).
			LineTo(cx+2.75*k, cy-0.15*k-dy).
			Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(&head, stroke, arrowCol)
	})
}
