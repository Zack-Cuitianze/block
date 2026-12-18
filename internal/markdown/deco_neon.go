package markdown

import (
	"fmt"

	"block/internal/model"

	"github.com/egoist/mygo/ui"
)

type neonDecoData struct {
	liveLay   *ui.TextLayout
	liveW     float32
	liveH     float32
	liveX     float32
	liveY     float32
	imgBadges []neonImgBadge
}

type neonImgBadge struct {
	dst ui.Rect
	lay *ui.TextLayout
	w   float32
	h   float32
}

func init() {
	registerThemeDeco(model.ExportThemeNeon, themeDeco{
		Scene: neonBuildDeco,
		Under: neonPaintUnder,
		Over:  neonPaintOver,
	})
}

func neonBuildDeco(sc *exportScene) {
	f := ui.Font{Family: fontMono, Size: 10.5, Weight: 600, LineHeight: 1.2}
	liveLay := ui.ShapeRichTextWith([]ui.Span{{
		Text: "LIVE", Font: fontMono, Size: 10.5, Weight: 600, LetterSpacing: 2.0,
	}}, f, ui.TextShape{Width: 80})
	lw, lh := liveLay.Size()
	pillW := lw + 26
	pillH := lh + 8

	var liveX, liveY float32
	if sc.title.present {
		liveX = sc.title.x + sc.title.w - pillW
		liveY = maxFloat32(sc.title.y-pillH-10, 18)
	} else if sc.cardRect.W > 0 {
		liveX = sc.cardRect.X + sc.cardRect.W - pillW
		liveY = maxFloat32(sc.cardRect.Y-pillH-10, 14)
	} else {
		liveX = sc.marginLeft + sc.contentWidth - pillW
		liveY = 18
	}

	d := &neonDecoData{
		liveLay: liveLay,
		liveW:   pillW,
		liveH:   pillH,
		liveX:   liveX,
		liveY:   liveY,
	}

	bf := ui.Font{Family: fontMono, Size: 10, Weight: 600, LineHeight: 1.2}
	imgIdx := 0
	for i := range sc.blocks {
		b := &sc.blocks[i]
		if b.kind != model.BlockImage || b.img == nil || (b.img.bitmap == nil && b.img.paintMap == nil) {
			continue
		}
		imgIdx++
		label := fmt.Sprintf("IMG_%02d", imgIdx)
		lay := ui.ShapeRichTextWith([]ui.Span{{
			Text: label, Font: fontMono, Size: 10, Weight: 600, LetterSpacing: 1.4,
		}}, bf, ui.TextShape{Width: 120})
		bw, bh := lay.Size()
		d.imgBadges = append(d.imgBadges, neonImgBadge{
			dst: b.img.dst,
			lay: lay,
			w:   bw + 14,
			h:   bh + 6,
		})
	}
	sc.deco = d
}

func neonPaintUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	pink := rgbHex(0xff3d8b)
	cyan := rgbHex(0x7dd3fc)

	// Top subtle perspective grid fading downward (y = 0..170)
	topH := float32(170)
	if inBand(0, topH, from, to, 8) {
		neonPaintPerspectiveGrid(p, sc.width, 0, topH, true, pink)
	}

	// Bottom synthwave perspective ground grid fading upward
	botH := float32(200)
	botY0 := sc.height - botH
	if botY0 < 0 {
		botY0 = 0
		botH = sc.height
	}
	if inBand(botY0, sc.height, from, to, 8) {
		neonPaintPerspectiveGrid(p, sc.width, botY0, botH, false, pink)
	}

	// Gradient accent bar under the title
	if sc.title.present {
		barY := sc.title.textY + sc.title.h + 14
		if inBand(barY-6, barY+8, from, to, 8) {
			// As long as the title text, like every rule under a heading.
			barW := float32(0)
			if sc.title.layout != nil {
				for _, ln := range sc.title.layout.Lines() {
					barW = maxFloat32(barW, ln.Rect.X+ln.Rect.W)
				}
			}
			barW = minFloat32(maxFloat32(barW, 48), sc.title.w)
			p.FillGradient(ui.Rect{X: sc.title.x, Y: barY - 2, W: barW, H: 6}, ui.LinearGradient{
				Angle: 90,
				From:  pink.Alpha(0.28),
				To:    cyan.Alpha(0.18),
			}, 3)
			p.FillGradient(ui.Rect{X: sc.title.x, Y: barY, W: barW, H: 2}, ui.LinearGradient{
				Angle: 90,
				From:  pink,
				To:    cyan,
			}, 1)
		}
	}
}

// neonPaintPerspectiveGrid draws a faint synthwave vanishing-point grid.
// When topDown is true, lines fade out downward from y0; otherwise they fade out upward toward y0.
func neonPaintPerspectiveGrid(p *ui.Painter, width, y0, h float32, topDown bool, col ui.Color) {
	if h <= 10 || width <= 0 {
		return
	}
	cx := width * 0.5
	// Horizontal lines with perspective spacing
	const rows = 8
	for i := 1; i <= rows; i++ {
		t := float32(i) / float32(rows)
		// Quadratic spacing for perspective depth
		var y, alpha float32
		if topDown {
			y = y0 + (1-t*t)*h
			alpha = 0.03 + 0.11*t
		} else {
			y = y0 + (t*t)*h
			alpha = 0.02 + 0.13*t
		}
		p.Line(0, y, width, y, 0.8, col.Alpha(alpha))
	}
	// Converging radial lines
	const cols = 12
	for i := -cols; i <= cols; i++ {
		frac := float32(i) / float32(cols)
		nearX := cx + frac*width*1.35
		farX := cx + frac*width*0.32
		if topDown {
			p.Line(nearX, y0, farX, y0+h, 0.75, col.Alpha(0.08))
		} else {
			p.Line(farX, y0, nearX, y0+h, 0.75, col.Alpha(0.09))
		}
	}
}

func neonPaintOver(p *ui.Painter, sc *exportScene, from, to float32) {
	d, ok := sc.deco.(*neonDecoData)
	if !ok || d == nil {
		return
	}
	pink := rgbHex(0xff3d8b)
	cyan := rgbHex(0x7dd3fc)

	// 1. LIVE pill badge
	if d.liveLay != nil && inBand(d.liveY, d.liveY+d.liveH, from, to, 12) {
		pill := ui.Rect{X: d.liveX, Y: d.liveY, W: d.liveW, H: d.liveH}
		p.Fill(pill, rgbaHex(0x0d0c14, 0.78), d.liveH*0.5)
		p.Stroke(pill, pink.Alpha(0.65), d.liveH*0.5, 1)
		dotCX := d.liveX + 11
		dotCY := d.liveY + d.liveH*0.5
		// Glowing halo + core dot
		p.Fill(ui.Rect{X: dotCX - 6, Y: dotCY - 6, W: 12, H: 12}, pink.Alpha(0.28), 6)
		p.Fill(ui.Rect{X: dotCX - 3, Y: dotCY - 3, W: 6, H: 6}, pink, 3)
		p.TextLayout(d.liveLay, d.liveX+19, d.liveY+4, rgbHex(0xff6aa6))
	}

	// 2. Four HUD L-shaped glowing corner brackets on the body card
	if sc.cardRect.W > 0 {
		cr := sc.cardRect
		arm := float32(18)
		// Top-left (cyan)
		if inBand(cr.Y-4, cr.Y+arm+4, from, to, 8) {
			neonCorner(p, cr.X, cr.Y, arm, arm, cyan)
			neonCorner(p, cr.X+cr.W, cr.Y, -arm, arm, pink)
		}
		// Bottom-left (pink) & Bottom-right (cyan)
		botY := cr.Y + cr.H
		if inBand(botY-arm-4, botY+4, from, to, 8) {
			neonCorner(p, cr.X, botY, arm, -arm, pink)
			neonCorner(p, cr.X+cr.W, botY, -arm, -arm, cyan)
		}
	}

	// 3. Image glowing border + top-left IMG_01 badge
	for _, ib := range d.imgBadges {
		if !inBand(ib.dst.Y, ib.dst.Y+ib.dst.H, from, to, 12) {
			continue
		}
		// Soft outer glow frame
		p.Stroke(ui.Rect{X: ib.dst.X - 1, Y: ib.dst.Y - 1, W: ib.dst.W + 2, H: ib.dst.H + 2}, cyan.Alpha(0.24), 9, 3.5)
		p.Stroke(ib.dst, cyan.Alpha(0.65), 8, 1)
		// Top-left IMG_01 badge
		bx := ib.dst.X + 10
		by := ib.dst.Y + 10
		badge := ui.Rect{X: bx, Y: by, W: ib.w, H: ib.h}
		p.Fill(badge, rgbaHex(0x0d0c14, 0.82), 4)
		p.Stroke(badge, cyan.Alpha(0.6), 4, 1)
		p.TextLayout(ib.lay, bx+7, by+3, cyan)
	}
}

func neonCorner(p *ui.Painter, x, y, dx, dy float32, col ui.Color) {
	// Outer soft glow
	p.Line(x, y, x+dx, y, 4.5, col.Alpha(0.26))
	p.Line(x, y, x, y+dy, 4.5, col.Alpha(0.26))
	// Crisp neon core
	p.Line(x, y, x+dx, y, 2, col)
	p.Line(x, y, x, y+dy, 2, col)
}
