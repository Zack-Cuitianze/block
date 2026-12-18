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
	"runtime"
	"sync"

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
	if err := writePNGBands(ctx, r, z); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	out.chunk("IEND", nil)
	return out.Bytes(), nil
}

func writePNGBands(ctx context.Context, r *ExportRaster, z *zlib.Writer) error {
	// The scene is read-only after layout. Render and filter alternate strips
	// on two workers, then feed the single zlib stream in page order. Each
	// unbuffered handoff keeps only one strip per worker plus the one being written.
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	type part struct {
		band *image.RGBA
		err  error
	}
	count := (r.Height + r.BandHeight - 1) / r.BandHeight
	workers := min(2, runtime.GOMAXPROCS(0), count)
	bands := make([]chan part, workers)
	for i := range bands {
		out := make(chan part)
		bands[i] = out
		wg.Go(func() {
			for index := i; index < count; index += workers {
				band, err := r.Band(ctx, index*r.BandHeight)
				if err == nil {
					err = filterPNGBand(ctx, band)
				}
				select {
				case out <- part{band, err}:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		})
	}
	sub := []byte{1} // PNG Sub filter
	for index := range count {
		var result part
		select {
		case result = <-bands[index%workers]:
		case <-ctx.Done():
			return ctx.Err()
		}
		if result.err != nil {
			return result.err
		}
		band := result.band
		for y := 0; y < band.Rect.Dy(); y++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := z.Write(sub); err != nil {
				return err
			}
			row := band.Pix[y*band.Stride : (y+1)*band.Stride]
			if _, err := z.Write(row); err != nil {
				return err
			}
		}
	}
	return nil
}

// The raster owns its tightly packed pixel buffer. Work backwards in place
// so each Sub delta sees the original pixel to its left. A flat run of paper
// or node color becomes zero without subtracting four channels individually.
func filterPNGBand(ctx context.Context, band *image.RGBA) error {
	opaque := band.Opaque()
	var straight *image.NRGBA
	if !opaque {
		straight = image.NewNRGBA(image.Rect(0, 0, band.Rect.Dx(), 1))
	}
	for y := 0; y < band.Rect.Dy(); y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := band.Pix[y*band.Stride : (y+1)*band.Stride]
		if !opaque {
			draw.Draw(straight, straight.Rect, band, image.Pt(0, y), draw.Src)
			copy(row, straight.Pix)
		}
		for i := len(row) - 4; i >= 4; i -= 4 {
			if binary.LittleEndian.Uint32(row[i:]) == binary.LittleEndian.Uint32(row[i-4:]) {
				binary.LittleEndian.PutUint32(row[i:], 0)
				continue
			}
			row[i] -= row[i-4]
			row[i+1] -= row[i-3]
			row[i+2] -= row[i-2]
			row[i+3] -= row[i-1]
		}
	}
	return nil
}
