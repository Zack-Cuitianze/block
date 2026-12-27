package markdown

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"block/internal/model"
)

// SerializeMarkdown serializes a model.Doc back to Markdown.
// Untouched documents return CleanRaw verbatim; untouched blocks retain CleanSource.
func SerializeMarkdown(doc *model.Doc) string {
	return serializeMarkdown(doc, nil)
}

// Adjacent source lines can be separate editor blocks. An edit elsewhere
// must not turn their original line break into a paragraph break.
func adjacentCleanBlocks(prev, next *model.Block) bool {
	return prev.SourceEndLine > 0 && next.SourceLine == prev.SourceEndLine+1 &&
		!prev.Dirty && !next.Dirty && prev.CleanSource != "" && next.CleanSource != ""
}

// MatchesSerialized avoids a second document-sized string when undo
// compares plain paragraphs against disk. Fall back to the writer for
// references, formatting or layouts whose separators depend on context.
func (c *Codec) MatchesSerialized(doc *model.Doc, saved string) bool {
	if doc == nil || doc.BOM || doc.CleanRaw != "" || doc.References != nil || doc.TrailingLine == "" || len(doc.Blocks) < 2 {
		return c.Serialize(doc) == saved
	}
	eol := "\n"
	if doc.TrailingLine == "\r\n" {
		eol = "\r\n"
	}
	rest := saved
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.Kind != model.BlockParagraph || b.Indent != 0 || b.QuoteDepth != 0 || len(b.Spans) != 1 {
			return c.Serialize(doc) == saved
		}
		if i > 0 && !adjacentCleanBlocks(&doc.Blocks[i-1], b) {
			var ok bool
			if rest, ok = strings.CutPrefix(rest, eol); !ok {
				return false
			}
		}
		var line string
		if !b.Dirty && b.CleanSource != "" {
			if !isSimplePlainCleanParagraph(b, b.CleanSource) {
				return c.Serialize(doc) == saved
			}
			var terminated bool
			line, terminated = strings.CutSuffix(b.CleanSource, "\n")
			if !terminated && i == len(doc.Blocks)-1 {
				return rest == line
			}
		} else {
			text, ok := literalInlineText(b.Spans)
			if !ok || text == "" {
				return c.Serialize(doc) == saved
			}
			line = text
			// Inline syntax (including dollar signs) was already
			// excluded. The remaining block markers all start in ASCII.
			if text[0] < utf8.RuneSelf {
				line = escapeLiteralParagraphPrefix(text)
			}
		}
		if eol == "\r\n" {
			line = strings.TrimSuffix(line, "\r")
		}
		var ok bool
		if rest, ok = strings.CutPrefix(rest, line); !ok {
			return false
		}
		if rest, ok = strings.CutPrefix(rest, eol); !ok {
			return false
		}
	}
	return rest == ""
}

func serializeMarkdown(doc *model.Doc, sourceRanges *[]sourceLineRange) string {
	if doc == nil || len(doc.Blocks) == 0 {
		return ""
	}
	prefix := ""
	if doc.BOM {
		prefix = "\uFEFF"
	}
	if len(doc.Blocks) == 1 && isBlankBlock(&doc.Blocks[0]) && !doc.Blocks[0].Dirty && doc.CleanRaw == "" {
		return prefix
	}

	var defs map[string]refDef
	if strings.Contains(doc.CleanRaw, "]:") {
		defs, _ = collectRefDefs(strings.TrimPrefix(decodeRawBlockGuard(doc.CleanRaw), "\uFEFF"))
	}

	var cleanValid []int8
	if doc.CleanRaw != "" {
		cleanValid = make([]int8, len(doc.Blocks))
		if isDocUntouchedWithCache(doc, defs, cleanValid) {
			return doc.CleanRaw
		}
	}
	if len(doc.Blocks) == 1 && isBlankBlock(&doc.Blocks[0]) {
		return prefix
	}

	var out strings.Builder
	var num listNumbering
	var listStack []int
	blocks := doc.Blocks
	line, lineCursor := 1, 0
	if sourceRanges != nil {
		*sourceRanges = make([]sourceLineRange, len(blocks))
	}

	// Only trust a source that resolves to the current block with the
	// definitions that will actually be written to this document.
	var rewriteCleanValid []int8
	if len(defs) > 0 {
		rewriteCleanValid = make([]int8, len(doc.Blocks))
	} else {
		rewriteCleanValid = cleanValid
	}
	survivingDefs, capacity := planMarkdownWrite(blocks)
	references := planReferenceWrite(doc)
	if len(references.defs) != 0 {
		if survivingDefs == nil {
			survivingDefs = references.defs
		} else {
			maps.Copy(survivingDefs, references.defs)
		}
	}
	if doc.CleanRaw != "" {
		capacity = len(doc.CleanRaw) + 64
	}
	if capacity > 0 {
		out.Grow(capacity)
	}

	afterBlank := false
	nextContent := 0
	for i := 0; i < len(blocks); i++ {
		b := &blocks[i]
		n := 0
		blank := isBlankBlock(b)
		if blank {
			afterBlank = true
		} else {
			n = num.nextWithAfterBlank(b, afterBlank)
			afterBlank = false
		}
		for len(listStack) > 0 && !blank && b.Indent <= listStack[len(listStack)-1] {
			if b.Kind.IsList() && b.Indent == listStack[len(listStack)-1] {
				listStack = listStack[:len(listStack)-1]
				break
			}
			listStack = listStack[:len(listStack)-1]
		}
		inListChild := len(listStack) > 0 && b.Indent > listStack[len(listStack)-1]
		if b.Kind.IsList() {
			listStack = append(listStack, b.Indent)
		}

		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		wantSep := false
		if i > 0 {
			if blank {
				// Look ahead only once per run of blanks, without a per-block pointer array.
				if nextContent <= i {
					nextContent = i + 1
					for nextContent < len(blocks) && isBlankBlock(&blocks[nextContent]) {
						nextContent++
					}
				}
				var next *model.Block
				if nextContent < len(blocks) {
					next = &blocks[nextContent]
				}
				wantSep = swallowableSeparator(&blocks[i-1], next)
			} else {
				wantSep = !adjacentCleanBlocks(&blocks[i-1], b) && needsSeparator(&blocks[i-1], b)
			}
		}
		if gap, preserved := references.before[i]; preserved {
			out.WriteString(gap)
		} else if wantSep {
			prevQ := effectiveQuoteDepth(&blocks[i-1])
			curQ := effectiveQuoteDepth(b)
			if prevQ > 0 && curQ > 0 {
				if b.QuoteNewGroup || b.Indent != blocks[i-1].Indent {
					if !strings.HasSuffix(out.String(), "\n\n") {
						out.WriteByte('\n')
					}
				} else if b.QuoteTightBefore && curQ > prevQ {
					// Tightly nested blockquote (e.g. "> A\n> > B"): keep single newline without inserting ">\n".
				} else {
					indent := ""
					if b.Indent > 0 {
						indent = strings.Repeat(" ", b.Indent)
					}
					shared := min(prevQ, curQ)
					if b.QuoteSharedDepth > 0 {
						shared = min(shared, b.QuoteSharedDepth)
					}
					qSep := indent + strings.TrimRight(strings.Repeat("> ", shared), " ") + "\n"
					if !strings.HasSuffix(out.String(), "\n"+qSep) && !strings.HasSuffix(out.String(), "\n\n") {
						out.WriteString(qSep)
					}
				}
			} else if !strings.HasSuffix(out.String(), "\n\n") {
				out.WriteByte('\n')
			}
		}

		blockStart := out.Len()
		if src := references.edited[i]; src != "" {
			out.WriteString(src)
		} else if !references.conflict(b) && canUseCleanSourceCached(b, i == 0, n, references.defs, rewriteCleanValid, i) {
			out.WriteString(b.CleanSource)
		} else if len(defs) > 0 && doc.References == nil && canUseCleanSourceCached(b, i == 0, n, defs, cleanValid, i) {
			if expanded, ok := expandRefLinksInBlockCleanSource(b, defs, i == 0, n); ok {
				out.WriteString(expanded)
			} else if extraQ := extraQuotePrefixCount(b); extraQ > 0 {
				var sub strings.Builder
				serializeBlockWithCtxDefs(b, i == 0, n, inListChild, survivingDefs, &sub)
				prefixQuoteLines(sub.String(), extraQ, &out)
			} else {
				serializeBlockWithCtxDefs(b, i == 0, n, inListChild, survivingDefs, &out)
			}
		} else if extraQ := extraQuotePrefixCount(b); extraQ > 0 {
			var sub strings.Builder
			serializeBlockWithCtxDefs(b, i == 0, n, inListChild, survivingDefs, &sub)
			prefixQuoteLines(sub.String(), extraQ, &out)
		} else {
			serializeBlockWithCtxDefs(b, i == 0, n, inListChild, survivingDefs, &out)
		}
		if sourceRanges != nil {
			serialized := out.String()
			line += strings.Count(serialized[lineCursor:blockStart], "\n")
			chunk := serialized[blockStart:]
			if chunk != "" {
				(*sourceRanges)[i] = sourceLineRange{line, line + countCleanLines(chunk) - 1}
			}
			line += strings.Count(chunk, "\n")
			lineCursor = len(serialized)
		}
	}

	if gap := references.before[len(blocks)]; gap != "" {
		if !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(gap)
	}
	res := out.String()
	// Respect explicit lack of trailing newline if original file had none.
	if (doc.BOM || doc.LineEnding != "" || doc.CleanRaw != "" || doc.References != nil) && doc.TrailingLine == "" && !isBlankBlock(&blocks[len(blocks)-1]) {
		res = trimOneLineEnding(res)
	}
	if doc.LineEnding == "\r\n" || doc.TrailingLine == "\r\n" {
		res = strings.ReplaceAll(strings.ReplaceAll(res, "\r\n", "\n"), "\n", "\r\n")
	}
	return prefix + res
}

func isDocUntouchedWithCache(doc *model.Doc, defs map[string]refDef, cleanValid []int8) bool {
	if doc.CleanRaw == "" || len(doc.Blocks) == 0 {
		return false
	}
	for i := range doc.Blocks {
		if doc.Blocks[i].Dirty || doc.Blocks[i].CleanSource == "" {
			return false
		}
	}
	decoded := strings.TrimPrefix(decodeRawBlockGuard(doc.CleanRaw), "\uFEFF")
	cursor := 0
	var num listNumbering
	afterBlank := false
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		n := 0
		if isBlankBlock(b) {
			afterBlank = true
		} else {
			n = num.nextWithAfterBlank(b, afterBlank)
			afterBlank = false
		}
		if !canUseCleanSourceCached(b, i == 0, n, defs, cleanValid, i) {
			return false
		}
		idx := strings.Index(decoded[cursor:], b.CleanSource)
		if idx < 0 {
			return false
		}
		gap := decoded[cursor : cursor+idx]
		if !isIgnorableCleanGap(gap, defs, i > 0) {
			return false
		}
		cursor += idx + len(b.CleanSource)
	}
	tail := decoded[cursor:]
	return isIgnorableCleanGap(tail, defs, false)
}

func isIgnorableCleanGap(gap string, defs map[string]refDef, allowSeparator bool) bool {
	if gap == "" {
		return true
	}
	if strings.TrimSpace(gap) == "" {
		return allowSeparator && countCleanLines(gap) == 1
	}
	if len(defs) == 0 {
		return false
	}
	lines := splitLinesInclusive(gap)
	i := 0
	for i < len(lines) {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}
		if label, _, count, ok := parseRefDefLines(lines[i:]); ok {
			if _, exists := defs[label]; exists {
				i += count
				continue
			}
		}
		return false
	}
	return true
}

func canUseCleanSourceCached(b *model.Block, isFirst bool, listNum int, defs map[string]refDef, cache []int8, idx int) bool {
	if cache != nil && idx >= 0 && idx < len(cache) {
		switch cache[idx] {
		case 1:
			return true
		case -1:
			return false
		}
	}
	ok := canUseCleanSource(b, isFirst, listNum, defs)
	if cache != nil && idx >= 0 && idx < len(cache) {
		if ok {
			cache[idx] = 1
		} else {
			cache[idx] = -1
		}
	}
	return ok
}

func canUseCleanSource(b *model.Block, isFirst bool, listNum int, defs map[string]refDef) bool {
	if b.Dirty || b.CleanSource == "" {
		return false
	}
	if b.Kind == model.BlockCode && b.Language == "yaml-frontmatter" && (!isFirst || b.Indent > 0 || b.QuoteDepth > 0) {
		return false
	}
	if b.Kind == model.BlockNumbered && listNum > 0 {
		if m, ok := classifyListMarker(trimLineEnding(b.CleanSource)); ok && m.kind == model.BlockNumbered {
			if m.start != listNum {
				return false
			}
		}
	}
	return blockMatchesCleanSource(b, defs)
}

func expandRefLinksInBlockCleanSource(b *model.Block, defs map[string]refDef, isFirst bool, listNum int) (string, bool) {
	if b == nil || b.CleanSource == "" || len(defs) == 0 || !strings.ContainsRune(b.CleanSource, '[') {
		return "", false
	}
	src := b.CleanSource
	prefixLen := 0
	if b.Kind.IsList() {
		firstLine := src
		if nl := strings.IndexByte(src, '\n'); nl >= 0 {
			firstLine = src[:nl]
		}
		firstLine = trimLineEnding(firstLine)
		if m, ok := classifyListMarker(firstLine); ok && len(m.body) <= len(firstLine) {
			prefixLen = len(firstLine) - len(m.body)
		}
	} else if b.Kind == model.BlockCallout {
		if nl := strings.IndexByte(src, '\n'); nl >= 0 {
			firstLine := strings.TrimLeft(trimLineEnding(src[:nl]), " ")
			if strings.HasPrefix(firstLine, ">") {
				prefixLen = nl + 1
			}
		}
	}
	escapePipe := b.Kind == model.BlockTable
	verify := func(cand string) (string, bool) {
		bCopy := *b
		bCopy.CleanSource = cand
		if canUseCleanSource(&bCopy, isFirst, listNum, nil) {
			return cand, true
		}
		return "", false
	}
	if expandedBody, changed := expandRefLinksInText(src[prefixLen:], defs, escapePipe); changed {
		if cand, ok := verify(src[:prefixLen] + expandedBody); ok {
			return cand, true
		}
	}
	if strings.ContainsRune(src[prefixLen:], '\n') {
		var lineOut strings.Builder
		lineOut.WriteString(src[:prefixLen])
		anyChanged := false
		for _, ln := range splitLinesInclusive(src[prefixLen:]) {
			if exp, ch := expandRefLinksInText(ln, defs, escapePipe); ch {
				lineOut.WriteString(exp)
				anyChanged = true
			} else {
				lineOut.WriteString(ln)
			}
		}
		if anyChanged {
			if cand, ok := verify(lineOut.String()); ok {
				return cand, true
			}
		}
	}
	return "", false
}

type referenceWritePlan struct {
	defs   map[string]refDef
	before map[int]string // original separators around references
	edited map[int]string // verified inline text edits beside unchanged links
}

// A literal definition pasted from another note must not shadow a link
// already in this note. Serialize its visible text with bracket escaping.
func (p referenceWritePlan) conflict(b *model.Block) bool {
	if len(p.defs) == 0 || b.Kind != model.BlockParagraph || !strings.Contains(b.CleanSource, "]:") {
		return false
	}
	label, _, _, _ := parseRefDefLines(splitLinesInclusive(b.CleanSource))
	_, conflict := p.defs[label]
	return conflict
}

// A rich-text edit, a partial copy or a list conversion can leave no clean
// source. Follow the actual labels on surviving spans, never infer a label
// from two links sharing a URL.
func collectBlockBindings(b *model.Block, defs map[string]refDef, used map[string]bool) {
	mark := func(key, url, title string) {
		if boundLabel(defs, key, url, title) != "" {
			used[key] = true
		}
	}
	mark(b.ImageRef, b.ImageSrc, b.ImageTitle)
	visit := func(spans []model.Span) {
		for i := range spans {
			sp := &spans[i]
			mark(sp.LinkRef, sp.Link, sp.LinkTitle)
			mark(sp.ImageRef, sp.ImageSrc, sp.ImageTitle)
		}
	}
	visit(b.Spans)
	if b.Table != nil {
		for _, row := range b.Table.Rows {
			for i := range row {
				visit(row[i].Spans)
			}
		}
	}
}

func planReferenceWrite(doc *model.Doc) referenceWritePlan {
	refs := doc.References
	if refs == nil || len(refs.Lines) == 0 {
		return referenceWritePlan{}
	}
	lines := splitLinesInclusive(refs.Markdown)
	defs := make(map[string]refDef)
	labels := make([]string, 0, len(refs.Lines))
	for i := 0; i < len(refs.Lines); {
		label, def, count, ok := parseRefDefLines(lines[refs.Lines[i]-1:])
		if !ok {
			return referenceWritePlan{}
		}
		if _, exists := defs[label]; !exists {
			defs[label] = def
		}
		for range count {
			labels = append(labels, label)
		}
		i += count
	}

	used := make(map[string]bool)
	plan := referenceWritePlan{defs: defs, before: make(map[int]string)}
	var num listNumbering
	afterBlank := false
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if isBlankBlock(b) {
			afterBlank = true
			continue
		}
		n := num.nextWithAfterBlank(b, afterBlank)
		afterBlank = false
		collectBlockBindings(b, defs, used)
		src := b.CleanSource
		if b.Dirty {
			src = editedReferenceParagraph(b, lines, defs)
			if src == "" {
				continue
			}
			if plan.edited == nil {
				plan.edited = make(map[int]string)
			}
			plan.edited[i] = src
		} else if !strings.ContainsRune(src, '[') || !canUseCleanSource(b, i == 0, n, defs) {
			continue
		}
		parseBlocksWithDefsAndUsedAt(src, defs, nil, used, 1, 0)
		// Consecutive lines of references may deliberately form one
		// paragraph. Don't introduce blank lines between those lines.
		if i > 0 && isPlainTextBlock(b) && isPlainTextBlock(&doc.Blocks[i-1]) &&
			doc.Blocks[i-1].SourceEndLine > 0 && b.SourceLine == doc.Blocks[i-1].SourceEndLine+1 {
			plan.before[i] = ""
		}
	}
	if len(used) == 0 {
		return referenceWritePlan{}
	}
	// Keep repeated definitions in their exact order and positions. Do
	// not restore any text the user deleted between two original blocks.
	pos := 0
	if len(used) == len(defs) {
		for i := 0; i <= len(doc.Blocks) && pos < len(refs.Lines); i++ {
			start, end := 1, len(lines)+1
			if i > 0 {
				start = doc.Blocks[i-1].SourceEndLine + 1
			}
			if i < len(doc.Blocks) {
				end = doc.Blocks[i].SourceLine
			}
			if start < 1 || end > len(lines)+1 || start > refs.Lines[pos] || refs.Lines[pos] >= end {
				continue
			}
			gap := strings.Join(lines[start-1:end-1], "")
			if !isIgnorableCleanGap(gap, defs, true) {
				break
			}
			plan.before[i] = gap
			for pos < len(refs.Lines) && refs.Lines[pos] < end {
				pos++
			}
		}
		if pos == len(refs.Lines) {
			return plan
		}
	}
	// After a structural edit the original gaps may no longer be safe.
	// Keep only definitions still referenced by surviving source blocks.
	maps.DeleteFunc(defs, func(label string, _ refDef) bool { return !used[label] })
	var tail strings.Builder
	if len(doc.Blocks) > 0 && !isBlankBlock(&doc.Blocks[len(doc.Blocks)-1]) {
		tail.WriteByte('\n')
	}
	for i, line := range refs.Lines {
		if used[labels[i]] {
			tail.WriteString(lines[line-1])
		}
	}
	plan.before = map[int]string{len(doc.Blocks): tail.String()}
	return plan
}

// Retain the original reference spelling for a simple edit beside a
// link. Never infer a label from a URL or rewrite a changed link.
func editedReferenceParagraph(b *model.Block, lines []string, defs map[string]refDef) string {
	if b.Kind != model.BlockParagraph || b.SourceLine < 1 || b.SourceLine > len(lines) || b.SourceLine != b.SourceEndLine {
		return ""
	}
	src := lines[b.SourceLine-1]
	if !strings.ContainsRune(src, '[') {
		return ""
	}
	used := make(map[string]bool)
	orig := parseBlocksWithDefsAndUsedAt(src, defs, nil, used, 1, 0)
	if len(used) == 0 || len(orig) != 1 || orig[0].Kind != b.Kind || len(orig[0].Spans) == 0 {
		return ""
	}
	old, current := orig[0].Spans, b.Spans
	plain := func(s model.Span) bool { return s == (model.Span{Text: s.Text}) }
	if len(current) > len(old) && plain(current[0]) && !plain(old[0]) {
		src = serializeInlineWithDefs(current[:1], defs) + src
		current = current[1:]
	}
	if len(current) > len(old) && plain(current[len(current)-1]) && !plain(old[len(old)-1]) {
		body := trimLineEnding(src)
		src = body + serializeInlineWithDefs(current[len(current)-1:], defs) + src[len(body):]
		current = current[:len(current)-1]
	}
	if len(current) != len(old) {
		return ""
	}
	var edited strings.Builder
	cursor := 0
	for i, span := range old {
		next := current[i]
		if !plain(span) || !plain(next) {
			if span != next {
				return ""
			}
			continue
		}
		offset := strings.Index(src[cursor:], span.Text)
		if offset < 0 {
			return ""
		}
		offset += cursor
		edited.WriteString(src[cursor:offset])
		if span == next {
			edited.WriteString(span.Text)
		} else {
			edited.WriteString(serializeInlineWithDefs(current[i:i+1], defs))
		}
		cursor = offset + len(span.Text)
	}
	edited.WriteString(src[cursor:])
	candidate := *b
	candidate.CleanSource, candidate.Dirty = edited.String(), false
	if !blockMatchesCleanSource(&candidate, defs) {
		return ""
	}
	return candidate.CleanSource
}

// Find surviving literal reference definitions, so newly serialized text
// cannot accidentally turn into links. Use the same pass to size the output:
// after a keystroke most blocks still have their original source.
func planMarkdownWrite(blocks []model.Block) (map[string]refDef, int) {
	var surviving map[string]refDef
	size := 0
	for i := range blocks {
		b := &blocks[i]
		if !b.Dirty && b.CleanSource != "" {
			size += len(b.CleanSource) + 1
		} else {
			size += len(b.Code) + 2
			for _, sp := range b.Spans {
				size += len(sp.Text)
			}
		}
		if b.Kind != model.BlockParagraph || b.Indent > 3 || b.QuoteDepth > 0 || b.Dirty || b.CleanSource == "" {
			continue
		}
		if !strings.Contains(b.CleanSource, "]:") {
			continue
		}
		cand := splitLinesInclusive(b.CleanSource)
		if i+1 < len(blocks) {
			nb := &blocks[i+1]
			if nb.Kind == model.BlockParagraph && !nb.Dirty && nb.CleanSource != "" {
				cand = append(cand, splitLinesInclusive(nb.CleanSource)...)
			}
		}
		if label, def, _, ok := parseRefDefLines(cand); ok {
			if surviving == nil {
				surviving = make(map[string]refDef)
			}
			if _, exists := surviving[label]; !exists {
				surviving[label] = def
			}
		}
	}
	// Bound speculative growth for external documents with stale source.
	if len(blocks) <= 1 && size < 64 {
		return surviving, 0
	}
	return surviving, min(size+64, 16<<20)
}

func expandBlockRefCleanSources(blocks []model.Block, cleanRaw string) {
	if len(blocks) == 0 || !strings.Contains(cleanRaw, "]:") {
		return
	}
	defs, _ := collectRefDefs(strings.TrimPrefix(decodeRawBlockGuard(cleanRaw), "\uFEFF"))
	if len(defs) == 0 {
		return
	}
	var num listNumbering
	afterBlank := false
	for i := range blocks {
		b := &blocks[i]
		n := 0
		if isBlankBlock(b) {
			afterBlank = true
		} else {
			n = num.nextWithAfterBlank(b, afterBlank)
			afterBlank = false
		}
		if b.Dirty || b.CleanSource == "" {
			continue
		}
		if canUseCleanSource(b, i == 0, n, nil) {
			continue
		}
		if canUseCleanSource(b, i == 0, n, defs) {
			if expanded, ok := expandRefLinksInBlockCleanSource(b, defs, i == 0, n); ok {
				b.CleanSource = expanded
				continue
			}
		}
		b.CleanSource = ""
		b.Dirty = true
	}
}

func effectiveQuoteDepth(b *model.Block) int {
	if b == nil {
		return 0
	}
	if b.Kind == model.BlockQuote && b.QuoteDepth < 1 {
		return 1
	}
	return b.QuoteDepth
}

func extraQuotePrefixCount(b *model.Block) int {
	if b == nil || b.QuoteDepth <= 0 {
		return 0
	}
	if b.Kind == model.BlockQuote {
		return max(b.QuoteDepth-1, 0)
	}
	return b.QuoteDepth
}

func prefixQuoteLines(raw string, depth int, out *strings.Builder) {
	if depth <= 0 || raw == "" {
		out.WriteString(raw)
		return
	}
	fullPrefix := strings.Repeat("> ", depth)
	barePrefix := strings.TrimRight(fullPrefix, " ")
	trimmed := strings.TrimSuffix(raw, "\n")
	for _, line := range strings.Split(trimmed, "\n") {
		if line == "" {
			out.WriteString(barePrefix)
		} else {
			out.WriteString(fullPrefix)
			out.WriteString(line)
		}
		out.WriteByte('\n')
	}
}

type cleanBlockCacheEntry struct {
	single bool
	block  model.Block
}

var (
	cleanBlockCacheMu sync.RWMutex
	cleanBlockCache   = make(map[string]cleanBlockCacheEntry)
)

const (
	cleanBlockCacheMaxEntries = 4096
	cleanBlockCacheMaxLen     = 16384
)

func isSimplePlainCleanParagraph(b *model.Block, clean string) bool {
	if b.Kind != model.BlockParagraph || b.Indent != 0 || b.QuoteDepth != 0 {
		return false
	}
	nl := strings.IndexByte(clean, '\n')
	if nl >= 0 && nl != len(clean)-1 {
		return false
	}
	line := trimLineEnding(clean)
	if isBlankBlock(b) {
		return strings.TrimSpace(line) == ""
	}
	if len(b.Spans) != 1 {
		return false
	}
	sp := b.Spans[0]
	if sp.Marks != 0 || sp.Link != "" || sp.FGColor != "" || sp.BGColor != "" || sp.Text != line || line == "" {
		return false
	}
	if line[0] == ' ' || line[len(line)-1] == ' ' {
		return false
	}
	return !strings.ContainsAny(line, "#>-*_~`[]<&\\!$|:.)\t+=")
}

func blockMatchesCleanSource(b *model.Block, defs map[string]refDef) bool {
	clean := b.CleanSource
	expectedIndent := b.Indent
	if b.Indent >= 4 && b.Kind != model.BlockCode && b.Kind != model.BlockRawHTML && !strings.HasPrefix(strings.TrimSpace(clean), "<p ") {
		var sb strings.Builder
		for _, ln := range splitLinesInclusive(clean) {
			sb.WriteString(stripColumns(ln, b.Indent))
		}
		clean = sb.String()
		expectedIndent = 0
	} else if isSimplePlainCleanParagraph(b, clean) {
		return true
	}

	var p *model.Block
	if (len(defs) == 0 || !strings.ContainsRune(clean, '[')) && len(clean) <= cleanBlockCacheMaxLen {
		cleanBlockCacheMu.RLock()
		entry, hit := cleanBlockCache[clean]
		cleanBlockCacheMu.RUnlock()
		if !hit {
			parsed := parseBlocksWithDefs(clean, nil, nil)
			if len(parsed) == 1 {
				entry = cleanBlockCacheEntry{single: true, block: parsed[0]}
			}
			cleanBlockCacheMu.Lock()
			if len(cleanBlockCache) >= cleanBlockCacheMaxEntries {
				clear(cleanBlockCache)
			}
			cleanBlockCache[clean] = entry
			cleanBlockCacheMu.Unlock()
		}
		if !entry.single {
			return false
		}
		p = &entry.block
	} else {
		parsed := parseBlocksWithDefs(clean, defs, nil)
		if len(parsed) != 1 {
			// Multi-block clean source is only valid if it was a single list item or raw block.
			return false
		}
		p = &parsed[0]
	}

	if p.Kind != b.Kind || p.Checked != b.Checked || p.Callout != b.Callout {
		return false
	}
	if effectiveQuoteDepth(p) != effectiveQuoteDepth(b) {
		return false
	}
	if p.Language != b.Language || p.Code != b.Code {
		return false
	}
	if p.ImageSrc != b.ImageSrc || p.ImageAlt != b.ImageAlt || p.ImageTitle != b.ImageTitle || p.ImageWidth != b.ImageWidth || p.ImageAlign != b.ImageAlign || p.ImageCrop != b.ImageCrop || p.ImagePoster != b.ImagePoster {
		return false
	}
	if p.Indent != expectedIndent {
		return false
	}
	if !spansEqual(p.Spans, b.Spans) {
		return false
	}
	if (p.Table == nil) != (b.Table == nil) {
		return false
	}
	if p.Table != nil && !tablesEqual(p.Table, b.Table) {
		return false
	}
	return true
}

func tablesEqual(a, b *model.TableData) bool {
	if a.WasHTML != b.WasHTML || a.NoHeaderRow != b.NoHeaderRow || a.HeaderCol != b.HeaderCol ||
		len(a.Rows) != len(b.Rows) || len(a.Aligns) != len(b.Aligns) || len(a.Widths) != len(b.Widths) {
		return false
	}
	for i := range a.Aligns {
		if a.Aligns[i] != b.Aligns[i] {
			return false
		}
	}
	for i := range a.Widths {
		if a.Widths[i] != b.Widths[i] {
			return false
		}
	}
	for r := range a.Rows {
		if len(a.Rows[r]) != len(b.Rows[r]) {
			return false
		}
		for c := range a.Rows[r] {
			if a.Rows[r][c].Align != b.Rows[r][c].Align || a.Rows[r][c].Tint != b.Rows[r][c].Tint || a.Rows[r][c].Header != b.Rows[r][c].Header {
				return false
			}
			if !spansEqual(a.Rows[r][c].Spans, b.Rows[r][c].Spans) {
				return false
			}
		}
	}
	return true
}

func codeFence(lang, code string) string {
	var marker byte = '`'
	if strings.ContainsRune(lang, '`') {
		marker = '~'
	}
	longest, run := 2, 0
	for i := 0; i < len(code); i++ {
		if code[i] == marker {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat(string(marker), longest+1)
}

func serializeBlockWithCtxDefs(b *model.Block, isFirst bool, listNum int, inListChild bool, reservedDefs map[string]refDef, out *strings.Builder) {
	switch b.Kind {
	case model.BlockDivider:
		out.WriteString(strings.Repeat(" ", b.Indent))
		out.WriteString("***\n")

	case model.BlockImage:
		serializeImageBlock(b, reservedDefs, out)

	case model.BlockCallout, model.BlockQuote:
		indentStr := strings.Repeat(" ", b.Indent)
		if b.Kind == model.BlockCallout {
			tag := string(b.Callout)
			if tag == "" {
				tag = string(model.CalloutNote)
			}
			out.WriteString(indentStr)
			out.WriteString("> [!")
			out.WriteString(tag)
			out.WriteString("]\n")
		}
		lines := serializeSafeBlockLinesDefs(b.Spans, false, b.Kind == model.BlockQuote, reservedDefs)
		if len(lines) == 0 && b.Kind == model.BlockQuote {
			out.WriteString(indentStr)
			out.WriteString("> \n")
			return
		}
		for _, lineStr := range lines {
			out.WriteString(indentStr)
			if lineStr == "" {
				out.WriteString(">\n")
			} else {
				out.WriteString("> ")
				out.WriteString(lineStr)
				out.WriteByte('\n')
			}
		}

	case model.BlockCode:
		if b.Language == "yaml-frontmatter" && isFirst && b.Indent == 0 {
			inner := strings.Split(b.Code, "\n")
			hasClose := false
			for _, l := range inner {
				if isFrontmatterClose(l) {
					hasClose = true
					break
				}
			}
			if !hasClose && looksLikeFrontmatter(inner) {
				out.WriteString("---\n")
				if b.Code != "" {
					out.WriteString(b.Code)
					out.WriteByte('\n')
				}
				out.WriteString("---\n")
				return
			}
		}
		if b.Language == "math" {
			pad := strings.Repeat(" ", minInt(b.Indent, 3))
			out.WriteString(pad)
			out.WriteString("$$\n")
			if b.Code != "" {
				for _, l := range strings.Split(b.Code, "\n") {
					out.WriteString(pad)
					out.WriteString(l)
					out.WriteByte('\n')
				}
			}
			out.WriteString(pad)
			out.WriteString("$$\n")
			return
		}
		lang := b.Language
		if lang == "yaml-frontmatter" {
			lang = "yaml"
		}
		fence := codeFence(lang, b.Code)
		pad := strings.Repeat(" ", minInt(b.Indent, 3))
		if b.Indent > 3 {
			pad = strings.Repeat(" ", b.Indent)
		}
		out.WriteString(pad)
		out.WriteString(fence)
		out.WriteString(lang)
		out.WriteByte('\n')
		if b.Code != "" {
			for _, l := range strings.Split(b.Code, "\n") {
				out.WriteString(pad)
				out.WriteString(l)
				out.WriteByte('\n')
			}
		}
		out.WriteString(pad)
		out.WriteString(fence)
		out.WriteByte('\n')

	case model.BlockTable:
		if b.Table != nil {
			serializeTableWithDefs(b.Table, reservedDefs, out)
		}

	case model.BlockRawHTML:
		out.WriteString(b.Code)
		if !strings.HasSuffix(b.Code, "\n") {
			out.WriteByte('\n')
		}

	case model.BlockHeading1, model.BlockHeading2, model.BlockHeading3, model.BlockHeading4, model.BlockHeading5, model.BlockHeading6:
		level := b.Kind.HeadingLevel()
		out.WriteString(strings.Repeat(" ", b.Indent))
		out.WriteString(strings.Repeat("#", level))
		out.WriteByte(' ')
		out.WriteString(escapeHeadingInline(serializeInlineWithDefs(b.Spans, reservedDefs)))
		out.WriteByte('\n')

	case model.BlockBullet, model.BlockNumbered, model.BlockTodo:
		marker := "- "
		if b.Kind == model.BlockNumbered {
			if listNum <= 0 {
				listNum = 1
			}
			marker = fmt.Sprintf("%d. ", listNum)
		} else if b.Kind == model.BlockTodo {
			if b.Checked {
				marker = "- [x] "
			} else {
				marker = "- [ ] "
			}
		}
		lines := serializeSafeBlockLinesDefs(b.Spans, true, false, reservedDefs)
		if len(lines) == 0 {
			out.WriteString(strings.Repeat(" ", b.Indent))
			out.WriteString(marker)
			out.WriteByte('\n')
			return
		}
		contWidth := len(marker)
		if b.Kind == model.BlockTodo {
			// The checkbox belongs to the item body. Six spaces after a
			// paragraph break would turn the continuation into indented code.
			contWidth = 2
		}
		contPad := strings.Repeat(" ", b.Indent+contWidth)
		for idx, lineStr := range lines {
			if idx == 0 {
				out.WriteString(strings.Repeat(" ", b.Indent))
				out.WriteString(marker)
			} else if lineStr != "" {
				out.WriteString(contPad)
			}
			out.WriteString(lineStr)
			out.WriteByte('\n')
		}

	default: // BlockParagraph
		if len(b.Spans) == 0 {
			out.WriteByte('\n')
			return
		}
		if label := b.FootnoteDefinition(); label != "" {
			// Formatting the paragraph must not move the marker or colon
			// inside emphasis delimiters, which would break the return link.
			out.WriteString("[^" + label + "]:")
			body := slices.Clone(b.Spans[1:])
			body[0].Text = strings.TrimPrefix(body[0].Text, ":")
			for i, line := range splitSpansByNewline(body) {
				if i > 0 && len(line) != 0 {
					out.WriteString("    ")
				}
				out.WriteString(serializeInlineWithDefs(line, reservedDefs))
				out.WriteByte('\n')
			}
			return
		}
		if b.Indent > 0 && !inListChild {
			ind := minInt(b.Indent, 12)
			out.WriteString(fmt.Sprintf(`<p data-indent="%d">`, ind))
			out.WriteString(serializeInlineWithModeDefs(b.Spans, true, false, reservedDefs))
			out.WriteString("</p>\n")
			return
		}
		if b.Indent > 0 && inListChild {
			out.WriteString(strings.Repeat(" ", b.Indent))
		}
		inlineStr := serializeInlineWithDefs(b.Spans, reservedDefs)
		out.WriteString(escapeLiteralParagraphPrefix(inlineStr))
		out.WriteByte('\n')
	}
}

func escapeLiteralParagraphPrefix(s string) string {
	if s == "" {
		return s
	}
	// Preserve literal leading whitespace in a plain paragraph so reload does not
	// turn it into block Indent, an indented code block, or strip a space-only line.
	if s[0] == ' ' {
		return "&#32;" + s[1:]
	}
	if s[0] == '\t' {
		return "&#9;" + s[1:]
	}
	rest := s
	// Already escaped or literal HTML tag.
	if rest[0] == '\\' {
		return s
	}
	// Display math / container / fenced code blocks (only when parseFenceBody would actually treat it as a fence,
	// so leading inline code spans like ```a``b``` are not corrupted).
	if strings.HasPrefix(rest, "$$") || strings.HasPrefix(rest, ":::") {
		return `\` + rest
	}
	if _, _, _, isFence := parseFenceBody(rest); isFence {
		return `\` + rest
	}
	// ATX headings `# `..`###### ` or bare `#`..`######`.
	if rest[0] == '#' {
		n := 0
		for n < len(rest) && n < 6 && rest[n] == '#' {
			n++
		}
		if n >= 1 && n <= 6 && (n == len(rest) || rest[n] == ' ' || rest[n] == '\t') {
			return `\` + rest
		}
	}
	// Blockquote `>` / `>> `.
	if rest[0] == '>' {
		return `\` + rest
	}
	// Bullet `- ` / `+ ` / `* ` (or bare `-`/`+`/`*` on a line).
	if rest[0] == '-' || rest[0] == '+' || rest[0] == '*' {
		if len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t' {
			return `\` + rest
		}
	}
	// Thematic break: >= 3 identical `-`, `*`, or `_` with optional spaces/tabs.
	if rest[0] == '-' || rest[0] == '*' || rest[0] == '_' {
		ch := rest[0]
		cnt := 0
		onlyRule := true
		for i := 0; i < len(rest); i++ {
			if rest[i] == ch {
				cnt++
			} else if rest[i] != ' ' && rest[i] != '\t' {
				onlyRule = false
				break
			}
		}
		if onlyRule && cnt >= 3 {
			return `\` + rest
		}
	}
	// Reference link definition `[label]: /url` so reload does not swallow the paragraph.
	if rest[0] == '[' && !strings.HasPrefix(rest, "[^") {
		if _, _, _, isRef := parseRefDefLines([]string{rest + "\n"}); isRef {
			return `\` + rest
		}
	}
	// Ordered list `1. ` / `1) `.
	d := 0
	for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d < len(rest) && (rest[d] == '.' || rest[d] == ')') && (d+1 == len(rest) || rest[d+1] == ' ' || rest[d+1] == '\t') {
		return rest[:d] + `\` + rest[d:]
	}
	return s
}

func escapeHeadingInline(s string) string {
	if s == "" {
		return s
	}
	if s[0] == ' ' {
		s = "&#32;" + s[1:]
	} else if s[0] == '\t' {
		s = "&#9;" + s[1:]
	}
	if strings.HasSuffix(s, "#") {
		stripped := strings.TrimRight(s, "#")
		if stripped == "" || strings.HasSuffix(stripped, " ") || strings.HasSuffix(stripped, "\t") {
			s = s[:len(s)-1] + `\#`
		}
	}
	return s
}

func serializeStandaloneImageAlt(alt string) string {
	simple := strings.ReplaceAll(alt, `\`, `\\`)
	simple = strings.ReplaceAll(simple, `[`, `\[`)
	simple = strings.ReplaceAll(simple, `]`, `\]`)
	if plainImageAltFromMarkdown(simple) == alt {
		return simple
	}
	var buf strings.Builder
	writeInlineText(&buf, alt, true, false, true, true)
	return buf.String()
}

func serializeImageBlock(b *model.Block, defs map[string]refDef, out *strings.Builder) {
	out.WriteString(strings.Repeat(" ", b.Indent))
	align := b.ImageAlign
	if align == "" {
		align = model.ImageAlignLeft
	}
	hasWidth := b.ImageWidth > 0
	hasAlign := align != model.ImageAlignLeft
	hasCrop := !b.ImageCrop.IsZero()
	hasNewlineAlt := strings.ContainsAny(b.ImageAlt, "\n\r")

	if b.ImagePoster != "" {
		var vid strings.Builder
		vid.WriteString(`<video src="`)
		vid.WriteString(escapeAttrValue(b.ImageSrc))
		vid.WriteString(`" poster="`)
		vid.WriteString(escapeAttrValue(b.ImagePoster))
		vid.WriteByte('"')
		if b.ImageAlt != "" {
			vid.WriteString(` alt="`)
			vid.WriteString(escapeAttrValue(b.ImageAlt))
			vid.WriteByte('"')
		}
		if b.ImageTitle != "" {
			vid.WriteString(` title="`)
			vid.WriteString(escapeAttrValue(b.ImageTitle))
			vid.WriteByte('"')
		}
		if hasWidth {
			vid.WriteString(` width="`)
			vid.WriteString(formatFloat(b.ImageWidth))
			vid.WriteString(`%"`)
		}
		vid.WriteString(` controls></video>`)
		switch align {
		case model.ImageAlignCenter:
			out.WriteString(`<p align="center">`)
			out.WriteString(vid.String())
			out.WriteString("</p>\n")
		case model.ImageAlignRight:
			out.WriteString(`<p align="right">`)
			out.WriteString(vid.String())
			out.WriteString("</p>\n")
		default:
			out.WriteString(vid.String())
			out.WriteByte('\n')
		}
		return
	}

	if ref := boundLabel(defs, b.ImageRef, b.ImageSrc, b.ImageTitle); ref != "" && !hasNewlineAlt {
		if hasWidth || hasAlign || hasCrop {
			out.WriteString("<!-- thinkly:image")
			if hasWidth {
				out.WriteString(" width=" + formatFloat(b.ImageWidth))
			}
			if hasAlign {
				out.WriteString(" align=" + string(align))
			}
			if hasCrop {
				fmt.Fprintf(out, " crop=%s,%s,%s,%s", formatFloat(b.ImageCrop.Top), formatFloat(b.ImageCrop.Right), formatFloat(b.ImageCrop.Bottom), formatFloat(b.ImageCrop.Left))
			}
			out.WriteString(" -->\n" + strings.Repeat(" ", b.Indent))
		}
		fmt.Fprintf(out, "![%s][%s]\n", serializeStandaloneImageAlt(b.ImageAlt), ref)
		return
	}
	if !hasWidth && !hasAlign && !hasCrop && !hasNewlineAlt {
		out.WriteString(fmt.Sprintf("![%s]%s\n", serializeStandaloneImageAlt(b.ImageAlt), formatRefDefInline(refDef{dest: b.ImageSrc, title: b.ImageTitle}, false, false)))
		return
	}

	if hasCrop && !hasWidth && !hasAlign && !hasNewlineAlt {
		out.WriteString(fmt.Sprintf(
			"<!-- thinkly:image crop=%s,%s,%s,%s -->\n",
			formatFloat(b.ImageCrop.Top),
			formatFloat(b.ImageCrop.Right),
			formatFloat(b.ImageCrop.Bottom),
			formatFloat(b.ImageCrop.Left),
		))
		out.WriteString(strings.Repeat(" ", b.Indent))
		out.WriteString(fmt.Sprintf("![%s]%s\n", serializeStandaloneImageAlt(b.ImageAlt), formatRefDefInline(refDef{dest: b.ImageSrc, title: b.ImageTitle}, false, false)))
		return
	}

	var img strings.Builder
	img.WriteString(`<img src="`)
	img.WriteString(escapeAttrValue(b.ImageSrc))
	img.WriteString(`" alt="`)
	img.WriteString(escapeAttrValue(b.ImageAlt))
	img.WriteByte('"')
	if b.ImageTitle != "" {
		img.WriteString(` title="`)
		img.WriteString(escapeAttrValue(b.ImageTitle))
		img.WriteByte('"')
	}
	if hasWidth {
		img.WriteString(` width="`)
		img.WriteString(formatFloat(b.ImageWidth))
		img.WriteString(`%"`)
	}
	if hasCrop {
		img.WriteString(fmt.Sprintf(
			` data-crop="%s,%s,%s,%s"`,
			formatFloat(b.ImageCrop.Top),
			formatFloat(b.ImageCrop.Right),
			formatFloat(b.ImageCrop.Bottom),
			formatFloat(b.ImageCrop.Left),
		))
	}
	img.WriteByte('>')
	switch align {
	case model.ImageAlignCenter:
		out.WriteString(`<p align="center">`)
		out.WriteString(img.String())
		out.WriteString("</p>\n")
	case model.ImageAlignRight:
		out.WriteString(`<p align="right">`)
		out.WriteString(img.String())
		out.WriteString("</p>\n")
	default:
		out.WriteString(img.String())
		out.WriteByte('\n')
	}
}

func formatFloat(v float32) string {
	return strconv.FormatFloat(float64(v), 'f', -1, 32)
}

func encodeTableTintMeta(t *model.TableData) (colTints, rowTints []model.TableTint, cellTints []string) {
	rows := len(t.Rows)
	if rows == 0 {
		return nil, nil, nil
	}
	cols := len(t.Rows[0])
	if cols == 0 {
		return nil, nil, nil
	}
	anyTint := false
	for r := 0; r < rows && !anyTint; r++ {
		for c := 0; c < len(t.Rows[r]); c++ {
			if t.Rows[r][c].Tint != model.TableTintNone {
				anyTint = true
				break
			}
		}
	}
	if !anyTint {
		return nil, nil, nil
	}

	colTints = make([]model.TableTint, cols)
	for c := 0; c < cols; c++ {
		counts := make(map[model.TableTint]int)
		bestTint := model.TableTintNone
		bestN := 0
		for r := 0; r < rows; r++ {
			if c < len(t.Rows[r]) && t.Rows[r][c].Tint != model.TableTintNone {
				v := t.Rows[r][c].Tint
				counts[v]++
				if counts[v] > bestN {
					bestN = counts[v]
					bestTint = v
				}
			}
		}
		// Only hoist to column tint when it covers strictly more than half of rows (and at least 2, or all 1 row).
		if bestTint != model.TableTintNone && bestN*2 > rows && (rows == 1 || bestN >= 2) {
			colTints[c] = bestTint
		}
	}

	rowTints = make([]model.TableTint, rows)
	for r := 0; r < rows; r++ {
		baseDiffs := 0
		counts := make(map[model.TableTint]int)
		bestTint := model.TableTintNone
		bestN := 0
		for c := 0; c < len(t.Rows[r]); c++ {
			actual := t.Rows[r][c].Tint
			if actual != colTints[c] {
				baseDiffs++
			}
			if actual != model.TableTintNone {
				counts[actual]++
				if counts[actual] > bestN {
					bestN = counts[actual]
					bestTint = actual
				}
			}
		}
		if baseDiffs == 0 || bestTint == model.TableTintNone {
			continue
		}
		rowDiffs := len(t.Rows[r]) - bestN
		if rowDiffs < baseDiffs && (len(t.Rows[r]) == 1 || bestN >= 2) {
			rowTints[r] = bestTint
		}
	}

	for r := 0; r < rows; r++ {
		for c := 0; c < len(t.Rows[r]); c++ {
			pred := colTints[c]
			if rowTints[r] != model.TableTintNone {
				pred = rowTints[r]
			}
			actual := t.Rows[r][c].Tint
			if actual != pred {
				val := string(actual)
				if val == "" {
					val = "none"
				}
				cellTints = append(cellTints, fmt.Sprintf("%d:%d=%s", r, c, val))
			}
		}
	}

	// Trim trailing empty slots; drop entirely if all empty.
	for len(colTints) > 0 && colTints[len(colTints)-1] == model.TableTintNone {
		colTints = colTints[:len(colTints)-1]
	}
	for len(rowTints) > 0 && rowTints[len(rowTints)-1] == model.TableTintNone {
		rowTints = rowTints[:len(rowTints)-1]
	}
	return colTints, rowTints, cellTints
}

func encodeTableAlignMeta(t *model.TableData) (rowAligns []model.ColAlign, cellAligns []string) {
	rows := len(t.Rows)
	if rows == 0 {
		return nil, nil
	}
	for r, row := range t.Rows {
		custom := false
		for c := range row {
			if row[c].Align != model.ColAlignNone {
				custom = true
				break
			}
		}
		if !custom {
			continue
		}
		if rowAligns == nil {
			rowAligns = make([]model.ColAlign, rows)
		}
		baseDiffs := 0
		counts := make(map[model.ColAlign]int)
		bestAlign := model.ColAlignNone
		bestN := 0
		for c := 0; c < len(t.Rows[r]); c++ {
			eff := t.CellEffectiveAlign(r, c)
			if eff != t.ColBaseAlign(c) {
				baseDiffs++
			}
			counts[eff]++
			if counts[eff] > bestN {
				bestN = counts[eff]
				bestAlign = eff
			}
		}
		if baseDiffs == 0 {
			continue
		}
		rowDiffs := len(t.Rows[r]) - bestN
		if bestAlign != model.ColAlignNone && rowDiffs < baseDiffs && (len(t.Rows[r]) == 1 || bestN >= 2) {
			rowAligns[r] = bestAlign
		}
		for c := 0; c < len(t.Rows[r]); c++ {
			pred := t.ColBaseAlign(c)
			if rowAligns[r] != model.ColAlignNone {
				pred = rowAligns[r]
			}
			eff := t.CellEffectiveAlign(r, c)
			if eff != pred {
				cellAligns = append(cellAligns, fmt.Sprintf("%d:%d=%s", r, c, string(eff)))
			}
		}
	}
	for len(rowAligns) > 0 && rowAligns[len(rowAligns)-1] == model.ColAlignNone {
		rowAligns = rowAligns[:len(rowAligns)-1]
	}
	return rowAligns, cellAligns
}

func serializeTableMetaComment(t *model.TableData, out *strings.Builder) {
	var parts []string
	if t.NoHeaderRow {
		parts = append(parts, "header=0")
	}
	if t.HeaderCol {
		parts = append(parts, "headercol=1")
	}
	hasW := false
	for _, w := range t.Widths {
		if w > 0 {
			hasW = true
			break
		}
	}
	if hasW {
		ws := make([]string, len(t.Widths))
		for i, w := range t.Widths {
			if w > 0 {
				ws[i] = formatFloat(w)
			}
		}
		parts = append(parts, "widths="+strings.Join(ws, ","))
	}
	colTints, rowTints, cellTints := encodeTableTintMeta(t)
	if len(colTints) > 0 {
		cs := make([]string, len(colTints))
		for i, ct := range colTints {
			cs[i] = string(ct)
		}
		parts = append(parts, "coltints="+strings.Join(cs, ","))
	}
	if len(rowTints) > 0 {
		rs := make([]string, len(rowTints))
		for i, rt := range rowTints {
			rs[i] = string(rt)
		}
		parts = append(parts, "rowtints="+strings.Join(rs, ","))
	}
	if len(cellTints) > 0 {
		parts = append(parts, "celltints="+strings.Join(cellTints, ","))
	}
	rowAligns, cellAligns := encodeTableAlignMeta(t)
	if len(rowAligns) > 0 {
		as := make([]string, len(rowAligns))
		for i, ra := range rowAligns {
			as[i] = string(ra)
		}
		parts = append(parts, "rowaligns="+strings.Join(as, ","))
	}
	if len(cellAligns) > 0 {
		parts = append(parts, "cellaligns="+strings.Join(cellAligns, ","))
	}
	if len(parts) > 0 {
		out.WriteString("<!-- thinkly:table ")
		out.WriteString(strings.Join(parts, " "))
		out.WriteString(" -->\n")
	}
}

func serializeTableWithDefs(t *model.TableData, reservedDefs map[string]refDef, out *strings.Builder) {
	if len(t.Rows) == 0 {
		return
	}
	serializeTableMetaComment(t, out)
	if t.WasHTML {
		out.WriteString("<table>\n")
		if len(t.Widths) > 0 {
			out.WriteString("<colgroup>")
			for _, w := range t.Widths {
				out.WriteString(fmt.Sprintf(`<col style="width:%spx">`, formatFloat(w)))
			}
			out.WriteString("</colgroup>\n")
		}
		for r, row := range t.Rows {
			out.WriteString("<tr>")
			for c, cell := range row {
				tag := "td"
				if t.IsHeaderCell(r, c) {
					tag = "th"
				}
				out.WriteByte('<')
				out.WriteString(tag)
				if a := t.CellAlign(r, c); a != model.ColAlignNone {
					out.WriteString(` style="text-align:`)
					out.WriteString(string(a))
					out.WriteByte('"')
				}
				out.WriteByte('>')
				cellText := serializeInlineWithModeDefs(cell.Spans, true, false, reservedDefs)
				out.WriteString(preserveEdgeWhitespace(cellText))
				out.WriteString("</")
				out.WriteString(tag)
				out.WriteByte('>')
			}
			out.WriteString("</tr>\n")
		}
		out.WriteString("</table>\n")
		return
	}

	cols := len(t.Rows[0])
	if len(t.Aligns) > cols {
		cols = len(t.Aligns)
	}
	// Avoid repeatedly copying a large table as the output grows.
	if len(t.Rows) >= 64 {
		size := len(t.Rows)*(3*cols+2) + 8*cols + 2
		for _, row := range t.Rows {
			for c := range min(cols, len(row)) {
				for i := range row[c].Spans {
					size += len(row[c].Spans[i].Text)
				}
			}
		}
		out.Grow(size)
	}
	for r, row := range t.Rows {
		out.WriteByte('|')
		for c := 0; c < cols; c++ {
			out.WriteByte(' ')
			if c < len(row) {
				cellStr := serializeInlineWithDefs(row[c].Spans, reservedDefs)
				if strings.Contains(cellStr, `\|`) {
					cellStr = strings.ReplaceAll(serializeInlineWithModeDefs(row[c].Spans, true, false, reservedDefs), "|", "&#124;")
				} else {
					cellStr = strings.ReplaceAll(cellStr, "|", `\|`)
				}
				out.WriteString(preserveEdgeWhitespace(cellStr))
			}
			out.WriteString(" |")
		}
		out.WriteByte('\n')
		if r == 0 {
			out.WriteByte('|')
			for c := 0; c < cols; c++ {
				align := model.ColAlignNone
				if c < len(t.Aligns) {
					align = t.Aligns[c]
				}
				switch align {
				case model.ColAlignCenter:
					out.WriteString(" :---: |")
				case model.ColAlignRight:
					out.WriteString(" ---: |")
				case model.ColAlignLeft:
					out.WriteString(" :--- |")
				default:
					out.WriteString(" --- |")
				}
			}
			out.WriteByte('\n')
		}
	}
}

func splitSpansByNewline(spans []model.Span) [][]model.Span {
	if len(spans) == 0 {
		return nil
	}
	lines := [][]model.Span{{}}
	for _, sp := range spans {
		// Keep styled spans intact across soft newlines so SerializeInline preserves marks
		// (code, math, bold, italic, link, etc.) across `<br>` on one Markdown line.
		styled := sp.Marks != 0 || sp.Link != "" || sp.ImageSrc != "" || sp.FGColor != "" || sp.BGColor != ""
		if styled || !strings.ContainsRune(sp.Text, '\n') {
			lines[len(lines)-1] = append(lines[len(lines)-1], sp)
			continue
		}
		parts := strings.Split(sp.Text, "\n")
		for idx, part := range parts {
			if idx > 0 {
				lines = append(lines, []model.Span{})
			}
			if part != "" {
				cp := sp
				cp.Text = part
				lines[len(lines)-1] = append(lines[len(lines)-1], cp)
			}
		}
	}
	return lines
}

func serializeSafeBlockLinesDefs(spans []model.Span, isList, isQuote bool, reservedDefs map[string]refDef) []string {
	chunks := splitSpansByNewline(spans)
	if len(chunks) == 0 {
		return nil
	}
	raw := make([]string, len(chunks))
	for i, ch := range chunks {
		raw[i] = serializeInlineWithDefs(ch, reservedDefs)
	}
	// A callout already owns its body lines. Only another alert tag can
	// start a new block here. Keep fences and paragraph breaks on their lines.
	if !isList && !isQuote {
		var fence quoteFence
		for i, line := range raw {
			if fence.consume(line) {
				continue
			}
			if _, alert := parseAlertTag(line); alert {
				raw[i] = strings.Replace(line, "[", `\[`, 1)
			}
		}
		return raw
	}
	// Merge unsafe continuation lines with `<br>` so reload never splits a
	// quote or list item into additional blocks.
	isUnsafeCont := func(s string) bool {
		if s == "" {
			return true
		}
		if s[0] == ' ' || s[0] == '\t' {
			return true
		}
		if _, isAlert := parseAlertTag(s); isAlert {
			return true
		}
		if isList && startsBlockInList(s, "", nil) {
			return true
		}
		if !isList && (strings.HasPrefix(s, "|") || blockquoteNeedsStructuredParse([]string{s})) {
			return true
		}
		return escapeLiteralParagraphPrefix(s) != s
	}

	out := make([]string, 0, len(raw))
	for i, line := range raw {
		if i == 0 {
			if line != "" {
				if line[0] == ' ' {
					line = "&#32;" + line[1:]
				} else if line[0] == '\t' {
					line = "&#9;" + line[1:]
				} else if !isList {
					if _, isAlert := parseAlertTag(line); isAlert {
						line = `\` + line
					} else if isQuote && strings.HasPrefix(line, "|") {
						line = `\` + line
					} else if isQuote && blockquoteNeedsStructuredParse([]string{line}) {
						line = escapeLiteralParagraphPrefix(line)
					}
				}
			}
			out = append(out, line)
			continue
		}
		// Preserve paragraph breaks as Markdown. A trailing empty line in a
		// list has no marker, so it must stay attached to the previous line.
		if line == "" && (!isList || (i+1 < len(raw) && out[len(out)-1] != "")) {
			out = append(out, "")
			continue
		}
		// Unsafe continuations stay on the previous line via `<br>`.
		if (len(out) == 1 && out[0] == "" && isList) || isUnsafeCont(line) {
			out[len(out)-1] += "<br>" + line
			continue
		}
		out = append(out, line)
	}
	return out
}

func preserveEdgeWhitespace(s string) string {
	if s == "" {
		return s
	}
	if r, sz := utf8.DecodeRuneInString(s); r != '\u0085' && unicode.IsSpace(r) {
		s = fmt.Sprintf("&#%d;", r) + s[sz:]
	}
	if r, sz := utf8.DecodeLastRuneInString(s); r != '\u0085' && unicode.IsSpace(r) {
		prefix := s[:len(s)-sz]
		slashes := 0
		for i := len(prefix) - 1; i >= 0 && prefix[i] == '\\'; i-- {
			slashes++
		}
		if slashes%2 == 1 {
			prefix += `\`
		}
		s = prefix + fmt.Sprintf("&#%d;", r)
	}
	return s
}

func serializeInlineHTML(spans []model.Span, out *strings.Builder) {
	out.WriteString(serializeInlineWithMode(spans, true, false))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
