package office

// Only the well-defined PowerPoint 9 extension contains these records.
// Other program tags, including embedded binary payloads, stay opaque.
func (r pptRecord) ppt9(visit func(pptRecord)) {
	if r.kind != 5000 {
		return
	}
	_ = r.each(func(tag pptRecord) error {
		if tag.kind != 5002 {
			return nil
		}
		name, err := pptAt(tag.data, 0)
		if err != nil || name.kind != 4026 || string(name.data) != "_\x00_\x00_\x00P\x00P\x00T\x009\x00" {
			return nil
		}
		data, err := pptAt(tag.data, 8+len(name.data))
		if err != nil || data.kind != 5003 {
			return nil
		}
		return data.each(func(a pptRecord) error {
			visit(a)
			return nil
		})
	})
}

// Outline styling belongs to the slide ID and TextHeaderAtom ordinal, not
// the order in which the placeholder happens to occur in the drawing.
func (r pptRecord) outlineStyles(outlines map[uint32][]pptText) {
	var text *pptText
	_ = r.each(func(a pptRecord) error {
		if a.kind == 4012 && text != nil {
			text.style9 = a.data
		}
		text = nil
		if a.kind == 4015 && len(a.data) == 8 {
			boxes := outlines[legacyLE.Uint32(a.data)]
			if int(a.instance) < len(boxes) && boxes[a.instance].kind == legacyLE.Uint32(a.data[4:]) {
				text = &boxes[a.instance]
			}
		}
		return nil
	})
}

// MS-PPT TextAutoNumberSchemeEnum in wire order.
var pptNumberTypes = [...]string{
	"alphaLcPeriod", "alphaUcPeriod", "arabicParenR", "arabicPeriod",
	"romanLcParenBoth", "romanLcParenR", "romanLcPeriod", "romanUcPeriod",
	"alphaLcParenBoth", "alphaLcParenR", "alphaUcParenBoth", "alphaUcParenR",
	"arabicParenBoth", "arabicPlain", "romanUcParenBoth", "romanUcParenR",
	"ea1ChsPlain", "ea1ChsPeriod", "circleNumDbPlain", "circleNumWdWhitePlain",
	"circleNumWdBlackPlain", "ea1ChtPlain", "ea1ChtPeriod", "arabic1Minus",
	"arabic2Minus", "hebrew2Minus", "ea1JpnKorPlain", "ea1JpnKorPeriod",
	"arabicDbPlain", "arabicDbPeriod", "thaiAlphaPeriod", "thaiAlphaParenR",
	"thaiAlphaParenBoth", "thaiNumPeriod", "thaiNumParenR", "thaiNumParenBoth",
	"hindiAlphaPeriod", "hindiNumPeriod", "ea1JpnChsDbPeriod", "hindiNumParenR",
	"hindiAlpha1Period",
}

type pptNumber struct {
	scheme            uint16
	start             int16
	explicit, enabled bool
}

func (n pptNumber) apply(s *pptStyle) {
	if n.explicit {
		s.number.enabled = n.enabled
	}
	if n.start > 0 {
		s.number.scheme, s.number.start = n.scheme, n.start
	}
}

func (r *pptReader) numberLevel() pptNumber {
	var n pptNumber
	m := r.u32() // TextPFException9
	if m&0x800000 != 0 {
		r.u16() // picture bullet reference
	}
	if m&0x2000000 != 0 {
		n.explicit, n.enabled = true, r.u16() == 1
	}
	if m&0x1000000 != 0 {
		n.scheme, n.start = r.u16(), int16(r.u16())
	}
	if r.u32()&0x100000 != 0 { // TextCFException9.pp10runid
		r.u32()
	}
	return n
}

func (r *pptReader) runNumber() pptNumber {
	n := r.numberLevel()
	m := r.u32() // StyleTextProp9 also has a TextSIException.
	if m&0x40 != 0 {
		r.u16()
	}
	if m&0x20 != 0 {
		r.u32()
	}
	if m&0x207 != 0 || r.bad {
		r.bad = true
		return pptNumber{}
	}
	return n
}

type pptNumberStyles map[uint32][5]pptNumber

func (styles *pptNumberStyles) add(t pptRecord) {
	if t.kind != 4013 || t.instance > 8 { // TextMasterStyle9Atom
		return
	}
	r := pptReader{data: t.data}
	n := r.u16()
	if n > 5 {
		return
	}
	var levels [5]pptNumber
	for i := range n {
		levels[i] = r.numberLevel()
	}
	if r.bad {
		return
	}
	if *styles == nil {
		*styles = make(pptNumberStyles)
	}
	(*styles)[uint32(t.instance)] = levels
}

func (styles pptNumberStyles) apply(s *pptStyle, kind uint32) {
	if levels, ok := styles[kind]; ok {
		levels[s.level].apply(s)
	}
}
