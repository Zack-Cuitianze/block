package app

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"block/internal/collab"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/modals"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	bui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

// TabMenuState tracks open titlebar floating menus (tab context menu or page "more" menu),
// plus horizontal tab strip scroll, middle-click close, and drag-reorder state.
type TabMenuState struct {
	PluginMenuExpanded bool
	encodingExpanded   bool
	MenuCursor         int
	MenuCursorID       string
	MenuRevealCursor   bool
	// Persistent trigger handles bound to live titlebar elements so Escape restores
	// focus without registering new handles each frame.
	MenuTrigger       *ui.Handle
	BrandTrigger      ui.Handle
	ToolDrawerTrigger ui.Handle
	PageMoreTrigger   ui.Handle
	PluginCtxTrigger  ui.Handle
	TabCtxTrigger     ui.Handle
	ExtPathTrigger    ui.Handle

	TabMenuOpen  bool
	TabMenuIndex int
	TabMenuPath  string
	TabMenuX     float32
	TabMenuY     float32

	ExtPathMenuOpen   bool
	ExtPathMenuPath   string
	ExtPathMenuAnchor ui.Rect
	TabListOpen       bool
	TabListAnchor     ui.Rect
	TabListTrigger    ui.Handle
	tabListReveal     bool
	// tabsOverflow: the pills no longer fit the tab cell, so the strip scrolls.
	tabsOverflow bool
	// tabListT is how far the "all tabs" button has made its way in, 0 to 1.
	tabListT float32
	// tabsFitW is the capsule width that shows every pill without that button.
	tabsFitW float32

	ToolDrawerOpen   bool
	ToolDrawerAnchor ui.Rect
	PageMenuOpen     bool
	PageMenuAnchor   ui.Rect
	CollabAnchor     ui.Rect

	// Brand menu (cat mark) and context menu for plugin titlebar buttons.
	BrandMenuOpen      bool
	BrandMenuAnchor    ui.Rect
	HoverPluginSlotID  string
	PluginCtxOpen      bool
	PluginCtxInCapsule bool
	PluginCtxSlotID    string
	PluginCtxAnchor    ui.Rect

	// tabCenterW is the tab cell width the pills were last sized from (-1: not laid out yet).
	tabCenterW float32
	// A single layout pass allocates optional controls on both rails.
	pluginInlineN                          int
	showCollab, showFeedback, showAI       bool
	drawerRight                            float32
	drawerCapsule                          ui.Rect
	drawerExpanded                         bool
	drawerHeaderW, drawerProgress          float32
	fixedTailW, tailExtraW, nextTailExtraW float32
	// findTailW is the page actions' width, where the find capsule grows from and shrinks back to.
	findTailW     float32
	findOwner     string
	findSource    bool
	railRemaining float32
	railMeasuring bool
	listMotion    tabListMotion
	// tabsNeedW is the tab cell width that shows every multi-tab title in full.
	tabsNeedW float32
	// brandHidden: the collapsed-sidebar brand mark yielded its width to the tabs.
	brandHidden     bool
	lastViewportW   float32
	revealActiveTab bool
	tabRevealUntil  time.Time
	tabRevealTarget float32
	tabStripRect    ui.Rect
	activeTabRect   ui.Rect

	TabScroll            ui.ScrollState
	LastActiveTab        string
	LastTabCount         int
	DragTargetPath       string
	DragAfter            bool
	TabDragGate          bui.DragGate
	PluginDragGate       bui.DragGate
	PluginMoreHoverSince time.Time
	MiddleClosePath      string

	tabMetrics *tabStripMetrics

	// Ghost slot drag-and-drop state (Ghost Slot Reflow).
	GhostActive     bool
	GhostIndex      int
	GhostLabel      string
	GhostExternal   bool
	GhostSourcePath string
	GhostWidth      float32
	ghostTabMids    []float32
	ghostLastHitX   float32
	ghostHasHitX    bool
}

// ClearGhost resets all transient tab-bar ghost slot drag state.
func (s *TabMenuState) ClearGhost() {
	if s == nil {
		return
	}
	s.GhostActive = false
	s.GhostIndex = 0
	s.GhostLabel = ""
	s.GhostExternal = false
	s.GhostSourcePath = ""
	s.GhostWidth = 0
	s.ghostHasHitX = false
}

type tabDragItem struct {
	Path string
}

// NewTabMenuState returns a TabMenuState with no active keyboard menu selection.
func NewTabMenuState() *TabMenuState {
	return &TabMenuState{MenuCursor: -1}
}

// Close dismisses any open titlebar menu.
func (s *TabMenuState) Close() bool {
	had := s.anyOpen()
	s.TabMenuOpen = false
	s.ToolDrawerOpen = false
	s.PageMenuOpen = false
	s.BrandMenuOpen = false
	s.HoverPluginSlotID = ""
	s.PluginCtxOpen = false
	s.PluginCtxInCapsule = false
	s.PluginCtxSlotID = ""
	s.ExtPathMenuOpen = false
	s.ExtPathMenuPath = ""
	s.TabListOpen = false
	s.PluginMoreHoverSince = time.Time{}
	s.PluginMenuExpanded = false
	s.encodingExpanded = false
	s.MenuCursor = -1
	s.MenuCursorID = ""
	s.MenuRevealCursor = false
	s.MenuTrigger = nil
	return had
}

// CloseAndRestoreFocus dismisses any open titlebar menu (e.g. via Escape) and returns
// keyboard focus to the live titlebar trigger button that opened it.
func (s *TabMenuState) CloseAndRestoreFocus(c *ui.Context) bool {
	trigger := s.MenuTrigger
	had := s.Close()
	if had && trigger != nil {
		trigger.Focus(c)
	}
	return had
}

// Titlebar buttons toggling a menu, for TrackPopoverTrigger.
const (
	titlebarTriggerBrand    = "titlebar-brand"
	titlebarTriggerTools    = "titlebar-tools"
	titlebarTriggerPageMore = "titlebar-page-more"
	titlebarTriggerExtPath  = "titlebar-ext-path"
	titlebarTriggerTabList  = "titlebar-tab-list"
)

// closeOnOutsidePress closes the open titlebar menu when the pointer goes down
// outside card, except on a titlebar menu button, whose click toggles it.
func (s *TabMenuState) closeOnOutsidePress(card ui.Element) {
	if bui.PressedOutsideTrigger(card, titlebarTriggerBrand, titlebarTriggerTools, titlebarTriggerPageMore, titlebarTriggerExtPath, titlebarTriggerTabList) {
		s.Close()
	}
}

func (s *TabMenuState) anyOpen() bool {
	return s.TabMenuOpen || s.ToolDrawerOpen || s.PageMenuOpen || s.BrandMenuOpen || s.PluginCtxOpen || s.ExtPathMenuOpen || s.TabListOpen
}

// navigateTitlebarMenu reconciles the keyboard cursor against stable MenuItemSpec IDs
// before running NavigateMenu, so dynamic item insertions or reordering (e.g. window
// resize across breakpoints or plugin pinning) never shift Enter onto a different action.
// Tab / Shift+Tab are also consumed at the menu layer so focus cannot drift onto a
// different row button behind MenuCursor.
func navigateTitlebarMenu(c *ui.Context, card ui.Element, items []bui.MenuItemSpec, s *TabMenuState) {
	if s == nil {
		return
	}
	_ = card.OverlayShortcut(0, ui.KeyTab)
	_ = card.OverlayShortcut(ui.Shift, ui.KeyTab)
	s.MenuRevealCursor = false
	// If pointer movement/scroll cleared MenuCursor to -1 since the last frame,
	// drop the remembered ID too so hover stays in control.
	if s.MenuCursor < 0 {
		s.MenuCursorID = ""
	}
	prevCursor := s.MenuCursor
	if s.MenuCursorID != "" {
		found := -1
		for i, it := range items {
			if it.ID == s.MenuCursorID && !it.Separator && !it.Disabled {
				found = i
				break
			}
		}
		s.MenuCursor = found
		if found < 0 {
			s.MenuCursorID = ""
		} else if found != prevCursor {
			s.MenuRevealCursor = true
		}
	}
	bui.NavigateMenu(c, card, items, &s.MenuCursor)
	if s.MenuCursor >= 0 && s.MenuCursor < len(items) && items[s.MenuCursor].ID != "" {
		s.MenuCursorID = items[s.MenuCursor].ID
	} else {
		s.MenuCursorID = ""
	}
}

// TitlebarProps supplies current state and callbacks to RenderTitlebar.
type TitlebarProps struct {
	// DeferMenus, when set, queues the menu overlays so they are built after
	// the editor and stack above its floating toolbars.
	DeferMenus             func(fn func())
	SidebarWide            bool
	dockLeft, dockRight    float32
	sidebarReveal          float32 // actual dock progress, including reversals
	SidebarAutoHidden      bool
	SidebarWidth           float32
	InSettings             bool
	SettingsTabLabel       string
	RenderSettingsLeading  func(c *ui.Context) bool
	RenderSettingsTrailing func(c *ui.Context)
	// SettingsTrailingIsField: the right capsule is itself a search field, so hovering it stays subtle.
	SettingsTrailingIsField bool
	SettingsStoreDetail     bool
	RenderSettingsOverlays  func(c *ui.Context)
	AIImmersive             bool
	AIEnabled               bool
	AIOpen                  bool
	FeedbackOpen            bool
	HasFeedbackDraft        bool
	FeedbackUnread          bool

	NotebookPath               string
	NotebookIcon               *plugins.ResolvedFileIcon
	NotebookIconPicker         bool
	NotebookIconPickerActive   bool
	OnClickNotebookIcon        func(iconRect, rowRect ui.Rect)
	OnUpdateNotebookIconBounds func(iconRect, rowRect ui.Rect)
	Tabs                       []string
	ActiveTab                  string
	TitleScrolledPast          bool
	IsDirty                    func(path string) bool
	FileIcons                  map[string]plugins.ResolvedFileIcon

	ActiveSurface   TitlebarSurfaceKind
	SourceStatus    string
	PreviewZoomPct  string
	PreviewZoomFit  bool
	SVGShowSource   bool
	HTMLShowSource  bool
	HTMLHasSource   bool
	NoteSourceView  bool
	SourceWrap      bool
	HasCopyableText bool
	CanFormatJSON   bool

	filePreview        bool
	filePreviewLabel   string
	onSelectFileSource func(bool)
	sourceEncodingMenu func() []bui.MenuItemSpec

	CanBack    bool
	CanForward bool

	ShortcutSidebar    string
	SidebarFloating    bool
	SidebarExpandCueAt time.Time
	ShortcutNewTab     string
	ShortcutAI         string
	ShortcutExport     string

	// Annotation summary for the titlebar send segment (thinkly-fast annotation_summary).
	AnnotDrafts       int
	AnnotGenerating   bool
	AnnotHasAny       bool
	OnSendAnnotations func()

	// The active editor owns the query. Its controls are built on demand,
	// including an inert copy while the page actions return.
	find                 func(*ui.Context) bui.TitlebarFind
	findOpen, findSource bool
	fileClipLeft         float32
	pins                 *titlebarPins
	updateSlot           titlebarUpdateSlot

	MenuState *TabMenuState

	// Sidebar actions shown in the left cell while the sidebar is expanded.
	SearchOpen      bool
	ShortcutSearch  string
	ShortcutNewNote string
	OnOpenSearch    func()
	NewNoteDisabled bool

	OnToggleSidebar    func()
	OnCloseSettings    func()
	OnBack             func()
	OnForward          func()
	OnSelectTab        func(path string)
	OnFocusNoteTitle   func()
	OnDocumentScroll   func(ui.InputEvent) bool
	OnCloseTab         func(path string)
	OnCloseOthers      func(keepPath string)
	OnCloseRight       func(pivotPath string)
	OnCloseAll         func()
	OnReorderTab       func(srcPath, targetPath string, after bool)
	AcceptsFileDrop    bool
	OnDropNoteToTab    func(path string, insertIdx int)
	OnDropFilesToTab   func(paths []string, insertIdx int)
	OnNewNote          func()
	OnNewTab           func()
	PinnedTools        []string
	OnSetPinnedTools   func([]string) bool
	OnUnpinAllTools    func() bool
	OnToggleFeedback   func()
	OnToggleAI         func()
	CollabActive       bool
	CollabAnyActive    bool
	CollabPaused       bool
	CollabTotalCount   int
	CollabOpen         bool
	CollabStatusText   string
	CollabPeers        []collab.PeerCursor
	CollabBadge        func(path string) collabBadgeState
	OnToggleCollab     func()
	OnCollabPinLocked  func()
	OnOpenHistory      func()
	OnOpenExport       func()
	OnCopyMarkdown     func()
	OnToggleNoteSource func()
	OnCopyContent      func()
	OnFormatJSON       func()
	OnCopyImage        func()
	OnOpenExternal     func()
	OnCopyPath         func(path string)
	OnRevealPath       func(path string)
	NoteStats          func() (characters, blocks int)
	PageStats          func() []PageMenuStat
	OnPreviewZoomStep  func(factor float32)
	OnPreviewActual    func()
	OnPreviewFit       func()
	OnSelectSVGSource  func(showSource bool)
	OnSelectHTMLSource func(showSource bool)
	OnToggleSourceWrap func()
	OnOpenInBrowser    func()

	PluginButtons              []plugins.ResolvedTitlebarButton
	PinnedPluginSlots          []string
	UnpinnedPluginSlots        []string
	PluginToolbarPosition      string
	OnTogglePinPlugin          func(slotID string) bool
	OnReorderPluginButton      func(slotID, targetSlotID string, after, targetPinned bool) bool
	OnSetPluginToolbarPosition func(pos string) bool
	OnPluginButton             func(plugins.ResolvedTitlebarButton)
	PluginPageMenu             []plugins.ResolvedMenuItem
	OnPluginMenuItem           func(plugins.ResolvedMenuItem)
	PluginTabMenu              []plugins.ResolvedMenuItem
	OnPluginTabMenu            func(item plugins.ResolvedMenuItem, path string)

	// Brand mark: version shown in its tooltip and menu, plus the update hint it carries.
	AppVersion        string
	HasUpdate         bool
	UpdateChecking    bool
	UpdateTooltip     string
	UpdateMenuLabel   string
	UpdateHint        string
	Update            updater.Indicator
	OnOpenUpdater     func()
	OnInstallUpdate   func()
	OnOpenPluginStore func()
	OnOpenAbout       func()
	// StartupReveal drives the post-empty-shell entrance without remounting nodes.
	StartupReveal bool
	RevealOpacity float32
}

func noteDisplayTitle(p string, isDir bool) string {
	if p == "" {
		return ""
	}
	if !isDir && isDraftTabPath(p) {
		return theme.Tr("未命名", "Untitled")
	}
	base := filepath.Base(p)
	if !isDir {
		return files.DisplayName(base)
	}
	return base
}

func localizeSettingsTabLabel(tab string) string {
	switch tab {
	case "ai":
		return theme.Tr("AI Agent", "AI Agent")
	case "appearance":
		return theme.Tr("外观", "Appearance")
	case "folders":
		return theme.Tr("文件夹", "Folders")
	case "shortcuts":
		return theme.Tr("快捷键", "Shortcuts")
	default:
		return tab
	}
}

// Keep the two headers in their own final positions during a settings swap.
// Only the newly built row can handle input.
func titlebarRow(c *ui.Context, p TitlebarProps) ui.Element {
	key := "titlebar"
	if p.InSettings {
		key = "settings-titlebar"
	}
	bar := ui.Row(c.Key(key)).DragWindow()
	if !testing.Testing() && !c.Preferences().ReduceMotion {
		bar.Transition(ui.ElementTransition{
			Duration: 75 * time.Millisecond, Ease: ui.CubicBezier(0.42, 0, 0.58, 1),
			Colors: true, AfterExits: true,
			Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
		})
	}
	if p.StartupReveal {
		bar.Opacity(p.RevealOpacity)
	}
	if p.OnDocumentScroll != nil {
		bar.HandleInput(p.OnDocumentScroll)
	}
	bui.Probe(bar, "titlebar")
	return bar
}

// RenderTitlebar renders the solid shell's full-width header and its menus.
func RenderTitlebar(c *ui.Context, p TitlebarProps) {
	pal := theme.Ocean()
	tb := bui.TitleBar(c)
	leftLead := float32(10)
	if bui.MacTrafficLightClear() {
		leftLead = max(80, tb.Left+12)
	} else if tb.Left > 0 {
		leftLead = max(leftLead, tb.Left+theme.Space12)
	}

	vpW, _ := c.Size()
	// Use the same progress as the dock, including when a second toggle
	// reverses it. At rest the traffic lights and toggle never move.
	reveal := p.sidebarReveal
	if p.dockLeft == 0 && p.SidebarWide {
		reveal = 1
	}
	closedW := leftLead + theme.ChromeBoxSize + theme.Space6
	dockW := max(p.dockLeft, p.SidebarWidth, closedW)
	baseLeft := closedW + (dockW-closedW)*reveal
	bar := titlebarRow(c, p).FillWidth().Height(TitlebarHeight).Shrink(0).AlignItems(ui.Center)
	p.updateSlot = planTitlebarUpdate(c, bar, p)
	availW := titlebarAvailableWidth(vpW, baseLeft, tb.Right)
	// Decide the collapsed mark at its final width so it cannot switch
	// halfway through a slide. Pins still use the current space.
	markBudget := availW
	if reveal > 0 && reveal < 1 {
		markBudget = titlebarAvailableWidth(vpW, closedW, tb.Right)
	}
	planTitlebar(c, p, markBudget)
	closedMark := p.InSettings || titlebarBrandFits(c, p)
	if markBudget != availW {
		planTitlebar(c, p, availW)
	}
	if !p.InSettings && !p.AIImmersive && p.MenuState != nil {
		p.pins = planTitlebarPins(bar, p, vpW, availW)
	}

	// The wordmark yields first. When it fits only one of the two states,
	// give its space back gradually along with the navigation buttons.
	markW := bui.AppMarkButtonWidth
	if m := p.MenuState; m != nil && m.BrandMenuAnchor.W > 0 {
		markW = m.BrandMenuAnchor.W
	}
	need := closedW + brandMarkGap + markW
	if !p.InSettings {
		need += 2*theme.HeightChrome + theme.Space2
	}
	leftW, markT := baseLeft, float32(0)
	if closedMark {
		leftW += (brandMarkGap + markW) * (1 - reveal)
		markT = 1 - reveal
	}
	if dockW >= need {
		markT += reveal
	}
	if p.AIImmersive {
		leftW = leftLead
	}
	viewportResized := false
	if m := p.MenuState; m != nil && vpW > 0 {
		if m.lastViewportW > 0 && vpW != m.lastViewportW {
			viewportResized = true
			if vpW < m.lastViewportW {
				m.revealActiveTab = true
			}
			// Request one post-layout frame so updated button anchors and centerW settle.
			c.Invalidate()
		}
		m.lastViewportW = vpW
	}

	moving := false

	bar.Children(func() {
		// 1. Left cell: traffic-light clearance, fixed sidebar toggle, brand wordmark, and Back/Forward.
		c.Key("titlebar-left")
		left := ui.Row(c).FillHeight().Shrink(0).AlignItems(ui.Center).
			Padding(0, 6, 0, leftLead).DragWindow()
		if p.AIImmersive {
			left.Width(leftW)
		} else if reveal > 0 {
			left.MinWidth(leftW)
		}
		bui.Probe(left, "titlebar-left")
		if !p.InSettings && !p.AIImmersive && p.OnSetPluginToolbarPosition != nil {
			leftDropOver := false
			if dragged, over := ui.DragOver[pluginButtonDragItem](left); over && dragged.SlotID != "" {
				leftDropOver = true
			}
			if dropped, ok := ui.Drop[pluginButtonDragItem](left); ok && dropped.SlotID != "" {
				if dropped.FromTray && p.OnReorderPluginButton != nil {
					p.OnReorderPluginButton(dropped.SlotID, "", true, true)
				}
				p.OnSetPluginToolbarPosition(model.PluginToolbarLeftRail)
			}
			if leftDropOver {
				accent := pal.Accent
				left.DrawOver(func(pt *ui.Painter, r ui.Rect) {
					bui.RecordBounds("titlebar-left", r)
					pt.Fill(ui.Rect{X: r.X + r.W - 2, Y: r.Y + 6, W: 2, H: max(r.H-12, 12)}, accent, 1)
				})
			}
		}
		left.Children(func() {
			if p.AIImmersive {
				return
			}
			renderSidebarToggleButton(c, p)

			if markT > 0 {
				mark := ui.Row(c.Key("titlebar-brand")).Shrink(0).AlignItems(ui.Center)
				if markT < 1 {
					mark.Width((markW + brandMarkGap) * markT).ClipX().Opacity(smoothStep(markT)).IgnoreInput(true)
				}
				mark.Children(func() { renderBrandMark(c, p, brandMarkGap, true) })
			} else if p.HasUpdate {
				renderHiddenMarkUpdateButton(c, p, brandMarkGap)
			}
			if reveal > 0 {
				ui.Spacer(c.Key("titlebar-left-spacer"))

				if !p.InSettings {
					nav := ui.Row(c.Key("titlebar-nav-group")).Gap(theme.Space2).AlignItems(ui.Center).Shrink(0)
					if reveal < 1 {
						nav.Width((2*theme.HeightChrome + theme.Space2) * reveal).ClipX().Opacity(smoothStep(reveal)).IgnoreInput(true)
					}
					nav.Children(func() {
						backBtn := bui.IconButton(c, icons.ArrowLeft, bui.IconButtonOptions{
							ID:          "nav-back",
							Size:        26,
							IconSize:    16,
							Tooltip:     theme.Tr("后退", "Back"),
							Shortcut:    bui.FormatShortcutDisplay("cmd-["),
							Disabled:    !p.CanBack,
							ChromeHover: true,
						})
						if backBtn.Clicked() && p.CanBack && p.OnBack != nil {
							p.OnBack()
						}
						fwdBtn := bui.IconButton(c, icons.ArrowRight, bui.IconButtonOptions{
							ID:          "nav-forward",
							Size:        26,
							IconSize:    16,
							Tooltip:     theme.Tr("前进", "Forward"),
							Shortcut:    bui.FormatShortcutDisplay("cmd-]"),
							Disabled:    !p.CanForward,
							ChromeHover: true,
						})
						if fwdBtn.Clicked() && p.CanForward && p.OnForward != nil {
							p.OnForward()
						}
					})
				}
			}
			if !p.InSettings && p.PluginToolbarPosition == model.PluginToolbarLeftRail {
				ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).Shrink(0).Children(func() {
					renderPluginTitlebarButtons(c, p, true, false, availW)
				})
			}
		})

		// 2. Center cell: settings breadcrumb, empty notebook title, single-tab breadcrumb, or multi-tab strip.
		c.Key("titlebar-tabs")
		center := ui.Row(c).Basis(0).Grow(1).Shrink(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Gap(theme.Space4).PaddingX(theme.Space4).Clip()
		bui.Probe(center, "titlebar-tabs")
		centerW := center.LayoutBounds().W
		ghostActive := handleTitlebarTabDrop(c, p, center)
		if ghostActive {
			center.Radius(theme.RadiusMD).Border(1, pal.Accent.Alpha(0.45)).Background(pal.Accent.Alpha(0.06))
		}
		if p.InSettings {
			center.DragWindow()
		}
		center.Children(func() {
			if p.InSettings {
				if p.RenderSettingsLeading != nil && modals.WithSettingsNavOpen(p.SidebarWide || p.SidebarFloating, func() bool {
					return p.RenderSettingsLeading(c)
				}) {
					return
				}
				crumb := ui.Row(c).Fill().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space4).PaddingX(theme.Space6).DragWindow()
				crumb.Children(func() {
					ui.Text(c, theme.Tr("设置", "Settings")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
					ui.Text(c, "/").FontSize(theme.FontBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
					bui.FadeText(c, localizeSettingsTabLabel(p.SettingsTabLabel)).FontSize(theme.FontBody).FontWeight(theme.WeightRegular).TextColor(pal.Text).Shrink(1).MinWidth(0)
				})
				return
			}
			if len(p.Tabs) == 0 {
				if ghostActive && p.MenuState != nil {
					renderTabGhostPill(c, p, p.MenuState)
					ui.Box(c).Grow(1).MinWidth(tabDragSpacerW).FillHeight().DragWindow()
					return
				}
				drag := ui.Row(c).Fill().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space6).PaddingX(theme.Space6).DragWindow()
				drag.Children(func() {
					if p.NotebookPath != "" {
						nbTitle := noteDisplayTitle(p.NotebookPath, true)
						renderTitlebarNotebookIcon(c, p, nbTitle, drag)
						bui.FadeText(c, nbTitle).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
					} else {
						ui.Text(c, "Block").FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					}
				})
				return
			}

			multi := len(p.Tabs) > 1
			renderTabStrip(c, p, centerW, availW, viewportResized)

			if multi {
				newTabBtn := bui.IconButton(c, icons.Plus, bui.IconButtonOptions{
					ID:          "tab-new",
					Size:        theme.ChromeBoxSize,
					IconSize:    16,
					Tooltip:     theme.Tr("新建标签页", "New tab"),
					Shortcut:    bui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewTab, "cmd-t")),
					ChromeHover: true,
				})
				if newTabBtn.Clicked() {
					if p.OnNewTab != nil {
						p.OnNewTab()
					} else if p.OnNewNote != nil {
						p.OnNewNote()
					}
				}
				renderTabListButton(c, p)
			}

			ui.Box(c).Grow(1).MinWidth(tabDragSpacerW).FillHeight().DragWindow()
		})

		p.beginTailLayout()
		pad := solidTitlebarTrailing(tb.Right)
		if p.InSettings {
			ui.Row(c).FillHeight().Shrink(0).AlignItems(ui.Center).Gap(theme.Space8).Padding(0, pad, 0, 0).Children(func() {
				if p.RenderSettingsTrailing != nil {
					p.RenderSettingsTrailing(c)
				}
				renderTitlebarUpdate(c, p)
				if !p.SidebarWide {
					closeBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
						ID:          "settings-back",
						Label:       theme.Tr("关闭设置", "Close settings"),
						Tooltip:     theme.Tr("关闭设置", "Close settings"),
						ChromeHover: true,
					})
					if closeBtn.Clicked() && p.OnCloseSettings != nil {
						p.OnCloseSettings()
					}
				}
			})
		} else if !p.AIImmersive {
			// The solid shell uses one continuous row. Only its contents
			// switch, without adding another card or covering the paper.
			tail := ui.Row(c.Key("solid-tail")).Shrink(0).FillHeight().AlignItems(ui.Center).Padding(0, pad, 0, 0)
			t, switching := p.findProgress(tail)
			moving = switching
			room := titlebarAvailableWidth(vpW, max(leftW, left.LayoutBounds().W), tb.Right)
			renderTitlebarTailStage(c, p, tail, t, availW, room)
		}
	})

	if moving {
		ui.Box(c.Key("titlebar-motion-guard")).Absolute().Left(leftLead).Right(solidTitlebarTrailing(tb.Right)).
			Top(0).Height(TitlebarHeight).Hovered()
	}
	if p.DeferMenus != nil {
		p.DeferMenus(func() { renderTitlebarMenus(c, p, availW) })
		return
	}
	renderTitlebarMenus(c, p, availW)
}

// RenderGlassSidebarHeader draws the top 52px row inside the floating glass
// sidebar slab (center-aligned at Y=34 with traffic lights and floating capsules).
func RenderGlassSidebarHeader(c *ui.Context, p TitlebarProps) ui.Element {
	tb := bui.TitleBar(c)
	leftLead := theme.Space8
	if bui.MacTrafficLightClear() {
		// Sidebar slab sits 8px inside the window shell; tb.Left is in window coordinates.
		leftLead = max(float32(72), tb.Left-theme.GlassShellPad+theme.Space4)
	} else if tb.Left > 0 {
		leftLead = max(leftLead, tb.Left-theme.GlassShellPad+theme.Space8)
	}
	actionsW := theme.GlassCapsuleBtnSize
	if !p.InSettings {
		actionsW = theme.GlassCapsuleBtnSize*3 + theme.Space2*2
	}
	markW := bui.AppMarkButtonWidth
	if p.MenuState != nil && p.MenuState.BrandMenuAnchor.W > 0 {
		markW = p.MenuState.BrandMenuAnchor.W
	}
	// Mark and icon buttons already carry internal horizontal padding, so a 2px
	// clearance keeps the logo visible whenever there is room for it.
	padR := theme.Space6
	need := leftLead + markW + theme.Space2 + actionsW + padR
	hideMark := p.SidebarWidth < need
	updateNeed := leftLead + theme.GlassCapsuleBtnSize + theme.Space2 + actionsW + padR
	showHiddenUpdate := hideMark && p.HasUpdate && p.SidebarWidth >= updateNeed
	c.Key("titlebar-left")
	hdr := ui.Row(c).FillWidth().Height(theme.GlassTitlebarHeight).Shrink(0).
		Padding(0, padR, 0, leftLead).AlignItems(ui.Center).DragWindow()
	bui.Probe(hdr, "titlebar-left")
	hdr.Children(func() {
		if !hideMark {
			renderBrandMark(c, p, 0, p.SidebarWide)
		} else if showHiddenUpdate {
			renderHiddenMarkUpdateButton(c, p, 0)
		}
		ui.Spacer(c)
		ui.Row(c.Key("sidebar-top-actions")).Gap(theme.Space2).AlignItems(ui.Center).Shrink(0).Children(func() {
			if !p.InSettings {
				searchBtn := bui.IconButton(c, icons.FindSearch, bui.IconButtonOptions{
					ID:          "search-button",
					Size:        theme.GlassCapsuleBtnSize,
					IconSize:    theme.IconChrome,
					Radius:      theme.RadiusPill,
					Tooltip:     theme.Tr("搜索", "Search"),
					Shortcut:    bui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutSearch, "cmd-k")),
					Active:      p.SearchOpen,
					ChromeHover: true,
				})
				if searchBtn.Clicked() && p.OnOpenSearch != nil {
					p.OnOpenSearch()
				}
				newBtn := bui.IconButton(c, icons.Plus, bui.IconButtonOptions{
					ID:          "new-note",
					Size:        theme.GlassCapsuleBtnSize,
					IconSize:    theme.IconChrome,
					Radius:      theme.RadiusPill,
					Tooltip:     theme.Tr("新建页面", "New page"),
					Shortcut:    bui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewNote, "cmd-n")),
					Disabled:    p.NewNoteDisabled,
					ChromeHover: true,
				})
				if newBtn.Clicked() && !p.NewNoteDisabled && p.OnNewNote != nil {
					p.OnNewNote()
				}
			}
			// Keep the outgoing arrow pointing inward until the header leaves.
			p.SidebarWide = true
			renderSidebarToggleButton(c, p)
		})
	})
	return hdr
}

func (p TitlebarProps) sidebarMoving() bool {
	if p.SidebarWide {
		return p.sidebarReveal < 1
	}
	return p.sidebarReveal > 0
}

// Keep the controls at their natural size and reveal their slot in step with
// the dock. The arrows and tabs then move continuously, including on reversal.
func renderGlassExpandSlot(c *ui.Context, p TitlebarProps, compact, brand bool) {
	update := !brand && p.HasUpdate && !compact
	width := theme.GlassCapsuleBtnSize
	if brand {
		markW := bui.AppMarkButtonWidth
		if p.MenuState != nil && p.MenuState.BrandMenuAnchor.W > 0 {
			markW = p.MenuState.BrandMenuAnchor.W
		}
		width += theme.Space2 + brandMarkGap + markW
	} else if update {
		width += theme.Space2 + brandMarkGap + theme.GlassCapsuleBtnSize
	}
	slot := ui.Row(c.Key("glass-expand-slot")).Shrink(0).Gap(theme.Space2).AlignItems(ui.Center)
	if p.sidebarMoving() {
		t := 1 - p.sidebarReveal
		slot.Width(width*t).Margin(0, -theme.Space2*p.sidebarReveal, 0, 0).
			ClipX().Opacity(smoothStep(t)).IgnoreInput(true)
	}
	slot.Children(func() {
		owner := !p.SidebarWide
		p.SidebarWide = false
		if compact {
			p.SidebarExpandCueAt = time.Time{}
		}
		renderSidebarToggleButton(c, p)
		if brand {
			renderBrandMark(c, p, brandMarkGap, owner)
		} else if update {
			renderHiddenMarkUpdateButton(c, p, brandMarkGap)
		}
	})
}

// RenderGlassTitlebarOverlay draws the Scheme C floating Liquid Glass capsules
// hovering at the top of the solid paper card (navigation capsule, tab/breadcrumb
// capsule, and right action capsule) while leaving empty space draggable.
func RenderGlassTitlebarOverlay(c *ui.Context, p TitlebarProps) {
	// AfterExits waits for the old header alone, independently of the paper
	// and sidebar transitions. The outgoing copy has no input handlers.
	// The host spans the window so the capsules keep window coordinates, but it
	// only takes the pointer over the paper column: the docked side panels
	// (sidebar on the left; AI, plugin, feedback on the right) own their
	// headers and drag the window themselves.
	dockLeft, dockRight := p.dockLeft, p.dockRight
	host := ui.Box(c.Key("glass-titlebar-host")).Absolute().Left(0).Right(0).Top(0).
		Height(theme.GlassTopOverlayClear).ZIndex(5).DragWindow().
		HitTest(func(x, _ float32, r ui.Rect) bool { return x >= r.X+dockLeft && x < r.X+r.W-dockRight })
	// The band lies over the page's top edge: a wheel there still scrolls it.
	if p.OnDocumentScroll != nil {
		host.HandleInput(p.OnDocumentScroll)
	}
	host.Children(func() {
		renderGlassTitlebarRow(c, p)
	})
}

func renderGlassTitlebarRow(c *ui.Context, p TitlebarProps) {
	pal := theme.Ocean()
	tb := bui.TitleBar(c)
	vpW, _ := c.Size()

	leftLead := theme.GlassShellPad
	if bui.MacTrafficLightClear() {
		leftLead = max(float32(76), tb.Left-theme.GlassShellPad+theme.Space8)
	} else if tb.Left > 0 {
		leftLead = max(leftLead, tb.Left-theme.GlassShellPad+theme.Space12)
	}
	collapsedLead := leftLead
	leftLead += (theme.GlassShellPad - leftLead) * p.sidebarReveal
	rightLead := theme.GlassShellPad
	if bui.WindowControlsDrawn() {
		// tb.Right is in window coordinates and this row sits inside the card,
		// GlassShellPad in: the conversion and the capsule gap cancel out.
		rightLead = tb.Right
	} else if !theme.IsMacOS() && tb.Right > 0 {
		rightLead = tb.Right + theme.Space8
	}

	leftLead += p.dockLeft
	rightLead += p.dockRight
	viewportResized := false
	if m := p.MenuState; m != nil && vpW > 0 {
		if m.lastViewportW > 0 && vpW != m.lastViewportW {
			viewportResized = true
			if vpW < m.lastViewportW {
				m.revealActiveTab = true
			}
			c.Invalidate()
		}
		m.lastViewportW = vpW
	}

	bar := titlebarRow(c, p).Absolute().Left(leftLead).Top(theme.GlassShellPad).Right(rightLead).
		Height(theme.GlassCapsuleHeight).Gap(theme.GlassShellPad).AlignItems(ui.Center)
	// The paper column fixes this row's width independently of the capsules.
	bounds := bar.LayoutBounds()
	availW := bounds.W
	if availW <= 0 && vpW > 0 {
		availW = max(vpW-leftLead-rightLead-2*theme.GlassShellPad, 1)
	}
	p.updateSlot = planTitlebarUpdate(c, bar, p)
	// Decide what fits in the expanding slot at its final width. Using the
	// moving bar's width would swap the wordmark halfway through the slide.
	moving := p.sidebarMoving()
	expandW := availW
	if moving && bounds.W > 0 {
		expandW = bounds.X + bounds.W - theme.GlassShellPad - collapsedLead
	}
	compact := isTightTitlebar(expandW)
	expandProps := p
	if moving {
		expandProps.SidebarWide = false
	}
	planTitlebar(c, expandProps, expandW)
	brand := !p.InSettings && !compact && titlebarBrandFits(c, p)
	if moving {
		planTitlebar(c, p, availW)
	}
	if !p.InSettings && !p.AIImmersive && p.MenuState != nil {
		p.pins = planTitlebarPins(bar, p, vpW, availW)
	}
	bar.Children(func() {
		// 1. Left glass capsule: expand sidebar (when collapsed) + Back/Forward nav + optional left-rail plugins.
		showExpand := p.sidebarReveal < 1 && !p.AIImmersive
		showNav := !p.InSettings && !p.AIImmersive
		leftPluginsEnabled := !p.InSettings && !p.AIImmersive && p.PluginToolbarPosition == model.PluginToolbarLeftRail
		hasLeftPlugins := false
		if leftPluginsEnabled {
			leftInline, _, _ := splitPluginTitlebarButtons(p, vpW, availW)
			hasLeftPlugins = len(leftInline) > 0
		}
		var navW float32
		if showExpand || showNav || hasLeftPlugins {
			leftCap := bui.GlassToolbarCapsuleSurface(
				ui.Row(c.Key("glass-cap-nav")).Shrink(0).PaddingX(theme.Space4).Gap(theme.Space2).AlignItems(ui.Center),
			)
			navW = leftCap.LayoutBounds().W
			if !showNav && !hasLeftPlugins && p.sidebarMoving() {
				leftCap.Opacity(smoothStep(1 - p.sidebarReveal))
			}
			if !p.InSettings && !p.AIImmersive && p.OnSetPluginToolbarPosition != nil {
				leftCapDropOver := false
				if dragged, over := ui.DragOver[pluginButtonDragItem](leftCap); over && dragged.SlotID != "" {
					leftCapDropOver = true
				}
				if dropped, ok := ui.Drop[pluginButtonDragItem](leftCap); ok && dropped.SlotID != "" {
					if dropped.FromTray && p.OnReorderPluginButton != nil {
						p.OnReorderPluginButton(dropped.SlotID, "", true, true)
					}
					p.OnSetPluginToolbarPosition(model.PluginToolbarLeftRail)
				}
				if leftCapDropOver {
					accent := pal.Accent
					leftCap.DrawOver(func(pt *ui.Painter, r ui.Rect) {
						pt.Fill(ui.Rect{X: r.X + r.W - 2, Y: r.Y + 6, W: 2, H: max(r.H-12, 12)}, accent, 1)
					})
				}
			}
			leftCap.Children(func() {
				if showExpand {
					renderGlassExpandSlot(c, p, compact, brand)
				}
				if showNav {
					backBtn := bui.IconButton(c, icons.ArrowLeft, bui.IconButtonOptions{
						ID:          "nav-back",
						Size:        theme.GlassCapsuleBtnSize,
						IconSize:    theme.IconChrome,
						Radius:      theme.RadiusPill,
						Tooltip:     theme.Tr("后退", "Back"),
						Shortcut:    bui.FormatShortcutDisplay("cmd-["),
						Disabled:    !p.CanBack,
						ChromeHover: true,
					})
					if backBtn.Clicked() && p.CanBack && p.OnBack != nil {
						p.OnBack()
					}
					fwdBtn := bui.IconButton(c, icons.ArrowRight, bui.IconButtonOptions{
						ID:          "nav-forward",
						Size:        theme.GlassCapsuleBtnSize,
						IconSize:    theme.IconChrome,
						Radius:      theme.RadiusPill,
						Tooltip:     theme.Tr("前进", "Forward"),
						Shortcut:    bui.FormatShortcutDisplay("cmd-]"),
						Disabled:    !p.CanForward,
						ChromeHover: true,
					})
					if fwdBtn.Clicked() && p.CanForward && p.OnForward != nil {
						p.OnForward()
					}
				}
				if leftPluginsEnabled {
					renderPluginTitlebarButtons(c, p, showExpand || showNav, false, availW)
				}
			})
		}

		// 2. Center glass capsule: tab strip / single note title / settings breadcrumb.
		// A zero basis gives the tab slot the room left after the fixed rails.
		// Its width stays independent of the pills it contains.
		tabSlot := ui.Row(c.Key("titlebar-tabs-slot")).Basis(0).Grow(1).Shrink(1).MinWidth(0).FillHeight().
			AlignItems(ui.Center).DragWindow()
		centerW := tabSlot.LayoutBounds().W
		ghostActive := handleTitlebarTabDrop(c, p, tabSlot)
		tabSlot.Children(func() {
			c.Key("titlebar-tabs")
			centerCap := bui.GlassToolbarCapsuleSurface(
				ui.Row(c).Shrink(1).MinWidth(0).PaddingX(theme.Space4).Gap(theme.Space2).AlignItems(ui.Center).Clip(),
			)
			if ghostActive {
				centerCap.Border(1, pal.Accent.Alpha(0.45)).Background(pal.Accent.Alpha(0.06))
			}
			bui.Probe(centerCap, "titlebar-tabs")
			centerCap.Children(func() {
				if p.InSettings {
					if p.RenderSettingsLeading != nil && modals.WithSettingsNavOpen(p.SidebarWide || p.SidebarFloating, func() bool {
						return p.RenderSettingsLeading(c)
					}) {
						return
					}
					ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space4).PaddingX(theme.Space16).DragWindow().Children(func() {
						ui.Text(c, theme.Tr("设置", "Settings")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
						ui.Text(c, "/").FontSize(theme.FontBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
						bui.FadeText(c, localizeSettingsTabLabel(p.SettingsTabLabel)).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(1).MinWidth(0)
					})
					return
				}
				if len(p.Tabs) == 0 {
					if ghostActive && p.MenuState != nil {
						renderTabGhostPill(c, p, p.MenuState)
						return
					}
					drag := ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space6).PaddingX(theme.Space8).DragWindow()
					drag.Children(func() {
						if p.NotebookPath != "" {
							nbTitle := noteDisplayTitle(p.NotebookPath, true)
							renderTitlebarNotebookIcon(c, p, nbTitle, drag)
							bui.FadeText(c, nbTitle).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Text).Shrink(1).MinWidth(0)
						} else {
							ui.Text(c, "Block").FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Text).SingleLine()
						}
					})
					return
				}

				multi := len(p.Tabs) > 1
				renderTabStrip(c, p, centerW, availW, viewportResized)
				// Once the pills fit again the leaving list button hands its room
				// back to them, instead of pushing the capsule out and in.
				if m := p.MenuState; multi && m != nil && m.tabListT > 0 && !m.tabsOverflow && m.tabsFitW > 0 {
					centerCap.MaxWidth(m.tabsFitW)
				}

				if multi {
					newTabBtn := bui.IconButton(c, icons.Plus, bui.IconButtonOptions{
						ID:          "tab-new",
						Size:        theme.GlassCapsuleBtnSize,
						IconSize:    theme.IconAction,
						Radius:      theme.RadiusPill,
						Tooltip:     theme.Tr("新建标签页", "New tab"),
						Shortcut:    bui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutNewTab, "cmd-t")),
						ChromeHover: true,
					})
					if newTabBtn.Clicked() {
						if p.OnNewTab != nil {
							p.OnNewTab()
						} else if p.OnNewNote != nil {
							p.OnNewNote()
						}
					}
					renderTabListButton(c, p)
				}
			})
		})

		p.beginTailLayout()
		// 3. Right glass capsule: settings trailing controls or workspace actions.
		if p.InSettings {
			if glassTitlebarHasRightCapsule(p) {
				capSurface := bui.GlassToolbarCapsuleSurface
				if p.SettingsTrailingIsField {
					capSurface = bui.GlassToolbarFieldCapsuleSurface
				}
				pad := theme.Space12
				if p.RenderSettingsTrailing == nil && p.SidebarWide {
					pad *= min(1, p.updateSlot.shown/theme.GlassCapsuleBtnSize)
				}
				if p.SettingsStoreDetail {
					// The detail action owns its padding so the capsule edges are clickable.
					pad = 0
				}
				rightCap := capSurface(
					ui.Row(c.Key("glass-cap-settings-tail")).Shrink(0).PaddingX(pad).Gap(theme.Space6).AlignItems(ui.Center),
				)
				rightCap.Children(func() {
					if p.RenderSettingsTrailing != nil {
						p.RenderSettingsTrailing(c)
					}
					renderTitlebarUpdate(c, p)
					if !p.SidebarWide {
						closeBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
							ID:          "settings-back",
							Size:        theme.GlassCapsuleBtnSize,
							Radius:      theme.RadiusPill,
							Label:       theme.Tr("关闭设置", "Close settings"),
							Tooltip:     theme.Tr("关闭设置", "Close settings"),
							ChromeHover: true,
						})
						if closeBtn.Clicked() && p.OnCloseSettings != nil {
							p.OnCloseSettings()
						}
					}
				})
			}
		} else if glassTitlebarHasRightCapsule(p) {
			rightCap := ui.Row(c.Key("glass-cap-tail")).Shrink(0).Height(theme.GlassCapsuleHeight)
			bui.Probe(rightCap, "glass-cap-tail")
			findT, switching := p.findProgress(rightCap)
			moving = moving || switching
			// Keep the tab strip in place while the live controls move into the drawer header.
			if m := p.MenuState; m != nil {
				if b := rightCap.Bounds(); b.W > 0 {
					m.drawerCapsule = b
				}
				// Keep animation state on the persistent capsule so a second click can reverse it.
				target, motion := float32(0), bui.TreeDrawerClose
				if m.ToolDrawerOpen {
					target, motion = 1, bui.TreeDrawerOpen
				}
				m.drawerProgress = target
				if !c.Preferences().ReduceMotion {
					m.drawerProgress = min(1, max(0, rightCap.AnimateTo("tool-drawer", target, motion)))
				}
				m.drawerExpanded = !p.findOpen && m.drawerCapsule.W > 0 && (m.ToolDrawerOpen || m.drawerProgress > 0 && !m.anyOpen())
				if m.drawerExpanded {
					w := m.drawerHeaderW
					if w <= 0 {
						w = m.drawerCapsule.W
					}
					rightCap.Width(w)
					return
				}
				m.drawerHeaderW = 0
			}
			bui.GlassToolbarCapsuleSurface(rightCap.PaddingX(theme.Space4).AlignItems(ui.Center))
			room := availW - navW - 2*theme.GlassShellPad - 2*theme.Space4
			renderTitlebarTailStage(c, p, rightCap, findT, availW, room)
		}
	})

	// A stationary pointer must not warm-trigger tooltips as buttons pass
	// underneath. Shield pointer hits only, keeping the find field focused.
	if moving {
		ui.Box(c.Key("titlebar-motion-guard")).Absolute().Left(leftLead).Right(rightLead).
			Top(theme.GlassShellPad).Height(theme.GlassCapsuleHeight).ZIndex(6).Hovered()
	}

	if p.DeferMenus != nil {
		p.DeferMenus(func() { renderTitlebarMenus(c, p, availW) })
		return
	}
	renderTitlebarMenus(c, p, availW)
}

func glassTitlebarHasRightCapsule(p TitlebarProps) bool {
	if p.InSettings {
		return p.RenderSettingsTrailing != nil || !p.SidebarWide || p.updateSlot.shown > 0 || showTitlebarUpdate(p.Update.Status)
	}
	return !p.AIImmersive
}

func renderSourceStatusText(c *ui.Context, p TitlebarProps, isError bool) {
	status := p.SourceStatus
	pal := theme.Ocean()
	col := pal.TextSecondary
	if isError {
		col = pal.Danger
	}
	txt := ui.Text(c, status).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(col).MaxWidth(140).SingleLine().Ellipsis("…")
	if theme.GlassShellEnabled() {
		txt.PaddingX(theme.Space6)
	}
	p.revealFileTool(txt)
	if isError {
		bui.RichTooltip(c, txt, bui.TooltipSpec{
			Danger:    true,
			Placement: bui.TooltipBelow,
			Rows: []bui.TooltipRow{
				{Trigger: theme.Tr("保存失败", "Save failed"), TriggerTone: bui.TooltipToneDanger},
				{Detail: status},
			},
		})
	}
}

func renderNonNoteTitlebarChrome(c *ui.Context, p TitlebarProps, surface TitlebarSurfaceKind, availW float32) bool {
	vpW, _ := c.Size()
	isReadOnlyHint := p.SourceStatus == theme.Tr("只读预览", "Read-only")
	isSaveError := p.SourceStatus != "" && !isReadOnlyHint
	showStatus := isSaveError || (p.SourceStatus != "" && (vpW <= 0 || (vpW >= 860 && (availW <= 0 || availW >= 620))))
	rendered := false
	switch surface {
	case SurfaceSVG, SurfaceHTML:
		if showStatus {
			renderSourceStatusText(c, p, isSaveError)
			rendered = true
		}
		if renderOpenInBrowserButton(c, p, availW) {
			rendered = true
		}
		if surface == SurfaceSVG || p.HTMLHasSource {
			mode, source, selectSource := "svg-mode", p.SVGShowSource, p.OnSelectSVGSource
			if surface == SurfaceHTML {
				mode, source, selectSource = "html-mode", p.HTMLShowSource, p.OnSelectHTMLSource
			}
			renderFileMode(c, p, mode, source, selectSource, theme.Tr("预览", "Preview"), theme.Tr("源码", "Source"))
			rendered = true
		}
	case SurfaceMediaPreview:
		if renderOpenExternalButton(c, p, availW) {
			rendered = true
		}
	case SurfaceCode:
		if p.onSelectFileSource != nil {
			renderFileMode(c, p, "file-view-mode", !p.filePreview, p.onSelectFileSource, p.filePreviewLabel, theme.Tr("原文", "Source"))
			rendered = true
		}
		if showStatus {
			renderSourceStatusText(c, p, isSaveError)
			rendered = true
		}
	}
	return rendered
}

func renderFileMode(c *ui.Context, p TitlebarProps, mode string, source bool, selectSource func(bool), previewLabel, sourceLabel string) {
	idx := 0
	if source {
		idx = 1
	}
	segment := ui.Row(c.Key("file-mode")).Shrink(0)
	p.revealFileTool(segment)
	segment.Children(func() {
		if bui.SegmentedControlWithOptions(c, mode, &idx, []bui.SegmentOption{
			{ID: mode + "-preview", Label: previewLabel},
			{ID: mode + "-source", Label: sourceLabel},
		}, bui.SegmentedControlOptions{InCapsule: true}) && selectSource != nil {
			selectSource(idx == 1)
		}
	})
}

func renderOpenExternalButton(c *ui.Context, p TitlebarProps, availW float32) bool {
	vpW, _ := c.Size()
	if isNarrowTitlebar(vpW, availW) {
		return false
	}
	opts := bui.IconButtonOptions{
		ID:          "media-open-external",
		Tooltip:     theme.Tr("用默认应用打开", "Open in default app"),
		ChromeHover: true,
	}
	if theme.GlassShellEnabled() {
		opts.Size = theme.GlassCapsuleBtnSize
		opts.Radius = theme.RadiusPill
	}
	openBtn := bui.IconButton(c, icons.LinkOpen, opts)
	p.revealFileTool(openBtn)
	if openBtn.Clicked() && p.OnOpenExternal != nil {
		p.OnOpenExternal()
	}
	return true
}

func renderOpenInBrowserButton(c *ui.Context, p TitlebarProps, availW float32) bool {
	vpW, _ := c.Size()
	if isNarrowTitlebar(vpW, availW) {
		return false
	}
	opts := bui.IconButtonOptions{
		ID:          "html-browser",
		Tooltip:     theme.Tr("在浏览器中打开", "Open in browser"),
		ChromeHover: true,
	}
	if theme.GlassShellEnabled() {
		opts.Size = theme.GlassCapsuleBtnSize
		opts.Radius = theme.RadiusPill
	}
	openBtn := bui.IconButton(c, icons.LinkOpen, opts)
	p.revealFileTool(openBtn)
	if openBtn.Clicked() && p.OnOpenInBrowser != nil {
		p.OnOpenInBrowser()
	}
	return true
}

func renderSourceWrapButton(c *ui.Context, p TitlebarProps, availW float32) bool {
	if p.filePreview {
		return false
	}
	vpW, _ := c.Size()
	if isNarrowTitlebar(vpW, availW) {
		return false
	}
	def, _ := plugins.BuiltinTitlebarSlotDef(plugins.TitlebarSlotWrap)
	opts := bui.IconButtonOptions{
		ID:          "tb-source-wrap",
		Tooltip:     def.UIText(),
		ChromeHover: true,
		Active:      p.SourceWrap,
	}
	if theme.GlassShellEnabled() {
		opts.Size = theme.GlassCapsuleBtnSize
		opts.Radius = theme.RadiusPill
	}
	btn := bui.IconButton(c, def.Icon, opts)
	p.revealFileTool(btn)
	if btn.Clicked() && p.OnToggleSourceWrap != nil {
		p.OnToggleSourceWrap()
	}
	return true
}

func renderZoomCluster(c *ui.Context, id string, p TitlebarProps, availW float32) bool {
	if isTightTitlebar(availW) {
		return false
	}
	pal := theme.Ocean()
	glassMode := theme.GlassShellEnabled()
	c.Key(id)
	cluster := ui.Row(c).AlignItems(ui.Center).Gap(theme.Space2)
	if glassMode {
		cluster.Height(theme.GlassCapsuleBtnSize)
	} else {
		cluster.Height(theme.HeightCompact).PaddingX(theme.Space4).
			Radius(theme.RadiusMD).Background(pal.Card).Border(1, pal.BtnBorder)
	}
	bui.Probe(cluster, id)
	cluster.Children(func() {
		for _, part := range plugins.TitlebarSlotControls(plugins.TitlebarSlotZoom) {
			tip := part.UIText()
			switch part.ID {
			case "out":
				outOpts := bui.IconButtonOptions{
					ID:       id + "-out",
					Size:     theme.HeightMicro,
					IconSize: theme.IconInline,
					Tooltip:  tip,
					Shortcut: bui.FormatShortcutDisplay(part.Shortcut),
				}
				if glassMode {
					outOpts.Size = theme.GlassCapsuleBtnSize
					outOpts.Radius = theme.RadiusPill
					outOpts.ChromeHover = true
				}
				outBtn := bui.IconButton(c, part.Icon, outOpts)
				p.revealFileTool(outBtn)
				if outBtn.Clicked() && p.OnPreviewZoomStep != nil {
					p.OnPreviewZoomStep(1.0 / 1.2)
				}
			case "pct":
				pct := p.PreviewZoomPct
				if pct == "" {
					pct = tip
				}
				c.Key(id + "-pct")
				pctBtn := ui.ButtonBase(c).Height(theme.HeightMicro).PaddingX(theme.Space6).Center().Radius(theme.RadiusXS).Cursor(ui.CursorPointer).Label(pct)
				if glassMode {
					pctBtn.Height(theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill)
					bui.GlassBareControlSurface(pctBtn, pctBtn.Hovered(), pctBtn.Pressed(), false, true)
					bui.TactileButton(pctBtn, pctBtn.Hovered(), pctBtn.Pressed(), false)
				} else if pctBtn.Hovered() {
					pctBtn.Background(pal.Hover)
				}
				pctBtn.Children(func() {
					if glassMode {
						bui.ApplyUIFontFeatures(
							ui.Text(c, pct).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine(),
							"tnum",
						)
					} else {
						ui.Text(c, pct).FontSize(theme.FontBody).TextColor(pal.Text).SingleLine()
					}
				})
				bui.Probe(pctBtn, id+"-pct")
				p.revealFileTool(pctBtn)
				if pctBtn.Clicked() && p.OnPreviewActual != nil {
					p.OnPreviewActual()
				}
			case "in":
				inOpts := bui.IconButtonOptions{
					ID:       id + "-in",
					Size:     theme.HeightMicro,
					IconSize: theme.IconInline,
					Tooltip:  tip,
					Shortcut: bui.FormatShortcutDisplay(part.Shortcut),
				}
				if glassMode {
					inOpts.Size = theme.GlassCapsuleBtnSize
					inOpts.Radius = theme.RadiusPill
					inOpts.ChromeHover = true
				}
				inBtn := bui.IconButton(c, part.Icon, inOpts)
				p.revealFileTool(inBtn)
				if inBtn.Clicked() && p.OnPreviewZoomStep != nil {
					p.OnPreviewZoomStep(1.2)
				}
			case "fit":
				fitOpts := bui.IconButtonOptions{
					ID:       id + "-fit",
					Size:     theme.HeightMicro,
					IconSize: theme.IconInline,
					Tooltip:  tip,
					Active:   p.PreviewZoomFit,
				}
				if glassMode {
					fitOpts.Size = theme.GlassCapsuleBtnSize
					fitOpts.Radius = theme.RadiusPill
					fitOpts.ChromeHover = true
				}
				fitBtn := bui.IconButton(c, part.Icon, fitOpts)
				p.revealFileTool(fitBtn)
				if fitBtn.Clicked() && p.OnPreviewFit != nil {
					p.OnPreviewFit()
				}
			}
		}
	})
	return true
}

func revealFileLabel() string {
	if theme.IsMacOS() {
		return theme.Tr("在访达中显示", "Reveal in Finder")
	}
	return theme.Tr("在文件管理器中显示", "Show in File Manager")
}

func resolveTitlebarSurface(p TitlebarProps) TitlebarSurfaceKind {
	if len(p.Tabs) == 0 {
		return SurfaceEmpty
	}
	if p.ActiveSurface == SurfaceEmpty {
		return SurfaceNote
	}
	return p.ActiveSurface
}

func resolvePageMenuStats(p TitlebarProps, surface TitlebarSurfaceKind) []PageMenuStat {
	if surface == SurfaceNote {
		if p.NoteStats == nil {
			return nil
		}
		characters, blocks := p.NoteStats()
		return []PageMenuStat{
			{ID: "page-stat-characters", Label: theme.Tr("字符数", "Characters"), Value: strconv.Itoa(characters)},
			{ID: "page-stat-blocks", Label: theme.Tr("内容块", "Blocks"), Value: strconv.Itoa(blocks)},
		}
	}
	if p.PageStats == nil {
		return nil
	}
	return p.PageStats()
}

// placeBelowTitlebarAnchor positions a menu below a titlebar button, expanding
// the vertical anchor to the glass capsule rim when the button sits inside one.
func placeBelowTitlebarAnchor(anchor ui.Rect, inGlassCapsule bool) bui.PlacementSpec {
	spec := bui.PlaceBelow(anchor)
	if inGlassCapsule {
		spec = spec.InGlassCapsule()
	}
	return spec
}

func renderTitlebarMenus(c *ui.Context, props TitlebarProps, availW float32) {
	// Check at flush time: the sidebar can open a titlebar menu later in
	// the same frame. Only a live overlay needs to capture the full props.
	m := props.MenuState
	hasMenu := m != nil && (m.anyOpen() || (m.drawerExpanded && m.drawerProgress > 0))
	if !props.InSettings && !hasMenu {
		return
	}
	p := props
	vpW, vpH := c.Size()

	ui.Overlay(c, func() {
		if p.InSettings && p.RenderSettingsOverlays != nil {
			p.RenderSettingsOverlays(c)
		}
		if p.MenuState == nil {
			return
		}
		if !p.MenuState.anyOpen() {
			// Finish closing without a backdrop or keyboard capture.
			if theme.GlassShellEnabled() && glassTitlebarHasRightCapsule(p) && !p.InSettings && p.MenuState.drawerExpanded && p.MenuState.drawerProgress > 0 {
				bui.WithMenuScale(1, func() { renderToolDrawer(c, p, availW) })
			}
			return
		}
		if p.InSettings && (p.MenuState.ToolDrawerOpen || p.MenuState.PluginCtxOpen || p.MenuState.PageMenuOpen || p.MenuState.TabMenuOpen || p.MenuState.ExtPathMenuOpen || p.MenuState.TabListOpen) {
			p.MenuState.Close()
			return
		}
		scrim := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if p.MenuState.ToolDrawerOpen {
			bui.WithMenuScale(1, func() { renderToolDrawer(c, p, availW) })
			return
		}
		if p.MenuState.BrandMenuOpen {
			renderBrandMenu(c, p, scrim)
			return
		}
		if p.MenuState.PluginCtxOpen {
			renderPluginContextMenu(c, p, scrim, availW)
			return
		}
		if p.MenuState.PageMenuOpen {
			surface := resolveTitlebarSurface(p)
			_, tray, pinnedSet := splitPluginTitlebarButtons(p, vpW, availW)
			if surface == SurfaceEmpty && len(tray) == 0 {
				p.MenuState.Close()
				return
			}
			menuW := min(float32(244), max(vpW-16, 1))
			var stats []PageMenuStat
			var items []bui.MenuItemSpec
			var legacyProbeIDs map[string]string
			if surface != SurfaceEmpty {
				stats = resolvePageMenuStats(p, surface)
				items, legacyProbeIDs = buildPageMenuItems(p, surface, vpW, availW)
			}
			navItems := make([]bui.MenuItemSpec, 0, len(items)+len(tray))
			navItems = append(navItems, items...)
			trayStartIdx := len(navItems)
			for _, raw := range tray {
				b := raw
				slotID := pluginButtonSlotID(b)
				navItems = append(navItems, bui.MenuItemSpec{
					ID:      "titlebar-plugin-menu:" + slotID,
					Label:   pluginButtonLabel(b),
					Checked: b.Active,
					OnClick: func() {
						if b.Panel == "" {
							p.MenuState.CloseAndRestoreFocus(c)
						} else {
							p.MenuState.Close()
						}
						if p.OnPluginButton != nil {
							p.OnPluginButton(b)
						}
					},
				})
			}

			hasAbove := len(stats) > 0 || len(items) > 0
			estH := bui.EstimateMenuHeight(items)
			if len(stats) > 0 {
				estH += float32(len(stats))*bui.MenuRowHeight() + 7 + float32(len(stats)+1)*theme.MenuGap
			}
			traySectionH := float32(0)
			if len(tray) > 0 {
				visibleTrayRows := min(len(tray), 5)
				traySectionH = theme.LineSmall + theme.Space6 + float32(visibleTrayRows)*theme.MenuItemHeight + float32(max(visibleTrayRows-1, 0))*theme.MenuGap + theme.MenuGap
				if hasAbove {
					traySectionH += 7 + theme.MenuGap
				}
				estH += traySectionH
			}
			anchor := p.MenuState.PageMenuAnchor
			if anchor.W <= 0 {
				anchor = ui.Rect{X: vpW - 40 - p.dockRight, Y: 6, W: theme.ChromeBoxSize, H: theme.ChromeBoxSize}
			}
			spec := placeBelowTitlebarAnchor(anchor, true).WithAlignX(bui.AlignX{Kind: bui.AlignRight})
			bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
				ID:           "page-more-menu",
				Spec:         spec,
				Width:        menuW,
				EstHeight:    estH,
				MaxHeightCap: 460,
				AutoFocus:    true,
				Inline:       true,
				OnClose:      func() { p.MenuState.CloseAndRestoreFocus(c) },
			}, func(card ui.Element, layout bui.FloatingMenuLayout) {
				navigateTitlebarMenu(c, card, navItems, p.MenuState)
				if len(tray) > 0 && card.OverlayShortcut(0, ui.KeyP) && !c.ShortcutRepeated() && p.OnTogglePinPlugin != nil {
					targetSlot := ""
					if idx := p.MenuState.MenuCursor - trayStartIdx; idx >= 0 && idx < len(tray) {
						targetSlot = pluginButtonSlotID(tray[idx])
					} else if p.MenuState.HoverPluginSlotID != "" {
						for _, b := range tray {
							if pluginButtonSlotID(b) == p.MenuState.HoverPluginSlotID {
								targetSlot = p.MenuState.HoverPluginSlotID
								break
							}
						}
					}
					if targetSlot != "" {
						p.OnTogglePinPlugin(targetSlot)
					}
				}
				topScrollMaxH := layout.InnerMaxHeight
				if traySectionH > 0 {
					topScrollMaxH = max(layout.InnerMaxHeight-traySectionH, theme.MenuItemHeight*2)
				}
				card.Children(func() {
					if hasAbove {
						bui.Scroll(c).FillWidth().MaxHeight(topScrollMaxH).Children(func() {
							ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
								if len(stats) > 0 {
									for _, st := range stats {
										renderPageStat(c, st)
									}
									bui.MenuRow(c, bui.MenuItemSpec{Separator: true}, false)
								}
								for i, it := range items {
									row := bui.MenuRow(c, it, i == p.MenuState.MenuCursor)
									if i == p.MenuState.MenuCursor && p.MenuState.MenuRevealCursor {
										bui.RevealActiveItem(row)
									}
									if bui.IsProbeEnabled() && legacyProbeIDs[it.ID] != "" {
										id, legacyID := it.ID, legacyProbeIDs[it.ID]
										row.DrawOver(func(_ *ui.Painter, r ui.Rect) {
											bui.RecordBounds(id, r)
											bui.RecordBounds(legacyID, r)
										})
									}
								}
							})
						})
					}
					if len(tray) > 0 {
						renderPageMoreExtensionsSection(c, p, tray, pinnedSet, navItems, trayStartIdx, hasAbove, availW)
					}
				})
				p.MenuState.closeOnOutsidePress(card)
			})
			return
		}

		if p.MenuState.TabMenuOpen {
			items := buildTabContextItems(p)
			if len(items) == 0 {
				p.MenuState.Close()
				return
			}
			menuW := min(float32(204), max(vpW-16, 1))
			estH := bui.EstimateMenuHeight(items)
			spec := bui.PlaceAtPoint(p.MenuState.TabMenuX, p.MenuState.TabMenuY)
			bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
				ID:        "tab-context-menu",
				Spec:      spec,
				Width:     menuW,
				EstHeight: estH,
				AutoFocus: true,
				Inline:    true,
				OnClose:   func() { p.MenuState.CloseAndRestoreFocus(c) },
			}, func(card ui.Element, layout bui.FloatingMenuLayout) {
				navigateTitlebarMenu(c, card, items, p.MenuState)
				card.Children(func() {
					bui.Scroll(c).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
						ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
							for i, it := range items {
								row := bui.MenuRow(c, it, i == p.MenuState.MenuCursor)
								if i == p.MenuState.MenuCursor && p.MenuState.MenuRevealCursor {
									bui.RevealActiveItem(row)
								}
							}
						})
					})
				})
				p.MenuState.closeOnOutsidePress(card)
			})
			return
		}

		if p.MenuState.ExtPathMenuOpen {
			renderExtPathMenu(c, p, scrim, vpW, vpH)
			return
		}
		if p.MenuState.TabListOpen {
			renderTabListMenu(c, p, scrim, vpW, vpH)
			return
		}
	})
	if p.MenuState != nil && p.MenuState.anyOpen() {
		bui.ReserveMenuNavKeys(c)
		c.Shortcut(0, ui.KeyTab)
		c.Shortcut(ui.Shift, ui.KeyTab)
		if p.MenuState.PageMenuOpen || p.MenuState.ToolDrawerOpen {
			c.Shortcut(0, ui.KeyP)
		}
	}
}

func renderExtPathMenu(c *ui.Context, p TitlebarProps, scrim ui.Element, vpW, vpH float32) {
	absPath := p.MenuState.ExtPathMenuPath
	if absPath == "" || absPath != p.ActiveTab || !isExternalFile(absPath, p.NotebookPath) {
		p.MenuState.Close()
		return
	}
	pal := theme.Ocean()
	displayPath := theme.DisplayFolderPath(absPath)
	copyIcon := icons.Copy
	revealIcon := icons.FolderReveal
	items := []bui.MenuItemSpec{
		{
			ID:    "ext-path-copy",
			Icon:  &copyIcon,
			Label: theme.Tr("复制路径", "Copy path"),
			OnClick: func() {
				c.Services().WriteClipboard(absPath)
				if p.OnCopyPath != nil {
					p.OnCopyPath(absPath)
				}
				p.MenuState.Close()
			},
		},
		{
			ID:       "ext-path-reveal",
			Icon:     &revealIcon,
			Label:    revealFileLabel(),
			Disabled: p.OnRevealPath == nil,
			OnClick: func() {
				if p.OnRevealPath != nil {
					p.OnRevealPath(absPath)
				}
				p.MenuState.Close()
			},
		},
	}

	menuW := min(float32(320), max(vpW-16, 1))
	estH := bui.EstimateMenuHeight(items) + 44
	anchor := p.MenuState.ExtPathMenuAnchor
	if anchor.W <= 0 {
		anchor = ui.Rect{X: vpW * 0.5, Y: theme.TitleBarHeight, W: 22, H: 22}
	}
	spec := placeBelowTitlebarAnchor(anchor, true)
	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID:           "ext-path-menu",
		Spec:         spec,
		Width:        menuW,
		EstHeight:    estH,
		MaxHeightCap: 304,
		AutoFocus:    true,
		Inline:       true,
		OnClose:      func() { p.MenuState.CloseAndRestoreFocus(c) },
	}, func(card ui.Element, _ bui.FloatingMenuLayout) {
		navigateTitlebarMenu(c, card, items, p.MenuState)
		card.Children(func() {
			ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
				ui.Box(c).FillWidth().Padding(theme.Space6, theme.Space10, theme.Space6, theme.Space10).Children(func() {
					ui.Text(c, displayPath).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).Wrap()
				})
				bui.MenuRow(c, bui.MenuItemSpec{Separator: true}, false)
				for i, it := range items {
					row := bui.MenuRow(c, it, i == p.MenuState.MenuCursor)
					if i == p.MenuState.MenuCursor && p.MenuState.MenuRevealCursor {
						bui.RevealActiveItem(row)
					}
				}
			})
		})
		p.MenuState.closeOnOutsidePress(card)
	})
}

func renderPageStat(c *ui.Context, st PageMenuStat) {
	pal := theme.Ocean()
	row := ui.Row(c.Key(st.ID)).FillWidth().Height(theme.MenuItemHeight).PaddingX(theme.Space10).Gap(theme.Space8).AlignItems(ui.Center)
	bui.Probe(row, st.ID)
	row.Children(func() {
		bui.FadeText(c, st.Label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.TextSecondary).Grow(1).MinWidth(36)
		var badges []string
		for _, b := range st.Badges {
			if b != "" {
				badges = append(badges, b)
			}
		}
		if len(badges) > 0 {
			ui.Row(c).Gap(theme.Space4).Shrink(1).MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				for _, b := range badges {
					bui.MetaBadge(c, b)
				}
			})
			return
		}
		ui.Text(c, st.Value).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
}

// buildPageMenuItems builds the titlebar "more" menu tailored to the active surface.
// It also returns any legacy smoke-probe aliases for collision-free plugin item IDs.
func buildPageMenuItems(p TitlebarProps, surface TitlebarSurfaceKind, vpW, availW float32) ([]bui.MenuItemSpec, map[string]string) {
	icHist := icons.History
	icImg := icons.Image
	icCopy := icons.Copy
	icCode := icons.Code
	icFormat := icons.Sparkles
	icOpen := icons.LinkOpen
	icReveal := icons.FolderReveal
	icWrap := icons.Wrap
	icSend := icons.Send
	icZoomIn := icons.TbPlus
	icZoomOut := icons.TbMinus
	icZoomReset := icons.TbReset
	narrow := isNarrowTitlebar(vpW, availW)
	tight := isTightTitlebar(availW)
	var legacyProbeIDs map[string]string
	item := func(id, label, shortcut string, ic *icons.Icon, fn func()) bui.MenuItemSpec {
		return bui.MenuItemSpec{ID: id, Label: label, Shortcut: shortcut, Icon: ic, OnClick: func() {
			p.MenuState.Close()
			if fn != nil {
				fn()
			}
		}}
	}

	appendSep := func(items []bui.MenuItemSpec) []bui.MenuItemSpec {
		if len(items) > 0 && !items[len(items)-1].Separator {
			items = append(items, bui.MenuItemSpec{Separator: true})
		}
		return items
	}

	// Plugin page_menu items apply to every surface (notes, code, images…),
	// deduplicated against visible plugin titlebar buttons from the same plugin.
	isDuplicateOfPluginButton := func(pm plugins.ResolvedMenuItem) bool {
		for _, b := range p.PluginButtons {
			if b.PluginID != pm.PluginID {
				continue
			}
			if pm.Command != "" && b.Command != "" && pm.Command == b.Command {
				return true
			}
		}
		return false
	}
	appendPluginPageItems := func(items []bui.MenuItemSpec) []bui.MenuItemSpec {
		if len(p.PluginPageMenu) == 0 {
			return items
		}
		filtered := make([]plugins.ResolvedMenuItem, 0, len(p.PluginPageMenu))
		for _, pm := range p.PluginPageMenu {
			if !isDuplicateOfPluginButton(pm) {
				filtered = append(filtered, pm)
			}
		}
		if len(filtered) == 0 {
			return items
		}
		items = appendSep(items)
		if legacyProbeIDs == nil {
			legacyProbeIDs = make(map[string]string, len(filtered))
		}
		var group []bui.MenuItemSpec
		for _, pm := range filtered {
			pmItem := pm
			id := "page-plugin:" + pmItem.PluginID + "/" + pmItem.ID
			legacyProbeIDs[id] = "page-plugin-" + pmItem.PluginID + "-" + pmItem.ID
			spec := item(id, pmItem.Title, "", nil, func() {
				if p.OnPluginMenuItem != nil {
					p.OnPluginMenuItem(pmItem)
				}
			})
			if len(pmItem.Icon.StrokePaths) > 0 {
				icSpec := pmItem.Icon
				spec.CustomIcon = func(c *ui.Context, size float32, colors theme.IconColors) {
					pluginui.DrawDuoSpec(c, icSpec, size, colors)
				}
			}
			group = append(group, spec)
		}
		return append(items, bui.PluginMenuGroup(group, &p.MenuState.PluginMenuExpanded)...)
	}

	if surface == SurfaceNote {
		var items []bui.MenuItemSpec
		if narrow && p.AnnotHasAny {
			enabled := p.AnnotDrafts > 0 && !p.AnnotGenerating && p.OnSendAnnotations != nil
			sendLabel := theme.Tr("统一发送批注", "Send all annotations")
			sendHint := ""
			if p.AnnotGenerating {
				sendLabel = theme.Tr("批注生成中…", "Generating annotations…")
			} else if p.AnnotDrafts > 0 {
				sendHint = strconv.Itoa(p.AnnotDrafts)
			}
			items = append(items,
				bui.MenuItemSpec{
					ID:       "page-annotations-send-all",
					Label:    sendLabel,
					Hint:     sendHint,
					Icon:     &icSend,
					Disabled: !enabled,
					OnClick: func() {
						p.MenuState.Close()
						if p.OnSendAnnotations != nil {
							p.OnSendAnnotations()
						}
					},
				},
				bui.MenuItemSpec{Separator: true},
			)
		}
		items = append(items,
			item("page-history", theme.Tr("页面历史…", "Page history…"), "", &icHist, p.OnOpenHistory),
			item("page-export-image", theme.Tr("生成图片…", "Export as image…"), bui.FormatShortcutDisplay(nonEmptyOr(p.ShortcutExport, "cmd-shift-e")), &icImg, p.OnOpenExport),
			item("page-copy-md", theme.Tr("复制笔记", "Copy note"), "", &icCopy, p.OnCopyMarkdown),
		)
		if p.OnToggleNoteSource != nil {
			srcLabel := theme.Tr("查看源码", "View source")
			if p.NoteSourceView {
				srcLabel = theme.Tr("返回编辑", "Back to editor")
			}
			items = append(items, item("page-view-source", srcLabel, "", &icCode, p.OnToggleNoteSource))
		}
		items = appendPluginPageItems(items)
		items = append(items,
			bui.MenuItemSpec{Separator: true},
			item("page-reveal", revealFileLabel(), "", &icReveal, func() {
				if p.OnRevealPath != nil {
					p.OnRevealPath(p.ActiveTab)
				}
			}),
		)
		return items, legacyProbeIDs
	}

	var items []bui.MenuItemSpec
	appendZoomItems := func() {
		if !tight {
			return
		}
		items = append(items,
			item("page-zoom-in", theme.Tr("放大", "Zoom in"), bui.FormatShortcutDisplay("cmd-="), &icZoomIn, func() {
				if p.OnPreviewZoomStep != nil {
					p.OnPreviewZoomStep(1.2)
				}
			}),
			item("page-zoom-out", theme.Tr("缩小", "Zoom out"), bui.FormatShortcutDisplay("cmd--"), &icZoomOut, func() {
				if p.OnPreviewZoomStep != nil {
					p.OnPreviewZoomStep(1.0 / 1.2)
				}
			}),
			bui.MenuItemSpec{
				ID:       "page-zoom-actual",
				Label:    theme.Tr("实际大小", "Actual size"),
				Hint:     "100%",
				Shortcut: bui.FormatShortcutDisplay("cmd-0"),
				Icon:     &icZoomReset,
				OnClick: func() {
					p.MenuState.Close()
					if p.OnPreviewActual != nil {
						p.OnPreviewActual()
					}
				},
			},
			bui.MenuItemSpec{
				ID:      "page-zoom-fit",
				Label:   theme.Tr("适应窗口", "Fit to window"),
				Hint:    nonEmptyOr(p.PreviewZoomPct, "100%"),
				Checked: p.PreviewZoomFit,
				OnClick: func() {
					p.MenuState.Close()
					if p.OnPreviewFit != nil {
						p.OnPreviewFit()
					}
				},
			},
			bui.MenuItemSpec{Separator: true},
		)
	}
	switch surface {
	case SurfaceCode, SurfaceHTML, SurfaceSVG:
		if surface == SurfaceSVG && !p.SVGShowSource {
			appendZoomItems()
		}
		if narrow && !p.filePreview && (surface != SurfaceSVG || p.SVGShowSource) && (surface != SurfaceHTML || (p.HTMLShowSource && p.HTMLHasSource)) {
			items = append(items, bui.MenuItemSpec{
				ID:      "page-source-wrap",
				Label:   theme.Tr("自动换行", "Word wrap"),
				Icon:    &icWrap,
				Checked: p.SourceWrap,
				OnClick: func() {
					p.MenuState.Close()
					if p.OnToggleSourceWrap != nil {
						p.OnToggleSourceWrap()
					}
				},
			})
		}
		if p.HasCopyableText {
			copyLabel := theme.Tr("复制全部内容", "Copy content")
			if surface == SurfaceSVG {
				copyLabel = theme.Tr("复制 SVG 源码", "Copy SVG source")
			} else if surface == SurfaceHTML {
				copyLabel = theme.Tr("复制 HTML 源码", "Copy HTML source")
			}
			items = append(items, item("page-copy-content", copyLabel, "", &icCopy, p.OnCopyContent))
		}
		if p.CanFormatJSON {
			items = append(items, item("page-format-json", theme.Tr("格式化 JSON", "Format JSON"), "", &icFormat, p.OnFormatJSON))
		}
		if (surface == SurfaceHTML || surface == SurfaceSVG) && narrow {
			items = append(items, item("page-open-browser", theme.Tr("在浏览器中打开", "Open in browser"), "", &icOpen, p.OnOpenInBrowser))
		}
	case SurfaceImagePreview:
		appendZoomItems()
		items = append(items, item("page-copy-image", theme.Tr("复制图片", "Copy image"), "", &icCopy, p.OnCopyImage))
	case SurfaceMediaPreview:
		if p.PreviewZoomPct != "" && p.OnPreviewZoomStep != nil {
			appendZoomItems()
		}
	}

	if p.sourceEncodingMenu != nil {
		items = append(items, p.sourceEncodingMenu()...)
	}
	items = appendPluginPageItems(items)
	items = appendSep(items)
	if surface != SurfaceHTML && !(surface == SurfaceMediaPreview && !narrow) {
		items = append(items, item("page-open-external", theme.Tr("用默认应用打开", "Open in default app"), "", &icOpen, p.OnOpenExternal))
	}
	items = append(items,
		item("page-reveal", revealFileLabel(), "", &icReveal, func() {
			if p.OnRevealPath != nil {
				p.OnRevealPath(p.ActiveTab)
			}
		}),
	)
	return items, legacyProbeIDs
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return val
	}
	return fallback
}

func buildTabContextItems(p TitlebarProps) []bui.MenuItemSpec {
	target := p.MenuState.TabMenuPath
	ix := -1
	for i, t := range p.Tabs {
		if t == target {
			ix = i
			break
		}
	}
	if ix < 0 {
		return nil
	}
	hasOthers := len(p.Tabs) > 1
	hasRight := ix+1 < len(p.Tabs)
	icClose := icons.TabClose
	icOthers := icons.TabCloseOthers
	icRight := icons.TabCloseRight
	icAll := icons.TabCloseAll
	icReveal := icons.FolderReveal
	var pluginItems []bui.MenuItemSpec
	for _, pm := range p.PluginTabMenu {
		pmItem := pm
		spec := bui.MenuItemSpec{
			ID:    "tab-plugin:" + pmItem.PluginID + "/" + pmItem.ID,
			Label: pmItem.Title,
			OnClick: func() {
				p.MenuState.Close()
				if p.OnPluginTabMenu != nil {
					p.OnPluginTabMenu(pmItem, target)
				}
			},
		}
		if len(pmItem.Icon.StrokePaths) > 0 {
			icSpec := pmItem.Icon
			spec.CustomIcon = func(c *ui.Context, size float32, colors theme.IconColors) {
				pluginui.DrawDuoSpec(c, icSpec, size, colors)
			}
		}
		pluginItems = append(pluginItems, spec)
	}
	pluginItems = bui.PluginMenuGroup(pluginItems, &p.MenuState.PluginMenuExpanded)
	if len(pluginItems) > 0 {
		pluginItems = append(pluginItems, bui.MenuItemSpec{Separator: true})
	}
	return append(pluginItems, []bui.MenuItemSpec{
		{
			ID:       "tab-menu-reveal",
			Label:    revealFileLabel(),
			Icon:     &icReveal,
			Disabled: isDraftTabPath(target),
			OnClick: func() {
				p.MenuState.Close()
				if p.OnRevealPath != nil {
					p.OnRevealPath(target)
				}
			},
		},
		{Separator: true},
		{
			ID:    "tab-menu-close",
			Label: theme.Tr("关闭", "Close"),
			Icon:  &icClose,
			OnClick: func() {
				p.MenuState.Close()
				if p.OnCloseTab != nil {
					p.OnCloseTab(target)
				}
			},
		},
		{
			ID:       "tab-menu-close-others",
			Label:    theme.Tr("关闭其他", "Close others"),
			Icon:     &icOthers,
			Disabled: !hasOthers,
			OnClick: func() {
				p.MenuState.Close()
				if p.OnCloseOthers != nil {
					p.OnCloseOthers(target)
				}
			},
		},
		{
			ID:       "tab-menu-close-right",
			Label:    theme.Tr("关闭右侧", "Close to the right"),
			Icon:     &icRight,
			Disabled: !hasRight,
			OnClick: func() {
				p.MenuState.Close()
				if p.OnCloseRight != nil {
					p.OnCloseRight(target)
				}
			},
		},
		{Separator: true},
		{
			ID:     "tab-menu-close-all",
			Label:  theme.Tr("关闭全部", "Close all"),
			Icon:   &icAll,
			Danger: true,
			OnClick: func() {
				p.MenuState.Close()
				if p.OnCloseAll != nil {
					p.OnCloseAll()
				}
			},
		},
	}...)
}

func renderSidebarToggleButton(c *ui.Context, p TitlebarProps) {
	pal := theme.Ocean()
	sidebarOpen := p.SidebarWide || p.SidebarFloating
	glyph := icons.SidebarExpand
	if sidebarOpen {
		glyph = icons.SidebarCollapse
	}
	sbSc := nonEmptyOr(p.ShortcutSidebar, "alt-b")
	var tip string
	if p.InSettings {
		if sidebarOpen {
			tip = theme.Tr("收起导航", "Collapse navigation")
		} else {
			tip = theme.Tr("展开导航", "Expand navigation")
		}
	} else {
		if sidebarOpen {
			tip = theme.Tr("收起侧栏", "Collapse sidebar")
		} else {
			tip = theme.Tr("展开侧栏", "Expand sidebar")
		}
	}

	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}
	cueHold := theme.SidebarExpandCueHoldMs * time.Millisecond
	var elapsedMs float32
	cueActive := false
	if !sidebarOpen && !p.SidebarExpandCueAt.IsZero() {
		el := now.Sub(p.SidebarExpandCueAt)
		if el >= 0 && el < cueHold {
			cueActive = true
			elapsedMs = float32(el.Seconds() * 1000)
		}
	}

	ringStart := float32(theme.SidebarExpandCueRingDelayMs)
	ringDur := float32(theme.SidebarExpandCueRingMs)
	ringEnd := ringStart + ringDur
	nudgeStart := float32(theme.SidebarExpandCueNudgeDelayMs)
	nudgeDur := float32(theme.SidebarExpandCueNudgeMs)
	nudgeEnd := nudgeStart + nudgeDur
	activeMotionEnd := max(ringEnd, nudgeEnd)

	reduceMotion := c.Preferences().ReduceMotion
	if cueActive && !testing.Testing() {
		if !reduceMotion && elapsedMs < activeMotionEnd {
			c.AnimationFrame()
		} else {
			remaining := cueHold - now.Sub(p.SidebarExpandCueAt)
			if remaining > 0 {
				c.After(remaining)
			}
		}
	}

	toggleSize := theme.ChromeBoxSize
	toggleRad := theme.RadiusMD
	if theme.GlassShellEnabled() {
		toggleSize = theme.GlassCapsuleBtnSize
		toggleRad = theme.RadiusPill
	}
	btn := ui.ButtonBase(c.Key("sidebar-toggle")).Height(toggleSize).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Radius(toggleRad).
		Cursor(ui.CursorPointer).Label(tip)
	bui.RichTooltip(c, btn, bui.TooltipSpec{
		Placement: bui.TooltipBelow,
		Rows: []bui.TooltipRow{{
			Trigger:  tip,
			Shortcut: bui.FormatShortcutDisplay(sbSc),
		}},
	})

	pillTarget := float32(0)
	if cueActive {
		pillTarget = 1
	}
	pillP := pillTarget
	if !testing.Testing() && !reduceMotion {
		pillP = btn.AnimateTo("sidebarExpandPill", pillTarget, ui.Animation{
			Duration: theme.SidebarExpandCuePillMs * time.Millisecond,
			Ease:     ui.CubicBezier(0.22, 1, 0.36, 1),
		})
	}
	if pillP < 0 {
		pillP = 0
	} else if pillP > 1 {
		pillP = 1
	}

	basePad := (toggleSize - theme.IconChrome) / 2
	padL := basePad + (theme.Space8-basePad)*pillP
	padR := basePad + (theme.Space10-basePad)*pillP
	btn.Padding(0, padR, 0, padL)

	hovered := btn.Hovered()
	pressed := btn.Pressed()

	bgCol := ui.Transparent
	bdCol := ui.Transparent
	hasBorder := false
	switch {
	case pillP >= 0.01:
		fillAlpha := float32(0.18)
		if hovered || pressed {
			fillAlpha = 0.26
		}
		bgCol = pal.Accent.Alpha(fillAlpha * pillP)
		bdCol = pal.Accent.Alpha(0.56 * pillP)
		hasBorder = true
	case p.SidebarFloating:
		if theme.GlassShellEnabled() {
			bgCol = pal.Glass(false).CapsuleActiveBG
		} else {
			bgCol = pal.Selected
		}
	case hovered || pressed:
		if theme.GlassShellEnabled() {
			g := pal.Glass(false)
			if pressed {
				bgCol = g.CapsuleActiveBG
			} else {
				bgCol = g.CapsuleHoverBG
			}
		} else {
			bgCol = pal.ShellChrome().Hover
		}
	}
	bui.AnimateSurfaceColors(btn, bgCol, bdCol, hasBorder)
	bui.TactileButton(btn, hovered, pressed, false)

	nudgeX := float32(0)
	if cueActive && !testing.Testing() {
		nudgeX = sidebarCueArrowNudge(elapsedMs, nudgeStart, nudgeDur)
	}

	iconColors := pal.DuoIconColors(pal.TextSecondary)
	switch {
	case pillP >= 0.01 || p.SidebarFloating:
		iconColors = pal.DuoIconColors(pal.Accent)
	case hovered || pressed:
		iconColors = pal.DuoIconColors(pal.Text)
	}
	playIconHover := hovered || pressed || (cueActive && !testing.Testing() && elapsedMs < nudgeEnd)

	labelText := theme.Tr("展开", "Expand")
	labelFullW := theme.SidebarExpandCueLabelWidthZH
	if labelText == "Expand" {
		labelFullW = theme.SidebarExpandCueLabelWidthEN
	}

	btn.Children(func() {
		iconWrap := ui.Box(c).Size(theme.IconChrome, theme.IconChrome).Shrink(0).Center()
		if nudgeX != 0 {
			iconWrap.Translate(nudgeX, 0)
		}
		iconWrap.Children(func() {
			icons.DrawAnimated(c, glyph, theme.IconChrome, iconColors, playIconHover)
		})

		if pillP > 0.005 {
			textAlpha := (pillP - 0.15) / 0.85
			if textAlpha < 0 {
				textAlpha = 0
			} else if textAlpha > 1 {
				textAlpha = 1
			}
			ui.Row(c.Key("sidebar-toggle-pill-label")).Width(labelFullW * pillP).Height(theme.ChromeBoxSize).
				Shrink(0).AlignItems(ui.Center).Clip().Opacity(textAlpha).Children(func() {
				ui.Box(c).Width(theme.Space4).Shrink(0)
				ui.Text(c, labelText).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
			})
		}

		if cueActive && !testing.Testing() && elapsedMs <= ringEnd {
			cueAt := p.SidebarExpandCueAt
			accent := pal.Accent
			ui.Box(c.Key("sidebar-toggle-pill-ring")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Draw(func(painter *ui.Painter, r ui.Rect) {
					elMs := float32(painter.Now().Sub(cueAt).Seconds() * 1000)
					if elMs < ringStart || elMs > ringEnd {
						return
					}
					u := (elMs - ringStart) / ringDur
					inv := 1 - u
					e := 1 - inv*inv*inv
					ex := (r.W*0.14 + 3) * e
					ey := (r.H * 0.26) * e
					ringRect := ui.Rect{
						X: r.X - ex,
						Y: r.Y - ey,
						W: r.W + ex*2,
						H: r.H + ey*2,
					}
					alpha := 0.78 * (1 - e)
					if alpha > 0.005 {
						painter.Stroke(ringRect, accent.Alpha(alpha), theme.RadiusMD+ey*0.35, theme.SidebarExpandCueRingWidth)
					}
				})
		}
	})
	bui.Probe(btn, "sidebar-toggle")
	if btn.Clicked() && p.OnToggleSidebar != nil {
		p.OnToggleSidebar()
	}
}

func sidebarCueArrowNudge(elapsedMs, startMs, durMs float32) float32 {
	if elapsedMs < startMs || elapsedMs > startMs+durMs || durMs <= 0 {
		return 0
	}
	u := (elapsedMs - startMs) / durMs
	smooth := func(t float32) float32 {
		if t <= 0 {
			return 0
		}
		if t >= 1 {
			return 1
		}
		return t * t * (3 - 2*t)
	}
	switch {
	case u < 0.28:
		return 2.4 * smooth(u/0.28)
	case u < 0.52:
		return 2.4 * (1 - smooth((u-0.28)/0.24))
	case u < 0.74:
		return 2.0 * smooth((u-0.52)/0.22)
	default:
		return 2.0 * (1 - smooth((u-0.74)/0.26))
	}
}
