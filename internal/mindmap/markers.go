package mindmap

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"math"
	"slices"
)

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
	if style == plainPreset {
		return
	}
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
	if style == sketchPreset {
		// A fixed, asymmetric outline. Its offsets scale with the node and
		// stay constant between frames, including while the camera moves.
		x, y, u, v := r.X, r.Y, r.X+r.W, r.Y+r.H
		d := min(rad, r.W*.25, r.H*.25)
		j := min(z*1.5, d*.38)
		var path ui.Path
		path.MoveTo(x+d, y).QuadTo((x+u)/2, y-j, u-d, y+j*.5).QuadTo(u, y, u, y+d).
			QuadTo(u+j, (y+v)/2, u-j*.4, v-d).QuadTo(u, v, u-d, v).
			QuadTo((x+u)/2, v+j, x+d, v-j*.5).QuadTo(x, v, x, v-d).
			QuadTo(x-j, (y+v)/2, x, y+d).QuadTo(x, y, x+d, y).Close()
		p.StrokePath(&path, max(1, 1.4*z), col)
	} else if style == 3 {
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
	anchors [2]relationAnchor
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

const (
	markPad     float32 = 12
	frameHeader float32 = 28
)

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
			if m.Kind == "relation" {
				idx := 0
				if m.End {
					idx = 1
				} else {
					a.BendX, a.BendY = m.BendX, m.BendY
				}
				a.anchors[idx] = relationAnchor{m.Side, m.Offset}
			}
			a.nodes = append(a.nodes, n)
			if m.Kind == "relation" && !m.End && len(a.nodes) == 2 {
				a.nodes[0], a.nodes[1] = n, a.nodes[0]
			}
		}
	})
	// Resolve inner marks before outer ones so a parent wraps labels,
	// fold badges and nested frames as well as the underlying topics.
	slices.SortStableFunc(order, func(a, b *markerShape) int {
		if a.nodes[0].Depth != b.nodes[0].Depth {
			return b.nodes[0].Depth - a.nodes[0].Depth
		}
		if len(a.nodes) != len(b.nodes) {
			return len(a.nodes) - len(b.nodes)
		}
		if a.Kind == "frame" && b.Kind != "frame" {
			return -1
		}
		if b.Kind == "frame" && a.Kind != "frame" {
			return 1
		}
		return 0
	})
	var extents map[*Node]Bounds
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
			if inner, ok := extents[q]; ok {
				b = b.union(inner)
			}
			if q.Folded && len(q.Children) > 0 {
				fb := nodeFoldBadgeAtScale(q, 1, true)
				b = b.union(Bounds{fb.x, fb.y, fb.x + fb.w, fb.y + fb.h})
			}
			if !q.Folded {
				for _, ch := range q.Children {
					expand(ch)
				}
			}
		}
		w := n.TopicOf().markWidths[a.Text]
		if w == 0 {
			w = fallbackLineWidth(truncateRunes(a.Text, 28), theme.FontBody)
		}
		w = max(64, w+24)
		switch a.Kind {
		case "relation":
			if len(a.nodes) != 2 {
				continue
			}
			if a.Text != "" {
				a.label.W = w
			}
			// Resolve the path below, once every frame and summary is positioned.
		case "frame", "summary":
			for _, q := range a.nodes {
				expand(q)
			}
			b = Bounds{b.MinX - markPad, b.MinY - markPad, b.MaxX + markPad, b.MaxY + markPad}
			if a.Kind == "frame" && a.Text != "" {
				b.MinY -= frameHeader
				if d > 0 {
					b.MaxX = max(b.MaxX, b.MinX+w+2*markPad)
				} else {
					b.MinX = min(b.MinX, b.MaxX-w-2*markPad)
				}
				x := b.MinX + markPad
				if d < 0 {
					x = b.MaxX - markPad - w
				}
				a.label = ui.Rect{X: x, Y: b.MinY + 6, W: w, H: frameHeader - 2}
			}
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
		if a.Kind != "relation" {
			if extents == nil {
				extents = map[*Node]Bounds{}
			}
			outer := b
			if l := a.label; l.W > 0 {
				outer = outer.union(Bounds{l.X, l.Y, l.X + l.W, l.Y + l.H})
			}
			for _, q := range a.nodes {
				extents[q] = outer
			}
		}
		out = append(out, a)
	}
	for _, a := range out {
		if a.Kind == "relation" {
			a.route(root, out)
		}
	}
	// Paint outer frames first and keep other annotations legible.
	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b *markerShape) int {
		if a.Kind == "frame" && b.Kind != "frame" {
			return -1
		}
		if b.Kind == "frame" && a.Kind != "frame" {
			return 1
		}
		return 0
	})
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

// Painted controls and topics win over annotations. Only then use generous
// invisible row and connector targets, consistently for hover and both buttons.
func (st *BlockState) canvasHit(ids [2]int, readOnly bool, x, y float32) (HitResult, mark) {
	hit := hitActionsCore(st.Root, ids, readOnly, x, y, st.Camera.Scale)
	if hit.Kind != HitNone || st.Root == nil {
		return hit, mark{}
	}
	if !readOnly && st.tool == "" {
		if m, ok := st.hitMarker(x, y); ok {
			return HitResult{}, m
		}
	}
	if hit.Node == nil {
		hit = hitTestExtendedAtScale(st.Root, x, y, st.Camera.Scale)
	}
	return hit, mark{}
}

func (st *BlockState) hitMarker(x, y float32) (mark, bool) {
	pad := 6 / max(.1, st.Camera.Scale)
	var marks []*markerShape
	if st.scene != nil && st.layoutCacheValid && st.layoutCacheRoot == st.Root && st.reflow.start.IsZero() {
		marks = st.scene.marks
	} else {
		marks = markerShapes(st.Root)
	}
	var frame *markerShape
	insideFrame := false
	for _, a := range marks {
		b, l := a.bounds, a.label
		if l.W > 0 && x >= l.X && x <= l.X+l.W && y >= l.Y && y <= l.Y+l.H {
			return a.mark, true
		}
		if a.Kind == "frame" {
			inside := x >= b.MinX && x <= b.MaxX && y >= b.MinY && y <= b.MaxY
			if !inside && (insideFrame || x < b.MinX-pad || x > b.MaxX+pad || y < b.MinY-pad || y > b.MaxY+pad) {
				continue
			}
			// At low zoom, a neighbouring frame's hit padding can cover the real fill.
			if frame == nil || inside && !insideFrame || b.Width()*b.Height() < frame.bounds.Width()*frame.bounds.Height() {
				frame, insideFrame = a, inside
			}
		}
		if a.Kind == "summary" && y >= b.MinY-pad && y <= b.MaxY+pad {
			edge := b.MaxX
			if a.dir < 0 {
				edge = b.MinX
			}
			dx := (x - edge) * a.dir
			if dx >= 9-pad && dx <= 30+pad {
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
	if frame != nil {
		return frame.mark, true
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
	if a.Kind != "frame" && a.label.W > 0 {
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

// Split off a solid stem in map coordinates. The first reverse dash adds
// another 6 units, so the shaft extends past the arrow's 9-unit wings.
// De Casteljau keeps both strokes on the original curve, even on tight bends.
func (a *markerShape) relationStem() (x, y [5]float32) {
	const stem = 8
	lo, hi := float32(0), float32(1)
	for range 16 {
		t := (lo + hi) / 2
		px, py := a.at(t)
		dx, dy := px-a.x[3], py-a.y[3]
		if dx*dx+dy*dy > stem*stem {
			lo = t
		} else {
			hi = t
		}
	}
	split := func(v [4]float32) [5]float32 {
		mix := func(a, b float32) float32 { return lerpFloat32(a, b, lo) }
		p, q, r := mix(v[0], v[1]), mix(v[1], v[2]), mix(v[2], v[3])
		s, t := mix(p, q), mix(q, r)
		return [5]float32{p, s, mix(s, t), t, r}
	}
	return split(a.x), split(a.y)
}

func paintMarkers(p *ui.Painter, marks []*markerShape, pal theme.Palette, cam Camera, r ui.Rect, selectedMarkID, hoveredMarkID string, preview *mapLook) {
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
		col := a.nodes[0].paintLook(preview).color(a.nodes[0], pal)
		if a.Tone > 0 {
			col = pal.MindMapBranchColors()[a.branch%6]
		}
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
			if !selected && a.ID == hoveredMarkID {
				alpha += .045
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
			cx, cy := a.relationStem()
			path.MoveTo(x(cx[2]), y(cy[2])).CubeTo(x(cx[1]), y(cy[1]), x(cx[0]), y(cy[0]), x(u[0]), y(v[0])).Dash(0, 6*z, 5*z)
			p.StrokePath(&path, relW, relCol)
			// Sample just before the tip so a flattened control arm still
			// gives the arrow a direction. Painter.Line is axis-aligned.
			tx, ty := a.at(.98)
			dx, dy := tx-u[3], ty-v[3]
			length := max(.0001, float32(math.Hypot(float64(dx), float64(dy))))
			dx /= length
			dy /= length
			var arrow ui.Path
			arrow.Cap(ui.RoundCap).Join(ui.RoundJoin)
			arrow.MoveTo(x(cx[2]), y(cy[2])).CubeTo(x(cx[3]), y(cy[3]), x(cx[4]), y(cy[4]), x(u[3]), y(v[3]))
			arrow.MoveTo(x(u[3]+dx*9+dy*5), y(v[3]+dy*9-dx*5)).
				LineTo(x(u[3]), y(v[3])).
				LineTo(x(u[3]+dx*9-dy*5), y(v[3]+dy*9+dx*5))
			p.StrokePath(&arrow, relW, relCol)
		}
		if l := a.label; l.W > 0 {
			rect := ui.Rect{X: x(l.X), Y: y(l.Y), W: l.W * z, H: l.H * z}
			rad := theme.RadiusMD * z
			textCol := pal.Text
			if a.Kind == "frame" {
				p.Fill(rect, col.Alpha(.12), rad)
			} else if a.Kind == "relation" {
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

type relationAnchor struct {
	side   string
	offset float32 // fraction of the half-edge, signed from the center
}

type relationDrag struct {
	node           *Node
	bending, moved bool
	weight         float32
	deltaX, deltaY float32
	id             string
	end            int
	startX, startY float32
	anchor         relationAnchor
}

func (a *markerShape) route(root *Node, marks []*markerShape) {
	a.autoRoute(root, marks)
	a.applyBend(a.BendX, a.BendY)
}

// Only move the inner control points. Keep the original attachment points
// and run automatic obstacle avoidance independently of the manual offset.
func (a *markerShape) applyBend(dx, dy float32) {
	if dx == 0 && dy == 0 {
		return
	}
	for i := 1; i <= 2; i++ {
		a.x[i] += dx
		a.y[i] += dy
	}
	a.updateCurveBounds()
}

func (a *markerShape) autoRoute(root *Node, marks []*markerShape) {
	n, q := a.nodes[0], a.nodes[1]
	dx, dy := q.X+q.W/2-n.X-n.W/2, q.Y-n.Y
	gapX, gapY := abs32(dx)-(n.W+q.W)/2, abs32(dy)-(n.H+q.H)/2
	sides := [2]string{"right", "left"}
	gap := gapX
	if dx < 0 {
		sides[0], sides[1] = sides[1], sides[0]
	}
	if gapX < 20 && gapY < 20 {
		side := "right"
		if n.Dir < 0 {
			side = "left"
		}
		sides = [2]string{side, side}
		gap = 80
	} else if gapX < 20 || gapY > gapX*1.5 {
		sides = [2]string{"bottom", "top"}
		if dy < 0 {
			sides[0], sides[1] = sides[1], sides[0]
		}
		gap = gapY
	}
	span := max(abs32(dx), abs32(dy))
	a.setCurve(sides, max(6, min(180, gap*.42)), max(24, min(120, (abs32(dx)+abs32(dy))*.35)))
	best := a.obstructions(root, marks)
	if best == 0 {
		return
	}

	// Try shallow arcs on both sides before increasing the clearance. The
	// route is derived from layout, never written into the user's anchors.
	detours := [2]string{"top", "bottom"}
	if abs32(dy) > abs32(dx) {
		detours = [2]string{"right", "left"}
	}
	for _, rise := range []float32{max(40, min(120, span*.22)), max(88, min(240, span*.48))} {
		for _, side := range detours {
			candidate := *a
			candidate.setCurve([2]string{side, side}, rise, 0)
			if score := candidate.obstructions(root, marks); score < best {
				*a, best = candidate, score
				if best == 0 {
					return
				}
			}
		}
	}
}

func (a *markerShape) setCurve(sides [2]string, reach, manualReach float32) {
	for i, node := range a.nodes {
		anchor := a.anchors[i]
		if anchor.side == "" {
			anchor.side = sides[i]
		}
		x, y, nx, ny := anchor.point(node)
		k := 3 * i
		a.x[k], a.y[k] = x, y
		cx, cy := nx*reach, ny*reach
		if anchor.side != sides[i] {
			if manualReach > 0 {
				cx, cy = nx*manualReach, ny*manualReach
			} else {
				// A pinned endpoint stays put. Bend away from the obstacle
				// while retaining an outward tangent at the topic border.
				_, _, bx, by := (relationAnchor{side: sides[i]}).point(node)
				if nx*bx+ny*by == 0 {
					cx, cy = nx*reach*.55+bx*reach, ny*reach*.55+by*reach
				}
			}
		}
		a.x[1+i], a.y[1+i] = x+cx, y+cy
	}
	a.updateCurveBounds()
}

func (a *markerShape) updateCurveBounds() {
	a.bounds = Bounds{slices.Min(a.x[:]) - 8, slices.Min(a.y[:]) - 8, slices.Max(a.x[:]) + 8, slices.Max(a.y[:]) + 8}
	if a.label.W > 0 {
		x, y := a.at(.5)
		a.label = ui.Rect{X: x - a.label.W/2, Y: y - 14, W: a.label.W, H: 28}
	}
}

// Use the same subdivision as hitMarker. Check segment extents rather
// than isolated points so long connections cannot skip narrow topics.
func (a *markerShape) obstructions(root *Node, marks []*markerShape) int {
	var segments [32]Bounds
	x, y := a.at(0)
	for i := range segments {
		u, v := a.at(float32(i+1) / float32(len(segments)))
		segments[i] = Bounds{min(x, u), min(y, v), max(x, u), max(y, v)}
		x, y = u, v
	}
	l := a.label
	label := Bounds{l.X, l.Y, l.X+l.W, l.Y+l.H}
	score := 0
	check := func(box Bounds, pad float32) {
		if l.W > 0 && label.overlapsWithin(box, 4) {
			score += len(segments)
		}
		if !a.bounds.overlapsWithin(box, pad) {
			return
		}
		for _, seg := range segments {
			if seg.overlapsWithin(box, pad) {
				score++
			}
		}
	}
	for _, m := range marks {
		if m.Kind == "relation" {
			continue
		}
		if r := m.label; r.W > 0 {
			check(Bounds{r.X, r.Y, r.X + r.W, r.Y + r.H}, 5)
		}
		b := m.bounds
		// Lines must be able to leave their own group, but avoid crossing
		// an unrelated frame or the brace of a summary.
		if m.Kind == "frame" {
			if !b.overlapsWithin(nodeBounds(a.nodes[0]), 0) && !b.overlapsWithin(nodeBounds(a.nodes[1]), 0) {
				check(b, 4)
			}
		} else if m.Kind == "summary" {
			if m.dir < 0 {
				b.MinX, b.MaxX = b.MinX-30, b.MinX-9
			} else {
				b.MinX, b.MaxX = b.MaxX+9, b.MaxX+30
			}
			check(b, 4)
		}
	}
	var visit func(*Node)
	visit = func(n *Node) {
		if !n.Virtual {
			pad := float32(8)
			if n == a.nodes[0] || n == a.nodes[1] {
				pad = 2
			}
			check(nodeBounds(n), pad)
			if n.Folded && len(n.Children) > 0 {
				fb := nodeFoldBadgeAtScale(n, 1, true)
				check(Bounds{fb.x, fb.y, fb.x + fb.w, fb.y + fb.h}, 4)
			}
		}
		if !n.Folded {
			for _, child := range n.Children {
				visit(child)
			}
		}
	}
	visit(root)
	// A relation between a parent and its child can hide under the
	// existing horizontal branch even when there is no third topic.
	n, q := a.nodes[0], a.nodes[1]
	if (n.Parent == q || q.Parent == n) && abs32(n.Y-q.Y) < 12 {
		_, midY := a.at(.5)
		if abs32(midY-(n.Y+q.Y)/2) < 10 {
			score += len(segments)
		}
	}
	return score
}

func (r relationAnchor) point(n *Node) (x, y, nx, ny float32) {
	w, h := n.W/2, n.H/2
	x, y = n.X+w, n.Y
	t := max(-1, min(1, r.offset))
	switch r.side {
	case "top", "bottom":
		ny = -1
		if r.side == "bottom" {
			ny = 1
		}
		x += t * w
		y += ny * (h + 5)
	default:
		nx = 1
		if r.side == "left" {
			nx = -1
		}
		x += nx * (w + 5)
		y += t * h
	}
	return
}

func (st *BlockState) beginRelationDrag(x, y float32) bool {
	a := findMarkerShape(st.Root, st.selectedMarkID)
	if a == nil || a.Kind != "relation" {
		return false
	}
	best := float32(100)
	end := -1
	for i := range 2 {
		dx, dy := (a.x[3*i]-x)*st.Camera.Scale, (a.y[3*i]-y)*st.Camera.Scale
		if d := dx*dx + dy*dy; d < best {
			best, end = d, i
		}
	}
	if end < 0 {
		return false
	}
	st.relationDrag = &relationDrag{node:a.nodes[end], id: a.ID, end: end, startX: x, startY: y}
	return true
}

func (st *BlockState) beginRelationBend(x, y float32) {
	a := findMarkerShape(st.Root, st.selectedMarkID)
	if a == nil || a.Kind != "relation" {
		return
	}
	// Both interior cubic controls move together, giving the grabbed
	// point a combined weight of 3t(1-t). Limit leverage near the ends.
	t, best := float32(.5), float32(math.MaxFloat32)
	for i := 0; i <= 64; i++ {
		u := float32(i) / 64
		px, py := a.at(u)
		if dist := (px-x)*(px-x) + (py-y)*(py-y); dist < best {
			t, best = u, dist
		}
	}
	t = clampFloat32(t, .15, .85)
	st.relationDrag = &relationDrag{
		node: a.nodes[0], id: a.ID, startX: x, startY: y,
		bending: true, weight: 3*t*(1-t),
	}
}

func (st *BlockState) moveRelationDrag(sx, sy float32, commit bool, cb Callbacks) {
	d := st.relationDrag
	if commit {
		st.relationDrag = nil
	}
	if cb.ReadOnly || d.id != st.selectedMarkID || st.Camera.Scale <= 0 {
		return
	}
	// Capture can send a final move and release outside the canvas.
	// Keep the last valid preview on exit and cancel if released there.
	if sx < 0 || sy < 0 || (st.LastCanvasW > 0 && sx > st.LastCanvasW) || (st.LastCanvasH > 0 && sy > st.LastCanvasH) {
		return
	}
	x, y := st.Camera.ScreenToWorld(sx, sy)
	if !d.moved && max(abs32(x-d.startX), abs32(y-d.startY))*st.Camera.Scale < 3 {
		return
	}
	d.moved = true
	n := d.node
	if commit {
		a := findMarkerShape(st.Root, d.id)
		if a == nil || a.Kind != "relation" || a.nodes[d.end] != n {
			return
		}
	}
	if d.bending {
		d.deltaX, d.deltaY = (x-d.startX)/d.weight, (y-d.startY)/d.weight
		if commit && (d.deltaX != 0 || d.deltaY != 0) {
			for i := range n.Decor.Marks {
				m := &n.Decor.Marks[i]
				if m.ID == d.id && !m.End {
					st.pushUndo()
					m.BendX += d.deltaX
					m.BendY += d.deltaY
					st.commitChange(cb)
					break
				}
			}
		}
		return
	}
	best := float32(math.MaxFloat32)
	for _, side := range []string{"top", "bottom", "left", "right"} {
		t := (x - n.X - n.W/2) / max(1, n.W/2)
		if side == "left" || side == "right" {
			t = (y - n.Y) / max(1, n.H/2)
		}
		candidate := relationAnchor{side, max(-1, min(1, t))}
		u, v, _, _ := candidate.point(n)
		if dist := (x-u)*(x-u) + (y-v)*(y-v); dist < best {
			best, d.anchor = dist, candidate
		}
	}
	if !commit {
		return
	}
	for i := range n.Decor.Marks {
		m := &n.Decor.Marks[i]
		if m.ID == d.id && (m.Side != d.anchor.side || m.Offset != d.anchor.offset) {
			st.pushUndo()
			m.Side, m.Offset = d.anchor.side, d.anchor.offset
			st.commitChange(cb)
			return
		}
	}
}
