package modals

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"block/internal/files"
	"block/internal/fuzzy"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/systemintegration"
	"block/internal/theme"
	internalui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	defaultSearchShortcut  = "cmd-shift-k"
	defaultQuickShortcut   = "alt-n"
	pluginShortcutDisabled = "-"
	globalShortcutDisabled = "none"
)

// PluginCommandShortcutAction returns the CustomShortcuts key for a plugin command.
func PluginCommandShortcutAction(pluginID, commandID string) string {
	return TabPluginPrefix + pluginID + "/" + commandID
}

// IsPluginCommandShortcutAction reports whether action refers to a plugin command shortcut.
func IsPluginCommandShortcutAction(action string) bool {
	return strings.HasPrefix(action, TabPluginPrefix)
}

// EffectivePluginCommandShortcut returns the active shortcut chord for a plugin
// command, applying user overrides from AppState.CustomShortcuts.
func EffectivePluginCommandShortcut(st model.AppState, pluginID, commandID, defaultShortcut string) string {
	if st.CustomShortcuts != nil {
		if raw, ok := st.CustomShortcuts[PluginCommandShortcutAction(pluginID, commandID)]; ok {
			v := strings.TrimSpace(raw)
			if v == pluginShortcutDisabled {
				return ""
			}
			if v != "" {
				return v
			}
		}
	}
	return strings.TrimSpace(defaultShortcut)
}

type shortcutActionSpec struct {
	action   string
	buttonID string
	def      string
	zh       string
	en       string
}

var shortcutActionSpecs = []shortcutActionSpec{
	{action: "global_summon", buttonID: "settings-rec-search", def: defaultSearchShortcut, zh: "全局唤出", en: "Global Summon"},
	{action: "quick_note", buttonID: "settings-rec-quick", def: defaultQuickShortcut, zh: "速记小窗", en: "Quick Note"},
	{action: "quick_open", buttonID: "settings-rec-quick-open", def: "cmd-p", zh: "快速打开", en: "Quick Open"},
	{action: "search", buttonID: "settings-rec-inapp-search", def: "cmd-k", zh: "搜索笔记", en: "Search Notes"},
	{action: "find", buttonID: "settings-keycap-find", def: "cmd-f", zh: "页内查找", en: "Find in Page"},
	{action: "new_note", buttonID: "settings-rec-new-note", def: "cmd-n", zh: "新建笔记", en: "New Note"},
	{action: "toggle_sidebar", buttonID: "settings-rec-sidebar", def: "alt-b", zh: "显示或隐藏侧栏", en: "Toggle Sidebar"},
	{action: "toggle_ai", buttonID: "settings-rec-ai", def: "cmd-j", zh: "AI Agent 面板", en: "AI Agent Panel"},
	{action: "export_image", buttonID: "settings-rec-export", def: "cmd-shift-e", zh: "导出与生成图片", en: "Export & Image"},
}

// AllShortcutDefaults returns a fresh map of every customizable shortcut action ID to its default chord.
func AllShortcutDefaults() map[string]string {
	out := make(map[string]string, len(shortcutActionSpecs))
	for _, spec := range shortcutActionSpecs {
		out[spec.action] = spec.def
	}
	return out
}

// EffectiveShortcut returns the active shortcut chord for `action`, falling back to its default.
func EffectiveShortcut(st model.AppState, action string) string {
	switch action {
	case "global_summon":
		if v := strings.TrimSpace(st.ShortcutSearch); v != "" {
			if strings.EqualFold(v, globalShortcutDisabled) {
				return ""
			}
			return v
		}
		if st.CustomShortcuts != nil {
			if v := strings.TrimSpace(st.CustomShortcuts[action]); v != "" {
				if strings.EqualFold(v, globalShortcutDisabled) {
					return ""
				}
				return v
			}
		}
		return defaultSearchShortcut
	case "quick_note":
		if v := strings.TrimSpace(st.ShortcutQuick); v != "" {
			if strings.EqualFold(v, globalShortcutDisabled) {
				return ""
			}
			return v
		}
		if st.CustomShortcuts != nil {
			if v := strings.TrimSpace(st.CustomShortcuts[action]); v != "" {
				if strings.EqualFold(v, globalShortcutDisabled) {
					return ""
				}
				return v
			}
		}
		return defaultQuickShortcut
	case "performance":
		return "cmd-shift-m"
	default:
		if st.CustomShortcuts != nil {
			if v := strings.TrimSpace(st.CustomShortcuts[action]); v != "" {
				return v
			}
		}
		for _, spec := range shortcutActionSpecs {
			if spec.action == action {
				return spec.def
			}
		}
		return ""
	}
}

// Manager owns the full-window Settings page and every modal overlay in Block.
type Manager struct {
	dataDir string
	host    model.WorkspaceHost

	// Injectable callbacks for host state, AI settings, search, history, diff, and export.
	GetState              func() model.AppState
	OnStateChanged        func(func(*model.AppState))
	RenderAISettings      func(c *ui.Context)
	CollabTab             string
	RenderCollabSettings  func(c *ui.Context)
	OnCollabSettings      func(open bool)
	AIEnabled             func() bool
	PluginHost            PluginSettingsHost
	SidebarWidth          *float32
	OnSidebarWidthChanged func(float32)
	OnForgetNotebook      func(string)
	SearchFn              func(query string, allNotebooks bool) ([]model.SearchHit, error)
	// SearchShortcutFn 执行搜索框开着时按下的 App 快捷键（搜索框已先收起）。
	SearchShortcutFn func(action string)
	// OnStepAppZoom steps the global app UI zoom (+1 / -1) or resets it (0) without closing search.
	OnStepAppZoom func(delta int)
	ListHistoryFn func(notePath string) ([]model.HistorySnapshot, error)
	// DiagnosticSummaryFn describes the app's state for the top of the log a
	// feedback report carries. Called on the UI thread.
	DiagnosticSummaryFn func() []string
	ReadHistoryFn       func(notePath, snapID string) (string, error)
	DiffLinesFn         func(oldText, newText string) []model.DiffLine
	ExportFn            func(format model.ExportFormat, outPath string) error
	// FeedbackSubmitFn, when set, replaces the real upload with one synchronous
	// call (tests and smoke runs); attachments and the log are not sent.
	FeedbackSubmitFn func(category, message, contact string) error
	// FeedbackNoticeFn shows a toast for a report that finished in the background.
	FeedbackNoticeFn func(message, tone string)

	fallbackState model.AppState

	// Settings page state.
	settingsOpen           bool
	settingsTab            string
	storeVisible           atomic.Bool
	shortcutScope          int
	recordingShortcut      string
	justRecordedPasses     int
	shortcutConflictNotice string
	fontPickerOpen         string
	fontTriggerRects       map[string]ui.Rect
	fontQuery              string
	fontCursor             int
	fontScrollToCursor     bool
	fontFamilies           []ui.FontFamily
	fontFamiliesEpoch      uint64
	fontCache              fontPickerCache
	fontScroll             ui.ScrollState
	assetsDraft            string
	folderRuleDraft        string
	folderRuleAdding       bool
	searchIgnorePicker     internalui.DropdownSelectState
	appearancePage         string
	accentPicker           internalui.DropdownSelectState
	themePickError         bool
	onboardStart           time.Time
	onboardDone            bool
	onboardErr             bool
	searchIgnoreDir        string
	searchIgnoreDirs       []searchIgnoreEntry
	searchIgnoreLoaded     string
	regexRuleDraft         string
	folderRuleError        string
	regexRuleError         string
	advancedRulesOpen      bool
	settingsScroll             ui.ScrollState
	settingsSidebarScroll      ui.ScrollState
	settingsInstalledCollapsed bool
	storeScroll                ui.ScrollState
	activeSettingsScroll       *ui.ScrollState // the page scroll drawn this frame, for the titlebar to forward wheels
	storeDetailScroll      ui.ScrollState
	wasStoreDetail         bool
	settingsFocusHandle    ui.Handle
	fontSearchHandle       ui.Handle
	defaultMdAppMu         sync.Mutex
	defaultMdAppChecked    bool
	defaultMdAppIsDefault  bool
	defaultMdAppBusy       bool

	// Performance modal state.
	perfOffset     ui.Point
	perfMu         sync.Mutex
	perfOpen       bool
	perfCancel     chan struct{}
	perfCategories []PerfCategory
	perfCPU        float64
	perfRSS        uint64
	perfSamples    int
	perfLastScan   string
	perfScanErr    string
	perfTreemap    internalui.TreemapState
	perfState      perfExtraState

	// Quick Open and full search keep separate queries and selection.
	quickOpen quickOpenState

	// Search modal state.
	searchPalette        searchPaletteState
	onOpenSearchHit      func(hit model.SearchHit)
	RecentNotesFn        func() []string // 最近打开的笔记，新的在前；全局搜索没输入时列出来
	searchOpen           bool
	searchQuery          string
	searchLastQuery      string
	searchAllNB          bool
	searchHits           []model.SearchHit
	searchSelected       int
	searchErr            string
	searchInputHandle    ui.Handle
	searchDialogW        float32
	searchDialogH        float32
	searchDialogResizing bool
	searchDialogDirty    bool

	// About modal state.
	aboutOpen     bool
	aboutCopiedAt time.Time

	// Feedback modal state.
	feedbackOpen     bool
	feedbackCategory string
	feedbackMessage  string
	feedbackContact  string
	feedbackErr      string
	fb               feedbackUI

	// History modal state.
	historyMu             sync.Mutex
	historyOpen           bool
	historyNotePath       string
	historyCurrentContent string
	historySnapshots      []model.HistorySnapshot
	historySelectedID     string
	historySnapContent    string
	historyCleanLines     []string
	historyCleanHeights   []float32
	historyCleanPrefix    []float32
	historyDiffLines      []model.DiffLine
	historyRowHeights     []float32
	historyRowPrefix      []float32
	historyMode           string // "diff" | "clean"
	historyConfirmRestore bool
	historyErr            string
	historyLoading        bool
	historyLoadGen        uint64
	historyCache          map[string]*historyModalCacheEntry
	historyCacheOrder     []string
	historyInFlight       map[string]struct{}
	historyScroll         ui.ScrollState

	// Export modal state.
	exportOpen        bool
	exportNotePath    string
	exportFormat      model.ExportFormat
	exportTheme       string
	exportIncludeMeta bool
	exportOutPath     string
	exportBusy        bool
	exportStatus      string
	exportErr         string

	// Updater modal state.
	Updater              *updater.Service
	updaterOpen          bool
	updaterScroll        ui.ScrollState
	updaterSourceMenu    internalui.DropdownSelectState
	updaterPreview       *updater.Snapshot
	updaterProgressCheck time.Time
}

// NewManager creates a modal and settings manager bound to `dataDir` and `host`.
func NewManager(dataDir string, host model.WorkspaceHost) *Manager {
	m := &Manager{
		dataDir:          dataDir,
		host:             host,
		fallbackState:    model.DefaultAppState(theme.Language()),
		settingsTab:      "appearance",
		feedbackCategory: "bug",
		fb:               feedbackUI{includeLog: true},
		historyMode:      "diff",
		exportFormat:     model.ExportMarkdown,
		exportTheme:      "current",
	}
	m.initDefaultPerfCategories()
	return m
}

func (m *Manager) currentState() model.AppState {
	if m.GetState != nil {
		return m.GetState()
	}
	return m.fallbackState
}

func (m *Manager) mutateState(fn func(*model.AppState)) {
	if fn == nil {
		return
	}
	if m.OnStateChanged != nil {
		m.OnStateChanged(fn)
	} else {
		fn(&m.fallbackState)
	}
	if m.host != nil {
		m.host.RequestRedraw()
	}
}

func (m *Manager) requestRedraw() {
	if m.host != nil {
		m.host.RequestRedraw()
	}
}

// IsSettingsOpen reports whether the full-window Settings page is currently open.
func (m *Manager) IsSettingsOpen() bool {
	return m.settingsOpen
}

// IsStoreVisible reports whether the App Store settings tab is currently open.
// Safe to call from any goroutine.
func (m *Manager) IsStoreVisible() bool {
	return m != nil && m.storeVisible.Load()
}

func (m *Manager) syncStoreVisible() {
	m.storeVisible.Store(m.settingsOpen && IsStoreTab(m.ActiveSettingsTab()))
}

// ActiveSettingsTab returns the currently active Settings tab ID.
func (m *Manager) ActiveSettingsTab() string {
	if m.settingsTab == "" {
		return "appearance"
	}
	if m.settingsTab == TabStoreInstalled {
		return TabAppStore
	}
	return m.settingsTab
}

// ActiveSettingsTabTitle returns the localized display title for the active Settings tab.
func (m *Manager) ActiveSettingsTabTitle() string {
	return m.resolveSettingsTabTitle(m.ActiveSettingsTab())
}

// IsRecordingShortcut reports whether the shortcut recorder is actively capturing keys
// (including the remainder of the frame in which a key was just captured).
func (m *Manager) IsRecordingShortcut() bool {
	return m.settingsOpen && (m.recordingShortcut != "" || m.justRecordedPasses > 0)
}

// OpenSettings opens the full-window Settings page at a built-in or plugin tab.
func (m *Manager) OpenSettings(tab string) {
	previous := ""
	if m.settingsOpen {
		previous = m.ActiveSettingsTab()
	}
	switch {
	case tab == "ai" || tab == "appearance" || tab == "folders" || tab == "shortcuts" || tab == "about":
		m.settingsTab = tab
	case tab == TabStoreInstalled:
		m.settingsTab = TabAppStore
	case IsPluginSystemTab(tab):
		m.settingsTab = tab
	default:
		m.settingsTab = "appearance"
	}
	st := m.currentState()
	if strings.TrimSpace(st.AssetsFolder) != "" {
		m.assetsDraft = st.AssetsFolder
	} else {
		m.assetsDraft = "assets"
	}
	m.recordingShortcut = ""
	m.justRecordedPasses = 0
	m.shortcutConflictNotice = ""
	m.fontPickerOpen = ""
	m.folderRuleError = ""
	m.folderRuleAdding = false
	m.searchIgnorePicker = internalui.DropdownSelectState{Borderless: true}
	m.setAppearancePage("")
	m.themePickError = false
	m.regexRuleError = ""
	m.settingsOpen = true
	m.refreshDefaultMarkdownAppAsync()
	m.syncStoreVisible()
	m.notifySettingsTabChanged(previous, m.ActiveSettingsTab())
	m.requestRedraw()
}

// RefreshDefaultMarkdownApp re-queries the OS for whether Block is currently
// the default Markdown application and updates the Settings UI asynchronously.
func (m *Manager) RefreshDefaultMarkdownApp() {
	m.refreshDefaultMarkdownAppAsync()
}

func (m *Manager) refreshDefaultMarkdownAppAsync() {
	go func() {
		isDefault, err := systemintegration.IsDefaultMarkdownApp()
		if err != nil {
			files.LogWarnf("check default markdown app failed: %v", err)
			isDefault = false
		}
		m.defaultMdAppMu.Lock()
		m.defaultMdAppChecked = true
		m.defaultMdAppIsDefault = isDefault
		m.defaultMdAppMu.Unlock()
		m.requestRedraw()
	}()
}

func (m *Manager) setDefaultMarkdownAppAsync() {
	m.defaultMdAppMu.Lock()
	if m.defaultMdAppBusy || !m.defaultMdAppChecked || m.defaultMdAppIsDefault {
		m.defaultMdAppMu.Unlock()
		return
	}
	m.defaultMdAppBusy = true
	m.defaultMdAppMu.Unlock()
	m.requestRedraw()

	go func() {
		if alreadyDefault, checkErr := systemintegration.IsDefaultMarkdownApp(); checkErr == nil && alreadyDefault {
			m.defaultMdAppMu.Lock()
			m.defaultMdAppBusy = false
			m.defaultMdAppChecked = true
			m.defaultMdAppIsDefault = true
			m.defaultMdAppMu.Unlock()
			m.requestRedraw()
			return
		}

		outcome, err := systemintegration.ApplyDefaultMarkdownApp()
		isDefault, checkErr := systemintegration.IsDefaultMarkdownApp()
		if checkErr != nil {
			files.LogWarnf("check default markdown app failed: %v", checkErr)
			if err == nil && outcome == systemintegration.DefaultMarkdownAppApplied && runtime.GOOS != "windows" {
				isDefault = true
			}
		}

		m.defaultMdAppMu.Lock()
		m.defaultMdAppBusy = false
		m.defaultMdAppChecked = true
		m.defaultMdAppIsDefault = isDefault
		m.defaultMdAppMu.Unlock()

		if err != nil {
			files.LogWarnf("set default markdown app failed: %v", err)
			if m.FeedbackNoticeFn != nil {
				m.FeedbackNoticeFn(fmt.Sprintf("%s: %v", theme.Tr("设为默认失败", "Failed to set as default"), err), "error")
			}
		} else if m.FeedbackNoticeFn != nil {
			switch outcome {
			case systemintegration.DefaultMarkdownAppCancelled:
				// User dismissed the OS picker; keep quiet and refresh state.
			case systemintegration.DefaultMarkdownAppOpenedWin11Settings:
				m.FeedbackNoticeFn(theme.Tr("已在系统设置中打开 Block，请为 .md 文件选择 Block", "Opened Block in Default Apps — select Block for .md files"), "info")
			case systemintegration.DefaultMarkdownAppOpenedSystemSettings:
				if runtime.GOOS == "windows" {
					m.FeedbackNoticeFn(theme.Tr("已打开系统默认应用设置，请在按文件类型指定默认应用中为 .md 选择 Block", "Opened Default Apps settings — choose Block for .md files"), "info")
				} else {
					m.FeedbackNoticeFn(theme.Tr("已打开系统默认应用设置，请为 Markdown 文件选择 Block", "Opened Default Apps settings — choose Block for Markdown files"), "info")
				}
			default:
				if isDefault {
					m.FeedbackNoticeFn(theme.Tr("已设为默认 Markdown 应用", "Set as default Markdown app"), "success")
				} else if runtime.GOOS == "windows" {
					m.FeedbackNoticeFn(theme.Tr("尚未将 Block 设为 .md 默认应用，请在弹窗中选择 Block 并勾选始终使用", "Block is not yet the default for .md — select Block and keep Always use this app checked"), "info")
				}
			}
		}
		m.requestRedraw()
	}()
}

// CloseSettings closes the full-window Settings page and stops any active recording.
func (m *Manager) CloseSettings() {
	if !m.settingsOpen {
		return
	}
	previous := m.ActiveSettingsTab()
	m.settingsOpen = false
	m.syncStoreVisible()
	m.notifySettingsTabChanged(previous, "")
	m.recordingShortcut = ""
	m.justRecordedPasses = 0
	m.shortcutConflictNotice = ""
	m.fontPickerOpen = ""
	m.requestRedraw()
}

type settingsTabSpec struct {
	id   string
	icon icons.Icon
	zh   string
	en   string
}

var settingsTabs = []settingsTabSpec{
	{id: "appearance", icon: icons.SettingsAppearance, zh: "外观与字体", en: "Appearance & Fonts"},
	{id: "ai", icon: icons.SettingsAI, zh: "AI Agent", en: "AI Agent"},
	{id: "folders", icon: icons.SettingsFolder, zh: "文件夹", en: "Folders"},
	{id: "shortcuts", icon: icons.SettingsShortcuts, zh: "快捷键", en: "Shortcuts"},
	{id: "about", icon: icons.ShieldCheck, zh: "关于与隐私", en: "About & Privacy"},
}

func (m *Manager) resolveSettingsTabTitle(tab string) string {
	if IsPluginSystemTab(tab) {
		if m.PluginHost != nil {
			if t := strings.TrimSpace(m.PluginHost.TabTitle(tab)); t != "" {
				return t
			}
		}
		if IsStoreTab(tab) {
			return theme.Tr("应用商店", "App Store")
		}
		return strings.TrimPrefix(tab, TabPluginPrefix)
	}
	return settingsTabTitle(tab)
}

func settingsTabTitle(tab string) string {
	if tab == "about" {
		return theme.Tr("关于与隐私", "About & Privacy")
	}
	for _, spec := range settingsTabs {
		if spec.id == tab {
			return theme.Tr(spec.zh, spec.en)
		}
	}
	return theme.Tr("外观与字体", "Appearance & Fonts")
}

// RenderSettings draws the full-window Settings page (standalone layout with responsive sidebar yielding).
func (m *Manager) RenderSettings(c *ui.Context) {
	if !m.settingsOpen {
		return
	}
	pal := theme.Ocean()
	vpW, _ := c.Size()
	if vpW <= 0 {
		vpW = 1000
	}
	sbW := theme.SidebarDefaultWidth
	if m.SidebarWidth != nil && *m.SidebarWidth > 0 {
		sbW = min(max(*m.SidebarWidth, theme.SidebarMinWidth), theme.SidebarMaxWidth)
	}
	sbW = theme.SettingsSidebarWidth(sbW, vpW)
	st := m.currentState()
	showDockedSidebar := !st.SidebarCollapsed && sbW+theme.SettingsContentFloor <= vpW+0.5

	glassShell := theme.GlassShellEnabled()
	ground := pal.ShellChrome().Ground
	glassActive := theme.WindowGlassActive(c, st.WindowGlassOn())
	if glassShell {
		ground = pal.Glass(glassActive).ShellBG
		if glassActive {
			c.Root().Background(ui.Transparent)
		}
	} else if glassActive {
		ground = pal.GlassGround(ground)
		c.Root().Background(ui.Transparent)
	}
	standaloneRoot := ui.Row(c.Key("settings-standalone-root")).Fill().Background(ground)
	if glassShell {
		standaloneRoot.Padding(theme.GlassShellPad).Gap(theme.GlassShellPad)
	} else {
		left := theme.SolidShellInset
		if showDockedSidebar {
			left = 0
		}
		standaloneRoot.Padding(theme.SolidShellInset, theme.SolidShellInset, theme.SolidShellInset, left)
	}
	internalui.ApplyUIFontFeatures(standaloneRoot)
	standaloneRoot.Children(func() {
		if showDockedSidebar {
			m.RenderDockedSettingsSidebar(c, sbW, vpW, glassActive, nil)
		}
		if glassShell {
			bodyCard := internalui.Elevate(
				ui.Column(c.Key("settings-standalone-body")).Grow(1).MinWidth(0).FillHeight().
					Radius(theme.RadiusSlab).Clip().
					Background(pal.Glass(false).SettingsCanvasBG),
				theme.ElevationCard,
			)
			if theme.GlassUsesOpaqueSurface(c.Preferences()) {
				bodyCard.Border(1, pal.Glass(false).PaperBorder)
			}
			bodyCard.Children(func() {
				m.renderSettingsBody(c, false, nil, true)
			})
		} else {
			internalui.Elevate(ui.Column(c.Key("settings-standalone-body")).Grow(1).MinWidth(0).FillHeight().
				Radius(theme.RadiusLG).Clip().Background(pal.ShellChrome().Card), theme.ElevationCard).Children(func() {
				m.renderSettingsBody(c, false, nil, true)
			})
		}
	})
}

// RenderDockedSettingsSidebar keeps the full-height grip outside the clipped slab.
func (m *Manager) RenderDockedSettingsSidebar(c *ui.Context, sbW, winW float32, glassActive bool, header func()) {
	ui.Row(c.Key("settings-sidebar-dock")).Shrink(0).FillHeight().Children(func() {
		if theme.GlassShellEnabled() {
			slab := ui.Column(c.Key("settings-sidebar-slab")).Width(sbW).FillHeight().Shrink(0)
			internalui.GlassSlabSurface(slab, glassActive).Children(func() {
				if header != nil {
					header()
				}
				ui.Row(c.Key("docked-settings-navigation")).Grow(1).MinHeight(0).FillWidth().Children(func() {
					m.RenderSettingsSidebar(c, false, nil)
				})
			})
		} else {
			m.RenderSettingsSidebar(c, false, nil)
		}
		if m.SidebarWidth == nil {
			return
		}
		// Drag in screen pixels and save the unscaled preference.
		scale := theme.SettingsSidebarScale(winW)
		minW, maxW := theme.SettingsSidebarRange(winW)
		if internalui.SeamlessResizeHandle(c, "settings-sidebar-resize", &sbW, minW, maxW, theme.SidebarDefaultWidth*scale) {
			*m.SidebarWidth = min(max(sbW/scale, theme.SidebarMinWidth), theme.SidebarMaxWidth)
			if m.OnSidebarWidthChanged != nil {
				m.OnSidebarWidthChanged(*m.SidebarWidth)
			}
		}
	})
}

// RenderSettingsSidebar draws the left category navigation column (docked or inside the narrow floating drawer),
// matching Settings.dc.html.
func (m *Manager) RenderSettingsSidebar(c *ui.Context, isDrawer bool, onDismissDrawer func()) {
	if !m.settingsOpen {
		return
	}
	pal := theme.Ocean()
	chrome := pal.ShellChrome()
	tab := m.ActiveSettingsTab()
	sbW := theme.SidebarDefaultWidth
	if m.SidebarWidth != nil && *m.SidebarWidth > 0 {
		sbW = min(max(*m.SidebarWidth, theme.SidebarMinWidth), theme.SidebarMaxWidth)
	}
	winW, _ := c.Size()
	if winW <= 0 {
		winW = 1000
	}
	if !isDrawer {
		sbW = theme.SettingsSidebarWidth(sbW, winW)
	}

	glassShell := theme.GlassShellEnabled()
	styleNavRow := func(btn ui.Element, active, hovered, pressed bool) {
		if glassShell {
			internalui.GlassListRowSurface(btn, active || pressed, hovered)
		} else if active {
			btn.Background(pal.Selected).Border(1, ui.Transparent)
		} else if pressed || hovered {
			btn.Background(pal.Hover).Border(0.5, ui.Transparent)
		} else {
			btn.Border(0.5, ui.Transparent)
		}
		internalui.TactileCard(btn, hovered, pressed, active, false)
	}
	footerPadLeft := theme.Space12
	if glassShell {
		footerPadLeft = theme.Space8
	}

	// The docked slot and its open/close motion belong to the workspace shell.
	wrap := ui.Row(c.Key("settings-sidebar-wrap")).Shrink(0).FillHeight()
	internalui.ApplyUIFontFeatures(wrap)
	wrap.Children(func() {
		col := ui.Column(c.Key("settings-sidebar")).Width(sbW).FillHeight().Shrink(0)
		if isDrawer && !glassShell {
			col.Background(pal.Sidebar)
		}
		col.Children(func() {
			var navHeight float32
			sbScroll := internalui.Scroll(c.Key("settings-sidebar-scroll"), &m.settingsSidebarScroll).Grow(1).MinHeight(0).FillWidth()
			internalui.ScrollEdgeFade(sbScroll, &m.settingsSidebarScroll, 0)
			sbScroll.Children(func() {
				sbPadTop, sbPadLeft := theme.Space4, theme.Space12
				if glassShell {
					sbPadTop, sbPadLeft = 0, theme.Space8
				}
				nav := ui.Column(c.Key("settings-sidebar-content")).FillWidth().Padding(sbPadTop, theme.Space8, theme.Space8, sbPadLeft).Gap(theme.Space2)
				if scrollH := sbScroll.Bounds().H; scrollH > 0 {
					nav.MinHeight(scrollH)
				}
				navHeight = nav.Bounds().H
				nav.Children(func() {
					backRow := ui.ButtonBase(c.Key("settings-sidebar-back")).FillWidth().Height(theme.HeightControl).PaddingX(theme.Space8).Gap(theme.Space8).
						Margin(0, 0, theme.Space8, 0).AlignItems(ui.Center).Justify(ui.Start).Radius(theme.RadiusSM).
						Cursor(ui.CursorPointer).Label(theme.Tr("返回", "Back"))
					backHov := backRow.Hovered()
					backPress := backRow.Pressed()
					backBG := ui.Transparent
					backFG := pal.TextSecondary
					if backHov || backPress {
						backBG = pal.Hover
						backFG = pal.Text
					}
					if glassShell {
						styleNavRow(backRow, false, backHov, backPress)
					} else {
						internalui.AnimateSurfaceColors(backRow, backBG, ui.Transparent, false)
					}
					internalui.TactileCard(backRow, backHov, backPress, false, false)
					backRow.Children(func() {
						icons.DrawAnimated(c, icons.ArrowLeft, theme.IconRow, pal.DuoIconColors(backFG), backHov || backPress)
						ui.Text(c, theme.Tr("返回", "Back")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightRegular).TextColor(backFG).SingleLine()
					})
					internalui.Probe(backRow, "settings-sidebar-back")
					if backRow.Clicked() {
						m.CloseSettings()
					}

					for i, spec := range settingsTabs {
						active := tab == spec.id
						navID := "settings-tab-" + spec.id
						title := theme.Tr(spec.zh, spec.en)
						btn := ui.ButtonBase(c.Key(navID)).FillWidth().Height(theme.HeightControl).PaddingX(theme.Space8).Gap(theme.Space8).
							AlignItems(ui.Center).Justify(ui.Start).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).
							Label(title).Transition(internalui.CascadeRowTransition(i))
						hovered := btn.Hovered()
						pressed := btn.Pressed()
						styleNavRow(btn, active, hovered, pressed)
						btn.Children(func() {
							ic := pal.DuoIconColors(pal.TextSecondary)
							if active || hovered || pressed {
								ic = pal.DuoIconColors(pal.Text)
							}
							icons.DrawAnimated(c, spec.icon, theme.IconRow, ic, active || hovered || pressed)
							col := pal.TextSecondary
							weight := theme.WeightRegular
							if active {
								col = pal.Text
								weight = theme.WeightControl
							} else if hovered || pressed {
								col = pal.Text
							}
							internalui.FadeText(c, title).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(weight).TextColor(col).Grow(1).MinWidth(0)
						})
						internalui.Probe(btn, navID)
						if btn.Clicked() {
							if isDrawer && onDismissDrawer != nil {
								onDismissDrawer()
							}
							m.selectSettingsTab(spec.id)
						}
					}

					if m.PluginHost != nil {
						pluginNavs := m.PluginHost.NavEntries()
						if len(pluginNavs) > 0 {
							baseIdx := len(settingsTabs)
							var storeEntries []PluginNavEntry
							var pluginEntries []PluginNavEntry
							for _, entry := range pluginNavs {
								if strings.HasPrefix(entry.TabID, TabPluginPrefix) {
									pluginEntries = append(pluginEntries, entry)
								} else {
									storeEntries = append(storeEntries, entry)
								}
							}
							renderPluginNavButton := func(ent PluginNavEntry, idx int) {
								active := tab == ent.TabID
								navID := "settings-tab-" + ent.TabID
								btn := ui.ButtonBase(c.Key(navID)).FillWidth().Height(theme.HeightControl).PaddingX(theme.Space8).Gap(theme.Space8).
									AlignItems(ui.Center).Justify(ui.Start).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).
									Label(ent.Title).Transition(internalui.CascadeRowTransition(baseIdx + idx))
								hovered := btn.Hovered()
								pressed := btn.Pressed()
								styleNavRow(btn, active, hovered, pressed)
								isPlugin := strings.HasPrefix(ent.TabID, TabPluginPrefix)
								disabled := isPlugin && !ent.StatusDot
								btn.Children(func() {
									lit := ent.Lit || active || hovered || pressed
									ic := pal.DuoIconColors(pal.TextSecondary)
									if disabled && !active && !hovered && !pressed {
										ic = pal.DuoIconColors(pal.Placeholder)
										lit = false
									} else if lit {
										ic = pal.DuoIconColors(pal.Text)
									}
									if ent.DrawIcon != nil {
										iconOp := float32(1)
										if disabled {
											iconOp = theme.DisabledOpacity
										}
										ui.Box(c.Key("nav-icon")).Shrink(0).Opacity(iconOp).Children(func() {
											ent.DrawIcon(c, theme.IconRow, ic, lit)
										})
									}
									col := pal.TextSecondary
									weight := theme.WeightRegular
									if disabled && !active && !hovered && !pressed {
										col = pal.Placeholder
									} else if active {
										col = pal.Text
										weight = theme.WeightControl
									} else if hovered || pressed {
										col = pal.Text
									}
									ui.Row(c.Key("nav-label")).Grow(1).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
										internalui.FadeText(c, ent.Title).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(weight).TextColor(col).MinWidth(0).Shrink(1)
										if ent.Beta {
											betaCol := pal.TextSecondary
											if disabled {
												betaCol = pal.Placeholder
											}
											ui.Text(c, "Beta").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
												FontWeight(theme.WeightRegular).TextColor(betaCol).SingleLine().Shrink(0)
										}
									})
									if ent.UpdateCount > 0 {
										ui.Row(c).Height(theme.Space16).MinWidth(theme.Space16).PaddingX(theme.Space4).Justify(ui.Center).
											AlignItems(ui.Center).Radius(theme.RadiusPill).Background(pal.Accent).Shrink(0).Children(func() {
											ui.Text(c, strconv.Itoa(ent.UpdateCount)).FontSize(theme.FontMicro).LineHeight(1).
												FontWeight(theme.WeightControl).TextColor(pal.AccentText).SingleLine().Shrink(0)
										})
									} else if ent.CountText != "" {
										ui.Text(c, ent.CountText).Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
											FontWeight(theme.WeightMono).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
									} else if isPlugin && ent.Starting {
										ui.Spinner(c).FontSize(theme.IconMicro).TextColor(pal.Accent)
									} else if isPlugin && ent.HasError {
										ui.Text(c, theme.Tr("失败", "Failed")).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
											TextColor(pal.Danger).SingleLine().Shrink(0)
									} else if isPlugin && ent.Delisted {
										ui.Row(c).Height(theme.Space20).PaddingX(theme.Space8).Gap(theme.Space6).
											AlignItems(ui.Center).Radius(theme.RadiusPill).Background(pal.WarningSurface).Shrink(0).Children(func() {
											ui.Box(c).Width(theme.UpdaterBadgeDotSize).Height(theme.UpdaterBadgeDotSize).
												Radius(theme.RadiusPill).Background(pal.Warning)
											ui.Text(c, theme.Tr("已下架", "Delisted")).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
												FontWeight(theme.WeightControl).TextColor(pal.Warning).SingleLine().Shrink(0)
										})
									} else if disabled {
										status := ent.DisabledLabel
										if status == "" {
											status = theme.Tr("未启用", "Disabled")
										}
										ui.Row(c).Height(theme.Space20).PaddingX(theme.Space8).Gap(theme.Space6).
											AlignItems(ui.Center).Radius(theme.RadiusPill).Background(pal.WarningSurface).Shrink(0).Children(func() {
											ui.Box(c).Width(theme.UpdaterBadgeDotSize).Height(theme.UpdaterBadgeDotSize).
												Radius(theme.RadiusPill).Background(pal.Warning)
											ui.Text(c, status).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
												FontWeight(theme.WeightControl).TextColor(pal.Warning).SingleLine().Shrink(0)
										})
									}
								})
								internalui.Probe(btn, navID)
								if btn.Clicked() {
									if isDrawer && onDismissDrawer != nil {
										onDismissDrawer()
									}
									m.selectSettingsTab(ent.TabID)
								}
							}

							ui.Box(c.Key("settings-extensions-spacer")).FillWidth().Grow(1).MinHeight(theme.Space12)
							ui.Column(c.Key("settings-extensions-card")).FillWidth().Padding(theme.Space4, theme.Space4, theme.Space4, theme.Space4).
								Gap(theme.Space2).Radius(theme.RadiusLG).Background(pal.Shell).Border(1, pal.Hairline).Children(func() {
								for j, ent := range storeEntries {
									renderPluginNavButton(ent, j)
								}
								internalui.Divider(c.Key("settings-store-divider")).Margin(theme.Space2, theme.Space4, theme.Space2, theme.Space4)
								ui.Row(c.Key("settings-installed-header")).FillWidth().Height(theme.SettingsSectionTitleH).
									Padding(0, theme.Space2, 0, theme.Space4).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
									toggleBtn := ui.ButtonBase(c.Key("settings-installed-toggle")).Grow(1).MinWidth(0).Height(theme.SettingsSectionTitleH).
										PaddingX(theme.Space4).Gap(theme.Space4).AlignItems(ui.Center).Justify(ui.Start).
										Radius(theme.RadiusXS).Cursor(ui.CursorPointer).Label(theme.Tr("已安装", "Installed"))
									toggleHov := toggleBtn.Hovered()
									toggleFG := pal.TextSecondary
									if toggleHov {
										toggleFG = pal.Text
									}
									installedCollapsed := m.currentState().SettingsInstalledCollapsed
									m.settingsInstalledCollapsed = installedCollapsed
									toggleBtn.Children(func() {
										chevIcon := icons.ChevronDown
										if installedCollapsed {
											chevIcon = icons.ChevronRight
										}
										icons.Draw(c, chevIcon, theme.IconMicro, pal.DuoIconColors(toggleFG))
										ui.Text(c, theme.Tr("已安装", "Installed")).FontSize(theme.FontMeta).
											FixedLineHeight(theme.LineMeta).FontWeight(theme.WeightControl).TextColor(toggleFG).SingleLine().Shrink(0)
										ui.Text(c, strconv.Itoa(m.PluginHost.InstalledCount())).Font("monospace").
											FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).FontWeight(theme.WeightControl).
											TextColor(pal.TextSecondary).SingleLine().Shrink(0)
									})
									if toggleBtn.Clicked() {
										next := !installedCollapsed
										m.settingsInstalledCollapsed = next
										m.mutateState(func(s *model.AppState) {
											s.SettingsInstalledCollapsed = next
										})
									}
									addBtn := internalui.IconButton(c, icons.Plus, internalui.IconButtonOptions{
										ID:       "settings-installed-add",
										Label:    theme.Tr("安装插件", "Install plugins"),
										Tooltip:  theme.Tr("安装插件", "Install plugins"),
										Variant:  internalui.IconPlain,
										IconSize: theme.IconAction,
									})
									if addBtn.Clicked() {
										if isDrawer && onDismissDrawer != nil {
											onDismissDrawer()
										}
										m.selectSettingsTab(TabAppStore)
									}
								})
								if !m.settingsInstalledCollapsed {
									for j, ent := range pluginEntries {
										renderPluginNavButton(ent, len(storeEntries)+j)
									}
								}
							})
						}
					}
				})
			})
			if !isDrawer && navHeight > 0 {
				// Measure the full column, since the scroll viewport already excludes the artwork.
				footerH := theme.Space8
				available := col.Bounds().H - navHeight - footerH
				internalui.SidebarSceneWithSpace(c, pal.SidebarArt(), m.currentState().BrandDeco, footerH, available, internalui.IsScrollingForHover(c, sbScroll))
			}
			if isDrawer && onDismissDrawer != nil {
				st := m.currentState()
				sbSpec := EffectiveShortcut(st, "toggle_sidebar")
				ui.Column(c.Key("settings-drawer-footer")).FillWidth().Shrink(0).
					Padding(theme.Space8, theme.Space8, theme.Space8, footerPadLeft).Gap(theme.Space8).Children(func() {
					dismissBtn := ui.ButtonBase(c.Key("settings-drawer-dismiss")).FillWidth().Height(theme.HeightControl).
						PaddingX(theme.Space10).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).
						Radius(theme.RadiusMD).Cursor(ui.CursorPointer).
						Label(theme.Tr("收起浮窗导航", "Collapse Navigation"))
					dHov := dismissBtn.Hovered()
					dPress := dismissBtn.Pressed()
					dBG := chrome.Hover
					dFG := pal.TextSecondary
					if dHov || dPress {
						dBG = pal.Selected
						dFG = pal.Text
					}
					if glassShell {
						internalui.GlassControlSurface(dismissBtn, dHov, dPress, false)
					} else {
						internalui.AnimateSurfaceColors(dismissBtn, dBG, ui.Transparent, false)
					}
					internalui.TactileCard(dismissBtn, dHov, dPress, false, false)
					dismissBtn.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(theme.Space6).MinWidth(0).Shrink(1).Children(func() {
							icons.DrawAnimated(c, icons.SidebarCollapse, theme.IconAction, pal.DuoIconColors(pal.Accent), dHov || dPress)
							ui.Text(c, theme.Tr("收起浮窗导航", "Collapse Navigation")).
								FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
								FontWeight(theme.WeightControl).TextColor(dFG).SingleLine().Ellipsis("…")
						})
						if sbSpec != "" {
							internalui.ShortcutKeycap(c, sbSpec)
						}
					})
					internalui.Probe(dismissBtn, "settings-drawer-dismiss")
					if dismissBtn.Clicked() {
						onDismissDrawer()
					}
				})
			}
		})
	})
}

// RenderSettingsTitlebarLeading lets the active plugin/store tab render its own
// breadcrumb inside the window titlebar. Returns true if handled.
func (m *Manager) RenderSettingsTitlebarLeading(c *ui.Context, toggleNav func()) bool {
	if m.settingsOpen && m.ActiveSettingsTab() == "appearance" {
		m.appearanceBreadcrumb(c, toggleNav)
		return true
	}
	if !m.settingsOpen || m.PluginHost == nil {
		return false
	}
	tab := m.ActiveSettingsTab()
	if !IsPluginSystemTab(tab) {
		return false
	}
	return m.PluginHost.RenderTitlebarLeading(c, tab, m.selectSettingsTab)
}

// ForwardSettingsScroll scrolls the settings page for a vertical wheel over the
// glass titlebar, whose transparent band lies above the page and drags the window.
func (m *Manager) ForwardSettingsScroll(ev ui.InputEvent) bool {
	s := m.activeSettingsScroll
	if !m.settingsOpen || s == nil || ev.Kind != ui.InputScroll || ev.DY == 0 || s.MaxY <= 0 ||
		ev.Mods&(ui.Ctrl|ui.Cmd|ui.Shift) != 0 || max(ev.DX, -ev.DX) > max(ev.DY, -ev.DY) {
		return false
	}
	next := min(max(s.Y+ev.DY, 0), s.MaxY)
	if next != s.Y {
		s.Y = next
		if s.Scrolling() {
			s.ScrollTo(s.X, next, ui.Animation{})
		}
	}
	return true
}

// HasSettingsTitlebarTrailing reports whether the active settings tab renders
// trailing controls in the titlebar (plugin pages, store listing and detail views).
func (m *Manager) HasSettingsTitlebarTrailing() bool {
	if !m.settingsOpen || m.PluginHost == nil {
		return false
	}
	tab := m.ActiveSettingsTab()
	return IsPluginSystemTab(tab)
}

// SettingsTitlebarTrailingIsField reports whether the right-side titlebar
// capsule is itself a search field (the App Store listing).
func (m *Manager) SettingsTitlebarTrailingIsField() bool {
	return m.HasSettingsTitlebarTrailing() && m.PluginHost.StoreListing(m.ActiveSettingsTab())
}

// RenderSettingsTitlebarTrailing renders the unified right-side controls
// (status, primary action / running progress, compact switch, more menu) in the
// window titlebar for plugin and App Store detail tabs.
func (m *Manager) RenderSettingsTitlebarTrailing(c *ui.Context) {
	if !m.settingsOpen || m.PluginHost == nil {
		return
	}
	tab := m.ActiveSettingsTab()
	if !IsPluginSystemTab(tab) {
		return
	}
	m.PluginHost.RenderTitlebarTrailing(c, tab, m.selectSettingsTab)
}

// RenderSettingsTitlebarOverlays draws floating menus and error popovers owned
// by the Settings titlebar inside the top-level Overlay layer.
func (m *Manager) RenderSettingsTitlebarOverlays(c *ui.Context) {
	if !m.settingsOpen || m.PluginHost == nil {
		return
	}
	tab := m.ActiveSettingsTab()
	if !IsPluginSystemTab(tab) {
		return
	}
	m.PluginHost.RenderTitlebarOverlays(c, tab, m.selectSettingsTab)
}

// CloseSettingsTitlebarOverlays closes any open plugin titlebar menu/popover.
func (m *Manager) CloseSettingsTitlebarOverlays() bool {
	if m.PluginHost == nil {
		return false
	}
	return m.PluginHost.CloseTitlebarOverlays()
}

func settingsGroupGap() float32 {
	if theme.GlassShellEnabled() {
		return theme.Space20
	}
	return theme.SettingsCardGap
}

// RenderSettingsBody draws the scrollable Settings content page inside the workspace floating card.
func (m *Manager) RenderSettingsBody(c *ui.Context, drawerOpen bool, onDismissDrawer func()) {
	m.renderSettingsBody(c, drawerOpen, onDismissDrawer, false)
}

func (m *Manager) renderSettingsBody(c *ui.Context, drawerOpen bool, onDismissDrawer func(), showCloseBtn bool) {
	if !m.settingsOpen {
		return
	}
	pal := theme.Ocean()
	tab := m.ActiveSettingsTab()
	listing := m.PluginHost != nil && m.PluginHost.StoreListing(tab)
	inStoreDetail := IsStoreTab(tab) && !listing
	if inStoreDetail != m.wasStoreDetail {
		if inStoreDetail {
			m.storeDetailScroll.Y = 0
		}
		m.wasStoreDetail = inStoreDetail
	}

	glassShell := theme.GlassShellEnabled()
	canvasBG := pal.ShellChrome().Card
	if glassShell {
		canvasBG = pal.Glass(false).SettingsCanvasBG
	}

	root := ui.Column(c.Key("settings-page")).Grow(1).MinWidth(0).Fill().Background(canvasBG).
		TabStop(false).FocusRing(false).Bind(&m.settingsFocusHandle)
	internalui.ApplyUIFontFeatures(root)
	internalui.Probe(root, "settings-page")

	// Capture keyboard for shortcut recording.
	root.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind != ui.InputKeyDown || m.recordingShortcut == "" {
			return
		}
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			m.recordingShortcut = ""
			m.justRecordedPasses = 4
			return
		}
		if (ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete) && ev.Mods == 0 {
			if IsPluginCommandShortcutAction(m.recordingShortcut) {
				m.clearRecordedPluginShortcut(m.recordingShortcut)
				return
			}
			if m.recordingShortcut == "global_summon" || m.recordingShortcut == "quick_note" {
				m.clearRecordedGlobalShortcut(m.recordingShortcut)
				return
			}
		}
		if spec, ok := inputEventToShortcutSpec(ev); ok {
			m.applyRecordedShortcut(m.recordingShortcut, spec)
		}
	})

	padX := theme.SettingsPagePad
	if glassShell {
		if winW, _ := c.Size(); winW > 0 && winW <= theme.SettingsContentMaxWidth {
			padX = theme.SettingsPagePadNarrow
		}
	} else if b := root.Bounds(); b.W > 0 && b.W < 560 {
		padX = theme.SettingsPagePadNarrow
	} else if b.W <= 0 {
		if winW, _ := c.Size(); winW > 0 && winW < 560 {
			padX = theme.SettingsPagePadNarrow
		}
	}

	scrollID, scroll := "settings-scroll", &m.settingsScroll
	contentWidth, padBottom := theme.SettingsContentMaxWidth, theme.SettingsPagePadBottom
	var choices []theme.SkinChoice
	var keys [2]string
	if tab == "appearance" {
		contentWidth = 688
		if m.appearancePage == "" {
			choices, keys = m.appearanceChoices()
			if len(choices) >= 4 {
				contentWidth = min(1030, float32(len(choices))*208)
			}
		}
	}
	if IsStoreTab(tab) {
		scrollID, scroll = "settings-store-detail-scroll", &m.storeDetailScroll
	}
	if listing {
		scrollID, scroll = "settings-store-scroll", &m.storeScroll
		contentWidth = theme.StoreContentMaxWidth
		if padX > theme.Space16 {
			padX = theme.StorePagePadding
		}
	}
	m.activeSettingsScroll = scroll

	contentGap := settingsGroupGap()
	// 顶栏面包屑已显示「设置 / 页名」，页内不再重复画大标题；商店列表的搜索等控件也进顶栏右侧。
	hideBodyHeader := !showCloseBtn
	padTop := theme.SettingsPagePad
	if listing {
		padTop = theme.StorePagePadding
		contentGap = theme.Space24
		if glassShell {
			padTop = padX
		}
	} else if hideBodyHeader {
		padTop = theme.SettingsPagePad
	}
	if theme.GlassShellEnabled() && !showCloseBtn {
		padTop += theme.GlassTopOverlayClear
	}

	root.Children(func() {
		internalui.Scroll(c.Key(scrollID), scroll).Grow(1).MinHeight(0).MinWidth(0).Fill().
			Background(canvasBG).Padding(padTop, padX, padBottom, padX).AlignItems(ui.Center).Children(func() {
			ui.Column(c.Key("settings-content")).FillWidth().MinWidth(0).MaxWidth(contentWidth).
				Gap(contentGap).Children(func() {
				if !hideBodyHeader {
					ui.Column(c.Key("settings-header-wrap")).FillWidth().MinWidth(0).Gap(theme.Space6).Children(func() {
						header := ui.Row(c.Key("settings-header")).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space12)
						header.Children(func() {
							title := ui.Row(c).Gap(theme.Space12).AlignItems(ui.Center)
							if listing {
								title.Shrink(0)
							} else {
								title.Grow(1).MinWidth(0)
							}
							title.Children(func() {
								titleInner := ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center)
								if !listing {
									titleInner.Grow(1).MinWidth(0)
								}
								titleInner.Children(func() {
									titleSize, titleLine := theme.FontHeading, theme.LineHeading
									if listing || glassShell {
										titleSize, titleLine = theme.FontSettingsTitle, theme.LineSettingsTitle
									}
									internalui.FadeText(c, m.resolveSettingsTabTitle(tab)).FontSize(titleSize).FixedLineHeight(titleLine).FontWeight(theme.WeightTitle).TextColor(pal.Text).MinWidth(0).Shrink(1)
									if IsPluginSystemTab(tab) && m.PluginHost != nil && m.PluginHost.TabIsBeta(tab) {
										internalui.BetaBadge(c, false)
									}
								})
							})
							hasExtras := IsPluginSystemTab(tab) && m.PluginHost != nil
							if hasExtras || showCloseBtn {
								extras := ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Shrink(0)
								if listing {
									extras.Grow(1).MinWidth(0).Shrink(1).Justify(ui.End)
								}
								extras.Children(func() {
									if hasExtras {
										m.PluginHost.RenderHeaderExtras(c, tab, m.selectSettingsTab)
									}
									if showCloseBtn {
										backBtn := internalui.IconButton(c, icons.Close, internalui.IconButtonOptions{
											ID:       "settings-back",
											Label:    theme.Tr("返回", "Back"),
											Tooltip:  theme.Tr("关闭设置", "Close Settings"),
											Variant:  internalui.IconChrome,
											IconSize: theme.IconInline,
										})
										if backBtn.Clicked() {
											m.CloseSettings()
										}
									}
								})
							}
						})
					})
				}

				ui.Column(c.Key("settings-tab-stage-" + tab)).FillWidth().MinWidth(0).
					Transition(internalui.SurfaceStageTransition()).Children(func() {
					switch tab {
					case "ai":
						m.renderSettingsAITab(c)
					case "appearance":
						m.renderSettingsAppearanceTab(c, choices, keys)
					case "folders":
						m.renderSettingsFoldersTab(c)
					case "shortcuts":
						m.renderSettingsShortcutsTab(c)
					case "about":
						m.renderSettingsAboutTab(c)
					default:
						if IsPluginSystemTab(tab) && m.PluginHost != nil {
							if tab == m.CollabTab && m.RenderCollabSettings != nil {
								ui.Column(c.Key("collaboration-settings")).FillWidth().Gap(settingsGroupGap()).Children(func() {
									m.RenderCollabSettings(c)
									m.PluginHost.RenderTabBody(c, tab, m.selectSettingsTab)
								})
							} else {
								m.PluginHost.RenderTabBody(c, tab, m.selectSettingsTab)
							}
							if pluginID, ok := strings.CutPrefix(tab, TabPluginPrefix); ok && pluginID != "" {
								m.renderPluginShortcutsSection(c, pluginID)
							}
						}
					}
				})
			})
		})
		if glassShell && !theme.GlassUsesOpaqueSurface(c.Preferences()) && scroll.Y < scroll.MaxY-0.5 {
			internalui.GlassBottomScrollEdge(c, "settings-bottom-scroll-edge", canvasBG, theme.Space16).ZIndex(4)
		}
	})

	if m.fontPickerOpen != "" {
		m.renderFontPickerOverlay(c)
	}
	if m.recordingShortcut == "" && m.justRecordedPasses == 0 && (m.PluginHost == nil || !m.PluginHost.IsStoreLightboxOpen()) && c.Shortcut(0, ui.KeyEscape) {
		switch {
		case m.fontPickerOpen != "":
			m.fontPickerOpen = ""
		case m.accentPicker.Open:
			m.accentPicker.Open = false
		case m.searchIgnorePicker.Open:
			m.searchIgnorePicker.Open = false
		case m.folderRuleAdding:
			m.folderRuleAdding = false
			m.folderRuleDraft = ""
			m.folderRuleError = ""
		case m.CloseSettingsTitlebarOverlays():
		case drawerOpen && onDismissDrawer != nil:
			onDismissDrawer()
		case m.appearancePage != "":
			m.setAppearancePage("")
		default:
			m.CloseSettings()
		}
	}
	if m.justRecordedPasses > 0 {
		m.justRecordedPasses--
	}
}

func (m *Manager) selectSettingsTab(tab string) {
	if tab == TabStoreInstalled {
		tab = TabAppStore
	}
	previous := m.ActiveSettingsTab()
	m.recordingShortcut = ""
	m.justRecordedPasses = 0
	m.shortcutConflictNotice = ""
	m.fontPickerOpen = ""
	m.searchIgnorePicker.Open = false
	if previous == "appearance" || tab == "appearance" {
		m.setAppearancePage("")
	}
	m.settingsTab = tab
	m.syncStoreVisible()
	if previous == tab && IsStoreTab(tab) && m.PluginHost != nil && !m.PluginHost.StoreListing(tab) {
		m.PluginHost.SettingsTabChanged(previous, tab)
		return
	}
	m.notifySettingsTabChanged(previous, tab)
}

func (m *Manager) notifySettingsTabChanged(previous, current string) {
	if previous == current {
		return
	}
	if m.OnCollabSettings != nil && m.CollabTab != "" && (previous == m.CollabTab || current == m.CollabTab) {
		m.OnCollabSettings(current == m.CollabTab)
	}
	if IsStoreTab(current) {
		m.storeScroll.ScrollTo(0, 0, ui.Animation{})
	}
	if current != "" && current == m.CollabTab {
		m.settingsScroll.ScrollTo(0, 0, ui.Animation{})
	}
	if m.PluginHost != nil {
		m.PluginHost.SettingsTabChanged(previous, current)
	}
}

func (m *Manager) renderSettingsAITab(c *ui.Context) {
	pal := theme.Ocean()
	ui.Column(c.Key("settings-ai-body")).FillWidth().Gap(settingsGroupGap()).Children(func() {
		if m.RenderAISettings != nil {
			m.RenderAISettings(c)
		} else {
			internalui.SettingsGroup(c, theme.Tr("AI Agent", "AI Agent"), nil, func() {
				internalui.SettingsRowFrame(ui.Row(c)).Children(func() {
					ui.Text(c, theme.Tr("在工作区接入 AI 提供商与模型配置。", "Configure AI providers and model backends in the workspace.")).
						FontSize(theme.FontBody).TextColor(pal.TextSecondary)
				})
			})
		}
		if m.PluginHost != nil {
			m.PluginHost.RenderSettingsSections(c, "ai", m.selectSettingsTab)
		}
	})
}

func (m *Manager) renderSettingsAppearanceTab(c *ui.Context, choices []theme.SkinChoice, keys [2]string) {
	pal := theme.Ocean()
	st := m.currentState()

	body := ui.Column(c.Key("settings-appearance-body")).FillWidth().MinWidth(0).Gap(settingsGroupGap())
	width := body.Bounds().W
	body.Children(func() {
		switch m.appearancePage {
		case "":
			preview := selectedPreviews(choices, keys)
			curTheme := st.Theme
			if curTheme == "" {
				curTheme = theme.CurrentThemeMode()
			}
			if picked, changed := appearanceModePicker(c, curTheme, preview, width); changed {
				sysDark := c.Theme().Dark
				if mygo.App.IsReady() {
					sysDark = mygo.Theme.IsDark()
				}
				theme.SetThemeMode(picked, sysDark)
				if mygo.App.IsReady() {
					switch picked {
					case model.ThemeDark:
						mygo.Theme.SetSource(mygo.ThemeDark)
					case model.ThemeLight:
						mygo.Theme.SetSource(mygo.ThemeLight)
					default:
						mygo.Theme.SetSource(mygo.ThemeSystem)
					}
				}
				if m.PluginHost != nil {
					m.PluginHost.SyncTheme()
				}
				m.mutateState(func(s *model.AppState) {
					s.Theme = picked
				})
			}
			m.appearanceThemes(c, width, choices, keys)
			m.appearanceLinks(c, st)
			if m.PluginHost != nil {
				m.PluginHost.RenderSettingsSections(c, "appearance", m.selectSettingsTab)
			}
		case "system":
			showGlass := theme.WindowGlassSupported()
			language := func() {
				active := 0
				if theme.Language() == model.LangEn {
					active = 1
				}
				if internalui.SettingsSegmented(c, "settings-lang-seg", &active, []internalui.SegmentOption{
					{ID: "settings-lang-zh", Label: "简体中文"},
					{ID: "settings-lang-en", Label: "English"},
				}) {
					picked := []model.LanguageMode{model.LangZh, model.LangEn}[active]
					theme.SetLanguage(picked)
					m.mutateState(func(s *model.AppState) {
						s.Language = picked
					})
				}
			}
			decoration := func() {
				density := st.BrandDeco.EffectiveDensity()
				decoOn := st.BrandDeco.Mode != model.BrandDecoOff
				const (
					off = iota
					minimal
					calm
				)
				decoVal := calm
				switch {
				case !decoOn:
					decoVal = off
				case density == model.BrandDecoDensityMinimal:
					decoVal = minimal
				}
				if internalui.SegmentedControl(c, "settings-brand-deco-seg", &decoVal, []internalui.SegmentOption{
					{ID: "settings-brand-deco-off", Label: theme.Tr("关闭", "Off")},
					{ID: "settings-brand-deco-minimal", Label: theme.Tr("简约", "Minimal")},
					{ID: "settings-brand-deco-calm", Label: theme.Tr("舒缓", "Calm")},
				}) {
					m.mutateState(func(s *model.AppState) {
						s.BrandDeco.Density = density
						s.BrandDeco.Motion = model.BrandDecoMotionRich
						if decoVal == off {
							s.BrandDeco.Mode = model.BrandDecoOff
							return
						}
						if s.BrandDeco.Mode == model.BrandDecoOff {
							s.BrandDeco.Mode = model.BrandDecoByTime
						}
						switch decoVal {
						case minimal:
							s.BrandDeco.Density = model.BrandDecoDensityMinimal
						default:
							s.BrandDeco.Density = model.BrandDecoDensityCalm
						}
					})
				}
			}
			glassOn := st.WindowGlassOn()
			glassLabel := theme.Tr("窗口透明", "Translucency")
			needsRestart := showGlass && theme.WindowGlassNeedsRestart(glassOn)
			glass := func() {
				if needsRestart {
					ui.Text(c, theme.Tr("重启后生效", "Applies after restart")).
						FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
				}
				if internalui.Switch(c, "settings-window-glass", glassLabel, &glassOn) {
					on := glassOn
					m.mutateState(func(s *model.AppState) {
						s.WindowGlass = &on
					})
				}
			}
			internalui.SettingsGroup(c, theme.Tr("界面", "Interface"), nil, func() {
				internalui.SettingsRow(c, theme.Tr("界面语言", "Language"), language)
				if showGlass {
					internalui.SettingsRow(c, glassLabel, glass)
				}
				internalui.SettingsRow(c, theme.Tr("侧栏动画", "Sidebar motion"), decoration)
			})

			internalui.SettingsGroup(c, theme.Tr("系统联动", "System Integration"), nil, func() {
				internalui.SettingsRow(c, theme.Tr("默认 Markdown 应用", "Default Markdown App"), func() {
					m.defaultMdAppMu.Lock()
					checked := m.defaultMdAppChecked
					isDefault := m.defaultMdAppIsDefault
					busy := m.defaultMdAppBusy
					m.defaultMdAppMu.Unlock()

					if !checked {
						ui.Text(c, theme.Tr("检查中…", "Checking…")).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
						return
					}
					if busy {
						busyLabel := theme.Tr("设置中…", "Setting…")
						if runtime.GOOS == "windows" {
							busyLabel = theme.Tr("正在打开…", "Opening…")
						}
						ui.Text(c, busyLabel).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
						return
					}
					if isDefault {
						icons.Draw(c, icons.Check, theme.IconInline, pal.MonoIconColors(pal.TextSecondary))
						ui.Text(c, theme.Tr("已设为默认", "Default")).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
						return
					}
					if internalui.SettingsTextAction(c, "settings-default-md-app", theme.Tr("设为默认", "Set as Default"), nil).Clicked() {
						m.setDefaultMarkdownAppAsync()
					}
				})

				if runtime.GOOS != "darwin" {
					autoStartOn := st.LaunchAtLogin
					autoStartLabel := theme.Tr("开机自启动", "Launch at Login")
					internalui.SettingsRow(c, autoStartLabel, func() {
						if internalui.Switch(c, "settings-launch-at-login", autoStartLabel, &autoStartOn) {
							on := autoStartOn
							if err := systemintegration.SetAutoStart(on); err != nil {
								files.LogWarnf("set auto start (%v) failed: %v", on, err)
							} else {
								m.mutateState(func(s *model.AppState) {
									s.LaunchAtLogin = on
								})
							}
						}
					})
				}

				if !theme.IsMacOS() {
					closeToTrayOn := st.CloseToTray
					closeToTrayLabel := theme.Tr("关闭窗口保持后台运行", "Keep Running in Background on Close")
					internalui.SettingsRow(c, closeToTrayLabel, func() {
						if internalui.Switch(c, "settings-close-to-tray", closeToTrayLabel, &closeToTrayOn) {
							on := closeToTrayOn
							m.mutateState(func(s *model.AppState) {
								s.CloseToTray = on
							})
						}
					})
				}
			})

		case "fonts":
			edFont, cdFont, lh := theme.Typography()
			if strings.TrimSpace(st.EditorFont) != "" {
				edFont = st.EditorFont
			}
			if strings.TrimSpace(st.CodeFont) != "" {
				cdFont = st.CodeFont
			}
			if st.LineHeight != "" {
				lh = st.LineHeight
			}
			curEpoch := theme.FontEpoch()
			if len(m.fontFamilies) == 0 || m.fontFamiliesEpoch != curEpoch {
				m.fontFamilies = filterEditorFontFamilies(ui.FontFamilies(), edFont, cdFont)
				m.fontFamiliesEpoch = curEpoch
			}
			isDefaultBody := strings.TrimSpace(edFont) == ""
			edDisplay := strings.TrimSpace(edFont)
			if isDefaultBody {
				edDisplay = defaultBodyFontPrimary(m.fontFamilies)
			}
			cdDisplay := strings.TrimSpace(cdFont)
			if cdDisplay == "" {
				cdDisplay = resolvedCodeFontName(m.fontFamilies)
			}

			appearanceTypeSample(c, st, lh)
			internalui.SettingsGroup(c, theme.Tr("字体与排版", "Fonts & Typography"), nil, func() {
				internalui.SettingsRow(c, theme.Tr("正文字体", "Body Font"), func() {
					m.fontPickerTrigger(c, "settings-body-font-trigger", "body", edDisplay, false)
				})
				internalui.SettingsRow(c, theme.Tr("代码字体", "Code Font"), func() {
					m.fontPickerTrigger(c, "settings-code-font-trigger", "code", cdDisplay, false)
				})

				lhIdx := 1
				switch lh {
				case model.LineHeightTight:
					lhIdx = 0
				case model.LineHeightLoose:
					lhIdx = 2
				}
				internalui.SettingsRow(c, theme.Tr("行高", "Line Height"), func() {
					if internalui.SettingsSegmented(c, "settings-lh-seg", &lhIdx, []internalui.SegmentOption{
						{ID: "settings-lh-tight", Label: theme.Tr("紧凑", "Compact")},
						{ID: "settings-lh-normal", Label: theme.Tr("标准", "Standard")},
						{ID: "settings-lh-loose", Label: theme.Tr("宽松", "Relaxed")},
					}) {
						modes := []model.LineHeightMode{model.LineHeightTight, model.LineHeightNormal, model.LineHeightLoose}
						picked := modes[lhIdx]
						theme.SetTypography(edFont, cdFont, picked)
						m.mutateState(func(s *model.AppState) {
							s.LineHeight = picked
						})
					}
				})

				fullWidth := st.FullWidth
				fullWidthLabel := theme.Tr("全宽正文", "Full-Width Text")
				internalui.SettingsRow(c, fullWidthLabel, func() {
					if internalui.Switch(c, "settings-full-width", fullWidthLabel, &fullWidth) {
						on := fullWidth
						theme.SetFullWidth(on)
						m.mutateState(func(s *model.AppState) {
							s.FullWidth = on
						})
					}
				})

				showTitle := st.ShowNoteTitleOn()
				showTitleLabel := theme.Tr("页面顶部显示标题", "Show Note Title at Top")
				internalui.SettingsRow(c, showTitleLabel, func() {
					if internalui.Switch(c, "settings-show-note-title", showTitleLabel, &showTitle) {
						on := showTitle
						m.mutateState(func(s *model.AppState) {
							s.ShowNoteTitle = &on
						})
					}
				})
			})
		}

	})
}

func (m *Manager) renderSettingsAboutTab(c *ui.Context) {
	pal := theme.Ocean()
	uPal := pal.UpdaterColors()
	st := m.currentState()

	curVer := updater.CurrentVersion()
	relCh := updater.NormalizeReleaseChannel(st.UpdateChannel)
	instCh := updater.BuildReleaseChannel()
	waitingForStable := false
	var snap updater.Snapshot
	if m.Updater != nil {
		snap = m.Updater.Snapshot()
		curVer = snap.CurrentVersion
		if snap.ReleaseChannel != "" {
			relCh = snap.ReleaseChannel
		}
		if snap.InstalledChannel != "" {
			instCh = snap.InstalledChannel
		}
		waitingForStable = snap.WaitingForStable
	}

	ui.Column(c.Key("settings-about-body")).FillWidth().Gap(settingsGroupGap()).Children(func() {
		// Card 1: Brand, Version & Updates.
		internalui.SettingsSection(c, func() {
			internalui.SettingsRowFrame(ui.Row(c.Key("settings-about-brand-row"))).
				Padding(theme.Space12, 0, theme.Space12, 0).Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space12).Children(func() {
					ui.Box(c).Size(48, 48).Radius(theme.RadiusLG).Clip().Shrink(0).Children(func() {
						ui.Image(c.Key("settings-about-emblem"), aboutLogo()).Fill().Fit(ui.Cover)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Start).Children(func() {
						ui.Text(c, "Block").FontSize(theme.FontHeading).FixedLineHeight(theme.LineHeading).
							FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine()

						ui.Row(c).MaxWidthPercent(100).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
							copied := !m.aboutCopiedAt.IsZero() && time.Since(m.aboutCopiedAt) < 1400*time.Millisecond
							verLabel := fmt.Sprintf("v%s", curVer)
							verFG := pal.TextSecondary
							verBG := pal.CodeBG
							verBD := pal.Hairline
							if copied {
								verLabel = fmt.Sprintf("%s v%s", theme.Tr("已复制", "Copied"), curVer)
								verFG = pal.Success
								verBG = pal.SuccessSurface
								verBD = ui.Transparent
							}
							verBtn := ui.ButtonBase(c.Key("settings-about-version")).Padding(theme.MonoChipPadY, theme.MonoChipPadX).
								MinWidth(0).Shrink(1).AlignItems(ui.Center).Justify(ui.Center).
								Radius(theme.RadiusXS).Cursor(ui.CursorPointer).Label(verLabel)
							verHover := verBtn.Hovered()
							verPress := verBtn.Pressed()
							if !copied {
								if verPress {
									verBG = pal.Selected
								} else if verHover {
									verBG = pal.Hover
								}
							}
							if theme.GlassShellEnabled() && !copied {
								internalui.GlassControlSurface(verBtn, verHover, verPress, false)
							} else {
								internalui.AnimateSurfaceColors(verBtn, verBG, verBD, true)
							}
							internalui.TactileButton(verBtn, verHover, verPress, false)
							internalui.Probe(verBtn, "settings-about-version")
							verBtn.Children(func() {
								ui.Text(c, verLabel).Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
									FontWeight(theme.WeightMono).TextColor(verFG).MaxWidthPercent(100).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…").TruncateMiddle()
							})
							if verBtn.Clicked() {
								c.Services().WriteClipboard("v" + curVer)
								m.aboutCopiedAt = time.Now()
								time.AfterFunc(1450*time.Millisecond, m.requestRedraw)
							}

							badgeLabel := theme.Tr("稳定版", "Stable")
							badgeBG := uPal.BadgeAccentBG
							badgeFG := uPal.BadgeAccentFG
							if instCh == updater.ReleaseNightly {
								badgeLabel = theme.Tr("长青版", "Evergreen")
								badgeBG = uPal.BadgeGoodBG
								badgeFG = uPal.BadgeGoodFG
							}
							badge := ui.Row(c.Key("settings-about-channel-badge")).
								Height(theme.Space20).PaddingX(theme.Space8).
								AlignItems(ui.Center).Justify(ui.Center).
								Radius(theme.RadiusPill).Background(badgeBG).Shrink(0)
							internalui.Probe(badge, "settings-about-channel-badge")
							badge.Children(func() {
								ui.Text(c, badgeLabel).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
									FontWeight(theme.WeightControl).TextColor(badgeFG).SingleLine()
							})
						})
					})
				})

				ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
					if snap.HasActionableUpdate() {
						btnLabel := fmt.Sprintf(theme.Tr("更新至 v%s", "Update to v%s"), snap.LatestVersion)
						if snap.Status == updater.StatusReady {
							btnLabel = fmt.Sprintf(theme.Tr("重启更新到 v%s", "Restart to v%s"), snap.LatestVersion)
						}
						btn := ui.ButtonBase(c.Key("settings-open-updater")).Height(theme.HeightCompact).PaddingX(theme.Space10).
							Gap(theme.Space6).AlignItems(ui.Center).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(btnLabel)
						if theme.GlassShellEnabled() {
							internalui.GlassControlSurface(btn, btn.Hovered(), btn.Pressed(), false)
						} else if btn.Hovered() || btn.Pressed() {
							btn.Background(pal.Selected)
						}
						btn.Children(func() {
							ui.Box(c).Size(theme.UpdaterBadgeDotSize, theme.UpdaterBadgeDotSize).Shrink(0).
								Radius(theme.RadiusPill).Background(pal.Accent)
							ui.Text(c, btnLabel).FontSize(theme.FontSmall).FixedLineHeight(theme.LineMeta).
								FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
						})
						internalui.Probe(btn, "settings-open-updater")
						if btn.Clicked() {
							m.OpenUpdater()
						}
					} else {
						checking := snap.Status == updater.StatusChecking
						btnLabel := theme.Tr("检查更新", "Check for Updates")
						if checking {
							btnLabel = theme.Tr("正在检查…", "Checking…")
						}
						refIc := icons.Refresh
						btn := internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
							ID:       "settings-check-updates",
							Label:    btnLabel,
							Leading:  &refIc,
							Style:    internalui.ButtonSecondary,
							Disabled: checking,
							Loading:  checking,
							Height:   theme.HeightChrome,
							PaddingX: theme.Space10,
						})
						if btn.Clicked() {
							m.OpenUpdater()
							if m.Updater != nil {
								m.Updater.CheckAsync(true)
							}
						}
					}
				})
			})

			chModes := []updater.ReleaseChannel{updater.ReleaseStable, updater.ReleaseNightly}
			chIdx := max(slices.Index(chModes, relCh), 0)
			internalui.SettingsRow(c, theme.Tr("更新通道", "Update Channel"), func() {
				if internalui.SettingsSegmented(c, "settings-update-channel-seg", &chIdx, []internalui.SegmentOption{
					{ID: "settings-upd-ch-stable", Label: theme.Tr("稳定版", "Stable")},
					{ID: "settings-upd-ch-nightly", Label: theme.Tr("长青版", "Evergreen")},
				}) {
					picked := chModes[chIdx]
					if m.Updater != nil {
						m.Updater.SetReleaseChannel(picked)
					} else {
						m.mutateState(func(s *model.AppState) {
							s.UpdateChannel = string(picked)
						})
					}
				}
			})

			hintText := ""
			showStayNightly := false
			switch {
			case relCh == updater.ReleaseNightly:
				hintText = theme.Tr("每一个新功能你都能马上收到", "Get every new feature as soon as it lands")
			case waitingForStable:
				hintText = fmt.Sprintf(theme.Tr("已切回稳定版，等稳定版追上 v%s 后再更新", "Switched to Stable; updates resume once Stable reaches v%s"), curVer)
				showStayNightly = true
			}
			if hintText != "" {
				hintRow := ui.Row(c.Key("settings-update-channel-hint")).
					FillWidth().MinWidth(0).Margin(0, 0, theme.Space12, 0).
					Padding(theme.Space10, theme.Space12).Gap(theme.Space12).
					AlignItems(ui.Center).Justify(ui.SpaceBetween)
				if theme.GlassShellEnabled() {
					hintBG := pal.Warning.Alpha(0.08)
					if relCh == updater.ReleaseNightly {
						hintBG = pal.Success.Alpha(0.08)
					}
					hintRow.Radius(theme.RadiusListG).Background(hintBG)
				} else {
					hintRow.Radius(theme.RadiusLG).Background(pal.Shell)
				}
				internalui.Probe(hintRow, "settings-update-channel-hint")
				hintRow.Children(func() {
					ui.Text(c, hintText).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
						TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
					if showStayNightly {
						stayBtn := internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
							ID:          "settings-stay-nightly",
							Label:       theme.Tr("留在长青版", "Stay on Evergreen"),
							Style:       internalui.ButtonSecondary,
							Height:      theme.HeightChrome,
							PaddingX:    theme.Space10,
							CompactText: true,
						})
						if stayBtn.Clicked() {
							if m.Updater != nil {
								m.Updater.SetReleaseChannel(updater.ReleaseNightly)
							} else {
								m.mutateState(func(s *model.AppState) {
									s.UpdateChannel = string(updater.ReleaseNightly)
								})
							}
						}
					}
				})
			}

			autoDownloadOn := !st.UpdateAutoDownloadOff
			if m.Updater != nil {
				autoDownloadOn = snap.AutoDownload
			}
			autoDownloadLabel := theme.Tr("自动下载更新", "Auto-download updates")
			internalui.SettingsRow(c.Key("settings-about-auto-download"), autoDownloadLabel, func() {
				if internalui.TogglePill(c, "settings-update-auto-download-pill", autoDownloadLabel, &autoDownloadOn, false) {
					enabled := autoDownloadOn
					if m.Updater != nil {
						m.Updater.SetAutoDownload(enabled)
					} else {
						m.mutateState(func(s *model.AppState) {
							s.UpdateAutoDownloadOff = !enabled
						})
					}
				}
			})

			srcMode := updater.NormalizeSourceMode(st.UpdateSource)
			if m.Updater != nil {
				srcMode = snap.SourceMode
			}
			srcModes := []updater.SourceMode{updater.SourceAuto, updater.SourceMirror, updater.SourceGitHub}
			srcIdx := max(slices.Index(srcModes, srcMode), 0)
			internalui.SettingsRow(c.Key("settings-about-update-source"), theme.Tr("更新源", "Update Source"), func() {
				if internalui.SettingsSegmented(c, "settings-update-source-seg", &srcIdx, []internalui.SegmentOption{
					{ID: "settings-upd-src-auto", Label: theme.Tr("自动", "Auto")},
					{ID: "settings-upd-src-mirror", Label: theme.Tr("国内加速", "Mirror")},
					{ID: "settings-upd-src-github", Label: "GitHub"},
				}) {
					picked := srcModes[srcIdx]
					if m.Updater != nil {
						m.Updater.SetSourceMode(picked)
					} else {
						m.mutateState(func(s *model.AppState) {
							s.UpdateSource = string(picked)
						})
					}
				}
			})
		})

		// Card 2: Privacy.
		internalui.SettingsGroup(c, theme.Tr("隐私", "Privacy"), nil, func() {

			telemetryOn := !st.TelemetryOff
			telemetryLabel := theme.Tr("匿名使用统计", "Anonymous Usage Stats")
			internalui.SettingsRow(c, telemetryLabel, func() {
				if internalui.TogglePill(c, "settings-about-telemetry-pill", telemetryLabel, &telemetryOn, false) {
					off := !telemetryOn
					m.mutateState(func(s *model.AppState) {
						s.TelemetryOff = off
					})
				}
			})

			internalui.SettingsRow(c, theme.Tr("隐私政策", "Privacy Policy"), func() {
				privacyIc := icons.ShieldCheck
				if internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
					ID:       "settings-about-privacy-policy",
					Label:    theme.Tr("打开隐私政策", "Open Privacy Policy"),
					Leading:  &privacyIc,
					Style:    internalui.ButtonSecondary,
					Height:   theme.HeightChrome,
					PaddingX: theme.Space10,
				}).Clicked() {
					c.OpenURL("https://block.cooool.top/privacy/")
				}
			})
		})

		// Card 3: Open Source & Community.
		internalui.SettingsSection(c, func() {
			internalui.SettingsRow(c, theme.Tr("开源项目与社区", "Open Source & Community"), func() {
				ui.Row(c).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					ghIc := icons.Github
					if internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
						ID:       "settings-about-github",
						Label:    "GitHub",
						Leading:  &ghIc,
						Style:    internalui.ButtonSecondary,
						Height:   theme.HeightChrome,
						PaddingX: theme.Space10,
					}).Clicked() {
						c.OpenURL("https://github.com/eachann1024/block")
					}
					fbIc := icons.MessageSquare
					if internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
						ID:       "settings-about-feedback",
						Label:    theme.Tr("问题反馈", "Feedback"),
						Leading:  &fbIc,
						Style:    internalui.ButtonSecondary,
						Height:   theme.HeightChrome,
						PaddingX: theme.Space10,
					}).Clicked() {
						c.OpenURL("https://github.com/eachann1024/block/issues")
					}
				})
			})
		})
	})
}

func pickInstalledFont(families []ui.FontFamily, candidates []string, fallback string) string {
	for _, cand := range candidates {
		for _, f := range families {
			if f.Name == cand {
				return cand
			}
		}
	}
	return fallback
}

func resolvedBodyFontName(families []ui.FontFamily) string {
	return pickInstalledFont(families, []string{
		"HarmonyOS Sans SC", "PingFang SC", "Microsoft YaHei", "Noto Sans CJK SC", "Noto Sans SC",
		"Hiragino Sans GB", "Helvetica Neue", "Segoe UI", "DejaVu Sans",
	}, defaultBodyFontName())
}

func resolvedCodeFontName(families []ui.FontFamily) string {
	return pickInstalledFont(families, []string{
		"JetBrains Mono", "Menlo", "Monaco", "Cascadia Mono",
		"Consolas", "DejaVu Sans Mono", "Liberation Mono",
	}, defaultCodeFontName())
}

func defaultBodyFontPrimary(_ []ui.FontFamily) string {
	return theme.Tr("默认", "Default")
}

func defaultFontSuffix() (text string, gap float32) {
	if theme.IsEn() {
		return "(Default)", 4
	}
	return "（默认）", 0
}

func defaultBodyFontLabel(families []ui.FontFamily) string {
	return defaultBodyFontPrimary(families)
}

func defaultBodyFontName() string {
	return "HarmonyOS Sans SC"
}

func defaultCodeFontName() string {
	switch runtime.GOOS {
	case "darwin", "js":
		return "Menlo"
	case "windows":
		return "Consolas"
	default:
		return "DejaVu Sans Mono"
	}
}

func (m *Manager) fontPickerTrigger(c *ui.Context, id, role, label string, isDefault bool) {
	pal := theme.Ocean()
	open := m.fontPickerOpen == role
	borderCol := ui.Transparent
	accLabel := label
	if isDefault {
		suffix, gap := defaultFontSuffix()
		if gap > 0 {
			accLabel = label + " " + suffix
		} else {
			accLabel = label + suffix
		}
	}
	btn := ui.ButtonBase(c.Key(id)).MaxWidth(248).Shrink(1).MinWidth(0).Height(theme.HeightCompact).Padding(0, theme.Space8, 0, theme.Space10).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Radius(theme.RadiusMD).
		Cursor(ui.CursorPointer).Label(accLabel)
	hovered := btn.Hovered()
	pressed := btn.Pressed()
	bg := ui.Transparent
	if pressed || open {
		bg = pal.Selected
	} else if hovered {
		bg = pal.Hover
	}
	if theme.GlassShellEnabled() {
		btn.MaxWidthPercent(100)
		internalui.GlassControlSurface(btn, hovered, pressed, open)
	} else {
		internalui.AnimateSurfaceColors(btn, bg, borderCol, true)
	}
	internalui.TactileCard(btn, hovered, pressed, open, false)
	btn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		if m.fontTriggerRects == nil {
			m.fontTriggerRects = make(map[string]ui.Rect)
		}
		if open && m.fontTriggerRects[role] != r {
			m.requestRedraw()
		}
		m.fontTriggerRects[role] = r
		internalui.RecordBounds(id, r)
	})
	btn.Children(func() {
		suffix, gap := defaultFontSuffix()
		ui.Row(c.Key("font-trigger-label")).AlignItems(ui.Center).Gap(gap).Grow(1).MinWidth(0).Children(func() {
			internalui.FadeText(c.Key("font-trigger-name"), label).FontSize(theme.FontBody).TextColor(pal.Text).Shrink(1).MinWidth(0)
			if isDefault {
				ui.Text(c.Key("font-trigger-default"), suffix).FontSize(theme.FontBody).TextColor(pal.MenuMuted).SingleLine().Shrink(0)
			}
		})
		glyph := icons.ChevronDown
		if open {
			glyph = icons.ChevronUp
		}
		ic := pal.DuoIconColors(pal.TextSecondary)
		if open || hovered || pressed {
			ic = pal.DuoIconColors(pal.Text)
		}
		icons.DrawAnimated(c.Key("font-trigger-chev"), glyph, theme.IconMicro, ic, open || hovered || pressed)
	})
	if btn.Clicked() {
		if open {
			m.fontPickerOpen = ""
		} else {
			m.openFontPicker(role)
		}
	}
}

// fontPickerMaxRows is how many rows the font picker shows before it scrolls.
const fontPickerMaxRows = 7

type fontPickerCache struct {
	catalogRole        string
	catalogSrc         []ui.FontFamily
	catalog            []fontCandidateItem
	catalogGen         uint64
	filteredValid      bool
	filteredRole       string
	filteredQuery      string
	filteredCatalogGen uint64
	filtered           []ui.FontFamily
}

func (m *Manager) openFontPicker(role string) {
	m.fontPickerOpen = role
	m.fontQuery = ""
	m.fontCursor = -1
	m.fontScrollToCursor = false
	m.fontScroll = ui.ScrollState{}
	base := m.fontFamilies
	if len(base) == 0 {
		edFont, cdFont, _ := theme.Typography()
		base = filterEditorFontFamilies(ui.FontFamilies(), edFont, cdFont)
	}
	if m.dataDir != "" {
		if entries, err := os.ReadDir(filepath.Join(m.dataDir, "fonts")); err == nil {
			seen := make(map[string]bool, len(base))
			for _, f := range base {
				if key := strings.ToLower(strings.TrimSpace(f.Name)); key != "" {
					seen[key] = true
				}
			}
			for _, ent := range entries {
				if ent.IsDir() || isManagedWebFontFile(ent.Name()) {
					continue
				}
				ext := strings.ToLower(filepath.Ext(ent.Name()))
				if ext == ".ttf" || ext == ".otf" || ext == ".ttc" {
					fam := strings.TrimSpace(strings.TrimSuffix(ent.Name(), filepath.Ext(ent.Name())))
					if fam == "" {
						continue
					}
					key := strings.ToLower(fam)
					if seen[key] {
						continue
					}
					seen[key] = true
					base = append(base, ui.FontFamily{Name: fam, Monospaced: isMonospaceFontName(fam)})
				}
			}
		}
	}
	m.fontFamilies = base
}

type fontCandidateItem struct {
	name      string
	searchKey string
	mono      bool
	words     []string
	subwords  []string
}

func filterEditorFontFamilies(families []ui.FontFamily, keep ...string) []ui.FontFamily {
	keepSet := make(map[string]bool, len(keep))
	for _, k := range keep {
		if trimmed := strings.ToLower(strings.TrimSpace(k)); trimmed != "" {
			keepSet[trimmed] = true
		}
	}
	out := make([]ui.FontFamily, 0, len(families))
	for _, f := range families {
		key := strings.ToLower(strings.TrimSpace(f.Name))
		if key != "" && !keepSet[key] && files.IsAppRegisteredExportFontFamily(f.Name) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func isManagedWebFontFile(name string) bool {
	return files.IsManagedWebFontFile(name)
}

func isMonospaceFontName(name string) bool {
	lower := strings.ToLower(name)
	if strings.Contains(lower, "mono") ||
		strings.Contains(lower, "consolas") ||
		strings.Contains(lower, "menlo") ||
		strings.Contains(lower, "monaco") ||
		strings.Contains(lower, "courier") {
		return true
	}
	_, subwords := tokenizeFontName(name)
	return slices.Contains(subwords, "code")
}

func isFontNameDelimiter(r rune) bool {
	return unicode.IsSpace(r) || r == '-' || r == '_' || r == '/' || r == '.' || r == '(' || r == ')'
}

func tokenizeFontName(name string) (words []string, subwords []string) {
	rawWords := strings.FieldsFunc(name, isFontNameDelimiter)
	for _, rw := range rawWords {
		if rw == "" {
			continue
		}
		words = append(words, strings.ToLower(rw))
		runes := []rune(rw)
		start := 0
		for i := 1; i < len(runes); i++ {
			prev, curr := runes[i-1], runes[i]
			var next rune
			hasNext := i+1 < len(runes)
			if hasNext {
				next = runes[i+1]
			}
			camel := (unicode.IsLower(prev) || unicode.IsDigit(prev)) && unicode.IsUpper(curr)
			acronym := unicode.IsUpper(prev) && unicode.IsUpper(curr) && hasNext && unicode.IsLower(next)
			digitEdge := (unicode.IsLetter(prev) != unicode.IsLetter(curr)) && (unicode.IsDigit(prev) || unicode.IsDigit(curr))
			if camel || acronym || digitEdge {
				subwords = append(subwords, strings.ToLower(string(runes[start:i])))
				start = i
			}
		}
		subwords = append(subwords, strings.ToLower(string(runes[start:])))
	}
	return words, subwords
}

func scoreFontCandidate(item fontCandidateItem, q string, qTokens []string) (tier int, pos int, ok bool) {
	if item.searchKey == q {
		return 0, 0, true
	}
	if strings.HasPrefix(item.searchKey, q) {
		return 1, 0, true
	}
	for i := 1; i < len(item.words); i++ {
		if strings.HasPrefix(item.words[i], q) {
			return 2, i, true
		}
	}
	for i := 1; i < len(item.subwords); i++ {
		if strings.HasPrefix(item.subwords[i], q) {
			return 3, i, true
		}
	}
	if len(qTokens) > 1 {
		swIdx := 0
		firstPos := -1
		allMatched := true
		for _, tok := range qTokens {
			found := false
			for swIdx < len(item.subwords) {
				if strings.HasPrefix(item.subwords[swIdx], tok) {
					if firstPos < 0 {
						firstPos = swIdx
					}
					swIdx++
					found = true
					break
				}
				swIdx++
			}
			if !found {
				allMatched = false
				break
			}
		}
		if allMatched {
			if firstPos < 0 {
				firstPos = 0
			}
			return 3, firstPos, true
		}
	}
	isASCII := true
	for _, r := range q {
		if r > 127 {
			isASCII = false
			break
		}
	}
	if !isASCII || len(q) >= 3 {
		if idx := strings.Index(item.searchKey, q); idx >= 0 {
			return 4, idx, true
		}
	}
	if sc, ok := fuzzy.Score(q, []string{item.name}, nil, false); ok {
		return 5, -sc, true
	}
	return 0, 0, false
}

func buildSortedFontCatalog(families []ui.FontFamily, role string) []fontCandidateItem {
	raw := make([]ui.FontFamily, 0, len(families)+3)
	raw = append(raw, families...)
	raw = append(raw,
		ui.FontFamily{Name: resolvedBodyFontName(families)},
		ui.FontFamily{Name: "HarmonyOS Sans SC"},
		ui.FontFamily{Name: resolvedCodeFontName(families), Monospaced: true},
	)

	seen := make(map[string]bool, len(raw))
	catalog := make([]fontCandidateItem, 0, len(raw))
	for _, f := range raw {
		trimmed := strings.TrimSpace(f.Name)
		if trimmed == "" || strings.HasPrefix(trimmed, ".") {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		words, subwords := tokenizeFontName(trimmed)
		catalog = append(catalog, fontCandidateItem{
			name:      trimmed,
			searchKey: key,
			mono:      isMonospaceFontName(trimmed),
			words:     words,
			subwords:  subwords,
		})
	}

	slices.SortFunc(catalog, func(a, b fontCandidateItem) int {
		if role == "code" && a.mono != b.mono {
			if a.mono {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.searchKey, b.searchKey)
	})
	return catalog
}

func (m *Manager) sortedFontCatalog(role string) []fontCandidateItem {
	if m.fontCache.catalogRole == role && slices.Equal(m.fontCache.catalogSrc, m.fontFamilies) {
		return m.fontCache.catalog
	}
	catalog := buildSortedFontCatalog(m.fontFamilies, role)
	m.fontCache.catalogRole = role
	m.fontCache.catalogSrc = slices.Clone(m.fontFamilies)
	m.fontCache.catalog = catalog
	m.fontCache.catalogGen++
	m.fontCache.filteredValid = false
	return catalog
}

func (m *Manager) filteredFonts() []ui.FontFamily {
	role := m.fontPickerOpen
	if role == "" {
		role = "body"
	}
	catalog := m.sortedFontCatalog(role)
	if m.fontCache.filteredValid &&
		m.fontCache.filteredRole == role &&
		m.fontCache.filteredQuery == m.fontQuery &&
		m.fontCache.filteredCatalogGen == m.fontCache.catalogGen {
		return m.fontCache.filtered
	}

	q := strings.ToLower(strings.TrimSpace(m.fontQuery))
	var out []ui.FontFamily
	if q == "" {
		out = make([]ui.FontFamily, len(catalog))
		for i, c := range catalog {
			out[i] = ui.FontFamily{Name: c.name, Monospaced: c.mono}
		}
	} else {
		qTokens := strings.Fields(q)
		type scored struct {
			tier int
			pos  int
			item fontCandidateItem
		}
		var ranked []scored
		for _, item := range catalog {
			if tier, pos, ok := scoreFontCandidate(item, q, qTokens); ok {
				ranked = append(ranked, scored{tier: tier, pos: pos, item: item})
			}
		}
		slices.SortFunc(ranked, func(a, b scored) int {
			if c := cmp.Compare(a.tier, b.tier); c != 0 {
				return c
			}
			if c := cmp.Compare(a.pos, b.pos); c != 0 {
				return c
			}
			return cmp.Compare(a.item.searchKey, b.item.searchKey)
		})
		out = make([]ui.FontFamily, len(ranked))
		for i, r := range ranked {
			out[i] = ui.FontFamily{Name: r.item.name, Monospaced: r.item.mono}
		}
	}

	m.fontCache.filteredValid = true
	m.fontCache.filteredRole = role
	m.fontCache.filteredQuery = m.fontQuery
	m.fontCache.filteredCatalogGen = m.fontCache.catalogGen
	m.fontCache.filtered = out
	return out
}

func (m *Manager) selectFont(role, name string) {
	edFont, cdFont, lh := theme.Typography()
	if role == "body" {
		edFont = name
		theme.SetTypography(edFont, cdFont, lh)
		m.mutateState(func(s *model.AppState) {
			s.EditorFont = name
		})
	} else {
		cdFont = name
		theme.SetTypography(edFont, cdFont, lh)
		m.mutateState(func(s *model.AppState) {
			s.CodeFont = name
		})
	}
	m.fontPickerOpen = ""
}

func (m *Manager) renderFontPickerOverlay(c *ui.Context) {
	pal := theme.Ocean()
	role := m.fontPickerOpen
	st := m.currentState()
	edFont, cdFont, _ := theme.Typography()
	if strings.TrimSpace(st.EditorFont) != "" {
		edFont = st.EditorFont
	}
	if strings.TrimSpace(st.CodeFont) != "" {
		cdFont = st.CodeFont
	}
	current := strings.TrimSpace(edFont)
	if role == "code" {
		current = strings.TrimSpace(cdFont)
		if current == "" {
			current = resolvedCodeFontName(m.fontFamilies)
		}
	}

	winW, winH := c.Size()
	if winW <= 0 {
		winW = 1100
	}
	if winH <= 0 {
		winH = 760
	}

	anchor := m.fontTriggerRects[role]
	if anchor.W <= 0 || anchor.H <= 0 {
		return
	}

	popW := min(float32(300), max(winW-16, 1))
	spec := internalui.PlaceBelow(anchor).
		WithAlignX(internalui.AlignX{Kind: internalui.AlignRight}).
		WithReserveHeight(304)
	maxH := internalui.MaxHeightForSpec(spec, winW, winH, 304)
	listCapH := max(maxH-54, 48)

	fonts := m.filteredFonts()
	showDefaultBodyOpt := role == "body" && strings.TrimSpace(m.fontQuery) == ""
	rowCount := len(fonts)
	if showDefaultBodyOpt {
		rowCount++
	}
	listH := float32(48)
	if rowCount > 0 {
		listH = min(internalui.MenuListHeight(min(rowCount, fontPickerMaxRows), 0), listCapH)
	}
	popH := min(listH+54, maxH)

	internalui.FloatingMenuPanel(c, internalui.FloatingMenuPanelOptions{
		ID:           "font-picker-menu",
		Spec:         spec,
		Width:        popW,
		EstHeight:    popH,
		MaxHeightCap: 304,
		NoPadding:    true,
		OnClose: func() {
			m.fontPickerOpen = ""
		},
	}, func(panel ui.Element, _ internalui.FloatingMenuLayout) {
		panel.Padding(theme.Space6).Gap(theme.Space4).Clip()
		internalui.ObserveMenuPointer(c, panel, &m.fontCursor)

		panel.Children(func() {
			// Search bar matching font_picker.rs:100-105.
			searchBar := ui.Row(c.Key("font-picker-search-bar")).FillWidth().Padding(theme.Space2, theme.Space8, theme.Space6, theme.Space8).Gap(theme.Space8).
				AlignItems(ui.Center)
			if theme.GlassShellEnabled() {
				// 玻璃菜单里搜索行直接平铺在面板上，下面用一条线和列表分开，不再套一枚胶囊。
				searchBar.Padding(0, theme.Space10)
			}
			searchBar.Children(func() {
				icons.Draw(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
				in := ui.TextInput(c.Key("font-picker-search"), &m.fontQuery).
					Placeholder(theme.Tr("搜索字体", "Search fonts")).
					PlaceholderColor(pal.Placeholder).
					Label(theme.Tr("搜索字体", "Search fonts")).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
					Height(theme.HeightCompact).Padding(0).
					Background(ui.Transparent).Border(0, ui.Transparent).
					Bind(&m.fontSearchHandle).AutoFocus().Grow(1).MinWidth(0)
				internalui.InputEditMenu(in)
				internalui.Probe(in, "font-picker-search")
				if in.Changed() {
					m.fontCursor = 0
					m.fontScroll.Y = 0
					fonts = m.filteredFonts()
					curRows := len(fonts)
					if role == "body" && strings.TrimSpace(m.fontQuery) == "" {
						curRows++
					}
					curListH := float32(48)
					if curRows > 0 {
						curListH = min(internalui.MenuListHeight(min(curRows, fontPickerMaxRows), 0), listCapH)
					}
					npl := internalui.ResolvePlacement(spec, popW, min(curListH+54, maxH), winW, winH)
					panel.Left(npl.X).Top(npl.Y)
					internalui.ApplyPlacementMotion(panel, npl)
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					hasDef := role == "body" && strings.TrimSpace(m.fontQuery) == ""
					total := len(fonts)
					if hasDef {
						total++
					}
					switch k.Key {
					case ui.KeyDown:
						if total > 0 {
							m.fontCursor = (m.fontCursor + 1 + total) % total
							m.fontScrollToCursor = true
						}
						return true
					case ui.KeyUp:
						if total > 0 {
							if m.fontCursor <= 0 {
								m.fontCursor = total - 1
							} else {
								m.fontCursor--
							}
							m.fontScrollToCursor = true
						}
						return true
					case ui.KeyEnter:
						if m.fontCursor >= 0 && m.fontCursor < total {
							if hasDef {
								if m.fontCursor == 0 {
									m.selectFont(role, "")
								} else {
									m.selectFont(role, fonts[m.fontCursor-1].Name)
								}
							} else {
								m.selectFont(role, fonts[m.fontCursor].Name)
							}
						}
						return true
					case ui.KeyEscape:
						m.fontPickerOpen = ""
						return true
					}
					return false
				})
			})

			if theme.GlassShellEnabled() {
				internalui.MenuDivider(c, pal.MenuSeparator, 0)
			}

			hasDefaultRow := role == "body" && strings.TrimSpace(m.fontQuery) == ""
			curRows := len(fonts)
			if hasDefaultRow {
				curRows++
			}
			curListH := float32(48)
			if curRows > 0 {
				curListH = min(internalui.MenuListHeight(min(curRows, fontPickerMaxRows), 0), listCapH)
			}
			rowOffset := 0
			if hasDefaultRow {
				rowOffset = 1
			}
			internalui.VirtualMenuList(c, internalui.VirtualMenuListOptions{
				ID:           "font-picker-list-" + role,
				Scroll:       &m.fontScroll,
				Count:        curRows,
				Height:       curListH,
				Cursor:       m.fontCursor,
				RevealCursor: &m.fontScrollToCursor,
				EmptyText:    theme.Tr("没有匹配的字体", "No matching fonts"),
				Row: func(rowIdx int) {
					name, label, rowID := "", defaultBodyFontLabel(m.fontFamilies), "font-row-default"
					var marks [][2]int
					if rowIdx >= rowOffset {
						name = fonts[rowIdx-rowOffset].Name
						label, rowID = name, "font-row-"+name
						if strings.TrimSpace(m.fontQuery) != "" {
							marks = fuzzy.HighlightRanges(name, m.fontQuery)
						}
					}
					internalui.MenuRow(c, internalui.MenuItemSpec{
						ID:            rowID,
						Label:         label,
						LabelMarks:    marks,
						Checked:       strings.EqualFold(name, current),
						SuppressHover: m.fontCursor >= 0,
						HoverScope:    "font-picker-menu",
						OnClick:       func() { m.selectFont(role, name) },
					}, rowIdx == m.fontCursor)
				},
			})
		})

		if panel.PressedOutside() {
			m.fontPickerOpen = ""
		}
	})
}

func (m *Manager) renderSettingsFoldersTab(c *ui.Context) {
	pal := theme.Ocean()
	st := m.currentState()
	hideNonMD := st.HideNonMarkdownFiles == nil || *st.HideNonMarkdownFiles
	showNonMD := !hideNonMD
	showHidden := st.ShowHiddenFiles
	hideAssets := st.HideAssetsFolder == nil || *st.HideAssetsFolder
	assetsName := st.AssetsFolder
	if strings.TrimSpace(assetsName) == "" {
		assetsName = "assets"
	}

	ui.Column(c.Key("settings-folders-body")).FillWidth().Gap(settingsGroupGap()).Children(func() {
		// Sidebar visibility card.
		internalui.SettingsGroup(c.Key("settings-folders-sidebar"), theme.Tr("侧栏", "Sidebar"), nil, func() {

			showRow := internalui.SettingsRowFrame(ui.Row(c.Key("folder-row-non-md"))).Justify(ui.SpaceBetween)
			showRow.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				internalui.RecordBounds("folder-hide-non-md", r)
				internalui.RecordBounds("settings-hide-non-md", r)
			})
			showRow.Children(func() {
				ui.Text(c, theme.Tr("显示非 Markdown 文件", "Show Non-Markdown Files")).
					FontSize(theme.FontBody).TextColor(pal.Text).SingleLine()
				if internalui.TogglePill(c, "settings-show-non-md-pill", theme.Tr("显示非 Markdown 文件", "Show Non-Markdown Files"), &showNonMD, false) {
					nextHide := !showNonMD
					m.mutateState(func(s *model.AppState) {
						v := nextHide
						s.HideNonMarkdownFiles = &v
					})
				}
			})

			hiddenFilesRow := internalui.SettingsRowFrame(ui.Row(c.Key("folder-row-hidden-files"))).Justify(ui.SpaceBetween)
			hiddenFilesRow.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				internalui.RecordBounds("folder-show-hidden-files", r)
				internalui.RecordBounds("settings-show-hidden-files", r)
			})
			hiddenFilesRow.Children(func() {
				ui.Text(c, theme.Tr("显示隐藏文件和文件夹", "Show Hidden Files and Folders")).
					FontSize(theme.FontBody).TextColor(pal.Text).SingleLine()
				if internalui.TogglePill(c, "settings-show-hidden-files-pill", theme.Tr("显示隐藏文件和文件夹", "Show Hidden Files and Folders"), &showHidden, false) {
					nextShow := showHidden
					m.mutateState(func(s *model.AppState) {
						s.ShowHiddenFiles = nextShow
					})
				}
			})
		})

		// Hidden folders grid.
		hiddenWrap := ui.Column(c.Key("settings-folders-hidden")).FillWidth().MinWidth(0)
		hiddenWrap.Children(func() {
			internalui.SettingsSectionTitle(c, theme.Tr("隐藏的文件夹", "Hidden Folders"), nil)
			hiddenCol := ui.Column(c.Key("settings-folders-hidden-card")).FillWidth().MinWidth(0)
			if theme.GlassShellEnabled() {
				internalui.GroupCardSurface(hiddenCol).Padding(theme.Space12)
			}
			hiddenCol.Children(func() {
				rules := st.FolderRules
				removeAssets := false
				removeRuleIdx := -1
				seenIDs := make(map[string]int, len(rules))
				internalui.FolderTileGrid(c, "settings-folders-hidden-grid", func() {
					if hideAssets {
						if internalui.FolderTile(c, internalui.FolderTileSpec{
							ID:       "settings-hide-assets",
							Name:     assetsName,
							FullName: assetsName,
						}) {
							removeAssets = true
						}
					}
					for i, r := range rules {
						if hideAssets && !r.Regex && r.Hidden && strings.EqualFold(r.Pattern, assetsName) {
							continue
						}
						baseID := "folder-rule-del-" + r.Pattern
						note := ""
						if r.Regex {
							baseID = "folder-rule-del-re-" + r.Pattern
							note = theme.Tr("正则", "Regex")
						}
						id := baseID
						if seenIDs[baseID] > 0 {
							id = fmt.Sprintf("%s-%d", baseID, i)
						}
						seenIDs[baseID]++
						if internalui.FolderTile(c, internalui.FolderTileSpec{
							ID:       id,
							Name:     r.Pattern,
							FullName: r.Pattern,
							Shown:    !r.Hidden,
							Note:     note,
						}) {
							removeRuleIdx = i
						}
					}
					m.renderFolderRuleAdd(c, assetsName)
				})
				if removeAssets {
					m.mutateState(func(s *model.AppState) {
						v := false
						s.HideAssetsFolder = &v
					})
					next := make([]model.FolderRule, 0, len(rules))
					changed := false
					for _, r := range rules {
						if !r.Regex && r.Hidden && strings.EqualFold(r.Pattern, assetsName) {
							changed = true
							continue
						}
						next = append(next, r)
					}
					if changed {
						m.saveFolderRules(next)
					}
				} else if removeRuleIdx >= 0 {
					next := make([]model.FolderRule, 0, len(rules)-1)
					next = append(next, rules[:removeRuleIdx]...)
					next = append(next, rules[removeRuleIdx+1:]...)
					m.saveFolderRules(next)
				}
				if m.folderRuleError != "" {
					ui.Row(c).FillWidth().Padding(theme.Space6, 0, 0, 0).Children(func() {
						ui.Text(c, m.folderRuleError).FontSize(theme.FontMeta).TextColor(pal.Danger)
					})
				}
			})
		})

		// Global search exclusions grid.
		ignoreWrap := ui.Column(c.Key("settings-ignore-search")).FillWidth().MinWidth(0)
		internalui.Probe(ignoreWrap, "settings-ignore-search")
		ignoreWrap.Children(func() {
			internalui.SettingsSectionTitle(c, theme.Tr("不参与搜索的文件夹", "Excluded Folders"), nil)
			ignoreCol := ui.Column(c.Key("settings-ignore-search-card")).FillWidth().MinWidth(0)
			if theme.GlassShellEnabled() {
				internalui.GroupCardSurface(ignoreCol).Padding(theme.Space12)
			}
			ignoreCol.Children(func() {
				notebooks := m.knownNotebooks(st)
				labels := searchIgnoreLabels(st.IgnoredSearchFolders, notebooks)
				removePath := ""
				internalui.FolderTileGrid(c, "settings-ignore-search-grid", func() {
					for i, folderPath := range st.IgnoredSearchFolders {
						if internalui.FolderTile(c, internalui.FolderTileSpec{
							ID:       fmt.Sprintf("folder-search-ignore-%d", i),
							Name:     labels[i],
							FullName: folderPath,
						}) {
							removePath = folderPath
						}
					}
					if len(notebooks) == 0 {
						m.searchIgnorePicker.Open = false
						return
					}
					if internalui.FolderAddTile(c, "settings-ignore-search-add", theme.Tr("添加不参与搜索的文件夹", "Exclude Folder"), &m.searchIgnorePicker.TriggerRect) {
						m.searchIgnorePicker.Open = !m.searchIgnorePicker.Open
						m.searchIgnorePicker.Cursor = -1
						m.searchIgnoreDir = ""
						m.searchIgnoreLoaded = ""
					}
				})
				if removePath != "" {
					m.toggleSearchIgnoreFolder(removePath)
				}
				if len(notebooks) > 0 {
					m.renderSearchIgnoreMenu(c, st, notebooks, hideAssets, assetsName, showHidden)
				}
			})
		})

		if m.PluginHost != nil {
			m.PluginHost.RenderSettingsSections(c, "folders", m.selectSettingsTab)
		}
	})
}

// renderFolderRuleAdd renders the add tile or expands into an inline folder input tile.
func (m *Manager) renderFolderRuleAdd(c *ui.Context, assetsName string) {
	if !m.folderRuleAdding {
		if internalui.FolderAddTile(c, "settings-folder-rule-add", theme.Tr("添加隐藏文件夹", "Add Hidden Folder"), nil) {
			m.folderRuleAdding = true
			m.folderRuleDraft = ""
			m.folderRuleError = ""
		}
		return
	}
	in := internalui.FolderInputTile(
		c,
		"settings-folder-rule-input",
		&m.folderRuleDraft,
		theme.Tr("文件夹名，如 build", "Folder, e.g. build"),
		theme.Tr("文件夹名称", "Folder Name"),
	)
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEscape {
			m.folderRuleAdding = false
			m.folderRuleDraft = ""
			m.folderRuleError = ""
			return true
		}
		return false
	})
	if in.Changed() {
		m.folderRuleError = ""
	}
	if in.Submitted() {
		name := strings.TrimSpace(m.folderRuleDraft)
		switch {
		case name == "":
			m.folderRuleAdding = false
		case strings.EqualFold(name, assetsName):
			m.mutateState(func(s *model.AppState) {
				v := true
				s.HideAssetsFolder = &v
			})
			m.folderRuleDraft = ""
			m.folderRuleAdding = false
		default:
			m.addFolderRule(false)
			if m.folderRuleError == "" {
				m.folderRuleAdding = false
			}
		}
	} else if !in.Focused() && strings.TrimSpace(m.folderRuleDraft) == "" {
		m.folderRuleAdding = false
		m.folderRuleError = ""
	}
}

type searchIgnoreEntry struct {
	Path        string
	HasChildren bool
}

// pathWithin reports whether p equals root or sits below it.
func pathWithin(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

// listSearchIgnoreDirs reads the visible subfolders of dir, noting which have subfolders of their own.
func listSearchIgnoreDirs(dir string, hideAssets bool, assetsName string, showHidden bool) []searchIgnoreEntry {
	visible := func(d os.DirEntry) bool {
		return d.IsDir() && !theme.IsFolderHidden(d.Name(), assetsName, hideAssets, showHidden)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []searchIgnoreEntry
	for _, e := range entries {
		if !visible(e) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		sub, _ := os.ReadDir(p)
		out = append(out, searchIgnoreEntry{Path: p, HasChildren: slices.ContainsFunc(sub, visible)})
	}
	slices.SortFunc(out, func(a, b searchIgnoreEntry) int {
		return cmp.Compare(strings.ToLower(filepath.Base(a.Path)), strings.ToLower(filepath.Base(b.Path)))
	})
	return out
}

// renderSearchIgnoreMenu shows a drill-in folder picker: rows with subfolders open the next level,
// leaf rows exclude directly, and the header excludes the folder currently open.
func (m *Manager) renderSearchIgnoreMenu(c *ui.Context, st model.AppState, notebooks []string, hideAssets bool, assetsName string, showHidden bool) {
	state := &m.searchIgnorePicker
	if !state.Open || state.TriggerRect.W <= 0 {
		return
	}
	pal := theme.Ocean()
	ignored := func(p string) bool {
		clean := filepath.Clean(p)
		for _, ig := range st.IgnoredSearchFolders {
			if pathWithin(clean, filepath.Clean(ig)) {
				return true
			}
		}
		return false
	}

	dir := m.searchIgnoreDir
	var entries []searchIgnoreEntry
	if dir == "" {
		for _, nb := range notebooks {
			entries = append(entries, searchIgnoreEntry{Path: nb, HasChildren: true})
		}
	} else {
		if m.searchIgnoreLoaded != dir {
			m.searchIgnoreDirs = listSearchIgnoreDirs(dir, hideAssets, assetsName, showHidden)
			m.searchIgnoreLoaded = dir
		}
		entries = m.searchIgnoreDirs
	}
	isNotebook := func(p string) bool { return slices.Contains(notebooks, p) }

	const popW = float32(360)
	rows := len(entries)
	if dir != "" {
		rows += 2
	}
	spec := internalui.PlaceBelow(state.TriggerRect).
		WithAlignX(internalui.AlignX{Kind: internalui.AlignLeft})
	estH := float32(rows)*(theme.MenuItemHeight+theme.MenuGap) + theme.MenuPadding*2

	var drill, exclude string
	goBack := false
	internalui.FloatingMenuPanel(c, internalui.FloatingMenuPanelOptions{
		ID:           "settings-ignore-search-picker-menu",
		Spec:         spec,
		Width:        popW,
		EstHeight:    estH,
		MaxHeightCap: 320,
		OnClose: func() {
			if drill == "" && exclude == "" && !goBack {
				state.Open = false
			}
		},
	}, func(panel ui.Element, layout internalui.FloatingMenuLayout) {
		panel.Children(func() {
			internalui.Scroll(c.Key("settings-ignore-search-scroll"), &state.Scroll).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
				ui.Column(c.Key("settings-ignore-search-list")).FillWidth().Gap(theme.MenuGap).Children(func() {
					if dir != "" {
						ui.Row(c.Key("settings-ignore-search-head")).FillWidth().Height(theme.MenuItemHeight).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
							backBtn := internalui.IconButton(c, icons.ChevronLeft, internalui.IconButtonOptions{
								ID:       "settings-ignore-search-back",
								Label:    theme.Tr("返回上一级", "Back"),
								Size:     theme.MenuItemHeight,
								IconSize: theme.IconInline,
								Radius:   theme.RadiusMD,
							})
							if backBtn.Clicked() {
								goBack = true
							}
							label := filepath.Base(dir)
							if !isNotebook(dir) {
								label = filepath.Base(filepath.Dir(dir)) + " / " + label
							}
							ui.Text(c, label).Font("monospace").FontSize(theme.FontMeta).TextColor(pal.MenuMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
							if ignored(dir) {
								ui.Text(c, theme.Tr("已排除", "Excluded")).FontSize(theme.FontSmall).TextColor(pal.MenuMuted).SingleLine().Shrink(0).PaddingX(theme.Space10)
								return
							}
							exBtn := internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
								ID:                 "settings-ignore-search-exclude-current",
								Label:              theme.Tr("排除", "Exclude"),
								AccessibilityLabel: theme.Tr("排除此文件夹", "Exclude This Folder"),
								Style:              internalui.ButtonLink,
								Height:             theme.MenuItemHeight,
								PaddingX:           theme.Space10,
								CompactText:        true,
							})
							if exBtn.Clicked() {
								exclude = dir
							}
						})
						internalui.MenuRow(c, internalui.MenuItemSpec{Separator: true}, false)
					}
					if len(entries) == 0 {
						ui.Row(c).FillWidth().Height(theme.MenuItemHeight).PaddingX(theme.Space10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, theme.Tr("没有子文件夹", "No subfolders")).FontSize(theme.FontBody).TextColor(pal.MenuMuted).SingleLine()
						})
					}
					for i, e := range entries {
						entry := e
						done := ignored(entry.Path)
						hint := ""
						if dir == "" {
							hint = folderLocationLabel(entry.Path)
						}
						if done {
							hint = theme.Tr("已排除", "Excluded")
						}
						internalui.MenuRow(c, internalui.MenuItemSpec{
							ID:         fmt.Sprintf("settings-ignore-search-opt-%d", i),
							Label:      filepath.Base(entry.Path),
							Hint:       hint,
							HintFlex:   dir == "" && !done,
							HasSubmenu: entry.HasChildren && !done,
							Disabled:   done,
							OnClick: func() {
								if entry.HasChildren {
									drill = entry.Path
								} else {
									exclude = entry.Path
								}
							},
						}, false)
					}
				})
			})
		})
	})
	switch {
	case exclude != "":
		m.toggleSearchIgnoreFolder(exclude)
		state.Open = false
	case drill != "":
		m.searchIgnoreDir = drill
		state.Scroll = ui.ScrollState{}
	case goBack:
		if isNotebook(dir) {
			m.searchIgnoreDir = ""
		} else {
			m.searchIgnoreDir = filepath.Dir(dir)
		}
		state.Scroll = ui.ScrollState{}
	}
}

// folderLocationLabel shows a notebook's parent folder, with iCloud Drive collapsed to a readable name.
func folderLocationLabel(absPath string) string {
	parent := theme.DisplayFolderPath(filepath.Dir(absPath))
	const icloud = "~/Library/Mobile Documents/com~apple~CloudDocs"
	if strings.HasPrefix(parent, icloud) {
		label := theme.Tr("iCloud 云盘", "iCloud Drive")
		if rest := strings.Trim(strings.TrimPrefix(parent, icloud), "/"); rest != "" {
			label += " / " + strings.ReplaceAll(rest, "/", " / ")
		}
		return label
	}
	return parent
}

func (m *Manager) activeNotebookPath(st model.AppState) string {
	if m.host != nil {
		if p := strings.TrimSpace(m.host.ActiveNotebook()); p != "" {
			return p
		}
	}
	return strings.TrimSpace(st.Folder)
}

func (m *Manager) forgetNotebook(folder string) {
	if m.OnForgetNotebook != nil {
		m.OnForgetNotebook(folder)
		return
	}
	clean := filepath.Clean(folder)
	m.mutateState(func(s *model.AppState) {
		var keep []string
		for _, nb := range s.Notebooks {
			if filepath.Clean(nb) != clean {
				keep = append(keep, nb)
			}
		}
		s.Notebooks = keep
		var keepIgnored []string
		for _, nb := range s.IgnoredSearchFolders {
			if !pathWithin(filepath.Clean(nb), clean) {
				keepIgnored = append(keepIgnored, nb)
			}
		}
		s.IgnoredSearchFolders = keepIgnored
		theme.SetIgnoredSearchFolders(keepIgnored)
		if s.Folder != "" && filepath.Clean(s.Folder) == clean {
			s.OpenTabs = nil
			s.ActiveTab = ""
			if len(keep) > 0 {
				s.Folder = keep[0]
			} else {
				s.Folder = ""
			}
		}
	})
}

func (m *Manager) knownNotebooks(st model.AppState) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	// Exact all_notebook_folders order: active notebook FIRST, then remaining notebooks in order.
	add(m.activeNotebookPath(st))
	if m.host != nil {
		for _, nb := range m.host.Notebooks() {
			add(nb)
		}
	}
	add(st.Folder)
	for _, nb := range st.Notebooks {
		add(nb)
	}
	return out
}

func (m *Manager) toggleSearchIgnoreFolder(folder string) {
	st := m.currentState()
	next := append([]string(nil), st.IgnoredSearchFolders...)
	if idx := slices.Index(next, folder); idx >= 0 {
		next = append(next[:idx], next[idx+1:]...)
	} else {
		next = append(next, folder)
	}
	theme.SetIgnoredSearchFolders(next)
	m.mutateState(func(s *model.AppState) {
		s.IgnoredSearchFolders = next
	})
}

func (m *Manager) addFolderRule(isRegex bool) {
	st := m.currentState()
	raw := m.folderRuleDraft
	if isRegex {
		raw = theme.NormalizeFolderPattern(m.regexRuleDraft)
	}
	valid, err := theme.ValidateFolderRule(raw, isRegex)
	if err != nil {
		if isRegex {
			m.regexRuleError = err.Error()
		} else {
			m.folderRuleError = err.Error()
		}
		return
	}
	for _, existing := range st.FolderRules {
		if existing.Regex == isRegex && strings.EqualFold(existing.Pattern, valid) {
			msg := theme.Tr("文件夹规则已存在", "Folder rule already exists")
			if isRegex {
				m.regexRuleError = theme.Tr("正则表达式规则已存在", "Regex rule already exists")
			} else {
				m.folderRuleError = msg
			}
			return
		}
	}
	rules := append([]model.FolderRule(nil), st.FolderRules...)
	rules = append(rules, model.FolderRule{Pattern: valid, Regex: isRegex, Hidden: true})
	if isRegex {
		m.regexRuleDraft = ""
		m.regexRuleError = ""
	} else {
		m.folderRuleDraft = ""
		m.folderRuleError = ""
	}
	m.saveFolderRules(rules)
}

func (m *Manager) saveFolderRules(rules []model.FolderRule) {
	theme.SetFolderRules(rules)
	m.mutateState(func(s *model.AppState) {
		s.FolderRules = rules
	})
}

// renderSettingsShortcutsTab renders the Shortcuts tab; every listed row is a recorder.
func (m *Manager) renderSettingsShortcutsTab(c *ui.Context) {
	st := m.currentState()
	searchSpec := EffectiveShortcut(st, "global_summon")
	quickSpec := EffectiveShortcut(st, "quick_note")
	customized := normalizeShortcutSpec(searchSpec) != normalizeShortcutSpec(defaultSearchShortcut) ||
		normalizeShortcutSpec(quickSpec) != normalizeShortcutSpec(defaultQuickShortcut) ||
		strings.TrimSpace(st.ShortcutSearch) != "" ||
		strings.TrimSpace(st.ShortcutQuick) != "" ||
		len(st.CustomShortcuts) > 0

	var pluginCmds []PluginCommandShortcut
	if m.PluginHost != nil {
		pluginCmds = m.PluginHost.CommandShortcuts("")
	}
	hasPlugins := len(pluginCmds) > 0
	if !hasPlugins {
		m.shortcutScope = 0
	}

	resetAll := func() {
		if !customized {
			return
		}
		if internalui.SettingsTextAction(c, "settings-shortcuts-reset", theme.Tr("恢复默认", "Reset"), nil).Clicked() {
			m.recordingShortcut = ""
			m.shortcutConflictNotice = ""
			m.mutateState(func(s *model.AppState) {
				s.ShortcutSearch = ""
				s.ShortcutQuick = ""
				s.CustomShortcuts = nil
			})
		}
	}

	ui.Column(c.Key("settings-shortcuts-body")).FillWidth().Gap(settingsGroupGap()).Children(func() {
		if hasPlugins {
			ui.Row(c.Key("settings-shortcuts-toolbar")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space12).Children(func() {
				internalui.SettingsSegmented(c, "settings-shortcuts-scope", &m.shortcutScope, []internalui.SegmentOption{
					{Label: theme.Tr("全部", "All")},
					{Label: theme.Tr("内置", "Built-in")},
					{Label: theme.Tr("插件", "Plugins")},
				})
				resetAll()
			})
		}

		m.renderShortcutConflictNotice(c)

		if m.shortcutScope == 0 || m.shortcutScope == 1 {
			var trailing func()
			if !hasPlugins {
				trailing = resetAll
			}
			internalui.SettingsGroup(c.Key("settings-shortcuts-global"), theme.Tr("全局", "Global"), trailing, func() {
				internalui.SettingsRow(c, theme.Tr("全局唤出", "Global Summon"), func() {
					m.shortcutRecorderTray(c, "settings-rec-search", "global_summon", searchSpec)
				})
				internalui.SettingsRow(c, theme.Tr("速记小窗", "Quick Note"), func() {
					m.shortcutRecorderTray(c, "settings-rec-quick", "quick_note", quickSpec)
				})
			})

			internalui.SettingsGroup(c.Key("settings-shortcuts-inapp"), theme.Tr("应用内", "In App"), nil, func() {
				internalui.SettingsRow(c, theme.Tr("快速打开", "Quick Open"), func() {
					m.shortcutRecorderTray(c, "settings-keycap-quick-open", "quick_open", EffectiveShortcut(st, "quick_open"))
				})
				internalui.SettingsRow(c, theme.Tr("搜索笔记", "Search Notes"), func() {
					m.shortcutRecorderTray(c, "settings-keycap-search", "search", EffectiveShortcut(st, "search"))
				})
				internalui.SettingsRow(c, theme.Tr("页内查找", "Find in Page"), func() {
					m.shortcutRecorderTray(c, "settings-keycap-find", "find", EffectiveShortcut(st, "find"))
				})
				internalui.SettingsRow(c, theme.Tr("新建笔记", "New Note"), func() {
					m.shortcutRecorderTray(c, "settings-keycap-new", "new_note", EffectiveShortcut(st, "new_note"))
				})
				internalui.SettingsRow(c, theme.Tr("显示或隐藏侧栏", "Toggle Sidebar"), func() {
					m.shortcutRecorderTray(c, "settings-keycap-sidebar", "toggle_sidebar", EffectiveShortcut(st, "toggle_sidebar"))
				})
				if m.AIEnabled == nil || m.AIEnabled() {
					internalui.SettingsRow(c, theme.Tr("AI Agent 面板", "AI Agent Panel"), func() {
						m.shortcutRecorderTray(c, "settings-keycap-ai", "toggle_ai", EffectiveShortcut(st, "toggle_ai"))
					})
				}
				internalui.SettingsRow(c, theme.Tr("导出与生成图片", "Export & Image"), func() {
					m.shortcutRecorderTray(c, "settings-keycap-export", "export_image", EffectiveShortcut(st, "export_image"))
				})
				internalui.SettingsRow(c, theme.Tr("偏好设置", "Settings"), func() {
					internalui.ShortcutKeycap(c, internalui.SettingsShortcut)
				})
			})
		}

		if (m.shortcutScope == 0 || m.shortcutScope == 2) && hasPlugins {
			pal := theme.Ocean()
			type pluginGroup struct {
				id   string
				name string
				cmds []PluginCommandShortcut
			}
			var groups []pluginGroup
			groupIdx := make(map[string]int, len(pluginCmds))
			for _, cmd := range pluginCmds {
				idx, ok := groupIdx[cmd.PluginID]
				if !ok {
					idx = len(groups)
					groupIdx[cmd.PluginID] = idx
					name := strings.TrimSpace(cmd.PluginName)
					if name == "" {
						name = cmd.PluginID
					}
					groups = append(groups, pluginGroup{id: cmd.PluginID, name: name})
				}
				groups[idx].cmds = append(groups[idx].cmds, cmd)
			}
			for _, grp := range groups {
				internalui.SettingsGroup(c.Key("settings-shortcuts-plugin-"+grp.id), grp.name, func() {
					ui.Text(c, theme.Tr("插件", "Plugin")).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
						TextColor(pal.TextSecondary).SingleLine()
				}, func() {
					for _, cmd := range grp.cmds {
						action := PluginCommandShortcutAction(cmd.PluginID, cmd.CommandID)
						eff := EffectivePluginCommandShortcut(st, cmd.PluginID, cmd.CommandID, cmd.DefaultShortcut)
						probeID := "settings-keycap-plugin-" + cmd.PluginID + "-" + cmd.CommandID
						internalui.SettingsRow(c, cmd.Title, func() {
							m.shortcutRecorderTray(c, probeID, action, eff)
						})
					}
				})
			}
		}

		if m.PluginHost != nil && (m.shortcutScope == 0 || m.shortcutScope == 2) {
			m.PluginHost.RenderSettingsSections(c, "shortcuts", m.selectSettingsTab)
		}
	})
}

func (m *Manager) renderPluginShortcutsSection(c *ui.Context, pluginID string) {
	if m.PluginHost == nil {
		return
	}
	cmds := m.PluginHost.CommandShortcuts(pluginID)
	if len(cmds) == 0 {
		return
	}
	st := m.currentState()
	customized := false
	for _, cmd := range cmds {
		eff := EffectivePluginCommandShortcut(st, cmd.PluginID, cmd.CommandID, cmd.DefaultShortcut)
		if normalizeShortcutSpec(eff) != normalizeShortcutSpec(cmd.DefaultShortcut) {
			customized = true
			break
		}
	}
	ui.Box(c.Key("plugin-shortcuts-wrap-"+pluginID)).FillWidth().Margin(settingsGroupGap(), 0, 0, 0).Children(func() {
		internalui.SettingsGroup(c, theme.Tr("快捷键", "Shortcuts"), func() {
			if customized {
				if internalui.SettingsTextAction(c, "plugin-shortcuts-reset-"+pluginID, theme.Tr("恢复默认", "Reset"), nil).Clicked() {
					m.recordingShortcut = ""
					m.shortcutConflictNotice = ""
					m.mutateState(func(s *model.AppState) {
						if s.CustomShortcuts == nil {
							return
						}
						for _, cmd := range cmds {
							delete(s.CustomShortcuts, PluginCommandShortcutAction(cmd.PluginID, cmd.CommandID))
						}
						if len(s.CustomShortcuts) == 0 {
							s.CustomShortcuts = nil
						}
					})
				}
			}
			if internalui.SettingsTextAction(c, "plugin-shortcuts-all-"+pluginID, theme.Tr("全部快捷键", "All Shortcuts"), nil).Clicked() {
				m.selectSettingsTab("shortcuts")
			}
		}, func() {
			m.renderShortcutConflictNotice(c)
			for _, cmd := range cmds {
				action := PluginCommandShortcutAction(cmd.PluginID, cmd.CommandID)
				eff := EffectivePluginCommandShortcut(st, cmd.PluginID, cmd.CommandID, cmd.DefaultShortcut)
				probeID := "plugin-keycap-" + cmd.PluginID + "-" + cmd.CommandID
				internalui.SettingsRow(c, cmd.Title, func() {
					m.shortcutRecorderTray(c, probeID, action, eff)
				})
			}
		})
	})
}

func (m *Manager) renderShortcutConflictNotice(c *ui.Context) {
	if m.shortcutConflictNotice == "" {
		return
	}
	pal := theme.Ocean()
	noticeRow := ui.Row(c.Key("settings-shortcut-conflict-notice")).FillWidth().
		Padding(theme.Space8, theme.Space12, theme.Space8, theme.Space12).Margin(0, 0, theme.Space8, 0).Radius(theme.RadiusMD).
		Background(pal.WarningSurface)
	internalui.Probe(noticeRow, "settings-shortcut-conflict-notice")
	noticeRow.Children(func() {
		ui.Text(c, m.shortcutConflictNotice).FontSize(theme.FontBody).TextColor(pal.Warning)
	})
}

func (m *Manager) shortcutRecorderTray(c *ui.Context, id, kind, spec string) {
	pal := theme.Ocean()
	recording := m.recordingShortcut == kind
	emptySpec := strings.TrimSpace(spec) == ""
	accLabel := formatShortcutLabel(spec)
	if recording {
		accLabel = theme.Tr("按下快捷键…", "Press shortcut…")
	} else if emptySpec {
		if kind == "global_summon" || kind == "quick_note" {
			accLabel = theme.Tr("未设置", "Not Set")
		} else {
			accLabel = theme.Tr("点击设置", "Click to set")
		}
	}
	trayBG := ui.Transparent
	borderCol := ui.Transparent
	if recording {
		trayBG = pal.Selected
		borderCol = pal.InputFocusBorder()
	}
	btn := ui.ButtonBase(c.Key(id)).Height(theme.HeightCompact).PaddingX(theme.Space6).Gap(theme.Space4).
		AlignItems(ui.Center).Justify(ui.Center).
		Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(accLabel)
	hovered := btn.Hovered()
	pressed := btn.Pressed()
	if !recording && (hovered || pressed) {
		trayBG = pal.Hover
	}
	if theme.GlassShellEnabled() {
		internalui.GlassControlSurface(btn, hovered, pressed, recording)
		if recording {
			btn.Border(1, pal.InputFocusBorder())
		}
	} else {
		internalui.AnimateSurfaceColors(btn, trayBG, borderCol, true)
	}
	internalui.TactileCard(btn, hovered, pressed, recording, false)
	btn.Children(func() {
		if recording {
			ui.Box(c).PaddingX(theme.Space6).Children(func() {
				ui.Text(c, accLabel).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
			})
			return
		}
		if emptySpec {
			ui.Box(c).PaddingX(theme.Space6).Children(func() {
				ui.Text(c, accLabel).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
			})
			return
		}
		for _, part := range hotkeyParts(spec) {
			internalui.ShortcutLabel(c, part, internalui.ShortcutLabelStyle{
				FontSize:   theme.KeycapFontSize,
				LineHeight: theme.LineMeta,
				FontWeight: theme.WeightMono,
				Color:      pal.TextSecondary,
				IsShortcut: true,
			})
		}
	})
	internalui.Probe(btn, id)
	if btn.Clicked() {
		if recording {
			m.recordingShortcut = ""
		} else {
			m.recordingShortcut = kind
		}
	}
}

func hotkeyParts(spec string) []string {
	norm := normalizeShortcutSpec(spec)
	if norm == "" {
		if strings.TrimSpace(spec) == "" {
			return nil
		}
		return []string{spec}
	}
	tokens := strings.Split(norm, "-")
	keyTok := tokens[len(tokens)-1]
	modToks := tokens[:len(tokens)-1]
	var ctrl, alt, shift, cmd, win bool
	for _, m := range modToks {
		switch m {
		case "ctrl":
			ctrl = true
		case "alt":
			alt = true
		case "shift":
			shift = true
		case "cmd":
			cmd = true
		case "win":
			win = true
		}
	}

	keyLabel := strings.ToUpper(keyTok)
	switch keyTok {
	case "space":
		keyLabel = theme.Tr("空格", "Space")
	case "comma":
		keyLabel = ","
	case "period":
		keyLabel = "."
	case "slash":
		keyLabel = "/"
	case "minus":
		keyLabel = "-"
	case "equal":
		keyLabel = "="
	case "bracketleft":
		keyLabel = "["
	case "bracketright":
		keyLabel = "]"
	case "backspace":
		if theme.IsMacOS() {
			keyLabel = "⌫"
		} else {
			keyLabel = "Backspace"
		}
	case "delete":
		keyLabel = "Del"
	case "enter":
		if theme.IsMacOS() {
			keyLabel = "↩"
		} else {
			keyLabel = "Enter"
		}
	case "escape":
		keyLabel = "Esc"
	case "tab":
		keyLabel = "Tab"
	case "left":
		keyLabel = "←"
	case "right":
		keyLabel = "→"
	case "up":
		keyLabel = "↑"
	case "down":
		keyLabel = "↓"
	case "\\", ";", "'", "`":
		keyLabel = keyTok
	}

	var out []string
	if theme.IsMacOS() {
		if ctrl {
			out = append(out, "⌃")
		}
		if alt {
			out = append(out, "⌥")
		}
		if shift {
			out = append(out, "⇧")
		}
		if cmd {
			out = append(out, "⌘")
		}
	} else {
		if ctrl || cmd {
			out = append(out, "Ctrl")
		}
		if alt {
			out = append(out, "Alt")
		}
		if shift {
			out = append(out, "Shift")
		}
		if win {
			if runtime.GOOS == "windows" {
				out = append(out, "Win")
			} else {
				out = append(out, "Super")
			}
		}
	}
	out = append(out, keyLabel)
	return out
}

func setActionShortcut(s *model.AppState, action, spec string) {
	switch action {
	case "global_summon":
		if normalizeShortcutSpec(spec) == normalizeShortcutSpec(defaultSearchShortcut) {
			s.ShortcutSearch = ""
		} else {
			s.ShortcutSearch = spec
		}
	case "quick_note":
		if normalizeShortcutSpec(spec) == normalizeShortcutSpec(defaultQuickShortcut) {
			s.ShortcutQuick = ""
		} else {
			s.ShortcutQuick = spec
		}
	default:
		if spec == "" {
			if s.CustomShortcuts != nil {
				delete(s.CustomShortcuts, action)
				if len(s.CustomShortcuts) == 0 {
					s.CustomShortcuts = nil
				}
			}
			return
		}
		if s.CustomShortcuts == nil {
			s.CustomShortcuts = make(map[string]string)
		}
		s.CustomShortcuts[action] = spec
	}
}

func (m *Manager) pluginCommandShortcutByAction(action string) (PluginCommandShortcut, bool) {
	if m.PluginHost == nil || !IsPluginCommandShortcutAction(action) {
		return PluginCommandShortcut{}, false
	}
	for _, cmd := range m.PluginHost.CommandShortcuts("") {
		if PluginCommandShortcutAction(cmd.PluginID, cmd.CommandID) == action {
			return cmd, true
		}
	}
	return PluginCommandShortcut{}, false
}

func (m *Manager) effectiveActionShortcut(st model.AppState, action string) string {
	if IsPluginCommandShortcutAction(action) {
		if cmd, ok := m.pluginCommandShortcutByAction(action); ok {
			return EffectivePluginCommandShortcut(st, cmd.PluginID, cmd.CommandID, cmd.DefaultShortcut)
		}
		if st.CustomShortcuts != nil {
			v := strings.TrimSpace(st.CustomShortcuts[action])
			if v == pluginShortcutDisabled {
				return ""
			}
			return v
		}
		return ""
	}
	return EffectiveShortcut(st, action)
}

func setPluginCommandShortcut(s *model.AppState, action, defaultSpec, spec string) {
	normSpec := normalizeShortcutSpec(spec)
	normDef := normalizeShortcutSpec(defaultSpec)
	if normSpec == normDef {
		setActionShortcut(s, action, "")
		return
	}
	if normSpec == "" {
		setActionShortcut(s, action, pluginShortcutDisabled)
		return
	}
	setActionShortcut(s, action, spec)
}

func (m *Manager) clearRecordedGlobalShortcut(action string) {
	m.recordingShortcut = ""
	m.justRecordedPasses = 4
	m.shortcutConflictNotice = ""
	m.mutateState(func(s *model.AppState) {
		setActionShortcut(s, action, globalShortcutDisabled)
	})
}

func (m *Manager) clearRecordedPluginShortcut(action string) {
	m.recordingShortcut = ""
	m.justRecordedPasses = 4
	m.shortcutConflictNotice = ""
	defaultSpec := ""
	if cmd, ok := m.pluginCommandShortcutByAction(action); ok {
		defaultSpec = cmd.DefaultShortcut
	}
	m.mutateState(func(s *model.AppState) {
		setPluginCommandShortcut(s, action, defaultSpec, "")
	})
}

func (m *Manager) applyRecordedShortcut(action, spec string) {
	m.recordingShortcut = ""
	m.justRecordedPasses = 4
	normNew := normalizeShortcutSpec(spec)
	if mods, key, ok := internalui.ParseShortcut(spec); ok &&
		(internalui.IsFixedAppShortcut(mods, key) || (IsPluginCommandShortcutAction(action) && internalui.IsHostReservedShortcut(mods, key))) {
		m.shortcutConflictNotice = theme.Tr("该快捷键为系统保留，请选择其他组合", "This shortcut is reserved by Block")
		return
	}
	var conflictMsg string
	var pluginCmds []PluginCommandShortcut
	if m.PluginHost != nil {
		pluginCmds = m.PluginHost.CommandShortcuts("")
	}
	actionDefault := ""
	if IsPluginCommandShortcutAction(action) {
		for _, cmd := range pluginCmds {
			if PluginCommandShortcutAction(cmd.PluginID, cmd.CommandID) == action {
				actionDefault = cmd.DefaultShortcut
				break
			}
		}
	}

	m.mutateState(func(s *model.AppState) {
		prevSpec := m.effectiveActionShortcut(*s, action)
		if normalizeShortcutSpec(prevSpec) == normNew {
			if IsPluginCommandShortcutAction(action) {
				setPluginCommandShortcut(s, action, actionDefault, spec)
			} else {
				setActionShortcut(s, action, spec)
			}
			return
		}
		for _, other := range shortcutActionSpecs {
			if other.action == action {
				continue
			}
			if normalizeShortcutSpec(EffectiveShortcut(*s, other.action)) == normNew {
				otherLabel := theme.Tr(other.zh, other.en)
				if prevSpec == "" {
					conflictMsg = theme.Tr(
						fmt.Sprintf("该快捷键已被「%s」占用", otherLabel),
						fmt.Sprintf("Shortcut is already used by %s", otherLabel),
					)
					return
				}
				reassigned := prevSpec
				if normalizeShortcutSpec(prevSpec) == normalizeShortcutSpec(other.def) {
					reassigned = ""
				}
				setActionShortcut(s, other.action, reassigned)
				conflictMsg = theme.Tr(
					fmt.Sprintf("已将冲突快捷键从「%s」调整为 %s", otherLabel, formatShortcutLabel(prevSpec)),
					fmt.Sprintf("Reassigned conflicting shortcut from %s to %s", otherLabel, formatShortcutLabel(prevSpec)),
				)
				break
			}
		}
		if conflictMsg == "" {
			for _, other := range pluginCmds {
				otherAction := PluginCommandShortcutAction(other.PluginID, other.CommandID)
				if otherAction == action {
					continue
				}
				otherEff := EffectivePluginCommandShortcut(*s, other.PluginID, other.CommandID, other.DefaultShortcut)
				if otherEff != "" && normalizeShortcutSpec(otherEff) == normNew {
					swapSpec := prevSpec
					if swapSpec != "" {
						if mods, key, ok := internalui.ParseShortcut(swapSpec); ok && internalui.IsHostReservedShortcut(mods, key) {
							swapSpec = ""
						}
					}
					setPluginCommandShortcut(s, otherAction, other.DefaultShortcut, swapSpec)
					if swapSpec == "" {
						conflictMsg = theme.Tr(
							fmt.Sprintf("已清除冲突快捷键「%s」的绑定", other.Title),
							fmt.Sprintf("Cleared conflicting shortcut from %s", other.Title),
						)
					} else {
						conflictMsg = theme.Tr(
							fmt.Sprintf("已将冲突快捷键从「%s」调整为 %s", other.Title, formatShortcutLabel(swapSpec)),
							fmt.Sprintf("Reassigned conflicting shortcut from %s to %s", other.Title, formatShortcutLabel(swapSpec)),
						)
					}
					break
				}
			}
		}
		if IsPluginCommandShortcutAction(action) {
			setPluginCommandShortcut(s, action, actionDefault, spec)
		} else {
			setActionShortcut(s, action, spec)
		}
	})
	m.shortcutConflictNotice = conflictMsg
}

func normalizeShortcutSpec(spec string) string {
	s := strings.ToLower(strings.TrimSpace(spec))
	if s == "" {
		return ""
	}
	trailingMinus := strings.HasSuffix(s, "--") || strings.HasSuffix(s, "+-")
	s = strings.ReplaceAll(s, "+", "-")
	var ctrl, alt, shift, cmd, win bool
	var keyPart string
	for _, p := range strings.Split(s, "-") {
		switch p {
		case "":
			continue
		case "cmd", "cmdorctrl", "meta", "super", "command", "secondary":
			cmd = true
		case "win":
			win = true
		case "ctrl", "control":
			ctrl = true
		case "alt", "opt", "option":
			alt = true
		case "shift":
			shift = true
		case "comma", ",":
			keyPart = "comma"
		case "period", ".":
			keyPart = "period"
		case "slash", "/":
			keyPart = "slash"
		case "minus", "-":
			keyPart = "minus"
		case "equal", "=", "plus":
			keyPart = "equal"
		case "bracketleft", "[":
			keyPart = "bracketleft"
		case "bracketright", "]":
			keyPart = "bracketright"
		case "backslash", "\\":
			keyPart = "\\"
		case "semicolon", ";":
			keyPart = ";"
		case "quote", "apostrophe", "'":
			keyPart = "'"
		case "backquote", "grave", "`":
			keyPart = "`"
		case "return", "enter":
			keyPart = "enter"
		case "esc", "escape":
			keyPart = "escape"
		case "del", "delete":
			keyPart = "delete"
		case "arrowleft", "left":
			keyPart = "left"
		case "arrowright", "right":
			keyPart = "right"
		case "arrowup", "up":
			keyPart = "up"
		case "arrowdown", "down":
			keyPart = "down"
		default:
			keyPart = p
		}
	}
	if trailingMinus && keyPart == "" {
		keyPart = "minus"
	}
	if keyPart == "" {
		return ""
	}
	if theme.IsMacOS() && win {
		cmd, win = true, false
	}
	if !theme.IsMacOS() && ctrl {
		cmd, ctrl = true, false
	}
	var parts []string
	if ctrl {
		parts = append(parts, "ctrl")
	}
	if alt {
		parts = append(parts, "alt")
	}
	if shift {
		parts = append(parts, "shift")
	}
	if cmd {
		parts = append(parts, "cmd")
	}
	if win {
		parts = append(parts, "win")
	}
	parts = append(parts, keyPart)
	return strings.Join(parts, "-")
}

func formatShortcutLabel(spec string) string {
	parts := hotkeyParts(spec)
	if len(parts) == 0 {
		return spec
	}
	if theme.IsMacOS() {
		return strings.Join(parts, "")
	}
	return strings.Join(parts, "+")
}

func inputEventToShortcutSpec(ev ui.InputEvent) (string, bool) {
	if ev.Mods == 0 || ev.Key == ui.KeyUnknown {
		return "", false
	}
	keyPart := shortcutKeyName(ev.Key)
	if keyPart == "" {
		return "", false
	}
	var parts []string
	if theme.IsMacOS() && ev.Mods&ui.Ctrl != 0 {
		parts = append(parts, "ctrl")
	}
	if ev.Mods&ui.Alt != 0 {
		parts = append(parts, "alt")
	}
	if ev.Mods&ui.Shift != 0 {
		parts = append(parts, "shift")
	}
	if ev.Mods&ui.Cmd != 0 {
		parts = append(parts, "cmd")
	}
	if !theme.IsMacOS() && ev.Mods&ui.Super != 0 {
		parts = append(parts, "win")
	}
	parts = append(parts, keyPart)
	return strings.Join(parts, "-"), true
}

func shortcutKeyName(k ui.Key) string {
	switch k {
	case ui.KeySpace:
		return "space"
	case ui.KeyTab:
		return "tab"
	case ui.KeyEnter:
		return "enter"
	case ui.KeyBackspace:
		return "backspace"
	case ui.KeyDelete:
		return "delete"
	case ui.KeyLeft:
		return "left"
	case ui.KeyRight:
		return "right"
	case ui.KeyUp:
		return "up"
	case ui.KeyDown:
		return "down"
	case ui.KeyComma:
		return "comma"
	case ui.KeyPeriod:
		return "period"
	case ui.KeySlash:
		return "slash"
	case ui.KeyBackslash:
		return "\\"
	case ui.KeySemicolon:
		return ";"
	case ui.KeyQuote:
		return "'"
	case ui.KeyBackquote:
		return "`"
	case ui.KeyMinus:
		return "minus"
	case ui.KeyEqual:
		return "equal"
	case ui.KeyBracketLeft:
		return "bracketleft"
	case ui.KeyBracketRight:
		return "bracketright"
	default:
		if k >= ui.KeyF1 && k <= ui.KeyF12 {
			return fmt.Sprintf("f%d", 1+int(k-ui.KeyF1))
		}
		if k >= ui.KeyA && k <= ui.KeyZ {
			return string(rune('a' + (k - ui.KeyA)))
		}
		if k >= ui.Key0 && k <= ui.Key9 {
			return string(rune('0' + (k - ui.Key0)))
		}
		return ""
	}
}
