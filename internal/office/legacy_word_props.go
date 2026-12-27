package office

import (
	"sort"
	"strings"
	"unicode/utf16"
)

// Word 97 stores text positions (CPs) in UTF-16 units, but indexes formatting
// by file offsets (FCs). A fast-saved document can have its pieces out of
// physical order, and compressed and Unicode pieces can share one FKP.
type docReader struct {
	doc, table, data                  []byte
	chars                             []uint16
	pieces                            []docPiece
	prcs                              [][]byte
	chpx, papx                        []docRun
	styles                            []docStyle
	fonts                             []string
	breaks                            map[int]string
	pageFields                        map[int]string
	comments                          []docCommentMark
	lists                             map[int]bool
	images                            []docImage
	anchors                           map[int]*docAnchor
	imageIDs                          map[docImageRef]int
	imageRels                         strings.Builder
	drawings, work, paragraphs, parts int
}

type docPiece struct {
	start, end, fc, step int
	prm                  uint16
}

type docRun struct {
	start, end int
	props      []byte
}

type docStyle struct {
	base       int
	para, char []byte
}

// The keys are the MS-DOC Sprm codes. Keep operands as bounded views into
// the original streams, including color, table geometry and image offsets.
type docProps map[uint16][]byte

func docU16(b []byte) int { return int(legacyLE.Uint16(b)) }
func docU32(b []byte) int { return int(legacyLE.Uint32(b)) }
func docI16(b []byte) int { return int(int16(legacyLE.Uint16(b))) }

func (p docProps) value(k uint16) int {
	b := p[k]
	switch len(b) {
	case 1:
		return int(b[0])
	case 2:
		return docU16(b)
	case 4:
		return docU32(b)
	}
	return 0
}

func (w *docReader) field(i int) ([]byte, error) {
	at := 154 + 8*i
	if i >= docU16(w.doc[152:]) || at+8 > len(w.doc) {
		return nil, errInvalid
	}
	off, size := docU32(w.doc[at:]), docU32(w.doc[at+4:])
	if size == 0 {
		return nil, nil
	}
	if off < 0 || size < 0 || off > len(w.table)-size {
		return nil, errInvalid
	}
	return w.table[off : off+size], nil
}

func (w *docReader) loadFormatting() (err error) {
	if w.chpx, err = w.runs(12, 1); err != nil {
		return err
	}
	if w.papx, err = w.runs(13, 13); err != nil {
		return err
	}
	fonts, err := w.field(15)
	if err != nil {
		return err
	}
	// SttbfFfn contains a 4-byte header and a variable-length FFN per font.
	if len(fonts) >= 4 {
		count := docU16(fonts)
		fonts = fonts[4:]
		for len(fonts) > 0 && len(w.fonts) < count {
			n := int(fonts[0]) + 1
			if n < 42 || n > len(fonts) {
				return errInvalid
			}
			var name []uint16
			for i := 40; i+2 <= n && docU16(fonts[i:]) != 0; i += 2 {
				name = append(name, legacyLE.Uint16(fonts[i:]))
			}
			w.fonts = append(w.fonts, escaped(string(utf16.Decode(name))))
			fonts = fonts[n:]
		}
	}
	st, err := w.field(1)
	if err != nil || len(st) == 0 {
		return err
	}
	if len(st) < 6 {
		return errInvalid
	}
	offset, count, base := 2+docU16(st), docU16(st[2:]), docU16(st[4:])
	if offset < 6 || offset > len(st) || count > 4095 || base < 10 {
		return errInvalid
	}
	st = st[offset:]
	w.styles = make([]docStyle, count)
	for i := range w.styles {
		if len(st) < 2 {
			return errInvalid
		}
		n := docU16(st)
		if n > len(st)-2 {
			return errInvalid
		}
		b := st[2 : 2+n]
		st = st[2+n:]
		if n == 0 {
			continue
		}
		if len(b) < base+2 {
			return errInvalid
		}
		kind := docU16(b[2:]) & 15
		if kind != 1 && kind != 2 {
			continue
		}
		style := &w.styles[i]
		style.base = docU16(b[2:]) >> 4
		// STD starts with a fixed header and a counted, terminated UTF-16 name.
		pos := base + 4 + docU16(b[base:])*2
		for j := 0; j < min(3-kind, docU16(b[4:])&15); j++ {
			if pos+2 > len(b) {
				return errInvalid
			}
			length := docU16(b[pos:])
			pos += 2
			if pos+length > len(b) {
				return errInvalid
			}
			if kind == 1 && j == 0 {
				if length >= 2 {
					style.para = b[pos+2 : pos+length]
				}
			} else {
				style.char = b[pos : pos+length]
			}
			pos += length + (length & 1)
		}
	}
	return nil
}

// The PlcBte points at 512-byte ChpxFkp/PapxFkp pages. A paragraph's
// properties belong to its final paragraph, cell or row mark.
func (w *docReader) runs(field, stride int) ([]docRun, error) {
	plc, err := w.field(field)
	if err != nil || len(plc) == 0 {
		return nil, err
	}
	if len(plc) < 12 || (len(plc)-4)%8 != 0 {
		return nil, errInvalid
	}
	n := (len(plc) - 4) / 8
	if n > maxNodes {
		return nil, errLimit
	}
	var runs []docRun
	for i := range n {
		start, end := docU32(plc[4*i:]), docU32(plc[4*i+4:])
		pn := docU32(plc[4*(n+1+i):]) & 0x3fffff
		if start < 0 || start >= end || pn >= len(w.doc)/512 {
			return nil, errInvalid
		}
		page := w.doc[pn*512 : (pn+1)*512]
		count := int(page[511])
		header := 4 * (count + 1)
		if count == 0 || header+stride*count > 511 {
			return nil, errInvalid
		}
		for j := range count {
			a, b := max(start, docU32(page[j*4:])), min(end, docU32(page[j*4+4:]))
			if a >= b {
				continue
			}
			if len(runs) > 0 && runs[len(runs)-1].end > a {
				return nil, errInvalid
			}
			off := int(page[header+stride*j]) * 2
			var props []byte
			if off != 0 {
				if off < header+stride*count || off >= 511 {
					return nil, errInvalid
				}
				size := int(page[off])
				off++
				if stride == 13 {
					if size == 0 {
						size = int(page[off]) * 2
						off++
					} else {
						size = size*2 - 1
					}
					if size < 2 {
						return nil, errInvalid
					}
				}
				if off+size > 511 {
					return nil, errInvalid
				}
				props = page[off : off+size]
			}
			if len(runs) >= maxNodes {
				return nil, errLimit
			}
			runs = append(runs, docRun{a, b, props})
		}
	}
	return runs, nil
}

func (w *docReader) lookup(cp int, runs []docRun) (docPiece, []byte, int) {
	p := w.pieces[sort.Search(len(w.pieces), func(i int) bool { return w.pieces[i].end > cp })]
	fc := p.fc + (cp-p.start)*p.step
	i := sort.Search(len(runs), func(i int) bool { return runs[i].end > fc })
	if i == len(runs) {
		return p, nil, p.end
	}
	r := runs[i]
	if r.start > fc {
		return p, nil, min(p.end, cp+(r.start-fc+p.step-1)/p.step)
	}
	return p, r.props, min(p.end, cp+(r.end-fc+p.step-1)/p.step)
}

func (w *docReader) applyStyle(p docProps, index int, para bool, depth int) error {
	if index >= len(w.styles) {
		return nil
	}
	s := w.styles[index]
	if s.para == nil && s.char == nil {
		return nil
	}
	if depth > 32 {
		return errInvalid
	}
	if s.base != index {
		if err := w.applyStyle(p, s.base, para, depth+1); err != nil {
			return err
		}
	}
	if para {
		return w.apply(p, s.para, true, false)
	}
	return w.apply(p, s.char, false, true)
}

func (w *docReader) applyPiece(p docProps, prm uint16, para bool) error {
	if prm == 0 {
		return nil
	}
	if prm&1 != 0 {
		i := int(prm >> 1)
		if i >= len(w.prcs) {
			return errInvalid
		}
		return w.apply(p, w.prcs[i], para, false)
	}
	// Prm0 packs a one-byte property and a compact index, not a Sprm.
	code := [128]uint16{
		5: 0x2461, 7: 0x2405, 8: 0x2406, 9: 0x2407, 0x18: 0x2416, 0x19: 0x2417, 0x33: 0x2431,
		0x41: 0x0800, 0x43: 0x0802, 0x47: 0x0806, 0x4b: 0x080a, 0x4d: 0x2a0c,
		0x55: 0x0835, 0x56: 0x0836, 0x57: 0x0837, 0x58: 0x0838, 0x59: 0x0839,
		0x5a: 0x083a, 0x5b: 0x083b, 0x5c: 0x083c, 0x5e: 0x2a3e, 0x62: 0x2a42, 0x68: 0x2a48, 0x73: 0x2a53, 0x76: 0x0856,
	}[(prm>>1)&127]
	if code == 0 {
		return nil
	}
	return w.apply(p, []byte{byte(code), byte(code >> 8), byte(prm >> 8)}, para, false)
}

// A Prl's high three bits describe the operand width. Skipping an unfamiliar
// property by its declared size keeps the following properties aligned.
func (w *docReader) apply(p docProps, b []byte, para, indirect bool) error {
	w.work += len(b)
	if w.work > maxExpanded {
		return errLimit
	}
	for len(b) > 0 {
		if len(b) < 3 {
			return errInvalid
		}
		code := legacyLE.Uint16(b)
		b = b[2:]
		n := [8]int{1, 1, 2, 4, 2, 2, 0, 3}[code>>13]
		if n == 0 {
			switch code {
			case 0xd608, 0xd606: // TDefTable's count includes one size byte.
				if len(b) < 2 {
					return errInvalid
				}
				n, b = docU16(b)-1, b[2:]
			default:
				n, b = int(b[0]), b[1:]
				if code == 0xc615 && n == 255 && len(b) > 0 { // PChgTabs
					i := 1 + 4*int(b[0])
					if i >= len(b) {
						return errInvalid
					}
					n = i + 1 + 3*int(b[i])
				}
			}
		}
		if n < 0 || n > len(b) {
			return errInvalid
		}
		v := b[:n]
		b = b[n:]
		group := (code >> 10) & 7
		if para && group == 2 || !para && group != 2 {
			continue
		}
		switch code {
		case 0x664a: // sprmPDtap adjusts the existing table depth.
			depth := int64(p.value(0x6649)) + int64(int32(legacyLE.Uint32(v)))
			if depth < 0 || depth > 63 {
				return errInvalid
			}
			code, v = 0x6649, []byte{byte(depth)}
		case 0x6646, 0x6645: // PHugePapx points into Data, never an OLE object.
			off := docU32(v)
			if indirect || off < 0 || off > len(w.data)-2 {
				return errInvalid
			}
			end := off + 2 + docU16(w.data[off:])
			if end > len(w.data) {
				return errInvalid
			}
			if err := w.apply(p, w.data[off+2:end], true, true); err != nil {
				return err
			}
			continue
		case 0x4a30: // character style
			if indirect {
				return errInvalid
			}
			if err := w.applyStyle(p, docU16(v), false, 0); err != nil {
				return err
			}
		case 0x0835, 0x0836, 0x0837, 0x0838, 0x0839, 0x083a, 0x083b, 0x083c, 0x2a53, 0x085c, 0x085d:
			if v[0] == 128 {
				continue
			}
			if v[0] == 129 {
				v = []byte{byte(1 - (p.value(code) & 1))}
			}
		case 0x2a42:
			delete(p, 0x6870)
		case 0x2403:
			code = 0x2461
		case 0x840e:
			code = 0x845d
		case 0x840f:
			code = 0x845e
		case 0x8411:
			code = 0x8460
		}
		p[code] = v
	}
	return nil
}
