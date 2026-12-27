package markdown

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"block/internal/codepreview"
	"block/internal/model"

	"github.com/egoist/mygo/ui"
)

const maxMermaidDiagramNodes = 30

type paintedDiagram struct {
	nodes         []paintedDiagramNode
	edges         []paintedDiagramEdge
	nodeFill      ui.Color
	nodeStroke    ui.Color
	nodeText      ui.Color
	edgeCol       ui.Color
	labelBG       ui.Color
	labelText     ui.Color
	rectRadius    float32
	strokeW       float32
	terminal      bool
	fontFamily    string
	fontSize      float32
	labelFontSize float32
}

type paintedDiagramNode struct {
	rect   ui.Rect
	shape  codepreview.MermaidShape
	layout *ui.TextLayout
	label  string
	textX  float32
	textY  float32
}

type paintedDiagramEdge struct {
	p0, c1, c2, p3 ui.Point // cubic bezier
	arrowTip       ui.Point
	arrowDirX      float32 // unit vector pointing into target
	arrowDirY      float32
	labelLay       *ui.TextLayout
	label          string
	labelRect      ui.Rect
	labelX         float32
	labelY         float32
	dashed         bool
}

func isMermaidCodeBlock(b *model.Block) bool {
	return b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mermaid"
}

func mermaidFallbackTable(src string) *model.TableData {
	g, err := codepreview.ParseMermaidGraph(src)
	if err != "" || !legacyMermaidCompatible(g) {
		return nil
	}
	nodes, labels, edges := g.Nodes, g.Labels, g.Edges
	var rows [][]string
	for _, edge := range edges {
		arrow := "→"
		if edge.Label != "" {
			arrow = "— " + edge.Label + " →"
		}
		rows = append(rows, []string{labels[edge.From], arrow, labels[edge.To]})
	}
	if len(edges) == 0 {
		for _, node := range nodes {
			rows = append(rows, []string{labels[node]})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	aligns := []model.ColAlign{model.ColAlignCenter}
	if len(edges) > 0 {
		aligns = append(aligns, model.ColAlignCenter, model.ColAlignCenter)
	}
	table := &model.TableData{NoHeaderRow: true, Aligns: aligns}
	for _, row := range rows {
		cells := make([]model.TableCell, 0, len(row))
		for _, cell := range row {
			cells = append(cells, model.TableCell{Spans: []model.Span{{Text: cell}}})
		}
		table.Rows = append(table.Rows, cells)
	}
	return table
}

func buildPaintedMermaidDiagram(b *model.Block, bx, by, avail float32, pal PaperThemeSpec, legacy bool) (paintedBlock, bool) {
	diagram, w, h, ok := layoutMermaidDiagram(b.Code, avail, pal)
	if !ok {
		return paintedBlock{}, false
	}
	return paintedBlock{
		kind:    model.BlockCode,
		x:       bx,
		y:       by,
		w:       w,
		h:       h,
		diagram: diagram,
	}, true
}

// The native editor supports more Mermaid semantics than the print/SVG
// layout. For those charts retain the original code in exports and shared
// views instead of drawing a misleading arrow or dropping grouping/style.
func legacyMermaidCompatible(g codepreview.MermaidGraph) bool {
	if len(g.Groups) != 0 || len(g.Warnings) != 0 {
		return false
	}
	for _, e := range g.Edges {
		if e.Arrow != codepreview.MermaidArrowForward || e.Style != (codepreview.MermaidStyle{}) {
			return false
		}
	}
	for _, st := range g.Styles {
		if st != (codepreview.MermaidStyle{}) {
			return false
		}
	}
	return true
}

func layoutMermaidDiagram(code string, avail float32, pal PaperThemeSpec) (*paintedDiagram, float32, float32, bool) {
	g, errMsg := codepreview.ParseMermaidGraph(code)
	if errMsg != "" || len(g.Nodes) == 0 || len(g.Nodes) > maxMermaidDiagramNodes || !legacyMermaidCompatible(g) {
		return nil, 0, 0, false
	}

	dir := g.Direction
	if dir == "" || dir == "TB" {
		dir = "TD"
	}

	baseFontSize := minFloat32(pal.BodySize*0.82, 14)
	if baseFontSize < 12.5 {
		baseFontSize = 13
	}

	// Build DAG layers and crossing-minimized ordering once.
	topo := computeMermaidLayers(g)

	// Layout pass.
	res := layoutMermaidPass(g, topo, dir, avail, baseFontSize, 1.0, pal)

	// LR / RL overflow: scale down if font stays >= 11px, else switch to TD.
	if (dir == "LR" || dir == "RL") && res.totalW > avail && res.totalW > 0 {
		scale := avail / res.totalW
		if baseFontSize*scale >= 11.0 {
			res = layoutMermaidPass(g, topo, dir, avail, baseFontSize*scale, scale, pal)
		} else {
			dir = "TD"
			res = layoutMermaidPass(g, topo, dir, avail, baseFontSize, 1.0, pal)
		}
	}

	// TD / BT overflow: scale down proportionally to fit avail.
	if (dir == "TD" || dir == "BT") && res.totalW > avail && res.totalW > 0 {
		scale := avail / res.totalW
		minScale := float32(10.5) / baseFontSize
		if scale < minScale {
			scale = minScale
		}
		res = layoutMermaidPass(g, topo, dir, avail, baseFontSize*scale, scale, pal)
	}

	// Center horizontally in content area (stored relative to b.x, b.y so theme decorators shifting b.y work).
	offX := (avail - res.totalW) * 0.5
	if offX < 0 {
		offX = 0
	}
	padY := float32(6)
	offY := padY

	for i := range res.diagram.nodes {
		n := &res.diagram.nodes[i]
		n.rect.X += offX
		n.rect.Y += offY
		n.textX += offX
		n.textY += offY
	}
	for i := range res.diagram.edges {
		e := &res.diagram.edges[i]
		e.p0.X += offX
		e.p0.Y += offY
		e.c1.X += offX
		e.c1.Y += offY
		e.c2.X += offX
		e.c2.Y += offY
		e.p3.X += offX
		e.p3.Y += offY
		e.arrowTip.X += offX
		e.arrowTip.Y += offY
		e.labelRect.X += offX
		e.labelRect.Y += offY
		e.labelX += offX
		e.labelY += offY
	}

	return res.diagram, avail, res.totalH + padY*2, true
}

type mermaidTopo struct {
	nodeIdx map[string]int
	layerOf []int
	layers  [][]int
	isBack  []bool
}

func computeMermaidLayers(g codepreview.MermaidGraph) mermaidTopo {
	n := len(g.Nodes)
	nodeIdx := make(map[string]int, n)
	for i, id := range g.Nodes {
		nodeIdx[id] = i
	}

	adj := make([][]int, n)
	inDeg := make([]int, n)
	for ei, e := range g.Edges {
		u, ok1 := nodeIdx[e.From]
		v, ok2 := nodeIdx[e.To]
		if !ok1 || !ok2 {
			continue
		}
		adj[u] = append(adj[u], ei)
		inDeg[v]++
	}

	// 3-color DFS to detect back-edges.
	color := make([]uint8, n)
	isBack := make([]bool, len(g.Edges))
	var dfs func(u int)
	dfs = func(u int) {
		color[u] = 1
		for _, ei := range adj[u] {
			v := nodeIdx[g.Edges[ei].To]
			if color[v] == 1 {
				isBack[ei] = true
			} else if color[v] == 0 {
				dfs(v)
			}
		}
		color[u] = 2
	}
	// Start from roots (inDeg == 0) first for natural layering.
	for i := 0; i < n; i++ {
		if inDeg[i] == 0 && color[i] == 0 {
			dfs(i)
		}
	}
	for i := 0; i < n; i++ {
		if color[i] == 0 {
			dfs(i)
		}
	}

	// Longest-path layer assignment on DAG edges.
	dagPred := make([][]int, n)
	dagSucc := make([][]int, n)
	dagIn := make([]int, n)
	for ei, e := range g.Edges {
		if isBack[ei] {
			continue
		}
		u, ok1 := nodeIdx[e.From]
		v, ok2 := nodeIdx[e.To]
		if !ok1 || !ok2 {
			continue
		}
		dagSucc[u] = append(dagSucc[u], v)
		dagPred[v] = append(dagPred[v], u)
		dagIn[v]++
	}

	layerOf := make([]int, n)
	queue := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if dagIn[i] == 0 {
			queue = append(queue, i)
		}
	}
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for _, v := range dagSucc[u] {
			if layerOf[u]+1 > layerOf[v] {
				layerOf[v] = layerOf[u] + 1
			}
			dagIn[v]--
			if dagIn[v] == 0 {
				queue = append(queue, v)
			}
		}
	}

	maxLayer := 0
	for _, l := range layerOf {
		if l > maxLayer {
			maxLayer = l
		}
	}
	layers := make([][]int, maxLayer+1)
	for i := 0; i < n; i++ {
		layers[layerOf[i]] = append(layers[layerOf[i]], i)
	}

	// Barycenter crossing minimization (3 rounds).
	posInLayer := make([]int, n)
	updatePos := func() {
		for _, layer := range layers {
			for idx, u := range layer {
				posInLayer[u] = idx
			}
		}
	}
	updatePos()

	for round := 0; round < 3; round++ {
		// Forward sweep.
		for l := 1; l <= maxLayer; l++ {
			bary := make([]float64, len(layers[l]))
			for i, u := range layers[l] {
				if len(dagPred[u]) == 0 {
					bary[i] = float64(i)
					continue
				}
				sum := 0.0
				for _, p := range dagPred[u] {
					sum += float64(posInLayer[p])
				}
				bary[i] = sum / float64(len(dagPred[u]))
			}
			order := make([]int, len(layers[l]))
			for i := range order {
				order[i] = i
			}
			sort.SliceStable(order, func(i, j int) bool {
				return bary[order[i]] < bary[order[j]]
			})
			sorted := make([]int, len(layers[l]))
			for i, oi := range order {
				sorted[i] = layers[l][oi]
			}
			layers[l] = sorted
			updatePos()
		}
		// Backward sweep.
		for l := maxLayer - 1; l >= 0; l-- {
			bary := make([]float64, len(layers[l]))
			for i, u := range layers[l] {
				if len(dagSucc[u]) == 0 {
					bary[i] = float64(i)
					continue
				}
				sum := 0.0
				for _, s := range dagSucc[u] {
					sum += float64(posInLayer[s])
				}
				bary[i] = sum / float64(len(dagSucc[u]))
			}
			order := make([]int, len(layers[l]))
			for i := range order {
				order[i] = i
			}
			sort.SliceStable(order, func(i, j int) bool {
				return bary[order[i]] < bary[order[j]]
			})
			sorted := make([]int, len(layers[l]))
			for i, oi := range order {
				sorted[i] = layers[l][oi]
			}
			layers[l] = sorted
			updatePos()
		}
	}

	return mermaidTopo{
		nodeIdx: nodeIdx,
		layerOf: layerOf,
		layers:  layers,
		isBack:  isBack,
	}
}

type mermaidLayoutResult struct {
	diagram *paintedDiagram
	totalW  float32
	totalH  float32
}

func layoutMermaidPass(
	g codepreview.MermaidGraph,
	topo mermaidTopo,
	dir string,
	avail float32,
	fontSize float32,
	scale float32,
	pal PaperThemeSpec,
) mermaidLayoutResult {
	horiz := dir == "LR" || dir == "RL"
	reverse := dir == "BT" || dir == "RL"
	isTerm := pal.Theme == model.ExportThemeTerminal

	fam := pal.BodyFamily
	if isTerm {
		fam = fontMonoCJK
	}
	if fam == "" {
		fam = fontSans
	}

	// Theme-derived palette (contrast-safe for both light and dark themes, including inverted code blocks like Poster).
	paper := orC(pal.InnerCanvas, pal.Canvas)
	nodeFill := pal.CodeBG
	if nodeFill.A == 0 {
		nodeFill = mixUIColor(paper, pal.Text, 0.05)
	} else {
		eff := blendOver(nodeFill, paper)
		if math.Abs(diagramColorLuma(eff)-diagramColorLuma(pal.Text)) < 0.35 {
			if pal.Dark {
				nodeFill = mixUIColor(paper, pal.Text, 0.09)
			} else {
				nodeFill = mixUIColor(paper, pal.Text, 0.04)
			}
		}
	}
	nodeStroke := orC(pal.CodeBorder, pal.TableBorder)
	if math.Abs(diagramColorLuma(blendOver(nodeStroke, paper))-diagramColorLuma(paper)) < 0.12 {
		nodeStroke = mixUIColor(paper, pal.Text, 0.28)
	}
	edgeCol := mixUIColor(pal.Secondary, pal.Accent, 0.35)
	if isTerm {
		nodeStroke = pal.Accent
		edgeCol = pal.Accent
	}
	labelBG := paper
	labelText := pal.Secondary
	if pal.Dark {
		labelText = mixUIColor(pal.Secondary, pal.Text, 0.35)
	}
	rectRadius := minFloat32(pal.Radius, 5)
	if isTerm {
		rectRadius = 0
	}

	padX := 14 * scale
	padY := 9 * scale
	minW := 60 * scale
	maxW := minFloat32(avail*0.42, 180) * scale
	if horiz {
		maxW = minFloat32(avail*0.30, 150) * scale
	}
	if maxW < minW {
		maxW = minW
	}

	font := ui.Font{Family: fam, Size: fontSize, Weight: 500, LineHeight: 1.3}
	makeNodeSpan := func(txt string) []ui.Span {
		sp := ui.Span{Text: txt, Font: fam, Size: fontSize, Weight: 500}
		if pal.Style.TextGlow.A > 0 {
			sp.Shadow = ui.NewTextShadow(0, 0, 4, pal.Style.TextGlow)
		}
		return []ui.Span{sp}
	}

	n := len(g.Nodes)
	nodes := make([]paintedDiagramNode, n)

	// 1. Measure each node.
	for i, id := range g.Nodes {
		lbl := g.Labels[id]
		if lbl == "" {
			lbl = id
		}
		shape := g.Shapes[id]
		maxTextW := maxW - padX*2
		if shape == codepreview.MermaidShapeDiamond {
			maxTextW = maxW - padX*2.8
		}
		if maxTextW < 32 {
			maxTextW = 32
		}
		probe := ui.ShapeRichTextWith(makeNodeSpan(lbl), font, ui.TextShape{Width: maxTextW, Align: ui.Center})
		tw, th := probe.Size()
		if tw < 12 {
			tw = 12
		}
		if th < fontSize {
			th = fontSize * 1.3
		}

		var w, h float32
		switch shape {
		case codepreview.MermaidShapeDiamond:
			w = maxFloat32(tw+padX*2.8, minW+16*scale)
			h = maxFloat32(th+padY*2.8, 44*scale)
		case codepreview.MermaidShapeCircle:
			d := maxFloat32(tw+padX*2.0, th+padY*2.0)
			d = maxFloat32(d, 46*scale)
			w, h = d, d
		default:
			w = maxFloat32(tw+padX*2, minW)
			h = maxFloat32(th+padY*2, 34*scale)
		}

		// Re-shape at exact text box width for crisp centering.
		boxW := tw + 4
		if boxW > w-8 {
			boxW = w - 8
		}
		lay := ui.ShapeRichTextWith(makeNodeSpan(lbl), font, ui.TextShape{Width: boxW, Align: ui.Center})
		lw, lh := lay.Size()
		nodes[i] = paintedDiagramNode{
			rect:   ui.Rect{W: w, H: h},
			shape:  shape,
			layout: lay,
			label:  lbl,
			textX:  (w - lw) * 0.5,
			textY:  (h - lh) * 0.5,
		}
	}

	// Check which adjacent layer gaps have labeled edges.
	numLayers := len(topo.layers)
	gapHasLabel := make([]bool, numLayers)
	for ei, e := range g.Edges {
		if topo.isBack[ei] {
			continue
		}
		u := topo.nodeIdx[e.From]
		v := topo.nodeIdx[e.To]
		if e.Label != "" && topo.layerOf[v] == topo.layerOf[u]+1 {
			gapHasLabel[topo.layerOf[u]] = true
		}
	}

	nodeGap := 22 * scale
	if horiz {
		nodeGap = 18 * scale
	}

	// 2. Position layers.
	var contentW, contentH float32
	if !horiz {
		layerW := make([]float32, numLayers)
		layerH := make([]float32, numLayers)
		for l, layer := range topo.layers {
			var sumW, maxH float32
			for idx, u := range layer {
				if idx > 0 {
					sumW += nodeGap
				}
				sumW += nodes[u].rect.W
				if nodes[u].rect.H > maxH {
					maxH = nodes[u].rect.H
				}
			}
			layerW[l] = sumW
			layerH[l] = maxH
			if sumW > contentW {
				contentW = sumW
			}
		}

		curY := float32(0)
		for step := 0; step < numLayers; step++ {
			l := step
			if reverse {
				l = numLayers - 1 - step
			}
			layer := topo.layers[l]
			curX := (contentW - layerW[l]) * 0.5
			for idx, u := range layer {
				if idx > 0 {
					curX += nodeGap
				}
				nodes[u].rect.X = curX
				nodes[u].rect.Y = curY + (layerH[l]-nodes[u].rect.H)*0.5
				nodes[u].textX += nodes[u].rect.X
				nodes[u].textY += nodes[u].rect.Y
				curX += nodes[u].rect.W
			}
			curY += layerH[l]
			if step < numLayers-1 {
				gap := 40 * scale
				gapIdx := l
				if reverse {
					gapIdx = l - 1
				}
				if gapIdx >= 0 && gapIdx < len(gapHasLabel) && gapHasLabel[gapIdx] {
					gap = 52 * scale
				}
				curY += gap
			}
		}
		contentH = curY
	} else {
		layerW := make([]float32, numLayers)
		layerH := make([]float32, numLayers)
		for l, layer := range topo.layers {
			var maxW, sumH float32
			for idx, u := range layer {
				if idx > 0 {
					sumH += nodeGap
				}
				sumH += nodes[u].rect.H
				if nodes[u].rect.W > maxW {
					maxW = nodes[u].rect.W
				}
			}
			layerW[l] = maxW
			layerH[l] = sumH
			if sumH > contentH {
				contentH = sumH
			}
		}

		curX := float32(0)
		for step := 0; step < numLayers; step++ {
			l := step
			if reverse {
				l = numLayers - 1 - step
			}
			layer := topo.layers[l]
			curY := (contentH - layerH[l]) * 0.5
			for idx, u := range layer {
				if idx > 0 {
					curY += nodeGap
				}
				nodes[u].rect.X = curX + (layerW[l]-nodes[u].rect.W)*0.5
				nodes[u].rect.Y = curY
				nodes[u].textX += nodes[u].rect.X
				nodes[u].textY += nodes[u].rect.Y
				curY += nodes[u].rect.H
			}
			curX += layerW[l]
			if step < numLayers-1 {
				gap := 46 * scale
				gapIdx := l
				if reverse {
					gapIdx = l - 1
				}
				if gapIdx >= 0 && gapIdx < len(gapHasLabel) && gapHasLabel[gapIdx] {
					gap = 64 * scale
				}
				curX += gap
			}
		}
		contentW = curX
	}

	// Classify edges that need side gutters (back-edges and skip-layer edges that would cross intermediate nodes).
	// sideRoute: 0 = normal, -1 = left/top gutter, +1 = right/bottom gutter.
	sideRoute := make([]int, len(g.Edges))
	leftLanes := 0
	rightLanes := 0
	for ei, e := range g.Edges {
		u, ok1 := topo.nodeIdx[e.From]
		v, ok2 := topo.nodeIdx[e.To]
		if !ok1 || !ok2 {
			continue
		}
		ru := nodes[u].rect
		rv := nodes[v].rect
		if topo.isBack[ei] {
			// Choose the outer side that doesn't cross a sibling node in u's layer.
			hasRightSibling := false
			for _, sib := range topo.layers[topo.layerOf[u]] {
				if sib != u {
					if !horiz && nodes[sib].rect.X > ru.X {
						hasRightSibling = true
					} else if horiz && nodes[sib].rect.Y > ru.Y {
						hasRightSibling = true
					}
				}
			}
			if hasRightSibling {
				sideRoute[ei] = -1
				leftLanes++
			} else {
				sideRoute[ei] = 1
				rightLanes++
			}
			continue
		}
		lu, lv := topo.layerOf[u], topo.layerOf[v]
		if lv > lu+1 {
			// Skip-layer edge: route around the side so it never crosses intermediate nodes.
			uMid := ru.X + ru.W*0.5
			vMid := rv.X + rv.W*0.5
			cMid := contentW * 0.5
			if horiz {
				uMid = ru.Y + ru.H*0.5
				vMid = rv.Y + rv.H*0.5
				cMid = contentH * 0.5
			}
			if (uMid+vMid)*0.5 <= cMid {
				sideRoute[ei] = -1
				leftLanes++
			} else {
				sideRoute[ei] = 1
				rightLanes++
			}
		}
	}

	leftGutter := float32(0)
	if leftLanes > 0 {
		leftGutter = (28 + float32(leftLanes)*16) * scale
	}
	rightGutter := float32(0)
	if rightLanes > 0 {
		rightGutter = (28 + float32(rightLanes)*16) * scale
	}

	// Shift nodes by leftGutter (or topGutter for horiz) so all coordinates stay >= 0.
	if leftGutter > 0 {
		for i := range nodes {
			if !horiz {
				nodes[i].rect.X += leftGutter
				nodes[i].textX += leftGutter
			} else {
				nodes[i].rect.Y += leftGutter
				nodes[i].textY += leftGutter
			}
		}
	}

	totalW := contentW
	totalH := contentH
	if !horiz {
		totalW = leftGutter + contentW + rightGutter
	} else {
		totalH = leftGutter + contentH + rightGutter
	}

	// 3. Route edges with port spreading.
	outCount := make([]int, n)
	inCount := make([]int, n)
	for ei, e := range g.Edges {
		if sideRoute[ei] != 0 {
			continue
		}
		u, ok1 := topo.nodeIdx[e.From]
		v, ok2 := topo.nodeIdx[e.To]
		if !ok1 || !ok2 {
			continue
		}
		outCount[u]++
		inCount[v]++
	}
	outSeen := make([]int, n)
	inSeen := make([]int, n)

	labelFontSize := maxFloat32(fontSize*0.84, 10)
	labelFont := ui.Font{Family: fam, Size: labelFontSize, Weight: 400, LineHeight: 1.2}

	edges := make([]paintedDiagramEdge, 0, len(g.Edges))
	leftLaneIdx := 0
	rightLaneIdx := 0
	for ei, e := range g.Edges {
		u, ok1 := topo.nodeIdx[e.From]
		v, ok2 := topo.nodeIdx[e.To]
		if !ok1 || !ok2 {
			continue
		}
		ru := nodes[u].rect
		rv := nodes[v].rect

		var pe paintedDiagramEdge
		if sideRoute[ei] != 0 {
			pe.dashed = topo.isBack[ei]
			if sideRoute[ei] < 0 {
				laneOff := (22 + float32(leftLaneIdx)*16) * scale
				leftLaneIdx++
				if !horiz {
					p0 := ui.Point{X: ru.X, Y: ru.Y + ru.H*0.5}
					p3 := ui.Point{X: rv.X, Y: rv.Y + rv.H*0.5}
					arcX := leftGutter - laneOff
					pe.p0 = p0
					pe.c1 = ui.Point{X: arcX, Y: p0.Y}
					pe.c2 = ui.Point{X: arcX, Y: p3.Y}
					pe.p3 = p3
					pe.arrowTip = p3
					pe.arrowDirX = 1
					pe.arrowDirY = 0
				} else {
					p0 := ui.Point{X: ru.X + ru.W*0.5, Y: ru.Y}
					p3 := ui.Point{X: rv.X + rv.W*0.5, Y: rv.Y}
					arcY := leftGutter - laneOff
					pe.p0 = p0
					pe.c1 = ui.Point{X: p0.X, Y: arcY}
					pe.c2 = ui.Point{X: p3.X, Y: arcY}
					pe.p3 = p3
					pe.arrowTip = p3
					pe.arrowDirX = 0
					pe.arrowDirY = 1
				}
			} else {
				laneOff := (22 + float32(rightLaneIdx)*16) * scale
				rightLaneIdx++
				if !horiz {
					p0 := ui.Point{X: ru.X + ru.W, Y: ru.Y + ru.H*0.5}
					p3 := ui.Point{X: rv.X + rv.W, Y: rv.Y + rv.H*0.5}
					arcX := leftGutter + contentW + laneOff
					pe.p0 = p0
					pe.c1 = ui.Point{X: arcX, Y: p0.Y}
					pe.c2 = ui.Point{X: arcX, Y: p3.Y}
					pe.p3 = p3
					pe.arrowTip = p3
					pe.arrowDirX = -1
					pe.arrowDirY = 0
				} else {
					p0 := ui.Point{X: ru.X + ru.W*0.5, Y: ru.Y + ru.H}
					p3 := ui.Point{X: rv.X + rv.W*0.5, Y: rv.Y + rv.H}
					arcY := leftGutter + contentH + laneOff
					pe.p0 = p0
					pe.c1 = ui.Point{X: p0.X, Y: arcY}
					pe.c2 = ui.Point{X: p3.X, Y: arcY}
					pe.p3 = p3
					pe.arrowTip = p3
					pe.arrowDirX = 0
					pe.arrowDirY = -1
				}
			}
		} else {
			oi := outSeen[u]
			outSeen[u]++
			ii := inSeen[v]
			inSeen[v]++

			outFrac := float32(0.5)
			if outCount[u] > 1 {
				outFrac = 0.25 + 0.5*float32(oi)/float32(outCount[u]-1)
			}
			inFrac := float32(0.5)
			if inCount[v] > 1 {
				inFrac = 0.25 + 0.5*float32(ii)/float32(inCount[v]-1)
			}

			// Diamonds and circles look best exiting/entering at exact center.
			if nodes[u].shape == codepreview.MermaidShapeDiamond || nodes[u].shape == codepreview.MermaidShapeCircle {
				outFrac = 0.5
			}
			if nodes[v].shape == codepreview.MermaidShapeDiamond || nodes[v].shape == codepreview.MermaidShapeCircle {
				inFrac = 0.5
			}

			if !horiz {
				var p0, p3 ui.Point
				if !reverse {
					p0 = ui.Point{X: ru.X + ru.W*outFrac, Y: ru.Y + ru.H}
					p3 = ui.Point{X: rv.X + rv.W*inFrac, Y: rv.Y}
				} else {
					p0 = ui.Point{X: ru.X + ru.W*outFrac, Y: ru.Y}
					p3 = ui.Point{X: rv.X + rv.W*inFrac, Y: rv.Y + rv.H}
				}
				midY := (p0.Y + p3.Y) * 0.5
				pe.p0 = p0
				pe.c1 = ui.Point{X: p0.X, Y: midY}
				pe.c2 = ui.Point{X: p3.X, Y: midY}
				pe.p3 = p3
				pe.arrowTip = p3
				pe.arrowDirX = 0
				if !reverse {
					pe.arrowDirY = 1
				} else {
					pe.arrowDirY = -1
				}
			} else {
				var p0, p3 ui.Point
				if !reverse {
					p0 = ui.Point{X: ru.X + ru.W, Y: ru.Y + ru.H*outFrac}
					p3 = ui.Point{X: rv.X, Y: rv.Y + rv.H*inFrac}
				} else {
					p0 = ui.Point{X: ru.X, Y: ru.Y + ru.H*outFrac}
					p3 = ui.Point{X: rv.X + rv.W, Y: rv.Y + rv.H*inFrac}
				}
				midX := (p0.X + p3.X) * 0.5
				pe.p0 = p0
				pe.c1 = ui.Point{X: midX, Y: p0.Y}
				pe.c2 = ui.Point{X: midX, Y: p3.Y}
				pe.p3 = p3
				pe.arrowTip = p3
				if !reverse {
					pe.arrowDirX = 1
				} else {
					pe.arrowDirX = -1
				}
				pe.arrowDirY = 0
			}
		}

		// Shorten stroke endpoint slightly so it doesn't poke past the arrowhead tip.
		pe.p3.X -= pe.arrowDirX * 3.5
		pe.p3.Y -= pe.arrowDirY * 3.5

		if e.Label != "" {
			sp := ui.Span{Text: e.Label, Font: fam, Size: labelFontSize}
			lay := ui.ShapeRichTextWith([]ui.Span{sp}, labelFont, ui.TextShape{Width: 140 * scale, Align: ui.Center})
			lw, lh := lay.Size()
			// Re-shape at tight width.
			lay = ui.ShapeRichTextWith([]ui.Span{sp}, labelFont, ui.TextShape{Width: lw + 4, Align: ui.Center})
			lw, lh = lay.Size()
			mid := cubicBezierPoint(pe.p0, pe.c1, pe.c2, pe.arrowTip, 0.5)
			lpadX := 5 * scale
			lpadY := 2 * scale
			pe.labelLay = lay
			pe.label = e.Label
			pe.labelRect = ui.Rect{
				X: mid.X - lw*0.5 - lpadX,
				Y: mid.Y - lh*0.5 - lpadY,
				W: lw + lpadX*2,
				H: lh + lpadY*2,
			}
			pe.labelX = mid.X - lw*0.5
			pe.labelY = mid.Y - lh*0.5
		}

		edges = append(edges, pe)
	}

	return mermaidLayoutResult{
		diagram: &paintedDiagram{
			nodes:         nodes,
			edges:         edges,
			nodeFill:      nodeFill,
			nodeStroke:    nodeStroke,
			nodeText:      pal.Text,
			edgeCol:       edgeCol,
			labelBG:       labelBG,
			labelText:     labelText,
			rectRadius:    rectRadius,
			strokeW:       1.3,
			terminal:      isTerm,
			fontFamily:    fam,
			fontSize:      fontSize,
			labelFontSize: labelFontSize,
		},
		totalW: totalW,
		totalH: totalH,
	}
}

func blendOver(fg, bg ui.Color) ui.Color {
	if fg.A == 255 {
		return fg
	}
	if fg.A == 0 {
		return bg
	}
	a := float32(fg.A) / 255.0
	return mixUIColor(bg, ui.RGB(fg.R, fg.G, fg.B), a)
}

func diagramColorLuma(c ui.Color) float64 {
	return (0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)) / 255.0
}

func cubicBezierPoint(p0, c1, c2, p3 ui.Point, t float32) ui.Point {
	u := 1 - t
	tt := t * t
	uu := u * u
	uuu := uu * u
	ttt := tt * t
	return ui.Point{
		X: uuu*p0.X + 3*uu*t*c1.X + 3*u*tt*c2.X + ttt*p3.X,
		Y: uuu*p0.Y + 3*uu*t*c1.Y + 3*u*tt*c2.Y + ttt*p3.Y,
	}
}

func paintDiagramBlock(p *ui.Painter, b paintedBlock) {
	d := b.diagram
	if d == nil {
		return
	}
	ox, oy := b.x, b.y

	// 1. Draw edges and arrowheads.
	for _, e := range d.edges {
		path := &ui.Path{}
		path.MoveTo(ox+e.p0.X, oy+e.p0.Y)
		path.CubeTo(ox+e.c1.X, oy+e.c1.Y, ox+e.c2.X, oy+e.c2.Y, ox+e.p3.X, oy+e.p3.Y)
		path.Cap(ui.RoundCap).Join(ui.RoundJoin)
		if e.dashed {
			path.Dash(0, 5, 4)
		}
		p.StrokePath(path, d.strokeW, d.edgeCol)

		// Solid triangle arrowhead.
		const arrowLen = float32(8.0)
		const arrowHalfW = float32(4.0)
		dx, dy := e.arrowDirX, e.arrowDirY
		// Perpendicular vector.
		px, py := -dy, dx
		tipX, tipY := ox+e.arrowTip.X, oy+e.arrowTip.Y
		baseX := tipX - dx*arrowLen
		baseY := tipY - dy*arrowLen
		tri := &ui.Path{}
		tri.MoveTo(tipX, tipY)
		tri.LineTo(baseX+px*arrowHalfW, baseY+py*arrowHalfW)
		tri.LineTo(baseX-px*arrowHalfW, baseY-py*arrowHalfW)
		tri.Close()
		p.FillPath(tri, d.edgeCol)
	}

	// 2. Draw edge labels with paper-colored backing so they don't clash with lines.
	for _, e := range d.edges {
		if e.labelLay == nil {
			continue
		}
		lr := ui.Rect{X: ox + e.labelRect.X, Y: oy + e.labelRect.Y, W: e.labelRect.W, H: e.labelRect.H}
		p.Fill(lr, d.labelBG, 3)
		p.TextLayout(e.labelLay, ox+e.labelX, oy+e.labelY, d.labelText)
	}

	// 3. Draw nodes.
	for _, n := range d.nodes {
		r := ui.Rect{X: ox + n.rect.X, Y: oy + n.rect.Y, W: n.rect.W, H: n.rect.H}
		switch n.shape {
		case codepreview.MermaidShapeDiamond:
			cx := r.X + r.W*0.5
			cy := r.Y + r.H*0.5
			dp := &ui.Path{}
			dp.MoveTo(cx, r.Y)
			dp.LineTo(r.X+r.W, cy)
			dp.LineTo(cx, r.Y+r.H)
			dp.LineTo(r.X, cy)
			dp.Close()
			p.FillPath(dp, d.nodeFill)
			p.StrokePath(dp, d.strokeW, d.nodeStroke)

		case codepreview.MermaidShapeCircle:
			cx := r.X + r.W*0.5
			cy := r.Y + r.H*0.5
			rad := float32(math.Min(float64(r.W), float64(r.H))) * 0.5
			cp := &ui.Path{}
			cp.Circle(cx, cy, rad)
			p.FillPath(cp, d.nodeFill)
			p.StrokePath(cp, d.strokeW, d.nodeStroke)

		case codepreview.MermaidShapeRound:
			rad := maxFloat32(d.rectRadius, r.H*0.42)
			if d.terminal {
				rad = 4
			}
			p.Fill(r, d.nodeFill, rad)
			p.Stroke(r, d.nodeStroke, rad, d.strokeW)

		default: // MermaidShapeRect
			p.Fill(r, d.nodeFill, d.rectRadius)
			p.Stroke(r, d.nodeStroke, d.rectRadius, d.strokeW)
		}

		if n.layout != nil {
			p.TextLayout(n.layout, ox+n.textX, oy+n.textY, d.nodeText)
		}
	}
}

// MermaidSVG shares the same graph layout and label escaping as document exports.
func MermaidSVG(code string) string {
	d, w, h, ok := layoutMermaidDiagram(code, 680, monoTheme())
	if !ok {
		return ""
	}
	var out strings.Builder
	writeMermaidSVG(&out, d, w, h, "")
	return out.String()
}

func renderHTMLMermaid(out *strings.Builder, b *model.Block, pageWidth int, pal PaperThemeSpec, legacy bool) bool {
	avail := float32(pageWidth) - pal.PadLeft - pal.PadRight
	if !legacy && pal.Style.Sections != nil {
		avail -= pal.Style.Sections.PadX * 2
	} else if pal.Card != nil {
		avail -= pal.Card.Inset * 2
	}
	if avail < 240 {
		avail = 240
	}

	d, w, h, ok := layoutMermaidDiagram(b.Code, avail, pal)
	if !ok {
		if tbl := mermaidFallbackTable(b.Code); tbl != nil {
			renderHTMLTable(out, tbl, pal, legacy)
			return true
		}
		return false
	}

	out.WriteString(`<div class="mermaid-diagram" style="margin:16px 0">`)
	writeMermaidSVG(out, d, w, h, ` style="max-width:100%;height:auto;display:block;margin:0 auto"`)
	out.WriteString("</div>\n")
	return true
}

func writeMermaidSVG(out *strings.Builder, d *paintedDiagram, w, h float32, style string) {
	edgeCol := uiColorCSS(d.edgeCol)
	nodeFill := uiColorCSS(d.nodeFill)
	nodeStroke := uiColorCSS(d.nodeStroke)
	nodeText := uiColorCSS(d.nodeText)
	labelBG := uiColorCSS(d.labelBG)
	labelText := uiColorCSS(d.labelText)
	fontFam := escapeAttrValue(htmlFontStack(d.fontFamily))

	out.WriteString(fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %.1f %.1f" width="%.1f"%s role="img">`,
		w, h, w, style,
	))

	// 1. Edges and arrowheads.
	const arrowLen = float32(8.0)
	const arrowHalfW = float32(4.0)
	for _, e := range d.edges {
		dash := ""
		if e.dashed {
			dash = ` stroke-dasharray="5 4"`
		}
		out.WriteString(fmt.Sprintf(
			`<path d="M %.1f %.1f C %.1f %.1f %.1f %.1f %.1f %.1f" fill="none" stroke="%s" stroke-width="%.1f" stroke-linecap="round" stroke-linejoin="round"%s/>`,
			e.p0.X, e.p0.Y, e.c1.X, e.c1.Y, e.c2.X, e.c2.Y, e.p3.X, e.p3.Y, edgeCol, d.strokeW, dash,
		))
		dx, dy := e.arrowDirX, e.arrowDirY
		px, py := -dy, dx
		tipX, tipY := e.arrowTip.X, e.arrowTip.Y
		baseX := tipX - dx*arrowLen
		baseY := tipY - dy*arrowLen
		out.WriteString(fmt.Sprintf(
			`<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s"/>`,
			tipX, tipY,
			baseX+px*arrowHalfW, baseY+py*arrowHalfW,
			baseX-px*arrowHalfW, baseY-py*arrowHalfW,
			edgeCol,
		))
	}

	// 2. Edge labels.
	for _, e := range d.edges {
		if e.label == "" {
			continue
		}
		lr := e.labelRect
		out.WriteString(fmt.Sprintf(
			`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="%s"/>`,
			lr.X, lr.Y, lr.W, lr.H, labelBG,
		))
		writeSVGCenteredText(out, e.label, lr.X+lr.W*0.5, lr.Y+lr.H*0.5, fontFam, d.labelFontSize, 400, labelText)
	}

	// 3. Nodes.
	for _, n := range d.nodes {
		r := n.rect
		cx := r.X + r.W*0.5
		cy := r.Y + r.H*0.5
		switch n.shape {
		case codepreview.MermaidShapeDiamond:
			out.WriteString(fmt.Sprintf(
				`<polygon points="%.1f,%.1f %.1f,%.1f %.1f,%.1f %.1f,%.1f" fill="%s" stroke="%s" stroke-width="%.1f" stroke-linejoin="round"/>`,
				cx, r.Y, r.X+r.W, cy, cx, r.Y+r.H, r.X, cy,
				nodeFill, nodeStroke, d.strokeW,
			))
		case codepreview.MermaidShapeCircle:
			rad := float32(math.Min(float64(r.W), float64(r.H))) * 0.5
			out.WriteString(fmt.Sprintf(
				`<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`,
				cx, cy, rad, nodeFill, nodeStroke, d.strokeW,
			))
		case codepreview.MermaidShapeRound:
			rad := maxFloat32(d.rectRadius, r.H*0.42)
			if d.terminal {
				rad = 4
			}
			out.WriteString(fmt.Sprintf(
				`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" ry="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`,
				r.X, r.Y, r.W, r.H, rad, rad, nodeFill, nodeStroke, d.strokeW,
			))
		default:
			out.WriteString(fmt.Sprintf(
				`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" ry="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`,
				r.X, r.Y, r.W, r.H, d.rectRadius, d.rectRadius, nodeFill, nodeStroke, d.strokeW,
			))
		}
		if n.label != "" {
			writeSVGCenteredText(out, n.label, cx, cy, fontFam, d.fontSize, 500, nodeText)
		}
	}

	out.WriteString("</svg>")
}

func writeSVGCenteredText(out *strings.Builder, text string, cx, cy float32, fontFam string, fontSize float32, weight int, fill string) {
	lines := strings.Split(text, "\n")
	if len(lines) == 1 {
		out.WriteString(fmt.Sprintf(
			`<text x="%.1f" y="%.1f" text-anchor="middle" dominant-baseline="central" font-family="%s" font-size="%.1f" font-weight="%d" fill="%s">%s</text>`,
			cx, cy, fontFam, fontSize, weight, fill, escapeHTMLText(text),
		))
		return
	}
	lineH := fontSize * 1.3
	startY := cy - float32(len(lines)-1)*lineH*0.5
	out.WriteString(fmt.Sprintf(
		`<text x="%.1f" text-anchor="middle" dominant-baseline="central" font-family="%s" font-size="%.1f" font-weight="%d" fill="%s">`,
		cx, fontFam, fontSize, weight, fill,
	))
	for i, line := range lines {
		out.WriteString(fmt.Sprintf(`<tspan x="%.1f" y="%.1f">%s</tspan>`, cx, startY+float32(i)*lineH, escapeHTMLText(line)))
	}
	out.WriteString(`</text>`)
}

// MermaidTopology is the same acyclic ordering used by exports. The editor
// retains its own native routing/appearance without a second graph parser.
func MermaidTopology(g codepreview.MermaidGraph) (layers [][]int, layerOf []int, backEdges []bool) {
	t := computeMermaidLayers(g)
	return t.layers, t.layerOf, t.isBack
}
