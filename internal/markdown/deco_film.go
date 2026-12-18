package markdown

import (
	"fmt"
	"strings"

	"block/internal/model"

	"github.com/egoist/mygo/ui"
)

type filmDecoData struct {
	showClap  bool
	clapRect  ui.Rect
	clapCells [4]filmClapCell
	recLay    *ui.TextLayout
	recX      float32
	recY      float32
	recW      float32
	recH      float32
	fileUpper string
	imgFrames []filmImgFrame
}

type filmClapCell struct {
	label *ui.TextLayout
	value *ui.TextLayout
}

type filmImgFrame struct {
	frame    ui.Rect
	dst      ui.Rect
	badgeLay *ui.TextLayout
	badgeW   float32
	badgeH   float32
}

func init() {
	registerThemeDeco(model.ExportThemeFilm, themeDeco{
		Scene: filmBuildDeco,
		Under: filmPaintUnder,
		Over:  filmPaintOver,
	})
}

func filmBuildDeco(sc *exportScene) {
	// Count H2 headings for SCENE cell
	h2Count := 0
	for i := range sc.blocks {
		b := &sc.blocks[i]
		if b.kind == model.BlockHeading2 {
			h2Count++
		}
	}
	if h2Count == 0 {
		h2Count = 1
	}

	fileUpper := strings.TrimSpace(sc.vars.expand("{FILE}"))
	if fileUpper == "" {
		fileUpper = "UNTITLED"
	}
	if runes := []rune(fileUpper); len(runes) > 14 {
		fileUpper = string(runes[:13]) + "…"
	}
	dateStr := sc.vars.expand("{date}")

	// Deterministic REC timecode from word & image counts
	totalSec := sc.vars.stats.words/4 + sc.vars.stats.images*12
	hh := (totalSec / 3600) % 100
	mm := (totalSec / 60) % 60
	ss := totalSec % 60
	ff := (sc.vars.stats.words + sc.vars.stats.images*7) % 24
	recText := fmt.Sprintf("REC %02d:%02d:%02d:%02d", hh, mm, ss, ff)

	recFont := ui.Font{Family: fontMono, Size: 10.5, Weight: 600, LineHeight: 1.2}
	recLay := ui.ShapeRichTextWith([]ui.Span{{
		Text: recText, Font: fontMono, Size: 10.5, Weight: 600, LetterSpacing: 1.5,
	}}, recFont, ui.TextShape{Width: 200})
	rw, rh := recLay.Size()

	d := &filmDecoData{
		recLay:    recLay,
		recW:      rw,
		recH:      rh,
		fileUpper: fileUpper,
	}

	if sc.title.present {
		// Compact clapperboard above the title; shift scene down modestly (28px) so it fits cleanly
		const shift = float32(28)
		filmShiftScene(sc, shift)

		clapH := float32(42)
		clapY := maxFloat32(sc.title.y-clapH-22, 24)
		d.showClap = true
		d.clapRect = ui.Rect{X: sc.marginLeft, Y: clapY, W: sc.contentWidth, H: clapH}

		cellW := sc.contentWidth / 4
		lblFont := ui.Font{Family: fontMono, Size: 8.5, Weight: 500, LineHeight: 1.1}
		valFont := ui.Font{Family: fontMonoCJK, Size: 10.5, Weight: 700, LineHeight: 1.2}
		pairs := [4][2]string{
			{"SCENE", fmt.Sprintf("%02d", h2Count)},
			{"TAKE", "01"},
			{"DATE", dateStr},
			{"REEL", fileUpper},
		}
		for i, kv := range pairs {
			d.clapCells[i] = filmClapCell{
				label: ui.ShapeRichTextWith([]ui.Span{{Text: kv[0], Font: fontMono, Size: 8.5, Weight: 500, LetterSpacing: 1.2}}, lblFont, ui.TextShape{Width: cellW - 12}),
				value: ui.ShapeRichTextWith([]ui.Span{{Text: kv[1], Font: fontMonoCJK, Size: 10.5, Weight: 700, LetterSpacing: 0.6}}, valFont, ui.TextShape{Width: cellW - 12}),
			}
		}

		// REC timecode aligned top-right just above the title
		d.recX = sc.title.x + sc.title.w - rw
		d.recY = sc.title.y - rh - 4
	} else {
		// -notitle: place REC timecode at top-right above content
		d.recX = sc.marginLeft + sc.contentWidth - rw
		d.recY = 24
	}

	// Precompute film frame badges for valid images
	bf := ui.Font{Family: fontMono, Size: 10, Weight: 600, LineHeight: 1.1}
	imgIdx := 0
	for i := range sc.blocks {
		b := &sc.blocks[i]
		if b.kind != model.BlockImage || b.img == nil || (b.img.bitmap == nil && b.img.paintMap == nil) {
			continue
		}
		imgIdx++
		code := fmt.Sprintf("%dA", 11+imgIdx)
		lay := ui.ShapeRichTextWith([]ui.Span{{Text: code, Font: fontMono, Size: 10, Weight: 600, LetterSpacing: 0.8}}, bf, ui.TextShape{Width: 60})
		bw, bh := lay.Size()
		d.imgFrames = append(d.imgFrames, filmImgFrame{
			frame:    b.frame,
			dst:      b.img.dst,
			badgeLay: lay,
			badgeW:   bw,
			badgeH:   bh,
		})
	}

	sc.deco = d
}

func filmShiftScene(sc *exportScene, dy float32) {
	if dy == 0 {
		return
	}
	sc.height += dy
	sc.bodyBottom += dy
	if sc.meta.present {
		sc.meta.y += dy
		sc.meta.ruleY += dy
	}
	if sc.title.present {
		sc.title.y += dy
		sc.title.textY += dy
		sc.title.bottomY += dy
		sc.title.factsY += dy
	}
	if sc.noTitleBar.present {
		sc.noTitleBar.y += dy
	}
	for i := range sc.blocks {
		b := &sc.blocks[i]
		b.y += dy
		b.textY += dy
		b.labelY += dy
		if b.frame.H > 0 {
			b.frame.Y += dy
		}
		if b.img != nil {
			b.img.dst.Y += dy
		}
		if b.table != nil {
			for r := range b.table.rows {
				b.table.rows[r].y += dy
			}
		}
	}
	if sc.footer.present {
		sc.footer.y += dy
		sc.footer.textY += dy
	}
}

func filmPaintUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	d, ok := sc.deco.(*filmDecoData)
	if !ok || d == nil {
		return
	}
	red := rgbHex(0xd9482f)
	amber := rgbHex(0xc2742e)
	cream := rgbHex(0xefe4cf)
	border := rgbHex(0x3a3029)
	muted := rgbHex(0x9a8f80)

	// 1. Film edge markings along left and right sprocket margins
	edgeFont := ui.Font{Family: fontMono, Size: 9, Weight: 500, LineHeight: 1.1}
	step := float32(480)
	frameNum := 12
	for y := float32(110); y < sc.height-80; y += step {
		if inBand(y, y+260, from, to, 24) {
			leftText := fmt.Sprintf("ISO 400 · %s · ▸ %dA", d.fileUpper, frameNum)
			leftLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: leftText, Font: fontMono, Size: 9, Weight: 500, LetterSpacing: 2.4,
			}}, edgeFont, ui.TextShape{Width: 320})
			p.Transform(ui.Rotation(90), 66, y, func() {
				p.TextLayout(leftLay, 66, y-10, amber.Alpha(0.72))
			})

			rightText := fmt.Sprintf("▸ %d · ▸ %dA · ▸ %d", frameNum, frameNum, frameNum+1)
			rightLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: rightText, Font: fontMono, Size: 9, Weight: 500, LetterSpacing: 2.4,
			}}, edgeFont, ui.TextShape{Width: 260})
			rx := sc.width - 66
			p.Transform(ui.Rotation(90), rx, y+40, func() {
				p.TextLayout(rightLay, rx, y+30, amber.Alpha(0.65))
			})
		}
		frameNum++
	}

	// 2. Compact clapperboard above title
	if d.showClap && inBand(d.clapRect.Y, d.clapRect.Y+d.clapRect.H, from, to, 10) {
		r := d.clapRect
		stripeH := float32(11)
		topBar := ui.Rect{X: r.X, Y: r.Y, W: r.W, H: stripeH}
		p.Fill(topBar, rgbHex(0x120f0d), 0)
		p.Clip(topBar, 0, func() {
			for x := r.X - stripeH; x < r.X+r.W+stripeH; x += 26 {
				stripe := (&ui.Path{}).
					MoveTo(x, r.Y+stripeH).
					LineTo(x+9, r.Y).
					LineTo(x+20, r.Y).
					LineTo(x+11, r.Y+stripeH).
					Close()
				p.FillPath(stripe, cream)
			}
		})
		p.Stroke(topBar, cream.Alpha(0.85), 0, 1)

		gridRect := ui.Rect{X: r.X, Y: r.Y + stripeH, W: r.W, H: r.H - stripeH}
		p.Fill(gridRect, rgbHex(0x0d0b09), 0)
		p.Stroke(gridRect, border, 0, 1)

		cellW := r.W / 4
		for i := 0; i < 4; i++ {
			cx := r.X + float32(i)*cellW
			if i > 0 {
				p.Line(cx, gridRect.Y, cx, gridRect.Y+gridRect.H, 1, border)
			}
			cell := d.clapCells[i]
			if cell.label != nil {
				p.TextLayout(cell.label, cx+8, gridRect.Y+4, muted)
			}
			if cell.value != nil {
				p.TextLayout(cell.value, cx+8, gridRect.Y+15, cream)
			}
		}
	}

	// 3. REC timecode at top-right
	if d.recLay != nil && inBand(d.recY, d.recY+d.recH, from, to, 10) {
		dotCX := d.recX - 10
		dotCY := d.recY + d.recH*0.5
		p.Fill(ui.Rect{X: dotCX - 5, Y: dotCY - 5, W: 10, H: 10}, red.Alpha(0.28), 5)
		p.Fill(ui.Rect{X: dotCX - 3, Y: dotCY - 3, W: 6, H: 6}, red, 3)
		p.TextLayout(d.recLay, d.recX, d.recY, red)
	}
}

func filmPaintOver(p *ui.Painter, sc *exportScene, from, to float32) {
	d, ok := sc.deco.(*filmDecoData)
	if !ok || d == nil {
		return
	}
	hole := rgbHex(0x2e2620)
	amber := rgbHex(0xe8a25a)

	// Sprocket holes on top & bottom strips of each image's film frame + amber frame code
	for _, im := range d.imgFrames {
		if im.frame.W <= 0 || !inBand(im.frame.Y, im.frame.Y+im.frame.H, from, to, 10) {
			continue
		}
		topY := im.frame.Y + 6
		botY := im.frame.Y + im.frame.H - 12
		for x := im.frame.X + 8; x+10 <= im.frame.X+im.frame.W-8; x += 20 {
			p.Fill(ui.Rect{X: x, Y: topY, W: 10, H: 6}, hole, 1.5)
			p.Fill(ui.Rect{X: x, Y: botY, W: 10, H: 6}, hole, 1.5)
		}
		// Small amber frame number at bottom-right of the photo
		if im.badgeLay != nil {
			bx := im.dst.X + im.dst.W - im.badgeW - 8
			by := im.dst.Y + im.dst.H - im.badgeH - 6
			p.Fill(ui.Rect{X: bx - 4, Y: by - 2, W: im.badgeW + 8, H: im.badgeH + 4}, rgbaHex(0x0a0807, 0.72), 2)
			p.TextLayout(im.badgeLay, bx, by, amber)
		}
	}
}
