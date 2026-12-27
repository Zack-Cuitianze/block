package office

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

func legacyWord(parts map[string][]byte) ([]byte, error) {
	return convertLegacyWord(parts, false)
}

func legacyFormattedWord(parts map[string][]byte) ([]byte, error) {
	return convertLegacyWord(parts, true)
}

// MS-DOC 2.4.1. The FIB's main-story character count excludes headers,
// annotations, footnotes and text-box stories that follow it in the piece table.
func convertLegacyWord(parts map[string][]byte, formatted bool) ([]byte, error) {
	doc := parts["WordDocument"]
	le := legacyLE
	if len(doc) < 426 || le.Uint16(doc) != 0xa5ec || le.Uint16(doc[2:]) < 0xc1 ||
		le.Uint16(doc[32:]) != 14 || le.Uint16(doc[62:]) != 22 || le.Uint16(doc[152:]) < 34 {
		return nil, errInvalid
	}
	flags := le.Uint16(doc[10:])
	if flags&0x8100 != 0 { // fEncrypted or fObfuscated
		return nil, errInvalid
	}
	table := parts["0Table"]
	if flags&0x200 != 0 {
		table = parts["1Table"]
	}
	// ccpText, ccpFtn, ccpHdd, ccpMcr, ccpAtn and ccpEdn use UTF-16 offsets.
	var starts [7]int
	for i := range 6 {
		length := int(le.Uint32(doc[76+i*4:]))
		if length < 0 || length > len(doc)-starts[i] {
			return nil, errInvalid
		}
		starts[i+1] = starts[i] + length
	}
	count := starts[6]
	if starts[1] == 0 {
		return nil, errInvalid
	}
	start, size := int(le.Uint32(doc[418:])), int(le.Uint32(doc[422:]))
	if count < 1 || count > len(doc) || start < 0 || size < 5 || start > len(table)-size {
		return nil, errInvalid
	}
	clx := table[start : start+size]
	w := docReader{doc: doc, table: table, data: parts["Data"]}
	// CLX starts with optional property records, followed by one Pcdt.
	for len(clx) >= 3 && clx[0] == 1 {
		skip := 3 + int(le.Uint16(clx[1:]))
		if skip > len(clx) {
			return nil, errInvalid
		}
		if formatted && len(w.prcs) < 1<<15 {
			w.prcs = append(w.prcs, clx[3:skip])
		}
		clx = clx[skip:]
	}
	if len(clx) < 21 || clx[0] != 2 || int(le.Uint32(clx[1:])) != len(clx)-5 || (len(clx)-9)%12 != 0 {
		return nil, errInvalid
	}
	plc := clx[5:]
	pieces := (len(plc) - 4) / 12
	positions, desc := plc[:4*(pieces+1)], plc[4*(pieces+1):]
	if le.Uint32(positions) != 0 {
		return nil, errInvalid
	}
	if formatted && pieces > maxNodes {
		return nil, errLimit
	}
	chars := make([]uint16, 0, count)
	for i := 0; i < pieces && len(chars) < count; i++ {
		end := min(count, int(le.Uint32(positions[4*(i+1):])))
		n := end - len(chars)
		if n < 0 {
			return nil, errInvalid
		}
		fc := le.Uint32(desc[8*i+2:])
		off := int(fc & 0x3fffffff)
		step := 2
		if fc&0x40000000 != 0 {
			step = 1
			if off%2 != 0 {
				return nil, errInvalid
			}
			off /= 2
			if off > len(doc)-n {
				return nil, errInvalid
			}
			for _, c := range doc[off : off+n] {
				// MS-DOC FcCompressed uses a subset of Windows-1252 mappings.
				if c >= 0x82 && c <= 0x8c || c >= 0x91 && c <= 0x9c || c == 0x9f {
					chars = append(chars, uint16(charmap.Windows1252.DecodeByte(c)))
				} else {
					chars = append(chars, uint16(c))
				}
			}
		} else {
			if off > len(doc)-2*n {
				return nil, errInvalid
			}
			for j := 0; j < n; j++ {
				chars = append(chars, le.Uint16(doc[off+2*j:]))
			}
		}
		if formatted && n > 0 {
			w.pieces = append(w.pieces, docPiece{end - n, end, off, step, le.Uint16(desc[8*i+6:])})
		}
	}
	if len(chars) != count {
		return nil, errInvalid
	}
	var a legacyArchive
	var rels strings.Builder
	w.chars = chars
	if formatted {
		// The text-only copy explicitly excludes text boxes and macro stories.
		// Never quietly discard a story in the formatted copy.
		if starts[3] != starts[4] || le.Uint32(doc[100:]) != 0 || le.Uint32(doc[104:]) != 0 {
			return nil, errInvalid
		}
		if err := w.loadFormatting(); err != nil {
			return nil, err
		}
		if err := w.readPageFields(16, 0, starts[1]); err != nil {
			return nil, err
		}
		if err := w.readPageFields(17, starts[2], starts[3]); err != nil {
			return nil, err
		}
		if err := w.readAnchors(starts[1], starts[2], starts[3]); err != nil {
			return nil, err
		}
	}
	refs := make(map[int]string)
	for i, notes := range []struct {
		kind         string
		field, story int
	}{{"footnote", 2, 1}, {"endnote", 46, 5}, {"comment", 4, 4}} {
		if notes.kind == "comment" && !formatted {
			continue
		}
		first, last := starts[notes.story], starts[notes.story+1]
		if first == last {
			continue
		}
		notesXML, err := w.notes(notes.kind, notes.field, first, last, refs, starts[1])
		if err != nil {
			return nil, err
		}
		name := notes.kind + "s"
		a.add("word/"+name+".xml", "wordprocessingml."+name, notesXML)
		w.finishPart(&a, name, nil)
		rels.WriteString(legacyRel(i+1, name, name+".xml"))
	}
	section, ns := "<w:sectPr/>", legacyWordNS
	if formatted {
		var err error
		section, err = w.sections(&a, &rels, starts[1], starts[2], starts[3])
		if err != nil {
			return nil, err
		}
		ns += docDrawingNS
	}
	body, err := w.render(0, starts[1], refs)
	if err != nil {
		return nil, err
	}
	if len(w.lists) > 0 {
		numbering, err := w.numbering()
		if err != nil {
			return nil, err
		}
		a.add("word/numbering.xml", "wordprocessingml.numbering", numbering)
		rels.WriteString(legacyRel(5, "numbering", "numbering.xml"))
	}
	a.add("word/document.xml", "wordprocessingml.document.main", `<w:document`+ns+`><w:body>`+body+section+`</w:body></w:document>`)
	w.finishPart(&a, "document", &rels)
	w.addImages(&a)
	return a.finish("word/document.xml")
}

const legacyWordNS = ` xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`

func (w *docReader) render(first, last int, refs map[int]string) (string, error) {
	if len(w.pieces) == 0 {
		return legacyWordText(w.chars[first:last], refs)
	}
	return w.story(first, last, refs)
}

// PlcffndRef/PlcfendRef associate each main-story reference with a range in
// the separate notes story. Its final extra sentinel is not another note.
func (w *docReader) notes(kind string, field, first, last int, refs map[int]string, mainSize int) (string, error) {
	positions, err := w.field(field)
	if err != nil {
		return "", err
	}
	ranges, err := w.field(field + 1)
	if err != nil {
		return "", err
	}
	stride := 6 // CP and FRD
	if kind == "comment" {
		stride = 34 // CP and ATRDPre10
	}
	n := (len(positions) - 4) / stride
	if n <= 0 || len(positions) != stride*n+4 || len(ranges) != 4*(n+2) || legacyLE.Uint32(ranges) != 0 {
		return "", errInvalid
	}
	var comments []string
	if kind == "comment" {
		comments, err = w.commentAttrs(positions[4*(n+1):], mainSize)
		if err != nil {
			return "", err
		}
	}
	var b strings.Builder
	ns := legacyWordNS
	if len(w.pieces) > 0 {
		ns += docDrawingNS
		// Only trailing guard paragraphs may follow the final referenced note.
		end := docU32(ranges[4*n:])
		if end < 0 || end > last-first {
			return "", errInvalid
		}
		for _, c := range w.chars[first+end : last] {
			if c != '\r' {
				return "", errInvalid
			}
		}
	}
	b.WriteString("<w:" + kind + "s" + ns + ">")
	for i := range n {
		if b.Len() > maxXML {
			return "", errLimit
		}
		pos := int(legacyLE.Uint32(positions[4*i:]))
		from, to := int(legacyLE.Uint32(ranges[4*i:])), int(legacyLE.Uint32(ranges[4*i+4:]))
		if pos < 0 || pos >= mainSize || refs[pos] != "" || from < 0 || to <= from || to > last-first {
			return "", errInvalid
		}
		marker, attrs, custom := "<w:"+kind+"Ref/>", "", ""
		if kind == "comment" {
			if w.chars[pos] != 5 {
				return "", errInvalid
			}
			marker, attrs = "<w:annotationRef/>", comments[i]
		} else if len(w.pieces) > 0 && docU16(positions[4*(n+1)+2*i:]) == 0 && w.chars[pos] != 2 {
			// The custom mark is already present in both stories.
			marker, custom = "", ` w:customMarkFollows="1"`
		}
		refs[pos] = fmt.Sprintf(`<w:%sReference w:id="%d"%s/>`, kind, i+1, custom)
		var marks map[int]string
		if marker != "" {
			marks = map[int]string{0: marker}
		}
		note, err := w.render(first+from, first+to, marks)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, `<w:%s w:id="%d"%s>%s</w:%s>`, kind, i+1, attrs, note, kind)
	}
	b.WriteString("</w:" + kind + "s>")
	return b.String(), nil
}

func legacyWordText(chars []uint16, refs map[int]string) (string, error) {
	text, err := legacyString(chars)
	if err != nil {
		return "", err
	}
	const paragraph = `<w:p><w:r><w:t xml:space="preserve">`
	const closeText = `</w:t>`
	const openText = `<w:t xml:space="preserve">`
	const end = `</w:r></w:p>`
	var b strings.Builder
	b.WriteString(paragraph)
	// Fields contain instructions followed by a cached display result. Nested
	// results must stay hidden when the enclosing field is still in its code.
	var fields []bool
	hidden, cp := 0, 0
	// The final cell marker immediately precedes a row marker. Keep the
	// pair as a paragraph break without shifting UTF-16 note offsets.
	text = strings.TrimSuffix(text, "\r")
	rowEnd := false
	for at, c := range text {
		if b.Len() > maxXML {
			return "", errLimit
		}
		if ref := refs[cp]; ref != "" && hidden == 0 {
			b.WriteString(closeText + ref + openText)
		}
		cp += utf16.RuneLen(c)
		switch c {
		case 0x13:
			fields = append(fields, true)
			hidden++
			continue
		case 0x14:
			if len(fields) == 0 || !fields[len(fields)-1] {
				return "", errInvalid
			}
			fields[len(fields)-1] = false
			hidden--
			continue
		case 0x15:
			if len(fields) == 0 {
				return "", errInvalid
			}
			if fields[len(fields)-1] {
				hidden--
			}
			fields = fields[:len(fields)-1]
			continue
		}
		if hidden != 0 {
			continue
		}
		switch c {
		case '\r':
			b.WriteString(closeText + end + paragraph)
		case 0x07:
			if rowEnd {
				rowEnd = false
				b.WriteString(closeText + end + paragraph)
				continue
			}
			if at+1 < len(text) && text[at+1] == 0x07 {
				rowEnd = true
				continue
			}
			fallthrough
		case '\t':
			b.WriteString(closeText + `<w:tab/>` + openText)
		case '\v', '\n':
			b.WriteString(closeText + `<w:br/>` + openText)
		case '\f':
			b.WriteString(closeText + end + `<w:p><w:pPr><w:pageBreakBefore/></w:pPr><w:r>` + openText)
		case 0x1e:
			b.WriteRune('\u2011')
		case 0x1f:
			b.WriteRune('\u00ad')
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			if c >= 0x20 {
				b.WriteRune(c)
			}
		}
	}
	if len(fields) != 0 {
		return "", errInvalid
	}
	b.WriteString(closeText + end)
	return b.String(), nil
}
