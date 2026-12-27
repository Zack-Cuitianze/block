package office

import (
	"fmt"
	"strings"
)

const docDrawingNS = ` xmlns:r="` + legacyRelNS + `" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"`

type docImage struct {
	name, kind string
	data       []byte
	cx, cy     int64
	crop       string
}

// Inline images are keyed by an offset into Data, floating ones by a
// uniquely anchored shape. The two address spaces must not collide.
type docImageRef struct {
	off    int
	anchor *docAnchor
}

// PICFAndOfficeArtData is indexed by sprmCPicLocation on the picture mark.
// Do not scan Data for image signatures: it can also contain unrelated,
// superseded or embedded object data.
func (w *docReader) readImage(off int) (docImage, error) {
	var im docImage
	if off < 0 || off > len(w.data)-68 {
		return im, errInvalid
	}
	b := w.data[off:]
	n := docU32(b)
	if n < 68 || n > len(b) || docU16(b[4:]) != 68 {
		return im, errInvalid
	}
	at := 68
	switch docU16(b[6:]) {
	case 100:
	case 102:
		if n <= at {
			return im, errInvalid
		}
		at += 1 + int(b[at]) // optional source file name, never a path to follow
	default:
		return im, errInvalid
	}
	shape, err := pptAt(b[:n], at)
	if err != nil || shape.kind != 0xf004 {
		return im, errInvalid
	}
	var props pptProps
	err = shape.each(func(r pptRecord) error {
		if r.kind == 0xf00b {
			props.read(r)
		}
		return nil
	})
	if err != nil {
		return im, err
	}
	slot, err := pptAt(b[:n], at+8+len(shape.data))
	if err != nil {
		return im, err
	}
	// Word and PowerPoint share MS-ODRAW OfficeArt BLIP records. Restrict
	// the decoder to this one embedded record with no delayed stream.
	art := pptFormat{blips: []pptRecord{slot}}
	im.cx = int64(docI16(b[28:])) * int64(docU16(b[32:])) * 635 / 1000
	im.cy = int64(docI16(b[30:])) * int64(docU16(b[34:])) * 635 / 1000
	return im.decode(art.blip(1), props)
}

func (im docImage) decode(blip pptRecord, props pptProps) (docImage, error) {
	if im.cx < 1 || im.cy < 1 {
		return im, errInvalid
	}
	im.data, im.kind = pptBitmap(blip)
	if len(im.data) == 0 {
		im.data, im.kind = pptMetafile(blip)
	}
	if len(im.data) == 0 {
		return im, errInvalid
	}
	crop := func(key uint16) int64 { return int64(int32(props[key])) * 100000 / 65536 }
	l, t, r, bottom := crop(0x102), crop(0x100), crop(0x103), crop(0x101)
	if l|t|r|bottom != 0 {
		im.crop = fmt.Sprintf(`<a:srcRect l="%d" t="%d" r="%d" b="%d"/>`, l, t, r, bottom)
	}
	return im, nil
}

func (w *docReader) picture(ref docImageRef) (string, error) {
	if w.imageIDs == nil {
		w.imageIDs = make(map[docImageRef]int)
	}
	id := w.imageIDs[ref]
	if id == 0 {
		if len(w.images) >= 9900 {
			return "", errLimit
		}
		var im docImage
		var err error
		if a := ref.anchor; a != nil {
			im.cx, im.cy = a.right-a.left, a.bottom-a.top
			im, err = im.decode(a.blip, a.props)
		} else {
			im, err = w.readImage(ref.off)
		}
		if err != nil {
			return "", err
		}
		w.work += len(im.data)
		if w.work > maxExpanded {
			return "", errLimit
		}
		id = len(w.images) + 1
		im.name = fmt.Sprintf("media/image%d.%s", id, strings.TrimPrefix(im.kind, "x-"))
		w.imageIDs[ref] = id
		w.images = append(w.images, im)
	}
	im := w.images[id-1]
	w.drawings++
	rel := 100000 + w.drawings
	w.imageRels.WriteString(legacyRel(rel, "image", im.name))
	open, wrap, close := "<wp:inline>", "", "</wp:inline>"
	if ref.anchor != nil {
		open, wrap = ref.anchor.position()
		close = "</wp:anchor>"
	}
	return fmt.Sprintf(`<w:drawing>%[6]s<wp:extent cx="%[1]d" cy="%[2]d"/>%[7]s<wp:docPr id="%[3]d" name="Image %[3]d"/>`+
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic>`+
		`<pic:nvPicPr><pic:cNvPr id="0" name="Image %[3]d"/><pic:cNvPicPr/></pic:nvPicPr>`+
		`<pic:blipFill><a:blip r:embed="rId%[4]d"/>%[5]s<a:stretch><a:fillRect/></a:stretch></pic:blipFill>`+
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%[1]d" cy="%[2]d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>`+
		`</pic:pic></a:graphicData></a:graphic>%[8]s</w:drawing>`, im.cx, im.cy, w.drawings, rel, im.crop, open, wrap, close), nil
}

func (w *docReader) finishPart(a *legacyArchive, name string, rels *strings.Builder) {
	w.parts++
	var prefix string
	if rels != nil {
		prefix = rels.String()
	}
	if prefix != "" || w.imageRels.Len() > 0 {
		w.parts++
		a.add("word/_rels/"+name+".xml.rels", "", legacyRels(prefix+w.imageRels.String()))
		w.imageRels.Reset()
	}
}

func (w *docReader) addImages(a *legacyArchive) {
	// Include the package relationships, content types and optional settings/numbering.
	if w.parts+len(w.images)+4 > 10000 {
		a.err = errLimit
		return
	}
	for _, im := range w.images {
		if a.err != nil {
			return
		}
		a.total += len(im.data)
		if a.total > maxExpanded {
			a.err = errLimit
			return
		}
		file, err := a.z.Create("word/" + im.name)
		if err == nil {
			_, err = file.Write(im.data)
		}
		if err != nil {
			a.err = err
			return
		}
		fmt.Fprintf(&a.types, `<Override PartName="/word/%s" ContentType="image/%s"/>`, im.name, im.kind)
	}
}
