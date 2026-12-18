package export

import (
	"context"
	"fmt"

	"block/internal/markdown"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

func init() {
	markdown.RegisterMindMapRenderer(mindmap.RenderMarkdownRaster)
}

// 已渲染过的预览按选项缓存，切回看过的主题/开关时直接显示，不再重画。
// 总像素上限约 1 亿（约 400MB），超出就丢最早的。
const maxPreviewCachePixels = 100_000_000

type previewCacheEntry struct {
	key    string
	bitmap *ui.Bitmap
	w, h   int
}

func (c *Controller) previewKeyLocked() string {
	p := c.renderPrefsLocked()
	aiOn := formatSupportsAIDeco(c.format) && c.aiDeco && c.aiDecoData != nil
	return fmt.Sprintf("%s|%s|%v|%v|%q|%v|%v|%v|%d|%d|%d", c.style, p.MonoLayout, *p.ShowTitle, *p.Watermark, p.WatermarkText,
		c.useSelection, c.format == model.ExportPNG, aiOn, c.aiDecoRev, c.previewFontEpoch, c.previewDocRev)
}

func (c *Controller) cachedPreviewLocked(key string) (previewCacheEntry, bool) {
	for i, e := range c.previewCache {
		if e.key == key {
			c.previewCache = append(append(c.previewCache[:i:i], c.previewCache[i+1:]...), e)
			return e, true
		}
	}
	return previewCacheEntry{}, false
}

func (c *Controller) storePreviewLocked(e previewCacheEntry) {
	if e.bitmap == nil {
		return
	}
	if _, ok := c.cachedPreviewLocked(e.key); ok {
		return
	}
	c.previewCache = append(c.previewCache, e)
	total := 0
	for _, x := range c.previewCache {
		total += x.w * x.h
	}
	for len(c.previewCache) > 1 && total > maxPreviewCachePixels {
		total -= c.previewCache[0].w * c.previewCache[0].h
		c.previewCache = c.previewCache[1:]
	}
}

// queuePreviewLocked 换到新选项：有缓存直接换图；没有就后台重画，
// 期间保留旧图在屏幕上，避免闪“正在生成”和滚动位置跳动。
func (c *Controller) queuePreviewLocked() {
	c.previewRev++
	c.previewErr = ""
	if c.previewCancel != nil {
		c.previewCancel()
	}
	if e, ok := c.cachedPreviewLocked(c.previewKeyLocked()); ok {
		c.previewBitmap, c.previewW, c.previewH = e.bitmap, e.w, e.h
		return
	}
	if !c.previewRunning && c.open {
		c.previewRunning = true
		go c.renderPreviews()
	}
}

func (c *Controller) renderPreviews() {
	for {
		c.mu.Lock()
		if !c.open {
			c.previewRunning = false
			c.mu.Unlock()
			return
		}
		req := c.requestLocked()
		key := c.previewKeyLocked()
		ctx, cancel := context.WithCancel(context.Background())
		c.previewCancel = cancel
		c.mu.Unlock()

		var bitmap *ui.Bitmap
		var w, h int
		var message string
		if req.doc == nil {
			message = theme.Tr("当前没有可导出的内容", "Nothing to export")
		} else {
			img, outW, outH, err := markdown.RenderExportPreview(ctx, req.doc, req.notePath, req.prefs)
			if err == nil && ctx.Err() == nil {
				bitmap, w, h = ui.NewBitmap(img), outW, outH
			} else if err != nil {
				message = err.Error()
			}
		}
		cancel()

		c.mu.Lock()
		c.previewCancel = nil
		if c.open && req.previewRev != c.previewRev {
			c.mu.Unlock()
			continue
		}
		publish := c.open
		if publish {
			if bitmap != nil {
				c.previewBitmap, c.previewW, c.previewH = bitmap, w, h
				c.storePreviewLocked(previewCacheEntry{key: key, bitmap: bitmap, w: w, h: h})
			} else {
				c.previewBitmap, c.previewW, c.previewH = nil, 0, 0
			}
			c.previewErr = message
		}
		c.previewRunning = false
		c.mu.Unlock()
		if publish {
			c.notifyRedraw()
		}
		return
	}
}
