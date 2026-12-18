package markdown

import (
	"fmt"
	"math"
	"strings"

	"block/internal/model"

	"github.com/egoist/mygo/ui"
)

func init() {
	registerThemeDeco(model.ExportThemeRiso, themeDeco{
		Scene: risoDecoScene,
		Under: risoDecoUnder,
		Block: risoDecoBlock,
		Over:  risoDecoOver,
	})
}

type risoDecoState struct {
	imgIndex  map[int]int // block index -> 0-based image ordinal
	burstLay  *ui.TextLayout
	burstCX   float32
	burstCY   float32
	burstR    float32
	showBurst bool
}

func risoDecoScene(sc *exportScene) {
	st := &risoDecoState{
		imgIndex: make(map[int]int),
	}
	imgN := 0
	for i := range sc.blocks {
		b := &sc.blocks[i]
		if b.kind == model.BlockImage && b.img != nil {
			st.imgIndex[i] = imgN
			imgN++
		}
	}

	if sc.title.present {
		label := ""
		if sc.ai != nil && strings.TrimSpace(sc.ai.Sticker) != "" {
			label = strings.TrimSpace(sc.ai.Sticker)
		} else if sc.vars.stats.images > 0 {
			label = fmt.Sprintf("No.%02d", sc.vars.stats.images)
		} else if d := sc.vars.expand("{date}"); len(d) >= 5 {
			label = d[len(d)-5:]
		}
		if label != "" {
			f := ui.Font{Family: fontMono, Size: 12, Weight: 800, LineHeight: 1.1}
			st.burstLay = ui.ShapeRichTextWith([]ui.Span{{
				Text:   label,
				Font:   fontMono,
				Size:   12,
				Weight: 800,
				Color:  rgbHex(0x1d3fa8),
			}}, f, ui.TextShape{Width: 80})
			st.burstR = 34
			st.burstCX = sc.width - sc.pal.PadRight - st.burstR + 8
			st.burstCY = sc.title.textY + minFloat32(sc.title.h*0.45, 28)
			// Only show if it won't overlap the title's widest line.
			maxRight := sc.title.textX
			for _, ln := range sc.title.layout.Lines() {
				if r := sc.title.textX + ln.Rect.X + ln.Rect.W; r > maxRight {
					maxRight = r
				}
			}
			if st.burstCX-st.burstR > maxRight+12 {
				st.showBurst = true
			}
		}
	}
	sc.deco = st
}

func risoDecoUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	blue := rgbHex(0x1d3fa8)
	pink := rgbHex(0xff5aa8)

	// 1. Top-right halftone dot circle (pink, fading from center to edge).
	paintRisoHalftoneCircle(p, sc.width-16, 18, 96, 9, 2.5, 0.55, rgbaHex(0xff5aa8, 0.42), from, to)

	// 2. Mid-left edge halftone dot circle (blue) on taller pages, kept in the margin.
	if sc.height > 900 {
		cy := sc.height * 0.58
		paintRisoHalftoneCircle(p, 8, cy, 58, 8.5, 2.1, 0.5, rgbaHex(0x1d3fa8, 0.28), from, to)
	}
	_ = blue
	_ = pink
}

func paintRisoHalftoneCircle(p *ui.Painter, cx, cy, radius, step, maxDot, minDot float32, col ui.Color, from, to float32) {
	if !inBand(cy-radius, cy+radius, from, to, 8) {
		return
	}
	for dy := -radius; dy <= radius; dy += step {
		y := cy + dy
		if y+maxDot < from || y-maxDot > to {
			continue
		}
		for dx := -radius; dx <= radius; dx += step {
			dist := float32(math.Hypot(float64(dx), float64(dy)))
			if dist > radius {
				continue
			}
			t := 1 - dist/radius
			r := minDot + (maxDot-minDot)*t
			if r < 0.4 {
				continue
			}
			dot := (&ui.Path{}).Circle(cx+dx, y, r)
			p.FillPath(dot, col)
		}
	}
}

func risoDecoBlock(p *ui.Painter, sc *exportScene, b *paintedBlock) bool {
	blue := rgbHex(0x1d3fa8)
	pink := rgbHex(0xff5aa8)
	st, _ := sc.deco.(*risoDecoState)

	switch b.kind {
	case model.BlockImage:
		if b.img == nil || b.frame.W <= 0 {
			return false
		}
		// Find ordinal for alternating pink / blue solid offset backing.
		ord := 0
		if st != nil {
			for idx, o := range st.imgIndex {
				if idx < len(sc.blocks) && sc.blocks[idx].y == b.y && sc.blocks[idx].x == b.x {
					ord = o
					break
				}
			}
		}
		backCol := pink
		if ord%2 == 1 {
			backCol = blue
		}
		f := b.frame
		p.Fill(ui.Rect{X: f.X + 8, Y: f.Y + 8, W: f.W, H: f.H}, backCol, 0)
		// Draw the figure itself with crisp blue border (no duplicate stroke offset).
		cp := *b
		cp.imgOffset = 0
		paintFigure(p, cp)
		return true

	case model.BlockQuote:
		// Solid blue offset shadow behind the pink quote card.
		p.Fill(ui.Rect{X: b.x + 7, Y: b.y + 7, W: b.w, H: b.h}, blue, 0)
		return false

	case model.BlockCallout:
		// Offset outline box behind each callout for risograph misregistration feel.
		offCol := pink
		if b.bgColor == pink {
			offCol = blue
		}
		p.Stroke(ui.Rect{X: b.x + 5, Y: b.y + 5, W: b.w, H: b.h}, offCol, 0, 1.5)
		return false

	case model.BlockDivider:
		// Two-color offset risograph divider lines + 3 centered ink squares.
		midY := b.y + b.h*0.5
		p.Line(b.x, midY-1.5, b.x+b.w-4, midY-1.5, 2, blue)
		p.Line(b.x+4, midY+2.5, b.x+b.w, midY+2.5, 2, pink)
		cx := b.x + b.w*0.5
		p.Fill(ui.Rect{X: cx - 18, Y: midY - 4, W: 7, H: 7}, pink, 0)
		p.Fill(ui.Rect{X: cx - 3.5, Y: midY - 4, W: 7, H: 7}, blue, 0)
		p.Fill(ui.Rect{X: cx + 11, Y: midY - 4, W: 7, H: 7}, pink, 0)
		return true
	}
	return false
}

func risoDecoOver(p *ui.Painter, sc *exportScene, from, to float32) {
	blue := rgbHex(0x1d3fa8)
	pink := rgbHex(0xff5aa8)

	// 1. Four-corner print registration marks (circle + crosshair).
	padX, padY := float32(22), float32(22)
	paintRisoRegMark(p, padX, padY, 10, blue, from, to)
	paintRisoRegMark(p, sc.width-padX, padY, 10, pink, from, to)
	paintRisoRegMark(p, padX, sc.height-padY, 10, pink, from, to)
	paintRisoRegMark(p, sc.width-padX, sc.height-padY, 10, blue, from, to)

	// 2. Starburst sticker next to title (using real note metadata).
	if st, ok := sc.deco.(*risoDecoState); ok && st.showBurst && st.burstLay != nil {
		if inBand(st.burstCY-st.burstR, st.burstCY+st.burstR, from, to, 12) {
			paintRisoStarburst(p, st.burstCX, st.burstCY, st.burstR, st.burstLay, blue)
		}
	}
}

func paintRisoRegMark(p *ui.Painter, cx, cy, arm float32, col ui.Color, from, to float32) {
	if !inBand(cy-arm, cy+arm, from, to, 4) {
		return
	}
	ring := (&ui.Path{}).Circle(cx, cy, arm*0.55)
	p.StrokePath(ring, 1.1, col)
	p.Line(cx-arm, cy, cx+arm, cy, 1.1, col)
	p.Line(cx, cy-arm, cx, cy+arm, 1.1, col)
}

func paintRisoStarburst(p *ui.Painter, cx, cy, r float32, lay *ui.TextLayout, textCol ui.Color) {
	const spikes = 16
	inner := r * 0.78
	yellow := rgbHex(0xffd23f)
	p.Transform(ui.Rotation(10), cx, cy, func() {
		path := &ui.Path{}
		for i := 0; i < spikes*2; i++ {
			ang := float64(i)*math.Pi/float64(spikes) - math.Pi/2
			rad := r
			if i%2 == 1 {
				rad = inner
			}
			px := cx + float32(math.Cos(ang))*rad
			py := cy + float32(math.Sin(ang))*rad
			if i == 0 {
				path.MoveTo(px, py)
			} else {
				path.LineTo(px, py)
			}
		}
		path.Close()
		p.FillPath(path, yellow)
		p.StrokePath(path, 1.5, textCol)
		lw, lh := lay.Size()
		p.TextLayout(lay, cx-lw*0.5, cy-lh*0.5, textCol)
	})
}
