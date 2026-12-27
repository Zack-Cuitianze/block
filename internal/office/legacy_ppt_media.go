package office

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
)

// A picture property is a BStore index, not its ordinal in the Pictures
// stream. Only copy referenced image records. Never follow a link or guess
// at an image by scanning the OLE data for its signature.
func (f *pptFormat) blip(id uint32) pptRecord {
	if id == 0 || id > uint32(len(f.blips)) {
		return pptRecord{}
	}
	r := f.blips[id-1]
	if r.kind == 0xf007 { // OfficeArtFBSE
		if len(r.data) < 36 {
			return pptRecord{}
		}
		embedded := 36 + int(r.data[33])
		var err error
		if embedded < len(r.data) {
			r, err = pptAt(r.data, embedded)
		} else if embedded == len(r.data) && r.instance != 0 {
			r, err = pptAt(f.pictures, int(legacyLE.Uint32(r.data[28:])))
		} else {
			return pptRecord{}
		}
		if err != nil {
			return pptRecord{}
		}
	}
	return r
}

func (f *pptFormat) bitmap(id uint32) ([]byte, string) {
	return pptBitmap(f.blip(id))
}

func pptBitmap(r pptRecord) ([]byte, string) {
	switch r.kind {
	case 0xf01d, 0xf01e, 0xf01f, 0xf029, 0xf02a: // JPEG, PNG, DIB, TIFF, CMYK JPEG
	default:
		return nil, ""
	}
	// One or two 16-byte UIDs, then a tag byte.
	start := 17 + 16*int(r.instance&1)
	if len(r.data) <= start {
		return nil, ""
	}
	raw := r.data[start:]
	if r.kind == 0xf01f && !bytes.HasPrefix(raw, []byte("BM")) {
		raw = pptBitmapFile(raw)
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 32768 || cfg.Height > 32768 ||
		int64(cfg.Width)*int64(cfg.Height) > 16<<20 {
		return nil, ""
	}
	switch kind {
	case "png", "jpeg", "gif", "bmp", "tiff":
		return raw, kind
	}
	return nil, ""
}

// Keep vector data for presentation editors that can paint it. Do not
// invoke a platform renderer or export an arbitrary compressed stream.
func pptMetafile(r pptRecord) ([]byte, string) {
	return pptReadMetafile(r, nil)
}

func pptReadMetafile(r pptRecord, work *int64) ([]byte, string) {
	if r.kind < 0xf01a || r.kind > 0xf01c {
		return nil, ""
	}
	start := 16 + 16*int(r.instance&1)
	if len(r.data) < start+34 {
		return nil, ""
	}
	h := r.data[start:]
	raw := h[34:]
	n := int64(legacyLE.Uint32(h))
	if n == 0 || n > maxXML || int(legacyLE.Uint32(h[28:])) != len(raw) || h[33] != 0xfe {
		return nil, ""
	}
	if work != nil {
		*work += n
		if *work > maxExpanded {
			return nil, ""
		}
	}
	switch h[32] {
	case 0:
		z, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, ""
		}
		defer z.Close()
		raw, err = io.ReadAll(io.LimitReader(z, n+1))
		if err != nil {
			return nil, ""
		}
	case 0xfe:
	default:
		return nil, ""
	}
	if int64(len(raw)) != n {
		return nil, ""
	}
	switch r.kind {
	case 0xf01a:
		if len(raw) >= 88 && legacyLE.Uint32(raw) == 1 && string(raw[40:44]) == " EMF" {
			return raw, "x-emf"
		}
	case 0xf01b:
		if len(raw) >= 18 && legacyLE.Uint16(raw[2:]) == 9 && legacyLE.Uint16(raw[4:]) == 0x300 {
			return raw, "x-wmf"
		}
	case 0xf01c:
		if len(raw) >= 14 && (string(raw[10:14]) == "\x00\x11\x02\xff" || string(raw[10:12]) == "\x11\x01") {
			return raw, "x-pict"
		}
	}
	return nil, ""
}

// A DIB omits the 14-byte bitmap file header. Its pixel offset also depends
// on the palette and any bit masks following a BITMAPINFOHEADER.
func pptBitmapFile(dib []byte) []byte {
	if len(dib) < 40 {
		return nil
	}
	le := legacyLE
	header := int(le.Uint32(dib))
	if header != 40 && header != 108 && header != 124 {
		return nil
	}
	colors := le.Uint32(dib[32:])
	if bits := le.Uint16(dib[14:]); colors == 0 && bits <= 8 {
		colors = 1 << bits
	}
	if colors > 256 {
		return nil
	}
	offset := header + 4*int(colors)
	if header == 40 && le.Uint32(dib[16:]) == 3 {
		offset += 12
	}
	if offset >= len(dib) {
		return nil
	}
	raw := make([]byte, 14+len(dib))
	copy(raw, "BM")
	le.PutUint32(raw[2:], uint32(len(raw)))
	le.PutUint32(raw[10:], uint32(offset+14))
	copy(raw[14:], dib)
	return raw
}

func (w *pptSlideWriter) picture(id uint32) (int, error) {
	if id == 0 {
		return 0, nil
	}
	if rel := w.images[id]; rel != 0 {
		return rel, nil
	}
	name, ok := w.format.media[id]
	if !ok {
		r := w.format.blip(id)
		var raw []byte
		var kind string
		if r.kind >= 0xf01a && r.kind <= 0xf01c {
			raw, kind = pptReadMetafile(r, &w.format.mediaWork)
		} else {
			w.format.mediaWork += int64(len(r.data))
			if w.format.mediaWork <= maxExpanded {
				raw, kind = pptBitmap(r)
			}
		}
		if w.format.mediaWork > maxExpanded {
			return 0, errLimit
		}
		if len(raw) > 0 {
			a := w.archive
			if a.err != nil {
				return 0, a.err
			}
			a.total += len(raw)
			w.format.parts++
			if a.total > maxExpanded || w.format.parts > 10000 {
				return 0, errLimit
			}
			name = fmt.Sprintf("image%d.%s", id, strings.TrimPrefix(kind, "x-"))
			file, err := a.z.Create("ppt/media/" + name)
			if err != nil {
				return 0, err
			}
			if _, err = file.Write(raw); err != nil {
				return 0, err
			}
			fmt.Fprintf(&a.types, `<Override PartName="/ppt/media/%s" ContentType="image/%s"/>`, name, kind)
		}
		w.format.media[id] = name
	}
	if name == "" {
		return 0, nil
	}
	rel := len(w.images) + 2 // rId1 belongs to the layout.
	w.images[id] = rel
	w.rels.WriteString(legacyRel(rel, "image", "../media/"+name))
	return rel, nil
}

func (w *pptSlideWriter) blip(tag string, id int, props pptProps) {
	fmt.Fprintf(&w.out, `<%s:blipFill><a:blip r:embed="rId%d"/>`, tag, id)
	if props[0x100]|props[0x101]|props[0x102]|props[0x103] != 0 {
		crop := func(key uint16) int64 { return int64(int32(props[key])) * 100000 / 65536 }
		fmt.Fprintf(&w.out, `<a:srcRect l="%d" t="%d" r="%d" b="%d"/>`, crop(0x102), crop(0x100), crop(0x103), crop(0x101))
	}
	fmt.Fprintf(&w.out, `<a:stretch><a:fillRect/></a:stretch></%s:blipFill>`, tag)
}
