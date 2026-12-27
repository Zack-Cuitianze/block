package modals

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// SearchWindowController manages the standalone resizable floating search panel
// summoned by the global hotkey independently of the main window.
type SearchWindowController struct {
	host model.WorkspaceHost

	GetState                 func() model.AppState
	GetSearchZoom            func() float32
	OnSearchZoomChanged      func(zoom float32)
	GetSearchBounds          func() *model.SavedWindowBounds
	OnSearchBoundsChanged    func(model.SavedWindowBounds)
	OnSearchListWidthChanged func(width float32)
	SearchFn                 func(query string, allNotebooks bool) ([]model.SearchHit, error)
	OnOpenHit                func(hit model.SearchHit)
	OnShowRequested          func()
	OnHidden                 func()
	RecentNotesFn            func() []string // 最近打开的笔记，新的在前；还没输入时列出来

	mu               sync.Mutex
	win              *mygo.Window
	visible          bool
	shownAt          time.Time
	zoom             float32
	savedBounds      *model.SavedWindowBounds
	boundsTimer      *time.Timer
	query            string
	lastQuery        string
	hits             []model.SearchHit
	selected         int
	errMsg           string
	selectAllOnFocus bool
	inputHandle      ui.Handle
	st               searchPaletteState
}

// NewSearchWindowController creates a standalone floating SearchWindowController.
func NewSearchWindowController(host model.WorkspaceHost) *SearchWindowController {
	return &SearchWindowController{host: host}
}

func (s *SearchWindowController) currentState() model.AppState {
	if s.GetState != nil {
		return s.GetState()
	}
	return model.DefaultAppState(theme.Language())
}

func (s *SearchWindowController) notebookFolders() []string {
	return collectNotebookFolders(s.currentState(), s.host)
}

func (s *SearchWindowController) activeNotebookPath() string {
	return activeNotebookPath(s.currentState(), s.host)
}

func (s *SearchWindowController) scanOptions() files.ScanOptions {
	opts := scanOptionsFromAppState(s.currentState())
	opts.IgnoredDirs = searchIgnoredDirs(s.host)
	return opts
}

func (s *SearchWindowController) currentSavedBounds() *model.SavedWindowBounds {
	s.mu.Lock()
	var cached *model.SavedWindowBounds
	if s.savedBounds != nil {
		cp := *s.savedBounds
		if cp.DisplayID != nil {
			did := *cp.DisplayID
			cp.DisplayID = &did
		}
		cached = &cp
	}
	getFn := s.GetSearchBounds
	s.mu.Unlock()
	if cached != nil {
		return cached
	}
	if getFn != nil {
		return getFn()
	}
	return nil
}

func (s *SearchWindowController) resolveBounds() (mygo.Rectangle, bool) {
	saved := s.currentSavedBounds()
	if !mygo.App.IsReady() {
		return resolveFloatingWindowBoundsFromDisplays(saved, nil, nil, int(searchWindowWidth), int(searchWindowHeight), int(searchWindowMinWidth), int(searchWindowMinH))
	}
	displays := mygo.Screen.Displays()
	pt := mygo.Screen.CursorScreenPoint()
	return resolveFloatingWindowBoundsFromDisplays(saved, displays, &pt, int(searchWindowWidth), int(searchWindowHeight), int(searchWindowMinWidth), int(searchWindowMinH))
}

func (s *SearchWindowController) persistBoundsNow(win *mygo.Window) {
	b, ok := captureFloatingWindowBounds(win, int(searchWindowMinWidth), int(searchWindowMinH))
	if !ok {
		return
	}
	s.mu.Lock()
	prev := s.savedBounds
	getBounds := s.GetSearchBounds
	if prev == nil && getBounds != nil {
		prev = getBounds()
	}
	if quickBoundsEqual(prev, &b) {
		s.mu.Unlock()
		return
	}
	cp := b
	if b.DisplayID != nil {
		did := *b.DisplayID
		cp.DisplayID = &did
	}
	s.savedBounds = &cp
	onBounds := s.OnSearchBoundsChanged
	s.mu.Unlock()
	if onBounds != nil {
		onBounds(cp)
	}
}

func (s *SearchWindowController) scheduleSaveBounds() {
	s.mu.Lock()
	if !s.visible || s.win == nil {
		s.mu.Unlock()
		return
	}
	if s.boundsTimer != nil {
		s.boundsTimer.Reset(searchBoundsDebounce)
		s.mu.Unlock()
		return
	}
	s.boundsTimer = time.AfterFunc(searchBoundsDebounce, func() {
		mygo.RunOnMain(func() {
			s.mu.Lock()
			s.boundsTimer = nil
			vis := s.visible
			w := s.win
			s.mu.Unlock()
			if vis && w != nil {
				s.persistBoundsNow(w)
			}
		})
	})
	s.mu.Unlock()
}

// AttachDesktop registers the hidden standalone resizable floating search panel window.
func (s *SearchWindowController) AttachDesktop() {
	s.mu.Lock()
	already := s.win != nil
	s.mu.Unlock()
	if already {
		return
	}

	create := func() {
		s.mu.Lock()
		if s.win != nil {
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()

		rect, hasExplicit := s.resolveBounds()
		opts := mygo.WindowOptions{
			Title:             theme.Tr("搜索", "Search"),
			X:                 rect.X,
			Y:                 rect.Y,
			Width:             rect.Width,
			Height:            rect.Height,
			MinWidth:          int(searchWindowMinWidth),
			MinHeight:         int(searchWindowMinH),
			Hidden:            true,
			Panel:             true,
			TitleBarStyle:     mygo.TitleBarHidden,
			HideWindowButtons: true,
			DisableMinimize:   true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			BackgroundColor:   "light-dark(#ffffff, #222222)",
			Content:           ui.View(s.RenderView),
			Page:              mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
		}
		if theme.GlassShellEnabled() {
			if theme.WindowGlassSupported() && s.currentState().WindowGlassOn() {
				opts.Vibrancy = mygo.VibrancyGlass
			}
		}
		win := mygo.NewWindow(opts)
		EnsureWindowSurfaceFocus(win)
		installSearchWindowKeyMonitor(
			win,
			func() { s.Hide() },
			func() {
				if s.st.scopeMenuOpen {
					s.st.scopeMenuOpen = false
					s.inputHandle.Focus()
					win.Invalidate()
					return
				}
				s.Hide()
			},
		)
		if hasExplicit || rect.X != 0 || rect.Y != 0 {
			win.SetBounds(rect)
		}
		win.OnFocus(func() {
			EnsureWindowSurfaceFocus(win)
			s.mu.Lock()
			selectAll := s.selectAllOnFocus && s.query != ""
			s.selectAllOnFocus = false
			s.mu.Unlock()
			if selectAll {
				s.inputHandle.SelectAll()
			} else {
				s.inputHandle.Focus()
			}
			win.Invalidate()
		})
		win.OnMove(func() { s.scheduleSaveBounds() })
		win.OnResize(func() { s.scheduleSaveBounds() })
		win.OnClose(func(e *mygo.CloseEvent) {
			if IsAppQuitting() {
				return
			}
			e.PreventDefault()
			s.Hide()
		})
		win.OnClosed(func() {
			s.mu.Lock()
			if s.win == win {
				s.win = nil
				s.visible = false
			}
			s.mu.Unlock()
		})
		win.OnBlur(func() {
			s.mu.Lock()
			vis := s.visible
			recent := !s.shownAt.IsZero() && time.Since(s.shownAt) < 150*time.Millisecond
			s.mu.Unlock()
			if vis && !recent {
				s.Hide()
			}
		})

		s.mu.Lock()
		s.win = win
		vis := s.visible
		selectAll := s.selectAllOnFocus && s.query != ""
		s.mu.Unlock()
		if vis {
			win.Show()
			win.Focus()
			EnsureWindowSurfaceFocus(win)
			if selectAll {
				s.inputHandle.SelectAll()
			} else {
				s.inputHandle.Focus()
			}
		}
	}

	if mygo.App.IsReady() {
		create()
	} else {
		mygo.App.WhenReady(create)
	}
}

// IsVisible reports whether the standalone search window is currently shown.
func (s *SearchWindowController) IsVisible() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.visible
}

// IsFocused reports whether the standalone search window currently has keyboard focus.
func (s *SearchWindowController) IsFocused() bool {
	s.mu.Lock()
	win := s.win
	vis := s.visible
	s.mu.Unlock()
	return vis && win != nil && win.IsFocused()
}

// Open shows the standalone floating search window, keeping the previous query
// (selected for immediate overwrite) for up to 5 minutes after hiding.
func (s *SearchWindowController) Open() {
	if s.OnShowRequested != nil {
		s.OnShowRequested()
	}
	RecordSearchTriggered()
	s.AttachDesktop()

	folders := s.notebookFolders()
	now := searchNow()
	s.mu.Lock()
	expired := s.st.queryExpired(now)
	keepQuery := !expired && s.query != ""
	prevScope := s.st.scopeFolder
	foldersChanged := s.st.syncFolders(folders)
	ignoredChanged := s.st.syncIgnoredDirs(searchIgnoredDirs(s.host))
	if !keepQuery {
		s.query = ""
		s.lastQuery = ""
		s.hits = nil
		s.selected = 0
		s.errMsg = ""
		s.st.scopeFolder = ""
		s.st.resultsScroll.Y = 0
		s.st.hitMeta = nil
		s.st.closePreview()
		s.selectAllOnFocus = false
	} else {
		s.lastQuery = s.query
		s.errMsg = ""
		if s.selected < 0 || s.selected >= len(s.hits) {
			s.selected = 0
		}
		if s.st.scopeFolder != "" {
			if containsCleanPath(folders, s.st.scopeFolder) {
				s.st.scopeFolder = findCleanPath(folders, s.st.scopeFolder)
			} else {
				s.st.scopeFolder = ""
			}
		}
		s.selectAllOnFocus = true
	}
	s.st.scopeMenuOpen = false
	s.st.scopeCursor = 0
	s.st.revealScopeCursor = false
	normQ := strings.TrimSpace(s.query)
	canReuse := keepQuery &&
		normQ != "" &&
		!foldersChanged &&
		!ignoredChanged &&
		cleanPathEqual(prevScope, s.st.scopeFolder) &&
		cleanPathEqual(s.st.appliedScope, s.st.scopeFolder) &&
		s.st.appliedQuery == normQ &&
		s.st.appliedIndexVer == files.SearchIndexVersion() &&
		s.st.appliedGen > 0 &&
		!testing.Testing() &&
		!bui.IsProbeEnabled() &&
		s.SearchFn == nil
	needRefresh := keepQuery && normQ != "" && !canReuse
	if canReuse {
		s.st.appliedGen = s.st.searchGen.Load()
		s.st.indexRefreshDirty.Store(false)
	} else if !needRefresh {
		gen := s.st.searchGen.Add(1)
		s.st.appliedGen = gen
		s.st.appliedQuery = ""
		s.st.appliedScope = s.st.scopeFolder
		s.st.cancelSearch()
		s.st.clearAsync()
	}
	s.visible = true
	s.shownAt = now
	win := s.win
	s.mu.Unlock()

	if needRefresh {
		s.runSearch()
	}
	if !testing.Testing() && !bui.IsProbeEnabled() && len(folders) > 0 {
		files.RefreshSearchIndexIfStaleAsync(folders, s.scanOptions(), func() {
			s.st.indexRefreshDirty.Store(true)
			s.Invalidate()
		})
	}
	if keepQuery {
		s.inputHandle.SelectAll()
	} else {
		s.inputHandle.Focus()
	}
	if win != nil {
		rect, hasExplicit := s.resolveBounds()
		if hasExplicit || rect.X != 0 || rect.Y != 0 {
			win.SetBounds(rect)
		}
		win.Show()
		win.Focus()
		EnsureWindowSurfaceFocus(win)
		win.Invalidate()
	}
}

// Hide hides the standalone floating search window and persists its last bounds.
func (s *SearchWindowController) Hide() {
	s.mu.Lock()
	if !s.visible && !s.st.scopeMenuOpen {
		s.mu.Unlock()
		return
	}
	if s.boundsTimer != nil {
		s.boundsTimer.Stop()
		s.boundsTimer = nil
	}
	wasVisible := s.visible
	s.visible = false
	s.selectAllOnFocus = false
	s.st.scopeMenuOpen = false
	s.st.markClosed(searchNow())
	s.st.cancelPreviewWork()
	if s.st.preview.doc != nil {
		s.st.preview.doc.PauseAllVideos()
	}
	var flushListW float32
	if s.st.listWidthDirty && s.st.listWidth > 0 {
		s.st.listWidthDirty = false
		flushListW = s.st.listWidth
	}
	s.st.listResizing = false
	if s.st.searchInFlight.Swap(false) {
		s.st.searchGen.Add(1)
	}
	s.st.cancelSearch()
	s.st.clearAsync()
	win := s.win
	s.mu.Unlock()

	if flushListW > 0 {
		s.persistListWidth(flushListW)
	}
	if win != nil {
		s.persistBoundsNow(win)
		win.Hide()
	}
	if wasVisible && s.OnHidden != nil {
		s.OnHidden()
	}
}

// Flush cancels any pending bounds debounce timer and synchronously persists
// search window bounds and list width before application exit.
func (s *SearchWindowController) Flush() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.boundsTimer != nil {
		s.boundsTimer.Stop()
		s.boundsTimer = nil
	}
	var flushListW float32
	if s.st.listWidthDirty && s.st.listWidth > 0 {
		s.st.listWidthDirty = false
		flushListW = s.st.listWidth
	}
	win := s.win
	vis := s.visible
	s.mu.Unlock()

	if flushListW > 0 {
		s.persistListWidth(flushListW)
	}
	if win != nil && vis {
		s.persistBoundsNow(win)
	}
}

func (s *SearchWindowController) persistListWidth(w float32) {
	if !isFiniteFloat32(w) || w <= 0 {
		return
	}
	clamped := min(max(w, searchListMinWidth), searchListMaxWidth)
	s.mu.Lock()
	cb := s.OnSearchListWidthChanged
	s.mu.Unlock()
	if cb != nil {
		cb(clamped)
	}
}

// Toggle toggles the standalone floating search window.
func (s *SearchWindowController) Toggle() {
	s.mu.Lock()
	vis := s.visible
	win := s.win
	recent := !s.shownAt.IsZero() && time.Since(s.shownAt) < 150*time.Millisecond
	s.mu.Unlock()

	if vis && (recent || (win != nil && win.IsFocused())) {
		s.Hide()
		return
	}
	s.Open()
}

// Invalidate requests a redraw if the standalone search window exists and is visible.
func (s *SearchWindowController) Invalidate() {
	s.mu.Lock()
	win := s.win
	vis := s.visible
	s.mu.Unlock()
	if vis && win != nil {
		win.Invalidate()
	}
}

func (s *SearchWindowController) runSearch() {
	s.runSearchWithDelay(0)
}

func (s *SearchWindowController) runSearchDebounced() {
	if files.IsSearchIndexWarm(s.st.effectiveRoots(), s.scanOptions()) {
		s.runSearchWithDelay(0)
		return
	}
	s.runSearchWithDelay(searchInputDebounce)
}

func (s *SearchWindowController) runSearchWithDelay(delay time.Duration) {
	s.lastQuery = s.query
	folders := s.notebookFolders()
	s.st.syncFolders(folders)

	gen := s.st.searchGen.Add(1)
	s.st.cancelSearch()
	s.st.clearAsync()

	if strings.TrimSpace(s.query) == "" {
		s.st.appliedGen = gen
		s.st.appliedQuery = ""
		s.errMsg = ""
		s.hits = nil
		s.st.hitMeta = nil
		s.selected = 0
		s.st.resultsScroll.Y = 0
		return
	}

	if testing.Testing() || bui.IsProbeEnabled() || s.SearchFn != nil {
		s.runSearchSync(gen, folders)
		return
	}

	scopeFolder := s.st.scopeFolder
	roots := append([]string(nil), s.st.effectiveRoots()...)
	foldersSnap := append([]string(nil), s.st.folders...)
	query := s.query
	activeNB := s.activeNotebookPath()
	scanOpts := s.scanOptions()
	host := s.host

	s.st.scheduleAsyncSearch(gen, query, delay, func(ctx context.Context) ([]model.SearchHit, []searchHitMeta, string) {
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
	}, s.Invalidate)
}

func (s *SearchWindowController) runSearchSync(gen uint64, folders []string) {
	hits, meta, errMsg := executeSearchQuery(
		&s.st,
		s.query,
		folders,
		s.activeNotebookPath(),
		s.scanOptions(),
		s.SearchFn,
		s.host,
	)
	s.st.applySearchHits(gen, strings.TrimSpace(s.query), hits, meta, errMsg, &s.hits, &s.selected, &s.errMsg)
}

func (s *SearchWindowController) ensureFreshHits() {
	s.st.consumeAsyncResult(&s.hits, &s.selected, &s.errMsg)
	dirty := s.st.indexRefreshDirty.Swap(false) && strings.TrimSpace(s.query) != ""
	if !dirty && s.st.isResultFresh(s.query) {
		return
	}
	s.lastQuery = s.query
	folders := s.notebookFolders()
	s.st.syncFolders(folders)
	gen := s.st.searchGen.Add(1)
	s.st.cancelSearch()
	s.st.clearAsync()
	if strings.TrimSpace(s.query) == "" {
		s.st.appliedGen = gen
		s.st.appliedQuery = ""
		s.errMsg = ""
		s.hits = nil
		s.st.hitMeta = nil
		s.selected = 0
		s.st.resultsScroll.Y = 0
		return
	}
	s.runSearchSync(gen, folders)
}

func (s *SearchWindowController) openHit(idx int) {
	if idx < 0 || idx >= len(s.hits) {
		return
	}
	hit := s.hits[idx]
	onOpen := s.OnOpenHit
	host := s.host

	s.Hide()
	if onOpen != nil {
		onOpen(hit)
		return
	}
	if host != nil {
		_ = host.OpenNote(hit.Path, hit.Line)
	}
}

func (s *SearchWindowController) currentZoom() float32 {
	if s.GetSearchZoom != nil {
		if z := s.GetSearchZoom(); isFiniteFloat32(z) && z > 0 {
			return float32(snapQuickZoomPct(z)) / 100.0
		}
	}
	s.mu.Lock()
	z := s.zoom
	s.mu.Unlock()
	if isFiniteFloat32(z) && z > 0 {
		return float32(snapQuickZoomPct(z)) / 100.0
	}
	if st := s.currentState(); st.SearchWindowZoom != nil && isFiniteFloat32(*st.SearchWindowZoom) && *st.SearchWindowZoom > 0 {
		return float32(snapQuickZoomPct(*st.SearchWindowZoom)) / 100.0
	}
	return 1.0
}

func (s *SearchWindowController) setSearchZoom(z float32) float32 {
	snapped := float32(snapQuickZoomPct(z)) / 100.0
	s.mu.Lock()
	s.zoom = snapped
	onChanged := s.OnSearchZoomChanged
	win := s.win
	s.mu.Unlock()
	if onChanged != nil {
		onChanged(snapped)
	}
	if win != nil {
		win.Invalidate()
	}
	return snapped
}

// StepZoom adjusts the standalone search window zoom in 10% increments within [70%, 200%].
func (s *SearchWindowController) StepZoom(deltaPct int) float32 {
	cur := snapQuickZoomPct(s.currentZoom())
	next := max(quickMinZoomPct, min(cur+deltaPct, quickMaxZoomPct))
	return s.setSearchZoom(float32(next) / 100.0)
}

func (s *SearchWindowController) resetWindow() {
	s.setSearchZoom(1)
	s.mu.Lock()
	win := s.win
	s.mu.Unlock()
	resetFloatingWindowBounds(win, int(searchWindowWidth), int(searchWindowHeight), int(searchWindowMinWidth), int(searchWindowMinH), s.persistBoundsNow)
}

// HandleZoomShortcut adjusts or resets the standalone window independently of the main window.
func (s *SearchWindowController) HandleZoomShortcut(delta int) {
	switch {
	case delta > 0:
		s.StepZoom(quickStepZoomPct)
	case delta < 0:
		s.StepZoom(-quickStepZoomPct)
	default:
		s.resetWindow()
	}
}

// RenderView renders the standalone resizable floating search window.
func (s *SearchWindowController) RenderView(c *ui.Context) {
	if z := s.currentZoom(); c.Zoom() != z {
		c.SetZoom(z)
	}
	pal := theme.Ocean()
	uiTheme := pal.ToUITheme("")
	uiTheme.ScrollbarStyle = bui.StandardScrollbarStyle(pal)
	c.SetTheme(&uiTheme)
	c.SetMenuPresentation(ui.PopoverMenus)

	s.st.consumeAsyncResult(&s.hits, &s.selected, &s.errMsg)
	if s.st.indexRefreshDirty.Swap(false) && strings.TrimSpace(s.query) != "" {
		s.runSearch()
	}
	ignoredDirsChanged := s.st.syncIgnoredDirs(searchIgnoredDirs(s.host))
	if ignoredDirsChanged {
		s.hits = nil
		s.st.hitMeta = nil
	}
	if (s.st.syncFolders(s.notebookFolders()) || ignoredDirsChanged) && strings.TrimSpace(s.query) != "" {
		s.runSearch()
	}
	wasScopeOpen := s.st.scopeMenuOpen
	stSnapshot := s.currentState()
	s.st.syncListWidth(stSnapshot.SearchListWidth)
	glassActive := c.Vibrancy() && theme.WindowGlassActive(c, stSnapshot.WindowGlassOn())
	if c.Vibrancy() {
		if glassActive {
			c.Root().Background(ui.Transparent)
		} else {
			c.Root().Background(pal.Menu)
		}
	}

	root := ui.Column(c.Key("search-window")).Fill().
		Clip().
		TextColor(pal.Text).
		Role(ui.RoleDialog).Label(theme.Tr("搜索笔记", "Search notes"))
	if glassActive {
		root.Background(pal.Glass(true).ModalBG)
	} else {
		root.Background(pal.Menu)
	}
	bui.Probe(root, "search-window")
	bui.ApplyUIFontFeatures(root)

	var scopeTrigger ui.Element
	activeNotebook := s.activeNotebookPath()
	root.Children(func() {
		renderSearchBodyView(c, pal, &s.st, searchBodyOptions{
			query: &s.query,
			header: func() {
				scopeTrigger = renderSearchHeaderView(
					c, pal, &s.st, activeNotebook, &s.query, &s.lastQuery, &s.inputHandle,
					searchHeaderCallbacks{
						onRunSearch: s.runSearch,
						onInputChanged: func() {
							s.mu.Lock()
							s.selectAllOnFocus = false
							s.mu.Unlock()
							s.runSearchDebounced()
						},
						onMoveSelection: func(delta int) {
							stepHitSelection(&s.selected, len(s.hits), &s.st, delta)
						},
						onAcceptScope: func() {
							if s.st.acceptScopeCursor() {
								s.runSearch()
							}
							s.inputHandle.Focus()
						},
						onOpenSelected: func() {
							s.ensureFreshHits()
							if len(s.hits) == 0 && s.st.scopeFolder != "" && strings.TrimSpace(s.query) != "" {
								if s.st.resetScopeAll() {
									s.runSearch()
								}
								s.inputHandle.Focus()
								return
							}
							s.openHit(s.selected)
						},
						onToggleScope: func() {
							if s.st.toggleScope(activeNotebook) {
								s.runSearch()
							}
						},
						onResetZoom:   s.resetWindow,
						onStepAppZoom: s.HandleZoomShortcut,
						onClose:       s.Hide,
					},
				)
			},
			results: func() ([]model.SearchHit, int, string) {
				s.st.fillRecent(s.query, s.RecentNotesFn, &s.hits, &s.selected)
				return s.hits, s.selected, s.errMsg
			},
			allowEmptyFoldersSearch: s.SearchFn != nil,
			dragWindow:              true,
			onSearchAll: func() {
				if s.st.resetScopeAll() {
					s.runSearch()
				}
				s.inputHandle.Focus()
			},
			onOpenHit: func(idx int) {
				if !s.st.isResultFresh(s.query) {
					s.ensureFreshHits()
					return
				}
				s.selected = idx
				s.openHit(idx)
			},
			onPersistListWidth: s.persistListWidth,
			onPreviewReady:     s.Invalidate,
		})
	})

	if scopeTrigger.Valid() {
		renderScopeMenuPopoverView(c, pal, &s.st, scopeTrigger, &s.inputHandle, func(idx int) {
			if s.st.selectScopeIndex(idx) {
				s.runSearch()
			}
		})
	}

	// Window-level navigation shortcuts so Up/Down/Enter/Tab always control the
	// search results (never scrolling the preview pane) even if focus leaves the input.
	if c.Shortcut(0, ui.KeyDown) {
		if !s.st.stepScopeMenu(true) {
			stepHitSelection(&s.selected, len(s.hits), &s.st, 1)
		}
	}
	if c.Shortcut(0, ui.KeyUp) {
		if !s.st.stepScopeMenu(false) {
			stepHitSelection(&s.selected, len(s.hits), &s.st, -1)
		}
	}
	if c.Shortcut(0, ui.KeyEnter) {
		if s.st.scopeMenuOpen {
			if s.st.acceptScopeCursor() {
				s.runSearch()
			}
			s.inputHandle.Focus()
		} else {
			s.ensureFreshHits()
			if len(s.hits) == 0 && s.st.scopeFolder != "" && strings.TrimSpace(s.query) != "" {
				if s.st.resetScopeAll() {
					s.runSearch()
				}
				s.inputHandle.Focus()
			} else {
				s.openHit(s.selected)
			}
		}
	}
	if c.Shortcut(0, ui.KeyTab) {
		if s.st.toggleScope(activeNotebook) {
			s.runSearch()
		}
	}
	if c.Shortcut(ui.Shift, ui.KeyTab) {
		if s.st.toggleScope(activeNotebook) {
			s.runSearch()
		}
	}
	if c.Shortcut(ui.Cmd, ui.Key0) {
		s.resetWindow()
	}
	if c.Shortcut(ui.Cmd, ui.KeyEqual) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual) {
		s.HandleZoomShortcut(1)
	}
	if c.Shortcut(ui.Cmd, ui.KeyMinus) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyMinus) {
		s.HandleZoomShortcut(-1)
	}
	if !theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyQ) {
		if mygo.App.IsReady() {
			mygo.App.Quit()
		}
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyW) || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyF4)) {
		s.Hide()
		return
	}
	if mods, key, ok := bui.ParseShortcut(EffectiveShortcut(s.currentState(), "global_summon")); ok {
		if c.Shortcut(mods, key) && MarkSearchTriggered() {
			s.Hide()
			return
		}
	}
	if mods, key, ok := bui.ParseShortcut(EffectiveShortcut(s.currentState(), "search")); ok {
		if c.Shortcut(mods, key) {
			s.Hide()
			return
		}
	}
	if c.Shortcut(0, ui.KeyEscape) {
		if s.st.scopeMenuOpen || wasScopeOpen {
			s.st.scopeMenuOpen = false
			s.inputHandle.Focus()
		} else {
			s.Hide()
		}
		return
	}
}
