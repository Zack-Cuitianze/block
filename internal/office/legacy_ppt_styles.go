package office

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MS-PPT exceptions contain only the fields selected by their masks, in
// record order (which differs from bit order). Apply them to inherited values.
type pptStyle struct {
	flags, font, eastAsian, size uint16
	color                        uint32
	baseline                     int16
	level, align, bullet         uint16
	bulleted                     bool
	number                       pptNumber
	line, before, after          int16
	margin, indent               int16
}

type pptReader struct {
	data []byte
	bad  bool
}

func (r *pptReader) take(n int) []byte {
	if n > len(r.data) {
		r.bad = true
		return nil
	}
	b := r.data[:n]
	r.data = r.data[n:]
	return b
}

func (r *pptReader) u16() uint16 {
	if v := r.take(2); v != nil {
		return legacyLE.Uint16(v)
	}
	return 0
}

func (r *pptReader) u32() uint32 {
	if v := r.take(4); v != nil {
		return legacyLE.Uint32(v)
	}
	return 0
}

func (r *pptReader) paragraph(s *pptStyle) {
	m := r.u32()
	if m&15 != 0 {
		flags := r.u16()
		if m&1 != 0 {
			s.bulleted = flags&1 != 0
		}
	}
	if m&0x80 != 0 {
		s.bullet = r.u16()
	}
	if m&0x10 != 0 {
		r.u16() // bulletFontRef
	}
	if m&0x40 != 0 {
		r.u16() // bulletSize
	}
	if m&0x20 != 0 {
		r.u32() // bulletColor
	}
	if m&0x800 != 0 {
		s.align = r.u16()
	}
	if m&0x1000 != 0 {
		s.line = int16(r.u16())
	}
	if m&0x2000 != 0 {
		s.before = int16(r.u16())
	}
	if m&0x4000 != 0 {
		s.after = int16(r.u16())
	}
	if m&0x100 != 0 {
		s.margin = int16(r.u16())
	}
	if m&0x400 != 0 {
		s.indent = int16(r.u16())
	}
	if m&0x8000 != 0 {
		r.u16() // defaultTabSize
	}
	if m&0x100000 != 0 {
		r.take(4 * int(r.u16())) // TabStops
	}
	if m&0x10000 != 0 {
		r.u16() // fontAlign
	}
	if m&0xe0000 != 0 {
		r.u16() // wrapFlags
	}
	if m&0x200000 != 0 {
		r.u16() // textDirection
	}
}

func (r *pptReader) character(s *pptStyle) {
	m := r.u32()
	if m&0x3eb7 != 0 {
		if m&0x3c00 != 0 {
			m |= 0x3c00 // pp9rt is one four-bit field.
		}
		s.flags = s.flags&^uint16(m) | r.u16()&uint16(m)
	}
	if m&0x10000 != 0 {
		s.font = r.u16()
	}
	if m&0x200000 != 0 {
		s.eastAsian = r.u16()
	}
	if m&0x400000 != 0 {
		r.u16() // ansiFontRef
	}
	if m&0x800000 != 0 {
		r.u16() // symbolFontRef
	}
	if m&0x20000 != 0 {
		if size := r.u16(); size > 0 && size <= 4000 {
			s.size = size
		}
	}
	if m&0x40000 != 0 {
		if c := r.u32(); c>>24 != 0xff {
			s.color = c
		}
	}
	if m&0x80000 != 0 {
		s.baseline = int16(r.u16())
	}
}

// Keep master exceptions as slices so title/body variants and level overrides
// can be applied in order without losing explicitly disabled style flags.
type pptStyles map[uint32][5][]byte

func (styles *pptStyles) add(t pptRecord) {
	r := pptReader{data: t.data}
	n := r.u16()
	if n > 5 || t.instance > 8 {
		return
	}
	var levels [5][]byte
	for i := range n {
		level := i
		if t.instance >= 5 {
			level = r.u16()
		}
		start := r.data
		var test pptStyle
		r.paragraph(&test)
		r.character(&test)
		if r.bad || level >= n {
			return
		}
		levels[level] = start[:len(start)-len(r.data)]
	}
	if *styles == nil {
		*styles = make(pptStyles)
	}
	(*styles)[uint32(t.instance)] = levels
}

func (styles pptStyles) apply(s *pptStyle, kind uint32) {
	levels := styles[kind]
	for _, raw := range levels[:s.level+1] {
		if len(raw) != 0 {
			r := pptReader{data: raw}
			r.paragraph(s)
			r.character(s)
		}
	}
}

func (w *pptSlideWriter) textStyle(b pptText, level uint16) pptStyle {
	s := pptStyle{level: level, size: 18, font: 0xffff, eastAsian: 0xffff, color: 1 << 24, bullet: '•'}
	if b.title() {
		s.size, s.color = 28, 3<<24
	}
	w.format.styles.apply(&s, 4)
	w.format.numbering.apply(&s, b.kind)
	for _, page := range w.masters {
		switch b.kind {
		case 6:
			page.layout.styles.apply(&s, 0)
			page.layout.numbering.apply(&s, 0)
		case 5, 7, 8:
			page.layout.styles.apply(&s, 1)
			page.layout.numbering.apply(&s, 1)
		}
		page.layout.styles.apply(&s, b.kind)
		page.layout.numbering.apply(&s, b.kind)
	}
	return s
}

type pptRun struct {
	end    int
	level  uint16
	raw    []byte
	number pptNumber
}

// Style offsets count UTF-16 units, including a final implicit CR. Broken
// optional formatting must not truncate, duplicate or shift the actual text.
func (b pptText) runs() (paras, chars []pptRun) {
	r := pptReader{data: b.style}
	extra := pptReader{data: b.style9}
	group, previous := 0, -1
	var number pptNumber
	for _, paragraph := range []bool{true, false} {
		for pos := 0; pos <= b.units; {
			count := int(r.u32())
			if count <= 0 || count > b.units+1-pos || len(paras)+len(chars) >= maxNodes {
				return nil, nil
			}
			pos += count
			run := pptRun{end: pos}
			if paragraph {
				run.level = min(r.u16(), 4)
			}
			start := r.data
			var test pptStyle
			if paragraph {
				r.paragraph(&test)
			} else {
				r.character(&test)
				if len(b.style9) > 0 {
					if id := int(test.flags>>10) & 15; id != previous {
						number = extra.runNumber()
						if id != group%16 {
							number = pptNumber{}
						}
						previous, group = id, group+1
					}
					run.number = number
				}
			}
			if r.bad {
				return nil, nil
			}
			run.raw = start[:len(start)-len(r.data)]
			if paragraph {
				paras = append(paras, run)
			} else {
				chars = append(chars, run)
			}
		}
	}
	return paras, chars
}

func (s pptStyle) paragraphXML(out *strings.Builder) {
	alignment := [...]string{"l", "ctr", "r", "just", "dist", "thaiDist", "justLow"}
	fmt.Fprintf(out, `<a:pPr lvl="%d" algn="%s"`, s.level, alignment[min(s.align, 6)])
	if s.margin > 0 || s.indent != 0 {
		fmt.Fprintf(out, ` marL="%d" indent="%d"`, pptEMU(max(0, int(s.margin))), pptEMU(int(s.indent)-int(s.margin)))
	}
	out.WriteString(">")
	spacing := func(key string, v int16) {
		if v < 0 {
			fmt.Fprintf(out, `<a:%s><a:spcPts val="%d"/></a:%s>`, key, -int(v)*100/8, key)
		} else if v > 0 {
			fmt.Fprintf(out, `<a:%s><a:spcPct val="%d"/></a:%s>`, key, int(v)*1000, key)
		}
	}
	spacing("lnSpc", s.line)
	spacing("spcBef", s.before)
	spacing("spcAft", s.after)
	if s.bulleted && s.number.enabled && s.number.start > 0 && int(s.number.scheme) < len(pptNumberTypes) {
		fmt.Fprintf(out, `<a:buAutoNum type="%s" startAt="%d"/>`, pptNumberTypes[s.number.scheme], s.number.start)
	} else if s.bulleted {
		c := rune(s.bullet)
		if c < 32 || !utf8.ValidRune(c) || c >= 0xfffe {
			c = '•'
		}
		fmt.Fprintf(out, `<a:buChar char="%s"/>`, escaped(string(c)))
	}
	fmt.Fprintf(out, `<a:defRPr sz="%d"/></a:pPr>`, int(s.size)*100)
}

func (w *pptSlideWriter) runXML(s pptStyle, text string) {
	out := &w.out
	fmt.Fprintf(out, `<a:r><a:rPr sz="%d"`, int(s.size)*100)
	if s.flags&1 != 0 {
		out.WriteString(` b="1"`)
	}
	if s.flags&2 != 0 {
		out.WriteString(` i="1"`)
	}
	if s.flags&4 != 0 {
		out.WriteString(` u="sng"`)
	}
	if s.baseline != 0 && s.baseline >= -100 && s.baseline <= 100 {
		fmt.Fprintf(out, ` baseline="%d"`, int(s.baseline)*1000)
	}
	out.WriteString(">")
	if color := w.textColor(s.color); color != "" {
		fmt.Fprintf(out, `<a:solidFill><a:srgbClr val="%s"/></a:solidFill>`, color)
	}
	if f := w.format.fonts[s.font]; f != "" {
		fmt.Fprintf(out, `<a:latin typeface="%s"/>`, f)
	}
	if f := w.format.fonts[s.eastAsian]; f != "" {
		fmt.Fprintf(out, `<a:ea typeface="%s"/>`, f)
	}
	out.WriteString(`</a:rPr><a:t>` + escaped(text) + `</a:t></a:r>`)
}

func (w *pptSlideWriter) paragraphs(b pptText) error {
	pf, cf := b.runs()
	pos, unit := 0, 0
	for {
		for len(pf) > 0 && unit >= pf[0].end {
			pf = pf[1:]
		}
		var p pptStyle
		if len(pf) == 0 {
			p = w.textStyle(b, 0)
		} else {
			p = w.textStyle(b, pf[0].level)
			r := pptReader{data: pf[0].raw}
			r.paragraph(&p)
		}
		for len(cf) > 0 && unit >= cf[0].end {
			cf = cf[1:]
		}
		if len(cf) > 0 {
			cf[0].number.apply(&p)
		}
		w.out.WriteString("<a:p>")
		p.paragraphXML(&w.out)
		for {
			for len(cf) > 0 && unit >= cf[0].end {
				cf = cf[1:]
			}
			s, end := p, b.units
			if len(cf) > 0 {
				r := pptReader{data: cf[0].raw}
				r.character(&s)
				end = cf[0].end
			}
			start := pos
			for pos < len(b.text) && unit < end {
				c, n := utf8.DecodeRuneInString(b.text[pos:])
				if c == '\r' || c == '\n' || c == '\v' {
					break
				}
				unit += utf16.RuneLen(c)
				pos += n
			}
			w.runXML(s, b.text[start:pos])
			if w.out.Len() > maxXML {
				return errLimit
			}
			if pos == len(b.text) || b.text[pos] == '\r' {
				break
			}
			if b.text[pos] == '\n' || b.text[pos] == '\v' {
				w.out.WriteString("<a:br/>")
				pos++
				unit++
			}
		}
		w.out.WriteString("</a:p>")
		if pos == len(b.text) {
			return nil
		}
		pos++
		unit++
		if pos < len(b.text) && b.text[pos] == '\n' {
			pos++
			unit++
		}
	}
}
