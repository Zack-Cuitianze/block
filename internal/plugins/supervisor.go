package plugins

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"block/internal/files"
	"block/internal/plugins/wasmrt"
	"block/internal/theme"
)

// RetryKind identifies what operation a failed PluginViewState should retry.
type RetryKind string

const (
	RetryKindNone      RetryKind = ""
	RetryKindReload    RetryKind = "reload"
	RetryKindAction    RetryKind = "action"
	RetryKindNoteSaved RetryKind = "note_saved"
	RetryKindUninstall RetryKind = "uninstall"
)

type viewKey struct {
	pluginID     string
	notebookRoot string
	surface      Surface
}

type surfaceKey struct {
	pluginID string
	surface  Surface
}

// BackgroundError describes a generic plugin-reported background error or warning
// surfaced in the plugin list and titlebar error pill via host.ui.set_background_error.
type BackgroundError struct {
	Key          string         `json:"key"`
	Label        string         `json:"label"`
	Detail       string         `json:"detail,omitempty"`
	RetryAction  string         `json:"retry_action,omitempty"`
	RetryLabel   string         `json:"retry_label,omitempty"`
	RetryPayload map[string]any `json:"retry_payload,omitempty"`
	Severity     string         `json:"severity,omitempty"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// PluginViewState holds the non-blocking UI snapshot for an installed plugin's Settings page.
type PluginViewState struct {
	Loading                bool
	Refreshing             bool
	BusyAction             string
	ActionProgress         ActionProgress
	ChannelProgress        map[string]ActionProgress
	Error                  string
	Notice                 string
	Page                   *UIPage
	Values                 map[string]any
	LastActionID           string
	LastActionTone         string
	LastActionMessage      string
	LastActionBusyLabel    string
	LastActionSuccessLabel string
	LastActionErrorLabel   string
	LastActionRetryLabel   string
	LastActionIcon         *UIIcon
	LastActionButtonActive bool
	LastActionWasHeader    bool
	AutosaveTone           string
	AutosaveMessage        string
	BackgroundError        *BackgroundError

	RetryKind         RetryKind
	FailedActionID    string
	FailedNotePath    string
	FailedNoteRoot    string
	SavePausedConfirm bool
	failedSaves       map[string]string
	failedSaveEvents  map[string]failedNoteEvent
	savePausedConfirm   map[string]bool
	queuedSaves         map[string]*noteSaveRequest
	queuedRenames       []noteRenameRequest
	renameWorkerRunning bool
	renameCancel        context.CancelFunc
	activeSaves         int
	retrySavePath       string
	PendingSaves        int

	lastNotebookRoot   string
	lastActiveNote     string
	lastNotebooksKey   string
	lastLocale         string
	dialogToken        string
	editSeq            uint64
	formVersion        uint64
	errorFromBg        bool
	initialLoadStarted bool
	pendingReload      bool
	seededFromCache    bool
	primedAt           time.Time
	actionCancel       context.CancelFunc
	editedControls     map[string]bool
	editedSeq          map[string]uint64
	autosave           formAutosave

	cachedSnapValid bool
	cachedSnapAt    time.Time
	cachedEpoch     uint64
	cachedRawActive string
	cachedRawNBs    []string
	cachedFailedLen int
	cachedSnap      *PluginViewState
}

type SupervisorConfig struct {
	AppDataDir           string
	HostVersion          string
	GetNotebookRoot      func() string
	GetNotebooks         func() []string
	CommandSelection     func() string
	CommandShortcut      func(string, string, string) string
	GetActiveNote        func() string
	GetLocale            func() string
	GetTheme             func() string
	GetPerfSnapshot      func(refreshDisk bool) (*PerfSnapshot, error)
	PickDirectory        func(title, defaultPath string, onPicked func(path string))
	PickFile             func(title, defaultPath string, extensions []string, onPicked func(path string))
	AddNotebook          func(path string) error
	ApplyNoteWrite       func(absPath, content string, write func() (bool, error)) (bool, error)
	ApplyNoteTrash       func(pluginID, absPath string, verify, trash func() error) error
	ApplyNoteRename      func(req NoteRenameRequest) (NoteRenameResult, error)
	OpenNote             func(absPath string) error
	OnChanged            func()
	OnIgnoredDirsChanged func()
	OnRedraw             func()
	IsOnline             func() bool
	ReportStoreError     func(pluginID, route, kind string)
	// UI lets plugins drive host UI (toasts, dialogs, panels, editor).
	UI                    UIHost
	System                SystemHost
	AI                    AIHost
	OnStageChange         func(stage *ActiveStage)
	OnStageEmit           func(ev StageEvent)
	OnPermissionPrompt    func(staged *StagedPlugin, sourceChanged bool, onInstalled func(pluginID string))
	OnPluginAutoInstalled func(pluginID string, openSettings bool)
	// DeferredInit constructs a lightweight supervisor shell without scanning
	// installed plugins, parsing manifests/languages, or initializing WASM.
	// Call Hydrate() once the main window is painted to finish initialization.
	DeferredInit bool
}

// Supervisor coordinates StoreManager, lazy plugin Runtime subprocesses, async form actions,
// and non-blocking note-saved event dispatch without ever stalling the 60fps UI render thread.
type Supervisor struct {
	rpcLocks                 sync.Map // plugin ID -> *sync.Mutex, serializes notebook-scoped RPCs
	store                    *StoreManager
	cfg                      SupervisorConfig
	contrib                  *contribRegistry
	system                   systemState
	wasmEngine               *wasmrt.Engine
	wasmCtx                  context.Context
	wasmCancel               context.CancelFunc
	bgCtx                    context.Context
	bgCancel                 context.CancelFunc
	catalogAutoOnce          sync.Once
	hydrateOnce              sync.Once
	discoveryOnce            sync.Once
	discovery                *startupDiscovery
	startupIcons             []InstalledApp // read-only providers until installed is published, guarded by mu
	warmupDoneOnce           sync.Once
	hydrated                 atomic.Bool
	startupSkinSaved         atomic.Bool
	warmupDone               chan struct{}
	menubarChangedCh         chan struct{}
	systemEventSubscribersCh chan struct{}
	idleTimeout              time.Duration
	idleSweepInterval        time.Duration

	mu                 sync.RWMutex
	mcpNoteMu          sync.Mutex
	noteTransfers      noteTransfers
	notePages          *notePaging
	viewEpoch          atomic.Uint64
	contributionEpoch  atomic.Uint64 // installed manifests, enabled state and visibility
	notebookEpoch      atomic.Uint64
	catalog            *StoreIndex
	display            atomic.Pointer[displayPreferences]
	installed          []InstalledApp
	ignoredDirs        atomic.Value // immutable map[string]struct{}
	runtimeIgnoredDirs map[string][]string
	installEpoch       map[string]uint64
	runtimes           map[string]*Runtime
	idleTimer          *time.Timer
	idleSweepArmed     bool
	evictWG            sync.WaitGroup
	cacheWG            sync.WaitGroup
	freeMemTimer       *time.Timer
	freeMemSeq         uint64
	lastFreeOSMem      time.Time
	onMemoryRelease    func(time.Duration)
	activeSettingsTab  string
	stageMu            sync.RWMutex
	activeStage        *ActiveStage
	views              map[viewKey]*PluginViewState
	lastViewRoot       map[surfaceKey]string
	formVersions       map[surfaceKey]uint64
	liveTimers         map[surfaceKey]*time.Timer
	liveViewedAt       map[surfaceKey]time.Time
	liveIntervals      map[surfaceKey]time.Duration
	feedbackTimers     map[viewKey]*time.Timer
	activeActionKey    map[string]viewKey
	activeActionRT     map[string]*Runtime
	lastProgressRedraw map[string]time.Time
	uninstallErrors    map[string]string
	bgErrors           map[string]map[string]BackgroundError
	storeRefreshing    bool
	catalogFetching    bool
	catalogInteractive bool
	catalogRefreshedAt time.Time
	installingID       string
	// storeInstalling 记录正在并行安装的商店插件，互不阻塞；installingID 只留给独占操作。
	storeInstalling   map[string]bool
	installProgress   map[string]float32
	installStartedAt  map[string]time.Time
	installLastNotify map[string]time.Time
	batchUpdating     bool
	batchTotal        int
	batchCompleted    int
	batchStartedAt    time.Time
	replacingID       string
	stopping          bool
	storeErr          string
	storeNotice       string

	devMu             sync.Mutex
	devPlugins        []DevPlugin
	devSyncRunning    bool
	devSyncPending    bool
	devSyncInstall    bool
	devRetryCount     int
	devRetryTimer     *time.Timer
	devPromptedHashes map[string]string

	webViewErrMu  sync.Mutex
	webViewErrors map[string][]webViewErrorEntry

	assetMu          sync.RWMutex
	stageAssets      map[string]StageAsset // token -> StageAsset
	stageAssetTokens map[string][]string   // pluginID -> ordered tokens (FIFO cap)

	mcpMu  sync.Mutex
	mcpSrv *mcpServer
}

const (
	defaultRuntimeIdleTimeout       = 50 * time.Second
	defaultRuntimeIdleSweepInterval = 10 * time.Second
	residentHighWaterBytes          = uint64(256 << 20)
	residentHighWaterIdleTimeout    = 60 * time.Second
	idleFreeOSMemoryDebounce        = 2 * time.Second
	idleFreeOSMemoryCooldown        = 15 * time.Second
	catalogAutoRefreshDelay         = 3 * time.Second
	catalogAutoRefreshInterval      = 4 * time.Hour
	catalogAutoRefreshMinAge        = 2 * time.Minute
	maxWebViewErrorsPerPlugin       = 20
	maxWebViewErrorLen              = 2048
	maxStageAssetsPerPlugin         = 256
)

type webViewErrorEntry struct {
	At     time.Time
	Detail string
}

// StageAsset represents a same-origin zero-copy file asset token minted by
// host.fs.create_asset_url and strictly bound to one plugin ID.
type StageAsset struct {
	PluginID  string
	CanonPath string
	Filename  string
	MIMEType  string
	CreatedAt time.Time
}

func hasJSPlugin(apps []InstalledApp) bool {
	for _, app := range apps {
		if app.Enabled && !app.Manifest.IsDeclarativeOnly() && app.Manifest.Entry.JS != "" {
			return true
		}
	}
	return false
}

func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	sm := NewStoreManager(cfg.AppDataDir)
	sm.OnStoreError = cfg.ReportStoreError
	wasmCtx, wasmCancel := context.WithCancel(context.Background())
	bgCtx, bgCancel := context.WithCancel(context.Background())
	warmupDone := make(chan struct{})
	registry := newContribRegistry("")
	s := &Supervisor{
		notePages:                &notePaging{},
		store:                    sm,
		cfg:                      cfg,
		contrib:                  registry,
		wasmCtx:                  wasmCtx,
		wasmCancel:               wasmCancel,
		bgCtx:                    bgCtx,
		bgCancel:                 bgCancel,
		warmupDone:               warmupDone,
		menubarChangedCh:         make(chan struct{}, 1),
		systemEventSubscribersCh: make(chan struct{}, 1),
		idleTimeout:              defaultRuntimeIdleTimeout,
		idleSweepInterval:        defaultRuntimeIdleSweepInterval,
		installEpoch:             make(map[string]uint64),
		storeInstalling:          make(map[string]bool),
		installProgress:          make(map[string]float32),
		installStartedAt:         make(map[string]time.Time),
		installLastNotify:        make(map[string]time.Time),
		runtimes:                 make(map[string]*Runtime),
		views:                    make(map[viewKey]*PluginViewState),
		lastViewRoot:             make(map[surfaceKey]string),
		formVersions:             make(map[surfaceKey]uint64),
		liveTimers:               make(map[surfaceKey]*time.Timer),
		liveViewedAt:             make(map[surfaceKey]time.Time),
		liveIntervals:            make(map[surfaceKey]time.Duration),
		feedbackTimers:           make(map[viewKey]*time.Timer),
		activeActionKey:          make(map[string]viewKey),
		activeActionRT:           make(map[string]*Runtime),
		lastProgressRedraw:       make(map[string]time.Time),
		uninstallErrors:          make(map[string]string),
		bgErrors:                 make(map[string]map[string]BackgroundError),
	}
	s.contrib.onMenubarChanged = s.notifyMenubarChanged
	sm.beforeReplace = s.preparePluginReplacement
	s.publishDisplayPreferences(&displayPreferences{
		Preferred: map[string]string{},
		Hidden:    map[string]bool{},
		Themes:    &themePair{},
	})
	if cfg.DeferredInit {
		ApplyCachedStartupSkin(cfg.AppDataDir)
		return s
	}
	s.Hydrate()
	return s
}

type startupDiscovery struct {
	installed []InstalledApp
	err       error
	prefs     *displayPreferences
}

// PrepareFileIcons reads declarations alongside the notebook, without starting
// runtimes or exposing actions. Hydrate consumes the same discovery exactly once.
func (s *Supervisor) PrepareFileIcons() {
	s.discoveryOnce.Do(func() {
		if s.isStopping() {
			return
		}
		installed, err := s.store.ListInstalled()
		s.contrib.loadFromDisk(s.cfg.AppDataDir)
		prefs := readDisplayPreferences(s.cfg.AppDataDir)
		s.discovery = &startupDiscovery{installed, err, prefs}
		if !s.cfg.DeferredInit || len(installed) == 0 {
			return
		}
		var providers []InstalledApp
		for _, app := range installed {
			m := &app.Manifest
			if !app.Enabled || m.Contributes == nil || len(m.Contributes.FileIcons) == 0 || !m.HasPermission(PermUISidebar) {
				continue
			}
			packs := visibleItems(prefs, m.ID, "file_icons", m.Contributes.FileIcons, func(v FileIconPackContrib) string { return v.ID })
			if len(packs) == 0 {
				continue
			}
			if _, _, err := loadCachedFileIconPack(app.InstallDir, packs[0].Pack); err != nil {
				continue
			}
			m.Contributes = &Contributes{FileIcons: packs}
			providers = append(providers, app)
		}
		preferProvider(providers, prefs.Preferred["file_icons"])
		s.mu.Lock()
		s.startupIcons = providers
		s.mu.Unlock()
	})
}

// Hydrate performs full plugin discovery, preinstalls, language sync, theme
// loading, catalog loading, and WASM warmup. Safe to call from a background
// goroutine; subsequent calls are no-ops.
func (s *Supervisor) Hydrate() {
	if s == nil {
		return
	}
	s.hydrateOnce.Do(func() {
		if s.isStopping() {
			s.closeWarmupDone()
			return
		}
		sm := s.store
		s.PrepareFileIcons()
		d := s.discovery
		if d == nil || s.isStopping() {
			s.closeWarmupDone()
			return
		}
		s.discovery = nil
		installed, listErr, prefs := d.installed, d.err, d.prefs
		if listErr == nil {
			installed = sm.preinstallShell(installed)
			installed = sm.preinstallCollaboration(installed)
		} else {
			files.LogWarnf("list installed plugins at startup: %v", listErr)
		}
		wasmEng, err := wasmrt.NewEngine(filepath.Join(sm.CacheRoot, "wasm-cache"))
		if err != nil {
			files.LogErrorf("init shared wasm runtime failed: %v", err)
		}
		catalog, refreshedAt := sm.loadCatalog()

		s.mu.Lock()
		if s.stopping {
			s.mu.Unlock()
			if wasmEng != nil {
				_ = wasmEng.Close(context.Background())
			}
			s.closeWarmupDone()
			return
		}
		hadStartupIcons := len(s.startupIcons) > 0
		// Bundled upgrades above mark their package as being replaced. Release it
		// here, or that plugin stays in the starting state until the next launch.
		if listErr == nil {
			for i := range installed {
				s.clearReplacingLocked(installed[i].Manifest.ID)
			}
			s.installed = installed
		} else if len(s.installed) == 0 && len(installed) > 0 {
			s.installed = installed
		} else {
			installed = slices.Clone(s.installed)
		}
		s.startupIcons = nil
		s.wasmEngine = wasmEng
		s.catalog = catalog
		s.catalogRefreshedAt = refreshedAt
		s.publishDisplayPreferences(prefs)
		s.refreshIgnoredDirsLocked()
		needRestoreSkin := prefs.Themes == nil
		s.mu.Unlock()

		// Prepare display theme specs (disk reads, SVG compilation, PNG/WebP
		// decoding) outside s.mu so UI render frames never stall on s.mu.RLock().
		nextPrefs := *prefs
		nextPrefs.Hidden = maps.Clone(prefs.Hidden)
		nextPrefs.Preferred = maps.Clone(prefs.Preferred)
		if prefs.Themes != nil {
			tp := *prefs.Themes
			nextPrefs.Themes = &tp
		}
		if needRestoreSkin {
			s.restoreActiveThemeSkin()
			owner := theme.ActiveSkinOwner()
			key := ""
			if owner != "" {
				s.contrib.mu.RLock()
				skinID := s.contrib.themeSkins[owner].ID
				s.contrib.mu.RUnlock()
				key = owner + "/" + skinID
			}
			nextPrefs.Themes = &themePair{Light: key, Dark: key}
		}
		if listErr == nil {
			_ = resolveThemes(installed, &nextPrefs, false)
		}
		s.mu.Lock()
		if s.display.Load() == prefs {
			s.publishDisplayPreferences(&nextPrefs)
		}
		s.hydrated.Store(true)
		s.mu.Unlock()

		skinChanged := false
		if listErr == nil {
			SyncActiveLanguagesSeq(s.managedFormats(installed), NextLanguageSyncSeq())
			skinChanged = s.syncTheme()
		}
		if wasmEng != nil && hasJSPlugin(installed) {
			go func() {
				defer s.closeWarmupDone()
				if err := wasmEng.Warmup(s.wasmCtx); err != nil && s.wasmCtx.Err() == nil {
					files.LogErrorf("warmup wasm runtime failed: %v", err)
				}
			}()
		} else {
			s.closeWarmupDone()
		}
		if s.cfg.DeferredInit {
			if skinChanged || hasHydrateVisibleChrome(installed, hadStartupIcons) {
				s.notifyChanged()
			} else {
				s.viewEpoch.Add(1)
			}
			s.notifyMenubarChanged()
			s.notifySystemEventSubscribersChanged()
		}
	})
}

func hasHydrateVisibleChrome(installed []InstalledApp, hadStartupIcons bool) bool {
	for _, a := range installed {
		if !a.Enabled || a.NeedsUpdate || a.Manifest.Contributes == nil {
			continue
		}
		c := a.Manifest.Contributes
		if len(c.TitlebarButtons) > 0 || len(c.StatusItems) > 0 ||
			len(c.SidebarSections) > 0 || len(c.FileBadges) > 0 ||
			len(c.Backdrops) > 0 || len(c.BlockDecorators) > 0 || len(c.BlockTypes) > 0 || len(c.SlashMenu) > 0 ||
			len(c.Languages) > 0 || (!hadStartupIcons && len(c.FileIcons) > 0) {
			return true
		}
	}
	return false
}

func (s *Supervisor) closeWarmupDone() {
	if s == nil || s.warmupDone == nil {
		return
	}
	s.warmupDoneOnce.Do(func() { close(s.warmupDone) })
}

var errPluginActiveTask = errors.New("plugin has an active task running; wait or cancel it before updating")

func (s *Supervisor) preparePluginReplacement(pluginID string) error {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return errors.New("plugin supervisor is stopping")
	}
	if s.replacingID != pluginID && s.isPluginBusyLocked(pluginID) {
		s.mu.Unlock()
		return errPluginActiveTask
	}
	s.replacingID = pluginID
	s.installEpoch[pluginID]++
	rt := s.runtimes[pluginID]
	delete(s.runtimes, pluginID)
	delete(s.activeActionKey, pluginID)
	delete(s.activeActionRT, pluginID)
	s.clearUninstallErrorLocked(pluginID)
	s.mu.Unlock()
	s.ClearWebViewErrors(pluginID)
	s.deleteCachedSettingsView(pluginID)
	if rt != nil {
		go s.clearInactiveSystemBadge(pluginID)
		s.closeStageForPlugin(pluginID)
		return rt.Shutdown(context.Background())
	}
	s.closeStageForPlugin(pluginID)
	go s.clearInactiveSystemBadge(pluginID)
	return nil
}

func (s *Supervisor) Store() *StoreManager {
	return s.store
}

// MatchesEntrySource reports whether an already-installed plugin matches the
// recorded installation provenance of catalog entry.
func (s *Supervisor) MatchesEntrySource(installed InstalledApp, entry StoreAppEntry) bool {
	if s == nil || s.store == nil {
		return false
	}
	return s.store.MatchesEntrySource(installed, entry)
}

// PluginHasPermission reports whether pluginID is currently installed, enabled,
// and holds permission p.
func (s *Supervisor) PluginHasPermission(pluginID string, p Permission) bool {
	if s == nil || strings.TrimSpace(pluginID) == "" {
		return false
	}
	m, ok := s.installedManifest(pluginID)
	return ok && m.HasPermission(p)
}

func (s *Supervisor) Locale() string {
	if s.cfg.GetLocale != nil {
		if l := strings.TrimSpace(s.cfg.GetLocale()); l != "" {
			return l
		}
	}
	return "zh"
}

func (s *Supervisor) NotebookRoot() string {
	if s.cfg.GetNotebookRoot != nil {
		return strings.TrimSpace(s.cfg.GetNotebookRoot())
	}
	return ""
}

func (s *Supervisor) Notebooks() []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 4)
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		} else {
			p = filepath.Clean(p)
		}
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if s.cfg.GetNotebooks != nil {
		for _, nb := range s.cfg.GetNotebooks() {
			add(nb)
		}
	}
	add(s.NotebookRoot())
	return out
}

// NotebookInfos returns known notebooks paired with their durable registry IDs
// from the published snapshot and performs a lightweight live identity check
// on each directory before returning without mutating notebooks.json.
func (s *Supervisor) NotebookInfos() []NotebookInfo {
	nbs := s.Notebooks()
	if len(nbs) == 0 {
		return []NotebookInfo{}
	}
	appDir := strings.TrimSpace(s.cfg.AppDataDir)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	slots := make([]NotebookInfo, len(nbs))
	present := make([]bool, len(nbs))
	workers := min(4, len(nbs))
	jobs := make(chan int, len(nbs))
	for i := range nbs {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				nb := nbs[idx]
				if appDir == "" {
					slots[idx] = NotebookInfo{
						ID:               files.DeterministicFallbackNotebookID(nb),
						Path:             nb,
						IdentityVerified: false,
						RootIdentity:     files.DirRootIdentity(ctx, nb),
					}
					present[idx] = true
					continue
				}
				rec, ok := files.LookupSnapshotNotebookIn(appDir, nb)
				if !ok || rec.ID == "" {
					continue
				}
				verified, rootIdent := files.VerifyNotebookIdentity(ctx, appDir, rec)
				slots[idx] = NotebookInfo{
					ID:               rec.ID,
					Path:             rec.Path,
					PreviousPaths:    append([]string(nil), rec.PreviousPaths...),
					IdentityVerified: verified,
					RootIdentity:     rootIdent,
				}
				present[idx] = true
			}
		}()
	}
	wg.Wait()

	out := make([]NotebookInfo, 0, len(nbs))
	for i := range nbs {
		if present[i] {
			out = append(out, slots[i])
		}
	}
	return out
}

// EnsureNotebookInfo resolves or registers a single known notebook path and
// runs a live identity verification before returning.
func (s *Supervisor) EnsureNotebookInfo(rawPath string) (NotebookInfo, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	appDir := strings.TrimSpace(s.cfg.AppDataDir)
	if appDir == "" {
		return NotebookInfo{
			ID:               files.DeterministicFallbackNotebookID(rawPath),
			Path:             rawPath,
			IdentityVerified: false,
			RootIdentity:     files.DirRootIdentity(ctx, rawPath),
		}, true
	}
	if rec, ok := files.LookupSnapshotNotebookIn(appDir, rawPath); ok && rec.ID != "" {
		verified, rootIdent := files.VerifyNotebookIdentity(ctx, appDir, rec)
		return NotebookInfo{
			ID:               rec.ID,
			Path:             rec.Path,
			PreviousPaths:    append([]string(nil), rec.PreviousPaths...),
			IdentityVerified: verified,
			RootIdentity:     rootIdent,
		}, true
	}
	rec, _, err := files.EnsureNotebookContext(ctx, appDir, rawPath)
	if err != nil || !rec.IsActive() || !files.IsSafeNotebookID(rec.ID) || files.IsNotebookCleaningIn(appDir, rec.ID) {
		return NotebookInfo{}, false
	}
	verified, rootIdent := files.VerifyNotebookIdentity(ctx, appDir, rec)
	return NotebookInfo{
		ID:               rec.ID,
		Path:             rec.Path,
		PreviousPaths:    append([]string(nil), rec.PreviousPaths...),
		IdentityVerified: verified,
		RootIdentity:     rootIdent,
	}, true
}

func (s *Supervisor) notebooksFingerprint() string {
	return strings.Join(s.Notebooks(), "\x00")
}

func (s *Supervisor) ActiveNoteRel() string {
	if s.cfg.GetActiveNote == nil {
		return ""
	}
	activeAbs := strings.TrimSpace(s.cfg.GetActiveNote())
	nbRoot := s.NotebookRoot()
	if activeAbs == "" || nbRoot == "" {
		return ""
	}
	rootClean, err1 := filepath.Abs(nbRoot)
	noteClean, err2 := filepath.Abs(activeAbs)
	if err1 != nil || err2 != nil {
		return ""
	}
	rel, err := filepath.Rel(rootClean, noteClean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (s *Supervisor) CanPickDirectory() bool {
	return s.cfg.PickDirectory != nil
}

func (s *Supervisor) CanPickFile() bool {
	return s.cfg.PickFile != nil
}

func (s *Supervisor) PickDirectory(title string, onPicked func(path string)) {
	s.pickDirectory(title, "", onPicked)
}

func (s *Supervisor) PickFileForControl(pluginID, controlID, title string, extensions []string) {
	s.PickSurfaceFileForControl(pluginID, SurfaceSettingsPage, controlID, title, extensions)
}

func (s *Supervisor) PickSurfaceFileForControl(pluginID string, surface Surface, controlID, title string, extensions []string) {
	if !s.CanPickFile() {
		return
	}
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	s.mu.RLock()
	view := s.views[key]
	if view == nil {
		s.mu.RUnlock()
		return
	}
	current, _ := view.Values[controlID].(string)
	s.mu.RUnlock()
	if !filepath.IsAbs(current) {
		current = nbRoot
	}
	s.cfg.PickFile(title, current, extensions, func(p string) {
		if p == "" || s.NotebookRoot() != nbRoot {
			return
		}
		s.updateSurfaceControlValue(pluginID, nbRoot, surface, controlID, p, true)
		s.notifyChanged()
	})
}

func (s *Supervisor) PickDirectoryForControl(pluginID, controlID, title string) {
	s.PickSurfaceDirectoryForControl(pluginID, SurfaceSettingsPage, controlID, title)
}

func (s *Supervisor) PickSurfaceDirectoryForControl(pluginID string, surface Surface, controlID, title string) {
	if !s.CanPickDirectory() {
		return
	}
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	s.mu.RLock()
	view := s.views[key]
	if view == nil {
		s.mu.RUnlock()
		return
	}
	current, _ := view.Values[controlID].(string)
	s.mu.RUnlock()
	if !filepath.IsAbs(current) {
		current = nbRoot
	}
	s.pickDirectory(title, current, func(p string) {
		if s.NotebookRoot() != nbRoot {
			return
		}
		_ = s.GrantFSPath(pluginID, p, "picker:"+string(surface)+":"+controlID)
		s.updateSurfaceControlValue(pluginID, nbRoot, surface, controlID, p, true)
	})
}

// PickChecklistFolderForControl lets the user choose a folder for a checklist
// declared with add_folder. The folder is registered as a notebook (without
// switching to it) so host.notes.* accepts it, then appended to the control value.
func (s *Supervisor) PickChecklistFolderForControl(pluginID string, surface Surface, controlID, title string) {
	if !s.CanPickDirectory() {
		return
	}
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	s.mu.RLock()
	view := s.views[key]
	s.mu.RUnlock()
	if view == nil {
		return
	}
	s.pickDirectory(title, nbRoot, func(picked string) {
		if s.NotebookRoot() != nbRoot {
			return
		}
		abs, err := filepath.Abs(picked)
		if err != nil {
			return
		}
		if s.cfg.AddNotebook != nil {
			if err := s.cfg.AddNotebook(abs); err != nil {
				return
			}
		}
		_ = s.GrantFSPath(pluginID, abs, "checklist:"+string(surface)+":"+controlID)
		s.mu.RLock()
		var current []string
		if live := s.views[key]; live != nil {
			current, _ = StringSliceValue(live.Values[controlID])
		}
		s.mu.RUnlock()
		next := make([]string, 0, len(current)+1)
		for _, existing := range current {
			if existing == abs {
				return
			}
			next = append(next, existing)
		}
		next = append(next, abs)
		s.updateSurfaceControlValue(pluginID, nbRoot, surface, controlID, next, true)
	})
}

func (s *Supervisor) pickDirectory(title, defaultPath string, onPicked func(path string)) {
	if !s.CanPickDirectory() || onPicked == nil {
		return
	}
	s.cfg.PickDirectory(title, defaultPath, func(p string) {
		if p == "" {
			return
		}
		onPicked(p)
		s.notifyChanged()
	})
}

// GrantFSPath persists a directory or file authorization for pluginID under its apps-data dir.
func (s *Supervisor) GrantFSPath(pluginID, path, source string) error {
	if s == nil || strings.TrimSpace(pluginID) == "" {
		return errors.New("plugin ID is required")
	}
	var dataDir string
	s.mu.RLock()
	for _, a := range s.installed {
		if a.Manifest.ID == pluginID && strings.TrimSpace(a.DataDir) != "" {
			dataDir = a.DataDir
			break
		}
	}
	s.mu.RUnlock()
	if dataDir == "" && s.store != nil && strings.TrimSpace(s.store.DataRoot) != "" {
		dataDir = filepath.Join(s.store.DataRoot, pluginID)
	}
	if dataDir == "" {
		return errors.New("plugin data directory unavailable")
	}
	return GrantFSPath(dataDir, path, source)
}

func (s *Supervisor) notifyChanged() {
	s.viewEpoch.Add(1)
	if s.cfg.OnChanged != nil {
		s.cfg.OnChanged()
	}
}

func (s *Supervisor) notifyRedraw() {
	s.viewEpoch.Add(1)
	if s.cfg.OnRedraw != nil {
		s.cfg.OnRedraw()
		return
	}
	s.notifyChanged()
}

// NotifyRedraw requests a lightweight UI redraw without rescanning the notebook.
func (s *Supervisor) NotifyRedraw() {
	s.notifyRedraw()
}

// MenubarChanged returns a coalescing notification channel signaled whenever
// enabled menu bar items or dynamic menu bar overlays may have changed.
func (s *Supervisor) MenubarChanged() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.menubarChangedCh
}

// SystemEventSubscribersChanged returns a coalescing notification channel
// signaled whenever the set of installed or enabled plugins changes.
func (s *Supervisor) SystemEventSubscribersChanged() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.systemEventSubscribersCh
}

// HasSystemEventSubscribers reports whether any enabled runtime plugin subscribes to events:system.
func (s *Supervisor) HasSystemEventSubscribers() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.stopping {
		return false
	}
	for i := range s.installed {
		app := &s.installed[i]
		if !app.Enabled || app.Manifest.IsDeclarativeOnly() {
			continue
		}
		if app.Manifest.HasPermission(PermEventsSystem) {
			return true
		}
	}
	return false
}

func (s *Supervisor) notifyMenubarChanged() {
	if s == nil || s.menubarChangedCh == nil {
		return
	}
	select {
	case s.menubarChangedCh <- struct{}{}:
	default:
	}
}

func (s *Supervisor) notifySystemEventSubscribersChanged() {
	if s == nil || s.systemEventSubscribersCh == nil {
		return
	}
	select {
	case s.systemEventSubscribersCh <- struct{}{}:
	default:
	}
}

// ScheduleLiveRefresh marks pluginID's settings page as actively displayed and schedules a one-shot
// background render tick after intervalMs. When the user navigates away, the timer
// expires without rescheduling.
func (s *Supervisor) ScheduleLiveRefresh(pluginID string, intervalMs int) {
	s.ScheduleSurfaceLiveRefresh(pluginID, SurfaceSettingsPage, intervalMs)
}

// ScheduleSurfaceLiveRefresh marks one plugin surface as actively displayed and schedules
// a one-shot background render tick after intervalMs.
func (s *Supervisor) ScheduleSurfaceLiveRefresh(pluginID string, surface Surface, intervalMs int) {
	if intervalMs < 500 || intervalMs > 60000 {
		return
	}
	interval := time.Duration(intervalMs) * time.Millisecond
	now := time.Now()
	sKey := surfaceKey{pluginID: pluginID, surface: surface}

	s.mu.Lock()
	s.liveViewedAt[sKey] = now
	s.liveIntervals[sKey] = interval
	if rt := s.runtimes[pluginID]; rt != nil {
		rt.touchActivity()
	}
	if _, scheduled := s.liveTimers[sKey]; scheduled {
		s.mu.Unlock()
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(interval, func() {
		s.runLiveRefreshTick(pluginID, surface, interval, &timer)
	})
	s.liveTimers[sKey] = timer
	s.mu.Unlock()
}

func (s *Supervisor) stopLiveTimerLocked(sKey surfaceKey) {
	if t, ok := s.liveTimers[sKey]; ok {
		t.Stop()
		delete(s.liveTimers, sKey)
	}
	delete(s.liveViewedAt, sKey)
	delete(s.liveIntervals, sKey)
}

func (s *Supervisor) stopLiveTimersForPluginLocked(pluginID string) {
	for k := range s.liveTimers {
		if k.pluginID == pluginID {
			s.stopLiveTimerLocked(k)
		}
	}
	for k := range s.liveViewedAt {
		if k.pluginID == pluginID {
			delete(s.liveViewedAt, k)
			delete(s.liveIntervals, k)
		}
	}
}

// runLiveRefreshTick keeps its timer registered until it finishes, so a slow
// plugin gets at most one pending refresh per surface instead of a pile-up.
func (s *Supervisor) runLiveRefreshTick(pluginID string, surface Surface, interval time.Duration, self **time.Timer) {
	sKey := surfaceKey{pluginID: pluginID, surface: surface}
	defer func() {
		s.mu.Lock()
		if s.liveTimers[sKey] == *self {
			delete(s.liveTimers, sKey)
		}
		s.mu.Unlock()
	}()
	maxIdle := max(interval*2, 2500*time.Millisecond)
	s.mu.Lock()
	lastViewed := s.liveViewedAt[sKey]
	if lastViewed.IsZero() || time.Since(lastViewed) > maxIdle {
		delete(s.liveViewedAt, sKey)
		delete(s.liveIntervals, sKey)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if !s.IsPluginEnabled(pluginID) {
		return
	}

	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unlock, err := s.lockPluginRPCContext(ctx, pluginID)
	if err != nil {
		return
	}
	defer unlock()

	s.mu.RLock()
	vs := s.views[key]
	if vs == nil || vs.Loading || vs.BusyAction != "" || vs.Page == nil {
		s.mu.RUnlock()
		return
	}
	seq := vs.editSeq
	draftVals := pendingDraftValuesLocked(vs)
	s.mu.RUnlock()

	rt, err := s.ensureRuntime(ctx, pluginID, nbRoot)
	if err != nil {
		return
	}
	rt.SetNotebookRoot(nbRoot)
	rt.SetActiveNote(s.activeNoteFor(nbRoot))

	page, returnedVals, err := rt.RenderWithValuesResult(ctx, surface, draftVals)
	if err != nil || page == nil {
		return
	}
	if draftVals == nil {
		returnedVals = nil
	}

	s.mu.Lock()
	if cur := s.views[key]; cur == vs && !cur.Loading && cur.BusyAction == "" && cur.editSeq == seq {
		cur.Page = page
		cur.lastLocale = rt.locale()
		if !cur.errorFromBg && cur.RetryKind != RetryKindAction {
			cur.Error = ""
			cur.RetryKind = RetryKindNone
		}
		mergePageValuesUpToSeq(cur, page, returnedVals, seq, true)
	}
	s.mu.Unlock()
	s.notifyRedraw()
}

func pendingDraftValuesLocked(vs *PluginViewState) map[string]any {
	if vs == nil || len(vs.editedControls) == 0 || len(vs.Values) == 0 {
		return nil
	}
	out := make(map[string]any, len(vs.editedControls))
	for k := range vs.editedControls {
		if v, ok := vs.Values[k]; ok {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Supervisor) Catalog() *StoreIndex {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.catalog
}

func (s *Supervisor) Installed() []InstalledApp {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]InstalledApp, len(s.installed))
	copy(out, s.installed)
	return out
}

// EnabledTelemetryPluginIDs returns enabled official store plugin IDs and folds
// any enabled local or unofficial custom plugins into a single "custom" marker.
func (s *Supervisor) EnabledTelemetryPluginIDs() []string {
	s.mu.RLock()
	catalog := s.catalog
	installed := append([]InstalledApp(nil), s.installed...)
	s.mu.RUnlock()

	officialEntries := make(map[string]StoreAppEntry)
	if catalog != nil {
		for _, entry := range catalog.Apps {
			if entry.ID != "" {
				officialEntries[entry.ID] = entry
			}
		}
	}

	var out []string
	seen := make(map[string]bool)
	hasCustom := false
	for _, inst := range installed {
		if !inst.Enabled {
			continue
		}
		id := strings.TrimSpace(inst.Manifest.ID)
		entry, ok := officialEntries[id]
		if ok && s.store != nil && s.store.MatchesOfficialSource(inst, entry) {
			norm := strings.ToLower(id)
			if !seen[norm] {
				seen[norm] = true
				out = append(out, norm)
			}
		} else {
			hasCustom = true
		}
	}
	if hasCustom && !seen["custom"] {
		out = append(out, "custom")
	}
	slices.Sort(out)
	return out
}

func (s *Supervisor) GetInstalled(pluginID string) (InstalledApp, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.installed {
		if a.Manifest.ID == pluginID {
			return a, true
		}
	}
	return InstalledApp{}, false
}

func (s *Supervisor) IsInstalled(pluginID string) bool {
	_, ok := s.GetInstalled(pluginID)
	return ok
}

func (s *Supervisor) IsPluginEnabled(pluginID string) bool {
	inst, ok := s.GetInstalled(pluginID)
	return ok && inst.Enabled
}

// SetPluginEnabled toggles an installed plugin's enabled state, shutting down its
// background runtime immediately when disabled.
func (s *Supervisor) SetPluginEnabled(pluginID string, enabled bool) {
	s.mu.Lock()
	if !enabled && s.isPluginBusyLocked(pluginID) {
		s.mu.Unlock()
		return
	}
	for _, inst := range s.installed {
		if inst.Manifest.ID == pluginID && inst.NeedsUpdate {
			s.mu.Unlock()
			return
		}
	}
	if err := s.store.SetEnabled(pluginID, enabled); err != nil {
		s.mu.Unlock()
		return
	}
	var rt *Runtime
	changed := false
	for i := range s.installed {
		if s.installed[i].Manifest.ID == pluginID {
			if s.installed[i].Enabled != enabled {
				s.installed[i].Enabled = enabled
				changed = true
			}
		}
	}
	if changed {
		s.installEpoch[pluginID]++
		s.contributionEpoch.Add(1)
	}
	if !enabled {
		rt = s.runtimes[pluginID]
		delete(s.runtimes, pluginID)
		s.stopLiveTimersForPluginLocked(pluginID)
		s.deleteViewsForPluginLocked(pluginID)
	}
	var langSnap []InstalledApp
	var langSeq uint64
	var ignoredDirsChanged bool
	if changed || rt != nil {
		langSnap = append([]InstalledApp(nil), s.installed...)
		langSeq = NextLanguageSyncSeq()
		ignoredDirsChanged = s.refreshIgnoredDirsLocked()
	}
	s.mu.Unlock()
	s.notifyIgnoredDirsChanged(ignoredDirsChanged)

	if rt != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Shutdown(ctx)
			s.triggerMemoryRelease()
		}()
	}
	if enabled {
		invalidateFileIconPackCache()
		s.warmupPluginAsync(pluginID)
	} else {
		invalidateFileIconPackCache()
		s.refreshThemes(pluginID)
		s.closeStageForPlugin(pluginID)
		if changed {
			s.clearPluginScheduler(pluginID)
			go s.clearInactiveSystemBadge(pluginID)
		}
	}
	if changed || rt != nil {
		s.syncActiveLanguagesAndViewers(langSnap, langSeq)
		s.notifyChanged()
	}
	if changed {
		s.notifyMenubarChanged()
		s.notifySystemEventSubscribersChanged()
	}
}

// WarmupAppearancePluginsAsync initializes enabled UI plugins (appearance sections,
// backdrops, sidebar extensions, status items, titlebar buttons) so host UI
// surfaces stay in sync on startup and notebook switches without waiting for
// the user to open settings. Plugins that only push persisted preferences
// (like editor background or hidden titlebar slots) skip re-spawning once
// warmed up for their installed version; plugins with in-memory dynamic
// surfaces (status items, titlebar buttons, sidebar sections/badges) warm up
// for the active notebook scope.
func (s *Supervisor) WarmupAppearancePluginsAsync() {
	if s == nil {
		return
	}
	s.mu.RLock()
	installed := append([]InstalledApp(nil), s.installed...)
	s.mu.RUnlock()
	for _, inst := range installed {
		if !inst.Enabled || !shouldAutoWarmupPlugin(inst.Manifest) {
			continue
		}
		if !inst.Manifest.HasDeclaredPermission(PermUISidebar) && !needsTransientUISync(inst.Manifest) &&
			s.contrib != nil && s.contrib.isWarmedUp(inst.Manifest.ID, inst.Manifest.Version) {
			continue
		}
		s.warmupPluginAsync(inst.Manifest.ID)
	}
}

// OnNotebookSwitched clears in-memory per-notebook transient UI overrides
// (titlebar badges/active highlights and status bar overrides), closes active
// plugin dialogs tied to the previous notebook, advances the notebook epoch,
// and re-warms enabled UI plugins for the newly active notebook scope.
func (s *Supervisor) OnNotebookSwitched() {
	if s == nil {
		return
	}
	s.notebookEpoch.Add(1)
	if s.cfg.UI != nil {
		s.cfg.UI.CloseDialog("", "")
	}
	if s.contrib != nil {
		s.contrib.clearTransientOverrides()
	}
	s.notifyChanged()
	s.notifyMenubarChanged()
	s.notifySystemEventSubscribersChanged()
	s.WarmupAppearancePluginsAsync()
}

func shouldAutoWarmupPlugin(m Manifest) bool {
	if m.IsDeclarativeOnly() {
		return false
	}
	if m.EffectiveCategory() == CategoryAppearance || m.HasDeclaredPermission(PermUISidebar) {
		return true
	}
	if m.Contributes == nil {
		return false
	}
	if len(m.Contributes.Backdrops) > 0 ||
		len(m.Contributes.BlockDecorators) > 0 ||
		len(m.Contributes.Themes) > 0 ||
		len(m.Contributes.Stages) > 0 ||
		len(m.Contributes.SidebarSections) > 0 ||
		len(m.Contributes.FileBadges) > 0 ||
		len(m.Contributes.FileIcons) > 0 ||
		len(m.Contributes.IgnoredDirs) > 0 ||
		len(m.Contributes.StatusItems) > 0 ||
		len(m.Contributes.TitlebarButtons) > 0 ||
		len(m.Contributes.MenubarItems) > 0 {
		return true
	}
	for _, sec := range m.Contributes.SettingsSections {
		if sec.Tab == "appearance" {
			return true
		}
	}
	return false
}

func needsTransientUISync(m Manifest) bool {
	if m.IsDeclarativeOnly() || m.Contributes == nil {
		return false
	}
	return len(m.Contributes.StatusItems) > 0 ||
		len(m.Contributes.SidebarSections) > 0 ||
		len(m.Contributes.FileBadges) > 0 ||
		len(m.Contributes.FileIcons) > 0 ||
		len(m.Contributes.IgnoredDirs) > 0 ||
		len(m.Contributes.TitlebarButtons) > 0
}

// warmupPluginAsync initializes a newly installed or enabled UI plugin in the
// background so its plugin.initialize hook can sync host UI state (such as
// editor backdrops, sidebar badges, status text, or titlebar badges) without
// waiting for the user to open the plugin's settings page.
func (s *Supervisor) warmupPluginAsync(pluginID string) {
	if s == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	inst, ok := s.GetInstalled(pluginID)
	if !ok || !inst.Enabled || inst.Manifest.IsDeclarativeOnly() {
		return
	}
	if !shouldAutoWarmupPlugin(inst.Manifest) &&
		(inst.Manifest.Contributes == nil || len(inst.Manifest.Contributes.SettingsSections) == 0) {
		return
	}
	version := inst.Manifest.Version
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		unlock, err := s.lockPluginRPCContext(ctx, pluginID)
		if err != nil {
			return
		}
		defer unlock()
		if !s.IsPluginEnabled(pluginID) {
			return
		}
		nbRoot := s.NotebookRoot()
		if rt, err := s.ensureRuntime(ctx, pluginID, nbRoot); err == nil {
			if s.contrib != nil {
				s.contrib.markWarmedUp(pluginID, version)
			}
			s.primeSettingsPageLocked(ctx, rt, pluginID, nbRoot)
		}
	}()
}

func (s *Supervisor) StoreStatus() (refreshing bool, installingID string, errMsg string, notice string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storeRefreshing, s.installingID, s.storeErr, s.storeNotice
}

// IsInstalling reports whether pluginID is being installed or updated, either
// in its own parallel install or as the current step of Update All.
func (s *Supervisor) IsInstalling(pluginID string) bool {
	if pluginID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storeInstalling[pluginID] || s.installingID == pluginID
}

// StoreBusy reports whether any install, update or uninstall is running.
// Exclusive operations (Update All, manual/dev installs) wait for it.
func (s *Supervisor) StoreBusy() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storeBusyLocked()
}

func (s *Supervisor) storeBusyLocked() bool {
	return s.installingID != "" || len(s.storeInstalling) > 0
}

// clearReplacingLocked clears replacingID only when it belongs to one of ids,
// so one finished install never clobbers another plugin's in-flight replace.
func (s *Supervisor) clearReplacingLocked(ids ...string) string {
	for _, id := range ids {
		if id != "" && s.replacingID == id {
			s.replacingID = ""
			return id
		}
	}
	return ""
}

// IsBatchUpdating reports whether an Update All operation is in progress.
func (s *Supervisor) IsBatchUpdating() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.batchUpdating
}

// InstallProgress returns the current install/update progress [0, 1], start
// timestamp, and active flag for pluginID.
func (s *Supervisor) InstallProgress(pluginID string) (progress float32, startedAt time.Time, active bool) {
	if pluginID == "" {
		return 0, time.Time{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.storeInstalling[pluginID] && s.installingID != pluginID {
		return 0, time.Time{}, false
	}
	return s.installProgress[pluginID], s.installStartedAt[pluginID], true
}

// BatchUpdateProgress returns the aggregate progress [0, 1], completed count,
// total count, batch start time, and active flag for an active Update All run.
func (s *Supervisor) BatchUpdateProgress() (progress float32, completed, total int, startedAt time.Time, active bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.batchUpdating {
		return 0, 0, 0, time.Time{}, false
	}
	total = s.batchTotal
	completed = s.batchCompleted
	startedAt = s.batchStartedAt
	if total <= 0 {
		return 0.1, completed, total, startedAt, true
	}
	cur := s.installProgress[s.installingID]
	progress = (float32(completed) + cur) / float32(total)
	if progress < 0 {
		progress = 0
	} else if progress > 1 {
		progress = 1
	}
	return progress, completed, total, startedAt, true
}

func (s *Supervisor) setInstallProgress(pluginID string, p float32) {
	if pluginID == "" {
		return
	}
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	now := time.Now()
	s.mu.Lock()
	if !s.storeInstalling[pluginID] && s.installingID != pluginID {
		s.mu.Unlock()
		return
	}
	prev := s.installProgress[pluginID]
	if p <= prev {
		s.mu.Unlock()
		return
	}
	s.installProgress[pluginID] = p
	last := s.installLastNotify[pluginID]
	shouldNotify := last.IsZero() || now.Sub(last) >= 32*time.Millisecond || p-prev >= 0.05 || p >= 0.94
	if shouldNotify {
		s.installLastNotify[pluginID] = now
	}
	s.mu.Unlock()
	if shouldNotify {
		s.notifyChanged()
	}
}

func (s *Supervisor) clearInstallProgressLocked(pluginID string) {
	delete(s.installProgress, pluginID)
	delete(s.installStartedAt, pluginID)
	delete(s.installLastNotify, pluginID)
}

func (s *Supervisor) ClearStoreMessage() {
	s.mu.Lock()
	if s.storeErr == "" && s.storeNotice == "" {
		s.mu.Unlock()
		return
	}
	s.storeErr = ""
	s.storeNotice = ""
	s.mu.Unlock()
	s.notifyChanged()
}

func (s *Supervisor) RefreshCatalogAsync() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.storeRefreshing = true
	s.storeErr = ""
	s.catalogInteractive = true
	if !s.catalogFetching {
		s.startCatalogRefreshLocked()
	}
	s.mu.Unlock()
	s.notifyChanged()
}

// RefreshCatalogIfStaleAsync silently refreshes the remote App Store catalog
// when no fetch is in progress and the last successful fetch is older than
// maxAge. It keeps storeRefreshing false and suppresses error banners so
// Settings sidebars can surface update badges before the user clicks App Store.
func (s *Supervisor) RefreshCatalogIfStaleAsync(maxAge time.Duration) {
	if s.cfg.IsOnline != nil && !s.cfg.IsOnline() {
		return
	}
	s.mu.Lock()
	if s.stopping || s.catalogFetching {
		s.mu.Unlock()
		return
	}
	if age := time.Since(s.catalogRefreshedAt); age >= 0 && age < maxAge {
		s.mu.Unlock()
		return
	}
	s.catalogInteractive = false
	s.startCatalogRefreshLocked()
	s.mu.Unlock()
}

// StartCatalogAutoRefresh schedules a silent startup check and periodic
// background catalog refreshes so plugin update counts stay current without
// waiting for the user to click the App Store tab.
func (s *Supervisor) StartCatalogAutoRefresh() {
	s.catalogAutoOnce.Do(func() {
		go func() {
			// Keep the periodic schedule across launches. Entering Settings
			// still uses the shorter interactive refresh threshold.
			s.mu.RLock()
			age := time.Since(s.catalogRefreshedAt)
			s.mu.RUnlock()
			wait := catalogAutoRefreshDelay
			if age >= 0 && age < catalogAutoRefreshInterval {
				wait = max(wait, catalogAutoRefreshInterval-age)
			}
			delay := time.NewTimer(wait)
			select {
			case <-delay.C:
				s.RefreshCatalogIfStaleAsync(catalogAutoRefreshMinAge)
			case <-s.bgCtx.Done():
				delay.Stop()
				return
			}
			ticker := time.NewTicker(catalogAutoRefreshInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					s.RefreshCatalogIfStaleAsync(catalogAutoRefreshMinAge)
				case <-s.bgCtx.Done():
					return
				}
			}
		}()
	})
}

func formatStoreError(err error, locale string) string {
	if err == nil {
		return ""
	}
	isEn := normalizeLocale(locale) == "en"
	var netWrap *storeNetworkError
	if errors.As(err, &netWrap) {
		var netErr net.Error
		if errors.Is(netWrap, context.DeadlineExceeded) || (errors.As(netWrap, &netErr) && netErr.Timeout()) {
			if isEn {
				return "Download timed out. Check your connection and try again."
			}
			return "网络请求超时，请检查网络后重试"
		}
		if isEn {
			return "Network connection interrupted. Please try again."
		}
		return "网络连接中断，下载失败，请稍后重试"
	}
	var permErr *PermissionEscalationError
	if errors.As(err, &permErr) {
		labels := make([]string, 0, len(permErr.Added))
		for _, p := range permErr.Added {
			labels = append(labels, PermissionLabel(p, locale))
		}
		if permErr.SourceChanged {
			if len(labels) == 0 {
				if isEn {
					return "Plugin source changed and requires confirmation before replacing"
				}
				return "插件来源已变更，替换前需要先确认"
			}
			if isEn {
				return fmt.Sprintf("Plugin source changed and requires confirmation: %s", strings.Join(labels, ", "))
			}
			return fmt.Sprintf("插件来源已变更，需重新确认权限：%s", strings.Join(labels, "、"))
		}
		if isEn {
			return fmt.Sprintf("New permissions require confirmation: %s", strings.Join(labels, ", "))
		}
		return fmt.Sprintf("新增权限需要先确认：%s", strings.Join(labels, "、"))
	}
	return err.Error()
}

func (s *Supervisor) startCatalogRefreshLocked() {
	s.catalogFetching = true

	go func() {
		totalTimeout := time.Duration(max(len(s.store.IndexURLs), 2))*6*time.Second + 2*time.Second
		parentCtx := s.bgCtx
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(parentCtx, totalTimeout)
		defer cancel()
		idx, err := s.store.RefreshCatalog(ctx)
		locale := s.Locale()
		s.mu.Lock()
		wasInteractive := s.catalogInteractive
		s.catalogFetching = false
		s.storeRefreshing = false
		s.catalogInteractive = false
		if idx != nil {
			s.catalog = idx
		}
		if err == nil {
			s.catalogRefreshedAt = time.Now()
		}
		if err != nil && wasInteractive && (idx == nil || len(idx.Apps) == 0) {
			s.storeErr = formatStoreError(err, locale)
		}
		s.mu.Unlock()
		if wasInteractive || idx != nil {
			s.notifyChanged()
		}
	}()
}

func (s *Supervisor) InstallEntryAsync(entry StoreAppEntry, onInstalled func(pluginID string)) {
	_, wasUpdate := s.GetInstalled(entry.ID)
	s.startInstallAsync(entry.ID, wasUpdate, func(ctx context.Context) (*InstalledApp, error) {
		return s.store.InstallEntryExplicit(ctx, entry)
	}, onInstalled)
}

// InstallEntryConfirmedAsync installs or updates a catalog entry after the user
// has approved approvedPermissions (or when no sensitive permissions are added).
func (s *Supervisor) InstallEntryConfirmedAsync(entry StoreAppEntry, approvedPermissions []Permission, allowSourceChange bool, onInstalled func(pluginID string)) bool {
	_, wasUpdate := s.GetInstalled(entry.ID)
	approvedCopy := append([]Permission(nil), approvedPermissions...)
	return s.startInstallAsync(entry.ID, wasUpdate, func(ctx context.Context) (*InstalledApp, error) {
		return s.store.InstallEntryConfirmed(ctx, entry, approvedCopy, allowSourceChange)
	}, onInstalled)
}

// UpdateEntriesAsync sequentially updates all provided store entries that do
// not introduce new sensitive permissions. Any entries that require new
// permissions are skipped and returned via onDone so the UI can prompt the user.
func (s *Supervisor) UpdateEntriesAsync(entries []StoreAppEntry, onInstalled func(pluginID string), onDone func(escalated []StoreAppEntry)) {
	s.mu.Lock()
	if s.stopping || s.storeBusyLocked() {
		s.mu.Unlock()
		return
	}
	devIDs := make(map[string]bool)
	for _, app := range s.installed {
		if app.Dev {
			devIDs[app.Manifest.ID] = true
		}
	}
	queue := make([]StoreAppEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.ID == "" || entry.ID == DiagnosticsPluginID || devIDs[entry.ID] || s.isPluginBusyLocked(entry.ID) {
			continue
		}
		queue = append(queue, entry)
	}
	if len(queue) == 0 {
		s.mu.Unlock()
		if onDone != nil {
			onDone(nil)
		}
		return
	}
	s.batchUpdating = true
	s.batchTotal = len(queue)
	s.batchCompleted = 0
	s.batchStartedAt = time.Now()
	s.installingID = queue[0].ID
	s.installProgress[queue[0].ID] = 0.08
	s.installStartedAt[queue[0].ID] = s.batchStartedAt
	s.storeErr = ""
	s.storeNotice = ""
	s.mu.Unlock()
	s.notifyChanged()

	go func() {
		updated := 0
		var failedMsgs []string
		var escalated []StoreAppEntry
		for _, entry := range queue {
			s.mu.Lock()
			if s.stopping {
				s.mu.Unlock()
				break
			}
			s.installingID = entry.ID
			s.installProgress[entry.ID] = 0.08
			s.installStartedAt[entry.ID] = time.Now()
			s.mu.Unlock()
			s.notifyChanged()

			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			ctx = WithInstallProgress(ctx, func(p float32) {
				s.setInstallProgress(entry.ID, p)
			})
			inst, err := s.store.UpdateEntryNoEscalation(ctx, entry)
			cancel()

			s.mu.Lock()
			s.clearInstallProgressLocked(entry.ID)
			s.batchCompleted++
			if err != nil {
				if s.stopping {
					s.mu.Unlock()
					break
				}
				var reloadTargets []viewKey
				if s.replacingID == entry.ID {
					s.replacingID = ""
					reloadTargets = s.recoverViewsAfterReplaceLocked(entry.ID)
				}
				s.mu.Unlock()
				for _, k := range reloadTargets {
					go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
				}
				var permErr *PermissionEscalationError
				if errors.As(err, &permErr) {
					escalated = append(escalated, entry)
					continue
				}
				failedMsgs = append(failedMsgs, fmt.Sprintf("%s: %s", entry.ID, formatStoreError(err, s.Locale())))
				continue
			}

			s.clearReplacingLocked(entry.ID, inst.Manifest.ID)
			affectsDirs, affectsFormats := s.applyUpdatedPluginLocked(*inst)
			ignoredDirsChanged := affectsDirs && s.refreshIgnoredDirsLocked()
			updated++
			if s.stopping {
				s.mu.Unlock()
				break
			}
			var langSnap []InstalledApp
			var langSeq uint64
			if affectsFormats {
				langSnap = slices.Clone(s.installed)
				langSeq = NextLanguageSyncSeq()
			}
			s.mu.Unlock()
			s.notifyIgnoredDirsChanged(ignoredDirsChanged)
			if affectsFormats {
				s.syncActiveLanguagesAndViewers(langSnap, langSeq)
			}

			if onInstalled != nil {
				onInstalled(inst.Manifest.ID)
			}
			invalidateFileIconPackCache()
			s.refreshThemes(inst.Manifest.ID)
			s.warmupPluginAsync(inst.Manifest.ID)
			s.notifyChanged()
			s.notifyMenubarChanged()
			s.notifySystemEventSubscribersChanged()
		}

		if updated > 0 && !s.isStopping() {
			s.reconcileBatchUpdates()
		}
		s.mu.Lock()
		s.clearInstallProgressLocked(s.installingID)
		s.batchUpdating = false
		s.batchTotal = 0
		s.batchCompleted = 0
		s.batchStartedAt = time.Time{}
		s.installingID = ""
		prevReplacing := s.replacingID
		s.replacingID = ""
		if s.stopping {
			s.mu.Unlock()
			s.notifyChanged()
			return
		}
		var reloadTargets []viewKey
		if prevReplacing != "" {
			reloadTargets = s.recoverViewsAfterReplaceLocked(prevReplacing)
		}
		locale := s.Locale()
		isEn := normalizeLocale(locale) == "en"
		var summaryMsg string
		if updated > 0 {
			if isEn {
				if updated == 1 {
					summaryMsg = "Updated 1 plugin"
				} else {
					summaryMsg = fmt.Sprintf("Updated %d plugins", updated)
				}
			} else {
				summaryMsg = fmt.Sprintf("已更新 %d 个插件", updated)
			}
		}
		var errBody string
		if len(failedMsgs) > 0 {
			errBody = strings.Join(failedMsgs, "; ")
			s.storeErr = errBody
		}
		s.mu.Unlock()

		if updated > 0 && errBody == "" {
			s.NotifyHost(ToastRequest{
				Message: summaryMsg,
				Tone:    "success",
			})
		} else if updated > 0 && errBody != "" {
			s.NotifyHost(ToastRequest{
				Message: summaryMsg,
				Body:    errBody,
				Tone:    "warning",
			})
		} else if errBody != "" {
			failTitle := "插件更新失败"
			if isEn {
				failTitle = "Plugin update failed"
			}
			s.NotifyHost(ToastRequest{
				Message: failTitle,
				Body:    errBody,
				Tone:    "error",
			})
		}
		if onDone != nil {
			onDone(escalated)
		}
		for _, k := range reloadTargets {
			go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
		}
		s.notifyChanged()
	}()
}

func (s *Supervisor) InstallFromSourceAsync(spec string, onInstalled func(pluginID string)) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return
	}
	s.startInstallAsync("__manual__", false, func(ctx context.Context) (*InstalledApp, error) {
		return s.store.InstallFromSourceExplicit(ctx, spec)
	}, onInstalled)
}

// StageManualInstallAsync downloads/copies and validates a manual plugin source
// without installing it. If no sensitive permissions require confirmation it
// commits immediately; otherwise it hands the staged package to onNeedsConfirm.
func (s *Supervisor) StageManualInstallAsync(spec string, onNeedsConfirm func(*StagedPlugin), onInstalled func(pluginID string)) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return false
	}
	s.mu.Lock()
	if s.stopping || s.storeBusyLocked() {
		s.mu.Unlock()
		return false
	}
	s.installingID = "__manual__"
	s.storeErr = ""
	s.storeNotice = ""
	s.mu.Unlock()
	s.notifyChanged()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		staged, err := s.store.StageManualSource(ctx, spec)
		if err != nil {
			s.finishInstallAsync("__manual__", nil, err, nil, false)
			return
		}
		if !staged.NeedsConfirmation() {
			s.mu.Lock()
			stopping := s.stopping
			if stopping {
				s.installingID = ""
				s.replacingID = ""
			}
			s.mu.Unlock()
			if stopping {
				staged.Cleanup()
				return
			}
			var approved []Permission
			if staged.Previous != nil {
				approved = staged.Previous.Permissions
			}
			inst, commitErr := s.store.CommitStagedPlugin(staged, approved)
			s.finishInstallAsync("__manual__", inst, commitErr, onInstalled, staged.IsUpdate)
			return
		}
		s.mu.Lock()
		stopping := s.stopping
		s.installingID = ""
		s.replacingID = ""
		s.mu.Unlock()
		if stopping || onNeedsConfirm == nil {
			staged.Cleanup()
			s.notifyChanged()
			return
		}
		onNeedsConfirm(staged)
		s.notifyChanged()
	}()
	return true
}

// CommitStagedInstallAsync installs a previously staged manual plugin after
// user permission confirmation. Returns false if another install is active.
func (s *Supervisor) CommitStagedInstallAsync(staged *StagedPlugin, approvedPermissions []Permission, onInstalled func(pluginID string)) bool {
	if staged == nil {
		return false
	}
	approvedCopy := append([]Permission(nil), approvedPermissions...)
	return s.startInstallAsync(staged.Manifest.ID, staged.IsUpdate, func(_ context.Context) (*InstalledApp, error) {
		return s.store.CommitStagedPlugin(staged, approvedCopy)
	}, onInstalled)
}

func (s *Supervisor) startInstallAsync(
	installingKey string,
	wasUpdate bool,
	install func(context.Context) (*InstalledApp, error),
	onInstalled func(pluginID string),
) bool {
	exclusive := strings.HasPrefix(installingKey, "__")
	s.mu.Lock()
	if s.stopping || s.installingID != "" || s.storeInstalling[installingKey] {
		s.mu.Unlock()
		return false
	}
	if exclusive {
		if len(s.storeInstalling) > 0 {
			s.mu.Unlock()
			return false
		}
		s.installingID = installingKey
	} else {
		s.storeInstalling[installingKey] = true
	}
	s.installProgress[installingKey] = 0.08
	s.installStartedAt[installingKey] = time.Now()
	s.storeErr = ""
	s.storeNotice = ""
	s.mu.Unlock()
	s.notifyChanged()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		ctx = WithInstallProgress(ctx, func(p float32) {
			s.setInstallProgress(installingKey, p)
		})
		inst, err := install(ctx)
		s.finishInstallAsync(installingKey, inst, err, onInstalled, wasUpdate)
	}()
	return true
}

func (s *Supervisor) invalidateInstalledPluginLocked(id string) {
	s.installEpoch[id]++
	delete(s.runtimes, id)
	s.deleteViewsForPluginLocked(id)
}

// Publish each committed plugin before its hot-install callbacks. Other plugins
// keep their current switches, views and runtimes until their own update.
func (s *Supervisor) applyUpdatedPluginLocked(app InstalledApp) (affectsDirs, affectsFormats bool) {
	id := app.Manifest.ID
	if app.nativeCollaboration {
		app.Manifest.Name = collaborationEntry.Name
	}
	providesFormats := func(c *Contributes) bool {
		return c != nil && (len(c.Languages) > 0 || len(c.FileViewers) > 0)
	}
	affectsFormats = providesFormats(app.Manifest.Contributes)
	affectsDirs = len(s.runtimeIgnoredDirs[id]) > 0 ||
		(app.Manifest.Contributes != nil && len(app.Manifest.Contributes.IgnoredDirs) > 0)
	i := 0
	for i < len(s.installed) && s.installed[i].Manifest.ID != id {
		i++
	}
	if i == len(s.installed) {
		s.installed = append(s.installed, app)
	} else {
		prev := s.installed[i].Manifest.Contributes
		affectsFormats = affectsFormats || providesFormats(prev)
		affectsDirs = affectsDirs || (prev != nil && len(prev.IgnoredDirs) > 0)
		s.installed[i] = app
	}
	s.store.refreshEnabled(s.installed[i : i+1])
	s.contributionEpoch.Add(1)
	s.invalidateInstalledPluginLocked(id)
	return affectsDirs, affectsFormats
}

// Keep the batch exclusive through the final disk scan. ListInstalled takes
// installMu, so it must run outside s.mu (beforeReplace takes them in reverse).
func (s *Supervisor) reconcileBatchUpdates() {
	installed, err := s.store.ListInstalled()
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	langSnap := s.applyInstalledLocked(nil, "", installed, err)
	langSeq := NextLanguageSyncSeq()
	ignoredDirsChanged := s.refreshIgnoredDirsLocked()
	s.mu.Unlock()
	s.notifyIgnoredDirsChanged(ignoredDirsChanged)
	s.syncActiveLanguagesAndViewers(langSnap, langSeq)
}

func (s *Supervisor) applyInstalledLocked(inst *InstalledApp, removedID string, installedList []InstalledApp, scanErr error) []InstalledApp {
	if scanErr == nil {
		s.store.refreshEnabled(installedList)
		s.installed = installedList
		if inst != nil {
			s.invalidateInstalledPluginLocked(inst.Manifest.ID)
		}
	} else {
		// Preserve unrelated plugins. Batch updates already published each commit.
		files.LogWarnf("list installed plugins after change: %v", scanErr)
		if inst != nil {
			s.applyUpdatedPluginLocked(*inst)
		} else if removedID != "" {
			s.installed = slices.DeleteFunc(s.installed, func(app InstalledApp) bool {
				return app.Manifest.ID == removedID
			})
		}
	}
	s.contributionEpoch.Add(1)
	return slices.Clone(s.installed)
}

func (s *Supervisor) finishInstallAsync(installingKey string, inst *InstalledApp, err error, onInstalled func(pluginID string), wasUpdate bool) {
	// 用户亲手装的（AI 创建、开发目录、链接/本地导入）一律启用；商店后台更新保留原开关。
	if err == nil && inst != nil && (installingKey == "__dev__" || installingKey == "__manual__") &&
		inst.Manifest.ID != DiagnosticsPluginID && !inst.NeedsUpdate && !s.store.IsEnabled(inst.Manifest.ID) {
		if s.store.SetEnabled(inst.Manifest.ID, true) == nil {
			inst.Enabled = true
		}
	}
	installedList, scanErr := s.store.ListInstalled()
	var localCounts map[string]int
	if err == nil && inst != nil {
		localCounts = s.store.StoreInstallCounts()
	}
	locale := s.Locale()
	isEn := normalizeLocale(locale) == "en"

	s.mu.Lock()
	s.clearInstallProgressLocked(installingKey)
	var prevReplacing string
	if s.storeInstalling[installingKey] {
		delete(s.storeInstalling, installingKey)
		instID := ""
		if inst != nil {
			instID = inst.Manifest.ID
		}
		prevReplacing = s.clearReplacingLocked(installingKey, instID)
	} else {
		prevReplacing = s.replacingID
		s.installingID = ""
		s.replacingID = ""
	}
	if err != nil {
		msg := formatStoreError(err, locale)
		s.storeErr = msg
		var reloadTargets []viewKey
		if prevReplacing != "" {
			reloadTargets = s.recoverViewsAfterReplaceLocked(prevReplacing)
		}
		s.mu.Unlock()
		for _, k := range reloadTargets {
			go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
		}
		title := "插件安装失败"
		if wasUpdate {
			title = "插件更新失败"
		}
		if isEn {
			title = "Plugin install failed"
			if wasUpdate {
				title = "Plugin update failed"
			}
		}
		s.NotifyHost(ToastRequest{
			Message: title,
			Body:    msg,
			Tone:    "error",
		})
		s.notifyChanged()
		return
	}
	langSnap := s.applyInstalledLocked(inst, "", installedList, scanErr)
	if len(localCounts) > 0 {
		s.catalog = applyBundledInstallFloor(s.catalog, localCounts)
	}
	var reloadTargets []viewKey
	if prevReplacing != "" && (inst == nil || prevReplacing != inst.Manifest.ID) {
		reloadTargets = s.recoverViewsAfterReplaceLocked(prevReplacing)
	}
	langSeq := NextLanguageSyncSeq()
	ignoredDirsChanged := s.refreshIgnoredDirsLocked()
	s.mu.Unlock()
	s.notifyIgnoredDirsChanged(ignoredDirsChanged)
	for _, k := range reloadTargets {
		go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
	}
	s.syncActiveLanguagesAndViewers(langSnap, langSeq)
	invalidateFileIconPackCache()
	s.refreshThemes(inst.Manifest.ID)
	if onInstalled != nil {
		onInstalled(inst.Manifest.ID)
	}
	s.warmupPluginAsync(inst.Manifest.ID)
	s.notifyMenubarChanged()
	s.notifySystemEventSubscribersChanged()
	name := inst.Manifest.Name.Resolve(locale)
	if name == "" {
		name = inst.Manifest.ID
	}
	title := fmt.Sprintf("已安装 %s", name)
	if wasUpdate {
		title = fmt.Sprintf("已更新 %s", name)
	}
	if isEn {
		title = fmt.Sprintf("Installed %s", name)
		if wasUpdate {
			title = fmt.Sprintf("Updated %s", name)
		}
	}
	ic := inst.Manifest.Icon
	s.NotifyHost(ToastRequest{
		Message: title,
		Tone:    "success",
		Icon:    &ic,
	})
	s.notifyChanged()
	s.RefreshDevPluginsAsync()
}

func (s *Supervisor) UninstallAsync(pluginID string, onDone func()) {
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: SurfaceSettingsPage}

	s.mu.Lock()
	if s.storeBusyLocked() {
		s.mu.Unlock()
		return
	}
	if s.isPluginBusyLocked(pluginID) {
		s.uninstallErrors[pluginID] = "plugin has an active task running; cancel it before uninstalling"
		s.mu.Unlock()
		s.notifyChanged()
		return
	}
	s.clearUninstallErrorLocked(pluginID)
	s.installingID = "__uninstall__"
	s.replacingID = pluginID
	if vs := s.views[key]; vs != nil {
		vs.BusyAction = "__uninstall__"
		vs.ActionProgress = ActionProgress{}
		vs.ChannelProgress = nil
		vs.Error = ""
		vs.RetryKind = RetryKindNone
		vs.FailedActionID = ""
		vs.FailedNotePath = ""
		vs.FailedNoteRoot = ""
		vs.errorFromBg = false
	}
	s.mu.Unlock()
	s.deleteCachedSettingsView(pluginID)
	s.notifyChanged()

	go func() {
		s.mu.Lock()
		s.installEpoch[pluginID]++
		rt := s.runtimes[pluginID]
		delete(s.runtimes, pluginID)
		delete(s.activeActionKey, pluginID)
		delete(s.activeActionRT, pluginID)
		s.mu.Unlock()
		if rt != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = rt.Shutdown(ctx)
			cancel()
		}
		err := s.store.Uninstall(pluginID, false)
		if err == nil {
			s.ClearWebViewErrors(pluginID)
		}
		installedList, scanErr := s.store.ListInstalled()

		s.mu.Lock()
		s.installingID = ""
		s.replacingID = ""
		if err != nil {
			s.storeErr = err.Error()
			s.uninstallErrors[pluginID] = err.Error()
			vs := s.views[key]
			if vs == nil {
				vs = &PluginViewState{
					Values:           map[string]any{},
					lastNotebookRoot: nbRoot,
				}
				s.views[key] = vs
			}
			vs.BusyAction = ""
			vs.Error = UserErrorText(err)
			vs.RetryKind = RetryKindUninstall
			vs.FailedActionID = ""
			vs.FailedNotePath = ""
			vs.FailedNoteRoot = ""
			vs.errorFromBg = true
			reloadTargets := s.recoverViewsAfterReplaceLocked(pluginID)
			s.mu.Unlock()
			for _, k := range reloadTargets {
				go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
			}
			s.notifyChanged()
			return
		}
		s.storeErr = ""
		delete(s.uninstallErrors, pluginID)
		s.deleteViewsForPluginLocked(pluginID)
		langSnap := s.applyInstalledLocked(nil, pluginID, installedList, scanErr)
		langSeq := NextLanguageSyncSeq()
		ignoredDirsChanged := s.refreshIgnoredDirsLocked()
		s.mu.Unlock()
		s.notifyIgnoredDirsChanged(ignoredDirsChanged)
		s.syncActiveLanguagesAndViewers(langSnap, langSeq)
		s.contrib.forgetPlugin(pluginID)
		invalidateFileIconPackCache()
		s.refreshThemes(pluginID)
		s.closeStageForPlugin(pluginID)
		s.clearPluginScheduler(pluginID)
		s.clearInactiveSystemBadge(pluginID)
		if rt != nil {
			s.triggerMemoryRelease()
		}
		s.notifyMenubarChanged()
		s.notifySystemEventSubscribersChanged()

		if onDone != nil {
			onDone()
		}
		s.notifyChanged()
	}()
}

func (s *Supervisor) stopFeedbackTimerLocked(key viewKey) {
	if t, ok := s.feedbackTimers[key]; ok {
		t.Stop()
		delete(s.feedbackTimers, key)
	}
}

func (s *Supervisor) clearUninstallErrorLocked(pluginID string) {
	delete(s.uninstallErrors, pluginID)
	for k, v := range s.views {
		if k.pluginID == pluginID && v.RetryKind == RetryKindUninstall {
			v.Error = ""
			v.RetryKind = RetryKindNone
			v.errorFromBg = false
		}
	}
}

func (s *Supervisor) deleteViewsForPluginLocked(pluginID string) {
	delete(s.runtimeIgnoredDirs, pluginID)
	delete(s.bgErrors, pluginID)
	s.stopLiveTimersForPluginLocked(pluginID)
	delete(s.activeActionKey, pluginID)
	delete(s.activeActionRT, pluginID)
	delete(s.lastProgressRedraw, pluginID)
	for k := range s.lastViewRoot {
		if k.pluginID == pluginID {
			delete(s.lastViewRoot, k)
		}
	}
	for k := range s.formVersions {
		if k.pluginID == pluginID {
			delete(s.formVersions, k)
		}
	}
	for k := range s.feedbackTimers {
		if k.pluginID == pluginID {
			s.stopFeedbackTimerLocked(k)
		}
	}
	for k := range s.views {
		if k.pluginID == pluginID {
			if cancel := s.views[k].actionCancel; cancel != nil {
				cancel()
			}
			for _, req := range s.views[k].queuedSaves {
				if req != nil && req.cancel != nil {
					req.cancel()
				}
			}
			if cancel := s.views[k].renameCancel; cancel != nil {
				cancel()
			}
			s.views[k].queuedRenames = nil
			delete(s.views, k)
		}
	}
}

const ensureViewReuseWindow = 32 * time.Millisecond

func (s *Supervisor) rawActiveNote() string {
	if s.cfg.GetActiveNote == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.GetActiveNote())
}

func (s *Supervisor) rawNotebooks() []string {
	if s.cfg.GetNotebooks == nil {
		return nil
	}
	return s.cfg.GetNotebooks()
}

func viewMatchesCachedSnap(vs *PluginViewState) bool {
	if !vs.cachedSnapValid || vs.cachedSnap == nil {
		return false
	}
	snap := vs.cachedSnap
	return vs.Loading == snap.Loading &&
		vs.Refreshing == snap.Refreshing &&
		vs.BusyAction == snap.BusyAction &&
		vs.Page == snap.Page &&
		vs.Notice == snap.Notice &&
		vs.LastActionID == snap.LastActionID &&
		len(vs.failedSaves) == vs.cachedFailedLen &&
		(vs.Error == snap.Error || snap.RetryKind == RetryKindNoteSaved)
}

// EnsurePluginView returns the current non-blocking UI snapshot and lazily starts/renders the plugin if needed.
func (s *Supervisor) EnsurePluginView(pluginID string) PluginViewState {
	return s.EnsureSurfaceView(pluginID, SurfaceSettingsPage)
}

// ResetDialogView clears cached view state for a dialog surface whenever a
// dialog opens (new token) or closes so stale pages/actions from a previous
// dialog instance can never be displayed or executed against the new instance.
func (s *Supervisor) ResetDialogView(pluginID, dialogID, dialogToken string) {
	if pluginID == "" || dialogID == "" {
		return
	}
	surface := DialogSurface(dialogID)
	s.mu.Lock()
	changed := false
	for k, vs := range s.views {
		if k.pluginID == pluginID && k.surface == surface {
			if vs != nil && vs.actionCancel != nil {
				vs.actionCancel()
				vs.actionCancel = nil
			}
			delete(s.views, k)
			changed = true
		}
	}
	if changed || dialogToken != "" {
		s.viewEpoch.Add(1)
	}
	if dialogToken == "" {
		if rt := s.runtimes[pluginID]; rt != nil {
			rt.touchActivity()
			s.ensureIdleSweepLocked()
		}
	}
	s.mu.Unlock()
	if changed {
		s.notifyChanged()
	}
}

func (s *Supervisor) ensureSurfaceView(pluginID string, surface Surface) PluginViewState {
	inst, ok := s.GetInstalled(pluginID)
	if !ok || !inst.Enabled {
		return PluginViewState{Values: map[string]any{}}
	}
	isDialog := strings.HasPrefix(string(surface), SurfacePrefixDialog)
	curDialogToken := ""
	if isDialog && s.cfg.UI != nil {
		curDialogToken = s.cfg.UI.ActiveDialogToken(pluginID, strings.TrimPrefix(string(surface), SurfacePrefixDialog))
		if curDialogToken == "" {
			return PluginViewState{Values: map[string]any{}}
		}
	}
	nbRoot := s.NotebookRoot()
	curLocale := normalizeLocale(s.Locale())
	rawActive := s.rawActiveNote()
	rawNBs := s.rawNotebooks()
	sKey := surfaceKey{pluginID: pluginID, surface: surface}
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	now := time.Now()
	epoch := s.viewEpoch.Load()

	s.mu.Lock()
	previousRoot, seen := s.lastViewRoot[sKey]
	rootChanged := seen && previousRoot != nbRoot
	s.lastViewRoot[sKey] = nbRoot
	if vs, ok := s.views[key]; ok &&
		s.replacingID != pluginID &&
		!rootChanged &&
		(!isDialog || vs.dialogToken == curDialogToken) &&
		vs.lastLocale == curLocale &&
		vs.formVersion == s.formVersions[sKey] &&
		epoch == vs.cachedEpoch &&
		now.Sub(vs.cachedSnapAt) < ensureViewReuseWindow &&
		vs.cachedRawActive == rawActive &&
		slices.Equal(vs.cachedRawNBs, rawNBs) &&
		viewMatchesCachedSnap(vs) {
		snap := *vs.cachedSnap
		s.mu.Unlock()
		return snap
	}
	s.mu.Unlock()

	activeNote := s.activeNoteFor(nbRoot)
	nbKey := s.notebooksFingerprint()

	s.mu.Lock()
	if s.replacingID == pluginID {
		snap := PluginViewState{Loading: true, Values: map[string]any{}}
		if cur, exists := s.views[key]; exists && cur != nil {
			if cur.Page != nil {
				snap = s.snapshotViewLocked(key, cur)
				snap.Loading = true
				snap.Error = ""
			} else {
				cur.pendingReload = true
			}
		}
		s.mu.Unlock()
		return snap
	}
	vs, ok := s.views[key]
	if ok && isDialog && vs.dialogToken != curDialogToken {
		if vs.actionCancel != nil {
			vs.actionCancel()
			vs.actionCancel = nil
		}
		delete(s.views, key)
		s.viewEpoch.Add(1)
		ok = false
	}
	if ok {
		if vs.Page == nil && !vs.Loading && !vs.initialLoadStarted {
			vs.Loading = true
			vs.initialLoadStarted = true
			vs.lastNotebookRoot = nbRoot
			vs.lastActiveNote = activeNote
			vs.lastNotebooksKey = nbKey
			vs.lastLocale = curLocale
			vs.dialogToken = curDialogToken
			snap := s.snapshotViewLocked(key, vs)
			s.recordCachedViewLocked(vs, snap, epoch, rawActive, rawNBs)
			s.mu.Unlock()
			go s.loadAndRenderSurface(pluginID, nbRoot, surface)
			return snap
		}
		needWorkspaceSync := !vs.Loading && vs.BusyAction == "" &&
			((vs.Page != nil && (rootChanged || vs.lastLocale != curLocale || vs.formVersion != s.formVersions[sKey] ||
				vs.lastActiveNote != activeNote || vs.lastNotebooksKey != nbKey)) ||
				(vs.Page == nil && vs.lastLocale != curLocale))
		if needWorkspaceSync {
			vs.lastNotebookRoot = nbRoot
			vs.lastActiveNote = activeNote
			vs.lastNotebooksKey = nbKey
			vs.lastLocale = curLocale
			vs.Loading = true
			if vs.Page == nil {
				vs.Error = ""
				vs.RetryKind = RetryKindNone
				vs.errorFromBg = false
			}
		}
		snap := s.snapshotViewLocked(key, vs)
		s.recordCachedViewLocked(vs, snap, epoch, rawActive, rawNBs)
		s.mu.Unlock()
		if needWorkspaceSync {
			go s.loadAndRenderSurface(pluginID, nbRoot, surface)
		}
		return snap
	}
	var cachedPage *UIPage
	var cachedVals map[string]any
	if surface == SurfaceSettingsPage && !inst.Dev {
		s.mu.Unlock()
		if p, vals, hit := s.loadCachedSettingsView(pluginID, inst.Manifest.Version, nbRoot, curLocale); hit {
			cachedPage = p
			cachedVals = vals
		}
		s.mu.Lock()
		if existing, exists := s.views[key]; exists && existing != nil && (!isDialog || existing.dialogToken == curDialogToken) {
			snap := s.snapshotViewLocked(key, existing)
			s.recordCachedViewLocked(existing, snap, epoch, rawActive, rawNBs)
			s.mu.Unlock()
			return snap
		}
	}
	initVals := map[string]any{}
	if len(cachedVals) > 0 {
		for k, v := range cachedVals {
			initVals[k] = v
		}
	}
	vs = &PluginViewState{
		Loading:            true,
		Page:               cachedPage,
		Values:             initVals,
		lastNotebookRoot:   nbRoot,
		lastActiveNote:     activeNote,
		lastNotebooksKey:   nbKey,
		lastLocale:         curLocale,
		dialogToken:        curDialogToken,
		initialLoadStarted: true,
		seededFromCache:    cachedPage != nil,
	}
	s.views[key] = vs
	snap := s.snapshotViewLocked(key, vs)
	s.recordCachedViewLocked(vs, snap, epoch, rawActive, rawNBs)
	s.mu.Unlock()

	go s.loadAndRenderSurface(pluginID, nbRoot, surface)
	return snap
}

func (s *Supervisor) recordCachedViewLocked(vs *PluginViewState, snap PluginViewState, epoch uint64, rawActive string, rawNBs []string) {
	cp := snap
	vs.cachedSnap = &cp
	vs.cachedSnapAt = time.Now()
	vs.cachedEpoch = epoch
	vs.cachedRawActive = rawActive
	vs.cachedRawNBs = append([]string(nil), rawNBs...)
	vs.cachedFailedLen = len(vs.failedSaves)
	vs.cachedSnapValid = true
}

func (s *Supervisor) ReloadPluginViewAsync(pluginID string) {
	s.ReloadSurfaceViewAsync(pluginID, SurfaceSettingsPage)
}

func (s *Supervisor) reloadSurfaceViewAsync(pluginID string, surface Surface) {
	s.reloadSurfaceViewForNotebookAsync(pluginID, s.NotebookRoot(), surface)
}

func (s *Supervisor) reloadSurfaceViewForNotebookAsync(pluginID, nbRoot string, surface Surface) {
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	curDialogToken := ""
	if strings.HasPrefix(string(surface), SurfacePrefixDialog) && s.cfg.UI != nil {
		curDialogToken = s.cfg.UI.ActiveDialogToken(pluginID, strings.TrimPrefix(string(surface), SurfacePrefixDialog))
		if curDialogToken == "" {
			return
		}
	}

	s.mu.Lock()
	vs, ok := s.views[key]
	if !ok {
		vs = &PluginViewState{Values: map[string]any{}, lastNotebookRoot: nbRoot, dialogToken: curDialogToken}
		s.views[key] = vs
	} else if curDialogToken != "" && vs.dialogToken != curDialogToken {
		vs.dialogToken = curDialogToken
	}
	if vs.Loading {
		vs.pendingReload = true
		s.mu.Unlock()
		return
	}
	vs.Loading = true
	vs.pendingReload = false
	vs.initialLoadStarted = true
	vs.Error = ""
	vs.Notice = ""
	vs.RetryKind = RetryKindNone
	vs.FailedActionID = ""
	vs.FailedNotePath = ""
	vs.FailedNoteRoot = ""
	vs.errorFromBg = false
	s.clearUninstallErrorLocked(pluginID)
	s.mu.Unlock()
	s.notifyChanged()

	go s.loadAndRenderSurface(pluginID, nbRoot, surface)
}

func (s *Supervisor) loadAndRenderSurface(pluginID, nbRoot string, surface Surface) {
	s.loadAndRenderSurfaceOnce(pluginID, nbRoot, surface, false)
}

func (s *Supervisor) loadAndRenderSurfaceOnce(pluginID, nbRoot string, surface Surface, retriedOnErr bool) {
	sKey := surfaceKey{pluginID: pluginID, surface: surface}
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	// Results only land in the view that asked for them. A disable/enable or
	// uninstall in the meantime replaces the view, and its own load runs next.
	s.mu.RLock()
	origin := s.views[key]
	originDialogToken := ""
	if origin != nil {
		originDialogToken = origin.dialogToken
	}
	startEpoch := s.installEpoch[pluginID]
	s.mu.RUnlock()
	defer s.lockPluginRPC(pluginID)()
	// If warmup or system-event pre-render already produced a fresh live page
	// for this exact view while we waited for the RPC lock, skip duplicating it.
	if surface == SurfaceSettingsPage {
		curLocale := normalizeLocale(s.Locale())
		s.mu.Lock()
		if vs := s.views[key]; vs != nil && vs == origin &&
			vs.Page != nil && !vs.seededFromCache && !vs.pendingReload && vs.Error == "" &&
			!vs.primedAt.IsZero() && time.Since(vs.primedAt) < 2*time.Second &&
			vs.lastLocale == curLocale && vs.formVersion == s.formVersions[sKey] &&
			cleanNotebookKey(vs.lastNotebookRoot) == cleanNotebookKey(nbRoot) {
			vs.Loading = false
			vs.cachedSnapValid = false
			s.viewEpoch.Add(1)
			s.mu.Unlock()
			s.notifyChanged()
			return
		}
		s.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	isDialog := strings.HasPrefix(string(surface), SurfacePrefixDialog)
	dialogID := strings.TrimPrefix(string(surface), SurfacePrefixDialog)
	if isDialog && s.cfg.UI != nil && originDialogToken != "" && s.cfg.UI.ActiveDialogToken(pluginID, dialogID) != originDialogToken {
		return
	}
	if cleanNotebookKey(s.NotebookRoot()) != cleanNotebookKey(nbRoot) {
		// Notebook switched while this reload was queued; reset initial-load flag
		// when no page ever rendered and invalidate cached snapshots so returning
		// to this notebook triggers a fresh load instead of rendering blank.
		s.mu.Lock()
		if vs := s.views[key]; vs != nil && vs == origin {
			vs.Loading = false
			vs.pendingReload = false
			vs.lastNotebookRoot = ""
			if vs.Page == nil {
				vs.initialLoadStarted = false
			}
			vs.cachedSnap = nil
			s.viewEpoch.Add(1)
		}
		s.mu.Unlock()
		return
	}
	rt, attemptedLocale, err := s.ensureRuntimeWithLocale(ctx, pluginID, nbRoot)
	if err != nil {
		sameNB := cleanNotebookKey(s.NotebookRoot()) == cleanNotebookKey(nbRoot)
		rerun := false
		logErr := false
		s.mu.Lock()
		if vs := s.views[key]; vs != nil && vs == origin {
			vs.formVersion = s.formVersions[sKey]
			if attemptedLocale != "" {
				vs.lastLocale = attemptedLocale
			}
			vs.cachedSnapValid = false
			replacingNow := s.replacingID == pluginID
			replacedDuringCall := s.installEpoch[pluginID] != startEpoch
			if isPluginReplacingError(err) || replacingNow || replacedDuringCall {
				vs.Error = ""
				vs.RetryKind = RetryKindNone
				if !replacingNow && !retriedOnErr && sameNB {
					vs.Loading = true
					vs.pendingReload = false
					rerun = true
				} else if replacingNow {
					vs.Loading = true
					vs.pendingReload = true
				} else {
					vs.Loading = false
					vs.pendingReload = false
					if vs.Page == nil {
						vs.initialLoadStarted = false
					}
				}
			} else {
				vs.Loading = false
				if !vs.errorFromBg {
					vs.Error = UserErrorText(err)
					vs.RetryKind = RetryKindReload
					logErr = !isPluginDisabledError(err)
				}
				if vs.pendingReload && !retriedOnErr && sameNB {
					vs.pendingReload = false
					vs.Loading = true
					rerun = true
				} else {
					vs.pendingReload = false
				}
			}
		}
		s.mu.Unlock()
		if logErr {
			files.LogErrorf("plugin surface load failed: id=%s surface=%s err=%v", pluginID, surface, err)
		}
		if rerun && cleanNotebookKey(s.NotebookRoot()) != cleanNotebookKey(nbRoot) {
			rerun = false
			s.mu.Lock()
			if vs := s.views[key]; vs != nil && vs == origin {
				vs.Loading = false
			}
			s.mu.Unlock()
		}
		s.notifyChanged()
		if rerun {
			go s.loadAndRenderSurfaceOnce(pluginID, nbRoot, surface, true)
		}
		return
	}

	activeNote := s.activeNoteFor(nbRoot)
	rt.SetNotebookRoot(nbRoot)
	rt.SetActiveNote(activeNote)

	s.mu.RLock()
	var renderSeq uint64
	var draftVals map[string]any
	if cur := s.views[key]; cur != nil {
		renderSeq = cur.editSeq
		draftVals = pendingDraftValuesLocked(cur)
	}
	s.mu.RUnlock()

	page, returnedVals, err := rt.RenderWithValuesResult(ctx, surface, draftVals)
	if isDialog && s.cfg.UI != nil && originDialogToken != "" && s.cfg.UI.ActiveDialogToken(pluginID, dialogID) != originDialogToken {
		return
	}
	sameNB := cleanNotebookKey(s.NotebookRoot()) == cleanNotebookKey(nbRoot)
	rerun := false
	nextRetried := retriedOnErr
	logErr := false
	var cacheSaveVals map[string]any
	cacheSaveVersion := ""
	cacheSaveLocale := ""
	s.mu.Lock()
	if vs := s.views[key]; vs != nil && vs == origin {
		vs.formVersion = s.formVersions[sKey]
		vs.lastNotebookRoot = nbRoot
		vs.lastActiveNote = activeNote
		vs.lastLocale = rt.locale()
		vs.cachedSnapValid = false
		if err != nil {
			replacingNow := s.replacingID == pluginID
			replacedDuringCall := s.installEpoch[pluginID] != startEpoch
			if replacingNow || replacedDuringCall {
				vs.Error = ""
				vs.RetryKind = RetryKindNone
				if !replacingNow && !retriedOnErr && sameNB {
					vs.Loading = true
					vs.pendingReload = false
					rerun = true
					nextRetried = true
				} else if replacingNow {
					vs.Loading = true
					vs.pendingReload = true
				} else {
					vs.Loading = false
					vs.pendingReload = false
					if vs.Page == nil {
						vs.initialLoadStarted = false
					}
				}
			} else {
				vs.Loading = false
				if !vs.errorFromBg {
					vs.Error = UserErrorText(err)
					vs.RetryKind = RetryKindReload
					logErr = !isPluginDisabledError(err)
				}
				if vs.pendingReload && !retriedOnErr && sameNB {
					vs.pendingReload = false
					vs.Loading = true
					rerun = true
					nextRetried = true
				} else {
					vs.pendingReload = false
				}
			}
		} else {
			vs.Loading = false
			preserveActionErr := vs.errorFromBg || vs.RetryKind == RetryKindAction
			if !preserveActionErr {
				vs.Error = ""
				vs.RetryKind = RetryKindNone
				vs.FailedActionID = ""
				// Clear stale soft-error and notice state from a previous process/session after a clean reload.
				vs.Notice = ""
				vs.LastActionID = ""
				vs.LastActionTone = ""
				vs.LastActionMessage = ""
				vs.LastActionButtonActive = false
				vs.LastActionWasHeader = false
			}
			vs.Page = page
			vs.seededFromCache = false
			vs.primedAt = time.Now()
			mergePageValuesUpToSeq(vs, page, returnedVals, renderSeq, true)
			if surface == SurfaceSettingsPage && !rt.cfg.LocalDev && page != nil {
				cacheSaveVersion = rt.manifest.Version
				cacheSaveLocale = rt.locale()
				cacheSaveVals = make(map[string]any, len(vs.Values))
				for k, v := range vs.Values {
					cacheSaveVals[k] = v
				}
			}
			if vs.pendingReload && sameNB {
				vs.pendingReload = false
				vs.Loading = true
				rerun = true
				nextRetried = false
			} else {
				vs.pendingReload = false
			}
		}
	}
	s.mu.Unlock()
	if cacheSaveVersion != "" && page != nil {
		s.saveCachedSettingsViewAsync(pluginID, cacheSaveVersion, nbRoot, cacheSaveLocale, page, cacheSaveVals)
	}
	if logErr {
		files.LogErrorf("plugin surface render failed: id=%s surface=%s err=%v", pluginID, surface, err)
	}
	if rerun && cleanNotebookKey(s.NotebookRoot()) != cleanNotebookKey(nbRoot) {
		rerun = false
		s.mu.Lock()
		if vs := s.views[key]; vs != nil && vs == origin {
			vs.Loading = false
		}
		s.mu.Unlock()
	}
	s.notifyChanged()
	if rerun {
		go s.loadAndRenderSurfaceOnce(pluginID, nbRoot, surface, nextRetried)
	}
}

func mergePageValuesUpToSeq(view *PluginViewState, page *UIPage, returned map[string]any, maxSeq uint64, checkSeq bool) {
	if view.Values == nil {
		view.Values = make(map[string]any)
	}
	defaults := page.ExtractDefaultValues()
	// Keep only keys the current page declares or the plugin just returned,
	// while preserving newer user drafts created after maxSeq.
	for k := range view.Values {
		if _, declared := defaults[k]; declared {
			continue
		}
		if _, ok := returned[k]; ok {
			continue
		}
		if view.protectAutosaveValue(k) || (checkSeq && view.editedControls[k] && view.editedSeq[k] > maxSeq) {
			continue
		}
		delete(view.Values, k)
		delete(view.editedControls, k)
		delete(view.editedSeq, k)
	}
	for k, v := range defaults {
		if !view.editedControls[k] && !view.protectAutosaveValue(k) {
			view.Values[k] = v
		}
	}
	for k, v := range returned {
		if view.protectAutosaveValue(k) || (checkSeq && view.editedControls[k] && view.editedSeq[k] > maxSeq) {
			continue
		}
		view.Values[k] = v
		delete(view.editedControls, k)
		delete(view.editedSeq, k)
	}
}

type pluginRPCLock struct {
	mu        sync.Mutex
	cond      *sync.Cond
	locked    bool
	uiWaiters int
}

func (s *Supervisor) getPluginRPCLock(pluginID string) *pluginRPCLock {
	if value, ok := s.rpcLocks.Load(pluginID); ok {
		return value.(*pluginRPCLock)
	}
	l := &pluginRPCLock{}
	l.cond = sync.NewCond(&l.mu)
	actual, _ := s.rpcLocks.LoadOrStore(pluginID, l)
	return actual.(*pluginRPCLock)
}

func (l *pluginRPCLock) unlock() {
	l.mu.Lock()
	l.locked = false
	l.cond.Broadcast()
	l.mu.Unlock()
}

func (s *Supervisor) lockPluginRPC(pluginID string) func() {
	unlock, _ := s.lockPluginRPCContext(context.Background(), pluginID)
	return unlock
}

func (s *Supervisor) lockPluginRPCContext(ctx context.Context, pluginID string) (func(), error) {
	l := s.getPluginRPCLock(pluginID)
	l.mu.Lock()
	if !l.locked {
		l.locked = true
		l.mu.Unlock()
		return l.unlock, nil
	}
	if ctx.Err() != nil {
		l.mu.Unlock()
		return nil, ctx.Err()
	}
	l.uiWaiters++
	stop := context.AfterFunc(ctx, func() {
		l.mu.Lock()
		l.cond.Broadcast()
		l.mu.Unlock()
	})
	for l.locked && ctx.Err() == nil {
		l.cond.Wait()
	}
	l.uiWaiters--
	stop()
	if l.locked {
		l.cond.Broadcast()
		l.mu.Unlock()
		return nil, ctx.Err()
	}
	l.locked = true
	l.mu.Unlock()
	return l.unlock, nil
}

// lockPluginRPCBackground acquires the plugin RPC lock at lower priority than
// interactive UI renders/actions so queued background syncs never starve UI.
func (s *Supervisor) lockPluginRPCBackground(pluginID string) func() {
	l := s.getPluginRPCLock(pluginID)
	l.mu.Lock()
	for l.locked || l.uiWaiters > 0 {
		l.cond.Wait()
	}
	l.locked = true
	l.mu.Unlock()
	return l.unlock
}

func (s *Supervisor) tryLockPluginRPC(pluginID string) (func(), bool) {
	l := s.getPluginRPCLock(pluginID)
	l.mu.Lock()
	if l.locked {
		l.mu.Unlock()
		return nil, false
	}
	l.locked = true
	l.mu.Unlock()
	return l.unlock, true
}

// primeSettingsPageLocked renders and caches SurfaceSettingsPage once right
// after a plugin runtime initializes (caller must already hold lockPluginRPC),
// so opening Settings is instant even if a long background sync runs next.
func (s *Supervisor) primeSettingsPageLocked(ctx context.Context, rt *Runtime, pluginID, nbRoot string) {
	if s == nil || rt == nil || !rt.manifest.HasSurface(SurfaceSettingsPage) {
		return
	}
	if cleanNotebookKey(s.NotebookRoot()) != cleanNotebookKey(nbRoot) {
		return
	}
	sKey := surfaceKey{pluginID: pluginID, surface: SurfaceSettingsPage}
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: SurfaceSettingsPage}
	rtLocale := rt.locale()

	s.mu.RLock()
	cur := s.views[key]
	if cur != nil && cur.Page != nil && !cur.seededFromCache && cur.Error == "" &&
		cur.lastLocale == rtLocale && cur.formVersion == s.formVersions[sKey] {
		s.mu.RUnlock()
		return
	}
	var renderSeq uint64
	var draftVals map[string]any
	if cur != nil {
		renderSeq = cur.editSeq
		draftVals = pendingDraftValuesLocked(cur)
	}
	s.mu.RUnlock()

	activeNote := s.activeNoteFor(nbRoot)
	nbKey := s.notebooksFingerprint()
	rt.SetNotebookRoot(nbRoot)
	rt.SetActiveNote(activeNote)

	renderCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	page, returnedVals, err := rt.RenderWithValuesResult(renderCtx, SurfaceSettingsPage, draftVals)
	if err != nil || page == nil {
		return
	}
	if cleanNotebookKey(s.NotebookRoot()) != cleanNotebookKey(nbRoot) {
		return
	}

	var cacheSaveVals map[string]any
	s.mu.Lock()
	if !s.isRuntimeActiveLocked(pluginID, rt) {
		s.mu.Unlock()
		return
	}
	vs := s.views[key]
	if vs == nil {
		vs = &PluginViewState{
			Values: map[string]any{},
		}
		s.views[key] = vs
	}
	vs.Page = page
	vs.Loading = false
	vs.seededFromCache = false
	vs.primedAt = time.Now()
	vs.initialLoadStarted = true
	vs.lastNotebookRoot = nbRoot
	vs.lastActiveNote = activeNote
	vs.lastNotebooksKey = nbKey
	vs.lastLocale = rtLocale
	vs.formVersion = s.formVersions[sKey]
	vs.cachedSnapValid = false
	mergePageValuesUpToSeq(vs, page, returnedVals, renderSeq, true)
	if !rt.cfg.LocalDev {
		cacheSaveVals = make(map[string]any, len(vs.Values))
		for k, v := range vs.Values {
			cacheSaveVals[k] = v
		}
	}
	s.viewEpoch.Add(1)
	s.mu.Unlock()

	if !rt.cfg.LocalDev {
		s.saveCachedSettingsViewAsync(pluginID, rt.manifest.Version, nbRoot, rtLocale, page, cacheSaveVals)
	}
	s.notifyChanged()
}

func (s *Supervisor) activeNoteFor(root string) string {
	if root == s.NotebookRoot() {
		return s.ActiveNoteRel()
	}
	return ""
}

func (s *Supervisor) ensureRuntime(ctx context.Context, pluginID, nbRoot string) (*Runtime, error) {
	rt, _, err := s.ensureRuntimeWithLocale(ctx, pluginID, nbRoot)
	return rt, err
}

func (s *Supervisor) checkRuntimeStartAllowedLocked(ctx context.Context, pluginID string, inst InstalledApp) error {
	current := false
	for _, app := range s.installed {
		if app.Manifest.ID == pluginID {
			current = app.Enabled && app.InstallDir == inst.InstallDir && app.InstalledAt.Equal(inst.InstalledAt)
			break
		}
	}
	if s.replacingID == pluginID && !s.stopping && current && ctx.Err() == nil {
		return errPluginReplacing(pluginID)
	}
	if s.stopping || s.replacingID == pluginID || !current || ctx.Err() != nil {
		return errors.New("plugin changed while starting")
	}
	return nil
}

func (s *Supervisor) ensureRuntimeWithLocale(ctx context.Context, pluginID, nbRoot string) (*Runtime, string, error) {
	s.mu.RLock()
	stopping := s.stopping
	replacing := s.replacingID == pluginID
	s.mu.RUnlock()
	if stopping {
		return nil, "", errors.New("plugin supervisor is stopping")
	}
	if replacing {
		return nil, "", errPluginReplacing(pluginID)
	}
	inst, ok := s.GetInstalled(pluginID)
	if !ok {
		return nil, "", osErrNotInstalled(pluginID)
	}
	if inst.NeedsUpdate {
		return nil, "", errRetiredPluginEntry
	}
	if inst.Manifest.IsDeclarativeOnly() {
		return nil, "", errors.New("declarative language plugin has no runtime")
	}
	if !inst.Enabled {
		s.mu.Lock()
		prev := s.runtimes[pluginID]
		delete(s.runtimes, pluginID)
		s.mu.Unlock()
		if prev != nil {
			_ = prev.Shutdown(ctx)
		}
		return nil, "", errPluginDisabled(pluginID)
	}
	wantLocale := normalizeLocale(s.Locale())
	curEpoch := s.notebookEpoch.Load()
	s.mu.RLock()
	existing := s.runtimes[pluginID]
	s.mu.RUnlock()
	if existing != nil && !existing.closed.Load() {
		epochFresh := !needsTransientUISync(inst.Manifest) || existing.syncedEpoch.Load() == curEpoch
		if existing.notebookRoot() == nbRoot && existing.locale() == wantLocale && epochFresh {
			select {
			case <-existing.exited:
			default:
				existing.touchActivity()
				return existing, existing.locale(), nil
			}
		}
		// Plugins receive the notebook root, locale, and transient UI sync at initialization.
		_ = existing.Shutdown(ctx)
	}
	hostVer := s.cfg.HostVersion
	if hostVer == "" {
		hostVer = "1.0.379"
	}
	rawLocale := s.Locale()
	attemptedLocale := normalizeLocale(rawLocale)
	var rtPtr atomic.Pointer[Runtime]
	var openNoteFn func(notebookRoot, relPath string, rootInfo os.FileInfo, content []byte) error
	if s.cfg.UI != nil {
		uiHost := s.cfg.UI
		openNoteFn = func(notebookRoot, relPath string, rootInfo os.FileInfo, content []byte) error {
			expectedEpoch := s.notebookEpoch.Load()
			checkValid := func() error {
				s.mu.RLock()
				active := rtPtr.Load() != nil && s.isRuntimeActiveLocked(pluginID, rtPtr.Load())
				s.mu.RUnlock()
				if !active {
					return errors.New("plugin runtime is no longer active")
				}
				if s.notebookEpoch.Load() != expectedEpoch {
					return errors.New("notebook changed during open")
				}
				return nil
			}
			if err := checkValid(); err != nil {
				return err
			}
			return uiHost.OpenNote(notebookRoot, relPath, rootInfo, content, checkValid)
		}
	}
	curTheme := "system"
	if s.cfg.GetTheme != nil {
		curTheme = s.cfg.GetTheme()
	}
	cfg := HostConfig{
		PluginDir:          inst.InstallDir,
		DataDir:            inst.DataDir,
		CacheDir:           filepath.Join(s.store.CacheRoot, "wasm-cache"),
		DownloadsDir:       "",
		NotebookRoot:       nbRoot,
		ActiveNote:         s.activeNoteFor(nbRoot),
		Locale:             rawLocale,
		Theme:              curTheme,
		HostVersion:        hostVer,
		GetNotebooks:       s.Notebooks,
		GetNotebookInfos:   s.NotebookInfos,
		EnsureNotebookInfo: s.EnsureNotebookInfo,
		GetPerfSnapshot:    s.cfg.GetPerfSnapshot,
		ApplyNoteWrite:     s.cfg.ApplyNoteWrite,
		ApplyNoteTrash:     s.cfg.ApplyNoteTrash,
		ApplyNoteRename:    s.cfg.ApplyNoteRename,
		OnNoteWritten:      s.notifyNoteWritten,
		OnNoteRenamed:      s.notifyNoteRenamedFromPlugin,
		OnActionProgress:   s.reportActionProgress,
		OpenNote:           openNoteFn,
		AllowPresentation:  s.allowPresentation,
		ContribHost:        s.dispatchExtensionHostMethod,
		RevealSystemPath:   s.revealSystemPath,
		RegisterAsset:      s.RegisterPluginAsset,
		AI:                 s.cfg.AI,
		SystemIntegration:  s.cfg.System != nil,
		LocalDev:           inst.Dev || hasLocalTrackMarker(inst.InstallDir),
		wasmEngine:         s.wasmEngine,
	}
	if cfg.SystemIntegration && inst.Manifest.HasPermission(PermSystemSecrets) {
		cfg.credentialScope = inst.credentialScope()
	}
	s.mu.RLock()
	err := s.checkRuntimeStartAllowedLocked(ctx, pluginID, inst)
	s.mu.RUnlock()
	if err != nil {
		return nil, attemptedLocale, err
	}
	rt, err := StartRuntime(context.Background(), inst.Manifest, cfg)
	if err != nil {
		return nil, attemptedLocale, err
	}
	s.mu.Lock()
	if err := s.checkRuntimeStartAllowedLocked(ctx, pluginID, inst); err != nil {
		s.mu.Unlock()
		rt.abort()
		return nil, attemptedLocale, err
	}
	prev := s.runtimes[pluginID]
	rt.syncedEpoch.Store(curEpoch)
	rt.touchActivity()
	rtPtr.Store(rt)
	s.runtimes[pluginID] = rt
	s.ensureIdleSweepLocked()
	s.mu.Unlock()
	if prev != nil && prev != existing {
		prev.abort()
	}
	if cfg.SystemIntegration && inst.Manifest.HasPermission(PermSystemBadge) {
		go func() {
			<-rt.exited
			s.clearInactiveSystemBadge(pluginID)
		}()
	}
	if err := rt.Initialize(ctx); err != nil {
		rt.abort()
		s.mu.Lock()
		if s.runtimes[pluginID] == rt {
			delete(s.runtimes, pluginID)
		}
		s.mu.Unlock()
		return nil, attemptedLocale, err
	}
	return rt, attemptedLocale, nil
}

func (s *Supervisor) SetControlValue(pluginID, controlID string, val any) {
	s.UpdateControlValue(pluginID, controlID, val, true)
}

func (s *Supervisor) UpdateControlValue(pluginID, controlID string, val any, immediate bool) {
	s.UpdateSurfaceControlValue(pluginID, SurfaceSettingsPage, controlID, val, immediate)
}

func (s *Supervisor) updateSurfaceControlValue(pluginID, nbRoot string, surface Surface, controlID string, val any, immediate bool) {
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}

	s.mu.Lock()
	vs := s.views[key]
	if vs == nil {
		s.mu.Unlock()
		return
	}
	if vs.Values == nil {
		vs.Values = map[string]any{}
	}
	previous := vs.Values[controlID]
	vs.Values[controlID] = val
	if vs.editedControls == nil {
		vs.editedControls = make(map[string]bool)
	}
	if vs.editedSeq == nil {
		vs.editedSeq = make(map[string]uint64)
	}
	vs.editedControls[controlID] = true
	hadFeedback := vs.Notice != "" || vs.LastActionID != "" || vs.LastActionMessage != "" || vs.LastActionButtonActive || vs.RetryKind == RetryKindAction
	vs.Notice = ""
	vs.LastActionID = ""
	vs.LastActionTone = ""
	vs.LastActionMessage = ""
	vs.LastActionBusyLabel = ""
	vs.LastActionSuccessLabel = ""
	vs.LastActionErrorLabel = ""
	vs.LastActionRetryLabel = ""
	vs.LastActionIcon = nil
	vs.LastActionButtonActive = false
	vs.LastActionWasHeader = false
	if vs.Error == "" && vs.RetryKind == RetryKindAction {
		vs.RetryKind = RetryKindNone
		vs.FailedActionID = ""
		vs.errorFromBg = false
	}
	s.stopFeedbackTimerLocked(key)
	vs.editSeq++
	vs.editedSeq[controlID] = vs.editSeq
	if item, ok := vs.Page.autosaveControl(controlID); ok {
		s.recordAutosaveEditLocked(key, vs, item, previous, val)
	}
	vs.cachedSnapValid = false
	s.viewEpoch.Add(1)
	seq := vs.editSeq
	s.mu.Unlock()

	if hadFeedback || immediate {
		s.notifyRedraw()
	}

	delay := 220 * time.Millisecond
	if immediate {
		delay = 25 * time.Millisecond
	}
	go s.refreshPreviewForSeq(pluginID, nbRoot, surface, seq, delay)
}

func (s *Supervisor) refreshPreviewForSeq(pluginID, nbRoot string, surface Surface, seq uint64, delay time.Duration) {
	if delay > 0 {
		time.Sleep(delay)
	}
	sKey := surfaceKey{pluginID: pluginID, surface: surface}
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	s.mu.RLock()
	vs := s.views[key]
	if vs == nil || vs.BusyAction != "" || vs.editSeq != seq {
		s.mu.RUnlock()
		return
	}
	startEpoch := s.installEpoch[pluginID]
	s.mu.RUnlock()

	var refreshTimer *time.Timer
	if !testing.Testing() {
		refreshTimer = time.AfterFunc(140*time.Millisecond, func() {
			s.mu.Lock()
			if cur := s.views[key]; cur != nil && cur.BusyAction == "" && cur.editSeq == seq {
				cur.Refreshing = true
				s.mu.Unlock()
				s.notifyRedraw()
				return
			}
			s.mu.Unlock()
		})
	}
	defer func() {
		if refreshTimer != nil {
			refreshTimer.Stop()
		}
		s.mu.Lock()
		wasRefreshing := false
		if cur := s.views[key]; cur != nil && cur.Refreshing && cur.editSeq == seq {
			cur.Refreshing = false
			wasRefreshing = true
		}
		s.mu.Unlock()
		if wasRefreshing {
			s.notifyRedraw()
		}
	}()

	defer s.lockPluginRPC(pluginID)()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	s.mu.RLock()
	if s.views[key] != vs || vs.BusyAction != "" || vs.editSeq != seq {
		s.mu.RUnlock()
		return
	}
	valsCopy := make(map[string]any, len(vs.editedControls))
	for id := range vs.editedControls {
		valsCopy[id] = vs.Values[id]
	}
	s.mu.RUnlock()
	rt, err := s.ensureRuntime(ctx, pluginID, nbRoot)
	if err != nil {
		s.mu.Lock()
		if cur := s.views[key]; cur != nil && cur == vs && cur.BusyAction == "" && cur.editSeq == seq && !cur.errorFromBg {
			cur.Refreshing = false
			cur.cachedSnapValid = false
			replacingNow := s.replacingID == pluginID
			replacedDuringCall := s.installEpoch[pluginID] != startEpoch
			if isPluginReplacingError(err) || replacingNow || replacedDuringCall {
				cur.pendingReload = true
			} else {
				cur.Error = UserErrorText(err)
				cur.RetryKind = RetryKindReload
			}
		}
		s.mu.Unlock()
		s.notifyChanged()
		return
	}
	activeNote := s.activeNoteFor(nbRoot)
	rt.SetNotebookRoot(nbRoot)
	rt.SetActiveNote(activeNote)

	if len(valsCopy) > 0 && surface == SurfaceSettingsPage {
		ctx = context.WithValue(ctx, themeEditKey{}, true)
	}
	page, returnedVals, err := rt.RenderWithValuesResult(ctx, surface, valsCopy)
	if err != nil {
		s.mu.Lock()
		if cur := s.views[key]; cur != nil && cur == vs && cur.BusyAction == "" && cur.editSeq == seq && !cur.errorFromBg {
			cur.Refreshing = false
			cur.cachedSnapValid = false
			replacingNow := s.replacingID == pluginID
			replacedDuringCall := s.installEpoch[pluginID] != startEpoch
			if replacingNow || replacedDuringCall {
				cur.pendingReload = true
			} else {
				cur.Error = UserErrorText(err)
				cur.RetryKind = RetryKindReload
			}
		}
		s.mu.Unlock()
		s.notifyChanged()
		return
	}
	if page == nil {
		return
	}

	s.mu.Lock()
	cur := s.views[key]
	if cur == nil || cur != vs || cur.BusyAction != "" || cur.editSeq != seq {
		s.mu.Unlock()
		return
	}
	cur.Refreshing = false
	cur.lastNotebookRoot = nbRoot
	cur.lastActiveNote = activeNote
	cur.lastLocale = rt.locale()
	if !cur.errorFromBg && cur.RetryKind == RetryKindReload {
		cur.Error = ""
		cur.RetryKind = RetryKindNone
	}
	updates := page.ExtractDefaultValues()
	for k := range updates {
		if _, exists := cur.Values[k]; exists {
			delete(updates, k)
		}
	}
	for k, v := range returnedVals {
		updates[k] = v
	}
	cur.mergeAutosavePage(page, updates, seq)
	if len(returnedVals) > 0 {
		s.formVersions[sKey]++
		cur.formVersion = s.formVersions[sKey]
	}
	s.mu.Unlock()
	s.notifyChanged()
}

func isStickyActionButton(actionID string) bool {
	id := strings.ToLower(strings.TrimSpace(actionID))
	return id == "test_conn" || strings.HasPrefix(id, "test_") || strings.HasSuffix(id, "_test")
}

func resolveActionTone(res *ActionResult, err error) string {
	if err != nil {
		return "danger"
	}
	if res == nil {
		return "info"
	}
	switch strings.ToLower(strings.TrimSpace(res.Tone)) {
	case "success":
		return "success"
	case "danger", "error":
		return "danger"
	case "warning", "warn":
		return "warning"
	case "info":
		return "info"
	}
	if res.OK != nil {
		if *res.OK {
			return "success"
		}
		return "danger"
	}
	lower := strings.ToLower(strings.TrimSpace(res.Status))
	for _, kw := range []string{
		"失败", "错误", "无法", "未连通", "不可", "无效", "不存在", "请先", "请填写", "请选择", "请完整", "不能为空", "拒绝",
		"failed", "error", "invalid", "missing", "unauthorized", "forbidden",
	} {
		if strings.Contains(lower, kw) {
			return "danger"
		}
	}
	for _, kw := range []string{
		"待确认", "暂停", "跳过", "已取消", "变化", "未发现", "未找到",
		"warning", "skipped", "cancelled", "canceled", "pending",
	} {
		if strings.Contains(lower, kw) {
			return "warning"
		}
	}
	return "success"
}

func (s *Supervisor) TriggerActionAsync(pluginID, actionID string) {
	s.TriggerSurfaceActionAsync(pluginID, SurfaceSettingsPage, actionID)
}

func (s *Supervisor) triggerSurfaceActionAsync(pluginID string, surface Surface, actionID string, extraPayload map[string]any) {
	notebookEpoch := s.notebookEpoch.Load()
	nbRoot := s.NotebookRoot()
	sKey := surfaceKey{pluginID: pluginID, surface: surface}
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}
	isDialog := strings.HasPrefix(string(surface), SurfacePrefixDialog)
	var dialogToken string
	if isDialog && s.cfg.UI != nil {
		dialogToken = s.cfg.UI.ActiveDialogToken(pluginID, strings.TrimPrefix(string(surface), SurfacePrefixDialog))
		if dialogToken == "" {
			return
		}
	}

	s.mu.Lock()
	vs := s.views[key]
	if vs == nil || vs.Loading || vs.BusyAction != "" {
		s.mu.Unlock()
		return
	}
	if isDialog && (vs.Page == nil || (s.cfg.UI != nil && vs.dialogToken != dialogToken)) {
		s.mu.Unlock()
		return
	}
	vs.BusyAction = actionID
	vs.ActionProgress = ActionProgress{}
	vs.ChannelProgress = nil
	vs.Refreshing = false
	vs.Error = ""
	vs.Notice = ""
	vs.LastActionID = ""
	vs.LastActionTone = ""
	vs.LastActionMessage = ""
	vs.LastActionBusyLabel = ""
	vs.LastActionSuccessLabel = ""
	vs.LastActionErrorLabel = ""
	vs.LastActionRetryLabel = ""
	vs.LastActionIcon = nil
	vs.LastActionButtonActive = false
	s.stopFeedbackTimerLocked(key)
	vs.RetryKind = RetryKindNone
	vs.FailedActionID = ""
	vs.FailedNotePath = ""
	vs.FailedNoteRoot = ""
	vs.errorFromBg = false
	vs.editSeq++
	actionSeq := vs.editSeq
	queueCtx, cancel := context.WithCancel(context.Background())
	vs.actionCancel = cancel
	s.mu.Unlock()
	s.notifyRedraw()

	go func() {
		defer cancel()

		unlockRPC, err := s.lockPluginRPCContext(queueCtx, pluginID)
		ctx, finish := context.WithTimeout(queueCtx, 120*time.Second)
		defer finish()
		var rt *Runtime
		if err == nil {
			rt, err = s.ensureRuntime(ctx, pluginID, nbRoot)
		}
		var res *ActionResult
		activeNote := s.activeNoteFor(nbRoot)
		if err == nil {
			rt.SetNotebookRoot(nbRoot)
			rt.SetActiveNote(activeNote)
			s.mu.RLock()
			stale := vs.formVersion != s.formVersions[sKey]
			staleSeq := vs.editSeq
			staleDrafts := pendingDraftValuesLocked(vs)
			s.mu.RUnlock()
			if stale {
				var fresh *UIPage
				var returned map[string]any
				fresh, returned, err = rt.RenderWithValuesResult(ctx, surface, staleDrafts)
				if err == nil {
					s.mu.Lock()
					if fresh != nil {
						vs.Page = fresh
						vs.lastLocale = rt.locale()
					}
					mergePageValuesUpToSeq(vs, fresh, returned, staleSeq, true)
					vs.formVersion = s.formVersions[sKey]
					s.mu.Unlock()
				}
			}
			if err == nil {
				s.mu.Lock()
				values := cloneAnyMap(vs.Values)
				for pk, pv := range extraPayload {
					if values == nil {
						values = make(map[string]any, len(extraPayload))
					}
					values[pk] = pv
				}
				actionSeq = vs.editSeq
				s.activeActionKey[pluginID] = key
				s.activeActionRT[pluginID] = rt
				s.mu.Unlock()
				scope := systemAction{notebookRoot: nbRoot, epoch: notebookEpoch}
				actionCtx := context.WithValue(ctx, systemActionKey{}, scope)
				res, err = rt.ActionWithDialogToken(actionCtx, surface, actionID, values, dialogToken)
				s.mu.Lock()
				if s.activeActionRT[pluginID] == rt && s.activeActionKey[pluginID] == key {
					delete(s.activeActionKey, pluginID)
					delete(s.activeActionRT, pluginID)
				}
				s.mu.Unlock()
			}
		}

		if err != nil && !errors.Is(ctx.Err(), context.Canceled) {
			files.LogErrorf("plugin action failed: id=%s action=%s err=%v", pluginID, actionID, err)
		}

		tone := resolveActionTone(res, err)
		var openTarget, revealTarget string
		reloadAfterCancel := false
		s.mu.Lock()
		if cur := s.views[key]; cur == vs {
			prevWasHeader := cur.Page.HasHeaderAction(actionID)
			cur.actionCancel = nil
			if cur.BusyAction != "__uninstall__" {
				cur.BusyAction = ""
			}
			cur.ActionProgress = ActionProgress{}
			cur.ChannelProgress = nil
			cur.lastNotebookRoot = nbRoot
			cur.lastActiveNote = activeNote
			if rt != nil && res != nil && res.Page != nil {
				cur.lastLocale = rt.locale()
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				cur.Notice = ""
				reloadAfterCancel = true
			} else if err != nil {
				cur.Error = UserErrorText(err)
				cur.LastActionID = actionID
				cur.LastActionTone = "danger"
				cur.LastActionMessage = err.Error()
				cur.LastActionBusyLabel = ""
				cur.LastActionSuccessLabel = ""
				cur.LastActionErrorLabel = ""
				cur.LastActionRetryLabel = ""
				cur.LastActionIcon = nil
				cur.LastActionButtonActive = false
				cur.LastActionWasHeader = prevWasHeader
				cur.RetryKind = RetryKindAction
				cur.FailedActionID = actionID
				cur.errorFromBg = true
			} else if res != nil {
				s.formVersions[sKey]++
				cur.formVersion = s.formVersions[sKey]
				cur.Error = ""
				cur.RetryKind = RetryKindNone
				cur.FailedActionID = ""
				cur.errorFromBg = false
				if tone == "success" && len(res.SyncedNotebooks) > 0 {
					s.clearNotebookSaveErrorsLocked(pluginID, res.SyncedNotebooks)
				}
				statusMsg := strings.TrimSpace(res.Status)
				if statusMsg != "" {
					cur.Notice = statusMsg
				}
				isHeader := prevWasHeader || res.Page.HasHeaderAction(actionID)
				if tone == "danger" && isHeader {
					if statusMsg == "" {
						statusMsg = "action failed"
					}
					cur.RetryKind = RetryKindAction
					cur.FailedActionID = actionID
					cur.errorFromBg = true
				}
				cur.LastActionID = actionID
				cur.LastActionTone = tone
				cur.LastActionMessage = statusMsg
				cur.LastActionBusyLabel = res.BusyLabel
				cur.LastActionSuccessLabel = res.SuccessLabel
				cur.LastActionErrorLabel = res.ErrorLabel
				cur.LastActionRetryLabel = res.RetryLabel
				if res.Icon != nil {
					icCopy := *res.Icon
					cur.LastActionIcon = &icCopy
				} else {
					cur.LastActionIcon = nil
				}
				cur.LastActionButtonActive = tone == "success"
				cur.LastActionWasHeader = isHeader
				if cur.LastActionButtonActive && !testing.Testing() && !isStickyActionButton(actionID) {
					s.stopFeedbackTimerLocked(key)
					s.feedbackTimers[key] = time.AfterFunc(2400*time.Millisecond, func() {
						s.mu.Lock()
						changed := false
						if v := s.views[key]; v != nil && v.LastActionID == actionID && v.LastActionButtonActive {
							v.LastActionButtonActive = false
							changed = true
						}
						delete(s.feedbackTimers, key)
						s.mu.Unlock()
						if changed {
							s.notifyRedraw()
						}
					})
				}
				keepDrafts := isStickyActionButton(actionID) && len(res.Values) == 0
				if res.Page != nil {
					cur.Page = res.Page
					cur.autosave.deferred = nil
					if cur.Page.Status == "" && statusMsg != "" {
						cur.Page.Status = statusMsg
					}
					for k, v := range res.Page.ExtractDefaultValues() {
						if cur.autosave.edits[k] != nil || (cur.editedControls[k] && (keepDrafts || cur.editedSeq[k] > actionSeq)) {
							continue
						}
						cur.Values[k] = v
						delete(cur.editedControls, k)
						delete(cur.editedSeq, k)
					}
				}
				for k, v := range res.Values {
					if cur.autosave.edits[k] != nil || (cur.editedControls[k] && cur.editedSeq[k] > actionSeq) {
						continue
					}
					cur.Values[k] = v
					delete(cur.editedControls, k)
					delete(cur.editedSeq, k)
				}
				openTarget = res.OpenPath
				revealTarget = res.RevealPath
			}
		}
		s.mu.Unlock()
		if unlockRPC != nil {
			unlockRPC()
		}
		s.notifyChanged()
		if reloadAfterCancel {
			s.ReloadSurfaceViewAsync(pluginID, surface)
		}

		if openTarget != "" && !rt.closed.Load() {
			openLocalPathInOS(rt.cfg.DownloadsDir, openTarget, false)
		}
		if revealTarget != "" && !rt.closed.Load() {
			openLocalPathInOS(rt.cfg.DownloadsDir, revealTarget, true)
		}
	}()
}

func (s *Supervisor) reportActionProgress(rt *Runtime, progress ActionProgress) {
	if rt == nil {
		return
	}
	pluginID := rt.manifest.ID
	const minRedrawInterval = 40 * time.Millisecond

	s.mu.Lock()
	if s.runtimes[pluginID] != rt || s.activeActionRT[pluginID] != rt {
		s.mu.Unlock()
		return
	}
	key, ok := s.activeActionKey[pluginID]
	if !ok {
		s.mu.Unlock()
		return
	}
	v := s.views[key]
	if v == nil || v.actionCancel == nil || v.BusyAction == "" || v.BusyAction == "__uninstall__" {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	var isFirst, isTerminal bool
	if progress.Channel != "" {
		if v.ChannelProgress == nil {
			v.ChannelProgress = make(map[string]ActionProgress, 4)
		}
		prev, existed := v.ChannelProgress[progress.Channel]
		if existed && prev == progress {
			s.mu.Unlock()
			return
		}
		v.ChannelProgress[progress.Channel] = progress
		isFirst = !existed
		isTerminal = !progress.Running || (progress.Total > 0 && progress.Done >= progress.Total) || (progress.HasProgress && progress.Progress >= 1)
	} else {
		prev := v.ActionProgress
		if prev == progress {
			s.mu.Unlock()
			return
		}
		v.ActionProgress = progress
		isFirst = prev == (ActionProgress{})
		isTerminal = (progress.Total > 0 && progress.Done >= progress.Total) || (progress.HasProgress && progress.Progress >= 1)
	}
	s.viewEpoch.Add(1)

	shouldRedraw := isFirst || isTerminal || now.Sub(s.lastProgressRedraw[pluginID]) >= minRedrawInterval
	if shouldRedraw {
		s.lastProgressRedraw[pluginID] = now
	}
	s.mu.Unlock()
	if shouldRedraw {
		s.notifyRedraw()
	}
}

func (s *Supervisor) isPluginBusyLocked(pluginID string) bool {
	if s.system.activeEvents[pluginID] != nil {
		return true
	}
	if s.replacingID == pluginID && s.installingID != "" {
		return true
	}
	for key, v := range s.views {
		if key.pluginID != pluginID {
			continue
		}
		if v.BusyAction != "" || v.actionCancel != nil || v.activeSaves > 0 || len(v.queuedSaves) > 0 || len(v.queuedRenames) > 0 || v.renameWorkerRunning {
			return true
		}
	}
	return false
}

// IsPluginBusyAnyNotebook reports whether pluginID has an active action,
// background save sync, or install/uninstall running in any notebook.
func (s *Supervisor) IsPluginBusyAnyNotebook(pluginID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isPluginBusyLocked(pluginID)
}

// IsPluginUninstalling reports whether pluginID is currently being uninstalled.
func (s *Supervisor) IsPluginUninstalling(pluginID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.installingID == "__uninstall__" && s.replacingID == pluginID
}

// UninstallError returns the last uninstall failure message for pluginID, if any.
func (s *Supervisor) UninstallError(pluginID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.uninstallErrors[pluginID]
}

// RestartPluginAsync stops any running process for pluginID (when idle) and
// reloads its Settings page view from a fresh process.
func (s *Supervisor) RestartPluginAsync(pluginID string) {
	s.mu.Lock()
	if s.isPluginBusyLocked(pluginID) {
		s.mu.Unlock()
		return
	}
	rt := s.runtimes[pluginID]
	delete(s.runtimes, pluginID)
	delete(s.activeActionKey, pluginID)
	delete(s.activeActionRT, pluginID)
	s.clearUninstallErrorLocked(pluginID)
	s.mu.Unlock()
	s.ClearWebViewErrors(pluginID)
	s.deleteCachedSettingsView(pluginID)
	if rt != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = rt.Shutdown(ctx)
			cancel()
			s.ReloadPluginViewAsync(pluginID)
		}()
		return
	}
	s.ReloadPluginViewAsync(pluginID)
}

func (s *Supervisor) CanCancelAction(pluginID string) bool {
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: SurfaceSettingsPage}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for vk, v := range s.views {
		if vk.pluginID != pluginID || vk.surface != SurfaceSettingsPage || v == nil {
			continue
		}
		if vk == key && v.actionCancel != nil {
			return true
		}
		if v.BusyAction == "__retry_note_saved__" {
			if v.retrySavePath != "" {
				if req := v.queuedSaves[v.retrySavePath]; req != nil {
					return true
				}
			} else {
				for _, req := range v.queuedSaves {
					if req != nil {
						return true
					}
				}
			}
		}
	}
	return false
}

func (s *Supervisor) CancelAction(pluginID string) {
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: SurfaceSettingsPage}
	s.mu.Lock()
	for vk, v := range s.views {
		if vk.pluginID != pluginID || vk.surface != SurfaceSettingsPage || v == nil {
			continue
		}
		if vk == key && v.actionCancel != nil {
			v.actionCancel()
		}
		if v.BusyAction == "__retry_note_saved__" {
			if v.retrySavePath != "" {
				if req := v.queuedSaves[v.retrySavePath]; req != nil && req.cancel != nil {
					req.cancel()
				}
				delete(v.queuedSaves, v.retrySavePath)
			} else {
				for _, req := range v.queuedSaves {
					if req != nil && req.cancel != nil {
						req.cancel()
					}
				}
			}
			v.BusyAction = ""
			v.retrySavePath = ""
			v.ActionProgress = ActionProgress{}
			v.ChannelProgress = nil
		} else if vk == key {
			v.ActionProgress = ActionProgress{}
			v.ChannelProgress = nil
		}
	}
	if activeKey, ok := s.activeActionKey[pluginID]; ok && activeKey == key {
		delete(s.activeActionKey, pluginID)
		delete(s.activeActionRT, pluginID)
	}
	s.viewEpoch.Add(1)
	s.mu.Unlock()
	s.notifyChanged()
}

// CancelPendingSaves cancels queued background note.saved sync tasks for pluginID
// in the current notebook without disturbing other notebooks or manual actions.
func (s *Supervisor) CancelPendingSaves(pluginID string) {
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: SurfaceSettingsPage}
	s.mu.Lock()
	if v := s.views[key]; v != nil {
		for _, req := range v.queuedSaves {
			if req != nil && req.cancel != nil {
				req.cancel()
			}
		}
		clear(v.queuedSaves)
		if v.renameCancel != nil {
			v.renameCancel()
		}
		v.queuedRenames = nil
		if v.BusyAction == "__retry_note_saved__" {
			v.BusyAction = ""
			v.retrySavePath = ""
			v.ActionProgress = ActionProgress{}
			v.ChannelProgress = nil
		}
	}
	s.viewEpoch.Add(1)
	s.mu.Unlock()
	s.notifyChanged()
}

// RetryPluginAsync retries the last failed operation for pluginID in the current notebook,
// distinguishing action/event/uninstall retries from full page reloads.
func (s *Supervisor) RetryPluginAsync(pluginID string) {
	s.RetrySurfaceAsync(pluginID, SurfaceSettingsPage)
}

// RetrySurfaceAsync retries the last failed operation for one plugin surface in the current notebook.
func (s *Supervisor) RetrySurfaceAsync(pluginID string, surface Surface) {
	nbRoot := s.NotebookRoot()
	key := viewKey{pluginID: pluginID, notebookRoot: nbRoot, surface: surface}

	s.mu.Lock()
	vs := s.views[key]
	if vs == nil {
		s.mu.Unlock()
		s.ReloadSurfaceViewAsync(pluginID, surface)
		return
	}
	if vs.Loading || vs.BusyAction != "" {
		s.mu.Unlock()
		return
	}
	snapshot := s.snapshotViewLocked(key, vs)
	kind := snapshot.RetryKind
	actionID := snapshot.FailedActionID
	notePath := snapshot.FailedNotePath
	noteRoot := snapshot.FailedNoteRoot
	if kind == RetryKindNoteSaved {
		if noteRoot == "" {
			noteRoot = nbRoot
		}
		target := s.views[viewKey{pluginID, noteRoot, SurfaceSettingsPage}]
		if target == nil || target.BusyAction != "" {
			s.mu.Unlock()
			return
		}
		failedEvt, hasFailedEvt := target.failedSaveEvents[notePath]
		if !hasFailedEvt {
			if strings.HasPrefix(notePath, "dir:") {
				cleanDir := filepath.Clean(strings.TrimPrefix(notePath, "dir:"))
				relFolder, ok := relativeNotePath(noteRoot, cleanDir)
				if !ok || relFolder == "" || relFolder == "." {
					s.mu.Unlock()
					s.ReloadSurfaceViewAsync(pluginID, surface)
					return
				}
				failedEvt = failedNoteEvent{
					event:     "note.deleted",
					absPath:   cleanDir,
					relFolder: relFolder,
				}
			} else {
				relSlash, ok := relativeNotePath(noteRoot, notePath)
				if !ok || relSlash == "" || relSlash == "." {
					s.mu.Unlock()
					s.ReloadSurfaceViewAsync(pluginID, surface)
					return
				}
				failedEvt = failedNoteEvent{
					event:    "note.saved",
					absPath:  notePath,
					relSlash: relSlash,
				}
			}
		} else if failedEvt.relFolder == "" && failedEvt.relSlash == "" {
			relSlash, ok := relativeNotePath(noteRoot, failedEvt.absPath)
			if !ok || relSlash == "" || relSlash == "." {
				s.mu.Unlock()
				s.ReloadSurfaceViewAsync(pluginID, surface)
				return
			}
			if strings.HasPrefix(notePath, "dir:") {
				failedEvt.relFolder = relSlash
			} else {
				failedEvt.relSlash = relSlash
			}
		}
		target.BusyAction = "__retry_note_saved__"
		target.retrySavePath = notePath
		s.mu.Unlock()
		s.notifyChanged()
		if failedEvt.event == "note.deleted" {
			if failedEvt.relFolder != "" || strings.HasPrefix(notePath, "dir:") {
				cleanDir := failedEvt.absPath
				if cleanDir == "" {
					cleanDir = filepath.Clean(strings.TrimPrefix(notePath, "dir:"))
				}
				s.queueFolderDeleted(pluginID, noteRoot, cleanDir, failedEvt.relFolder)
				return
			}
			absPath := failedEvt.absPath
			if absPath == "" {
				absPath = notePath
			}
			s.queueNoteDeleted(pluginID, noteRoot, absPath, failedEvt.relSlash)
			return
		}
		absPath := failedEvt.absPath
		if absPath == "" {
			absPath = notePath
		}
		s.queueNoteSaved(pluginID, noteRoot, absPath, failedEvt.relSlash)
		return
	}
	s.mu.Unlock()

	switch kind {
	case RetryKindAction:
		if actionID != "" {
			var payload map[string]any
			if snapshot.BackgroundError != nil && snapshot.BackgroundError.RetryAction == actionID {
				payload = cloneAnyMap(snapshot.BackgroundError.RetryPayload)
			}
			s.triggerSurfaceActionAsync(pluginID, surface, actionID, payload)
			return
		}
		s.ReloadSurfaceViewAsync(pluginID, surface)
	case RetryKindUninstall:
		s.UninstallAsync(pluginID, nil)
	default:
		s.ReloadSurfaceViewAsync(pluginID, surface)
	}
}

func pluginOutputPath(downloadsDir, rawPath string, reveal bool) (string, os.FileInfo) {
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if !filepath.IsAbs(cleaned) || !filepath.IsAbs(downloadsDir) {
		return "", nil
	}
	rel, err := filepath.Rel(downloadsDir, cleaned)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil
	}
	root, err := os.OpenRoot(downloadsDir)
	if err != nil {
		return "", nil
	}
	defer root.Close()
	if err := checkPluginParents(root, rel); err != nil {
		return "", nil
	}
	info, err := root.Lstat(rel)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return "", nil
	}
	if !reveal && info.IsDir() && strings.EqualFold(filepath.Ext(cleaned), ".app") {
		return "", nil
	}
	if !reveal && !info.IsDir() {
		switch strings.ToLower(filepath.Ext(cleaned)) {
		case ".html", ".htm", ".pdf", ".txt", ".md", ".markdown", ".csv", ".tsv",
			".png", ".jpg", ".jpeg", ".webp", ".gif", ".docx", ".xlsx", ".pptx":
		default:
			return "", nil
		}
	}
	return cleaned, info
}

// OpenLogFile opens Block's diagnostic log file in the OS default viewer
// (falling back to the logs folder if the file has not been created yet).
func OpenLogFile() {
	logPath := files.LogFilePath()
	if strings.TrimSpace(logPath) == "" {
		return
	}
	info, err := os.Stat(logPath)
	if err != nil {
		logPath = filepath.Dir(logPath)
		info, err = os.Stat(logPath)
		if err != nil {
			return
		}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if info.IsDir() {
			cmd = exec.Command("open", "-a", "Finder", logPath)
		} else {
			cmd = exec.Command("open", logPath)
		}
	case "windows":
		cmd = exec.Command("explorer.exe", logPath)
	default:
		cmd = exec.Command("xdg-open", logPath)
	}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

func openLocalPathInOS(downloadsDir, rawPath string, reveal bool) {
	cleaned, info := pluginOutputPath(downloadsDir, rawPath, reveal)
	if info == nil {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if reveal {
			cmd = exec.Command("open", "-R", cleaned)
		} else if info.IsDir() {
			cmd = exec.Command("open", "-a", "Finder", cleaned)
		} else {
			cmd = exec.Command("open", cleaned)
		}
	case "windows":
		if reveal && !info.IsDir() {
			cmd = exec.Command("explorer.exe", "/select,"+cleaned)
		} else {
			cmd = exec.Command("explorer.exe", cleaned)
		}
	default:
		target := cleaned
		if reveal && !info.IsDir() {
			target = filepath.Dir(cleaned)
		}
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

func (s *Supervisor) ShutdownAll() {
	// Release host calls parked on the UI thread first: ShutdownAll usually
	// runs on that thread, and a plugin waiting on it would stall shutdown.
	s.StopMCPServer()
	if c, ok := s.cfg.UI.(interface{ HostClosing() }); ok {
		c.HostClosing()
	}
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	s.FlushPendingAutosaves(flushCtx)
	flushCancel()
	s.CloseActiveStage()
	s.clearAllPluginAssets()
	s.clearAllThemeSkins()
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.wasmCancel != nil {
		s.wasmCancel()
	}
	s.mu.Lock()
	s.stopping = true
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleSweepArmed = false
	}
	if s.freeMemTimer != nil {
		s.freeMemTimer.Stop()
		s.freeMemTimer = nil
	}
	s.stopDevRetryTimer()
	for k := range s.liveTimers {
		s.stopLiveTimerLocked(k)
	}
	clear(s.liveViewedAt)
	clear(s.liveIntervals)
	for k := range s.feedbackTimers {
		s.stopFeedbackTimerLocked(k)
	}
	var cancels []context.CancelFunc
	for _, v := range s.views {
		if v == nil {
			continue
		}
		for _, edit := range v.autosave.edits {
			if edit != nil && edit.timer != nil {
				edit.timer.Stop()
				edit.timer = nil
			}
		}
		if v.actionCancel != nil {
			cancels = append(cancels, v.actionCancel)
			v.actionCancel = nil
		}
		for _, req := range v.queuedSaves {
			if req != nil && req.cancel != nil {
				cancels = append(cancels, req.cancel)
				req.cancel = nil
			}
		}
		if v.renameCancel != nil {
			cancels = append(cancels, v.renameCancel)
			v.renameCancel = nil
		}
		v.queuedRenames = nil
	}
	rts := make([]*Runtime, 0, len(s.runtimes))
	for id, rt := range s.runtimes {
		rts = append(rts, rt)
		delete(s.runtimes, id)
	}
	s.mu.Unlock()

	s.notifyMenubarChanged()
	s.notifySystemEventSubscribersChanged()

	for _, fn := range cancels {
		fn()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for _, rt := range rts {
		if rt == nil {
			continue
		}
		wg.Add(1)
		go func(r *Runtime) {
			defer wg.Done()
			_ = r.Shutdown(ctx)
		}(rt)
	}
	wg.Wait()
	evictDone := make(chan struct{})
	go func() {
		s.evictWG.Wait()
		close(evictDone)
	}()
	evictFinished := true
	evictTimer := time.NewTimer(250 * time.Millisecond)
	select {
	case <-evictDone:
		evictTimer.Stop()
	case <-evictTimer.C:
		evictFinished = false
	}
	warmupFinished := true
	if s.warmupDone != nil && s.hydrated.Load() {
		warmupTimer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-s.warmupDone:
			warmupTimer.Stop()
		case <-warmupTimer.C:
			warmupFinished = false
		}
	}
	cacheDone := make(chan struct{})
	go func() {
		s.cacheWG.Wait()
		close(cacheDone)
	}()
	cacheTimer := time.NewTimer(300 * time.Millisecond)
	select {
	case <-cacheDone:
		cacheTimer.Stop()
	case <-cacheTimer.C:
	}
	if warmupFinished && evictFinished && s.wasmEngine != nil {
		_ = s.wasmEngine.Close(context.Background())
	}
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if slice, ok := v.([]string); ok {
			cp := make([]string, len(slice))
			copy(cp, slice)
			out[k] = cp
		} else {
			out[k] = v
		}
	}
	return out
}

func cloneChannelProgress(in map[string]ActionProgress) map[string]ActionProgress {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]ActionProgress, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Supervisor) selectBackgroundErrorLocked(pluginID, nbRoot string) (BackgroundError, bool) {
	perPlugin := s.bgErrors[pluginID]
	if len(perPlugin) == 0 {
		return BackgroundError{}, false
	}
	if nbRoot != "" {
		if entry, ok := perPlugin[nbRoot]; ok {
			return entry, true
		}
		cleanRoot := cleanNotebookKey(nbRoot)
		for k, entry := range perPlugin {
			if cleanNotebookKey(k) == cleanRoot {
				return entry, true
			}
		}
	}
	if entry, ok := perPlugin["default"]; ok {
		return entry, true
	}
	keys := make([]string, 0, len(perPlugin))
	for k := range perPlugin {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return perPlugin[keys[0]], true
}

func (s *Supervisor) snapshotViewLocked(current viewKey, in *PluginViewState) PluginViewState {
	var iconCopy *UIIcon
	if in.LastActionIcon != nil {
		ic := *in.LastActionIcon
		iconCopy = &ic
	}
	out := PluginViewState{
		Loading:                in.Loading,
		Refreshing:             in.Refreshing,
		BusyAction:             in.BusyAction,
		ActionProgress:         in.ActionProgress,
		ChannelProgress:        cloneChannelProgress(in.ChannelProgress),
		Error:                  in.Error,
		Notice:                 in.Notice,
		Page:                   in.Page,
		Values:                 cloneAnyMap(in.Values),
		LastActionID:           in.LastActionID,
		LastActionTone:         in.LastActionTone,
		LastActionMessage:      in.LastActionMessage,
		LastActionBusyLabel:    in.LastActionBusyLabel,
		LastActionSuccessLabel: in.LastActionSuccessLabel,
		LastActionErrorLabel:   in.LastActionErrorLabel,
		LastActionRetryLabel:   in.LastActionRetryLabel,
		LastActionIcon:         iconCopy,
		LastActionButtonActive: in.LastActionButtonActive,
		LastActionWasHeader:    in.LastActionWasHeader,
		AutosaveTone:           in.AutosaveTone,
		AutosaveMessage:        in.AutosaveMessage,
		RetryKind:              in.RetryKind,
		FailedActionID:         in.FailedActionID,
		FailedNotePath:         in.FailedNotePath,
		FailedNoteRoot:         in.FailedNoteRoot,
	}
	if current.surface == SurfaceSettingsPage {
		// Scope PendingSaves to the current notebook so badge count, menu item, and
		// CancelPendingSaves all act on the exact same scope.
		out.PendingSaves = len(in.queuedSaves) + len(in.queuedRenames)
		if out.BusyAction == "" {
			for key, v := range s.views {
				if key.pluginID == current.pluginID && key.surface == SurfaceSettingsPage && v != nil && v.BusyAction == "__retry_note_saved__" {
					out.BusyAction = v.BusyAction
					out.ActionProgress = v.ActionProgress
					break
				}
			}
		}
		var failedPath, failedRoot, failure string
		var failedPaused bool
		for key, v := range s.views {
			if key.pluginID != current.pluginID || key.surface != SurfaceSettingsPage {
				continue
			}
			for path, message := range v.failedSaves {
				if v.queuedSaves[path] != nil {
					continue
				}
				preferCurrent := key == current && failedRoot != current.notebookRoot
				samePriority := (key == current) == (failedRoot == current.notebookRoot)
				if failedPath == "" || preferCurrent || (samePriority && path < failedPath) {
					failedPath, failedRoot, failure = path, key.notebookRoot, message
					failedPaused = v.savePausedConfirm[path]
				}
			}
		}
		if out.Error == "" && out.BusyAction == "" && out.RetryKind == RetryKindNone && failedPath != "" {
			if failedRoot != current.notebookRoot {
				failure = filepath.Base(failedRoot) + " / " + failure
			}
			out.Error = failure
			out.FailedNotePath = failedPath
			out.FailedNoteRoot = failedRoot
			out.RetryKind = RetryKindNoteSaved
			out.SavePausedConfirm = failedPaused
		}
		if out.Error == "" && out.BusyAction == "" && out.RetryKind == RetryKindNone {
			if bgErr, ok := s.selectBackgroundErrorLocked(current.pluginID, current.notebookRoot); ok {
				cp := bgErr
				cp.RetryPayload = cloneAnyMap(bgErr.RetryPayload)
				out.BackgroundError = &cp
				out.Error = bgErr.Detail
				if out.Error == "" {
					out.Error = bgErr.Label
				}
				if bgErr.RetryAction != "" {
					out.RetryKind = RetryKindAction
					out.FailedActionID = bgErr.RetryAction
				} else {
					out.RetryKind = RetryKindReload
				}
			}
		}
	}
	return out
}

type notInstalledError string

func (e notInstalledError) Error() string { return "plugin not installed: " + string(e) }

func osErrNotInstalled(id string) error { return notInstalledError(id) }

type pluginDisabledError string

func (e pluginDisabledError) Error() string { return "plugin disabled: " + string(e) }

func errPluginDisabled(id string) error { return pluginDisabledError(id) }

func isPluginDisabledError(err error) bool {
	var disabledErr pluginDisabledError
	return errors.As(err, &disabledErr)
}

type pluginReplacingError string

func (e pluginReplacingError) Error() string { return "plugin is stopping or being replaced" }

func errPluginReplacing(id string) error { return pluginReplacingError(id) }

func isPluginReplacingError(err error) bool {
	var replacingErr pluginReplacingError
	return errors.As(err, &replacingErr)
}

func (s *Supervisor) recoverViewsAfterReplaceLocked(pluginID string) []viewKey {
	if pluginID == "" {
		return nil
	}
	activeNB := cleanNotebookKey(s.NotebookRoot())
	var reload []viewKey
	changed := false
	for k, vs := range s.views {
		if k.pluginID != pluginID || vs == nil {
			continue
		}
		if vs.RetryKind == RetryKindUninstall || vs.errorFromBg {
			continue
		}
		if vs.pendingReload || (vs.Page == nil && (vs.Loading || vs.Error != "")) || vs.Error == errPluginReplacing(pluginID).Error() {
			vs.Loading = false
			vs.pendingReload = false
			vs.Error = ""
			vs.RetryKind = RetryKindNone
			vs.initialLoadStarted = false
			vs.cachedSnapValid = false
			changed = true
			if cleanNotebookKey(k.notebookRoot) == activeNB {
				reload = append(reload, k)
			}
		}
	}
	if changed {
		s.viewEpoch.Add(1)
	}
	return reload
}

func (s *Supervisor) clearNotebookSaveErrorsLocked(pluginID string, roots []string) {
	if len(roots) == 0 {
		return
	}
	clearedRoots := make(map[string]bool, len(roots))
	for _, root := range roots {
		if key := cleanNotebookKey(root); key != "" {
			clearedRoots[key] = true
		}
	}
	for key, view := range s.views {
		if key.pluginID == pluginID && key.surface == SurfaceSettingsPage && view != nil && clearedRoots[cleanNotebookKey(key.notebookRoot)] {
			clear(view.failedSaves)
			clear(view.failedSaveEvents)
			clear(view.savePausedConfirm)
		}
	}
}

// SetActiveSettingsTab updates which Settings tab is currently open so plugins
// whose Settings page or embedded settings section is visible are kept warm.
func (s *Supervisor) SetActiveSettingsTab(tab string) {
	if s == nil {
		return
	}
	tab = strings.TrimSpace(tab)
	s.mu.Lock()
	prev := s.activeSettingsTab
	if prev == tab {
		s.mu.Unlock()
		return
	}
	s.activeSettingsTab = tab
	var touch []*Runtime
	if pid, ok := strings.CutPrefix(prev, "plugin:"); ok && pid != "" {
		if rt := s.runtimes[pid]; rt != nil {
			touch = append(touch, rt)
		}
	} else if prev != "" {
		for i := range s.installed {
			app := &s.installed[i]
			if !app.Enabled || app.Manifest.Contributes == nil {
				continue
			}
			for _, sec := range app.Manifest.Contributes.SettingsSections {
				if sec.Tab == prev {
					if rt := s.runtimes[app.Manifest.ID]; rt != nil {
						touch = append(touch, rt)
					}
					break
				}
			}
		}
	}
	for _, rt := range touch {
		rt.touchActivity()
	}
	if len(touch) > 0 && !s.stopping {
		s.ensureIdleSweepLocked()
	}
	s.mu.Unlock()
}

func (s *Supervisor) touchPluginRuntimeActivity(pluginID string) {
	if s == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	s.mu.Lock()
	if rt := s.runtimes[pluginID]; rt != nil {
		rt.touchActivity()
		s.ensureIdleSweepLocked()
	}
	s.mu.Unlock()
}

func (s *Supervisor) isPluginSettingsOpenLocked(pluginID string) bool {
	tab := s.activeSettingsTab
	if tab == "" {
		return false
	}
	if pid, ok := strings.CutPrefix(tab, "plugin:"); ok {
		return pid == pluginID
	}
	for i := range s.installed {
		app := &s.installed[i]
		if app.Manifest.ID != pluginID || !app.Enabled || app.Manifest.Contributes == nil {
			continue
		}
		for _, sec := range app.Manifest.Contributes.SettingsSections {
			if sec.Tab == tab {
				return true
			}
		}
	}
	return false
}

func (s *Supervisor) isPluginStageActive(pluginID string) bool {
	s.stageMu.RLock()
	defer s.stageMu.RUnlock()
	return s.activeStage != nil && s.activeStage.PluginID == pluginID
}

func (s *Supervisor) hasActiveDialog(pluginID string) bool {
	var dialogIDs []string
	hasViewToken := false
	s.mu.RLock()
	for i := range s.installed {
		if s.installed[i].Manifest.ID == pluginID && s.installed[i].Manifest.Contributes != nil {
			for _, d := range s.installed[i].Manifest.Contributes.Dialogs {
				dialogIDs = append(dialogIDs, d.ID)
			}
			break
		}
	}
	for k, vs := range s.views {
		if k.pluginID != pluginID || vs == nil {
			continue
		}
		if did, ok := strings.CutPrefix(string(k.surface), SurfacePrefixDialog); ok {
			if !slices.Contains(dialogIDs, did) {
				dialogIDs = append(dialogIDs, did)
			}
			if vs.dialogToken != "" {
				hasViewToken = true
			}
		}
	}
	s.mu.RUnlock()

	if s.cfg.UI != nil {
		for _, did := range dialogIDs {
			if s.cfg.UI.ActiveDialogToken(pluginID, did) != "" {
				return true
			}
		}
		return false
	}
	return hasViewToken
}

func (s *Supervisor) hasActiveLiveViewLocked(pluginID string, now time.Time) bool {
	for k, t := range s.liveTimers {
		if k.pluginID == pluginID && t != nil {
			return true
		}
	}
	for k, viewedAt := range s.liveViewedAt {
		if k.pluginID != pluginID || viewedAt.IsZero() {
			continue
		}
		maxIdle := max(s.liveIntervals[k]*2, 2500*time.Millisecond)
		if now.Sub(viewedAt) <= maxIdle {
			return true
		}
	}
	return false
}

func (s *Supervisor) hasPendingAutosaveLocked(pluginID string) bool {
	for k, vs := range s.views {
		if k.pluginID != pluginID || vs == nil {
			continue
		}
		if vs.autosave.running || len(vs.autosave.edits) > 0 {
			return true
		}
	}
	return false
}

func (s *Supervisor) hasPendingSystemEvents(pluginID string) bool {
	s.system.mu.Lock()
	defer s.system.mu.Unlock()
	q := s.system.events[pluginID]
	return q != nil && len(q.pending) > 0
}

func (s *Supervisor) ensureIdleSweepLocked() {
	if s.stopping || len(s.runtimes) == 0 || s.idleSweepArmed {
		return
	}
	delay, hasEligible := s.nextIdleSweepDelayLocked(time.Now())
	if !hasEligible {
		return
	}
	s.idleSweepArmed = true
	if s.idleTimer == nil {
		s.idleTimer = time.AfterFunc(delay, s.sweepIdleRuntimes)
	} else {
		s.idleTimer.Reset(delay)
	}
}

func (s *Supervisor) nextIdleSweepDelayLocked(now time.Time) (time.Duration, bool) {
	timeout := s.idleTimeout
	if timeout <= 0 {
		timeout = defaultRuntimeIdleTimeout
	}
	sweep := s.idleSweepInterval
	if sweep <= 0 {
		sweep = defaultRuntimeIdleSweepInterval
	}
	minDelay := min(sweep, timeout)
	var best time.Duration
	found := false
	for _, rt := range s.runtimes {
		if rt == nil || rt.closed.Load() || rt.shuttingDown.Load() {
			continue
		}
		targetTimeout := timeout
		if rt.manifest.HasPermission(PermEventsUI) {
			if rt.CommittedMemoryBytes() <= residentHighWaterBytes {
				continue
			}
			targetTimeout = residentHighWaterIdleTimeout
		}
		last := rt.lastActiveAt()
		if last.IsZero() {
			continue
		}
		rem := targetTimeout - now.Sub(last)
		if rem <= 0 {
			rem = sweep
		}
		if !found || rem < best {
			best = rem
			found = true
		}
	}
	if !found {
		return 0, false
	}
	if best < minDelay {
		return minDelay, true
	}
	return best, true
}

func (s *Supervisor) sweepIdleRuntimes() {
	type candidate struct {
		pluginID string
		rt       *Runtime
		resident bool
		timeout  time.Duration
	}

	now := time.Now()
	s.mu.Lock()
	if s.stopping {
		s.idleSweepArmed = false
		s.mu.Unlock()
		return
	}
	timeout := s.idleTimeout
	if timeout <= 0 {
		timeout = defaultRuntimeIdleTimeout
	}
	var candidates []candidate
	for pluginID, rt := range s.runtimes {
		if rt == nil || rt.closed.Load() || rt.shuttingDown.Load() {
			continue
		}
		resident := rt.manifest.HasPermission(PermEventsUI)
		targetTimeout := timeout
		if resident {
			if rt.CommittedMemoryBytes() <= residentHighWaterBytes {
				continue
			}
			targetTimeout = residentHighWaterIdleTimeout
		}
		last := rt.lastActiveAt()
		if last.IsZero() || now.Sub(last) < targetTimeout {
			continue
		}
		candidates = append(candidates, candidate{
			pluginID: pluginID,
			rt:       rt,
			resident: resident,
			timeout:  targetTimeout,
		})
	}
	s.mu.Unlock()

	evictedCount := 0
	var rebuildResidentIDs []string
	for _, c := range candidates {
		unlockRPC, ok := s.tryLockPluginRPC(c.pluginID)
		if !ok {
			continue
		}
		if s.isPluginStageActive(c.pluginID) || s.hasActiveDialog(c.pluginID) || s.hasPendingSystemEvents(c.pluginID) || s.hasActiveSystemBadge(c.pluginID) {
			unlockRPC()
			continue
		}
		if s.contrib != nil {
			if _, running := s.contrib.runningCommandNote(c.pluginID); running {
				unlockRPC()
				continue
			}
		}

		s.mu.Lock()
		now = time.Now()
		last := c.rt.lastActiveAt()
		_, hasActionKey := s.activeActionKey[c.pluginID]
		committed := c.rt.CommittedMemoryBytes()
		residentStillHigh := !c.resident || committed > residentHighWaterBytes
		busy := s.stopping ||
			s.replacingID == c.pluginID ||
			s.runtimes[c.pluginID] != c.rt ||
			c.rt.closed.Load() ||
			c.rt.shuttingDown.Load() ||
			!residentStillHigh ||
			c.rt.isIdleBusy() ||
			last.IsZero() ||
			now.Sub(last) < c.timeout ||
			s.isPluginBusyLocked(c.pluginID) ||
			s.hasPendingAutosaveLocked(c.pluginID) ||
			s.activeActionRT[c.pluginID] != nil ||
			hasActionKey ||
			s.isPluginSettingsOpenLocked(c.pluginID) ||
			s.hasActiveLiveViewLocked(c.pluginID, now)
		if busy {
			s.mu.Unlock()
			unlockRPC()
			continue
		}
		delete(s.runtimes, c.pluginID)
		s.evictWG.Add(1)
		s.mu.Unlock()

		if c.resident {
			files.LogInfof("plugin resident runtime high-water recycled: id=%s committed=%d idle=%s",
				c.pluginID, committed, now.Sub(last).Round(time.Millisecond))
		}
		shutCtx, cancel := context.WithTimeout(s.wasmCtx, 2*time.Second)
		_ = c.rt.Shutdown(shutCtx)
		cancel()
		s.evictWG.Done()
		unlockRPC()
		evictedCount++
		if c.resident {
			rebuildResidentIDs = append(rebuildResidentIDs, c.pluginID)
		}
	}

	s.mu.Lock()
	s.idleSweepArmed = false
	shouldRelease := evictedCount > 0 && !s.stopping
	if !s.stopping {
		s.ensureIdleSweepLocked()
	}
	s.mu.Unlock()
	if shouldRelease {
		s.triggerMemoryRelease()
	}
	for _, pid := range rebuildResidentIDs {
		go s.rebuildResidentRuntime(pid)
	}
}

func (s *Supervisor) rebuildResidentRuntime(pluginID string) {
	if s == nil || s.isStopping() {
		return
	}
	inst, ok := s.GetInstalled(pluginID)
	if !ok || !inst.Enabled || inst.Manifest.IsDeclarativeOnly() || !inst.Manifest.HasPermission(PermEventsUI) {
		return
	}
	unlock, err := s.lockPluginRPCContext(s.wasmCtx, pluginID)
	if err != nil {
		return
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(s.wasmCtx, 5*time.Second)
	defer cancel()
	if _, err := s.ensureRuntime(ctx, pluginID, s.NotebookRoot()); err != nil && s.wasmCtx.Err() == nil {
		files.LogWarnf("rebuild resident plugin runtime failed: id=%s err=%v", pluginID, err)
	}
}

// IsDevPlugin reports whether pluginID is currently installed from the local
// development folder (apps-dev / dev: source).
func (s *Supervisor) IsDevPlugin(pluginID string) bool {
	if s == nil {
		return false
	}
	inst, ok := s.GetInstalled(strings.TrimSpace(pluginID))
	return ok && inst.Dev
}

// RecordWebViewError records a frontend runtime/resource error reported by a
// plugin Stage or FileViewer WebView so UI diagnostics ("Copy Error for AI")
// can attach it alongside backend logs.
func (s *Supervisor) RecordWebViewError(pluginID, detail string) {
	if s == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	msg := strings.TrimSpace(detail)
	if pid == "" || msg == "" {
		return
	}
	if len(msg) > maxWebViewErrorLen {
		msg = msg[:maxWebViewErrorLen] + "…"
	}
	files.LogWarnf("plugin webview error: id=%s detail=%s", pid, msg)
	s.webViewErrMu.Lock()
	if s.webViewErrors == nil {
		s.webViewErrors = make(map[string][]webViewErrorEntry)
	}
	list := append(s.webViewErrors[pid], webViewErrorEntry{
		At:     time.Now(),
		Detail: msg,
	})
	if len(list) > maxWebViewErrorsPerPlugin {
		list = append([]webViewErrorEntry(nil), list[len(list)-maxWebViewErrorsPerPlugin:]...)
	}
	s.webViewErrors[pid] = list
	s.webViewErrMu.Unlock()
}

// ClearWebViewErrors removes cached frontend runtime errors for pluginID
// (called when the plugin is restarted or uninstalled).
func (s *Supervisor) ClearWebViewErrors(pluginID string) {
	if s == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	s.webViewErrMu.Lock()
	delete(s.webViewErrors, pid)
	s.webViewErrMu.Unlock()
}

// RecentWebViewErrors returns recent frontend errors captured from a plugin's
// Stage or FileViewer WebViews in chronological order.
func (s *Supervisor) RecentWebViewErrors(pluginID string) []string {
	if s == nil {
		return nil
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil
	}
	s.webViewErrMu.Lock()
	entries := s.webViewErrors[pid]
	if len(entries) == 0 {
		s.webViewErrMu.Unlock()
		return nil
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = fmt.Sprintf("[%s] %s", e.At.Format("15:04:05"), e.Detail)
	}
	s.webViewErrMu.Unlock()
	return out
}

// RegisterPluginAsset mints a 256-bit same-origin asset token bound to pluginID
// for zero-copy streaming via /__asset/<token>/<filename>.
func (s *Supervisor) RegisterPluginAsset(pluginID, canonPath, filename, mimeType string) (string, error) {
	if s == nil {
		return "", errors.New("plugin supervisor is nil")
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" || strings.TrimSpace(canonPath) == "" {
		return "", errors.New("plugin_id and path are required")
	}
	token := randomHex(32) // 256-bit cryptographically random hex token
	name := filepath.Base(strings.TrimSpace(filename))
	if name == "" || name == "." || name == ".." {
		name = filepath.Base(canonPath)
	}
	s.assetMu.Lock()
	if s.stageAssets == nil {
		s.stageAssets = make(map[string]StageAsset)
	}
	if s.stageAssetTokens == nil {
		s.stageAssetTokens = make(map[string][]string)
	}
	s.stageAssets[token] = StageAsset{
		PluginID:  pid,
		CanonPath: canonPath,
		Filename:  name,
		MIMEType:  strings.TrimSpace(mimeType),
		CreatedAt: time.Now(),
	}
	tokens := append(s.stageAssetTokens[pid], token)
	if len(tokens) > maxStageAssetsPerPlugin {
		excess := len(tokens) - maxStageAssetsPerPlugin
		for _, old := range tokens[:excess] {
			delete(s.stageAssets, old)
		}
		tokens = append([]string(nil), tokens[excess:]...)
	}
	s.stageAssetTokens[pid] = tokens
	s.assetMu.Unlock()
	return token, nil
}

// ResolvePluginAsset validates that token belongs to pluginID and returns the
// bound StageAsset metadata.
func (s *Supervisor) ResolvePluginAsset(pluginID, token string) (StageAsset, bool) {
	if s == nil {
		return StageAsset{}, false
	}
	pid := strings.TrimSpace(pluginID)
	tok := strings.TrimSpace(token)
	if pid == "" || len(tok) != 64 {
		return StageAsset{}, false
	}
	s.assetMu.RLock()
	asset, ok := s.stageAssets[tok]
	s.assetMu.RUnlock()
	if !ok || !strings.EqualFold(asset.PluginID, pid) {
		return StageAsset{}, false
	}
	return asset, true
}

func (s *Supervisor) revokePluginAssets(pluginID string) {
	if s == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	s.assetMu.Lock()
	for _, tok := range s.stageAssetTokens[pid] {
		delete(s.stageAssets, tok)
	}
	delete(s.stageAssetTokens, pid)
	s.assetMu.Unlock()
}

func (s *Supervisor) clearAllPluginAssets() {
	if s == nil {
		return
	}
	s.assetMu.Lock()
	clear(s.stageAssets)
	clear(s.stageAssetTokens)
	s.assetMu.Unlock()
}

func (s *Supervisor) syncActiveLanguagesAndViewers(installed []InstalledApp, seq uint64) {
	prevExtGen := FileViewerExtensionsGeneration()
	SyncActiveLanguagesSeq(s.managedFormats(installed), seq)
	if FileViewerExtensionsGeneration() != prevExtGen {
		s.notifyIgnoredDirsChanged(true)
	}
}

func (s *Supervisor) triggerMemoryRelease() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	releaseFn := s.onMemoryRelease
	if releaseFn == nil {
		s.scheduleFreeOSMemoryLocked()
	}
	s.mu.Unlock()
	if releaseFn != nil {
		releaseFn(idleFreeOSMemoryDebounce)
	}
}

// SetMemoryReleaseFunc installs a shared host memory-release scheduler so
// idle plugin eviction shares debounce and cooldown with the host app.
func (s *Supervisor) SetMemoryReleaseFunc(fn func(time.Duration)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onMemoryRelease = fn
	s.mu.Unlock()
}

func (s *Supervisor) scheduleFreeOSMemoryLocked() {
	if s.stopping {
		return
	}
	delay := idleFreeOSMemoryDebounce
	if !s.lastFreeOSMem.IsZero() {
		if rem := idleFreeOSMemoryCooldown - time.Since(s.lastFreeOSMem); rem > delay {
			delay = rem
		}
	}
	s.freeMemSeq++
	seq := s.freeMemSeq
	if s.freeMemTimer != nil {
		s.freeMemTimer.Stop()
	}
	s.freeMemTimer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		if s.stopping || s.freeMemSeq != seq {
			s.mu.Unlock()
			return
		}
		s.freeMemTimer = nil
		s.lastFreeOSMem = time.Now()
		s.mu.Unlock()
		debug.FreeOSMemory()
	})
}

const maxPluginURIBytes = 32 * 1024

func parsePluginURI(rawURL string) (string, URIRequest, error) {
	if rawURL == "" {
		return "", URIRequest{}, errors.New("plugin uri is empty")
	}
	if len(rawURL) > maxPluginURIBytes {
		return "", URIRequest{}, fmt.Errorf("plugin uri exceeds %d byte limit", maxPluginURIBytes)
	}
	if strings.ContainsAny(rawURL, "\x00\r\n") {
		return "", URIRequest{}, errors.New("plugin uri must not contain NUL or newline characters")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", URIRequest{}, fmt.Errorf("invalid plugin uri: %w", err)
	}
	if u.User != nil {
		return "", URIRequest{}, errors.New("plugin uri must not contain userinfo")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "block" && scheme != "blockmd" {
		return "", URIRequest{}, fmt.Errorf("unsupported uri scheme %q", u.Scheme)
	}
	if strings.ToLower(u.Host) != "plugin" {
		return "", URIRequest{}, fmt.Errorf("unsupported uri host %q (expected \"plugin\")", u.Host)
	}
	trimmed := strings.TrimPrefix(u.Path, "/")
	parts := strings.SplitN(trimmed, "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", URIRequest{}, errors.New("plugin uri must match blockmd://plugin/<id>/<action>")
	}
	pluginID := parts[0]
	action := parts[1]
	subPath := ""
	if len(parts) == 3 {
		subPath = parts[2]
	}
	if !pluginIDRe.MatchString(pluginID) {
		return "", URIRequest{}, fmt.Errorf("invalid plugin id %q in uri", pluginID)
	}
	if !uriActionRe.MatchString(action) {
		return "", URIRequest{}, fmt.Errorf("invalid uri action %q", action)
	}
	qValues, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", URIRequest{}, fmt.Errorf("invalid uri query: %w", err)
	}
	query := make(map[string]string, len(qValues))
	for k := range qValues {
		query[k] = qValues.Get(k)
	}
	return pluginID, URIRequest{
		Action:    action,
		RawURL:    rawURL,
		Path:      subPath,
		Query:     query,
		QueryAll:  qValues,
		Fragment:  u.Fragment,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// DispatchPluginURI validates and routes an inbound block://plugin/<id>/<action>
// or blockmd://plugin/<id>/<action> deep link to the target plugin's plugin.uri handler.
func (s *Supervisor) DispatchPluginURI(rawURL string) error {
	_, err := s.DispatchPluginURIContext(context.Background(), rawURL)
	return err
}

// DispatchPluginURIContext validates and routes an inbound plugin deep link with
// caller-supplied context cancellation and returns the plugin's URIResult.
func (s *Supervisor) DispatchPluginURIContext(ctx context.Context, rawURL string) (*URIResult, error) {
	if s == nil {
		return nil, errors.New("plugin supervisor is unavailable")
	}
	pluginID, req, err := parsePluginURI(rawURL)
	if err != nil {
		return nil, err
	}
	inst, ok := s.GetInstalled(pluginID)
	if !ok {
		return nil, fmt.Errorf("plugin %q is not installed", pluginID)
	}
	if !inst.Enabled {
		return nil, fmt.Errorf("plugin %q is disabled", pluginID)
	}
	if inst.Manifest.IsDeclarativeOnly() {
		return nil, fmt.Errorf("plugin %q has no runtime entry", pluginID)
	}
	if !inst.Manifest.HasPermission(PermEventsURI) {
		return nil, fmt.Errorf("plugin %q lacks permission %q", pluginID, PermEventsURI)
	}
	if inst.Manifest.Contributes == nil || !inst.Manifest.Contributes.hasURIHandler(req.Action) {
		return nil, fmt.Errorf("plugin %q does not declare uri_handler %q", pluginID, req.Action)
	}
	if s.hidden(pluginID, "uri_handlers", req.Action) {
		return nil, fmt.Errorf("uri_handler %q for plugin %q is disabled", req.Action, pluginID)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	unlock, err := s.lockPluginRPCContext(callCtx, pluginID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	nbRoot := s.NotebookRoot()
	notebookEpoch := s.notebookEpoch.Load()
	rt, err := s.ensureRuntime(callCtx, pluginID, nbRoot)
	if err != nil {
		return nil, err
	}
	if !rt.manifest.HasPermission(PermEventsURI) {
		return nil, fmt.Errorf("plugin %q lacks permission %q", pluginID, PermEventsURI)
	}
	if rt.manifest.Contributes == nil || !rt.manifest.Contributes.hasURIHandler(req.Action) {
		return nil, fmt.Errorf("plugin %q does not declare uri_handler %q", pluginID, req.Action)
	}

	res, err := rt.CallURI(callCtx, req)
	if err != nil {
		return nil, err
	}
	if res != nil && !rt.closed.Load() {
		msg := res.Message
		if msg == "" {
			msg = res.Status
		}
		if msg != "" {
			var ic *DuoIconSpec
			if res.ShowPluginIcon == nil || *res.ShowPluginIcon {
				cp := rt.manifest.Icon
				ic = &cp
			}
			var act *ToastAction
			var binding *ToastActionBinding
			if res.Action != nil {
				if cleanAct, actErr := normalizeToastAction(res.Action); actErr == nil {
					act = cleanAct
					binding = s.captureToastActionBinding(pluginID, rt.manifest.Version, nbRoot, notebookEpoch)
				}
			}
			s.toastReq(ToastRequest{
				PluginID:      pluginID,
				Message:       truncateRunes(msg, 160),
				Body:          truncateRunes(res.Body, 1000),
				Tone:          normalizeTone(res.Tone),
				Icon:          ic,
				Action:        act,
				ActionBinding: binding,
			})
		}
		if res.OpenPath != "" {
			openedNote := false
			if rt.manifest.HasPermission(PermNotesRead) || rt.manifest.HasPermission(PermNotesWrite) {
				if _, _, openErr := s.openValidatedNoteInEditor(nbRoot, res.OpenPath); openErr == nil {
					openedNote = true
				}
			}
			if !openedNote {
				openLocalPathInOS(rt.cfg.DownloadsDir, res.OpenPath, false)
			}
		}
		if res.RevealPath != "" {
			openLocalPathInOS(rt.cfg.DownloadsDir, res.RevealPath, true)
		}
		s.notifyRedraw()
	}
	return res, nil
}
