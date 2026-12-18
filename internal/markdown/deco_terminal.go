package markdown

import (
	"block/internal/model"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
)

func init() {
	registerThemeDeco(model.ExportThemeTerminal, themeDeco{
		Scene: terminalSceneDeco,
		Under: terminalUnderDeco,
		Block: terminalBlockDeco,
		Over:  terminalOverDeco,
	})
}

type terminalDecoData struct {
	titleBarH     float32
	statusBarH    float32
	promptY       float32
	endPromptY    float32
	fileName      string
	wordCount     int
	showWatermark bool
	watermarkText string
	imgHeaders    map[int]terminalImgHeader
}

type terminalImgHeader struct {
	title string
	dims  string
	barH  float32
	pad   float32
}

const (
	termTitleBarH  float32 = 34
	termPromptH    float32 = 28
	termEndPromptH float32 = 34
	termStatusBarH float32 = 28
	termImgBarH    float32 = 24
	termImgPad     float32 = 6
	termCodeGutter float32 = 34
)

func terminalSceneDeco(sc *exportScene) {
	fileName := ""
	if sc.vars.r != nil {
		fileName = strings.TrimSpace(sc.vars.r.Replace("{file}"))
	}
	if fileName == "" {
		fileName = "note.md"
	}

	data := &terminalDecoData{
		titleBarH:  termTitleBarH,
		statusBarH: termStatusBarH,
		fileName:   fileName,
		wordCount:  sc.vars.stats.words,
		imgHeaders: make(map[int]terminalImgHeader),
	}

	// Shift everything down to make room for the window title bar + command prompt.
	topShift := termTitleBarH + termPromptH
	shiftSceneDown(sc, topShift)
	data.promptY = sc.cardRect.Y + termTitleBarH + 14

	// Adjust individual blocks (code blocks get gutter + box padding; images get file frame header).
	extraY := float32(0)
	for i := range sc.blocks {
		b := &sc.blocks[i]
		if extraY > 0 {
			shiftBlockY(b, extraY)
		}
		switch b.kind {
		case model.BlockCode:
			// Add top/bottom breathing room for the dashed code box.
			const codePadTop = float32(4)
			const codePadBot = float32(4)
			b.textY += codePadTop
			b.labelY += codePadTop
			b.textX = b.x + termCodeGutter + 12
			b.labelX = b.x + 12
			b.h += codePadTop + codePadBot
			extraY += codePadTop + codePadBot

		case model.BlockImage:
			if b.img != nil {
				imgName := terminalImageName(b.imgSrc, b.imgAlt)
				dims := ""
				if b.img.src.W > 0 && b.img.src.H > 0 {
					dims = fmt.Sprintf("%d×%d", int(b.img.src.W), int(b.img.src.H))
				}
				data.imgHeaders[i] = terminalImgHeader{
					title: "[img] " + imgName,
					dims:  dims,
					barH:  termImgBarH,
					pad:   termImgPad,
				}
				// Expand block vertically: top header bar + top/bottom inner padding.
				headShift := termImgBarH + termImgPad
				b.img.dst.Y += headShift
				b.frame.Y = b.y
				b.frame.H = headShift + b.img.dst.H + termImgPad
				if b.labelLay != nil {
					b.labelY += headShift + termImgPad
				}
				addH := headShift + termImgPad
				b.h += addH
				extraY += addH
			}
		}
	}

	sc.bodyBottom += extraY

	// Place bottom prompt + block cursor after the last block.
	data.endPromptY = sc.bodyBottom + 14

	// Hide default footer; we draw the vim status bar pinned to the bottom of cardRect.
	data.showWatermark = sc.footer.present
	data.watermarkText = sc.vars.expand("{watermark}")
	sc.footer.present = false

	// Resize cardRect and page height cleanly.
	cardBottom := data.endPromptY + termEndPromptH + termStatusBarH
	sc.cardRect.H = maxFloat32(cardBottom-sc.cardRect.Y, 120)
	inset := float32(36)
	if sc.pal.Card != nil {
		inset = sc.pal.Card.Inset
	}
	sc.height = sc.cardRect.Y + sc.cardRect.H + inset
	sc.deco = data
}

func shiftSceneDown(sc *exportScene, dy float32) {
	if sc.meta.present {
		sc.meta.y += dy
	}
	if sc.title.present {
		sc.title.y += dy
		sc.title.textY += dy
		sc.title.bottomY += dy
	}
	if sc.noTitleBar.present {
		sc.noTitleBar.y += dy
	}
	for i := range sc.blocks {
		shiftBlockY(&sc.blocks[i], dy)
	}
	sc.bodyBottom += dy
	if sc.footer.present {
		sc.footer.y += dy
		sc.footer.textY += dy
	}
}

func shiftBlockY(b *paintedBlock, dy float32) {
	b.y += dy
	b.textY += dy
	b.labelY += dy
	b.frame.Y += dy
	if b.img != nil {
		b.img.dst.Y += dy
	}
	if b.table != nil {
		for r := range b.table.rows {
			b.table.rows[r].y += dy
		}
	}
}

func terminalImageName(src, alt string) string {
	s := strings.TrimSpace(src)
	if s != "" {
		if idx := strings.IndexAny(s, "?#"); idx >= 0 {
			s = s[:idx]
		}
		base := filepath.Base(s)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	if a := strings.TrimSpace(alt); a != "" {
		return a
	}
	return "image.png"
}

func terminalUnderDeco(p *ui.Painter, sc *exportScene, from, to float32) {
	data, ok := sc.deco.(*terminalDecoData)
	if !ok || sc.cardRect.W <= 0 {
		return
	}
	cr := sc.cardRect
	borderCol := rgbHex(0x3f8a47)
	dimCol := rgbHex(0x5fb067)
	brightCol := rgbHex(0xc9ffcd)
	pathCol := rgbHex(0xb5f5bb)
	cmdCol := rgbHex(0xd4fcd7)

	// 1. Terminal window title bar.
	if inBand(cr.Y, cr.Y+data.titleBarH, from, to, 16) {
		p.Clip(cr, 8, func() {
			p.Fill(ui.Rect{X: cr.X, Y: cr.Y, W: cr.W, H: data.titleBarH}, rgbHex(0x0b1a0d), 0)
			p.Line(cr.X, cr.Y+data.titleBarH, cr.X+cr.W, cr.Y+data.titleBarH, 1, borderCol)

			// Red / yellow / green traffic light dots.
			cy := cr.Y + data.titleBarH*0.5
			p.FillPath((&ui.Path{}).Circle(cr.X+18, cy, 5), rgbHex(0xff5f56))
			p.FillPath((&ui.Path{}).Circle(cr.X+35, cy, 5), rgbHex(0xffbd2e))
			p.FillPath((&ui.Path{}).Circle(cr.X+52, cy, 5), rgbHex(0x27c93f))

			// Centered window title: "{file} — zsh".
			titleTxt := data.fileName + " — zsh"
			tf := ui.Font{Family: fontMonoCJK, Size: 12, Weight: 400, LineHeight: 1.2}
			tLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: titleTxt, Font: fontMonoCJK, Size: 12, Color: dimCol,
			}}, tf, ui.TextShape{Width: cr.W - 140, Align: ui.Center})
			_, th := tLay.Size()
			p.TextLayout(tLay, cr.X+70, cr.Y+(data.titleBarH-th)*0.5, dimCol)
		})
	}

	// 2. Command prompt line: "~/notes $ cat {file}".
	if inBand(data.promptY, data.promptY+termPromptH, from, to, 12) {
		pf := ui.Font{Family: fontMonoCJK, Size: 13.5, Weight: 400, LineHeight: 1.4}
		pLay := ui.ShapeRichTextWith([]ui.Span{
			{Text: "~/notes", Font: fontMonoCJK, Size: 13.5, Weight: 700, Color: pathCol},
			{Text: " $ ", Font: fontMonoCJK, Size: 13.5, Weight: 700, Color: dimCol},
			{Text: "cat " + data.fileName, Font: fontMonoCJK, Size: 13.5, Color: cmdCol},
		}, pf, ui.TextShape{Width: sc.contentWidth})
		p.TextLayout(pLay, sc.marginLeft, data.promptY, brightCol)
	}
}

func terminalBlockDeco(p *ui.Painter, sc *exportScene, b *paintedBlock) bool {
	data, ok := sc.deco.(*terminalDecoData)
	if !ok {
		return false
	}

	switch b.kind {
	case model.BlockCode:
		paintTerminalCodeBlock(p, b)
		return true

	case model.BlockImage:
		if b.img != nil {
			// Find matching header by y/img dst.
			var hdr terminalImgHeader
			found := false
			for i := range sc.blocks {
				if &sc.blocks[i] == b || (sc.blocks[i].kind == model.BlockImage && sc.blocks[i].y == b.y && sc.blocks[i].x == b.x) {
					if h, exists := data.imgHeaders[i]; exists {
						hdr = h
						found = true
						break
					}
				}
			}
			if found {
				paintTerminalImageBlock(p, b, hdr)
				return true
			}
		}

	case model.BlockTable:
		if b.table != nil {
			paintTerminalTableBlock(p, b)
			return true
		}
	}
	return false
}

func paintTerminalCodeBlock(p *ui.Painter, b *paintedBlock) {
	rect := ui.Rect{X: b.x, Y: b.y, W: b.w, H: b.h}
	borderCol := rgbHex(0x3f8a47)
	gutterCol := rgbHex(0x3a7a42)

	p.Fill(rect, rgbHex(0x0b1a0d), 2)
	p.StrokeDashed(rect, borderCol, 2, 1)

	if b.labelLay != nil {
		p.TextLayout(b.labelLay, b.labelX, b.labelY, b.labelCol)
	}
	if b.layout != nil {
		// Vertical separator between line numbers and code.
		_, th := b.layout.Size()
		sepX := b.x + termCodeGutter + 4
		p.Line(sepX, b.textY, sepX, b.textY+th, 1, rgbaHex(0x3f8a47, 0.45))

		// Dark green line numbers aligned with each line of code.
		numFont := ui.Font{Family: fontMono, Size: 12, LineHeight: 1.2}
		lines := b.layout.Lines()
		for idx, ln := range lines {
			numStr := fmt.Sprintf("%d", idx+1)
			nLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: numStr, Font: fontMono, Size: 12, Color: gutterCol,
			}}, numFont, ui.TextShape{Width: termCodeGutter - 6, Align: ui.End})
			_, nh := nLay.Size()
			ny := b.textY + ln.Rect.Y + maxFloat32((ln.Rect.H-nh)*0.5, 0)
			p.TextLayout(nLay, b.x+2, ny, gutterCol)
		}

		p.TextLayout(b.layout, b.textX, b.textY, b.textColor)
		if b.label2Lay != nil {
			p.TextLayout(b.label2Lay, b.labelX, b.textY+th+2, b.labelCol)
		}
	}
}

func paintTerminalImageBlock(p *ui.Painter, b *paintedBlock, hdr terminalImgHeader) {
	borderCol := rgbHex(0x3f8a47)
	dimCol := rgbHex(0x5fb067)
	dst := b.img.dst
	box := ui.Rect{
		X: dst.X - hdr.pad,
		Y: b.y,
		W: dst.W + hdr.pad*2,
		H: hdr.barH + dst.H + hdr.pad*2,
	}

	p.Fill(box, rgbHex(0x0a170c), 2)
	p.Fill(ui.Rect{X: box.X, Y: box.Y, W: box.W, H: hdr.barH}, rgbHex(0x0d2410), 0)
	p.Line(box.X, box.Y+hdr.barH, box.X+box.W, box.Y+hdr.barH, 1, borderCol)
	p.Stroke(box, borderCol, 2, 1)

	hf := ui.Font{Family: fontMonoCJK, Size: 11.5, LineHeight: 1.2}
	leftLay := ui.ShapeRichTextWith([]ui.Span{{
		Text: hdr.title, Font: fontMonoCJK, Size: 11.5, Color: dimCol,
	}}, hf, ui.TextShape{Width: box.W - 96})
	_, lh := leftLay.Size()
	p.TextLayout(leftLay, box.X+8, box.Y+(hdr.barH-lh)*0.5, dimCol)

	if hdr.dims != "" {
		rightLay := ui.ShapeRichTextWith([]ui.Span{{
			Text: hdr.dims, Font: fontMono, Size: 11, Color: rgbHex(0x3f8a47),
		}}, hf, ui.TextShape{Width: 84, Align: ui.End})
		_, rh := rightLay.Size()
		p.TextLayout(rightLay, box.X+box.W-92, box.Y+(hdr.barH-rh)*0.5, rgbHex(0x3f8a47))
	}

	b.img.paint(p, dst)

	if b.labelLay != nil {
		p.TextLayout(b.labelLay, b.labelX, b.labelY, b.labelCol)
	}
}

func paintTerminalTableBlock(p *ui.Painter, b *paintedBlock) {
	pt := b.table
	borderCol := rgbHex(0x3f8a47)
	crossCol := rgbHex(0x7ee787)

	// Draw cell backgrounds and text.
	for _, row := range pt.rows {
		for _, cell := range row.cells {
			if cell.bgColor.A > 0 {
				p.Fill(ui.Rect{X: cell.x, Y: row.y, W: cell.w, H: row.h}, cell.bgColor, 0)
			}
			if cell.layout != nil {
				p.TextLayout(cell.layout, cell.x+pt.padX, row.y+pt.padY, cell.textColor)
			}
		}
	}

	// Outer box + grid lines.
	p.Stroke(ui.Rect{X: b.x, Y: b.y, W: b.w, H: b.h}, borderCol, 0, 1)
	colXs := make([]float32, 0, len(pt.colWidths)+1)
	cx := b.x
	colXs = append(colXs, cx)
	for i := 0; i < len(pt.colWidths); i++ {
		cx += pt.colWidths[i]
		colXs = append(colXs, cx)
		if i < len(pt.colWidths)-1 {
			p.Line(cx, b.y, cx, b.y+b.h, 1, borderCol)
		}
	}

	rowYs := make([]float32, 0, len(pt.rows)+1)
	rowYs = append(rowYs, b.y)
	for rIdx, row := range pt.rows {
		ry := row.y + row.h
		rowYs = append(rowYs, ry)
		if rIdx < len(pt.rows)-1 {
			if rIdx == 0 && !pt.noHeader {
				// Double ASCII-like rule under header.
				p.Line(b.x, ry-1.5, b.x+b.w, ry-1.5, 1, crossCol)
				p.Line(b.x, ry+1.5, b.x+b.w, ry+1.5, 1, borderCol)
			} else {
				p.Line(b.x, ry, b.x+b.w, ry, 1, borderCol)
			}
		}
	}

	// Small '+' intersection ticks for authentic ASCII box-drawing feel.
	for _, ry := range rowYs {
		for _, x := range colXs {
			p.Line(x-2.5, ry, x+2.5, ry, 1.2, crossCol)
			p.Line(x, ry-2.5, x, ry+2.5, 1.2, crossCol)
		}
	}
}

func terminalOverDeco(p *ui.Painter, sc *exportScene, from, to float32) {
	data, ok := sc.deco.(*terminalDecoData)
	if !ok || sc.cardRect.W <= 0 {
		return
	}
	cr := sc.cardRect
	borderCol := rgbHex(0x3f8a47)
	dimCol := rgbHex(0x5fb067)
	greenCol := rgbHex(0x7ee787)
	pathCol := rgbHex(0xb5f5bb)
	bgCol := rgbHex(0x071008)

	// 1. Trailing prompt + glowing block cursor at the end of body (covers -notitle too).
	if inBand(data.endPromptY, data.endPromptY+termEndPromptH, from, to, 12) {
		pf := ui.Font{Family: fontMonoCJK, Size: 13.5, Weight: 700, LineHeight: 1.4}
		pLay := ui.ShapeRichTextWith([]ui.Span{
			{Text: "~/notes", Font: fontMonoCJK, Size: 13.5, Weight: 700, Color: pathCol},
			{Text: " $ ", Font: fontMonoCJK, Size: 13.5, Weight: 700, Color: dimCol},
		}, pf, ui.TextShape{Width: sc.contentWidth})
		pw, ph := pLay.Size()
		p.TextLayout(pLay, sc.marginLeft, data.endPromptY, pathCol)
		cursorRect := ui.Rect{X: sc.marginLeft + pw + 2, Y: data.endPromptY + 1, W: 9, H: maxFloat32(ph-3, 15)}
		p.Shadow(cursorRect, 0, 0, 0, 8, 0, rgbaHex(0x7ee787, 0.65))
		p.Fill(cursorRect, greenCol, 0)
	}

	// 2. Vim status bar pinned to the bottom of the terminal window.
	barY := cr.Y + cr.H - data.statusBarH
	if inBand(barY, cr.Y+cr.H, from, to, 16) {
		p.Clip(cr, 8, func() {
			p.Fill(ui.Rect{X: cr.X, Y: barY, W: cr.W, H: data.statusBarH}, rgbHex(0x0d2410), 0)
			p.Line(cr.X, barY, cr.X+cr.W, barY, 1, borderCol)

			// Left: inverse NORMAL block.
			modeW := float32(72)
			p.Fill(ui.Rect{X: cr.X, Y: barY, W: modeW, H: data.statusBarH}, greenCol, 0)
			mf := ui.Font{Family: fontMono, Size: 11.5, Weight: 700, LineHeight: 1.2}
			mLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: "NORMAL", Font: fontMono, Size: 11.5, Weight: 700, Color: bgCol,
			}}, mf, ui.TextShape{Width: modeW, Align: ui.Center})
			_, mh := mLay.Size()
			p.TextLayout(mLay, cr.X, barY+(data.statusBarH-mh)*0.5, bgCol)

			// Filename next to NORMAL.
			ff := ui.Font{Family: fontMonoCJK, Size: 11.5, LineHeight: 1.2}
			fLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: data.fileName, Font: fontMonoCJK, Size: 11.5, Color: pathCol,
			}}, ff, ui.TextShape{Width: cr.W * 0.45})
			_, fh := fLay.Size()
			p.TextLayout(fLay, cr.X+modeW+12, barY+(data.statusBarH-fh)*0.5, pathCol)

			// Right: "{wordCount} 字 · utf-8" + "100%" block.
			pctW := float32(48)
			p.Fill(ui.Rect{X: cr.X + cr.W - pctW, Y: barY, W: pctW, H: data.statusBarH}, rgbHex(0x183d1d), 0)
			pLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: "100%", Font: fontMono, Size: 11.5, Weight: 700, Color: pathCol,
			}}, mf, ui.TextShape{Width: pctW, Align: ui.Center})
			_, ph := pLay.Size()
			p.TextLayout(pLay, cr.X+cr.W-pctW, barY+(data.statusBarH-ph)*0.5, pathCol)

			infoTxt := exportWordCountLabel(data.wordCount) + "  utf-8"
			if data.showWatermark && data.watermarkText != "" {
				infoTxt = fmt.Sprintf("%s · %s", data.watermarkText, infoTxt)
			}
			infoW := maxFloat32(cr.W*0.52, 200)
			iLay := ui.ShapeRichTextWith([]ui.Span{{
				Text: infoTxt, Font: fontMonoCJK, Size: 11.5, Color: dimCol,
			}}, ff, ui.TextShape{Width: infoW, Align: ui.End})
			_, ih := iLay.Size()
			p.TextLayout(iLay, cr.X+cr.W-pctW-infoW-12, barY+(data.statusBarH-ih)*0.5, dimCol)
		})
	}

	// Re-stroke the outer terminal window border cleanly on top of clipped bars.
	if clipped, ok := clipRectToPageBand(cr, from, to, 16); ok {
		p.Stroke(clipped, borderCol, 8, 1)
	}
}
