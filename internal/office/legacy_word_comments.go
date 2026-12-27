package office

import (
	"fmt"
	"sort"
)

type docCommentMark struct {
	cp  int
	xml string
}

func docXst(b []byte, limit int) (string, error) {
	if len(b) < 2 || docU16(b) > limit || 2+2*docU16(b) > len(b) {
		return "", errInvalid
	}
	units := make([]uint16, docU16(b))
	for i := range units {
		units[i] = legacyLE.Uint16(b[2+2*i:])
	}
	return legacyString(units)
}

// ATRDPre10 identifies an author by index and an annotation bookmark by
// tag. The reference, range and comment must all carry the same DOCX ID.
func (w *docReader) commentAttrs(records []byte, mainSize int) ([]string, error) {
	if len(records)/30 > maxNodes/3 {
		return nil, errLimit
	}
	owners, err := w.field(36)
	if err != nil {
		return nil, err
	}
	var names []string
	for len(owners) != 0 {
		name, err := docXst(owners, 55)
		if err != nil || len(names) >= 0x7fff {
			return nil, errInvalid
		}
		names = append(names, escaped(name))
		owners = owners[2+2*docU16(owners):]
	}
	ranges, err := w.commentRanges(mainSize)
	if err != nil {
		return nil, err
	}
	var attrs []string
	size := 0
	for i := 0; i < len(records); i += 30 {
		r := records[i:]
		initials, err := docXst(r[:20], 9)
		owner := docU16(r[20:])
		if err != nil || owner >= len(names) {
			return nil, errInvalid
		}
		attrs = append(attrs, ` w:author="`+names[owner]+`" w:initials="`+escaped(initials)+`"`)
		size += len(attrs[len(attrs)-1])
		if size > maxXML {
			return nil, errLimit
		}
		tag := legacyLE.Uint32(r[26:])
		if tag != 0xffffffff { // a point comment has only a reference
			span, ok := ranges[tag]
			if !ok {
				return nil, errInvalid
			}
			w.comments = append(w.comments,
				docCommentMark{span[0], fmt.Sprintf(`<w:commentRangeStart w:id="%d"/>`, len(attrs))},
				docCommentMark{span[1], fmt.Sprintf(`<w:commentRangeEnd w:id="%d"/>`, len(attrs))})
		}
	}
	sort.SliceStable(w.comments, func(i, j int) bool { return w.comments[i].cp < w.comments[j].cp })
	return attrs, nil
}

// The SttbfAtnBkmk and PlcfAtnBkf arrays are parallel. Each BKF selects
// its own end in PlcfAtnBkl, so overlapping ranges need not end in order.
func (w *docReader) commentRanges(mainSize int) (map[uint32][2]int, error) {
	tags, err := w.field(37)
	if err != nil || len(tags) == 0 {
		return nil, err
	}
	if len(tags) < 6 || docU16(tags) != 0xffff || docU16(tags[4:]) != 10 {
		return nil, errInvalid
	}
	n := docU16(tags[2:])
	if n > 0x3ffc || len(tags) != 6+12*n {
		return nil, errInvalid
	}
	starts, err := w.field(42)
	if err != nil || len(starts) != 4+8*n {
		return nil, errInvalid
	}
	ends, err := w.field(43)
	if err != nil || len(ends) != 4+4*n {
		return nil, errInvalid
	}
	ranges := make(map[uint32][2]int, n)
	for i := range n {
		rec := tags[6+12*i:]
		tag := legacyLE.Uint32(rec[4:])
		j := docU16(starts[4*(n+1+i):])
		if _, dup := ranges[tag]; dup || j >= n || docU16(rec) != 0 || docU16(rec[2:]) != 0x100 {
			return nil, errInvalid
		}
		start, end := docU32(starts[4*i:]), docU32(ends[4*j:])
		if start < 0 || end <= start || end >= mainSize {
			return nil, errInvalid
		}
		ranges[tag] = [2]int{start, end}
	}
	return ranges, nil
}
