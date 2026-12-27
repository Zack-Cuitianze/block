package office

import (
	"fmt"
	"strings"
)

func (w *docReader) paragraph(at int) (docProps, int, error) {
	piece, pap, _ := w.lookup(at, w.papx)
	p := docProps{}
	style := 0
	if len(pap) >= 2 {
		style, pap = docU16(pap), pap[2:]
	}
	if err := w.applyStyle(p, style, true, 0); err != nil {
		return nil, 0, err
	}
	if err := w.apply(p, pap, true, false); err != nil {
		return nil, 0, err
	}
	if err := w.applyPiece(p, piece.prm, true); err != nil {
		return nil, 0, err
	}
	if id := p.listID(); id != 0 {
		if p.value(0x260a) > 8 {
			return nil, 0, errInvalid
		}
		if w.lists == nil {
			w.lists = make(map[int]bool)
		}
		w.lists[id] = true
	}
	return p, style, nil
}

func (p docProps) paragraphXML(section string) string {
	var b strings.Builder
	for _, flag := range []struct {
		code uint16
		name string
	}{
		{0x2406, "keepNext"}, {0x2405, "keepLines"}, {0x2407, "pageBreakBefore"}, {0x2431, "widowControl"},
	} {
		if p.value(flag.code) != 0 {
			b.WriteString("<w:" + flag.name + "/>")
		}
	}
	if id := p.listID(); id != 0 {
		fmt.Fprintf(&b, `<w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>`, p.value(0x260a), id)
	}
	if p.value(0x2441) != 0 {
		b.WriteString("<w:bidi/>")
	}
	if p[0xa413] != nil || p[0xa414] != nil || p[0x6412] != nil {
		fmt.Fprintf(&b, `<w:spacing w:before="%d" w:after="%d"`, p.value(0xa413), p.value(0xa414))
		if line := p[0x6412]; len(line) == 4 {
			size, rule := docI16(line), "atLeast"
			if docU16(line[2:]) == 1 {
				rule = "auto"
			} else if size < 0 {
				size, rule = -size, "exact"
			}
			if size > 0 {
				fmt.Fprintf(&b, ` w:line="%d" w:lineRule="%s"`, size, rule)
			}
		}
		b.WriteString("/>")
	}
	left, right, first := int16(p.value(0x845e)), int16(p.value(0x845d)), int(int16(p.value(0x8460)))
	if left != 0 || right != 0 || first != 0 {
		attr := "firstLine"
		if first < 0 {
			first, attr = -first, "hanging"
		}
		fmt.Fprintf(&b, `<w:ind w:left="%d" w:right="%d" w:%s="%d"/>`, left, right, attr, first)
	}
	if align := p[0x2461]; len(align) == 1 && align[0] < 5 {
		fmt.Fprintf(&b, `<w:jc w:val="%s"/>`, [...]string{"left", "center", "right", "both", "distribute"}[align[0]])
	}
	if lvl := p[0x2640]; len(lvl) == 1 && lvl[0] <= 9 {
		fmt.Fprintf(&b, `<w:outlineLvl w:val="%d"/>`, lvl[0])
	}
	b.WriteString(section)
	if b.Len() == 0 {
		return ""
	}
	return "<w:pPr>" + b.String() + "</w:pPr>"
}

func (w *docReader) runXML(p docProps) string {
	var b, fonts strings.Builder
	for _, font := range []struct {
		code uint16
		name string
	}{{0x4a4f, "ascii"}, {0x4a51, "hAnsi"}, {0x4a50, "eastAsia"}, {0x4a5e, "cs"}} {
		if id := p.value(font.code); p[font.code] != nil && id < len(w.fonts) && w.fonts[id] != "" {
			fmt.Fprintf(&fonts, ` w:%s="%s"`, font.name, w.fonts[id])
		}
	}
	if fonts.Len() > 0 {
		b.WriteString("<w:rFonts" + fonts.String() + "/>")
	}
	for _, flag := range []struct {
		code uint16
		name string
	}{
		{0x0835, "b"}, {0x085c, "bCs"}, {0x0836, "i"}, {0x085d, "iCs"}, {0x083b, "caps"}, {0x083a, "smallCaps"},
		{0x0837, "strike"}, {0x2a53, "dstrike"}, {0x0838, "outline"}, {0x0839, "shadow"}, {0x0858, "emboss"}, {0x0854, "imprint"},
	} {
		if p.value(flag.code) != 0 {
			b.WriteString("<w:" + flag.name + "/>")
		}
	}
	if p.value(0x083c) != 0 || p.value(0x0802) != 0 || p.value(0x0800) != 0 || p.value(0x0818) != 0 {
		b.WriteString("<w:vanish/>")
	}
	if p.value(0x0811) != 0 {
		b.WriteString("<w:webHidden/>")
	}
	if rgb := p[0x6870]; len(rgb) == 4 {
		if rgb[3] == 0 {
			fmt.Fprintf(&b, `<w:color w:val="%X"/>`, rgb[:3])
		}
	} else if color := p.value(0x2a42); color > 0 && color < len(docPalette) {
		fmt.Fprintf(&b, `<w:color w:val="%s"/>`, docPalette[color])
	}
	if v := int16(p.value(0x8840)); v != 0 {
		fmt.Fprintf(&b, `<w:spacing w:val="%d"/>`, v)
	}
	if v := int16(p.value(0x4845)); v != 0 {
		fmt.Fprintf(&b, `<w:position w:val="%d"/>`, v)
	}
	if size := p.value(0x4a43); size >= 2 && size <= 1638 {
		fmt.Fprintf(&b, `<w:sz w:val="%d"/>`, size)
	}
	if size := p.value(0x4a61); size >= 2 && size <= 1638 {
		fmt.Fprintf(&b, `<w:szCs w:val="%d"/>`, size)
	}
	if i := p.value(0x2a0c); i > 0 && i < len(docPalette) {
		colors := [...]string{"", "black", "blue", "cyan", "green", "magenta", "red", "yellow", "white", "darkBlue", "darkCyan", "darkGreen", "darkMagenta", "darkRed", "darkYellow", "darkGray", "lightGray"}
		fmt.Fprintf(&b, `<w:highlight w:val="%s"/>`, colors[i])
	}
	if i := p.value(0x2a3e); i != 0 {
		underline := map[int]string{1: "single", 2: "words", 3: "double", 4: "dotted", 6: "thick", 7: "dash", 9: "dotDash", 10: "dotDotDash", 11: "wave", 20: "dottedHeavy", 23: "dashedHeavy", 27: "wavyHeavy", 39: "dashLong", 43: "wavyDouble", 55: "dashLongHeavy"}[i]
		if underline == "" {
			underline = "single"
		}
		fmt.Fprintf(&b, `<w:u w:val="%s"/>`, underline)
	}
	if i := p.value(0x2a48); i == 1 || i == 2 {
		fmt.Fprintf(&b, `<w:vertAlign w:val="%s"/>`, [...]string{"", "superscript", "subscript"}[i])
	}
	if p.value(0x085a) != 0 {
		b.WriteString("<w:rtl/>")
	}
	if b.Len() == 0 {
		return ""
	}
	return "<w:rPr>" + b.String() + "</w:rPr>"
}

var docPalette = [...]string{"", "000000", "0000FF", "00FFFF", "00FF00", "FF00FF", "FF0000", "FFFF00", "FFFFFF", "000080", "008080", "008000", "800080", "800000", "808000", "808080", "C0C0C0"}

// Fields can span multiple character runs. Only page counters are live.
// Everything else (including external instructions) keeps its cached result.
type docFields struct {
	stack      []bool
	hidden     int
	references int
	live       bool
}

func (f *docFields) change(c uint16, page string, b *strings.Builder) error {
	switch c {
	case 0x13:
		if len(f.stack) > 1024 {
			return errLimit
		}
		if len(f.stack) == 0 && page != "" {
			f.live = true
			b.WriteString(page)
		}
		f.stack = append(f.stack, true)
		f.hidden++
	case 0x14:
		if len(f.stack) == 0 || !f.stack[len(f.stack)-1] {
			return errInvalid
		}
		f.stack[len(f.stack)-1] = false
		f.hidden--
		if len(f.stack) == 1 && f.live {
			b.WriteString(`<w:fldChar w:fldCharType="separate"/>`)
		}
	case 0x15:
		if len(f.stack) == 0 {
			return errInvalid
		}
		if f.stack[len(f.stack)-1] {
			f.hidden--
		}
		f.stack = f.stack[:len(f.stack)-1]
		if len(f.stack) == 0 && f.live {
			b.WriteString(`<w:fldChar w:fldCharType="end"/>`)
			f.live = false
		}
	}
	return nil
}

func (w *docReader) story(first, last int, refs map[int]string) (string, error) {
	var body strings.Builder
	var tables docTables
	var fields docFields
	var marks []docCommentMark
	if first == 0 {
		marks = w.comments
	}
	for start := first; start < last; {
		w.paragraphs++
		if w.paragraphs > maxNodes {
			return "", errLimit
		}
		end := start
		for end < last && w.chars[end] != '\r' && w.chars[end] != 7 && w.breaks[end] == "" {
			end++
		}
		p, style, err := w.paragraph(min(end, last-1))
		if err != nil {
			return "", err
		}
		cell := end < last && w.chars[end] == 7
		row := cell && p.value(0x2417) != 0
		depth := p.value(0x6649)
		if depth > 1 {
			cell, row = p.value(0x244b) != 0, p.value(0x244c) != 0
		} else if p.value(0x244b) != 0 || p.value(0x244c) != 0 {
			return "", errInvalid
		} else if cell || p.value(0x2416) != 0 {
			depth = 1
		}
		table, err := tables.level(&body, depth)
		if err != nil {
			return "", err
		}
		if row {
			if end != start || table.endRow(p) != nil {
				return "", errInvalid
			}
		} else {
			var para strings.Builder
			para.WriteString("<w:p>")
			para.WriteString(p.paragraphXML(w.breaks[end]))
			for at := start; ; {
				// A comment may start or end in the middle of a formatting
				// run. Its boundaries must be siblings of the runs.
				for len(marks) != 0 && marks[0].cp == at {
					para.WriteString(marks[0].xml)
					marks = marks[1:]
				}
				if at == end {
					break
				}
				piece, ch, limit := w.lookup(at, w.chpx)
				limit = min(limit, end)
				if len(marks) != 0 {
					if marks[0].cp < at {
						return "", errInvalid
					}
					limit = min(limit, marks[0].cp)
				}
				// A surrogate pair may straddle a piece or an FKP boundary.
				if limit < end && w.chars[limit-1] >= 0xd800 && w.chars[limit-1] <= 0xdbff {
					limit++
				}
				r := docProps{}
				if err = w.applyStyle(r, style, false, 0); err != nil {
					return "", err
				}
				if err = w.apply(r, ch, false, false); err != nil {
					return "", err
				}
				if err = w.applyPiece(r, piece.prm, false); err != nil {
					return "", err
				}
				content, err := w.runContent(at, limit, first, refs, r, &fields)
				if err != nil {
					return "", err
				}
				if content != "" {
					para.WriteString("<w:r>")
					para.WriteString(w.runXML(r))
					para.WriteString(content)
					para.WriteString("</w:r>")
				}
				if para.Len() > maxXML {
					return "", errLimit
				}
				at = limit
			}
			para.WriteString("</w:p>")
			if table != nil {
				table.append(para.String(), cell)
			} else {
				body.WriteString(para.String())
			}
		}
		if body.Len()+tables.size() > maxXML {
			return "", errLimit
		}
		start = end + 1
	}
	if len(fields.stack) != 0 || fields.references != len(refs) || len(marks) != 0 {
		return "", errInvalid
	}
	if _, err := tables.level(&body, 0); err != nil {
		return "", err
	}
	if body.Len() == 0 {
		return "<w:p/>", nil
	}
	return body.String(), nil
}

func (w *docReader) runContent(start, end, base int, refs map[int]string, p docProps, f *docFields) (string, error) {
	var b strings.Builder
	for at := start; at < end; {
		c := w.chars[at]
		if c >= 0x13 && c <= 0x15 {
			if err := f.change(c, w.pageFields[at], &b); err != nil {
				return "", err
			}
			at++
			continue
		}
		if f.hidden != 0 {
			at++
			continue
		}
		if ref := refs[at-base]; ref != "" {
			b.WriteString(ref)
			f.references++
		}
		switch c {
		case 1, 8:
			if p.value(0x0806) != 0 || p.value(0x080a) != 0 || p.value(0x0856) != 0 {
				return "", errInvalid
			}
			ref := docImageRef{off: p.value(0x6a03)}
			if c == 8 {
				ref = docImageRef{anchor: w.anchors[at]}
				if ref.anchor == nil {
					return "", errInvalid
				}
			} else if p[0x6a03] == nil {
				return "", errInvalid
			}
			pic, err := w.picture(ref)
			if err != nil {
				return "", err
			}
			b.WriteString(pic)
		case 2, 5:
			if refs[at-base] == "" {
				return "", errInvalid
			}
		case '\t':
			b.WriteString("<w:tab/>")
		case '\n', '\v':
			b.WriteString("<w:br/>")
		case '\f':
			b.WriteString(`<w:br w:type="page"/>`)
		case 0x0e:
			b.WriteString(`<w:br w:type="column"/>`)
		case 0x1e:
			b.WriteString("<w:t>\u2011</w:t>")
		case 0x1f:
			b.WriteString("<w:t>\u00ad</w:t>")
		default:
			if c < 32 {
				return "", errInvalid
			}
			to := at + 1
			for to < end && to-at < 65536 && w.chars[to] >= 32 && refs[to-base] == "" {
				to++
			}
			if to < end && w.chars[to-1] >= 0xd800 && w.chars[to-1] <= 0xdbff {
				to++
			}
			text, err := legacyString(w.chars[at:to])
			if err != nil {
				return "", err
			}
			b.WriteString(`<w:t xml:space="preserve">`)
			b.WriteString(escaped(text))
			b.WriteString("</w:t>")
			at = to - 1
		}
		if b.Len() > maxXML {
			return "", errLimit
		}
		at++
	}
	return b.String(), nil
}
