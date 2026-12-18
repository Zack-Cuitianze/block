package markdown

import (
	"strings"
	"unicode"

	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

func init() {
	registerThemeDeco(model.ExportThemeInk, themeDeco{
		Under: paintInkUnder,
		Block: paintInkBlock,
		Over:  paintInkOver,
	})
}

func paintInkUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	gold := rgbHex(0xc8a66a)
	outerCol := rgbaHex(0xc8a66a, 0.58)
	innerCol := rgbaHex(0xc8a66a, 0.30)

	// 双线金框：外粗内细，避开正文区域（PadLeft/Right = 100）
	paintInkFrameRect(p, 22, 1.1, outerCol, sc.width, sc.height, from, to)
	paintInkFrameRect(p, 29, 0.6, innerCol, sc.width, sc.height, from, to)

	// 四角对称花饰
	if inBand(12, 68, from, to, 8) {
		paintInkCorner(p, 16, 16, 1, 1, gold)
		paintInkCorner(p, sc.width-16, 16, -1, 1, gold)
	}
	if inBand(sc.height-68, sc.height-12, from, to, 8) {
		paintInkCorner(p, 16, sc.height-16, 1, -1, gold)
		paintInkCorner(p, sc.width-16, sc.height-16, -1, -1, gold)
	}

	// 标题两侧装饰线 + 标题下方渐变金线菱形
	if sc.title.present && sc.title.layout != nil {
		ty0, ty1 := sc.title.textY, sc.title.textY+sc.title.h
		if inBand(ty0, ty1+32, from, to, 16) {
			tw, _ := sc.title.layout.Size()
			cx := sc.marginLeft + sc.contentWidth*0.5
			midY := ty0 + sc.title.h*0.5

			// 标题左右两侧细金线 + 末端小菱形（右侧避让朱红印章，不压线不压字）
			halfGap := tw*0.5 + 18
			avail := sc.contentWidth*0.5 - halfGap - 10
			if avail >= 28 {
				lineLen := minFloat32(avail, 68)
				lx1 := cx - halfGap
				lx0 := lx1 - lineLen
				p.Line(lx0, midY, lx1, midY, 0.8, rgbaHex(0xc8a66a, 0.6))
				paintInkDiamond(p, lx0, midY, 3, gold)

				// 右侧印章中心在 cx + tw*0.5 + 32，宽 34，故右线从印章右侧 +10 起画
				rx0 := cx + tw*0.5 + 58
				rx1 := minFloat32(rx0+lineLen, sc.marginLeft+sc.contentWidth-8)
				if rx1-rx0 >= 18 {
					p.Line(rx0, midY, rx1, midY, 0.8, rgbaHex(0xc8a66a, 0.6))
					paintInkDiamond(p, rx1, midY, 3, gold)
				}
			}

			// 标题下方居中渐变金线 — 菱形 — 渐变金线
			ruleY := ty1 + 16
			seg := float32(76)
			p.FillGradient(ui.Rect{X: cx - 10 - seg, Y: ruleY - 0.5, W: seg, H: 1}, ui.LinearGradient{
				Angle: 90,
				From:  gold.Alpha(0),
				To:    gold.Alpha(0.85),
			}, 0)
			p.FillGradient(ui.Rect{X: cx + 10, Y: ruleY - 0.5, W: seg, H: 1}, ui.LinearGradient{
				Angle: 90,
				From:  gold.Alpha(0.85),
				To:    gold.Alpha(0),
			}, 0)
			paintInkDiamond(p, cx, ruleY, 4, gold)
		}
	}
}

func paintInkFrameRect(p *ui.Painter, inset, w float32, col ui.Color, pageW, pageH, from, to float32) {
	x0, x1 := inset, pageW-inset
	y0, y1 := inset, pageH-inset
	if inBand(y0, y0, from, to, 4) {
		p.Line(x0, y0, x1, y0, w, col)
	}
	if inBand(y1, y1, from, to, 4) {
		p.Line(x0, y1, x1, y1, w, col)
	}
	vy0 := maxFloat32(y0, from-4)
	vy1 := minFloat32(y1, to+4)
	if vy1 > vy0 {
		p.Line(x0, vy0, x0, vy1, w, col)
		p.Line(x1, vy0, x1, vy1, w, col)
	}
}

// paintInkCorner draws a symmetric corner ornament at (ox, oy) oriented by sx, sy in {-1, +1}.
func paintInkCorner(p *ui.Painter, ox, oy, sx, sy float32, gold ui.Color) {
	pt := func(dx, dy float32) (float32, float32) {
		return ox + sx*dx, oy + sy*dy
	}
	// 外角折线
	ax0, ay0 := pt(4, 28)
	ax1, ay1 := pt(4, 4)
	ax2, ay2 := pt(28, 4)
	corner := (&ui.Path{}).MoveTo(ax0, ay0).LineTo(ax1, ay1).LineTo(ax2, ay2)
	p.StrokePath(corner, 1.5, gold)

	// 内角小卷草折线
	bx0, by0 := pt(10, 18)
	bx1, by1 := pt(10, 10)
	bx2, by2 := pt(18, 10)
	inner := (&ui.Path{}).MoveTo(bx0, by0).LineTo(bx1, by1).LineTo(bx2, by2)
	p.StrokePath(inner, 0.8, gold.Alpha(0.75))

	// 两个对称小菱形
	d1x, d1y := pt(16, 4)
	d2x, d2y := pt(4, 16)
	paintInkDiamond(p, d1x, d1y, 3.2, gold)
	paintInkDiamond(p, d2x, d2y, 3.2, gold)
}

func paintInkDiamond(p *ui.Painter, cx, cy, r float32, col ui.Color) {
	path := (&ui.Path{}).
		MoveTo(cx, cy-r).
		LineTo(cx+r, cy).
		LineTo(cx, cy+r).
		LineTo(cx-r, cy).
		Close()
	p.FillPath(path, col)
}

func paintInkBlock(p *ui.Painter, sc *exportScene, b *paintedBlock) bool {
	gold := rgbHex(0xc8a66a)
	switch b.kind {
	case model.BlockHeading2:
		if b.layout == nil {
			return false
		}
		tw, th := b.layout.Size()
		cx := b.x + b.w*0.5
		tx := cx - tw*0.5
		if tx < b.x {
			tx = b.x
		}
		p.TextLayout(b.layout, tx, b.textY, b.textColor)

		// H2 两侧细金线 + 末端小菱形
		midY := b.textY + th*0.5
		avail := tx - b.x - 16
		if avail >= 20 {
			lineCol := rgbaHex(0xc8a66a, 0.45)
			lx1 := tx - 14
			lx0 := b.x + 4
			rx0 := tx + tw + 14
			rx1 := b.x + b.w - 4
			p.Line(lx0, midY, lx1, midY, 0.7, lineCol)
			p.Line(rx0, midY, rx1, midY, 0.7, lineCol)
			paintInkDiamond(p, lx0, midY, 2.4, gold.Alpha(0.8))
			paintInkDiamond(p, rx1, midY, 2.4, gold.Alpha(0.8))
		}
		return true

	case model.BlockDivider:
		cx := b.x + b.w*0.5
		midY := b.y + b.h*0.5
		halfW := minFloat32(b.w*0.36, 160)
		p.Line(cx-halfW, midY, cx-12, midY, 0.7, rgbaHex(0xc8a66a, 0.45))
		p.Line(cx+12, midY, cx+halfW, midY, 0.7, rgbaHex(0xc8a66a, 0.45))
		paintInkDiamond(p, cx, midY, 3.2, gold)
		return true
	}
	return false
}

func paintInkOver(p *ui.Painter, sc *exportScene, from, to float32) {
	// 朱红方形印章：有标题放标题右侧，无标题放右上角内框附近
	sealText := inkSealChar(sc)
	if sealText == "" {
		return
	}

	const size = float32(34)
	var cx, cy float32
	if sc.title.present && sc.title.layout != nil {
		tw, _ := sc.title.layout.Size()
		titleRight := sc.marginLeft + sc.contentWidth*0.5 + tw*0.5
		cx = titleRight + 32
		maxCX := sc.width - 56
		if cx > maxCX {
			cx = maxCX
		}
		cy = sc.title.textY + sc.title.h*0.5
	} else {
		cx = sc.width - 62
		cy = 58
	}

	if !inBand(cy-size, cy+size, from, to, 12) {
		return
	}

	sealBorder := rgbHex(0xb8402e)
	sealInk := rgbHex(0xd0533e)
	p.Transform(ui.Rotation(-6), cx, cy, func() {
		r := ui.Rect{X: cx - size*0.5, Y: cy - size*0.5, W: size, H: size}
		// 微微不规则的手作双层印边
		p.Fill(r, rgbaHex(0xb8402e, 0.08), 3)
		p.Stroke(r, sealBorder, 3, 1.6)
		p.Stroke(ui.Rect{X: r.X + 1.5, Y: r.Y + 1.5, W: r.W - 3, H: r.H - 3}, sealBorder.Alpha(0.45), 2, 0.6)

		fontSize := float32(18)
		if len([]rune(sealText)) > 1 {
			fontSize = 13
		}
		f := ui.Font{Family: fontSerif, Size: fontSize, Weight: 700, LineHeight: 1.1}
		lay := ui.ShapeRichTextWith([]ui.Span{{
			Text: sealText, Font: fontSerif, Size: fontSize, Weight: 700,
		}}, f, ui.TextShape{Width: size})
		tw, lh := lay.Size()
		p.TextLayout(lay, cx-tw*0.5, cy-lh*0.5, sealInk)
	})
}

// inkSealChar picks 1 character from the note's own title (last meaningful char,
// or first letter for ASCII), or the 2-digit year from {date} when title is hidden.
func inkSealChar(sc *exportScene) string {
	if sc.showTitle && sc.vars.r != nil {
		title := strings.TrimSpace(sc.vars.r.Replace("{title}"))
		var lastRune rune
		for _, r := range title {
			if !unicode.IsSpace(r) && !unicode.IsPunct(r) {
				lastRune = r
			}
		}
		if lastRune != 0 {
			if lastRune < 128 {
				return strings.ToUpper(string(lastRune))
			}
			return string(lastRune)
		}
	}
	if sc.vars.r != nil {
		date := strings.TrimSpace(sc.vars.r.Replace("{date}"))
		if len(date) >= 4 {
			return date[2:4]
		}
	}
	return theme.Tr("印", "B")
}
