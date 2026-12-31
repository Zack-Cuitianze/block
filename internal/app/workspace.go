package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"block/internal/ai"
	"block/internal/editor"
	"block/internal/export"
	"block/internal/feedback"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/mindmap"
	"block/internal/modals"
	"block/internal/model"
	"block/internal/pdf"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/telemetry"
	"block/internal/theme"
	bui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Workspace coordinates the entire Block desktop application: state persistence,
// notebooks & file tree, multi-tab Block Editor & non-Markdown file surfaces,
// full-window 12-theme Export stage, full-window Page History, AI Assistant panel,
// Settings & Modal dialogs, Quick Note floating window, shortcuts, and file watching.
type Workspace struct {
	mu sync.RWMutex

	dataDir string
	win     *mygo.Window

	state                   model.AppState
	temporaryNotebook       bool
	temporaryPersisted      temporaryNotebookState
	sidebarWidth            float32
	sidebarPinned           bool
	settingsNavHidden       bool // settings navigation only; never touches the saved sidebar preference
	lastViewportW           float32
	sidebarExpandCueAt      time.Time
	sidebarExpandCuePending bool
	wasSidebarDocked        bool
	wasInSettings           bool
	wasAIImmersive          bool
	wasFullWindowStage      bool
	// 文本框里按下的插件快捷键（见 bui.TakeHostChord）：上一帧插件快捷键可用时才认领，
	// 下一帧在 handlePluginCommandShortcuts 里执行。
	pluginChordArmed     atomic.Bool
	pluginChordPending   atomic.Pointer[pluginChord]
	pluginChordFrame     *pluginChord // render goroutine only
	pluginChordTaker     func(mods ui.Modifiers, key ui.Key) bool
	chatDockP            float32 // docked AI slot reveal progress last frame; render goroutine only
	feedbackDockOpen     bool    // feedback owned the right dock last frame; render goroutine only
	chatDockOwner        int     // who filled the right dock last frame (0 none, 1 AI, 2 plugin, 3 feedback); render goroutine only
	feedbackPanelW       float32
	zoomPct              int
	appZoomPct           int
	zoomEditor           atomic.Bool
	entries              []model.FileEntry
	entriesRevision      uint64
	lastScanErr          string
	draftTabs            map[string]bool // blank new-tab drafts not yet written to disk
	draftCreateFailedRev map[string]uint64
	draftSeq             uint64                          // monotonic counter for unique draft tab paths
	pluginInsertInFlight map[string]int                  // tabs currently saving/rolling back a plugin EditorInsert
	autoSaveDeferred     map[string]bool                 // tabs skipped by autosave while pluginInsertInFlight > 0
	diskWriteSeq         map[string]uint64               // monotonic per-path disk write sequence preventing stale save callbacks
	lastDiskMarkdown     map[string]diskMarkdownSnapshot // disk text and its block-editor representation
	lastDiskCleanRev     map[string]diskCleanRevEntry    // cached DocRev already verified clean against lastDiskMarkdown
	headlessMainMu       sync.Mutex                      // serializes headless frames, plugin UI calls and external sync
	ghostTitle           string                          // title typed on the no-note ghost page
	noteSource           noteSourceView                  // editable Markdown source view of the active note
	noteSourceSyncedTab  string                          // last active tab whose saved source mode was synced

	codec        *markdown.Codec
	loader       *noteLoader
	sessions     map[string]*editor.Session
	surfaces     map[string]*TabSurface
	tabBindings  map[string]model.VerifiedFileTarget
	tabFileInfos map[string]os.FileInfo
	nav          *NavHistory
	recentNotes  *RecentNoteHistory
	closed       *ClosedTabs
	tabOps       TabStripOps

	recentTabDropPaths []string
	recentTabDropAt    time.Time

	tabMenu   *TabMenuState
	guideNote *editor.Session
	sidebarUI *SidebarUIState
	edgeFloat EdgeFloatController

	exportCtrl   *export.Controller
	historyView  *PageHistoryView
	historyToast *HistoryToast
	// trashUndoLast is the most recent sidebar trash that can still be undone.
	trashUndoLast *trashUndo

	// chromePopups holds sidebar/titlebar menu overlays queued during a frame;
	// they are flushed after the editor so menus stack above editor toolbars.
	chromePopups        []func()
	sidebarPopupsQueued bool

	recovery *files.RecoveryDraft

	ai                  *ai.Controller
	modals              *modals.Manager
	updater             *updater.Service
	pluginsUI           *pluginui.Controller
	pluginUI            *pluginHostUI
	stageCtrl           *pluginStageController
	htmlPreviewCtrl     *htmlPreviewController
	pluginViewerCtrl    *pluginFileViewerController
	videoSurf           *TabSurface // video tab with an open player; released when another tab takes focus
	videoHandoff        *videoHandoff
	mindMapIntro        *mindMapIntro
	mindMapIntroStarted atomic.Bool
	introPlayer         *introPlayback
	palette             CommandPalette
	quick               *modals.QuickNoteController
	searchWin           *modals.SearchWindowController
	collab              *workspaceCollab

	// OnAppMenuOrHotkeysChanged is notified whenever Settings updates shortcuts or language
	// so main.go can live-refresh the native application menu bar and OS global hotkeys.
	OnAppMenuOrHotkeysChanged func(st model.AppState)
	// OnCloseToTrayChanged is notified whenever Settings updates CloseToTray or language
	// so main.go can create, update, or destroy the background system tray entry.
	OnCloseToTrayChanged func(st model.AppState)
	// OnRevealMainWindow restores, shows, and focuses the main workspace window.
	OnRevealMainWindow func()
	// OnCloseMainWindow closes the main workspace window (hiding to background on macOS).
	OnCloseMainWindow func()
	// OnQuitApp requests full application exit (used by non-macOS Ctrl+Q fallback).
	OnQuitApp func()

	externalSync         externalSyncState
	pluginDevWatch       pluginDevWatchState
	rootTracker          *files.DirTracker // guarded by externalSync.trackerMu
	persistWindowBounds  bool
	mainBoundsTimer      *time.Timer
	autoSaveTimer        *time.Timer
	autoSaveDirtySig     uint64
	lastRenderedMu       sync.Mutex
	lastRenderedSess     *editor.Session
	deferredCloseSess    []*editor.Session
	sidebarWidthTimer    *time.Timer
	pendingSidebarWidth  float32
	hasPendingSidebarW   bool
	aiWidthTimer         *time.Timer
	pendingAIWidth       float32
	hasPendingAIW        bool
	pluginWidthTimer     *time.Timer
	pendingPluginWidth   float32
	hasPendingPluginW    bool
	feedbackWidthTimer   *time.Timer
	pendingFeedbackWidth float32
	hasPendingFeedbackW  bool
	lastSnapAt           map[string]time.Time
	bgSaveMu             sync.Mutex
	saveGeneration       uint64
	selfWriteUntil       time.Time
	stateSaveMu          sync.Mutex
	stateSavePending     []func(*model.AppState)
	stateSaveRunning     bool
	stateSaveDone        chan struct{}

	aiSelKey         aiSelectionSyncKey
	hasAISelKey      bool
	aiSelNote        string
	lastNotifiedNote string
	mindMapAIHandle  ui.Handle

	startup        startupState
	startupNanos   atomic.Int64
	dirtyExit      atomic.Bool
	telemetryArmed atomic.Bool
}

type temporaryNotebookState struct {
	folder      string
	openTabs    []string
	activeTab   string
	tabBindings map[string]model.PersistedTabBinding
}

func clonePersistedTabBindings(in map[string]model.PersistedTabBinding) map[string]model.PersistedTabBinding {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]model.PersistedTabBinding, len(in))
	for path, binding := range in {
		out[path] = binding
	}
	return out
}

var processStartedAt = time.Now()

type diskCleanRevEntry struct {
	sess       weak.Pointer[editor.Session]
	docRev     uint64
	editorText string
}

func (e diskCleanRevEntry) matches(sess *editor.Session, rev uint64, text string) bool {
	return e.sess.Value() == sess && e.docRev == rev && e.editorText == text
}

// rememberDiskCleanRevLocked stays small so closed notes do not pin their text.
func (w *Workspace) rememberDiskCleanRevLocked(clean string, sess *editor.Session, rev uint64, text string) {
	if w.lastDiskCleanRev == nil || len(w.lastDiskCleanRev) >= 8 {
		w.lastDiskCleanRev = make(map[string]diskCleanRevEntry)
	}
	w.lastDiskCleanRev[clean] = diskCleanRevEntry{sess: weak.Make(sess), docRev: rev, editorText: text}
}

type aiSelectionSyncKey struct {
	notePath       string
	docRev         uint64
	anchor         editor.Position
	head           editor.Position
	isMindMap      bool
	mindMapBlockID model.BlockID
	mindMapKey     string
}

// NewWorkspace constructs and hydrates a Workspace backed by dataDir (or platform default when empty).
func NewWorkspace(dataDir string) *Workspace {
	return NewWorkspaceWithOptions(dataDir, WorkspaceOptions{})
}

// NewWorkspaceWithOptions constructs a Workspace with optional deferred startup.
func NewWorkspaceWithOptions(dataDir string, opts WorkspaceOptions) *Workspace {
	if strings.TrimSpace(dataDir) != "" {
		files.SetDataDirOverride(dataDir)
	}
	actualDir := files.AppDataDir()
	var bindAI func(model.WorkspaceHost, model.MarkdownCodec) *ai.Controller
	if opts.DeferredStartup {
		bindAI = ai.PrepareControllerAsync(actualDir)
	} else {
		bindAI = ai.PrepareController(actualDir)
	}
	st := files.LoadState()
	if st.MainWindowBounds == nil {
		if legacyBounds := loadLegacyMyGoMainWindowBounds(actualDir); legacyBounds != nil {
			st.MainWindowBounds = legacyBounds
		}
	}
	applyThemeFromState(st)
	if !opts.DeferredStartup {
		theme.EnsureBuiltinCodeFonts()
	}

	codec := markdown.NewCodec()
	w := &Workspace{
		dataDir:              actualDir,
		state:                st,
		sidebarWidth:         SidebarDefaultW,
		zoomPct:              zoomPctFromState(st.EditorZoom),
		appZoomPct:           zoomPctFromState(st.AppZoom),
		persistWindowBounds:  true,
		draftTabs:            make(map[string]bool),
		pluginInsertInFlight: make(map[string]int),
		autoSaveDeferred:     make(map[string]bool),
		diskWriteSeq:         make(map[string]uint64),
		lastDiskMarkdown:     make(map[string]diskMarkdownSnapshot),
		lastDiskCleanRev:     make(map[string]diskCleanRevEntry),
		codec:                codec,
		loader:               newNoteLoader(),
		sessions:             make(map[string]*editor.Session),
		surfaces:             make(map[string]*TabSurface),
		tabBindings:          make(map[string]model.VerifiedFileTarget),
		nav:                  NewNavHistory(),
		recentNotes:          NewRecentNoteHistory(),
		closed:               NewClosedTabs(),
		tabMenu:              NewTabMenuState(),
		sidebarUI:            NewSidebarUIState(),
		historyView:          &PageHistoryView{Mode: "diff"},
		lastSnapAt:           make(map[string]time.Time),
	}
	if opts.InitialExternalPath != "" {
		w.activateTemporaryExternalFile(opts.InitialExternalPath)
	}
	if st.FeedbackPanelWidth > 0 {
		w.feedbackPanelW = ClampChatWidth(st.FeedbackPanelWidth)
	}
	if st.HistoryViewMode == "clean" || st.HistoryViewMode == "diff" {
		w.historyView.Mode = st.HistoryViewMode
	}
	w.historyView.OnModeChanged = func(mode string) {
		w.mu.Lock()
		w.state.HistoryViewMode = mode
		w.mu.Unlock()
		w.updateStateAsync(func(s *model.AppState) {
			s.HistoryViewMode = mode
		})
	}
	w.sidebarUI.OnUIStateChanged = w.persistSidebarUIState
	if opts.DeferredStartup {
		w.startup.deferred = true
		w.startup.phase.Store(int32(startupPhaseShell))
	}
	w.startupNanos.Store(-1)
	w.historyView.OnRedraw = w.RequestRedraw
	w.sidebarUI.notebookAvail()
	if st.SidebarWidth != nil && *st.SidebarWidth > 0 {
		w.sidebarWidth = ClampSidebarWidth(*st.SidebarWidth)
	}
	var startupRoot, startupMove string
	var available bool
	if !opts.DeferredStartup {
		files.WarmUIState()
		w.recovery = files.LatestPendingRecovery()
		startupRoot = w.ActiveNotebook()
		startupMove, available = w.reconcileNotebookRoot(startupRoot)
		if startupMove != "" && !w.rebaseNotebookRoot(startupRoot, startupMove) {
			startupMove = ""
		}
		if available && startupMove == "" {
			w.bindNotebookTracker(startupRoot)
		}
		_ = files.WarmNotebookSnapshotIn(actualDir)
	}
	w.exportCtrl = export.NewController(actualDir, w.RequestRedraw)
	w.modals = modals.NewManager(actualDir, w)
	w.modals.DiagnosticSummaryFn = w.diagnosticSummary
	if !opts.DeferredStartup {
		go feedback.CleanTemp() // compressed copies a previous run left behind
	}
	w.updater = updater.NewService(updater.Config{
		DataDir:               actualDir,
		InitialSourceMode:     updater.NormalizeSourceMode(st.UpdateSource),
		InitialReleaseChannel: updater.NormalizeReleaseChannel(st.UpdateChannel),
		ChannelChosen:         st.UpdateChannel != "",
		AutoDownload:          st.UpdateAutoDownload,
		LastUpdatedFrom:       st.LastUpdatedFrom,
		IsEn:                  theme.IsEn,
		DeferredInit:          opts.DeferredStartup,
		OnSourceModeChanged: func(mode updater.SourceMode) {
			if next, err := w.updateStateSync(func(s *model.AppState) {
				s.UpdateSource = string(mode)
			}); err == nil {
				w.mu.Lock()
				w.applySyncedStateLocked(next, true)
				w.mu.Unlock()
			}
		},
		OnReleaseChannelChanged: func(ch updater.ReleaseChannel) {
			if next, err := w.updateStateSync(func(s *model.AppState) {
				s.UpdateChannel = string(ch)
			}); err == nil {
				w.mu.Lock()
				w.applySyncedStateLocked(next, true)
				w.mu.Unlock()
			}
		},
		OnAutoDownloadChanged: func(enabled bool) {
			if next, err := w.updateStateSync(func(s *model.AppState) {
				s.UpdateAutoDownload = enabled
			}); err == nil {
				w.mu.Lock()
				w.applySyncedStateLocked(next, true)
				w.mu.Unlock()
			}
		},
		FlushBeforeUpdate: func(fromVersion string) error {
			saveErr := errors.New("editor is unavailable")
			save := func() {
				w.flushPendingPanelWidths()
				saveErr = w.flushDirtySessionsOpts(false)
				if saveErr != nil {
					return
				}
				if next, err := w.updateStateSync(func(s *model.AppState) {
					if s.LastUpdatedFrom == "" || updater.CompareVersion(fromVersion, s.LastUpdatedFrom) > 0 {
						s.LastUpdatedFrom = fromVersion
					}
				}); err == nil {
					w.mu.Lock()
					w.applySyncedStateLocked(next, true)
					w.mu.Unlock()
				}
				if w.quick != nil {
					saveErr = w.quick.Flush()
				}
				w.FlushBackgroundState()
			}
			if mygo.App.IsReady() {
				mygo.RunOnMain(save)
			} else {
				save()
			}
			return saveErr
		},
		QuitApp: quitForUpdate,
		OnChange: func() {
			w.RequestRedraw()
		},
	})
	w.modals.Updater = w.updater
	w.pluginUI = newPluginHostUI(w)
	w.stageCtrl = newPluginStageController(w)
	w.htmlPreviewCtrl = newHTMLPreviewController(w)
	w.pluginViewerCtrl = newPluginFileViewerController(w)
	w.pluginsUI = pluginui.NewController(plugins.NewSupervisor(plugins.SupervisorConfig{
		AppDataDir:  actualDir,
		HostVersion: updater.CurrentVersion(),
		GetNotebookRoot: func() string {
			return w.State().Folder
		},
		GetNotebooks: func() []string {
			return w.Notebooks()
		},
		AddNotebook:      w.RegisterNotebook,
		CommandSelection: w.activeSelectionText,
		CommandShortcut: func(plugin, command, fallback string) string {
			return modals.EffectivePluginCommandShortcut(w.State(), plugin, command, fallback)
		},
		GetActiveNote: func() string {
			return w.State().ActiveTab
		},
		GetLocale: func() string {
			return string(theme.Language())
		},
		IsOnline: func() bool {
			return mygo.Network.Status().Online
		},
		ReportStoreError: func(pluginID, route, kind string) {
			if !updater.IsPackagedBuild() || bui.IsSmokeActive() || w.State().TelemetryOff || telemetry.EnvDisabled() {
				return
			}
			telemetry.ReportStoreError(pluginID, route, kind)
		},
		GetTheme: func() string {
			mode := string(w.State().Theme)
			if mode == "" {
				mode = string(model.ThemeSystem)
			}
			return mode
		},
		GetPerfSnapshot: func(refreshDisk bool) (*plugins.PerfSnapshot, error) {
			snap := w.modals.PerfSnapshot(refreshDisk)
			cats := make([]plugins.PerfDiskCategory, len(snap.Categories))
			for i, c := range snap.Categories {
				entries := make([]plugins.PerfBreakdownEntry, len(c.Entries))
				for ei, ent := range c.Entries {
					entries[ei] = plugins.PerfBreakdownEntry{
						Name:  ent.Name,
						Path:  ent.Path,
						Bytes: ent.Bytes,
						Count: ent.Count,
					}
				}
				cats[i] = plugins.PerfDiskCategory{
					ID:        c.ID,
					Label:     c.Label,
					Detail:    c.Detail,
					Bytes:     c.Bytes,
					FileCount: c.FileCount,
					Entries:   entries,
				}
			}
			return &plugins.PerfSnapshot{
				CPUPercent: snap.CPUPercent,
				RSSBytes:   snap.RSSBytes,
				TotalBytes: snap.TotalBytes,
				LastScan:   snap.LastScan,
				ScanError:  snap.ScanError,
				Categories: cats,
			}, nil
		},
		PickDirectory: func(title, defaultPath string, onPicked func(path string)) {
			if !mygo.App.IsReady() {
				return
			}
			win := w.Window()
			go func() {
				paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
					Title:             title,
					DefaultPath:       defaultPath,
					Directory:         true,
					CreateDirectories: true,
				})
				if err == nil && len(paths) > 0 && paths[0] != "" {
					onPicked(paths[0])
				}
			}()
		},
		PickFile: func(title, defaultPath string, extensions []string, onPicked func(path string)) {
			if !mygo.App.IsReady() {
				return
			}
			win := w.Window()
			exts := append([]string(nil), extensions...)
			go func() {
				opts := mygo.OpenDialogOptions{
					Title:       title,
					DefaultPath: defaultPath,
				}
				if len(exts) > 0 {
					opts.Filters = []mygo.FileFilter{{Name: title, Extensions: exts}}
				}
				paths, err := files.OpenDialog(win, opts)
				if err == nil && len(paths) > 0 && paths[0] != "" {
					onPicked(paths[0])
				}
			}()
		},
		ApplyNoteWrite:  w.applyPluginNoteWrite,
		ApplyNoteTrash:  w.applyPluginNoteTrash,
		ApplyNoteRename: w.applyPluginNoteRename,
		OpenNote: func(absPath string) error {
			if !mygo.App.IsReady() {
				return w.OpenNote(absPath, 0)
			}
			ch := make(chan error, 1)
			mygo.RunOnMain(func() {
				if w.pluginUI != nil && w.pluginUI.systemReveal != nil {
					w.pluginUI.systemReveal()
				}
				err := w.OpenNote(absPath, 0)
				w.RequestRedraw()
				ch <- err
			})
			return <-ch
		},
		OnIgnoredDirsChanged: func() {
			if w.searchWin != nil {
				w.searchWin.Invalidate()
			}
			go func() {
				w.RescanNotebook()
				w.RequestRedraw()
			}()
		},
		OnChanged:     w.RequestRedraw,
		OnRedraw:      w.RequestRedraw,
		UI:            w.pluginUI,
		System:        w.pluginUI,
		AI:            w.pluginUI,
		OnStageChange: w.stageCtrl.OnStageChange,
		OnStageEmit:   w.stageCtrl.OnStageEmit,
		OnPermissionPrompt: func(staged *plugins.StagedPlugin, sourceChanged bool, onInstalled func(pluginID string)) {
			if staged == nil {
				return
			}
			w.pluginUI.onMain(func() {
				if w.pluginsUI == nil {
					staged.Cleanup()
					return
				}
				if w.pluginUI != nil && w.pluginUI.systemReveal != nil {
					w.pluginUI.systemReveal()
				}
				w.pluginsUI.EnqueueExternalPermissionPrompt(staged, sourceChanged, onInstalled)
				w.RequestRedraw()
			})
		},
		OnPluginAutoInstalled: func(pluginID string, openSettings bool) {
			id := strings.TrimSpace(pluginID)
			if id == "" {
				return
			}
			w.pluginUI.onMain(func() {
				if openSettings {
					if w.pluginUI != nil && w.pluginUI.systemReveal != nil {
						w.pluginUI.systemReveal()
					}
					w.OpenSettings(modals.TabPluginPrefix + id)
				} else {
					w.RequestRedraw()
				}
			})
		},
		DeferredInit: opts.DeferredStartup,
	}))
	w.pluginsUI.SetOnSuggestPlugin(func(_ plugins.Category) {
		w.modals.OpenFeedbackWithCategory("idea")
	})
	w.pluginsUI.OnPlayCollaborationIntro = w.playCollabIntro
	w.pluginsUI.SetOnOpenStore(func() {
		w.OpenSettings(modals.TabAppStore)
	})
	w.pluginsUI.SetIsStoreVisible(func() bool {
		return w.modals != nil && w.modals.IsStoreVisible()
	})
	// Let history decoding overlap the initial plugin and theme setup. Bind
	// before registering AI callbacks or restoring any editor sessions.
	w.ai = bindAI(w, codec)
	w.ai.BindFullscreenPreference(w.state.AIFullscreen, func(fullscreen bool) {
		w.mu.Lock()
		w.state.AIFullscreen = fullscreen
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			st.AIFullscreen = fullscreen
		})
	})
	w.ai.BindOpenPreference(w.state.AIPanelOpen, func(open bool) {
		w.mu.Lock()
		w.state.AIPanelOpen = open
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			st.AIPanelOpen = open
		})
	})
	initialAIW := float32(0)
	if w.state.AIPanelWidth != nil && *w.state.AIPanelWidth > 0 {
		initialAIW = ClampChatWidth(*w.state.AIPanelWidth)
	}
	w.ai.BindPanelWidthPreference(initialAIW, w.scheduleSaveAIPanelWidth)
	w.exportCtrl.SetAIProvider(w.ai.IsLiveProviderReady, w.ai.CompletePrompt)
	w.ai.SetOnEnabledChanged(w.onAIEnabledChanged)
	w.ai.SetOnDismissFloating(func() {
		w.edgeFloat.DismissRightWithCooldown(w)
		w.RequestRedraw()
	})
	w.ai.SetOnRevealPath(w.revealInShell)
	w.ai.SetOnPickAttachments(w.pickAIAttachments)
	w.wirePluginAICreator()
	w.quick = modals.NewQuickNoteController(actualDir, w, codec)
	w.searchWin = modals.NewSearchWindowController(w)

	w.wireModalCallbacks()
	w.wireQuickNoteCallbacks()
	w.wireSearchWindowCallbacks()
	if !opts.DeferredStartup {
		w.hydrateInitialWorkspace()
		if startupMove != "" {
			if sup := w.Plugins(); sup != nil {
				sup.RenameNotebookRoot(startupRoot, startupMove)
				if id := files.NotebookIDForPathIn(actualDir, startupMove); id != "" {
					sup.EmitNotebookRenamedEvent(id, startupRoot, startupMove)
				}
			}
			w.notifyNotebookMoved(startupMove)
		} else if startupRoot != "" && !available {
			w.checkNotebookAvailability()
		}
		w.StartNotebookMaintenance()
		w.warmSearchIndexAsync(false)
		if d := time.Since(processStartedAt); d >= 0 {
			w.startupNanos.Store(d.Nanoseconds())
		} else {
			w.startupNanos.Store(0)
		}
	}
	if updater.IsPackagedBuild() && !bui.IsSmokeActive() {
		if !w.State().TelemetryOff && !telemetry.EnvDisabled() {
			w.dirtyExit.Store(telemetry.BeginSession(actualDir))
			w.telemetryArmed.Store(true)
		}
		telemetry.Start(telemetry.Config{
			DataDir: actualDir,
			Version: updater.CurrentVersion(),
			Enabled: func() bool { return !w.State().TelemetryOff },
			Lang:    func() string { return string(theme.Language()) },
			Theme: func() string {
				mode := w.State().Theme
				if mode == "" {
					return string(model.ThemeSystem)
				}
				return string(mode)
			},
			UpdateSource: func() string {
				return string(updater.NormalizeSourceMode(w.State().UpdateSource))
			},
			NoteCount: w.scannedNoteCount,
			AIBackend: func() string {
				if w.ai == nil {
					return "none"
				}
				return w.ai.TelemetryBackendCategory()
			},
			Plugins: func() []string {
				if sup := w.Plugins(); sup != nil {
					return sup.EnabledTelemetryPluginIDs()
				}
				return nil
			},
			StoreInstalls: func() map[string]int {
				if sup := w.Plugins(); sup != nil && os.Getenv("BLOCKMD_STORE_URL") == "" {
					return sup.Store().StoreInstallCounts()
				}
				return nil
			},
			Startup: func() time.Duration {
				ns := w.startupNanos.Load()
				if ns < 0 {
					return -1
				}
				return time.Duration(ns)
			},
			DirtyExit: func() bool {
				return w.dirtyExit.Load()
			},
		})
	}
	if !opts.DeferredStartup {
		if sup := w.Plugins(); sup != nil {
			sup.WarmupAppearancePluginsAsync()
		}
	}
	w.lastNotifiedNote = w.State().ActiveTab
	return w
}

// activateTemporaryExternalFile makes an OS-opened file feel like a small
// session workspace without adding its parent folder to the notebook list or
// replacing the saved notebook that will be restored on the next launch.
func (w *Workspace) activateTemporaryExternalFile(rawPath string) bool {
	clean := ResolveExternalPath(rawPath, "")
	if clean == "" {
		return false
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return false
	}
	folder := filepath.Dir(clean)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, notebook := range w.state.Notebooks {
		if pathWithinRoot(clean, notebook) {
			return false
		}
	}
	w.temporaryNotebook = true
	w.temporaryPersisted = temporaryNotebookState{
		folder:      w.state.Folder,
		openTabs:    append([]string(nil), w.state.OpenTabs...),
		activeTab:   w.state.ActiveTab,
		tabBindings: clonePersistedTabBindings(w.state.TabBindings),
	}
	w.state.Folder = folder
	w.state.OpenTabs = []string{clean}
	w.state.ActiveTab = clean
	w.state.TabBindings = nil
	w.ghostTitle = ""
	return true
}

// IsTemporaryNotebook reports whether the active folder exists only for this
// Block session.
func (w *Workspace) IsTemporaryNotebook() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.temporaryNotebook
}

// PromoteTemporaryNotebook keeps the current folder as a regular notebook.
func (w *Workspace) PromoteTemporaryNotebook() error {
	w.mu.Lock()
	if !w.temporaryNotebook {
		w.mu.Unlock()
		return nil
	}
	w.temporaryNotebook = false
	folder := w.state.Folder
	w.mu.Unlock()
	return w.SetNotebook(folder)
}

func (w *Workspace) scannedNoteCount() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.state.Folder == "" {
		return 0
	}
	if w.lastScanErr != "" || w.entries == nil {
		return -1
	}
	notes, _ := countWorkspaceEntries(w.entries)
	return notes
}

// MarkCleanExit removes the active-session telemetry marker during normal shutdown.
func (w *Workspace) MarkCleanExit() {
	telemetry.MarkCleanExit(w.dataDir)
}

// ResumeTelemetrySession re-arms the active-session telemetry marker if a quit was canceled.
func (w *Workspace) ResumeTelemetrySession() {
	if w.telemetryArmed.Load() {
		_ = telemetry.BeginSession(w.dataDir)
	}
}

// RecordLastUpdatedFrom persists the current version before an exit-triggered update
// so the next launch can still summarize the version transition accurately.
func (w *Workspace) RecordLastUpdatedFrom(fromVersion string) {
	if fromVersion == "" {
		return
	}
	if next, err := w.updateStateSync(func(s *model.AppState) {
		if s.LastUpdatedFrom == "" || updater.CompareVersion(fromVersion, s.LastUpdatedFrom) > 0 {
			s.LastUpdatedFrom = fromVersion
		}
	}); err == nil {
		w.mu.Lock()
		w.applySyncedStateLocked(next, true)
		w.mu.Unlock()
	}
}

// Start the installer only once MyGo has completed the cancellable quit checks.
func quitForUpdate(startInstaller func() error) error {
	if !mygo.App.IsReady() {
		return errors.New("application is unavailable")
	}
	result := make(chan error, 1)
	queued := false
	mygo.RunOnMain(func() {
		var offQuit, offCancel func()
		finish := func(err error) {
			offQuit()
			offCancel()
			result <- err
		}
		offQuit = mygo.App.OnQuit(func() { finish(startInstaller()) })
		offCancel = mygo.App.OnQuitCanceled(func() {
			finish(errors.New(theme.Tr("应用未退出，已取消安装更新", "The application did not quit. Update installation was canceled.")))
		})
		queued = true
		mygo.App.Quit()
	})
	if !queued {
		return errors.New("application is unavailable")
	}
	return <-result
}

func applyThemeFromState(st model.AppState) {
	theme.SetLanguage(st.Language)
	theme.SetAppearance(st.AccentColor)
	if mygo.App.IsReady() {
		theme.SetThemeMode(st.Theme, mygo.Theme.IsDark())
	} else {
		theme.SetThemeMode(st.Theme, st.Theme == model.ThemeDark)
	}
	editorFont := st.EditorFont
	if editorFont == "" && st.FontFamily == model.FontSerif {
		editorFont = "system-serif"
	}
	theme.SetTypography(editorFont, st.CodeFont, st.LineHeight)
	theme.SetZoom(float32(zoomPctFromState(st.EditorZoom)) / 100.0)
	theme.SetFullWidth(st.FullWidth)
	theme.SetFolderRules(st.FolderRules)
	theme.SetIgnoredSearchFolders(st.IgnoredSearchFolders)
	editor.SetDefaultRenderMarkdownCodeBlocks(st.RenderMarkdownCodeBlocks)
}

func (w *Workspace) newEditorSession(cleanPath string, doc *model.Doc) *editor.Session {
	st := w.State()
	return w.newEditorSessionWithOutlineView(cleanPath, doc, st.OutlineView, st.LastFormatColors, st.ShowNoteTitleOn(), st.RenderMarkdownCodeBlocks)
}

func (w *Workspace) newEditorSessionWithOutlineView(cleanPath string, doc *model.Doc, outlineView model.OutlineViewMode, lastColors *model.LastFormatColors, showNoteTitle, renderMarkdownCodeBlocks bool) *editor.Session {
	sess := editor.NewSession(cleanPath, doc, w.codec, w)
	sess.SetDataDir(w.dataDir)
	sess.SetAIEnabled(w.ai.Enabled())
	sess.SetOutlineViewMode(outlineView)
	sess.OnOutlineViewModeChange = w.setOutlineViewMode
	sess.SetLastFormatColors(lastColors)
	sess.OnLastFormatColorsChange = w.setLastFormatColors
	sess.SetRenderMarkdownCodeBlocks(renderMarkdownCodeBlocks)
	sess.OnRenderMarkdownCodeBlocksChange = w.setRenderMarkdownCodeBlocks
	sess.SetInlineAIStreamResponder(w.inlineAIStreamRespond)
	sess.SetAnnotationAIResponder(w.annotationAIRespond)
	w.configureInlineTitle(sess, showNoteTitle)
	sess.OnPickImages = func(blockID model.BlockID, replace bool) {
		w.pickImagesForSession(sess, blockID, replace)
	}
	sess.SlashMenuRevision = w.Plugins().ContributionRevision
	sess.SlashExtensions = func() []editor.SlashExtension {
		sup := w.Plugins()
		if sup == nil || w.ActiveSession() != sess || w.noteSourceActive(w.ActiveNotePath()) {
			return nil
		}
		items := sup.SlashMenuItems()
		out := make([]editor.SlashExtension, 0, len(items))
		for _, item := range items {
			out = append(out, editor.SlashExtension{
				ID:             item.PluginID + "/" + item.ID + "/" + item.Command,
				Label:          item.Title,
				Keywords:       item.Keywords,
				BeforeBuiltins: item.Order < 0,
				Block:          item.Block,
				CustomIcon: func(c *ui.Context, size float32, colors theme.IconColors) {
					pluginui.DrawDuoSpec(c, item.Icon, size, colors)
				},
				OnChoose: func(_ int, _ ui.Rect) {
					sup.RunCommandAsync(item.PluginID, item.Command, plugins.CommandContext{
						Note:            sup.ActiveNoteRel(),
						File:            w.ActiveNotePath(),
						Source:          "slash_menu",
						InsertSelection: pluginSelectionToken(sess),
					})
				},
			})
		}
		return out
	}
	w.installWebBlocks(sess)
	sess.OnWebBlockPicker = func(idx int) {
		w.modals.OpenWebBlockPicker(w.pickHTMLFile, func(res modals.WebBlockResult) {
			draft := editor.WebBlockDraft{Name: res.Name}
			switch res.Kind {
			case modals.WebBlockLocalFile:
				draft.URL = fileURLForPath(res.Path)
			default:
				draft.URL = res.URL
			}
			sess.InsertWebBlock(idx, draft)
			w.RequestRedraw()
		})
		w.RequestRedraw()
	}
	sess.OnWebBlockEditor = func(idx int, spec editor.WebSpec) {
		current := webBlockResultFromSpec(spec)
		w.modals.OpenWebBlockEditor(current, w.pickHTMLFile, func(res modals.WebBlockResult) {
			draft := editor.WebBlockDraft{Name: res.Name, Height: res.Height}
			switch res.Kind {
			case modals.WebBlockLocalFile:
				draft.URL = fileURLForPath(res.Path)
			default:
				draft.URL = res.URL
			}
			sess.UpdateWebBlock(idx, draft)
			w.RequestRedraw()
		})
		w.RequestRedraw()
	}
	sess.OnWebExpand = func(blockID model.BlockID) {
		if host := w.webBlocksFor(sess); host != nil {
			host.openViewer(blockID)
		}
	}
	sess.WebViewsCovered = func() bool {
		return w.modals != nil && w.modals.HasActiveModal()
	}
	sess.ExtraContextItems = func() []editor.ContextMenuExtra {
		sup := w.Plugins()
		if sup == nil {
			return nil
		}
		items := sup.EditorMenuItems()
		if len(items) == 0 {
			return nil
		}
		out := make([]editor.ContextMenuExtra, 0, len(items))
		pal := theme.Ocean()
		iconCols := pal.DuoIconColors(pal.Text)
		for _, it := range items {
			item := it
			var menuIcon ui.MenuIcon
			if len(item.Icon.StrokePaths) > 0 {
				menuIcon = pluginui.BuildMenuIcon(item.Icon, iconCols)
			}
			out = append(out, editor.ContextMenuExtra{
				Label: item.Title,
				Icon:  menuIcon,
				OnChoose: func() {
					sup.RunCommandAsync(item.PluginID, item.Command, plugins.CommandContext{
						Note:      sup.ActiveNoteRel(),
						File:      w.ActiveNotePath(),
						Selection: sess.SelectedMarkdownForPlugin(),
						Source:    "editor_menu",
					})
				},
			})
		}
		return out
	}
	return sess
}

func (w *Workspace) pickImagesForSession(sess *editor.Session, blockID model.BlockID, replace bool) {
	if !mygo.App.IsReady() || sess == nil {
		return
	}
	win := w.Window()
	go func() {
		paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
			Title:    theme.Tr("上传图片", "Upload image"),
			Multiple: true,
			Filters: []mygo.FileFilter{
				{
					Name:       theme.Tr("图片", "Images"),
					Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif"},
				},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		mygo.RunOnMain(func() {
			if sess.ImportImageFiles(paths, blockID, replace) > 0 {
				w.flushOrScheduleDirtySessions()
				if win != nil {
					win.Focus()
				}
				w.RequestRedraw()
			}
		})
	}()
}

// pickHTMLFile asks for a local .html file and hands its path back.
func (w *Workspace) pickHTMLFile(onPicked func(string)) {
	if !mygo.App.IsReady() || onPicked == nil {
		return
	}
	win := w.Window()
	go func() {
		paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
			Title: theme.Tr("选择 HTML 文件", "Choose an HTML File"),
			Filters: []mygo.FileFilter{
				{Name: theme.Tr("网页", "Web Pages"), Extensions: []string{"html", "htm"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		mygo.RunOnMain(func() {
			onPicked(paths[0])
			w.RequestRedraw()
		})
	}()
}

// fileURLForPath turns an absolute path into the file:// URL a web block
// stores in its fence.
func fileURLForPath(path string) string {
	if path == "" {
		return ""
	}
	return "file://" + strings.ReplaceAll(path, " ", "%20")
}

func (w *Workspace) pickAIAttachments() {
	if !mygo.App.IsReady() || w.ai == nil {
		return
	}
	win := w.Window()
	go func() {
		paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
			Title:    theme.Tr("添加附件", "Add attachments"),
			Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		mygo.RunOnMain(func() {
			w.ai.AddAttachmentFiles(paths)
			if win != nil {
				win.Focus()
			}
			w.RequestRedraw()
		})
	}()
}

func stripOuterMarkdownFence(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	firstNL := strings.IndexByte(trimmed, '\n')
	if firstNL < 0 {
		return trimmed
	}
	rest := strings.TrimSpace(trimmed[firstNL+1:])
	if strings.HasSuffix(rest, "```") {
		return strings.TrimSpace(strings.TrimSuffix(rest, "```"))
	}
	return trimmed
}

func (w *Workspace) inlineAIStreamRespond(ctx context.Context, ctxText, orig, draft, instruction string, onDelta func(string)) (string, error) {
	if !w.ai.Enabled() {
		return "", errors.New(theme.Tr("AI Agent 已关闭", "AI Agent is off"))
	}
	inst := strings.TrimSpace(instruction)
	src := strings.TrimSpace(orig)
	if src == "" {
		src = strings.TrimSpace(draft)
	}
	if w.ai != nil && w.ai.IsLiveProviderReady() {
		sysPrompt := "You are Block's inline writing assistant. Output ONLY the requested Markdown text without preamble, commentary, or outer triple-backtick fences."
		var userPrompt string
		if strings.TrimSpace(orig) == "" {
			userPrompt = fmt.Sprintf("Context before cursor:\n%s\n\nDraft:\n%s\n\nInstruction:\n%s", ctxText, draft, inst)
		} else {
			userPrompt = fmt.Sprintf("Surrounding context:\n%s\n\nSelected text to transform:\n%s\n\nInstruction:\n%s", ctxText, src, inst)
		}
		out, err := w.ai.StreamPrompt(ctx, sysPrompt, userPrompt, onDelta)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(out) != "" {
			return stripOuterMarkdownFence(out), nil
		}
	}
	if w.ai == nil || !w.ai.IsLiveProviderReady() {
		return "", errInlineAINotReady()
	}
	return "", errInlineAIEmpty()
}

func errInlineAINotReady() error {
	return errors.New(theme.Tr("AI 未就绪，请先在设置里配置可用的模型。", "AI is not ready. Set up a working model in Settings first."))
}

func errInlineAIEmpty() error {
	return errors.New(theme.Tr("AI 返回为空，请重试。", "AI returned nothing. Try again."))
}

func (w *Workspace) annotationAIRespond(docMarkdown string, pending []*model.Annotation) map[string]model.AnnotationReply {
	out := make(map[string]model.AnnotationReply, len(pending))
	if len(pending) == 0 || w.ai == nil || !w.ai.Enabled() {
		return out
	}

	failMsg := theme.Tr("AI 未就绪，批注已保留。请先在设置里配置模型。", "AI is not ready. Annotation kept. Set up a model in Settings.")
	if w.ai.IsLiveProviderReady() {
		type reqItem struct {
			ID         string                 `json:"id"`
			AnchorText string                 `json:"anchor_text"`
			Note       string                 `json:"note"`
			Reactions  []string               `json:"reactions,omitempty"`
			Earlier    []model.AnnotationTurn `json:"earlier,omitempty"`
		}
		items := make([]reqItem, 0, len(pending))
		for _, a := range pending {
			if a == nil {
				continue
			}
			items = append(items, reqItem{
				ID:         a.ID,
				AnchorText: a.QuotedText,
				Note:       a.Note,
				Reactions:  a.Reactions,
				Earlier:    a.Thread,
			})
		}
		payload, _ := json.MarshalIndent(items, "", "  ")
		sysPrompt := `You handle margin notes on a Markdown document. For each note decide its intent:
- "edit": the note asks to change the anchored text (rewrite, shorten, translate, fix, reformat). "text" is the full replacement for anchor_text only.
- "answer": the note asks a question or wants an opinion, explanation or check, without asking for a change. "text" is a short, direct answer in the note's language; never a rewritten version of the text.
"earlier" (when present) lists previous rounds on the same note, oldest first ({"q": note, "a": your reply}); "note" is then a follow-up to them, so read it in that context.
When unsure, prefer "answer". Return ONLY valid JSON: [{"id":"...","kind":"edit"|"answer","text":"..."}]. No markdown fences or extra prose.`
		userPrompt := fmt.Sprintf("Document Markdown:\n%s\n\nNotes:\n%s", docMarkdown, string(payload))
		raw, err := w.ai.CompletePrompt(context.Background(), sysPrompt, userPrompt)
		switch {
		case err != nil:
			failMsg = theme.Tr("AI 请求失败，批注已保留。", "AI request failed. Annotation kept.")
		case strings.TrimSpace(raw) == "":
			failMsg = theme.Tr("AI 返回为空，请重试。", "AI returned nothing. Try again.")
		default:
			failMsg = theme.Tr("AI 没有给这条批注返回可用结果，请重试。", "AI returned no usable reply for this note. Try again.")
		}
		if err == nil && strings.TrimSpace(raw) != "" {
			clean := stripOuterMarkdownFence(raw)
			type respItem struct {
				ID          string `json:"id"`
				Kind        string `json:"kind"`
				Text        string `json:"text"`
				Replacement string `json:"replacement"`
			}
			var parsed []respItem
			if json.Unmarshal([]byte(clean), &parsed) == nil {
				for _, it := range parsed {
					text := it.Text
					if strings.TrimSpace(text) == "" {
						text = it.Replacement
					}
					if strings.TrimSpace(it.ID) == "" || strings.TrimSpace(text) == "" {
						continue
					}
					kind := "edit"
					if strings.EqualFold(strings.TrimSpace(it.Kind), model.AnnotationReplyAnswer) {
						kind = model.AnnotationReplyAnswer
					}
					out[it.ID] = model.AnnotationReply{Kind: kind, Text: text}
				}
			}
		}
	}

	// Keep transport and per-item failures out of the answer and rewrite history.
	for _, a := range pending {
		if a == nil || strings.TrimSpace(out[a.ID].Text) != "" {
			continue
		}
		out[a.ID] = model.AnnotationReply{Error: failMsg}
	}
	return out
}

func (w *Workspace) wireQuickNoteCallbacks() {
	if w.quick == nil {
		return
	}
	w.quick.SetAIEnabled(w.ai.Enabled())
	st := w.State()
	w.quick.SetLastFormatColors(st.LastFormatColors)
	w.quick.OnLastFormatColorsChange = w.setLastFormatColors
	w.quick.SetRenderMarkdownCodeBlocks(st.RenderMarkdownCodeBlocks)
	w.quick.OnRenderMarkdownCodeBlocksChange = w.setRenderMarkdownCodeBlocks
	w.quick.SetInlineAIStreamResponder(func(ctx context.Context, ctxText, orig, draft, instruction string, _ func(string)) (string, error) {
		out, err := w.inlineAIStreamRespond(ctx, ctxText, orig, draft, instruction, nil)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !w.ai.Enabled() {
			return "", errors.New(theme.Tr("AI Agent 已关闭", "AI Agent is off"))
		}
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(out) == "" {
			return "", errInlineAIEmpty()
		}
		return out, nil
	})
	w.quick.CreateNote = w.createQuickNote
	w.quick.OnSavedNote = func(path string) {
		_ = w.OpenNote(path, 0)
	}
	w.quick.OnSummonSearch = func() {
		if w.searchWin != nil && modals.MarkSearchTriggered() {
			w.searchWin.Toggle()
		}
	}
	w.quick.GetGlobalSearchShortcut = func() string {
		return modals.EffectiveShortcut(w.State(), "global_summon")
	}
	w.quick.GetQuickZoom = func() float32 {
		w.mu.RLock()
		defer w.mu.RUnlock()
		if w.state.QuickEditorZoom != nil && *w.state.QuickEditorZoom > 0 {
			return *w.state.QuickEditorZoom
		}
		return 1.0
	}
	w.quick.GetQuickShortcut = func() string {
		w.mu.RLock()
		st := w.state
		w.mu.RUnlock()
		return modals.EffectiveShortcut(st, "quick_note")
	}
	w.quick.OnQuickZoomChanged = func(zoom float32) {
		z := zoom
		w.mu.Lock()
		w.state.QuickEditorZoom = &z
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			zz := z
			st.QuickEditorZoom = &zz
		})
	}
	w.quick.GetQuickBounds = func() *model.SavedWindowBounds {
		w.mu.RLock()
		defer w.mu.RUnlock()
		if w.state.QuickWindowBounds == nil {
			return nil
		}
		cp := *w.state.QuickWindowBounds
		return &cp
	}
	w.quick.OnQuickBoundsChanged = func(b model.SavedWindowBounds) {
		cp := b
		if b.DisplayID != nil {
			did := *b.DisplayID
			cp.DisplayID = &did
		}
		w.mu.Lock()
		w.state.QuickWindowBounds = &cp
		w.mu.Unlock()
		saved := cp
		w.updateStateAsync(func(st *model.AppState) {
			c := saved
			if saved.DisplayID != nil {
				did := *saved.DisplayID
				c.DisplayID = &did
			}
			st.QuickWindowBounds = &c
		})
	}
}

func (w *Workspace) wireSearchWindowCallbacks() {
	if w.searchWin == nil {
		return
	}
	w.searchWin.GetState = func() model.AppState {
		w.mu.RLock()
		defer w.mu.RUnlock()
		return w.state
	}
	w.searchWin.GetSearchZoom = func() float32 {
		w.mu.RLock()
		defer w.mu.RUnlock()
		if w.state.SearchWindowZoom != nil && *w.state.SearchWindowZoom > 0 {
			return *w.state.SearchWindowZoom
		}
		return 1.0
	}
	w.searchWin.OnSearchZoomChanged = func(zoom float32) {
		z := zoom
		w.mu.Lock()
		w.state.SearchWindowZoom = &z
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			zz := z
			st.SearchWindowZoom = &zz
		})
	}
	w.searchWin.GetSearchBounds = func() *model.SavedWindowBounds {
		w.mu.RLock()
		defer w.mu.RUnlock()
		if w.state.SearchWindowBounds == nil {
			return nil
		}
		cp := *w.state.SearchWindowBounds
		if cp.DisplayID != nil {
			did := *cp.DisplayID
			cp.DisplayID = &did
		}
		return &cp
	}
	w.searchWin.OnSearchBoundsChanged = func(b model.SavedWindowBounds) {
		cp := b
		if b.DisplayID != nil {
			did := *b.DisplayID
			cp.DisplayID = &did
		}
		w.mu.Lock()
		w.state.SearchWindowBounds = &cp
		w.mu.Unlock()
		saved := cp
		w.updateStateAsync(func(st *model.AppState) {
			c := saved
			if saved.DisplayID != nil {
				did := *saved.DisplayID
				c.DisplayID = &did
			}
			st.SearchWindowBounds = &c
		})
	}
	w.searchWin.OnSearchListWidthChanged = func(width float32) {
		v := width
		w.mu.Lock()
		w.state.SearchListWidth = &v
		w.mu.Unlock()
		w.updateStateAsync(func(st *model.AppState) {
			c := v
			st.SearchListWidth = &c
		})
	}
	w.searchWin.RecentNotesFn = w.recentNotePaths
	w.searchWin.OnOpenHit = func(hit model.SearchHit) {
		if w.OnRevealMainWindow != nil {
			w.OnRevealMainWindow()
		} else if w.win != nil {
			w.win.Restore()
			w.win.Show()
			w.win.Focus()
		}
		_ = w.OpenFromSearch(hit)
	}
}

func (w *Workspace) wireModalCallbacks() {
	w.modals.GetState = func() model.AppState {
		w.mu.RLock()
		defer w.mu.RUnlock()
		return w.state
	}
	w.modals.OnStateChanged = func(mut func(*model.AppState)) {
		if mut == nil {
			return
		}
		w.mu.RLock()
		prevState := w.state
		prevScan := w.scanOptionsLocked()
		w.mu.RUnlock()

		next, err := w.updateStateSync(mut)
		var nextScan files.ScanOptions
		if err != nil {
			files.LogWarnf("UpdateState failed: %v", err)
			w.mu.Lock()
			mut(&w.state)
			next = w.state
			nextScan = w.scanOptionsLocked()
			w.mu.Unlock()
		} else {
			w.mu.Lock()
			w.applySyncedStateLocked(next, true)
			nextScan = w.scanOptionsLocked()
			w.mu.Unlock()
		}
		applyThemeFromState(next)
		if mygo.App.IsReady() {
			switch next.Theme {
			case model.ThemeDark:
				mygo.Theme.SetSource(mygo.ThemeDark)
			case model.ThemeLight:
				mygo.Theme.SetSource(mygo.ThemeLight)
			default:
				mygo.Theme.SetSource(mygo.ThemeSystem)
			}
		}
		if prevState.Folder != next.Folder || !scanFiltersEqual(prevScan, nextScan) {
			w.RescanNotebook()
		} else if !scanOptionsEqual(prevScan, nextScan) {
			w.resortNotebook(next.Folder, nextScan, "")
		}
		if prevScan.ShowHidden != nextScan.ShowHidden && next.Folder != "" {
			w.startWatching(next.Folder)
		}
		if sup := w.Plugins(); sup != nil {
			if prevState.Theme != next.Theme || prevState.AccentColor != next.AccentColor {
				mode := string(next.Theme)
				if mode == "" {
					mode = string(model.ThemeSystem)
				}
				sup.EmitWorkspaceEvent("theme.changed", map[string]any{"theme": mode})
				w.stageCtrl.NotifyThemeChanged(mode)
				if w.pluginViewerCtrl != nil {
					w.pluginViewerCtrl.NotifyThemeChanged(theme.Ocean())
				}
			}
			if prevState.Language != next.Language {
				sup.EmitWorkspaceEvent("locale.changed", map[string]any{"locale": string(theme.Language())})
				w.stageCtrl.NotifyLocaleChanged()
			}
		}
		if prevState.Language != next.Language ||
			prevState.ShortcutSearch != next.ShortcutSearch ||
			prevState.ShortcutQuick != next.ShortcutQuick ||
			!shortcutsMapEqual(prevState.CustomShortcuts, next.CustomShortcuts) {
			if w.OnAppMenuOrHotkeysChanged != nil {
				w.OnAppMenuOrHotkeysChanged(next)
			}
		}
		if prevState.CloseToTray != next.CloseToTray || prevState.Language != next.Language {
			if w.OnCloseToTrayChanged != nil {
				w.OnCloseToTrayChanged(next)
			}
		}
		if w.searchWin != nil {
			w.searchWin.Invalidate()
		}
		if w.quick != nil {
			w.quick.RefreshStyle()
		}
		w.RequestRedraw()
	}
	w.modals.AIEnabled = w.ai.Enabled
	w.modals.RenderAISettings = func(c *ui.Context) {
		w.ai.RenderSettingsTab(c)
	}
	w.modals.CollabTab = modals.TabPluginPrefix + plugins.CollaborationEntry().ID
	w.modals.RenderCollabSettings = w.renderCollabSettings
	w.modals.OnCollabSettings = w.collabSettingsChanged
	w.modals.PluginHost = w.pluginsUI
	w.modals.SidebarWidth = &w.sidebarWidth
	w.modals.OnSidebarWidthChanged = func(nw float32) {
		clamped := min(ClampSidebarWidth(nw), w.sidebarMaxWidth())
		w.mu.Lock()
		w.sidebarWidth = clamped
		w.mu.Unlock()
		w.scheduleSaveSidebarWidth(clamped)
	}
	w.modals.SearchShortcutFn = w.runSearchPassthroughShortcut
	w.modals.OnStepAppZoom = w.StepAppZoom
	w.modals.RecentNotesFn = w.recentNotePaths
	w.modals.SetOpenFromSearchFn(func(hit model.SearchHit) {
		_ = w.OpenFromSearch(hit)
	})
	w.modals.ListHistoryFn = func(notePath string) ([]model.HistorySnapshot, error) {
		return files.ListHistorySnapshots(notePath)
	}
	w.modals.ReadHistoryFn = func(notePath, snapID string) (string, error) {
		return files.ReadHistorySnapshot(notePath, snapID)
	}
	w.modals.DiffLinesFn = func(oldText, newText string) []model.DiffLine {
		return files.DiffLines(oldText, newText)
	}
	w.modals.FeedbackNoticeFn = w.notify
	w.modals.StartFeedbackSync()
	w.modals.ExportFn = func(format model.ExportFormat, outPath string) error {
		active := w.ActiveNotePath()
		if active == "" {
			return errors.New(theme.Tr("当前没有打开的笔记", "No active note to export"))
		}
		if w.noteSourceActive(active) {
			w.syncNoteSourceBuffer()
		}
		sess := w.SessionFor(active)
		if sess == nil {
			return errors.New(theme.Tr("无法读取当前笔记", "Could not read active note"))
		}
		var prefs model.ExportPreferences
		w.mu.RLock()
		if w.state.ExportPreferences != nil {
			prefs = *w.state.ExportPreferences
		}
		w.mu.RUnlock()
		prefs.Format = format
		return markdown.ExportToFile(sess.Doc(), active, outPath, format, prefs)
	}
}

func (w *Workspace) scanOptionsLocked() files.ScanOptions {
	hideNonMD := true
	if w.state.HideNonMarkdownFiles != nil {
		hideNonMD = *w.state.HideNonMarkdownFiles
	}
	hideAssets := true
	if w.state.HideAssetsFolder != nil {
		hideAssets = *w.state.HideAssetsFolder
	}
	assetsFolder := w.state.AssetsFolder
	if strings.TrimSpace(assetsFolder) == "" {
		assetsFolder = "assets"
	}
	return files.ScanOptions{
		HideNonMarkdown: hideNonMD,
		HideAssets:      hideAssets,
		ShowHidden:      w.state.ShowHiddenFiles,
		AssetsFolder:    assetsFolder,
		IgnoredDirs:     w.IgnoredDirs(),
		FileOrder:       w.state.FileOrder,
		SortMode:        w.state.TreeSort,
	}
}

func shortcutsMapEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func scanFiltersEqual(a, b files.ScanOptions) bool {
	if a.HideNonMarkdown != b.HideNonMarkdown ||
		a.HideAssets != b.HideAssets ||
		a.ShowHidden != b.ShowHidden ||
		a.AssetsFolder != b.AssetsFolder ||
		!maps.Equal(a.IgnoredDirs, b.IgnoredDirs) {
		return false
	}
	return true
}

func scanOptionsEqual(a, b files.ScanOptions) bool {
	if !scanFiltersEqual(a, b) || a.SortMode != b.SortMode || len(a.FileOrder) != len(b.FileOrder) {
		return false
	}
	for k, listA := range a.FileOrder {
		listB, ok := b.FileOrder[k]
		if !ok || !slices.Equal(listA, listB) {
			return false
		}
	}
	return true
}

func (w *Workspace) hydrateInitialWorkspace() {
	if w.state.Folder != "" {
		if info, err := os.Stat(w.state.Folder); err == nil && info.IsDir() {
			w.RescanNotebook()
		}
	}
	persistedBindings := w.state.TabBindings
	validTabs := make([]string, 0, len(w.state.OpenTabs))
	seen := make(map[string]bool, len(w.state.OpenTabs))
	preloaded := make(map[string]model.ClassifiedFile)
	restoredBindings := make(map[string]model.VerifiedFileTarget)
	for _, p := range w.state.OpenTabs {
		if strings.TrimSpace(p) == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			continue
		}
		if pb, hasPB := persistedBindings[clean]; hasPB && (pb.ConfineRoot != "" || pb.FileIdentity != "") {
			if pb.ConfineRoot != "" {
				if pb.ConfineRel == "" || pb.RootIdentity == "" || pb.FileIdentity == "" {
					continue
				}
				cf, fInfo, fID, rInfo, rID, err := files.ClassifyFileInRoot(
					pb.ConfineRoot, pb.ConfineRel, nil, pb.RootIdentity, nil, pb.FileIdentity,
				)
				if err != nil {
					continue
				}
				seen[clean] = true
				validTabs = append(validTabs, clean)
				preloaded[clean] = cf
				restoredBindings[clean] = model.VerifiedFileTarget{
					AbsPath:         clean,
					ConfineRoot:     pb.ConfineRoot,
					ConfineRel:      pb.ConfineRel,
					ConfineRootInfo: rInfo,
					FileInfo:        fInfo,
					RootIdentity:    rID,
					FileIdentity:    fID,
					EnforceIdentity: true,
				}
				continue
			}
			f, fInfo, err := files.OpenRegularNonBlockNoFollow(clean)
			if err != nil {
				continue
			}
			okID := files.FileIdentityMatches(fInfo, f, pb.FileIdentity)
			var cf model.ClassifiedFile
			var cfErr error
			if okID {
				cf, cfErr = files.ClassifyFileHandle(clean, f, fInfo)
			}
			_ = f.Close()
			if !okID || cfErr != nil {
				continue
			}
			seen[clean] = true
			validTabs = append(validTabs, clean)
			preloaded[clean] = cf
			restoredBindings[clean] = model.VerifiedFileTarget{
				AbsPath:         clean,
				FileInfo:        fInfo,
				FileIdentity:    pb.FileIdentity,
				EnforceIdentity: true,
			}
			continue
		}
		if info, err := os.Stat(clean); err == nil && info.Mode().IsRegular() {
			seen[clean] = true
			validTabs = append(validTabs, clean)
		}
	}
	active := filepath.Clean(w.state.ActiveTab)
	if w.state.ActiveTab == "" {
		active = ""
	}
	foundActive := false
	for _, t := range validTabs {
		if t == active {
			foundActive = true
			break
		}
	}
	if !foundActive {
		if len(validTabs) > 0 {
			active = validTabs[0]
		} else {
			active = ""
		}
	}
	changed := active != w.state.ActiveTab || !slices.Equal(validTabs, w.state.OpenTabs) || len(persistedBindings) != len(restoredBindings)
	w.state.OpenTabs = validTabs
	w.state.ActiveTab = active
	if len(restoredBindings) > 0 {
		w.mu.Lock()
		if w.tabBindings == nil {
			w.tabBindings = make(map[string]model.VerifiedFileTarget, len(restoredBindings))
		}
		for k, v := range restoredBindings {
			w.tabBindings[k] = v
		}
		w.mu.Unlock()
	}
	if changed {
		w.persistTabs(validTabs, active)
	}
	w.restoreGlobalRecentNotes()
	w.restoreNotebookUIState(w.state.Folder)
	if active != "" {
		if w.state.Folder != "" && strings.HasPrefix(active, w.state.Folder+string(filepath.Separator)) {
			dir := filepath.Dir(active)
			for dir != "" && dir != w.state.Folder && strings.HasPrefix(dir, w.state.Folder) {
				w.sidebarUI.ExpandedDirs[dir] = true
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
		if cf, ok := preloaded[active]; ok {
			b := restoredBindings[active]
			noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(active, w.state.Folder)
			prep := model.PreparedTabTarget{
				TabPath:           active,
				Verified:          b,
				NoteDir:           noteDir,
				NoteDirInfo:       noteDirInfo,
				ProjRoot:          projRoot,
				ProjRootInfo:      projRootInfo,
				NoteBelongsToProj: belongs,
			}
			w.installClassifiedTabPrepared(active, cf, &b, &prep, true)
		} else {
			_ = w.ensureTabLoaded(active)
		}
		w.nav.Push(active)
		w.recentNotes.Touch(active)
	}
	if w.state.Folder != "" {
		notes, dirs := countWorkspaceEntries(w.Entries())
		files.LogInfof("workspace opened: folder=%s notes=%d dirs=%d tabs=%d", w.state.Folder, notes, dirs, len(validTabs))
	}
}

func countWorkspaceEntries(entries []model.FileEntry) (notes, dirs int) {
	for _, entry := range entries {
		if entry.IsDir {
			dirs++
			n, d := countWorkspaceEntries(entry.Children)
			notes += n
			dirs += d
			continue
		}
		notes++
	}
	return notes, dirs
}

func openKindName(kind model.OpenKind) string {
	switch kind {
	case model.OpenKindMarkdown:
		return "markdown"
	case model.OpenKindSource:
		return "source"
	case model.OpenKindPreview:
		return "preview"
	case model.OpenKindBlocked:
		return "blocked"
	default:
		return "unknown"
	}
}

// AttachWindow binds the main *mygo.Window and starts folder file watching.
func (w *Workspace) AttachWindow(win *mygo.Window) {
	w.mu.Lock()
	w.win = win
	w.mu.Unlock()

	if win != nil {
		w.attachAppLifecycleHooks()
		if !w.startup.deferred {
			w.ReconcileExternalChanges("startup")
			w.offerRecoveryCopy()
		}
		win.OnMove(func() { w.scheduleSaveMainBounds() })
		win.OnResize(func() { w.scheduleSaveMainBounds() })
		win.OnMaximize(func() { w.scheduleSaveMainBounds() })
		win.OnUnmaximize(func() { w.scheduleSaveMainBounds() })
		win.OnEnterFullScreen(func() {
			w.scheduleSaveMainBounds()
			w.resetWebBlocks()
			w.RequestRedraw()
		})
		win.OnLeaveFullScreen(func() {
			w.scheduleSaveMainBounds()
			w.resetWebBlocks()
			w.RequestRedraw()
		})
		win.OnHide(func() {
			w.closeIntroPlayer()
			w.FlushWindowBounds()
		})
		win.OnClosed(func() {
			w.mu.Lock()
			if w.win == win {
				w.win = nil
			}
			w.mu.Unlock()
			w.CleanupPluginStage()
		})
		win.OnFileDrop(w.handleWindowFileDrop)
		bui.SetWindowFullscreenProvider(
			func() bool {
				if cur := w.Window(); cur != nil {
					return cur.IsFullScreen()
				}
				return false
			},
			func(fs bool) {
				if cur := w.Window(); cur != nil && cur.IsFullScreen() != fs {
					cur.SetFullScreen(fs)
				}
			},
		)
		if bui.CustomWindowControls() {
			bui.SetWindowControlHooks(bui.WindowControlHooks{
				IsMaximized: func() bool {
					cur := w.Window()
					return cur != nil && cur.IsMaximized()
				},
				Minimize: func() {
					if cur := w.Window(); cur != nil {
						cur.Minimize()
					}
				},
				ToggleMaximize: func() {
					if cur := w.Window(); cur != nil {
						cur.ToggleMaximize()
					}
				},
				Close: func() {
					if cur := w.Window(); cur != nil {
						cur.Close()
					}
				},
			})
		}
	}
}

// Window returns the bound *mygo.Window (may be nil in unit tests).
func (w *Workspace) Window() *mygo.Window {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.win
}

// CleanupPluginStage destroys any active plugin WebView stage and HTML preview WebViews.
func (w *Workspace) CleanupPluginStage() {
	if w == nil {
		return
	}
	if w.stageCtrl != nil {
		w.stageCtrl.Destroy()
	}
	if w.htmlPreviewCtrl != nil {
		w.htmlPreviewCtrl.DestroyAll()
	}
	if w.pluginViewerCtrl != nil {
		w.pluginViewerCtrl.DestroyAll()
	}
	w.mu.Lock()
	var pdfSurfs []*TabSurface
	for _, sf := range w.surfaces {
		if sf != nil && sf.IsPDF {
			pdfSurfs = append(pdfSurfs, sf)
		}
	}
	w.mu.Unlock()
	for _, sf := range pdfSurfs {
		sf.releasePDF()
	}
}

// NotifyPluginStageThemeChanged notifies open WebViews of theme updates.
func (w *Workspace) NotifyPluginStageThemeChanged() {
	if w == nil {
		return
	}
	if w.htmlPreviewCtrl != nil {
		w.htmlPreviewCtrl.NotifyThemeChanged(theme.Ocean())
	}
	if w.pluginViewerCtrl != nil {
		w.pluginViewerCtrl.NotifyThemeChanged(theme.Ocean())
	}
	if w.stageCtrl == nil {
		return
	}
	mode := string(w.State().Theme)
	if mode == "" {
		mode = string(model.ThemeSystem)
	}
	w.stageCtrl.NotifyThemeChanged(mode)
}

// RenderHTMLPreview renders the native WebView preview (or headless placeholder) for a WebView-backed TabSurface.
func (w *Workspace) RenderHTMLPreview(c *ui.Context, pal theme.Palette, surf *TabSurface) {
	if w == nil || w.htmlPreviewCtrl == nil || surf == nil {
		return
	}
	path := surf.Path
	isHTML := surf.IsHTML
	ctrl := w.htmlPreviewCtrl
	onOpenBrowser := func() {
		if path == "" {
			return
		}
		// 预览里点进了外部网页，就把那个网页交给系统浏览器。
		if ext := ctrl.ExternalURL(path); ext != "" {
			go func(u string) { _ = mygo.Shell.OpenExternal(u) }(ext)
			return
		}
		if !mygo.App.IsReady() {
			c.OpenURL(LocalFileURL(path))
			return
		}
		go func(target string) {
			if isHTML {
				if err := openFileInDefaultBrowser(target); err != nil {
					files.LogWarnf("open html in default browser failed: path=%s err=%v", target, err)
				}
				return
			}
			if err := mygo.Shell.OpenPath(target); err != nil {
				files.LogWarnf("open file in default app failed: path=%s err=%v", target, err)
			}
		}(path)
	}
	var onSwitchSource func()
	if surf.IsHTML && surf.HasSource {
		onSwitchSource = func() {
			surf.HTMLShowSource = true
			surf.RequestFocus()
			w.RequestRedraw()
		}
	} else if surf.IsSVG && surf.HasSource {
		onSwitchSource = func() {
			surf.SVGShowSource = true
			surf.RequestFocus()
			w.RequestRedraw()
		}
	}
	w.htmlPreviewCtrl.Render(c, pal, surf, surf.HTMLPreviewRev, onOpenBrowser, onSwitchSource)
}

func (w *Workspace) activePluginStage() *plugins.ActiveStage {
	if sup := w.Plugins(); sup != nil {
		return sup.ActiveStage()
	}
	return nil
}

// AI returns the workspace's AI Controller.
func (w *Workspace) AI() *ai.Controller { return w.ai }

// Export returns the workspace's full-window 12-theme Export Controller.
func (w *Workspace) Export() *export.Controller { return w.exportCtrl }

// Modals returns the workspace's Modals & Settings Manager.
func (w *Workspace) Modals() *modals.Manager { return w.modals }

// QuickNote returns the workspace's Quick Note floating window controller.
func (w *Workspace) QuickNote() *modals.QuickNoteController { return w.quick }

// SearchWindow returns the workspace's standalone floating search window controller.
func (w *Workspace) SearchWindow() *modals.SearchWindowController { return w.searchWin }

// Codec returns the workspace's MarkdownCodec.
func (w *Workspace) Codec() *markdown.Codec { return w.codec }

// PendingRecoveryDraft returns any unsaved crash-recovery draft found on startup.
func (w *Workspace) PendingRecoveryDraft() (notePath string, content string, ok bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.recovery == nil {
		return "", "", false
	}
	return w.recovery.Path, w.recovery.Source, true
}

// ApplyPendingRecoveryDraft restores the startup crash-recovery draft into its note and clears the draft file.
func (w *Workspace) ApplyPendingRecoveryDraft() (string, error) {
	path, err := w.applyRecoveryDraft()
	if path != "" && err == nil {
		_ = w.OpenNote(path, 0)
	}
	return path, err
}

func (w *Workspace) applyRecoveryDraft() (string, error) {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	w.mu.RLock()
	draft := w.recovery
	w.mu.RUnlock()
	if draft == nil {
		return "", nil
	}
	p, content, version := draft.Path, draft.Source, draft.DiskVersion
	if version == nil {
		return p, errors.New(theme.Tr("此恢复草稿缺少原始版本，请保留草稿并手动合并", "The recovery draft needs to be merged manually"))
	}
	if w.isNoteEditorDirty(p) {
		return p, plugins.ErrNoteConflict
	}
	if err := files.CheckTextVersion(p, *version); err != nil {
		return p, err
	}
	// Recheck the original version at publication, not just before reading
	// its encoding. A concurrent writer must leave the draft recoverable.
	binding, bound := w.tabBinding(p)
	enc := draft.Encoding
	body, bom := strings.CutPrefix(content, "\ufeff")
	params := sourceWriteParams{path: p, bom: bom, encoding: enc, expectedFP: *version,
		binding: binding, hasBind: bound && (binding.ConfineRoot != "" || binding.EnforceIdentity)}
	fp, info, id, size, _, err := writeSourceTextToDisk(params, body, nil)
	if err != nil {
		return p, err
	}
	w.updateTabBindingIdentity(p, info, id)
	if files.IsMarkdown(p) && enc == model.TextEncodingUTF8 {
		w.mu.RLock()
		previous := w.surfaces[p]
		w.mu.RUnlock()
		w.finishMarkdownWrite(p, content, fp, previous)
	} else {
		surface := writtenNoteSurface(p, content, fp)
		surface.Source.Encoding, surface.FileSize = enc, size
		w.installWrittenSurface(p, surface)
		w.RescanNotebook()
		w.RequestRedraw()
	}
	w.clearRecoveredDraft(draft)
	return p, nil
}

// DismissPendingRecoveryDraft discards the startup crash-recovery draft.
func (w *Workspace) DismissPendingRecoveryDraft() {
	w.mu.RLock()
	draft := w.recovery
	w.mu.RUnlock()
	w.clearRecoveredDraft(draft)
}

func (w *Workspace) clearRecoveredDraft(draft *files.RecoveryDraft) {
	if draft == nil {
		return
	}
	w.mu.Lock()
	if w.recovery == draft {
		w.recovery = nil
	}
	w.mu.Unlock()
	draft.Clear()
	w.RequestRedraw()
}

// State returns a snapshot of the persisted AppState.
func (w *Workspace) State() model.AppState {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.state
}

// Tabs returns the open tab paths in order.
func (w *Workspace) Tabs() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return append([]string(nil), w.state.OpenTabs...)
}

// Entries returns the current notebook FileEntry tree.
func (w *Workspace) Entries() []model.FileEntry {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return append([]model.FileEntry(nil), w.entries...)
}

// SurfaceFor returns the non-Markdown *TabSurface for path if path is a non-Markdown open file.
func (w *Workspace) SurfaceFor(path string) *TabSurface {
	if path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	w.mu.RLock()
	surf := w.surfaces[clean]
	_, hasSess := w.sessions[clean]
	pending := w.startup.pendingNote == clean
	w.mu.RUnlock()
	if surf != nil || hasSess {
		return surf
	}
	if pending || w.isStartupEmptyShell() || w.loader != nil && w.loader.isLoading(clean) {
		return nil
	}
	_ = w.ensureTabLoaded(clean)
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.surfaces[clean]
}

// SessionFor returns the active *editor.Session for path (nil for non-Markdown surfaces).
func (w *Workspace) SessionFor(path string) *editor.Session {
	if path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	w.mu.RLock()
	sess := w.sessions[clean]
	_, hasSurf := w.surfaces[clean]
	pending := w.startup.pendingNote == clean
	w.mu.RUnlock()
	if sess != nil || hasSurf {
		return sess
	}
	if pending || w.isStartupEmptyShell() || w.loader != nil && w.loader.isLoading(clean) {
		return nil
	}
	_ = w.ensureTabLoaded(clean)
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.sessions[clean]
}

// ActiveSession returns the *editor.Session of the currently active tab, or nil.
func (w *Workspace) ActiveSession() *editor.Session {
	return w.SessionFor(w.ActiveNotePath())
}

// ActiveSurface returns the non-Markdown *TabSurface of the currently active tab, or nil.
func (w *Workspace) ActiveSurface() *TabSurface {
	return w.SurfaceFor(w.ActiveNotePath())
}

func capturePathScopeAnchor(tabPath, projRoot string) (noteDir string, noteDirInfo os.FileInfo, cleanProj string, projRootInfo os.FileInfo, noteBelongsToProj bool) {
	if strings.TrimSpace(tabPath) != "" {
		noteDir = filepath.Clean(filepath.Dir(tabPath))
		if st, err := os.Stat(noteDir); err == nil && st.IsDir() {
			noteDirInfo = st
		}
	}
	if strings.TrimSpace(projRoot) != "" {
		cleanProj = filepath.Clean(projRoot)
		if st, err := os.Stat(cleanProj); err == nil && st.IsDir() {
			projRootInfo = st
		}
	}
	if noteDir != "" && cleanProj != "" {
		if rel, err := filepath.Rel(cleanProj, noteDir); err == nil && (rel == "." || filepath.IsLocal(rel)) {
			noteBelongsToProj = true
		} else if realProj, errP := filepath.EvalSymlinks(cleanProj); errP == nil && realProj != "" {
			if realNote, errN := filepath.EvalSymlinks(noteDir); errN == nil && realNote != "" {
				if relR, errR := filepath.Rel(realProj, realNote); errR == nil && (relR == "." || filepath.IsLocal(relR)) {
					noteBelongsToProj = true
				}
			}
		}
	}
	return
}

func (w *Workspace) ensureTabLoaded(path string) error {
	clean := filepath.Clean(path)
	w.mu.RLock()
	if _, ok := w.sessions[clean]; ok {
		w.mu.RUnlock()
		return nil
	}
	if _, ok := w.surfaces[clean]; ok {
		w.mu.RUnlock()
		return nil
	}
	binding, hasBind := w.tabBindings[clean]
	folder := w.state.Folder
	w.mu.RUnlock()

	res := w.loadNotePayloadBackground(context.Background(), clean, binding, hasBind, folder)
	if res.err != nil {
		return res.err
	}
	w.installPreparedNoteOnMain(res)
	return nil
}

func (w *Workspace) tabBinding(path string) (model.VerifiedFileTarget, bool) {
	clean := filepath.Clean(path)
	w.mu.RLock()
	b, ok := w.tabBindings[clean]
	w.mu.RUnlock()
	return b, ok
}

func (w *Workspace) updateTabBindingIdentity(path string, info os.FileInfo, id string) {
	if info == nil && id == "" {
		return
	}
	clean := filepath.Clean(path)
	var persistTabs []string
	var persistActive string
	needPersist := false
	w.mu.Lock()
	b, ok := w.tabBindings[clean]
	if !ok {
		b = model.VerifiedFileTarget{AbsPath: clean}
	}
	if info != nil {
		b.FileInfo = info
	}
	if id != "" {
		b.FileIdentity = id
	}
	if w.tabBindings == nil {
		w.tabBindings = make(map[string]model.VerifiedFileTarget)
	}
	w.tabBindings[clean] = b
	if b.ConfineRoot != "" || b.EnforceIdentity {
		needPersist = true
		persistTabs = append([]string(nil), w.state.OpenTabs...)
		persistActive = w.state.ActiveTab
	}
	w.mu.Unlock()
	if needPersist {
		w.persistTabs(persistTabs, persistActive)
	}
}

func (w *Workspace) readTabDiskNote(path string) (string, int64, error) {
	if b, ok := w.tabBinding(path); ok {
		if b.ConfineRoot != "" {
			return files.ReadNoteInRoot(b.ConfineRoot, b.ConfineRel, b.ConfineRootInfo, b.FileInfo)
		}
		if b.EnforceIdentity && b.FileInfo != nil {
			return files.ReadNoteChecked(path, b.FileInfo)
		}
	}
	return files.ReadNote(path)
}

func (w *Workspace) installClassifiedTab(clean string, cf model.ClassifiedFile) {
	w.installClassifiedTabPrepared(clean, cf, nil, nil, false)
}

func (w *Workspace) installClassifiedTabPrepared(clean string, cf model.ClassifiedFile, verified *model.VerifiedFileTarget, prep *model.PreparedTabTarget, preloaded bool) {
	files.LogInfof("note opened: path=%s bytes=%d kind=%s", clean, cf.RawSize, openKindName(cf.Kind))
	if cf.Kind == model.OpenKindMarkdown {
		doc := w.codec.Parse(cf.Text)
		sess := w.newEditorSession(clean, doc)
		sess.SetDiskFingerprint(files.TextFingerprint(cf.Text, false))
		if prep != nil {
			sess.SetPathScopeAnchor(prep.NoteDir, prep.NoteDirInfo, prep.ProjRoot, prep.ProjRootInfo, prep.NoteBelongsToProj)
		}
		w.mu.Lock()
		if oldSess := w.sessions[clean]; oldSess != nil && oldSess != sess {
			defer oldSess.Close()
		}
		if w.noteSourceActiveLocked(clean) {
			w.noteSource = noteSourceView{}
		}
		delete(w.surfaces, clean)
		w.sessions[clean] = sess
		if verified != nil {
			if w.tabBindings == nil {
				w.tabBindings = make(map[string]model.VerifiedFileTarget)
			}
			v := *verified
			v.AbsPath = clean
			w.tabBindings[clean] = v
			w.setTabFileInfoLocked(clean, v.FileInfo)
		} else {
			delete(w.tabBindings, clean)
		}
		w.mu.Unlock()
		return
	}

	var surf *TabSurface
	if preloaded {
		surf = NewTabSurfacePreloaded(clean, cf)
	} else {
		surf = NewTabSurface(clean, cf)
	}
	w.installTabSurface(clean, surf, verified)
}

func (w *Workspace) installTabSurface(clean string, surf *TabSurface, verified *model.VerifiedFileTarget) {
	w.bindSurfaceCallbacks(surf)
	surf.pluginMenu = func(m *ui.Menu) {
		if w.ActiveSurface() == surf {
			w.pluginFileMenu(m)
		}
	}
	surf.onSaveStatus = func(msg string) { w.showSourceSaveStatus(surf, msg) }
	surf.GetBinding = func() (model.VerifiedFileTarget, bool) {
		b, ok := w.tabBinding(surf.Path)
		// Ordinary paths may follow an existing symlink, but the resolved
		// inode must still match the snapshot that the user edited.
		return b, ok && (b.ConfineRoot != "" || b.EnforceIdentity)
	}
	surf.OnSavedIdentity = func(newInfo os.FileInfo, newID string) {
		w.updateTabBindingIdentity(surf.Path, newInfo, newID)
		if sup := w.Plugins(); sup != nil && !files.IsMarkdown(surf.Path) {
			sup.NotifyFileSaved(surf.pluginEditSource, surf.Path, surf.pluginEditKind())
		}
		if files.IsMarkdown(surf.Path) {
			w.bumpDiskWriteSeq(surf.Path)
			w.notifyPluginNoteSaved(surf.Path)
		}
	}
	w.mu.Lock()
	if oldSess := w.sessions[clean]; oldSess != nil {
		delete(w.sessions, clean)
		delete(w.lastDiskMarkdown, clean)
		defer oldSess.Close()
	}
	if w.noteSourceActiveLocked(clean) {
		w.noteSource = noteSourceView{}
	}
	w.surfaces[clean] = surf
	if verified != nil {
		if w.tabBindings == nil {
			w.tabBindings = make(map[string]model.VerifiedFileTarget)
		}
		v := *verified
		v.AbsPath = clean
		w.tabBindings[clean] = v
		w.setTabFileInfoLocked(clean, v.FileInfo)
	} else {
		delete(w.tabBindings, clean)
	}
	w.mu.Unlock()
}

// OpenExportStage opens the full-window 12-theme A-Export stage for the active Markdown note.
func (w *Workspace) OpenExportStage() bool {
	active := w.ActiveNotePath()
	if active == "" {
		return false
	}
	if w.noteSourceActive(active) {
		w.syncNoteSourceBuffer()
	}
	sess := w.SessionFor(active)
	if sess == nil {
		return false
	}
	wholeDoc, selectionDoc := sess.Doc(), sess.SelectedDoc()
	w.FlushDirtySessions()
	if selectionDoc == nil && !sess.Dirty() {
		if diskText, _, err := w.readTabDiskNote(active); err == nil && diskText != sess.Markdown() {
			wholeDoc = w.codec.Parse(diskText)
		}
	}
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	w.modals.CloseSettings()
	w.historyView.Close()

	title := noteDisplayTitle(active, false)
	w.exportCtrl.OpenWithSelection(title, active, wholeDoc, selectionDoc)
	w.RequestRedraw()
	return true
}

// IsPageHistoryOpen reports whether the full-window Page History stage is currently open.
func (w *Workspace) IsPageHistoryOpen() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.historyView != nil && w.historyView.Open
}

// OpenPageHistory opens the full-window Page History stage (`app_history_view.rs` 1:1) for the active Markdown note.
func (w *Workspace) OpenPageHistory() bool {
	active := w.ActiveNotePath()
	if active == "" {
		return false
	}
	if w.noteSourceActive(active) {
		w.syncNoteSourceBuffer()
	}
	sess := w.SessionFor(active)
	if sess == nil {
		return false
	}
	if err := w.FlushDirtySessions(); err != nil {
		return false
	}
	curText, fingerprint, err := w.readTabDiskNote(active)
	if err != nil {
		w.setNotice(err.Error())
		return false
	}
	if fingerprint != sess.DiskFingerprint() {
		doc := w.codec.Parse(curText)
		diskEditor := w.codec.Serialize(doc)
		sess.SetDiskFingerprint(fingerprint)
		if sess.Markdown() == diskEditor {
			sess.MarkSaved()
		} else {
			sess.ApplyExternalDoc(doc, diskEditor)
		}
		w.mu.Lock()
		w.bumpDiskWriteSeqLocked(active)
		delete(w.lastDiskMarkdown, filepath.Clean(active))
		w.mu.Unlock()
	}
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	w.modals.CloseSettings()
	w.exportCtrl.Close()

	snaps, err := files.ListHistorySnapshots(active)
	if err == nil && len(snaps) == 0 {
		// Ensure at least one baseline snapshot exists when opening history on an existing note.
		if _, err = files.RecordHistorySnapshot(active, curText, model.HistoryCurrentVersion); err == nil {
			snaps, err = files.ListHistorySnapshots(active)
		}
	}
	if err != nil {
		w.setNotice(err.Error())
		return false
	}

	w.mu.Lock()
	w.historyView.OpenForNote(
		active,
		curText,
		snaps,
		func(id string) (string, error) {
			return files.ReadHistorySnapshot(active, id)
		},
		files.DiffHistoryLines,
	)
	w.mu.Unlock()
	w.RequestRedraw()
	return true
}

// ClosePageHistory exits the full-window Page History stage.
func (w *Workspace) ClosePageHistory() {
	w.mu.Lock()
	if w.historyView != nil {
		w.historyView.Close()
	}
	w.mu.Unlock()
	w.RequestRedraw()
}

// --- model.WorkspaceHost implementation ---

func (w *Workspace) ActiveNotebook() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.state.Folder
}

func (w *Workspace) Notebooks() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return append([]string(nil), w.state.Notebooks...)
}

func (w *Workspace) ActiveNotePath() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.state.ActiveTab
}

func (w *Workspace) ListNotebookFiles(root string) ([]model.FileEntry, error) {
	target := strings.TrimSpace(root)
	w.mu.RLock()
	if target == "" {
		target = w.state.Folder
	}
	opts := w.scanOptionsLocked()
	w.mu.RUnlock()
	if target == "" {
		return nil, nil
	}
	return files.ScanNotebook(target, opts)
}

func (w *Workspace) warmSearchIndexAsync(refresh bool) {
	if bui.IsProbeEnabled() {
		return
	}
	w.mu.RLock()
	var roots []string
	if w.state.Folder != "" {
		roots = append(roots, w.state.Folder)
	}
	roots = append(roots, w.state.Notebooks...)
	opts := w.scanOptionsLocked()
	w.mu.RUnlock()
	if len(roots) == 0 {
		return
	}
	if refresh {
		files.RefreshSearchIndexAsync(roots, opts, nil)
	} else {
		files.WarmSearchIndexAsync(roots, opts)
	}
}

func (w *Workspace) SearchWorkspace(query string, allNotebooks bool) ([]model.SearchHit, error) {
	w.mu.RLock()
	var roots []string
	if allNotebooks {
		if w.state.Folder != "" {
			roots = append(roots, w.state.Folder)
		}
		roots = append(roots, w.state.Notebooks...)
	} else if w.state.Folder != "" {
		roots = append(roots, w.state.Folder)
	}
	opts := w.scanOptionsLocked()
	w.mu.RUnlock()
	return files.SearchNotebooks(roots, query, opts)
}

func pathWithinRoot(absPath, root string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(absPath) == "" {
		return false
	}
	cleanP := filepath.Clean(absPath)
	cleanR := filepath.Clean(root)
	return cleanP == cleanR || strings.HasPrefix(cleanP, cleanR+string(filepath.Separator))
}

// OpenFromSearch opens a search hit, switching to the owning notebook if it belongs to another loaded folder.
func (w *Workspace) OpenFromSearch(hit model.SearchHit) error {
	if strings.TrimSpace(hit.Path) == "" {
		return errors.New("empty note path")
	}
	clean := filepath.Clean(hit.Path)
	w.modals.CloseSearch()
	w.mu.RLock()
	curFolder := w.state.Folder
	notebooks := append([]string(nil), w.state.Notebooks...)
	w.mu.RUnlock()

	var fallback string
	if !pathWithinRoot(clean, curFolder) {
		var bestNotebook string
		for _, nb := range notebooks {
			if pathWithinRoot(clean, nb) && len(filepath.Clean(nb)) > len(bestNotebook) {
				bestNotebook = filepath.Clean(nb)
			}
		}
		if bestNotebook != "" {
			if err := w.setNotebook(bestNotebook, true); err != nil {
				return err
			}
			fallback = w.ActiveNotePath()
		}
	}
	err := w.openNoteTarget(clean, tabOpenOptions{
		newTab: true, recordNav: true, jump: noteJump{hit: &hit},
	})
	if err != nil && fallback != "" && fallback == w.ActiveNotePath() {
		_ = w.ensureTabLoaded(fallback)
	}
	return err
}

func (w *Workspace) ReadNote(absPath string) (string, error) {
	clean := filepath.Clean(absPath)
	w.mu.RLock()
	sess := w.sessions[clean]
	surf := w.surfaces[clean]
	w.mu.RUnlock()
	if sess != nil {
		return sess.Markdown(), nil
	}
	if surf != nil && surf.IsEditableSource() {
		return surf.CurrentText(), nil
	}
	content, _, err := files.ReadNote(clean)
	if err != nil {
		files.LogErrorf("note read failed: path=%s err=%v", clean, err)
	}
	return content, err
}

// A quick note is always a new file. Never pass an occupied path through
// the overwrite path, even when its bytes match the text being saved.
func (w *Workspace) createQuickNote(path, content string) error {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(path)
	if _, err := dir.Lstat(name); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	w.mu.RLock()
	inUse := w.sessions[path] != nil || w.surfaces[path] != nil
	w.mu.RUnlock()
	if inUse {
		return os.ErrExist
	}
	w.markSelfWriteWindow(800 * time.Millisecond)
	expected := ""
	created, err := files.WriteNoteConditionalAt(dir, name, content, &expected, os.ErrExist)
	if err != nil {
		return err
	}
	if !created {
		return os.ErrExist
	}
	files.NotifySearchIndexFileChanged(path, []byte(content))
	w.finishMarkdownWrite(path, content, files.TextFingerprint(content, false), nil)
	return nil
}

func (w *Workspace) WriteNote(absPath string, content string) error {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	return w.writeNoteLocked(absPath, content)
}

func (w *Workspace) writeNoteLocked(absPath, content string) error {
	clean := filepath.Clean(absPath)
	w.mu.RLock()
	previous := w.surfaces[clean]
	w.mu.RUnlock()
	if previous != nil && previous.IsEditableSource() && previous.IsDirty() {
		return plugins.ErrNoteConflict
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o755); err != nil {
		files.LogErrorf("note save failed: path=%s bytes=%d err=%v", clean, len(content), err)
		return err
	}
	if !files.IsMarkdown(clean) {
		w.mu.RLock()
		existingSurf := w.surfaces[clean]
		w.mu.RUnlock()
		binaryPlist := (existingSurf != nil && existingSurf.Source.BinaryPlist) || (existingSurf == nil && files.IsBinaryPlistFile(clean))
		if binaryPlist {
			if _, _, err := files.WriteBinaryPlistAtomic(clean, content); err != nil {
				files.LogErrorf("note save failed: path=%s bytes=%d err=%v", clean, len(content), err)
				return err
			}
		} else {
			target, _ := w.tabBinding(clean)
			target.AbsPath = clean
			var src *model.SourceFile
			if existingSurf != nil {
				if existingSurf.IsEditableSource() {
					src = &existingSurf.Source
				}
			} else {
				cf, info, id, err := files.ClassifyFileWithInfo(clean)
				switch {
				case errors.Is(err, os.ErrNotExist):
					src = &model.SourceFile{}
				case err != nil:
					return err
				default:
					src = cf.Source
					target.FileInfo, target.FileIdentity = info, id
				}
			}
			if src == nil || src.ReadOnly || src.BinaryPlist {
				return errors.New(theme.Tr("无法确定原文件编码，未覆盖", "Cannot determine the original encoding. File not overwritten."))
			}
			if src.Encoding != model.TextEncodingUTF8 {
				return w.writeEncodedSource(target, content, src)
			}
			if _, _, err := files.WriteSourceFileAtomic(clean, content, src.BOM, src.Encoding); err != nil {
				files.LogErrorf("note save failed: path=%s bytes=%d err=%v", clean, len(content), err)
				return err
			}
		}
		if cf, err := files.ClassifyFile(clean); err == nil {
			ns := NewTabSurface(clean, cf)
			w.bindSurfaceCallbacks(ns)
			w.mu.Lock()
			w.surfaces[clean] = ns
			w.mu.Unlock()
		}
		w.RescanNotebook()
		w.RequestRedraw()
		return nil
	}

	fingerprint, err := files.WriteNoteAtomic(clean, content)
	if err != nil {
		files.LogErrorf("note save failed: path=%s bytes=%d err=%v", clean, len(content), err)
		return err
	}
	files.ClearRecovery(clean)
	w.finishMarkdownWrite(clean, content, fingerprint, previous)
	return nil
}

func (w *Workspace) finishMarkdownWrite(clean, content string, fingerprint int64, previous *TabSurface) {
	_, _ = files.RecordHistorySnapshot(clean, content, model.HistorySaved)

	if files.PreferSourceEditor(content) || previous != nil && previous.IsEditableSource() {
		if info, statErr := os.Lstat(clean); statErr == nil && info.Mode().IsRegular() {
			w.updateTabBindingIdentity(clean, info, files.PathIdentity(clean))
		}
		w.installWrittenNoteSource(clean, content, fingerprint)
	} else {
		doc := w.codec.Parse(content)
		w.mu.Lock()
		delete(w.surfaces, clean)
		if sess, ok := w.sessions[clean]; ok {
			sess.SetDoc(doc)
			sess.MarkSaved()
		} else {
			w.sessions[clean] = w.newEditorSessionWithOutlineView(clean, doc, w.state.OutlineView, w.state.LastFormatColors, w.state.ShowNoteTitleOn(), w.state.RenderMarkdownCodeBlocks)
		}
		w.sessions[clean].SetDiskFingerprint(fingerprint)
		w.bumpDiskWriteSeqLocked(clean)
		delete(w.lastDiskMarkdown, clean)
		w.mu.Unlock()
	}
	w.NotifyCollabDiskSaved(clean)

	w.RescanNotebook()
	w.notifyPluginNoteSaved(clean)
	w.RequestRedraw()
}

// Plugins returns the decoupled plugin Supervisor, or nil if uninitialized.
func (w *Workspace) Plugins() *plugins.Supervisor {
	if w.pluginsUI == nil {
		return nil
	}
	return w.pluginsUI.Supervisor()
}

// IgnoredDirs supplies the shared workspace filter to the search windows.
func (w *Workspace) IgnoredDirs() map[string]struct{} {
	if sup := w.Plugins(); sup != nil {
		return sup.IgnoredDirs()
	}
	return nil
}

func (w *Workspace) notifyPluginNoteSaved(absPath string) {
	if sup := w.Plugins(); sup != nil {
		source := ""
		if w.pluginUI != nil {
			source = w.pluginUI.takeInsertSource(absPath)
		}
		sup.NotifyNoteSavedFrom(source, absPath)
		if w.noteSourceActive(absPath) || w.SurfaceFor(absPath) != nil {
			sup.NotifyFileSaved(source, absPath, "source")
		}
	}
}

// HandlePluginURI routes an inbound block://plugin/<id>/<action>?... or
// blockmd://plugin/<id>/<action>?... deep link to the target plugin asynchronously.
func (w *Workspace) HandlePluginURI(rawURL string) {
	sup := w.Plugins()
	if sup == nil {
		return
	}
	go func() {
		if err := sup.DispatchPluginURI(rawURL); err != nil {
			files.LogWarnf("plugin uri dispatch failed: %v", err)
		}
	}()
}

// openSessionPathLocked maps a plugin-supplied path to the key of an open
// session for the same file. On case-insensitive volumes "Notes/A.md" and
// "notes/a.md" are one file, and the dirty check must see the open tab.
// Caller holds w.mu.
func (w *Workspace) openSessionPathLocked(absPath string) string {
	if w.sessions[absPath] != nil || w.surfaces[absPath] != nil {
		return absPath
	}
	same := func(key string) bool {
		if !strings.EqualFold(key, absPath) {
			return false
		}
		target, err := os.Stat(absPath)
		if err != nil {
			return false
		}
		fi, err := os.Stat(key)
		return err == nil && os.SameFile(fi, target)
	}
	for key := range w.sessions {
		if same(key) {
			return key
		}
	}
	for key := range w.surfaces {
		if same(key) {
			return key
		}
	}
	return absPath
}

func (w *Workspace) applyPluginNoteWrite(absPath, content string, write func() (bool, error)) (bool, error) {
	apply := func() (bool, error) {
		w.bgSaveMu.Lock()
		defer w.bgSaveMu.Unlock()
		w.mu.RLock()
		absPath = w.openSessionPathLocked(absPath)
		w.mu.RUnlock()
		if w.isNoteEditorDirty(absPath) {
			return false, plugins.ErrNoteConflict
		}
		changed, err := write()
		if err == nil && changed {
			w.syncRewrittenNotes(map[string]string{absPath: content})
		}
		return changed, err
	}
	var changed bool
	err := errors.New("editor is unavailable for plugin writes")
	if mygo.App.IsReady() {
		mygo.RunOnMain(func() { changed, err = apply() })
	} else {
		changed, err = apply()
	}
	if changed {
		_, _ = files.RecordHistorySnapshot(absPath, content, model.HistoryPluginSave)
		w.RescanNotebook()
		w.RequestRedraw()
	}
	return changed, err
}

// applyPluginNoteTrash moves a plugin-targeted file to Trash only when no open
// editor holds unsaved or diverged content for it, then closes its tabs.
func (w *Workspace) applyPluginNoteTrash(pluginID, absPath string, verify, trash func() error) error {
	trashedPath := absPath
	apply := func() error {
		w.bgSaveMu.Lock()
		defer w.bgSaveMu.Unlock()
		w.mu.RLock()
		sessPath := w.openSessionPathLocked(absPath)
		w.mu.RUnlock()
		if w.isNoteEditorDirty(sessPath) {
			return plugins.ErrNoteConflict
		}
		if err := verify(); err != nil {
			return err
		}
		if err := trash(); err != nil {
			return err
		}
		trashedPath = sessPath
		w.removeClosedOrDeletedPath(sessPath)
		return nil
	}
	err := errors.New("editor is unavailable for plugin trash")
	if mygo.App.IsReady() {
		mygo.RunOnMain(func() { err = apply() })
	} else {
		err = apply()
	}
	if err == nil {
		if sup := w.Plugins(); sup != nil {
			sup.NotifyNoteDeletedFrom(pluginID, trashedPath)
		}
		w.RescanNotebook()
		w.RequestRedraw()
	}
	return err
}

func (w *Workspace) isNoteEditorDirty(absPath string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	sessPath := w.openSessionPathLocked(absPath)
	if surface := w.surfaces[sessPath]; surface != nil && surface.IsDirty() {
		return true
	}
	sess := w.sessions[sessPath]
	if sess == nil {
		return false
	}
	if sess.Dirty() || w.noteSourceDirtyLocked(sessPath) {
		return true
	}
	if lastDiskMD, hasLastDisk := w.lastDiskMarkdown[filepath.Clean(sessPath)]; hasLastDisk && !w.noteSourceActiveLocked(sessPath) && sess.Markdown() != lastDiskMD.editorText {
		return true
	}
	return false
}

// applyPluginNoteRename safely renames or moves a plugin-targeted Markdown note
// under the editor save lock, rejecting dirty open editors, relocating assets
// and backlinks, and rebasing open tabs, sessions, annotations, and icons.
func (w *Workspace) applyPluginNoteRename(req plugins.NoteRenameRequest) (plugins.NoteRenameResult, error) {
	cleanOld := filepath.Clean(req.OldAbs)
	cleanNew := filepath.Clean(req.NewAbs)
	var (
		res          plugins.NoteRenameResult
		allRewritten map[string]string
	)
	apply := func() error {
		w.bgSaveMu.Lock()
		defer w.bgSaveMu.Unlock()

		w.mu.RLock()
		sessPath := w.openSessionPathLocked(cleanOld)
		w.mu.RUnlock()
		if w.isNoteEditorDirty(sessPath) {
			return plugins.ErrNoteConflict
		}
		if err := req.Verify(); err != nil {
			return err
		}
		if err := req.Rename(); err != nil {
			return err
		}

		if err := files.RelocateHistory(cleanOld, cleanNew, false); err != nil {
			files.LogWarnf("history relocate failed %s -> %s: %v", cleanOld, cleanNew, err)
		}
		files.RebaseFileOrder(cleanOld, cleanNew)
		files.NotifySearchIndexPathMoved(cleanOld, cleanNew)

		allRewritten = make(map[string]string)
		if req.RelocateAssets && filepath.Dir(cleanOld) != filepath.Dir(cleanNew) {
			nbRoots, assetsFolder := w.workspaceAssetRelocateContext()
			assetReloc := files.RelocateMovedAssets([]files.MovedPath{{
				OldPath: cleanOld,
				NewPath: cleanNew,
				IsDir:   false,
			}}, nbRoots, assetsFolder)
			res.RelocatedAssets = assetReloc.RelocatedCount
			for p, content := range assetReloc.RewrittenNotes {
				allRewritten[filepath.Clean(p)] = content
			}
		}

		res.UpdatedBacklinks = []string{}
		res.SkippedDirtyBacklinks = []string{}
		if req.UpdateBacklinks {
			backlinks := files.RelocateNoteBacklinks(files.RelocateNoteBacklinksOptions{
				NotebookRoot: req.NotebookRoot,
				OldAbs:       cleanOld,
				NewAbs:       cleanNew,
				IgnoredDirs:  w.IgnoredDirs(),
				IsDirty:      w.isNoteEditorDirty,
			})
			res.UpdatedBacklinks = backlinks.UpdatedPaths
			res.SkippedDirtyBacklinks = backlinks.SkippedDirty
			for p, content := range backlinks.RewrittenNotes {
				allRewritten[filepath.Clean(p)] = content
			}
		}

		w.rebaseRenamedPaths(sessPath, cleanNew)
		if filepath.Clean(sessPath) != cleanOld {
			w.rebaseRenamedPaths(cleanOld, cleanNew)
		}
		if sup := w.Plugins(); sup != nil && req.NotebookRoot != "" {
			if filepath.Clean(req.NotebookRoot) != filepath.Clean(w.ActiveNotebook()) {
				oldRel := sidebarRelPath(req.NotebookRoot, cleanOld)
				newRel := sidebarRelPath(req.NotebookRoot, cleanNew)
				if oldRel != "" && newRel != "" {
					sup.RenameFileIconPath(req.NotebookRoot, oldRel, newRel)
				}
			}
		}
		w.syncRewrittenNotes(allRewritten)

		nextState := files.LoadState()
		w.mu.Lock()
		w.state.FileOrder = nextState.FileOrder
		w.mu.Unlock()
		return nil
	}

	err := errors.New("editor is unavailable for plugin rename")
	if mygo.App.IsReady() {
		mygo.RunOnMain(func() { err = apply() })
	} else {
		err = apply()
	}
	if err != nil {
		return plugins.NoteRenameResult{}, err
	}
	if len(allRewritten) > 0 {
		res.RewrittenAbsPaths = make([]string, 0, len(allRewritten))
		for absP, content := range allRewritten {
			res.RewrittenAbsPaths = append(res.RewrittenAbsPaths, absP)
			_, _ = files.RecordHistorySnapshot(absP, content, model.HistoryPluginRenameLinkUpdate)
		}
		slices.Sort(res.RewrittenAbsPaths)
	}
	w.RescanNotebook()
	w.RequestRedraw()
	return res, nil
}

func (w *Workspace) OpenNote(absPath string, lineHint int) error {
	return w.openNoteInternalPos(absPath, true, true, lineHint, 0)
}

func (w *Workspace) OpenNoteAt(absPath string, lineHint, colHint int) error {
	return w.openNoteInternalPos(absPath, true, true, lineHint, colHint)
}

// OpenClassifiedAt opens an already-validated and classified file without
// re-opening absPath from disk. Reuses existing tabs by verified file identity
// and verifies the bound path still refers to target.FileInfo before binding.
func (w *Workspace) OpenClassifiedAt(target model.VerifiedFileTarget, cf model.ClassifiedFile, lineHint, colHint int) error {
	prep, err := w.PrepareClassifiedTarget(target)
	if err != nil {
		return err
	}
	return w.ApplyPreparedClassifiedAt(prep, cf, lineHint, colHint)
}

// PrepareClassifiedTarget runs off the UI thread to match an already-verified file
// against open tabs, validate its bound path on disk, and capture its directory scope
// anchor so ApplyPreparedClassifiedAt can apply tab state with zero blocking I/O.
func (w *Workspace) PrepareClassifiedTarget(target model.VerifiedFileTarget) (model.PreparedTabTarget, error) {
	return w.prepareVerifiedOpenTabTarget(target)
}

// ApplyPreparedClassifiedAt applies a background-prepared verified tab target on the
// main thread without performing blocking filesystem I/O against the target or open tabs.
func (w *Workspace) ApplyPreparedClassifiedAt(prep model.PreparedTabTarget, cf model.ClassifiedFile, lineHint, colHint int) error {
	return w.applyPreparedClassifiedPos(prep, cf, true, true, lineHint, colHint)
}

func (w *Workspace) RunOnMain(fn func()) bool {
	if fn == nil || !mygo.App.IsReady() {
		return false
	}
	mygo.RunOnMain(fn)
	return true
}

func (w *Workspace) RevealPath(absPath string) {
	w.revealInShell(absPath)
}

// OpenInBrowser opens a local file in the system browser without blocking the UI.
func (w *Workspace) OpenInBrowser(absPath string) {
	go func() {
		err := openFileInDefaultBrowser(absPath)
		if err == nil {
			return
		}
		files.LogWarnf("open in browser failed: path=%s err=%v", absPath, err)
		w.RunOnMain(func() {
			w.notify(theme.Tr("无法在浏览器中打开此文件", "Couldn't open this file in a browser"), "error")
			w.RequestRedraw()
		})
	}()
}

// OpenStagedCopy opens a verified read-only copy in the OS default app. When no
// app takes it, the original is shown in its folder instead of failing silently.
func (w *Workspace) OpenStagedCopy(staged, original string) {
	go func() {
		if !mygo.App.IsReady() {
			return
		}
		if err := mygo.Shell.OpenPath(staged); err != nil {
			files.LogWarnf("open file in default app failed: path=%s err=%v", original, err)
			w.RunOnMain(func() { w.revealInShell(original) })
		}
	}()
}

// openInDefaultApp serves the explicit "open in default app" commands. Web pages
// go to the browser because Block itself may be the registered HTML app.
func (w *Workspace) openInDefaultApp(absPath string) {
	if absPath == "" || !mygo.App.IsReady() {
		return
	}
	if files.IsWebPagePath(absPath) {
		w.OpenInBrowser(absPath)
		return
	}
	go func() {
		if err := mygo.Shell.OpenPath(absPath); err != nil {
			files.LogWarnf("open file in default app failed: path=%s err=%v", absPath, err)
			w.RunOnMain(func() {
				w.notify(theme.Tr("没有能打开此文件的默认应用", "No default app could open this file"), "error")
				w.RequestRedraw()
			})
		}
	}()
}

// PrepareRevealDirectory resolves whether absPath belongs to the active notebook
// on a background goroutine so ApplyPreparedRevealDirectory does no blocking I/O.
func (w *Workspace) PrepareRevealDirectory(absPath string) model.PreparedDirectoryTarget {
	clean := filepath.Clean(strings.TrimSpace(absPath))
	if clean == "" {
		return model.PreparedDirectoryTarget{}
	}
	w.mu.RLock()
	folder := w.state.Folder
	w.mu.RUnlock()

	if folder != "" {
		realRoot, errRoot := filepath.EvalSymlinks(folder)
		realTarget, errTarget := filepath.EvalSymlinks(clean)
		if errRoot == nil && errTarget == nil {
			if rel, err := filepath.Rel(realRoot, realTarget); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				nbDir := filepath.Clean(folder)
				if rel != "." {
					nbDir = filepath.Clean(filepath.Join(folder, rel))
				}
				return model.PreparedDirectoryTarget{
					AbsPath:        clean,
					InNotebook:     true,
					NotebookFolder: folder,
					NotebookDir:    nbDir,
				}
			}
		}
	}
	return model.PreparedDirectoryTarget{AbsPath: clean}
}

// ApplyPreparedRevealDirectory applies a background-resolved directory reveal target
// on the main thread without calling EvalSymlinks or Stat on the target path.
func (w *Workspace) ApplyPreparedRevealDirectory(prep model.PreparedDirectoryTarget) {
	if prep.AbsPath == "" {
		return
	}
	if prep.InNotebook && prep.NotebookFolder != "" && prep.NotebookDir != "" {
		w.mu.Lock()
		stillSameFolder := w.state.Folder == prep.NotebookFolder
		wasCollapsed := false
		if stillSameFolder {
			dir := prep.NotebookDir
			for dir != "" && dir != prep.NotebookFolder && strings.HasPrefix(dir, prep.NotebookFolder+string(filepath.Separator)) {
				w.sidebarUI.ExpandedDirs[dir] = true
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
			w.sidebarUI.FocusDir = prep.NotebookDir
			wasCollapsed = w.state.SidebarCollapsed
			w.state.SidebarCollapsed = false
			w.sidebarPinned = true
			w.clearSidebarExpandCueLocked()
		}
		w.mu.Unlock()
		if stillSameFolder {
			if wasCollapsed {
				w.updateStateAsync(func(st *model.AppState) {
					st.SidebarCollapsed = false
				})
			}
			w.RequestRedraw()
			return
		}
	}
	w.revealInShell(prep.AbsPath)
}

func (w *Workspace) RevealDirectory(absPath string) {
	w.ApplyPreparedRevealDirectory(w.PrepareRevealDirectory(absPath))
}

func (w *Workspace) NotifyPathError(msg string) {
	w.setNotice(msg)
}

// openRootValidatedNote opens a note already verified and read through an
// os.Root handle by a plugin runtime, re-checking runtime/epoch liveness,
// notebook registration, directory identity, and full Markdown content
// classification on the main thread without re-opening the path through
// symlink-following filesystem calls.
func (w *Workspace) openRootValidatedNote(notebookRoot, relPath string, rootInfo os.FileInfo, content []byte, checkValid func() error) error {
	if checkValid != nil {
		if err := checkValid(); err != nil {
			return err
		}
	}
	rootAbs, err := filepath.Abs(strings.TrimSpace(notebookRoot))
	if err != nil {
		return err
	}
	registered := false
	for _, nb := range w.Notebooks() {
		if nbAbs, err := filepath.Abs(nb); err == nil && nbAbs == rootAbs {
			registered = true
			break
		}
	}
	if !registered {
		return errors.New("notebook is no longer registered")
	}
	if rootInfo != nil {
		curInfo, statErr := os.Stat(rootAbs)
		if statErr != nil || !os.SameFile(curInfo, rootInfo) {
			return errors.New("notebook directory changed while opening")
		}
	}
	if relPath == "" || strings.HasPrefix(relPath, "/") || strings.HasSuffix(relPath, "/") ||
		strings.ContainsAny(relPath, "\\:\x00\r\n") {
		return errors.New("invalid relative note path")
	}
	for _, seg := range strings.Split(relPath, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return errors.New("invalid relative note path")
		}
	}
	// Validate target file bytes BEFORE switching notebooks or reusing cached tabs
	// so invalid UTF-8 or non-Markdown files never mutate workspace state.
	clean := filepath.Clean(filepath.Join(rootAbs, filepath.FromSlash(relPath)))
	cf := files.ClassifyBytes(clean, content)
	if !files.IsEditableMarkdown(clean, cf) {
		if cf.Reason != "" {
			return errors.New(cf.Reason)
		}
		return errors.New("target file cannot be opened as Markdown")
	}
	curRoot := strings.TrimSpace(w.State().Folder)
	if curRoot != "" {
		if curAbs, err := filepath.Abs(curRoot); err == nil {
			curRoot = curAbs
		}
	}
	if curRoot != rootAbs {
		if err := w.SetNotebook(rootAbs); err != nil {
			return err
		}
		if rootInfo != nil {
			curInfo, statErr := os.Stat(rootAbs)
			if statErr != nil || !os.SameFile(curInfo, rootInfo) {
				return errors.New("notebook directory changed while switching")
			}
		}
	}
	w.mu.RLock()
	_, hasSess := w.sessions[clean]
	surf := w.surfaces[clean]
	hasDirtySurf := surf != nil && surf.IsDirty()
	w.mu.RUnlock()
	if !hasSess && surf == nil && cf.Kind == model.OpenKindSource {
		verified := model.VerifiedFileTarget{AbsPath: clean, ConfineRoot: rootAbs, ConfineRel: filepath.FromSlash(relPath), ConfineRootInfo: rootInfo, EnforceIdentity: true}
		w.installClassifiedTabPrepared(clean, cf, &verified, nil, true)
	} else if !hasSess && !hasDirtySurf && cf.Kind == model.OpenKindMarkdown {
		doc := w.codec.Parse(cf.Text)
		sess := w.newEditorSession(clean, doc)
		sess.SetDiskFingerprint(files.TextFingerprint(cf.Text, false))
		w.mu.Lock()
		if _, exists := w.sessions[clean]; exists {
			w.mu.Unlock()
			sess.Close()
		} else if existingSurf := w.surfaces[clean]; existingSurf != nil && existingSurf.IsDirty() {
			w.mu.Unlock()
			sess.Close()
		} else {
			delete(w.surfaces, clean)
			w.sessions[clean] = sess
			w.mu.Unlock()
		}
	}
	return w.openNoteInternal(clean, false, true, 0)
}

func (w *Workspace) openNoteInternal(absPath string, forceNewTab bool, recordNav bool, lineHint int) error {
	return w.openNoteInternalPos(absPath, forceNewTab, recordNav, lineHint, 0)
}

func (w *Workspace) setTabFileInfoLocked(clean string, info os.FileInfo) {
	if clean == "" || info == nil {
		return
	}
	if w.tabFileInfos == nil {
		w.tabFileInfos = make(map[string]os.FileInfo)
	}
	w.tabFileInfos[clean] = info
	if len(w.tabFileInfos) > len(w.state.OpenTabs)+16 {
		keep := make(map[string]struct{}, len(w.state.OpenTabs)+1)
		for _, t := range w.state.OpenTabs {
			keep[filepath.Clean(t)] = struct{}{}
		}
		if w.state.ActiveTab != "" {
			keep[filepath.Clean(w.state.ActiveTab)] = struct{}{}
		}
		keep[clean] = struct{}{}
		for k := range w.tabFileInfos {
			if _, ok := keep[k]; !ok {
				delete(w.tabFileInfos, k)
			}
		}
	}
}

func (w *Workspace) canonicalOpenTabPathWithInfo(clean string) (string, os.FileInfo) {
	w.mu.RLock()
	tabsSnap := append([]string(nil), w.state.OpenTabs...)
	activeSnap := w.state.ActiveTab
	folder := w.state.Folder
	if activeSnap != "" && !slices.Contains(tabsSnap, activeSnap) {
		tabsSnap = append(tabsSnap, activeSnap)
	}
	// Fast O(N) path check avoids any filesystem stat when activating an open tab.
	for _, t := range tabsSnap {
		if t == clean || filepath.Clean(t) == clean {
			w.mu.RUnlock()
			return t, nil
		}
	}
	var cachedInfos map[string]os.FileInfo
	var bindings map[string]model.VerifiedFileTarget
	if len(tabsSnap) > 0 {
		cachedInfos = make(map[string]os.FileInfo, len(tabsSnap))
		bindings = make(map[string]model.VerifiedFileTarget, len(tabsSnap))
		for _, t := range tabsSnap {
			ct := filepath.Clean(t)
			if info := w.tabFileInfos[ct]; info != nil {
				cachedInfos[t] = info
			}
			if b, ok := w.tabBindings[ct]; ok {
				bindings[t] = b
			}
		}
	}
	w.mu.RUnlock()

	// Single Lstat serves symlink resolution, open-tab identity match, and
	// sync-open size threshold for regular files.
	lstat, lstatErr := os.Lstat(clean)
	var cleanInfo os.FileInfo
	if lstatErr == nil && lstat.Mode()&os.ModeSymlink == 0 {
		cleanInfo = lstat
	}
	if existing, discovered := findExistingTabForFileWithInfo(tabsSnap, clean, cleanInfo, cachedInfos, bindings); existing != "" {
		if len(discovered) > 0 {
			w.mu.Lock()
			for k, info := range discovered {
				w.setTabFileInfoLocked(filepath.Clean(k), info)
			}
			w.mu.Unlock()
		}
		return existing, cleanInfo
	} else if len(discovered) > 0 {
		w.mu.Lock()
		for k, info := range discovered {
			w.setTabFileInfoLocked(filepath.Clean(k), info)
		}
		w.mu.Unlock()
	}

	if lstatErr == nil && lstat.Mode()&os.ModeSymlink != 0 {
		if realTarget, evalErr := filepath.EvalSymlinks(clean); evalErr == nil && realTarget != "" {
			if folder != "" {
				if realRoot, rootErr := filepath.EvalSymlinks(folder); rootErr == nil {
					if rel, relErr := filepath.Rel(realRoot, realTarget); relErr == nil && rel != "." && filepath.IsLocal(rel) {
						nbPath := filepath.Clean(filepath.Join(folder, rel))
						if sameFileOnDisk(nbPath, realTarget) {
							return nbPath, nil
						}
					}
				}
			}
			return filepath.Clean(realTarget), nil
		}
	}
	return clean, cleanInfo
}

func mergeTabBindingOnReuse(tabPath string, existing, incoming model.VerifiedFileTarget) model.VerifiedFileTarget {
	out := incoming
	out.AbsPath = tabPath
	out.EnforceIdentity = true
	if out.ConfineRoot == "" && existing.ConfineRoot != "" {
		out.ConfineRoot = existing.ConfineRoot
		out.ConfineRel = existing.ConfineRel
		out.ConfineRootInfo = existing.ConfineRootInfo
		out.RootIdentity = existing.RootIdentity
	}
	return out
}

func (w *Workspace) prepareVerifiedOpenTabTarget(target model.VerifiedFileTarget) (model.PreparedTabTarget, error) {
	if strings.TrimSpace(target.AbsPath) == "" {
		return model.PreparedTabTarget{}, errors.New("empty note path")
	}
	clean := filepath.Clean(target.AbsPath)
	target.AbsPath = clean
	target.EnforceIdentity = true

	w.mu.RLock()
	tabsSnap := append([]string(nil), w.state.OpenTabs...)
	activeSnap := w.state.ActiveTab
	folder := w.state.Folder
	bindingsSnap := make(map[string]model.VerifiedFileTarget, len(w.tabBindings))
	for k, v := range w.tabBindings {
		bindingsSnap[k] = v
	}
	loadedSnap := make(map[string]bool, len(w.sessions)+len(w.surfaces))
	dirtySnap := make(map[string]bool, len(w.sessions)+len(w.surfaces))
	for k, s := range w.sessions {
		loadedSnap[k] = true
		if s != nil && s.Dirty() {
			dirtySnap[k] = true
		}
	}
	for k, sf := range w.surfaces {
		loadedSnap[k] = true
		if sf != nil && sf.IsDirty() {
			dirtySnap[k] = true
		}
	}
	w.mu.RUnlock()

	if activeSnap != "" && !slices.Contains(tabsSnap, activeSnap) {
		tabsSnap = append(tabsSnap, activeSnap)
	}

	buildPrepared := func(tabPath string, reused bool, merged model.VerifiedFileTarget) model.PreparedTabTarget {
		noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(tabPath, folder)
		return model.PreparedTabTarget{
			TabPath:           tabPath,
			ReusedTab:         reused,
			Verified:          merged,
			NoteDir:           noteDir,
			NoteDirInfo:       noteDirInfo,
			ProjRoot:          projRoot,
			ProjRootInfo:      projRootInfo,
			NoteBelongsToProj: belongs,
		}
	}

	// 1. Reuse an already-open tab matching the verified file's exact identity.
	if target.FileInfo != nil {
		// Pass 1a: in-memory check against recorded file identities (zero disk I/O).
		for _, t := range tabsSnap {
			ct := filepath.Clean(t)
			if b, ok := bindingsSnap[ct]; ok && b.FileInfo != nil && os.SameFile(b.FileInfo, target.FileInfo) {
				return buildPrepared(ct, true, mergeTabBindingOnReuse(ct, b, target)), nil
			}
		}
		// Pass 1b: unloaded lazy tabs only (runs off the UI thread).
		for _, t := range tabsSnap {
			ct := filepath.Clean(t)
			if loadedSnap[ct] {
				continue
			}
			if info, err := os.Stat(ct); err == nil && info.Mode().IsRegular() && os.SameFile(info, target.FileInfo) {
				return buildPrepared(ct, true, mergeTabBindingOnReuse(ct, bindingsSnap[ct], target)), nil
			}
		}
	}

	// 2. Verify the bound path still refers to the exact verified regular file
	// without following any newly-introduced leaf symlink or swapped confined root.
	chosenPath := clean
	if target.ConfineRoot != "" {
		root, err := os.OpenRoot(target.ConfineRoot)
		if err != nil {
			return model.PreparedTabTarget{}, err
		}
		rInfo, rID, rErr := files.RootDirIdentityToken(root)
		var linfo os.FileInfo
		var lErr error
		if rErr == nil {
			if target.ConfineRootInfo != nil && !os.SameFile(rInfo, target.ConfineRootInfo) {
				rErr = errors.New("confined root directory changed while opening")
			} else if target.RootIdentity != "" && rID != target.RootIdentity {
				rErr = errors.New("confined root directory changed while opening")
			} else {
				linfo, lErr = root.Lstat(target.ConfineRel)
			}
		}
		_ = root.Close()
		if rErr != nil {
			return model.PreparedTabTarget{}, rErr
		}
		if lErr != nil {
			return model.PreparedTabTarget{}, lErr
		}
		if !linfo.Mode().IsRegular() || (target.FileInfo != nil && !os.SameFile(linfo, target.FileInfo)) {
			return model.PreparedTabTarget{}, errors.New("target file changed while opening")
		}
	} else {
		// Unconfined absolute target: prefer notebook display path only if its leaf is a
		// regular file matching the exact verified inode.
		matchedNotebook := false
		if folder != "" {
			if realRoot, rootErr := filepath.EvalSymlinks(folder); rootErr == nil {
				if rel, relErr := filepath.Rel(realRoot, clean); relErr == nil && rel != "." && filepath.IsLocal(rel) {
					nbPath := filepath.Clean(filepath.Join(folder, rel))
					if linfo, lErr := os.Lstat(nbPath); lErr == nil && linfo.Mode().IsRegular() &&
						(target.FileInfo == nil || os.SameFile(linfo, target.FileInfo)) {
						chosenPath = nbPath
						matchedNotebook = true
					}
				}
			}
		}
		if !matchedNotebook {
			curInfo, err := os.Lstat(clean)
			if err != nil {
				return model.PreparedTabTarget{}, err
			}
			if !curInfo.Mode().IsRegular() || (target.FileInfo != nil && !os.SameFile(curInfo, target.FileInfo)) {
				return model.PreparedTabTarget{}, errors.New("target file changed while opening")
			}
		}
	}

	if loadedSnap[chosenPath] && dirtySnap[chosenPath] {
		if b, ok := bindingsSnap[chosenPath]; ok && b.FileInfo != nil && target.FileInfo != nil && !os.SameFile(b.FileInfo, target.FileInfo) {
			return model.PreparedTabTarget{}, errors.New("target file identity conflicts with unsaved open tab")
		}
	}

	target.AbsPath = chosenPath
	return buildPrepared(chosenPath, false, target), nil
}

func (w *Workspace) getLastRenderedSess() *editor.Session {
	w.lastRenderedMu.Lock()
	defer w.lastRenderedMu.Unlock()
	return w.lastRenderedSess
}

func (w *Workspace) setLastRenderedSess(sess *editor.Session) {
	w.lastRenderedMu.Lock()
	w.lastRenderedSess = sess
	var toClose []*editor.Session
	if len(w.deferredCloseSess) > 0 {
		kept := w.deferredCloseSess[:0]
		for _, s := range w.deferredCloseSess {
			if s == nil {
				continue
			}
			if s == sess {
				kept = append(kept, s)
			} else {
				toClose = append(toClose, s)
			}
		}
		w.deferredCloseSess = kept
	}
	w.lastRenderedMu.Unlock()
	for _, s := range toClose {
		s.Close()
	}
}

func (w *Workspace) closeSessionSafely(sess *editor.Session) {
	if sess == nil {
		return
	}
	w.lastRenderedMu.Lock()
	if w.lastRenderedSess == sess {
		if !slices.Contains(w.deferredCloseSess, sess) {
			w.deferredCloseSess = append(w.deferredCloseSess, sess)
		}
		w.lastRenderedMu.Unlock()
		return
	}
	w.lastRenderedMu.Unlock()
	sess.Close()
}

func (w *Workspace) invalidateLoaderPath(path string) {
	if w.loader == nil {
		return
	}
	if old := w.loader.invalidatePath(path); old != nil {
		w.closeSessionSafely(old)
	}
}

func (w *Workspace) cancelLoaderUnder(target string) {
	if w.loader == nil {
		return
	}
	for _, old := range w.loader.cancelUnder(target) {
		w.closeSessionSafely(old)
	}
}

func (w *Workspace) canOpenSyncFastWithInfo(clean string, info os.FileInfo) bool {
	w.mu.RLock()
	binding, hasBind := w.tabBindings[clean]
	w.mu.RUnlock()
	if hasBind && (binding.ConfineRoot != "" || binding.EnforceIdentity) {
		return false
	}
	if info == nil {
		var err error
		info, err = os.Lstat(clean)
		if err != nil {
			return false
		}
	}
	if !info.Mode().IsRegular() {
		return false
	}
	limit := syncOpenThresholdBytes
	if isMarkdownExtPath(clean) {
		limit = syncOpenMarkdownThresholdBytes
	}
	return info.Size() <= limit
}

// OpenNoteAtTabIndex opens a note in a new tab (or activates it if already open)
// and places its tab at insertIdx.
func (w *Workspace) OpenNoteAtTabIndex(path string, insertIdx int) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil
	}
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		return nil
	}
	return w.openNoteTarget(clean, tabOpenOptions{newTab: true, recordNav: true, insertIndex: &insertIdx})
}

type tabOpenOptions struct {
	newTab, recordNav bool
	insertIndex       *int // nil places a new tab after the active tab
	background        []batchTab
	jump              noteJump
}

func (w *Workspace) openNoteInternalPos(absPath string, forceNewTab bool, recordNav bool, lineHint, colHint int) error {
	return w.openNoteTarget(absPath, tabOpenOptions{
		newTab: forceNewTab, recordNav: recordNav,
		jump: noteJump{line: lineHint, column: colHint},
	})
}

func (w *Workspace) openNoteTarget(absPath string, opts tabOpenOptions) error {
	if strings.TrimSpace(absPath) == "" {
		return errors.New("empty note path")
	}
	// Resolve aliases first so one file can never own two tabs or sessions.
	clean, lstatInfo := w.canonicalOpenTabPathWithInfo(filepath.Clean(absPath))
	return w.openResolvedTab(clean, lstatInfo, opts)
}

func (w *Workspace) openResolvedTab(clean string, lstatInfo os.FileInfo, opts tabOpenOptions) error {
	w.mu.RLock()
	_, hot := w.sessions[clean]
	if !hot {
		_, hot = w.surfaces[clean]
	}
	binding, hasBind := w.tabBindings[clean]
	folder := w.state.Folder
	prevActive := w.state.ActiveTab
	prevTabs := append([]string(nil), w.state.OpenTabs...)
	w.mu.RUnlock()

	if !hot && mygo.App.IsReady() && w.tryInstallCachedNoteSync(clean, binding, hasBind, folder) {
		hot = true
	}

	if hot || !mygo.App.IsReady() || w.canOpenSyncFastWithInfo(clean, lstatInfo) {
		w.loader.cancelActive()
		if err := w.ensureTabLoaded(clean); err != nil {
			return err
		}
		return w.focusLoadedTab(clean, opts, false)
	}
	if prevActive == clean && w.loader.reuseOpen(clean, opts.jump) {
		if opts.insertIndex != nil || len(opts.background) > 0 {
			return w.focusLoadedTab(clean, opts, false)
		}
		return nil
	}
	// Report missing or unreadable targets before leaving the current note.
	statInfo := lstatInfo
	if statInfo == nil {
		var err error
		statInfo, err = os.Stat(clean)
		if err != nil {
			return err
		}
	}
	if !statInfo.Mode().IsRegular() {
		if err := w.ensureTabLoaded(clean); err != nil {
			return err
		}
		return w.focusLoadedTab(clean, opts, false)
	}
	w.mu.Lock()
	w.setTabFileInfoLocked(clean, statInfo)
	w.mu.Unlock()

	// If the last file fails to load, return to the last successfully
	// opened sibling. The earlier tabs stay available for lazy activation.
	for i := len(opts.background) - 1; i >= 0; i-- {
		if path := opts.background[i].path; path != clean {
			prevActive = path
			break
		}
	}
	seq, ctx := w.loader.beginAsyncOpen(clean, opts.jump)
	if err := w.focusLoadedTab(clean, opts, false); err != nil {
		w.loader.finishAsyncOpen(seq, clean)
		return err
	}
	go func() {
		if !w.loader.acquire(ctx) {
			return
		}
		defer w.loader.release()
		res := w.loadNotePayloadBackground(ctx, clean, binding, hasBind, folder)
		if ctx.Err() == nil && res.err == nil && res.cf.Kind == model.OpenKindMarkdown {
			res.sess = w.newEditorSession(clean, res.doc)
		}
		w.RunOnMain(func() {
			if jump, ok := w.loader.finishAsyncOpen(seq, clean); ok {
				w.finishAsyncNoteOpen(res, prevTabs, prevActive, jump)
			} else if res.sess != nil {
				res.sess.Close()
			}
		})
	}()
	return nil
}

func (w *Workspace) applyPreparedClassifiedPos(prep model.PreparedTabTarget, cf model.ClassifiedFile, forceNewTab bool, recordNav bool, lineHint, colHint int) error {
	if strings.TrimSpace(prep.TabPath) == "" {
		return errors.New("empty note path")
	}
	clean := filepath.Clean(prep.TabPath)
	verified := prep.Verified
	verified.AbsPath = clean
	verified.EnforceIdentity = true

	bindingChanged := false
	if prep.ReusedTab {
		w.mu.Lock()
		sess := w.sessions[clean]
		surf := w.surfaces[clean]
		alreadyLoaded := sess != nil || surf != nil
		if alreadyLoaded {
			if curB, ok := w.tabBindings[clean]; ok && curB.FileInfo != nil && verified.FileInfo != nil && !os.SameFile(curB.FileInfo, verified.FileInfo) {
				w.mu.Unlock()
				return errors.New("open tab file identity changed while opening")
			}
			prevB, hadPrev := w.tabBindings[clean]
			if w.tabBindings == nil {
				w.tabBindings = make(map[string]model.VerifiedFileTarget)
			}
			w.tabBindings[clean] = verified
			if !hadPrev || prevB.ConfineRoot != verified.ConfineRoot || prevB.ConfineRel != verified.ConfineRel ||
				prevB.RootIdentity != verified.RootIdentity || prevB.FileIdentity != verified.FileIdentity || !prevB.EnforceIdentity {
				bindingChanged = true
			}
			if sess != nil && (prep.NoteDirInfo != nil || prep.ProjRootInfo != nil) {
				sess.SetPathScopeAnchor(prep.NoteDir, prep.NoteDirInfo, prep.ProjRoot, prep.ProjRootInfo, prep.NoteBelongsToProj)
			}
		}
		w.mu.Unlock()
		if !alreadyLoaded {
			w.installClassifiedTabPrepared(clean, cf, &verified, &prep, true)
			bindingChanged = true
		}
	} else {
		w.mu.RLock()
		existingSess := w.sessions[clean]
		existingSurf := w.surfaces[clean]
		curB, hasCurB := w.tabBindings[clean]
		w.mu.RUnlock()

		sameExisting := (existingSess != nil || existingSurf != nil) &&
			hasCurB && curB.FileInfo != nil && verified.FileInfo != nil && os.SameFile(curB.FileInfo, verified.FileInfo)
		if sameExisting {
			w.mu.Lock()
			if w.tabBindings == nil {
				w.tabBindings = make(map[string]model.VerifiedFileTarget)
			}
			w.tabBindings[clean] = mergeTabBindingOnReuse(clean, curB, verified)
			if existingSess != nil && (prep.NoteDirInfo != nil || prep.ProjRootInfo != nil) {
				existingSess.SetPathScopeAnchor(prep.NoteDir, prep.NoteDirInfo, prep.ProjRoot, prep.ProjRootInfo, prep.NoteBelongsToProj)
			}
			w.mu.Unlock()
			bindingChanged = true
		} else {
			if (existingSess != nil && existingSess.Dirty()) || (existingSurf != nil && existingSurf.IsDirty()) {
				return errors.New("target file identity conflicts with unsaved open tab")
			}
			w.installClassifiedTabPrepared(clean, cf, &verified, &prep, true)
			bindingChanged = true
		}
	}

	return w.focusLoadedTab(clean, tabOpenOptions{
		newTab: forceNewTab, recordNav: recordNav,
		jump: noteJump{line: lineHint, column: colHint},
	}, bindingChanged)
}

func (w *Workspace) focusLoadedTab(clean string, opts tabOpenOptions, bindingChanged bool) error {
	w.modals.CloseSettings()
	w.exportCtrl.Close()
	w.historyView.Close()
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	w.sidebarUI.FocusDir = ""

	w.mu.RLock()
	curActiveForSettle := w.state.ActiveTab
	w.mu.RUnlock()
	if curActiveForSettle != "" && curActiveForSettle != clean {
		w.settleInlineTitleDraft(curActiveForSettle)
	}

	// Following a link or opening a sidebar item must not end a live share or
	// evict a pending AI plan review tab by implicitly replacing it.
	if w.HasActiveCollab(curActiveForSettle) {
		opts.newTab = true
	}
	if !opts.newTab {
		w.mu.RLock()
		replaceCandidate := ""
		if w.state.ActiveTab != "" && w.state.ActiveTab != clean && !slices.Contains(w.state.OpenTabs, clean) {
			replaceCandidate = w.state.ActiveTab
			// A failed draft creation leaves no disk path to reopen.
			if sess := w.sessions[replaceCandidate]; w.draftTabs[replaceCandidate] && sess != nil &&
				(sess.Dirty() || sess.HasInlineTitleDraft() || w.noteSourceActiveLocked(replaceCandidate)) {
				opts.newTab = true
				replaceCandidate = ""
			}
		}
		w.mu.RUnlock()
		if replaceCandidate != "" && !w.isPathCleanFast(replaceCandidate) {
			if mygo.App.IsReady() {
				w.flushReplacedSessionAsync(replaceCandidate)
			} else {
				_ = w.flushSingleSession(replaceCandidate)
			}
		}
	}

	w.mu.Lock()
	w.sidebarPinned = false
	if w.historyToast != nil && filepath.Clean(w.historyToast.NotePath) != clean {
		w.historyToast = nil
	}
	if prevSess := w.sessions[w.state.ActiveTab]; prevSess != nil && w.state.ActiveTab != clean {
		prevSess.ClearTransientOverlays()
	}
	if w.state.Folder != "" && strings.HasPrefix(clean, w.state.Folder+string(filepath.Separator)) {
		dir := filepath.Dir(clean)
		for dir != "" && dir != w.state.Folder && strings.HasPrefix(dir, w.state.Folder) {
			w.sidebarUI.ExpandedDirs[dir] = true
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	prevTabs := append([]string(nil), w.state.OpenTabs...)
	prevActive := w.state.ActiveTab
	if !opts.newTab && !slices.Contains(w.state.OpenTabs, clean) {
		for i, path := range w.state.OpenTabs {
			if path == prevActive {
				w.state.OpenTabs[i] = clean
				break
			}
		}
	}
	if len(opts.background) > 0 {
		w.state.OpenTabs = w.tabOps.openBatch(w.state.OpenTabs, prevActive, opts.background, clean)
		w.state.ActiveTab = clean
		for _, tab := range opts.background {
			if tab.info != nil && tab.path != clean && w.tabFileInfos[tab.path] == nil {
				w.setTabFileInfoLocked(tab.path, tab.info)
			}
			w.recentNotes.Touch(tab.path)
			w.nav.Push(tab.path)
		}
	} else if opts.insertIndex != nil {
		w.state.OpenTabs, _ = w.tabOps.InsertOrMoveTab(w.state.OpenTabs, clean, *opts.insertIndex)
		w.state.ActiveTab = clean
	} else {
		w.state.OpenTabs, w.state.ActiveTab = w.tabOps.OpenOrFocus(w.state.OpenTabs, prevActive, clean)
	}
	w.recentNotes.Touch(clean)
	if opts.recordNav {
		w.nav.Push(clean)
	}

	var evictedSess *editor.Session
	var evictedPath string
	var evictedBind model.VerifiedFileTarget
	var evictedSurfacePath string
	var evictedSurf *TabSurface
	if prevActive != "" && prevActive != clean && !slices.Contains(w.state.OpenTabs, prevActive) {
		prevClean := filepath.Clean(prevActive)
		inFlight := w.pluginInsertInFlight[prevActive] > 0 || w.pluginInsertInFlight[prevClean] > 0
		if s := w.sessions[prevActive]; s != nil && !inFlight && !s.Dirty() && !s.IsBusy() &&
			!s.HasInlineTitleDraft() && !w.noteSourceDirtyLocked(prevActive) && w.isSessionCleanAgainstLastDiskLocked(prevClean, s) {
			evictedSess = s
			evictedPath = prevClean
			evictedBind = w.tabBindings[prevClean]
			delete(w.sessions, prevActive)
			delete(w.tabBindings, prevClean)
			delete(w.draftCreateFailedRev, prevActive)
			delete(w.draftTabs, prevActive)
			delete(w.lastSnapAt, prevActive)
			delete(w.lastDiskMarkdown, prevClean)
			delete(w.lastDiskCleanRev, prevClean)
			if w.noteSourceActiveLocked(prevActive) {
				w.noteSource = noteSourceView{}
			}
		}
		if sf := w.surfaces[prevActive]; sf != nil && !sf.IsDirty() {
			evictedSurf = sf
			delete(w.surfaces, prevActive)
			delete(w.tabBindings, prevClean)
			evictedSurfacePath = prevActive
		}
	}

	var trimList []*editor.Session
	if w.state.ActiveTab != prevActive && len(w.sessions) > 3 {
		for k, s := range w.sessions {
			if k != w.state.ActiveTab && s != nil {
				trimList = append(trimList, s)
			}
		}
	}

	sess := w.sessions[clean]
	surf := w.surfaces[clean]
	tabs := append([]string(nil), w.state.OpenTabs...)
	active := w.state.ActiveTab
	tabsChanged := active != prevActive || len(tabs) != len(prevTabs)
	if !tabsChanged {
		for i := range tabs {
			if tabs[i] != prevTabs[i] {
				tabsChanged = true
				break
			}
		}
	}
	w.mu.Unlock()

	if evictedSess != nil {
		w.parkOrCacheCleanSession(evictedPath, evictedSess, evictedBind)
	}
	if evictedSurf != nil {
		evictedSurf.releasePDF()
	}
	if evictedSurfacePath != "" {
		if w.htmlPreviewCtrl != nil {
			w.htmlPreviewCtrl.ClosePath(evictedSurfacePath)
		}
		if w.pluginViewerCtrl != nil {
			w.pluginViewerCtrl.ClosePath(evictedSurfacePath)
		}
	}
	for _, ts := range trimList {
		ts.TrimInactiveCaches()
	}

	if sess != nil && active != prevActive {
		sess.ClearFocus()
	}
	if surf != nil && (active != prevActive || opts.jump.line > 0) {
		surf.RequestFocus()
	}
	opts.jump.apply(sess, surf)
	if tabsChanged || bindingChanged || len(opts.background) > 0 {
		w.persistTabs(tabs, active)
	}
	if mygo.App.IsReady() && (sess != nil || surf != nil) {
		w.ReconcileExternalChanges("tab-switch")
	}
	if sess != nil {
		w.prefetchAdjacentSiblings(clean)
	}
	w.RequestRedraw()
	return nil
}

func (w *Workspace) matchingOpenSessionPaths(target string) []string {
	w.mu.RLock()
	openPaths := make([]string, 0, len(w.sessions)+len(w.surfaces))
	for path := range w.sessions {
		openPaths = append(openPaths, path)
	}
	for path := range w.surfaces {
		if _, ok := w.sessions[path]; !ok {
			openPaths = append(openPaths, path)
		}
	}
	w.mu.RUnlock()
	// A tab may use a different alias for the same saved note, or for its parent before creation.
	parent, _ := filepath.EvalSymlinks(filepath.Dir(target))
	targetInfo, _ := os.Stat(target)
	var paths []string
	for _, path := range openPaths {
		if path == target {
			paths = append(paths, path)
			continue
		}
		if targetInfo != nil {
			if info, err := os.Stat(path); err == nil && os.SameFile(info, targetInfo) {
				paths = append(paths, path)
				continue
			}
		}
		if filepath.Base(path) == filepath.Base(target) {
			if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil && dir == parent {
				paths = append(paths, path)
			}
		}
	}
	if len(paths) == 0 {
		return []string{target}
	}
	slices.Sort(paths)
	return paths
}

// FlushNoteForExternalWrite flushes any unsaved in-memory edits for path before
// an AI tool writes directly to disk, so local typing is never overwritten.
func (w *Workspace) FlushNoteForExternalWrite(path string) error {
	clean := filepath.Clean(path)
	if clean == "." {
		return os.ErrInvalid
	}
	// AI tools can run off the UI thread. Settle pending source saves and
	// inspect live buffers on the same thread that owns their edit state.
	flush := func() error {
		w.bgSaveMu.Lock()
		defer w.bgSaveMu.Unlock()
		for _, p := range w.matchingOpenSessionPaths(clean) {
			if !w.isPathCleanFast(p) {
				if err := w.flushSingleSessionLocked(p); err != nil {
					return err
				}
			}
			// An atomic save can split a hard link. The requested name must
			// still point at the editor's file before the plan reads it.
			if p != clean && !sameFileOnDisk(p, clean) {
				return plugins.ErrNoteConflict
			}
		}
		return nil
	}
	if !mygo.App.IsReady() {
		return flush()
	}
	err := errors.New(theme.Tr("编辑器暂不可用", "The editor is unavailable"))
	mygo.RunOnMain(func() { err = flush() })
	return err
}

// NotifyExternalFileChanged triggers the standard external reconciliation
// pipeline without setting a self-write suppression window, so direct AI writes
// follow the exact same watcher, undo, and history flow as external file edits.
func (w *Workspace) NotifyExternalFileChanged(path string) {
	w.ScheduleExternalReconcile("ai-write", 0)
}

func (w *Workspace) OpenPluginStoreSource(source string) {
	w.OpenSettings(modals.TabAppStore)
	if w.pluginsUI != nil {
		w.pluginsUI.OpenStoreSource(source)
	}
}

// ToggleSettings opens or closes preferences from the menu and keyboard.
func (w *Workspace) ToggleSettings() {
	if w.modals.IsRecordingShortcut() {
		return
	}
	if w.modals.IsSettingsOpen() {
		w.modals.CloseSettings()
		w.RequestRedraw()
		return
	}
	w.OpenSettings("appearance")
}

func (w *Workspace) OpenSettings(tab string) {
	if sup := w.Plugins(); sup != nil {
		sup.Hydrate()
	}
	if w.collab != nil {
		w.collab.show("")
	}
	wasOpen := w.modals.IsSettingsOpen()
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	if w.ai != nil {
		w.ai.CloseTransientPopups()
	}
	w.edgeFloat.DismissAll(w)
	w.exportCtrl.Close()
	w.historyView.Close()
	if !wasOpen {
		w.mu.Lock()
		w.settingsNavHidden = false
		w.sidebarPinned = false
		w.mu.Unlock()
		w.clearSidebarExpandCue()
	}
	w.modals.OpenSettings(tab)
	w.RequestRedraw()
}

func (w *Workspace) effectiveViewportWidthLocked(viewportWidth float32) float32 {
	if viewportWidth <= 0 {
		viewportWidth = w.lastViewportW
	}
	if viewportWidth <= 0 && w.win != nil {
		cw, _ := w.win.ContentSize()
		if cw > 0 {
			z := float32(w.appZoomPct) / 100.0
			if z <= 0 {
				z = 1.0
			}
			viewportWidth = float32(cw) / z
		}
	}
	if viewportWidth <= 0 {
		viewportWidth = 1100
	}
	return viewportWidth
}

func (w *Workspace) triggerSidebarExpandCue() {
	w.mu.Lock()
	w.sidebarExpandCuePending = true
	w.sidebarExpandCueAt = time.Time{}
	w.mu.Unlock()
	w.RequestRedraw()
}

func (w *Workspace) clearSidebarExpandCue() {
	w.mu.Lock()
	w.clearSidebarExpandCueLocked()
	w.mu.Unlock()
}

func (w *Workspace) clearSidebarExpandCueLocked() {
	w.sidebarExpandCuePending = false
	w.sidebarExpandCueAt = time.Time{}
}

func (w *Workspace) RequestRedraw() {
	w.mu.RLock()
	win := w.win
	w.mu.RUnlock()
	if win != nil {
		win.Invalidate()
	}
}

// InvalidateAllWindows marks the main workspace, Quick Note, and standalone search
// windows dirty (e.g. after background CDN font registration completes).
func (w *Workspace) InvalidateAllWindows() {
	w.RequestRedraw()
	if w.quick != nil {
		w.quick.Invalidate()
	}
	if w.searchWin != nil {
		w.searchWin.Invalidate()
	}
}

// --- Notebook, File, Reorder, and Tab Operations ---

// SetNotebook switches the active notebook folder (adding it to recent notebooks),
// scans its file tree, and persists state.json.
func (w *Workspace) SetNotebook(folder string) error {
	w.mu.Lock()
	w.temporaryNotebook = false
	w.mu.Unlock()
	return w.setNotebook(folder, false)
}

// A search result opens its own target right after the switch. Preserve the
// old tab and its history, but leave its contents unloaded until requested.
func (w *Workspace) setNotebook(folder string, deferActiveLoad bool) error {
	clean := filepath.Clean(folder)
	info, err := os.Stat(clean)
	if err != nil {
		files.LogErrorf("workspace switch failed: folder=%s err=%v", clean, err)
		return err
	}
	if !info.IsDir() {
		err := errors.New("notebook path is not a directory")
		files.LogErrorf("workspace switch failed: folder=%s err=%v", clean, err)
		return err
	}

	w.bgSaveMu.Lock()
	w.mu.RLock()
	prevFolder := ""
	if w.state.Folder != "" {
		prevFolder = filepath.Clean(w.state.Folder)
	}
	w.mu.RUnlock()
	switched := prevFolder != clean
	var restoredTabs []string
	var restoredActive string
	if switched {
		w.ghostTitle = ""
		if err := w.flushDirtySessionsLocked(); err != nil {
			w.bgSaveMu.Unlock()
			return err
		}
		w.flushAllActiveSessionViewStates()
		w.persistAllActiveSurfaceStates()
		if prevFolder != "" {
			w.persistNotebookUIStateSnapshot(prevFolder)
		}
		restoredTabs, restoredActive = w.restoreNotebookTabs(clean)
	}

	next, saveErr := w.updateStateSync(func(st *model.AppState) {
		savedPrev := ""
		if st.Folder != "" {
			savedPrev = filepath.Clean(st.Folder)
		}
		if savedPrev != clean {
			st.OpenTabs = restoredTabs
			st.ActiveTab = restoredActive
		}
		st.Folder = clean
		already := false
		for _, nb := range st.Notebooks {
			if filepath.Clean(nb) == clean {
				already = true
				break
			}
		}
		if !already {
			st.Notebooks = append([]string{clean}, st.Notebooks...)
		}
	})
	if saveErr != nil {
		w.bgSaveMu.Unlock()
		files.LogErrorf("workspace switch state save failed: folder=%s err=%v", clean, saveErr)
		return saveErr
	}
	if switched {
		w.loader.cancelActive()
	}
	var oldSessions []*editor.Session
	var oldSurfaces []*TabSurface
	w.mu.Lock()
	w.applySyncedStateLocked(next, !switched)
	if switched {
		for _, sess := range w.sessions {
			if sess != nil {
				oldSessions = append(oldSessions, sess)
			}
		}
		for _, sf := range w.surfaces {
			if sf != nil {
				oldSurfaces = append(oldSurfaces, sf)
			}
		}
		w.sessions = make(map[string]*editor.Session)
		w.surfaces = make(map[string]*TabSurface)
		w.tabBindings = make(map[string]model.VerifiedFileTarget)
		w.draftTabs = make(map[string]bool)
		w.draftCreateFailedRev = nil
		w.lastSnapAt = make(map[string]time.Time)
		w.lastDiskMarkdown = make(map[string]diskMarkdownSnapshot)
		w.entries = nil
		w.entriesRevision++
		w.noteSource = noteSourceView{}
		w.noteSourceSyncedTab = ""
		w.closed = NewClosedTabs()
		w.nav = NewNavHistory()
		w.historyToast = nil
		if w.historyView != nil {
			w.historyView.Close()
		}
		w.tabMenu.Close()
		w.sidebarUI.ClosePopups()
		w.sidebarUI.FocusDir = ""
		w.sidebarUI.RevealNotePath = ""
		w.sidebarUI.CancelRename()
		w.sidebarUI.ClearDrag()
		w.sidebarUI.ResetSelection()
		w.lastNotifiedNote = next.ActiveTab
	}
	w.mu.Unlock()
	if switched {
		for _, sess := range oldSessions {
			w.closeSessionSafely(sess)
		}
		for _, sf := range oldSurfaces {
			sf.releaseVideo()
			sf.releasePDF()
		}
		if w.videoSurf != nil {
			w.videoSurf = nil
		}
		w.restoreNotebookUIState(clean)
		if restoredActive != "" {
			if strings.HasPrefix(restoredActive, clean+string(filepath.Separator)) {
				w.mu.Lock()
				dir := filepath.Dir(restoredActive)
				for dir != "" && dir != clean && strings.HasPrefix(dir, clean) {
					w.sidebarUI.ExpandedDirs[dir] = true
					parent := filepath.Dir(dir)
					if parent == dir {
						break
					}
					dir = parent
				}
				w.mu.Unlock()
			}
		}
		if w.htmlPreviewCtrl != nil {
			w.htmlPreviewCtrl.DestroyAll()
		}
		if w.pluginViewerCtrl != nil {
			w.pluginViewerCtrl.DestroyAll()
		}
	}

	w.bindNotebookTracker(clean)
	w.bgSaveMu.Unlock()
	regCtx, regCancel := context.WithTimeout(context.Background(), 5*time.Second)
	regRec, regRenamedFrom, regErr := files.EnsureNotebookContext(regCtx, w.dataDir, clean)
	regCancel()
	w.migrateLegacyReplacedAsync(w.dataDir, clean)
	if regErr == nil && regRenamedFrom != "" {
		w.handleExternalNotebookReclaim(regRenamedFrom, clean, regRec.ID)
	}
	w.RescanNotebook()
	w.warmSearchIndexAsync(false)
	if switched {
		if restoredActive != "" {
			if !deferActiveLoad {
				_ = w.ensureTabLoaded(restoredActive)
			}
			w.mu.Lock()
			if w.nav.Current() != restoredActive {
				w.nav.Push(restoredActive)
			}
			w.recentNotes.Touch(restoredActive)
			w.mu.Unlock()
		}
		notes, dirs := countWorkspaceEntries(w.Entries())
		files.LogInfof("workspace switched: folder=%s notes=%d dirs=%d", clean, notes, dirs)
		if sup := w.Plugins(); sup != nil {
			sup.OnNotebookSwitched()
		}
		if w.ai != nil {
			w.ai.OnNotebookSwitched(clean)
		}
	}
	if w.Window() != nil {
		w.startWatching(clean)
	}
	w.RequestRedraw()
	return nil
}

// ReorderNotebooks moves a notebook entry from fromIdx to toIdx and persists `state.Notebooks`.
func (w *Workspace) ReorderNotebooks(fromIdx, toIdx int) {
	w.mu.Lock()
	if fromIdx < 0 || fromIdx >= len(w.state.Notebooks) || toIdx < 0 || toIdx >= len(w.state.Notebooks) || fromIdx == toIdx {
		w.mu.Unlock()
		return
	}
	list := append([]string(nil), w.state.Notebooks...)
	item := list[fromIdx]
	list = append(list[:fromIdx], list[fromIdx+1:]...)
	list = append(list[:toIdx], append([]string{item}, list[toIdx:]...)...)
	w.state.Notebooks = list
	w.mu.Unlock()

	w.updateStateAsync(func(st *model.AppState) {
		if fromIdx < 0 || fromIdx >= len(st.Notebooks) || toIdx < 0 || toIdx >= len(st.Notebooks) || fromIdx == toIdx {
			return
		}
		l := append([]string(nil), st.Notebooks...)
		it := l[fromIdx]
		l = append(l[:fromIdx], l[fromIdx+1:]...)
		l = append(l[:toIdx], append([]string{it}, l[toIdx:]...)...)
		st.Notebooks = l
	})
	w.RequestRedraw()
}

func entriesInDir(root string, entries []model.FileEntry, targetDir string) ([]model.FileEntry, bool) {
	cleanTarget := filepath.Clean(targetDir)
	if root != "" && filepath.Clean(root) == cleanTarget {
		return entries, true
	}
	var walk func(items []model.FileEntry) ([]model.FileEntry, bool)
	walk = func(items []model.FileEntry) ([]model.FileEntry, bool) {
		for _, it := range items {
			if !it.IsDir {
				continue
			}
			if filepath.Clean(it.Path) == cleanTarget {
				return it.Children, true
			}
			if got, ok := walk(it.Children); ok {
				return got, true
			}
		}
		return nil, false
	}
	return walk(entries)
}

// PlaceItems puts srcPaths right before or after siblingPath inside dstDir,
// moving the ones that live elsewhere first. Same-directory moves only
// change the saved order, so the existing tree is sufficient.
func (w *Workspace) PlaceItems(srcPaths []string, dstDir, siblingPath string, after bool) {
	roots := pruneDescendantPaths(srcPaths)
	if len(roots) == 0 || dstDir == "" || siblingPath == "" {
		return
	}
	cleanDst := filepath.Clean(dstDir)
	for _, p := range roots {
		if filepath.Dir(p) != cleanDst {
			_, _ = w.moveWorkspaceItems(roots, cleanDst, func(moved []files.MovedPath, batch *files.FileOrderBatch) {
				w.mu.RLock()
				manual := w.state.TreeSort == model.TreeSortManual
				w.mu.RUnlock()
				// A sorted tree decides the position itself; keep the manual order as is.
				if !manual {
					return
				}
				// Different folders can contribute the same basename. Only
				// the exact source that landed belongs in the new order.
				arrived := make(map[string]bool, len(moved))
				for _, m := range moved {
					arrived[m.OldPath] = true
				}
				names := make([]string, 0, len(roots))
				for _, root := range roots {
					if filepath.Dir(root) == cleanDst || arrived[root] {
						names = append(names, filepath.Base(root))
					}
				}
				w.collectSiblingOrder(batch, cleanDst, names, filepath.Base(siblingPath), after)
			})
			return
		}
	}
	names := make([]string, 0, len(roots))
	for _, p := range roots {
		names = append(names, filepath.Base(p))
	}
	var batch files.FileOrderBatch
	if w.collectSiblingOrder(&batch, cleanDst, names, filepath.Base(siblingPath), after) && w.persistFileOrder(&batch) {
		w.mu.RLock()
		folder, opts := w.state.Folder, w.scanOptionsLocked()
		w.mu.RUnlock()
		if opts.SortMode == model.TreeSortManual {
			w.resortNotebook(folder, opts, cleanDst)
		}
		w.RequestRedraw()
	}
}

// collectSiblingOrder queues `state.FileOrder[dir]` with names as one block
// beside sibling. names may not be in the scanned tree yet.
func (w *Workspace) collectSiblingOrder(batch *files.FileOrderBatch, dir string, names []string, sibling string, after bool) bool {
	if len(names) == 0 {
		return false
	}
	placing := make(map[string]bool, len(names))
	for _, n := range names {
		placing[n] = true
	}
	if placing[sibling] {
		return false
	}

	w.mu.RLock()
	inDir, _ := entriesInDir(w.state.Folder, w.entries, dir)
	order := make([]string, 0, len(inDir)+len(names))
	found := false
	for i := range inDir {
		base := filepath.Base(inDir[i].Path)
		switch {
		case placing[base]:
		case base != sibling:
			order = append(order, base)
		case after:
			order = append(append(order, base), names...)
			found = true
		default:
			order = append(append(order, names...), base)
			found = true
		}
	}
	w.mu.RUnlock()
	if !found {
		return false
	}

	batch.SetSiblings(dir, order)
	return true
}

func (w *Workspace) persistFileOrder(batch *files.FileOrderBatch) bool {
	w.FlushPendingState()
	order, err := batch.Persist()
	if err != nil {
		files.LogErrorf("save file order failed: %v", err)
		w.setNotice(err.Error())
		return false
	}
	w.mu.Lock()
	w.state.FileOrder = order
	w.mu.Unlock()
	return true
}

// ForgetNotebook removes root from recent Notebooks (switching to the next remaining
// notebook or clearing the active workspace if root was active) without touching files on disk.
func (w *Workspace) ForgetNotebook(root string) {
	if strings.TrimSpace(root) == "" {
		return
	}
	clean := filepath.Clean(root)

	w.bgSaveMu.Lock()
	w.mu.RLock()
	prevFolder := ""
	if w.state.Folder != "" {
		prevFolder = filepath.Clean(w.state.Folder)
	}
	w.mu.RUnlock()

	if prevFolder == clean {
		if err := w.flushDirtySessionsLocked(); err != nil {
			w.bgSaveMu.Unlock()
			w.setNotice(err.Error())
			return
		}
	}

	var switched bool
	next, err := w.updateStateSync(func(st *model.AppState) {
		filtered := make([]string, 0, len(st.Notebooks))
		for _, nb := range st.Notebooks {
			if filepath.Clean(nb) != clean {
				filtered = append(filtered, nb)
			}
		}
		st.Notebooks = filtered
		delete(st.NotebookIdentities, clean)

		filteredIgnored := make([]string, 0, len(st.IgnoredSearchFolders))
		for _, nb := range st.IgnoredSearchFolders {
			if c := filepath.Clean(nb); c != clean && !strings.HasPrefix(c, clean+string(filepath.Separator)) {
				filteredIgnored = append(filteredIgnored, nb)
			}
		}
		st.IgnoredSearchFolders = filteredIgnored

		if st.Folder != "" && filepath.Clean(st.Folder) == clean {
			switched = true
			st.OpenTabs = nil
			st.ActiveTab = ""
			nextFolder := ""
			for _, nb := range filtered {
				nbClean := filepath.Clean(nb)
				if info, statErr := os.Stat(nbClean); statErr == nil && info.IsDir() {
					nextFolder = nbClean
					break
				}
			}
			st.Folder = nextFolder
		}
	})
	if err == nil {
		var oldSessions []*editor.Session
		var oldSurfaces []*TabSurface
		w.mu.Lock()
		w.applySyncedStateLocked(next, !switched)
		if switched {
			for _, sess := range w.sessions {
				if sess != nil {
					oldSessions = append(oldSessions, sess)
				}
			}
			for _, sf := range w.surfaces {
				if sf != nil {
					oldSurfaces = append(oldSurfaces, sf)
				}
			}
			w.lastScanErr = ""
			w.sessions = make(map[string]*editor.Session)
			w.surfaces = make(map[string]*TabSurface)
			w.tabBindings = make(map[string]model.VerifiedFileTarget)
			w.draftTabs = make(map[string]bool)
			w.draftCreateFailedRev = nil
			w.lastSnapAt = make(map[string]time.Time)
			w.lastDiskMarkdown = make(map[string]diskMarkdownSnapshot)
			w.entries = nil
			w.entriesRevision++
			w.noteSource = noteSourceView{}
			w.noteSourceSyncedTab = ""
			w.closed = NewClosedTabs()
			w.nav = NewNavHistory()
			w.recentNotes.RemoveUnder(clean)
			w.historyToast = nil
			if w.historyView != nil {
				w.historyView.Close()
			}
			w.tabMenu.Close()
			w.sidebarUI.SortFilterOpen = false
			w.sidebarUI.ContextOpen = false
			w.sidebarUI.MoveSubmenuOpen = false
			w.sidebarUI.MoveHoverHold = false
			w.sidebarUI.ConfirmForgetNotebook = ""
			w.sidebarUI.FocusDir = ""
			w.sidebarUI.RevealNotePath = ""
			w.sidebarUI.ExpandedDirs = make(map[string]bool)
			w.sidebarUI.CancelRename()
			w.sidebarUI.ClearDrag()
			w.sidebarUI.ResetSelection()
			w.lastNotifiedNote = next.ActiveTab
		}
		w.mu.Unlock()
		if switched {
			for _, sess := range oldSessions {
				w.closeSessionSafely(sess)
			}
			for _, sf := range oldSurfaces {
				sf.releaseVideo()
				sf.releasePDF()
			}
			if w.videoSurf != nil {
				w.videoSurf = nil
			}
			w.persistRecentNotes()
			if w.htmlPreviewCtrl != nil {
				w.htmlPreviewCtrl.DestroyAll()
			}
			if w.pluginViewerCtrl != nil {
				w.pluginViewerCtrl.DestroyAll()
			}
			w.bindNotebookTracker(next.Folder)
		}
	}
	w.bgSaveMu.Unlock()
	if err == nil {
		removedRec, removedOK, _ := files.RemoveNotebookIn(w.dataDir, clean)
		if removedOK {
			if sup := w.Plugins(); sup != nil {
				sup.EmitNotebookRemovedEvent(removedRec.ID, removedRec.Path)
			}
		}
		theme.SetIgnoredSearchFolders(next.IgnoredSearchFolders)
	}
	if switched && err == nil {
		w.RescanNotebook()
		if w.Window() != nil {
			w.startWatching(next.Folder)
		}
		if sup := w.Plugins(); sup != nil {
			sup.OnNotebookSwitched()
		}
		if w.ai != nil {
			w.ai.OnNotebookSwitched(next.Folder)
		}
	}
	if w.searchWin != nil {
		w.searchWin.Invalidate()
	}
	w.RequestRedraw()
}

// RegisterNotebook adds folder to the notebook list without switching to it.
func (w *Workspace) RegisterNotebook(folder string) error {
	clean := filepath.Clean(folder)
	info, err := os.Stat(clean)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("notebook path is not a directory")
	}
	w.mu.RLock()
	for _, nb := range w.state.Notebooks {
		if filepath.Clean(nb) == clean {
			w.mu.RUnlock()
			return nil
		}
	}
	w.mu.RUnlock()
	next, err := w.updateStateSync(func(st *model.AppState) {
		for _, nb := range st.Notebooks {
			if filepath.Clean(nb) == clean {
				return
			}
		}
		st.Notebooks = append(st.Notebooks, clean)
	})
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.state.Notebooks = next.Notebooks
	w.mu.Unlock()
	regCtx, regCancel := context.WithTimeout(context.Background(), 5*time.Second)
	regRec, regRenamedFrom, regErr := files.EnsureNotebookContext(regCtx, w.dataDir, clean)
	regCancel()
	w.migrateLegacyReplacedAsync(w.dataDir, clean)
	if regErr == nil && regRenamedFrom != "" {
		w.handleExternalNotebookReclaim(regRenamedFrom, clean, regRec.ID)
	}
	w.RequestRedraw()
	return nil
}

func (w *Workspace) migrateLegacyReplacedAsync(appDataDir, nbRoot string) {
	if strings.TrimSpace(nbRoot) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		files.MigrateLegacyReplacedDirContext(ctx, appDataDir, nbRoot)
	}()
}

func (w *Workspace) syncStartupNotebookRegistry(ctx context.Context) {
	for _, nb := range w.Notebooks() {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		rec, renamedFrom, err := files.EnsureNotebookContext(ctx, w.dataDir, nb)
		if err == nil && renamedFrom != "" {
			w.handleExternalNotebookReclaim(renamedFrom, nb, rec.ID)
		}
	}
}

func (w *Workspace) handleExternalNotebookReclaim(renamedFrom, newRoot, nbID string) {
	oldClean := filepath.Clean(renamedFrom)
	newClean := filepath.Clean(newRoot)
	if oldClean == "" || newClean == "" || oldClean == newClean {
		return
	}
	var changed bool
	next, err := w.updateStateSync(func(st *model.AppState) {
		if st.Folder != "" && filepath.Clean(st.Folder) == oldClean {
			st.Folder = newClean
			changed = true
		}
		hasNew := false
		for _, nb := range st.Notebooks {
			if filepath.Clean(nb) == newClean {
				hasNew = true
				break
			}
		}
		filtered := make([]string, 0, len(st.Notebooks))
		for _, nb := range st.Notebooks {
			if filepath.Clean(nb) == oldClean {
				changed = true
				if !hasNew {
					filtered = append(filtered, newClean)
					hasNew = true
				}
				continue
			}
			filtered = append(filtered, nb)
		}
		st.Notebooks = filtered
		if len(st.NotebookIdentities) > 0 {
			if loc, ok := st.NotebookIdentities[oldClean]; ok {
				delete(st.NotebookIdentities, oldClean)
				if loc != "" {
					st.NotebookIdentities[newClean] = loc
				}
				changed = true
			}
		}
	})
	if err == nil && changed {
		files.RebaseFileOrder(oldClean, newClean)
		files.MoveNotebookUIState(oldClean, newClean)
		MoveVideoProgress(oldClean, newClean)
		order := files.LoadState().FileOrder
		w.mu.Lock()
		w.state.Folder = next.Folder
		w.state.Notebooks = next.Notebooks
		w.state.NotebookIdentities = next.NotebookIdentities
		w.state.FileOrder = order
		w.mu.Unlock()
	}
	if sup := w.Plugins(); sup != nil {
		sup.RenameNotebookRoot(oldClean, newClean)
		if nbID != "" {
			sup.EmitNotebookRenamedEvent(nbID, oldClean, newClean)
		}
	}
}

// ChooseNotebookDialog opens the native directory picker to switch notebooks.
func (w *Workspace) ChooseNotebookDialog() {
	w.chooseFolder(func(path string) { _ = w.SetNotebook(path) })
}

// chooseFolder reports the folder picked in the native dialog on the main thread.
func (w *Workspace) chooseFolder(picked func(path string)) {
	if !mygo.App.IsReady() {
		return
	}
	win := w.Window()
	go func() {
		paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
			Title:     theme.Tr("选择笔记本文件夹", "Choose notebook folder"),
			Directory: true,
		})
		if err == nil && len(paths) > 0 && paths[0] != "" {
			mygo.RunOnMain(func() { picked(paths[0]) })
		}
	}()
}

// needsOnboarding keeps the first-run guide off anything already on screen:
// a file opened from the system, Settings, or an open dialog.
func (w *Workspace) needsOnboarding() bool {
	w.mu.RLock()
	st, tabs := w.state, len(w.sessions)+len(w.surfaces)
	w.mu.RUnlock()
	return modals.NeedsOnboarding(st) && tabs == 0 && len(st.OpenTabs) == 0 && !w.modals.IsSettingsOpen()
}

// compareFileTrees distinguishes a visible change from refreshed metadata
// in one walk. Even without a reorder, later sorts need up-to-date mtimes.
func compareFileTrees(a, b []model.FileEntry) (changed, metadataChanged bool) {
	if len(a) != len(b) {
		return true, true
	}
	for i := range a {
		x, y := &a[i], &b[i]
		if x.Path != y.Path || x.Name != y.Name || x.RawName != y.RawName ||
			x.IsDir != y.IsDir || x.IsMarkdown != y.IsMarkdown {
			return true, true
		}
		if x.Identity != y.Identity || x.ModUnix != y.ModUnix || x.Size != y.Size {
			metadataChanged = true
		}
		if len(x.Children) > 0 || len(y.Children) > 0 {
			childChanged, childMeta := compareFileTrees(x.Children, y.Children)
			if childChanged {
				return true, true
			}
			metadataChanged = metadataChanged || childMeta
		}
	}
	return false, metadataChanged
}

func (w *Workspace) resortNotebook(folder string, opts files.ScanOptions, target string) {
	w.mu.RLock()
	entries, rev := w.entries, w.entriesRevision
	valid := w.state.Folder == folder && folder != "" && entries != nil && w.lastScanErr == ""
	w.mu.RUnlock()
	if valid {
		if sorted, ok := files.ResortNotebook(filepath.Clean(folder), entries, opts, target); ok {
			w.mu.Lock()
			if w.state.Folder == folder && w.entriesRevision == rev && w.lastScanErr == "" && scanOptionsEqual(opts, w.scanOptionsLocked()) {
				w.entries = sorted
				w.entriesRevision++
				w.mu.Unlock()
				files.SaveTreeSnapshotAsync(w.dataDir, folder, opts, sorted)
				return
			}
			w.mu.Unlock()
		}
	}
	w.RescanNotebook()
}

// RescanNotebook rescans the active notebook directory using current ScanOptions.
func (w *Workspace) RescanNotebook() {
	_ = w.rescanNotebook()
}

func (w *Workspace) rescanNotebook() bool {
	w.mu.RLock()
	folder := w.state.Folder
	entries, entriesRevision := w.entries, w.entriesRevision
	opts := w.scanOptionsLocked()
	w.mu.RUnlock()
	var list []model.FileEntry
	var err error
	if folder != "" {
		list, err = files.ScanNotebook(folder, opts)
		if err == nil {
			captureWindowsDirIdentities(list, entries)
		}
	}
	w.mu.Lock()
	if w.state.Folder != folder || w.entriesRevision != entriesRevision || !scanOptionsEqual(w.scanOptionsLocked(), opts) {
		w.mu.Unlock()
		return false
	}
	var changed bool
	var scanErr string
	if err != nil {
		errStr := err.Error()
		changed = w.lastScanErr != errStr
		w.lastScanErr = errStr
		if changed {
			scanErr = errStr
			w.entriesRevision++
		}
	} else {
		var metaChanged bool
		changed, metaChanged = compareFileTrees(w.entries, list)
		w.lastScanErr = ""
		if metaChanged || w.entries == nil {
			w.entries = list
			w.entriesRevision++
		}
	}
	w.mu.Unlock()
	if err == nil && folder != "" && (changed || len(entries) == 0) {
		files.SaveTreeSnapshotAsync(w.dataDir, folder, opts, list)
	}
	if err != nil && changed {
		files.LogWarnf("workspace scan failed: folder=%s err=%v", folder, err)
		w.notify(scanErr, "error")
	}
	return changed
}

func (w *Workspace) targetCreateDir(root string) string {
	cleanRoot := filepath.Clean(root)
	w.mu.RLock()
	focusDir := w.sidebarUI.FocusDir
	active := w.state.ActiveTab
	w.mu.RUnlock()

	if focusDir != "" {
		cleanFocus := filepath.Clean(focusDir)
		if cleanFocus == cleanRoot || strings.HasPrefix(cleanFocus, cleanRoot+string(filepath.Separator)) {
			if st, err := os.Stat(cleanFocus); err == nil && st.IsDir() {
				return cleanFocus
			}
		}
	}
	if active != "" {
		parent := filepath.Dir(filepath.Clean(active))
		if parent != cleanRoot && strings.HasPrefix(parent, cleanRoot+string(filepath.Separator)) {
			if st, err := os.Stat(parent); err == nil && st.IsDir() {
				return parent
			}
		}
	}
	return cleanRoot
}

func (w *Workspace) expandDirsForItem(root, path string) {
	root = filepath.Clean(root)
	for dir := filepath.Dir(path); dir != root && isSameOrDescendant(dir, root); dir = filepath.Dir(dir) {
		w.sidebarUI.ExpandedDirs[dir] = true
	}
}

func (w *Workspace) beginCreatedItemRename(root, path string, isDir bool) {
	if active := w.ActiveNotePath(); active != "" {
		if sess := w.SessionFor(active); sess != nil && sess.HasInlineTitleDraft() {
			sess.CancelInlineTitleEdit()
		}
	}
	w.expandDirsForItem(root, path)
	w.modals.CloseSettings()
	w.ai.SetFullscreen(false)
	w.sidebarUI.StartRename(path, isDir)
	w.sidebarUI.RenamingNewItem = true
	w.RequestRedraw()
}

func (w *Workspace) beginCreatedNoteInlineTitle(root, path string, sess *editor.Session) {
	w.expandDirsForItem(root, path)
	w.modals.CloseSettings()
	w.ai.SetFullscreen(false)
	w.sidebarUI.CancelRename()
	sess.SetInlineTitleEnabled(true)
	sess.FocusInlineTitle(true)
	w.RequestRedraw()
}

// FocusCurrentNoteTitle scrolls the active Markdown note to its paper-top inline title
// and selects all text for quick renaming, or falls back to sidebar rename when disabled.
func (w *Workspace) FocusCurrentNoteTitle() {
	w.mu.RLock()
	active := w.state.ActiveTab
	sess := w.sessions[active]
	surf := w.surfaces[active]
	showInline := w.state.ShowNoteTitleOn()
	folder := w.state.Folder
	isDraft := w.draftTabs[active]
	w.mu.RUnlock()
	if active == "" {
		return
	}
	if sess != nil && surf == nil && !w.noteSourceActive(active) && showInline {
		w.sidebarUI.CancelRename()
		sess.SetInlineTitleEnabled(true)
		sess.FocusInlineTitle(true)
		w.RequestRedraw()
		return
	}
	if !isDraft && folder != "" && !isExternalFile(active, folder) {
		w.sidebarUI.StartRename(active, false)
		w.RequestRedraw()
	}
}

const draftTabFilePrefix = ".block-draft-"

func isDraftTabPath(p string) bool {
	if p == "" {
		return false
	}
	base := filepath.Base(p)
	return strings.HasPrefix(base, draftTabFilePrefix) && strings.HasSuffix(base, ".md")
}

// OpenNewTab opens a blank in-memory draft tab without creating an empty file
// on disk. The real note file is created only once the user enters content.
func (w *Workspace) OpenNewTab() {
	w.openDraftTab(true)
}

// The writing action on the ocean start page goes straight to the body.
// Normal new tabs still start at the title when it is visible.
func (w *Workspace) openDraftTab(focusTitle bool) {
	folder := w.ActiveNotebook()
	if folder == "" {
		w.setNotice(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
		return
	}
	w.modals.CloseSettings()
	w.exportCtrl.Close()
	w.historyView.Close()
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	w.sidebarUI.FocusDir = ""

	w.mu.RLock()
	curActive := w.state.ActiveTab
	curIsDraft := w.draftTabs[curActive]
	curSess := w.sessions[curActive]
	focusTitle = focusTitle && w.state.ShowNoteTitleOn()
	w.mu.RUnlock()
	if curIsDraft && curSess != nil && strings.TrimSpace(curSess.Markdown()) == "" && !curSess.HasInlineTitleDraft() {
		if focusTitle {
			curSess.FocusInlineTitle(false)
		} else {
			curSess.FocusBlock(0)
		}
		w.RequestRedraw()
		return
	}
	if curActive != "" {
		w.settleInlineTitleDraft(curActive)
	}

	targetDir := w.targetCreateDir(folder)
	if targetDir == "" {
		targetDir = folder
	}
	w.mu.Lock()
	w.draftSeq++
	draftPath := filepath.Clean(filepath.Join(targetDir, fmt.Sprintf("%s%d.md", draftTabFilePrefix, w.draftSeq)))
	w.mu.Unlock()

	doc := w.codec.Parse("")
	sess := w.newEditorSession(draftPath, doc)
	sess.SetDiskFingerprint(files.TextFingerprint("", false))
	sess.MarkSaved()
	noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(draftPath, folder)
	sess.SetPathScopeAnchor(noteDir, noteDirInfo, projRoot, projRootInfo, belongs)

	w.mu.Lock()
	if w.draftTabs == nil {
		w.draftTabs = make(map[string]bool)
		w.draftCreateFailedRev = nil
	}
	if prevSess := w.sessions[w.state.ActiveTab]; prevSess != nil {
		prevSess.ClearTransientOverlays()
	}
	w.draftTabs[draftPath] = true
	w.sessions[draftPath] = sess
	w.state.OpenTabs, w.state.ActiveTab = w.tabOps.OpenOrFocus(w.state.OpenTabs, w.state.ActiveTab, draftPath)
	w.mu.Unlock()

	if focusTitle {
		sess.FocusInlineTitle(false)
	} else {
		sess.FocusBlock(0)
	}
	w.RequestRedraw()
}

func (w *Workspace) materializeReadyDraftTabs(explicit bool) error {
	w.mu.RLock()
	ready := make([]string, 0, len(w.draftTabs))
	for p := range w.draftTabs {
		sess := w.sessions[p]
		if sess == nil {
			continue
		}
		// Autosave must not commit a title while it is still being typed.
		if sess.HasInlineTitleDraft() {
			if !explicit {
				continue
			}
		} else if !sess.Dirty() && !w.noteSourceDirtyLocked(p) {
			continue
		}
		// Rendering runs every frame. Retry failed creation only after
		// another edit or an explicit flush.
		if rev, failed := w.draftCreateFailedRev[p]; !explicit && failed && rev == sess.DocRev() {
			continue
		}
		ready = append(ready, p)
	}
	w.mu.RUnlock()
	var firstErr error
	for _, p := range ready {
		if _, err := w.materializeDraftTab(p, false); err != nil {
			w.mu.Lock()
			if sess := w.sessions[p]; sess != nil && w.draftTabs[p] {
				if w.draftCreateFailedRev == nil {
					w.draftCreateFailedRev = make(map[string]uint64)
				}
				w.draftCreateFailedRev[p] = sess.DocRev()
			}
			w.mu.Unlock()
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (w *Workspace) materializeDraftWithContent(draftPath string, pendingPaste bool) string {
	created, err := w.materializeDraftTab(draftPath, pendingPaste)
	if err != nil {
		w.setNotice(err.Error())
	}
	return created
}

func draftHasContent(sess *editor.Session, inSource, sourceDirty bool, sourceText string) bool {
	if inSource {
		return sourceDirty && sourceText != ""
	}
	return sess.Dirty() && strings.TrimSpace(sess.Markdown()) != ""
}

func (w *Workspace) materializeDraftTab(draftPath string, pendingPaste bool) (string, error) {
	cleanDraft := filepath.Clean(draftPath)
	w.mu.RLock()
	if !w.draftTabs[cleanDraft] {
		w.mu.RUnlock()
		return "", nil
	}
	sess := w.sessions[cleanDraft]
	folder := w.state.Folder
	inSource := w.noteSourceActiveLocked(cleanDraft)
	sourceDirty := w.noteSource.dirty
	sourceText := w.noteSource.text
	w.mu.RUnlock()
	if sess == nil {
		return "", nil
	}
	if !pendingPaste && sess.HasInlineTitleDraft() {
		if err := sess.CommitInlineTitle(); err != nil {
			return "", err
		}
		if created := sess.NotePath(); created != cleanDraft {
			return created, nil
		}
	}
	if !pendingPaste && !draftHasContent(sess, inSource, sourceDirty, sourceText) {
		return "", nil
	}
	dir := filepath.Dir(cleanDraft)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = folder
	}
	if dir == "" {
		return "", errors.New(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
	}
	return w.createDraftFile(cleanDraft, sess, folder, dir, "")
}

// CreateNewNote creates an Untitled.md / 未命名.md note, switches to it immediately, and starts inline rename.
func (w *Workspace) CreateNewNote() (string, error) {
	folder := w.ActiveNotebook()
	if folder == "" {
		return "", errors.New(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
	}
	return w.CreateNewNoteIn(w.targetCreateDir(folder))
}

// CreateNewNoteIn creates a new note inside dir, opens it, and starts inline rename.
func (w *Workspace) CreateNewNoteIn(dir string) (string, error) {
	folder := w.ActiveNotebook()
	if folder == "" || dir == "" {
		return "", errors.New(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
	}
	created, err := files.CreateNewNote(dir, theme.IsEn())
	if err != nil {
		w.setNotice(err.Error())
		return "", err
	}
	w.RescanNotebook()
	if err := w.openNoteInternal(created, true, true, 0); err != nil {
		w.setNotice(err.Error())
	}
	if sess := w.SessionFor(created); sess != nil && w.State().ShowNoteTitleOn() {
		w.beginCreatedNoteInlineTitle(folder, created, sess)
	} else {
		w.beginCreatedItemRename(folder, created, false)
	}
	return created, nil
}

// CreateNewFolder creates a new subfolder in the target notebook folder,
// places it at the bottom of sibling folders, and starts inline rename.
func (w *Workspace) CreateNewFolder() (string, error) {
	folder := w.ActiveNotebook()
	if folder == "" {
		return "", errors.New(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
	}
	return w.CreateNewFolderIn(w.targetCreateDir(folder))
}

// CreateNewFolderIn creates a new subfolder inside dir, places it at the
// bottom of sibling folders, and starts inline rename.
func (w *Workspace) CreateNewFolderIn(dir string) (string, error) {
	folder := w.ActiveNotebook()
	if folder == "" || dir == "" {
		return "", errors.New(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
	}
	created, err := files.CreateNewFolder(dir, theme.IsEn())
	if err != nil {
		w.setNotice(err.Error())
		return "", err
	}
	w.RescanNotebook()
	if w.placeCreatedFolderAtBottom(dir, created) {
		w.RescanNotebook()
	}
	w.beginCreatedItemRename(folder, created, true)
	return created, nil
}

func (w *Workspace) placeCreatedFolderAtBottom(targetDir, created string) bool {
	cleanTarget := filepath.Clean(targetDir)
	cleanCreated := filepath.Clean(created)
	createdBase := filepath.Base(cleanCreated)
	if createdBase == "" || createdBase == "." {
		return false
	}

	w.mu.RLock()
	sortMode := w.state.TreeSort
	root := w.state.Folder
	hasFileOrder := len(w.state.FileOrder) > 0
	inDir, found := entriesInDir(root, w.entries, cleanTarget)
	inDirSnap := append([]model.FileEntry(nil), inDir...)
	w.mu.RUnlock()

	if sortMode != model.TreeSortManual {
		if !hasFileOrder {
			return false
		}
		nextState, err := w.updateStateSync(func(st *model.AppState) {
			if len(st.FileOrder) == 0 {
				return
			}
			for key, children := range st.FileOrder {
				if filepath.Clean(key) != cleanTarget {
					continue
				}
				filtered := make([]string, 0, len(children)+1)
				for _, child := range children {
					full := child
					if !filepath.IsAbs(full) {
						full = filepath.Join(cleanTarget, child)
					}
					if filepath.Clean(full) != cleanCreated {
						filtered = append(filtered, child)
					}
				}
				st.FileOrder[key] = append(filtered, createdBase)
			}
		})
		if err == nil {
			w.mu.Lock()
			w.applySyncedStateLocked(nextState, true)
			w.mu.Unlock()
		}
		return false
	}

	if !found {
		return false
	}

	var dirs, regularFiles []string
	lastDirIdx := -1
	createdIdx := -1
	for i, it := range inDirSnap {
		b := filepath.Base(it.Path)
		if it.IsDir {
			lastDirIdx = i
			if filepath.Clean(it.Path) == cleanCreated {
				createdIdx = i
				continue
			}
			dirs = append(dirs, b)
		} else {
			regularFiles = append(regularFiles, b)
		}
	}
	dirs = append(dirs, createdBase)
	combined := append(dirs, regularFiles...)

	nextState, err := w.updateStateSync(func(st *model.AppState) {
		if st.FileOrder == nil {
			st.FileOrder = make(map[string][]string)
		}
		for key := range st.FileOrder {
			if key != cleanTarget && filepath.Clean(key) == cleanTarget {
				delete(st.FileOrder, key)
			}
		}
		st.FileOrder[cleanTarget] = combined
	})
	if err == nil {
		w.mu.Lock()
		w.applySyncedStateLocked(nextState, true)
		w.mu.Unlock()
	}
	return createdIdx != lastDirIdx
}

func (w *Workspace) finishSidebarRename(oldPath, newName string) error {
	newNote := w.sidebarUI.RenamingNewItem && !w.sidebarUI.RenamingDir
	path, err := w.RenameWorkspaceItem(oldPath, newName)
	if err != nil {
		return err
	}
	if newNote {
		if err := w.openNoteInternal(path, true, true, 0); err != nil {
			w.setNotice(err.Error())
		} else if sess := w.SessionFor(path); sess != nil {
			sess.FocusBlock(0)
		}
	}
	return nil
}

func (w *Workspace) configureInlineTitle(sess *editor.Session, showNoteTitle bool) {
	if sess == nil {
		return
	}
	sess.SetInlineTitleEnabled(showNoteTitle)
	sess.SetInlineTitleCallbacks(editor.InlineTitleCallbacks{
		Validate: w.validateInlineNoteTitle,
		Commit:   w.commitInlineNoteTitle,
	})
}

func (w *Workspace) validateInlineNoteTitle(notePath, newTitle string) error {
	if strings.TrimSpace(notePath) == "" {
		return nil
	}
	_, err := files.ValidateRenameTarget(notePath, newTitle)
	return err
}

func (w *Workspace) commitInlineNoteTitle(notePath, newTitle string) error {
	clean := filepath.Clean(notePath)
	if isDraftTabPath(clean) {
		_, err := w.materializeDraftTabWithTitle(clean, newTitle)
		return err
	}
	_, err := w.renameWorkspaceItemInternal(clean, newTitle, false)
	return err
}

func (w *Workspace) materializeDraftTabWithTitle(draftPath, newTitle string) (string, error) {
	cleanDraft := filepath.Clean(draftPath)
	w.mu.RLock()
	if !w.draftTabs[cleanDraft] {
		w.mu.RUnlock()
		return "", errors.New(theme.Tr("草稿标签页已失效", "Draft tab is no longer active"))
	}
	sess := w.sessions[cleanDraft]
	folder := w.state.Folder
	w.mu.RUnlock()
	if sess == nil {
		return "", errors.New(theme.Tr("草稿标签页已失效", "Draft tab is no longer active"))
	}
	dir := filepath.Dir(cleanDraft)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = folder
	}
	if dir == "" {
		return "", errors.New(theme.Tr("请先打开一个笔记本文件夹", "Open a notebook folder first"))
	}
	if strings.TrimSpace(newTitle) == "" {
		return "", errors.New(theme.Tr("名称不能为空", "Name cannot be empty"))
	}
	return w.createDraftFile(cleanDraft, sess, folder, dir, newTitle)
}

func (w *Workspace) createDraftFile(cleanDraft string, sess *editor.Session, folder, dir, title string) (string, error) {
	w.markSelfWriteWindow(800 * time.Millisecond)
	// Keep the draft and empty-file creation together. Removing a stale
	// path later could delete an external replacement.
	w.mu.Lock()
	if !w.draftTabs[cleanDraft] || w.sessions[cleanDraft] != sess {
		w.mu.Unlock()
		return "", errors.New(theme.Tr("草稿标签页已失效", "Draft tab is no longer active"))
	}
	var cleanCreated string
	var err error
	if title == "" {
		cleanCreated, err = files.CreateNewNote(dir, theme.IsEn())
	} else {
		cleanCreated, err = files.CreateTitledNote(dir, title)
	}
	if err != nil {
		w.mu.Unlock()
		return "", err
	}
	delete(w.draftCreateFailedRev, cleanDraft)
	delete(w.draftTabs, cleanDraft)
	delete(w.sessions, cleanDraft)
	w.sessions[cleanCreated] = sess
	w.state.OpenTabs = rebasePathList(w.state.OpenTabs, cleanDraft, cleanCreated)
	if w.state.ActiveTab == cleanDraft {
		w.state.ActiveTab = cleanCreated
	}
	w.nav.Rebase(cleanDraft, cleanCreated)
	if w.tabMenu.TabMenuOpen && filepath.Clean(w.tabMenu.TabMenuPath) == cleanDraft {
		w.tabMenu.TabMenuPath = cleanCreated
	}
	materializedInSource := false
	if w.noteSource.st != nil && filepath.Clean(w.noteSource.tab) == cleanDraft {
		w.noteSource.tab = cleanCreated
		w.noteSource.st.Label = filepath.Base(cleanCreated)
		w.noteSourceSyncedTab = cleanCreated
		materializedInSource = true
	}
	tabs := append([]string(nil), w.state.OpenTabs...)
	active := w.state.ActiveTab
	w.mu.Unlock()
	if materializedInSource {
		w.persistNoteSourceMode(cleanCreated, true)
	}

	sess.SetDiskFingerprint(files.TextFingerprint("", false))
	sess.SetNotePath(cleanCreated)
	noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(cleanCreated, folder)
	sess.SetPathScopeAnchor(noteDir, noteDirInfo, projRoot, projRootInfo, belongs)
	if sup := w.Plugins(); title != "" && sup != nil && files.IsMarkdown(cleanCreated) {
		sup.NotifyNoteSaved(cleanCreated)
	}

	w.RescanNotebook()
	w.persistTabs(tabs, active)
	w.RequestRedraw()
	return cleanCreated, nil
}

func (w *Workspace) settleInlineTitleDraft(path string) string {
	clean := filepath.Clean(path)
	if clean == "" {
		return ""
	}
	// An unloaded tab cannot have a live title draft. SessionFor would
	// synchronously load it just as we are about to switch away.
	w.mu.RLock()
	sess := w.sessions[clean]
	w.mu.RUnlock()
	if sess == nil || !sess.HasInlineTitleDraft() {
		return clean
	}
	if err := sess.CommitInlineTitle(); err != nil {
		if !isDraftTabPath(clean) {
			sess.CancelInlineTitleEdit()
		}
		w.setNotice(fmt.Sprintf(theme.Tr("标题未修改：%s", "Title not changed: %s"), err.Error()))
		return clean
	}
	if next := filepath.Clean(sess.NotePath()); next != "" {
		return next
	}
	return clean
}

// RenameWorkspaceItem renames oldPath to newName on disk and rebases open tabs, sessions, surfaces, and history.
func (w *Workspace) RenameWorkspaceItem(oldPath, newName string) (string, error) {
	return w.renameWorkspaceItemInternal(oldPath, newName, true)
}

func (w *Workspace) renameWorkspaceItemInternal(oldPath, newName string, notifyErr bool) (string, error) {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	if err := w.flushDirtySessionsExceptLocked(oldPath); err != nil {
		files.LogErrorf("rename failed: path=%s err=%v", oldPath, err)
		if notifyErr {
			w.setNotice(err.Error())
		}
		return "", err
	}
	info, statErr := os.Lstat(oldPath)
	isDir := statErr == nil && info.IsDir()
	newPath, err := files.RenameItem(oldPath, newName)
	if err != nil {
		files.LogErrorf("rename failed: path=%s err=%v", oldPath, err)
		if notifyErr {
			w.setNotice(err.Error())
		}
		return "", err
	}
	var reloc files.RelocateResult
	if isDir || !files.IsMarkdown(oldPath) {
		nbRoots, assetsFolder := w.workspaceAssetRelocateContext()
		reloc = files.RelocateMovedAssets([]files.MovedPath{{
			OldPath: filepath.Clean(oldPath),
			NewPath: filepath.Clean(newPath),
			IsDir:   isDir,
		}}, nbRoots, assetsFolder)
	}
	w.rebaseRenamedPaths(oldPath, newPath)
	w.syncRewrittenNotes(reloc.RewrittenNotes)
	nextState := files.LoadState()
	w.mu.Lock()
	w.state.FileOrder = nextState.FileOrder
	w.mu.Unlock()
	if isDir {
		w.syncRenamedNotebooksAfterFSChange(oldPath, newPath)
	}
	if sup := w.Plugins(); sup != nil {
		if isDir {
			sup.NotifyFolderDeleted(oldPath)
		} else {
			if files.IsMarkdown(oldPath) {
				sup.NotifyNoteDeleted(oldPath)
			}
			if files.IsMarkdown(newPath) {
				sup.NotifyNoteSaved(newPath)
			}
			if files.IsMarkdown(oldPath) && files.IsMarkdown(newPath) && filepath.Clean(oldPath) != filepath.Clean(newPath) {
				sup.NotifyNoteRenamed(oldPath, newPath, nil)
			}
		}
		for p := range reloc.RewrittenNotes {
			if p != filepath.Clean(newPath) && files.IsMarkdown(p) {
				sup.NotifyNoteSaved(p)
			}
		}
	}
	w.RescanNotebook()
	w.RequestRedraw()
	return newPath, nil
}

// workspaceAssetRelocateContext returns the current notebook roots and
// configured assets folder name for asset relocation during move/copy/rename.
func (w *Workspace) workspaceAssetRelocateContext() ([]string, string) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	roots := make([]string, 0, len(w.state.Notebooks)+1)
	if w.state.Folder != "" {
		roots = append(roots, w.state.Folder)
	}
	roots = append(roots, w.state.Notebooks...)
	assetsFolder := strings.TrimSpace(w.state.AssetsFolder)
	if assetsFolder == "" {
		assetsFolder = "assets"
	}
	return roots, assetsFolder
}

// installWrittenNoteSource keeps a large open note on the same lossless path
// after a verified whole-note write, including transitions from a block tab.
func (w *Workspace) installWrittenNoteSource(path, content string, fp int64) {
	w.installWrittenSurface(path, writtenNoteSurface(path, content, fp))
}

func writtenNoteSurface(path, content string, fp int64) *TabSurface {
	text, bom := strings.CutPrefix(content, "\ufeff")
	src := model.SourceFile{Text: text, BOM: bom, DiskFingerprint: fp, Lightweight: true}
	cf := model.ClassifiedFile{Kind: model.OpenKindSource, RawSize: int64(len(content)), Source: &src}
	return NewTabSurfacePreloaded(path, cf)
}

func (w *Workspace) installWrittenSurface(path string, surface *TabSurface) {
	binding, _ := w.tabBinding(path)
	w.installTabSurface(path, surface, &binding)
	w.mu.Lock()
	w.bumpDiskWriteSeqLocked(path)
	delete(w.lastDiskMarkdown, path)
	w.mu.Unlock()
}

// syncRewrittenNotes refreshes open editor sessions whose backing Markdown
// files were rewritten on disk after asset relocation, without triggering
// false external-conflict prompts.
func (w *Workspace) syncRewrittenNotes(rewritten map[string]string) {
	if len(rewritten) == 0 {
		return
	}
	for absPath, content := range rewritten {
		clean := filepath.Clean(absPath)
		w.mu.RLock()
		sessPath := w.openSessionPathLocked(clean)
		sess := w.sessions[sessPath]
		surf := w.surfaces[sessPath]
		w.mu.RUnlock()
		if sess == nil && surf == nil || w.isNoteEditorDirty(sessPath) {
			continue
		}
		if info, err := os.Lstat(sessPath); err == nil && info.Mode().IsRegular() {
			w.updateTabBindingIdentity(sessPath, info, files.PathIdentity(sessPath))
		}
		if surf != nil || files.PreferSourceEditor(content) {
			w.installWrittenNoteSource(sessPath, content, files.TextFingerprint(content, false))
			continue
		}
		doc := w.codec.Parse(content)
		w.mu.Lock()
		delete(w.surfaces, sessPath)
		sess.SetDiskFingerprint(files.TextFingerprint(content, false))
		sess.SetDoc(doc)
		sess.MarkSaved()
		if w.noteSourceActiveLocked(clean) && w.noteSource.st.Buffer != nil {
			buf := w.noteSource.st.Buffer
			buf.Reset(content)
			w.noteSource.codeVersion = buf.Version()
			w.noteSource.text = content
			w.noteSource.savedText = content
			w.noteSource.dirty = false
			w.noteSource.recordedUndo = false
			w.noteSource.docRev = sess.DocRev()
		}
		w.bumpDiskWriteSeqLocked(sessPath)
		delete(w.lastDiskMarkdown, clean)
		w.mu.Unlock()
	}
}

// MoveWorkspaceItem moves srcPath into dstDir and rebases open tabs, sessions, surfaces, and history.
func (w *Workspace) MoveWorkspaceItem(srcPath, dstDir string) (string, error) {
	moved, err := w.MoveWorkspaceItems([]string{srcPath}, dstDir)
	if len(moved) > 0 {
		return moved[0], err
	}
	return "", err
}

// MoveWorkspaceItems moves one or more items into dstDir in a single batch,
// pruning nested descendants, relocating referenced local static assets so
// relative paths stay valid, rebasing open tabs/sessions/annotations/selection,
// and rescanning the notebook once.
func (w *Workspace) MoveWorkspaceItems(srcPaths []string, dstDir string) ([]string, error) {
	return w.moveWorkspaceItems(srcPaths, dstDir, nil)
}

// moveWorkspaceItems calls beforeRescan with successful moves once everything is
// rebased, so callers can settle the order within the same tree update.
func (w *Workspace) moveWorkspaceItems(srcPaths []string, dstDir string, beforeRescan func(moved []files.MovedPath, batch *files.FileOrderBatch)) ([]string, error) {
	roots := pruneDescendantPaths(srcPaths)
	if len(roots) == 0 || strings.TrimSpace(dstDir) == "" {
		return nil, nil
	}
	cleanDst := filepath.Clean(dstDir)

	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()

	targets := roots[:0]
	for _, path := range roots {
		if filepath.Dir(path) != cleanDst {
			targets = append(targets, path)
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	pending, err := w.flushFileBatchLocked(targets)
	if err != nil {
		w.setNotice(err.Error())
		return nil, err
	}
	var batch files.FileOrderBatch
	var moved []string
	var movedEntries []files.MovedPath
	var firstErr error
	for _, cleanSrc := range targets {
		item := pending[cleanSrc]
		var newPath string
		err := item.check(w)
		if err == nil {
			newPath, err = batch.MoveItem(cleanSrc, cleanDst, item.info)
		}
		if err != nil {
			item.notifySaved(w)
			files.LogErrorf("move failed: src=%s dst=%s err=%v", cleanSrc, cleanDst, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		moved = append(moved, newPath)
		movedEntries = append(movedEntries, files.MovedPath{
			OldPath: cleanSrc,
			NewPath: filepath.Clean(newPath),
			IsDir:   item.info.IsDir(),
		})
	}
	if len(movedEntries) > 0 {
		// Relocate referenced local assets and update relative links BEFORE
		// rebasing open sessions so SetNotePath's media reload finds assets
		// already in place at their new paths.
		nbRoots, assetsFolder := w.workspaceAssetRelocateContext()
		reloc := files.RelocateMovedAssets(movedEntries, nbRoots, assetsFolder)

		for _, m := range movedEntries {
			w.rebaseRenamedPaths(m.OldPath, m.NewPath)
			if m.IsDir {
				w.syncRenamedNotebooksAfterFSChange(m.OldPath, m.NewPath)
			}
		}
		w.syncRewrittenNotes(reloc.RewrittenNotes)

		if sup := w.Plugins(); sup != nil {
			notified := make(map[string]bool, len(movedEntries))
			for _, m := range movedEntries {
				if m.IsDir {
					sup.NotifyFolderDeleted(m.OldPath)
				} else {
					if files.IsMarkdown(m.OldPath) {
						sup.NotifyNoteDeleted(m.OldPath)
					}
					if files.IsMarkdown(m.NewPath) {
						sup.NotifyNoteSaved(m.NewPath)
						notified[m.NewPath] = true
					}
					if files.IsMarkdown(m.OldPath) && files.IsMarkdown(m.NewPath) && filepath.Clean(m.OldPath) != filepath.Clean(m.NewPath) {
						sup.NotifyNoteRenamed(m.OldPath, m.NewPath, nil)
					}
				}
			}
			for p := range reloc.RewrittenNotes {
				if !notified[p] && files.IsMarkdown(p) {
					sup.NotifyNoteSaved(p)
				}
			}
		}

		w.sidebarUI.ExpandedDirs[cleanDst] = true
		if beforeRescan != nil {
			beforeRescan(movedEntries, &batch)
		}
		w.persistFileOrder(&batch)
		w.RescanNotebook()
		w.RequestRedraw()
	}
	if firstErr != nil {
		w.setNotice(firstErr.Error())
	}
	return moved, firstErr
}

// CopyWorkspaceItems copies one or more items into dstDir, flushing dirty
// sessions first so copies reflect unsaved edits, copying referenced local
// static assets when pasting into another directory, then selecting the new copies.
func (w *Workspace) CopyWorkspaceItems(srcPaths []string, dstDir string) ([]string, error) {
	roots := pruneDescendantPaths(srcPaths)
	if len(roots) == 0 || strings.TrimSpace(dstDir) == "" {
		return nil, nil
	}
	cleanDst := filepath.Clean(dstDir)

	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	if err := w.flushDirtySessionsLocked(); err != nil {
		w.setNotice(err.Error())
		return nil, err
	}

	var batch files.FileOrderBatch
	var created []string
	var copiedEntries []files.MovedPath
	var firstErr error
	for _, srcPath := range roots {
		cleanSrc := filepath.Clean(srcPath)
		newPath, err := batch.CopyItem(cleanSrc, cleanDst)
		if err != nil {
			files.LogErrorf("copy failed: src=%s dst=%s err=%v", srcPath, cleanDst, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		created = append(created, newPath)
		info, statErr := os.Lstat(newPath)
		isDir := statErr == nil && info.IsDir()
		if filepath.Dir(cleanSrc) != cleanDst {
			copiedEntries = append(copiedEntries, files.MovedPath{
				OldPath: cleanSrc,
				NewPath: filepath.Clean(newPath),
				IsDir:   isDir,
			})
		}
	}
	if len(copiedEntries) > 0 {
		nbRoots, assetsFolder := w.workspaceAssetRelocateContext()
		_ = files.RelocateCopiedAssets(copiedEntries, nbRoots, assetsFolder)
	}
	if sup := w.Plugins(); sup != nil {
		for _, newPath := range created {
			if info, statErr := os.Lstat(newPath); statErr == nil && !info.IsDir() && files.IsMarkdown(newPath) {
				sup.NotifyNoteSaved(newPath)
			}
		}
	}
	if len(created) > 0 {
		if activeNB := w.ActiveNotebook(); activeNB != "" && isSameOrDescendant(cleanDst, activeNB) {
			w.sidebarUI.ExpandedDirs[cleanDst] = true
		}
		w.persistFileOrder(&batch)
		if len(created) > 1 {
			w.sidebarUI.SetSelectedPaths(created)
		} else {
			info, statErr := os.Lstat(created[0])
			w.sidebarUI.SelectSingle(created[0], statErr == nil && info.IsDir())
			w.sidebarUI.RevealCursor = true
		}
		w.RescanNotebook()
		w.RequestRedraw()
	}
	if firstErr != nil {
		w.setNotice(firstErr.Error())
	}
	return created, firstErr
}

// DuplicateWorkspaceItems duplicates one or more items beside their originals.
func (w *Workspace) DuplicateWorkspaceItems(srcPaths []string) ([]string, error) {
	roots := pruneDescendantPaths(srcPaths)
	if len(roots) == 0 {
		return nil, nil
	}

	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	if err := w.flushDirtySessionsLocked(); err != nil {
		w.setNotice(err.Error())
		return nil, err
	}

	var batch files.FileOrderBatch
	var created []string
	var firstErr error
	for _, srcPath := range roots {
		newPath, err := batch.DuplicateItem(srcPath)
		if err != nil {
			files.LogErrorf("duplicate failed: src=%s err=%v", srcPath, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		created = append(created, newPath)
		if sup := w.Plugins(); sup != nil {
			if info, statErr := os.Lstat(newPath); statErr == nil && !info.IsDir() && files.IsMarkdown(newPath) {
				sup.NotifyNoteSaved(newPath)
			}
		}
	}
	if len(created) > 0 {
		w.persistFileOrder(&batch)
		if len(created) > 1 {
			w.sidebarUI.SetSelectedPaths(created)
		} else {
			info, statErr := os.Lstat(created[0])
			w.sidebarUI.SelectSingle(created[0], statErr == nil && info.IsDir())
			w.sidebarUI.RevealCursor = true
		}
		w.RescanNotebook()
		w.RequestRedraw()
	}
	if firstErr != nil {
		w.setNotice(firstErr.Error())
	}
	return created, firstErr
}

// OpenNotesInNewTabs validates all targets first, then installs the ordered
// tabs while activating only the last readable one. Other tabs use the same
// lazy loader as inactive tabs restored at startup.
func (w *Workspace) OpenNotesInNewTabs(paths []string) {
	tabs := make([]batchTab, 0, len(paths))
	byID := make(map[string]string, len(paths))
	for i, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		clean, info := w.canonicalOpenTabPathWithInfo(filepath.Clean(p))
		if info == nil {
			info, _ = os.Stat(clean)
		}
		if info == nil || !info.Mode().IsRegular() {
			continue
		}

		// A new background tab must still be readable. Use a non-blocking
		// descriptor to detect permission failures and last-moment swaps
		// without loading the document. Bound tabs keep their own checks.
		if i+1 < len(paths) {
			w.mu.RLock()
			binding := w.tabBindings[clean]
			loaded := w.sessions[clean] != nil || w.surfaces[clean] != nil
			w.mu.RUnlock()
			if !loaded && binding.ConfineRoot == "" && !binding.EnforceIdentity {
				f, opened, err := files.OpenRegularNonBlockNoFollow(clean)
				if err != nil {
					continue
				}
				_ = f.Close()
				if !os.SameFile(opened, info) {
					continue
				}
				info = opened
			}
		}

		// Newly staged tabs aren't visible to canonicalOpenTabPathWithInfo
		// yet. Collapse aliases within this batch too, including hard links.
		id := files.FileIdentityToken(info, nil)
		if id != "" {
			if alias := byID[id]; alias != "" {
				clean = alias
			} else {
				byID[id] = clean
			}
		} else {
			for _, tab := range tabs {
				if os.SameFile(tab.info, info) {
					clean = tab.path
					break
				}
			}
		}
		tabs = append(tabs, batchTab{path: clean, info: info})
	}
	for i := len(tabs) - 1; i >= 0; i-- {
		opts := tabOpenOptions{newTab: true, recordNav: true, background: tabs[:i]}
		if w.openResolvedTab(tabs[i].path, tabs[i].info, opts) == nil {
			return
		}
	}
}

func (w *Workspace) syncRenamedNotebooksAfterFSChange(oldPath, newPath string) {
	oldClean := filepath.Clean(oldPath)
	newClean := filepath.Clean(newPath)
	if oldClean == "" || newClean == "" || oldClean == newClean {
		return
	}

	// Collect affected notebooks from both state and published registry snapshot
	// before mutating either.
	type pathPair struct {
		oldNb string
		newNb string
	}
	seenOld := make(map[string]bool)
	var pairs []pathPair
	collect := func(p string) {
		if p == "" {
			return
		}
		c := filepath.Clean(p)
		if seenOld[c] {
			return
		}
		if nextP, ok := rebasePath(c, oldClean, newClean); ok && nextP != c {
			seenOld[c] = true
			pairs = append(pairs, pathPair{oldNb: c, newNb: nextP})
		}
	}
	for _, nb := range w.Notebooks() {
		collect(nb)
	}
	collect(w.ActiveNotebook())
	for _, rec := range files.SnapshotNotebooksIn(w.dataDir) {
		collect(rec.Path)
	}
	if len(pairs) == 0 {
		return
	}

	// 1. Update persisted and in-memory state.Notebooks/Folder before registry & event.
	var stateMoved bool
	next, stateErr := w.updateStateSync(func(st *model.AppState) {
		if st.Folder != "" {
			if nf, ok := rebasePath(st.Folder, oldClean, newClean); ok && nf != st.Folder {
				st.Folder = nf
				stateMoved = true
			}
		}
		for i, root := range st.Notebooks {
			if nr, ok := rebasePath(root, oldClean, newClean); ok && nr != root {
				st.Notebooks[i] = nr
				stateMoved = true
			}
		}
		if len(st.NotebookIdentities) > 0 {
			rebasedIDs := make(map[string]string, len(st.NotebookIdentities))
			for k, v := range st.NotebookIdentities {
				if nk, ok := rebasePath(k, oldClean, newClean); ok {
					rebasedIDs[nk] = v
					if nk != k {
						stateMoved = true
					}
				} else {
					rebasedIDs[k] = v
				}
			}
			st.NotebookIdentities = rebasedIDs
		}
	})
	if stateErr == nil && stateMoved {
		w.mu.Lock()
		w.state.Folder = next.Folder
		w.state.Notebooks = next.Notebooks
		w.state.NotebookIdentities = next.NotebookIdentities
		w.mu.Unlock()
	}

	// 2. Update registry records before emitting notebook.renamed.
	type renamedItem struct {
		id      string
		oldPath string
		newPath string
	}
	var events []renamedItem
	for _, pair := range pairs {
		if files.NotebookIDForPathIn(w.dataDir, pair.oldNb) == "" {
			continue
		}
		if rec, ok, err := files.RenameNotebookIn(w.dataDir, pair.oldNb, pair.newNb); err == nil && ok && rec.ID != "" {
			events = append(events, renamedItem{id: rec.ID, oldPath: pair.oldNb, newPath: pair.newNb})
		}
	}

	// 3. Notify plugins only after state.Notebooks and registry both reflect new paths.
	if sup := w.Plugins(); sup != nil {
		for _, ev := range events {
			sup.RenameNotebookRoot(ev.oldPath, ev.newPath)
			sup.EmitNotebookRenamedEvent(ev.id, ev.oldPath, ev.newPath)
		}
	}
}

// TrashWorkspaceItem moves path to Trash, closes any affected tabs and offers
// a short undo (toast button or Cmd+Z in the file tree).
func (w *Workspace) TrashWorkspaceItem(path string) error {
	return w.TrashWorkspaceItems([]string{path})
}

// TrashWorkspaceItems moves one or more items to Trash in a single batch,
// pruning nested descendants and grouping all trashed items under one undo action.
func (w *Workspace) TrashWorkspaceItems(paths []string) error {
	roots := pruneDescendantPaths(paths)
	if len(roots) == 0 {
		return nil
	}
	w.mu.RLock()
	activeBefore := ""
	if w.state.ActiveTab != "" {
		activeBefore = filepath.Clean(w.state.ActiveTab)
	}
	w.mu.RUnlock()

	w.bgSaveMu.Lock()
	pending, err := w.flushFileBatchLocked(roots)
	if err != nil {
		w.bgSaveMu.Unlock()
		w.setNotice(err.Error())
		return err
	}
	var undoItems []trashUndoItem
	var firstErr error
	trashedAny := false
	for _, clean := range roots {
		item := pending[clean]
		var landed string
		trashErr := item.check(w)
		if trashErr == nil {
			landed, trashErr = files.TrashItemUndoable(clean, item.info)
		}
		if trashErr != nil {
			item.notifySaved(w)
			files.LogErrorf("trash failed: path=%s err=%v", clean, trashErr)
			if firstErr == nil {
				firstErr = trashErr
			}
			continue
		}
		isDir := item.info.IsDir()
		isMarkdown := !isDir && files.IsMarkdown(clean)
		trashedAny = true
		files.LogInfof("note trashed by user: path=%s", clean)
		wasActive := activeBefore != "" && (activeBefore == clean || (isDir && isStrictDescendant(activeBefore, clean)))
		if landed != "" {
			undoItems = append(undoItems, trashUndoItem{
				original:  clean,
				landed:    landed,
				wasActive: wasActive,
			})
		}
		w.removeClosedOrDeletedPath(clean)
		if sup := w.Plugins(); sup != nil {
			if isDir {
				sup.NotifyFolderDeleted(clean)
			} else if isMarkdown {
				sup.NotifyNoteDeleted(clean)
			}
		}
	}
	if trashedAny {
		w.RescanNotebook()
		w.RequestRedraw()
	}
	w.bgSaveMu.Unlock()

	if len(undoItems) > 0 {
		w.offerTrashUndoBatch(undoItems)
	}
	if firstErr != nil {
		w.setNotice(firstErr.Error())
	}
	return firstErr
}

// trashUndoWindow is how long Cmd+Z can still bring back the last trashed item(s).
const trashUndoWindow = 8 * time.Second

type trashUndoItem struct {
	original  string
	landed    string
	wasActive bool
}

type trashUndo struct {
	items []trashUndoItem
	msg   string
	at    time.Time
}

func (w *Workspace) offerTrashUndoBatch(items []trashUndoItem) {
	if len(items) == 0 {
		return
	}
	var msg string
	if len(items) == 1 {
		msg = theme.Tr("已移到废纸篓：", "Moved to Trash: ") + filepath.Base(items[0].original)
	} else {
		msg = fmt.Sprintf(theme.Tr("已移到废纸篓：%d 项", "Moved to Trash: %d items"), len(items))
	}
	w.mu.Lock()
	prev := w.trashUndoLast
	w.trashUndoLast = &trashUndo{items: items, msg: msg, at: time.Now()}
	w.mu.Unlock()
	if prev != nil && w.pluginUI != nil {
		w.pluginUI.dismissHostToast(prev.msg)
	}
	label := theme.Tr("撤回", "Undo") + "  " + bui.FormatShortcutDisplay("cmd-z")
	w.notifyBanner(plugins.ToastRequest{
		Message:  msg,
		Tone:     "info",
		Action:   &plugins.ToastAction{ID: "undo_trash", Label: label},
		OnAction: func() { w.undoLastTrash(false) },
		Duration: trashUndoWindow,
	})
}

// UndoLastTrashShortcut restores the last trashed item(s) when Cmd+Z comes
// within trashUndoWindow; it reports whether there was anything to undo.
func (w *Workspace) UndoLastTrashShortcut() bool {
	return w.undoLastTrash(true)
}

func (w *Workspace) undoLastTrash(checkWindow bool) bool {
	w.mu.Lock()
	u := w.trashUndoLast
	if u == nil || len(u.items) == 0 || (checkWindow && time.Since(u.at) > trashUndoWindow) {
		w.mu.Unlock()
		return false
	}
	w.trashUndoLast = nil
	w.mu.Unlock()
	if w.pluginUI != nil {
		w.pluginUI.dismissHostToast(u.msg)
	}

	var restored []string
	var reopenActive string
	var firstErr error
	for i := len(u.items) - 1; i >= 0; i-- {
		it := u.items[i]
		if err := files.RestoreTrashedItem(it.landed, it.original); err != nil {
			files.LogErrorf("undo trash failed: path=%s err=%v", it.original, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		files.LogInfof("note restored from trash by user: path=%s", it.original)
		restored = append(restored, it.original)
		if it.wasActive && reopenActive == "" {
			reopenActive = it.original
		}
	}
	if len(restored) > 0 {
		w.RescanNotebook()
		if len(restored) > 1 {
			w.sidebarUI.SetSelectedPaths(restored)
		}
		if reopenActive != "" {
			if info, err := os.Stat(reopenActive); err == nil && !info.IsDir() {
				_ = w.openNoteInternal(reopenActive, false, true, 0)
			}
		}
		w.RequestRedraw()
	}
	if firstErr != nil {
		w.setNotice(theme.Tr("撤回失败：", "Undo failed: ") + firstErr.Error())
	}
	return true
}

func (w *Workspace) trashWorkspaceItem(path string, moveToTrash func() error) error {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	if err := w.flushDirtySessionsExceptLocked(path); err != nil {
		files.LogErrorf("trash failed: path=%s err=%v", path, err)
		w.setNotice(err.Error())
		return err
	}
	info, statErr := os.Lstat(path)
	isDir := statErr == nil && info.IsDir()
	isMarkdown := statErr == nil && !info.IsDir() && files.IsMarkdown(path)
	if err := moveToTrash(); err != nil {
		files.LogErrorf("trash failed: path=%s err=%v", path, err)
		w.setNotice(err.Error())
		return err
	}
	files.LogInfof("note trashed by user: path=%s", path)
	w.removeClosedOrDeletedPath(path)
	if sup := w.Plugins(); sup != nil {
		if isDir {
			sup.NotifyFolderDeleted(path)
		} else if isMarkdown {
			sup.NotifyNoteDeleted(path)
		}
	}
	w.RescanNotebook()
	w.RequestRedraw()
	return nil
}

func (w *Workspace) rebaseRenamedPaths(from, to string) {
	w.rebaseWorkspacePaths(from, to, true)
}

func (w *Workspace) rebaseWorkspacePaths(from, to string, persist bool) {
	cleanFrom := filepath.Clean(from)
	cleanTo := filepath.Clean(to)
	w.cancelLoaderUnder(cleanFrom)
	w.cancelLoaderUnder(cleanTo)
	// Annotations of every note under a moved folder follow it, open or not.
	if err := files.MoveNoteAnnotations("", cleanFrom, cleanTo); err != nil {
		files.LogWarnf("move annotations %s -> %s: %v", cleanFrom, cleanTo, err)
	}
	files.MoveDirViewState(cleanFrom, cleanTo)
	MoveVideoProgress(cleanFrom, cleanTo)
	rebase := func(p string) (string, bool) { return rebasePath(p, cleanFrom, cleanTo) }

	w.mu.Lock()
	w.state.OpenTabs = rebasePathList(w.state.OpenTabs, cleanFrom, cleanTo)
	if next, ok := rebase(w.state.ActiveTab); ok {
		w.state.ActiveTab = next
	}
	w.nav.Rebase(cleanFrom, cleanTo)
	w.recentNotes.Rebase(cleanFrom, cleanTo)
	w.closed.Rebase(cleanFrom, cleanTo)
	w.sidebarUI.ExpandedDirs = rebasePathMap(w.sidebarUI.ExpandedDirs, cleanFrom, cleanTo)
	w.sidebarUI.FocusDir, _ = rebase(w.sidebarUI.FocusDir)
	w.sidebarUI.RevealRoot, _ = rebase(w.sidebarUI.RevealRoot)
	w.sidebarUI.RevealNotePath, _ = rebase(w.sidebarUI.RevealNotePath)
	w.sidebarUI.RebasePaths(cleanFrom, cleanTo)
	if w.historyView != nil {
		w.historyView.NotePath, _ = rebase(w.historyView.NotePath)
	}
	if w.historyToast != nil {
		if next, ok := rebase(w.historyToast.NotePath); ok {
			w.historyToast.NotePath = next
		}
	}
	if w.tabMenu.TabMenuOpen {
		if next, ok := rebase(w.tabMenu.TabMenuPath); ok {
			w.tabMenu.TabMenuPath = next
		}
	}
	w.draftTabs = rebasePathMap(w.draftTabs, cleanFrom, cleanTo)
	w.draftCreateFailedRev = rebasePathMap(w.draftCreateFailedRev, cleanFrom, cleanTo)
	w.lastSnapAt = rebasePathMap(w.lastSnapAt, cleanFrom, cleanTo)
	w.lastDiskMarkdown = rebasePathMap(w.lastDiskMarkdown, cleanFrom, cleanTo)
	w.diskWriteSeq = rebasePathMap(w.diskWriteSeq, cleanFrom, cleanTo)
	if !persist {
		w.lastNotifiedNote, _ = rebase(w.lastNotifiedNote)
	}
	if w.noteSource.st != nil && w.noteSource.tab != "" {
		if next, ok := rebase(w.noteSource.tab); ok {
			w.noteSource.tab = next
			w.noteSource.st.Label = filepath.Base(next)
		}
	}

	type renamedSessEntry struct {
		path string
		sess *editor.Session
	}
	var renamedSessions []renamedSessEntry
	nextSessions := make(map[string]*editor.Session, len(w.sessions))
	for k, sess := range w.sessions {
		if next, ok := rebase(k); ok {
			nextSessions[next] = sess
			renamedSessions = append(renamedSessions, renamedSessEntry{path: next, sess: sess})
		} else {
			nextSessions[k] = sess
		}
	}
	w.sessions = nextSessions

	var rebasedSurfacePaths []string
	nextSurfaces := make(map[string]*TabSurface, len(w.surfaces))
	for k, surf := range w.surfaces {
		if next, ok := rebase(k); ok {
			rebasedSurfacePaths = append(rebasedSurfacePaths, k)
			surf.Path = next
			nextSurfaces[next] = surf
		} else {
			nextSurfaces[k] = surf
		}
	}
	w.surfaces = nextSurfaces

	nextBindings := make(map[string]model.VerifiedFileTarget, len(w.tabBindings))
	for k, b := range w.tabBindings {
		if next, ok := rebase(k); ok {
			b.AbsPath = next
			if b.ConfineRoot != "" {
				b.ConfineRoot, _ = rebase(b.ConfineRoot)
				if rel, err := filepath.Rel(b.ConfineRoot, next); err == nil && filepath.IsLocal(rel) {
					b.ConfineRel = rel
				} else {
					b.ConfineRoot = ""
					b.ConfineRel = ""
					b.ConfineRootInfo = nil
					b.RootIdentity = ""
				}
			}
			nextBindings[filepath.Clean(next)] = b
		} else {
			nextBindings[k] = b
		}
	}
	w.tabBindings = nextBindings

	tabs := append([]string(nil), w.state.OpenTabs...)
	active := w.state.ActiveTab
	folder := w.state.Folder
	w.mu.Unlock()

	if w.collab != nil {
		w.collab.rebase(cleanFrom, cleanTo)
	}
	if w.htmlPreviewCtrl != nil {
		for _, oldPath := range rebasedSurfacePaths {
			w.htmlPreviewCtrl.ClosePath(oldPath)
		}
	}
	if w.pluginViewerCtrl != nil {
		for _, oldPath := range rebasedSurfacePaths {
			w.pluginViewerCtrl.ClosePath(oldPath)
		}
	}

	for _, rs := range renamedSessions {
		if rs.sess != nil {
			rs.sess.SetNotePath(rs.path)
			noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(rs.path, folder)
			rs.sess.SetPathScopeAnchor(noteDir, noteDirInfo, projRoot, projRootInfo, belongs)
		}
	}

	if persist {
		w.persistTabs(tabs, active)
	} else {
		return
	}

	if sup := w.Plugins(); sup != nil {
		if nbRoot := w.ActiveNotebook(); nbRoot != "" {
			oldRel := sidebarRelPath(nbRoot, cleanFrom)
			newRel := sidebarRelPath(nbRoot, cleanTo)
			if oldRel != "" && newRel != "" {
				sup.RenameFileIconPath(nbRoot, oldRel, newRel)
			}
		}
	}
}

func (w *Workspace) expandAncestorsLocked(clean string) {
	if w.state.Folder == "" || !strings.HasPrefix(clean, w.state.Folder+string(filepath.Separator)) {
		return
	}
	dir := filepath.Dir(clean)
	for dir != "" && dir != w.state.Folder && strings.HasPrefix(dir, w.state.Folder) {
		w.sidebarUI.ExpandedDirs[dir] = true
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
}

func (w *Workspace) removeClosedOrDeletedPath(target string) {
	cleanTarget := filepath.Clean(target)
	w.cancelLoaderUnder(cleanTarget)
	if sup := w.Plugins(); sup != nil {
		if nbRoot := w.ActiveNotebook(); nbRoot != "" {
			if rel := sidebarRelPath(nbRoot, cleanTarget); rel != "" {
				sup.DeleteFileIconPath(nbRoot, rel)
			}
		}
	}
	prefix := cleanTarget + string(filepath.Separator)
	matches := func(p string) bool {
		if p == "" {
			return false
		}
		cp := filepath.Clean(p)
		return cp == cleanTarget || strings.HasPrefix(cp, prefix)
	}

	var toClose []*editor.Session
	var closedSurfaces []string
	var candidates []string
	var wasActiveDeleted bool
	activeIdx := -1

	w.mu.Lock()
	for k, s := range w.sessions {
		if matches(k) {
			if s != nil {
				toClose = append(toClose, s)
			}
			delete(w.sessions, k)
			delete(w.draftCreateFailedRev, k)
			delete(w.draftTabs, k)
			delete(w.lastSnapAt, k)
			delete(w.lastDiskMarkdown, filepath.Clean(k))
			delete(w.lastDiskCleanRev, filepath.Clean(k))
		}
	}
	var closedSurfaceObjs []*TabSurface
	for k, sf := range w.surfaces {
		if matches(k) {
			closedSurfaces = append(closedSurfaces, k)
			if sf != nil {
				closedSurfaceObjs = append(closedSurfaceObjs, sf)
			}
			delete(w.surfaces, k)
		}
	}
	for k := range w.tabBindings {
		if matches(k) {
			delete(w.tabBindings, k)
		}
	}
	if w.noteSource.st != nil && matches(w.noteSource.tab) {
		w.noteSource = noteSourceView{}
	}
	w.closed.RemoveUnder(cleanTarget)
	w.nav.RemoveUnder(cleanTarget)
	w.recentNotes.RemoveUnder(cleanTarget)

	prevActive := w.state.ActiveTab
	wasActiveDeleted = prevActive != "" && matches(prevActive)
	surviving := make([]string, 0, len(w.state.OpenTabs))
	for i, t := range w.state.OpenTabs {
		if t == prevActive {
			activeIdx = i
		}
		if !matches(t) {
			surviving = append(surviving, t)
		}
	}
	w.state.OpenTabs = surviving
	if wasActiveDeleted {
		seenCand := make(map[string]bool)
		addCand := func(p string) {
			if p == "" {
				return
			}
			cp := filepath.Clean(p)
			if matches(cp) || seenCand[cp] {
				return
			}
			seenCand[cp] = true
			candidates = append(candidates, cp)
		}
		// 1. Previously selected files (MRU).
		for _, p := range w.recentNotes.CandidatesDesc() {
			addCand(p)
		}
		// 2. Remaining open tabs when MRU has no surviving target.
		if len(surviving) > 0 {
			pick := activeIdx
			if pick < 0 {
				pick = 0
			}
			if pick >= len(surviving) {
				pick = len(surviving) - 1
			}
			addCand(surviving[pick])
			for i := pick - 1; i >= 0; i-- {
				addCand(surviving[i])
			}
			for i := pick + 1; i < len(surviving); i++ {
				addCand(surviving[i])
			}
		}
		// 3. Tree neighbors before rescan: same-folder up then down, then visible tree up then down.
		for _, p := range neighborFilesForDeletedPath(w.entries, w.sidebarUI.ExpandedDirs, cleanTarget, prevActive) {
			addCand(p)
		}
		w.state.ActiveTab = ""
	}
	if w.historyToast != nil && matches(w.historyToast.NotePath) {
		w.historyToast = nil
	}
	if w.historyView != nil && w.historyView.Open && matches(w.historyView.NotePath) {
		w.historyView.Close()
	}
	if w.tabMenu.TabMenuOpen && matches(w.tabMenu.TabMenuPath) {
		w.tabMenu.Close()
	}
	if w.sidebarUI.FocusDir != "" && matches(w.sidebarUI.FocusDir) {
		w.sidebarUI.FocusDir = ""
	}
	for k := range w.sidebarUI.ExpandedDirs {
		if matches(k) {
			delete(w.sidebarUI.ExpandedDirs, k)
		}
	}
	if w.sidebarUI.RevealRoot != "" && matches(w.sidebarUI.RevealRoot) {
		w.sidebarUI.RevealRoot = ""
	}
	if w.sidebarUI.RevealNotePath != "" && matches(w.sidebarUI.RevealNotePath) {
		w.sidebarUI.RevealNotePath = ""
	}
	if w.sidebarUI.RenamingPath != "" && matches(w.sidebarUI.RenamingPath) {
		w.sidebarUI.CancelRename()
	}
	if (w.sidebarUI.ContextOpen && matches(w.sidebarUI.ContextPath)) ||
		(w.sidebarUI.IconPickerOpen && matches(w.sidebarUI.IconPickerPath)) {
		w.sidebarUI.ClosePopups()
	}
	if w.sidebarUI.drop.Row != "" && (matches(w.sidebarUI.drop.Row) || matches(w.sidebarUI.drop.Sibling)) {
		w.sidebarUI.ClearDrag()
	}
	w.sidebarUI.RemovePaths(matches)
	tabs := append([]string(nil), w.state.OpenTabs...)
	active := w.state.ActiveTab
	w.mu.Unlock()

	for _, s := range toClose {
		s.Close()
	}
	for _, sf := range closedSurfaceObjs {
		sf.releasePDF()
	}
	files.DeleteNoteViewState(cleanTarget)
	DeleteVideoProgress(cleanTarget)
	if w.htmlPreviewCtrl != nil {
		for _, p := range closedSurfaces {
			w.htmlPreviewCtrl.ClosePath(p)
		}
	}
	if w.pluginViewerCtrl != nil {
		for _, p := range closedSurfaces {
			w.pluginViewerCtrl.ClosePath(p)
		}
	}

	if wasActiveDeleted {
		var chosen string
		var stalePaths []string
		for _, cand := range candidates {
			info, err := os.Stat(cand)
			if err != nil || !info.Mode().IsRegular() {
				if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
					stalePaths = append(stalePaths, cand)
				}
				continue
			}
			if err := w.ensureTabLoaded(cand); err != nil {
				continue
			}
			chosen = cand
			break
		}

		w.mu.Lock()
		for _, sp := range stalePaths {
			w.recentNotes.Remove(sp)
			w.nav.RemovePath(sp)
		}
		if chosen != "" && w.state.ActiveTab == "" {
			if !slices.Contains(w.state.OpenTabs, chosen) {
				slot := activeIdx
				if slot < 0 {
					slot = 0
				}
				if slot > len(w.state.OpenTabs) {
					slot = len(w.state.OpenTabs)
				}
				w.state.OpenTabs = slices.Insert(w.state.OpenTabs, slot, chosen)
			}
			w.state.ActiveTab = chosen
			w.sidebarUI.FocusDir = ""
			w.expandAncestorsLocked(chosen)
			w.sidebarUI.RevealNotePath = chosen
			w.recentNotes.Touch(chosen)
			if w.nav.Current() != chosen {
				w.nav.Push(chosen)
			}
		}
		tabs = append([]string(nil), w.state.OpenTabs...)
		active = w.state.ActiveTab
		w.mu.Unlock()

		if chosen != "" {
			if sess := w.SessionFor(chosen); sess != nil {
				sess.ClearFocus()
			}
		}
	} else if active != "" {
		_ = w.ensureTabLoaded(active)
	}
	w.persistTabs(tabs, active)
}

// ReorderTab moves srcPath before (after==false) or after (after==true) targetPath and persists state.json.
func (w *Workspace) ReorderTab(srcPath, targetPath string, after bool) bool {
	cleanSrc := filepath.Clean(srcPath)
	cleanDst := filepath.Clean(targetPath)
	w.mu.Lock()
	nextTabs, moved := w.tabOps.ReorderTab(w.state.OpenTabs, cleanSrc, cleanDst, after)
	if !moved {
		w.mu.Unlock()
		return false
	}
	w.state.OpenTabs = nextTabs
	tabs := append([]string(nil), nextTabs...)
	active := w.state.ActiveTab
	w.mu.Unlock()

	w.persistTabs(tabs, active)
	w.RequestRedraw()
	return true
}

// CloseTab flushes dirty changes on path, pushes it to ClosedTabs, and closes the tab.
func (w *Workspace) CloseTab(path string) {
	clean := filepath.Clean(path)
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	if isDraftTabPath(clean) {
		if w.noteSourceActive(clean) {
			w.syncNoteSourceBuffer()
		}
		created, err := w.materializeDraftTab(clean, false)
		if err != nil {
			w.setNotice(err.Error())
			return
		}
		if created != "" {
			clean = created
		}
	} else {
		clean = w.settleInlineTitleDraft(clean)
	}
	if err := w.flushSingleSession(clean); err != nil {
		w.setNotice(err.Error())
		return
	}

	w.mu.Lock()
	delete(w.lastSnapAt, clean)
	closedIdx := -1
	for i, t := range w.state.OpenTabs {
		if t == clean {
			closedIdx = i
			break
		}
	}
	isVirtual := w.draftTabs[clean]
	delete(w.draftCreateFailedRev, clean)
	delete(w.draftTabs, clean)
	prevActive := w.state.ActiveTab
	nextTabs, nextActive, closed := w.tabOps.CloseTab(w.state.OpenTabs, prevActive, clean)
	if !closed {
		w.mu.Unlock()
		return
	}
	w.state.OpenTabs = nextTabs
	w.state.ActiveTab = nextActive
	w.recentNotes.Remove(clean)
	if nextActive != "" && nextActive != prevActive {
		w.recentNotes.Touch(nextActive)
	}
	closedSess := w.sessions[clean]
	closedBind := w.tabBindings[clean]
	closedSurf := w.surfaces[clean]
	delete(w.sessions, clean)
	delete(w.surfaces, clean)
	delete(w.tabBindings, clean)
	delete(w.lastDiskMarkdown, clean)
	if w.noteSource.st != nil && filepath.Clean(w.noteSource.tab) == clean {
		w.noteSource = noteSourceView{}
	}
	if w.historyToast != nil && filepath.Clean(w.historyToast.NotePath) == clean {
		w.historyToast = nil
	}
	if w.historyView != nil && w.historyView.Open && filepath.Clean(w.historyView.NotePath) == clean {
		w.historyView.Close()
	}
	if !isVirtual {
		w.closed.PushAt(clean, closedIdx)
	}
	tabs := append([]string(nil), nextTabs...)
	w.mu.Unlock()

	if closedSess != nil {
		w.releaseWebBlocks(closedSess)
		if !isVirtual {
			w.parkOrCacheCleanSession(clean, closedSess, closedBind)
		} else {
			w.closeSessionSafely(closedSess)
		}
	}
	if closedSurf != nil {
		closedSurf.releasePDF()
	}
	if w.htmlPreviewCtrl != nil {
		w.htmlPreviewCtrl.ClosePath(clean)
	}
	if w.pluginViewerCtrl != nil {
		w.pluginViewerCtrl.ClosePath(clean)
	}

	if nextActive != "" {
		_ = w.ensureTabLoaded(nextActive)
		if nextActive != prevActive {
			if sess := w.SessionFor(nextActive); sess != nil {
				sess.ClearFocus()
			}
		}
	}
	w.persistTabs(tabs, nextActive)
	w.RequestRedraw()
}

// CloseActiveTab closes the active tab, or the main window if no tab is open.
func (w *Workspace) CloseActiveTab() {
	if w.modals != nil && (w.modals.IsSettingsOpen() || w.modals.HasActiveModal()) {
		return
	}
	if w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() {
		return
	}
	active := w.ActiveNotePath()
	if active != "" {
		w.CloseTab(active)
		return
	}
	if w.OnCloseMainWindow != nil {
		w.OnCloseMainWindow()
	} else if win := w.Window(); win != nil {
		win.Close()
	}
}

// ReopenClosedTab pops the most recently closed tab (`Cmd+Shift+T`) and restores it at its prior index.
func (w *Workspace) ReopenClosedTab() bool {
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	for {
		entry, ok := w.closed.PopEntry()
		if !ok {
			break
		}
		if entry.Path == "" {
			continue
		}
		w.mu.RLock()
		alreadyOpen := slices.Contains(w.state.OpenTabs, entry.Path)
		w.mu.RUnlock()
		if alreadyOpen {
			continue
		}
		if info, err := os.Stat(entry.Path); err == nil && info.Mode().IsRegular() {
			opts := tabOpenOptions{newTab: true, recordNav: true}
			if entry.Index >= 0 {
				opts.insertIndex = &entry.Index
			}
			if err := w.openNoteTarget(entry.Path, opts); err != nil {
				continue
			}
			return true
		}
	}
	return false
}

// CloseOtherTabs closes every open tab except keepPath.
func (w *Workspace) CloseOtherTabs(keepPath string) {
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	clean := filepath.Clean(keepPath)
	if active := w.ActiveNotePath(); active != "" {
		settled := w.settleInlineTitleDraft(active)
		if filepath.Clean(active) == clean && settled != "" {
			clean = settled
		}
	}
	if err := w.flushDirtySessions(); err != nil {
		w.setNotice(err.Error())
		return
	}
	w.mu.Lock()
	prevActive := w.state.ActiveTab
	origTabs := append([]string(nil), w.state.OpenTabs...)
	nextTabs, nextActive, closedPaths := w.tabOps.CloseOthers(w.state.OpenTabs, clean)
	if len(closedPaths) == 0 {
		w.mu.Unlock()
		return
	}
	w.closed.RecordOthers(origTabs, clean, func(p string) bool { return w.draftTabs[p] })
	var closedSessions []*editor.Session
	var closedSurfaces []*TabSurface
	for _, p := range closedPaths {
		w.recentNotes.Remove(p)
		if s := w.sessions[p]; s != nil {
			closedSessions = append(closedSessions, s)
		}
		if sf := w.surfaces[p]; sf != nil {
			closedSurfaces = append(closedSurfaces, sf)
		}
		delete(w.draftCreateFailedRev, p)
		delete(w.draftTabs, p)
		delete(w.sessions, p)
		delete(w.surfaces, p)
		delete(w.tabBindings, filepath.Clean(p))
		delete(w.lastSnapAt, p)
		delete(w.lastDiskMarkdown, filepath.Clean(p))
	}
	if w.noteSource.st != nil && filepath.Clean(w.noteSource.tab) != clean {
		w.noteSource = noteSourceView{}
	}
	if w.historyToast != nil && filepath.Clean(w.historyToast.NotePath) != clean {
		w.historyToast = nil
	}
	if w.historyView != nil && w.historyView.Open && filepath.Clean(w.historyView.NotePath) != clean {
		w.historyView.Close()
	}
	w.state.OpenTabs = nextTabs
	w.state.ActiveTab = nextActive
	if nextActive != "" {
		w.recentNotes.Touch(nextActive)
	}
	tabs := append([]string(nil), nextTabs...)
	w.mu.Unlock()

	for _, s := range closedSessions {
		s.Close()
	}
	for _, sf := range closedSurfaces {
		sf.releasePDF()
	}
	if w.htmlPreviewCtrl != nil {
		for _, p := range closedPaths {
			w.htmlPreviewCtrl.ClosePath(p)
		}
	}
	if w.pluginViewerCtrl != nil {
		for _, p := range closedPaths {
			w.pluginViewerCtrl.ClosePath(p)
		}
	}

	if nextActive != "" {
		_ = w.ensureTabLoaded(nextActive)
		if nextActive != prevActive {
			if sess := w.SessionFor(nextActive); sess != nil {
				sess.ClearFocus()
			}
		}
	}
	w.persistTabs(tabs, nextActive)
	w.RequestRedraw()
}

// CloseTabsToRight closes every open tab strictly to the right of pivotPath.
func (w *Workspace) CloseTabsToRight(pivotPath string) {
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	clean := filepath.Clean(pivotPath)
	if active := w.ActiveNotePath(); active != "" {
		settled := w.settleInlineTitleDraft(active)
		if filepath.Clean(active) == clean && settled != "" {
			clean = settled
		}
	}
	if err := w.flushDirtySessions(); err != nil {
		w.setNotice(err.Error())
		return
	}
	w.mu.Lock()
	prevActive := w.state.ActiveTab
	pivotIdx := -1
	for i, t := range w.state.OpenTabs {
		if t == clean {
			pivotIdx = i
			break
		}
	}
	nextTabs, nextActive, closedPaths := w.tabOps.CloseToRight(w.state.OpenTabs, prevActive, clean)
	if len(closedPaths) == 0 {
		w.mu.Unlock()
		return
	}
	if pivotIdx >= 0 {
		w.closed.RecordFrom(pivotIdx+1, closedPaths, func(p string) bool { return w.draftTabs[p] })
	}
	closedSet := make(map[string]bool, len(closedPaths))
	var closedSessions []*editor.Session
	var closedSurfaces []*TabSurface
	for _, p := range closedPaths {
		closedSet[p] = true
		w.recentNotes.Remove(p)
		if s := w.sessions[p]; s != nil {
			closedSessions = append(closedSessions, s)
		}
		if sf := w.surfaces[p]; sf != nil {
			closedSurfaces = append(closedSurfaces, sf)
		}
		delete(w.draftCreateFailedRev, p)
		delete(w.draftTabs, p)
		delete(w.sessions, p)
		delete(w.surfaces, p)
		delete(w.tabBindings, filepath.Clean(p))
		delete(w.lastSnapAt, p)
		delete(w.lastDiskMarkdown, filepath.Clean(p))
	}
	if w.noteSource.st != nil && closedSet[filepath.Clean(w.noteSource.tab)] {
		w.noteSource = noteSourceView{}
	}
	if w.historyToast != nil && closedSet[filepath.Clean(w.historyToast.NotePath)] {
		w.historyToast = nil
	}
	if w.historyView != nil && w.historyView.Open && closedSet[filepath.Clean(w.historyView.NotePath)] {
		w.historyView.Close()
	}
	w.state.OpenTabs = nextTabs
	w.state.ActiveTab = nextActive
	if nextActive != "" {
		w.recentNotes.Touch(nextActive)
	}
	tabs := append([]string(nil), nextTabs...)
	w.mu.Unlock()

	for _, s := range closedSessions {
		s.Close()
	}
	for _, sf := range closedSurfaces {
		sf.releasePDF()
	}
	if w.htmlPreviewCtrl != nil {
		for _, p := range closedPaths {
			w.htmlPreviewCtrl.ClosePath(p)
		}
	}
	if w.pluginViewerCtrl != nil {
		for _, p := range closedPaths {
			w.pluginViewerCtrl.ClosePath(p)
		}
	}

	if nextActive != "" {
		_ = w.ensureTabLoaded(nextActive)
		if nextActive != prevActive {
			if sess := w.SessionFor(nextActive); sess != nil {
				sess.ClearFocus()
			}
		}
	}
	w.persistTabs(tabs, nextActive)
	w.RequestRedraw()
}

// CloseAllTabs closes all open tabs.
func (w *Workspace) CloseAllTabs() {
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	if active := w.ActiveNotePath(); active != "" {
		w.settleInlineTitleDraft(active)
	}
	if err := w.flushDirtySessions(); err != nil {
		w.setNotice(err.Error())
		return
	}
	w.mu.Lock()
	var closedSessions []*editor.Session
	var closedSurfaces []*TabSurface
	for _, s := range w.sessions {
		if s != nil {
			closedSessions = append(closedSessions, s)
		}
	}
	for _, sf := range w.surfaces {
		if sf != nil {
			closedSurfaces = append(closedSurfaces, sf)
		}
	}
	w.closed.RecordFrom(0, w.state.OpenTabs, func(p string) bool { return w.draftTabs[p] })
	w.draftTabs = make(map[string]bool)
	w.draftCreateFailedRev = nil
	w.sessions = make(map[string]*editor.Session)
	w.surfaces = make(map[string]*TabSurface)
	w.tabBindings = make(map[string]model.VerifiedFileTarget)
	w.lastSnapAt = make(map[string]time.Time)
	w.lastDiskMarkdown = make(map[string]diskMarkdownSnapshot)
	w.noteSource = noteSourceView{}
	w.historyToast = nil
	if w.historyView != nil && w.historyView.Open {
		w.historyView.Close()
	}
	w.state.OpenTabs = nil
	w.state.ActiveTab = ""
	w.recentNotes.Clear()
	w.mu.Unlock()
	for _, s := range closedSessions {
		s.Close()
	}
	for _, sf := range closedSurfaces {
		sf.releasePDF()
	}
	if w.htmlPreviewCtrl != nil {
		w.htmlPreviewCtrl.DestroyAll()
	}
	if w.pluginViewerCtrl != nil {
		w.pluginViewerCtrl.DestroyAll()
	}
	w.persistTabs(nil, "")
	w.RequestRedraw()
}

// StepTab cycles forward (+1) or backward (-1) across open tabs (`Ctrl+Tab` / `Ctrl+Shift+Tab`).
func (w *Workspace) StepTab(delta int) {
	if w.modals != nil && w.modals.IsSettingsOpen() {
		return
	}
	w.mu.RLock()
	next := w.tabOps.Cycle(w.state.OpenTabs, w.state.ActiveTab, delta)
	w.mu.RUnlock()
	if next != "" {
		_ = w.openNoteInternal(next, false, true, 0)
	}
}

// SelectTabOneBased selects tab 1..9 (`Cmd+9` selects the last tab).
func (w *Workspace) SelectTabOneBased(num int) {
	w.mu.RLock()
	next := w.tabOps.SelectOneBased(w.state.OpenTabs, num)
	w.mu.RUnlock()
	if next != "" {
		_ = w.openNoteInternal(next, false, true, 0)
	}
}

// activeWebPreviewPath 返回当前标签正在显示的网页预览路径；不是网页预览时返回空。
func (w *Workspace) activeWebPreviewPath() string {
	if w == nil || w.htmlPreviewCtrl == nil {
		return ""
	}
	surf := w.ActiveSurface()
	if surf == nil || surf.IsPluginViewer() || !surf.UsesWebViewPreview() {
		return ""
	}
	return surf.Path
}

// HandleNavigationShortcut also covers mouse drivers that emit Cmd+[ / Cmd+]
// instead of native side buttons. Explicit title bar clicks still navigate notes.
func (w *Workspace) HandleNavigationShortcut(forward bool) {
	// Native menu accelerators can arrive while the last rendered editor
	// is hidden. Never apply a shortcut to a map behind another surface.
	if w.modals.IsSettingsOpen() || w.modals.HasActiveModal() || w.palette.IsOpen() || w.hasActivePluginModal() ||
		w.HasCollabModalOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() {
		return
	}
	if w.ActiveSurface() == nil && !w.noteSourceActive(w.ActiveNotePath()) {
		if sess := w.ActiveSession(); sess != nil && sess.HandleMindMapNavigation(forward) {
			w.RequestRedraw()
			return
		}
	}
	if forward {
		w.NavigateForward()
	} else {
		w.NavigateBack()
	}
}

// NavigateBack navigates backward: first inside the active web preview, then in note history (`Cmd+[`).
func (w *Workspace) NavigateBack() {
	if w.modals != nil && w.modals.IsSettingsOpen() {
		return
	}
	if p := w.activeWebPreviewPath(); p != "" && w.htmlPreviewCtrl.GoBack(p) {
		w.RequestRedraw()
		return
	}
	for {
		target := w.nav.Back()
		if target == "" {
			w.RequestRedraw()
			return
		}
		if err := w.openNoteInternal(target, false, false, 0); err == nil {
			w.persistNotebookNavAndClosed()
			return
		}
	}
}

// NavigateForward navigates forward in note history (`Cmd+]`).
func (w *Workspace) NavigateForward() {
	if w.modals != nil && w.modals.IsSettingsOpen() {
		return
	}
	if p := w.activeWebPreviewPath(); p != "" && w.htmlPreviewCtrl.GoForward(p) {
		w.RequestRedraw()
		return
	}
	for {
		target := w.nav.Forward()
		if target == "" {
			w.RequestRedraw()
			return
		}
		if err := w.openNoteInternal(target, false, false, 0); err == nil {
			w.persistNotebookNavAndClosed()
			return
		}
	}
}

// ToggleSidebar collapses or expands (or opens/closes drawer on narrow viewports) the left sidebar (`Alt+B`).
func (w *Workspace) ToggleSidebar(viewportWidth float32) {
	if w.IsPageHistoryOpen() || w.exportCtrl.IsOpen() {
		return
	}
	wasEdgeLeft := w.edgeFloat.LeftOpen()
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	if wasEdgeLeft {
		w.sidebarUI.CancelRename()
		if w.modals.IsSettingsOpen() {
			w.triggerSidebarExpandCue()
		} else {
			w.RequestRedraw()
		}
		return
	}

	w.mu.Lock()
	viewportWidth = w.effectiveViewportWidthLocked(viewportWidth)
	layout := ResolveShellLayout(w.shellInputLocked(viewportWidth))
	w.sidebarUI.CancelRename()
	hidden := &w.state.SidebarCollapsed
	inSettings := w.modals.IsSettingsOpen()
	if inSettings {
		hidden = &w.settingsNavHidden
	}
	triggerCue := false
	if layout.SidebarDrawer {
		w.sidebarPinned = false
		triggerCue = true
	} else if layout.SidebarDocked {
		*hidden = true
		w.sidebarPinned = false
		w.clearSidebarExpandCueLocked()
	} else {
		*hidden = false
		w.sidebarPinned = true
		w.clearSidebarExpandCueLocked()
	}
	collapsed := w.state.SidebarCollapsed
	w.mu.Unlock()

	if !inSettings {
		w.updateStateAsync(func(st *model.AppState) {
			st.SidebarCollapsed = collapsed
		})
	}
	if triggerCue {
		w.triggerSidebarExpandCue()
	} else {
		w.RequestRedraw()
	}
}

func (w *Workspace) setOutlineViewMode(mode model.OutlineViewMode) {
	switch mode {
	case model.OutlineViewAuto, model.OutlineViewCard, model.OutlineViewList:
	default:
		mode = model.OutlineViewAuto
	}
	w.mu.Lock()
	w.state.OutlineView = mode
	sessions := make([]*editor.Session, 0, len(w.sessions))
	for _, sess := range w.sessions {
		if sess != nil {
			sessions = append(sessions, sess)
		}
	}
	w.mu.Unlock()

	w.updateStateAsync(func(st *model.AppState) {
		st.OutlineView = mode
	})
	for _, sess := range sessions {
		sess.SetOutlineViewMode(mode)
	}
	w.RequestRedraw()
}

func (w *Workspace) setLastFormatColors(colors model.LastFormatColors) {
	cp := colors
	w.mu.Lock()
	w.state.LastFormatColors = &cp
	sessions := make([]*editor.Session, 0, len(w.sessions))
	for _, sess := range w.sessions {
		if sess != nil {
			sessions = append(sessions, sess)
		}
	}
	quick := w.quick
	w.mu.Unlock()

	w.updateStateAsync(func(st *model.AppState) {
		c := cp
		st.LastFormatColors = &c
	})
	for _, sess := range sessions {
		sess.SetLastFormatColors(&cp)
	}
	if quick != nil {
		quick.SetLastFormatColors(&cp)
	}
}

func (w *Workspace) setRenderMarkdownCodeBlocks(enabled bool) {
	editor.SetDefaultRenderMarkdownCodeBlocks(enabled)
	w.mu.Lock()
	w.state.RenderMarkdownCodeBlocks = enabled
	sessions := make([]*editor.Session, 0, len(w.sessions))
	for _, sess := range w.sessions {
		if sess != nil {
			sessions = append(sessions, sess)
		}
	}
	quick := w.quick
	w.mu.Unlock()

	w.updateStateAsync(func(st *model.AppState) {
		st.RenderMarkdownCodeBlocks = enabled
	})
	for _, sess := range sessions {
		sess.SetRenderMarkdownCodeBlocks(enabled)
	}
	if quick != nil {
		quick.SetRenderMarkdownCodeBlocks(enabled)
	}
	w.RequestRedraw()
}

func (w *Workspace) onAIEnabledChanged(enabled bool) {
	w.mu.RLock()
	for _, sess := range w.sessions {
		sess.SetAIEnabled(enabled)
	}
	w.mu.RUnlock()
	w.quick.SetAIEnabled(enabled)
	if !enabled {
		w.edgeFloat.DismissRightWithCooldown(w)
	}
	if w.OnAppMenuOrHotkeysChanged != nil {
		cb := w.OnAppMenuOrHotkeysChanged
		if mygo.App.IsReady() {
			mygo.RunOnMain(func() { cb(w.State()) })
		} else {
			cb(w.State())
		}
	}
	w.RequestRedraw()
}

// ToggleAIPanel opens or closes the AI Assistant panel (`Cmd+J`), unless blocked by Settings.
func (w *Workspace) ToggleAIPanel() bool {
	if !w.ai.Enabled() || w.modals.IsSettingsOpen() {
		return false
	}
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	w.ai.ToggleOpen()
	if w.ai.IsOpen() {
		if sess := w.ActiveSession(); sess != nil && sess.HasMindMapFullscreen() {
			// Keep AI in side-panel mode so it floats as a glass panel over the fullscreen MindMap.
			w.ai.SetFullscreen(false)
		}
		if w.pluginUI != nil {
			w.pluginUI.closePanelLocal("", "")
		}
	}
	w.RequestRedraw()
	return true
}

// SetZoomPct sets and persists the main window zoom percentage within [70%, 130%] (10% steps).
func (w *Workspace) SetZoomPct(pct int) {
	pct = snapMainZoomPct(pct)
	z := float32(pct) / 100.0

	w.mu.Lock()
	w.zoomPct = pct
	w.state.EditorZoom = &z
	w.mu.Unlock()

	theme.SetZoom(z)
	w.updateStateAsync(func(st *model.AppState) {
		zz := z
		st.EditorZoom = &zz
	})
	w.RequestRedraw()
}

// StepZoomPct adjusts the main window zoom by deltaPct (e.g. +10 or -10) within [70%, 130%].
func (w *Workspace) StepZoomPct(deltaPct int) int {
	cur := snapMainZoomPct(w.ZoomPct())
	next := max(MainZoomMinPct, min(cur+deltaPct, MainZoomMaxPct))
	w.SetZoomPct(next)
	return next
}

// ResetZoomPct resets the main window zoom back to 100% and persists it.
func (w *Workspace) ResetZoomPct() int {
	w.SetZoomPct(MainZoomDefaultPct)
	return MainZoomDefaultPct
}

// ZoomPct returns the current zoom percentage (default 100).
func (w *Workspace) ZoomPct() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.zoomPct <= 0 {
		return 100
	}
	return w.zoomPct
}

// SetAppZoomPct sets and persists the zoom of the whole main window interface.
func (w *Workspace) SetAppZoomPct(pct int) {
	pct = snapMainZoomPct(pct)
	z := float32(pct) / 100.0

	w.mu.Lock()
	changed := w.appZoomPct != pct
	w.appZoomPct = pct
	w.state.AppZoom = &z
	w.mu.Unlock()
	if !changed {
		return
	}

	w.updateStateAsync(func(st *model.AppState) {
		zz := z
		st.AppZoom = &zz
	})
	w.RequestRedraw()
}

// StepAppZoom steps the whole-interface zoom up (+1) or down (-1) by one step, or resets it (0).
func (w *Workspace) StepAppZoom(delta int) {
	if delta > 0 {
		w.SetAppZoomPct(w.AppZoomPct() + MainZoomStepPct)
	} else if delta < 0 {
		w.SetAppZoomPct(w.AppZoomPct() - MainZoomStepPct)
	} else {
		w.SetAppZoomPct(100)
	}
}

// AppZoomPct returns the zoom percentage of the whole interface (default 100).
func (w *Workspace) AppZoomPct() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return snapMainZoomPct(w.appZoomPct)
}

// zoomTargetsEditor reports whether zoom shortcuts scale the editor text rather
// than the whole interface. A visible source view always claims them, even right
// after opening or while its find bar has focus; the block editor needs the caret.
func (w *Workspace) zoomTargetsEditor(c *ui.Context) bool {
	if w.modals.IsSettingsOpen() || w.activePluginStage() != nil {
		return false
	}
	if w.ai != nil && w.ai.Enabled() && w.ai.IsOpen() && w.ai.IsFullscreen() {
		return false
	}
	if surf := w.ActiveSurface(); surf != nil {
		return surf.ShowsSource()
	}
	if w.noteSourceActive(w.ActiveNotePath()) {
		return true
	}
	sess := w.ActiveSession()
	return sess != nil && sess.HasFocus(c)
}

func (w *Workspace) snapshotPersistedTabBindingsLocked(tabs []string) map[string]model.PersistedTabBinding {
	var out map[string]model.PersistedTabBinding
	for _, t := range tabs {
		clean := filepath.Clean(t)
		b, ok := w.tabBindings[clean]
		if !ok || (b.ConfineRoot == "" && !b.EnforceIdentity) {
			continue
		}
		if out == nil {
			out = make(map[string]model.PersistedTabBinding)
		}
		out[clean] = model.PersistedTabBinding{
			ConfineRoot:  b.ConfineRoot,
			ConfineRel:   b.ConfineRel,
			RootIdentity: b.RootIdentity,
			FileIdentity: b.FileIdentity,
		}
	}
	return out
}

func (w *Workspace) updateStateSync(mut func(*model.AppState)) (model.AppState, error) {
	w.FlushPendingState()
	return w.updatePersistedState(mut)
}

func (w *Workspace) updatePersistedState(mut func(*model.AppState)) (model.AppState, error) {
	w.mu.RLock()
	temporary := w.temporaryNotebook
	persisted := w.temporaryPersisted
	w.mu.RUnlock()
	return files.UpdateState(func(st *model.AppState) {
		mut(st)
		if !temporary {
			return
		}
		st.Folder = persisted.folder
		st.OpenTabs = append([]string(nil), persisted.openTabs...)
		st.ActiveTab = persisted.activeTab
		st.TabBindings = clonePersistedTabBindings(persisted.tabBindings)
	})
}

func (w *Workspace) updateStateAsync(mut func(*model.AppState)) {
	if mut == nil {
		return
	}
	w.mu.RLock()
	syncMode := w.win == nil || bui.IsProbeEnabled()
	w.mu.RUnlock()
	w.enqueueStateUpdate(mut, syncMode)
}

func (w *Workspace) enqueueStateUpdate(mut func(*model.AppState), forceSync bool) {
	if mut == nil {
		return
	}
	w.stateSaveMu.Lock()
	w.stateSavePending = append(w.stateSavePending, mut)
	if !forceSync && !w.stateSaveRunning {
		w.stateSaveRunning = true
		done := make(chan struct{})
		w.stateSaveDone = done
		go w.drainStateSaveQueue(done)
	}
	w.stateSaveMu.Unlock()
	if forceSync {
		w.drainStateSaveQueueSync()
	}
}

func (w *Workspace) drainStateSaveQueue(done chan struct{}) {
	defer close(done)
	for {
		w.stateSaveMu.Lock()
		if len(w.stateSavePending) == 0 {
			w.stateSaveRunning = false
			w.stateSaveMu.Unlock()
			return
		}
		batch := w.stateSavePending
		w.stateSavePending = nil
		w.stateSaveMu.Unlock()

		if _, err := w.updatePersistedState(func(st *model.AppState) {
			for _, fn := range batch {
				fn(st)
			}
		}); err != nil {
			files.LogWarnf("async UpdateState failed: %v", err)
		}
	}
}

func (w *Workspace) drainStateSaveQueueSync() {
	for {
		w.stateSaveMu.Lock()
		if !w.stateSaveRunning {
			if len(w.stateSavePending) == 0 {
				w.stateSaveMu.Unlock()
				return
			}
			batch := w.stateSavePending
			w.stateSavePending = nil
			w.stateSaveMu.Unlock()
			if _, err := w.updatePersistedState(func(st *model.AppState) {
				for _, fn := range batch {
					fn(st)
				}
			}); err != nil {
				files.LogWarnf("flush UpdateState failed: %v", err)
			}
			continue
		}
		done := w.stateSaveDone
		w.stateSaveMu.Unlock()
		if done != nil {
			<-done
		}
	}
}

// FlushPendingState flushes debounced panel widths and waits for any queued
// background state.json updates to finish writing.
func (w *Workspace) FlushPendingState() {
	w.flushPendingPanelWidths()
	w.drainStateSaveQueueSync()
}

func (w *Workspace) persistTabs(tabs []string, active string) {
	persistedTabs, persistedActive := persistableTabs(tabs, active)
	w.mu.RLock()
	folder := w.state.Folder
	bindings := w.snapshotPersistedTabBindingsLocked(persistedTabs)
	history := w.snapshotNotebookHistoryLocked()
	w.mu.RUnlock()
	files.UpdateNotebookUIState(folder, func(nb *files.NotebookUIState) {
		nb.OpenTabs = persistedTabs
		nb.ActiveTab = persistedActive
		history(nb)
	})
	w.updateStateAsync(func(st *model.AppState) {
		st.OpenTabs = persistedTabs
		st.ActiveTab = persistedActive
		st.TabBindings = bindings
	})
	w.persistRecentNotes()
	w.emitNoteOpenedIfChanged(active)
}

func (w *Workspace) emitNoteOpenedIfChanged(active string) {
	if isDraftTabPath(active) {
		return
	}
	if active != "" && w.loader != nil && w.loader.isLoading(filepath.Clean(active)) {
		return
	}
	w.mu.Lock()
	if active == w.lastNotifiedNote {
		w.mu.Unlock()
		return
	}
	w.lastNotifiedNote = active
	w.mu.Unlock()
	if active == "" {
		return
	}
	if sup := w.Plugins(); sup != nil {
		if rel := sup.ActiveNoteRel(); rel != "" {
			sup.EmitWorkspaceEvent("note.opened", map[string]any{"path": rel})
		}
	}
}

func (w *Workspace) notify(msg, tone string) {
	w.notifyBanner(plugins.ToastRequest{
		Message: msg,
		Tone:    tone,
	})
}

func (w *Workspace) notifyBanner(req plugins.ToastRequest) {
	if w.pluginUI != nil {
		w.pluginUI.Toast(req)
	}
}

// ShowToast displays a host notification banner in the top-right toast stack.
func (w *Workspace) ShowToast(req plugins.ToastRequest) {
	w.notifyBanner(req)
}

func (w *Workspace) notifyPathCopied() {
	w.notify(theme.Tr("已复制路径", "Copied path"), "success")
}

func (w *Workspace) setNotice(msg string) {
	w.notify(msg, "error")
}

const (
	workspaceAutoSaveDebounce = 300 * time.Millisecond
	sidebarWidthSaveDebounce  = 200 * time.Millisecond
	fileWatchCoalesceWindow   = 120 * time.Millisecond
)

type pendingSessionSave struct {
	path      string
	sess      *editor.Session
	rev       uint64
	md        string
	sessMD    string
	hasSessMD bool
}

func (w *Workspace) markSelfWriteWindow(d time.Duration) {
	w.mu.Lock()
	until := time.Now().Add(d)
	if until.After(w.selfWriteUntil) {
		w.selfWriteUntil = until
	}
	w.mu.Unlock()
}

func (w *Workspace) dirtySessionsSignatureLocked() (sig uint64, dirty bool) {
	for p, sess := range w.sessions {
		if sess == nil || w.draftTabs[p] {
			continue
		}
		srcDirty := w.noteSourceDirtyLocked(p)
		if !sess.Dirty() && !srcDirty {
			continue
		}
		dirty = true
		var h uint64 = 14695981039346656037
		for i := 0; i < len(p); i++ {
			h ^= uint64(p[i])
			h *= 1099511628211
		}
		h ^= sess.DocRev() + 0x9e3779b97f4a7c15
		h *= 1099511628211
		if srcDirty {
			h ^= uint64(len(w.noteSource.text)) + 0xbf58476d1ce4e5b9
			h *= 1099511628211
		}
		sig += h
	}
	return sig, dirty
}

func (w *Workspace) flushOrScheduleDirtySessions() {
	if err := w.materializeReadyDraftTabs(false); err != nil {
		w.setNotice(err.Error())
	}
	w.mu.Lock()
	sig, dirty := w.dirtySessionsSignatureLocked()
	if !dirty {
		w.mu.Unlock()
		return
	}
	if w.win == nil || bui.IsProbeEnabled() {
		w.mu.Unlock()
		w.FlushDirtySessions()
		return
	}
	if w.autoSaveTimer != nil {
		if sig != w.autoSaveDirtySig {
			w.autoSaveDirtySig = sig
			w.autoSaveTimer.Reset(workspaceAutoSaveDebounce)
		}
		w.mu.Unlock()
		return
	}
	w.autoSaveDirtySig = sig
	w.autoSaveTimer = time.AfterFunc(workspaceAutoSaveDebounce, func() {
		mygo.RunOnMain(func() {
			w.syncNoteSourceBuffer()
			w.mu.Lock()
			w.autoSaveTimer = nil
			w.autoSaveDirtySig = 0
			w.saveGeneration++
			generation := w.saveGeneration
			var batch []pendingSessionSave
			for p, sess := range w.sessions {
				if sess != nil && (sess.Dirty() || w.noteSourceDirtyLocked(p)) && !w.draftTabs[p] {
					if w.pluginInsertInFlight[p] > 0 || w.pluginInsertInFlight[filepath.Clean(p)] > 0 {
						if w.autoSaveDeferred == nil {
							w.autoSaveDeferred = make(map[string]bool)
						}
						w.autoSaveDeferred[p] = true
						continue
					}
					sessMD := sess.Markdown()
					md := sessMD
					if w.noteSourceActiveLocked(p) {
						md = w.noteSource.text
					}
					batch = append(batch, pendingSessionSave{
						path:      p,
						sess:      sess,
						rev:       sess.DocRev(),
						md:        md,
						sessMD:    sessMD,
						hasSessMD: true,
					})
				}
			}
			w.mu.Unlock()
			w.flushPendingSidebarWidth()
			if len(batch) == 0 {
				return
			}
			go w.runAsyncSessionSaves(generation, batch)
		})
	})
	w.mu.Unlock()
}

func (w *Workspace) bumpDiskWriteSeqLocked(path string) uint64 {
	clean := filepath.Clean(path)
	if w.diskWriteSeq == nil {
		w.diskWriteSeq = make(map[string]uint64)
	}
	w.diskWriteSeq[clean]++
	return w.diskWriteSeq[clean]
}

func (w *Workspace) bumpDiskWriteSeq(path string) uint64 {
	w.mu.Lock()
	seq := w.bumpDiskWriteSeqLocked(path)
	w.mu.Unlock()
	return seq
}

func (w *Workspace) currentDiskWriteSeq(path string) uint64 {
	clean := filepath.Clean(path)
	w.mu.RLock()
	seq := w.diskWriteSeq[clean]
	w.mu.RUnlock()
	return seq
}

func (w *Workspace) runAsyncSessionSaves(generation uint64, batch []pendingSessionSave) {
	_, _ = w.runSessionSaves(generation, batch, false)
}

func (w *Workspace) runSessionSaves(generation uint64, batch []pendingSessionSave, force bool) (map[string]error, map[string]bool) {
	w.bgSaveMu.Lock()
	w.mu.RLock()
	current := w.saveGeneration
	w.mu.RUnlock()
	if !force && generation != current {
		w.bgSaveMu.Unlock()
		return nil, nil
	}

	type completedSave struct {
		item pendingSessionSave
		seq  uint64
	}
	var done []completedSave
	var saveError error
	perPathErr := make(map[string]error)
	completed := make(map[string]bool)
	for _, item := range batch {
		w.mu.RLock()
		live := w.sessions[item.path] == item.sess
		w.mu.RUnlock()
		if !live {
			if force {
				perPathErr[item.path] = errors.New("note session closed before save completed")
			}
			continue
		}
		if item.sess.DocRev() != item.rev {
			if force {
				perPathErr[item.path] = errors.New("save superseded before disk flush completed")
			}
			continue
		}
		writeRecovery := !force
		if err := w.saveSessionMarkdownOpts(item.path, item.sess, item.md, item.rev, writeRecovery); err != nil {
			if errors.Is(err, errSaveSuperseded) {
				if force {
					perPathErr[item.path] = err
				}
				continue
			}
			perPathErr[item.path] = err
			if saveError == nil {
				saveError = err
			}
			continue
		}
		seq := w.currentDiskWriteSeq(item.path)
		completed[item.path] = true
		if writeRecovery {
			files.ClearRecovery(item.path)
		}
		now := time.Now()
		w.mu.RLock()
		lastSnap := w.lastSnapAt[item.path]
		w.mu.RUnlock()
		if now.Sub(lastSnap) >= 5*time.Second {
			_, _ = files.RecordHistorySnapshot(item.path, item.md, model.HistoryAutoSave)
			w.mu.Lock()
			w.lastSnapAt[item.path] = now
			w.mu.Unlock()
		}
		done = append(done, completedSave{item: item, seq: seq})
	}
	if force && len(perPathErr) > 0 {
		// Invalidate any pending async autosave captured before the caller rolls back
		// so a stale snapshot can never sneak in and write rolled-back text to disk.
		w.mu.Lock()
		if w.autoSaveTimer != nil {
			w.autoSaveTimer.Stop()
			w.autoSaveTimer = nil
		}
		w.saveGeneration++
		w.mu.Unlock()
	}
	w.bgSaveMu.Unlock()
	if len(done) == 0 && saveError == nil {
		return perPathErr, completed
	}
	applyOnMain := func() {
		if saveError != nil {
			w.setNotice(saveError.Error())
		}
		anyMarked := false
		needReschedule := false
		for _, d := range done {
			cleanPath := filepath.Clean(d.item.path)
			w.mu.RLock()
			live := w.sessions[d.item.path] == d.item.sess
			latestSeq := w.diskWriteSeq[cleanPath]
			w.mu.RUnlock()
			if !live || latestSeq != d.seq {
				continue
			}
			savedSessMD := d.item.md
			if d.item.hasSessMD {
				savedSessMD = d.item.sessMD
			}
			if d.item.sess.MarkSavedIfUnchanged(d.item.rev, savedSessMD) {
				w.markNoteSourceSaved(d.item.path, d.item.md)
				anyMarked = true
			} else {
				// Session moved to a newer docRev while d.item.md was being written to disk
				// (e.g. user pressed Undo back to BASE mid-write). Sync savedMarkdown with
				// what is actually on disk so Dirty() never falsely reports clean, and
				// trigger autosave to converge disk back to the current session text.
				d.item.sess.SyncDiskSavedMarkdown(savedSessMD)
				w.markNoteSourceSaved(d.item.path, d.item.md)
				if d.item.sess.Dirty() || w.noteSourceDirty(d.item.path) {
					needReschedule = true
				}
				anyMarked = true
			}
			w.notifyPluginNoteSaved(d.item.path)
		}
		if anyMarked {
			w.RequestRedraw()
		}
		if needReschedule {
			w.flushOrScheduleDirtySessions()
		}
	}
	if mygo.App.IsReady() {
		mygo.RunOnMain(applyOnMain)
	} else {
		applyOnMain()
	}
	return perPathErr, completed
}

func (w *Workspace) scheduleSaveSidebarWidth(clamped float32) {
	w.mu.Lock()
	if w.win == nil || bui.IsProbeEnabled() {
		w.hasPendingSidebarW = false
		v := clamped
		w.state.SidebarWidth = &v
		w.mu.Unlock()
		w.enqueueStateUpdate(func(st *model.AppState) {
			vv := clamped
			st.SidebarWidth = &vv
		}, true)
		return
	}
	w.pendingSidebarWidth = clamped
	w.hasPendingSidebarW = true
	if w.sidebarWidthTimer != nil {
		w.sidebarWidthTimer.Reset(sidebarWidthSaveDebounce)
		w.mu.Unlock()
		return
	}
	w.sidebarWidthTimer = time.AfterFunc(sidebarWidthSaveDebounce, func() {
		w.flushPendingSidebarWidth()
	})
	w.mu.Unlock()
}

func (w *Workspace) flushPendingSidebarWidth() {
	w.mu.Lock()
	if w.sidebarWidthTimer != nil {
		w.sidebarWidthTimer.Stop()
		w.sidebarWidthTimer = nil
	}
	if !w.hasPendingSidebarW {
		w.mu.Unlock()
		return
	}
	clamped := w.pendingSidebarWidth
	w.hasPendingSidebarW = false
	w.state.SidebarWidth = &clamped
	w.mu.Unlock()
	w.enqueueStateUpdate(func(st *model.AppState) {
		v := clamped
		st.SidebarWidth = &v
	}, false)
}

// FlushDirtySessions creates files for non-empty drafts and saves modified editors.
func (w *Workspace) FlushDirtySessions() error {
	w.flushPendingSidebarWidth()
	err := w.flushDirtySessionsOpts(true)
	if err != nil {
		w.setNotice(err.Error())
	}
	return err
}

// FlushDirtySessionsForQuit writes modified sessions before app exit without dispatching
// new async plugin note.saved events right before plugin runtimes are shut down.
func (w *Workspace) FlushDirtySessionsForQuit() error {
	// Quitting from the keyboard does not generate a click outside the card.
	w.mu.RLock()
	active := w.sessions[w.state.ActiveTab]
	w.mu.RUnlock()
	if active != nil {
		active.FlushAnnotationDrafts()
	}
	w.flushPendingSidebarWidth()
	err := w.flushDirtySessionsOpts(false)
	if err != nil {
		w.setNotice(err.Error())
	}
	return err
}

func (w *Workspace) flushDirtySessions() error {
	return w.flushDirtySessionsOpts(true)
}

func (w *Workspace) flushDirtySessionsOpts(notifyPlugins bool) error {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	if !notifyPlugins {
		return w.flushSessionsLocked(nil, nil)
	}
	return w.flushDirtySessionsLocked()
}

func (w *Workspace) flushDirtySessionsLocked() error {
	return w.flushSessionsLocked(w.notifyPluginNoteSaved, nil)
}

func (w *Workspace) flushDirtySessionsExceptLocked(skipPath string) error {
	if skipPath == "" {
		return w.flushDirtySessionsLocked()
	}
	root := filepath.Clean(skipPath)
	var deferred fileBatchItem
	err := w.flushSessionsLocked(func(path string) {
		if filepath.Clean(path) == root || isStrictDescendant(path, root) {
			deferred.saved = append(deferred.saved, path)
			return
		}
		w.notifyPluginNoteSaved(path)
	}, nil)
	if err != nil {
		deferred.notifySaved(w)
	}
	return err
}

type fileBatchTab struct {
	path    string
	session *editor.Session
	rev     uint64
	surface *TabSurface
}

type fileBatchItem struct {
	info    os.FileInfo
	statErr error
	tabs    []fileBatchTab
	saved   []string
}

type fileBatch map[string]*fileBatchItem

// The selected roots have already been pruned, so each tab has at most
// one owner. Index them during the normal save pass, never per file.
func (b fileBatch) owner(path string) *fileBatchItem {
	if b != nil {
		for p := filepath.Clean(path); ; {
			if item := b[p]; item != nil {
				return item
			}
			parent := filepath.Dir(p)
			if parent == p {
				break
			}
			p = parent
		}
	}
	return nil
}

func (item *fileBatchItem) notifySaved(w *Workspace) {
	for _, path := range item.saved {
		w.notifyPluginNoteSaved(path)
	}
}

func (item *fileBatchItem) check(w *Workspace) error {
	if item.statErr != nil {
		return item.statErr
	}
	if len(item.tabs) == 0 {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, tab := range item.tabs {
		path := tab.path
		if w.pluginInsertInFlight[path] > 0 || w.pluginInsertInFlight[filepath.Clean(path)] > 0 {
			return errPluginInsertInFlight
		}
		sourceChanged := w.noteSourceActiveLocked(path) && (w.noteSource.dirty ||
			(w.noteSource.st.Buffer != nil && w.noteSource.st.Buffer.Version() != w.noteSource.codeVersion))
		if sourceChanged ||
			(tab.session != nil && (w.sessions[path] != tab.session || tab.session.Dirty() || tab.session.DocRev() != tab.rev)) ||
			(tab.surface != nil && (w.surfaces[path] != tab.surface || tab.surface.IsDirty())) {
			return fmt.Errorf(theme.Tr("编辑内容已变化，已跳过 %s", "Skipped %s because the editor changed"), filepath.Base(path))
		}
	}
	return nil
}

// Save once before any path disappears. Successful moves and deletes have
// their own events. If a path stays in place, deliver its pending saves.
func (w *Workspace) flushFileBatchLocked(roots []string) (fileBatch, error) {
	pending := make(fileBatch, len(roots))
	for _, root := range roots {
		pending[root] = &fileBatchItem{}
	}
	err := w.flushSessionsLocked(func(path string) {
		if item := pending.owner(path); item != nil {
			item.saved = append(item.saved, path)
			return
		}
		w.notifyPluginNoteSaved(path)
	}, pending)
	if err != nil {
		for _, root := range roots {
			pending[root].notifySaved(w)
		}
		return nil, err
	}
	// A save can legitimately replace an inode. Establish the expected
	// identities after saving and before the first move or trash operation.
	for _, root := range roots {
		item := pending[root]
		item.info, item.statErr = os.Lstat(root)
	}
	return pending, nil
}

func (w *Workspace) flushSessionsLocked(onSaved func(string), pending fileBatch) error {
	w.syncNoteSourceBuffer()
	firstErr := w.materializeReadyDraftTabs(true)
	w.mu.Lock()
	w.saveGeneration++
	if w.autoSaveTimer != nil {
		w.autoSaveTimer.Stop()
		w.autoSaveTimer = nil
	}
	type sessionCandidate struct {
		path        string
		sess        *editor.Session
		lastDiskMD  diskMarkdownSnapshot
		hasLastDisk bool
		noteSource  bool
		sourceDirty bool
	}
	candidates := make([]sessionCandidate, 0, len(w.sessions))
	paths := make([]string, 0, len(w.sessions))
	hasInFlight := false
	for p, sess := range w.sessions {
		if sess == nil || w.draftTabs[p] {
			continue
		}
		clean := filepath.Clean(p)
		if w.pluginInsertInFlight[p] > 0 || w.pluginInsertInFlight[clean] > 0 {
			hasInFlight = true
			continue
		}
		if item := pending.owner(p); item != nil {
			item.tabs = append(item.tabs, fileBatchTab{path: p, session: sess, rev: sess.DocRev()})
		}
		lastDiskMD, hasLastDisk := w.lastDiskMarkdown[clean]
		candidates = append(candidates, sessionCandidate{
			path:        p,
			sess:        sess,
			lastDiskMD:  lastDiskMD,
			hasLastDisk: hasLastDisk,
			noteSource:  w.noteSourceActiveLocked(p),
			sourceDirty: w.noteSourceDirtyLocked(p),
		})
	}
	for path, surface := range w.surfaces {
		if item := pending.owner(path); item != nil && surface != nil {
			item.tabs = append(item.tabs, fileBatchTab{path: path, surface: surface})
		}
		if surface.IsDirty() {
			paths = append(paths, path)
		}
	}
	w.mu.Unlock()
	for _, c := range candidates {
		if c.sess.Dirty() || c.sourceDirty || (c.hasLastDisk && !c.noteSource && c.sess.Markdown() != c.lastDiskMD.editorText) {
			paths = append(paths, c.path)
		}
	}
	for _, p := range paths {
		if err := w.flushSingleSessionLockedOpts(p, onSaved); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil && hasInFlight {
		firstErr = errPluginInsertInFlight
	}
	return firstErr
}

func (w *Workspace) isSessionCleanAgainstLastDiskLocked(clean string, sess *editor.Session) bool {
	lastDiskMD, hasLastDisk := w.lastDiskMarkdown[clean]
	if !hasLastDisk {
		return true
	}
	rev := sess.DocRev()
	if cached, ok := w.lastDiskCleanRev[clean]; ok && cached.matches(sess, rev, lastDiskMD.editorText) {
		return true
	}
	if sess.Markdown() == lastDiskMD.editorText {
		w.rememberDiskCleanRevLocked(clean, sess, rev, lastDiskMD.editorText)
		return true
	}
	return false
}

func (w *Workspace) isPathCleanFast(path string) bool {
	if w.noteSourceActive(path) {
		return false
	}
	clean := filepath.Clean(path)
	w.mu.RLock()
	source := w.surfaces[path]
	sess := w.sessions[path]
	isVirtual := w.draftTabs[path]
	inFlight := w.pluginInsertInFlight[path] > 0 || w.pluginInsertInFlight[clean] > 0
	lastDiskMD, hasLastDisk := w.lastDiskMarkdown[clean]
	cleanRev, hasCleanRev := w.lastDiskCleanRev[clean]
	w.mu.RUnlock()
	if inFlight {
		return false
	}
	if source != nil && source.IsDirty() {
		return false
	}
	if sess == nil {
		return true
	}
	if sess.Dirty() || (isVirtual && sess.HasInlineTitleDraft()) {
		return false
	}
	if hasLastDisk {
		rev := sess.DocRev()
		if hasCleanRev && cleanRev.matches(sess, rev, lastDiskMD.editorText) {
			return true
		}
		if sess.Markdown() != lastDiskMD.editorText {
			return false
		}
		w.mu.Lock()
		w.rememberDiskCleanRevLocked(clean, sess, rev, lastDiskMD.editorText)
		w.mu.Unlock()
	}
	return true
}

func (w *Workspace) flushSingleSession(path string) error {
	if w.isPathCleanFast(path) {
		return nil
	}
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	return w.flushSingleSessionLocked(path)
}

func (w *Workspace) flushSingleSessionLocked(path string) error {
	return w.flushSingleSessionLockedOpts(path, w.notifyPluginNoteSaved)
}

func (w *Workspace) flushSingleSessionLockedOpts(path string, onSaved func(string)) error {
	if w.noteSourceActive(path) {
		w.syncNoteSourceBuffer()
	}
	clean := filepath.Clean(path)
	w.mu.RLock()
	source := w.surfaces[path]
	sess := w.sessions[path]
	isVirtual := w.draftTabs[path]
	inFlight := w.pluginInsertInFlight[path] > 0 || w.pluginInsertInFlight[clean] > 0
	lastSnap := w.lastSnapAt[path]
	lastDiskMD, hasLastDisk := w.lastDiskMarkdown[clean]
	noteSourceActive := w.noteSourceActiveLocked(path)
	sourceText := w.noteSource.text
	sourceDirty := w.noteSourceDirtyLocked(path)
	w.mu.RUnlock()
	if inFlight {
		return errPluginInsertInFlight
	}
	if source != nil && source.IsDirty() {
		if source.IsPluginViewer() {
			return errors.New(theme.Tr("请先在插件中保存修改", "Save changes in the plugin first"))
		}
		return source.saveSource()
	}
	if sess == nil {
		return nil
	}
	if isVirtual {
		if sess.HasInlineTitleDraft() || draftHasContent(sess, noteSourceActive, sourceDirty, sourceText) {
			return errors.New(theme.Tr("草稿尚未保存，请重试", "The draft is still unsaved. Try again."))
		}
		return nil
	}
	rev := sess.DocRev()
	editorMD := sess.Markdown()
	md := editorMD
	if noteSourceActive {
		md = sourceText
		if !sess.Dirty() && !sourceDirty && (!hasLastDisk || md == lastDiskMD.diskText) {
			return nil
		}
	} else if !sess.Dirty() && (!hasLastDisk || md == lastDiskMD.editorText) {
		return nil
	}
	if !sess.Dirty() && !sourceDirty && hasLastDisk {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if err := w.saveSessionMarkdownOpts(path, sess, md, rev, true); err != nil {
		return err
	}
	w.invalidateLoaderPath(clean)
	if noteSourceActive {
		w.markNoteSourceSaved(path, md)
	}
	if !sess.MarkSavedIfUnchanged(rev, editorMD) {
		sess.SyncDiskSavedMarkdown(editorMD)
		if onSaved != nil {
			onSaved(path)
		}
		return errSaveSuperseded
	}
	files.ClearRecovery(path)
	now := time.Now()
	if now.Sub(lastSnap) >= 5*time.Second {
		_, _ = files.RecordHistorySnapshot(path, md, model.HistoryAutoSave)
		w.mu.Lock()
		w.lastSnapAt[path] = now
		w.mu.Unlock()
	}
	if onSaved != nil {
		onSaved(path)
	}
	return nil
}

var (
	errSaveSuperseded       = errors.New("save superseded before disk flush completed")
	errPluginInsertInFlight = errors.New("editor insert save in progress")
)

func (w *Workspace) flushSingleSessionNoRecovery(path string, expectedRev uint64) error {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	w.mu.RLock()
	sess := w.sessions[path]
	isVirtual := w.draftTabs[path]
	lastSnap := w.lastSnapAt[path]
	useSource := w.noteSourceActiveLocked(path) && w.noteSource.docRev == expectedRev
	sourceText := w.noteSource.text
	sourceDirty := w.noteSourceDirtyLocked(path)
	w.mu.RUnlock()
	if sess == nil || (!sess.Dirty() && !(useSource && sourceDirty)) || isVirtual {
		return nil
	}
	md := sess.Markdown()
	if useSource {
		md = sourceText
	}
	if err := w.saveSessionMarkdownOpts(path, sess, md, expectedRev, false); err != nil {
		return err
	}
	sess.MarkSaved()
	if useSource {
		w.markNoteSourceSaved(path, md)
	}
	now := time.Now()
	if now.Sub(lastSnap) >= 5*time.Second {
		_, _ = files.RecordHistorySnapshot(path, md, model.HistoryAutoSave)
		w.mu.Lock()
		w.lastSnapAt[path] = now
		w.mu.Unlock()
	}
	w.notifyPluginNoteSaved(path)
	return nil
}

func (w *Workspace) saveSessionMarkdownOpts(path string, sess *editor.Session, text string, expectedRev uint64, writeRecovery bool) error {
	if expectedRev != 0 && sess.DocRev() != expectedRev {
		return errSaveSuperseded
	}
	w.markSelfWriteWindow(800 * time.Millisecond)
	var (
		fingerprint int64
		newInfo     os.FileInfo
		newID       string
		err         error
	)
	if binding, ok := w.tabBinding(path); ok && binding.ConfineRoot != "" {
		fingerprint, newInfo, newID, err = files.WriteNoteConditionalFingerprintInRoot(
			binding.ConfineRoot, binding.ConfineRel, text, sess.DiskFingerprint(), binding.ConfineRootInfo, binding.FileInfo,
		)
	} else if ok && binding.EnforceIdentity && binding.FileInfo != nil {
		fingerprint, newInfo, newID, err = files.WriteNoteConditionalFingerprintChecked(
			path, text, sess.DiskFingerprint(), binding.FileInfo,
		)
	} else {
		fingerprint, newInfo, newID, err = files.WriteNoteConditionalFingerprint(path, text, sess.DiskFingerprint())
	}
	if err == nil {
		sess.SetDiskFingerprint(fingerprint)
		w.updateTabBindingIdentity(path, newInfo, newID)
		clean := filepath.Clean(path)
		w.mu.Lock()
		w.bumpDiskWriteSeqLocked(clean)
		if w.lastDiskMarkdown == nil {
			w.lastDiskMarkdown = make(map[string]diskMarkdownSnapshot)
		}
		w.lastDiskMarkdown[clean] = diskMarkdownSnapshot{diskText: text, editorText: text}
		w.mu.Unlock()
		w.markSelfWriteWindow(800 * time.Millisecond)
		return nil
	}
	files.LogWarnf("auto-save failed for %s: %v", path, err)
	if !writeRecovery {
		return err
	}
	if recoveryErr := files.SaveRecoveryForVersion(path, text, sess.DiskFingerprint()); recoveryErr != nil {
		files.LogErrorf("recovery draft save failed: path=%s err=%v", path, recoveryErr)
		return errors.Join(err, recoveryErr)
	}
	return err
}

func (w *Workspace) startWatching(folder string) {
	if !mygo.App.IsReady() {
		return
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if folder != w.state.Folder {
		return
	}
	s := &w.externalSync
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.cancelWatcherLocked()
	s.watchFolder = folder
	s.watchFailures = 0
	if folder == "" {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.watchCancel = cancel
	s.mu.Unlock()
	go w.watchNotebook(ctx, folder)
}

func (w *Workspace) watchNotebook(ctx context.Context, folder string) {
	watcher, err := mygo.WatchFiles(ctx, folder, mygo.FileWatchOptions{
		Recursive: true,
		HintsOnly: true,
		Ignore: func(p string, isDir bool) bool {
			if !isDir {
				return false
			}
			base := filepath.Base(p)
			if base == "node_modules" || base == ".git" || base == ".next" || base == ".nuxt" || base == ".venv" {
				return true
			}
			w.mu.RLock()
			showHidden := w.state.ShowHiddenFiles
			w.mu.RUnlock()
			return !showHidden && strings.HasPrefix(base, ".")
		},
	})
	if err != nil {
		w.watcherFailed(ctx, folder, err, 0)
		return
	}
	defer watcher.Close()
	started := time.Now()
	if ctx.Err() == nil {
		w.ReconcileExternalChanges("watcher-ready")
	}

	// Next already coalesces native hints. The shared scheduler coalesces these
	// batches with other triggers and keeps a retry pending during self-writes.
	for {
		if _, err := watcher.Next(ctx); err != nil {
			w.watcherFailed(ctx, folder, err, time.Since(started))
			return
		}
		now := time.Now()
		w.mu.RLock()
		until := w.selfWriteUntil
		w.mu.RUnlock()
		delay := fileWatchCoalesceWindow
		if now.Before(until) {
			delay = until.Sub(now) + 60*time.Millisecond
		}
		w.ScheduleExternalReconcile("watcher", delay)
	}
}

// --- Rendering & App Shortcut Routing ---

func (w *Workspace) sidebarMaxWidth() float32 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return SidebarLimit(w.shellInputLocked(w.effectiveViewportWidthLocked(0)))
}

func (w *Workspace) shellInputLocked(winW float32) ShellInput {
	inSettings := w.modals.IsSettingsOpen()
	renameVisible := w.sidebarUI.RenamingNewItem && !inSettings
	aiOpen := w.ai.IsOpen()
	sidebarVisible := !w.state.SidebarCollapsed || renameVisible
	if inSettings {
		sidebarVisible = !w.settingsNavHidden
	}
	pluginPanelOpen := !aiOpen && w.pluginUI != nil && w.pluginUI.hasOpenPanel()
	feedbackOpen := !aiOpen && !pluginPanelOpen && w.modals.IsFeedbackOpen()
	chatDesiredW := w.ai.PanelWidth()
	if pluginPanelOpen {
		chatDesiredW = w.pluginUI.panelWidth()
	}
	if feedbackOpen {
		chatDesiredW = w.feedbackPanelWidth()
	}
	return ShellInput{
		WindowWidth:     winW,
		GlassShell:      theme.GlassShellEnabled(),
		InSettings:      inSettings,
		SidebarVisible:  sidebarVisible,
		SidebarPinned:   w.sidebarPinned || renameVisible,
		SidebarDesiredW: w.sidebarWidth,
		ChatVisible:     aiOpen || pluginPanelOpen || feedbackOpen,
		ChatFullscreen:  aiOpen && w.ai.IsFullscreen(),
		ChatDesiredW:    chatDesiredW,
	}
}

func (w *Workspace) isAIPanelVisible(vpW float32) bool {
	if w.ai == nil || !w.ai.Enabled() || !w.ai.IsOpen() || w.modals.IsSettingsOpen() {
		return false
	}
	if w.ai.IsFullscreen() {
		return true
	}
	w.mu.RLock()
	in := w.shellInputLocked(w.effectiveViewportWidthLocked(vpW))
	w.mu.RUnlock()
	layout := ResolveShellLayout(in)
	return layout.ChatDocked || w.edgeFloat.RightOpen()
}

// allowSurfaceShortcuts reports whether the active non-Markdown surface or Markdown
// source view may claim focus or handle window-level fallback edit shortcuts this frame.
func (w *Workspace) allowSurfaceShortcuts(c *ui.Context) bool {
	if w == nil || c == nil {
		return false
	}
	if w.modals.IsSettingsOpen() || w.modals.HasActiveModal() || w.modals.IsRecordingShortcut() ||
		w.hasActivePluginModal() || w.HasCollabModalOpen() ||
		w.palette.IsOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() ||
		w.sidebarUI.OwnsEditorYield(c) || w.sidebarUI.HasActiveOverlay() {
		return false
	}
	if w.pluginsUI != nil && w.pluginsUI.IsStoreLightboxOpen() {
		return false
	}
	if w.modals.IsFeedbackLightboxOpen() || w.isVideoTheaterOpen() {
		return false
	}
	if w.ai != nil && w.ai.IsLightboxOpen() {
		return false
	}
	return true
}

// TriggerFind opens find (or find-and-replace) in the active document view:
// Markdown source view -> external source/SVG TabSurface -> Markdown block editor.
func (w *Workspace) TriggerFind(replace bool) bool {
	if w.modals.IsSettingsOpen() || w.modals.HasActiveModal() || w.hasActivePluginModal() || w.HasCollabModalOpen() ||
		w.palette.IsOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() || w.sidebarUI.RenamingPath != "" {
		return false
	}
	var handled bool
	if activeTab := w.ActiveNotePath(); w.noteSourceActive(activeTab) {
		handled = w.openNoteSourceFind(replace)
	} else if surf := w.ActiveSurface(); surf != nil {
		handled = surf.OpenFind(replace)
	} else if sess := w.ActiveSession(); sess != nil && !sess.IsLightboxOpen() {
		if !replace && sess.OpenMindMapFind() {
			handled = true
		} else if !sess.HasMindMapFullscreen() {
			if replace {
				sess.OpenFindReplace()
			} else {
				sess.ToggleFind()
			}
			handled = true
		}
	}
	if handled {
		w.tabMenu.Close()
		w.RequestRedraw()
	}
	return handled
}

// ToggleCommandPalette toggles the command palette modal, dismissing transient popups first.
func (w *Workspace) ToggleCommandPalette() {
	if w.palette.IsOpen() {
		w.palette.Close()
		w.RequestRedraw()
		return
	}
	if w.modals.IsSettingsOpen() || w.modals.HasActiveModal() || w.hasActivePluginModal() || w.HasCollabModalOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() {
		return
	}
	w.tabMenu.Close()
	w.sidebarUI.ClosePopups()
	w.edgeFloat.DismissAll(w)
	w.palette.Open()
	w.RequestRedraw()
}

// SaveActiveDocument flushes dirty sessions.
func (w *Workspace) SaveActiveDocument() {
	_ = w.FlushDirtySessions()
}

// ToggleFullScreen toggles native full-screen mode on the main window.
func (w *Workspace) ToggleFullScreen() {
	if win := w.Window(); win != nil {
		win.ToggleFullScreen()
	}
}

// HandleZoomShortcut routes zoom shortcuts to the active mind map, image/SVG preview,
// the text of the visible source view or focused note, or the whole interface otherwise.
func (w *Workspace) HandleZoomShortcut(delta int) {
	w.handleZoomShortcutWithContext(nil, delta)
}

func (w *Workspace) handleZoomShortcutWithContext(c *ui.Context, delta int) {
	inSettings := w.modals.IsSettingsOpen()
	activeTab := w.ActiveNotePath()
	if !inSettings && !w.noteSourceActive(activeTab) && w.ActiveSurface() == nil {
		if sess := w.ActiveSession(); sess != nil && sess.HandleMindMapZoomContext(c, delta) {
			w.RequestRedraw()
			return
		}
	}
	if surf := w.ActiveSurface(); !inSettings && surf != nil {
		if surf.HandlePreviewZoom(delta) {
			w.RequestRedraw()
			return
		}
		if surf.IsPluginViewer() && w.pluginViewerCtrl != nil && w.pluginViewerCtrl.AdjustZoom(surf.Path, delta) {
			return
		}
		if surf.UsesWebViewPreview() && w.htmlPreviewCtrl != nil && w.htmlPreviewCtrl.AdjustZoom(surf.Path, delta) {
			return
		}
	}
	// Native menu clicks carry no frame context, so use the target of the last frame.
	zoomEditor := w.zoomEditor.Load()
	if c != nil {
		zoomEditor = w.zoomTargetsEditor(c)
	}
	if inSettings || !zoomEditor {
		switch {
		case delta > 0:
			w.SetAppZoomPct(w.AppZoomPct() + MainZoomStepPct)
		case delta < 0:
			w.SetAppZoomPct(w.AppZoomPct() - MainZoomStepPct)
		default:
			w.SetAppZoomPct(MainZoomDefaultPct)
		}
		return
	}
	switch {
	case delta > 0:
		w.StepZoomPct(MainZoomStepPct)
	case delta < 0:
		w.StepZoomPct(-MainZoomStepPct)
	default:
		w.ResetZoomPct()
	}
}

func (w *Workspace) handleCommandPaletteShortcut(c *ui.Context) bool {
	mods, key, ok := bui.ParseShortcut(bui.DefaultCommandPaletteShortcut)
	if !(ok && c.Shortcut(mods, key)) && (theme.IsMacOS() || !c.Shortcut(0, ui.KeyF1)) {
		return false
	}
	if !c.ShortcutRepeated() {
		w.ToggleCommandPalette()
	}
	return true
}

func (w *Workspace) handleAppShortcuts(c *ui.Context, vpW float32) {
	w.pluginChordArmed.Store(false)
	w.pluginChordFrame = w.pluginChordPending.Swap(nil)
	if w.pluginsUI != nil && w.pluginsUI.IsStoreLightboxOpen() {
		return
	}
	if w.modals.IsFeedbackLightboxOpen() || w.isVideoTheaterOpen() {
		return
	}
	if sess := w.ActiveSession(); sess != nil && sess.IsLightboxOpen() {
		return
	}
	if sess := w.ActiveSession(); sess != nil && sess.HasMindMapFullscreen() {
		if w.modals.IsRecordingShortcut() || w.modals.HasActiveModal() || w.hasActivePluginModal() || w.HasCollabModalOpen() ||
			w.modals.IsSettingsOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() || w.ai.IsLightboxOpen() {
			return
		}
		if w.ai.Enabled() {
			if mods, key, ok := bui.ParseShortcut(modals.EffectiveShortcut(w.State(), "toggle_ai")); ok && c.Shortcut(mods, key) {
				if !c.ShortcutRepeated() {
					files.LogActionf("shortcut toggle_ai")
					w.ToggleAIPanel()
				}
				return
			}
		}
		// Leave normal app navigation disabled over the canvas. The plugin
		// router also yields to shortcuts owned by the active map.
		if !sess.MindMapBlocksPluginCommands() && !w.handleCommandPaletteShortcut(c) {
			w.handlePluginCommandShortcuts(c)
		}
		return
	}
	if w.ai != nil && w.ai.IsLightboxOpen() {
		if w.isAIPanelVisible(vpW) {
			return
		}
		w.ai.CloseTransientPopups()
	}
	if w.modals.IsRecordingShortcut() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() {
		return
	}

	st := w.State()
	editor.SetFindShortcut(modals.EffectiveShortcut(st, "find"))

	matchRaw := func(raw string) bool {
		mods, key, ok := bui.ParseShortcut(raw)
		if !ok {
			return false
		}
		return c.Shortcut(mods, key)
	}
	matchAction := func(action string) bool {
		if !matchRaw(modals.EffectiveShortcut(st, action)) {
			return false
		}
		if !c.ShortcutRepeated() {
			files.LogActionf("shortcut %s", action)
		}
		return true
	}

	if w.modals.IsQuickOpen() {
		if matchAction("quick_open") {
			w.OpenQuickOpen()
		}
		if matchAction("search") {
			w.modals.OpenSearch(false)
		}
		return
	}
	if w.modals.IsSearchOpen() {
		if matchAction("quick_open") {
			w.OpenQuickOpen()
			return
		}
		if matchRaw("cmd-w") || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyF4)) {
			w.modals.CloseSearch()
			return
		}
		if c.Shortcut(ui.Cmd, ui.Key0) {
			w.modals.ResetSearchWindow()
			return
		}
		if matchAction("global_summon") {
			if modals.MarkSearchTriggered() {
				w.modals.CloseSearch()
				w.searchWin.Toggle()
			}
			return
		}
		if matchAction("search") {
			w.modals.OpenSearch(false)
			return
		}
		if matchAction("quick_note") {
			w.modals.CloseSearch()
			w.quick.TriggerHotkey()
			return
		}
		return
	}

	if !theme.IsMacOS() && c.Shortcut(0, ui.KeyF11) {
		if !c.ShortcutRepeated() {
			w.ToggleFullScreen()
		}
		return
	}
	if !theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyQ) {
		if w.OnQuitApp != nil {
			w.OnQuitApp()
		}
		return
	}
	if matchAction("global_summon") {
		if modals.MarkSearchTriggered() {
			w.searchWin.Toggle()
		}
		return
	}
	if matchAction("quick_note") {
		w.quick.TriggerHotkey()
		return
	}
	if matchAction("search") {
		w.modals.OpenSearch(false)
		return
	}
	if matchRaw(bui.SettingsShortcut) {
		if !c.ShortcutRepeated() {
			w.ToggleSettings()
		}
		return
	}
	if w.modals.IsSettingsOpen() {
		if matchAction("toggle_sidebar") || c.Shortcut(ui.Cmd, ui.KeyBackslash) {
			w.ToggleSidebar(vpW)
			return
		}
		return
	}
	if w.modals.IsPerformanceOpen() && matchAction("performance") {
		w.modals.ClosePerformance()
		return
	}
	if w.palette.IsOpen() || w.modals.HasActiveModal() || w.hasActivePluginModal() || w.HasCollabModalOpen() {
		return
	}
	if matchAction("quick_open") {
		if !c.ShortcutRepeated() {
			w.OpenQuickOpen()
		}
		return
	}
	if w.handleCommandPaletteShortcut(c) {
		return
	}
	if matchAction("performance") {
		if w.modals.IsPerformanceOpen() {
			w.modals.ClosePerformance()
		} else {
			w.modals.OpenPerformance()
		}
		return
	}
	if w.ai.Enabled() && matchAction("toggle_ai") {
		w.ToggleAIPanel()
		return
	}
	if matchAction("toggle_sidebar") || c.Shortcut(ui.Cmd, ui.KeyBackslash) {
		w.ToggleSidebar(vpW)
		return
	}
	if matchAction("new_note") {
		_, _ = w.CreateNewNote()
		return
	}
	if matchRaw("cmd-t") {
		w.OpenNewTab()
		return
	}
	if matchRaw("cmd-shift-n") {
		_, _ = w.CreateNewFolder()
		return
	}
	if matchRaw("cmd-o") {
		w.ChooseNotebookDialog()
		return
	}
	if matchRaw("cmd-w") || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyF4)) {
		w.CloseActiveTab()
		return
	}
	if matchRaw("cmd-shift-t") {
		w.ReopenClosedTab()
		return
	}
	if w.sidebarUI.RenamingPath == "" {
		if !w.sidebarUI.HasActiveOverlay() {
			if sess := w.ActiveSession(); sess != nil && sess.HasFocus(c) && !sess.InlineTitleFocused(c) && !sess.IsFindOpen() && !sess.IsInlineAIOpen() && !sess.IsSlashMenuOpen() && c.Shortcut(0, ui.KeyF2) {
				w.FocusCurrentNoteTitle()
				return
			}
		}
		if matchAction("find") {
			w.TriggerFind(false)
			return
		}
		if matchRaw(bui.FindReplaceShortcut()) {
			w.TriggerFind(true)
			return
		}
	}
	if matchAction("export_image") {
		w.OpenExportStage()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyS) {
		w.SaveActiveDocument()
		return
	}
	if c.Shortcut(ui.Ctrl, ui.KeyTab) || c.Shortcut(ui.Ctrl, ui.KeyPageDown) ||
		c.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight) || c.Shortcut(ui.Cmd|ui.Alt, ui.KeyRight) {
		w.StepTab(1)
		return
	}
	if c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab) || c.Shortcut(ui.Ctrl, ui.KeyPageUp) ||
		c.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft) || c.Shortcut(ui.Cmd|ui.Alt, ui.KeyLeft) {
		w.StepTab(-1)
		return
	}
	// A focused MindMap block owns ⌘1/2/3 (Map / Outline / Source) and, on
	// Windows/Linux, Alt+Left/Right (promote/demote node).
	mindMapFocused, mindMapCanvasFocused := false, false
	if sess := w.ActiveSession(); sess != nil {
		mindMapFocused = sess.HasMindMapFocus(c)
		mindMapCanvasFocused = sess.HasMindMapCanvasFocus(c)
	}
	if c.Shortcut(ui.Cmd, ui.KeyBracketLeft) || (!theme.IsMacOS() && !mindMapCanvasFocused && c.Shortcut(ui.Alt, ui.KeyLeft)) {
		w.HandleNavigationShortcut(false)
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyBracketRight) || (!theme.IsMacOS() && !mindMapCanvasFocused && c.Shortcut(ui.Alt, ui.KeyRight)) {
		w.HandleNavigationShortcut(true)
		return
	}
	for n := 1; n <= 9; n++ {
		if n <= 3 && mindMapFocused {
			continue
		}
		if c.Shortcut(ui.Cmd, ui.Key0+ui.Key(n)) {
			w.SelectTabOneBased(n)
			return
		}
	}
	w.handlePluginCommandShortcuts(c)
}

func (w *Workspace) handlePluginCommandShortcuts(c *ui.Context) {
	sup := w.Plugins()
	if sup == nil {
		return
	}
	if w.sidebarUI.RenamingPath != "" || w.sidebarUI.RenamingNewItem || w.sidebarUI.HasActiveOverlay() {
		return
	}
	sess := w.ActiveSession()
	// 查找栏、行内 AI、斜杠菜单开着时只让出它们要用的裸键和文本编辑键，
	// 带修饰键的插件快捷键（如复制路径 ⌘⇧C）照常生效。
	textFocused := c.FocusTakesText() || w.sidebarUI.HasTreeFocus(c) ||
		(sess != nil && (sess.IsFindOpen() || sess.IsInlineAIOpen() || sess.IsSlashMenuOpen()))
	run := func(pluginID, commandID string) {
		sup.RunCommandAsync(pluginID, commandID, plugins.CommandContext{
			Note:      sup.ActiveNoteRel(),
			File:      w.ActiveNotePath(),
			Selection: w.activeSelectionText(),
			Source:    "shortcut",
		})
	}
	w.armPluginChords()
	if p := w.pluginChordFrame; p != nil {
		w.pluginChordFrame = nil
		if sess == nil || !sess.CapturesMindMapShortcut(c, p.mods, p.key) {
			run(p.pluginID, p.commandID)
			return
		}
	}
	st := w.State()
	for _, cmd := range sup.Commands() {
		mods, key, ok := w.pluginCommandChord(st, cmd)
		if !ok {
			continue
		}
		if sess != nil && (sess.CapturesOutlineNavKey(c, key, mods) || sess.CapturesMindMapShortcut(c, mods, key)) {
			continue
		}
		if textFocused {
			if mods&(ui.Cmd|ui.Ctrl|ui.Alt) == 0 || isTextInputReservedShortcut(mods, key) {
				continue
			}
		}
		if c.Shortcut(mods, key) {
			run(cmd.PluginID, cmd.ID)
			return
		}
	}
}

type pluginChord struct {
	pluginID, commandID string
	mods                ui.Modifiers
	key                 ui.Key
}

func (w *Workspace) pluginCommandChord(st model.AppState, cmd plugins.ResolvedCommand) (ui.Modifiers, ui.Key, bool) {
	spec := modals.EffectivePluginCommandShortcut(st, cmd.PluginID, cmd.ID, cmd.Shortcut)
	if spec == "" {
		return 0, 0, false
	}
	mods, key, ok := bui.ParseShortcut(spec)
	if !ok || bui.IsHostReservedShortcut(mods, key) {
		return 0, 0, false
	}
	if m, k, valid := bui.ParseShortcut(modals.EffectiveShortcut(st, "quick_open")); valid && mods == m && key == k {
		return 0, 0, false
	}
	return mods, key, true
}

// armPluginChords 让获得焦点的文本框在本帧之后把插件快捷键交给宿主
// （mygo 文本框会把 ⌘⇧C 等当编辑键吞掉，窗口级 Shortcut 收不到）。
func (w *Workspace) armPluginChords() {
	if w.pluginChordTaker == nil {
		w.pluginChordTaker = w.takePluginChord
	}
	bui.SetHostChordHandler(w.pluginChordTaker)
	w.pluginChordArmed.Store(true)
}

func (w *Workspace) takePluginChord(mods ui.Modifiers, key ui.Key) bool {
	if !w.pluginChordArmed.Load() || mods&(ui.Cmd|ui.Ctrl|ui.Alt) == 0 ||
		isTextInputReservedShortcut(mods, key) || isTextCaretKey(key) {
		return false
	}
	sup := w.Plugins()
	if sup == nil {
		return false
	}
	st := w.State()
	for _, cmd := range sup.Commands() {
		m, k, ok := w.pluginCommandChord(st, cmd)
		if ok && m == mods && k == key {
			w.pluginChordPending.Store(&pluginChord{pluginID: cmd.PluginID, commandID: cmd.ID, mods: mods, key: key})
			return true
		}
	}
	return false
}

// isTextCaretKey 是文本框里配任何修饰键都用来移光标、选字或删字的键。
func isTextCaretKey(key ui.Key) bool {
	switch key {
	case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown, ui.KeyHome, ui.KeyEnd,
		ui.KeyPageUp, ui.KeyPageDown, ui.KeyBackspace, ui.KeyDelete, ui.KeyEnter, ui.KeyTab, ui.KeyEscape:
		return true
	}
	return false
}

func isTextInputReservedShortcut(mods ui.Modifiers, key ui.Key) bool {
	if mods == ui.Cmd {
		switch key {
		case ui.KeyA, ui.KeyC, ui.KeyV, ui.KeyX, ui.KeyY, ui.KeyZ,
			ui.KeyBackspace, ui.KeyDelete, ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			return true
		}
	}
	if mods == (ui.Cmd|ui.Shift) && key == ui.KeyZ {
		return true
	}
	if mods&(ui.Alt|ui.Ctrl) != 0 {
		switch key {
		case ui.KeyBackspace, ui.KeyDelete, ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			return true
		}
	}
	return false
}

func (w *Workspace) copyActiveMarkdown(svc ui.Services) {
	active := w.ActiveNotePath()
	if w.noteSourceActive(active) {
		w.mu.RLock()
		st := w.noteSource.st
		w.mu.RUnlock()
		txt := ""
		if st != nil {
			txt = st.SelectedText()
		}
		if txt == "" {
			txt = w.noteSourceCurrentText()
		}
		if txt == "" {
			return
		}
		svc.WriteClipboard(txt)
		return
	}
	sess := w.ActiveSession()
	if sess == nil {
		return
	}
	txt := sess.SelectedMarkdown()
	if txt == "" {
		txt = sess.Markdown()
	}
	if txt == "" {
		return
	}
	svc.WriteClipboard(txt)
}

func (w *Workspace) handleEditorZoomShortcuts(c *ui.Context) bool {
	if w.modals.IsRecordingShortcut() ||
		w.modals.HasActiveModal() || w.hasActivePluginModal() || w.HasCollabModalOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() {
		return false
	}
	if c.Shortcut(ui.Cmd, ui.KeyEqual) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual) {
		w.handleZoomShortcutWithContext(c, 1)
		return true
	}
	if c.Shortcut(ui.Cmd, ui.KeyMinus) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyMinus) {
		w.handleZoomShortcutWithContext(c, -1)
		return true
	}
	activeTab := w.ActiveNotePath()
	if !w.modals.IsSettingsOpen() && !w.noteSourceActive(activeTab) && w.ActiveSurface() == nil {
		if sess := w.ActiveSession(); sess != nil && sess.HasMindMapZoomOwner(c) {
			if c.Shortcut(ui.Cmd|ui.Shift, ui.Key0) || c.Shortcut(ui.Cmd|ui.Alt, ui.Key0) {
				if sess.HandleMindMapZoomContext(c, 2) {
					w.RequestRedraw()
					return true
				}
			}
		}
	}
	if c.Shortcut(ui.Cmd, ui.Key0) {
		w.handleZoomShortcutWithContext(c, 0)
		return true
	}
	return false
}

func (w *Workspace) isVideoTheaterOpen() bool {
	if w == nil {
		return false
	}
	if w.videoHandoff != nil || w.introPlayer != nil && w.introPlayer.theater.Active {
		return true
	}
	if surf := w.ActiveSurface(); surf != nil && surf.IsVideoTheaterActive() {
		return true
	}
	return false
}

// Render renders the complete main window UI for one frame.
func (w *Workspace) Render(c *ui.Context) {
	// Without a native main loop, plugin edits must wait for the whole frame.
	// Autosave and the window chrome also use the session outside editor.Render.
	if !mygo.App.IsReady() {
		w.headlessMainMu.Lock()
		defer w.headlessMainMu.Unlock()
	}
	start := time.Now()
	defer func() { mainStallWatch.observe(time.Since(start)) }()
	mainStallWatch.vpW, mainStallWatch.vpH = c.Size()
	bui.ClearTargets()

	shell := w.isStartupEmptyShell()
	if !shell {
		w.zoomEditor.Store(w.zoomTargetsEditor(c))
		w.handleEditorZoomShortcuts(c)
	}

	zoom := float32(w.ZoomPct()) / 100.0
	if zoom <= 0 {
		zoom = 1.0
	}
	appZoom := float32(w.AppZoomPct()) / 100.0
	if c.Zoom() != appZoom {
		c.SetZoom(appZoom)
	}
	bui.BeginWindowChrome(c)
	theme.SetZoom(zoom)

	theme.WithSurface("chrome", func() {
		w.renderWorkspaceChrome(c)
		bui.EndWindowChrome(c)
		syncTrafficLights(appZoom)
		bui.RenderWindowControls(c)
	})
}

// renderFullWindowStage owns the window frame and overlays. A page only
// renders its content, including for a plugin backed by a native WebView.
func (w *Workspace) renderFullWindowStage(c *ui.Context, stage windowCornerStage, id string, render func()) {
	// This stage replaces the workspace, including any inline video.
	if w.collab != nil && w.collab.panelOpen {
		w.collab.closePanel()
	}
	w.mu.Lock()
	w.wasFullWindowStage = true
	w.mu.Unlock()
	if stage != windowStagePluginFullWindow {
		bui.ClearWebViewHoles()
	}
	pal := theme.Ocean()
	root := ui.Column(c.Key("workspace-root")).Fill().Background(pal.Shell).TextColor(pal.Text).Clip()
	bui.ApplyUIFontFeatures(root)
	bui.Probe(root, "workspace-root")
	root.Children(func() {
		bui.FullWindow(c, id).Transition(bui.SurfaceStageTransition()).Children(render)
		if stage != windowStageExport {
			w.modals.RenderModals(c)
		}
		bui.SetCornerDockAnchor(c, bui.CornerDockWindow, resolveWindowCornerDockAnchor(c, stage, TitlebarProps{}))
		if stage != windowStageExport {
			w.renderPluginOverlays(c, bui.CornerDockWindow)
		} else if w.pluginUI != nil {
			w.pluginUI.renderToast(c, bui.CornerDockWindow)
		}
		bui.RenderCornerDocks(c)
		bui.RenderSmokeHUD(c)
	})
}

func (w *Workspace) renderWorkspaceChrome(c *ui.Context) {
	pal := theme.Ocean()
	uiTheme := pal.ToUITheme("")
	uiTheme.ScrollbarStyle = bui.StandardScrollbarStyle(pal)
	c.SetTheme(&uiTheme)
	c.SetMenuPresentation(ui.PopoverMenus)
	if w.isStartupEmptyShell() {
		// Do not build tab, shortcut, editor or plugin state just to draw the shell.
		c.DisableAnimations()
		vpW, _ := c.Size()
		if vpW <= 0 {
			vpW = 1100
		}
		w.mu.RLock()
		layout := ResolveShellLayout(w.shellInputLocked(vpW))
		st := w.state
		w.mu.RUnlock()
		chrome := pal.ShellChrome()
		glassShell, glassActive := theme.GlassShellEnabled(), w.syncWindowGlass(c, st)
		ground := chrome.Ground
		if glassShell {
			ground = pal.Glass(glassActive).ShellBG
		} else if glassActive {
			ground = pal.GlassGround(chrome.Ground)
		}
		w.renderStartupEmptyShell(c, pal, chrome, layout, glassShell, glassActive, ground)
		return
	}
	if w.renderIntroPlayer(c) {
		return
	}
	bui.BeginCornerDocks(c)
	if w.collab != nil && !w.collaborationEnabled() {
		w.ShutdownCollab()
	}

	if w.needsOnboarding() {
		w.renderFullWindowStage(c, windowStageOnboarding, "stage-onboarding", func() {
			w.modals.RenderOnboarding(c, w.renderGuideWindow)
		})
		return
	}
	w.guideNote = nil

	if w.exportCtrl.IsOpen() {
		w.renderFullWindowStage(c, windowStageExport, "stage-export", func() {
			w.exportCtrl.Render(c)
		})
		return
	}

	if w.IsPageHistoryOpen() {
		w.renderFullWindowStage(c, windowStagePageHistory, "stage-history", func() {
			notePath := w.historyView.NotePath
			w.historyView.Render(
				c,
				func() { w.ClosePageHistory() },
				func(id string) {
					w.historyView.SelectVersion(id, func(snapID string) (string, error) {
						return files.ReadHistorySnapshot(notePath, snapID)
					}, files.DiffHistoryLines)
					w.RequestRedraw()
				},
				func(delta int) {
					w.historyView.Navigate(delta, func(snapID string) (string, error) {
						return files.ReadHistorySnapshot(notePath, snapID)
					}, files.DiffHistoryLines)
					w.RequestRedraw()
				},
				func() { w.OpenPageHistory() },
				func(snapID string, previewText string) {
					w.bgSaveMu.Lock()
					defer w.bgSaveMu.Unlock()
					w.mu.RLock()
					currentSession := w.sessions[notePath]
					sourceDirty := w.noteSourceDirtyLocked(notePath)
					w.mu.RUnlock()
					if currentSession != nil && (currentSession.Dirty() || sourceDirty) {
						w.historyView.ErrorMsg = theme.Tr("笔记已有新编辑，无法恢复", "The note has newer edits")
						w.RequestRedraw()
						return
					}
					restoredText, err := files.ReadHistorySnapshotForRestore(notePath, snapID)
					if err == nil && (snapID != w.historyView.SelectedID || restoredText != previewText) {
						err = errors.New(theme.Tr("所选版本与预览不符，请重新选择", "The selected version does not match the preview. Select it again."))
					}
					if err != nil {
						w.historyView.ErrorMsg = err.Error()
						w.RequestRedraw()
						return
					}
					preRestore, _, err := files.ReadNote(notePath)
					if err == nil && preRestore != w.historyView.CurrentText {
						err = errors.New(theme.Tr("文件已变化，请重新对比", "The file changed. Compare it again before restoring"))
					}
					if err == nil {
						_, err = files.RecordHistorySnapshot(notePath, preRestore, model.HistoryBeforeRestore)
					}
					if err == nil {
						err = w.writeNoteLocked(notePath, restoredText)
					}
					if err != nil {
						w.historyView.ErrorMsg = err.Error()
						w.RequestRedraw()
						return
					}
					w.historyView.Close()
					w.mu.Lock()
					w.historyToast = &HistoryToast{
						Active:              true,
						NotePath:            notePath,
						Message:             theme.Tr("已恢复到所选历史版本", "Restored selected snapshot"),
						UndoContent:         preRestore,
						RestoredFingerprint: files.TextFingerprint(restoredText, false),
						CanUndo:             preRestore != restoredText,
					}
					w.mu.Unlock()
					w.RequestRedraw()
				},
			)
		})
		return
	}

	activeStage := w.activePluginStage()
	if activeStage != nil && activeStage.FullWindow {
		w.renderFullWindowStage(c, windowStagePluginFullWindow, "stage-plugin", func() {
			w.RenderPluginStage(c, pal)
		})
		return
	}

	vpW, _ := c.Size()
	if vpW <= 0 {
		vpW = 1100
	}

	w.handleAppShortcuts(c, vpW)
	w.flushOrScheduleDirtySessions()
	w.syncFeedbackDock()

	inSettingsNow := w.modals.IsSettingsOpen()
	w.mu.Lock()
	w.lastViewportW = vpW
	leftSettings := w.wasInSettings && !inSettingsNow
	if leftSettings {
		w.settingsNavHidden = false
		w.sidebarPinned = false
		w.clearSidebarExpandCueLocked()
	}
	in := w.shellInputLocked(vpW)
	layout := ResolveShellLayout(in)
	if layout.SidebarDocked && !layout.ChatFullscreen {
		w.sidebarPinned = false
	}
	aiImmersiveNow := layout.ChatFullscreen && !inSettingsNow
	exitedAIImmersive := (w.wasAIImmersive && !aiImmersiveNow) || w.wasFullWindowStage
	w.wasFullWindowStage = false
	autoYielded := w.wasInSettings == inSettingsNow &&
		w.wasSidebarDocked && layout.SidebarYielded && !layout.SidebarDrawer && !aiImmersiveNow
	w.wasSidebarDocked = layout.SidebarDocked
	w.wasInSettings = inSettingsNow
	w.wasAIImmersive = aiImmersiveNow
	if layout.SidebarDocked || layout.SidebarDrawer || aiImmersiveNow {
		w.clearSidebarExpandCueLocked()
	} else if autoYielded || w.sidebarExpandCuePending {
		now := c.Now()
		if now.IsZero() {
			now = time.Now()
		}
		w.sidebarExpandCueAt = now
		w.sidebarExpandCuePending = false
	}
	sidebarExpandCueAt := w.sidebarExpandCueAt
	tabs := append([]string(nil), w.state.OpenTabs...)
	var dirtyTabs map[string]bool
	for _, tp := range tabs {
		isDirty := false
		if s := w.sessions[tp]; s != nil && s.Dirty() {
			isDirty = true
		} else if sf := w.surfaces[tp]; sf != nil && sf.IsDirty() {
			isDirty = true
		} else if w.noteSourceDirtyLocked(tp) {
			isDirty = true
		}
		if isDirty {
			if dirtyTabs == nil {
				dirtyTabs = make(map[string]bool, len(tabs))
			}
			dirtyTabs[tp] = true
		}
	}
	activeTab := w.state.ActiveTab
	startupLoading := w.startup.pendingNote == activeTab
	activeNB := w.state.Folder
	notebooks := append([]string(nil), w.state.Notebooks...)
	// Published trees are replaced, never edited in place; sharing the slice
	// keeps its identity stable for the sidebar row cache.
	entries := w.entries
	hasFBDraft := w.state.FeedbackDraft != nil
	toast := w.historyToast
	stSnap := w.state
	w.mu.Unlock()
	if w.collab != nil {
		w.collab.syncNotes(tabs, activeTab)
	}
	if leftSettings {
		w.edgeFloat.DismissAll(w)
	}
	if w.edgeFloat.LeftOpen() && !sidebarExpandCueAt.IsZero() {
		w.clearSidebarExpandCue()
		sidebarExpandCueAt = time.Time{}
	}
	sourceSoftWrap = stSnap.SourceSoftWrap

	inSettings := w.modals.IsSettingsOpen()
	aiImmersive := layout.ChatFullscreen && !inSettings
	sidebarWide := layout.SidebarDocked
	sidebarAutoHidden := layout.SidebarYielded && !layout.SidebarDrawer
	dockedSidebarWidth := float32(0)
	if layout.SidebarDocked {
		dockedSidebarWidth = layout.SidebarWidth
	}

	activeSurf := w.SurfaceFor(activeTab)
	w.settleVideoHandoff(c, activeTab, activeSurf)
	if w.videoSurf != nil && w.videoSurf != activeSurf {
		w.videoSurf.releaseVideo()
		w.videoSurf = nil
	}
	if activeSurf != nil && activeSurf.IsVideo {
		w.videoSurf = activeSurf
	}
	var activeSess *editor.Session
	var noteStats func() (characters, blocks int)
	if activeSurf == nil {
		activeSess = w.SessionFor(activeTab)
		if activeSess != nil {
			w.syncActiveNoteSourceMode(activeTab, activeSess)
			noteStats = activeSess.NoteStats
		}
	}
	loadingNote := activeSess == nil && activeSurf == nil && activeTab != "" && (startupLoading || w.loader != nil && w.loader.isLoading(filepath.Clean(activeTab)))
	var heldSess *editor.Session
	if loadingNote {
		heldSess = w.getLastRenderedSess()
	}
	displaySess := activeSess
	if displaySess == nil {
		displaySess = heldSess
	}

	var annotationCount int
	var annGenerating bool
	aiEnabled := w.ai.Enabled()
	if activeSess != nil {
		annotationCount, annGenerating = activeSess.AnnotationSummary()
	}

	tbSurface := SurfaceEmpty
	var srcStatus, zoomPctStr string
	var zoomFit, svgShowSource, htmlShowSource, htmlHasSource bool
	if activeSurf != nil {
		tbSurface = activeSurf.TitlebarSurface()
		srcStatus = activeSurf.SourceStatusLabel()
		if activeSurf.IsPreviewZoomActive() {
			zoomPctStr = activeSurf.ZoomPctString()
		}
		zoomFit = activeSurf.ZoomFitMode
		svgShowSource = activeSurf.SVGShowSource
		htmlShowSource = activeSurf.HTMLShowSource
		htmlHasSource = activeSurf.HasSource
	} else if displaySess != nil {
		tbSurface = SurfaceNote
	}

	chrome := pal.ShellChrome()
	clear(w.chromePopups)
	w.chromePopups = w.chromePopups[:0]
	w.sidebarPopupsQueued = false
	shellGround := chrome.Ground
	glassShell := theme.GlassShellEnabled()
	glassActive := w.syncWindowGlass(c, stSnap)
	if glassShell {
		shellGround = pal.Glass(glassActive).ShellBG
		if glassActive {
			// The framework fills the root with the opaque theme background every
			// frame and on each SetTheme; it is cleared again after the children
			// build so modals and popovers keep the opaque theme background.
			c.Root().Background(ui.Transparent)
		}
	} else if glassActive {
		shellGround = pal.GlassGround(chrome.Ground)
		c.Root().Background(ui.Transparent)
	}
	reveal := w.stepStartupReveal(c)
	c.Key("workspace-root")
	root := ui.Column(c).Fill().Background(shellGround).TextColor(pal.Text).Clip()
	if glassShell && !aiImmersive {
		root.Padding(theme.GlassShellPad)
	}
	if feats := theme.UIFontFeatures(); len(feats) > 0 {
		root.FontFeatures(feats...)
	}
	bui.Probe(root, "workspace-root")

	canEdgeLeft, canEdgeRight, edgeSafeL, edgeSafeR := w.edgeFloat.PrepareFrame(
		c, w, vpW, layout, inSettings, aiImmersive, activeSess,
	)
	noteEditorLive := activeSess != nil && activeSurf == nil && !w.noteSourceActive(activeTab)
	mindMapFS := noteEditorLive && !inSettings && !aiImmersive && activeSess.HasMindMapFullscreen()
	mindMapAIOpen := mindMapFS && aiEnabled && w.ai.IsOpen()
	if mindMapFS {
		canEdgeRight = false
		if w.edgeFloat.RightOpen() {
			w.edgeFloat.DismissAll(w)
		}
	}
	var mindMapAIPanelW, mindMapAIMaxW, mindMapAITop, mindMapAIRightInset float32
	if mindMapAIOpen {
		pad := theme.GlassShellPad
		mindMapAIMaxW = min(ChatMaxW, max(vpW-4*pad-120, ChatMinW))
		mindMapAIPanelW = min(ClampChatWidth(w.ai.PanelWidth()), mindMapAIMaxW)
		mindMapAITop = pad + bui.FramedCapsuleHeaderMetrics(c, vpW).Height
		mindMapAIRightInset = mindMapAIPanelW + pad
	}
	webPreviewPath := w.activeWebPreviewPath()
	sessOwnsEsc := noteEditorLive && (activeSess.HasOverlayInputFocused(c) || activeSess.HasMindMapEscapeOwner(c) || activeSess.HasOutlineOverlayOpen() || activeSess.InlineTitleFocused(c))
	if activeStage != nil && !activeStage.FullWindow && !w.modals.IsRecordingShortcut() && !w.modals.HasActiveModal() && !w.hasActivePluginModal() && !w.sidebarUI.OwnsEscape(c) && !sessOwnsEsc && c.Shortcut(0, ui.KeyEscape) {
		if sup := w.Plugins(); sup != nil {
			sup.CloseStage(activeStage.PluginID, activeStage.StageID)
		}
	}
	// Handle narrow sidebar drawer Escape before activeSess.Render registers its window Escape shortcut.
	if layout.SidebarDrawer && !aiImmersive && !inSettings && !w.modals.HasActiveModal() && !w.hasActivePluginModal() && !w.sidebarUI.OwnsEscape(c) && !sessOwnsEsc && c.Shortcut(0, ui.KeyEscape) {
		w.ToggleSidebar(vpW)
		layout.SidebarDrawer = false
	}
	if aiImmersive && !inSettings && !w.modals.IsRecordingShortcut() && !w.modals.HasActiveModal() && !w.hasActivePluginModal() && !w.palette.IsOpen() && !w.exportCtrl.IsOpen() && !w.IsPageHistoryOpen() && !w.ai.BlocksEscape() && c.Shortcut(0, ui.KeyEscape) {
		w.ai.ToggleFullscreen()
	}

	frameBackdrop := w.activeBackdropSpec(false)
	var winBackdrop *editor.BackdropSpec
	if frameBackdrop != nil && frameBackdrop.Scope == "window" {
		winBackdrop = frameBackdrop
	}

	root.Children(func() {
		if glassShell && !aiImmersive {
			// 玻璃壳外圈留白：四条透明拖动条，只盖住内边距，不影响卡片内部。
			pad := theme.GlassShellPad
			ui.Box(c.Key("shell-drag-top")).Absolute().Left(0).Right(0).Top(0).Height(pad).DragWindow()
			ui.Box(c.Key("shell-drag-bottom")).Absolute().Left(0).Right(0).Bottom(0).Height(pad).DragWindow()
			ui.Box(c.Key("shell-drag-left")).Absolute().Left(0).Top(pad).Bottom(pad).Width(pad).DragWindow()
			ui.Box(c.Key("shell-drag-right")).Absolute().Right(0).Top(pad).Bottom(pad).Width(pad).DragWindow()
		}
		renderBrandBand := func(key string, sceneW float32) {
			if pal.SidebarArt().Scene != "" {
				return // The active scene lives at the foot of the sidebar.
			}
			if glassShell {
				// Keep the artwork's 24pt feather inside the clipped sidebar slab.
				sceneW = max(sceneW-theme.Space24, 0)
			}
			now := time.Now()
			scID := bui.ResolveBrandScene(stSnap.BrandDeco, pal.Dark, now)
			pauseBrandAnim := reveal.Active || !c.WindowActive() || (activeSess != nil && activeSess.IsScrollingForHover(c.Now()))
			brandBand := ui.Box(c.Key(key)).
				Absolute().Left(0).Top(0).Right(0).Height(bui.BrandBandHeight).
				IgnoreInput(true).ZIndex(-1).Clip()
			if reveal.Active && !glassShell {
				brandBand.Opacity(reveal.Opacity)
			}
			bui.PaintBrandSceneBand(c, brandBand, scID, chrome.Ground, bui.BrandScenePaintOpts{
				ShowOrb:    sidebarWide && !stSnap.BrandDeco.HideOrb,
				ShowCat:    !stSnap.BrandDeco.HideCat,
				SceneWidth: sceneW,
				Motion:     bui.ResolveBrandMotion(stSnap.BrandDeco),
				PauseAnim:  pauseBrandAnim,
				Now:        now,
				SkinChrome: pal.SkinRepaintsShell(),
				SkinAccent: pal.Accent,
				Glass:      glassActive || glassShell,
			})
		}

		// Classic solid mode paints the window-wide top brand band behind the full-width titlebar.
		if !aiImmersive && !glassShell {
			sceneW := float32(0)
			if sidebarWide {
				sceneW = max(dockedSidebarWidth, SidebarMinW)
			}
			renderBrandBand("workspace-brand-band", sceneW)
		}

		// 1. Build titlebar props; classic solid mode draws the full-width top bar,
		// while Liquid Glass mode floats capsules inside the paper card and header inside the sidebar slab.
		// Resolve a single snapshot for the titlebar, tree, footer and popups.
		// A provider can finish loading between any two of those draws.
		var fileIcons workspaceFileIcons
		var tbProps TitlebarProps
		var solidHeader ui.Element
		if aiImmersive {
			w.tabMenu.Close()
		} else {
			updateSnap := w.modals.UpdaterIndicator()
			brandHasUpdate, brandUpdateChecking, brandUpdateTip, brandUpdateMenuLabel, brandUpdateHint := brandUpdateHint(updateSnap)
			fileIcons.pack, fileIcons.files = w.Plugins().FileIconSnapshot(activeNB)
			if fileIcons.pack != nil && (w.sidebarUI.SwitcherOpen || w.sidebarUI.IconPickerOpen) {
				fileIcons.notebooks = w.pluginNotebookIcons(notebooks, activeNB)
			}
			var tbNBIcon *plugins.ResolvedFileIcon
			if icon, ok := fileIcons.files[plugins.NotebookFileIconRelPath]; ok {
				tbNBIcon = &icon
			}
			var tabIcons map[string]plugins.ResolvedFileIcon
			if fileIcons.pack != nil && fileIcons.pack.SyncTabs {
				tabIcons = fileIcons.files
			}
			tbNBPicker := activeNB != "" && fileIcons.pack != nil && fileIcons.pack.Picker
			tbNBPickerActive := tbNBPicker && w.sidebarUI != nil && w.sidebarUI.IconPickerOpen &&
				w.sidebarUI.IconPickerAnchor == "titlebar" &&
				filepath.Clean(w.sidebarUI.IconPickerPath) == filepath.Clean(activeNB)
			var settingsTrailing func(c *ui.Context)
			if inSettings && w.modals.HasSettingsTitlebarTrailing() {
				settingsTrailing = w.modals.RenderSettingsTitlebarTrailing
			}
			var toggleCollab func()
			if w.collaborationEnabled() {
				toggleCollab = func() { w.toggleCollab(activeTab) }
			}
			collabSum := w.collabSummaryForTitlebar(activeTab)
			var scrollNote func(ui.InputEvent) bool
			if !inSettings && noteEditorLive {
				scrollNote = activeSess.ForwardDocumentScroll
			} else if inSettings && glassShell {
				svc := c.Services()
				scrollNote = func(ev ui.InputEvent) bool {
					if !w.modals.ForwardSettingsScroll(ev) {
						return false
					}
					svc.Invalidate()
					return true
				}
			}
			tbProps = TitlebarProps{
				OnDocumentScroll:   scrollNote,
				DeferMenus:         w.deferChromePopup,
				SidebarWide:        sidebarWide,
				SidebarAutoHidden:  sidebarAutoHidden,
				SidebarFloating:    w.edgeFloat.LeftOpen() || layout.SidebarDrawer,
				SidebarExpandCueAt: sidebarExpandCueAt,
				SidebarWidth:       dockedSidebarWidth,
				InSettings:         inSettings,
				SettingsTabLabel:   w.modals.ActiveSettingsTabTitle(),
				RenderSettingsLeading: func(c *ui.Context) bool {
					return w.modals.RenderSettingsTitlebarLeading(c, func() { w.ToggleSidebar(vpW) })
				},
				RenderSettingsTrailing:   settingsTrailing,
				SettingsTrailingIsField:  settingsTrailing != nil && w.modals.SettingsTitlebarTrailingIsField(),
				SettingsStoreDetail:      settingsTrailing != nil && modals.IsStoreTab(w.modals.ActiveSettingsTab()) && !w.modals.SettingsTitlebarTrailingIsField(),
				RenderSettingsOverlays:   w.modals.RenderSettingsTitlebarOverlays,
				AIImmersive:              aiImmersive,
				AIEnabled:                aiEnabled,
				AIOpen:                   w.ai.IsOpen() || w.edgeFloat.RightOpen(),
				FeedbackOpen:             w.modals.IsFeedbackOpen(),
				HasFeedbackDraft:         hasFBDraft,
				FeedbackUnread:           w.modals.FeedbackUnread(),
				NotebookPath:             activeNB,
				NotebookIcon:             tbNBIcon,
				NotebookIconPicker:       tbNBPicker,
				NotebookIconPickerActive: tbNBPickerActive,
				OnClickNotebookIcon: func(iconRect, rowRect ui.Rect) {
					if w.sidebarUI == nil || activeNB == "" {
						return
					}
					if tbNBPickerActive {
						w.sidebarUI.ClosePopups()
						return
					}
					curTint := theme.IconTintNone
					if tbNBIcon != nil {
						curTint = theme.NormalizeIconTint(tbNBIcon.Tint)
					}
					w.sidebarUI.OpenNotebookIconPicker(activeNB, iconRect, rowRect, "titlebar", curTint)
				},
				OnUpdateNotebookIconBounds: func(iconRect, rowRect ui.Rect) {
					if w.sidebarUI == nil {
						return
					}
					if iconRect.W > 0 {
						w.sidebarUI.IconPickerIconBounds = iconRect
					}
					if rowRect.W > 0 {
						w.sidebarUI.IconPickerRowBounds = rowRect
					}
				},
				Tabs:              tabs,
				ActiveTab:         activeTab,
				TitleScrolledPast: displaySess != nil && activeSurf == nil && !w.noteSourceActive(activeTab) && displaySess.InlineTitleScrolledPast(),
				FileIcons:         tabIcons,
				IsDirty: func(path string) bool {
					return dirtyTabs[path]
				},
				ActiveSurface:   tbSurface,
				SourceStatus:    srcStatus,
				PreviewZoomPct:  zoomPctStr,
				PreviewZoomFit:  zoomFit,
				SVGShowSource:   svgShowSource,
				HTMLShowSource:  htmlShowSource,
				HTMLHasSource:   htmlHasSource,
				NoteSourceView:  w.noteSourceActive(activeTab),
				SourceWrap:      activeSurf.sourceWrap(),
				HasCopyableText: activeSurf != nil && activeSurf.HasCopyableText(),
				CanFormatJSON:   activeSurf != nil && activeSurf.CanFormatJSON(),
				sourceEncodingMenu: func() []bui.MenuItemSpec {
					return w.sourceEncodingMenu(activeSurf)
				},
				CanBack:         w.nav.CanBack() || (webPreviewPath != "" && w.htmlPreviewCtrl.CanGoBack(webPreviewPath)),
				CanForward:      w.nav.CanForward() || (webPreviewPath != "" && w.htmlPreviewCtrl.CanGoForward(webPreviewPath)),
				AnnotationCount: annotationCount,
				AnnotGenerating: annGenerating,
				ShortcutSidebar: modals.EffectiveShortcut(stSnap, "toggle_sidebar"),
				ShortcutSearch:  modals.EffectiveShortcut(stSnap, "search"),
				ShortcutNewNote: modals.EffectiveShortcut(stSnap, "new_note"),
				SearchOpen:      w.modals.IsSearchOpen(),
				OnOpenSearch: func() {
					w.modals.OpenSearch(false)
				},
				NewNoteDisabled: activeNB == "",
				ShortcutNewTab:  "cmd-t",
				ShortcutAI:      modals.EffectiveShortcut(stSnap, "toggle_ai"),
				ShortcutExport:  modals.EffectiveShortcut(stSnap, "export_image"),
				OnReviewAnnotations: func(anchor ui.Rect) {
					if activeSess != nil {
						activeSess.OpenAnnotationReview(placeBelowTitlebarAnchor(anchor, true).WithAlignX(bui.AlignX{Kind: bui.AlignRight}))
						w.RequestRedraw()
					}
				},
				MenuState: w.tabMenu,
				OnToggleSidebar: func() {
					w.ToggleSidebar(vpW)
				},
				OnCloseSettings: func() {
					w.modals.CloseSettings()
				},
				OnBack:    w.NavigateBack,
				OnForward: w.NavigateForward,
				OnSelectTab: func(path string) {
					_ = w.openNoteInternal(path, false, true, 0)
				},
				OnFocusNoteTitle: func() func() {
					if noteEditorLive {
						return w.FocusCurrentNoteTitle
					}
					return nil
				}(),
				OnCloseTab:    w.CloseTab,
				OnCloseOthers: w.CloseOtherTabs,
				OnCloseRight:  w.CloseTabsToRight,
				OnCloseAll:    w.CloseAllTabs,
				OnReorderTab: func(srcPath, targetPath string, after bool) {
					w.ReorderTab(srcPath, targetPath, after)
				},
				AcceptsFileDrop: w.acceptsWorkspaceFileDrop(),
				OnDropNoteToTab: func(path string, insertIdx int) {
					_ = w.OpenNoteAtTabIndex(path, insertIdx)
				},
				OnDropFilesToTab: func(paths []string, insertIdx int) {
					w.OpenExternalFilesAtTabIndex(paths, insertIdx)
				},
				OnNewNote: func() {
					_, _ = w.CreateNewNote()
				},
				OnNewTab:         w.OpenNewTab,
				PinnedTools:      effectivePinnedTitlebarTools(stSnap.PinnedTitlebarTools, stSnap.UnpinnedTitlebarTools, w.collaborationEnabled()),
				OnSetPinnedTools: w.setPinnedTitlebarTools,
				OnUnpinAllTools:  w.unpinAllTitlebarTools,
				OnToggleFeedback: func() {
					if w.modals.IsFeedbackOpen() {
						w.modals.CloseFeedback()
					} else {
						w.modals.OpenFeedback()
					}
				},
				CollabActive:     collabSum.Active,
				CollabAnyActive:  collabSum.AnyActive,
				CollabPaused:     collabSum.Paused,
				CollabTotalCount: collabSum.TotalCount,
				CollabOpen:       w.HasCollabModalOpen(),
				CollabStatusText: collabSum.StatusText,
				CollabPeers:      collabSum.Peers,
				CollabBadge:      w.collabBadgeForPath,
				OnToggleCollab:   toggleCollab,
				OnCollabPinLocked: func() {
					w.notify(theme.Tr("协同进行中，暂不可收回顶栏", "Stays in titlebar while collaborating"), "info")
				},
				OnToggleAI: func() {
					w.ToggleAIPanel()
				},
				OnOpenHistory: func() {
					w.OpenPageHistory()
				},
				OnOpenExport: func() {
					w.OpenExportStage()
				},
				OnCopyMarkdown: func() {
					w.copyActiveMarkdown(c.Services())
				},
				OnToggleNoteSource: func() {
					w.toggleNoteSource(activeTab, activeSess)
				},
				OnCopyContent: func() {
					if activeSurf == nil {
						return
					}
					if txt := activeSurf.CurrentText(); txt != "" {
						c.Services().WriteClipboard(txt)
						w.notify(theme.Tr("已复制全部内容", "Copied content"), "success")
					}
				},
				OnFormatJSON: func() {
					if activeSurf == nil {
						return
					}
					changed, err := activeSurf.FormatJSON()
					if err != nil {
						w.notify(fmt.Sprintf(theme.Tr("JSON 格式有误：%v", "Invalid JSON: %v"), err), "error")
						return
					}
					if !changed {
						w.notify(theme.Tr("JSON 已是规范格式", "JSON is already formatted"), "info")
						return
					}
					w.notify(theme.Tr("已格式化 JSON", "Formatted JSON"), "success")
					w.RequestRedraw()
				},
				OnCopyImage: func() {
					if activeTab == "" {
						return
					}
					if err := copyImageFileToClipboard(activeTab, c.Services()); err != nil {
						w.notify(fmt.Sprintf(theme.Tr("复制图片失败：%v", "Failed to copy image: %v"), err), "error")
						return
					}
					w.notify(theme.Tr("已复制图片", "Copied image"), "success")
				},
				OnOpenExternal: func() {
					if activeTab != "" {
						if mygo.App.IsReady() {
							w.openInDefaultApp(activeTab)
						} else {
							c.OpenURL(LocalFileURL(activeTab))
						}
					}
				},
				OnCopyPath:   func(string) { w.notifyPathCopied() },
				OnRevealPath: w.revealInShell,
				NoteStats:    noteStats,
				PageStats: func() []PageMenuStat {
					if activeSurf == nil {
						return nil
					}
					return activeSurf.PageMenuStats()
				},
				OnPreviewZoomStep: func(factor float32) {
					if activeSurf != nil {
						activeSurf.ZoomStep(factor)
						w.RequestRedraw()
					}
				},
				OnPreviewActual: func() {
					if activeSurf != nil {
						activeSurf.ZoomActual()
						w.RequestRedraw()
					}
				},
				OnPreviewFit: func() {
					if activeSurf != nil {
						activeSurf.ZoomFit()
						w.RequestRedraw()
					}
				},
				OnToggleSourceWrap: func() {
					if activeSurf != nil && activeSurf.longLineWrap != nil {
						*activeSurf.longLineWrap = !*activeSurf.longLineWrap
						w.RequestRedraw()
						return
					}
					sourceSoftWrap = !sourceSoftWrap
					next := sourceSoftWrap
					if w.modals.OnStateChanged != nil {
						w.modals.OnStateChanged(func(s *model.AppState) { s.SourceSoftWrap = next })
					}
					w.RequestRedraw()
				},
				OnSelectSVGSource: func(showSource bool) {
					if activeSurf != nil {
						wasSource := activeSurf.SVGShowSource
						activeSurf.SVGShowSource = showSource
						activeSurf.persistViewState()
						if showSource {
							activeSurf.RequestFocus()
						} else if wasSource {
							activeSurf.BumpHTMLPreviewRev()
							activeSurf.RequestFocus()
						}
						w.RequestRedraw()
					}
				},
				OnSelectHTMLSource: func(showSource bool) {
					if activeSurf != nil {
						activeSurf.HTMLShowSource = showSource
						activeSurf.persistViewState()
						activeSurf.RequestFocus()
						w.RequestRedraw()
					}
				},
				OnOpenInBrowser: func() {
					if activeTab == "" {
						return
					}
					if !mygo.App.IsReady() {
						c.OpenURL(LocalFileURL(activeTab))
						return
					}
					w.OpenInBrowser(activeTab)
				},
				AppVersion:      updater.CurrentVersion(),
				HasUpdate:       brandHasUpdate,
				UpdateChecking:  brandUpdateChecking,
				UpdateTooltip:   brandUpdateTip,
				UpdateMenuLabel: brandUpdateMenuLabel,
				UpdateHint:      brandUpdateHint,
				Update:          updateSnap,
				OnInstallUpdate: func() {
					if w.updater != nil {
						w.updater.InstallNow()
					}
				},
				OnOpenUpdater: func() {
					// OpenUpdater already initiates a check when StatusIdle; only force a
					// manual refresh if the updater was already settled at UpToDate/Error.
					forceRefresh := false
					if w.updater != nil {
						snap := w.updater.Indicator()
						forceRefresh = snap.Status == updater.StatusUpToDate || snap.Status == updater.StatusError
					}
					w.modals.OpenUpdater()
					if forceRefresh && w.updater != nil {
						w.updater.CheckAsync(true)
					}
				},
				OnOpenPluginStore: func() {
					w.OpenSettings("app-store")
				},
				OnOpenAbout:                w.modals.OpenAbout,
				PluginButtons:              w.pluginTitlebarButtons(),
				PinnedPluginSlots:          stSnap.PinnedPluginButtons,
				UnpinnedPluginSlots:        stSnap.UnpinnedPluginButtons,
				PluginToolbarPosition:      stSnap.PluginToolbarPosition,
				OnTogglePinPlugin:          w.togglePinnedPluginButton,
				OnReorderPluginButton:      w.reorderPluginTitlebarButton,
				OnSetPluginToolbarPosition: w.setPluginToolbarPosition,
				OnPluginButton:             w.onPluginTitlebarButton,
				PluginPageMenu:             w.pluginPageMenuItems(),
				OnPluginMenuItem:           w.onPluginPageMenuItem,
				PluginTabMenu:              w.pluginTabMenuItems(),
				OnPluginTabMenu:            w.onPluginTabMenuItem,
				StartupReveal:              reveal.Active,
				RevealOpacity:              reveal.Opacity,
			}
			if !glassShell {
				// Reserve the normal titlebar row now, then fill it after the editor
				// has handed us its live query and actions for this frame.
				solidHeader = ui.Box(c.Key("solid-titlebar-host")).FillWidth().Height(TitlebarHeight).Shrink(0)
			}
		}

		// 2. Main Split Body.
		body := ui.Row(c.Key("workspace-body")).Grow(1).MinHeight(0).FillWidth()
		var editorPaneRect ui.Rect
		// Glass columns are spaced by the docked panels themselves, so a closed
		// panel collapses its gap too instead of leaving an extra margin.
		var dockGap float32
		if glassShell {
			dockGap = theme.GlassShellPad
		}
		body.Children(func() {
			if aiImmersive {
				w.syncAIEditorSelectionHidden(activeTab)
				bui.ClearWebViewHoles()
				if layout.ChatDocked {
					w.chatDockP = 0
					immCol := bui.FullWindow(c, "stage-ai-immersive").
						Transition(bui.StageCrossfadeTransition())
					if glassShell {
						bui.GlassSlabSurface(immCol, glassActive)
					}
					immCol.Children(func() {
						w.ai.SetRenderWidth(bui.FullWindowBounds(c).W)
						w.ai.RenderPanel(c)
					})
				}
			} else {
				shellRow := ui.Row(c.Key("workspace-body-shell")).Fill()
				if !reveal.Active {
					shellRow.Transition(bui.StageCrossfadeTransition())
				}
				shellRow.Children(func() {
					// Docked Sidebar (File Tree in workspace mode, Category Nav in Settings mode).
					// One persistent slot keeps its width across workspace ↔ settings and only
					// cross-fades its content, so the main column never collapses and regrows.
					// Skipped while the narrow drawer shows the same sidebar, so the two never
					// render it in one frame.
					var glassTopFn, glassBrandFn func()
					var sidebarHeader ui.Element
					if glassShell {
						headerWidth := tbProps.SidebarWidth
						if headerWidth <= 0 {
							headerWidth = layout.SidebarWidth
						}
						glassTopFn = func() {
							header := tbProps
							header.SidebarWidth = headerWidth
							sidebarHeader = RenderGlassSidebarHeader(c, header)
						}
						glassBrandFn = func() { renderBrandBand("sidebar-brand-band", headerWidth) }
					}
					dockOpen := layout.SidebarDocked && !layout.SidebarDrawer
					tbProps.sidebarReveal = bui.DockPanelGapSnap(c, "docked-sidebar-slot", dockOpen, layout.SidebarWidth, dockGap, false, exitedAIImmersive, func() {
						if layout.SidebarDrawer {
							ui.Box(c.Key("docked-sidebar-drawer-placeholder")).Width(layout.SidebarWidth).FillHeight()
							return
						}
						if inSettings {
							settingsSbWrap := ui.Column(c.Key("docked-sidebar-settings")).Shrink(0).FillHeight().
								Transition(bui.PanelContentSwapTransition())
							settingsSbWrap.Children(func() {
								w.modals.RenderDockedSettingsSidebar(c, layout.SidebarWidth, vpW, glassActive, func() {
									glassBrandFn()
									glassTopFn()
								})
							})
						} else {
							sbRow := ui.Row(c.Key("docked-sidebar-workspace")).Shrink(0).FillHeight()
							if !reveal.Active {
								sbRow.Transition(bui.PanelContentSwapTransition())
							}
							sbRow.Children(func() {
								w.renderSidebarColumn(c, stSnap, activeNB, notebooks, entries, activeTab, false, glassTopFn, glassBrandFn, fileIcons, reveal)
							})
						}
					})

					if glassShell && tbProps.sidebarMoving() {
						// The dock builds its children before returning this frame's progress.
						// Fade the actions before they slide under the window controls.
						sidebarHeader.Opacity(smoothStep(tbProps.sidebarReveal)).IgnoreInput(true)
					}

					// Right Floating Paper Card (Settings Canvas, or Note Editor + Docked AI Panel).
					cardLeft := theme.SolidShellInset
					if layout.SidebarDocked || glassShell {
						cardLeft = 0
					}
					cardPadRight, cardPadBottom := theme.SolidShellInset, theme.SolidShellInset
					if glassShell {
						cardPadRight, cardPadBottom = 0, 0
					}
					aiEligible := aiEnabled && !inSettings && w.ai.IsOpen() && activeSurf == nil && activeSess != nil && activeSess.IsMarkdownNote()
					if !aiEligible {
						w.syncAIEditorSelectionHidden(activeTab)
					}
					if inSettings {
						minMainW := max(min(layout.ContentFloor, vpW)-cardLeft-cardPadRight, 0)
						if glassShell {
							minMainW = 0
						}
						ui.Box(c.Key("stage-settings-slot")).Grow(1).MinWidth(minMainW).FillHeight().
							Padding(0, cardPadRight, cardPadBottom, cardLeft).Children(func() {
							settingsRad := theme.RadiusLG
							settingsBG := chrome.Card
							if glassShell {
								settingsRad = theme.RadiusSlab
								settingsBG = pal.Glass(false).SettingsCanvasBG
							}
							settingsCard := bui.Elevate(
								ui.Column(c.Key("stage-settings")).Fill().Radius(settingsRad).Clip().
									Background(settingsBG).
									Transition(bui.SurfaceStageTransition()),
								theme.ElevationCard,
							)
							if glassShell && theme.GlassUsesOpaqueSurface(c.Preferences()) {
								settingsCard.Border(0.5, pal.Glass(false).PaperBorder)
							}
							settingsCard.Children(func() {
								bui.ClearWebViewHoles()
								ui.Column(c.Key("stage-settings-body")).Fill().Children(func() {
									w.modals.RenderSettingsBody(c, layout.SidebarDrawer, func() {
										w.ToggleSidebar(vpW)
									})
								})
								if glassShell {
									bui.GlassTopScrollEdge(c, "settings-top-scroll-edge", settingsBG)
								}
							})
						})
					} else {
						cardHorizMargin := cardLeft + cardPadRight
						effMainW := max(layout.MainWidth-cardHorizMargin, 0)
						minMainW := float32(0)
						// Keep the floor off until the AI slot finishes closing, or it would
						// shove the closing panel out instead of letting it slide away.
						if !glassShell && !layout.ChatDocked && w.chatDockP <= 0 {
							minMainW = max(min(layout.ContentFloor, vpW)-cardHorizMargin, 0)
						}
						aiOpen := w.ai.IsOpen()
						if aiOpen && w.pluginUI != nil {
							w.pluginUI.closePanelLocal("", "")
						}
						pluginPanelOpen := !aiOpen && w.pluginUI != nil && w.pluginUI.hasOpenPanel()
						feedbackOpen := !aiOpen && !pluginPanelOpen && w.modals.IsFeedbackOpen()
						// One panel replacing another in the right dock hands the dock
						// over in place instead of closing and opening side by side.
						dockOwner := 0
						switch {
						case !layout.ChatDocked:
						case aiOpen:
							dockOwner = 1
						case pluginPanelOpen:
							dockOwner = 2
						case feedbackOpen:
							dockOwner = 3
						}
						dockHandoff := bui.DockHandoff{
							Active: dockOwner != 0 && w.chatDockOwner != 0 && dockOwner != w.chatDockOwner,
							From:   w.chatDockP,
						}
						// A closing panel keeps the dock until its exit finishes, so a
						// panel opened mid-exit takes it over instead of opening beside it.
						if dockOwner != 0 || w.chatDockP <= 0 {
							w.chatDockOwner = dockOwner
						}
						useWebView := activeSurf != nil && ((activeSurf.IsHTML && (!activeSurf.HTMLShowSource || !activeSurf.HasSource)) ||
							activeSurf.IsAudio || (activeSurf.IsPDF && !pdf.NativeSupported()) || activeSurf.IsPluginViewer() ||
							(activeSurf.UsesWebViewPreview() && w.Window() != nil && !w.Window().IsDestroyed() && !bui.IsProbeEnabled()))
						if !useWebView && activeStage == nil {
							bui.ClearWebViewHoles()
						}

						ui.Row(c.Key("workspace-panel-slot")).Grow(1).MinWidth(0).FillHeight().
							Padding(0, cardPadRight, cardPadBottom, cardLeft).Children(func() {
							cardElev := theme.ElevationCard
							if pal.Dark && pal.SkinRepaintsShell() {
								cardElev = theme.ElevationDialog
							}
							cardRad := theme.RadiusLG
							if glassShell {
								cardRad = theme.RadiusSlab
							}
							panelCard := bui.Elevate(
								ui.Row(c.Key("workspace-panel-card")).Fill().Radius(cardRad).Clip().
									Background(chrome.Card),
								cardElev,
							)
							if glassShell && theme.GlassUsesOpaqueSurface(c.Preferences()) {
								panelCard.Border(theme.GlassBorderWidth, pal.Glass(false).PaperBorder)
							}
							bui.Probe(panelCard, "workspace-panel-card")
							paperEdgeBG := chrome.Card
							panelCard.Children(func() {
								theme.WithSurface("paper", func() {
									paperPal := theme.Ocean()
									paperEdgeBG = paperPal.Paper
									paperTheme := paperPal.ToUITheme("")
									paperTheme.ScrollbarStyle = bui.StandardScrollbarStyle(paperPal)
									c.SetTheme(&paperTheme)
									mainCol := ui.Column(c.Key("stage-workspace")).Grow(1).MinWidth(minMainW).FillHeight().
										Background(paperPal.Paper)
									if !reveal.Active {
										mainCol.Transition(bui.SurfaceStageTransition())
									}
									editorHandlesTopClear := activeStage == nil && activeSurf == nil && displaySess != nil && !w.noteSourceActive(activeTab)
									var previewTop float32
									if glassShell && !editorHandlesTopClear {
										if activeStage == nil && !useWebView && (tbSurface == SurfaceImagePreview || (tbSurface == SurfaceSVG && !svgShowSource) || (activeSurf != nil && activeSurf.IsPDF)) {
											previewTop = theme.GlassTopOverlayClear
										} else {
											topClear := theme.GlassTopOverlayClear
											if c.Preferences().ReduceTransparency {
												topClear += theme.Space8
											}
											mainCol.Padding(topClear, 0, 0, 0)
										}
									}
									mainCol.Children(func() {
										if toast != nil && toast.Active && toast.NotePath == activeTab {
											toast.RenderBanner(
												c,
												effMainW,
												func() {
													w.bgSaveMu.Lock()
													defer w.bgSaveMu.Unlock()
													if sess := w.SessionFor(toast.NotePath); sess != nil && (sess.Dirty() || w.noteSourceDirty(toast.NotePath)) {
														w.setNotice(theme.Tr("笔记已有新编辑，无法撤回恢复", "The note has newer edits"))
														return
													}
													if err := files.CheckTextVersion(toast.NotePath, toast.RestoredFingerprint); err != nil {
														w.setNotice(err.Error())
														return
													}
													if err := w.writeNoteLocked(toast.NotePath, toast.UndoContent); err != nil {
														w.setNotice(err.Error())
														return
													}
													w.mu.Lock()
													w.historyToast = nil
													w.mu.Unlock()
												},
												func() {
													w.mu.Lock()
													w.historyToast = nil
													w.mu.Unlock()
													w.RequestRedraw()
												},
											)
										}

										noteArea := ui.Column(c.Key("workspace-note-area")).Grow(1).MinHeight(0).FillWidth()
										if reveal.Active {
											noteArea.Opacity(reveal.Opacity)
										}
										if (activeStage == nil || activeStage.FullWindow) && (activeSurf != nil || displaySess != nil) {
											// Clear UI-only OpenType features (ss06/ss07) so editor and code fonts
											// keep their native glyph and punctuation shapes.
											noteArea.FontFeatures()
										}
										noteArea.Children(func() {
											switch {
											case activeStage != nil && !activeStage.FullWindow:
												if w.pluginUI != nil {
													w.pluginUI.setEditorFocus(activeTab, false)
												}
												w.RenderPluginStage(c, paperPal)
											case activeSurf != nil:
												if w.pluginUI != nil {
													w.pluginUI.setEditorFocus(activeTab, false)
												}
												activeSurf.SetShortcutsAllowed(w.allowSurfaceShortcuts(c))
												if activeSurf.IsPluginViewer() {
													w.RenderPluginFileViewer(c, paperPal, activeSurf)
												} else if useWebView {
													w.RenderHTMLPreview(c, paperPal, activeSurf)
												} else {
													activeSurf.Render(
														c, previewTop, &tbProps,
														func(p string) {
															if mygo.App.IsReady() {
																mygo.Shell.ShowItemInFolder(p)
															}
														},
														w.openInDefaultApp,
													)
												}
											case activeSess != nil && w.noteSourceActive(activeTab):
												if w.pluginUI != nil {
													w.pluginUI.setEditorFocus(activeTab, false)
												}
												w.renderNoteSource(c, activeSess, &tbProps)
												w.syncCollabFrame(activeSess, activeTab)
											case activeSess != nil:
												activeSess.SetEdgeFloatInsets(edgeSafeL, edgeSafeR)
												activeSess.SetOutlineForceNarrow(!layout.ShowOutline || w.edgeFloat.LeftOpen())
												activeSess.SetOutlineViewMode(stSnap.OutlineView)
												activeSess.SetRenderMarkdownCodeBlocks(stSnap.RenderMarkdownCodeBlocks)
												activeSess.SetBackground(editor.BackgroundStyle{Backdrop: frameBackdrop})
												activeSess.SetBlockDecorators(w.blockDecoratorsForNote(activeTab))
												activeSess.SetBlockRenderers(w.Plugins().BlockRenderers())
												activeSess.SetMindMapConfig(w.nativeMindMapConfig())
												activeSess.SetMindMapTutorialSeenFunc(w.markMindMapTutorialSeen)
												activeSess.SetMindMapShortcutsSeenFunc(w.markMindMapShortcutsSeen)
												activeSess.SetMindMapExportThemeChangeFunc(w.setMindMapExportTheme)
												var mmToggleAI func()
												if aiEnabled {
													mmToggleAI = func() { w.ToggleAIPanel() }
												}
												activeSess.SetMindMapAIHost(editor.MindMapAIHost{
													AIOpen:            mindMapAIOpen,
													AIShortcut:        modals.EffectiveShortcut(stSnap, "toggle_ai"),
													OnToggleAI:        mmToggleAI,
													RightOverlayInset: mindMapAIRightInset,
													BlockEscape:       mindMapAIOpen && (w.ai.BlocksEscape() || w.mindMapAIHandle.FocusWithin(c)),
												})
												activeSess.SetNotifyFunc(w.notify)
												activeSess.SetInlineTitleEnabled(stSnap.ShowNoteTitleOn())
												activeSess.SetCanvasTopPad(0)
												activeSess.SetExternalFocus(w.sidebarUI.OwnsEditorYield(c))
												if w.sidebarUI.RenamingPath != "" && activeSess.HasInlineTitleDraft() {
													activeSess.CancelInlineTitleEdit()
												}
												activeSess.SetFindInCapsule(true)
												activeSess.Render(c, effMainW, activeSess.IsCollabReadOnly())
												tbProps.findOpen = activeSess.FindCapsuleOpen()
												tbProps.find = activeSess.TitlebarFind
												w.syncCollabFrame(activeSess, activeTab)
												if w.sidebarUI.RenamingPath != "" && activeSess.InlineTitleFocusEntered() {
													w.sidebarUI.CancelRename()
												}
												tbProps.TitleScrolledPast = activeSess.InlineTitleScrolledPast()
												if w.pluginUI != nil {
													w.pluginUI.setEditorFocus(activeTab, activeSess.HasFocus(c))
												}
												if aiEligible {
													w.syncAIEditorSelection(c, activeSess)
												}
												w.setLastRenderedSess(activeSess)
											case loadingNote:
												if w.pluginUI != nil {
													w.pluginUI.setEditorFocus(activeTab, false)
												}
												if heldSess != nil {
													heldSess.SetEdgeFloatInsets(edgeSafeL, edgeSafeR)
													heldSess.SetOutlineForceNarrow(!layout.ShowOutline || w.edgeFloat.LeftOpen())
													heldSess.SetOutlineViewMode(stSnap.OutlineView)
													heldSess.SetRenderMarkdownCodeBlocks(stSnap.RenderMarkdownCodeBlocks)
													heldSess.SetBackground(editor.BackgroundStyle{Backdrop: frameBackdrop})
													heldSess.SetInlineTitleEnabled(stSnap.ShowNoteTitleOn())
													heldSess.Render(c, effMainW, true)
													tbProps.TitleScrolledPast = heldSess.InlineTitleScrolledPast()
												} else {
													ui.Box(c.Key("workspace-note-loading")).Grow(1).FillWidth()
												}
											default:
												w.setLastRenderedSess(nil)
												if w.pluginUI != nil {
													w.pluginUI.setEditorFocus("", false)
												}
												allowGhostFocus := !inSettings && !w.modals.HasActiveModal() && !w.hasActivePluginModal() &&
													!w.HasCollabModalOpen() && w.sidebarUI.RenamingPath == "" && !layout.SidebarDrawer &&
													!w.edgeFloat.LeftOpen() && !w.edgeFloat.RightOpen()
												w.renderEmptyWorkspaceMascot(c, activeNB, len(entries) == 0, allowGhostFocus, effMainW, winBackdrop)
											}
										})
										renderPluginStatusStrip(c, w.Plugins(), w.activeSelectionText, w.ActiveNotePath, tbProps.OnDocumentScroll)
									})
									editorPaneRect = mainCol.Bounds()
									c.SetTheme(&uiTheme)
								})

								if glassShell {
									bui.GlassTopScrollEdge(c, "paper-top-scroll-edge", paperEdgeBG)
								} else {
									w.chatDockP = bui.DockPanelHandoff(c, "docked-ai-slot", layout.ChatDocked && aiOpen, layout.ChatWidth, true, exitedAIImmersive, dockHandoff, func() {
										if mindMapAIOpen {
											ui.Box(c.Key("ai-mindmap-fs-placeholder")).Width(layout.ChatWidth).FillHeight().Shrink(0)
											return
										}
										ui.Row(c.Key("ai-dock-morph")).FillHeight().Shrink(0).
											Transition(bui.AIDockMorphTransition()).Children(func() {
											bui.DockResizeHandle(c, "ai-panel-resize", layout.ChatWidth, layout.ChatMaxWidth, w.ai.SyncPanelWidth)
											w.ai.SetRenderWidth(layout.ChatWidth)
											w.ai.RenderPanel(c)
										})
									})
									if w.pluginUI != nil {
										w.chatDockP = max(w.chatDockP, w.pluginUI.renderDockedPanel(c, layout.ChatDocked && pluginPanelOpen, layout, 0, dockHandoff, nil))
									}
									w.chatDockP = max(w.chatDockP, w.renderFeedbackDock(c, layout.ChatDocked && feedbackOpen, layout, 0, dockHandoff, nil))
								}
							})
						})

						// In Liquid Glass mode, docked AI and plugin panels float as independent
						// 18px glass slabs beside the solid paper card.
						if glassShell {
							w.chatDockP = bui.DockPanelGapHandoff(c, "docked-ai-slot", layout.ChatDocked && aiOpen, layout.ChatWidth, dockGap, true, exitedAIImmersive, dockHandoff, func() {
								if mindMapAIOpen {
									ui.Box(c.Key("ai-mindmap-fs-placeholder")).Width(layout.ChatWidth).FillHeight().Shrink(0)
									return
								}
								bui.DockResizeHandle(c, "ai-panel-resize", layout.ChatWidth, layout.ChatMaxWidth, w.ai.SyncPanelWidth)
								aiSlab := bui.GlassSlabSurface(
									ui.Column(c.Key("ai-glass-slab")).Width(layout.ChatWidth).FillHeight().Shrink(0).
										Transition(bui.AIDockMorphTransition()),
									glassActive,
								)
								aiSlab.Children(func() {
									w.ai.SetRenderWidth(layout.ChatWidth)
									w.ai.RenderPanel(c)
								})
							})
							if w.pluginUI != nil {
								pluginP := w.pluginUI.renderDockedPanel(c, layout.ChatDocked && pluginPanelOpen, layout, dockGap, dockHandoff,
									func(el ui.Element) ui.Element { return bui.GlassSlabSurface(el, glassActive) })
								w.chatDockP = max(w.chatDockP, pluginP)
							}
							feedbackP := w.renderFeedbackDock(c, layout.ChatDocked && feedbackOpen, layout, dockGap, dockHandoff,
								func(el ui.Element) ui.Element { return bui.GlassSlabSurface(el, glassActive) })
							w.chatDockP = max(w.chatDockP, feedbackP)
						}
					}
					if glassShell {
						// The outgoing header stays in shell coordinates even if the
						// settings sidebar and the notebook sidebar differ in width.
						tbProps.dockLeft = tbProps.sidebarReveal * (layout.SidebarWidth + dockGap)
						if !inSettings {
							tbProps.dockRight = w.chatDockP * (layout.ChatWidth + dockGap)
						}
						RenderGlassTitlebarOverlay(c, tbProps)
					}
				})
			}

			// Scheme A Edge-Summoned Floating Sidebar / AI Cards & Colored Edge Hot-Zones.
			w.edgeFloat.RenderBodyOverlays(
				c, body, w, vpW, inSettings, canEdgeLeft, canEdgeRight,
				stSnap, activeNB, notebooks, entries, activeTab, activeSess, fileIcons,
			)

			// Floating Sidebar Card when narrow and explicitly toggled open via button / Alt+B (unified with Scheme A card).
			if layout.SidebarDrawer && !aiImmersive {
				drawerTop, drawerInset := float32(0), theme.EdgeFloatInset
				if glassShell {
					drawerTop, drawerInset = glassDrawerTop, 0 // workspace body already has the outer pad
				}
				c.Key("sidebar-drawer-scrim")
				scrim := ui.Box(c).Absolute().Left(0).Top(drawerTop).Right(0).Bottom(0).
					Background(ui.Transparent)
				bui.Probe(scrim, "sidebar-drawer-scrim")
				if scrim.Clicked() {
					w.ToggleSidebar(vpW)
				}
				drawerW := min(ClampSidebarWidth(w.sidebarWidth), max(vpW-40, SidebarMinW))
				c.Key("sidebar-drawer-panel")
				drawerBox := ui.Row(c).Absolute().
					Left(drawerInset).Top(drawerTop).Bottom(drawerInset).
					Width(drawerW)
				if inSettings {
					drawerBox.TransformOrigin(0.10, 0).Transition(bui.SettingsDrawerGenieTransition())
				} else {
					drawerBox.Transition(bui.EdgeFloatCardTransition(false))
				}
				var drawer ui.Element
				if glassShell {
					drawer = bui.FloatingSurface(drawerBox, bui.FloatingDrawer)
					bui.Probe(drawer, "sidebar-drawer-panel")
				} else {
					drawerBox.Radius(theme.RadiusLG).Clip().Background(pal.Sidebar)
					drawer = bui.Elevate(drawerBox, theme.ElevationDrawer)
				}
				drawer.Children(func() {
					if inSettings {
						w.modals.RenderSettingsSidebar(c, true, func() {
							w.mu.Lock()
							w.sidebarPinned = false
							w.mu.Unlock()
							w.triggerSidebarExpandCue()
						})
					} else {
						w.renderSidebarColumn(c, stSnap, activeNB, notebooks, entries, activeTab, true, nil, nil, fileIcons, reveal)
					}
				})
				renderEdgeHotZone(
					c,
					"edge-hotzone-left",
					false,
					theme.Tr("收起侧栏", "Collapse sidebar"),
					func() {
						w.ToggleSidebar(vpW)
					},
				)
			}
		})

		if solidHeader.Valid() {
			tbProps.dockLeft = layout.SidebarWidth
			solidHeader.Children(func() { RenderTitlebar(c, tbProps) })
		}

		// 2.9. Chrome menus (titlebar, sidebar) above editor floating toolbars.
		// If the icon picker was opened from the titlebar while the sidebar is hidden,
		// render its overlay directly so clicking the titlebar notebook icon still works.
		if !w.sidebarPopupsQueued && !inSettings && !aiImmersive && w.sidebarUI != nil && w.sidebarUI.IconPickerOpen {
			w.deferChromePopup(func() {
				renderSidebarPopups(c, SidebarProps{
					State:          w.sidebarUI,
					ActiveNotebook: activeNB,
					FileIcons:      fileIcons.files,
					NotebookIcons:  fileIcons.notebooks,
					FileIconPack:   fileIcons.pack,
					OnSetFileIcon:  w.onSetSidebarFileIcon,
				})
			})
		}
		// Find bars belong to the note, so chrome menus and modals (global search) cover them.
		if !aiImmersive && !inSettings {
			anchor := resolveEditorCornerDockAnchor(c, editorPaneRect, tbProps)
			underlay := anchor
			if !glassShell && tbProps.findOpen {
				// Replace follows the window-wide field even with a right panel.
				// Toasts below still belong to the editor pane.
				underlay.Right = max(theme.Space8, solidTitlebarTrailing(bui.TitleBar(c).Right))
				underlay.Top, underlay.Snap = TitlebarHeight+bui.TitlebarReplaceTop(), true
			}
			bui.SetCornerDockAnchor(c, bui.CornerDockEditor, underlay)
			bui.RenderCornerDockUnderlay(c, bui.CornerDockEditor)
			bui.SetCornerDockAnchor(c, bui.CornerDockEditor, anchor)
		}
		w.flushChromePopups()

		if mindMapAIOpen {
			w.renderMindMapFullscreenAIPanel(c, stSnap, mindMapAIPanelW, mindMapAIMaxW, mindMapAITop)
		}

		// 3. Modal Overlays (Search, About, Performance, Updater, Collab).
		w.modals.RenderModals(c)
		w.renderCollabOverlay(c, activeTab, tbSurface == SurfaceNote, !inSettings && !aiImmersive && (tbSurface == SurfaceNote || w.hasAnyActiveCollab()))
		dockID := bui.CornerDockEditor
		switch {
		case aiImmersive:
			dockID = bui.CornerDockWindow
			bui.SetCornerDockAnchor(c, bui.CornerDockWindow, resolveWindowCornerDockAnchor(c, windowStageAIImmersive, tbProps))
		case inSettings:
			dockID = bui.CornerDockWindow
			bui.SetCornerDockAnchor(c, bui.CornerDockWindow, resolveWindowCornerDockAnchor(c, windowStageSettings, tbProps))
		}
		w.renderPluginOverlays(c, dockID)
		if w.mindMapIntro != nil && !inSettings && !aiImmersive && activeStage == nil &&
			w.allowSurfaceShortcuts(c) && !bui.HasFullWindow(c) {
			w.registerMindMapIntro(c)
		}
		bui.RenderCornerDocks(c)

		// 4. Visual Smoke HUD (click ripple + step banner when smoke mode is enabled).
		bui.RenderSmokeHUD(c)
	})
	if glassActive {
		c.Root().Background(ui.Transparent)
	}
}

func (w *Workspace) deferChromePopup(fn func()) {
	w.chromePopups = append(w.chromePopups, fn)
}

func (w *Workspace) flushChromePopups() {
	pending := w.chromePopups
	w.chromePopups = w.chromePopups[:0]
	for _, fn := range pending {
		fn()
	}
	clear(pending)
}

func (w *Workspace) hasActivePluginModal() bool {
	if w.palette.IsOpen() {
		return true
	}
	if w.pluginsUI != nil && w.pluginsUI.HasPermissionModal() {
		return true
	}
	return w.pluginUI != nil && w.pluginUI.hasDialog()
}

func (w *Workspace) activeSelectionText() string {
	if w.noteSourceActive(w.ActiveNotePath()) || w.ActiveSurface() != nil {
		if t, err := w.pluginFileTarget(); err == nil {
			sel, _ := t.selection()
			return sel.Text
		}
		return ""
	}
	if sess := w.ActiveSession(); sess != nil && sess.IsMarkdownNote() && !sess.HasMindMapFullscreen() {
		return sess.SelectedMarkdownForPlugin()
	}
	return ""
}

func (w *Workspace) activeBackdropSpec(windowOnly bool) *editor.BackdropSpec {
	sup := w.Plugins()
	if sup == nil {
		return nil
	}
	bd, ok := sup.ActiveBackdrop()
	if !ok {
		return nil
	}
	if windowOnly && bd.Scope != "window" {
		return nil
	}
	return &editor.BackdropSpec{
		FillPaths:   bd.Icon.FillPaths,
		StrokePaths: bd.Icon.StrokePaths,
		AccentPaths: bd.Icon.AccentPaths,
		Pattern:     bd.Pattern,
		Density:     bd.Density,
		Contrast:    bd.Contrast,
		Scope:       bd.Scope,
		Opacity:     bd.Opacity,
		Tint:        bd.Tint,
		DarkGlow:    bd.DarkGlow,
	}
}

func (w *Workspace) nativeMindMapConfig() mindmap.Config {
	cfg := mindmap.DefaultConfig()
	cfg.Enabled = true
	st := w.State()
	cfg.TutorialSeen = st.MindMapTutorialSeen
	cfg.ShortcutsSeen = st.MindMapShortcutsSeen
	cfg.InitialExportTheme = st.MindMapExportTheme
	return cfg
}

func (w *Workspace) setMindMapExportTheme(themeName string) {
	themeName = strings.TrimSpace(themeName)
	w.mu.Lock()
	if w.state.MindMapExportTheme == themeName {
		w.mu.Unlock()
		return
	}
	w.state.MindMapExportTheme = themeName
	w.mu.Unlock()
	w.updateStateAsync(func(s *model.AppState) {
		s.MindMapExportTheme = themeName
	})
}

func (w *Workspace) markMindMapTutorialSeen() {
	w.mu.Lock()
	w.state.MindMapTutorialSeen = true
	w.mu.Unlock()
	w.updateStateAsync(func(s *model.AppState) {
		s.MindMapTutorialSeen = true
	})
}

func (w *Workspace) markMindMapShortcutsSeen() {
	w.mu.Lock()
	w.state.MindMapShortcutsSeen = true
	w.mu.Unlock()
	w.updateStateAsync(func(s *model.AppState) {
		s.MindMapShortcutsSeen = true
	})
}

func (w *Workspace) pluginSidebarFileBadges(activeNB string) map[string][]plugins.ResolvedFileBadge {
	sup := w.Plugins()
	if sup == nil || activeNB == "" {
		return nil
	}
	return sup.FileBadgesForNotebook(activeNB)
}

type workspaceFileIcons struct {
	pack             *plugins.ResolvedFileIconPack
	files, notebooks map[string]plugins.ResolvedFileIcon
}

func (w *Workspace) pluginNotebookIcons(notebooks []string, activeNB string) map[string]plugins.ResolvedFileIcon {
	sup := w.Plugins()
	if sup == nil {
		return nil
	}
	list := notebooks
	if activeNB != "" && !slices.Contains(list, activeNB) {
		list = append(append([]string(nil), list...), activeNB)
	}
	if len(list) == 0 {
		return nil
	}
	return sup.NotebookIcons(list)
}

func (w *Workspace) onSetSidebarFileIcon(pluginID, notebookRoot, relPath, iconID, tint string) {
	sup := w.Plugins()
	targetNB := notebookRoot
	if targetNB == "" {
		targetNB = w.ActiveNotebook()
	}
	if sup == nil || targetNB == "" {
		return
	}
	if err := sup.SetFileIconDirect(pluginID, targetNB, relPath, iconID, tint); err != nil {
		files.LogWarnf("set sidebar file icon failed: plugin=%s nb=%s rel=%s icon=%s err=%v", pluginID, targetNB, relPath, iconID, err)
		return
	}
	w.RequestRedraw()
}

func (w *Workspace) applyPluginMenuShortcuts(items []plugins.ResolvedMenuItem) []plugins.ResolvedMenuItem {
	if len(items) == 0 {
		return items
	}
	st := w.State()
	for i := range items {
		if items[i].Command != "" {
			items[i].Shortcut = modals.EffectivePluginCommandShortcut(st, items[i].PluginID, items[i].Command, items[i].Shortcut)
		}
	}
	return items
}

func (w *Workspace) pluginSidebarMenuItems() []plugins.ResolvedMenuItem {
	sup := w.Plugins()
	if sup == nil {
		return nil
	}
	return w.applyPluginMenuShortcuts(sup.SidebarMenuItems())
}

func (w *Workspace) onPluginSidebarMenuItem(it plugins.ResolvedMenuItem, targetPath string, isDir bool) {
	sup := w.Plugins()
	if sup == nil || it.Command == "" || targetPath == "" {
		return
	}
	rel := notebookRel(sup.NotebookRoot(), targetPath)
	if rel == "" {
		return
	}
	cc := plugins.CommandContext{File: targetPath, Source: "sidebar_menu"}
	if isDir {
		cc.Folder = rel
	} else {
		cc.Note = rel
	}
	sup.RunCommandAsync(it.PluginID, it.Command, cc)
}

func (w *Workspace) renderPluginSidebarSections(c *ui.Context) {
	if w.pluginsUI != nil {
		w.pluginsUI.RenderSidebarSections(c)
	}
}

func (w *Workspace) pluginTitlebarButtons() []plugins.ResolvedTitlebarButton {
	sup := w.Plugins()
	if sup == nil {
		return nil
	}
	buttons := sup.TitlebarButtons()
	if w.pluginUI != nil {
		for i := range buttons {
			if buttons[i].Panel != "" && w.pluginUI.isPanelActive(buttons[i].PluginID, buttons[i].Panel) {
				buttons[i].Active = true
			}
		}
	}
	return buttons
}

func (w *Workspace) onPluginTitlebarButton(b plugins.ResolvedTitlebarButton) {
	if b.Panel != "" {
		if w.pluginUI != nil {
			w.pluginUI.togglePanelLocal(b.PluginID, b.Panel)
		}
		return
	}
	if b.Command != "" {
		if sup := w.Plugins(); sup != nil {
			sup.RunCommandAsync(b.PluginID, b.Command, plugins.CommandContext{
				Note:      sup.ActiveNoteRel(),
				File:      w.ActiveNotePath(),
				Selection: w.activeSelectionText(),
				Source:    "titlebar",
			})
		}
	}
}

func (w *Workspace) pluginPageMenuItems() []plugins.ResolvedMenuItem {
	sup := w.Plugins()
	if sup == nil {
		return nil
	}
	return w.applyPluginMenuShortcuts(sup.PageMenuItems())
}

func (w *Workspace) onPluginPageMenuItem(it plugins.ResolvedMenuItem) {
	sup := w.Plugins()
	if sup == nil || it.Command == "" {
		return
	}
	sup.RunCommandAsync(it.PluginID, it.Command, plugins.CommandContext{
		Note:      sup.ActiveNoteRel(),
		File:      w.ActiveNotePath(),
		Selection: w.activeSelectionText(),
		Source:    "page_menu",
	})
}

func (w *Workspace) pluginTabMenuItems() []plugins.ResolvedMenuItem {
	sup := w.Plugins()
	if sup == nil {
		return nil
	}
	return w.applyPluginMenuShortcuts(sup.TabMenuItems())
}

// onPluginTabMenuItem runs a tab_menu command against the right-clicked tab,
// which may be a file outside the current notebook.
func (w *Workspace) onPluginTabMenuItem(it plugins.ResolvedMenuItem, path string) {
	sup := w.Plugins()
	if sup == nil || it.Command == "" || path == "" {
		return
	}
	sup.RunCommandAsync(it.PluginID, it.Command, plugins.CommandContext{
		Note:   notebookRel(sup.NotebookRoot(), path),
		File:   path,
		Source: "tab_menu",
	})
}

// notebookRel returns path relative to root in slash form, or "" when path is
// not inside root.
func notebookRel(root, path string) string {
	if root == "" || path == "" {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return ""
	}
	rel = filepath.ToSlash(rel)
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
		return ""
	}
	return rel
}

type windowCornerStage uint8

const (
	windowStageExport windowCornerStage = iota
	windowStagePageHistory
	windowStagePluginFullWindow
	windowStageAIImmersive
	windowStageSettings
	windowStageOnboarding
)

func resolveWindowCornerDockAnchor(c *ui.Context, stage windowCornerStage, tbProps TitlebarProps) bui.CornerDockAnchor {
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		hasToolbar := hasWindowTopRightControls(c)
		switch stage {
		case windowStageAIImmersive:
			hasToolbar = true
		case windowStageSettings:
			hasToolbar = hasToolbar || glassTitlebarHasRightCapsule(tbProps)
		}
		top := theme.GlassShellPad + bui.CornerDockTopOffset(hasToolbar)
		if stage == windowStagePageHistory {
			top = theme.GlassShellPad + theme.GlassTitlebarHeight + theme.Space8
		}
		return bui.CornerDockAnchor{
			Top:   top,
			Right: 2 * theme.GlassShellPad,
		}
	}

	right := theme.Space16
	if trailing := theme.TitleBarActionTrailing(); trailing > 0 {
		right = trailing
	}
	top := theme.TitleBarHeight + theme.Space12
	if stage != windowStageSettings {
		top += theme.GlassShellPad
		right += theme.GlassShellPad
	}
	if stage == windowStagePluginFullWindow && !hasWindowTopRightControls(c) {
		top = theme.Space12
	}
	return bui.CornerDockAnchor{
		Top:   top,
		Right: right,
	}
}

func resolveEditorCornerDockAnchor(c *ui.Context, paneRect ui.Rect, tbProps TitlebarProps) bui.CornerDockAnchor {
	winW, winH := c.Size()
	if winW <= 0 {
		winW = 1100
	}
	if winH <= 0 {
		winH = 720
	}
	glassShell := theme.GlassShellEnabled()
	vp := paneRect
	if vp.W <= 0 || vp.H <= 0 {
		topY := theme.TitleBarHeight
		if glassShell {
			topY = theme.GlassShellPad
		}
		vp = ui.Rect{X: 0, Y: topY, W: winW, H: max(winH-topY, 0)}
	}
	topOffset := bui.CornerDockTopOffset(glassTitlebarHasRightCapsule(tbProps) || hasWindowTopRightControls(c))
	minTop := vp.Y + theme.Space8
	maxTop := max(vp.Y+vp.H-bui.FindBarHeight(false)-theme.Space6, minTop)
	top := min(max(vp.Y+topOffset, minTop), maxTop)
	insetRight := float32(20)
	if glassShell || (vp.W > 0 && vp.W < 420) {
		insetRight = theme.Space8
	}
	right := max(winW-(vp.X+vp.W), 0) + insetRight
	if glassShell {
		// paneRect is last frame's: keep clear of a right panel docking in now.
		right = max(right, tbProps.dockRight+insetRight)
	}
	return bui.CornerDockAnchor{
		Top:      top,
		Right:    right,
		MaxWidth: max(vp.W-2*insetRight, 0),
	}
}

func (w *Workspace) renderPluginOverlays(c *ui.Context, dockID string) {
	if w.pluginsUI != nil {
		w.pluginsUI.RenderPermissionModal(c)
	}
	if w.pluginUI != nil {
		w.pluginUI.renderDialog(c)
		w.pluginUI.renderToast(c, dockID)
	}
	if w.palette.IsOpen() {
		var items []PaletteItem
		if sup := w.Plugins(); sup != nil {
			st := w.State()
			for _, cmd := range sup.Commands() {
				var ic *plugins.DuoIconSpec
				if len(cmd.Icon.StrokePaths) > 0 {
					cp := cmd.Icon
					ic = &cp
				}
				items = append(items, PaletteItem{
					ID:       cmd.PluginID + "/" + cmd.ID,
					Title:    cmd.Title,
					Subtitle: cmd.PluginName,
					Shortcut: modals.EffectivePluginCommandShortcut(st, cmd.PluginID, cmd.ID, cmd.Shortcut),
					Icon:     ic,
				})
			}
		}
		w.palette.Render(c, items, func(chosen PaletteItem) {
			files.LogActionf("command %s", chosen.ID)
			sup := w.Plugins()
			if sup == nil {
				return
			}
			pluginID, cmdID, ok := strings.Cut(chosen.ID, "/")
			if !ok {
				return
			}
			sup.RunCommandAsync(pluginID, cmdID, plugins.CommandContext{
				Note:      sup.ActiveNoteRel(),
				File:      w.ActiveNotePath(),
				Selection: w.activeSelectionText(),
				Source:    "palette",
			})
		})
	}
}

func (w *Workspace) renderSidebarColumn(
	c *ui.Context,
	stSnap model.AppState,
	activeNB string,
	notebooks []string,
	entries []model.FileEntry,
	activeNote string,
	isDrawer bool,
	renderGlassTop func(),
	renderGlassBrand func(),
	fileIcons workspaceFileIcons,
	reveal startupRevealFrame,
) {
	hideNonMD := true
	if stSnap.HideNonMarkdownFiles != nil {
		hideNonMD = *stSnap.HideNonMarkdownFiles
	}
	hideAssets := true
	if stSnap.HideAssetsFolder != nil {
		hideAssets = *stSnap.HideAssetsFolder
	}
	w.sidebarPopupsQueued = true
	var pauseScene bool
	if theme.Ocean().SidebarArt().Scene != "" {
		if sess := w.ActiveSession(); sess != nil {
			pauseScene = sess.IsScrollingForHover(c.Now())
		}
	}
	var startCollab func(string)
	var startCollabFolder func(string)
	if w.collaborationEnabled() {
		startCollab = w.startCollabForNote
		startCollabFolder = w.startCollabForFolder
	}
	RenderSidebar(c, SidebarProps{
		DeferPopups:      w.deferChromePopup,
		State:            w.sidebarUI,
		Width:            &w.sidebarWidth,
		MaxWidth:         w.sidebarMaxWidth(),
		FloatingCard:     isDrawer,
		Glass:            stSnap.WindowGlassOn(),
		RenderGlassTop:   renderGlassTop,
		RenderGlassBrand: renderGlassBrand,
		BrandDeco:        stSnap.BrandDeco,
		PauseDecoration:  pauseScene || reveal.Active,
		StartupReveal:    reveal.Active,
		RevealOpacity:    reveal.Opacity,
		OnWidthChanged: func(nw float32) {
			w.scheduleSaveSidebarWidth(ClampSidebarWidth(nw))
		},
		ActiveNotebook:         activeNB,
		TemporaryNotebook:      w.IsTemporaryNotebook(),
		Notebooks:              notebooks,
		Entries:                entries,
		ActiveNote:             activeNote,
		CollabState:            w.collabBadgeForPath,
		CollabDirState:         w.collabBadgeForDir,
		CollabDirCount:         w.collabCountUnderDir,
		CollabPeers:            w.collabPeersForPath,
		CollabFolderActive:     w.collabFolderActive,
		CollabFolderCanCopy:    w.collabFolderCanCopyLink,
		CollabCanCopyLink:      w.collabCanCopyLink,
		CollabIsGuest:          w.collabIsGuest,
		OnStartCollab:          startCollab,
		OnCopyCollabLink:       w.copyCollabLinkForNote,
		OnStopCollab:           w.stopCollabForNote,
		OnStartCollabFolder:    startCollabFolder,
		OnCopyCollabFolderLink: w.copyCollabLinkForFolder,
		OnStopCollabFolder:     w.stopCollabUnderDir,
		SettingsOpen:           w.modals.IsSettingsOpen(),
		SearchOpen:             w.modals.IsSearchOpen(),
		SortMode:               stSnap.TreeSort,
		HideNonMarkdown:        hideNonMD,
		HideAssets:             hideAssets,
		ShowHiddenFiles:        stSnap.ShowHiddenFiles,
		ShortcutSearch:         modals.EffectiveShortcut(stSnap, "search"),
		ShortcutNewFolder:      "cmd-shift-n",
		ShortcutNewNote:        modals.EffectiveShortcut(stSnap, "new_note"),
		OnOpenSearch: func() {
			if isDrawer {
				w.mu.Lock()
				w.sidebarPinned = false
				w.mu.Unlock()
			}
			w.modals.OpenSearch(false)
		},
		OnSetSortMode: func(mode model.TreeSortMode) {
			if w.modals.OnStateChanged != nil {
				w.modals.OnStateChanged(func(s *model.AppState) {
					s.TreeSort = mode
				})
			}
		},
		OnToggleShowNonMD: func() {
			if w.modals.OnStateChanged != nil {
				w.modals.OnStateChanged(func(s *model.AppState) {
					cur := true
					if s.HideNonMarkdownFiles != nil {
						cur = *s.HideNonMarkdownFiles
					}
					next := !cur
					s.HideNonMarkdownFiles = &next
				})
			}
		},
		OnToggleShowHiddenFiles: func() {
			if w.modals.OnStateChanged != nil {
				w.modals.OnStateChanged(func(s *model.AppState) {
					s.ShowHiddenFiles = !s.ShowHiddenFiles
				})
			}
		},
		OnToggleShowAssets: func() {
			if w.modals.OnStateChanged != nil {
				w.modals.OnStateChanged(func(s *model.AppState) {
					cur := true
					if s.HideAssetsFolder != nil {
						cur = *s.HideAssetsFolder
					}
					next := !cur
					s.HideAssetsFolder = &next
				})
			}
		},
		OnNewFolder: func() {
			_, _ = w.CreateNewFolder()
		},
		OnNewFolderIn: func(dir string) {
			_, _ = w.CreateNewFolderIn(dir)
		},
		OnNewNote: func() {
			_, _ = w.CreateNewNote()
		},
		OnNewNoteIn: func(dir string) {
			_, _ = w.CreateNewNoteIn(dir)
		},
		OnOpenNote: func(path string, inNewTab bool) {
			if isDrawer {
				w.mu.Lock()
				w.sidebarPinned = false
				w.mu.Unlock()
			}
			_ = w.openNoteInternal(path, inNewTab, true, 0)
		},
		OnPrefetchNote:     w.PrefetchNote,
		OnOpenInDefaultApp: w.openInDefaultApp,
		OnOpenNotesInNewTabs: func(paths []string) {
			if isDrawer {
				w.mu.Lock()
				w.sidebarPinned = false
				w.mu.Unlock()
			}
			w.OpenNotesInNewTabs(paths)
		},
		OnRenameItem: w.finishSidebarRename,
		OnMoveItem: func(srcPath, dstDir string) {
			_, _ = w.MoveWorkspaceItem(srcPath, dstDir)
		},
		OnMoveItems: func(srcPaths []string, dstDir string) {
			_, _ = w.MoveWorkspaceItems(srcPaths, dstDir)
		},
		OnCopyItems: func(srcPaths []string, dstDir string) {
			_, _ = w.CopyWorkspaceItems(srcPaths, dstDir)
		},
		OnDuplicateItems: func(srcPaths []string) {
			_, _ = w.DuplicateWorkspaceItems(srcPaths)
		},
		OnPlaceItems:       w.PlaceItems,
		OnReorderNotebooks: w.ReorderNotebooks,
		OnTrashItem: func(path string) {
			_ = w.TrashWorkspaceItem(path)
		},
		OnTrashItems: func(paths []string) {
			_ = w.TrashWorkspaceItems(paths)
		},
		OnUndoTrash: w.UndoLastTrashShortcut,
		OnNotify: func(msg string) {
			w.notify(msg, "info")
		},
		OnRevealItem: func(path string) {
			if mygo.App.IsReady() {
				mygo.Shell.ShowItemInFolder(path)
			}
		},
		OnSwitchNotebook: func(root string) {
			_ = w.SetNotebook(root)
		},
		OnForgetNotebook: w.ForgetNotebook,
		OnChooseNotebook: w.ChooseNotebookDialog,
		OnPromoteTemporary: func() {
			if err := w.PromoteTemporaryNotebook(); err != nil {
				w.setNotice(theme.Tr("保存临时文件夹失败", "Failed to save temporary folder"))
			}
		},
		OnDropFiles: func() func([]string) {
			if w.acceptsWorkspaceFileDrop() {
				return w.handleSidebarFileDrop
			}
			return nil
		}(),
		RequestRedraw: w.RequestRedraw,
		OnOpenSettings: func() {
			w.OpenSettings("appearance")
		},
		FileBadges:           w.pluginSidebarFileBadges(activeNB),
		FileIcons:            fileIcons.files,
		NotebookIcons:        fileIcons.notebooks,
		FileIconPack:         fileIcons.pack,
		OnSetFileIcon:        w.onSetSidebarFileIcon,
		PluginContextMenu:    w.pluginSidebarMenuItems(),
		OnPluginContextMenu:  w.onPluginSidebarMenuItem,
		RenderPluginSections: w.renderPluginSidebarSections,
	})
}

// Updater returns the application update service.
func (w *Workspace) Updater() *updater.Service {
	return w.updater
}

func effectivePinnedTitlebarTools(pinned, unpinned []string, collabEnabled bool) []string {
	if !collabEnabled || slices.Contains(pinned, toolCollab) || slices.Contains(unpinned, toolCollab) {
		return pinned
	}
	out := make([]string, 0, len(pinned)+1)
	out = append(out, pinned...)
	out = append(out, toolCollab)
	return out
}

func (w *Workspace) unpinAllTitlebarTools() bool {
	buttons := w.pluginTitlebarButtons()
	keepCollab := w.hasAnyActiveCollab()
	collabEnabled := w.collaborationEnabled()
	next, err := w.updateStateSync(func(s *model.AppState) {
		if keepCollab && slices.Contains(effectivePinnedTitlebarTools(s.PinnedTitlebarTools, s.UnpinnedTitlebarTools, collabEnabled), toolCollab) {
			s.PinnedTitlebarTools = []string{toolCollab}
			s.UnpinnedTitlebarTools = removeSlotFromList(s.UnpinnedTitlebarTools, toolCollab)
		} else {
			s.PinnedTitlebarTools = nil
			if collabEnabled && !slices.Contains(s.UnpinnedTitlebarTools, toolCollab) {
				s.UnpinnedTitlebarTools = append(s.UnpinnedTitlebarTools, toolCollab)
			}
		}
		pinned, rest, _ := partitionPluginButtons(buttons, s.PinnedPluginButtons, s.UnpinnedPluginButtons)
		live := make(map[string]bool, len(buttons))
		ids := make([]string, 0, len(buttons))
		for _, b := range append(pinned, rest...) {
			id := pluginButtonSlotID(b)
			live[id] = true
			ids = append(ids, id)
		}
		s.PinnedPluginButtons = cleanSlotList(s.PinnedPluginButtons, live)
		s.UnpinnedPluginButtons = append(ids, cleanSlotList(s.UnpinnedPluginButtons, live)...)
	})
	if err != nil {
		w.notify(theme.Tr("保存固定设置失败", "Failed to save pinned tools"), "error")
		return false
	}
	w.mu.Lock()
	w.state.PinnedTitlebarTools = next.PinnedTitlebarTools
	w.state.UnpinnedTitlebarTools = next.UnpinnedTitlebarTools
	w.state.PinnedPluginButtons, w.state.UnpinnedPluginButtons = next.PinnedPluginButtons, next.UnpinnedPluginButtons
	w.mu.Unlock()
	w.RequestRedraw()
	return true
}

func (w *Workspace) setPinnedTitlebarTools(ids []string) bool {
	keepCollab := w.hasAnyActiveCollab()
	collabEnabled := w.collaborationEnabled()
	next, err := w.updateStateSync(func(s *model.AppState) {
		updated := append([]string(nil), ids...)
		if keepCollab && slices.Contains(effectivePinnedTitlebarTools(s.PinnedTitlebarTools, s.UnpinnedTitlebarTools, collabEnabled), toolCollab) && !slices.Contains(updated, toolCollab) {
			updated = append([]string{toolCollab}, updated...)
		}
		s.PinnedTitlebarTools = updated
		if slices.Contains(updated, toolCollab) {
			s.UnpinnedTitlebarTools = removeSlotFromList(s.UnpinnedTitlebarTools, toolCollab)
		} else if collabEnabled && !slices.Contains(s.UnpinnedTitlebarTools, toolCollab) {
			s.UnpinnedTitlebarTools = append(s.UnpinnedTitlebarTools, toolCollab)
		}
	})
	if err != nil {
		files.LogWarnf("save pinned titlebar tools: %v", err)
		w.notify(theme.Tr("保存固定设置失败", "Failed to save pinned tools"), "error")
		return false
	}
	w.mu.Lock()
	w.state.PinnedTitlebarTools = next.PinnedTitlebarTools
	w.state.UnpinnedTitlebarTools = next.UnpinnedTitlebarTools
	w.mu.Unlock()
	w.RequestRedraw()
	return true
}

func (w *Workspace) togglePinnedPluginButton(slotID string) bool {
	slotID = strings.TrimSpace(slotID)
	if slotID == "" {
		return false
	}
	buttons := w.pluginTitlebarButtons()
	next, err := w.updateStateSync(func(s *model.AppState) {
		s.PinnedPluginButtons, s.UnpinnedPluginButtons = TogglePinnedPluginSlot(s.PinnedPluginButtons, s.UnpinnedPluginButtons, buttons, slotID)
	})
	if err != nil {
		files.LogWarnf("pinned plugin buttons save failed: %v", err)
		msg := theme.Tr("保存固定设置失败", "Failed to save pinned tools")
		w.notify(msg, "error")
		w.RequestRedraw()
		return false
	}
	w.mu.Lock()
	w.state.PinnedPluginButtons = next.PinnedPluginButtons
	w.state.UnpinnedPluginButtons = next.UnpinnedPluginButtons
	w.mu.Unlock()
	w.RequestRedraw()
	return true
}

func (w *Workspace) reorderPluginTitlebarButton(slotID, targetSlotID string, after, targetPinned bool) bool {
	slotID = strings.TrimSpace(slotID)
	targetSlotID = strings.TrimSpace(targetSlotID)
	if slotID == "" {
		return false
	}
	buttons := w.pluginTitlebarButtons()
	next, err := w.updateStateSync(func(s *model.AppState) {
		s.PinnedPluginButtons, s.UnpinnedPluginButtons = ReorderPluginSlot(s.PinnedPluginButtons, s.UnpinnedPluginButtons, buttons, slotID, targetSlotID, after, targetPinned)
	})
	if err != nil {
		files.LogWarnf("reorder plugin titlebar buttons save failed: %v", err)
		msg := theme.Tr("保存拓展排序失败", "Failed to save extension order")
		w.notify(msg, "error")
		w.RequestRedraw()
		return false
	}
	w.mu.Lock()
	w.state.PinnedPluginButtons = next.PinnedPluginButtons
	w.state.UnpinnedPluginButtons = next.UnpinnedPluginButtons
	w.mu.Unlock()
	w.RequestRedraw()
	return true
}

func (w *Workspace) setPluginToolbarPosition(pos string) bool {
	switch pos {
	case model.PluginToolbarBeforeBuiltin, model.PluginToolbarAfterAI, model.PluginToolbarLeftRail:
	default:
		pos = ""
	}
	next, err := w.updateStateSync(func(s *model.AppState) {
		s.PluginToolbarPosition = pos
	})
	if err != nil {
		files.LogWarnf("plugin toolbar position save failed: %v", err)
		msg := theme.Tr("保存工具栏位置失败", "Failed to save toolbar position")
		w.notify(msg, "error")
		w.RequestRedraw()
		return false
	}
	w.mu.Lock()
	w.state.PluginToolbarPosition = next.PluginToolbarPosition
	w.mu.Unlock()
	w.RequestRedraw()
	return true
}

// brandUpdateHint reports whether the titlebar brand mark should carry the update dot,
// whether an update check is currently in flight, and concise labels for tooltip & menu.
func brandUpdateHint(snap updater.Indicator) (hasUpdate, checking bool, tip, menuLabel, menuHint string) {
	if snap.Status == updater.StatusChecking {
		return false, true, "", theme.Tr("正在检查更新…", "Checking for updates…"), ""
	}
	if !snap.HasActionableUpdate() {
		return false, false, "", "", ""
	}
	ver := ""
	if snap.LatestVersion != "" {
		ver = "v" + snap.LatestVersion
	}
	switch snap.Status {
	case updater.StatusDownloading:
		return false, false, "", theme.Tr("正在下载更新", "Downloading update"), fmt.Sprintf("%d%%", snap.Percent)
	case updater.StatusInstalling:
		return false, false, "", theme.Tr("正在重启安装…", "Restarting to install…"), ""
	case updater.StatusReady:
		return false, false, "", theme.Tr("新版本已就绪", "Update ready"), ver
	case updater.StatusAvailable:
		return true, false,
			fmt.Sprintf(theme.Tr("发现新版本 %s", "Update %s available"), nonEmptyOr(ver, theme.Tr("更新", "update"))),
			theme.Tr("发现新版本", "Update available"),
			ver
	default:
		return false, false, "", "", ""
	}
}

func (w *Workspace) shortcutForSidebar(stSnap model.AppState) string {
	return modals.EffectiveShortcut(stSnap, "new_note")
}

func (w *Workspace) revealInShell(path string) {
	if path != "" && mygo.App.IsReady() {
		mygo.Shell.ShowItemInFolder(path)
	}
}

func (w *Workspace) renderEmptyWorkspaceMascot(c *ui.Context, activeNB string, emptyFolder, allowGhostFocus bool, paneW float32, winBackdrop *editor.BackdropSpec) {
	pal := theme.Ocean()
	st := w.state
	c.Key("workspace-empty")
	if activeNB != "" && !emptyFolder {
		w.renderGhostPage(c, st, allowGhostFocus, paneW, winBackdrop)
		return
	}
	mascotSize := theme.EmptyMascotSize
	if theme.GlassShellEnabled() && paneW < theme.EmptyStateWidth {
		mascotSize = theme.EmptyMascotCompactSize
	}
	box := bui.EmptyStage(c, pal.Paper, theme.EmptyStateWidth, func() {
		if activeNB == "" {
			// Leave all three recent notebooks reachable in a zoomed, short window.
			if _, h := c.Size(); icons.HasIllustration(icons.MascotNoFolder, pal) && h < WindowMinH && len(st.Notebooks) >= 2 {
				mascotSize = theme.EmptyMascotCompactSize
				if len(st.Notebooks) >= 3 {
					mascotSize = theme.EmptyMascotSize / 2
				}
			}
			icons.Mascot(c, icons.MascotNoFolder, mascotSize)
			bui.EmptyHeading(c, theme.Tr("打开一个文件夹开始记录", "Open a folder to start writing"))
			bui.EmptyLead(c, theme.Tr("笔记就是这个文件夹里的 Markdown 文件。", "Notes are the Markdown files in that folder."))
			renderWorkspaceEmptyActions(c, func() {
				if bui.EmptyActionGlyphRow(c, "empty-choose-folder", theme.Tr("选择文件夹…", "Choose folder…"), icons.FolderOpen, "").Clicked() {
					w.ChooseNotebookDialog()
				}
				recent := make([]string, 0, 3)
				for _, nb := range st.Notebooks {
					if nb != "" && len(recent) < 3 {
						recent = append(recent, nb)
					}
				}
				if len(recent) > 0 {
					bui.EmptyActionSeparator(c)
				}
				recentIcons := w.pluginNotebookIcons(recent, "")
				for i, nb := range recent {
					title := noteDisplayTitle(nb, true)
					nbIcon, hasNBIcon := recentIcons[nb]
					if bui.EmptyActionRow(c, fmt.Sprintf("empty-recent-notebook-%d", i), title, func() {
						if hasNBIcon {
							ic := pal.TintedDuoIconColors(theme.NormalizeIconTint(nbIcon.Tint), pal.Text, false)
							pluginui.DrawFileIcon(c, nbIcon.Ref, nbIcon.Spec, theme.IconRow, ic)
						} else {
							bui.MonogramBadge(c, title)
						}
					}, "").Clicked() {
						_ = w.SetNotebook(nb)
					}
				}
			})
			return
		}
		icons.Mascot(c, icons.MascotEmptyFolder, mascotSize)
		bui.EmptyHeading(c, theme.Tr("这个笔记本还没有笔记", "This notebook has no notes yet"))
		renderWorkspaceEmptyActions(c, func() {
			if bui.EmptyActionGlyphRow(c, "empty-new-note", theme.Tr("新建笔记", "New note"), icons.NotePlus, modals.EffectiveShortcut(st, "new_note")).Clicked() {
				_, _ = w.CreateNewNote()
			}
			if bui.EmptyActionGlyphRow(c, "empty-new-folder", theme.Tr("新建文件夹", "New folder"), icons.FolderPlus, "").Clicked() {
				_, _ = w.CreateNewFolder()
			}
			if bui.EmptyActionGlyphRow(c, "empty-switch-notebook", theme.Tr("切换到其他笔记本", "Switch notebook"), icons.FolderOpen, "").Clicked() {
				w.ChooseNotebookDialog()
			}
		})
	})
	if winBackdrop != nil {
		paperPal := pal
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			editor.PaintBackdrop(p, r, paperPal, winBackdrop, false)
		})
	}
	bui.Probe(box, "workspace-empty")
}

func renderWorkspaceEmptyActions(c *ui.Context, rows func()) {
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(ui.Column(c).MaxWidth(theme.EmptyActionWidth).MinWidth(0).
			Padding(theme.Space4).Gap(theme.Space2).Margin(theme.Space16, 0, 0, 0)).Children(rows)
	} else {
		bui.EmptyActions(c, rows)
	}
}

// Themes choose order only. Block owns labels, shortcuts and dispatch.
func (w *Workspace) renderStartActions(c *ui.Context, st model.AppState, paneW float32, actions [3]string) {
	write, search := theme.Tr("开始写作", "Start writing"), theme.Tr("搜索笔记", "Search notes")
	if paneW < NoteFloor {
		write, search = theme.Tr("写作", "Write"), theme.Tr("搜索", "Search")
	}
	ui.Row(c).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Gap(theme.Space8).Wrap().Children(func() {
		action := func(id, label string, icon icons.Icon, shortcut string) bool {
			opts := bui.ActionButtonOptions{
				ID: id, Label: label, Leading: &icon, Style: bui.ButtonGhost,
				Height: 2 * theme.Space24, MinWidth: 2 * theme.Space24,
			}
			if paneW < theme.EmptyActionWidth {
				opts.Leading = nil
				opts.PaddingX = theme.Space6
			}
			btn := bui.ActionButtonWithOptions(c, opts)
			if shortcut != "" {
				bui.TooltipShortcut(c, btn, label, shortcut)
			}
			return btn.Clicked()
		}
		for _, id := range actions {
			switch id {
			case "write":
				if action("start-write", write, icons.Pencil, "") {
					w.openDraftTab(false)
				}
			case "search":
				if action("start-search", search, icons.FindSearch, modals.EffectiveShortcut(st, "search")) {
					w.modals.OpenSearch(false)
				}
			case "ai":
				if w.ai.Enabled() && action("start-ai", "AI Agent", icons.AIAssistant, modals.EffectiveShortcut(st, "toggle_ai")) {
					w.ToggleAIPanel()
				}
			case "new-folder":
				if action("start-new-folder", theme.Tr("新建文件夹", "New folder"), icons.FolderPlus, "") {
					_, _ = w.CreateNewFolder()
				}
			case "open-folder":
				if action("start-open-folder", theme.Tr("切换笔记本", "Switch notebook"), icons.FolderOpen, "") {
					w.ChooseNotebookDialog()
				}
			}
		}
	})
}

// Without a start action row, keep the regular title editor and its focus behavior.
func (w *Workspace) renderGhostPage(c *ui.Context, st model.AppState, allowAutoFocus bool, paneW float32, winBackdrop *editor.BackdropSpec) {
	pal := theme.Ocean()
	box := bui.EmptyPageStage(c, pal.Paper, theme.EditorStandardWidth, func() {
		bui.EmptyPageIllustration(c, paneW)
		actions := pal.StartActions()
		if actions[0] != "" {
			w.renderStartActions(c, st, paneW, actions)
			return
		}
		in := ui.TextInputBase(c.Key("empty-ghost-title"), &w.ghostTitle).
			FillWidth().Padding(0).Label(theme.Tr("新笔记标题", "New note title")).
			Placeholder(theme.Tr("输入标题…", "Note title…")).PlaceholderColor(pal.Placeholder).
			FontSize(theme.FontDisplay).FixedLineHeight(theme.LineDisplay).FontWeight(theme.WeightTitle).
			TextColor(pal.Text).CaretColor(pal.Accent).CaretWidth(2).OnTextKey(bui.TakeHostChord)
		if allowAutoFocus {
			in.AutoFocus()
		}
		bui.InputEditMenu(in)
		bui.Probe(in, "empty-ghost-title")
		if in.Submitted() && w.createTitledNote(w.ghostTitle) {
			w.ghostTitle = ""
		}
		if in.Shortcut(0, ui.KeyEscape) {
			w.ghostTitle = ""
		}
		hint := theme.Tr("直接输入就会新建一篇笔记，也可以从左侧选一篇。", "Type a title and press Return to create a note, or pick one on the left.")
		glassShell := theme.GlassShellEnabled()
		if glassShell {
			hint = theme.Tr("输入标题后按回车新建笔记。", "Type a title and press Return to create a note.")
		}
		ui.Text(c, hint).
			FillWidth().MinWidth(0).FontSize(theme.FontEditor).FixedLineHeight(theme.LineEditor).TextColor(pal.TextSecondary).Margin(theme.Space12, 0, 0, 0)
		ui.Row(c).Gap(theme.Space20).AlignItems(ui.Center).Wrap().Margin(theme.Space24, 0, 0, 0).Children(func() {
			if !glassShell {
				bui.EmptyHint(c, func() { bui.Keycap(c, "/") }, theme.Tr("插入块", "Insert block"))
			}
			if sc := modals.EffectiveShortcut(st, "search"); sc != "" {
				bui.EmptyHint(c, func() { bui.ShortcutKeycap(c, sc) }, theme.Tr("搜索", "Search"))
			}
			if sc := modals.EffectiveShortcut(st, "toggle_ai"); sc != "" {
				bui.EmptyHint(c, func() { bui.ShortcutKeycap(c, sc) }, theme.Tr("AI Agent", "AI Agent"))
			}
		})
	})
	if winBackdrop != nil {
		paperPal := pal
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			editor.PaintBackdrop(p, r, paperPal, winBackdrop, false)
		})
	}
	bui.Probe(box, "workspace-empty")
}

// createTitledNote creates a note in the target folder, names it title when
// given, opens it with the caret in the body, and reports success. A title
// that can't be used as a file name leaves nothing behind.
func (w *Workspace) createTitledNote(title string) bool {
	title = strings.TrimSpace(title)
	if ext := filepath.Ext(title); strings.EqualFold(ext, ".md") {
		title = strings.TrimSpace(strings.TrimSuffix(title, ext))
	}
	if title == "" {
		_, err := w.CreateNewNote()
		return err == nil
	}
	folder := w.ActiveNotebook()
	if folder == "" {
		return false
	}
	w.markSelfWriteWindow(800 * time.Millisecond)
	path, err := files.CreateTitledNote(w.targetCreateDir(folder), title)
	if err != nil {
		w.setNotice(err.Error())
		return false
	}
	w.notifyPluginNoteSaved(path)
	w.RescanNotebook()
	if err := w.openNoteInternal(path, true, true, 0); err != nil {
		w.setNotice(err.Error())
	} else if sess := w.SessionFor(path); sess != nil {
		sess.FocusBlock(0)
	}
	return true
}

func (w *Workspace) syncAIEditorSelectionHidden(activeTab string) {
	if activeTab != w.aiSelNote {
		w.ai.ClearEditorSelection()
		w.aiSelNote = activeTab
	} else {
		w.ai.HideEditorSelection()
	}
	w.hasAISelKey = false
}

func (w *Workspace) renderMindMapFullscreenAIPanel(c *ui.Context, stSnap model.AppState, panelW, maxW, panelTop float32) {
	// The panel floats inside the map's card, which has its own window margin.
	pad := 2 * theme.GlassShellPad
	ui.Overlay(c, func() {
		host := ui.Row(c.Key("mindmap-ai-glass-host")).Absolute().
			Right(pad).Top(panelTop).Bottom(pad).
			AlignItems(ui.Stretch).
			Transition(bui.EdgeFloatCardTransition(true))
		host.Children(func() {
			if maxW >= theme.AIPanelMinWidth {
				curW := panelW
				if bui.SeamlessInvertResizeHandle(c, "mindmap-ai-panel-resize", &curW, theme.AIPanelMinWidth, maxW, theme.AIPanelDefaultWidth) {
					w.ai.SyncPanelWidth(curW)
					c.Invalidate()
				}
			}
			aiCard := bui.GlassFloatingPanelSurface(
				ui.Column(c.Key("mindmap-ai-glass-panel")).
					Width(panelW).FillHeight().Shrink(0).
					Bind(&w.mindMapAIHandle),
			)
			bui.Probe(aiCard, "mindmap-ai-glass-panel")
			aiCard.Children(func() {
				w.ai.SetRenderWidth(panelW)
				w.ai.RenderPanelWithOptions(c, ai.PanelRenderOptions{
					FloatingGlass: true,
					OnClose: func() {
						w.ai.SetOpen(false)
					},
					CloseShortcut: modals.EffectiveShortcut(stSnap, "toggle_ai"),
				})
			})
			if !w.ai.BlocksEscape() && w.mindMapAIHandle.FocusWithin(c) && aiCard.OverlayShortcut(0, ui.KeyEscape) {
				w.ai.SetOpen(false)
				c.Invalidate()
			}
		})
	})
}

func (w *Workspace) syncAIEditorSelection(c *ui.Context, sess *editor.Session) {
	mmFS := sess.HasMindMapFullscreen()
	notePath, docRev, anchor, head, textNonEmpty := sess.SelectionKey()

	if !mmFS && textNonEmpty {
		key := aiSelectionSyncKey{
			notePath: notePath,
			docRev:   docRev,
			anchor:   anchor,
			head:     head,
		}
		if w.hasAISelKey && w.aiSelKey == key {
			return
		}
		noteChanged := notePath != w.aiSelNote
		w.aiSelKey = key
		w.hasAISelKey = true
		w.aiSelNote = notePath

		md, preview, startLine, endLine, ok := sess.ExportSelectionSnapshot()
		if !ok {
			if noteChanged || sess.HasFocus(c) || sess.HasMindMapFocus(c) {
				w.ai.ClearEditorSelection()
			} else {
				w.ai.HideEditorSelection()
			}
			return
		}
		w.ai.SetEditorSelection(&ai.EditorSelection{
			NotePath:     notePath,
			Markdown:     md,
			PlainPreview: preview,
			StartLine:    startLine,
			EndLine:      endLine,
			AnchorBlock:  anchor.Block,
			AnchorOffset: anchor.Offset,
			HeadBlock:    head.Block,
			HeadOffset:   head.Offset,
		})
		return
	}

	mmNotePath, mmDocRev, mmBlockID, mmKey, mmNonEmpty := sess.MindMapSelectionKey(c)
	if mmNonEmpty {
		key := aiSelectionSyncKey{
			notePath:       mmNotePath,
			docRev:         mmDocRev,
			isMindMap:      true,
			mindMapBlockID: mmBlockID,
			mindMapKey:     mmKey,
		}
		if w.hasAISelKey && w.aiSelKey == key {
			return
		}
		noteChanged := mmNotePath != w.aiSelNote
		w.aiSelKey = key
		w.hasAISelKey = true
		w.aiSelNote = mmNotePath

		snap, blockLine, ok := sess.ExportMindMapSelectionSnapshot(c)
		if !ok {
			if noteChanged || sess.HasFocus(c) || sess.HasMindMapFocus(c) {
				w.ai.ClearEditorSelection()
			} else {
				w.ai.HideEditorSelection()
			}
			return
		}
		w.ai.SetEditorSelection(&ai.EditorSelection{
			NotePath:               mmNotePath,
			Markdown:               snap.Markdown,
			PlainPreview:           snap.ChipLabel,
			Tooltip:                snap.Tooltip,
			StartLine:              blockLine,
			EndLine:                blockLine,
			IsMindMap:              true,
			MindMapKey:             fmt.Sprintf("%d:%s", mmBlockID, snap.Key),
			MindMapSheet:           snap.SheetName,
			MindMapPath:            snap.NodePath,
			MindMapNodeCount:       snap.SelectedCount,
			MindMapDescendantCount: snap.DescendantCount,
			MindMapMessageLabel:    snap.MessageMarker,
		})
		return
	}

	w.hasAISelKey = false
	if notePath != w.aiSelNote || sess.HasFocus(c) || sess.HasMindMapFocus(c) {
		w.ai.ClearEditorSelection()
		w.aiSelNote = notePath
	}
}

// runSearchPassthroughShortcut 执行搜索框开着时按下的 App 快捷键，搜索框已经收起。
func (w *Workspace) runSearchPassthroughShortcut(action string) {
	w.mu.Lock()
	vpW := w.lastViewportW
	w.mu.Unlock()
	switch action {
	case "settings":
		w.ToggleSettings()
	case "toggle_sidebar":
		w.ToggleSidebar(vpW)
	case "new_note":
		_, _ = w.CreateNewNote()
	case "new_folder":
		_, _ = w.CreateNewFolder()
	case "new_tab":
		w.OpenNewTab()
	case "open_folder":
		w.ChooseNotebookDialog()
	case "reopen_tab":
		w.ReopenClosedTab()
	case "toggle_ai":
		if w.ai.Enabled() {
			w.ToggleAIPanel()
		}
	case "find":
		w.TriggerFind(false)
	case "find_replace":
		w.TriggerFind(true)
	case "quick_note":
		w.quick.TriggerHotkey()
	case "quick_open":
		w.OpenQuickOpen()
	case "command_palette":
		w.ToggleCommandPalette()
	case "performance":
		if w.modals.IsPerformanceOpen() {
			w.modals.ClosePerformance()
		} else {
			w.modals.OpenPerformance()
		}
	case "export_image":
		w.OpenExportStage()
	case "save":
		w.SaveActiveDocument()
	case "next_tab":
		w.StepTab(1)
	case "prev_tab":
		w.StepTab(-1)
	case "nav_back":
		w.HandleNavigationShortcut(false)
	case "nav_fwd":
		w.HandleNavigationShortcut(true)
	case "fullscreen":
		w.ToggleFullScreen()
	case "quit":
		if w.OnQuitApp != nil {
			w.OnQuitApp()
		}
	default:
		if n, ok := strings.CutPrefix(action, "tab_"); ok {
			if i, err := strconv.Atoi(n); err == nil {
				w.SelectTabOneBased(i)
			}
		}
	}
	w.RequestRedraw()
}

// paintGuideDesktop draws the soft multicolor desktop behind the guide's sample
// window, so translucency has something real to show through.
func paintGuideDesktop(p *ui.Painter, r ui.Rect, dark bool) {
	base, strength := ui.Hex("#dfe6fb"), float32(0.62) // design:allow
	if dark {
		base, strength = ui.Hex("#1b2040"), 0.55 // design:allow
	}
	p.Fill(r, base, 0)
	// The sidebar is most of the visible glass, so the hues change down the left edge.
	for _, blob := range []struct {
		x, y, rad float32
		color     ui.Color
	}{
		{0.02, 0.02, 0.34, ui.Hex("#7cc4ff")}, // design:allow
		{0.20, 0.30, 0.30, ui.Hex("#b79bff")}, // design:allow
		{0.00, 0.58, 0.32, ui.Hex("#ff9ecb")}, // design:allow
		{0.16, 0.98, 0.36, ui.Hex("#ffc27a")}, // design:allow
		{0.55, 0.00, 0.34, ui.Hex("#ff9ecb")}, // design:allow
		{0.95, 0.02, 0.34, ui.Hex("#ffc27a")}, // design:allow
		{1.00, 0.60, 0.34, ui.Hex("#7fe0c3")}, // design:allow
		{0.70, 1.00, 0.34, ui.Hex("#7cc4ff")}, // design:allow
	} {
		x, y, rad := r.X+blob.x*r.W, r.Y+blob.y*r.H, blob.rad*r.W
		p.FillRadialGradient(ui.Rect{X: x - rad, Y: y - rad, W: 2 * rad, H: 2 * rad}, ui.RadialGradient{Radius: rad, Stops: []ui.GradientStop{
			{Color: blob.color.Alpha(strength), At: 0}, {Color: blob.color.Alpha(strength * 0.9), At: 0.2}, {Color: blob.color.Alpha(strength * 0.5), At: 0.5}, {Color: blob.color.Alpha(strength * 0.1), At: 0.8}, {Color: blob.color.Alpha(0), At: 1},
		}}, rad)
	}
}

// Keep the sample detached from live tabs, notebook storage and editor commands.
func (w *Workspace) renderGuideWindow(c *ui.Context, st model.AppState, folder string, pane float32) {
	pal := theme.Ocean()
	chrome := pal.ShellChrome()
	glass := theme.GlassShellEnabled()
	clear := theme.WindowGlassSupported() && st.WindowGlassOn() && !theme.GlassUsesOpaqueSurface(c.Preferences())
	ground := chrome.Ground
	pad, inset, radius := float32(0), theme.SolidShellInset, theme.RadiusLG
	frost := float32(0.62)
	if glass {
		frost = 0.2 // the sidebar slab adds its own frosting
		ground = pal.Glass(clear).ShellBG
		pad, inset, radius = theme.GlassShellPad, 0, theme.RadiusSlab
	} else if clear {
		ground = pal.GlassGround(ground)
	}
	vw, vh := c.Size()
	width := max(vw, float32(1160))
	scale := min((pane-2*theme.Space24)/width, (vh-4*theme.Space24)/(width*0.65), 1)
	if scale <= 0 {
		return
	}
	height := min(width*0.78, (vh-4*theme.Space24)/scale)
	side := SidebarDefaultW
	var entries []model.FileEntry
	for _, name := range []string{theme.Tr("海边的周末", "Weekend by the Sea"), theme.Tr("读书摘录", "Reading Notes"), theme.Tr("买菜清单", "Shopping List")} {
		entries = append(entries, model.FileEntry{Name: name, RawName: name + ".md", Path: filepath.Join(folder, name+".md"), IsMarkdown: true})
	}
	path := entries[0].Path
	if w.guideNote == nil || w.guideNote.NotePath() != path {
		src := theme.Tr("天还没亮，渔船就出港了。我们沿着防波堤走到灯塔，风里有一点盐的味道。回来的路上买了刚出炉的面包，坐在台阶上分着吃完。\n\n- [ ] 订周六早上的船票", "The fishing boats left before dawn. We walked along the breakwater to the lighthouse, salt in the air. On the way back we shared warm bread on the steps.\n\n- [ ] Book Saturday’s early boat")
		w.guideNote = editor.NewSession(path, w.codec.Parse(src), w.codec, nil)
	}
	w.guideNote.SetInlineTitleEnabled(st.ShowNoteTitleOn())
	tb := TitlebarProps{SidebarWide: true, SidebarWidth: side, NotebookPath: folder, Tabs: []string{path}, ActiveTab: path, MenuState: NewTabMenuState(), RevealOpacity: 1, PinnedTools: st.PinnedTitlebarTools, AIEnabled: w.ai.Enabled()}
	ui.Column(c.Key("onboarding-preview")).Grow(1).MinWidth(0).FillHeight().Center().Clip().Background(pal.SettingsBG).IgnoreInput(true).Children(func() {
		ui.Box(c.Key("onboarding-preview-desktop")).Absolute().ZIndex(-1).Left(0).Top(0).Right(0).Bottom(0).Draw(func(p *ui.Painter, r ui.Rect) {
			paintGuideDesktop(p, r, pal.Dark)
		})
		ui.Box(c).Width(width * scale).Height(height * scale).Children(func() {
			win := ui.Column(c.Key("onboarding-preview-window")).Absolute().Left(0).Top(0).Width(width).Height(height).TransformOrigin(0, 0).Scale(scale, scale).Radius(theme.RadiusSlab).Clip().Background(ground).Border(theme.GlassBorderWidth, pal.Hairline).Padding(pad)
			bui.Elevate(win, theme.ElevationPopover)
			if clear {
				win.Background(ui.Transparent)
			}
			win.Children(func() {
				if clear {
					// Stand in for the system material: frosted, so the desktop only tints the glass.
					ui.Box(c.Key("onboarding-preview-material")).Absolute().ZIndex(-1).Left(0).Top(0).Right(0).Bottom(0).Radius(theme.RadiusSlab).Clip().Draw(func(p *ui.Painter, r ui.Rect) {
						p.Fill(r, pal.Shell.Alpha(frost), 0)
						p.Fill(r, ground, 0)
					})
				}
				if bui.MacTrafficLightClear() {
					ui.Row(c).Absolute().Top(theme.Space12 + pad).Left(theme.Space16 + pad).Gap(theme.Space8).ZIndex(6).Children(func() {
						for _, color := range []ui.Color{pal.Danger, pal.Warning, pal.Success} {
							ui.Box(c).Size(theme.Space12, theme.Space12).Radius(theme.Space6).Background(color)
						}
					})
				}
				if !glass {
					RenderTitlebar(c, tb)
				}
				ui.Row(c).Grow(1).MinHeight(0).FillWidth().Gap(pad).Padding(0, inset, inset, 0).Children(func() {
					RenderSidebar(c, SidebarProps{State: NewSidebarUIState(), Width: &side, MaxWidth: SidebarMaxW, Glass: clear, ActiveNotebook: folder, Notebooks: []string{folder}, Entries: entries, ActiveNote: path, RevealOpacity: 1, RenderGlassTop: func() { RenderGlassSidebarHeader(c, tb) }})
					card := ui.Column(c).Grow(1).MinWidth(0).FillHeight().Radius(radius).Clip().Background(chrome.Card)
					bui.Elevate(card, theme.ElevationCard)
					card.Children(func() { theme.WithSurface("paper", func() { w.guideNote.Render(c, width-side-3*pad-inset, true) }) })
				})
				if glass {
					tb.dockLeft = side + pad
					tb.sidebarReveal = 1
					RenderGlassTitlebarOverlay(c, tb)
				}
			})
		})
	})
}
