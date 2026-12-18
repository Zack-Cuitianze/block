package markdown

import (
	"fmt"
	"strings"

	"block/internal/model"

	"github.com/egoist/mygo/ui"
)

func init() {
	registerThemeDeco(model.ExportThemeMist, themeDeco{
		Scene: mistScene,
		Under: mistUnder,
		Block: mistBlock,
	})
}

type mistPosKey struct{ x, y float32 }

type mistPill struct {
	x, w float32
	lay  *ui.TextLayout
}

type mistDecoData struct {
	hasHeaderRow bool
	headerY      float32
	pills        []mistPill
	dateLay      *ui.TextLayout
	dateX, dateY float32
	calX, calY   float32
	h2Badges     map[mistPosKey]string
}

func mistScene(sc *exportScene) {
	data := &mistDecoData{
		h2Badges: make(map[mistPosKey]string),
	}

	if sc.showTitle && sc.title.present && len(sc.sections) > 0 {
		const rowShift = float32(36)
		headerY := sc.title.y
		data.hasHeaderRow = true
		data.headerY = headerY

		var labels []string
		file := strings.TrimSuffix(sc.vars.expand("{file}"), ".md")
		if file != "" && file != "untitled" {
			labels = append(labels, file)
		}
		if sc.vars.stats.words > 0 {
			labels = append(labels, exportWordCountLabel(sc.vars.stats.words))
		}

		pillFont := ui.Font{Family: fontSans, Size: 12, Weight: 500, LineHeight: 1.2}
		px := sc.marginLeft
		for _, text := range labels {
			lay := ui.ShapeRichTextWith([]ui.Span{{
				Text: text, Font: fontSans, Size: 12, Weight: 500,
			}}, pillFont, ui.TextShape{Width: 200})
			lw, _ := lay.Size()
			pw := lw + 20
			data.pills = append(data.pills, mistPill{x: px, w: pw, lay: lay})
			px += pw + 8
		}

		dateStr := sc.vars.expand("{date}")
		if dateStr != "" {
			dateFont := ui.Font{Family: fontSans, Size: 12, Weight: 400, LineHeight: 1.2}
			dlay := ui.ShapeRichTextWith([]ui.Span{{
				Text: dateStr, Font: fontSans, Size: 12, Weight: 400,
			}}, dateFont, ui.TextShape{Width: 160})
			dw, dh := dlay.Size()
			rightEdge := sc.marginLeft + sc.contentWidth
			data.dateLay = dlay
			data.dateX = rightEdge - dw
			data.dateY = headerY + (22-dh)*0.5
			data.calX = data.dateX - 20
			data.calY = headerY + 4
		}

		// Shift title, cards, blocks and footer down to make room for the pill row.
		sc.title.y += rowShift
		sc.title.textY += rowShift
		sc.title.bottomY += rowShift
		sc.sections[0].H += rowShift
		for i := 1; i < len(sc.sections); i++ {
			sc.sections[i].Y += rowShift
		}
		for i := range sc.blocks {
			mistShiftBlockY(&sc.blocks[i], rowShift)
		}
		sc.footer.y += rowShift
		sc.footer.textY += rowShift
		sc.bodyBottom += rowShift
		sc.height += rowShift
	}

	h2Num := 0
	for i := range sc.blocks {
		b := &sc.blocks[i]
		switch b.kind {
		case model.BlockHeading2:
			h2Num++
			b.textX += 42
			data.h2Badges[mistPosKey{b.x, b.y}] = fmt.Sprintf("%02d", h2Num)
		case model.BlockCallout:
			b.textX += 28
		}
	}

	sc.deco = data
}

func mistShiftBlockY(b *paintedBlock, dy float32) {
	b.y += dy
	b.textY += dy
	b.labelY += dy
	if b.frame.W > 0 {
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

func mistUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	// Soft radial glow + delicate concentric rings in top-right corner.
	if inBand(0, 260, from, to, 16) {
		glowRect := ui.Rect{X: sc.width - 260, Y: -120, W: 380, H: 380}
		p.FillRadialGradient(glowRect, ui.RadialGradient{
			Center: ui.Point{X: 0.5, Y: 0.5},
			Radius: 190,
			Stops: []ui.GradientStop{
				{Color: rgbaHex(0xb9c8de, 0.35), At: 0},
				{Color: rgbaHex(0xb9c8de, 0), At: 0.72},
			},
		}, 0)
		cx, cy := sc.width-70, float32(70)
		r1 := (&ui.Path{}).Circle(cx, cy, 130)
		p.StrokePath(r1, 1, rgbaHex(0x3b5b8c, 0.10))
		r2 := (&ui.Path{}).Circle(cx, cy, 90)
		p.StrokePath(r2, 1, rgbaHex(0x3b5b8c, 0.07))
	}

	data, _ := sc.deco.(*mistDecoData)
	if data == nil {
		return
	}

	// Pill tags + vector calendar icon & date above title.
	if data.hasHeaderRow && inBand(data.headerY, data.headerY+26, from, to, 8) {
		pillBG := rgbHex(0xeaf0f8)
		pillFG := rgbHex(0x3b5b8c)
		for _, pill := range data.pills {
			p.Fill(ui.Rect{X: pill.x, Y: data.headerY, W: pill.w, H: 22}, pillBG, 11)
			_, lh := pill.lay.Size()
			p.TextLayout(pill.lay, pill.x+10, data.headerY+(22-lh)*0.5, pillFG)
		}
		if data.dateLay != nil {
			dateCol := rgbHex(0x5f6b7d)
			paintMistCalendarIcon(p, data.calX, data.calY, dateCol)
			p.TextLayout(data.dateLay, data.dateX, data.dateY, dateCol)
		}
	}

	// Second soft pill segment beside TitleMarkBar under the title.
	if sc.showTitle && sc.title.present && inBand(sc.title.bottomY-30, sc.title.bottomY+4, from, to, 8) {
		barY := sc.title.textY + sc.title.h + 18
		p.Fill(ui.Rect{X: sc.title.x + 54, Y: barY, W: 14, H: 4}, rgbHex(0xb9c8de), 2)
	}

	// Subtle dual-pill accent bar when title is hidden (-notitle).
	if !sc.showTitle && len(sc.sections) > 0 && inBand(sc.sections[0].Y, sc.sections[0].Y+28, from, to, 8) {
		by := sc.sections[0].Y + 12
		p.Fill(ui.Rect{X: sc.marginLeft, Y: by, W: 32, H: 3.5}, rgbHex(0x3b5b8c), 1.75)
		p.Fill(ui.Rect{X: sc.marginLeft + 38, Y: by, W: 10, H: 3.5}, rgbHex(0xb9c8de), 1.75)
	}
}

func mistBlock(p *ui.Painter, sc *exportScene, b *paintedBlock) bool {
	data, _ := sc.deco.(*mistDecoData)
	if data == nil {
		return false
	}

	switch b.kind {
	case model.BlockHeading2:
		if badge, ok := data.h2Badges[mistPosKey{b.x, b.y}]; ok {
			lineH := sc.pal.HeadSizes[1] * 1.35
			const bw, bh = float32(30), float32(28)
			by := b.textY + (lineH-bh)*0.5
			p.Fill(ui.Rect{X: b.x, Y: by, W: bw, H: bh}, rgbHex(0xeaf0f8), 9)
			f := ui.Font{Family: fontSans, Size: 13, Weight: 700, LineHeight: 1.2}
			lay := ui.ShapeRichTextWith([]ui.Span{{
				Text: badge, Font: fontSans, Size: 13, Weight: 700,
			}}, f, ui.TextShape{Width: bw})
			lw, lh := lay.Size()
			p.TextLayout(lay, b.x+(bw-lw)*0.5, by+(bh-lh)*0.5, rgbHex(0x3b5b8c))
		}
		return false

	case model.BlockCallout:
		paintCalloutBlock(p, *b)
		lineH := sc.pal.BodySize * sc.pal.Leading
		cx := b.x + 26
		cy := b.textY + lineH*0.5
		paintMistCalloutIcon(p, cx, cy, b.calloutKind, b.accentCol)
		return true
	}

	return false
}

// paintMistCalendarIcon draws a 14x14 vector calendar icon (no emoji).
func paintMistCalendarIcon(p *ui.Painter, x, y float32, col ui.Color) {
	p.Stroke(ui.Rect{X: x + 1, Y: y + 2.5, W: 12, H: 10.5}, col, 2.5, 1.3)
	p.Line(x+1, y+6, x+13, y+6, 1.2, col)
	p.Line(x+4.2, y+0.8, x+4.2, y+3.6, 1.3, col)
	p.Line(x+9.8, y+0.8, x+9.8, y+3.6, 1.3, col)
}

// paintMistCalloutIcon draws a distinct circular vector icon for each of the 5 callout kinds.
func paintMistCalloutIcon(p *ui.Painter, cx, cy float32, kind model.CalloutKind, col ui.Color) {
	ring := (&ui.Path{}).Circle(cx, cy, 8.5)
	p.StrokePath(ring, 1.5, col)

	switch kind {
	case model.CalloutTip:
		// Checkmark inside circle.
		chk := &ui.Path{}
		chk.MoveTo(cx-3.6, cy+0.2).LineTo(cx-1.0, cy+2.8).LineTo(cx+3.8, cy-2.6)
		chk.Cap(ui.RoundCap).Join(ui.RoundJoin)
		p.StrokePath(chk, 1.6, col)

	case model.CalloutImportant:
		// Four-point star / diamond inside circle.
		star := &ui.Path{}
		star.MoveTo(cx, cy-4.2).LineTo(cx+1.6, cy-1.2).LineTo(cx+4.2, cy).
			LineTo(cx+1.6, cy+1.2).LineTo(cx, cy+4.2).
			LineTo(cx-1.6, cy+1.2).LineTo(cx-4.2, cy).
			LineTo(cx-1.6, cy-1.2).Close()
		p.FillPath(star, col)

	case model.CalloutWarning:
		// Exclamation mark inside circle.
		p.Line(cx, cy-4.0, cx, cy+0.8, 1.7, col)
		p.Fill(ui.Rect{X: cx - 1, Y: cy + 2.6, W: 2, H: 2}, col, 1)

	case model.CalloutCaution:
		// Cross (X) inside circle.
		x1 := &ui.Path{}
		x1.MoveTo(cx-3.2, cy-3.2).LineTo(cx+3.2, cy+3.2).Cap(ui.RoundCap)
		p.StrokePath(x1, 1.6, col)
		x2 := &ui.Path{}
		x2.MoveTo(cx+3.2, cy-3.2).LineTo(cx-3.2, cy+3.2).Cap(ui.RoundCap)
		p.StrokePath(x2, 1.6, col)

	default: // CalloutNote
		// Info "i" inside circle.
		p.Fill(ui.Rect{X: cx - 1, Y: cy - 4.2, W: 2, H: 2}, col, 1)
		p.Line(cx, cy-0.8, cx, cy+4.0, 1.6, col)
	}
}
