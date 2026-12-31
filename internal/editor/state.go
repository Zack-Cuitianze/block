package editor

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"block/internal/codepreview"
	"block/internal/files"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var defaultRenderMarkdownCodeBlocks atomic.Bool

// SetDefaultRenderMarkdownCodeBlocks sets the process-wide default for rendering
// Markdown code blocks in Block view (inherited by newly created or preview sessions).
func SetDefaultRenderMarkdownCodeBlocks(enabled bool) {
	defaultRenderMarkdownCodeBlocks.Store(enabled)
}

// DefaultRenderMarkdownCodeBlocks reports the process-wide default for rendering
// Markdown code blocks in Block view.
func DefaultRenderMarkdownCodeBlocks() bool {
	return defaultRenderMarkdownCodeBlocks.Load()
}

// Position identifies a rune offset within a block by block index.
type Position struct {
	Block  int
	Offset int
}

type blockMenuMode uint8

const (
	menuSlash blockMenuMode = iota
	menuHandle
)

type blockCmdKind uint8

const (
	cmdTurnParagraph blockCmdKind = iota
	cmdTurnH1
	cmdTurnH2
	cmdTurnH3
	cmdTurnH4
	cmdTurnH5
	cmdTurnH6
	cmdTurnBullet
	cmdTurnNumbered
	cmdTurnTodo
	cmdTurnQuote
	cmdCallout
	cmdCode
	cmdCodeMermaid
	cmdCodeMindMap
	cmdCodeMath
	cmdTable
	cmdDivider
	cmdImage
	cmdAI
	cmdDuplicate
	cmdMoveUp
	cmdMoveDown
	cmdDelete
	cmdMediaFullscreen
	cmdAlignLeft
	cmdAlignCenter
	cmdAlignRight
	cmdOpenExternal
	cmdTableToggleHeader
	cmdMindMapToggleLayout
	cmdMindMapFullscreen
	cmdMindMapExport
	cmdEmbedToggle
	cmdEmbedTab
	cmdExtension
	cmdCodeWeb
	cmdWebEditURL
	cmdWebRename
)

type blockMenuItem struct {
	Kind      blockCmdKind
	Label     string
	Keywords  string
	Hint      string
	Danger    bool
	Separator bool
	// Disabled greys the item out and skips it in keyboard navigation (e.g. the block's own type).
	Disabled  bool
	Extension *SlashExtension
}

type blockMenuState struct {
	BlockIdx      int
	slashBlock    model.BlockID
	slashText     string
	extensions    []SlashExtension
	slashRevision uint64
	slashLanguage model.LanguageMode
	slashRestore  string // selected extension ID while temporarily hidden
	Mode          blockMenuMode
	Filter        string
	ActiveIndex   int
	PointerActive bool
	Scroll        ui.ScrollState
	revealActive  bool
	lastScrollY   float32
	snapAt        time.Time
	TriggerRect   ui.Rect
}

type outlineOverlayMode uint8

const (
	outlineModeClosed outlineOverlayMode = iota
	outlineModeHoverCard
	outlineModePanel
)

type findMatch struct {
	BlockIdx  int
	StartRune int
	EndRune   int
}

// textUndo is relative to the adjacent state on the undo or redo stack.
// Full snapshots still delimit every operation that changes block order.
type textUndo struct {
	rebaseFull    bool
	index         int
	block         model.Block
	cell          tableCellKey
	cellSpans     []model.Span
	cleanRaw      string
	cleanVerified bool
	trailingLine  string
}

func (edit *textUndo) apply(doc *model.Doc) {
	block := edit.block.Clone()
	if key := edit.cell; key.BlockID != 0 {
		// Rebase can share the source table with an earlier snapshot.
		// Copy only the path to the changed cell.
		table := *doc.Blocks[edit.index].Table
		table.Rows = slices.Clone(table.Rows)
		table.Rows[key.Row] = slices.Clone(table.Rows[key.Row])
		table.Rows[key.Row][key.Col].Spans = slices.Clone(edit.cellSpans)
		block.Table = &table
	}
	doc.Blocks[edit.index] = block
	doc.CleanRaw, doc.CleanVerified, doc.TrailingLine = edit.cleanRaw, edit.cleanVerified, edit.trailingLine
}

type mindMapUndo struct {
	block     model.BlockID
	selection mindmap.HistorySelection
}

type undoSnapshot struct {
	mindMap           *mindMapUndo
	text              *textUndo
	splice            *spliceUndo
	Doc               *model.Doc
	FocusIdx          int
	Anchor            Position
	Head              Position
	TableActiveBlock  model.BlockID
	TableActiveRow    int
	TableActiveCol    int
	TableTextSelBlock model.BlockID
	Annotations       []*model.Annotation
	FoldTails         map[model.BlockID]model.BlockID
	ActiveAnnotID     string
	EditingAnnotID    string
	EditingAnnotText  string
	CommentDraft      string
	ToolbarPop        string
}

// Session holds all document, selection, overlay, and collaboration state for an editor instance.
type Session struct {
	notePath    string
	doc         *model.Doc
	codec       model.MarkdownCodec
	host        model.WorkspaceHost
	dirty       bool
	dirtyAtomic atomic.Bool

	undoStack    []undoSnapshot
	redoStack    []undoSnapshot
	lastUndoAt   time.Time
	lastUndoKey  string
	suppressUndo bool

	focusedBlock         int
	hoveredBlock         int
	selAnchor            Position
	selHead              Position
	selectionFormatCache selectionFormat
	focusPending         bool
	focusPreventScroll   bool
	selSyncPending       bool
	multiSelFocusPending bool
	firstLineDeleteArmed bool
	caretLineHint        int
	lastAutoConvert      *autoConvertRecord
	nextInsertGuard      *nextInsertStyleGuard
	rightStyleBias       *rightStyleBias
	postEditCodeEdge     bui.RichCodeEdge
	// navCarryX is the sticky window column kept by consecutive Up/Down across blocks.
	navCarryX float32
	navCarry  bool

	blockHandles         map[model.BlockID]ui.Handle
	richInputs           map[model.BlockID]*bui.RichInputState
	tableInputs          map[tableCellKey]*bui.RichInputState
	canvasLayoutOrigin   ui.Point
	hasCanvasOrigin      bool
	blockDocRects        map[model.BlockID]ui.Rect
	blockTextDocRects    map[model.BlockID]ui.Rect
	tableCellDocRects    map[tableCellKey]tableCellGeom
	textLayoutCache      map[model.BlockID]cachedBlockLayout
	readLayouts          map[model.BlockID]mountedParagraph
	tablePointerLayout   cachedCellLayout
	codeSyntaxCache      map[model.BlockID]cachedCodeSyntax
	codeVirtCache        map[model.BlockID]*codeVirtState
	codePreviewCache     map[model.BlockID]cachedCodePreview
	tableColCache        map[model.BlockID]cachedTableCols
	tableGridGeoms       map[model.BlockID]tableGridGeom
	tableHScrolls        map[model.BlockID]*ui.ScrollState
	blockIdxCache        map[model.BlockID]int
	blockIdxRev          uint64
	frameBlocks          []frameBlockMeta
	frameBlocksRev       uint64
	frameBlocksLen       int
	frameBlocksFoldSig   uint64
	frameBlocksDragKey   model.BlockID
	frameLastUnfolded    int
	docRev               uint64
	docRevAtomic         atomic.Uint64
	statsCache           noteStatsCache
	outlineRev           uint64
	outlineLen           int
	outlineCache         []model.OutlineItem
	lastVirtSig          float32
	virtReady            bool
	virtIndex            *virtHeightIndex
	folded               map[model.BlockID]bool
	foldTails            map[model.BlockID]model.BlockID
	trailingPlus         bool
	typingPointer        *ui.Point
	typingHidePending    bool
	scrollHideHandles    bool
	scrollHidePointer    ui.Point
	scrollHidePointerSet bool
	// soloAddID/soloAddAt track when the persistent add button of a
	// single-blank-line document first appeared, to play its hover intro.
	soloAddID model.BlockID
	soloAddAt time.Time

	// Mouse multi-block / marquee selection
	mouseMode        mouseSelMode
	mouseOriginBlock int
	mouseStartPt     ui.Point
	mouseCurPt       ui.Point
	mouseStartDocPt  ui.Point
	mouseTextAnchor  Position
	mouseUnitRange   [2]Position
	mouseDragged     bool
	lastPressMods    ui.Modifiers
	lastPressTouch   bool
	lastPressClicks  int
	lastPressLocal   ui.Point
	lastPressScrollY float32
	pressJustBegan   bool
	pressSerial      uint64
	codeClickSerial  uint64
	codeClickRelease bool
	// pointerHeld is the primary button's real state, from the scroll
	// container's ObserveInput: a block input's own drag flag can stay set
	// when its node is dropped before it sees the release.
	pointerHeld bool

	blockMenu       *blockMenuState
	searchPicker    *searchPickerState
	placeholder     string
	OnOpenURL       func(url string)
	OnOpenLocalLink func(src string) // optional host resolver for local Markdown attachments
	// The web surface calls cut only after the browser confirms the write.
	OnCopySelection func(token, plain, markdown, fragment string, assets []ClipboardAsset, cut func()) bool
	clipboard       clipboardState

	SlashExtensions   func() []SlashExtension
	SlashMenuRevision func() uint64

	// Selection floating toolbar & format popovers
	toolbarPop           string // "", "more", "palette", "link", "reactions", "comment"
	toolbarMoreIndex     int
	toolbarTarget        toolbarInputTarget
	toolbarInputHidden   bool
	toolbarTargetChanged bool
	linkInvalid          bool
	linkDraft            string
	linkInputHandle      ui.Handle
	linkFocusPending     bool
	commentDraft         string
	commentAnchor        *model.Annotation // original range before an outside press moves the caret
	commentHandle        ui.Handle
	commentFocusPending  bool
	// popTriggerPressed names the toolbar popover whose trigger the pointer
	// is pressing this frame, so the popover's outside-press dismissal does
	// not close it just before the trigger's click toggles it open again.
	popTriggerPressed string

	// Inline AI
	dataDir                 string
	promptStore             *inlinePromptStore
	aiDisabled              bool
	annotationsDisabled     bool
	inlineAIResponder       func(ctx, orig, draft, instruction string) string
	inlineAIStreamResponder func(ctx context.Context, ctxBefore, orig, draft, instruction string, onDelta func(string)) (string, error)
	inlineAI                *inlineAISession
	savedMarkdown           string
	diskFingerprint         atomic.Int64
	caretHidden             bool
	reactionPickerAnnotID   string
	detachedCompose         string
	codeUndoCmd             string

	// Find bar
	findOpen         bool
	findQuery        string
	findMatches      []findMatch
	findPlain        []string
	findMatchesRev   uint64
	findMatchesQuery string
	findCurrent      int
	findInputHandle  ui.Handle
	findFocusPending bool
	// findBarHidden 用在只读预览里：照常标出命中，但不画查找栏。
	findBarHidden bool
	// findInCapsule：查找画在宿主的标题栏胶囊里，这里不再画浮动的查找栏。
	findInCapsule bool
	// 输入法正在组字的内容（还没进 findQuery），胶囊按它留出宽度。
	findCompose   string
	findComposing bool
	findToggleAt  time.Time
	// Replace row of the find bar
	findReplace             string
	findReplaceOpen         bool
	findReplaceHandle       ui.Handle
	findReplaceFocusPending bool

	// Outline rail and preview in the editor's left margin.
	outlineMode     outlineOverlayMode
	outlineViewMode model.OutlineViewMode
	// externalFocus is true while an outer pane (such as the sidebar file tree
	// or its inline rename input) owns keyboard focus and must not have editor
	// window-level shortcuts steal or mutate document state.
	externalFocus          bool
	outlineHoverBlockID    model.BlockID
	outlineCardBlockID     model.BlockID
	outlinePreviews        outlinePreviewCache
	outlineLeaveAt         time.Time
	outlineListScroll      ui.ScrollState
	outlineFilter          string
	outlineInputHandle     ui.Handle
	outlinePanelHandle     ui.Handle
	outlineFocusPending    bool
	outlineSelectedBlockID model.BlockID
	outlineLastFilterQuery string
	outlineRevealPending   bool
	outlineInputComposing  bool
	frameCodeComposing     bool
	outlineJumpLockID      model.BlockID
	outlineJumpLockUntil   time.Time
	outlineLastClickedID   model.BlockID
	outlineSuppressBlockID model.BlockID
	outlineWakeUntil       time.Time
	outlineIdleFadeAt      time.Time
	outlineLastScrollY     float32
	outlineScrollInit      bool
	outlineLastFocusBlock  int
	outlineLastDocRev      uint64
	outlinePreferScroll    bool
	outlineRailHovered     bool
	outlineWasAwake        bool
	jump                   editorJump
	jumpAlpha              float32
	outlineForceNarrow     bool

	// Edge-float safe insets & scroll suppression
	edgeInsetLeft      float32
	edgeInsetRight     float32
	edgeLastScrollY    float32
	edgeScrollInit     bool
	edgeScrollQuietAt  time.Time
	hoverScrollQuietAt time.Time
	// lastScrollInputAt is the frame time of the last wheel or key input in
	// the body scroll; scrollInputSeen marks one since the last frame.
	scrollInputSeen   bool
	lastScrollInputAt time.Time
	// railWheelTo is where wheel notches over margin cards glide the body to.
	railWheelTo     float32
	bgStyle         BackgroundStyle
	blockDecorators []BlockDecorator
	blockViews      blockPreviewState
	sharedBlocks    *SharedBlocks

	// Annotations
	annotations           []*model.Annotation
	annotLoadedPath       string
	annotLoadFailed       bool                              // store unreadable: never write over it
	annotAppliedRaw       map[string]files.StoredAnnotation // applied annotations' stored body/rewrite, kept on re-save
	annotUnresolved       []files.StoredAnnotation          // stored entries whose anchor is not in this doc, written back verbatim
	annotationAIResponder func(docMarkdown string, pending []*model.Annotation) map[string]model.AnnotationReply
	annotGenCh            chan annotGenBatch
	annotMDOpts           markdown.Options
	annotMDKey            annotMDKey
	annotGenInFlight      int
	annotGenSeq           map[string]uint64
	annotVersionIdx       map[string]int
	annotThreadExpanded   map[string]bool
	annotCollapsed        map[string]bool
	annotDeleteID         string
	annotReview           *annotationReview
	annotInlineEditBlock  model.BlockID
	followupDrafts        map[string]*string
	annotExtraBottom      float32
	activeAnnotID         string
	hoveredAnnotID        string
	editingAnnotID        string
	editingAnnotText      string
	editingFocusPending   bool
	editingHandle         ui.Handle
	annotFlashID          string
	annotFlashAt          time.Time
	annotFlashAlpha       float32

	// Code block UI
	codeLangMenuBlock                model.BlockID
	codeLangScroll                   ui.ScrollState
	codeCopiedBlock                  model.BlockID
	codeCopiedUntil                  time.Time
	renderMarkdownCodeBlocks         bool
	OnRenderMarkdownCodeBlocksChange func(bool)

	fileEmbeds map[model.BlockID]*fileEmbed

	// MindMap block UI
	mindMapStates              map[model.BlockID]*mindmap.BlockState
	mindMapHistoryTarget       model.BlockID // hovered or fullscreen in the last rendered frame
	mindMapCfg                 mindmap.Config
	mindMapCfgSet              bool
	mindMapTutorialAutoShown   bool
	onMindMapTutorialSeen      func()
	onMindMapShortcutsSeen     func()
	onMindMapExportThemeChange func(string)
	mindMapAIHost              MindMapAIHost
	onNotify                   func(msg, tone string)

	// Callout block UI
	calloutMenuBlock model.BlockID
	calloutMenuIndex int

	// Image block UI
	frameImageToolbarBlock model.BlockID
	frameDeferredMutations []func()
	inBlockFlow            bool
	imagePopBlock          model.BlockID
	imagePopKind           string // "", "more", "alt", "size", "crop"
	imageAltDraft          string
	lightbox               bui.LightboxState
	imageAltHandle         ui.Handle
	imageMu                sync.Mutex
	imageCache             map[string]ui.ImageSource
	imageOrder             []string
	imageLastFrame         map[string]uint64
	imageAspect            map[string]float32
	imageFrameGen          uint64
	imageLoading           map[string]bool
	imageEpoch             uint64
	imageFailed            map[string]bool
	videoPlayers           map[string]*ui.VideoPlayer
	videoCtrlStates        map[string]*bui.VideoControlState
	videoAspect            map[string]float32
	videoLastFrame         map[string]uint64
	activeVideoSrc         string
	videoBytes             map[string]int64
	videoPosterCache       map[string]ui.ImageSource
	videoPosterLoading     map[string]bool
	videoPosterFailed      map[string]bool
	videoPlayRequested     map[string]bool
	previewMedia           func(src string, video, load bool) PreviewAsset
	flushRows              bool // 块行不加精简模式的左缩进，由宿主自己留边
	onPreviewMediaOpen     func(src string, isVideo bool)
	isPreviewMediaExpanded func(src string) (thisExpanded bool, anyLightboxOpen bool)
	videoFailed            map[string]bool
	mediaLoader            *mediaLoaderState
	imageDocRects          map[model.BlockID]ui.Rect
	imgResizeBlock         model.BlockID
	imgResizeStartPct      float32
	imgResizeCurPct        float32

	// Table block UI
	cellOffsetKey     tableCellKey
	cellOffsetRev     uint64
	cellOffset        int
	tableActiveBlock  model.BlockID
	tableActiveRow    int
	tableActiveCol    int
	tableTextSelBlock model.BlockID
	tableMenuBlock    model.BlockID
	tableMenuKind     string // "", "row", "col", "table", "cell"
	tableMenuIndex    int
	tableExtend       *tableExtendState
	tableResizeBlock  model.BlockID
	tableResizeCol    int
	tableResizeStartW float32
	tableResizeCurW   float32
	tableDragBlock    model.BlockID
	tableDragKind     string // "", "col", "row"
	tableDragIndex    int
	tableDragOrigin   int // pressed handle retains pointer capture while its item moves
	tableDragRev      uint64
	tableDragStartPt  ui.Point
	tableDragActive   bool
	tableDragMoved    bool

	// Drag reorder
	dragBlockID     model.BlockID
	dragOverIdx     int
	dragTargetIdx   int
	dragSlot        int
	dragAfter       bool
	dragIndent      int
	dragAboveIndent int // indent of the block just above the drop slot, -1 if none
	dragLevelKey    [2]int
	dragLevelOffset int
	dragCollapsed   bool
	dragSavedHeight float32
	dragDropIndent  int
	dragActive      bool
	dragCanceled    bool
	dragStartPt     ui.Point
	dragDropPending bool
	dragDropFrom    int
	dragDropTo      int

	// Layout & Scroll
	bodyScroll              ui.ScrollState
	pendingRestoreScrollY   float32
	hasPendingRestoreScroll bool
	pendingScrollFrames     int
	lastPersistedScrollY    float32
	lastScrollPersistAt     time.Time
	viewportWidth           float32
	fullBodyW               float32 // full-width body for this frame; 0 keeps the standard column
	viewportHeight          float32
	editorRect              ui.Rect
	scrollRect              ui.Rect
	rootHandle              ui.Handle
	detachedFocus           ui.Handle
	frameRoot               ui.Element
	frameTabChildFocused    bool
	overlayBtnRects         map[string]ui.Rect
	overlayPanelRects       map[string]ui.Rect
	annotRowHeights         map[string]float32
	frameAnnotations        annotationFrame
	// Inline path link async probe cache, per-frame hover tooltip & context menu lock
	pathProbeMu          sync.Mutex
	pathProbeCache       map[pathProbeKey]pathProbeEntry
	pathProbeInFlight    int
	pathProbeEpoch       uint64
	pathOpenSeq          uint64
	pathOpenInFlight     int
	pathScopeMu          sync.RWMutex
	pathScope            pathScopeAnchor
	framePathHover       *hoveredPathTooltip
	lastPressCanceled    bool
	lastPressComposing   bool
	lastPressCmdIntact   bool
	lastReleaseMods      ui.Modifiers
	lastReleaseValid     bool
	ctxMenuPtrValid      bool
	ctxMenuPtrWin        ui.Point
	ctxMenuLocked        bool
	ctxMenuLockedFromPtr bool
	ctxMenuLockedValid   bool
	ctxMenuLockedRaw     string
	ctxMenuLockedTarget  resolvedPathTarget
	ctxMenuLockedSel     Position
	ctxMenuOwnerKey      string
	ctxMenuSeq           uint64

	readOnly                 bool
	minimal                  bool
	compactGutter            bool
	embedded                 bool
	notePreview              bool
	previewPadTop            float32
	previewPadRight          float32
	previewPadBottom         float32
	previewPadLeft           float32
	previewMaxW              float32
	topPadOverride           float32
	minCanvasHeight          float32
	lastFormatColors         *model.LastFormatColors
	OnPickImages             func(blockID model.BlockID, replace bool)
	ExtraContextItems        func() []ContextMenuExtra
	OnOutlineViewModeChange  func(mode model.OutlineViewMode)
	OnLastFormatColorsChange func(colors model.LastFormatColors)

	// Inline note title
	inlineTitleEnabled      bool
	inlineTitleCallbacks    InlineTitleCallbacks
	inlineTitleDraft        string
	inlineTitleEditing      bool
	inlineTitleErr          string
	inlineTitleHandle       ui.Handle
	inlineTitleFocusPending bool
	inlineTitleSelectAll    bool
	inlineTitleFocusAtX     bool
	inlineTitleFocusX       float32
	inlineTitlePendingPaste string
	inlineTitleSelStart     int
	inlineTitleSelEnd       int
	inlineTitleInputRect    ui.Rect
	inlineTitleRect         ui.Rect
	inlineTitleHeight       float32
	inlineTitleScrolledPast bool
	inlineTitleSkipBlurOnce bool
	inlineTitleComposing    bool
	inlineTitleMouseIgnored bool
	inlineTitleWasFocused   bool
	inlineTitleFocusEntered bool
	// Web blocks (```web) ask the host for a native web view instead of
	// drawing the page themselves.
	OnWebView        func(blockID model.BlockID, spec WebSpec) (ui.NativeWebView, bool)
	OnWebAction      func(blockID model.BlockID, action WebAction)
	OnWebViewDrop    func(blockID model.BlockID)
	OnWebBlockPicker func(idx int)
	OnWebBlockEditor func(idx int, spec WebSpec)
	OnWebExpand      func(blockID model.BlockID)
	// WebViewsCovered reports that a modal is up over the note. Native web
	// views paint above the app's own drawing, so the editor stops mounting
	// them for as long as something covers the document.
	WebViewsCovered func() bool
	webViews        map[model.BlockID]ui.NativeWebView
	webAsked        map[model.BlockID]bool
	webRetryAt      map[model.BlockID]uint64
	webStarted      map[model.BlockID]bool
	webForced       map[model.BlockID]bool
	webEditing      map[model.BlockID]bool
	webAllowed      map[model.BlockID]string
	// webGateDismissed remembers a local-file prompt the reader waved off;
	// the card falls back to its explicit Load button until asked again.
	webGateDismissed map[model.BlockID]bool
	// Inline rename of the block's own name: which block, the text being
	// typed, and whether the field has had focus yet (so a first frame before
	// AutoFocus applies does not count as clicking away).
	webRename     map[model.BlockID]bool
	webRenameText string
	webRenameSeen map[model.BlockID]bool
	// The host pushes each page's load state; the card reads it instead of
	// asking a native view, which may have been recreated since last frame.
	webStatusMu sync.Mutex
	webStatus   map[model.BlockID]WebStatus
	// frame counts renders so a failed view request can back off.
	frame uint64

	// The favicon of a web block comes from the host (it owns the network);
	// OnWebIcon is asked during render and the result is cached in webIcons.
	OnWebIcon   func(blockID model.BlockID) ui.ImageSource
	webIcons    map[model.BlockID]ui.ImageSource
	webIconMu   sync.Mutex
	webLoc      map[model.BlockID]string
	webRailRect map[model.BlockID]ui.Rect
	webHeights  map[model.BlockID]float32
	webWidths   map[model.BlockID]float32
	webResize   map[model.BlockID]*webResizeState
	webCardRect map[model.BlockID]ui.Rect
	webWrapRect map[model.BlockID]ui.Rect

	// The page reports "the wheel kept going past my last pixel" through its
	// title; the host queues the distance here and the next frame spends it.
	webScrollMu      sync.Mutex
	webScrollPending float32
}

// ContextMenuExtra describes an extra item appended to the editor canvas context menu.
type ContextMenuExtra struct {
	Label    string
	Icon     ui.MenuIcon
	OnChoose func()
}

// NewSession constructs a Session for a note path and document.
func NewSession(notePath string, doc *model.Doc, codec model.MarkdownCodec, host model.WorkspaceHost) *Session {
	d := normalizeDoc(doc)
	s := &Session{
		notePath:                 notePath,
		inlineTitleDraft:         inlineTitleDisplayName(notePath),
		doc:                      d,
		codec:                    codec,
		host:                     host,
		focusedBlock:             defaultFocusedBlock(d),
		hoveredBlock:             -1,
		dragOverIdx:              -1,
		dragTargetIdx:            -1,
		dragSlot:                 -1,
		dragLevelKey:             [2]int{-2, -2},
		dragDropFrom:             -1,
		dragDropTo:               -1,
		mouseOriginBlock:         -1,
		blockHandles:             make(map[model.BlockID]ui.Handle),
		richInputs:               make(map[model.BlockID]*bui.RichInputState),
		tableInputs:              make(map[tableCellKey]*bui.RichInputState),
		blockDocRects:            make(map[model.BlockID]ui.Rect),
		blockTextDocRects:        make(map[model.BlockID]ui.Rect),
		tableCellDocRects:        make(map[tableCellKey]tableCellGeom),
		textLayoutCache:          make(map[model.BlockID]cachedBlockLayout),
		codeSyntaxCache:          make(map[model.BlockID]cachedCodeSyntax),
		codePreviewCache:         make(map[model.BlockID]cachedCodePreview),
		tableColCache:            make(map[model.BlockID]cachedTableCols),
		tableGridGeoms:           make(map[model.BlockID]tableGridGeom),
		tableHScrolls:            make(map[model.BlockID]*ui.ScrollState),
		docRev:                   1,
		folded:                   make(map[model.BlockID]bool),
		foldTails:                make(map[model.BlockID]model.BlockID),
		imageCache:               make(map[string]ui.ImageSource),
		imageLastFrame:           make(map[string]uint64),
		imageAspect:              make(map[string]float32),
		imageLoading:             make(map[string]bool),
		imageFailed:              make(map[string]bool),
		videoPlayers:             make(map[string]*ui.VideoPlayer),
		videoAspect:              make(map[string]float32),
		videoLastFrame:           make(map[string]uint64),
		videoFailed:              make(map[string]bool),
		videoPosterCache:         make(map[string]ui.ImageSource),
		videoPosterLoading:       make(map[string]bool),
		videoPosterFailed:        make(map[string]bool),
		videoPlayRequested:       make(map[string]bool),
		imageDocRects:            make(map[model.BlockID]ui.Rect),
		overlayBtnRects:          make(map[string]ui.Rect),
		overlayPanelRects:        make(map[string]ui.Rect),
		annotRowHeights:          make(map[string]float32),
		renderMarkdownCodeBlocks: DefaultRenderMarkdownCodeBlocks(),
		webViews:                 make(map[model.BlockID]ui.NativeWebView),
		webAsked:                 make(map[model.BlockID]bool),
		webRetryAt:               make(map[model.BlockID]uint64),
		webStarted:               make(map[model.BlockID]bool),
		webForced:                make(map[model.BlockID]bool),
		webLoc:                   make(map[model.BlockID]string),
		webEditing:               make(map[model.BlockID]bool),
		webAllowed:               make(map[model.BlockID]string),
		webGateDismissed:         make(map[model.BlockID]bool),
		webRename:                make(map[model.BlockID]bool),
		webRenameSeen:            make(map[model.BlockID]bool),
		webStatus:                make(map[model.BlockID]WebStatus),
		webIcons:                 make(map[model.BlockID]ui.ImageSource),
		webRailRect:              make(map[model.BlockID]ui.Rect),
		webHeights:               make(map[model.BlockID]float32),
		webWidths:                make(map[model.BlockID]float32),
		webResize:                make(map[model.BlockID]*webResizeState),
		webCardRect:              make(map[model.BlockID]ui.Rect),
		webWrapRect:              make(map[model.BlockID]ui.Rect),
	}
	s.docRevAtomic.Store(s.docRev)
	s.savedMarkdown = s.initialSavedMarkdown()
	s.initDefaultPathScope()
	s.restorePersistedViewState()
	return s
}

func (s *Session) initialSavedMarkdown() string {
	if s.doc != nil && s.doc.CleanVerified && s.doc.CleanRaw != "" {
		return s.doc.CleanRaw
	}
	return s.Markdown()
}

func (s *Session) bumpDocRev() {
	clear(s.readLayouts)
	s.selectionFormatCache = selectionFormat{}
	s.findPlain = nil
	s.docRev++
	s.docRevAtomic.Store(s.docRev)
}

func (s *Session) setDirty(v bool) {
	s.dirty = v
	s.dirtyAtomic.Store(v)
}

func normalizeDoc(doc *model.Doc) *model.Doc {
	if doc == nil {
		return model.NewEmptyDoc()
	}
	if len(doc.Blocks) == 0 {
		cp := doc.Clone()
		cp.Blocks = []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph}}
		return cp
	}
	for i := range doc.Blocks {
		if doc.Blocks[i].ID == 0 {
			doc.Blocks[i].ID = model.NewBlockID()
		}
	}
	return doc
}

func (s *Session) NotePath() string {
	return s.notePath
}

func (s *Session) SetNotePath(p string) {
	if p == s.notePath {
		return
	}
	old := s.notePath
	moveFoldMemory(old, p)
	if old != "" && p != "" {
		files.MoveNoteViewState(old, p)
	}
	s.notePath = p
	s.clipboard = clipboardState{}
	s.releaseEmbeds()
	if !s.inlineTitleEditing {
		s.inlineTitleDraft = inlineTitleDisplayName(p)
		s.inlineTitleErr = ""
	}
	s.resetMedia()
	s.resetPathProbeCache()
	s.refreshPathScopeOnNoteChange()
	s.onNotePathChanged(old, p)
}

func (s *Session) Doc() *model.Doc {
	s.syncMindMapLayoutsToDoc()
	return s.doc
}

func isMindMapBlock(b *model.Block) bool {
	return b != nil && b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mindmap"
}

// preserveBlockIDsOnReplace reuses BlockIDs from oldBlocks for matching blocks
// in newBlocks (exact matches via matchExternalBlocksPreserveIDs first, then
// pairing modified mindmap blocks so viewport/zoom/sheet/fold state survives
// Apply and Undo) while guaranteeing unique non-zero IDs across newBlocks.
func preserveBlockIDsOnReplace(oldBlocks, newBlocks []model.Block) {
	if len(oldBlocks) == 0 || len(newBlocks) == 0 {
		return
	}
	newOf := matchExternalBlocksPreserveIDs(oldBlocks, newBlocks)
	usedIDs := make(map[model.BlockID]bool, len(newBlocks))
	matchedOld := make([]bool, len(oldBlocks))
	matchedNew := make([]bool, len(newBlocks))

	assign := func(oldIdx, newIdx int) bool {
		id := oldBlocks[oldIdx].ID
		if id == 0 || usedIDs[id] {
			return false
		}
		newBlocks[newIdx].ID = id
		usedIDs[id] = true
		matchedOld[oldIdx] = true
		matchedNew[newIdx] = true
		return true
	}

	for i, j := range newOf {
		if j >= 0 {
			assign(i, j)
		}
	}

	pairMindMapsInRange := func(oLo, oHi, nLo, nHi int) {
		var oldMM, newMM []int
		for i := oLo; i < oHi; i++ {
			if !matchedOld[i] && isMindMapBlock(&oldBlocks[i]) {
				oldMM = append(oldMM, i)
			}
		}
		for j := nLo; j < nHi; j++ {
			if !matchedNew[j] && isMindMapBlock(&newBlocks[j]) {
				newMM = append(newMM, j)
			}
		}
		for k := 0; k < len(oldMM) && k < len(newMM); k++ {
			assign(oldMM[k], newMM[k])
		}
	}

	prevOld, prevNew := 0, 0
	for i, j := range newOf {
		if j < 0 {
			continue
		}
		if prevOld < i && prevNew < j {
			pairMindMapsInRange(prevOld, i, prevNew, j)
		}
		prevOld, prevNew = i+1, j+1
	}
	if prevOld < len(oldBlocks) && prevNew < len(newBlocks) {
		pairMindMapsInRange(prevOld, len(oldBlocks), prevNew, len(newBlocks))
	}
	pairMindMapsInRange(0, len(oldBlocks), 0, len(newBlocks))

	for j := range newBlocks {
		if matchedNew[j] {
			continue
		}
		if newBlocks[j].ID == 0 || usedIDs[newBlocks[j].ID] {
			newBlocks[j].ID = model.NewBlockID()
		}
		usedIDs[newBlocks[j].ID] = true
	}
}

func (s *Session) pruneMindMapStates() {
	if s == nil || len(s.mindMapStates) == 0 {
		return
	}
	live := make(map[model.BlockID]bool)
	if s.doc != nil {
		for i := range s.doc.Blocks {
			if isMindMapBlock(&s.doc.Blocks[i]) {
				live[s.doc.Blocks[i].ID] = true
			}
		}
	}
	for id, st := range s.mindMapStates {
		if !live[id] {
			if st != nil {
				st.CancelFullscreen()
				st.Dispose()
			}
			delete(s.mindMapStates, id)
		}
	}
	if s.mindMapHistoryTarget != 0 && !live[s.mindMapHistoryTarget] {
		s.mindMapHistoryTarget = 0
	}
}

func (s *Session) SetDoc(doc *model.Doc) {
	if s == nil {
		return
	}
	s.FlushAnnotationDrafts()
	s.flushPersistedViewState()
	var oldBlocks []model.Block
	if s.doc != nil && s.doc != doc {
		oldBlocks = s.doc.Blocks
	}
	next := normalizeDoc(doc)
	if len(oldBlocks) > 0 && len(next.Blocks) > 0 {
		preserveBlockIDsOnReplace(oldBlocks, next.Blocks)
	}
	s.doc = next
	s.pruneMindMapStates()
	s.setDirty(false)
	s.undoStack = nil
	s.redoStack = nil
	s.lastUndoAt = time.Time{}
	s.lastUndoKey = ""
	s.focusedBlock = defaultFocusedBlock(s.doc)
	s.hoveredBlock = -1
	s.selAnchor = Position{}
	s.selHead = Position{}
	s.focusPreventScroll = false
	s.multiSelFocusPending = false
	s.mouseMode = mouseSelNone
	s.mouseOriginBlock = -1
	s.mouseDragged = false
	s.pressJustBegan = false
	s.lastPressCmdIntact = false
	s.resetBlockDrag()
	s.firstLineDeleteArmed = false
	s.clearAutoConvertState()
	s.postEditCodeEdge = bui.RichCodeEdgeNone
	s.blockMenu = nil
	s.toolbarPop = ""
	s.cancelInlineAI()
	s.inlineAI = nil
	s.detachedCompose = ""
	s.codeUndoCmd = ""
	s.codeLangMenuBlock = 0
	s.calloutMenuBlock = 0
	s.calloutMenuIndex = 0
	s.imagePopBlock = 0
	s.imagePopKind = ""
	s.imgResizeBlock = 0
	s.resetTableExtend()
	s.tableMenuBlock = 0
	s.tableMenuKind = ""
	s.jump = editorJump{}
	s.resetOutlineState(true)
	s.annotations = nil
	s.annotLoadedPath = ""
	s.activeAnnotID = ""
	s.hoveredAnnotID = ""
	s.editingAnnotID = ""
	s.editingFocusPending = false
	s.commentDraft = ""
	s.commentAnchor, s.annotReview, s.annotDeleteID = nil, nil, ""
	s.annotFlashID = ""
	s.annotFlashAt = time.Time{}
	s.annotFlashAlpha = 0
	s.reactionPickerAnnotID = ""
	s.caretHidden = false
	s.toolbarMoreIndex = 0
	s.resetMedia()
	s.trailingPlus = false
	s.restoreFolds()
	s.restoreEmbedStates()
	s.restoreCodeShowSource()
	clear(s.foldTails)
	clear(s.richInputs)
	clear(s.tableInputs)
	clear(s.blockDocRects)
	clear(s.blockTextDocRects)
	clear(s.tableCellDocRects)
	clear(s.imageDocRects)
	s.hasCanvasOrigin = false
	clear(s.textLayoutCache)
	s.tablePointerLayout = cachedCellLayout{}
	clear(s.codeSyntaxCache)
	clear(s.codeVirtCache)
	clear(s.codePreviewCache)
	clear(s.tableColCache)
	clear(s.tableGridGeoms)
	clear(s.tableHScrolls)
	clear(s.blockIdxCache)
	s.blockIdxRev = 0
	s.bumpDocRev()
	s.virtReady = false
	clear(s.overlayBtnRects)
	clear(s.overlayPanelRects)
	clear(s.annotRowHeights)
	clear(s.annotGenSeq)
	clear(s.annotVersionIdx)
	clear(s.annotThreadExpanded)
	clear(s.annotCollapsed)
	s.annotInlineEditBlock = 0
	clear(s.followupDrafts)
	s.savedMarkdown = s.initialSavedMarkdown()
	s.ensureAnnotationsLoaded()
	if s.findOpen {
		s.recomputeFind(false)
	}
}

// ApplySourceDoc updates the document from source editing, preserving existing
// undo history and optionally recording the pre-source state as one undo step.
func (s *Session) ApplySourceDoc(doc *model.Doc, recordUndo bool, dirty bool) {
	if s == nil {
		return
	}
	prevSaved := s.savedMarkdown
	var prev undoSnapshot
	if recordUndo {
		prev = s.captureUndoSnapshot()
		if prev.FocusIdx < 0 && prev.Doc != nil && len(prev.Doc.Blocks) > 0 {
			prev.FocusIdx = 0
			prev.Anchor = Position{Block: 0, Offset: 0}
			prev.Head = Position{Block: 0, Offset: 0}
		}
	}
	if !recordUndo {
		s.expandTextUndo()
	}
	undo := s.undoStack
	s.SetDoc(doc)
	s.undoStack = undo
	if recordUndo {
		s.pushUndoSnapshot(prev)
	}
	s.setDirty(dirty)
	if dirty {
		s.savedMarkdown = prevSaved
	}
}

// Close releases native media handles and heavy caches held by a closed tab Session.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.FlushAnnotationDrafts()
	s.clipboard = clipboardState{}
	s.ClearCollabState()
	s.flushPersistedViewState()
	s.cancelInlineAI()
	s.disposeMindMaps()
	s.releaseEmbeds()
	clear(s.fileEmbeds)
	s.resetMedia()
	s.resetPathProbeCache()
	clear(s.textLayoutCache)
	s.tablePointerLayout = cachedCellLayout{}
	clear(s.codeSyntaxCache)
	clear(s.codeVirtCache)
	clear(s.codePreviewCache)
	clear(s.tableColCache)
	clear(s.blockIdxCache)
	s.undoStack = nil
	s.redoStack = nil
}

// ParkInactive pauses active media and clears transient UI state when a clean
// session moves into the warm session cache, keeping its parsed document,
// text-shaping cache, outline cache, scroll offset, and virtual height index intact.
func (s *Session) ParkInactive() {
	if s == nil {
		return
	}
	s.clipboard.pending, s.clipboard.paste = "", nil
	s.settleVirtDebt()
	s.flushPersistedViewState()
	s.closeTransientOverlays()
	s.ClearFocus()
	for _, p := range s.videoPlayers {
		if p != nil && p.Playing() {
			p.Pause()
		}
	}
	s.pauseMindMapTutorials()
	s.releaseEmbeds()
}

// TrimInactiveCaches drops decoded bitmaps and transient layout caches on background tabs
// while preserving document content, selection, and undo history.
func (s *Session) TrimInactiveCaches() {
	if s == nil {
		return
	}
	for _, p := range s.videoPlayers {
		if p != nil && p.Playing() {
			p.Pause()
		}
	}
	s.pauseMindMapTutorials()
	s.releaseEmbeds()
	s.imageMu.Lock()
	clear(s.imageCache)
	clear(s.imageLastFrame)
	s.imageOrder = nil
	s.imageMu.Unlock()
	s.resetVideoLoader()
	clear(s.videoLastFrame)
	clear(s.textLayoutCache)
	s.tablePointerLayout = cachedCellLayout{}
	clear(s.codeSyntaxCache)
	for _, st := range s.codeVirtCache {
		st.trim()
	}
}

func (s *Session) Dirty() bool {
	return s.dirtyAtomic.Load()
}

func (s *Session) DiskFingerprint() int64 {
	return s.diskFingerprint.Load()
}

func (s *Session) SetDiskFingerprint(version int64) {
	s.diskFingerprint.Store(version)
}

func (s *Session) DocRev() uint64 {
	return s.docRevAtomic.Load()
}

func (s *Session) MarkSaved() {
	s.setDirty(false)
	s.lastUndoKey = ""
	s.lastUndoAt = time.Time{}
	s.savedMarkdown = s.Markdown()
}

// MarkSavedIfUnchanged marks the session clean only if docRev still matches the snapshot that was written to disk.
func (s *Session) MarkSavedIfUnchanged(rev uint64, savedMD string) bool {
	if s.docRev != rev {
		return false
	}
	s.setDirty(false)
	s.lastUndoKey = ""
	s.lastUndoAt = time.Time{}
	s.savedMarkdown = savedMD
	return true
}

// SyncDiskSavedMarkdown records the Markdown text that was actually written to disk
// when the session moved to a newer docRev while a save was in flight, ensuring
// Dirty() reflects divergence from disk (never falsely reporting clean after Undo).
func (s *Session) SyncDiskSavedMarkdown(diskMD string) {
	s.savedMarkdown = diskMD
	s.setDirty(s.Markdown() != diskMD)
}

func (s *Session) ClearTransientOverlays() {
	s.closeTransientOverlays()
}

func (s *Session) IsBusy() bool {
	if s.inlineAI != nil && s.inlineAI.Status == aiStatusThinking {
		return true
	}
	for _, a := range s.annotations {
		if a != nil && a.RewriteBusy {
			return true
		}
	}
	return false
}

func (s *Session) CanUndo() bool {
	return len(s.undoStack) > 0
}

func (s *Session) CanRedo() bool {
	return len(s.redoStack) > 0
}

func (s *Session) FocusedBlockIndex() int {
	return s.focusedBlock
}

func (s *Session) FocusBlock(idx int) {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		s.focusedBlock = -1
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(s.doc.Blocks) {
		idx = len(s.doc.Blocks) - 1
	}
	s.focusedBlock = idx
	s.selAnchor = Position{Block: idx, Offset: 0}
	s.selHead = Position{Block: idx, Offset: 0}
	if s.needsDetachedSelectionFocus() {
		s.multiSelFocusPending = true
		s.focusPending = false
		s.selSyncPending = false
	} else {
		s.multiSelFocusPending = false
		s.focusPending = true
		s.focusPreventScroll = false
		s.selSyncPending = true
	}
	s.firstLineDeleteArmed = false
	s.caretHidden = false
	s.detachedCompose = ""
	s.codeUndoCmd = ""
	s.navCarry = false
}

func isEmptyDoc(doc *model.Doc) bool {
	if doc == nil || len(doc.Blocks) == 0 {
		return true
	}
	for i := range doc.Blocks {
		if !isPlainEmptyParagraph(&doc.Blocks[i]) {
			return false
		}
	}
	return true
}

func defaultFocusedBlock(doc *model.Doc) int {
	if isEmptyDoc(doc) {
		return 0
	}
	return -1
}

func (s *Session) isEmptyDocument() bool {
	return isEmptyDoc(s.doc)
}

// ClearFocus releases active block focus so non-empty notes render cleanly until clicked,
// while empty notes keep the first empty-line hint visible by default.
func (s *Session) ClearFocus() {
	s.focusedBlock = defaultFocusedBlock(s.doc)
	s.focusPending = false
	s.focusPreventScroll = false
	s.multiSelFocusPending = false
	s.selSyncPending = false
	s.firstLineDeleteArmed = false
	s.tableActiveBlock = 0
	s.detachedCompose = ""
	s.codeUndoCmd = ""
}

func (s *Session) FirstLineDeleteArmed() bool {
	return s.firstLineDeleteArmed
}

func (s *Session) HighlightedBlockID() model.BlockID {
	return s.jump.block
}

func (s *Session) IsFindOpen() bool {
	return s.findOpen
}

func (s *Session) hasVisibleFindBar() bool {
	return s.findOpen && !s.findBarHidden
}

func (s *Session) FindMatchCount() int {
	return len(s.findMatches)
}

func (s *Session) FindCurrentIndex() int {
	return s.findCurrent
}

func (s *Session) IsSlashMenuOpen() bool {
	return s.blockMenu != nil && s.blockMenu.Mode == menuSlash
}

func (s *Session) IsSelectionToolbarOpen() bool {
	if s.readOnly || !s.hasNonEmptySelection() || s.findOpen || s.inlineAI != nil {
		return false
	}
	a, b := s.orderedSelection()
	if s.selectionCoversWholeDoc(a, b) {
		return false
	}
	return s.selectionSupportsToolbar() && s.hasEnabledToolbarItems()
}

func (s *Session) Annotations() []*model.Annotation {
	s.ensureAnnotationsLoaded()
	out := make([]*model.Annotation, len(s.annotations))
	copy(out, s.annotations)
	return out
}

func (s *Session) SetOutlineForceNarrow(narrow bool) {
	s.outlineForceNarrow = narrow
}

// SetExternalFocus marks whether an external chrome pane (e.g. the sidebar file
// tree) currently holds keyboard focus so editor window-level shortcuts yield.
func (s *Session) SetExternalFocus(external bool) {
	if s == nil {
		return
	}
	s.externalFocus = external
}

func normalizeOutlineViewMode(mode model.OutlineViewMode) model.OutlineViewMode {
	switch mode {
	case model.OutlineViewCard, model.OutlineViewList:
		return mode
	default:
		return model.OutlineViewAuto
	}
}

// SetOutlineViewMode updates the preferred outline view without opening a closed overlay.
func (s *Session) SetOutlineViewMode(mode model.OutlineViewMode) {
	if s == nil {
		return
	}
	s.outlineViewMode = normalizeOutlineViewMode(mode)
}

// OutlineViewMode returns the current outline view preference.
func (s *Session) OutlineViewMode() model.OutlineViewMode {
	if s == nil {
		return model.OutlineViewAuto
	}
	return s.outlineViewMode
}

func normalizeLastFormatColors(colors *model.LastFormatColors) *model.LastFormatColors {
	if colors == nil {
		return nil
	}
	fg := theme.NormalizeFormatColorName(colors.TextColor, false)
	bg := theme.NormalizeFormatColorName(colors.BackgroundColor, true)
	if fg == "" && bg == "" {
		return nil
	}
	return &model.LastFormatColors{
		TextColor:       fg,
		BackgroundColor: bg,
	}
}

// SetLastFormatColors updates the remembered text and highlight colors used for
// right-click quick reuse on the selection toolbar palette button.
func (s *Session) SetLastFormatColors(colors *model.LastFormatColors) {
	if s == nil {
		return
	}
	s.lastFormatColors = normalizeLastFormatColors(colors)
}

// LastFormatColors returns a copy of the remembered text and highlight colors, or nil if unset.
func (s *Session) LastFormatColors() *model.LastFormatColors {
	if s == nil || s.lastFormatColors == nil {
		return nil
	}
	cp := *s.lastFormatColors
	return &cp
}

// RenderMarkdownCodeBlocks reports whether Markdown code blocks render in Block view.
func (s *Session) RenderMarkdownCodeBlocks() bool {
	if s == nil {
		return DefaultRenderMarkdownCodeBlocks()
	}
	return s.renderMarkdownCodeBlocks
}

// SetRenderMarkdownCodeBlocks switches Markdown code block rendering between source
// and Block view without marking the note dirty or recording undo history.
func (s *Session) SetRenderMarkdownCodeBlocks(enabled bool) {
	if s == nil || s.renderMarkdownCodeBlocks == enabled {
		return
	}
	s.renderMarkdownCodeBlocks = enabled
	if s.doc != nil {
		for i := range s.doc.Blocks {
			b := &s.doc.Blocks[i]
			if b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "markdown" {
				b.ShowSource = false
				if enabled && strings.TrimSpace(b.Code) != "" && s.focusedBlock == i {
					s.multiSelFocusPending = true
				}
			}
		}
	}
	s.virtIndex = nil
	clear(s.codeVirtCache)
	clear(s.codePreviewCache)
}

func (s *Session) toggleRenderMarkdownCodeBlocks() {
	if s == nil {
		return
	}
	next := !s.renderMarkdownCodeBlocks
	s.SetRenderMarkdownCodeBlocks(next)
	if s.OnRenderMarkdownCodeBlocksChange != nil {
		s.OnRenderMarkdownCodeBlocksChange(next)
	}
}

func (s *Session) isMarkdownBlockPreview(canon string) bool {
	// Markdown 代码块暂只支持源码查看，隐藏预览/源码切换。
	return false
}

func (s *Session) isCodeBlockPreviewable(canon, code string) bool {
	if s == nil {
		return codepreview.IsPreviewLanguage(canon)
	}
	return codepreview.IsPreviewLanguage(canon) || s.isMarkdownBlockPreview(canon) || s.pluginPreview(canon, code) != nil
}

func (s *Session) blockHandle(id model.BlockID) *ui.Handle {
	h, ok := s.blockHandles[id]
	if !ok {
		h = ui.Handle{}
		s.blockHandles[id] = h
	}
	return &h
}

func (s *Session) setBlockHandle(id model.BlockID, h ui.Handle) {
	s.blockHandles[id] = h
}

func (s *Session) richInputState(id model.BlockID) *bui.RichInputState {
	if s.richInputs == nil {
		s.richInputs = make(map[model.BlockID]*bui.RichInputState)
	}
	st, ok := s.richInputs[id]
	if !ok || st == nil {
		st = &bui.RichInputState{}
		s.richInputs[id] = st
	}
	return st
}

func (s *Session) tableInputState(key tableCellKey) *bui.RichInputState {
	if s.tableInputs == nil {
		s.tableInputs = make(map[tableCellKey]*bui.RichInputState)
	}
	st, ok := s.tableInputs[key]
	if !ok || st == nil {
		st = &bui.RichInputState{}
		s.tableInputs[key] = st
	}
	return st
}

func (s *Session) cloneAnnotations(src []*model.Annotation) []*model.Annotation {
	if len(src) == 0 {
		return nil
	}
	out := make([]*model.Annotation, len(src))
	for i, a := range src {
		if a == nil {
			continue
		}
		cp := *a
		cp.Reactions = slices.Clone(a.Reactions)
		cp.Thread = slices.Clone(a.Thread)
		out[i] = &cp
	}
	return out
}

func (s *Session) captureUndoSnapshot() undoSnapshot {
	snap := s.captureUndoState()
	snap.Doc = s.doc.Clone()
	return snap
}

// A line break or a change of block kind can shift a peer's insertion
// point. Rebase these independent commands using the original block order.
func (s *Session) captureLineUndo(idx int, cell tableCellKey) undoSnapshot {
	snap := s.captureBlockUndo(idx, cell)
	if snap.text != nil {
		snap.text.rebaseFull = true
	}
	return snap
}

// A split or join replaces one or two adjacent blocks. Store their
// previous contents and the IDs that must occupy their place at undo.
type spliceUndo struct {
	start    int
	length   int
	previous model.BlockID
	expected []model.BlockID
	before   *model.Doc
}

func (s *Session) captureSpliceUndo(start, count int, expected ...model.BlockID) undoSnapshot {
	if strings.Contains(s.doc.CleanRaw, "]:") {
		return s.captureUndoSnapshot()
	}
	snap := s.captureUndoState()
	part := *s.doc
	part.Blocks = part.Blocks[start : start+count]
	snap.splice = &spliceUndo{start: start, length: len(s.doc.Blocks) - count + len(expected), expected: expected, before: part.Clone()}
	if start > 0 {
		snap.splice.previous = s.doc.Blocks[start-1].ID
	}
	return snap
}

func (edit *spliceUndo) matches(doc *model.Doc) bool {
	if len(doc.Blocks) != edit.length || edit.start < 0 || edit.start+len(edit.expected) > len(doc.Blocks) ||
		edit.start > 0 && doc.Blocks[edit.start-1].ID != edit.previous {
		return false
	}
	for i, id := range edit.expected {
		if doc.Blocks[edit.start+i].ID != id {
			return false
		}
	}
	return true
}

func (edit *spliceUndo) apply(doc *model.Doc) {
	part := edit.before.Clone()
	part.Blocks = slices.Replace(doc.Blocks, edit.start, edit.start+len(edit.expected), part.Blocks...)
	*doc = *part
}

func (s *Session) captureTextUndo(idx int, cell tableCellKey) undoSnapshot {
	snap := s.captureUndoState()
	block := s.doc.Blocks[idx]
	var spans []model.Span
	if cell.BlockID != 0 {
		spans = slices.Clone(block.Table.Rows[cell.Row][cell.Col].Spans)
		block.Table = nil
	}
	snap.text = &textUndo{
		index:         idx,
		block:         block.Clone(),
		cell:          cell,
		cellSpans:     spans,
		cleanRaw:      s.doc.CleanRaw,
		cleanVerified: s.doc.CleanVerified,
		trailingLine:  s.doc.TrailingLine,
	}
	return snap
}

// A text input rule may turn a coalesced run into a structural change (---).
// Expand the original point in time before changing any other block.
func (s *Session) expandTextUndo() {
	if len(s.undoStack) == 0 {
		return
	}
	top := &s.undoStack[len(s.undoStack)-1]
	if top.text != nil {
		top.Doc = s.doc.Clone()
		top.text.apply(top.Doc)
		top.text = nil
	}
}

func (s *Session) captureUndoState() undoSnapshot {
	return undoSnapshot{
		FocusIdx:          s.focusedBlock,
		Anchor:            s.selAnchor,
		Head:              s.selHead,
		TableActiveBlock:  s.tableActiveBlock,
		TableActiveRow:    s.tableActiveRow,
		TableActiveCol:    s.tableActiveCol,
		TableTextSelBlock: s.tableTextSelBlock,
		Annotations:       s.cloneAnnotations(s.annotations),
		FoldTails:         cloneFoldTails(s.foldTails),
		ActiveAnnotID:     s.activeAnnotID,
		EditingAnnotID:    s.editingAnnotID,
		EditingAnnotText:  s.editingAnnotText,
		CommentDraft:      s.commentDraft,
		ToolbarPop:        s.toolbarPop,
	}
}

func (s *Session) pushUndoSnapshot(snap undoSnapshot) {
	s.undoStack = append(s.undoStack, snap)
	if drop := len(s.undoStack) - 200; drop > 0 {
		clear(s.undoStack[:drop])
		s.undoStack = s.undoStack[drop:]
	}
	s.redoStack = nil
	s.lastUndoKey = ""
	s.lastUndoAt = time.Time{}
}

func (s *Session) pushUndo() {
	s.pushUndoSnapshot(s.captureUndoSnapshot())
}

// The first edit of a reference-style document can rewrite sources in
// other blocks when markDirty expands definitions. Keep a full snapshot then.
func (s *Session) captureBlockUndo(idx int, cell tableCellKey) undoSnapshot {
	if strings.Contains(s.doc.CleanRaw, "]:") {
		return s.captureUndoSnapshot()
	}
	return s.captureTextUndo(idx, cell)
}

// changeBlock records an independent edit to one existing block. Operations
// that insert, remove or reorder blocks must use a full snapshot instead.
func (s *Session) changeBlock(idx int, change func(*model.Block)) {
	b := &s.doc.Blocks[idx]
	before, rev := *b, s.docRev
	s.pushUndoSnapshot(s.captureBlockUndo(idx, tableCellKey{}))
	change(b)
	b.Dirty = true
	b.CleanSource = ""
	s.markDirty()
	s.reuseTextEditIndexes(idx, b, before, rev)
}

const textUndoCoalesceWindow = 600 * time.Millisecond

func (s *Session) pushTextUndo(idx int, cell tableCellKey, key string, continuation bool) {
	if continuation {
		if n := len(s.undoStack); n != 0 {
			if edit := s.undoStack[n-1].text; edit != nil && (edit.index != idx || edit.cell != cell) {
				s.expandTextUndo()
			}
		}
		return
	}
	now := time.Now()
	if !testing.Testing() &&
		key != "" &&
		key == s.lastUndoKey &&
		len(s.undoStack) > 0 &&
		len(s.redoStack) == 0 &&
		!s.lastUndoAt.IsZero() &&
		now.Sub(s.lastUndoAt) <= textUndoCoalesceWindow {
		s.lastUndoAt = now
		return
	}
	s.pushUndoSnapshot(s.captureBlockUndo(idx, cell))
	s.lastUndoKey = key
	s.lastUndoAt = now
}

func (s *Session) Undo() bool {
	return s.stepHistory(&s.undoStack, &s.redoStack)
}

func (s *Session) stepHistory(from, to *[]undoSnapshot) bool {
	n := len(*from)
	if n == 0 {
		return false
	}
	target := (*from)[n-1]
	var reverse undoSnapshot
	if edit := target.text; edit != nil {
		if edit.index >= len(s.doc.Blocks) || s.doc.Blocks[edit.index].ID != edit.block.ID {
			return false
		}
		if key := edit.cell; key.BlockID != 0 {
			t := s.doc.Blocks[edit.index].Table
			if t == nil || key.Row >= len(t.Rows) || key.Col >= len(t.Rows[key.Row]) {
				return false
			}
		}
		reverse = s.captureTextUndo(edit.index, edit.cell)
		reverse.text.rebaseFull = edit.rebaseFull
	} else if edit := target.splice; edit != nil {
		if !edit.matches(s.doc) {
			return false
		}
		ids := make([]model.BlockID, len(edit.before.Blocks))
		for i := range ids {
			ids[i] = edit.before.Blocks[i].ID
		}
		reverse = s.captureSpliceUndo(edit.start, len(edit.expected), ids...)
	} else {
		reverse = s.captureUndoSnapshot()
	}
	if m := target.mindMap; m != nil {
		if st := s.mindMapStates[m.block]; st != nil {
			reverse.mindMap = &mindMapUndo{block: m.block, selection: st.HistorySelection()}
		}
	}
	s.lastUndoKey = ""
	s.lastUndoAt = time.Time{}
	*to = append(*to, reverse)
	(*from)[n-1] = undoSnapshot{}
	*from = (*from)[:n-1]
	s.restoreSnapshot(target)
	s.restoreMindMapSelection(target.mindMap)
	return true
}

func (s *Session) restoreMindMapSelection(m *mindMapUndo) {
	if m == nil {
		return
	}
	if i := s.blockIndexByID(m.block); i >= 0 && i < len(s.doc.Blocks) && isMindMapBlock(&s.doc.Blocks[i]) {
		st := s.mindMapState(m.block)
		st.SyncSource(s.doc.Blocks[i].Code, s.effectiveMindMapConfig())
		st.RestoreHistorySelection(m.selection)
	}
}

// HostEditRollback captures pre-edit document, undo/redo history, and
// annotation/popup state so a failed host-driven edit can roll back completely
// without losing prior Undo/Redo history (even at the 200-step undo cap) or
// in-progress annotation drafts and popups.
type HostEditRollback struct {
	valid                 bool
	preEditSnap           undoSnapshot
	prevUndo              []undoSnapshot
	prevRedo              []undoSnapshot
	prevLastUndoKey       string
	prevLastUndoAt        time.Time
	prevWasClean          bool
	prevSavedMarkdown     string
	activeAnnotID         string
	editingAnnotID        string
	editingAnnotText      string
	commentDraft          string
	toolbarPop            string
	reactionPickerAnnotID string
	annotFlashID          string
	annotFlashAt          time.Time
	annotFlashAlpha       float32
	tableActiveBlock      model.BlockID
	tableActiveRow        int
	tableActiveCol        int
}

// CaptureHostEditRollback snapshots reversible session state before a host-driven edit.
func (s *Session) CaptureHostEditRollback() HostEditRollback {
	var undoCopy []undoSnapshot
	if s.undoStack != nil {
		undoCopy = make([]undoSnapshot, len(s.undoStack))
		copy(undoCopy, s.undoStack)
	}
	var redoCopy []undoSnapshot
	if s.redoStack != nil {
		redoCopy = make([]undoSnapshot, len(s.redoStack))
		copy(redoCopy, s.redoStack)
	}
	return HostEditRollback{
		valid:                 true,
		preEditSnap:           s.captureUndoSnapshot(),
		prevUndo:              undoCopy,
		prevRedo:              redoCopy,
		prevLastUndoKey:       s.lastUndoKey,
		prevLastUndoAt:        s.lastUndoAt,
		prevWasClean:          !s.dirty,
		prevSavedMarkdown:     s.savedMarkdown,
		activeAnnotID:         s.activeAnnotID,
		editingAnnotID:        s.editingAnnotID,
		editingAnnotText:      s.editingAnnotText,
		commentDraft:          s.commentDraft,
		toolbarPop:            s.toolbarPop,
		reactionPickerAnnotID: s.reactionPickerAnnotID,
		annotFlashID:          s.annotFlashID,
		annotFlashAt:          s.annotFlashAt,
		annotFlashAlpha:       s.annotFlashAlpha,
		tableActiveBlock:      s.tableActiveBlock,
		tableActiveRow:        s.tableActiveRow,
		tableActiveCol:        s.tableActiveCol,
	}
}

// RollbackHostEdit reverts the edit pushed since rb was captured and restores
// prior Undo/Redo history and in-progress annotation/popup state verbatim.
func (s *Session) RollbackHostEdit(rb HostEditRollback) bool {
	if !rb.valid {
		return false
	}
	s.restoreSnapshot(rb.preEditSnap)
	s.restoreMindMapSelection(rb.preEditSnap.mindMap)
	if rb.prevUndo != nil {
		s.undoStack = make([]undoSnapshot, len(rb.prevUndo))
		copy(s.undoStack, rb.prevUndo)
	} else {
		s.undoStack = nil
	}
	if rb.prevRedo != nil {
		s.redoStack = make([]undoSnapshot, len(rb.prevRedo))
		copy(s.redoStack, rb.prevRedo)
	} else {
		s.redoStack = nil
	}
	s.lastUndoKey = rb.prevLastUndoKey
	s.lastUndoAt = rb.prevLastUndoAt
	s.activeAnnotID = rb.activeAnnotID
	s.editingAnnotID = rb.editingAnnotID
	s.editingAnnotText = rb.editingAnnotText
	s.commentDraft = rb.commentDraft
	s.toolbarPop = rb.toolbarPop
	if s.toolbarInputOpen() {
		s.toolbarTarget = s.currentToolbarTarget()
		if s.toolbarPop == "comment" {
			s.commentAnchor = s.newAnnotationAnchor()
		}
	}
	s.reactionPickerAnnotID = rb.reactionPickerAnnotID
	s.annotFlashID = rb.annotFlashID
	s.annotFlashAt = rb.annotFlashAt
	s.annotFlashAlpha = rb.annotFlashAlpha
	s.tableActiveBlock = rb.tableActiveBlock
	s.tableActiveRow = rb.tableActiveRow
	s.tableActiveCol = rb.tableActiveCol
	if s.editingAnnotID != "" {
		s.editingFocusPending = true
	}
	s.multiSelFocusPending = s.needsDetachedSelectionFocus()
	s.focusPending = !s.multiSelFocusPending
	s.selSyncPending = !s.multiSelFocusPending
	s.savedMarkdown = rb.prevSavedMarkdown
	if rb.prevWasClean {
		s.setDirty(false)
		s.savedMarkdown = s.Markdown()
	} else {
		s.setDirty(true)
	}
	return true
}

// RevertLastUndo restores the most recent undo snapshot without recording the
// reverted state on the redo stack (used when a host-driven edit fails to save
// and must roll back cleanly without resurfacing on Redo or losing in-progress
// annotation drafts).
func (s *Session) RevertLastUndo() bool {
	if len(s.undoStack) == 0 {
		return false
	}
	prev := s.undoStack[len(s.undoStack)-1]
	if prev.splice != nil && !prev.splice.matches(s.doc) {
		return false
	}
	s.lastUndoKey = ""
	s.lastUndoAt = time.Time{}
	s.undoStack[len(s.undoStack)-1] = undoSnapshot{}
	s.undoStack = s.undoStack[:len(s.undoStack)-1]
	s.redoStack = nil
	s.restoreSnapshot(prev)
	s.activeAnnotID = prev.ActiveAnnotID
	s.editingAnnotID = prev.EditingAnnotID
	s.editingAnnotText = prev.EditingAnnotText
	s.commentDraft = prev.CommentDraft
	if prev.ToolbarPop == "comment" {
		s.toolbarPop = prev.ToolbarPop
		s.toolbarTarget = s.currentToolbarTarget()
		s.commentAnchor = s.newAnnotationAnchor()
	}
	if s.editingAnnotID != "" {
		s.editingFocusPending = true
	}
	return true
}

func (s *Session) Redo() bool {
	return s.stepHistory(&s.redoStack, &s.undoStack)
}

func (s *Session) restoreSnapshot(snap undoSnapshot) {
	var before model.Block
	if edit := snap.text; edit != nil {
		doc := *s.doc
		before = doc.Blocks[edit.index]
		edit.apply(&doc)
		s.doc = &doc
	} else if edit := snap.splice; edit != nil {
		doc := *s.doc
		edit.apply(&doc)
		s.doc = &doc
		s.noteVirtSplice(edit.start)
	} else {
		s.doc = normalizeDoc(snap.Doc)
	}
	s.focusedBlock = snap.FocusIdx
	if s.focusedBlock >= len(s.doc.Blocks) {
		s.focusedBlock = len(s.doc.Blocks) - 1
	}
	s.selAnchor = snap.Anchor
	s.selHead = snap.Head
	s.tableActiveBlock = snap.TableActiveBlock
	s.tableActiveRow = snap.TableActiveRow
	s.tableActiveCol = snap.TableActiveCol
	s.tableTextSelBlock = snap.TableTextSelBlock
	if s.tableActiveBlock != 0 {
		found := false
		for i := range s.doc.Blocks {
			blk := &s.doc.Blocks[i]
			if blk.ID == s.tableActiveBlock && blk.Kind == model.BlockTable && blk.Table != nil && len(blk.Table.Rows) > 0 && len(blk.Table.Rows[0]) > 0 {
				s.tableActiveRow = clampInt(s.tableActiveRow, 0, len(blk.Table.Rows)-1)
				s.tableActiveCol = clampInt(s.tableActiveCol, 0, len(blk.Table.Rows[s.tableActiveRow])-1)
				found = true
				break
			}
		}
		if !found {
			s.tableActiveBlock = 0
		}
	}
	if !s.hasNonEmptySelection() && s.focusedBlock >= 0 && s.focusedBlock < len(s.doc.Blocks) {
		if blk := &s.doc.Blocks[s.focusedBlock]; blk.Kind == model.BlockTable && s.tableActiveBlock != blk.ID {
			s.syncCollapsedTableCellFocus(s.selHead)
		}
	}
	s.annotations = s.cloneAnnotations(snap.Annotations)
	clear(s.foldTails)
	for k, v := range snap.FoldTails {
		s.foldTails[k] = v
	}
	s.trailingPlus = false
	s.bumpDocRev()
	s.virtReady = false
	if edit := snap.text; edit != nil {
		s.reuseTextEditIndexes(edit.index, &s.doc.Blocks[edit.index], before, s.docRev-1)
	}
	if cmp, ok := s.codec.(interface {
		MatchesSerialized(*model.Doc, string) bool
	}); ok && s.doc.CleanRaw == "" && len(s.doc.Blocks) > 256 {
		s.setDirty(!cmp.MatchesSerialized(s.doc, s.savedMarkdown))
	} else {
		s.setDirty(s.initialSavedMarkdown() != s.savedMarkdown)
	}
	s.multiSelFocusPending = s.needsDetachedSelectionFocus()
	s.focusPending = !s.multiSelFocusPending
	s.selSyncPending = !s.multiSelFocusPending
	s.caretHidden = false
	s.resetBlockDrag()
	s.firstLineDeleteArmed = false
	s.clearAutoConvertState()
	s.postEditCodeEdge = bui.RichCodeEdgeNone
	s.blockMenu = nil
	s.toolbarPop = ""
	s.toolbarMoreIndex = 0
	s.commentDraft = ""
	s.commentAnchor, s.annotReview, s.annotDeleteID = nil, nil, ""
	s.editingAnnotID = ""
	s.editingAnnotText = ""
	s.editingFocusPending = false
	s.annotFlashID = ""
	s.annotFlashAt = time.Time{}
	s.annotFlashAlpha = 0
	s.reactionPickerAnnotID = ""
	s.cancelInlineAI()
	s.inlineAI = nil
	s.detachedCompose = ""
	s.codeUndoCmd = ""
	s.calloutMenuBlock = 0
	s.imgResizeBlock = 0
	s.resetTableExtend()
	s.persistAnnotations()
	if s.findOpen {
		s.recomputeFind(false)
	}
}

func (s *Session) markDirty() {
	s.setDirty(true)
	s.bumpDocRev()
	if s.doc != nil {
		if s.doc.References == nil && s.doc.CleanRaw != "" && strings.Contains(s.doc.CleanRaw, "]:") && s.codec != nil {
			if exp, ok := s.codec.(interface{ ExpandBlockRefCleanSources([]model.Block, string) }); ok {
				exp.ExpandBlockRefCleanSources(s.doc.Blocks, s.doc.CleanRaw)
			}
		}
		s.doc.CleanRaw = ""
		s.doc.CleanVerified = false
	}
}

func (s *Session) orderedSelection() (Position, Position) {
	return orderedPositions(s.selAnchor, s.selHead)
}

func orderedPositions(a, b Position) (Position, Position) {
	if a.Block > b.Block || (a.Block == b.Block && a.Offset > b.Offset) {
		return b, a
	}
	return a, b
}

func (s *Session) hasNonEmptySelection() bool {
	a, b := s.orderedSelection()
	if s.doc == nil || a.Block < 0 || b.Block >= len(s.doc.Blocks) {
		return false
	}
	if a.Block != b.Block {
		return true
	}
	return a.Offset < b.Offset
}

func (s *Session) clampPos(p Position) Position {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return Position{Block: 0, Offset: 0}
	}
	if p.Block < 0 {
		p.Block = 0
	}
	if p.Block >= len(s.doc.Blocks) {
		p.Block = len(s.doc.Blocks) - 1
	}
	rlen := s.blockSelectionLen(p.Block)
	if p.Offset < 0 {
		p.Offset = 0
	}
	if p.Offset > rlen {
		p.Offset = rlen
	}
	return p
}

// CollapseSelectionToEnd collapses any active non-empty selection to its end
// position without deleting selected text, so subsequent inserts append after
// the selection instead of replacing it.
func (s *Session) CollapseSelectionToEnd() {
	if !s.hasNonEmptySelection() {
		return
	}
	_, b := s.orderedSelection()
	s.SelectRange(b.Block, b.Offset, b.Block, b.Offset)
	s.syncCollapsedTableCellFocus(b)
}

func (s *Session) SelectRange(startBlock, startOff, endBlock, endOff int) {
	s.tableTextSelBlock = 0
	s.selAnchor = s.clampPos(Position{Block: startBlock, Offset: startOff})
	s.selHead = s.clampPos(Position{Block: endBlock, Offset: endOff})
	s.focusedBlock = s.selHead.Block
	if s.needsDetachedSelectionFocus() {
		s.multiSelFocusPending = true
		s.focusPending = false
		s.selSyncPending = false
	} else {
		s.multiSelFocusPending = false
		s.selSyncPending = true
	}
	s.firstLineDeleteArmed = false
	s.caretHidden = false
	s.detachedCompose = ""
	s.codeUndoCmd = ""
}

func (s *Session) hasAnyOverlayOpen() bool {
	return s.hasBlockingOverlay() || s.hasNonEmptySelection()
}

func (s *Session) hasMenuPopupOpen() bool {
	return s.annotReview != nil || s.blockMenu != nil ||
		(s.toolbarPop != "" && s.toolbarPop != "link") ||
		s.codeLangMenuBlock != 0 ||
		s.calloutMenuBlock != 0 ||
		(s.tableMenuBlock != 0 && s.tableMenuKind != "")
}

func (s *Session) hasNonOutlineBlockingOverlay() bool {
	return s.annotReview != nil || s.annotDeleteID != "" || s.blockMenu != nil ||
		s.searchPicker != nil ||
		s.toolbarPop != "" ||
		s.inlineAI != nil ||
		s.hasVisibleFindBar() ||
		s.codeLangMenuBlock != 0 ||
		s.calloutMenuBlock != 0 ||
		s.imagePopKind != "" ||
		(s.tableMenuBlock != 0 && s.tableMenuKind != "") ||
		s.editingAnnotID != "" ||
		s.reactionPickerAnnotID != "" ||
		s.lightbox.Open
}

func (s *Session) hasBlockingOverlay() bool {
	return s.hasNonOutlineBlockingOverlay() ||
		s.outlineMode == outlineModeHoverCard ||
		s.outlineMode == outlineModePanel
}

func (s *Session) closeTransientOverlays() {
	s.FlushAnnotationDrafts()
	s.annotReview, s.annotDeleteID = nil, ""
	s.blockMenu = nil
	s.searchPicker = nil
	if s.toolbarPop != "comment" {
		s.toolbarPop = ""
	}
	s.toolbarMoreIndex = 0
	s.codeLangMenuBlock = 0
	s.calloutMenuBlock = 0
	s.calloutMenuIndex = 0
	s.imagePopBlock = 0
	s.imagePopKind = ""
	s.tableMenuBlock = 0
	s.tableMenuKind = ""
	s.activeAnnotID = ""
	s.editingAnnotID = ""
	s.editingFocusPending = false
	s.annotFlashID = ""
	s.annotFlashAt = time.Time{}
	s.annotFlashAlpha = 0
	s.reactionPickerAnnotID = ""
	s.trailingPlus = false
	s.closeOutline(0)
}

// closeNonAnnotationOverlays dismisses geometric popups without committing or
// discarding any in-progress annotation edit or comment draft.
func (s *Session) closeNonAnnotationOverlays() {
	s.blockMenu = nil
	s.searchPicker = nil
	if s.toolbarPop != "comment" {
		s.toolbarPop = ""
	}
	s.toolbarMoreIndex = 0
	s.codeLangMenuBlock = 0
	s.calloutMenuBlock = 0
	s.calloutMenuIndex = 0
	s.imagePopBlock = 0
	s.imagePopKind = ""
	s.tableMenuBlock = 0
	s.tableMenuKind = ""
	s.reactionPickerAnnotID = ""
	s.trailingPlus = false
	s.closeOutline(0)
}

func (s *Session) blockIndexByID(id model.BlockID) int {
	if s.doc == nil || id == 0 {
		return -1
	}
	blocks := s.doc.Blocks
	// A cached slot that still holds this block is right whatever was edited
	// elsewhere; also try it shifted by however many blocks came or went.
	if idx, ok := s.blockIdxCache[id]; ok {
		for _, at := range [2]int{idx, idx + len(blocks) - len(s.blockIdxCache)} {
			if at >= 0 && at < len(blocks) && blocks[at].ID == id {
				return at
			}
		}
	}
	if s.blockIdxCache != nil && s.blockIdxRev == s.docRev && len(s.blockIdxCache) == len(blocks) {
		if idx, ok := s.blockIdxCache[id]; ok && idx >= 0 && idx < len(blocks) && blocks[idx].ID == id {
			return idx
		}
		if _, ok := s.blockIdxCache[id]; !ok {
			return -1
		}
	}
	// IDs assigned while parsing are often consecutive. Verify a direct
	// lookup from either end before building a map for the entire note.
	if n := len(blocks); n > 0 {
		if off := id - blocks[0].ID; off < model.BlockID(n) && blocks[off].ID == id {
			return int(off)
		}
		if off := blocks[n-1].ID - id; off < model.BlockID(n) && blocks[n-1-int(off)].ID == id {
			return n - 1 - int(off)
		}
	}
	if s.blockIdxCache == nil {
		s.blockIdxCache = make(map[model.BlockID]int, len(blocks))
	} else {
		clear(s.blockIdxCache)
	}
	found := -1
	for i := range blocks {
		bid := blocks[i].ID
		s.blockIdxCache[bid] = i
		if bid == id {
			found = i
		}
	}
	s.blockIdxRev = s.docRev
	return found
}

func (s *Session) numberedListIndex(idx int) int {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return 1
	}
	target := &s.doc.Blocks[idx]
	if target.Kind != model.BlockNumbered {
		return 1
	}
	if target.ListIndex > 1 {
		return target.ListIndex
	}
	n := 1
	for i := idx - 1; i >= 0; i-- {
		b := &s.doc.Blocks[i]
		if b.Kind == model.BlockParagraph && b.Indent == 0 && len(b.Spans) == 0 {
			continue
		}
		if b.Indent > target.Indent {
			continue
		}
		if b.Indent < target.Indent {
			break
		}
		if b.Kind != model.BlockNumbered {
			break
		}
		n++
		if b.ListIndex > 1 {
			return n + b.ListIndex - 1
		}
	}
	return n
}

func (s *Session) isBlockHiddenByFold(idx int) bool {
	if s.doc == nil || len(s.folded) == 0 || idx <= 0 || idx >= len(s.doc.Blocks) {
		return false
	}
	// The per-frame table already holds the answer unless a drag also hides rows.
	if len(s.frameBlocks) == len(s.doc.Blocks) && s.frameBlocksRev == s.docRev && s.frameBlocksDragKey == 0 &&
		s.frameBlocksFoldSig == s.foldFingerprint() {
		return s.frameBlocks[idx].Hidden
	}
	for hIdx := 0; hIdx < idx; hIdx++ {
		head := &s.doc.Blocks[hIdx]
		if !head.Kind.IsHeading() || !s.folded[head.ID] {
			continue
		}
		if idx < s.foldSectionEnd(hIdx) && !s.tailReveals(hIdx, idx) {
			return true
		}
	}
	return false
}

func (s *Session) headingSectionChildCount(idx int) int {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return 0
	}
	if !s.doc.Blocks[idx].Kind.IsHeading() {
		return 0
	}
	return max(s.foldSectionEnd(idx)-idx-1, 0)
}

func (s *Session) toggleFold(id model.BlockID) {
	delete(s.foldTails, id)
	if s.folded[id] {
		delete(s.folded, id)
	} else {
		s.folded[id] = true
	}
	s.rememberFolds()
}

func (s *Session) requestRedraw() {
	if s.host != nil {
		s.host.RequestRedraw()
	}
}

func (s *Session) notifyFocusBlock(idx int) {
	s.focusedBlock = idx
	s.focusPending = true
	s.firstLineDeleteArmed = false
	s.caretHidden = false
	s.detachedCompose = ""
	s.codeUndoCmd = ""
}
