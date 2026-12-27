package editor

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// Critically damped retargeting preserves velocity across adjacent ticks.
var outlineFollowAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 165 * time.Millisecond}}

var outlineFadeAnim = ui.Animation{
	Duration:  theme.OutlineFadeDurationMs * time.Millisecond,
	Ease:      ui.CubicBezier(0.2, 0.8, 0.25, 1),
	NonMotion: true,
}

// sampleOutlineTicks returns sorted original indices into items, capped at maxTicks.
// When downsampling, first, last, activeIdx, and hoverIdx are always preserved.
func sampleOutlineTicks(items []model.OutlineItem, activeIdx, hoverIdx, maxTicks int) []int {
	n := len(items)
	if n == 0 || maxTicks <= 0 {
		return nil
	}
	if n <= maxTicks {
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}
	if maxTicks == 1 {
		if activeIdx >= 0 && activeIdx < n {
			return []int{activeIdx}
		}
		return []int{0}
	}

	grid := make([]int, maxTicks)
	for k := range maxTicks {
		grid[k] = int(math.Round(float64(k) * float64(n-1) / float64(maxTicks-1)))
	}

	mandatory := []int{0, n - 1}
	if activeIdx >= 0 && activeIdx < n {
		mandatory = append(mandatory, activeIdx)
	}
	if hoverIdx >= 0 && hoverIdx < n {
		mandatory = append(mandatory, hoverIdx)
	}

	locked := make(map[int]bool, len(mandatory))
	for _, m := range mandatory {
		locked[m] = true
	}

	present := make(map[int]bool, maxTicks)
	for _, idx := range grid {
		present[idx] = true
	}

	for _, m := range mandatory {
		if present[m] {
			continue
		}
		bestSlot := -1
		bestDist := n + 1
		for slot, cur := range grid {
			if locked[cur] {
				continue
			}
			dist := cur - m
			if dist < 0 {
				dist = -dist
			}
			if dist < bestDist {
				bestDist = dist
				bestSlot = slot
			}
		}
		if bestSlot >= 0 {
			delete(present, grid[bestSlot])
			grid[bestSlot] = m
			present[m] = true
		}
	}

	slices.Sort(grid)
	return grid
}

func (s *Session) outlineLeftMargin() float32 {
	if s == nil || s.outlineForceNarrow {
		return 0
	}
	editorW := s.viewportWidth
	if editorW <= 0 {
		editorW = s.editorRect.W
	}
	return max((editorW-theme.ScrollGutter-s.outerFlowWidth())*0.5, 0)
}

// The rail, its pointer targets and the backdrop cutout share the same bounds.
// Use the spare margin outside the block handles, never resize the text column.
func (s *Session) outlineRailBounds(vp ui.Rect) (ui.Rect, int) {
	if s == nil || s.minimal || s.embedded || vp.H <= 0 || vp.W <= 0 {
		return ui.Rect{}, 0
	}
	// The last text handle can retain its focus after a save. Let the open
	// composer, editor or reaction picker own the pointer only while visible.
	if s.toolbarPop == "comment" || s.toolbarPop == "reactions" || s.editingAnnotID != "" || s.reactionPickerAnnotID != "" {
		return ui.Rect{}, 0
	}
	margin := s.outlineLeftMargin()
	if margin < theme.OutlineRailMinLeftMargin {
		return ui.Rect{}, 0
	}
	limit := max(1, int(vp.H*theme.OutlinePanelViewportRatio/theme.OutlineTickHitHeight))
	count := min(len(s.Outline()), theme.OutlineMaxTicks, limit)
	inset := max(theme.EdgeHotZoneWidth+theme.Space4, min(theme.OutlineRailLeftOffset, margin-theme.OutlineRailWidth))
	w := min(theme.OutlineRailWidth, margin-inset)
	h := float32(count) * theme.OutlineTickHitHeight
	return ui.Rect{X: vp.X + inset, Y: vp.Y + (vp.H-h)/2, W: w, H: h}, count
}

// Inline annotations sit below the paragraph in full-width and narrower
// layouts. Pick the nearest gap that can hold two title and three body lines.
func (s *Session) outlinePreviewY(vp ui.Rect, right, target float32) (float32, bool) {
	half := bui.MenuPx(theme.LineBody*2+theme.LineSmall*3+theme.Space24) / 2
	gap := bui.MenuPx(theme.Space8)
	top := vp.Y + gap + half
	bottom := vp.Y + vp.H - gap - half
	if bottom < top {
		return 0, false
	}
	target = clampFloat32(target, top, bottom)
	best, distance := target, float32(math.MaxFloat32)
	consider := func(end float32) {
		if end < top {
			return
		}
		y := clampFloat32(target, top, end)
		if d := float32(math.Abs(float64(y - target))); d < distance {
			best, distance = y, d
		}
	}
	for _, foot := range s.frameAnnotations.footBounds {
		if foot.X >= right+gap {
			continue
		}
		consider(foot.Y - gap - half)
		top = max(top, foot.Y+foot.H+gap+half)
	}
	consider(bottom)
	return best, distance != math.MaxFloat32
}

func (s *Session) resetOutlineState(clearAll bool) {
	if s == nil {
		return
	}
	s.clearOutlineOverlay(0)
	s.outlineSuppressBlockID = 0
	s.outlineRailHovered = false
	if clearAll {
		s.outlineListScroll = ui.ScrollState{}
		s.outlineFilter = ""
		s.outlineSelectedBlockID = 0
		s.outlineLastFilterQuery = ""
		s.outlineRevealPending = false
		s.outlineInputComposing = false
		s.outlineJumpLockID = 0
		s.outlineJumpLockUntil = time.Time{}
		s.outlineLastClickedID = 0
		s.outlineWakeUntil = time.Time{}
		s.outlineIdleFadeAt = time.Time{}
		s.outlineWasAwake = false
		s.outlineLastScrollY = 0
		s.outlineScrollInit = false
		s.outlineLastFocusBlock = 0
		s.outlineLastDocRev = 0
		s.outlinePreferScroll = false
	}
}

func (s *Session) clearOutlineOverlay(suppressBlockID model.BlockID) {
	if s == nil {
		return
	}
	s.outlineMode = outlineModeClosed
	s.outlineHoverBlockID = 0
	s.outlineCardBlockID = 0
	s.outlinePreviewID = 0
	s.outlinePreviewText = ""
	s.outlineLeaveAt = time.Time{}
	s.outlineFocusPending = false
	s.outlineFilter = ""
	s.outlineSelectedBlockID = 0
	s.outlineLastFilterQuery = ""
	s.outlineRevealPending = false
	s.outlineInputComposing = false
	s.outlineListScroll.Y = 0
	s.outlineSuppressBlockID = suppressBlockID
}

// HasOutlineOverlayOpen reports whether the outline hover card or list panel is visible.
func (s *Session) HasOutlineOverlayOpen() bool {
	return s != nil && s.outlineMode != outlineModeClosed
}

// HasOutlinePanelOpen reports whether the interactive outline list panel is open.
func (s *Session) HasOutlinePanelOpen() bool {
	return s != nil && s.outlineMode == outlineModePanel
}

// HasOutlineInputFocused reports whether the outline filter input owns keyboard focus.
func (s *Session) HasOutlineInputFocused(c *ui.Context) bool {
	return s != nil && c != nil && s.outlineInputHandle.Focused(c)
}

func outlineNavDelta(key ui.Key, mods ui.Modifiers) (int, bool) {
	if (key == ui.KeyUp && mods == 0) || (theme.IsMacOS() && mods == ui.Ctrl && key == ui.KeyP) {
		return -1, true
	}
	if (key == ui.KeyDown && mods == 0) || (theme.IsMacOS() && mods == ui.Ctrl && key == ui.KeyN) {
		return 1, true
	}
	return 0, false
}

func isOutlineNavKey(key ui.Key, mods ui.Modifiers) bool {
	if _, ok := outlineNavDelta(key, mods); ok {
		return true
	}
	return (key == ui.KeyEnter || key == ui.KeyEscape) && mods == 0
}

func (s *Session) outlinePanelCapturesNav(c *ui.Context) bool {
	if s == nil || s.outlineMode != outlineModePanel {
		return false
	}
	if s.hasNonOutlineBlockingOverlay() || s.hasMenuPopupOpen() {
		return false
	}
	if s.isAnyInputComposing() || s.frameCodeComposing {
		return false
	}
	if s.HasMindMapFullscreen() || s.hasActiveMindMapLocalModalOrEdit() {
		return false
	}
	if c != nil && s.HasAnnotationInputFocused(c) {
		return false
	}
	return true
}

// CapturesOutlineNavKey reports whether the open outline panel currently captures (key, mods).
func (s *Session) CapturesOutlineNavKey(c *ui.Context, key ui.Key, mods ui.Modifiers) bool {
	return s.outlinePanelCapturesNav(c) && isOutlineNavKey(key, mods)
}

func (s *Session) reserveOutlineNavKeys(c *ui.Context) {
	if c == nil {
		return
	}
	c.Shortcut(0, ui.KeyUp)
	c.Shortcut(0, ui.KeyDown)
	c.Shortcut(0, ui.KeyEnter)
	c.Shortcut(0, ui.KeyEscape)
	if theme.IsMacOS() {
		c.Shortcut(ui.Ctrl, ui.KeyP)
		c.Shortcut(ui.Ctrl, ui.KeyN)
	}
}

func outlineFilteredIndices(items []model.OutlineItem, filter string) []int {
	query := strings.ToLower(strings.TrimSpace(filter))
	filtered := make([]int, 0, len(items))
	for origIdx, it := range items {
		if query != "" && !strings.Contains(strings.ToLower(it.Title), query) {
			continue
		}
		filtered = append(filtered, origIdx)
	}
	return filtered
}

func outlineIndexInFiltered(filtered []int, items []model.OutlineItem, blockID model.BlockID) bool {
	if blockID == 0 {
		return false
	}
	for _, origIdx := range filtered {
		if items[origIdx].BlockID == blockID {
			return true
		}
	}
	return false
}

func (s *Session) selectAndPreviewOutlineItem(c *ui.Context, item model.OutlineItem) {
	s.outlineSelectedBlockID = item.BlockID
	s.outlineRevealPending = true
	if !s.previewOutlineBlock(item.BlockIndex) {
		s.outlineJumpLockID = item.BlockID
		s.outlineJumpLockUntil = time.Time{}
	}
	if c != nil {
		c.Invalidate()
	}
}

func (s *Session) syncOutlineFilterSelection(c *ui.Context, items []model.OutlineItem, filtered []int) {
	if s == nil {
		return
	}
	query := strings.ToLower(strings.TrimSpace(s.outlineFilter))
	if query == s.outlineLastFilterQuery {
		if query != "" {
			if len(filtered) == 0 {
				if s.outlineSelectedBlockID != 0 {
					s.outlineSelectedBlockID = 0
					s.outlineRevealPending = false
				}
			} else if !outlineIndexInFiltered(filtered, items, s.outlineSelectedBlockID) {
				s.selectAndPreviewOutlineItem(c, items[filtered[0]])
			}
		}
		return
	}
	s.outlineLastFilterQuery = query
	s.outlineListScroll.Y = 0
	if query == "" {
		s.outlineSelectedBlockID = 0
		s.outlineRevealPending = len(filtered) > 0
		return
	}
	if len(filtered) == 0 {
		s.outlineSelectedBlockID = 0
		s.outlineRevealPending = false
		return
	}
	s.selectAndPreviewOutlineItem(c, items[filtered[0]])
}

func (s *Session) restoreEditorFocusAfterOutline() {
	if s == nil || s.doc == nil || len(s.doc.Blocks) == 0 {
		return
	}
	if s.needsDetachedSelectionFocus() {
		s.multiSelFocusPending = true
		s.focusPending = false
	} else if !s.readOnly {
		s.EnsureEditorFocus()
		s.focusPreventScroll = true
	}
}

func (s *Session) stepOutlineSelection(c *ui.Context, filter string, delta int) bool {
	if s == nil || s.outlineMode != outlineModePanel {
		return false
	}
	items := s.Outline()
	filtered := outlineFilteredIndices(items, filter)
	if len(filtered) == 0 {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(filter))
	if query != s.outlineLastFilterQuery {
		s.outlineLastFilterQuery = query
		if query != "" {
			s.outlineSelectedBlockID = items[filtered[0]].BlockID
		}
	}

	activeOrigIdx := s.resolveActiveOutlineIndex(items, time.Now())
	pos := -1
	if s.outlineSelectedBlockID != 0 {
		for i, origIdx := range filtered {
			if items[origIdx].BlockID == s.outlineSelectedBlockID {
				pos = i
				break
			}
		}
	}
	if pos < 0 && activeOrigIdx >= 0 {
		for i, origIdx := range filtered {
			if origIdx == activeOrigIdx {
				pos = i
				break
			}
		}
	}
	n := len(filtered)
	if pos < 0 {
		if delta >= 0 {
			pos = 0
		} else {
			pos = n - 1
		}
	} else {
		pos = (pos + delta%n + n) % n
	}

	s.selectAndPreviewOutlineItem(c, items[filtered[pos]])
	return true
}

func (s *Session) confirmOutlineSelection(c *ui.Context, filter string) bool {
	if s == nil || s.outlineMode != outlineModePanel {
		return false
	}
	items := s.Outline()
	filtered := outlineFilteredIndices(items, filter)
	if len(filtered) == 0 {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(filter))
	targetIdx := -1
	if query != s.outlineLastFilterQuery {
		s.outlineLastFilterQuery = query
		if query != "" {
			targetIdx = filtered[0]
			s.outlineSelectedBlockID = items[targetIdx].BlockID
		} else {
			s.outlineSelectedBlockID = 0
		}
	}
	if targetIdx < 0 && s.outlineSelectedBlockID != 0 {
		for _, origIdx := range filtered {
			if items[origIdx].BlockID == s.outlineSelectedBlockID {
				targetIdx = origIdx
				break
			}
		}
	}
	if targetIdx < 0 && s.outlineJumpLockID != 0 {
		for _, origIdx := range filtered {
			if items[origIdx].BlockID == s.outlineJumpLockID {
				targetIdx = origIdx
				break
			}
		}
	}
	if targetIdx < 0 {
		if activeOrigIdx := s.resolveActiveOutlineIndex(items, time.Now()); activeOrigIdx >= 0 {
			for _, origIdx := range filtered {
				if origIdx == activeOrigIdx {
					targetIdx = origIdx
					break
				}
			}
		}
	}
	if targetIdx < 0 {
		targetIdx = filtered[0]
	}

	target := items[targetIdx]
	hadPanelFocus := c != nil && (s.outlineInputHandle.Focused(c) || s.outlinePanelHandle.FocusWithin(c))
	s.JumpToBlock(target.BlockIndex)
	if hadPanelFocus {
		s.restoreEditorFocusAfterOutline()
	}
	if c != nil {
		c.Invalidate()
	}
	return true
}

func (s *Session) escapeOutlinePanel(c *ui.Context, restoreFocus bool) bool {
	if s == nil || s.outlineMode != outlineModePanel {
		return false
	}
	if s.outlineFilter != "" {
		s.outlineFilter = ""
		s.outlineLastFilterQuery = ""
		s.outlineSelectedBlockID = 0
		s.outlineListScroll.Y = 0
		s.outlineRevealPending = true
		if c != nil {
			c.Invalidate()
		}
		return true
	}
	s.clearOutlineOverlay(s.outlineHoverBlockID)
	if restoreFocus {
		s.restoreEditorFocusAfterOutline()
	}
	if c != nil {
		c.Invalidate()
	}
	return true
}

func (s *Session) handleOutlinePanelKey(c *ui.Context, key ui.Key, mods ui.Modifiers) bool {
	if !s.outlinePanelCapturesNav(c) {
		return false
	}
	if delta, ok := outlineNavDelta(key, mods); ok {
		return s.stepOutlineSelection(c, s.outlineFilter, delta)
	}
	if key == ui.KeyEnter && mods == 0 {
		return s.confirmOutlineSelection(c, s.outlineFilter)
	}
	if key == ui.KeyEscape && mods == 0 {
		hadPanelFocus := c != nil && (s.HasOutlineInputFocused(c) || s.outlinePanelHandle.FocusWithin(c))
		return s.escapeOutlinePanel(c, hadPanelFocus)
	}
	return false
}

func (s *Session) closeOutline(suppressBlockID model.BlockID) {
	s.clearOutlineOverlay(suppressBlockID)
}

func (s *Session) switchOutlineView(c *ui.Context, next model.OutlineViewMode, now time.Time) {
	if s == nil {
		return
	}
	next = normalizeOutlineViewMode(next)
	s.outlineViewMode = next
	s.outlineSuppressBlockID = 0
	s.outlineFocusPending = false

	switch next {
	case model.OutlineViewList:
		s.outlineMode = outlineModePanel
		s.outlineLeaveAt = time.Time{}
		s.outlineRevealPending = true
	case model.OutlineViewCard:
		s.outlineMode = outlineModeHoverCard
		s.outlineFilter = ""
		s.outlineSelectedBlockID = 0
		s.outlineLastFilterQuery = ""
		s.outlineRevealPending = false
		s.outlineInputComposing = false
		s.outlineListScroll.Y = 0
		if s.outlineCardBlockID == 0 && s.outlineHoverBlockID != 0 {
			s.outlineCardBlockID = s.outlineHoverBlockID
		}
		if !testing.Testing() {
			// Switching from the tall list panel to the shorter centered card often places
			// the cursor temporarily outside the card's top edge; give a brief grace window.
			s.outlineLeaveAt = now.Add(650 * time.Millisecond)
		} else {
			s.outlineLeaveAt = time.Time{}
		}
	default:
		s.outlineLeaveAt = time.Time{}
	}

	if s.OnOutlineViewModeChange != nil {
		s.OnOutlineViewModeChange(next)
	}
	c.Invalidate()
}

func outlineIndexByBlockID(items []model.OutlineItem, id model.BlockID) int {
	if id == 0 {
		return -1
	}
	for i := range items {
		if items[i].BlockID == id {
			return i
		}
	}
	return -1
}

func outlinePosition(items []model.OutlineItem, block int) int {
	return sort.Search(len(items), func(i int) bool { return items[i].BlockIndex >= block })
}

func headingOutlineItem(idx int, b *model.Block) model.OutlineItem {
	raw := b.PlainText()
	if strings.IndexByte(raw, '\r') >= 0 {
		raw = strings.ReplaceAll(raw, "\r\n", " ")
		raw = strings.ReplaceAll(raw, "\r", " ")
	}
	if strings.IndexByte(raw, '\n') >= 0 {
		raw = strings.ReplaceAll(raw, "\n", " ")
	}
	return model.OutlineItem{
		BlockIndex: idx,
		BlockID:    b.ID,
		Level:      min(b.Kind.HeadingLevel(), 4),
		Title:      strings.TrimSpace(raw),
	}
}

func appendHeadings(items []model.OutlineItem, blocks []model.Block, base int) []model.OutlineItem {
	for i := range blocks {
		b := &blocks[i]
		if b.Kind.IsHeading() {
			if item := headingOutlineItem(base+i, b); item.Title != "" {
				items = append(items, item)
			}
		}
	}
	return items
}

// Count by range before reading the titles. Workers write into disjoint
// slices and never touch editor state. Empty titles leave holes to compact.
func largeOutline(blocks []model.Block, workers int) []model.OutlineItem {
	var bounds [maxBlockWorkers + 1]int
	runBlockBatches(len(blocks), workers, func(i, start, end int) {
		n := 0
		for j := start; j < end; j++ {
			if blocks[j].Kind.IsHeading() {
				n++
			}
		}
		bounds[i+1] = n
	})
	for i := 0; i < workers; i++ {
		bounds[i+1] += bounds[i]
	}
	if bounds[workers] == 0 {
		return nil
	}
	items := make([]model.OutlineItem, 0, bounds[workers])
	var parts [maxBlockWorkers][]model.OutlineItem
	runBlockBatches(len(blocks), workers, func(i, start, end int) {
		if bounds[i] < bounds[i+1] {
			parts[i] = appendHeadings(items[bounds[i]:bounds[i]:bounds[i+1]], blocks[start:end], start)
		}
	})
	for _, part := range parts[:workers] {
		items = append(items, part...)
	}
	clear(items[len(items):cap(items)])
	if len(items) == 0 {
		return nil
	}
	return items
}

// A same-kind edit cannot move any other heading. Blank titles are absent
// from the outline, so typing or deleting the last character changes membership.
func (s *Session) updateOutlineHeading(idx int, b *model.Block) {
	item := headingOutlineItem(idx, b)
	i := outlinePosition(s.outlineCache, idx)
	found := i < len(s.outlineCache) && s.outlineCache[i].BlockIndex == idx
	switch {
	case found && item.Title == "":
		s.outlineCache = slices.Delete(s.outlineCache, i, i+1)
	case found:
		s.outlineCache[i] = item
	case item.Title != "":
		s.outlineCache = slices.Insert(s.outlineCache, i, item)
	}
}

func (s *Session) resolveActiveOutlineIndex(items []model.OutlineItem, now time.Time) int {
	if len(items) == 0 {
		return -1
	}
	if s.outlineMode == outlineModePanel && s.outlineSelectedBlockID != 0 {
		if idx := outlineIndexByBlockID(items, s.outlineSelectedBlockID); idx >= 0 {
			return idx
		}
	}
	if s.outlineJumpLockID != 0 && (s.outlineJumpLockUntil.IsZero() || now.Before(s.outlineJumpLockUntil)) {
		if idx := outlineIndexByBlockID(items, s.outlineJumpLockID); idx >= 0 {
			return idx
		}
	}
	if s.outlinePreferScroll {
		if s.bodyScroll.MaxY > 0 && s.bodyScroll.Y >= s.bodyScroll.MaxY-4 {
			return len(items) - 1
		}
		vpTop := s.scrollRect.Y + max(s.jumpTopClearance(), theme.Space24)
		// With no collapsed ranges every row has a position in the height
		// index. Use live rectangles at the viewport edge, just as below.
		if s.virtIndexActive() && len(s.folded) == 0 && s.currentDragVirtKey() == 0 {
			next := sort.Search(len(items), func(i int) bool {
				r, _ := s.blockRect(items[i].BlockID)
				return r.Y > vpTop
			})
			return max(0, next-1)
		}
		sawRect := false
		scrollIdx := 0
		for i, it := range items {
			if r, ok := s.blockRect(it.BlockID); ok {
				sawRect = true
				if r.Y <= vpTop {
					scrollIdx = i
				}
			}
		}
		if sawRect {
			return scrollIdx
		}
	}
	if s.outlineLastClickedID != 0 {
		if idx := outlineIndexByBlockID(items, s.outlineLastClickedID); idx >= 0 {
			return idx
		}
	}

	anchorIdx := s.focusedBlock
	if s.jump.block != 0 {
		if hi := s.blockIndexByID(s.jump.block); hi >= 0 {
			anchorIdx = hi
		}
	}
	return max(0, outlinePosition(items, anchorIdx+1)-1)
}

func (s *Session) syncOutlineTracking(c *ui.Context, now time.Time) {
	if s.outlineJumpLockID != 0 {
		if s.outlineJumpLockUntil.IsZero() {
			s.outlineJumpLockUntil = now.Add(theme.OutlineJumpLockMs * time.Millisecond)
			s.outlineWakeUntil = now.Add(theme.OutlineScrollWakeMs * time.Millisecond)
			s.outlineIdleFadeAt = time.Time{}
		}
		if now.Before(s.outlineJumpLockUntil) {
			if !testing.Testing() {
				c.After(s.outlineJumpLockUntil.Sub(now) + 5*time.Millisecond)
			}
		} else {
			s.outlineJumpLockID = 0
			s.outlineJumpLockUntil = time.Time{}
		}
	}

	jumpLocked := s.outlineJumpLockID != 0 && now.Before(s.outlineJumpLockUntil)
	if !s.outlineScrollInit {
		s.outlineScrollInit = true
		s.outlineLastScrollY = s.bodyScroll.Y
		s.outlineLastFocusBlock = s.focusedBlock
		s.outlineLastDocRev = s.docRev
	} else if math.Abs(float64(s.bodyScroll.Y-s.outlineLastScrollY)) > 0.5 {
		s.outlineLastScrollY = s.bodyScroll.Y
		s.outlineWakeUntil = now.Add(theme.OutlineScrollWakeMs * time.Millisecond)
		s.outlineIdleFadeAt = time.Time{}
		if !jumpLocked {
			s.outlinePreferScroll = true
			s.outlineLastClickedID = 0
		}
	}

	if s.docRev != s.outlineLastDocRev {
		s.outlineLastDocRev = s.docRev
		s.outlineJumpLockID = 0
		s.outlineJumpLockUntil = time.Time{}
		jumpLocked = false
		s.outlinePreferScroll = false
		s.outlineLastClickedID = 0
	}
	if !jumpLocked && s.focusedBlock != s.outlineLastFocusBlock {
		s.outlineLastFocusBlock = s.focusedBlock
		s.outlinePreferScroll = false
		s.outlineLastClickedID = 0
	}
}

func (s *Session) outlineOpacity(c *ui.Context, el ui.Element, now time.Time) float32 {
	hoverOrOpen := s.outlineRailHovered || s.outlineMode != outlineModeClosed
	scrollingWake := !s.outlineWakeUntil.IsZero() && now.Before(s.outlineWakeUntil)
	if scrollingWake && !testing.Testing() {
		c.After(s.outlineWakeUntil.Sub(now) + 5*time.Millisecond)
	} else if !s.outlineWakeUntil.IsZero() && !now.Before(s.outlineWakeUntil) {
		s.outlineWakeUntil = time.Time{}
	}

	target := theme.OutlineIdleOpacity
	if hoverOrOpen {
		s.outlineWasAwake = true
		s.outlineIdleFadeAt = time.Time{}
		target = 1.0
	} else if scrollingWake {
		s.outlineIdleFadeAt = time.Time{}
		target = 1.0
	} else if testing.Testing() {
		s.outlineWasAwake = false
		s.outlineIdleFadeAt = time.Time{}
	} else {
		if s.outlineWasAwake {
			s.outlineWasAwake = false
			s.outlineIdleFadeAt = now.Add(theme.OutlineIdleFadeDelayMs * time.Millisecond)
		}
		if !s.outlineIdleFadeAt.IsZero() {
			if rem := s.outlineIdleFadeAt.Sub(now); rem > 0 {
				target = 1.0
				c.After(rem + 5*time.Millisecond)
			} else {
				s.outlineIdleFadeAt = time.Time{}
			}
		}
	}
	if testing.Testing() {
		return target
	}
	return el.AnimateTo("outlineRailOpacity", target, outlineFadeAnim)
}

func (s *Session) renderOutlineRail(c *ui.Context) {
	vp, _, winH := s.overlayViewport(c)
	bounds, tickCount := s.outlineRailBounds(vp)
	if tickCount == 0 {
		s.closeOutline(0)
		s.outlineRailHovered = false
		s.outlineWasAwake = false
		s.outlineIdleFadeAt = time.Time{}
		return
	}
	items := s.Outline()
	now := c.Now()
	s.syncOutlineTracking(c, now)

	activeIdx := s.resolveActiveOutlineIndex(items, now)
	hoverIdx := outlineIndexByBlockID(items, s.outlineHoverBlockID)

	pal := theme.Ocean()
	ticks := sampleOutlineTicks(items, activeIdx, hoverIdx, tickCount)
	// Long notes keep the same preview. Only an explicit choice opens the list.
	preferList := s.outlineViewMode == model.OutlineViewList

	panelMargin := bui.MenuPx(theme.Space8)
	panelMinH := bui.MenuPx(theme.OutlinePanelMinHeight)
	panelMaxCap := bui.MenuPx(theme.OutlinePanelMaxHeight)
	panelMaxH := clampFloat32(vp.H*theme.OutlinePanelViewportRatio, panelMinH, panelMaxCap)
	if vp.H > 0 {
		panelMaxH = min(panelMaxH, max(vp.H-2*panelMargin, 0))
	}

	var (
		popupEl            ui.Element
		rail               ui.Element
		popupHovered       bool
		popupPendingLayout bool
		bridgeHovered      bool
		railHovered        bool
		hoveredTickID      model.BlockID
		listHoveredID      model.BlockID
		inputFocused       bool
		switchRequested    bool
		switchTarget       model.OutlineViewMode
	)

	// Keep both popup modes inside the editor, even with a docked sidebar.
	bottomEdge := max(winH-(vp.Y+vp.H), 0)
	railRight := bounds.X + bounds.W
	popupLeft := railRight + bui.MenuPx(theme.OutlineBridgeWidth)
	availPopupW := max(vp.X+vp.W-panelMargin-popupLeft, 0)
	// Fit in the margin whenever it leaves enough room for readable text.
	textLeft := vp.X + s.outlineLeftMargin() + theme.ScrollGutter/2 + s.leftContentGutter()
	cardW := clampFloat32(textLeft-popupLeft-panelMargin, bui.MenuPx(theme.OutlineHoverCardMinWidth), bui.MenuPx(theme.OutlineHoverCardWidth))
	hoverCardW := min(cardW, availPopupW)
	panelW := min(bui.MenuPx(theme.OutlinePanelWidth), availPopupW)

	ui.Overlay(c, func() {
		rail, railHovered, hoveredTickID = s.renderOutlineTicks(c, pal, items, ticks, activeIdx, hoverIdx, bounds)
		rail.Opacity(s.outlineOpacity(c, rail, now))

		if s.outlineMode != outlineModeClosed {
			bridgeH := max(bounds.H, bui.MenuPx(96))
			if s.outlineMode == outlineModePanel {
				estPanelH := min(panelMaxH, float32(len(items))*bui.MenuPx(theme.HeightCompact)+bui.MenuPx(60))
				bridgeH = max(bounds.H, estPanelH*0.5)
			}
			bridgeStage := ui.Column(c.Key("outline-bridge-stage")).
				Absolute().
				Top(vp.Y).
				Bottom(bottomEdge).
				Left(railRight).
				Width(popupLeft - railRight).
				Justify(ui.Center).
				AlignItems(ui.Center).
				PassThrough()
			bridgeStage.Children(func() {
				bridge := ui.Box(c.Key("outline-bridge")).Width(popupLeft - railRight).Height(bridgeH).PassThrough()
				bridgeHovered = s.pointerInElement(bridge)
			})
		}

		popupStage := ui.Column(c.Key("outline-popup-stage")).
			Absolute().
			Top(vp.Y).
			Bottom(bottomEdge).
			Left(popupLeft).
			Width(max(hoverCardW, panelW)).
			Justify(ui.Center).
			AlignItems(ui.Start).
			PassThrough()
		bui.Probe(popupStage, "outline-popup-stage")
		popupStage.Children(func() {
			switch s.outlineMode {
			case outlineModeHoverCard:
				// Track the displayed slot, not the heading number in a sampled note.
				if hoveredTickID != 0 {
					s.outlineCardBlockID = hoveredTickID
				}
				cardIdx := outlineIndexByBlockID(items, s.outlineCardBlockID)
				if cardIdx < 0 {
					cardIdx = activeIdx
					s.outlineCardBlockID = items[cardIdx].BlockID
				}
				slot, _ := slices.BinarySearch(ticks, cardIdx)
				tickY := bounds.Y + (float32(min(slot, len(ticks)-1))+0.5)*theme.OutlineTickHitHeight
				center, fits := s.outlinePreviewY(vp, popupLeft+hoverCardW, tickY)
				if !fits {
					// The ticks still jump when inline comments fill the viewport.
					return
				}
				card := s.renderOutlineHoverCard(c, pal, items, cardIdx, hoverCardW, &switchRequested, &switchTarget)
				dy := center - (vp.Y + vp.H/2)
				card.Translate(0, card.AnimateTo("outline-y", dy, outlineFollowAnim))
				popupEl = card
				popupPendingLayout = card.Bounds().W <= 0
				popupHovered = card.Hovered() || s.pointerInElement(card)
			case outlineModePanel:
				var panel ui.Element
				panel, listHoveredID, inputFocused = s.renderOutlinePanel(c, pal, items, activeIdx, panelW, panelMaxH, &switchRequested, &switchTarget)
				popupEl = panel
				popupPendingLayout = panel.Bounds().W <= 0
				popupHovered = panel.Hovered() || s.pointerInElement(panel)
			}
		})
	})

	if switchRequested {
		s.switchOutlineView(c, switchTarget, now)
		return
	}

	if (s.outlineMode == outlineModeHoverCard || s.outlineMode == outlineModePanel) && popupEl.Valid() && popupEl.PressedOutside() && (!rail.Valid() || rail.PressedOutside()) {
		s.clearOutlineOverlay(0)
		c.Invalidate()
		return
	}

	inHotZone := popupHovered || bridgeHovered || railHovered || hoveredTickID != 0 || listHoveredID != 0
	s.updateOutlineHoverState(c, now, items, preferList, inHotZone, popupPendingLayout, railHovered, hoveredTickID, listHoveredID, inputFocused)
}

func (s *Session) pointerInElement(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	r := el.Bounds()
	if r.W <= 0 || r.H <= 0 {
		return false
	}
	pt, over := s.windowPointerStatus()
	return over && pt.X >= r.X && pt.X <= r.X+r.W && pt.Y >= r.Y && pt.Y <= r.Y+r.H
}

func (s *Session) collabOutlinePeersByItem(items []model.OutlineItem) map[int][]CollabPeerOverlay {
	if s == nil || len(items) == 0 {
		return nil
	}
	all := s.collabAllBlockPeers()
	if len(all) == 0 {
		return nil
	}
	out := make(map[int][]CollabPeerOverlay)
	for blkIdx, peers := range all {
		if blkIdx < 0 || len(peers) == 0 {
			continue
		}
		sec := -1
		for i, it := range items {
			if it.BlockIndex <= blkIdx {
				sec = i
			} else {
				break
			}
		}
		if sec >= 0 {
			out[sec] = append(out[sec], peers...)
		}
	}
	return out
}

func renderOutlinePeerDots(c *ui.Context, peers []CollabPeerOverlay, pal theme.Palette, now time.Time) {
	if len(peers) == 0 {
		return
	}
	pulse := collabPulseFactor(now)
	maxDots := min(len(peers), 3)
	ui.Row(c).AlignItems(ui.Center).Gap(theme.Space2).Shrink(0).Children(func() {
		for _, peer := range peers[:maxDots] {
			col := theme.CollabColor(peer.ColorHex, pal)
			dot := ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(col).Shrink(0)
			if peer.IsActivelyEditing(now) {
				dot.Border(theme.Space2, col.Alpha(0.28+0.35*pulse))
			}
		}
	})
}

func (s *Session) renderOutlineHoverCard(c *ui.Context, pal theme.Palette, items []model.OutlineItem, cardIdx int, cardW float32, switchRequested *bool, switchTarget *model.OutlineViewMode) ui.Element {
	item := items[cardIdx]
	// Limit work during the spring to the currently previewed section. In
	// particular, don't rescan blank blocks or a large table on every frame.
	if s.outlinePreviewID != item.BlockID || s.outlinePreviewRev != s.docRev {
		s.outlinePreviewID, s.outlinePreviewRev = item.BlockID, s.docRev
		s.outlinePreviewText = item.Preview
		if s.outlinePreviewText == "" {
			s.outlinePreviewText = s.outlinePreviewAfter(item.BlockIndex)
		}
	}

	space4 := bui.MenuPx(theme.Space4)
	space6 := bui.MenuPx(theme.Space6)
	space8 := bui.MenuPx(theme.Space8)
	buttonSize := bui.MenuPx(theme.HeightMicro)
	card := bui.MenuShellSurface(ui.Column(c.Key("outline-hovercard")).
		Width(cardW).Padding(space4)).
		TransformOrigin(0, 0.5).
		Transition(bui.OutlinePopoverTransition()).
		HandleInput(s.ForwardDocumentScroll)
	bui.Probe(card, "outline-hovercard")

	card.Children(func() {
		body := ui.ButtonBase(c.Key("outline-hovercard-body")).
			FillWidth().Padding(space6, space8).Radius(bui.MenuPx(theme.RadiusMD)).
			Cursor(ui.CursorPointer).KeepFocus().FocusRing(false).Label(item.Title)
		if body.Pressed() {
			body.Background(pal.Selected)
		} else if body.Hovered() {
			body.Background(pal.Hover)
		}
		body.Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(space4).Children(func() {
				ui.Row(c).FillWidth().MinHeight(buttonSize).AlignItems(ui.Center).Padding(0, buttonSize, 0, 0).Gap(space4).Children(func() {
					ui.Text(c, item.Title).Grow(1).MinWidth(0).
						FontSize(bui.MenuPx(theme.FontBody)).FontWeight(theme.WeightTitle).TextColor(pal.Text).MaxLines(2)
					if peers := s.collabOutlinePeersByItem(items)[cardIdx]; len(peers) > 0 {
						renderOutlinePeerDots(c, peers, pal, c.Now())
					}
				})
				if s.outlinePreviewText != "" {
					ui.Text(c, s.outlinePreviewText).
						FontSize(bui.MenuPx(theme.FontSmall)).FixedLineHeight(bui.MenuPx(theme.LineSmall)).TextColor(pal.TextSecondary).MaxLines(3)
				}
			})
		})
		if body.Clicked() {
			s.JumpToBlock(item.BlockIndex)
			c.Invalidate()
		}
		label := theme.Tr("切换为目录视图", "Switch to outline list")
		expandBtn := bui.IconButton(c, icons.AiList, bui.IconButtonOptions{
			ID: "outline-expand-btn", Label: label,
			TooltipSpec: &bui.TooltipSpec{Rows: []bui.TooltipRow{{
				Trigger: label, Badge: fmt.Sprintf("H%d", item.Level), Detail: fmt.Sprintf("%d / %d", cardIdx+1, len(items)),
			}}},
			Size: buttonSize, IconSize: bui.MenuPx(theme.IconInline), Radius: bui.MenuPx(theme.RadiusMD),
		}).Absolute().Top(space4 + space6).Right(space4 + space6)
		if expandBtn.Clicked() {
			*switchTarget = model.OutlineViewList
			*switchRequested = true
		}
	})
	return card
}

func (s *Session) renderOutlinePanel(c *ui.Context, pal theme.Palette, items []model.OutlineItem, activeIdx int, panelW, panelMaxH float32, switchRequested *bool, switchTarget *model.OutlineViewMode) (ui.Element, model.BlockID, bool) {
	glassShell := theme.GlassShellEnabled()
	space2 := bui.MenuPx(theme.Space2)
	space6 := bui.MenuPx(theme.Space6)
	space8 := bui.MenuPx(theme.Space8)
	space10 := bui.MenuPx(theme.Space10)
	space12 := bui.MenuPx(theme.Space12)
	heightCompact := bui.MenuPx(theme.HeightCompact)
	fontSmall := bui.MenuPx(theme.FontSmall)
	lineSmall := bui.MenuPx(theme.LineSmall)

	panel := bui.MenuShellSurface(ui.Column(c.Key("outline-popover")).
		Width(panelW).MaxHeight(panelMaxH)).
		TransformOrigin(0, 0.5).
		Transition(bui.OutlinePopoverTransition()).
		Bind(&s.outlinePanelHandle)
	bui.Probe(panel, "outline-popover")

	var (
		listHoveredID model.BlockID
		inputFocused  bool
	)

	panel.Children(func() {
		ui.Row(c.Key("outline-panel-header")).FillWidth().
			Padding(space8, space8, space6, space8).
			Gap(space6).AlignItems(ui.Center).
			Children(func() {
				inFocusNow := s.outlineInputHandle.Focused(c)
				inBorder := pal.Hairline
				if inFocusNow {
					inBorder = pal.Accent
				}
				inPadX := space8
				if glassShell {
					inPadX = space10
				}
				field := ui.Row(c).Grow(1).MinWidth(0).Height(heightCompact).
					PaddingX(inPadX).Gap(space6).AlignItems(ui.Center)
				// 玻璃面板里筛选行直接平铺，靠下面那条线和列表分开，不再套一枚胶囊。
				if !glassShell {
					field.Radius(bui.MenuPx(theme.RadiusMD)).Background(pal.Paper).Border(1, inBorder)
				}
				field.Children(func() {
					icons.DrawAnimated(c, icons.FindSearch, bui.MenuPx(theme.IconMicro), pal.DuoIconColors(pal.TextSecondary), s.outlineFilter != "")
					in := ui.TextInputBase(c.Key("outline-filter-input"), &s.outlineFilter).
						Grow(1).MinWidth(0).Height(heightCompact).Padding(0).
						FontSize(fontSmall).FixedLineHeight(lineSmall).
						TextColor(pal.Text).CaretColor(pal.Accent).
						Placeholder(theme.Tr("筛选目录…", "Filter headings…")).
						PlaceholderColor(pal.Placeholder).
						Label(theme.Tr("筛选目录", "Filter headings")).
						Bind(&s.outlineInputHandle)
					bui.InputEditMenu(in)
					bui.Probe(in, "outline-filter-input")
					inComposing := in.Composing()
					if s.outlineFocusPending {
						in.Focus()
						s.outlineFocusPending = false
					}
					s.outlineInputComposing = inComposing
					in.ObserveInput(func(ev ui.InputEvent) {
						switch ev.Kind {
						case ui.InputCompose:
							s.outlineInputComposing = ev.Text != ""
						case ui.InputText, ui.InputCommand:
							s.outlineInputComposing = false
						}
					})
					in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
						if k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift) {
							return true
						}
						if !isOutlineNavKey(k.Key, k.Mods) {
							return false
						}
						if (inComposing && k.Text() == s.outlineFilter) || s.outlineInputComposing {
							return false
						}
						if delta, ok := outlineNavDelta(k.Key, k.Mods); ok {
							s.stepOutlineSelection(c, k.Text(), delta)
							return true
						}
						if k.Key == ui.KeyEnter && k.Mods == 0 {
							s.confirmOutlineSelection(c, k.Text())
							return true
						}
						if k.Key == ui.KeyEscape && k.Mods == 0 {
							if k.Text() != "" || s.outlineFilter != "" {
								k.SetText("")
								s.outlineLastFilterQuery = ""
								s.outlineSelectedBlockID = 0
								s.outlineListScroll.Y = 0
								s.outlineRevealPending = true
								c.Invalidate()
								return true
							}
							return s.escapeOutlinePanel(c, true)
						}
						return false
					}))
					inputFocused = in.Focused()
				})

				toggleTooltip := theme.Tr("切换为卡片视图", "Switch to card preview")
				toggleBtn := bui.IconButton(c, icons.WindowRestore, bui.IconButtonOptions{
					ID:       "outline-view-toggle-btn",
					Label:    toggleTooltip,
					Tooltip:  toggleTooltip,
					Size:     heightCompact,
					IconSize: bui.MenuPx(theme.IconInline),
					Radius:   bui.MenuPx(theme.RadiusMD),
					Active:   false,
				})
				if toggleBtn.Clicked() {
					*switchTarget = model.OutlineViewCard
					*switchRequested = true
				}
			})

		bui.MenuDivider(c, pal.MenuSeparator, 0)

		filtered := outlineFilteredIndices(items, s.outlineFilter)
		s.syncOutlineFilterSelection(c, items, filtered)
		if s.outlineSelectedBlockID != 0 {
			if idx := outlineIndexByBlockID(items, s.outlineSelectedBlockID); idx >= 0 {
				activeIdx = idx
			}
		} else if s.outlineJumpLockID != 0 && (s.outlineJumpLockUntil.IsZero() || time.Now().Before(s.outlineJumpLockUntil)) {
			if idx := outlineIndexByBlockID(items, s.outlineJumpLockID); idx >= 0 {
				activeIdx = idx
			}
		}

		headerH := heightCompact + space8 + space6 + 3
		scrollMaxH := max(panelMaxH-headerH, 0)
		bui.Scroll(c.Key("outline-scroll"), &s.outlineListScroll).FillWidth().MaxHeight(scrollMaxH).Children(func() {
			ui.Column(c.Key("outline-list")).FillWidth().Padding(space6).Gap(space2).Children(func() {
				rowH, rowRad, hoverBG := heightCompact, bui.MenuPx(theme.RadiusMD), pal.Hover
				if glassShell {
					rowH, rowRad, hoverBG = bui.MenuPx(theme.GlassMenuItemHeight), bui.MenuPx(theme.RadiusListG), pal.Glass(false).MenuHoverBG
				}
				outlinePeers := s.collabOutlinePeersByItem(items)
				outlineNow := time.Now()
				for _, origIdx := range filtered {
					item := items[origIdx]
					isActive := origIdx == activeIdx
					indent := bui.MenuPx(outlinePanelIndent(item.Level))
					row := ui.ButtonBase(c.Key(origIdx)).
						FillWidth().Height(rowH).
						Padding(0, max(space8-1, 0), 0, max(indent+space8-1, 0)).Gap(space6).
						AlignItems(ui.Center).Radius(rowRad).Cursor(ui.CursorPointer).
						KeepFocus().FocusRing(false).Label(item.Title)
					rowHovered := row.Hovered()
					rowPressed := row.Pressed()
					if rowHovered {
						listHoveredID = item.BlockID
					}

					// Hot: under the pointer, or the heading the editor's pointer is over.
					rowHot := rowHovered || (s.outlineHoverBlockID != 0 && item.BlockID == s.outlineHoverBlockID)
					rowBG, rowBD := ui.Transparent, ui.Transparent
					textCol := pal.TextSecondary
					fontW := theme.WeightRegular
					if isActive {
						rowBG, rowBD = pal.Selected, pal.SelectedBorder
						textCol = pal.Text
						fontW = theme.WeightControl
					} else if rowPressed {
						rowBG = pal.Selected
						textCol = pal.Text
					} else if rowHot {
						rowBG = hoverBG
						textCol = pal.Text
					}
					slide := glassShell && isActive && bui.SlidesSelection(c)
					if glassShell {
						// A sliding capsule, drawn as the row's first child, is the selection surface.
						bui.GlassListRowSurface(row, !slide && (isActive || rowPressed), !isActive && rowHot)
					} else {
						bui.AnimateSurfaceColors(row, rowBG, rowBD, true)
					}

					row.Children(func() {
						bui.FadeText(c.Key("outline-label"), item.Title).FontSize(fontSmall).FontWeight(fontW).
							TextColor(textCol).Grow(1).MinWidth(0)
						if rowPeers := outlinePeers[origIdx]; len(rowPeers) > 0 {
							renderOutlinePeerDots(c, rowPeers, pal, outlineNow)
						}
						if slide {
							bui.SlidingSelectionPill(c, outlineSelectionMatch{session: s})
						}
					})
					bui.Probe(row, fmt.Sprintf("outline-item-%d", origIdx))
					if isActive && s.outlineRevealPending {
						row.ScrollIntoView(ui.ScrollIntoViewOptions{
							Block:     ui.ScrollNearest,
							Inline:    ui.ScrollNearest,
							Animation: bui.JumpScrollAnimation(true),
						})
						s.outlineRevealPending = false
					}
					if row.Clicked() {
						hadPanelFocus := s.outlineInputHandle.Focused(c) || s.outlinePanelHandle.FocusWithin(c)
						s.JumpToBlock(item.BlockIndex)
						if hadPanelFocus {
							s.restoreEditorFocusAfterOutline()
						}
						c.Invalidate()
					}
				}
				s.outlineRevealPending = false
				if len(filtered) == 0 {
					ui.Row(c).FillWidth().Padding(space12, space8).Justify(ui.Center).Children(func() {
						ui.Text(c, theme.Tr("无匹配标题", "No matching headings")).
							FontSize(fontSmall).TextColor(pal.TextSecondary).SingleLine()
					})
				}
			})
		})
	})

	if s.outlinePanelCapturesNav(c) && !inputFocused {
		if panel.OverlayShortcut(0, ui.KeyUp) {
			s.stepOutlineSelection(c, s.outlineFilter, -1)
		}
		if panel.OverlayShortcut(0, ui.KeyDown) {
			s.stepOutlineSelection(c, s.outlineFilter, 1)
		}
		if theme.IsMacOS() {
			if panel.OverlayShortcut(ui.Ctrl, ui.KeyP) {
				s.stepOutlineSelection(c, s.outlineFilter, -1)
			}
			if panel.OverlayShortcut(ui.Ctrl, ui.KeyN) {
				s.stepOutlineSelection(c, s.outlineFilter, 1)
			}
		}
		if panel.OverlayShortcut(0, ui.KeyEnter) {
			s.confirmOutlineSelection(c, s.outlineFilter)
		}
		if panel.OverlayShortcut(0, ui.KeyEscape) {
			s.escapeOutlinePanel(c, s.outlinePanelHandle.FocusWithin(c))
		}
	} else if inputFocused && s.outlineInputComposing {
		panel.OverlayShortcut(0, ui.KeyEscape)
	}

	return panel, listHoveredID, inputFocused
}

func outlineTickWidth(distance float32) float32 {
	// Smoothstep on either side of a neighbour keeps the centre and tail flat.
	start, end := theme.OutlineTickWidthHover, theme.OutlineTickWidthNear
	if distance >= 1 {
		start, end = theme.OutlineTickWidthNear, theme.OutlineTickWidthIdle
		distance = min(distance-1, 1)
	}
	return start + (end-start)*distance*distance*(3-2*distance)
}

func (s *Session) renderOutlineTicks(c *ui.Context, pal theme.Palette, items []model.OutlineItem, ticks []int, activeIdx, hoverIdx int, bounds ui.Rect) (ui.Element, bool, model.BlockID) {
	rail := ui.Column(c.Key("outline-rail")).
		Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.W).
		AlignItems(ui.Start).
		Gap(0).
		HandleInput(s.ForwardDocumentScroll)
	bui.Probe(rail, "outline-rail")

	// Keep the hit rows still. Only the ink follows the pointer, continuously
	// between adjacent rows, including in a downsampled outline.
	_, pointerY, over := rail.PointerPosition()
	hot := pointerY/theme.OutlineTickHitHeight - 0.5
	if !over {
		hot = -2
		if hoverIdx >= 0 {
			if slot, ok := slices.BinarySearch(ticks, hoverIdx); ok {
				hot = float32(slot)
			}
		}
	}
	var hoveredBlockID model.BlockID
	tickPeers := s.collabOutlinePeersByItem(items)
	tickNow := time.Now()
	tickPulse := collabPulseFactor(tickNow)
	rail.Children(func() {
		for slot, origIdx := range ticks {
			item := items[origIdx]
			isActive := origIdx == activeIdx
			secPeers := tickPeers[origIdx]
			tickBtn := ui.ButtonBase(c.Key(origIdx)).
				FillWidth().
				Height(theme.OutlineTickHitHeight).
				Padding(0, theme.OutlineTickHitPadX).
				AlignItems(ui.Center).
				Justify(ui.Start).
				Gap(theme.Space4).
				Cursor(ui.CursorPointer).
				KeepFocus().
				FocusRing(false).
				Label(item.Title)

			if tickBtn.Hovered() {
				hoveredBlockID = item.BlockID
			}

			distance := float32(math.Abs(float64(float32(slot) - hot)))
			barW := outlineTickWidth(distance)
			barCol := pal.OutlineBarDim
			if isActive {
				barW = max(barW, theme.OutlineTickWidthLit)
				barCol = pal.OutlineBarLit
			}
			barCol = barCol.Mix(pal.Text, max(0, 1-distance))
			tickBtn.Children(func() {
				barBox := ui.Box(c).Height(theme.OutlineTickHeight).Radius(theme.RadiusPill)
				ink := bounds.W - 2*theme.OutlineTickHitPadX
				if len(secPeers) > 0 {
					ink -= 2 * theme.Space4
				}
				idle := min(theme.OutlineTickWidthIdle, ink/2)
				width := idle + (ink-idle)*(barW-theme.OutlineTickWidthIdle)/(theme.OutlineTickWidthHover-theme.OutlineTickWidthIdle)
				barBox.Width(barBox.AnimateTo("w", width, outlineFollowAnim))
				barBox.Background(barBox.AnimateColor("ink", barCol, bui.FadeColor))
				if len(secPeers) > 0 {
					p0 := secPeers[0]
					pCol := theme.CollabColor(p0.ColorHex, pal)
					dot := ui.Box(c).Size(theme.Space4, theme.Space4).Radius(theme.RadiusPill).Background(pCol).Shrink(0)
					if p0.IsActivelyEditing(tickNow) {
						dot.Border(1, pCol.Alpha(0.35+0.35*tickPulse))
					}
				}
			})
			bui.Probe(tickBtn, fmt.Sprintf("outline-bar-%d", origIdx))
			if tickBtn.Clicked() {
				s.JumpToBlock(item.BlockIndex)
				c.Invalidate()
			}
		}
	})

	return rail, rail.Hovered(), hoveredBlockID
}

func (s *Session) updateOutlineHoverState(
	c *ui.Context,
	now time.Time,
	items []model.OutlineItem,
	preferList bool,
	inHotZone bool,
	popupPendingLayout bool,
	railHovered bool,
	hoveredTickID model.BlockID,
	listHoveredID model.BlockID,
	inputFocused bool,
) {
	busy := s.isMouseDragging() || s.dragBlockID != 0 || s.isTableExtending() || s.imgResizeBlock != 0 || s.tableDragBlock != 0 || s.tableResizeBlock != 0

	if busy {
		s.outlineRailHovered = false
		if s.outlineMode != outlineModeClosed || s.outlineHoverBlockID != 0 || s.outlineCardBlockID != 0 || !s.outlineLeaveAt.IsZero() {
			s.clearOutlineOverlay(0)
			c.Invalidate()
		}
		return
	}
	if !inHotZone && popupPendingLayout {
		c.Invalidate()
		return
	}
	if s.outlineRailHovered != inHotZone {
		s.outlineRailHovered = inHotZone
		c.Invalidate()
	}

	nextHoverID := hoveredTickID
	if nextHoverID == 0 {
		nextHoverID = listHoveredID
	}
	if nextHoverID != s.outlineHoverBlockID {
		s.outlineHoverBlockID = nextHoverID
		c.Invalidate()
	}

	if !inHotZone {
		s.outlineSuppressBlockID = 0

		switch s.outlineMode {
		case outlineModeHoverCard:
			if testing.Testing() {
				s.clearOutlineOverlay(0)
				c.Invalidate()
				return
			}
			if s.outlineLeaveAt.IsZero() {
				s.outlineLeaveAt = now
			}
			leaveDelay := theme.OutlineCardLeaveCloseMs * time.Millisecond
			if elapsed := now.Sub(s.outlineLeaveAt); elapsed >= leaveDelay {
				s.clearOutlineOverlay(0)
				c.Invalidate()
			} else {
				c.After(leaveDelay - elapsed + 5*time.Millisecond)
			}
		case outlineModePanel:
			if inputFocused {
				s.outlineLeaveAt = time.Time{}
				return
			}
			if testing.Testing() {
				s.clearOutlineOverlay(0)
				c.Invalidate()
				return
			}
			if s.outlineLeaveAt.IsZero() {
				s.outlineLeaveAt = now
			}
			leaveDelay := theme.OutlineListLeaveCloseMs * time.Millisecond
			if elapsed := now.Sub(s.outlineLeaveAt); elapsed >= leaveDelay {
				s.clearOutlineOverlay(0)
				c.Invalidate()
			} else {
				c.After(leaveDelay - elapsed + 5*time.Millisecond)
			}
		}
		return
	}

	s.outlineLeaveAt = time.Time{}

	switch s.outlineMode {
	case outlineModeClosed:
		if hoveredTickID == 0 && !railHovered {
			return
		}
		if s.outlineSuppressBlockID != 0 {
			// A diagonal exit after a click can cross the next tick. Leaving
			// the rail clears suppression immediately for a deliberate re-entry.
			if s.outlineJumpLockID != 0 || hoveredTickID == 0 || hoveredTickID == s.outlineSuppressBlockID {
				return
			}
			s.outlineSuppressBlockID = 0
		}
		targetID := hoveredTickID
		if targetID == 0 {
			targetID = items[0].BlockID
		}
		s.outlineHoverBlockID = targetID
		if !preferList {
			s.outlineMode = outlineModeHoverCard
			s.outlineCardBlockID = targetID
		} else {
			s.outlineMode = outlineModePanel
			s.outlineCardBlockID = targetID
			s.outlineRevealPending = true
		}
		c.Invalidate()

	case outlineModeHoverCard:
		if preferList {
			s.outlineMode = outlineModePanel
			s.outlineRevealPending = true
			c.Invalidate()
			return
		}

	case outlineModePanel:
		if !preferList {
			s.outlineMode = outlineModeHoverCard
			if hoveredTickID != 0 {
				s.outlineCardBlockID = hoveredTickID
			}
			s.outlineFilter = ""
			s.outlineSelectedBlockID = 0
			s.outlineLastFilterQuery = ""
			s.outlineRevealPending = false
			s.outlineInputComposing = false
			s.outlineListScroll.Y = 0
			c.Invalidate()
		}
	}
}

type outlineSelectionMatch struct{ session *Session }

func outlinePanelIndent(level int) float32 {
	switch {
	case level <= 1:
		return theme.Space8
	case level == 2:
		return theme.Space16
	case level == 3:
		return theme.Space24
	default:
		return theme.Space24 + theme.Space8
	}
}
