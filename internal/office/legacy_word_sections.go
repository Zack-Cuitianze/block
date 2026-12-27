package office

import (
	"fmt"
	"strings"
)

// PlcfFldMom and PlcfFldHdr use positions relative to their own story.
// Recognize only simple page counters. Neither the cache nor a field type
// alone is sufficient to identify an instruction as safe to recalculate.
func (w *docReader) readPageFields(field, first, last int) error {
	plc, err := w.field(field)
	if err != nil || len(plc) == 0 {
		return err
	}
	if len(plc) < 4 || (len(plc)-4)%6 != 0 {
		return errInvalid
	}
	n := (len(plc) - 4) / 6
	if n > maxNodes {
		return errLimit
	}
	marks := plc[4*(n+1):]
	for i := 0; i+1 < n; i++ {
		if marks[2*i]&31 != 0x13 {
			continue
		}
		j := i + 1
		if marks[2*j]&31 == 0x14 {
			j++
		}
		if j == n || marks[2*j]&31 != 0x15 {
			continue // nested fields
		}
		start, stop, end := docU32(plc[4*i:]), docU32(plc[4*i+4:]), docU32(plc[4*j:])
		if start < 0 || start >= stop || stop > end || end >= last-first || stop-start > 128 {
			continue
		}
		instr, err := legacyString(w.chars[first+start+1 : first+stop])
		if err != nil {
			continue
		}
		words := strings.Fields(strings.ToUpper(instr))
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case "PAGE", "NUMPAGES", "SECTION", "SECTIONPAGES":
		default:
			continue
		}
		tail := words[1:]
		for len(tail) >= 2 && tail[0] == `\*` && (tail[1] == "ARABIC" || tail[1] == "MERGEFORMAT") {
			tail = tail[2:]
		}
		if len(tail) != 0 {
			continue
		}
		lock := ""
		if marks[2*j+1]&0x10 != 0 {
			lock = ` w:fldLock="1"`
		}
		if w.pageFields == nil {
			w.pageFields = make(map[int]string)
		}
		w.pageFields[first+start] = `<w:fldChar w:fldCharType="begin"` + lock + `/><w:instrText xml:space="preserve"> ` + strings.Join(words, " ") + ` </w:instrText>`
	}
	return nil
}

// Plcfsed records identify section boundaries. Only a form feed at one of
// those CPs is a section mark; the others remain manual page breaks.
func (w *docReader) sections(a *legacyArchive, rels *strings.Builder, main, first, last int) (string, error) {
	sed, err := w.field(6)
	if err != nil {
		return "", err
	}
	if len(sed) == 0 && first == last {
		return "<w:sectPr/>", nil
	}
	if len(sed) < 20 || (len(sed)-4)%16 != 0 || docU32(sed) != 0 {
		return "", errInvalid
	}
	n := (len(sed) - 4) / 16
	if n > 4096 {
		return "", errLimit
	}
	w.breaks = make(map[int]string)
	var hdd []byte
	if first != last {
		hdd, err = w.field(11)
		if err != nil || len(hdd) < 4*(8+6*n) || docU32(hdd) != 0 {
			return "", errInvalid
		}
		// The first six sub-stories describe footnote/endnote separators.
		// Word supplies the default rules. Do not discard a custom label.
		separatorEnd := docU32(hdd[24:])
		if separatorEnd < 0 || separatorEnd > last-first {
			return "", errInvalid
		}
		for _, c := range w.chars[first : first+separatorEnd] {
			if c != 3 && c != 4 && c != '\r' {
				return "", errInvalid
			}
		}
		dop, err := w.field(31)
		if err != nil {
			return "", err
		}
		if len(dop) > 0 && dop[0]&1 != 0 {
			a.add("word/settings.xml", "wordprocessingml.settings", "<w:settings"+legacyWordNS+"><w:evenAndOddHeaders/></w:settings>")
			rels.WriteString(legacyRel(4, "settings", "settings.xml"))
		}
	}
	var final string
	for i := range n {
		p := docProps{}
		fc := docU32(sed[4*(n+1)+12*i+2:])
		if uint32(fc) != 0xffffffff {
			if fc < 0 || fc > len(w.doc)-2 {
				return "", errInvalid
			}
			end := fc + 2 + docU16(w.doc[fc:])
			if end > len(w.doc) {
				return "", errInvalid
			}
			if err = w.apply(p, w.doc[fc+2:end], true, false); err != nil {
				return "", err
			}
		}
		var refs strings.Builder
		if len(hdd) > 0 {
			for j, kind := range [...]string{"header", "header", "footer", "footer", "header", "footer"} {
				slot := 6*(i+1) + j
				start, end := docU32(hdd[4*slot:]), docU32(hdd[4*slot+4:])
				if start < 0 || start > end || end > last-first {
					return "", errInvalid
				}
				if start == end {
					continue
				}
				if w.chars[first+end-1] != '\r' {
					return "", errInvalid
				}
				xml, err := w.story(first+start, first+end-1, nil)
				if err != nil {
					return "", err
				}
				name := fmt.Sprintf("%s%d", kind, slot)
				tag := "hdr"
				if kind == "footer" {
					tag = "ftr"
				}
				a.add("word/"+name+".xml", "wordprocessingml."+kind, "<w:"+tag+legacyWordNS+docDrawingNS+">"+xml+"</w:"+tag+">")
				w.finishPart(a, name, nil)
				if a.err != nil {
					return "", a.err
				}
				rels.WriteString(legacyRel(slot, kind, name+".xml"))
				typ := [...]string{"even", "default", "even", "default", "first", "first"}[j]
				fmt.Fprintf(&refs, `<w:%sReference w:type="%s" r:id="rId%d"/>`, kind, typ, slot)
			}
		}
		section := p.sectionXML(refs.String())
		if i == n-1 {
			final = section
			break
		}
		cp := docU32(sed[4*(i+1):]) - 1
		if cp < 0 || cp >= main || w.chars[cp] != '\f' || cp < docU32(sed[4*i:]) {
			return "", errInvalid
		}
		w.breaks[cp] = section
	}
	return final, nil
}

func (p docProps) sectionXML(refs string) string {
	var b strings.Builder
	b.WriteString("<w:sectPr>")
	b.WriteString(refs)
	if code := p[0x3009]; len(code) == 1 && code[0] < 5 {
		fmt.Fprintf(&b, `<w:type w:val="%s"/>`, [...]string{"continuous", "nextColumn", "nextPage", "evenPage", "oddPage"}[code[0]])
	}
	if width, height := p.value(0xb01f), p.value(0xb020); width > 0 && height > 0 {
		orient := ""
		if p.value(0x301d) != 0 {
			orient = ` w:orient="landscape"`
		}
		fmt.Fprintf(&b, `<w:pgSz w:w="%d" w:h="%d"%s/>`, width, height, orient)
	}
	if p[0xb021] != nil || p[0xb022] != nil || p[0x9023] != nil || p[0x9024] != nil {
		margin := func(key uint16, fallback int) int {
			if p[key] == nil {
				return fallback
			}
			if key == 0x9023 || key == 0x9024 {
				return docI16(p[key])
			}
			return p.value(key)
		}
		fmt.Fprintf(&b, `<w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d" w:header="%d" w:footer="%d" w:gutter="%d"/>`,
			margin(0x9023, 1440), margin(0xb022, 1800), margin(0x9024, 1440), margin(0xb021, 1800), margin(0xb017, 720), margin(0xb018, 720), p.value(0xb025))
	}
	if cols := p.value(0x500b); cols > 0 && cols <= 43 {
		fmt.Fprintf(&b, `<w:cols w:num="%d" w:space="%d"/>`, cols+1, p.value(0x900c))
	}
	if p.value(0x300a) != 0 {
		b.WriteString("<w:titlePg/>")
	}
	b.WriteString("</w:sectPr>")
	return b.String()
}
