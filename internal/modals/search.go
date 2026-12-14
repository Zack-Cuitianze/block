package modals

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	internalui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	searchDialogDefaultW float32 = 960
	searchDialogDefaultH float32 = 640
	searchDialogMinW     float32 = 540
	searchDialogMinH     float32 = 360
	searchDialogMargin   float32 = theme.Space24
	searchWindowWidth    float32 = 960
	searchWindowHeight   float32 = 640
	searchWindowMinWidth float32 = 540
	searchWindowMinH     float32 = 380
	searchEmptyHeight    float32 = 280
	searchModalRadius    float32 = 12
	searchHeaderHeight   float32 = 52
	searchScopeMenuW     float32 = 236
	searchScopeMenuH     float32 = 304
	searchResizeEdgeHit  float32 = 6
	searchResizeCorner   float32 = 12
	searchMaxHits                = 50
	searchHotkeyWindow           = 250 * time.Millisecond
	searchInputDebounce          = 30 * time.Millisecond
	searchBoundsDebounce         = 250 * time.Millisecond
	searchQueryRetention         = 5 * time.Minute
)

var (
	searchTriggerStart = time.Now()
	lastSearchTrigger  atomic.Int64
	searchNow          = time.Now
)

func searchNowMS() int64 {
	return time.Since(searchTriggerStart).Milliseconds() + 1000
}

// RecordSearchTriggered updates the search trigger timestamp so an immediate
// duplicate OS hotkey echo can be suppressed.
func RecordSearchTriggered() {
	lastSearchTrigger.Store(searchNowMS())
}

// MarkSearchTriggered enforces the 250ms debounce window between global search triggers.
func MarkSearchTriggered() bool {
	now := searchNowMS()
	prev := lastSearchTrigger.Swap(now)
	return now-prev >= int64(searchHotkeyWindow/time.Millisecond)
}

type searchHitMeta struct {
	titleMatch   bool
	titleMarks   [][2]int
	snippetMarks [][2]int
	folderMarks  [][2]int
	count        int
	folder       string
}

type searchPaletteState struct {
	ignoredDirs       map[string]struct{}
	folders           []string
	scopeFolder       string // "" = All Folders
	scopeMenuOpen     bool
	scopeCursor       int
	revealScopeCursor bool
	scopeScroll       ui.ScrollState
	resultsScroll     ui.ScrollState
	previewScroll     ui.ScrollState
	preview           searchPreview
	previewCache      *searchPreviewLRU
	previewGen        atomic.Uint64
	previewMu         sync.Mutex
	previewCancel     context.CancelFunc
	prefetchCancel    context.CancelFunc
	indexRefreshDirty atomic.Bool
	revealSelected    bool
	hitMeta           []searchHitMeta
	listWidth         float32
	listResizing      bool
	listWidthDirty    bool
	closedAt          time.Time

	searchGen       atomic.Uint64
	searchInFlight  atomic.Bool
	appliedGen      uint64
	rowRenderGen    uint64
	appliedQuery    string
	appliedScope    string
	appliedIndexVer uint64
	asyncMu         sync.Mutex
	asyncPending    bool
	asyncGen        uint64
	asyncQuery      string
	asyncHits       []model.SearchHit
	asyncMeta       []searchHitMeta
	asyncErr        string
	cancelFn        context.CancelFunc
	debounceTimer   *time.Timer
}

func (st *searchPaletteState) cancelSearch() {
	st.searchInFlight.Store(false)
	st.asyncMu.Lock()
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	cancel := st.cancelFn
	st.cancelFn = nil
	st.asyncMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (st *searchPaletteState) scheduleAsyncSearch(
	gen uint64,
	query string,
	delay time.Duration,
	runFn func(context.Context) ([]model.SearchHit, []searchHitMeta, string),
	onDone func(),
) {
	ctx, cancel := context.WithCancel(context.Background())
	normQ := strings.TrimSpace(query)

	st.asyncMu.Lock()
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	prevCancel := st.cancelFn
	st.cancelFn = cancel
	st.asyncPending = false
	st.asyncQuery = ""
	st.asyncHits = nil
	st.asyncMeta = nil
	st.asyncErr = ""
	st.searchInFlight.Store(true)

	execFn := func() {
		defer cancel()
		if ctx.Err() != nil || st.searchGen.Load() != gen {
			return
		}
		hits, meta, errMsg := runFn(ctx)
		if ctx.Err() != nil {
			return
		}
		st.searchInFlight.Store(false)
		if st.storeAsyncResult(gen, normQ, hits, meta, errMsg) && onDone != nil {
			onDone()
		}
	}

	if delay <= 0 {
		st.asyncMu.Unlock()
		if prevCancel != nil {
			prevCancel()
		}
		go execFn()
		return
	}
	st.debounceTimer = time.AfterFunc(delay, execFn)
	st.asyncMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}
}

func (st *searchPaletteState) clearAsync() {
	st.asyncMu.Lock()
	st.asyncPending = false
	st.asyncQuery = ""
	st.asyncHits = nil
	st.asyncMeta = nil
	st.asyncErr = ""
	st.asyncMu.Unlock()
}

func (st *searchPaletteState) storeAsyncResult(gen uint64, query string, hits []model.SearchHit, meta []searchHitMeta, errMsg string) bool {
	if st.searchGen.Load() != gen {
		return false
	}
	st.asyncMu.Lock()
	defer st.asyncMu.Unlock()
	if st.searchGen.Load() != gen {
		return false
	}
	st.asyncPending = true
	st.asyncGen = gen
	st.asyncQuery = query
	st.asyncHits = hits
	st.asyncMeta = meta
	st.asyncErr = errMsg
	return true
}

func (st *searchPaletteState) consumeAsyncResult(hits *[]model.SearchHit, selected *int, errMsg *string) {
	st.asyncMu.Lock()
	if !st.asyncPending || st.asyncGen != st.searchGen.Load() {
		st.asyncMu.Unlock()
		return
	}
	resGen := st.asyncGen
	resQuery := st.asyncQuery
	resHits := st.asyncHits
	resMeta := st.asyncMeta
	resErr := st.asyncErr
	st.asyncPending = false
	st.asyncQuery = ""
	st.asyncHits = nil
	st.asyncMeta = nil
	st.asyncErr = ""
	st.asyncMu.Unlock()

	st.applySearchHits(resGen, resQuery, resHits, resMeta, resErr, hits, selected, errMsg)
}

func (st *searchPaletteState) markClosed(now time.Time) {
	st.closedAt = now
}

func (st *searchPaletteState) queryExpired(now time.Time) bool {
	return !st.closedAt.IsZero() && now.Sub(st.closedAt) >= searchQueryRetention
}

func searchHitsSame(a, b []model.SearchHit) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Path != b[i].Path || a[i].Line != b[i].Line || a[i].Title != b[i].Title || a[i].Snippet != b[i].Snippet || a[i].TitleMatch != b[i].TitleMatch {
			return false
		}
	}
	return true
}

func (st *searchPaletteState) applySearchHits(
	gen uint64,
	normQuery string,
	resHits []model.SearchHit,
	resMeta []searchHitMeta,
	resErr string,
	hits *[]model.SearchHit,
	selected *int,
	errMsg *string,
) {
	prevQuery := st.appliedQuery
	sameHits := prevQuery == normQuery && searchHitsSame(*hits, resHits)
	prevPath := ""
	if prevQuery != "" && prevQuery == normQuery && *selected >= 0 && *selected < len(*hits) {
		prevPath = (*hits)[*selected].Path
	}
	st.appliedGen = gen
	st.appliedQuery = normQuery
	st.appliedScope = st.scopeFolder
	st.appliedIndexVer = files.SearchIndexVersion()
	if !sameHits {
		st.rowRenderGen++
	}
	*hits = resHits
	st.hitMeta = resMeta
	*errMsg = resErr
	nextSel := 0
	if prevPath != "" {
		for i, h := range resHits {
			if cleanPathEqual(h.Path, prevPath) {
				nextSel = i
				break
			}
		}
	}
	*selected = nextSel
	if nextSel == 0 && !sameHits {
		st.resultsScroll.Y = 0
	}
}

func (st *searchPaletteState) isResultFresh(query string) bool {
	return st.appliedGen == st.searchGen.Load() && st.appliedQuery == strings.TrimSpace(query)
}

// searchPassthroughActions 是搜索框开着时也要照常生效的 App 快捷键：
// 弹窗会挂起外面登记的快捷键，所以由搜索框自己接住，先收起再交给工作区执行。
var searchPassthroughActions = []string{"settings", "toggle_sidebar", "new_note", "new_tab", "toggle_ai", "find", "quick_note"}

func (m *Manager) handleSearchAppShortcuts(backdrop ui.Element) {
	st := m.currentState()
	match := func(spec string) bool {
		mods, key, ok := internalui.ParseShortcut(spec)
		return ok && backdrop.OverlayShortcut(mods, key)
	}
	// 再按一次搜索快捷键就收起，和 Spotlight 一样。
	if match(EffectiveShortcut(st, "search")) {
		m.CloseSearch()
		return
	}
	if m.SearchShortcutFn == nil {
		return
	}
	run := func(action string) {
		m.CloseSearch()
		m.SearchShortcutFn(action)
	}
	for _, action := range searchPassthroughActions {
		spec := EffectiveShortcut(st, action)
		switch action {
		case "settings":
			spec = internalui.SettingsShortcut
		case "new_tab":
			spec = "cmd-t"
		}
		if spec != "" && match(spec) {
			run(action)
			return
		}
	}
	if backdrop.OverlayShortcut(ui.Cmd, ui.KeyBackslash) {
		run("toggle_sidebar")
		return
	}
	for n := 1; n <= 9; n++ {
		if backdrop.OverlayShortcut(ui.Cmd, ui.Key0+ui.Key(n)) {
			run("tab_" + strconv.Itoa(n))
			return
		}
	}
}

// SetOpenFromSearchFn sets the workspace action for opening a selected hit.
func (m *Manager) SetOpenFromSearchFn(fn func(model.SearchHit)) { m.onOpenSearchHit = fn }

func (m *Manager) searchState() *searchPaletteState { return &m.searchPalette }

// OpenSearch opens the global search palette in the main workspace.
func (m *Manager) OpenSearch(allNotebooks bool) {
	m.CloseQuickOpen()
	RecordSearchTriggered()
	if m.settingsOpen && !m.IsRecordingShortcut() {
		m.CloseSettings()
	}

	st := m.searchState()
	folders := m.notebookFolders()
	if m.searchOpen {
		before := st.scopeFolder
		st.syncFolders(folders)
		if allNotebooks {
			st.resetScopeAll()
		} else if st.scopeFolder != "" && !containsCleanPath(folders, st.scopeFolder) {
			st.scopeFolder = ""
		}
		m.searchAllNB = st.scopeFolder == ""
		if strings.TrimSpace(m.searchQuery) != "" && !cleanPathEqual(before, st.scopeFolder) {
			m.runSearch()
		}
		if m.searchQuery != "" {
			m.searchInputHandle.SelectAll()
		} else {
			m.searchInputHandle.Focus()
		}
		m.requestRedraw()
		return
	}

	expired := st.queryExpired(searchNow())
	if expired {
		m.searchQuery = ""
		m.searchLastQuery = ""
		m.searchHits = nil
		m.searchSelected = 0
		m.searchErr = ""
		st.hitMeta = nil
		st.resultsScroll.Y = 0
		st.closePreview()
	}

	keepQuery := !expired && m.searchQuery != ""
	prevScope := st.scopeFolder
	foldersChanged := st.syncFolders(folders)
	ignoredChanged := st.syncIgnoredDirs(searchIgnoredDirs(m.host))
	active := m.searchActiveNotebookPath()
	if allNotebooks {
		st.scopeFolder = ""
	} else if keepQuery && (st.scopeFolder == "" || containsCleanPath(folders, st.scopeFolder)) {
		if st.scopeFolder != "" {
			st.scopeFolder = findCleanPath(folders, st.scopeFolder)
		}
	} else if active == "" || !containsCleanPath(folders, active) {
		st.scopeFolder = ""
	} else {
		st.scopeFolder = findCleanPath(folders, active)
	}
	m.searchAllNB = st.scopeFolder == ""
	st.scopeMenuOpen = false
	st.scopeCursor = 0
	st.revealScopeCursor = false
	if !keepQuery {
		st.resultsScroll.Y = 0
		m.searchSelected = 0
	} else if m.searchSelected < 0 || m.searchSelected >= len(m.searchHits) {
		m.searchSelected = 0
	}

	m.searchOpen = true
	m.searchErr = ""
	m.searchDialogResizing = false
	m.searchDialogDirty = false
	if saved := m.currentState().SearchDialogSize; saved != nil &&
		isFiniteFloat32(saved.Width, saved.Height) && saved.Width > 0 && saved.Height > 0 {
		m.searchDialogW = saved.Width
		m.searchDialogH = saved.Height
	} else {
		m.searchDialogW = 0
		m.searchDialogH = 0
	}
	normQ := strings.TrimSpace(m.searchQuery)
	canReuse := keepQuery &&
		normQ != "" &&
		!foldersChanged &&
		!ignoredChanged &&
		cleanPathEqual(prevScope, st.scopeFolder) &&
		cleanPathEqual(st.appliedScope, st.scopeFolder) &&
		st.appliedQuery == normQ &&
		st.appliedIndexVer == files.SearchIndexVersion() &&
		st.appliedGen > 0 &&
		!testing.Testing() &&
		!internalui.IsProbeEnabled() &&
		m.SearchFn == nil
	if canReuse {
		// Retain cached hits, scroll position, and warm preview in 0ms; background
		// stale-check refreshes only if disk files actually changed externally.
		st.appliedGen = st.searchGen.Load()
		st.indexRefreshDirty.Store(false)
	} else if normQ != "" {
		m.runSearch()
	} else {
		gen := st.searchGen.Add(1)
		st.appliedGen = gen
		st.appliedQuery = ""
		st.appliedScope = st.scopeFolder
		st.clearAsync()
		m.searchHits = nil
		st.hitMeta = nil
	}
	if !testing.Testing() && !internalui.IsProbeEnabled() && len(folders) > 0 {
		files.RefreshSearchIndexIfStaleAsync(folders, m.searchScanOptions(), func() {
			st.indexRefreshDirty.Store(true)
			m.requestRedraw()
		})
	}
	if keepQuery {
		m.searchInputHandle.SelectAll()
	} else {
		m.searchInputHandle.Focus()
	}
	m.requestRedraw()
}

// CloseSearch closes the global search palette.
func (m *Manager) CloseSearch() {
	if !m.searchOpen {
		return
	}
	if m.searchDialogDirty {
		m.persistSearchDialogSize()
	}
	m.searchDialogResizing = false
	st := m.searchState()
	if st.listWidthDirty && st.listWidth > 0 {
		st.listWidthDirty = false
		m.persistSearchListWidth(st.listWidth)
	}
	st.listResizing = false
	st.scopeMenuOpen = false
	st.markClosed(searchNow())
	st.cancelPreviewWork()
	if st.preview.doc != nil {
		st.preview.doc.PauseAllVideos()
	}
	if st.searchInFlight.Swap(false) {
		st.searchGen.Add(1)
	}
	st.cancelSearch()
	st.clearAsync()
	m.searchOpen = false
	m.requestRedraw()
}

func (m *Manager) persistSearchListWidth(w float32) {
	if !isFiniteFloat32(w) || w <= 0 {
		return
	}
	clamped := min(max(w, searchListMinWidth), searchListMaxWidth)
	m.mutateState(func(st *model.AppState) {
		v := clamped
		st.SearchListWidth = &v
	})
}

func (st *searchPaletteState) syncListWidth(saved *float32) {
	if st.listResizing || st.listWidthDirty {
		return
	}
	if saved != nil && isFiniteFloat32(*saved) && *saved > 0 {
		st.listWidth = min(max(*saved, searchListMinWidth), searchListMaxWidth)
	} else {
		st.listWidth = searchListDefaultWidth
	}
}

func resolveSearchListWidth(cardW, desiredW float32) (displayW, minW, maxW float32) {
	minW = searchListMinWidth
	maxW = min(searchListMaxWidth, max(minW, cardW-searchPreviewMinWidth))
	if !isFiniteFloat32(desiredW) || desiredW <= 0 {
		desiredW = searchListDefaultWidth
	}
	displayW = min(max(desiredW, minW), maxW)
	return displayW, minW, maxW
}

func (m *Manager) persistSearchDialogSize() {
	m.searchDialogDirty = false
	w, h := m.searchDialogW, m.searchDialogH
	m.mutateState(func(st *model.AppState) {
		if w > 0 && h > 0 && isFiniteFloat32(w, h) {
			st.SearchDialogSize = &model.SavedModalSize{Width: w, Height: h}
		} else {
			st.SearchDialogSize = nil
		}
	})
}

func resolveSearchDialogSize(vpW, vpH, savedW, savedH float32) (cardW, cardH, minW, minH, maxW, maxH float32) {
	maxW = searchDialogDefaultW
	if vpW > 0 {
		maxW = max(vpW-searchDialogMargin*2, 320)
	}
	maxH = searchDialogDefaultH
	if vpH > 0 {
		maxH = max(vpH-searchDialogMargin*2, 260)
	}
	minW = min(searchDialogMinW, maxW)
	minH = min(searchDialogMinH, maxH)

	defW := searchDialogDefaultW
	defH := searchDialogDefaultH
	if vpW > 0 {
		defW = min(max(vpW*0.72, minW), min(searchDialogDefaultW, maxW))
	}
	if vpH > 0 {
		defH = min(max(vpH*0.72, minH), min(searchDialogDefaultH, maxH))
	}

	if savedW > 0 && savedH > 0 && isFiniteFloat32(savedW, savedH) {
		cardW = min(max(savedW, minW), maxW)
		cardH = min(max(savedH, minH), maxH)
		return cardW, cardH, minW, minH, maxW, maxH
	}
	return defW, defH, minW, minH, maxW, maxH
}

// IsSearchOpen reports whether the global search modal is open.
func (m *Manager) IsSearchOpen() bool {
	return m.searchOpen
}

// ResetSearchScopeAll resets the workspace search scope to All Folders (`Cmd+0`).
func (m *Manager) ResetSearchScopeAll() {
	if !m.searchOpen {
		return
	}
	if m.resetScopeAll() {
		m.runSearch()
	}
	m.searchInputHandle.Focus()
	m.requestRedraw()
}

func (m *Manager) searchActiveNotebookPath() string {
	return activeNotebookPath(m.currentState(), m.host)
}

func activeNotebookPath(st model.AppState, host model.WorkspaceHost) string {
	if strings.TrimSpace(st.Folder) != "" {
		return filepath.Clean(st.Folder)
	}
	if host != nil && strings.TrimSpace(host.ActiveNotebook()) != "" {
		return filepath.Clean(host.ActiveNotebook())
	}
	return ""
}

func (m *Manager) notebookFolders() []string {
	return collectNotebookFolders(m.currentState(), m.host)
}

func collectNotebookFolders(appState model.AppState, host model.WorkspaceHost) []string {
	var raw []string
	if strings.TrimSpace(appState.Folder) != "" {
		raw = append(raw, appState.Folder)
	} else if host != nil && strings.TrimSpace(host.ActiveNotebook()) != "" {
		raw = append(raw, host.ActiveNotebook())
	}
	if len(appState.Notebooks) > 0 {
		raw = append(raw, appState.Notebooks...)
	} else if host != nil {
		raw = append(raw, host.Notebooks()...)
	}

	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		if theme.IsSearchFolderIgnored(clean) {
			continue
		}
		out = append(out, clean)
	}
	return out
}

func (m *Manager) searchScanOptions() files.ScanOptions {
	opts := scanOptionsFromAppState(m.currentState())
	opts.IgnoredDirs = searchIgnoredDirs(m.host)
	return opts
}

func searchIgnoredDirs(host model.WorkspaceHost) map[string]struct{} {
	if source, ok := host.(interface{ IgnoredDirs() map[string]struct{} }); ok {
		return source.IgnoredDirs()
	}
	return nil
}

func (st *searchPaletteState) syncIgnoredDirs(dirs map[string]struct{}) bool {
	changed := !maps.Equal(st.ignoredDirs, dirs)
	st.ignoredDirs = dirs
	return changed
}

func scanOptionsFromAppState(st model.AppState) files.ScanOptions {
	hideNonMD := st.HideNonMarkdownFiles == nil || *st.HideNonMarkdownFiles
	hideAssets := st.HideAssetsFolder == nil || *st.HideAssetsFolder
	assets := strings.TrimSpace(st.AssetsFolder)
	if assets == "" {
		assets = "assets"
	}
	return files.ScanOptions{
		HideNonMarkdown: hideNonMD,
		HideAssets:      hideAssets,
		ShowHidden:      st.ShowHiddenFiles,
		AssetsFolder:    assets,
	}
}

func (st *searchPaletteState) syncFolders(folders []string) bool {
	scopeLost := st.scopeFolder != "" && !containsCleanPath(folders, st.scopeFolder)
	changed := scopeLost || !slicesEqual(st.folders, folders)
	if !changed {
		return false
	}
	st.folders = folders
	if scopeLost {
		st.scopeFolder = ""
	}
	return true
}

func (st *searchPaletteState) scopeLabel() string {
	if st.scopeFolder == "" {
		return theme.Tr("全部", "All")
	}
	return searchFolderName(st.scopeFolder)
}

func (st *searchPaletteState) currentNotebookScope(active string) string {
	if active != "" && containsCleanPath(st.folders, active) {
		return findCleanPath(st.folders, active)
	}
	return ""
}

type searchPlaceholderSpec struct {
	prefix string
	keycap string
	suffix string
}

func (st *searchPaletteState) searchPlaceholderParts(active string) searchPlaceholderSpec {
	// Tab 怎么切范围写在未输入时的空状态里，输入框只留一句短提示。
	if st.scopeFolder == "" && st.currentNotebookScope(active) != "" {
		return searchPlaceholderSpec{prefix: theme.Tr("搜索全部笔记本", "Search all notebooks")}
	}
	return searchPlaceholderSpec{
		prefix: theme.Tr("搜索标题与正文", "Search titles and content"),
	}
}

func (st *searchPaletteState) effectiveRoots() []string {
	if st.scopeFolder == "" {
		return st.folders
	}
	return []string{st.scopeFolder}
}

func (st *searchPaletteState) toggleScopeMenu() {
	st.scopeMenuOpen = !st.scopeMenuOpen
	if st.scopeMenuOpen {
		st.scopeCursor = -1
		st.revealScopeCursor = false
		st.scopeScroll = ui.ScrollState{}
	}
}

func (st *searchPaletteState) stepScopeMenu(down bool) bool {
	if !st.scopeMenuOpen {
		return false
	}
	count := 1 + len(st.folders)
	if count == 0 {
		return true
	}
	cur := st.scopeCursor
	if cur < 0 || cur >= count {
		if down {
			st.scopeCursor = 0
		} else {
			st.scopeCursor = count - 1
		}
		st.revealScopeCursor = true
		return true
	}
	step := -1
	if down {
		step = 1
	}
	st.scopeCursor = (cur + step + count) % count
	st.revealScopeCursor = true
	return true
}

func (st *searchPaletteState) selectScopeIndex(idx int) bool {
	var next string
	if idx > 0 && idx-1 < len(st.folders) {
		next = st.folders[idx-1]
	} else if idx != 0 {
		return false
	}
	changed := !cleanPathEqual(st.scopeFolder, next)
	st.scopeFolder = next
	st.scopeMenuOpen = false
	return changed
}

func (st *searchPaletteState) acceptScopeCursor() bool {
	if !st.scopeMenuOpen || st.scopeCursor < 0 {
		return false
	}
	idx := st.scopeCursor
	if idx > len(st.folders) {
		idx = len(st.folders)
	}
	return st.selectScopeIndex(idx)
}

func (st *searchPaletteState) toggleScope(active string) bool {
	st.scopeMenuOpen = false
	current := st.currentNotebookScope(active)
	var next string
	if st.scopeFolder == "" {
		if current == "" {
			return false
		}
		next = current
	} else {
		next = ""
	}
	changed := !cleanPathEqual(st.scopeFolder, next)
	st.scopeFolder = next
	return changed
}

func (st *searchPaletteState) resetScopeAll() bool {
	st.scopeMenuOpen = false
	changed := st.scopeFolder != ""
	st.scopeFolder = ""
	return changed
}

func (m *Manager) selectScopeIndex(idx int) bool {
	st := m.searchState()
	changed := st.selectScopeIndex(idx)
	m.searchAllNB = st.scopeFolder == ""
	return changed
}

func (m *Manager) acceptScopeCursor() bool {
	st := m.searchState()
	changed := st.acceptScopeCursor()
	m.searchAllNB = st.scopeFolder == ""
	return changed
}

func (m *Manager) toggleScope() bool {
	st := m.searchState()
	changed := st.toggleScope(m.searchActiveNotebookPath())
	m.searchAllNB = st.scopeFolder == ""
	return changed
}

func (m *Manager) resetScopeAll() bool {
	st := m.searchState()
	changed := st.resetScopeAll()
	m.searchAllNB = true
	return changed
}

func executeSearchQuery(
	st *searchPaletteState,
	query string,
	folders []string,
	activeNB string,
	scanOpts files.ScanOptions,
	searchFn func(query string, allNotebooks bool) ([]model.SearchHit, error),
	host model.WorkspaceHost,
) ([]model.SearchHit, []searchHitMeta, string) {
	st.syncFolders(folders)
	return executeSearchWithSnapshot(
		context.Background(),
		st.scopeFolder,
		st.folders,
		st.effectiveRoots(),
		query,
		activeNB,
		scanOpts,
		searchFn,
		host,
	)
}

func executeSearchWithSnapshot(
	ctx context.Context,
	scopeFolder string,
	folders []string,
	roots []string,
	query string,
	activeNB string,
	scanOpts files.ScanOptions,
	searchFn func(query string, allNotebooks bool) ([]model.SearchHit, error),
	host model.WorkspaceHost,
) ([]model.SearchHit, []searchHitMeta, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, nil, ""
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil, ""
	}

	if len(roots) == 0 && searchFn == nil && host == nil {
		return nil, nil, ""
	}

	var hits []model.SearchHit
	var err error
	switch {
	case scopeFolder == "":
		if searchFn != nil {
			hits, err = searchFn(q, true)
		} else if len(roots) > 0 {
			hits, err = files.SearchNotebooksContext(ctx, roots, q, scanOpts)
		} else if host != nil {
			hits, err = host.SearchWorkspace(q, true)
		}
	case activeNB != "" && cleanPathEqual(scopeFolder, activeNB):
		if searchFn != nil {
			hits, err = searchFn(q, false)
		} else if len(roots) > 0 {
			hits, err = files.SearchNotebooksContext(ctx, roots, q, scanOpts)
		} else if host != nil {
			hits, err = host.SearchWorkspace(q, false)
		}
	default:
		hits, err = files.SearchNotebooksContext(ctx, []string{scopeFolder}, q, scanOpts)
	}

	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return nil, nil, ""
		}
		files.LogWarnf("workspace search failed: err=%v", err)
		return nil, nil, err.Error()
	}
	if ctx.Err() != nil {
		return nil, nil, ""
	}

	// Partition into Title Matches then Content Matches while preserving order within each group.
	type pairedHit struct {
		hit  model.SearchHit
		meta searchHitMeta
	}
	includeRootName := len(folders) > 1
	if len(roots) > 1 {
		includeRootName = true
	}
	paired := make([]pairedHit, 0, len(hits))
	for _, h := range hits {
		isTitleMatch := h.TitleMatch || h.Line == 0
		var titleMarks [][2]int
		if isTitleMatch {
			titleMarks = files.FindTitleHighlights(h.Title, q)
		}
		snippetMarks := files.FindBodyHighlights(h.Snippet, q)
		if len(snippetMarks) == 0 && h.MatchEnd > h.MatchStart && h.MatchEnd <= len(h.Snippet) {
			snippetMarks = [][2]int{{h.MatchStart, h.MatchEnd}}
		}
		cnt := len(snippetMarks)
		if cnt < 1 {
			cnt = 1
		}
		folder := searchFolderLabel(roots, h.Path, h.Title, h.Notebook, includeRootName)
		var folderMarks [][2]int
		if isTitleMatch && folder != "" {
			if len(titleMarks) == 0 {
				folderMarks = files.FindTitleHighlights(folder, q)
			} else if strings.Contains(q, "/") || len(strings.Fields(q)) > 1 {
				// Highlight matching folder segment when query targets "folder/note" or multi-token path.
				dirPart := folder
				if h.Title != "" && strings.HasSuffix(folder, " / "+h.Title) {
					dirPart = strings.TrimSuffix(folder, " / "+h.Title)
				}
				if dirPart != "" {
					folderMarks = files.FindTitleHighlights(dirPart, q)
				}
			}
		}
		paired = append(paired, pairedHit{
			hit: h,
			meta: searchHitMeta{
				titleMatch:   isTitleMatch,
				titleMarks:   titleMarks,
				snippetMarks: snippetMarks,
				folderMarks:  folderMarks,
				count:        cnt,
				folder:       folder,
			},
		})
	}
	sort.SliceStable(paired, func(i, j int) bool {
		return paired[i].meta.titleMatch && !paired[j].meta.titleMatch
	})
	if len(paired) > searchMaxHits {
		paired = paired[:searchMaxHits]
	}

	orderedHits := make([]model.SearchHit, len(paired))
	orderedMeta := make([]searchHitMeta, len(paired))
	for i, p := range paired {
		orderedHits[i] = p.hit
		orderedMeta[i] = p.meta
	}
	return orderedHits, orderedMeta, ""
}

func (m *Manager) runSearch() {
	m.runSearchWithDelay(0)
}

func (m *Manager) runSearchDebounced() {
	st := m.searchState()
	if files.IsSearchIndexWarm(st.effectiveRoots(), m.searchScanOptions()) {
		m.runSearchWithDelay(0)
		return
	}
	m.runSearchWithDelay(searchInputDebounce)
}

func (m *Manager) runSearchWithDelay(delay time.Duration) {
	st := m.searchState()
	m.searchLastQuery = m.searchQuery
	folders := m.notebookFolders()
	st.syncFolders(folders)
	m.searchAllNB = st.scopeFolder == ""

	gen := st.searchGen.Add(1)
	st.cancelSearch()
	st.clearAsync()

	if strings.TrimSpace(m.searchQuery) == "" {
		st.appliedGen = gen
		st.appliedQuery = ""
		m.searchErr = ""
		m.searchHits = nil
		st.hitMeta = nil
		m.searchSelected = 0
		st.resultsScroll.Y = 0
		return
	}

	if testing.Testing() || internalui.IsProbeEnabled() || m.SearchFn != nil {
		m.runSearchSync(gen, folders)
		return
	}

	scopeFolder := st.scopeFolder
	roots := append([]string(nil), st.effectiveRoots()...)
	foldersSnap := append([]string(nil), st.folders...)
	query := m.searchQuery
	activeNB := m.searchActiveNotebookPath()
	scanOpts := m.searchScanOptions()
	host := m.host

	st.scheduleAsyncSearch(gen, query, delay, func(ctx context.Context) ([]model.SearchHit, []searchHitMeta, string) {
		return executeSearchWithSnapshot(
			ctx,
			scopeFolder,
			foldersSnap,
			roots,
			query,
			activeNB,
			scanOpts,
			nil,
			host,
		)
	}, m.requestRedraw)
}

func (m *Manager) runSearchSync(gen uint64, folders []string) {
	st := m.searchState()
	hits, meta, errMsg := executeSearchQuery(
		st,
		m.searchQuery,
		folders,
		m.searchActiveNotebookPath(),
		m.searchScanOptions(),
		m.SearchFn,
		m.host,
	)
	m.searchAllNB = st.scopeFolder == ""
	st.applySearchHits(gen, strings.TrimSpace(m.searchQuery), hits, meta, errMsg, &m.searchHits, &m.searchSelected, &m.searchErr)
}

func (m *Manager) ensureFreshSearchHits() {
	st := m.searchState()
	st.consumeAsyncResult(&m.searchHits, &m.searchSelected, &m.searchErr)
	dirty := st.indexRefreshDirty.Swap(false)
	if !dirty && st.isResultFresh(m.searchQuery) {
		return
	}
	m.searchLastQuery = m.searchQuery
	folders := m.notebookFolders()
	st.syncFolders(folders)
	gen := st.searchGen.Add(1)
	st.cancelSearch()
	st.clearAsync()
	if strings.TrimSpace(m.searchQuery) == "" {
		st.appliedGen = gen
		st.appliedQuery = ""
		m.searchErr = ""
		m.searchHits = nil
		st.hitMeta = nil
		m.searchSelected = 0
		st.resultsScroll.Y = 0
		return
	}
	m.runSearchSync(gen, folders)
}

func stepHitSelection(selected *int, total int, st *searchPaletteState, delta int) {
	if total <= 0 {
		return
	}
	next := *selected + delta
	if next < 0 {
		next = 0
	}
	if next >= total {
		next = total - 1
	}
	if next != *selected {
		*selected = next
		st.revealSelected = true
	}
}

func (m *Manager) moveSearchSelection(delta int) {
	stepHitSelection(&m.searchSelected, len(m.searchHits), m.searchState(), delta)
}

// widenSearchScope 把范围从当前笔记本切到全部并重搜。
func (m *Manager) widenSearchScope() {
	if m.resetScopeAll() {
		m.runSearch()
		m.searchInputHandle.Focus()
	}
}

// openSelectedOrWiden：有结果就打开选中项；当前范围没结果时，回车等于「去全部笔记本搜」。
func (m *Manager) openSelectedOrWiden() {
	st := m.searchState()
	if len(m.searchHits) == 0 && strings.TrimSpace(m.searchQuery) != "" && st.scopeFolder != "" && m.searchErr == "" {
		m.widenSearchScope()
		return
	}
	m.openSearchHit(m.searchSelected)
}

func (m *Manager) openSearchHit(idx int) {
	if idx < 0 || idx >= len(m.searchHits) {
		return
	}
	hit := m.searchHits[idx]
	m.CloseSearch()
	if fn := m.onOpenSearchHit; fn != nil {
		fn(hit)
		return
	}
	if m.host != nil {
		_ = m.host.OpenNote(hit.Path, hit.Line)
	}
}

func (m *Manager) renderSearchModal(c *ui.Context) {
	pal := theme.Ocean()
	st := m.searchState()
	st.consumeAsyncResult(&m.searchHits, &m.searchSelected, &m.searchErr)
	if st.indexRefreshDirty.Swap(false) && strings.TrimSpace(m.searchQuery) != "" {
		m.runSearch()
	}
	ignoredDirsChanged := st.syncIgnoredDirs(searchIgnoredDirs(m.host))
	if ignoredDirsChanged {
		m.searchHits = nil
		st.hitMeta = nil
	}
	if (st.syncFolders(m.notebookFolders()) || ignoredDirsChanged) && strings.TrimSpace(m.searchQuery) != "" {
		m.runSearch()
	}
	wasScopeOpen := st.scopeMenuOpen

	vpW, vpH := c.Size()
	st.syncListWidth(m.currentState().SearchListWidth)
	savedW, savedH := m.searchDialogW, m.searchDialogH
	if savedW <= 0 || savedH <= 0 {
		if saved := m.currentState().SearchDialogSize; saved != nil &&
			isFiniteFloat32(saved.Width, saved.Height) && saved.Width > 0 && saved.Height > 0 {
			savedW, savedH = saved.Width, saved.Height
			m.searchDialogW, m.searchDialogH = savedW, savedH
		}
	}
	cardW, cardH, minW, minH, maxW, maxH := resolveSearchDialogSize(vpW, vpH, savedW, savedH)

	var scopeTrigger ui.Element
	var card ui.Element
	wasResizing := m.searchDialogResizing
	anyResizing := false

	ui.Overlay(c, func() {
		backdrop := internalui.ModalLayer(c, "search-modal").
			Padding(searchDialogMargin).
			Justify(ui.Center)

		backdrop.Children(func() {
			card = ui.Column(c.Key("search-modal")).
				Width(cardW).
				Height(cardH).
				MaxWidthPercent(100).MaxHeightPercent(100).
				Clip().
				Role(ui.RoleDialog).Label(theme.Tr("搜索笔记", "Search Notes"))
			internalui.FloatingSurface(card, internalui.FloatingModal)
			if !theme.GlassShellEnabled() {
				card.Radius(searchModalRadius)
			}
			internalui.Probe(card, "search-modal")

			card.Children(func() {
				scopeTrigger = renderSearchHeaderView(
					c, pal, st, m.searchActiveNotebookPath(), &m.searchQuery, &m.searchLastQuery, &m.searchInputHandle,
					searchHeaderCallbacks{
						onRunSearch:     m.runSearch,
						onInputChanged:  m.runSearchDebounced,
						onMoveSelection: m.moveSearchSelection,
						onAcceptScope: func() {
							if m.acceptScopeCursor() {
								m.runSearch()
							}
						},
						onOpenSelected: func() {
							m.ensureFreshSearchHits()
							m.openSelectedOrWiden()
						},
						onToggleScope: func() {
							if m.toggleScope() {
								m.runSearch()
							}
						},
						onResetScopeAll: func() {
							if m.resetScopeAll() {
								m.runSearch()
							}
						},
						onStepAppZoom: m.OnStepAppZoom,
						onClose:       m.CloseSearch,
					},
				)
				renderSearchBodyView(
					c, pal, st, m.searchQuery, m.searchHits, m.searchSelected, m.searchErr,
					true, cardW, m.SearchFn != nil,
					m.searchActiveNotebookPath(),
					m.widenSearchScope,
					func(idx int) {
						if !st.isResultFresh(m.searchQuery) {
							m.ensureFreshSearchHits()
							return
						}
						m.searchSelected = idx
						m.openSearchHit(idx)
					},
					m.persistSearchListWidth,
					m.requestRedraw,
				)
				anyResizing = m.renderSearchDialogResizeHandles(c, cardW, cardH, minW, minH, maxW, maxH) || st.listResizing
			})
		})

		m.searchDialogResizing = anyResizing
		if wasResizing && !anyResizing && m.searchDialogDirty {
			m.persistSearchDialogSize()
		}

		if scopeTrigger.Valid() {
			renderScopeMenuPopoverView(c, pal, st, scopeTrigger, &m.searchInputHandle, func(idx int) {
				if m.selectScopeIndex(idx) {
					m.runSearch()
				}
			})
		}

		// Fallback shortcuts when the search input does not hold keyboard focus.
		if backdrop.OverlayShortcut(0, ui.KeyDown) {
			if !st.stepScopeMenu(true) {
				m.moveSearchSelection(1)
			}
		}
		if backdrop.OverlayShortcut(0, ui.KeyUp) {
			if !st.stepScopeMenu(false) {
				m.moveSearchSelection(-1)
			}
		}
		if backdrop.OverlayShortcut(0, ui.KeyEnter) {
			if st.scopeMenuOpen {
				if m.acceptScopeCursor() {
					m.runSearch()
				}
				m.searchInputHandle.Focus()
			} else {
				m.openSelectedOrWiden()
			}
		}
		if backdrop.OverlayShortcut(0, ui.KeyTab) {
			if m.toggleScope() {
				m.runSearch()
			}
		}
		if backdrop.OverlayShortcut(ui.Shift, ui.KeyTab) {
			if m.toggleScope() {
				m.runSearch()
			}
		}
		if backdrop.OverlayShortcut(ui.Cmd, ui.Key0) {
			if m.resetScopeAll() {
				m.runSearch()
			}
		}
		if backdrop.OverlayShortcut(ui.Cmd, ui.KeyEqual) || backdrop.OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyEqual) {
			if m.OnStepAppZoom != nil {
				m.OnStepAppZoom(1)
			}
		}
		if backdrop.OverlayShortcut(ui.Cmd, ui.KeyMinus) || backdrop.OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyMinus) {
			if m.OnStepAppZoom != nil {
				m.OnStepAppZoom(-1)
			}
		}
		if backdrop.OverlayShortcut(ui.Cmd, ui.KeyW) || (!theme.IsMacOS() && backdrop.OverlayShortcut(ui.Ctrl, ui.KeyF4)) {
			m.CloseSearch()
			return
		}
		m.handleSearchAppShortcuts(backdrop)
		if !m.searchOpen {
			return
		}
		if backdrop.OverlayShortcut(0, ui.KeyEscape) {
			if st.scopeMenuOpen || wasScopeOpen {
				st.scopeMenuOpen = false
				m.searchInputHandle.Focus()
			} else if !wasResizing && !anyResizing {
				m.CloseSearch()
			}
			return
		}
		if !wasScopeOpen && !wasResizing && !anyResizing && card.PressedOutside() {
			m.CloseSearch()
		}
	})
}

type searchHeaderCallbacks struct {
	onRunSearch     func()
	onInputChanged  func()
	onMoveSelection func(delta int)
	onAcceptScope   func()
	onOpenSelected  func()
	onToggleScope   func()
	onResetScopeAll func()
	onStepAppZoom   func(delta int)
	onClose         func()
	// dragWindow 让独立搜索小窗能按住输入框四周拖动（小窗没有标题栏和底栏）。
	dragWindow bool
}

func renderSearchHeaderView(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	activeNotebook string,
	query *string,
	lastQuery *string,
	inputHandle *ui.Handle,
	cb searchHeaderCallbacks,
) ui.Element {
	var scopeTrigger ui.Element
	glassShell := theme.GlassShellEnabled()
	header := ui.Row(c.Key("search-header")).FillWidth().Height(searchHeaderHeight).Shrink(0).
		Padding(0, 16, 0, 16).Gap(10).AlignItems(ui.Center)
	if cb.dragWindow {
		header.DragWindow()
	}
	header.Children(func() {
		drawSearchIcon := func() {
			searchIcon := icons.Draw(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
			internalui.Probe(searchIcon, "search-header-icon")
		}
		if !glassShell {
			drawSearchIcon()
		}

		ph := st.searchPlaceholderParts(activeNotebook)
		var in ui.Element
		inputPad, placeholderRight := theme.Space2, float32(0)
		inputWrap := ui.Box(c.Key("search-input-wrap")).Grow(1).MinWidth(0).Height(30).Clip()
		if glassShell {
			// 玻璃外壳下输入框是一枚胶囊，放大镜收进胶囊左侧，文字从图标后开始。
			inputPad, placeholderRight = theme.Space10+theme.IconRow+theme.Space8, theme.Space10
			internalui.GlassControlSurface(inputWrap, inputWrap.Hovered(), false, false)
		}
		inputWrap.Children(func() {
			// The inset lives on a host box: an input clips its text to its own
			// border box, so padding on the input lets text run under the icon.
			ui.Box(c.Key("search-input-inset")).FillWidth().Height(30).Padding(0, placeholderRight, 0, inputPad).Children(func() {
				in = ui.TextInputBase(c.Key("search-input"), query).
					FillWidth().Height(30).Padding(0).
					Label(theme.Tr("搜索", "Search")).
					FontSize(theme.FontEditor).FixedLineHeight(theme.LineTitle).
					TextColor(pal.Text).CaretColor(pal.Accent).CaretWidth(2).
					Bind(inputHandle).AutoFocus()
			})
			internalui.InputEditMenu(in)
			internalui.Probe(in, "search-input")

			if *query == "" && !in.Composing() {
				phRow := ui.Row(c.Key("search-placeholder")).
					Absolute().Top(0).Bottom(0).Left(inputPad).Right(placeholderRight).
					AlignItems(ui.Center).Gap(theme.Space4).IgnoreInput(true)
				phRow.Children(func() {
					prefix := ui.Text(c, ph.prefix).
						FontSize(theme.FontEditor).FixedLineHeight(theme.LineTitle).
						TextColor(pal.Placeholder).SingleLine().Shrink(0)
					if glassShell {
						prefix.MinWidth(0).Shrink(1).Ellipsis("…")
					}
					if ph.keycap != "" {
						internalui.Keycap(c, ph.keycap)
					}
					if ph.suffix != "" {
						ui.Text(c, ph.suffix).
							FontSize(theme.FontEditor).FixedLineHeight(theme.LineTitle).
							TextColor(pal.Placeholder).SingleLine().Shrink(0)
					}
				})
				internalui.Probe(phRow, "search-placeholder")
			}
			if glassShell {
				ui.Row(c.Key("search-input-icon")).Absolute().Top(0).Bottom(0).Left(theme.Space10).
					AlignItems(ui.Center).IgnoreInput(true).Children(drawSearchIcon)
			}
		})

		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyDown:
				if !st.stepScopeMenu(true) && cb.onMoveSelection != nil {
					cb.onMoveSelection(1)
				}
				return true
			case ui.KeyUp:
				if !st.stepScopeMenu(false) && cb.onMoveSelection != nil {
					cb.onMoveSelection(-1)
				}
				return true
			case ui.KeyEnter:
				if st.scopeMenuOpen {
					if cb.onAcceptScope != nil {
						cb.onAcceptScope()
					}
				} else if cb.onOpenSelected != nil {
					cb.onOpenSelected()
				}
				return true
			case ui.KeyTab:
				if k.Mods == 0 || k.Mods == ui.Shift {
					if cb.onToggleScope != nil {
						cb.onToggleScope()
					}
					return true
				}
			case ui.Key0:
				if k.Mods == ui.Cmd {
					if cb.onResetScopeAll != nil {
						cb.onResetScopeAll()
					}
					return true
				}
			case ui.KeyEqual:
				if k.Mods == ui.Cmd || k.Mods == ui.Cmd|ui.Shift {
					if cb.onStepAppZoom != nil {
						cb.onStepAppZoom(1)
					}
					return true
				}
			case ui.KeyMinus:
				if k.Mods == ui.Cmd || k.Mods == ui.Cmd|ui.Shift {
					if cb.onStepAppZoom != nil {
						cb.onStepAppZoom(-1)
					}
					return true
				}
			case ui.KeyEscape:
				if st.scopeMenuOpen {
					st.scopeMenuOpen = false
				} else if cb.onClose != nil {
					cb.onClose()
				}
				return true
			case ui.KeyW:
				if k.Mods == ui.Cmd {
					if cb.onClose != nil {
						cb.onClose()
					}
					return true
				}
			case ui.KeyF4:
				if !theme.IsMacOS() && k.Mods == ui.Ctrl {
					if cb.onClose != nil {
						cb.onClose()
					}
					return true
				}
			}
			return false
		})
		if in.Changed() || *query != *lastQuery {
			*lastQuery = *query
			if cb.onInputChanged != nil {
				cb.onInputChanged()
			} else if cb.onRunSearch != nil {
				cb.onRunSearch()
			}
		}
		if in.Submitted() {
			if st.scopeMenuOpen {
				if cb.onAcceptScope != nil {
					cb.onAcceptScope()
				}
			} else if cb.onOpenSelected != nil {
				cb.onOpenSelected()
			}
		}

		scopeLabel := st.scopeLabel()
		scopeTrigger = ui.ButtonBase(c.Key("search-scope-trigger")).
			Height(30).Shrink(0).Padding(0, 10, 0, 10).Gap(6).
			AlignItems(ui.Center).Radius(theme.RadiusMD).
			Cursor(ui.CursorPointer).TabStop(false).Label(scopeLabel)

		hovered := scopeTrigger.Hovered()
		pressed := scopeTrigger.Pressed()
		bg := pal.Sidebar
		bd := pal.BtnBorder
		line := pal.TextSecondary
		if st.scopeMenuOpen {
			line = pal.Text
			bg = pal.Selected
			bd = pal.SelectedBorder
		} else if pressed {
			line = pal.Text
			bg = pal.Selected
			bd = pal.SelectedBorder
		} else if hovered {
			bg = pal.Hover
			bd = pal.SelectedBorder
		}
		if glassShell {
			scopeTrigger.MaxWidthPercent(46).MinWidth(0).Shrink(1)
			internalui.GlassControlSurface(scopeTrigger, hovered, pressed, st.scopeMenuOpen)
		} else {
			internalui.AnimateSurfaceColors(scopeTrigger, bg, bd, true)
		}
		internalui.TactileCard(scopeTrigger, hovered, pressed, st.scopeMenuOpen, false)
		scopeTrigger.Children(func() {
			iconActive := st.scopeMenuOpen || hovered || pressed
			icons.DrawAnimated(c, icons.Folder, theme.IconRow, pal.DuoIconColors(line), iconActive)
			labelBox := ui.Box(c)
			if glassShell {
				labelBox.MinWidth(0).Shrink(1)
			} else {
				labelBox.MaxWidth(136)
			}
			labelBox.Children(func() {
				ui.Text(c, scopeLabel).FontSize(theme.FontBody).LineHeight(20.0 / 14.0).
					TextColor(pal.Text).SingleLine().Ellipsis("…")
			})
			icons.DrawAnimated(c, icons.ChevronDown, theme.IconInline, pal.DuoIconColors(line), iconActive)
		})
		internalui.Probe(scopeTrigger, "search-scope-trigger")
		if scopeTrigger.Clicked() {
			st.toggleScopeMenu()
			if inputHandle != nil {
				inputHandle.Focus()
			}
		}
	})
	return scopeTrigger
}

func renderScopeMenuPopoverView(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	trigger ui.Element,
	inputHandle *ui.Handle,
	onPickScope func(idx int),
) {
	if !st.scopeMenuOpen {
		return
	}
	estH := min(searchScopeMenuH, float32(len(st.folders)+1)*32+theme.MenuPadding*2+12)
	spec := internalui.PlaceBelow(trigger.Bounds()).WithAlignX(internalui.AlignX{Kind: internalui.AlignRight})
	internalui.FloatingMenuPanel(c, internalui.FloatingMenuPanelOptions{
		ID:           "search-scope-menu",
		Spec:         spec,
		Width:        searchScopeMenuW,
		EstHeight:    estH,
		MaxHeightCap: searchScopeMenuH,
		Role:         ui.RoleMenu,
		Inline:       true,
		DisableEsc:   true,
	}, func(panel ui.Element, layout internalui.FloatingMenuLayout) {
		internalui.ObserveMenuPointer(c, panel, &st.scopeCursor)

		folderIcon := icons.Folder
		suppressHover := st.scopeCursor >= 0
		panel.Children(func() {
			internalui.Scroll(c.Key("search-scope-scroll"), &st.scopeScroll).
				FillWidth().MaxHeight(layout.InnerMaxHeight).
				Children(func() {
					ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
						internalui.MenuRow(c, internalui.MenuItemSpec{
							ID:            "search-scope-0",
							Label:         theme.Tr("全部", "All"),
							Icon:          &folderIcon,
							Checked:       st.scopeFolder == "",
							SuppressHover: suppressHover,
							OnClick: func() {
								if onPickScope != nil {
									onPickScope(0)
								}
								if inputHandle != nil {
									inputHandle.Focus()
								}
							},
						}, st.scopeCursor == 0).TabStop(false)

						if len(st.folders) > 0 {
							internalui.MenuRow(c, internalui.MenuItemSpec{Separator: true}, false)
						}

						for i, folderPath := range st.folders {
							idx := i + 1
							fp := folderPath
							internalui.MenuRow(c, internalui.MenuItemSpec{
								ID:            fmt.Sprintf("search-scope-%d", idx),
								Label:         searchFolderName(fp),
								Icon:          &folderIcon,
								Checked:       cleanPathEqual(st.scopeFolder, fp),
								SuppressHover: suppressHover,
								OnClick: func() {
									if onPickScope != nil {
										onPickScope(idx)
									}
									if inputHandle != nil {
										inputHandle.Focus()
									}
								},
							}, st.scopeCursor == idx).TabStop(false)
						}
					})
				})
		})
		if panel.PressedOutside() && !trigger.Pressed() {
			st.scopeMenuOpen = false
		}
	})
}

func (m *Manager) renderSearchDialogResizeHandles(c *ui.Context, cardW, cardH, minW, minH, maxW, maxH float32) bool {
	anyHeld := false
	applyDrag := func(h ui.Element, dirX, dirY float32) {
		dx, dy, held := h.Dragged()
		if held {
			anyHeld = true
			curW := m.searchDialogW
			curH := m.searchDialogH
			if curW <= 0 {
				curW = cardW
			}
			if curH <= 0 {
				curH = cardH
			}
			// Scale symmetrically (*2) so the dragged edge follows the cursor 1:1 while the dialog stays dead-center.
			nextW := min(max(curW+dx*dirX*2, minW), maxW)
			nextH := min(max(curH+dy*dirY*2, minH), maxH)
			if nextW != curW || nextH != curH {
				m.searchDialogW = nextW
				m.searchDialogH = nextH
				m.searchDialogDirty = true
			}
		}
		if h.DoubleClicked() && (m.searchDialogW > 0 || m.searchDialogH > 0) {
			m.searchDialogW = 0
			m.searchDialogH = 0
			m.persistSearchDialogSize()
		}
	}

	edge := searchResizeEdgeHit
	corner := searchResizeCorner

	// 4 edges (inset by corner size so corners take priority)
	left := ui.Box(c.Key("search-resize-w")).Absolute().Left(0).Top(corner).Bottom(corner).Width(edge).Cursor(ui.CursorResizeEW)
	applyDrag(left, -1, 0)
	right := ui.Box(c.Key("search-resize-e")).Absolute().Right(0).Top(corner).Bottom(corner).Width(edge).Cursor(ui.CursorResizeEW)
	applyDrag(right, 1, 0)
	top := ui.Box(c.Key("search-resize-n")).Absolute().Top(0).Left(corner).Right(corner).Height(edge).Cursor(ui.CursorResizeNS)
	applyDrag(top, 0, -1)
	bottom := ui.Box(c.Key("search-resize-s")).Absolute().Bottom(0).Left(corner).Right(corner).Height(edge).Cursor(ui.CursorResizeNS)
	applyDrag(bottom, 0, 1)

	// 4 corners
	nw := ui.Box(c.Key("search-resize-nw")).Absolute().Left(0).Top(0).Size(corner, corner).Cursor(ui.CursorResizeNWSE)
	applyDrag(nw, -1, -1)
	ne := ui.Box(c.Key("search-resize-ne")).Absolute().Right(0).Top(0).Size(corner, corner).Cursor(ui.CursorResizeNESW)
	applyDrag(ne, 1, -1)
	sw := ui.Box(c.Key("search-resize-sw")).Absolute().Left(0).Bottom(0).Size(corner, corner).Cursor(ui.CursorResizeNESW)
	applyDrag(sw, -1, 1)
	se := ui.Box(c.Key("search-resize-se")).Absolute().Right(0).Bottom(0).Size(corner, corner).Cursor(ui.CursorResizeNWSE)
	applyDrag(se, 1, 1)

	return anyHeld
}

func renderSearchBodyView(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	query string,
	hits []model.SearchHit,
	selected int,
	errMsg string,
	fillHeight bool,
	cardWidth float32,
	allowEmptyFoldersSearch bool,
	activeNotebook string,
	onSearchAll func(),
	onOpenHit func(idx int),
	onPersistListWidth func(float32),
	onPreviewReady func(),
) {
	emptyH := searchEmptyHeight
	if errMsg != "" {
		if !fillHeight {
			renderSearchNotice(c, pal, "search-error", errMsg, pal.Danger)
			return
		}
		box := ui.Box(c.Key("search-error")).FillWidth().Center().Padding(theme.Space16).
			Transition(internalui.SurfaceStageTransition())
		box.Grow(1).MinHeight(0)
		box.Children(func() {
			ui.Text(c, errMsg).FontSize(theme.FontSmall).TextColor(pal.Danger)
		})
		return
	}

	asked := strings.TrimSpace(query) != ""
	if len(st.folders) == 0 && len(hits) == 0 {
		// Still allow SearchFn-backed tests when no folders are configured on disk.
		if !asked || !allowEmptyFoldersSearch {
			hint := theme.Tr("请先在主窗口打开文件夹", "Open a folder in the main window first")
			if !fillHeight {
				renderSearchNotice(c, pal, "search-empty", hint, pal.TextSecondary)
				return
			}
			renderSearchEmpty(c, pal, hint, fillHeight, emptyH)
			return
		}
	}
	if !asked {
		renderSearchIdle(c, pal, st, activeNotebook, fillHeight)
		return
	}
	if len(hits) == 0 {
		if st.scopeFolder != "" && onSearchAll != nil {
			renderSearchWidenRow(c, pal, st.scopeLabel(), fillHeight, onSearchAll)
			return
		}
		hint := theme.Tr("没有找到「"+strings.TrimSpace(query)+"」", "No results for \""+strings.TrimSpace(query)+"\"")
		if !fillHeight {
			renderSearchNotice(c, pal, "search-empty", hint, pal.TextSecondary)
			return
		}
		renderSearchEmpty(c, pal, hint, fillHeight, emptyH)
		return
	}

	// 方案 B：左边列表挑，右边预览命中的几行；窗口太窄时只留列表。
	glassShell := theme.GlassShellEnabled()
	vpW, _ := c.Size()
	cardW := cardWidth
	if cardW <= 0 {
		cardW = vpW
	}
	showPreview := cardW >= searchPreviewMinCardW
	listW, listMinW, listMaxW := resolveSearchListWidth(cardW, st.listWidth)
	divider, paneBG := pal.Hairline, pal.Paper
	listEdgeBG := pal.Menu
	if glassShell {
		g := pal.Glass(false)
		divider, paneBG, listEdgeBG = g.SettingsCardBorder, g.SettingsCardBG, g.ModalBG
	}
	if selected < 0 || selected >= len(hits) {
		selected = 0
	}

	split := ui.Row(c.Key("search-split")).FillWidth().MinWidth(0).AlignItems(ui.Stretch).
		BorderWidth(0.5, 0, 0, 0).BorderColor(divider).
		Transition(internalui.SurfaceStageTransition())
	split.Grow(1).MinHeight(0)
	split.Children(func() {
		list := ui.Column(c.Key("search-results-wrap")).FillHeight().MinWidth(0).Clip()
		if showPreview {
			list.Width(listW).Shrink(0)
		} else {
			list.Grow(1).MinWidth(0)
		}
		list.Children(func() {
			scroll := internalui.Scroll(c.Key("search-results"), &st.resultsScroll).
				FillWidth().Grow(1).MinHeight(0).
				Padding(theme.Space4, theme.Space8, theme.Space8, theme.Space8).Gap(theme.Space2)
			scroll.Children(func() {
				groups := []struct {
					titleGroup bool
					label      string
				}{
					{true, theme.Tr("标题匹配", "Title Matches")},
					{false, theme.Tr("正文匹配", "Content Matches")},
				}
				hasRows := false
				rowOrder := 0
				for _, g := range groups {
					var indices []int
					total := 0
					for ix := range hits {
						meta := hitMetaAt(st, ix, hits[ix], query)
						if meta.titleMatch == g.titleGroup {
							indices = append(indices, ix)
							total += max(meta.count, 1)
						}
					}
					if len(indices) == 0 {
						continue
					}
					tag := ""
					if !g.titleGroup {
						tag = searchMatchCountText(total)
					}
					pt := float32(theme.Space4)
					if hasRows {
						pt = theme.Space10
					}
					hasRows = true
					ui.Row(c).FillWidth().Shrink(0).Padding(pt, theme.Space10, theme.Space4, theme.Space10).Gap(theme.Space8).
						AlignItems(ui.Center).Children(func() {
						ui.Text(c, g.label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(pal.TextSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if tag != "" {
							ui.Text(c, tag).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
								TextColor(pal.TextSecondary).Shrink(0).SingleLine()
						}
					})
					for _, ix := range indices {
						meta := hitMetaAt(st, ix, hits[ix], query)
						renderSearchHitRowView(c, pal, st, ix, rowOrder, hits[ix], meta, ix == selected, showPreview, onOpenHit)
						rowOrder++
					}
				}
			})
			renderGlassScrollEdges(c, "search-results-edge", &st.resultsScroll, listEdgeBG)
		})
		if showPreview {
			renderSearchListResizeHandle(c, pal, st, listW, listMinW, listMaxW, divider, onPersistListWidth)
			renderSearchPreview(c, pal, st, hits, selected, hitMetaAt(st, selected, hits[selected], query), query, cardW-listW, paneBG, onPreviewReady)
		} else {
			st.listResizing = false
		}
	})
}

func renderSearchListResizeHandle(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	displayW, minW, maxW float32,
	divider ui.Color,
	onPersist func(float32),
) {
	wasResizing := st.listResizing
	slot := ui.Box(c.Key("search-list-resize-slot")).Width(0).FillHeight().Shrink(0).ZIndex(1)
	slot.Children(func() {
		hitW := theme.ResizeHitWidth
		h := ui.Box(c.Key("search-list-resize")).
			Absolute().Left(-hitW / 2).Top(0).Bottom(0).Width(hitW).
			Cursor(ui.CursorResizeColumn)

		dx, _, held := h.Dragged()
		if held && dx != 0 {
			next := min(max(displayW+dx, minW), maxW)
			if next != st.listWidth {
				st.listWidth = next
				st.listWidthDirty = true
			}
		}
		if h.DoubleClicked() {
			reset := min(max(searchListDefaultWidth, minW), maxW)
			st.listWidth = reset
			st.listWidthDirty = false
			if onPersist != nil {
				onPersist(reset)
			}
		}

		st.listResizing = held
		if wasResizing && !held && st.listWidthDirty {
			st.listWidthDirty = false
			if onPersist != nil && st.listWidth > 0 {
				onPersist(st.listWidth)
			}
		}

		hovered := h.Hovered()
		h.Draw(func(p *ui.Painter, r ui.Rect) {
			lineW, color := float32(0.5), divider
			switch {
			case held:
				lineW, color = theme.ResizeLineWidth, pal.Accent
			case hovered:
				lineW, color = theme.ResizeLineWidth, pal.MenuBorder
				if theme.GlassShellEnabled() {
					color = pal.BtnBorder
				}
			}
			edge := r.X + r.W*0.5
			p.Fill(ui.Rect{X: edge - lineW/2, Y: r.Y, W: lineW, H: r.H}, color, 0)
		})
		internalui.Probe(h, "search-list-resize")
	})
}

// renderSearchIdle 是还没输入时的空状态：一张「笔记 + 放大镜」小图、
// 说明这次在哪搜，以及按 Tab 能换到哪。让搜索框看起来是一个完整的框，而不是一条。
func renderSearchIdle(c *ui.Context, pal theme.Palette, st *searchPaletteState, activeNotebook string, fillHeight bool) {
	title := theme.Tr("在全部笔记本里找", "Search every notebook")
	tabHint := ""
	if st.scopeFolder != "" {
		title = theme.Tr("在「"+st.scopeLabel()+"」里找", "Search in "+st.scopeLabel())
		tabHint = theme.Tr("改搜全部笔记本", "search all notebooks")
	} else if cur := st.currentNotebookScope(activeNotebook); cur != "" {
		tabHint = theme.Tr("只搜「"+searchFolderName(cur)+"」", "only "+searchFolderName(cur))
	}

	box := ui.Column(c.Key("search-idle")).FillWidth().MinWidth(0).
		AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space12).
		Padding(theme.Space24, theme.Space24, theme.Space24, theme.Space24).
		Transition(internalui.SurfaceStageTransition())
	box.Grow(1).MinHeight(0)
	internalui.Probe(box, "search-idle")
	box.Children(func() {
		const tile, badge float32 = 64, 30
		ui.Box(c.Key("search-idle-art")).Size(tile+8, tile+8).Shrink(0).IgnoreInput(true).Children(func() {
			ui.Box(c).Absolute().Left(0).Top(0).Size(tile, tile).
				Radius(theme.RadiusXL).Background(pal.Shell).Center().Children(func() {
				icons.Draw(c, icons.Note, theme.StoreEmptyIconGlyph, pal.DuoIconColors(pal.TextSecondary))
			})
			ui.Box(c).Absolute().Right(0).Bottom(0).Size(badge, badge).
				Radius(badge/2).Background(pal.Menu).Border(1.5, pal.Shell).Center().Children(func() {
				icons.Draw(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.Accent))
			})
		})
		ui.Column(c).AlignItems(ui.Center).Gap(theme.Space4).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine().Ellipsis("…")
			ui.Text(c, theme.Tr("标题和正文都会搜到", "Matches titles and note content")).
				FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
		})
		if tabHint != "" {
			ui.Row(c.Key("search-idle-tab")).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				internalui.Keycap(c, "Tab")
				ui.Text(c, tabHint).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			})
		}
	})
}

// renderSearchNotice 用一行说明代替整块空白，弹窗只长到刚好放下这一行。
func renderSearchNotice(c *ui.Context, pal theme.Palette, key, text string, color ui.Color) {
	pad := float32(8)
	if theme.GlassShellEnabled() {
		pad = theme.Space8
	}
	wrap := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Padding(0, pad, pad, pad).
		Transition(internalui.SurfaceStageTransition())
	internalui.Probe(wrap, key)
	wrap.Children(func() {
		ui.Box(c).FillWidth().MinWidth(0).Padding(10, 12, 10, 12).Children(func() {
			ui.Text(c, text).FontSize(theme.FontSmall).TextColor(color).SingleLine().Ellipsis("…")
		})
	})
}

// renderSearchWidenRow 在当前范围没搜到时，给一步「去全部笔记本搜」，回车或点击即切换。
func renderSearchWidenRow(c *ui.Context, pal theme.Palette, scope string, fillHeight bool, onSearchAll func()) {
	label := theme.Tr(scope+" 里没有，去全部笔记本搜", "Nothing in "+scope+", search all notebooks")
	if fillHeight {
		wrap := ui.Column(c.Key("search-widen-wrap")).FillWidth().MinWidth(0).Grow(1).MinHeight(0).
			AlignItems(ui.Center).Justify(ui.Center).Padding(theme.Space24).
			Transition(internalui.SurfaceStageTransition())
		wrap.Children(func() {
			row := ui.ButtonBase(c.Key("search-widen")).Padding(theme.Space10, theme.Space16, theme.Space10, theme.Space16).Gap(theme.Space10).
				AlignItems(ui.Center).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).TabStop(false).Label(label)
			hovered := row.Hovered()
			internalui.ListRowSurface(row, true, hovered)
			internalui.Probe(row, "search-widen")
			row.Children(func() {
				ui.Text(c, label).FontSize(theme.FontBody).TextColor(pal.Text).SingleLine().Ellipsis("…")
				internalui.Keycap(c, "↵")
			})
			if row.Clicked() {
				onSearchAll()
			}
		})
		return
	}
	pad := float32(theme.Space8)
	ui.Column(c.Key("search-widen-wrap")).FillWidth().MinWidth(0).Padding(0, pad, pad, pad).
		Transition(internalui.SurfaceStageTransition()).Children(func() {
		row := ui.ButtonBase(c.Key("search-widen")).FillWidth().Padding(theme.Space10, theme.Space12, theme.Space10, theme.Space12).Gap(theme.Space8).
			AlignItems(ui.Center).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).TabStop(false).Label(label)
		hovered := row.Hovered()
		internalui.ListRowSurface(row, true, hovered)
		internalui.Probe(row, "search-widen")
		row.Children(func() {
			ui.Text(c, label).FontSize(theme.FontBody).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			internalui.Keycap(c, "↵")
		})
		if row.Clicked() {
			onSearchAll()
		}
	})
}

func renderSearchEmpty(c *ui.Context, pal theme.Palette, hint string, fillHeight bool, emptyH float32) {
	box := ui.Box(c.Key("search-empty")).FillWidth().Center().Padding(0, 24, 0, 24).
		Transition(internalui.SurfaceStageTransition())
	if fillHeight {
		box.Grow(1).MinHeight(0)
	} else {
		if emptyH <= 0 {
			emptyH = searchEmptyHeight
		}
		box.Height(emptyH)
	}
	internalui.Probe(box, "search-empty")
	if hint != "" {
		box.Children(func() {
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
		})
	}
}

// renderSearchHitRowView 画列表里的一条：第一行标题，第二行是文件夹与命中数标签。
// 没有预览栏（窗口太窄）时第二行换成命中片段。
func renderSearchHitRowView(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	idx int,
	orderIdx int,
	hit model.SearchHit,
	meta searchHitMeta,
	selected bool,
	withPreview bool,
	onOpenHit func(idx int),
) {
	rowID := fmt.Sprintf("search-hit-%d", idx)
	rowKey := fmt.Sprintf("search-hit-%d:%d:%s:%d", st.rowRenderGen, idx, hit.Path, hit.Line)
	label := hit.Title
	if label == "" {
		label = filepath.Base(hit.Path)
	}

	row := ui.ButtonBase(c.Key(rowKey)).FillWidth().Shrink(0).
		Padding(theme.Space6, theme.Space10, theme.Space6, theme.Space10).Gap(1).
		Radius(theme.RadiusMD).Cursor(ui.CursorPointer).TabStop(false).Label(label).
		Transition(internalui.CascadeItemTransition(orderIdx, false))
	hovered := row.Hovered()
	pressed := row.Pressed()
	internalui.ListRowSurface(row, selected || pressed, hovered)
	internalui.TactileCard(row, hovered, pressed, selected, false)

	if selected && st.revealSelected {
		internalui.RevealActiveItem(row)
		st.revealSelected = false
	}

	showSnippet := !withPreview && hit.Snippet != ""
	showCount := !meta.titleMatch && meta.count > 1

	row.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(1).Children(func() {
			internalui.HighlightedText(c, label, meta.titleMarks, theme.FontBody, theme.WeightControl, pal.Text, pal.SearchHighlight)
			if showSnippet {
				internalui.HighlightedText(c, hit.Snippet, meta.snippetMarks, theme.FontSmall, theme.WeightRegular, pal.TextSecondary, pal.SearchHighlight)
			} else if meta.folder != "" || showCount {
				ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					if meta.folder != "" {
						internalui.HighlightedText(c, meta.folder, meta.folderMarks, theme.FontSmall, theme.WeightRegular, pal.TextSecondary, pal.SearchHighlight).
							Grow(1).MinWidth(0).Shrink(1)
					}
					if showCount {
						internalui.CountTag(c, searchMatchCountText(meta.count), selected)
					}
				})
			}
		})
	})

	internalui.Probe(row, rowID)
	if row.Clicked() && onOpenHit != nil {
		onOpenHit(idx)
	}
}

func hitMetaAt(st *searchPaletteState, idx int, hit model.SearchHit, query string) searchHitMeta {
	if idx >= 0 && idx < len(st.hitMeta) {
		return st.hitMeta[idx]
	}
	q := strings.TrimSpace(query)
	isTitleMatch := hit.TitleMatch || hit.Line == 0
	var titleMarks [][2]int
	if isTitleMatch {
		titleMarks = files.FindTitleHighlights(hit.Title, q)
	}
	snippetMarks := files.FindBodyHighlights(hit.Snippet, q)
	if len(snippetMarks) == 0 && hit.MatchEnd > hit.MatchStart && hit.MatchEnd <= len(hit.Snippet) {
		snippetMarks = [][2]int{{hit.MatchStart, hit.MatchEnd}}
	}
	cnt := len(snippetMarks)
	if cnt < 1 {
		cnt = 1
	}
	var folderMarks [][2]int
	if isTitleMatch && len(titleMarks) == 0 && hit.Notebook != "" {
		folderMarks = files.FindTitleHighlights(hit.Notebook, q)
	}
	return searchHitMeta{
		titleMatch:   isTitleMatch,
		titleMarks:   titleMarks,
		snippetMarks: snippetMarks,
		folderMarks:  folderMarks,
		count:        cnt,
		folder:       hit.Notebook,
	}
}

func searchFolderLabel(roots []string, hitPath, stem, fallbackNotebook string, includeRootName bool) string {
	cleanHit := filepath.Clean(hitPath)
	var matchedRoot string
	for _, r := range roots {
		cleanRoot := filepath.Clean(r)
		if cleanHit == cleanRoot || strings.HasPrefix(cleanHit, cleanRoot+string(filepath.Separator)) {
			if len(cleanRoot) > len(matchedRoot) {
				matchedRoot = cleanRoot
			}
		}
	}
	if matchedRoot == "" {
		if includeRootName {
			return fallbackNotebook
		}
		return ""
	}

	relDir := ""
	if rel, err := filepath.Rel(matchedRoot, filepath.Dir(cleanHit)); err == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		relDir = strings.Join(parts, " / ")
	}
	folder := ""
	if relDir != "" {
		if stem != "" {
			folder = relDir + " / " + stem
		} else {
			folder = relDir
		}
	}
	if !includeRootName {
		return folder
	}
	rootName := searchFolderName(matchedRoot)
	if rootName == "" {
		return folder
	}
	if folder == "" {
		return rootName
	}
	return rootName + " / " + folder
}

func searchFolderName(path string) string {
	base := filepath.Base(path)
	if base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return path
}

func cleanPathEqual(a, b string) bool {
	if a == "" && b == "" {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func containsCleanPath(paths []string, target string) bool {
	return findCleanPath(paths, target) != ""
}

func findCleanPath(paths []string, target string) string {
	if target == "" {
		return ""
	}
	cleanTarget := filepath.Clean(target)
	for _, p := range paths {
		if filepath.Clean(p) == cleanTarget {
			return p
		}
	}
	return ""
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
