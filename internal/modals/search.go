package modals

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	internalui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	searchDialogDefaultW float32 = 860
	searchDialogDefaultH float32 = 528
	searchDialogMinW     float32 = 540
	searchDialogMinH     float32 = 360
	searchDialogMargin   float32 = theme.Space24
	searchWindowWidth    float32 = 960
	searchWindowHeight   float32 = 640
	searchWindowMinWidth float32 = 540
	searchWindowMinH     float32 = 380
	searchModalRadius    float32 = 12
	searchHeaderHeight   float32 = 36
	searchIdleMaxRecent          = 12
	searchSnippetLead            = 8 // 命中前最多留几个字，保证命中处在窄列里看得见
	searchScopeMenuW     float32 = 236
	searchScopeMenuH     float32 = 304
	searchPanelPad       float32 = theme.Space8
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
	if strings.TrimSpace(query) == "" {
		return st.appliedQuery == "" && st.hitMeta != nil
	}
	return st.appliedGen == st.searchGen.Load() && st.appliedQuery == strings.TrimSpace(query)
}

// fillRecent 在还没输入时把最近打开的笔记当作结果列出来，方向键、回车和预览都照常可用。
// hitMeta 为 nil 表示列表刚被清空、需要重填，所以不会每帧都读盘。
func (st *searchPaletteState) fillRecent(query string, recentFn func() []string, hits *[]model.SearchHit, selected *int) {
	if strings.TrimSpace(query) != "" || st.hitMeta != nil {
		return
	}
	var recent []string
	if recentFn != nil {
		recent = recentFn()
	}
	roots := st.effectiveRoots()
	includeRootName := len(st.folders) > 1
	list := make([]model.SearchHit, 0, searchIdleMaxRecent)
	meta := make([]searchHitMeta, 0, searchIdleMaxRecent)
	for _, path := range recent {
		if len(list) == searchIdleMaxRecent {
			break
		}
		root := ""
		for _, r := range roots {
			if rel, err := filepath.Rel(r, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && len(r) > len(root) {
				root = r
			}
		}
		if root == "" {
			continue
		}
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			continue
		}
		title := files.DisplayName(filepath.Base(path))
		notebook := searchFolderName(root)
		list = append(list, model.SearchHit{Path: path, Notebook: notebook, Title: title, TitleMatch: true})
		meta = append(meta, searchHitMeta{
			titleMatch: true,
			count:      1,
			folder:     searchFolderLabel(roots, path, notebook, includeRootName),
		})
	}
	st.rowRenderGen++
	*hits, st.hitMeta, *selected = list, meta, 0
}

// searchPassthroughActions 是搜索框开着时也要照常生效的 App 快捷键：
// 弹窗会挂起外面登记的快捷键，所以由搜索框自己接住，先收起再交给工作区执行。
var searchPassthroughActions = []string{
	"settings",
	"toggle_sidebar",
	"new_note",
	"new_folder",
	"new_tab",
	"open_folder",
	"reopen_tab",
	"toggle_ai",
	"find",
	"find_replace",
	"quick_note",
	"quick_open",
	"command_palette",
	"performance",
	"export_image",
	"save",
}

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
		case "new_folder":
			spec = "cmd-shift-n"
		case "open_folder":
			spec = "cmd-o"
		case "reopen_tab":
			spec = "cmd-shift-t"
		case "find_replace":
			spec = internalui.FindReplaceShortcut()
		case "command_palette":
			spec = internalui.DefaultCommandPaletteShortcut
		case "save":
			spec = "cmd-s"
		}
		if spec != "" && match(spec) {
			run(action)
			return
		}
	}
	if !theme.IsMacOS() && backdrop.OverlayShortcut(0, ui.KeyF1) {
		run("command_palette")
		return
	}
	if !theme.IsMacOS() && backdrop.OverlayShortcut(0, ui.KeyF11) {
		run("fullscreen")
		return
	}
	if !theme.IsMacOS() && backdrop.OverlayShortcut(ui.Ctrl, ui.KeyQ) {
		run("quit")
		return
	}
	if backdrop.OverlayShortcut(ui.Cmd, ui.KeyBackslash) {
		run("toggle_sidebar")
		return
	}
	if backdrop.OverlayShortcut(ui.Ctrl, ui.KeyTab) || backdrop.OverlayShortcut(ui.Ctrl, ui.KeyPageDown) ||
		backdrop.OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight) || backdrop.OverlayShortcut(ui.Cmd|ui.Alt, ui.KeyRight) {
		run("next_tab")
		return
	}
	if backdrop.OverlayShortcut(ui.Ctrl|ui.Shift, ui.KeyTab) || backdrop.OverlayShortcut(ui.Ctrl, ui.KeyPageUp) ||
		backdrop.OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft) || backdrop.OverlayShortcut(ui.Cmd|ui.Alt, ui.KeyLeft) {
		run("prev_tab")
		return
	}
	if backdrop.OverlayShortcut(ui.Cmd, ui.KeyBracketLeft) || (!theme.IsMacOS() && backdrop.OverlayShortcut(ui.Alt, ui.KeyLeft)) {
		run("nav_back")
		return
	}
	if backdrop.OverlayShortcut(ui.Cmd, ui.KeyBracketRight) || (!theme.IsMacOS() && backdrop.OverlayShortcut(ui.Alt, ui.KeyRight)) {
		run("nav_fwd")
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

// ResetSearchWindow restores the centered modal without changing the query or scope.
func (m *Manager) ResetSearchWindow() {
	if !m.searchOpen {
		return
	}
	m.searchDialogW, m.searchDialogH = 0, 0
	m.persistSearchDialogSize()
	if m.OnStepAppZoom != nil {
		m.OnStepAppZoom(0)
	}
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
		return theme.Tr("全部笔记本", "All notebooks")
	}
	return searchFolderName(st.scopeFolder)
}

func (st *searchPaletteState) currentNotebookScope(active string) string {
	if active != "" && containsCleanPath(st.folders, active) {
		return findCleanPath(st.folders, active)
	}
	return ""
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
		folder := searchFolderLabel(roots, h.Path, h.Notebook, includeRootName)
		var folderMarks [][2]int
		if isTitleMatch && folder != "" {
			if len(titleMarks) == 0 {
				folderMarks = files.FindTitleHighlights(folder, q)
			} else if strings.Contains(q, "/") || len(strings.Fields(q)) > 1 {
				// Highlight matching folder segment when query targets "folder/note" or multi-token path.
				folderMarks = files.FindTitleHighlights(folder, q)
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
	dirty := st.indexRefreshDirty.Swap(false) && strings.TrimSpace(m.searchQuery) != ""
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
				renderSearchBodyView(c, pal, st, searchBodyOptions{
					query:     &m.searchQuery,
					cardWidth: cardW,
					header: func() {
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
								onResetZoom:   m.ResetSearchWindow,
								onStepAppZoom: m.OnStepAppZoom,
								onClose:       m.CloseSearch,
							},
						)
					},
					results: func() ([]model.SearchHit, int, string) {
						st.fillRecent(m.searchQuery, m.RecentNotesFn, &m.searchHits, &m.searchSelected)
						return m.searchHits, m.searchSelected, m.searchErr
					},
					allowEmptyFoldersSearch: m.SearchFn != nil,
					onSearchAll:             m.widenSearchScope,
					onOpenHit: func(idx int) {
						if !st.isResultFresh(m.searchQuery) {
							m.ensureFreshSearchHits()
							return
						}
						m.searchSelected = idx
						m.openSearchHit(idx)
					},
					onPersistListWidth: m.persistSearchListWidth,
					onPreviewReady:     m.requestRedraw,
				})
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
			m.ResetSearchWindow()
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
	onResetZoom     func()
	onStepAppZoom   func(delta int)
	onClose         func()
}

// renderSearchHeaderView 是左栏顶上的两行：上面搜索框，下面搜索范围，各占整行，再用一条细线和结果隔开。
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
	header := ui.Column(c.Key("search-header")).FillWidth().Shrink(0)
	inputRow := func() {
		searchIcon := icons.Draw(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
		internalui.Probe(searchIcon, "search-header-icon")

		var in ui.Element
		inputWrap := ui.Box(c.Key("search-input-wrap")).Grow(1).MinWidth(0).Height(theme.HeightControl).Clip()
		inputWrap.Children(func() {
			in = ui.TextInputBase(c.Key("search-input"), query).
				FillWidth().Height(theme.HeightControl).Padding(0).
				Label(theme.Tr("搜索", "Search")).
				FontSize(theme.FontEditor).FixedLineHeight(theme.LineTitle).
				TextColor(pal.Text).CaretColor(pal.Accent).CaretWidth(2).
				Bind(inputHandle).AutoFocus()
			internalui.InputEditMenu(in)
			internalui.Probe(in, "search-input")

			if *query == "" && !in.Composing() {
				phRow := ui.Row(c.Key("search-placeholder")).
					Absolute().Top(0).Bottom(0).Left(theme.Space4).Right(0).
					AlignItems(ui.Center).IgnoreInput(true)
				phRow.Children(func() {
					internalui.FadeText(c, theme.Tr("搜索标题与正文", "Search titles and content")).
						FontSize(theme.FontEditor).FixedLineHeight(theme.LineTitle).TextColor(pal.Placeholder)
				})
				internalui.Probe(phRow, "search-placeholder")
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
					if cb.onResetZoom != nil {
						cb.onResetZoom()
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
	}
	scopeRow := func() {
		scopeLabel := st.scopeLabel()
		scopeTrigger = ui.ButtonBase(c.Key("search-scope-trigger")).
			FillWidth().Height(theme.HeightControl).Shrink(0).Padding(0, theme.Space10).Gap(theme.Space8).
			AlignItems(ui.Center).Radius(theme.RadiusMD).
			Cursor(ui.CursorPointer).TabStop(false).Label(scopeLabel)
		hovered := scopeTrigger.Hovered()
		pressed := scopeTrigger.Pressed()
		active := st.scopeMenuOpen || pressed
		line := pal.TextSecondary
		if active || hovered {
			line = pal.Text
		}
		switch {
		case active:
			scopeTrigger.Background(pal.Selected)
		case hovered:
			scopeTrigger.Background(pal.Hover)
		}
		internalui.TactileCard(scopeTrigger, hovered, pressed, st.scopeMenuOpen, false)
		scopeTrigger.Children(func() {
			// 图标和上面的放大镜对齐，名字占满中间，箭头靠右。
			icons.Draw(c, icons.Folder, theme.IconRow, pal.DuoIconColors(line))
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				internalui.FadeText(c, scopeLabel).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(line)
			})
			icons.DrawAnimated(c, icons.ChevronDown, theme.IconInline, pal.DuoIconColors(line), active || hovered)
		})
		// Tab 能换范围，提示收进悬停气泡，不占界面。
		if !st.scopeMenuOpen {
			tabHint := ""
			if st.scopeFolder != "" {
				tabHint = theme.Tr("改搜全部笔记本", "Search all notebooks")
			} else if cur := st.currentNotebookScope(activeNotebook); cur != "" {
				tabHint = theme.Tr("只搜「"+searchFolderName(cur)+"」", "Search only "+searchFolderName(cur))
			}
			if tabHint != "" {
				internalui.TooltipShortcut(c, scopeTrigger, tabHint, "Tab")
			}
		}
		internalui.Probe(scopeTrigger, "search-scope-trigger")
		if scopeTrigger.Clicked() {
			st.toggleScopeMenu()
			if inputHandle != nil {
				inputHandle.Focus()
			}
		}
	}
	header.Children(func() {
		ui.Row(c.Key("search-input-row")).FillWidth().Height(searchHeaderHeight).Shrink(0).
			Padding(0, theme.Space10).Gap(theme.Space8).AlignItems(ui.Center).Children(inputRow)
		scopeRow()
		ui.Box(c.Key("search-header-divider")).FillWidth().Height(1).Shrink(0).
			Margin(theme.Space4, 0, theme.Space2, 0).Background(pal.Hairline)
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
	spec := internalui.PlaceBelow(trigger.Bounds()).WithAlignX(internalui.AlignX{Kind: internalui.AlignLeft})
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

type searchBodyOptions struct {
	query     *string
	cardWidth float32
	// header 画左栏顶上的搜索行；它可能当帧改掉关键词，所以结果要等它画完再取。
	header                  func()
	results                 func() (hits []model.SearchHit, selected int, errMsg string)
	allowEmptyFoldersSearch bool
	// dragWindow 让独立搜索小窗按住边缘和空白处就能拖动（小窗没有标题栏）。
	dragWindow         bool
	onSearchAll        func()
	onOpenHit          func(idx int)
	onPersistListWidth func(float32)
	onPreviewReady     func()
}

// renderSearchBodyView 是整个搜索面板：左栏从上到下是搜索行和结果，右边一张通顶的纸放预览；
// 窗口太窄时只留左栏。
func renderSearchBodyView(c *ui.Context, pal theme.Palette, st *searchPaletteState, opts searchBodyOptions) {
	cardW := opts.cardWidth
	if cardW <= 0 {
		cardW, _ = c.Size()
	}
	showPreview := cardW >= searchPreviewMinCardW
	listW, listMinW, listMaxW := resolveSearchListWidth(cardW, st.listWidth)

	// 底板比右边的纸深一点点，和主窗口「侧栏 + 纸」是同一套层次。
	slabTint := pal.Text.Alpha(0.04)
	slabBase, paperBorder := pal.Menu, pal.Hairline
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		slabBase, paperBorder = g.ModalBG, g.SettingsCardBorder
	}

	split := ui.Row(c.Key("search-split")).FillWidth().MinWidth(0).Grow(1).MinHeight(0).
		AlignItems(ui.Stretch).Padding(searchPanelPad).Gap(searchPanelPad).Background(slabTint)
	if opts.dragWindow {
		split.DragWindow()
	}
	split.Children(func() {
		var (
			hits     []model.SearchHit
			selected int
		)
		side := ui.Column(c.Key("search-side")).FillHeight().Gap(theme.Space4)
		if showPreview {
			side.Width(listW - searchPanelPad).Shrink(0)
		} else {
			side.Grow(1).MinWidth(0)
		}
		side.Children(func() {
			opts.header()
			var errMsg string
			hits, selected, errMsg = opts.results()
			if selected < 0 || selected >= len(hits) {
				selected = 0
			}
			renderSearchResults(c, pal, st, opts, hits, selected, errMsg, showPreview, slabTint.Over(slabBase))
		})
		if !showPreview {
			st.listResizing = false
			return
		}
		renderSearchListResizeHandle(c, pal, st, listW, listMinW, listMaxW, opts.onPersistListWidth)
		paper := ui.Column(c.Key("search-preview")).Grow(1).MinWidth(0).FillHeight().Clip().
			Radius(theme.RadiusLG).Background(pal.Paper).Border(theme.GlassBorderWidth, paperBorder)
		internalui.Elevate(paper, theme.ElevationCard)
		internalui.Probe(paper, "search-preview")
		paper.Children(func() {
			if len(hits) > 0 {
				renderSearchPreview(c, st, hits, selected, *opts.query, cardW-listW-searchPanelPad, opts.onPreviewReady)
			}
		})
	})
}

// renderSearchResults 画搜索行下面的部分：结果列表，或者一行说明。
func renderSearchResults(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	opts searchBodyOptions,
	hits []model.SearchHit,
	selected int,
	errMsg string,
	showPreview bool,
	edgeBG ui.Color,
) {
	query := strings.TrimSpace(*opts.query)
	switch {
	case errMsg != "":
		renderSearchNotice(c, "search-error", errMsg, pal.Danger)
		return
	case len(hits) > 0:
	case len(st.folders) == 0 && (query == "" || !opts.allowEmptyFoldersSearch):
		renderSearchNotice(c, "search-empty", theme.Tr("请先在主窗口打开文件夹", "Open a folder in the main window first"), pal.TextSecondary)
		return
	case query == "":
		return
	case st.scopeFolder != "" && opts.onSearchAll != nil:
		renderSearchWidenRow(c, pal, st.scopeLabel(), opts.onSearchAll)
		return
	default:
		renderSearchNotice(c, "search-empty", theme.Tr("没有找到「"+query+"」", "No results for \""+query+"\""), pal.TextSecondary)
		return
	}

	list := ui.Column(c.Key("search-results-wrap")).FillWidth().Grow(1).MinHeight(0).Clip()
	list.Children(func() {
		scroll := internalui.Scroll(c.Key("search-results"), &st.resultsScroll).
			FillWidth().Grow(1).MinHeight(0).Gap(theme.Space2)
		scroll.Children(func() {
			// 结果已按「标题命中在前、正文命中在后」排好，直接往下画。
			for ix := range hits {
				renderSearchHitRowView(c, pal, st, ix, hits[ix], hitMetaAt(st, ix, hits[ix], query), ix == selected, opts.onOpenHit)
			}
		})
		renderGlassScrollEdges(c, "search-results-edge", &st.resultsScroll, edgeBG)
	})
	internalui.Probe(list, "search-results-wrap")
}

func renderSearchListResizeHandle(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	displayW, minW, maxW float32,
	onPersist func(float32),
) {
	wasResizing := st.listResizing
	// 两栏之间的空隙就是拖动区，平时不画线，悬停或拖动时才出现。
	slot := ui.Box(c.Key("search-list-resize-slot")).Width(0).FillHeight().Shrink(0).Margin(0, -searchPanelPad, 0, 0).ZIndex(1)
	slot.Children(func() {
		hitW := theme.ResizeHitWidth
		h := ui.Box(c.Key("search-list-resize")).
			Absolute().Left(-(searchPanelPad + hitW) / 2).Top(0).Bottom(0).Width(hitW).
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
			if !held && !hovered {
				return
			}
			lineW, color := theme.ResizeLineWidth, pal.BtnBorder
			if held {
				color = pal.Accent
			}
			edge := r.X + r.W*0.5
			p.Fill(ui.Rect{X: edge - lineW/2, Y: r.Y, W: lineW, H: r.H}, color, 0)
		})
		internalui.Probe(h, "search-list-resize")
	})
}

// renderSearchNotice 在结果区用一行说明代替列表。
func renderSearchNotice(c *ui.Context, key, text string, color ui.Color) {
	row := ui.Box(c.Key(key)).FillWidth().MinWidth(0).Padding(theme.Space8, theme.Space10, theme.Space8, theme.Space10).
		Transition(internalui.SurfaceStageTransition())
	internalui.Probe(row, key)
	row.Children(func() {
		ui.Text(c, text).FillWidth().FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(color)
	})
}

// renderSearchWidenRow 在当前范围没搜到时，给一步「去全部笔记本搜」，回车或点击即切换。
func renderSearchWidenRow(c *ui.Context, pal theme.Palette, scope string, onSearchAll func()) {
	label := theme.Tr("搜全部笔记本", "Search all notebooks")
	none := theme.Tr("「"+scope+"」里没有", "Nothing in "+scope)
	row := ui.ButtonBase(c.Key("search-widen")).FillWidth().Shrink(0).
		Padding(theme.Space6, theme.Space10, theme.Space6, theme.Space10).Gap(theme.Space8).
		AlignItems(ui.Center).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).TabStop(false).Label(none + " " + label).
		Transition(internalui.SurfaceStageTransition())
	internalui.ListRowSurface(row, true, row.Hovered())
	internalui.Probe(row, "search-widen")
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			internalui.FadeText(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightControl).
				TextColor(pal.Text)
			internalui.FadeText(c, none).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				TextColor(pal.TextSecondary)
		})
		icons.Draw(c, icons.KeyReturn, theme.IconInline, pal.DuoIconColors(pal.TextSecondary))
	})
	if row.Clicked() {
		onSearchAll()
	}
}

// searchSnippetAround 把片段开头裁到命中处附近，窄列里也能直接看到命中的字。
func searchSnippetAround(text string, marks [][2]int) (string, [][2]int) {
	if len(marks) == 0 || marks[0][0] <= 0 || marks[0][0] > len(text) {
		return text, marks
	}
	start := marks[0][0]
	for n := 0; start > 0 && n < searchSnippetLead; n++ {
		_, size := utf8.DecodeLastRuneInString(text[:start])
		start -= size
	}
	if start == 0 {
		return text, marks
	}
	const lead = "…"
	out := make([][2]int, len(marks))
	for i, r := range marks {
		out[i] = [2]int{r[0] - start + len(lead), r[1] - start + len(lead)}
	}
	return lead + text[start:], out
}

// renderSearchHitRowView 画列表里的一条：第一行标题；第二行正文命中给片段，标题命中给所在文件夹。
// 选中的那条在右边带一个回车图标。
func renderSearchHitRowView(
	c *ui.Context,
	pal theme.Palette,
	st *searchPaletteState,
	idx int,
	hit model.SearchHit,
	meta searchHitMeta,
	selected bool,
	onOpenHit func(idx int),
) {
	rowID := fmt.Sprintf("search-hit-%d", idx)
	rowKey := fmt.Sprintf("search-hit-%d:%d:%s:%d", st.rowRenderGen, idx, hit.Path, hit.Line)
	label := hit.Title
	if label == "" {
		label = filepath.Base(hit.Path)
	}

	row := ui.ButtonBase(c.Key(rowKey)).FillWidth().Shrink(0).
		Padding(theme.Space6, theme.Space10, theme.Space6, theme.Space10).Gap(theme.Space8).AlignItems(ui.Center).
		Radius(theme.RadiusMD).Cursor(ui.CursorPointer).TabStop(false).Label(label).
		Transition(internalui.CascadeItemTransition(idx, false))
	hovered := row.Hovered()
	pressed := row.Pressed()
	internalui.ListRowSurface(row, selected || pressed, hovered)
	internalui.TactileCard(row, hovered, pressed, selected, false)

	if selected && st.revealSelected {
		internalui.RevealActiveItem(row)
		st.revealSelected = false
	}

	sub, subMarks := meta.folder, meta.folderMarks
	if !meta.titleMatch && strings.TrimSpace(hit.Snippet) != "" {
		sub, subMarks = searchSnippetAround(hit.Snippet, meta.snippetMarks)
		// 正文命中的副行给了片段，所在文件夹放进悬停气泡，重名笔记也分得清。
		internalui.Tooltip(c, row, meta.folder)
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			internalui.HighlightedFadeText(c, label, meta.titleMarks, theme.FontBody, theme.WeightControl, pal.Text, pal.SearchHighlight).FixedLineHeight(theme.LineBody)
			if sub != "" {
				internalui.HighlightedFadeText(c, sub, subMarks, theme.FontSmall, theme.WeightRegular, pal.TextSecondary, pal.SearchHighlight).FixedLineHeight(theme.LineSmall)
			}
		})
		if selected {
			icons.Draw(c, icons.KeyReturn, theme.IconInline, pal.DuoIconColors(pal.TextSecondary))
		}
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

// searchFolderLabel 给出笔记所在的文件夹，不含笔记名（标题就在上一行）。
func searchFolderLabel(roots []string, hitPath, fallbackNotebook string, includeRootName bool) string {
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

	folder := ""
	if rel, err := filepath.Rel(matchedRoot, filepath.Dir(cleanHit)); err == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		folder = strings.Join(parts, " / ")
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
