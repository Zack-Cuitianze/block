package markdown

import (
	"slices"
	"strconv"
	"strings"

	"block/internal/model"
)

// ParseSourcePaste keeps structures whose original spelling or whitespace is
// significant. Leave ordinary prose, TSV and inline Markdown on the usual path.
func ParseSourcePaste(raw string) *model.Doc {
	if !strings.Contains(raw, "]:") && !strings.Contains(raw, "```") && !strings.Contains(raw, "~~~") &&
		!strings.Contains(raw, "| ---") && !strings.Contains(raw, "thinkly:table") &&
		indexHTMLMarker(raw, "<table") < 0 && indexHTMLMarker(raw, "<ol") < 0 && indexHTMLMarker(raw, "<pre") < 0 {
		return nil
	}
	src := strings.TrimPrefix(raw, "\uFEFF")
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	if !strings.HasSuffix(src, "\n") {
		src += "\n"
	}
	src = protectMarkdownExample(src)
	doc := ParseMarkdown(src)
	if doc.References != nil {
		return doc
	}
	if indexHTMLMarker(src, "<pre") >= 0 || indexHTMLMarker(src, "<ol") >= 0 {
		for _, b := range doc.Blocks {
			if b.Kind == model.BlockCode || b.Kind.IsList() {
				return doc
			}
		}
	}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.FootnoteDefinition() != "" {
			return doc
		}
		switch b.Kind {
		case model.BlockTable, model.BlockRawHTML:
			return doc
		case model.BlockCode:
			first, _, _ := strings.Cut(b.CleanSource, "\n")
			if _, _, marker, _, _, ok := parseFenceAnyIndent(first); ok && marker != '$' {
				return doc
			}
		}
	}
	return nil
}

// Only widen a Markdown example that wraps a complete, labelled inner
// fence of the same width. Separate top-level blocks retain their boundaries.
func protectMarkdownExample(src string) string {
	first, rest, ok := strings.Cut(src, "\n")
	if !ok || !strings.HasPrefix(first, "```") {
		return src
	}
	_, width, lang, ok := parseFenceBody(first)
	if !ok || !strings.EqualFold(lang, "markdown") && !strings.EqualFold(lang, "md") {
		return src
	}
	close := strings.Repeat("`", width) + "\n"
	body, ok := strings.CutSuffix(rest, close)
	if !ok || !strings.HasSuffix(body, "\n") {
		return src
	}
	inside, nested := false, false
	for line := range strings.SplitSeq(body, "\n") {
		if inside {
			if closesFenceMax3(line, '`', width) {
				inside, nested = false, true
			}
			continue
		}
		if closesFenceMax3(line, '`', width) {
			return src
		}
		marker, n, info, open := parseFenceMax3(line)
		inside = open && marker == '`' && n == width && info != ""
	}
	if inside || !nested {
		return src
	}
	fence := codeFence(lang, body)
	return fence + first[width:] + "\n" + body + fence + "\n"
}

// Only visit parsed markers. Code, escaped examples and ordinary links to
// headings must never participate in footnote copying or renumbering.
func visitFootnotes(blocks []model.Block, visit func(*model.Block, *model.Span)) {
	for i := range blocks {
		b := &blocks[i]
		walk := func(spans []model.Span) {
			for j := range spans {
				if spans[j].Footnote {
					visit(b, &spans[j])
				}
			}
		}
		walk(b.Spans)
		if b.Table != nil {
			for _, row := range b.Table.Rows {
				for j := range row {
					walk(row[j].Spans)
				}
			}
		}
	}
}

// Include only definitions reachable from the selected text, in order
// of first use. A definition may itself refer to another footnote.
func CopyFootnotes(src *model.Doc, selection []model.Block) []model.Block {
	var queue []string
	seen := make(map[string]bool)
	collect := func(_ *model.Block, sp *model.Span) {
		if label := sp.FootnoteLabel(); label != "" && !seen[label] && strings.HasPrefix(sp.Link, "#fn-") {
			seen[label] = true
			queue = append(queue, label)
		}
	}
	for i := range selection {
		if label := selection[i].FootnoteDefinition(); label != "" {
			seen[label] = true
		}
	}
	visitFootnotes(selection, collect)
	if len(queue) == 0 {
		return selection
	}
	defs := make(map[string]*model.Block)
	for i := range src.Blocks {
		if label := src.Blocks[i].FootnoteDefinition(); label != "" && defs[label] == nil {
			defs[label] = &src.Blocks[i]
		}
	}
	for i := 0; i < len(queue); i++ {
		if def := defs[queue[i]]; def != nil {
			cp := def.Clone()
			cp.ID = model.NewBlockID()
			selection = append(selection, cp)
			visitFootnotes(selection[len(selection)-1:], collect)
		}
	}
	return selection
}

// Split a self-contained selection into its body and trailing footnotes.
// The caller inserts the body at the caret and appends definitions to the
// document in the same undo step.
func MergePasteFootnotes(dst, pasted *model.Doc) []model.Block {
	end := len(pasted.Blocks)
	for end > 1 && pasted.Blocks[end-1].FootnoteDefinition() != "" {
		end--
	}
	if end == len(pasted.Blocks) {
		return nil
	}
	incoming := make(map[string]bool)
	visitFootnotes(pasted.Blocks, func(_ *model.Block, sp *model.Span) {
		if strings.HasPrefix(sp.Link, "#fn-") {
			incoming[sp.FootnoteLabel()] = true
		}
	})
	unique := make(map[string]bool)
	for i := end; i < len(pasted.Blocks); i++ {
		label := pasted.Blocks[i].FootnoteDefinition()
		if !incoming[label] || unique[label] {
			return nil
		}
		unique[label] = true
	}
	// Reserve dangling references too. Attaching a new definition to one
	// of them would silently change text already in the destination.
	reserved := make(map[string]bool)
	existing := make(map[string]*model.Block)
	visitFootnotes(dst.Blocks, func(b *model.Block, sp *model.Span) {
		label := sp.FootnoteLabel()
		reserved[label] = true
		if b.FootnoteDefinition() == label && existing[label] == nil {
			existing[label] = b
		}
	})
	rename := make(map[string]string)
	var notes []model.Block
	for i := end; i < len(pasted.Blocks); i++ {
		b := &pasted.Blocks[i]
		label := b.FootnoteDefinition()
		next := label
		number, _ := strconv.Atoi(label)
		// Nested references can have the same spelling but point to
		// different notes in the two documents. Keep that chain together.
		nested := slices.ContainsFunc(b.Spans[1:], func(sp model.Span) bool { return sp.Footnote })
		for n := 2; reserved[next] || next != label && incoming[next]; n++ {
			if old := existing[next]; old != nil && !nested && (next == label || !incoming[next]) && spansEqual(old.Spans[1:], b.Spans[1:]) {
				break
			}
			next = label + "-" + strconv.Itoa(n)
			if number > 0 {
				next = strconv.Itoa(n)
			}
		}
		if next != label {
			rename[label] = next
		}
		if !reserved[next] {
			notes = append(notes, *b)
			reserved[next] = true
		}
	}
	pasted.Blocks = pasted.Blocks[:end]
	if len(rename) > 0 {
		update := func(b *model.Block, sp *model.Span) {
			if next := rename[sp.FootnoteLabel()]; next != "" {
				marker := model.FootnoteMarker(next, strings.HasPrefix(sp.Link, "#fnref-"))
				sp.Text, sp.Link = marker.Text, marker.Link
				b.Dirty, b.CleanSource = true, ""
			}
		}
		visitFootnotes(pasted.Blocks, update)
		visitFootnotes(notes, update)
	}
	return notes
}

// MergePasteReferences gives pasted source lines their own range in the
// immutable snapshot. Never mutate the destination or its undo snapshots.
func MergePasteReferences(dst, pasted *model.Doc) bool {
	if pasted.References == nil {
		return true
	}
	var base string
	var hidden []int
	var reuse map[string]bool
	if dst.References != nil {
		base = dst.References.Markdown
		hidden = append(hidden, dst.References.Lines...)
		// Copying another occurrence of the same link must keep the
		// original binding. A visible, unused definition is not eligible.
		reuse = make(map[string]bool)
		baseLines := splitLinesInclusive(base)
		incoming := collectCandidateRefDefsFromLines(pasted.References.Markdown, nil)
		for _, n := range hidden {
			label, def, _, ok := parseRefDefLines(baseLines[n-1:])
			if _, seen := reuse[label]; ok && !seen {
				reuse[label] = boundLabel(incoming, label, def.dest, def.title) != ""
			}
		}
	} else {
		base = SerializeMarkdown(dst)
	}
	if reserved := collectCandidateRefDefsFromLines(base, nil); len(reserved) > 0 {
		for name, same := range reuse {
			if same {
				delete(reserved, name)
			}
		}
		if !renamePastedReferences(pasted, reserved) {
			return false
		}
	}
	offset := strings.Count(base, "\n") + 2
	for i := range pasted.Blocks {
		pasted.Blocks[i].SourceLine += offset
		pasted.Blocks[i].SourceEndLine += offset
	}
	lines := splitLinesInclusive(pasted.References.Markdown)
	for i := 0; i < len(pasted.References.Lines); {
		line := pasted.References.Lines[i]
		label, _, count, ok := parseRefDefLines(lines[line-1:])
		if !ok {
			return false
		}
		for j := range count {
			if reuse[label] {
				lines[line-1+j] = "\n"
			} else {
				hidden = append(hidden, offset+line+j)
			}
		}
		i += count
	}
	if dst.References != nil && len(hidden) == len(dst.References.Lines) {
		pasted.References = dst.References
	} else {
		pasted.References = &model.ReferenceSource{Markdown: base + "\n\n" + strings.Join(lines, ""), Lines: hidden}
	}
	return true
}

// A label already in the destination must not redirect incoming links (or
// vice versa). Rename only bound reference tokens and their definitions.
func renamePastedReferences(pasted *model.Doc, reserved map[string]refDef) bool {
	src := pasted.References.Markdown
	lines := splitLinesInclusive(src)
	defs := collectCandidateRefDefsFromLines(src, lines)
	renamed := make(map[string]string)
	for _, line := range pasted.References.Lines {
		label, _, _, ok := parseRefDefLines(lines[line-1:])
		if _, exists := reserved[label]; !exists || !ok {
			continue
		}
		if renamed[label] == "" {
			for n := 2; ; n++ {
				next := label + "-" + strconv.Itoa(n)
				_, inDoc := reserved[next]
				_, inPaste := defs[next]
				if !inDoc && !inPaste {
					renamed[label] = next
					reserved[next] = defs[label]
					break
				}
			}
		}
		raw := lines[line-1]
		start := strings.IndexByte(raw, '[') + 1
		end := start + findUnescapedByte(raw[start:], ']')
		lines[line-1] = raw[:start] + renamed[label] + raw[end:]
	}
	if len(renamed) == 0 {
		return true
	}
	for i := range pasted.Blocks {
		b := &pasted.Blocks[i]
		if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML || !strings.ContainsRune(b.CleanSource, '[') {
			continue
		}
		if b.SourceLine < 1 || b.SourceEndLine > len(lines) {
			return false
		}
		for line := b.SourceLine - 1; line < b.SourceEndLine; line++ {
			raw := lines[line]
			var edits []refSpanEdit
			scanInlineTokensWithCtx(raw, defs, false, &refScanHooks{edits: &edits})
			var out strings.Builder
			cursor := 0
			for _, edit := range edits {
				if label := renamed[edit.label]; label != "" {
					if edit.start < cursor || edit.start > edit.end || edit.end > len(raw) {
						return false
					}
					out.WriteString(raw[cursor:edit.start])
					out.WriteString("[" + label + "]")
					cursor = edit.end
				}
			}
			if cursor > 0 {
				out.WriteString(raw[cursor:])
				lines[line] = out.String()
			}
		}
	}
	next := ParseMarkdown(strings.Join(lines, ""))
	if next.References == nil || len(next.Blocks) != len(pasted.Blocks) || len(next.References.Lines) != len(pasted.References.Lines) {
		return false
	}
	for i := range next.Blocks {
		a, b := &pasted.Blocks[i], &next.Blocks[i]
		if a.Kind != b.Kind || !spansEqual(a.Spans, b.Spans) || a.Code != b.Code || a.ImageSrc != b.ImageSrc ||
			a.ImageTitle != b.ImageTitle || a.ImageAlt != b.ImageAlt || (a.Table == nil) != (b.Table == nil) ||
			a.Table != nil && !tablesEqual(a.Table, b.Table) {
			return false
		}
	}
	*pasted = *next
	return true
}
