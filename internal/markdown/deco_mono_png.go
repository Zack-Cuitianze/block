package markdown

import (
	"strconv"
	"strings"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// PaintMonoThumb keeps the three PNG choices recognizable at sidebar size.
func PaintMonoThumb(p *ui.Painter, r ui.Rect, layout model.MonoLayout, radius float32) {
	ink, muted := rgbHex(0x1c1c1c), rgbHex(0x817d74)
	x, y, w := r.X+r.W*.12, r.Y, r.W*.76
	p.Clip(r, radius, func() {
		switch layout {
		case model.MonoA:
			p.Fill(r, rgbHex(0xfaf8f3), radius)
			p.Line(x, y+8, x+w, y+8, 2, ink)
			p.Line(x, y+11, x+w, y+11, 1, ink)
			paintThumbText(p, theme.Tr("书页", "Page"), fontSerif, 15, 700, x, y+15, ink)
			p.Line(x, y+39, x+w*.86, y+39, 1.5, muted)
			p.Line(x, y+45, x+w*.58, y+45, 1, muted)
		case model.MonoB:
			p.Fill(r, rgbHex(0xfffdf9), radius)
			cx := x + w/2
			p.Line(x, y+12, cx-14, y+12, 1, muted)
			p.Line(cx+14, y+12, x+w, y+12, 1, muted)
			paintInkDiamond(p, cx, y+12, 4, ink)
			paintInkDiamond(p, cx-9, y+12, 2, ink)
			paintInkDiamond(p, cx+9, y+12, 2, ink)
			paintThumbCentered(p, theme.Tr("菱花", "Gem"), fontSerif, 15, 600, r.X, y+19, r.W, ink)
			p.Line(cx-12, y+44, cx+12, y+44, 1, muted)
		case model.MonoC:
			white := rgbHex(0xffffff)
			p.Fill(r, white, radius)
			p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: 34}, ink, 0)
			paintThumbText(p, theme.Tr("刊头", "Press"), fontSans, 16, 800, x, y+7, white)
			p.Fill(ui.Rect{X: x, Y: y + 41, W: 8, H: 8}, ink, 0)
			p.Line(x+13, y+45, x+w*.87, y+45, 2, muted)
		}
	})
}

type monoMasthead struct {
	date, subtitle     *ui.TextLayout
	dateX, dateY, subY float32
	color              ui.Color
}

func buildMonoMasthead(pal PaperThemeSpec, vars templateVars, title string, x, y, w float32, now time.Time, ai *model.ExportAIDeco) (titleScene, float32) {
	start := y
	m := &monoMasthead{color: pal.Style.Footer.Color}
	width := w
	date := strings.ToUpper(now.Format("Jan 2, 2006"))
	dateSize := float32(15)
	align := ui.Start
	if pal.monoLayout == model.MonoB {
		align = ui.Center
	}
	if pal.monoLayout == model.MonoC {
		pal.Title, m.color = pal.Canvas, rgbHex(0xe8e8e8)
		y = 48
		if w >= 380 {
			width -= 126
			date = now.Format("01/02\n2006")
			dateSize = 22
		} else {
			pal.TitleSize = 36
		}
	}
	t, _ := buildTitleScene(pal, false, vars, title, x, y, width)
	t.mono = m
	end := t.bottomY
	if ai != nil && strings.TrimSpace(ai.Subtitle) != "" {
		f := ui.Font{Family: pal.BodyFamily, Size: 18, Italic: pal.monoLayout != model.MonoC, LineHeight: 1.4}
		m.subtitle = ui.ShapeRichTextWith([]ui.Span{{Text: strings.TrimSpace(ai.Subtitle), Font: f.Family, Size: f.Size, Italic: f.Italic}}, f, ui.TextShape{Width: width, Align: align})
		m.subY = end + 10
		_, h := m.subtitle.Size()
		end = m.subY + h
	}
	f := ui.Font{Family: pal.BodyFamily, Size: dateSize, LineHeight: 1.35, Weight: 600}
	m.date = ui.ShapeRichTextWith([]ui.Span{{Text: date, Font: f.Family, Size: f.Size, Weight: f.Weight, LetterSpacing: 1}}, f, ui.TextShape{Width: min(w, 210)})
	dw, dh := m.date.Size()
	switch pal.monoLayout {
	case model.MonoC:
		if width == w {
			m.dateX, m.dateY = x, end+12
			end = m.dateY + dh
		} else {
			end = max(end, y+dh)
			m.dateX, m.dateY = x+w-dw, (y+end-dh)/2
		}
		t.bottomY = end + 44
	case model.MonoB:
		m.dateX, m.dateY = x+(w-dw)/2, end+12
		t.bottomY = m.dateY + dh
	default:
		m.dateX, m.dateY = x+w-dw, end+12
		if m.subtitle != nil {
			sw, sh := m.subtitle.Size()
			if sw+dw+54 <= w {
				m.dateY = m.subY + (sh-dh)/2
			}
		}
		t.bottomY = max(end, m.dateY+dh)
	}
	return t, t.bottomY - start + 36
}

func paintMonoMasthead(p *ui.Painter, sc *exportScene) {
	t := sc.title
	m := t.mono
	switch sc.pal.monoLayout {
	case model.MonoC:
		p.Fill(ui.Rect{W: sc.width, H: t.bottomY}, sc.pal.Title, 0)
		if t.w < sc.contentWidth {
			x := t.x + t.w + 26
			p.Line(x, t.y, x, t.bottomY-44, 1, sc.pal.Secondary)
		}
	case model.MonoA:
		left := t.x
		_, dh := m.date.Size()
		cy := m.dateY + dh/2
		if m.subtitle != nil {
			sw, sh := m.subtitle.Size()
			if cy < m.subY+sh {
				left += sw + 16
			}
		}
		if left < m.dateX-16 {
			p.Line(left, cy, m.dateX-16, cy, 1, sc.pal.Divider)
		}
	}
	p.TextLayout(m.date, m.dateX, m.dateY, m.color)
	if m.subtitle != nil {
		p.TextLayout(m.subtitle, t.x, m.subY, m.color)
	}
}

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
