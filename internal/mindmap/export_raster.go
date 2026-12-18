package mindmap

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	rasterPadDIP    float32 = 40
	rasterMaxSide           = 8192
	rasterMaxPixels         = 8 * 1024 * 1024
)

// RenderRaster lays out and renders the mind map at up to 2x resolution onto a
// padded canvas, returning the RGBA bitmap alongside its 1x logical page size.
func RenderRaster(root *Node, layout LayoutMode, pal theme.Palette) (*image.RGBA, int, int, error) {
	return renderMindmapRaster(root, layout, pal, nil)
}

// RenderInteractive also exposes the exact logical coordinates of the painted
// nodes, including the export padding and canvas scale, for guest hit testing.
func RenderInteractive(root *Node, layout LayoutMode, pal theme.Palette, visit func(*Node, [4]float32)) (*image.RGBA, error) {
	rgba, _, _, err := renderMindmapRaster(root, layout, pal, visit)
	return rgba, err
}

// RenderMarkdownRaster parses Markdown source and renders the MindMap raster,
// returning its RGBA image, 1x logical dimensions, and root topic alt text.
func RenderMarkdownRaster(code, layout string, pal theme.Palette) (*image.RGBA, int, int, string, error) {
	root := ParseMarkdown(code)
	if root == nil {
		return nil, 0, 0, "", errors.New("empty mindmap")
	}
	rgba, pageW, pageH, err := renderMindmapRaster(root, LayoutMode(layout), pal, nil)
	if err != nil {
		return nil, 0, 0, "", err
	}
	alt := strings.TrimSpace(root.Text)
	if alt == "" {
		alt = "Mind Map"
	}
	return rgba, pageW, pageH, alt, nil
}

// EncodePNG encodes an RGBA raster image as PNG bytes.
func EncodePNG(rgba *image.RGBA) ([]byte, error) {
	if rgba == nil || rgba.Bounds().Empty() {
		return nil, errors.New("cannot encode empty mindmap raster")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportPNG renders the mind map at up to 2x resolution onto a padded canvas and encodes it as PNG.
func ExportPNG(root *Node, layout LayoutMode, pal theme.Palette) ([]byte, error) {
	rgba, _, _, err := renderMindmapRaster(root, layout, pal, nil)
	if err != nil {
		return nil, err
	}
	return EncodePNG(rgba)
}

// ExportPDF renders the mind map at high resolution and wraps it in a single-page FlateDecode PDF-1.4 document.
func ExportPDF(root *Node, layout LayoutMode, pal theme.Palette) ([]byte, error) {
	rgba, pageW, pageH, err := renderMindmapRaster(root, layout, pal, nil)
	if err != nil {
		return nil, err
	}
	imgW, imgH := rgba.Bounds().Dx(), rgba.Bounds().Dy()

	var zBuf bytes.Buffer
	zw := zlib.NewWriter(&zBuf)
	rgb := make([]byte, imgW*3)
	for row := 0; row < imgH; row++ {
		rowOff := row * rgba.Stride
		for col := 0; col < imgW; col++ {
			px := rgba.Pix[rowOff+col*4 : rowOff+col*4+4]
			gap := uint8(255 - px[3])
			rgb[col*3] = addSaturateByte(px[0], gap)
			rgb[col*3+1] = addSaturateByte(px[1], gap)
			rgb[col*3+2] = addSaturateByte(px[2], gap)
		}
		if _, err := zw.Write(rgb); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, 0, 5)
	beginObj := func(num int) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n", num)
	}
	writeObj := func(num int, body string) {
		beginObj(num)
		out.WriteString(body)
		out.WriteString("\nendobj\n")
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, fmt.Sprintf(
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R >>",
		pageW, pageH,
	))

	beginObj(4)
	fmt.Fprintf(&out,
		"<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
		imgW, imgH, zBuf.Len(),
	)
	out.Write(zBuf.Bytes())
	out.WriteString("\nendstream\nendobj\n")

	cmd := fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im0 Do Q", pageW, pageH)
	writeObj(5, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmd), cmd))

	xrefOffset := out.Len()
	totalObjs := len(offsets) + 1
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", totalObjs)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", totalObjs, xrefOffset)
	return out.Bytes(), nil
}

// PrepareMarkdownMap measures once and paints the original nodes directly into
// each export band. No intermediate bitmap or whole-map texture is required.
func PrepareMarkdownMap(code, layout string, pal theme.Palette) (int, int, func(*ui.Painter, ui.Rect, ui.Rect)) {
	root := ParseMarkdown(code)
	if root == nil {
		return 0, 0, nil
	}
	mode := LayoutMode(layout)
	if !mode.Valid() {
		mode = DefaultConfig().DefaultLayout
	}
	bounds, w, h := measureExportMap(root, sheetLayout(root, mode))
	return w, h, func(p *ui.Painter, dst, viewport ui.Rect) {
		visible := dst
		if viewport.W > 0 && viewport.H > 0 {
			visible.X = max(dst.X, viewport.X)
			visible.Y = max(dst.Y, viewport.Y)
			visible.W = min(dst.X+dst.W, viewport.X+viewport.W) - visible.X
			visible.H = min(dst.Y+dst.H, viewport.Y+viewport.H) - visible.Y
		}
		if visible.W <= 0 || visible.H <= 0 || dst.W <= 0 {
			return
		}
		// Keep text at native size during layout, including when fitting a
		// huge diagram would otherwise trigger the overview's minimum font.
		s := dst.W / float32(w)
		cam := Camera{X: bounds.MinX - rasterPadDIP, Y: bounds.MinY - rasterPadDIP, Scale: 1}
		// Fill the clipped frame in page coordinates. Scaling the entire
		// background with the nodes forces per-pixel transform and clip work.
		p.Fill(dst, pal.Paper, 0)
		clip := ui.Rect{X: (visible.X - dst.X) / s, Y: (visible.Y - dst.Y) / s, W: visible.W / s, H: visible.H / s}
		p.Transform(ui.Scaling(s, s).Then(ui.Translation(dst.X, dst.Y)), 0, 0, func() {
			PaintScene(p, root, ui.Rect{W: float32(w), H: float32(h)}, cam, PaintOptions{Palette: pal, ForceLabels: true, ExportMode: true, exportClip: clip})
		})
	}
}

func paintExportSegments(p *ui.Painter, pts [][2]float32, width float32, col ui.Color, clip ui.Rect) {
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		if min(a[1], b[1]) > clip.Y+clip.H+width || max(a[1], b[1]) < clip.Y-width || min(a[0], b[0]) > clip.X+clip.W+width || max(a[0], b[0]) < clip.X-width {
			continue
		}
		dx, dy := float64(b[0]-a[0]), float64(b[1]-a[1])
		length := float32(math.Hypot(dx, dy))
		if length == 0 {
			continue
		}
		r := width / 2
		p.Transform(ui.Rotation(float32(math.Atan2(dy, dx)*180/math.Pi)), a[0], a[1], func() {
			p.Fill(ui.Rect{X: a[0] - r, Y: a[1] - r, W: length + width, H: width}, col, r)
		})
	}
}

func measureExportMap(cloned *Node, layout LayoutMode) (Bounds, int, int) {
	var mc MeasureCache
	var bounds Bounds
	// Measure layout using a real Painter first so node widths match rendered text metrics.
	_ = ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(1, 1).Draw(func(p *ui.Painter, _ ui.Rect) {
			bounds = ComputeLayout(cloned, layout, p, &mc)
		})
	}, 1, 1, 1)
	if bounds.Width() <= 0 || bounds.Height() <= 0 {
		bounds = ComputeLayout(cloned, layout, nil, &mc)
	}
	worldW := max(bounds.Width(), 1) + rasterPadDIP*2
	worldH := max(bounds.Height(), 1) + rasterPadDIP*2
	return bounds, int(math.Ceil(float64(worldW))), int(math.Ceil(float64(worldH)))
}

func renderMindmapRaster(root *Node, layout LayoutMode, pal theme.Palette, visit func(*Node, [4]float32)) (*image.RGBA, int, int, error) {
	if root == nil {
		return nil, 0, 0, errors.New("cannot render nil mindmap")
	}
	if !layout.Valid() {
		layout = DefaultConfig().DefaultLayout
	}
	layout = sheetLayout(root, layout)
	if pal.Paper.A == 0 && pal.Text.A == 0 {
		pal = theme.Ocean()
	}
	bg := pal.Paper
	if bg.A == 0 {
		bg = pal.CodeBG
	}

	cloned := root.Clone()
	bounds, pageW, pageH := measureExportMap(cloned, layout)

	scale := min(
		float32(2),
		float32(rasterMaxSide)/float32(max(pageW, pageH)),
		float32(math.Sqrt(float64(rasterMaxPixels)/(float64(pageW)*float64(pageH)))),
	)
	if scale <= 0 {
		scale = 1
	}

	renderW, renderH := pageW, pageH
	renderScale := scale
	camScale := float32(1)
	if scale < 1 {
		if scale < 0.35 {
			return nil, 0, 0, errors.New(theme.Tr(
				"思维导图尺寸过大，单张图片缩放后文字将难以辨认，请折叠部分分支或改用 Markdown / OPML / XMind 导出",
				"Mind map is too large to export legibly as a single image; fold some branches or export as Markdown / OPML / XMind",
			))
		}
		renderW = max(int(float32(pageW)*scale+0.5), 1)
		renderH = max(int(float32(pageH)*scale+0.5), 1)
		renderScale = 1
		camScale = scale
	}

	rgba := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(float32(renderW), float32(renderH)).Draw(func(p *ui.Painter, _ ui.Rect) {
			PaintScene(p, cloned, ui.Rect{W: float32(renderW), H: float32(renderH)}, Camera{
				X:     bounds.MinX - rasterPadDIP,
				Y:     bounds.MinY - rasterPadDIP,
				Scale: camScale,
			}, PaintOptions{
				Palette:        pal,
				FillBackground: true,
				Background:     bg,
				ForceLabels:    true,
				ExportMode:     true,
			})
		})
	}, renderW, renderH, renderScale)
	if rgba == nil || rgba.Bounds().Empty() {
		return nil, 0, 0, errors.New("mindmap raster render returned empty image")
	}
	if visit != nil {
		sx, sy := camScale/float32(renderW), camScale/float32(renderH)
		var walk func(*Node)
		walk = func(n *Node) {
			if !n.Virtual {
				visit(n, [4]float32{(n.X - bounds.MinX + rasterPadDIP) * sx, (n.Y - n.H/2 - bounds.MinY + rasterPadDIP) * sy, n.W * sx, n.H * sy})
			}
			if !n.Folded {
				for _, child := range n.Children {
					walk(child)
				}
			}
		}
		walk(cloned)
	}
	return rgba, pageW, pageH, nil
}

func addSaturateByte(a, b uint8) uint8 {
	s := int(a) + int(b)
	if s > 255 {
		return 255
	}
	return uint8(s)
}
