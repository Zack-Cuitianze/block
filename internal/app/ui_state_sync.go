package app

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/model"
	bui "block/internal/ui"
)

const (
	panelWidthSaveDebounce = 200 * time.Millisecond
	maxPersistedNavEntries = 32
	maxPersistedClosedTabs = 16
	maxPersistedRecent     = 48
)

func (w *Workspace) scheduleSavePluginPanelWidth(clamped float32) {
	w.mu.Lock()
	if w.win == nil || bui.IsProbeEnabled() {
		w.hasPendingPluginW = false
		w.state.PluginPanelWidth = clamped
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			st.PluginPanelWidth = clamped
		})
		return
	}
	w.pendingPluginWidth = clamped
	w.hasPendingPluginW = true
	if w.pluginWidthTimer != nil {
		w.pluginWidthTimer.Reset(panelWidthSaveDebounce)
		w.mu.Unlock()
		return
	}
	w.pluginWidthTimer = time.AfterFunc(panelWidthSaveDebounce, func() {
		w.flushPendingPluginPanelWidth()
	})
	w.mu.Unlock()
}

func (w *Workspace) flushPendingPluginPanelWidth() {
	w.mu.Lock()
	if w.pluginWidthTimer != nil {
		w.pluginWidthTimer.Stop()
		w.pluginWidthTimer = nil
	}
	if !w.hasPendingPluginW {
		w.mu.Unlock()
		return
	}
	clamped := w.pendingPluginWidth
	w.hasPendingPluginW = false
	w.state.PluginPanelWidth = clamped
	w.mu.Unlock()
	w.enqueueStateUpdate(func(st *model.AppState) {
		st.PluginPanelWidth = clamped
	}, false)
}

func (w *Workspace) scheduleSaveFeedbackPanelWidth(clamped float32) {
	w.mu.Lock()
	if w.win == nil || bui.IsProbeEnabled() {
		w.hasPendingFeedbackW = false
		w.state.FeedbackPanelWidth = clamped
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			st.FeedbackPanelWidth = clamped
		})
		return
	}
	w.pendingFeedbackWidth = clamped
	w.hasPendingFeedbackW = true
	if w.feedbackWidthTimer != nil {
		w.feedbackWidthTimer.Reset(panelWidthSaveDebounce)
		w.mu.Unlock()
		return
	}
	w.feedbackWidthTimer = time.AfterFunc(panelWidthSaveDebounce, func() {
		w.flushPendingFeedbackPanelWidth()
	})
	w.mu.Unlock()
}

func (w *Workspace) flushPendingFeedbackPanelWidth() {
	w.mu.Lock()
	if w.feedbackWidthTimer != nil {
		w.feedbackWidthTimer.Stop()
		w.feedbackWidthTimer = nil
	}
	if !w.hasPendingFeedbackW {
		w.mu.Unlock()
		return
	}
	clamped := w.pendingFeedbackWidth
	w.hasPendingFeedbackW = false
	w.state.FeedbackPanelWidth = clamped
	w.mu.Unlock()
	w.enqueueStateUpdate(func(st *model.AppState) {
		st.FeedbackPanelWidth = clamped
	}, false)
}

func (w *Workspace) scheduleSaveAIPanelWidth(clamped float32) {
	clamped = ClampChatWidth(clamped)
	w.mu.Lock()
	if w.win == nil || bui.IsProbeEnabled() {
		w.hasPendingAIW = false
		v := clamped
		w.state.AIPanelWidth = &v
		w.mu.Unlock()
		w.enqueueStateUpdate(func(st *model.AppState) {
			vv := clamped
			st.AIPanelWidth = &vv
		}, true)
		return
	}
	w.pendingAIWidth = clamped
	w.hasPendingAIW = true
	if w.aiWidthTimer != nil {
		w.aiWidthTimer.Reset(panelWidthSaveDebounce)
		w.mu.Unlock()
		return
	}
	w.aiWidthTimer = time.AfterFunc(panelWidthSaveDebounce, func() {
		w.flushPendingAIPanelWidth()
	})
	w.mu.Unlock()
}

func (w *Workspace) flushPendingAIPanelWidth() {
	w.mu.Lock()
	if w.aiWidthTimer != nil {
		w.aiWidthTimer.Stop()
		w.aiWidthTimer = nil
	}
	if !w.hasPendingAIW {
		w.mu.Unlock()
		return
	}
	clamped := w.pendingAIWidth
	w.hasPendingAIW = false
	v := clamped
	w.state.AIPanelWidth = &v
	w.mu.Unlock()
	w.enqueueStateUpdate(func(st *model.AppState) {
		vv := clamped
		st.AIPanelWidth = &vv
	}, false)
}

func (w *Workspace) flushPendingPanelWidths() {
	w.flushPendingSidebarWidth()
	w.flushPendingAIPanelWidth()
	w.flushPendingPluginPanelWidth()
	w.flushPendingFeedbackPanelWidth()
}

// applySyncedStateLocked merges a disk-synced AppState into w.state without
// clobbering transient in-memory draft tabs or pending debounced widths/bounds.
func (w *Workspace) applySyncedStateLocked(next model.AppState, keepDraftTabs bool) {
	prev := w.state
	if keepDraftTabs && len(w.draftTabs) > 0 && filepath.Clean(prev.Folder) == filepath.Clean(next.Folder) {
		mergedTabs := append([]string(nil), next.OpenTabs...)
		for i, t := range prev.OpenTabs {
			if !w.draftTabs[t] || slices.Contains(mergedTabs, t) {
				continue
			}
			pos := min(i, len(mergedTabs))
			mergedTabs = slices.Insert(mergedTabs, pos, t)
		}
		next.OpenTabs = mergedTabs
		if w.draftTabs[prev.ActiveTab] && slices.Contains(mergedTabs, prev.ActiveTab) {
			next.ActiveTab = prev.ActiveTab
		}
	}
	if w.hasPendingSidebarW {
		v := w.pendingSidebarWidth
		next.SidebarWidth = &v
	}
	if w.hasPendingAIW {
		v := w.pendingAIWidth
		next.AIPanelWidth = &v
	}
	if w.hasPendingPluginW {
		next.PluginPanelWidth = w.pendingPluginWidth
	}
	if w.hasPendingFeedbackW {
		next.FeedbackPanelWidth = w.pendingFeedbackWidth
	}
	if w.mainBoundsTimer != nil && prev.MainWindowBounds != nil {
		cp := *prev.MainWindowBounds
		if cp.DisplayID != nil {
			did := *cp.DisplayID
			cp.DisplayID = &did
		}
		next.MainWindowBounds = &cp
	}
	w.state = next
}

func (w *Workspace) videoPrefs() (volume float64, hasVolume bool, muted bool, rate float64, fill bool) {
	w.mu.RLock()
	st := w.state
	w.mu.RUnlock()
	if st.VideoVolume != nil {
		volume = float64(*st.VideoVolume)
		hasVolume = true
	}
	muted = st.VideoMuted
	if st.VideoRate > 0 {
		rate = float64(st.VideoRate)
	}
	fill = st.VideoFill
	return volume, hasVolume, muted, rate, fill
}

func (w *Workspace) saveVideoPrefs(volume float64, muted bool, rate float64, fill bool) {
	v := float32(min(max(volume, 0), 1))
	r := float32(rate)
	if r < 0.25 || r > 4.0 {
		r = 0
	}
	w.mu.Lock()
	volCopy := v
	w.state.VideoVolume = &volCopy
	w.state.VideoMuted = muted
	w.state.VideoRate = r
	w.state.VideoFill = fill
	w.mu.Unlock()
	w.updateStateAsync(func(st *model.AppState) {
		vc := v
		st.VideoVolume = &vc
		st.VideoMuted = muted
		st.VideoRate = r
		st.VideoFill = fill
	})
}

func (w *Workspace) bindSurfaceCallbacks(surf *TabSurface) {
	if surf == nil {
		return
	}
	surf.OnRedraw = w.RequestRedraw
	surf.OnNotify = w.notify
	surf.OnOpenSiblingVideo = w.openSiblingVideo
	surf.OnFormatCopy = w.saveFormattedCopy
	surf.OnConvertWorkbook = w.saveConvertedOffice
	surf.OnConvertOffice = w.saveConvertedOffice
	surf.GetVideoPrefs = w.videoPrefs
	surf.OnVideoPrefsChanged = w.saveVideoPrefs
}

func (w *Workspace) flushAllActiveSessionViewStates() {
	w.mu.RLock()
	sessions := make([]*editor.Session, 0, len(w.sessions))
	for _, sess := range w.sessions {
		if sess != nil {
			sessions = append(sessions, sess)
		}
	}
	w.mu.RUnlock()
	for _, sess := range sessions {
		sess.FlushViewState()
	}
}

func (w *Workspace) persistAllActiveSurfaceStates() {
	w.mu.RLock()
	surfs := make([]*TabSurface, 0, len(w.surfaces))
	for _, sf := range w.surfaces {
		if sf != nil {
			surfs = append(surfs, sf)
		}
	}
	w.mu.RUnlock()
	for _, sf := range surfs {
		sf.persistViewState()
	}
}

// FlushVideoProgress saves the active video player's playback position (if any)
// and waits for any background video-progress.json writes to finish.
func (w *Workspace) FlushVideoProgress() {
	if w != nil && w.videoSurf != nil {
		w.videoSurf.saveVideoProgress()
	}
	FlushVideoProgress()
}

func filterExistingRegularPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" || isDraftTabPath(p) {
			continue
		}
		clean := filepath.Clean(p)
		if _, dup := seen[clean]; dup {
			continue
		}
		if info, err := os.Stat(clean); err == nil && info.Mode().IsRegular() {
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
	}
	return out
}

func (w *Workspace) persistSidebarUIState() {
	w.mu.RLock()
	folder := strings.TrimSpace(w.state.Folder)
	if folder == "" {
		w.mu.RUnlock()
		return
	}
	expanded := make([]string, 0, len(w.sidebarUI.ExpandedDirs))
	for dir, on := range w.sidebarUI.ExpandedDirs {
		if on && strings.TrimSpace(dir) != "" {
			expanded = append(expanded, filepath.Clean(dir))
		}
	}
	sort.Strings(expanded)
	scrollY := max(w.sidebarUI.treeScroll.Y, 0)
	if w.sidebarUI.hasRestoreScroll {
		scrollY = max(w.sidebarUI.restoreScrollY, 0)
	}
	recentMoves := append([]string(nil), w.sidebarUI.RecentMoveDirs...)
	w.mu.RUnlock()

	files.UpdateNotebookUIState(folder, func(nb *files.NotebookUIState) {
		nb.ExpandedDirs = expanded
		nb.TreeScrollY = scrollY
		nb.RecentMoveDirs = recentMoves
	})
}

// Keep the notebook's navigation cursor and closed tabs in the same
// snapshot as its open tabs, including during a notebook switch.
func (w *Workspace) snapshotNotebookHistoryLocked() func(*files.NotebookUIState) {
	entries, cursor := w.nav.Snapshot(maxPersistedNavEntries)
	closedEntries := w.closed.Snapshot(maxPersistedClosedTabs)
	closed := make([]files.ClosedTabState, 0, len(closedEntries))
	for _, c := range closedEntries {
		if !isDraftTabPath(c.Path) {
			closed = append(closed, files.ClosedTabState{Path: c.Path, Index: c.Index})
		}
	}
	return func(nb *files.NotebookUIState) {
		nb.NavEntries = entries
		nb.NavCursor = cursor
		nb.ClosedTabs = closed
	}
}

func (w *Workspace) persistNotebookNavAndClosed() {
	w.mu.RLock()
	folder := w.state.Folder
	history := w.snapshotNotebookHistoryLocked()
	w.mu.RUnlock()
	files.UpdateNotebookUIState(folder, history)
}

func persistableTabs(tabs []string, active string) ([]string, string) {
	saved := make([]string, 0, len(tabs))
	for _, t := range tabs {
		if !isDraftTabPath(t) {
			saved = append(saved, t)
		}
	}
	if isDraftTabPath(active) {
		active = ""
		if len(saved) > 0 {
			active = saved[len(saved)-1]
		}
	}
	return saved, active
}

func (w *Workspace) persistNotebookUIStateSnapshot(folder string) {
	if strings.TrimSpace(folder) == "" {
		return
	}
	w.mu.RLock()
	expanded := make([]string, 0, len(w.sidebarUI.ExpandedDirs))
	for dir, on := range w.sidebarUI.ExpandedDirs {
		if on && strings.TrimSpace(dir) != "" {
			expanded = append(expanded, filepath.Clean(dir))
		}
	}
	sort.Strings(expanded)
	scrollY := max(w.sidebarUI.treeScroll.Y, 0)
	if w.sidebarUI.hasRestoreScroll {
		scrollY = max(w.sidebarUI.restoreScrollY, 0)
	}
	recentMoves := append([]string(nil), w.sidebarUI.RecentMoveDirs...)
	tabs, active := persistableTabs(w.state.OpenTabs, w.state.ActiveTab)
	history := w.snapshotNotebookHistoryLocked()
	w.mu.RUnlock()

	files.UpdateNotebookUIState(folder, func(nb *files.NotebookUIState) {
		nb.ExpandedDirs = expanded
		nb.TreeScrollY = scrollY
		nb.RecentMoveDirs = recentMoves
		nb.OpenTabs = tabs
		nb.ActiveTab = active
		history(nb)
	})
}

func (w *Workspace) persistRecentNotes() {
	w.mu.RLock()
	cands := w.recentNotes.CandidatesDesc()
	w.mu.RUnlock()
	out := make([]string, 0, min(len(cands), maxPersistedRecent))
	for _, p := range cands {
		if isDraftTabPath(p) {
			continue
		}
		out = append(out, p)
		if len(out) >= maxPersistedRecent {
			break
		}
	}
	files.SetRecentNotes(out)
}

func (w *Workspace) restoreGlobalRecentNotes() {
	saved := filterExistingRegularPaths(files.GetRecentNotes())
	if len(saved) == 0 {
		return
	}
	w.mu.Lock()
	w.recentNotes.Restore(saved)
	w.mu.Unlock()
}

func (w *Workspace) restoreNotebookTabs(folder string) ([]string, string) {
	if strings.TrimSpace(folder) == "" {
		return nil, ""
	}
	nb := files.GetNotebookUIState(folder)
	tabs := filterExistingRegularPaths(nb.OpenTabs)
	if len(tabs) == 0 {
		return nil, ""
	}
	active := ""
	if strings.TrimSpace(nb.ActiveTab) != "" {
		cleanActive := filepath.Clean(nb.ActiveTab)
		if slices.Contains(tabs, cleanActive) {
			active = cleanActive
		}
	}
	if active == "" {
		active = tabs[0]
	}
	return tabs, active
}

// restoreNotebookUIState loads persisted sidebar expansion, scroll position,
// recent move dirs, navigation history, and closed tab stack for folder.
func (w *Workspace) restoreNotebookUIState(folder string) {
	if strings.TrimSpace(folder) == "" {
		return
	}
	nb := files.GetNotebookUIState(folder)
	cleanRoot := filepath.Clean(folder)
	sepPrefix := cleanRoot + string(filepath.Separator)

	var validExpanded []string
	for _, dir := range nb.ExpandedDirs {
		cd := filepath.Clean(dir)
		if cd == cleanRoot || strings.HasPrefix(cd, sepPrefix) {
			if info, err := os.Stat(cd); err == nil && info.IsDir() {
				validExpanded = append(validExpanded, cd)
			}
		}
	}
	var validMoves []string
	for _, dir := range nb.RecentMoveDirs {
		cd := filepath.Clean(dir)
		if info, err := os.Stat(cd); err == nil && info.IsDir() {
			validMoves = append(validMoves, cd)
		}
	}

	// Share confirmed files across both histories, but retry failed lookups.
	regularFiles := make(map[string]bool, len(nb.NavEntries)+len(nb.ClosedTabs))
	isRegularFile := func(path string) bool {
		if regularFiles[path] {
			return true
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		regularFiles[path] = true
		return true
	}
	var validNav []string
	navCursor := nb.NavCursor
	for i, p := range nb.NavEntries {
		cp := filepath.Clean(p)
		if isRegularFile(cp) {
			validNav = append(validNav, cp)
		} else if i <= navCursor {
			navCursor--
		}
	}
	var validClosed []ClosedTabEntry
	for _, ct := range nb.ClosedTabs {
		cp := filepath.Clean(ct.Path)
		if isRegularFile(cp) {
			validClosed = append(validClosed, ClosedTabEntry{Path: cp, Index: ct.Index})
		}
	}

	w.mu.Lock()
	clear(w.sidebarUI.ExpandedDirs)
	for _, dir := range validExpanded {
		w.sidebarUI.ExpandedDirs[dir] = true
	}
	w.sidebarUI.RecentMoveDirs = validMoves
	if nb.TreeScrollY > 0 {
		w.sidebarUI.restoreScrollY = nb.TreeScrollY
		w.sidebarUI.hasRestoreScroll = true
		w.sidebarUI.lastSavedTreeScrollY = nb.TreeScrollY
	} else {
		w.sidebarUI.treeScroll.Y = 0
		w.sidebarUI.restoreScrollY = 0
		w.sidebarUI.hasRestoreScroll = false
		w.sidebarUI.lastSavedTreeScrollY = 0
	}
	w.nav.Restore(validNav, navCursor)
	w.closed.Restore(validClosed)
	w.mu.Unlock()
}

// FlushBackgroundState flushes non-destructive workspace, modal, export, video,
// and UI state caches to disk (safe for window hide / close-to-tray).
func (w *Workspace) FlushBackgroundState() {
	if w == nil {
		return
	}
	w.flushAllActiveSessionViewStates()
	w.persistAllActiveSurfaceStates()
	w.persistSidebarUIState()
	w.persistNotebookNavAndClosed()
	w.persistRecentNotes()
	w.FlushVideoProgress()
	if w.searchWin != nil {
		w.searchWin.Flush()
	}
	if w.exportCtrl != nil {
		w.exportCtrl.Flush()
	}
	w.FlushWindowBounds()
	w.FlushPendingState()
	if err := files.FlushUIState(); err != nil {
		files.LogWarnf("flush ui-state failed: %v", err)
	}
}
