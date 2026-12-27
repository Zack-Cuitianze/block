package markdown

import (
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
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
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

// MergePasteReferences gives pasted source lines their own range in the
// immutable snapshot. Never mutate the destination or its undo snapshots.
func MergePasteReferences(dst, pasted *model.Doc) bool {
	if pasted.References == nil {
		return true
	}
	var base string
	var hidden []int
	if dst.References != nil {
		base = dst.References.Markdown
		hidden = append(hidden, dst.References.Lines...)
	} else {
		base = SerializeMarkdown(dst)
	}
	if reserved := collectCandidateRefDefsFromLines(base, nil); len(reserved) > 0 {
		if !renamePastedReferences(pasted, reserved) {
			return false
		}
	}
	offset := strings.Count(base, "\n") + 2
	for i := range pasted.Blocks {
		pasted.Blocks[i].SourceLine += offset
		pasted.Blocks[i].SourceEndLine += offset
	}
	for _, line := range pasted.References.Lines {
		hidden = append(hidden, offset+line)
	}
	pasted.References = &model.ReferenceSource{Markdown: base + "\n\n" + pasted.References.Markdown, Lines: hidden}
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
