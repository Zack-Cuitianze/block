package ui

import (
	"math"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type sidebarClock struct {
	last    time.Time
	seconds float64
}

func (clock *sidebarClock) tick(now time.Time, paused bool) float64 {
	if dt := now.Sub(clock.last); !paused && dt > 0 && dt < time.Second {
		clock.seconds += dt.Seconds()
	}
	clock.last = now
	return clock.seconds
}

// Keep artwork out of the tree. Only the faded background extends under the footer.
func SidebarScene(c *ui.Context, scene theme.SidebarArt, deco model.BrandDeco, footerH float32, rows int, paused bool) bool {
	_, winH := c.Size()
	available := winH - float32(rows)*theme.TreeRowPitch - footerH - theme.GlassTopOverlayClear - theme.Space24
	return SidebarSceneWithSpace(c, scene, deco, footerH, max(44, available), paused)
}

// SidebarSceneWithSpace hides the artwork when the navigation needs the space.
func SidebarSceneWithSpace(c *ui.Context, scene theme.SidebarArt, deco model.BrandDeco, footerH, available float32, paused bool) bool {
	if available < 44 || scene.Scene == "" || deco.Mode == model.BrandDecoOff {
		return false
	}
	_, winH := c.Size()
	sky := clampF(available, 44, clampF(winH*0.12, 44, 84))
	pal := theme.Ocean()
	paused = paused || !c.WindowActive() || c.Preferences().ReduceMotion
	calm := ResolveBrandMotion(deco).Density == BrandDensityCalm
	strip := ui.Box(c.Key("skin-sidebar-art")).FillWidth().Height(sky).Shrink(0).Clip().IgnoreInput(true)
	clock := ui.Local(strip, sidebarClock{}, func() sidebarClock { return sidebarClock{} })
	if scene.Scene == "image" {
		img := scene.Light
		if pal.Dark {
			img = scene.Dark
		}
		var offset, bleed float32
		if scene.Drift {
			t := clock.tick(c.Now(), paused)
			if !paused {
				strip.Draw(func(p *ui.Painter, _ ui.Rect) { p.AnimationFrameRate(brandSceneMinimalFrameRate) })
			}
			bleed = theme.Space4
			if calm {
				bleed = theme.Space8
			}
			offset = bleed * float32(math.Sin(t*0.35))
		}
		strip.Children(func() {
			ui.Image(c, img).Absolute().Left(-bleed).Right(-bleed).Top(0).Bottom(0).Translate(offset, 0).Fit(ui.Cover).IgnoreInput(true)
		})
		return true
	}
	art := ui.Box(c.Key("skin-sidebar-layers")).Absolute().Bottom(0).Left(0).Right(0).Height(footerH + sky).IgnoreInput(true).Clip().ZIndex(-1)
	art.Draw(func(p *ui.Painter, r ui.Rect) {
		h := r.H - footerH
		if r.W <= 0 || h <= 0 {
			return
		}
		t := clock.tick(p.Now(), paused)
		moving := false
		for i := range scene.Layers {
			l := &scene.Layers[i]
			col := l.Light
			if pal.Dark {
				col = l.Dark
			}
			if col.A == 0 || l.CalmOnly && !calm || l.Part == "mascot" && deco.HideCat || l.Part == "orb" && deco.HideOrb {
				continue
			}
			var phase float32
			if l.Period > 0 && (!l.CalmMotion || calm) {
				moving = true
				phase = float32(.5 - .5*math.Cos((t+l.Delay)*2*math.Pi/l.Period))
			}
			drawSceneLayer(p, r, h, l, col.Alpha(lerp(l.Opacity, l.EndOpacity, phase)), phase)
		}
		if moving && !paused {
			fps := float32(brandSceneMinimalFrameRate)
			if calm {
				fps = brandSceneFrameRate
			}
			p.AnimationFrameRate(fps)
		}
		p.FillGradient(ui.Rect{X: r.X, Y: r.Y + h*.86, W: r.W, H: r.H - h*.86}, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: pal.Sidebar.Alpha(0), At: 0}, {Color: pal.Sidebar.Alpha(.64), At: .43}, {Color: pal.Sidebar.Alpha(.83), At: 1}}}, 0)
	})
	return true
}

// Local paths retain their aspect ratio. Stretched tracks use the full 240×60 view box.
func drawSceneLayer(p *ui.Painter, r ui.Rect, h float32, l *theme.SceneLayer, col ui.Color, phase float32) {
	x, y := r.X+l.X*r.W, r.Y+l.Y*h
	scale := min(h/60, 1.08)
	sx, sy := scale, scale
	if l.Stretch {
		sx, sy = r.W/240, h/60
	}
	var shape ui.Path
	switch l.Kind {
	case "wash":
		p.FillGradient(r, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: col.Alpha(0), At: 0}, {Color: col, At: h * .65 / r.H}, {Color: col.Alpha(0), At: 1}}}, 0)
		return
	case "glow":
		rad := l.Radius * scale
		p.FillRadialGradient(ui.Rect{X: x - rad, Y: y - rad, W: 2 * rad, H: 2 * rad}, ui.RadialGradient{Radius: rad, Stops: []ui.GradientStop{{Color: col, At: 0}, {Color: col.Alpha(0), At: 1}}}, rad)
		return
	case "disc":
		shape.Circle(x, y, l.Radius*scale)
	default:
		i := 0
		point := func() (float32, float32) {
			a, b := l.Points[i], l.Points[i+1]
			if len(l.To) > 0 {
				a, b = lerp(a, l.To[i], phase), lerp(b, l.To[i+1], phase)
			}
			i += 2
			return x + a*sx, y + b*sy
		}
		for _, op := range l.Path {
			switch op {
			case 'M':
				shape.MoveTo(point())
			case 'L':
				shape.LineTo(point())
			case 'Q':
				a, b := point()
				c, d := point()
				shape.QuadTo(a, b, c, d)
			case 'C':
				a, b := point()
				c, d := point()
				e, f := point()
				shape.CubeTo(a, b, c, d, e, f)
			case 'Z':
				shape.Close()
			}
		}
	}
	if l.Stroke > 0 {
		shape.Cap(ui.RoundCap)
		p.StrokePath(&shape, l.Stroke*scale, col)
	} else {
		p.FillPath(&shape, col)
	}
}
