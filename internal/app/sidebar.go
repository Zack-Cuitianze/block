package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"block/internal/collab"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// SidebarUIState holds transient sidebar UI state (expanded directories, multi-selection,
// keyboard cursor, in-app file clipboard, inline rename, drag-and-drop reorder state,
// notebook switcher popup, and tree item context menu + Move submenu).
type SidebarUIState struct {
	ExpandedDirs map[string]bool
	FocusDir     string
	// RevealRoot is the folder most recently expanded by the user; its visible
	// descendants unfold top-down as one sequence.
	RevealRoot string
	// RevealNotePath scrolls the sidebar tree once so the auto-selected note is visible.
	RevealNotePath string

	treeFocusHandle ui.Handle

	// Multi-selection & keyboard navigation cursor (all paths normalized with filepath.Clean).
	SelectedPaths   map[string]bool
	SelectionAnchor string
	CursorPath      string
	RevealCursor    bool
	KeyboardNav     bool

	// In-app file clipboard for sidebar Copy / Cut / Paste without disturbing editor text clipboard.
	ClipboardPaths []string
	ClipboardCut   bool

	// Spring-loaded folder auto-expand while hovering a drag payload over a collapsed folder.
	HoverExpandDir   string
	HoverExpandSince time.Time

	RenamingPath    string
	RenamingDir     bool
	RenamingNewItem bool
	RenameBuffer    string
	RenameFocus     bool
	renameInput     ui.Handle

	DropTargetPath string
	DropAfter      bool
	DropIntoDir    bool
	TreeDragGate   blockui.DragGate
	FileDragOver   bool

	PendingMiddleOpenPath string
	NBDragTarget          string
	NBDragAfter           bool
	NBDragGate            blockui.DragGate
	ConfirmForgetNotebook string

	SwitcherOpen     bool
	SwitcherBounds   ui.Rect
	SortFilterOpen   bool
	SortFilterBounds ui.Rect

	PluginMenuExpanded bool
	MenuCursor         int
	MoveCursor         int
	ContextOpen        bool
	ContextPath        string
	ContextIsDir       bool
	ContextPaths       []string
	ContextX           float32
	ContextY           float32
	ContextRowBounds   ui.Rect
	ContextIconBounds  ui.Rect
	MoveSubmenuOpen    bool
	MoveRowBounds      ui.Rect
	// MoveHoverHold blocks hover from reopening the cascade after a keyboard
	// close until the pointer leaves the "Move to…" row.
	MoveHoverHold bool
	// Move picker: search text, folders opened inside it, and the folders
	// recently moved into (newest first).
	MoveQuery      string
	MoveExpanded   map[string]bool
	RecentMoveDirs []string
	moveSeeded     bool

	IconPickerOpen          bool
	IconPickerNotebook      string
	IconPickerPath          string
	IconPickerIsDir         bool
	IconPickerAnchor        string // "tree", "footer", "switcher", "titlebar"
	IconPickerIconBounds    ui.Rect
	IconPickerRowBounds     ui.Rect
	IconPickerTint          theme.IconTint
	IconPickerActiveCat     string
	IconPickerJumpCat       string
	IconPickerRevealCurrent bool
	IconPickerScroll        ui.ScrollState

	treeScroll       ui.ScrollState
	treeRows         []flatTreeRow
	treeRowsKey      sidebarRowCacheKey
	treeRowsValid    bool
	treeRowIndex     map[string]int
	pinRowPath       string
	pinRowIdx        int
	lastPrefetchPath string
	virtTreeActive   bool
	virtTreeInited   bool
	virtSwitchAt     time.Time

	nbAvail *notebookAvailability
}

func (s *SidebarUIState) notebookAvail() *notebookAvailability {
	if s.nbAvail == nil {
		s.nbAvail = &notebookAvailability{}
	}
	return s.nbAvail
}

// NewSidebarUIState initializes transient sidebar UI state.
func NewSidebarUIState() *SidebarUIState {
	return &SidebarUIState{
		ExpandedDirs:  make(map[string]bool),
		SelectedPaths: make(map[string]bool),
		MenuCursor:    -1,
		MoveCursor:    -1,
	}
}

// ToggleDir expands or collapses a folder, remembering an expansion as the
// reveal root so its rows cascade in tree order.
func (s *SidebarUIState) ToggleDir(path string) {
	expand := !s.ExpandedDirs[path]
	s.ExpandedDirs[path] = expand
	if expand {
		s.RevealRoot = path
	}
}

// OpenBlankContextMenu opens the tree context menu for blank space (no target entry):
// New Note, New Folder and Reveal for the active notebook.
func (s *SidebarUIState) OpenBlankContextMenu(x, y float32) {
	s.ClearDrag()
	s.SwitcherOpen = false
	s.SortFilterOpen = false
	s.MenuCursor, s.MoveCursor = -1, -1
	s.ContextOpen = true
	s.ContextPath = ""
	s.ContextIsDir = false
	s.ContextPaths = nil
	s.ContextX, s.ContextY = x, y
	s.MoveSubmenuOpen = false
	s.MoveHoverHold = false
}

type sidebarContextKey struct {
	open bool
	path string
	x, y float32
}

func sidebarContextSnapshot(s *SidebarUIState) sidebarContextKey {
	return sidebarContextKey{s.ContextOpen, s.ContextPath, s.ContextX, s.ContextY}
}

// CloseIconPicker closes only the floating custom icon picker, leaving any
// parent popup such as the notebook switcher intact.
func (s *SidebarUIState) CloseIconPicker() bool {
	if !s.IconPickerOpen {
		return false
	}
	s.IconPickerOpen = false
	s.IconPickerNotebook = ""
	s.IconPickerPath = ""
	s.IconPickerAnchor = ""
	s.IconPickerJumpCat = ""
	s.IconPickerRevealCurrent = false
	return true
}

// ClosePopups closes switcher, sort/filter, and tree context menus.
func (s *SidebarUIState) ClosePopups() bool {
	had := s.SwitcherOpen || s.SortFilterOpen || s.ContextOpen || s.IconPickerOpen
	s.SwitcherOpen = false
	s.SortFilterOpen = false
	s.ConfirmForgetNotebook = ""
	s.PluginMenuExpanded = false
	s.ContextOpen = false
	s.ContextPaths = nil
	s.MoveSubmenuOpen = false
	s.MoveHoverHold = false
	s.MenuCursor, s.MoveCursor = -1, -1
	s.CloseIconPicker()
	return had
}

// OpenIconPicker opens the floating custom file/folder icon picker anchored to
// the sidebar row and its leading icon button.
func (s *SidebarUIState) OpenIconPicker(path string, isDir bool, iconRect, rowRect ui.Rect, curTint theme.IconTint) {
	s.ClearDrag()
	s.ClosePopups()
	s.IconPickerOpen = true
	s.IconPickerNotebook = ""
	s.IconPickerPath = path
	s.IconPickerIsDir = isDir
	s.IconPickerAnchor = "tree"
	s.IconPickerIconBounds = iconRect
	s.IconPickerRowBounds = rowRect
	s.IconPickerTint = theme.NormalizeIconTint(string(curTint))
	s.IconPickerActiveCat = ""
	s.IconPickerJumpCat = ""
	s.IconPickerRevealCurrent = true
	s.IconPickerScroll.Y = 0
}

// OpenNotebookIconPicker opens the floating custom icon picker for notebookRoot itself.
// When anchor is "switcher", the notebook switcher menu stays open beside the picker.
func (s *SidebarUIState) OpenNotebookIconPicker(notebookRoot string, iconRect, rowRect ui.Rect, anchor string, curTint theme.IconTint) {
	if notebookRoot == "" {
		return
	}
	s.ClearDrag()
	if anchor == "switcher" {
		s.SortFilterOpen = false
		s.ConfirmForgetNotebook = ""
		s.ContextOpen = false
		s.MoveSubmenuOpen = false
		s.MoveHoverHold = false
		s.CloseIconPicker()
	} else {
		s.ClosePopups()
	}
	s.IconPickerOpen = true
	s.IconPickerNotebook = notebookRoot
	s.IconPickerPath = notebookRoot
	s.IconPickerIsDir = true
	s.IconPickerAnchor = anchor
	s.IconPickerIconBounds = iconRect
	s.IconPickerRowBounds = rowRect
	s.IconPickerTint = theme.NormalizeIconTint(string(curTint))
	s.IconPickerActiveCat = ""
	s.IconPickerJumpCat = ""
	s.IconPickerRevealCurrent = true
	s.IconPickerScroll.Y = 0
}

// HasActiveOverlay reports whether a sidebar popup or inline rename is active.
func (s *SidebarUIState) HasActiveOverlay() bool {
	return s != nil && (s.SwitcherOpen || s.SortFilterOpen || s.ContextOpen || s.IconPickerOpen || s.RenamingPath != "")
}

// StartRename enters inline rename mode for path.
func (s *SidebarUIState) StartRename(path string, isDir bool) {
	s.ClosePopups()
	s.RenamingPath = path
	s.RenamingDir = isDir
	s.RenamingNewItem = false
	s.RenameBuffer = noteDisplayTitle(path, isDir)
	s.RenameFocus = true
}

// CancelRename exits inline rename mode without modifying disk.
func (s *SidebarUIState) CancelRename() {
	s.RenamingPath = ""
	s.RenamingNewItem = false
	s.RenameBuffer = ""
	s.RenameFocus = false
	s.renameInput.CancelFocus()
}

// ClearDrag resets drag-and-drop tracking.
func (s *SidebarUIState) ClearDrag() {
	s.DropTargetPath = ""
	s.DropAfter = false
	s.DropIntoDir = false
	s.HoverExpandDir = ""
	s.HoverExpandSince = time.Time{}
}

type treeDragItem struct {
	Path      string
	IsDir     bool
	Paths     []string
	FilePaths []string
}

func (d treeDragItem) allPaths() []string {
	if len(d.Paths) > 0 {
		return d.Paths
	}
	if d.Path == "" {
		return nil
	}
	return []string{d.Path}
}

func (d treeDragItem) sameKindSiblingsParent(p *SidebarProps) (parentDir string, isDir bool, ok bool) {
	paths := d.allPaths()
	if len(paths) == 0 {
		return "", false, false
	}
	if len(paths) == 1 {
		return filepath.Dir(filepath.Clean(paths[0])), d.IsDir, true
	}
	firstParent := filepath.Dir(filepath.Clean(paths[0]))
	var kindSet bool
	var wantDir bool
	for _, path := range paths {
		cp := filepath.Clean(path)
		if filepath.Dir(cp) != firstParent {
			return "", false, false
		}
		var e *model.FileEntry
		if i, ok := p.State.treeRowIndex[cp]; ok {
			e = p.State.treeRows[i].Entry
		} else {
			// A folder may have collapsed during the drag.
			e = findFileEntryByPath(p.Entries, cp)
		}
		if e == nil {
			return "", false, false
		}
		if !kindSet {
			wantDir = e.IsDir
			kindSet = true
		} else if e.IsDir != wantDir {
			return "", false, false
		}
	}
	return firstParent, wantDir, kindSet
}

type nbDragItem struct {
	Path  string
	Index int
}

func isSameOrDescendant(path, ancestor string) bool {
	cp := filepath.Clean(path)
	ca := filepath.Clean(ancestor)
	return cp == ca || strings.HasPrefix(cp, ca+string(filepath.Separator))
}

// SidebarProps supplies current workspace state and callbacks to RenderSidebar.
type SidebarProps struct {
	// DeferPopups, when set, queues the menu overlays so they are built after
	// the editor and stack above its floating toolbars.
	DeferPopups      func(fn func())
	State            *SidebarUIState
	Width            *float32
	MaxWidth         float32
	OnWidthChanged   func(w float32)
	FloatingCard     bool
	Glass            bool
	RenderGlassTop   func()
	RenderGlassBrand func()
	BrandDeco        model.BrandDeco
	PauseDecoration  bool

	ActiveNotebook         string
	Notebooks              []string
	Entries                []model.FileEntry
	ActiveNote             string
	PlanBadge              func(path string) planSidebarBadge
	PlanDirHasPending      func(dir string) bool
	CollabState            func(path string) collabBadgeState
	CollabDirState         func(dir string) collabBadgeState
	CollabDirCount         func(dir string) int
	CollabPeers            func(path string) []collab.PeerCursor
	CollabFolderActive     func(dir string) bool
	CollabFolderCanCopy    func(dir string) bool
	CollabCanCopyLink      func(path string) bool
	CollabIsGuest          func(path string) bool
	OnStartCollab          func(path string)
	OnCopyCollabLink       func(path string)
	OnStopCollab           func(path string)
	OnStartCollabFolder    func(dir string)
	OnCopyCollabFolderLink func(dir string)
	OnStopCollabFolder     func(dir string)

	SettingsOpen bool
	SearchOpen   bool

	SortMode        model.TreeSortMode
	HideNonMarkdown bool
	HideAssets      bool
	ShowHiddenFiles bool

	ShortcutSearch    string
	ShortcutNewFolder string
	ShortcutNewNote   string

	OnOpenSearch            func()
	OnSetSortMode           func(mode model.TreeSortMode)
	OnToggleShowNonMD       func()
	OnToggleShowHiddenFiles func()
	OnToggleShowAssets      func()
	OnNewFolder             func()
	OnNewFolderIn           func(dir string)
	OnNewNote               func()
	OnNewNoteIn             func(dir string)
	OnOpenNote              func(path string, inNewTab bool)
	OnPrefetchNote          func(path string)
	OnOpenNotesInNewTabs    func(paths []string)
	OnRenameItem            func(oldPath, newName string) error
	OnMoveItem              func(srcPath, dstDir string)
	OnMoveItems             func(srcPaths []string, dstDir string)
	OnCopyItems             func(srcPaths []string, dstDir string)
	OnDuplicateItems        func(srcPaths []string)
	OnReorderSibling        func(parentDir, srcPath, targetPath string, after bool)
	OnReorderSiblings       func(parentDir string, srcPaths []string, targetPath string, after bool)
	OnReorderNotebooks      func(fromIdx, toIdx int)
	OnTrashItem             func(path string)
	OnTrashItems            func(paths []string)
	OnUndoTrash             func() bool
	OnRevealItem            func(path string)
	OnNotify                func(msg string)
	OnSwitchNotebook        func(root string)
	OnForgetNotebook        func(root string)
	OnChooseNotebook        func()
	OnDropFiles             func(paths []string)
	RequestRedraw           func()
	OnOpenSettings          func()
	FileBadges              map[string][]plugins.ResolvedFileBadge
	FileIcons               map[string]plugins.ResolvedFileIcon
	NotebookIcons           map[string]plugins.ResolvedFileIcon
	FileIconPack            *plugins.ResolvedFileIconPack
	OnSetFileIcon           func(pluginID, notebookRoot, relPath, iconID, tint string)
	PluginContextMenu       []plugins.ResolvedMenuItem
	OnPluginContextMenu     func(item plugins.ResolvedMenuItem, targetPath string, isDir bool)
	RenderPluginSections    func(c *ui.Context)
	// StartupReveal fades sidebar inner content into the already-visible shell.
	StartupReveal bool
	RevealOpacity float32
}

type flatTreeRow struct {
	Entry       *model.FileEntry
	Depth       int
	ChildIdx    int
	Expanded    bool
	RevealOrder int
}

func countVisibleDescendants(entries []model.FileEntry, expanded map[string]bool) int {
	n := 0
	for i := range entries {
		e := &entries[i]
		n++
		if e.IsDir && expanded[e.Path] && len(e.Children) > 0 {
			n += countVisibleDescendants(e.Children, expanded)
		}
	}
	return n
}

func sidebarMoveItems(p SidebarProps, srcPaths []string, dstDir string) {
	paths := pruneDescendantPaths(srcPaths)
	if len(paths) == 0 || dstDir == "" {
		return
	}
	if p.OnMoveItems != nil {
		p.OnMoveItems(paths, dstDir)
		return
	}
	if p.OnMoveItem != nil {
		for _, src := range paths {
			p.OnMoveItem(src, dstDir)
		}
	}
}

func sidebarTrashItems(p SidebarProps, paths []string) {
	roots := pruneDescendantPaths(paths)
	if len(roots) == 0 {
		return
	}
	if p.OnTrashItems != nil {
		p.OnTrashItems(roots)
		return
	}
	if p.OnTrashItem != nil {
		for _, path := range roots {
			p.OnTrashItem(path)
		}
	}
}

func sidebarCopyItems(p SidebarProps, srcPaths []string, dstDir string) {
	paths := pruneDescendantPaths(srcPaths)
	if len(paths) == 0 || dstDir == "" || p.OnCopyItems == nil {
		return
	}
	p.OnCopyItems(paths, dstDir)
}

func sidebarDuplicateItems(p SidebarProps, srcPaths []string) {
	paths := pruneDescendantPaths(srcPaths)
	if len(paths) == 0 || p.OnDuplicateItems == nil {
		return
	}
	p.OnDuplicateItems(paths)
}

func sidebarReorderSiblings(p SidebarProps, parentDir string, srcPaths []string, targetPath string, after bool) {
	if len(srcPaths) == 0 || parentDir == "" || targetPath == "" {
		return
	}
	if p.OnReorderSiblings != nil {
		p.OnReorderSiblings(parentDir, srcPaths, targetPath, after)
		return
	}
	if p.OnReorderSibling != nil && len(srcPaths) == 1 {
		p.OnReorderSibling(parentDir, srcPaths[0], targetPath, after)
	}
}

func sidebarOpenNotesInNewTabs(p SidebarProps, paths []string) {
	if len(paths) == 0 {
		return
	}
	if p.OnOpenNotesInNewTabs != nil {
		p.OnOpenNotesInNewTabs(paths)
		return
	}
	if p.OnOpenNote != nil {
		for _, path := range paths {
			p.OnOpenNote(path, true)
		}
	}
}

func renderTreeEntries(c *ui.Context, p SidebarProps, allRows []flatTreeRow, entries []model.FileEntry, depth int, rowGap float32, treeFocus ui.Element, suppressHover, suppressArrival bool, anyDragOver *bool, rowClicked *bool) {
	for idx := range entries {
		e := &entries[idx]
		exp := e.IsDir && p.State.ExpandedDirs[e.Path]
		row := flatTreeRow{
			Entry:    e,
			Depth:    depth,
			ChildIdx: idx,
			Expanded: exp,
		}
		rowEl, dragOver := renderTreeRow(c, p, allRows, row, treeFocus, suppressHover, suppressArrival, rowClicked)
		if dragOver {
			*anyDragOver = true
		}
		if !e.IsDir || len(e.Children) == 0 {
			continue
		}

		progress, settled := blockui.TreeDrawerProgress(rowEl, "drawerOpen", exp)
		if !exp && (settled || progress <= 0.001) {
			continue
		}
		animating := !(exp && settled && progress >= 0.999)
		var drawerH, drawerTopMargin, slideY float32
		if animating {
			visCount := countVisibleDescendants(e.Children, p.State.ExpandedDirs)
			if visCount <= 0 {
				continue
			}
			totalH := float32(visCount) * theme.TreeRowPitch * progress
			drawerH = max(totalH-rowGap, 0)
			if totalH < rowGap {
				drawerTopMargin = totalH - rowGap
			}
			slideY = (1 - progress) * -6
		}

		c.Key("tree-drawer:" + e.Path)
		drawer := ui.Box(c).FillWidth()
		if animating {
			drawer.Height(drawerH).Clip().Opacity(1)
			if drawerTopMargin < 0 {
				drawer.Margin(drawerTopMargin, 0, 0, 0)
			}
		} else if suppressArrival {
			drawer.Opacity(1)
		}
		drawer.Children(func() {
			inner := ui.Column(c).FillWidth().Gap(rowGap)
			if animating {
				inner.Translate(0, slideY)
			}
			inner.Children(func() {
				renderTreeEntries(c, p, allRows, e.Children, depth+1, rowGap, treeFocus, suppressHover || !exp, suppressArrival, anyDragOver, rowClicked)
			})
		})
	}
}

func flattenEntries(entries []model.FileEntry, depth int, expanded map[string]bool, out *[]flatTreeRow) {
	for idx := range entries {
		e := &entries[idx]
		exp := e.IsDir && expanded[e.Path]
		*out = append(*out, flatTreeRow{
			Entry:       e,
			Depth:       depth,
			ChildIdx:    idx,
			Expanded:    exp,
			RevealOrder: idx,
		})
		if exp && len(e.Children) > 0 {
			flattenEntries(e.Children, depth+1, expanded, out)
		}
	}
}

// assignRevealOrder numbers the rows under root by their flat position so an
// expansion unfolds top-down as one sequence, nested open folders included.
// Rows elsewhere fall back to their index among siblings.
func assignRevealOrder(rows []flatTreeRow, root string) {
	rootIdx, rootDepth := -1, 0
	for i := range rows {
		r := &rows[i]
		r.RevealOrder = r.ChildIdx
		if root != "" && rootIdx < 0 && r.Entry.Path == root {
			rootIdx, rootDepth = i, r.Depth
			continue
		}
		if rootIdx >= 0 {
			if r.Depth <= rootDepth {
				rootIdx = -2 // left the subtree; stop matching
				continue
			}
			r.RevealOrder = i - rootIdx - 1
		}
	}
}

func findSameKindSiblings(entries []model.FileEntry, targetPath string) []model.FileEntry {
	cleanTarget := filepath.Clean(targetPath)
	parent := filepath.Dir(cleanTarget)
	var search func(items []model.FileEntry, curDir string) []model.FileEntry
	search = func(items []model.FileEntry, curDir string) []model.FileEntry {
		if curDir == parent {
			var targetIsDir bool
			found := false
			for i := range items {
				if items[i].Path == cleanTarget || filepath.Clean(items[i].Path) == cleanTarget {
					targetIsDir = items[i].IsDir
					found = true
					break
				}
			}
			if !found {
				return nil
			}
			var sibs []model.FileEntry
			for i := range items {
				if items[i].IsDir == targetIsDir {
					sibs = append(sibs, items[i])
				}
			}
			return sibs
		}
		for i := range items {
			it := &items[i]
			if !it.IsDir {
				continue
			}
			if !isSameOrDescendant(parent, it.Path) {
				continue
			}
			if got := search(it.Children, filepath.Clean(it.Path)); got != nil {
				return got
			}
		}
		return nil
	}
	return search(entries, filepath.Clean(parentRootOfEntries(entries, parent)))
}

func parentRootOfEntries(entries []model.FileEntry, fallback string) string {
	if len(entries) == 0 {
		return fallback
	}
	return filepath.Dir(filepath.Clean(entries[0].Path))
}

// splitSidebarFileLabel splits an unrecognized non-.md file name into its clean
// stem and a short uppercase extension badge (up to 6 chars) for the sidebar row.
// Canonical ".md" notes, folders, extensionless files, and very long suffixes
// stay badge-free.
func splitSidebarFileLabel(entry model.FileEntry) (title, extBadge string) {
	if entry.IsDir {
		return entry.Name, ""
	}
	raw := entry.RawName
	if raw == "" {
		raw = filepath.Base(entry.Path)
	}
	if files.HasHiddenExtension(raw) {
		return entry.Name, ""
	}
	ext := filepath.Ext(raw)
	tag := strings.TrimPrefix(ext, ".")
	stem := strings.TrimSuffix(raw, ext)
	if stem == "" || tag == "" || len(tag) > 6 {
		return entry.Name, ""
	}
	return stem, strings.ToUpper(tag)
}

// RenderSidebar renders the Ocean Paper notebook sidebar (scrollable file tree with
// inline rename, sibling reorder and a blank-area New Note / New Folder context menu,
// footer notebook switcher + settings,
// right-edge resize handle, and anchored switcher/context/cascading-move popups).
func RenderSidebar(c *ui.Context, p SidebarProps) {
	if !p.State.ContextOpen || !p.State.MoveSubmenuOpen {
		p.State.moveSeeded = false
	}
	pal := theme.Ocean()
	chrome := pal.ShellChrome()
	glassActive := theme.WindowGlassActive(c, p.Glass)
	w := SidebarDefaultW
	if p.Width != nil && *p.Width > 0 {
		w = ClampSidebarWidth(*p.Width)
	}

	glassShell := theme.GlassShellEnabled()
	c.Key("sidebar")
	root := ui.Row(c).Width(w).FillHeight().Shrink(0)
	if p.FloatingCard && !glassShell {
		root.Background(pal.Sidebar)
	}
	blockui.Probe(root, "sidebar")
	root.Children(func() {
		col := ui.Column(c.Key("sidebar-body")).Grow(1).MinWidth(0).FillHeight()
		if glassShell && !p.FloatingCard {
			blockui.GlassSlabSurface(col, glassActive)
		}
		allowFileDrop := p.OnDropFiles != nil
		fileDragOver := allowFileDrop && col.FileDragOver()
		p.State.FileDragOver = fileDragOver
		renderContents := func() {
			if glassShell && !p.FloatingCard {
				if p.RenderGlassBrand != nil {
					p.RenderGlassBrand()
				}
				if p.RenderGlassTop != nil {
					p.RenderGlassTop()
				}
			}
			// 0. Top action bar: Search field + Sort/Filter + New Folder + New Page.
			renderSidebarHeaderBar(c, p)

			// 1. Top drop strip: dropping here moves an entry before the first root sibling
			// (or moves nested item(s) back to the notebook root).
			rows := p.State.syncFlatRows(p.Entries)
			p.State.SyncSelectionWithRows(rows)

			c.Key("tree-top-drop")
			topDrop := ui.Box(c).FillWidth().Height(4).Shrink(0)
			canDropFirst := func(item treeDragItem) bool {
				if p.State.RenamingPath != "" || len(rows) == 0 || p.ActiveNotebook == "" {
					return false
				}
				cleanNB := filepath.Clean(p.ActiveNotebook)
				first := rows[0].Entry
				parentDir, isDir, ok := item.sameKindSiblingsParent(&p)
				if !ok || parentDir != cleanNB || isDir != first.IsDir {
					return false
				}
				cleanFirst := filepath.Clean(first.Path)
				for _, sp := range item.allPaths() {
					if filepath.Clean(sp) == cleanFirst {
						return false
					}
				}
				return true
			}
			canDropToRoot := func(item treeDragItem) bool {
				if p.State.RenamingPath != "" || p.ActiveNotebook == "" {
					return false
				}
				return canMovePathsToDir(item.allPaths(), p.ActiveNotebook)
			}
			if dragged, over := ui.DragOver[treeDragItem](topDrop); over && (canDropFirst(dragged) || canDropToRoot(dragged)) {
				topDrop.BorderWidth(0, 0, 2, 0).BorderColor(pal.Accent)
			}
			if dropped, ok := ui.Drop[treeDragItem](topDrop); ok {
				p.State.ClearDrag()
				if canDropFirst(dropped) {
					sidebarReorderSiblings(p, p.ActiveNotebook, dropped.allPaths(), rows[0].Entry.Path, false)
				} else if canDropToRoot(dropped) {
					sidebarMoveItems(p, dropped.allPaths(), p.ActiveNotebook)
				}
			}

			// 2. Scrollable file tree.
			treeContainer := ui.Box(c).Grow(1).MinHeight(120).FillWidth()
			if glassShell {
				treeContainer.MinHeight(0)
			}
			treeContainer.Children(func() {
				c.Key("file-tree-focus")
				treeFocus := ui.Column(c).Fill().Focusable().FocusRing(false).Bind(&p.State.treeFocusHandle)
				if !treeFocus.FocusWithin() && p.State.KeyboardNav {
					p.State.KeyboardNav = false
				}
				rowMenuBefore := sidebarContextSnapshot(p.State)
				rowClicked := false
				var scrollH float32
				treeFocus.Children(func() {
					c.Key("file-tree-root")
					treePadX := theme.TreeOuterPadX
					if glassShell {
						treePadX = theme.GlassShellPad
					}
					treeScroll := blockui.Scroll(c, &p.State.treeScroll).Fill().Padding(0, treePadX, theme.Space8, treePadX)
					blockui.Probe(treeScroll, "file-tree-root")
					scrollBounds := treeScroll.Bounds()
					scrollH = scrollBounds.H
					blockui.ScrollEdgeFade(treeScroll, &p.State.treeScroll, scrollBounds.H)
					treeScroll.Children(func() {
						if p.ActiveNotebook == "" {
							choices := ui.Column(c).FillWidth().Padding(theme.Space8, 0, 0, 0)
							choices.Children(func() {
								if blockui.GhostRow(c, "sidebar-choose-folder", theme.Tr("选择文件夹…", "Choose Folder…"), icons.FolderOpen).Clicked() && p.OnChooseNotebook != nil {
									p.OnChooseNotebook()
								}
							})
							return
						}
						if len(rows) == 0 {
							choices := ui.Column(c).FillWidth().Padding(theme.Space8, 0, 0, 0)
							choices.Children(func() {
								if blockui.GhostRow(c, "sidebar-empty-new-note", theme.Tr("新建笔记", "New Note"), icons.NotePlus).Clicked() && p.OnNewNote != nil {
									p.OnNewNote()
								}
							})
							return
						}

						anyDragOver := false
						suppressHover := blockui.IsScrollingForHover(c, treeScroll)
						p.PauseDecoration = p.PauseDecoration || suppressHover
						rowGap := theme.TreeRowPitch - theme.HeightControl
						canVirtTree, suppressTreeArrival := p.State.syncVirtTree(c.Now(), len(rows), blockui.IsProbeEnabled())
						firstIdx, lastIdx := 0, len(rows)
						if canVirtTree {
							vpH := scrollBounds.H
							if vpH <= 0 {
								vpH = 900
							}
							scrollY := max(p.State.treeScroll.Y, 0)
							firstIdx = max(int((scrollY-320)/theme.TreeRowPitch), 0)
							lastIdx = min(int((scrollY+vpH+320)/theme.TreeRowPitch)+1, len(rows))
							if firstIdx >= lastIdx {
								firstIdx = max(lastIdx-1, 0)
							}
						}
						filesCol := ui.Column(c).FillWidth().Gap(rowGap)
						if glassShell {
							filesCol.Padding(theme.Space4, 0)
						}
						filesCol.Children(func() {
							if canVirtTree {
								renderVirtualizedTreeRows(c, p, rows, firstIdx, lastIdx, rowGap, treeFocus, suppressHover, &anyDragOver, &rowClicked)
							} else {
								renderTreeEntries(c, p, rows, p.Entries, 0, rowGap, treeFocus, suppressHover, suppressTreeArrival, &anyDragOver, &rowClicked)
							}
						})

						// Blank area below rows: drag nested item(s) here to move back to notebook root;
						// plain left-click clears multi-selection while keeping tree focus.
						contentH := float32(len(rows))*theme.TreeRowPitch + theme.Space16
						rootDropMinH := max(scrollBounds.H-contentH, theme.Space24)
						c.Key("tree-root-drop")
						rootDrop := ui.Box(c).FillWidth().MinHeight(rootDropMinH).
							Radius(theme.RadiusSM).Center()
						if dragged, over := ui.DragOver[treeDragItem](rootDrop); over && canDropToRoot(dragged) {
							anyDragOver = true
							p.State.DropTargetPath = p.ActiveNotebook
							p.State.DropIntoDir = true
							p.State.DropAfter = false
							rootDrop.Background(pal.SelectionBG.Alpha(0.28)).Border(1, pal.Accent.Alpha(0.55)).Padding(theme.Space8)
							rootDrop.Children(func() {
								ui.Text(c, theme.Tr("移至根目录", "Move to Root")).
									FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
									FontWeight(theme.WeightControl).TextColor(pal.SelectionFG).SingleLine()
							})
						}
						if dropped, ok := ui.Drop[treeDragItem](rootDrop); ok && canDropToRoot(dropped) {
							p.State.ClearDrag()
							treeFocus.Focus()
							sidebarMoveItems(p, dropped.allPaths(), p.ActiveNotebook)
						}
						if rootDrop.Clicked() && !rowClicked && (rootDrop.ClickModifiers()&(ui.Shift|ui.Cmd)) == 0 {
							treeFocus.Focus()
							p.State.KeyboardNav = false
							p.State.ClearSelection()
							p.State.ClosePopups()
						}

						if !anyDragOver && p.State.DropTargetPath != "" {
							p.State.ClearDrag()
						}
						if p.State.RevealNotePath != "" && p.State.findFlatRowIndex(rows, p.State.RevealNotePath) < 0 {
							p.State.RevealNotePath = ""
						}
						if p.State.RevealCursor && p.State.findFlatRowIndex(rows, p.State.CursorPath) < 0 {
							p.State.RevealCursor = false
						}
						p.State.PendingMiddleOpenPath = ""
					})
				})

				if p.State.RenamingPath == "" && !p.State.HasActiveOverlay() {
					handleTreeKeyAction(c, p, rows, treeFocus, scrollH)
				}

				// Right-click on blank tree space (rows consume their own right-clicks).
				if treeFocus.RightClicked() && p.ActiveNotebook != "" && sidebarContextSnapshot(p.State) == rowMenuBefore {
					treeFocus.Focus()
					p.State.KeyboardNav = false
					b := treeFocus.Bounds()
					cx, cy := b.X+24, b.Y+24
					if px, py, ok := treeFocus.PointerPosition(); ok {
						cx, cy = b.X+px, b.Y+py
					}
					p.State.OpenBlankContextMenu(cx, cy)
				}
			})

			// 2.2. Compact contextual multi-selection action bar (only visible when 2+ items are selected).
			if p.State.HasMultiSelection() {
				renderSidebarSelectionBar(c, p, rows, pal, glassShell)
			}

			// 2.5. Plugin sidebar sections (contributes.sidebar_sections).
			if p.RenderPluginSections != nil {
				p.RenderPluginSections(c)
			}

			// 3. Footer: Notebook Switcher + Settings Button.
			footerH := float32(48)
			footerPadL, footerPadR, footerGap := float32(12), float32(8), float32(4)
			if glassShell {
				footerH = theme.GlassFooterCtrlH + theme.Space8
				footerPadL, footerPadR, footerGap = theme.GlassShellPad, theme.Space6, theme.Space2
			}
			showArt := blockui.SidebarScene(c, pal.SidebarArt(), p.BrandDeco, footerH, len(rows), p.PauseDecoration)
			footer := ui.Row(c.Key("sidebar-footer")).FillWidth().Height(footerH).Shrink(0).Padding(0, footerPadR, theme.Space8, footerPadL).Gap(footerGap).AlignItems(ui.Center)
			if p.FloatingCard && !glassShell && !showArt {
				footer.Background(pal.Sidebar)
				if !glassActive {
					footer.BorderWidth(1, 0, 0, 0).BorderColor(pal.Hairline)
				}
			}
			footer.Children(func() {
				nbTitle := theme.Tr("选择笔记本", "Select Notebook")
				if p.ActiveNotebook != "" {
					nbTitle = noteDisplayTitle(p.ActiveNotebook, true)
				}
				nbIcon, hasNBIcon := sidebarNotebookIcon(p, p.ActiveNotebook)
				nbPickerEnabled := p.ActiveNotebook != "" && p.FileIconPack != nil && p.FileIconPack.Picker && p.OnSetFileIcon != nil
				nbPickerTarget := nbPickerEnabled && p.State.IconPickerOpen && p.State.IconPickerAnchor == "footer" &&
					filepath.Clean(p.State.IconPickerPath) == filepath.Clean(p.ActiveNotebook)

				// Open state is highlight only: no border, so opening never shifts the content.
				swPadL, swGap := theme.Space6, theme.Space6
				swH := float32(32)
				swRad := theme.RadiusSM
				swPadR := float32(8)
				if glassShell {
					swH = theme.GlassFooterCtrlH
					swRad = theme.RadiusPill
					swPadR = theme.Space8
					swGap = theme.Space2
				}
				c.Key("notebook-switcher")
				sw := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(swH).Padding(0, swPadR, 0, swPadL).Gap(swGap).
					AlignItems(ui.Center).Radius(swRad).Cursor(ui.CursorPointer).
					Label(nbTitle)
				swHovered := sw.Hovered()
				swPressed := sw.Pressed()
				if glassShell {
					blockui.GlassBareControlSurface(sw, swHovered, swPressed, p.State.SwitcherOpen, false)
				} else {
					swBG := ui.Transparent
					if p.State.SwitcherOpen {
						swBG = pal.Selected
					} else if swPressed || swHovered {
						swBG = chrome.Hover
					}
					blockui.AnimateSurfaceColors(sw, swBG, ui.Transparent, false)
				}
				blockui.TactileCard(sw, swHovered, swPressed, p.State.SwitcherOpen, false)
				var nbIconClicked bool
				var nbIconRect ui.Rect
				drawFooterNBIcon := func(lineHot, accentHot bool) {
					if hasNBIcon {
						lineCol := pal.Text
						if !lineHot {
							lineCol = pal.TextSecondary
						}
						ic := pal.TintedDuoIconColors(theme.NormalizeIconTint(nbIcon.Tint), lineCol, false)
						drawAssignedFileIcon(c, nbIcon, theme.IconRow, ic, swHovered || swPressed || p.State.SwitcherOpen || accentHot)
						return
					}
					blockui.MonogramBadge(c, nbTitle)
				}
				sw.Children(func() {
					if p.ActiveNotebook != "" {
						if nbPickerEnabled {
							iconBtnRad := theme.RadiusSM
							if glassShell {
								iconBtnRad = theme.RadiusPill
							}
							iconBtn := ui.ButtonBase(c.Key("notebook-switcher-icon")).
								Size(theme.IconButtonBox, theme.IconButtonBox).Shrink(0).Center().
								Radius(iconBtnRad).Cursor(ui.CursorPointer).FocusRing(false).
								Label(theme.Tr("更换图标", "Change Icon"))
							iHov := iconBtn.Hovered()
							iPrs := iconBtn.Pressed()
							tileBG := ui.Transparent
							tileBD := ui.Transparent
							switch {
							case nbPickerTarget:
								tileBG, tileBD = pal.IconTileActive()
							case iHov || iPrs:
								tileBG = pal.SidebarIconTileHover()
							}
							blockui.AnimateSurfaceColors(iconBtn, tileBG, tileBD, false)
							blockui.TactileButton(iconBtn, iHov || nbPickerTarget, iPrs, false)
							if !nbPickerTarget {
								blockui.RichTooltip(c, iconBtn, blockui.TooltipSpec{
									Placement: blockui.TooltipAbove,
									Rows:      []blockui.TooltipRow{{Trigger: theme.Tr("更换图标", "Change Icon")}},
								})
							}
							iconBtn.Children(func() {
								drawFooterNBIcon(true, iHov || iPrs || nbPickerTarget)
							})
							blockui.Probe(iconBtn, "notebook-switcher-icon")
							nbIconRect = iconBtn.Bounds()
							nbIconClicked = iconBtn.Clicked()
						} else {
							passiveFileIcon(c.Key("notebook-switcher-icon"), func() { drawFooterNBIcon(true, false) })
						}
					} else {
						ic := pal.DuoIconColors(pal.Text)
						icons.DrawAnimated(c.Key("notebook-switcher-icon"), icons.FolderOpen, theme.IconRow, ic, swHovered || swPressed || p.State.SwitcherOpen)
					}
					blockui.FadeText(c.Key("notebook-switcher-label"), nbTitle).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightRegular).TextColor(pal.Text).Grow(1).MinWidth(0)
					if p.ActiveNotebook != "" && p.State.notebookAvail().Missing(p.ActiveNotebook) {
						status := ui.Box(c.Key("notebook-switcher-missing")).Size(6, 6).Shrink(0).Radius(theme.RadiusPill).Background(pal.Warning)
						tip := theme.Tr("当前文件夹已不可用", "Current folder is unavailable")
						if glassShell {
							blockui.Tooltip(c, status, tip)
						} else {
							status.Tooltip(tip)
						}
					}
					chevTarget := float32(0)
					if p.State.SwitcherOpen {
						chevTarget = 180
					}
					chevDeg := sw.AnimateTo("nbChev", chevTarget, blockui.SpringTactile)
					chevWrap := ui.Box(c.Key("notebook-switcher-chev")).Size(theme.IconInline, theme.IconInline).Shrink(0).Center()
					if chevDeg != 0 {
						chevWrap.Rotate(chevDeg)
					}
					chevWrap.Children(func() {
						icons.DrawAnimated(c, icons.ChevronUp, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), swHovered || swPressed || p.State.SwitcherOpen)
					})
				})
				blockui.Probe(sw, "notebook-switcher")
				if b := sw.Bounds(); b.W > 0 {
					p.State.SwitcherBounds = b
					if nbPickerTarget {
						p.State.IconPickerRowBounds = b
					}
				}
				if nbPickerTarget && nbIconRect.W > 0 {
					p.State.IconPickerIconBounds = nbIconRect
				}
				if nbIconClicked && nbPickerEnabled {
					if nbPickerTarget {
						p.State.ClosePopups()
					} else {
						curTint := theme.IconTintNone
						if hasNBIcon {
							curTint = theme.NormalizeIconTint(nbIcon.Tint)
						}
						p.State.OpenNotebookIconPicker(p.ActiveNotebook, nbIconRect, sw.Bounds(), "footer", curTint)
					}
				} else if sw.Clicked() {
					next := !p.State.SwitcherOpen
					p.State.ClosePopups()
					p.State.SwitcherOpen = next
					if next {
						p.State.notebookAvail().Check(p.Notebooks, p.RequestRedraw)
					}
				}

				if glassShell {
					c.Key("sidebar-sort-filter")
					sortBtn := ui.ButtonBase(c).Size(theme.GlassCapsuleBtnSize, theme.GlassCapsuleBtnSize).Shrink(0).
						Center().Cursor(ui.CursorPointer).Label(theme.Tr("排序与筛选", "Sort & Filter"))
					sortHov, sortPrs := sortBtn.Hovered(), sortBtn.Pressed()
					blockui.GlassBareControlSurface(sortBtn, sortHov, sortPrs, p.State.SortFilterOpen, true)
					blockui.TactileButton(sortBtn, sortHov, sortPrs, false)
					blockui.RichTooltip(c, sortBtn, blockui.TooltipSpec{
						Placement: blockui.TooltipAbove,
						Rows: []blockui.TooltipRow{{
							Trigger: theme.Tr("排序与筛选", "Sort & Filter"),
						}},
					})
					sortBtn.Children(func() {
						icons.DrawAnimated(c, icons.SortFilter, theme.IconChrome, pal.DuoIconColors(pal.Text), sortHov || sortPrs || p.State.SortFilterOpen)
					})
					blockui.Probe(sortBtn, "sidebar-sort-filter")
					if b := sortBtn.Bounds(); b.W > 0 {
						p.State.SortFilterBounds = b
					}
					if sortBtn.Clicked() {
						next := !p.State.SortFilterOpen
						p.State.ClosePopups()
						p.State.SortFilterOpen = next
					}

					c.Key("settings-button")
					setBtn := ui.ButtonBase(c).Size(theme.GlassCapsuleBtnSize, theme.GlassCapsuleBtnSize).Shrink(0).
						Center().Cursor(ui.CursorPointer).Label(theme.Tr("设置", "Settings"))
					setHov, setPrs := setBtn.Hovered(), setBtn.Pressed()
					blockui.GlassBareControlSurface(setBtn, setHov, setPrs, p.SettingsOpen, true)
					blockui.TactileButton(setBtn, setHov, setPrs, false)
					blockui.RichTooltip(c, setBtn, blockui.TooltipSpec{
						Placement: blockui.TooltipAbove,
						Rows: []blockui.TooltipRow{{
							Trigger:  theme.Tr("设置", "Settings"),
							Shortcut: blockui.FormatShortcutDisplay("cmd-,"),
						}},
					})
					setBtn.Children(func() {
						icons.DrawAnimated(c, icons.Sliders, theme.IconChrome, pal.DuoIconColors(pal.Text), setHov || setPrs || p.SettingsOpen)
					})
					blockui.Probe(setBtn, "settings-button")
					if setBtn.Clicked() && p.OnOpenSettings != nil {
						p.OnOpenSettings()
					}
				} else {
					setBtn := blockui.IconButton(c, icons.Sliders, blockui.IconButtonOptions{
						ID:          "settings-button",
						Size:        28,
						IconSize:    16,
						Radius:      theme.RadiusSM,
						Tooltip:     theme.Tr("设置", "Settings"),
						Shortcut:    blockui.FormatShortcutDisplay("cmd-,"),
						Active:      p.SettingsOpen,
						ChromeHover: !p.FloatingCard,
					})
					if setBtn.Clicked() && p.OnOpenSettings != nil {
						p.OnOpenSettings()
					}
				}
			})
			if fileDragOver {
				renderSidebarFileDropOverlay(c, p, pal, glassShell)
			}
		}
		// Leave the glass slab in place and fade all its contents together,
		// including artwork and plugin sections added to this column.
		col.Children(func() {
			contents := ui.Column(c.Key("sidebar-content")).Fill()
			if p.StartupReveal {
				contents.Opacity(p.RevealOpacity)
			}
			contents.Children(renderContents)
		})
		if allowFileDrop {
			if dropped := col.DroppedFiles(); len(dropped) > 0 {
				p.OnDropFiles(dropped)
			}
		}

		// Right-edge resize splitter (omitted inside rounded floating edge card).
		if !p.FloatingCard && p.Width != nil {
			if blockui.SeamlessResizeHandle(c, "sidebar-resize", p.Width, SidebarMinW, p.MaxWidth, theme.SidebarDefaultWidth) {
				if p.OnWidthChanged != nil {
					p.OnWidthChanged(*p.Width)
				}
			}
		}
	})

	if p.DeferPopups != nil {
		p.DeferPopups(func() { renderSidebarPopups(c, p) })
		return
	}
	renderSidebarPopups(c, p)
}

func renderSidebarFileDropOverlay(c *ui.Context, p SidebarProps, pal theme.Palette, glassShell bool) {
	drop := pal.SidebarDrop()
	outerRad := float32(0)
	switch {
	case glassShell && !p.FloatingCard:
		outerRad = theme.RadiusSlab
	case glassShell && p.FloatingCard:
		outerRad = theme.ModalRadius
	case p.FloatingCard:
		outerRad = theme.RadiusLG
	}
	renderCue := func() {
		ui.Box(c).Size(theme.SettingsRowHeight, theme.SettingsRowHeight).Shrink(0).Center().
			Radius(theme.RadiusLG).Background(drop.BadgeBG).Border(1, drop.BadgeBorder).Children(func() {
			icons.Draw(c, icons.FolderPlus, theme.FolderTileGlyph, pal.LitDuoIconColors(pal.Accent))
		})
		ui.Text(c, theme.Tr("松开以添加并切换文件夹", "Drop to add & switch folder")).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			FontWeight(theme.WeightControl).TextColor(drop.Text).TextAlign(ui.Center)
	}
	overlay := ui.Column(c.Key("sidebar-file-drop-overlay")).
		Absolute().Fill().PassThrough().
		Background(drop.ScrimBG).
		Transition(blockui.ScrimFadeTransition())
	if outerRad > 0 {
		overlay.Radius(outerRad).Border(theme.ImageSelectBorderWidth, drop.Border).
			Center().Padding(theme.Space16).Gap(theme.Space10).Children(renderCue)
		return
	}
	overlay.Padding(theme.Space8).Children(func() {
		ui.Column(c).Fill().Radius(theme.RadiusMD).
			Background(drop.SurfaceBG).Border(theme.ImageSelectBorderWidth, drop.Border).
			Center().Padding(theme.Space12).Gap(theme.Space10).Children(renderCue)
	})
}

func renderSidebarHeaderBar(c *ui.Context, p SidebarProps) {
	pal := theme.Ocean()
	chrome := pal.ShellChrome()
	glassShell := theme.GlassShellEnabled()
	scSearch := blockui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutSearch, "cmd-k"))

	if glassShell {
		if !p.FloatingCard {
			return
		}
		ui.Row(c.Key("sidebar-header-bar")).FillWidth().Shrink(0).
			Padding(theme.GlassShellPad, theme.GlassShellPad, theme.Space4, theme.GlassShellPad).
			Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			searchBtn := blockui.IconButton(c, icons.FindSearch, blockui.IconButtonOptions{
				ID:       "search-button",
				Size:     theme.GlassCapsuleBtnSize,
				IconSize: theme.IconChrome,
				Radius:   theme.RadiusPill,
				Tooltip:  theme.Tr("搜索", "Search"),
				Shortcut: scSearch,
				Active:   p.SearchOpen,
			})
			if searchBtn.Clicked() && p.OnOpenSearch != nil {
				p.OnOpenSearch()
			}

			newBtn := blockui.IconButton(c, icons.Plus, blockui.IconButtonOptions{
				ID:       "new-note",
				Size:     theme.GlassCapsuleBtnSize,
				IconSize: theme.IconChrome,
				Radius:   theme.RadiusPill,
				Tooltip:  theme.Tr("新建页面", "New Page"),
				Shortcut: blockui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewNote, "cmd-n")),
				Disabled: p.ActiveNotebook == "",
			})
			if newBtn.Clicked() && p.ActiveNotebook != "" && p.OnNewNote != nil {
				p.State.ClosePopups()
				p.OnNewNote()
			}
		})
		return
	}

	hdrPadT, hdrPadL, hdrPadR, hdrGap := theme.Space4, float32(12), float32(8), float32(2)
	hdrBar := ui.Row(c.Key("sidebar-header-bar")).FillWidth().Shrink(0).
		Padding(hdrPadT, hdrPadR, theme.Space6, hdrPadL).Gap(hdrGap).AlignItems(ui.Center)
	hdrBar.Children(func() {
		searchLabel := theme.Tr("搜索", "Search")
		c.Key("search-button")
		searchRad := theme.RadiusSM
		searchPadX := theme.Space8
		searchBtn := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(theme.HeightControl).
			PaddingX(searchPadX).Gap(theme.Space8).AlignItems(ui.Center).Radius(searchRad).Cursor(ui.CursorPointer).
			Label(searchLabel)
		sHov := searchBtn.Hovered()
		sPress := searchBtn.Pressed()
		hoverBG := chrome.Hover
		if p.FloatingCard {
			hoverBG = pal.Hover
		}
		mutedFG := pal.Text.Alpha(0.55)
		sBG := ui.Transparent
		sBD := ui.Transparent
		sFG := mutedFG
		sIcon := pal.DuoIconColors(mutedFG)
		switch {
		case p.SearchOpen:
			sBG = pal.Selected
			sBD = pal.SelectedBorder
			sFG = pal.Text
			sIcon = pal.LitDuoIconColors(pal.Text)
		case sHov || sPress:
			sBG = hoverBG
			sFG = pal.Text
			sIcon = pal.DuoIconColors(pal.Text)
		}
		blockui.AnimateSurfaceColors(searchBtn, sBG, sBD, true)
		blockui.TactileCard(searchBtn, sHov, sPress, p.SearchOpen, false)
		blockui.RichTooltip(c, searchBtn, blockui.TooltipSpec{
			Placement: blockui.TooltipBelow,
			Rows: []blockui.TooltipRow{{
				Trigger:  searchLabel,
				Shortcut: scSearch,
			}},
		})
		searchBtn.Children(func() {
			icons.DrawAnimated(c, icons.FindSearch, theme.IconChrome, sIcon, sHov || sPress || p.SearchOpen)
			blockui.FadeText(c, searchLabel).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				TextColor(sFG).Grow(1).MinWidth(0)
		})
		blockui.Probe(searchBtn, "search-button")
		if searchBtn.Clicked() && p.OnOpenSearch != nil {
			p.OnOpenSearch()
		}

		sortBtn := blockui.IconButton(c, icons.SortFilter, blockui.IconButtonOptions{
			ID:          "sidebar-sort-filter",
			Size:        28,
			IconSize:    16,
			Radius:      theme.RadiusSM,
			Tooltip:     theme.Tr("排序与筛选", "Sort & Filter"),
			Active:      p.State.SortFilterOpen,
			ActiveStyle: blockui.ActiveAccent,
			ChromeHover: !p.FloatingCard,
			RestColor:   mutedFG,
		})
		if b := sortBtn.Bounds(); b.W > 0 {
			p.State.SortFilterBounds = b
		}
		if sortBtn.Clicked() {
			next := !p.State.SortFilterOpen
			p.State.ClosePopups()
			p.State.SortFilterOpen = next
		}

		folderBtn := blockui.IconButton(c, icons.FolderPlus, blockui.IconButtonOptions{
			ID:          "new-folder",
			Size:        28,
			IconSize:    16,
			Radius:      theme.RadiusSM,
			Tooltip:     theme.Tr("新建文件夹", "New Folder"),
			Shortcut:    blockui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewFolder, "cmd-shift-n")),
			Disabled:    p.ActiveNotebook == "",
			ChromeHover: !p.FloatingCard,
			RestColor:   mutedFG,
		})
		if folderBtn.Clicked() && p.ActiveNotebook != "" && p.OnNewFolder != nil {
			p.OnNewFolder()
		}

		noteBtn := blockui.IconButton(c, icons.NotePlus, blockui.IconButtonOptions{
			ID:          "new-note",
			Size:        28,
			IconSize:    16,
			Radius:      theme.RadiusSM,
			Tooltip:     theme.Tr("新建页面", "New Page"),
			Shortcut:    blockui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewNote, "cmd-n")),
			Disabled:    p.ActiveNotebook == "",
			ChromeHover: !p.FloatingCard,
			RestColor:   mutedFG,
		})
		if noteBtn.Clicked() && p.ActiveNotebook != "" && p.OnNewNote != nil {
			p.OnNewNote()
		}
	})
}

func handleTreeKeyAction(c *ui.Context, p SidebarProps, rows []flatTreeRow, treeFocus ui.Element, scrollH float32) {
	claimEsc := p.State.HasSelection() || p.State.HasCutClipboard()
	act := blockui.MatchTreeShortcut(treeFocus, claimEsc)
	if act == blockui.TreeKeyNone {
		return
	}
	pageStep := 10
	if scrollH > theme.TreeRowPitch*2 {
		pageStep = max(int(scrollH/theme.TreeRowPitch)-1, 1)
	}
	switch act {
	case blockui.TreeKeyUp:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, -1, false, p.ActiveNote)
	case blockui.TreeKeyDown:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, 1, false, p.ActiveNote)
	case blockui.TreeKeyShiftUp:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, -1, true, p.ActiveNote)
	case blockui.TreeKeyShiftDown:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, 1, true, p.ActiveNote)
	case blockui.TreeKeyHome:
		p.State.KeyboardNav = true
		p.State.JumpCursor(rows, 0, false, p.ActiveNote)
	case blockui.TreeKeyEnd:
		p.State.KeyboardNav = true
		p.State.JumpCursor(rows, len(rows)-1, false, p.ActiveNote)
	case blockui.TreeKeyShiftHome:
		p.State.KeyboardNav = true
		p.State.JumpCursor(rows, 0, true, p.ActiveNote)
	case blockui.TreeKeyShiftEnd:
		p.State.KeyboardNav = true
		p.State.JumpCursor(rows, len(rows)-1, true, p.ActiveNote)
	case blockui.TreeKeyPageUp:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, -pageStep, false, p.ActiveNote)
	case blockui.TreeKeyPageDown:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, pageStep, false, p.ActiveNote)
	case blockui.TreeKeyShiftPageUp:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, -pageStep, true, p.ActiveNote)
	case blockui.TreeKeyShiftPageDown:
		p.State.KeyboardNav = true
		p.State.StepCursor(rows, pageStep, true, p.ActiveNote)
	case blockui.TreeKeyRight:
		p.State.KeyboardNav = true
		if idx := p.State.cursorRowIndex(rows, p.ActiveNote); idx >= 0 {
			r := rows[idx]
			if r.Entry.IsDir {
				if !r.Expanded {
					p.State.ToggleDir(r.Entry.Path)
					p.State.SelectSingle(r.Entry.Path, true)
				} else if idx+1 < len(rows) && rows[idx+1].Depth > r.Depth {
					p.State.JumpCursor(rows, idx+1, false, p.ActiveNote)
				}
			}
		}
	case blockui.TreeKeyLeft:
		p.State.KeyboardNav = true
		if idx := p.State.cursorRowIndex(rows, p.ActiveNote); idx >= 0 {
			r := rows[idx]
			if r.Entry.IsDir && r.Expanded {
				p.State.ToggleDir(r.Entry.Path)
				p.State.SelectSingle(r.Entry.Path, true)
			} else if r.Depth > 0 {
				for i := idx - 1; i >= 0; i-- {
					if rows[i].Depth < r.Depth {
						p.State.JumpCursor(rows, i, false, p.ActiveNote)
						break
					}
				}
			}
		}
	case blockui.TreeKeyAltRight:
		p.State.KeyboardNav = true
		if idx := p.State.cursorRowIndex(rows, p.ActiveNote); idx >= 0 {
			r := rows[idx]
			if r.Entry.IsDir {
				p.State.SetSubtreeExpanded(p.Entries, r.Entry.Path, true)
			} else if r.Depth > 0 {
				p.State.SetSubtreeExpanded(p.Entries, filepath.Dir(r.Entry.Path), true)
			}
		}
	case blockui.TreeKeyAltLeft:
		p.State.KeyboardNav = true
		if idx := p.State.cursorRowIndex(rows, p.ActiveNote); idx >= 0 {
			r := rows[idx]
			if r.Entry.IsDir {
				p.State.SetSubtreeExpanded(p.Entries, r.Entry.Path, false)
			} else if r.Depth > 0 {
				parentDir := filepath.Dir(r.Entry.Path)
				p.State.SetSubtreeExpanded(p.Entries, parentDir, false)
				p.State.SelectSingle(parentDir, true)
			}
		}
	case blockui.TreeKeySelectAll:
		p.State.SelectAllVisible(rows)
	case blockui.TreeKeyEscape:
		if p.State.HasSelection() {
			p.State.ClearSelection()
		} else if p.State.HasCutClipboard() {
			p.State.ClearClipboard()
		}
	case blockui.TreeKeyRename:
		if p.State.HasMultiSelection() {
			return
		}
		if idx := p.State.cursorRowIndex(rows, p.ActiveNote); idx >= 0 {
			p.State.StartRename(rows[idx].Entry.Path, rows[idx].Entry.IsDir)
		} else if p.State.FocusDir != "" {
			p.State.StartRename(p.State.FocusDir, true)
		} else if p.ActiveNote != "" {
			p.State.StartRename(p.ActiveNote, false)
		}
	case blockui.TreeKeyOpen:
		p.State.KeyboardNav = true
		if p.State.HasMultiSelection() {
			return
		}
		if idx := p.State.cursorRowIndex(rows, p.ActiveNote); idx >= 0 {
			r := rows[idx]
			if r.Entry.IsDir {
				p.State.ToggleDir(r.Entry.Path)
				p.State.SelectSingle(r.Entry.Path, true)
			} else if p.OnOpenNote != nil {
				p.State.SelectSingle(r.Entry.Path, false)
				p.OnOpenNote(r.Entry.Path, false)
			}
		}
	case blockui.TreeKeyOpenNewTab:
		targets := p.State.EffectiveTargets(rows, p.ActiveNote)
		var filePaths []string
		for _, tp := range targets {
			if e := findFileEntryByPath(p.Entries, tp); e != nil && !e.IsDir {
				filePaths = append(filePaths, e.Path)
			}
		}
		if len(filePaths) > 0 {
			sidebarOpenNotesInNewTabs(p, filePaths)
		}
	case blockui.TreeKeyCopy:
		targets := p.State.EffectiveRootTargets(rows, p.ActiveNote)
		if len(targets) > 0 {
			p.State.SetClipboard(targets, false)
			if p.OnNotify != nil {
				if len(targets) == 1 {
					p.OnNotify(theme.Tr("已拷贝：", "Copied: ") + filepath.Base(targets[0]))
				} else {
					p.OnNotify(fmt.Sprintf(theme.Tr("已拷贝 %d 项", "Copied %d items"), len(targets)))
				}
			}
		}
	case blockui.TreeKeyCut:
		targets := p.State.EffectiveRootTargets(rows, p.ActiveNote)
		if len(targets) > 0 {
			p.State.SetClipboard(targets, true)
		}
	case blockui.TreeKeyPaste:
		if !p.State.HasClipboard() || p.ActiveNotebook == "" {
			return
		}
		dst := p.State.PasteTargetDir(rows, p.ActiveNotebook, p.ActiveNote)
		if dst == "" {
			return
		}
		clip := append([]string(nil), p.State.ClipboardPaths...)
		if p.State.ClipboardCut {
			p.State.ClearClipboard()
			sidebarMoveItems(p, clip, dst)
		} else {
			sidebarCopyItems(p, clip, dst)
		}
	case blockui.TreeKeyDuplicate:
		targets := p.State.EffectiveRootTargets(rows, p.ActiveNote)
		if len(targets) > 0 {
			sidebarDuplicateItems(p, targets)
		}
	case blockui.TreeKeyTrash:
		targets := p.State.EffectiveRootTargets(rows, p.ActiveNote)
		if len(targets) > 0 {
			sidebarTrashItems(p, targets)
		}
	case blockui.TreeKeyUndoTrash:
		if p.OnUndoTrash != nil {
			p.OnUndoTrash()
		}
	}
	c.Invalidate()
}

func renderSidebarSelectionBar(c *ui.Context, p SidebarProps, rows []flatTreeRow, pal theme.Palette, glassShell bool) {
	count := p.State.SelectedCount()
	if count < 2 {
		return
	}
	padX := theme.TreeOuterPadX
	if glassShell {
		padX = theme.GlassShellPad
	}
	barWrap := ui.Box(c.Key("sidebar-selection-bar-wrap")).FillWidth().Shrink(0).Padding(theme.Space4, padX, theme.Space2, padX)
	barWrap.Children(func() {
		bar := ui.Row(c.Key("sidebar-selection-bar")).FillWidth().Height(theme.HeightControl).
			Padding(0, theme.Space4, 0, theme.Space10).Gap(theme.Space2).AlignItems(ui.Center)
		if glassShell {
			bar.Radius(theme.RadiusListG).Background(pal.Glass(false).ControlBG).Border(theme.GlassBorderWidth, pal.Glass(false).ControlBorder)
		} else {
			bar.Radius(theme.RadiusSM).Background(pal.Selected).Border(1, pal.SelectedBorder)
		}
		bar.Children(func() {
			label := fmt.Sprintf(theme.Tr("已选 %d 项", "%d selected"), count)
			ui.Text(c, label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightControl).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

			dupBtn := blockui.IconButton(c, icons.Duplicate, blockui.IconButtonOptions{
				ID:          "sidebar-sel-duplicate",
				Size:        theme.IconButtonBox,
				IconSize:    theme.IconAction,
				Radius:      theme.RadiusSM,
				Tooltip:     theme.Tr("创建副本", "Duplicate"),
				Shortcut:    blockui.FormatShortcutDisplay("cmd-d"),
				ChromeHover: !p.FloatingCard,
			})
			if dupBtn.Clicked() {
				sidebarDuplicateItems(p, p.State.SelectedRootPaths(rows))
			}

			trashSC := "delete"
			if theme.IsMacOS() {
				trashSC = "cmd-backspace"
			}
			trashBtn := blockui.IconButton(c, icons.Trash, blockui.IconButtonOptions{
				ID:          "sidebar-sel-trash",
				Size:        theme.IconButtonBox,
				IconSize:    theme.IconAction,
				Radius:      theme.RadiusSM,
				Tooltip:     theme.Tr("移到废纸篓", "Move to Trash"),
				Shortcut:    blockui.FormatShortcutDisplay(trashSC),
				Danger:      true,
				ChromeHover: !p.FloatingCard,
			})
			if trashBtn.Clicked() {
				sidebarTrashItems(p, p.State.SelectedRootPaths(rows))
			}

			clearBtn := blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
				ID:          "sidebar-sel-clear",
				Size:        theme.IconButtonBox,
				IconSize:    theme.IconAction,
				Radius:      theme.RadiusSM,
				Tooltip:     theme.Tr("取消选择", "Clear Selection"),
				Shortcut:    "Esc",
				ChromeHover: !p.FloatingCard,
			})
			if clearBtn.Clicked() {
				p.State.ClearSelection()
			}
		})
	})
}

// An assignment change replaces the glyph, while hover and tint updates
// keep the same element and its existing color animation.
func drawAssignedFileIcon(c *ui.Context, icon plugins.ResolvedFileIcon, size float32, colors theme.IconColors, lit bool) {
	type glyphKey struct{ plugin, pack, id string }
	c.Key(glyphKey{icon.PluginID, icon.PackID, icon.IconID})
	pluginui.DrawFileIconAnimated(c, icon.Ref, icon.Spec, size, colors, lit)
}

// Match the interactive picker footprint even while the plugin is absent.
// A passive glyph must not take clicks or focus away from its row.
func passiveFileIcon(c *ui.Context, draw func()) {
	ui.Box(c).Size(theme.IconButtonBox, theme.IconButtonBox).Shrink(0).Center().IgnoreInput(true).Children(draw)
}

func renderTreeRow(c *ui.Context, p SidebarProps, rows []flatTreeRow, r flatTreeRow, treeFocus ui.Element, suppressHover, suppressArrival bool, rowClicked *bool) (ui.Element, bool) {
	pal := theme.Ocean()
	entry := *r.Entry
	indent := theme.TreeRowPadLeft + float32(r.Depth)*theme.TreeIndentStep
	rowLeftPad := indent
	rowGap := theme.Space4
	if !entry.IsDir {
		rowLeftPad = max(indent-3, theme.Space4)
	}
	// A file inside a folder starts its icon where the folder's icon starts:
	// the folder's own indent plus its chevron and the gap after it.
	if !entry.IsDir && r.Depth > 0 {
		rowLeftPad = indent - theme.TreeIndentStep + theme.IconRow + rowGap
	}

	type treeRowKey string
	glassShell := theme.GlassShellEnabled()

	if p.State.RenamingPath == entry.Path {
		finish := func() {
			name := strings.TrimSpace(p.State.RenameBuffer)
			if (name != "" || p.State.RenamingNewItem) && p.OnRenameItem != nil {
				if err := p.OnRenameItem(entry.Path, name); err != nil {
					p.State.RenameFocus = true
					c.Invalidate()
					return
				}
			}
			p.State.CancelRename()
			treeFocus.Focus()
			c.Invalidate()
		}
		// Mirror the normal row's padding, gap, chevron and icon box so the
		// label does not jump sideways when entering or leaving rename.
		c.Key("tree-rename:" + entry.Path)
		box := ui.Row(c).FillWidth().Height(theme.HeightControl).Padding(0, theme.Space8, 0, rowLeftPad).Gap(rowGap).AlignItems(ui.Center)
		if suppressArrival {
			box.Opacity(1)
		}
		if glassShell {
			blockui.GlassControlSurface(box, false, false, false).Radius(theme.RadiusListG).Border(0.5, pal.Accent)
		} else {
			box.Radius(theme.RadiusSM).Background(pal.Paper).Border(1, pal.Accent)
		}
		box.Children(func() {
			if entry.IsDir {
				chev := ui.Box(c.Key("tree-rename-chev")).Size(theme.IconRow, theme.IconRow).Shrink(0).Center()
				if r.Expanded {
					chev.Rotate(90)
				}
				chev.Children(func() {
					icons.DrawAnimated(c, icons.TbChevronRight, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), true)
				})
			}
			drawIcon := func() {
				rel := sidebarRelPath(p.ActiveNotebook, entry.Path)
				if customIcon, ok := p.FileIcons[rel]; ok {
					drawAssignedFileIcon(c, customIcon, theme.IconRow,
						pal.TintedDuoIconColors(theme.NormalizeIconTint(customIcon.Tint), pal.Accent, false), true)
				} else {
					glyph := icons.FileIconOrDefault(filepath.Base(entry.Path))
					if entry.IsDir {
						glyph = icons.FolderIcon(filepath.Base(entry.Path), r.Expanded)
					}
					icons.DrawAnimated(c, glyph, theme.IconRow, pal.DuoIconColors(pal.Accent), true)
				}
			}
			passiveFileIcon(c.Key("tree-rename-icon"), drawIcon)
			c.Key("tree-rename-input")
			inp := ui.TextInput(c, &p.State.RenameBuffer).Grow(1).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
				BorderWidth(0).Background(ui.Transparent).Padding(0)
			if glassShell {
				inp.MinWidth(0)
			}
			if p.State.RenameFocus {
				inp.Bind(&p.State.renameInput)
				p.State.renameInput.SelectAll(c)
				inp.ScrollIntoView()
				p.State.RenameFocus = false
			}
			blockui.InputEditMenu(inp)
			blockui.Probe(inp, "tree-rename-input")
			if inp.Submitted() {
				finish()
			} else if inp.Shortcut(0, ui.KeyEscape) {
				p.State.CancelRename()
				treeFocus.Focus()
				c.Invalidate()
			}
		})
		if p.State.RenamingPath == entry.Path && !p.State.RenameFocus && box.PressedOutside() {
			if p.State.RenamingNewItem {
				p.State.CancelRename()
				c.Invalidate()
			} else {
				finish()
			}
		}
		return box, false
	}

	treeHasFocus := treeFocus.FocusWithin()
	cleanEntry := filepath.Clean(entry.Path)
	isActiveNote := !entry.IsDir && entry.Path == p.ActiveNote
	focusedDir := entry.IsDir && p.State.FocusDir != "" && (p.State.FocusDir == entry.Path || filepath.Clean(p.State.FocusDir) == cleanEntry)
	activeFolder := focusedDir && p.ActiveNote == ""
	inSelection := p.State.IsSelected(cleanEntry)
	multiSelectActive := p.State.HasMultiSelection()
	isCursor := treeHasFocus && p.State.CursorPath != "" && filepath.Clean(p.State.CursorPath) == cleanEntry
	if !isCursor && treeFocus.FocusVisible() && p.State.CursorPath == "" {
		isCursor = isActiveNote || activeFolder
	}
	showCursor := isCursor && (p.State.KeyboardNav || treeFocus.FocusVisible())
	isCut := p.State.IsCutPath(cleanEntry)
	highlighted := isActiveNote || activeFolder
	accessSelected := inSelection || (!multiSelectActive && highlighted)
	menuTarget := p.State.ContextOpen && (p.State.ContextPath == entry.Path || (len(p.State.ContextPaths) > 1 && inSelection))
	iconPickerTarget := p.State.IconPickerOpen && (p.State.IconPickerAnchor == "" || p.State.IconPickerAnchor == "tree") && p.State.IconPickerPath == entry.Path

	pickerEnabled := p.FileIconPack != nil && p.FileIconPack.Picker && p.OnSetFileIcon != nil
	var relPath string
	if pickerEnabled || len(p.FileIcons) > 0 || len(p.FileBadges) > 0 {
		relPath = sidebarRelPath(p.ActiveNotebook, entry.Path)
	}
	customIcon, hasCustomIcon := p.FileIcons[relPath]
	pickerEnabled = pickerEnabled && relPath != ""

	c.Key(treeRowKey(entry.Path))
	btn := ui.ButtonBase(c).FillWidth().Height(theme.HeightControl).Padding(0, 8, 0, rowLeftPad).Gap(rowGap).
		AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).
		FocusRing(false).Role(ui.RoleTreeItem).AccessSelected(accessSelected).Label(entry.Name)
	if isCut {
		btn.Opacity(theme.DisabledOpacity)
	} else if suppressArrival {
		btn.Opacity(1)
	}
	if !entry.IsDir && p.State.RevealNotePath != "" && filepath.Clean(p.State.RevealNotePath) == cleanEntry {
		blockui.RevealActiveItem(btn)
		p.State.RevealNotePath = ""
	}
	if p.State.RevealCursor && p.State.CursorPath != "" && filepath.Clean(p.State.CursorPath) == cleanEntry {
		btn.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollNearest})
		p.State.RevealCursor = false
	}

	// Defer even normalizing the selection until a row is actually dragged.
	// Rebuilding it for every painted row also stalls unrelated editor scrolls.
	dragCount := 0
	if p.State.TreeDragGate.Ready(btn, entry.Path, blockui.DefaultDragThreshold) {
		payload := treeDragItem{Path: entry.Path, IsDir: entry.IsDir}
		if !entry.IsDir {
			payload.FilePaths = []string{entry.Path}
		}
		if multiSelectActive && inSelection {
			if roots := p.State.SelectedRootPaths(rows); len(roots) > 1 {
				dragCount = len(roots)
				payload.Paths = roots
				payload.FilePaths = p.State.visibleSelectedFiles(rows)
			}
		}
		btn.Drag(payload)
	}
	if !entry.IsDir {
		// Keep the input callback small. It outlives this view pass.
		state, path := p.State, entry.Path
		btn.ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerDown && ev.Button == 2 {
				state.PendingMiddleOpenPath = path
			}
		})
	}

	resolveDropMode := func(dragged treeDragItem) (ok, intoDir, after bool) {
		paths := dragged.allPaths()
		if len(paths) == 0 {
			return false, false, false
		}
		for _, dp := range paths {
			if filepath.Clean(dp) == cleanEntry {
				return false, false, false
			}
		}
		canMoveInto := entry.IsDir && canMovePathsToDir(paths, entry.Path)
		sameParent, sameDirKind, sameOK := dragged.sameKindSiblingsParent(&p)
		canReorder := sameOK && sameParent == filepath.Dir(cleanEntry) && sameDirKind == entry.IsDir
		if !canMoveInto && !canReorder {
			return false, false, false
		}
		b := btn.Bounds()
		if b.H <= 0 {
			b.H = theme.HeightControl
		}
		_, py, hasPos := btn.PointerPosition()
		if !hasPos && p.State.DropTargetPath == entry.Path {
			return true, p.State.DropIntoDir, p.State.DropAfter
		}
		if canMoveInto && (!canReorder || (py > 8 && py < b.H-8)) {
			return true, true, false
		}
		if canReorder {
			return true, false, py >= b.H*0.5
		}
		return false, false, false
	}

	dragOverHere := false
	isDropInto := false
	isDropReorder := false
	dropAfter := false
	if dragged, over := ui.DragOver[treeDragItem](btn); over {
		if ok, into, after := resolveDropMode(dragged); ok {
			dragOverHere = true
			isDropInto = into
			isDropReorder = !into
			dropAfter = after
			p.State.DropTargetPath = entry.Path
			p.State.DropIntoDir = into
			p.State.DropAfter = after
			// Spring-loaded folder: auto-expand a collapsed folder after hovering over it.
			if into && entry.IsDir && !r.Expanded {
				now := c.Now()
				if p.State.HoverExpandDir != cleanEntry {
					p.State.HoverExpandDir = cleanEntry
					p.State.HoverExpandSince = now
					c.After(treeHoverExpandDelay)
				} else if now.Sub(p.State.HoverExpandSince) >= treeHoverExpandDelay {
					p.State.ToggleDir(entry.Path)
					p.State.HoverExpandDir = ""
					p.State.HoverExpandSince = time.Time{}
					c.Invalidate()
				} else {
					c.After(treeHoverExpandDelay - now.Sub(p.State.HoverExpandSince) + 16*time.Millisecond)
				}
			} else if p.State.HoverExpandDir == cleanEntry {
				p.State.HoverExpandDir = ""
				p.State.HoverExpandSince = time.Time{}
			}
		}
	}
	if dropped, ok := ui.Drop[treeDragItem](btn); ok {
		if valid, into, after := resolveDropMode(dropped); valid {
			p.State.ClearDrag()
			if into {
				sidebarMoveItems(p, dropped.allPaths(), entry.Path)
			} else {
				sidebarReorderSiblings(p, filepath.Dir(cleanEntry), dropped.allPaths(), entry.Path, after)
			}
		} else {
			p.State.ClearDrag()
		}
	}

	hovered := !suppressHover && btn.Hovered()
	if hovered && !entry.IsDir && p.OnPrefetchNote != nil && cleanEntry != filepath.Clean(p.ActiveNote) && p.State.lastPrefetchPath != cleanEntry {
		p.State.lastPrefetchPath = cleanEntry
		p.OnPrefetchNote(entry.Path)
	}
	pressed := btn.Pressed()
	hoverBG := pal.ShellChrome().Hover
	if p.FloatingCard {
		hoverBG = pal.Hover
	}
	rowRadius := theme.RadiusSM
	if glassShell {
		rowRadius = theme.RadiusListG
		btn.Radius(rowRadius)
	}

	rowBG := ui.Transparent
	rowBD := ui.Transparent
	useSelectionTint := inSelection && (multiSelectActive || !highlighted)
	switch {
	case isDropInto:
		rowBG = pal.Selected
		rowBD = pal.Accent
	case isDropReorder:
		rowBG = hoverBG
	case useSelectionTint:
		if treeHasFocus {
			if glassShell {
				rowBG = pal.SelectionBG.Alpha(0.42)
			} else {
				rowBG = pal.SelectionBG.Alpha(0.52)
			}
			rowBD = pal.Accent.Alpha(0.42)
		} else {
			rowBG = pal.Selected
			if glassShell {
				rowBG = pal.Glass(false).ListSelectedBG
			}
			rowBD = pal.SelectedBorder
		}
	case highlighted:
		rowBG = pal.Selected
		if glassShell {
			rowBG = pal.Glass(false).ListSelectedBG
		}
	case pressed && !glassShell:
		rowBG = pal.Selected
	case menuTarget || iconPickerTarget || hovered || pressed:
		rowBG = hoverBG
	}

	slidePill := glassShell && highlighted && !multiSelectActive && !useSelectionTint && !dragOverHere && blockui.SlidesSelection(c)
	if glassShell {
		if slidePill {
			// The sliding capsule draws the sole selection surface as the row's first child.
			btn.Background(ui.Transparent).Border(0.5, ui.Transparent)
		} else if highlighted && !useSelectionTint && !dragOverHere {
			blockui.GlassListSelectedSurface(btn)
		} else {
			bdW := theme.GlassBorderWidth
			if useSelectionTint && treeHasFocus {
				bdW = 1
			}
			btn.Background(rowBG).Border(bdW, rowBD)
		}
	} else {
		blockui.AnimateSurfaceColors(btn, rowBG, rowBD, true)
	}

	var iconClicked, iconRightClicked bool
	var iconRect ui.Rect

	litRow := highlighted || inSelection || showCursor
	drawLeadingIcon := func(lineHot, accentHot bool) {
		iconLit := litRow || hovered || menuTarget || accentHot
		lineCol := pal.TextSecondary
		if lineHot {
			lineCol = pal.Text
		}
		if pal.TintedControls && iconLit && !hasCustomIcon {
			lineCol = pal.IconLitDetail
		}
		if hasCustomIcon {
			ic := pal.TintedDuoIconColors(theme.NormalizeIconTint(customIcon.Tint), lineCol, false)
			drawAssignedFileIcon(c, customIcon, theme.IconRow, ic, iconLit)
			return
		}
		var glyph icons.Icon
		if entry.IsDir {
			glyph = icons.FolderIcon(filepath.Base(entry.Path), r.Expanded)
		} else {
			glyph = icons.FileIconOrDefault(filepath.Base(entry.Path))
		}
		icons.DrawAnimated(c, glyph, theme.IconRow, pal.DuoIconColors(lineCol), iconLit)
	}

	btn.Children(func() {
		if entry.IsDir {
			chevTarget := float32(0)
			if r.Expanded {
				chevTarget = 90
			}
			chevDeg := btn.AnimateTo("dirChev", chevTarget, blockui.TreeChevronAnim)
			chevBox := ui.Box(c.Key("tree-chev")).Size(theme.IconRow, theme.IconRow).Shrink(0).Center()
			if chevDeg != 0 {
				chevBox.Rotate(chevDeg)
			}
			chevBox.Children(func() {
				icons.DrawAnimated(c, icons.TbChevronRight, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), hovered || litRow || menuTarget)
			})
		}
		if pickerEnabled {
			iconBtn := ui.ButtonBase(c.Key("tree-icon:"+entry.Path)).
				Size(theme.IconButtonBox, theme.IconButtonBox).Shrink(0).Center().
				Radius(theme.RadiusSM).Cursor(ui.CursorPointer).FocusRing(false).
				Label(theme.Tr("更换图标", "Change Icon"))
			iHov := !suppressHover && iconBtn.Hovered()
			iPrs := iconBtn.Pressed()
			tileBG := ui.Transparent
			tileBD := ui.Transparent
			switch {
			case iconPickerTarget:
				tileBG, tileBD = pal.IconTileActive()
			case iHov || iPrs:
				tileBG = pal.SidebarIconTileHover()
			}
			blockui.AnimateSurfaceColors(iconBtn, tileBG, tileBD, false)
			blockui.TactileButton(iconBtn, iHov || iconPickerTarget, iPrs, false)
			if !iconPickerTarget {
				blockui.RichTooltip(c, iconBtn, blockui.TooltipSpec{
					Placement: blockui.TooltipAbove,
					Rows:      []blockui.TooltipRow{{Trigger: theme.Tr("更换图标", "Change Icon")}},
				})
			}
			iconBtn.Children(func() {
				drawLeadingIcon(litRow || hovered || menuTarget || iHov || iconPickerTarget, iHov || iPrs || iconPickerTarget)
			})
			blockui.Probe(iconBtn, "tree-icon:"+entry.Path)
			iconRect = iconBtn.Bounds()
			iconClicked = iconBtn.Clicked()
			iconRightClicked = iconBtn.RightClicked()
		} else {
			passiveFileIcon(c.Key("tree-icon:"+entry.Path), func() { drawLeadingIcon(litRow || hovered || menuTarget, false) })
		}
		rowTitle, extBadge := splitSidebarFileLabel(entry)
		blockui.FadeText(c.Key("tree-label"), rowTitle).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightRegular).TextColor(pal.Text).Grow(1).MinWidth(0)
		if btn.Dragging() && dragCount > 1 {
			ui.Box(c.Key("tree-drag-badge")).Padding(0, theme.Space6).Height(theme.KeycapHeight).Shrink(0).Center().
				Radius(theme.RadiusPill).Background(pal.Accent).Children(func() {
				ui.Text(c, strconv.Itoa(dragCount)).
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					FontWeight(theme.WeightControl).TextColor(pal.AccentText).SingleLine()
			})
		}
		containsActive := entry.IsDir && !r.Expanded && p.ActiveNote != "" && isSameOrDescendant(p.ActiveNote, entry.Path)
		if containsActive {
			ui.Box(c.Key("tree-active-dot")).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(pal.Accent).Shrink(0)
		}
		var cState collabBadgeState
		if !entry.IsDir && p.CollabState != nil {
			cState = p.CollabState(cleanEntry)
		} else if entry.IsDir && p.CollabDirState != nil && (!r.Expanded || (p.CollabFolderActive != nil && p.CollabFolderActive(cleanEntry))) {
			cState = p.CollabDirState(cleanEntry)
		}
		if !entry.IsDir && p.CollabPeers != nil {
			if rowPeers := p.CollabPeers(cleanEntry); len(rowPeers) > 0 {
				now := time.Now()
				maxDots := min(len(rowPeers), 3)
				ui.Row(c.Key("tree-collab-peers")).AlignItems(ui.Center).Gap(theme.Space2).Shrink(0).Children(func() {
					for _, rp := range rowPeers[:maxDots] {
						col := theme.CollabColor(rp.ColorHex, pal)
						dot := ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(col).Shrink(0)
						if rp.IsActivelyEditing(now) {
							dot.Border(theme.Space2, col.Alpha(0.35))
						}
					}
				})
			}
		}
		if cState != collabBadgeNone {
			tint := pal.Accent
			if cState == collabBadgePaused {
				tint = pal.Warning
			}
			icons.DrawStroke(c.Key("tree-collab-badge"), icons.Collab, theme.IconMicro, tint)
		}
		if !entry.IsDir && p.PlanBadge != nil {
			if pb := p.PlanBadge(cleanEntry); pb != planBadgeNone {
				dotCol := pal.Accent
				tip := theme.Tr("AI 待审阅修改", "Pending AI edit")
				if pb == planBadgeCreated {
					dotCol = pal.Success
					tip = theme.Tr("AI 待审阅新建", "Pending AI new note")
				}
				dot := ui.Box(c.Key("tree-plan-badge")).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
				blockui.Tooltip(c, dot, tip)
			}
		} else if entry.IsDir && !r.Expanded && !containsActive && p.PlanDirHasPending != nil && p.PlanDirHasPending(cleanEntry) {
			dot := ui.Box(c.Key("tree-plan-badge")).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(pal.Accent).Shrink(0)
			blockui.Tooltip(c, dot, theme.Tr("包含 AI 待审阅修改", "Contains pending AI edits"))
		}
		if extBadge != "" {
			blockui.FileExtBadge(c.Key("tree-ext-badge"), extBadge, litRow)
		}
		if !entry.IsDir && len(p.FileBadges) > 0 && p.ActiveNotebook != "" && relPath != "" {
			if badges := p.FileBadges[relPath]; len(badges) > 0 {
				renderTreeFileBadges(c.Key("tree-file-badges"), badges, pal)
			}
		}
		if slidePill {
			blockui.SlidingSelectionPill(c, sidebarSelectionMatch{}, &blockui.SpringTactile)
		}
	})
	if iconPickerTarget {
		if iconRect.W > 0 {
			p.State.IconPickerIconBounds = iconRect
		}
		if rb := btn.Bounds(); rb.W > 0 {
			p.State.IconPickerRowBounds = rb
		}
	}
	drawCursor := showCursor && !isDropInto && !isDropReorder
	if drawCursor || isDropReorder || blockui.IsProbeEnabled() {
		accent, path := pal.Accent, entry.Path
		btn.DrawOver(func(pt *ui.Painter, rect ui.Rect) {
			if blockui.IsProbeEnabled() {
				blockui.RecordBounds("tree-row:"+path, rect)
			}
			if drawCursor {
				pt.Stroke(rect, accent, rowRadius, 1.5)
			}
			if isDropReorder {
				y := rect.Y
				if dropAfter {
					y = rect.Y + rect.H - 2
				}
				pt.Fill(ui.Rect{X: rect.X + indent, Y: y, W: max(rect.W-indent-6, 16), H: 2}, accent, 1)
			}
		})
	}

	openContextMenu := func(cx, cy float32) {
		treeFocus.Focus()
		p.State.KeyboardNav = false
		p.State.ClearDrag()
		p.State.ClosePopups()
		if multiSelectActive && inSelection {
			p.State.ContextPaths = p.State.SelectedRootPaths(rows)
		} else {
			p.State.SelectSingle(entry.Path, entry.IsDir)
			p.State.ContextPaths = []string{entry.Path}
		}
		p.State.ContextOpen = true
		p.State.ContextPath = entry.Path
		p.State.ContextIsDir = entry.IsDir
		p.State.ContextX = cx
		p.State.ContextY = cy
		p.State.ContextRowBounds = btn.Bounds()
		p.State.ContextIconBounds = iconRect
		p.State.MoveSubmenuOpen = false
		p.State.MoveRowBounds = ui.Rect{}
		p.State.MoveHoverHold = false
	}

	if p.State.PendingMiddleOpenPath == entry.Path {
		*rowClicked = true
		p.State.PendingMiddleOpenPath = ""
		treeFocus.Focus()
		p.State.KeyboardNav = false
		p.State.ClearDrag()
		p.State.ClosePopups()
		if !entry.IsDir {
			p.State.SelectSingle(entry.Path, false)
			if p.OnOpenNote != nil {
				p.OnOpenNote(entry.Path, true)
			}
		}
	} else if iconClicked && pickerEnabled {
		*rowClicked = true
		p.State.KeyboardNav = false
		if iconPickerTarget {
			p.State.ClosePopups()
		} else {
			curTint := theme.IconTintNone
			if hasCustomIcon {
				curTint = theme.NormalizeIconTint(customIcon.Tint)
			}
			p.State.OpenIconPicker(entry.Path, entry.IsDir, iconRect, btn.Bounds(), curTint)
		}
	} else if btn.RightClicked() || iconRightClicked {
		*rowClicked = true
		b := btn.Bounds()
		cx, cy := b.X+24, b.Y+b.H
		if px, py, ok := btn.PointerPosition(); ok {
			cx, cy = b.X+px, b.Y+py
		}
		openContextMenu(cx, cy)
	} else if btn.Clicked() {
		*rowClicked = true
		treeFocus.Focus()
		p.State.KeyboardNav = false
		p.State.ClearDrag()
		p.State.ClosePopups()
		mods := btn.ClickModifiers()
		hasShift := (mods & ui.Shift) != 0
		hasCmd := (mods & ui.Cmd) != 0
		hasAlt := (mods & ui.Alt) != 0
		switch {
		case hasShift:
			p.State.SelectRange(rows, entry.Path, p.ActiveNote, hasCmd)
		case hasCmd:
			p.State.ToggleSelect(rows, entry.Path, p.ActiveNote)
		case hasAlt:
			p.State.SelectSingle(entry.Path, entry.IsDir)
			if entry.IsDir {
				p.State.ToggleDirRecursive(p.Entries, entry.Path)
			} else if p.OnOpenNote != nil {
				p.OnOpenNote(entry.Path, true)
			}
		default:
			p.State.SelectSingle(entry.Path, entry.IsDir)
			if entry.IsDir {
				p.State.ToggleDir(entry.Path)
			} else if p.OnOpenNote != nil {
				p.OnOpenNote(entry.Path, false)
			}
		}
	}
	return btn, dragOverHere
}

func renderSidebarPopups(c *ui.Context, props SidebarProps) {
	s := props.State
	if !s.SwitcherOpen && !s.SortFilterOpen && !s.ContextOpen && !s.IconPickerOpen {
		return
	}
	p := props
	pal := theme.Ocean()
	vpW, vpH := c.Size()

	ui.Overlay(c, func() {
		scrim := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)

		if p.State.IconPickerOpen && !p.State.SwitcherOpen {
			renderSidebarIconPicker(c, p, scrim, vpW, vpH)
			return
		}

		if p.State.SortFilterOpen {
			items := []blockui.MenuItemSpec{
				{
					ID:      "sort-manual",
					Label:   theme.Tr("手动排序", "Manual Order"),
					Checked: p.SortMode == model.TreeSortManual,
					OnClick: func() {
						p.State.ClosePopups()
						if p.OnSetSortMode != nil {
							p.OnSetSortMode(model.TreeSortManual)
						}
					},
				},
				{
					ID:      "sort-name",
					Label:   theme.Tr("按名称", "By Name"),
					Checked: p.SortMode == model.TreeSortName,
					OnClick: func() {
						p.State.ClosePopups()
						if p.OnSetSortMode != nil {
							p.OnSetSortMode(model.TreeSortName)
						}
					},
				},
				{
					ID:      "sort-modified",
					Label:   theme.Tr("按修改时间", "By Modified Time"),
					Checked: p.SortMode == model.TreeSortModified,
					OnClick: func() {
						p.State.ClosePopups()
						if p.OnSetSortMode != nil {
							p.OnSetSortMode(model.TreeSortModified)
						}
					},
				},
				{Separator: true},
				{
					ID:      "filter-non-md",
					Label:   theme.Tr("显示其他文件", "Show Non-Markdown Files"),
					Checked: !p.HideNonMarkdown,
					OnClick: func() {
						if p.OnToggleShowNonMD != nil {
							p.OnToggleShowNonMD()
						}
					},
				},
				{
					ID:      "filter-hidden-files",
					Label:   theme.Tr("显示隐藏文件和文件夹", "Show Hidden Files & Folders"),
					Checked: p.ShowHiddenFiles,
					OnClick: func() {
						if p.OnToggleShowHiddenFiles != nil {
							p.OnToggleShowHiddenFiles()
						}
					},
				},
				{
					ID:      "filter-assets",
					Label:   theme.Tr("显示附件文件夹", "Show Assets Folder"),
					Checked: !p.HideAssets,
					OnClick: func() {
						if p.OnToggleShowAssets != nil {
							p.OnToggleShowAssets()
						}
					},
				},
			}
			menuW := min(float32(228), max(vpW-16, 1))
			estH := blockui.EstimateMenuHeight(items)
			anchor := p.State.SortFilterBounds
			var spec blockui.PlacementSpec
			if theme.GlassShellEnabled() {
				if anchor.W <= 0 {
					anchor = ui.Rect{X: 168, Y: vpH - 44, W: theme.GlassCapsuleBtnSize, H: theme.GlassCapsuleBtnSize}
				}
				spec = blockui.PlaceAbove(anchor)
			} else {
				if anchor.W <= 0 {
					anchor = ui.Rect{X: 168, Y: 44, W: 28, H: 28}
				}
				spec = blockui.PlaceBelow(anchor)
			}
			blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
				ID:           "sidebar-sort-filter-menu",
				Spec:         spec,
				Width:        menuW,
				EstHeight:    estH,
				MaxHeightCap: 304,
				Inline:       true,
				OnClose:      func() { p.State.ClosePopups() },
			}, func(card ui.Element, _ blockui.FloatingMenuLayout) {
				blockui.NavigateMenu(c, card, items, &p.State.MenuCursor)
				card.Children(func() {
					for i, it := range items {
						blockui.MenuRow(c, it, i == p.State.MenuCursor)
					}
				})
				if card.PressedOutside() {
					p.State.ClosePopups()
				}
			})
			return
		}

		if p.State.SwitcherOpen {
			menuW := SidebarDefaultW
			if p.Width != nil && *p.Width > 0 {
				menuW = ClampSidebarWidth(*p.Width)
			}
			menuW = min(menuW, max(vpW-16, 1))
			avail := p.State.notebookAvail()
			missingCount := 0
			for _, nb := range p.Notebooks {
				if avail.Missing(nb) {
					missingCount++
				}
			}
			rowCount := len(p.Notebooks) + 1
			if missingCount > 0 && p.OnForgetNotebook != nil {
				rowCount++
			}
			estH := theme.MenuPadding*2 + float32(rowCount)*blockui.MenuRowHeight() + float32(max(rowCount-1, 0))*theme.MenuGap
			if len(p.Notebooks) > 0 {
				estH += 7 + theme.MenuGap
			}
			anchor := p.State.SwitcherBounds
			if anchor.W <= 0 {
				anchor = ui.Rect{X: 8, Y: vpH - 42, W: menuW, H: 30}
			}
			spec := blockui.PlaceAbove(anchor)
			icPlus := icons.FolderPlus
			add := blockui.MenuItemSpec{
				ID:    "add-notebook",
				Label: theme.Tr("选择文件夹…", "Choose Folder…"),
				Icon:  &icPlus,
				OnClick: func() {
					p.State.ClosePopups()
					if p.OnChooseNotebook != nil {
						p.OnChooseNotebook()
					}
				},
			}
			choices := make([]blockui.MenuItemSpec, 0, len(p.Notebooks)+1)
			for _, nb := range p.Notebooks {
				choices = append(choices, blockui.MenuItemSpec{OnClick: func() {
					if avail.Missing(nb) {
						if p.OnForgetNotebook != nil {
							p.State.ConfirmForgetNotebook = nb
						}
						return
					}
					p.State.ClosePopups()
					if nb != p.ActiveNotebook && p.OnSwitchNotebook != nil {
						p.OnSwitchNotebook(nb)
					}
				}})
			}
			choices = append(choices, add)

			var card ui.Element
			blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
				ID:           "notebook-switcher-pop",
				Spec:         spec,
				Width:        menuW,
				EstHeight:    estH,
				MaxHeightCap: 304,
				Inline:       true,
				DisableEsc:   true,
			}, func(panel ui.Element, layout blockui.FloatingMenuLayout) {
				card = panel
				outerX, outerW := layout.Placement.X, menuW
				if cb := panel.Bounds(); cb.W > 0 {
					outerX, outerW = cb.X, cb.W
				}
				switcherRowAnchor := func(rb ui.Rect) ui.Rect {
					if rb.W <= 0 || rb.H <= 0 {
						return rb
					}
					return ui.Rect{X: outerX, Y: rb.Y, W: outerW, H: rb.H}
				}
				if !p.State.IconPickerOpen {
					blockui.NavigateMenu(c, panel, choices, &p.State.MenuCursor)
				}
				panel.Children(func() {
					if p.State.ConfirmForgetNotebook != "" {
						stillValid := false
						for _, nb := range p.Notebooks {
							if nb == p.State.ConfirmForgetNotebook {
								stillValid = true
								break
							}
						}
						if !stillValid {
							p.State.ConfirmForgetNotebook = ""
						}
					}
					blockui.Scroll(c).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
						ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
							for ix, nb := range p.Notebooks {
								ix := ix
								nb := nb
								checked := nb == p.ActiveNotebook
								confirming := p.State.ConfirmForgetNotebook == nb
								missing := avail.Missing(nb)
								nbIcon, hasNBIcon := sidebarNotebookIcon(p, nb)
								rowPickerEnabled := !missing && !confirming && p.FileIconPack != nil && p.FileIconPack.Picker && p.OnSetFileIcon != nil
								rowPickerTarget := rowPickerEnabled && p.State.IconPickerOpen && p.State.IconPickerAnchor == "switcher" &&
									filepath.Clean(p.State.IconPickerPath) == filepath.Clean(nb)
								rowPadL, selGap := float32(7), theme.Space6
								c.Key("nb-item:" + nb)
								row := ui.Row(c).FillWidth().Height(theme.MenuItemHeight).Padding(0, 7, 0, rowPadL).Gap(4).AlignItems(ui.Center).Radius(theme.RadiusMD)
								if theme.GlassShellEnabled() {
									row.Radius(theme.RadiusListG)
								}
								nbDrop := false
								nbAfter := false
								if len(p.Notebooks) > 1 && p.OnReorderNotebooks != nil {
									if dragged, over := ui.DragOver[nbDragItem](row); over && dragged.Path != "" && dragged.Path != nb {
										b := row.Bounds()
										_, py, hasPos := row.PointerPosition()
										if hasPos && b.H > 0 {
											nbAfter = py >= b.H*0.5
										} else if p.State.NBDragTarget == nb {
											nbAfter = p.State.NBDragAfter
										}
										nbDrop = true
										p.State.NBDragTarget = nb
										p.State.NBDragAfter = nbAfter
										p.State.ConfirmForgetNotebook = ""
									}
									if dropped, ok := ui.Drop[nbDragItem](row); ok {
										after := nbAfter
										if !nbDrop && p.State.NBDragTarget == nb {
											after = p.State.NBDragAfter
										} else {
											b := row.Bounds()
											if _, py, hasPos := row.PointerPosition(); hasPos && b.H > 0 {
												after = py >= b.H*0.5
											}
										}
										p.State.NBDragTarget = ""
										p.State.NBDragAfter = false
										p.State.ConfirmForgetNotebook = ""
										if dropped.Path != "" && dropped.Path != nb {
											slot := ix
											if after {
												slot++
											}
											if dropped.Index < slot {
												slot--
											}
											if slot != dropped.Index {
												p.OnReorderNotebooks(dropped.Index, slot)
											}
										}
									}
									if nbDrop {
										row.DrawOver(func(pt *ui.Painter, rect ui.Rect) {
											y := rect.Y
											if nbAfter {
												y = rect.Y + rect.H - 2
											}
											pt.Fill(ui.Rect{X: rect.X + 6, Y: y, W: max(rect.W-12, 16), H: 2}, pal.Accent, 1)
										})
									}
								}
								kbActive := ix == p.State.MenuCursor
								blockui.RevealOnHighlight(row, kbActive)
								rowHover := !choices[ix].SuppressHover && row.Hovered()
								nbBG := ui.Transparent
								switch {
								case checked:
									nbBG = pal.Selected
								case confirming || rowHover || kbActive || nbDrop:
									nbBG = pal.MenuHover
								}
								slidePill := theme.GlassShellEnabled() && checked && blockui.SlidesSelection(c)
								if theme.GlassShellEnabled() {
									// A sliding capsule, drawn as the row's first child, is the selection surface.
									blockui.GlassListRowSurface(row, checked && !slidePill, !checked && nbBG.A > 0)
								} else {
									blockui.AnimateSurfaceColors(row, nbBG, ui.Transparent, false)
								}
								row.Children(func() {
									sel := ui.ButtonBase(c.Key("nb-row-btn")).Grow(1).MinWidth(0).FillHeight().Gap(selGap).AlignItems(ui.Center).
										Cursor(ui.CursorPointer).Label(noteDisplayTitle(nb, true))
									if len(p.Notebooks) > 1 && p.OnReorderNotebooks != nil && !confirming {
										p.State.NBDragGate.Attach(sel, nb, nbDragItem{Path: nb, Index: ix}, blockui.DefaultDragThreshold)
									}
									var rowIconClicked bool
									var rowIconRect ui.Rect
									drawNBRowIcon := func(lineHot, accentHot bool) {
										actIco := checked || confirming || rowHover || kbActive || accentHot
										lineCol := pal.MenuIcon
										if missing {
											lineCol = pal.TextSecondary
										} else if lineHot {
											lineCol = pal.Text
										}
										if hasNBIcon {
											ic := pal.TintedDuoIconColors(theme.NormalizeIconTint(nbIcon.Tint), lineCol, false)
											drawAssignedFileIcon(c, nbIcon, theme.IconRow, ic, actIco)
											return
										}
										icons.DrawAnimated(c, icons.Folder, theme.IconRow, pal.DuoIconColors(lineCol), actIco)
									}
									sel.Children(func() {
										nameColor := pal.Text
										if missing {
											nameColor = pal.TextSecondary
										}
										if rowPickerEnabled {
											iconBtn := ui.ButtonBase(c.Key("nb-switcher-icon:"+nb)).
												Size(theme.IconButtonBox, theme.IconButtonBox).Shrink(0).Center().
												Radius(theme.RadiusSM).Cursor(ui.CursorPointer).FocusRing(false).
												Label(theme.Tr("更换图标", "Change Icon"))
											iHov := iconBtn.Hovered()
											iPrs := iconBtn.Pressed()
											tileBG := ui.Transparent
											tileBD := ui.Transparent
											switch {
											case rowPickerTarget:
												tileBG, tileBD = pal.IconTileActive()
											case iHov || iPrs:
												tileBG = pal.SidebarIconTileHover()
											}
											blockui.AnimateSurfaceColors(iconBtn, tileBG, tileBD, false)
											blockui.TactileButton(iconBtn, iHov || rowPickerTarget, iPrs, false)
											if !rowPickerTarget {
												blockui.RichTooltip(c, iconBtn, blockui.TooltipSpec{
													Placement: blockui.TooltipAbove,
													Rows:      []blockui.TooltipRow{{Trigger: theme.Tr("更换图标", "Change Icon")}},
												})
											}
											iconBtn.Children(func() {
												drawNBRowIcon(checked || rowHover || kbActive || iHov || rowPickerTarget, iHov || iPrs || rowPickerTarget)
											})
											blockui.Probe(iconBtn, "nb-switcher-icon:"+nb)
											rowIconRect = iconBtn.Bounds()
											rowIconClicked = iconBtn.Clicked()
										} else if !missing && p.FileIconPack != nil && p.FileIconPack.Picker && p.OnSetFileIcon != nil {
											// Keep the same ButtonBase element kind while confirming delete so the icon never flashes.
											iconBtn := ui.ButtonBase(c.Key("nb-switcher-icon:"+nb)).
												Size(theme.IconButtonBox, theme.IconButtonBox).Shrink(0).Center().
												Radius(theme.RadiusSM).Cursor(ui.CursorDefault).FocusRing(false).
												Disabled(true).DimDisabled(false)
											iconBtn.Children(func() {
												drawNBRowIcon(checked || rowHover || kbActive, false)
											})
										} else {
											passiveFileIcon(c.Key("nb-switcher-icon:"+nb), func() { drawNBRowIcon(checked || rowHover || kbActive, false) })
										}
										blockui.FadeText(c.Key("nb-switcher-label"), noteDisplayTitle(nb, true)).FontSize(theme.FontBody).TextColor(nameColor).Grow(1).MinWidth(0)
										if missing && !confirming && !rowHover {
											ui.Text(c.Key("nb-switcher-missing"), theme.Tr("已移动或删除", "Moved or deleted")).FontSize(theme.FontSmall).TextColor(pal.Warning).Shrink(0).SingleLine()
										}
										if checked && !confirming && !(rowHover && p.OnForgetNotebook != nil) {
											ui.Box(c.Key("nb-switcher-check")).Size(theme.TreeMoreBtnSize, theme.TreeMoreBtnSize).Shrink(0).Center().Children(func() {
												icons.DrawAnimated(c, icons.Check, theme.IconMenuCheck, pal.MinimalIconColors(pal.Text), rowHover || kbActive)
											})
										}
									})
									if rowPickerTarget {
										if rowIconRect.W > 0 {
											p.State.IconPickerIconBounds = rowIconRect
										}
										if rb := row.Bounds(); rb.W > 0 {
											p.State.IconPickerRowBounds = switcherRowAnchor(rb)
										}
									}
									blockui.Probe(sel, "nb-select:"+nb)
									if missing {
										sel.Tooltip(nb)
									}
									if rowIconClicked && rowPickerEnabled {
										if rowPickerTarget {
											p.State.CloseIconPicker()
										} else {
											curTint := theme.IconTintNone
											if hasNBIcon {
												curTint = theme.NormalizeIconTint(nbIcon.Tint)
											}
											p.State.OpenNotebookIconPicker(nb, rowIconRect, switcherRowAnchor(row.Bounds()), "switcher", curTint)
										}
									} else if sel.Clicked() {
										if confirming {
											p.State.ConfirmForgetNotebook = ""
										} else {
											choices[ix].OnClick()
										}
									}
									if p.OnForgetNotebook != nil {
										fgID := "nb-forget:" + nb
										if confirming {
											confirmed, cancelled := blockui.InlineConfirm(c, blockui.InlineConfirmOptions{
												ID:           fgID,
												ConfirmLabel: theme.Tr("移除", "Remove"),
												Danger:       true,
											})
											if cancelled {
												p.State.ConfirmForgetNotebook = ""
											} else if confirmed {
												p.State.ConfirmForgetNotebook = ""
												avail.Forget(nb)
												p.OnForgetNotebook(nb)
											}
										} else if rowHover {
											fgBtn := blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
												ID:       fgID,
												Size:     theme.TreeMoreBtnSize,
												IconSize: theme.IconMenuCheck,
												Radius:   theme.RadiusSM,
												Tooltip:  theme.Tr("从列表移除", "Remove from list"),
												Danger:   true,
											})
											if fgBtn.Clicked() {
												p.State.ConfirmForgetNotebook = nb
											}
										}
									}
									if slidePill {
										blockui.SlidingSelectionPill(c, notebookSwitcherSelectionMatch{})
									}
								})
							}
							if missingCount > 0 && p.OnForgetNotebook != nil {
								label := theme.Tr("移除不可用的文件夹", "Remove unavailable folders")
								if missingCount > 1 {
									label = theme.Tr("移除 %d 个不可用的文件夹", "Remove %d unavailable folders")
									label = strings.Replace(label, "%d", strconv.Itoa(missingCount), 1)
								}
								icTrash := icons.Trash
								if blockui.GhostRow(c, "nb-forget-missing", label, icTrash).Clicked() {
									for _, nb := range append([]string(nil), p.Notebooks...) {
										if avail.Missing(nb) {
											avail.Forget(nb)
											p.OnForgetNotebook(nb)
										}
									}
									p.State.ConfirmForgetNotebook = ""
								}
							}
							if len(p.Notebooks) > 0 {
								blockui.MenuDivider(c, pal.MenuSeparator, theme.MenuSeparatorMarginY)
							}
							blockui.MenuRow(c, add, p.State.MenuCursor == len(p.Notebooks))
						})
					})
				})
			})
			var pickerCard ui.Element
			if p.State.IconPickerOpen {
				pickerCard = renderSidebarIconPickerCard(c, p, scrim, vpW, vpH)
			}
			if card.PressedOutside() && (!pickerCard.Valid() || pickerCard.PressedOutside()) {
				p.State.ClosePopups()
			} else if scrim.OverlayShortcut(0, ui.KeyEscape) {
				if p.State.IconPickerOpen {
					p.State.CloseIconPicker()
				} else if p.State.ConfirmForgetNotebook != "" {
					p.State.ConfirmForgetNotebook = ""
				} else {
					p.State.ClosePopups()
				}
			}
			return
		}

		if p.State.ContextOpen {
			menuW := min(float32(236), max(vpW-16, 1))
			targetPath := p.State.ContextPath
			targetDir := p.State.ContextIsDir
			contextPaths := p.State.ContextPaths
			if len(contextPaths) == 0 && targetPath != "" {
				contextPaths = []string{targetPath}
			}
			isBatchMenu := len(contextPaths) > 1
			icOpen := icons.NotePlus
			icReveal := icons.FolderReveal
			icRename := icons.Pencil
			icCopy := icons.Copy
			icMove := icons.ArrowRight
			icTrash := icons.Trash

			trashShortcut := blockui.FormatShortcutDisplay("delete")
			if theme.IsMacOS() {
				trashShortcut = blockui.FormatShortcutDisplay("cmd-backspace")
			}

			var items []blockui.MenuItemSpec
			switch {
			case targetPath == "":
				items = blankTreeMenuItems(p)
			case isBatchMenu:
				rows := p.State.syncFlatRows(p.Entries)
				batchFiles := p.State.visibleSelectedFiles(rows)
				if len(batchFiles) > 0 {
					filesCopy := append([]string(nil), batchFiles...)
					items = append(items,
						blockui.MenuItemSpec{
							ID:       "batch-open-new-tabs",
							Label:    fmt.Sprintf(theme.Tr("在新标签页打开 (%d)", "Open in New Tabs (%d)"), len(filesCopy)),
							Shortcut: blockui.FormatShortcutDisplay("cmd-enter"),
							Icon:     &icOpen,
							OnClick: func() {
								p.State.ClosePopups()
								sidebarOpenNotesInNewTabs(p, filesCopy)
							},
						},
						blockui.MenuItemSpec{Separator: true},
					)
				}
				rootsCopy := append([]string(nil), contextPaths...)
				items = append(items,
					blockui.MenuItemSpec{
						ID:         "tree-move-row",
						Label:      theme.Tr("移动到…", "Move to…"),
						Icon:       &icMove,
						HasSubmenu: true,
						OnClick: func() {
							if !p.State.MoveSubmenuOpen {
								p.State.MoveSubmenuOpen = true
								p.State.MoveCursor = -1
							}
						},
					},
					blockui.MenuItemSpec{Separator: true},
					blockui.MenuItemSpec{
						ID:       "batch-trash",
						Label:    fmt.Sprintf(theme.Tr("移到废纸篓 (%d 项)", "Move %d Items to Trash"), len(rootsCopy)),
						Shortcut: trashShortcut,
						Icon:     &icTrash,
						Danger:   true,
						OnClick: func() {
							p.State.ClosePopups()
							sidebarTrashItems(p, rootsCopy)
						},
					},
				)
			default:
				if !targetDir {
					openNewTabShortcut := theme.Tr("⌥+点击", "⌥+Click")
					if !theme.IsMacOS() {
						openNewTabShortcut = theme.Tr("Alt+点击", "Alt+Click")
					}
					icOpenDefault := icons.LinkOpen
					items = append(items,
						blockui.MenuItemSpec{
							ID:       "open-new-tab",
							Label:    theme.Tr("新标签页", "Open in New Tab"),
							Shortcut: openNewTabShortcut,
							Icon:     &icOpen,
							OnClick: func() {
								p.State.ClosePopups()
								if p.OnOpenNote != nil {
									p.OnOpenNote(targetPath, true)
								}
							},
						},
						blockui.MenuItemSpec{
							ID:    "open-default-app",
							Label: theme.Tr("用默认应用打开", "Open in Default App"),
							Icon:  &icOpenDefault,
							OnClick: func() {
								p.State.ClosePopups()
								if targetPath != "" && mygo.App.IsReady() {
									go func(target string) {
										if err := mygo.Shell.OpenPath(target); err != nil {
											files.LogWarnf("open file in default app failed: path=%s err=%v", target, err)
										}
									}(targetPath)
								}
							},
						},
					)
					if files.IsMarkdown(targetPath) {
						cState := collabBadgeNone
						if p.CollabState != nil {
							cState = p.CollabState(targetPath)
						}
						if cState == collabBadgeNone && p.OnStartCollab != nil {
							icCollab := icons.Collab
							items = append(items, blockui.MenuItemSpec{
								ID:    "tree-collab-start",
								Label: theme.Tr("开启协同", "Start Collaboration"),
								Icon:  &icCollab,
								OnClick: func() {
									p.State.ClosePopups()
									p.OnStartCollab(targetPath)
								},
							})
						} else if cState != collabBadgeNone {
							if p.CollabCanCopyLink != nil && p.CollabCanCopyLink(targetPath) && p.OnCopyCollabLink != nil {
								icCopyLink := icons.LinkCopy
								items = append(items, blockui.MenuItemSpec{
									ID:    "tree-collab-copy",
									Label: theme.Tr("复制协同链接", "Copy Collaboration Link"),
									Icon:  &icCopyLink,
									OnClick: func() {
										p.State.ClosePopups()
										p.OnCopyCollabLink(targetPath)
									},
								})
							}
							if p.OnStopCollab != nil {
								icStop := icons.LinkOff
								stopLabel := theme.Tr("结束协同", "End Sharing")
								if p.CollabIsGuest != nil && p.CollabIsGuest(targetPath) {
									stopLabel = theme.Tr("退出协同", "Leave Collaboration")
								}
								items = append(items, blockui.MenuItemSpec{
									ID:    "tree-collab-stop",
									Label: stopLabel,
									Icon:  &icStop,
									OnClick: func() {
										p.State.ClosePopups()
										p.OnStopCollab(targetPath)
									},
								})
							}
						}
					}
					items = append(items, blockui.MenuItemSpec{Separator: true})
				} else {
					if p.OnNewNoteIn != nil {
						items = append(items, blockui.MenuItemSpec{
							ID:    "tree-new-note-in",
							Label: theme.Tr("新建页面", "New Page"),
							Icon:  &icOpen,
							OnClick: func() {
								p.State.ClosePopups()
								p.OnNewNoteIn(targetPath)
							},
						})
					}
					if p.OnNewFolderIn != nil {
						icFolder := icons.FolderPlus
						items = append(items, blockui.MenuItemSpec{
							ID:    "tree-new-folder-in",
							Label: theme.Tr("新建文件夹", "New Folder"),
							Icon:  &icFolder,
							OnClick: func() {
								p.State.ClosePopups()
								p.OnNewFolderIn(targetPath)
							},
						})
					}
					if hasNestedSubdir(p.Entries, targetPath) {
						expNow := p.State.ExpandedDirs[targetPath]
						if expNow {
							icFold := icons.FoldAll
							items = append(items, blockui.MenuItemSpec{
								ID:    "tree-collapse-subtree",
								Label: theme.Tr("折叠全部子文件夹", "Collapse All Subfolders"),
								Icon:  &icFold,
								OnClick: func() {
									p.State.ClosePopups()
									p.State.SetSubtreeExpanded(p.Entries, targetPath, false)
								},
							})
						} else {
							icUnfold := icons.UnfoldAll
							items = append(items, blockui.MenuItemSpec{
								ID:    "tree-expand-subtree",
								Label: theme.Tr("展开全部子文件夹", "Expand All Subfolders"),
								Icon:  &icUnfold,
								OnClick: func() {
									p.State.ClosePopups()
									p.State.SetSubtreeExpanded(p.Entries, targetPath, true)
								},
							})
						}
					}
					folderShared := p.CollabFolderActive != nil && p.CollabFolderActive(targetPath)
					if folderShared {
						if p.CollabFolderCanCopy != nil && p.CollabFolderCanCopy(targetPath) && p.OnCopyCollabFolderLink != nil {
							icCopyLink := icons.LinkCopy
							items = append(items, blockui.MenuItemSpec{
								ID:    "tree-collab-folder-copy",
								Label: theme.Tr("复制文件夹协同链接", "Copy Folder Link"),
								Icon:  &icCopyLink,
								OnClick: func() {
									p.State.ClosePopups()
									p.OnCopyCollabFolderLink(targetPath)
								},
							})
						}
						if p.OnStopCollabFolder != nil {
							icStop := icons.LinkOff
							items = append(items, blockui.MenuItemSpec{
								ID:    "tree-collab-folder-stop",
								Label: theme.Tr("结束文件夹协同", "End Folder Sharing"),
								Icon:  &icStop,
								OnClick: func() {
									p.State.ClosePopups()
									p.OnStopCollabFolder(targetPath)
								},
							})
						}
					} else {
						if p.OnStartCollabFolder != nil {
							icCollab := icons.Collab
							items = append(items, blockui.MenuItemSpec{
								ID:    "tree-collab-folder-start",
								Label: theme.Tr("开启文件夹协同", "Share Folder"),
								Icon:  &icCollab,
								OnClick: func() {
									p.State.ClosePopups()
									p.OnStartCollabFolder(targetPath)
								},
							})
						}
						if p.CollabDirCount != nil && p.OnStopCollabFolder != nil {
							if count := p.CollabDirCount(targetPath); count > 0 {
								icStop := icons.LinkOff
								items = append(items, blockui.MenuItemSpec{
									ID:    "tree-collab-stop-dir",
									Label: fmt.Sprintf(theme.Tr("结束此文件夹内协同 (%d)", "End Sharing in Folder (%d)"), count),
									Icon:  &icStop,
									OnClick: func() {
										p.State.ClosePopups()
										p.OnStopCollabFolder(targetPath)
									},
								})
							}
						}
					}
					if len(items) > 0 {
						items = append(items, blockui.MenuItemSpec{Separator: true})
					}
				}
				renameShortcut := "↵"
				if !theme.IsMacOS() {
					renameShortcut = "F2"
				}
				items = append(items,
					blockui.MenuItemSpec{
						ID:       "rename",
						Label:    theme.Tr("重命名", "Rename"),
						Shortcut: renameShortcut,
						Icon:     &icRename,
						OnClick: func() {
							p.State.StartRename(targetPath, targetDir)
						},
					},
				)
				if p.State.HasClipboard() {
					pasteDst := targetPath
					if !targetDir {
						pasteDst = filepath.Dir(filepath.Clean(targetPath))
					}
					items = append(items, blockui.MenuItemSpec{
						ID:       "paste",
						Label:    theme.Tr("粘贴", "Paste"),
						Shortcut: blockui.FormatShortcutDisplay("cmd-v"),
						Icon:     &icCopy,
						OnClick: func() {
							clip := append([]string(nil), p.State.ClipboardPaths...)
							cut := p.State.ClipboardCut
							p.State.ClosePopups()
							if cut {
								p.State.ClearClipboard()
								sidebarMoveItems(p, clip, pasteDst)
							} else {
								sidebarCopyItems(p, clip, pasteDst)
							}
						},
					})
				}
				if p.FileIconPack != nil && p.FileIconPack.ContextMenu && p.OnSetFileIcon != nil && sidebarRelPath(p.ActiveNotebook, targetPath) != "" {
					icChangeIcon := icons.Sparkles
					rowBounds := p.State.ContextRowBounds
					iconBounds := p.State.ContextIconBounds
					items = append(items, blockui.MenuItemSpec{
						ID:    "change-icon",
						Label: theme.Tr("更换图标…", "Change Icon…"),
						Icon:  &icChangeIcon,
						OnClick: func() {
							curTint := theme.IconTintNone
							if existing, ok := p.FileIcons[sidebarRelPath(p.ActiveNotebook, targetPath)]; ok {
								curTint = theme.NormalizeIconTint(existing.Tint)
							}
							p.State.OpenIconPicker(targetPath, targetDir, iconBounds, rowBounds, curTint)
						},
					})
				}
				items = append(items,
					blockui.MenuItemSpec{
						ID:         "tree-move-row",
						Label:      theme.Tr("移动到…", "Move to…"),
						Icon:       &icMove,
						HasSubmenu: true,
						OnClick: func() {
							// Hover already opens the cascade; a click must not close it again.
							if !p.State.MoveSubmenuOpen {
								p.State.MoveSubmenuOpen = true
								p.State.MoveCursor = -1
							}
						},
					},
				)
				items = append(items, blockui.MenuItemSpec{Separator: true})
				var pluginItems []blockui.MenuItemSpec
				for _, pm := range p.PluginContextMenu {
					if (targetDir && pm.OnFolder) || (!targetDir && pm.OnNote) {
						pmItem := pm
						spec := blockui.MenuItemSpec{
							ID:    "tree-plugin:" + pmItem.PluginID + "/" + pmItem.ID,
							Label: pmItem.Title,
							OnClick: func() {
								p.State.ClosePopups()
								if p.OnPluginContextMenu != nil {
									p.OnPluginContextMenu(pmItem, targetPath, targetDir)
								}
							},
						}
						if len(pmItem.Icon.StrokePaths) > 0 {
							icSpec := pmItem.Icon
							spec.CustomIcon = func(c *ui.Context, size float32, colors theme.IconColors) {
								pluginui.DrawDuoSpec(c, icSpec, size, colors)
							}
						}
						spec.Hint, spec.HintFlex = pmItem.PluginName, true
						pluginItems = append(pluginItems, spec)
					}
				}
				if len(pluginItems) > 0 {
					items = append(items, blockui.PluginMenuGroup(pluginItems, &p.State.PluginMenuExpanded)...)
					items = append(items, blockui.MenuItemSpec{Separator: true})
				}
				items = append(items,
					blockui.MenuItemSpec{
						ID:    "reveal",
						Label: revealFileLabel(),
						Icon:  &icReveal,
						OnClick: func() {
							p.State.ClosePopups()
							if p.OnRevealItem != nil {
								p.OnRevealItem(targetPath)
							}
						},
					},
					blockui.MenuItemSpec{Separator: true},
					blockui.MenuItemSpec{
						ID:       "trash",
						Label:    theme.Tr("移到废纸篓", "Move to Trash"),
						Shortcut: trashShortcut,
						Icon:     &icTrash,
						Danger:   true,
						OnClick: func() {
							p.State.ClosePopups()
							sidebarTrashItems(p, []string{targetPath})
						},
					},
				)
			}

			estH := blockui.EstimateMenuHeight(items)
			mainSpec := blockui.PlaceAtPoint(p.State.ContextX, p.State.ContextY)
			var mainCard ui.Element
			var mainPl blockui.ResolvedPlacement
			blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
				ID:         "tree-menu-pop",
				Spec:       mainSpec,
				Width:      menuW,
				EstHeight:  estH,
				Inline:     true,
				DisableEsc: true,
			}, func(panel ui.Element, layout blockui.FloatingMenuLayout) {
				mainCard = panel
				mainPl = layout.Placement
				if !p.State.MoveSubmenuOpen {
					blockui.NavigateMenu(c, panel, items, &p.State.MenuCursor)
				}
				panel.Children(func() {
					blockui.Scroll(c).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
						ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
							for i, it := range items {
								it.HoverScope = "sidebar-ctx-main"
								el := blockui.MenuRow(c, it, i == p.State.MenuCursor || it.ID == "tree-move-row" && p.State.MoveSubmenuOpen)
								if it.ID == "tree-move-row" {
									if b := el.Bounds(); b.W > 0 {
										p.State.MoveRowBounds = b
									}
									if !el.Hovered() {
										p.State.MoveHoverHold = false
									} else if !p.State.MoveSubmenuOpen && !p.State.MoveHoverHold {
										p.State.MoveSubmenuOpen = true
										p.State.MoveCursor = -1
									}
								} else if !it.Separator && el.Hovered() && p.State.MoveSubmenuOpen {
									p.State.MoveSubmenuOpen = false
									p.State.MoveCursor = -1
								}
							}
						})
					})
				})
			})

			var subCard ui.Element
			rowRect := p.State.MoveRowBounds
			hasSub := p.State.MoveSubmenuOpen && rowRect.W > 0
			if hasSub {
				outerX, outerW := mainPl.X, menuW
				if mb := mainCard.Bounds(); mb.W > 0 {
					outerX, outerW = mb.X, mb.W
				}
				subAnchor := ui.Rect{X: outerX, Y: rowRect.Y, W: outerW, H: rowRect.H}
				subCard = renderMovePicker(c, p, contextPaths, subAnchor, menuW, vpW, vpH)
			}

			if scrim.OverlayShortcut(0, ui.KeyEscape) {
				if p.State.MoveSubmenuOpen {
					p.State.MoveSubmenuOpen = false
					p.State.MoveHoverHold = true
					p.State.MoveCursor = -1
				} else {
					p.State.ClosePopups()
				}
			} else if mainCard.PressedOutside() && (!hasSub || subCard.PressedOutside()) {
				p.State.ClosePopups()
			}
		}
	})
}

// blankTreeMenuItems lists the context menu for blank sidebar space.
func blankTreeMenuItems(p SidebarProps) []blockui.MenuItemSpec {
	icNote := icons.NotePlus
	icFolder := icons.FolderPlus
	icCopy := icons.Copy
	icFold := icons.FoldAll
	icReveal := icons.FolderReveal
	root := p.ActiveNotebook
	items := []blockui.MenuItemSpec{
		{
			ID:       "blank-new-note",
			Label:    theme.Tr("新建页面", "New Page"),
			Shortcut: blockui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewNote, "cmd-n")),
			Icon:     &icNote,
			OnClick: func() {
				p.State.ClosePopups()
				if p.OnNewNote != nil {
					p.OnNewNote()
				}
			},
		},
		{
			ID:       "blank-new-folder",
			Label:    theme.Tr("新建文件夹", "New Folder"),
			Shortcut: blockui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewFolder, "cmd-shift-n")),
			Icon:     &icFolder,
			OnClick: func() {
				p.State.ClosePopups()
				if p.OnNewFolder != nil {
					p.OnNewFolder()
				}
			},
		},
	}
	if p.State.HasClipboard() && root != "" {
		items = append(items, blockui.MenuItemSpec{
			ID:       "blank-paste",
			Label:    theme.Tr("粘贴到根目录", "Paste into Root"),
			Shortcut: blockui.FormatShortcutDisplay("cmd-v"),
			Icon:     &icCopy,
			OnClick: func() {
				clip := append([]string(nil), p.State.ClipboardPaths...)
				cut := p.State.ClipboardCut
				p.State.ClosePopups()
				if cut {
					p.State.ClearClipboard()
					sidebarMoveItems(p, clip, root)
				} else {
					sidebarCopyItems(p, clip, root)
				}
			},
		})
	}
	if p.State.HasAnyExpandedDir() {
		items = append(items, blockui.MenuItemSpec{
			ID:    "blank-collapse-all",
			Label: theme.Tr("全部折叠", "Collapse All Folders"),
			Icon:  &icFold,
			OnClick: func() {
				p.State.ClosePopups()
				p.State.CollapseAllDirs()
			},
		})
	}
	items = append(items,
		blockui.MenuItemSpec{Separator: true},
		blockui.MenuItemSpec{
			ID:    "blank-reveal",
			Label: revealFileLabel(),
			Icon:  &icReveal,
			OnClick: func() {
				p.State.ClosePopups()
				if p.OnRevealItem != nil && root != "" {
					p.OnRevealItem(root)
				}
			},
		},
	)
	return items
}

func renderTreeFileBadges(c *ui.Context, badges []plugins.ResolvedFileBadge, pal theme.Palette) {
	ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).Shrink(0).Children(func() {
		if len(badges) > 2 {
			rows := make([]blockui.TooltipRow, 0, len(badges)-1)
			for _, b := range badges[1:] {
				detail := strings.TrimSpace(b.Text + " " + b.Tooltip)
				if detail == "" {
					detail = b.BadgeID
				}
				rows = append(rows, blockui.TooltipRow{Trigger: b.PluginID + " · " + detail})
			}
			count := ui.Text(c, "+"+strconv.Itoa(len(rows))).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			blockui.RichTooltip(c, count, blockui.TooltipSpec{Placement: blockui.TooltipAbove, Rows: rows})
			badges = badges[:1]
		}
		for _, b := range badges {
			badge := b
			toneCol := pal.Accent
			switch badge.Tone {
			case "success":
				toneCol = pal.Success
			case "warning":
				toneCol = pal.Warning
			case "danger":
				toneCol = pal.Danger
			}
			ic := pal.TintedIconColors(toneCol)
			chip := ui.Row(c.Key("tree-badge-" + badge.PluginID + "-" + badge.BadgeID)).
				Gap(theme.Space2).AlignItems(ui.Center).Shrink(0)
			if badge.Tooltip != "" {
				blockui.RichTooltip(c, chip, blockui.TooltipSpec{
					Placement: blockui.TooltipAbove,
					Rows:      []blockui.TooltipRow{{Trigger: badge.Tooltip}},
				})
			}
			chip.Children(func() {
				pluginui.DrawDuoSpec(c, badge.Icon, theme.IconInline, ic)
				if badge.Text != "" {
					ui.Text(c, badge.Text).
						Font("monospace").
						FontSize(theme.FontMeta).
						FixedLineHeight(theme.LineMeta).
						FontWeight(theme.WeightMono).
						TextColor(toneCol).
						SingleLine()
				}
			})
		}
	})
}

// sidebarSelectionMatch is the identity the file tree's selection capsule
// shares between rows, so it slides to the newly opened note.
type sidebarSelectionMatch struct{}

type notebookSwitcherSelectionMatch struct{}
