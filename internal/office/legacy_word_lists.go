package office

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// MS-OSHARED MSONFC values used by Word lists.
var docNumberFormat = [256]string{
	0: "decimal", 1: "upperRoman", 2: "lowerRoman", 3: "upperLetter", 4: "lowerLetter",
	5: "ordinal", 6: "cardinalText", 7: "ordinalText", 10: "ideographDigital",
	11: "japaneseCounting", 14: "decimalFullWidth", 15: "decimalHalfWidth", 18: "decimalEnclosedCircle",
	22: "decimalZero", 23: "bullet", 26: "decimalEnclosedFullstop", 27: "decimalEnclosedParen",
	28: "decimalEnclosedCircleChinese", 29: "ideographEnclosedCircle", 30: "ideographTraditional",
	31: "ideographZodiac", 32: "ideographZodiacTraditional", 33: "taiwaneseCounting", 34: "ideographLegalTraditional",
	35: "taiwaneseCountingThousand", 36: "taiwaneseDigital", 37: "chineseCounting",
	38: "chineseLegalSimplified", 39: "chineseCountingThousand", 40: "decimal", 255: "none",
}

func (p docProps) listID() int {
	id := int(int16(p.value(0x460b)))
	if id < 0 {
		id = -id
	}
	if id > 0x7fe {
		return 0
	}
	return id
}

// sprmPIlfo selects an LFO, whose lsid locates an LSTF. The LVL records
// immediately follow the fixed-size PlfLst, outside its advertised length.
func (w *docReader) numbering() (string, error) {
	lst, err := w.field(73)
	if err != nil || len(lst) < 2 || len(lst) != 2+28*docU16(lst) {
		return "", errInvalid
	}
	lfo, err := w.field(74)
	if err != nil || len(lfo) < 4 || docU32(lfo) < 0 || docU32(lfo) > (len(lfo)-4)/16 {
		return "", errInvalid
	}
	used := make(map[int]bool)
	for id := range w.lists {
		if id > docU32(lfo) {
			return "", errInvalid
		}
		used[docU32(lfo[4+16*(id-1):])] = true
	}
	at := docU32(w.doc[154+8*73:]) + len(lst)
	defs := make(map[int]int)
	var xml strings.Builder
	xml.WriteString("<w:numbering" + legacyWordNS + ">")
	for i := range docU16(lst) {
		record := lst[2+28*i:]
		key := docU32(record)
		n := 9
		if record[26]&1 != 0 {
			n = 1
		}
		if used[key] {
			defs[key] = i
			fmt.Fprintf(&xml, `<w:abstractNum w:abstractNumId="%d">`, i)
		}
		for level := range n {
			if at > len(w.table)-28 {
				return "", errInvalid
			}
			b := w.table[at:]
			pa, ch := int(b[25]), int(b[24])
			pos := 28 + pa + ch
			if pos+2 > len(b) {
				return "", errInvalid
			}
			length := docU16(b[pos:])
			at += pos + 2 + 2*length
			if at > len(w.table) {
				return "", errInvalid
			}
			if !used[key] {
				continue
			}
			fmtName := docNumberFormat[b[4]]
			if fmtName == "" || length > 512 {
				return "", errInvalid
			}
			var label strings.Builder
			units := make([]uint16, length)
			for j := range units {
				units[j] = legacyLE.Uint16(b[pos+2+2*j:])
			}
			for _, r := range utf16.Decode(units) {
				if r <= 8 {
					fmt.Fprintf(&label, "%%%d", r+1)
				} else {
					label.WriteRune(r)
				}
			}
			p, c := docProps{}, docProps{}
			if err := w.apply(p, b[28:28+pa], true, true); err != nil {
				return "", err
			}
			if err := w.apply(c, b[28+pa:pos], false, true); err != nil {
				return "", err
			}
			fmt.Fprintf(&xml, `<w:lvl w:ilvl="%d"><w:start w:val="%d"/><w:numFmt w:val="%s"/><w:lvlText w:val="%s"/>%s%s</w:lvl>`,
				level, docU32(b), fmtName, escaped(label.String()), p.paragraphXML(""), w.runXML(c))
			if xml.Len() > maxXML {
				return "", errLimit
			}
		}
		if used[key] {
			xml.WriteString("</w:abstractNum>")
		}
	}
	for i := range docU32(lfo) {
		if !w.lists[i+1] {
			continue
		}
		record := lfo[4+16*i:]
		idx, ok := defs[docU32(record)]
		// Overrides may replace a full level or restart a sequence. Do not
		// silently renumber those lists using the unmodified base definition.
		if !ok || record[12] != 0 {
			return "", errInvalid
		}
		fmt.Fprintf(&xml, `<w:num w:numId="%d"><w:abstractNumId w:val="%d"/></w:num>`, i+1, idx)
	}
	xml.WriteString("</w:numbering>")
	return xml.String(), nil
}
