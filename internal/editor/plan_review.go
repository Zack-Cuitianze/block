package editor

import (
	"fmt"
	"path/filepath"
	"strings"

	"block/internal/codepreview"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/textmerge"
	"block/internal/theme"
	appUi "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

// An AI plan is reviewed in place: the note keeps its original blocks (and the
// file keeps its original text) while each changed region is painted with the
// plan's version. Mind map blocks render an inline interactive diff canvas with
// per-node accept/reject while text blocks keep native inline preview.

type planPeek uint8

const (
	planPeekNone planPeek = iota
	planPeekDiff
	planPeekOrig
)

// Synthetic BlockID range for newly inserted mindmap blocks that do not yet
// exist in s.doc.Blocks, avoiding collisions with existing document block IDs.
const planInsertMindMapBaseID model.BlockID = 1 << 62

type planPageHost interface {
	AcceptPlanPage(planID, page, resolvedNew string, hasResolved bool) error
	RejectPlanPage(planID, page string) error
	UpdatePlanPageDraft(planID, page, resolvedNew string)
}

type planHunk struct {
	oldIDs     []model.BlockID
	oldBlocks  []model.Block
	oldChanged []bool
	newBlocks  []model.Block
	newChanged []bool
	peek       planPeek

	isMindMap      bool
	mindmapDiff    *mindmap.MapDiff
	mindmapBlockID model.BlockID
	mindmapBefore  string
	mindmapAfter   string
	mindmapOldBlk  *model.Block
	mindmapNewBlk  *model.Block
	mindmapTmpl    model.Block
}

type planReviewState struct {
	planID   string
	opIdx    int
	op       model.PlanOp
	origNew  string
	doc      *model.Doc
	baseMD   string
	stale    bool
	isCreate bool
	hunks    []planHunk
	lead     map[model.BlockID]int
	member   map[model.BlockID]int
	action   func() // Apply only after the document rows have finished rendering.
}

func (s *Session) planOpForNote(plan *model.BatchPlan) (int, model.PlanOp, bool) {
	if plan == nil || len(plan.Ops) == 0 {
		return -1, model.PlanOp{}, false
	}
	if s.notePath != "" {
		want := filepath.Clean(s.notePath)
		for i, op := range plan.Ops {
			name := filepath.FromSlash(op.Page)
			if filepath.Ext(name) == "" {
				name += ".md"
			}
			if filepath.Clean(filepath.Join(plan.Root, name)) == want || filepath.Clean(name) == want {
				return i, op, true
			}
		}
		for i, op := range plan.Ops {
			name := filepath.FromSlash(op.Page)
			if filepath.Ext(name) == "" {
				name += ".md"
			}
			if filepath.Base(name) == filepath.Base(want) {
				return i, op, true
			}
		}
		if len(plan.Ops) > 1 {
			return -1, model.PlanOp{}, false
		}
	}
	return 0, plan.Ops[0], true
}

// setupPlanReview aligns the plan's text with the note's current blocks.
func (s *Session) setupPlanReview(plan *model.BatchPlan) {
	opIdx, op, ok := s.planOpForNote(plan)
	if !ok || s.doc == nil || op.Decision != model.PlanDecisionPending {
		s.planReview = nil
		return
	}
	// Preserve in-progress per-node mind map decisions and viewport state when
	// revisiting the same pending page in a multi-page plan.
	if prev := s.planReview; prev != nil &&
		prev.planID == plan.ID &&
		prev.opIdx == opIdx &&
		prev.doc == s.doc &&
		prev.op.Page == op.Page &&
		prev.op.Kind == op.Kind &&
		(prev.op.New == op.New || prev.origNew == op.New) &&
		prev.baseMD == s.Markdown() {
		prev.op.Decision = op.Decision
		return
	}
	pr := &planReviewState{
		planID:   plan.ID,
		opIdx:    opIdx,
		op:       op,
		origNew:  op.New,
		doc:      s.doc,
		baseMD:   s.Markdown(),
		isCreate: op.Kind == model.PlanOpCreateNote,
	}
	s.planReview = pr
	s.rebuildPlanHunks()
	s.unfoldPlanHunks()
}

// HasPendingPlanReview reports whether this session is currently reviewing an
// unsettled page in an active AI batch plan.
func (s *Session) HasPendingPlanReview() bool {
	if s == nil || s.planReview == nil || s.activePlan == nil {
		return false
	}
	if s.planReview.opIdx >= 0 && s.planReview.opIdx < len(s.activePlan.Ops) {
		if s.activePlan.Ops[s.planReview.opIdx].Decision != model.PlanDecisionPending {
			return false
		}
	}
	return s.planReview.op.Decision == model.PlanDecisionPending
}

// ResolvedPlanPageMarkdown composes the current page's final Markdown reflecting
// all per-hunk and per-node mind map decisions. Returns ("", false) when no
// plan review is active.
func (s *Session) ResolvedPlanPageMarkdown() (string, bool) {
	if s == nil || s.planReview == nil {
		return "", false
	}
	return s.composePlanPageMarkdown(), true
}

func (s *Session) rebuildPlanHunks() {
	pr := s.planReview
	pr.hunks = nil
	pr.lead = map[model.BlockID]int{}
	pr.member = map[model.BlockID]int{}
	old := s.doc.Blocks
	if len(old) == 0 {
		return
	}
	if pr.isCreate {
		s.buildCreatePlanHunks(old)
		return
	}
	var newBlocks []model.Block
	if doc := s.parseMarkdownDoc(pr.origNew); doc != nil {
		newBlocks = doc.Blocks
	}
	// Most blocks are unchanged. Only canonicalize unequal representations
	// (e.g. alternate list markers) and memoize them during alignment.
	signatures := make(map[*model.Block]string)
	sig := func(b *model.Block) string {
		if text, ok := signatures[b]; ok {
			return text
		}
		text := strings.TrimSpace(s.serializeBlocks([]model.Block{*b}))
		signatures[b] = text
		return text
	}
	equal := func(a, b *model.Block) bool {
		if a.CleanSource == b.CleanSource && a.Dirty == b.Dirty &&
			a.QuoteNewGroup == b.QuoteNewGroup && a.QuoteSharedDepth == b.QuoteSharedDepth &&
			a.QuoteTightBefore == b.QuoteTightBefore && a.MindMapLayout == b.MindMapLayout &&
			sameExternalBlock(a, b) {
			return true
		}
		return sig(a) == sig(b)
	}
	// Review prefers insertions on ties, so match the new side first.
	newToOld := textmerge.MatchIndices(newBlocks, old, equal, sig)
	ranges := splitMindMapChangeRanges(old, newBlocks, changedBlockRanges(len(old), newToOld))
	for _, r := range ranges {
		oLo, oHi, nLo, nHi := r[0], r[1], r[2], r[3]
		padTail, padHead := false, false
		if oLo == oHi {
			// A pure insertion borrows its unchanged neighbour so it has a place to sit.
			if oHi < len(old) {
				oHi++
				nHi++
				padTail = true
			} else {
				oLo--
				nLo--
				padHead = true
			}
		}
		h := planHunk{
			oldBlocks:  cloneBlocks(old[oLo:oHi]),
			oldChanged: make([]bool, oHi-oLo),
			newBlocks:  cloneBlocks(newBlocks[nLo:nHi]),
			newChanged: make([]bool, nHi-nLo),
		}
		for i := range h.oldBlocks {
			h.oldIDs = append(h.oldIDs, old[oLo+i].ID)
			h.oldChanged[i] = !(padTail && i == len(h.oldBlocks)-1) && !(padHead && i == 0)
		}
		for i := range h.newBlocks {
			h.newChanged[i] = !(padTail && i == len(h.newBlocks)-1) && !(padHead && i == 0)
		}
		s.initMindMapHunk(&h, len(pr.hunks))
		s.addPlanHunk(h)
	}
}

func (s *Session) buildCreatePlanHunks(blocks []model.Block) {
	pr := s.planReview
	flushPlain := func(start, end int) {
		if end <= start {
			return
		}
		h := planHunk{
			newBlocks:  cloneBlocks(blocks[start:end]),
			newChanged: make([]bool, end-start),
		}
		for i := start; i < end; i++ {
			h.oldIDs = append(h.oldIDs, blocks[i].ID)
			h.newChanged[i-start] = true
		}
		s.addPlanHunk(h)
	}
	plainStart := 0
	for i := range blocks {
		if !isMindMapBlock(&blocks[i]) {
			continue
		}
		flushPlain(plainStart, i)
		b := blocks[i]
		cp := b.Clone()
		diff := mindmap.ComputeDiff("", b.Code)
		diff.SetViewMode(mindmap.DiffShowChanges)
		h := planHunk{
			oldIDs:         []model.BlockID{b.ID},
			newBlocks:      []model.Block{b.Clone()},
			newChanged:     []bool{true},
			peek:           planPeekDiff,
			isMindMap:      true,
			mindmapDiff:    diff,
			mindmapBlockID: b.ID,
			mindmapBefore:  "",
			mindmapAfter:   b.Code,
			mindmapNewBlk:  &cp,
			mindmapTmpl:    b.Clone(),
		}
		s.addPlanHunk(h)
		plainStart = i + 1
	}
	flushPlain(plainStart, len(blocks))
	_ = pr
}

// splitMindMapChangeRanges splits mixed change ranges that contain adjacent
// mindmap and non-mindmap edits into independent ranges whenever each split
// sub-range owns at least one distinct old block.
func splitMindMapChangeRanges(old, next []model.Block, ranges [][4]int) [][4]int {
	var out [][4]int
	var split func(r [4]int)
	split = func(r [4]int) {
		oLo, oHi, nLo, nHi := r[0], r[1], r[2], r[3]
		if oHi-oLo <= 1 && nHi-nLo <= 1 {
			out = append(out, r)
			return
		}
		oldMM, newMM := -1, -1
		for i := oLo; i < oHi; i++ {
			if isMindMapBlock(&old[i]) {
				oldMM = i
				break
			}
		}
		for j := nLo; j < nHi; j++ {
			if isMindMapBlock(&next[j]) {
				newMM = j
				break
			}
		}
		if oldMM >= 0 && newMM >= 0 {
			leftHasContent := oldMM > oLo || newMM > nLo
			rightHasContent := oHi > oldMM+1 || nHi > newMM+1
			leftSafe := !leftHasContent || oldMM > oLo
			rightSafe := !rightHasContent || oHi > oldMM+1
			if leftSafe && rightSafe && (leftHasContent || rightHasContent) {
				if leftHasContent {
					split([4]int{oLo, oldMM, nLo, newMM})
				}
				out = append(out, [4]int{oldMM, oldMM + 1, newMM, newMM + 1})
				if rightHasContent {
					split([4]int{oldMM + 1, oHi, newMM + 1, nHi})
				}
				return
			}
		} else if oldMM >= 0 && newMM < 0 && oHi-oLo > 1 {
			// Deleted mindmap adjacent to edited non-mindmap blocks.
			if oldMM == oLo {
				out = append(out, [4]int{oldMM, oldMM + 1, nLo, nLo})
				split([4]int{oldMM + 1, oHi, nLo, nHi})
				return
			}
			if oldMM == oHi-1 {
				split([4]int{oLo, oldMM, nLo, nHi})
				out = append(out, [4]int{oldMM, oldMM + 1, nHi, nHi})
				return
			}
		}
		out = append(out, r)
	}
	for _, r := range ranges {
		split(r)
	}
	return out
}

func (s *Session) initMindMapHunk(h *planHunk, hunkIdx int) {
	var oldMM, newMM *model.Block
	oldChangedCount, newChangedCount := 0, 0
	for i := range h.oldBlocks {
		if !h.oldChanged[i] {
			continue
		}
		oldChangedCount++
		if !isMindMapBlock(&h.oldBlocks[i]) {
			return
		}
		oldMM = &h.oldBlocks[i]
	}
	for i := range h.newBlocks {
		if !h.newChanged[i] {
			continue
		}
		newChangedCount++
		if !isMindMapBlock(&h.newBlocks[i]) {
			return
		}
		newMM = &h.newBlocks[i]
	}
	if oldChangedCount > 1 || newChangedCount > 1 || (oldMM == nil && newMM == nil) {
		return
	}
	h.isMindMap = true
	h.peek = planPeekDiff
	if oldMM != nil {
		h.mindmapBefore = oldMM.Code
		h.mindmapBlockID = oldMM.ID
		cp := oldMM.Clone()
		h.mindmapOldBlk = &cp
		h.mindmapTmpl = oldMM.Clone()
	}
	if newMM != nil {
		h.mindmapAfter = newMM.Code
		cp := newMM.Clone()
		h.mindmapNewBlk = &cp
		h.mindmapTmpl = newMM.Clone()
	}
	if h.mindmapBlockID == 0 {
		h.mindmapBlockID = planInsertMindMapBaseID + model.BlockID(hunkIdx+1)
	}
	diff := mindmap.ComputeDiff(h.mindmapBefore, h.mindmapAfter)
	diff.SetViewMode(mindmap.DiffShowChanges)
	h.mindmapDiff = diff
}

func (h *planHunk) resolvedMindMapCode() string {
	if !h.isMindMap || h.mindmapDiff == nil {
		return ""
	}
	return h.mindmapDiff.ComposeMarkdown()
}

func (h *planHunk) resolvedMindMapBlocks() []model.Block {
	composed := h.resolvedMindMapCode()
	if strings.TrimSpace(composed) == "" {
		return nil
	}
	if h.mindmapNewBlk != nil && composed == h.mindmapAfter {
		return []model.Block{h.mindmapNewBlk.Clone()}
	}
	if h.mindmapOldBlk != nil && composed == h.mindmapBefore {
		return []model.Block{h.mindmapOldBlk.Clone()}
	}
	blk := h.mindmapTmpl.Clone()
	blk.Kind = model.BlockCode
	if codepreview.CanonicalLanguage(blk.Language) != "mindmap" {
		blk.Language = "mindmap"
	}
	blk.Code = composed
	blk.Dirty = true
	blk.CleanSource = ""
	return []model.Block{blk}
}

func (s *Session) serializeDocBlocks(blocks []model.Block) string {
	if len(blocks) == 0 {
		return ""
	}
	trailing := "\n"
	if s.doc != nil {
		trailing = s.doc.TrailingLine
	}
	doc := &model.Doc{Blocks: blocks, TrailingLine: trailing}
	if s.codec != nil {
		return s.codec.Serialize(doc)
	}
	return fallbackSerialize(doc)
}

func (s *Session) composePlanPageMarkdown() string {
	pr := s.planReview
	if pr == nil {
		return ""
	}
	hasModifiedMindMap := false
	for i := range pr.hunks {
		h := &pr.hunks[i]
		if h.isMindMap && h.mindmapDiff != nil && h.resolvedMindMapCode() != h.mindmapAfter {
			hasModifiedMindMap = true
			break
		}
	}
	if !hasModifiedMindMap || s.doc == nil {
		return pr.origNew
	}
	var out []model.Block
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		k, isMember := pr.member[b.ID]
		if !isMember {
			out = append(out, b.Clone())
			continue
		}
		if leadK, isLead := pr.lead[b.ID]; !isLead || leadK != k {
			continue
		}
		h := &pr.hunks[k]
		if !h.isMindMap {
			out = append(out, cloneBlocks(h.newBlocks)...)
			continue
		}
		if pr.isCreate {
			out = append(out, h.resolvedMindMapBlocks()...)
			continue
		}
		before, after := h.anchorBlocks(false)
		if before != nil {
			out = append(out, before.Clone())
		}
		out = append(out, h.resolvedMindMapBlocks()...)
		if after != nil {
			out = append(out, after.Clone())
		}
	}
	return s.serializeDocBlocks(out)
}

func (s *Session) syncResolvedPlanToActiveOp() {
	pr := s.planReview
	if pr == nil {
		return
	}
	resolved := s.composePlanPageMarkdown()
	pr.op.New = resolved
	if s.activePlan != nil && pr.opIdx >= 0 && pr.opIdx < len(s.activePlan.Ops) {
		s.activePlan.Ops[pr.opIdx].New = resolved
	}
	if s.activePlan != nil && s.host != nil {
		if h, ok := s.host.(interface {
			UpdatePlanPageDraft(planID, page, resolvedNew string)
		}); ok {
			h.UpdatePlanPageDraft(s.activePlan.ID, pr.op.Page, resolved)
		}
	}
}

func (h *planHunk) anchorBlocks(isCreate bool) (before, after *model.Block) {
	if !isCreate && len(h.oldBlocks) == 1 && !h.oldChanged[0] {
		if len(h.newChanged) > 0 && !h.newChanged[0] {
			return &h.oldBlocks[0], nil
		}
		return nil, &h.oldBlocks[0]
	}
	return nil, nil
}

func (s *Session) addPlanHunk(h planHunk) {
	pr := s.planReview
	if len(h.oldIDs) == 0 {
		return
	}
	k := len(pr.hunks)
	pr.hunks = append(pr.hunks, h)
	pr.lead[h.oldIDs[0]] = k
	for _, id := range h.oldIDs {
		pr.member[id] = k
	}
}

func cloneBlocks(src []model.Block) []model.Block {
	out := make([]model.Block, len(src))
	for i := range src {
		out[i] = src[i].Clone()
	}
	return out
}

// changedBlockRanges returns [oldLo, oldHi, newLo, newHi] for each change.
func changedBlockRanges(oldLen int, newToOld []int) [][4]int {
	var out [][4]int
	old, next := 0, 0
	for j, i := range newToOld {
		if i < 0 {
			continue
		}
		if old != i || next != j {
			out = append(out, [4]int{old, i, next, j})
		}
		old, next = i+1, j+1
	}
	if old != oldLen || next != len(newToOld) {
		out = append(out, [4]int{old, oldLen, next, len(newToOld)})
	}
	return out
}

// unfoldPlanHunks opens folded sections that would hide a pending change.
func (s *Session) unfoldPlanHunks() {
	pr := s.planReview
	if pr == nil || len(s.folded) == 0 {
		return
	}
	for idx := range s.doc.Blocks {
		if _, ok := pr.member[s.doc.Blocks[idx].ID]; !ok || !s.isBlockHiddenByFold(idx) {
			continue
		}
		for h := 0; h < idx; h++ {
			head := &s.doc.Blocks[h]
			if head.Kind.IsHeading() && s.folded[head.ID] && idx < s.foldSectionEnd(h) {
				delete(s.folded, head.ID)
				delete(s.foldTails, head.ID)
			}
		}
	}
}

// syncPlanReview marks the review stale when the note was reloaded underneath it.
func (s *Session) syncPlanReview() {
	pr := s.planReview
	if pr == nil {
		return
	}
	if s.activePlan != nil && pr.opIdx >= 0 && pr.opIdx < len(s.activePlan.Ops) {
		if s.activePlan.Ops[pr.opIdx].Decision != model.PlanDecisionPending {
			s.planReview = nil
			return
		}
	}
	if pr.doc == s.doc {
		return
	}
	pr.doc = s.doc
	if s.Markdown() != pr.baseMD {
		pr.stale = true
	}
	s.rebuildPlanHunks()
	s.unfoldPlanHunks()
}

// ApplyAcceptedDoc swaps in an accepted plan's document as one undo step,
// so ⌘Z returns to the text before the plan while SetDoc preserves matched
// block IDs (and mindmap viewport/zoom/sheet/fold state).
func (s *Session) ApplyAcceptedDoc(doc *model.Doc) {
	if s == nil {
		return
	}
	prev := s.captureUndoSnapshot()
	undo := s.undoStack
	s.SetDoc(doc)
	s.undoStack = undo
	s.pushUndoSnapshot(prev)
}

func (s *Session) isPlanReviewMember(id model.BlockID) bool {
	if s.planReview == nil {
		return false
	}
	_, ok := s.planReview.member[id]
	return ok
}

func (s *Session) renderPlanAnchorBlock(c *ui.Context, b *model.Block) {
	if b == nil {
		return
	}
	if isMindMapBlock(b) {
		s.renderMindMapCodeBlock(c, s.blockIndexByID(b.ID), b, false, false, true)
		return
	}
	s.renderPreviewNativeBlock(c, -1, b, b.ListIndex)
}

// renderPlanReviewRow draws a pending hunk in place of its original blocks.
func (s *Session) renderPlanReviewRow(c *ui.Context, idx int, meta frameBlockMeta) (handled, hovered bool) {
	pr := s.planReview
	if pr == nil {
		return false, false
	}
	id := s.doc.Blocks[idx].ID
	k, isMember := pr.member[id]
	if !isMember {
		return false, false
	}
	if leadK, isLead := pr.lead[id]; !isLead || leadK != k {
		return true, false
	}
	h := &pr.hunks[k]
	if h.isMindMap && h.mindmapDiff != nil {
		return s.renderMindMapPlanReviewRow(c, id, meta, k, h)
	}
	pal := theme.Ocean()

	type item struct {
		b    *model.Block
		tint ui.Color
	}
	var items []item
	// A pure insertion borrows a neighbouring block for layout only. Keep it outside the review border.
	before, after := h.anchorBlocks(pr.isCreate)
	if h.peek != planPeekNone {
		for i := range h.oldBlocks {
			if h.oldChanged[i] {
				it := item{b: &h.oldBlocks[i]}
				if h.peek == planPeekDiff {
					it.tint = pal.DiffDelBG
				}
				items = append(items, it)
			}
		}
	}
	if h.peek != planPeekOrig {
		for i := range h.newBlocks {
			if h.newChanged[i] {
				it := item{b: &h.newBlocks[i]}
				if h.peek == planPeekDiff {
					it.tint = pal.DiffAddBG
				}
				items = append(items, it)
			}
		}
	}

	var first *model.Block
	if len(items) > 0 {
		first = items[0].b
	} else {
		first = &h.oldBlocks[0]
	}
	if before != nil {
		first = before
	}
	topGap := max(s.blockGap(meta.PrevVisible, first), s.scale(theme.Space6))
	leftGutter := s.leftContentGutter()
	row := ui.Column(c.Key(fmt.Sprintf("plan-hunk-%d", id))).FillWidth().
		Padding(topGap, s.rightContentInset(), 0, leftGutter)
	s.recordBlockLayoutBounds(id, row)

	lineColor := pal.Accent
	if pr.stale {
		lineColor = pal.Hairline
	}
	minH := s.scale(theme.HeightCompact)
	row.DrawOver(func(_ *ui.Painter, r ui.Rect) { s.recordBlockWinRect(id, r) })
	row.Children(func() {
		if before != nil {
			s.renderPlanAnchorBlock(c, before)
		}
		panel := ui.Column(c.Key("plan-panel")).FillWidth().MarginY(theme.Space4).
			Radius(theme.RadiusMD).Border(1, pal.SelectedBorder).Clip()
		appUi.Probe(panel, fmt.Sprintf("plan-hunk-%d", k))
		panel.Children(func() {
			s.renderPlanReviewHeader(c, h, k)
			ui.Box(c).FillWidth().Height(1).Background(pal.Hairline)
			ui.Column(c).FillWidth().Padding(theme.Space8, theme.Space10).Children(func() {
				if len(items) == 0 {
					// Removed blocks leave a thin dashed placeholder.
					ui.Box(c.Key("plan-del-mark")).FillWidth().Height(minH).Draw(func(p *ui.Painter, r ui.Rect) {
						y := r.Y + r.H*0.5
						dash, gap := s.scale(6), s.scale(4)
						for x := r.X; x < r.X+r.W; x += dash + gap {
							p.Fill(ui.Rect{X: x, Y: y, W: min(dash, r.X+r.W-x), H: 1}, lineColor, 0)
						}
					})
					return
				}
				numByIndent := map[int]int{}
				for i, it := range items {
					blk := it.b
					numRun := 0
					if blk.Kind == model.BlockNumbered {
						if blk.ListIndex > 0 && numByIndent[blk.Indent] == 0 {
							numByIndent[blk.Indent] = blk.ListIndex
						} else {
							numByIndent[blk.Indent]++
						}
						numRun = numByIndent[blk.Indent]
					} else if !blk.Kind.IsList() {
						clear(numByIndent)
					}
					gap := float32(0)
					if i > 0 {
						gap = s.blockGap(items[i-1].b, blk)
					}
					slot := ui.Box(c.Key(fmt.Sprintf("plan-slot-%d", i))).FillWidth().Padding(gap, 0, 0, 0)
					slot.Children(func() {
						inner := ui.Box(c).FillWidth()
						if it.tint != (ui.Color{}) {
							inner.Background(it.tint).Radius(theme.RadiusXS)
						}
						inner.Children(func() {
							s.renderPreviewNativeBlock(c, i, blk, numRun)
						})
					})
				}
			})
		})
		if after != nil {
			s.renderPlanAnchorBlock(c, after)
		}
	})
	return true, row.Hovered()
}

func (s *Session) renderMindMapPlanReviewRow(c *ui.Context, id model.BlockID, meta frameBlockMeta, k int, h *planHunk) (handled, hovered bool) {
	pr := s.planReview
	pal := theme.Ocean()
	before, after := h.anchorBlocks(pr.isCreate)
	first := &h.mindmapTmpl
	if before != nil {
		first = before
	}
	topGap := max(s.blockGap(meta.PrevVisible, first), s.scale(theme.Space6))
	leftGutter := s.leftContentGutter()
	row := ui.Column(c.Key(fmt.Sprintf("plan-hunk-%d", id))).FillWidth().
		Padding(topGap, s.rightContentInset(), 0, leftGutter)
	s.recordBlockLayoutBounds(id, row)
	row.DrawOver(func(_ *ui.Painter, r ui.Rect) { s.recordBlockWinRect(id, r) })
	row.Children(func() {
		if before != nil {
			s.renderPlanAnchorBlock(c, before)
		}
		panel := ui.Column(c.Key("plan-mindmap-panel")).FillWidth().MarginY(theme.Space4).
			Radius(theme.RadiusMD).Border(1, pal.SelectedBorder).Background(pal.Paper).Clip()
		appUi.Probe(panel, fmt.Sprintf("plan-hunk-%d", k))
		panel.Children(func() {
			appUi.WithMenuScale(1, func() {
				s.renderMindMapPlanReviewHeader(c, h, k)
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.Hairline)
			st := s.mindMapState(h.mindmapBlockID)
			st.SetEditorBounds(s.editorRect)
			cfg := s.effectiveMindMapConfig()
			elemID := fmt.Sprintf("plan-mm-%d", h.mindmapBlockID)
			appUi.WithMenuScale(1, func() {
				st.RenderDiffInline(c, elemID, h.mindmapDiff, cfg, mindmap.DiffCallbacks{
					OnDecision: func(sheetIdx int, entryID int, dec mindmap.DiffDecision) {
						h.mindmapDiff.SetDecision(sheetIdx, entryID, dec)
						s.syncResolvedPlanToActiveOp()
						c.Invalidate()
					},
					OnSheet: func(sheetIdx int) {
						h.mindmapDiff.SetActiveSheet(sheetIdx)
						c.Invalidate()
					},
					OnDocumentScroll: s.ForwardDocumentScroll,
				})
			})
		})
		if after != nil {
			s.renderPlanAnchorBlock(c, after)
		}
	})
	return true, row.Hovered()
}

func (s *Session) renderMindMapPlanReviewHeader(c *ui.Context, h *planHunk, k int) {
	pr := s.planReview
	pal := theme.Ocean()
	key := fmt.Sprintf("plan-mm-review-%d-", k)
	stats := h.mindmapDiff.Stats()
	bar := ui.Row(c.Key(key+"bar")).FillWidth().Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Padding(theme.Space6, theme.Space8).Gap(theme.Space6).Background(pal.Hover)
	appUi.DisableContextMenu(bar)
	appUi.Probe(bar, "plan-mindmap-review-bar")
	bar.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
			ui.Text(c, theme.Tr("思维导图", "Mind Map")).
				FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
			if stats.Added > 0 {
				ui.Text(c, fmt.Sprintf("+%d", stats.Added)).
					FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(pal.DiffAddFG).SingleLine()
			}
			if stats.Modified > 0 {
				ui.Text(c, fmt.Sprintf("~%d", stats.Modified)).
					FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
			}
			if stats.Deleted > 0 {
				ui.Text(c, fmt.Sprintf("-%d", stats.Deleted)).
					FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(pal.DiffDelFG).SingleLine()
			}
		})
		ui.Row(c).Wrap().MinWidth(0).AlignItems(ui.Center).Justify(ui.End).Gap(theme.Space4).Children(func() {
			viewIdx := 0
			if h.mindmapDiff.ViewMode() == mindmap.DiffShowAfter {
				viewIdx = 1
			}
			if appUi.SegmentedControlWithOptions(c, key+"view", &viewIdx, []appUi.SegmentOption{
				{Label: theme.Tr("差异", "Diff")},
				{Label: theme.Tr("改后", "After")},
			}, appUi.SegmentedControlOptions{TrackHeight: theme.HeightCompact}) {
				if viewIdx == 1 {
					h.mindmapDiff.SetViewMode(mindmap.DiffShowAfter)
					h.peek = planPeekNone
				} else {
					h.mindmapDiff.SetViewMode(mindmap.DiffShowChanges)
					h.peek = planPeekDiff
				}
				c.Invalidate()
			}
			isSinglePageSingleHunk := s.activePlan != nil && len(s.activePlan.Ops) <= 1 && len(pr.hunks) == 1
			rejectBtn := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
				ID: key + "reject", Label: theme.Tr("撤回", "Reject"), Style: appUi.ButtonGhost, CompactText: true,
				Height: theme.HeightCompact, PaddingX: theme.Space8, Radius: theme.RadiusSM,
			})
			if rejectBtn.Clicked() {
				if isSinglePageSingleHunk {
					pr.action = s.rejectActivePlan
				} else {
					h.mindmapDiff.RejectAll()
					s.syncResolvedPlanToActiveOp()
					c.Invalidate()
				}
			}
			acceptDisabled := isSinglePageSingleHunk && !s.canAcceptPlan()
			acceptBtn := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
				ID: key + "accept", Label: theme.Tr("保留", "Keep"), Style: appUi.ButtonPrimary, Disabled: acceptDisabled, CompactText: true,
				Height: theme.HeightCompact, PaddingX: theme.Space8, Radius: theme.RadiusSM,
			})
			if acceptBtn.Clicked() && !acceptDisabled {
				if isSinglePageSingleHunk {
					pr.action = s.acceptAllActivePlan
				} else {
					h.mindmapDiff.AcceptAll()
					s.syncResolvedPlanToActiveOp()
					c.Invalidate()
				}
			}
		})
	})
}

func (s *Session) renderPlanReviewHeader(c *ui.Context, h *planHunk, k int) {
	pr := s.planReview
	key := fmt.Sprintf("plan-review-%d-", k)
	bar := ui.Row(c.Key(key+"bar")).FillWidth().Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Padding(theme.Space6, theme.Space8).Gap(theme.Space6).Background(theme.Ocean().Hover)
	appUi.DisableContextMenu(bar)
	appUi.Probe(bar, "plan-review-bar")
	bar.Children(func() {
		if !pr.isCreate {
			mode := int(h.peek)
			if appUi.SegmentedControlWithOptions(c, key+"mode", &mode, []appUi.SegmentOption{
				{Label: theme.Tr("修改后", "Edited")},
				{Label: theme.Tr("差异", "Diff")},
				{Label: theme.Tr("原文", "Original")},
			}, appUi.SegmentedControlOptions{TrackHeight: theme.HeightCompact}) {
				h.peek = planPeek(mode)
				c.Invalidate()
			}
		} else {
			ui.Text(c, theme.Tr("新建预览", "Create preview")).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
		}
		ui.Row(c).Wrap().MinWidth(0).Justify(ui.End).Gap(theme.Space4).Children(func() {
			button := func(id, label string, style appUi.ActionButtonStyle, disabled bool, action func()) {
				btn := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
					ID: key + id, Label: label, Style: style, Disabled: disabled, CompactText: true,
					Height: theme.HeightCompact, PaddingX: theme.Space8, Radius: theme.RadiusSM,
				})
				if btn.Clicked() && !disabled {
					pr.action = action
				}
			}
			button("retry", theme.Tr("重试", "Retry"), appUi.ButtonGhost, !s.canRetryPlan(), s.retryActivePlan)
			button("reject", theme.Tr("全部拒绝", "Reject all"), appUi.ButtonGhost, false, s.rejectActivePlan)
			button("accept", theme.Tr("全部接受", "Accept all"), appUi.ButtonPrimary, !s.canAcceptPlan(), s.acceptAllActivePlan)
		})
	})
}

// canAcceptPlan: a stale review or a read-only note can only be rejected or retried.
func (s *Session) canAcceptPlan() bool {
	return s.planReview != nil && !s.planReview.stale && !s.planBaseReadOnly
}

func (s *Session) planPageHost() (planPageHost, bool) {
	if s.host == nil {
		return nil, false
	}
	h, ok := s.host.(planPageHost)
	return h, ok
}

func (s *Session) acceptAllActivePlan() {
	s.syncResolvedPlanToActiveOp()
	s.acceptActivePlan()
}

func (s *Session) acceptCurrentPlanPage() {
	if s.activePlan == nil || !s.canAcceptPlan() {
		return
	}
	s.syncResolvedPlanToActiveOp()
	if len(s.activePlan.Ops) > 1 {
		if h, ok := s.planPageHost(); ok {
			resolved, hasResolved := s.ResolvedPlanPageMarkdown()
			_ = h.AcceptPlanPage(s.activePlan.ID, s.planReview.op.Page, resolved, hasResolved)
			return
		}
	}
	s.acceptActivePlan()
}

func (s *Session) rejectCurrentPlanPage() {
	if s.activePlan == nil {
		return
	}
	if s.planReview != nil && len(s.activePlan.Ops) > 1 {
		if h, ok := s.planPageHost(); ok {
			_ = h.RejectPlanPage(s.activePlan.ID, s.planReview.op.Page)
			return
		}
	}
	s.rejectActivePlan()
}

func (s *Session) planRetryHost() (interface{ RetryBatchPlan(string) error }, bool) {
	if s.host == nil {
		return nil, false
	}
	h, ok := s.host.(interface{ RetryBatchPlan(string) error })
	return h, ok
}

func (s *Session) canRetryPlan() bool {
	_, ok := s.planRetryHost()
	return ok && s.activePlan != nil
}

func (s *Session) retryActivePlan() {
	h, ok := s.planRetryHost()
	if !ok || s.activePlan == nil {
		return
	}
	_ = h.RetryBatchPlan(s.activePlan.ID)
}

// handlePlanReviewShortcuts: ⌘⏎ accepts and ⌘⌫ rejects the current pending plan page
// (or the whole plan for single-page plans).
func (s *Session) handlePlanReviewShortcuts(c *ui.Context, annotInputFocused bool) {
	if s.planReview == nil || s.activePlan == nil || annotInputFocused {
		return
	}
	if !s.HasFocus(c) && c.FocusTakesText() {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyEnter) {
		if s.canAcceptPlan() {
			s.acceptCurrentPlanPage()
		}
	} else if c.Shortcut(ui.Cmd, ui.KeyBackspace) {
		s.rejectCurrentPlanPage()
	}
}
