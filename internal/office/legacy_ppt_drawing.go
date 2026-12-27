package office

import "strconv"

// Only the formatted copy reads OfficeArt. Resolve master references through
// the current document, never by looking for extra Slide records in the file.
type pptFormat struct {
	pictures        []byte
	blips           []pptRecord
	media           map[uint32]string
	mediaWork       int64
	parts           int
	masters         map[uint32]*pptPage
	fonts           map[uint16]string
	styles          pptStyles
	numbering       pptNumberStyles
	defaults        pptProps
	footer          *pptFooter
	firstNumber     int
	omitTitleFooter bool
}

type pptLayout struct {
	masterID     uint32
	flags        uint16
	scheme       []byte
	background   pptProps
	styles       pptStyles
	numbering    pptNumberStyles
	template     bool
	placeholders map[uint32]pptBox
	fields       [3]pptBox
	footer       *pptFooter
	titleSlide   bool
	hidden       bool
}

func (f *pptFormat) read(root pptRecord, index map[uint32]int, stream []byte, budget int, pages []pptPage) error {
	f.fonts = make(map[uint16]string)
	f.masters = make(map[uint32]*pptPage)
	f.media = make(map[uint32]string)
	outlines := make(map[uint32][]pptText, len(pages))
	for _, p := range pages {
		outlines[p.slideID] = p.outline
	}
	return root.each(func(r pptRecord) error {
		switch r.kind {
		case 1001:
			if len(r.data) >= 38 {
				f.firstNumber = int(legacyLE.Uint16(r.data[32:]))
				f.omitTitleFooter = r.data[37] != 0
			}
		case 4057: // Instance 4 contains fields for notes and handouts only.
			if r.instance == 3 {
				f.footer = pptReadFooter(r)
			}
		case 1010: // DocumentTextInfoContainer
			return r.each(f.textInfo)
		case 1035: // DrawingGroupContainer
			return r.each(f.drawingGroup)
		case 2000: // DocumentInfoList
			_ = r.each(func(tag pptRecord) error {
				tag.ppt9(func(atom pptRecord) {
					if atom.kind == 4014 {
						atom.outlineStyles(outlines)
					} else {
						f.numbering.add(atom)
					}
				})
				return nil
			})
		case 4080:
			if r.instance != 1 {
				return nil
			}
			return r.each(func(t pptRecord) error {
				if t.kind != 1011 || len(t.data) != 20 {
					return nil
				}
				at, ok := index[legacyLE.Uint32(t.data)]
				m, err := pptAt(stream, at)
				if !ok || err != nil || (m.kind != 1016 && m.kind != 1006) {
					return nil
				}
				budget -= 8 + len(m.data)
				if budget < 0 || len(f.masters) >= 4900 {
					return errLimit
				}
				page := &pptPage{format: f, layout: pptLayout{template: true, placeholders: make(map[uint32]pptBox)}}
				if err := page.drawing(m, &page.boxes, 0); err != nil {
					return err
				}
				f.masters[legacyLE.Uint32(t.data[12:])] = page
				return nil
			})
		}
		return nil
	})
}

func (f *pptFormat) textInfo(t pptRecord) error {
	switch t.kind {
	case 2005: // FontCollectionContainer
		return t.each(func(font pptRecord) error {
			if font.kind != 4023 || len(font.data) < 64 {
				return nil
			}
			var name []uint16
			for i := 0; i < 64; i += 2 {
				c := legacyLE.Uint16(font.data[i:])
				if c < 32 {
					break
				}
				name = append(name, c)
			}
			if s, err := legacyString(name); err == nil {
				f.fonts[font.instance] = escaped(s)
			}
			return nil
		})
	case 4003:
		f.styles.add(t)
	}
	return nil
}

func (f *pptFormat) drawingGroup(group pptRecord) error {
	if group.kind != 0xf000 {
		return nil
	}
	return group.each(func(t pptRecord) error {
		switch t.kind {
		case 0xf001: // BStore slots are one-based, including empty entries.
			return t.each(func(slot pptRecord) error {
				if len(f.blips) >= maxNodes {
					return errLimit
				}
				f.blips = append(f.blips, slot)
				return nil
			})
		case 0xf00b:
			f.defaults.read(t)
		}
		return nil
	})
}

func (l *pptLayout) read(r pptRecord) {
	switch r.kind {
	case 1007: // SlideAtom
		if len(r.data) >= 22 {
			l.titleSlide = legacyLE.Uint32(r.data) == 0
			l.masterID = legacyLE.Uint32(r.data[12:])
			l.flags = legacyLE.Uint16(r.data[20:])
		}
	case 1017: // SlideShowSlideInfoAtom.fHidden
		if len(r.data) >= 12 {
			l.hidden = legacyLE.Uint16(r.data[10:])&4 != 0
		}
	case 2032: // The other scheme atoms are alternatives, not the active palette.
		if r.instance == 1 && len(r.data) == 32 {
			l.scheme = r.data
		}
	case 4003:
		l.styles.add(r)
	case 5000:
		r.ppt9(l.numbering.add)
	case 4057:
		if r.instance == 0 {
			l.footer = pptReadFooter(r)
		}
	}
}

type pptFooter struct {
	flags      uint16
	date, text pptText
}

func pptReadFooter(r pptRecord) *pptFooter {
	var f pptFooter
	err := r.each(func(c pptRecord) error {
		if c.kind == 4058 && len(c.data) == 4 {
			f.flags = legacyLE.Uint16(c.data[2:])
		}
		if c.kind == 4026 { // UserDateAtom or FooterAtom, both UTF-16.
			c.kind = 4000
			switch c.instance {
			case 0:
				return f.date.readText(c)
			case 2:
				return f.text.readText(c)
			}
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return &f
}

// Use master field anchors and explicit source values only. Dynamic dates
// have no stored display text; never substitute the conversion date.
func (w *pptSlideWriter) footerBoxes(p *pptPage, index int) []pptBox {
	if p.layout.titleSlide && w.format.omitTitleFooter {
		return nil
	}
	f := w.format.footer
	var fields [3]pptBox
	for _, master := range w.masters {
		if master.layout.footer != nil {
			f = master.layout.footer
		}
		for i, box := range master.layout.fields {
			if box.shape != nil {
				fields[i] = box
			}
		}
	}
	if p.layout.footer != nil {
		f = p.layout.footer
	}
	if f == nil {
		return nil
	}
	var boxes []pptBox
	for i, box := range fields {
		if box.shape == nil {
			continue
		}
		pf, cf := box.runs()
		switch {
		case i == 0 && f.flags&7 == 5:
			box.pptText = f.date
		case i == 1 && f.flags&8 != 0:
			number := strconv.Itoa(w.format.firstNumber + index)
			box.pptText = pptText{text: number, units: len(number)}
		case i == 2 && f.flags&32 != 0:
			box.pptText = f.text
		default:
			continue
		}
		if box.text != "" {
			box.kind = 4
			// A master's single field mark expands to the whole fixed value.
			if len(pf) == 1 && len(cf) == 1 {
				n := uint32(box.units + 1)
				style := legacyLE.AppendUint32(nil, n)
				style = legacyLE.AppendUint16(style, pf[0].level)
				style = append(style, pf[0].raw...)
				style = legacyLE.AppendUint32(style, n)
				box.style = append(style, cf[0].raw...)
			}
			boxes = append(boxes, box)
		}
	}
	return boxes
}

type pptProps map[uint16]uint32

func (p *pptProps) read(r pptRecord) {
	p.readShape(r, nil)
}

// FOPT's fixed-width entries precede all variable data, in the same order.
// Never treat lengths of complex values as colors or picture references.
func (p *pptProps) readShape(r pptRecord, s *pptShape) {
	if int(r.instance) > len(r.data)/6 {
		return
	}
	if *p == nil {
		*p = make(pptProps)
	}
	tail := r.data[6*int(r.instance):]
	for i := 0; i < int(r.instance); i++ {
		field := r.data[6*i:]
		op := legacyLE.Uint16(field)
		key, value := op&0x3fff, legacyLE.Uint32(field[2:])
		if op&0x8000 == 0 {
			(*p)[key] = value
			continue
		}
		if s == nil {
			continue
		}
		if key == 0x146 && value != 0 {
			// A truncated segment array cannot be replaced by an inferred polygon.
			s.badSegments = true
		}
		size := int64(value)
		if (key == 0x145 || key == 0x146 || key == 0x3a0) && len(tail) >= 6 {
			n := int(legacyLE.Uint16(tail))
			stride := int(legacyLE.Uint16(tail[4:]))
			if stride == 0xfff0 { // Truncated POINTs have two signed 16-bit coordinates.
				stride = 4
			}
			dataSize := int64(n) * int64(stride)
			if size > 0 && size == dataSize {
				size += 6 // Older writers omit the IMsoArray header from the length.
			}
			if dataSize+6 <= size && size <= int64(len(tail)) {
				data := tail[6 : 6+dataSize]
				switch {
				case key == 0x145 && (stride == 4 || stride == 8):
					s.vertices, s.stride = data, stride
				case key == 0x146 && stride == 2:
					s.segments, s.badSegments = data, false
				case key == 0x3a0 && stride == 4:
					s.rows = n
				}
			}
		}
		tail = tail[min(size, int64(len(tail))):]
	}
}

type pptShape struct {
	kind               uint16
	id, flags          uint32
	props              pptProps
	placeholder        bool
	placement          byte
	group              pptRect
	children           []pptBox
	vertices, segments []byte
	badSegments        bool
	style9             []byte
	stride, rows       int
}

func (s *pptShape) read(r pptRecord, anchor *pptRect) error {
	switch r.kind {
	case 0xf009, 0xf00f: // FSPGR and ChildAnchor are left/top, unlike ClientAnchor.
		if len(r.data) != 16 {
			return errInvalid
		}
		if r.kind == 0xf009 {
			anchor = &s.group
		}
		n := func(i int) int { return int(int32(legacyLE.Uint32(r.data[i:]))) }
		*anchor = pptRect{n(0), n(4), n(8) - n(0), n(12) - n(4)}
	case 0xf00a: // OfficeArtFSP
		if len(r.data) == 8 {
			s.kind = r.instance
			s.id, s.flags = legacyLE.Uint32(r.data), legacyLE.Uint32(r.data[4:])
		}
	case 0xf00b, 0xf121, 0xf122:
		s.props.readShape(r, s)
	case 0xf011:
		return r.each(func(c pptRecord) error {
			if c.kind == 5000 {
				c.ppt9(func(atom pptRecord) {
					if atom.kind == 4012 { // StyleTextProp9Atom
						s.style9 = atom.data
					}
				})
			}
			if c.kind == 3011 && len(c.data) >= 5 { // PlaceholderAtom
				s.placeholder = true
				s.placement = c.data[4]
			}
			return nil
		})
	}
	return nil
}

var pptGeometry = map[uint16]string{
	1: "rect", 2: "roundRect", 3: "ellipse", 4: "diamond", 5: "triangle", 6: "rtTriangle",
	7: "parallelogram", 8: "trapezoid", 9: "hexagon", 10: "octagon", 11: "plus",
	12: "star5", 13: "rightArrow", 15: "homePlate", 20: "line", 32: "line", 56: "pentagon",
	66: "leftArrow", 67: "downArrow", 68: "upArrow", 69: "leftRightArrow",
	70: "upDownArrow", 75: "rect", 202: "rect",
}

func (s *pptShape) visible() bool {
	return s.props[0x104] != 0 || s.props[0x186] != 0 ||
		!s.placeholder && s.kind != 202 && (pptGeometry[s.kind] != "" || len(s.vertices) != 0)
}
