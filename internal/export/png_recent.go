package export

import (
	"reflect"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Only the last completed paper can survive closing the panel. Its document
// is already an immutable snapshot. Nothing is kept across app restarts.
type recentPNG struct {
	doc      *model.Doc
	path     string
	prefs    model.ExportPreferences
	language model.LanguageMode
	day      int64
	preview  *paperPreview
	expire   *time.Timer
}

func pngDay() int64 { return time.Now().UTC().Unix() / 86400 }

func (c *Controller) keepRecentPNGLocked() {
	full := c.cachedExports[payloadKey{format: model.ExportPNG}]
	small := c.cachedExports[payloadKey{model.ExportPNG, true}]
	if c.format != model.ExportPNG || len(full.data) == 0 || full.rev != c.exportDataRev ||
		full.fontEpoch != c.previewFontEpoch || cap(full.data)+cap(small.data) > 64<<20 ||
		c.preview == nil || c.preview.key != c.previewKeyLocked() ||
		c.previewDay != pngDay() || c.previewLanguage != theme.Language() {
		c.clearExportsLocked()
		return
	}
	for k, entry := range c.cachedExports {
		if k.format != model.ExportPNG {
			entry.release()
			delete(c.cachedExports, k)
		}
	}
	// Do not retain the scrollback or a whole window's worth of bitmaps.
	v := c.preview
	last := &recentPNG{
		doc: c.activeDocLocked(), path: c.notePath, prefs: c.renderPrefsLocked(),
		language: c.previewLanguage, day: c.previewDay,
	}
	if first := v.bands[0]; first != nil {
		bands := map[int]*ui.Bitmap{0: first}
		if next := v.bands[v.page.BandHeight]; next != nil {
			bands[v.page.BandHeight] = next
		}
		last.preview = &paperPreview{page: v.page, bands: bands}
	}
	c.recentPNG = last
	last.expire = time.AfterFunc(time.Minute, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.recentPNG == last {
			c.recentPNG = nil
			c.clearExportsLocked()
		}
	})
}

// Check the actual block tree, including live diagram layout and unsaved
// changes, and the generated decoration text. The path alone isn't a cache key.
func (c *Controller) beginExportLocked() {
	c.previewLanguage, c.previewDay = theme.Language(), pngDay()
	last := c.recentPNG
	if last != nil {
		last.expire.Stop()
		c.recentPNG = nil
	}
	full := c.cachedExports[payloadKey{format: model.ExportPNG}]
	if last == nil || len(full.data) == 0 || c.format != model.ExportPNG || last.path != c.notePath ||
		last.language != c.previewLanguage || last.day != c.previewDay || full.fontEpoch != c.previewFontEpoch ||
		!reflect.DeepEqual(last.prefs, c.renderPrefsLocked()) || !samePaperBlocks(last.doc, c.activeDocLocked()) {
		c.invalidateExportLocked()
		return
	}
	c.exportDataRev++
	for k, entry := range c.cachedExports {
		entry.rev = c.exportDataRev
		c.cachedExports[k] = entry
	}
	c.preview = last.preview
	if c.preview != nil {
		c.preview.key = c.previewKeyLocked()
	}
	c.syncSizeKeyLocked()
	c.sizeLabel = exportSizeLabel(model.ExportPNG, len(full.data))
	if len(full.data) > largePNGBytes {
		c.pngSave.large = true
		if small := c.cachedExports[payloadKey{model.ExportPNG, true}]; len(small.data) > 0 && len(small.data) < len(full.data) {
			c.pngSave.smallLabel = exportSizeLabel(model.ExportPNG, len(small.data))
		} else {
			// Closing during the optional smaller encode must not suppress it.
			c.sizeLabel = ""
		}
	}
}

// Parsing the same file again assigns new internal IDs. They aren't printed.
func samePaperBlocks(a, b *model.Doc) bool {
	if a == nil || b == nil || len(a.Blocks) != len(b.Blocks) {
		return false
	}
	for i := range a.Blocks {
		x, y := a.Blocks[i], b.Blocks[i]
		x.ID, y.ID = 0, 0
		if !reflect.DeepEqual(x, y) {
			return false
		}
	}
	return true
}
