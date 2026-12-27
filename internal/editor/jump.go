package editor

import (
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const jumpHighlightHold = 1100 * time.Millisecond

type editorJump struct {
	input              *bui.RichInputState // only while rendering the target row
	block              model.BlockID
	row, col           int
	startRune, endRune int
	revision           uint64
	pending            bool
	shownAt            time.Time
	settleAfter        time.Time
	contentTop         float32
	// settles 是落地复查补滚的次数：长表格没画出来的行先按估算高度排，
	// 动画滚到一半真实高度才出来，终点会偏，停下后发现目标不在屏幕里就再滚一次。
	settles int
}

const maxJumpSettles = 3

// settleJump 在跳转滚动停下后确认目标真的落在可视区；不在就重新发起一次滚动。
func (s *Session) settleJump(c *ui.Context) {
	if s.jump.pending || s.jump.settles >= maxJumpSettles || s.scrollRect.H <= 0 {
		return
	}
	if s.lastScrollInputAt.After(s.jump.shownAt) {
		s.jump.settles = maxJumpSettles
		return
	}
	// ScrollIntoView animates independently of ScrollState.Scrolling.
	// Multiple layout passes at one timestamp must not consume retries.
	if !c.Now().After(s.jump.settleAfter) || s.bodyScroll.Scrolling() {
		return
	}
	var r ui.Rect
	var ok bool
	if s.jump.row >= 0 {
		r, ok = s.tableCellRect(s.jump.block, s.jump.row, s.jump.col)
	} else {
		r, ok = s.blockRect(s.jump.block)
		// The match can be many screens below its block's first line.
		r.Y += s.jump.contentTop
		r.H -= s.jump.contentTop
	}
	top, bottom := s.scrollRect.Y, s.scrollRect.Y+s.scrollRect.H
	if s.findOpen && !s.findBarHidden {
		// A hit at the top of the viewport can be hidden by the find bar.
		top += min(s.jumpTopClearance(), max(s.bodyScroll.Y, 0))
	}
	if ok && r.H > 0 && r.Y >= top-1 && r.Y+min(r.H, theme.Space24) <= bottom+1 {
		// Wait for deferred heights above the viewport and for newly
		// mounted table rows to report their final heights.
		if (s.virtIndex != nil && s.virtIndex.debt != 0) ||
			(s.jump.row >= 0 && s.IsScrollingForHover(c.Now())) {
			return
		}
		s.jump.settles = maxJumpSettles
		return
	}
	s.jump.settles++
	s.jump.pending = true
	c.AnimationFrame()
}

func (s *Session) JumpToSearchHit(hit model.SearchHit) {
	if hit.Line <= 0 {
		return
	}
	source := markdown.MapSource(s.doc)
	line, column := files.ResolveSearchMatch(source.Text, hit)
	if target, ok := source.Locate(line, column, hit.Query); ok {
		s.jumpTo(target.Block, target.Row, target.Column)
	}
}

// OpenSearchHit 从搜索结果打开笔记：跳到命中处；笔记里不止一处命中时，
// 顺手打开查找栏并填好关键词，停在这一处，回车或 ⌘G 就能跳下一处。
func (s *Session) OpenSearchHit(hit model.SearchHit) {
	q := strings.TrimSpace(hit.Query)
	if s == nil || s.doc == nil || hit.Line <= 0 || q == "" {
		s.JumpToSearchHit(hit)
		return
	}
	prevQuery := s.findQuery
	s.findQuery = q
	s.refreshFindMatches()
	if len(s.findMatches) < 2 {
		s.findQuery = prevQuery
		s.JumpToSearchHit(hit)
		return
	}
	cur := 0
	source := markdown.MapSource(s.doc)
	line, column := files.ResolveSearchMatch(source.Text, hit)
	if target, ok := source.Locate(line, column, hit.Query); ok {
		cur = sort.Search(len(s.findMatches), func(i int) bool { return s.findMatches[i].BlockIdx >= target.Block })
		if cur == len(s.findMatches) {
			cur = 0
		}
	}
	s.findOpen = true
	s.findBarHidden = false
	s.findReplaceOpen = false
	s.findFocusPending = true
	s.blockMenu = nil
	s.toolbarPop = ""
	s.findCurrent = cur
	s.gotoCurrentFindMatch()
}

// JumpToSourcePos jumps to a 1-based Markdown source line and optional 1-based rune column,
// mapping multi-line code blocks, raw HTML, tables, and rich text blocks to an intra-block range.
func (s *Session) JumpToSourcePos(line, col int) {
	if s == nil || s.doc == nil || line <= 0 {
		return
	}
	source := markdown.MapSource(s.doc)
	srcLines := strings.Split(source.Text, "\n")
	clampedLine := min(line, len(srcLines))
	byteCol := -1
	if col > 0 {
		byteCol = runeColToByteOffset(srcLines[clampedLine-1], col)
	}
	target, ok := source.Locate(clampedLine, byteCol, "")
	if !ok {
		s.JumpToSearchHit(model.SearchHit{Line: line, Column: -1})
		return
	}
	if target.Block < 0 || target.Block >= len(s.doc.Blocks) {
		return
	}
	block := &s.doc.Blocks[target.Block]
	if block.Table != nil {
		if col > 0 && target.Row >= 0 && target.Column >= 0 &&
			target.Row < len(block.Table.Rows) && target.Column < len(block.Table.Rows[target.Row]) {
			if cellVisCol, okCol := source.TableCellVisibleColumn(target.Block, clampedLine, col); okCol {
				cellPlain := block.Table.Rows[target.Row][target.Column].PlainText()
				if startRune, endRune, okRange := textLineColRuneRange(cellPlain, 0, cellVisCol); okRange {
					s.jumpToRange(target.Block, target.Row, target.Column, startRune, endRune)
					return
				}
			}
		}
		s.jumpTo(target.Block, target.Row, target.Column)
		return
	}
	relLine, contentCol, hasPos := source.BlockContentPosition(target.Block, clampedLine, col)
	if block.Kind == model.BlockCode || block.Kind == model.BlockRawHTML {
		if !hasPos {
			relLine, contentCol = 0, col
		}
		if startRune, endRune, okRange := textLineColRuneRange(block.Code, relLine, contentCol); okRange {
			s.jumpToRange(target.Block, -1, -1, startRune, endRune)
			return
		}
		s.jumpTo(target.Block, -1, -1)
		return
	}
	plain := block.PlainText()
	if !hasPos {
		relLine, contentCol = 0, col
	}
	if (relLine > 0 || contentCol > 0) && plain != "" {
		if startRune, endRune, okRange := textLineColRuneRange(plain, relLine, contentCol); okRange {
			s.jumpToRange(target.Block, -1, -1, startRune, endRune)
			return
		}
	}
	s.jumpTo(target.Block, -1, -1)
}

func runeColToByteOffset(lineText string, col1 int) int {
	if col1 <= 1 {
		return 0
	}
	runeIdx := 0
	for off := range lineText {
		if runeIdx == col1-1 {
			return off
		}
		runeIdx++
	}
	return len(lineText)
}

// textLineColRuneRange maps a 0-based line index and optional 1-based rune column inside text
// to a non-empty [startRune, endRune) range for matchLineOffsetInBlock.
func textLineColRuneRange(text string, line0, col1 int) (startRune, endRune int, ok bool) {
	total := utf8.RuneCountInString(text)
	if total == 0 {
		return 0, 0, false
	}
	if line0 < 0 {
		line0 = 0
	}
	lines := strings.Split(text, "\n")
	if line0 >= len(lines) {
		line0 = len(lines) - 1
	}
	lineStart := 0
	for i := 0; i < line0; i++ {
		lineStart += utf8.RuneCountInString(lines[i]) + 1
	}
	lineLen := utf8.RuneCountInString(lines[line0])
	lineEnd := lineStart + lineLen
	if col1 > 0 {
		pos := min(lineStart+col1-1, lineEnd)
		startRune = pos
		endRune = min(pos+1, total)
		if endRune <= startRune && startRune > 0 {
			startRune--
		}
	} else {
		startRune = lineStart
		endRune = lineEnd
		if endRune <= startRune {
			if startRune < total {
				endRune = startRune + 1
			} else if startRune > 0 {
				startRune--
			}
		}
	}
	if endRune <= startRune {
		return 0, 0, false
	}
	return startRune, endRune, true
}

// JumpToBlock is used by the outline. Jumping preserves the editing caret.
// JumpToHeadingAnchor follows a "#heading" link within the note. Punctuation,
// spaces, and case are ignored so GitHub-style slugs and plain titles both match.
func (s *Session) JumpToHeadingAnchor(anchor string) {
	if dec, err := url.PathUnescape(anchor); err == nil {
		anchor = dec
	}
	footnote := strings.HasPrefix(anchor, "fn-") || strings.HasPrefix(anchor, "fnref-")
	if footnote && s.jumpToFootnote(anchor) {
		return
	}
	want := headingAnchorKey(anchor)
	if want == "" {
		s.JumpToBlock(0)
		return
	}
	for _, item := range s.Outline() {
		if headingAnchorKey(item.Title) == want {
			s.JumpToBlock(item.BlockIndex)
			return
		}
	}
	if s.onNotify != nil {
		if footnote {
			s.onNotify(theme.Tr("没有找到对应的脚注或引用", "Footnote or reference not found"), "warning")
		} else {
			s.onNotify(theme.Tr("没有找到链接指向的标题", "The linked heading was not found"), "warning")
		}
	}
}

func (s *Session) jumpToFootnote(anchor string) bool {
	if s.doc == nil {
		return false
	}
	find := func(block, row, col int, spans []model.Span) bool {
		offset := 0
		for _, sp := range spans {
			end := offset + utf8.RuneCountInString(sp.Text)
			if sp.Footnote && sp.FootnoteAnchor() == anchor {
				return s.jumpToRange(block, row, col, offset, end)
			}
			offset = end
		}
		return false
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if find(i, -1, -1, b.Spans) {
			return true
		}
		if b.Table != nil {
			for r, row := range b.Table.Rows {
				for c, cell := range row {
					if find(i, r, c, cell.Spans) {
						return true
					}
				}
			}
		}
	}
	return false
}

func headingAnchorKey(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, text)
}

func (s *Session) JumpToBlock(idx int) {
	s.jumpToOutlineBlock(idx, true)
}

func (s *Session) jumpToOutlineBlock(idx int, closeOverlay bool) bool {
	if !s.jumpTo(idx, -1, -1) {
		return false
	}
	blockID := s.doc.Blocks[idx].ID
	s.outlineSelectedBlockID = blockID
	s.outlineJumpLockID = blockID
	s.outlineJumpLockUntil = time.Time{}
	s.outlineLastClickedID = blockID
	s.outlinePreferScroll = false
	s.outlineWakeUntil = time.Time{}
	s.outlineIdleFadeAt = time.Time{}
	if closeOverlay {
		s.closeOutline(blockID)
	}
	return true
}

func (s *Session) previewOutlineBlock(idx int) bool {
	return s.jumpToOutlineBlock(idx, false)
}

func (s *Session) jumpTo(idx, row, col int) bool {
	return s.jumpToRange(idx, row, col, -1, -1)
}

func (s *Session) jumpToRange(idx, row, col, startRune, endRune int) bool {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	s.cancelPendingScrollRestore()
	s.ensureBlockUnfolded(idx)
	block := &s.doc.Blocks[idx]
	table := block.Table
	if table == nil || row < 0 || row >= len(table.Rows) || col < 0 || col >= len(table.Rows[row]) {
		row, col = -1, -1
	}
	s.jump = editorJump{
		block:     block.ID,
		row:       row,
		col:       col,
		startRune: startRune,
		endRune:   endRune,
		revision:  s.docRev,
		pending:   true,
	}
	return true
}

func (s *Session) jumpToFindMatch(m findMatch) {
	b := &s.doc.Blocks[m.BlockIdx]
	if b.Table != nil {
		if row, col, lo, hi, ok := s.tableCellRange(b, m.StartRune, m.EndRune); ok {
			s.jumpToRange(m.BlockIdx, row, col, lo, hi)
			return
		}
	}
	s.jumpToRange(m.BlockIdx, -1, -1, m.StartRune, m.EndRune)
}

func (s *Session) findJumpTopClearance() float32 {
	clearance := bui.CornerDockTopOffset(!s.embedded && !s.minimal) + bui.FindBarHeight(s.findReplaceOpen && !s.readOnly) + theme.FindBarJumpGap
	if s.findInCapsule {
		// Only a floating header and an expanded replacement can cover the text.
		clearance = s.scale(theme.Space24)
		if theme.GlassShellEnabled() {
			clearance = bui.CornerDockTopOffset(true) + theme.FindBarJumpGap - theme.Space12
		}
		if s.findReplaceOpen && !s.readOnly {
			clearance = bui.TitlebarReplaceTop() + bui.TitlebarReplaceHeight() + theme.FindBarJumpGap
		}
	}
	if r, ok := s.overlayPanelRects["find-bar"]; ok && r.H > 0 && s.scrollRect.H > 0 && r.Y >= s.scrollRect.Y {
		measured := (r.Y - s.scrollRect.Y) + r.H + theme.FindBarJumpGap
		clearance = max(clearance, measured)
	}
	if s.scrollRect.H > 0 {
		clearance = min(clearance, max(s.scrollRect.H*0.45, theme.Space24))
	}
	return clearance
}

func (s *Session) jumpTopClearance() float32 {
	if s.findOpen && !s.findBarHidden {
		return s.findJumpTopClearance()
	}
	top := s.scale(theme.Space24)
	if !s.embedded && !s.minimal && theme.GlassShellEnabled() {
		top += theme.GlassTopOverlayClear
	}
	return top
}

// canvasTopPad stays fixed while the find bar is open: the bar floats over the
// page, so opening it must not push the document down.
func (s *Session) canvasTopPad() float32 {
	if s.embedded {
		return 0
	}
	if s.notePreview {
		return s.previewPadTop
	}
	if s.minimal {
		return minimalTopPad
	}
	if s.topPadOverride > 0 {
		return s.scale(s.topPadOverride)
	}
	pad := s.scale(editorTopPad)
	if theme.GlassShellEnabled() {
		pad += theme.GlassTopOverlayClear
	}
	return pad
}

// SetCanvasTopPad overrides the document top padding (unscaled px) for hosts
// that draw their own chrome above the editor; 0 restores the default.
func (s *Session) SetCanvasTopPad(px float32) {
	s.topPadOverride = max(px, 0)
}

func (s *Session) matchLineOffsetInBlock(idx int, b *model.Block, topGap float32) float32 {
	if b == nil || s.jump.row >= 0 || s.jump.endRune <= s.jump.startRune || s.jump.startRune < 0 {
		return 0
	}
	var textW, padTop float32
	if tr, ok := s.blockTextRect(b.ID); ok && tr.W > 0 {
		textW = tr.W
		if r, okR := s.blockRect(b.ID); okR && r.H > 0 {
			padTop = min(max(tr.Y-(r.Y+topGap), 0), r.H)
		}
	} else {
		flowW := min(s.viewportWidth, s.outerFlowWidth())
		indentW := float32(b.Indent) * s.scale(editorIndentStep)
		textW = max(flowW-s.leftContentGutter()-s.rightContentInset()-indentW, 80)
	}
	var layout *ui.TextLayout
	var plain string
	if b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		if s.shouldVirtualizeReadOnlyCode(b) {
			return s.codeVirtRuneOffsetY(b.ID, b.Code, s.jump.startRune, padTop)
		}
		plain = b.Code
		layout = s.cachedShapeBlock(b.ID, plain, nil, idx, resolvedCodeFont(), s.codeFontSize(), theme.WeightRegular, 1.5, textW, false)
	} else if b.Kind != model.BlockTable && b.Kind != model.BlockImage && b.Kind != model.BlockDivider {
		plain = b.PlainText()
		fontSize, weight, lh := s.textMetrics(b.Kind)
		if st := s.jump.input; st != nil {
			if y, ok := st.MatchLineTop(plain, textW, s.jump.startRune, s.jump.endRune); ok {
				return padTop + y
			}
		}
		layout = s.cachedShapeBlock(b.ID, plain, b.Spans, idx, resolvedEditorFont(), fontSize, weight, lh, textW, true)
	}
	if layout == nil {
		return 0
	}
	u0 := utf8RuneToUTF16(plain, s.jump.startRune)
	u1 := utf8RuneToUTF16(plain, s.jump.endRune)
	if rects := layout.SelectionRects(ui.TextInputRange{Start: u0, End: u1}); len(rects) > 0 {
		return padTop + max(rects[0].Y, 0)
	}
	return 0
}

// revealJump uses the freshly laid-out row or cell. The scroll containers
// clamp to their actual extents and reveal horizontally clipped cells too.
func (s *Session) revealJump(c *ui.Context, contentTop float32) {
	s.jump.contentTop = contentTop
	// Input can rebuild the view before layout. Keep the anchor in every
	// pass so layout can apply the one-shot scroll request.
	anchor := ui.Box(c.Key("jump-anchor")).Absolute().Top(contentTop - s.jumpTopClearance()).Left(0).Right(0).
		Height(theme.Space2).IgnoreInput(true).AccessHidden(true)
	if !s.jump.pending {
		return
	}
	s.jump.pending = false
	anim := bui.JumpScrollAnimation(s.scrollRect.H > 0)
	if s.notePreview || s.jump.settles > 0 {
		anim = nil
	}
	s.jump.settleAfter = c.Now()
	if anim != nil {
		s.jump.settleAfter = s.jump.settleAfter.Add(anim.Duration)
	}
	anchor.ScrollIntoView(ui.ScrollIntoViewOptions{
		Block:     ui.ScrollStart,
		Inline:    ui.ScrollNearest,
		Animation: anim,
	})
}

func (s *Session) jumpHighlight(c *ui.Context) float32 {
	if s.jump.block == 0 {
		return 0
	}
	if s.jump.revision != s.docRev {
		s.jump = editorJump{}
		return 0
	}
	if s.jump.shownAt.IsZero() {
		s.jump.shownAt = c.Now()
	}
	fade := bui.FadeColor.Duration
	elapsed := c.Now().Sub(s.jump.shownAt)
	if elapsed < jumpHighlightHold {
		s.settleJump(c)
		switch {
		case s.jump.settles >= maxJumpSettles:
			c.After(jumpHighlightHold - elapsed)
		case !s.jump.pending && !c.Now().After(s.jump.settleAfter):
			// The scroll container requests frames while moving. When
			// already at the hit, only wake for the landing check.
			c.After(s.jump.settleAfter.Sub(c.Now()) + time.Millisecond)
		case !s.jump.pending && s.jump.row >= 0 && c.Now().Before(s.hoverScrollQuietAt):
			c.After(s.hoverScrollQuietAt.Sub(c.Now()) + time.Millisecond)
		default:
			c.AnimationFrame()
		}
		return 1
	}
	if elapsed >= jumpHighlightHold+fade {
		s.jump = editorJump{}
		return 0
	}
	c.AnimationFrame()
	return 1 - float32(elapsed-jumpHighlightHold)/float32(fade)
}
