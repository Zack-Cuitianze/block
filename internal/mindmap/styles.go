package mindmap

import (
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// The zero value keeps existing maps multicoloured and annotation-free.
type mapLook uint8

const (
	rainbowLook mapLook = iota
	businessLook
	minimalLook
	morandiLook // Retain the persisted ID of the former hand-drawn theme.
	pillLook
	chartLook
)
const (
	plainPreset    = 8
	softPreset     = 9
	softLeafPreset = 10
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
	case morandiLook:
		switch n.Depth {
		case 0:
			return 2
		case 1:
			return softPreset
		default:
			return softLeafPreset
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
		case morandiLook:
			// Dusty blue, sage, rose, ochre, lilac and teal. Blend with
			// the current skin's neutral ink to keep both modes legible.
			order := [...]int{0, 2, 4, 3, 5, 1}
			return palette[order[n.Branch%len(order)]].Mix(pal.TextSecondary, .46)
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
	case morandiLook:
		return width * .86
	case chartLook:
		return width * .78
	case pillLook:
		return width * 1.18
	}
	return width
}

// Screen, hover hit testing and miniatures use the same branch geometry.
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
	if look == pillLook && !primary {
		pts := buf[:0]
		for i := 0; i <= 31; i++ {
			t := float32(i) / 31
			mid := (x0 + endX) / 2
			x := cubicBezier1D(x0, mid, mid, endX, t)
			y := lerpFloat32(y0, y1, t*t*(3-2*t))
			pts = append(pts, [2]float32{x, y})
		}
		if endX != x1 {
			pts = append(pts, [2]float32{x1, y1})
		}
		return pts
	}
	return branchPoints(buf, x0, y0, x1, y1, z, primary, look != minimalLook, abs32(endX-x1))
}
