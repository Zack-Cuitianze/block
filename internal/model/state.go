package model

import (
	"os"
	"runtime"
)

type ThemeMode string

const (
	ThemeSystem ThemeMode = "system"
	ThemeLight  ThemeMode = "light"
	ThemeDark   ThemeMode = "dark"
)

// AccentColor is independent of the system light/dark mode.
type AccentColor string

const (
	AccentBlue  AccentColor = ""
	AccentGreen AccentColor = "green"
	AccentClay  AccentColor = "clay"
)

type LineHeightMode string

const (
	LineHeightTight  LineHeightMode = "tight"
	LineHeightNormal LineHeightMode = "normal"
	LineHeightLoose  LineHeightMode = "loose"
)

func (l LineHeightMode) Factor() float32 {
	switch l {
	case LineHeightTight:
		return 1.35
	case LineHeightLoose:
		return 1.75
	default:
		return 1.5
	}
}

type FontChoice string

const (
	FontSans  FontChoice = "sans"
	FontSerif FontChoice = "serif"
)

type LanguageMode string

const (
	LangZh LanguageMode = "zh"
	LangEn LanguageMode = "en"
)

type FolderRule struct {
	Pattern string `json:"pattern"`
	Regex   bool   `json:"regex"`
	Hidden  bool   `json:"hidden"`
}

type LastFormatColors struct {
	TextColor       string `json:"textColor"`
	BackgroundColor string `json:"backgroundColor"`
}

type FeedbackDraft struct {
	Category string `json:"category,omitempty"`
	Platform string `json:"platform,omitempty"`
	Message  string `json:"message,omitempty"`
	Contact  string `json:"contact,omitempty"`
}

type SavedWindowBounds struct {
	X          float32 `json:"x"`
	Y          float32 `json:"y"`
	Width      float32 `json:"width"`
	Height     float32 `json:"height"`
	DisplayID  *uint32 `json:"displayId,omitempty"`
	Fullscreen bool    `json:"fullscreen,omitempty"`
	Maximized  bool    `json:"maximized,omitempty"`
}

// SavedModalSize remembers a centered in-window modal's preferred logical width and height.
type SavedModalSize struct {
	Width  float32 `json:"width"`
	Height float32 `json:"height"`
}

type ExportFormat string

const (
	ExportPNG      ExportFormat = "png"
	ExportHTML     ExportFormat = "html"
	ExportPDF      ExportFormat = "pdf"
	ExportDOCX     ExportFormat = "docx"
	ExportMarkdown ExportFormat = "markdown"
	ExportZIP      ExportFormat = "zip"
)

// ExportTheme enumerates the 13 paper styles (7 light + 6 dark).
type ExportTheme string

const (
	ExportThemeMono     ExportTheme = "mono"
	ExportThemeJournal  ExportTheme = "journal"
	ExportThemeRiso     ExportTheme = "riso"
	ExportThemePress    ExportTheme = "press"
	ExportThemePoster   ExportTheme = "poster"
	ExportThemeMist     ExportTheme = "mist"
	ExportThemeBrief    ExportTheme = "brief"
	ExportThemeInk      ExportTheme = "ink"
	ExportThemeKraft    ExportTheme = "kraft"
	ExportThemeNeon     ExportTheme = "neon"
	ExportThemeFilm     ExportTheme = "film"
	ExportThemeNight    ExportTheme = "night"
	ExportThemeTerminal ExportTheme = "terminal"
)

func (t ExportTheme) IsDark() bool {
	switch t {
	case ExportThemeInk, ExportThemeKraft, ExportThemeNeon, ExportThemeFilm, ExportThemeNight, ExportThemeTerminal:
		return true
	default:
		return false
	}
}

type ExportAINote struct {
	Anchor string `json:"anchor,omitempty"`
	Text   string `json:"text,omitempty"`
}

type ExportAIDeco struct {
	Summary   string         `json:"summary,omitempty"`
	Subtitle  string         `json:"subtitle,omitempty"`
	Sticker   string         `json:"sticker,omitempty"`
	Notes     []ExportAINote `json:"notes,omitempty"`
	Keypoints []string       `json:"keypoints,omitempty"`
}

type MonoLayout string

const (
	MonoA MonoLayout = "A"
	MonoB MonoLayout = "B"
	MonoC MonoLayout = "C"
)

func (m MonoLayout) Normalized() MonoLayout {
	if m == MonoB || m == MonoC {
		return m
	}
	return MonoA
}

type ExportPreferences struct {
	MonoLayout    MonoLayout    `json:"mono_layout,omitempty"`
	Format        ExportFormat  `json:"format,omitempty"`
	Theme         string        `json:"theme,omitempty"` // legacy alias ("light", "dark", "current") or ExportTheme name
	Style         ExportTheme   `json:"style,omitempty"`
	LightStyle    ExportTheme   `json:"light_style,omitempty"`
	DarkStyle     ExportTheme   `json:"dark_style,omitempty"`
	ShowTitle     *bool         `json:"show_title,omitempty"`
	Watermark     *bool         `json:"watermark,omitempty"`
	WatermarkText string        `json:"watermark_text,omitempty"`
	AIDeco        *bool         `json:"ai_deco,omitempty"`
	IncludeMeta   bool          `json:"includeMeta,omitempty"`
	Width         int           `json:"width,omitempty"`
	Title         string        `json:"-"`
	AIDecoData    *ExportAIDeco `json:"-"`
}

// OpenKind classifies any opened file in a tab (matching thinkly-fast/src/files/classify.rs).
type OpenKind uint8

const (
	OpenKindMarkdown OpenKind = iota
	OpenKindSource
	OpenKindPreview
	OpenKindBlocked
)

type TextEncoding uint8

const (
	TextEncodingUTF8 TextEncoding = iota
	TextEncodingUTF16LE
	TextEncodingUTF16BE
)

type SourceFile struct {
	Text            string
	BOM             bool
	Encoding        TextEncoding
	BinaryPlist     bool
	Lightweight     bool // Edit full source without expensive highlighting or previews.
	DiskFingerprint int64
	Language        string
	Highlight       bool
	HTML            bool
	SVG             bool
	ReadOnly        bool
}

type ClassifiedFile struct {
	Kind         OpenKind
	Text         string      // For OpenKindMarkdown
	Source       *SourceFile // For OpenKindSource, or editable SVG when Kind == OpenKindPreview
	PreviewBytes []byte      // Bounded regular-file preview bytes for OpenKindPreview (SVG or raster image)
	Reason       string      // For OpenKindBlocked
	RawSize      int64
}

// VerifiedFileTarget records the verified filesystem identity and optional os.Root
// confinement of a file already opened, checked, and classified from disk.
type VerifiedFileTarget struct {
	AbsPath         string
	ConfineRoot     string
	ConfineRel      string
	ConfineRootInfo os.FileInfo
	FileInfo        os.FileInfo
	RootIdentity    string
	FileIdentity    string
	EnforceIdentity bool
}

// PreparedTabTarget carries the background-verified tab resolution result so the
// main thread can apply tab state without performing any blocking filesystem I/O.
type PreparedTabTarget struct {
	TabPath           string
	ReusedTab         bool
	Verified          VerifiedFileTarget
	NoteDir           string
	NoteDirInfo       os.FileInfo
	ProjRoot          string
	ProjRootInfo      os.FileInfo
	NoteBelongsToProj bool
}

// PreparedDirectoryTarget carries the background-resolved directory reveal target
// so the main thread can update sidebar focus or hand off to the OS shell without I/O.
type PreparedDirectoryTarget struct {
	AbsPath        string
	InNotebook     bool
	NotebookFolder string
	NotebookDir    string
}

// PersistedTabBinding stores confined root & file identity metadata in state.json
// so restarted sessions can re-verify confined tabs before restoring them.
type PersistedTabBinding struct {
	ConfineRoot  string `json:"confine_root,omitempty"`
	ConfineRel   string `json:"confine_rel,omitempty"`
	RootIdentity string `json:"root_identity,omitempty"`
	FileIdentity string `json:"file_identity,omitempty"`
}

// AppState matches ~/Library/Application Support/Block/state.json 1:1.
type AppState struct {
	Folder                     string                         `json:"folder,omitempty"`
	Notebooks                  []string                       `json:"notebooks,omitempty"`
	NotebookIdentities         map[string]string              `json:"notebook_identities,omitempty"`
	FileOrder                  map[string][]string            `json:"file_order,omitempty"`
	IgnoredSearchFolders       []string                       `json:"ignored_search_folders,omitempty"`
	SidebarWidth               *float32                       `json:"sidebar_width,omitempty"`
	SidebarCollapsed           bool                           `json:"sidebar_collapsed,omitempty"`
	AIPanelWidth               *float32                       `json:"ai_panel_width,omitempty"`
	AIPanelOpen                bool                           `json:"ai_panel_open,omitempty"`
	AIFullscreen               bool                           `json:"ai_fullscreen,omitempty"`
	PluginPanelWidth           float32                        `json:"plugin_panel_width,omitempty"`
	FeedbackPanelWidth         float32                        `json:"feedback_panel_width,omitempty"`
	Theme                      ThemeMode                      `json:"theme,omitempty"`
	LegacyPalette              string                         `json:"interface_theme,omitempty"` // Only used for one-time plugin migration.
	AccentColor                AccentColor                    `json:"accent_color,omitempty"`
	Language                   LanguageMode                   `json:"language,omitempty"`
	FontFamily                 FontChoice                     `json:"font_family,omitempty"`
	FontSmoothing              *bool                          `json:"font_smoothing,omitempty"`
	AssetsFolder               string                         `json:"assets_folder,omitempty"`
	HideAssetsFolder           *bool                          `json:"hide_assets_folder,omitempty"`
	HideNonMarkdownFiles       *bool                          `json:"hide_non_markdown_files,omitempty"`
	ShowHiddenFiles            bool                           `json:"show_hidden_files,omitempty"`
	SourceSoftWrap             bool                           `json:"source_soft_wrap,omitempty"`
	HiddenFolderRegex          string                         `json:"hidden_folder_regex,omitempty"`
	FolderRules                []FolderRule                   `json:"folder_rules,omitempty"`
	ShortcutSearch             string                         `json:"shortcut_search,omitempty"`
	ShortcutQuick              string                         `json:"shortcut_quick,omitempty"`
	CustomShortcuts            map[string]string              `json:"custom_shortcuts,omitempty"`
	OpenTabs                   []string                       `json:"open_tabs,omitempty"`
	ActiveTab                  string                         `json:"active_tab,omitempty"`
	TabBindings                map[string]PersistedTabBinding `json:"tab_bindings,omitempty"`
	LastFormatColors           *LastFormatColors              `json:"last_format_colors,omitempty"`
	ExportPreferences          *ExportPreferences             `json:"export_preferences,omitempty"`
	ExportDirectory            string                         `json:"export_directory,omitempty"`
	MainWindowBounds           *SavedWindowBounds             `json:"main_window_bounds,omitempty"`
	EditorZoom                 *float32                       `json:"editor_zoom,omitempty"`
	AppZoom                    *float32                       `json:"app_zoom,omitempty"`
	QuickEditorZoom            *float32                       `json:"quick_editor_zoom,omitempty"`
	SearchWindowZoom           *float32                       `json:"search_window_zoom,omitempty"`
	EditorFont                 string                         `json:"editor_font,omitempty"`
	CodeFont                   string                         `json:"code_font,omitempty"`
	LineHeight                 LineHeightMode                 `json:"line_height,omitempty"`
	QuickWindowBounds          *SavedWindowBounds             `json:"quick_window_bounds,omitempty"`
	SearchWindowBounds         *SavedWindowBounds             `json:"search_window_bounds,omitempty"`
	SearchDialogSize           *SavedModalSize                `json:"search_dialog_size,omitempty"`
	SearchListWidth            *float32                       `json:"search_list_width,omitempty"`
	FeedbackDraft              *FeedbackDraft                 `json:"feedback_draft,omitempty"`
	UpdateSource               string                         `json:"update_source,omitempty"`
	UpdateChannel              string                         `json:"update_channel,omitempty"`
	UpdateAutoDownloadOff      bool                           `json:"update_auto_download_off,omitempty"`
	LastUpdatedFrom            string                         `json:"last_updated_from,omitempty"`
	TelemetryOff               bool                           `json:"telemetry_off,omitempty"`
	BrandDeco                  BrandDeco                      `json:"brand_deco,omitzero"`
	TreeSort                   TreeSortMode                   `json:"tree_sort,omitempty"`
	OutlineView                OutlineViewMode                `json:"outline_view,omitempty"`
	PinnedTitlebarTools        []string                       `json:"pinned_titlebar_tools,omitempty"`
	UnpinnedTitlebarTools      []string                       `json:"unpinned_titlebar_tools,omitempty"`
	PinnedPluginButtons        []string                       `json:"pinned_plugin_buttons,omitempty"`
	UnpinnedPluginButtons      []string                       `json:"unpinned_plugin_buttons,omitempty"`
	PluginToolbarPosition      string                         `json:"plugin_toolbar_position,omitempty"`
	WindowGlass                *bool                          `json:"window_glass,omitempty"`
	ShowNoteTitle              *bool                          `json:"show_note_title,omitempty"`
	FullWidth                  bool                           `json:"full_width,omitempty"`
	HistoryViewMode            string                         `json:"history_view_mode,omitempty"`
	SettingsPluginListExpanded bool                           `json:"settings_plugin_list_expanded,omitempty"`
	VideoVolume                *float32                       `json:"video_volume,omitempty"`
	VideoMuted                 bool                           `json:"video_muted,omitempty"`
	VideoRate                  float32                        `json:"video_rate,omitempty"`
	VideoFill                  bool                           `json:"video_fill,omitempty"`
	MindMapExportTheme         string                         `json:"mindmap_export_theme,omitempty"`
	MindMapTutorialSeen        bool                           `json:"mindmap_tutorial_v2_seen,omitempty"`
	MindMapShortcutsSeen       bool                           `json:"mindmap_shortcuts_seen,omitempty"`
	RenderMarkdownCodeBlocks   bool                           `json:"render_markdown_code_blocks,omitempty"`
	LaunchAtLogin              bool                           `json:"launch_at_login,omitempty"`
	CloseToTray                bool                           `json:"close_to_tray"` // Persist false: Windows defaults to true.
	// Positive Onboarding values (including legacy page 2) show the guide. Zero once
	// done, skipped, or for a profile that existed before the guide.
	Onboarding int `json:"onboarding,omitempty"`
}

const (
	PluginToolbarBeforeBuiltin = ""
	PluginToolbarAfterAI       = "after_ai"
	PluginToolbarLeftRail      = "left_rail"
)

// WindowGlassOn reports whether the sidebar and titlebar show the system window
// material; unset means on.
func (s AppState) WindowGlassOn() bool { return s.WindowGlass == nil || *s.WindowGlass }

// ShowNoteTitleOn reports whether the note title is displayed at the top of the
// editor; unset means on.
func (s AppState) ShowNoteTitleOn() bool { return s.ShowNoteTitle == nil || *s.ShowNoteTitle }

// OutlineViewMode controls the preferred right-rail outline overlay view.
type OutlineViewMode string

const (
	OutlineViewAuto OutlineViewMode = ""
	OutlineViewCard OutlineViewMode = "card"
	OutlineViewList OutlineViewMode = "list"
)

// TreeSortMode controls how sibling entries are ordered in the sidebar file tree.
type TreeSortMode string

const (
	TreeSortManual   TreeSortMode = ""
	TreeSortName     TreeSortMode = "name"
	TreeSortModified TreeSortMode = "modified"
)

// BrandDecoMode chooses how the titlebar brand scene is picked; the zero value follows the clock.
type BrandDecoMode string

const (
	BrandDecoByTime BrandDecoMode = ""
	BrandDecoFixed  BrandDecoMode = "fixed"
	BrandDecoOff    BrandDecoMode = "off"
)

// BrandDecoMotion is the legacy combined motion tier. It is only read as a fallback when
// Density is unset, so states saved by older builds keep their density preference.
type BrandDecoMotion string

const (
	BrandDecoMotionRich  BrandDecoMotion = ""
	BrandDecoMotionCalm  BrandDecoMotion = "calm"
	BrandDecoMotionStill BrandDecoMotion = "still"
)

// BrandDecoDensity controls how many scene elements are drawn; animation tempo is always leisurely.
type BrandDecoDensity string

const (
	BrandDecoDensityRich    BrandDecoDensity = ""
	BrandDecoDensityCalm    BrandDecoDensity = "calm"
	BrandDecoDensityMinimal BrandDecoDensity = "minimal"
)

// BrandDeco stores the window brand decoration preferences; its zero value follows
// the time of day (used when decoding existing state files where Mode was omitted).
// Fresh installs start with Mode = BrandDecoOff via DefaultAppState.
type BrandDeco struct {
	Mode     BrandDecoMode    `json:"mode,omitempty"`
	Motion   BrandDecoMotion  `json:"motion,omitempty"`
	Density  BrandDecoDensity `json:"density,omitempty"`
	PinLight string           `json:"pin_light,omitempty"`
	PinDark  string           `json:"pin_dark,omitempty"`
	HideOrb  bool             `json:"hide_orb,omitempty"`
	HideCat  bool             `json:"hide_cat,omitempty"`
}

// EffectiveDensity resolves the element density, honoring the legacy Motion value.
func (d BrandDeco) EffectiveDensity() BrandDecoDensity {
	if d.Density == "" && d.Motion == BrandDecoMotionCalm {
		return BrandDecoDensityCalm
	}
	return d.Density
}

func DefaultAppState(defaultLang LanguageMode) AppState {
	hideAssets := true
	hideNonMD := true
	showNoteTitle := true
	return AppState{
		Theme:                ThemeSystem,
		Language:             defaultLang,
		FontFamily:           FontSans,
		LineHeight:           LineHeightNormal,
		AssetsFolder:         "assets",
		HideAssetsFolder:     &hideAssets,
		HideNonMarkdownFiles: &hideNonMD,
		ShowNoteTitle:        &showNoteTitle,
		CloseToTray:          runtime.GOOS == "windows",
		BrandDeco:            BrandDeco{Mode: BrandDecoByTime, Density: BrandDecoDensityMinimal},
	}
}

type FileEntry struct {
	Path       string
	Name       string // Filename with extension for non-md or folder name; display stem for .md
	RawName    string // Exact base filename on disk
	IsDir      bool
	IsMarkdown bool
	ModUnix    int64
	Size       int64
	Identity   string `json:"-"`
	Children   []FileEntry
}

type SearchHit struct {
	Path       string
	Notebook   string
	Title      string
	TitleMatch bool
	Query      string
	Line       int // 1-based source line, or 0 for a title-only match
	Column     int // 0-based byte offset within the source line
	Snippet    string
	MatchStart int
	MatchEnd   int
}

type HistorySnapshot struct {
	ID            string `json:"id"`
	NotePath      string `json:"notePath"`
	Timestamp     int64  `json:"timestamp"`
	ContentHash   string `json:"contentHash"`
	EffectiveHash string `json:"effectiveHash,omitempty"`
	Size          int    `json:"size"`
	Summary       string `json:"summary,omitempty"`
}

// Keep new summaries readable by older clients, independent of the UI language.
const (
	HistoryCurrentVersion         = "Current version"
	HistorySaved                  = "Saved"
	HistoryPluginSave             = "Plugin save"
	HistoryPluginRenameLinkUpdate = "Plugin rename link update"
	HistoryAutoSave               = "Auto-save"
	HistoryBeforeRestore          = "Before restore"
	HistoryBeforeExternalChange   = "Before external change"
	HistoryExternalChange         = "External change"
)

// SummaryLabel also recognizes snapshots written with localized labels, including
// older AI actions. Never rewrite unknown summaries or the stored metadata.
func (s HistorySnapshot) SummaryLabel(lang LanguageMode) string {
	for _, label := range [...]struct{ zh, en string }{
		{"当前版本", HistoryCurrentVersion},
		{"保存", HistorySaved},
		{"插件保存", HistoryPluginSave},
		{"插件重命名更新链接", HistoryPluginRenameLinkUpdate},
		{"自动保存", HistoryAutoSave},
		{"恢复前快照", HistoryBeforeRestore},
		{"外部修改前", HistoryBeforeExternalChange},
		{"外部修改", HistoryExternalChange},
		{"AI 修改前", "Before AI edit"},
		{"AI 修改", "AI edit"},
		{"撤回 AI 修改前", "Before undoing AI edit"},
		{"撤回 AI 修改", "Undo AI edit"},
		{"强制还原前", "Before force restore"},
		{"强制还原 AI 修改", "Force restore AI edit"},
	} {
		if s.Summary == label.zh || s.Summary == label.en {
			if lang == LangEn {
				return label.en
			}
			return label.zh
		}
	}
	return s.Summary
}

type DiffLineKind uint8

const (
	DiffEqual DiffLineKind = iota
	DiffDelete
	DiffInsert
)

type DiffLine struct {
	Kind    DiffLineKind
	OldLine int
	NewLine int
	Text    string
}
