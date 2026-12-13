package editor

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	"block/internal/model"
	appUi "block/internal/ui"
)

// SavedMarkdown returns the Markdown last loaded from or written to disk, the
// common ancestor when an external change has to be merged into the editor.
func (s *Session) SavedMarkdown() string {
	return s.savedMarkdown
}

// ApplyExternalDoc swaps in doc, the editor text merged with a change made on
// disk, whose own Markdown is diskMarkdown. Unlike SetDoc it keeps undo
// history (the pre-merge document becomes one undo step), reuses the IDs of
// unchanged blocks, and carries the caret and selection along with their
// blocks. The session stays dirty when doc differs from diskMarkdown.
func (s *Session) ApplyExternalDoc(doc *model.Doc, diskMarkdown string) {
	if s == nil {
		return
	}
	s.flushAnnotationEdit()
	s.persistAnnotations()
	s.rememberFolds()
	prev := s.captureUndoSnapshot()
	doc = normalizeDoc(doc)
	oldBlocks := s.doc.Blocks
	newOf := matchExternalBlocks(oldBlocks, doc.Blocks)
	focusKept := prev.FocusIdx >= 0 && prev.FocusIdx < len(newOf) && newOf[prev.FocusIdx] >= 0
	focus := mapExternalIndex(prev.FocusIdx, newOf, len(doc.Blocks))
	anchor := mapExternalPos(prev.Anchor, oldBlocks, doc.Blocks, newOf)
	head := mapExternalPos(prev.Head, oldBlocks, doc.Blocks, newOf)

	undo := s.undoStack
	s.doc = doc
	s.focusedBlock = focus
	s.selAnchor, s.selHead = anchor, head
	if s.tableActiveBlock != 0 && s.blockIndexByIDFresh(s.tableActiveBlock) < 0 {
		s.tableActiveBlock = 0
	}
	if s.tableTextSelBlock != 0 && s.blockIndexByIDFresh(s.tableTextSelBlock) < 0 {
		s.tableTextSelBlock = 0
	}
	s.selAnchor, s.selHead = s.clampPos(s.selAnchor), s.clampPos(s.selHead)
	if s.focusedBlock < 0 {
		s.selAnchor, s.selHead = Position{}, Position{}
	}

	s.restoreFolds()
	clear(s.foldTails)
	clear(s.blockIdxCache)
	s.blockIdxRev = 0
	s.trailingPlus = false
	s.virtReady = false
	s.resetBlockDrag()
	s.firstLineDeleteArmed = false
	s.clearAutoConvertState()
	s.postEditCodeEdge = appUi.RichCodeEdgeNone
	s.blockMenu = nil
	s.toolbarPop = ""
	s.toolbarMoreIndex = 0
	s.cancelInlineAI()
	s.inlineAI = nil
	s.detachedCompose = ""
	s.codeUndoCmd = ""
	s.calloutMenuBlock = 0
	s.imgResizeBlock = 0
	s.resetTableExtend()

	// Annotations anchor to block IDs: reload them against the new blocks
	// from what was just persisted; unmatched ones are kept verbatim.
	s.annotations = nil
	s.annotLoadedPath = ""
	s.activeAnnotID = ""
	s.hoveredAnnotID = ""
	s.editingAnnotID = ""
	s.editingAnnotText = ""
	s.editingFocusPending = false
	s.commentDraft = ""
	s.reactionPickerAnnotID = ""
	s.annotFlashID = ""
	s.annotFlashAt = time.Time{}
	s.annotFlashAlpha = 0
	s.ensureAnnotationsLoaded()

	s.undoStack = undo
	s.pushUndoSnapshot(prev)
	s.bumpDocRev()
	s.savedMarkdown = diskMarkdown
	s.setDirty(s.Markdown() != diskMarkdown)
	if s.focusedBlock >= 0 {
		s.multiSelFocusPending = s.needsDetachedSelectionFocus()
		s.selSyncPending = !s.multiSelFocusPending
		if !focusKept && !s.multiSelFocusPending {
			// The focused block was rebuilt: refocus it without scrolling.
			s.focusPending = true
			s.focusPreventScroll = true
		}
	}
	if s.findOpen {
		s.recomputeFind(false)
	}
}

// blockIndexByIDFresh scans the blocks without the index cache.
func (s *Session) blockIndexByIDFresh(id model.BlockID) int {
	for i := range s.doc.Blocks {
		if s.doc.Blocks[i].ID == id {
			return i
		}
	}
	return -1
}

// matchExternalBlocks pairs unchanged blocks of the old and new documents
// (longest common subsequence by content), gives each matched new block its
// old ID, and returns for each old block its new index or -1.
func matchExternalBlocks(oldBlocks, newBlocks []model.Block) []int {
	newOf := matchExternalBlocksPreserveIDs(oldBlocks, newBlocks)
	for i, j := range newOf {
		if j >= 0 && oldBlocks[i].ID != 0 {
			newBlocks[j].ID = oldBlocks[i].ID
		}
	}
	for j := range newBlocks {
		if newBlocks[j].ID == 0 {
			newBlocks[j].ID = model.NewBlockID()
		}
	}
	return newOf
}

// Compare the serialized content of a block, excluding its ID, source
// positions and other editor-only metadata. Avoid encoding ordinary blocks
// on the unchanged edges of a document.
func sameExternalBlock(a, b *model.Block) bool {
	if a.Kind != b.Kind || a.Indent != b.Indent || a.QuoteDepth != b.QuoteDepth ||
		a.ListIndex != b.ListIndex || a.Checked != b.Checked || a.Callout != b.Callout ||
		a.DecoratorPrefix != b.DecoratorPrefix || a.DecoratorKind != b.DecoratorKind ||
		a.Language != b.Language || a.ShowSource != b.ShowSource || a.WrapCode != b.WrapCode ||
		a.Code != b.Code || a.ImageSrc != b.ImageSrc || a.ImageAlt != b.ImageAlt ||
		a.ImageTitle != b.ImageTitle || a.ImageWidth != b.ImageWidth || a.ImageAlign != b.ImageAlign ||
		a.ImageCrop != b.ImageCrop || a.ImagePoster != b.ImagePoster || !slices.Equal(a.Spans, b.Spans) {
		return false
	}
	if a.Table == b.Table {
		return true
	}
	x, _ := json.Marshal(a.Table)
	y, _ := json.Marshal(b.Table)
	return bytes.Equal(x, y)
}

func matchExternalBlocksPreserveIDs(oldBlocks, newBlocks []model.Block) []int {
	newOf := make([]int, len(oldBlocks))
	start, endA, endB := 0, len(oldBlocks), len(newBlocks)
	for start < endA && start < endB && sameExternalBlock(&oldBlocks[start], &newBlocks[start]) {
		newOf[start] = start
		start++
	}
	for endA > start && endB > start && sameExternalBlock(&oldBlocks[endA-1], &newBlocks[endB-1]) {
		endA--
		endB--
		newOf[endA] = endB
	}
	for i := start; i < endA; i++ {
		newOf[i] = -1
	}
	n, m := endA-start, endB-start
	// As before, bound the quadratic middle. A single replaced block
	// already failed the equality comparison above.
	if n == 0 || m == 0 || n > 4_000_000/m || n == 1 && m == 1 {
		return newOf
	}
	ids := make(map[string]int)
	sig := func(blocks []model.Block) []int {
		out := make([]int, len(blocks))
		for i := range blocks {
			b := blocks[i]
			b.ID, b.CleanSource, b.Dirty, b.SourceLine, b.SourceEndLine, b.MindMapLayout = 0, "", false, 0, 0, ""
			raw, _ := json.Marshal(b)
			key := string(raw)
			id, ok := ids[key]
			if !ok {
				id = len(ids)
				ids[key] = id
			}
			out[i] = id
		}
		return out
	}
	a, b := sig(oldBlocks[start:endA]), sig(newBlocks[start:endB])
	// LCS only needs the next row of lengths. One bit per cell records
	// the direction for backtracking, preserving the old tie-break rule.
	row := make([]int32, m+1)
	down := make([]uint64, (n*m+63)/64)
	for i := n - 1; i >= 0; i-- {
		var diagonal int32
		for j := m - 1; j >= 0; j-- {
			below := row[j]
			switch {
			case a[i] == b[j]:
				row[j] = diagonal + 1
			case below >= row[j+1]:
				k := i*m + j
				down[k/64] |= 1 << (k % 64)
			default:
				row[j] = row[j+1]
			}
			diagonal = below
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		k := i*m + j
		switch {
		case a[i] == b[j]:
			newOf[start+i] = start + j
			i++
			j++
		case down[k/64]&(1<<(k%64)) != 0:
			i++
		default:
			j++
		}
	}
	return newOf
}

// mapExternalIndex maps an old block index to the new document: matched
// blocks map directly, others land between their matched neighbours.
func mapExternalIndex(i int, newOf []int, newLen int) int {
	if i < 0 || newLen == 0 {
		return i
	}
	if i >= len(newOf) {
		return newLen - 1
	}
	if newOf[i] >= 0 {
		return newOf[i]
	}
	prevOld, prevNew := -1, -1
	for k := i - 1; k >= 0; k-- {
		if newOf[k] >= 0 {
			prevOld, prevNew = k, newOf[k]
			break
		}
	}
	limit := newLen
	for k := i + 1; k < len(newOf); k++ {
		if newOf[k] >= 0 {
			limit = newOf[k]
			break
		}
	}
	j := prevNew + (i - prevOld)
	if j >= limit {
		j = limit - 1
	}
	if j <= prevNew {
		j = prevNew + 1
		if j >= limit {
			j = max(prevNew, 0)
		}
	}
	return clampInt(j, 0, newLen-1)
}

// mapExternalPos maps a caret position. Inside a block that changed, the
// offset keeps its distance to whichever end of the text stayed the same.
func mapExternalPos(p Position, oldBlocks, newBlocks []model.Block, newOf []int) Position {
	if p.Block < 0 || p.Block >= len(oldBlocks) || len(newBlocks) == 0 {
		return p
	}
	j := mapExternalIndex(p.Block, newOf, len(newBlocks))
	out := Position{Block: j, Offset: p.Offset}
	if newOf[p.Block] >= 0 || oldBlocks[p.Block].Kind == model.BlockTable || newBlocks[j].Kind == model.BlockTable {
		return out
	}
	oldText := []rune(oldBlocks[p.Block].PlainText())
	newText := []rune(newBlocks[j].PlainText())
	pre := 0
	for pre < len(oldText) && pre < len(newText) && oldText[pre] == newText[pre] {
		pre++
	}
	suf := 0
	for suf < len(oldText)-pre && suf < len(newText)-pre && oldText[len(oldText)-1-suf] == newText[len(newText)-1-suf] {
		suf++
	}
	switch {
	case p.Offset <= pre:
	case p.Offset >= len(oldText)-suf:
		out.Offset = len(newText) - (len(oldText) - p.Offset)
	default:
		out.Offset = len(newText) - suf
	}
	return out
}
