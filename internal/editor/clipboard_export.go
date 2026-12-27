package editor

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"block/internal/media"
	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

const (
	blockTableCellsHTMLPrefix = "<!-- block-cells:"
	blockTableCellsHTMLSuffix = " -->"
)

// Keep explicit source copies separate from rendered selections.
func (s *Session) writeSelectionToClipboard(svc ui.Services) bool {
	if !s.hasNonEmptySelection() || s.doc == nil {
		return false
	}
	var table tableClipboardSelection
	md := s.selectedMarkdown(&table)
	if md == "" {
		return false
	}
	if table.inline != nil {
		return s.writeInlineSpansClipboard(svc, md, table.inline)
	}
	if len(table.grid) != 0 {
		return s.writeTableCellsClipboard(svc, table.plain, md, table.grid)
	}
	a, b := s.orderedSelection()
	// Preserve original spacing and definition placement in a complete copy.
	if s.doc.References != nil && a.Block == 0 && a.Offset == 0 && b.Block == len(s.doc.Blocks)-1 &&
		b.Offset == s.blockSelectionLen(b.Block) && s.tableExtend == nil && !s.isSingleCellTableActive(&s.doc.Blocks[0]) {
		md = s.Markdown()
	}
	if a.Block == b.Block && a.Block >= 0 && a.Block < len(s.doc.Blocks) {
		blk := &s.doc.Blocks[a.Block]

		// Single-block partial/full selection inside editable code or raw HTML stays clean plain text.
		if (blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML) && !s.isPreviewOnlyCodeBlock(a.Block) {
			return s.writeClipboardContent(svc, md, "", "", nil, nil)
		}

		// Inline selections have no enclosing paragraph in rich targets.
		if blk.Kind != model.BlockTable && blk.Kind != model.BlockImage && blk.Kind != model.BlockDivider && !s.isPreviewOnlyCodeBlock(a.Block) {
			spans := sliceSpansForClipboard(blk.Spans, a.Offset, b.Offset)
			if a.Offset == 0 && b.Offset >= s.blockSelectionLen(a.Block) && hasInlineImageSpan(spans) {
				cp := blk.Clone()
				cp.ID = model.NewBlockID()
				return s.writeRichClipboard(svc, md, &model.Doc{Blocks: []model.Block{cp}, TrailingLine: "\n"})
			}
			return s.writeInlineSpansClipboard(svc, md, spans)
		}
	}
	return s.writeRichClipboard(svc, md, s.SelectedDoc())
}

func hasInlineImageSpan(spans []model.Span) bool {
	for _, sp := range spans {
		if sp.ImageSrc != "" {
			return true
		}
	}
	return false
}

// A single-cell or inline selection has no enclosing paragraph in rich targets.
func (s *Session) writeInlineSpansClipboard(svc ui.Services, md string, spans []model.Span) bool {
	var sb strings.Builder
	var assets clipboardAssets
	s.writeClipboardSpansHTML(&sb, spans, &assets)
	plain := model.PlainTextOfSpans(spans)
	if len(assets) != 0 {
		plain = clipboardSpanText(spans)
	} else if plain == "" {
		plain = md
	}
	return s.writeClipboardContent(svc, plain, md, sb.String(), assets, nil)
}

func (s *Session) writeRichClipboard(svc ui.Services, md string, doc *model.Doc) bool {
	if md == "" || doc == nil {
		return false
	}
	var assets clipboardAssets
	frag := s.clipboardHTMLForDoc(doc, &assets)
	plain := md
	if len(assets) != 0 {
		plain = clipboardDocText(doc)
	}
	return s.writeClipboardContent(svc, plain, md, frag, assets, nil)
}

// Preserve spreadsheet-friendly text for a row, column or rectangular selection.
func (s *Session) writeTableCellsClipboard(svc ui.Services, plain, md string, rows [][]model.TableCell) bool {
	if md == "" && len(rows) == 0 {
		return false
	}
	var sb strings.Builder
	var assets clipboardAssets
	sb.WriteString("<table><tbody>")
	for _, row := range rows {
		sb.WriteString("<tr>")
		for _, cell := range row {
			sb.WriteString("<td>")
			s.writeClipboardSpansHTML(&sb, cell.Spans, &assets)
			sb.WriteString("</td>")
		}
		sb.WriteString("</tr>")
	}
	sb.WriteString("</tbody></table>")
	if len(assets) != 0 {
		plain = clipboardRowsText(rows)
	} else {
		if strings.Trim(plain, "\t\n") == "" {
			plain = md
		}
		if rawJSON, err := json.Marshal(rows); err == nil {
			sb.WriteString(blockTableCellsHTMLPrefix)
			sb.WriteString(base64.StdEncoding.EncodeToString(rawJSON))
			sb.WriteString(blockTableCellsHTMLSuffix)
		}
	}
	return s.writeClipboardContent(svc, plain, md, sb.String(), assets, rows)
}

func decodeBlockTableCellsHTML(htmlRaw string) ([][]model.TableCell, bool) {
	start := strings.Index(htmlRaw, blockTableCellsHTMLPrefix)
	if start < 0 {
		return nil, false
	}
	rest := htmlRaw[start+len(blockTableCellsHTMLPrefix):]
	end := strings.Index(rest, blockTableCellsHTMLSuffix)
	if end <= 0 {
		return nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(rest[:end])
	if err != nil {
		return nil, false
	}
	var rows [][]model.TableCell
	if err := json.Unmarshal(decoded, &rows); err != nil || len(rows) == 0 {
		return nil, false
	}
	return rows, true
}

type tableClipboardSelection struct {
	inline []model.Span
	plain  string
	grid   [][]model.TableCell
}

// Text formats include only touched cells. The rich grid additionally pads
// partial first and last rows, so its empty slots cannot be used to emit TSV.
func serializeTableMultiCellMarkdown(tbl *model.TableData, startRune, endRune int, codec model.MarkdownCodec, clipboard *tableClipboardSelection) string {
	if tbl == nil || startRune >= endRune {
		return ""
	}
	type cellEntry struct {
		row, col int
		cell     model.TableCell
	}
	var entries []cellEntry
	var md, plain strings.Builder
	minCol, maxCol := -1, -1
	lastRow, pos := -1, 0
	for rIdx, row := range tbl.Rows {
		if pos > endRune {
			break
		}
		for cIdx, cell := range row {
			// An empty cell at the end boundary still belongs to the selection.
			if pos > endRune {
				break
			}
			n := utf8.RuneCountInString(cell.PlainText())
			lo, hi := max(startRune-pos, 0), min(endRune-pos, n)
			if lo < hi || (n == 0 && startRune <= pos) {
				sub := sliceSpansForClipboard(cell.Spans, lo, hi)
				if lastRow >= 0 {
					sep := byte('\t')
					if lastRow != rIdx {
						sep = '\n'
					}
					md.WriteByte(sep)
					if clipboard != nil {
						plain.WriteByte(sep)
					}
				}
				lastRow = rIdx
				raw := model.PlainTextOfSpans(sub)
				md.WriteString(sanitizeTableCellTSV(serializeInlineMarkdownWithText(sub, raw, codec)))
				if clipboard != nil {
					plain.WriteString(sanitizeTableCellTSV(raw))
					if minCol < 0 || cIdx < minCol {
						minCol = cIdx
					}
					maxCol = max(maxCol, cIdx)
					entries = append(entries, cellEntry{rIdx, cIdx, model.TableCell{
						Spans: sub, Align: cell.Align, Tint: cell.Tint,
					}})
				}
			}
			pos += n
			if cIdx+1 < len(row) {
				pos++ // tab
			}
		}
		pos++ // newline between rows
	}
	if len(entries) > 0 {
		firstRow := entries[0].row
		grid := make([][]model.TableCell, lastRow-firstRow+1)
		for r := range grid {
			grid[r] = make([]model.TableCell, maxCol-minCol+1)
		}
		for _, e := range entries {
			grid[e.row-firstRow][e.col-minCol] = e.cell
		}
		clipboard.plain, clipboard.grid = plain.String(), grid
	}
	return md.String()
}

func (s *Session) pasteTableCellsGrid(srcRows [][]model.TableCell) bool {
	return s.pasteTableCells(srcRows, s.pushUndo)
}

func (s *Session) pasteTableCells(srcRows [][]model.TableCell, beginPaste func()) bool {
	if s.readOnly || s.doc == nil || len(s.doc.Blocks) == 0 || len(srcRows) == 0 {
		return false
	}
	multiCell := s.hasMultiCellTableSelection() || (s.hasWholeAtomicSelection() && s.isTablePasteTarget())
	idx := clampInt(s.focusedBlock, 0, len(s.doc.Blocks)-1)
	var a, b Position
	if multiCell {
		a, b = s.orderedSelection()
		if a.Block < 0 || a.Block >= len(s.doc.Blocks) || s.doc.Blocks[a.Block].Table == nil {
			return false
		}
		idx = a.Block
	} else if s.doc.Blocks[idx].Kind != model.BlockTable || s.doc.Blocks[idx].Table == nil {
		return false
	}
	blk := &s.doc.Blocks[idx]
	tbl := blk.Table
	if tbl == nil || len(tbl.Rows) == 0 {
		return false
	}
	// Validate target bounds and maxPastedTableCells BEFORE pushing undo or mutating any cell.
	startR := clampInt(s.tableActiveRow, 0, len(tbl.Rows)-1)
	startC := clampInt(s.tableActiveCol, 0, max(len(tbl.Rows[0])-1, 0))
	if multiCell {
		startR, startC = 0, 0
		if row, col, _, _, ok := tableCellAtRuneRange(tbl, a.Offset, a.Offset); ok {
			startR, startC = row, col
		}
	}
	neededCols := max(len(tbl.Rows[0]), 1)
	for _, r := range srcRows {
		if startC+len(r) > neededCols {
			neededCols = startC + len(r)
		}
	}
	neededRows := max(len(tbl.Rows), startR+len(srcRows))
	if neededCols <= 0 || neededCols > maxPastedTableCols || neededRows > maxPastedTableCells/neededCols {
		return false
	}

	s.clearAutoConvertState()
	beginPaste()
	blk = &s.doc.Blocks[idx] // Appending footnotes can move the block slice.
	if multiCell {
		clearTableRangeAt(tbl, a.Offset, b.Offset, "")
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
	for dr, srcRow := range srcRows {
		for dc, srcCell := range srcRow {
			dst := &tbl.Rows[startR+dr][startC+dc]
			dst.Spans = append([]model.Span(nil), srcCell.Spans...)
		}
	}
	blk.Dirty = true
	blk.CleanSource = ""
	s.firstLineDeleteArmed = false
	s.focusedBlock = idx
	s.tableActiveBlock = blk.ID
	s.tableActiveRow = startR + len(srcRows) - 1
	s.tableActiveCol = startC + max(len(srcRows[len(srcRows)-1])-1, 0)
	endOff := tableCellStartOffset(tbl, s.tableActiveRow, s.tableActiveCol) +
		len([]rune(tbl.Rows[s.tableActiveRow][s.tableActiveCol].PlainText()))
	s.selAnchor = Position{Block: idx, Offset: endOff}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.multiSelFocusPending = false
	s.markDirty()
	return true
}

func (s *Session) clipboardHTMLForDoc(doc *model.Doc, assets *clipboardAssets) string {
	if doc == nil || len(doc.Blocks) == 0 {
		return ""
	}
	var sb strings.Builder
	// Group consecutive list items into <ul> / <ol> containers for clean pasting into Word/Feishu/Notion.
	for i := 0; i < len(doc.Blocks); {
		b := &doc.Blocks[i]
		if b.Kind.IsList() {
			tag := "ul"
			if b.Kind == model.BlockNumbered {
				tag = "ol"
			}
			if tag == "ol" && b.ListIndex > 1 {
				fmt.Fprintf(&sb, `<ol start="%d">`, b.ListIndex)
			} else {
				sb.WriteString("<" + tag + ">")
			}
			expected := max(1, b.ListIndex)
			for i < len(doc.Blocks) && doc.Blocks[i].Kind == b.Kind {
				if value := doc.Blocks[i].ListIndex; tag == "ol" && value > 1 && value != expected {
					fmt.Fprintf(&sb, `<li value="%d">`, value)
					expected = value
				} else {
					sb.WriteString("<li>")
				}
				expected++
				if doc.Blocks[i].Kind == model.BlockTodo {
					if doc.Blocks[i].Checked {
						sb.WriteString(`<input type="checkbox" checked disabled> `)
					} else {
						sb.WriteString(`<input type="checkbox" disabled> `)
					}
				}
				s.writeClipboardSpansHTML(&sb, doc.Blocks[i].Spans, assets)
				sb.WriteString("</li>")
				i++
			}
			sb.WriteString("</" + tag + ">")
			continue
		}
		s.writeClipboardBlockHTML(&sb, b, assets)
		i++
	}
	return sb.String()
}

func (s *Session) writeClipboardBlockHTML(sb *strings.Builder, b *model.Block, assets *clipboardAssets) {
	if b == nil {
		return
	}
	switch {
	case b.Kind.IsHeading():
		lvl := b.Kind.HeadingLevel()
		fmt.Fprintf(sb, "<h%d>", lvl)
		s.writeClipboardSpansHTML(sb, b.Spans, assets)
		fmt.Fprintf(sb, "</h%d>", lvl)

	case b.Kind == model.BlockQuote || b.Kind == model.BlockCallout:
		sb.WriteString("<blockquote><p>")
		s.writeClipboardSpansHTML(sb, b.Spans, assets)
		sb.WriteString("</p></blockquote>")

	case b.Kind == model.BlockCode:
		if lang := strings.TrimSpace(b.Language); lang != "" {
			fmt.Fprintf(sb, `<pre><code class="language-%s">%s</code></pre>`, html.EscapeString(lang), html.EscapeString(b.Code))
		} else {
			fmt.Fprintf(sb, "<pre><code>%s</code></pre>", html.EscapeString(b.Code))
		}

	case b.Kind == model.BlockRawHTML:
		fmt.Fprintf(sb, "<pre><code>%s</code></pre>", html.EscapeString(b.Code))

	case b.Kind == model.BlockDivider:
		sb.WriteString("<hr>")

	case b.Kind == model.BlockImage:
		tag := s.clipboardImageTagHTMLWithWidth(b.ImageSrc, b.ImageAlt, b.ImageTitle, b.ImageWidth, assets)
		if b.ImageAlign != "" && b.ImageAlign != model.ImageAlignLeft {
			fmt.Fprintf(sb, `<p align="%s">%s</p>`, html.EscapeString(string(b.ImageAlign)), tag)
		} else {
			fmt.Fprintf(sb, "<p>%s</p>", tag)
		}

	case b.Kind == model.BlockTable && b.Table != nil && len(b.Table.Rows) > 0:
		tbl := b.Table
		sb.WriteString("<table>")
		startBody := 0
		if !tbl.NoHeaderRow {
			sb.WriteString("<thead><tr>")
			for cIdx, cell := range tbl.Rows[0] {
				s.writeClipboardTableCellHTML(sb, "th", cell, tbl, cIdx, assets)
			}
			sb.WriteString("</tr></thead>")
			startBody = 1
		}
		if startBody < len(tbl.Rows) {
			sb.WriteString("<tbody>")
			for rIdx := startBody; rIdx < len(tbl.Rows); rIdx++ {
				sb.WriteString("<tr>")
				for cIdx, cell := range tbl.Rows[rIdx] {
					tag := "td"
					if tbl.IsHeaderCell(rIdx, cIdx) {
						tag = "th"
					}
					s.writeClipboardTableCellHTML(sb, tag, cell, tbl, cIdx, assets)
				}
				sb.WriteString("</tr>")
			}
			sb.WriteString("</tbody>")
		}
		sb.WriteString("</table>")

	default:
		sb.WriteString("<p>")
		s.writeClipboardSpansHTML(sb, b.Spans, assets)
		sb.WriteString("</p>")
	}
}

func (s *Session) clipboardImageTagHTML(src, alt, title string, assets *clipboardAssets) string {
	return s.clipboardImageTagHTMLWithWidth(src, alt, title, 0, assets)
}

func (s *Session) clipboardImageTagHTMLWithWidth(src, alt, title string, width float32, assets *clipboardAssets) string {
	alt = clipboardLabel(alt, src)
	escAlt := strings.NewReplacer("\r", "&#13;", "\n", "&#10;").Replace(html.EscapeString(alt))
	titleAttr := ""
	if title = clipboardLabel(title, src); title != "" {
		escTitle := strings.NewReplacer("\r", "&#13;", "\n", "&#10;").Replace(html.EscapeString(title))
		titleAttr = fmt.Sprintf(` title="%s"`, escTitle)
	}
	widthAttr := ""
	if width > 0 {
		widthAttr = fmt.Sprintf(` width="%g%%"`, width)
	}
	ref := assets.add(src, false)
	if IsSupportedVideoPath(src) {
		return fmt.Sprintf(`<video src="%s" controls%s%s></video>`, ref, titleAttr, widthAttr)
	}
	return fmt.Sprintf(`<img src="%s" alt="%s"%s%s>`, ref, escAlt, titleAttr, widthAttr)
}

func (s *Session) writeClipboardTableCellHTML(sb *strings.Builder, tag string, cell model.TableCell, tbl *model.TableData, cIdx int, assets *clipboardAssets) {
	align := cell.Align
	if align == model.ColAlignNone && cIdx < len(tbl.Aligns) {
		align = tbl.Aligns[cIdx]
	}
	switch align {
	case model.ColAlignCenter:
		fmt.Fprintf(sb, `<%s style="text-align:center">`, tag)
	case model.ColAlignRight:
		fmt.Fprintf(sb, `<%s style="text-align:right">`, tag)
	default:
		fmt.Fprintf(sb, "<%s>", tag)
	}
	s.writeClipboardSpansHTML(sb, cell.Spans, assets)
	fmt.Fprintf(sb, "</%s>", tag)
}

func (s *Session) writeClipboardSpansHTML(sb *strings.Builder, spans []model.Span, assets *clipboardAssets) {
	for i := 0; i < len(spans); {
		link := spans[i].Link
		attachment := clipboardAttachment(link)
		if attachment || media.WebLink(link) != "" || strings.HasPrefix(link, "#") {
			linkTitle := spans[i].LinkTitle
			j := i + 1
			for j < len(spans) && spans[j].Link == link && spans[j].LinkTitle == linkTitle {
				j++
			}
			href := link
			if attachment {
				href = assets.add(link, true)
				linkTitle = clipboardLabel(linkTitle, link)
			}
			if linkTitle != "" {
				escTitle := strings.NewReplacer("\r", "&#13;", "\n", "&#10;").Replace(html.EscapeString(linkTitle))
				fmt.Fprintf(sb, `<a href="%s" title="%s">`, html.EscapeString(href), escTitle)
			} else {
				fmt.Fprintf(sb, `<a href="%s">`, html.EscapeString(href))
			}
			for k := i; k < j; k++ {
				sp := spans[k]
				if attachment {
					sp.Text = clipboardLabel(sp.Text, link)
				}
				s.writeClipboardSpanInnerHTML(sb, sp, assets)
			}
			sb.WriteString("</a>")
			i = j
			continue
		}
		s.writeClipboardSpanInnerHTML(sb, spans[i], assets)
		i++
	}
}

func (s *Session) writeClipboardSpanInnerHTML(sb *strings.Builder, sp model.Span, assets *clipboardAssets) {
	var body string
	if sp.ImageSrc != "" {
		alt := sp.Text
		if sp.ImageAltEmpty {
			alt = ""
		}
		body = s.clipboardImageTagHTML(sp.ImageSrc, alt, sp.ImageTitle, assets)
	} else {
		body = strings.ReplaceAll(html.EscapeString(sp.Text), "\n", "<br>")
	}
	if sp.Marks&model.MarkCode != 0 {
		body = "<code>" + body + "</code>"
	}
	if sp.Marks&model.MarkMath != 0 {
		body = `<code class="math">` + body + `</code>`
	}
	if sp.Marks&model.MarkBold != 0 {
		body = "<strong>" + body + "</strong>"
	}
	if sp.Marks&model.MarkItalic != 0 {
		body = "<em>" + body + "</em>"
	}
	if sp.Marks&model.MarkUnderline != 0 {
		body = "<u>" + body + "</u>"
	}
	if sp.Marks&model.MarkStrike != 0 {
		body = "<s>" + body + "</s>"
	}
	if sp.Marks&model.MarkSuperscript != 0 {
		body = "<sup>" + body + "</sup>"
	}
	if sp.Marks&model.MarkSubscript != 0 {
		body = "<sub>" + body + "</sub>"
	}
	if sp.BGColor != "" {
		body = "<mark>" + body + "</mark>"
	}
	sb.WriteString(body)
}
