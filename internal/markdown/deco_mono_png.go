package markdown

import (
	"strconv"

	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

func paintMonoHeader(p *ui.Painter, x, y, w float32, pal PaperThemeSpec) {
	ink := pal.Title
	switch pal.monoLayout {
	case model.MonoA:
		p.Line(x, y-3, x+w, y-3, 3, ink)
		p.Line(x, y+3, x+w, y+3, 1, ink)
	case model.MonoB:
		cx := x + w/2
		p.Line(x, y, cx-36, y, 1, pal.Divider)
		p.Line(cx+36, y, x+w, y, 1, pal.Divider)
		paintInkDiamond(p, cx-16, y, 3.5, pal.Secondary)
		paintInkDiamond(p, cx, y, 6, ink)
		paintInkDiamond(p, cx+16, y, 3.5, pal.Secondary)
	case model.MonoC:
		p.Line(x, y, x+w, y, 1, ink)
		p.Fill(ui.Rect{X: x, Y: y - 5.5, W: 48, H: 6}, ink, 0)
	}
}

func layoutMonoHeading(b *paintedBlock, shape *ui.TextShape, pal PaperThemeSpec, level, ordinal int) {
	var inset float32
	switch level {
	case 2:
		if pal.monoLayout == model.MonoB {
			shape.Align = ui.Center
			return
		}
		size := float32(24)
		weight := 400
		if pal.monoLayout == model.MonoC {
			size, weight = 17, 600
		}
		font := ui.Font{Family: fontSerif, Size: size, Weight: weight, LineHeight: 1.2}
		b.labelLay = ui.ShapeRichTextWith([]ui.Span{{Text: strconv.Itoa(ordinal), Font: fontSerif, Size: size, Weight: weight}}, font, ui.TextShape{Width: 160})
		w, _ := b.labelLay.Size()
		if pal.monoLayout == model.MonoC {
			inset = max(float32(30), w+10) + 14
		} else {
			inset = max(float32(0), w+24-b.x)
		}
	case 3:
		if pal.monoLayout != model.MonoA {
			inset = 16
		}
	}
	b.textX += inset
	shape.Width -= inset
}

func paintMonoHeading(p *ui.Painter, b *paintedBlock, pal PaperThemeSpec) {
	if b.layout == nil || (b.headLevel != 2 && b.headLevel != 3) {
		return
	}
	w, h := b.layout.Size()
	cy := b.textY + h/2
	// Wrapped headings keep the marker beside the first line.
	lines := b.layout.Lines()
	if len(lines) > 0 {
		cy = b.textY + lines[0].Rect.Y + lines[0].Rect.H/2
	}
	if b.headLevel == 3 {
		switch pal.monoLayout {
		case model.MonoB:
			paintInkDiamond(p, b.x+3, cy, 3.5, pal.Title)
		case model.MonoC:
			p.Fill(ui.Rect{X: b.x, Y: cy - 3, W: 6, H: 6}, pal.Title, 0)
		}
		return
	}
	if pal.monoLayout == model.MonoB {
		if len(lines) == 1 {
			w = lines[0].Rect.W
			if side := (b.w-w)/2 - 20; side >= 12 {
				p.Line(b.x, cy, b.x+side, cy, 1, pal.Divider)
				p.Line(b.x+b.w-side, cy, b.x+b.w, cy, 1, pal.Divider)
			}
		}
		return
	}
	lw, lh := b.labelLay.Size()
	if pal.monoLayout == model.MonoA {
		p.Line(b.x, b.y-12, b.x+b.w, b.y-12, 1, pal.Divider)
		p.TextLayout(b.labelLay, b.textX-lw-12, cy-lh/2, pal.Style.Footer.Color)
	} else {
		boxW := b.textX - b.x - 14
		p.Fill(ui.Rect{X: b.x, Y: cy - 15, W: boxW, H: 30}, pal.Title, 0)
		p.TextLayout(b.labelLay, b.x+(boxW-lw)/2, cy-lh/2, pal.Canvas)
	}
}
