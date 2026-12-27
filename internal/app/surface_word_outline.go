package app

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"strconv"
	"strings"

	"block/internal/office"
	"github.com/egoist/mygo/ui"
)

// The crop is a fraction of the source image, not of the drawing frame.
// Use the same normalized window to paint, test clicks and trace an outline.
func (g wordGraphic) crop() ui.Rect {
	src := g.node.Find("blip").Parent().Child("srcRect")
	inset := func(key string) float32 {
		value, pct := strings.CutSuffix(src.Attr(key), "%")
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		if pct {
			n *= 1000
		}
		return float32(max(-1, min(1, n/100000)))
	}
	x, y := inset("l"), inset("t")
	return ui.Rect{X: x, Y: y, W: max(.01, 1-x-inset("r")), H: max(.01, 1-y-inset("b"))}
}

// A hand-edited wrapping polygon does not necessarily outline the visible
// pixels. Cache one bit per pixel for visible transparent pictures only.
type wordAlpha struct {
	w, h int
	bits []uint64
}

func (m *wordAlpha) ink(x, y int) bool {
	i := y*m.w + x
	return m.bits[i/64]&(1<<uint(i%64)) != 0
}

func (w *wordDocument) pictureAlpha(v *officeView, g wordGraphic) *wordAlpha {
	name := v.pkg.Rel(g.node.Part, g.image)
	if m, ok := w.alpha[name]; ok {
		return m
	}
	if w.alpha == nil {
		w.alpha = make(map[string]*wordAlpha)
	}
	for key := range w.alpha {
		if _, ok := v.images[key]; !ok {
			delete(w.alpha, key)
		}
	}
	m := g.alpha(v.pkg)
	w.alpha[name] = m
	return m
}

func (g wordGraphic) alpha(pkg *office.Package) *wordAlpha {
	if g.image == "" {
		return nil
	}
	raw, err := pkg.Read(pkg.Rel(g.node.Part, g.image))
	if err != nil {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 32768 || cfg.Height > 32768 || int64(cfg.Width)*int64(cfg.Height) > 16<<20 {
		return nil
	}
	bitmap, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	if o, ok := bitmap.(interface{ Opaque() bool }); ok && o.Opaque() {
		return nil
	}
	mask := &wordAlpha{w: cfg.Width, h: cfg.Height, bits: make([]uint64, (cfg.Width*cfg.Height+63)/64)}
	for y := range mask.h {
		for x := range mask.w {
			var ink bool
			switch img := bitmap.(type) {
			case *image.NRGBA:
				ink = img.Pix[y*img.Stride+x*4+3] != 0
			case *image.RGBA:
				ink = img.Pix[y*img.Stride+x*4+3] != 0
			default:
				_, _, _, a := bitmap.At(x, y).RGBA()
				ink = a != 0
			}
			if ink {
				i := y*mask.w + x
				mask.bits[i/64] |= 1 << uint(i%64)
			}
		}
	}
	return mask
}

func (g wordGraphic) outline(pkg *office.Package) wordContour {
	mask := g.alpha(pkg)
	if mask == nil {
		return nil
	}
	// Trace only pixels within a:srcRect. Each tile is occupied if any of
	// its source pixels is visible, including thin strokes.
	const size = 48
	var ink [size][size]bool
	crop := g.crop()
	axis := func(n int, start, length float32) []int {
		count := max(1, min(size, int(float32(n)*length+.5)))
		bounds := make([]int, count+1)
		for i := range bounds {
			x := start + length*float32(i)/float32(count)
			bounds[i] = max(0, min(n, int(x*float32(n)+.5)))
		}
		return bounds
	}
	xs, ys := axis(mask.w, crop.X, crop.W), axis(mask.h, crop.Y, crop.H)
	w, h := len(xs)-1, len(ys)-1
	for j := range h {
		for i := range w {
			for y := ys[j]; y < ys[j+1] && !ink[j][i]; y++ {
				for x := xs[i]; x < xs[i+1]; x++ {
					if mask.ink(x, y) {
						ink[j][i] = true
						break
					}
				}
			}
		}
	}
	// Walk exposed edges clockwise around opaque islands, counterclockwise
	// inside holes. Connect separate cycles with a retraced edge so the
	// single DrawingML path preserves their even/odd fill.
	var edges []image.Point
	next := make(map[image.Point][]image.Point)
	add := func(a, b image.Point) {
		edges = append(edges, a)
		next[a] = append(next[a], b)
	}
	for y, row := range ink {
		for x, filled := range row {
			if !filled {
				continue
			}
			if y == 0 || !ink[y-1][x] {
				add(image.Pt(x, y), image.Pt(x+1, y))
			}
			if x == size-1 || !ink[y][x+1] {
				add(image.Pt(x+1, y), image.Pt(x+1, y+1))
			}
			if y == size-1 || !ink[y+1][x] {
				add(image.Pt(x+1, y+1), image.Pt(x, y+1))
			}
			if x == 0 || !ink[y][x-1] {
				add(image.Pt(x, y+1), image.Pt(x, y))
			}
		}
	}
	var path wordContour
	for _, origin := range edges {
		if len(next[origin]) == 0 {
			continue
		}
		p := origin
		var dir image.Point
		for {
			out := next[p]
			if len(out) == 0 {
				return nil
			}
			q := out[0]
			next[p] = out[1:]
			if q.Sub(p) != dir {
				path = append(path, ui.Point{X: float32(p.X) / float32(w), Y: float32(p.Y) / float32(h)})
				dir = q.Sub(p)
			}
			p = q
			if p == origin {
				break
			}
		}
		path = append(path, ui.Point{X: float32(p.X) / float32(w), Y: float32(p.Y) / float32(h)})
		if path[len(path)-1] != path[0] {
			path = append(path, path[0])
		}
		if len(path) > 2048 {
			return nil
		}
	}
	return path
}
