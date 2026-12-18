package export

import (
	"context"
	"errors"
	"fmt"

	"block/internal/markdown"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

func init() {
	markdown.RegisterMindMapRenderer(mindmap.RenderMarkdownRaster)
	markdown.RegisterMindMapPainter(mindmap.PrepareMarkdownMap)
}

// Keep visible strips and their neighbours, plus the first two for PNG.
// A full 4x bitmap can exceed the GPU texture limit and available memory.
type paperPreview struct {
	key         string
	page        *markdown.ExportRaster
	bands       map[int]*ui.Bitmap
	first, last int
}

func (c *Controller) previewKeyLocked() string {
	p := c.renderPrefsLocked()
	aiOn := formatSupportsAIDeco(c.format) && c.aiDeco && c.aiDecoData != nil
	return fmt.Sprintf("%s|%s|%v|%v|%q|%v|%v|%v|%d|%d|%d", c.style, p.MonoLayout, *p.ShowTitle, *p.Watermark, p.WatermarkText,
		c.useSelection, c.format == model.ExportPNG, aiOn, c.aiDecoRev, c.previewFontEpoch, c.previewDocRev)
}

func (c *Controller) currentPNGPageLocked() *markdown.ExportRaster {
	if c.format == model.ExportPNG && c.preview != nil && c.preview.key == c.previewKeyLocked() {
		return c.preview.page
	}
	return nil
}

func (c *Controller) queuePreviewLocked() {
	c.previewRev++
	c.previewErr = ""
	if c.previewCancel != nil {
		c.previewCancel()
	}
	c.startPreviewLocked()
}

func (c *Controller) startPreviewLocked() {
	if !c.previewRunning && c.open {
		c.previewRunning = true
		go c.renderPreviews()
	}
}

// Always prioritize what is on screen, including after jumping to the end.
func (v *paperPreview) nextBand() int {
	step := v.page.BandHeight
	for y := v.first; y <= v.last; y += step {
		if v.bands[y] == nil {
			return y
		}
	}
	for _, y := range []int{v.last + step, v.first - step} {
		if y >= 0 && y < v.page.Height && v.bands[y] == nil {
			return y
		}
	}
	return -1
}

func (c *Controller) renderPreviews() {
	for {
		c.mu.Lock()
		if !c.open {
			c.previewRunning = false
			c.mu.Unlock()
			return
		}
		key, rev := c.previewKeyLocked(), c.previewRev
		v := c.preview
		var req exportRequest
		top := 0
		if v == nil || v.key != key {
			// Preserve the visible position when restyling a long note.
			if v != nil {
				top = v.first
			}
			v = nil
			req = c.requestLocked()
		} else {
			top = v.nextBand()
			if top < 0 {
				c.previewRunning = false
				c.mu.Unlock()
				c.notifyRedraw()
				return
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		c.previewCancel = cancel
		c.mu.Unlock()

		var err error
		if v == nil {
			var page *markdown.ExportRaster
			if req.doc == nil {
				err = errors.New(theme.Tr("当前没有可导出的内容", "Nothing to export"))
			} else {
				page, err = markdown.NewExportRaster(ctx, req.doc, req.notePath, req.prefs)
			}
			if err == nil {
				top = min(top, page.Height-1) / page.BandHeight * page.BandHeight
				v = &paperPreview{key: key, page: page, first: top, last: top, bands: make(map[int]*ui.Bitmap)}
			}
		}
		var bitmap *ui.Bitmap
		if err == nil {
			band, e := v.page.Band(ctx, top)
			err = e
			if err == nil {
				bitmap = ui.NewBitmap(band)
				if bitmap == nil {
					err = errors.New("empty preview bitmap")
				}
			}
		}
		cancel()
		c.mu.Lock()
		c.previewCancel = nil
		if !c.open || rev != c.previewRev {
			c.mu.Unlock()
			continue
		}
		if err != nil {
			c.preview, c.previewErr, c.previewRunning = nil, err.Error(), false
			c.mu.Unlock()
			c.notifyRedraw()
			return
		}
		v.bands[top] = bitmap
		c.preview = v
		c.mu.Unlock()
		c.notifyRedraw()
	}
}

func (c *Controller) drawPreview(ctx *ui.Context, v *paperPreview, w, h, scrollY, viewH float32) {
	step := v.page.BandHeight
	scale := w / float32(v.page.Width)
	if scale <= 0 {
		return
	}
	bandTop := func(offset float32) int { return min(max(int(offset/scale), 0), v.page.Height-1) / step * step }
	first, last := bandTop(scrollY), bandTop(scrollY+viewH)
	c.mu.Lock()
	v.first, v.last = first, last
	// Include the prefetched neighbours in the draw list as scroll animation
	// can advance between building the view and painting it.
	startBand, endBand := first-step, last+step
	visible := make([]*ui.Bitmap, (endBand-startBand)/step+1)
	for y, bm := range v.bands {
		if y >= startBand && y <= endBand {
			visible[(y-startBand)/step] = bm
		} else if c.format != model.ExportPNG || y > step {
			// A reopened PNG starts at the top. Keep its first two strips
			// available for keepRecentPNGLocked even after reading to the end.
			delete(v.bands, y)
		}
	}
	if c.preview == v && v.nextBand() >= 0 {
		c.startPreviewLocked()
	}
	c.mu.Unlock()
	ui.Box(ctx).Size(w, h).Draw(func(p *ui.Painter, r ui.Rect) {
		for i, bm := range visible {
			if bm == nil {
				continue
			}
			top := startBand + i*step
			bw, bh := bm.Size()
			start := float32(top) * scale
			end := float32(min(top+step, v.page.Height)) * scale
			p.ImageRegion(bm, ui.Rect{W: float32(bw), H: float32(bh)}, ui.Rect{X: r.X, Y: r.Y + start, W: w, H: end - start}, ui.ImageOptions{})
		}
	})
}
