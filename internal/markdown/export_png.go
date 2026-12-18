package markdown

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"hash/adler32"
	"hash/crc32"
	"image"
	"image/draw"
	"io"
	"math"
	"runtime"
	"sync"

	"block/internal/model"
	"block/internal/theme"
)

// A single PNG contains one zlib stream across all IDAT chunks.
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
	return r.PNG(ctx, small)
}

// PNG reuses the preview's immutable layout. Set density and strip height
// on a private copy, since the preview may be scrolling at the same time.
func (r ExportRaster) PNG(ctx context.Context, small bool) ([]byte, error) {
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
	// The full-canvas fill precedes all source-over drawing. Opaque paper
	// needs no alpha channel, including for antialiased text and shadows.
	channels := 4
	header[8], header[9] = 8, 6
	if r.scene.pal.Canvas.A == 255 {
		channels = 3
		header[9] = 2
	}
	out.chunk("IHDR", header[:])
	if err := writePNGBands(ctx, &r, &out, channels); err != nil {
		return nil, err
	}
	out.chunk("IEND", nil)
	return out.Bytes(), nil
}

type pngBand struct {
	compressed []byte
	checksum   uint32
	size       int
	err        error
}

func writePNGBands(ctx context.Context, r *ExportRaster, out *pngStream, channels int) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()

	// Each worker holds at most one raster and hands off only compressed
	// bytes. Keep the working set bounded even for tall, high-density maps.
	count := (r.Height + r.BandHeight - 1) / r.BandHeight
	limit := 3
	if nativePaperFrames && channels == 3 {
		// Direct access needs only one pixel buffer per worker. Leave room
		// for the interactive preview and the renderer's own worker pool.
		limit = min(5, max(1, runtime.GOMAXPROCS(0)/2))
	}
	workers := min(limit, runtime.GOMAXPROCS(0), count)
	bands := make([]chan pngBand, workers)
	for i := range bands {
		ch := make(chan pngBand)
		bands[i] = ch
		wg.Go(func() {
			var buf bytes.Buffer
			z, err := flate.NewWriter(&buf, flate.BestSpeed)
			if err != nil {
				select {
				case ch <- pngBand{err: err}:
				case <-ctx.Done():
				}
				return
			}
			for index := i; index < count; index += workers {
				buf.Reset()
				z.Reset(&buf)
				part := pngBand{}
				band, err := r.drawBand(ctx, index*r.BandHeight, channels == 3)
				if err == nil {
					part, err = compressPNGBand(ctx, band, channels, index == count-1, z, &buf)
				}
				part.err = err
				select {
				case ch <- part:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		})
	}

	// DEFLATE sync flushes end on byte boundaries. The next strip starts
	// with an empty dictionary. Only the last strip ends the stream.
	out.chunk("IDAT", []byte{0x78, 0x01})
	var sum uint32 = 1
	for index := range count {
		select {
		case part := <-bands[index%workers]:
			if part.err != nil {
				return part.err
			}
			out.chunk("IDAT", part.compressed)
			sum = appendAdler32(sum, part.checksum, part.size)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var footer [4]byte
	binary.BigEndian.PutUint32(footer[:], sum)
	out.chunk("IDAT", footer[:])
	return nil
}

// Adler-32 starts at (1,0). Each byte of the suffix adds the prefix's
// accumulated low word (minus that initial 1) to the high word.
func appendAdler32(prefix, suffix uint32, n int) uint32 {
	const mod = 65521
	extra := uint64(prefix&0xffff) + mod - 1
	a := (extra + uint64(suffix&0xffff)) % mod
	b := (uint64(prefix>>16) + uint64(suffix>>16) + uint64(n)*extra) % mod
	return uint32(b<<16 | a)
}

func compressPNGBand(ctx context.Context, band paperBand, channels int, last bool, z *flate.Writer, buf *bytes.Buffer) (pngBand, error) {
	var img *image.RGBA
	var straight *image.NRGBA
	red, blue := 0, 2
	if band.releaseBGRA != nil {
		defer band.releaseBGRA()
		red, blue = 2, 0
	} else if channels == 4 {
		img = band.rgba()
		if !img.Opaque() {
			straight = image.NewNRGBA(image.Rect(0, 0, band.width, 1))
		}
	}
	sum := adler32.New()
	w := io.MultiWriter(z, sum)
	sub := []byte{1}
	width, stride := channels*band.width, 4*band.width
	for y := range band.height {
		if err := ctx.Err(); err != nil {
			return pngBand{}, err
		}
		row := band.pixels[y*stride : (y+1)*stride]
		if straight != nil {
			draw.Draw(straight, straight.Rect, img, image.Pt(0, y), draw.Src)
			row = straight.Pix
		}
		filterPNGRow(row, channels, red, blue)
		if _, err := w.Write(sub); err != nil {
			return pngBand{}, err
		}
		if _, err := w.Write(row[:width]); err != nil {
			return pngBand{}, err
		}
	}
	var err error
	if last {
		err = z.Close()
	} else {
		err = z.Flush()
	}
	if err != nil {
		return pngBand{}, err
	}
	return pngBand{compressed: bytes.Clone(buf.Bytes()), checksum: sum.Sum32(), size: (width + 1) * band.height}, nil
}

// Subtract the preceding pixel in place. RGB output advances by three
// bytes and never overwrites an unread pixel in the four-byte input.
func filterPNGRow(row []byte, channels, red, blue int) {
	var prev uint32
	for i, j := 0, 0; i < len(row); i, j = i+4, j+channels {
		pixel := binary.LittleEndian.Uint32(row[i:])
		if pixel == prev {
			binary.LittleEndian.PutUint32(row[j:], 0)
			continue
		}
		row[j+red] = byte(pixel) - byte(prev)
		row[j+1] = byte(pixel>>8) - byte(prev>>8)
		row[j+blue] = byte(pixel>>16) - byte(prev>>16)
		if channels == 4 {
			row[j+3] = byte(pixel>>24) - byte(prev>>24)
		}
		prev = pixel
	}
}
