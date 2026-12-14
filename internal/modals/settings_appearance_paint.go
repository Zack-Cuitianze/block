package modals

import (
	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Draw the same note at either side of the split so its lines stay continuous.
func paintMode(p *ui.Painter, r ui.Rect, mode model.ThemeMode, pair [2]theme.Palette) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	draw := func(s theme.Palette) {
		box := func(x, y, w, h float32, col ui.Color, radius float32) {
			p.Fill(ui.Rect{X: r.X + x*r.W, Y: r.Y + y*r.H, W: w * r.W, H: h * r.H}, col, radius)
		}
		p.Fill(r, s.Paper, 0)
		box(0, 0, .26, 1, s.Sidebar, 0)
		p.Line(r.X+r.W*.26, r.Y, r.X+r.W*.26, r.Y+r.H, 1, s.Hairline)
		for i := range 3 {
			box(.05+float32(i)*.044, .085, .022, .033, s.TextSecondary.Alpha(.38), theme.RadiusXS)
		}
		box(.045, .255, .13, .04, s.TextSecondary.Alpha(.28), theme.RadiusXS)
		box(.025, .365, .21, .12, s.Selected, theme.RadiusXS)
		box(.048, .406, .127, .035, s.Accent, theme.RadiusXS)
		box(.045, .558, .165, .04, s.TextSecondary.Alpha(.25), theme.RadiusXS)
		box(.045, .674, .118, .04, s.TextSecondary.Alpha(.25), theme.RadiusXS)
		box(.34, .093, .19, .03, s.TextSecondary.Alpha(.25), theme.RadiusXS)
		for i := range 3 {
			box(.845+float32(i)*.031, .093, .014, .022, s.TextSecondary.Alpha(.45), theme.RadiusXS)
		}
		box(.34, .284, .33, .068, s.Text.Alpha(.62), theme.RadiusXS)
		for i, w := range []float32{.54, .47, .32} {
			box(.34, .45+float32(i)*.103, w, .039, s.TextSecondary.Alpha(.31), theme.RadiusXS)
		}
		box(.682, .639, .011, .079, s.Accent, theme.RadiusXS)
	}
	p.Clip(r, theme.RadiusMD, func() {
		switch mode {
		case model.ThemeLight:
			draw(pair[0])
		case model.ThemeDark:
			draw(pair[1])
		default:
			draw(pair[0])
			half := r
			half.W /= 2
			half.X += half.W
			p.Clip(half, 0, func() { draw(pair[1]) })
		}
	})
	p.Stroke(r, theme.Ocean().Hairline, theme.RadiusMD, theme.GlassBorderWidth)
}

func paintSwatch(p *ui.Painter, r ui.Rect, s theme.SkinSwatch, pal theme.Palette, active, hover, dark bool) {
	x, y := r.X+r.W/2, r.Y+r.H/2
	circle := func(x, y, r float32) ui.Rect { return ui.Rect{X: x - r, Y: y - r, W: 2 * r, H: 2 * r} }
	radius := min(r.W, r.H)/2 - theme.Space8
	if radius <= 0 {
		return
	}
	if active || hover {
		col := pal.Accent
		if !active {
			col = col.Alpha(.42)
		}
		p.Stroke(circle(x, y, radius+theme.Space6), col, radius+theme.Space6, theme.Space2)
	}
	p.Fill(circle(x, y, radius+theme.Space2), pal.Paper, radius+theme.Space2)
	disc := circle(x, y, radius)
	p.FillGradient(disc, ui.LinearGradient{Angle: 148, Stops: []ui.GradientStop{
		{At: 0, Color: s.Top}, {At: .44, Color: s.Body},
		{At: .78, Color: s.Depth}, {At: 1, Color: s.Light},
	}}, radius)
	if s.Glass {
		white := theme.OceanLight.Paper
		// Curved window reflection and a narrow refracted rim. Keep both
		// inside the sample so the selection ring stays independent.
		p.Clip(disc, radius, func() {
			rad := radius * 1.52
			p.FillRadialGradient(circle(x-radius*.52, y-radius*1.43, rad), ui.RadialGradient{
				Radius: rad, Stops: []ui.GradientStop{
					{At: 0, Color: white.Alpha(.06)}, {At: .68, Color: white.Alpha(.14)},
					{At: .96, Color: white.Alpha(.42)}, {At: 1, Color: white.Alpha(0)},
				},
			}, rad)
			p.FillRadialGradient(disc, ui.RadialGradient{Radius: radius, Stops: []ui.GradientStop{
				{At: 0, Color: s.Light.Alpha(0)}, {At: .69, Color: s.Light.Alpha(0)},
				{At: .89, Color: s.Light.Alpha(.56)}, {At: .96, Color: white.Alpha(.85)},
				{At: 1, Color: s.Depth.Alpha(.7)},
			}}, radius)
		})
	}
	p.Stroke(disc, pal.Hairline, radius, theme.GlassBorderWidth)
	if !active {
		return
	}
	x += radius * .78
	y += radius * .78
	badge := circle(x, y, theme.Space10)
	p.Fill(badge, pal.Paper, theme.Space10)
	p.Stroke(badge, pal.Hairline, theme.Space10, 1)
	if dark {
		p.Fill(circle(x, y, theme.Space6), pal.Text, theme.Space6)
		p.Fill(circle(x+2, y-2, 5), pal.Paper, 5)
		return
	}
	p.Stroke(circle(x, y, 3), pal.Text, 3, 1)
	for _, dir := range [][2]float32{{0, 1}, {1, 0}, {.707, .707}, {-.707, .707}} {
		for _, sign := range []float32{-1, 1} {
			dx, dy := dir[0]*sign, dir[1]*sign
			p.Line(x+5*dx, y+5*dy, x+7*dx, y+7*dy, 1, pal.Text)
		}
	}
}
