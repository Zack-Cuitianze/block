package editor

import (
	"math"
	"math/bits"
	"slices"
	"strings"
	"time"

	"block/internal/codepreview"
	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

// forceVirtInTests allows internal tests/benchmarks to exercise the virtualized
// scroll path even though bui.IsProbeEnabled() returns true under testing.Testing().
var forceVirtInTests bool

// virtHeightIndex maintains an O(log N) Fenwick tree of block heights as deltas
// from a uniform defaultH, so initialization for 1M blocks is O(1) (zero-filled
// slices) and prefix sums / binary lifting / updates are all O(log N).
type virtHeightIndex struct {
	n         int
	docRev    uint64
	spliceRev uint64
	spliceAt  int
	virtSig   float32
	foldRev   uint64
	dragKey   model.BlockID
	defaultH  float64
	bit       []float64       // 1-indexed Fenwick tree of (height[i] - defaultH)
	deltas    []float32       // 0-indexed (height[i] - defaultH)
	measured  []uint64        // bitset of blocks whose real layout height was measured
	zoomRows  []uint64        // all rows except short paragraphs known to follow defaultH
	ids       []model.BlockID // block identity per slot, to carry heights across edits
	numbers   []int           // computed up through the last requested numbered item
	markers   model.NumberedListMarkers
	rendered  map[model.BlockID]struct{} // rows drawn last frame: only their recorded rects are live
	drawing   map[model.BlockID]struct{}
	flowTop   float32
	flowX     float32
	flowW     float32

	// debt is how much shorter than the index the page is laid out from block
	// debtFrom on: a block above the viewport that measures taller (or shorter)
	// than estimated shrinks (or grows) the gap above the rendered window
	// instead of moving bodyScroll, because any app write to the ScrollState
	// cancels mygo's wheel glide and swallows the rest of the notch.
	// debtRoom is how far the gap drawn last frame can still shrink; gapped
	// tells whether there was such a gap at all.
	debt     float32
	debtFrom int
	debtRoom float32
	gapped   bool
}

func (v *virtHeightIndex) valid(n int, docRev uint64, virtSig float32, foldRev uint64, dragKey model.BlockID) bool {
	return v != nil && v.n == n && v.docRev == docRev && v.virtSig == virtSig && v.foldRev == foldRev && v.dragKey == dragKey && v.defaultH > 0
}

func (v *virtHeightIndex) reset(n int, docRev uint64, virtSig float32, foldRev uint64, dragKey model.BlockID, defaultH float32) {
	if defaultH < 12 {
		defaultH = 28
	}
	v.n = n
	v.docRev = docRev
	v.virtSig = virtSig
	v.foldRev = foldRev
	v.dragKey = dragKey
	v.defaultH = float64(defaultH)
	v.numbers = v.numbers[:0]

	if cap(v.bit) >= n+1 {
		v.bit = v.bit[:n+1]
		clear(v.bit)
	} else {
		v.bit = make([]float64, n+1)
	}
	if cap(v.deltas) >= n {
		v.deltas = v.deltas[:n]
		clear(v.deltas)
	} else {
		v.deltas = make([]float32, n)
	}
	words := (n + 63) / 64
	if cap(v.measured) >= words {
		v.measured = v.measured[:words]
		clear(v.measured)
	} else {
		v.measured = make([]uint64, words)
	}
	v.zoomRows = slices.Grow(v.zoomRows[:0], words)[:words]
	clear(v.zoomRows)
}

// rebase re-keys the index to the current document while keeping the heights of
// every block in the unchanged head and tail, and seeding unmeasured blocks with
// fast layout estimates so initial virtualization only mounts truly visible rows.
func (v *virtHeightIndex) rebase(blocks []model.Block, docRev uint64, virtSig float32, foldRev uint64, dragKey model.BlockID, defaultH float32, estimate func(idx int, b *model.Block) float32) {
	n, oldN := len(blocks), len(v.ids)
	head := 0
	for head < n && head < oldN && v.ids[head] == blocks[head].ID {
		head++
	}
	tail := 0
	for tail < n-head && tail < oldN-head && v.ids[oldN-1-tail] == blocks[n-1-tail].ID {
		tail++
	}
	oldDeltas, oldMeasured, oldDefault := v.deltas, v.measured, v.defaultH
	keepMeasured := v.virtSig == virtSig && oldDefault == float64(defaultH)
	if head+tail > 0 {
		v.deltas, v.measured = nil, nil
	}
	v.reset(n, docRev, virtSig, foldRev, dragKey, defaultH)
	carry := func(from, to int) bool {
		h := oldDefault + float64(oldDeltas[from])
		if oldMeasured[from>>6]&(uint64(1)<<(uint(from)&63)) == 0 || h <= 0 {
			return false
		}
		v.deltas[to] = float32(h - v.defaultH)
		v.markZoomRow(to)
		if keepMeasured {
			v.markMeasured(to)
		}
		return true
	}
	if cap(v.ids) < n {
		v.ids = make([]model.BlockID, n)
	}
	v.ids = v.ids[:n]
	// Read each large block once while seeding its identity and height.
	nonzero := false
	for i := range blocks {
		b := &blocks[i]
		v.ids[i] = b.ID
		carried := (i < head && carry(i, i)) || (i >= n-tail && carry(oldN-n+i, i))
		if !carried && estimate != nil {
			if est := estimate(i, b); est >= 0 {
				v.deltas[i] = float32(float64(est) - v.defaultH)
			}
		}
		if v.deltas[i] != 0 {
			nonzero = true
		}
		if v.deltas[i] != 0 || b.Kind != model.BlockParagraph {
			v.markZoomRow(i)
		}
	}
	if nonzero {
		v.buildTree()
	}
}

// buildTree expects a cleared tree and a complete set of deltas.
func (v *virtHeightIndex) buildTree() {
	for i := 1; i <= v.n; i++ {
		v.bit[i] += float64(v.deltas[i-1])
		if j := i + i&-i; j <= v.n {
			v.bit[j] += v.bit[i]
		}
	}
}

func (v *virtHeightIndex) markZoomRow(idx int) {
	v.zoomRows[idx>>6] |= uint64(1) << (uint(idx) & 63)
}

// A split/join changes one slot and can also edit the adjacent block.
// Record only the next revision. Intervening edits use the full rebase.
func (s *Session) noteVirtSplice(at int) {
	if v := s.virtIndex; v != nil && v.docRev == s.docRev {
		v.spliceRev, v.spliceAt = s.docRev+1, at
	}
}

func (s *Session) rebaseVirtSplice() {
	v := s.virtIndex
	blocks := s.doc.Blocks
	n, at := len(blocks), v.spliceAt
	// Undo can include the unchanged ID of the first half in its range.
	if at < min(n, v.n) && v.ids[at] == blocks[at].ID {
		at++
	}
	shift := n - v.n
	if shift > 0 {
		v.ids = slices.Insert(v.ids, at, blocks[at].ID)
	} else {
		v.ids = slices.Delete(v.ids, at, at+1)
	}
	deltas, measured, zoom := v.deltas, v.measured, v.zoomRows
	v.deltas, v.measured, v.zoomRows = nil, nil, nil
	v.reset(n, s.docRev, v.virtSig, 0, 0, float32(v.defaultH))
	estimate := func(i int) {
		b := &blocks[i]
		v.deltas[i] = s.estimateVirtBlockHeight(b) - float32(v.defaultH)
		if v.deltas[i] != 0 || b.Kind != model.BlockParagraph {
			v.markZoomRow(i)
		}
	}
	// Only measured rows and exceptions to the default height have
	// state to carry. A previous zoom may have invalidated a measurement.
	for w, mask := range zoom {
		for todo := mask | measured[w]; todo != 0; todo &= todo - 1 {
			from := w*64 + bits.TrailingZeros64(todo)
			if shift < 0 && from == at {
				continue
			}
			to := from
			if from >= at {
				to += shift
			}
			if measured[w]&(uint64(1)<<(uint(from)&63)) != 0 && float64(deltas[from])+v.defaultH > 0 {
				v.deltas[to] = deltas[from]
				v.markMeasured(to)
				v.markZoomRow(to)
			} else {
				estimate(to)
			}
		}
	}
	for i := max(0, at-1); i < min(n, at+2); i++ {
		if !v.isMeasured(i) {
			estimate(i)
		}
	}
	v.buildTree()
}

// The default height already incorporates zoom. Visit only exceptions, with
// the same one-frame carry for measured heights as a full rebase. A carried
// height must be reconsidered next time even if it equals the new default.
func (s *Session) rescaleVirtIndex(defaultH float32) {
	v := s.virtIndex
	oldDefault := v.defaultH
	v.defaultH = float64(defaultH)
	clear(v.bit)
	// Point updates win when only a few rows contribute to the tree.
	count := 0
	for w, mask := range v.zoomRows {
		count += bits.OnesCount64(mask | v.measured[w])
	}
	sparse := count <= v.n/8
	for w, mask := range v.zoomRows {
		measured := v.measured[w]
		v.zoomRows[w] = measured
		for todo := mask | measured; todo != 0; todo &= todo - 1 {
			i := w*64 + bits.TrailingZeros64(todo)
			h := oldDefault + float64(v.deltas[i])
			if !v.isMeasured(i) || h <= 0 {
				b := &s.doc.Blocks[i]
				h = float64(s.estimateVirtBlockHeight(b))
				if h != v.defaultH || b.Kind != model.BlockParagraph {
					v.markZoomRow(i)
				}
			}
			v.deltas[i] = float32(h - v.defaultH)
			if sparse {
				v.addDelta(i, float64(v.deltas[i]))
			}
		}
	}
	if !sparse {
		v.buildTree()
	}
}

func (v *virtHeightIndex) beginFrame() {
	if v.drawing == nil {
		v.drawing = make(map[model.BlockID]struct{}, 64)
	}
	clear(v.drawing)
}

func (v *virtHeightIndex) endFrame() {
	v.rendered, v.drawing = v.drawing, v.rendered
}

// virtWindow limits a search between two window Y positions to nearby blocks.
func (s *Session) virtWindow(y0, y1 float32) (lo, hi int) {
	n := len(s.doc.Blocks)
	if !s.virtIndexActive() || s.currentDragVirtKey() != 0 {
		return 0, n
	}
	const slack = 600
	base := s.bodyScroll.Y + s.virtIndex.debt - s.scrollRect.Y - s.virtIndex.flowTop
	lo = max(s.virtIndex.findIndexAtY(y0+base-slack)-1, 0)
	hi = min(s.virtIndex.findIndexAtY(y1+base+slack)+2, n)
	return lo, hi
}

func (v *virtHeightIndex) isMeasured(idx int) bool {
	if idx < 0 || idx >= v.n {
		return false
	}
	return (v.measured[idx>>6] & (uint64(1) << (uint(idx) & 63))) != 0
}

func (v *virtHeightIndex) markMeasured(idx int) {
	if idx < 0 || idx >= v.n {
		return
	}
	v.measured[idx>>6] |= uint64(1) << (uint(idx) & 63)
}

func (v *virtHeightIndex) heightAt(idx int) float32 {
	if idx < 0 || idx >= v.n {
		return 0
	}
	h := v.defaultH + float64(v.deltas[idx])
	if h < 0 {
		return 0
	}
	return float32(h)
}

func (v *virtHeightIndex) setHeight(idx int, h float32, measured bool) (float32, bool) {
	if idx < 0 || idx >= v.n {
		return 0, false
	}
	if h < 0 {
		h = 0
	}
	if measured {
		v.markMeasured(idx)
	}
	newDelta := float32(float64(h) - v.defaultH)
	oldDelta := v.deltas[idx]
	diff := float64(newDelta) - float64(oldDelta)
	if math.Abs(diff) <= 0.01 { // tiny errors add up over thousands of blocks
		return 0, false
	}
	v.deltas[idx] = newDelta
	v.markZoomRow(idx)
	v.addDelta(idx, diff)
	return float32(diff), true
}

func (v *virtHeightIndex) addDelta(idx int, diff float64) {
	for i := idx + 1; i <= v.n; i += i & -i {
		v.bit[i] += diff
	}
}

// offsetY returns the Y offset of block idx relative to the top of the flow column.
func (v *virtHeightIndex) offsetY(idx int) float32 {
	if idx <= 0 {
		return 0
	}
	if idx > v.n {
		idx = v.n
	}
	sum := float64(idx) * v.defaultH
	for i := idx; i > 0; i -= i & -i {
		sum += v.bit[i]
	}
	if sum < 0 {
		return 0
	}
	return float32(sum)
}

func (v *virtHeightIndex) totalHeight() float32 {
	return v.offsetY(v.n)
}

// rangeHeight returns the sum of heights for blocks [lo, hi) (0-indexed).
func (v *virtHeightIndex) rangeHeight(lo, hi int) float32 {
	if lo < 0 {
		lo = 0
	}
	if hi > v.n {
		hi = v.n
	}
	if hi <= lo {
		return 0
	}
	h := v.offsetY(hi) - v.offsetY(lo)
	if h < 0 {
		return 0
	}
	return h
}

// findIndexAtY returns the largest block index idx in [0, n-1] such that
// offsetY(idx) <= y. Runs in O(log N) via Fenwick binary lifting.
func (v *virtHeightIndex) findIndexAtY(y float32) int {
	if v.n <= 0 || y <= 0 {
		return 0
	}
	target := float64(y)
	pos := 0
	acc := 0.0
	maxBit := 1 << (bits.Len(uint(v.n)) - 1)
	for step := maxBit; step > 0; step >>= 1 {
		next := pos + step
		if next <= v.n {
			segH := float64(step)*v.defaultH + v.bit[next]
			if acc+segH <= target {
				acc += segH
				pos = next
			}
		}
	}
	if pos >= v.n {
		return v.n - 1
	}
	return pos
}

func (s *Session) defaultVirtBlockHeight() float32 {
	return s.scale(32)
}

type virtHeadingMetrics struct {
	line, pad float32
	perLine   int
}

func (s *Session) estimateVirtBlockHeight(b *model.Block) float32 {
	return s.estimateBlockHeight(b, s.defaultVirtBlockHeight(), nil)
}

func (s *Session) estimateBlockHeight(b *model.Block, base float32, headings *[6]virtHeadingMetrics) float32 {
	if b == nil {
		return base
	}
	switch b.Kind {
	case model.BlockHeading1, model.BlockHeading2, model.BlockHeading3, model.BlockHeading4, model.BlockHeading5, model.BlockHeading6:
		var single virtHeadingMetrics
		m := &single
		if headings != nil {
			m = &headings[b.Kind-model.BlockHeading1]
		}
		if m.perLine == 0 {
			size, _, lh := s.textMetrics(b.Kind)
			m.line, m.pad = size*lh, s.scale(16)
			m.perLine = max(int(64*15/max(size, 12)), 24)
		}
		n := 0
		for i := range b.Spans {
			n += len(b.Spans[i].Text)
		}
		return float32(max((n+m.perLine-1)/m.perLine, 1))*m.line + m.pad
	case model.BlockDivider:
		return s.scale(34)
	case model.BlockCode, model.BlockRawHTML:
		canon := codepreview.CanonicalLanguage(b.Language)
		if canon == "mindmap" {
			cfg := s.effectiveMindMapConfig()
			h := cfg.InlineHeightDIP()
			if h <= 0 {
				h = 360
			}
			return s.scale(h + 84)
		}
		lines := 1 + strings.Count(b.Code, "\n")
		est := s.scale(48) + float32(lines)*s.scale(20)
		if codepreview.IsPreviewLanguage(canon) && !b.ShowSource && est < s.scale(180) {
			return s.scale(180)
		}
		return est
	case model.BlockImage:
		if s.blockViews.remote != nil {
			return s.imagePlaceholderHeight(b, b.ImageWidth) + s.scale(editorRowGap)
		}
		return s.scale(240)
	case model.BlockTable:
		if b.Table != nil && len(b.Table.Rows) > 0 {
			return s.scale(32) + float32(len(b.Table.Rows))*s.scale(36)
		}
		return s.scale(120)
	default:
		textBytes := 0
		hasCode := false
		for i := range b.Spans {
			sp := &b.Spans[i]
			textBytes += len(sp.Text)
			if sp.Marks&model.MarkCode != 0 {
				hasCode = true
			}
		}
		if textBytes <= 90 {
			return base
		}
		bytesPerLine := 92
		if hasCode {
			bytesPerLine = 82
		}
		lines := (textBytes + bytesPerLine - 1) / bytesPerLine
		extra := s.scale(12)
		if b.Kind == model.BlockQuote || b.QuoteDepth > 0 {
			extra = s.scale(18)
		} else if b.Kind == model.BlockCallout {
			extra = s.scale(30)
		}
		return extra + float32(lines)*s.scale(24)
	}
}

func (s *Session) foldFingerprint() uint64 {
	if len(s.folded) == 0 && len(s.foldTails) == 0 {
		return 0
	}
	var h uint64 = uint64(len(s.folded))*0x9e3779b97f4a7c15 ^ uint64(len(s.foldTails))*0xbf58476d1ce4e5b9
	for id, ok := range s.folded {
		if ok {
			h ^= uint64(id)*0x9e3779b97f4a7c15 + 1
		}
	}
	for id, tail := range s.foldTails {
		h ^= uint64(id)*0xbf58476d1ce4e5b9 ^ uint64(tail)*0x94d049bb133111eb
	}
	return h
}

func (s *Session) currentDragVirtKey() model.BlockID {
	if s.dragActive && s.dragCollapsed && s.dragBlockID != 0 {
		return s.dragBlockID
	}
	return 0
}

// reuseTextEditIndexes mirrors a rebase for a single in-place text edit.
// Structural input rules (e.g. a divider that inserts another paragraph)
// must still invalidate the full index, as must an intervening revision.
func (s *Session) reuseTextEditIndexes(idx int, slot *model.Block, before model.Block, rev uint64) {
	if s.docRev != rev+1 || s.doc == nil || idx >= len(s.doc.Blocks) || slot != &s.doc.Blocks[idx] ||
		slot.ID != before.ID || slot.Kind != before.Kind || slot.Indent != before.Indent ||
		slot.QuoteDepth != before.QuoteDepth || slot.ListIndex != before.ListIndex {
		return
	}
	if s.blockIdxRev == rev {
		s.blockIdxRev = s.docRev
	}
	if s.outlineRev == rev && s.outlineLen == len(s.doc.Blocks) {
		if slot.Kind.IsHeading() {
			s.updateOutlineHeading(idx, slot)
		}
		s.outlineRev = s.docRev
	}
	// Becoming empty (or leaving an empty paragraph) can change list guides
	// and numbering, even though the block itself is still a paragraph.
	sameBridge := isPlainEmptyListBridgeBlock(slot) == isPlainEmptyListBridgeBlock(&before)
	if s.frameBlocksRev == rev && sameBridge {
		s.frameBlocksRev = s.docRev
	}
	v := s.virtIndex
	if v == nil || v.docRev != rev || v.n != len(s.doc.Blocks) || v.ids[idx] != slot.ID {
		return
	}
	if !sameBridge {
		v.numbers = v.numbers[:0]
	}
	// Measured rows keep their last height until layout reports the new one.
	// Hidden rows are measured with height zero and must stay hidden.
	v.markZoomRow(idx)
	if !v.isMeasured(idx) {
		v.setHeight(idx, s.estimateVirtBlockHeight(slot), false)
	}
	v.docRev = s.docRev
}

func (s *Session) ensureVirtIndex(virtSig float32, frameMeta []frameBlockMeta) *virtHeightIndex {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return nil
	}
	n := len(s.doc.Blocks)
	foldSig := s.foldFingerprint()
	dragKey := s.currentDragVirtKey()
	if s.virtIndex == nil {
		s.virtIndex = &virtHeightIndex{}
	}
	v := s.virtIndex
	// A float32 width signature can round two adjacent zoom levels to the
	// same value on wide windows. Check the actual default height as well.
	defaultH := s.defaultVirtBlockHeight()
	sameLayout := v.valid(n, s.docRev, v.virtSig, foldSig, dragKey)
	if sameLayout && v.virtSig == virtSig && v.defaultH == float64(defaultH) {
		return v
	}
	s.settleVirtDebt()
	if v.spliceRev == s.docRev && v.docRev+1 == s.docRev && (n == v.n+1 || n == v.n-1) &&
		frameMeta == nil && foldSig == 0 && dragKey == 0 && v.foldRev == 0 && v.dragKey == 0 &&
		v.virtSig == virtSig && v.defaultH == float64(defaultH) {
		s.rebaseVirtSplice()
		return v
	}
	// A fold or a collapsed drag only changes visibility. Keep the IDs,
	// list numbers and measurements of rows that stayed visible. A hidden
	// row had a measured height of zero; on reveal it needs a fresh estimate
	// and must be eligible for measurement again.
	if !sameLayout && v.valid(n, s.docRev, virtSig, v.foldRev, v.dragKey) && v.defaultH == float64(defaultH) {
		for i, delta := range v.deltas {
			if i < len(frameMeta) && frameMeta[i].Hidden {
				v.setHeight(i, 0, true)
				continue
			}
			// A preceding resize can leave old measurements in the
			// index as provisional estimates until the next rebase.
			bit := uint64(1) << (uint(i) & 63)
			provisional := v.zoomRows[i>>6]&bit != 0 && !v.isMeasured(i)
			if delta == -defaultH || provisional {
				v.measured[i>>6] &^= bit
				v.setHeight(i, s.estimateVirtBlockHeight(&s.doc.Blocks[i]), false)
			}
		}
		v.foldRev, v.dragKey = foldSig, dragKey
		return v
	}
	// Width changes can reuse all estimates. Zoom only changes non-default
	// rows. Structural edits still require a full rebase.
	if frameMeta == nil && sameLayout {
		if v.defaultH != float64(defaultH) {
			s.rescaleVirtIndex(defaultH)
		}
		v.virtSig = virtSig
		clear(v.measured)
		return v
	}
	// Crossing the virtualization threshold while editing must not move
	// the caret by replacing actual heights above it with rough estimates.
	seedLayout := v.n == 0 && len(s.blockDocRects) > 0
	// Heading metrics depend only on level at this zoom.
	var headings [6]virtHeadingMetrics
	v.rebase(s.doc.Blocks, s.docRev, virtSig, foldSig, dragKey, defaultH, func(idx int, b *model.Block) float32 {
		if frameMeta != nil && idx < len(frameMeta) && frameMeta[idx].Hidden {
			return 0
		}
		if seedLayout {
			if h := s.blockDocRects[b.ID].H; h > 0 {
				return h
			}
		}
		return s.estimateBlockHeight(b, defaultH, &headings)
	})
	// Mark hidden blocks as measured (height 0) when fold or collapsed drag is active.
	if frameMeta != nil {
		for i := 0; i < n && i < len(frameMeta); i++ {
			if frameMeta[i].Hidden {
				v.setHeight(i, 0, true)
			}
		}
	}
	return s.virtIndex
}

func (s *Session) virtIndexActive() bool {
	if s.virtIndex == nil || s.doc == nil {
		return false
	}
	// Folds re-key the index on the next frame; hashing them per lookup is too slow.
	return s.virtIndex.valid(len(s.doc.Blocks), s.docRev, s.lastVirtSig, s.virtIndex.foldRev, s.currentDragVirtKey())
}

// collectPinnedVirtIndices returns sorted, deduplicated block indices that must
// remain mounted even when scrolled outside the visible viewport.
func (s *Session) collectPinnedVirtIndices(n int) []int {
	if n <= 0 {
		return nil
	}
	pinned := make([]int, 0, 16)
	add := func(idx int) {
		if idx >= 0 && idx < n {
			pinned = append(pinned, idx)
		}
	}
	addID := func(id model.BlockID) {
		if id != 0 {
			add(s.blockIndexByID(id))
		}
	}

	add(0)
	add(n - 1)
	add(s.focusedBlock)
	if s.hoveredBlock >= 0 {
		add(s.hoveredBlock)
	}
	if s.isMouseDragging() {
		add(s.mouseOriginBlock)
	}
	if s.hasNonEmptySelection() {
		a, b := s.orderedSelection()
		for d := -1; d <= 1; d++ {
			add(a.Block + d)
			add(b.Block + d)
		}
	}
	if s.blockMenu != nil {
		add(s.blockMenu.BlockIdx)
	}
	if s.inlineAI != nil {
		lo := min(s.inlineAI.TargetAnchor.Block, s.inlineAI.TargetHead.Block)
		hi := max(s.inlineAI.TargetAnchor.Block, s.inlineAI.TargetHead.Block)
		for idx := lo - 1; idx <= hi+1; idx++ {
			add(idx)
		}
	}
	if s.findOpen && s.findCurrent >= 0 && s.findCurrent < len(s.findMatches) {
		add(s.findMatches[s.findCurrent].BlockIdx)
	}
	addID(s.jump.block)
	addID(s.dragBlockID)
	addID(s.calloutMenuBlock)
	addID(s.codeLangMenuBlock)
	addID(s.tableMenuBlock)
	addID(s.imagePopBlock)
	addID(s.imgResizeBlock)
	if s.tableExtend != nil {
		addID(s.tableExtend.blockID)
	}

	slices.Sort(pinned)
	return slices.Compact(pinned)
}

// recordVirtMeasuredHeight updates the height index when a rendered block's
// real layout height is observed, and compensates bodyScroll.Y if the block
// lies above the current viewport so scrolling up never jumps.
func (s *Session) recordVirtMeasuredHeight(idx int, h float32) {
	if h <= 0 || !s.virtIndexActive() {
		return
	}
	oldH := s.virtIndex.heightAt(idx)
	topY := s.virtIndex.flowTop + s.virtIndex.offsetY(idx)
	delta, changed := s.virtIndex.setHeight(idx, h, true)
	if !changed {
		return
	}
	if s.bodyScroll.Y > 0 && topY-s.virtDebtAt(idx)+oldH <= s.bodyScroll.Y+1 {
		v := s.virtIndex
		if v.gapped && idx >= v.debtFrom && delta <= v.debtRoom {
			// Absorbed by the gap above: the page stays put and a wheel glide
			// on its way keeps going.
			v.debt += delta
			v.debtRoom -= delta
			return
		}
		s.shiftScrollAnchors(delta)
	}
}

// virtDebtSettleQuiet is how long after the last scroll input the absorbed
// height may move into bodyScroll: past a wheel notch's glide.
const virtDebtSettleQuiet = 400 * time.Millisecond

// virtDebtAt returns how far above its index offset block idx is laid out.
func (s *Session) virtDebtAt(idx int) float32 {
	if v := s.virtIndex; v != nil && idx >= v.debtFrom {
		return v.debt
	}
	return 0
}

// canSettleVirtDebt reports whether nothing is scrolling or dragging, so moving
// the absorbed height into bodyScroll cancels nothing the user sees.
func (s *Session) canSettleVirtDebt(now time.Time) bool {
	return now.Sub(s.lastScrollInputAt) > virtDebtSettleQuiet && !s.IsScrollingForHover(now) &&
		!s.bodyScroll.Scrolling() && s.mouseMode == mouseSelNone && !s.dragActive && s.tableExtend == nil
}

// settleVirtDebt gives the gap above the rendered window its full height back
// and scrolls by as much, which leaves the page where it shows.
func (s *Session) settleVirtDebt() {
	v := s.virtIndex
	if v == nil || v.debt == 0 {
		return
	}
	d := v.debt
	v.debt, v.debtRoom = 0, 0
	s.shiftScrollAnchors(d)
}

// shiftScrollAnchors scrolls by delta because the content above the viewport
// changed height by as much, carrying along what remembers scroll offsets so
// the move reads as no scroll at all.
func (s *Session) shiftScrollAnchors(delta float32) {
	nextY := max(s.bodyScroll.Y+delta, 0)
	delta = nextY - s.bodyScroll.Y
	if delta == 0 {
		return
	}
	s.bodyScroll.Y = nextY
	if s.bodyScroll.Scrolling() {
		s.bodyScroll.ScrollTo(s.bodyScroll.X, nextY, ui.Animation{})
	}
	s.lastPressScrollY += delta
	s.mouseStartDocPt.Y += delta
	s.edgeLastScrollY += delta
	s.outlineLastScrollY += delta
	if s.tableExtend != nil {
		s.tableExtend.startScrollY += delta
	}
}
