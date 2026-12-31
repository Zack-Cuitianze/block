package editor

import (
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"block/internal/codepreview"
	"block/internal/files"
	"block/internal/fuzzy"
	"block/internal/markdown"
	"block/internal/media"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// --- Selection Snapshots & Markdown Copy ---

type toolbarCaps struct {
	RichText  bool
	Bold      bool
	Link      bool
	AIRewrite bool
	Comment   bool
	Reaction  bool
}

func (s *Session) isDecoratedTextOverride(b *model.Block) bool {
	if b == nil {
		return false
	}
	dec, _, ok := s.matchBlockDecorator(b)
	if !ok {
		return false
	}
	plain := b.PlainText()
	return decoratorDisplayText(plain, dec) != plain
}

func (s *Session) isSingleCellTableSelection(idx int, a, b Position) bool {
	if s.doc == nil || a.Block != idx || b.Block != idx || idx < 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	blk := &s.doc.Blocks[idx]
	if blk.Kind != model.BlockTable || blk.Table == nil {
		return false
	}
	if s.hasWholeAtomicSelection() {
		return false
	}
	rlen := s.blockSelectionLen(idx)
	if a.Offset == 0 && b.Offset >= rlen && s.tableActiveBlock != blk.ID {
		return false
	}
	_, _, _, _, ok := s.tableCellRange(blk, a.Offset, b.Offset)
	return ok
}

func (s *Session) selectionSupportsToolbar() bool {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return false
	}
	a, b := s.orderedSelection()
	if s.selectionCoversWholeDoc(a, b) {
		return false
	}
	if a.Block == b.Block {
		if a.Block < 0 || a.Block >= len(s.doc.Blocks) {
			return false
		}
		blk := &s.doc.Blocks[a.Block]
		switch blk.Kind {
		case model.BlockImage, model.BlockDivider, model.BlockCode, model.BlockRawHTML:
			return false
		case model.BlockTable:
			return s.isSingleCellTableSelection(a.Block, a, b)
		default:
			return !s.isDecoratedTextOverride(blk)
		}
	}
	hasProse := false
	for idx := a.Block; idx <= b.Block && idx < len(s.doc.Blocks); idx++ {
		if idx == b.Block && b.Offset == 0 && s.blockSelectionLen(idx) > 0 {
			break
		}
		blk := &s.doc.Blocks[idx]
		switch blk.Kind {
		case model.BlockCode, model.BlockRawHTML, model.BlockTable:
			return false
		case model.BlockImage, model.BlockDivider:
			continue
		default:
			if s.isDecoratedTextOverride(blk) {
				return false
			}
			hasProse = true
		}
	}
	return hasProse
}

func (s *Session) toolbarCapabilities() toolbarCaps {
	if !s.isMarkdownNote() || !s.hasNonEmptySelection() || s.doc == nil {
		return toolbarCaps{}
	}
	a, b := s.orderedSelection()
	if a.Block == b.Block && a.Block >= 0 && a.Block < len(s.doc.Blocks) && s.doc.Blocks[a.Block].Kind == model.BlockTable {
		if s.isSingleCellTableSelection(a.Block, a, b) {
			return toolbarCaps{
				RichText:  true,
				Bold:      true,
				Link:      true,
				AIRewrite: true,
				Comment:   false,
				Reaction:  false,
			}
		}
		return toolbarCaps{}
	}
	caps := toolbarCaps{
		RichText:  true,
		Bold:      true,
		AIRewrite: true,
		Comment:   true,
		Reaction:  true,
	}
	hasMediaOrDivider := false
	for idx := a.Block; idx <= b.Block && idx < len(s.doc.Blocks); idx++ {
		if a.Block != b.Block && idx == b.Block && b.Offset == 0 {
			break
		}
		blk := &s.doc.Blocks[idx]
		if blk.Kind == model.BlockImage || blk.Kind == model.BlockDivider {
			hasMediaOrDivider = true
			continue
		}
		rich := blk.Kind != model.BlockCode && blk.Kind != model.BlockRawHTML && blk.Kind != model.BlockTable
		caps.RichText = caps.RichText && rich
		caps.Bold = caps.Bold && rich && !blk.Kind.IsHeading()
	}
	if hasMediaOrDivider {
		return toolbarCaps{
			Comment: true,
		}
	}
	caps.Link = caps.RichText
	return caps
}

func (s *Session) SelectedDoc() (selection *model.Doc) {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return nil
	}
	s.syncMindMapLayoutsToDoc()
	// References is immutable. The writer emits only definitions bound
	// to spans actually present in this slice.
	defer func() {
		if selection != nil {
			selection.References = s.doc.References
			selection.Blocks = markdown.CopyFootnotes(s.doc, selection.Blocks)
		}
	}()
	a, b := s.orderedSelection()
	if a.Block < 0 || b.Block >= len(s.doc.Blocks) {
		return nil
	}

	if a.Block == b.Block {
		blk := &s.doc.Blocks[a.Block]
		rlen := s.blockSelectionLen(a.Block)
		whole := a.Offset == 0 && b.Offset >= rlen

		if blk.Kind == model.BlockTable && blk.Table != nil {
			singleCellActive := s.tableActiveBlock == blk.ID && !s.hasWholeAtomicSelection()
			if !whole || singleCellActive {
				if row, col, relLo, relHi, ok := s.tableCellRange(blk, a.Offset, b.Offset); ok {
					spans := sliceSpansForClipboard(blk.Table.Rows[row][col].Spans, relLo, relHi)
					return &model.Doc{
						Blocks:       []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph, Spans: spans, Dirty: true}},
						TrailingLine: "\n",
					}
				}
			}
			if !whole {
				if sliced, ok := sliceTableSelection(blk, a.Offset, b.Offset); ok {
					return &model.Doc{
						Blocks:       []model.Block{sliced},
						TrailingLine: "\n",
					}
				}
			}
		}

		if whole && (blk.Kind == model.BlockTable || blk.Kind == model.BlockImage || blk.Kind == model.BlockDivider || s.isPreviewOnlyCodeBlock(a.Block)) {
			cp := blk.Clone()
			cp.Dirty = true
			cp.CleanSource = ""
			return &model.Doc{Blocks: []model.Block{cp}, TrailingLine: "\n"}
		}

		part := s.sliceBlockForSelection(a.Block, a.Offset, b.Offset, false)
		return &model.Doc{Blocks: []model.Block{part}, TrailingLine: "\n"}
	}

	// Single trailing newline boundary between adjacent blocks.
	firstLen := s.blockSelectionLen(a.Block)
	if a.Block+1 == b.Block && a.Offset == firstLen && b.Offset == 0 {
		return &model.Doc{
			Blocks:       []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}},
			TrailingLine: "\n",
		}
	}

	var blocks []model.Block
	for idx := a.Block; idx <= b.Block; idx++ {
		cur := &s.doc.Blocks[idx]
		curLen := s.blockSelectionLen(idx)
		if idx == b.Block && a.Block != b.Block && b.Offset == 0 && curLen > 0 {
			continue
		}
		if idx == a.Block && a.Block != b.Block && a.Offset >= curLen && curLen > 0 {
			continue
		}
		if cur.Kind == model.BlockImage {
			cp := cur.Clone()
			cp.ID = model.NewBlockID()
			cp.Dirty = true
			cp.CleanSource = ""
			blocks = append(blocks, cp)
			continue
		}
		lo, hi := s.selectionSpanRange(idx, a, b)
		if cur.Kind == model.BlockTable && cur.Table != nil && !(lo == 0 && hi == curLen) {
			if s.doc.References != nil {
				if sliced, ok := sliceTableSelection(cur, lo, hi); ok {
					blocks = append(blocks, sliced)
					continue
				}
			}
			if lo < hi {
				cellMD := serializeTableMultiCellMarkdown(cur.Table, lo, hi, s.codec, nil)
				if strings.Trim(cellMD, "\t\n ") != "" {
					for _, rowLine := range strings.Split(cellMD, "\n") {
						lineText := strings.ReplaceAll(rowLine, "\t", "  ")
						if strings.TrimSpace(lineText) == "" {
							continue
						}
						blocks = append(blocks, model.Block{
							ID:    model.NewBlockID(),
							Kind:  model.BlockParagraph,
							Spans: s.parseInlineSpans(lineText),
							Dirty: true,
						})
					}
				}
			}
			continue
		}
		if lo < hi || curLen == 0 {
			blocks = append(blocks, s.sliceBlockForSelection(idx, lo, hi, true))
		}
	}
	if len(blocks) == 0 {
		return nil
	}
	normalizeCopiedBlocks(blocks)
	if s.doc.References == nil {
		s.expandSelectionReferences(blocks)
	}
	return &model.Doc{Blocks: blocks, TrailingLine: "\n"}
}

// A selection must be self-contained even after the first edit has cleared
// CleanRaw. Expand only the copied blocks, never the live document.
func (s *Session) expandSelectionReferences(blocks []model.Block) {
	source := s.doc.CleanRaw
	if s.doc.References != nil {
		source = s.doc.References.Markdown
	}
	if source != "" {
		if exp, ok := s.codec.(interface{ ExpandBlockRefCleanSources([]model.Block, string) }); ok {
			exp.ExpandBlockRefCleanSources(blocks, source)
		}
	}
}

func (s *Session) SelectedMarkdown() string {
	return s.selectedMarkdown(nil)
}

func (s *Session) serializeSelection(blocks []model.Block) string {
	blocks = markdown.CopyFootnotes(s.doc, blocks)
	if s.doc.References != nil && s.codec != nil {
		doc := &model.Doc{Blocks: blocks, References: s.doc.References, TrailingLine: "\n"}
		return strings.TrimSuffix(s.codec.Serialize(doc), "\n")
	}
	return strings.TrimSuffix(s.serializeBlocks(blocks), "\n")
}

func (s *Session) selectionInline(spans []model.Span) string {
	for _, sp := range spans {
		if sp.Footnote || sp.LinkRef != "" || sp.ImageRef != "" {
			return s.serializeSelection([]model.Block{{Kind: model.BlockParagraph, Spans: spans, Dirty: true}})
		}
	}
	return serializeInlineBlockMarkdown(spans, s.codec)
}

func (s *Session) selectedMarkdown(clipboard *tableClipboardSelection) string {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return ""
	}
	a, b := s.orderedSelection()
	if a.Block == b.Block {
		blk := &s.doc.Blocks[a.Block]
		whole := a.Offset == 0 && b.Offset >= s.blockSelectionLen(a.Block)

		if blk.Kind == model.BlockTable && blk.Table != nil {
			if !whole || s.isSingleCellTableActive(blk) {
				if row, col, relLo, relHi, ok := s.tableCellRange(blk, a.Offset, b.Offset); ok {
					spans := sliceSpansForClipboard(blk.Table.Rows[row][col].Spans, relLo, relHi)
					if clipboard != nil {
						clipboard.inline = spans
					}
					return s.selectionInline(spans)
				}
			}
			if !whole {
				// Partial multi-cell table slice preserves cell inline formatting across tabs/newlines.
				md := serializeTableMultiCellMarkdown(blk.Table, a.Offset, b.Offset, s.codec, clipboard)
				if s.doc.References != nil || strings.Contains(md, "[^") {
					if sliced, ok := sliceTableSelection(blk, a.Offset, b.Offset); ok {
						if bound := s.serializeSelection([]model.Block{sliced}); strings.Contains(bound, "]:") {
							return bound
						}
					}
				}
				return md
			}
		}

		if whole && (blk.Kind == model.BlockTable || blk.Kind == model.BlockImage || blk.Kind == model.BlockDivider || s.isPreviewOnlyCodeBlock(a.Block)) {
			cp := blk.Clone()
			cp.ID = model.NewBlockID()
			cp.Dirty = true
			cp.CleanSource = ""
			single := []model.Block{cp}
			normalizeCopiedBlocks(single)
			return s.serializeSelection(single)
		}

		// Single-block text selections carry only inline formatting (not heading/list container).
		if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
			runes := []rune(blk.Code)
			lo := clampInt(a.Offset, 0, len(runes))
			hi := clampInt(b.Offset, lo, len(runes))
			return string(runes[lo:hi])
		}
		spans := sliceSpansForClipboard(blk.Spans, a.Offset, b.Offset)
		return s.selectionInline(spans)
	}

	firstLen := s.blockSelectionLen(a.Block)
	if a.Block+1 == b.Block && a.Offset == firstLen && b.Offset == 0 {
		return "\n"
	}

	doc := s.SelectedDoc()
	if doc == nil {
		return ""
	}
	return s.serializeSelection(doc.Blocks)
}

func (s *Session) isSingleCellTableActive(blk *model.Block) bool {
	return blk != nil && blk.Kind == model.BlockTable && s.tableActiveBlock == blk.ID && !s.hasWholeAtomicSelection()
}

// SelectedMarkdownForPlugin returns the selected Markdown for host.editor.selection.
// When an entire single non-paragraph block (list item, heading, quote, callout, todo)
// is selected, it preserves the full block-level Markdown prefix so plugins wrapping
// or replacing the selection via host.editor.insert(mode="replace") never strip container syntax.
// For multi-block selections covering separate clean blockquotes ("> A\n\n> B"), it
// preserves their blank-line separation instead of merging them into a single quote.
func (s *Session) SelectedMarkdownForPlugin() string {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return ""
	}
	a, b := s.orderedSelection()
	if a.Block < 0 || b.Block >= len(s.doc.Blocks) {
		return ""
	}
	lastLen := s.blockSelectionLen(b.Block)
	singleCellWholeDoc := len(s.doc.Blocks) == 1 && s.isSingleCellTableActive(&s.doc.Blocks[0])
	if a.Block == 0 && a.Offset == 0 && b.Block == len(s.doc.Blocks)-1 && b.Offset >= lastLen &&
		s.doc.CleanRaw != "" && s.tableExtend == nil && !singleCellWholeDoc {
		allClean := true
		for i := range s.doc.Blocks {
			if s.doc.Blocks[i].Dirty {
				allClean = false
				break
			}
		}
		if allClean {
			return strings.TrimRight(s.doc.CleanRaw, "\r\n")
		}
	}
	if a.Block == b.Block {
		blk := &s.doc.Blocks[a.Block]
		rlen := s.blockSelectionLen(a.Block)
		whole := a.Offset == 0 && b.Offset >= rlen
		if whole && (s.doc.References != nil || slices.ContainsFunc(blk.Spans, func(sp model.Span) bool { return sp.Footnote })) && blk.Kind != model.BlockTable && blk.Kind != model.BlockCode && blk.Kind != model.BlockRawHTML {
			return s.serializeSelection([]model.Block{blk.Clone()})
		}
		if whole && blk.Kind == model.BlockParagraph && !blk.Dirty {
			if strings.TrimSpace(blk.CleanSource) != "" {
				one := []model.Block{blk.Clone()}
				s.expandSelectionReferences(one)
				cp := one[0]
				if !cp.Dirty && strings.TrimSpace(cp.CleanSource) != "" {
					return strings.TrimRight(cp.CleanSource, "\r\n")
				}
			}
		}
		if whole && blk.Kind != model.BlockParagraph && blk.Kind != model.BlockCode &&
			blk.Kind != model.BlockRawHTML && blk.Kind != model.BlockTable &&
			blk.Kind != model.BlockImage && blk.Kind != model.BlockDivider {
			if !blk.Dirty && strings.TrimSpace(blk.CleanSource) != "" {
				one := []model.Block{blk.Clone()}
				s.expandSelectionReferences(one)
				cp := one[0]
				if !cp.Dirty && strings.TrimSpace(cp.CleanSource) != "" {
					return strings.TrimRight(cp.CleanSource, "\r\n")
				}
			}
			cp := blk.Clone()
			cp.ID = model.NewBlockID()
			cp.Dirty = true
			cp.CleanSource = ""
			return strings.TrimRight(s.serializeBlocks([]model.Block{cp}), "\r\n")
		}
		return s.SelectedMarkdown()
	}
	return s.SelectedMarkdown()
}

func hasAnySpanStyle(spans []model.Span) bool {
	for _, sp := range spans {
		if sp.Marks != 0 || sp.Link != "" || sp.ImageSrc != "" || sp.FGColor != "" || sp.BGColor != "" {
			return true
		}
	}
	return false
}

func splitInlineSpansForCopy(spans []model.Span) [][]model.Span {
	lines := [][]model.Span{{}}
	for _, sp := range spans {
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

func serializeInlineBlockMarkdown(spans []model.Span, codec model.MarkdownCodec) string {
	return serializeInlineMarkdownWithText(spans, model.PlainTextOfSpans(spans), codec)
}

func serializeInlineMarkdownWithText(spans []model.Span, rawText string, codec model.MarkdownCodec) string {
	if rawText == "" {
		return ""
	}
	if strings.TrimSpace(rawText) == "" && !hasAnySpanStyle(spans) {
		return rawText
	}
	lineChunks := splitInlineSpansForCopy(spans)
	if len(lineChunks) == 1 {
		if ic, ok := codec.(interface{ SerializeInline([]model.Span) string }); ok {
			return ic.SerializeInline(spans)
		}
		blk := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Spans: spans, Dirty: true}
		if codec != nil {
			md := codec.Serialize(&model.Doc{Blocks: []model.Block{blk}, TrailingLine: "\n"})
			return strings.TrimSuffix(md, "\n")
		}
		return serializeSpansFallback(spans)
	}
	parts := make([]string, 0, len(lineChunks))
	for _, chunk := range lineChunks {
		if len(chunk) == 0 {
			parts = append(parts, "")
			continue
		}
		parts = append(parts, serializeInlineBlockMarkdown(chunk, codec))
	}
	return strings.Join(parts, "\n")
}

func sanitizeTableCellTSV(s string) string {
	if !strings.ContainsAny(s, "\t\r\n") {
		return s
	}
	return strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", "\t", " ").Replace(s)
}

func sliceTableSelection(blk *model.Block, startRune, endRune int) (model.Block, bool) {
	if blk == nil || blk.Table == nil || startRune >= endRune {
		return model.Block{}, false
	}
	tbl := blk.Table
	rMin, rMax := len(tbl.Rows), -1
	cMin, cMax := 1<<30, -1
	pos := 0
	type overlap struct {
		r, c, lo, hi int
	}
	var hits []overlap
	for rIdx, r := range tbl.Rows {
		for cIdx, cell := range r {
			clen := len([]rune(cell.PlainText()))
			cStart, cEnd := pos, pos+clen
			if clen > 0 {
				ovLo := max(startRune, cStart) - cStart
				ovHi := min(endRune, cEnd) - cStart
				if ovLo < ovHi {
					rMin = min(rMin, rIdx)
					rMax = max(rMax, rIdx)
					cMin = min(cMin, cIdx)
					cMax = max(cMax, cIdx)
					hits = append(hits, overlap{r: rIdx, c: cIdx, lo: ovLo, hi: ovHi})
				}
			} else if startRune <= cStart && cStart <= endRune {
				rMin = min(rMin, rIdx)
				rMax = max(rMax, rIdx)
				cMin = min(cMin, cIdx)
				cMax = max(cMax, cIdx)
				hits = append(hits, overlap{r: rIdx, c: cIdx, lo: 0, hi: 0})
			}
			pos = cEnd
			if cIdx+1 < len(r) {
				pos++
			}
		}
		if rIdx+1 < len(tbl.Rows) {
			pos++
		}
	}
	if len(hits) == 0 || rMax < rMin || cMax < cMin {
		return model.Block{}, false
	}
	rows := make([][]model.TableCell, rMax-rMin+1)
	for r := range rows {
		rows[r] = make([]model.TableCell, cMax-cMin+1)
	}
	for _, h := range hits {
		cell := tbl.Rows[h.r][h.c]
		cell.Spans = sliceSpansForClipboard(cell.Spans, h.lo, h.hi)
		rows[h.r-rMin][h.c-cMin] = cell
	}
	var aligns []model.ColAlign
	for c := cMin; c <= cMax; c++ {
		if c < len(tbl.Aligns) {
			aligns = append(aligns, tbl.Aligns[c])
		} else {
			aligns = append(aligns, model.ColAlignNone)
		}
	}
	return model.Block{
		ID:    model.NewBlockID(),
		Kind:  model.BlockTable,
		Table: &model.TableData{Aligns: aligns, Rows: rows, NoHeaderRow: tbl.NoHeaderRow || rMin > 0, HeaderCol: tbl.HeaderCol && cMin == 0},
		Dirty: true,
	}, true
}

func (s *Session) sliceBlockForSelection(idx, lo, hi int, preserveContainer bool) model.Block {
	blk := &s.doc.Blocks[idx]
	rlen := len([]rune(blk.PlainText()))
	if lo == 0 && hi == rlen && preserveContainer {
		cp := blk.Clone()
		cp.ID = model.NewBlockID()
		if cp.Kind == model.BlockNumbered {
			nextIdx := s.numberedListIndex(idx)
			if nextIdx != cp.ListIndex {
				cp.Dirty = true
				cp.CleanSource = ""
			}
			cp.ListIndex = nextIdx
		}
		return cp
	}
	if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
		runes := []rune(blk.Code)
		s0 := clampInt(lo, 0, len(runes))
		s1 := clampInt(hi, s0, len(runes))
		if preserveContainer {
			cp := blk.Clone()
			cp.ID = model.NewBlockID()
			cp.Code = string(runes[s0:s1])
			cp.Dirty = true
			cp.CleanSource = ""
			return cp
		}
		return model.Block{
			ID:    model.NewBlockID(),
			Kind:  model.BlockParagraph,
			Spans: []model.Span{{Text: string(runes[s0:s1])}},
			Dirty: true,
		}
	}
	if blk.Kind == model.BlockTable || blk.Kind == model.BlockImage || blk.Kind == model.BlockDivider {
		runes := []rune(blk.PlainText())
		s0 := clampInt(lo, 0, len(runes))
		s1 := clampInt(hi, s0, len(runes))
		return model.Block{
			ID:    model.NewBlockID(),
			Kind:  model.BlockParagraph,
			Spans: []model.Span{{Text: string(runes[s0:s1])}},
			Dirty: true,
		}
	}
	spans := sliceSpansForClipboard(blk.Spans, lo, hi)
	if !preserveContainer {
		return model.Block{
			ID:    model.NewBlockID(),
			Kind:  model.BlockParagraph,
			Spans: spans,
			Dirty: true,
		}
	}
	cp := blk.Clone()
	cp.ID = model.NewBlockID()
	cp.Spans = spans
	cp.Dirty = true
	cp.CleanSource = ""
	if cp.Kind == model.BlockNumbered {
		cp.ListIndex = s.numberedListIndex(idx)
	}
	return cp
}

func normalizeCopiedBlocks(blocks []model.Block) {
	type ancestor struct {
		orig int
		next int
	}
	var ancestors []ancestor
	for i := range blocks {
		b := &blocks[i]
		isList := b.Kind.IsList()
		orig := b.Indent
		for len(ancestors) > 0 && ancestors[len(ancestors)-1].orig >= orig {
			ancestors = ancestors[:len(ancestors)-1]
		}
		if len(ancestors) > 0 {
			top := ancestors[len(ancestors)-1]
			b.Indent = max(orig-(top.orig-top.next), 0)
			if b.Kind == model.BlockDivider || b.Kind == model.BlockImage {
				b.Indent = min(b.Indent, top.next+3)
			}
		} else if orig > 0 {
			b.Indent = 0
		}
		if b.Indent != orig {
			b.Dirty = true
			b.CleanSource = ""
		}
		if isList {
			ancestors = append(ancestors, ancestor{orig: orig, next: b.Indent})
		}
	}
}

// --- Markdown Serialization & Paste ---

func (s *Session) Markdown() string {
	if s.doc == nil {
		return ""
	}
	if s.codec != nil {
		return s.codec.Serialize(s.doc)
	}
	return fallbackSerialize(s.doc)
}

func fallbackSerialize(doc *model.Doc) string {
	if doc == nil || len(doc.Blocks) == 0 {
		return ""
	}
	var lines []string
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if !b.Dirty && b.CleanSource != "" {
			lines = append(lines, b.CleanSource)
			continue
		}
		lines = append(lines, serializeBlockFallback(b))
	}
	out := strings.Join(lines, "\n\n")
	if doc.TrailingLine != "" && !strings.HasSuffix(out, doc.TrailingLine) {
		out += doc.TrailingLine
	}
	return out
}

func serializeSpansFallback(spans []model.Span) string {
	if len(spans) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, sp := range spans {
		t := sp.Text
		if t == "" {
			continue
		}
		if sp.Marks&model.MarkCode != 0 {
			t = "`" + t + "`"
		}
		if sp.Marks&model.MarkMath != 0 {
			t = "$" + t + "$"
		}
		if sp.Marks&model.MarkBold != 0 {
			t = "**" + t + "**"
		}
		if sp.Marks&model.MarkItalic != 0 {
			t = "*" + t + "*"
		}
		if sp.Marks&model.MarkStrike != 0 {
			t = "~~" + t + "~~"
		}
		if sp.Marks&model.MarkUnderline != 0 {
			t = "<u>" + t + "</u>"
		}
		if sp.Marks&model.MarkSuperscript != 0 {
			t = "^" + t + "^"
		}
		if sp.Marks&model.MarkSubscript != 0 {
			t = "~" + t + "~"
		}
		if sp.Link != "" {
			t = fmt.Sprintf("[%s](%s)", t, sp.Link)
		}
		if sp.FGColor != "" || sp.BGColor != "" {
			t = fmt.Sprintf(`<span data-thinkly-text-color="%s" data-thinkly-background-color="%s">%s</span>`, sp.FGColor, sp.BGColor, t)
		}
		sb.WriteString(t)
	}
	return sb.String()
}

func serializeBlockFallback(b *model.Block) string {
	indent := strings.Repeat(" ", max(b.Indent, 0))
	text := serializeSpansFallback(b.Spans)
	switch b.Kind {
	case model.BlockHeading1:
		return "# " + text
	case model.BlockHeading2:
		return "## " + text
	case model.BlockHeading3:
		return "### " + text
	case model.BlockHeading4:
		return "#### " + text
	case model.BlockHeading5:
		return "##### " + text
	case model.BlockHeading6:
		return "###### " + text
	case model.BlockBullet:
		return indent + "- " + text
	case model.BlockNumbered:
		n := b.ListIndex
		if n <= 0 {
			n = 1
		}
		return fmt.Sprintf("%s%d. %s", indent, n, text)
	case model.BlockTodo:
		mark := " "
		if b.Checked {
			mark = "x"
		}
		return fmt.Sprintf("%s- [%s] %s", indent, mark, text)
	case model.BlockQuote:
		return "> " + strings.ReplaceAll(text, "\n", "\n> ")
	case model.BlockCallout:
		kind := b.Callout
		if kind == "" {
			kind = model.CalloutNote
		}
		return fmt.Sprintf("> [!%s]\n> %s", string(kind), strings.ReplaceAll(text, "\n", "\n> "))
	case model.BlockCode:
		return fmt.Sprintf("```%s\n%s\n```", b.Language, b.Code)
	case model.BlockDivider:
		return "---"
	case model.BlockImage:
		return fmt.Sprintf("![%s](%s)", b.ImageAlt, b.ImageSrc)
	case model.BlockTable:
		if b.Table == nil || len(b.Table.Rows) == 0 {
			return ""
		}
		var rows []string
		for r, row := range b.Table.Rows {
			var cells []string
			for _, c := range row {
				cells = append(cells, serializeSpansFallback(c.Spans))
			}
			rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
			if r == 0 {
				var sep []string
				for col := range row {
					align := model.ColAlignNone
					if col < len(b.Table.Aligns) {
						align = b.Table.Aligns[col]
					}
					switch align {
					case model.ColAlignCenter:
						sep = append(sep, ":---:")
					case model.ColAlignRight:
						sep = append(sep, "---:")
					case model.ColAlignLeft:
						sep = append(sep, ":---")
					default:
						sep = append(sep, "---")
					}
				}
				rows = append(rows, "| "+strings.Join(sep, " | ")+" |")
			}
		}
		return strings.Join(rows, "\n")
	case model.BlockRawHTML:
		return b.Code
	default:
		return text
	}
}

func normalizeTablePasteRaw(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := strings.TrimPrefix(raw, "\uFEFF")
	return strings.NewReplacer(
		"\r\n", "\n",
		"\r", "\n",
		"\u200B", "",
		"\uFEFF", "",
		"\u00A0", " ",
	).Replace(cleaned)
}

func (s *Session) isTablePasteTarget() bool {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return false
	}
	if s.hasMultiBlockSelection() {
		return false
	}
	if s.hasNonEmptySelection() {
		a, b := s.orderedSelection()
		if a.Block == b.Block && a.Block >= 0 && a.Block < len(s.doc.Blocks) {
			return s.doc.Blocks[a.Block].Kind == model.BlockTable && s.doc.Blocks[a.Block].Table != nil
		}
		return false
	}
	idx := clampInt(s.focusedBlock, 0, len(s.doc.Blocks)-1)
	return s.doc.Blocks[idx].Kind == model.BlockTable && s.doc.Blocks[idx].Table != nil
}

func htmlTableRowCountMatches(htmlRaw, mdStr string) bool {
	norm := normalizeTablePasteRaw(mdStr)
	if !strings.HasSuffix(norm, "\n") {
		return false
	}
	lower := strings.ToLower(htmlRaw)
	if !strings.Contains(lower, "<table") {
		return false
	}
	trCount := strings.Count(lower, "<tr")
	expectedRows := strings.Count(norm, "\n") + 1
	return trCount > 1 && trCount == expectedRows
}

func (s *Session) pasteTableWithTrailingEmptyRow(raw string) {
	if s.readOnly || s.doc == nil || len(s.doc.Blocks) == 0 {
		return
	}
	norm := normalizeTablePasteRaw(raw)
	if norm == "" {
		return
	}
	idx := clampInt(s.focusedBlock, 0, len(s.doc.Blocks)-1)
	if s.hasMultiCellTableSelection() || (s.hasWholeAtomicSelection() && s.isTablePasteTarget()) {
		idx = s.selAnchor.Block
	}
	if s.doc.Blocks[idx].Kind == model.BlockTable {
		s.pasteIntoTableBlock(idx, norm, false, true)
	}
}

// Large clipboard text should not pass through Markdown cleanup or be expanded
// into thousands of editable blocks. Keep the usual structured edit for tables,
// nested selections and hosts that cannot switch the current note to source.
func (s *Session) pasteLargeSource(raw string) bool {
	if !files.PreferSourceEditor(raw) || s.readOnly || s.doc == nil || len(s.doc.Blocks) == 0 || s.isTablePasteTarget() || s.IsCollabReadOnly() {
		return false
	}
	host, ok := s.host.(interface {
		PasteLargeSource(*Session, string, int, int, string) bool
	})
	if !ok {
		return false
	}
	md, _ := s.collabSource()
	lo, hi := 0, 0
	if md != "" {
		a, b := s.orderedSelection()
		if s.hasNonEmptySelection() && s.selectionCoversWholeDoc(a, b) {
			hi = len(md)
		} else {
			if s.hasWholeAtomicSelection() || s.hasMultiBlockSelection() {
				return false
			}
			anchor, head, mapped := s.CollabCursorUTF16()
			if !mapped {
				return false
			}
			lo = runeOffsetToByteOffset(md, utf16OffsetToRuneOffset(md, min(anchor, head)))
			hi = runeOffsetToByteOffset(md, utf16OffsetToRuneOffset(md, max(anchor, head)))
			// Do not guess a replacement range across inline formatting.
			if s.hasNonEmptySelection() && (lo == hi || md[lo:hi] != s.SelectedMarkdown()) {
				return false
			}
		}
	}
	return host.PasteLargeSource(s, md, lo, hi, raw)
}

func (s *Session) pushInlinePasteUndo(idx int) {
	// A one-block document already costs less to clone. During collaboration,
	// keep full snapshots to avoid rebuilding them on the next remote edit.
	if len(s.doc.Blocks) == 1 || s.collabLocalClientID() != "" || len(s.collabPeersSnapshot()) != 0 {
		s.pushUndo()
		return
	}
	// If collaboration starts later, rebase with the original block order.
	s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
}

func (s *Session) PasteText(raw string) {
	if s.readOnly || s.doc == nil || len(s.doc.Blocks) == 0 {
		return
	}
	if s.pasteLargeSource(raw) {
		return
	}
	s.clearAutoConvertState()
	idx := s.focusedBlock
	if idx < 0 || idx >= len(s.doc.Blocks) {
		idx = 0
	}

	// Code / RawHTML block pastes raw text literally at caret (dedenting common leading indent on multi-line code).
	if !s.hasMultiBlockSelection() && !s.hasWholeAtomicSelection() {
		curBlk := &s.doc.Blocks[idx]
		if curBlk.Kind == model.BlockCode || curBlk.Kind == model.BlockRawHTML {
			codeNorm := strings.TrimPrefix(raw, "\uFEFF")
			codeNorm = strings.ReplaceAll(strings.ReplaceAll(codeNorm, "\r\n", "\n"), "\r", "\n")
			if codeNorm == "" {
				return
			}
			if curBlk.Kind == model.BlockCode && curBlk.Language != "math" && strings.Contains(codeNorm, "\n") && s.isCaretAtLineStartInBlock(idx) {
				codeNorm = dedentCodeSnippet(codeNorm)
			}
			s.pushUndo()
			s.firstLineDeleteArmed = false
			s.replaceCurrentSelectionInBlock(idx, codeNorm)
			return
		}
	}

	if s.tryPasteURLOverSelection(raw) {
		return
	}
	if s.pasteMarkdownSource(raw) {
		return
	}

	cleanRaw := normalizeTablePasteRaw(raw)
	norm := cleanRaw
	if s.isTablePasteTarget() {
		norm = cleanRaw
	} else if cleanRaw != "" && strings.Trim(cleanRaw, " \t") == "" && !strings.Contains(cleanRaw, "\n") {
		norm = cleanRaw
	} else if s.codec != nil {
		norm = s.codec.NormalizePaste(raw)
	}
	if norm == "" {
		return
	}
	if s.pasteOverMultiSelection(norm) {
		return
	}

	b := &s.doc.Blocks[idx]
	if b.Kind == model.BlockTable && b.Table != nil {
		s.pasteIntoTableBlock(idx, norm, false, false)
		return
	}
	s.firstLineDeleteArmed = false

	// Empty paragraph receiving TSV text converts directly into a table block.
	if b.Kind == model.BlockParagraph && b.PlainText() == "" && strings.Contains(norm, "\t") {
		if tbl := s.buildTableFromTSV(norm); tbl != nil {
			s.pushUndo()
			b.Kind = model.BlockTable
			b.Table = tbl
			b.Spans = nil
			b.Dirty = true
			b.CleanSource = ""
			s.tableActiveBlock = b.ID
			s.tableActiveRow = 0
			s.tableActiveCol = 0
			s.focusPending = true
			s.markDirty()
			return
		}
	}

	// Single-line text without block markers inserts inline at selection (preserving leading/trailing spaces).
	if !strings.Contains(norm, "\n") && !looksLikeMarkdownBlock(norm) && b.Kind != model.BlockDivider && b.Kind != model.BlockImage {
		s.pushInlinePasteUndo(idx)
		if !looksLikeInlineMarkdown(norm) {
			s.replaceCurrentSelectionInBlock(idx, norm)
		} else {
			s.replaceSelectionWithSpansInBlock(idx, s.parseInlineSpans(norm))
		}
		return
	}

	s.pushUndo()
	var parsed *model.Doc
	if s.codec != nil {
		parsed = s.codec.Parse(norm)
	} else {
		parsed = fallbackParsePaste(norm)
	}
	if parsed == nil || len(parsed.Blocks) == 0 {
		if b.Kind != model.BlockDivider && b.Kind != model.BlockImage {
			s.replaceCurrentSelectionInBlock(idx, norm)
		}
		return
	}

	// Collapse blank separator blocks so pasting never spawns empty paragraph blocks (Notion / Feishu rule).
	filtered := make([]model.Block, 0, len(parsed.Blocks))
	for _, pb := range parsed.Blocks {
		if pb.Kind == model.BlockParagraph && pb.Indent == 0 && len(pb.Spans) == 0 {
			continue
		}
		if pb.ID == 0 {
			pb.ID = model.NewBlockID()
		}
		pb.Dirty = true
		pb.CleanSource = ""
		filtered = append(filtered, pb)
	}
	if len(filtered) == 0 {
		return
	}

	if len(filtered) > 1 && acceptsParagraphPaste(b.Kind) {
		// Plain paragraphs belong to the current item. Keep the original
		// paragraph breaks and rich spans, but let structural blocks splice.
		if spans := paragraphPasteSpans(filtered); len(spans) > 0 {
			s.replaceSelectionWithSpansInBlock(idx, spans)
			return
		}
	}
	if len(filtered) == 1 && filtered[0].Kind == model.BlockParagraph && b.Kind != model.BlockDivider && b.Kind != model.BlockImage {
		s.replaceSelectionWithSpansInBlock(idx, filtered[0].Spans)
		return
	}
	if len(filtered) == 1 && filtered[0].Kind == model.BlockImage &&
		filtered[0].ImageWidth == 0 && (filtered[0].ImageAlign == "" || filtered[0].ImageAlign == model.ImageAlignLeft) && filtered[0].ImageCrop.IsZero() &&
		b.Kind != model.BlockDivider && b.Kind != model.BlockImage && b.Kind != model.BlockTable && b.Kind != model.BlockCode && b.Kind != model.BlockRawHTML {
		curLen := len([]rune(b.PlainText()))
		a, endPos := s.orderedSelection()
		lo, hi := curLen, curLen
		if a.Block == idx && endPos.Block == idx {
			lo = clampInt(a.Offset, 0, curLen)
			hi = clampInt(endPos.Offset, lo, curLen)
		}
		if lo > 0 || hi < curLen {
			img := filtered[0]
			label := img.ImageAlt
			altEmpty := label == ""
			if altEmpty {
				label = fallbackInlineImageAlt(img.ImageSrc)
			}
			s.replaceSelectionWithSpansInBlock(idx, []model.Span{{
				Text:          label,
				ImageSrc:      img.ImageSrc,
				ImageRef:      img.ImageRef,
				ImageTitle:    img.ImageTitle,
				ImageAltEmpty: altEmpty,
			}})
			return
		}
	}

	s.splicePastedBlocksAtSelection(idx, filtered)
}

func paragraphPasteSpans(blocks []model.Block) []model.Span {
	var spans []model.Span
	for i, b := range blocks {
		if b.Kind != model.BlockParagraph || b.Indent != 0 || b.QuoteDepth != 0 {
			return nil
		}
		if i > 0 {
			lines := max(1, b.SourceLine-blocks[i-1].SourceEndLine)
			spans = append(spans, model.Span{Text: strings.Repeat("\n", lines)})
		}
		spans = append(spans, b.Spans...)
	}
	return spans
}

// Paste self-contained source blocks before the generic clipboard cleanup
// can flatten references, interpret code tabs as TSV or discard blank lines.
func (s *Session) pasteMarkdownSource(raw string) bool {
	if s.readOnly || s.IsCollabReadOnly() || s.codec == nil || !s.isMarkdownNote() || !s.canReplaceSelection() {
		return false
	}
	a, b := s.orderedSelection()
	left, right := &s.doc.Blocks[a.Block], &s.doc.Blocks[b.Block]
	inTable := s.isTablePasteTarget()
	whole := !inTable && a.Block == 0 && a.Offset == 0 && b.Block == len(s.doc.Blocks)-1 &&
		b.Offset == s.blockSelectionLen(b.Block) && (s.hasNonEmptySelection() || left.Kind == model.BlockParagraph)
	pasted := markdown.ParseSourcePaste(raw)
	if pasted == nil || !whole && !markdown.MergePasteReferences(s.doc, pasted) {
		return false
	}
	if !whole && pasted.References != nil {
		// The blank line separating the body from a hidden definition is
		// not another paragraph (or spreadsheet row) at the caret.
		for len(pasted.Blocks) > 1 {
			last := &pasted.Blocks[len(pasted.Blocks)-1]
			if last.Kind != model.BlockParagraph || last.PlainText() != "" || strings.TrimSpace(last.CleanSource) != "" {
				break
			}
			pasted.Blocks = pasted.Blocks[:len(pasted.Blocks)-1]
		}
	}
	var footnotes []model.Block
	if !whole {
		footnotes = markdown.MergePasteFootnotes(s.doc, pasted)
	}
	beginPaste := func() {
		s.pushUndo()
		if len(footnotes) > 0 {
			s.spliceBlocks(len(s.doc.Blocks), len(s.doc.Blocks), footnotes)
		}
		if pasted.References != nil {
			s.doc.References = pasted.References
		}
		s.firstLineDeleteArmed = false
	}
	if inTable {
		if len(pasted.Blocks) == 1 && pasted.Blocks[0].Table != nil {
			return s.pasteTableCells(pasted.Blocks[0].Table.Rows, beginPaste)
		}
		spans := paragraphPasteSpans(pasted.Blocks)
		if len(spans) == 0 {
			// Fenced or mixed source belongs in a single cell. A literal tab
			// or newline inside a code example is never a row delimiter.
			spans = []model.Span{{Text: strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")}}
			pasted.References = nil
			footnotes = nil
		}
		if s.hasMultiCellTableSelection() || s.hasWholeAtomicSelection() {
			return s.pasteTableCells([][]model.TableCell{{{Spans: spans}}}, beginPaste)
		}
		beginPaste()
		s.spliceSpansIntoActiveTableCell(a.Block, spans)
		return true
	}
	if !whole && a.Block == b.Block && (acceptsParagraphPaste(left.Kind) || left.Kind == model.BlockParagraph || left.Kind.IsHeading()) {
		if spans := paragraphPasteSpans(pasted.Blocks); len(spans) != 0 && (len(pasted.Blocks) == 1 || acceptsParagraphPaste(left.Kind)) {
			beginPaste()
			s.replaceSelectionWithSpansInBlock(a.Block, spans)
			return true
		}
		if acceptsParagraphPaste(left.Kind) || left.Indent != 0 || left.QuoteDepth != 0 {
			// Keep unfinished examples from swallowing the suffix or the
			// next list item when this document is reopened.
			last := &pasted.Blocks[len(pasted.Blocks)-1]
			if blockHasUnclosedCodeFence(last) || blockHasUnclosedRawHTML(last) {
				if last.Kind == model.BlockRawHTML {
					last.Kind, last.Language = model.BlockCode, "html"
				}
				last.CleanSource, last.Dirty = "", true
			}
			beginPaste()
			s.splicePastedBlocksAtSelection(a.Block, pasted.Blocks)
			return true
		}
	}
	// Don't split a nested item, table cell, media item or other atomic block.
	// At either edge of a heading we can keep the entire heading intact.
	canSplit := func(block *model.Block, pos Position) bool {
		return block.Indent == 0 && block.QuoteDepth == 0 && (block.Kind == model.BlockParagraph ||
			block.Kind.IsHeading() && len(block.Spans) > 0 && (pos.Offset == 0 || pos.Offset == s.blockSelectionLen(pos.Block)))
	}
	if !whole && (!canSplit(left, a) || !canSplit(right, b)) {
		return false
	}
	inserted := make([]model.Block, 0, len(pasted.Blocks)+2)
	if a.Offset > 0 {
		prefix := left.Clone()
		if a.Offset < s.blockSelectionLen(a.Block) {
			prefix.Spans = sliceSpans(left.Spans, 0, a.Offset)
			prefix.CleanSource, prefix.Dirty = "", true
		}
		inserted = append(inserted, prefix)
	}
	inserted = append(inserted, pasted.Blocks...)
	focus := a.Block + len(inserted) - 1
	if length := s.blockSelectionLen(b.Block); b.Offset < length {
		suffix := right.Clone()
		if a.Block == b.Block && a.Offset > 0 {
			suffix.ID = model.NewBlockID()
		}
		if b.Offset > 0 {
			suffix.Spans = sliceSpans(right.Spans, b.Offset, length)
			suffix.CleanSource, suffix.Dirty = "", true
		}
		inserted = append(inserted, suffix)
	}
	if !whole && s.wouldSpliceCorruptBoundaries(a.Block, b.Block+1, inserted) {
		return false
	}
	beginPaste()
	s.spliceBlocks(a.Block, b.Block+1, inserted)
	if whole && pasted.References == nil {
		s.doc.References = nil
	}
	if whole && s.doc.TrailingLine == "" && s.doc.LineEnding == "" {
		s.doc.TrailingLine = pasted.TrailingLine
	}
	s.focusedBlock = focus
	s.selAnchor = Position{Block: focus, Offset: s.blockSelectionLen(focus)}
	s.selHead = s.selAnchor
	s.focusPending, s.selSyncPending, s.multiSelFocusPending = true, true, false
	s.markDirty()
	return true
}

// extractHTMLComments collects real inline HTML comments ("<!-- ... -->") in order
// from a clean Markdown source line, skipping backslash escapes and inline backtick
// code spans so literal comment text is never duplicated as a hidden comment.
func extractHTMLComments(cleanSrc string) string {
	if !strings.Contains(cleanSrc, "<!--") {
		return ""
	}
	var out strings.Builder
	n := len(cleanSrc)
	for i := 0; i < n; {
		if cleanSrc[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if cleanSrc[i] == '`' {
			ticks := 0
			for i+ticks < n && cleanSrc[i+ticks] == '`' {
				ticks++
			}
			j := i + ticks
			closed := false
			for j < n {
				if cleanSrc[j] == '`' {
					run := 0
					for j+run < n && cleanSrc[j+run] == '`' {
						run++
					}
					if run == ticks {
						i = j + run
						closed = true
						break
					}
					j += run
					continue
				}
				j++
			}
			if !closed {
				i += ticks
			}
			continue
		}
		if strings.HasPrefix(cleanSrc[i:], "<!--") {
			j := strings.Index(cleanSrc[i+4:], "-->")
			if j < 0 {
				break
			}
			end := i + 4 + j + 3
			out.WriteString(cleanSrc[i:end])
			i = end
			continue
		}
		i++
	}
	return out.String()
}

// isUnclosedRawHTML reports whether raw ends inside an unclosed CommonMark
// HTML block (types 1-5) so splicing a new Markdown block right after it
// would be swallowed into the raw HTML block on reload.
func isUnclosedRawHTML(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	kind := ""
	for _, line := range strings.Split(norm, "\n") {
		if kind == "" {
			trimmed := strings.TrimLeft(line, " ")
			if len(line)-len(trimmed) > 3 {
				continue
			}
			low := strings.ToLower(trimmed)
			if tag := htmlType1OpenTag(low); tag != "" {
				kind = "tag:" + tag
			} else {
				switch {
				case strings.HasPrefix(trimmed, "<!--"):
					kind = "comment"
				case strings.HasPrefix(trimmed, "<?"):
					kind = "pi"
				case strings.HasPrefix(trimmed, "<![CDATA["):
					kind = "cdata"
				case len(trimmed) >= 3 && strings.HasPrefix(trimmed, "<!") &&
					((trimmed[2] >= 'A' && trimmed[2] <= 'Z') || (trimmed[2] >= 'a' && trimmed[2] <= 'z')):
					kind = "decl"
				}
			}
		}
		if kind != "" && htmlRawLineCloses(kind, line) {
			kind = ""
		}
	}
	return kind != ""
}

func htmlType1OpenTag(low string) string {
	for _, tag := range []string{"pre", "script", "style", "textarea", "svg", "iframe"} {
		prefix := "<" + tag
		if strings.HasPrefix(low, prefix) {
			rest := low[len(prefix):]
			if rest == "" || rest[0] == '>' || rest[0] == '/' || rest[0] == ' ' || rest[0] == '\t' {
				if strings.HasPrefix(rest, "/>") || (strings.Contains(rest, "/>") && !strings.ContainsRune(rest, '>')) {
					return ""
				}
				return tag
			}
		}
	}
	return ""
}

// blockHasUnclosedRawHTML checks RawHTML blocks (and <pre>-origin BlockCode
// CleanSource) for unclosed HTML blocks that would swallow following blocks.
func blockHasUnclosedRawHTML(blk *model.Block) bool {
	if blk == nil {
		return false
	}
	if blk.Kind == model.BlockRawHTML {
		if !blk.Dirty && blk.CleanSource != "" && isUnclosedRawHTML(blk.CleanSource) {
			return true
		}
		return isUnclosedRawHTML(blk.Code)
	}
	if blk.Kind == model.BlockCode && !blk.Dirty && blk.CleanSource != "" {
		first := blk.CleanSource
		if nl := strings.IndexByte(first, '\n'); nl >= 0 {
			first = first[:nl]
		}
		trimmed := strings.ToLower(strings.TrimLeft(first, " "))
		if len(first)-len(trimmed) <= 3 && strings.HasPrefix(trimmed, "<pre") {
			return isUnclosedRawHTML(blk.CleanSource)
		}
	}
	return false
}

// blockHasUnclosedCodeFence reports whether a non-dirty block's CleanSource opens
// a CommonMark fenced code block without a matching closing fence line.
func blockHasUnclosedCodeFence(blk *model.Block) bool {
	if blk == nil || blk.Dirty || blk.CleanSource == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(blk.CleanSource, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(strings.TrimRight(norm, "\n"), "\n")
	first := lines[0]
	trimmed := strings.TrimLeft(first, " ")
	if len(first)-len(trimmed) > 3 || len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return false
	}
	fenceLen := 0
	for fenceLen < len(trimmed) && trimmed[fenceLen] == ch {
		fenceLen++
	}
	if fenceLen < 3 {
		return false
	}
	if ch == '`' && strings.ContainsRune(trimmed[fenceLen:], '`') {
		return false
	}
	for _, line := range lines[1:] {
		lt := strings.TrimLeft(line, " ")
		if len(line)-len(lt) > 3 || len(lt) < fenceLen {
			continue
		}
		n := 0
		for n < len(lt) && lt[n] == ch {
			n++
		}
		if n >= fenceLen && strings.Trim(lt[n:], " \t") == "" {
			return false
		}
	}
	return true
}

const blockSwallowSentinel = "BLOCKSWALLOWSENTINEL9F3A7C2E"

func (s *Session) blockSwallowsFollowingBlocks(blk *model.Block) bool {
	if blk == nil {
		return false
	}
	if blockHasUnclosedRawHTML(blk) || blockHasUnclosedCodeFence(blk) {
		return true
	}
	if s.codec != nil {
		seg := strings.TrimRight(s.serializeBlocks([]model.Block{blk.Clone()}), "\r\n")
		if seg == "" {
			return false
		}
		probe := seg + "\n\n" + blockSwallowSentinel + "\n"
		parsed := s.parseMarkdownDoc(probe)
		if parsed == nil || len(parsed.Blocks) < 2 {
			return true
		}
		last := parsed.Blocks[len(parsed.Blocks)-1]
		if last.Kind != model.BlockParagraph || last.Indent != 0 || last.QuoteDepth != 0 || strings.TrimSpace(last.PlainText()) != blockSwallowSentinel {
			return true
		}
		return false
	}
	return false
}

func isFrontmatterFenceLine(line string) bool {
	trimmed := strings.TrimRight(strings.TrimSuffix(line, "\r"), " \t")
	return trimmed == "---"
}

func (s *Session) pairCorruptsBoundary(left, right *model.Block) bool {
	if left == nil || right == nil || s.codec == nil {
		return false
	}
	dummy := model.Block{
		ID:    model.NewBlockID(),
		Kind:  model.BlockParagraph,
		Spans: []model.Span{{Text: blockSwallowSentinel}},
		Dirty: true,
	}
	pL := s.parseMarkdownDoc(s.serializeBlocks([]model.Block{dummy, left.Clone()}))
	pR := s.parseMarkdownDoc(s.serializeBlocks([]model.Block{dummy, right.Clone()}))
	if pL == nil || pR == nil || len(pL.Blocks) != 2 || len(pR.Blocks) != 2 {
		return false
	}
	if pL.Blocks[1].Kind != left.Kind || pR.Blocks[1].Kind != right.Kind {
		return false
	}
	pBoth := s.parseMarkdownDoc(s.serializeBlocks([]model.Block{dummy, left.Clone(), right.Clone()}))
	if pBoth == nil || len(pBoth.Blocks) != 3 {
		return true
	}
	gotR := pBoth.Blocks[2]
	expR := pR.Blocks[1]
	return gotR.Kind != expR.Kind ||
		gotR.Language != expR.Language ||
		gotR.QuoteDepth != expR.QuoteDepth ||
		gotR.Code != expR.Code ||
		gotR.PlainText() != expR.PlainText()
}

// wouldSpliceCorruptBoundaries checks whether replacing s.doc.Blocks[replaceStart:replaceEnd]
// with replacement would cause any block to swallow or reclassify adjacent blocks on reload
// (such as unclosed HTML/fences, matching closing tags like <script>...</script>, or a
// document-start "---" divider turning trailing blocks into yaml-frontmatter).
func (s *Session) wouldSpliceCorruptBoundaries(replaceStart, replaceEnd int, replacement []model.Block) bool {
	if s.doc == nil {
		return false
	}
	replaceStart = clampInt(replaceStart, 0, len(s.doc.Blocks))
	replaceEnd = clampInt(replaceEnd, replaceStart, len(s.doc.Blocks))
	suffix := s.doc.Blocks[replaceEnd:]

	for i := range replacement {
		hasNext := i+1 < len(replacement) || len(suffix) > 0
		if hasNext && s.blockSwallowsFollowingBlocks(&replacement[i]) {
			return true
		}
		if i+1 < len(replacement) && s.pairCorruptsBoundary(&replacement[i], &replacement[i+1]) {
			return true
		}
	}
	if len(replacement) > 0 && len(suffix) > 0 {
		if s.pairCorruptsBoundary(&replacement[len(replacement)-1], &suffix[0]) {
			return true
		}
	}
	if replaceStart > 0 {
		prev := &s.doc.Blocks[replaceStart-1]
		if len(replacement) > 0 {
			if s.blockSwallowsFollowingBlocks(prev) || s.pairCorruptsBoundary(prev, &replacement[0]) {
				return true
			}
		} else if len(suffix) > 0 {
			if s.blockSwallowsFollowingBlocks(prev) || s.pairCorruptsBoundary(prev, &suffix[0]) {
				return true
			}
		}
	}
	if replaceStart == 0 && s.codec != nil {
		headLen := len(replacement) + len(suffix)
		if headLen >= 2 {
			head := make([]model.Block, 0, headLen)
			for i := range replacement {
				head = append(head, replacement[i].Clone())
			}
			for i := range suffix {
				head = append(head, suffix[i].Clone())
			}
			if !(head[0].Kind == model.BlockCode && head[0].Language == "yaml-frontmatter") {
				serialized := s.serializeBlocks(head)
				firstLine := serialized
				if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
					firstLine = firstLine[:nl]
				}
				if isFrontmatterFenceLine(firstLine) {
					if parsed := s.parseMarkdownDoc(serialized); parsed != nil && len(parsed.Blocks) > 0 &&
						parsed.Blocks[0].Kind == model.BlockCode && parsed.Blocks[0].Language == "yaml-frontmatter" {
						return true
					}
				}
			}
		}
	}
	return false
}

func (s *Session) rawHTMLPrefixCaret(prefixRaw string, repBlocks []model.Block, baseIdx, lo, cleanLen int) (int, int) {
	if len(repBlocks) == 1 && repBlocks[0].Kind == model.BlockRawHTML {
		return baseIdx, clampInt(lo+cleanLen, 0, s.blockSelectionLen(baseIdx))
	}
	prefixBlocks := s.reparsePartialRawHTML(prefixRaw)
	if len(prefixBlocks) == 0 {
		return baseIdx, 0
	}
	rel := min(len(prefixBlocks)-1, len(repBlocks)-1)
	targetIdx := baseIdx + rel
	lastPrefix := prefixBlocks[len(prefixBlocks)-1]
	off := utf8.RuneCountInString(lastPrefix.PlainText())
	if lastPrefix.Kind == model.BlockCode || lastPrefix.Kind == model.BlockRawHTML {
		off = utf8.RuneCountInString(lastPrefix.Code)
	}
	return targetIdx, clampInt(off, 0, s.blockSelectionLen(targetIdx))
}

func firstTableCellInRange(tbl *model.TableData, startRune, endRune int) (row, col, relOff int, ok bool) {
	if tbl == nil || startRune > endRune {
		return 0, 0, 0, false
	}
	pos := 0
	emptyRow, emptyCol := -1, -1
	for rIdx, r := range tbl.Rows {
		for cIdx, cell := range r {
			clen := utf8.RuneCountInString(cell.PlainText())
			cStart, cEnd := pos, pos+clen
			ovLo := max(startRune, cStart) - cStart
			ovHi := min(endRune, cEnd) - cStart
			if ovLo < ovHi {
				return rIdx, cIdx, ovLo, true
			}
			if emptyRow < 0 && startRune <= cStart && cStart <= endRune && clen == 0 {
				emptyRow, emptyCol = rIdx, cIdx
			}
			pos = cEnd
			if cIdx+1 < len(r) {
				pos++
			}
		}
		if rIdx+1 < len(tbl.Rows) {
			pos++
		}
	}
	if emptyRow >= 0 {
		return emptyRow, emptyCol, 0, true
	}
	return 0, 0, 0, false
}

func (s *Session) reparsePartialRawHTML(raw string) []model.Block {
	if s.codec == nil {
		if raw == "" {
			return nil
		}
		return []model.Block{{ID: model.NewBlockID(), Kind: model.BlockRawHTML, Code: raw, Dirty: true}}
	}
	parsed := s.parseMarkdownDoc(raw)
	if parsed == nil {
		return nil
	}
	out := make([]model.Block, 0, len(parsed.Blocks))
	for _, blk := range parsed.Blocks {
		if blk.Kind == model.BlockParagraph && blk.Indent == 0 && len(blk.Spans) == 0 && strings.TrimSpace(blk.CleanSource) == "" {
			continue
		}
		blk.ID = model.NewBlockID()
		if blk.CleanSource == "" {
			blk.Dirty = true
		} else {
			blk.Dirty = false
		}
		out = append(out, blk)
	}
	if len(out) > 0 {
		if exp, ok := s.codec.(interface{ ExpandBlockRefCleanSources([]model.Block, string) }); ok {
			exp.ExpandBlockRefCleanSources(out, raw)
		}
	}
	return out
}

func tablesCellsIdentical(a, b *model.TableData) bool {
	if a == nil || b == nil || len(a.Rows) != len(b.Rows) {
		return false
	}
	for r := range a.Rows {
		if len(a.Rows[r]) != len(b.Rows[r]) {
			return false
		}
		for c := range a.Rows[r] {
			if !slices.Equal(normalizeSpans(a.Rows[r][c].Spans), normalizeSpans(b.Rows[r][c].Spans)) {
				return false
			}
		}
	}
	return true
}

func (s *Session) blocksStructurallyEqual(a, b *model.Block) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Kind != b.Kind || a.Indent != b.Indent || a.QuoteDepth != b.QuoteDepth ||
		a.Checked != b.Checked || a.Callout != b.Callout || a.Language != b.Language ||
		a.Code != b.Code || a.ImageSrc != b.ImageSrc || a.ImageAlt != b.ImageAlt ||
		!slices.Equal(a.Spans, b.Spans) {
		return false
	}
	if s.codec == nil {
		return a.CleanSource == b.CleanSource
	}
	sa := strings.TrimRight(s.serializeBlocks([]model.Block{a.Clone()}), "\r\n")
	sb := strings.TrimRight(s.serializeBlocks([]model.Block{b.Clone()}), "\r\n")
	return sa == sb
}

func tableGridDims(raw string) (rows, cols int) {
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	rows = len(lines)
	for _, line := range lines {
		c := strings.Count(line, "\t") + 1
		if c > cols {
			cols = c
		}
	}
	return rows, cols
}

func htmlRawLineCloses(kind, line string) bool {
	if strings.HasPrefix(kind, "tag:") {
		tag := strings.TrimPrefix(kind, "tag:")
		return strings.Contains(strings.ToLower(line), "</"+tag+">")
	}
	switch kind {
	case "comment":
		return strings.Contains(line, "-->")
	case "pi":
		return strings.Contains(line, "?>")
	case "cdata":
		return strings.Contains(line, "]]>")
	case "decl":
		return strings.Contains(line, ">")
	default:
		return false
	}
}

// preserveBlockComments reattaches hidden HTML comments from origClean onto a
// cleanly re-serialized block so SerializeMarkdown retains them verbatim.
func (s *Session) preserveBlockComments(blk *model.Block, origClean string) {
	if blk == nil || s.codec == nil {
		return
	}
	comments := extractHTMLComments(origClean)
	if comments == "" {
		return
	}
	tmp := blk.Clone()
	tmp.Dirty = true
	tmp.CleanSource = ""
	ser := strings.TrimRight(s.codec.Serialize(&model.Doc{Blocks: []model.Block{tmp}}), "\r\n")
	if ser == "" && blk.PlainText() == "" {
		return
	}
	blk.CleanSource = ser + comments
	blk.Dirty = false
}

// InsertMarkdown inserts Markdown-formatted content from a plugin or host action
// into a Markdown note, rendering native blocks immediately while preserving
// each newly parsed block's CleanSource so invisible HTML comments (e.g. plugin
// markers) survive serialization verbatim. When replaceSelection is false, any
// active selection is collapsed to its end without deleting selected text (and
// Undo restores the original pre-insert selection).
func (s *Session) InsertMarkdown(source string, replaceSelection bool) bool {
	if s.readOnly || s.doc == nil || len(s.doc.Blocks) == 0 {
		return false
	}

	clean := strings.TrimPrefix(source, "\uFEFF")
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, "\r\n", "\n"), "\r", "\n")

	// Compute effective selection range WITHOUT mutating s.selAnchor/s.selHead or
	// flushing overlays yet so pushUndo() records the pre-insert selection
	// (including reverse selections) and failed/no-op calls have zero side effects.
	rawA, rawB := s.orderedSelection()
	if rawA.Block < 0 || rawB.Block >= len(s.doc.Blocks) {
		return false
	}
	hadNonEmpty := s.hasNonEmptySelection()
	a, b := rawA, rawB
	if !replaceSelection && hadNonEmpty {
		a = rawB
		b = rawB
	}
	first, last := a.Block, b.Block
	if first != last && s.crossesHiddenFold(first, last) && !s.selectionCoversWholeDoc(a, b) {
		return false
	}

	isRichKind := func(k model.BlockKind) bool {
		return k != model.BlockTable && k != model.BlockImage && k != model.BlockDivider && k != model.BlockCode && k != model.BlockRawHTML
	}
	parsed := s.parseMarkdownDoc(clean)
	var incomingRefs *model.ReferenceSource
	if parsed != nil && parsed.References != nil {
		replacingAll := first == 0 && a.Offset == 0 && last == len(s.doc.Blocks)-1 && b.Offset == s.blockSelectionLen(last)
		if !replacingAll && !markdown.MergePasteReferences(s.doc, parsed) {
			return false
		}
		incomingRefs = parsed.References
	}
	beginMutation := func() {
		s.pushUndo()
		if incomingRefs != nil {
			s.doc.References = incomingRefs
		}
		s.firstLineDeleteArmed = false
		s.clearAutoConvertState()
		s.closeNonAnnotationOverlays()
	}

	blocks := make([]model.Block, 0)
	if clean != "" && parsed != nil {
		for _, blk := range parsed.Blocks {
			if blk.Kind == model.BlockParagraph && blk.Indent == 0 && len(blk.Spans) == 0 && strings.TrimSpace(blk.CleanSource) == "" {
				continue
			}
			blk.ID = model.NewBlockID()
			if blk.CleanSource == "" {
				blk.Dirty = true
			} else {
				blk.Dirty = false
			}
			blocks = append(blocks, blk)
		}
		if len(blocks) > 0 && s.codec != nil && incomingRefs == nil {
			if exp, ok := s.codec.(interface{ ExpandBlockRefCleanSources([]model.Block, string) }); ok {
				exp.ExpandBlockRefCleanSources(blocks, clean)
			}
		}
	}

	// Empty replacement (delete selection while preserving untouched endpoints
	// and hidden HTML comments on partially retained rich-text blocks).
	if len(blocks) == 0 {
		if !replaceSelection || !hadNonEmpty {
			return false
		}
		if first < last {
			firstLen := s.blockSelectionLen(first)
			if firstLen > 0 && a.Offset >= firstLen && !(last == first+1 && b.Offset == 0) {
				first++
				a = Position{Block: first, Offset: 0}
			}
			if first < last && b.Offset == 0 && !(last == first+1 && a.Offset >= s.blockSelectionLen(first)) {
				last--
				b = Position{Block: last, Offset: s.blockSelectionLen(last)}
			}
		}
		if first == last {
			blk := &s.doc.Blocks[first]
			rlen := s.blockSelectionLen(first)
			if a.Offset == b.Offset {
				return false
			}
			whole := a.Offset == 0 && b.Offset >= rlen
			if whole && (blk.Kind == model.BlockImage || blk.Kind == model.BlockDivider ||
				(blk.Kind == model.BlockTable && rlen > 0 && !s.isSingleCellTableActive(blk)) ||
				s.isPreviewOnlyCodeBlock(first) ||
				(rawA.Block < rawB.Block && len(s.doc.Blocks) > 1)) {
				if len(s.doc.Blocks) > 1 && s.wouldSpliceCorruptBoundaries(first, first+1, nil) {
					return false
				}
				beginMutation()
				if len(s.doc.Blocks) == 1 {
					nb := model.Block{ID: blk.ID, Kind: model.BlockParagraph, Dirty: true}
					s.doc.Blocks[first] = nb
					s.focusedBlock = first
					s.selAnchor = Position{Block: first, Offset: 0}
					s.selHead = s.selAnchor
				} else {
					s.spliceBlocks(first, first+1, nil)
					nextIdx := min(first, len(s.doc.Blocks)-1)
					s.focusedBlock = nextIdx
					s.selAnchor = Position{Block: nextIdx, Offset: 0}
					s.selHead = s.selAnchor
				}
				s.multiSelFocusPending = s.needsDetachedSelectionFocus()
				s.focusPending = !s.multiSelFocusPending
				s.selSyncPending = !s.multiSelFocusPending
				s.markDirty()
				return true
			}
			if blk.Kind == model.BlockTable && blk.Table != nil {
				r1, c1, relOff1, ok1 := firstTableCellInRange(blk.Table, a.Offset, b.Offset)
				beginMutation()
				clearTableRangeAt(blk.Table, a.Offset, b.Offset, "")
				blk.Dirty = true
				blk.CleanSource = ""
				s.focusedBlock = first
				caret := a.Offset
				if ok1 && r1 < len(blk.Table.Rows) && c1 < len(blk.Table.Rows[r1]) {
					s.tableActiveBlock = blk.ID
					s.tableActiveRow = r1
					s.tableActiveCol = c1
					cellLen := utf8.RuneCountInString(blk.Table.Rows[r1][c1].PlainText())
					caret = tableCellStartOffset(blk.Table, r1, c1) + clampInt(relOff1, 0, cellLen)
				} else if row, col, _, _, ok := tableCellAtRuneRange(blk.Table, a.Offset, a.Offset); ok {
					s.tableActiveBlock = blk.ID
					s.tableActiveRow = row
					s.tableActiveCol = col
				}
				s.selAnchor = Position{Block: first, Offset: caret}
				s.selHead = s.selAnchor
				s.focusPending = true
				s.selSyncPending = true
				s.multiSelFocusPending = false
				s.markDirty()
				return true
			}
			if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
				runes := []rune(blk.Code)
				lo := clampInt(a.Offset, 0, len(runes))
				hi := clampInt(b.Offset, lo, len(runes))
				newCode := string(runes[:lo]) + string(runes[hi:])
				if blk.Kind == model.BlockRawHTML {
					repBlocks := s.reparsePartialRawHTML(newCode)
					if len(repBlocks) == 0 {
						if len(s.doc.Blocks) > 1 && s.wouldSpliceCorruptBoundaries(first, first+1, nil) {
							return false
						}
					} else if s.wouldSpliceCorruptBoundaries(first, first+1, repBlocks) {
						return false
					}
					beginMutation()
					if len(repBlocks) == 0 {
						if len(s.doc.Blocks) == 1 {
							s.doc.Blocks[first] = model.Block{ID: blk.ID, Kind: model.BlockParagraph, Dirty: true}
							s.focusedBlock = first
							s.selAnchor = Position{Block: first, Offset: 0}
						} else {
							s.spliceBlocks(first, first+1, nil)
							nextIdx := min(first, len(s.doc.Blocks)-1)
							s.focusedBlock = nextIdx
							s.selAnchor = Position{Block: nextIdx, Offset: 0}
						}
					} else {
						s.spliceBlocks(first, first+1, repBlocks)
						targetIdx, caret := s.rawHTMLPrefixCaret(string(runes[:lo]), repBlocks, first, lo, 0)
						s.focusedBlock = targetIdx
						s.selAnchor = Position{Block: targetIdx, Offset: caret}
					}
					s.selHead = s.selAnchor
					s.focusPending = true
					s.selSyncPending = true
					s.multiSelFocusPending = false
					s.markDirty()
					return true
				}
				cp := blk.Clone()
				cp.SetText(newCode)
				if s.wouldSpliceCorruptBoundaries(first, first+1, []model.Block{cp}) {
					return false
				}
				beginMutation()
				s.selAnchor = a
				s.selHead = b
				s.focusedBlock = first
				s.replaceCurrentSelectionInBlock(first, "")
				return true
			}
			origClean := ""
			if !blk.Dirty {
				origClean = blk.CleanSource
			}
			prefix := sliceSpans(blk.Spans, 0, clampInt(a.Offset, 0, rlen))
			suffix := sliceSpans(blk.Spans, clampInt(b.Offset, 0, rlen), rlen)
			updated := blk.Clone()
			updated.Spans = normalizeSpans(append(prefix, suffix...))
			updated.Dirty = true
			updated.CleanSource = ""
			if origClean != "" && !whole {
				s.preserveBlockComments(&updated, origClean)
			}
			if s.wouldSpliceCorruptBoundaries(first, first+1, []model.Block{updated}) {
				return false
			}
			beginMutation()
			s.doc.Blocks[first] = updated
			s.focusedBlock = first
			s.selAnchor = Position{Block: first, Offset: clampInt(a.Offset, 0, rlen)}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}

		// Multi-block empty replacement across [first..last].
		firstBlk := &s.doc.Blocks[first]
		lastBlk := &s.doc.Blocks[last]
		firstLen := s.blockSelectionLen(first)
		lastLen := s.blockSelectionLen(last)

		if a.Offset == 0 && b.Offset >= lastLen {
			if !(first == 0 && last == len(s.doc.Blocks)-1) && s.wouldSpliceCorruptBoundaries(first, last+1, nil) {
				return false
			}
			beginMutation()
			if first == 0 && last == len(s.doc.Blocks)-1 {
				nb := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}
				s.doc.Blocks = []model.Block{nb}
				s.focusedBlock = 0
				s.selAnchor = Position{Block: 0, Offset: 0}
				s.selHead = s.selAnchor
			} else {
				s.spliceBlocks(first, last+1, nil)
				targetIdx := min(first, len(s.doc.Blocks)-1)
				off := 0
				if first > 0 && targetIdx == first-1 {
					off = s.blockSelectionLen(targetIdx)
				}
				s.focusedBlock = targetIdx
				s.selAnchor = Position{Block: targetIdx, Offset: off}
				s.selHead = s.selAnchor
			}
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}

		if isRichKind(firstBlk.Kind) && isRichKind(lastBlk.Kind) {
			origFirstClean := ""
			if a.Offset > 0 && !firstBlk.Dirty {
				origFirstClean = firstBlk.CleanSource
			}
			origLastClean := ""
			if b.Offset < lastLen && !lastBlk.Dirty {
				origLastClean = lastBlk.CleanSource
			}
			prefix := sliceSpans(firstBlk.Spans, 0, clampInt(a.Offset, 0, firstLen))
			suffix := sliceSpans(lastBlk.Spans, clampInt(b.Offset, 0, lastLen), lastLen)
			updated := firstBlk.Clone()
			if a.Offset == 0 && b.Offset < lastLen {
				updated.Kind = lastBlk.Kind
				updated.Indent = lastBlk.Indent
				updated.Callout = lastBlk.Callout
				updated.Checked = lastBlk.Checked
				updated.QuoteDepth = lastBlk.QuoteDepth
				updated.QuoteNewGroup = lastBlk.QuoteNewGroup
				updated.QuoteSharedDepth = lastBlk.QuoteSharedDepth
				updated.QuoteTightBefore = lastBlk.QuoteTightBefore
			}
			updated.Spans = normalizeSpans(append(prefix, suffix...))
			updated.Dirty = true
			updated.CleanSource = ""
			if origFirstClean != "" || origLastClean != "" {
				s.preserveBlockComments(&updated, origFirstClean+origLastClean)
			}
			if s.wouldSpliceCorruptBoundaries(first, last+1, []model.Block{updated}) {
				return false
			}
			beginMutation()
			s.spliceBlocks(first, last+1, []model.Block{updated})
			caret := clampInt(a.Offset, 0, firstLen)
			s.focusedBlock = first
			s.selAnchor = Position{Block: first, Offset: caret}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}

		// Mixed-kind empty deletion preserving partial code/RawHTML/table/rich endpoints.
		var kept []model.Block
		caretBlockOffset := 0
		caretRuneOffset := 0
		placedCaret := false
		if a.Offset > 0 {
			switch firstBlk.Kind {
			case model.BlockCode:
				runes := []rune(firstBlk.Code)
				keep := clampInt(a.Offset, 0, len(runes))
				cp := firstBlk.Clone()
				cp.SetText(string(runes[:keep]))
				kept = append(kept, cp)
				caretBlockOffset = 0
				caretRuneOffset = keep
				placedCaret = true
			case model.BlockRawHTML:
				runes := []rune(firstBlk.Code)
				keep := clampInt(a.Offset, 0, len(runes))
				if keep >= len(runes) {
					kept = append(kept, firstBlk.Clone())
					caretBlockOffset = 0
					caretRuneOffset = keep
					placedCaret = true
				} else {
					rep := s.reparsePartialRawHTML(string(runes[:keep]))
					if len(rep) > 0 {
						kept = append(kept, rep...)
						caretBlockOffset = len(kept) - 1
						caretRuneOffset = len([]rune(rep[len(rep)-1].PlainText()))
						placedCaret = true
					}
				}
			case model.BlockTable:
				cp := firstBlk.Clone()
				if cp.Table != nil && a.Offset < firstLen {
					clearTableRangeAt(cp.Table, a.Offset, firstLen, "")
					cp.Dirty = true
					cp.CleanSource = ""
				}
				kept = append(kept, cp)
				caretBlockOffset = 0
				caretRuneOffset = clampInt(a.Offset, 0, s.blockSelectionLen(first))
				placedCaret = true
			case model.BlockImage, model.BlockDivider:
				if a.Offset >= firstLen {
					kept = append(kept, firstBlk.Clone())
				}
			default:
				origClean := ""
				if !firstBlk.Dirty {
					origClean = firstBlk.CleanSource
				}
				cp := firstBlk.Clone()
				cp.Spans = normalizeSpans(sliceSpans(firstBlk.Spans, 0, clampInt(a.Offset, 0, firstLen)))
				cp.Dirty = true
				cp.CleanSource = ""
				if origClean != "" {
					s.preserveBlockComments(&cp, origClean)
				}
				kept = append(kept, cp)
				caretBlockOffset = 0
				caretRuneOffset = clampInt(a.Offset, 0, firstLen)
				placedCaret = true
			}
		}
		if b.Offset < lastLen {
			switch lastBlk.Kind {
			case model.BlockCode:
				if b.Offset == 0 {
					if !placedCaret {
						caretBlockOffset = len(kept)
						caretRuneOffset = 0
						placedCaret = true
					}
					kept = append(kept, lastBlk.Clone())
				} else {
					runes := []rune(lastBlk.Code)
					cut := clampInt(b.Offset, 0, len(runes))
					cp := lastBlk.Clone()
					cp.SetText(string(runes[cut:]))
					if !placedCaret {
						caretBlockOffset = len(kept)
						caretRuneOffset = 0
						placedCaret = true
					}
					kept = append(kept, cp)
				}
			case model.BlockRawHTML:
				if b.Offset == 0 {
					if !placedCaret {
						caretBlockOffset = len(kept)
						caretRuneOffset = 0
						placedCaret = true
					}
					kept = append(kept, lastBlk.Clone())
				} else {
					runes := []rune(lastBlk.Code)
					cut := clampInt(b.Offset, 0, len(runes))
					rep := s.reparsePartialRawHTML(string(runes[cut:]))
					if len(rep) > 0 {
						if !placedCaret {
							caretBlockOffset = len(kept)
							caretRuneOffset = 0
							placedCaret = true
						}
						kept = append(kept, rep...)
					}
				}
			case model.BlockTable:
				cp := lastBlk.Clone()
				if cp.Table != nil && b.Offset > 0 {
					clearTableRangeAt(cp.Table, 0, b.Offset, "")
					cp.Dirty = true
					cp.CleanSource = ""
				}
				if !placedCaret {
					caretBlockOffset = len(kept)
					caretRuneOffset = 0
					placedCaret = true
				}
				kept = append(kept, cp)
			case model.BlockImage, model.BlockDivider:
				if b.Offset == 0 {
					if !placedCaret {
						caretBlockOffset = len(kept)
						caretRuneOffset = 0
						placedCaret = true
					}
					kept = append(kept, lastBlk.Clone())
				}
			default:
				origClean := ""
				if !lastBlk.Dirty {
					origClean = lastBlk.CleanSource
				}
				suffix := sliceSpans(lastBlk.Spans, clampInt(b.Offset, 0, lastLen), lastLen)
				if b.Offset == 0 && len(kept) == 0 {
					if !placedCaret {
						caretBlockOffset = 0
						caretRuneOffset = 0
						placedCaret = true
					}
					kept = append(kept, lastBlk.Clone())
				} else {
					cp := lastBlk.Clone()
					cp.Spans = normalizeSpans(suffix)
					cp.Dirty = true
					cp.CleanSource = ""
					if origClean != "" {
						s.preserveBlockComments(&cp, origClean)
					}
					if !placedCaret {
						caretBlockOffset = len(kept)
						caretRuneOffset = 0
						placedCaret = true
					}
					kept = append(kept, cp)
				}
			}
		}
		// Reject if any kept block would swallow or corrupt a following block on reload.
		if !(len(kept) == 0 && first == 0 && last == len(s.doc.Blocks)-1) && s.wouldSpliceCorruptBoundaries(first, last+1, kept) {
			return false
		}
		beginMutation()
		if len(kept) == 0 && first == 0 && last == len(s.doc.Blocks)-1 {
			kept = []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}}
		}
		s.spliceBlocks(first, last+1, kept)
		targetIdx := clampInt(first+caretBlockOffset, 0, len(s.doc.Blocks)-1)
		if !placedCaret && len(kept) == 0 {
			targetIdx = clampInt(first, 0, len(s.doc.Blocks)-1)
			caretRuneOffset = 0
		}
		caretRuneOffset = clampInt(caretRuneOffset, 0, s.blockSelectionLen(targetIdx))
		s.focusedBlock = targetIdx
		s.selAnchor = Position{Block: targetIdx, Offset: caretRuneOffset}
		s.selHead = s.selAnchor
		s.focusPending = true
		s.selSyncPending = true
		s.multiSelFocusPending = false
		s.markDirty()
		return true
	}

	// Single plain/rich paragraph without hidden HTML comments can merge inline.
	isInline := len(blocks) == 1 &&
		blocks[0].Kind == model.BlockParagraph &&
		blocks[0].Indent == 0 &&
		!strings.Contains(blocks[0].CleanSource, "<!--")
	isStructural := !isInline

	startBlk := &s.doc.Blocks[first]

	// Code / RawHTML single-block target.
	if first == last && (startBlk.Kind == model.BlockCode || startBlk.Kind == model.BlockRawHTML) {
		curLen := s.blockSelectionLen(first)
		// Non-destructive structural insert (or collapsed RawHTML boundary insert)
		// splices adjacent native blocks instead of burying Markdown inside code/HTML.
		if ((!replaceSelection || !hadNonEmpty) && isStructural) ||
			(startBlk.Kind == model.BlockRawHTML && a.Offset == b.Offset && (a.Offset == 0 || a.Offset >= curLen)) {
			insAt := first + 1
			if a.Offset == 0 && curLen > 0 {
				insAt = first
			}
			if s.wouldSpliceCorruptBoundaries(insAt, insAt, blocks) {
				return false
			}
			beginMutation()
			s.spliceBlocks(insAt, insAt, blocks)
			endIdx := insAt + len(blocks) - 1
			endOff := s.blockSelectionLen(endIdx)
			s.focusedBlock = endIdx
			s.selAnchor = Position{Block: endIdx, Offset: endOff}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
		// Whole-block structural replacement of Code / RawHTML falls through to the
		// structural splice path below; partial structural replacement inside code/HTML is rejected.
		if isStructural {
			if replaceSelection && hadNonEmpty && a.Offset == 0 && b.Offset >= curLen {
				if strings.TrimRight(s.serializeBlocks([]model.Block{startBlk.Clone()}), "\r\n") ==
					strings.TrimRight(s.serializeBlocks(blocks), "\r\n") {
					return false
				}
			} else {
				return false
			}
		} else {
			incomingRefs = nil // An edit inside a literal block inserts the original source.
			runes := []rune(startBlk.Code)
			lo := clampInt(a.Offset, 0, len(runes))
			hi := clampInt(b.Offset, lo, len(runes))
			if replaceSelection && hadNonEmpty && string(runes[lo:hi]) == clean {
				return false
			}
			newCode := string(runes[:lo]) + clean + string(runes[hi:])
			if startBlk.Kind == model.BlockRawHTML {
				repBlocks := s.reparsePartialRawHTML(newCode)
				if len(repBlocks) == 0 {
					return false
				}
				if s.wouldSpliceCorruptBoundaries(first, first+1, repBlocks) {
					return false
				}
				beginMutation()
				s.spliceBlocks(first, first+1, repBlocks)
				endIdx, caret := s.rawHTMLPrefixCaret(string(runes[:lo])+clean, repBlocks, first, lo, utf8.RuneCountInString(clean))
				s.focusedBlock = endIdx
				s.selAnchor = Position{Block: endIdx, Offset: caret}
				s.selHead = s.selAnchor
				s.focusPending = true
				s.selSyncPending = true
				s.multiSelFocusPending = false
				s.markDirty()
				return true
			}
			cp := startBlk.Clone()
			cp.SetText(newCode)
			if s.wouldSpliceCorruptBoundaries(first, first+1, []model.Block{cp}) {
				return false
			}
			beginMutation()
			s.selAnchor = a
			s.selHead = b
			s.focusedBlock = first
			s.replaceCurrentSelectionInBlock(first, clean)
			return true
		}
	}

	// Table single-block target.
	if first == last && startBlk.Kind == model.BlockTable && startBlk.Table != nil {
		rlen := s.blockSelectionLen(first)
		if (!replaceSelection || !hadNonEmpty) && isStructural {
			if s.wouldSpliceCorruptBoundaries(first+1, first+1, blocks) {
				return false
			}
			// Splice structural blocks cleanly right after the table without altering cells.
			beginMutation()
			s.spliceBlocks(first+1, first+1, blocks)
			endIdx := first + len(blocks)
			endOff := s.blockSelectionLen(endIdx)
			s.focusedBlock = endIdx
			s.selAnchor = Position{Block: endIdx, Offset: endOff}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
		_, _, _, _, singleCell := tableCellAtRuneRange(startBlk.Table, a.Offset, b.Offset)
		replaceWholeTable := replaceSelection && hadNonEmpty && a.Offset == 0 && b.Offset >= rlen && rlen > 0 && !s.isSingleCellTableActive(startBlk) && (isStructural || !singleCell)
		if !replaceWholeTable {
			// Never bury structural Markdown inside an individual table cell.
			if isStructural {
				return false
			}
			trimmedCell := strings.TrimSuffix(clean, "\n")
			if incomingRefs == nil && strings.ContainsAny(trimmedCell, "\t\n") {
				if !replaceSelection || !hadNonEmpty {
					// Multi-cell/multi-line insert in insert-only mode would overwrite adjacent cells.
					return false
				}
				r1, c1, relLo1, _, ok1 := tableCellAtRuneRange(startBlk.Table, a.Offset, a.Offset)
				r2, c2, _, relHi2, ok2 := tableCellAtRuneRange(startBlk.Table, b.Offset, b.Offset)
				if !ok1 || !ok2 {
					return false
				}
				endCellLen := utf8.RuneCountInString(startBlk.Table.Rows[r2][c2].PlainText())
				pRows, pCols := tableGridDims(clean)
				// Only allow multi-cell replacement when every overwritten cell is fully
				// inside the active selection (never clobber unselected cell text or neighbors).
				if relLo1 != 0 || relHi2 < endCellLen || r1+pRows-1 > r2 || c1+pCols-1 > c2 {
					return false
				}
				if _, _, fits := tablePasteSize(startBlk.Table, r1+pRows, c1+pCols); !fits {
					return false
				}
				rawRows := strings.Split(clean, "\n")
				if len(rawRows) > 1 && rawRows[len(rawRows)-1] == "" {
					rawRows = rawRows[:len(rawRows)-1]
				}
				simTbl := startBlk.Table.Clone()
				clearTableRangeAt(simTbl, a.Offset, b.Offset, "")
				for dr, rLine := range rawRows {
					cols := strings.Split(rLine, "\t")
					for dc, cellText := range cols {
						if r1+dr < len(simTbl.Rows) && c1+dc < len(simTbl.Rows[r1+dr]) {
							if cellText == "" {
								simTbl.Rows[r1+dr][c1+dc].Spans = nil
							} else {
								simTbl.Rows[r1+dr][c1+dc].Spans = normalizeSpans(s.parseInlineSpans(cellText))
							}
						}
					}
				}
				if tablesCellsIdentical(startBlk.Table, simTbl) {
					return false
				}
				beginMutation()
				for r := range startBlk.Table.Rows {
					for c := range startBlk.Table.Rows[r] {
						startBlk.Table.Rows[r][c].Spans = simTbl.Rows[r][c].Spans
					}
				}
				startBlk.Dirty = true
				startBlk.CleanSource = ""
				endRow := r1 + len(rawRows) - 1
				lastCols := strings.Split(rawRows[len(rawRows)-1], "\t")
				endCol := c1 + len(lastCols) - 1
				s.focusedBlock = first
				s.tableActiveBlock = startBlk.ID
				s.tableActiveRow = endRow
				s.tableActiveCol = endCol
				endOff := tableCellStartOffset(startBlk.Table, endRow, endCol) +
					utf8.RuneCountInString(startBlk.Table.Rows[endRow][endCol].PlainText())
				s.selAnchor = Position{Block: first, Offset: endOff}
				s.selHead = s.selAnchor
				s.focusPending = true
				s.selSyncPending = true
				s.multiSelFocusPending = false
				s.markDirty()
				return true
			}
			// Single-line text inside table cell(s): update exact target cell at (a.Offset, b.Offset).
			row, col, relLo, relHi, ok := tableCellAtRuneRange(startBlk.Table, a.Offset, b.Offset)
			if !ok {
				if !replaceSelection {
					return false
				}
				r1, c1, relOff1, ok1 := firstTableCellInRange(startBlk.Table, a.Offset, b.Offset)
				simTbl := startBlk.Table.Clone()
				clearTableRangeAt(simTbl, a.Offset, b.Offset, "")
				insPlainLen := utf8.RuneCountInString(blocks[0].PlainText())
				if !ok1 {
					r1, c1, relOff1, _, ok1 = tableCellAtRuneRange(simTbl, a.Offset, a.Offset)
				}
				if ok1 && len(blocks[0].Spans) > 0 && r1 < len(simTbl.Rows) && c1 < len(simTbl.Rows[r1]) {
					c := &simTbl.Rows[r1][c1]
					clen := utf8.RuneCountInString(c.PlainText())
					insAt := clampInt(relOff1, 0, clen)
					var m []model.Span
					m = append(m, sliceSpans(c.Spans, 0, insAt)...)
					m = append(m, blocks[0].Spans...)
					m = append(m, sliceSpans(c.Spans, insAt, clen)...)
					c.Spans = normalizeSpans(m)
					relOff1 = insAt
				}
				if hadNonEmpty && tablesCellsIdentical(startBlk.Table, simTbl) {
					return false
				}
				beginMutation()
				for r := range startBlk.Table.Rows {
					for c := range startBlk.Table.Rows[r] {
						startBlk.Table.Rows[r][c].Spans = simTbl.Rows[r][c].Spans
					}
				}
				startBlk.Dirty = true
				startBlk.CleanSource = ""
				caret := a.Offset + insPlainLen
				s.focusedBlock = first
				if ok1 && r1 < len(startBlk.Table.Rows) && c1 < len(startBlk.Table.Rows[r1]) {
					s.tableActiveBlock = startBlk.ID
					s.tableActiveRow = r1
					s.tableActiveCol = c1
					caret = tableCellStartOffset(startBlk.Table, r1, c1) + relOff1 + insPlainLen
				} else if r2, c2, _, _, ok2 := tableCellAtRuneRange(startBlk.Table, caret, caret); ok2 {
					s.tableActiveBlock = startBlk.ID
					s.tableActiveRow = r2
					s.tableActiveCol = c2
				}
				s.selAnchor = Position{Block: first, Offset: caret}
				s.selHead = s.selAnchor
				s.focusPending = true
				s.selSyncPending = true
				s.multiSelFocusPending = false
				s.markDirty()
				return true
			}
			cell := &startBlk.Table.Rows[row][col]
			cellLen := utf8.RuneCountInString(cell.PlainText())
			var merged []model.Span
			merged = append(merged, sliceSpans(cell.Spans, 0, relLo)...)
			merged = append(merged, blocks[0].Spans...)
			merged = append(merged, sliceSpans(cell.Spans, relHi, cellLen)...)
			normMerged := normalizeSpans(merged)
			if replaceSelection && hadNonEmpty && slices.Equal(cell.Spans, normMerged) {
				return false
			}
			beginMutation()
			cell.Spans = normMerged
			startBlk.Dirty = true
			startBlk.CleanSource = ""
			caret := a.Offset + utf8.RuneCountInString(blocks[0].PlainText())
			s.focusedBlock = first
			s.tableActiveBlock = startBlk.ID
			s.tableActiveRow = row
			s.tableActiveCol = col
			s.selAnchor = Position{Block: first, Offset: caret}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
	}

	// Trim unselected cross-block endpoints so selecting up to offset 0 of a table/code/image/divider
	// (or from the very end of a leading block) never deletes the untouched endpoint block.
	if first < last {
		firstLen := s.blockSelectionLen(first)
		if firstLen > 0 && a.Offset >= firstLen {
			first++
			a = Position{Block: first, Offset: 0}
		}
		if first < last && b.Offset == 0 {
			last--
			b = Position{Block: last, Offset: s.blockSelectionLen(last)}
		}
	}

	// Inline merge across rich-text blocks (preserving hidden HTML comments from clean sources).
	if isInline {
		allRich := true
		for i := first; i <= last; i++ {
			if !isRichKind(s.doc.Blocks[i].Kind) {
				allRich = false
				break
			}
		}
		if allRich {
			origFirstClean := ""
			if !s.doc.Blocks[first].Dirty && (a.Offset > 0 || (first == last && b.Offset < s.blockSelectionLen(last))) {
				origFirstClean = s.doc.Blocks[first].CleanSource
			}
			origLastClean := ""
			lastRunes := s.blockSelectionLen(last)
			if last != first && !s.doc.Blocks[last].Dirty && b.Offset < lastRunes {
				origLastClean = s.doc.Blocks[last].CleanSource
			}
			prefix := sliceSpans(s.doc.Blocks[first].Spans, 0, a.Offset)
			suffix := sliceSpans(s.doc.Blocks[last].Spans, b.Offset, lastRunes)
			var merged []model.Span
			merged = append(merged, prefix...)
			merged = append(merged, blocks[0].Spans...)
			merged = append(merged, suffix...)
			normMerged := normalizeSpans(merged)
			wholeDropsComment := a.Offset == 0 && b.Offset >= lastRunes && !s.doc.Blocks[first].Dirty && strings.Contains(s.doc.Blocks[first].CleanSource, "<!--")
			if first == last && replaceSelection && hadNonEmpty && !wholeDropsComment && slices.Equal(s.doc.Blocks[first].Spans, normMerged) {
				return false
			}
			updated := s.doc.Blocks[first].Clone()
			updated.Spans = normMerged
			updated.Dirty = true
			updated.CleanSource = ""
			if origFirstClean != "" || origLastClean != "" {
				s.preserveBlockComments(&updated, origFirstClean+origLastClean)
			}
			if s.wouldSpliceCorruptBoundaries(first, last+1, []model.Block{updated}) {
				return false
			}
			beginMutation()
			s.spliceBlocks(first, last+1, []model.Block{updated})
			caret := a.Offset + utf8.RuneCountInString(blocks[0].PlainText())
			s.focusedBlock = first
			s.selAnchor = Position{Block: first, Offset: caret}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
	}

	// Caret collapsed at end or start of a non-empty block: splice adjacent without
	// dirtying or stripping CleanSource from the untouched neighboring block.
	if first == last && a.Offset == b.Offset {
		curBlk := &s.doc.Blocks[first]
		if curBlk.Kind == model.BlockDivider || curBlk.Kind == model.BlockImage {
			if s.wouldSpliceCorruptBoundaries(first+1, first+1, blocks) {
				return false
			}
			beginMutation()
			s.spliceBlocks(first+1, first+1, blocks)
			endIdx := first + len(blocks)
			endOff := s.blockSelectionLen(endIdx)
			s.focusedBlock = endIdx
			s.selAnchor = Position{Block: endIdx, Offset: endOff}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
		curLen := s.blockSelectionLen(first)
		if curLen > 0 && a.Offset >= curLen {
			insAt := first + 1
			var foldedHeadID model.BlockID
			if curBlk.Kind.IsHeading() && s.folded[curBlk.ID] {
				foldedHeadID = curBlk.ID
				insAt = s.foldSectionEnd(first)
			}
			if s.wouldSpliceCorruptBoundaries(insAt, insAt, blocks) {
				return false
			}
			beginMutation()
			s.spliceBlocks(insAt, insAt, blocks)
			if foldedHeadID != 0 {
				for _, blk := range blocks {
					s.noteFoldTail(foldedHeadID, blk.ID)
					s.showHiddenTail(blk.ID)
				}
			}
			endIdx := insAt + len(blocks) - 1
			if foldedHeadID != 0 {
				if idx := s.blockIndexByID(blocks[len(blocks)-1].ID); idx >= 0 {
					endIdx = idx
				}
			}
			endOff := s.blockSelectionLen(endIdx)
			s.focusedBlock = endIdx
			s.selAnchor = Position{Block: endIdx, Offset: endOff}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
		if curLen > 0 && a.Offset == 0 {
			if s.wouldSpliceCorruptBoundaries(first, first, blocks) {
				return false
			}
			beginMutation()
			s.spliceBlocks(first, first, blocks)
			endIdx := first + len(blocks) - 1
			endOff := s.blockSelectionLen(endIdx)
			s.focusedBlock = endIdx
			s.selAnchor = Position{Block: endIdx, Offset: endOff}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.multiSelFocusPending = false
			s.markDirty()
			return true
		}
	}

	// Structural replacement / mid-block split (preserves CleanSource on inserted blocks,
	// preserves partial Code/RawHTML/Table endpoints, and preserves inline HTML comments
	// on untouched rich-text prefix/suffix fragments).
	var inserted []model.Block
	if a.Offset > 0 && first < len(s.doc.Blocks) {
		firstBlk := &s.doc.Blocks[first]
		firstLen := s.blockSelectionLen(first)
		switch firstBlk.Kind {
		case model.BlockCode:
			runes := []rune(firstBlk.Code)
			keep := clampInt(a.Offset, 0, len(runes))
			if keep > 0 {
				cp := firstBlk.Clone()
				cp.SetText(string(runes[:keep]))
				if s.blockSwallowsFollowingBlocks(&cp) {
					return false
				}
				inserted = append(inserted, cp)
			}
		case model.BlockRawHTML:
			runes := []rune(firstBlk.Code)
			keep := clampInt(a.Offset, 0, len(runes))
			if keep > 0 {
				if keep >= len(runes) {
					cp := firstBlk.Clone()
					if s.blockSwallowsFollowingBlocks(&cp) {
						return false
					}
					inserted = append(inserted, cp)
				} else {
					rep := s.reparsePartialRawHTML(string(runes[:keep]))
					for i := range rep {
						if s.blockSwallowsFollowingBlocks(&rep[i]) {
							return false
						}
					}
					inserted = append(inserted, rep...)
				}
			}
		case model.BlockTable:
			cp := firstBlk.Clone()
			if cp.Table != nil && a.Offset < firstLen {
				clearTableRangeAt(cp.Table, a.Offset, firstLen, "")
				cp.Dirty = true
				cp.CleanSource = ""
			}
			inserted = append(inserted, cp)
		case model.BlockImage, model.BlockDivider:
			if a.Offset >= firstLen {
				inserted = append(inserted, firstBlk.Clone())
			}
		default:
			origClean := ""
			if !firstBlk.Dirty {
				origClean = firstBlk.CleanSource
			}
			prefix := sliceSpans(firstBlk.Spans, 0, clampInt(a.Offset, 0, firstLen))
			if len(prefix) > 0 {
				pb := firstBlk.Clone()
				pb.Spans = normalizeSpans(prefix)
				pb.Dirty = true
				pb.CleanSource = ""
				if origClean != "" && (first != last || b.Offset >= s.blockSelectionLen(last)) {
					s.preserveBlockComments(&pb, origClean)
				}
				inserted = append(inserted, pb)
			}
		}
	}
	lastInsertedRel := len(inserted) + len(blocks) - 1
	inserted = append(inserted, blocks...)
	if last < len(s.doc.Blocks) {
		lastBlk := &s.doc.Blocks[last]
		lastRunes := s.blockSelectionLen(last)
		if b.Offset < lastRunes {
			switch lastBlk.Kind {
			case model.BlockCode:
				if b.Offset == 0 {
					inserted = append(inserted, lastBlk.Clone())
				} else {
					runes := []rune(lastBlk.Code)
					cut := clampInt(b.Offset, 0, len(runes))
					if cut < len(runes) {
						cp := lastBlk.Clone()
						cp.SetText(string(runes[cut:]))
						inserted = append(inserted, cp)
					}
				}
			case model.BlockRawHTML:
				if b.Offset == 0 {
					inserted = append(inserted, lastBlk.Clone())
				} else {
					runes := []rune(lastBlk.Code)
					cut := clampInt(b.Offset, 0, len(runes))
					if cut < len(runes) {
						rep := s.reparsePartialRawHTML(string(runes[cut:]))
						inserted = append(inserted, rep...)
					}
				}
			case model.BlockTable:
				cp := lastBlk.Clone()
				if cp.Table != nil && b.Offset > 0 {
					clearTableRangeAt(cp.Table, 0, b.Offset, "")
					cp.Dirty = true
					cp.CleanSource = ""
				}
				inserted = append(inserted, cp)
			case model.BlockImage, model.BlockDivider:
				if b.Offset == 0 {
					inserted = append(inserted, lastBlk.Clone())
				}
			default:
				origClean := ""
				if !lastBlk.Dirty {
					origClean = lastBlk.CleanSource
				}
				suffix := sliceSpans(lastBlk.Spans, clampInt(b.Offset, 0, lastRunes), lastRunes)
				if len(suffix) > 0 {
					var sb model.Block
					if first != last {
						sb = lastBlk.Clone()
						sb.ID = model.NewBlockID()
						sb.Spans = normalizeSpans(suffix)
						sb.Dirty = true
						sb.CleanSource = ""
					} else {
						sb = model.Block{
							ID:         model.NewBlockID(),
							Kind:       model.BlockParagraph,
							QuoteDepth: lastBlk.QuoteDepth,
							Spans:      normalizeSpans(suffix),
							Dirty:      true,
						}
					}
					if origClean != "" {
						s.preserveBlockComments(&sb, origClean)
					}
					inserted = append(inserted, sb)
				}
			}
		}
	}
	// Reject if any newly inserted or retained block would swallow or corrupt a following block on reload
	// (e.g. an unclosed code fence, unclosed HTML tag/comment, or frontmatter formation at doc start).
	if s.wouldSpliceCorruptBoundaries(first, last+1, inserted) {
		return false
	}
	if first == last && replaceSelection && hadNonEmpty && len(inserted) == 1 &&
		a.Offset == 0 && b.Offset >= s.blockSelectionLen(first) &&
		s.blocksStructurallyEqual(&s.doc.Blocks[first], &inserted[0]) {
		return false
	}
	beginMutation()
	s.spliceBlocks(first, last+1, inserted)
	endIdx := clampInt(first+lastInsertedRel, 0, len(s.doc.Blocks)-1)
	endOff := s.blockSelectionLen(endIdx)
	s.focusedBlock = endIdx
	s.selAnchor = Position{Block: endIdx, Offset: endOff}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.multiSelFocusPending = false
	s.markDirty()
	return true
}

func acceptsParagraphPaste(kind model.BlockKind) bool {
	return kind == model.BlockQuote || kind == model.BlockCallout || kind.IsList()
}

// PastePlainText inserts unformatted literal text (Cmd/Ctrl+Shift+V) without parsing Markdown, HTML, or URLs.
func (s *Session) PastePlainText(raw string) {
	if s.readOnly || s.doc == nil || len(s.doc.Blocks) == 0 || raw == "" {
		return
	}
	if s.pasteLargeSource(raw) {
		return
	}
	s.clearAutoConvertState()
	clean := strings.TrimPrefix(raw, "\uFEFF")
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, "\r\n", "\n"), "\r", "\n")
	if clean == "" {
		return
	}
	if (s.hasMultiCellTableSelection() || (s.hasWholeAtomicSelection() && s.isTablePasteTarget())) && strings.ContainsAny(clean, "\t\n") {
		s.pasteIntoTableBlock(s.selAnchor.Block, clean, true, false)
		return
	}
	if s.hasMultiCellTableSelection() || (s.hasWholeAtomicSelection() && s.isTablePasteTarget()) {
		s.ReplaceSelectionWithText(clean)
		return
	}
	if s.hasMultiBlockSelection() || s.hasWholeAtomicSelection() {
		s.ReplaceSelectionWithText(clean)
		return
	}
	idx := s.focusedBlock
	if idx < 0 || idx >= len(s.doc.Blocks) {
		idx = 0
	}
	b := &s.doc.Blocks[idx]
	if b.Kind == model.BlockTable && b.Table != nil {
		s.pasteIntoTableBlock(idx, clean, true, false)
		return
	}
	s.firstLineDeleteArmed = false

	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		s.pushUndo()
		s.replaceCurrentSelectionInBlock(idx, clean)
		return
	}
	if acceptsParagraphPaste(b.Kind) || (!strings.Contains(clean, "\n") && b.Kind != model.BlockDivider && b.Kind != model.BlockImage) {
		s.pushInlinePasteUndo(idx)
		s.replaceSelectionWithSpansInBlock(idx, []model.Span{{Text: clean}})
		return
	}

	s.pushUndo()
	var plainBlocks []model.Block
	for _, line := range strings.Split(clean, "\n") {
		plainBlocks = append(plainBlocks, model.Block{
			ID:    model.NewBlockID(),
			Kind:  model.BlockParagraph,
			Spans: []model.Span{{Text: line}},
			Dirty: true,
		})
	}
	s.splicePastedBlocksAtSelection(idx, plainBlocks)
}

func (s *Session) splicePastedBlocksAtSelection(idx int, pasted []model.Block) {
	b := &s.doc.Blocks[idx]
	if b.Kind == model.BlockDivider || b.Kind == model.BlockImage {
		s.spliceBlocks(idx+1, idx+1, pasted)
		s.focusedBlock = idx + len(pasted)
		endLen := len([]rune(s.doc.Blocks[s.focusedBlock].PlainText()))
		s.selAnchor = Position{Block: s.focusedBlock, Offset: endLen}
		s.selHead = s.selAnchor
		s.focusPending = true
		s.selSyncPending = true
		s.markDirty()
		return
	}

	a, endPos := s.orderedSelection()
	curText := []rune(b.PlainText())
	lo, hi := len(curText), len(curText)
	if a.Block == idx && endPos.Block == idx {
		lo = clampInt(a.Offset, 0, len(curText))
		hi = clampInt(endPos.Offset, lo, len(curText))
	}
	// Never split a single inline-image span across prefix and suffix blocks.
	{
		pos := 0
		for _, sp := range b.Spans {
			n := utf8.RuneCountInString(sp.Text)
			s0, s1 := pos, pos+n
			pos = s1
			if sp.ImageSrc != "" && lo > s0 && hi < s1 {
				if lo == hi {
					lo, hi = s1, s1
				} else {
					b.Spans, _ = replaceSpanRange(b.Spans, lo, hi, nil)
					curText = []rune(b.PlainText())
					lo = s1 - (hi - lo)
					hi = lo
				}
				break
			}
		}
	}

	inheritContainer := func(blocks []model.Block) []model.Block {
		if b.Indent == 0 && b.QuoteDepth == 0 {
			return blocks
		}
		out := make([]model.Block, len(blocks))
		copy(out, blocks)
		for i := range out {
			out[i].Indent += b.Indent
			out[i].QuoteDepth += b.QuoteDepth
		}
		return out
	}

	var inserted []model.Block
	focusRel := 0
	caretOff := 0

	switch {
	// 1. Empty block or entire block's text is selected.
	case len(curText) == 0 || (lo == 0 && hi == len(curText)):
		if b.Kind != model.BlockParagraph && pasted[0].Kind == model.BlockParagraph {
			first := b.Clone()
			first.Spans = normalizeSpans(pasted[0].Spans)
			first.Dirty = true
			first.CleanSource = ""
			inserted = append(inserted, first)
			if len(pasted) > 1 {
				inserted = append(inserted, inheritContainer(pasted[1:])...)
			}
		} else {
			inserted = inheritContainer(pasted)
		}
		focusRel = len(inserted) - 1
		caretOff = len([]rune(inserted[focusRel].PlainText()))

	// 2. Caret at column 0 of a non-Paragraph block (Heading / List / Quote / Callout): keep original block intact below.
	case lo == 0 && hi == 0 && b.Kind != model.BlockParagraph:
		inserted = append(inserted, inheritContainer(pasted)...)
		focusRel = len(inserted) - 1
		caretOff = len([]rune(inserted[focusRel].PlainText()))
		orig := b.Clone()
		orig.ID = model.NewBlockID()
		orig.Dirty = true
		orig.CleanSource = ""
		inserted = append(inserted, orig)

	// 3. Inline merge when first pasted block is a plain/rich Paragraph (Notion / Feishu rule).
	case pasted[0].Kind == model.BlockParagraph:
		prefix := sliceSpans(b.Spans, 0, lo)
		suffix := sliceSpans(b.Spans, hi, len(curText))
		first := b.Clone()
		first.Spans = normalizeSpans(append(append([]model.Span(nil), prefix...), pasted[0].Spans...))
		first.Dirty = true
		first.CleanSource = ""
		inserted = append(inserted, first)
		if len(pasted) > 1 {
			inserted = append(inserted, pasted[1:]...)
		}
		focusRel = len(inserted) - 1
		caretOff = len([]rune(inserted[focusRel].PlainText()))
		if len(suffix) > 0 {
			last := &inserted[focusRel]
			if blockAcceptsInlineSuffix(last.Kind) {
				last.Spans = normalizeSpans(append(append([]model.Span(nil), last.Spans...), suffix...))
			} else {
				inserted = append(inserted, model.Block{
					ID:     model.NewBlockID(),
					Kind:   model.BlockParagraph,
					Indent: b.Indent,
					Spans:  normalizeSpans(suffix),
					Dirty:  true,
				})
			}
		}

	// 4. First pasted block is structural (List / Heading / Code / Table / Quote / Divider): start on new block.
	default:
		prefix := sliceSpans(b.Spans, 0, lo)
		suffix := sliceSpans(b.Spans, hi, len(curText))
		if len(prefix) > 0 {
			pb := b.Clone()
			pb.Spans = normalizeSpans(prefix)
			pb.Dirty = true
			pb.CleanSource = ""
			inserted = append(inserted, pb)
		}
		inserted = append(inserted, pasted...)
		focusRel = len(inserted) - 1
		caretOff = len([]rune(inserted[focusRel].PlainText()))
		if len(suffix) > 0 {
			tailKind := model.BlockParagraph
			if len(prefix) == 0 {
				tailKind = b.Kind
			}
			tail := b.Clone()
			tail.ID = model.NewBlockID()
			tail.Kind = tailKind
			tail.Spans = normalizeSpans(suffix)
			tail.Dirty = true
			tail.CleanSource = ""
			inserted = append(inserted, tail)
		}
	}

	s.spliceBlocks(idx, idx+1, inserted)
	s.focusedBlock = clampInt(idx+focusRel, 0, len(s.doc.Blocks)-1)
	maxOff := len([]rune(s.doc.Blocks[s.focusedBlock].PlainText()))
	caretOff = clampInt(caretOff, 0, maxOff)
	s.selAnchor = Position{Block: s.focusedBlock, Offset: caretOff}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
}

func blockAcceptsInlineSuffix(k model.BlockKind) bool {
	return k == model.BlockParagraph || k.IsHeading() || k.IsList() || k == model.BlockQuote || k == model.BlockCallout
}

func (s *Session) isCaretAtLineStartInBlock(idx int) bool {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	a, _ := s.orderedSelection()
	if a.Block != idx || a.Offset <= 0 {
		return true
	}
	rs := []rune(s.doc.Blocks[idx].PlainText())
	if a.Offset > len(rs) {
		return false
	}
	return rs[a.Offset-1] == '\n'
}

func dedentCodeSnippet(code string) string {
	lines := strings.Split(code, "\n")
	minCols := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := 0
		for i := 0; i < len(line); i++ {
			if line[i] == ' ' {
				cols++
			} else if line[i] == '\t' {
				cols += 4
			} else {
				break
			}
		}
		if minCols < 0 || cols < minCols {
			minCols = cols
		}
	}
	if minCols <= 0 {
		return code
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			out[i] = ""
			continue
		}
		rem := minCols
		pos := 0
		for pos < len(line) && rem > 0 {
			if line[pos] == ' ' {
				rem--
				pos++
			} else if line[pos] == '\t' {
				if rem >= 4 {
					rem -= 4
					pos++
				} else {
					out[i] = strings.Repeat(" ", 4-rem) + line[pos+1:]
					pos = -1
					break
				}
			} else {
				break
			}
		}
		if pos >= 0 {
			out[i] = line[pos:]
		}
	}
	return strings.Join(out, "\n")
}

func parseSingleClipboardURL(raw string) (string, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if media.WebLink(s) == "" {
		return "", false
	}
	lower := strings.ToLower(s)
	schemeLen := 0
	switch {
	case strings.HasPrefix(lower, "https://"):
		schemeLen = 8
	case strings.HasPrefix(lower, "http://"):
		schemeLen = 7
	case strings.HasPrefix(lower, "mailto:"):
		addr := s[7:]
		at := strings.IndexByte(addr, '@')
		if at > 0 && at+1 < len(addr) && strings.ContainsRune(addr[at+1:], '.') && !strings.ContainsRune(addr, '/') {
			return "mailto:" + addr, true
		}
		return "", false
	default:
		return "", false
	}
	rest := s[schemeLen:]
	host := rest
	if cut := strings.IndexAny(rest, "/?#"); cut >= 0 {
		host = rest[:cut]
	}
	if host == "" || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return "", false
	}
	hasAlphaNum := false
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			hasAlphaNum = true
			break
		}
	}
	if !hasAlphaNum || (!strings.ContainsRune(host, '.') && !strings.ContainsRune(host, ':') && !strings.EqualFold(host, "localhost")) {
		return "", false
	}
	return lower[:schemeLen] + s[schemeLen:], true
}

func (s *Session) tryPasteURLOverSelection(raw string) bool {
	if s.doc == nil || !s.isMarkdownNote() || !s.hasNonEmptySelection() || s.hasWholeAtomicSelection() {
		return false
	}
	urlStr, ok := parseSingleClipboardURL(raw)
	if !ok {
		return false
	}
	a, b := s.orderedSelection()
	var selectedText strings.Builder
	canLink := false
	for idx := a.Block; idx <= b.Block && idx < len(s.doc.Blocks); idx++ {
		blk := &s.doc.Blocks[idx]
		lo, hi := s.selectionSpanRange(idx, a, b)
		if lo >= hi {
			continue
		}
		if blk.Kind == model.BlockTable {
			cellSpans, cLo, cHi, cellOK := singleCellSpansInSelection(blk, a, b, lo, hi)
			if !cellOK {
				return false
			}
			rs := []rune(model.PlainTextOfSpans(*cellSpans))
			cLo = clampInt(cLo, 0, len(rs))
			cHi = clampInt(cHi, cLo, len(rs))
			if cHi > cLo {
				selectedText.WriteString(string(rs[cLo:cHi]))
				canLink = true
			}
			continue
		}
		if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML || blk.Kind == model.BlockDivider || blk.Kind == model.BlockImage {
			return false
		}
		rs := []rune(blk.PlainText())
		lo = clampInt(lo, 0, len(rs))
		hi = clampInt(hi, lo, len(rs))
		if hi > lo {
			selectedText.WriteString(string(rs[lo:hi]))
			canLink = true
		}
	}
	if !canLink {
		return false
	}
	selTrim := strings.TrimSpace(selectedText.String())
	if selTrim == "" {
		return false
	}
	// If the selected text itself is already a standalone URL, replace it rather than creating [oldURL](newURL).
	if _, selIsURL := parseSingleClipboardURL(selTrim); selIsURL {
		return false
	}
	if !s.ApplyLinkOnSelection(urlStr) {
		return false
	}
	s.focusPending = true
	s.selSyncPending = true
	return true
}

func looksLikeMarkdownBlock(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	// ATX headings # through ######.
	if t[0] == '#' {
		hashes := 0
		for hashes < len(t) && t[hashes] == '#' {
			hashes++
		}
		if hashes >= 1 && hashes <= 6 && (hashes == len(t) || t[hashes] == ' ' || t[hashes] == '\t') {
			return true
		}
	}
	lowerT := strings.ToLower(t)
	if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, "+ ") ||
		strings.HasPrefix(t, "> ") || t == ">" ||
		strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") || strings.HasPrefix(t, "$$") ||
		t == "---" || t == "***" || t == "___" || strings.HasPrefix(t, "|") ||
		(strings.HasPrefix(t, "![") && strings.Contains(t, "](") && strings.HasSuffix(t, ")")) ||
		(strings.HasPrefix(lowerT, "<img ") && strings.HasSuffix(t, ">")) ||
		((strings.HasPrefix(lowerT, "<p ") && strings.HasSuffix(lowerT, "</p>")) && strings.Contains(lowerT, "<img ")) ||
		((strings.HasPrefix(lowerT, "<div ") && strings.HasSuffix(lowerT, "</div>")) && strings.Contains(lowerT, "<img ")) {
		return true
	}
	// Ordered list marker `1. ` or `1) `.
	digits := 0
	for digits < len(t) && digits < 9 && t[digits] >= '0' && t[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits+1 < len(t) && (t[digits] == '.' || t[digits] == ')') && (t[digits+1] == ' ' || t[digits+1] == '\t') {
		return true
	}
	return false
}

func looksLikeInlineMarkdown(line string) bool {
	lower := strings.ToLower(line)
	return strings.ContainsAny(line, "*_`~[$^") ||
		strings.Contains(line, "==") ||
		strings.Contains(lower, "<span") || strings.Contains(lower, "<u>") || strings.Contains(lower, "<a ") ||
		strings.Contains(lower, "<sup>") || strings.Contains(lower, "<sub>") || strings.Contains(lower, "<mark>") ||
		strings.Contains(lower, "<code>") || strings.Contains(lower, "<code ") ||
		strings.Contains(lower, "<strong>") || strings.Contains(lower, "<em>") ||
		strings.Contains(lower, "<del>") || strings.Contains(lower, "<s>") ||
		strings.Contains(lower, "<b>") || strings.Contains(lower, "<i>") ||
		strings.Contains(lower, "<br>") || strings.Contains(lower, "<br/>") || strings.Contains(lower, "<br />") ||
		strings.Contains(lower, "<img") ||
		strings.Contains(lower, "http://") || strings.Contains(lower, "https://")
}

func (s *Session) parseInlineSpans(text string) []model.Span {
	if text == "" {
		return nil
	}
	if strings.TrimSpace(text) == "" {
		return []model.Span{{Text: text}}
	}
	if s.codec == nil {
		return []model.Span{{Text: text}}
	}
	if strings.Contains(text, "\n") {
		lines := strings.Split(text, "\n")
		var out []model.Span
		for i, ln := range lines {
			if i > 0 {
				out = append(out, model.Span{Text: "\n"})
			}
			out = append(out, s.parseInlineSpans(ln)...)
		}
		return normalizeSpans(out)
	}
	// Wrap with "x ... x" so leading/trailing spaces and block prefixes parse strictly as inline Paragraph spans.
	wrapped := "x " + text + " x"
	if doc := s.codec.Parse(wrapped); doc != nil && len(doc.Blocks) == 1 && doc.Blocks[0].Kind == model.BlockParagraph {
		spans := doc.Blocks[0].Spans
		total := len([]rune(model.PlainTextOfSpans(spans)))
		if total >= 4 {
			inner := sliceSpans(spans, 2, total-2)
			if len(inner) > 0 {
				return inner
			}
		}
	}
	if doc := s.codec.Parse(text); doc != nil && len(doc.Blocks) == 1 && doc.Blocks[0].Kind == model.BlockParagraph {
		if len(doc.Blocks[0].Spans) > 0 {
			return doc.Blocks[0].Spans
		}
	}
	return []model.Span{{Text: text}}
}

func (s *Session) replaceSelectionWithSpansInBlock(idx int, insertSpans []model.Span) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	curLen := len([]rune(b.PlainText()))
	a, endPos := s.orderedSelection()
	lo, hi := curLen, curLen
	if a.Block == idx && endPos.Block == idx {
		lo = clampInt(a.Offset, 0, curLen)
		hi = clampInt(endPos.Offset, lo, curLen)
	}
	nextSpans, nextCaret := replaceSpanRange(b.Spans, lo, hi, insertSpans)
	b.Spans = nextSpans
	b.Dirty = true
	b.CleanSource = ""
	s.selAnchor = Position{Block: idx, Offset: nextCaret}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
}

const (
	maxPastedTableCells = 100_000
	maxPastedTableCols  = 50_000
)

func (s *Session) buildTableFromTSV(tsv string) *model.TableData {
	rawRows := strings.Split(tsv, "\n")
	maxCols := 0
	var grid [][]string
	for _, rLine := range rawRows {
		if rLine == "" && len(grid) > 0 && rLine == rawRows[len(rawRows)-1] {
			continue
		}
		cols := strings.Split(rLine, "\t")
		if len(cols) > maxCols {
			maxCols = len(cols)
		}
		grid = append(grid, cols)
	}
	if len(grid) == 0 || maxCols < 2 || max(len(grid), 2) > maxPastedTableCells/maxCols {
		return nil
	}
	rows := make([][]model.TableCell, max(len(grid), 2))
	for r := range rows {
		rows[r] = make([]model.TableCell, maxCols)
		if r < len(grid) {
			for c := 0; c < len(grid[r]); c++ {
				rows[r][c] = model.TableCell{Spans: s.parseInlineSpans(grid[r][c])}
			}
		}
	}
	aligns := make([]model.ColAlign, maxCols)
	return &model.TableData{Aligns: aligns, Rows: rows}
}

func (s *Session) syncTableActiveBounds(idx int) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Table == nil || len(b.Table.Rows) == 0 {
		return
	}
	rows := len(b.Table.Rows)
	cols := max(tableMaxCols(b.Table), 1)
	if s.tableActiveBlock == b.ID {
		s.tableActiveRow = clampInt(s.tableActiveRow, 0, rows-1)
		s.tableActiveCol = clampInt(s.tableActiveCol, 0, cols-1)
	}
	if s.focusedBlock == idx && s.selAnchor.Block == idx && s.selHead.Block == idx {
		maxOff := s.blockSelectionLen(idx)
		s.selAnchor.Offset = clampInt(s.selAnchor.Offset, 0, maxOff)
		s.selHead.Offset = clampInt(s.selHead.Offset, 0, maxOff)
		s.selSyncPending = true
	}
}

func tablePasteSize(tbl *model.TableData, rows, cols int) (int, int, bool) {
	rows = max(len(tbl.Rows), rows)
	cols = max(tableMaxCols(tbl), cols, 1)
	return rows, cols, cols <= maxPastedTableCols && rows <= maxPastedTableCells/cols
}

func (s *Session) pasteIntoTableBlock(idx int, norm string, plain, keepTrailingEmptyRow bool) {
	b := &s.doc.Blocks[idx]
	tbl := b.Table
	if tbl == nil || len(tbl.Rows) == 0 {
		return
	}
	if !strings.ContainsAny(norm, "\t\n") {
		s.pushUndo()
		s.firstLineDeleteArmed = false
		if plain {
			s.spliceSpansIntoActiveTableCell(idx, []model.Span{{Text: norm}})
		} else {
			s.spliceSpansIntoActiveTableCell(idx, s.parseInlineSpans(norm))
		}
		return
	}
	startR := clampInt(s.tableActiveRow, 0, len(tbl.Rows)-1)
	startC := clampInt(s.tableActiveCol, 0, max(len(tbl.Rows[0])-1, 0))
	replace := s.hasMultiCellTableSelection() || s.hasWholeAtomicSelection()
	a, end := s.orderedSelection()
	if replace {
		var ok bool
		startR, startC, _, _, ok = tableCellAtRuneRange(tbl, a.Offset, a.Offset)
		if !ok {
			return
		}
	}
	trimmedNorm := strings.TrimLeft(norm, " \t")
	hasTableMeta := strings.HasPrefix(trimmedNorm, "<!-- thinkly:table")
	pipeSource := trimmedNorm
	checkPipes := strings.HasPrefix(pipeSource, "|")
	if !plain && hasTableMeta {
		// Metadata is neither a table row nor the delimiter. Headers may omit the outer pipes.
		_, pipeSource, _ = strings.Cut(trimmedNorm, "\n")
		header, _, _ := strings.Cut(pipeSource, "\n")
		checkPipes = strings.Contains(header, "|") && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(header)), "<table")
	}
	if !plain && checkPipes {
		// Check unescaped pipe columns across EVERY line (header + body rows) before falling
		// back, so an oversized body row cannot bypass the guard via parser code-block fallback.
		lines := strings.Split(pipeSource, "\n")
		maxPipeCols := 0
		pipeRows := 0
		for i, ln := range lines {
			if strings.TrimSpace(ln) == "" {
				continue
			}
			cols := countUnescapedPipeCols(ln)
			if cols > maxPipeCols {
				maxPipeCols = cols
			}
			if i != 1 {
				pipeRows++
			}
		}
		if maxPipeCols > 1 {
			if _, _, fits := tablePasteSize(tbl, startR+max(pipeRows, 1), startC+maxPipeCols); !fits {
				return
			}
		}
	}
	var srcTbl *model.TableData
	if !plain && s.codec != nil && (checkPipes || hasTableMeta) {
		if parsed := s.codec.Parse(norm); parsed != nil && len(parsed.Blocks) == 1 &&
			parsed.Blocks[0].Kind == model.BlockTable && parsed.Blocks[0].Table != nil && len(parsed.Blocks[0].Table.Rows) > 0 {
			srcTbl = parsed.Blocks[0].Table
		}
	}
	var rawRows []string
	var rows, cols, lastCols int
	if srcTbl != nil {
		rows, cols = len(srcTbl.Rows), tableMaxCols(srcTbl)
		lastCols = len(srcTbl.Rows[rows-1])
	} else {
		if !keepTrailingEmptyRow {
			norm = strings.TrimSuffix(norm, "\n")
		}
		rawRows = strings.Split(norm, "\n")
		rows = len(rawRows)
		for _, line := range rawRows {
			lastCols = 1 + strings.Count(line, "\t")
			cols = max(cols, lastCols)
		}
	}
	// Validate the exact grid before changing either the selection or undo history.
	neededRows, neededCols, fits := tablePasteSize(tbl, startR+rows, startC+cols)
	if !fits {
		return
	}

	s.pushUndo()
	s.firstLineDeleteArmed = false
	if replace {
		clearTableRangeAt(tbl, a.Offset, end.Offset, "")
	}
	for len(tbl.Aligns) < neededCols {
		tbl.Aligns = append(tbl.Aligns, model.ColAlignNone)
	}
	for len(tbl.Rows) < neededRows {
		tbl.Rows = append(tbl.Rows, make([]model.TableCell, neededCols))
	}
	for r := range tbl.Rows {
		for len(tbl.Rows[r]) < neededCols {
			tbl.Rows[r] = append(tbl.Rows[r], model.TableCell{})
		}
	}
	if srcTbl != nil {
		for dr, srcRow := range srcTbl.Rows {
			for dc, srcCell := range srcRow {
				tbl.Rows[startR+dr][startC+dc].Spans = append([]model.Span(nil), srcCell.Spans...)
			}
		}
	} else {
		for dr, line := range rawRows {
			for dc, text := range strings.Split(line, "\t") {
				cell := &tbl.Rows[startR+dr][startC+dc]
				if !plain {
					cell.Spans = s.parseInlineSpans(text)
				} else if text == "" {
					cell.Spans = nil
				} else {
					cell.Spans = []model.Span{{Text: text}}
				}
			}
		}
	}
	b.Dirty = true
	b.CleanSource = ""
	s.focusedBlock = idx
	s.tableActiveBlock = b.ID
	s.tableActiveRow = startR + rows - 1
	s.tableActiveCol = startC + max(lastCols-1, 0)
	endOff := tableCellStartOffset(tbl, s.tableActiveRow, s.tableActiveCol) +
		len([]rune(tbl.Rows[s.tableActiveRow][s.tableActiveCol].PlainText()))
	s.selAnchor = Position{Block: idx, Offset: endOff}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.multiSelFocusPending = false
	s.markDirty()
}

func (s *Session) spliceSpansIntoActiveTableCell(idx int, insertSpans []model.Span) {
	b := &s.doc.Blocks[idx]
	tbl := b.Table
	if tbl == nil || len(tbl.Rows) == 0 {
		return
	}
	startR := clampInt(s.tableActiveRow, 0, len(tbl.Rows)-1)
	startC := clampInt(s.tableActiveCol, 0, max(len(tbl.Rows[0])-1, 0))
	cell := &tbl.Rows[startR][startC]
	cellLen := len([]rune(model.PlainTextOfSpans(cell.Spans)))
	cLo, cHi := cellLen, cellLen
	a, endPos := s.orderedSelection()
	if a.Block == idx && endPos.Block == idx {
		base := tableCellStartOffset(tbl, startR, startC)
		cLo = clampInt(a.Offset-base, 0, cellLen)
		cHi = clampInt(endPos.Offset-base, cLo, cellLen)
	}
	nextSpans, nextCaret := replaceSpanRange(cell.Spans, cLo, cHi, insertSpans)
	cell.Spans = nextSpans
	b.Dirty = true
	b.CleanSource = ""
	newBase := tableCellStartOffset(tbl, startR, startC)
	s.selAnchor = Position{Block: idx, Offset: newBase + nextCaret}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
}

func fallbackParsePaste(src string) *model.Doc {
	lines := strings.Split(src, "\n")
	var blocks []model.Block
	var codeBuf []string
	inCode := false
	codeLang := ""
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if inCode {
			if strings.HasPrefix(trimmed, "```") {
				blocks = append(blocks, model.Block{
					ID: model.NewBlockID(), Kind: model.BlockCode, Language: codeLang, Code: strings.Join(codeBuf, "\n"), Dirty: true,
				})
				inCode = false
				codeBuf = nil
				codeLang = ""
				continue
			}
			codeBuf = append(codeBuf, raw)
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inCode = true
			codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			codeBuf = nil
			continue
		}
		if trimmed == "" {
			continue
		}
		if trimmed == "---" {
			blocks = append(blocks, model.Block{ID: model.NewBlockID(), Kind: model.BlockDivider, Dirty: true})
			continue
		}
		leadingSpaces := 0
		for leadingSpaces < len(raw) && raw[leadingSpaces] == ' ' {
			leadingSpaces++
		}
		b := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}
		switch {
		case strings.HasPrefix(trimmed, "### "):
			b.Kind = model.BlockHeading3
			b.SetText(strings.TrimPrefix(trimmed, "### "))
		case strings.HasPrefix(trimmed, "## "):
			b.Kind = model.BlockHeading2
			b.SetText(strings.TrimPrefix(trimmed, "## "))
		case strings.HasPrefix(trimmed, "# "):
			b.Kind = model.BlockHeading1
			b.SetText(strings.TrimPrefix(trimmed, "# "))
		case strings.HasPrefix(trimmed, "- [x] ") || strings.HasPrefix(trimmed, "- [X] "):
			b.Kind = model.BlockTodo
			b.Indent = leadingSpaces
			b.Checked = true
			b.SetText(trimmed[6:])
		case strings.HasPrefix(trimmed, "- [ ] "):
			b.Kind = model.BlockTodo
			b.Indent = leadingSpaces
			b.SetText(trimmed[6:])
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			b.Kind = model.BlockBullet
			b.Indent = leadingSpaces
			b.SetText(trimmed[2:])
		case strings.HasPrefix(trimmed, "> "):
			b.Kind = model.BlockQuote
			b.SetText(strings.TrimPrefix(trimmed, "> "))
		default:
			digits := 0
			for digits < len(trimmed) && digits < 9 && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
				digits++
			}
			if digits > 0 && digits+1 < len(trimmed) && (trimmed[digits] == '.' || trimmed[digits] == ')') && (trimmed[digits+1] == ' ' || trimmed[digits+1] == '\t') {
				b.Kind = model.BlockNumbered
				b.Indent = leadingSpaces
				if n, err := strconv.Atoi(trimmed[:digits]); err == nil && n > 1 {
					b.ListIndex = n
				}
				b.SetText(strings.TrimLeft(trimmed[digits+1:], " \t"))
			} else {
				b.SetText(raw)
			}
		}
		blocks = append(blocks, b)
	}
	if inCode {
		blocks = append(blocks, model.Block{
			ID: model.NewBlockID(), Kind: model.BlockCode, Language: codeLang, Code: strings.Join(codeBuf, "\n"), Dirty: true,
		})
	}
	return &model.Doc{Blocks: blocks, TrailingLine: "\n"}
}

func (s *Session) replaceCurrentSelectionInBlock(idx int, insert string) {
	b := &s.doc.Blocks[idx]
	a, endPos := s.orderedSelection()
	startOff, endOff := 0, len([]rune(b.PlainText()))
	if a.Block == idx && endPos.Block == idx {
		startOff, endOff = a.Offset, endPos.Offset
	} else {
		startOff = len([]rune(b.PlainText()))
		endOff = startOff
	}
	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		runes := []rune(b.Code)
		startOff = clampInt(startOff, 0, len(runes))
		endOff = clampInt(endOff, startOff, len(runes))
		insRunes := []rune(insert)
		next := make([]rune, 0, len(runes)-(endOff-startOff)+len(insRunes))
		next = append(next, runes[:startOff]...)
		next = append(next, insRunes...)
		next = append(next, runes[endOff:]...)
		b.SetText(string(next))
		caret := startOff + len(insRunes)
		s.selAnchor = Position{Block: idx, Offset: caret}
		s.selHead = s.selAnchor
	} else {
		var ins []model.Span
		if insert != "" {
			ins = []model.Span{{Text: insert}}
		}
		nextSpans, caret := replaceSpanRange(b.Spans, startOff, endOff, ins)
		b.Spans = nextSpans
		b.Dirty = true
		b.CleanSource = ""
		s.selAnchor = Position{Block: idx, Offset: caret}
		s.selHead = s.selAnchor
	}
	s.selSyncPending = true
	s.markDirty()
}

// --- Span & Mark Algebra (Rune Offsets) ---

func countUnescapedPipeCols(line string) int {
	s := strings.TrimSpace(line)
	if s == "" || s == "|" {
		return 0
	}
	if strings.HasPrefix(s, "|") {
		s = s[1:]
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
	cols := 1
	escaped := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '|' && !escaped {
			cols++
		}
		escaped = b == '\\' && !escaped
	}
	return cols
}

func normalizeSpans(spans []model.Span) []model.Span {
	if len(spans) == 0 {
		return nil
	}
	return appendNormalizedSpans(make([]model.Span, 0, len(spans)), spans)
}

func normalizeOwnedSpans(spans []model.Span) []model.Span {
	if len(spans) == 0 {
		return nil
	}
	out := appendNormalizedSpans(spans[:0], spans)
	clear(spans[len(out):])
	return out
}

// The destination may be spans[:0] for an owned slice. Each merged run
// is fully read before writing it back, and never grows in span count.
func appendNormalizedSpans(out, spans []model.Span) []model.Span {
	for i := 0; i < len(spans); {
		if spans[i].Text == "" {
			i++
			continue
		}
		base := spans[i]
		j := i + 1
		totalBytes := len(base.Text)
		count := 1
		for j < len(spans) {
			if spans[j].Text == "" {
				j++
				continue
			}
			if base.Footnote || spans[j].Footnote || base.ImageSrc != "" || spans[j].ImageSrc != "" || spans[j].Marks != base.Marks || spans[j].Link != base.Link || spans[j].LinkTitle != base.LinkTitle || spans[j].LinkRef != base.LinkRef || spans[j].FGColor != base.FGColor || spans[j].BGColor != base.BGColor {
				break
			}
			totalBytes += len(spans[j].Text)
			count++
			j++
		}
		if count > 1 {
			var sb strings.Builder
			sb.Grow(totalBytes)
			for k := i; k < j; k++ {
				if spans[k].Text != "" {
					sb.WriteString(spans[k].Text)
				}
			}
			base.Text = sb.String()
		}
		out = append(out, base)
		i = j
	}
	return out
}

func sliceSpans(spans []model.Span, startRune, endRune int) []model.Span {
	return normalizeSpans(appendSpanSlice(nil, spans, startRune, endRune))
}

func appendSpanSlice(out, spans []model.Span, startRune, endRune int) []model.Span {
	if startRune >= endRune {
		return out
	}
	pos := 0
	for _, sp := range spans {
		if pos >= endRune {
			break
		}
		n := utf8.RuneCountInString(sp.Text)
		s0, s1 := pos, pos+n
		pos = s1
		if s1 <= startRune {
			continue
		}
		lo := max(startRune-s0, 0)
		hi := min(endRune-s0, n)
		if lo < hi {
			cp := sp
			if lo != 0 || hi != n || !utf8.ValidString(sp.Text) {
				r := []rune(sp.Text)
				cp.Text = string(r[lo:hi])
			}
			out = append(out, cp)
		}
	}
	return out
}

func applySpanTransform(spans []model.Span, startRune, endRune int, fn func(model.Span) model.Span) []model.Span {
	if startRune >= endRune {
		return spans
	}
	var out []model.Span
	pos := 0
	for _, sp := range spans {
		n := utf8.RuneCountInString(sp.Text)
		s0, s1 := pos, pos+n
		pos = s1
		if s1 <= startRune || s0 >= endRune {
			out = append(out, sp)
			continue
		}
		if sp.ImageSrc != "" || sp.Footnote || (startRune <= s0 && s1 <= endRune && utf8.ValidString(sp.Text)) {
			out = append(out, fn(sp))
			continue
		}
		lo := max(startRune-s0, 0)
		hi := min(endRune-s0, n)
		r := []rune(sp.Text)
		if lo > 0 {
			pre := sp
			pre.Text = string(r[:lo])
			out = append(out, pre)
		}
		mid := sp
		mid.Text = string(r[lo:hi])
		out = append(out, fn(mid))
		if hi < n {
			suf := sp
			suf.Text = string(r[hi:])
			out = append(out, suf)
		}
	}
	return normalizeSpans(out)
}

func spansAllMatch(spans []model.Span, startRune, endRune int, pred func(model.Span) bool) bool {
	if startRune >= endRune {
		return false
	}
	pos := 0
	saw := false
	for _, sp := range spans {
		r := []rune(sp.Text)
		n := len(r)
		s0, s1 := pos, pos+n
		pos = s1
		if s1 <= startRune || s0 >= endRune {
			continue
		}
		saw = true
		if !pred(sp) {
			return false
		}
	}
	return saw
}

func (s *Session) selectionSpanRange(idx int, a, b Position) (int, int) {
	if s.doc == nil || idx < a.Block || idx > b.Block {
		return 0, 0
	}
	var rlen int
	if s.doc.Blocks[idx].Kind == model.BlockTable {
		rlen = s.blockSelectionLen(idx)
	} else {
		rlen = utf8.RuneCountInString(s.doc.Blocks[idx].PlainText())
	}
	start := 0
	end := rlen
	if idx == a.Block {
		start = clampInt(a.Offset, 0, rlen)
	}
	if idx == b.Block {
		end = clampInt(b.Offset, 0, rlen)
	}
	return start, end
}

// visitSelectionSpanRanges invokes fn for each editable span slice and rune range [lo, hi)
// covered by the current selection. Table blocks are visited per covered cell without separators.
func (s *Session) visitSelectionSpanRanges(fn func(blk *model.Block, targetSpans *[]model.Span, lo, hi, totalLen int) bool) {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return
	}
	a, b := s.orderedSelection()
	for idx := a.Block; idx <= b.Block && idx < len(s.doc.Blocks); idx++ {
		blk := &s.doc.Blocks[idx]
		lo, hi := s.selectionSpanRange(idx, a, b)
		if lo >= hi {
			continue
		}
		if blk.Kind == model.BlockTable {
			if blk.Table == nil {
				continue
			}
			firstRow, pos := 0, 0
			if g := s.tableGridGeoms[blk.ID]; g.cellOffsetsRev == s.docRev && len(g.cellOffsets) > 0 && len(g.cellOffsets) == len(blk.Table.Rows) {
				firstRow = tableRowForOffset(g.cellOffsets, lo)
				if len(g.cellOffsets[firstRow]) > 0 {
					pos = g.cellOffsets[firstRow][0]
				}
			}
			stopped := false
			for rIdx := firstRow; rIdx < len(blk.Table.Rows) && pos < hi; rIdx++ {
				row := blk.Table.Rows[rIdx]
				for cIdx := range row {
					if pos >= hi {
						break
					}
					cLen := utf8.RuneCountInString(row[cIdx].PlainText())
					cStart, cEnd := pos, pos+cLen
					ovLo := max(lo, cStart) - cStart
					ovHi := min(hi, cEnd) - cStart
					if ovLo < ovHi {
						if !fn(blk, &blk.Table.Rows[rIdx][cIdx].Spans, ovLo, ovHi, cLen) {
							stopped = true
							break
						}
					}
					pos = cEnd
					if cIdx+1 < len(row) {
						pos++
					}
				}
				if stopped {
					break
				}
				if rIdx+1 < len(blk.Table.Rows) {
					pos++
				}
			}
			if stopped {
				return
			}
			continue
		}
		if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML || blk.Kind == model.BlockDivider || blk.Kind == model.BlockImage {
			continue
		}
		totalLen := len([]rune(blk.PlainText()))
		if !fn(blk, &blk.Spans, lo, hi, totalLen) {
			return
		}
	}
}

func singleCellSpansInSelection(blk *model.Block, a, b Position, lo, hi int) (*[]model.Span, int, int, bool) {
	if a.Block != b.Block || blk.Kind != model.BlockTable || blk.Table == nil {
		return nil, 0, 0, false
	}
	row, col, relLo, relHi, ok := tableCellAtRuneRange(blk.Table, lo, hi)
	if !ok || relLo >= relHi {
		return nil, 0, 0, false
	}
	return &blk.Table.Rows[row][col].Spans, relLo, relHi, true
}

func (s *Session) selectionHasMark(m model.Mark) bool {
	saw := false
	allMatch := true
	s.visitSelectionSpanRanges(func(_ *model.Block, spans *[]model.Span, lo, hi, _ int) bool {
		saw = true
		if !spansAllMatch(*spans, lo, hi, func(sp model.Span) bool { return sp.Marks&m != 0 }) {
			allMatch = false
			return false
		}
		return true
	})
	return saw && allMatch
}

// Formatting never changes the block order or cell boundaries. Save one
// cell or one block when the selection fits, and only snapshot the document
// for a range spanning multiple blocks or cells.
func (s *Session) editSelectedSpans(change func(*[]model.Span, int, int, int)) bool {
	if !s.hasNonEmptySelection() {
		return false
	}
	a, z := s.orderedSelection()
	single := a.Block == z.Block
	var before model.Block
	var key tableCellKey
	var oldText string
	rev := s.docRev
	changed := false
	s.visitSelectionSpanRanges(func(blk *model.Block, spans *[]model.Span, lo, hi, n int) bool {
		if !changed {
			if single && blk.Kind == model.BlockTable {
				row, col, _, _, ok := s.tableCellRange(blk, a.Offset, z.Offset)
				single = ok
				if ok {
					key = tableCellKey{BlockID: blk.ID, Row: row, Col: col}
					oldText = blk.Table.Rows[row][col].PlainText()
				}
			}
			if single {
				before = *blk
				s.pushUndoSnapshot(s.captureBlockUndo(a.Block, key))
			} else {
				s.pushUndo()
			}
			changed = true
		}
		change(spans, lo, hi, n)
		blk.Dirty = true
		blk.CleanSource = ""
		return true
	})
	if changed {
		if key.BlockID != 0 {
			s.markTableCellDirty(key, before.Table, oldText)
		} else {
			s.markDirty()
		}
		if single {
			s.reuseTextEditIndexes(a.Block, &s.doc.Blocks[a.Block], before, rev)
		}
	}
	return changed
}

func (s *Session) ToggleMarkOnSelection(m model.Mark) {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return
	}
	s.clearAutoConvertState()
	clearMark := s.selectionHasMark(m)
	s.editSelectedSpans(func(targetSpans *[]model.Span, lo, hi, _ int) {
		*targetSpans = applySpanTransform(*targetSpans, lo, hi, func(sp model.Span) model.Span {
			if clearMark {
				sp.Marks &^= m
			} else {
				if m&model.MarkCode != 0 {
					sp.Marks &^= model.MarkMath
				}
				if m&model.MarkMath != 0 {
					sp.Marks &^= model.MarkCode
				}
				if m&model.MarkSuperscript != 0 {
					sp.Marks &^= model.MarkSubscript
				}
				if m&model.MarkSubscript != 0 {
					sp.Marks &^= model.MarkSuperscript
				}
				sp.Marks |= m
			}
			return sp
		})
	})
}

type selectionFormat struct {
	start, end   Position
	marks        model.Mark
	link, fg, bg string
	lastColored  model.LastFormatColors
}

// Toolbar buttons share a single pass over the selection. A scroll changes
// the anchor geometry but not the formatting. bumpDocRev clears the result
// on edits, undo/redo and document replacement.
func (s *Session) selectedFormat() selectionFormat {
	a, b := s.orderedSelection()
	if cached := s.selectionFormatCache; a != b && cached.start == a && cached.end == b {
		return cached
	}
	format := selectionFormat{start: a, end: b, fg: "default", bg: "default"}
	first := true
	s.visitSelectionSpanRanges(func(_ *model.Block, targetSpans *[]model.Span, lo, hi, _ int) bool {
		pos := 0
		for _, sp := range *targetSpans {
			from := pos
			pos += utf8.RuneCountInString(sp.Text)
			if from >= hi {
				break
			}
			if pos <= lo {
				continue
			}
			if first {
				format.marks = sp.Marks
				first = false
			} else {
				format.marks &= sp.Marks
			}
			if format.link == "" {
				format.link = sp.Link
			}
			// Keep both colors from one span so mixed selections never invent a pair.
			if sp.FGColor != "" || sp.BGColor != "" {
				format.lastColored = model.LastFormatColors{TextColor: sp.FGColor, BackgroundColor: sp.BGColor}
			}
			if sp.FGColor != "" {
				format.fg = sp.FGColor
			}
			if sp.BGColor != "" {
				format.bg = sp.BGColor
			}
		}
		return true
	})
	s.selectionFormatCache = format
	return format
}

func (s *Session) selectionLinkURL() string {
	return s.selectedFormat().link
}

func (s *Session) ApplyLinkOnSelection(url string) bool {
	url = strings.TrimSpace(url)
	if url != "" && media.WebLink(url) == "" {
		if _, err := media.RelativePath(s.mediaDir(), url); err != nil {
			return false
		}
	}
	if s.readOnly || !s.hasNonEmptySelection() {
		return false
	}
	return s.editSelectedSpans(func(targetSpans *[]model.Span, lo, hi, _ int) {
		*targetSpans = applySpanTransform(*targetSpans, lo, hi, func(sp model.Span) model.Span {
			if sp.Link != url {
				sp.LinkRef, sp.LinkTitle = "", ""
				if sp.Footnote {
					sp.Footnote = false
					sp.Marks &^= model.MarkSuperscript
				}
			}
			sp.Link = url
			return sp
		})
	})
}

func (s *Session) ApplyColorOnSelection(fgColor, bgColor *string) {
	s.applyColorOnSelection(fgColor, bgColor, true)
}

func (s *Session) applyColorOnSelection(fgColor, bgColor *string, recordLast bool) bool {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return false
	}
	changed := s.editSelectedSpans(func(targetSpans *[]model.Span, lo, hi, _ int) {
		*targetSpans = applySpanTransform(*targetSpans, lo, hi, func(sp model.Span) model.Span {
			if fgColor != nil {
				if *fgColor == "default" {
					sp.FGColor = ""
				} else {
					sp.FGColor = *fgColor
				}
			}
			if bgColor != nil {
				if *bgColor == "default" {
					sp.BGColor = ""
				} else {
					sp.BGColor = *bgColor
				}
			}
			return sp
		})
	})
	if changed && recordLast {
		s.recordLastFormatColors(s.selectedFormat().lastColored)
	}
	return changed
}

func (s *Session) recordLastFormatColors(colors model.LastFormatColors) {
	next := normalizeLastFormatColors(&colors)
	if next == nil || (s.lastFormatColors != nil && *s.lastFormatColors == *next) {
		return
	}
	s.lastFormatColors = next
	if s.OnLastFormatColorsChange != nil {
		s.OnLastFormatColorsChange(*next)
	}
}

// ApplyLastFormatColorsOnSelection toggles the current selection between the
// most recently chosen text/background colors and default (no text or highlight
// color). Resetting to default preserves the remembered colors for future reuse.
func (s *Session) ApplyLastFormatColorsOnSelection() bool {
	if s.readOnly || s.doc == nil || !s.hasNonEmptySelection() {
		return false
	}
	if current := s.selectedFormat().lastColored; current != (model.LastFormatColors{}) {
		def := "default"
		if !s.applyColorOnSelection(&def, &def, false) {
			return false
		}
		s.recordLastFormatColors(current)
		return true
	}
	if last := s.lastFormatColors; last != nil && ((last.TextColor != "" && last.TextColor != "default") || (last.BackgroundColor != "" && last.BackgroundColor != "default")) {
		return s.applyColorOnSelection(&last.TextColor, &last.BackgroundColor, false)
	}
	// Preserve the original shortcut's yellow highlight on first use.
	yellow := "yellow"
	return s.applyColorOnSelection(nil, &yellow, true)
}

func (s *Session) selectionColors() (fgName, bgName string) {
	format := s.selectedFormat()
	return format.fg, format.bg
}

func isFrontmatterBlock(idx int, b *model.Block) bool {
	return idx == 0 && b != nil && b.Kind == model.BlockCode && b.Language == "yaml-frontmatter"
}

func (s *Session) setCalloutKind(blockID model.BlockID, kind *model.CalloutKind) {
	idx := s.blockIndexByID(blockID)
	if idx < 0 {
		return
	}
	b := &s.doc.Blocks[idx]
	s.calloutMenuBlock = 0
	next, callout := model.BlockParagraph, model.CalloutKind("")
	if kind != nil {
		next, callout = model.BlockCallout, *kind
	}
	if b.Kind != next || b.Callout != callout {
		s.changeBlock(idx, func(b *model.Block) {
			b.Kind, b.Callout = next, callout
		})
	}
}

func (s *Session) SetSelectionBlockKind(kind model.BlockKind, toggleIfSame bool) {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return
	}
	lo, hi := s.focusedBlock, s.focusedBlock
	if s.hasNonEmptySelection() {
		a, b := s.orderedSelection()
		lo, hi = a.Block, b.Block
	}
	lo = clampInt(lo, 0, len(s.doc.Blocks)-1)
	hi = clampInt(hi, lo, len(s.doc.Blocks)-1)
	if toggleIfSame {
		allSame := true
		for i := lo; i <= hi; i++ {
			if s.doc.Blocks[i].Kind != kind {
				allSame = false
				break
			}
		}
		if allSame {
			kind = model.BlockParagraph
		}
	}
	willChange := false
	for i := lo; i <= hi; i++ {
		b := &s.doc.Blocks[i]
		if b.Kind == model.BlockTable || b.Kind == model.BlockImage || b.Kind == model.BlockDivider || isFrontmatterBlock(i, b) {
			continue
		}
		if b.Kind != kind || b.Callout != "" {
			willChange = true
			break
		}
	}
	if !willChange {
		return
	}
	s.pushUndo()
	for i := lo; i <= hi; i++ {
		b := &s.doc.Blocks[i]
		if b.Kind == model.BlockTable || b.Kind == model.BlockImage || b.Kind == model.BlockDivider || isFrontmatterBlock(i, b) {
			continue
		}
		convertTextBlock(b, kind)
	}
	s.markDirty()
}

// --- Text Sync & Input Rules (Chinese & English Markdown) ---

func (s *Session) detachRichInput(id model.BlockID) {
	if st, ok := s.richInputs[id]; ok && st != nil {
		st.SetDetached(true)
	}
	delete(s.richInputs, id)
}

func (s *Session) insertDetachedTextIntoFocusedBlock(delStart, delEnd int, ins string) {
	if (delEnd <= delStart && ins == "") || s.readOnly || s.doc == nil || s.focusedBlock < 0 || s.focusedBlock >= len(s.doc.Blocks) {
		return
	}
	s.suppressUndo = true
	defer func() { s.suppressUndo = false }()
	idx := s.focusedBlock
	b := &s.doc.Blocks[idx]
	switch b.Kind {
	case model.BlockDivider:
		return
	case model.BlockImage:
		if ins == "" {
			return
		}
		para := model.Block{
			ID:    model.NewBlockID(),
			Kind:  model.BlockParagraph,
			Spans: []model.Span{{Text: ins}},
			Dirty: true,
		}
		s.spliceBlocks(idx+1, idx+1, []model.Block{para})
		pos := len([]rune(ins))
		s.focusedBlock = idx + 1
		s.selAnchor = Position{Block: idx + 1, Offset: pos}
		s.selHead = s.selAnchor
		s.focusPending = true
		s.selSyncPending = true
		s.multiSelFocusPending = false
		s.markDirty()
		return
	case model.BlockTable:
		if b.Table == nil || len(b.Table.Rows) == 0 {
			return
		}
		rIdx := clampInt(s.tableActiveRow, 0, len(b.Table.Rows)-1)
		cIdx := clampInt(s.tableActiveCol, 0, max(len(b.Table.Rows[rIdx])-1, 0))
		cell := &b.Table.Rows[rIdx][cIdx]
		cur := cell.PlainText()
		rs := []rune(cur)
		base := tableCellStartOffset(b.Table, rIdx, cIdx)
		pos := clampInt(s.selHead.Offset-base, 0, len(rs))
		lo := clampInt(pos+delStart, 0, len(rs))
		hi := clampInt(pos+delEnd, lo, len(rs))
		next := string(rs[:lo]) + ins + string(rs[hi:])
		newPos := lo + len([]rune(ins))
		s.applyTableCellTextEdit(idx, rIdx, cIdx, next, newPos, newPos, bui.RichCodeEdgeNone)
		key := tableCellKey{BlockID: b.ID, Row: rIdx, Col: cIdx}
		if st, ok := s.tableInputs[key]; ok && st != nil {
			st.Sync(cell.PlainText(), newPos, newPos)
		}
		return
	default:
		cur := b.PlainText()
		rs := []rune(cur)
		pos := clampInt(s.selHead.Offset, 0, len(rs))
		lo := clampInt(pos+delStart, 0, len(rs))
		hi := clampInt(pos+delEnd, lo, len(rs))
		next := string(rs[:lo]) + ins + string(rs[hi:])
		newPos := lo + len([]rune(ins))
		s.applyBlockTextEditWithEdge(idx, next, newPos, bui.RichCodeEdgeNone)
		if st, ok := s.richInputs[b.ID]; ok && st != nil {
			st.Sync(b.PlainText(), s.selAnchor.Offset, s.selHead.Offset)
		}
	}
}

func (s *Session) applyBlockTextEdit(idx int, newText string, caretHint int) {
	s.applyBlockTextEditWithEdge(idx, newText, caretHint, bui.RichCodeEdgeNone)
}

func (s *Session) applyBlockTextEditWithEdge(idx int, newText string, caretHint int, codeEdge bui.RichCodeEdge) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Kind == model.BlockDivider || b.Kind == model.BlockImage || b.Kind == model.BlockTable {
		return
	}
	oldText := b.PlainText()
	if newText == oldText {
		// Still sync collapsed caret (e.g. IME committing identical text over a selection via UnmarkText).
		pos := clampInt(caretHint, 0, len([]rune(newText)))
		s.selAnchor = Position{Block: idx, Offset: pos}
		s.selHead = s.selAnchor
		return
	}
	defer s.reuseTextEditIndexes(idx, b, *b, s.docRev)
	code := b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML
	var edit inlineEdit

	// Currency rollback (e.g. `$5&$10` typed char-by-char: digit immediately after `$5&$`).
	if code {
		edit.newLen = utf8.RuneCountInString(newText)
	} else {
		edit = measureInlineEdit(oldText, newText, caretHint)
		if rolledCaret, rolled := s.tryRollbackCurrencyMathOnBlock(idx, oldText, newText, caretHint); rolled {
			s.selAnchor = Position{Block: idx, Offset: rolledCaret}
			s.selHead = s.selAnchor
			s.markDirty()
			return
		}
	}

	insStart, insLen := edit.start, edit.insertLen
	clearMask, clearBG := s.consumeNextInsertGuard(b.ID, false, tableCellKey{}, insStart, insLen)
	useRightBias := s.consumeRightStyleBias(b.ID, false, tableCellKey{}, insStart, insLen)
	s.lastAutoConvert = nil
	s.postEditCodeEdge = bui.RichCodeEdgeNone
	s.firstLineDeleteArmed = false
	newLen := edit.newLen
	batchCont := s.suppressUndo
	if st, ok := s.richInputs[b.ID]; ok && st != nil && st.InBatchContinuation() {
		batchCont = true
	}
	undoKey := ""
	if !batchCont && !strings.Contains(newText, "\n") && !strings.Contains(oldText, "\n") {
		if code {
			edit.oldLen = utf8.RuneCountInString(oldText)
		}
		if absInt(newLen-edit.oldLen) <= 4 {
			undoKey = fmt.Sprintf("blk:%d:%d", b.ID, b.Kind)
		}
	}
	s.pushTextUndo(idx, tableCellKey{}, undoKey, batchCont)

	if code {
		b.SetText(newText)
		s.markDirty()
		s.selAnchor = Position{Block: idx, Offset: clampInt(caretHint, 0, newLen)}
		s.selHead = s.selAnchor
		return
	}

	// Preserve inline spans when editing text via rune diff.
	b.Spans = edit.splice(b.Spans, oldText, newText, caretHint, codeEdge)
	if b.Kind == model.BlockParagraph && len(b.Spans) > 0 && b.Spans[0].Footnote {
		sp := &b.Spans[0]
		definition := b.FootnoteDefinition() != ""
		if definition != strings.HasPrefix(sp.Link, "#fnref-") {
			marker := model.FootnoteMarker(sp.FootnoteLabel(), definition)
			sp.Link, sp.Marks = marker.Link, sp.Marks&^model.MarkSuperscript|marker.Marks
		}
	}
	if useRightBias {
		b.Spans = inheritRightSpanStyleOnInsert(b.Spans, insStart, insLen)
	}
	if insLen > 0 && (clearMask != 0 || clearBG) {
		b.Spans = s.applyNextInsertStyleClear(b.Spans, insStart, insLen, clearMask, clearBG)
	}
	b.Dirty = true
	b.CleanSource = ""
	s.markDirty()

	// Check slash menu trigger / filter on plain paragraphs.
	if b.Kind == model.BlockParagraph {
		if (strings.HasPrefix(newText, "/") || strings.HasPrefix(newText, "、")) && !strings.ContainsAny(newText, " \t\n") && oldText == "" {
			s.openSlashMenu(idx, s.blockRectValue(b.ID))
			s.syncSlashMenuText(idx, newText)
		} else if s.blockMenu != nil && s.blockMenu.Mode == menuSlash && s.blockMenu.BlockIdx == idx {
			s.syncSlashMenuText(idx, newText)
		}
	}

	// Only trigger auto-conversions when text was actually inserted (including shorter selection replacements),
	// never on pure deletions (so Backspace/Delete never re-triggers formatting).
	if mayTriggerInputRule(newText, caretHint, newLen, insLen) {
		// Check immediate divider rule (---, －－－, ——; *** and ___ wait for space/Enter so ***bi*** works).
		if b.Kind == model.BlockParagraph && isImmediateDivider(newText) {
			s.insertDividerWithParagraph(idx, true)
			return
		}

		// Check trailing space/fullwidth-space block-level Markdown input rules.
		runes := []rune(newText)
		if nextIdx, nextCaret, ok := s.trySpaceInputRule(idx, runes, caretHint, insLen); ok {
			s.focusedBlock = clampInt(nextIdx, 0, len(s.doc.Blocks)-1)
			s.selAnchor = Position{Block: s.focusedBlock, Offset: nextCaret}
			s.selHead = s.selAnchor
			if s.needsDetachedSelectionFocus() {
				s.multiSelFocusPending = true
				s.focusPending = false
				s.selSyncPending = false
			} else {
				s.multiSelFocusPending = false
				s.focusPending = true
				s.selSyncPending = true
			}
			return
		}

		// Block rules consume their markers. Only inline formatting can be reverted by Backspace.
		beforeSpans := cloneSpansSlice(b.Spans)
		rawCaret := clampInt(caretHint, 0, newLen)
		res := applySpanInputRules(b.Spans, runes, rawCaret, insStart, insLen, b.Kind == model.BlockParagraph)
		if res.toImage {
			s.convertParagraphToImageBlock(idx, res.imageAlt, res.imageSrc, res.imageTitle)
			return
		}
		if res.changed {
			b.Spans = res.spans
			b.Dirty = true
			b.CleanSource = ""
			s.selAnchor = Position{Block: idx, Offset: res.caret}
			s.selHead = s.selAnchor
			s.postEditCodeEdge = res.codeEdge
			s.recordInlineAutoConvert(b.ID, tableCellKey{}, beforeSpans, rawCaret, b.Spans, res.caret, res.isMath)
			if res.clearMask != 0 || res.clearBG {
				s.nextInsertGuard = &nextInsertStyleGuard{
					blockID:   b.ID,
					docRev:    s.docRev,
					caretPos:  res.caret,
					clearMask: res.clearMask,
					clearBG:   res.clearBG,
				}
			}
			return
		}
	}

	// All conversions which change the text returned above.
	pos := clampInt(caretHint, 0, newLen)
	s.selAnchor = Position{Block: idx, Offset: pos}
	s.selHead = s.selAnchor
}

func spliceSpansByTextEdit(spans []model.Span, oldText, newText string) []model.Span {
	return spliceSpansByTextEditWithEdge(spans, oldText, newText, -1, bui.RichCodeEdgeNone)
}

func spliceSpansByTextEditWithEdge(spans []model.Span, oldText, newText string, caretHint int, codeEdge bui.RichCodeEdge) []model.Span {
	return inlineEdit{}.splice(spans, oldText, newText, caretHint, codeEdge)
}

func (e inlineEdit) splice(spans []model.Span, oldText, newText string, caretHint int, codeEdge bui.RichCodeEdge) []model.Span {
	if newText == "" {
		return nil
	}
	if len(spans) == 0 {
		return []model.Span{{Text: newText}}
	}
	if len(spans) == 1 && spans[0] == (model.Span{Text: oldText}) && utf8.ValidString(newText) {
		return []model.Span{{Text: newText}}
	}
	if e.newLen == 0 {
		// Standalone replacements only need a diff for styled text.
		e = measureInlineEdit(oldText, newText, caretHint)
	}
	oldLen := e.oldLen
	pref, suf, inserted := e.start, e.suffix, e.inserted
	// In repeated text the caret can disambiguate which run should
	// inherit formatting. Only repeat the diff if the cap changes it.
	if caretHint >= 0 && e.newLen > oldLen {
		if limit := caretHint - (e.newLen - oldLen); limit < 0 || pref > limit {
			pref, suf, inserted = editWindow(oldText, newText, limit)
		}
	}
	oldEnd := oldLen - suf
	inserted = strings.Clone(inserted)
	// Keep an inline image or footnote intact while editing its label.
	{
		pos := 0
		for si, sp := range spans {
			n := utf8.RuneCountInString(sp.Text)
			s0, s1 := pos, pos+n
			pos = s1
			if (sp.ImageSrc != "" || sp.Footnote) && pref >= s0 && oldEnd <= s1 {
				isBoundaryInsert := inserted != "" && pref == oldEnd && (pref == s0 || pref == s1)
				isFullReplace := pref == s0 && oldEnd == s1
				if !isBoundaryInsert && !isFullReplace {
					spR := []rune(sp.Text)
					nextText := string(spR[:pref-s0]) + inserted + string(spR[oldEnd-s0:])
					out := make([]model.Span, 0, len(spans))
					out = append(out, spans[:si]...)
					if nextText != "" {
						out = append(out, editInlineLabel(sp, nextText))
					}
					out = append(out, spans[si+1:]...)
					return normalizeSpans(out)
				}
				break
			}
		}
	}
	// Keep undo's source immutable. A split may create two extra spans.
	// Reserve the insertion point and normalize both sides in one pass.
	merged := make([]model.Span, 0, min(len(spans)+2, pref+suf+1))
	merged = appendSpanSlice(merged, spans, 0, pref)
	at := len(merged)
	if inserted != "" {
		merged = append(merged, model.Span{})
	}
	split := len(merged)
	merged = appendSpanSlice(merged, spans, oldEnd, oldLen)
	if inserted != "" {
		// Inherit style of the span at insertion boundary if any.
		right := merged[split:]
		template := model.Span{Text: inserted}
		if codeEdge == bui.RichCodeEdgeInsideStart && len(right) > 0 && right[0].Marks&(model.MarkCode|model.MarkMath) != 0 {
			template = right[0]
			template.Text = inserted
		} else if at > 0 {
			template = merged[at-1]
			template.Text = inserted
		}
		if codeEdge == bui.RichCodeEdgeAfter {
			template.Marks &^= model.MarkCode | model.MarkMath
		}
		// Typing at the end of a link keeps the surrounding style and exits the link.
		if template.Footnote {
			template.Footnote, template.Link = false, ""
			template.Marks &^= model.MarkSuperscript
		}
		if template.Link != "" && pref+suf == oldLen && (len(right) == 0 || right[0].Link != template.Link || right[0].LinkRef != template.LinkRef || right[0].LinkTitle != template.LinkTitle) {
			template.Link, template.LinkTitle, template.LinkRef = "", "", ""
		}
		// Never inherit inline image metadata onto newly typed text adjacent to an image.
		template.ImageSrc = ""
		template.ImageRef = ""
		template.ImageTitle = ""
		template.ImageAltEmpty = false
		merged[at] = template
	}
	return normalizeOwnedSpans(merged)
}

func isImmediateDivider(text string) bool {
	switch text {
	case "---", "－－－", "——":
		return true
	}
	return false
}

func isDividerLine(r []rune) bool {
	if len(r) == 0 {
		return false
	}
	first := r[0]
	for _, ch := range r {
		if ch != first {
			return false
		}
	}
	switch first {
	case '-', '*', '_', '－', '＊', '＿':
		return len(r) >= 3
	case '—':
		return len(r) >= 2
	default:
		return false
	}
}

func matchTodoPrefix(r []rune) (checked bool, ok bool) {
	if len(r) != 2 && len(r) != 3 {
		return false, false
	}
	pairs := [][2]rune{{'[', ']'}, {'【', '】'}, {'［', '］'}}
	for _, p := range pairs {
		if r[0] == p[0] && r[len(r)-1] == p[1] {
			mid := string(r[1 : len(r)-1])
			switch mid {
			case "", " ", "\u3000":
				return false, true
			case "x", "X", "ｘ", "Ｘ":
				return true, true
			}
		}
	}
	return false, false
}

func matchCalloutPrefix(s string) (model.CalloutKind, bool) {
	trimmed := strings.TrimSpace(s)
	trimmed = strings.TrimPrefix(trimmed, ">")
	trimmed = strings.TrimPrefix(trimmed, "＞")
	trimmed = strings.TrimSpace(trimmed)
	switch strings.ToLower(trimmed) {
	case "[!note]", "!note", "!!! note", ":::note", ":::info":
		return model.CalloutNote, true
	case "[!tip]", "!tip", "!!! tip", ":::tip":
		return model.CalloutTip, true
	case "[!important]", "!important":
		return model.CalloutImportant, true
	case "[!warning]", "!warning", "!!! warning", ":::warning":
		return model.CalloutWarning, true
	case "[!caution]", "!caution":
		return model.CalloutCaution, true
	default:
		return "", false
	}
}

func matchCodeFencePrefix(s string) (lang string, ok bool) {
	for _, fence := range []string{"```", "~~~", "｀｀｀", "～～～", "···"} {
		if strings.HasPrefix(s, fence) {
			return strings.TrimSpace(strings.TrimPrefix(s, fence)), true
		}
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "$$" || trimmed == "＄＄" {
		return "math", true
	}
	return "", false
}

func parseFullOrHalfDigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, ch := range s {
		var d int
		switch {
		case ch >= '0' && ch <= '9':
			d = int(ch - '0')
		case ch >= '０' && ch <= '９':
			d = int(ch - '０')
		default:
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

func (s *Session) trySpaceInputRule(idx int, r []rune, caretRune, insLen int) (int, int, bool) {
	b := &s.doc.Blocks[idx]
	if len(r) == 0 {
		return 0, 0, false // emptied block (e.g. Backspace on the last char): no rule can match
	}
	if caretRune <= 0 || caretRune > len(r) {
		caretRune = len(r)
	}
	// Support both character-by-character typing (trailing space at caret) and
	// multi-rune whole-string commits (e.g. IME commit or tester Type("# Title")).
	// Single-rune non-space typing never re-triggers block prefixes.
	ruleEnd := caretRune
	last := r[ruleEnd-1]
	if last != ' ' && last != '\u3000' {
		if insLen <= 1 {
			return 0, 0, false
		}
		lead := 0
		for lead < caretRune && (r[lead] == ' ' || r[lead] == '\t' || r[lead] == '\u3000') {
			lead++
		}
		firstSpace := -1
		for i := lead; i < caretRune; i++ {
			if r[i] == ' ' || r[i] == '\u3000' {
				firstSpace = i
				break
			}
		}
		if firstSpace <= lead {
			return 0, 0, false
		}
		ruleEnd = firstSpace + 1
	}
	if spanHasInlineImageAt(b.Spans, 0, ruleEnd) {
		return 0, 0, false
	}
	prefixRunes := r[:ruleEnd-1]
	stripped := prefixRunes
	for len(stripped) > 0 && unicode.IsSpace(stripped[0]) {
		stripped = stripped[1:]
	}
	newCaret := max(caretRune-ruleEnd, 0)

	if b.Kind == model.BlockBullet {
		if checked, ok := matchTodoPrefix(stripped); ok {
			b.Kind = model.BlockTodo
			b.Checked = checked
			b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
			b.Dirty = true
			b.CleanSource = ""
			s.blockMenu = nil
			return idx, newCaret, true
		}
		return 0, 0, false
	}

	rawPrefix := string(prefixRunes)
	if b.Kind == model.BlockQuote {
		if kind, ok := matchCalloutPrefix(rawPrefix); ok {
			b.Kind = model.BlockCallout
			b.Callout = kind
			b.QuoteDepth = 0
			b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
			b.Dirty = true
			b.CleanSource = ""
			return idx, newCaret, true
		}
		if addDepth, ok := matchQuotePrefixDepth(prefixRunes); ok {
			cur := max(b.QuoteDepth, 1)
			b.QuoteDepth = min(cur+addDepth, 6)
			b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
			b.Dirty = true
			b.CleanSource = ""
			return idx, newCaret, true
		}
		return 0, 0, false
	}

	if b.Kind != model.BlockParagraph && !b.Kind.IsHeading() {
		return 0, 0, false
	}

	if b.Kind == model.BlockParagraph && ruleEnd == len(r) && isDividerLine(prefixRunes) {
		s.insertDividerWithParagraph(idx, true)
		return s.focusedBlock, 0, true
	}

	// Headings: 1..6 '#' or '＃'
	if len(prefixRunes) >= 1 && len(prefixRunes) <= 6 {
		allHash := true
		for _, ch := range prefixRunes {
			if ch != '#' && ch != '＃' {
				allHash = false
				break
			}
		}
		if allHash {
			b.Kind = model.HeadingKind(len(prefixRunes))
			b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
			b.Dirty = true
			b.CleanSource = ""
			s.blockMenu = nil
			return idx, newCaret, true
		}
	}

	if b.Kind.IsHeading() {
		return 0, 0, false
	}

	if lang, ok := matchCodeFencePrefix(rawPrefix); ok {
		b.Kind = model.BlockCode
		b.Language = codepreview.CanonicalLanguage(lang)
		b.ShowSource = s.isCodeBlockPreviewable(b.Language, "")
		b.Code = string(r[ruleEnd:])
		b.Spans = nil
		b.Dirty = true
		b.CleanSource = ""
		s.blockMenu = nil
		s.detachRichInput(b.ID)
		return idx, newCaret, true
	}

	if kind, ok := matchCalloutPrefix(rawPrefix); ok {
		b.Kind = model.BlockCallout
		b.Callout = kind
		b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
		b.Dirty = true
		b.CleanSource = ""
		return idx, newCaret, true
	}

	listIndent := leadingListIndent(rawPrefix)
	// Ordered list: 1. / 1。 / 1、 / 1． / 1) / 1） / a. / i.
	if len(stripped) >= 2 {
		suf := stripped[len(stripped)-1]
		if suf == '.' || suf == '。' || suf == '、' || suf == '．' || suf == ')' || suf == '）' {
			body := string(stripped[:len(stripped)-1])
			if n, ok := parseFullOrHalfDigits(body); ok {
				b.Kind = model.BlockNumbered
				if listIndent > 0 {
					b.Indent = listIndent
				}
				if n > 1 {
					b.ListIndex = n
				} else {
					b.ListIndex = 0
				}
				b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
				b.Dirty = true
				b.CleanSource = ""
				return idx, newCaret, true
			}
			if body == "a" || body == "i" || body == "A" || body == "I" {
				b.Kind = model.BlockNumbered
				if listIndent > 0 {
					b.Indent = listIndent
				}
				b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
				b.Dirty = true
				b.CleanSource = ""
				return idx, newCaret, true
			}
		}
	}

	if len(stripped) == 1 && strings.ContainsRune("-+*•·・－＋＊", stripped[0]) {
		b.Kind = model.BlockBullet
		if listIndent > 0 {
			b.Indent = listIndent
		}
		b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
		// Support single-step `- [ ] task` / `- [x] task` commits (e.g. IME or paste-like typing).
		restRunes := r[ruleEnd:]
		for _, tokLen := range []int{2, 3} {
			if len(restRunes) > tokLen && (restRunes[tokLen] == ' ' || restRunes[tokLen] == '\u3000') {
				if checked, ok := matchTodoPrefix(restRunes[:tokLen]); ok {
					b.Kind = model.BlockTodo
					b.Checked = checked
					b.Spans = sliceSpans(b.Spans, tokLen+1, len(restRunes))
					newCaret = max(newCaret-(tokLen+1), 0)
					break
				}
			}
		}
		b.Dirty = true
		b.CleanSource = ""
		return idx, newCaret, true
	}

	if checked, ok := matchTodoPrefix(stripped); ok {
		b.Kind = model.BlockTodo
		b.Checked = checked
		if listIndent > 0 {
			b.Indent = listIndent
		}
		b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
		b.Dirty = true
		b.CleanSource = ""
		return idx, newCaret, true
	}

	if qDepth, ok := matchQuotePrefixDepth(prefixRunes); ok {
		b.Kind = model.BlockQuote
		b.QuoteDepth = qDepth
		b.Spans = sliceSpans(b.Spans, ruleEnd, len(r))
		b.Dirty = true
		b.CleanSource = ""
		return idx, newCaret, true
	}

	return 0, 0, false
}

func (s *Session) insertDividerWithParagraph(idx int, replace bool) {
	s.blockMenu = nil
	divider := model.Block{Kind: model.BlockDivider, Dirty: true}
	end := idx
	if replace {
		divider.ID = s.doc.Blocks[idx].ID
		s.detachRichInput(divider.ID)
		end++
	} else {
		divider.ID = model.NewBlockID()
	}
	paragraph := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}
	s.spliceBlocks(idx, end, []model.Block{divider, paragraph})
	if s.isBlockHiddenByFold(idx + 1) {
		// Reveal the inserted pair as a tail without opening the folded section.
		s.showHiddenTail(paragraph.ID)
		s.showHiddenTail(divider.ID)
	}
	s.FocusBlock(idx + 1)
	s.markDirty()
}

// --- Enter / Split / Backspace / Merge / First-Line Delete Arming ---

func (s *Session) handleEnterOnBlock(idx int, text string, caretRune int) bool {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	// If slash menu is open, Enter activates the selected item.
	if s.blockMenu != nil && s.blockMenu.Mode == menuSlash && s.blockMenu.BlockIdx == idx {
		if s.activateSlashMenu(ui.Services{}) {
			return true
		}
	}

	b := &s.doc.Blocks[idx]
	// Sync latest text before checking Enter rules.
	if b.Kind != model.BlockCode && b.Kind != model.BlockRawHTML && !b.PlainTextEquals(text) {
		b.Spans = spliceSpansByTextEdit(b.Spans, b.PlainText(), text)
		b.Dirty = true
		b.CleanSource = ""
	}

	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		return false // Let TextArea insert newline normally inside code blocks.
	}

	r := []rune(b.PlainText())
	caretRune = clampInt(caretRune, 0, len(r))
	s.clearAutoConvertState()

	// If Enter is pressed with an active intra-block selection, delete the selected range
	// first (keeping inline image spans indivisible) before splitting the block.
	pushedUndo := false
	if s.hasNonEmptySelection() {
		a, endPos := s.orderedSelection()
		if a.Block == idx && endPos.Block == idx && a.Offset < endPos.Offset {
			s.pushUndo()
			pushedUndo = true
			nextSpans, nextCaret := replaceSpanRange(b.Spans, a.Offset, endPos.Offset, nil)
			b.Spans = nextSpans
			b.Dirty = true
			b.CleanSource = ""
			r = []rune(b.PlainText())
			caretRune = clampInt(nextCaret, 0, len(r))
			s.selAnchor = Position{Block: idx, Offset: caretRune}
			s.selHead = s.selAnchor
		}
	}
	pushUndoOnce := func() {
		if !pushedUndo {
			s.pushUndo()
			pushedUndo = true
		}
	}

	// Auto-link bare URL right before caret when pressing Enter.
	if caretRune > 0 {
		if res := tryBareURLAutolinkBefore(b.Spans, r, caretRune); res.changed {
			pushUndoOnce()
			b.Spans = res.spans
			b.Dirty = true
			b.CleanSource = ""
		}
	}

	// Enter on fence / divider / callout / table / standalone image at end of paragraph.
	if caretRune == len(r) && !hasInlineImageSpan(b.Spans) {
		if (b.Kind == model.BlockParagraph || b.Kind == model.BlockQuote) && b.Callout == "" {
			if kind, ok := matchCalloutPrefix(b.PlainText()); ok {
				pushUndoOnce()
				b.Kind = model.BlockCallout
				b.Callout = kind
				b.QuoteDepth = 0
				b.Spans = nil
				b.Dirty = true
				b.CleanSource = ""
				s.selAnchor = Position{Block: idx, Offset: 0}
				s.selHead = s.selAnchor
				s.focusPending = true
				s.selSyncPending = true
				s.markDirty()
				return true
			}
		}
		if b.Kind == model.BlockParagraph {
			if alt, src, title, ok := matchStandaloneImageLine(b.PlainText()); ok {
				pushUndoOnce()
				s.convertParagraphToImageBlock(idx, alt, src, title)
				return true
			}
			if headerCells, ok := s.matchTableHeaderCells(b.Spans); ok {
				pushUndoOnce()
				s.convertParagraphToTableBlock(idx, headerCells)
				return true
			}
			if lang, ok := matchCodeFencePrefix(b.PlainText()); ok {
				pushUndoOnce()
				b.Kind = model.BlockCode
				b.Language = codepreview.CanonicalLanguage(lang)
				b.ShowSource = s.isCodeBlockPreviewable(b.Language, "")
				b.Code = ""
				b.Spans = nil
				b.Dirty = true
				b.CleanSource = ""
				s.blockMenu = nil
				s.detachRichInput(b.ID)
				s.selAnchor = Position{Block: idx, Offset: 0}
				s.selHead = s.selAnchor
				s.focusPending = true
				s.selSyncPending = true
				s.markDirty()
				return true
			}
			if isDividerLine(r) {
				pushUndoOnce()
				s.insertDividerWithParagraph(idx, true)
				return true
			}
		}
	}

	// Empty list or quote item: outdent or demote to paragraph instead of splitting.
	if len(r) == 0 && (b.Kind.IsList() || b.Kind == model.BlockQuote || b.Kind == model.BlockCallout) {
		if !pushedUndo {
			s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
		}
		if b.Kind.IsList() && b.Indent > 0 {
			b.Indent--
		} else {
			b.Kind = model.BlockParagraph
			b.Callout = ""
		}
		b.Dirty = true
		b.CleanSource = ""
		s.markDirty()
		return true
	}

	// Enter on a folded heading appends a visible paragraph after its hidden section while keeping the fold shut.
	if !s.minimal && s.isMarkdownNote() && !s.hasNonEmptySelection() && caretRune > 0 && b.Kind.IsHeading() && s.folded[b.ID] {
		return s.enterOnFoldedHeading(idx)
	}

	pushSplit := func(left, right model.BlockID) {
		if !pushedUndo {
			s.pushUndoSnapshot(s.captureSpliceUndo(idx, 1, left, right))
		}
	}
	// Keep the existing block's ID, annotations and metadata with its content.
	if !s.hasNonEmptySelection() && caretRune == 0 && len(r) > 0 && b.Kind != model.BlockQuote {
		blank := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}
		pushSplit(blank.ID, b.ID)
		if b.Kind.IsList() {
			blank.Kind = b.Kind
			blank.ListIndex, b.ListIndex = b.ListIndex, 0
			b.CleanSource = ""
			b.Dirty = true
		}
		if b.Kind.IsList() || b.Kind == model.BlockParagraph {
			blank.Indent = b.Indent
		}
		s.spliceTypingBlocks(idx, idx, blank)
		s.FocusBlock(idx + 1)
		s.markDirty()
		return true
	}
	if b.Kind == model.BlockQuote && len(r) > 0 && !s.hasNonEmptySelection() {
		if caretRune == len(r) && r[caretRune-1] == '\n' && !spanHasInlineImageAt(b.Spans, caretRune-1, caretRune) {
			blank := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}
			pushSplit(b.ID, blank.ID)
			b.Spans = sliceSpans(b.Spans, 0, caretRune-1)
			b.CleanSource = ""
			b.Dirty = true
			s.spliceTypingBlocks(idx+1, idx+1, blank)
			s.FocusBlock(idx + 1)
		} else {
			if !pushedUndo {
				s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
			}
			caretRune = snapSplitOutsideInlineImage(b.Spans, caretRune)
			b.Spans = spliceSpansByTextEdit(b.Spans, string(r), string(r[:caretRune])+"\n"+string(r[caretRune:]))
			b.Dirty = true
			b.CleanSource = ""
			s.FocusBlock(idx)
			s.selHead.Offset = caretRune + 1
			s.selAnchor = s.selHead
		}
		s.markDirty()
		return true
	}

	// Split block into [idx] and [idx+1].
	nextID := model.NewBlockID()
	pushSplit(b.ID, nextID)
	caretRune = snapSplitOutsideInlineImage(b.Spans, caretRune)
	leftSpans := sliceSpans(b.Spans, 0, caretRune)
	rightSpans := sliceSpans(b.Spans, caretRune, len(r))

	nextKind := model.BlockParagraph
	nextIndent := 0
	if b.Kind.IsList() {
		nextKind = b.Kind
		nextIndent = b.Indent
	} else if caretRune == 0 {
		// Enter at start of block keeps the block's kind on the lower block.
		nextKind = b.Kind
		nextIndent = b.Indent
		b.Kind = model.BlockParagraph
		b.Indent = 0
	}

	b.Spans = leftSpans
	b.Dirty = true
	b.CleanSource = ""

	newBlk := model.Block{
		ID:     nextID,
		Kind:   nextKind,
		Indent: nextIndent,
		Spans:  rightSpans,
		Dirty:  true,
	}
	s.spliceTypingBlocks(idx+1, idx+1, newBlk)
	s.focusedBlock = idx + 1
	s.selAnchor = Position{Block: idx + 1, Offset: 0}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
	return true
}

func (s *Session) handleShiftEnterOnBlock(idx int, text string, caretRune int) bool {
	if s.readOnly || s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	if s.blockMenu != nil && s.blockMenu.Mode == menuSlash && s.blockMenu.BlockIdx == idx {
		s.blockMenu = nil
	}

	b := &s.doc.Blocks[idx]
	switch b.Kind {
	case model.BlockCode, model.BlockRawHTML, model.BlockDivider, model.BlockImage, model.BlockTable:
		return false
	}

	if !b.PlainTextEquals(text) {
		b.Spans = spliceSpansByTextEdit(b.Spans, b.PlainText(), text)
		b.Dirty = true
		b.CleanSource = ""
	}

	r := []rune(b.PlainText())
	caretRune = clampInt(caretRune, 0, len(r))
	s.lastAutoConvert = nil
	s.firstLineDeleteArmed = false
	s.postEditCodeEdge = bui.RichCodeEdgeNone

	before, rev := *b, s.docRev
	pushedUndo := false
	pushUndoOnce := func() {
		if !pushedUndo {
			s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
			pushedUndo = true
		}
	}

	hadSel := false
	if s.hasNonEmptySelection() {
		a, endPos := s.orderedSelection()
		if a.Block == idx && endPos.Block == idx && a.Offset < endPos.Offset {
			pushUndoOnce()
			nextSpans, nextCaret := replaceSpanRange(b.Spans, a.Offset, endPos.Offset, nil)
			b.Spans = nextSpans
			b.Dirty = true
			b.CleanSource = ""
			r = []rune(b.PlainText())
			caretRune = clampInt(nextCaret, 0, len(r))
			hadSel = true
		}
	}

	codeEdge := bui.RichCodeEdgeNone
	if !hadSel {
		if st, ok := s.richInputs[b.ID]; ok && st != nil {
			codeEdge = st.CodeEdge()
		}
	}

	caretRune = snapSplitOutsideInlineImage(b.Spans, caretRune)
	r = []rune(b.PlainText())
	caretRune = clampInt(caretRune, 0, len(r))
	if caretRune > 0 {
		if res := tryBareURLAutolinkBefore(b.Spans, r, caretRune); res.changed {
			pushUndoOnce()
			b.Spans = res.spans
			b.Dirty = true
			b.CleanSource = ""
		}
	}

	oldText := b.PlainText()
	oldR := []rune(oldText)
	caretRune = clampInt(caretRune, 0, len(oldR))
	newText := string(oldR[:caretRune]) + "\n" + string(oldR[caretRune:])
	newCaret := caretRune + 1

	var clearMask model.Mark
	var clearBG bool
	var useRightBias bool
	if hadSel {
		s.nextInsertGuard = nil
		s.rightStyleBias = nil
	} else {
		clearMask, clearBG = s.consumeNextInsertGuard(b.ID, false, tableCellKey{}, caretRune, 1)
		useRightBias = s.consumeRightStyleBias(b.ID, false, tableCellKey{}, caretRune, 1)
	}

	pushUndoOnce()
	b.Spans = spliceSpansByTextEditWithEdge(b.Spans, oldText, newText, newCaret, codeEdge)
	if useRightBias {
		b.Spans = inheritRightSpanStyleOnInsert(b.Spans, caretRune, 1)
	}
	if clearMask != 0 || clearBG {
		b.Spans = s.applyNextInsertStyleClear(b.Spans, caretRune, 1, clearMask, clearBG)
	}
	b.Dirty = true
	b.CleanSource = ""

	s.focusedBlock = idx
	s.selAnchor = Position{Block: idx, Offset: newCaret}
	s.selHead = s.selAnchor
	if st, ok := s.richInputs[b.ID]; ok && st != nil {
		st.Sync(b.PlainText(), newCaret, newCaret)
	}
	s.focusPending = true
	s.selSyncPending = true
	s.multiSelFocusPending = false
	s.markDirty()
	s.reuseTextEditIndexes(idx, b, before, rev)
	return true
}

func (s *Session) handleShiftEnterOnTableCell(blockIdx, rIdx, cIdx int, blockID model.BlockID, text string, caretRune int) bool {
	if s.readOnly || s.doc == nil || blockIdx < 0 || blockIdx >= len(s.doc.Blocks) {
		return false
	}
	b := &s.doc.Blocks[blockIdx]
	if b.Kind != model.BlockTable || b.Table == nil || b.ID != blockID || rIdx < 0 || rIdx >= len(b.Table.Rows) || cIdx < 0 || cIdx >= len(b.Table.Rows[rIdx]) {
		return false
	}
	cell := &b.Table.Rows[rIdx][cIdx]
	if !cell.PlainTextEquals(text) {
		cell.Spans = spliceSpansByTextEdit(cell.Spans, cell.PlainText(), text)
		b.Dirty = true
		b.CleanSource = ""
	}

	r := []rune(cell.PlainText())
	caretRune = clampInt(caretRune, 0, len(r))
	s.lastAutoConvert = nil
	s.firstLineDeleteArmed = false
	s.postEditCodeEdge = bui.RichCodeEdgeNone

	key := tableCellKey{BlockID: b.ID, Row: rIdx, Col: cIdx}
	before, rev := *b, s.docRev
	pushedUndo := false
	pushUndoOnce := func() {
		if !pushedUndo {
			s.pushUndoSnapshot(s.captureLineUndo(blockIdx, key))
			pushedUndo = true
		}
	}

	base := tableCellStartOffset(b.Table, rIdx, cIdx)
	hadSel := false
	if s.hasNonEmptySelection() {
		a, endPos := s.orderedSelection()
		if a.Block == blockIdx && endPos.Block == blockIdx && a.Offset >= base && endPos.Offset <= base+len(r) && a.Offset < endPos.Offset {
			pushUndoOnce()
			nextSpans, nextCaret := replaceSpanRange(cell.Spans, a.Offset-base, endPos.Offset-base, nil)
			cell.Spans = nextSpans
			b.Dirty = true
			b.CleanSource = ""
			r = []rune(cell.PlainText())
			caretRune = clampInt(nextCaret, 0, len(r))
			hadSel = true
		}
	}

	codeEdge := bui.RichCodeEdgeNone
	if !hadSel {
		if st, ok := s.tableInputs[key]; ok && st != nil {
			codeEdge = st.CodeEdge()
		}
	}

	caretRune = snapSplitOutsideInlineImage(cell.Spans, caretRune)
	r = []rune(cell.PlainText())
	caretRune = clampInt(caretRune, 0, len(r))
	if caretRune > 0 {
		if res := tryBareURLAutolinkBefore(cell.Spans, r, caretRune); res.changed {
			pushUndoOnce()
			cell.Spans = res.spans
			b.Dirty = true
			b.CleanSource = ""
		}
	}

	oldText := cell.PlainText()
	oldR := []rune(oldText)
	caretRune = clampInt(caretRune, 0, len(oldR))
	newText := string(oldR[:caretRune]) + "\n" + string(oldR[caretRune:])
	newCaret := caretRune + 1

	var clearMask model.Mark
	var clearBG bool
	var useRightBias bool
	if hadSel {
		s.nextInsertGuard = nil
		s.rightStyleBias = nil
	} else {
		clearMask, clearBG = s.consumeNextInsertGuard(b.ID, true, key, caretRune, 1)
		useRightBias = s.consumeRightStyleBias(b.ID, true, key, caretRune, 1)
	}

	pushUndoOnce()
	cell.Spans = spliceSpansByTextEditWithEdge(cell.Spans, oldText, newText, newCaret, codeEdge)
	if useRightBias {
		cell.Spans = inheritRightSpanStyleOnInsert(cell.Spans, caretRune, 1)
	}
	if clearMask != 0 || clearBG {
		cell.Spans = s.applyNextInsertStyleClear(cell.Spans, caretRune, 1, clearMask, clearBG)
	}
	b.Dirty = true
	b.CleanSource = ""

	newBase := tableCellStartOffset(b.Table, rIdx, cIdx)
	s.focusedBlock = blockIdx
	s.tableActiveBlock = b.ID
	s.tableActiveRow = rIdx
	s.tableActiveCol = cIdx
	s.selAnchor = Position{Block: blockIdx, Offset: newBase + newCaret}
	s.selHead = s.selAnchor
	if st, ok := s.tableInputs[key]; ok && st != nil {
		st.Sync(cell.PlainText(), newCaret, newCaret)
	}
	s.focusPending = true
	s.selSyncPending = true
	s.multiSelFocusPending = false
	s.markDirty()
	s.reuseTextEditIndexes(blockIdx, b, before, rev)
	return true
}

func (s *Session) canArmFirstLineDelete() bool {
	if s.minimal || s.readOnly || !s.isMarkdownNote() || s.doc == nil || len(s.doc.Blocks) <= 1 {
		return false
	}
	if s.hasNonEmptySelection() {
		return false
	}
	return isPlainEmptyParagraph(&s.doc.Blocks[0])
}

func (s *Session) handleBackspaceOnBlock(idx int, text string, caretRune int) bool {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	b := &s.doc.Blocks[idx]
	// Only intercept when caret is collapsed at offset 0 (or empty block).
	if text != "" && caretRune > 0 {
		s.firstLineDeleteArmed = false
		return false
	}
	// If there is a non-empty selection inside the block, let normal delete happen.
	if s.selAnchor.Block == idx && s.selHead.Block == idx && s.selAnchor.Offset != s.selHead.Offset {
		s.firstLineDeleteArmed = false
		return false
	}

	// Code block at offset 0: demote if empty, else move to previous block.
	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		if text == "" {
			s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
			b.Kind = model.BlockParagraph
			b.Language = ""
			b.Code = ""
			b.Dirty = true
			b.CleanSource = ""
			s.markDirty()
			return true
		}
		if idx > 0 {
			s.FocusBlock(idx - 1)
			endOff := len([]rune(s.doc.Blocks[idx-1].PlainText()))
			s.selAnchor = Position{Block: idx - 1, Offset: endOff}
			s.selHead = s.selAnchor
			s.selSyncPending = true
			return true
		}
		return false
	}

	// Demote styled blocks / outdent lists and nested quotes first.
	if b.Kind == model.BlockQuote && b.QuoteDepth > 1 {
		s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
		b.QuoteDepth--
		b.Dirty = true
		b.CleanSource = ""
		s.markDirty()
		return true
	}
	if b.Kind.IsHeading() || b.Kind == model.BlockQuote || b.Kind == model.BlockCallout {
		s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
		b.Kind = model.BlockParagraph
		b.QuoteDepth = 0
		b.Callout = ""
		b.Dirty = true
		b.CleanSource = ""
		s.markDirty()
		return true
	}
	if b.Kind.IsList() {
		s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
		if b.Indent > 0 {
			b.Indent--
		} else {
			b.Kind = model.BlockParagraph
		}
		b.Dirty = true
		b.CleanSource = ""
		s.markDirty()
		return true
	}
	if b.Indent > 0 {
		s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
		b.Indent--
		b.Dirty = true
		b.CleanSource = ""
		s.markDirty()
		return true
	}

	// First block empty paragraph: two-step delete confirmation in full editor; direct delete in minimal mode.
	if idx == 0 {
		if s.minimal && !s.readOnly && s.isMarkdownNote() && len(s.doc.Blocks) > 1 && !s.hasNonEmptySelection() && isPlainEmptyParagraph(&s.doc.Blocks[0]) {
			s.pushUndo()
			s.spliceBlocks(0, 1, nil)
			s.focusedBlock = 0
			s.selAnchor = Position{Block: 0, Offset: 0}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.markDirty()
			return true
		}
		if s.canArmFirstLineDelete() {
			if s.firstLineDeleteArmed {
				return s.ConfirmFirstLineDelete()
			}
			s.firstLineDeleteArmed = true
			return true
		}
		return false
	}

	// Sync text if changed.
	if !b.PlainTextEquals(text) {
		b.Spans = spliceSpansByTextEdit(b.Spans, b.PlainText(), text)
	}
	if s.handleFoldGapBackspace(idx, b) {
		return true
	}
	prev := &s.doc.Blocks[idx-1]

	// Only inline blocks serialize merged spans.
	if !blockAcceptsInlineSuffix(prev.Kind) {
		if b.PlainTextEquals("") {
			s.pushUndoSnapshot(s.captureSpliceUndo(idx, 1))
			s.spliceTypingBlocks(idx, idx+1)
			s.FocusBlock(idx - 1)
			if prev.Kind == model.BlockTable || prev.Kind == model.BlockCode || prev.Kind == model.BlockRawHTML {
				s.selAnchor.Offset = len([]rune(s.doc.Blocks[idx-1].PlainText()))
				s.selHead = s.selAnchor
			}
			s.markDirty()
			return true
		}
		if prev.Kind == model.BlockRawHTML {
			return true
		}
		s.pushUndoSnapshot(s.captureLineUndo(idx, tableCellKey{}))
		return false
	}

	// Merge current block into prev.
	s.pushUndoSnapshot(s.captureSpliceUndo(idx-1, 2, prev.ID))
	prevLen := len([]rune(prev.PlainText()))
	var merged []model.Span
	merged = append(merged, prev.Spans...)
	merged = append(merged, b.Spans...)
	prev.Spans = normalizeSpans(merged)
	prev.Dirty = true
	prev.CleanSource = ""
	s.spliceTypingBlocks(idx, idx+1)
	s.focusedBlock = idx - 1
	s.selAnchor = Position{Block: idx - 1, Offset: prevLen}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
	return true
}

func (s *Session) ConfirmFirstLineDelete() bool {
	s.firstLineDeleteArmed = false
	if !s.canArmFirstLineDelete() {
		return false
	}
	s.pushUndo()
	s.spliceBlocks(0, 1, nil)
	s.focusedBlock = 0
	s.selAnchor = Position{Block: 0, Offset: 0}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
	return true
}

// Typing inserts one fresh block or removes one existing block. These
// callers keep no pointers into the shifted tail and never empty the doc.
func (s *Session) spliceTypingBlocks(start, end int, insert ...model.Block) {
	after := s.syncFoldTailsBeforeSplice(start, end, insert)
	s.doc.Blocks = slices.Replace(s.doc.Blocks, start, end, insert...)
	s.noteVirtSplice(start)
	if after != nil {
		after()
	}
}

func (s *Session) spliceBlocks(start, end int, insert []model.Block) {
	if s.doc == nil {
		return
	}
	s.expandTextUndo()
	afterSplice := s.syncFoldTailsBeforeSplice(start, end, insert)
	start = clampInt(start, 0, len(s.doc.Blocks))
	end = clampInt(end, start, len(s.doc.Blocks))
	next := make([]model.Block, 0, len(s.doc.Blocks)-(end-start)+len(insert))
	next = append(next, s.doc.Blocks[:start]...)
	next = append(next, insert...)
	next = append(next, s.doc.Blocks[end:]...)
	if len(next) == 0 {
		next = []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}}
	}
	s.doc.Blocks = next
	if afterSplice != nil {
		afterSplice()
	}
}

func (s *Session) ToggleTodo(idx int) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	if s.doc.Blocks[idx].Kind != model.BlockTodo {
		return
	}
	s.changeBlock(idx, func(b *model.Block) { b.Checked = !b.Checked })
}

func (s *Session) moveBlock(fromIdx, toIdx int) {
	if s.doc == nil || fromIdx < 0 || fromIdx >= len(s.doc.Blocks) || toIdx < 0 || toIdx >= len(s.doc.Blocks) || fromIdx == toIdx {
		return
	}
	if len(s.doc.Blocks) > 0 && isFrontmatterBlock(0, &s.doc.Blocks[0]) && (fromIdx == 0 || toIdx == 0) {
		return
	}
	s.pushUndo()
	blk := s.doc.Blocks[fromIdx]
	rest := make([]model.Block, 0, len(s.doc.Blocks)-1)
	rest = append(rest, s.doc.Blocks[:fromIdx]...)
	rest = append(rest, s.doc.Blocks[fromIdx+1:]...)
	out := make([]model.Block, 0, len(s.doc.Blocks))
	out = append(out, rest[:toIdx]...)
	out = append(out, blk)
	out = append(out, rest[toIdx:]...)
	s.doc.Blocks = out
	s.focusedBlock = toIdx
	s.focusPending = true
	s.markDirty()
}

func (s *Session) duplicateBlock(idx int) {
	if s.doc != nil && idx == 0 && len(s.doc.Blocks) > 0 && isFrontmatterBlock(0, &s.doc.Blocks[0]) {
		return
	}
	s.duplicateRange(idx, idx)
}

func (s *Session) deleteBlock(idx int) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	deletedID := s.doc.Blocks[idx].ID
	if s.imgResizeBlock == deletedID {
		s.imgResizeBlock = 0
	}
	if s.imagePopBlock == deletedID {
		s.imagePopBlock = 0
		s.imagePopKind = ""
	}
	if s.frameImageToolbarBlock == deletedID {
		s.frameImageToolbarBlock = 0
	}
	s.pushUndo()
	if len(s.doc.Blocks) == 1 {
		s.doc.Blocks[0] = model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}
	} else {
		s.spliceBlocks(idx, idx+1, nil)
	}
	s.FocusBlock(idx)
	s.markDirty()
}

// --- Slash Menu & Block Handle Menu ---

func allSlashItems() []blockMenuItem {
	return []blockMenuItem{
		{Kind: cmdAI, Label: theme.Tr("AI 写作", "AI write"), Keywords: "ai write polish xiezuo runse 写作 润色"},
		{Kind: cmdTurnH1, Label: theme.Tr("一级标题", "Heading 1"), Keywords: "h1 heading heading1 title biaoti 一级标题", Hint: "#"},
		{Kind: cmdTurnH2, Label: theme.Tr("二级标题", "Heading 2"), Keywords: "h2 heading heading2 biaoti 二级标题", Hint: "##"},
		{Kind: cmdTurnH3, Label: theme.Tr("三级标题", "Heading 3"), Keywords: "h3 heading heading3 biaoti 三级标题", Hint: "###"},
		{Kind: cmdTurnH4, Label: theme.Tr("四级标题", "Heading 4"), Keywords: "h4 heading heading4 biaoti 四级标题", Hint: "####"},
		{Kind: cmdTurnH5, Label: theme.Tr("五级标题", "Heading 5"), Keywords: "h5 heading heading5 biaoti 五级标题", Hint: "#####"},
		{Kind: cmdTurnH6, Label: theme.Tr("六级标题", "Heading 6"), Keywords: "h6 heading heading6 biaoti 六级标题", Hint: "######"},
		{Kind: cmdTable, Label: theme.Tr("表格", "Table"), Keywords: "table biaoge 表格"},
		{Separator: true},
		{Kind: cmdTurnBullet, Label: theme.Tr("无序列表", "Bulleted list"), Keywords: "bullet list ul wuxu liebiao 无序列表", Hint: "-"},
		{Kind: cmdTurnTodo, Label: theme.Tr("待办清单", "Checklist"), Keywords: "todo task check checklist checkbox daiban qingdan 待办清单", Hint: "[]"},
		{Kind: cmdCode, Label: theme.Tr("代码块", "Code Block"), Keywords: "code codeblock block daima 代码块", Hint: "```"},
		{Kind: cmdDivider, Label: theme.Tr("分隔线", "Divider"), Keywords: "divider hr line fengexian 分隔线", Hint: "---"},
		{Kind: cmdImage, Label: theme.Tr("图片", "Image"), Keywords: "image picture photo tupian 图片"},
		{Kind: cmdTurnNumbered, Label: theme.Tr("有序列表", "Numbered list"), Keywords: "number numbered ordered list ol youxu liebiao 有序列表", Hint: "1."},
		{Kind: cmdTurnQuote, Label: theme.Tr("引用", "Quote"), Keywords: "quote blockquote yinyong 引用", Hint: ">"},
		{Kind: cmdCallout, Label: theme.Tr("标注", "Callout"), Keywords: "callout note tip warning alert biaozhu 标注 提示", Hint: "[!note]"},
		{Separator: true},
		{Kind: cmdCodeMindMap, Label: theme.Tr("思维导图", "Mind map"), Keywords: "mindmap mind map siweidaotu naotu daotu 思维导图 脑图 导图", Hint: "```mindmap"},
		{Kind: cmdCodeMermaid, Label: theme.Tr("Mermaid 图表", "Mermaid diagram"), Keywords: "mermaid diagram flow chart tubiao liuchengtu 图表 流程图", Hint: "```mermaid"},
		{Kind: cmdCodeMath, Label: theme.Tr("数学公式", "Math formula"), Keywords: "math latex formula shuxue gongshi 数学公式", Hint: "$$"},
		{Kind: cmdCodeWeb, Label: theme.Tr("网页块", "Web Page"), Keywords: "web page url wangye wangzhi 网页 网页块 网址", Hint: "```web"},
	}
}

// turnCmdForKind is the handle-menu conversion that produces kind, if any.
func turnCmdForKind(kind model.BlockKind) (blockCmdKind, bool) {
	switch kind {
	case model.BlockParagraph:
		return cmdTurnParagraph, true
	case model.BlockHeading1, model.BlockHeading2, model.BlockHeading3, model.BlockHeading4, model.BlockHeading5, model.BlockHeading6:
		return cmdTurnH1 + blockCmdKind(kind-model.BlockHeading1), true
	case model.BlockBullet:
		return cmdTurnBullet, true
	case model.BlockNumbered:
		return cmdTurnNumbered, true
	case model.BlockTodo:
		return cmdTurnTodo, true
	case model.BlockQuote:
		return cmdTurnQuote, true
	case model.BlockCallout:
		return cmdCallout, true
	case model.BlockCode:
		return cmdCode, true
	}
	return 0, false
}

func appendCommonHandleItems(items []blockMenuItem, idx, count int, hasFrontmatter bool) []blockMenuItem {
	items = append(items, blockMenuItem{Kind: cmdDuplicate, Label: theme.Tr("复制块", "Duplicate"), Hint: formatShortcutDisplay("⌘D", "Ctrl+D")})
	minMoveIdx := 0
	if hasFrontmatter {
		minMoveIdx = 1
	}
	if idx > minMoveIdx {
		items = append(items, blockMenuItem{Kind: cmdMoveUp, Label: theme.Tr("上移", "Move up")})
	}
	if idx+1 < count {
		items = append(items, blockMenuItem{Kind: cmdMoveDown, Label: theme.Tr("下移", "Move down")})
	}
	items = append(items, blockMenuItem{Separator: true})
	items = append(items, blockMenuItem{Kind: cmdDelete, Label: theme.Tr("删除", "Delete"), Hint: formatShortcutDisplay("⌫", "Del"), Danger: true})
	return items
}

// allHandleMenuItems lists the handle menu of block idx, tailored to the block kind.
func allHandleMenuItems(idx, count int, hasFrontmatter bool, b *model.Block) []blockMenuItem {
	if hasFrontmatter && idx == 0 {
		return []blockMenuItem{
			{Kind: cmdDelete, Label: theme.Tr("删除", "Delete"), Hint: formatShortcutDisplay("⌫", "Del"), Danger: true},
		}
	}
	if b != nil {
		switch b.Kind {
		case model.BlockImage:
			var items []blockMenuItem
			if strings.TrimSpace(b.ImageSrc) != "" {
				items = append(items,
					blockMenuItem{Kind: cmdMediaFullscreen, Label: theme.Tr("全屏查看", "Fullscreen"), Hint: "F"},
					blockMenuItem{Kind: cmdOpenExternal, Label: theme.Tr("用默认程序打开", "Open externally")},
					blockMenuItem{Separator: true},
				)
			}
			curAlign := b.ImageAlign
			if curAlign == "" {
				curAlign = model.ImageAlignLeft
			}
			items = append(items,
				blockMenuItem{Kind: cmdAlignLeft, Label: theme.Tr("左对齐", "Align left"), Disabled: curAlign == model.ImageAlignLeft},
				blockMenuItem{Kind: cmdAlignCenter, Label: theme.Tr("居中对齐", "Align center"), Disabled: curAlign == model.ImageAlignCenter},
				blockMenuItem{Kind: cmdAlignRight, Label: theme.Tr("右对齐", "Align right"), Disabled: curAlign == model.ImageAlignRight},
				blockMenuItem{Separator: true},
			)
			return appendCommonHandleItems(items, idx, count, hasFrontmatter)
		case model.BlockTable:
			var items []blockMenuItem
			if b.Table != nil && len(b.Table.Rows) > 0 {
				hdrLbl := theme.Tr("隐藏表头行", "Hide header row")
				if b.Table.NoHeaderRow {
					hdrLbl = theme.Tr("显示表头行", "Show header row")
				}
				items = append(items,
					blockMenuItem{Kind: cmdTableToggleHeader, Label: hdrLbl},
					blockMenuItem{Separator: true},
				)
			}
			return appendCommonHandleItems(items, idx, count, hasFrontmatter)
		case model.BlockDivider, model.BlockRawHTML:
			return appendCommonHandleItems(nil, idx, count, hasFrontmatter)
		case model.BlockCode:
			canon := codepreview.CanonicalLanguage(b.Language)
			fields := strings.Fields(b.Language)
			if len(fields) > 0 && strings.EqualFold(strings.TrimSpace(fields[0]), "web") {
				items := []blockMenuItem{
					{Kind: cmdWebEditURL, Label: theme.Tr("编辑网址", "Edit URL")},
					{Kind: cmdWebRename, Label: theme.Tr("重命名", "Rename")},
					{Separator: true},
				}
				return appendCommonHandleItems(items, idx, count, hasFrontmatter)
			}
			if canon == "mindmap" {
				items := []blockMenuItem{
					{Kind: cmdMindMapToggleLayout, Label: theme.Tr("切换布局（右展/平衡）", "Toggle layout")},
					{Kind: cmdMindMapFullscreen, Label: theme.Tr("全屏查看", "Fullscreen")},
					{Kind: cmdMindMapExport, Label: theme.Tr("导出思维导图", "Export mind map")},
					{Separator: true},
				}
				return appendCommonHandleItems(items, idx, count, hasFrontmatter)
			}
			if codepreview.IsPreviewLanguage(canon) || strings.Contains(b.Code, "\n") {
				return appendCommonHandleItems(nil, idx, count, hasFrontmatter)
			}
		}
	}

	items := []blockMenuItem{
		{Kind: cmdTurnParagraph, Label: theme.Tr("正文", "Text"), Keywords: "text paragraph", Hint: formatShortcutDisplay("⌘⌥0", "Ctrl+Alt+0")},
		{Kind: cmdTurnH1, Label: theme.Tr("一级标题", "Heading 1"), Hint: formatShortcutDisplay("⌘⌥1", "Ctrl+Alt+1")},
		{Kind: cmdTurnH2, Label: theme.Tr("二级标题", "Heading 2"), Hint: formatShortcutDisplay("⌘⌥2", "Ctrl+Alt+2")},
		{Kind: cmdTurnH3, Label: theme.Tr("三级标题", "Heading 3"), Hint: formatShortcutDisplay("⌘⌥3", "Ctrl+Alt+3")},
		{Kind: cmdTurnH4, Label: theme.Tr("四级标题", "Heading 4")},
		{Kind: cmdTurnH5, Label: theme.Tr("五级标题", "Heading 5")},
		{Kind: cmdTurnH6, Label: theme.Tr("六级标题", "Heading 6")},
		{Kind: cmdTurnBullet, Label: theme.Tr("无序列表", "Bulleted list"), Hint: formatShortcutDisplay("⌘⌥5", "Ctrl+Alt+5")},
		{Kind: cmdTurnNumbered, Label: theme.Tr("有序列表", "Numbered list"), Hint: formatShortcutDisplay("⌘⌥6", "Ctrl+Alt+6")},
		{Kind: cmdTurnTodo, Label: theme.Tr("待办清单", "Checklist"), Hint: formatShortcutDisplay("⌘⌥4", "Ctrl+Alt+4")},
		{Kind: cmdTurnQuote, Label: theme.Tr("引用", "Quote"), Hint: formatShortcutDisplay("⌘⌥9", "Ctrl+Alt+9")},
		{Kind: cmdCallout, Label: theme.Tr("标注", "Callout")},
		{Kind: cmdCode, Label: theme.Tr("代码块", "Code Block"), Hint: formatShortcutDisplay("⌘⌥8", "Ctrl+Alt+8")},
		{Separator: true},
	}
	if b != nil {
		if cur, ok := turnCmdForKind(b.Kind); ok {
			for i := range items {
				if items[i].Kind == cur && !items[i].Separator {
					items[i].Disabled = true
					break
				}
			}
		}
	}
	return appendCommonHandleItems(items, idx, count, hasFrontmatter)
}

func (s *Session) slashMenuEntries() []blockMenuItem {
	if s.blockMenu == nil {
		return nil
	}
	if s.blockMenu.Mode == menuHandle {
		n := 0
		hasFM := false
		var blk *model.Block
		if s.doc != nil {
			n = len(s.doc.Blocks)
			hasFM = n > 0 && isFrontmatterBlock(0, &s.doc.Blocks[0])
			if bi := s.blockMenu.BlockIdx; bi >= 0 && bi < n {
				blk = &s.doc.Blocks[bi]
			}
		}
		items := allHandleMenuItems(s.blockMenu.BlockIdx, n, hasFM, blk)
		if s.embedLink(blk) != "" {
			label := theme.Tr("展开", "Expand")
			if st := s.fileEmbeds[blk.ID]; st != nil && st.open {
				label = theme.Tr("作为链接", "Show as link")
			}
			items = append([]blockMenuItem{{Kind: cmdEmbedToggle, Label: label}, {Kind: cmdEmbedTab, Label: theme.Tr("在标签页打开", "Open in tab")}, {Separator: true}}, items...)
		}
		return items
	}
	all := slices.DeleteFunc(allSlashItems(), func(it blockMenuItem) bool {
		if s.minimal {
			switch it.Kind {
			case cmdImage, cmdCodeMindMap, cmdCodeMermaid, cmdCodeMath:
				return true
			}
		}
		return s.aiDisabled && it.Kind == cmdAI
	})
	if exts := s.blockMenu.extensions; len(exts) != 0 {
		all = mergeSlashExtensions(all, exts)
	}
	all = trimMenuSeparators(all)
	q := strings.TrimSpace(s.blockMenu.Filter)
	if q == "" {
		return all
	}
	type scoredSlashItem struct {
		item  blockMenuItem
		score int
	}
	var scored []scoredSlashItem
	for _, it := range all {
		if it.Separator {
			continue
		}
		primary := make([]string, 0, 4)
		primary = append(primary, it.Label)
		if it.Keywords != "" {
			primary = append(primary, it.Keywords)
			primary = append(primary, strings.Fields(it.Keywords)...)
		}
		var secondary []string
		if it.Hint != "" {
			secondary = []string{it.Hint}
		}
		if sc, ok := fuzzy.Score(q, primary, secondary, false); ok {
			scored = append(scored, scoredSlashItem{item: it, score: sc})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})
	hits := make([]blockMenuItem, len(scored))
	for i, s := range scored {
		hits[i] = s.item
	}
	return hits
}

func trimMenuSeparators(items []blockMenuItem) []blockMenuItem {
	out := items[:0]
	for _, it := range items {
		if it.Separator {
			if len(out) == 0 || out[len(out)-1].Separator {
				continue
			}
		}
		out = append(out, it)
	}
	for len(out) > 0 && out[len(out)-1].Separator {
		out = out[:len(out)-1]
	}
	return out
}

func (s *Session) openSlashMenu(idx int, triggerRect ui.Rect) {
	s.blockMenu = &blockMenuState{
		BlockIdx:    idx,
		Mode:        menuSlash,
		ActiveIndex: 0,
		TriggerRect: triggerRect,
	}
	if s.SlashExtensions != nil && s.doc != nil && idx >= 0 && idx < len(s.doc.Blocks) && !s.readOnly && !s.IsCollabReadOnly() {
		s.blockMenu.slashBlock = s.doc.Blocks[idx].ID
		if s.SlashMenuRevision != nil {
			s.blockMenu.slashRevision = s.SlashMenuRevision()
			s.blockMenu.slashLanguage = theme.Language()
		}
		s.blockMenu.extensions = slices.Clone(s.SlashExtensions())
	}
	s.clampBlockMenuIndex()
}

func (s *Session) openHandleMenu(idx int, triggerRect ui.Rect) {
	s.blockMenu = &blockMenuState{
		BlockIdx:    idx,
		Mode:        menuHandle,
		ActiveIndex: -1,
		TriggerRect: triggerRect,
	}
}

func (s *Session) syncSlashMenuText(idx int, text string) {
	if s.blockMenu == nil || s.blockMenu.Mode != menuSlash || s.blockMenu.BlockIdx != idx {
		return
	}
	if text == "" {
		s.blockMenu = nil
		return
	}
	var filter string
	switch {
	case strings.HasPrefix(text, "//"):
		s.blockMenu = nil
		return
	case strings.HasPrefix(text, "/"):
		filter = strings.TrimPrefix(text, "/")
	case strings.HasPrefix(text, "、"):
		filter = strings.TrimPrefix(text, "、")
	default:
		s.blockMenu = nil
		return
	}
	s.blockMenu.slashText = text
	if s.blockMenu.Filter != filter {
		s.blockMenu.Filter = filter
		s.blockMenu.ActiveIndex = 0
		s.blockMenu.slashRestore = ""
		s.blockMenu.PointerActive = false
		s.blockMenu.Scroll.Y = 0
	}
	entries := s.slashMenuEntries()
	if len(entries) == 0 {
		s.blockMenu = nil
		return
	}
	s.clampBlockMenuIndex()
}

func (s *Session) clampBlockMenuIndex() {
	if s.blockMenu == nil {
		return
	}
	entries := s.slashMenuEntries()
	if len(entries) == 0 {
		s.blockMenu.ActiveIndex = 0
		return
	}
	idx := clampInt(s.blockMenu.ActiveIndex, 0, len(entries)-1)
	if entries[idx].Separator {
		for i, e := range entries {
			if !e.Separator {
				idx = i
				break
			}
		}
	}
	s.blockMenu.ActiveIndex = idx
}

func (s *Session) stepSlashMenu(down bool) bool {
	if s.blockMenu == nil {
		return false
	}
	entries := s.liveBlockMenuEntries()
	if len(entries) == 0 {
		return false
	}
	n := len(entries)
	cur := s.blockMenu.ActiveIndex
	if cur < 0 || cur >= n {
		if down {
			cur = -1
		} else {
			cur = n
		}
	}
	step := -1
	if down {
		step = 1
	}
	for tries := 0; tries < n; tries++ {
		cur = (cur + step + n) % n
		if !entries[cur].Separator && !entries[cur].Disabled {
			s.blockMenu.ActiveIndex = cur
			s.blockMenu.revealActive = true
			s.blockMenu.PointerActive = false
			return true
		}
	}
	return false
}

func (s *Session) activateSlashMenu(svc ui.Services) bool {
	if s.blockMenu == nil {
		return false
	}
	entries := s.liveBlockMenuEntries()
	// If a previously selected command disappeared, Enter must not run its
	// replacement or split the typed query. Arrow keys can select a new row.
	if s.blockMenu.Mode == menuSlash && !s.blockMenu.PointerActive && s.blockMenu.ActiveIndex < 0 {
		s.blockMenu = nil
		return true
	}
	if len(entries) == 0 || s.blockMenu.ActiveIndex < 0 || s.blockMenu.ActiveIndex >= len(entries) {
		return false
	}
	idx := s.blockMenu.ActiveIndex
	if entries[idx].Separator || entries[idx].Disabled {
		return false
	}
	if entries[idx].Kind == cmdExtension {
		s.executeSlashExtension(s.blockMenu, entries[idx].Extension.ID, s.blockMenu.TriggerRect)
		return true
	}
	s.executeBlockCmd(svc, s.blockMenu.BlockIdx, s.blockMenu.Mode, entries[idx].Kind)
	return true
}

func (s *Session) executeBlockCmd(svc ui.Services, idx int, mode blockMenuMode, cmd blockCmdKind) {
	s.blockMenu = nil
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	isSlashClear := mode == menuSlash && b.Kind == model.BlockParagraph &&
		(b.PlainText() == "" || strings.HasPrefix(b.PlainText(), "/") || strings.HasPrefix(b.PlainText(), "、"))

	switch cmd {
	case cmdEmbedToggle, cmdEmbedTab:
		if link := s.embedLink(b); link != "" {
			if cmd == cmdEmbedTab {
				s.openEmbedTab(svc, link)
			} else {
				s.toggleEmbed(b.ID, link)
			}
		}
		return
	case cmdMediaFullscreen:
		if b.Kind == model.BlockImage && strings.TrimSpace(b.ImageSrc) != "" {
			s.OpenMediaLightbox(b.ID)
		}
		return
	case cmdOpenExternal:
		if b.Kind == model.BlockImage && strings.TrimSpace(b.ImageSrc) != "" {
			s.PauseAllVideos()
			s.openMediaExternally(svc, b.ImageSrc)
		}
		return
	case cmdAlignLeft, cmdAlignCenter, cmdAlignRight:
		if b.Kind != model.BlockImage {
			return
		}
		align := model.ImageAlignLeft
		switch cmd {
		case cmdAlignCenter:
			align = model.ImageAlignCenter
		case cmdAlignRight:
			align = model.ImageAlignRight
		}
		if b.ImageAlign == align || (b.ImageAlign == "" && align == model.ImageAlignLeft) {
			return
		}
		s.changeBlock(idx, func(b *model.Block) { b.ImageAlign = align })
		return
	case cmdTableToggleHeader:
		if b.Kind == model.BlockTable {
			s.tableToggleHeaderRow(b.ID)
		}
		return
	case cmdMindMapToggleLayout:
		if b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mindmap" {
			st := s.mindMapState(b.ID)
			st.SyncSource(b.Code, s.effectiveMindMapConfig())
			st.ToggleLayout(s.mindMapCallbacks(nil, b.ID, s.readOnly))
		}
		return
	case cmdMindMapFullscreen:
		if b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mindmap" {
			st := s.mindMapState(b.ID)
			st.SetEditorBounds(s.editorRect)
			st.EnterFullscreen(s.mindMapCallbacks(nil, b.ID, s.readOnly))
		}
		return
	case cmdMindMapExport:
		if b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mindmap" {
			s.mindMapState(b.ID).OpenExportMenu()
		}
		return
	case cmdWebRename:
		if b.Kind == model.BlockCode {
			if _, ok := ParseWebSpec(b); ok {
				s.BeginWebRename(b.ID)
				s.FocusBlock(idx)
			}
		}
		return
	case cmdWebEditURL:
		if b.Kind == model.BlockCode {
			if spec, ok := ParseWebSpec(b); ok && s.OnWebBlockEditor != nil {
				s.OnWebBlockEditor(idx, spec)
				return
			}
			s.webEditing[b.ID] = true
			s.FocusBlock(idx)
		}
		return
	case cmdDuplicate:
		s.duplicateBlock(idx)
		return
	case cmdMoveUp:
		s.stepBlockRange(idx, idx, false)
		return
	case cmdMoveDown:
		s.stepBlockRange(idx, idx, true)
		return
	case cmdDelete:
		s.deleteBlock(idx)
		return
	case cmdAI:
		s.OpenInlineAIOnBlock(idx)
		return
	}

	s.pushUndo()
	if isSlashClear {
		b.Spans = nil
		b.Code = ""
		if st, ok := s.richInputs[b.ID]; ok && st != nil {
			st.Sync("", 0, 0)
		}
	}
	switch cmd {
	case cmdTurnParagraph:
		convertTextBlock(b, model.BlockParagraph)
		b.Callout = ""
	case cmdTurnH1, cmdTurnH2, cmdTurnH3, cmdTurnH4, cmdTurnH5, cmdTurnH6:
		convertTextBlock(b, model.HeadingKind(int(cmd-cmdTurnH1)+1))
	case cmdTurnBullet:
		convertTextBlock(b, model.BlockBullet)
	case cmdTurnNumbered:
		convertTextBlock(b, model.BlockNumbered)
	case cmdTurnTodo:
		convertTextBlock(b, model.BlockTodo)
	case cmdTurnQuote:
		convertTextBlock(b, model.BlockQuote)
		b.Callout = ""
	case cmdCallout:
		convertTextBlock(b, model.BlockCallout)
		b.Callout = model.CalloutNote
	case cmdCode:
		convertTextBlock(b, model.BlockCode)
	case cmdCodeMermaid:
		b.Kind = model.BlockCode
		b.Language = "mermaid"
		b.ShowSource = true
		b.Code = "flowchart LR\n  A[Start] --> B[End]"
		b.Spans = nil
	case cmdCodeMindMap:
		b.Kind = model.BlockCode
		b.Language = "mindmap"
		b.ShowSource = false
		b.Code = theme.Tr(
			"# 中心主题\n- 分支一\n  - [x] 已完成任务\n  - [ ] 待办任务\n- 分支二\n  - 子主题 A\n  - 子主题 B",
			"# Central Topic\n- Branch 1\n  - [x] Done task\n  - [ ] Todo task\n- Branch 2\n  - Subtopic A\n  - Subtopic B",
		)
		b.Spans = nil
	case cmdCodeMath:
		b.Kind = model.BlockCode
		b.Language = "latex"
		b.ShowSource = true
		b.Code = `E = mc^2`
		b.Spans = nil
	case cmdCodeWeb:
		if s.OnWebBlockPicker != nil {
			s.OnWebBlockPicker(idx)
			return
		}
		b.Kind = model.BlockCode
		b.Language = "web"
		b.ShowSource = false
		b.Code = ""
		b.Spans = nil
		s.webEditing[b.ID] = true
		s.FocusBlock(idx)
	case cmdTable:
		tbl := &model.TableData{
			Aligns: []model.ColAlign{model.ColAlignNone, model.ColAlignNone, model.ColAlignNone},
			Rows: [][]model.TableCell{
				{{}, {}, {}},
				{{}, {}, {}},
				{{}, {}, {}},
			},
		}
		nb := model.Block{ID: model.NewBlockID(), Kind: model.BlockTable, Table: tbl, Dirty: true}
		if isSlashClear {
			nb.ID = b.ID
			s.doc.Blocks[idx] = nb
		} else {
			s.spliceBlocks(idx+1, idx+1, []model.Block{nb})
			idx++
		}
		s.tableActiveBlock = nb.ID
		s.tableActiveRow = 0
		s.tableActiveCol = 0
	case cmdDivider:
		if !isSlashClear {
			if b.Kind.IsHeading() && s.folded[b.ID] {
				idx = s.foldSectionEnd(idx)
			} else {
				idx++
			}
		}
		s.insertDividerWithParagraph(idx, isSlashClear)
		return
	case cmdImage:
		img := model.Block{
			ID: model.NewBlockID(), Kind: model.BlockImage, ImageAlign: model.ImageAlignCenter, ImageWidth: 100, Dirty: true,
		}
		if isSlashClear {
			img.ID = b.ID
			delete(s.richInputs, b.ID)
			s.doc.Blocks[idx] = img
		} else {
			s.spliceBlocks(idx+1, idx+1, []model.Block{img})
			idx++
		}
	}
	b = &s.doc.Blocks[clampInt(idx, 0, len(s.doc.Blocks)-1)]
	b.Dirty = true
	b.CleanSource = ""
	s.focusedBlock = clampInt(idx, 0, len(s.doc.Blocks)-1)
	rlen := len([]rune(b.PlainText()))
	s.selAnchor = Position{Block: s.focusedBlock, Offset: rlen}
	s.selHead = s.selAnchor
	if s.needsDetachedSelectionFocus() {
		s.multiSelFocusPending = true
		s.focusPending = false
		s.selSyncPending = false
	} else {
		s.multiSelFocusPending = false
		s.focusPending = true
		s.selSyncPending = true
	}
	s.markDirty()
	if cmd == cmdImage {
		s.RequestPickImages(b.ID, true)
	}
}

// --- Find ---

// findToggleGuard swallows a second trigger of the same key press (menu
// accelerator + in-window shortcut) and key auto-repeat while held.
const findToggleGuard = 250 * time.Millisecond

// ToggleFind is the find shortcut: open (seeding the query from selected text),
// or close when already open and there is no new selection to search for.
func (s *Session) ToggleFind() {
	now := time.Now()
	if !s.findToggleAt.IsZero() && now.Sub(s.findToggleAt) < findToggleGuard {
		s.findToggleAt = now
		return
	}
	s.findToggleAt = now
	if s.findOpen {
		if seed := s.findSeedFromSelection(); seed == "" || strings.EqualFold(seed, s.findQuery) {
			s.CloseFind()
			s.findToggleAt = now // Still guard a duplicate accelerator from this key press.
			return
		}
	}
	s.OpenFind()
}

// findSeedFromSelection returns the selected single-line text usable as a query.
func (s *Session) findSeedFromSelection() string {
	if s.doc == nil || !s.hasNonEmptySelection() {
		return ""
	}
	a, b := s.orderedSelection()
	if a.Block != b.Block || a.Block < 0 || a.Block >= len(s.doc.Blocks) {
		return ""
	}
	r := []rune(s.doc.Blocks[a.Block].PlainText())
	lo, hi := clampInt(a.Offset, 0, len(r)), clampInt(b.Offset, 0, len(r))
	if hi <= lo || hi-lo > 200 {
		return ""
	}
	part := string(r[lo:hi])
	if strings.ContainsAny(part, "\n\t") {
		return ""
	}
	return part
}

// OpenFind shows the find controls. It never changes the document layout.
func (s *Session) OpenFind() {
	s.findOpen = true
	s.findFocusPending = true
	s.blockMenu = nil
	if !s.toolbarInputOpen() {
		s.toolbarPop = ""
	}
	if seed := s.findSeedFromSelection(); seed != "" {
		s.findQuery = seed
	}
	s.recomputeFind(true)
}

// OpenFindReplace also expands the replace row.
func (s *Session) OpenFindReplace() {
	s.OpenFind()
	if s.readOnly {
		return
	}
	s.findReplaceOpen = true
	if s.findQuery != "" {
		s.findReplaceFocusPending = true
		s.findFocusPending = false
	}
}

func (s *Session) CloseFind() {
	if !s.findOpen {
		return
	}
	s.findOpen = false
	s.findPlain = nil
	if cap(s.findMatches) > 4096 && len(s.findMatches) < cap(s.findMatches)/4 {
		s.findMatches = slices.Clone(s.findMatches)
	}
	s.findReplaceOpen = false
	// Escape and the close button end the previous shortcut gesture.
	s.findToggleAt = time.Time{}
	s.findFocusPending, s.findReplaceFocusPending = false, false
	s.findCompose, s.findComposing = "", false
	delete(s.overlayPanelRects, "find-bar")
	if s.resumeDraftAfterFind() {
		return
	}
	s.selAnchor = s.selHead
	s.focusPending = true
	s.focusPreventScroll = true
}

// findMatchReplaceable reports whether a match lies in plain editable text.
func (s *Session) findMatchReplaceable(m findMatch) bool {
	if s.readOnly || s.doc == nil || m.BlockIdx < 0 || m.BlockIdx >= len(s.doc.Blocks) {
		return false
	}
	b := &s.doc.Blocks[m.BlockIdx]
	switch b.Kind {
	case model.BlockCode, model.BlockRawHTML:
		return true
	case model.BlockTable, model.BlockImage, model.BlockDivider:
		return false
	}
	for _, sp := range sliceSpans(b.Spans, m.StartRune, m.EndRune) {
		if sp.ImageSrc != "" {
			return false
		}
	}
	return true
}

// replaceFindMatchText swaps one match for repl, keeping the match's inline style.
// Callers own undo and markDirty.
func replaceFindMatchText(b *model.Block, m findMatch, repl string) {
	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		runes := []rune(b.Code)
		lo := clampInt(m.StartRune, 0, len(runes))
		hi := clampInt(m.EndRune, lo, len(runes))
		b.SetText(string(runes[:lo]) + repl + string(runes[hi:]))
		return
	}
	var ins []model.Span
	if repl != "" {
		sp := model.Span{}
		if seg := sliceSpans(b.Spans, m.StartRune, m.EndRune); len(seg) > 0 {
			sp = seg[0]
		}
		sp.Text = repl
		ins = []model.Span{sp}
	}
	b.Spans, _ = replaceSpanRange(b.Spans, m.StartRune, m.EndRune, ins)
	b.Dirty = true
	b.CleanSource = ""
}

// ReplaceCurrentFind replaces the active match and moves on to the next one.
func (s *Session) ReplaceCurrentFind() {
	s.recomputeFind(false)
	if len(s.findMatches) == 0 {
		return
	}
	m := s.findMatches[s.findCurrent]
	if !s.findMatchReplaceable(m) {
		s.FindNext()
		return
	}
	s.changeBlock(m.BlockIdx, func(b *model.Block) {
		replaceFindMatchText(b, m, s.findReplace)
	})
	s.refreshFindMatches()
	if len(s.findMatches) == 0 {
		s.findCurrent = 0
		s.selAnchor = Position{Block: m.BlockIdx, Offset: m.StartRune + utf8.RuneCountInString(s.findReplace)}
		s.selHead = s.selAnchor
		s.selSyncPending = true
		return
	}
	after := m.StartRune + utf8.RuneCountInString(s.findReplace)
	next := sort.Search(len(s.findMatches), func(i int) bool {
		x := s.findMatches[i]
		return x.BlockIdx > m.BlockIdx || (x.BlockIdx == m.BlockIdx && x.StartRune >= after)
	})
	if next == len(s.findMatches) {
		next = 0
	}
	s.findCurrent = next
	s.gotoCurrentFindMatch()
}

// findRewriter consumes sorted non-overlapping matches across styled spans.
// Only the first span writes the replacement. A match ending in another
// span leaves that span's suffix and its original style intact.
type findRewriter struct {
	matches   []findMatch
	repl      string
	pos, skip int
}

func (w *findRewriter) overlaps(end int) bool {
	return w.pos < w.skip || (len(w.matches) > 0 && w.matches[0].StartRune < end)
}

func (w *findRewriter) rewrite(text string) string {
	end := w.pos + utf8.RuneCountInString(text)
	if !w.overlaps(end) {
		w.pos = end
		return text
	}
	var out strings.Builder
	start := 0
	for i := range text {
		if w.pos == w.skip {
			start = i
		}
		if len(w.matches) > 0 && w.pos == w.matches[0].StartRune {
			out.WriteString(text[start:i])
			out.WriteString(w.repl)
			w.skip = w.matches[0].EndRune
			w.matches = w.matches[1:]
		}
		w.pos++
	}
	if w.pos > w.skip {
		out.WriteString(text[start:])
	}
	return out.String()
}

// Keep the individual replacement path for matches touching images, malformed
// input, or overlapping highlights from a read-only search preview.
func rewriteFindBlock(b *model.Block, matches []findMatch, repl string) (model.Block, bool) {
	prev := 0
	for _, m := range matches {
		if m.StartRune < prev || m.StartRune >= m.EndRune {
			return model.Block{}, false
		}
		prev = m.EndRune
	}
	w := findRewriter{matches: matches, repl: repl}
	next := *b
	switch b.Kind {
	case model.BlockCode, model.BlockRawHTML:
		if !utf8.ValidString(b.Code) {
			return model.Block{}, false
		}
		next.Code = w.rewrite(b.Code)
	case model.BlockTable, model.BlockImage, model.BlockDivider:
		return model.Block{}, false
	default:
		for i := range b.Spans {
			sp := &b.Spans[i]
			if !utf8.ValidString(sp.Text) || (sp.ImageSrc == "" && (sp.ImageTitle != "" || sp.ImageAltEmpty)) {
				return model.Block{}, false
			}
		}
		out := make([]model.Span, 0, len(b.Spans))
		for _, sp := range b.Spans {
			if sp.ImageSrc != "" {
				// Alt text occupies search offsets but is never editable.
				end := w.pos + utf8.RuneCountInString(sp.Text)
				if sp.Text == "" || w.overlaps(end) {
					return model.Block{}, false
				}
				w.pos = end
				out = append(out, sp)
				continue
			}
			sp.Text = w.rewrite(sp.Text)
			if sp.Text != "" {
				out = append(out, sp)
			}
		}
		next.Spans = normalizeOwnedSpans(out)
	}
	next.Dirty = true
	next.CleanSource = ""
	return next, len(w.matches) == 0 && w.skip <= w.pos
}

// ReplaceAllFind replaces every editable match in one undo step.
func (s *Session) ReplaceAllFind() int {
	s.recomputeFind(false)
	matches := s.findMatches
	if s.readOnly || s.doc == nil || len(matches) == 0 {
		return 0
	}
	n := 0
	single := matches[0].BlockIdx == matches[len(matches)-1].BlockIdx
	var before model.Block
	rev := s.docRev
	save := func(idx int) {
		if n > 0 {
			return
		}
		if single {
			before = s.doc.Blocks[idx]
			s.pushUndoSnapshot(s.captureBlockUndo(idx, tableCellKey{}))
		} else {
			s.pushUndo()
		}
	}
	valid := utf8.ValidString(s.findReplace)
	for end := len(matches); end > 0; {
		i := end - 1
		idx := matches[i].BlockIdx
		for i > 0 && matches[i-1].BlockIdx == idx {
			i--
		}
		group := matches[i:end]
		end = i
		if idx < 0 || idx >= len(s.doc.Blocks) {
			continue
		}
		if valid {
			if next, ok := rewriteFindBlock(&s.doc.Blocks[idx], group, s.findReplace); ok {
				save(idx)
				s.doc.Blocks[idx] = next
				n += len(group)
				continue
			}
		}
		for j := len(group) - 1; j >= 0; j-- {
			m := group[j]
			if !s.findMatchReplaceable(m) {
				continue
			}
			save(idx)
			replaceFindMatchText(&s.doc.Blocks[idx], m, s.findReplace)
			n++
		}
	}
	if n == 0 {
		return 0
	}
	s.markDirty()
	if single {
		idx := matches[0].BlockIdx
		s.reuseTextEditIndexes(idx, &s.doc.Blocks[idx], before, rev)
	}
	s.refreshFindMatches()
	s.findCurrent = 0
	return n
}

func (s *Session) SetFindQuery(q string) {
	s.findQuery = q
	s.recomputeFind(true)
}

func (s *Session) FindNext() {
	s.recomputeFind(false)
	if len(s.findMatches) == 0 {
		return
	}
	s.findCurrent = (s.findCurrent + 1) % len(s.findMatches)
	s.gotoCurrentFindMatch()
}

func (s *Session) FindPrev() {
	s.recomputeFind(false)
	if len(s.findMatches) == 0 {
		return
	}
	s.findCurrent = (s.findCurrent - 1 + len(s.findMatches)) % len(s.findMatches)
	s.gotoCurrentFindMatch()
}

func (s *Session) recomputeFind(jump bool) {
	if s.findMatchesRev != s.docRev || s.findMatchesQuery != s.findQuery {
		s.refreshFindMatches()
	}
	if len(s.findMatches) == 0 {
		s.findCurrent = 0
		return
	}
	if jump {
		cur := s.selHead
		best := sort.Search(len(s.findMatches), func(i int) bool {
			m := s.findMatches[i]
			return m.BlockIdx > cur.Block || (m.BlockIdx == cur.Block && m.StartRune >= cur.Offset)
		})
		if best == len(s.findMatches) {
			best = 0
		}
		s.findCurrent = best
		s.gotoCurrentFindMatch()
	} else if s.findCurrent >= len(s.findMatches) {
		s.findCurrent = 0
	}
}

// An ASCII query has always used ASCII folding only. A Han query with
// digits and separators needs no case conversion, even in mixed text.
func literalFindQuery(needle string) bool {
	for _, r := range needle {
		switch {
		case r >= 'a' && r <= 'z':
			return false
		case r < utf8.RuneSelf, r >= 0x4e00 && r <= 0x9fff, r >= 0x3000 && r <= 0x303f:
			continue
		default:
			return false
		}
	}
	return true
}

func fillFindPlain(plain []string, blocks []model.Block) {
	// Batch short rich paragraphs into immutable chunks. This avoids a
	// separate allocation per run and keeps plain paragraphs zero-copy.
	var buf strings.Builder
	for i := range blocks {
		b := &blocks[i]
		if len(blocks) < 512 || b.Kind > model.BlockCallout || len(b.Spans) <= 1 {
			plain[i] = b.PlainText()
			continue
		}
		if buf.Len() >= 32*1024-512 {
			buf.Reset()
		}
		if buf.Cap() == 0 {
			buf.Grow(32 * 1024)
		}
		begin := buf.Len()
		for j := range b.Spans {
			buf.WriteString(b.Spans[j].Text)
		}
		plain[i] = buf.String()[begin:]
	}
}

func (s *Session) refreshFindMatches() {
	s.findMatchesRev = s.docRev
	s.findMatchesQuery = s.findQuery
	if s.findQuery == "" || s.doc == nil {
		s.findMatches = nil
		return
	}

	needle := strings.ToLower(s.findQuery)
	needleRunes := utf8.RuneCountInString(needle)
	literal := literalFindQuery(needle)
	asciiFold := !literal && len(needle) == needleRunes
	// Only keep flattened text while the find bar is open. Each text
	// mutation discards the snapshot in bumpDocRev, including undo.
	blocks := s.doc.Blocks
	pattern := findPattern{needle: needle, runes: needleRunes, literal: literal, asciiFold: asciiFold}
	if !s.hasVisibleFindBar() {
		s.findPlain = nil
	} else {
		workers := blockScanWorkers(len(blocks))
		if len(s.findPlain) != len(blocks) {
			plain := make([]string, len(blocks))
			if workers == 1 {
				fillFindPlain(plain, blocks)
			} else {
				runBlockBatches(len(plain), workers, func(_, start, end int) {
					fillFindPlain(plain[start:end], blocks[start:end])
				})
			}
			s.findPlain = plain
		}
		if workers > 1 {
			s.findMatches = pattern.scanLarge(s.findMatches, s.findPlain, workers)
			return
		}
	}
	s.findMatches = pattern.scan(s.findMatches[:0], s.findPlain, blocks, 0)
}

type findPattern struct {
	needle             string
	runes              int
	literal, asciiFold bool
}

const (
	maxBlockWorkers = 4
	findSampleSize  = 64
)

func blockScanWorkers(n int) int {
	const batch = 16 * 1024
	if n < 2*batch {
		return 1
	}
	return min(maxBlockWorkers, runtime.GOMAXPROCS(0), n/batch)
}

func runBlockBatches(n, workers int, scan func(i, start, end int)) {
	var group sync.WaitGroup
	for i := 1; i < workers; i++ {
		group.Go(func() { scan(i, n*i/workers, n*(i+1)/workers) })
	}
	scan(0, 0, n/workers)
	group.Wait()
}

func estimateFindMatches(n, hits int) int {
	if hits < findSampleSize/2 {
		return 0
	}
	return min(n*min(2, (hits+findSampleSize-1)/findSampleSize), 256*1024)
}

// Split only the immutable text snapshot. Keep complete blocks together,
// including the contents of each table, and publish results in block order.
func (p findPattern) scanLarge(old []findMatch, plain []string, workers int) []findMatch {
	// Reserve space for frequent matches once across all workers. Limit
	// sample bytes so a long block never gets scanned twice.
	if cap(old) == 0 {
		limit := 0
		for limit < findSampleSize && len(plain[limit]) <= 128 {
			limit++
		}
		hits := len(p.scan(nil, plain[:limit], nil, 0))
		old = make([]findMatch, 0, estimateFindMatches(len(plain), hits))
	}
	var parts [maxBlockWorkers][]findMatch
	var edges [maxBlockWorkers + 1]int
	// A related query often hits the same regions. For sparse results
	// divide the spare capacity evenly instead of predicting the next hit.
	for i := 1; i < workers; i++ {
		edges[i] = cap(old) * i / workers
		if len(old) >= cap(old)/2 {
			at := len(plain) * i / workers
			prev := sort.Search(len(old), func(j int) bool { return old[j].BlockIdx >= at })
			edges[i] = prev + (cap(old)-len(old))*i/workers
		}
	}
	edges[workers] = cap(old)
	runBlockBatches(len(plain), workers, func(i, start, end int) {
		// Cap the slice at the next worker's boundary, so a dense
		// result can grow only into a separate allocation.
		buf := old[edges[i]:edges[i]:edges[i+1]]
		parts[i] = p.scan(buf, plain[start:end], nil, start)
	})
	// Compact in place only if no prefix can overwrite an unread part.
	total, fits := 0, true
	for i, part := range parts[:workers] {
		total += len(part)
		fits = fits && total <= edges[i+1]
	}
	out := old[:0]
	if !fits {
		out = make([]findMatch, 0, total)
	}
	for _, part := range parts[:workers] {
		out = append(out, part...)
	}
	return out
}

func (p findPattern) scan(matches []findMatch, plain []string, blocks []model.Block, base int) []findMatch {
	n := len(plain)
	if plain == nil {
		n = len(blocks)
	}
	for idx := range n {
		var hay string
		if plain != nil {
			hay = plain[idx]
		} else {
			hay = blocks[idx].PlainText()
		}
		if idx == findSampleSize {
			// Avoid repeatedly copying a growing hit list on large notes.
			estimate := estimateFindMatches(n, len(matches))
			matches = slices.Grow(matches, max(estimate-len(matches), 0))
		}
		if p.asciiFold {
			matches = appendASCIIFindMatches(matches, base+idx, hay, p.needle)
			continue
		}
		if !p.literal {
			hay = strings.ToLower(hay)
		}
		runeOffset := 0
		for {
			match := strings.Index(hay, p.needle)
			if match < 0 {
				break
			}
			// Lowercasing maps one rune to one rune, even when its byte width changes.
			start := runeOffset + utf8.RuneCountInString(hay[:match])
			runeOffset = start + p.runes
			matches = append(matches, findMatch{BlockIdx: base + idx, StartRune: start, EndRune: runeOffset})
			hay = hay[match+len(p.needle):]
		}
	}
	return matches
}

func appendASCIIFindMatches(matches []findMatch, idx int, plain, needle string) []findMatch {
	firstLo := needle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	// Keep each case's next occurrence. Repeated lowercase letters must
	// not rescan the whole remaining string for an absent uppercase one.
	limit := len(plain) - len(needle)
	next := func(pos int, c byte) int {
		if rel := strings.IndexByte(plain[pos:limit+1], c); rel >= 0 {
			return pos + rel
		}
		return limit + 1
	}
	lo, hi := -1, -1
	if firstLo == firstHi {
		hi = limit + 1
	}
	lastByte, lastRune := 0, 0
	for pos := 0; pos <= limit; {
		if lo < pos {
			lo = next(pos, firstLo)
		}
		if hi < pos {
			hi = next(pos, firstHi)
		}
		cand := min(lo, hi)
		if cand > limit {
			break
		}
		matched := true
		for j := 1; j < len(needle); j++ {
			hc := plain[cand+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 'a' - 'A'
			}
			if hc != needle[j] {
				matched = false
				break
			}
		}
		if !matched {
			pos = cand + 1
			continue
		}
		start := lastRune + utf8.RuneCountInString(plain[lastByte:cand])
		lastRune = start + len(needle)
		matches = append(matches, findMatch{BlockIdx: idx, StartRune: start, EndRune: lastRune})
		lastByte = cand + len(needle)
		pos = lastByte
	}
	return matches
}

// Matches are ordered by block and end offset. The first possible overlap
// either ends after offset in blockIdx or belongs to a later block.
func (s *Session) firstFindMatchEndingAfter(blockIdx, offset int) int {
	return sort.Search(len(s.findMatches), func(i int) bool {
		m := s.findMatches[i]
		return m.BlockIdx > blockIdx || (m.BlockIdx == blockIdx && m.EndRune > offset)
	})
}

func (s *Session) findMatchesForBlock(blockIdx int) ([]findMatch, int) {
	if !s.findOpen {
		return nil, 0
	}
	first := s.firstFindMatchEndingAfter(blockIdx, 0)
	if first == len(s.findMatches) || s.findMatches[first].BlockIdx != blockIdx {
		return nil, 0
	}
	last := s.firstFindMatchEndingAfter(blockIdx+1, 0)
	return s.findMatches[first:last], first
}

func (s *Session) gotoCurrentFindMatch() {
	if s.findCurrent < 0 || s.findCurrent >= len(s.findMatches) {
		return
	}
	m := s.findMatches[s.findCurrent]
	if s.doc != nil && m.BlockIdx >= 0 && m.BlockIdx < len(s.doc.Blocks) {
		b := &s.doc.Blocks[m.BlockIdx]
		if b.Kind == model.BlockCode && !b.ShowSource {
			canon := codepreview.CanonicalLanguage(b.Language)
			if s.isCodeBlockPreviewable(canon, b.Code) {
				b.ShowSource = true
				s.virtIndex = nil
			}
		}
	}
	s.jumpToFindMatch(m)
	s.focusedBlock = m.BlockIdx
	s.selAnchor = Position{Block: m.BlockIdx, Offset: m.StartRune}
	s.selHead = Position{Block: m.BlockIdx, Offset: m.EndRune}
	s.selSyncPending = true
}

// --- Outline ---

func (s *Session) Outline() []model.OutlineItem {
	if s.doc == nil {
		return nil
	}
	if s.docRev != 0 && s.outlineRev == s.docRev && s.outlineLen == len(s.doc.Blocks) {
		return s.outlineCache
	}
	blocks := s.doc.Blocks
	workers := blockScanWorkers(len(blocks))
	var items []model.OutlineItem
	if workers > 1 {
		items = largeOutline(blocks, workers)
	} else {
		items = appendHeadings(nil, blocks, 0)
	}
	s.outlineRev = s.docRev
	s.outlineLen = len(s.doc.Blocks)
	s.outlineCache = items
	return items
}

func (s *Session) ensureBlockUnfolded(idx int) {
	if s.doc == nil || idx <= 0 || idx >= len(s.doc.Blocks) {
		return
	}
	bLevel := 99
	if s.doc.Blocks[idx].Kind.IsHeading() {
		bLevel = s.doc.Blocks[idx].Kind.HeadingLevel()
	}
	changed := false
	for i := idx - 1; i >= 0; i-- {
		prev := &s.doc.Blocks[i]
		if prev.Kind.IsHeading() {
			lvl := prev.Kind.HeadingLevel()
			if lvl < bLevel {
				if s.folded[prev.ID] {
					changed = true
				}
				delete(s.folded, prev.ID)
				delete(s.foldTails, prev.ID)
				bLevel = lvl
			}
		}
	}
	if changed {
		s.rememberFolds()
	}
}

// --- Annotations & Multi-block Reactions / Rewrite ---

// A range ending at the next block's start excludes that block, just like stored anchors.
func (s *Session) annotationRangeEnd(a, b Position) Position {
	if b.Block > a.Block && (b.Offset <= 0 || s.doc.Blocks[b.Block].PlainTextEquals("")) {
		b.Block--
		b.Offset = utf8.RuneCountInString(s.doc.Blocks[b.Block].PlainText())
	}
	return b
}

func (s *Session) effectiveAnnotationRange() (a, b Position, quoted string, ok bool) {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return Position{}, Position{}, "", false
	}
	if s.hasNonEmptySelection() {
		a, b = s.orderedSelection()
	} else if s.focusedBlock >= 0 && s.focusedBlock < len(s.doc.Blocks) {
		rlen := len([]rune(s.doc.Blocks[s.focusedBlock].PlainText()))
		a = Position{Block: s.focusedBlock, Offset: 0}
		b = Position{Block: s.focusedBlock, Offset: rlen}
	} else {
		return Position{}, Position{}, "", false
	}

	b = s.annotationRangeEnd(a, b)

	var parts []string
	for idx := a.Block; idx <= b.Block && idx < len(s.doc.Blocks); idx++ {
		r := []rune(s.doc.Blocks[idx].PlainText())
		lo := 0
		hi := len(r)
		if idx == a.Block {
			lo = clampInt(a.Offset, 0, len(r))
		}
		if idx == b.Block {
			hi = clampInt(b.Offset, 0, len(r))
		}
		if hi > lo {
			parts = append(parts, string(r[lo:hi]))
		}
	}
	return a, b, strings.Join(parts, "\n"), true
}

// SetAnnotationsEnabled toggles creating annotations and reactions in the editor.
// When disabled, any open comment composer or reaction picker is closed.
func (s *Session) SetAnnotationsEnabled(enabled bool) {
	if s == nil || s.annotationsDisabled == !enabled {
		return
	}
	s.annotationsDisabled = !enabled
	if !enabled {
		if s.toolbarPop == "comment" || s.toolbarPop == "reactions" {
			s.toolbarPop = ""
		}
		s.commentDraft = ""
		s.commentAnchor, s.annotReview, s.annotDeleteID = nil, nil, ""
		s.commentFocusPending = false
		s.reactionPickerAnnotID = ""
	}
}

func (s *Session) newAnnotationAnchor() *model.Annotation {
	a, b, quote, ok := s.effectiveAnnotationRange()
	if !ok {
		return nil
	}
	return &model.Annotation{
		ID: nextAnnotationID(), StartBlockID: s.doc.Blocks[a.Block].ID, StartOffset: a.Offset,
		EndBlockID: s.doc.Blocks[b.Block].ID, EndOffset: b.Offset, QuotedText: quote,
	}
}

func (s *Session) AddAnnotation(note string) *model.Annotation {
	return s.addAnchoredAnnotation(s.newAnnotationAnchor(), note)
}

func (s *Session) addAnchoredAnnotation(ann *model.Annotation, note string) *model.Annotation {
	if ann == nil || s.annotationsDisabled || s.readOnly {
		return nil
	}
	s.ensureAnnotationsLoaded()
	s.pushUndo()
	ann.Note = strings.TrimSpace(note)
	ann.CreatedAtUnix = time.Now().Unix()
	s.annotations = append(s.annotations, ann)
	s.activeAnnotID = ""
	s.annotFlashID = ann.ID
	s.annotFlashAt = time.Time{}
	s.caretHidden = true
	s.persistAnnotations()
	s.requestRedraw()
	return ann
}

func (s *Session) AddReaction(emoji string) {
	if s.annotationsDisabled || emoji == "" {
		return
	}
	s.ensureAnnotationsLoaded()
	a, b, quoted, ok := s.effectiveAnnotationRange()
	if !ok {
		return
	}
	startID := s.doc.Blocks[a.Block].ID
	endID := s.doc.Blocks[b.Block].ID

	// Match existing annotation for the same span or active annotation.
	for i, ann := range s.annotations {
		if (ann.StartBlockID == startID && ann.StartOffset == a.Offset &&
			ann.EndBlockID == endID && ann.EndOffset == b.Offset) ||
			(s.activeAnnotID != "" && ann.ID == s.activeAnnotID) {
			s.toggleReactionOnIndex(i, emoji)
			return
		}
	}

	s.pushUndo()
	ann := &model.Annotation{
		ID:            nextAnnotationID(),
		StartBlockID:  startID,
		StartOffset:   a.Offset,
		EndBlockID:    endID,
		EndOffset:     b.Offset,
		QuotedText:    quoted,
		Reactions:     []string{emoji},
		CreatedAtUnix: time.Now().Unix(),
	}
	s.annotations = append(s.annotations, ann)
	s.caretHidden = true
	s.persistAnnotations()
}

func (s *Session) toggleReactionOnIndex(idx int, emoji string) {
	if idx < 0 || idx >= len(s.annotations) {
		return
	}
	s.pushUndo()
	ann := s.annotations[idx]
	if slices.Contains(ann.Reactions, emoji) {
		ann.Reactions = nil
		if ann.Note == "" && ann.RewriteResult == "" && ann.Answer == "" {
			s.annotations = append(s.annotations[:idx], s.annotations[idx+1:]...)
			if s.activeAnnotID == ann.ID {
				s.activeAnnotID = ""
			}
		}
	} else {
		ann.Reactions = []string{emoji}
	}
	s.caretHidden = true
	s.persistAnnotations()
}

func (s *Session) deleteAnnotationByID(id string) bool {
	if s.readOnly {
		return false
	}
	s.ensureAnnotationsLoaded()
	for i, ann := range s.annotations {
		if ann.ID == id {
			s.pushUndo()
			s.annotations = append(s.annotations[:i], s.annotations[i+1:]...)
			delete(s.annotCollapsed, id)
			delete(s.annotVersionIdx, id)
			delete(s.followupDrafts, id)
			delete(s.annotThreadExpanded, id)
			delete(s.annotRowHeights, id)
			if s.activeAnnotID == id {
				s.activeAnnotID = ""
			}
			if s.editingAnnotID == id {
				s.editingAnnotID = ""
			}
			if s.reactionPickerAnnotID == id {
				s.reactionPickerAnnotID = ""
			}
			s.persistAnnotations()
			return true
		}
	}
	return false
}

func (s *Session) updateAnnotationNote(id, note string) bool {
	s.ensureAnnotationsLoaded()
	for _, ann := range s.annotations {
		if ann.ID == id {
			trimmed := strings.TrimSpace(note)
			if trimmed == "" || ann.Note == trimmed {
				s.editingAnnotID = ""
				return true
			}
			s.pushUndo()
			// Changing an answered question starts a new turn. Keep the old pair together.
			archiveAnnotationReply(ann)
			ann.Note = trimmed
			ann.AIError = ""
			delete(s.annotCollapsed, id)
			delete(s.annotVersionIdx, id)
			s.editingAnnotID = ""
			s.persistAnnotations()
			return true
		}
	}
	return false
}

type annotGenBatch struct {
	seq     map[string]uint64
	replies map[string]model.AnnotationReply
}

type annotationVersion struct {
	Index  int
	Prompt string
	Kind   string
	Text   string
}

// annotationVersions returns all completed reply versions for an annotation in chronological order.
func annotationVersions(ann *model.Annotation) []annotationVersion {
	if ann == nil {
		return nil
	}
	versions := make([]annotationVersion, 0, len(ann.Thread)+1)
	for _, t := range ann.Thread {
		if strings.TrimSpace(t.A) == "" {
			continue
		}
		kind := t.Kind
		if kind == "" {
			kind = "edit"
		}
		versions = append(versions, annotationVersion{
			Index:  len(versions),
			Prompt: t.Q,
			Kind:   kind,
			Text:   t.A,
		})
	}
	if ann.Answer != "" {
		versions = append(versions, annotationVersion{
			Index:  len(versions),
			Prompt: ann.Note,
			Kind:   model.AnnotationReplyAnswer,
			Text:   ann.Answer,
		})
	} else if ann.RewriteResult != "" {
		versions = append(versions, annotationVersion{
			Index:  len(versions),
			Prompt: ann.Note,
			Kind:   "edit",
			Text:   ann.RewriteResult,
		})
	}
	return versions
}

// activeAnnotationVersion returns the version currently inspected on the card (latest by default).
func (s *Session) activeAnnotationVersion(ann *model.Annotation) (annotationVersion, int, int, bool) {
	versions := annotationVersions(ann)
	total := len(versions)
	if total == 0 {
		return annotationVersion{}, 0, 0, false
	}
	idx := total - 1
	if s.annotVersionIdx != nil {
		if saved, ok := s.annotVersionIdx[ann.ID]; ok {
			idx = clampInt(saved, 0, total-1)
		}
	}
	return versions[idx], idx, total, true
}

func (s *Session) setAnnotationVersion(id string, idx int) {
	if s.annotVersionIdx == nil {
		s.annotVersionIdx = make(map[string]int)
	}
	s.annotVersionIdx[id] = idx
	s.annotInlineEditBlock = 0
	s.requestRedraw()
}

// activeInlineRewrite reports whether ann should render an in-place revision inside the paragraph text.
func (s *Session) activeInlineRewrite(ann *model.Annotation) (text string, busy bool, ok bool) {
	if ann == nil || s.aiDisabled || ann.Applied || s.editingAnnotID == ann.ID || s.annotCollapsed[ann.ID] {
		return "", false, false
	}
	if ann.RewriteBusy {
		for i := len(ann.Thread) - 1; i >= 0; i-- {
			t := ann.Thread[i]
			if strings.TrimSpace(t.A) != "" && t.Kind != model.AnnotationReplyAnswer {
				return t.A, true, true
			}
		}
		return "", false, false
	}
	if ann.Answer == "" && ann.RewriteResult == "" {
		return "", false, false
	}
	ver, _, _, hasVer := s.activeAnnotationVersion(ann)
	if !hasVer || ver.Kind == model.AnnotationReplyAnswer || strings.TrimSpace(ver.Text) == "" {
		return "", false, false
	}
	return ver.Text, false, true
}

func (s *Session) SetAnnotationAIResponder(fn func(docMarkdown string, pending []*model.Annotation) map[string]model.AnnotationReply) {
	s.annotationAIResponder = fn
}

func isPendingAnnotation(a *model.Annotation) bool {
	return a != nil && !a.Applied && !a.RewriteBusy && strings.TrimSpace(a.Note) != "" && a.RewriteResult == "" && a.Answer == ""
}

func (s *Session) canSendAnnotation(a *model.Annotation) bool {
	return !s.readOnly && !s.aiDisabled && s.annotationAIResponder != nil && isPendingAnnotation(a) && a.ID != s.editingAnnotID
}

// GenerateAnnotationByID triggers AI generation for one pending annotation.
func (s *Session) GenerateAnnotationByID(id string) bool {
	s.ensureAnnotationsLoaded()
	for _, a := range s.annotations {
		if a != nil && a.ID == id && s.canSendAnnotation(a) {
			return s.startAnnotationGeneration([]*model.Annotation{a}) > 0
		}
	}
	return false
}

func archiveAnnotationReply(a *model.Annotation) {
	reply, kind := a.Answer, model.AnnotationReplyAnswer
	if reply == "" {
		reply, kind = a.RewriteResult, "edit"
	}
	if reply != "" {
		a.Thread = append(a.Thread, model.AnnotationTurn{Q: a.Note, A: reply, Kind: kind})
	}
	a.Answer, a.RewriteResult = "", ""
}

// SendAnnotationFollowup files the card's current exchange into its thread and
// asks the follow-up as the new note, for that card alone.
func (s *Session) SendAnnotationFollowup(id, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || s.readOnly || s.aiDisabled || s.annotationAIResponder == nil {
		return false
	}
	s.ensureAnnotationsLoaded()
	for _, a := range s.annotations {
		if a == nil || a.ID != id || a.RewriteBusy || a.Applied {
			continue
		}
		s.pushUndo()
		archiveAnnotationReply(a)
		a.Note = text
		a.AIError = ""
		delete(s.annotVersionIdx, id)
		s.annotInlineEditBlock = 0
		s.persistAnnotations()
		return s.startAnnotationGeneration([]*model.Annotation{a}) > 0
	}
	return false
}

// CancelAnnotationGeneration aborts an in-flight rewrite/follow-up for one card,
// restoring the previous version and returning the follow-up text to its draft.
func (s *Session) CancelAnnotationGeneration(id string) bool {
	s.ensureAnnotationsLoaded()
	for _, a := range s.annotations {
		if a == nil || a.ID != id || !a.RewriteBusy {
			continue
		}
		if s.annotGenSeq == nil {
			s.annotGenSeq = make(map[string]uint64)
		}
		s.annotGenSeq[id]++
		a.RewriteBusy = false
		if n := len(a.Thread); n > 0 {
			draftText := a.Note
			prev := a.Thread[n-1]
			a.Thread = a.Thread[:n-1]
			a.Note = prev.Q
			if prev.Kind == model.AnnotationReplyAnswer {
				a.Answer = prev.A
				a.RewriteResult = ""
			} else {
				a.RewriteResult = prev.A
				a.Answer = ""
			}
			if draftText != "" {
				if s.followupDrafts == nil {
					s.followupDrafts = make(map[string]*string)
				}
				d := draftText
				s.followupDrafts[id] = &d
			}
			delete(s.annotVersionIdx, id)
			s.persistAnnotations()
		}
		s.requestRedraw()
		return true
	}
	return false
}

func (s *Session) startAnnotationGeneration(batch []*model.Annotation) int {
	if s.readOnly || s.aiDisabled || s.annotationAIResponder == nil || len(batch) == 0 {
		return 0
	}
	if s.annotGenSeq == nil {
		s.annotGenSeq = make(map[string]uint64)
	}
	pending := make([]*model.Annotation, 0, len(batch))
	seqs := make(map[string]uint64, len(batch))
	for _, a := range batch {
		cp := *a
		cp.Reactions = slices.Clone(a.Reactions)
		cp.Thread = slices.Clone(a.Thread)
		pending = append(pending, &cp)
		if s.annotDeleteID == a.ID {
			s.annotDeleteID = ""
		}
		a.RewriteBusy = true
		a.AIError = ""
		delete(s.annotCollapsed, a.ID)
		s.annotGenSeq[a.ID]++
		seqs[a.ID] = s.annotGenSeq[a.ID]
	}
	if s.annotGenCh == nil {
		s.annotGenCh = make(chan annotGenBatch, 16)
	}
	ch := s.annotGenCh
	s.annotGenInFlight++
	responder := s.annotationAIResponder
	docMarkdown := s.Markdown()
	ids := make([]string, len(pending))
	for i, a := range pending {
		ids[i] = a.ID
	}
	go func() {
		results := responder(docMarkdown, pending)
		if results == nil {
			results = map[string]model.AnnotationReply{}
		}
		// Every sent id gets an entry so its card leaves the busy state even without a reply.
		for _, id := range ids {
			if _, ok := results[id]; !ok {
				results[id] = model.AnnotationReply{}
			}
		}
		ch <- annotGenBatch{seq: seqs, replies: results}
		s.requestRedraw()
	}()
	return len(pending)
}

// pollAnnotationGeneration applies finished background replies; call once per frame.
func (s *Session) pollAnnotationGeneration() {
	if s.annotGenCh == nil || s.annotGenInFlight == 0 {
		return
	}
	updated := 0
	for {
		var batch annotGenBatch
		select {
		case batch = <-s.annotGenCh:
		default:
			if updated > 0 {
				s.persistAnnotations()
			}
			return
		}
		s.annotGenInFlight--
		for _, a := range s.annotations {
			if a == nil || !a.RewriteBusy {
				continue
			}
			if expectedSeq, ok := batch.seq[a.ID]; !ok || s.annotGenSeq[a.ID] != expectedSeq {
				continue
			}
			res, ok := batch.replies[a.ID]
			if !ok {
				continue
			}
			a.RewriteBusy = false
			text := strings.TrimSpace(res.Text)
			if a.Applied || strings.TrimSpace(a.Note) == "" {
				continue
			}
			if res.Error != "" || text == "" {
				a.AIError = res.Error
				if a.AIError == "" {
					a.AIError = theme.Tr("未收到回复，批注已保留。", "No reply. Annotation kept.")
				}
				updated++
				continue
			}
			if res.Kind == model.AnnotationReplyAnswer {
				a.Answer = text
			} else {
				a.RewriteResult = res.Text
			}
			a.AIError = ""
			delete(s.annotVersionIdx, a.ID)
			s.annotInlineEditBlock = 0
			updated++
		}
		if s.annotGenInFlight == 0 {
			if updated > 0 {
				s.persistAnnotations()
			}
			return
		}
	}
}

func (s *Session) ApplyAnnotationRewrite(id, replacement string) bool {
	if s.readOnly || s.aiDisabled {
		return false
	}
	var ann *model.Annotation
	for _, item := range s.annotations {
		if item.ID == id {
			ann = item
			break
		}
	}
	if ann == nil || ann.Applied || ann.RewriteBusy || s.doc == nil {
		return false
	}
	start, end, ok := s.annotationEndpoints(ann)
	if !ok {
		return false
	}
	end = s.annotationRangeEnd(start, end)
	startIdx, endIdx := start.Block, end.Block

	s.pushUndo()
	startBlk := s.doc.Blocks[startIdx]
	endBlk := s.doc.Blocks[endIdx]
	startRunes := []rune(startBlk.PlainText())
	endRunes := []rune(endBlk.PlainText())
	lo := clampInt(start.Offset, 0, len(startRunes))
	hi := clampInt(end.Offset, 0, len(endRunes))

	prefixSpans := sliceSpans(startBlk.Spans, 0, lo)
	suffixSpans := sliceSpans(endBlk.Spans, hi, len(endRunes))

	norm := strings.ReplaceAll(strings.ReplaceAll(replacement, "\r\n", "\n"), "\r", "\n")
	var newBlocks []model.Block
	annStartIdx := 0
	startOffset := lo
	annEndIdx := 0
	hasTrailingSuffixBlock := false

	if !strings.Contains(norm, "\n") && !looksLikeMarkdownBlock(norm) {
		var merged []model.Span
		merged = append(merged, prefixSpans...)
		if norm != "" {
			merged = append(merged, model.Span{Text: norm})
		}
		merged = append(merged, suffixSpans...)
		b := startBlk.Clone()
		b.Spans = normalizeSpans(merged)
		b.Dirty = true
		b.CleanSource = ""
		newBlocks = []model.Block{b}
	} else {
		var parsed *model.Doc
		if s.codec != nil {
			parsed = s.codec.Parse(norm)
		} else {
			parsed = fallbackParsePaste(norm)
		}
		var filtered []model.Block
		if parsed != nil {
			filtered = make([]model.Block, 0, len(parsed.Blocks))
			for _, pb := range parsed.Blocks {
				if pb.Kind == model.BlockParagraph && pb.Indent == 0 && len(pb.Spans) == 0 {
					continue
				}
				if pb.ID == 0 {
					pb.ID = model.NewBlockID()
				}
				pb.Dirty = true
				pb.CleanSource = ""
				filtered = append(filtered, pb)
			}
		}
		if len(filtered) == 0 {
			b := startBlk.Clone()
			b.Spans = normalizeSpans(append(append([]model.Span(nil), prefixSpans...), suffixSpans...))
			b.Dirty = true
			b.CleanSource = ""
			newBlocks = []model.Block{b}
		} else {
			applyRelIndent := func(pb *model.Block, listChild bool) {
				base := startBlk.Indent
				if listChild {
					base = startBlk.Indent + 1
				}
				switch {
				case pb.Kind.IsList():
					pb.Indent = clampInt(base+pb.Indent, 0, 8)
				case pb.Kind == model.BlockParagraph || pb.Kind == model.BlockQuote || pb.Kind == model.BlockCallout ||
					pb.Kind == model.BlockCode || pb.Kind == model.BlockTable || pb.Kind == model.BlockImage || pb.Kind == model.BlockDivider:
					maxInd := 12
					if listChild {
						maxInd = 8
					}
					pb.Indent = clampInt(base+pb.Indent, 0, maxInd)
				}
				if pb.QuoteDepth == 0 && startBlk.QuoteDepth > 0 && pb.Kind == model.BlockParagraph {
					pb.QuoteDepth = startBlk.QuoteDepth
				}
			}

			listChildBase := startBlk.Kind.IsList()
			if filtered[0].Kind == model.BlockParagraph {
				first := startBlk.Clone()
				var sp []model.Span
				sp = append(sp, prefixSpans...)
				sp = append(sp, filtered[0].Spans...)
				first.Spans = normalizeSpans(sp)
				first.Dirty = true
				first.CleanSource = ""
				newBlocks = append(newBlocks, first)
				for i := 1; i < len(filtered); i++ {
					pb := filtered[i]
					applyRelIndent(&pb, listChildBase)
					newBlocks = append(newBlocks, pb)
				}
			} else if len(prefixSpans) > 0 {
				pb := startBlk.Clone()
				pb.Spans = normalizeSpans(prefixSpans)
				pb.Dirty = true
				pb.CleanSource = ""
				newBlocks = append(newBlocks, pb)
				annStartIdx = 1
				startOffset = 0
				for i := range filtered {
					item := filtered[i]
					applyRelIndent(&item, listChildBase)
					newBlocks = append(newBlocks, item)
				}
			} else {
				startOffset = 0
				for i := range filtered {
					item := filtered[i]
					applyRelIndent(&item, false)
					newBlocks = append(newBlocks, item)
				}
			}

			annEndIdx = len(newBlocks) - 1
			if len(suffixSpans) > 0 {
				last := &newBlocks[annEndIdx]
				if blockAcceptsInlineSuffix(last.Kind) {
					sp := append(append([]model.Span(nil), last.Spans...), suffixSpans...)
					last.Spans = normalizeSpans(sp)
					last.Dirty = true
					last.CleanSource = ""
				} else {
					tail := model.Block{
						ID:     model.NewBlockID(),
						Kind:   model.BlockParagraph,
						Indent: startBlk.Indent,
						Spans:  normalizeSpans(suffixSpans),
						Dirty:  true,
					}
					newBlocks = append(newBlocks, tail)
					hasTrailingSuffixBlock = true
				}
			}
		}
	}

	if newBlocks[0].ID != startBlk.ID || newBlocks[0].Kind != startBlk.Kind {
		s.detachRichInput(startBlk.ID)
	}
	s.spliceBlocks(startIdx, endIdx+1, newBlocks)
	ann.StartBlockID = newBlocks[annStartIdx].ID
	startNewRunes := len([]rune(newBlocks[annStartIdx].PlainText()))
	ann.StartOffset = clampInt(startOffset, 0, startNewRunes)
	ann.EndBlockID = newBlocks[annEndIdx].ID
	lastRunes := len([]rune(newBlocks[annEndIdx].PlainText()))
	if hasTrailingSuffixBlock {
		ann.EndOffset = lastRunes
	} else {
		suffixLen := len(endRunes) - hi
		ann.EndOffset = clampInt(lastRunes-suffixLen, 0, lastRunes)
	}
	ann.QuotedText = replacement
	if s.annotDeleteID == ann.ID {
		s.annotDeleteID = ""
	}
	ann.Applied = true
	ann.Note = ""
	ann.RewritePrompt = ""
	ann.RewriteResult = ""
	ann.Answer = ""
	ann.Thread = nil
	ann.AIError = ""
	delete(s.annotVersionIdx, ann.ID)
	delete(s.annotThreadExpanded, ann.ID)
	delete(s.followupDrafts, ann.ID)
	if len(ann.Reactions) == 0 {
		for i, item := range s.annotations {
			if item.ID == ann.ID {
				s.annotations = append(s.annotations[:i], s.annotations[i+1:]...)
				break
			}
		}
		if s.activeAnnotID == ann.ID {
			s.activeAnnotID = ""
		}
		if s.editingAnnotID == ann.ID {
			s.editingAnnotID = ""
		}
	}
	focusIdx := startIdx + annEndIdx
	endOff := ann.EndOffset
	s.focusedBlock = focusIdx
	s.selAnchor = Position{Block: focusIdx, Offset: endOff}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
	s.persistAnnotations()
	s.requestRedraw()
	return true
}

// --- Table Structural Edits ---

func (s *Session) tableAddRow(blockID model.BlockID, at int) {
	if s.readOnly {
		return
	}
	idx := s.blockIndexByID(blockID)
	if idx < 0 {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Table == nil || len(b.Table.Rows) == 0 {
		return
	}
	s.pushUndo()
	oldLen := len(b.Table.Rows)
	cols := len(b.Table.Rows[0])
	newRow := make([]model.TableCell, cols)
	// Inherit uniform column tint into the newly inserted row.
	for c := 0; c < cols; c++ {
		if tint, ok := uniformColTint(b.Table, c); ok && tint != model.TableTintNone {
			newRow[c].Tint = tint
		}
	}
	at = clampInt(at, 0, oldLen)
	rows := make([][]model.TableCell, 0, oldLen+1)
	rows = append(rows, b.Table.Rows[:at]...)
	rows = append(rows, newRow)
	rows = append(rows, b.Table.Rows[at:]...)
	b.Table.Rows = rows
	b.Dirty = true
	b.CleanSource = ""
	s.markDirty()
}

func (s *Session) tableDeleteRow(blockID model.BlockID, row int) {
	if s.readOnly {
		return
	}
	idx := s.blockIndexByID(blockID)
	if idx < 0 {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Table == nil || len(b.Table.Rows) <= 1 || row < 0 || row >= len(b.Table.Rows) {
		return
	}
	s.pushUndo()
	b.Table.Rows = append(b.Table.Rows[:row], b.Table.Rows[row+1:]...)
	b.Dirty = true
	b.CleanSource = ""
	s.syncTableActiveBounds(idx)
	s.markDirty()
}

func (s *Session) tableAddCol(blockID model.BlockID, at int) {
	if s.readOnly {
		return
	}
	idx := s.blockIndexByID(blockID)
	if idx < 0 {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Table == nil || len(b.Table.Rows) == 0 {
		return
	}
	s.pushUndo()
	cols := len(b.Table.Rows[0])
	at = clampInt(at, 0, cols)
	for r := range b.Table.Rows {
		row := b.Table.Rows[r]
		var newCell model.TableCell
		if tint, ok := uniformRowTint(b.Table, r); ok && tint != model.TableTintNone {
			newCell.Tint = tint
		}
		if align, ok := uniformRowAlignOverride(b.Table, r); ok {
			newCell.Align = align
		}
		next := make([]model.TableCell, 0, len(row)+1)
		next = append(next, row[:at]...)
		next = append(next, newCell)
		next = append(next, row[at:]...)
		b.Table.Rows[r] = next
	}
	aligns := make([]model.ColAlign, 0, cols+1)
	for c := 0; c <= cols; c++ {
		if c == at {
			aligns = append(aligns, model.ColAlignNone)
		} else {
			src := c
			if c > at {
				src = c - 1
			}
			if src < len(b.Table.Aligns) {
				aligns = append(aligns, b.Table.Aligns[src])
			} else {
				aligns = append(aligns, model.ColAlignNone)
			}
		}
	}
	b.Table.Aligns = aligns
	if len(b.Table.Widths) > 0 {
		ws := make([]float32, cols+1)
		for c := 0; c <= cols; c++ {
			if c == at {
				continue
			}
			src := c
			if c > at {
				src = c - 1
			}
			if src < len(b.Table.Widths) {
				ws[c] = b.Table.Widths[src]
			}
		}
		b.Table.Widths = ws
	}
	b.Dirty = true
	b.CleanSource = ""
	s.markDirty()
}

func (s *Session) tableDeleteCol(blockID model.BlockID, col int) {
	if s.readOnly {
		return
	}
	idx := s.blockIndexByID(blockID)
	if idx < 0 {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Table == nil || len(b.Table.Rows) == 0 || len(b.Table.Rows[0]) <= 1 || col < 0 || col >= len(b.Table.Rows[0]) {
		return
	}
	s.pushUndo()
	for r := range b.Table.Rows {
		row := b.Table.Rows[r]
		if col < len(row) {
			b.Table.Rows[r] = append(row[:col], row[col+1:]...)
		}
	}
	if col < len(b.Table.Aligns) {
		b.Table.Aligns = append(b.Table.Aligns[:col], b.Table.Aligns[col+1:]...)
	}
	if col < len(b.Table.Widths) {
		b.Table.Widths = append(b.Table.Widths[:col], b.Table.Widths[col+1:]...)
	}
	b.Dirty = true
	b.CleanSource = ""
	s.syncTableActiveBounds(idx)
	s.markDirty()
}

// --- Code Languages & Syntax Highlighting ---

type codeLangOption struct {
	Tag   string
	Label string
}

var codeLanguages = []codeLangOption{
	{Tag: "csv", Label: "CSV"},
	{Tag: "latex", Label: "LaTeX"},
	{Tag: "markdown", Label: "Markdown"},
	{Tag: "mermaid", Label: "Mermaid"},
	{Tag: "mindmap", Label: "MindMap"},
	{Tag: "plaintext", Label: "Plain Text"},
	{Tag: "apache", Label: "Apache"},
	{Tag: "astro", Label: "Astro"},
	{Tag: "bash", Label: "Bash"},
	{Tag: "batch", Label: "Batch"},
	{Tag: "c", Label: "C"},
	{Tag: "caddyfile", Label: "Caddyfile"},
	{Tag: "cmake", Label: "CMake"},
	{Tag: "crontab", Label: "Crontab"},
	{Tag: "csharp", Label: "C#"},
	{Tag: "cpp", Label: "C++"},
	{Tag: "css", Label: "CSS"},
	{Tag: "dart", Label: "Dart"},
	{Tag: "diff", Label: "Diff"},
	{Tag: "dockerfile", Label: "Dockerfile"},
	{Tag: "dotenv", Label: "Dotenv"},
	{Tag: "ejs", Label: "EJS"},
	{Tag: "elixir", Label: "Elixir"},
	{Tag: "erb", Label: "ERB"},
	{Tag: "go", Label: "Go"},
	{Tag: "gomod", Label: "Go Module"},
	{Tag: "gosum", Label: "Go Checksum"},
	{Tag: "gotmpl", Label: "Go Template"},
	{Tag: "graphql", Label: "GraphQL"},
	{Tag: "groovy", Label: "Groovy"},
	{Tag: "handlebars", Label: "Handlebars"},
	{Tag: "haproxy", Label: "HAProxy"},
	{Tag: "hcl", Label: "HCL"},
	{Tag: "hosts", Label: "Hosts"},
	{Tag: "html", Label: "HTML"},
	{Tag: "http", Label: "HTTP"},
	{Tag: "ignore", Label: "Ignore File"},
	{Tag: "ini", Label: "INI"},
	{Tag: "java", Label: "Java"},
	{Tag: "javascript", Label: "JavaScript"},
	{Tag: "jinja", Label: "Jinja"},
	{Tag: "json", Label: "JSON"},
	{Tag: "just", Label: "Justfile"},
	{Tag: "kotlin", Label: "Kotlin"},
	{Tag: "lean", Label: "Lean"},
	{Tag: "less", Label: "Less"},
	{Tag: "lua", Label: "Lua"},
	{Tag: "makefile", Label: "Makefile"},
	{Tag: "nginx", Label: "Nginx"},
	{Tag: "nix", Label: "Nix"},
	{Tag: "php", Label: "PHP"},
	{Tag: "plist", Label: "Property List"},
	{Tag: "powershell", Label: "PowerShell"},
	{Tag: "prisma", Label: "Prisma"},
	{Tag: "procfile", Label: "Procfile"},
	{Tag: "protobuf", Label: "Protobuf"},
	{Tag: "python", Label: "Python"},
	{Tag: "r", Label: "R"},
	{Tag: "requirements", Label: "Pip Requirements"},
	{Tag: "ruby", Label: "Ruby"},
	{Tag: "rust", Label: "Rust"},
	{Tag: "scala", Label: "Scala"},
	{Tag: "scss", Label: "SCSS"},
	{Tag: "sql", Label: "SQL"},
	{Tag: "sshconfig", Label: "SSH Config"},
	{Tag: "surge", Label: "Surge / Proxy Rules"},
	{Tag: "svelte", Label: "Svelte"},
	{Tag: "swift", Label: "Swift"},
	{Tag: "thrift", Label: "Thrift"},
	{Tag: "toml", Label: "TOML"},
	{Tag: "typescript", Label: "TypeScript"},
	{Tag: "vue", Label: "Vue"},
	{Tag: "xml", Label: "XML"},
	{Tag: "yaml", Label: "YAML"},
	{Tag: "zig", Label: "Zig"},
}

func languageDisplayLabel(lang string) string {
	if lbl, ok := resolveLanguageTagDisplay(lang, string(theme.Language())); ok && lbl != "" {
		return lbl
	}
	c := codepreview.CanonicalLanguage(lang)
	if c == "plaintext" {
		return theme.Tr("纯文本", "Plain text")
	}
	for _, opt := range codeLanguages {
		if opt.Tag == c {
			return opt.Label
		}
	}
	if l := codeed.LanguageNamed(c); l != nil {
		return l.Name
	}
	return strings.TrimSpace(lang)
}

type syntaxTokenKind uint8

const (
	tokPlain syntaxTokenKind = iota
	tokKeyword
	tokString
	tokComment
	tokNumber
	tokType
	tokFunc
	tokInserted
	tokDeleted
)

type syntaxToken struct {
	Start int // rune offset
	End   int // rune offset
	Kind  syntaxTokenKind
}

func mapCodeTokenKind(k codeed.TokenKind) syntaxTokenKind {
	switch k {
	case codeed.TokenKeyword, codeed.TokenOperator, codeed.TokenTag:
		return tokKeyword
	case codeed.TokenString, codeed.TokenEscape, codeed.TokenRegexp, codeed.TokenLink, codeed.TokenCode:
		return tokString
	case codeed.TokenComment:
		return tokComment
	case codeed.TokenNumber, codeed.TokenConstant:
		return tokNumber
	case codeed.TokenType, codeed.TokenProperty, codeed.TokenAttribute, codeed.TokenHeading:
		return tokType
	case codeed.TokenFunction, codeed.TokenMeta:
		return tokFunc
	case codeed.TokenInserted:
		return tokInserted
	case codeed.TokenDeleted:
		return tokDeleted
	default:
		return tokPlain
	}
}

func codeSyntaxTokens(tokens []CodeRuneToken) []syntaxToken {
	out := make([]syntaxToken, 0, len(tokens))
	for _, token := range tokens {
		if kind := mapCodeTokenKind(token.Kind); kind != tokPlain && token.End > token.Start {
			out = append(out, syntaxToken{Start: token.Start, End: token.End, Kind: kind})
		}
	}
	return out
}

func codeBlockCanUseLexer(src string) bool {
	// Bound both per-line and whole-block scanning work on the UI thread.
	const (
		maxLineBytes  = 4 * 1024
		maxBlockBytes = 32 * 1024
	)
	if len(src) > maxBlockBytes {
		return false
	}
	for line := range strings.SplitSeq(src, "\n") {
		if len(line) > maxLineBytes {
			return false
		}
	}
	return true
}

func tokenizeCode(src, lang string) []syntaxToken {
	if src == "" || len(src) > files.HighlightLimit {
		return nil
	}
	canon := codepreview.CanonicalLanguage(lang)
	if codeBlockCanUseLexer(src) {
		const lexerBudget = 15 * time.Millisecond
		if tokens, ok := tokenizeCodeByTagBudget(lang, src, lexerBudget); ok {
			return codeSyntaxTokens(tokens)
		}
		if l := codeed.LanguageNamed(canon); l != nil && l.Tokenizer != nil {
			if tokens, ok := tokenizeTextWithTokenizerBudget(l.Tokenizer, src, lexerBudget); ok {
				return codeSyntaxTokens(tokens)
			}
		}
	}
	if canon == "plaintext" {
		return nil
	}
	// Use lightweight highlighting for long lines and tags without a lexer.
	r := []rune(src)
	n := len(r)
	var out []syntaxToken
	keywords := langKeywords(canon)

	for i := 0; i < n; {
		// Line comments: // or # or --
		if (r[i] == '/' && i+1 < n && r[i+1] == '/') ||
			((canon == "python" || canon == "bash" || canon == "yaml") && r[i] == '#') ||
			((canon == "sql" || canon == "lean") && r[i] == '-' && i+1 < n && r[i+1] == '-') {
			j := i
			for j < n && r[j] != '\n' {
				j++
			}
			out = append(out, syntaxToken{Start: i, End: j, Kind: tokComment})
			i = j
			continue
		}
		// Block comments: /* ... */
		if r[i] == '/' && i+1 < n && r[i+1] == '*' {
			j := i + 2
			for j+1 < n && !(r[j] == '*' && r[j+1] == '/') {
				j++
			}
			if j+1 < n {
				j += 2
			} else {
				j = n
			}
			out = append(out, syntaxToken{Start: i, End: j, Kind: tokComment})
			i = j
			continue
		}
		if r[i] == '"' || r[i] == '\'' || r[i] == '`' {
			quote := r[i]
			j := i + 1
			for j < n {
				if r[j] == '\\' && j+1 < n {
					j += 2
					continue
				}
				if r[j] == quote {
					j++
					break
				}
				if r[j] == '\n' && quote != '`' {
					break
				}
				j++
			}
			out = append(out, syntaxToken{Start: i, End: j, Kind: tokString})
			i = j
			continue
		}
		if unicode.IsDigit(r[i]) && (i == 0 || !isIdentChar(r[i-1])) {
			j := i + 1
			for j < n && (unicode.IsDigit(r[j]) || r[j] == '.' || r[j] == '_' || r[j] == 'x' || (r[j] >= 'a' && r[j] <= 'f') || (r[j] >= 'A' && r[j] <= 'F')) {
				j++
			}
			out = append(out, syntaxToken{Start: i, End: j, Kind: tokNumber})
			i = j
			continue
		}
		// Identifiers / Keywords / Types / Function calls
		if isIdentStart(r[i]) {
			j := i + 1
			for j < n && isIdentChar(r[j]) {
				j++
			}
			word := string(r[i:j])
			if keywords[word] {
				out = append(out, syntaxToken{Start: i, End: j, Kind: tokKeyword})
			} else if word == "true" || word == "false" || word == "null" || word == "nil" || word == "None" || word == "True" || word == "False" {
				out = append(out, syntaxToken{Start: i, End: j, Kind: tokNumber})
			} else if j < n && r[j] == '(' {
				out = append(out, syntaxToken{Start: i, End: j, Kind: tokFunc})
			} else if unicode.IsUpper(r[i]) {
				out = append(out, syntaxToken{Start: i, End: j, Kind: tokType})
			}
			i = j
			continue
		}
		i++
	}
	return out
}

func isIdentStart(ch rune) bool {
	return unicode.IsLetter(ch) || ch == '_'
}

func isIdentChar(ch rune) bool {
	return unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_'
}

var (
	langKeywordMaps = map[string]map[string]bool{
		"go":         buildKeywordSet("package", "import", "func", "type", "struct", "interface", "return", "if", "else", "for", "range", "switch", "case", "default", "var", "const", "defer", "go", "select", "chan", "map", "make", "len", "cap", "append", "break", "continue"),
		"rust":       buildKeywordSet("fn", "let", "mut", "pub", "struct", "enum", "impl", "trait", "for", "in", "if", "else", "match", "loop", "while", "return", "use", "mod", "crate", "self", "Self", "super", "where", "async", "await", "move", "const", "static"),
		"python":     buildKeywordSet("def", "class", "import", "from", "as", "return", "if", "elif", "else", "for", "while", "in", "not", "and", "or", "with", "try", "except", "finally", "raise", "pass", "break", "continue", "lambda", "yield", "async", "await"),
		"javascript": buildKeywordSet("function", "const", "let", "var", "return", "if", "else", "for", "while", "switch", "case", "default", "import", "export", "from", "class", "extends", "new", "async", "await", "try", "catch", "throw", "type", "interface", "enum"),
		"sql":        buildKeywordSet("SELECT", "FROM", "WHERE", "INSERT", "INTO", "VALUES", "UPDATE", "SET", "DELETE", "CREATE", "TABLE", "JOIN", "LEFT", "RIGHT", "INNER", "ON", "GROUP", "BY", "ORDER", "LIMIT", "AS", "AND", "OR", "NOT", "select", "from", "where", "insert", "update", "delete"),
		"bash":       buildKeywordSet("if", "then", "else", "elif", "fi", "for", "do", "done", "while", "case", "esac", "function", "export", "local", "return", "exit", "echo"),
	}
	defaultKeywordMap = buildKeywordSet("if", "else", "for", "while", "return", "func", "fn", "def", "class", "struct", "type", "import")
)

func buildKeywordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

func langKeywords(lang string) map[string]bool {
	if lang == "typescript" {
		lang = "javascript"
	}
	if m, ok := langKeywordMaps[lang]; ok {
		return m
	}
	return defaultKeywordMap
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func formatShortcutDisplay(mac, other string) string {
	if theme.IsMacOS() {
		return mac
	}
	return other
}
