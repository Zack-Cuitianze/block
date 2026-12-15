package modals

import (
	"bytes"
	"container/list"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	internalui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	searchListDefaultWidth    float32 = 280
	searchListMinWidth        float32 = 160
	searchListMaxWidth        float32 = 520
	searchPreviewMinWidth     float32 = 240
	searchPreviewMinCardW     float32 = 560 // 比这窄就只留列表，不放预览
	searchPreviewPadX         float32 = theme.Space24
	searchPreviewPadY         float32 = theme.Space20
	searchPreviewMaxBytes             = 2 << 20
	searchPreviewRenderBytes          = 512 << 10 // 比这大的笔记不整篇渲染，只列命中的行
	searchPreviewSyncBytes            = 24 << 10  // 小笔记直接在当帧同步解析（<0.5ms）
	searchPreviewMaxExcerpts          = 6
	searchPreviewLineCap              = 480
	searchPreviewCacheCap             = 24
	searchPreviewWindowBefore         = 45
	searchPreviewWindowAfter          = 75
)

// searchExcerpt 是预览里的一段：文件里命中的一整行（太长时截取命中附近）。
// line 为 0 表示只有标题命中，这段是笔记开头。
type searchExcerpt struct {
	line  int
	text  string
	marks [][2]int
}

// searchPreview 缓存当前选中结果的预览，换选中项或改关键词才切换。
// 一般是整篇笔记用编辑器同款虚拟化渲染（doc）；超大笔记首次切换先瞬间展示命中附近的聚焦窗口，
// 后台解析完整篇后无缝升级并缓存，再次切换 0ms 命中。
type searchPreview struct {
	key      string
	docKey   string
	path     string
	query    string
	line     int
	indexVer uint64
	doc      *editor.Session
	excerpts []searchExcerpt
	lines    int // 命中处数（整篇渲染时）或命中行数（只列命中行时）
	partial  bool
}

type previewCacheEntry struct {
	key string
	pv  *searchPreview
}

type searchPreviewLRU struct {
	mu    sync.Mutex
	cap   int
	ll    *list.List
	items map[string]*list.Element
}

func newSearchPreviewLRU(capacity int) *searchPreviewLRU {
	if capacity <= 0 {
		capacity = searchPreviewCacheCap
	}
	return &searchPreviewLRU{
		cap:   capacity,
		ll:    list.New(),
		items: make(map[string]*list.Element, capacity),
	}
}

func (c *searchPreviewLRU) Get(key string) (*searchPreview, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		return elem.Value.(*previewCacheEntry).pv, true
	}
	return nil, false
}

func (c *searchPreviewLRU) Put(key string, pv *searchPreview) {
	if c == nil || key == "" || pv == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		old := elem.Value.(*previewCacheEntry)
		if old.pv != nil && old.pv != pv && old.pv.doc != nil {
			old.pv.doc.ClosePreview()
		}
		old.pv = pv
		c.ll.MoveToFront(elem)
		return
	}
	elem := c.ll.PushFront(&previewCacheEntry{key: key, pv: pv})
	c.items[key] = elem
	for c.ll.Len() > c.cap {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ev := back.Value.(*previewCacheEntry)
		delete(c.items, ev.key)
		c.ll.Remove(back)
		if ev.pv != nil && ev.pv.doc != nil {
			ev.pv.doc.ClosePreview()
		}
	}
}

func (c *searchPreviewLRU) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for elem := c.ll.Front(); elem != nil; elem = elem.Next() {
		ev := elem.Value.(*previewCacheEntry)
		if ev.pv != nil && ev.pv.doc != nil {
			ev.pv.doc.ClosePreview()
		}
	}
	c.ll.Init()
	clear(c.items)
}

var searchPreviewCodec = markdown.NewCodec()

func (st *searchPaletteState) ensurePreviewCache() *searchPreviewLRU {
	if st.previewCache == nil {
		st.previewCache = newSearchPreviewLRU(searchPreviewCacheCap)
	}
	return st.previewCache
}

func (st *searchPaletteState) cancelPreviewWork() {
	st.previewMu.Lock()
	cancel := st.previewCancel
	st.previewCancel = nil
	prefCancel := st.prefetchCancel
	st.prefetchCancel = nil
	st.previewMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if prefCancel != nil {
		prefCancel()
	}
}

func previewCacheKey(hit model.SearchHit, query string, modNano, size int64) string {
	return hit.Path + "\x00" + strings.TrimSpace(query) + "\x00" + strconv.Itoa(hit.Line) + "\x00" + strconv.FormatInt(modNano, 10) + ":" + strconv.FormatInt(size, 10)
}

// statPreviewMeta fetches cached RAM bytes (when indexed) or lightweight disk stat
// metadata without ever reading large files from disk on the UI thread.
func statPreviewMeta(path string) (raw []byte, modNano, size int64, fromCache bool, ok bool) {
	if data, mt, sz, hit := files.ReadCachedNoteBytes(path); hit {
		return data, mt, sz, true, true
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, 0, false, false
	}
	return nil, info.ModTime().UnixNano(), info.Size(), false, true
}

func readPreviewRawBytes(path string) (raw []byte, modNano, size int64, fromCache bool, ok bool) {
	if data, mt, sz, hit := files.ReadCachedNoteBytes(path); hit {
		return data, mt, sz, true, true
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, 0, false, false
	}
	modNano = info.ModTime().UnixNano()
	size = info.Size()
	if size > searchPreviewMaxBytes {
		return nil, modNano, size, false, true
	}
	b, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(b) {
		return nil, modNano, size, false, false
	}
	return b, modNano, size, false, true
}

func (st *searchPaletteState) previewFor(hit model.SearchHit, query string, hits []model.SearchHit, selected int, onReady func()) *searchPreview {
	normQ := strings.TrimSpace(query)
	idxVer := files.SearchIndexVersion()

	// 0ms hot path: already displaying the exact full preview (covers every repaint
	// frame AND instant close->reopen within the 5-minute retention window with zero I/O).
	if st.preview.doc != nil && !st.preview.partial &&
		st.preview.path == hit.Path &&
		st.preview.query == normQ &&
		st.preview.line == hit.Line &&
		st.preview.indexVer == idxVer {
		return &st.preview
	}

	cache := st.ensurePreviewCache()
	raw, modNano, size, fromCache, hasMeta := statPreviewMeta(hit.Path)
	key := previewCacheKey(hit, normQ, modNano, size)

	// Always check if the full preview is now available in the LRU cache (e.g. prefetched or just finished async build).
	if cached, ok := cache.Get(key); ok {
		if st.preview.key != key || st.preview.partial {
			if st.preview.partial && st.preview.doc != nil && st.preview.doc != cached.doc {
				st.preview.doc.ClosePreview()
			}
			cached.indexVer = idxVer
			st.preview = *cached
			st.schedulePreviewPrefetch(hits, selected, query)
		}
		return &st.preview
	}

	if st.preview.key == key {
		return &st.preview
	}

	// Switching to an uncached item: close any temporary partial doc (full docs live in cache).
	if st.preview.partial && st.preview.doc != nil {
		st.preview.doc.ClosePreview()
	}

	// Synchronous path for tests/probes or small notes (<= 24 KB parses in < 0.5 ms).
	syncBuild := testing.Testing() || internalui.IsProbeEnabled() || !hasMeta || size <= searchPreviewSyncBytes
	if syncBuild {
		if !fromCache && hasMeta && size <= searchPreviewMaxBytes {
			if b, err := os.ReadFile(hit.Path); err == nil && utf8.Valid(b) {
				raw = b
			}
		}
		pv := buildFullSearchPreview(hit, normQ, raw, size)
		pv.key = key
		pv.docKey = key + ":f"
		pv.path = hit.Path
		pv.query = normQ
		pv.line = hit.Line
		pv.indexVer = idxVer
		cache.Put(key, &pv)
		st.preview = pv
		st.schedulePreviewPrefetch(hits, selected, query)
		return &st.preview
	}

	// Large note (> 24 KB) cache miss: never read or parse the full file on the UI thread.
	// If bytes are in RAM index, show a fence-aware focused window (< 0.5 ms); otherwise show
	// the hit's instant snippet (< 0.05 ms) while a background goroutine loads & builds full preview.
	instant := buildInstantWindowPreview(hit, normQ, raw, size)
	instant.key = key
	instant.docKey = key + ":w"
	instant.path = hit.Path
	instant.query = normQ
	instant.line = hit.Line
	instant.indexVer = idxVer
	instant.partial = true
	st.preview = instant

	st.scheduleAsyncPreviewUpgrade(key, hit, normQ, raw, size, idxVer, hits, selected, onReady)
	return &st.preview
}

func (st *searchPaletteState) scheduleAsyncPreviewUpgrade(
	key string,
	hit model.SearchHit,
	query string,
	raw []byte,
	size int64,
	idxVer uint64,
	hits []model.SearchHit,
	selected int,
	onReady func(),
) {
	ctx, cancel := context.WithCancel(context.Background())
	gen := st.previewGen.Add(1)

	st.previewMu.Lock()
	prevCancel := st.previewCancel
	st.previewCancel = cancel
	st.previewMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}

	cache := st.ensurePreviewCache()
	hitsSnap := append([]model.SearchHit(nil), hits...)

	go func() {
		defer cancel()
		if ctx.Err() != nil || st.previewGen.Load() != gen {
			return
		}
		pv := buildFullSearchPreview(hit, query, raw, size)
		pv.key = key
		pv.docKey = key + ":f"
		pv.path = hit.Path
		pv.query = query
		pv.line = hit.Line
		pv.indexVer = idxVer
		if ctx.Err() != nil {
			if pv.doc != nil {
				pv.doc.ClosePreview()
			}
			return
		}
		cache.Put(key, &pv)
		if st.previewGen.Load() == gen && onReady != nil {
			onReady()
		}
		// After upgrading the active hit, prefetch adjacent hits while CPU is idle.
		if ctx.Err() == nil && st.previewGen.Load() == gen {
			st.schedulePreviewPrefetch(hitsSnap, selected, query)
		}
	}()
}

// schedulePreviewPrefetch pre-builds full previews for neighboring hits (selected+1, -1, +2, +3, -2)
// in the background so pressing Up/Down lands on a 0ms cache hit.
func (st *searchPaletteState) schedulePreviewPrefetch(hits []model.SearchHit, selected int, query string) {
	if testing.Testing() || internalui.IsProbeEnabled() || len(hits) <= 1 {
		return
	}
	offsets := [...]int{1, -1, 2, 3, -2}
	var targets []model.SearchHit
	for _, off := range offsets {
		idx := selected + off
		if idx >= 0 && idx < len(hits) {
			targets = append(targets, hits[idx])
		}
	}
	if len(targets) == 0 {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	st.previewMu.Lock()
	prev := st.prefetchCancel
	st.prefetchCancel = cancel
	st.previewMu.Unlock()
	if prev != nil {
		prev()
	}

	cache := st.ensurePreviewCache()
	go func() {
		defer cancel()
		for _, h := range targets {
			if ctx.Err() != nil {
				return
			}
			raw, modNano, size, _, ok := readPreviewRawBytes(h.Path)
			if !ok {
				continue
			}
			key := previewCacheKey(h, query, modNano, size)
			if _, exists := cache.Get(key); exists {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			pv := buildFullSearchPreview(h, query, raw, size)
			pv.key = key
			pv.docKey = key + ":f"
			pv.path = h.Path
			pv.query = strings.TrimSpace(query)
			pv.line = h.Line
			pv.indexVer = files.SearchIndexVersion()
			if ctx.Err() != nil {
				if pv.doc != nil {
					pv.doc.ClosePreview()
				}
				return
			}
			cache.Put(key, &pv)
		}
	}()
}

func (st *searchPaletteState) closePreview() {
	st.previewGen.Add(1)
	st.cancelPreviewWork()
	if st.preview.partial && st.preview.doc != nil {
		st.preview.doc.ClosePreview()
	}
	st.preview = searchPreview{}
	if st.previewCache != nil {
		st.previewCache.Clear()
	}
}

// noteDocForPreview 把文件内容变成可渲染的文档；不是 Markdown 的文件整篇当代码块显示。
func noteDocForPreview(path, content string) *model.Doc {
	if files.IsMarkdown(path) {
		return searchPreviewCodec.Parse(content)
	}
	fence := "```"
	for strings.Contains(content, fence) {
		fence += "`"
	}
	lang := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	return searchPreviewCodec.Parse(fence + lang + "\n" + strings.TrimRight(content, "\n") + "\n" + fence + "\n")
}

// withPreviewTitle 在预览最前面补上笔记标题；正文自己已经以标题开头时不再叠一行。
func withPreviewTitle(hit model.SearchHit, doc *model.Doc) *model.Doc {
	title := strings.TrimSpace(hit.Title)
	if doc == nil || title == "" || !files.IsMarkdown(hit.Path) {
		return doc
	}
	for i := range doc.Blocks {
		if strings.TrimSpace(doc.Blocks[i].PlainText()) == "" {
			continue
		}
		if doc.Blocks[i].Kind.IsHeading() {
			return doc
		}
		break
	}
	head := model.Block{ID: model.NewBlockID(), Kind: model.BlockHeading1}
	head.SetText(title)
	doc.Blocks = append([]model.Block{head}, doc.Blocks...)
	return doc
}

// sliceMarkdownWindowAroundLine extracts a fence-aware window of lines around targetLine (1-based)
// from raw UTF-8 bytes in O(N) time without allocating the whole file as a string, so giant notes
// render their matched context on Frame 0 in < 0.5 ms.
func sliceMarkdownWindowAroundLine(raw []byte, path string, targetLine, before, after int) string {
	if len(raw) == 0 {
		return ""
	}
	if targetLine <= 0 {
		targetLine = 1
	}
	startLine := max(1, targetLine-before)
	endLine := targetLine + after

	isMD := files.IsMarkdown(path)
	var (
		inFence     bool
		fenceChar   byte
		fenceLen    int
		fenceHeader string

		winStartByte = -1
		winEndByte   = len(raw)
		openHeader   string
		endInFence   bool
		endFenceChar byte
		endFenceLen  int
	)

	lineNum := 0
	pos := 0
	for pos <= len(raw) {
		lineNum++
		nl := bytes.IndexByte(raw[pos:], '\n')
		var lineEnd int
		var nextPos int
		if nl >= 0 {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		} else {
			lineEnd = len(raw)
			nextPos = len(raw) + 1
		}
		if lineNum == startLine {
			winStartByte = pos
			if inFence {
				openHeader = fenceHeader
			}
		}
		if isMD {
			line := raw[pos:lineEnd]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			trimmed := bytes.TrimLeft(line, " \t")
			if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				ch := trimmed[0]
				cnt := 0
				for cnt < len(trimmed) && trimmed[cnt] == ch {
					cnt++
				}
				if !inFence {
					inFence = true
					fenceChar = ch
					fenceLen = cnt
					fenceHeader = string(trimmed)
				} else if ch == fenceChar && cnt >= fenceLen && len(bytes.TrimSpace(trimmed[cnt:])) == 0 {
					inFence = false
					fenceChar = 0
					fenceLen = 0
					fenceHeader = ""
				}
			}
		}
		if lineNum == endLine {
			winEndByte = lineEnd
			endInFence = inFence
			endFenceChar = fenceChar
			endFenceLen = fenceLen
			break
		}
		pos = nextPos
	}

	if winStartByte < 0 {
		// targetLine exceeded total lines; take the start of the file.
		winStartByte = 0
		winEndByte = min(len(raw), 8<<10)
		for winEndByte < len(raw) && !utf8.RuneStart(raw[winEndByte]) {
			winEndByte--
		}
	}

	window := string(raw[winStartByte:winEndByte])
	if !isMD {
		return window
	}
	var b strings.Builder
	b.Grow(len(window) + 64)
	if openHeader != "" {
		b.WriteString(openHeader)
		b.WriteByte('\n')
	}
	b.WriteString(window)
	if endInFence && endFenceLen >= 3 {
		if !strings.HasSuffix(window, "\n") {
			b.WriteByte('\n')
		}
		for range endFenceLen {
			b.WriteByte(endFenceChar)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func buildInstantWindowPreview(hit model.SearchHit, query string, raw []byte, size int64) searchPreview {
	q := strings.TrimSpace(query)
	var pv searchPreview
	if len(raw) > 0 {
		window := sliceMarkdownWindowAroundLine(raw, hit.Path, hit.Line, searchPreviewWindowBefore, searchPreviewWindowAfter)
		pv.doc = editor.NewNotePreview(hit.Path, noteDocForPreview(hit.Path, window), searchPreviewCodec)
		pv.doc.SetPreviewPadding(searchPreviewPadY, searchPreviewPadX, searchPreviewPadY, searchPreviewPadX)
		pv.doc.HighlightSearch(q)
		if q != "" {
			if cnt := files.CountExactMatchesBytes(raw, q); cnt > 0 {
				pv.lines = cnt
			} else if hit.Line > 0 {
				pv.lines = 1
			}
		}
		return pv
	}
	// File bytes aren't in RAM index yet: show the hit's instant snippet (< 0.05 ms)
	// without doing any synchronous disk read on the UI thread; background upgrade fills full preview.
	if strings.TrimSpace(hit.Snippet) != "" {
		text, m := clipPreviewLine(hit.Snippet, files.FindBodyHighlights(hit.Snippet, q))
		pv.excerpts = []searchExcerpt{{line: hit.Line, text: text, marks: m}}
		if hit.Line > 0 {
			pv.lines = 1
		}
	}
	pv.doc = editor.NewNotePreview(hit.Path, excerptDocForPreview(hit, pv.excerpts, pv.lines-len(pv.excerpts)), searchPreviewCodec)
	pv.doc.SetPreviewPadding(searchPreviewPadY, searchPreviewPadX, searchPreviewPadY, searchPreviewPadX)
	pv.doc.HighlightSearch(q)
	return pv
}

func buildFullSearchPreview(hit model.SearchHit, query string, raw []byte, size int64) searchPreview {
	q := strings.TrimSpace(query)
	var pv searchPreview
	if len(raw) == 0 && size <= searchPreviewRenderBytes {
		if info, err := os.Stat(hit.Path); err == nil {
			size = info.Size()
			if size <= searchPreviewRenderBytes {
				if b, err := os.ReadFile(hit.Path); err == nil && utf8.Valid(b) {
					raw = b
				}
			}
		}
	}
	if len(raw) > 0 && size <= searchPreviewRenderBytes {
		pv.doc = editor.NewNotePreview(hit.Path, withPreviewTitle(hit, noteDocForPreview(hit.Path, string(raw))), searchPreviewCodec)
		pv.doc.SetPreviewPadding(searchPreviewPadY, searchPreviewPadX, searchPreviewPadY, searchPreviewPadX)
		pv.lines = pv.doc.HighlightSearch(q)
		return pv
	}
	return buildExcerptPreview(hit, query, raw, size)
}

func buildExcerptPreview(hit model.SearchHit, query string, raw []byte, size int64) searchPreview {
	q := strings.TrimSpace(query)
	var pv searchPreview
	if q != "" {
		if len(raw) == 0 && size <= searchPreviewMaxBytes {
			if info, err := os.Stat(hit.Path); err == nil && info.Size() <= searchPreviewMaxBytes {
				if b, err := os.ReadFile(hit.Path); err == nil && utf8.Valid(b) {
					raw = b
				}
			}
		}
		if len(raw) > 0 && int64(len(raw)) <= searchPreviewMaxBytes {
			rest := raw
			lineNum := 0
			for {
				lineNum++
				nl := bytes.IndexByte(rest, '\n')
				var lb []byte
				if nl >= 0 {
					lb = rest[:nl]
					rest = rest[nl+1:]
				} else {
					lb = rest
				}
				if len(lb) > 0 && lb[len(lb)-1] == '\r' {
					lb = lb[:len(lb)-1]
				}
				line := string(lb)
				marks := files.FindBodyHighlights(line, q)
				if len(marks) > 0 {
					pv.lines++
					if len(pv.excerpts) < searchPreviewMaxExcerpts {
						text, m := clipPreviewLine(line, marks)
						pv.excerpts = append(pv.excerpts, searchExcerpt{line: lineNum, text: text, marks: m})
					}
				}
				if nl < 0 {
					break
				}
			}
		}
	}
	if len(pv.excerpts) == 0 && strings.TrimSpace(hit.Snippet) != "" {
		text, m := clipPreviewLine(hit.Snippet, files.FindBodyHighlights(hit.Snippet, q))
		pv.excerpts = []searchExcerpt{{line: hit.Line, text: text, marks: m}}
		if hit.Line > 0 {
			pv.lines = 1
		}
	}
	pv.doc = editor.NewNotePreview(hit.Path, excerptDocForPreview(hit, pv.excerpts, pv.lines-len(pv.excerpts)), searchPreviewCodec)
	pv.doc.SetPreviewPadding(searchPreviewPadY, searchPreviewPadX, searchPreviewPadY, searchPreviewPadX)
	pv.doc.HighlightSearch(q)
	return pv
}

func excerptDocForPreview(hit model.SearchHit, excerpts []searchExcerpt, more int) *model.Doc {
	label := hit.Title
	if label == "" {
		label = searchFolderName(hit.Path)
	}
	var blocks []model.Block
	if label != "" {
		b := model.Block{ID: model.NewBlockID(), Kind: model.BlockHeading3}
		b.SetText(label)
		blocks = append(blocks, b)
	}
	for _, ex := range excerpts {
		where := theme.Tr("开头", "Beginning")
		if ex.line > 0 {
			where = theme.Tr(fmt.Sprintf("第 %d 行", ex.line), fmt.Sprintf("Line %d", ex.line))
		}
		meta := model.Block{ID: model.NewBlockID(), Kind: model.BlockQuote}
		meta.SetText(where)
		blocks = append(blocks, meta)
		body := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph}
		body.SetText(ex.text)
		blocks = append(blocks, body)
	}
	if len(excerpts) > 0 && more > 0 {
		rest := model.Block{ID: model.NewBlockID(), Kind: model.BlockQuote}
		rest.SetText(theme.Tr(fmt.Sprintf("还有 %d 处", more), fmt.Sprintf("%d more", more)))
		blocks = append(blocks, rest)
	}
	if len(blocks) == 0 {
		return model.NewEmptyDoc()
	}
	return &model.Doc{Blocks: blocks}
}

// clipPreviewLine 去掉行首空白；行太长时只留命中附近一段，前后补「…」。
func clipPreviewLine(line string, marks [][2]int) (string, [][2]int) {
	trimmed := strings.TrimLeft(line, " \t")
	shift := len(line) - len(trimmed)
	start, end := 0, len(trimmed)
	if len(trimmed) > searchPreviewLineCap {
		first := 0
		if len(marks) > 0 {
			first = max(marks[0][0]-shift, 0)
		}
		start = max(first-searchPreviewLineCap/4, 0)
		for start > 0 && !utf8.RuneStart(trimmed[start]) {
			start--
		}
		end = min(start+searchPreviewLineCap, len(trimmed))
		for end < len(trimmed) && !utf8.RuneStart(trimmed[end]) {
			end--
		}
	}
	prefix, suffix := "", ""
	if start > 0 {
		prefix = "…"
	}
	if end < len(trimmed) {
		suffix = "…"
	}
	text := prefix + trimmed[start:end] + suffix
	off := shift + start - len(prefix)
	var out [][2]int
	for _, r := range marks {
		s, e := r[0]-off, r[1]-off
		lo, hi := len(prefix), len(prefix)+end-start
		s, e = max(s, lo), min(e, hi)
		if s < e {
			out = append(out, [2]int{s, e})
		}
	}
	return text, out
}

// renderSearchPreview 画右边纸上的预览：整篇笔记按编辑器的样子虚拟化渲染，
// 标出每一处命中并定位到第一处。
func renderSearchPreview(c *ui.Context, st *searchPaletteState, hits []model.SearchHit, selected int, query string, paneW float32, onReady func()) {
	pv := st.previewFor(hits[selected], query, hits, selected, onReady)
	body := ui.Box(c.Key("search-preview-scroll")).FillWidth().Grow(1).MinHeight(0).Clip()
	body.Children(func() {
		if pv.doc == nil {
			return
		}
		docKey := pv.docKey
		if docKey == "" {
			docKey = pv.key
		}
		ui.Box(c.Key("search-preview-doc:" + docKey)).Fill().Children(func() {
			pv.doc.Render(c, max(paneW, 160), true)
		})
	})
}
