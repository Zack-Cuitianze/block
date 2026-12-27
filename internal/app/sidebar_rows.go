package app

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// A typical sidebar shows about 20–30 rows. Keep animation for short trees,
// but virtualize once the tree exceeds a few viewports to bound layout work.
const (
	treeVirtEnterRows = 64
	treeVirtExitRows  = 48
)

// syncVirtTree decides whether the tree should use virtualized flat rendering,
// applying hysteresis so expanding/collapsing near the threshold does not
// thrash between renderers. On a mode switch frame, suppressAll is true across
// all build passes sharing the same frame timestamp so remounted rows skip
// content-arrival fades.
func (s *SidebarUIState) syncVirtTree(now time.Time, rowCount int, probeEnabled bool) (canVirt bool, suppressAll bool) {
	if probeEnabled {
		canVirt = false
	} else if !s.virtTreeInited {
		canVirt = rowCount > treeVirtEnterRows
		s.virtTreeActive = canVirt
		s.virtTreeInited = true
		return canVirt, false
	} else if s.virtTreeActive {
		canVirt = rowCount >= treeVirtExitRows
	} else {
		canVirt = rowCount > treeVirtEnterRows
	}
	if !s.virtTreeInited {
		s.virtTreeActive = canVirt
		s.virtTreeInited = true
		return canVirt, false
	}
	if canVirt != s.virtTreeActive {
		s.virtTreeActive = canVirt
		s.virtSwitchAt = now
	}
	return canVirt, !s.virtSwitchAt.IsZero() && s.virtSwitchAt.Equal(now)
}

type sidebarRowCacheKey struct {
	entriesPtr  *model.FileEntry
	entriesLen  int
	expandedCnt int
	expandedXor uint64
	expandedSum uint64
	revealRoot  string
}

func fnv1a64String(s string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

// expandedDirsSignature computes an order-independent signature over the set of
// expanded directory paths. Because ExpandedDirs is mutated directly from other
// files, this lightweight O(|ExpandedDirs|) check guarantees cache invalidation
// without requiring callers to bump a version counter.
func expandedDirsSignature(expanded map[string]bool) (count int, xorHash, sumHash uint64) {
	for k, v := range expanded {
		if !v {
			continue
		}
		count++
		h := fnv1a64String(k)
		xorHash ^= h
		sumHash += h * 0x9e3779b97f4a7c15
	}
	return count, xorHash, sumHash
}

func makeSidebarRowCacheKey(entries []model.FileEntry, expanded map[string]bool, revealRoot string) sidebarRowCacheKey {
	var ptr *model.FileEntry
	if len(entries) > 0 {
		ptr = &entries[0]
	}
	cnt, xorH, sumH := expandedDirsSignature(expanded)
	return sidebarRowCacheKey{
		entriesPtr:  ptr,
		entriesLen:  len(entries),
		expandedCnt: cnt,
		expandedXor: xorH,
		expandedSum: sumH,
		revealRoot:  revealRoot,
	}
}

// syncFlatRows returns the cached flattened tree rows for entries, rebuilding
// only when the entries slice, ExpandedDirs set, or RevealRoot changes.
func (s *SidebarUIState) syncFlatRows(entries []model.FileEntry) []flatTreeRow {
	key := makeSidebarRowCacheKey(entries, s.ExpandedDirs, s.RevealRoot)
	if s.treeRowsValid && s.treeRowsKey == key {
		return s.treeRows
	}
	s.treeRowsKey = key
	s.treeRowIndex = nil
	s.treeRowsValid = true
	s.pinRowPath = ""
	s.pinRowIdx = -1

	if len(entries) == 0 {
		clear(s.treeRows)
		s.treeRows = s.treeRows[:0]
		return s.treeRows
	}

	rows := s.treeRows[:0]
	if cap(rows) < len(entries) {
		rows = make([]flatTreeRow, 0, len(entries))
	}
	flattenEntries(entries, 0, s.ExpandedDirs, &rows)
	if s.RevealRoot != "" {
		assignRevealOrder(rows, s.RevealRoot)
	}
	// Release oversized backing storage if the tree shrank significantly.
	if cap(rows)/2 > max(len(rows), 128) {
		shrunk := make([]flatTreeRow, len(rows))
		copy(shrunk, rows)
		rows = shrunk
	}
	s.treeRows = rows
	return rows
}

// Build a path index only while a selection needs it. It follows the same
// lifetime as the flattened rows, so a rescan or collapse invalidates both.
func (s *SidebarUIState) cachedRows(rows []flatTreeRow) bool {
	return s.treeRowsValid && len(rows) > 0 && len(rows) == len(s.treeRows) && &rows[0] == &s.treeRows[0]
}

func (s *SidebarUIState) selectionIndex(rows []flatTreeRow) map[string]int {
	cached := s.cachedRows(rows)
	if cached && s.treeRowIndex != nil {
		return s.treeRowIndex
	}
	index := make(map[string]int, len(rows))
	for i := range rows {
		index[filepath.Clean(rows[i].Entry.Path)] = i
	}
	if cached {
		s.treeRowIndex = index
	}
	return index
}

func (s *SidebarUIState) findFlatRowIndex(rows []flatTreeRow, path string) int {
	if path == "" {
		return -1
	}
	clean := filepath.Clean(path)
	if s.treeRowIndex != nil && s.cachedRows(rows) {
		if idx, ok := s.treeRowIndex[clean]; ok {
			return idx
		}
		return -1
	}
	if s.pinRowPath == clean && s.pinRowIdx >= 0 && s.pinRowIdx < len(rows) && filepath.Clean(rows[s.pinRowIdx].Entry.Path) == clean {
		return s.pinRowIdx
	}
	for i := range rows {
		if rows[i].Entry.Path == path || filepath.Clean(rows[i].Entry.Path) == clean {
			s.pinRowPath = clean
			s.pinRowIdx = i
			return i
		}
	}
	return -1
}

func findEntrySiblings(entries []model.FileEntry, cleanTarget string) ([]model.FileEntry, int) {
	for i := range entries {
		if entries[i].Path == cleanTarget || filepath.Clean(entries[i].Path) == cleanTarget {
			return entries, i
		}
	}
	for i := range entries {
		if !entries[i].IsDir || len(entries[i].Children) == 0 {
			continue
		}
		if !isSameOrDescendant(cleanTarget, entries[i].Path) {
			continue
		}
		if sibs, idx := findEntrySiblings(entries[i].Children, cleanTarget); idx >= 0 {
			return sibs, idx
		}
	}
	return nil, -1
}

func findDeletedAnchorRow(rows []flatTreeRow, cleanTarget string) int {
	if cleanTarget == "" {
		return -1
	}
	bestAncestor := -1
	bestLen := -1
	for i := range rows {
		cp := filepath.Clean(rows[i].Entry.Path)
		if cp == cleanTarget {
			return i
		}
		if rows[i].Entry.IsDir && isSameOrDescendant(cleanTarget, cp) && len(cp) > bestLen {
			bestAncestor = i
			bestLen = len(cp)
		}
	}
	return bestAncestor
}

// neighborFilesForDeletedPath returns surviving file candidates in fallback order
// when deleting deletedTarget (a file or a folder containing activePath):
//  1. Single-file deletion: same-directory siblings above (nearest first), then below.
//  2. Visible sidebar rows above the deleted anchor (nearest first), then below.
//
// Collapsed folders are never auto-expanded to fabricate a neighbor.
func neighborFilesForDeletedPath(entries []model.FileEntry, expanded map[string]bool, deletedTarget, activePath string) []string {
	if len(entries) == 0 || deletedTarget == "" {
		return nil
	}
	cleanTarget := filepath.Clean(deletedTarget)
	cleanActive := ""
	if activePath != "" {
		cleanActive = filepath.Clean(activePath)
	}
	prefix := cleanTarget + string(filepath.Separator)
	isDeleted := func(p string) bool {
		cp := filepath.Clean(p)
		return cp == cleanTarget || strings.HasPrefix(cp, prefix)
	}

	var out []string
	seen := make(map[string]bool)
	addFile := func(e *model.FileEntry) {
		if e == nil || e.IsDir || e.Path == "" {
			return
		}
		cp := filepath.Clean(e.Path)
		if isDeleted(cp) || seen[cp] {
			return
		}
		seen[cp] = true
		out = append(out, cp)
	}

	if cleanActive == cleanTarget {
		if sibs, idx := findEntrySiblings(entries, cleanTarget); idx >= 0 {
			for i := idx - 1; i >= 0; i-- {
				addFile(&sibs[i])
			}
			for i := idx + 1; i < len(sibs); i++ {
				addFile(&sibs[i])
			}
		}
	}

	var rows []flatTreeRow
	flattenEntries(entries, 0, expanded, &rows)
	anchorIdx := findDeletedAnchorRow(rows, cleanTarget)
	if anchorIdx < 0 && cleanActive != "" && cleanActive != cleanTarget {
		anchorIdx = findDeletedAnchorRow(rows, cleanActive)
	}
	if anchorIdx >= 0 {
		for i := anchorIdx - 1; i >= 0; i-- {
			addFile(rows[i].Entry)
		}
		for i := anchorIdx + 1; i < len(rows); i++ {
			addFile(rows[i].Entry)
		}
	}
	return out
}

// renderVirtualizedTreeRows renders the visible [firstIdx, lastIdx) window plus
// any pinned rows (active inline rename, drag-drop target, or pending reveal) at their exact
// vertical offsets so focus and drag state survive scrolling on 100k-row trees.
// Sliced viewport rows always pass suppressArrival=true (matching ui.List's
// recycled-row semantics) so collapsing a folder, deleting rows, expanding, or
// resizing the viewport never flashes re-entering rows from opacity 0.
func renderVirtualizedTreeRows(c *ui.Context, p SidebarProps, rows []flatTreeRow, firstIdx, lastIdx int, rowGap float32, treeFocus ui.Element, suppressHover bool, anyDragOver *bool, rowClicked *bool) {
	renderRow := func(r flatTreeRow) {
		rowEl, dragOver := renderTreeRow(c, p, rows, r, treeFocus, suppressHover, true, rowClicked)
		if dragOver {
			*anyDragOver = true
		}
		if r.Entry.IsDir && rowEl.Valid() {
			if r.Expanded {
				rowEl.Jump("drawerOpen", 1)
			} else {
				rowEl.Jump("drawerOpen", 0)
			}
		}
	}
	var pins [4]int
	pinCount := 0
	addPin := func(path string) {
		if path == "" || pinCount >= len(pins) {
			return
		}
		idx := p.State.findFlatRowIndex(rows, path)
		if idx < 0 || (idx >= firstIdx && idx < lastIdx) {
			return
		}
		for i := 0; i < pinCount; i++ {
			if pins[i] == idx {
				return
			}
		}
		pins[pinCount] = idx
		pinCount++
	}
	addPin(p.State.RenamingPath)
	addPin(p.State.drop.Row)
	addPin(p.State.RevealNotePath)
	if p.State.RevealCursor {
		addPin(p.State.CursorPath)
	}
	if pinCount > 1 {
		slices.Sort(pins[:pinCount])
	}

	emitSpacer := func(key string, count int) {
		if count <= 0 {
			return
		}
		h := float32(count)*theme.TreeRowPitch - rowGap
		ui.Box(c.Key(key)).FillWidth().Height(max(h, 0)).Opacity(1)
	}

	topSpacerKey := func(i int) string {
		switch i {
		case 0:
			return "tree-virt-pin-top-0"
		case 1:
			return "tree-virt-pin-top-1"
		case 2:
			return "tree-virt-pin-top-2"
		default:
			return "tree-virt-pin-top-3"
		}
	}
	botSpacerKey := func(i int) string {
		switch i {
		case 0:
			return "tree-virt-pin-bot-0"
		case 1:
			return "tree-virt-pin-bot-1"
		case 2:
			return "tree-virt-pin-bot-2"
		default:
			return "tree-virt-pin-bot-3"
		}
	}

	cursor := 0
	for i := 0; i < pinCount; i++ {
		if pins[i] >= firstIdx {
			break
		}
		emitSpacer(topSpacerKey(i), pins[i]-cursor)
		renderRow(rows[pins[i]])
		cursor = pins[i] + 1
	}

	emitSpacer("tree-virt-top", firstIdx-cursor)
	for i := firstIdx; i < lastIdx; i++ {
		renderRow(rows[i])
	}
	cursor = lastIdx

	for i := 0; i < pinCount; i++ {
		if pins[i] < lastIdx {
			continue
		}
		emitSpacer(botSpacerKey(i), pins[i]-cursor)
		renderRow(rows[pins[i]])
		cursor = pins[i] + 1
	}

	emitSpacer("tree-virt-bot", len(rows)-cursor)
}
