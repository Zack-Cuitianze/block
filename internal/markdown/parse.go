package markdown

import (
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
)

// Codec implements model.MarkdownCodec using the lossless block parser/serializer
// and intelligent paste normalizer.
type Codec struct{}

// NewCodec returns a stateless MarkdownCodec implementation.
func NewCodec() *Codec { return &Codec{} }

var _ model.MarkdownCodec = (*Codec)(nil)

func (c *Codec) Parse(src string) *model.Doc {
	return ParseMarkdown(src)
}

func (c *Codec) Serialize(doc *model.Doc) string {
	return SerializeMarkdown(doc)
}

func (c *Codec) SerializeInline(spans []model.Span) string {
	return SerializeInline(spans)
}

func (c *Codec) ExpandBlockRefCleanSources(blocks []model.Block, cleanRaw string) {
	expandBlockRefCleanSources(blocks, cleanRaw)
}

func (c *Codec) NormalizePaste(raw string) string {
	return NormalizePasteText(raw)
}

func (c *Codec) ConvertHTMLPaste(htmlRaw, plainFallback string) (string, bool) {
	return ConvertClipboardHTML(htmlRaw, plainFallback)
}

// ParseMarkdown parses Markdown into a lossless block-level model.Doc.
// Untouched blocks retain CleanSource and the whole document retains CleanRaw.
func ParseMarkdown(src string) *model.Doc {
	trailing := detectTrailingLine(src)
	if src == "" {
		return &model.Doc{
			Blocks:       []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph}},
			CleanRaw:     "",
			TrailingLine: "",
		}
	}

	decoded := decodeRawBlockGuard(src)
	cleaned := strings.TrimPrefix(decoded, "\uFEFF")
	lines := splitLinesInclusive(cleaned)
	eol := trailing
	if eol == "" && len(lines) > 1 {
		eol = detectTrailingLine(lines[0])
	}
	blocks, _, _, hidden := parseBlocksAndRefDefs(cleaned, lines, true)
	var refs *model.ReferenceSource
	if len(hidden) != 0 {
		refs = &model.ReferenceSource{Markdown: cleaned, Lines: hidden}
	}
	hadLegacyEmptyBlock := strings.Contains(cleaned, "empty-block=paragraph") && stripLegacyEmptyBlockComments(blocks)
	normalizeImportedStarts(blocks)

	if len(blocks) == 0 {
		blocks = []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph}}
	}
	cleanRaw := src
	if hadLegacyEmptyBlock {
		cleanRaw = ""
	}
	return &model.Doc{
		Blocks:        blocks,
		BOM:           len(cleaned) != len(decoded),
		References:    refs,
		CleanRaw:      cleanRaw,
		CleanVerified: cleanRaw != "",
		LineEnding:    eol,
		TrailingLine:  trailing,
	}
}

func detectTrailingLine(src string) string {
	if strings.HasSuffix(src, "\r\n") {
		return "\r\n"
	}
	if strings.HasSuffix(src, "\n") {
		return "\n"
	}
	return ""
}

func splitLinesInclusive(s string) []string {
	if s == "" {
		return nil
	}
	lines := make([]string, 0, strings.Count(s, "\n")+1)
	for len(s) > 0 {
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			lines = append(lines, s)
			break
		}
		lines = append(lines, s[:idx+1])
		s = s[idx+1:]
	}
	return lines
}

// Strip a single structural separator, preserving intentional blank lines.
func trimOneLineEnding(body string) string {
	if before, ok := strings.CutSuffix(body, "\r\n"); ok {
		return before
	}
	return strings.TrimSuffix(body, "\n")
}

func trimLineEnding(line string) string {
	n := len(line)
	for n > 0 && (line[n-1] == '\n' || line[n-1] == '\r') {
		n--
	}
	return line[:n]
}

func leadingColumns(line string) (int, string) {
	cols := 0
	i := 0
	for i < len(line) {
		switch line[i] {
		case ' ':
			cols++
			i++
		case '\t':
			cols += 4
			i++
		default:
			return cols, line[i:]
		}
	}
	return cols, ""
}

func stripColumns(line string, cols int) string {
	rem := cols
	idx := 0
	for i := 0; i < len(line); i++ {
		if rem <= 0 {
			idx = i
			break
		}
		switch line[i] {
		case ' ':
			rem--
			idx = i + 1
		case '\t':
			if rem >= 4 {
				rem -= 4
				idx = i + 1
			} else {
				spaces := strings.Repeat(" ", 4-rem)
				return spaces + line[i+1:]
			}
		default:
			// Only whitespace is stripped: "```" at column 0 keeps all its backticks.
			return line[i:]
		}
	}
	return line[idx:]
}

func decodeRawBlockGuard(src string) string {
	return decodeRawBlockGuardWithLines(src, nil)
}

func decodeRawBlockGuardWithLines(src string, sourceLines *[]int) string {
	if !strings.Contains(src, "raw-block") {
		return src
	}
	lines := splitLinesInclusive(src)
	var out strings.Builder
	out.Grow(len(src))
	writeLine := func(i int) {
		out.WriteString(lines[i])
		if sourceLines != nil {
			*sourceLines = append(*sourceLines, i+1)
		}
	}
	i := 0
	for i < len(lines) {
		line := trimLineEnding(lines[i])
		if strings.TrimSpace(line) == "$$" {
			end := i + 1
			for end < len(lines) && strings.TrimSpace(trimLineEnding(lines[end])) != "$$" {
				end++
			}
			stop := end
			if end < len(lines) {
				stop = end + 1
			}
			for j := i; j < stop; j++ {
				writeLine(j)
			}
			i = end + 1
			continue
		}
		marker, width, info, ok := parseFenceMax3(line)
		if !ok {
			writeLine(i)
			i++
			continue
		}
		end := -1
		for j := i + 1; j < len(lines); j++ {
			if closesFenceMax3(trimLineEnding(lines[j]), marker, width) {
				end = j
				break
			}
		}
		if end < 0 {
			for j := i; j < len(lines); j++ {
				writeLine(j)
			}
			break
		}
		firstWord := ""
		if fields := strings.Fields(info); len(fields) > 0 {
			firstWord = fields[0]
		}
		if firstWord == "thinkly-raw-block" || firstWord == "goose-raw-block" {
			start := i + 1
			if start < end && isRawBlockMarker(trimLineEnding(lines[start])) {
				start++
			}
			for j := start; j < end; j++ {
				writeLine(j)
			}
		} else {
			for j := i; j <= end; j++ {
				writeLine(j)
			}
		}
		i = end + 1
	}
	return out.String()
}

func htmlCommentBody(line string) string {
	body, ok := strings.CutPrefix(strings.TrimSpace(line), "<!--")
	if !ok {
		return ""
	}
	body, ok = strings.CutSuffix(body, "-->")
	if !ok {
		return ""
	}
	return strings.TrimSpace(body)
}

func isRawBlockMarker(line string) bool {
	inner := htmlCommentBody(line)
	return inner == "thinkly:raw-block" || inner == "goose-note:raw-block"
}

func parseFenceMax3(line string) (marker byte, width int, info string, ok bool) {
	body := strings.TrimLeft(line, " ")
	if len(line)-len(body) > 3 {
		return 0, 0, "", false
	}
	return parseFenceBody(body)
}

func parseFenceAnyIndent(line string) (indentCols, indentBytes int, marker byte, width int, info string, ok bool) {
	cols, body := leadingColumns(line)
	indentBytes = len(line) - len(body)
	m, w, inf, ok := parseFenceBody(body)
	if !ok {
		return 0, 0, 0, 0, "", false
	}
	return cols, indentBytes, m, w, inf, true
}

func parseFenceBody(body string) (marker byte, width int, info string, ok bool) {
	if strings.TrimSpace(body) == "$$" {
		return '$', 2, "math", true
	}
	if len(body) == 0 {
		return 0, 0, "", false
	}
	m := body[0]
	if m != '`' && m != '~' {
		return 0, 0, "", false
	}
	w := 0
	for w < len(body) && body[w] == m {
		w++
	}
	if w < 3 {
		return 0, 0, "", false
	}
	inf := strings.TrimSpace(body[w:])
	if m == '`' && strings.ContainsRune(inf, '`') {
		return 0, 0, "", false
	}
	return m, w, inf, true
}

func closesFenceMax3(line string, marker byte, width int) bool {
	body := strings.TrimLeft(line, " ")
	if len(line)-len(body) > 3 {
		return false
	}
	return closesFenceBody(body, marker, width)
}

func closesFenceAnyIndent(line string, marker byte, width int) bool {
	_, body := leadingColumns(line)
	return closesFenceBody(body, marker, width)
}

func closesFenceBody(body string, marker byte, width int) bool {
	if marker == '$' {
		return strings.TrimSpace(body) == "$$"
	}
	count := 0
	for count < len(body) && body[count] == marker {
		count++
	}
	if count < width {
		return false
	}
	return strings.TrimSpace(body[count:]) == ""
}

func parseInlineMathBlock(line string) (int, string, bool) {
	indent, body := leadingColumns(line)
	trimmed := strings.TrimRight(body, " \t")
	if strings.HasPrefix(trimmed, "$$") && strings.HasSuffix(trimmed, "$$") && len(trimmed) > 4 {
		inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
		if !strings.Contains(inner, "$$") {
			return indent, inner, true
		}
	}
	return 0, "", false
}

func isHTMLHR(body string) bool {
	b := strings.TrimSpace(body)
	return strings.EqualFold(b, "<hr>") || strings.EqualFold(b, "<hr/>") || strings.EqualFold(b, "<hr />")
}

func isThematicBreak(line string) bool {
	body := strings.TrimLeft(line, " ")
	if len(line)-len(body) > 3 {
		return false
	}
	if isHTMLHR(body) {
		return true
	}
	var ch byte
	count := 0
	for i := 0; i < len(body); i++ {
		b := body[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			continue
		}
		if b != '-' && b != '*' && b != '_' {
			return false
		}
		if ch == 0 {
			ch = b
		} else if ch != b {
			return false
		}
		count++
	}
	return count >= 3
}

func isEmptyBlockComment(line string) bool {
	s := strings.TrimSpace(line)
	return s == "<!-- thinkly:empty-block=paragraph -->" || s == "<!-- goose-note:empty-block=paragraph -->"
}

func classifyHeading(line string) (model.BlockKind, string, bool) {
	body := strings.TrimLeft(line, " ")
	if len(line)-len(body) > 3 {
		return 0, "", false
	}
	hashes := 0
	for hashes < len(body) && body[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 {
		return 0, "", false
	}
	after := body[hashes:]
	if after != "" && after[0] != ' ' && after[0] != '\t' {
		return 0, "", false
	}
	text := strings.TrimLeft(after, " \t")
	if strings.HasSuffix(text, "#") {
		stripped := strings.TrimRight(text, "#")
		if stripped == "" || strings.HasSuffix(stripped, " ") || strings.HasSuffix(stripped, "\t") {
			text = strings.TrimRight(stripped, " \t")
		}
	}
	return model.HeadingKind(hashes), text, true
}

func parseAlertTag(line string) (model.CalloutKind, bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "[!") || !strings.HasSuffix(s, "]") {
		return "", false
	}
	tag := strings.ToUpper(strings.TrimSpace(s[2 : len(s)-1]))
	switch tag {
	case "NOTE":
		return model.CalloutNote, true
	case "TIP":
		return model.CalloutTip, true
	case "IMPORTANT":
		return model.CalloutImportant, true
	case "WARNING":
		return model.CalloutWarning, true
	case "CAUTION":
		return model.CalloutCaution, true
	}
	return "", false
}

// collectRefDefs extracts `[label]: url "title"` definitions that are referenced in source.
func collectRefDefs(src string) (map[string]refDef, map[string]bool) {
	return collectRefDefsFromLines(src, nil)
}

func collectCandidateRefDefsFromLines(src string, lines []string) map[string]refDef {
	if !strings.Contains(src, "]:") {
		return nil
	}
	if lines == nil {
		lines = splitLinesInclusive(src)
	}
	defs := make(map[string]refDef)
	inFence := false
	var fc byte
	var fl int
	for i := 0; i < len(lines); i++ {
		line := trimLineEnding(lines[i])
		if i == 0 {
			if _, count, ok := parseFrontmatter(lines); ok {
				i += count - 1
				continue
			}
		}
		if inFence {
			if closesFenceAnyIndent(line, fc, fl) {
				inFence = false
			}
			continue
		}
		if _, _, m, w, _, ok := parseFenceAnyIndent(line); ok {
			inFence = true
			fc = m
			fl = w
			continue
		}
		if count, ok := rawHTMLLineCount(lines[i:]); ok {
			i += count - 1
			continue
		}
		if _, count, ok := parseMultiLineHTMLAnchorBlock(lines[i:], nil, nil); ok && count > 0 {
			i += count - 1
			continue
		}
		if _, ok := openHTMLProseTag(line); ok {
			if count := htmlProseLineCount(lines[i:]); count > 0 {
				i += count - 1
				continue
			}
		}
		if lowerTrim := strings.ToLower(strings.TrimLeft(line, " \t")); strings.HasPrefix(lowerTrim, "<table") {
			if count := htmlTableLineCount(lines[i:]); count > 0 {
				i += count - 1
				continue
			}
		} else if strings.HasPrefix(lowerTrim, "<ul") || strings.HasPrefix(lowerTrim, "<ol") {
			if count := htmlListLineCount(lines[i:]); count > 0 {
				i += count - 1
				continue
			}
		}
		if firstTrim := strings.TrimLeft(line, " \t"); strings.HasPrefix(firstTrim, ":::") && strings.TrimSpace(firstTrim) != ":::" {
			if _, count, ok := parseCustomContainerBlock(lines[i:], nil, nil); ok && count > 0 {
				i += count - 1
				continue
			}
		}
		if isPipeCandidate(lines, i) {
			hdrCols := splitPipeCells(trimLineEnding(lines[i]))
			delimCols := splitPipeCells(trimLineEnding(lines[i+1]))
			if len(hdrCols) > 0 && len(hdrCols) <= maxParsedTableCells && len(hdrCols) == len(delimCols) {
				end := i + 2
				for end < len(lines) && isPipeTableRowLine(trimLineEnding(lines[end])) {
					end++
				}
				i = end - 1
				continue
			}
		}
		if _, ok := classifyListMarker(line); ok {
			if _, count, okL := parseListItem(lines[i:], nil, nil, 1, 0); okL && count > 0 {
				i += count - 1
				continue
			}
		}
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) <= 3 && len(trimmed) > 0 && trimmed[0] == '[' && !strings.HasPrefix(trimmed, "[^") {
			if label, def, consumed, ok := parseRefDefLines(lines[i:]); ok {
				if _, exists := defs[label]; !exists {
					defs[label] = def
				}
				i += consumed - 1
			}
		}
	}
	if len(defs) == 0 {
		return nil
	}
	return defs
}

// parseBlocksAndRefDefs parses blocks and resolves link reference definitions using the
// real block and inline parsers as the single source of truth, so block boundaries (e.g.
// headings/tables/fences) and inline literals (code, math, HTML tags, bare URLs, autolinks,
// inline link destinations/titles) never diverge between usage detection and parsing.
func parseBlocksAndRefDefs(src string, lines []string, collectHidden bool) ([]model.Block, map[string]refDef, map[string]bool, []int) {
	if lines == nil {
		lines = splitLinesInclusive(src)
	}
	allDefs := collectCandidateRefDefsFromLines(src, lines)
	if len(allDefs) == 0 {
		return parseBlocksWithLinesAt(lines, nil, nil, nil, nil, 1, 0, nil, true), nil, nil, nil
	}
	return parseBlocksWithCandidateRefDefs(lines, allDefs, collectHidden)
}

func parseBlocksWithCandidateRefDefs(lines []string, allDefs map[string]refDef, collectHidden bool) ([]model.Block, map[string]refDef, map[string]bool, []int) {
	hideAll := make(map[string]bool, len(allDefs))
	for k := range allDefs {
		hideAll[k] = true
	}
	used := make(map[string]bool)
	consumed := make(map[string]bool)
	var hidden []int
	var hiddenPtr *[]int
	if collectHidden {
		hiddenPtr = &hidden
	}
	blocks := parseBlocksWithLinesAt(lines, allDefs, hideAll, used, consumed, 1, 0, hiddenPtr, true)
	for k := range used {
		if !consumed[k] {
			delete(used, k)
		}
	}
	if len(used) == 0 {
		return parseBlocksWithLinesAt(lines, nil, nil, nil, nil, 1, 0, nil, true), nil, nil, nil
	}
	if len(used) == len(allDefs) {
		return blocks, allDefs, used, hidden
	}
	for k := range allDefs {
		if !used[k] {
			delete(allDefs, k)
		}
	}
	hidden = nil
	blocks = parseBlocksWithLinesAt(lines, allDefs, used, nil, nil, 1, 0, hiddenPtr, true)
	return blocks, allDefs, used, hidden
}

func collectRefDefsFromLines(src string, lines []string) (map[string]refDef, map[string]bool) {
	if !strings.Contains(src, "]:") {
		return nil, nil
	}
	if lines == nil {
		lines = splitLinesInclusive(src)
	}
	allDefs := collectCandidateRefDefsFromLines(src, lines)
	if len(allDefs) == 0 {
		return nil, nil
	}
	_, defs, used, _ := parseBlocksWithCandidateRefDefs(lines, allDefs, false)
	return defs, used
}

// LinkReferenceLines gives the labels available for inline links and the
// 1-based source lines the note parser consumes as definitions.
func LinkReferenceLines(src string) (labels map[string]bool, hidden []int) {
	if !strings.Contains(src, "]:") {
		return nil, nil
	}
	var originalLines []int
	cleaned := strings.TrimPrefix(decodeRawBlockGuardWithLines(src, &originalLines), "\uFEFF")
	lines := splitLinesInclusive(cleaned)
	allDefs := collectCandidateRefDefsFromLines(cleaned, lines)
	if len(allDefs) == 0 {
		return nil, nil
	}
	_, defs, used, hidden := parseBlocksWithCandidateRefDefs(lines, allDefs, true)
	if len(used) == 0 {
		return nil, nil
	}
	labels = make(map[string]bool, len(defs))
	for label := range defs {
		labels[label] = true
	}
	if len(originalLines) > 0 {
		for i, line := range hidden {
			hidden[i] = originalLines[line-1]
		}
	}
	return labels, hidden
}

func parseRefDefLines(lines []string) (label string, def refDef, count int, ok bool) {
	if len(lines) == 0 {
		return "", refDef{}, 0, false
	}
	first := strings.TrimLeft(trimLineEnding(lines[0]), " ")
	if len(trimLineEnding(lines[0]))-len(first) > 3 || !strings.HasPrefix(first, "[") || strings.HasPrefix(first, "[^") {
		return "", refDef{}, 0, false
	}
	closeIdx := findUnescapedByte(first[1:], ']')
	if closeIdx <= 0 {
		return "", refDef{}, 0, false
	}
	afterLabel := first[1+closeIdx+1:]
	if !strings.HasPrefix(afterLabel, ":") {
		return "", refDef{}, 0, false
	}
	rawLabel := first[1 : 1+closeIdx]
	norm := normRefLabel(rawLabel)
	if norm == "" {
		return "", refDef{}, 0, false
	}
	rest := strings.TrimSpace(afterLabel[1:])
	consumed := 1
	if rest == "" && len(lines) > 1 {
		next := strings.TrimSpace(trimLineEnding(lines[1]))
		if next != "" {
			rest = next
			consumed = 2
		}
	}
	if rest == "" {
		return "", refDef{}, 0, false
	}
	var dest string
	var tail string
	if strings.HasPrefix(rest, "<") {
		end := strings.IndexByte(rest[1:], '>')
		if end < 0 {
			return "", refDef{}, 0, false
		}
		dest = unescapeLinkText(rest[1 : 1+end])
		tail = strings.TrimSpace(rest[1+end+1:])
	} else {
		sp := strings.IndexAny(rest, " \t")
		if sp < 0 {
			dest = unescapeLinkText(rest)
		} else {
			dest = unescapeLinkText(rest[:sp])
			tail = strings.TrimSpace(rest[sp:])
		}
	}
	if dest == "" {
		return "", refDef{}, 0, false
	}
	// A title may occupy the line after the URL. Only consume a complete
	// title, leaving blank lines, indented code and trailing prose alone.
	if tail == "" && consumed < len(lines) {
		line := strings.TrimRight(trimLineEnding(lines[consumed]), " \t")
		next := strings.TrimLeft(line, " ")
		if len(line)-len(next) <= 3 && len(next) >= 2 {
			close := next[0]
			if close == '(' {
				close = ')'
			}
			if (next[0] == '"' || next[0] == '\'' || next[0] == '(') &&
				findUnescapedByte(next[1:], close) == len(next)-2 {
				tail = next
				consumed++
			}
		}
	}
	var title string
	if tail != "" {
		if len(tail) >= 2 && ((tail[0] == '"' && tail[len(tail)-1] == '"') || (tail[0] == '\'' && tail[len(tail)-1] == '\'') || (tail[0] == '(' && tail[len(tail)-1] == ')')) {
			title = tail[1 : len(tail)-1]
		} else {
			return "", refDef{}, 0, false
		}
	}
	return norm, refDef{label: rawLabel, dest: unescapeMarkdownEntities(dest), title: unescapeMarkdownEntities(unescapeLinkText(title))}, consumed, true
}

func consumedRefDefLines(lines []string, used map[string]bool, consumedOut map[string]bool) int {
	if len(used) == 0 {
		return 0
	}
	label, _, count, ok := parseRefDefLines(lines)
	if ok && used[label] {
		if consumedOut != nil {
			consumedOut[label] = true
		}
		return count
	}
	return 0
}

// Frontmatter parsing: leading `---` ... `---` YAML block.
func isFrontmatterOpen(line string) bool {
	l := strings.TrimPrefix(trimLineEnding(line), "\uFEFF")
	return strings.TrimRight(l, " \t") == "---"
}

func isFrontmatterClose(line string) bool {
	return strings.TrimRight(trimLineEnding(line), " \t") == "---"
}

func hasYAMLKey(trimmed string) bool {
	if len(trimmed) > 0 && (trimmed[0] == '"' || trimmed[0] == '\'') {
		q := trimmed[0]
		escaped := false
		for i := 1; i < len(trimmed); i++ {
			if q == '"' && trimmed[i] == '\\' && !escaped {
				escaped = true
				continue
			}
			if trimmed[i] == q && !escaped {
				rest := strings.TrimLeft(trimmed[i+1:], " \t")
				return strings.HasPrefix(rest, ":") && (len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t')
			}
			escaped = false
		}
		return false
	}
	if strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "`") || strings.HasPrefix(trimmed, "|") {
		return false
	}
	digits := 0
	for digits < len(trimmed) && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits < len(trimmed) && (trimmed[digits] == '.' || trimmed[digits] == ')') {
		return false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] == ':' {
			rest := trimmed[i:]
			if len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t' {
				return true
			}
		}
	}
	return false
}

func looksLikeFrontmatter(inner []string) bool {
	allEmpty := true
	hasBlank := false
	hasConstruct := false
	for _, raw := range inner {
		l := trimLineEnding(raw)
		if strings.TrimSpace(l) == "" {
			hasBlank = true
			continue
		}
		allEmpty = false
		if _, _, _, ok := parseFenceMax3(l); ok {
			return false
		}
		trimmed := strings.TrimLeft(l, " \t")
		if strings.HasPrefix(trimmed, "#") || len(l) > len(trimmed) {
			continue
		}
		construct := trimmed == "-" || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "-\t") ||
			strings.ContainsRune("%{}[]&*?", rune(trimmed[0])) || hasYAMLKey(trimmed)
		if !construct {
			return false
		}
		hasConstruct = true
	}
	if allEmpty {
		return true
	}
	return hasConstruct || !hasBlank
}

func parseFrontmatter(lines []string) (model.Block, int, bool) {
	if len(lines) < 2 || !isFrontmatterOpen(lines[0]) {
		return model.Block{}, 0, false
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if isFrontmatterClose(lines[i]) {
			end = i
			break
		}
	}
	if end < 0 || !looksLikeFrontmatter(lines[1:end]) {
		return model.Block{}, 0, false
	}
	rawAll := strings.Join(lines[:end+1], "")
	body := strings.Join(lines[1:end], "")
	body = trimLineEnding(body)
	return model.Block{
		ID:          model.NewBlockID(),
		Kind:        model.BlockCode,
		Language:    "yaml-frontmatter",
		Code:        body,
		CleanSource: rawAll,
	}, end + 1, true
}

// Image metadata & image block parsing.
type imageMeta struct {
	width float32
	align model.ImageAlign
	crop  model.ImageCrop
}

type tableCellTint struct {
	row, col int
	tint     model.TableTint
}

type tableCellAlign struct {
	row, col int
	align    model.ColAlign
}

type tableMeta struct {
	noHeaderRow bool
	headerCol   bool
	widths      []float32
	colTints    []model.TableTint
	rowTints    []model.TableTint
	cellTints   []tableCellTint
	rowAligns   []model.ColAlign
	cellAligns  []tableCellAlign
}

func parseTableTintName(raw string) model.TableTint {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "slate":
		return model.TableTintSlate
	case "ocean":
		return model.TableTintOcean
	case "emerald":
		return model.TableTintEmerald
	case "amber":
		return model.TableTintAmber
	case "rose":
		return model.TableTintRose
	default:
		return model.TableTintNone
	}
}

func parseTableTints(raw string) []model.TableTint {
	parts := strings.Split(raw, ",")
	out := make([]model.TableTint, len(parts))
	for i, p := range parts {
		out[i] = parseTableTintName(p)
	}
	return out
}

func parseTableCellTints(raw string) []tableCellTint {
	var out []tableCellTint
	for _, item := range strings.Split(raw, ",") {
		coord, val, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok {
			continue
		}
		rStr, cStr, ok := strings.Cut(coord, ":")
		if !ok {
			continue
		}
		r, errR := strconv.Atoi(strings.TrimSpace(rStr))
		c, errC := strconv.Atoi(strings.TrimSpace(cStr))
		if errR != nil || errC != nil || r < 0 || c < 0 {
			continue
		}
		out = append(out, tableCellTint{row: r, col: c, tint: parseTableTintName(val)})
	}
	return out
}

func parseTableAligns(raw string) []model.ColAlign {
	parts := strings.Split(raw, ",")
	out := make([]model.ColAlign, len(parts))
	for i, p := range parts {
		out[i] = parseColAlign(p)
	}
	return out
}

func parseTableCellAligns(raw string) []tableCellAlign {
	var out []tableCellAlign
	for _, item := range strings.Split(raw, ",") {
		coord, val, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok {
			continue
		}
		rStr, cStr, ok := strings.Cut(coord, ":")
		if !ok {
			continue
		}
		r, errR := strconv.Atoi(strings.TrimSpace(rStr))
		c, errC := strconv.Atoi(strings.TrimSpace(cStr))
		if errR != nil || errC != nil || r < 0 || c < 0 {
			continue
		}
		if a := parseColAlign(val); a != model.ColAlignNone {
			out = append(out, tableCellAlign{row: r, col: c, align: a})
		}
	}
	return out
}

func parseTableMetaComment(line string) (tableMeta, bool) {
	inner := htmlCommentBody(line)
	if !strings.HasPrefix(inner, "thinkly:table") {
		return tableMeta{}, false
	}
	rest := strings.TrimSpace(inner[len("thinkly:table"):])
	var meta tableMeta
	for _, field := range strings.Fields(rest) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch strings.ToLower(k) {
		case "header":
			if v == "0" || strings.EqualFold(v, "false") {
				meta.noHeaderRow = true
			}
		case "headercol":
			if v == "1" || strings.EqualFold(v, "true") {
				meta.headerCol = true
			}
		case "widths":
			parts := strings.Split(v, ",")
			ws := make([]float32, len(parts))
			for idx, p := range parts {
				p = strings.TrimSuffix(strings.TrimSpace(p), "px")
				if f, err := strconv.ParseFloat(p, 32); err == nil && f > 0 {
					ws[idx] = float32(f)
				}
			}
			meta.widths = ws
		case "coltints":
			meta.colTints = parseTableTints(v)
		case "rowtints":
			meta.rowTints = parseTableTints(v)
		case "celltints":
			meta.cellTints = parseTableCellTints(v)
		case "rowaligns":
			meta.rowAligns = parseTableAligns(v)
		case "cellaligns":
			meta.cellAligns = parseTableCellAligns(v)
		}
	}
	return meta, true
}

func applyTableMeta(td *model.TableData, meta tableMeta) {
	if td == nil {
		return
	}
	if meta.noHeaderRow {
		td.NoHeaderRow = true
	}
	if meta.headerCol {
		td.HeaderCol = true
	}
	if len(meta.widths) > 0 {
		td.Widths = meta.widths
	}
	// Apply legacy/compact tints in order: column -> row -> per-cell override.
	for c, ct := range meta.colTints {
		if ct == model.TableTintNone {
			continue
		}
		for r := range td.Rows {
			if c < len(td.Rows[r]) {
				td.Rows[r][c].Tint = ct
			}
		}
	}
	for r, rt := range meta.rowTints {
		if rt == model.TableTintNone || r >= len(td.Rows) {
			continue
		}
		for c := range td.Rows[r] {
			td.Rows[r][c].Tint = rt
		}
	}
	for _, ct := range meta.cellTints {
		if ct.row < len(td.Rows) && ct.col < len(td.Rows[ct.row]) {
			td.Rows[ct.row][ct.col].Tint = ct.tint
		}
	}
	// Apply alignment overrides in order: row -> per-cell override, then strip redundant ones.
	for r, ra := range meta.rowAligns {
		if ra == model.ColAlignNone || r >= len(td.Rows) {
			continue
		}
		for c := range td.Rows[r] {
			td.Rows[r][c].Align = ra
		}
	}
	for _, ca := range meta.cellAligns {
		if ca.row < len(td.Rows) && ca.col < len(td.Rows[ca.row]) {
			td.Rows[ca.row][ca.col].Align = ca.align
		}
	}
	for r := range td.Rows {
		for c := range td.Rows[r] {
			if td.Rows[r][c].Align != model.ColAlignNone && td.Rows[r][c].Align == td.ColBaseAlign(c) {
				td.Rows[r][c].Align = model.ColAlignNone
			}
		}
	}
}

func parseImageMetaComment(line string) (imageMeta, bool) {
	inner := htmlCommentBody(line)
	var rest string
	switch {
	case strings.HasPrefix(inner, "thinkly:image"):
		rest = strings.TrimSpace(inner[len("thinkly:image"):])
	case strings.HasPrefix(inner, "image:"):
		rest = strings.TrimSpace(inner[len("image:"):])
	default:
		return imageMeta{}, false
	}
	var meta imageMeta
	for _, field := range strings.Fields(rest) {
		k, v, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch strings.ToLower(k) {
		case "width", "w":
			meta.width = parseImageWidth(v)
		case "align":
			meta.align = parseImageAlign(v)
		case "crop":
			meta.crop = parseImageCrop(v)
		}
	}
	return meta, true
}

func parseImageWidth(raw string) float32 {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0
	}
	isPct := strings.HasSuffix(s, "%")
	s = strings.TrimSuffix(s, "%")
	s = strings.TrimSuffix(s, "px")
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 32)
	if err != nil || f <= 0 {
		return 0
	}
	if isPct || f <= 100 {
		if f < 10 {
			return 10
		}
		if f > 100 {
			return 100
		}
		return float32(f)
	}
	// Pixel width on the standard editor column -> percentage 10..100.
	pct := float32(f) / theme.EditorStandardWidth * 100.0
	if pct < 10 {
		pct = 10
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

func parseImageAlign(raw string) model.ImageAlign {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "center":
		return model.ImageAlignCenter
	case "right":
		return model.ImageAlignRight
	case "left":
		return model.ImageAlignLeft
	}
	return ""
}

func parseImageCrop(raw string) model.ImageCrop {
	parts := strings.Split(raw, ",")
	if len(parts) != 4 {
		return model.ImageCrop{}
	}
	var vals [4]float32
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 32)
		if err != nil {
			return model.ImageCrop{}
		}
		vals[i] = float32(f)
	}
	return model.ImageCrop{Top: vals[0], Right: vals[1], Bottom: vals[2], Left: vals[3]}
}

func parseImageLineWithDefs(line string, defs map[string]refDef, used map[string]bool) (model.Block, bool) {
	if b, ok := parseImageLine(line); ok {
		return b, true
	}
	if len(defs) == 0 {
		return model.Block{}, false
	}
	s := strings.TrimSpace(line)
	if strings.ContainsRune(s, '\n') {
		return model.Block{}, false
	}
	if strings.HasPrefix(s, "[![") {
		return parseLinkedImageLineWithDefs(s, defs, used)
	}
	if !strings.HasPrefix(s, "![") {
		return model.Block{}, false
	}
	st := newInlineScanState(s)
	alt, dest, title, refKey, consumed, ok := tryParseLinkOrImageWithTitleRefAt(st, 1, defs, true)
	if !ok || refKey == "" || 1+consumed != len(s) || dest == "" {
		return model.Block{}, false
	}
	if used != nil {
		used[refKey] = true
	}
	return model.Block{
		ID:         model.NewBlockID(),
		Kind:       model.BlockImage,
		ImageSrc:   dest,
		ImageAlt:   plainImageAltFromMarkdown(alt),
		ImageTitle: title,
		ImageRef:   refKey,
		ImageAlign: model.ImageAlignLeft,
	}, true
}

func parseLinkedImageLineWithDefs(s string, defs map[string]refDef, used map[string]bool) (model.Block, bool) {
	if !strings.HasPrefix(s, "[![") || strings.ContainsRune(s, '\n') {
		return model.Block{}, false
	}
	st := newInlineScanState(s)
	label, linkDest, _, linkRefKey, consumed, ok := tryParseLinkOrImageWithTitleRefAt(st, 0, defs, false)
	if !ok || consumed != len(s) || linkDest == "" {
		return model.Block{}, false
	}
	inner := strings.TrimSpace(label)
	if !strings.HasPrefix(inner, "![") {
		return model.Block{}, false
	}
	var innerUsed map[string]bool
	if used != nil {
		innerUsed = make(map[string]bool, 1)
	}
	img, imgOK := parseImageLineWithDefs(inner, defs, innerUsed)
	if !imgOK {
		return model.Block{}, false
	}
	if used != nil {
		if linkRefKey != "" {
			used[linkRefKey] = true
		}
		for k := range innerUsed {
			used[k] = true
		}
	}
	return img, true
}

func parseImageLine(line string) (model.Block, bool) {
	s := strings.TrimSpace(line)
	if s == "" || strings.ContainsRune(s, '\n') {
		return model.Block{}, false
	}
	if strings.HasPrefix(s, "<") {
		return parseHTMLImageLine(s)
	}
	if strings.HasPrefix(s, "[![") && strings.HasSuffix(s, ")") {
		return parseLinkedImageLineWithDefs(s, nil, nil)
	}
	if !strings.HasPrefix(s, "![") || !strings.HasSuffix(s, ")") {
		return model.Block{}, false
	}
	st := newInlineScanState(s)
	alt, dest, title, _, consumed, ok := tryParseLinkOrImageWithTitleRefAt(st, 1, nil, true)
	if !ok || 1+consumed != len(s) || dest == "" {
		return model.Block{}, false
	}
	return model.Block{
		ID:         model.NewBlockID(),
		Kind:       model.BlockImage,
		ImageSrc:   dest,
		ImageAlt:   plainImageAltFromMarkdown(alt),
		ImageTitle: title,
		ImageAlign: model.ImageAlignLeft,
	}, true
}

func plainImageAltFromMarkdown(alt string) string {
	if alt == "" {
		return ""
	}
	inner := parseInlineWithDefs(alt, nil)
	return model.PlainTextOfSpans(inner)
}

func parseHTMLImageLine(s string) (model.Block, bool) {
	rest := strings.TrimSpace(s)
	align := model.ImageAlignLeft
	var closings []string

	// Unwrap common single-image HTML containers (<p>, <div>, <center>, <figure>, <a>, <picture>).
	for depth := 0; depth < 5; depth++ {
		name, attrs, closed, empty, consumed, ok := parseTagRaw(rest)
		if !ok || closed {
			return model.Block{}, false
		}
		switch name {
		case "p", "div", "figure":
			if empty {
				return model.Block{}, false
			}
			if align == model.ImageAlignLeft {
				if a := attrVal(attrs, "align"); a != "" {
					if parsed := parseImageAlign(a); parsed != "" {
						align = parsed
					}
				} else if ta := cssProp(attrs, "text-align"); ta != "" {
					if parsed := parseImageAlign(ta); parsed != "" {
						align = parsed
					}
				}
			}
			closings = append(closings, "</"+name+">")
			rest = strings.TrimSpace(rest[consumed:])
			continue
		case "center":
			if empty {
				return model.Block{}, false
			}
			if align == model.ImageAlignLeft {
				align = model.ImageAlignCenter
			}
			closings = append(closings, "</center>")
			rest = strings.TrimSpace(rest[consumed:])
			continue
		case "a":
			if empty {
				return model.Block{}, false
			}
			closings = append(closings, "</a>")
			rest = strings.TrimSpace(rest[consumed:])
			continue
		case "picture":
			if empty {
				return model.Block{}, false
			}
			closings = append(closings, "</picture>")
			rest = strings.TrimSpace(rest[consumed:])
			// Skip zero or more <source ...> children inside <picture>.
			for {
				sn, _, sClosed, _, sConsumed, sOK := parseTagRaw(rest)
				if !sOK || sClosed || sn != "source" {
					break
				}
				rest = strings.TrimSpace(rest[sConsumed:])
			}
			continue
		}

		if name != "img" && name != "video" {
			return model.Block{}, false
		}
		rest = strings.TrimSpace(rest[consumed:])
		if name == "video" {
			if len(closings) > 0 {
				endVideo := indexHTMLMarker(rest, "</video>")
				if endVideo < 0 {
					return model.Block{}, false
				}
				rest = strings.TrimSpace(rest[endVideo+len("</video>"):])
			} else if strings.EqualFold(rest, "</video>") {
				rest = ""
			} else if rest != "" {
				return model.Block{}, false
			}
		}
		for i := len(closings) - 1; i >= 0; i-- {
			want := closings[i]
			if len(rest) < len(want) || !strings.EqualFold(rest[:len(want)], want) {
				return model.Block{}, false
			}
			rest = strings.TrimSpace(rest[len(want):])
		}
		if rest != "" {
			return model.Block{}, false
		}
		src := strings.TrimSpace(attrVal(attrs, "src"))
		if src == "" {
			return model.Block{}, false
		}
		var poster string
		if name == "video" {
			poster = strings.TrimSpace(attrVal(attrs, "poster"))
		}
		alt := attrVal(attrs, "alt")
		if alt == "" && name == "video" {
			alt = attrVal(attrs, "title")
		}
		w := parseImageWidth(attrVal(attrs, "width"))
		if w == 0 {
			if sw := cssProp(attrs, "width"); sw != "" {
				w = parseImageWidth(sw)
			}
		}
		if align == model.ImageAlignLeft {
			if a := attrVal(attrs, "align"); a != "" {
				if parsed := parseImageAlign(a); parsed != "" {
					align = parsed
				}
			}
		}
		crop := parseImageCrop(attrVal(attrs, "data-crop"))
		return model.Block{
			ID:          model.NewBlockID(),
			Kind:        model.BlockImage,
			ImageSrc:    src,
			ImageAlt:    alt,
			ImageTitle:  attrVal(attrs, "title"),
			ImageWidth:  w,
			ImageAlign:  align,
			ImageCrop:   crop,
			ImagePoster: poster,
		}, true
	}
	return model.Block{}, false
}

// parseMultiLineHTMLImageBlock parses multi-line single-image HTML wrappers such as
// <p align="center">\n  <img ...>\n</p> or <picture>\n  <source ...>\n  <img ...>\n</picture>.
func parseMultiLineHTMLImageBlock(lines []string) (model.Block, int, bool) {
	if len(lines) < 2 {
		return model.Block{}, 0, false
	}
	first := trimLineEnding(lines[0])
	body := strings.TrimLeft(first, " ")
	if len(first)-len(body) > 3 || !strings.HasPrefix(body, "<") {
		return model.Block{}, 0, false
	}
	name, _, closed, empty, _, ok := parseTagRaw(body)
	if !ok || closed || empty {
		return model.Block{}, 0, false
	}
	switch name {
	case "p", "div", "center", "figure", "picture", "a":
	default:
		return model.Block{}, 0, false
	}
	openNeedle := "<" + name
	closeNeedle := "</" + name + ">"
	limit := min(len(lines), 32)
	depth := 0
	end := -1
	for j := 0; j < limit; j++ {
		ln := trimLineEnding(lines[j])
		if j > 0 && strings.TrimSpace(ln) == "" {
			break
		}
		rest := strings.ToLower(ln)
		for len(rest) > 0 {
			at := strings.IndexByte(rest, '<')
			if at < 0 {
				break
			}
			rest = rest[at:]
			if strings.HasPrefix(rest, closeNeedle) {
				depth--
				rest = rest[len(closeNeedle):]
				if depth <= 0 {
					end = j + 1
					break
				}
			} else if strings.HasPrefix(rest, openNeedle) && len(rest) > len(openNeedle) {
				c := rest[len(openNeedle)]
				if c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
					beforeGt, _, _ := strings.Cut(rest[len(openNeedle):], ">")
					if !strings.HasSuffix(beforeGt, "/") {
						depth++
					}
					rest = rest[len(openNeedle):]
				} else {
					rest = rest[1:]
				}
			} else {
				rest = rest[1:]
			}
		}
		if end > 0 {
			break
		}
	}
	if end < 2 {
		return model.Block{}, 0, false
	}
	var joined strings.Builder
	for j := 0; j < end; j++ {
		part := strings.TrimSpace(trimLineEnding(lines[j]))
		if part == "" {
			continue
		}
		if joined.Len() > 0 && !strings.HasSuffix(joined.String(), ">") && !strings.HasPrefix(part, "<") {
			joined.WriteByte(' ')
		}
		joined.WriteString(part)
	}
	img, ok := parseHTMLImageLine(joined.String())
	if !ok {
		return model.Block{}, 0, false
	}
	img.CleanSource = strings.Join(lines[:end], "")
	return img, end, true
}

// List marker classification.
type listMarker struct {
	kind        model.BlockKind
	checked     bool
	indent      int
	markerWidth int
	start       int
	body        string
}

func classifyListMarker(line string) (listMarker, bool) {
	if isThematicBreak(line) {
		return listMarker{}, false
	}
	indent, body := leadingColumns(line)
	for _, tc := range []struct {
		prefix  string
		checked bool
	}{
		{"- [ ] ", false}, {"- [x] ", true}, {"- [X] ", true},
		{"+ [ ] ", false}, {"+ [x] ", true}, {"+ [X] ", true},
		{"* [ ] ", false}, {"* [x] ", true}, {"* [X] ", true},
	} {
		if strings.HasPrefix(body, tc.prefix) {
			return listMarker{
				kind:        model.BlockTodo,
				checked:     tc.checked,
				indent:      indent,
				markerWidth: 2,
				body:        body[len(tc.prefix):],
			}, true
		}
	}
	trimmedEnd := strings.TrimRight(body, " \t")
	for _, tc := range []struct {
		exact   string
		checked bool
	}{
		{"- [ ]", false}, {"- [x]", true}, {"- [X]", true},
		{"+ [ ]", false}, {"+ [x]", true}, {"+ [X]", true},
		{"* [ ]", false}, {"* [x]", true}, {"* [X]", true},
	} {
		if trimmedEnd == tc.exact {
			return listMarker{
				kind:        model.BlockTodo,
				checked:     tc.checked,
				indent:      indent,
				markerWidth: 2,
				body:        "",
			}, true
		}
	}
	for _, p := range []string{"- ", "+ ", "* ", "-\t", "+\t", "*\t"} {
		if strings.HasPrefix(body, p) {
			return listMarker{
				kind:        model.BlockBullet,
				indent:      indent,
				markerWidth: 2,
				body:        body[len(p):],
			}, true
		}
	}
	if body == "-" || body == "+" || body == "*" {
		return listMarker{
			kind:        model.BlockBullet,
			indent:      indent,
			markerWidth: 2,
			body:        "",
		}, true
	}
	digits := 0
	for digits < len(body) && body[digits] >= '0' && body[digits] <= '9' {
		digits++
	}
	if digits >= 1 && digits <= 9 {
		rest := body[digits:]
		startNum, err := strconv.Atoi(body[:digits])
		if err == nil {
			for _, sep := range []string{". ", ") ", ".\t", ")\t"} {
				if strings.HasPrefix(rest, sep) {
					return listMarker{
						kind:        model.BlockNumbered,
						indent:      indent,
						markerWidth: digits + 2,
						start:       startNum,
						body:        rest[len(sep):],
					}, true
				}
			}
			if rest == "." || rest == ")" {
				return listMarker{
					kind:        model.BlockNumbered,
					indent:      indent,
					markerWidth: digits + 2,
					start:       startNum,
					body:        "",
				}, true
			}
		}
	}
	return listMarker{}, false
}

func isPipeDelimiterLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.ContainsRune(trimmed, '-') || !strings.ContainsRune(trimmed, '|') {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		switch trimmed[i] {
		case ' ', '\t', '-', ':', '|':
		default:
			return false
		}
	}
	return true
}

func isPipeCandidate(lines []string, idx int) bool {
	if idx+1 >= len(lines) {
		return false
	}
	line := trimLineEnding(lines[idx])
	if !strings.ContainsRune(line, '|') {
		return false
	}
	next := trimLineEnding(lines[idx+1])
	trimmed := strings.TrimSpace(next)
	if !strings.ContainsRune(trimmed, '-') {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		switch trimmed[i] {
		case ' ', '\t', '-', ':', '|':
		default:
			return false
		}
	}
	return true
}

func trimTableCellSpace(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return r != '\u0085' && unicode.IsSpace(r)
	})
}

func splitPipeCells(line string) []string {
	return appendPipeCells(nil, line)
}

func appendPipeCells(cells []string, line string) []string {
	walkPipeCells(line, func(_, start, end int) {
		cells = append(cells, trimTableCellSpace(line[start:end]))
	})
	return cells
}

func walkPipeCells(line string, visit func(col, start, end int)) {
	left := strings.TrimLeftFunc(line, unicode.IsSpace)
	start := len(line) - len(left)
	s := strings.TrimRightFunc(left, unicode.IsSpace)
	if s == "" || s == "|" {
		return
	}
	if strings.HasPrefix(s, "|") {
		s = s[1:]
		start++
	}
	if strings.HasSuffix(s, "|") {
		slashes := 0
		for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
			slashes++
		}
		if slashes%2 == 0 {
			s = s[:len(s)-1]
		}
	}
	col := 0
	prev := 0
	escaped := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '|' && !escaped {
			visit(col, start+prev, start+i)
			col++
			prev = i + 1
		}
		escaped = b == '\\' && !escaped
	}
	visit(col, start+prev, start+len(s))
}

const maxParsedTableCells = 100_000

func isPipeTableRowLine(raw string) bool {
	if strings.TrimSpace(raw) == "" || !strings.ContainsRune(raw, '|') {
		return false
	}
	if _, _, _, _, _, isFence := parseFenceAnyIndent(raw); isFence {
		return false
	}
	if isThematicBreak(raw) {
		return false
	}
	if _, _, ok := classifyHeading(raw); ok {
		return false
	}
	if strings.HasPrefix(strings.TrimLeft(raw, " "), ">") {
		return false
	}
	return true
}

func parsePipeTable(lines []string, defs map[string]refDef, usedOut map[string]bool) (model.Block, int, bool) {
	if len(lines) < 2 {
		return model.Block{}, 0, false
	}
	headerRaw := splitPipeCells(trimLineEnding(lines[0]))
	delimRaw := splitPipeCells(trimLineEnding(lines[1]))
	if len(headerRaw) == 0 || len(headerRaw) > maxParsedTableCells || len(headerRaw) != len(delimRaw) {
		return model.Block{}, 0, false
	}
	aligns := make([]model.ColAlign, len(delimRaw))
	for i, d := range delimRaw {
		d = strings.TrimSpace(d)
		if d == "" {
			return model.Block{}, 0, false
		}
		leftColon := strings.HasPrefix(d, ":")
		rightColon := strings.HasSuffix(d, ":")
		core := strings.TrimSuffix(strings.TrimPrefix(d, ":"), ":")
		if len(core) == 0 || strings.Trim(core, "-") != "" {
			return model.Block{}, 0, false
		}
		switch {
		case leftColon && rightColon:
			aligns[i] = model.ColAlignCenter
		case rightColon:
			aligns[i] = model.ColAlignRight
		case leftColon:
			aligns[i] = model.ColAlignLeft
		default:
			aligns[i] = model.ColAlignNone
		}
	}

	cols := len(headerRaw)
	var rows [][]model.TableCell
	makeRow := func(rawCells []string) []model.TableCell {
		cols = max(cols, len(rawCells))
		row := make([]model.TableCell, cols)
		for c, cellStr := range rawCells {
			unesc := strings.ReplaceAll(cellStr, `\|`, "|")
			row[c] = model.TableCell{Spans: parseInlineWithDefsAndUsed(unesc, defs, usedOut)}
		}
		return row
	}

	rows = append(rows, makeRow(headerRaw))
	// Only the parsed spans escape the row. Reuse the header's split buffer
	// and allocate each row with the known width, including missing cells.
	cells := headerRaw
	end := 2
	for end < len(lines) {
		raw := trimLineEnding(lines[end])
		if !isPipeTableRowLine(raw) {
			break
		}
		cells = appendPipeCells(cells[:0], raw)
		if len(rows)+1 > maxParsedTableCells/max(len(cells), cols) {
			source := strings.Join(lines[:end+1], "")
			return model.Block{
				ID: model.NewBlockID(), Kind: model.BlockCode,
				Code: trimLineEnding(source), CleanSource: source,
			}, end + 1, true
		}
		rows = append(rows, makeRow(cells))
		end++
	}

	// Only rows preceding a wider-than-header row can still be short.
	if cols > len(aligns) {
		aligns = append(aligns, make([]model.ColAlign, cols-len(aligns))...)
		for r, row := range rows {
			if len(row) < cols {
				rows[r] = make([]model.TableCell, cols)
				copy(rows[r], row)
			}
		}
	}

	return model.Block{
		ID:   model.NewBlockID(),
		Kind: model.BlockTable,
		Table: &model.TableData{
			Aligns:  aligns,
			Rows:    rows,
			WasHTML: false,
		},
		CleanSource: strings.Join(lines[:end], ""),
	}, end, true
}

func htmlTableLineCount(lines []string) int {
	depth := 0
	for i, line := range lines {
		lower := strings.ToLower(line)
		rest := lower
		for len(rest) > 0 {
			at := strings.IndexByte(rest, '<')
			if at < 0 {
				break
			}
			rest = rest[at:]
			if strings.HasPrefix(rest, "</table>") {
				if depth > 0 {
					depth--
				}
				rest = rest[8:]
				if depth == 0 {
					return i + 1
				}
			} else if strings.HasPrefix(rest, "<table") && len(rest) > 6 && (rest[6] == '>' || rest[6] == '/' || rest[6] == ' ' || rest[6] == '\t') {
				depth++
				rest = rest[6:]
			} else {
				rest = rest[1:]
			}
		}
	}
	for i, line := range lines {
		if strings.Contains(strings.ToLower(line), "</table>") {
			return i + 1
		}
	}
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			return i
		}
	}
	return len(lines)
}

func rawHTMLBlock(src string) model.Block {
	return model.Block{
		ID: model.NewBlockID(), Kind: model.BlockRawHTML,
		Code: trimLineEnding(src), CleanSource: src,
	}
}

func htmlTableBlock(src, prefix string, meta tableMeta, defs map[string]refDef, used map[string]bool) model.Block {
	// A merged or malformed table falls back to an opaque raw block.
	// Mark definitions used only after accepting the complete grid.
	var cellRefs map[string]bool
	if used != nil {
		cellRefs = make(map[string]bool)
	}
	td, ok := parseHTMLTableCells(src, defs, cellRefs, nil)
	if !ok {
		return rawHTMLBlock(prefix + src)
	}
	maps.Copy(used, cellRefs)
	if prefix != "" {
		applyTableMeta(&td, meta)
	}
	return model.Block{ID: model.NewBlockID(), Kind: model.BlockTable, Table: &td, CleanSource: prefix + src}
}

func mergedHTMLCell(attrs [][2]string) bool {
	for _, attr := range attrs {
		if (attr[0] == "rowspan" || attr[0] == "colspan") && strings.TrimSpace(attr[1]) != "1" {
			return true
		}
	}
	return false
}

func parseHTMLTableCells(src string, defs map[string]refDef, used map[string]bool, visit func(row, col, start, end int)) (model.TableData, bool) {
	var widths []float32
	var aligns []model.ColAlign
	var rows [][]model.TableCell
	var curRow []model.TableCell
	isThinklyV1 := false
	noHeaderRow := false
	explicitHeaderAttr := false
	headerCol := false
	inRow := false
	inThead := false
	closedTable := false
	anyRow0Header := false
	row0AllHeader := true
	i := 0
	for i < len(src) {
		if src[i] != '<' {
			// A source-position lookup can include quote or metadata
			// prefixes. During import, never discard text outside cells.
			if visit == nil && !isInlineSpaceByte(src[i]) {
				return model.TableData{}, false
			}
			i++
			continue
		}
		name, attrs, closed, empty, consumed, ok := parseTagRaw(src[i:])
		if !ok {
			if visit == nil {
				return model.TableData{}, false
			}
			i++
			continue
		}
		if closed {
			if name == "table" {
				closedTable = true
				if !isBlankLineFast(src[i+consumed:]) {
					return model.TableData{}, false
				}
			}
			if name == "thead" {
				inThead = false
			}
			if name == "tr" && inRow {
				if len(curRow) > 0 {
					rows = append(rows, curRow)
				}
				curRow = nil
				inRow = false
			}
			i += consumed
			continue
		}
		switch name {
		case "thead":
			if !empty {
				inThead = true
			}
			i += consumed
		case "table":
			if attrVal(attrs, "data-thinkly-table") != "" {
				isThinklyV1 = true
			}
			if v := attrVal(attrs, "data-header-rows"); v != "" {
				explicitHeaderAttr = true
				if v == "0" {
					noHeaderRow = true
				}
			}
			if attrVal(attrs, "data-header-cols") == "1" {
				headerCol = true
			}
			i += consumed
		case "col":
			if wStr := cssProp(attrs, "width"); wStr != "" {
				wStr = strings.TrimSuffix(strings.TrimSpace(strings.ToLower(wStr)), "px")
				if wf, err := strconv.ParseFloat(wStr, 32); err == nil && wf > 0 {
					widths = append(widths, float32(wf))
				}
			} else if wAttr := attrVal(attrs, "width"); wAttr != "" {
				wAttr = strings.TrimSuffix(strings.TrimSpace(strings.ToLower(wAttr)), "px")
				if wf, err := strconv.ParseFloat(wAttr, 32); err == nil && wf > 0 {
					widths = append(widths, float32(wf))
				}
			}
			i += consumed
		case "tr":
			if inRow && len(curRow) > 0 {
				rows = append(rows, curRow)
			}
			curRow = nil
			inRow = true
			i += consumed
		case "td", "th":
			// TableData has one value per grid position and no merged cells.
			if mergedHTMLCell(attrs) {
				return model.TableData{}, false
			}
			if !inRow {
				inRow = true
			}
			isHdr := name == "th" || inThead
			if len(rows) == 0 {
				if isHdr {
					anyRow0Header = true
				} else {
					row0AllHeader = false
				}
			}
			if empty {
				curRow = append(curRow, model.TableCell{Header: isHdr})
				i += consumed
				continue
			}
			bodyStart := i + consumed
			bodyEnd, nextIdx, ok := findHTMLCellClose(src, bodyStart, name)
			if !ok {
				return model.TableData{}, false
			}
			if visit != nil {
				visit(len(rows), len(curRow), bodyStart, bodyEnd)
			}
			inner := src[bodyStart:bodyEnd]
			if indexHTMLMarker(inner, "<li") >= 0 {
				// Raw HTML pasted as Markdown needs the same list markers
				// as rich clipboard data. Keep the table's source untouched.
				if list, ok := ConvertClipboardHTML(inner, ""); ok {
					inner = strings.ReplaceAll(list, "\n", "<br>")
				}
			}
			spans := parseInlineWithDefsAndUsed(trimTableCellSpace(inner), defs, used)
			cellAlign := model.ColAlignNone
			if ta := cssProp(attrs, "text-align"); ta != "" {
				cellAlign = parseColAlign(ta)
			} else if a := attrVal(attrs, "align"); a != "" {
				cellAlign = parseColAlign(a)
			}
			colIdx := len(curRow)
			if len(rows) == 0 {
				for len(aligns) <= colIdx {
					aligns = append(aligns, model.ColAlignNone)
				}
				aligns[colIdx] = cellAlign
				cellAlign = model.ColAlignNone
			} else if colIdx < len(aligns) {
				base := aligns[colIdx]
				if base == model.ColAlignNone {
					base = model.ColAlignLeft
				}
				if cellAlign == base {
					cellAlign = model.ColAlignNone
				}
			}
			curRow = append(curRow, model.TableCell{Spans: spans, Align: cellAlign, Header: isHdr})
			i = nextIdx
		case "tbody", "tfoot", "colgroup":
			i += consumed
		default:
			// A caption or another unmodelled element would vanish on save.
			return model.TableData{}, false
		}
	}
	if inRow && len(curRow) > 0 {
		rows = append(rows, curRow)
	}
	if !closedTable || len(rows) == 0 {
		return model.TableData{}, false
	}
	if (!anyRow0Header || !row0AllHeader) && !isThinklyV1 && !explicitHeaderAttr {
		noHeaderRow = true
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 || len(rows) > maxParsedTableCells/cols {
		return model.TableData{}, false
	}
	for r := range rows {
		for len(rows[r]) < cols {
			rows[r] = append(rows[r], model.TableCell{})
		}
	}
	for len(aligns) < cols {
		aligns = append(aligns, model.ColAlignNone)
	}
	return model.TableData{
		Aligns:      aligns,
		Widths:      widths,
		NoHeaderRow: noHeaderRow,
		HeaderCol:   headerCol,
		Rows:        rows,
		WasHTML:     !isThinklyV1,
	}, true
}

func findHTMLCellClose(src string, start int, cellTag string) (bodyEnd, nextIdx int, ok bool) {
	i := start
	for i < len(src) {
		if src[i] != '<' {
			i++
			continue
		}
		name, _, closed, _, consumed, ok := parseTagRaw(src[i:])
		if !ok {
			i++
			continue
		}
		if closed && name == cellTag {
			return i, i + consumed, true
		}
		if closed && (name == "tr" || name == "thead" || name == "tbody" || name == "tfoot" || name == "table") ||
			!closed && (name == "td" || name == "th" || name == "tr") {
			return i, i, true
		}
		if name == "table" {
			// A nested table cannot be flattened into a single inline cell.
			return 0, 0, false
		}
		i += consumed
	}
	return 0, 0, false
}

func parseColAlign(s string) model.ColAlign {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "center":
		return model.ColAlignCenter
	case "right":
		return model.ColAlignRight
	case "left":
		return model.ColAlignLeft
	}
	return model.ColAlignNone
}

func rawHTMLLineCount(lines []string) (int, bool) {
	if len(lines) == 0 {
		return 0, false
	}
	first := lines[0]
	body := strings.TrimLeft(first, " ")
	if len(first)-len(body) > 3 || !strings.HasPrefix(body, "<") {
		return 0, false
	}
	if strings.HasPrefix(body, "<!--") {
		for i, l := range lines {
			if strings.Contains(l, "-->") {
				return i + 1, true
			}
		}
		return len(lines), true
	}
	if strings.HasPrefix(body, "<?") {
		for i, l := range lines {
			if strings.Contains(l, "?>") {
				return i + 1, true
			}
		}
		return len(lines), true
	}
	if strings.HasPrefix(body, "<!") {
		for i, l := range lines {
			if strings.ContainsRune(l, '>') {
				return i + 1, true
			}
		}
		return len(lines), true
	}
	lower := strings.ToLower(body)
	for _, tag := range []string{"pre", "script", "style", "svg", "iframe"} {
		prefix := "<" + tag
		if strings.HasPrefix(lower, prefix) {
			rest := lower[len(prefix):]
			if rest == "" || rest[0] == '>' || rest[0] == '/' || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\r' || rest[0] == '\n' {
				if strings.HasPrefix(rest, "/>") || (strings.Contains(rest, "/>") && !strings.ContainsRune(rest, '>')) {
					return 1, true
				}
				closeTag := "</" + tag + ">"
				for i, l := range lines {
					if strings.Contains(strings.ToLower(l), closeTag) {
						return i + 1, true
					}
				}
				for i := 1; i < len(lines); i++ {
					if strings.TrimSpace(lines[i]) == "" {
						return i, true
					}
				}
				return len(lines), true
			}
		}
	}
	return 0, false
}

func htmlBlockTagKind(name string) (model.BlockKind, bool) {
	switch strings.ToLower(name) {
	case "p", "div", "center", "section", "article", "header", "footer",
		"main", "aside", "nav", "figure", "figcaption", "dl", "ul", "ol":
		return model.BlockParagraph, true
	case "blockquote", "details":
		return model.BlockQuote, true
	case "h1":
		return model.BlockHeading1, true
	case "h2":
		return model.BlockHeading2, true
	case "h3":
		return model.BlockHeading3, true
	case "h4":
		return model.BlockHeading4, true
	case "h5":
		return model.BlockHeading5, true
	case "h6":
		return model.BlockHeading6, true
	}
	return 0, false
}

func parseMultiLineHTMLAnchorBlock(lines []string, defs map[string]refDef, usedOut map[string]bool) (model.Block, int, bool) {
	if len(lines) < 2 {
		return model.Block{}, 0, false
	}
	first := trimLineEnding(lines[0])
	body := strings.TrimLeft(first, " ")
	if len(first)-len(body) > 3 || !strings.HasPrefix(strings.ToLower(body), "<a") {
		return model.Block{}, 0, false
	}
	name, _, closed, empty, consumed, ok := parseTagRaw(body)
	if !ok || closed || empty || name != "a" || strings.Contains(strings.ToLower(body[consumed:]), "</a>") {
		return model.Block{}, 0, false
	}
	end := -1
	for j := 1; j < len(lines); j++ {
		ln := trimLineEnding(lines[j])
		if strings.TrimSpace(ln) == "" {
			break
		}
		if strings.Contains(strings.ToLower(ln), "</a>") {
			end = j + 1
			break
		}
	}
	if end < 0 {
		return model.Block{}, 0, false
	}
	var joined strings.Builder
	for j := 0; j < end; j++ {
		part := strings.TrimSpace(trimLineEnding(lines[j]))
		if part == "" {
			continue
		}
		if joined.Len() > 0 && !strings.HasSuffix(joined.String(), ">") && !strings.HasPrefix(part, "<") {
			joined.WriteByte(' ')
		}
		joined.WriteString(part)
	}
	orig := strings.Join(lines[:end], "")
	return model.Block{
		ID:          model.NewBlockID(),
		Kind:        model.BlockParagraph,
		Spans:       parseInlineWithDefsAndUsed(joined.String(), defs, usedOut),
		CleanSource: orig,
	}, end, true
}

func openHTMLProseTag(line string) (string, bool) {
	body := strings.TrimLeft(line, " ")
	if len(line)-len(body) > 3 || !strings.HasPrefix(body, "<") {
		return "", false
	}
	rest := body[1:]
	lenName := 0
	for lenName < len(rest) && (isASCIIAlpha(rest[lenName]) || (rest[lenName] >= '0' && rest[lenName] <= '9')) {
		lenName++
	}
	if lenName == 0 || lenName >= len(rest) {
		return "", false
	}
	tag := strings.ToLower(rest[:lenName])
	after := rest[lenName]
	if after != ' ' && after != '\t' && after != '>' && after != '/' && after != '\r' && after != '\n' {
		return "", false
	}
	if _, ok := htmlBlockTagKind(tag); ok {
		return tag, true
	}
	return "", false
}

func htmlProseLineCount(lines []string) int {
	target, ok := openHTMLProseTag(lines[0])
	if !ok {
		return 1
	}
	closeNeedle := "</" + target + ">"
	openNeedle := "<" + target
	depth := 0
	for idx, line := range lines {
		if idx > 0 && strings.TrimSpace(line) == "" && target != "details" {
			return idx
		}
		lower := strings.ToLower(line)
		rest := lower
		for len(rest) > 0 {
			at := strings.IndexByte(rest, '<')
			if at < 0 {
				break
			}
			rest = rest[at:]
			if strings.HasPrefix(rest, closeNeedle) {
				depth--
				rest = rest[len(closeNeedle):]
				if depth <= 0 {
					return idx + 1
				}
			} else if strings.HasPrefix(rest, openNeedle) && len(rest) > len(openNeedle) {
				after := rest[len(openNeedle):]
				c := after[0]
				if c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
					beforeGt, _, _ := strings.Cut(after, ">")
					if !strings.HasSuffix(beforeGt, "/") {
						depth++
					}
					rest = rest[len(openNeedle):]
				} else {
					rest = rest[1:]
				}
			} else {
				rest = rest[1:]
			}
		}
		if depth <= 0 {
			return idx + 1
		}
	}
	return len(lines)
}

func parseHTMLProseBlock(orig string, defs map[string]refDef, used map[string]bool) model.Block {
	trimmed := strings.TrimSpace(orig)
	name, attrs, closed, empty, consumed, ok := parseTagRaw(trimmed)
	if ok && !closed && !empty {
		kind, known := htmlBlockTagKind(name)
		if known && name != "details" && name != "ul" && name != "ol" && name != "dl" {
			closeTag := "</" + name + ">"
			if end := len(trimmed) - len(closeTag); end >= consumed && hasASCIIPrefixFold(trimmed[end:], closeTag) {
				inner := trimmed[consumed:end]
				indent := 0
				if name == "p" {
					if di := attrVal(attrs, "data-indent"); di != "" {
						if n, err := strconv.Atoi(strings.TrimSpace(di)); err == nil && n > 0 {
							if n > 12 {
								n = 12
							}
							indent = n
						}
					}
				}
				return model.Block{
					ID:          model.NewBlockID(),
					Kind:        kind,
					Indent:      indent,
					Spans:       parseInlineWithDefsAndUsed(inner, defs, used),
					CleanSource: orig,
				}
			}
		}
	}
	target, _ := openHTMLProseTag(orig)
	kind, _ := htmlBlockTagKind(target)
	return model.Block{
		ID:          model.NewBlockID(),
		Kind:        kind,
		Spans:       parseInlineWithDefsAndUsed(trimmed, defs, used),
		CleanSource: orig,
	}
}

func parseCustomContainerBlock(lines []string, defs map[string]refDef, usedOut map[string]bool) (model.Block, int, bool) {
	if len(lines) == 0 {
		return model.Block{}, 0, false
	}
	first := strings.TrimLeft(trimLineEnding(lines[0]), " \t")
	if !strings.HasPrefix(first, ":::") {
		return model.Block{}, 0, false
	}
	header := strings.TrimSpace(first[3:])
	if header == "" && strings.TrimSpace(first) == ":::" {
		return model.Block{}, 0, false
	}
	closed := false
	end := len(lines)
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == ":::" {
			closed = true
			end = i + 1
			break
		}
	}
	if !closed {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "" {
				end = i
				break
			}
		}
	}
	bodyEnd := end
	if closed {
		bodyEnd = end - 1
	}
	fields := strings.Fields(header)
	tag := ""
	restTitle := ""
	if len(fields) > 0 {
		tag = strings.ToLower(fields[0])
		restTitle = strings.TrimSpace(header[len(fields[0]):])
	}
	var callout model.CalloutKind
	switch tag {
	case "note", "info":
		callout = model.CalloutNote
	case "tip", "success":
		callout = model.CalloutTip
	case "important":
		callout = model.CalloutImportant
	case "warning", "warn":
		callout = model.CalloutWarning
	case "caution", "danger", "error":
		callout = model.CalloutCaution
	}
	kind := model.BlockQuote
	if callout != "" {
		kind = model.BlockCallout
	}
	title := header
	if callout != "" {
		title = restTitle
	}
	var spans []model.Span
	if title != "" {
		tSpans := parseInlineWithDefsAndUsed(title, defs, usedOut)
		for i := range tSpans {
			tSpans[i].Marks |= model.MarkBold
		}
		spans = append(spans, tSpans...)
	}
	blankLines := 0
	for i := 1; i < bodyEnd; i++ {
		body := strings.TrimSpace(trimLineEnding(lines[i]))
		if body == "" {
			blankLines++
			continue
		}
		if len(spans) > 0 {
			spans = append(spans, model.Span{Text: strings.Repeat("\n", blankLines+1)})
		}
		blankLines = 0
		spans = append(spans, parseInlineWithDefsAndUsed(body, defs, usedOut)...)
	}
	return model.Block{
		ID:          model.NewBlockID(),
		Kind:        kind,
		Callout:     callout,
		Spans:       coalesceSpans(spans),
		CleanSource: strings.Join(lines[:end], ""),
	}, end, true
}

// Keep prose inside one editable quote or list item. Source positions distinguish
// ordinary line breaks from paragraph breaks, even when separators were removed.
// The caller restores CleanSource from the original, prefixed lines.
func joinContainerParagraphs(parent *model.Block, children []model.Block) []model.Block {
	consumed := 0
	for i := range children {
		ch := &children[i]
		if isBlankBlock(ch) {
			continue
		}
		if ch.QuoteDepth != 0 || !isPlainTextBlock(ch) || ch.SourceLine <= parent.SourceEndLine {
			break
		}
		parent.Spans = append(parent.Spans, model.Span{Text: strings.Repeat("\n", ch.SourceLine-parent.SourceEndLine)})
		parent.Spans = append(parent.Spans, ch.Spans...)
		parent.SourceEndLine = ch.SourceEndLine
		consumed = i + 1
	}
	if consumed > 0 {
		parent.Spans = coalesceSpans(parent.Spans)
	}
	return children[consumed:]
}

func blockquoteNeedsStructuredParse(inner []string) bool {
	for i, line := range inner {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			if i > 0 && i+1 < len(inner) {
				return true
			}
			continue
		}
		if strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "#") ||
			strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") ||
			strings.HasPrefix(trimmed, "|") || isThematicBreak(line) || strings.TrimSpace(trimmed) == "$$" {
			return true
		}
		if _, ok := classifyListMarker(line); ok {
			return true
		}
	}
	return false
}

func blockquoteHasBlockImage(inner []string, defs map[string]refDef) bool {
	for i, line := range inner {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		if _, ok := parseImageLineWithDefs(line, defs, nil); ok {
			return true
		}
		if strings.HasPrefix(trimmed, "<") {
			if _, _, ok := parseMultiLineHTMLImageBlock(inner[i:]); ok {
				return true
			}
		}
	}
	return false
}

// An alert tag inside quoted code is literal, even when it occupies a whole line.
type quoteFence struct {
	marker byte
	width  int
}

func (f *quoteFence) consume(line string) bool {
	if f.marker != 0 {
		if closesFenceAnyIndent(line, f.marker, f.width) {
			f.marker = 0
		}
		return true
	}
	_, _, f.marker, f.width, _, _ = parseFenceAnyIndent(line)
	return f.marker != 0
}

func parseBlockquoteBlocks(lines []string, defs map[string]refDef, usedOut map[string]bool, startLine, depth int) ([]model.Block, int, bool) {
	var inner []string
	var fence quoteFence
	end := 0
	for end < len(lines) {
		line := trimLineEnding(lines[end])
		rest := strings.TrimLeft(line, " ")
		if len(line)-len(rest) > 3 || !strings.HasPrefix(rest, ">") {
			break
		}
		body := strings.TrimPrefix(rest[1:], " ")
		if !fence.consume(body) && end > 0 {
			if _, isAlert := parseAlertTag(body); isAlert {
				break
			}
		}
		inner = append(inner, body)
		end++
	}
	if end == 0 {
		return nil, 0, false
	}
	origSrc := strings.Join(lines[:end], "")
	alert, isCallout := parseAlertTag(inner[0])
	if isCallout {
		inner = inner[1:]
	} else if blockquoteNeedsStructuredParse(inner) || blockquoteHasBlockImage(inner, defs) {
		var innerBuf strings.Builder
		for _, l := range inner {
			innerBuf.WriteString(l)
			innerBuf.WriteByte('\n')
		}
		children := parseBlocksWithDefsAndUsedAt(innerBuf.String(), defs, nil, usedOut, startLine, depth+1)
		var out []model.Block
		prevEndLine := startLine - 1
		for len(children) > 0 {
			ch := children[0]
			children = children[1:]
			if isBlankBlock(&ch) {
				continue
			}
			if ch.QuoteDepth == 0 && isPlainTextBlock(&ch) {
				children = joinContainerParagraphs(&ch, children)
			}
			ch.QuoteDepth++
			if ch.Kind == model.BlockParagraph && ch.Indent == 0 {
				ch.Kind = model.BlockQuote
			}
			if ch.CleanSource != "" &&
				ch.SourceLine >= startLine &&
				ch.SourceEndLine >= ch.SourceLine &&
				ch.SourceEndLine < startLine+end &&
				ch.SourceLine > prevEndLine {
				ch.CleanSource = strings.Join(lines[ch.SourceLine-startLine:ch.SourceEndLine-startLine+1], "")
				prevEndLine = ch.SourceEndLine
			} else {
				ch.CleanSource = ""
			}
			out = append(out, ch)
		}
		if len(out) == 1 {
			b := &out[0]
			b.CleanSource = origSrc
			if b.Kind == model.BlockQuote && b.QuoteDepth == 1 {
				// Keep empty quoted lines at the edges of a multiline quote.
				if n := b.SourceLine - startLine; n > 0 {
					b.Spans = append([]model.Span{{Text: strings.Repeat("\n", n)}}, b.Spans...)
				}
				if n := startLine + end - 1 - b.SourceEndLine; n > 0 {
					b.Spans = append(b.Spans, model.Span{Text: strings.Repeat("\n", n)})
				}
				b.Spans = coalesceSpans(b.Spans)
				b.SourceLine, b.SourceEndLine = startLine, startLine+end-1
				absorbDecoratorQuote(b)
			}
		}
		if len(out) > 0 {
			out[0].QuoteNewGroup = true
			for i := 1; i < len(out); i++ {
				if out[i].QuoteNewGroup || out[i].QuoteSharedDepth > 0 {
					out[i].QuoteSharedDepth++
				}
				out[i].QuoteNewGroup = false
				if out[i].QuoteDepth > out[i-1].QuoteDepth &&
					out[i].SourceLine > 0 && out[i-1].SourceEndLine > 0 &&
					out[i].SourceLine == out[i-1].SourceEndLine+1 {
					out[i].QuoteTightBefore = true
				}
			}
			return out, end, true
		}
	}
	var spans []model.Span
	for i, body := range inner {
		if i > 0 {
			spans = append(spans, model.Span{Text: "\n"})
		}
		if body != "" {
			spans = append(spans, parseInlineWithDefsAndUsed(body, defs, usedOut)...)
		}
	}
	blk := model.Block{
		ID:            model.NewBlockID(),
		Spans:         coalesceSpans(spans),
		CleanSource:   origSrc,
		SourceLine:    startLine,
		SourceEndLine: startLine + end - 1,
	}
	if isCallout {
		blk.Kind, blk.Callout = model.BlockCallout, alert
	} else {
		blk.Kind = model.BlockQuote
		blk.QuoteDepth, blk.QuoteNewGroup = 1, true
		absorbDecoratorQuote(&blk)
	}
	return []model.Block{blk}, end, true
}

func isEscapedAt(s string, idx int) bool {
	bs := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 1
}

func isValidDecoratorSegment(seg string, allowLeadingDigit bool) bool {
	if seg == "" || len(seg) > 48 {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if i == 0 && !allowLeadingDigit && (c < 'a' || c > 'z') {
			return false
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func decoratorFromSource(src string) (prefix, kind string, ok bool) {
	pos := 0
	for pos < len(src) {
		rel := strings.Index(src[pos:], "<!--")
		if rel < 0 {
			return "", "", false
		}
		start := pos + rel
		if isEscapedAt(src, start) {
			pos = start + 4
			continue
		}
		endRel := strings.Index(src[start+4:], "-->")
		if endRel < 0 {
			return "", "", false
		}
		inner := strings.TrimSpace(src[start+4 : start+4+endRel])
		pos = start + 4 + endRel + 3
		fields := strings.Fields(inner)
		if len(fields) == 0 {
			continue
		}
		parts := strings.Split(fields[0], ":")
		if len(parts) < 2 || len(parts) > 3 {
			continue
		}
		if !isValidDecoratorSegment(parts[0], false) || !isValidDecoratorSegment(parts[1], true) {
			continue
		}
		if len(parts) == 3 && !isValidDecoratorSegment(parts[2], true) {
			continue
		}
		if len(fields) > 1 {
			metaOK := true
			for _, f := range fields[1:] {
				if !strings.Contains(f, "=") {
					metaOK = false
					break
				}
			}
			if !metaOK {
				continue
			}
		}
		prefix = parts[0] + ":" + parts[1]
		if len(parts) == 3 {
			kind = parts[2]
		}
		return prefix, kind, true
	}
	return "", "", false
}

func absorbDecoratorQuote(b *model.Block) {
	if b == nil || b.Kind != model.BlockQuote {
		return
	}
	prefix, kind, ok := decoratorFromSource(b.CleanSource)
	if !ok {
		return
	}
	b.DecoratorPrefix = prefix
	b.DecoratorKind = kind
	if spans, tagKind := stripDecoratorTagMarkers(b.Spans); tagKind != "" {
		b.Spans = spans
		if b.DecoratorKind == "" {
			b.DecoratorKind = tagKind
		}
	}
}

func decoratorTagCut(line string) (kind string, n int, ok bool) {
	if !strings.HasPrefix(line, "[") {
		return "", 0, false
	}
	end := strings.IndexByte(line, ']')
	if end <= 3 {
		return "", 0, false
	}
	inside := line[1:end]
	colon := strings.IndexByte(inside, ':')
	if colon <= 0 || colon >= len(inside)-1 {
		return "", 0, false
	}
	tag := inside[:colon]
	kind = inside[colon+1:]
	if !isValidDecoratorSegment(tag, false) || !isValidDecoratorSegment(kind, true) {
		return "", 0, false
	}
	n = end + 1
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	return kind, n, true
}

func stripDecoratorTagMarkers(spans []model.Span) ([]model.Span, string) {
	text := model.PlainTextOfSpans(spans)
	if !strings.Contains(text, "[") || !strings.Contains(text, ":") {
		return spans, ""
	}
	rs := []rune(text)
	type cut struct{ lo, hi int }
	var cuts []cut
	kind := ""
	lineStart := 0
	for i := 0; i <= len(rs); i++ {
		if i != len(rs) && rs[i] != '\n' {
			continue
		}
		line := string(rs[lineStart:i])
		if marker, n, ok := decoratorTagCut(line); ok {
			if kind == "" {
				kind = marker
			}
			cuts = append(cuts, cut{lineStart, lineStart + len([]rune(line[:n]))})
		}
		lineStart = i + 1
	}
	if kind == "" {
		return spans, ""
	}
	for i := len(cuts) - 1; i >= 0; i-- {
		spans = deleteSpanRunes(spans, cuts[i].lo, cuts[i].hi)
	}
	return coalesceSpans(spans), kind
}

func deleteSpanRunes(spans []model.Span, lo, hi int) []model.Span {
	if hi <= lo {
		return spans
	}
	out := make([]model.Span, 0, len(spans))
	pos := 0
	for _, sp := range spans {
		r := []rune(sp.Text)
		next := pos + len(r)
		if next <= lo || pos >= hi {
			if sp.Text != "" {
				out = append(out, sp)
			}
			pos = next
			continue
		}
		var b strings.Builder
		for i, ch := range r {
			at := pos + i
			if at < lo || at >= hi {
				b.WriteRune(ch)
			}
		}
		sp.Text = b.String()
		if sp.Text != "" {
			out = append(out, sp)
		}
		pos = next
	}
	return out
}

func startsBlockInList(line string, nextRaw string, tail []string) bool {
	if isThematicBreak(line) {
		return true
	}
	if _, ok := classifyListMarker(line); ok {
		return true
	}
	if _, _, _, _, _, ok := parseFenceAnyIndent(line); ok {
		return true
	}
	if _, _, ok := parseInlineMathBlock(line); ok {
		return true
	}
	_, trimmed := leadingColumns(line)
	tEnd := strings.TrimRight(trimmed, " \t")
	if tEnd != "" && (strings.Trim(tEnd, "=") == "" || strings.Trim(tEnd, "-") == "") {
		return true
	}
	if strings.HasPrefix(trimmed, ">") || (strings.HasPrefix(trimmed, ":::") && strings.TrimSpace(trimmed) != ":::") {
		return true
	}
	if _, _, ok := classifyHeading(trimmed); ok {
		return true
	}
	if _, ok := parseImageLine(trimmed); ok {
		return true
	}
	if _, ok := openHTMLProseTag(trimmed); ok {
		return true
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "<table") {
		return true
	}
	if _, ok := rawHTMLLineCount(tail); ok {
		return true
	}
	return strings.ContainsRune(trimmed, '|') && nextRaw != "" && isPipeDelimiterLine(trimLineEnding(nextRaw))
}

func parseListItem(lines []string, defs map[string]refDef, usedOut map[string]bool, startLine, depth int) ([]model.Block, int, bool) {
	if len(lines) == 0 {
		return nil, 0, false
	}
	line0 := trimLineEnding(lines[0])
	marker, ok := classifyListMarker(line0)
	if !ok {
		return nil, 0, false
	}
	contentCol := marker.indent + marker.markerWidth

	// 1. Same-line fenced code block (`- ```lang`).
	if _, _, fc, fw, finfo, isFence := parseFenceAnyIndent(marker.body); isFence {
		var body strings.Builder
		closed := false
		end := 1
		for end < len(lines) {
			nextRaw := lines[end]
			end++
			if closesFenceAnyIndent(trimLineEnding(nextRaw), fc, fw) {
				closed = true
				break
			}
			body.WriteString(stripColumns(nextRaw, contentCol))
		}
		codeText := body.String()
		if closed {
			codeText = trimOneLineEnding(codeText)
		}
		parent := model.Block{
			ID:            model.NewBlockID(),
			Kind:          marker.kind,
			Indent:        marker.indent,
			ListIndex:     marker.start,
			Checked:       marker.checked,
			CleanSource:   lines[0],
			SourceLine:    startLine,
			SourceEndLine: startLine,
		}
		child := model.Block{
			ID:            model.NewBlockID(),
			Kind:          model.BlockCode,
			Indent:        contentCol,
			Language:      finfo,
			Code:          codeText,
			CleanSource:   strings.Join(lines[1:end], ""),
			SourceLine:    startLine + 1,
			SourceEndLine: max(startLine+end-1, startLine+1),
		}
		return []model.Block{parent, child}, end, true
	}

	// 2. Collect continuation lines of the item's first paragraph.
	var paraLines []string
	paraEnd := 1
	if strings.TrimSpace(marker.body) != "" {
		paraLines = append(paraLines, marker.body)
		for paraEnd < len(lines) {
			nextLine := trimLineEnding(lines[paraEnd])
			if strings.TrimSpace(nextLine) == "" {
				break
			}
			nextIndent, trimmed := leadingColumns(nextLine)
			if marker.indent > 0 && nextIndent < marker.indent {
				break
			}
			nextRaw := ""
			if paraEnd+1 < len(lines) {
				nextRaw = lines[paraEnd+1]
			}
			if startsBlockInList(nextLine, nextRaw, lines[paraEnd:]) {
				break
			}
			paraLines = append(paraLines, trimmed)
			paraEnd++
		}
	}

	// 3. Check for indented child blocks.
	firstChild := -1
	for i := paraEnd; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			ci, _ := leadingColumns(trimLineEnding(lines[i]))
			if (i == paraEnd && ci > marker.indent) || (i > paraEnd && ci >= contentCol) {
				firstChild = i
			}
			break
		}
	}

	joinedBody := strings.Join(paraLines, "\n")
	parent := model.Block{
		ID:            model.NewBlockID(),
		Kind:          marker.kind,
		Indent:        marker.indent,
		ListIndex:     marker.start,
		Checked:       marker.checked,
		Spans:         parseInlineWithDefsAndUsed(joinedBody, defs, usedOut),
		SourceLine:    startLine,
		SourceEndLine: startLine + paraEnd - 1,
	}
	if firstChild < 0 {
		parent.CleanSource = strings.Join(lines[:paraEnd], "")
		return []model.Block{parent}, paraEnd, true
	}

	firstChildIndent, _ := leadingColumns(trimLineEnding(lines[firstChild]))
	minAfterBlank := contentCol
	if firstChildIndent < minAfterBlank {
		minAfterBlank = firstChildIndent
	}
	regionEnd := firstChild + 1
	_, _, fc, fw, _, inFence := parseFenceAnyIndent(trimLineEnding(lines[firstChild]))
	for regionEnd < len(lines) {
		line := trimLineEnding(lines[regionEnd])
		if inFence {
			if closesFenceAnyIndent(line, fc, fw) {
				inFence = false
			}
			regionEnd++
			continue
		}
		if strings.TrimSpace(line) == "" {
			regionEnd++
			continue
		}
		col, _ := leadingColumns(line)
		afterBlank := strings.TrimSpace(lines[regionEnd-1]) == ""
		belongs := (afterBlank && col >= minAfterBlank) || (!afterBlank && col > marker.indent)
		if !belongs {
			break
		}
		_, _, fc, fw, _, inFence = parseFenceAnyIndent(line)
		regionEnd++
	}

	contentEnd := firstChild + 1
	for i := regionEnd - 1; i >= firstChild; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			contentEnd = i + 1
			break
		}
	}

	minChildCol := contentCol
	for i := firstChild; i < contentEnd; i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		c, _ := leadingColumns(trimLineEnding(lines[i]))
		if c < minChildCol {
			minChildCol = c
		}
	}
	stripCols := minChildCol
	if stripCols < marker.indent+1 {
		stripCols = marker.indent + 1
	}

	var childSource strings.Builder
	for i := firstChild; i < contentEnd; i++ {
		if strings.TrimSpace(lines[i]) == "" {
			childSource.WriteByte('\n')
		} else {
			childSource.WriteString(stripColumns(lines[i], stripCols))
		}
	}
	children := parseBlocksWithDefsAndUsedAt(childSource.String(), defs, nil, usedOut, startLine+firstChild, depth+1)

	// An indented prose paragraph after a blank continues this item. Stop at
	// structural children such as nested lists, quotes, tables and fenced code.
	if firstChild > paraEnd && stripCols == contentCol && len(parent.Spans) > 0 {
		children = joinContainerParagraphs(&parent, children)
		if parent.SourceEndLine >= startLine+firstChild {
			paraEnd = parent.SourceEndLine - startLine + 1
			firstChild = paraEnd
		}
	}
	parent.CleanSource = strings.Join(lines[:paraEnd], "")
	result := []model.Block{parent}
	for i := paraEnd; i < firstChild; i++ {
		result = append(result, model.Block{
			ID:            model.NewBlockID(),
			Kind:          model.BlockParagraph,
			CleanSource:   lines[i],
			SourceLine:    startLine + i,
			SourceEndLine: startLine + i,
		})
	}
	origIdx := firstChild
	for _, child := range children {
		if !isBlankBlock(&child) {
			child.Indent += stripCols
		}
		nLines := countCleanLines(child.CleanSource)
		if nLines > 0 && origIdx+nLines <= contentEnd {
			child.CleanSource = strings.Join(lines[origIdx:origIdx+nLines], "")
			origIdx += nLines
		} else {
			child.CleanSource = ""
		}
		result = append(result, child)
	}
	return result, contentEnd, true
}

func countCleanLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func parseBlocksWithDefs(src string, defs map[string]refDef, usedLabels map[string]bool) []model.Block {
	return parseBlocksWithDefsAndUsedAt(src, defs, usedLabels, nil, 1, 0)
}

func parseBlocksWithDefsAndUsedAt(src string, defs map[string]refDef, usedLabels map[string]bool, usedOut map[string]bool, startLine, depth int) []model.Block {
	return parseBlocksWithLinesAt(splitLinesInclusive(src), defs, usedLabels, usedOut, nil, startLine, depth, nil, false)
}

// A letter in column zero rules out fences, lists, images, reference
// definitions and other block openers. A table or setext heading may
// still start with ordinary text, so keep their lookahead intact.
func startsProse(lines []string, i int, line string) bool {
	r, _ := utf8.DecodeRuneInString(line)
	if !unicode.IsLetter(r) || isPipeCandidate(lines, i) {
		return false
	}
	if i+1 < len(lines) {
		next := strings.TrimLeft(lines[i+1], " ")
		if len(next) > 0 && (next[0] == '-' || next[0] == '=') {
			return false
		}
	}
	return true
}

// Indented continuation paragraphs belong to the editable definition,
// including intermediate blank lines. Do not consume the next block.
func parseFootnoteDefinition(lines []string, defs map[string]refDef, used map[string]bool) (model.Block, int) {
	cols, first := leadingColumns(trimLineEnding(lines[0]))
	if cols > 3 || !strings.HasPrefix(first, "[^") {
		return model.Block{}, 0
	}
	label, _, found := strings.Cut(first[2:], "]:")
	if !found || !model.FootnoteMarker(label, true).Footnote {
		return model.Block{}, 0
	}
	end := 1
	for i := 1; i < len(lines); i++ {
		if isBlankLineFast(trimLineEnding(lines[i])) {
			continue
		}
		if indent, _ := leadingColumns(lines[i]); indent < 4 {
			break
		}
		end = i + 1
	}
	spans := parseInlineWithDefsAndUsed(first, defs, used)
	for _, line := range lines[1:end] {
		spans = append(spans, model.Span{Text: "\n"})
		spans = append(spans, parseInlineWithDefsAndUsed(stripColumns(trimLineEnding(line), 4), defs, used)...)
	}
	return model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Spans: spans, CleanSource: strings.Join(lines[:end], "")}, end
}

func parseBlocksWithLinesAt(lines []string, defs map[string]refDef, usedLabels map[string]bool, usedOut map[string]bool, consumedOut map[string]bool, startLine, depth int, refLines *[]int, collapse bool) []model.Block {
	const maxBlockDepth = 48
	if depth >= maxBlockDepth && len(lines) > 0 {
		raw := strings.Join(lines, "")
		return []model.Block{{
			ID: model.NewBlockID(), Kind: model.BlockCode, Code: trimLineEnding(raw),
			CleanSource: raw, SourceLine: startLine, SourceEndLine: startLine + len(lines) - 1,
		}}
	}
	capHint := len(lines)/2 + 1
	// One code fence or table may consume thousands of lines. Sample
	// the first few blocks before reserving the rest of a long document.
	capHint = min(capHint, 16)
	result := make([]model.Block, 0, capHint)
	i := 0
	appendBlock := func(b model.Block, count int) {
		b.SourceLine = startLine + i
		b.SourceEndLine = b.SourceLine + count - 1
		result = appendParsedBlocks(result, collapse, b)
	}
	for i < len(lines) {
		if depth == 0 && i > 0 && len(result) == cap(result) && len(result) >= 16 {
			remaining := len(lines) - i
			want := int(int64(remaining) * int64(len(result)) / int64(i))
			result = slices.Grow(result, min(remaining, want+1))
		}
		rawLine := lines[i]
		line := trimLineEnding(rawLine)

		if i == 0 {
			if b, count, ok := parseFrontmatter(lines); ok {
				appendBlock(b, count)
				i += count
				continue
			}
		}
		if isBlankLineFast(line) {
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        model.BlockParagraph,
				CleanSource: rawLine,
			}, 1)
			i++
			continue
		}
		if startsProse(lines, i, line) {
			appendBlock(model.Block{
				ID: model.NewBlockID(), Kind: model.BlockParagraph,
				Spans: parseInlineWithDefsAndUsed(line, defs, usedOut), CleanSource: rawLine,
			}, 1)
			i++
			continue
		}
		trimmedLeft := trimLeftSpaceTab(line)
		if strings.HasPrefix(trimmedLeft, "[^") {
			if def, count := parseFootnoteDefinition(lines[i:], defs, usedOut); count > 0 {
				appendBlock(def, count)
				i += count
				continue
			}
		}
		startsLT := len(trimmedLeft) > 0 && trimmedLeft[0] == '<'
		if startsLT && isEmptyBlockComment(line) {
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        model.BlockParagraph,
				CleanSource: rawLine,
			}, 1)
			i++
			continue
		}
		if isThematicBreak(line) {
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        model.BlockDivider,
				CleanSource: rawLine,
			}, 1)
			i++
			continue
		}
		// Image metadata comment immediately followed by an image line.
		if startsLT {
			if meta, ok := parseImageMetaComment(line); ok && i+1 < len(lines) {
				if img, imgOK := parseImageLineWithDefs(trimLineEnding(lines[i+1]), defs, usedOut); imgOK {
					if meta.width > 0 {
						img.ImageWidth = meta.width
					}
					if meta.align != "" {
						img.ImageAlign = meta.align
					}
					if !meta.crop.IsZero() {
						img.ImageCrop = meta.crop
					}
					img.CleanSource = lines[i] + lines[i+1]
					appendBlock(img, 2)
					i += 2
					continue
				}
			}
		}
		if img, ok := parseImageLineWithDefs(line, defs, usedOut); ok {
			img.CleanSource = rawLine
			appendBlock(img, 1)
			i++
			continue
		}
		if startsLT {
			if img, count, ok := parseMultiLineHTMLImageBlock(lines[i:]); ok {
				appendBlock(img, count)
				i += count
				continue
			}
		}
		if count := consumedRefDefLines(lines[i:], usedLabels, consumedOut); count > 0 {
			if refLines != nil {
				for j := range count {
					*refLines = append(*refLines, startLine+i+j)
				}
			}
			i += count
			continue
		}
		if qBlocks, count, ok := parseBlockquoteBlocks(lines[i:], defs, usedOut, startLine+i, depth); ok {
			result = appendParsedBlocks(result, collapse, qBlocks...)
			i += count
			continue
		}
		if items, count, ok := parseListItem(lines[i:], defs, usedOut, startLine+i, depth); ok {
			result = appendParsedBlocks(result, collapse, items...)
			i += count
			continue
		}
		if b, count, ok := parseCustomContainerBlock(lines[i:], defs, usedOut); ok {
			appendBlock(b, count)
			i += count
			continue
		}
		if startsLT {
			if hasASCIIPrefixFold(trimmedLeft, "<ul") || hasASCIIPrefixFold(trimmedLeft, "<ol") {
				if listBlocks, count, ok := parseHTMLListLines(lines[i:], defs, usedOut, startLine+i); ok {
					result = appendParsedBlocks(result, collapse, listBlocks...)
					i += count
					continue
				}
			}
			if hasASCIIPrefixFold(trimmedLeft, "<table") {
				count := htmlTableLineCount(lines[i:])
				orig := strings.Join(lines[i:i+count], "")
				appendBlock(htmlTableBlock(orig, "", tableMeta{}, defs, usedOut), count)
				i += count
				continue
			}
			if meta, ok := parseTableMetaComment(line); ok && i+1 < len(lines) {
				nextTrim := trimLeftSpaceTab(trimLineEnding(lines[i+1]))
				if hasASCIIPrefixFold(nextTrim, "<table") {
					count := htmlTableLineCount(lines[i+1:])
					orig := strings.Join(lines[i+1:i+1+count], "")
					appendBlock(htmlTableBlock(orig, lines[i], meta, defs, usedOut), 1+count)
					i += 1 + count
					continue
				} else if isPipeCandidate(lines, i+1) {
					if b, count, pOK := parsePipeTable(lines[i+1:], defs, usedOut); pOK {
						applyTableMeta(b.Table, meta)
						b.CleanSource = lines[i] + b.CleanSource
						appendBlock(b, 1+count)
						i += 1 + count
						continue
					}
				}
			}
			if count, ok := rawHTMLLineCount(lines[i:]); ok {
				orig := strings.Join(lines[i:i+count], "")
				if code, ok := parseHTMLPre(strings.TrimSpace(orig)); ok {
					appendBlock(model.Block{
						ID:          model.NewBlockID(),
						Kind:        model.BlockCode,
						Code:        code,
						CleanSource: orig,
					}, count)
				} else {
					appendBlock(rawHTMLBlock(orig), count)
				}
				i += count
				continue
			}
			if b, count, ok := parseMultiLineHTMLAnchorBlock(lines[i:], defs, usedOut); ok {
				appendBlock(b, count)
				i += count
				continue
			}
			if _, ok := openHTMLProseTag(line); ok {
				count := htmlProseLineCount(lines[i:])
				orig := strings.Join(lines[i:i+count], "")
				appendBlock(parseHTMLProseBlock(orig, defs, usedOut), count)
				i += count
				continue
			}
		}
		if isPipeCandidate(lines, i) {
			if b, count, ok := parsePipeTable(lines[i:], defs, usedOut); ok {
				appendBlock(b, count)
				i += count
				continue
			}
		}
		if indent, math, ok := parseInlineMathBlock(line); ok {
			if indent > 3 {
				indent = 3
			}
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        model.BlockCode,
				Indent:      indent,
				Language:    "math",
				Code:        math,
				CleanSource: rawLine,
			}, 1)
			i++
			continue
		}
		if indentCols, _, marker, width, info, ok := parseFenceAnyIndent(line); ok {
			var body strings.Builder
			end, closing := i+1, 0
			for end < len(lines) {
				next := lines[end]
				end++
				if closesFenceAnyIndent(trimLineEnding(next), marker, width) {
					closing = len(next)
					break
				}
				if indentCols > 0 {
					body.WriteString(stripColumns(next, indentCols))
				}
			}
			orig := strings.Join(lines[i:end], "")
			code := body.String()
			if indentCols == 0 {
				// No indentation to strip. Reuse the original fence body.
				code = orig[len(rawLine) : len(orig)-closing]
			}
			if closing != 0 {
				code = trimOneLineEnding(code)
			}
			if indentCols > 3 {
				indentCols = 3
			}
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        model.BlockCode,
				Indent:      indentCols,
				Language:    info,
				Code:        code,
				CleanSource: orig,
			}, end-i)
			i = end
			continue
		}
		indentCols, bodyTrimmed := leadingColumns(line)
		prevIsProse := false
		if len(result) > 0 {
			prev := &result[len(result)-1]
			if !isBlankBlock(prev) && (prev.Kind == model.BlockParagraph || prev.Kind.IsList() || prev.Kind == model.BlockQuote) {
				prevIsProse = true
			}
		}
		if indentCols >= 4 && !prevIsProse {
			end := i + 1
			for end < len(lines) {
				l := trimLineEnding(lines[end])
				if strings.TrimSpace(l) != "" {
					c, _ := leadingColumns(l)
					if c < 4 {
						break
					}
				}
				end++
			}
			contentEnd := i + 1
			for j := end - 1; j >= i; j-- {
				if strings.TrimSpace(lines[j]) != "" {
					contentEnd = j + 1
					break
				}
			}
			var body strings.Builder
			for j := i; j < contentEnd; j++ {
				if strings.TrimSpace(lines[j]) == "" {
					body.WriteByte('\n')
				} else {
					body.WriteString(stripColumns(lines[j], 4))
				}
			}
			orig := strings.Join(lines[i:contentEnd], "")
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        model.BlockCode,
				Code:        trimLineEnding(body.String()),
				CleanSource: orig,
			}, contentEnd-i)
			i = contentEnd
			continue
		}
		if hKind, hText, ok := classifyHeading(line); ok {
			appendBlock(model.Block{
				ID:          model.NewBlockID(),
				Kind:        hKind,
				Spans:       parseInlineWithDefsAndUsed(hText, defs, usedOut),
				CleanSource: rawLine,
			}, 1)
			i++
			continue
		}
		if indentCols <= 3 && strings.HasPrefix(bodyTrimmed, "[") {
			if _, _, count, ok := parseRefDefLines(lines[i:]); ok {
				// Keep the label, URL and optional title together on save.
				for _, continuation := range lines[i+1 : i+count] {
					bodyTrimmed += "\n" + trimLineEnding(continuation)
					rawLine += continuation
				}
				appendBlock(model.Block{
					ID:          model.NewBlockID(),
					Kind:        model.BlockParagraph,
					Indent:      indentCols,
					Spans:       ParseInline(bodyTrimmed),
					CleanSource: rawLine,
				}, count)
				i += count
				continue
			}
		}
		if indentCols <= 3 && i+1 < len(lines) {
			nextLine := trimLineEnding(lines[i+1])
			nextBody := strings.TrimLeft(nextLine, " ")
			if len(nextLine)-len(nextBody) <= 3 {
				nextTrimmed := strings.TrimRight(nextBody, " \t")
				if nextTrimmed != "" {
					var setextKind model.BlockKind
					if strings.Trim(nextTrimmed, "=") == "" {
						setextKind = model.BlockHeading1
					} else if strings.Trim(nextTrimmed, "-") == "" {
						setextKind = model.BlockHeading2
					}
					if setextKind != 0 {
						orig := lines[i] + lines[i+1]
						appendBlock(model.Block{
							ID:          model.NewBlockID(),
							Kind:        setextKind,
							Spans:       parseInlineWithDefsAndUsed(bodyTrimmed, defs, usedOut),
							CleanSource: orig,
						}, 2)
						i += 2
						continue
					}
				}
			}
		}
		if indentCols > 12 {
			indentCols = 12
		}
		appendBlock(model.Block{
			ID:          model.NewBlockID(),
			Kind:        model.BlockParagraph,
			Indent:      indentCols,
			Spans:       parseInlineWithDefsAndUsed(bodyTrimmed, defs, usedOut),
			CleanSource: rawLine,
		}, 1)
		i++
	}
	return result
}

func htmlListLineCount(lines []string) int {
	depth := 0
	for idx, l := range lines {
		pos := 0
		for pos < len(l) {
			lt := strings.IndexByte(l[pos:], '<')
			if lt < 0 {
				break
			}
			pos += lt
			name, _, closed, empty, consumed, ok := parseTagRaw(l[pos:])
			if !ok {
				pos++
				continue
			}
			if (name == "ul" || name == "ol") && !empty {
				if closed {
					depth--
					if depth == 0 {
						return idx + 1
					}
				} else {
					depth++
				}
			}
			pos += consumed
		}
	}
	return 0
}

func orderedHTMLStart(attrs [][2]string) (int, bool) {
	for _, attr := range attrs {
		if attr[0] == "reversed" || attr[0] == "type" && attr[1] != "1" {
			return 1, false
		}
	}
	if sv := strings.TrimSpace(attrVal(attrs, "start")); sv != "" {
		if n, err := strconv.Atoi(sv); err == nil && n > 0 && n <= 999_999_999 {
			return n, true
		}
		return 1, false
	}
	return 1, true
}

func parseHTMLListLines(lines []string, defs map[string]refDef, usedOut map[string]bool, startLine int) ([]model.Block, int, bool) {
	lineCount := htmlListLineCount(lines)
	if lineCount == 0 {
		return nil, 0, false
	}
	src := strings.Join(lines[:lineCount], "")
	rawList := func() ([]model.Block, int, bool) {
		b := rawHTMLBlock(src)
		b.SourceLine, b.SourceEndLine = startLine, startLine+lineCount-1
		return []model.Block{b}, lineCount, true
	}
	// A partially parsed list must not hide reference definitions if we
	// ultimately keep the HTML verbatim.
	var used map[string]bool
	if usedOut != nil {
		used = make(map[string]bool)
	}
	type listFrame struct {
		ordered bool
		nextNum int
	}
	var stack []listFrame
	var out []model.Block
	var curBuf strings.Builder
	inLI := false
	liTodo := false
	liChecked := false
	line, liLine, lineCursor := startLine, startLine, 0
	pos := 0

	flushLI := func() {
		if !inLI || len(stack) == 0 {
			curBuf.Reset()
			return
		}
		raw := strings.TrimSpace(curBuf.String())
		curBuf.Reset()
		if raw == "" && !liTodo {
			return
		}
		top := &stack[len(stack)-1]
		indent := (len(stack) - 1) * 2
		kind := model.BlockBullet
		listIdx := 0
		if liTodo {
			kind = model.BlockTodo
		} else if top.ordered {
			kind = model.BlockNumbered
			listIdx = top.nextNum
			top.nextNum++
		}
		out = append(out, model.Block{
			ID:            model.NewBlockID(),
			Kind:          kind,
			Indent:        indent,
			ListIndex:     listIdx,
			SourceLine:    liLine,
			SourceEndLine: line,
			Checked:       liChecked,
			Spans:         parseInlineWithDefsAndUsed(raw, defs, used),
		})
		liTodo = false
		liChecked = false
	}

	for pos < len(src) {
		lt := strings.IndexByte(src[pos:], '<')
		if lt < 0 {
			lt = len(src) - pos
		}
		if inLI {
			curBuf.WriteString(src[pos : pos+lt])
		} else if !isBlankLineFast(src[pos : pos+lt]) {
			// Text after a nested list or the closing list tag would be lost.
			return rawList()
		}
		pos += lt
		if pos == len(src) {
			break
		}
		line += strings.Count(src[lineCursor:pos], "\n")
		lineCursor = pos
		name, attrs, closed, empty, consumed, ok := parseTagRaw(src[pos:])
		if !ok {
			if !inLI {
				return rawList()
			}
			curBuf.WriteByte(src[pos])
			pos++
			continue
		}
		if !inLI && name != "ul" && name != "ol" && name != "li" {
			return rawList()
		}
		switch name {
		case "ul", "ol":
			if !closed && !empty {
				flushLI()
				inLI = false
				startNum := 1
				if name == "ol" {
					var supported bool
					startNum, supported = orderedHTMLStart(attrs)
					if !supported {
						return rawList()
					}
				}
				stack = append(stack, listFrame{ordered: name == "ol", nextNum: startNum})
			} else if closed && len(stack) > 0 {
				flushLI()
				inLI = false
				stack = stack[:len(stack)-1]
			}
		case "li":
			if !closed && !empty {
				// Keep explicit HTML item numbering intact on file import.
				if attrVal(attrs, "value") != "" || attrVal(attrs, "type") != "" {
					return rawList()
				}
				flushLI()
				inLI = true
				liLine = line
				liTodo = false
				liChecked = false
			} else if closed {
				flushLI()
				inLI = false
			}
		case "input":
			if inLI && !closed && strings.EqualFold(strings.TrimSpace(attrVal(attrs, "type")), "checkbox") {
				liTodo = true
				liChecked = false
				for _, kv := range attrs {
					if kv[0] == "checked" {
						liChecked = true
						break
					}
				}
			}
		case "p", "div":
			if inLI && closed && curBuf.Len() > 0 {
				curBuf.WriteByte('\n')
			}
		default:
			if inLI {
				curBuf.WriteString(src[pos : pos+consumed])
			}
		}
		pos += consumed
	}
	line = startLine + lineCount - 1
	flushLI()
	if len(out) == 0 {
		return nil, 0, false
	}
	if len(out) == 1 {
		out[0].CleanSource = src
	}
	maps.Copy(usedOut, used)
	return out, lineCount, true
}

// Use lowercase ASCII markers starting with '<'. Match in place because Unicode case conversion
// can change byte offsets in the surrounding text.
func indexHTMLMarker(s, marker string) int {
	for pos := 0; pos <= len(s)-len(marker); pos++ {
		i := strings.IndexByte(s[pos:], '<')
		if i < 0 {
			break
		}
		pos += i
		if hasASCIIPrefixFold(s[pos:], marker) {
			return pos
		}
	}
	return -1
}

func lastIndexHTMLMarker(s, marker string) int {
	for end := len(s) - len(marker) + 1; end > 0; {
		end = strings.LastIndexByte(s[:end], '<')
		if end < 0 || hasASCIIPrefixFold(s[end:], marker) {
			return end
		}
	}
	return -1
}

func parseHTMLPre(s string) (string, bool) {
	if !hasASCIIPrefixFold(s, "<pre") {
		return "", false
	}
	name, attrs, closed, empty, consumed, ok := parseTagRaw(s)
	if !ok || name != "pre" || closed || empty || len(attrs) > 0 {
		return "", false
	}
	s = s[consumed:]
	end := indexHTMLMarker(s, "</pre>")
	if end < 0 || end+len("</pre>") != len(s) {
		return "", false
	}
	s = s[:end]
	// Unwrap code only when the entire pre body belongs to it.
	trimmed := strings.TrimSpace(s)
	if hasASCIIPrefixFold(trimmed, "<code") {
		if name, attrs, _, _, n, ok := parseTagRaw(trimmed); ok && name == "code" {
			if len(attrs) > 0 {
				return "", false
			}
			inner := trimmed[n:]
			end := indexHTMLMarker(inner, "</code>")
			if end < 0 || end+len("</code>") != len(inner) {
				return "", false
			}
			s = inner[:end]
		}
	}
	return html.UnescapeString(s), true
}

func isBlankBlock(b *model.Block) bool {
	return b.Kind == model.BlockParagraph && b.Indent == 0 && b.QuoteDepth == 0 && len(b.Spans) == 0 &&
		!isEmptyBlockComment(b.CleanSource)
}

func stripLegacyEmptyBlockComments(blocks []model.Block) bool {
	stripped := false
	for i := range blocks {
		if isEmptyBlockComment(blocks[i].CleanSource) || strings.Contains(blocks[i].CleanSource, "empty-block=paragraph") {
			blocks[i].CleanSource = ""
			stripped = true
		}
	}
	return stripped
}

func isPlainTextBlock(b *model.Block) bool {
	if b.Kind != model.BlockParagraph || b.Indent != 0 {
		return false
	}
	for _, span := range b.Spans {
		if span.Text != "" {
			return true
		}
	}
	return false
}

func requiredSeparator(this *model.Block, next *model.Block) bool {
	if next == nil {
		return false
	}
	if this.Kind == model.BlockCallout && (next.Kind == model.BlockQuote || isPlainTextBlock(next)) {
		return true
	}
	isPipe := this.Kind == model.BlockTable && this.Table != nil && !this.Table.WasHTML
	nextPipe := next.Kind == model.BlockTable && next.Table != nil && !next.Table.WasHTML
	isImg := this.Kind == model.BlockImage
	nextImg := next.Kind == model.BlockImage
	if !isPipe && !isImg && !isPlainTextBlock(this) {
		return false
	}
	return isPipe || isPlainTextBlock(next) || nextPipe || (isImg && !nextImg)
}

func optionalSeparator(this *model.Block, next *model.Block) bool {
	if isBlankBlock(this) || next == nil {
		return false
	}
	if this.Kind == model.BlockTable {
		// A blank after an HTML table is optional. Restore the separator
		// that appendParsedBlocks consumed, without adding one to tight input.
		return this.SourceEndLine > 0 && next.SourceLine > this.SourceEndLine+1
	}
	if this.Kind.IsList() && next.Kind.IsList() {
		return false
	}
	return true
}

func needsSeparator(this *model.Block, next *model.Block) bool {
	if next != nil && (next.QuoteNewGroup || next.QuoteSharedDepth > 0) && effectiveQuoteDepth(this) > 0 {
		return true
	}
	return requiredSeparator(this, next) || optionalSeparator(this, next)
}

func swallowableSeparator(this *model.Block, next *model.Block) bool {
	if isBlankBlock(this) || next == nil {
		return false
	}
	if needsSeparator(this, next) {
		return true
	}
	// Loose Markdown lists (`- a\n\n- b`, including nested child lists) and HTML tables
	// followed by a blank line should not synthesize stray empty paragraph blocks.
	if this.Kind.IsList() && next.Kind.IsList() {
		return true
	}
	if this.Kind == model.BlockTable {
		return true
	}
	return false
}

// Keep blank lines visible to the parser (notably before indented code).
// Once the next nonblank block is known, only the first blank of a run
// may be a separator. Nested fragments are normalized by the outer parse.
func appendParsedBlocks(blocks []model.Block, collapse bool, additions ...model.Block) []model.Block {
	if !collapse {
		return append(blocks, additions...)
	}
	for i := range additions {
		next := &additions[i]
		n := len(blocks)
		if n >= 2 && isBlankBlock(&blocks[n-1]) && !isBlankBlock(next) {
			first := n - 1
			for first > 0 && isBlankBlock(&blocks[first-1]) {
				first--
			}
			if first > 0 && swallowableSeparator(&blocks[first-1], next) {
				copy(blocks[first:], blocks[first+1:])
				blocks = blocks[:n-1]
			}
		}
		blocks = append(blocks, *next)
	}
	return blocks
}

type listNumbering struct {
	levels []struct {
		indent int
		num    int
	}
}

func (n *listNumbering) advance(b *model.Block) (num int, continued bool, isNumbered bool) {
	if !b.Kind.IsList() {
		for len(n.levels) > 0 && n.levels[len(n.levels)-1].indent >= b.Indent {
			n.levels = n.levels[:len(n.levels)-1]
		}
		return 0, false, false
	}
	for len(n.levels) > 0 && n.levels[len(n.levels)-1].indent > b.Indent {
		n.levels = n.levels[:len(n.levels)-1]
	}
	if b.Kind != model.BlockNumbered {
		if len(n.levels) > 0 && n.levels[len(n.levels)-1].indent == b.Indent {
			n.levels = n.levels[:len(n.levels)-1]
		}
		return 0, false, false
	}
	if len(n.levels) > 0 && n.levels[len(n.levels)-1].indent == b.Indent {
		n.levels[len(n.levels)-1].num++
		return n.levels[len(n.levels)-1].num, true, true
	}
	start := b.ListIndex
	if start <= 0 {
		start = 1
	}
	n.levels = append(n.levels, struct {
		indent int
		num    int
	}{indent: b.Indent, num: start})
	return start, false, true
}

func (n *listNumbering) next(b *model.Block) int {
	return n.nextWithAfterBlank(b, false)
}

func (n *listNumbering) nextWithAfterBlank(b *model.Block, afterBlank bool) int {
	val, continued, isOrd := n.advance(b)
	if !isOrd {
		return 0
	}
	if continued && (b.ListIndex > 1 || afterBlank && b.ListIndex == 1) && b.ListIndex != val {
		n.levels[len(n.levels)-1].num = b.ListIndex
		return b.ListIndex
	}
	return val
}

func normalizeImportedStarts(blocks []model.Block) {
	var num listNumbering
	afterBlank := false
	for i := range blocks {
		b := &blocks[i]
		if isBlankBlock(b) {
			afterBlank = true
			continue
		}
		val, continued, isOrd := num.advance(b)
		if isOrd {
			// Repeated "1." markers and consecutive numbers stay automatic.
			// A deliberate jump starts a new run at that exact number.
			if continued && b.ListIndex != val && (b.ListIndex > 1 || afterBlank && b.ListIndex == 1) {
				num.levels[len(num.levels)-1].num = b.ListIndex
			} else if continued || b.ListIndex == 1 {
				b.ListIndex = 0
			}
		}
		afterBlank = false
	}
}
