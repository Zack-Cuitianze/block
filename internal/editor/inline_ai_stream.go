package editor

import (
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	// Pacing and fade timings aligned with the chat area's snappy streaming rhythm.
	inlineStreamCatchUp        = 95 * time.Millisecond
	inlineStreamFadeDuration   = 135 * time.Millisecond
	inlineStreamDrainMax       = 120 * time.Millisecond
	inlineStreamMinDrain       = 32 * time.Millisecond
	inlineStreamFrameStep      = 16 * time.Millisecond
	inlineStreamMinBytesPerSec = 320.0

	inlineStreamCursorPlaceholder = "\uFFFC"
)

// cleanInlineAIStreamTarget normalizes streaming Markdown without breaking
// monotonic prefix growth. When final is true it applies full final trimming.
func cleanInlineAIStreamTarget(raw string, final bool) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	if final {
		return cleanInlineAIMarkdown(norm)
	}
	trimmed := strings.TrimLeft(norm, " \t\n")
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "```") {
		rest := strings.TrimPrefix(trimmed, "```")
		nl := strings.IndexByte(rest, '\n')
		if nl < 0 {
			// Hold back an incomplete outer markdown fence header ("```", "```md", "```markdown")
			// so raw fence syntax does not flash before the first line arrives.
			lang := strings.ToLower(strings.TrimSpace(rest))
			if lang == "" || strings.HasPrefix("markdown", lang) || strings.HasPrefix("md", lang) {
				return ""
			}
			return trimmed
		}
		lang := strings.ToLower(strings.TrimSpace(rest[:nl]))
		if lang == "" || lang == "markdown" || lang == "md" {
			body := rest[nl+1:]
			return stripTrailingOuterMarkdownFence(body)
		}
	} else if trimmed == "`" || trimmed == "``" {
		// Might be the very start of an outer ```markdown wrapper.
		return ""
	}
	return trimmed
}

// stripTrailingOuterMarkdownFence strips an unmatched closing ``` (or partial ``)
// on the final line of a markdown-fenced response while preserving closed inner fences.
func stripTrailingOuterMarkdownFence(body string) string {
	if body == "" {
		return ""
	}
	lastNL := strings.LastIndexByte(body, '\n')
	var lastLine string
	if lastNL >= 0 {
		lastLine = body[lastNL+1:]
	} else {
		lastLine = body
	}
	tail := strings.TrimSpace(lastLine)
	if tail != "`" && tail != "``" && tail != "```" {
		return body
	}
	// Only strip if inner code fences before lastLine are balanced.
	prefix := ""
	if lastNL >= 0 {
		prefix = body[:lastNL]
	}
	var fenceChar byte
	fenceLen := 0
	for _, ln := range strings.Split(prefix, "\n") {
		ch, n, _ := parseFenceOpener(ln)
		if fenceChar != 0 {
			if isFenceCloser(ln, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if ch != 0 {
			fenceChar = ch
			fenceLen = n
		}
	}
	if fenceChar != 0 {
		// Inside an inner fenced block; this ``` closes the inner block, not the outer wrapper.
		return body
	}
	if lastNL < 0 {
		return ""
	}
	return body[:lastNL]
}

// inlineAIStreamPacer smoothly paces incoming Markdown bytes onto the screen
// at 60fps using an adaptive ~95ms catch-up window and natural word/CJK boundaries.
type inlineAIStreamPacer struct {
	targetText    string
	shownBytes    int
	carry         float64
	lastStepAt    time.Time
	lastAdvanceAt time.Time

	draining     bool
	drainStartAt time.Time
	drainBudget  time.Duration
	finalDraft   string
}

func (p *inlineAIStreamPacer) Reset() {
	*p = inlineAIStreamPacer{}
}

func (p *inlineAIStreamPacer) DisplayText() string {
	if p.shownBytes <= 0 {
		return ""
	}
	if p.shownBytes >= len(p.targetText) {
		return p.targetText
	}
	return p.targetText[:p.shownBytes]
}

func (p *inlineAIStreamPacer) TargetText() string {
	return p.targetText
}

func (p *inlineAIStreamPacer) FinalDraft() string {
	return p.finalDraft
}

func (p *inlineAIStreamPacer) Draining() bool {
	return p.draining
}

func (p *inlineAIStreamPacer) PendingBytes() int {
	rem := len(p.targetText) - p.shownBytes
	if rem < 0 {
		return 0
	}
	return rem
}

func (p *inlineAIStreamPacer) LastAdvanceAt() time.Time {
	return p.lastAdvanceAt
}

// FlushToTarget snaps DisplayText immediately to the full targetText for
// ReduceMotion / probe instant-settle mode.
func (p *inlineAIStreamPacer) FlushToTarget(now time.Time) bool {
	p.lastStepAt = now
	if p.shownBytes >= len(p.targetText) {
		return false
	}
	p.shownBytes = len(p.targetText)
	p.carry = 0
	p.lastAdvanceAt = now
	return true
}

// SetTarget updates the latest arrived Markdown text while preserving
// whatever prefix has already been revealed.
func (p *inlineAIStreamPacer) SetTarget(target string) {
	if target == p.targetText {
		return
	}
	if p.shownBytes > 0 {
		shown := p.DisplayText()
		if !strings.HasPrefix(target, shown) {
			p.shownBytes = commonUTF8PrefixLen(shown, target)
		}
	}
	p.targetText = target
	if p.shownBytes > len(p.targetText) {
		p.shownBytes = len(p.targetText)
	}
}

// BeginDrain transitions the pacer into a fast <=120ms tail drain once the final
// model output has arrived, so the last words glide out smoothly before commit.
// If now is zero, the drain clock anchors on the first Step(frameNow) so frame
// clocks (e.g. ui.Context.Now) remain strictly consistent.
func (p *inlineAIStreamPacer) BeginDrain(finalClean string, now time.Time) {
	p.SetTarget(finalClean)
	p.finalDraft = finalClean
	p.draining = true
	p.drainStartAt = now
	rem := len(p.targetText) - p.shownBytes
	if rem <= 0 {
		p.drainBudget = 0
		return
	}
	est := time.Duration(float64(rem) / inlineStreamMinBytesPerSec * float64(time.Second))
	if est < inlineStreamMinDrain {
		est = inlineStreamMinDrain
	}
	if est > inlineStreamDrainMax {
		est = inlineStreamDrainMax
	}
	p.drainBudget = est
}

// Step advances displayed text for frame timestamp now.
// Returns:
//   - advanced: true if DisplayText grew on this step
//   - needMoreFrames: true if another 60fps animation frame is needed
//   - readyToCommit: true once draining has revealed the full final draft
func (p *inlineAIStreamPacer) Step(now time.Time) (advanced bool, needMoreFrames bool, readyToCommit bool) {
	target := len(p.targetText)
	if p.shownBytes >= target {
		p.lastStepAt = now
		if p.draining {
			return false, false, true
		}
		return false, false, false
	}

	if p.draining && p.drainStartAt.IsZero() {
		p.drainStartAt = now
	}
	if p.draining && now.Sub(p.drainStartAt) >= p.drainBudget {
		p.shownBytes = target
		p.carry = 0
		p.lastStepAt = now
		p.lastAdvanceAt = now
		return true, false, true
	}

	dt := inlineStreamFrameStep
	if !p.lastStepAt.IsZero() {
		rawDT := now.Sub(p.lastStepAt)
		if rawDT <= 0 {
			return false, true, false
		}
		if rawDT <= 100*time.Millisecond {
			dt = rawDT
		}
	}
	p.lastStepAt = now

	backlog := target - p.shownBytes
	window := inlineStreamCatchUp
	if p.draining {
		rem := p.drainBudget - now.Sub(p.drainStartAt)
		if rem < inlineStreamFrameStep {
			rem = inlineStreamFrameStep
		}
		if rem < window {
			window = rem
		}
	}

	rate := max(float64(backlog)/window.Seconds(), inlineStreamMinBytesPerSec)
	p.carry += rate * dt.Seconds()
	n := int(p.carry)
	if n == 0 {
		return false, true, false
	}
	p.carry -= float64(n)

	desired := min(p.shownBytes+n, target)
	next := snapInlineStreamBoundary(p.targetText, p.shownBytes, desired, target)
	if next > p.shownBytes {
		p.shownBytes = next
		p.lastAdvanceAt = now
		advanced = true
	}

	if p.draining && p.shownBytes >= target {
		return advanced, false, true
	}
	return advanced, p.shownBytes < target || p.draining, false
}

func commonUTF8PrefixLen(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(a) && !utf8.RuneStart(a[i]) {
		i--
	}
	return i
}

// snapInlineStreamBoundary advances desired to a natural English word or CJK
// character boundary without ever splitting a UTF-8 rune or half a Markdown marker.
func snapInlineStreamBoundary(src string, cur, desired, target int) int {
	if target <= cur {
		return cur
	}
	i := clampInt(desired, cur+1, target)
	// Always step forward off a UTF-8 continuation byte so we never split a rune or stall.
	for i < target && !utf8.RuneStart(src[i]) {
		i++
	}

	// Snap to the end of the current natural unit (English word vs CJK character).
	if i > cur {
		prevRune, _ := utf8.DecodeLastRuneInString(src[:i])
		switch {
		case isStandaloneCJK(prevRune):
			// Attach immediate trailing CJK closing punctuation so it doesn't orphan.
			for i < target {
				r, sz := utf8.DecodeRuneInString(src[i:target])
				if isCJKClosingPunct(r) {
					i += sz
				} else {
					break
				}
			}
			i = consumeInlineSpaces(src, i, target)
		case isInlineWordRune(prevRune):
			for i < target {
				r, sz := utf8.DecodeRuneInString(src[i:target])
				if isInlineWordRune(r) {
					i += sz
				} else {
					break
				}
			}
			// Attach immediate single trailing ASCII punctuation (e.g. "world," / "done.").
			if i < target && isWordTrailingPunct(src[i]) {
				i++
			}
			i = consumeInlineSpaces(src, i, target)
		}
	}

	// Protect Markdown markers from being cut in half.
	i = protectMarkdownCut(src, cur, i, target)

	// Final UTF-8 & progress invariant.
	if i < cur+1 {
		i = cur + 1
	}
	if i > target {
		i = target
	}
	for i < target && !utf8.RuneStart(src[i]) {
		i++
	}
	return i
}

func protectMarkdownCut(src string, cur, i, target int) int {
	if i >= target {
		return target
	}

	// 1. Never stop strictly inside a repeated delimiter run (**, __, ~~, ```, ###, ---, ===).
	if i > cur {
		prev := src[i-1]
		if isMarkdownRepeatChar(prev) && src[i] == prev {
			for i < target && src[i] == prev {
				i++
			}
		}
	}

	// 2. Never cut right after an escape backslash.
	if i > cur && i < target && src[i-1] == '\\' {
		_, sz := utf8.DecodeRuneInString(src[i:target])
		i += sz
	}

	lineStart := strings.LastIndexByte(src[:i], '\n') + 1
	linePrefix := src[lineStart:i]

	// 3. Never stop at a bare block-level prefix ("##", "- [", "1.", ">", "```go").
	if isIncompleteBlockPrefix(linePrefix) && i < target {
		trimmed := strings.TrimLeft(linePrefix, " \t")
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			if nl := strings.IndexByte(src[i:target], '\n'); nl >= 0 {
				i += nl + 1
			} else {
				i = target
			}
		} else {
			// Advance past the rest of the prefix (e.g. "[ ] ") plus the first word/CJK char.
			i = advancePastBlockPrefixAndUnit(src, lineStart, i, target)
		}
		if i >= target {
			return target
		}
		lineStart = strings.LastIndexByte(src[:i], '\n') + 1
		linePrefix = src[lineStart:i]
	}

	// 4. Never flash raw URL inside [label](url) if the closing ')' is already in target.
	if openLink := strings.LastIndex(linePrefix, "]("); openLink >= 0 {
		afterOpen := linePrefix[openLink+2:]
		if !strings.ContainsRune(afterOpen, ')') {
			if closeRel := strings.IndexByte(src[i:target], ')'); closeRel >= 0 {
				nlRel := strings.IndexByte(src[i:target], '\n')
				if nlRel < 0 || closeRel < nlRel {
					i += closeRel + 1
					i = consumeInlineSpaces(src, i, target)
				}
			}
		}
	}

	// 5. Never stop right after a dangling inline opener (**, __, ~~, `, [, ![) when
	// content immediately follows in target.
	if opener, ok := trailingInlineOpener(linePrefix); ok && i < target && src[i] != '\n' && src[i] != ' ' && src[i] != '\t' {
		i = advanceOneUnit(src, i, target)
		// If the matching closing delimiter immediately follows (e.g. `code` or **hi**), include it too.
		if closer := matchingInlineCloser(opener); closer != "" && strings.HasPrefix(src[i:target], closer) {
			i += len(closer)
			if closer == "]" && i < target && src[i] == '(' {
				if closeRel := strings.IndexByte(src[i:target], ')'); closeRel >= 0 {
					nlRel := strings.IndexByte(src[i:target], '\n')
					if nlRel < 0 || closeRel < nlRel {
						i += closeRel + 1
					}
				}
			}
			i = consumeInlineSpaces(src, i, target)
		}
	}

	return i
}

func advancePastBlockPrefixAndUnit(src string, lineStart, i, target int) int {
	// Skip remaining marker chars for task lists ("- [ ] ", "- [x] ") or headings ("### ").
	for i < target {
		prefix := src[lineStart:i]
		if !isIncompleteBlockPrefix(prefix) {
			break
		}
		_, sz := utf8.DecodeRuneInString(src[i:target])
		i += sz
	}
	if i < target && src[i] != '\n' {
		i = advanceOneUnit(src, i, target)
	}
	return i
}

func advanceOneUnit(src string, i, target int) int {
	if i >= target {
		return target
	}
	r, sz := utf8.DecodeRuneInString(src[i:target])
	i += sz
	if isStandaloneCJK(r) {
		for i < target {
			nr, nsz := utf8.DecodeRuneInString(src[i:target])
			if isCJKClosingPunct(nr) {
				i += nsz
			} else {
				break
			}
		}
		return consumeInlineSpaces(src, i, target)
	}
	if isInlineWordRune(r) {
		for i < target {
			nr, nsz := utf8.DecodeRuneInString(src[i:target])
			if isInlineWordRune(nr) {
				i += nsz
			} else {
				break
			}
		}
		return consumeInlineSpaces(src, i, target)
	}
	return consumeInlineSpaces(src, i, target)
}

func consumeInlineSpaces(src string, i, target int) int {
	for i < target && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	return i
}

func isInlineWordRune(r rune) bool {
	if isStandaloneCJK(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '_'
}

func isStandaloneCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF: // CJK Unified Ideographs
		return true
	case r >= 0x3400 && r <= 0x4DBF: // CJK Extension A
		return true
	case r >= 0xF900 && r <= 0xFAFF: // CJK Compatibility Ideographs
		return true
	case r >= 0x3040 && r <= 0x30FF: // Hiragana & Katakana
		return true
	case r >= 0xAC00 && r <= 0xD7AF: // Hangul Syllables
		return true
	case r >= 0x20000 && r <= 0x2A6DF: // CJK Extension B
		return true
	default:
		return false
	}
}

func isCJKClosingPunct(r rune) bool {
	switch r {
	case '，', '。', '！', '？', '；', '：', '、', '）', '》', '」', '』', '】', '”', '’', '…':
		return true
	default:
		return false
	}
}

func isWordTrailingPunct(b byte) bool {
	switch b {
	case ',', '.', ';', ':', '!', '?':
		return true
	default:
		return false
	}
}

func isMarkdownRepeatChar(b byte) bool {
	switch b {
	case '*', '_', '~', '`', '#', '=', '-':
		return true
	default:
		return false
	}
}

func isIncompleteBlockPrefix(linePrefix string) bool {
	trimmed := strings.TrimLeft(linePrefix, " \t")
	if trimmed == "" {
		return false
	}
	// Heading hashes: "#", "##", "### "
	if trimmed[0] == '#' {
		rest := strings.TrimLeft(trimmed, "#")
		return len(trimmed)-len(rest) <= 6 && strings.Trim(rest, " \t") == ""
	}
	// Blockquote markers: ">", ">>", "> "
	if trimmed[0] == '>' {
		return strings.Trim(trimmed, "> \t") == ""
	}
	// Unordered list or task list prefix: "-", "- ", "- [", "- [ ", "- [ ]", "- [x", "- [x] "
	if trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+' {
		rest := trimmed[1:]
		if strings.Trim(rest, " \t") == "" {
			return true
		}
		if rest[0] == ' ' || rest[0] == '\t' {
			after := strings.TrimLeft(rest, " \t")
			switch after {
			case "[", "[ ", "[x", "[X", "[]", "[ ]", "[x]", "[X]":
				return true
			}
			if strings.HasPrefix(after, "[ ]") || strings.HasPrefix(after, "[x]") || strings.HasPrefix(after, "[X]") {
				return strings.Trim(after[3:], " \t") == ""
			}
		}
	}
	// Ordered list prefix: "1", "1.", "1. ", "12) "
	if trimmed[0] >= '0' && trimmed[0] <= '9' {
		j := 0
		for j < len(trimmed) && j < 9 && trimmed[j] >= '0' && trimmed[j] <= '9' {
			j++
		}
		if j < len(trimmed) && (trimmed[j] == '.' || trimmed[j] == ')') {
			return strings.Trim(trimmed[j+1:], " \t") == ""
		}
	}
	// Fence opener line without trailing newline yet: "```", "```go", "~~~python"
	if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		return !strings.ContainsRune(trimmed, '\n')
	}
	return false
}

func trailingInlineOpener(linePrefix string) (string, bool) {
	for _, marker := range []string{"***", "**", "__", "~~", "![", "`", "["} {
		if strings.HasSuffix(linePrefix, marker) {
			before := linePrefix[:len(linePrefix)-len(marker)]
			// Make sure this looks like an opener (start of line, space, CJK, or opening punct),
			// not a closing delimiter immediately after a word.
			if before == "" {
				return marker, true
			}
			prev, _ := utf8.DecodeLastRuneInString(before)
			if unicode.IsSpace(prev) || isStandaloneCJK(prev) || strings.ContainsRune("([{\"“‘（【《—-", prev) {
				// For symmetric markers (**, __, ~~, `), check odd count on the line so we only
				// treat an unmatched opener as an opener.
				if marker == "`" || marker == "**" || marker == "__" || marker == "~~" || marker == "***" {
					if strings.Count(linePrefix, marker)%2 == 1 {
						return marker, true
					}
					return "", false
				}
				return marker, true
			}
		}
	}
	return "", false
}

func matchingInlineCloser(opener string) string {
	switch opener {
	case "***", "**", "__", "~~", "`":
		return opener
	case "[", "![":
		return "]"
	default:
		return ""
	}
}

// --- Incremental Block-Level Markdown Cache (T3 Code-inspired safe block splitting) ---

type inlineMarkdownSegment struct {
	startByte int
	endByte   int
	text      string
}

type segLineKind uint8

const (
	segLineOther segLineKind = iota
	segLineList
	segLineQuote
	segLineTable
)

// splitSafeMarkdownSegments splits Markdown at blank-line boundaries that close
// every open block (avoiding open code fences, tables, blockquotes/callouts,
// list continuations, and document-wide reference/footnote/math/HTML syntax).
func splitSafeMarkdownSegments(src string) []inlineMarkdownSegment {
	if src == "" {
		return nil
	}
	if strings.ContainsRune(src, '\r') || hasDocumentWideMarkdownSyntax(src) {
		return []inlineMarkdownSegment{{startByte: 0, endByte: len(src), text: src}}
	}

	var segs []inlineMarkdownSegment
	segStart := 0
	lineStart := 0
	var fenceChar byte
	fenceLen := 0
	fenceIndent := 0
	afterBlank := false
	prevKind := segLineOther

	for lineStart <= len(src) {
		nl := strings.IndexByte(src[lineStart:], '\n')
		var line string
		var nextStart int
		if nl < 0 {
			line = src[lineStart:]
			nextStart = len(src) + 1
		} else {
			line = src[lineStart : lineStart+nl]
			nextStart = lineStart + nl + 1
		}

		if fenceChar != 0 {
			// A line with non-whitespace to the left of an indented fence may exit an
			// enclosing list item; stop splitting and keep the remainder intact.
			if fenceIndent > 0 && hasNonSpaceBefore(line, fenceIndent) {
				break
			}
			if isFenceCloser(line, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
				fenceIndent = 0
				prevKind = segLineOther
			}
			lineStart = nextStart
			continue
		}

		if strings.Trim(line, " \t") == "" {
			afterBlank = true
			lineStart = nextStart
			continue
		}

		if afterBlank && lineStart > segStart && !isSegmentContinuationLine(line, prevKind) {
			segs = append(segs, inlineMarkdownSegment{
				startByte: segStart,
				endByte:   lineStart,
				text:      src[segStart:lineStart],
			})
			segStart = lineStart
		}
		afterBlank = false

		if ch, n, indent := parseFenceOpener(line); ch != 0 {
			fenceChar = ch
			fenceLen = n
			fenceIndent = indent
			prevKind = segLineOther
		} else {
			prevKind = classifySegmentLine(line)
		}

		lineStart = nextStart
	}

	if segStart < len(src) {
		segs = append(segs, inlineMarkdownSegment{
			startByte: segStart,
			endByte:   len(src),
			text:      src[segStart:],
		})
	}
	return segs
}

func hasDocumentWideMarkdownSyntax(src string) bool {
	if strings.HasPrefix(src, "\ufeff") || strings.Contains(src, "[^") {
		return true
	}
	lineStart := 0
	for lineStart <= len(src) {
		nl := strings.IndexByte(src[lineStart:], '\n')
		var line string
		if nl < 0 {
			line = src[lineStart:]
			lineStart = len(src) + 1
		} else {
			line = src[lineStart : lineStart+nl]
			lineStart += nl + 1
		}
		lead := 0
		for lead < len(line) && lead < 3 && line[lead] == ' ' {
			lead++
		}
		rest := line[lead:]
		if rest == "" {
			continue
		}
		switch rest[0] {
		case '[':
			// Link reference definition: [label]: url
			if closeIdx := strings.IndexByte(rest, ']'); closeIdx > 1 && closeIdx+1 < len(rest) && rest[closeIdx+1] == ':' {
				return true
			}
		case '<':
			if len(rest) > 1 {
				b := rest[1]
				if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '!' || b == '?' || b == '/' {
					return true
				}
			}
		case ':':
			if strings.HasPrefix(rest, ":::") {
				return true
			}
		case '$':
			if strings.HasPrefix(rest, "$$") {
				return true
			}
		}
	}
	return false
}

func parseFenceOpener(line string) (ch byte, length int, indent int) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, 0
	}
	c := line[i]
	j := i
	for j < len(line) && line[j] == c {
		j++
	}
	n := j - i
	if n < 3 {
		return 0, 0, 0
	}
	// Backtick fence info string cannot contain backticks (otherwise it's an inline code span).
	if c == '`' && strings.IndexByte(line[j:], '`') >= 0 {
		return 0, 0, 0
	}
	return c, n, i
}

func isFenceCloser(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	j := i
	for j < len(line) && line[j] == fenceChar {
		j++
	}
	if j-i < fenceLen {
		return false
	}
	return strings.Trim(line[j:], " \t") == ""
}

func hasNonSpaceBefore(line string, limit int) bool {
	n := min(len(line), limit)
	for i := 0; i < n; i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return true
		}
	}
	return false
}

func isListMarkerLine(line string) bool {
	if line == "" {
		return false
	}
	switch line[0] {
	case '-', '*', '+':
		return len(line) == 1 || line[1] == ' ' || line[1] == '\t'
	}
	if line[0] >= '0' && line[0] <= '9' {
		j := 0
		for j < len(line) && j < 9 && line[j] >= '0' && line[j] <= '9' {
			j++
		}
		if j < len(line) && (line[j] == '.' || line[j] == ')') {
			return j+1 == len(line) || line[j+1] == ' ' || line[j+1] == '\t'
		}
	}
	return false
}

func isTablePipeLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || !strings.ContainsRune(trimmed, '|') {
		return false
	}
	// A pipe table row either starts with '|' or contains '|' separating cells.
	return trimmed[0] == '|' || strings.Count(trimmed, "|") >= 2 || strings.Contains(trimmed, " | ")
}

func classifySegmentLine(line string) segLineKind {
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" {
		return segLineOther
	}
	if trimmed[0] == '>' {
		return segLineQuote
	}
	if isListMarkerLine(trimmed) {
		return segLineList
	}
	if isTablePipeLine(trimmed) {
		return segLineTable
	}
	return segLineOther
}

func isSegmentContinuationLine(line string, prevKind segLineKind) bool {
	if line == "" {
		return false
	}
	// Indented line after blank line can continue a list item or indented code block.
	if line[0] == ' ' || line[0] == '\t' {
		return true
	}
	// Loose list item continuation (including numbered list continuity across blank lines).
	if prevKind == segLineList && isListMarkerLine(line) {
		return true
	}
	// Multi-paragraph blockquote / callout continuation.
	if prevKind == segLineQuote && line[0] == '>' {
		return true
	}
	// Table continuation.
	if prevKind == segLineTable && isTablePipeLine(line) {
		return true
	}
	return false
}

type inlineCachedSegment struct {
	text   string
	blocks []model.Block
}

// inlineAIStreamBlockCache caches parsed model.Block slices for closed prefix
// segments and only re-parses the actively growing tail segment on each frame.
type inlineAIStreamBlockCache struct {
	hasCache        bool
	lastSource      string
	stableSegments  []inlineCachedSegment
	tailCached      bool
	tailSource      string
	tailBlocks      []model.Block
	allBlocks       []model.Block
	blockRuneStarts []int
	totalRunes      int
	parseCount      int
}

func (c *inlineAIStreamBlockCache) Reset() {
	*c = inlineAIStreamBlockCache{}
}

func (c *inlineAIStreamBlockCache) Blocks() []model.Block {
	return c.allBlocks
}

func (c *inlineAIStreamBlockCache) BlockRuneStarts() []int {
	return c.blockRuneStarts
}

func (c *inlineAIStreamBlockCache) TotalRunes() int {
	return c.totalRunes
}

func (c *inlineAIStreamBlockCache) ParseCount() int {
	return c.parseCount
}

func (c *inlineAIStreamBlockCache) Update(source string, parseFn func(string) *model.Doc) []model.Block {
	if strings.TrimSpace(source) == "" {
		c.lastSource = source
		c.hasCache = true
		c.stableSegments = c.stableSegments[:0]
		c.tailCached = false
		c.tailSource = ""
		c.tailBlocks = nil
		c.allBlocks = nil
		c.blockRuneStarts = nil
		c.totalRunes = 0
		return nil
	}
	if c.hasCache && c.lastSource == source {
		return c.allBlocks
	}

	segs := splitSafeMarkdownSegments(source)
	if len(segs) == 0 {
		c.lastSource = source
		c.hasCache = true
		c.allBlocks = nil
		c.blockRuneStarts = nil
		c.totalRunes = 0
		return nil
	}

	stableCount := len(segs) - 1
	// Reuse any matching stable prefix segments without re-parsing.
	keep := 0
	for keep < stableCount && keep < len(c.stableSegments) && c.stableSegments[keep].text == segs[keep].text {
		keep++
	}
	c.stableSegments = c.stableSegments[:keep]
	for i := keep; i < stableCount; i++ {
		var blks []model.Block
		segSrc := stripSegmentBoundaryBlankLine(segs[i].text)
		if doc := parseFn(segSrc); doc != nil {
			blks = doc.Blocks
		}
		c.parseCount++
		c.stableSegments = append(c.stableSegments, inlineCachedSegment{
			text:   segs[i].text,
			blocks: blks,
		})
	}

	// Parse only the growing tail segment when it changed.
	tail := segs[len(segs)-1].text
	if !c.tailCached || c.tailSource != tail {
		var blks []model.Block
		if strings.TrimSpace(tail) != "" {
			if doc := parseFn(tail); doc != nil {
				blks = doc.Blocks
			}
			c.parseCount++
		}
		c.tailSource = tail
		c.tailBlocks = blks
		c.tailCached = true
	}

	// Flatten stable + tail blocks and compute global rune offsets for tail fade-in.
	totalBlocks := len(c.tailBlocks)
	for i := range c.stableSegments {
		totalBlocks += len(c.stableSegments[i].blocks)
	}
	if cap(c.allBlocks) < totalBlocks {
		c.allBlocks = make([]model.Block, 0, totalBlocks)
	} else {
		c.allBlocks = c.allBlocks[:0]
	}
	if cap(c.blockRuneStarts) < totalBlocks {
		c.blockRuneStarts = make([]int, 0, totalBlocks)
	} else {
		c.blockRuneStarts = c.blockRuneStarts[:0]
	}

	runeOff := 0
	for i := range c.stableSegments {
		for j := range c.stableSegments[i].blocks {
			blk := c.stableSegments[i].blocks[j]
			c.blockRuneStarts = append(c.blockRuneStarts, runeOff)
			c.allBlocks = append(c.allBlocks, blk)
			runeOff += blockPreviewRuneCount(&blk)
		}
	}
	for j := range c.tailBlocks {
		blk := c.tailBlocks[j]
		c.blockRuneStarts = append(c.blockRuneStarts, runeOff)
		c.allBlocks = append(c.allBlocks, blk)
		runeOff += blockPreviewRuneCount(&blk)
	}

	c.totalRunes = runeOff
	c.lastSource = source
	c.hasCache = true
	return c.allBlocks
}

// stripSegmentBoundaryBlankLine removes the single separating blank line at the
// end of a closed prefix segment so Block's Markdown parser does not emit an
// extra synthetic empty paragraph between cached segments.
func stripSegmentBoundaryBlankLine(seg string) string {
	if !strings.HasSuffix(seg, "\n") {
		return seg
	}
	withoutLastNL := seg[:len(seg)-1]
	prevNL := strings.LastIndexByte(withoutLastNL, '\n')
	if prevNL >= 0 && strings.Trim(withoutLastNL[prevNL+1:], " \t") == "" {
		return withoutLastNL[:prevNL+1]
	}
	return seg
}

func blockPreviewRuneCount(b *model.Block) int {
	if b == nil {
		return 0
	}
	switch b.Kind {
	case model.BlockCode, model.BlockRawHTML:
		return utf8.RuneCountInString(b.Code)
	case model.BlockDivider:
		return 1
	case model.BlockTable:
		if b.Table == nil {
			return 1
		}
		n := 0
		for _, row := range b.Table.Rows {
			for _, cell := range row {
				n += utf8.RuneCountInString(cell.PlainText())
			}
		}
		return max(n, 1)
	default:
		return utf8.RuneCountInString(b.PlainText())
	}
}

// --- Tail Fade-In & Breathing Cursor ---

type inlineRuneFadeMark struct {
	runeOffset int
	revealedAt time.Time
}

type inlineAIStreamFade struct {
	lastTotalRunes int
	marks          []inlineRuneFadeMark
}

func (f *inlineAIStreamFade) Reset() {
	*f = inlineAIStreamFade{}
}

func (f *inlineAIStreamFade) Observe(totalRunes int, now time.Time) {
	if totalRunes > f.lastTotalRunes {
		f.marks = append(f.marks, inlineRuneFadeMark{
			runeOffset: f.lastTotalRunes,
			revealedAt: now,
		})
		f.lastTotalRunes = totalRunes
	} else if totalRunes < f.lastTotalRunes {
		k := 0
		for k < len(f.marks) && f.marks[k].runeOffset < totalRunes {
			k++
		}
		f.marks = f.marks[:k]
		f.lastTotalRunes = totalRunes
	}
	f.Prune(now)
}

func (f *inlineAIStreamFade) Prune(now time.Time) {
	k := 0
	for k < len(f.marks) && now.Sub(f.marks[k].revealedAt) >= inlineStreamFadeDuration {
		k++
	}
	if k > 0 {
		f.marks = append(f.marks[:0], f.marks[k:]...)
	}
}

func (f *inlineAIStreamFade) HasActive(now time.Time) bool {
	f.Prune(now)
	return len(f.marks) > 0
}

func (f *inlineAIStreamFade) Fader(now time.Time, reduceMotion bool) func(runePos int) float32 {
	if reduceMotion {
		f.marks = f.marks[:0]
		return nil
	}
	f.Prune(now)
	if len(f.marks) == 0 {
		return nil
	}
	marks := f.marks
	return func(runePos int) float32 {
		if runePos < marks[0].runeOffset {
			return 1
		}
		lo, hi := 0, len(marks)
		for lo < hi {
			m := (lo + hi) / 2
			if marks[m].runeOffset <= runePos {
				lo = m + 1
			} else {
				hi = m
			}
		}
		age := now.Sub(marks[lo-1].revealedAt)
		t := float32(age) / float32(inlineStreamFadeDuration)
		eased := inlineStreamEaseOut(t)
		// Quantize to 16 alpha steps so adjacent fading runes stay batched in one span.
		return min(1, float32(int(eased*16))/16)
	}
}

func inlineStreamEaseOut(t float32) float32 {
	t = min(max(t, 0), 1)
	u := 1 - t
	return 1 - u*u*u
}

// applyFadeToSpans multiplies freshly revealed tail spans' alpha using fader.
// Stable blocks with alpha == 1 return spans unchanged with zero allocation.
func applyFadeToSpans(spans []ui.Span, baseColor ui.Color, blockBaseRune int, fader func(runePos int) float32) []ui.Span {
	if fader == nil || len(spans) == 0 {
		return spans
	}
	totalRunes := 0
	for i := range spans {
		totalRunes += utf8.RuneCountInString(spans[i].Text)
	}
	if totalRunes == 0 {
		return spans
	}
	// Alpha is monotonically non-increasing by rune position; if the last rune is
	// fully opaque, the entire block is opaque.
	if fader(blockBaseRune+totalRunes-1) >= 0.999 {
		return spans
	}

	out := make([]ui.Span, 0, len(spans)+2)
	localPos := 0
	for _, sp := range spans {
		runes := []rune(sp.Text)
		if len(runes) == 0 {
			continue
		}
		spanEnd := blockBaseRune + localPos + len(runes) - 1
		if fader(spanEnd) >= 0.999 {
			out = append(out, sp)
			localPos += len(runes)
			continue
		}
		runStart := 0
		runAlpha := fader(blockBaseRune + localPos)
		for j := 1; j <= len(runes); j++ {
			var nextAlpha float32
			if j < len(runes) {
				nextAlpha = fader(blockBaseRune + localPos + j)
			}
			if j == len(runes) || nextAlpha != runAlpha {
				sub := sp
				sub.Text = string(runes[runStart:j])
				if runAlpha < 0.999 {
					fg := sub.Color
					if fg == (ui.Color{}) {
						fg = baseColor
					}
					sub.Color = fg.Alpha(runAlpha)
					if sub.Background != (ui.Color{}) {
						sub.Background = sub.Background.Alpha(runAlpha)
					}
					if sub.DecorationColor != (ui.Color{}) {
						sub.DecorationColor = sub.DecorationColor.Alpha(runAlpha)
					}
				}
				out = append(out, sub)
				runStart = j
				runAlpha = nextAlpha
			}
		}
		localPos += len(runes)
	}
	return out
}

func appendInlineStreamCursor(spans []ui.Span, fontSize float32) []ui.Span {
	out := make([]ui.Span, len(spans)+1)
	copy(out, spans)
	out[len(spans)] = ui.Span{
		Text:          inlineStreamCursorPlaceholder,
		ObjectWidth:   max(fontSize*0.32, 5),
		ObjectHeight:  fontSize * 0.90,
		ObjectDescent: fontSize * 0.14,
	}
	return out
}

func inlineStreamStaticVisual(reduceMotion bool) bool {
	return reduceMotion || appUi.IsProbeEnabled()
}

func inlineStreamCursorAlpha(now time.Time, staticVisual bool, activelyFlowing bool) float32 {
	if staticVisual {
		return 0.85
	}
	const periodMs int64 = 920
	phase := float64(now.UnixMilli()%periodMs) / float64(periodMs)
	wave := float32(0.5 + 0.5*math.Cos(phase*2*math.Pi))
	if activelyFlowing {
		return 0.68 + 0.32*wave
	}
	return 0.36 + 0.60*wave
}

func (s *Session) paintInlineStreamCursor(el ui.Element, pal theme.Palette, activelyFlowing bool) {
	caretW := max(s.scale(2), 2)
	el.DrawObjects(func(p *ui.Painter, _ int, r ui.Rect) {
		staticVisual := inlineStreamStaticVisual(p.Preferences().ReduceMotion)
		alpha := inlineStreamCursorAlpha(p.Now(), staticVisual, activelyFlowing)
		barH := max(r.H-2, 4)
		bar := ui.Rect{
			X: r.X + max((r.W-caretW)*0.45, 1),
			Y: r.Y + (r.H-barH)*0.5,
			W: caretW,
			H: barH,
		}
		p.Fill(bar, pal.Accent.Alpha(alpha), theme.RadiusXS)
		if !staticVisual {
			p.AnimationFrame()
		}
	})
}
