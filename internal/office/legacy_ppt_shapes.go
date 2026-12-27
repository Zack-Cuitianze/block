package office

import (
	"fmt"
	"strings"
)

type pptSlideWriter struct {
	format  *pptFormat
	archive *legacyArchive
	masters []*pptPage
	scheme  []byte
	images  map[uint32]int
	out     strings.Builder
	rels    strings.Builder
	id      int
}

func (p *pptPage) formattedSlide(a *legacyArchive, width, height, index int) (string, string, error) {
	w := pptSlideWriter{format: p.format, archive: a, images: make(map[uint32]int), id: 1}
	// A slide may have a title master between it and the main master.
	if master := p.format.masters[p.layout.masterID]; master != nil {
		if base := p.format.masters[master.layout.masterID]; base != nil && base != master {
			w.masters = append(w.masters, base)
		}
		w.masters = append(w.masters, master)
	}
	var background pptProps
	var artwork []*pptPage
	for _, source := range append(w.masters, p) {
		l := &source.layout
		if len(l.scheme) != 0 && (w.scheme == nil || l.flags&2 == 0) {
			w.scheme = l.scheme
		}
		if background == nil || l.flags&4 == 0 {
			background = l.background
		}
		if l.flags&1 == 0 {
			artwork = nil
		}
		artwork = append(artwork, source)
	}
	w.out.WriteString(p.slideStart())
	w.out.WriteString(`<p:bg><p:bgPr>`)
	if rel, err := w.picture(background[0x186]); err != nil {
		return "", "", err
	} else if rel != 0 {
		w.blip("a", rel, background)
	} else {
		w.fill(background, 0x181, w.schemeColor(0))
	}
	w.out.WriteString(`</p:bgPr></p:bg>` + pptShapeTree)
	bounds := pptRect{w: width, h: height}
	for _, source := range artwork {
		if err := w.boxes(source.boxes, bounds); err != nil {
			return "", "", err
		}
	}
	if err := w.boxes(w.footerBoxes(p, index), bounds); err != nil {
		return "", "", err
	}
	w.out.WriteString(pptEndTree + `</p:sld>`)
	return w.out.String(), w.rels.String(), nil
}

func (w *pptSlideWriter) schemeColor(i uint32) string {
	if i < 8 && len(w.scheme) == 32 {
		return fmt.Sprintf("%X", w.scheme[4*i:4*i+3])
	}
	return ""
}

func pptRGB(c uint32) string {
	return fmt.Sprintf("%02X%02X%02X", byte(c), byte(c>>8), byte(c>>16))
}

func (w *pptSlideWriter) textColor(c uint32) string {
	if c>>24 == 0xfe {
		return pptRGB(c)
	}
	return w.schemeColor(c >> 24)
}

func (w *pptSlideWriter) fill(props pptProps, key uint16, color string) {
	if c, ok := props[key]; ok {
		switch c >> 24 {
		case 0, 4:
			color = pptRGB(c)
		case 8:
			color = w.schemeColor(c & 0xff)
		}
	}
	if color == "" {
		w.out.WriteString(`<a:noFill/>`)
		return
	}
	fmt.Fprintf(&w.out, `<a:solidFill><a:srgbClr val="%s">`, color)
	if opacity, ok := props[key+1]; ok && opacity < 65536 {
		fmt.Fprintf(&w.out, `<a:alpha val="%d"/>`, int64(opacity)*100000/65536)
	}
	w.out.WriteString(`</a:srgbClr></a:solidFill>`)
}

func (p pptProps) enabled(key uint16, bit uint32, fallback bool) bool {
	if flags := p[key]; flags&(bit<<16) != 0 {
		return flags&bit != 0
	}
	return fallback
}

// Inherit geometry and appearance only. Placeholder prompt text, field marks
// and a master's sample paragraphs do not belong to the presentation slide.
func (w *pptSlideWriter) inherit(b *pptBox, shape *pptShape) {
	if shape.props[0x301] == 0 {
		return
	}
	for i := len(w.masters) - 1; i >= 0; i-- {
		base, ok := w.masters[i].layout.placeholders[shape.props[0x301]]
		if !ok {
			continue
		}
		if b.w <= 0 || b.h <= 0 {
			b.pptRect = base.pptRect
		}
		props := make(pptProps)
		for k, v := range base.shape.props {
			props[k] = v
		}
		for k, v := range shape.props {
			props[k] = v
		}
		shape.props = props
		break
	}
}

func (w *pptSlideWriter) boxes(boxes []pptBox, bounds pptRect) error {
	for i, b := range boxes {
		if w.out.Len() > maxXML {
			return errLimit
		}
		var s pptShape
		if b.shape != nil {
			s = *b.shape
			w.inherit(&b, &s)
		}
		if b.w < 0 || b.h < 0 || (b.w == 0 || b.h == 0) && pptGeometry[s.kind] != "line" {
			if b.text == "" {
				continue
			}
			// No usable source anchor. Keep every unmatched outline body
			// editable, in the order it appeared on this slide.
			h := max(1, bounds.h*9/10/len(boxes))
			b.pptRect = pptRect{bounds.x + bounds.w/20, bounds.y + bounds.h/20 + i*h, bounds.w * 9 / 10, h}
		}
		if len(s.children) != 0 {
			if table := s.table(); table != nil {
				if err := w.table(table, b.pptRect, s); err != nil {
					return err
				}
				continue
			}
			w.begin("grpSp", "GrpSp", b.pptRect, s, 0)
			w.out.WriteString(`</p:grpSpPr>`)
			if err := w.boxes(s.children, s.group); err != nil {
				return err
			}
			w.out.WriteString(`</p:grpSp>`)
			continue
		}
		id := s.props[0x104]
		if id == 0 {
			id = s.props[0x186] // fillBlip
		}
		rel, err := w.picture(id)
		if err != nil {
			return err
		}
		path := s.customPaths()
		if rel == 0 && b.text == "" && path == "" && (s.kind == 75 || pptGeometry[s.kind] == "") {
			continue
		}
		if rel != 0 && b.text == "" && s.props[0x104] != 0 {
			w.begin("pic", "Pic", b.pptRect, s, rel)
			w.out.WriteString(`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>`)
			continue
		}
		w.begin("sp", "Sp", b.pptRect, s, 0)
		w.appearance(s, rel, path)
		w.out.WriteString(`</p:spPr>`)
		if b.text != "" {
			w.body(s.props)
			if err := w.paragraphs(b.pptText); err != nil {
				return err
			}
			w.out.WriteString(`</p:txBody>`)
		}
		w.out.WriteString(`</p:sp>`)
	}
	return nil
}

func (w *pptSlideWriter) begin(tag, nv string, r pptRect, s pptShape, rel int) {
	w.id++
	props := "spPr"
	if tag == "grpSp" {
		props = "grpSpPr"
	}
	fmt.Fprintf(&w.out, `<p:%s><p:nv%sPr><p:cNvPr id="%d" name="%s %d"`, tag, nv, w.id, nv, w.id-1)
	if s.props.enabled(0x3bf, 2, false) || s.props.enabled(0x3bf, 0x100, false) {
		w.out.WriteString(` hidden="1"`)
	}
	fmt.Fprintf(&w.out, `/><p:cNv%sPr`, nv)
	if tag == "sp" && (s.kind == 202 || s.kind == 0 && len(s.vertices) == 0) {
		w.out.WriteString(` txBox="1"`)
	}
	fmt.Fprintf(&w.out, `/><p:nvPr/></p:nv%sPr>`, nv)
	if rel != 0 {
		w.blip("p", rel, s.props)
	}
	prefix := "a"
	if tag == "graphicFrame" {
		prefix = "p"
	} else {
		fmt.Fprintf(&w.out, `<p:%s>`, props)
	}
	fmt.Fprintf(&w.out, `<%s:xfrm`, prefix)
	if angle := int32(s.props[4]); angle != 0 {
		fmt.Fprintf(&w.out, ` rot="%d"`, int64(angle)*60000/65536)
	}
	if s.flags&0x40 != 0 {
		w.out.WriteString(` flipH="1"`)
	}
	if s.flags&0x80 != 0 {
		w.out.WriteString(` flipV="1"`)
	}
	x, y, cx, cy := s.anchor(r)
	fmt.Fprintf(&w.out, `><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/>`, x, y, cx, cy)
	if tag == "grpSp" {
		g := s.group
		fmt.Fprintf(&w.out, `<a:chOff x="%d" y="%d"/><a:chExt cx="%d" cy="%d"/>`, pptEMU(g.x), pptEMU(g.y), pptEMU(g.w), pptEMU(g.h))
	}
	fmt.Fprintf(&w.out, `</%s:xfrm>`, prefix)
}

// Binary PowerPoint swaps the outer anchor's axes for quarter-turns. Undo
// that around its center in EMUs, leaving the group's child space intact.
func (s *pptShape) anchor(r pptRect) (x, y, cx, cy int64) {
	x, y, cx, cy = pptEMU(r.x), pptEMU(r.y), pptEMU(r.w), pptEMU(r.h)
	angle := int32(s.props[4]) % (180 << 16)
	if angle < 0 {
		angle += 180 << 16
	}
	if angle >= 45<<16 && angle < 135<<16 {
		x, y, cx, cy = x+(cx-cy)/2, y+(cy-cx)/2, cy, cx
	}
	return
}

func (w *pptSlideWriter) appearance(s pptShape, rel int, path string) {
	p := s.props
	geom := pptGeometry[s.kind]
	draw := (geom != "" || path != "") && s.kind != 75 && s.kind != 202 && !s.placeholder
	if path != "" {
		w.out.WriteString(`<a:custGeom><a:avLst/><a:gdLst/><a:ahLst/><a:cxnLst/><a:rect l="l" t="t" r="r" b="b"/><a:pathLst>`)
		w.out.WriteString(path)
		w.out.WriteString(`</a:pathLst></a:custGeom>`)
	} else {
		if geom == "" {
			geom = "rect"
		}
		fmt.Fprintf(&w.out, `<a:prstGeom prst="%s"><a:avLst/></a:prstGeom>`, geom)
	}
	_, filled := p[0x181]
	switch {
	case rel != 0:
		w.blip("a", rel, p)
	case geom != "line" && p.enabled(0x1bf, 16, draw || filled && !s.placeholder):
		if !filled {
			p = w.format.defaults
		}
		w.fill(p, 0x181, w.schemeColor(4))
	default:
		w.out.WriteString(`<a:noFill/>`)
	}
	p = s.props
	_, edged := p[0x1c0]
	if p.enabled(0x1ff, 8, draw || edged && !s.placeholder) {
		w.line("ln", p)
	}
}

func (w *pptSlideWriter) line(tag string, p pptProps) {
	width := p[0x1cb]
	if width == 0 || width > 20116800 {
		width = 9525
	}
	fmt.Fprintf(&w.out, `<a:%s w="%d">`, tag, width)
	if _, ok := p[0x1c0]; !ok {
		p = w.format.defaults
	}
	w.fill(p, 0x1c0, w.schemeColor(1))
	fmt.Fprintf(&w.out, `</a:%s>`, tag)
}

func (p pptProps) anchorText() string {
	switch p[0x87] {
	case 1, 4:
		return "ctr"
	case 2, 5, 7, 9:
		return "b"
	}
	return "t"
}

func (w *pptSlideWriter) body(p pptProps) {
	wrap := "square"
	if p[0x85] == 2 {
		wrap = "none"
	}
	fmt.Fprintf(&w.out, `<p:txBody><a:bodyPr anchor="%s" wrap="%s"`, p.anchorText(), wrap)
	w.margins(p, [4]string{"lIns", "tIns", "rIns", "bIns"})
	w.out.WriteString(`><a:normAutofit/></a:bodyPr><a:lstStyle/>`)
}

func (w *pptSlideWriter) margins(p pptProps, keys [4]string) {
	for i, key := range keys {
		if v, ok := p[0x81+uint16(i)]; ok {
			fmt.Fprintf(&w.out, ` %s="%d"`, key, int32(v))
		}
	}
}
