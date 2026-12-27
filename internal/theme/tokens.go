package theme

// Global design tokens: the ONE source for radius, type, weight, control height,
// spacing, elevation and component metrics. UI code reads these names and never
// writes raw numbers or colours; changing a value here restyles the whole app.
// Colours live in Palette (theme.go); component colour groups live beside it.

// Radius scale (6 steps). A child clipped inside a 1px-bordered surface uses
// the step minus 1 (RadiusXLInner).
const (
	RadiusXS      float32 = 4   // keycaps, swatches, micro buttons, thin bars, inline marks
	RadiusBadge   float32 = 5   // 18x18 brand mark & notebook monogram badges
	RadiusSM      float32 = 6   // list rows, menu rows, segments, chips, small badges
	RadiusMD      float32 = 8   // buttons, inputs, icon buttons, segmented tracks
	RadiusLG      float32 = 10  // cards, popovers, tooltips, image frames
	RadiusXL      float32 = 14  // dialogs, menus, panels, window-level surfaces
	RadiusSlab    float32 = 18  // Liquid Glass floating slabs, solid paper cards, and glass modals
	RadiusMenuG   float32 = 14  // Liquid Glass floating menus, popovers, and settings group cards
	RadiusListG   float32 = 10  // Liquid Glass sidebar rows and menu rows
	RadiusPill    float32 = 999 // switches, pills, round dots
	RadiusXLInner         = RadiusXL - 1

	// Liquid Glass shell geometry tokens (Scheme C).
	GlassShellPad        float32 = 8  // outer window shell padding & inter-column gap
	GlassCapsuleHeight   float32 = 36 // floating titlebar & AI header glass capsule height
	GlassCapsuleBtnSize  float32 = 28 // circular icon button inside a glass capsule
	GlassFooterCtrlH     float32 = 36 // sidebar footer notebook switcher & settings button
	GlassTitlebarHeight  float32 = 52 // sidebar top bar & AI panel header (center aligns with capsules at Y=34)
	GlassMenuItemHeight  float32 = 32 // floating glass menu row height
	GlassTopOverlayClear float32 = 52 // top inset inside glass scrollable content below floating capsules
	GlassGroupGap        float32 = 12 // gap between neighbouring grouped block cards (ground shows through)
	GlassGroupPadX       float32 = 16 // grouped block card horizontal padding
	GlassGroupPadY       float32 = 10 // grouped block card vertical padding

	// EditorSelectionRadius is the editor's text-selection pill corner (tuned
	// against the 16px editor line; see designs/selection-styles).
	EditorSelectionRadius float32 = 5
)

// Type scale (6 UI steps + editor body). Every UI text uses one of these sizes
// with its paired line height. Chinese sentences/labels use at least FontSmall (12).
const (
	FontMicro         float32 = 10 // compact monogram badges, micro keycaps, count pills
	FontMeta          float32 = 11 // shortcut hints, counters, keycaps, monospace metadata
	FontSmall         float32 = 12 // tooltips, secondary lines, compact labels, Chinese captions
	FontBody          float32 = 13 // controls, list rows, UI body (baseline)
	FontTitle         float32 = 15 // card titles, dialog titles
	FontEditor        float32 = 15 // editor body copy
	FontHeading       float32 = 16 // panel headings, empty-state titles
	FontSettingsTitle float32 = 20 // settings, plugin & store page titles
	FontPage          float32 = 24 // large display numbers, about modal title
	FontDisplay       float32 = 32 // ghost-page title of the no-note empty state

	LineMeta          float32 = 14
	LineSmall         float32 = 16
	LineBody          float32 = 20
	LineTitle         float32 = 20
	LineEditor        float32 = 24
	LineHeading       float32 = 24
	LineSettingsTitle float32 = 28
	LinePage          float32 = 32
	LineDisplay       float32 = 42
)

// Font weights: 3 UI weights (400 body/list/nav, 500 buttons/emphasis, 600 titles);
// WeightMono (500) for monospace code & keycaps.
const (
	WeightRegular = 400 // body copy, list rows, nav rows, values
	WeightControl = 500 // buttons, active nav, emphasised labels
	WeightTitle   = 600 // titles, headings, strong emphasis
	WeightMono    = 500 // monospace only
)

// Control heights (5 steps).
const (
	HeightMicro   float32 = 22 // inline micro buttons, badges, tree-row actions
	HeightChrome  float32 = 26 // titlebar / panel-header icon buttons
	HeightCompact float32 = 28 // menu rows, compact toolbar buttons
	HeightControl float32 = 32 // buttons, inputs, search box, tree rows, nav items
	HeightLarge   float32 = 36 // primary dialog actions, settings rows
)

// Spacing scale. Padding / gap / margin values must be one of these steps.
const (
	Space2  float32 = 2
	Space4  float32 = 4
	Space6  float32 = 6
	Space8  float32 = 8
	Space10 float32 = 10
	Space12 float32 = 12
	Space16 float32 = 16
	Space20 float32 = 20
	Space24 float32 = 24
)

// Icon size tokens: one size per role, never interpolated.
const (
	IconChrome      float32 = 16 // standalone icon buttons (titlebar, panel headers, sidebar footer)
	IconRow         float32 = 16 // leading icon of list rows (tree, menu, settings nav, search box)
	IconAction      float32 = 14 // leading icon inside text buttons, menu check glyph
	IconMenuCheck           = IconAction
	IconInline      float32 = 14 // chevrons, close, status, check marks
	IconMicro       float32 = 12 // icons beside 12px text
	ChromeBoxSize           = HeightChrome
	IconButtonBox   float32 = 24 // plain (non-chrome) icon button box
	IconButtonGlyph         = IconAction
)

// Component metrics, expressed on the scales above.
const (
	DisabledOpacity float32 = 0.5  // controls that cannot be used right now
	DraggingOpacity float32 = 0.45 // the item left in place while its ghost is dragged

	// ToolbarDividerHeight is the VDivider length between toolbar buttons.
	ToolbarDividerHeight float32 = 14
	// CountBadgeSize is the height (and minimum width) of CountBadge.
	CountBadgeSize = Space16

	MenuItemHeight                = HeightCompact
	MenuPadding                   = Space4
	MenuGap                       = Space2
	PopoverGap                    = Space6     // standard gap between a trigger (or capsule rim) and its floating menu/popover
	PopoverMargin                 = Space8     // minimum viewport inset for floating menus and popovers
	SubmenuGap                    = PopoverGap // anchored cascading menus use the same gap horizontally
	ContextMenuOffset             = Space2     // pointer offset for point-anchored context menus
	MenuMaxWidth          float32 = 320
	SelectCompactMinWidth float32 = 144

	TitleBarTitleMaxWidth float32 = 240

	// Settings pages: centred content column, flat sections with hairline rows.
	SettingsContentMaxWidth float32 = 880
	// Below-paragraph annotation card content measure.
	AnnotBelowContentMaxWidth float32 = 600
	SettingsRowHeight         float32 = 40
	SettingsListRowHeight     float32 = 44
	SettingsSectionTitleH     float32 = 28
	SettingsSectionGap        float32 = 32
	SettingsFormLabelWidth    float32 = 72
	FolderTileHeight          float32 = 88
	FolderTileGlyph           float32 = 24
	FolderTileColumns                 = 3

	CardPadY float32 = 18
	CardPadX         = Space20
	CardGap          = Space16

	// Empty states: content column, action list, illustration sizes, and the
	// free-space split that centres content then lifts it (35:65 = 15% up).
	EmptyStateWidth        float32 = 560
	EmptyActionWidth       float32 = 380
	EmptyMascotSize        float32 = 64
	EmptyMascotCompactSize float32 = 48
	EmptyLiftTop           float32 = 35
	EmptyLiftBottom        float32 = 65

	KeycapHeight   float32 = 18
	KeycapPadX     float32 = 5
	KeycapFontSize         = FontMeta

	TooltipHeight   float32 = 30
	TooltipPadX             = Space12
	TooltipFontSize         = FontSmall
	TooltipOffset           = Space6

	// In-note Find bar geometry & top clearance when scrolling matches into view.
	FindBarTopOffset           = Space12
	FindBarBorderWidth float32 = 1
	FindBarHeight              = HeightControl + Space4*2 + FindBarBorderWidth*2
	FindBarJumpGap             = Space24 + Space8

	ScrollGutter          float32 = 14
	ScrollThumbWidth      float32 = 2
	ScrollThumbHoverWidth float32 = 7
	// ScrollEdgeInset is the gap between the thumb and the window edge, rest or hovered.
	ScrollEdgeInset float32 = 1

	ResizeHitWidth  float32 = 8
	ResizeLineWidth float32 = 2

	ImageSelectBorderWidth float32 = 1.5
	JumpHighlightBorderW   float32 = 1.5
	ImageResizeHitWidth    float32 = 18
	// ImageResizeHitHeightPct is the drag target's height as a percentage of
	// the picture, so a long image can be resized from almost any point on
	// its edge.
	ImageResizeHitHeightPct float32 = 96
	// ImageResizePillWidth / ImageResizePillHeight define the compact resting
	// grip centered on the image border; on hover or drag the grip smoothly
	// expands to the Hover dimensions. MaxHeightPct caps the pill on very flat
	// images so it stays proportional and still expands smoothly on hover.
	ImageResizePillWidth             float32 = 4.5
	ImageResizePillHeight            float32 = 36
	ImageResizePillMaxHeightPct      float32 = 48
	ImageResizePillHoverWidth        float32 = 6.5
	ImageResizePillHoverHeight       float32 = 68
	ImageResizePillHoverMaxHeightPct float32 = 80

	// Table border handles, seam splitters & context menu metrics (Scheme A).
	TableSelectBorderWidth float32 = 1.5
	TableOuterHaloSpread   float32 = 2
	TableColHandleW        float32 = 28
	TableColHandleH        float32 = 14
	TableRowHandleW        float32 = 14
	TableRowHandleH        float32 = 26
	TableHandleHoverBand   float32 = 16
	TableSplitHitSize      float32 = 12
	TableSplitPinSize      float32 = 20
	TableSplitHaloWidth    float32 = 2
	TableGripDotRadius     float32 = 1
	TableGripDotStepX      float32 = 3.5
	TableGripDotStepY      float32 = 2.6
	TableSwatchSize        float32 = 18
	TableSwatchRingWidth   float32 = 2
	TableMenuWidth         float32 = 244
	TableAlignSegBoxW      float32 = 26
	TableAlignSegBoxH      float32 = 22
	TableResizeBadgeH      float32 = 24

	MotionMs = 160 // shared popup enter/exit duration

	ThreeColumnMinMain float32 = 560 // narrowest editor column before the sidebar yields

	ComposerTailSpace = 2 * LineBody // blank lines kept below the caret in growing text areas

	// Edge hot-zone & floating Sidebar / AI card metrics (Scheme A).
	EdgeHotZoneWidth     float32 = 8      // outer window-edge pointer sensor width
	EdgeStripIdleWidth   float32 = 3      // resting colored edge indicator bar width
	SolidShellInset              = Space8 // exposed edges of the paper, settings and floating drawers
	DockHeaderHeight             = HeightLarge + Space8
	DockPanelInset               = Space12
	EdgeFloatInset               = SolidShellInset
	EdgeFloatGutterGap           = Space6
	EdgeFloatSafeClear   float32 = 10 // minimum clearance between edge strip and 54px handle gutter
	EdgeFloatHoverBuffer         = Space6
	EdgeFloatDwellMs             = 140
	EdgeFloatLeaveMs             = 120

	// Narrow sidebar expand-pill cue timings & geometry (designs/settings-narrow-float Scheme A).
	SidebarExpandCueHoldMs               = 2400
	SidebarExpandCuePillMs               = 260
	SidebarExpandCueRingDelayMs          = 80
	SidebarExpandCueRingMs               = 720
	SidebarExpandCueNudgeDelayMs         = 140
	SidebarExpandCueNudgeMs              = 950
	SidebarExpandCueLabelWidthZH float32 = 30
	SidebarExpandCueLabelWidthEN float32 = 48
	SidebarExpandCueRingWidth    float32 = 1.5

	// Full-screen AI chat history drawer metrics.
	AIHistoryDrawerWidth     float32 = 300
	AIHistoryDrawerRowHeight float32 = 36

	// Left-side Orca outline rail, hover card, and directory panel metrics.
	OutlineIdleOpacity        float32 = 0.60
	OutlineMaxTicks                   = 40
	OutlineTickHeight         float32 = 2
	OutlineTickWidthIdle      float32 = 10
	OutlineTickWidthLit       float32 = 16
	OutlineTickWidthNear      float32 = 20
	OutlineTickWidthHover     float32 = 32
	OutlineTickHitHeight      float32 = 12
	OutlineTickHitPadX        float32 = 4
	OutlineRailWidth          float32 = OutlineTickWidthHover + OutlineTickHitPadX*2
	OutlineRailLeftOffset             = EdgeHotZoneWidth + Space8
	OutlineRailMinLeftMargin  float32 = 36
	OutlineBridgeWidth        float32 = 8
	OutlineHoverCardMinWidth  float32 = 208
	OutlineHoverCardWidth     float32 = 272
	OutlinePanelWidth         float32 = 288
	OutlinePanelMaxHeight     float32 = 460
	OutlinePanelMinHeight     float32 = 160
	OutlinePanelViewportRatio float32 = 0.60
	OutlineJumpLockMs                 = 350
	OutlineScrollWakeMs               = 450
	OutlineIdleFadeDelayMs            = 700
	OutlineCardLeaveCloseMs           = 100
	OutlineListLeaveCloseMs           = 150
	OutlineFadeDurationMs             = 180

	// App Store card & header toolbar metrics.
	StoreIconBoxSize       float32 = 42  // leading app icon box inside a store card header
	StoreIconGlyphSize     float32 = 20  // Duo icon size inside StoreIconBoxSize
	StoreStatusDotSize     float32 = 6   // active indicator dot on installed plugin nav rows
	StoreMinColWidth       float32 = 380 // minimum column width for the multi-column store grid
	StoreContentMaxWidth   float32 = 1160
	StorePagePadding       float32 = 40
	StoreCardGap           float32 = 16
	StoreCardInnerGap      float32 = 14
	StoreCardPadTop                = CardPadY
	StoreCardPadX                  = Space20
	StoreCardPadBottom             = StoreCardInnerGap
	StoreCardActionWidth   float32 = 72  // uniform width for App Store card action buttons
	StoreUpdateGlyphSize   float32 = 14  // crisp circular upward-arrow badge inside update buttons
	StoreUpdateRailHeight  float32 = 2.5 // sleek bottom speed rail inside updating progress buttons
	StoreTitleWidth        float32 = 120
	StoreSearchWidth       float32 = 192
	StoreSearchFieldWidth  float32 = 280 // search field with the inline source/sort button
	StoreFilterButtonSize  float32 = 26
	StoreFilterMenuWidth   float32 = 200
	StoreAuthorFadeWidth   float32 = 20
	StoreDetailIconBox     float32 = 56  // app icon box in the in-place store detail header
	StoreDetailIconGlyph   float32 = 28  // Duo icon size inside StoreDetailIconBox
	StoreSkeletonTitleH    float32 = 20  // README skeleton: heading bar
	StoreSkeletonSubtitleH float32 = 16  // README skeleton: section heading bar
	StoreSkeletonLineH     float32 = 10  // README skeleton: body text bar
	StoreSkeletonMediaH    float32 = 168 // README skeleton: image / video block
	StoreEmptyIconBox      float32 = 64  // rounded icon tile in App Store empty states
	StoreEmptyIconGlyph    float32 = 32  // Duo icon size inside StoreEmptyIconBox
	StoreEmptyMaxWidth     float32 = 420 // copy column width in App Store empty states
	StoreEmptyPadY         float32 = 64  // vertical padding for App Store empty states
	// Compact discovery cards share the existing store surfaces and icon system.
	StoreNewCardHeight    float32 = 92
	StoreNewCardMinWidth  float32 = 220
	// App Store featured hero showcase metrics.
	StoreHeroHeight        float32 = 224 // featured showcase card height
	StoreHeroPadX          float32 = 28  // horizontal padding inside hero content
	StoreHeroPadY          float32 = 22  // vertical padding inside hero content
	StoreHeroIconSize      float32 = 44  // plugin icon size inside hero header
	StoreHeroFallbackGlyph float32 = 112 // large manifest icon when there is no illustration
	StoreHeroCopyMaxW      float32 = 360 // max measure for hero title, summary, and actions
	StoreHeroArtMaxW       float32 = 460 // max illustration width (460:220 native ratio)
	StoreHeroArtH          float32 = 220 // illustration draw height inside hero
	StoreHeroMinArtWidth   float32 = 580 // minimum hero card width to display side artwork
	// Segmented control metrics.
	SegmentedControlHeight = HeightCompact
	SegmentedInnerHeight   = HeightChrome

	// Quick Note floating window & Swiss-ruler header metrics (方案一 · 纸页刻度).
	QuickHeaderHeight       float32 = 38
	QuickHeaderPadLeft      float32 = Space12
	QuickHeaderPadRight     float32 = Space12
	QuickSlotWidth          float32 = 22
	QuickSlotHeight         float32 = 28
	QuickSlotGap            float32 = Space6
	QuickSlotLabelPadBottom float32 = 3
	QuickSlotActiveBarW     float32 = 10
	QuickSlotActiveBarH     float32 = 1.75
	QuickSlotActiveBarY     float32 = 2
	QuickSlotDotSize        float32 = 2.5
	QuickSlotDotY           float32 = 3
	QuickRenameWidth        float32 = 96
	QuickRenameHeight       float32 = 24
	QuickRenameEmptyOpacity float32 = 0.45
	QuickActionIconSize     float32 = 15
	QuickCloseIconSize      float32 = 14
	QuickNoticeHeight       float32 = 26
	QuickNoticeDotSize      float32 = 6
	QuickNoticeInset        float32 = 14
	QuickPaperBorderWidth   float32 = 0.5

	// All switches share the same visual geometry. The titlebar has a taller hit box.
	SwitchTrackW              float32 = 29
	SwitchTrackH              float32 = 17
	SwitchPad                 float32 = 2
	SwitchKnobSize                    = SwitchTrackH - 2*SwitchPad
	SwitchPressStretch        float32 = 2
	SwitchHeroHitH            float32 = min(TitleBarHeight, GlassCapsuleHeight)
	SwitchKnobOffSize         float32 = 10
	SwitchOnTrackAlpha        float32 = 0.22
	SwitchOnTrackHoverAlpha   float32 = 0.32
	SwitchOnTrackPressedAlpha float32 = 0.40
	PluckDividerHeight        float32 = 20
	PluginHeaderIconBox       float32 = 44
	PluginHeaderIconGlyph     float32 = 24
	PluginHeaderIconRadius    float32 = 12
	PluginTitlebarStatusMaxW  float32 = 240
	PluginTitlebarPopoverW    float32 = 320
	PluginTitlebarMenuW       float32 = 240
	PluginCancelChipSize      float32 = 20
	PluginCancelStopSize      float32 = 8
)

// Sidebar file tree & updater metrics.
const (
	TreeRowPitch    float32 = 34 // 32 row + 2 gap
	TreeIndentStep  float32 = 20
	TreeOuterPadX           = Space12
	TreeRowPadLeft          = Space8
	TreeMoreBtnSize         = HeightMicro

	// Updater modal & titlebar brand-mark update dot metrics.
	UpdaterModalWidth          float32 = 480
	UpdaterModalMaxHeight      float32 = 660
	UpdaterNotesMaxHeight      float32 = 360
	UpdaterHeaderIconBox       float32 = 36
	UpdaterHeaderMarkSize      float32 = 30
	UpdaterBadgeDotSize        float32 = 6
	UpdaterBulletDotSize       float32 = 5
	UpdaterBulletBoxWidth      float32 = 12
	UpdaterCatColWidthZH       float32 = 54
	UpdaterCatColWidthEN       float32 = 82
	UpdaterVerColWidth         float32 = 82
	UpdaterSourceMenuWidth     float32 = 292
	UpdaterSourcePopoverHeader float32 = 24
	UpdaterSourceAutoCardH     float32 = 54
	UpdaterSourceChannelRowH   float32 = 36
	UpdaterSourceErrorCardH    float32 = 44
	UpdaterSignalBoxW          float32 = 14
	UpdaterSignalBoxH          float32 = 12
	UpdaterSignalBarW          float32 = 3
	UpdaterSignalBarGap        float32 = 2
	UpdaterSignalBarH1         float32 = 5
	UpdaterSignalBarH2         float32 = 8
	UpdaterSignalBarH3         float32 = 12

	// Export theme picker tile metrics (designs/export-themes/project/Main.dc.html).
	ExportThemeTileHeight  float32 = 90
	ExportThemeThumbHeight float32 = 56

	// AI panel reading metrics: the docked panel and the full-screen panel keep their own
	// type size, independent of the compact UI baseline.
	AIChatFont           float32 = 14
	AIChatLine           float32 = 22
	AIChatFontFull       float32 = 16
	AIChatLineFull       float32 = 26
	AIChatPadX           float32 = 20
	AIChatPadXFull       float32 = 16
	AIChatPadTop         float32 = 16
	AIChatPadBottom      float32 = 24
	AIChatTurnGap        float32 = 32
	AIChatTurnGapFull    float32 = 40
	AIChatInnerGap       float32 = 12
	AIChatInnerGapFull   float32 = 16
	AIChatColumnMax      float32 = 720
	AIChatBubbleMaxPct   float32 = 85
	AIComposerInset              = DockPanelInset
	AIComposerActionSize float32 = 28
	AIComposerColumnMax  float32 = 736

	// AI chat attachment thumbnails & full-window attachment lightbox metrics.
	AIAttachComposerThumb      float32 = 56
	AIAttachComposerRemoveSize float32 = 18
	AIAttachSingleMaxW         float32 = 224
	AIAttachSingleMaxH         float32 = 176
	AIAttachSingleMinSide      float32 = 64
	AIAttachGridThumb          float32 = 84
	LightboxToolbarHeight      float32 = 40
	LightboxFilmstripThumb     float32 = 40
	LightboxStagePad           float32 = 28
	LightboxMaxTextWidth       float32 = 680
	LightboxMaxTextHeight      float32 = 560
	LightboxVideoMaxWidth      float32 = 1120

	// Media & video player control metrics (inline preview & full-window lightbox).
	VideoControlBarHeight    float32 = 40
	VideoScrubberHeight      float32 = 16
	VideoScrubberTrackH      float32 = 4
	VideoScrubberTrackHoverH float32 = 6
	VideoScrubberThumbSize   float32 = 12
	VideoVolumeSliderW       float32 = 64
	VideoMaxInlineHeight     float32 = 480
	VideoPlaceholderHeight   float32 = 180
	VideoPlayBadgeSize       float32 = 56
	VideoPlayBadgeGlyph      float32 = 22
	VideoPlayRingWidth       float32 = 3
	VideoPlayButtonSize      float32 = 28
	VideoDockMaxWidth        float32 = 760
	VideoMenuWidth           float32 = 184
	VideoPulseSize           float32 = 140
	VideoOSDVolumeBarW       float32 = 72
	VideoOSDVolumeBarH       float32 = 4

	// Top-right notification banner & plugin permission confirmation modal metrics.
	ToastBannerWidth         float32 = 360
	ToastBannerActionWidth   float32 = 396 // expanded card width for action/body toasts to avoid orphan wraps
	ToastBannerPillMinWidth  float32 = 188 // sleek compact Liquid Glass pill minimum width
	ToastBannerMinHeight     float32 = 44
	ToastBannerPillMinHeight float32 = 38 // compact single-line Liquid Glass pill height
	ToastBannerIconBox       float32 = 20
	ToastBannerActionHeight  float32 = 26 // refined pill CTA button height
	ToastBannerCloseSize     float32 = 24
	ToastBannerMaxRatio      float32 = 0.55 // hug-content toasts cap at this share of their column width
	ToastBannerMaxFloor      float32 = 260  // ratio cap never drops below this (keeps "message + action" on one line)
	ToastBannerNarrowInset   float32 = 8    // side inset when the column is too narrow for the floor
	PermissionModalWidth     float32 = 460
	PermissionModalMaxHeight float32 = 540
	PermissionModalIconBox   float32 = 36
)
