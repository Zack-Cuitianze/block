package app

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/png"
	"sort"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
)

func isICO(raw []byte) bool {
	return len(raw) >= 6 && string(raw[:4]) == "\x00\x00\x01\x00"
}

func decodePreviewImage(raw []byte) (ui.ImageSource, error) {
	if !isICO(raw) {
		return ui.DecodeImage(raw)
	}
	img, err := decodeICO(raw)
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(img), nil
}

// ICO directory dimensions are one byte each, with zero meaning 256.
func icoDimension(b byte) int {
	if b == 0 {
		return 256
	}
	return int(b)
}

// Prefer the largest usable frame, then the highest color depth. A broken
// thumbnail or an unsupported format should not hide the remaining frames.
func decodeICO(raw []byte) (image.Image, error) {
	const maxFrames, maxFrameBytes = 256, 1 << 20
	le := binary.LittleEndian
	if !isICO(raw) {
		return nil, image.ErrFormat
	}
	count := int(le.Uint16(raw[4:]))
	dirEnd := 6 + count*16
	if count == 0 || count > maxFrames || dirEnd > len(raw) {
		return nil, image.ErrFormat
	}
	type frame struct {
		w, h, depth int
		data        []byte
	}
	frames := make([]frame, 0, count)
	for i := 6; i < dirEnd; i += 16 {
		entry := raw[i : i+16]
		n, off := int(le.Uint32(entry[8:])), int(le.Uint32(entry[12:]))
		if n <= 0 || n > maxFrameBytes || off < dirEnd || off > len(raw)-n {
			continue
		}
		frames = append(frames, frame{
			w: icoDimension(entry[0]), h: icoDimension(entry[1]),
			depth: int(le.Uint16(entry[6:])), data: raw[off : off+n],
		})
	}
	sort.SliceStable(frames, func(i, j int) bool {
		a, b := frames[i], frames[j]
		if a.w*a.h != b.w*b.h {
			return a.w*a.h > b.w*b.h
		}
		return a.depth > b.depth
	})
	for _, f := range frames {
		if bytes.HasPrefix(f.data, pngSignature) {
			cfg, err := png.DecodeConfig(bytes.NewReader(f.data))
			if err != nil || cfg.Width != f.w || cfg.Height != f.h {
				continue
			}
			if img, err := png.Decode(bytes.NewReader(f.data)); err == nil {
				return img, nil
			}
		} else if img := decodeICODIB(f.data, f.w, f.h); img != nil {
			return img, nil
		}
	}
	return nil, image.ErrFormat
}

// An ICO DIB stacks a color bitmap and a 1-bit transparency mask. Rebuild
// the BMP header for just the color bitmap and let x/image handle palettes.
func decodeICODIB(data []byte, w, h int) image.Image {
	le := binary.LittleEndian
	if len(data) < 40 || le.Uint32(data[4:]) != uint32(w) || le.Uint32(data[8:]) != uint32(2*h) {
		return nil
	}
	offset := int(le.Uint32(data))
	if offset != 40 && offset != 108 && offset != 124 {
		return nil
	}
	bits := int(le.Uint16(data[14:]))
	switch bits {
	case 1, 2, 4, 8:
		colors := le.Uint32(data[32:])
		if colors == 0 {
			colors = 1 << bits
		} else if colors > 1<<bits {
			return nil
		}
		offset += int(colors) * 4
	case 24, 32:
	default:
		return nil
	}
	stride := (w*bits + 31) / 32 * 4
	maskStride := (w + 31) / 32 * 4
	end := offset + h*stride
	if len(data) < end {
		return nil
	}
	mask := data[end:]
	if len(mask) < h*maskStride && (bits != 32 || len(mask) != 0) {
		return nil
	}
	file := make([]byte, 14+end)
	copy(file, "BM")
	le.PutUint32(file[2:], uint32(len(file)))
	le.PutUint32(file[10:], uint32(14+offset))
	copy(file[14:], data[:end])
	le.PutUint32(file[14+8:], uint32(h))
	img, err := bmp.Decode(bytes.NewReader(file))
	if err != nil {
		return nil
	}
	out, ok := img.(*image.NRGBA)
	if !ok {
		out = image.NewNRGBA(img.Bounds())
		draw.Draw(out, out.Bounds(), img, image.Point{}, draw.Src)
	}
	// The BMP decoder treats the fourth byte in a 40-byte DIB as padding.
	// In an icon, any nonzero alpha means the whole alpha channel is real.
	if bits == 32 {
		hasAlpha := false
		for y := range h {
			row := data[offset+(h-1-y)*stride:]
			for x := range w {
				a := row[4*x+3]
				out.Pix[y*out.Stride+4*x+3] = a
				hasAlpha = hasAlpha || a != 0
			}
		}
		if hasAlpha {
			return out
		}
	}
	for y := range h {
		for x := range w {
			a := byte(255)
			if len(mask) > 0 && mask[(h-1-y)*maskStride+x/8]&(0x80>>(x%8)) != 0 {
				a = 0
			}
			out.Pix[y*out.Stride+4*x+3] = a
		}
	}
	return out
}
