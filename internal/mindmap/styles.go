package mindmap

import (
	"fmt"
	"math"

	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// The zero value keeps existing maps multicoloured and annotation-free.
type mapLook uint8

const (
	rainbowLook mapLook = iota
	businessLook
	minimalLook
	sketchLook
	pillLook
	chartLook
)
const (
	plainPreset  = 8
	sketchPreset = 9
)

func (n *Node) paintLook(preview *mapLook) mapLook {
	if preview != nil {
		return *preview
	}
	return n.layoutLook
}

func sheetLook(root *Node) mapLook {
	if topic := FirstTopic(root); topic != nil && topic.Decor.Look <= chartLook {
		return topic.Decor.Look
	}
	return rainbowLook
}

func (look mapLook) preset(n *Node) int {
	if n.Decor.Style != 0 {
		return n.Decor.Style
	}
	if n.Depth == 0 && n.Decor.Tone > 0 {
		return 4
	}
	switch look {
	case businessLook:
		if n.Depth == 0 {
			return 2
		}
		if n.Depth == 1 {
			return 1
		}
	case minimalLook:
		return plainPreset
	case sketchLook:
		if n.Depth <= 1 {
			return sketchPreset
		}
	case pillLook:
		if n.Depth < 2 {
			return 4
		}
		return 6
	case chartLook:
		if n.Depth == 0 {
			return 5
		}
		return 7
	}
	return 0
}
func (look mapLook) color(n *Node, pal theme.Palette) ui.Color {
	palette := pal.MindMapBranchColors()
	if !n.customTone {
		switch look {
		case businessLook:
			return palette[0]
		case minimalLook:
			return pal.TextSecondary
		case chartLook:
			if n.Depth == 0 {
				return pal.Accent
			}
			return pal.TextSecondary.Mix(pal.Accent, .35)
		case sketchLook:
			return palette[n.Branch%len(palette)].Mix(pal.Text, .24)
		}
	}
	return palette[n.Branch%len(palette)]
}
func (look mapLook) dark(n *Node) bool {
	style := look.preset(n)
	return n.Depth == 0 && style == 0 || solidPreset(style)
}
func (look mapLook) weight(width float32) float32 {
	switch look {
	case minimalLook:
		return width * .62
	case chartLook:
		return width * .78
	case pillLook:
		return width * 1.18
	}
	return width
}

// Rounded geometry is shared with the full canvas. The sketched stroke has
// deterministic, tapered offsets so panning never changes its outline.
func (look mapLook) points(buf *[33][2]float32, x0, y0, x1, y1, z float32, primary bool, inset float32) [][2]float32 {
	if abs32(x1-x0) < .01 || abs32(y1-y0) < .01 {
		return append(buf[:0], [2]float32{x0, y0}, [2]float32{x1, y1})
	}
	endX := x1
	if inset > 0 {
		pad := min((inset+4)*z, abs32(x1-x0)*.9)
		if x1 < x0 {
			pad = -pad
		}
		endX -= pad
	}
	if look == chartLook {
		mid := (x0 + endX) / 2
		return append(buf[:0], [2]float32{x0, y0}, [2]float32{mid, y0}, [2]float32{mid, y1}, [2]float32{x1, y1})
	}
	if look == sketchLook || look == pillLook && !primary {
		pts := buf[:0]
		for i := 0; i <= 31; i++ {
			t := float32(i) / 31
			mid := (x0 + endX) / 2
			x := cubicBezier1D(x0, mid, mid, endX, t)
			y := lerpFloat32(y0, y1, t*t*(3-2*t))
			if look == sketchLook {
				wiggle := float32(math.Sin(float64(t)*math.Pi*3)) * z * 4 * t * (1 - t)
				x += wiggle * .65
				y += wiggle
			}
			pts = append(pts, [2]float32{x, y})
		}
		if endX != x1 {
			pts = append(pts, [2]float32{x1, y1})
		}
		return pts
	}
	return branchPoints(buf, x0, y0, x1, y1, z, primary, look != minimalLook, abs32(endX-x1))
}

func (st *BlockState) openLooks(anchor ui.Rect, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	if st.EditingID != 0 {
		st.finishEdit(true, cb)
	}
	st.resetTools()
	st.ExportMenuOpen = false
	st.anchor = anchor
	st.popup = "looks"
}

func (st *BlockState) applyLook(c *ui.Context, look mapLook, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	topics := Topics(st.Root)
	changed := false
	for _, n := range topics {
		if peer, ok := st.lockedByPeer(n.ID); ok {
			st.notifyNodeLocked(c.Now(), peer)
			return
		}
		changed = changed || n.Decor.Look != look
	}
	if changed {
		st.pushUndo()
		for _, n := range topics {
			n.Decor.Look = look
		}
		st.commitChange(cb)
	}
}

func (st *BlockState) renderLooks(c *ui.Context, id string, cb Callbacks, closePanel func()) {
	pal := theme.Ocean()
	current := sheetLook(st.Root)
	names := [...]string{theme.Tr("彩虹", "Rainbow"), theme.Tr("经典商务", "Business"), theme.Tr("极简", "Minimal"), theme.Tr("手绘", "Sketch"), theme.Tr("胶囊", "Capsule"), theme.Tr("结构图", "Structure")}
	order := [...]mapLook{businessLook, minimalLook, rainbowLook, sketchLook, pillLook, chartLook}
	width := bui.MenuPx(318)
	spec := bui.PlaceBelow(st.anchor).InCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{ID: id + "-looks", Spec: spec, Width: width, EstHeight: bui.MenuPx(350), Focusable: true, OnClose: closePanel}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		var preview *mapLook
		panel.HandleInput(swallowScroll)
		panel.Children(func() {
			scroll := bui.Scroll(c.Key(id+"-looks-scroll"), &st.lookScroll).FillWidth().MaxHeight(layout.InnerMaxHeight)
			containListScroll(scroll, &st.lookScroll)
			scroll.Children(func() {
				ui.Column(c).FillWidth().Padding(bui.MenuPx(theme.Space8)).Gap(bui.MenuPx(theme.Space6)).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, theme.Tr("导图风格", "Map style")).FontSize(bui.MenuPx(theme.FontBody)).FontWeight(theme.WeightTitle).TextColor(pal.Text)
						if st.mapButton(c, id+"-looks-close", icons.Close, theme.Tr("关闭", "Close"), false).Clicked() {
							closePanel()
						}
					})
					for row := 0; row < 3; row++ {
						ui.Row(c).FillWidth().Gap(bui.MenuPx(theme.Space6)).Children(func() {
							for _, kind := range order[row*2 : row*2+2] {
								look := kind
								btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-look-%d", id, look))).Width(0).MinWidth(0).Grow(1).Height(bui.MenuPx(90)).Radius(bui.MenuPx(theme.RadiusMD)).Cursor(ui.CursorPointer).Label(names[look])
								btn.Background(pal.CodeBG)
								if current == look {
									btn.Background(pal.Paper.Mix(pal.Accent, .07)).Border(1, pal.Accent)
								}
								if btn.Hovered() {
									preview = &look
									if look != current {
										btn.Background(pal.Hover)
									}
								}
								btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
									drawLookSample(p, r, look, pal)
									span := ui.Span{Text: names[look], Size: theme.FontSmall * r.H / 90, Weight: theme.WeightControl, Color: pal.Text}
									tw, th := p.MeasureText(0, span)
									p.RichText(r.X+(r.W-tw)/2, r.Y+r.H*.84-th/2, 0, span)
								})
								if btn.Clicked() {
									st.applyLook(c, look, cb)
									closePanel()
								}
							}
						})
					}
				})
			})
		})
		if st.popup == "looks" {
			if (preview == nil) != (st.previewLook == nil) || preview != nil && st.previewLook != nil && *st.previewLook != *preview {
				st.previewLook = preview
				c.Invalidate()
			}
		}
	})
}

// Miniatures use the same line, colour and shape selection as the document.
func drawLookSample(p *ui.Painter, r ui.Rect, look mapLook, pal theme.Palette) {
	z := min(r.W/132, r.H/90)
	cx, cy := r.X+r.W/2, r.Y+33*z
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
	for i := 0; i < 4; i++ {
		dx, dy := float32(1), float32(1)
		if i%2 == 0 {
			dy = -1
		}
		if i >= 2 {
			dx = -1
		}
		x, y := cx+dx*32*z, cy+dy*14*z
		col := look.color(&Node{Depth: 1, Branch: i}, pal)
		drawBranch(p, cx+dx*11*z, cy, x-dx*9*z, y, z*.18, true, 1, 1.35*z, col, false, r.Y, r.Y+r.H, look, 0)
		for _, side := range []float32{-1, 1} {
			ey := y + side*5*z
			drawBranch(p, x+dx*9*z, y, cx+dx*51*z, ey, z*.22, false, 1, z, col, false, r.Y, r.Y+r.H, look, 0)
			box(cx+dx*56*z, ey, 10, 6, 2, i)
		}
		box(x, y, 18, 10, 1, i)
	}
	box(cx, cy, 22, 13, 0, 0)
}
