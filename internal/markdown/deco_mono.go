package markdown

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

func init() {
	registerThemeDeco(model.ExportThemeMono, themeDeco{
		Scene: monoScene,
		Under: monoUnder,
		Block: monoBlock,
		Over:  monoOver,
	})
}

type monoDropCap struct {
	blockIdx int
	capLay   *ui.TextLayout
	sideLay  *ui.TextLayout
	tailLay  *ui.TextLayout
	indent   float32
	tailOffY float32
}

type monoH2Prefix struct {
	prefixLay *ui.TextLayout
	textLay   *ui.TextLayout
	textOffX  float32
}

type monoDecoData struct {
	hdrLeft   *ui.TextLayout
	hdrRight  *ui.TextLayout
	hdrY      float32
	hdrRuleY  float32
	dateLay   *ui.TextLayout
	dateY     float32
	subLay    *ui.TextLayout
	subY      float32
	dropCap   *monoDropCap
	h2Map     map[int]monoH2Prefix
	quoteMark *ui.TextLayout
	fleuron   *ui.TextLayout
	fleuronY  float32
}

func monoScene(sc *exportScene) {
	data := &monoDecoData{
		h2Map: make(map[int]monoH2Prefix),
	}
	sc.deco = data

	sec := rgbHex(0x7a776f)
	ink := rgbHex(0x111111)

	if sc.pal.monoLayout == "" {
		muted := rgbHex(0x9a968c)
		// Running header for document exports.
		noteSuffix := theme.Tr("笔记", "Notes")
		hdrLeftText := noteSuffix
		if t := strings.TrimSpace(sc.titleText); t != "" {
			hdrLeftText = t + " · " + noteSuffix
		}
		hdrFont := ui.Font{Family: fontSerif, Size: 11, LineHeight: 1.2}
		data.hdrLeft = ui.ShapeRichTextWith([]ui.Span{{
			Text:          hdrLeftText,
			Font:          fontSerif,
			Size:          11,
			LetterSpacing: 11 * 0.24,
			Color:         muted,
		}}, hdrFont, ui.TextShape{Width: sc.contentWidth * 0.72})

		chapFont := ui.Font{Family: fontSerif, Size: 13, Italic: true, LineHeight: 1.2}
		data.hdrRight = ui.ShapeRichTextWith([]ui.Span{{
			Text:          "Chapter I",
			Font:          fontSerif,
			Size:          13,
			Italic:        true,
			LetterSpacing: 13 * 0.08,
			Color:         muted,
		}}, chapFont, ui.TextShape{Width: sc.contentWidth * 0.28})

		data.hdrY = 38
		data.hdrRuleY = 62

		// Ensure -notitle content starts cleanly below the running header.
		if !sc.showTitle {
			minTop := float32(84)
			var firstY float32
			if sc.noTitleBar.present {
				firstY = sc.noTitleBar.y
			} else if len(sc.blocks) > 0 {
				firstY = sc.blocks[0].y
			}
			if firstY > 0 && firstY < minTop {
				shift := minTop - firstY
				if sc.noTitleBar.present {
					sc.noTitleBar.y += shift
				}
				shiftBlocksFrom(sc, 0, shift)
			}
		}

	}

	// 2. Short rule + Chinese uppercase date below title.
	if sc.showTitle && sc.title.present && sc.title.mono == nil {
		now := sc.now
		if now.IsZero() {
			now = time.Now()
		}
		dateStr := theme.Tr(formatChineseUpperDate(now), strings.ToUpper(now.Format("Jan 2, 2006")))
		df := ui.Font{Family: fontSerif, Size: 13, LineHeight: 1.3}
		data.dateLay = ui.ShapeRichTextWith([]ui.Span{{
			Text:          dateStr,
			Font:          fontSerif,
			Size:          13,
			LetterSpacing: 13 * 0.18,
			Color:         sec,
		}}, df, ui.TextShape{Width: sc.contentWidth - 56})
		data.dateY = sc.title.textY + sc.title.h + 12

		if sc.ai != nil && strings.TrimSpace(sc.ai.Subtitle) != "" {
			_, dh := data.dateLay.Size()
			sf := ui.Font{Family: fontSerif, Size: 14, Italic: true, LineHeight: 1.45}
			data.subLay = ui.ShapeRichTextWith([]ui.Span{{
				Text:   strings.TrimSpace(sc.ai.Subtitle),
				Font:   fontSerif,
				Size:   14,
				Italic: true,
				Color:  sec,
			}}, sf, ui.TextShape{Width: sc.contentWidth})
			_, sh := data.subLay.Size()
			data.subY = data.dateY + dh + 10
			if len(sc.blocks) > 0 {
				needY := data.subY + sh + 20
				if needY > sc.blocks[0].y {
					shiftBlocksFrom(sc, 0, needY-sc.blocks[0].y)
				}
			}
		}
	}

	// 3. Drop cap on the first paragraph after the title.
	if sc.pal.monoLayout != model.MonoC && sc.showTitle && len(sc.blocks) > 0 && sc.blocks[0].kind == model.BlockParagraph && len(sc.blocks[0].rawSpans) > 0 {
		if dc := buildMonoDropCap(sc, 0, ink); dc != nil {
			data.dropCap = dc
		}
	}

	if sc.pal.monoLayout == "" {
		muted := rgbHex(0x9a968c)
		// Roman numerals for document exports.
		for i := range sc.blocks {
			b := &sc.blocks[i]
			if !b.kind.IsHeading() || b.headLevel != 2 || b.headOrd <= 0 {
				continue
			}
			pref := "§ " + strings.ToUpper(romanOrdinal(b.headOrd))
			pf := ui.Font{Family: fontSerif, Size: 17, Weight: 500, LineHeight: 1.3}
			pLay := ui.ShapeRichTextWith([]ui.Span{{
				Text:   pref,
				Font:   fontSerif,
				Size:   17,
				Weight: 500,
				Color:  muted,
			}}, pf, ui.TextShape{Width: 90})
			pw, _ := pLay.Size()
			offX := pw + 10
			avail := maxFloat32(b.w-offX, 80)

			sz := sc.pal.HeadSizes[1]
			hf := ui.Font{Family: sc.pal.HeadingFamily, Size: sz, Weight: 600, LineHeight: 1.35}
			hSpans := toUISpansWith(b.rawSpans, sc.pal, sc.legacy, spanStyleOpts{
				family: sc.pal.HeadingFamily, size: sz, weight: 600, defaultFG: b.textColor,
			})
			tLay := ui.ShapeRichTextWith(hSpans, hf, ui.TextShape{Width: avail})
			_, newH := tLay.Size()
			if delta := newH - b.h; delta != 0 {
				b.h = newH
				shiftBlocksFrom(sc, i+1, delta)
			}
			data.h2Map[i] = monoH2Prefix{
				prefixLay: pLay,
				textLay:   tLay,
				textOffX:  offX,
			}
		}

	}

	// 5. Large opening quote mark for BlockQuote.
	qf := ui.Font{Family: fontSerif, Size: 48, LineHeight: 1.0}
	data.quoteMark = ui.ShapeRichTextWith([]ui.Span{{
		Text:  "“",
		Font:  fontSerif,
		Size:  48,
		Color: rgbHex(0xc9c4b8),
	}}, qf, ui.TextShape{Width: 48})

	// 6. Footer fleuron "❦" centered above the footer row.
	if sc.footer.present {
		ff := ui.Font{Family: fontSerif, Size: 16, LineHeight: 1.2}
		data.fleuron = ui.ShapeRichTextWith([]ui.Span{{
			Text:  "❦",
			Font:  fontSerif,
			Size:  16,
			Color: rgbHex(0x8c877c),
		}}, ff, ui.TextShape{Width: sc.footer.w, Align: ui.Center})
		data.fleuronY = sc.footer.y
		sc.footer.y += 24
		sc.footer.textY += 24
		sc.height += 24
	}
}

func buildMonoDropCap(sc *exportScene, idx int, ink ui.Color) *monoDropCap {
	b := &sc.blocks[idx]
	firstRune, restSpans, ok := splitFirstRuneSpans(b.rawSpans)
	if !ok {
		return nil
	}
	capSize := float32(52)
	capFont := ui.Font{Family: fontSerif, Size: capSize, Weight: 700, LineHeight: 1.0}
	capLay := ui.ShapeRichTextWith([]ui.Span{{
		Text:   string(firstRune),
		Font:   fontSerif,
		Size:   capSize,
		Weight: 700,
		Color:  ink,
	}}, capFont, ui.TextShape{Width: 120})
	dcW, dcH := capLay.Size()
	if dcW <= 0 || dcH <= 0 {
		return nil
	}
	indent := dcW + 10
	sideW := b.w - indent
	if sideW < 120 {
		return nil
	}

	bodyFont := ui.Font{Family: sc.pal.BodyFamily, Size: sc.pal.BodySize, LineHeight: sc.pal.Leading}
	restUI := toUISpansWith(restSpans, sc.pal, sc.legacy, spanStyleOpts{
		family: sc.pal.BodyFamily, size: sc.pal.BodySize, defaultFG: b.textColor,
	})
	if len(restUI) == 0 {
		if delta := dcH - b.h; delta != 0 {
			b.h = dcH
			shiftBlocksFrom(sc, idx+1, delta)
		}
		return &monoDropCap{blockIdx: idx, capLay: capLay, indent: indent}
	}

	probe := ui.ShapeRichTextWith(restUI, bodyFont, ui.TextShape{Width: sideW})
	lines := probe.Lines()
	if len(lines) == 0 {
		return nil
	}

	// Keep lines whose vertical span sits beside the drop cap (typically 2 lines).
	cut := 0
	for i, ln := range lines {
		if ln.Rect.Y < dcH-2 {
			cut = i + 1
		}
	}
	if cut < 1 {
		cut = 1
	}

	if cut >= len(lines) {
		_, sideH := probe.Size()
		newH := maxFloat32(sideH, dcH+4)
		if delta := newH - b.h; delta != 0 {
			b.h = newH
			shiftBlocksFrom(sc, idx+1, delta)
		}
		return &monoDropCap{
			blockIdx: idx,
			capLay:   capLay,
			sideLay:  probe,
			indent:   indent,
		}
	}

	splitOff := lines[cut-1].End
	sideSpans, tailSpans := sliceSpansAtUTF16(restSpans, splitOff)
	sideUI := toUISpansWith(sideSpans, sc.pal, sc.legacy, spanStyleOpts{
		family: sc.pal.BodyFamily, size: sc.pal.BodySize, defaultFG: b.textColor,
	})
	tailUI := toUISpansWith(tailSpans, sc.pal, sc.legacy, spanStyleOpts{
		family: sc.pal.BodyFamily, size: sc.pal.BodySize, defaultFG: b.textColor,
	})

	sideLay := ui.ShapeRichTextWith(sideUI, bodyFont, ui.TextShape{Width: sideW})
	_, sideH := sideLay.Size()
	tailOffY := maxFloat32(sideH, dcH+2)

	var tailLay *ui.TextLayout
	var tailH float32
	if len(tailUI) > 0 {
		tailLay = ui.ShapeRichTextWith(tailUI, bodyFont, ui.TextShape{Width: b.w})
		_, tailH = tailLay.Size()
	}
	newH := tailOffY + tailH
	if delta := newH - b.h; delta != 0 {
		b.h = newH
		shiftBlocksFrom(sc, idx+1, delta)
	}
	return &monoDropCap{
		blockIdx: idx,
		capLay:   capLay,
		sideLay:  sideLay,
		tailLay:  tailLay,
		indent:   indent,
		tailOffY: tailOffY,
	}
}

func monoUnder(p *ui.Painter, sc *exportScene, from, to float32) {
	data, ok := sc.deco.(*monoDecoData)
	if !ok || data == nil {
		return
	}
	// Running header
	if sc.pal.monoLayout != "" {
		if sc.title.mono != nil && inBand(0, sc.title.bottomY, from, to, 12) {
			paintMonoMasthead(p, sc)
		}
		if (!sc.title.present || sc.pal.monoLayout != model.MonoC) && inBand(44, 60, from, to, 12) {
			paintMonoHeader(p, sc.marginLeft, 52, sc.contentWidth, sc.pal)
		}
	} else if inBand(data.hdrY, data.hdrRuleY+4, from, to, 12) {
		if data.hdrLeft != nil {
			p.TextLayout(data.hdrLeft, sc.marginLeft, data.hdrY, rgbHex(0x9a968c))
		}
		if data.hdrRight != nil {
			rw, _ := data.hdrRight.Size()
			p.TextLayout(data.hdrRight, sc.marginLeft+sc.contentWidth-rw, data.hdrY-1, rgbHex(0x9a968c))
		}
		p.Line(sc.marginLeft, data.hdrRuleY, sc.marginLeft+sc.contentWidth, data.hdrRuleY, 0.6, rgbHex(0xd9d5cc))
	}
	// Short rule + Chinese uppercase date under title
	if data.dateLay != nil && inBand(data.dateY, data.dateY+24, from, to, 12) {
		_, dh := data.dateLay.Size()
		midY := data.dateY + dh*0.5
		p.Line(sc.marginLeft, midY, sc.marginLeft+40, midY, 0.8, rgbHex(0x111111))
		p.TextLayout(data.dateLay, sc.marginLeft+54, data.dateY, rgbHex(0x7a776f))
	}
	// Optional AI italic subtitle below date line
	if data.subLay != nil {
		_, sh := data.subLay.Size()
		if inBand(data.subY, data.subY+sh, from, to, 12) {
			p.TextLayout(data.subLay, sc.marginLeft, data.subY, rgbHex(0x7a776f))
		}
	}
}

func monoBlock(p *ui.Painter, sc *exportScene, b *paintedBlock) bool {
	data, ok := sc.deco.(*monoDecoData)
	if !ok || data == nil {
		return false
	}
	if sc.pal.monoLayout != "" && b.kind.IsHeading() {
		paintMonoHeading(p, b, sc.pal)
		return false
	}
	if data.dropCap == nil && len(data.h2Map) == 0 && b.kind != model.BlockQuote {
		return false
	}
	// Find block index by matching position & kind.
	idx := findBlockIndex(sc, b)

	// Drop cap paragraph
	if data.dropCap != nil && idx == data.dropCap.blockIdx {
		dc := data.dropCap
		p.TextLayout(dc.capLay, b.x, b.y+4, rgbHex(0x111111))
		if dc.sideLay != nil {
			p.TextLayout(dc.sideLay, b.x+dc.indent, b.y, b.textColor)
		}
		if dc.tailLay != nil {
			p.TextLayout(dc.tailLay, b.x, b.y+dc.tailOffY, b.textColor)
		}
		return true
	}

	// H2 Roman numeral prefix
	if h2, ok := data.h2Map[idx]; ok {
		p.TextLayout(h2.prefixLay, b.x, b.textY+4, rgbHex(0x9a968c))
		p.TextLayout(h2.textLay, b.textX+h2.textOffX, b.textY, b.textColor)
		return true
	}

	// Quote large muted opening quotation mark
	if b.kind == model.BlockQuote && data.quoteMark != nil {
		p.TextLayout(data.quoteMark, b.x-4, b.y-14, rgbHex(0xc9c4b8))
		return false
	}

	return false
}

func monoOver(p *ui.Painter, sc *exportScene, from, to float32) {
	data, ok := sc.deco.(*monoDecoData)
	if !ok || data == nil {
		return
	}
	if data.fleuron != nil && inBand(data.fleuronY, data.fleuronY+22, from, to, 8) {
		p.TextLayout(data.fleuron, sc.footer.x, data.fleuronY, rgbHex(0x8c877c))
	}
}

// formatChineseUpperDate formats a date as "二〇二六年十二月二日".
func formatChineseUpperDate(t time.Time) string {
	digits := [...]string{"〇", "一", "二", "三", "四", "五", "六", "七", "八", "九"}
	var yb strings.Builder
	for _, ch := range fmt.Sprintf("%04d", t.Year()) {
		if ch >= '0' && ch <= '9' {
			yb.WriteString(digits[ch-'0'])
		}
	}
	return yb.String() + "年" + chineseOrdinal(int(t.Month())) + "月" + chineseOrdinal(t.Day()) + "日"
}

func splitFirstRuneSpans(spans []model.Span) (rune, []model.Span, bool) {
	for i, sp := range spans {
		trimmed := strings.TrimLeftFunc(sp.Text, unicode.IsSpace)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		first := runes[0]
		var rest []model.Span
		if len(runes) > 1 {
			nsp := sp
			nsp.Text = string(runes[1:])
			rest = append(rest, nsp)
		}
		if i+1 < len(spans) {
			rest = append(rest, spans[i+1:]...)
		}
		return first, rest, true
	}
	return 0, nil, false
}

func sliceSpansAtUTF16(spans []model.Span, off int) (head, tail []model.Span) {
	pos := 0
	for i, sp := range spans {
		u16Len := len(utf16.Encode([]rune(sp.Text)))
		if pos+u16Len <= off {
			head = append(head, sp)
			pos += u16Len
			continue
		}
		if pos >= off {
			tail = append(tail, spans[i:]...)
			break
		}
		// Split inside this span.
		need := off - pos
		runes := []rune(sp.Text)
		cur := 0
		splitIdx := 0
		for j, r := range runes {
			w := 1
			if r > 0xFFFF {
				w = 2
			}
			if cur+w > need {
				splitIdx = j
				break
			}
			cur += w
			splitIdx = j + 1
		}
		if splitIdx > 0 {
			hsp := sp
			hsp.Text = string(runes[:splitIdx])
			head = append(head, hsp)
		}
		if splitIdx < len(runes) {
			tsp := sp
			tsp.Text = strings.TrimLeftFunc(string(runes[splitIdx:]), unicode.IsSpace)
			if tsp.Text != "" {
				tail = append(tail, tsp)
			}
		}
		if i+1 < len(spans) {
			tail = append(tail, spans[i+1:]...)
		}
		break
	}
	return head, tail
}

func shiftBlocksFrom(sc *exportScene, start int, delta float32) {
	if delta == 0 {
		return
	}
	for i := start; i < len(sc.blocks); i++ {
		shiftPaintedBlock(&sc.blocks[i], delta)
	}
	sc.bodyBottom += delta
	if sc.footer.present {
		sc.footer.y += delta
		sc.footer.textY += delta
	}
	sc.height += delta
}

func shiftPaintedBlock(b *paintedBlock, delta float32) {
	b.y += delta
	b.textY += delta
	b.labelY += delta
	if b.frame.H > 0 {
		b.frame.Y += delta
	}
	if b.img != nil {
		b.img.dst.Y += delta
	}
	if b.table != nil {
		for r := range b.table.rows {
			b.table.rows[r].y += delta
		}
	}
}

func findBlockIndex(sc *exportScene, b *paintedBlock) int {
	for i := range sc.blocks {
		if sc.blocks[i].y == b.y && sc.blocks[i].x == b.x && sc.blocks[i].kind == b.kind && sc.blocks[i].h == b.h {
			return i
		}
	}
	return -1
}
