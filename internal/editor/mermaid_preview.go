package editor

import (
	"fmt"
	"math"
	"strings"
	"time"

	"block/internal/codepreview"
	"block/internal/markdown"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

type nativeMermaidNode struct {
	id, label    string
	shape        codepreview.MermaidShape
	style        codepreview.MermaidStyle
	rect         ui.Rect
	layout       *ui.TextLayout
	textW, textH float32
}

type nativeMermaidEdge struct {
	edge      codepreview.MermaidEdge
	points    []ui.Point
	layout    *ui.TextLayout
	labelRect ui.Rect
	back      bool
}

type nativeMermaidGroup struct {
	label          string
	rect           ui.Rect
	layout         *ui.TextLayout
	labelW, labelH float32
}

type nativeMermaidLayout struct {
	nodes               []nativeMermaidNode
	edges               []nativeMermaidEdge
	groups              []nativeMermaidGroup
	width, height, zoom float32
	font                string
	epoch               uint64
	accessibleDetail    string
}

type mermaidGapTrack struct {
	edge    int
	inbound bool
	size    float32
}
type mermaidGap struct {
	size   float32
	tracks []mermaidGapTrack
}

func mermaidShapeText(text string, font ui.Font, maxWidth float32) (*ui.TextLayout, float32, float32) {
	lay := ui.ShapeRichTextWith([]ui.Span{{Text: text, Font: font.Family, Size: font.Size, Weight: font.Weight}}, font, ui.TextShape{Width: maxWidth, Align: ui.Center})
	w, h := lay.Size()
	return lay, w, h
}

// Layout at the user's editor zoom, never scale down to force the whole graph
// into a small viewport. Rank gaps reserve label tracks and long/retry edges
// use their own outside lanes rather than drawing through intermediate nodes.
func buildNativeMermaid(g codepreview.MermaidGraph, font string, zoom float32) *nativeMermaidLayout {
	d := &nativeMermaidLayout{font: font, zoom: zoom, epoch: theme.FontEpoch()}
	if len(g.Nodes) == 0 {
		return d
	}
	horiz := g.Direction == "LR" || g.Direction == "RL"
	reverse := g.Direction == "BT" || g.Direction == "RL"
	layers, layerOf, back := markdown.MermaidTopology(g)
	n := len(g.Nodes)
	d.nodes = make([]nativeMermaidNode, n)
	index := make(map[string]int, n)
	f := ui.Font{Family: font, Size: theme.FontBody * zoom, Weight: theme.WeightControl, LineHeight: 1.35}
	lf := ui.Font{Family: font, Size: theme.FontSmall * zoom, Weight: theme.WeightRegular, LineHeight: 1.3}
	crossSize := make([]float32, n)
	majorSize := make([]float32, n)
	for i, id := range g.Nodes {
		index[id] = i
		label := g.Labels[id]
		if label == "" {
			label = id
		}
		lay, tw, th := mermaidShapeText(label, f, 180*zoom)
		// A second exact-width shaping pass keeps the text centred while
		// still wrapping long labels; the diamond's inscribed text rectangle
		// remains completely inside its four sides.
		lay, tw, th = mermaidShapeText(label, f, max(tw+2*zoom, 12*zoom))
		w, h := max(76*zoom, tw+24*zoom), max(36*zoom, th+16*zoom)
		shape := g.Shapes[id]
		if shape == codepreview.MermaidShapeDiamond {
			w = max(112*zoom, tw*2+16*zoom)
			h = max(56*zoom, th*2+12*zoom)
		}
		if shape == codepreview.MermaidShapeCircle {
			r := max(48*zoom, float32(math.Hypot(float64(tw), float64(th)))+18*zoom)
			w, h = r, r
		}
		crossSize[i], majorSize[i] = w, h
		if horiz {
			crossSize[i], majorSize[i] = h, w
		}
		d.nodes[i] = nativeMermaidNode{id: id, label: label, shape: shape, style: g.Styles[id], layout: lay, textW: tw, textH: th, rect: ui.Rect{W: w, H: h}}
	}
	// Keep membership in contiguous cross-axis lanes. Nested group bounds
	// are computed from their descendants; nonmember nodes get their own lane.
	children := map[string][]string{}
	hasLane := map[string]bool{}
	for _, gr := range g.Groups {
		children[gr.Parent] = append(children[gr.Parent], gr.ID)
	}
	for _, id := range g.Nodes {
		hasLane[g.Membership[id]] = true
	}
	lanes := []string{}
	maxDepth := 0
	var walk func(string, int)
	walk = func(id string, depth int) {
		maxDepth = max(maxDepth, depth)
		if hasLane[id] {
			lanes = append(lanes, id)
		}
		for _, child := range children[id] {
			walk(child, depth+1)
		}
	}
	walk("", 0)
	laneWidth := make(map[string]float32)
	laneStart := make(map[string]float32)
	layerHeight := make([]float32, len(layers))
	for l, layer := range layers {
		totals := map[string]float32{}
		for _, i := range layer {
			id := g.Membership[d.nodes[i].id]
			if totals[id] > 0 {
				totals[id] += 24 * zoom
			}
			totals[id] += crossSize[i]
			layerHeight[l] = max(layerHeight[l], majorSize[i])
		}
		for id, w := range totals {
			laneWidth[id] = max(laneWidth[id], w)
		}
	}
	var totalCross float32
	for _, lane := range lanes {
		if totalCross > 0 {
			totalCross += (32 + float32(maxDepth)*32) * zoom
		}
		laneStart[lane] = totalCross
		totalCross += laneWidth[lane]
	}
	// Reserve tracks between ranks with enough room to keep edge labels legible.
	gaps := make([]mermaidGap, len(layers)+1)
	for i := range gaps {
		gaps[i].size = 18 * zoom
	}
	d.edges = make([]nativeMermaidEdge, len(g.Edges))
	outGap := make([]int, len(g.Edges))
	inGap := make([]int, len(g.Edges))
	outside := make([]bool, len(g.Edges))
	for ei, e := range g.Edges {
		u, v := index[e.From], index[e.To]
		outGap[ei] = layerOf[u] + 1
		inGap[ei] = layerOf[v]
		outside[ei] = back[ei] || layerOf[v] != layerOf[u]+1
		ne := nativeMermaidEdge{edge: e, back: back[ei]}
		var labelH float32
		if e.Label != "" {
			lay, lw, lh := mermaidShapeText(e.Label, lf, 144*zoom)
			lay, lw, lh = mermaidShapeText(e.Label, lf, max(lw+2*zoom, 12*zoom))
			ne.layout = lay
			ne.labelRect.W = lw + 10*zoom
			ne.labelRect.H = lh + 4*zoom
			if horiz {
				labelH = ne.labelRect.W
			} else {
				labelH = ne.labelRect.H
			}
		}
		slot := max(12*zoom, labelH+9*zoom)
		gap := &gaps[outGap[ei]]
		gap.tracks = append(gap.tracks, mermaidGapTrack{edge: ei, size: slot})
		gap.size += slot
		if outside[ei] {
			gap = &gaps[inGap[ei]]
			gap.tracks = append(gap.tracks, mermaidGapTrack{edge: ei, inbound: true, size: 12 * zoom})
			gap.size += 12 * zoom
		}
		d.edges[ei] = ne
	}
	layerTop := make([]float32, len(layers))
	gapTop := make([]float32, len(gaps))
	var major float32
	for i := range layers {
		gapTop[i] = major
		major += gaps[i].size
		layerTop[i] = major
		major += layerHeight[i]
	}
	gapTop[len(layers)] = major
	major += gaps[len(layers)].size
	outTrack := make([]float32, len(g.Edges))
	inTrack := make([]float32, len(g.Edges))
	for gi, gap := range gaps {
		y := gapTop[gi] + 9*zoom
		for _, t := range gap.tracks {
			loc := y + t.size*.5
			if t.inbound {
				inTrack[t.edge] = loc
			} else {
				outTrack[t.edge] = loc
			}
			y += t.size
		}
	}
	type canonicalRect struct{ x, y, w, h float32 }
	cr := make([]canonicalRect, n)
	for li, layer := range layers {
		totals := map[string]float32{}
		used := map[string]float32{}
		for _, i := range layer {
			lane := g.Membership[d.nodes[i].id]
			if totals[lane] > 0 {
				totals[lane] += 24 * zoom
			}
			totals[lane] += crossSize[i]
		}
		for _, i := range layer {
			lane := g.Membership[d.nodes[i].id]
			x := laneStart[lane] + (laneWidth[lane]-totals[lane])*.5 + used[lane]
			cr[i] = canonicalRect{x: x, y: layerTop[li] + (layerHeight[li]-majorSize[i])*.5, w: crossSize[i], h: majorSize[i]}
			used[lane] += crossSize[i] + 24*zoom
		}
	}
	mapPt := func(x, y float32) ui.Point {
		if reverse {
			y = major - y
		}
		if horiz {
			return ui.Point{X: y, Y: x}
		}
		return ui.Point{X: x, Y: y}
	}
	for i, r := range cr {
		a, b := mapPt(r.x, r.y), mapPt(r.x+r.w, r.y+r.h)
		d.nodes[i].rect.X = min(a.X, b.X)
		d.nodes[i].rect.Y = min(a.Y, b.Y)
	}
	// Separate long edges around the outer lanes. Adjacent rank edges use
	// shared-direction ports and orthogonal gap tracks.
	var leftLane, rightLane int
	for ei := range d.edges {
		ne := &d.edges[ei]
		u, v := index[ne.edge.From], index[ne.edge.To]
		ru, rv := cr[u], cr[v]
		x1, y1 := ru.x+ru.w*.5, ru.y+ru.h
		x2, y2 := rv.x+rv.w*.5, rv.y
		yOut := outTrack[ei]
		pts := []ui.Point{mapPt(x1, y1), mapPt(x1, yOut)}
		var cx, cy float32
		if outside[ei] {
			left := (x1+x2)*.5 <= totalCross*.5
			var lane float32
			if left {
				leftLane++
				lane = -(24 + float32(leftLane)*15 + float32(maxDepth)*12) * zoom
			} else {
				rightLane++
				lane = totalCross + (24+float32(rightLane)*15+float32(maxDepth)*12)*zoom
			}
			yIn := inTrack[ei]
			pts = append(pts, mapPt(lane, yOut), mapPt(lane, yIn), mapPt(x2, yIn), mapPt(x2, y2))
			cx, cy = lane, (yOut+yIn)*.5
		} else {
			pts = append(pts, mapPt(x2, yOut), mapPt(x2, y2))
			cx, cy = (x1+x2)*.5, yOut
		}
		// Remove zero-length turns (straight edges and self loops).
		for _, p := range pts {
			if len(ne.points) == 0 || ne.points[len(ne.points)-1] != p {
				ne.points = append(ne.points, p)
			}
		}
		if ne.layout != nil {
			p := mapPt(cx, cy)
			ne.labelRect.X = p.X - ne.labelRect.W*.5
			ne.labelRect.Y = p.Y - ne.labelRect.H*.5
		}
	}
	// Group bounds are calculated after node geometry, inner to outer.
	// Group titles sit on their own top strip and no runtime scripts/styles
	// are executed. Group-local direction is retained by the parser.
	groupBounds := map[string]ui.Rect{}
	union := func(a, b ui.Rect) ui.Rect {
		if a.W == 0 && a.H == 0 {
			return b
		}
		if b.W == 0 && b.H == 0 {
			return a
		}
		x, y := min(a.X, b.X), min(a.Y, b.Y)
		return ui.Rect{X: x, Y: y, W: max(a.X+a.W, b.X+b.W) - x, H: max(a.Y+a.H, b.Y+b.H) - y}
	}
	for _, node := range d.nodes {
		if id := g.Membership[node.id]; id != "" {
			groupBounds[id] = union(groupBounds[id], node.rect)
		}
	}
	for i := len(g.Groups) - 1; i >= 0; i-- {
		gr := g.Groups[i]
		r := groupBounds[gr.ID]
		if r.W == 0 && r.H == 0 {
			continue
		}
		lay, w, h := mermaidShapeText(gr.Label, lf, max(36*zoom, min(240*zoom, r.W)))
		pad := 12 * zoom
		r.X -= pad
		r.Y -= pad + h + 5*zoom
		r.W = max(r.W+2*pad, w+2*pad)
		r.H += 2*pad + h + 5*zoom
		d.groups = append(d.groups, nativeMermaidGroup{label: gr.Label, rect: r, layout: lay, labelW: w, labelH: h})
		if gr.Parent != "" {
			groupBounds[gr.Parent] = union(groupBounds[gr.Parent], r)
		}
	}
	// Include every node, arrow track, group and edge label in the canvas.
	// Even extreme LR charts are scrollable at their natural type size.
	xMin, yMin := float32(math.MaxFloat32), float32(math.MaxFloat32)
	xMax, yMax := -xMin, -yMin
	include := func(x, y float32) { xMin = min(xMin, x); yMin = min(yMin, y); xMax = max(xMax, x); yMax = max(yMax, y) }
	includeRect := func(r ui.Rect) { include(r.X, r.Y); include(r.X+r.W, r.Y+r.H) }
	for _, v := range d.nodes {
		includeRect(v.rect)
	}
	for _, v := range d.groups {
		includeRect(v.rect)
	}
	for _, e := range d.edges {
		for _, p := range e.points {
			include(p.X, p.Y)
		}
		if e.layout != nil {
			includeRect(e.labelRect)
		}
	}
	pad := 12 * zoom
	dx, dy := pad-xMin, pad-yMin
	shift := func(r *ui.Rect) { r.X += dx; r.Y += dy }
	for i := range d.nodes {
		shift(&d.nodes[i].rect)
	}
	for i := range d.groups {
		shift(&d.groups[i].rect)
	}
	for i := range d.edges {
		e := &d.edges[i]
		for j := range e.points {
			e.points[j].X += dx
			e.points[j].Y += dy
		}
		if e.layout != nil {
			shift(&e.labelRect)
		}
	}
	d.width, d.height = xMax-xMin+2*pad, yMax-yMin+2*pad
	labelParts := make([]string, 0, len(g.Edges)+len(g.Nodes))
	for _, id := range g.Nodes {
		labelParts = append(labelParts, g.Labels[id])
	}
	for _, e := range g.Edges {
		arrow := "→"
		switch e.Arrow {
		case codepreview.MermaidArrowBoth:
			arrow = "↔"
		case codepreview.MermaidArrowNone:
			arrow = "—"
		case codepreview.MermaidArrowCircle:
			arrow = "—○"
		case codepreview.MermaidArrowCross:
			arrow = "—×"
		}
		mid := " " + arrow + " "
		if e.Label != "" {
			mid = " — " + e.Label + " " + arrow + " "
		}
		labelParts = append(labelParts, g.Labels[e.From]+mid+g.Labels[e.To])
	}
	d.accessibleDetail = strings.Join(labelParts, "; ")
	return d
}

// Source-defined colors are limited to safe literal values. Contrast-safe
// defaults are retained when an explicit text color is unreadable.
func nativeMermaidColor(raw string, fallback ui.Color) ui.Color {
	if raw == "" {
		return fallback
	}
	switch strings.ToLower(raw) {
	case "black":
		raw = "#000000"
	case "white":
		raw = "#ffffff"
	case "red":
		raw = "#ff0000"
	case "blue":
		raw = "#0000ff"
	case "green":
		raw = "#008000"
	case "gray", "grey":
		raw = "#808080"
	case "orange":
		raw = "#ffa500"
	case "yellow":
		raw = "#ffff00"
	case "purple":
		raw = "#800080"
	case "transparent":
		return ui.Transparent
	}
	if strings.HasPrefix(raw, "#") && len(raw) == 4 {
		raw = "#" + string([]byte{raw[1], raw[1], raw[2], raw[2], raw[3], raw[3]})
	}
	if strings.HasPrefix(raw, "#") && len(raw) == 7 {
		return ui.Hex(raw) // design:allow literal color from diagram source
	}
	return fallback
}

func mermaidLuminance(c ui.Color) float64 {
	convert := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	return .2126*convert(c.R) + .7152*convert(c.G) + .0722*convert(c.B)
}
func mermaidContrastText(fg, bg ui.Color) ui.Color {
	a, b := mermaidLuminance(fg), mermaidLuminance(bg)
	if (max(a, b)+.05)/(min(a, b)+.05) >= 4.5 {
		return fg
	}
	if b > .179 {
		return ui.RGB(0, 0, 0) // design:allow contrast fallback against a user-defined fill
	}
	return ui.RGB(255, 255, 255) // design:allow contrast fallback against a user-defined fill
}

func nativeMermaidShapePath(r ui.Rect, shape codepreview.MermaidShape) *ui.Path {
	p := &ui.Path{}
	cx, cy := r.X+r.W*.5, r.Y+r.H*.5
	if shape == codepreview.MermaidShapeCircle {
		p.Circle(cx, cy, min(r.W, r.H)*.5)
	} else {
		p.MoveTo(cx, r.Y)
		p.LineTo(r.X+r.W, cy)
		p.LineTo(cx, r.Y+r.H)
		p.LineTo(r.X, cy)
		p.Close()
	}
	return p
}

func drawMermaidArrow(p *ui.Painter, a, b ui.Point, kind codepreview.MermaidArrow, col ui.Color, zoom float32) {
	dx, dy := b.X-a.X, b.Y-a.Y
	mag := float32(math.Hypot(float64(dx), float64(dy)))
	if mag == 0 {
		return
	}
	dx /= mag
	dy /= mag
	const arrowLen = float32(6)
	const half = float32(3.2)
	backX, backY := b.X-dx*arrowLen*zoom, b.Y-dy*arrowLen*zoom
	switch kind {
	case codepreview.MermaidArrowNone:
		return
	case codepreview.MermaidArrowCircle:
		p.Stroke(ui.Rect{X: backX - 3*zoom, Y: backY - 3*zoom, W: 6 * zoom, H: 6 * zoom}, col, 3*zoom, 1.3*zoom)
	case codepreview.MermaidArrowCross:
		path := &ui.Path{}
		path.MoveTo(backX-3*zoom, backY-3*zoom)
		path.LineTo(backX+3*zoom, backY+3*zoom)
		path.MoveTo(backX+3*zoom, backY-3*zoom)
		path.LineTo(backX-3*zoom, backY+3*zoom)
		p.StrokePath(path, 1.3*zoom, col)
	default:
		path := &ui.Path{}
		path.MoveTo(b.X, b.Y)
		path.LineTo(backX-dy*half*zoom, backY+dx*half*zoom)
		path.LineTo(backX+dy*half*zoom, backY-dx*half*zoom)
		path.Close()
		p.FillPath(path, col)
	}
}

func (d *nativeMermaidLayout) draw(p *ui.Painter, r ui.Rect, pal theme.Palette, edgePeers map[int][]CollabPeerOverlay, nodePeers map[string][]CollabPeerOverlay, now time.Time) {
	ox, oy := r.X, r.Y
	z := d.zoom
	at := func(rr ui.Rect) ui.Rect { rr.X += ox; rr.Y += oy; return rr }
	point := func(pp ui.Point) ui.Point { pp.X += ox; pp.Y += oy; return pp }
	for i := len(d.groups) - 1; i >= 0; i-- {
		gr := d.groups[i]
		rr := at(gr.rect)
		p.Fill(rr, pal.Hover, theme.RadiusMD*z)
		p.Stroke(rr, pal.Hairline, theme.RadiusMD*z, z)
		p.TextLayout(gr.layout, rr.X+10*z, rr.Y+5*z, pal.TextSecondary)
	}
	for i, e := range d.edges {
		if len(e.points) < 2 {
			continue
		}
		col := pal.TextSecondary
		if e.back {
			col = pal.Accent
		}
		col = nativeMermaidColor(e.edge.Style.Stroke, col)
		stroke := float32(1.25) * z
		if e.edge.Style.StrokeWidth > 0 {
			stroke = e.edge.Style.StrokeWidth * z
		}
		if len(edgePeers[i]) > 0 {
			col = theme.CollabColor(edgePeers[i][0].ColorHex, pal)
			stroke = max(stroke, 2*z)
		}
		path := &ui.Path{}
		first := point(e.points[0])
		path.MoveTo(first.X, first.Y)
		for _, pt := range e.points[1:] {
			pt = point(pt)
			path.LineTo(pt.X, pt.Y)
		}
		path.Join(ui.RoundJoin).Cap(ui.RoundCap)
		if e.back || e.edge.Style.Dashed {
			path.Dash(0, 4*z, 4*z)
		}
		p.StrokePath(path, stroke, col)
		drawMermaidArrow(p, point(e.points[len(e.points)-2]), point(e.points[len(e.points)-1]), e.edge.Arrow, col, z)
		if e.edge.Arrow == codepreview.MermaidArrowBoth {
			drawMermaidArrow(p, point(e.points[1]), first, codepreview.MermaidArrowForward, col, z)
		}
	}
	for _, e := range d.edges {
		if e.layout == nil {
			continue
		}
		rr := at(e.labelRect)
		p.Fill(rr, pal.Paper, theme.RadiusXS*z)
		fg := nativeMermaidColor(e.edge.Style.Text, pal.TextSecondary)
		if e.back {
			fg = pal.Accent
		}
		p.TextLayout(e.layout, rr.X+5*z, rr.Y+2*z, mermaidContrastText(fg, pal.Paper))
	}
	for _, n := range d.nodes {
		rr := at(n.rect)
		fill := pal.Paper
		stroke := pal.Hairline
		if n.shape == codepreview.MermaidShapeDiamond || n.shape == codepreview.MermaidShapeRound {
			fill = pal.Accent.Alpha(.13)
			stroke = pal.Accent.Alpha(.35)
		}
		if n.shape == codepreview.MermaidShapeDiamond {
			stroke = ui.Transparent
		}
		fill = nativeMermaidColor(n.style.Fill, fill)
		stroke = nativeMermaidColor(n.style.Stroke, stroke)
		strokeW := z
		if n.style.StrokeWidth > 0 {
			strokeW = n.style.StrokeWidth * z
		}
		if n.shape == codepreview.MermaidShapeDiamond || n.shape == codepreview.MermaidShapeCircle {
			path := nativeMermaidShapePath(rr, n.shape)
			p.FillPath(path, fill)
			if stroke.A > 0 {
				p.StrokePath(path, strokeW, stroke)
			}
		} else {
			radius := theme.RadiusMD * z
			if n.shape == codepreview.MermaidShapeRound {
				radius = rr.H * .5
			}
			p.Fill(rr, fill, radius)
			if stroke.A > 0 {
				p.Stroke(rr, stroke, radius, strokeW)
			}
		}
		fg := nativeMermaidColor(n.style.Text, pal.Text)
		if fill.A == 255 {
			fg = mermaidContrastText(fg, fill)
		}
		p.TextLayout(n.layout, rr.X+(rr.W-n.textW)*.5, rr.Y+(rr.H-n.textH)*.5, fg)
		if peers := nodePeers[n.id]; len(peers) > 0 {
			paintCollabCardFrame(p, rr, theme.RadiusMD*z, peers, pal, now, false)
			paintCollabBadgeRow(p, rr.X, rr.Y-19, ui.Rect{}, peers, nil, pal, now, false)
		}
	}
}

func (s *Session) renderNativeMermaid(c *ui.Context, prev cachedCodePreview, bidx int, src string, peers []collabCodePreviewPeer, pal theme.Palette, now time.Time) {
	g := prev.mmdGraph
	if prev.mmdErr != "" {
		ui.Text(c, prev.mmdErr).FontSize(s.scale(theme.FontSmall)).TextColor(pal.TextSecondary)
		return
	}
	cache := prev.mmdPreview
	if cache == nil {
		return
	}
	d := cache.layoutFor(g, c.Theme().Font, s.zoom())
	edgePeers := map[int][]CollabPeerOverlay{}
	nodePeers := map[string][]CollabPeerOverlay{}
	for _, pp := range peers {
		if pp.hasOff {
			e, id := mermaidTargetAtOffset(src, pp.runeOff, g)
			if e >= 0 {
				edgePeers[e] = append(edgePeers[e], pp.peer)
			} else if id != "" {
				nodePeers[id] = append(nodePeers[id], pp.peer)
			}
		}
	}
	// A screen reader sees the textual graph connections, in source order,
	// while visual rendering uses cached native drawing instead of hundreds
	// of row controls.
	st := &cache.scroll
	sc := bui.ScrollHorizontal(c.Key("mmd-graph-scroll"), st).FillWidth().Height(d.height).HandleInput(s.scrollOverStrip)
	sc.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		if r.W > 0 && math.Abs(float64(cache.viewportW-r.W)) > .5 {
			cache.viewportW = r.W
			c.Invalidate()
		}
	})
	bui.DisableContextMenu(sc)
	sc.Children(func() {
		row := ui.Row(c.Key("mmd-graph-row")).Width(max(d.width, cache.viewportW)).Height(d.height).AlignItems(ui.Center).Justify(ui.Center)
		row.Children(func() {
			canvas := d.canvas(c)
			if bui.IsProbeEnabled() {
				bui.Probe(canvas, fmt.Sprintf("mermaid-native-graph-%d", bidx))
			}
			canvas.Draw(func(p *ui.Painter, r ui.Rect) { d.draw(p, r, pal, edgePeers, nodePeers, now) })
		})
	})
	mermaidWarnings(c, g, pal, s.zoom())
}

func (cache *nativeMermaidCache) layoutFor(g codepreview.MermaidGraph, font string, zoom float32) *nativeMermaidLayout {
	if cache.layout == nil || cache.layout.font != font || cache.layout.zoom != zoom || cache.layout.epoch != theme.FontEpoch() {
		cache.layout = buildNativeMermaid(g, font, zoom)
	}
	return cache.layout
}

func (d *nativeMermaidLayout) canvas(c *ui.Context) ui.Element {
	return ui.Box(c.Key("mmd-graph")).Size(d.width, d.height).Shrink(0).Label(theme.Tr("Mermaid 流程图", "Mermaid flowchart") + "; " + d.accessibleDetail)
}

func mermaidWarnings(c *ui.Context, g codepreview.MermaidGraph, pal theme.Palette, zoom float32) {
	for _, warning := range g.Warnings {
		ui.Text(c, warning).FontSize(theme.FontSmall * zoom).TextColor(pal.TextSecondary)
	}
	for _, gr := range g.Groups {
		if gr.Direction != "" && gr.Direction != g.Direction {
			ui.Text(c, theme.Tr("子图方向暂沿用主流程方向", "Subgraph direction follows the main flow direction")).FontSize(theme.FontSmall * zoom).TextColor(pal.TextSecondary)
			break
		}
	}
}

type nativeMermaidCache struct {
	layout    *nativeMermaidLayout
	scroll    ui.ScrollState
	viewportW float32
}

// MermaidPreview renders one immutable source revision outside a Markdown block.
type MermaidPreview struct {
	graph codepreview.MermaidGraph
	cache nativeMermaidCache
}

func NewMermaidPreview(src string) (*MermaidPreview, string) {
	g, msg := codepreview.ParseMermaidGraph(src)
	if msg != "" {
		return nil, msg
	}
	return &MermaidPreview{graph: g}, ""
}

func (v *MermaidPreview) Render(c *ui.Context) {
	pal, zoom := theme.Ocean(), theme.Zoom()
	d := v.cache.layoutFor(v.graph, c.Theme().Font, zoom)
	sc := bui.ScrollBoth(c.Key("mermaid-file"), &v.cache.scroll).Fill().Background(pal.Paper)
	sc.Children(func() {
		bounds := sc.LayoutBounds()
		ui.Column(c).MinWidth(bounds.W).MinHeight(bounds.H).Center().Padding(theme.Space24).Gap(theme.Space8).Children(func() {
			d.canvas(c).Draw(func(p *ui.Painter, r ui.Rect) { d.draw(p, r, pal, nil, nil, time.Time{}) })
			mermaidWarnings(c, v.graph, pal, zoom)
		})
	})
}
