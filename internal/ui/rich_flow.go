package ui

import (
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Long editable paragraphs have two layout clients: painting and the native
// input method. Keep their wrapped lines together, reusing the unchanged
// prefix after each edit. The document and all indices remain one block.
type richFlow struct {
	text        string
	spans       []ui.Span
	spanEnds    []int
	font        ui.Font
	width       float32
	epoch       uint64
	parts       []richFlowPart
	hanRows     []readRow
	recent      []flowSample
	longLines   bool
	noKern      bool
	whole       bool
	mixed       bool
	prefixUnits int
	rtlWords    bool
	ltrLead     bool
	hardBreaks  bool
	next        time.Time
	total       int
	end, units  int
	height      float32
}

type flowSample struct {
	spans []ui.Span
	lay   *ui.TextLayout
	han   *hanLine
}

type richFlowPart struct {
	end, units int // exclusive UTF-8 and UTF-16 ends
	skip       int // layout-only leading units, excluded from every document index
	runes      int
	bottom     float32
	lookEnd    int
	rows       []flowRow
	sample     []ui.Span // includes lookahead at the soft wrap
	lay        *ui.TextLayout
}

type flowRow struct {
	local, top, baseline, height float32
	start, end                   int
}

const (
	flowWindow        = 1536
	rtlEditWindow     = 2700
	flowContextSpaces = 512
	denseSpanCount    = 128
	coreTextLong      = 10240 // UTF-16 units, before Core Text changes spacing
)

func canFlow(text string, spans []ui.Span) bool {
	return len(text) >= 8192 && flowSpansMatch(text, spans)
}

func flowSpansMatch(text string, spans []ui.Span) bool {
	if len(spans) == 0 {
		return false
	}
	rest := text
	padded := false
	for _, sp := range spans {
		if sp.ObjectWidth != 0 || sp.PaddingStart != 0 || !strings.HasPrefix(rest, sp.Text) {
			return false
		}
		padded = padded || sp.PaddingX != 0
		rest = rest[len(sp.Text):]
	}
	if len(rest) > 0 {
		return false
	}
	if len(spans) > denseSpanCount && !strings.Contains(text, "\n") {
		// Many font changes make a soft wrap sensitive to punctuation,
		// unbroken tokens and punctuation spacing around a padded run.
		// Leave those layouts intact. Hard breaks isolate all scripts.
		word := 0
		for _, r := range text {
			switch {
			case r >= 0x4e00 && r <= 0x9fff, r == ' ':
				word = 0
			case padded:
				return false
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
				word++
				if word > 32 {
					return false
				}
			case runtime.GOOS == "darwin" && strings.ContainsRune("，。！？：；、", r):
				word = 0
			default:
				return false
			}
		}
	}
	// Rebreaking an overflowing padded row can change kerning throughout
	// its suffix on macOS. Keep native shaping for those combinations.
	if padded && runtime.GOOS == "darwin" && !strings.Contains(text, "\n") && ui.UTF16Len(text) > coreTextLong {
		for _, sp := range spans {
			if sp.PaddingX != 0 {
				if len(sp.Text) > 256 || (sp.Font != theme.DefaultCodeFontStack() && sp.Font != "Menlo, "+theme.DefaultCodeFontStack()) {
					return false
				}
				continue
			}
			for _, r := range sp.Text {
				if r != ' ' && (r < 0x4e00 || r > 0x9fff) {
					return false
				}
			}
		}
	}
	return true
}

// Core Text removes pair kerning on long runs. For simple text the same
// advances can be requested on short windows. Contextual scripts, emoji
// sequences, and punctuation with alternate spacing keep native shaping.
func flowScript(text string) (simple, whole bool) {
	simple = true
	emoji, punctuation, latin := false, false, false
	for _, r := range text {
		switch {
		case r >= 0x4e00 && r <= 0x9fff:
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			latin = true
		case r < 128 && strings.ContainsRune(" .:/-_?%#=+&", r):
		case runtime.GOOS == "darwin" && strings.ContainsRune("，。！？：；、", r):
			punctuation = true
		case r >= 0x1f300 && r <= 0x1faff && (r < 0x1f3fb || r > 0x1f3ff):
			emoji = true
		case r <= 0x036f, r >= 0x3000 && r <= 0x9fff, r >= 0xff01 && r <= 0xffef,
			r >= 0x2010 && r <= 0x2027, r >= 0x2030 && r <= 0x205e, r >= 0x2000 && r <= 0x200a:
			simple = false
		default:
			return false, true
		}
	}
	// Shorter mixed runs need the original paragraph opening to break
	// consistently. Unsupported styles keep their whole native layout.
	if simple {
		return true, punctuation && (emoji || latin)
	}
	return false, emoji
}

func (f *richFlow) slice(start, end int) []ui.Span {
	end = min(len(f.text), end)
	for end < len(f.text) && !utf8.RuneStart(f.text[end]) {
		end++
	}
	var spans []ui.Span
	source := f.spans
	if len(f.spanEnds) != 0 {
		lo := sort.Search(len(f.spanEnds), func(i int) bool { return f.spanEnds[i] > start })
		hi := sort.Search(len(f.spanEnds), func(i int) bool { return f.spanEnds[i] >= end })
		if lo > 0 {
			start -= f.spanEnds[lo-1]
			end -= f.spanEnds[lo-1]
		}
		source = source[lo:min(hi+1, len(source))]
		spans = make([]ui.Span, 0, len(source))
	}
	for _, sp := range source {
		n := len(sp.Text)
		if start < n && end > 0 {
			sp.Text = sp.Text[max(0, start):min(n, end)]
			spans = append(spans, sp)
		}
		start -= n
		end -= n
		if end <= 0 {
			break
		}
	}
	return spans
}

func rtlWordLetter(r rune) bool {
	return r >= 0x05d0 && r <= 0x05ea || r >= 0x0621 && r <= 0x063a || r >= 0x0641 && r <= 0x064a
}

// Keep combining marks, directional controls and punctuation that can
// reorder across word boundaries in a single native layout.
func simpleRTLWords(text string) bool {
	started := false
	for _, r := range text {
		switch {
		case rtlWordLetter(r):
			started = true
		case r == ' ', r >= 0x4e00 && r <= 0x9fff:
		default:
			return false
		}
	}
	return started
}

func (f *richFlow) sync(text string, spans []ui.Span, font ui.Font, width float32) {
	epoch := theme.FontEpoch()
	same := f.width == width && f.font == font && f.epoch == epoch
	if same && text == f.text && slices.Equal(spans, f.spans) {
		// The input may recycle the previous slice on the next frame.
		f.spans = spans
		return
	}
	if f.hanRows != nil {
		// Row breaks on this path are measured as a unit. A changed
		// character or run may require ordinary native shaping instead.
		clear(f.parts)
		f.parts, f.hanRows = f.parts[:0], nil
	}
	total := ui.UTF16Len(text)
	hard := strings.Contains(text, "\n")
	long := !hard && runtime.GOOS == "darwin" && total > coreTextLong
	var simple, whole bool
	if !hard {
		simple, whole = flowScript(text)
	}
	defaultFace := runtime.GOOS == "darwin" && font.Features == "" && (font.Family == theme.DefaultEditorFontStack() || font.Family == "")
	noKern := long && simple && defaultFace
	rtlWords := whole && defaultFace && len(spans) <= 2 && maxChipPadX(spans) == 0 && simpleRTLWords(text)
	if noKern || rtlWords {
		for _, sp := range spans {
			if sp.Features != "" || sp.Font != "" && sp.Font != font.Family {
				noKern, rtlWords = false, false
				break
			}
		}
	}
	// Long padded runs admitted by canFlow use fixed-width code and
	// unpunctuated Han outside the chip, with no contextual pair spacing.
	if long && maxChipPadX(spans) > 0 {
		long, noKern = false, false
	}
	mixed := whole && simple && total > 3072 && !long && defaultFace && len(spans) == 1 &&
		spans[0].Features == "" && (spans[0].Font == "" || spans[0].Font == font.Family) && maxChipPadX(spans) == 0
	whole = whole && !noKern && !rtlWords && !mixed
	long = long && !noKern
	ltrLead := false
	if rtlWords {
		first, _ := utf8.DecodeRuneInString(strings.TrimLeft(text, " "))
		ltrLead = !rtlWordLetter(first)
	}
	// On an edit the previous height is still available. For mixed runs
	// that cannot be restarted mid-paragraph, shape just the beginning
	// with its original context.
	prefix := 0
	if same && f.end > 0 && f.text != text && whole && simple && !long && defaultFace &&
		total > 3072 && len(spans) <= 2 && maxChipPadX(spans) == 0 {
		prefix = 2048
	}
	if !same || f.mixed != mixed || f.whole != whole || f.longLines != long || f.hardBreaks != hard ||
		f.noKern != noKern || f.rtlWords != rtlWords || f.ltrLead != ltrLead {
		*f = richFlow{
			width: width, font: font, epoch: epoch, longLines: long, whole: whole, mixed: mixed,
			hardBreaks: hard, noKern: noKern, rtlWords: rtlWords, ltrLead: ltrLead,
		}
	}
	f.next = time.Time{}
	f.prefixUnits = prefix
	oldLen := len(f.text)
	// Compare complete unchanged spans once. Only the window crossing
	// the edit needs a partial comparison, even for thousands of runs.
	unchanged := 0
	f.spanEnds = f.spanEnds[:0]
	if len(spans) > denseSpanCount {
		f.spanEnds = slices.Grow(f.spanEnds, len(spans))
		end := 0
		for i := range spans {
			same = same && i < len(f.spans) && spans[i] == f.spans[i]
			end += len(spans[i].Text)
			if same {
				unchanged = end
			}
			f.spanEnds = append(f.spanEnds, end)
		}
	}
	f.text, f.spans, f.total = text, spans, total
	f.end, f.units, f.height = 0, 0, 0
	keep := 0
	for _, part := range f.parts {
		if whole || part.end >= oldLen || part.end >= len(text) || part.lookEnd > len(text) ||
			(long && !rtlWords && total-part.units <= coreTextLong) ||
			(part.lookEnd > unchanged && !slices.Equal(f.slice(f.end, part.lookEnd), part.sample)) {
			break
		}
		f.end, f.units, f.height = part.end, part.units, part.bottom
		keep++
	}
	clear(f.parts[keep:])
	f.parts = f.parts[:keep]
}

func (f *richFlow) windowShape() ui.TextShape {
	shape := ui.TextShape{Width: f.width}
	if f.ltrLead && f.longLines && f.end > 0 {
		// Every continuation starts on an RTL word. Its end edge is left.
		shape.Align = ui.End
	}
	return shape
}

// A keystroke can shift an entire paragraph by a line. Reuse exact
// samples even after their old row positions have been discarded. A
// different font, wrap width or shaping mode resets the whole flow.
func (f *richFlow) recentSample(spans []ui.Span, han bool) (flowSample, bool) {
	for i, hit := range f.recent {
		if (hit.han != nil) == han && slices.Equal(hit.spans, spans) {
			copy(f.recent[1:], f.recent[:i])
			f.recent[0] = hit
			return hit, true
		}
	}
	return flowSample{}, false
}

func (f *richFlow) remember(sample flowSample) {
	if len(f.recent) < 16 {
		f.recent = append(f.recent, flowSample{})
	}
	copy(f.recent[1:], f.recent)
	f.recent[0] = sample
}

func (f *richFlow) shapeWindow(start, end int) ([]ui.Span, *ui.TextLayout) {
	spans := f.slice(start, end)
	cache := !f.longLines && !f.whole && end < len(f.text) && end-start <= 8192 && len(spans) <= 512
	if cache {
		if hit, ok := f.recentSample(spans, false); ok {
			return hit.spans, hit.lay
		}
	}
	// A retained slice must not keep an entire older paragraph alive.
	if start > 0 || end < len(f.text) {
		for i := range spans {
			spans[i].Text = strings.Clone(spans[i].Text)
		}
	}
	font := f.font
	if f.noKern {
		font.Features = "kern=0"
	}
	display := spans
	if f.ltrLead && !f.longLines && start > 0 {
		// Alignment alone does not preserve short paragraphs' bidi
		// order. Repeat the first strong character on a clipped row.
		first, _ := utf8.DecodeRuneInString(strings.TrimLeft(f.text, " "))
		display = slices.Clone(spans)
		display[0].Text = string(first) + strings.Repeat(" ", flowContextSpaces) + display[0].Text
	}
	lay := ui.ShapeRichTextWith(display, font, f.windowShape())
	if cache {
		f.remember(flowSample{spans: spans, lay: lay})
	}
	return spans, lay
}

// Core Text changes both joining and bidi order on long paragraphs. A
// shorter sample can request the same behavior using neutral whitespace
// outside the displayed rows. The sample used for comparison and every
// editor operation still refer to the original text. At the paragraph
// end the last caret needs a real end, so put the spaces on a separate
// first line and drop it. Reject the sample if it did not wrap there.
func (f *richFlow) shapeLongWords(end, units int) ([]ui.Span, *ui.TextLayout, []ui.TextLine, int) {
	sample := f.slice(f.end, end)
	for i := range sample {
		sample[i].Text = strings.Clone(sample[i].Text)
	}
	spans := slices.Clone(sample)
	pad := strings.Repeat(" ", coreTextLong+1-units)
	if end < len(f.text) {
		spans[len(spans)-1].Text += pad
		lay := ui.ShapeRichTextWith(spans, f.font, f.windowShape())
		lines := lay.Lines()
		for len(lines) > 0 && lines[len(lines)-1].Start >= units {
			lines = lines[:len(lines)-1]
		}
		return sample, lay, lines, 0
	}
	spans[0].Text = pad + spans[0].Text
	lay := ui.ShapeRichTextWith(spans, f.font, f.windowShape())
	return sample, lay, lay.Lines(), len(pad)
}

// Core Text takes the first wrapped line into account when fitting CJK
// punctuation next to Latin runs and emoji. Repeat the paragraph opening
// and the two preceding rows outside the painted range. Use this window
// only when the native layout reproduces the wrap and the last row width.
func (f *richFlow) shapeMixed(end int) ([]ui.Span, *ui.TextLayout, []ui.TextLine, int) {
	first, prev := &f.parts[0], &f.parts[len(f.parts)-1]
	if len(first.rows) < 3 || len(prev.rows) < 2 {
		return nil, nil, nil, 0
	}
	head := first.rows[2].start
	from := prev.rows[len(prev.rows)-2].start
	skip := head + flowContextSpaces + f.units - from
	if skip+flowWindow >= coreTextLong {
		return nil, nil, nil, 0
	}
	opening := f.text[:ui.UTF16ByteOffset(f.text, head)]
	lead := f.text[ui.UTF16ByteOffset(f.text, from):f.end]
	sp := f.spans[0]
	sp.Text = opening + strings.Repeat(" ", flowContextSpaces) + lead + f.text[f.end:end]
	lay := ui.ShapeRichTextWith([]ui.Span{sp}, f.font, f.windowShape())
	lines := lay.Lines()
	k := sort.Search(len(lines), func(i int) bool { return lines[i].Start >= skip })
	row := prev.rows[len(prev.rows)-1]
	if k < 1 || k == len(lines) || lines[k].Start != skip ||
		lines[k-1].Start != skip-(f.units-row.start) || lines[k-1].Rect.H != row.height {
		return nil, nil, nil, 0
	}
	last := prev.units - prev.rows[0].start + prev.skip
	old := prev.lay.CaretAt(ui.TextCaretPosition{Index: last, Affinity: ui.TextUpstream})
	newEdge := lay.CaretAt(ui.TextCaretPosition{Index: skip, Affinity: ui.TextUpstream})
	if old.X != newEdge.X {
		return nil, nil, nil, 0
	}
	sp.Text = strings.Clone(f.text[f.end:end])
	// Leave the verified row for dropContextRow, as in the RTL path.
	return []ui.Span{sp}, lay, lines[k-1:], skip
}

func dropContextRow(lines []ui.TextLine, skip int) []ui.TextLine {
	if len(lines) < 2 || lines[1].Start != skip {
		return nil
	}
	lines = lines[1:]
	for i := range lines {
		lines[i].Start -= skip
		lines[i].End -= skip
	}
	return lines
}

func (f *richFlow) finishWhole() {
	clear(f.parts)
	f.parts = f.parts[:0]
	f.end, f.units, f.height, f.prefixUnits = 0, 0, 0, 0
	lay := ui.ShapeRichTextWith(f.spans, f.font, f.windowShape())
	f.addPart(len(f.text), len(f.text), f.total, f.spans, lay, lay.Lines())
}

func (f *richFlow) extend() { f.extendTo(-1) }

func (f *richFlow) extendTo(pos int) {
	if f.end == 0 && len(f.spanEnds) > 0 && f.indexHanRows() {
		return
	}
	if f.hardBreaks {
		f.extendLines()
		return
	}
	if f.whole && f.end > 0 {
		// A request beyond the preview needs the original paragraph
		// context. Replace it with one full layout, never join the two.
		f.finishWhole()
		return
	}
	// Core Text changes spacing for paragraphs longer than 10,240
	// UTF-16 units. Shape a window on the same side of that boundary,
	// including the last one, without altering the font or the text.
	remaining := f.total - f.units
	window := min(flowWindow, remaining)
	if f.mixed {
		// Include a screenful in the first sample and keep the final
		// window small for typing at the end of a paragraph.
		if f.end == 0 {
			window = min(2048, remaining)
		} else if remaining > 760 {
			window = min(window, remaining-360)
		}
	}
	if len(f.spanEnds) > 0 {
		// Dense text costs more per line. Retain a few rows plus the
		// lookahead, making the window wider for wider editors.
		window = min(window, max(240, int(5*f.width/max(1, f.font.Size))))
		if f.total <= 4*len(f.spans) {
			window = min(window, max(106, int(3*f.width/max(1, f.font.Size))))
		}
	}
	limit := remaining
	if f.whole {
		window = remaining
		if f.prefixUnits > 0 {
			window = min(window, f.prefixUnits)
			f.prefixUnits = 0
		}
	} else if f.longLines {
		window = min(coreTextLong+1024, remaining)
		if f.rtlWords {
			// Keep larger layouts for distant rows. Spend a small window
			// only near the active caret or on a short final fragment.
			if remaining <= coreTextLong || pos >= 0 && pos >= f.units-rtlEditWindow && pos <= f.units+window {
				window = min(remaining, rtlEditWindow)
			}
		} else if remaining > coreTextLong+512 {
			limit = remaining - coreTextLong - 1
		} else {
			window = remaining
		}
	}
	end := len(f.text)
	if window < remaining {
		end = f.end + ui.UTF16ByteOffset(f.text[f.end:], window)
	}
	var sample []ui.Span
	var lay *ui.TextLayout
	var lines []ui.TextLine
	skip := 0
	if f.mixed && f.end > 0 {
		sample, lay, lines, skip = f.shapeMixed(end)
	} else if f.longLines && f.rtlWords && window <= coreTextLong {
		sample, lay, lines, skip = f.shapeLongWords(end, window)
	} else {
		sample, lay = f.shapeWindow(f.end, end)
		lines = lay.Lines()
		if f.ltrLead && !f.longLines && f.end > 0 {
			skip = flowContextSpaces + 1
		}
	}
	if skip > 0 {
		lines = dropContextRow(lines, skip)
	}
	if len(lines) == 0 {
		f.finishWhole()
		return
	}
	// Narrow glyphs may fit in fewer than the required three rows.
	for len(f.spanEnds) > 0 && window < remaining && len(lines) < 3 {
		window = min(remaining, window*2)
		end = len(f.text)
		if window < remaining {
			end = f.end + ui.UTF16ByteOffset(f.text[f.end:], window)
		}
		sample, lay = f.shapeWindow(f.end, end)
		lines = lay.Lines()
	}
	units := remaining
	lookEnd := end
	if end < len(f.text) || limit < remaining {
		// End only at a native soft wrap. Keep two rows of lookahead so the
		// arbitrary sample boundary cannot change the last painted row.
		k := min(len(lines)-2, sort.Search(len(lines), func(i int) bool { return lines[i].Start > limit })-1)
		if f.rtlWords {
			// Preserve joining forms and the first strong character of
			// the next window. Fall back for long, unbroken words.
			for stop := max(0, k-4); k > 0; k-- {
				if k == stop {
					k = 0
					break
				}
				at := f.end + ui.UTF16ByteOffset(f.text[f.end:], lines[k].Start)
				r, _ := utf8.DecodeRuneInString(f.text[at:])
				if at > f.end && f.text[at-1] == ' ' && rtlWordLetter(r) {
					break
				}
			}
			if f.ltrLead && f.longLines && k > 0 {
				// Only continue when the native run at this boundary starts
				// on the left. A reordered run needs its full bidi context.
				start := ui.TextCaretPosition{Index: lines[k].Start, Affinity: ui.TextDownstream}
				if lay.CaretAt(start).X != 0 {
					k = 0
				}
			}
		}
		if f.mixed && k < 3 {
			f.finishWhole()
			return
		}
		if k > 0 {
			units = lines[k].Start
			end = f.end + ui.UTF16ByteOffset(f.text[f.end:], units)
			if k+2 < len(lines) {
				lookEnd = f.end + ui.UTF16ByteOffset(f.text[f.end:], lines[k+2].Start)
			}
			lines = lines[:k]
		} else if skip > 0 || f.longLines && remaining <= coreTextLong {
			f.finishWhole()
			return
		} else {
			end, lookEnd = len(f.text), len(f.text)
			lay = ui.ShapeRichTextWith(f.slice(f.end, end), f.font, f.windowShape())
			lines = lay.Lines()
		}
	}
	if limit < remaining {
		sample = f.slice(f.end, lookEnd)
		for i := range sample {
			sample[i].Text = strings.Clone(sample[i].Text)
		}
	}
	f.addPart(end, lookEnd, units, sample, lay, lines)
	f.parts[len(f.parts)-1].skip = skip
}

// A newline ends shaping context for all scripts. Group complete lines so
// even emoji and bidirectional text can reuse the prefix after an edit.
func (f *richFlow) extendLines() {
	end := len(f.text)
	if start := f.end + flowWindow; start < end {
		if n := strings.IndexByte(f.text[start:], '\n'); n >= 0 {
			end = start + n + 1
		}
	}
	sample, lay := f.shapeWindow(f.end, end)
	lines := lay.Lines()
	units := ui.UTF16Len(f.text[f.end:end])
	// The next part owns the row after a hard break. A final newline at
	// the end of the block still needs the empty row for its caret.
	if end < len(f.text) && len(lines) > 1 && lines[len(lines)-1].Start == units {
		lines = lines[:len(lines)-1]
	}
	f.addPart(end, end, units, sample, lay, lines)
}

func (f *richFlow) addPart(end, lookEnd, units int, sample []ui.Span, lay *ui.TextLayout, lines []ui.TextLine) {
	runes := utf8.RuneCountInString(f.text[f.end:end])
	if n := len(f.parts); n > 0 {
		runes += f.parts[n-1].runes
	}
	f.units += units
	f.end = end
	// Accumulate in exactly the same order as the native full layout.
	rows := make([]flowRow, len(lines))
	for i, ln := range lines {
		rows[i] = flowRow{local: ln.Rect.Y, top: f.height, height: ln.Rect.H, baseline: f.height + (ln.Baseline - ln.Rect.Y), start: f.units - units + ln.Start, end: f.units - units + ln.End}
		f.height += ln.Rect.H
	}
	f.parts = append(f.parts, richFlowPart{end: end, units: f.units, runes: runes, bottom: f.height, lay: lay, sample: sample, lookEnd: lookEnd, rows: rows})
}

// Choose the part containing the visual edge at pos. For logical
// deletion the caller chooses the side of the boundary to be deleted.
func (f *richFlow) partAt(pos int, previous bool) (*richFlowPart, int) {
	if pos >= f.prefixUnits {
		f.prefixUnits = 0
	}
	for f.units <= pos && f.end < len(f.text) {
		f.extendTo(pos)
	}
	i := sort.Search(len(f.parts), func(i int) bool { return f.parts[i].units > pos || previous && f.parts[i].units == pos })
	i = min(i, len(f.parts)-1)
	if previous && !f.hardBreaks && i > 0 && pos == f.parts[i-1].units+1 {
		// Native upstream lookups inside a surrogate pair snap to its
		// start. At a soft wrap that edge belongs to the preceding row.
		if r, _ := utf8.DecodeRuneInString(f.text[f.parts[i-1].end:]); r > 0xffff {
			i--
		}
	}
	base := 0
	if i > 0 {
		base = f.parts[i-1].units
	}
	return f.measuredPart(i), base
}

func (f *richFlow) caret(pos int, aff ui.TextAffinity) ui.Rect {
	p, base := f.partAt(pos, !f.hardBreaks && aff == ui.TextUpstream)
	r := p.lay.CaretAt(ui.TextCaretPosition{Index: pos - base + p.skip, Affinity: aff})
	k := sort.Search(len(p.rows), func(i int) bool { return p.rows[i].local >= r.Y })
	if k < len(p.rows) {
		r.Y = p.rows[k].top
	} else {
		r.Y = p.bottom
	}
	return r
}

func (f *richFlow) lineEdges(pos int, upstream bool) (int, int) {
	p, _ := f.partAt(pos, !f.hardBreaks && upstream)
	i := sort.Search(len(p.rows), func(i int) bool { return p.rows[i].start > pos }) - 1
	if upstream && i > 0 && p.rows[i].start == pos && p.rows[i-1].end == pos {
		i--
	}
	row := p.rows[max(0, i)]
	return row.start, row.end
}

func (f *richFlow) adjacentRow(cr ui.Rect, dir int) (float32, bool) {
	y := cr.Y - 0.5
	if dir > 0 {
		y = cr.Y + cr.H + 0.5
	}
	for f.height <= y && f.end < len(f.text) {
		f.extend()
	}
	return y, y >= 0 && y < f.height
}

func (f *richFlow) paint(p *ui.Painter, r ui.Rect, fg ui.Color) {
	if len(f.hanRows) > 0 {
		q := ParagraphLayout{flow: *f, rows: f.hanRows}
		q.paint(p, r, fg)
		f.recent = q.flow.recent
		return
	}
	visible := p.Visible()
	y := r.Y
	for _, part := range f.parts {
		if y >= visible.Y+visible.H {
			break
		}
		bottom := r.Y + part.bottom
		if bottom > visible.Y {
			// Anchor the visible rows at their accumulated absolute top.
			k := sort.Search(len(part.rows), func(i int) bool { return r.Y+part.rows[i].top >= visible.Y })
			row := part.rows[min(k, len(part.rows)-1)]
			origin := r.Y + row.top - row.local
			p.Clip(ui.Rect{X: visible.X, Y: y, W: visible.W, H: bottom - y}, 0, func() {
				p.TextLayout(part.lay, r.X, origin, fg)
			})
		}
		y = bottom
	}
}

// ParagraphLayout retains the wrapped rows for painting and hit testing.
// A long unbroken token is particularly expensive for Core Text to
// rewrap. Dense Han paragraphs have a different cost: attaching a font
// to every run. In the default body font those ideographs keep the same
// advance when bold, so measure the rows once and style visible rows only.
type ParagraphLayout struct {
	flow    richFlow
	rows    []readRow
	hovered RichLinkRange
}

type readRow struct {
	start, end            int // byte offsets
	top, height, baseline float32
	lay                   *ui.TextLayout
	geometry              *ui.TextLayout
	han                   *hanLine
	underlined            *ui.TextLayout
	linkStart             int
}

func canReadInParts(text string, spans []ui.Span, font ui.Font) bool {
	if runtime.GOOS != "darwin" || font.Family != theme.DefaultEditorFontStack() || font.Weight != theme.WeightRegular ||
		font.Features != "" || font.Italic || font.Lang != "" || (len(text) < 8192 && len(spans) <= denseSpanCount) || !flowSpansMatch(text, spans) {
		return false
	}
	if len(spans) <= denseSpanCount {
		ascii := true
		for _, r := range text {
			if r <= ' ' || r >= 127 {
				ascii = false
				break
			}
		}
		if ascii {
			simple, _ := flowScript(text)
			return simple
		}
		if len(spans) != 1 || strings.Trim(text, " ") == "" {
			return false
		}
	}
	for _, r := range text {
		if r == ' ' && len(spans) == 1 {
			continue
		}
		if r < 0x4e00 || r > 0x9fff {
			return false
		}
	}
	for _, sp := range spans {
		if sp.Font != "" || sp.Features != "" || sp.Lang != "" || sp.LetterSpacing != 0 || sp.Size != 0 || sp.BaselineShift != 0 || sp.PaddingX != 0 ||
			sp.PaddingY != 0 || sp.Italic || sp.Weight != 0 && sp.Weight != 600 {
			return false
		}
	}
	return true
}

// Bare Han ideographs in the default body font normally fill identical
// cells. Ask Core Text for the wrap point and check the advances of every
// distinct character, including fallback fonts, before repeating a row.
// Any variation or a space keeps the native line-breaking path.
func uniformHanRows(text string, font ui.Font, width float32) ([]readRow, float32) {
	const extra = 256
	var seen [(0xa000 - 0x4e00) / 64]uint64
	var sample strings.Builder
	for _, r := range text {
		if r < 0x4e00 || r >= 0xa000 {
			return nil, 0
		}
		index := r - 0x4e00
		bit := uint64(1) << (index & 63)
		if seen[index>>6]&bit == 0 {
			seen[index>>6] |= bit
			sample.WriteRune(r)
		}
	}
	// Keep every distinct glyph on a complete line.
	if sample.Len()+3*extra >= len(text) {
		return nil, 0
	}
	sample.WriteString(text[:3*extra])
	shape := ui.ShapeText(sample.String(), font, width)
	lines := shape.Lines()
	if len(lines) < 3 {
		return nil, 0
	}
	head := lines[0]
	size := head.End
	if size <= 0 || size > extra || head.Rect.H <= 0 {
		return nil, 0
	}
	advance := head.Rect.W / float32(size)
	for _, row := range lines[:len(lines)-1] {
		if row.End-row.Start != size || row.Rect.W != head.Rect.W || row.Rect.H != head.Rect.H {
			return nil, 0
		}
		for j := row.Start + 1; j < row.End; j++ {
			delta := shape.Caret(j).X - float32(j-row.Start)*advance
			if delta > 0.01 || delta < -0.01 {
				return nil, 0
			}
		}
	}
	step := 3 * size
	rows := make([]readRow, (len(text)+step-1)/step)
	var h float32
	for i := range rows {
		rows[i] = readRow{start: i * step, end: min(len(text), (i+1)*step), top: h, height: head.Rect.H, baseline: head.Baseline}
		h += head.Rect.H
	}
	return rows, h
}

// Pure Han runs with only color and weight changes can share the same
// verified line breaks as the reading surface. Index them up front so
// focusing even the last row needs no layout of the preceding glyphs.
func (f *richFlow) indexHanRows() bool {
	if runtime.GOOS != "darwin" || f.font.Family != theme.DefaultEditorFontStack() || f.font.Weight != theme.WeightRegular ||
		f.font.Features != "" || f.font.Italic || f.font.Lang != "" || f.hardBreaks {
		return false
	}
	for i := range f.spans {
		sp := &f.spans[i]
		if sp.Weight != 0 && sp.Weight != 600 || *sp != (ui.Span{Text: sp.Text, Weight: sp.Weight, Color: sp.Color}) {
			return false
		}
	}
	rows, h := uniformHanRows(f.text, f.font, f.width)
	if len(rows) == 0 {
		return false
	}
	f.useHanRows(rows, h)
	return true
}

func (f *richFlow) useHanRows(rows []readRow, h float32) {
	f.hanRows = rows
	f.end, f.units, f.height = len(f.text), f.total, h
	const perPart = 5
	f.parts = slices.Grow(f.parts, (len(rows)+perPart-1)/perPart)
	lines := make([]flowRow, len(rows))
	for i := 0; i < len(rows); i += perPart {
		j := min(len(rows), i+perPart)
		var y float32
		for k := i; k < j; k++ {
			r := &rows[k]
			lines[k] = flowRow{local: y, top: r.top, baseline: r.top + r.baseline, height: r.height, start: r.start / 3, end: r.end / 3}
			y += r.height
		}
		last := &rows[j-1]
		// Include one following line for visual caret movement at a wrap.
		f.parts = append(f.parts, richFlowPart{end: last.end, units: last.end / 3, runes: last.end / 3,
			bottom: last.top + last.height, lookEnd: rows[min(j, len(rows)-1)].end, rows: lines[i:j]})
	}
}

func (f *richFlow) measuredPart(i int) *richFlowPart {
	p := &f.parts[i]
	if p.lay == nil {
		p.lay = ui.ShapeText(f.text[p.rows[0].start*3:p.lookEnd], f.font, f.width)
	}
	return p
}

// RichTextGeometry is for hit testing, selection and navigation only.
// Keep metrics consistent with the styled rows drawn by ReadParagraph.
func RichTextGeometry(text string, spans []ui.Span, font ui.Font, width float32) *ui.TextLayout {
	if len(spans) > denseSpanCount && canReadInParts(text, spans, font) {
		return ui.ShapeText(text, font, width)
	}
	return ui.ShapeRichText(spans, font, width)
}

func (q *ParagraphLayout) layout(text string, spans []ui.Span, font ui.Font, width float32) {
	*q = ParagraphLayout{}
	f := &q.flow
	f.sync(text, spans, font, width)
	if len(spans) > denseSpanCount || (len(spans) == 1 && len(text) > 0 && text[0] >= 0x80) {
		q.rows, f.height = uniformHanRows(text, font, width)
		if len(q.rows) > 0 {
			return
		}
	}
	if len(spans) <= denseSpanCount {
		for f.end < len(text) {
			f.extend()
		}
		return
	}
	lay := ui.ShapeText(text, font, width)
	_, f.height = lay.Size()
	lines := lay.Lines()
	q.rows = make([]readRow, len(lines))
	for i, line := range lines {
		// Each admitted ideograph has one UTF-16 unit and three UTF-8 bytes.
		q.rows[i] = readRow{start: line.Start * 3, end: line.End * 3, top: line.Rect.Y, height: line.Rect.H}
	}
}

type hanColorRun struct {
	end   int
	color ui.Color
}

type hanLine struct {
	glyphs []ui.Glyph
	colors []hanColorRun
}

// A dense row may switch font dozens of times. Shape the same full
// row once per weight and use the native glyphs only when their
// clusters and advances agree. Other decoration stays in rich text.
func (f *richFlow) shapeHanLine(row *readRow) *hanLine {
	if row.baseline <= 0 || len(f.spanEnds) == 0 {
		return nil
	}
	spans := f.slice(row.start, row.end)
	if len(spans) < 5 {
		return nil
	}
	if hit, ok := f.recentSample(spans, true); ok {
		return hit.han
	}
	for i := range spans {
		sp := &spans[i]
		if *sp != (ui.Span{Text: sp.Text, Weight: sp.Weight, Color: sp.Color}) {
			return nil
		}
	}
	text := f.text[row.start:row.end]
	font := f.font
	if f.noKern {
		font.Features = "kern=0"
	}
	glyphs := ui.Shape(text, font)
	if len(glyphs) != len(text)/3 {
		return nil
	}
	var bold []ui.Glyph
	colors := make([]hanColorRun, 0, len(spans))
	start := 0
	for i := range spans {
		sp := &spans[i]
		end := start + len(sp.Text)/3
		if sp.Weight == 600 && bold == nil {
			font.Weight = 600
			bold = ui.Shape(text, font)
			if len(bold) != len(glyphs) {
				return nil
			}
		}
		for j := start; j < end; j++ {
			g := glyphs[j]
			if g.Cluster != j || g.Runes != 1 || g.RTL {
				return nil
			}
			if sp.Weight == 600 {
				b := bold[j]
				if b.Cluster != j || b.Runes != 1 || b.RTL || b.X != g.X || b.Advance != g.Advance {
					return nil
				}
				glyphs[j] = b
			}
		}
		if n := len(colors); n > 0 && colors[n-1].color == sp.Color {
			colors[n-1].end = end
		} else {
			colors = append(colors, hanColorRun{end: end, color: sp.Color})
		}
		start = end
	}
	line := &hanLine{glyphs: glyphs, colors: colors}
	for i := range spans {
		spans[i].Text = strings.Clone(spans[i].Text)
	}
	f.remember(flowSample{spans: spans, han: line})
	return line
}

func (line *hanLine) paint(p *ui.Painter, x, baseline float32, color ui.Color) {
	start := 0
	for _, run := range line.colors {
		fg := run.color
		if fg.A == 0 {
			fg = color
		}
		p.Glyphs(line.glyphs[start:run.end], x, baseline, fg)
		start = run.end
	}
}

// ReadLinkHover uses the editor's pointer so the text element doesn't
// intercept canvas selections. Link offsets are sorted, in runes.
type ReadLinkHover struct {
	At     ui.Point
	Links  []RichLinkRange
	Attach func(ui.Element)
}

// The rows in this path contain only Han ideographs. A rune here is
// exactly one UTF-16 unit and three bytes. Share each row's native hit
// geometry between hover, selection, annotations and find highlights.
func (q *ParagraphLayout) rowLayout(row *readRow) *ui.TextLayout {
	if row.geometry == nil {
		row.geometry = ui.ShapeText(q.flow.text[row.start:row.end], q.flow.font, q.flow.width)
	}
	return row.geometry
}

// Matches guards reuse across resize, zoom, text changes and font reloads.
func (q *ParagraphLayout) Matches(text string, font ui.Font, width float32) bool {
	return q.flow.width == width && q.flow.font == font && q.flow.epoch == theme.FontEpoch() && q.flow.text == text
}

// OffsetAt returns the rune index closest to a paragraph-local point.
func (q *ParagraphLayout) OffsetAt(pt ui.Point) int {
	if len(q.rows) == 0 {
		return utf16ToRuneOff(q.flow.text, q.flow.positionAt(pt).Index)
	}
	i := sort.Search(len(q.rows), func(i int) bool { return q.rows[i].top+q.rows[i].height > pt.Y })
	row := &q.rows[min(i, len(q.rows)-1)]
	pt.Y -= row.top
	return row.start/3 + q.rowLayout(row).PositionAt(pt).Index
}

// LinkAt uses the same explicit links and local coordinates as hover.
func (q *ParagraphLayout) LinkAt(pt ui.Point, links []RichLinkRange) (string, bool) {
	if len(q.rows) == 0 || pt.X >= q.flow.width {
		return "", false
	}
	link, _ := q.linkAt(&ReadLinkHover{At: pt, Links: links})
	return link.URL, true
}

// SelectionRects returns local rectangles for the requested vertical strip.
func (q *ParagraphLayout) SelectionRects(start, end int, top, bottom float32) []ui.Rect {
	if len(q.rows) == 0 {
		return q.flow.visibleRange(start, end, top, bottom)
	}
	return q.visibleRange(start, end, top, bottom)
}

func (q *ParagraphLayout) visibleRange(start, end int, top, bottom float32) []ui.Rect {
	var out []ui.Rect
	first := sort.Search(len(q.rows), func(i int) bool {
		row := &q.rows[i]
		return row.end/3 > start && row.top+row.height >= top
	})
	for i := first; i < len(q.rows); i++ {
		row := &q.rows[i]
		lo, hi := row.start/3, row.end/3
		if lo >= end || row.top > bottom {
			break
		}
		span := ui.TextInputRange{Start: max(lo, start) - lo, End: min(hi, end) - lo}
		for _, r := range q.rowLayout(row).SelectionRects(span) {
			r.Y += row.top
			out = append(out, r)
		}
	}
	return out
}

func (q *ParagraphLayout) linkAt(h *ReadLinkHover) (RichLinkRange, ui.Rect) {
	pos := h.At
	k := sort.Search(len(q.rows), func(i int) bool { return q.rows[i].top+q.rows[i].height > pos.Y })
	if k == len(q.rows) || pos.Y < 0 || pos.X < 0 || pos.X >= q.flow.width {
		return RichLinkRange{}, ui.Rect{}
	}
	row := &q.rows[k]
	lo, hi := row.start/3, row.end/3
	first := sort.Search(len(h.Links), func(i int) bool { return h.Links[i].End > lo })
	for i := first; i < len(h.Links) && h.Links[i].Start < hi; i++ {
		link := h.Links[i]
		span := ui.TextInputRange{Start: max(lo, link.Start) - lo, End: min(hi, link.End) - lo}
		for _, r := range q.rowLayout(row).SelectionRects(span) {
			r.Y += row.top
			if r.Contains(pos.X, pos.Y) {
				return link, r
			}
		}
	}
	return RichLinkRange{}, ui.Rect{}
}

func (q *ParagraphLayout) underline(row *readRow) *ui.TextLayout {
	link := q.hovered
	if link.End == 0 || link.End <= row.start/3 || link.Start >= row.end/3 {
		return nil
	}
	if row.underlined != nil && row.linkStart == link.Start {
		return row.underlined
	}
	spans := q.flow.slice(row.start, row.end)
	at := row.start / 3
	for i := range spans {
		end := at + len(spans[i].Text)/3
		if at < link.End && end > link.Start {
			spans[i].Underline = true
		}
		at = end
	}
	row.underlined = ui.ShapeRichTextWith(spans, q.flow.font, q.flow.windowShape())
	row.linkStart = link.Start
	return row.underlined
}

func (q *ParagraphLayout) paint(p *ui.Painter, r ui.Rect, color ui.Color) {
	f := &q.flow
	if len(q.rows) == 0 {
		f.paint(p, r, color)
		return
	}
	vis := p.Visible()
	first := sort.Search(len(q.rows), func(i int) bool {
		return r.Y+q.rows[i].top+q.rows[i].height >= vis.Y
	})
	for i := first; i < len(q.rows); i++ {
		row := &q.rows[i]
		if r.Y+row.top >= vis.Y+vis.H {
			break
		}
		if lay := q.underline(row); lay != nil {
			p.TextLayout(lay, r.X, r.Y+row.top, color)
			continue
		}
		if row.lay == nil && row.han == nil {
			row.han = f.shapeHanLine(row)
			if row.han == nil {
				_, row.lay = f.shapeWindow(row.start, row.end)
			}
		}
		if row.han != nil {
			row.han.paint(p, r.X, r.Y+row.top+row.baseline, color)
		} else {
			p.TextLayout(row.lay, r.X, r.Y+row.top, color)
		}
	}
}

// ReadParagraph takes immutable display runs and mounts a tooltip anchor
// only for the link under the pointer. The editor still owns clicks.
func ReadParagraph(c *ui.Context, owner ui.Element, text string, spans []ui.Span, font ui.Font, color ui.Color, width float32, hover *ReadLinkHover, bands []RichBand, opaque [][2]int) (ui.Element, *ParagraphLayout) {
	if width <= 0 || len(spans) == 0 || (len(text) < 8192 && len(spans) <= denseSpanCount) {
		return ui.Element{}, nil
	}
	q := ui.Local(owner, "read-paragraph", func() ParagraphLayout { return ParagraphLayout{} })
	f := &q.flow
	if !q.Matches(text, font, width) ||
		len(f.spans) != len(spans) || &f.spans[0] != &spans[0] {
		if !canReadInParts(text, spans, font) {
			return ui.Element{}, nil
		}
		q.layout(text, spans, font, width)
	}
	if hover != nil && (len(q.rows) == 0 || len(hover.Links) == 0 || hover.Attach == nil) {
		return ui.Element{}, nil
	}
	box := ui.Box(c.Key("read-paragraph")).FillWidth().Height(f.height).Role(ui.RoleText).Label(text)
	q.hovered = RichLinkRange{}
	if hover != nil {
		link, rect := q.linkAt(hover)
		if rect.W > 0 {
			q.hovered = link
			box.Children(func() {
				anchor := ui.Box(c.Key(link.Start)).Absolute().Left(rect.X).Top(rect.Y).Width(rect.W).Height(rect.H)
				hover.Attach(anchor)
			})
		}
	}
	under, over := richDecorationLayers(text, func(p *ui.Painter, r ui.Rect) richDecorGeometry {
		vis, pad := p.Visible(), font.Size*3
		g := richDecorGeometry{top: vis.Y - r.Y - pad, bottom: vis.Y + vis.H - r.Y + pad}
		if len(q.rows) == 0 {
			g.flow = f
		} else {
			g.read = q
		}
		return g
	}, RichDecorOptions{FontSize: font.Size, Bands: bands, OpaqueRanges: opaque, CaretPos: -1})
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 {
			return
		}
		if r.W != f.width {
			q.layout(text, spans, font, r.W)
			c.Invalidate()
		}
		if under != nil {
			under(p, r)
		}
		q.paint(p, r, color)
		if over != nil {
			over(p, r)
		}
	})
	return box, q
}

// MatchLineTop shares the active input's current layout with search.
// It may extend the shaped prefix when jumping beyond the viewport.
func (s *RichInputState) MatchLineTop(text string, width float32, start, end int) (float32, bool) {
	f := s.flow
	if f == nil || f.text != text || f.width != width || s.Composing() {
		return 0, false
	}
	for f.end < len(text) && (len(f.parts) == 0 || f.parts[len(f.parts)-1].runes < end) {
		f.extend()
	}
	if rects := f.visibleRange(start, end, 0, f.height); len(rects) != 0 {
		return max(0, rects[0].Y), true
	}
	return 0, false
}

func (s *RichInputState) drawFlow(c *ui.Context, opts RichInputOptions, decor RichDecorOptions) {
	pos := decor.CaretPos
	if s.flow == nil {
		s.flow = &richFlow{}
	}
	f := s.flow
	width := s.lastRect.W
	if width <= 0 {
		width = opts.InitialWidth
	}
	f.sync(s.displayText, s.displaySpans, s.font, width)
	// The reading surface and the input can share immutable runs on
	// focus. IME, a changed style or a resize takes the ordinary path.
	if q := opts.InitialParagraph; f.end == 0 && q != nil && len(f.spanEnds) > 0 &&
		len(q.rows) > 0 && q.rows[0].baseline > 0 && q.Matches(f.text, f.font, width) &&
		len(q.flow.spans) == len(f.spans) && &q.flow.spans[0] == &f.spans[0] {
		f.useHanRows(q.rows, q.flow.height)
		f.recent = slices.Clone(q.flow.recent)
	}
	_, wh := c.Size()
	u := -1
	if pos >= 0 {
		u = runeToUTF16Off(f.text, pos)
	}
	if u < 0 || u >= f.prefixUnits {
		f.prefixUnits = 0
	}
	// Lay out the visible tail immediately and finish offscreen rows in
	// small increments. While it settles the last measured height keeps
	// the scroll anchor stable.
	for f.end < len(f.text) && (f.height < wh-s.lastRect.Y || f.units <= u) {
		f.extendTo(u)
	}
	now := c.Now()
	if f.end < len(f.text) && !f.next.IsZero() && !now.Before(f.next) {
		// Shorter windows should not make a resized paragraph take
		// seconds to settle. Bound background work by time, not rows.
		until := time.Now().Add(2 * time.Millisecond)
		f.extend()
		for len(f.spanEnds) > 0 && f.end < len(f.text) && time.Now().Before(until) {
			f.extend()
		}
		f.next = time.Time{}
	}
	h := f.height
	if f.end < len(f.text) {
		h = max(h+s.font.Size*s.font.LineHeight, s.lastRect.H)
		if f.next.IsZero() {
			delay := 16 * time.Millisecond
			if f.whole {
				// Coalesce keystrokes before typesetting the offscreen tail.
				delay = 160 * time.Millisecond
			}
			f.next = now.Add(delay)
		}
		c.After(f.next.Sub(now))
	}
	box := ui.Box(c.Key("paragraph")).FillWidth().Height(max(opts.MinHeight, h)).AccessHidden(true)
	under, over := richDecorationLayers(f.text, func(p *ui.Painter, r ui.Rect) richDecorGeometry {
		vis := p.Visible()
		// Include the rows either side so clipping cannot turn a partial
		// selection into the first or last edge of a padded span.
		pad := opts.FontSize * 3
		return richDecorGeometry{flow: f, top: vis.Y - r.Y - pad, bottom: vis.Y + vis.H - r.Y + pad}
	}, decor)
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 {
			return
		}
		if r.W != f.width {
			f.sync(s.displayText, s.displaySpans, s.font, r.W)
			c.Invalidate()
		}
		vis := p.Visible()
		for f.end < len(f.text) && f.height < vis.Y+vis.H-r.Y {
			f.extend()
		}
		if under != nil {
			under(p, r)
		}
		f.paint(p, r, opts.TextColor)
		if over != nil {
			over(p, r)
		}
	})
}

// positionAt maps a pointer into the same retained rows used by the
// painter. A part may have an extra line of lookahead after its last row.
func (f *richFlow) positionAt(pt ui.Point) ui.TextCaretPosition {
	for f.end < len(f.text) && f.height <= pt.Y {
		f.extend()
	}
	if len(f.parts) == 0 {
		return ui.TextCaretPosition{}
	}
	i := min(len(f.parts)-1, sort.Search(len(f.parts), func(i int) bool { return f.parts[i].bottom > pt.Y }))
	p := f.measuredPart(i)
	if len(p.rows) > 0 {
		k := max(0, sort.Search(len(p.rows), func(i int) bool { return p.rows[i].top > pt.Y })-1)
		row := p.rows[k]
		pt.Y = row.local + (pt.Y - row.top)
	}
	cp := p.lay.PositionAt(pt)
	cp.Index = max(0, cp.Index-p.skip)
	if i > 0 {
		cp.Index += f.parts[i-1].units
	}
	cp.Index = min(cp.Index, p.units)
	return cp
}

// Range decorations arrive in rune indices. Convert within a single
// retained part, so repeated find matches do not rescan the whole block.
func (f *richFlow) runeUnits(off int) int {
	if off <= 0 {
		return 0
	}
	i := sort.Search(len(f.parts), func(i int) bool { return f.parts[i].runes >= off })
	if i >= len(f.parts) {
		return f.units
	}
	var start, base, n int
	if i > 0 {
		prev := &f.parts[i-1]
		start, base, n = prev.end, prev.units, prev.runes
	}
	p := &f.parts[i]
	if p.units-base == p.runes-n {
		return base + off - n
	}
	return base + runeToUTF16Off(f.text[start:p.end], off-n)
}

func (f *richFlow) visibleRange(start, end int, top, bottom float32) []ui.Rect {
	return f.rangeRects(f.runeUnits(start), f.runeUnits(end), top, bottom)
}

// Return only the requested vertical strip. Rebase the native UTF-16
// indices and row origins; keep discontiguous bidirectional rectangles.
func (f *richFlow) rangeRects(lo, hi int, top, bottom float32) []ui.Rect {
	if hi <= lo {
		return nil
	}
	var out []ui.Rect
	first := sort.Search(len(f.parts), func(i int) bool { return f.parts[i].units > lo && f.parts[i].bottom >= top })
	base := 0
	if first > 0 {
		base = f.parts[first-1].units
	}
	for i := first; i < len(f.parts); i++ {
		p := &f.parts[i]
		if base >= hi || len(p.rows) > 0 && p.rows[0].top > bottom {
			break
		}
		if p.bottom >= top && p.units > lo {
			u0, u1 := max(0, lo-base), min(p.units, hi)-base
			for _, sr := range f.measuredPart(i).lay.SelectionRects(ui.TextInputRange{Start: u0 + p.skip, End: u1 + p.skip}) {
				k := sort.Search(len(p.rows), func(j int) bool { return p.rows[j].local > sr.Y+sr.H*.5 }) - 1
				if k < 0 {
					continue
				}
				row := p.rows[k]
				sr.Y = row.top + (sr.Y - row.local)
				if sr.Y+sr.H >= top && sr.Y <= bottom {
					out = append(out, sr)
				}
			}
		}
		base = p.units
	}
	return out
}

// Decorations need the same global baselines as the full native
// layout. Materialize only the rows intersecting the requested strip.
func (f *richFlow) visibleLines(top, bottom float32) []ui.TextLine {
	var lines []ui.TextLine
	i := sort.Search(len(f.parts), func(i int) bool { return f.parts[i].bottom >= top })
	for ; i < len(f.parts); i++ {
		p := &f.parts[i]
		for _, row := range p.rows {
			if row.top > bottom {
				return lines
			}
			if row.top+row.height >= top {
				lines = append(lines, ui.TextLine{Start: row.start, End: row.end, Rect: ui.Rect{Y: row.top, H: row.height}, Baseline: row.baseline})
			}
		}
	}
	return lines
}
