package mindmap

import (
	"strconv"

	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (look mapLook) key() string { return strconv.Itoa(int(look)) }
func (look mapLook) name() string {
	return [...]string{theme.Tr("彩虹", "Rainbow"), theme.Tr("经典商务", "Business"), theme.Tr("极简", "Minimal"), theme.Tr("莫兰迪", "Morandi"), theme.Tr("胶囊", "Capsule"), theme.Tr("直角", "Angular")}[look]
}

func appearanceCard(c *ui.Context, key, label string, a appearance, active bool) ui.Element {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(key)).Fill().Radius(bui.MenuPx(theme.RadiusLG)).Cursor(ui.CursorPointer).Label(label).KeepFocus()
	switch {
	case active:
		btn.Background(pal.Paper.Mix(pal.Accent, .09)).Border(bui.MenuPx(1.5), pal.Accent)
	case btn.Hovered():
		btn.Background(pal.Selected)
	default:
		btn.Background(pal.CodeBG)
	}
	footer := bui.MenuPx(theme.HeightCompact + theme.Space8)
	size := bui.MenuPx(theme.FontBody)
	btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
		bui.RecordBounds(key, r)
		drawSample(p, ui.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H - footer}, a, pal)
		span := ui.Span{Text: label, Size: size, Weight: theme.WeightTitle, Color: pal.Text}
		w, h := p.MeasureText(0, span)
		p.RichText(r.X+(r.W-w)/2, r.Y+r.H-(footer+h)/2, 0, span)
		if active {
			x, y := r.X+r.W-size, r.Y+size
			p.StrokePolyline([][2]float32{{x - size*.39, y}, {x - size*.1, y + size*.25}, {x + size*.39, y - size*.28}}, size*.12, pal.Accent)
		}
	})
	return btn
}

func drawSample(p *ui.Painter, r ui.Rect, a appearance, pal theme.Palette) {
	look := a.look
	z := min(r.W/140, r.H/72)
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	box := func(x, y, w, h float32, depth, branch int) {
		n := Node{Depth: depth, Branch: branch}
		col := look.color(&n, pal)
		rect := ui.Rect{X: x - w*z/2, Y: y - h*z/2, W: w * z, H: h * z}
		style := look.preset(&n)
		switch {
		case style == plainPreset || style == 0 && depth >= 2:
			p.Line(rect.X, y, rect.X+rect.W, y, 2.4*z, pal.TextSecondary)
			return
		case style == 0 && depth == 0:
			p.Fill(rect, pal.Text, rect.H/2)
		case style == 0:
			p.Fill(rect, pal.Paper.Mix(col, .15), 3*z)
			p.Stroke(rect, col, 3*z, z)
		default:
			paintPreset(p, rect, style, col, pal, z*.45)
		}
		ink := pal.Text
		if look.dark(&n) {
			ink = pal.Paper
		}
		p.Line(x-w*z*.27, y, x+w*z*.27, y, 1.4*z, ink)
	}

	ink := pal.TextSecondary.Mix(pal.Paper, .2)
	line := func(x, y, u, v float32, col ui.Color) {
		p.Line(cx+x*z, cy+y*z, cx+u*z, cy+v*z, max(1, look.weight(1.3*z)), col)
	}
	branch := func(i int) ui.Color { return look.color(&Node{Depth: 1, Branch: i}, pal) }
	switch a.layout {
	case LayoutTimeline:
		line(-42, 0, 60, 0, ink)
		p.StrokePolyline([][2]float32{{cx + 56*z, cy - 3*z}, {cx + 60*z, cy}, {cx + 56*z, cy + 3*z}}, 1.3*z, ink)
		for i := 0; i < 4; i++ {
			x, dy := -31+float32(i)*25, float32(-1)
			if i%2 == 1 {
				dy = 1
			}
			col := branch(i)
			line(x, 0, x, dy*11, col)
			p.Fill(ui.Rect{X: cx + (x-2.5)*z, Y: cy - 2.5*z, W: 5 * z, H: 5 * z}, col, 2.5*z)
			box(cx+x*z, cy+dy*16*z, 18, 10, 1, i)
			box(cx+x*z, cy+dy*26*z, 13, 5, 2, i)
		}
		box(cx-53*z, cy, 23, 13, 0, 0)
	case LayoutOrg:
		line(0, -14, 0, -6, ink)
		line(-42, -6, 42, -6, ink)
		for i := 0; i < 3; i++ {
			x := float32(i-1) * 42
			line(x, -6, x, 2, branch(i))
			line(x, 12, x, 22, branch(i))
			box(cx+x*z, cy+7*z, 23, 10, 1, i)
			box(cx+x*z, cy+24*z, 16, 6, 2, i)
		}
		box(cx, cy-20*z, 26, 13, 0, 0)
	default:
		count := 4
		dir := float32(1)
		root := cx
		if a.layout != LayoutBoth {
			count = 3
			if a.layout == LayoutLeft {
				dir = -1
			}
			root -= dir * 49 * z
		}
		for i := 0; i < count; i++ {
			x, y, leaf := root+dir*47*z, cy+float32(i-1)*19*z, cx+dir*51*z
			if a.layout == LayoutBoth {
				if i >= 2 {
					dir = -1
				}
				x, y, leaf = cx+dir*32*z, cy+float32(2*(i%2)-1)*14*z, cx+dir*56*z
			}
			col := branch(i)
			drawBranch(p, root+dir*11*z, cy, x-dir*9*z, y, z*.18, true, 1, 1.6*z, col, false, r.Y, r.Y+r.H, look, 0)
			for _, side := range []float32{-1, 1} {
				ey := y + side*5*z
				drawBranch(p, x+dir*9*z, y, leaf-dir*5*z, ey, z*.22, false, 1, 1.3*z, col, false, r.Y, r.Y+r.H, look, 0)
				box(leaf, ey, 10, 6, 2, i)
			}
			box(x, y, 18, 10, 1, i)
		}
		box(root, cy, 22, 13, 0, 0)
	}
}
