package editor

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	codeVirtLineThreshold = 60
	codeVirtChunkLines    = 40
)

type codeInputBuffer struct {
	text   string
	buffer *ui.TextBuffer
	synced bool
}

// Binding a new string drops every native line layout. For a small
// document-side edit, replace just the changed runes and keep both ends
// of the control's selection. The caller must not echo the change back
// into the document's undo stack.
func syncCodeArea(c *ui.Context, draft *string, before string) (ui.Element, bool) {
	want := *draft
	if before == "" || before == want || len(want) < 8192 ||
		!utf8.ValidString(before) || !utf8.ValidString(want) || strings.Contains(want, "\r") {
		return ui.TextAreaBase(c, draft), false
	}
	lo, suffix, part := editWindow(before, want, -1)
	end := utf8.RuneCountInString(before) - suffix
	if len(part) > 2048 || end-lo > 2048 {
		return ui.TextAreaBase(c, draft), false
	}
	*draft = before
	area := ui.TextAreaBase(c, draft)
	area.Changed()
	anchor, caret := area.TextAnchorCaret()
	if *draft != before {
		// A native callback raced the new binding. As with TextAreaBase,
		// the updated document takes precedence over a stale native value.
		lo, end, part = 0, utf8.RuneCountInString(*draft), want
	}
	// The control retains the inserted text for local undo.
	area.ReplaceText(lo, end, strings.Clone(part)).SetTextSelection(anchor, caret)
	return area, true
}

// Native caret queries repeatedly translate UTF-16 offsets within a line.
// ASCII offsets are already direct, and a rope slice per paragraph costs
// more on ordinary multiline code. Keep the choice until the
// card unmounts. Undo also asks for focus and must not reset the editor.
func codeTextArea(c *ui.Context, card ui.Element, draft *string, restoring bool) (ui.Element, *codeInputBuffer) {
	state := ui.Local(card, "code-buffer", func() codeInputBuffer {
		if len(*draft) >= 32*1024 && strings.Count(*draft, "\n") <= 4 {
			for line := range strings.SplitSeq(*draft, "\n") {
				if len(line) >= 32*1024 && utf8.RuneCountInString(line) < len(line) {
					return codeInputBuffer{text: *draft, buffer: ui.NewTextBuffer(*draft)}
				}
			}
		}
		return codeInputBuffer{}
	})
	if state.buffer == nil {
		before := state.text
		if restoring {
			// Restoring focus or a selection also restores native scrolling.
			before = ""
		}
		area, synced := syncCodeArea(c, draft, before)
		state.synced = synced
		state.text = ""
		return area, state
	}
	// Reconcile document edits (undo, Tab, remote updates) before the
	// control consumes native changes. Avoid flattening on unchanged frames.
	if state.text != *draft {
		state.buffer.Set(*draft)
		state.text = *draft
	}
	area := ui.TextAreaBufferBase(c, state.buffer)
	if area.Changed() {
		state.text = state.buffer.String()
		*draft = state.text
	}
	return area, state
}

// Inside a clipped area, relaying out wrapped lines can shift the native
// scroll anchor. Keep full binding for those layouts. Fallback fonts can
// make a single row slightly taller than the nominal line height.
func codeLinesStable(lines *ui.TextLines, h, lineH float32) bool {
	if lines.Height() <= h {
		return true
	}
	var y float32
	for i := 1; i <= lines.Count(); i++ {
		next := lines.Top(i)
		if next-y > lineH*1.5 {
			return false
		}
		y = next
	}
	return true
}

// Only colors are sent to the native input. Near the top of the document
// there is no need to copy and merge thousands of offscreen color runs.
// Keep tokenizing the whole source, including multiline strings and comments.
func (s *Session) visibleCodeColors(c *ui.Context, ta ui.Element, code string, ranges []ui.TextRange, lineH float32, syncSel bool) []ui.TextRange {
	if len(ranges) < 512 || s.embedded || s.notePreview || s.bodyScroll.Scrolling() || s.jump.pending || ta.Composing() {
		return ranges
	}
	_, h := c.Size()
	if s.bodyScroll.Y > h {
		return ranges
	}
	_, caret := ta.TextAnchorCaret()
	if syncSel {
		caret = s.selHead.Offset
	}
	// A wrapped area may have its own scrollbar. Allow for its entire
	// scroll range unless we're resetting the caret to the first line.
	bottom := s.bodyScroll.Y + 2*h
	if !syncSel || caret != 0 {
		var lines ui.TextLines
		ta.TrackLines(&lines)
		if ta.Bounds().H <= 0 {
			return ranges
		}
		bottom += max(0, lines.Height()-ta.Bounds().H)
	}
	// Two windows of hard lines cover wrapping and a pending scroll.
	end := 0
	for range int(bottom/lineH) + 2 {
		i := strings.IndexByte(code[end:], '\n')
		if i < 0 {
			return ranges
		}
		end += i + 1
	}
	limit := utf8.RuneCountInString(code[:end])
	if caret >= limit {
		return ranges
	}
	for len(ranges) > 0 && ranges[len(ranges)-1].Start >= limit {
		ranges = ranges[:len(ranges)-1]
	}
	return ranges
}

// A native text area measures every paragraph inside its own bounds, even
// when the document clips almost all of it. On entry at the beginning,
// reserve the full height but grow the measured area a few screens per
// frame. The same native editor owns the entire string and its selection.
func (s *Session) mountCodeInput(c *ui.Context, ta ui.Element, lines *ui.TextLines, code string, lineH, full float32, syncSel bool) float32 {
	if lines.Count() < 512 {
		return full
	}
	type mount struct {
		next   time.Time
		height float32
		done   bool
	}
	m := ui.Local(ta, "code-mount", func() mount {
		return mount{done: !syncSel || s.selHead.Offset != 0 || s.embedded || s.notePreview || ta.Bounds().H > 0}
	})
	if m.done {
		return full
	}
	_, windowH := c.Size()
	anchor, caret := ta.TextAnchorCaret()
	if syncSel {
		anchor, caret = s.selAnchor.Offset, s.selHead.Offset
	}
	// A jump or a selection needs the original scroll extent immediately.
	// Allow typing at the beginning, but never follow a long wrapped line
	// beyond the part of the input that has been laid out.
	line, _, _ := strings.Cut(code, "\n")
	if s.jump.pending || s.bodyScroll.Scrolling() || s.bodyScroll.Y > windowH || ta.Composing() ||
		s.hasNonEmptySelection() || anchor != caret || caret > 64 || caret > 0 && caret > utf8.RuneCountInString(line) {
		m.done = true
		return full
	}
	now := c.Now()
	if !now.Before(m.next) {
		m.height += max(192*lineH, 2*windowH)
		m.next = now.Add(7 * time.Millisecond)
	}
	m.height = max(m.height, 2*windowH)
	if m.height >= full {
		m.done = true
		return full
	}
	c.After(m.next.Sub(now))
	ta.Margin(0, 0, full-m.height, 0).Scrollbars(false)
	ta.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll {
			return false
		}
		m.done = true
		// The temporary height must not trap a wheel event meant for the
		// page. Match the native double-precision sum at fractional zoom.
		fits := lines.Height() <= full && float64(lines.Count())*float64(lineH) <= float64(full)
		return fits && s.ForwardDocumentScroll(ev)
	})
	return m.height
}

// Lines measures the whole wrapped string in addition to laying out the
// editable paragraphs. On long blocks use the text area's own measurements
// instead, keeping the same growth limit and correcting newly wrapped rows.
func (s *Session) sizeCodeInput(c *ui.Context, ta ui.Element, state *codeInputBuffer, code string, lineH float32, syncSel bool, overlay func(*ui.Painter, ui.Rect)) {
	count := strings.Count(code, "\n") + 1
	limit := max(500, count+9)
	// On focus and selection restore the area reports a provisional height.
	// Use the full initial measurement so focus scrolls to the right place.
	if count < codeVirtLineThreshold && (len(code) < 8192 || syncSel || !ta.Focused()) {
		ta.Lines(1, limit).DrawOver(overlay)
		return
	}
	var lines ui.TextLines
	ta.Lines(0, 0).TrackLines(&lines)
	height := func() float32 {
		return clampFloat32(lines.Height(), float32(count)*lineH, float32(limit)*lineH)
	}
	h := height()
	drawn := s.mountCodeInput(c, ta, &lines, code, lineH, h, syncSel)
	retain := drawn == h && state.buffer == nil && count >= codeVirtLineThreshold && len(code) >= 8192 && !ta.Composing()
	ta.Height(drawn)
	ta.DrawOver(func(p *ui.Painter, r ui.Rect) {
		r.H += h - drawn
		overlay(p, r)
		if height() != h {
			c.Invalidate()
		} else if retain && codeLinesStable(&lines, h, lineH) {
			state.text = code
		}
	})
}

// A Mermaid preview has a column of connections or a single wrapping
// row of nodes. Keep complete lines so offscreen labels, including
// wrapped or multilingual ones, still contribute their actual height.
type mermaidNodeLine struct {
	first int
	top   float32
}

type mermaidNodeLayout struct {
	lines                                      []mermaidNodeLine
	font                                       string
	epoch                                      uint64
	viewport, bodyW, zoom, width, height, docY float32
	indent                                     int
	glass                                      bool
}

// For compact labels we can break lines before mounting thousands of
// controls. Keep native measurement for wrapping, custom fonts or any
// line too close to the available width to decide from glyph advances.
func (l *mermaidNodeLayout) shortLines(prev cachedCodePreview, width float32) {
	if runtime.GOOS != "darwin" || (l.font != "" && l.font != theme.DefaultUIFontStack()) || width < 100 {
		return
	}
	font := ui.Font{Family: l.font, Size: 14 * l.zoom, Weight: theme.WeightControl}
	shape := func(label string) (float32, float32) { return ui.ShapeText(label, font, 0).Size() }
	advances := make(bui.ShortTextAdvances)
	lines := []mermaidNodeLine{{}}
	var used, lineH, height, y float32
	gap := 8 * l.zoom
	for i, node := range prev.mmdNodes {
		w, h, ok := advances.Measure(prev.mmdLabels[node], 0, 0, shape)
		w += 2 * (theme.Space12 + 1)
		h += 2 * (theme.Space6 + 1)
		if !ok || w >= width-.1 {
			return
		}
		if i > 0 {
			used += gap
			if used+w > width-.1 && used+w < width+.1 {
				// Only remeasure the ambiguous line, not the whole graph.
				used = 0
				for _, id := range prev.mmdNodes[lines[len(lines)-1].first:i] {
					x, _ := shape(prev.mmdLabels[id])
					used += x + 2*(theme.Space12+1)
					used += gap
				}
				w, _ = shape(prev.mmdLabels[node])
				w += 2 * (theme.Space12 + 1)
				if used+w > width-.001 && used+w < width+.001 {
					return
				}
			}
			if used+w > width {
				y += lineH + gap
				height += lineH
				height += gap
				lines = append(lines, mermaidNodeLine{first: i, top: y})
				used, lineH = 0, 0
			}
		}
		used += w
		lineH = max(lineH, h)
	}
	l.lines, l.width, l.height = lines, width, height+lineH
}

func mermaidArrowLabel(label string) string {
	if label == "" {
		return "→"
	}
	return "— " + label + " →"
}

// Only premeasure connections that fit comfortably on one line. For
// wrapped rows use the actual bounds from the initial native layout.
func (l *mermaidNodeLayout) shortEdges(prev cachedCodePreview, width float32, n int) {
	if runtime.GOOS != "darwin" || (l.font != "" && l.font != theme.DefaultUIFontStack()) || width < 100 {
		return
	}
	font := ui.Font{Family: l.font, Size: 14 * l.zoom, Weight: theme.WeightControl}
	shape := func(label string) (float32, float32) { return ui.ShapeText(label, font, 0).Size() }
	advances := make(bui.ShortTextAdvances)
	measure := func(label string) (float32, float32) {
		if w, h, ok := advances.Measure(label, 0, 0, shape); ok {
			return w, h
		}
		return shape(label)
	}
	arrowFont := font
	arrowFont.Weight = theme.WeightTitle
	arrowSizes := make(map[string]ui.Rect)
	lines := make([]mermaidNodeLine, n)
	var y float32
	for i, e := range prev.mmdEdges[:n] {
		a, b := prev.mmdLabels[e.From], prev.mmdLabels[e.To]
		if a == "" || b == "" || max(len(a), len(b), len(e.Label)) > 64 {
			return
		}
		arrow, ok := arrowSizes[e.Label]
		if !ok {
			arrow.W, arrow.H = ui.ShapeText(mermaidArrowLabel(e.Label), arrowFont, 0).Size()
			arrowSizes[e.Label] = arrow
		}
		aw, ah := measure(a)
		bw, bh := measure(b)
		if aw+bw+arrow.W+4*(theme.Space12+1)+2*theme.Space4+16*l.zoom > width-2 {
			return
		}
		if i > 0 {
			y += 8 * l.zoom
		}
		lines[i] = mermaidNodeLine{first: i, top: y}
		y += max(max(ah, bh)+2*(theme.Space6+1), arrow.H) + 2*theme.Space2
	}
	l.lines, l.width, l.height = lines, width, y
}

func (s *Session) mermaidWindow(c *ui.Context, row ui.Element, b *model.Block, prev cachedCodePreview, n int) (int, int, []ui.Element) {
	l := prev.mmdLayout
	if l == nil || s.embedded || s.notePreview || (bui.IsProbeEnabled() && !forceVirtInTests) {
		return 0, n, nil
	}
	font, epoch, glass := c.Theme().Font, theme.FontEpoch(), theme.GlassShellEnabled()
	if l.font != font || l.epoch != epoch || l.viewport != s.viewportWidth || l.bodyW != s.standardWidth() ||
		l.zoom != s.zoom() || l.indent != b.Indent || l.glass != glass {
		*l = mermaidNodeLayout{font: font, epoch: epoch, viewport: s.viewportWidth, bodyW: s.standardWidth(),
			zoom: s.zoom(), indent: b.Indent, glass: glass}
		if !s.minimal && b.Indent == 0 && s.bodyScroll.Y == 0 {
			// Subtract both the code card and the preview padding and border.
			width := min(l.bodyW, l.viewport-s.leftContentGutter()-s.rightContentInset()) - s.scale(2*(12+14)) - 2
			if glass {
				width++
			}
			if len(prev.mmdEdges) > 0 {
				l.shortEdges(prev, width, n)
			} else {
				l.shortLines(prev, width)
			}
		}
	}
	var measure []ui.Element
	first, end := 0, n
	if len(l.lines) == 0 {
		measure = make([]ui.Element, n)
	} else {
		_, h := c.Size()
		top := min(s.bodyScroll.Y-l.docY, max(0, l.height-h))
		start := max(0, sort.Search(len(l.lines), func(i int) bool { return l.lines[i].top > top-96 })-1)
		bottom := top + h + 96
		if s.bodyScroll.Y == 0 {
			// Even the very first block starts below the canvas padding,
			// header and preview inset. Keep space for the next row.
			bottom = min(bottom, h-s.canvasTopPad()-s.scale(codeHeaderPad+codePreviewPadY)+16)
		}
		stop := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].top > bottom })
		first = l.lines[start].first
		if stop < len(l.lines) {
			end = l.lines[stop].first
		}
		row.Height(l.height).Padding(l.lines[start].top, 0, 0, 0)
	}
	row.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		y := s.winToDocRect(r).Y
		if measure != nil {
			// Items are centered on their line. A taller font can move
			// the line's top above the first label on it.
			origin, bottom := row.LayoutBounds().Y, float32(0)
			for i, el := range measure {
				rect := el.LayoutBounds()
				top := rect.Y - origin
				if i == 0 || top >= bottom {
					l.lines = append(l.lines, mermaidNodeLine{first: i, top: top})
				} else {
					line := &l.lines[len(l.lines)-1]
					line.top = min(line.top, top)
				}
				bottom = max(bottom, top+rect.H)
			}
			l.height, l.width = r.H, r.W
		} else if r.W < l.width-.01 || r.W > l.width+.01 {
			l.lines = nil
			c.Invalidate()
		} else if y < l.docY-80 || s.bodyScroll.Y > 0 && y > l.docY+80 {
			c.Invalidate()
		}
		l.docY = y
	})
	return first, end, measure
}

type codeVirtChunk struct {
	startLine    int
	endLine      int // exclusive
	startByte    int
	endByte      int // exclusive (excludes trailing '\n' separator)
	startRune    int
	endRune      int // exclusive of trailing '\n'
	text         string
	withBreak    string // The separator occupies selection space but no extra visible row.
	spans        []ui.Span
	spansReady   bool
	measuredH    float32
	docY         float32
	painted      bool
	lay          *ui.TextLayout
	layW         float32
	layFont      string
	layFontSz    float32
	layEpoch     uint64
	selLo, selHi int
	selRects     []ui.Rect
}

type codeVirtState struct {
	code    string
	canon   string
	dark    bool
	colors  syntaxColorKey
	langGen uint64
	lines   int
	runes   int
	active  bool
	mounted []int
	chunks  []codeVirtChunk
}

func (s *Session) activeCodeView(b *model.Block) *codeVirtState {
	if st := s.codeVirtCache[b.ID]; st != nil && st.active && st.code == b.Code {
		return st
	}
	return nil
}

func (s *Session) codeChunkRect(ch *codeVirtChunk, block ui.Rect) ui.Rect {
	block.Y = s.docToWinRect(ui.Rect{Y: ch.docY}).Y
	block.H = ch.measuredH
	return block
}

func (s *Session) shouldVirtualizeReadOnlyCode(b *model.Block) bool {
	if (s.embedded && !s.readOnly) || b == nil || len(b.Code) < 256 {
		return false
	}
	if bui.IsProbeEnabled() && !forceVirtInTests {
		return false
	}
	return countNewlinesAtLeast(b.Code, codeVirtLineThreshold)
}

func countNewlinesAtLeast(s string, target int) bool {
	if target <= 0 {
		return true
	}
	count := 0
	for i := 0; i < len(s); {
		nl := strings.IndexByte(s[i:], '\n')
		if nl < 0 {
			return false
		}
		count++
		if count >= target {
			return true
		}
		i += nl + 1
	}
	return false
}

func (s *Session) ensureCodeVirtState(id model.BlockID, code, canon string, dark bool) *codeVirtState {
	if s.codeVirtCache == nil {
		s.codeVirtCache = make(map[model.BlockID]*codeVirtState)
	}
	synPal := syntaxPalette(dark)
	colors := syntaxColorKey{syn: synPal.Syntax(), add: synPal.DiffAddFG, del: synPal.DiffDelFG}
	langGen := languageGeneration()

	if st, ok := s.codeVirtCache[id]; ok && st.code == code && st.canon == canon && st.dark == dark && st.colors == colors && st.langGen == langGen {
		return st
	}

	chunks, lineIdx, runePos := splitCodeChunks(code)
	st := &codeVirtState{
		code:    code,
		canon:   canon,
		dark:    dark,
		colors:  colors,
		langGen: langGen,
		lines:   lineIdx,
		runes:   runePos,
		chunks:  chunks,
	}
	s.codeVirtCache[id] = st
	return st
}

func splitCodeChunks(code string) ([]codeVirtChunk, int, int) {
	var chunks []codeVirtChunk
	lineIdx := 0
	bytePos := 0
	runePos := 0
	n := len(code)
	for bytePos <= n {
		chunkStartLine := lineIdx
		chunkStartByte := bytePos
		chunkStartRune := runePos
		linesInChunk := 0
		chunkEndByte := bytePos
		chunkEndRune := runePos

		for linesInChunk < codeVirtChunkLines {
			nl := strings.IndexByte(code[bytePos:], '\n')
			if nl < 0 {
				seg := code[bytePos:]
				runePos += utf8.RuneCountInString(seg)
				bytePos = n
				chunkEndByte = n
				chunkEndRune = runePos
				lineIdx++
				linesInChunk++
				break
			}
			seg := code[bytePos : bytePos+nl]
			runePos += utf8.RuneCountInString(seg)
			chunkEndByte = bytePos + nl
			chunkEndRune = runePos
			// Consume '\n'
			bytePos += nl + 1
			runePos++
			lineIdx++
			linesInChunk++
			if bytePos >= n {
				break
			}
		}

		chunks = append(chunks, codeVirtChunk{
			startLine: chunkStartLine,
			endLine:   chunkStartLine + linesInChunk,
			startByte: chunkStartByte,
			endByte:   chunkEndByte,
			startRune: chunkStartRune,
			endRune:   chunkEndRune,
			text:      code[chunkStartByte:chunkEndByte],
			withBreak: code[chunkStartByte:bytePos],
		})
		if bytePos >= n {
			break
		}
	}

	return chunks, lineIdx, runePos
}

type codeSelectionPart struct {
	layout *ui.TextLayout
	rows   []ui.TextLine
}

type codeSelectionCache struct {
	chunks []codeVirtChunk
	parts  map[string]codeSelectionPart
	lo, hi int
	rects  []ui.Rect
}

// The native editor and its toolbar need the same selection geometry.
// Break at hard lines so typing doesn't invalidate unrelated paragraphs.
// Only retain parts still present in the current text.
func (s *Session) codeSelectionRects(id model.BlockID, text, family string, size, width float32, lo, hi int) []ui.Rect {
	e := s.textLayoutCache[id]
	epoch := theme.FontEpoch()
	match := !e.rich && e.fontFamily == family && e.fontSize == size && e.width == width && e.fontEpoch == epoch
	same := match && e.text == text
	if same && e.layout != nil || len(text) < 8192 || !countNewlinesAtLeast(text, codeVirtLineThreshold) {
		lay := s.cachedShapeBlock(id, text, nil, 0, family, size, theme.WeightRegular, 1.5, width, false)
		if lay == nil {
			return nil
		}
		return lay.SelectionRects(ui.TextInputRange{Start: utf8RuneToUTF16(text, lo), End: utf8RuneToUTF16(text, hi)})
	}
	cache := e.code
	if !same || cache == nil {
		chunks, _, _ := splitCodeChunks(text)
		next := &codeSelectionCache{chunks: chunks, parts: make(map[string]codeSelectionPart)}
		if match && cache != nil {
			for i := range chunks {
				key := chunks[i].withBreak
				if part, ok := cache.parts[key]; ok {
					next.parts[key] = part
				}
			}
		}
		cache = next
		if s.textLayoutCache == nil {
			s.textLayoutCache = make(map[model.BlockID]cachedBlockLayout)
		}
		s.textLayoutCache[id] = cachedBlockLayout{text: text, fontFamily: family, fontSize: size, width: width, fontEpoch: epoch, code: cache}
	}
	if cache.lo == lo && cache.hi == hi {
		return cache.rects
	}
	font := ui.Font{Family: family, Size: size, Weight: theme.WeightRegular, LineHeight: 1.5}
	var y float32
	var rects []ui.Rect
	for i := range cache.chunks {
		ch := &cache.chunks[i]
		if ch.startRune >= hi {
			break
		}
		part, ok := cache.parts[ch.withBreak]
		if !ok {
			// A retained layout must not pin an earlier version of the block.
			lay := ui.ShapeText(strings.Clone(ch.withBreak), font, width)
			rows := lay.Lines()
			if strings.HasSuffix(ch.withBreak, "\n") && len(rows) > 0 {
				rows = rows[:len(rows)-1]
			}
			part = codeSelectionPart{layout: lay, rows: rows}
			cache.parts[ch.withBreak] = part
		}
		ch.lay = part.layout
		bands := ch.selectionRects(lo, hi)
		// Sum actual row heights in the same order as a single layout.
		// Adding chunk heights instead drifts at fractional zoom levels.
		for _, row := range part.rows {
			for len(bands) > 0 && bands[0].Y == row.Rect.Y {
				r := bands[0]
				r.Y = y
				rects = append(rects, r)
				bands = bands[1:]
			}
			y += row.Rect.H
		}
	}
	cache.lo, cache.hi, cache.rects = lo, hi, rects
	return rects
}

func (st *codeVirtState) chunkSpans(ci int) []ui.Span {
	ch := &st.chunks[ci]
	if ch.spansReady {
		return ch.spans
	}
	ch.spansReady = true
	if ch.text == "" {
		return nil
	}
	toks := tokenizeCode(ch.text, st.canon)
	if len(toks) == 0 {
		ch.spans = []ui.Span{{Text: ch.text}}
		return ch.spans
	}
	r := []rune(ch.text)
	spans := make([]ui.Span, 0, len(toks)*2+1)
	cursor := 0
	for _, tk := range toks {
		if tk.Start > cursor {
			spans = append(spans, ui.Span{Text: string(r[cursor:tk.Start])})
		}
		spans = append(spans, ui.Span{Text: string(r[tk.Start:tk.End]), Color: st.colors.color(tk.Kind)})
		cursor = tk.End
	}
	if cursor < len(r) {
		spans = append(spans, ui.Span{Text: string(r[cursor:])})
	}
	ch.spans = spans
	return ch.spans
}

// A mounted chunk owns the layout shared by pointer hits, selection and find.
// Geometry survives eviction so revisiting a wrapped chunk keeps its position.
func (ch *codeVirtChunk) layout(width float32, font string, size float32) *ui.TextLayout {
	epoch := theme.FontEpoch()
	if ch.lay == nil || ch.layW != width || ch.layFont != font || ch.layFontSz != size || ch.layEpoch != epoch {
		ch.selRects = nil
		ch.lay = ui.ShapeText(ch.withBreak, ui.Font{Family: font, Size: size, Weight: theme.WeightRegular, LineHeight: 1.5}, width)
		ch.layW, ch.layFont, ch.layFontSz, ch.layEpoch = width, font, size, epoch
	}
	return ch.lay
}

// The toolbar and the painter use the same selection in chunk coordinates.
// Cache it alongside the layout. Scrolling changes only the window origin.
func (ch *codeVirtChunk) selectionRects(lo, hi int) []ui.Rect {
	lo = max(lo-ch.startRune, 0)
	hi = min(hi-ch.startRune, ch.endRune-ch.startRune+1)
	if ch.lay == nil || hi <= lo {
		return nil
	}
	if ch.selRects == nil || ch.selLo != lo || ch.selHi != hi {
		ch.selLo, ch.selHi = lo, hi
		ch.selRects = ch.lay.SelectionRects(ui.TextInputRange{Start: utf8RuneToUTF16(ch.withBreak, lo), End: utf8RuneToUTF16(ch.withBreak, hi)})
	}
	return ch.selRects
}

func (ch *codeVirtChunk) release() {
	ch.spans, ch.lay, ch.selRects = nil, nil, nil
	ch.spansReady, ch.painted = false, false
}

func (st *codeVirtState) trim() {
	for _, i := range st.mounted {
		st.chunks[i].release()
	}
	st.mounted = st.mounted[:0]
	st.active = false
}

func (st *codeVirtState) chunkHeight(ci int, lineH float32) float32 {
	ch := &st.chunks[ci]
	if ch.measuredH > 0 {
		return ch.measuredH
	}
	lines := max(ch.endLine-ch.startLine, 1)
	return float32(lines) * lineH
}

func (st *codeVirtState) chunkIndexForRune(runeOff int) int {
	if len(st.chunks) == 0 {
		return -1
	}
	idx := sort.Search(len(st.chunks), func(i int) bool {
		return st.chunks[i].endRune >= runeOff
	})
	if idx >= len(st.chunks) {
		return len(st.chunks) - 1
	}
	return idx
}

func (s *Session) codeVirtRuneOffsetY(id model.BlockID, code string, runeOff int, padTop float32) float32 {
	lineH := s.codeFontSize() * 1.5
	if st, ok := s.codeVirtCache[id]; ok && st.code == code && len(st.chunks) > 0 {
		ci := st.chunkIndexForRune(runeOff)
		var y float32
		for i := 0; i < ci; i++ {
			y += st.chunkHeight(i, lineH)
		}
		ch := &st.chunks[ci]
		// Count newlines inside this chunk up to runeOff.
		rem := max(runeOff-ch.startRune, 0)
		relLine := 0
		for _, r := range ch.text {
			if rem <= 0 {
				break
			}
			if r == '\n' {
				relLine++
			}
			rem--
		}
		return padTop + y + float32(relLine)*lineH
	}
	// Fast O(N) newline count up to runeOff without shaping the whole block.
	lines := 0
	rem := runeOff
	for i := 0; i < len(code) && rem > 0; {
		if code[i] < utf8.RuneSelf {
			if code[i] == '\n' {
				lines++
			}
			i++
			rem--
			continue
		}
		_, sz := utf8.DecodeRuneInString(code[i:])
		i += sz
		rem--
	}
	return padTop + float32(lines)*lineH
}

func (s *Session) renderVirtualizedReadOnlyCode(
	c *ui.Context,
	idx int,
	b *model.Block,
	canon string,
	dark bool,
	cdFont string,
	codeFG ui.Color,
	codeFontSz float32,
	codeMinLineH float32,
	codeSelMinH float32,
	padTop float32,
	peerBands []bui.RichBand,
) {
	id := b.ID
	pal := theme.Ocean()
	st := s.ensureCodeVirtState(id, b.Code, canon, dark)
	numChunks := len(st.chunks)
	if numChunks == 0 {
		return
	}

	lineH := codeFontSz * 1.5
	var relTop, relBot float32
	if s.embedded {
		_, winH := c.Size()
		if winH <= 0 {
			winH = s.viewportHeight
		}
		if winH <= 0 {
			winH = 900
		}
		overscan := max(winH*0.6, 400)
		var blockLocalY float32
		if s.virtIndexActive() {
			blockLocalY = s.virtIndex.flowTop + s.virtIndex.offsetY(idx) + padTop
		}
		cb := s.scrollRect
		if cb.W > 0 && cb.H > 0 {
			localTop := max(-cb.Y, 0)
			localBot := max(winH-cb.Y, 0)
			relTop = localTop - blockLocalY - overscan
			relBot = localBot - blockLocalY + overscan
		} else {
			relTop = -overscan
			relBot = winH + overscan
		}
	} else {
		viewH := s.scrollRect.H
		if viewH <= 0 {
			viewH = s.viewportHeight
		}
		if viewH <= 0 {
			viewH = 640
		}

		var blockDocY float32
		if dr, ok := s.blockDocRects[id]; ok && dr.H > 0 {
			blockDocY = dr.Y + padTop
		} else if s.virtIndexActive() {
			blockDocY = s.virtIndex.flowTop + s.virtIndex.offsetY(idx) - s.virtDebtAt(idx) + padTop
		}

		overscan := max(viewH*0.6, 400)
		relTop = s.bodyScroll.Y - blockDocY - overscan
		relBot = s.bodyScroll.Y + viewH - blockDocY + overscan
	}

	visStart := numChunks
	visEnd := -1
	var accY float32
	for ci := 0; ci < numChunks; ci++ {
		chH := st.chunkHeight(ci, lineH)
		if accY+chH >= relTop && visStart == numChunks {
			visStart = ci
		}
		if accY <= relBot {
			visEnd = ci
		}
		accY += chH
	}
	if visStart >= numChunks {
		visStart = numChunks - 1
	}
	if visEnd < 0 {
		visEnd = 0
	}
	if visEnd < visStart {
		visEnd = visStart
	}

	// At most three distant chunks are needed outside the visible range.
	jumpChunk, anchorChunk, headChunk := -1, -1, -1
	if s.jump.block == id && s.jump.startRune >= 0 {
		jumpChunk = st.chunkIndexForRune(s.jump.startRune)
	}
	selLo, selHi, _, selOk := s.blockSelectionSpanRange(idx)
	if selOk && selHi > selLo {
		anchorChunk = st.chunkIndexForRune(selLo)
		headChunk = st.chunkIndexForRune(selHi)
	}
	mount := func(i int) bool {
		return (i >= visStart && i <= visEnd) || i == jumpChunk || i == anchorChunk || i == headChunk
	}
	for _, i := range st.mounted {
		if !mount(i) {
			st.chunks[i].release()
		}
	}
	st.mounted = st.mounted[:0]
	st.active = true
	matches, firstMatchIdx := s.findMatchesForBlock(idx)

	wrap := ui.Column(c.Key("code-virt-col")).FillWidth().Cursor(ui.CursorText)
	s.recordBlockTextLayoutBounds(id, wrap)
	wrap.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		s.recordBlockTextWinRect(id, r)
	})
	wrap.Children(func() {
		ci := 0
		for ci < numChunks {
			if !mount(ci) {
				startGap := ci
				var gapH float32
				for ci < numChunks && !mount(ci) {
					gapH += st.chunkHeight(ci, lineH)
					ci++
				}
				if gapH > 0 {
					ui.Box(c.Key(fmt.Sprintf("code-virt-gap-%d", startGap))).FillWidth().Height(gapH)
				}
				continue
			}

			chunkIdx := ci
			ch := &st.chunks[chunkIdx]
			st.mounted = append(st.mounted, chunkIdx)
			spans := st.chunkSpans(chunkIdx)
			var el ui.Element
			if len(spans) == 0 {
				el = ui.Box(c.Key(fmt.Sprintf("code-virt-ch-%d", chunkIdx))).FillWidth().Height(codeMinLineH)
			} else {
				el = ui.RichText(c.Key(fmt.Sprintf("code-virt-ch-%d", chunkIdx)), spans...).PreserveSpaces().
					Font(cdFont).FontSize(codeFontSz).LineHeight(1.5).MinHeight(codeMinLineH).TextColor(codeFG).FillWidth()
			}

			// Highlight search matches and selections that overlap this chunk.
			hasChunkMatch := len(matches) > 0 && chunkHasOverlapMatch(matches, ch.startRune, ch.endRune)
			hasChunkSel := selOk && selHi > selLo && selHi > ch.startRune && selLo <= ch.endRune
			if hasChunkMatch || hasChunkSel || len(peerBands) > 0 {
				chText := ch.text
				chStartRune := ch.startRune
				chEndRune := ch.endRune
				selFill := pal.EditorSelectionBG()
				matchFill := pal.FindMatch
				activeFill := pal.FindActive
				activeRing := pal.FindRing
				curFind := s.findCurrent
				el.Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 0 || chText == "" {
						return
					}
					lay := st.chunks[chunkIdx].layout(r.W, cdFont, codeFontSz)
					if lay == nil {
						return
					}
					drawCollabCodeBands(p, r, lay, chText, chStartRune, peerBands)
					if hasChunkMatch {
						for mi, m := range matches {
							if m.EndRune <= chStartRune {
								continue
							}
							if m.StartRune >= chEndRune {
								break
							}
							lo := max(m.StartRune-chStartRune, 0)
							hi := min(m.EndRune-chStartRune, chEndRune-chStartRune)
							if hi <= lo {
								continue
							}
							u0 := utf8RuneToUTF16(chText, lo)
							u1 := utf8RuneToUTF16(chText, hi)
							isCur := firstMatchIdx+mi == curFind
							fill := matchFill
							if isCur {
								fill = activeFill
							}
							for _, sr := range lay.SelectionRects(ui.TextInputRange{Start: u0, End: u1}) {
								h := max(sr.H-1, codeSelMinH)
								rect := ui.Rect{
									X: r.X + sr.X - 1,
									Y: r.Y + sr.Y + (sr.H-h)*0.5,
									W: sr.W + 2,
									H: h,
								}
								p.Fill(rect, fill, theme.RadiusXS)
								if isCur {
									p.Stroke(rect, activeRing, theme.RadiusXS, 1)
								}
							}
						}
					}
					if hasChunkSel {
						for _, sr := range ch.selectionRects(selLo, selHi) {
							h := max(sr.H-1, codeSelMinH)
							p.Fill(ui.Rect{
								X: r.X + sr.X - 2,
								Y: r.Y + sr.Y + (sr.H-h)*0.5,
								W: sr.W + 4,
								H: h,
							}, selFill, theme.RadiusXS)
						}
					}
				})
			}

			el.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				if r.H > 0 {
					ch.measuredH = r.H
					ch.docY = s.winToDocRect(r).Y
					ch.painted = true
				}
			})
			ci++
		}
	})
}

func chunkHasOverlapMatch(matches []findMatch, startRune, endRune int) bool {
	i := sort.Search(len(matches), func(i int) bool {
		return matches[i].EndRune > startRune
	})
	return i < len(matches) && matches[i].StartRune < endRune
}
