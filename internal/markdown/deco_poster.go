package markdown

import (
	"fmt"
	"strings"

	"block/internal/model"

	"github.com/egoist/mygo/ui"
)

func init() {
	registerThemeDeco(model.ExportThemePoster, themeDeco{
		Scene: posterDecoScene,
		Under: posterDecoUnder,
		Block: posterDecoBlock,
		Over:  posterDecoOver,
	})
}

type posterH2Num struct {
	lay *ui.TextLayout
	w   float32
	h   float32
}

type posterBar struct {
	x float32
	w float32
}

const (
	posterSiteLabel = "cooool.top"
	posterSiteURL   = "https://cooool.top"
)

type posterDecoState struct {
	h2Nums       map[int]posterH2Num // block index -> big orange ordinal
	bgDigits     string              // huge hollow outline digits on right edge
	barcode      []posterBar
	barcodeW     float32
	barcodeLabel *ui.TextLayout
	pillLay      *ui.TextLayout
	pillRect     ui.Rect
}

func posterDecoScene(sc *exportScene) {
	orange := rgbHex(0xe2471b)
	st := &posterDecoState{
		h2Nums: make(map[int]posterH2Num),
	}

	// 0. Optional AI pill badge below title (sticker or subtitle).
	if sc.showTitle && sc.title.present && sc.ai != nil {
		pillText := strings.TrimSpace(sc.ai.Sticker)
		if pillText == "" {
			pillText = strings.TrimSpace(sc.ai.Subtitle)
		}
		if pillText != "" {
			pf := ui.Font{Family: fontSans, Size: 13, Weight: 700, LineHeight: 1.2}
			lay := ui.ShapeRichTextWith([]ui.Span{{
				Text:          pillText,
				Font:          fontSans,
				Size:          13,
				Weight:        700,
				LetterSpacing: 13 * 0.08,
				Color:         orange,
			}}, pf, ui.TextShape{Width: sc.contentWidth - 28})
			pw, ph := lay.Size()
			pillY := sc.title.textY + sc.title.h + 12
			if sc.title.bottomY > pillY {
				pillY = sc.title.bottomY + 4
			}
			pillH := ph + 10
			st.pillLay = lay
			st.pillRect = ui.Rect{X: sc.marginLeft, Y: pillY, W: pw + 24, H: pillH}
			if len(sc.blocks) > 0 {
				needY := pillY + pillH + 18
				if needY > sc.blocks[0].y {
					shiftBlocksFrom(sc, 0, needY-sc.blocks[0].y)
				}
			}
		}
	}

	// 1. Number every H2 with a big bold orange "01", "02"... aligned on the same baseline.
	h2Count := 0
	for i := range sc.blocks {
		b := &sc.blocks[i]
		if b.kind != model.BlockHeading2 {
			continue
		}
		h2Count++
		numText := fmt.Sprintf("%02d", h2Count)
		f := ui.Font{Family: fontSans, Size: 42, Weight: 900, LineHeight: 1.0}
		lay := ui.ShapeRichTextWith([]ui.Span{{
			Text:   numText,
			Font:   fontSans,
			Size:   42,
			Weight: 900,
			Color:  orange,
		}}, f, ui.TextShape{Width: 120})
		nw, nh := lay.Size()
		st.h2Nums[i] = posterH2Num{lay: lay, w: nw, h: nh}
		b.textX += nw + 12
	}

	// 2. Huge hollow outline number on the right edge: H2 count if any, else 2-digit year.
	if h2Count > 0 {
		st.bgDigits = fmt.Sprintf("%02d", h2Count)
	} else if d := sc.vars.expand("{date}"); len(d) >= 4 {
		st.bgDigits = d[2:4]
	} else {
		st.bgDigits = "01"
	}

	// 3. Deterministic barcode for footer left with watermark label.
	if sc.footer.present {
		ink := rgbHex(0x141414)
		wmLabel := sc.vars.expand("{watermark}")
		seed := sc.vars.expand("{title}") + "|" + sc.vars.expand("{date}")
		st.barcode, st.barcodeW = buildPosterBarcode(seed, 112)
		f := ui.Font{Family: fontMono, Size: 9, Weight: 600, LineHeight: 1.1}
		st.barcodeLabel = ui.ShapeRichTextWith([]ui.Span{{
			Text:          wmLabel,
			Font:          fontMono,
			Size:          9,
			Weight:        600,
			LetterSpacing: 1.4,
			Color:         ink,
		}}, f, ui.TextShape{Width: maxFloat32(sc.contentWidth*0.55, 160)})
		// Replace footer left text with the barcode + site label; keep right text as the sole date.
		sc.footer.leftLay = nil
		// Ensure enough vertical room below footer line for barcode (18) + gap (4) + label (11).
		minFooterH := float32(46)
		if sc.footer.h < minFooterH {
			extra := minFooterH - sc.footer.h
			sc.footer.h = minFooterH
			sc.height += extra
		}
		if sc.footer.rightLay != nil {
			_, lh := st.barcodeLabel.Size()
			_, rh := sc.footer.rightLay.Size()
			sc.footer.textY = sc.footer.y + 10 + 18 + 4 + lh - rh
		}
	}

	sc.deco = st
}

func buildPosterBarcode(seed string, maxW float32) ([]posterBar, float32) {
	if seed == "" {
		seed = "block"
	}
	var bars []posterBar
	var x float32
	// Fixed start guard bars.
	bars = append(bars, posterBar{x: 0, w: 2}, posterBar{x: 4, w: 1})
	x = 7
	// Deterministic FNV-1a style mixing over seed bytes.
	var h uint32 = 2166136261
	for i := 0; i < len(seed); i++ {
		h ^= uint32(seed[i])
		h *= 16777619
	}
	for step := 0; x < maxW-10 && step < 64; step++ {
		h ^= uint32(seed[step%len(seed)]) + uint32(step)*31
		h *= 16777619
		bw := float32(1 + (h % 3))                  // 1, 2, or 3 px
		gap := float32(1.5 + float32((h>>4)%3)*0.8) // 1.5, 2.3, or 3.1 px
		if x+bw > maxW-8 {
			break
		}
		bars = append(bars, posterBar{x: x, w: bw})
		x += bw + gap
	}
	// Fixed end guard bars.
	bars = append(bars, posterBar{x: x, w: 1}, posterBar{x: x + 3, w: 2})
	return bars, x + 5
}

func posterDecoUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	st, ok := sc.deco.(*posterDecoState)
	if !ok {
		return
	}
	if st.pillLay != nil && inBand(st.pillRect.Y, st.pillRect.Y+st.pillRect.H, from, to, 8) {
		orange := rgbHex(0xe2471b)
		p.Stroke(st.pillRect, orange, st.pillRect.H*0.5, 1.5)
		p.TextLayout(st.pillLay, st.pillRect.X+12, st.pillRect.Y+5, orange)
	}
	if st.bgDigits == "" {
		return
	}
	// Huge hollow outline digits on the right edge, partially clipped by the page.
	digitH := float32(200)
	digitW := float32(110)
	gap := float32(14)
	topY := float32(250)
	if sc.title.present && sc.title.bottomY > 0 {
		topY = sc.title.bottomY + 24
	}
	if !inBand(topY, topY+digitH, from, to, 12) {
		return
	}
	col := rgbaHex(0x141414, 0.09)
	startX := sc.width - digitW*1.32
	for i, ch := range strings.TrimSpace(st.bgDigits) {
		dx := startX + float32(i)*(digitW+gap)
		paintPosterOutlineDigit(p, ch, dx, topY, digitW, digitH, 2.2, col)
	}
}

func paintPosterOutlineDigit(p *ui.Painter, ch rune, x, y, w, h, stroke float32, col ui.Color) {
	r := w * 0.28
	midY := y + h*0.5
	switch ch {
	case '0':
		p.Stroke(ui.Rect{X: x, Y: y, W: w, H: h}, col, r, stroke)
	case '1':
		path := &ui.Path{}
		path.MoveTo(x+w*0.25, y+h*0.18).LineTo(x+w*0.55, y).LineTo(x+w*0.55, y+h)
		path.MoveTo(x+w*0.2, y+h).LineTo(x+w*0.85, y+h)
		p.StrokePath(path, stroke, col)
	case '2':
		path := &ui.Path{}
		path.MoveTo(x, y+h*0.22).QuadTo(x, y, x+w*0.5, y).QuadTo(x+w, y, x+w, y+h*0.25).LineTo(x, y+h).LineTo(x+w, y+h)
		p.StrokePath(path, stroke, col)
	case '3':
		path := &ui.Path{}
		path.MoveTo(x, y+h*0.18).QuadTo(x, y, x+w*0.5, y).QuadTo(x+w, y, x+w, y+h*0.25).QuadTo(x+w, midY, x+w*0.45, midY)
		path.QuadTo(x+w, midY, x+w, y+h*0.75).QuadTo(x+w, y+h, x+w*0.5, y+h).QuadTo(x, y+h, x, y+h*0.82)
		p.StrokePath(path, stroke, col)
	case '4':
		path := &ui.Path{}
		path.MoveTo(x+w*0.72, y+h).LineTo(x+w*0.72, y).LineTo(x, y+h*0.66).LineTo(x+w, y+h*0.66)
		p.StrokePath(path, stroke, col)
	case '5':
		path := &ui.Path{}
		path.MoveTo(x+w, y).LineTo(x+w*0.08, y).LineTo(x+w*0.05, y+h*0.45).QuadTo(x+w, y+h*0.38, x+w, y+h*0.72).QuadTo(x+w, y+h, x+w*0.48, y+h).QuadTo(x, y+h, x, y+h*0.82)
		p.StrokePath(path, stroke, col)
	case '6':
		path := &ui.Path{}
		path.MoveTo(x+w*0.85, y+h*0.12).QuadTo(x+w*0.5, y, x+w*0.18, y+h*0.2).QuadTo(x, y+h*0.5, x, y+h*0.72)
		p.StrokePath(path, stroke, col)
		p.Stroke(ui.Rect{X: x, Y: y + h*0.44, W: w, H: h * 0.56}, col, r, stroke)
	case '7':
		path := &ui.Path{}
		path.MoveTo(x, y).LineTo(x+w, y).LineTo(x+w*0.35, y+h)
		p.StrokePath(path, stroke, col)
	case '8':
		p.Stroke(ui.Rect{X: x + w*0.06, Y: y, W: w * 0.88, H: h * 0.48}, col, r, stroke)
		p.Stroke(ui.Rect{X: x, Y: y + h*0.48, W: w, H: h * 0.52}, col, r, stroke)
	case '9':
		p.Stroke(ui.Rect{X: x, Y: y, W: w, H: h * 0.54}, col, r, stroke)
		path := &ui.Path{}
		path.MoveTo(x+w, y+h*0.35).LineTo(x+w, y+h*0.75).QuadTo(x+w, y+h, x+w*0.45, y+h).QuadTo(x+w*0.1, y+h, x+w*0.08, y+h*0.85)
		p.StrokePath(path, stroke, col)
	}
}

func posterDecoBlock(p *ui.Painter, sc *exportScene, b *paintedBlock) bool {
	orange := rgbHex(0xe2471b)
	st, _ := sc.deco.(*posterDecoState)

	switch b.kind {
	case model.BlockHeading2:
		if st == nil {
			return false
		}
		if num, ok := st.h2Nums[b.sceneIndex]; ok {
			// Align bottom of big orange ordinal with the heading's first line baseline.
			lineH := b.h
			if b.layout != nil {
				if lines := b.layout.Lines(); len(lines) > 0 && lines[0].Rect.H > 0 {
					lineH = lines[0].Rect.H
				}
			}
			ny := b.textY + lineH - num.h + 2
			p.TextLayout(num.lay, b.x, ny, orange)
		}
		return false

	case model.BlockImage:
		if b.img == nil {
			return false
		}
		r := b.img.dst
		if b.frame.W > 0 {
			r = b.frame
		}
		// Solid orange offset block behind image.
		p.Fill(ui.Rect{X: r.X + 10, Y: r.Y + 10, W: r.W, H: r.H}, orange, 0)
		return false

	case model.BlockQuote:
		// Bold orange vertical accent bar to the left of the big poster pull-quote.
		p.Fill(ui.Rect{X: b.x - 16, Y: b.y + 6, W: 6, H: maxFloat32(b.h-12, 24)}, orange, 0)
		return false
	}
	return false
}

func posterDecoOver(p *ui.Painter, sc *exportScene, from, to float32) {
	st, ok := sc.deco.(*posterDecoState)
	if !ok || !sc.footer.present || len(st.barcode) == 0 {
		return
	}
	f := sc.footer
	if !inBand(f.y, f.y+f.h, from, to, 12) {
		return
	}
	ink := rgbHex(0x141414)
	barY := f.y + 10
	barH := float32(18)
	for _, bar := range st.barcode {
		p.Fill(ui.Rect{X: f.x + bar.x, Y: barY, W: bar.w, H: barH}, ink, 0)
	}
	if st.barcodeLabel != nil {
		p.TextLayout(st.barcodeLabel, f.x, barY+barH+4, ink)
	}
}
