package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"block/internal/files"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/systemintegration"
	"block/internal/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

type payloadKey struct {
	format model.ExportFormat
	small  bool
}

type cachedExportPayload struct {
	rev       uint64
	fontEpoch uint64
	data      []byte
	staged    *os.File
}

func (p cachedExportPayload) release() {
	if p.staged != nil {
		p.staged.Close()
	}
}

func (c *Controller) clearExportsLocked() {
	for _, p := range c.cachedExports {
		p.release()
	}
	clear(c.cachedExports)
}

// Stage only large, reusable PNGs. Never block sizing or a click on disk I/O.
func (c *Controller) preparePNGFile(key payloadKey, data []byte) {
	f := stagePNG(data)
	if f == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.cachedExports[key]
	if len(p.data) == 0 || &p.data[0] != &data[0] || p.staged != nil {
		f.Close()
		return
	}
	p.staged = f
	c.cachedExports[key] = p
}

func (c *Controller) saveStagedPNG(req exportRequest, data []byte, path string) bool {
	if req.format != model.ExportPNG || len(data) == 0 {
		return false
	}
	c.mu.Lock()
	p := c.cachedExports[payloadKey{model.ExportPNG, req.smallPNG}]
	c.mu.Unlock()
	return p.staged != nil && &p.data[0] == &data[0] && clonePNG(p.staged, path)
}

type exportRequest struct {
	smallPNG      bool
	doc           *model.Doc
	notePath      string
	format        model.ExportFormat
	prefs         model.ExportPreferences
	exportDataRev uint64
}

// requestLocked captures the current options and the immutable document snapshot.
func (c *Controller) requestLocked() exportRequest {
	return exportRequest{
		smallPNG:      c.format == model.ExportPNG && c.sizeKey == c.currentSizeKeyLocked() && c.pngSave.small,
		doc:           c.activeDocLocked(),
		notePath:      c.notePath,
		format:        c.format,
		prefs:         c.renderPrefsLocked(),
		exportDataRev: c.exportDataRev,
	}
}

func (c *Controller) exportBytes(req exportRequest, format model.ExportFormat) ([]byte, error) {
	return c.exportBytesContext(context.Background(), req, format)
}

func (c *Controller) exportBytesContext(ctx context.Context, req exportRequest, format model.ExportFormat) ([]byte, error) {
	// Media permissions and file identity can change while the export panel is open.
	// A PNG copied from another format can have different page elements.
	cacheable := format == model.ExportMarkdown || !hasExportMedia(req.doc) && (format != model.ExportPNG || req.format == model.ExportPNG)
	key := payloadKey{format, format == model.ExportPNG && req.smallPNG}
	startEpoch := theme.FontEpoch()
	var page *markdown.ExportRaster
	if cacheable {
		c.mu.Lock()
		entry, ok := c.cachedExports[key]
		if format == model.ExportPNG && c.previewFontEpoch == startEpoch && c.exportDataRev == req.exportDataRev {
			page = c.currentPNGPageLocked()
		}
		current := c.exportDataRev == req.exportDataRev &&
			entry.rev == req.exportDataRev &&
			entry.fontEpoch == startEpoch
		c.mu.Unlock()
		if ok && current {
			return entry.data, nil
		}
	}

	prefs := req.prefs
	prefs.Format = format
	if prefs.Watermark != nil {
		wm := *prefs.Watermark && formatSupportsWatermark(format)
		prefs.Watermark = &wm
	}
	var raw []byte
	var err error
	if page != nil {
		raw, err = page.PNG(ctx, key.small)
	} else if key.small {
		raw, err = markdown.ExportSmallPNGContext(ctx, req.doc, req.notePath, prefs)
	} else if format == model.ExportPNG {
		raw, err = markdown.ExportPNGContext(ctx, req.doc, req.notePath, prefs)
	} else {
		raw, err = markdown.ExportDocument(req.doc, req.notePath, format, prefs)
	}
	if err != nil {
		return nil, err
	}

	endEpoch := theme.FontEpoch()
	c.mu.Lock()
	if cacheable && c.open && c.exportDataRev == req.exportDataRev && endEpoch == startEpoch {
		if c.cachedExports == nil {
			c.cachedExports = make(map[payloadKey]cachedExportPayload)
		}
		c.cachedExports[key].release()
		c.cachedExports[key] = cachedExportPayload{
			rev:       req.exportDataRev,
			fontEpoch: startEpoch,
			data:      raw,
		}
		if runtime.GOOS == "darwin" && c.sizeRunning && req.format == model.ExportPNG && format == model.ExportPNG &&
			len(raw) >= 1<<20 && len(raw) <= 64<<20 {
			go c.preparePNGFile(key, raw)
		}
	}
	c.mu.Unlock()
	return raw, nil
}

func hasExportMedia(doc *model.Doc) bool {
	if doc == nil {
		return false
	}
	hasImage := func(spans []model.Span) bool {
		for _, span := range spans {
			if span.ImageSrc != "" {
				return true
			}
		}
		return false
	}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.Kind == model.BlockImage || b.ImageSrc != "" || hasImage(b.Spans) {
			return true
		}
		if b.Table != nil {
			for _, row := range b.Table.Rows {
				for _, cell := range row {
					if hasImage(cell.Spans) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (c *Controller) copyWithCache(req exportRequest, services ui.Services) (int, error) {
	if req.doc == nil {
		return 0, errors.New(theme.Tr("当前没有可导出的内容", "Nothing to export"))
	}
	format := req.format
	switch format {
	case model.ExportMarkdown, model.ExportHTML:
	default:
		format = model.ExportPNG
	}
	raw, err := c.exportBytes(req, format)
	if err != nil {
		return 0, err
	}
	var item transfer.Item
	switch format {
	case model.ExportMarkdown:
		item = transfer.NewItem(transfer.Bytes(transfer.Text, raw), transfer.Bytes(transfer.Markdown, raw))
	case model.ExportHTML:
		item = transfer.NewItem(transfer.Bytes(transfer.Text, raw), transfer.Bytes(transfer.HTML, raw))
	default:
		item = transfer.NewItem(transfer.Bytes(transfer.PNG, raw))
	}
	data := transfer.New(item)
	if mygo.App.IsReady() {
		return len(raw), mygo.Clipboard.Write(data)
	}
	services.WriteClipboardData(data)
	return len(raw), nil
}

func (c *Controller) CopyToClipboard() error {
	c.mu.Lock()
	c.flushWatermarkPendingLocked()
	req, services := c.requestLocked(), c.services
	c.mu.Unlock()
	return c.copyRequest(req, services)
}

func (c *Controller) copyRequest(req exportRequest, services ui.Services) error {
	start := time.Now()
	files.LogInfof("export started: target=clipboard format=%s", req.format)
	size, err := c.copyWithCache(req, services)
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		files.LogErrorf("export failed: target=clipboard format=%s elapsed=%s err=%v", req.format, elapsed, err)
	} else {
		files.LogInfof("export succeeded: target=clipboard format=%s bytes=%d elapsed=%s", req.format, size, elapsed)
	}
	c.mu.Lock()
	if c.isCurrentRequestLocked(req) {
		if err != nil {
			c.notice = err.Error()
		} else {
			c.copied = true
			c.notice = theme.Tr("已复制到剪贴板", "Copied to clipboard")
		}
	}
	c.mu.Unlock()
	c.notifyRedraw()
	return err
}

func (c *Controller) SaveToPath(outPath string) error {
	c.mu.Lock()
	c.flushWatermarkPendingLocked()
	req := c.requestLocked()
	c.mu.Unlock()
	return c.saveRequest(req, outPath)
}

func (c *Controller) saveRequest(req exportRequest, outPath string) error {
	start := time.Now()
	files.LogInfof("export started: target=file format=%s", req.format)
	outPath = strings.TrimSpace(outPath)
	if outPath == "" {
		err := errors.New("output path cannot be empty")
		files.LogErrorf("export failed: target=file format=%s elapsed=%s err=%v", req.format, time.Since(start).Round(time.Millisecond), err)
		return err
	}
	if req.doc == nil {
		err := errors.New(theme.Tr("当前没有可导出的内容", "Nothing to export"))
		files.LogErrorf("export failed: target=file format=%s elapsed=%s err=%v", req.format, time.Since(start).Round(time.Millisecond), err)
		return err
	}
	data, err := c.exportBytes(req, req.format)
	if err == nil && !c.saveStagedPNG(req, data, outPath) {
		err = files.WriteFileAtomic(outPath, data, 0o644)
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		files.LogErrorf("export failed: target=file format=%s elapsed=%s err=%v", req.format, elapsed, err)
	} else {
		files.LogInfof("export succeeded: target=file format=%s bytes=%d elapsed=%s", req.format, len(data), elapsed)
	}
	if absOut, absErr := filepath.Abs(outPath); absErr == nil {
		outPath = absOut
	}
	c.mu.Lock()
	if c.isCurrentRequestLocked(req) {
		if err != nil {
			c.notice = err.Error()
			c.savedPath = ""
		} else {
			c.savedPath = outPath
			if req.format == model.ExportPNG && c.saving {
				const confirmation = 1500 * time.Millisecond
				c.pngSave.savedSize = exportSizeLabel(req.format, len(data))
				c.pngSave.savedUntil = time.Now().Add(confirmation)
				time.AfterFunc(confirmation, c.notifyRedraw)
			}
			if dir := filepath.Dir(outPath); dir != c.exportDir {
				c.exportDir = dir
				c.savePreferencesLocked()
			}
			c.notice = fmt.Sprintf("%s %s", theme.Tr("已保存", "Saved"), filepath.Base(outPath))
		}
	}
	c.mu.Unlock()
	c.notifyRedraw()
	return err
}

func (c *Controller) isCurrentRequestLocked(req exportRequest) bool {
	return c.open && c.exportDataRev == req.exportDataRev && c.format == req.format && (req.format != model.ExportPNG || c.pngSave.small == req.smallPNG)
}

func (c *Controller) triggerCopy() {
	c.mu.Lock()
	if !c.open || c.actionRunning || c.pngSave.pending {
		c.mu.Unlock()
		return
	}
	c.flushWatermarkPendingLocked()
	req, services := c.requestLocked(), c.services
	if !mygo.App.IsReady() {
		c.mu.Unlock()
		_ = c.copyRequest(req, services)
		return
	}
	c.actionRunning = true
	c.notice = theme.Tr("正在复制…", "Copying…")
	c.savedPath = ""
	c.copied = false
	c.mu.Unlock()
	c.notifyRedraw()

	go func() {
		defer c.finishAction()
		_ = c.copyRequest(req, services)
	}()
}

func (c *Controller) triggerSave() {
	c.mu.Lock()
	if !c.open || c.actionRunning || c.pngSave.pending {
		c.mu.Unlock()
		return
	}
	c.flushWatermarkPendingLocked()
	req := c.requestLocked()
	dir := c.defaultExportDirLocked()
	name := suggestedExportFilename(c.title, req.format)
	hook := c.OnSaveDialog
	if hook != nil {
		c.mu.Unlock()
		hook(dir, name, func(chosen string) {
			if strings.TrimSpace(chosen) != "" {
				_ = c.saveRequest(req, chosen)
			}
		})
		return
	}
	if !mygo.App.IsReady() {
		c.mu.Unlock()
		return
	}
	// If sizing is still in flight, use its result before writing. A large
	// PNG opens the choice menu instead of silently saving the original.
	c.syncSizeKeyLocked()
	c.pngSave.menu = false
	c.pngSave.savedSize = ""
	c.notice, c.savedPath = "", ""
	if c.format == model.ExportPNG && c.sizeLabel == "" && req.doc != nil {
		c.pngSave.pending = true
		c.mu.Unlock()
		c.notifyRedraw()
		return
	}
	c.saving = true
	c.actionRunning = true
	c.mu.Unlock()
	c.notifyRedraw()

	go func() {
		defer c.finishAction()
		chosen, rerr := files.ReserveUniqueFile(filepath.Join(downloadsDir(dir), name))
		if rerr != nil {
			c.mu.Lock()
			if c.isCurrentRequestLocked(req) {
				c.notice = rerr.Error()
				c.savedPath = ""
			}
			c.mu.Unlock()
			c.notifyRedraw()
			return
		}
		if err := c.saveRequest(req, chosen); err != nil {
			_ = os.Remove(chosen)
		} else {
			mygo.Shell.ShowItemInFolder(chosen)
		}
	}()
}

// downloadsDir returns the user's Downloads folder, falling back to fallback.
func downloadsDir(fallback string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		d := filepath.Join(home, "Downloads")
		if os.MkdirAll(d, 0o755) == nil {
			return d
		}
	}
	return fallback
}

func (c *Controller) finishAction() {
	c.mu.Lock()
	c.actionRunning = false
	c.saving = false
	c.mu.Unlock()
	c.notifyRedraw()
}

const (
	printTempSubdir = "block-print"
	printTempMaxAge = time.Hour
)

// Print renders the current document as PDF using active export styles into a
// temporary directory and invokes the platform native print dialog.
func (c *Controller) Print() error {
	c.mu.Lock()
	c.flushWatermarkPendingLocked()
	req, title := c.requestLocked(), c.title
	c.mu.Unlock()
	return c.printRequest(req, title)
}

func (c *Controller) triggerPrint() {
	c.mu.Lock()
	if !c.open || c.actionRunning || c.pngSave.pending {
		c.mu.Unlock()
		return
	}
	c.flushWatermarkPendingLocked()
	req, title := c.requestLocked(), c.title
	if !mygo.App.IsReady() {
		c.mu.Unlock()
		_ = c.printRequest(req, title)
		return
	}
	c.actionRunning = true
	c.notice = theme.Tr("正在准备打印…", "Preparing to print…")
	c.savedPath = ""
	c.copied = false
	c.mu.Unlock()
	c.notifyRedraw()

	go func() {
		defer c.finishAction()
		_ = c.printRequest(req, title)
	}()
}

func (c *Controller) printRequest(req exportRequest, title string) error {
	start := time.Now()
	files.LogInfof("export started: target=print format=%s", model.ExportPDF)
	var (
		data    []byte
		tmpPath string
		err     error
	)
	if req.doc == nil {
		err = errors.New(theme.Tr("当前没有可导出的内容", "Nothing to export"))
	} else {
		data, err = c.exportBytes(req, model.ExportPDF)
	}
	if err == nil {
		tmpPath, err = writeTempPrintPDF(title, data)
	}
	if err == nil {
		err = systemintegration.PrintPDF(tmpPath)
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		files.LogErrorf("export failed: target=print format=%s elapsed=%s err=%v", model.ExportPDF, elapsed, err)
	} else {
		files.LogInfof("export succeeded: target=print format=%s bytes=%d elapsed=%s", model.ExportPDF, len(data), elapsed)
	}
	c.mu.Lock()
	if c.isCurrentRequestLocked(req) {
		c.savedPath = ""
		c.copied = false
		if err != nil {
			c.notice = err.Error()
		} else {
			c.notice = theme.Tr("已打开打印", "Print dialog opened")
		}
	}
	c.mu.Unlock()
	c.notifyRedraw()
	return err
}

func writeTempPrintPDF(title string, data []byte) (string, error) {
	dir := filepath.Join(os.TempDir(), printTempSubdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	cleanupStalePrintFiles(dir, printTempMaxAge)
	name := suggestedExportFilename(title, model.ExportPDF)
	tmpPath, err := files.ReserveUniqueFile(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	if err := files.WriteFileAtomic(tmpPath, data, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func cleanupStalePrintFiles(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func (c *Controller) defaultExportDirLocked() string {
	if c.exportDir != "" {
		cur := filepath.Clean(c.exportDir)
		for cur != "" && cur != string(filepath.Separator) && cur != "." {
			if info, err := os.Stat(cur); err == nil && info.IsDir() {
				return cur
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []string{"Downloads", "Documents", ""} {
			cand := home
			if sub != "" {
				cand = filepath.Join(home, sub)
			}
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				return cand
			}
		}
	}
	return os.TempDir()
}

func (c *Controller) revealSaved() {
	c.mu.Lock()
	p := c.savedPath
	c.mu.Unlock()
	if p != "" && mygo.App.IsReady() {
		mygo.Shell.ShowItemInFolder(p)
	}
}
