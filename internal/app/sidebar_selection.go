package app

import (
	"path/filepath"
	"strings"
	"time"

	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

const treeHoverExpandDelay = 550 * time.Millisecond

func isStrictDescendant(path, ancestor string) bool {
	cp := filepath.Clean(path)
	ca := filepath.Clean(ancestor)
	return len(cp) > len(ca) && cp[len(ca)] == filepath.Separator && strings.HasPrefix(cp, ca)
}

// pruneDescendantPaths cleans, deduplicates, and removes any path whose
// ancestor folder is also present in paths, preserving first-seen order.
func pruneDescendantPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	cleaned := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		cp := filepath.Clean(p)
		if seen[cp] {
			continue
		}
		seen[cp] = true
		cleaned = append(cleaned, cp)
	}
	if len(cleaned) <= 1 {
		return cleaned
	}
	// Only prefixes ending at separators can be ancestors. All paths are
	// already clean and in seen, including parents that appear later.
	out := cleaned[:0]
nextPath:
	for _, p := range cleaned {
		for i := 0; i < len(p); i++ {
			if p[i] == filepath.Separator && seen[p[:i]] {
				continue nextPath
			}
		}
		out = append(out, p)
	}
	clear(cleaned[len(out):])
	return out
}

// HasTreeFocus reports whether the file tree currently owns keyboard focus
// without an active popup or inline rename intercepting keys.
func (s *SidebarUIState) HasTreeFocus(c *ui.Context) bool {
	return s != nil && c != nil && s.treeFocusHandle.FocusWithin(c) && s.RenamingPath == "" && !s.HasActiveOverlay()
}

// OwnsEditorYield reports whether the sidebar (focused file tree or inline
// rename) should suspend window-level editor mutation shortcuts for this frame.
func (s *SidebarUIState) OwnsEditorYield(c *ui.Context) bool {
	return s != nil && c != nil && (s.treeFocusHandle.FocusWithin(c) || s.RenamingPath != "")
}

// OwnsEscape reports whether Escape should be handled by the sidebar (closing a
// popup/rename or clearing tree selection / cut state) before outer drawers or
// floating cards dismiss.
func (s *SidebarUIState) OwnsEscape(c *ui.Context) bool {
	if s == nil {
		return false
	}
	if s.HasActiveOverlay() {
		return true
	}
	return s.HasTreeFocus(c) && (s.HasSelection() || s.HasCutClipboard())
}

// HasSelection reports whether one or more rows are explicitly selected.
func (s *SidebarUIState) HasSelection() bool {
	return s != nil && len(s.SelectedPaths) > 0
}

// HasMultiSelection reports whether 2 or more rows are currently selected.
func (s *SidebarUIState) HasMultiSelection() bool {
	return s != nil && len(s.SelectedPaths) > 1
}

// SelectedCount returns the number of explicitly selected rows.
func (s *SidebarUIState) SelectedCount() int {
	if s == nil {
		return 0
	}
	return len(s.SelectedPaths)
}

// IsSelected reports whether path is in the explicit tree selection set.
func (s *SidebarUIState) IsSelected(path string) bool {
	if s == nil || len(s.SelectedPaths) == 0 || path == "" {
		return false
	}
	return s.SelectedPaths[filepath.Clean(path)]
}

// IsMultiSelected reports whether path is part of a multi-item selection (>=2).
func (s *SidebarUIState) IsMultiSelected(path string) bool {
	return s.HasMultiSelection() && s.IsSelected(path)
}

// ClearSelection empties the explicit multi-selection set.
func (s *SidebarUIState) ClearSelection() {
	if s == nil || len(s.SelectedPaths) == 0 {
		return
	}
	clear(s.SelectedPaths)
}

// HasClipboard reports whether the sidebar file clipboard holds copied/cut paths.
func (s *SidebarUIState) HasClipboard() bool {
	return s != nil && len(s.ClipboardPaths) > 0
}

// HasCutClipboard reports whether the sidebar clipboard currently holds a pending Cut.
func (s *SidebarUIState) HasCutClipboard() bool {
	return s != nil && s.ClipboardCut && len(s.ClipboardPaths) > 0
}

// IsCutPath reports whether path (or an ancestor of path) is currently cut.
func (s *SidebarUIState) IsCutPath(path string) bool {
	if !s.HasCutClipboard() || path == "" {
		return false
	}
	cp := filepath.Clean(path)
	for _, p := range s.ClipboardPaths {
		if isSameOrDescendant(cp, p) {
			return true
		}
	}
	return false
}

// SetClipboard stores normalized top-level paths in the sidebar file clipboard.
func (s *SidebarUIState) SetClipboard(paths []string, cut bool) {
	if s == nil {
		return
	}
	s.ClipboardPaths = pruneDescendantPaths(paths)
	s.ClipboardCut = cut && len(s.ClipboardPaths) > 0
}

// ClearClipboard clears the sidebar file clipboard and cut highlight.
func (s *SidebarUIState) ClearClipboard() {
	if s == nil {
		return
	}
	s.ClipboardPaths = nil
	s.ClipboardCut = false
}

// ResetSelection clears transient selection and cursor state while preserving
// the in-app file clipboard so copied/cut items can be pasted across notebooks.
func (s *SidebarUIState) ResetSelection() {
	if s == nil {
		return
	}
	s.ClearSelection()
	s.SelectionAnchor = ""
	s.CursorPath = ""
	s.RevealCursor = false
	s.KeyboardNav = false
	s.HoverExpandDir = ""
	s.HoverExpandSince = time.Time{}
}

// ResetSelectionAndClipboard resets transient selection, cursor, and clipboard
// state.
func (s *SidebarUIState) ResetSelectionAndClipboard() {
	if s == nil {
		return
	}
	s.ResetSelection()
	s.ClearClipboard()
}

// SelectSingle collapses selection to one row and sets anchor/cursor to it.
func (s *SidebarUIState) SelectSingle(path string, isDir bool) {
	if s == nil || path == "" {
		return
	}
	clean := filepath.Clean(path)
	s.ClearSelection()
	s.SelectionAnchor = clean
	s.CursorPath = clean
	if isDir {
		s.FocusDir = clean
	} else {
		s.FocusDir = ""
	}
}

// SetSelectedPaths replaces explicit selection with paths (e.g. after paste or
// duplicate) so the user can immediately inspect or act on the new items.
func (s *SidebarUIState) SetSelectedPaths(paths []string) {
	if s == nil {
		return
	}
	norm := pruneDescendantPaths(paths)
	if len(norm) == 0 {
		s.ClearSelection()
		return
	}
	if s.SelectedPaths == nil {
		s.SelectedPaths = make(map[string]bool, len(norm))
	} else {
		clear(s.SelectedPaths)
	}
	for _, p := range norm {
		s.SelectedPaths[p] = true
	}
	s.SelectionAnchor = norm[0]
	s.CursorPath = norm[len(norm)-1]
	s.RevealCursor = true
}

// SyncSelectionWithRows prunes any selected paths that are no longer visible
// (deleted, filtered out, or hidden inside a newly collapsed folder) so hidden
// items can never be accidentally affected by batch actions.
func (s *SidebarUIState) SyncSelectionWithRows(rows []flatTreeRow) {
	if s == nil {
		return
	}
	if len(rows) == 0 {
		s.ClearSelection()
		s.SelectionAnchor = ""
		s.CursorPath = ""
		return
	}
	if len(s.SelectedPaths) > 0 {
		visible := s.selectionIndex(rows)
		for p := range s.SelectedPaths {
			if _, ok := visible[p]; !ok {
				delete(s.SelectedPaths, p)
			}
		}
	} else {
		s.treeRowIndex = nil
	}
	if s.CursorPath != "" && s.findFlatRowIndex(rows, s.CursorPath) < 0 {
		s.CursorPath = ""
	}
	if s.SelectionAnchor != "" && s.findFlatRowIndex(rows, s.SelectionAnchor) < 0 {
		s.SelectionAnchor = ""
	}
}

func (s *SidebarUIState) anchorPath(activeNote string) string {
	if s.SelectionAnchor != "" {
		return filepath.Clean(s.SelectionAnchor)
	}
	if s.CursorPath != "" {
		return filepath.Clean(s.CursorPath)
	}
	if s.FocusDir != "" {
		return filepath.Clean(s.FocusDir)
	}
	if activeNote != "" {
		return filepath.Clean(activeNote)
	}
	return ""
}

func (s *SidebarUIState) cursorRowIndex(rows []flatTreeRow, activeNote string) int {
	for _, cand := range []string{s.CursorPath, s.FocusDir, activeNote} {
		if cand == "" {
			continue
		}
		if idx := s.findFlatRowIndex(rows, cand); idx >= 0 {
			return idx
		}
	}
	return -1
}

// SelectRange selects every visible row between the anchor and targetPath.
// When additive is true (Cmd/Ctrl+Shift+Click), the range is unioned into the
// existing selection instead of replacing it.
func (s *SidebarUIState) SelectRange(rows []flatTreeRow, targetPath, activeNote string, additive bool) {
	if s == nil || len(rows) == 0 || targetPath == "" {
		return
	}
	cleanTarget := filepath.Clean(targetPath)
	targetIdx := s.findFlatRowIndex(rows, cleanTarget)
	if targetIdx < 0 {
		return
	}
	anchor := s.anchorPath(activeNote)
	anchorIdx := -1
	if anchor != "" {
		anchorIdx = s.findFlatRowIndex(rows, anchor)
	}
	if anchorIdx < 0 {
		anchorIdx = targetIdx
		anchor = cleanTarget
	}
	if s.SelectedPaths == nil {
		s.SelectedPaths = make(map[string]bool)
	}
	if !additive {
		clear(s.SelectedPaths)
	} else if len(s.SelectedPaths) == 0 {
		s.SelectedPaths[filepath.Clean(rows[anchorIdx].Entry.Path)] = true
	}
	lo, hi := anchorIdx, targetIdx
	if lo > hi {
		lo, hi = hi, lo
	}
	for i := lo; i <= hi; i++ {
		s.SelectedPaths[filepath.Clean(rows[i].Entry.Path)] = true
	}
	s.SelectionAnchor = filepath.Clean(rows[anchorIdx].Entry.Path)
	s.CursorPath = cleanTarget
	if rows[targetIdx].Entry.IsDir {
		s.FocusDir = cleanTarget
	} else {
		s.FocusDir = ""
	}
}

// ToggleSelect toggles targetPath in SelectedPaths (Cmd/Ctrl+Click), seeding
// the current single active/cursor item first so Cmd+Clicking a second row
// produces a 2-item selection matching Finder and VS Code.
func (s *SidebarUIState) ToggleSelect(rows []flatTreeRow, targetPath, activeNote string) {
	if s == nil || len(rows) == 0 || targetPath == "" {
		return
	}
	cleanTarget := filepath.Clean(targetPath)
	targetIdx := s.findFlatRowIndex(rows, cleanTarget)
	if targetIdx < 0 {
		return
	}
	if s.SelectedPaths == nil {
		s.SelectedPaths = make(map[string]bool)
	}
	if len(s.SelectedPaths) == 0 {
		if seed := s.anchorPath(activeNote); seed != "" && seed != cleanTarget && s.findFlatRowIndex(rows, seed) >= 0 {
			s.SelectedPaths[seed] = true
		}
	}
	if s.SelectedPaths[cleanTarget] {
		delete(s.SelectedPaths, cleanTarget)
	} else {
		s.SelectedPaths[cleanTarget] = true
	}
	s.SelectionAnchor = cleanTarget
	s.CursorPath = cleanTarget
	if rows[targetIdx].Entry.IsDir {
		s.FocusDir = cleanTarget
	} else {
		s.FocusDir = ""
	}
}

// SelectAllVisible selects every currently visible row in rows.
func (s *SidebarUIState) SelectAllVisible(rows []flatTreeRow) {
	if s == nil || len(rows) == 0 {
		return
	}
	if s.SelectedPaths == nil {
		s.SelectedPaths = make(map[string]bool, len(rows))
	} else {
		clear(s.SelectedPaths)
	}
	for i := range rows {
		s.SelectedPaths[filepath.Clean(rows[i].Entry.Path)] = true
	}
	if s.CursorPath == "" || s.findFlatRowIndex(rows, s.CursorPath) < 0 {
		s.CursorPath = filepath.Clean(rows[0].Entry.Path)
	}
	if s.SelectionAnchor == "" || s.findFlatRowIndex(rows, s.SelectionAnchor) < 0 {
		s.SelectionAnchor = s.CursorPath
	}
}

// VisibleSelectedPaths returns explicitly selected paths in visible tree order.
func (s *SidebarUIState) VisibleSelectedPaths(rows []flatTreeRow) []string {
	if s == nil || len(s.SelectedPaths) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.SelectedPaths))
	for i := range rows {
		cp := filepath.Clean(rows[i].Entry.Path)
		if s.SelectedPaths[cp] {
			out = append(out, cp)
		}
	}
	return out
}

// visibleSelectedFiles uses the same tree order as VisibleSelectedPaths.
// The flattened rows already carry the file type, including nested entries.
func (s *SidebarUIState) visibleSelectedFiles(rows []flatTreeRow) []string {
	var paths []string
	for _, r := range rows {
		if !r.Entry.IsDir && s.IsSelected(r.Entry.Path) {
			if paths == nil {
				paths = make([]string, 0, len(s.SelectedPaths))
			}
			paths = append(paths, r.Entry.Path)
		}
	}
	return paths
}

// SelectedRootPaths returns explicitly selected paths pruned to top-level roots
// in visible tree order (omitting descendants whose parent folder is selected).
func (s *SidebarUIState) SelectedRootPaths(rows []flatTreeRow) []string {
	return pruneDescendantPaths(s.VisibleSelectedPaths(rows))
}

// EffectiveTargets returns the active tree selection in visible order, falling
// back to cursor, focused folder, or active note when no explicit selection exists.
func (s *SidebarUIState) EffectiveTargets(rows []flatTreeRow, activeNote string) []string {
	if sel := s.VisibleSelectedPaths(rows); len(sel) > 0 {
		return sel
	}
	if idx := s.cursorRowIndex(rows, activeNote); idx >= 0 {
		return []string{filepath.Clean(rows[idx].Entry.Path)}
	}
	if s != nil && s.FocusDir != "" {
		return []string{filepath.Clean(s.FocusDir)}
	}
	if activeNote != "" {
		return []string{filepath.Clean(activeNote)}
	}
	return nil
}

// EffectiveRootTargets returns EffectiveTargets pruned to top-level roots.
func (s *SidebarUIState) EffectiveRootTargets(rows []flatTreeRow, activeNote string) []string {
	return pruneDescendantPaths(s.EffectiveTargets(rows, activeNote))
}

// StepCursor moves the tree cursor by delta visible rows (clamped to bounds),
// extending the range selection when extend is true.
func (s *SidebarUIState) StepCursor(rows []flatTreeRow, delta int, extend bool, activeNote string) bool {
	if s == nil || len(rows) == 0 || delta == 0 {
		return false
	}
	cur := s.cursorRowIndex(rows, activeNote)
	var next int
	if cur < 0 {
		if delta > 0 {
			next = 0
		} else {
			next = len(rows) - 1
		}
	} else {
		next = max(0, min(len(rows)-1, cur+delta))
	}
	return s.JumpCursor(rows, next, extend, activeNote)
}

// JumpCursor moves the tree cursor directly to row targetIdx, extending the
// contiguous selection from SelectionAnchor when extend is true.
func (s *SidebarUIState) JumpCursor(rows []flatTreeRow, targetIdx int, extend bool, activeNote string) bool {
	if s == nil || len(rows) == 0 {
		return false
	}
	targetIdx = max(0, min(len(rows)-1, targetIdx))
	if extend {
		if s.SelectionAnchor == "" {
			if cur := s.cursorRowIndex(rows, activeNote); cur >= 0 {
				s.SelectionAnchor = filepath.Clean(rows[cur].Entry.Path)
			}
		}
		s.SelectRange(rows, rows[targetIdx].Entry.Path, activeNote, false)
	} else {
		s.SelectSingle(rows[targetIdx].Entry.Path, rows[targetIdx].Entry.IsDir)
	}
	s.RevealCursor = true
	return true
}

// PasteTargetDir resolves the destination folder for a keyboard Paste in the
// tree: the focused folder itself, the focused file's parent folder, or the
// active notebook root.
func (s *SidebarUIState) PasteTargetDir(rows []flatTreeRow, activeNotebook, activeNote string) string {
	if idx := s.cursorRowIndex(rows, activeNote); idx >= 0 {
		e := rows[idx].Entry
		if e.IsDir {
			return filepath.Clean(e.Path)
		}
		return filepath.Dir(filepath.Clean(e.Path))
	}
	if s != nil && s.FocusDir != "" {
		return filepath.Clean(s.FocusDir)
	}
	if activeNote != "" && activeNotebook != "" && isSameOrDescendant(activeNote, activeNotebook) {
		return filepath.Dir(filepath.Clean(activeNote))
	}
	return filepath.Clean(activeNotebook)
}

// HasAnyExpandedDir reports whether any folder in the tree is currently expanded.
func (s *SidebarUIState) HasAnyExpandedDir() bool {
	if s == nil {
		return false
	}
	for _, exp := range s.ExpandedDirs {
		if exp {
			return true
		}
	}
	return false
}

// CollapseAllDirs collapses every expanded folder in the tree.
func (s *SidebarUIState) CollapseAllDirs() {
	if s == nil {
		return
	}
	clear(s.ExpandedDirs)
	s.RevealRoot = ""
	s.notifyUIStateChanged()
}

func findFileEntryByPath(entries []model.FileEntry, targetPath string) *model.FileEntry {
	clean := filepath.Clean(targetPath)
	var walk func(items []model.FileEntry) *model.FileEntry
	walk = func(items []model.FileEntry) *model.FileEntry {
		for i := range items {
			cp := filepath.Clean(items[i].Path)
			if cp == clean {
				return &items[i]
			}
			if items[i].IsDir && len(items[i].Children) > 0 && isStrictDescendant(clean, cp) {
				if found := walk(items[i].Children); found != nil {
					return found
				}
			}
		}
		return nil
	}
	return walk(entries)
}

func hasNestedSubdir(entries []model.FileEntry, dirPath string) bool {
	e := findFileEntryByPath(entries, dirPath)
	if e == nil || !e.IsDir {
		return false
	}
	for i := range e.Children {
		if e.Children[i].IsDir {
			return true
		}
	}
	return false
}

// SetSubtreeExpanded expands or collapses dirPath together with all of its
// descendant folders.
func (s *SidebarUIState) SetSubtreeExpanded(entries []model.FileEntry, dirPath string, expand bool) {
	if s == nil || dirPath == "" {
		return
	}
	e := findFileEntryByPath(entries, dirPath)
	if e == nil || !e.IsDir {
		s.ExpandedDirs[filepath.Clean(dirPath)] = expand
		s.notifyUIStateChanged()
		return
	}
	var walk func(node *model.FileEntry)
	walk = func(node *model.FileEntry) {
		if !node.IsDir {
			return
		}
		s.ExpandedDirs[node.Path] = expand
		for i := range node.Children {
			if node.Children[i].IsDir {
				walk(&node.Children[i])
			}
		}
	}
	walk(e)
	if expand {
		s.RevealRoot = e.Path
	}
	s.notifyUIStateChanged()
}

// ToggleDirRecursive expands the entire subtree when dirPath is collapsed, or
// collapses the entire subtree when dirPath is expanded.
func (s *SidebarUIState) ToggleDirRecursive(entries []model.FileEntry, dirPath string) {
	if s == nil || dirPath == "" {
		return
	}
	expand := !s.ExpandedDirs[dirPath]
	s.SetSubtreeExpanded(entries, dirPath, expand)
}

// RebasePaths updates selection, cursor, anchor, clipboard, and context paths
// after an item or folder moves from from to to.
func (s *SidebarUIState) RebasePaths(from, to string) {
	if s == nil {
		return
	}
	cleanFrom := filepath.Clean(from)
	cleanTo := filepath.Clean(to)
	if len(s.SelectedPaths) > 0 {
		s.SelectedPaths = rebasePathMap(s.SelectedPaths, cleanFrom, cleanTo)
	}
	s.SelectionAnchor, _ = rebasePath(s.SelectionAnchor, cleanFrom, cleanTo)
	s.CursorPath, _ = rebasePath(s.CursorPath, cleanFrom, cleanTo)
	if len(s.ClipboardPaths) > 0 {
		s.ClipboardPaths = rebasePathList(s.ClipboardPaths, cleanFrom, cleanTo)
	}
	if len(s.ContextPaths) > 0 {
		s.ContextPaths = rebasePathList(s.ContextPaths, cleanFrom, cleanTo)
	}
}

// RemovePaths prunes deleted paths from selection, cursor, anchor, clipboard,
// and context menu state.
func (s *SidebarUIState) RemovePaths(matches func(string) bool) {
	if s == nil || matches == nil {
		return
	}
	for p := range s.SelectedPaths {
		if matches(p) {
			delete(s.SelectedPaths, p)
		}
	}
	if s.SelectionAnchor != "" && matches(s.SelectionAnchor) {
		s.SelectionAnchor = ""
	}
	if s.CursorPath != "" && matches(s.CursorPath) {
		s.CursorPath = ""
	}
	if len(s.ClipboardPaths) > 0 {
		kept := s.ClipboardPaths[:0]
		for _, p := range s.ClipboardPaths {
			if !matches(p) {
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			s.ClearClipboard()
		} else {
			s.ClipboardPaths = kept
		}
	}
	if len(s.ContextPaths) > 0 {
		for _, p := range s.ContextPaths {
			if matches(p) {
				s.ClosePopups()
				break
			}
		}
	}
}

// collectNotebookFolders returns all folders inside entries in depth-first
// display order along with their nesting depth (0 = direct child of notebook).
type notebookFolderEntry struct {
	Path  string
	Name  string
	Depth int
}

func collectNotebookFolders(entries []model.FileEntry) []notebookFolderEntry {
	var out []notebookFolderEntry
	var walk func(items []model.FileEntry, depth int)
	walk = func(items []model.FileEntry, depth int) {
		for i := range items {
			if !items[i].IsDir {
				continue
			}
			out = append(out, notebookFolderEntry{
				Path:  filepath.Clean(items[i].Path),
				Name:  items[i].Name,
				Depth: depth,
			})
			if len(items[i].Children) > 0 {
				walk(items[i].Children, depth+1)
			}
		}
	}
	walk(entries, 0)
	return out
}

// canMovePathsToDir reports whether at least one path in srcPaths can validly
// move into dstDir (and no dragged dir is an ancestor of dstDir).
func canMovePathsToDir(srcPaths []string, dstDir string) bool {
	if len(srcPaths) == 0 || dstDir == "" {
		return false
	}
	cleanDst := filepath.Clean(dstDir)
	anyMovable := false
	for _, p := range srcPaths {
		cp := filepath.Clean(p)
		if cp == cleanDst || isStrictDescendant(cleanDst, cp) {
			return false
		}
		if filepath.Dir(cp) != cleanDst {
			anyMovable = true
		}
	}
	return anyMovable
}
