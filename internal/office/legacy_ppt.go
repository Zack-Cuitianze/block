package office

import "errors"

var ErrNoSlideText = errors.New("no slide text found")

// MS-PPT record offsets are relative to their containing stream. Containers
// are traversed only along the active presentation and its slide drawings.
type pptRecord struct {
	kind, instance uint16
	data           []byte
}

func pptAt(data []byte, offset int) (pptRecord, error) {
	if offset < 0 || offset > len(data)-8 {
		return pptRecord{}, errInvalid
	}
	tail := data[offset:]
	n := int(legacyLE.Uint32(tail[4:]))
	if n < 0 || n > len(tail)-8 {
		return pptRecord{}, errInvalid
	}
	return pptRecord{legacyLE.Uint16(tail[2:]), legacyLE.Uint16(tail) >> 4, tail[8 : 8+n]}, nil
}

func (r pptRecord) each(visit func(pptRecord) error) error {
	for pos := 0; pos < len(r.data); {
		child, err := pptAt(r.data, pos)
		if err != nil {
			return err
		}
		if err := visit(child); err != nil {
			return err
		}
		pos += 8 + len(child.data)
	}
	return nil
}

// Follow the user-edit chain backwards. The newest persist reference wins.
// Scanning the entire stream for strings can resurrect deleted slides.
func pptDirectory(user, stream []byte) (pptRecord, map[uint32]int, error) {
	current, err := pptAt(user, 0)
	le := legacyLE
	if err != nil || current.kind != 4086 || len(current.data) < 12 || le.Uint32(current.data[4:]) != 0xe391c05f {
		return pptRecord{}, nil, errInvalid // Includes password-protected files.
	}
	index := make(map[uint32]int)
	var main uint32
	last := len(stream)
	for at := int(le.Uint32(current.data[8:])); at != 0; {
		edit, err := pptAt(stream, at)
		if err != nil || at >= last || edit.kind != 4085 || len(edit.data) != 28 {
			return pptRecord{}, nil, errInvalid
		}
		if main == 0 {
			main = le.Uint32(edit.data[16:])
			if main == 0 {
				return pptRecord{}, nil, errInvalid
			}
		}
		dirPos := int(le.Uint32(edit.data[12:]))
		prev := int(le.Uint32(edit.data[8:]))
		dir, err := pptAt(stream, dirPos)
		if err != nil || dirPos <= prev || dirPos+8+len(dir.data) > at || (dir.kind != 6002 && dir.kind != 6001) {
			return pptRecord{}, nil, errInvalid
		}
		d := dir.data
		for len(d) > 0 {
			if len(d) < 4 {
				return pptRecord{}, nil, errInvalid
			}
			header := le.Uint32(d)
			d = d[4:]
			id, n := header&0xfffff, int(header>>20)
			if id == 0 || n == 0 || n > len(d)/4 {
				return pptRecord{}, nil, errInvalid
			}
			for i := 0; i < n; i++ {
				if _, seen := index[id]; !seen {
					index[id] = int(le.Uint32(d))
				}
				d = d[4:]
				id++
			}
			if len(index) > maxNodes {
				return pptRecord{}, nil, errLimit
			}
		}
		last, at = at, prev
	}
	pos, ok := index[main]
	root, err := pptAt(stream, pos)
	if !ok || err != nil || root.kind != 1000 {
		return pptRecord{}, nil, errInvalid
	}
	return root, index, nil
}

type pptRect struct{ x, y, w, h int }

type pptText struct {
	text   string
	kind   uint32
	units  int // UTF-16 code units, excluding the implicit last paragraph mark.
	style  []byte
	style9 []byte
}

type pptBox struct {
	pptRect
	pptText
	shape *pptShape
}

type pptPage struct {
	outline []pptText
	boxes   []pptBox
	slide   pptRecord
	slideID uint32
	format  *pptFormat
	layout  pptLayout
	count   int
}

func (b *pptText) readText(r pptRecord) error {
	if b == nil || b.text != "" {
		return errInvalid
	}
	width := 1
	if r.kind == 4000 {
		width = 2
	}
	if len(r.data)%width != 0 {
		return errInvalid
	}
	b.units = len(r.data) / width
	chars := make([]uint16, b.units)
	for i := range chars {
		if width == 1 {
			chars[i] = uint16(r.data[i])
		} else {
			chars[i] = legacyLE.Uint16(r.data[2*i:])
		}
		if chars[i] < 32 && chars[i] != '\r' && chars[i] != '\n' && chars[i] != '\t' && chars[i] != '\v' {
			return errInvalid
		}
	}
	s, err := legacyString(chars)
	b.text = s
	return err
}

func pptTextType(r pptRecord) uint32 {
	if len(r.data) == 4 {
		return legacyLE.Uint32(r.data)
	}
	return 4 // Tx_TYPE_OTHER
}

func (b pptText) title() bool { return b.kind == 0 || b.kind == 6 }

func legacyPresentation(user, stream []byte) ([]byte, error) {
	return readPresentation(user, stream, nil)
}

func legacyFormattedPresentation(parts map[string][]byte) ([]byte, error) {
	return readPresentation(parts["Current User"], parts["PowerPoint Document"], &pptFormat{pictures: parts["Pictures"]})
}

func readPresentation(user, stream []byte, format *pptFormat) ([]byte, error) {
	root, index, err := pptDirectory(user, stream)
	if err != nil {
		return nil, err
	}
	var list pptRecord
	var width, height int
	err = root.each(func(r pptRecord) error {
		switch r.kind {
		case 1001: // DocumentAtom
			if len(r.data) < 8 {
				return errInvalid
			}
			width, height = int(legacyLE.Uint32(r.data)), int(legacyLE.Uint32(r.data[4:]))
		case 4080: // SlideListWithText. Instance 1 is masters and 2 is notes.
			if r.instance == 0 {
				list = r
			}
		}
		return nil
	})
	if err != nil || width <= 0 || height <= 0 || width > 32256 || height > 32256 || list.data == nil {
		return nil, errInvalid
	}
	var pages []pptPage
	var page *pptPage
	var box *pptText
	seen := make(map[int]bool)
	budget := len(stream)
	err = list.each(func(r pptRecord) error {
		switch r.kind {
		case 1011: // SlidePersistAtom
			if len(r.data) != 20 {
				return errInvalid
			}
			at, ok := index[legacyLE.Uint32(r.data)]
			slide, err := pptAt(stream, at)
			if !ok || seen[at] || err != nil || slide.kind != 1006 {
				return errInvalid
			}
			seen[at] = true
			budget -= 8 + len(slide.data)
			if budget < 0 || len(pages) >= 4900 {
				return errLimit
			}
			pages = append(pages, pptPage{slide: slide, slideID: legacyLE.Uint32(r.data[12:]), format: format})
			page, box = &pages[len(pages)-1], nil
		case 3999: // TextHeaderAtom
			if page == nil || len(page.outline) >= 8 {
				return errInvalid
			}
			page.outline = append(page.outline, pptText{kind: pptTextType(r)})
			box = &page.outline[len(page.outline)-1]
		case 4000, 4008: // TextCharsAtom, TextBytesAtom
			return box.readText(r)
		case 4001: // StyleTextPropAtom belongs to this text body, not the slide.
			if box != nil {
				box.style = r.data
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return nil, errInvalid
	}
	if format != nil {
		if err := format.read(root, index, stream, budget, pages); err != nil {
			return nil, err
		}
	}
	hasText := false
	for i := range pages {
		page := &pages[i]
		if err := page.drawing(page.slide, &page.boxes, 0); err != nil {
			return nil, err
		}
		for _, b := range page.outline {
			if b.text != "" {
				page.boxes = append(page.boxes, pptBox{pptText: b})
			}
		}
		hasText = hasText || len(page.boxes) > 0
	}
	if format == nil && !hasText {
		return nil, ErrNoSlideText
	}
	return legacyPPTX(pages, width, height)
}

func (page *pptPage) drawing(r pptRecord, out *[]pptBox, depth int) error {
	if depth > 64 {
		return errLimit
	}
	leader := r.kind == 0xf003
	return r.each(func(child pptRecord) error {
		switch child.kind {
		case 1036, 0xf002, 0xf003: // Drawing, OfficeArtDgContainer, OfficeArtSpgrContainer
			return page.drawing(child, out, depth+1)
		case 0xf004: // OfficeArtSpContainer
			b, err := page.shape(child)
			if err != nil {
				return err
			}
			if page.format != nil {
				s := b.shape
				if s.flags&8 != 0 { // fDeleted
					return nil
				}
				if s.flags&0x400 != 0 { // fBackground
					page.layout.background = s.props
					return nil
				}
				if page.layout.template && s.placeholder {
					page.layout.placeholders[s.id] = b
					if s.placement >= 7 && s.placement <= 9 {
						page.layout.fields[s.placement-7] = b
					}
					return nil
				}
				if leader && s.flags&1 != 0 { // The root group has no page anchor.
					leader = false
					if b.w > 0 && b.h > 0 && s.group.w > 0 && s.group.h > 0 {
						*out = append(*out, b)
						out = &s.children
					}
					return nil
				}
				leader = false
			}
			if b.text != "" || page.format != nil && b.shape.visible() {
				if page.count >= 10000 {
					return errLimit
				}
				page.count++
				*out = append(*out, b)
			}
		default:
			if page.format != nil || child.kind == 1017 {
				page.layout.read(child)
			}
		}
		return nil
	})
}

func (page *pptPage) shape(r pptRecord) (pptBox, error) {
	b := pptBox{pptText: pptText{kind: 4}}
	if page.format != nil {
		b.shape = &pptShape{}
	}
	err := r.each(func(child pptRecord) error {
		switch child.kind {
		case 0xf010: // SmallRectStruct or RectStruct, in master units.
			v := child.data
			if len(v) != 8 && len(v) != 16 {
				return errInvalid
			}
			read := func(i int) int {
				if len(v) == 8 {
					return int(int16(legacyLE.Uint16(v[2*i:])))
				}
				return int(int32(legacyLE.Uint32(v[4*i:])))
			}
			b.x, b.y = read(1), read(0)
			b.w, b.h = read(2)-b.x, read(3)-b.y
		case 0xf00d: // OfficeArtClientTextbox
			return child.each(func(text pptRecord) error {
				switch text.kind {
				case 3998: // OutlineTextRefAtom indexes this slide's TextHeaderAtoms.
					if len(text.data) != 4 {
						return errInvalid
					}
					i := int(legacyLE.Uint32(text.data))
					if i < 0 || i >= len(page.outline) || b.text != "" {
						return errInvalid
					}
					b.pptText = page.outline[i]
					page.outline[i].text = ""
				case 3999:
					b.kind = pptTextType(text)
				case 4000, 4008:
					return b.readText(text)
				case 4001:
					b.style = text.data
				}
				return nil
			})
		default:
			if b.shape != nil {
				return b.shape.read(child, &b.pptRect)
			}
		}
		return nil
	})
	if b.shape != nil && len(b.style9) == 0 {
		b.style9 = b.shape.style9
	}
	return b, err
}

// A presentation stores slide and text box geometry in 576ths of an inch.
func pptEMU(v int) int64 { return int64(v) * 3175 / 2 }
