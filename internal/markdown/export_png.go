package markdown

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/draw"
	"math"

	"block/internal/model"
	"block/internal/theme"
)

// A single PNG has one zlib stream, even when the renderer produces many
// bands. Each compressed write becomes an IDAT chunk in that same stream.
type pngStream struct{ bytes.Buffer }

func (s *pngStream) chunk(kind string, data []byte) {
	var field [4]byte
	binary.BigEndian.PutUint32(field[:], uint32(len(data)))
	s.Buffer.Write(field[:])
	start := s.Len()
	s.WriteString(kind)
	s.Buffer.Write(data)
	binary.BigEndian.PutUint32(field[:], crc32.ChecksumIEEE(s.Bytes()[start:]))
	s.Buffer.Write(field[:])
}

func (s *pngStream) Write(data []byte) (int, error) {
	s.chunk("IDAT", data)
	return len(data), nil
}

// PNGScale reserves two source pixels per display pixel for a 16 px label
// in the most compressed diagram, preserving fine strokes at 2x zoom.
// Stay within a 32K row while retaining at least the standard page density.
func (r *ExportRaster) PNGScale() int {
	const targetLabelPixels = 32
	scale := int(exportScale)
	for _, b := range r.scene.blocks {
		img := b.img
		if img == nil || img.paintMap == nil || img.dst.W <= 0 {
			continue
		}
		needed := math.Ceil(targetLabelPixels * float64(img.src.W) / (float64(theme.FontSmall) * float64(img.dst.W)))
		scale = max(scale, int(needed))
	}
	return max(exportScale, min(scale, 32768/r.Width, math.MaxInt32/r.Height))
}

func exportPNG(doc *model.Doc, notePath string, prefs model.ExportPreferences) ([]byte, error) {
	return ExportPNGContext(context.Background(), doc, notePath, prefs)
}

func ExportPNGContext(ctx context.Context, doc *model.Doc, notePath string, prefs model.ExportPreferences) ([]byte, error) {
	return encodePNG(ctx, doc, notePath, prefs, false)
}

// ExportSmallPNGContext redraws the same layout at half density. Never decode
// the full-resolution PNG into a document-sized bitmap just to downsample it.
func ExportSmallPNGContext(ctx context.Context, doc *model.Doc, notePath string, prefs model.ExportPreferences) ([]byte, error) {
	return encodePNG(ctx, doc, notePath, prefs, true)
}

func encodePNG(ctx context.Context, doc *model.Doc, notePath string, prefs model.ExportPreferences, small bool) ([]byte, error) {
	prefs.Format = model.ExportPNG
	r, err := NewExportRaster(ctx, doc, notePath, prefs)
	if err != nil {
		return nil, err
	}
	r.Scale = r.PNGScale()
	if small {
		r.Scale = (r.Scale + 1) / 2
	}
	// Keep the working set comparable to a normal 4x band, regardless of density.
	r.BandHeight = max(1, 816*512*exportScale*exportScale/(r.Width*r.Scale*r.Scale))
	// Paint the next strip while filtering and compressing the current one.
	// The unbuffered handoff bounds memory and preserves row order.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	bands := make(chan *image.RGBA)
	finished := make(chan error, 1)
	go func() {
		defer close(bands)
		for top := 0; top < r.Height; top += r.BandHeight {
			band, err := r.Band(ctx, top)
			if err != nil {
				finished <- err
				return
			}
			select {
			case bands <- band:
			case <-ctx.Done():
				finished <- ctx.Err()
				return
			}
		}
		finished <- nil
	}()
	var out pngStream
	out.WriteString("\x89PNG\r\n\x1a\n")
	var header [13]byte
	width := r.Width * r.Scale
	binary.BigEndian.PutUint32(header[:4], uint32(width))
	binary.BigEndian.PutUint32(header[4:8], uint32(r.Height*r.Scale))
	header[8], header[9] = 8, 6 // 8-bit RGBA, non-interlaced
	out.chunk("IHDR", header[:])
	z, err := zlib.NewWriterLevel(&out, zlib.BestSpeed)
	if err != nil {
		return nil, err
	}
	row := make([]byte, 1+width*4)
	row[0] = 1 // PNG Sub filter
	straight := &image.NRGBA{Pix: row[1:], Stride: width * 4, Rect: image.Rect(0, 0, width, 1)}
	for band := range bands {
		opaque := band.Opaque()
		for y := 0; y < band.Rect.Dy(); y++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if opaque {
				copy(row[1:], band.Pix[y*band.Stride:])
			} else {
				draw.Draw(straight, straight.Rect, band, image.Pt(0, y), draw.Src)
			}
			for i := len(row) - 1; i >= 5; i-- {
				row[i] -= row[i-4]
			}
			if _, err := z.Write(row); err != nil {
				return nil, err
			}
		}
	}
	if err := <-finished; err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	out.chunk("IEND", nil)
	return out.Bytes(), nil
}
