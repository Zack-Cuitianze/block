package editor

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"block/internal/codepreview"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	maxMarkdownPreviewBytes           = 64 * 1024
	maxMarkdownPreviewLines           = 600
	maxMarkdownPreviewBlocks          = 80
	maxMarkdownPreviewTableRows       = 30
	maxMarkdownPreviewTableCols       = 10
	maxMarkdownPreviewNestedCodeLines = 40
	maxMarkdownPreviewLineRunes       = 4000
	maxMarkdownPreviewIndent          = 4
	maxMarkdownPreviewQuoteDepth      = 3
	maxMarkdownPreviewImageLabelRunes = 120
)

type mdPreviewBlockKey struct{ idx int }
type mdPreviewSpanKey struct{ idx int }
type mdPreviewTableRowKey struct {
	blockIdx int
	row      int
}
type mdPreviewTableCellKey struct {
	blockIdx int
	row      int
	col      int
}

type mdPreviewNestedCode struct {
	displayCode  string
	langLabel    string
	tokens       []syntaxToken
	omittedLines int
}

type markdownCodePreviewData struct {
	blocks         []model.Block
	numbers        []int
	nestedCodes    map[int]mdPreviewNestedCode
	inputTruncated bool
	blocksOmitted  int
}

// buildMarkdownCodePreview parses a Markdown code block into a bounded, read-only,
// single-level preview payload. Nested code blocks are pre-truncated and lexed here
// so per-frame rendering never reparses or recurses.
func buildMarkdownCodePreview(src string) *markdownCodePreviewData {
	prepared, inputTruncated := truncateMarkdownPreviewInput(src)
	doc := markdown.ParseMarkdown(prepared)
	out := &markdownCodePreviewData{
		inputTruncated: inputTruncated,
	}
	if doc == nil || len(doc.Blocks) == 0 {
		return out
	}
	blocks := doc.Blocks
	if len(blocks) > maxMarkdownPreviewBlocks {
		out.blocksOmitted = len(blocks) - maxMarkdownPreviewBlocks
		blocks = blocks[:maxMarkdownPreviewBlocks]
	}
	out.blocks = blocks
	out.numbers = make([]int, len(blocks))

	var markers model.NumberedListMarkers
	for i := range blocks {
		blk := blocks[i]
		blk.Indent = clampInt(blk.Indent, 0, maxMarkdownPreviewIndent)
		blk.QuoteDepth = clampInt(blk.QuoteDepth, 0, maxMarkdownPreviewQuoteDepth)
		out.numbers[i] = markers.Next(blk)

		if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
			if out.nestedCodes == nil {
				out.nestedCodes = make(map[int]mdPreviewNestedCode)
			}
			out.nestedCodes[i] = prepareMarkdownPreviewNestedCode(blk)
		}
	}
	return out
}

// truncateMarkdownPreviewInput bounds raw Markdown bytes and line count without
// splitting UTF-8 characters. If truncation stops inside an open fenced code block,
// a matching closing fence is appended so the parser terminates cleanly.
func truncateMarkdownPreviewInput(src string) (string, bool) {
	if len(src) <= maxMarkdownPreviewBytes && strings.Count(src, "\n") < maxMarkdownPreviewLines {
		return src, false
	}

	var b strings.Builder
	b.Grow(min(len(src), maxMarkdownPreviewBytes) + 16)

	var fenceChar byte
	var fenceLen int
	var fencePrefix string

	lines := 0
	truncated := false
	rest := src
	for lines < maxMarkdownPreviewLines {
		nl := strings.IndexByte(rest, '\n')
		var line string
		hasNL := nl >= 0
		if hasNL {
			line = rest[:nl]
			rest = rest[nl+1:]
		} else {
			line = rest
			rest = ""
		}

		need := len(line)
		if lines > 0 {
			need++
		}
		if b.Len()+need > maxMarkdownPreviewBytes {
			rem := maxMarkdownPreviewBytes - b.Len()
			if lines > 0 {
				rem--
			}
			if rem > 0 {
				cutLine := sliceUTF8ByBytes(line, rem)
				if cutLine != "" {
					if lines > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(cutLine)
					fenceChar, fenceLen, fencePrefix = updateMarkdownFenceState(cutLine, fenceChar, fenceLen, fencePrefix)
				}
			}
			truncated = true
			break
		}

		if lines > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		lines++

		fenceChar, fenceLen, fencePrefix = updateMarkdownFenceState(line, fenceChar, fenceLen, fencePrefix)

		if !hasNL {
			break
		}
		if lines == maxMarkdownPreviewLines && len(rest) > 0 {
			truncated = true
			break
		}
	}

	if truncated && fenceChar != 0 && fenceLen >= 3 {
		b.WriteByte('\n')
		b.WriteString(fencePrefix)
		b.WriteString(strings.Repeat(string(fenceChar), fenceLen))
	}
	return b.String(), truncated
}

func sliceUTF8ByBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut]
}

// updateMarkdownFenceState tracks simple ``` / ~~~ code fences (including inside blockquotes)
// so input truncation can safely close an unterminated fence.
func updateMarkdownFenceState(line string, curChar byte, curLen int, curPrefix string) (byte, int, string) {
	trimmed := strings.TrimRight(line, "\r")
	pos := 0
	for pos < len(trimmed) {
		if trimmed[pos] == ' ' || trimmed[pos] == '\t' {
			pos++
			continue
		}
		if trimmed[pos] == '>' {
			pos++
			if pos < len(trimmed) && trimmed[pos] == ' ' {
				pos++
			}
			continue
		}
		break
	}
	prefix := trimmed[:pos]
	body := trimmed[pos:]
	if len(body) < 3 {
		return curChar, curLen, curPrefix
	}
	ch := body[0]
	if ch != '`' && ch != '~' {
		return curChar, curLen, curPrefix
	}
	n := 0
	for n < len(body) && body[n] == ch {
		n++
	}
	if n < 3 {
		return curChar, curLen, curPrefix
	}
	tail := strings.TrimSpace(body[n:])
	if curChar == 0 {
		// Opening backtick fences cannot contain backticks in the info string.
		if ch == '`' && strings.IndexByte(tail, '`') >= 0 {
			return curChar, curLen, curPrefix
		}
		return ch, n, prefix
	}
	if ch == curChar && n >= curLen && tail == "" {
		return 0, 0, ""
	}
	return curChar, curLen, curPrefix
}

func prepareMarkdownPreviewNestedCode(b model.Block) mdPreviewNestedCode {
	rawLang := strings.TrimSpace(b.Language)
	canon := codepreview.CanonicalLanguage(rawLang)
	langLabel := ""
	if b.Kind == model.BlockRawHTML {
		canon = "html"
		langLabel = "HTML"
	} else if rawLang != "" {
		langLabel = languageDisplayLabel(rawLang)
	}

	lines := strings.Split(b.Code, "\n")
	omitted := 0
	if len(lines) > maxMarkdownPreviewNestedCodeLines {
		omitted = len(lines) - maxMarkdownPreviewNestedCodeLines
		lines = lines[:maxMarkdownPreviewNestedCodeLines]
	}
	for i, ln := range lines {
		lines[i], _ = truncatePreviewRunes(ln, maxMarkdownPreviewLineRunes)
	}
	displayCode := strings.Join(lines, "\n")
	var tokens []syntaxToken
	if displayCode != "" {
		tokens = tokenizeCode(displayCode, canon)
	}
	return mdPreviewNestedCode{
		displayCode:  displayCode,
		langLabel:    langLabel,
		tokens:       tokens,
		omittedLines: omitted,
	}
}

func truncatePreviewRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s, false
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + "…", true
		}
		count++
	}
	return s, false
}

func truncatePreviewSpans(spans []model.Span, maxRunes int) []model.Span {
	if len(spans) == 0 || maxRunes <= 0 {
		return spans
	}
	totalBytes := 0
	for _, sp := range spans {
		totalBytes += len(sp.Text)
	}
	if totalBytes <= maxRunes {
		return spans
	}
	out := make([]model.Span, 0, len(spans))
	rem := maxRunes
	for _, sp := range spans {
		if rem <= 0 {
			break
		}
		n := utf8.RuneCountInString(sp.Text)
		if n <= rem {
			out = append(out, sp)
			rem -= n
			continue
		}
		cp := sp
		cp.Text, _ = truncatePreviewRunes(sp.Text, rem)
		out = append(out, cp)
		rem = 0
		break
	}
	return out
}

func isSafeMarkdownPreviewURL(raw string) bool {
	u := strings.TrimSpace(raw)
	if u == "" {
		return false
	}
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "https://"):
		return len(u) > len("https://")
	case strings.HasPrefix(lower, "http://"):
		return len(u) > len("http://")
	case strings.HasPrefix(lower, "mailto:"):
		return len(u) > len("mailto:")
	default:
		return false
	}
}

func (s *Session) mdPreviewTextMetrics(kind model.BlockKind) (fontSize float32, weight int, lineHeight float32) {
	z := s.zoom()
	switch kind {
	case model.BlockHeading1:
		return 22 * z, theme.WeightTitle, 1.28
	case model.BlockHeading2:
		return 19 * z, theme.WeightTitle, 1.32
	case model.BlockHeading3:
		return 17 * z, theme.WeightTitle, 1.36
	case model.BlockHeading4:
		return 16 * z, theme.WeightTitle, 1.4
	case model.BlockHeading5:
		return 15 * z, theme.WeightTitle, 1.45
	case model.BlockHeading6:
		return 14 * z, theme.WeightControl, 1.45
	default:
		_, _, lhMode := theme.Typography()
		return theme.FontEditor * z, theme.WeightRegular, lhMode.Factor()
	}
}

// renderMarkdownCodePreview renders a read-only, stateless, single-level Block view
// inside a Markdown code block card. Double-clicking (outside links) when editable
// switches the block into Source mode for quick editing.
func (s *Session) renderMarkdownCodePreview(c *ui.Context, idx int, b *model.Block, data *markdownCodePreviewData, readOnly bool) {
	pal := theme.Ocean()
	box := ui.Column(c.Key("code-preview")).FillWidth().
		Padding(s.scale(theme.Space10), s.scale(theme.Space12)).Gap(s.scale(theme.Space4))
	appUi.DisableContextMenu(box)
	if theme.GlassShellEnabled() {
		appUi.GroupCardSurface(box).Radius(theme.RadiusMD)
	} else {
		box.Radius(theme.RadiusSM).Background(pal.Paper).Border(1, pal.Hairline)
	}
	if appUi.IsProbeEnabled() {
		appUi.Probe(box, fmt.Sprintf("code-preview-%d", b.ID))
	}

	linkClicked := false
	box.Children(func() {
		if data == nil || len(data.blocks) == 0 {
			emptySz := theme.FontBody * s.zoom()
			ui.Text(c, theme.Tr("Markdown 内容为空", "Empty Markdown")).
				FontSize(emptySz).TextColor(pal.TextSecondary)
			return
		}
		for i := range data.blocks {
			blk := &data.blocks[i]
			s.renderMarkdownPreviewBlock(c, data, i, blk, data.numbers[i], pal, &linkClicked)
		}
		if data.inputTruncated || data.blocksOmitted > 0 {
			s.renderMarkdownPreviewTruncationBar(c, data, pal)
		}
	})

	if !readOnly && !linkClicked && box.DoubleClicked() {
		b.ShowSource = true
		endOff := utf8.RuneCountInString(b.Code)
		s.focusedBlock = idx
		s.selAnchor = Position{Block: idx, Offset: endOff}
		s.selHead = s.selAnchor
		s.multiSelFocusPending = false
		s.focusPending = true
		s.selSyncPending = true
		s.virtIndex = nil
		s.scheduleRebuild(c)
	}
}

func (s *Session) renderMarkdownPreviewTruncationBar(c *ui.Context, data *markdownCodePreviewData, pal theme.Palette) {
	var msg string
	switch {
	case data.blocksOmitted > 0 && data.inputTruncated:
		msg = fmt.Sprintf(
			theme.Tr("内容较长，仅预览前 %d 个块（点击「源码」查看完整内容）", "Long content: showing first %d blocks (switch to Source for full content)"),
			maxMarkdownPreviewBlocks,
		)
	case data.blocksOmitted > 0:
		msg = fmt.Sprintf(
			theme.Tr("已省略其余 %d 个块（仅展示前 %d 个块）", "%d more blocks omitted (showing first %d blocks)"),
			data.blocksOmitted, maxMarkdownPreviewBlocks,
		)
	default:
		msg = fmt.Sprintf(
			theme.Tr("内容已截断预览（上限 %d 行 / 64KB，点击「源码」查看完整内容）", "Preview truncated (limit %d lines / 64KB; switch to Source for full content)"),
			maxMarkdownPreviewLines,
		)
	}
	bar := ui.Row(c.Key("md-preview-trunc")).FillWidth().
		Padding(s.scale(theme.Space6), 0, 0, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(pal.Hairline)
	bar.Children(func() {
		ui.Text(c, msg).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
	})
}

func (s *Session) renderMarkdownPreviewBlock(
	c *ui.Context,
	data *markdownCodePreviewData,
	blockIdx int,
	b *model.Block,
	listNum int,
	pal theme.Palette,
	linkClicked *bool,
) {
	indent := clampInt(b.Indent, 0, maxMarkdownPreviewIndent)
	qDepth := clampInt(b.QuoteDepth, 0, maxMarkdownPreviewQuoteDepth)
	if b.Kind == model.BlockQuote && qDepth < 1 {
		qDepth = 1
	}

	outer := ui.Column(c.Key(mdPreviewBlockKey{idx: blockIdx})).FillWidth()
	if blockIdx > 0 && b.Kind.IsHeading() {
		outer.Margin(s.scale(theme.Space6), 0, 0, 0)
	}
	if indent > 0 && b.Kind != model.BlockCallout {
		outer.Padding(0, 0, 0, float32(indent)*s.scale(theme.Space20))
	}

	outer.Children(func() {
		renderInner := func() {
			switch b.Kind {
			case model.BlockDivider:
				s.renderMarkdownPreviewDivider(c, pal)
			case model.BlockImage:
				s.renderMarkdownPreviewImage(c, b, pal)
			case model.BlockTable:
				s.renderMarkdownPreviewTable(c, blockIdx, b, pal, linkClicked)
			case model.BlockCode, model.BlockRawHTML:
				s.renderMarkdownPreviewNestedCode(c, data.nestedCodes[blockIdx], pal)
			case model.BlockCallout:
				s.renderMarkdownPreviewCallout(c, b, pal, linkClicked)
			case model.BlockBullet, model.BlockNumbered, model.BlockTodo:
				s.renderMarkdownPreviewListItem(c, b, indent, listNum, pal, linkClicked)
			default:
				if b.Kind == model.BlockParagraph && len(b.Spans) == 0 && qDepth == 0 {
					ui.Box(c.Key("md-empty")).Height(s.scale(theme.Space6))
					return
				}
				fontSize, weight, lh := s.mdPreviewTextMetrics(b.Kind)
				s.renderMarkdownPreviewSpans(c, b.Spans, fontSize, weight, lh, pal.Text, false, pal, linkClicked)
			}
		}

		if qDepth > 0 && b.Kind != model.BlockCallout {
			qStep := s.scale(theme.Space12)
			qBarW := max(float32(2), s.scale(3))
			qWrap := ui.Column(c.Key("md-quote")).FillWidth().
				Padding(s.scale(theme.Space2), 0, s.scale(theme.Space2), float32(qDepth)*qStep).
				BorderWidth(0, 0, 0, qBarW).BorderColor(pal.QuoteBar)
			if qDepth > 1 {
				qbCol := pal.QuoteBar
				depth := qDepth
				qWrap.Draw(func(p *ui.Painter, r ui.Rect) {
					for d := 1; d < depth; d++ {
						bx := r.X + float32(d)*qStep
						p.Fill(ui.Rect{X: bx, Y: r.Y, W: qBarW, H: r.H}, qbCol, 0)
					}
				})
			}
			qWrap.Children(renderInner)
			return
		}
		renderInner()
	})
}

func (s *Session) renderMarkdownPreviewDivider(c *ui.Context, pal theme.Palette) {
	ui.Row(c.Key("md-hr")).FillWidth().Height(s.scale(theme.Space8)).AlignItems(ui.Center).Children(func() {
		ui.Box(c.Key("md-hr-line")).FillWidth().Height(1).Background(pal.Hairline)
	})
}

func (s *Session) renderMarkdownPreviewImage(c *ui.Context, b *model.Block, pal theme.Palette) {
	alt, _ := truncatePreviewRunes(strings.TrimSpace(b.ImageAlt), maxMarkdownPreviewImageLabelRunes)
	src, _ := truncatePreviewRunes(strings.TrimSpace(b.ImageSrc), maxMarkdownPreviewImageLabelRunes)
	primary := alt
	secondary := src
	if primary == "" {
		primary = src
		secondary = ""
	}
	if primary == "" {
		primary = theme.Tr("图片", "Image")
	}

	row := ui.Row(c.Key("md-img")).FillWidth().
		Padding(s.scale(theme.Space4), s.scale(theme.Space8)).
		Radius(theme.RadiusSM).Background(pal.CodeBlockBG).Border(1, pal.Hairline).
		AlignItems(ui.Center).Gap(s.scale(theme.Space6))
	row.Children(func() {
		icons.Draw(c, icons.Image, s.scale(theme.IconAction), pal.DuoIconColors(pal.TextSecondary))
		ui.Text(c, primary).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
			TextColor(pal.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		if secondary != "" && secondary != primary {
			ui.Text(c, secondary).FontSize(theme.FontMeta).TextColor(pal.TextSecondary).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		}
	})
}

func (s *Session) renderMarkdownPreviewCallout(c *ui.Context, b *model.Block, pal theme.Palette, linkClicked *bool) {
	st := calloutTone(b.Callout, pal.Dark)
	curKind := b.Callout
	if curKind == "" {
		curKind = model.CalloutNote
	}
	fontSize, weight, lh := s.mdPreviewTextMetrics(model.BlockParagraph)

	box := ui.Row(c.Key("md-callout")).FillWidth().
		Padding(s.scale(theme.Space6), s.scale(theme.Space10)).
		Radius(theme.RadiusMD).Background(st.BG).Border(1, st.Border).
		Gap(s.scale(theme.Space8)).AlignItems(ui.Start)
	box.Children(func() {
		icBox := ui.Box(c.Key("md-callout-ic")).Height(fontSize * lh).Center().Shrink(0)
		icBox.Children(func() {
			calloutIC := pal.TintedIconColors(st.Accent)
			calloutIC.Fill = st.IconFill
			icons.Draw(c, calloutIcon(curKind), s.scale(theme.IconChrome), calloutIC)
		})
		body := ui.Column(c.Key("md-callout-body")).Grow(1).Shrink(1).MinWidth(0)
		body.Children(func() {
			if len(b.Spans) == 0 {
				ui.Text(c, calloutLabel(curKind)).FontSize(fontSize).FontWeight(theme.WeightControl).
					LineHeight(lh).TextColor(st.Accent)
				return
			}
			s.renderMarkdownPreviewSpans(c, b.Spans, fontSize, weight, lh, pal.Text, false, pal, linkClicked)
		})
	})
}

func (s *Session) renderMarkdownPreviewListItem(
	c *ui.Context,
	b *model.Block,
	indent int,
	listNum int,
	pal theme.Palette,
	linkClicked *bool,
) {
	fontSize, weight, lh := s.mdPreviewTextMetrics(model.BlockParagraph)
	lineH := fontSize * lh

	row := ui.Row(c.Key("md-list-row")).FillWidth().AlignItems(ui.Start)
	row.Children(func() {
		switch b.Kind {
		case model.BlockBullet:
			d := s.scale(5)
			if indent == 0 {
				d = s.scale(theme.Space6)
			}
			cell := ui.Row(c.Key("md-bullet-cell")).Height(lineH).
				Padding(0, s.scale(theme.Space8), 0, s.scale(theme.Space2)).
				AlignItems(ui.Center).Shrink(0)
			cell.Children(func() {
				dot := ui.Box(c.Key("md-dot")).Size(d, d).Radius(theme.RadiusPill)
				switch indent {
				case 0:
					dot.Background(pal.Accent)
				case 1:
					dot.Background(pal.ListBullet)
				default:
					dot.Border(1, pal.ListBullet)
				}
			})
		case model.BlockNumbered:
			col := pal.TextSecondary
			if indent == 0 {
				col = pal.Accent
			}
			numSz := fontSize * 0.86
			cell := ui.Row(c.Key("md-num-cell")).Height(lineH).
				Padding(0, s.scale(theme.Space8), 0, 0).
				AlignItems(ui.Center).Shrink(0)
			cell.Children(func() {
				ui.Text(c, fmt.Sprintf("%d.", max(listNum, 1))).
					Font(resolvedCodeFont()).FontSize(numSz).FontWeight(theme.WeightMono).
					TextColor(col).SingleLine()
			})
		case model.BlockTodo:
			boxSz := s.scale(theme.Space16)
			topPad := max((lineH-boxSz)*0.5, 0)
			bd := pal.TodoRing
			if b.Checked {
				bd = pal.TodoRingHover
			}
			cb := ui.Box(c.Key("md-todo-cb")).Size(boxSz, boxSz).
				Margin(topPad, s.scale(theme.Space8), 0, 0).
				Radius(theme.RadiusXS).Background(pal.TodoBG).Border(1, bd).
				Center().Shrink(0)
			if b.Checked {
				cb.Children(func() {
					icons.Draw(c, icons.Check, s.scale(theme.IconMicro), pal.TintedIconColors(pal.Accent))
				})
			}
		}

		body := ui.Column(c.Key("md-list-body")).Grow(1).Shrink(1).MinWidth(0)
		body.Children(func() {
			textCol := pal.Text
			if b.Kind == model.BlockTodo && b.Checked {
				textCol = pal.TextSecondary
			}
			s.renderMarkdownPreviewSpans(c, b.Spans, fontSize, weight, lh, textCol, b.Kind == model.BlockTodo && b.Checked, pal, linkClicked)
		})
	})
}

func (s *Session) renderMarkdownPreviewTable(
	c *ui.Context,
	blockIdx int,
	b *model.Block,
	pal theme.Palette,
	linkClicked *bool,
) {
	if b.Table == nil || len(b.Table.Rows) == 0 {
		return
	}
	allRows := b.Table.Rows
	maxTotalRows := maxMarkdownPreviewTableRows + 1
	rows := allRows
	rowsOmitted := 0
	if len(rows) > maxTotalRows {
		rowsOmitted = len(rows) - maxTotalRows
		rows = rows[:maxTotalRows]
	}

	rawCols := 0
	for _, r := range rows {
		rawCols = max(rawCols, len(r))
	}
	if rawCols == 0 {
		return
	}
	cols := rawCols
	colsOmitted := 0
	if cols > maxMarkdownPreviewTableCols {
		colsOmitted = cols - maxMarkdownPreviewTableCols
		cols = maxMarkdownPreviewTableCols
	}

	cellFontSz := theme.FontBody * s.zoom()
	cellLH := float32(1.42)

	drawGrid := func(minW float32) {
		grid := appUi.TableGrid(c.Key("md-tbl"), pal.Table().Border)
		appUi.DisableContextMenu(grid)
		if minW > 0 {
			grid.MinWidth(minW)
		} else {
			grid.FillWidth()
		}
		grid.Children(func() {
			for rIdx, row := range rows {
				isHeaderRow := rIdx == 0
				appUi.TableGridRow(c.Key(mdPreviewTableRowKey{blockIdx: blockIdx, row: rIdx})).Children(func() {
					for colIdx := 0; colIdx < cols; colIdx++ {
						var cell model.TableCell
						if colIdx < len(row) {
							cell = row[colIdx]
						}
						bg := pal.Paper
						weight := theme.WeightRegular
						if isHeaderRow || cell.Header {
							bg = pal.Table().HeaderBG
							weight = theme.WeightControl
						}
						cellEl := ui.Column(c.Key(mdPreviewTableCellKey{blockIdx: blockIdx, row: rIdx, col: colIdx})).
							Basis(1).Grow(1).Shrink(1).MinWidth(0).
							Justify(ui.Center).AlignItems(ui.Stretch).
							Padding(s.scale(theme.Space6), s.scale(theme.Space8)).
							Background(bg)
						cellEl.Children(func() {
							if len(cell.Spans) == 0 {
								ui.Text(c, " ").FontSize(cellFontSz).LineHeight(cellLH)
								return
							}
							s.renderMarkdownPreviewSpans(c, cell.Spans, cellFontSz, weight, cellLH, pal.Text, false, pal, linkClicked)
						})
					}
				})
			}
		})
	}

	wrap := ui.Column(c.Key("md-tbl-wrap")).FillWidth().Gap(s.scale(theme.Space4))
	wrap.Children(func() {
		if cols > 6 {
			minW := float32(cols) * 90 * s.zoom()
			sc := appUi.ScrollHorizontal(c.Key("md-tbl-scroll")).FillWidth().HandleInput(s.scrollOverStrip)
			appUi.DisableContextMenu(sc)
			sc.Children(func() {
				drawGrid(minW)
			})
		} else {
			drawGrid(0)
		}
		if rowsOmitted > 0 || colsOmitted > 0 {
			var note string
			switch {
			case rowsOmitted > 0 && colsOmitted > 0:
				note = fmt.Sprintf(
					theme.Tr("表格已省略 %d 行、%d 列", "Table omitted %d rows and %d columns"),
					rowsOmitted, colsOmitted,
				)
			case rowsOmitted > 0:
				note = fmt.Sprintf(
					theme.Tr("表格已省略其余 %d 行（仅展示前 %d 行）", "Table omitted %d more rows (showing first %d)"),
					rowsOmitted, maxMarkdownPreviewTableRows,
				)
			default:
				note = fmt.Sprintf(
					theme.Tr("表格已省略其余 %d 列（仅展示前 %d 列）", "Table omitted %d more columns (showing first %d)"),
					colsOmitted, maxMarkdownPreviewTableCols,
				)
			}
			ui.Text(c, note).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
		}
	})
}

// renderMarkdownPreviewNestedCode always renders nested code blocks (including markdown,
// mermaid, mindmap, latex, csv, plugin languages, and raw HTML) as static read-only code.
func (s *Session) renderMarkdownPreviewNestedCode(c *ui.Context, nc mdPreviewNestedCode, pal theme.Palette) {
	codeCols := pal.CodeBlock()
	codeSz := s.codeFontSize() * 0.94

	box := ui.Column(c.Key("md-nested-code")).FillWidth().
		Padding(s.scale(theme.Space4), s.scale(theme.Space8)).
		Radius(theme.RadiusSM).Background(pal.CodeBlockBG).Border(1, pal.Hairline).
		Gap(s.scale(theme.Space2))
	box.Children(func() {
		if nc.langLabel != "" {
			hdr := ui.Row(c.Key("md-nested-hdr")).FillWidth().Justify(ui.End).AlignItems(ui.Center)
			hdr.Children(func() {
				ui.Box(c.Key("md-nested-lang")).
					Padding(0, s.scale(theme.Space6)).
					Radius(theme.RadiusXS).Background(codeCols.PillBG).
					Children(func() {
						ui.Text(c, nc.langLabel).FontSize(theme.FontMeta).
							TextColor(codeCols.PillFG).SingleLine()
					})
			})
		}

		spans := buildNestedCodeSpans(nc.displayCode, nc.tokens, pal.Dark)
		if len(spans) == 0 {
			ui.Text(c, " ").Font(resolvedCodeFont()).FontSize(codeSz).LineHeight(1.45).
				TextColor(codeCols.TextFG)
		} else {
			ui.RichText(c.Key("md-nested-rt"), spans...).PreserveSpaces().
				Font(resolvedCodeFont()).FontSize(codeSz).LineHeight(1.45).
				TextColor(codeCols.TextFG).FillWidth().MinWidth(0)
		}

		if nc.omittedLines > 0 {
			ui.Text(c, fmt.Sprintf(
				theme.Tr("已省略其余 %d 行代码（仅展示前 %d 行）", "%d more code lines omitted (showing first %d)"),
				nc.omittedLines, maxMarkdownPreviewNestedCodeLines,
			)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
		}
	})
}

func buildNestedCodeSpans(code string, toks []syntaxToken, dark bool) []ui.Span {
	if code == "" {
		return nil
	}
	if len(toks) == 0 {
		return []ui.Span{{Text: code}}
	}
	synPal := syntaxPalette(dark)
	colors := syntaxColorKey{syn: synPal.Syntax(), add: synPal.DiffAddFG, del: synPal.DiffDelFG}
	r := []rune(code)
	spans := make([]ui.Span, 0, len(toks)*2+1)
	cursor := 0
	for _, tk := range toks {
		if tk.Start < cursor || tk.End > len(r) || tk.End <= tk.Start {
			continue
		}
		if tk.Start > cursor {
			spans = append(spans, ui.Span{Text: string(r[cursor:tk.Start])})
		}
		spans = append(spans, ui.Span{Text: string(r[tk.Start:tk.End]), Color: colors.color(tk.Kind)})
		cursor = tk.End
	}
	if cursor < len(r) {
		spans = append(spans, ui.Span{Text: string(r[cursor:])})
	}
	return spans
}

func (s *Session) renderMarkdownPreviewSpans(
	c *ui.Context,
	srcSpans []model.Span,
	fontSize float32,
	weight int,
	lh float32,
	textCol ui.Color,
	todoChecked bool,
	pal theme.Palette,
	linkClicked *bool,
) {
	spans := truncatePreviewSpans(srcSpans, maxMarkdownPreviewLineRunes)
	if len(spans) == 0 {
		ui.Text(c, " ").Font(resolvedEditorFont()).FontSize(fontSize).FontWeight(weight).
			LineHeight(lh).TextColor(textCol).FillWidth().MinWidth(0)
		return
	}

	edFont := resolvedEditorFont()
	codeFG, codeBG, codePadX, codePadY, codeRadius := inlineCodeStyle(fontSize)
	raw := make([]ui.Span, 0, len(spans))
	srcLinks := make([]string, 0, len(spans))
	hasSafeLink := false
	for _, sp := range spans {
		eff := sp
		if eff.ImageSrc != "" && eff.Text == "" {
			lbl, _ := truncatePreviewRunes(strings.TrimSpace(eff.ImageSrc), maxMarkdownPreviewImageLabelRunes)
			eff.Text = "[" + lbl + "]"
		}
		safeLink := ""
		if isSafeMarkdownPreviewURL(eff.Link) {
			safeLink = strings.TrimSpace(eff.Link)
			hasSafeLink = true
		} else {
			// Non-external or unsafe links render as plain text (no local file embedding/opening).
			eff.Link = ""
		}
		u, _ := buildPureSpan(eff, fontSize, weight, codeFG, codeBG, codePadX, codePadY, codeRadius)
		if todoChecked {
			u.Strikethrough = true
			if eff.FGColor == "" && safeLink == "" && eff.Marks&(model.MarkCode|model.MarkMath) == 0 {
				u.Color = pal.TextSecondary
			}
		}
		raw = append(raw, u)
		srcLinks = append(srcLinks, safeLink)
	}

	stabilized := stabilizeSystemUICJKPunctBeforeFontChange(raw, edFont)
	if !hasSafeLink {
		ui.RichText(c.Key("md-rt"), stabilized...).PreserveSpaces().
			Font(edFont).FontSize(fontSize).FontWeight(weight).LineHeight(lh).
			TextColor(textCol).FillWidth().MinWidth(0)
		return
	}

	spanLinks := make([]string, len(stabilized))
	if len(stabilized) == len(raw) {
		copy(spanLinks, srcLinks)
	} else {
		srcIdx, srcOff := 0, 0
		for i, u := range stabilized {
			for srcIdx < len(raw) && srcOff >= len(raw[srcIdx].Text) {
				srcIdx++
				srcOff = 0
			}
			if srcIdx < len(raw) {
				spanLinks[i] = srcLinks[srcIdx]
				srcOff += len(u.Text)
			}
		}
	}

	rt := ui.RichText(c.Key("md-rt")).PreserveSpaces().
		Font(edFont).FontSize(fontSize).FontWeight(weight).LineHeight(lh).
		TextColor(textCol).FillWidth().MinWidth(0)
	rt.Children(func() {
		for i, u := range stabilized {
			el := ui.RichText(c.Key(mdPreviewSpanKey{idx: i}), u)
			if href := spanLinks[i]; href != "" {
				el.Cursor(ui.CursorPointer)
				if el.Hovered() {
					el.Underline()
				}
				if el.Clicked() {
					if linkClicked != nil {
						*linkClicked = true
					}
					if s.OnOpenURL != nil {
						s.OnOpenURL(href)
					}
				}
			}
		}
	})
}
