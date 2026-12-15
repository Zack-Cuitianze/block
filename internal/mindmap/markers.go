package mindmap

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"math"
	"slices"
)

func darkNode(n *Node) bool  { return n.Depth == 0 && n.Decor.Style == 0 || solidPreset(n.Decor.Style) }
func solidPreset(s int) bool { return s == 2 || s == 4 || s == 5 }
func dashedBox(p *ui.Painter, r ui.Rect, radius, width float32, col ui.Color) {
	x, y, u, v := r.X, r.Y, r.X+r.W, r.Y+r.H
	d := min(radius, r.W/2, r.H/2)
	var path ui.Path
	path.MoveTo(x+d, y).LineTo(u-d, y).QuadTo(u, y, u, y+d).LineTo(u, v-d).QuadTo(u, v, u-d, v).LineTo(x+d, v).QuadTo(x, v, x, v-d).LineTo(x, y+d).QuadTo(x, y, x+d, y).Close().Dash(0, width*3, width*2)
	p.StrokePath(&path, width, col)
}
func presetRadius(r ui.Rect, style int, z float32) float32 {
	switch style {
	case 4, 6:
		return r.H / 2
	case 5, 7:
		return 0
	default:
		return theme.RadiusMD * z
	}
}
func paintPreset(p *ui.Painter, r ui.Rect, style int, col ui.Color, pal theme.Palette, z float32) {
	rad := presetRadius(r, style, z)
	if solidPreset(style) {
		mix := float32(.27)
		if pal.Dark {
			mix = .38
		}
		p.Fill(r, col.Mix(pal.Text, mix), rad)
		return
	}
	bg := pal.Paper
	if style == 1 {
		bg = bg.Mix(col, .16)
	}
	p.Fill(r, bg, rad)
	if style == 3 {
		dashedBox(p, r, rad, max(1, z), col)
	} else {
		p.Stroke(r, col, rad, max(1, z))
	}
}
func paintPie(p *ui.Painter, r ui.Rect, value float32, col ui.Color) {
	radius := r.W / 2
	x, y := r.X+radius, r.Y+radius
	p.Stroke(r, col, radius, max(1, r.W*.11))
	if value <= 0 {
		return
	}
	var path ui.Path
	path.MoveTo(x, y)
	steps := int(math.Ceil(48 * float64(value)))
	for i := 0; i <= steps; i++ {
		a := float64(value) * 2 * math.Pi * float64(i) / float64(steps)
		path.LineTo(x+radius*float32(math.Sin(a)), y-radius*float32(math.Cos(a)))
	}
	p.FillPath(path.Close(), col)
}

type markerShape struct {
	mark
	nodes  []*Node
	bounds Bounds
	label  ui.Rect
	x, y   [4]float32
	dir    float32
	branch int
}

func (st *BlockState) cleanMarks() {
	counts := map[string]int{}
	walkMap(st.Root, func(n *Node) {
		for _, m := range n.Decor.Marks {
			counts[m.ID]++
		}
	})
	walkMap(st.Root, func(n *Node) {
		n.Decor.Marks = slices.DeleteFunc(n.Decor.Marks, func(m mark) bool { return m.Kind == "relation" && counts[m.ID] != 2 })
	})
}
func markerShapes(root *Node) []*markerShape {
	groups := map[string]*markerShape{}
	var order []*markerShape
	walkMap(root, func(n *Node) {
		if len(n.Decor.Marks) == 0 || !isNodeVisibleInTree(n) {
			return
		}
		for _, m := range n.Decor.Marks {
			a := groups[m.ID]
			if a == nil {
				a = &markerShape{mark: m}
				groups[m.ID] = a
				order = append(order, a)
			}
			a.nodes = append(a.nodes, n)
			if m.Kind == "relation" && !m.End && len(a.nodes) == 2 {
				a.nodes[0], a.nodes[1] = n, a.nodes[0]
			}
		}
	})
	out := order[:0]
	for _, a := range order {
		n := a.nodes[0]
		d := float32(n.Dir)
		if d == 0 {
			d = 1
		}
		a.dir = d
		a.branch = n.Branch
		if a.Tone > 0 && a.Tone <= 6 {
			a.branch = a.Tone - 1
		}
		b := Bounds{n.X, n.Y - n.H/2, n.X + n.W, n.Y + n.H/2}
		var expand func(*Node)
		expand = func(q *Node) {
			b.MinX = min(b.MinX, q.X)
			b.MinY = min(b.MinY, q.Y-q.H/2)
			b.MaxX = max(b.MaxX, q.X+q.W)
			b.MaxY = max(b.MaxY, q.Y+q.H/2)
			if !q.Folded {
				for _, ch := range q.Children {
					expand(ch)
				}
			}
		}
		w := max(64, fallbackLineWidth(truncateRunes(a.Text, 28), theme.FontBody)+24)
		switch a.Kind {
		case "relation":
			if len(a.nodes) != 2 {
				continue
			}
			q := a.nodes[1]
			x1, x2, y1, y2 := n.X+n.W/2, q.X+q.W/2, n.Y, q.Y
			if n.Dir == q.Dir && abs32(y1-y2) > 40 {
				x1 += d * (n.W/2 + 5)
				x2 += d * (q.W/2 + 5)
				rail := d * (max(d*x1, d*x2) + 82)
				a.x = [4]float32{x1, rail, rail, x2}
				a.y = [4]float32{y1, y1, y2, y2}
			} else {
				y1 -= n.H/2 + 4
				y2 -= q.H/2 + 4
				rail := min(y1, y2) - 72
				a.x = [4]float32{x1, x1, x2, x2}
				a.y = [4]float32{y1, rail, rail, y2}
			}
			b = Bounds{slices.Min(a.x[:]) - 8, slices.Min(a.y[:]) - 8, slices.Max(a.x[:]) + 8, slices.Max(a.y[:]) + 8}
			if a.Text != "" {
				x, y := a.at(.5)
				a.label = ui.Rect{X: x - w/2, Y: y - 14, W: w, H: 28}
			}
		case "frame", "summary":
			for _, q := range a.nodes {
				expand(q)
			}
			b = Bounds{b.MinX - 10, b.MinY - 10, b.MaxX + 10, b.MaxY + 10}
			if a.Kind == "summary" {
				x := b.MaxX + 42
				if d < 0 {
					x = b.MinX - 42 - w
				}
				a.label = ui.Rect{X: x, Y: (b.MinY+b.MaxY)/2 - 18, W: w, H: 36}
			}
		default:
			continue
		}
		a.bounds = b
		out = append(out, a)
	}
	return out
}
func abs32(x float32) float32 { return max(x, -x) }
func (a *markerShape) at(t float32) (float32, float32) {
	return cubicBezier1D(a.x[0], a.x[1], a.x[2], a.x[3], t), cubicBezier1D(a.y[0], a.y[1], a.y[2], a.y[3], t)
}
func includeMarkers(root *Node, b Bounds) Bounds {
	for _, a := range markerShapes(root) {
		r := a.bounds
		if l := a.label; l.W > 0 {
			r.MinX = min(r.MinX, l.X)
			r.MaxX = max(r.MaxX, l.X+l.W)
			r.MinY = min(r.MinY, l.Y)
			r.MaxY = max(r.MaxY, l.Y+l.H)
		}
		b = Bounds{min(r.MinX, b.MinX), min(r.MinY, b.MinY), max(r.MaxX, b.MaxX), max(r.MaxY, b.MaxY)}
	}
	return b
}
func (st *BlockState) hitMarker(x, y float32) (mark, bool) {
	pad := 6 / max(.1, st.Camera.Scale)
	for _, a := range markerShapes(st.Root) {
		b, l := a.bounds, a.label
		if l.W > 0 && x >= l.X && x <= l.X+l.W && y >= l.Y && y <= l.Y+l.H {
			return a.mark, true
		}
		if a.Kind == "frame" {
			framePad := pad
			if a.Style == 2 {
				framePad = 12 / max(.1, st.Camera.Scale)
			}
			if x >= b.MinX-framePad && x <= b.MaxX+framePad && y >= b.MinY-framePad && y <= b.MaxY+framePad && min(x-b.MinX, b.MaxX-x, y-b.MinY, b.MaxY-y) <= framePad {
				return a.mark, true
			}
		}
		if a.Kind == "relation" {
			u, v := a.at(0)
			for i := 1; i <= 32; i++ {
				xx, yy := a.at(float32(i) / 32)
				if pointSegDist2(x, y, u, v, xx, yy) <= pad*pad {
					return a.mark, true
				}
				u, v = xx, yy
			}
		}
	}
	return mark{}, false
}
func findMarkerShape(root *Node, id string) *markerShape {
	if root == nil || id == "" {
		return nil
	}
	for _, a := range markerShapes(root) {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func (a *markerShape) anchorWorldRect() ui.Rect {
	if a == nil {
		return ui.Rect{}
	}
	if a.label.W > 0 {
		return a.label
	}
	if a.Kind == "relation" {
		mx, my := a.at(0.5)
		return ui.Rect{X: mx - 18, Y: my - 12, W: 36, H: 24}
	}
	return ui.Rect{X: a.bounds.MinX, Y: a.bounds.MinY, W: a.bounds.Width(), H: a.bounds.Height()}
}

func paintRelationPreview(p *ui.Painter, from *Node, sx, sy float32, pal theme.Palette, cam Camera, r ui.Rect) {
	if p == nil || from == nil || cam.Scale <= 0 {
		return
	}
	z := cam.Scale
	fx := r.X + (from.X+from.W*0.5-cam.X)*z
	fy := r.Y + (from.Y-cam.Y)*z
	tx := r.X + sx
	ty := r.Y + sy
	var path ui.Path
	path.Cap(ui.RoundCap).Join(ui.RoundJoin)
	path.MoveTo(fx, fy).QuadTo(fx, ty, tx, ty).Dash(0, 6, 5)
	p.StrokePath(&path, 1.7, pal.Accent)
}

func paintMarkers(p *ui.Painter, marks []*markerShape, pal theme.Palette, cam Camera, r ui.Rect, selectedMarkID string) {
	z := cam.Scale
	if z <= 0 {
		return
	}
	x := func(t float32) float32 { return r.X + (t-cam.X)*z }
	y := func(t float32) float32 { return r.Y + (t-cam.Y)*z }
	sw := max(1, 1.5*z)
	view := Bounds{cam.X, cam.Y, cam.X + r.W/z, cam.Y + r.H/z}
	for _, a := range marks {
		b := a.bounds
		extent := b
		if l := a.label; l.W > 0 {
			extent = extent.union(Bounds{l.X, l.Y, l.X+l.W, l.Y+l.H})
		}
		if !extent.overlapsWithin(view, 32/z+16) {
			continue
		}
		col := pal.MindMapBranchColors()[a.branch%6]
		selected := selectedMarkID != "" && a.ID == selectedMarkID
		d := a.dir
		var path ui.Path
		path.Cap(ui.RoundCap).Join(ui.RoundJoin)
		switch a.Kind {
		case "frame":
			rect := ui.Rect{X: x(b.MinX), Y: y(b.MinY), W: b.Width() * z, H: b.Height() * z}
			rad := theme.RadiusXL * z
			alpha := float32(.06)
			if a.Style == 2 {
				alpha = .17
			}
			p.Fill(rect, col.Alpha(alpha), rad)
			if a.Style == 0 {
				dashedBox(p, rect, rad, sw, col)
			} else if a.Style == 1 {
				p.Stroke(rect, col, rad, sw)
			}
			if selected {
				pad := max(float32(6)*z, 5)
				boxR := ui.Rect{X: rect.X - pad, Y: rect.Y - pad, W: rect.W + pad*2, H: rect.H + pad*2}
				guideAlpha := float32(0.20)
				if pal.Dark {
					guideAlpha = 0.26
				}
				dashedBox(p, boxR, rad+pad*0.5, max(1, z), pal.Text.Alpha(guideAlpha))

				bx, by := boxR.X-1, boxR.Y-1
				bu, bv := boxR.X+boxR.W+1, boxR.Y+boxR.H+1
				arm := min(max(float32(9)*z, 7.5), boxR.W*0.35, boxR.H*0.35)
				cr := min(max(float32(5)*z, 4), arm*0.65)
				bw := max(1.8, 2.0*z)
				var corners ui.Path
				corners.Cap(ui.RoundCap).Join(ui.RoundJoin)
				corners.MoveTo(bx, by+arm).LineTo(bx, by+cr).QuadTo(bx, by, bx+cr, by).LineTo(bx+arm, by)
				corners.MoveTo(bu-arm, by).LineTo(bu-cr, by).QuadTo(bu, by, bu, by+cr).LineTo(bu, by+arm)
				corners.MoveTo(bx, bv-arm).LineTo(bx, bv-cr).QuadTo(bx, bv, bx+cr, bv).LineTo(bx+arm, bv)
				corners.MoveTo(bu-arm, bv).LineTo(bu-cr, bv).QuadTo(bu, bv, bu, bv-cr).LineTo(bu, bv-arm)
				p.StrokePath(&corners, bw, pal.Text)
			}
		case "summary":
			u := b.MaxX + 9
			if d < 0 {
				u = b.MinX - 9
			}
			mid := (b.MinY + b.MaxY) / 2
			v := u + d*11
			path.MoveTo(x(u), y(b.MinY)).QuadTo(x(v), y(b.MinY), x(v), y(b.MinY+12)).LineTo(x(v), y(mid-10)).QuadTo(x(v), y(mid), x(v+10*d), y(mid)).QuadTo(x(v), y(mid), x(v), y(mid+10)).LineTo(x(v), y(b.MaxY-12)).QuadTo(x(v), y(b.MaxY), x(u), y(b.MaxY))
			p.StrokePath(&path, sw, col)
		case "relation":
			relCol := col
			relW := sw
			if selected {
				relCol = pal.Accent
				relW = max(2.2, 2.2*z)
			}
			u, v := a.x, a.y
			path.MoveTo(x(u[0]), y(v[0])).CubeTo(x(u[1]), y(v[1]), x(u[2]), y(v[2]), x(u[3]), y(v[3])).Dash(0, 6*z, 5*z)
			p.StrokePath(&path, relW, relCol)
			dx, dy := u[2]-u[3], v[2]-v[3]
			length := max(1, float32(math.Hypot(float64(dx), float64(dy))))
			dx /= length
			dy /= length
			for _, sign := range []float32{-1, 1} {
				p.Line(x(u[3]), y(v[3]), x(u[3]+dx*9+sign*dy*5), y(v[3]+dy*9-sign*dx*5), relW, relCol)
			}
		}
		if l := a.label; l.W > 0 {
			rect := ui.Rect{X: x(l.X), Y: y(l.Y), W: l.W * z, H: l.H * z}
			rad := theme.RadiusMD * z
			textCol := pal.Text
			if a.Kind == "relation" {
				p.Fill(rect, pal.CodeBG.Alpha(0.95), rad)
				textCol = pal.TextSecondary
				if selected {
					p.Stroke(rect, pal.Accent, rad, max(1.5, 1.6*z))
				}
			} else {
				p.Fill(rect, pal.Paper, rad)
				p.Stroke(rect, col, rad, sw)
				if selected {
					pad := max(float32(2.5)*z, 2)
					ringR := ui.Rect{X: rect.X - pad, Y: rect.Y - pad, W: rect.W + pad*2, H: rect.H + pad*2}
					p.Stroke(ringR, pal.Accent, rad+pad, max(1.6, 1.8*z))
				}
			}
			span := ui.Span{Text: truncateRunes(a.Text, 28), Size: theme.FontBody * z, Weight: theme.WeightControl, Color: textCol}
			w, h := p.MeasureText(0, span)
			p.RichText(rect.X+(rect.W-w)/2, rect.Y+(rect.H-h)/2, 0, span)
		}
	}
}
