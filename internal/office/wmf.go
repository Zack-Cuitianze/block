package office

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
	"golang.org/x/text/encoding/charmap"
)

// MetafilePreview draws common WMF records in memory. The package retains
// the original vector data. Never pass escapes or printer commands to the OS.
func MetafilePreview(data []byte) image.Image {
	if len(data) < 18 || len(data) > 8<<20 {
		return nil
	}
	w := &wmfCanvas{work: 64 << 20}
	if binary.LittleEndian.Uint32(data) == 0x9ac6cdd7 {
		if len(data) < 40 {
			return nil
		}
		w.origin = wmfPoint(data[6:])
		w.extent = wmfPoint(data[10:]).Sub(w.origin)
		data = data[22:]
	}
	if wmfInt(data[2:]) != 9 || (wmfInt(data) != 1 && wmfInt(data) != 2) {
		return nil
	}
	size := int64(binary.LittleEndian.Uint32(data[6:])) * 2
	if size < 24 || size > int64(len(data)) {
		return nil
	}
	w.pen = wmfObject{ink: color.RGBA{A: 255}}
	w.brush = wmfObject{ink: color.RGBA{255, 255, 255, 255}}
	w.text = color.RGBA{A: 255}
	data = data[18:size]
	for i := 0; i < 65536 && len(data) >= 6; i++ {
		n := int64(binary.LittleEndian.Uint32(data)) * 2
		kind := binary.LittleEndian.Uint16(data[4:])
		if n < 6 || n > int64(len(data)) {
			return nil
		}
		if kind == 0 {
			if w.drawn && w.work >= 0 {
				return w.img
			}
			return nil
		}
		if !w.record(kind, data[6:n]) || w.work < 0 {
			return nil
		}
		data = data[n:]
	}
	return nil
}

type wmfObject struct {
	kind uint16
	ink  color.RGBA
	size int
}
type wmfState struct {
	origin, extent, pos image.Point
	pen, brush, face    wmfObject
	text                color.RGBA
	align               int
}
type wmfCanvas struct {
	wmfState
	stack   []wmfState
	handles []wmfObject
	img     *image.RGBA
	mask    vector.Rasterizer
	work    int
	drawn   bool
}

func wmfInt(b []byte) int           { return int(int16(binary.LittleEndian.Uint16(b))) }
func wmfPoint(b []byte) image.Point { return image.Pt(wmfInt(b), wmfInt(b[2:])) }
func wmfColor(b []byte) color.RGBA  { return color.RGBA{b[0], b[1], b[2], 255} }

func (w *wmfCanvas) record(kind uint16, b []byte) bool {
	switch kind {
	case 0x001e: // SaveDC, RestoreDC
		if len(w.stack) >= 64 {
			return false
		}
		w.stack = append(w.stack, w.wmfState)
	case 0x0127:
		if len(b) < 2 {
			return false
		}
		i := wmfInt(b)
		if i < 0 {
			i += len(w.stack)
		} else {
			i--
		}
		if i >= 0 && i < len(w.stack) {
			w.wmfState = w.stack[i]
			w.stack = w.stack[:i]
		}
	case 0x020b, 0x020c, 0x0214, 0x0213:
		if len(b) < 4 {
			return false
		}
		p := image.Pt(wmfInt(b[2:]), wmfInt(b))
		switch kind {
		case 0x020b:
			w.origin = p
		case 0x020c:
			w.extent = p
		case 0x0213:
			w.path([]image.Point{w.pos, p}, false)
			fallthrough
		case 0x0214:
			w.pos = p
		}
	case 0x0209:
		if len(b) < 4 {
			return false
		}
		w.text = wmfColor(b)
	case 0x012e:
		if len(b) < 2 {
			return false
		}
		w.align = wmfInt(b)
	case 0x02fa, 0x02fb, 0x02fc, 0x00f7, 0x01f9, 0x0142, 0x06ff:
		// Keep the object indices even for unsupported brushes and palettes.
		o := wmfObject{kind: kind}
		switch kind {
		case 0x02fa:
			if len(b) < 10 {
				return false
			}
			if wmfInt(b)&15 != 5 {
				o.ink = wmfColor(b[6:])
				o.size = wmfInt(b[2:])
			}
		case 0x02fc:
			if len(b) < 6 {
				return false
			}
			if wmfInt(b) != 1 {
				o.ink = wmfColor(b[2:])
			}
		case 0x02fb:
			if len(b) < 2 {
				return false
			}
			o.size = wmfInt(b)
		}
		for i, h := range w.handles {
			if h.kind == 0 {
				w.handles[i] = o
				return true
			}
		}
		if len(w.handles) >= 1024 {
			return false
		}
		w.handles = append(w.handles, o)
	case 0x012d, 0x01f0:
		if len(b) < 2 {
			return false
		}
		id := wmfInt(b)
		if id < 0 || id >= len(w.handles) {
			return true
		}
		o := w.handles[id]
		if kind == 0x01f0 {
			w.handles[id] = wmfObject{}
			break
		}
		switch o.kind {
		case 0x02fa:
			w.pen = o
		case 0x02fb:
			w.face = o
		case 0x02fc:
			w.brush = o
		}
	case 0x0324, 0x0325: // Polygon, Polyline
		if len(b) < 2 {
			return false
		}
		n := int(binary.LittleEndian.Uint16(b))
		if n > (len(b)-2)/4 {
			return false
		}
		ps := make([]image.Point, n)
		for i := range ps {
			ps[i] = wmfPoint(b[2+4*i:])
		}
		w.path(ps, kind == 0x0324)
	case 0x041b, 0x0418: // Rectangle, Ellipse
		if len(b) < 8 {
			return false
		}
		x, y, r, d := wmfInt(b[6:]), wmfInt(b[4:]), wmfInt(b[2:]), wmfInt(b)
		if kind == 0x041b {
			w.path([]image.Point{{x, y}, {r, y}, {r, d}, {x, d}}, true)
		} else {
			ps := make([]image.Point, 48)
			for i := range ps {
				sn, cs := math.Sincos(float64(i) * 2 * math.Pi / float64(len(ps)))
				ps[i] = image.Pt((x+r+int(cs*float64(r-x)))/2, (y+d+int(sn*float64(d-y)))/2)
			}
			w.path(ps, true)
		}
	case 0x0a32:
		return w.extText(b)
	}
	return true
}

func (w *wmfCanvas) prepare() bool {
	if w.extent.X == 0 || w.extent.Y == 0 {
		return false
	}
	if w.img == nil {
		x, y := math.Abs(float64(w.extent.X)), math.Abs(float64(w.extent.Y))
		scale := 1280 / max(x, y)
		w.img = image.NewRGBA(image.Rect(0, 0, max(1, int(math.Round(x*scale))), max(1, int(math.Round(y*scale)))))
	}
	return true
}

func (w *wmfCanvas) point(p image.Point) image.Point {
	d := w.img.Bounds().Size()
	a := p.Sub(w.origin)
	return image.Pt(max(-2*d.X, min(3*d.X, a.X*d.X/w.extent.X)), max(-2*d.Y, min(3*d.Y, a.Y*d.Y/w.extent.Y)))
}
func (w *wmfCanvas) path(ps []image.Point, closed bool) {
	if len(ps) < 2 || !w.prepare() {
		return
	}
	w.work -= 32 * len(ps)
	r := image.Rectangle{}
	for i, p := range ps {
		p = w.point(p)
		ps[i] = p
		r = r.Union(image.Rectangle{Min: p, Max: p.Add(image.Pt(1, 1))})
	}
	radius := min(24, max(0.6, math.Abs(float64(w.pen.size)*float64(w.img.Rect.Dx())/float64(w.extent.X))/2))
	r = r.Inset(-int(math.Ceil(radius))).Intersect(w.img.Rect)
	if r.Empty() {
		return
	}
	w.work -= r.Dx() * r.Dy() * 2
	if w.work < 0 {
		return
	}
	z := &w.mask
	if closed && w.brush.ink.A > 0 {
		z.Reset(r.Dx(), r.Dy())
		for i, p := range ps {
			a := p.Sub(r.Min)
			if i == 0 {
				z.MoveTo(float32(a.X), float32(a.Y))
			} else {
				z.LineTo(float32(a.X), float32(a.Y))
			}
		}
		z.ClosePath()
		z.Draw(w.img, r, image.NewUniform(w.brush.ink), image.Point{})
		w.drawn = true
	}
	if w.pen.ink.A == 0 {
		return
	}
	z.Reset(r.Dx(), r.Dy())
	for i, p := range ps {
		if i == 0 && !closed {
			continue
		}
		a, b := ps[(i+len(ps)-1)%len(ps)].Sub(r.Min), p.Sub(r.Min)
		dx, dy := float64(b.X-a.X), float64(b.Y-a.Y)
		length := math.Hypot(dx, dy)
		if length == 0 {
			continue
		}
		w.work -= int(length)
		if w.work < 0 {
			return
		}
		nx, ny := float32(-dy*radius/length), float32(dx*radius/length)
		z.MoveTo(float32(a.X)+nx, float32(a.Y)+ny)
		z.LineTo(float32(b.X)+nx, float32(b.Y)+ny)
		z.LineTo(float32(b.X)-nx, float32(b.Y)-ny)
		z.LineTo(float32(a.X)-nx, float32(a.Y)-ny)
		z.ClosePath()
	}
	z.Draw(w.img, r, image.NewUniform(w.pen.ink), image.Point{})
	w.drawn = true
}

var wmfFont = sync.OnceValue(func() *opentype.Font {
	f, _ := opentype.Parse(goregular.TTF)
	return f
})

func (w *wmfCanvas) extText(b []byte) bool {
	if len(b) < 8 {
		return false
	}
	y, x, n, flags := wmfInt(b), wmfInt(b[2:]), wmfInt(b[4:]), wmfInt(b[6:])
	start := 8
	if flags&6 != 0 {
		start += 8
	}
	if n < 0 || start+n > len(b) {
		return false
	}
	if n == 0 || !w.prepare() || wmfFont() == nil {
		return true
	}
	size := min(192, max(5, math.Abs(float64(w.face.size)*float64(w.img.Rect.Dy())/float64(w.extent.Y))))
	w.work -= max(4096, n*int(size*size))
	if w.work < 0 {
		return false
	}
	face, err := opentype.NewFace(wmfFont(), &opentype.FaceOptions{Size: size, DPI: 72})
	if err != nil {
		return true
	}
	defer face.Close()
	str, _ := charmap.Windows1252.NewDecoder().String(string(b[start : start+n]))
	p := w.point(image.Pt(x, y))
	d := font.Drawer{Dst: w.img, Src: image.NewUniform(w.text), Face: face, Dot: fixed.P(p.X, p.Y)}
	switch w.align & 6 {
	case 2:
		d.Dot.X -= d.MeasureString(str)
	case 6:
		d.Dot.X -= d.MeasureString(str) / 2
	}
	switch w.align & 24 {
	case 0:
		d.Dot.Y += face.Metrics().Ascent
	case 8:
		d.Dot.Y -= face.Metrics().Descent
	}
	spacing := start + n + n%2
	if len(b)-spacing >= 2*n && w.align&6 == 0 {
		for _, r := range str {
			d.Dot.X = fixed.I(w.point(image.Pt(x, y)).X)
			d.DrawString(string(r))
			x += wmfInt(b[spacing:])
			spacing += 2
		}
	} else {
		d.DrawString(str)
	}
	w.drawn = true
	return true
}
