package office

import "fmt"

type docAnchor struct {
	left, top, right, bottom int64 // EMUs
	flags, order             int
	props                    pptProps
	blip                     pptRecord
}

// A floating picture has three independent keys. PlcfSpa maps a character
// position to an FSP shape ID. Its pib selects a BStore slot, possibly a
// delayed BLIP in WordDocument. The character's PICF offset is irrelevant.
func (w *docReader) readAnchors(main, header, end int) error {
	var shapes [2]map[uint32]*docAnchor
	for part, span := range [2][2]int{{0, main}, {header, end}} {
		if span[0] == span[1] || docU16(w.doc[152:]) <= 40+part {
			continue
		}
		plc, err := w.field(40 + part)
		if err != nil {
			return err
		}
		if len(plc) == 0 {
			continue
		}
		if len(plc) < 4 || (len(plc)-4)%30 != 0 {
			return errInvalid
		}
		n := (len(plc) - 4) / 30
		if n > 9900 {
			return errLimit
		}
		if w.anchors == nil {
			w.anchors = make(map[int]*docAnchor)
		}
		shapes[part] = make(map[uint32]*docAnchor, n)
		for i := range n {
			cp := docU32(plc[4*i:])
			spa := plc[4*(n+1)+26*i:]
			id := legacyLE.Uint32(spa)
			if cp < 0 || cp >= span[1]-span[0] || w.chars[span[0]+cp] != 8 ||
				shapes[part][id] != nil || w.anchors[span[0]+cp] != nil {
				return errInvalid
			}
			emu := func(off int) int64 { return int64(int32(legacyLE.Uint32(spa[off:]))) * 635 }
			a := &docAnchor{left: emu(4), top: emu(8), right: emu(12), bottom: emu(16), flags: docU16(spa[20:])}
			w.anchors[span[0]+cp], shapes[part][id] = a, a
		}
	}
	if len(w.anchors) == 0 {
		return nil
	}
	data, err := w.field(50)
	if err != nil {
		return err
	}
	group, err := pptAt(data, 0)
	if err != nil || group.kind != 0xf000 {
		return errInvalid
	}
	art := pptFormat{pictures: w.doc}
	if err := art.drawingGroup(group); err != nil {
		return err
	}
	for data = data[8+len(group.data):]; len(data) > 0; {
		part := data[0]
		dg, err := pptAt(data, 1)
		if part > 1 || err != nil || dg.kind != 0xf002 {
			return errInvalid
		}
		order := 0
		err = dg.each(func(r pptRecord) error {
			if r.kind != 0xf003 { // OfficeArtSpgrContainer
				return nil
			}
			return r.each(func(shape pptRecord) error {
				if shape.kind != 0xf004 {
					return nil
				}
				order++
				id, props, err := docShape(shape)
				if err != nil {
					return err
				}
				if a := shapes[part][id]; a != nil {
					if a.order != 0 || props == nil {
						return errInvalid
					}
					a.order, a.props = order, props
					a.blip = art.blip(props[0x104])
				}
				return nil
			})
		})
		if err != nil {
			return err
		}
		data = data[9+len(dg.data):]
	}
	return nil
}

// Ignore application-specific ClientData. Do not substitute the preview
// of a deleted shape, an OLE object or a hidden drawing for a picture.
func docShape(shape pptRecord) (uint32, pptProps, error) {
	var id, flags uint32
	var p pptProps
	err := shape.each(func(prop pptRecord) error {
		switch prop.kind {
		case 0xf00a:
			if len(prop.data) != 8 {
				return errInvalid
			}
			id, flags = legacyLE.Uint32(prop.data), legacyLE.Uint32(prop.data[4:])
		case 0xf00b, 0xf121, 0xf122:
			// The two FOPT blocks may set different bits in the same
			// boolean property. Its upper half masks the values in use.
			old := p[0x3bf]
			p.read(prop)
			if next := p[0x3bf]; next != old {
				p[0x3bf] = old&^(next>>16) | next
			}
		}
		return nil
	})
	group := p[0x3bf]
	if flags&0x18 != 0 || group&(group>>16)&0x102 != 0 {
		p = nil
	}
	return id, p, err
}

func (a *docAnchor) position() (string, string) {
	flags, p := a.flags, a.props
	wr := (flags >> 5) & 15
	flag := func(bit uint32, fallback bool) bool {
		group := p[0x3bf]
		if group&(bit<<16) != 0 {
			return group&bit != 0
		}
		return fallback
	}
	behind := flag(0x20, wr == 3 && flags&0x4000 != 0)
	// In the absence of an alignment property, the Spa rectangle gives
	// the offset from the horizontal and vertical reference points.
	pos := func(value uint32, offset int64, near, far string) string {
		if value > 0 && value <= 5 {
			return "<wp:align>" + [6]string{"", near, "center", far, "inside", "outside"}[value] + "</wp:align>"
		}
		return fmt.Sprintf("<wp:posOffset>%d</wp:posOffset>", offset)
	}
	// Word's zero-based posrelh/posrelv supersede the legacy Spa origins.
	x, y := (flags>>1)&3, (flags>>3)&3
	if value, ok := p[0x390]; ok && value <= 3 {
		x = int(value)
	}
	if value, ok := p[0x392]; ok && value <= 3 {
		y = int(value)
	}
	h := [4]string{"margin", "page", "column", "character"}[x]
	v := [4]string{"margin", "page", "paragraph", "line"}[y]
	order := p[0x3aa]
	if order == 0 {
		order = uint32(a.order)
	}
	open := fmt.Sprintf(`<wp:anchor distL="%d" distT="%d" distR="%d" distB="%d" simplePos="0" relativeHeight="%d" behindDoc="%t" locked="%t" layoutInCell="%t" allowOverlap="%t">`+
		`<wp:simplePos x="0" y="0"/><wp:positionH relativeFrom="%s">%s</wp:positionH><wp:positionV relativeFrom="%s">%s</wp:positionV>`,
		p[0x384], p[0x385], p[0x386], p[0x387], order, behind, flags&0x8000 != 0, flag(0x8000, false), flag(0x200, true),
		h, pos(p[0x38f], a.left, "left", "right"), v, pos(p[0x391], a.top, "top", "bottom"))
	switch wr {
	case 1:
		return open, "<wp:wrapTopAndBottom/>"
	case 3:
		return open, "<wp:wrapNone/>"
	default:
		// Without an explicit contour use the picture's bounds.
		side := [...]string{"bothSides", "left", "right", "largest"}[(flags>>9)&3]
		return open, `<wp:wrapSquare wrapText="` + side + `"/>`
	}
}
