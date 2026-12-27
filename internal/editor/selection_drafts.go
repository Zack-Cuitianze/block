package editor

import (
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func draftTargetChangedMessage() string {
	return theme.Tr("原选区已变化，请复制草稿后重新选择", "Selection changed. Copy your draft and select again.")
}

func draftRecoveryAnchor(vp ui.Rect) ui.Rect {
	return ui.Rect{X: vp.X, Y: vp.Y + bui.MenuPx(theme.Space12), W: vp.W, H: 1}
}

func renderDraftWarning(c *ui.Context, message string) {
	ui.Text(c, message).FillWidth().FontSize(bui.MenuPx(theme.FontSmall)).TextColor(theme.Ocean().Danger).
		Padding(0, bui.MenuPx(theme.Space10), bui.MenuPx(theme.Space8), bui.MenuPx(theme.Space10))
}

// Find temporarily uses the editor selection for its matches. Restore the
// draft's target, never the currently highlighted search result.
func (s *Session) resumeDraftAfterFind() bool {
	var a, b Position
	switch {
	case s.toolbarInputOpen():
		t := s.toolbarTarget
		s.toolbarTargetChanged = s.toolbarTargetChanged || t.rev != s.docRev
		s.linkFocusPending = s.toolbarPop == "link"
		s.commentFocusPending = s.toolbarPop == "comment"
		if s.toolbarTargetChanged {
			return true
		}
		s.SelectRange(t.anchor.Block, t.anchor.Offset, t.head.Block, t.head.Offset)
		a, b = s.orderedSelection()
	case s.inlineAI != nil:
		ai := s.inlineAI
		s.refreshInlineAITarget()
		if ai.Status == aiStatusThinking {
			return true
		}
		ai.FocusPending = true
		if ai.TargetChanged {
			return true
		}
		head := ai.TargetHead
		s.SelectRange(head.Block, head.Offset, head.Block, head.Offset)
		a, b = orderedPositions(ai.TargetAnchor, head)
	default:
		return false
	}
	s.focusPending, s.multiSelFocusPending = false, false
	s.jump = editorJump{}
	if _, _, visible := s.rangeAnchorRect(s.scrollRect, a, b); visible || a == b && overlapsViewport(s.blockRectValue(s.doc.Blocks[a.Block].ID), s.scrollRect) {
		return true
	}
	if a.Block != b.Block {
		b.Offset = s.blockSelectionLen(a.Block)
	}
	s.jumpToFindMatch(findMatch{BlockIdx: a.Block, StartRune: a.Offset, EndRune: b.Offset})
	return true
}

// Unlike a caret, a draft cannot be moved to a nearby block on a best-effort
// basis. Every selected block must survive in order with nothing inserted
// between them. A new or removed copy of an endpoint can make even an exact
// LCS match ambiguous.
func remapDraftRange(old, next []model.Block, newOf []int, anchor, head Position) (Position, Position, bool) {
	a, b := orderedPositions(anchor, head)
	if a.Block < 0 || b.Block >= len(newOf) || newOf[a.Block] < 0 {
		return anchor, head, false
	}
	for i := a.Block; i <= b.Block; i++ {
		if newOf[i] != newOf[a.Block]+i-a.Block {
			return anchor, head, false
		}
	}
	if ambiguousDraftBlock(old, next, newOf, a.Block) || b.Block != a.Block && ambiguousDraftBlock(old, next, newOf, b.Block) {
		return anchor, head, false
	}
	anchor.Block = newOf[anchor.Block]
	head.Block = newOf[head.Block]
	return anchor, head, true
}

// Bound the ambiguity check by the nearest distinct, matched neighbours.
// A copy added in an unrelated section cannot displace this target.
func ambiguousDraftBlock(old, next []model.Block, newOf []int, idx int) bool {
	left, right := idx-1, idx+1
	for left >= 0 && (newOf[left] < 0 || sameExternalBlock(&old[idx], &old[left])) {
		left--
	}
	for right < len(old) && (newOf[right] < 0 || sameExternalBlock(&old[idx], &old[right])) {
		right++
	}
	lo, hi := 0, len(next)
	if left >= 0 {
		lo = newOf[left] + 1
	}
	if right < len(old) {
		hi = newOf[right]
	}
	count := func(blocks []model.Block) int {
		n := 0
		for i := range blocks {
			if sameExternalBlock(&old[idx], &blocks[i]) {
				n++
			}
		}
		return n
	}
	return count(old[left+1:right]) != count(next[lo:hi])
}

// Called after matchExternalBlocks has carried over stable IDs and the new
// revision is installed. No focus request should escape a surviving draft.
func (s *Session) remapSelectionDrafts(old []model.Block, newOf []int) {
	if s.toolbarInputOpen() && !s.toolbarTargetChanged {
		t := &s.toolbarTarget
		a, b, ok := remapDraftRange(old, s.doc.Blocks, newOf, t.anchor, t.head)
		if !ok || t.rev+1 != s.docRev {
			s.toolbarTargetChanged = true
		} else {
			t.anchor, t.head, t.rev = a, b, s.docRev
		}
	}
	if ai := s.inlineAI; ai != nil && !ai.TargetChanged {
		a, b, ok := remapDraftRange(old, s.doc.Blocks, newOf, ai.TargetAnchor, ai.TargetHead)
		ai.TargetAnchor, ai.TargetHead = a, b
		ai.TargetChanged = !ok
		s.refreshInlineAITarget()
	}
	if s.hasVisibleFindBar() || s.toolbarInputOpen() || s.inlineAI != nil && (s.inlineAI.FocusPending || s.inlineAI.TargetChanged) {
		s.focusPending, s.multiSelFocusPending = false, false
	}
}

func (s *Session) refreshInlineAITarget() {
	ai := s.inlineAI
	ai.TargetRev = s.docRev
	if s.validateInlineAITarget() {
		// Local edits can also shift intact target blocks.
		start := s.blockIndexByID(ai.Parts[0].BlockID)
		delta := start - min(ai.TargetAnchor.Block, ai.TargetHead.Block)
		ai.TargetAnchor.Block += delta
		ai.TargetHead.Block += delta
		if max(ai.TargetAnchor.Block, ai.TargetHead.Block) < len(s.doc.Blocks) {
			return
		}
	}
	if ai.Status == aiStatusThinking {
		s.aiStop()
	}
	ai.TargetChanged = true
	ai.Error = draftTargetChangedMessage()
}
