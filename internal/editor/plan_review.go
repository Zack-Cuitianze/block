package editor

import (
	"fmt"
	"path/filepath"
	"strings"

	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

// An AI plan is reviewed in place: the note keeps its original blocks (and the
// file keeps its original text) while each changed region is painted with the
// plan's version. The whole plan is accepted or rejected at once.

type planPeek uint8

const (
	planPeekNone planPeek = iota
	planPeekDiff
	planPeekOrig
)

type planHunk struct {
	oldIDs     []model.BlockID
	oldBlocks  []model.Block
	oldChanged []bool
	newBlocks  []model.Block
	newChanged []bool
	peek       planPeek
}

type planReviewState struct {
	op       model.PlanOp
	doc      *model.Doc
	baseMD   string
	stale    bool
	isCreate bool
	hunks    []planHunk
	lead     map[model.BlockID]int
	member   map[model.BlockID]int
	action   func() // Apply only after the document rows have finished rendering.
}

func (s *Session) planOpForNote(plan *model.BatchPlan) (model.PlanOp, bool) {
	if plan == nil || len(plan.Ops) == 0 {
		return model.PlanOp{}, false
	}
	if len(plan.Ops) > 1 && s.notePath != "" {
		want := filepath.Clean(s.notePath)
		for _, op := range plan.Ops {
			name := filepath.FromSlash(op.Page)
			if filepath.Ext(name) == "" {
				name += ".md"
			}
			if filepath.Clean(filepath.Join(plan.Root, name)) == want || filepath.Base(name) == filepath.Base(want) {
				return op, true
			}
		}
	}
	return plan.Ops[0], true
}

// setupPlanReview aligns the plan's text with the note's current blocks.
func (s *Session) setupPlanReview(plan *model.BatchPlan) {
	s.planReview = nil
	op, ok := s.planOpForNote(plan)
	if !ok || s.doc == nil {
		return
	}
	pr := &planReviewState{op: op, doc: s.doc, baseMD: s.Markdown(), isCreate: op.Kind == model.PlanOpCreateNote}
	s.planReview = pr
	s.rebuildPlanHunks()
	s.unfoldPlanHunks()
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
		h := planHunk{newBlocks: cloneBlocks(old), newChanged: make([]bool, len(old))}
		for i := range old {
			h.oldIDs = append(h.oldIDs, old[i].ID)
			h.newChanged[i] = true
		}
		s.addPlanHunk(h)
		return
	}
	var newBlocks []model.Block
	if doc := s.parseMarkdownDoc(pr.op.New); doc != nil {
		newBlocks = doc.Blocks
	}
	sig := func(b model.Block) string {
		return strings.TrimSpace(s.serializeBlocks([]model.Block{b}))
	}
	a := make([]string, len(old))
	for i := range old {
		a[i] = sig(old[i])
	}
	b := make([]string, len(newBlocks))
	for i := range newBlocks {
		b[i] = sig(newBlocks[i])
	}
	for _, r := range alignBlockSigs(a, b) {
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
		s.addPlanHunk(h)
	}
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

// alignBlockSigs returns changed ranges [oldLo, oldHi, newLo, newHi] between two block lists.
func alignBlockSigs(a, b []string) [][4]int {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if len(ma) == 0 && len(mb) == 0 {
		return nil
	}
	if len(ma) == 0 || len(mb) == 0 || len(ma)*len(mb) > 4_000_000 {
		return [][4]int{{pre, pre + len(ma), pre, pre + len(mb)}}
	}
	n, m := len(ma), len(mb)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if ma[i] == mb[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out [][4]int
	i, j := 0, 0
	startI, startJ := -1, -1
	flush := func() {
		if startI >= 0 {
			out = append(out, [4]int{pre + startI, pre + i, pre + startJ, pre + j})
			startI, startJ = -1, -1
		}
	}
	for i < n || j < m {
		switch {
		case i < n && j < m && ma[i] == mb[j]:
			flush()
			i++
			j++
		default:
			if startI < 0 {
				startI, startJ = i, j
			}
			if j < m && (i >= n || lcs[i][j+1] >= lcs[i+1][j]) {
				j++
			} else {
				i++
			}
		}
	}
	flush()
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
	if pr == nil || pr.doc == s.doc {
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
// so ⌘Z returns to the text before the plan.
func (s *Session) ApplyAcceptedDoc(doc *model.Doc) {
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
	if pr.lead[id] != k {
		return true, false
	}
	h := &pr.hunks[k]
	pal := theme.Ocean()

	type item struct {
		b    *model.Block
		tint ui.Color
	}
	var items []item
	// A pure insertion borrows a neighbouring block for layout only. Keep it outside the review border.
	var before, after *model.Block
	if !pr.isCreate && len(h.oldBlocks) == 1 && !h.oldChanged[0] {
		if !h.newChanged[0] {
			before = &h.oldBlocks[0]
		} else {
			after = &h.oldBlocks[0]
		}
	}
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
			s.renderPreviewNativeBlock(c, -1, before, before.ListIndex)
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
			s.renderPreviewNativeBlock(c, -1, after, after.ListIndex)
		}
	})
	return true, row.Hovered()
}

func (s *Session) renderPlanReviewHeader(c *ui.Context, h *planHunk, k int) {
	pr := s.planReview
	key := fmt.Sprintf("plan-review-%d-", k)
	bar := ui.Row(c.Key(key+"bar")).FillWidth().Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Padding(theme.Space6, theme.Space8).Gap(theme.Space6).Background(theme.Ocean().Hover)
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
			button("accept", theme.Tr("全部接受", "Accept all"), appUi.ButtonPrimary, !s.canAcceptPlan(), s.acceptActivePlan)
		})
	})
}

// canAcceptPlan: a stale review or a read-only note can only be rejected or retried.
func (s *Session) canAcceptPlan() bool {
	return s.planReview != nil && !s.planReview.stale && !s.planBaseReadOnly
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

// handlePlanReviewShortcuts: ⌘⏎ accepts and ⌘⌫ rejects the pending plan.
func (s *Session) handlePlanReviewShortcuts(c *ui.Context, annotInputFocused bool) {
	if s.planReview == nil || s.activePlan == nil || annotInputFocused {
		return
	}
	if !s.HasFocus(c) && c.FocusTakesText() {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyEnter) {
		if s.canAcceptPlan() {
			s.acceptActivePlan()
		}
	} else if c.Shortcut(ui.Cmd, ui.KeyBackspace) {
		s.rejectActivePlan()
	}
}
