package mindmap

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// NoteCandidate represents a notebook file selectable in the Link-to-Note picker.
type NoteCandidate struct {
	Title       string
	RelPath     string
	DisplayPath string
}

// Callbacks bridges mindmap block actions back to the host editor and workspace.
type Callbacks struct {
	PeerSelections    []PeerSelection
	LocalClientID     string
	allPeerSelections []PeerSelection
	outlinePeers      map[int][]PeerNodePresence
	OnChange          func(newMarkdown string)
	OnUndo            func()
	OnRedo            func()
	CanUndo           func() bool
	CanRedo           func() bool
	OnOpenLink        func(target string)
	OnCheckLinkStatus func(target string) LinkStatus
	OnListNotes       func() []NoteCandidate
	OnPickImportFile  func(onImported func(root *Node, report ImportReport))
	OnSaveExportFile  func(defaultName, ext string, data []byte, onDone func(savedPath string, err error))
	OnNotify          func(msg, tone string)
	OnRequestFocus    func()
	OnDocumentScroll  func(ui.InputEvent) bool
	OnHostNavKey      func(key ui.Key, mods ui.Modifiers) bool
	OnTutorialSeen    func()
	OnShortcutsSeen   func()
	AIOpen            bool
	AIShortcut        string
	OnToggleAI        func()
	RightOverlayInset float32
	BlockEscape       bool
	ReadOnly          bool
}

// DiffCallbacks bridges read-only diff mindmap interactions back to the host review card.
type DiffCallbacks struct {
	OnDecision       func(sheetIdx int, entryID int, dec DiffDecision)
	OnSheet          func(sheetIdx int)
	OnDocumentScroll func(ui.InputEvent) bool
}

// BlockState keeps all interactive runtime state for one mindmap block.
type BlockState struct {
	workspace
	Root        *Node
	NextID      int
	LastSource  string
	SelectedID  int
	SelectedIDs map[int]bool
	HoveredID   int
	HoveredHit  HitKind
	foldButtonID int // Selected node that shows its collapse (−) button without hover.
	View        ViewMode
	Layout      LayoutMode
	LayoutSet   bool
	Fullscreen  bool

	Camera               Camera
	CameraInit           bool
	gestureUntil         time.Time
	AutoFitPending       bool
	EnsureVisiblePending bool
	LastCanvasW          float32
	LastCanvasH          float32
	Measure              MeasureCache

	layoutCacheValid       bool
	layoutCacheRoot        *Node
	layoutCacheMode        LayoutMode
	layoutCacheFontEpoch   uint64
	layoutCacheHasMeasurer bool
	layoutCacheOverrideID  int
	layoutCacheOverrideTxt string
	layoutCacheTreeHash    uint64
	layoutCacheNodeCount   int
	layoutCacheDiffEpoch   uint64
	layoutCacheBounds      Bounds
	scene                  *sceneIndex

	diffEpoch        uint64
	diffLastPtr      *MapDiff
	diffLastSheetIdx int

	Panning         bool
	PanLastX        float32
	PanLastY        float32
	SpaceHeld       bool
	SpaceUsedForPan bool
	panButton       int
	panStartX       float32
	panStartY       float32

	BoxSelecting bool
	BoxAdditive  bool
	BoxStartX    float32
	BoxStartY    float32
	BoxCurrX     float32
	BoxCurrY     float32

	DragNodeID    int
	dragFrame                []*Node
	dragOpened               []*Node
	dragCamera               Camera
	dragHoverID              int
	dragHoverSince, dragTick time.Time
	editAt                   *ui.Point
	foldAnchor    *Node
	hoveredMarkID string
	DragActive    bool
	DragStartX    float32
	DragStartY    float32
	DragCurrX     float32
	DragCurrY     float32
	DragTargetID  int
	DragPos       DragDropPos

	// Central-topic drag on a multi-topic canvas (moves the whole tree).
	TopicDragID     int
	TopicDragActive bool
	topicDrag       topicDragState
	// releaselessMoves counts consecutive button-up moves during a gesture; one can
	// precede a normal release, so only a second one means the release was lost.
	releaselessMoves int

	lastKeyMod        ui.Modifiers
	ComposeText       string
	LastCanvasFocused bool
	lastHasFocus      bool

	EditingID                int
	EditSeq                  int
	EditDraft                string
	EditCompose              string
	editLastLayoutText       string
	EditFresh                bool
	EditSelectAll            bool
	EditFocusPending         bool
	EditInsertNewlinePending bool
	EditHandle               ui.Handle

	linkStatusCache   map[string]LinkStatus
	linkStatusChecked time.Time

	LinkNodeID        int
	LinkDraft         string
	LinkFocusPending  bool
	LinkComposing     bool
	LinkActiveIdx     int
	LinkRevealPending bool
	LinkBrokenNotice  bool
	LinkHandle        ui.Handle
	LinkPanelHandle   ui.Handle
	LinkListScroll    ui.ScrollState

	FindOpen         bool
	FindQuery        string
	FindFocusPending bool
	FindComposing    bool
	FindMatchIDs     []int
	FindMatchSet     map[int]bool
	FindCurrentIdx   int
	FindHandle       ui.Handle
	FindBarHandle    ui.Handle

	ExportMenuOpen       bool
	moreMenu             bool // The first page of the toolbar menu, before export options.
	exportAnchor         ui.Rect
	ExportMenuScroll     ui.ScrollState
	ExportTheme          ExportTheme
	ShortcutsOpen        bool
	shortcutsAnchor      ui.Rect
	shortcutsFromBottom  bool
	ShortcutsScroll      ui.ScrollState
	shortcutsSeenLocal   bool
	shortcutsPendingSeen bool
	TutorialOpen     bool
	TutorialFirstRun bool
	tutorial         *tutorialPlayerState
	ImportResult     *ImportReport
	ImportUndoBefore string
	ImportUndoAfter  string

	Undo [][]byte
	Redo [][]byte

	OutlineZoomID             int
	OutlineFocusID            int
	OutlineFocusPending       bool
	OutlineFocusPreventScroll bool
	OutlineCaretPending       bool
	OutlineCaretTarget        int
	OutlineSelNodeID          int
	OutlineSelStart           int
	OutlineSelEnd             int
	OutlineSelRuneLen         int
	OutlineUndoNodeID         int
	OutlineComposing          bool
	OutlineInsertNewlineID    int
	outlinePending            *outlineAction
	// Mubu-style row range (Shift+↑↓): anchor row keeps the caret, head row moves.
	OutlineRangeAnchor int
	OutlineRangeHead   int
	outlineRangeSet    map[int]bool

	SourceComposing   bool
	SourceCopiedUntil time.Time
	SourceSelAnchor   int
	SourceSelHead     int
	lastSourceEditAt  time.Time
	lastOutlineEditAt time.Time

	// Block-scoped chords (⌘1/2/3 views, ⌘⇧↵ fullscreen, ⌘⇧/ help) captured inside text
	// fields are queued here and applied by handleBlockShortcuts next frame.
	pendingView              ViewMode
	pendingFSToggle          bool
	pendingShortcuts         bool
	viewFocusPending         bool
	viewFocusPreventScroll   bool
	tabFocusClaimedThisFrame bool
	selectionBarInHeader     bool

	CanvasHandle  ui.Handle
	OutlineHandle ui.Handle
	SourceHandle  ui.Handle
	HintScroll    ui.ScrollState
	OutlineScroll ui.ScrollState
	SourceScroll  ui.ScrollState

	editorBounds        ui.Rect
	editorBoundsValid   bool
	inlineCardRect      ui.Rect
	inlineCardRectValid bool
	lastInlineFocused   bool

	firstInlineAt              time.Time
	inlineBodyMountedThisFrame bool
	inlineRenderedThisFrame    bool
	inlineRenderedLastFrame    bool
	inlineCanvasW              float32
	inlineCanvasH              float32
	inlineHeightOverride       float32
	lastCfg                    Config
	lastCfgSet                 bool
	reduceMotion               bool
	motions                    map[*Node]*nodeMotion
	reflow                     mapReflow
	focus                      focusFx
	camGlide                   camGlide
	zoomGlide                  zoomGlide
	wheelZoomAt                time.Time
	wheelZoomUsed              float64

	fsSavedInlineCam      Camera
	fsSavedInlineCamValid bool
	fsSavedInlineSource   string
	fsSavedInlineLayout   LayoutMode
	fsSavedInlineCanvasW  float32
	fsSavedInlineCanvasH  float32

	fsAnimActive           bool
	fsAnimEntering         bool
	fsAnimStart            time.Time
	fsAnimFromProgress     float32
	fsVisualProgress       float32
	fsCamAnimActive        bool
	fsCamProgress          float32
	fsCamFrom              Camera
	fsCamTo                Camera
	fsCamFromValid         bool
	fsCamToValid           bool
	fsCamFromW, fsCamFromH float32
	fsCamToW, fsCamToH     float32
	fsInlineJustLanded     bool
	fsFocusRestorePending  bool
	fsFocusRestoreUntil    time.Time
	fsBorderFocused        bool
	fsWinW, fsWinH         float32
	fsHeaderH              float32
	fsEscHintStart         time.Time
	fsEscHintShown         bool

	peerNodeLocks  map[int]PeerNodePresence
	allSheetPeers  map[int][]PeerSelection
	sheetRootCache map[string]*Node
}

// NewBlockState initializes a new BlockState with defaults from cfg.
func NewBlockState(cfg Config) *BlockState {
	lay := cfg.DefaultLayout
	if lay != LayoutBoth {
		lay = LayoutRight
	}
	return &BlockState{
		View:           ViewMap,
		Layout:         lay,
		AutoFitPending: true,
	}
}

// SyncSource reconciles the in-memory tree with the underlying block Markdown source.
func (st *BlockState) SyncSource(src string, cfg Config) {
	if !st.LayoutSet && cfg.DefaultLayout != "" {
		st.Layout = cfg.DefaultLayout
	}
	if st.diffLastPtr != nil || st.diffEpoch != 0 {
		st.saveDiffSheetCamera()
		st.Measure.ClearDiffMeta()
		st.diffLastPtr = nil
		st.diffEpoch = 0
		st.LastSource = ""
	}
	if st.Root != nil && st.LastSource == src {
		return
	}
	st.beforeSelection, st.beforeSource = nil, ""
	hadRoot := st.Root != nil
	foldPaths := captureFoldPaths(st.Root)
	if hadRoot {
		st.saveViewport()
	}
	activeKept := st.loadSheets(src)
	root := ParseMarkdown(st.sheetSource())
	if activeKept {
		restoreFoldPaths(root, foldPaths)
	} else if len(st.sheets) > 0 {
		s := st.sheets[st.active]
		restoreFoldPaths(root, s.folds)
		slot := 0
		if st.Fullscreen {
			slot = 1
		}
		st.Camera = s.camera[slot]
		st.CameraInit = st.Camera.Scale > 0
	}
	st.Root = root
	st.NextID = maxNodeID(root)
	st.LastSource = src
	// External source updates (Source tab, Editor Undo/Redo, external reload) supersede local snapshots.
	st.Undo = st.Undo[:0]
	st.Redo = st.Redo[:0]
	st.OutlineUndoNodeID = 0
	st.clearTransientNodeState()
	if st.ImportUndoAfter != "" && src != st.ImportUndoAfter {
		st.ImportUndoBefore = ""
		st.ImportUndoAfter = ""
	}
	st.invalidateLinkStatusCache()
	if st.Root != nil && st.SelectedID != 0 && st.Root.FindByID(st.SelectedID) == nil {
		st.SelectedID = st.rootTopicID()
	}
	if st.OutlineZoomID != 0 && (st.Root == nil || st.Root.FindByID(st.OutlineZoomID) == nil) {
		st.OutlineZoomID = 0
	}
	if st.FindOpen {
		st.recomputeFind(false)
	}
	st.AutoFitPending = !st.CameraInit
}

func (st *BlockState) clearTransientNodeState() {
	st.gestureUntil = time.Time{}
	st.scene = nil
	st.reflow.finish()
	st.motions = nil
	st.endTopicDrag(false, Callbacks{})
	st.resetTools()
	st.LinkNodeID = 0
	st.LinkFocusPending = false
	st.LinkComposing = false
	st.LinkBrokenNotice = false
	st.FindComposing = false
	st.EditingID = 0
	st.EditFocusPending = false
	st.EditInsertNewlinePending = false
	st.EditSelectAll = false
	st.EditCompose = ""
	st.editLastLayoutText = ""
	st.ComposeText = ""
	st.OutlineInsertNewlineID = 0
	st.SourceComposing = false
	st.Measure.ClearTextOverride()
	st.clearMultiSelect()
	st.clearPanGesture(false)
	st.resetTools()
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.resetDrag()
	st.HoveredID = 0
	st.HoveredHit = HitNone
}

// HasFocus reports whether any interactive MindMap control currently owns keyboard focus.
func (st *BlockState) HasFocus(c *ui.Context) bool {
	if st == nil || c == nil {
		return false
	}
	if st.Fullscreen || st.popup != "" || st.TutorialOpen || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil {
		return true
	}
	if st.LinkNodeID != 0 || st.LinkFocusPending || st.LinkComposing || st.LinkHandle.Focused(c) || st.LinkPanelHandle.FocusWithin(c) {
		return true
	}
	if st.viewFocusPending {
		return true
	}
	switch st.View {
	case ViewOutline:
		return st.OutlineFocusPending || st.OutlineComposing || st.OutlineHandle.FocusWithin(c)
	case ViewSource:
		return st.SourceComposing || st.SourceHandle.Focused(c)
	default:
		return st.EditingID != 0 ||
			st.EditFocusPending ||
			st.EditCompose != "" ||
			st.FindFocusPending ||
			st.FindComposing ||
			st.ComposeText != "" ||
			st.CanvasHandle.Focused(c) ||
			st.EditHandle.Focused(c) ||
			st.FindHandle.Focused(c) ||
			(st.FindOpen && st.FindBarHandle.FocusWithin(c))
	}
}

func (st *BlockState) canvasFocusedOrPending(c *ui.Context) bool {
	return st.CanvasHandle.Focused(c) ||
		(st.viewFocusPending && !st.EditFocusPending && !st.LinkFocusPending && !st.FindFocusPending)
}

// HasEscapeOwner reports whether this MindMap currently has an active cancelable edit,
// IME preedit, popover, find bar, drag/box-select gesture, multi-selection, outline zoom,
// or fullscreen overlay that must receive Escape before outer window/drawer shortcuts intercept it.
func (st *BlockState) HasEscapeOwner(c *ui.Context) bool {
	if st != nil && st.View == ViewMap && (st.popup != "" || st.tool != "" || st.hand || st.selectedMarkID != "") {
		return true
	}
	if st == nil {
		return false
	}
	if st.Fullscreen ||
		st.TutorialOpen ||
		st.ShortcutsOpen ||
		st.ExportMenuOpen ||
		st.ImportResult != nil ||
		st.LinkNodeID != 0 ||
		st.LinkFocusPending ||
		(c != nil && (st.LinkHandle.Focused(c) || st.LinkPanelHandle.FocusWithin(c))) {
		return true
	}
	switch st.View {
	case ViewMap:
		if st.EditingID != 0 ||
			st.EditFocusPending ||
			st.EditCompose != "" ||
			st.FindFocusPending ||
			st.FindComposing ||
			st.LinkComposing ||
			st.BoxSelecting ||
			st.Panning ||
			st.relationDrag != nil ||
			st.DragActive ||
			st.DragNodeID != 0 ||
			st.TopicDragID != 0 ||
			st.ComposeText != "" ||
			(c != nil && (st.EditHandle.Focused(c) || st.FindHandle.Focused(c))) {
			return true
		}
		if st.FindOpen {
			if c != nil {
				if st.HasFocus(c) || st.FindBarHandle.FocusWithin(c) {
					return true
				}
			} else if st.lastHasFocus || st.LastCanvasFocused {
				return true
			}
		}
		if st.hasMultiSelect() {
			if c != nil {
				return st.canvasFocusedOrPending(c)
			}
			return st.LastCanvasFocused || st.viewFocusPending
		}
		return false
	case ViewOutline:
		if st.OutlineComposing {
			return c == nil || st.OutlineHandle.FocusWithin(c)
		}
		if st.OutlineZoomID != 0 {
			if c != nil {
				return st.OutlineHandle.FocusWithin(c) || st.OutlineFocusPending
			}
			return st.lastHasFocus
		}
		return false
	case ViewSource:
		return st.SourceComposing && (c == nil || st.SourceHandle.Focused(c))
	default:
		return false
	}
}

// HasZoomOwner reports whether host zoom shortcuts (Cmd/Ctrl+0/=/−) should target this Map.
func (st *BlockState) HasZoomOwner(c *ui.Context) bool {
	if st == nil || st.View != ViewMap {
		return false
	}
	if st.Fullscreen {
		return true
	}
	if c != nil {
		return st.HasFocus(c)
	}
	return st.LastCanvasFocused || st.lastHasFocus
}

// HasFindOwner reports whether host Cmd/Ctrl+F should open this MindMap's Find bar.
func (st *BlockState) HasFindOwner(c *ui.Context) bool {
	if st == nil {
		return false
	}
	if st.Fullscreen {
		return true
	}
	if c != nil {
		return st.HasFocus(c)
	}
	return st.LastCanvasFocused || st.lastHasFocus
}

// HasFindActive reports whether this MindMap has its in-canvas Find bar open and
// currently owns keyboard focus (or fullscreen), so host Cmd+G / F3 should yield to it.
func (st *BlockState) HasFindActive(c *ui.Context) bool {
	if st == nil || st.View != ViewMap || !st.FindOpen {
		return false
	}
	if st.Fullscreen {
		return true
	}
	if c != nil {
		return st.HasFocus(c) || st.FindBarHandle.FocusWithin(c)
	}
	return st.LastCanvasFocused || st.lastHasFocus
}

// HasCanvasFocus reports whether the Map canvas itself (not a text field) owns focus.
func (st *BlockState) HasCanvasFocus(c *ui.Context) bool {
	return st != nil && c != nil && st.View == ViewMap && st.canvasFocusedOrPending(c) &&
		st.EditingID == 0 && st.LinkNodeID == 0 && !st.FindHandle.Focused(c) &&
		!st.FindFocusPending && !(st.FindOpen && st.FindBarHandle.FocusWithin(c))
}

// HasTabFocus reports whether any focused MindMap control should handle Tab / Shift+Tab
// (or use framework focus traversal inside Find / Link / Source) instead of the outer
// editor swallowing Tab.
func (st *BlockState) HasTabFocus(c *ui.Context) bool {
	if st == nil || c == nil {
		return false
	}
	return st.tabFocusClaimedThisFrame || st.HasFocus(c)
}

// CapturesShortcut reports whether this MindMap currently owns keyboard focus and
// handles the given shortcut chord in its active view/state, preventing host plugin
// commands from hijacking active MindMap shortcuts.
func (st *BlockState) CapturesShortcut(c *ui.Context, mods ui.Modifiers, key ui.Key) bool {
	if st == nil || c == nil || (!st.Fullscreen && !st.HasFocus(c)) {
		return false
	}
	// Block-scoped chords active across all MindMap views.
	if isMMPrimaryMod(mods) {
		if _, ok := viewForDigitKey(key); ok {
			return true
		}
	}
	if isMMPrimaryShiftMod(mods) && (key == ui.KeyEnter || key == ui.KeySlash) {
		return true
	}
	if theme.IsMacOS() && mods == 0 && key == ui.KeyF1 {
		return true
	}

	switch st.View {
	case ViewOutline:
		if !st.OutlineHandle.FocusWithin(c) && !st.OutlineFocusPending && !st.viewFocusPending {
			return false
		}
		if isMMPrimaryMod(mods) {
			switch key {
			case ui.KeyZ, ui.KeyY, ui.KeyPeriod, ui.KeySlash, ui.KeyD, ui.KeyL, ui.KeyEnter:
				return true
			}
		}
		if isMMPrimaryShiftMod(mods) && (key == ui.KeyZ || key == ui.KeyPeriod) {
			return true
		}
		if isMMPrimaryAltMod(mods) && (key == ui.KeySlash || key == ui.KeyT) {
			return true
		}
		if mods == ui.Alt && (key == ui.KeyUp || key == ui.KeyDown || key == ui.KeyEnter) {
			return true
		}
		if key == ui.KeyTab && (mods == 0 || mods == ui.Shift) {
			return true
		}
		if mods == 0 && (key == ui.KeyEnter || key == ui.KeyEscape || key == ui.KeyBackspace || key == ui.KeyUp || key == ui.KeyDown) {
			return true
		}
		return false
	case ViewSource:
		return false
	default: // ViewMap
		if st.LinkNodeID != 0 {
			return (mods == 0 && (key == ui.KeyEnter || key == ui.KeyEscape || key == ui.KeyUp || key == ui.KeyDown)) ||
				(key == ui.KeyTab && (mods == 0 || mods == ui.Shift))
		}
		if st.EditingID != 0 {
			if key == ui.KeyEnter && (mods == 0 || mods == ui.Shift || mods == ui.Alt || isMMPrimaryMod(mods)) {
				return true
			}
			if key == ui.KeyTab && (mods == 0 || mods == ui.Shift) {
				return true
			}
			return mods == 0 && key == ui.KeyEscape
		}
		if st.FindOpen && (st.FindHandle.Focused(c) || st.FindFocusPending || st.FindBarHandle.FocusWithin(c)) {
			if theme.IsMacOS() && (isMMPrimaryMod(mods) || isMMPrimaryShiftMod(mods)) && key == ui.KeyG {
				return true
			}
			if !theme.IsMacOS() && (mods == 0 || mods == ui.Shift) && key == ui.KeyF3 {
				return true
			}
			return key == ui.KeyTab && (mods == 0 || mods == ui.Shift)
		}
		if !st.canvasFocusedOrPending(c) {
			return false
		}
		if isMMPrimaryMod(mods) {
			switch key {
			case ui.KeyZ, ui.KeyY, ui.KeyA, ui.KeyC, ui.KeyX, ui.KeyV, ui.KeyD, ui.KeyE, ui.KeyF, ui.KeyL, ui.KeyEnter, ui.KeySlash, ui.KeyPeriod, ui.Key0, ui.KeyEqual, ui.KeyMinus:
				return true
			case ui.KeyG:
				return theme.IsMacOS() && st.FindOpen
			}
			return false
		}
		if isMMPrimaryShiftMod(mods) {
			switch key {
			case ui.KeyZ, ui.KeyA, ui.Key0, ui.KeyEqual, ui.KeyMinus, ui.KeyL, ui.KeyPeriod:
				return true
			case ui.KeyG:
				return theme.IsMacOS() && st.FindOpen
			}
			return false
		}
		if isMMPrimaryAltMod(mods) {
			switch key {
			case ui.KeyA, ui.Key0, ui.KeyT, ui.KeySlash:
				return true
			}
			return false
		}
		if mods == ui.Alt {
			switch key {
			case ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight, ui.KeyBackspace, ui.KeyDelete, ui.KeyEnter:
				return true
			}
			return false
		}
		if mods == ui.Shift {
			switch key {
			case ui.KeyEnter, ui.KeyTab, ui.KeyBackspace, ui.KeyDelete, ui.KeyUp, ui.KeyDown:
				return true
			case ui.KeyF3:
				return !theme.IsMacOS() && st.FindOpen
			}
			return false
		}
		if mods == 0 {
			switch key {
			case ui.KeyTab, ui.KeyInsert, ui.KeyEnter, ui.KeyBackspace, ui.KeyDelete, ui.KeySpace, ui.KeyF2, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown, ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight:
				return true
			case ui.KeyF3:
				return !theme.IsMacOS() && st.FindOpen
			}
		}
		return false
	}
}

// Escape always cancels the active gesture before clearing the object
// being moved, regardless of whether the canvas or its host handles it.
func (st *BlockState) cancelCanvasGesture() bool {
	switch {
	case st.Panning:
		st.clearPanGesture(true)
	case st.BoxSelecting:
		st.resetBoxSelect()
	case st.TopicDragID != 0:
		st.endTopicDrag(false, Callbacks{})
	case st.relationDrag != nil || st.DragActive || st.DragNodeID != 0:
		st.resetDrag()
	default:
		return false
	}
	return true
}

// DismissTransient closes the topmost transient edit, popup, find bar, selection,
// or zoom inside this MindMap block and reports whether anything was dismissed.
func (st *BlockState) DismissTransient(cb Callbacks) bool {
	if st != nil && st.View == ViewMap && (st.cancelCanvasGesture() || st.dismissTools()) {
		return true
	}
	if st == nil {
		return false
	}
	if st.TutorialOpen {
		st.CloseTutorial(cb)
		return true
	}
	if st.ImportResult != nil {
		st.ImportResult = nil
		st.ImportUndoBefore = ""
		st.ImportUndoAfter = ""
		return true
	}
	if st.ShortcutsOpen {
		st.ShortcutsOpen = false
		return true
	}
	if st.LinkNodeID != 0 {
		st.LinkNodeID = 0
		st.LinkBrokenNotice = false
		st.LinkFocusPending = false
		st.LinkHandle.CancelFocus()
		st.restoreCanvasFocusAfterEdit(cb)
		return true
	}
	if st.ExportMenuOpen {
		st.ExportMenuOpen = false
		return true
	}
	if st.EditingID != 0 {
		st.finishEdit(false, cb)
		st.restoreCanvasFocusAfterEdit(cb)
		return true
	}
	if st.ComposeText != "" {
		st.ComposeText = ""
		return true
	}
	if st.View == ViewMap && st.FindOpen {
		st.CloseFind()
		st.restoreCanvasFocusAfterEdit(cb)
		return true
	}
	if st.View == ViewMap && st.hasMultiSelect() {
		st.clearMultiSelect()
		return true
	}
	if st.View == ViewOutline && st.OutlineZoomID != 0 {
		if cur := st.outlineActiveRoot(); cur != nil && cur != st.Root && !cur.IsTopic() && cur.Parent != st.Root {
			st.OutlineZoomID = cur.Parent.ID
		} else {
			st.OutlineZoomID = 0
		}
		return true
	}
	return false
}

func mmShortcutLabel(mac, other string) string {
	if theme.IsMacOS() {
		return mac
	}
	return other
}

func isMMPrimaryMod(mods ui.Modifiers) bool {
	if theme.IsMacOS() {
		return mods == ui.Cmd
	}
	return mods == ui.Ctrl || mods == ui.Cmd
}

func isMMPrimaryShiftMod(mods ui.Modifiers) bool {
	if theme.IsMacOS() {
		return mods == ui.Cmd|ui.Shift
	}
	return mods == ui.Ctrl|ui.Shift || mods == ui.Cmd|ui.Shift
}

func isMMPrimaryAltMod(mods ui.Modifiers) bool {
	if theme.IsMacOS() {
		return mods == ui.Cmd|ui.Alt
	}
	return mods == ui.Ctrl|ui.Alt || mods == ui.Cmd|ui.Alt
}

// RequestFocus schedules focus restoration into the active MindMap view on next render.
func (st *BlockState) RequestFocus(preventScroll bool) {
	if st == nil {
		return
	}
	st.viewFocusPending = true
	if preventScroll {
		st.viewFocusPreventScroll = true
	}
}

func (st *BlockState) consumeViewFocus() (focus bool, preventScroll bool) {
	if st == nil || !st.viewFocusPending {
		return false, false
	}
	focus = true
	preventScroll = st.viewFocusPreventScroll
	st.viewFocusPending = false
	st.viewFocusPreventScroll = false
	return focus, preventScroll
}

func (st *BlockState) cancelViewFocus() {
	if st == nil {
		return
	}
	st.viewFocusPending = false
	st.viewFocusPreventScroll = false
	st.CanvasHandle.CancelFocus()
}

// ClearFocus releases any active or pending keyboard focus inside this MindMap block
// without scrolling the note or discarding node data.
func (st *BlockState) ClearFocus() {
	if st == nil {
		return
	}
	st.lastHasFocus = false
	st.LastCanvasFocused = false
	st.cancelViewFocus()
	st.EditFocusPending = false
	st.FindFocusPending = false
	st.LinkFocusPending = false
	st.OutlineFocusPending = false
	st.OutlineHandle.CancelFocus()
	st.SourceHandle.CancelFocus()
	st.EditHandle.CancelFocus()
	st.FindHandle.CancelFocus()
	st.FindBarHandle.CancelFocus()
	st.LinkHandle.CancelFocus()
	st.LinkPanelHandle.CancelFocus()
}

// focusCanvas hands keyboard focus back to the active view (Map canvas,
// outline row, or source) on the next frame, always without scrolling the note.
func (st *BlockState) focusCanvas(c *ui.Context, cb Callbacks) {
	if st == nil {
		return
	}
	st.RequestFocus(true)
	if c != nil {
		c.Invalidate()
	}
	if cb.OnRequestFocus != nil {
		cb.OnRequestFocus()
	}
}

func (st *BlockState) restoreCanvasFocusAfterEdit(cb Callbacks) {
	if st == nil {
		return
	}
	st.RequestFocus(true)
	if cb.OnRequestFocus != nil {
		cb.OnRequestFocus()
	}
}

// Floating panels and fullscreen chrome consume all scrolling.
func swallowScroll(ev ui.InputEvent) bool { return ev.Kind == ui.InputScroll }

// Floating controls are siblings of the canvas. Keep unhandled trackpad
// input over them from falling through to the note, including momentum.
func canvasSwipe(ev ui.InputEvent) bool {
	return ev.Kind == ui.InputScroll && (ev.Precise || ev.Momentum)
}

// Keep the entire wheel gesture inside the popover, including at either edge.
func containListScroll(el ui.Element, scroll *ui.ScrollState) {
	el.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll {
			return false
		}
		scroll.Y = clampFloat32(scroll.Y+ev.DY, 0, scroll.MaxY)
		return true
	})
}

func (st *BlockState) keepCanvasButtonFocus(c *ui.Context, btn ui.Element) ui.Element {
	if st != nil && c != nil && st.EditingID == 0 && st.LinkNodeID == 0 && !st.FindHandle.Focused(c) {
		btn.KeepFocus()
	}
	return btn
}

func maxNodeID(n *Node) int {
	if n == nil {
		return 0
	}
	m := n.ID
	for _, ch := range n.Children {
		if cm := maxNodeID(ch); cm > m {
			m = cm
		}
	}
	return m
}

// selectedNode returns the primary selection; nil when the selection is empty
// (SelectedID == 0, e.g. after clicking blank canvas).
func (st *BlockState) selectedNode() *Node {
	if st.Root == nil || st.SelectedID == 0 {
		return nil
	}
	if n := st.canvasNode(st.SelectedID); n != nil {
		return n
	}
	top := FirstTopic(st.Root)
	if top == nil {
		return nil
	}
	st.SelectedID = top.ID
	return top
}

// rootTopicID returns the ID of the first central topic (the selection fallback).
func (st *BlockState) rootTopicID() int {
	if top := FirstTopic(st.Root); top != nil {
		return top.ID
	}
	return 0
}

func (st *BlockState) hasMultiSelect() bool {
	return len(st.SelectedIDs) > 1
}

func (st *BlockState) clearMultiSelect() {
	st.SelectedIDs = nil
}

func (st *BlockState) setSingleSelection(id int) {
	st.SelectedID = id
	st.SelectedIDs = nil
	st.selectedMarkID = ""
}

func (st *BlockState) resetBoxSelect() {
	st.BoxSelecting = false
	st.BoxAdditive = false
}

func (st *BlockState) boxSelectActive() bool {
	if !st.BoxSelecting {
		return false
	}
	return math.Hypot(float64(st.BoxCurrX-st.BoxStartX), float64(st.BoxCurrY-st.BoxStartY)) >= 4
}

// boxSelectRect is the marquee clipped to the visible canvas, shared by paint
// and hit-testing so off-screen nodes are never selected.
func (st *BlockState) boxSelectRect() ui.Rect {
	x0 := max(min(st.BoxStartX, st.BoxCurrX), 0)
	y0 := max(min(st.BoxStartY, st.BoxCurrY), 0)
	x1 := max(st.BoxStartX, st.BoxCurrX)
	y1 := max(st.BoxStartY, st.BoxCurrY)
	if st.LastCanvasW > 0 {
		x1 = min(x1, st.LastCanvasW)
	}
	if st.LastCanvasH > 0 {
		y1 = min(y1, st.LastCanvasH)
	}
	if x1 < x0 || y1 < y0 {
		return ui.Rect{X: x0, Y: y0}
	}
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (st *BlockState) firstVisibleSelectedID(set map[int]bool) int {
	if st.Root == nil || len(set) == 0 {
		return 0
	}
	var found int
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil || found != 0 {
			return
		}
		if set[n.ID] {
			found = n.ID
			return
		}
		if n.Folded {
			return
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(st.Root)
	if found != 0 {
		return found
	}
	for id := range set {
		if st.Root.FindByID(id) != nil {
			return id
		}
	}
	return 0
}

func (st *BlockState) toggleMultiSelectNode(id int) {
	if st.Root == nil || id == 0 || st.Root.FindByID(id) == nil {
		return
	}
	if len(st.SelectedIDs) == 0 {
		if st.SelectedID == 0 || st.Root.FindByID(st.SelectedID) == nil {
			st.SelectedID = id
			return
		}
		if st.SelectedID == id {
			st.SelectedID = 0
			return
		}
		st.SelectedIDs = map[int]bool{
			st.SelectedID: true,
			id:            true,
		}
		st.SelectedID = id
		return
	}
	if st.SelectedIDs[id] {
		if len(st.SelectedIDs) <= 1 {
			st.setSingleSelection(id)
			return
		}
		delete(st.SelectedIDs, id)
		if len(st.SelectedIDs) == 1 {
			for rem := range st.SelectedIDs {
				st.SelectedID = rem
			}
			st.SelectedIDs = nil
			return
		}
		if st.SelectedID == id {
			if next := st.firstVisibleSelectedID(st.SelectedIDs); next != 0 {
				st.SelectedID = next
			}
		}
		return
	}
	if st.SelectedID != 0 && st.Root.FindByID(st.SelectedID) != nil {
		st.SelectedIDs[st.SelectedID] = true
	}
	st.SelectedIDs[id] = true
	st.SelectedID = id
}

func (st *BlockState) boxSelectResult(additive bool) (int, map[int]bool) {
	if st.Root == nil || st.Camera.Scale <= 0 {
		return st.SelectedID, st.SelectedIDs
	}
	sr := st.boxSelectRect()
	wx0, wy0 := st.Camera.ScreenToWorld(sr.X, sr.Y)
	wx1, wy1 := st.Camera.ScreenToWorld(sr.X+sr.W, sr.Y+sr.H)

	var hits []*Node
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		if n.X+n.W >= wx0 && n.X <= wx1 && n.Y+n.H/2 >= wy0 && n.Y-n.H/2 <= wy1 {
			hits = append(hits, n)
		}
		if n.Folded {
			return
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(st.Root)

	if !additive {
		switch len(hits) {
		case 0:
			return 0, nil
		case 1:
			return hits[0].ID, nil
		default:
			set := make(map[int]bool, len(hits))
			for _, n := range hits {
				set[n.ID] = true
			}
			primary := st.SelectedID
			if !set[primary] {
				primary = hits[0].ID
			}
			return primary, set
		}
	}

	if len(hits) == 0 {
		return st.SelectedID, st.SelectedIDs
	}
	set := make(map[int]bool, len(st.SelectedIDs)+len(hits)+1)
	for id := range st.SelectedIDs {
		if st.Root.FindByID(id) != nil {
			set[id] = true
		}
	}
	if len(set) == 0 && st.SelectedID != 0 && st.Root.FindByID(st.SelectedID) != nil {
		set[st.SelectedID] = true
	}
	for _, n := range hits {
		set[n.ID] = true
	}
	if len(set) == 1 {
		for id := range set {
			return id, nil
		}
	}
	primary := st.SelectedID
	if primary == 0 || !set[primary] {
		primary = hits[0].ID
	}
	return primary, set
}

func (st *BlockState) applyBoxSelection(additive bool) {
	if st.Root == nil || st.Camera.Scale <= 0 {
		return
	}
	st.SelectedID, st.SelectedIDs = st.boxSelectResult(additive)
}

func (st *BlockState) pruneHiddenMultiSelect() {
	if st.Root == nil || len(st.SelectedIDs) == 0 {
		return
	}
	for id := range st.SelectedIDs {
		n := st.Root.FindByID(id)
		if n == nil || !isNodeVisibleInTree(n) {
			delete(st.SelectedIDs, id)
		}
	}
	switch len(st.SelectedIDs) {
	case 0:
		st.SelectedIDs = nil
	case 1:
		for id := range st.SelectedIDs {
			st.SelectedID = id
		}
		st.SelectedIDs = nil
	default:
		if !st.SelectedIDs[st.SelectedID] {
			if next := st.firstVisibleSelectedID(st.SelectedIDs); next != 0 {
				st.SelectedID = next
			}
		}
	}
}

func (st *BlockState) multiSelectDeletableCount() int {
	if st.Root == nil || len(st.SelectedIDs) == 0 {
		return 0
	}
	count := 0
	for id := range st.SelectedIDs {
		if n := st.Root.FindByID(id); isDeletable(n) {
			count++
		}
	}
	return count
}

func (st *BlockState) topLevelSelectedNodes() []*Node {
	if st.Root == nil {
		return nil
	}
	if !st.hasMultiSelect() {
		if n := st.selectedNode(); n != nil {
			return []*Node{n}
		}
		return nil
	}
	var out []*Node
	var walk func(cur *Node)
	walk = func(cur *Node) {
		if cur == nil {
			return
		}
		if st.SelectedIDs[cur.ID] && isNodeVisibleInTree(cur) {
			out = append(out, cur)
			return
		}
		if cur.Folded {
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(st.Root)
	if len(out) == 0 {
		if n := st.selectedNode(); n != nil {
			return []*Node{n}
		}
	}
	return out
}

// topLevelSelectedNodesExcludingRoot returns top-level visible selected nodes
// excluding the root, so multi-select cut and duplicate act consistently even
// when both root and branches (e.g. after Select All) are selected.
func (st *BlockState) topLevelSelectedNodesExcludingRoot() []*Node {
	if st.Root == nil {
		return nil
	}
	if !st.hasMultiSelect() {
		if n := st.selectedNode(); n != nil && !n.IsTopic() {
			return []*Node{n}
		}
		return nil
	}
	var out []*Node
	var walk func(cur *Node)
	walk = func(cur *Node) {
		if cur == nil {
			return
		}
		if !cur.IsTopic() && st.SelectedIDs[cur.ID] && isNodeVisibleInTree(cur) {
			out = append(out, cur)
			return
		}
		if cur.Folded {
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	for _, top := range Topics(st.Root) {
		for _, ch := range top.Children {
			walk(ch)
		}
	}
	return out
}

func (st *BlockState) opSelectAll() {
	if st.Root == nil {
		return
	}
	set := make(map[int]bool)
	var walk func(cur *Node)
	walk = func(cur *Node) {
		if cur == nil {
			return
		}
		if !cur.Virtual {
			set[cur.ID] = true
		}
		if cur.Folded {
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(st.Root)
	if len(set) <= 1 {
		st.setSingleSelection(st.rootTopicID())
		return
	}
	st.SelectedIDs = set
	if st.SelectedID == 0 || !set[st.SelectedID] {
		st.SelectedID = st.rootTopicID()
	}
}

func (st *BlockState) opSelectSiblings() {
	n := st.selectedNode()
	if n == nil {
		return
	}
	if n.IsTopic() {
		st.setSingleSelection(n.ID)
		return
	}
	kids := n.Parent.Children
	if len(kids) <= 1 {
		st.setSingleSelection(n.ID)
		return
	}
	set := make(map[int]bool, len(kids))
	for _, ch := range kids {
		set[ch.ID] = true
	}
	st.SelectedIDs = set
	st.SelectedID = n.ID
}

func (st *BlockState) opSelectSubtree() {
	n := st.selectedNode()
	if n == nil {
		return
	}
	set := make(map[int]bool)
	var walk func(cur *Node)
	walk = func(cur *Node) {
		if cur == nil {
			return
		}
		set[cur.ID] = true
		if cur.Folded {
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(n)
	if len(set) <= 1 {
		st.setSingleSelection(n.ID)
		return
	}
	st.SelectedIDs = set
	st.SelectedID = n.ID
}

func (st *BlockState) opExtendSiblingSelection(delta int) {
	n := st.selectedNode()
	if n == nil || n.IsTopic() {
		return
	}
	idx := n.IndexInParent()
	targetIdx := idx + delta
	if targetIdx < 0 || targetIdx >= len(n.Parent.Children) {
		return
	}
	target := n.Parent.Children[targetIdx]
	if len(st.SelectedIDs) == 0 {
		st.SelectedIDs = map[int]bool{n.ID: true, target.ID: true}
	} else {
		st.SelectedIDs[n.ID] = true
		st.SelectedIDs[target.ID] = true
	}
	st.SelectedID = target.ID
	st.EnsureVisiblePending = true
}

func (st *BlockState) pushUndo() {
	if st.Root == nil {
		return
	}
	st.Undo = append(st.Undo, st.snapshot())
	if len(st.Undo) > 64 {
		st.Undo = st.Undo[len(st.Undo)-64:]
	}
	st.Redo = st.Redo[:0]
}

// Only persist a deviation from equal halves. Existing rows keep their
// side when a neighbour is added or removed, including after reopening.
func (st *BlockState) preserveSides(topic *Node) {
	if st.Layout != LayoutBoth || st.View != ViewMap || topic == nil || topic.W == 0 || topic.Folded || st.layoutCacheMode != LayoutBoth {
		return
	}
	count := len(topic.Children)
	right := 0
	for _, ch := range topic.Children {
		if ch.Dir > 0 {
			right++
		}
	}
	if right == (count+1)/2 || count == 0 {
		right = 0
	} else if right == 0 {
		right = -1
	}
	topic.Decor.Split = right
}

func (st *BlockState) commitChange(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	st.scene = nil
	st.Root = NormalizeForest(st.Root)
	for _, t := range Topics(st.Root) {
		st.preserveSides(t)
		if t != nil && t.ID == 0 {
			t.ID = st.allocID()
		}
	}
	skipTopicID := 0
	if st.View == ViewOutline && st.OutlineFocusID != 0 {
		skipTopicID = st.OutlineFocusID
	}
	ensureTopicNames(st.Root, skipTopicID)
	st.cleanMarks()
	updateProgress(st.Root)
	walkMap(st.Root, func(n *Node) {
		if n.group && n.Task != nil {
			*n.Task = n.progress == 1
		}
	})
	source := SerializeMarkdown(st.Root)
	if len(st.sheets) > 0 {
		st.sheets[st.active].Source = source
	}
	md := st.joined(source)
	st.LastSource = md
	if st.ImportUndoAfter != "" && md != st.ImportUndoAfter {
		st.ImportUndoBefore = ""
		st.ImportUndoAfter = ""
	}
	if st.FindOpen {
		st.recomputeFind(false)
	}
	if cb.OnChange != nil {
		cb.OnChange(md)
	}
}

func (st *BlockState) allocID() int {
	st.NextID++
	return st.NextID
}

// --- Core CRUD Operations ---

// topicDragState remembers where a central-topic drag began so moves are absolute
// (no drift) and a click or cancel can put every topic back exactly.
type topicDragState struct {
	startX, startY float32  // pointer, screen space
	origCX, origCY float32  // dragged topic center at press
	lastCX, lastCY float32  // last collision-free center
	bounds         []Bounds // moving trees, or the enclosing frame, at press
	others         []Bounds
	undo           []byte
	backup         []topicPosBackup
}

const topicDragThreshold = 6

type topicPosBackup struct {
	n           *Node
	x, y        float32
	has, moving bool
	pinX, pinY  float32
}

// The background of a frame around central topics behaves like the
// topics themselves. A single tree pans. In a forest the frame moves
// all its members by the same world-space delta.
func (st *BlockState) pressTopic(n *Node, ev ui.InputEvent, readOnly bool) {
	if st.fsAnimActive {
		return
	}
	if readOnly || !st.Root.Virtual {
		st.Panning = true
		st.panButton = 0
		st.panRight = false
		st.panState = ""
		st.panPrevCam = st.Camera
		st.panStartX, st.panStartY = ev.X, ev.Y
		st.PanLastX, st.PanLastY = ev.X, ev.Y
		st.panMoved = false
		return
	}
	st.beginTopicDrag(n, ev.X, ev.Y)
}

// Store pre-drag positions without pinning anything on a click.
func (st *BlockState) beginTopicDrag(n *Node, sx, sy float32) {
	if st.Root == nil || !st.Root.Virtual {
		return
	}
	d := topicDragState{startX: sx, startY: sy}
	for _, t := range st.Root.Children {
		moving := t == n || st.SelectedIDs[n.ID] && st.SelectedIDs[t.ID] ||
			st.selectedMarkID != "" && carriesMark(t, st.selectedMarkID)
		px, py := t.X+t.W/2, t.Y
		d.backup = append(d.backup, topicPosBackup{n: t, x: t.PosX, y: t.PosY, has: t.HasPos, moving: moving, pinX: px, pinY: py})
		if !moving {
			d.others = append(d.others, t.TopicBounds)
			continue
		}
		if lock, ok := st.lockedInSubtree(t); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
		if st.selectedMarkID != "" && len(d.bounds) > 0 {
			d.bounds[0] = d.bounds[0].union(t.TopicBounds)
		} else {
			d.bounds = append(d.bounds, t.TopicBounds)
		}
	}
	d.undo = st.snapshot()
	d.origCX, d.origCY = n.X+n.W/2, n.Y
	d.lastCX, d.lastCY = d.origCX, d.origCY
	st.TopicDragID = n.ID
	st.TopicDragActive = false
	st.topicDrag = d
}

func (st *BlockState) topicDragFits(cx, cy float32) bool {
	d := &st.topicDrag
	for _, bounds := range d.bounds {
		b := bounds.shifted(cx-d.origCX, cy-d.origCY)
		for _, o := range d.others {
			if b.overlapsWithin(o, topicMinGap) {
				return false
			}
		}
	}
	return true
}

// moveTopicDrag follows the pointer but refuses to enter another topic's space;
// against an obstacle it slides along the free axis instead of stopping dead.
func (st *BlockState) moveTopicDrag(sx, sy float32) {
	n := st.Root.FindByID(st.TopicDragID)
	if n == nil || st.Camera.Scale <= 0 {
		return
	}
	d := &st.topicDrag
	if !st.TopicDragActive {
		if math.Hypot(float64(sx-d.startX), float64(sy-d.startY)) < topicDragThreshold {
			return
		}
		for _, b := range d.backup {
			b.n.PosX, b.n.PosY, b.n.HasPos = b.pinX, b.pinY, true
		}
		st.TopicDragActive = true
	}
	cx := d.origCX + (sx-d.startX)/st.Camera.Scale
	cy := d.origCY + (sy-d.startY)/st.Camera.Scale
	switch {
	case st.topicDragFits(cx, cy):
	case st.topicDragFits(cx, d.lastCY):
		cy = d.lastCY
	case st.topicDragFits(d.lastCX, cy):
		cx = d.lastCX
	default:
		cx, cy = d.lastCX, d.lastCY
	}
	d.lastCX, d.lastCY = cx, cy
	for _, b := range d.backup {
		if b.moving {
			b.n.PosX, b.n.PosY = b.pinX+(cx-d.origCX), b.pinY+(cy-d.origCY)
		}
	}
}

// endTopicDrag commits a real move as one undo step; a plain click, micro-jitter,
// or cancel restores the pins exactly as they were without rewriting Markdown.
func (st *BlockState) endTopicDrag(commit bool, cb Callbacks) {
	if st.TopicDragID == 0 {
		return
	}
	d := st.topicDrag
	moved := false
	if st.TopicDragActive {
		worldDist := math.Hypot(float64(d.lastCX-d.origCX), float64(d.lastCY-d.origCY))
		screenDist := worldDist
		if st.Camera.Scale > 0 {
			screenDist = worldDist * float64(st.Camera.Scale)
		}
		origRX := int(math.Round(float64(d.origCX)))
		origRY := int(math.Round(float64(d.origCY)))
		lastRX := int(math.Round(float64(d.lastCX)))
		lastRY := int(math.Round(float64(d.lastCY)))
		moved = screenDist >= topicDragThreshold && (lastRX != origRX || lastRY != origRY)
	}
	if commit && moved && !cb.ReadOnly {
		st.Undo = append(st.Undo, d.undo)
		if len(st.Undo) > 64 {
			st.Undo = st.Undo[len(st.Undo)-64:]
		}
		st.Redo = st.Redo[:0]
		st.commitChange(cb)
	} else {
		for _, b := range d.backup {
			b.n.PosX, b.n.PosY, b.n.HasPos = b.x, b.y, b.has
		}
	}
	st.TopicDragID = 0
	st.TopicDragActive = false
	st.topicDrag = topicDragState{}
}

// Continue scrolling and hover expansion while the pointer is stationary.
func (st *BlockState) advanceBranchDrag(c *ui.Context, w, h float32) {
	if !st.DragActive || st.Root == nil || st.Camera.Scale <= 0 || w <= 0 || h <= 0 {
		return
	}
	x, y := st.DragCurrX, st.DragCurrY
	if x < 0 || y < 0 || x > w || y > h {
		st.dragHoverID = 0
		st.dragTick = time.Time{}
		return
	}
	now := c.Now()
	speed := func(at, size float32) float32 {
		edge := min(36, size/5)
		if edge <= 0 {
			return 0
		}
		return (max(0, at-size+edge) - max(0, edge-at)) / edge
	}
	vx, vy := speed(x, w), speed(y, h)
	if vx != 0 || vy != 0 {
		dt := float32(0)
		if !st.dragTick.IsZero() {
			dt = clampFloat32(float32(now.Sub(st.dragTick).Seconds()), 0, .04)
		}
		st.dragTick = now
		st.Camera.X += vx * dt * 520 / st.Camera.Scale
		st.Camera.Y += vy * dt * 520 / st.Camera.Scale
		st.camGlide = camGlide{}
		st.zoomGlide = zoomGlide{}
		c.Invalidate()
	} else {
		st.dragTick = time.Time{}
	}
	if dragged := st.Root.FindByID(st.DragNodeID); dragged != nil {
		wx, wy := st.Camera.ScreenToWorld(x, y)
		t, pos := hitTestDropTarget(st.Root, st.dragBranches(dragged), wx, wy)
		st.DragTargetID, st.DragPos = 0, DropNone
		if t != nil {
			st.DragTargetID, st.DragPos = t.ID, pos
		}
		if t != nil && t.Folded && pos == DropInside && len(t.Children) > 0 {
			if st.dragHoverID != t.ID {
				st.dragHoverID = t.ID
				st.dragHoverSince = now
			}
			if wait := 550*time.Millisecond - now.Sub(st.dragHoverSince); wait > 0 {
				c.After(wait)
				return
			}
			st.dragOpened = append(st.dragOpened, t)
			st.foldInPlace(t, false)
			c.Invalidate()
		}
	}
	st.dragHoverID = 0
}

func (st *BlockState) resetDrag() {
	// Cancelling or losing capture must also undo edge scrolling and
	// camera compensation from temporarily opened branches.
	if st.dragCamera.Scale > 0 {
		st.Camera = st.dragCamera
		st.camGlide = camGlide{}
		st.zoomGlide = zoomGlide{}
		st.dragCamera = Camera{}
		st.foldAnchor = nil
	}
	if len(st.dragOpened) > 0 {
		st.reflow.finish()
	}
	for _, n := range st.dragOpened {
		n.Folded = true
		st.scene = nil
		st.layoutCacheValid = false
	}
	st.dragOpened = nil
	st.dragHoverID = 0
	st.dragTick = time.Time{}
	st.relationDrag = nil
	st.dragFrame = nil
	st.DragNodeID = 0
	st.DragActive = false
	st.DragTargetID = 0
	st.DragPos = DropNone
}

// Use node identity so a reparse, undo or sheet switch cannot animate reused IDs.
type nodeMotion struct {
	born, fold, task time.Time
	fromProgress     float32
	closing          []branchTip
}

const (
	branchDuration = 210 * time.Millisecond
	branchStagger  = 45 * time.Millisecond
	siblingStagger = 16 * time.Millisecond
	taskDuration   = 160 * time.Millisecond
)

// focusFx glides the selection highlight between nodes and eases the focus
// halo when editing starts or ends. Nodes are tracked by identity, like nodeMotion.
type focusFx struct {
	lastSel, to    *Node
	start          time.Time
	fromShape, cur selShape
	hasCur         bool // cur is the highlight as last painted mid-glide
	lastEdit, edit *Node
	editStart      time.Time
	editIn         bool
}

// camGlide eases the pan that brings a newly selected node into view.
type camGlide struct {
	from, to, last Camera
	start          time.Time
}

// zoomGlide smoothly damps wheel / button / shortcut zoom toward targetScale
// in log-scale space while keeping the pointer's world anchor fixed.
type zoomGlide struct {
	active      bool
	targetScale float32
	sx, sy      float32
	wx, wy      float32
	last        Camera
	lastTick    time.Time
}

const (
	focusDuration    = 150 * time.Millisecond
	camGlideDuration = 200 * time.Millisecond
	zoomGlideRate    = 42.0 // exponential damping rate (1/s); ~95% settled in ~71ms
)

// trackFocus notices selection and edit changes wherever they came from
// (pointer, keys, undo, peers) and returns the effect state to paint with.
func (st *BlockState) trackFocus(c *ui.Context, readOnly bool) *focusFx {
	fx := &st.focus
	var sel, edit *Node
	if st.Root != nil {
		sel = st.canvasNode(st.SelectedID)
		if !readOnly {
			if st.EditingID != 0 {
				edit = st.Root.FindByID(st.EditingID)
			} else if st.ComposeText != "" {
				edit = sel
			}
		}
	}
	if !st.mapMotionEnabled() || st.View != ViewMap {
		*fx = focusFx{lastSel: sel, lastEdit: edit}
		return nil
	}
	now := time.Now()
	if edit != fx.lastEdit {
		fx.edit, fx.editIn, fx.editStart = edit, edit != nil, now
		if edit == nil {
			fx.edit = fx.lastEdit
		}
	}
	if sel != fx.lastSel {
		from := fx.lastSel
		glide := sel != nil && from != nil && edit == nil && fx.lastEdit == nil &&
			!st.hasMultiSelect() && !st.boxSelectActive() && !st.DragActive && isNodeVisibleInTree(sel)
		if glide && !fx.hasCur {
			// A node from before a reparse or sheet switch is no longer on this canvas.
			glide = from.W > 0 && st.Root.FindByID(from.ID) == from && isNodeVisibleInTree(from)
			if glide {
				fx.fromShape = nodeSelShape(from)
			}
		} else if glide {
			fx.fromShape = fx.cur // retarget mid-glide from where the highlight is now
		}
		fx.to, fx.start = nil, time.Time{}
		if glide {
			fx.to, fx.start = sel, now
		}
		fx.hasCur = false
	}
	fx.lastSel, fx.lastEdit = sel, edit
	if (!fx.start.IsZero() && now.Sub(fx.start) < focusDuration) || (!fx.editStart.IsZero() && now.Sub(fx.editStart) < focusDuration) {
		c.Invalidate()
	} else {
		fx.to, fx.start, fx.edit, fx.editStart = nil, time.Time{}, nil, time.Time{}
	}
	return fx
}

// advanceCamGlide moves the camera along an active glide. Any other camera
// change (pan, zoom, fit, fullscreen) wins and ends the glide where it is.
func (st *BlockState) advanceCamGlide(c *ui.Context) {
	g := &st.camGlide
	if g.start.IsZero() {
		return
	}
	if st.Camera != g.last || !st.mapMotionEnabled() {
		*g = camGlide{}
		return
	}
	t := clampFloat32(float32(time.Since(g.start))/float32(camGlideDuration), 0, 1)
	if t >= 1 {
		st.Camera = g.to
		*g = camGlide{}
		return
	}
	e := 1 - (1-t)*(1-t)*(1-t)
	st.Camera.X = lerpFloat32(g.from.X, g.to.X, e)
	st.Camera.Y = lerpFloat32(g.from.Y, g.to.Y, e)
	g.last = st.Camera
	c.Invalidate()
}

// advanceZoomGlide smoothly chases the target zoom scale in log space so rapid
// wheel ticks accumulate cleanly and settle without restart stutter.
func (st *BlockState) advanceZoomGlide(c *ui.Context) bool {
	g := &st.zoomGlide
	if !g.active {
		return false
	}
	if st.Camera != g.last || !st.mapMotionEnabled() || st.Camera.Scale <= 0 || g.targetScale <= 0 {
		*g = zoomGlide{}
		return false
	}
	now := time.Now()
	dt := now.Sub(g.lastTick).Seconds()
	if dt < 0 {
		dt = 0
	} else if dt > 0.05 {
		dt = 0.05
	}
	g.lastTick = now

	curLog := math.Log(float64(st.Camera.Scale))
	tgtLog := math.Log(float64(g.targetScale))
	diff := tgtLog - curLog
	if math.Abs(diff) < 0.0015 {
		st.Camera.Scale = g.targetScale
		st.Camera.X = g.wx - g.sx/g.targetScale
		st.Camera.Y = g.wy - g.sy/g.targetScale
		*g = zoomGlide{}
		return true
	}
	alpha := 1 - math.Exp(-zoomGlideRate*dt)
	scale := float32(math.Exp(curLog + diff*alpha))
	st.Camera.Scale = scale
	st.Camera.X = g.wx - g.sx/scale
	st.Camera.Y = g.wy - g.sy/scale
	g.last = st.Camera
	c.Invalidate()
	return true
}

func (st *BlockState) motionFor(n *Node) *nodeMotion {
	if st.motions == nil {
		st.motions = make(map[*Node]*nodeMotion)
	}
	if st.motions[n] == nil {
		st.motions[n] = &nodeMotion{}
	}
	return st.motions[n]
}

func (st *BlockState) pushTreeUndo() {
	st.captureRows()
	st.pushUndo()
}

func (st *BlockState) mapMotionEnabled() bool {
	return !st.reduceMotion && !testing.Testing() && !bui.IsProbeEnabled()
}

func (st *BlockState) foldInPlace(n *Node, folded bool) {
	if n.Folded != folded && n.W > 0 {
		st.foldAnchor = n
		st.camGlide = camGlide{}
		st.zoomGlide = zoomGlide{}
	}
	st.setFolded(n, folded)
}

func (st *BlockState) setFolded(n *Node, folded bool) {
	if n.Folded != folded {
		st.captureRows()
		st.scene = nil
		m := st.motionFor(n)
		m.closing = nil
		if folded && st.mapMotionEnabled() && st.View == ViewMap {
			for _, ch := range n.Children {
				if ch.W > 0 {
					m.closing = append(m.closing, incomingTip(ch))
				}
			}
		}
		n.Folded = folded
		m.fold = time.Now()
	}
}

func (st *BlockState) advanceMotions(c *ui.Context) {
	if len(st.motions) == 0 && len(st.reflow.rows) == 0 {
		return
	}
	if !st.mapMotionEnabled() || (st.cameraMoving() && st.layoutCacheNodeCount >= sceneIndexThreshold) {
		st.motions = nil
		st.reflow.finish()
		return
	}
	now := time.Now()
	if len(st.reflow.rows) > 0 {
		st.reflow.sample(now, st.EditingID)
		c.Invalidate()
	}
	for n, m := range st.motions {
		if now.Sub(m.born) >= branchDuration && now.Sub(m.fold) >= branchDuration+2*branchStagger+3*siblingStagger && now.Sub(m.task) >= taskDuration {
			delete(st.motions, n)
		}
	}
	if len(st.motions) > 0 {
		c.Invalidate()
	} else {
		st.motions = nil
	}
}

func (st *BlockState) opAddChild(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil {
		return
	}
	st.pushTreeUndo()
	st.setFolded(n, false)
	child := &Node{
		ID:     st.allocID(),
		Text:   theme.Tr("新节点", "New Topic"),
		Parent: n,
	}
	if n.IsTopic() && st.Layout == LayoutBoth {
		k := topicSplit(n)
		if k <= len(n.Children)-k {
			child.Dir = 1
			n.Children = slices.Insert(n.Children, k, child)
		} else {
			child.Dir = -1
			n.Children = append(n.Children, child)
		}
	} else {
		n.Children = append(n.Children, child)
	}
	st.setSingleSelection(child.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	st.beginEdit(child, true)
}

func inheritSiblingGroup(sib, n *Node) {
	sib.Dir = n.Dir
	for _, m := range n.Decor.Marks {
		if m.Kind == "frame" || m.Kind == "summary" {
			sib.Decor.Marks = append(sib.Decor.Marks, m)
		}
	}
}

func (st *BlockState) opAddSibling(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil {
		return
	}
	if n.IsTopic() {
		// A central topic's sibling is another central topic.
		st.opAddTopic(n, false, cb)
		return
	}
	st.pushTreeUndo()
	idx := n.IndexInParent()
	sib := &Node{
		ID:     st.allocID(),
		Text:   theme.Tr("新节点", "New Topic"),
		Parent: n.Parent,
	}
	inheritSiblingGroup(sib, n)
	kids := n.Parent.Children
	kids = append(kids, nil)
	copy(kids[idx+2:], kids[idx+1:])
	kids[idx+1] = sib
	n.Parent.Children = kids
	st.setSingleSelection(sib.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	st.beginEdit(sib, true)
}

func (st *BlockState) opAddSiblingBefore(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil {
		return
	}
	if n.IsTopic() {
		st.opAddTopic(n, true, cb)
		return
	}
	st.pushTreeUndo()
	idx := n.IndexInParent()
	sib := &Node{
		ID:     st.allocID(),
		Text:   theme.Tr("新节点", "New Topic"),
		Parent: n.Parent,
	}
	inheritSiblingGroup(sib, n)
	kids := n.Parent.Children
	kids = append(kids, nil)
	copy(kids[idx+1:], kids[idx:])
	kids[idx] = sib
	n.Parent.Children = kids
	st.setSingleSelection(sib.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	st.beginEdit(sib, true)
}

// opAddTopic creates a new central topic next to ref (below, or above when before is
// set), turning a single-topic map into a multi-topic canvas on first use.
func (st *BlockState) opAddTopic(ref *Node, before bool, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	st.pushTreeUndo()
	if !st.Root.Virtual {
		only := st.Root
		forest := &Node{ID: st.allocID(), Virtual: true, Children: []*Node{only}}
		only.Parent = forest
		st.Root = forest
	}
	forest := st.Root
	idx := len(forest.Children)
	if ref != nil {
		if t := ref.TopicOf(); t != nil {
			if i := t.IndexInParent(); i >= 0 {
				idx = i + 1
				if before {
					idx = i
				}
			}
		}
	}
	topic := &Node{ID: st.allocID(), Text: defaultCentralTopicText(), Parent: forest}
	topic.Decor.Look = sheetLook(forest)
	kids := append(forest.Children, nil)
	copy(kids[idx+1:], kids[idx:])
	kids[idx] = topic
	forest.Children = kids
	st.setSingleSelection(topic.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	st.beginEdit(topic, true)
}

// opAddTopicAt creates a new central topic pinned at world point (wx, wy), preserving
// existing central topics' screen positions so right-click creation lands under the cursor.
func (st *BlockState) opAddTopicAt(wx, wy float32, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	st.pushTreeUndo()
	if !st.Root.Virtual {
		only := st.Root
		only.PosX, only.PosY, only.HasPos = only.X+only.W/2, only.Y, true
		forest := &Node{ID: st.allocID(), Virtual: true, Children: []*Node{only}}
		only.Parent = forest
		st.Root = forest
	} else {
		for _, t := range st.Root.Children {
			if !t.HasPos {
				t.PosX, t.PosY, t.HasPos = t.X+t.W/2, t.Y, true
			}
		}
	}
	forest := st.Root
	topic := &Node{
		ID:     st.allocID(),
		Text:   theme.Tr("中心主题", "Central Topic"),
		Parent: forest,
		PosX:   wx,
		PosY:   wy,
		HasPos: true,
	}
	topic.Decor.Look = sheetLook(forest)
	forest.Children = append(forest.Children, topic)
	st.selectedMarkID = ""
	st.setSingleSelection(topic.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	st.beginEdit(topic, true)
}

func (st *BlockState) opInsertParent(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil || n.IsTopic() {
		return
	}
	if lock, ok := st.lockedInSubtree(n); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.pushTreeUndo()
	oldParent := n.Parent
	idx := n.IndexInParent()
	wrapper := &Node{
		ID:       st.allocID(),
		Text:     theme.Tr("新节点", "New Topic"),
		Parent:   oldParent,
		Children: []*Node{n},
	}
	wrapper.Dir = n.Dir
	// A shared sibling frame now belongs to the wrapper at the old level.
	shared := groupsOutside([]*Node{n}, map[*Node]bool{n: true})
	n.Decor.Marks = slices.DeleteFunc(n.Decor.Marks, func(m mark) bool {
		if !isGroupMark(m) || !shared[m.ID] {
			return false
		}
		wrapper.Decor.Marks = append(wrapper.Decor.Marks, m)
		return true
	})
	oldParent.Children[idx] = wrapper
	n.Parent = wrapper
	st.setSingleSelection(wrapper.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	st.beginEdit(wrapper, true)
}

func (st *BlockState) opPromote(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil || n.IsTopic() || n.Parent.IsTopic() {
		return
	}
	if lock, ok := st.lockedInSubtree(n); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.pushTreeUndo()
	oldParent := n.Parent
	grand := oldParent.Parent
	idx := n.IndexInParent()
	oldParent.Children = append(oldParent.Children[:idx], oldParent.Children[idx+1:]...)
	pIdx := oldParent.IndexInParent()
	n.Dir = oldParent.Dir
	placeGroupMembers([]*Node{n}, grand, pIdx+1, n.Dir)
	kids := grand.Children
	kids = append(kids, nil)
	copy(kids[pIdx+2:], kids[pIdx+1:])
	kids[pIdx+1] = n
	grand.Children = kids
	n.Parent = grand
	st.setSingleSelection(n.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func (st *BlockState) opDemote(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil || n.IsTopic() {
		return
	}
	if lock, ok := st.lockedInSubtree(n); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	idx := n.IndexInParent()
	if idx <= 0 {
		return
	}
	st.pushTreeUndo()
	oldParent := n.Parent
	newParent := oldParent.Children[idx-1]
	oldParent.Children = append(oldParent.Children[:idx], oldParent.Children[idx+1:]...)
	newParent.Folded = false
	placeGroupMembers([]*Node{n}, newParent, len(newParent.Children), newParent.Dir)
	n.Parent = newParent
	newParent.Children = append(newParent.Children, n)
	st.setSingleSelection(n.ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func (st *BlockState) opDelete(cb Callbacks) {
	st.opDeleteWithNotice(time.Now(), cb)
}

func (st *BlockState) opDeleteWithNotice(now time.Time, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	if st.selectedMarkID != "" {
		st.deleteSelectedMark(cb)
		return
	}
	if st.hasMultiSelect() {
		if st.multiSelectDeletableCount() == 0 {
			st.showNotice(now, theme.Tr("至少保留一个中心主题", "Keep at least one central topic"))
			return
		}
		st.opDeleteMulti(cb)
		return
	}
	n := st.selectedNode()
	if n != nil && !isDeletable(n) {
		st.showNotice(now, theme.Tr("至少保留一个中心主题", "Keep at least one central topic"))
		return
	}
	st.opDeleteBranch(n, cb)
}

// isDeletable reports whether n can be removed: any branch, or a central topic
// while other central topics remain on the canvas.
func isDeletable(n *Node) bool {
	if n == nil || n.Virtual || n.Parent == nil {
		return false
	}
	return !n.IsTopic() || len(n.Parent.Children) > 1
}

func (st *BlockState) opDeleteBranch(n *Node, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil || !isDeletable(n) {
		return
	}
	if n.IsTopic() && len(Topics(st.Root)) <= 1 {
		return
	}
	if lock, ok := st.lockedInSubtree(n); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.pushTreeUndo()
	parent := n.Parent
	idx := n.IndexInParent()
	parent.Children = append(parent.Children[:idx], parent.Children[idx+1:]...)
	nextID := parent.ID
	if idx < len(parent.Children) {
		nextID = parent.Children[idx].ID
	} else if idx-1 >= 0 {
		nextID = parent.Children[idx-1].ID
	}
	st.setSingleSelection(nextID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func (st *BlockState) opDeleteMulti(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil || len(st.SelectedIDs) == 0 {
		return
	}
	targets := st.topLevelSelectedNodesExcludingRoot()
	if st.Root.Virtual {
		// Selected central topics go too (deleteTargetNodes keeps at least one).
		for _, t := range st.Root.Children {
			if st.SelectedIDs[t.ID] {
				targets = append(targets, t)
			}
		}
	}
	if len(targets) == 0 {
		st.clearMultiSelect()
		return
	}
	st.deleteTargetNodes(targets, cb)
}

func (st *BlockState) deleteTargetNodes(targets []*Node, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil || len(targets) == 0 {
		return
	}
	for _, n := range targets {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	}
	delSet := make(map[int]bool, len(targets))
	topicDel := 0
	for _, n := range targets {
		if isDeletable(n) && !delSet[n.ID] {
			delSet[n.ID] = true
			if n.IsTopic() {
				topicDel++
			}
		}
	}
	if st.Root.Virtual && topicDel > 0 && topicDel >= len(st.Root.Children) {
		// Never wipe every central topic: keep the first one.
		delete(delSet, st.Root.Children[0].ID)
	}
	if len(delSet) == 0 {
		st.clearMultiSelect()
		return
	}
	st.pushTreeUndo()

	nextSelID := st.rootTopicID()
	if cur := st.Root.FindByID(st.SelectedID); cur != nil {
		if !delSet[cur.ID] {
			nextSelID = cur.ID
		} else {
			// Highest deleted ancestor along the full chain: everything above it survives.
			topDel := cur
			for a := cur.Parent; a != nil; a = a.Parent {
				if delSet[a.ID] {
					topDel = a
				}
			}
			if survParent := topDel.Parent; survParent != nil {
				nextSelID = survParent.ID
				idx := topDel.IndexInParent()
				found := false
				for i := idx + 1; i < len(survParent.Children); i++ {
					if !delSet[survParent.Children[i].ID] {
						nextSelID = survParent.Children[i].ID
						found = true
						break
					}
				}
				if !found {
					for i := idx - 1; i >= 0; i-- {
						if !delSet[survParent.Children[i].ID] {
							nextSelID = survParent.Children[i].ID
							break
						}
					}
				}
			}
		}
	}

	var prune func(p *Node)
	prune = func(p *Node) {
		if p == nil || len(p.Children) == 0 {
			return
		}
		kept := p.Children[:0]
		for _, ch := range p.Children {
			if delSet[ch.ID] {
				continue
			}
			kept = append(kept, ch)
			prune(ch)
		}
		clear(p.Children[len(kept):])
		p.Children = kept
	}
	prune(st.Root)

	st.setSingleSelection(nextSelID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

// opDeleteSingle deletes only the selected node and splices its children into its parent.
func (st *BlockState) opDeleteSingle(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil || n.IsTopic() {
		return
	}
	if lock, ok := st.lockedByPeer(n.ID); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	if len(n.Children) == 0 {
		st.opDeleteBranch(n, cb)
		return
	}
	st.pushTreeUndo()
	parent := n.Parent
	idx := n.IndexInParent()
	promoted := make([]*Node, len(n.Children))
	for i, ch := range n.Children {
		ch.Parent = parent
		inheritSiblingGroup(ch, n)
		promoted[i] = ch
	}
	nextKids := make([]*Node, 0, len(parent.Children)-1+len(promoted))
	nextKids = append(nextKids, parent.Children[:idx]...)
	nextKids = append(nextKids, promoted...)
	nextKids = append(nextKids, parent.Children[idx+1:]...)
	parent.Children = nextKids
	st.setSingleSelection(promoted[0].ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func isGroupMark(m mark) bool { return m.Kind == "frame" || m.Kind == "summary" }

func carriesMark(n *Node, id string) bool {
	if n != nil {
		for _, m := range n.Decor.Marks {
			if m.ID == id {
				return true
			}
		}
	}
	return false
}

// The moving roots have been detached but still point at their old parents.
// A complete frame travels with them. A partial selection can leave its frame
// without stretching it across unrelated branches.
func placeGroupMembers(nodes []*Node, parent *Node, idx, dir int) {
	var left, right *Node
	if idx > 0 {
		left = parent.Children[idx-1]
	}
	if idx < len(parent.Children) {
		right = parent.Children[idx]
	}
	if parent.IsTopic() && dir != 0 {
		if left != nil && left.Dir != dir {
			left = nil
		}
		if right != nil && right.Dir != dir {
			right = nil
		}
	}
	remaining := groupsOutside(nodes, nil)
	for _, n := range nodes {
		n.Decor.Marks = slices.DeleteFunc(n.Decor.Marks, func(m mark) bool {
			return isGroupMark(m) && remaining[m.ID] && !carriesMark(left, m.ID) && !carriesMark(right, m.ID)
		})
		if left == nil || right == nil {
			continue
		}
		for _, m := range left.Decor.Marks {
			if isGroupMark(m) && carriesMark(right, m.ID) && !carriesMark(n, m.ID) {
				n.Decor.Marks = append(n.Decor.Marks, m)
			}
		}
	}
}

func groupsOutside(nodes []*Node, exclude map[*Node]bool) map[string]bool {
	seen := map[*Node]bool{}
	remaining := map[string]bool{}
	for _, n := range nodes {
		if n.Parent == nil || seen[n.Parent] || len(n.Decor.Marks) == 0 {
			continue
		}
		seen[n.Parent] = true
		for _, ch := range n.Parent.Children {
			if exclude[ch] {
				continue
			}
			for _, m := range ch.Decor.Marks {
				if isGroupMark(m) {
					remaining[m.ID] = true
				}
			}
		}
	}
	return remaining
}

func (st *BlockState) selectedGroup() []*Node {
	if st.selectedMarkID != "" {
		if a := findMarkerShape(st.Root, st.selectedMarkID); a != nil && isGroupMark(a.mark) {
			return a.nodes
		}
	}
	return nil
}

func (st *BlockState) opDuplicate(cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	targets := st.selectedGroup()
	if len(targets) == 0 {
		if st.hasMultiSelect() {
			targets = st.topLevelSelectedNodesExcludingRoot()
		} else if n := st.selectedNode(); n != nil {
			targets = []*Node{n}
		}
	}
	if len(targets) == 0 || targets[0].Parent == nil {
		return
	}
	st.pushTreeUndo()
	copies := make([]*Node, len(targets))
	selected := make(map[int]bool, len(targets))
	originals := make(map[*Node]bool, len(targets))
	now := time.Now()
	for i, n := range targets {
		cp := n.Clone()
		cp.HasPos = false
		cp.Dir = n.Dir
		cp.Parent = n.Parent
		st.NextID = cp.AssignIDs(st.NextID)
		st.motionFor(cp).born = now
		selected[cp.ID] = true
		originals[n] = true
		copies[i] = cp
	}
	// One ID translation for the entire selection preserves internal links
	// and gives the new group a distinct identity.
	rekeyMarkers(&Node{Virtual: true, Children: copies})
	var nextMark string
	outside := groupsOutside(targets, originals)
	for i, n := range targets {
		for j, m := range n.Decor.Marks {
			if !isGroupMark(m) {
				continue
			}
			if m.ID == st.selectedMarkID {
				nextMark = copies[i].Decor.Marks[j].ID
				continue
			}
			// Duplicating one member inside a larger group keeps it in that group.
			if outside[m.ID] {
				copies[i].Decor.Marks[j].ID = m.ID
			}
		}
	}
	// Keep each consecutive run together, with its copy immediately below it.
	for end := len(targets); end > 0; {
		n := targets[end-1]
		last := n.IndexInParent()
		start := end - 1
		for i := last - 1; i >= 0 && start > 0 && n.Parent.Children[i] == targets[start-1] && targets[start-1].Dir == n.Dir; i-- {
			start--
		}
		idx := last + 1
		n.Parent.Children = slices.Insert(n.Parent.Children, idx, copies[start:end]...)
		end = start
	}
	if nextMark != "" {
		st.selectMark(nextMark)
	} else {
		st.setSingleSelection(copies[0].ID)
		if len(copies) > 1 {
			st.SelectedIDs = selected
		}
	}
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func (st *BlockState) dragBranches(dragged *Node) []*Node {
	if len(st.dragFrame) > 0 && st.dragFrame[0] == dragged {
		return st.dragFrame
	}
	if st.SelectedIDs[dragged.ID] {
		return st.topLevelSelectedNodesExcludingRoot()
	}
	return []*Node{dragged}
}

func (st *BlockState) opReparent(dragged, target *Node, pos DragDropPos, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil || dragged == nil {
		return
	}
	nodes := st.dragBranches(dragged)
	parent, idx := dropSlot(nodes, target, pos)
	if parent == nil {
		return
	}
	for _, n := range nodes {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	}
	// Leave only the destination path expanded after a successful drop.
	for _, q := range st.dragOpened {
		if !q.IsAncestorOf(parent) {
			q.Folded = true
			st.scene = nil
		}
	}
	st.dragOpened = nil
	st.dragCamera = Camera{} // keep the destination in view after a successful drop
	st.pushTreeUndo()
	for _, n := range nodes {
		old, i := n.Parent, n.IndexInParent()
		if old == parent && i < idx {
			idx--
		}
		old.Children = slices.Delete(old.Children, i, i+1)
	}
	if pos == DropInside {
		st.setFolded(target, false)
	}
	dir := target.Dir
	if parent.IsTopic() && st.Layout == LayoutBoth && target == parent {
		dir = -1
		if len(parent.Children) == 0 {
			dir = 1
		}
	}
	placeGroupMembers(nodes, parent, idx, dir)
	parent.Children = slices.Insert(parent.Children, idx, nodes...)
	now := time.Now()
	for _, n := range nodes {
		n.Parent = parent
		if parent.IsTopic() && st.Layout == LayoutBoth {
			n.Dir = dir
		}
		st.motionFor(n).born = now
	}
	if len(st.dragFrame) == 0 {
		st.SelectedID = dragged.ID
	}
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func serializeNodesForClipboard(nodes []*Node) string {
	if len(nodes) == 0 {
		return ""
	}
	if len(nodes) == 1 {
		return SerializeSubtreeMarkdown(nodes[0])
	}
	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if s := SerializeSubtreeListItemMarkdown(n); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func (st *BlockState) opCopy(c *ui.Context) bool {
	if c == nil || st.Root == nil {
		return false
	}
	nodes := st.selectedGroup()
	if len(nodes) > 0 || st.hasMultiSelect() {
		if len(nodes) == 0 {
			nodes = st.topLevelSelectedNodes()
		}
		text := serializeNodesForClipboard(nodes)
		if text == "" {
			return false
		}
		c.Services().WriteClipboard(text)
		return true
	}
	n := st.selectedNode()
	if n == nil {
		return false
	}
	text := SerializeSubtreeMarkdown(n)
	if text == "" {
		return false
	}
	c.Services().WriteClipboard(text)
	return true
}

func (st *BlockState) opCut(c *ui.Context, cb Callbacks) bool {
	if cb.ReadOnly || c == nil || st.Root == nil {
		return false
	}
	if st.hasMultiSelect() {
		targets := st.topLevelSelectedNodesExcludingRoot()
		if len(targets) == 0 {
			return false
		}
		for _, t := range targets {
			if lock, ok := st.lockedInSubtree(t); ok {
				st.notifyNodeLocked(c.Now(), lock)
				return true
			}
		}
		text := serializeNodesForClipboard(targets)
		if text == "" {
			// Single empty-text leaf: encode as a list item so cut still copies what it removes.
			text = SerializeSubtreeListItemMarkdown(targets[0])
		}
		if text == "" {
			return false
		}
		c.Services().WriteClipboard(text)
		st.deleteTargetNodes(targets, cb)
		return true
	}
	n := st.selectedNode()
	if n == nil {
		return false
	}
	if !n.IsTopic() {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(c.Now(), lock)
			return true
		}
	}
	if !st.opCopy(c) {
		return false
	}
	if !n.IsTopic() {
		st.opDeleteBranch(n, cb)
	}
	return true
}

func (st *BlockState) opPaste(c *ui.Context, cb Callbacks) bool {
	if cb.ReadOnly || c == nil || st.Root == nil {
		return false
	}
	n := st.selectedNode()
	if n == nil {
		return false
	}
	raw := c.Services().ReadClipboard()
	nodes := ParseClipboardNodes(raw)
	if len(nodes) == 0 {
		return false
	}
	st.pushTreeUndo()
	st.setFolded(n, false)
	for _, ch := range nodes {
		st.motionFor(ch).born = time.Now()
		st.NextID = ch.AssignIDs(st.NextID)
		ch.Parent = n
		if n.IsTopic() && st.Layout == LayoutBoth {
			ch.Dir = -1
			if len(n.Children) == 0 || len(n.Children) < (len(nodes)+1)/2 && n.Children[0]==nodes[0] {
				ch.Dir = 1
			}
		}
		n.Children = append(n.Children, ch)
	}
	st.setSingleSelection(nodes[0].ID)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
	return true
}

func (st *BlockState) opExpandAll() {
	if st.Root == nil {
		return
	}
	// The outermost opened branch drives the whole cascade.
	var walk func(n *Node, hidden bool)
	walk = func(n *Node, hidden bool) {
		if hidden {
			n.Folded = false
		} else if n.Folded {
			st.setFolded(n, false)
			hidden = true
		}
		for _, ch := range n.Children {
			walk(ch, hidden)
		}
	}
	walk(st.Root, false)
}

func (st *BlockState) opCollapseAll() {
	if st.Root == nil {
		return
	}
	var walk func(n *Node)
	walk = func(n *Node) {
		if !n.Virtual && !n.IsTopic() && len(n.Children) > 0 {
			if n.Parent.IsTopic() {
				st.setFolded(n, true)
			} else {
				n.Folded = true
			}
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(st.Root)
	// If the currently selected node became hidden, select its nearest visible ancestor.
	if sel := st.selectedNode(); sel != nil {
		cur := sel
		for p := cur.Parent; p != nil; p = p.Parent {
			if p.Folded {
				cur = p
			}
		}
		st.SelectedID = cur.ID
	}
	st.pruneHiddenMultiSelect()
}

func (st *BlockState) hasAnyFolded() bool {
	if st.Root == nil {
		return false
	}
	found := false
	var walk func(n *Node)
	walk = func(n *Node) {
		if found {
			return
		}
		if n.Folded && len(n.Children) > 0 {
			found = true
			return
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(st.Root)
	return found
}

func (st *BlockState) opToggleExpandCollapseAll() {
	if st.hasAnyFolded() {
		st.opExpandAll()
	} else {
		st.opCollapseAll()
	}
}

func (st *BlockState) opToggleFold() {
	if st.hasMultiSelect() {
		var foldable []*Node
		anyExpanded := false
		for _, n := range st.topLevelSelectedNodes() {
			if len(n.Children) > 0 {
				foldable = append(foldable, n)
				if !n.Folded {
					anyExpanded = true
				}
			}
		}
		if len(foldable) == 0 {
			return
		}
		for _, n := range foldable {
			st.setFolded(n, anyExpanded)
		}
		if anyExpanded {
			st.pruneHiddenMultiSelect()
		}
		return
	}
	n := st.selectedNode()
	if n == nil || len(n.Children) == 0 {
		return
	}
	st.foldInPlace(n, !n.Folded)
	if n.Folded {
		st.pruneHiddenMultiSelect()
	}
}

func (st *BlockState) opMoveSibling(delta int, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	n := st.selectedNode()
	if n == nil || (n.IsTopic() && !st.Root.Virtual) {
		return
	}
	if lock, ok := st.lockedInSubtree(n); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	kids := n.Parent.Children
	i := n.IndexInParent()
	j := i + delta
	if i < 0 || j < 0 || j >= len(kids) {
		return
	}
	st.pushTreeUndo()
	n.Dir = kids[j].Dir
	kids = slices.Delete(kids, i, i+1)
	n.Parent.Children = kids
	placeGroupMembers([]*Node{n}, n.Parent, j, n.Dir)
	n.Parent.Children = slices.Insert(kids, j, n)
	st.EnsureVisiblePending = true
	st.commitChange(cb)
}

func (st *BlockState) opToggleTask(n *Node, cb Callbacks) {
	if cb.ReadOnly || n == nil {
		return
	}
	if st.hasMultiSelect() {
		st.toggleTasks(cb)
		return
	}
	if lock, ok := st.lockedByPeer(n.ID); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.pushUndo()
	if n.Task == nil {
		n.Task = BoolPtr(false)
	} else {
		n.Task = nil
	}
	st.commitChange(cb)
}

func (st *BlockState) opFlipTaskDone(n *Node, cb Callbacks) {
	if cb.ReadOnly || n == nil || n.Task == nil && !n.group {
		return
	}
	if n.group {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	} else if lock, ok := st.lockedByPeer(n.ID); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.pushUndo()
	now := time.Now()
	for cur := n; cur != nil && (cur == n || cur.group); cur = cur.Parent {
		m := st.motionFor(cur)
		m.fromProgress = m.progress(now, cur.progress)
		m.task = now
	}
	if n.group {
		setDone(n, n.progress != 1)
	} else {
		*n.Task = !*n.Task
	}
	if !st.SelectedIDs[n.ID] {
		st.setSingleSelection(n.ID)
	}
	st.commitChange(cb)
}

// opToggleTaskDoneOrCreate converts a non-task topic into an unchecked task,
// or flips completion state if it is already a task (Cmd+Enter).
func (st *BlockState) opToggleTaskDoneOrCreate(n *Node, cb Callbacks) {
	if cb.ReadOnly || n == nil {
		return
	}
	if n.Task == nil && !n.group {
		st.opToggleTask(n, cb)
		return
	}
	st.opFlipTaskDone(n, cb)
}

// NavigateHistory applies side buttons to the same history as the toolbar.
// Commit a pending rename before undo so redo can restore it, but never
// interrupt an IME session or a drag.
func (st *BlockState) NavigateHistory(forward bool, cb Callbacks) {
	if cb.ReadOnly || st.TutorialOpen || st.View == ViewSource || st.EditCompose != "" || st.LinkNodeID != 0 ||
		st.FindComposing || st.OutlineComposing || st.ComposeText != "" || st.Panning || st.BoxSelecting || st.DragNodeID != 0 || st.TopicDragID != 0 {
		return
	}
	if st.EditingID != 0 {
		if forward {
			return
		}
		st.finishEdit(true, cb)
	}
	if forward {
		if !st.canRedo(cb) {
			return
		}
		st.opRedo(cb)
	} else {
		if !st.canUndo(cb) {
			return
		}
		st.opUndo(cb)
	}
	st.focusCanvas(nil, cb)
}

func (st *BlockState) opUndo(cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	if cb.OnUndo != nil {
		cb.OnUndo()
		return
	}
	if len(st.Undo) == 0 || st.Root == nil {
		return
	}
	st.Redo = append(st.Redo, st.snapshot())
	snap := st.Undo[len(st.Undo)-1]
	st.Undo = st.Undo[:len(st.Undo)-1]
	if st.restoreSnapshot(snap) {
		st.commitChange(cb)
	}
}

func (st *BlockState) opRedo(cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	if cb.OnRedo != nil {
		cb.OnRedo()
		return
	}
	if len(st.Redo) == 0 || st.Root == nil {
		return
	}
	st.Undo = append(st.Undo, st.snapshot())
	snap := st.Redo[len(st.Redo)-1]
	st.Redo = st.Redo[:len(st.Redo)-1]
	if st.restoreSnapshot(snap) {
		st.commitChange(cb)
	}
}

func (st *BlockState) opNavigate(dir string) {
	n := st.selectedNode()
	if n == nil {
		return
	}
	st.clearMultiSelect()
	prevID := st.SelectedID
	switch dir {
	case "up":
		if n.Parent != nil { // central topics in a multi-topic map step between each other
			if i := n.IndexInParent(); i > 0 {
				st.SelectedID = n.Parent.Children[i-1].ID
			} else if next := st.findVerticalNeighbor(n, -1); next != nil {
				st.SelectedID = next.ID
			}
		}
	case "down":
		if n.Parent != nil {
			if i := n.IndexInParent(); i >= 0 && i+1 < len(n.Parent.Children) {
				st.SelectedID = n.Parent.Children[i+1].ID
			} else if next := st.findVerticalNeighbor(n, 1); next != nil {
				st.SelectedID = next.ID
			}
		}
	case "out":
		if len(n.Children) > 0 && n.Folded {
			st.setFolded(n, false)
			st.EnsureVisiblePending = true
			return
		}
		if n.IsOpen() {
			st.SelectedID = n.Children[0].ID
		}
	case "in":
		if !n.IsTopic() {
			st.SelectedID = n.Parent.ID
		}
	case "home":
		st.SelectedID = n.TopicOf().ID
	case "end":
		if st.Root != nil {
			cur := n
			if !cur.IsOpen() {
				cur = n.TopicOf()
			}
			for cur.IsOpen() {
				cur = cur.Children[len(cur.Children)-1]
			}
			st.SelectedID = cur.ID
		}
	}
	if st.SelectedID != prevID {
		st.EnsureVisiblePending = true
	}
}

// findVerticalNeighbor locates the visually nearest visible node strictly above (delta < 0)
// or below (delta > 0) n on the same branch side, preferring nodes at the same depth so
// arrow navigation smoothly crosses branch boundaries like native mind map apps.
func (st *BlockState) findVerticalNeighbor(n *Node, delta int) *Node {
	if st.Root == nil || n == nil {
		return nil
	}
	var bestSame, bestAny *Node
	bestSameDist := float32(1e9)
	bestAnyDist := float32(1e9)
	bestAnyDepthDiff := 1 << 20

	var walk func(cur *Node)
	walk = func(cur *Node) {
		if cur != n && !cur.IsTopic() && cur.Dir == n.Dir {
			dy := cur.Y - n.Y
			if (delta < 0 && dy < -0.5) || (delta > 0 && dy > 0.5) {
				dist := float32(math.Abs(float64(dy)))
				if cur.Depth == n.Depth {
					if dist < bestSameDist {
						bestSameDist = dist
						bestSame = cur
					}
				}
				dDiff := cur.Depth - n.Depth
				if dDiff < 0 {
					dDiff = -dDiff
				}
				if dist < bestAnyDist-0.5 || (math.Abs(float64(dist-bestAnyDist)) <= 0.5 && dDiff < bestAnyDepthDiff) {
					bestAnyDist = dist
					bestAnyDepthDiff = dDiff
					bestAny = cur
				}
			}
		}
		if cur.Folded {
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(st.Root)
	if bestSame != nil {
		return bestSame
	}
	return bestAny
}

func (st *BlockState) ensureNodeVisible(n *Node, vw, vh float32) {
	if n == nil || st.Camera.Scale <= 0 || vw <= 0 || vh <= 0 {
		return
	}
	visW := vw / st.Camera.Scale
	visH := vh / st.Camera.Scale
	padX := min(float32(36)/st.Camera.Scale, visW*0.3)
	padY := min(float32(30)/st.Camera.Scale, visH*0.3)
	left := n.X
	right := n.X + n.W
	y := n.Y
	if !st.reflow.start.IsZero() {
		for _, row := range st.reflow.rows {
			if row.node == n {
				y = row.to
				break
			}
		}
	}
	top := y - n.H/2
	bottom := y + n.H/2

	if left < st.Camera.X+padX {
		st.Camera.X = left - padX
	} else if right > st.Camera.X+visW-padX {
		st.Camera.X = right - visW + padX
	}
	if top < st.Camera.Y+padY {
		st.Camera.Y = top - padY
	} else if bottom > st.Camera.Y+visH-padY {
		st.Camera.Y = bottom - visH + padY
	}
}

func (st *BlockState) beginEdit(n *Node, fresh bool) {
	if n == nil {
		return
	}
	if lock, ok := st.lockedByPeer(n.ID); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.cancelViewFocus()
	st.clearMultiSelect()
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.EditingID = n.ID
	if fresh {
		st.motionFor(n).born = time.Now()
	}
	st.editAt = nil
	st.EditSeq++
	st.EditDraft = n.Text
	st.EditCompose = ""
	st.editLastLayoutText = ""
	st.EditFresh = fresh
	st.EditSelectAll = true
	st.EditFocusPending = true
	st.EditInsertNewlinePending = false
	st.EnsureVisiblePending = true
	st.ComposeText = ""
	st.LinkNodeID = 0
}

func (st *BlockState) beginEditWithText(n *Node, initial string) {
	if n == nil {
		return
	}
	if lock, ok := st.lockedByPeer(n.ID); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.cancelViewFocus()
	st.clearMultiSelect()
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.EditingID = n.ID
	st.editAt = nil
	st.EditSeq++
	st.EditDraft = initial
	st.EditCompose = ""
	st.editLastLayoutText = ""
	st.EditFresh = false
	st.EditSelectAll = false
	st.EditFocusPending = true
	st.EditInsertNewlinePending = false
	st.EnsureVisiblePending = true
	st.ComposeText = ""
	st.LinkNodeID = 0
}

func (st *BlockState) finishEdit(commit bool, cb Callbacks) {
	if st.EditingID == 0 {
		return
	}
	n := st.Root.FindByID(st.EditingID)
	st.EditingID = 0
	st.EditCompose = ""
	st.editLastLayoutText = ""
	st.EditFocusPending = false
	st.EditInsertNewlinePending = false
	st.EditHandle.CancelFocus()
	st.EditSelectAll = false
	st.ComposeText = ""
	st.lastKeyMod = 0
	st.Measure.ClearTextOverride()
	if commit && !cb.ReadOnly && n != nil {
		trimmed := normalizeNodeText(st.EditDraft)
		if trimmed != "" && trimmed != n.Text {
			if !st.EditFresh {
				st.pushUndo()
			}
			n.Text = trimmed
			st.commitChange(cb)
		} else if n.IsTopic() && strings.TrimSpace(n.Text) == "" {
			n.Text = defaultCentralTopicText()
			st.commitChange(cb)
		}
	}
	st.EditFresh = false
}

func (st *BlockState) canUndo(cb Callbacks) bool {
	if cb.ReadOnly {
		return false
	}
	if cb.CanUndo != nil {
		return cb.CanUndo()
	}
	return len(st.Undo) > 0
}

func (st *BlockState) canRedo(cb Callbacks) bool {
	if cb.ReadOnly {
		return false
	}
	if cb.CanRedo != nil {
		return cb.CanRedo()
	}
	return len(st.Redo) > 0
}

func (st *BlockState) invalidateLinkStatusCache() {
	if st.linkStatusCache != nil {
		clear(st.linkStatusCache)
	}
	st.linkStatusChecked = time.Time{}
}

func (st *BlockState) resolveLinkStatusCached(now time.Time, target string, cb Callbacks) LinkStatus {
	s := strings.TrimSpace(target)
	if s == "" {
		return LinkStatusNone
	}
	if ClassifyLink(s) == LinkWeb {
		return LinkStatusExternal
	}
	if cb.OnCheckLinkStatus == nil {
		return LinkStatusValid
	}
	if st.linkStatusCache == nil || st.linkStatusChecked.IsZero() || now.Sub(st.linkStatusChecked) >= 2*time.Second {
		st.linkStatusCache = make(map[string]LinkStatus, 8)
		st.linkStatusChecked = now
	}
	if cached, ok := st.linkStatusCache[s]; ok {
		return cached
	}
	status := cb.OnCheckLinkStatus(s)
	st.linkStatusCache[s] = status
	return status
}

func (st *BlockState) checkLinkStatusFresh(now time.Time, target string, cb Callbacks) LinkStatus {
	s := strings.TrimSpace(target)
	if s == "" {
		return LinkStatusNone
	}
	if ClassifyLink(s) == LinkWeb {
		return LinkStatusExternal
	}
	if cb.OnCheckLinkStatus == nil {
		return LinkStatusValid
	}
	status := cb.OnCheckLinkStatus(s)
	if st.linkStatusCache == nil {
		st.linkStatusCache = make(map[string]LinkStatus, 8)
	}
	st.linkStatusCache[s] = status
	st.linkStatusChecked = now
	return status
}

func (st *BlockState) openNodeLink(now time.Time, n *Node, cb Callbacks) {
	if n == nil {
		return
	}
	target := strings.TrimSpace(n.Link)
	if target == "" {
		return
	}
	status := st.checkLinkStatusFresh(now, target, cb)
	if status == LinkStatusBroken {
		if !cb.ReadOnly {
			st.setSingleSelection(n.ID)
			st.beginLinkEditBroken(n)
		} else if cb.OnNotify != nil {
			cb.OnNotify(theme.Tr("目标笔记不存在或已移动", "Linked note is missing or moved"), "warning")
		}
		return
	}
	if st.Fullscreen || st.fsAnimActive {
		st.ExitFullscreen(cb)
	}
	if cb.OnOpenLink != nil {
		cb.OnOpenLink(target)
	}
}

func (st *BlockState) beginLinkEdit(n *Node) {
	if n == nil {
		return
	}
	if lock, ok := st.lockedByPeer(n.ID); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	st.cancelViewFocus()
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.EditingID = 0
	st.ExportMenuOpen = false
	st.ShortcutsOpen = false
	st.ImportResult = nil
	st.LinkNodeID = n.ID
	st.LinkDraft = n.Link
	st.LinkActiveIdx = -1
	st.LinkBrokenNotice = false
	st.LinkListScroll.Y = 0
	st.LinkComposing = false
	st.LinkFocusPending = true
}

func (st *BlockState) beginLinkEditBroken(n *Node) {
	st.beginLinkEdit(n)
	st.LinkBrokenNotice = true
}

func (st *BlockState) applyLink(target string, cb Callbacks) {
	if cb.ReadOnly || st.LinkNodeID == 0 || st.Root == nil {
		st.LinkNodeID = 0
		st.LinkFocusPending = false
		st.LinkComposing = false
		st.LinkBrokenNotice = false
		st.LinkHandle.CancelFocus()
		return
	}
	n := st.Root.FindByID(st.LinkNodeID)
	st.LinkNodeID = 0
	st.LinkFocusPending = false
	st.LinkComposing = false
	st.LinkBrokenNotice = false
	st.LinkHandle.CancelFocus()
	if n == nil {
		return
	}
	target = strings.TrimSpace(target)
	if target != n.Link {
		st.pushUndo()
		n.Link = target
		st.invalidateLinkStatusCache()
		st.commitChange(cb)
	}
}

// OpenFind opens the in-canvas MindMap find bar (switching to Map view if needed).
func (st *BlockState) OpenFind() {
	if st == nil {
		return
	}
	if st.View != ViewMap {
		st.View = ViewMap
		st.AutoFitPending = true
	}
	st.ExportMenuOpen = false
	st.ShortcutsOpen = false
	st.LinkNodeID = 0
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.FindOpen = true
	st.FindComposing = false
	st.FindFocusPending = true
	st.cancelViewFocus()
	if strings.TrimSpace(st.FindQuery) != "" {
		st.recomputeFind(true)
	}
}

// CloseFind closes the in-canvas MindMap find bar and clears highlights.
func (st *BlockState) CloseFind() {
	if st == nil {
		return
	}
	st.FindOpen = false
	st.FindFocusPending = false
	st.FindComposing = false
	st.FindHandle.CancelFocus()
	st.FindMatchIDs = nil
	st.FindMatchSet = nil
	st.FindCurrentIdx = 0
}

func (st *BlockState) recomputeFind(expandAndCenter bool) {
	matches := FindMatches(st.Root, st.FindQuery)
	if len(matches) == 0 {
		st.FindMatchIDs = nil
		st.FindMatchSet = nil
		st.FindCurrentIdx = 0
		return
	}
	ids := make([]int, len(matches))
	set := make(map[int]bool, len(matches))
	for i, m := range matches {
		ids[i] = m.ID
		set[m.ID] = true
		if expandAndCenter {
			ExpandAncestors(m)
		}
	}
	st.FindMatchIDs = ids
	st.FindMatchSet = set
	if st.FindCurrentIdx < 0 || st.FindCurrentIdx >= len(ids) {
		st.FindCurrentIdx = 0
	}
	if expandAndCenter {
		curID := ids[st.FindCurrentIdx]
		st.setSingleSelection(curID)
		st.EnsureVisiblePending = true
	}
}

func (st *BlockState) stepFind(delta int) {
	n := len(st.FindMatchIDs)
	if n == 0 || st.Root == nil {
		return
	}
	st.FindCurrentIdx = ((st.FindCurrentIdx+delta)%n + n) % n
	curID := st.FindMatchIDs[st.FindCurrentIdx]
	if node := st.Root.FindByID(curID); node != nil {
		ExpandAncestors(node)
		st.setSingleSelection(node.ID)
		st.EnsureVisiblePending = true
	}
}

// ToggleLayout switches between right-side and balanced layouts.
// viewOrder is the ⌘1 / ⌘2 / ⌘3 order of the header view tabs.
var viewOrder = [...]ViewMode{ViewMap, ViewOutline, ViewSource}

func viewForDigitKey(key ui.Key) (ViewMode, bool) {
	if key >= ui.Key1 && int(key-ui.Key1) < len(viewOrder) {
		return viewOrder[key-ui.Key1], true
	}
	return "", false
}

func viewShortcutLabel(mode ViewMode) string {
	for i, m := range viewOrder {
		if m == mode {
			if theme.IsMacOS() {
				return fmt.Sprintf("⌘%d", i+1)
			}
			return fmt.Sprintf("Ctrl+%d", i+1)
		}
	}
	return ""
}

// SwitchView changes the active view tab. focus moves keyboard focus into the
// new view so chained shortcuts keep working without a mouse click.
func (st *BlockState) SwitchView(mode ViewMode, focus bool, cb Callbacks) {
	if st == nil {
		return
	}
	st.resetTools()
	st.hand = false
	st.finishEdit(!cb.ReadOnly, cb)
	st.endTopicDrag(false, Callbacks{})
	if mode != ViewMap && st.FindOpen {
		st.CloseFind()
	}
	st.LinkNodeID = 0
	st.LinkBrokenNotice = false
	st.LinkFocusPending = false
	st.LinkComposing = false
	st.FindComposing = false
	st.LinkHandle.CancelFocus()
	st.ExportMenuOpen = false
	st.ShortcutsOpen = false
	st.ImportResult = nil
	st.ImportUndoBefore = ""
	st.ImportUndoAfter = ""
	st.OutlineUndoNodeID = 0
	st.OutlineComposing = false
	st.OutlineInsertNewlineID = 0
	st.SourceComposing = false
	st.ComposeText = ""
	st.lastKeyMod = 0
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.Panning = false
	st.resetBoxSelect()
	st.resetDrag()
	st.clearMultiSelect()
	if st.View != mode {
		st.HintScroll.X = 0
	}
	st.View = mode
	st.fsCamAnimActive = false
	if mode == ViewMap {
		st.AutoFitPending = true
	}
	if !focus {
		return
	}
	st.RequestFocus(true)
	if mode == ViewOutline && st.SelectedID != 0 {
		if activeRoot := st.outlineActiveRoot(); activeRoot != nil {
			targetID := outlineVisibleFocusTarget(activeRoot, 0, st.SelectedID)
			if target := activeRoot.FindByID(targetID); target != nil {
				st.focusOutlineNode(target.ID, utf8.RuneCountInString(target.Text))
			}
		}
		st.viewFocusPending = false
		st.viewFocusPreventScroll = false
	}
	if cb.OnRequestFocus != nil {
		cb.OnRequestFocus()
	}
}

// captureBlockTextKey queues block-scoped chords typed inside a text field so
// the field never swallows them.
func (st *BlockState) captureBlockTextKey(k ui.TextKey) bool {
	if isMMPrimaryMod(k.Mods) {
		if mode, ok := viewForDigitKey(k.Key); ok {
			st.pendingView = mode
			return true
		}
	}
	if isMMPrimaryShiftMod(k.Mods) && k.Key == ui.KeyEnter {
		st.pendingFSToggle = true
		return true
	}
	if (isMMPrimaryShiftMod(k.Mods) && k.Key == ui.KeySlash) || (theme.IsMacOS() && k.Mods == 0 && k.Key == ui.KeyF1) {
		st.pendingShortcuts = true
		return true
	}
	return false
}

// handleBlockShortcuts runs chords scoped to this block. They only fire while
// the block owns focus or is fullscreen, so ⌘1-9 still switch editor tabs
// everywhere else.
func (st *BlockState) handleBlockShortcuts(c *ui.Context, fullscreen bool, cb Callbacks) {
	view, fsToggle, toggleShortcuts := st.pendingView, st.pendingFSToggle, st.pendingShortcuts
	st.pendingView, st.pendingFSToggle, st.pendingShortcuts = "", false, false
	if !fullscreen && !st.HasFocus(c) && view == "" && !fsToggle && !toggleShortcuts {
		return
	}
	if view == "" {
		for _, mode := range viewOrder {
			if d := viewDigitKey(mode); c.Shortcut(ui.Cmd, d) {
				view = mode
				break
			}
		}
	}
	if !fsToggle && c.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter) {
		fsToggle = true
	}
	if !toggleShortcuts && !c.ShortcutRepeated() &&
		(c.Shortcut(ui.Cmd|ui.Shift, ui.KeySlash) || (theme.IsMacOS() && c.Shortcut(0, ui.KeyF1))) {
		toggleShortcuts = true
	}
	if view != "" {
		st.SwitchView(view, true, cb)
		c.Invalidate()
	}
	if fsToggle {
		if fullscreen {
			st.ExitFullscreen(cb)
		} else {
			st.EnterFullscreen(cb)
		}
		c.Invalidate()
	}
	if toggleShortcuts {
		if st.ShortcutsOpen {
			st.ShortcutsOpen = false
		} else {
			st.openShortcutsPopover()
		}
		c.Invalidate()
	}
}

func viewDigitKey(mode ViewMode) ui.Key {
	for i, m := range viewOrder {
		if m == mode {
			return ui.Key1 + ui.Key(i)
		}
	}
	return 0
}

func (st *BlockState) ToggleLayout() {
	if st == nil {
		return
	}
	if st.Layout == LayoutRight {
		st.Layout = LayoutBoth
	} else {
		st.Layout = LayoutRight
	}
	st.LayoutSet = true
	st.fsCamAnimActive = false
	st.AutoFitPending = true
}

// OpenExportMenu opens the MindMap export menu popover.
func (st *BlockState) OpenExportMenu() {
	if st == nil {
		return
	}
	if st.View == ViewSource {
		st.View = ViewMap
		st.AutoFitPending = true
	}
	st.LinkNodeID = 0
	st.ShortcutsOpen = false
	st.ImportResult = nil
	st.ImportUndoBefore = ""
	st.ImportUndoAfter = ""
	st.ExportMenuScroll.Y = 0
	st.moreMenu = false
	st.ExportMenuOpen = true
}

func (st *BlockState) applyImportedTree(root *Node, report ImportReport, cb Callbacks) {
	if cb.ReadOnly || root == nil {
		return
	}
	prevSource := st.LastSource
	nextSource := st.joined(SerializeMarkdown(root))
	changed := nextSource != prevSource
	if changed {
		st.pushUndo()
	}
	st.clearTransientNodeState()
	st.Root = root
	st.NextID = maxNodeID(root)
	st.SelectedID = root.ID
	st.AutoFitPending = true
	st.View = ViewMap
	st.invalidateLinkStatusCache()
	if report.HasDropped() || report.Nodes > 0 {
		rep := report
		st.ImportResult = &rep
	}
	if changed {
		st.ImportUndoBefore = prevSource
		st.ImportUndoAfter = nextSource
		st.commitChange(cb)
	} else {
		st.ImportUndoBefore = ""
		st.ImportUndoAfter = ""
		if st.FindOpen {
			st.recomputeFind(false)
		}
	}
}

func (st *BlockState) canUndoImport(cb Callbacks) bool {
	if cb.ReadOnly || st.ImportUndoBefore == "" || st.ImportUndoAfter == "" {
		return false
	}
	return st.LastSource == st.ImportUndoAfter
}

func (st *BlockState) opUndoImport(cb Callbacks) {
	if !st.canUndoImport(cb) {
		st.ImportResult = nil
		st.ImportUndoBefore = ""
		st.ImportUndoAfter = ""
		return
	}
	before := st.ImportUndoBefore
	st.ImportResult = nil
	st.ImportUndoBefore = ""
	st.ImportUndoAfter = ""
	st.clearTransientNodeState()
	st.pushUndo()
	st.loadSheets(before)
	restored := ParseMarkdown(st.sheetSource())
	st.Root = restored
	st.NextID = max(st.NextID, maxNodeID(restored))
	st.SelectedID = restored.ID
	st.AutoFitPending = true
	st.invalidateLinkStatusCache()
	st.commitChange(cb)
}

func (st *BlockState) triggerImport(cb Callbacks) {
	if cb.ReadOnly || cb.OnPickImportFile == nil {
		return
	}
	st.ExportMenuOpen = false
	st.ShortcutsOpen = false
	cb.OnPickImportFile(func(root *Node, report ImportReport) {
		st.applyImportedTree(root, report, cb)
	})
}

func (st *BlockState) triggerExport(format Format, cb Callbacks) {
	if st.Root == nil || cb.OnSaveExportFile == nil {
		return
	}
	st.ExportMenuOpen = false
	pal := ResolveExportPalette(st.ExportTheme)
	data, err := ExportBytes(st.Root, st.Layout, format, pal)
	if err != nil {
		if cb.OnNotify != nil {
			cb.OnNotify(theme.Tr("导出失败：", "Export failed: ")+err.Error(), "danger")
		}
		return
	}
	base := sanitizeFileBase(FirstTopic(st.Root).Text)
	ext := string(format)
	cb.OnSaveExportFile(base+"."+ext, ext, data, func(savedPath string, saveErr error) {
		if cb.OnNotify == nil {
			return
		}
		if saveErr != nil {
			cb.OnNotify(theme.Tr("导出失败：", "Export failed: ")+saveErr.Error(), "danger")
			return
		}
		displayName := base + "." + ext
		if savedBase := strings.TrimSpace(savedPath); savedBase != "" {
			if idx := strings.LastIndexAny(savedBase, "/\\"); idx >= 0 {
				savedBase = savedBase[idx+1:]
			}
			if savedBase != "" {
				displayName = savedBase
			}
		}
		cb.OnNotify(theme.Tr("已导出 "+displayName, "Exported "+displayName), "success")
	})
}

func (st *BlockState) copyPNGToClipboard(c *ui.Context, cb Callbacks) {
	if st.Root == nil || c == nil {
		return
	}
	st.ExportMenuOpen = false
	pal := ResolveExportPalette(st.ExportTheme)
	data, err := ExportPNG(st.Root, st.Layout, pal)
	if err != nil {
		if cb.OnNotify != nil {
			cb.OnNotify(theme.Tr("复制图片失败：", "Copy PNG failed: ")+err.Error(), "danger")
		}
		return
	}
	c.Services().WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, data))))
	if cb.OnNotify != nil {
		cb.OnNotify(theme.Tr("已复制 PNG 图片", "Copied PNG image"), "success")
	}
}

func (st *BlockState) copyMarkdownToClipboard(c *ui.Context, cb Callbacks) {
	if st.Root == nil || c == nil {
		return
	}
	st.ExportMenuOpen = false
	c.Services().WriteClipboard(SerializeMarkdown(st.Root))
	if cb.OnNotify != nil {
		cb.OnNotify(theme.Tr("已复制 Markdown", "Copied Markdown"), "success")
	}
}

func sanitizeFileBase(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return "mindmap"
	}
	replacer := strings.NewReplacer("/", "-", "\\", "-", ":", "-", "*", "-", "?", "-", "\"", "", "<", "", ">", "", "|", "")
	s = strings.TrimSpace(replacer.Replace(s))
	if s == "" {
		return "mindmap"
	}
	return s
}

const (
	fsEnterDuration = 220 * time.Millisecond
	fsExitDuration  = 190 * time.Millisecond
	fsEscHintHold   = 2200 * time.Millisecond
	fsEscHintFade   = 300 * time.Millisecond
	fsEscHintTotal  = fsEscHintHold + fsEscHintFade
)

var fsTransitionEase = ui.CubicBezier(0.22, 1, 0.36, 1)

// SetEditorBounds records the host editor root rectangle in window DIPs so
// fullscreen enter/exit transitions align seamlessly with the inline card.
func (st *BlockState) SetEditorBounds(r ui.Rect) {
	if st == nil {
		return
	}
	if r.W > 0 && r.H > 0 {
		st.editorBounds = r
		st.editorBoundsValid = true
	} else {
		st.editorBounds = ui.Rect{}
		st.editorBoundsValid = false
	}
}

// IsFullscreenOverlayActive reports whether the fullscreen overlay should be
// rendered (either logically open or animating out back to the inline card).
func (st *BlockState) IsFullscreenOverlayActive() bool {
	if st == nil {
		return false
	}
	return st.Fullscreen || st.fsAnimActive
}

func (st *BlockState) effectiveCfg() Config {
	if st.lastCfgSet {
		return st.lastCfg
	}
	cfg := DefaultConfig()
	cfg.Enabled = true
	return cfg
}

func (st *BlockState) inlineRelRect() ui.Rect {
	return ui.Rect{
		X: st.inlineCardRect.X - st.editorBounds.X,
		Y: st.inlineCardRect.Y - st.editorBounds.Y,
		W: st.inlineCardRect.W,
		H: st.inlineCardRect.H,
	}
}

func clipRect(r, bounds ui.Rect) ui.Rect {
	x0 := max(r.X, bounds.X)
	y0 := max(r.Y, bounds.Y)
	x1 := min(r.X+r.W, bounds.X+bounds.W)
	y1 := min(r.Y+r.H, bounds.Y+bounds.H)
	if x1 <= x0 || y1 <= y0 {
		return ui.Rect{}
	}
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (st *BlockState) clippedInlineRelRect() ui.Rect {
	if !st.editorBoundsValid || st.editorBounds.W <= 0 || st.editorBounds.H <= 0 {
		return ui.Rect{}
	}
	if !st.inlineCardRectValid || st.inlineCardRect.W <= 0 || st.inlineCardRect.H <= 0 {
		return ui.Rect{}
	}
	return clipRect(st.inlineRelRect(), ui.Rect{W: st.editorBounds.W, H: st.editorBounds.H})
}

func (st *BlockState) isInlineRendered() bool {
	if !st.inlineRenderedThisFrame && !st.inlineRenderedLastFrame {
		return false
	}
	if st.editorBoundsValid && st.inlineCardRectValid {
		clipped := st.clippedInlineRelRect()
		return clipped.W > 0 && clipped.H > 0
	}
	return true
}

func (st *BlockState) hasValidFullscreenTransitionCoords() bool {
	if !st.inlineRenderedThisFrame && !st.inlineRenderedLastFrame {
		return false
	}
	clipped := st.clippedInlineRelRect()
	return clipped.W >= 60 && clipped.H >= 60
}

func (st *BlockState) shouldAnimateFullscreen() bool {
	if testing.Testing() || bui.IsProbeEnabled() || st.reduceMotion {
		return false
	}
	return st.hasValidFullscreenTransitionCoords()
}

func (st *BlockState) expectedCanvasSize(fullscreen bool) (float32, float32) {
	cfg := st.effectiveCfg()
	if fullscreen {
		hdrH := mindMapHeaderHeight()
		if st.View == ViewMap {
			hdrH = 0
		} else if st.fsHeaderH > hdrH {
			hdrH = st.fsHeaderH
		}
		if st.fsWinW > 0 && st.fsWinH > 0 {
			h := st.fsWinH - hdrH
			if cfg.ShowHints && st.View == ViewOutline {
				h -= mindMapHintBandHeight()
			}
			if h < 1 {
				h = 1
			}
			return st.fsWinW, h
		}
		if st.editorBoundsValid && st.editorBounds.W > 0 && st.editorBounds.H > 0 {
			h := st.editorBounds.H - hdrH
			if cfg.ShowHints && st.View == ViewOutline {
				h -= mindMapHintBandHeight()
			}
			if h < 1 {
				h = 1
			}
			return st.editorBounds.W, h
		}
		return 600, 360
	}
	var w float32
	if st.inlineCardRectValid && st.inlineCardRect.W > 2 {
		w = st.inlineCardRect.W - 2
	} else if st.inlineCanvasW > 0 {
		w = st.inlineCanvasW
	}
	if w <= 0 {
		w = 600
	}
	h := st.inlineCanvasHeight(cfg)
	if h <= 0 {
		h = st.inlineCanvasH
	}
	if h <= 0 {
		h = 360
	}
	return w, h
}

func (st *BlockState) canReuseSavedInlineCam() bool {
	if !st.fsSavedInlineCamValid || st.LastSource != st.fsSavedInlineSource || st.Layout != st.fsSavedInlineLayout {
		return false
	}
	if st.fsSavedInlineCanvasW <= 0 || st.fsSavedInlineCanvasH <= 0 {
		return false
	}
	curW, curH := st.expectedCanvasSize(false)
	if curW <= 0 || curH <= 0 {
		return false
	}
	return math.Abs(float64(curW-st.fsSavedInlineCanvasW)) <= 2 &&
		math.Abs(float64(curH-st.fsSavedInlineCanvasH)) <= 2
}

func (st *BlockState) currentInlineCanvasSize() (float32, float32) {
	if st.inlineCanvasW > 0 && st.inlineCanvasH > 0 {
		return st.inlineCanvasW, st.inlineCanvasH
	}
	return st.expectedCanvasSize(false)
}

func (st *BlockState) prepareFullscreenTransition(cb Callbacks) {
	st.finishEdit(true, cb)
	st.ComposeText = ""
	st.LinkNodeID = 0
	st.LinkFocusPending = false
	st.LinkBrokenNotice = false
	st.ExportMenuOpen = false
	st.ShortcutsOpen = false
	st.ImportResult = nil
	st.ImportUndoBefore = ""
	st.ImportUndoAfter = ""
	st.clearPanGesture(false)
	st.resetTools()
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.resetDrag()
}

// EnterFullscreen enters fullscreen mode cleanly, capturing inline layout and
// camera state for a smooth expansion transition.
func (st *BlockState) EnterFullscreen(cb Callbacks) {
	if st == nil {
		return
	}
	st.prepareFullscreenTransition(cb)
	if st.Fullscreen {
		return
	}
	if !st.fsAnimActive {
		st.fsSavedInlineCam = st.Camera
		st.fsSavedInlineCamValid = st.CameraInit
		st.fsSavedInlineSource = st.LastSource
		st.fsSavedInlineLayout = st.Layout
		st.fsSavedInlineCanvasW, st.fsSavedInlineCanvasH = st.currentInlineCanvasSize()
		st.fsBorderFocused = st.lastInlineFocused
	}
	st.Fullscreen = true
	st.fsInlineJustLanded = false
	st.fsFocusRestorePending = false
	st.fsFocusRestoreUntil = time.Time{}
	st.fsEscHintStart = time.Time{}
	st.fsEscHintShown = false
	st.RequestFocus(true)

	// Avoid resizing the overlay and camera every frame during initial loading.
	warm := !st.firstInlineAt.IsZero() && time.Since(st.firstInlineAt) >= time.Second
	if (warm || st.fsAnimActive) && st.shouldAnimateFullscreen() {
		fromP := float32(0)
		if st.fsAnimActive {
			fromP = clampFloat32(st.fsVisualProgress, 0, 1)
		}
		st.fsAnimActive = true
		st.fsAnimEntering = true
		st.fsAnimFromProgress = fromP
		st.fsVisualProgress = fromP
		st.fsAnimStart = time.Time{}
		st.fsCamProgress = 0
		st.fsCamToValid = false
		if st.View == ViewMap && st.Root != nil {
			st.fsCamAnimActive = true
			if fromP > 0 && st.CameraInit && st.LastCanvasW > 0 && st.LastCanvasH > 0 {
				st.fsCamFrom = st.Camera
				st.fsCamFromW, st.fsCamFromH = st.LastCanvasW, st.LastCanvasH
				st.fsCamFromValid = true
			} else if st.fsSavedInlineCamValid && st.fsSavedInlineCanvasW > 0 && st.fsSavedInlineCanvasH > 0 {
				st.fsCamFrom = st.fsSavedInlineCam
				st.fsCamFromW, st.fsCamFromH = st.fsSavedInlineCanvasW, st.fsSavedInlineCanvasH
				st.fsCamFromValid = true
			} else {
				st.fsCamFromValid = false
			}
		} else {
			st.fsCamAnimActive = false
		}
		st.AutoFitPending = false
		return
	}

	st.fsAnimActive = false
	st.fsAnimEntering = false
	st.fsVisualProgress = 1
	st.fsCamAnimActive = false
	st.AutoFitPending = true
}

func (st *BlockState) finishExitAnimation() {
	st.fsAnimActive = false
	st.fsAnimEntering = false
	st.fsVisualProgress = 0
	st.fsCamAnimActive = false
	st.fsInlineJustLanded = true
	st.showNotice(time.Now(), theme.Tr("已返回笔记", "Returned to note"))
	if st.isInlineRendered() {
		st.fsFocusRestorePending = true
		st.fsFocusRestoreUntil = time.Now().Add(150 * time.Millisecond)
	} else {
		st.fsFocusRestorePending = false
		st.fsFocusRestoreUntil = time.Time{}
	}

	unchanged := st.canReuseSavedInlineCam()
	if unchanged {
		st.Camera = st.fsSavedInlineCam
		st.CameraInit = true
		st.AutoFitPending = false
	} else if st.fsCamToValid {
		st.Camera = st.fsCamTo
		st.CameraInit = true
		st.AutoFitPending = false
	} else {
		st.AutoFitPending = true
	}
	if w, h := st.expectedCanvasSize(false); w > 0 && h > 0 {
		st.LastCanvasW, st.LastCanvasH = w, h
	} else {
		st.LastCanvasW, st.LastCanvasH = 0, 0
	}
}

func (st *BlockState) consumeFullscreenFocusRestore() bool {
	if !st.fsFocusRestorePending {
		return false
	}
	st.fsFocusRestorePending = false
	until := st.fsFocusRestoreUntil
	st.fsFocusRestoreUntil = time.Time{}
	if !until.IsZero() && time.Now().After(until) {
		return false
	}
	return true
}

// CancelFullscreen immediately clears fullscreen, animation, edit, and popup states
// without scheduling focus restoration (used when the block is deleted or converted).
func (st *BlockState) CancelFullscreen() {
	if st == nil {
		return
	}
	st.Fullscreen = false
	st.fsAnimActive = false
	st.fsAnimEntering = false
	st.fsAnimStart = time.Time{}
	st.fsAnimFromProgress = 0
	st.fsVisualProgress = 0
	st.fsCamAnimActive = false
	st.fsCamProgress = 0
	st.fsCamFromValid = false
	st.fsCamToValid = false
	st.fsInlineJustLanded = false
	st.fsFocusRestorePending = false
	st.fsFocusRestoreUntil = time.Time{}
	st.fsBorderFocused = false
	st.fsEscHintStart = time.Time{}
	st.fsEscHintShown = false
	st.inlineBodyMountedThisFrame = false
	st.inlineRenderedThisFrame = false
	st.inlineRenderedLastFrame = false
	st.EditingID = 0
	st.EditDraft = ""
	st.EditCompose = ""
	st.editLastLayoutText = ""
	st.EditFocusPending = false
	st.ComposeText = ""
	st.LinkNodeID = 0
	st.LinkFocusPending = false
	st.LinkBrokenNotice = false
	st.ExportMenuOpen = false
	st.ShortcutsOpen = false
	st.ImportResult = nil
	st.ImportUndoBefore = ""
	st.ImportUndoAfter = ""
	st.clearPanGesture(false)
	st.resetTools()
	st.SpaceHeld = false
	st.SpaceUsedForPan = false
	st.lastKeyMod = 0
	st.resetBoxSelect()
	st.clearMultiSelect()
	st.resetDrag()
	st.Measure.ClearTextOverride()
	st.SetEditorBounds(ui.Rect{})
}

func (st *BlockState) snapFullscreenTransition() {
	st.fsAnimActive = false
	st.fsAnimEntering = false
	if st.Fullscreen {
		st.fsVisualProgress = 1
		st.fsCamAnimActive = false
		st.AutoFitPending = true
		return
	}
	st.finishExitAnimation()
}

// ExitFullscreen exits fullscreen mode cleanly, collapsing smoothly back to the
// inline card and restoring or refitting the inline camera.
func (st *BlockState) ExitFullscreen(cb Callbacks) {
	if st == nil {
		return
	}
	st.prepareFullscreenTransition(cb)
	if !st.Fullscreen && !st.fsAnimActive {
		return
	}
	if !st.Fullscreen && st.fsAnimActive && !st.fsAnimEntering && st.shouldAnimateFullscreen() {
		return
	}
	wasFullscreen := st.Fullscreen
	st.Fullscreen = false
	st.fsFocusRestorePending = false
	st.fsFocusRestoreUntil = time.Time{}
	unchanged := st.canReuseSavedInlineCam()

	if st.shouldAnimateFullscreen() && (wasFullscreen || st.fsVisualProgress > 0) {
		fromP := float32(1)
		if st.fsAnimActive {
			fromP = clampFloat32(st.fsVisualProgress, 0, 1)
		}
		st.fsAnimActive = true
		st.fsAnimEntering = false
		st.fsAnimFromProgress = fromP
		st.fsVisualProgress = fromP
		st.fsAnimStart = time.Time{}
		st.fsCamProgress = 0
		if st.View == ViewMap && st.Root != nil {
			st.fsCamAnimActive = true
			st.fsCamFrom = st.Camera
			st.fsCamFromW, st.fsCamFromH = st.LastCanvasW, st.LastCanvasH
			st.fsCamFromValid = st.CameraInit && st.LastCanvasW > 0 && st.LastCanvasH > 0
			if unchanged && st.fsSavedInlineCanvasW > 0 && st.fsSavedInlineCanvasH > 0 {
				st.fsCamTo = st.fsSavedInlineCam
				st.fsCamToW, st.fsCamToH = st.fsSavedInlineCanvasW, st.fsSavedInlineCanvasH
				st.fsCamToValid = true
			} else {
				st.fsCamToValid = false
			}
		} else {
			st.fsCamAnimActive = false
		}
		st.AutoFitPending = false
		return
	}

	st.fsCamToValid = false
	st.finishExitAnimation()
}

func mindMapHeaderHeight() float32 {
	return theme.GlassCapsuleHeight + 2*theme.GlassShellPad
}

func mindMapHintBandHeight() float32 {
	if theme.GlassShellEnabled() {
		return theme.GlassCapsuleHeight + theme.Space4 + theme.GlassShellPad
	}
	return theme.HeightControl
}

func (st *BlockState) inlineCanvasHeight(cfg Config) float32 {
	if st.inlineHeightOverride > 0 {
		return st.inlineHeightOverride
	}
	height := cfg.InlineHeightDIP()
	if theme.GlassShellEnabled() && st.editorBoundsValid && st.editorBounds.H > 0 {
		// Leave room for the title of the note and the card's own controls on short windows.
		maxHeight := st.editorBounds.H * 0.60
		if cfg.ShowHints && st.View == ViewOutline {
			maxHeight -= mindMapHintBandHeight()
		}
		height = min(height, max(maxHeight, (Config{Height: HeightCompact}).InlineHeightDIP()))
	}
	return height
}

func (st *BlockState) inlinePlaceholderInnerHeight(cfg Config) float32 {
	h := mindMapHeaderHeight() + st.inlineCanvasHeight(cfg)
	if cfg.ShowHints && st.View == ViewOutline {
		h += mindMapHintBandHeight()
	}
	return h
}

func lerpFloat32(a, b, t float32) float32 {
	return a + (b-a)*t
}

func lerpRect(a, b ui.Rect, t float32) ui.Rect {
	return ui.Rect{
		X: lerpFloat32(a.X, b.X, t),
		Y: lerpFloat32(a.Y, b.Y, t),
		W: lerpFloat32(a.W, b.W, t),
		H: lerpFloat32(a.H, b.H, t),
	}
}

func lerpCameraViewport(from, to Camera, fromW, fromH, toW, toH, curW, curH, t float32) Camera {
	t = max(0, min(t, 1))
	fromScale := from.Scale
	if fromScale <= 0 {
		fromScale = 1
	}
	toScale := to.Scale
	if toScale <= 0 {
		toScale = 1
	}
	scale := lerpFloat32(fromScale, toScale, t)
	if scale <= 0 {
		scale = 1
	}
	if fromW > 0 && fromH > 0 && toW > 0 && toH > 0 && curW > 0 && curH > 0 {
		fromCX := from.X + (fromW*0.5)/fromScale
		fromCY := from.Y + (fromH*0.5)/fromScale
		toCX := to.X + (toW*0.5)/toScale
		toCY := to.Y + (toH*0.5)/toScale
		cx := lerpFloat32(fromCX, toCX, t)
		cy := lerpFloat32(fromCY, toCY, t)
		return Camera{
			X:     cx - (curW*0.5)/scale,
			Y:     cy - (curH*0.5)/scale,
			Scale: scale,
		}
	}
	return Camera{
		X:     lerpFloat32(from.X, to.X, t),
		Y:     lerpFloat32(from.Y, to.Y, t),
		Scale: scale,
	}
}

// --- Inline & Fullscreen Render Entry Points ---

// RenderInline renders the map and reports whether the pointer is over its live card.
func (st *BlockState) RenderInline(c *ui.Context, id string, source string, cfg Config, focused bool, cb Callbacks) bool {
	st.tabFocusClaimedThisFrame = false
	if st.firstInlineAt.IsZero() {
		st.firstInlineAt = time.Now()
	}
	st.inlineRenderedThisFrame = true
	st.inlineRenderedLastFrame = true
	st.SyncSource(source, cfg)
	cb.allPeerSelections = cb.PeerSelections
	st.allSheetPeers = st.peersBySheet(cb.allPeerSelections)
	cb.PeerSelections = st.sheetPeers(cb.allPeerSelections)
	st.refreshPeerLocks(cb.PeerSelections, cb.LocalClientID, c.Now(), cb)
	st.lastCfg = cfg
	st.lastCfgSet = true
	st.reduceMotion = c.Preferences().ReduceMotion
	st.lastHasFocus = st.HasFocus(c)
	st.lastInlineFocused = focused || st.lastHasFocus || st.EditingID != 0
	if !st.IsFullscreenOverlayActive() {
		st.handleBlockShortcuts(c, false, cb)
	}
	pal := theme.Ocean()
	borderCol := pal.Hairline
	if st.lastInlineFocused {
		borderCol = pal.Accent.Alpha(0.55)
	}

	// Clip the complete surface, including custom canvas painting and floating controls.
	card := ui.Column(c.Key("mm-card-"+id)).FillWidth().Clip().
		ClipInset(0, 0, 0, 0, theme.RadiusMenuG)
	bui.DisableContextMenu(card)
	if st.View == ViewMap && !st.IsFullscreenOverlayActive() {
		card.HandleInput(canvasSwipe)
	}
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(card).Background(pal.CodeBG)
	} else {
		card.Radius(theme.RadiusMenuG).Background(pal.CodeBG).Border(1, borderCol)
	}
	if cr := card.LayoutBounds(); cr.W > 0 && cr.H > 0 {
		st.inlineCardRect = cr
		st.inlineCardRectValid = true
	}
	card.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if r.W > 0 && r.H > 0 {
			st.inlineCardRect = r
			st.inlineCardRectValid = true
		}
		if theme.GlassShellEnabled() && st.lastInlineFocused && r.W > 1 && r.H > 1 {
			p.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}, pal.Accent.Alpha(0.55), theme.RadiusMenuG, 1)
		}
		if bui.IsProbeEnabled() {
			bui.RecordBounds("mm-card-"+id, r)
		}
	})
	card.Children(func() {
		if st.IsFullscreenOverlayActive() {
			// Keep only one active interactive canvas mounted while fullscreen (or its exit
			// animation) is active, preserving the exact inline height to prevent scroll jump.
			placeholderH := st.inlinePlaceholderInnerHeight(cfg)
			box := ui.Column(c.Key("mm-inline-fs-placeholder-" + id)).FillWidth().Height(placeholderH).
				Padding(theme.Space16).AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space10).
				Background(pal.CodeBG)
			box.Children(func() {
				ui.Text(c, theme.Tr("正在全屏查看思维导图", "Mind map is open in fullscreen")).
					FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
				exitBtn := ui.ButtonBase(c.Key("mm-inline-fs-exit-" + id)).
					Height(theme.HeightChrome).PaddingX(theme.Space12).Center().Cursor(ui.CursorPointer).
					Label(theme.Tr("退出全屏", "Exit Fullscreen"))
				if theme.GlassShellEnabled() {
					bui.GlassControlSurface(exitBtn, exitBtn.Hovered(), exitBtn.Pressed(), false)
				} else {
					exitBtn.Radius(theme.RadiusSM).Border(1, pal.BtnBorder).Background(pal.Paper)
					if exitBtn.Hovered() || exitBtn.Pressed() {
						exitBtn.Background(pal.Hover)
					}
				}
				exitBtn.Children(func() {
					ui.Text(c, theme.Tr("退出全屏", "Exit Fullscreen")).
						FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
				})
				if exitBtn.Clicked() {
					st.ExitFullscreen(cb)
					c.Invalidate()
				}
			})
			return
		}
		st.renderHeader(c, id, false, cb)
		if st.IsFullscreenOverlayActive() {
			// Fullscreen was just toggled on during header click; defer body/hint rendering
			// to RenderFullscreen in this frame so ui.Handle/ScrollState are never bound twice.
			// Keep the transition origin and document scroll height stable.
			ui.Box(c).Height(st.inlinePlaceholderInnerHeight(cfg) - mindMapHeaderHeight()).Shrink(0)
			c.Invalidate()
			return
		}
		st.inlineBodyMountedThisFrame = true
		st.renderBody(c, id, st.inlineCanvasHeight(cfg), false, cb)
		if cfg.ShowHints && st.View == ViewOutline {
			st.renderHintBar(c, id, cb)
		}
		if !cb.ReadOnly {
			grip := ui.Box(c.Key("mm-height-" + id)).Absolute().
				Left(theme.RadiusMenuG).Right(theme.RadiusMenuG).Bottom(0).
				Height(theme.ResizeHitWidth).Cursor(ui.CursorResizeNS).ZIndex(5)
			_, dy, held := grip.Dragged()
			if held && dy != 0 {
				st.inlineHeightOverride = max(180, min(1600, st.inlineCanvasHeight(cfg)+dy))
				c.Invalidate()
			}
			if grip.DoubleClicked() {
				st.inlineHeightOverride = 0
				c.Invalidate()
			}
			if card.Hovered() || held {
				color := pal.TextSecondary
				if grip.Hovered() || held {
					color = pal.Accent
				}
				grip.Draw(func(p *ui.Painter, r ui.Rect) {
					p.Fill(ui.Rect{X: r.X + (r.W-theme.Space24)/2, Y: r.Y + (r.H-theme.Space4)/2,
						W: theme.Space24, H: theme.Space4}, color, theme.RadiusPill)
				})
			}
		}
	})
	return !st.IsFullscreenOverlayActive() && card.Hovered()
}

func (st *BlockState) diffActionIDs(meta map[int]*DiffNodeMeta) [2]int {
	if st == nil || len(meta) == 0 || st.Panning || st.popup != "" {
		return [2]int{}
	}
	return [2]int{st.HoveredID, st.SelectedID}
}

func (st *BlockState) refreshDiffHoverAt(sx, sy float32, meta map[int]*DiffNodeMeta) {
	if st == nil || st.Root == nil || st.Camera.Scale <= 0 {
		return
	}
	wx, wy := st.Camera.ScreenToWorld(sx, sy)
	hit := HitTestWithDiffActions(st.Root, st.diffActionIDs(meta), meta, wx, wy, st.Camera.Scale)
	if hit.Node != nil {
		st.HoveredID = hit.Node.ID
		st.HoveredHit = hit.Kind
	} else {
		st.HoveredID = 0
		st.HoveredHit = HitNone
	}
}

// RenderDiffInline renders a lightweight, read-only inline diff mind map canvas without
// the normal editing header. It preserves per-sheet camera zoom/pan across view-mode toggles
// and per-node ✓ / ✕ decisions, and shows semantic 5px dots on multi-sheet bottom tabs.
func (st *BlockState) RenderDiffInline(c *ui.Context, id string, diff *MapDiff, cfg Config, cb DiffCallbacks) ui.Element {
	pal := theme.Ocean()
	h := cfg.InlineHeightDIP()
	if h <= 0 {
		h = DefaultConfig().InlineHeightDIP()
	}

	if st != nil {
		st.tabFocusClaimedThisFrame = false
		st.EditingID = 0
		st.resetDrag()
		st.TopicDragID = 0
		st.TopicDragActive = false
		st.BoxSelecting = false
		st.LinkNodeID = 0
		st.ComposeText = ""
		st.lastCfg = cfg
		st.lastCfgSet = true
		st.reduceMotion = c.Preferences().ReduceMotion
		st.syncDiffState(diff, cfg)
	}

	root := ui.Box(c.Key("mm-diff-" + id)).FillWidth().Height(h).Clip().Background(pal.CodeBG)
	bui.DisableContextMenu(root)
	root.HandleInput(canvasSwipe)
	if st == nil || diff == nil || len(diff.Sheets) == 0 {
		root.Children(func() {
			ui.Column(c.Key("mm-diff-empty-" + id)).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, theme.Tr("暂无导图变更", "No mind map changes")).
					FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			})
		})
		return root
	}

	activeIdx := diff.ActiveSheet()
	sd := &diff.Sheets[activeIdx]
	var activeDiffMeta map[int]*DiffNodeMeta
	if diff.ViewMode() == DiffShowChanges {
		activeDiffMeta = sd.Meta
	}

	root.Children(func() {
		if st.Root == nil {
			ui.Column(c.Key("mm-diff-empty-sheet-" + id)).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, theme.Tr("此画布当前无内容", "No topics in this sheet")).
					FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			})
			if len(diff.Sheets) > 1 {
				cw := root.LayoutBounds().W
				if cw <= 0 {
					cw = st.LastCanvasW
				}
				if cw <= 0 {
					cw = theme.EditorStandardWidth
				}
				st.renderDiffTabs(c, id, cw, 0, theme.Space10, diff, cb.OnSheet)
				st.renderDiffSheetsPopup(c, id, diff, cb.OnSheet)
			}
			return
		}

		canvas := ui.Box(c.Key("mm-diff-canvas-" + id)).Fill().Focusable().FocusRing(false).Bind(&st.CanvasHandle)
		bui.Probe(canvas, "mm-diff-canvas-"+id)

		bounds := canvas.LayoutBounds()
		cw, ch := bounds.W, bounds.H
		if cw > 0 && ch > 0 {
			st.LastCanvasW, st.LastCanvasH = cw, ch
			if br := canvas.Bounds(); br.W > 0 && br.H > 0 {
				st.canvasRect = br
			}
		} else {
			if st.LastCanvasW > 0 && st.LastCanvasH > 0 {
				cw, ch = st.LastCanvasW, st.LastCanvasH
			} else {
				cw, ch = theme.EditorStandardWidth, h
				st.LastCanvasW, st.LastCanvasH = cw, ch
			}
		}

		canvas.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerMove:
				st.pointerX, st.pointerY, st.pointerIn = ev.X, ev.Y, true
				if st.Panning && ev.Pointer == ui.PointerMouse && ev.Button < 0 {
					st.releaselessMoves++
					if st.releaselessMoves >= 2 {
						st.releaselessMoves = 0
						st.clearPanGesture(true)
					}
				} else {
					st.releaselessMoves = 0
				}
				if st.Panning && st.Camera.Scale > 0 {
					st.movePan(ev.X, ev.Y)
					st.saveDiffSheetCamera()
					return true
				}
				if st.gestureUntil.IsZero() {
					st.refreshDiffHoverAt(ev.X, ev.Y, activeDiffMeta)
				}
				return false

			case ui.InputPointerDown:
				st.gestureUntil = time.Time{}
				st.pointerX, st.pointerY, st.pointerIn = ev.X, ev.Y, true
				actionIDs := st.diffActionIDs(activeDiffMeta)
				st.popup = ""
				if st.Panning {
					return true
				}
				isRight := ev.Button == 1 || (ev.Button == 0 && theme.IsMacOS() && ev.Mods&ui.Ctrl != 0)
				if isRight || ev.Button == 2 {
					st.Panning = true
					st.panButton = ev.Button
					st.panRight = isRight
					st.panState = "pressed"
					st.panPrevCam = st.Camera
					st.panStartX, st.panStartY = ev.X, ev.Y
					st.PanLastX, st.PanLastY = ev.X, ev.Y
					st.panMoved = false
					return true
				}
				if ev.Button != 0 {
					return false
				}
				st.CanvasHandle.Focus(c)
				wx, wy := st.Camera.ScreenToWorld(ev.X, ev.Y)
				hit := HitTestWithDiffActions(st.Root, actionIDs, activeDiffMeta, wx, wy, st.Camera.Scale)
				switch hit.Kind {
				case HitDiffAccept:
					st.setSingleSelection(hit.Node.ID)
					if cb.OnDecision != nil {
						cb.OnDecision(activeIdx, hit.Node.ID, DecisionAccepted)
					} else {
						diff.SetDecision(activeIdx, hit.Node.ID, DecisionAccepted)
					}
					c.Invalidate()
					return true
				case HitDiffReject:
					st.setSingleSelection(hit.Node.ID)
					if cb.OnDecision != nil {
						cb.OnDecision(activeIdx, hit.Node.ID, DecisionRejected)
					} else {
						diff.SetDecision(activeIdx, hit.Node.ID, DecisionRejected)
					}
					c.Invalidate()
					return true
				case HitFoldBadge:
					st.scene = nil
					hit.Node.Folded = false
					st.saveDiffSheetCamera()
					st.setSingleSelection(hit.Node.ID)
					st.HoveredHit = HitNone
					c.Invalidate()
					return true
				case HitNode:
					st.setSingleSelection(hit.Node.ID)
					st.Panning = true
					st.panButton = 0
					st.panRight = false
					st.panState = ""
					st.panPrevCam = st.Camera
					st.panStartX, st.panStartY = ev.X, ev.Y
					st.PanLastX, st.PanLastY = ev.X, ev.Y
					st.panMoved = false
					c.Invalidate()
					return true
				default:
					if ev.Clicks >= 2 {
						st.FitCanvas()
						c.Invalidate()
						return true
					}
					st.setSingleSelection(0)
					st.Panning = true
					st.panButton = 0
					st.panRight = false
					st.panState = ""
					st.panPrevCam = st.Camera
					st.panStartX, st.panStartY = ev.X, ev.Y
					st.PanLastX, st.PanLastY = ev.X, ev.Y
					st.panMoved = false
					c.Invalidate()
					return true
				}

			case ui.InputPointerUp:
				if st.Panning {
					if ev.Button == st.panButton || ev.Canceled {
						if !ev.Canceled {
							st.movePan(ev.X, ev.Y)
						}
						st.clearPanGesture(ev.Canceled)
						st.saveDiffSheetCamera()
					}
					return true
				}
				return false

			case ui.InputZoom, ui.InputScroll:
				before := st.Camera
				if !st.cameraInput(ev, false) {
					if ev.Kind == ui.InputScroll && cb.OnDocumentScroll != nil {
						return cb.OnDocumentScroll(ev)
					}
					return false
				}
				if st.zoomGlide.active {
					c.Invalidate()
				}
				if before != st.Camera {
					st.saveDiffSheetCamera()
					if st.gestureUntil.IsZero() {
						st.refreshDiffHoverAt(ev.X, ev.Y, activeDiffMeta)
					}
				}
				return true

			case ui.InputKeyDown:
				if ev.Key == ui.KeySpace && ev.Mods == 0 {
					if n := st.selectedNode(); n != nil && len(n.Children) > 0 {
						st.scene = nil
						n.Folded = !n.Folded
						st.saveDiffSheetCamera()
						c.Invalidate()
						return true
					}
				}
				if ev.Key == ui.KeyEscape && ev.Mods == 0 {
					if st.popup != "" {
						st.resetTools()
						c.Invalidate()
						return true
					}
					if st.SelectedID != 0 {
						st.setSingleSelection(0)
						c.Invalidate()
						return true
					}
				}
				return false
			}
			return false
		})

		canvasHovered := canvas.Hovered()
		if st.finishGesture(c) && canvasHovered {
			st.refreshDiffHoverAt(st.pointerX, st.pointerY, activeDiffMeta)
		}
		if !canvasHovered {
			st.pointerIn = false
		}
		if !canvasHovered && !st.Panning && st.HoveredID != 0 {
			st.HoveredID = 0
			st.HoveredHit = HitNone
		}

		switch {
		case st.Panning && st.panMoved:
			canvas.Cursor(ui.CursorGrabbing)
		case canvasHovered && st.HoveredID != 0 && (st.HoveredHit == HitDiffAccept || st.HoveredHit == HitDiffReject || st.HoveredHit == HitFoldBadge || st.HoveredHit == HitNode):
			canvas.Cursor(ui.CursorPointer)
		case canvasHovered:
			canvas.Cursor(ui.CursorGrab)
		default:
			canvas.Cursor(ui.CursorDefault)
		}

		if st.advanceZoomGlide(c) {
			st.saveDiffSheetCamera()
		}
		canvas.Draw(func(p *ui.Painter, r ui.Rect) {
			if st.Root == nil || r.W <= 0 || r.H <= 0 {
				return
			}
			st.Measure.ClearTextOverride()
			st.Measure.SetDiffMeta(activeDiffMeta)
			defer st.Measure.ClearDiffMeta()

			worldBounds := st.ensureLayout(p)
			st.LastCanvasW, st.LastCanvasH = r.W, r.H
			st.canvasRect = r
			if !st.CameraInit || st.AutoFitPending {
				st.Camera = fitWorkspace(worldBounds, r.W, r.H)
				st.CameraInit = true
				st.AutoFitPending = false
				st.EnsureVisiblePending = false
				st.saveDiffSheetCamera()
			}
			hoveredID := st.HoveredID
			hoveredHit := st.HoveredHit
			if !canvasHovered || st.Panning || st.popup != "" {
				hoveredID = 0
				hoveredHit = HitNone
			}
			opt := PaintOptions{
				SelectedID: st.SelectedID,
				Now:        time.Now(),
				HoveredID:  hoveredID,
				HoveredHit: hoveredHit,
				Palette:    pal,
				Background: pal.CodeBG,
				ReadOnly:   true,
			}
			if activeDiffMeta != nil {
				opt.Diff = &PaintDiffOptions{
					Meta:             activeDiffMeta,
					AncestorOfChange: sd.ancestorOfChange,
					Colors:           pal.MindMapDiff(),
					ActionNodeIDs:    st.diffActionIDs(activeDiffMeta),
				}
			}
			opt.scene = st.scene
			PaintScene(p, st.Root, r, st.Camera, opt)
		})

		if len(diff.Sheets) > 1 {
			st.renderDiffTabs(c, id, cw, zoomHUDWidth(cw), theme.Space10, diff, cb.OnSheet)
		}
		prevCam := st.Camera
		st.renderZoomHUD(c, id+"-diff", Callbacks{ReadOnly: true})
		if st.Camera != prevCam {
			st.saveDiffSheetCamera()
		}
		st.renderDiffSheetsPopup(c, id, diff, cb.OnSheet)
	})
	return root
}

// RenderFullscreen renders the full-window interactive MindMap overlay when Fullscreen is active.
func (st *BlockState) RenderFullscreen(c *ui.Context, id string, source string, cfg Config, cb Callbacks) {
	if st == nil {
		return
	}
	if !st.IsFullscreenOverlayActive() {
		st.inlineBodyMountedThisFrame = false
		st.inlineRenderedLastFrame = false
		st.inlineRenderedThisFrame = false
		return
	}
	st.inlineRenderedLastFrame = st.inlineRenderedThisFrame
	st.inlineRenderedThisFrame = false
	if st.inlineBodyMountedThisFrame {
		// RenderInline already mounted live handles in this frame; defer overlay mount to next frame.
		st.inlineBodyMountedThisFrame = false
		c.Invalidate()
		return
	}
	st.tabFocusClaimedThisFrame = false
	st.SyncSource(source, cfg)
	cb.allPeerSelections = cb.PeerSelections
	st.allSheetPeers = st.peersBySheet(cb.allPeerSelections)
	cb.PeerSelections = st.sheetPeers(cb.allPeerSelections)
	st.refreshPeerLocks(cb.PeerSelections, cb.LocalClientID, c.Now(), cb)
	st.lastCfg = cfg
	st.lastCfgSet = true
	st.reduceMotion = c.Preferences().ReduceMotion
	pal := theme.Ocean()

	if st.fsAnimActive {
		if testing.Testing() || bui.IsProbeEnabled() || st.reduceMotion || !st.hasValidFullscreenTransitionCoords() {
			st.snapFullscreenTransition()
			if !st.Fullscreen {
				c.Invalidate()
				return
			}
		} else {
			now := c.Now()
			if now.IsZero() {
				now = time.Now()
			}
			if st.fsAnimStart.IsZero() {
				st.fsAnimStart = now
			}
			if st.fsAnimEntering {
				dur := time.Duration(float64(fsEnterDuration) * float64(max(1-st.fsAnimFromProgress, 0)))
				if dur <= 0 {
					st.fsAnimActive = false
					st.fsVisualProgress = 1
					st.fsCamProgress = 1
				} else {
					rawT := clampFloat32(float32(now.Sub(st.fsAnimStart))/float32(dur), 0, 1)
					eased := fsTransitionEase(rawT)
					st.fsCamProgress = eased
					st.fsVisualProgress = st.fsAnimFromProgress + (1-st.fsAnimFromProgress)*eased
					if rawT >= 1 {
						st.fsAnimActive = false
						st.fsVisualProgress = 1
					} else {
						c.AnimationFrame()
					}
				}
			} else {
				dur := time.Duration(float64(fsExitDuration) * float64(max(st.fsAnimFromProgress, 0)))
				if dur <= 0 {
					st.fsCamProgress = 1
					st.finishExitAnimation()
					c.Invalidate()
				} else {
					rawT := clampFloat32(float32(now.Sub(st.fsAnimStart))/float32(dur), 0, 1)
					eased := fsTransitionEase(rawT)
					st.fsCamProgress = eased
					st.fsVisualProgress = st.fsAnimFromProgress * (1 - eased)
					if rawT >= 1 {
						st.finishExitAnimation()
						c.Invalidate()
					} else {
						c.AnimationFrame()
					}
				}
			}
		}
	}

	st.lastHasFocus = st.HasFocus(c)
	if st.Fullscreen && !st.fsAnimActive {
		st.handleBlockShortcuts(c, true, cb)
	}
	if st.Fullscreen && st.View == ViewOutline && st.EditingID == 0 && st.LinkNodeID == 0 && !st.OutlineHandle.FocusWithin(c) {
		if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyPeriod) || c.Shortcut(ui.Cmd|ui.Alt, ui.KeySlash) {
			st.outlineToggleFoldAll()
			c.Invalidate()
		} else if !cb.ReadOnly {
			if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Cmd, ui.KeyY) {
				st.opRedo(cb)
			} else if c.Shortcut(ui.Cmd, ui.KeyZ) {
				st.opUndo(cb)
			}
		}
	}

	winW, winH := c.Size()
	if winW > 0 && winH > 0 {
		st.fsWinW, st.fsWinH = winW, winH
	}
	st.fsHeaderH = mindMapFullscreenHeaderMetrics(c, winW, theme.GlassShellPad).hdrH

	overlayBG := pal.CodeBG
	animatingOverlay := (st.fsAnimActive || !st.Fullscreen) && st.hasValidFullscreenTransitionCoords()
	ui.Overlay(c, func() {
		var overlay ui.Element
		if animatingOverlay {
			p := clampFloat32(st.fsVisualProgress, 0, 1)
			inlineWin := st.inlineCardRect
			if !st.Fullscreen {
				targetH := st.inlinePlaceholderInnerHeight(cfg) + 2
				if targetH > 0 {
					inlineWin.H = targetH
				}
			}
			inlineWin = clipRect(inlineWin, st.editorBounds)
			fullWin := ui.Rect{X: 0, Y: 0, W: winW, H: winH}
			if fullWin.W <= 0 || fullWin.H <= 0 {
				fullWin = st.editorBounds
			}
			cur := lerpRect(inlineWin, fullWin, p)
			radius := theme.RadiusLG * (1 - p)
			borderCol := pal.Hairline
			if theme.GlassShellEnabled() {
				radius = theme.RadiusMenuG * (1 - p)
				borderCol = pal.Glass(false).PaperBorder
			}
			if st.fsBorderFocused {
				borderCol = pal.Accent
			}
			borderAlpha := 1 - p
			overlay = ui.Column(c.Key("mm-fullscreen-"+id)).Absolute().
				Left(cur.X).Top(cur.Y).Width(cur.W).Height(cur.H).
				Background(overlayBG).Border(1, borderCol.Alpha(borderAlpha)).Clip()
			if radius > 0.05 {
				overlay.Radius(radius)
			}
			if !st.Fullscreen {
				overlay.IgnoreInput(true)
			}
		} else {
			overlay = ui.Column(c.Key("mm-fullscreen-" + id)).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(overlayBG).Clip()
			if !st.Fullscreen {
				overlay.IgnoreInput(true)
			}
		}
		bui.Probe(overlay, "mm-fullscreen-"+id)
		hadModalPopup := st.popup != "" || st.TutorialOpen || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil
		overlay.Children(func() {
			st.renderHeader(c, id+"-fs", true, cb)
			if !st.IsFullscreenOverlayActive() && !animatingOverlay {
				c.Invalidate()
				return
			}
			st.renderBody(c, id+"-fs", 0, true, cb)
			if cfg.ShowHints && st.View == ViewOutline {
				st.renderHintBar(c, id+"-fs", cb)
			}
			if st.Fullscreen && !st.fsAnimActive && !st.fsEscHintShown {
				st.renderFullscreenEscHint(c, id, cfg)
			}
		})
		if st.Fullscreen && !cb.BlockEscape && !hadModalPopup && st.EditingID == 0 && !st.EditFocusPending && st.EditCompose == "" &&
			st.LinkNodeID == 0 && !st.LinkFocusPending && !st.LinkComposing &&
			st.ComposeText == "" && !st.OutlineComposing && !st.SourceComposing &&
			!st.FindHandle.Focused(c) && !st.FindFocusPending && !st.FindComposing &&
			!(st.FindOpen && st.FindBarHandle.FocusWithin(c)) &&
			!st.OutlineHandle.FocusWithin(c) && overlay.OverlayShortcut(0, ui.KeyEscape) {
			switch {
			case st.cancelCanvasGesture(), st.dismissTools():
				c.Invalidate()
			case st.FindOpen:
				st.CloseFind()
			case st.View == ViewMap && st.hasMultiSelect():
				st.clearMultiSelect()
			case st.View == ViewOutline && st.OutlineZoomID != 0:
				if cur := st.outlineActiveRoot(); cur != nil && cur != st.Root && !cur.IsTopic() && cur.Parent != st.Root {
					st.OutlineZoomID = cur.Parent.ID
				} else {
					st.OutlineZoomID = 0
				}
				c.Invalidate()
			default:
				st.ExitFullscreen(cb)
				c.Invalidate()
			}
		}
	})
}

func (st *BlockState) renderFullscreenEscHint(c *ui.Context, id string, cfg Config) {
	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}
	if st.fsEscHintStart.IsZero() {
		st.fsEscHintStart = now
	}
	elapsed := now.Sub(st.fsEscHintStart)
	if elapsed >= fsEscHintTotal {
		st.fsEscHintShown = true
		return
	}
	alpha := float32(1)
	if elapsed > fsEscHintHold {
		alpha = clampFloat32(1-float32(elapsed-fsEscHintHold)/float32(fsEscHintFade), 0, 1)
		c.AnimationFrame()
	} else if !testing.Testing() && !bui.IsProbeEnabled() {
		c.After(fsEscHintHold - elapsed + 10*time.Millisecond)
	}
	pal := theme.Ocean()
	bottomOffset := theme.Space20
	if st.View == ViewMap {
		bottomOffset = 56
	} else if cfg.ShowHints && st.View != ViewSource {
		bottomOffset = mindMapHintBandHeight() + theme.Space12
	}
	hintBG, hintBorder := bui.SolidCapsuleColors(pal)
	ui.Row(c.Key("mm-fs-esc-hint-" + id)).Absolute().Left(0).Right(0).Bottom(bottomOffset).
		Justify(ui.Center).IgnoreInput(true).Children(func() {
		ui.Row(c).Padding(theme.Space4, theme.Space12).Radius(theme.RadiusPill).
			Background(hintBG.Alpha(0.92*alpha)).Border(1, hintBorder.Alpha(alpha)).
			AlignItems(ui.Center).Children(func() {
			ui.Text(c, theme.Tr("Esc 退出全屏", "Esc to exit")).
				FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
				TextColor(pal.TextSecondary.Alpha(alpha)).SingleLine()
		})
	})
}

type mindMapHeaderMetrics struct {
	hdrH     float32
	leftPad  float32
	rightPad float32
	availW   float32
}

// mindMapFullscreenHeaderMetrics aligns the fullscreen header capsules with
// system or custom window controls across macOS (traffic lights), Windows
// (custom top-right capsule), and Linux (GTK CSD on either side, or none).
func mindMapFullscreenHeaderMetrics(c *ui.Context, width, basePad float32) mindMapHeaderMetrics {
	m := bui.FullWindowCapsuleHeaderMetrics(c, width, basePad)
	return mindMapHeaderMetrics{
		hdrH:     m.Height,
		leftPad:  m.LeftPad,
		rightPad: m.RightPad,
		availW:   m.AvailW,
	}
}

// --- Header Bar ---

func (st *BlockState) renderHeader(c *ui.Context, id string, fullscreen bool, cb Callbacks) {
	pal := theme.Ocean()
	glass := theme.GlassShellEnabled()
	mapView := st.View == ViewMap
	width, _ := st.expectedCanvasSize(fullscreen)
	if fullscreen {
		width, _ = c.Size()
	}
	hdrPadX, hdrGap := theme.GlassShellPad, theme.Space6
	btnSize, btnRadius := theme.GlassCapsuleBtnSize, theme.RadiusPill
	hdrH := mindMapHeaderHeight()
	leftPad, rightPad, availW := hdrPadX, hdrPadX, width
	if fullscreen {
		m := mindMapFullscreenHeaderMetrics(c, width, hdrPadX)
		hdrH, leftPad, rightPad, availW = m.hdrH, m.leftPad, m.rightPad, m.availW
	}
	compact := availW < 520
	if compact {
		hdrPadX, hdrGap = theme.Space4, theme.Space4
		btnSize = theme.HeightMicro
		if !fullscreen {
			leftPad, rightPad = hdrPadX, hdrPadX
		}
	}
	st.selectionBarInHeader = availW >= selectionBarHeaderMinW
	hdr := ui.Row(c.Key("mm-hdr-" + id)).FillWidth().Height(hdrH).Shrink(0).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(hdrGap)
	if fullscreen {
		hdr.Padding(0, rightPad, 0, leftPad)
		if mapView {
			// Only the floating controls intercept input over the full-window canvas.
			hdr.Absolute().Left(0).Top(0).ZIndex(1).PassThrough()
		} else {
			hdr.HandleInput(swallowScroll)
		}
	} else {
		hdr.PaddingX(hdrPadX)
	}
	if st.View == ViewMap {
		st.keepCanvasButtonFocus(c, hdr)
	}
	if !fullscreen || !mapView {
		hdr.Background(pal.CodeBG)
	}
	renderFullscreenBtn := func() {
		fsIcon := icons.Maximize
		fsTip := theme.Tr("全屏", "Fullscreen")
		fsShortcut := ""
		if fullscreen {
			fsIcon = icons.Close
			fsTip = theme.Tr("退出全屏", "Exit fullscreen")
			fsShortcut = "Esc"
		}
		fsBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, fsIcon, bui.IconButtonOptions{
			ID:       "mm-fs-" + id,
			Label:    fsTip,
			Tooltip:  fsTip,
			Shortcut: fsShortcut,
			Size:     btnSize,
			IconSize: theme.IconAction,
			Radius:   btnRadius,
		}))
		if fsBtn.Clicked() {
			if fullscreen {
				st.ExitFullscreen(cb)
			} else {
				st.EnterFullscreen(cb)
			}
			c.Invalidate()
		}
	}

	hdr.Children(func() {
		renderSegmented := func() {
			// Neutral-ring segmented view switcher (导图 / 大纲 / 源码).
			leftGroup := ui.Row(c.Key("mm-hdr-left-" + id)).AlignItems(ui.Center).Gap(theme.Space6).Shrink(0)
			leftGroup.Children(func() {
				seg := ui.Row(c.Key("mm-seg-" + id)).AlignItems(ui.Center).Gap(theme.Space2).Shrink(0)
				mapBar(seg)
				seg.Children(func() {
					tabs := []struct {
						mode  ViewMode
						icon  icons.Icon
						label string
					}{
						{ViewMap, icons.Diagram, theme.Tr("导图", "Map")},
						{ViewOutline, icons.ListBullet, theme.Tr("大纲", "Outline")},
						{ViewSource, icons.Source, theme.Tr("源码", "Source")},
					}
					for _, tab := range tabs {
						active := st.View == tab.mode
						showLabel := active && !compact
						btn := ui.ButtonBase(c.Key("mm-tab-" + id + "-" + string(tab.mode))).
							Height(btnSize).Radius(btnRadius).
							AlignItems(ui.Center).Gap(theme.Space4).Cursor(ui.CursorPointer).Shrink(0).Label(tab.label)
						if showLabel {
							btn.PaddingX(theme.Space8)
						} else {
							btn.Size(btnSize, btnSize).Center()
						}
						hov := btn.Hovered()
						prs := btn.Pressed()
						fg := pal.TextSecondary
						if active || hov || prs {
							fg = pal.Text
						}
						if glass {
							bui.GlassBareControlSurface(btn, hov, prs, active, !active)
						} else {
							bg := ui.Transparent
							if active {
								bg = pal.Selected
							} else if hov || prs {
								bg = pal.Hover
							}
							bui.AnimateSurfaceColors(btn, bg, ui.Transparent, active)
						}
						sc := viewShortcutLabel(tab.mode)
						bui.TooltipShortcut(c, btn, tab.label, sc)
						st.keepCanvasButtonFocus(c, btn)
						btn.Children(func() {
							icons.DrawAnimated(c, tab.icon, theme.IconInline, pal.DuoIconColors(fg), active || hov || prs)
							if showLabel {
								ui.Text(c, tab.label).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
							}
						})
						if btn.Clicked() && !active {
							// Apply before the next header so every tab and the body see one view.
							st.pendingView = tab.mode
							c.Invalidate()
						}
					}
				})
			})
		}

		if mapView {
			renderSegmented()
			if fullscreen {
				ui.Box(c).Grow(1).Shrink(1).MinWidth(0).PassThrough()
			}
			if st.selectionBarInHeader && st.selectionBarVisible(cb) {
				if availW >= 860 && len(cb.allPeerSelections) == 0 {
					// Enough room on both sides: center on the window, not between the uneven side groups.
					ui.Row(c.Key("mm-hdr-sel-" + id)).Absolute().Left(0).Right(0).Top(0).Bottom(0).
						AlignItems(ui.Center).Justify(ui.Center).PassThrough().Children(func() { st.renderSelectionBar(c, id, cb) })
				} else {
					st.renderSelectionBar(c, id, cb)
					if fullscreen {
						ui.Box(c).Grow(1).Shrink(1).MinWidth(0).PassThrough()
					}
				}
			}
		} else {
			renderSegmented()
		}

		// Right: Context-aware actions tailored to the active view.
		renderRightActions := func() {
			actions := ui.Row(c.Key("mm-act-" + id)).AlignItems(ui.Center).Gap(theme.Space2).Shrink(0)
			mapBar(actions)
			renderActions := func() {
				// Undo / Redo chrome buttons in Map and Outline views (tucked into More menu on narrow Map widths).
				showHistory := st.View != ViewSource && !cb.ReadOnly && (!mapView || availW >= 710)
				if showHistory {
					st.renderHeaderHistoryBtn(c, "mm-undo-"+id, false, st.canUndo(cb), btnSize, btnRadius, theme.Tr("撤销", "Undo"), mmShortcutLabel("⌘Z", "Ctrl+Z"), func() {
						st.opUndo(cb)
						st.focusCanvas(c, cb)
						c.Invalidate()
					})
					st.renderHeaderHistoryBtn(c, "mm-redo-"+id, true, st.canRedo(cb), btnSize, btnRadius, theme.Tr("重做", "Redo"), mmShortcutLabel("⌘⇧Z", "Ctrl+Y"), func() {
						st.opRedo(cb)
						st.focusCanvas(c, cb)
						c.Invalidate()
					})
					ui.Box(c).Size(1, theme.Space12).Margin(0, theme.Space2).Background(pal.Hairline).Shrink(0)
				}

				switch st.View {
				case ViewOutline:
					hasExpanded := st.outlineHasAnyExpanded()
					foldIcon := icons.UnfoldAll
					foldTip := theme.Tr("全部展开", "Expand all")
					if hasExpanded {
						foldIcon = icons.FoldAll
						foldTip = theme.Tr("全部折叠", "Collapse all")
					}
					foldBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, foldIcon, bui.IconButtonOptions{
						ID:       "mm-fold-all-" + id,
						Label:    foldTip,
						Tooltip:  foldTip,
						Shortcut: mmShortcutLabel("⌘⇧.", "Ctrl+Shift+."),
						Size:     btnSize,
						IconSize: theme.IconAction,
						Radius:   btnRadius,
					}))
					if foldBtn.Clicked() {
						st.outlineToggleFoldAll()
						c.Invalidate()
					}

				case ViewSource:
					now := c.Now()
					copied := !st.SourceCopiedUntil.IsZero() && now.Before(st.SourceCopiedUntil)
					if copied {
						if rem := st.SourceCopiedUntil.Sub(now); rem > 0 {
							c.After(rem + 5*time.Millisecond)
						}
					}
					copyIcon := icons.Copy
					copyTip := theme.Tr("复制源码", "Copy source")
					if copied {
						copyIcon = icons.Check
						copyTip = theme.Tr("已复制", "Copied")
					}
					copyBtn := bui.IconButton(c, copyIcon, bui.IconButtonOptions{
						ID:          "mm-src-copy-" + id,
						Label:       copyTip,
						Tooltip:     copyTip,
						Size:        btnSize,
						IconSize:    theme.IconAction,
						Radius:      btnRadius,
						Active:      copied,
						ActiveStyle: bui.ActiveAccentFlat,
					}).KeepFocus()
					if copyBtn.Clicked() {
						src := st.sheetSource()
						if src == "" && st.Root != nil {
							src = SerializeMarkdown(st.Root)
						}
						c.Services().WriteClipboard(src)
						st.SourceCopiedUntil = c.Now().Add(1500 * time.Millisecond)
						c.After(1505 * time.Millisecond)
					}
				}

				if mapView && !cb.ReadOnly && availW >= 920 {
					label := theme.Tr("导图风格", "Map style")
					btn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.TbPalette, bui.IconButtonOptions{ID: "mm-looks-" + id, Label: label, Tooltip: label, Size: btnSize, IconSize: theme.IconAction, Radius: btnRadius, Active: st.popup == "looks"}))
					if btn.Clicked() {
						if st.popup == "looks" {
							st.resetTools()
						} else {
							st.openLooks(btn.Bounds(), cb)
						}
						c.Invalidate()
					}
				}
				if st.shortcutsPendingSeen && !st.ShortcutsOpen {
					st.shortcutsPendingSeen = false
					st.markShortcutsSeen(cb)
				}
				if st.View != ViewSource && (mapView || !st.effectiveCfg().ShowHints) && !st.isShortcutsSeen() {
					scOpts := bui.IconButtonOptions{
						ID:       "mm-sc-hdr-" + id,
						Label:    theme.Tr("快捷键速查", "Keyboard shortcuts"),
						Shortcut: mmShortcutLabel("⌘⇧/", "Ctrl+Shift+/"),
						Size:     btnSize,
						IconSize: theme.IconAction,
						Radius:   btnRadius,
						Active:   st.ShortcutsOpen,
					}
					if !st.ShortcutsOpen {
						scOpts.Tooltip = theme.Tr("快捷键速查", "Keyboard shortcuts")
					}
					scBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.HelpCircle, scOpts))
					scBtn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
						st.shortcutsAnchor = r
					})
					if scBtn.Clicked() {
						if st.ShortcutsOpen {
							st.ShortcutsOpen = false
							st.shortcutsPendingSeen = false
							st.markShortcutsSeen(cb)
						} else {
							if b := scBtn.Bounds(); b.W > 0 && b.H > 0 {
								st.shortcutsAnchor = b
							}
							st.shortcutsFromBottom = false
							st.openShortcutsPopover()
							st.shortcutsPendingSeen = true
						}
						if st.View == ViewMap {
							st.focusCanvas(c, cb)
						}
						c.Invalidate()
					}
				}

				if fullscreen && cb.OnToggleAI != nil {
					aiTip := theme.Tr("AI 助手", "AI Assistant")
					aiOpts := bui.IconButtonOptions{
						ID:          "mm-ai-" + id,
						Label:       aiTip,
						Tooltip:     aiTip,
						Shortcut:    bui.FormatShortcutDisplay(cb.AIShortcut),
						Size:        btnSize,
						IconSize:    theme.IconAction,
						Radius:      btnRadius,
						Active:      cb.AIOpen,
						ActiveStyle: bui.ActiveAccent,
					}
					aiBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.AIAssistant, aiOpts))
					if aiBtn.Clicked() {
						cb.OnToggleAI()
						c.Invalidate()
					}
				}

				if st.View != ViewSource {
					label := theme.Tr("更多操作", "More actions")
					opts := bui.IconButtonOptions{ID: "mm-more-" + id, Label: label, Size: btnSize,
						IconSize: theme.IconAction, Radius: btnRadius, Active: st.ExportMenuOpen}
					if !st.ExportMenuOpen {
						opts.Tooltip = label
					}
					moreBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.More, opts))
					moreBtn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
						st.exportAnchor = r
					})
					if moreBtn.Clicked() {
						if st.ExportMenuOpen {
							st.ExportMenuOpen = false
							st.restoreFocusAfterPopover(c, cb)
						} else {
							if b := moreBtn.Bounds(); b.W > 0 && b.H > 0 {
								st.exportAnchor = b
							}
							st.OpenExportMenu()
							st.moreMenu = st.View == ViewMap
						}
						c.Invalidate()
					}
				}

				renderFullscreenBtn()
			}
			actions.Children(renderActions)
		}

		// Collaborator presence chips inside MindMap header (click to switch sheet & jump/center on peer's node).
		renderPeerChips := func() {
			if len(cb.allPeerSelections) == 0 || compact {
				return
			}
			now := time.Now()
			pulse := mindMapPulseFactor(now)
			maxChips := 2
			if fullscreen && !mapView {
				maxChips = 4
			} else if mapView && width < 1100 {
				maxChips = 1
			}
			chips := ui.Row(c.Key("mm-peers-" + id)).AlignItems(ui.Center).Gap(theme.Space4).Shrink(1).MinWidth(0).Clip()
			chips.Children(func() {
				show := cb.allPeerSelections
				extra := 0
				if len(show) > maxChips {
					extra = len(show) - maxChips
					show = show[:maxChips]
				}
				for _, peer := range show {
					sheetIdx, parsed, _ := parseMindMapTargetWithSheet(peer.Target)
					pres := PeerNodePresence{PeerSelection: peer, Mode: parsed.mode}
					editing := isMindMapPeerActivelyEditing(pres)
					locking := isMindMapPeerLocking(pres)
					sum, hasSum := st.DescribeTarget(peer.Target)
					label := mindMapPeerDisplayName(peer.Name)
					if hasSum {
						if len(st.sheets) > 1 || sheetIdx != st.active {
							label += " · " + truncateRunes(sum.SheetName, 8)
						}
						if sum.HasNode && sum.NodeText != "" {
							label += " · " + truncateRunes(sum.NodeText, 8)
						} else if hint := mindMapPeerModeHint(pres); hint != "" {
							label += " · " + hint
						}
					} else if hint := mindMapPeerModeHint(pres); hint != "" {
						label += " · " + hint
					}
					tip := theme.Tr("点击定位到协作者位置", "Click to jump to collaborator")
					if hasSum {
						if sum.HasNode && sum.NodeText != "" {
							tip = fmt.Sprintf(theme.Tr("点击定位到「%s」中的「%s」", "Click to jump to \"%s\" in \"%s\""), sum.SheetName, sum.NodeText)
						} else {
							tip = fmt.Sprintf(theme.Tr("点击切换到「%s」", "Click to switch to \"%s\""), sum.SheetName)
						}
					}
					chipBtn := ui.ButtonBase(c.Key("mm-peer-chip-"+id+"-"+peer.ClientID)).
						Height(theme.HeightMicro).
						Padding(0, theme.Space6).
						Radius(theme.RadiusPill).
						Background(theme.CollabSurfaceTint(peer.ColorHex, pal, editing || locking)).
						Border(1, peer.Color.Alpha(0.55)).
						AlignItems(ui.Center).
						Gap(theme.Space4).
						Cursor(ui.CursorPointer).
						KeepFocus().
						Shrink(0).
						Label(label)
					if chipBtn.Hovered() {
						chipBtn.Background(peer.Color.Alpha(0.22)).Border(1, peer.Color)
					}
					bui.Tooltip(c, chipBtn, tip)
					chipBtn.Children(func() {
						dot := ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(peer.Color).Shrink(0)
						if editing || locking {
							dot.Border(theme.Space2, peer.Color.Alpha(0.28+0.35*pulse))
						}
						ui.Text(c, label).
							FontSize(theme.FontMicro).
							FontWeight(theme.WeightControl).
							TextColor(pal.Text).
							SingleLine()
					})
					if chipBtn.Clicked() {
						if st.FocusPeerTarget(peer.Target) {
							c.Invalidate()
						}
					}
				}
				if extra > 0 {
					ui.Box(c).Height(theme.HeightMicro).Padding(0, theme.Space6).Radius(theme.RadiusPill).
						Background(pal.Hover).Center().Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("+%d", extra)).FontSize(theme.FontMicro).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
					})
				}
			})
		}

		if fullscreen && !mapView {
			fsRight := ui.Row(c.Key("mm-hdr-fs-right-" + id)).Grow(1).Shrink(1).MinWidth(0).FillHeight().
				AlignItems(ui.Center).Justify(ui.End).Gap(theme.Space8).DragWindow()
			fsRight.Children(func() {
				renderPeerChips()
				renderRightActions()
			})
		} else {
			if len(cb.allPeerSelections) > 0 && !compact {
				rightWrap := ui.Row(c.Key("mm-hdr-right-wrap-" + id)).AlignItems(ui.Center).Gap(theme.Space6).Shrink(1).MinWidth(0)
				rightWrap.Children(func() {
					renderPeerChips()
					renderRightActions()
				})
			} else {
				renderRightActions()
			}
		}
	})
}

func maskHorizontalScrollEdge(strip ui.Element, scroll *ui.ScrollState, ink ui.Color) {
	if scroll.MaxX <= 1 {
		return
	}
	edge := min(theme.Space16/max(strip.LayoutBounds().W, 1), 0.25)
	left, right := ink, ink
	if scroll.X > 1 {
		left = ui.Transparent
	}
	if scroll.X < scroll.MaxX-1 {
		right = ui.Transparent
	}
	strip.MaskLinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
		{Color: left, At: 0}, {Color: ink, At: edge},
		{Color: ink, At: 1 - edge}, {Color: right, At: 1},
	}})
}

func (st *BlockState) renderHeaderHistoryBtn(c *ui.Context, key string, isRedo, enabled bool, size, radius float32, label, shortcut string, onClick func()) {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(key)).Size(size, size).Center().
		Radius(radius).Shrink(0).Disabled(!enabled).Label(label)
	st.keepCanvasButtonFocus(c, btn)
	if enabled {
		btn.Cursor(ui.CursorPointer)
	}
	hov := enabled && btn.Hovered()
	prs := enabled && btn.Pressed()
	bg := ui.Transparent
	if prs {
		bg = pal.Selected
	} else if hov {
		bg = pal.Hover
	}
	if theme.GlassShellEnabled() && (hov || prs) {
		bui.GlassControlSurface(btn, hov, prs, false)
	} else {
		btn.Background(bg)
	}
	if enabled {
		bui.TooltipShortcut(c, btn, label, shortcut)
	}
	fg := pal.TextSecondary.Alpha(0.32)
	if enabled {
		fg = pal.TextSecondary
		if hov || prs {
			fg = pal.Text
		}
	}
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		cx := r.X + r.W*0.5
		cy := r.Y + r.H*0.5
		dir := float32(-1)
		if isRedo {
			dir = 1
		}
		var path ui.Path
		path.Cap(ui.RoundCap).Join(ui.RoundJoin)
		// Curved undo/redo shaft
		path.MoveTo(cx+dir*4.2, cy-2.0)
		path.LineTo(cx-dir*1.4, cy-2.0)
		path.CubeTo(cx-dir*5.0, cy-2.0, cx-dir*5.0, cy+3.5, cx-dir*1.0, cy+3.5)
		path.LineTo(cx+dir*2.4, cy+3.5)
		// Arrowhead at top tip
		path.MoveTo(cx+dir*2.0, cy-4.4)
		path.LineTo(cx+dir*4.6, cy-2.0)
		path.LineTo(cx+dir*2.0, cy+0.4)
		p.StrokePath(&path, 1.4, fg)
	})
	if btn.Clicked() && enabled && onClick != nil {
		onClick()
	}
}

// --- Body Area (Map / Outline / Source + Floating Overlays) ---

func (st *BlockState) floatingHeaderHeight(fullscreen bool) float32 {
	if fullscreen && st.View == ViewMap {
		return st.fsHeaderH
	}
	return 0
}

func (st *BlockState) renderBody(c *ui.Context, id string, fixedHeight float32, fullscreen bool, cb Callbacks) {
	pal := theme.Ocean()
	body := ui.Box(c.Key("mm-body-" + id)).FillWidth().Clip()
	if !theme.GlassShellEnabled() {
		body.Background(pal.CodeBG)
	}
	if fullscreen {
		body.Grow(1).MinHeight(0)
	} else {
		body.Height(fixedHeight).Shrink(0)
	}
	body.Children(func() {
		switch st.View {
		case ViewOutline:
			st.renderOutlineView(c, id, fullscreen, cb)
		case ViewSource:
			st.renderSourceView(c, id, fullscreen, cb)
		default:
			st.renderCanvasView(c, id, fullscreen, cb)
		}
		if st.View != ViewMap && st.Root != nil && !st.ShortcutsOpen {
			bw := body.LayoutBounds().W
			if bw <= 0 {
				bw, _ = st.expectedCanvasSize(fullscreen)
			}
			bottomOff := theme.Space10
			if st.View == ViewSource {
				bottomOff = theme.GlassCapsuleHeight + theme.Space16
			}
			st.renderTabs(c, id, bw, 0, bottomOff, cb)
			st.showTools(c, id, cb)
		}

		if st.FindOpen && st.View == ViewMap {
			st.renderFindBar(c, id, st.floatingHeaderHeight(fullscreen), cb)
		}
		if st.ExportMenuOpen {
			st.renderExportMenu(c, id, fixedHeight, cb)
		}
		if st.LinkNodeID != 0 {
			st.renderLinkPopover(c, id, cb)
		}
		if st.ShortcutsOpen {
			st.renderShortcutsPopover(c, id, cb)
		}
		if st.ImportResult != nil {
			st.renderImportResultCard(c, id, st.floatingHeaderHeight(fullscreen), cb)
		}
	})
}

// --- Native GPU MindMap Canvas ---

func (st *BlockState) renderCanvasView(c *ui.Context, id string, fullscreen bool, cb Callbacks) {
	pal := theme.Ocean()
	canvas := ui.Box(c.Key("mm-canvas-" + id)).Fill().Focusable().FocusRing(false).Bind(&st.CanvasHandle)
	bui.Probe(canvas, "mm-canvas-"+id)
	fsRestore := !fullscreen && st.consumeFullscreenFocusRestore()
	reqFocus, reqPreventScroll := st.consumeViewFocus()
	if (fsRestore || reqFocus) && st.EditingID == 0 && st.LinkNodeID == 0 && !(st.FindOpen && st.FindFocusPending) {
		if fsRestore || reqPreventScroll {
			canvas.Focus(ui.FocusOptions{PreventScroll: true})
		} else {
			canvas.Focus()
		}
		if fsRestore && cb.OnRequestFocus != nil {
			cb.OnRequestFocus()
		}
	}

	// Measure viewport size and ensure camera fits initially or after layout/resize.
	bounds := canvas.LayoutBounds()
	cw, ch := bounds.W, bounds.H
	hasMeasuredBounds := cw > 0 && ch > 0
	if !hasMeasuredBounds {
		cw, ch = st.expectedCanvasSize(fullscreen)
	}
	if !st.fsAnimActive && hasMeasuredBounds {
		if st.fsInlineJustLanded {
			if st.LastCanvasW <= 0 || st.LastCanvasH <= 0 ||
				math.Abs(float64(cw-st.LastCanvasW)) > 4 || math.Abs(float64(ch-st.LastCanvasH)) > 4 {
				st.AutoFitPending = true
			}
			st.fsInlineJustLanded = false
		} else if st.LastCanvasW > 0 &&
			(math.Abs(float64(cw-st.LastCanvasW)) > 24 || math.Abs(float64(ch-st.LastCanvasH)) > 24) {
			st.AutoFitPending = true
		}
	}
	if hasMeasuredBounds {
		st.LastCanvasW, st.LastCanvasH = cw, ch
		if br := canvas.Bounds(); br.W > 0 && br.H > 0 {
			st.canvasRect = br
		}
	} else if st.LastCanvasW <= 0 || st.LastCanvasH <= 0 {
		st.LastCanvasW, st.LastCanvasH = cw, ch
	}
	findFocused := st.FindOpen && (st.FindFocusPending || st.FindHandle.Focused(c) || st.FindBarHandle.FocusWithin(c))
	canvasFocused := (canvas.Focused() || st.CanvasHandle.Focused(c)) &&
		st.EditingID == 0 && st.LinkNodeID == 0 && !findFocused
	st.LastCanvasFocused = canvasFocused
	if st.EditingID != 0 || st.EditFocusPending || st.LinkNodeID != 0 || findFocused ||
		(st.EditingID == 0 && st.LinkNodeID == 0 && !findFocused && canvas.Focused()) {
		st.tabFocusClaimedThisFrame = true
	}

	spaceAllowed := st.EditingID == 0 && st.LinkNodeID == 0 && !findFocused &&
		!st.TutorialOpen && !st.ShortcutsOpen && !st.ExportMenuOpen && st.ImportResult == nil && st.ComposeText == "" &&
		(canvasFocused || (fullscreen && !c.FocusTakesText()))
	if st.SpaceHeld && (!spaceAllowed || !c.KeyDown(ui.KeySpace)) {
		st.SpaceHeld = false
		st.SpaceUsedForPan = false
	}
	if (c.Modifiers() & (ui.Cmd | ui.Ctrl | ui.Alt)) == 0 {
		st.lastKeyMod = 0
	}
	handReady := st.hand

	// Live-layout during inline editing or direct CJK IME composition using the exact
	// native text measurer so node geometry, Bezier curves, and the transparent inline
	// editor stay in 1:1 sync with zero frame lag.
	activeEditID := 0
	activeEditText := ""
	if !cb.ReadOnly && st.Root != nil {
		if st.EditingID != 0 {
			activeEditID = st.EditingID
			activeEditText = st.EditDraft + st.EditCompose
		} else if st.ComposeText != "" {
			if sel := st.selectedNode(); sel != nil {
				activeEditID = sel.ID
				activeEditText = st.ComposeText
			}
		}
	}
	if st.Root != nil && activeEditID != 0 {
		st.Measure.SetTextOverride(activeEditID, activeEditText)
		wb := st.ensureLayout(c)
		if !st.CameraInit || st.AutoFitPending {
			st.Camera = fitWorkspace(wb, cw, ch)
			st.CameraInit = true
			st.AutoFitPending = false
			st.EnsureVisiblePending = false
		} else if en := st.Root.FindByID(activeEditID); en != nil {
			scale := st.Camera.Scale
			if scale <= 0 {
				scale = 1
			}
			textChanged := activeEditText != st.editLastLayoutText
			st.editLastLayoutText = activeEditText
			if st.EnsureVisiblePending {
				st.EnsureVisiblePending = false
				st.ensureNodeVisible(en, cw, ch)
			} else if textChanged && en.W <= (cw-72)/scale {
				st.ensureNodeVisible(en, cw, ch)
			}
		}
	} else {
		st.Measure.ClearTextOverride()
	}

	// Enable direct typing & IME composition on the selected node when canvas owns focus.
	if !cb.ReadOnly && st.EditingID == 0 && st.LinkNodeID == 0 && st.Root != nil {
		caretR := ui.Rect{X: 8, Y: 8, W: 2, H: 16}
		if sel := st.selectedNode(); sel != nil && sel.W > 0 && sel.H > 0 {
			sx, sy := st.Camera.WorldToScreen(sel.X, sel.Y-sel.H/2)
			scale := st.Camera.Scale
			if scale <= 0 {
				scale = 1
			}
			caretR = ui.Rect{
				X: clampFloat32(sx, 0, max(cw-2, 0)),
				Y: clampFloat32(sy, 0, max(ch-16, 0)),
				W: 2,
				H: max(sel.H*scale, 16),
			}
		}
		canvas.TextCaret(caretR)
	}

	// Pointer, Scroll, Zoom, and Keyboard input handler.
	canvas.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerMove:
			st.pointerX, st.pointerY, st.pointerIn = ev.X, ev.Y, true
			// A lost release (capture taken by another control) leaves no button
			// down: drop the stale gesture instead of panning / boxing / dragging on hover.
			if (st.relationDrag != nil || st.Panning || st.BoxSelecting || st.DragNodeID != 0 || st.TopicDragID != 0) && ev.Pointer == ui.PointerMouse && ev.Button < 0 {
				st.releaselessMoves++
				if st.releaselessMoves >= 2 {
					st.releaselessMoves = 0
					st.endTopicDrag(false, cb)
					st.clearPanGesture(true)
					st.resetBoxSelect()
					st.resetDrag()
				}
			} else {
				st.releaselessMoves = 0
			}
			if st.Panning && st.Camera.Scale > 0 {
				st.movePan(ev.X, ev.Y)
				return true
			}
			if st.relationDrag != nil {
				st.moveRelationDrag(ev.X, ev.Y, false, cb)
				return true
			}
			if st.BoxSelecting {
				st.BoxCurrX, st.BoxCurrY = ev.X, ev.Y
				return true
			}
			if st.TopicDragID != 0 {
				st.moveTopicDrag(ev.X, ev.Y)
				return true
			}
			if st.DragNodeID != 0 {
				st.DragCurrX, st.DragCurrY = ev.X, ev.Y
				if !st.DragActive {
					dx := float64(ev.X - st.DragStartX)
					dy := float64(ev.Y - st.DragStartY)
					if math.Hypot(dx, dy) >= 6 {
						if dragged := st.Root.FindByID(st.DragNodeID); dragged != nil {
							for _, branch := range st.dragBranches(dragged) {
								if lock, ok := st.lockedInSubtree(branch); ok {
									st.resetDrag()
									st.notifyNodeLocked(c.Now(), lock)
									return true
								}
							}
						}
						st.dragCamera = st.Camera
						st.DragActive = true
					}
				}
				if st.DragActive {
					c.Invalidate()
				}
				return true
			}
			if handReady {
				st.HoveredID = 0
				st.HoveredHit = HitNone
				return false
			}
			if st.gestureUntil.IsZero() {
				st.refreshHoverAt(ev.X, ev.Y, cb.ReadOnly)
			}
			return false

		case ui.InputPointerDown:
			st.gestureUntil = time.Time{}
			st.pointerX, st.pointerY, st.pointerIn = ev.X, ev.Y, true
			// Decide fold-button hits with the visibility state the user saw before this click clears it.
			foldIDs := st.foldButtonIDs()
			st.ExportMenuOpen = false
			st.ShortcutsOpen = false
			st.ImportResult = nil
			st.ImportUndoBefore = ""
			st.ImportUndoAfter = ""
			st.LinkNodeID = 0
			st.ComposeText = ""
			st.lastKeyMod = 0
			st.endTopicDrag(false, Callbacks{})
			st.resetDrag()
			st.resetBoxSelect()
			if st.EditingID != 0 {
				st.finishEdit(true, cb)
			}
			wx, wy := st.Camera.ScreenToWorld(ev.X, ev.Y)

			if st.Panning {
				return true
			}
			st.popup = ""
			st.markID = ""
			st.ctxDirect = false
			isRight := ev.Button == 1 || (ev.Button == 0 && theme.IsMacOS() && ev.Mods&ui.Ctrl != 0)
			if isRight || ev.Button == 2 || (ev.Button == 0 && st.hand) {
				// Consume the press so MyGo captures motion and release, even outside the map.
				st.RequestFocus(true)
				st.CanvasHandle.Focus(c)
				if cb.OnRequestFocus != nil {
					cb.OnRequestFocus()
				}
				if st.fsAnimActive {
					return true
				}
				downAt := ev.Time
				if downAt.IsZero() {
					downAt = c.Now()
				}
				if downAt.IsZero() {
					downAt = time.Now()
				}
				st.Panning = true
				st.panButton = ev.Button
				st.panRight = isRight
				st.panState = "pressed"
				st.panDownAt = downAt
				st.panPrevCam = st.Camera
				st.panStartX, st.panStartY = ev.X, ev.Y
				st.PanLastX, st.PanLastY = ev.X, ev.Y
				st.panDownWorldX, st.panDownWorldY = wx, wy
				st.panMoved = false
				st.panFoldIDs = foldIDs
				st.camGlide = camGlide{}
				if isRight {
					c.After(rightHoldThreshold + 5*time.Millisecond)
				}
				return true
			}
			if ev.Button != 0 {
				return false
			}

			if st.SpaceHeld {
				st.SpaceUsedForPan = true
			}
			st.RequestFocus(true)
			st.CanvasHandle.Focus(c)
			if cb.OnRequestFocus != nil {
				cb.OnRequestFocus()
			}

			if !cb.ReadOnly && st.tool == "" && st.beginRelationDrag(wx, wy) {
				return true
			}
			hit, marker := st.canvasHit(foldIDs, cb.ReadOnly, wx, wy)
			if !cb.ReadOnly && st.tool != "" && hit.Node != nil {
				kind := st.tool
				st.tool = ""
				if kind == "relation" && st.SelectedID != 0 {
					if st.SelectedID == hit.Node.ID {
						st.tool = kind
						st.showNotice(c.Now(), theme.Tr("请选择另一个主题", "Choose another topic"))
						return true
					}
					st.toggleMultiSelectNode(hit.Node.ID)
				} else {
					st.setSingleSelection(hit.Node.ID)
				}
				st.anchor = ui.Rect{X: st.canvasRect.X + ev.X, Y: st.canvasRect.Y + ev.Y}
				st.addMarker(c.Now(), kind, cb)
				return true
			}
			st.tool = ""
			if !cb.ReadOnly && hit.Node == nil {
				if m := marker; m.ID != "" {
					st.anchor = ui.Rect{X: st.canvasRect.X + ev.X, Y: st.canvasRect.Y + ev.Y}
					if ev.Clicks >= 2 {
						st.openMark(m)
						st.focusField = true
					} else {
						st.selectMark(m.ID)
						if m.Kind == "relation" && ev.Mods == 0 {
							st.beginRelationBend(wx, wy)
						}
						if m.Kind == "frame" && ev.Clicks == 1 && ev.Mods == 0 {
							if a := findMarkerShape(st.Root, m.ID); a != nil {
								if a.nodes[0].IsTopic() {
									st.pressTopic(a.nodes[0], ev, false)
									return true
								}
								st.dragFrame = a.nodes
								st.DragNodeID = a.nodes[0].ID
								st.DragStartX, st.DragStartY = ev.X, ev.Y
								st.DragCurrX, st.DragCurrY = ev.X, ev.Y
							}
						}
					}
					return true
				}
			}
			st.selectedMarkID = ""

			switch hit.Kind {
			case HitLinkBadge:
				st.setSingleSelection(hit.Node.ID)
				st.openNodeLink(c.Now(), hit.Node, cb)
				return true
			case HitHoverFold:
				if !cb.ReadOnly {
					st.setSingleSelection(hit.Node.ID)
					st.foldInPlace(hit.Node, true)
					st.HoveredHit = HitNone
				}
				return true
			case HitCheckbox:
				st.opFlipTaskDone(hit.Node, cb)
				return true
			case HitFoldBadge:
				st.foldInPlace(hit.Node, false)
				st.setSingleSelection(hit.Node.ID)
				st.HoveredHit = HitNone
				return true
			case HitNode:
				if (ev.Mods & (ui.Shift | ui.Cmd | ui.Ctrl)) != 0 {
					st.toggleMultiSelectNode(hit.Node.ID)
					return true
				}
				if cb.ReadOnly || ev.Clicks >= 2 || !st.SelectedIDs[hit.Node.ID] || hit.Node.IsTopic() && !st.Root.Virtual {
					st.setSingleSelection(hit.Node.ID)
				}
				if ev.Clicks >= 2 && !cb.ReadOnly {
					st.beginEdit(hit.Node, false)
					if st.EditingID == hit.Node.ID {
						st.EditSelectAll = false
						st.editAt = &ui.Point{X: ev.X, Y: ev.Y}
					}
					return true
				}
				if hit.Node.IsTopic() && ev.Clicks <= 1 {
					st.pressTopic(hit.Node, ev, cb.ReadOnly)
					return true
				}
				if !cb.ReadOnly && !hit.Node.IsTopic() && ev.Clicks <= 1 {
					st.DragNodeID = hit.Node.ID
					st.DragActive = false
					st.DragStartX, st.DragStartY = ev.X, ev.Y
					st.DragCurrX, st.DragCurrY = ev.X, ev.Y
					st.DragTargetID = 0
					st.DragPos = DropNone
				}
				return true
			default:
				additive := (ev.Mods & (ui.Shift | ui.Cmd | ui.Ctrl)) != 0
				if ev.Clicks >= 2 && !additive {
					st.clearMultiSelect()
					st.FitCanvas()
					return true
				}
				if !additive {
					st.setSingleSelection(0)
				}
				if st.fsAnimActive {
					// Canvas is still moving during the fullscreen transition.
					return true
				}
				st.BoxSelecting = true
				st.BoxAdditive = additive
				st.BoxStartX, st.BoxStartY = ev.X, ev.Y
				st.BoxCurrX, st.BoxCurrY = ev.X, ev.Y
				return true
			}

		case ui.InputPointerUp:
			if st.relationDrag != nil {
				if ev.Canceled {
					st.relationDrag = nil
				} else if ev.Button == 0 {
					st.moveRelationDrag(ev.X, ev.Y, true, cb)
				}
				return true
			}
			if st.Panning {
				if ev.Button == st.panButton || ev.Canceled {
					if ev.Canceled {
						st.clearPanGesture(true)
						return true
					}
					st.movePan(ev.X, ev.Y)
					menu := st.panRight && !st.panMoved
					downWX, downWY := st.panDownWorldX, st.panDownWorldY
					foldIDs := st.panFoldIDs
					st.clearPanGesture(false)
					if menu {
						// Dragging needs no hit test. Resolve a click at its original press point.
						hit, hitMark := st.canvasHit(foldIDs, cb.ReadOnly, downWX, downWY)
						var hitNode int
						if hit.Node != nil && hit.Kind != HitNone {
							hitNode = hit.Node.ID
						}
						cbRect := st.canvasRect
						st.resetTools()
						st.anchor = ui.Rect{X: cbRect.X + ev.X, Y: cbRect.Y + ev.Y}
						st.ctxDirect = true
						switch {
						case hitNode != 0 && !cb.ReadOnly:
							if !(st.SelectedID == hitNode || st.SelectedIDs[hitNode]) {
								st.setSingleSelection(hitNode)
							}
							st.selectedMarkID = ""
							st.popup = "ctx-node"
						case hitMark.ID != "" && !cb.ReadOnly:
							st.selectMark(hitMark.ID)
							st.ctxDirect = true
							st.anchor = ui.Rect{X: cbRect.X + ev.X, Y: cbRect.Y + ev.Y}
							st.popup = "ctx-mark"
						default:
							st.setSingleSelection(0)
							st.selectedMarkID = ""
							st.ctxWorldX, st.ctxWorldY = downWX, downWY
							st.popup = "ctx-blank"
						}
					}
				}
				return true
			}
			if st.BoxSelecting && (ev.Button == 0 || ev.Canceled) {
				if !ev.Canceled && st.boxSelectActive() && st.Root != nil && st.Camera.Scale > 0 {
					st.applyBoxSelection(st.BoxAdditive)
				}
				st.resetBoxSelect()
				return true
			}
			st.releaselessMoves = 0
			if st.TopicDragID != 0 {
				if ev.Button == 0 || ev.Canceled {
					if !ev.Canceled && !st.TopicDragActive && st.selectedMarkID == "" {
						st.setSingleSelection(st.TopicDragID)
					}
					st.endTopicDrag(!ev.Canceled, cb)
				}
				return true
			}
			if st.DragNodeID != 0 {
				if !ev.Canceled && !st.DragActive && len(st.dragFrame) == 0 {
					st.setSingleSelection(st.DragNodeID)
				}
				// Re-resolve the drop at the actual release point, not the last move.
				if !ev.Canceled && st.DragActive && st.Root != nil {
					st.DragTargetID, st.DragPos = 0, DropNone
					inCanvas := st.LastCanvasW <= 0 || st.LastCanvasH <= 0 ||
						(ev.X >= 0 && ev.X <= st.LastCanvasW && ev.Y >= 0 && ev.Y <= st.LastCanvasH)
					if dragged := st.Root.FindByID(st.DragNodeID); dragged != nil && inCanvas {
						wx, wy := st.Camera.ScreenToWorld(ev.X, ev.Y)
						if target, pos := hitTestDropTarget(st.Root, st.dragBranches(dragged), wx, wy); target != nil {
							st.DragTargetID, st.DragPos = target.ID, pos
						}
					}
				}
				if !ev.Canceled && st.DragActive && st.DragTargetID != 0 && st.DragPos != DropNone && st.Root != nil {
					dragged := st.Root.FindByID(st.DragNodeID)
					target := st.Root.FindByID(st.DragTargetID)
					st.opReparent(dragged, target, st.DragPos, cb)
				}
				st.resetDrag()
				return true
			}
			return false

		case ui.InputZoom, ui.InputScroll:
			before := st.Camera
			if !st.cameraInput(ev, fullscreen || st.hand) {
				return false
			}
			if st.zoomGlide.active {
				c.Invalidate()
			}
			if before != st.Camera && st.gestureUntil.IsZero() {
				st.refreshHoverAt(ev.X, ev.Y, cb.ReadOnly)
			}
			return true

		case ui.InputCommand:
			if st.EditingID != 0 || st.LinkNodeID != 0 {
				return false
			}
			switch ev.Text {
			case "selectAll":
				st.opSelectAll()
				return true
			case "copy":
				return st.opCopy(c)
			case "cut":
				return st.opCut(c, cb)
			case "paste", "pasteAndMatchStyle":
				return st.opPaste(c, cb)
			case "undo":
				st.opUndo(cb)
				return true
			case "redo":
				st.opRedo(cb)
				return true
			case "delete":
				st.opDelete(cb)
				return true
			}
			return false

		case ui.InputCompose:
			if st.EditingID != 0 || st.LinkNodeID != 0 || st.TutorialOpen || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil || cb.ReadOnly || st.DragActive {
				st.ComposeText = ""
				return false
			}
			if ev.Text != "" && (st.lastKeyMod&(ui.Cmd|ui.Ctrl|ui.Alt)) != 0 {
				return false
			}
			if ev.Text != "" {
				if sel := st.selectedNode(); sel != nil {
					if lock, ok := st.lockedByPeer(sel.ID); ok {
						st.ComposeText = ""
						st.notifyNodeLocked(c.Now(), lock)
						return true
					}
				}
			}
			st.ComposeText = ev.Text
			return true

		case ui.InputText:
			st.ComposeText = ""
			if st.LinkNodeID != 0 || st.TutorialOpen || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil || cb.ReadOnly || st.DragActive {
				return false
			}
			if st.EditingID != 0 {
				if st.EditFocusPending && (st.lastKeyMod&(ui.Cmd|ui.Ctrl|ui.Alt)) == 0 && isDirectEditText(ev.Text) {
					if st.editAt != nil {
						n:=st.Root.FindByID(st.EditingID)
						if n == nil {
							return false
						}
						m := st.inlineEditMetrics(n, pal, st.EditDraft)
						pos := m.caretAt(st.EditDraft, *st.editAt)
						draft := []rune(st.EditDraft)
						st.EditDraft = string(draft[:pos]) + ev.Text + string(draft[pos:])
						st.editAt = nil
					} else if st.EditSelectAll {
						st.EditDraft = ev.Text
						st.EditSelectAll = false
					} else {
						st.EditDraft += ev.Text
					}
					return true
				}
				return false
			}
			if st.SpaceHeld && ev.Text == " " {
				return true
			}
			if (st.lastKeyMod & (ui.Cmd | ui.Ctrl | ui.Alt)) != 0 {
				return false
			}
			if isDirectEditText(ev.Text) {
				if n := st.selectedNode(); n != nil {
					st.beginEditWithText(n, ev.Text)
					return true
				}
			}
			return false

		case ui.InputKeyDown:
			st.lastKeyMod = ev.Mods
			if st.TutorialOpen {
				return false
			}
			if ev.Key == ui.KeyEscape && ev.Mods == 0 && (st.EditingID != 0 || st.LinkNodeID != 0) {
				st.SpaceHeld = false
				st.SpaceUsedForPan = false
				if st.ImportResult != nil {
					st.ImportResult = nil
					st.ImportUndoBefore = ""
					st.ImportUndoAfter = ""
					return true
				}
				if st.ShortcutsOpen {
					st.ShortcutsOpen = false
					return true
				}
				if st.ExportMenuOpen {
					st.ExportMenuOpen = false
					return true
				}
				if st.LinkNodeID != 0 {
					if st.LinkComposing {
						return false
					}
					st.LinkNodeID = 0
					st.LinkBrokenNotice = false
					st.LinkFocusPending = false
					st.LinkComposing = false
					st.LinkHandle.CancelFocus()
					return true
				}
				if st.EditingID != 0 {
					if st.EditCompose != "" {
						return false
					}
					st.finishEdit(false, cb)
					return true
				}
			}
			if st.EditingID != 0 || st.LinkNodeID != 0 {
				st.SpaceHeld = false
				st.SpaceUsedForPan = false
				return false
			}
			if ev.Key == ui.KeyEscape && ev.Mods == 0 {
				if st.ComposeText != "" {
					st.ComposeText = ""
					return true
				}
				if st.cancelCanvasGesture() || st.dismissTools() {
					return true
				}
				if st.FindOpen {
					st.CloseFind()
					return true
				}
				if st.ShortcutsOpen {
					st.ShortcutsOpen = false
					return true
				}
				if st.ExportMenuOpen {
					st.ExportMenuOpen = false
					return true
				}
				if st.ImportResult != nil {
					st.ImportResult = nil
					st.ImportUndoBefore = ""
					st.ImportUndoAfter = ""
					return true
				}
				if st.hasMultiSelect() {
					st.clearMultiSelect()
					return true
				}
				if st.Fullscreen {
					st.ExitFullscreen(cb)
					c.Invalidate()
					return true
				}
			}
			if st.ComposeText != "" || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil {
				return false
			}
			if !st.FindOpen && !st.BoxSelecting && !st.Panning && !st.DragActive && st.DragNodeID == 0 && cb.OnHostNavKey != nil && cb.OnHostNavKey(ev.Key, ev.Mods) {
				return true
			}
			if ev.Key == ui.KeySpace && ev.Mods == 0 {
				if !st.DragActive && !st.BoxSelecting && !st.Panning {
					if !ev.Repeat && !st.SpaceHeld {
						st.SpaceHeld = true
						st.SpaceUsedForPan = false
					}
				}
				return true
			}
			if !cb.ReadOnly && st.selectedMarkID != "" && ev.Mods == 0 {
				if ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete {
					st.deleteSelectedMark(cb)
					return true
				}
				if ev.Key == ui.KeyEnter || ev.Key == ui.KeyF2 {
					if m, ok := st.findMark(st.selectedMarkID); ok {
						if shape := findMarkerShape(st.Root, m.ID); shape != nil {
							wr := shape.anchorWorldRect()
							sx, sy := st.Camera.WorldToScreen(wr.X+wr.W*0.5, wr.Y)
							cbRect := st.canvasRect
							st.anchor = ui.Rect{X: cbRect.X + sx, Y: cbRect.Y + sy}
						}
						st.openMark(m)
						st.focusField = true
						return true
					}
				}
			}
			return st.handleCanvasKey(c, ev.Key, ev.Mods, cb)

		case ui.InputKeyUp:
			st.lastKeyMod = 0
			if ev.Key == ui.KeySpace && st.SpaceHeld {
				shouldFold := !st.SpaceUsedForPan && st.EditingID == 0 && st.LinkNodeID == 0 &&
					st.ComposeText == "" && !st.ShortcutsOpen && !st.ExportMenuOpen &&
					!st.DragActive && !st.BoxSelecting
				st.SpaceHeld = false
				st.SpaceUsedForPan = false
				if shouldFold {
					st.opToggleFold()
				}
				return true
			}
			return false
		}
		return false
	})

	canvasHovered := canvas.Hovered()
	if !cb.ReadOnly {
		st.advanceBranchDrag(c, cw, ch)
	}
	if st.finishGesture(c) && canvasHovered && !handReady {
		st.refreshHoverAt(st.pointerX, st.pointerY, cb.ReadOnly)
	}
	if !canvasHovered || handReady || st.DragActive {
		st.hoveredMarkID = ""
	}
	if !canvasHovered {
		st.pointerIn = false
	}
	if !canvasHovered && !st.Panning && !st.BoxSelecting && st.DragNodeID == 0 && st.HoveredID != 0 {
		st.HoveredID = 0
		st.HoveredHit = HitNone
	}

	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}
	if st.Panning && st.panRight && st.panState == "pressed" && !st.panMoved && !st.panDownAt.IsZero() {
		elapsed := now.Sub(st.panDownAt)
		if elapsed >= rightHoldThreshold {
			st.panState = "held"
		} else {
			c.After(rightHoldThreshold - elapsed + 5*time.Millisecond)
		}
	}

	// Cursor state reflects right-press (open hand), 180ms hold/drag (closed hand),
	// hand tool (open hand), and marker pick mode (crosshair).
	switch {
	case st.panState == "pan" || st.panState == "held" || st.DragActive || st.TopicDragActive:
		canvas.Cursor(ui.CursorGrabbing)
	case st.panState == "pressed" || (canvasHovered && handReady):
		canvas.Cursor(ui.CursorGrab)
	case canvasHovered && st.hoveredMarkID != "" && !cb.ReadOnly:
		canvas.Cursor(ui.CursorPointer)
	case st.tool != "" || st.BoxSelecting:
		canvas.Cursor(ui.CursorCrosshair)
	case canvasHovered && st.HoveredID != 0:
		switch st.HoveredHit {
		case HitLinkBadge, HitFoldBadge:
			canvas.Cursor(ui.CursorPointer)
		case HitCheckbox, HitHoverFold:
			if !cb.ReadOnly {
				canvas.Cursor(ui.CursorPointer)
			} else {
				canvas.Cursor(ui.CursorDefault)
			}
		case HitNode:
			if !cb.ReadOnly && st.Root != nil {
				if hn := st.Root.FindByID(st.HoveredID); hn != nil {
					if _, locked := st.lockedByPeer(hn.ID); locked {
						canvas.Cursor(ui.CursorDefault)
					} else {
						canvas.Cursor(ui.CursorGrab)
					}
				} else {
					canvas.Cursor(ui.CursorDefault)
				}
			} else {
				canvas.Cursor(ui.CursorDefault)
			}
		default:
			canvas.Cursor(ui.CursorDefault)
		}
	default:
		canvas.Cursor(ui.CursorDefault)
	}

	var quickNode *Node
	if !cb.ReadOnly && st.SelectedID != 0 && st.EditingID == 0 && st.LinkNodeID == 0 && !st.DragActive && !st.cameraMoving() && !st.boxSelectActive() && !st.ExportMenuOpen && !st.ShortcutsOpen && st.ImportResult == nil && st.Root != nil {
		if cand := st.Root.FindByID(st.SelectedID); cand != nil {
			if _, locked := st.lockedByPeer(cand.ID); !locked {
				quickNode = cand
			}
		}
	}
	st.foldButtonID = 0
	if (fullscreen || st.lastInlineFocused) && quickNode != nil && !st.hasMultiSelect() && !st.hand && st.ComposeText == "" &&
		st.tool == "" && (st.popup == "" || st.popup == "style") {
		st.foldButtonID = quickNode.ID
	}

	// Paint native vector mindmap.
	st.advanceMotions(c)
	st.advanceCamGlide(c)
	st.advanceZoomGlide(c)
	focus := st.trackFocus(c, cb.ReadOnly)
	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		if st.Root == nil || r.W <= 0 || r.H <= 0 {
			return
		}
		paintEditID := 0
		if !cb.ReadOnly {
			if st.EditingID != 0 {
				paintEditID = st.EditingID
				st.Measure.SetTextOverride(paintEditID, st.EditDraft+st.EditCompose)
			} else if st.ComposeText != "" {
				if sel := st.selectedNode(); sel != nil {
					paintEditID = sel.ID
					st.Measure.SetTextOverride(paintEditID, st.ComposeText)
				}
			}
		}
		if paintEditID == 0 {
			st.Measure.ClearTextOverride()
		}
		worldBounds := st.ensureLayout(p)
		if !fullscreen && !st.fsAnimActive && st.fsInlineJustLanded {
			if st.LastCanvasW <= 0 || st.LastCanvasH <= 0 ||
				math.Abs(float64(r.W-st.LastCanvasW)) > 4 || math.Abs(float64(r.H-st.LastCanvasH)) > 4 {
				st.AutoFitPending = true
			}
			st.fsInlineJustLanded = false
		}
		st.LastCanvasW, st.LastCanvasH = r.W, r.H
		st.canvasRect = r
		if !fullscreen && !st.fsAnimActive {
			st.inlineCanvasW, st.inlineCanvasH = r.W, r.H
		}
		if st.fsCamAnimActive {
			if st.fsAnimEntering {
				fullW, fullH := st.expectedCanvasSize(true)
				if !st.fsCamToValid && fullW > 0 && fullH > 0 {
					st.fsCamTo = fitWorkspace(worldBounds, fullW, fullH)
					st.fsCamToW, st.fsCamToH = fullW, fullH
					st.fsCamToValid = true
				}
				if !st.fsCamFromValid {
					inlineW, inlineH := st.expectedCanvasSize(false)
					if inlineW > 0 && inlineH > 0 {
						st.fsCamFrom = fitWorkspace(worldBounds, inlineW, inlineH)
						st.fsCamFromW, st.fsCamFromH = inlineW, inlineH
						st.fsCamFromValid = true
					} else if st.fsCamToValid {
						st.fsCamFrom = st.fsCamTo
						st.fsCamFromW, st.fsCamFromH = st.fsCamToW, st.fsCamToH
						st.fsCamFromValid = true
					}
				}
			} else {
				inlineW, inlineH := st.expectedCanvasSize(false)
				if !st.fsCamToValid && inlineW > 0 && inlineH > 0 {
					st.fsCamTo = fitWorkspace(worldBounds, inlineW, inlineH)
					st.fsCamToW, st.fsCamToH = inlineW, inlineH
					st.fsCamToValid = true
				}
			}
			if st.fsCamFromValid && st.fsCamToValid {
				st.Camera = lerpCameraViewport(st.fsCamFrom, st.fsCamTo, st.fsCamFromW, st.fsCamFromH, st.fsCamToW, st.fsCamToH, r.W, r.H, st.fsCamProgress)
				st.CameraInit = true
				st.AutoFitPending = false
				st.EnsureVisiblePending = false
			}
			if !st.fsAnimActive {
				st.fsCamAnimActive = false
				if st.fsCamToValid {
					if math.Abs(float64(r.W-st.fsCamToW)) > 2 || math.Abs(float64(r.H-st.fsCamToH)) > 2 {
						// Target was fitted for an estimated viewport; refit to the real one so it stays centered.
						st.Camera = fitWorkspace(worldBounds, r.W, r.H)
					} else if !st.fsAnimEntering {
						st.Camera = st.fsCamTo
					}
					st.CameraInit = true
					st.AutoFitPending = false
				}
			}
		} else if !st.CameraInit || st.AutoFitPending {
			st.Camera = fitWorkspace(worldBounds, r.W, r.H)
			st.CameraInit = true
			st.AutoFitPending = false
			st.EnsureVisiblePending = false
		} else if st.EnsureVisiblePending {
			st.EnsureVisiblePending = false
			if sel := st.Root.FindByID(st.SelectedID); sel != nil {
				before := st.Camera
				if !st.camGlide.start.IsZero() {
					st.Camera = st.camGlide.to // measure from where the pan is already heading
				}
				st.ensureNodeVisible(sel, r.W, r.H)
				// Keys moving the selection pan smoothly; the edit field must land at once.
				if st.EditingID == 0 && st.mapMotionEnabled() && st.Camera != before {
					st.camGlide = camGlide{from: before, to: st.Camera, last: before, start: time.Now()}
					st.Camera = before
					c.Invalidate()
				} else {
					st.camGlide = camGlide{}
				}
			}
		}
		hoveredID := st.HoveredID
		hoveredHit := st.HoveredHit
		if !canvasHovered || st.LinkNodeID != 0 || st.ExportMenuOpen || st.ShortcutsOpen || st.ImportResult != nil || handReady || st.Panning || st.BoxSelecting {
			hoveredID = 0
			hoveredHit = HitNone
		}
		findCurID := 0
		if st.FindOpen && len(st.FindMatchIDs) > 0 && st.FindCurrentIdx >= 0 && st.FindCurrentIdx < len(st.FindMatchIDs) {
			findCurID = st.FindMatchIDs[st.FindCurrentIdx]
		}
		selID := st.SelectedID
		selIDs := st.SelectedIDs
		boxActive := st.boxSelectActive()
		if boxActive && st.Root != nil && st.Camera.Scale > 0 {
			selID, selIDs = st.boxSelectResult(st.BoxAdditive)
		}
		opt := PaintOptions{
			SelectedID:    selID,
			SelectedIDs:   selIDs,
			PeerPresences: resolvePeerPresences(st.Root, cb.PeerSelections),
			Now:           time.Now(),
			HoveredID:     hoveredID,
			HoveredHit:    hoveredHit,
			EditingID:     paintEditID,
			Palette:       pal,
			Background:    pal.CodeBG,
			ReadOnly:      cb.ReadOnly,
			LinkStatusFn: func(target string) LinkStatus {
				return st.resolveLinkStatusCached(now, target, cb)
			},
			FindActive:      st.FindOpen && strings.TrimSpace(st.FindQuery) != "",
			FindMatchIDs:    st.FindMatchSet,
			FindCurrentID:   findCurID,
			BoxSelectActive: boxActive,
			BoxSelectRect:   st.boxSelectRect(),
			SelectedMarkID: st.selectedMarkID,
			HoveredMarkID: st.hoveredMarkID,
			relationDrag: st.relationDrag,
			FoldButtonID: st.foldButtonID,
		}
		if st.popup == "looks" && !cb.ReadOnly {
			opt.previewLook = st.previewLook
		}
		if st.mapMotionEnabled() {
			opt.motions = st.motions
			opt.focus = focus
		}
		if st.tool == "relation" && st.SelectedID != 0 && st.pointerIn && canvasHovered && !st.Panning {
			opt.RelationPreviewFromID = st.SelectedID
			opt.RelationPreviewX = st.pointerX
			opt.RelationPreviewY = st.pointerY
		}
		if st.DragActive && st.DragNodeID != 0 {
			opt.DragNodeID = st.DragNodeID
			if len(st.dragFrame) > 0 {
				opt.SelectedIDs = make(map[int]bool, len(st.dragFrame))
				for _, member := range st.dragFrame {
					opt.SelectedIDs[member.ID] = true
				}
			}
			opt.DragTargetID = st.DragTargetID
			opt.DragPos = st.DragPos
			opt.DragGhostX = st.DragCurrX
			opt.DragGhostY = st.DragCurrY
		}
		if len(opt.motions) == 0 {
			opt.scene = st.scene
		}
		PaintScene(p, st.Root, r, st.Camera, opt)
	})

	// Floating link hover tooltip when pointer hovers a node's link badge.
	if canvasHovered && st.HoveredID != 0 && st.HoveredHit == HitLinkBadge && st.EditingID == 0 && st.LinkNodeID == 0 && !st.DragActive && !st.Panning && !st.BoxSelecting && !handReady && st.Root != nil {
		if hn := st.Root.FindByID(st.HoveredID); hn != nil && strings.TrimSpace(hn.Link) != "" {
			st.renderLinkHoverTooltip(c, id, hn, cw, ch, cb)
		}
	}

	if !st.selectionBarInHeader && !st.DragActive && st.selectionBarVisible(cb) {
		barTop := st.floatingHeaderHeight(fullscreen) + theme.Space4
		if st.Camera.Scale > 0 {
			var top, bottom float32
			if a := findMarkerShape(st.Root, st.selectedMarkID); a != nil {
				wr := a.anchorWorldRect()
				if a.Kind == "frame" && a.label.W > 0 {
					wr = a.label
				}
				_, top = st.Camera.WorldToScreen(wr.X, wr.Y)
				bottom = top + wr.H*st.Camera.Scale
			} else if n := st.selectedNode(); n != nil {
				_, top = st.Camera.WorldToScreen(n.X, n.Y-n.H/2)
				bottom = top + n.H*st.Camera.Scale
			}
			if top < barTop+44 && bottom > barTop-6 && ch > barTop+128 {
				barTop = ch - 92
			}
		}
		ui.Row(c.Key("mm-narrow-sel-" + id)).Absolute().Top(barTop).Left(0).Right(0).Justify(ui.Center).PassThrough().
			Children(func() { st.renderSelectionBar(c, id, cb) })
	}
	if st.Root != nil && !st.ShortcutsOpen {
		showTabs := fullscreen || st.lastInlineFocused || len(st.sheets) > 1 || len(cb.allPeerSelections) > 0 ||
			st.popup == "sheet" || st.popup == "rename" || st.popup == "delete" || st.popup == "sheets"
		if showTabs {
			rightInset := float32(0)
			if fullscreen && cb.RightOverlayInset > 0 {
				rightInset = cb.RightOverlayInset
			}
			st.renderTabs(c, id, cw, zoomHUDWidth(max(cw-rightInset, 0))+rightInset, theme.Space10, cb)
		}
		st.renderZoomHUD(c, id, cb)
	}
	st.showTools(c, id, cb)

	// Transparent inline IME composition preview while directly typing CJK on a selected node.
	if st.ComposeText != "" && st.EditingID == 0 && !cb.ReadOnly && st.Root != nil {
		if n := st.selectedNode(); n != nil {
			m := st.inlineEditMetrics(n, pal, st.ComposeText)
			compBox := ui.Row(c.Key("mm-ime-compose-" + id)).
				Absolute().Left(m.x).Top(m.y).Width(m.w).Height(m.h).
				Background(ui.Transparent).IgnoreInput(true).
				AlignItems(ui.Center).Justify(m.align)
			compBox.Children(func() {
				ui.Text(c, st.ComposeText).
					FontSize(m.fontSize).FontWeight(m.fontWeight).
					TextColor(m.textColor).Underline().SingleLine()
			})
		}
	}

	// Transparent multi-line inline node editor aligned 1:1 inside the Scheme C vector node.
	if st.EditingID != 0 && !cb.ReadOnly {
		if n := st.Root.FindByID(st.EditingID); n != nil {
			input := ui.TextAreaBase(c.Key(fmt.Sprintf("mm-inline-edit-%s-%d-%d", id, st.EditingID, st.EditSeq)), &st.EditDraft)
			bui.InputEditMenu(input)
			if st.EditInsertNewlinePending {
				st.EditInsertNewlinePending = false
				s0, s1 := input.TextSelection()
				input.ReplaceText(s0, s1, "\n")
			}
			if updatedText := st.EditDraft + st.EditCompose; updatedText != activeEditText {
				activeEditText = updatedText
				st.editLastLayoutText = updatedText
				st.Measure.SetTextOverride(st.EditingID, updatedText)
				st.ensureLayout(c)
				if en := st.Root.FindByID(st.EditingID); en != nil {
					n = en
					scale := st.Camera.Scale
					if scale <= 0 {
						scale = 1
					}
					if en.W <= (cw-72)/scale {
						st.ensureNodeVisible(en, cw, ch)
					}
				}
			}
			m := st.inlineEditMetrics(n, pal, activeEditText)
			input.
				Absolute().Left(m.x).Top(m.y).Width(m.w).Height(m.h).
				Padding(m.padTop, 0, 0, 0).
				Background(ui.Transparent).
				FontSize(m.fontSize).FontWeight(m.fontWeight).
				FixedLineHeight(m.lineHeight).
				NoWrap().Scrollbars(false).
				TextAlign(m.align).TextColor(m.textColor).
				CaretColor(m.caretColor).CaretWidth(m.caretWidth).
				SelectionColor(m.selColor).
				Bind(&st.EditHandle)
			if st.EditFocusPending {
				st.EditFocusPending = false
				input.Focus(ui.FocusOptions{PreventScroll: true})
				if st.EditSelectAll {
					st.EditHandle.SelectAll(c)
				} else if pt := st.editAt; pt != nil {
					caret := m.caretAt(st.EditDraft, *pt)
					input.SetTextSelection(caret, caret)
					st.editAt = nil
				} else {
					st.EditHandle.Focus(c)
				}
			}
			if !input.Composing() {
				st.EditCompose = ""
			}
			if input.Focused() {
				st.tabFocusClaimedThisFrame = true
			}
			input.ObserveInput(func(ev ui.InputEvent) {
				switch ev.Kind {
				case ui.InputCompose:
					st.EditCompose = ev.Text
				case ui.InputText, ui.InputCommand:
					st.EditCompose = ""
				}
			})
			input.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
				if k.Key == ui.KeyUnknown || st.EditCompose != "" || input.Composing() {
					return false
				}
				if st.captureBlockTextKey(k) {
					st.EditDraft = k.Text()
					return true
				}
				switch k.Key {
				case ui.KeyEnter:
					if k.Mods == ui.Shift {
						// Shift+Enter inserts a line break inside the topic text.
						return false
					}
					if k.Mods == ui.Alt {
						st.EditInsertNewlinePending = true
						return true
					}
					if isMMPrimaryMod(k.Mods) {
						st.EditDraft = k.Text()
						st.finishEdit(true, cb)
						if target := st.Root.FindByID(st.SelectedID); target != nil {
							st.opToggleTaskDoneOrCreate(target, cb)
						}
						st.restoreCanvasFocusAfterEdit(cb)
						return true
					}
					if k.Mods == 0 {
						st.EditDraft = k.Text()
						st.finishEdit(true, cb)
						st.restoreCanvasFocusAfterEdit(cb)
						return true
					}
				case ui.KeyEscape:
					if k.Mods == 0 {
						// Dismiss topmost popover first without discarding the active rename draft.
						if st.ImportResult != nil {
							st.ImportResult = nil
							st.ImportUndoBefore = ""
							st.ImportUndoAfter = ""
							return true
						}
						if st.ShortcutsOpen {
							st.ShortcutsOpen = false
							return true
						}
						if st.ExportMenuOpen {
							st.ExportMenuOpen = false
							return true
						}
						st.finishEdit(false, cb)
						st.restoreCanvasFocusAfterEdit(cb)
						return true
					}
				case ui.KeyTab:
					if k.Mods == ui.Shift {
						st.EditDraft = k.Text()
						st.finishEdit(true, cb)
						st.opInsertParent(cb)
						if st.EditingID == 0 {
							st.restoreCanvasFocusAfterEdit(cb)
						}
						return true
					}
					if k.Mods == 0 {
						st.EditDraft = k.Text()
						st.finishEdit(true, cb)
						st.opAddChild(cb)
						if st.EditingID == 0 {
							st.restoreCanvasFocusAfterEdit(cb)
						}
						return true
					}
				}
				return false
			}))
			if input.FocusLeft() && !st.ShortcutsOpen && !st.ExportMenuOpen && st.ImportResult == nil {
				st.finishEdit(true, cb)
			}
		}
	}
}

type inlineEditMetrics struct {
	x, y, w, h float32
	padTop     float32
	lineHeight float32
	fontSize   float32
	fontWeight int
	textColor  ui.Color
	caretColor ui.Color
	selColor   ui.Color
	caretWidth float32
	align      ui.Align
}

// Shape one hard line at a time. TextLayout reports UTF-16 positions,
// while the native editor takes rune offsets.
func (m inlineEditMetrics) caretAt(text string, pt ui.Point) int {
	lines := strings.Split(text, "\n")
	row := min(len(lines)-1, max(0, int((pt.Y-m.y-m.padTop)/m.lineHeight)))
	offset := 0
	for _, line := range lines[:row] {
		offset += utf8.RuneCountInString(line) + 1
	}
	line := lines[row]
	if line == "" {
		return offset
	}
	layout := ui.ShapeText(line, ui.Font{Family: theme.DefaultUIFontStack(), Size: m.fontSize, Weight: m.fontWeight}, 0)
	w, h := layout.Size()
	x := pt.X - m.x
	if m.align == ui.Center {
		x -= (m.w - w) / 2
	}
	units := layout.IndexAt(ui.Point{X: x, Y: h / 2})
	for _, r := range line {
		if units <= 0 {
			break
		}
		units--
		if r > 0xffff {
			units--
		}
		offset++
	}
	return offset
}

func (st *BlockState) inlineEditMetrics(n *Node, pal theme.Palette, activeText string) inlineEditMetrics {
	scale := st.Camera.Scale
	if scale <= 0 {
		scale = 1
	}
	sx, sy := st.Camera.WorldToScreen(n.X, n.Y-n.H/2)
	sw := n.W * scale
	sh := n.H * scale
	edY := sy
	edH := sh
	lineCount := strings.Count(activeText, "\n") + 1
	if lineCount < 1 {
		lineCount = 1
	}
	lineH := max(nodeLineHeight(n.Depth)*scale, 8)
	textBlockH := float32(lineCount) * lineH
	_, centerY := st.Camera.WorldToScreen(n.X, nodeTextCenterY(n))
	padTop := max(centerY-textBlockH*0.5-edY, 0)

	insetX := max(float32(2)*scale, 1.5)
	rightReserve := insetX
	if strings.TrimSpace(n.Link) != "" {
		rightReserve = (nodePadRight(n) + layoutLinkBadge + layoutLinkGap) * scale
	}
	edX := sx + insetX
	edW := max(sw-insetX-rightReserve, 24)
	align := ui.Center
	if n.Task != nil || n.group {
		textLeft := nodeContentLeft(n) + layoutTaskBox + layoutTaskGap
		offX := (textLeft - n.X) * scale
		edX = sx + offX
		edW = max(sw-offX-rightReserve, 24)
		align = ui.Start
	}

	look := sheetLook(st.Root)
	branchCol := look.color(n, pal)
	textCol := pal.Text
	caretCol := branchCol
	selCol := branchCol.Alpha(0.24)
	if pal.Dark {
		selCol = branchCol.Alpha(0.34)
	}
	if look.dark(n) {
		textCol = pal.Paper
		caretCol = pal.Paper
		if pal.Dark {
			selCol = pal.Accent.Alpha(0.36)
		} else {
			selCol = pal.Accent.Alpha(0.48)
		}
	}

	return inlineEditMetrics{
		x:          edX,
		y:          edY,
		w:          edW,
		h:          edH,
		padTop:     padTop,
		lineHeight: lineH,
		fontSize:   max(nodeFontSize(n.Depth)*scale, 6),
		fontWeight: nodeFontWeight(n.Depth),
		textColor:  textCol,
		caretColor: caretCol,
		selColor:   selCol,
		caretWidth: max(float32(1.6)*scale, 1.2),
		align:      align,
	}
}

func isDirectEditText(s string) bool {
	if s == "" {
		return false
	}
	hasGraphic := false
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
		if !unicode.IsSpace(r) {
			hasGraphic = true
		}
	}
	return hasGraphic
}

// ZoomBy zooms the canvas around its viewport center by factor.
func (st *BlockState) ZoomBy(factor float32) {
	if st == nil || factor <= 0 {
		return
	}
	st.zoomBySmooth(st.LastCanvasW*0.5, st.LastCanvasH*0.5, factor)
}

// ResetZoom resets the canvas zoom to 100% around the viewport center.
func (st *BlockState) ResetZoom() {
	if st == nil {
		return
	}
	st.zoomToSmooth(st.LastCanvasW*0.5, st.LastCanvasH*0.5, 1.0)
}

// FitCanvas schedules an automatic zoom-to-fit on the next paint pass.
func (st *BlockState) FitCanvas() {
	if st == nil {
		return
	}
	st.fsCamAnimActive = false
	st.AutoFitPending = true
}

// foldButtonIDs lists the nodes whose collapse (−) button is currently drawn: the hovered one
// and the single selected one. Hit-testing uses it so hidden buttons never trigger.
func (st *BlockState) foldButtonIDs() [2]int {
	if st.EditingID != 0 || st.DragNodeID != 0 || st.BoxSelecting || st.Panning ||
		st.LinkNodeID != 0 || st.ExportMenuOpen || st.ShortcutsOpen || st.ImportResult != nil {
		return [2]int{}
	}
	return [2]int{st.HoveredID, st.foldButtonID}
}

// refreshHoverAt recomputes hover state for the pointer at screen (sx, sy),
// e.g. after the camera moved under a stationary pointer.
func (st *BlockState) refreshHoverAt(sx, sy float32, readOnly bool) {
	if st.Root == nil || st.Camera.Scale <= 0 {
		return
	}
	wx, wy := st.Camera.ScreenToWorld(sx, sy)
	hit, m := st.canvasHit(st.foldButtonIDs(), readOnly, wx, wy)
	st.hoveredMarkID = m.ID
	if hit.Node != nil {
		st.HoveredID = hit.Node.ID
		st.HoveredHit = hit.Kind
	} else {
		st.HoveredID = 0
		st.HoveredHit = HitNone
	}
}

// A two-finger pan owns both axes for the whole gesture. Only discrete
// wheel input on an inline canvas can scroll the surrounding note.
func (st *BlockState) cameraInput(ev ui.InputEvent, freePan bool) bool {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if st.Camera.Scale <= 0 {
		return canvasSwipe(ev)
	}
	switch {
	case ev.Kind == ui.InputZoom || ev.Mods&(ui.Cmd|ui.Ctrl) != 0:
		if !st.zoomGesture(ev) {
			return true
		}
	default:
		if !freePan && !canvasSwipe(ev) {
			if ev.Mods&ui.Shift != 0 && ev.DX == 0 {
				ev.DX = ev.DY
			} else if abs32(ev.DX) <= abs32(ev.DY) {
				return false
			}
			ev.DY = 0
		}
		st.fsCamAnimActive = false
		st.zoomGlide = zoomGlide{}
		st.Camera.X += ev.DX / st.Camera.Scale
		st.Camera.Y += ev.DY / st.Camera.Scale
	}
	st.camGlide = camGlide{}
	if canvasSwipe(ev) || ev.Kind == ui.InputZoom {
		// Coalesce hover work to one hit test per frame. Large trees
		// wait for a quiet interval, but the camera never waits.
		st.gestureUntil = ev.Time
		st.pointerX, st.pointerY = ev.X, ev.Y
		if st.layoutCacheNodeCount >= sceneIndexThreshold {
			st.gestureUntil = ev.Time.Add(70 * time.Millisecond)
			st.HoveredID, st.HoveredHit = 0, HitNone
		}
	} else {
		st.gestureUntil = time.Time{}
	}
	return true
}

func (st *BlockState) cameraMoving() bool {
	return st.Panning || st.zoomGlide.active || !st.gestureUntil.IsZero()
}

func (st *BlockState) finishGesture(c *ui.Context) bool {
	if st.gestureUntil.IsZero() {
		return false
	}
	if left := st.gestureUntil.Sub(c.Now()); st.layoutCacheNodeCount >= sceneIndexThreshold && left > 0 {
		c.After(left)
		return false
	}
	st.gestureUntil = time.Time{}
	return !st.Panning
}

// zoomGesture translates pinch and Cmd/Ctrl+wheel events into responsive,
// accumulated zoom without dropping rapid wheel ticks.
func (st *BlockState) zoomGesture(ev ui.InputEvent) bool {
	if ev.Momentum || st.Panning {
		return false
	}
	const sensitivity = 2.6 // Scale logarithmic deltas equally in both directions.
	switch {
	case ev.Kind == ui.InputZoom:
		if !(ev.Scale > 0) || ev.Scale == 1 {
			return false
		}
		scale := float32(math.Pow(float64(clampFloat32(ev.Scale, 0.5, 2.0)), sensitivity))
		if runtime.GOOS != "windows" {
			// Keep native pinch feedback immediate.
			st.zoomAt(ev.X, ev.Y, st.Camera.Scale*scale)
			return true
		}
		st.zoomBySmooth(ev.X, ev.Y, scale)
		return true
	case ev.DY == 0:
		return false
	case ev.Precise:
		delta := -float64(ev.DY) * 0.008
		if delta > 0.5 {
			delta = 0.5
		} else if delta < -0.5 {
			delta = -0.5
		}
		st.wheelZoom(ev.X, ev.Y, delta*sensitivity)
		return true
	default:
		notchUnit := 40.0
		if runtime.GOOS == "windows" {
			notchUnit = 99.0
		}
		notches := -float64(ev.DY) / notchUnit
		if notches > 4 {
			notches = 4
		} else if notches < -4 {
			notches = -4
		}
		st.wheelZoom(ev.X, ev.Y, notches*0.18*sensitivity)
		return true
	}
}

// Allow two quick notches, then limit the sustained rate in log space.
// A time budget keeps accelerated wheel events independent of event frequency.
func (st *BlockState) wheelZoom(x, y float32, delta float64) {
	const burst, rate = 0.76, 6.0
	now := time.Now()
	used := math.Max(0, math.Abs(st.wheelZoomUsed)-rate*now.Sub(st.wheelZoomAt).Seconds())
	if delta*st.wheelZoomUsed < 0 {
		used = 0
		if g := &st.zoomGlide; g.active && (g.targetScale-st.Camera.Scale)*float32(delta) < 0 {
			*g = zoomGlide{}
		}
	}
	step := math.Min(math.Abs(delta), burst-used)
	st.wheelZoomUsed = math.Copysign(used+step, delta)
	st.wheelZoomAt = now
	st.zoomBySmooth(x, y, float32(math.Exp(math.Copysign(step, delta))))
}

func (st *BlockState) zoomBySmooth(sx, sy, factor float32) {
	if !(factor > 0) || factor == 1 {
		return
	}
	base := st.Camera.Scale
	if st.zoomGlide.active && st.Camera == st.zoomGlide.last && st.zoomGlide.targetScale > 0 {
		base = st.zoomGlide.targetScale
	}
	if base <= 0 {
		base = 1
	}
	st.zoomToSmooth(sx, sy, base*factor)
}

func (st *BlockState) zoomToSmooth(sx, sy, targetScale float32) {
	if !st.mapMotionEnabled() {
		st.zoomAt(sx, sy, targetScale)
		return
	}
	st.fsCamAnimActive = false
	st.camGlide = camGlide{}
	targetScale = clampFloat32(targetScale, minCameraScale, maxCameraScale)
	if st.Camera.Scale <= 0 {
		st.Camera.Scale = 1
	}
	if targetScale == st.Camera.Scale {
		st.zoomGlide = zoomGlide{}
		return
	}
	wx, wy := st.Camera.ScreenToWorld(sx, sy)
	lastTick := st.zoomGlide.lastTick
	if !st.zoomGlide.active || st.Camera != st.zoomGlide.last {
		// Seed a 10ms initial step so the very first rendered frame responds
		// immediately instead of waiting a full frame interval.
		lastTick = time.Now().Add(-10 * time.Millisecond)
	}
	st.zoomGlide = zoomGlide{
		active:      true,
		targetScale: targetScale,
		sx:          sx,
		sy:          sy,
		wx:          wx,
		wy:          wy,
		last:        st.Camera,
		lastTick:    lastTick,
	}
}

func (st *BlockState) zoomAt(sx, sy, targetScale float32) {
	st.fsCamAnimActive = false
	st.zoomGlide = zoomGlide{}
	targetScale = clampFloat32(targetScale, minCameraScale, maxCameraScale)
	if targetScale == st.Camera.Scale {
		return
	}
	if st.Camera.Scale <= 0 {
		st.Camera.Scale = 1
	}
	wx, wy := st.Camera.ScreenToWorld(sx, sy)
	st.Camera.Scale = targetScale
	st.Camera.X = wx - sx/targetScale
	st.Camera.Y = wy - sy/targetScale
}

func (st *BlockState) handleCanvasKey(c *ui.Context, key ui.Key, mods ui.Modifiers, cb Callbacks) bool {
	n := st.selectedNode()
	if n == nil && st.selectedMarkID != "" && isMMPrimaryMod(mods) {
		switch key {
		case ui.KeyC:
			return st.opCopy(c)
		case ui.KeyD:
			if len(st.selectedGroup()) != 0 {
				st.opDuplicate(cb)
				return true
			}
		}
	}
	if n == nil {
		// Empty selection: arrows pick the root again, node-scoped chords are
		// no-ops, and global chords (undo, find, zoom, layout, select-all) still run.
		if st.Root == nil {
			return false
		}
		switch {
		case mods == 0:
			switch key {
			case ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd:
				st.setSingleSelection(st.rootTopicID())
				st.EnsureVisiblePending = true
				return true
			case ui.KeyBackspace, ui.KeyDelete:
				return true
			case ui.KeyF3:
				if !theme.IsMacOS() && st.FindOpen {
					st.stepFind(1)
					return true
				}
			}
			return false
		case mods == ui.Shift:
			if key == ui.KeyF3 && !theme.IsMacOS() && st.FindOpen {
				st.stepFind(-1)
				return true
			}
			return false
		case mods == ui.Alt:
			return false
		case isMMPrimaryMod(mods) &&
			(key == ui.KeyC || key == ui.KeyX || key == ui.KeyD || key == ui.KeyE || key == ui.KeyL || key == ui.KeyEnter || key == ui.KeySlash || key == ui.KeyPeriod):
			return false
		case isMMPrimaryShiftMod(mods) && key == ui.KeyA:
			return false
		case isMMPrimaryAltMod(mods) && (key == ui.KeyT || key == ui.KeyA):
			return false
		}
		n = FirstTopic(st.Root)
		if n == nil {
			return false
		}
	}
	leftSide := n.Dir < 0

	// Primary modifier chords (⌘ on macOS, Ctrl on Windows/Linux).
	if isMMPrimaryMod(mods) {
		switch key {
		case ui.KeyZ:
			st.opUndo(cb)
			return true
		case ui.KeyY:
			st.opRedo(cb)
			return true
		case ui.KeyA:
			st.opSelectAll()
			return true
		case ui.KeyC:
			return st.opCopy(c)
		case ui.KeyX:
			return st.opCut(c, cb)
		case ui.KeyV:
			return st.opPaste(c, cb)
		case ui.KeyD:
			st.opDuplicate(cb)
			return true
		case ui.KeyE:
			if !cb.ReadOnly {
				st.beginEdit(n, false)
				return true
			}
		case ui.KeyF:
			st.OpenFind()
			return true
		case ui.KeyG:
			if theme.IsMacOS() && st.FindOpen {
				st.stepFind(1)
				return true
			}
		case ui.KeyL:
			if !cb.ReadOnly {
				st.beginLinkEdit(n)
				return true
			}
		case ui.KeyEnter:
			if cb.ReadOnly {
				// Read-only (e.g. pending plan review): let ⌘↵ reach the host.
				return false
			}
			st.opToggleTaskDoneOrCreate(n, cb)
			return true
		case ui.KeySlash, ui.KeyPeriod:
			st.opToggleFold()
			return true
		case ui.Key0:
			st.FitCanvas()
			return true
		case ui.KeyEqual:
			st.ZoomBy(1.15)
			return true
		case ui.KeyMinus:
			st.ZoomBy(1.0 / 1.15)
			return true
		}
		return false
	}
	if isMMPrimaryShiftMod(mods) {
		switch key {
		case ui.KeyZ:
			st.opRedo(cb)
			return true
		case ui.KeyA:
			st.opSelectSiblings()
			return true
		case ui.KeyG:
			if theme.IsMacOS() && st.FindOpen {
				st.stepFind(-1)
				return true
			}
		case ui.Key0:
			st.ResetZoom()
			return true
		case ui.KeyEqual:
			st.ZoomBy(1.15)
			return true
		case ui.KeyMinus:
			st.ZoomBy(1.0 / 1.15)
			return true
		case ui.KeyL:
			st.ToggleLayout()
			return true
		case ui.KeyPeriod:
			st.opToggleExpandCollapseAll()
			return true
		}
		return false
	}
	if isMMPrimaryAltMod(mods) {
		switch key {
		case ui.KeyA:
			st.opSelectSubtree()
			return true
		case ui.Key0:
			st.ResetZoom()
			return true
		case ui.KeyT:
			st.toggleTasks(cb)
			return true
		case ui.KeySlash:
			st.opToggleExpandCollapseAll()
			return true
		}
		return false
	}

	// Shift shortcuts: Shift+Enter (sibling above), Shift+Tab (insert parent), Shift+Backspace (delete single), Shift+Up/Down (multi-select siblings)
	if mods == ui.Shift {
		switch key {
		case ui.KeyEnter:
			st.opAddSiblingBefore(cb)
			return true
		case ui.KeyTab:
			st.opInsertParent(cb)
			return true
		case ui.KeyBackspace, ui.KeyDelete:
			st.opDeleteSingle(cb)
			return true
		case ui.KeyUp:
			st.opExtendSiblingSelection(-1)
			return true
		case ui.KeyDown:
			st.opExtendSiblingSelection(1)
			return true
		case ui.KeyF3:
			if !theme.IsMacOS() && st.FindOpen {
				st.stepFind(-1)
				return true
			}
		}
		return false
	}

	// Alt shortcuts: reorder (Up/Down), promote/demote (Left/Right), delete single node (Backspace), open link (Alt+Enter)
	if mods == ui.Alt {
		switch key {
		case ui.KeyUp:
			st.opMoveSibling(-1, cb)
			return true
		case ui.KeyDown:
			st.opMoveSibling(1, cb)
			return true
		case ui.KeyLeft:
			if leftSide {
				st.opDemote(cb)
			} else {
				st.opPromote(cb)
			}
			return true
		case ui.KeyRight:
			if leftSide {
				st.opPromote(cb)
			} else {
				st.opDemote(cb)
			}
			return true
		case ui.KeyBackspace, ui.KeyDelete:
			st.opDeleteSingle(cb)
			return true
		case ui.KeyEnter:
			if strings.TrimSpace(n.Link) != "" {
				st.openNodeLink(c.Now(), n, cb)
				return true
			}
		}
		return false
	}

	if mods != 0 {
		return false
	}

	switch key {
	case ui.KeyTab, ui.KeyInsert:
		st.opAddChild(cb)
		return true
	case ui.KeyEnter:
		st.opAddSibling(cb)
		return true
	case ui.KeyBackspace, ui.KeyDelete:
		st.opDelete(cb)
		return true
	case ui.KeyF2:
		if !cb.ReadOnly {
			st.beginEdit(n, false)
			return true
		}
	case ui.KeyF3:
		if !theme.IsMacOS() && st.FindOpen {
			st.stepFind(1)
			return true
		}
	case ui.KeyHome:
		st.opNavigate("home")
		return true
	case ui.KeyEnd:
		st.opNavigate("end")
		return true
	case ui.KeyPageUp:
		if st.Camera.Scale > 0 {
			st.fsCamAnimActive = false
			st.Camera.Y -= max(st.LastCanvasH*0.65, 120) / st.Camera.Scale
			return true
		}
	case ui.KeyPageDown:
		if st.Camera.Scale > 0 {
			st.fsCamAnimActive = false
			st.Camera.Y += max(st.LastCanvasH*0.65, 120) / st.Camera.Scale
			return true
		}
	case ui.KeyUp:
		st.opNavigate("up")
		return true
	case ui.KeyDown:
		st.opNavigate("down")
		return true
	case ui.KeyRight:
		if leftSide {
			st.opNavigate("in")
		} else {
			st.opNavigate("out")
		}
		return true
	case ui.KeyLeft:
		if n.Depth == 0 && st.Layout == LayoutBoth && n.IsOpen() {
			k := topicSplit(n)
			if k < len(n.Children) {
				st.SelectedID = n.Children[k].ID
				st.EnsureVisiblePending = true
				return true
			}
		}
		if leftSide {
			st.opNavigate("out")
		} else {
			st.opNavigate("in")
		}
		return true
	}
	return false
}

// --- Canvas Floating HUDs & Tooltips ---

func (st *BlockState) renderLinkHoverTooltip(c *ui.Context, id string, n *Node, cw, ch float32, cb Callbacks) {
	pal := theme.Ocean()
	status := st.resolveLinkStatusCached(c.Now(), n.Link, cb)
	scale := st.Camera.Scale
	if scale <= 0 {
		scale = 1
	}
	lb := nodeLinkBadgeCircleAtScale(n, scale)
	sx, sy := st.Camera.WorldToScreen(lb.cx, lb.cy)

	// Split link into a readable title (file name without extension) and a dim directory hint.
	link := strings.TrimSpace(n.Link)
	title := strings.TrimSuffix(filepath.Base(link), filepath.Ext(link))
	if title == "" || title == "." {
		title = link
	}
	dir := filepath.Dir(link)
	for strings.HasPrefix(dir, "../") {
		dir = strings.TrimPrefix(dir, "../")
	}
	if dir == "." || dir == ".." || dir == "/" {
		dir = ""
	}

	glyph := icons.Note
	fg := pal.Text
	sub := pal.TextSecondary
	icCol := pal.Accent
	bg := pal.TooltipBG
	border := pal.TooltipBorder
	hint := dir
	if status == LinkStatusBroken {
		glyph = icons.LinkOff
		fg = pal.Warning
		sub = pal.Warning.Alpha(0.75)
		icCol = pal.Warning
		bg = pal.WarningSurface
		border = pal.Warning.Alpha(0.55)
		hint = theme.Tr("笔记不存在", "Missing note")
	}

	maxTipW := float32(280)
	inset := theme.Space8
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		inset = theme.GlassShellPad
	}
	if cw > 0 {
		maxTipW = min(maxTipW, max(cw-2*inset, 1))
	}
	const tipH float32 = 30
	tx := clampFloat32(sx-40, inset, max(inset, cw-maxTipW-inset))
	ty := sy - lb.r*scale - tipH - inset
	if ty < inset {
		ty = sy + lb.r*scale + inset
	}
	ty = clampFloat32(ty, inset, max(inset, ch-tipH-inset))

	tip := ui.Row(c.Key("mm-link-tip-" + id)).Absolute().Left(tx).Top(ty).
		MaxWidth(maxTipW).Height(tipH).PaddingX(theme.Space8).AlignItems(ui.Center).Gap(theme.Space6).
		IgnoreInput(true).Transition(bui.TooltipFadeTransition())
	if glassShell {
		bui.FloatingSurface(tip, bui.FloatingTooltip)
		if status == LinkStatusBroken {
			tip.Border(1, border)
		}
	} else {
		tip.Radius(theme.RadiusMD).Background(bg).Border(1, border)
		bui.Elevate(tip, theme.ElevationPopover)
	}
	tip.Children(func() {
		icons.Draw(c, glyph, theme.IconMicro, pal.DuoIconColors(icCol))
		titleEl := bui.FadeText(c, title).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
			TextColor(fg)
		if glassShell {
			titleEl.Shrink(1).MinWidth(0)
		} else {
			titleEl.Shrink(0).MaxWidth(maxTipW * 0.55)
		}
		if hint != "" {
			ui.Text(c, hint).FontSize(theme.FontMeta).TextColor(sub).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		}
		if status == LinkStatusBroken {
			bui.SemanticTag(c, bui.TagOptions{
				Label:   theme.Tr("点击重连", "Click to relink"),
				Tone:    bui.TagWarning,
				Pill:    true,
				Compact: true,
			})
		}
	})
}

func (st *BlockState) renderZoomHUD(c *ui.Context, id string, cb Callbacks) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	rightInset := float32(0)
	if st.Fullscreen && cb.RightOverlayInset > 0 {
		rightInset = cb.RightOverlayInset
	}
	hud := st.keepCanvasButtonFocus(c, ui.Row(c.Key("mm-zoom-hud-"+id)).Shrink(0).
		PaddingX(theme.Space4).AlignItems(ui.Center).Gap(theme.Space2).
		TransformOrigin(1, 1).Transition(bui.PopoverSpringTransitionDir(0, 5)))
	mapBar(hud.Absolute().Right(theme.Space10 + rightInset).Bottom(theme.Space10))
	buttonH := theme.GlassCapsuleBtnSize
	availW := max(st.LastCanvasW-rightInset, 0)
	wide := availW >= 710
	medium := availW >= 430
	hud.Children(func() {
		if wide {
			outBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.TbMinus, bui.IconButtonOptions{
				ID:       "mm-hud-zout-" + id,
				Label:    theme.Tr("缩小", "Zoom out"),
				Tooltip:  theme.Tr("缩小", "Zoom out"),
				Shortcut: mmShortcutLabel("⌘-", "Ctrl+-"),
				Size:     buttonH,
				IconSize: theme.IconMicro,
				Radius:   theme.RadiusPill,
			}))
			if outBtn.Clicked() {
				st.ZoomBy(1.0 / 1.15)
				st.focusCanvas(c, cb)
			}
		}

		scalePct := int(math.Round(float64(st.Camera.Scale * 100)))
		if scalePct <= 0 {
			scalePct = 100
		}
		pctBtn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key("mm-hud-zpct-"+id)).
			Height(buttonH).MinWidth(46).PaddingX(theme.Space4).
			Radius(theme.RadiusPill).Center().Cursor(ui.CursorPointer).Shrink(0).
			Label(theme.Tr("实际大小", "Actual size")))
		if glassShell {
			bui.GlassBareControlSurface(pctBtn, pctBtn.Hovered(), pctBtn.Pressed(), false, true)
		} else if pctBtn.Hovered() || pctBtn.Pressed() {
			pctBtn.Background(pal.Hover)
		}
		bui.TooltipSplit(
			c,
			pctBtn,
			theme.Tr("重置为 100%", "Reset to 100%"),
			theme.Tr(
				"按住 "+mmShortcutLabel("⌘", "Ctrl")+" + 鼠标滚轮缩放",
				"Hold "+mmShortcutLabel("⌘", "Ctrl")+" + scroll to zoom",
			),
		)
		pctBtn.Children(func() {
			bui.ApplyUIFontFeatures(
				ui.Text(c, fmt.Sprintf("%d%%", scalePct)).
					FontSize(theme.FontMeta).FontWeight(theme.WeightMono).TextColor(pal.Text).SingleLine(),
				"tnum",
			)
		})
		if pctBtn.Clicked() {
			st.resetTools()
			st.ResetZoom()
			st.focusCanvas(c, cb)
			c.Invalidate()
		}

		if wide {
			inBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.TbPlus, bui.IconButtonOptions{
				ID:       "mm-hud-zin-" + id,
				Label:    theme.Tr("放大", "Zoom in"),
				Tooltip:  theme.Tr("放大", "Zoom in"),
				Shortcut: mmShortcutLabel("⌘+", "Ctrl+="),
				Size:     buttonH,
				IconSize: theme.IconMicro,
				Radius:   theme.RadiusPill,
			}))
			if inBtn.Clicked() {
				st.ZoomBy(1.15)
				st.focusCanvas(c, cb)
			}
		}
		if medium {
			if wide {
				mapDivider(c)
			}
			if st.mapButton(c, "mm-hud-fit-"+id, icons.MapFit, theme.Tr("适配画布 · "+mmShortcutLabel("⌘0", "Ctrl+0"), "Fit canvas · "+mmShortcutLabel("⌘0", "Ctrl+0")), false).Clicked() {
				st.FitCanvas()
				st.focusCanvas(c, cb)
			}
		}
	})
}

func (st *BlockState) renderFindBar(c *ui.Context, id string, topInset float32, cb Callbacks) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	insetRight, controlRadius := theme.Space10, theme.RadiusSM
	if glassShell {
		insetRight, controlRadius = theme.GlassShellPad, theme.RadiusPill
	}
	bar := ui.Row(c.Key("mm-find-bar-"+id)).Absolute().Top(topInset+theme.Space8).Right(insetRight).
		Height(theme.HeightControl+theme.Space4).PaddingX(theme.Space8).AlignItems(ui.Center).Gap(theme.Space4).
		TransformOrigin(1, 0).Transition(bui.PopoverSpringTransition()).
		Bind(&st.FindBarHandle)
	if glassShell && st.LastCanvasW > 0 {
		bar.Width(min(328, max(st.LastCanvasW-2*theme.GlassShellPad, 1))).MinWidth(0)
	}
	bui.FloatingSurface(bar, bui.FloatingFindBar)
	bar.Children(func() {
		icons.DrawAnimated(c, icons.FindSearch, theme.IconMicro, pal.MonoIconColors(pal.TextSecondary), false)
		prevQuery := st.FindQuery
		inp := ui.TextInputBase(c.Key("mm-find-in-"+id), &st.FindQuery).
			Width(156).Height(theme.HeightCompact).PaddingX(theme.Space4).
			Background(ui.Transparent).BorderWidth(0).
			FontSize(theme.FontSmall).TextColor(pal.Text).
			Placeholder(theme.Tr("查找节点或链接…", "Find nodes or links…")).
			PlaceholderColor(pal.Placeholder).CaretColor(pal.Accent).
			Bind(&st.FindHandle).OnTextKey(bui.TakeHostChord)
		bui.InputEditMenu(inp)
		if glassShell && st.LastCanvasW > 0 {
			inp.Width(ui.Auto).Grow(1).Shrink(1).MinWidth(0)
		}
		if st.FindFocusPending {
			st.FindFocusPending = false
			inp.Focus(ui.FocusOptions{PreventScroll: true})
			st.FindHandle.SelectAll(c)
		}
		liveFindComposing := inp.Composing()
		st.FindComposing = liveFindComposing
		inp.ObserveInput(func(ev ui.InputEvent) {
			switch ev.Kind {
			case ui.InputCompose:
				liveFindComposing = ev.Text != ""
				st.FindComposing = liveFindComposing
			case ui.InputText, ui.InputCommand:
				liveFindComposing = false
				st.FindComposing = false
			}
		})
		inp.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown || ev.Key == ui.KeyUnknown || liveFindComposing || st.FindComposing {
				return false
			}
			switch ev.Key {
			case ui.KeyTab:
				if ev.Mods == 0 || ev.Mods == ui.Shift {
					return true
				}
			case ui.KeyEscape:
				if ev.Mods == 0 {
					st.CloseFind()
					st.restoreCanvasFocusAfterEdit(cb)
					return true
				}
			case ui.KeyEnter:
				if (ev.Mods & ui.Shift) != 0 {
					st.stepFind(-1)
				} else if ev.Mods == 0 {
					st.stepFind(1)
				} else {
					return false
				}
				return true
			case ui.KeyDown:
				if ev.Mods == 0 {
					st.stepFind(1)
					return true
				}
			case ui.KeyUp:
				if ev.Mods == 0 {
					st.stepFind(-1)
					return true
				}
			case ui.KeyG:
				if theme.IsMacOS() && isMMPrimaryShiftMod(ev.Mods) {
					st.stepFind(-1)
					return true
				}
				if theme.IsMacOS() && isMMPrimaryMod(ev.Mods) {
					st.stepFind(1)
					return true
				}
			case ui.KeyF3:
				if !theme.IsMacOS() {
					if ev.Mods == ui.Shift {
						st.stepFind(-1)
						return true
					}
					if ev.Mods == 0 {
						st.stepFind(1)
						return true
					}
				}
			}
			return false
		})
		if st.FindQuery != prevQuery {
			st.FindCurrentIdx = 0
			st.recomputeFind(true)
		}

		qTrim := strings.TrimSpace(st.FindQuery)
		countText := ""
		countCol := pal.TextSecondary
		if qTrim != "" {
			if len(st.FindMatchIDs) == 0 {
				countText = "0/0"
				countCol = pal.Danger
			} else {
				countText = fmt.Sprintf("%d/%d", st.FindCurrentIdx+1, len(st.FindMatchIDs))
			}
		}
		if countText != "" {
			ui.Text(c, countText).FontSize(theme.FontMeta).FontWeight(theme.WeightMono).
				TextColor(countCol).PaddingX(theme.Space4).SingleLine().Shrink(0)
		}

		hasMatches := len(st.FindMatchIDs) > 0
		prevBtn := bui.IconButton(c, icons.ChevronUp, bui.IconButtonOptions{
			ID:       "mm-find-prev-" + id,
			Label:    theme.Tr("上一个", "Previous match"),
			Tooltip:  theme.Tr("上一个", "Previous match"),
			Shortcut: mmShortcutLabel("⌘⇧G", "Shift+F3"),
			Size:     theme.HeightMicro + theme.Space2,
			IconSize: theme.IconMicro,
			Radius:   controlRadius,
			Disabled: !hasMatches,
		}).KeepFocus()
		if prevBtn.Clicked() && hasMatches {
			st.stepFind(-1)
		}
		nextBtn := bui.IconButton(c, icons.ChevronDown, bui.IconButtonOptions{
			ID:       "mm-find-next-" + id,
			Label:    theme.Tr("下一个", "Next match"),
			Tooltip:  theme.Tr("下一个", "Next match"),
			Shortcut: mmShortcutLabel("⌘G", "F3"),
			Size:     theme.HeightMicro + theme.Space2,
			IconSize: theme.IconMicro,
			Radius:   controlRadius,
			Disabled: !hasMatches,
		}).KeepFocus()
		if nextBtn.Clicked() && hasMatches {
			st.stepFind(1)
		}
		closeBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
			ID:       "mm-find-close-" + id,
			Label:    theme.Tr("关闭查找", "Close find"),
			Shortcut: "Esc",
			Tooltip:  theme.Tr("关闭查找", "Close find"),
			Size:     theme.HeightMicro + theme.Space2,
			IconSize: theme.IconMicro,
			Radius:   controlRadius,
		})
		if closeBtn.Clicked() {
			st.CloseFind()
			st.focusCanvas(c, cb)
		}
	})
	if !st.FindComposing && bar.OverlayShortcut(0, ui.KeyEscape) {
		st.CloseFind()
		st.restoreCanvasFocusAfterEdit(cb)
	}
}

// --- Source View ---

func (st *BlockState) renderSourceView(c *ui.Context, id string, fullscreen bool, cb Callbacks) {
	st.LastCanvasFocused = false
	pal := theme.Ocean()
	origNorm := normalizeSourceNewlines(st.sheetSource())
	draft := origNorm
	glassShell := theme.GlassShellEnabled()
	padY, padX := theme.Space12, theme.Space16
	if fullscreen {
		padY, padX = theme.Space20, theme.Space24
	}
	codeFont := theme.ResolvedCodeFont()

	col := ui.Column(c.Key("mm-src-col-" + id)).Fill()
	col.Children(func() {
		padBottom := padY
		if len(st.sheets) > 0 {
			padBottom = padY + theme.GlassCapsuleHeight + theme.Space12
		}
		ta := ui.TextAreaBase(c.Key("mm-src-"+id), &draft).FillWidth().Grow(1).MinHeight(0).
			Padding(padY, padX, padBottom, padX).BorderWidth(0).Background(pal.CodeBG).
			Font(codeFont).FontSize(theme.FontSmall).LineHeight(1.6).
			TextColor(pal.CodeBlock().TextFG).
			Placeholder(theme.Tr("# 中心主题\n- 分支一", "# Central Topic\n- Branch 1")).
			PlaceholderColor(pal.Placeholder).
			CaretColor(pal.Accent).SelectionColor(pal.EditorSelectionBG()).
			Bind(&st.SourceHandle)
		bui.InputEditMenu(ta)
		if cb.ReadOnly {
			ta.ReadOnly(true)
		}
		fsRestore := !fullscreen && st.consumeFullscreenFocusRestore()
		reqFocus, reqPreventScroll := st.consumeViewFocus()
		if fsRestore || reqFocus {
			if fsRestore || reqPreventScroll {
				ta.Focus(ui.FocusOptions{PreventScroll: true})
			} else {
				ta.Focus()
			}
			if fsRestore && cb.OnRequestFocus != nil {
				cb.OnRequestFocus()
			}
		}
		liveSourceComposing := ta.Composing()
		st.SourceComposing = liveSourceComposing
		ta.ObserveInput(func(ev ui.InputEvent) {
			switch ev.Kind {
			case ui.InputCompose:
				liveSourceComposing = ev.Text != ""
				st.SourceComposing = liveSourceComposing
			case ui.InputText, ui.InputCommand:
				liveSourceComposing = false
				st.SourceComposing = false
			}
		})
		ta.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
			if k.Key == ui.KeyUnknown || liveSourceComposing {
				return false
			}
			flushSource := func() {
				if cb.ReadOnly {
					return
				}
				liveNorm := normalizeSourceNewlines(k.Text())
				if liveNorm != normalizeSourceNewlines(st.sheetSource()) {
					st.syncSheetSource(liveNorm, cb)
				}
			}
			if cb.OnHostNavKey != nil && cb.OnHostNavKey(k.Key, k.Mods) {
				flushSource()
				return true
			}
			if st.captureBlockTextKey(k) {
				flushSource()
				return true
			}
			return false
		}))
		bui.AutoHideScrollbars(c, ta, &st.SourceScroll)
		if ta.Focused() {
			a, h := ta.TextAnchorCaret()
			st.SourceSelAnchor, st.SourceSelHead = a, h
		}
		if len(cb.PeerSelections) > 0 {
			srcPeers := cb.PeerSelections
			srcDraft := draft
			srcRoot := st.Root
			srcScrollY := st.SourceScroll.Y
			srcFont := ui.Font{Family: codeFont, Size: theme.FontSmall, LineHeight: 1.6}
			now := time.Now()
			ta.DrawOver(func(p *ui.Painter, r ui.Rect) {
				paintSourcePeerOverlays(p, r, padX, padY, srcScrollY, srcDraft, srcRoot, srcFont, srcPeers, pal, now)
			})
		}
		draftNorm := normalizeSourceNewlines(draft)
		if !cb.ReadOnly && ta.Changed() && draftNorm != origNorm {
			st.lastSourceEditAt = time.Now()
			st.syncSheetSource(draftNorm, cb)
		}

		// Bottom syntax status bar with live counts, syntax warnings, and quick template inserts.
		issues := CheckSourceSyntax(draft)
		nodes, tasks, links := st.Root.CountStats()
		bar := ui.Row(c.Key("mm-src-bar-" + id)).FillWidth().Height(theme.HeightControl).Shrink(0).
			PaddingX(theme.Space10).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space8)
		if fullscreen {
			bar.HandleInput(swallowScroll)
		}
		if glassShell {
			bui.GlassCapsuleSurface(bar).Width(ui.Auto).AlignSelf(ui.Stretch).
				Margin(theme.Space4, theme.GlassShellPad, theme.GlassShellPad, theme.GlassShellPad)
			if !c.Preferences().ReduceTransparency {
				if st.SourceScroll.Y > theme.Space2 {
					bui.GlassTopScrollEdge(c, "mm-source-top-edge-"+id, pal.CodeBG).Height(theme.Space16).ZIndex(0)
				}
				if st.SourceScroll.MaxY-st.SourceScroll.Y > theme.Space2 {
					bui.GlassBottomScrollEdge(c, "mm-source-bottom-edge-"+id, pal.CodeBG, theme.Space16).
						Bottom(theme.GlassCapsuleHeight + theme.Space4 + theme.GlassShellPad)
				}
			}
		} else {
			bar.Background(pal.HintBand).DrawOver(func(p *ui.Painter, r ui.Rect) {
				p.Line(r.X, r.Y+0.5, r.X+r.W, r.Y+0.5, 1, pal.Hairline)
			})
		}
		bar.Children(func() {
			left := ui.Row(c.Key("mm-src-stat-" + id)).AlignItems(ui.Center).Gap(theme.Space8).Grow(1).Shrink(1).MinWidth(0)
			left.Children(func() {
				bui.MetricChip(c, strconv.Itoa(nodes), theme.Tr("节点", "nodes"))
				bui.MetricChip(c, strconv.Itoa(tasks), theme.Tr("任务", "tasks"))
				bui.MetricChip(c, strconv.Itoa(links), theme.Tr("链接", "links"))
				if len(issues) > 0 {
					warnMsg := fmt.Sprintf("L%d: %s", issues[0].Line, issues[0].Message)
					if len(issues) > 1 {
						warnMsg += fmt.Sprintf(" (+%d)", len(issues)-1)
					}
					badge := ui.Row(c.Key("mm-src-warn-"+id)).Height(theme.HeightMicro+theme.Space2).
						PaddingX(theme.Space6).AlignItems(ui.Center).Radius(theme.RadiusSM).
						Background(pal.WarningSurface).Border(1, pal.Warning.Alpha(0.45)).
						Shrink(1).MinWidth(0)
					badge.Children(func() {
						ui.Text(c, warnMsg).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
							TextColor(pal.Warning).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					})
				}
			})

			if !cb.ReadOnly {
				right := ui.Row(c.Key("mm-src-ins-" + id)).AlignItems(ui.Center).Gap(theme.Space4).Shrink(0)
				right.Children(func() {
					insertSnippet := func(snippet string) {
						next := draft
						if next != "" && !strings.HasSuffix(next, "\n") {
							next += "\n"
						}
						next += snippet
						st.syncSheetSource(next, cb)
						c.Invalidate()
					}
					renderInsBtn := func(key, label, snippet string) {
						btn := ui.ButtonBase(c.Key(key)).Height(theme.HeightMicro + theme.Space2).
							PaddingX(theme.Space6).Radius(theme.RadiusSM).
							Center().Cursor(ui.CursorPointer).Shrink(0).Label(label)
						if glassShell {
							bui.GlassBareControlSurface(btn, btn.Hovered(), btn.Pressed(), false, true)
						} else {
							btn.Border(1, pal.BtnBorder).Background(pal.Paper)
							if btn.Hovered() || btn.Pressed() {
								btn.Background(pal.Hover)
							}
						}
						btn.Children(func() {
							ui.Text(c, label).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
								TextColor(pal.TextSecondary).SingleLine()
						})
						if btn.Clicked() {
							insertSnippet(snippet)
						}
					}
					renderInsBtn("mm-src-ins-task-"+id, theme.Tr("+ 任务", "+ Task"), theme.Tr("- [ ] 待办事项", "- [ ] Todo item"))
					renderInsBtn("mm-src-ins-link-"+id, theme.Tr("+ 内链", "+ Link"), theme.Tr("- [相关笔记](note.md)", "- [Related Note](note.md)"))
				})
			}
		})
	})
}

// --- Export Dropdown Menu ---

func (st *BlockState) restoreFocusAfterPopover(c *ui.Context, cb Callbacks) {
	if st.EditingID != 0 {
		if el := c.Resolve(st.EditHandle); el.Valid() {
			el.Focus(ui.FocusOptions{PreventScroll: true})
		} else {
			st.EditHandle.Focus(c)
		}
		return
	}
	st.focusCanvas(c, cb)
}

func (st *BlockState) headerMenuFallbackAnchor(c *ui.Context) ui.Rect {
	if st.exportAnchor.W > 0 && st.exportAnchor.H > 0 {
		return st.exportAnchor
	}
	vpW, _ := bui.MenuViewport(c)
	inset := theme.Space8
	if theme.GlassShellEnabled() {
		inset = theme.GlassShellPad
	}
	btn := theme.GlassCapsuleBtnSize
	if st.inlineCardRectValid && !st.Fullscreen && st.inlineCardRect.W > 0 {
		return ui.Rect{
			X: st.inlineCardRect.X + st.inlineCardRect.W - inset - btn,
			Y: st.inlineCardRect.Y + (mindMapHeaderHeight()-btn)*0.5,
			W: btn,
			H: btn,
		}
	}
	return ui.Rect{
		X: max(vpW-inset-btn, theme.PopoverMargin),
		Y: (mindMapHeaderHeight() - btn) * 0.5,
		W: btn,
		H: btn,
	}
}

func (st *BlockState) moreActionItems(c *ui.Context, id, hoverScope string, cb Callbacks) []bui.MenuItemSpec {
	item := func(key string, icon icons.Icon, label, shortcut string, run func()) bui.MenuItemSpec {
		return bui.MenuItemSpec{
			ID:         "mm-" + key + "-" + id,
			Icon:       &icon,
			Label:      label,
			Shortcut:   shortcut,
			HoverScope: hoverScope,
			OnClick: func() {
				st.ExportMenuOpen = false
				run()
				if !st.ExportMenuOpen && !st.FindFocusPending {
					st.restoreFocusAfterPopover(c, cb)
				}
				c.Invalidate()
			},
		}
	}
	layoutIcon, layoutLabel := icons.Columns, theme.Tr("左右平衡布局", "Balanced layout")
	if st.Layout == LayoutBoth {
		layoutIcon, layoutLabel = icons.AlignLeft, theme.Tr("向右布局", "Right-side layout")
	}
	var items []bui.MenuItemSpec
	if !cb.ReadOnly && st.View == ViewMap && st.LastCanvasW > 0 && st.LastCanvasW < 710 {
		undoItem := item("undo-m", icons.ArrowLeft, theme.Tr("撤销", "Undo"), mmShortcutLabel("⌘Z", "Ctrl+Z"), func() { st.opUndo(cb) })
		undoItem.Disabled = !st.canUndo(cb)
		redoItem := item("redo-m", icons.ArrowRight, theme.Tr("重做", "Redo"), mmShortcutLabel("⌘⇧Z", "Ctrl+Y"), func() { st.opRedo(cb) })
		redoItem.Disabled = !st.canRedo(cb)
		items = append(items, undoItem, redoItem, bui.MenuItemSpec{Separator: true})
	}
	items = append(items,
		item("find", icons.FindSearch, theme.Tr("查找节点", "Find in map"), mmShortcutLabel("⌘F", "Ctrl+F"), st.OpenFind),
		item("layout", layoutIcon, layoutLabel, mmShortcutLabel("⌘⇧L", "Ctrl+Shift+L"), st.ToggleLayout),
		bui.MenuItemSpec{Separator: true},
	)
	if !cb.ReadOnly && st.View == ViewMap {
		items = append(items, item("looks", icons.TbPalette, theme.Tr("导图风格", "Map style"), "", func() { st.openLooks(st.headerMenuFallbackAnchor(c), cb) }))
	}
	if !cb.ReadOnly {
		items = append(items, item("import", icons.Upload, theme.Tr("导入文件", "Import file"), "", func() { st.triggerImport(cb) }))
	}
	export := item("export", icons.Download, theme.Tr("导出与复制", "Export and copy"), "", st.OpenExportMenu)
	export.HasSubmenu = true
	items = append(items, export)
	if st.shortcutsInMoreMenu() {
		items = append(items,
			bui.MenuItemSpec{Separator: true},
			item("shortcuts", icons.HelpCircle, theme.Tr("快捷键速查", "Keyboard shortcuts"), mmShortcutLabel("⌘⇧/", "Ctrl+Shift+/"), func() {
				st.shortcutsFromBottom = false
				st.openShortcutsPopover()
			}),
		)
	}
	return items
}

func (st *BlockState) renderMoreActions(c *ui.Context, content ui.Element, items []bui.MenuItemSpec) {
	type cursorKey struct{}
	cursor := ui.Local(content, cursorKey{}, func() int { return -1 })
	bui.NavigateMenu(c, content, items, cursor)
	for i, entry := range items {
		st.keepCanvasButtonFocus(c, bui.MenuRow(c, entry, i == *cursor))
	}
}

func (st *BlockState) renderExportMenu(c *ui.Context, id string, _ float32, cb Callbacks) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	menuID := "mm-exp-menu-" + id
	closeMenu := func() {
		st.ExportMenuOpen = false
		st.restoreFocusAfterPopover(c, cb)
		c.Invalidate()
	}

	anchor := st.headerMenuFallbackAnchor(c)
	spec := bui.PlaceBelow(anchor).InCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	menuWidth := bui.MenuPx(228)

	var moreItems []bui.MenuItemSpec
	var estH float32
	if st.moreMenu {
		moreItems = st.moreActionItems(c, id, menuID, cb)
		estH = bui.EstimateMenuHeight(moreItems)
	} else {
		rowH := bui.MenuRowHeight()
		gap := bui.MenuPx(theme.MenuGap)
		sepH := 1 + 2*bui.MenuPx(theme.MenuSeparatorMarginY)
		rows := 8 // 2 clipboard + 6 export formats
		seps := 3
		if st.View == ViewMap {
			rows++
		}
		if st.View == ViewOutline && st.shortcutsInMoreMenu() {
			rows++
			seps++
		}
		if !cb.ReadOnly && st.View == ViewOutline {
			rows++
			seps++
		}
		// MenuPadding*2 + rows + separators + 2 section labels + theme selector row + gaps + border.
		sectionLabelsH := 2 * (bui.MenuPx(theme.LineMeta) + bui.MenuPx(theme.Space6))
		themeRowH := bui.MenuPx(theme.HeightCompact)
		childCount := rows + seps + 3
		estH = bui.MenuPx(theme.MenuPadding)*2 + float32(rows)*rowH + float32(seps)*sepH +
			sectionLabelsH + themeRowH + float32(max(childCount-1, 0))*gap
		if glassShell {
			estH += theme.GlassBorderWidth * 2
		} else {
			estH += 2
		}
	}

	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID:        menuID,
		Spec:      spec,
		Width:     menuWidth,
		EstHeight: estH,
		OnClose:   closeMenu,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		panel.HandleInput(swallowScroll)
		panel.Children(func() {
			scr := bui.Scroll(c.Key("mm-exp-scroll-"+id), &st.ExportMenuScroll).
				FillWidth().MaxHeight(layout.InnerMaxHeight)
			containListScroll(scr, &st.ExportMenuScroll)
			scr.Children(func() {
				content := ui.Column(c.Key("mm-exp-content-" + id)).FillWidth().Gap(bui.MenuPx(theme.MenuGap))
				content.Children(func() {
					if st.moreMenu {
						st.renderMoreActions(c, content, moreItems)
						return
					}
					if st.View == ViewMap {
						back := icons.ChevronLeft
						goBack := func() {
							st.moreMenu = true
							st.ExportMenuScroll.Y = 0
							c.Invalidate()
						}
						row := bui.MenuRow(c, bui.MenuItemSpec{
							ID:         "mm-more-back-" + id,
							Icon:       &back,
							Label:      theme.Tr("更多操作", "More actions"),
							HoverScope: menuID,
							OnClick:    goBack,
						}, false)
						st.keepCanvasButtonFocus(c, row)
						if content.OverlayShortcut(0, ui.KeyLeft) {
							goBack()
						}
					}
					if st.View == ViewOutline && st.shortcutsInMoreMenu() {
						scIcon := icons.HelpCircle
						scRow := bui.MenuRow(c, bui.MenuItemSpec{
							ID:         "mm-exp-sc-" + id,
							Icon:       &scIcon,
							Label:      theme.Tr("快捷键速查", "Keyboard shortcuts"),
							Shortcut:   mmShortcutLabel("⌘⇧/", "Ctrl+Shift+/"),
							HoverScope: menuID,
							OnClick: func() {
								st.shortcutsFromBottom = false
								st.openShortcutsPopover()
								st.restoreFocusAfterPopover(c, cb)
								c.Invalidate()
							},
						}, false)
						st.keepCanvasButtonFocus(c, scRow)
						bui.MenuDivider(c, pal.MenuSeparator, bui.MenuPx(theme.MenuSeparatorMarginY))
					}
					// Background theme selector for raster/PDF exports.
					ui.Text(c, theme.Tr("导出背景", "Export background")).
						FontSize(bui.MenuPx(theme.FontMeta)).FontWeight(theme.WeightTitle).TextColor(pal.TextSecondary).
						Padding(bui.MenuPx(theme.Space4), bui.MenuPx(theme.Space10), bui.MenuPx(theme.Space2), bui.MenuPx(theme.Space10)).SingleLine()

					curTheme := st.ExportTheme
					if curTheme == "" {
						curTheme = ExportThemeAuto
					}
					themeRow := ui.Row(c.Key("mm-exp-theme-" + id)).FillWidth().PaddingX(bui.MenuPx(theme.Space4)).Gap(bui.MenuPx(theme.Space2))
					themeRow.Children(func() {
						opts := []struct {
							mode  ExportTheme
							label string
						}{
							{ExportThemeAuto, theme.Tr("跟随", "Auto")},
							{ExportThemeLight, theme.Tr("浅色", "Light")},
							{ExportThemeDark, theme.Tr("深色", "Dark")},
						}
						for _, o := range opts {
							active := curTheme == o.mode
							btn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key("mm-exp-th-"+id+"-"+string(o.mode))).
								Grow(1).Shrink(1).MinWidth(0).Height(bui.MenuPx(theme.HeightCompact)).
								Radius(bui.MenuPx(theme.RadiusSM)).Center().Cursor(ui.CursorPointer).Label(o.label))
							if glassShell {
								bui.GlassControlSurface(btn, btn.Hovered(), btn.Pressed(), active)
							} else if active {
								btn.Background(pal.Selected).Border(1, pal.SelectedBorder)
							} else if btn.Hovered() || btn.Pressed() {
								btn.Background(pal.MenuHover)
							}
							fg := pal.TextSecondary
							if active {
								fg = pal.Text
							}
							btn.Children(func() {
								ui.Text(c, o.label).FontSize(bui.MenuPx(theme.FontMeta)).FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
							})
							if btn.Clicked() {
								st.ExportTheme = o.mode
								st.focusCanvas(c, cb)
							}
						}
					})

					bui.MenuDivider(c, pal.MenuSeparator, bui.MenuPx(theme.MenuSeparatorMarginY))

					// Quick clipboard copy actions.
					renderClipRow := func(key string, icon icons.Icon, label string, onClick func()) {
						ic := icon
						row := bui.MenuRow(c, bui.MenuItemSpec{
							ID:         key,
							Icon:       &ic,
							Label:      label,
							HoverScope: menuID,
							OnClick: func() {
								if onClick != nil {
									onClick()
								}
								st.focusCanvas(c, cb)
							},
						}, false)
						st.keepCanvasButtonFocus(c, row)
					}

					renderClipRow("mm-exp-copy-png-"+id, icons.Image, theme.Tr("复制 PNG 图片", "Copy PNG Image"), func() {
						st.copyPNGToClipboard(c, cb)
					})
					renderClipRow("mm-exp-copy-md-"+id, icons.Copy, theme.Tr("复制 Markdown", "Copy Markdown"), func() {
						st.copyMarkdownToClipboard(c, cb)
					})

					bui.MenuDivider(c, pal.MenuSeparator, bui.MenuPx(theme.MenuSeparatorMarginY))

					ui.Text(c, theme.Tr("导出文件", "Export file")).
						FontSize(bui.MenuPx(theme.FontMeta)).FontWeight(theme.WeightTitle).TextColor(pal.TextSecondary).
						Padding(bui.MenuPx(theme.Space2), bui.MenuPx(theme.Space10), bui.MenuPx(theme.Space2), bui.MenuPx(theme.Space10)).SingleLine()

					renderFmtRow := func(label, ext string, format Format) {
						row := bui.MenuRow(c, bui.MenuItemSpec{
							ID:         "mm-exp-item-" + id + "-" + ext,
							Label:      label,
							Hint:       "." + ext,
							HoverScope: menuID,
							OnClick: func() {
								st.triggerExport(format, cb)
								st.focusCanvas(c, cb)
							},
						}, false)
						st.keepCanvasButtonFocus(c, row)
					}

					renderFmtRow("Markdown", "md", FormatMarkdown)
					renderFmtRow("OPML", "opml", FormatOPML)
					renderFmtRow("FreeMind", "mm", FormatFreeMind)
					renderFmtRow("XMind", "xmind", FormatXMind)

					bui.MenuDivider(c, pal.MenuSeparator, bui.MenuPx(theme.MenuSeparatorMarginY))

					renderFmtRow(theme.Tr("PNG 图片", "PNG Image"), "png", FormatPNG)
					renderFmtRow("PDF", "pdf", FormatPDF)

					if !cb.ReadOnly && st.View == ViewOutline {
						bui.MenuDivider(c, pal.MenuSeparator, bui.MenuPx(theme.MenuSeparatorMarginY))
						upIcon := icons.Upload
						impRow := bui.MenuRow(c, bui.MenuItemSpec{
							ID:         "mm-exp-imp-" + id,
							Icon:       &upIcon,
							Label:      theme.Tr("导入文件", "Import File"),
							HoverScope: menuID,
							OnClick: func() {
								st.triggerImport(cb)
								st.focusCanvas(c, cb)
							},
						}, false)
						st.keepCanvasButtonFocus(c, impRow)
					}
				})
			})
		})
	})
}

// --- Link-to-Note Popover (Anchored to Selected Node with Keyboard Navigation) ---

func (st *BlockState) renderLinkPopover(c *ui.Context, id string, cb Callbacks) {
	pal := theme.Ocean()
	closeLink := func() {
		st.LinkNodeID = 0
		st.LinkBrokenNotice = false
		st.LinkFocusPending = false
		st.LinkComposing = false
		st.LinkHandle.CancelFocus()
		st.focusCanvas(c, cb)
		c.Invalidate()
	}

	var targetNode *Node
	if st.Root != nil {
		targetNode = st.Root.FindByID(st.LinkNodeID)
	}
	if targetNode == nil {
		st.LinkNodeID = 0
		st.LinkBrokenNotice = false
		return
	}

	// Filter candidate notes upfront so Up/Down/Enter keyboard navigation and list rendering share exact items.
	var filtered []NoteCandidate
	if cb.OnListNotes != nil {
		notes := cb.OnListNotes()
		q := strings.ToLower(strings.TrimSpace(st.LinkDraft))
		for _, nc := range notes {
			disp := nc.DisplayPath
			if disp == "" {
				disp = nc.RelPath
			}
			if q != "" && !strings.Contains(strings.ToLower(nc.Title), q) &&
				!strings.Contains(strings.ToLower(nc.RelPath), q) &&
				!strings.Contains(strings.ToLower(disp), q) {
				continue
			}
			filtered = append(filtered, nc)
			if len(filtered) >= 30 {
				break
			}
		}
	}
	if st.LinkActiveIdx >= len(filtered) {
		st.LinkActiveIdx = len(filtered) - 1
	}
	if st.LinkActiveIdx < -1 {
		st.LinkActiveIdx = -1
	}

	// Every section is inset by linkGutter; the list alone spans the full panel
	// width so its scrollbar rides in that gutter instead of over the rows.
	const (
		linkCandidateRowH float32 = 44
		linkVisibleRows           = 4
		linkGutter                = theme.Space12
		linkFrameH                = 2*theme.Space12 + theme.HeightControl + theme.Space8 + theme.HeightCompact
	)
	glassShell := theme.GlassShellEnabled()
	frameH := linkFrameH
	if st.LinkBrokenNotice {
		frameH += 34 + theme.Space8
	}
	baseLinkListH := bui.MenuListHeight(min(len(filtered), linkVisibleRows), linkCandidateRowH)
	popW := bui.MenuPx(320)
	estH := frameH
	if len(filtered) > 0 {
		estH += baseLinkListH + theme.Space8
	}
	if glassShell {
		estH += theme.GlassBorderWidth * 2
	} else {
		estH += 2
	}

	var spec bui.PlacementSpec
	if st.View == ViewMap && st.canvasRect.W > 0 && st.canvasRect.H > 0 {
		scale := st.Camera.Scale
		if scale <= 0 {
			scale = 1
		}
		sx, sy := st.Camera.WorldToScreen(targetNode.X, targetNode.Y-targetNode.H/2)
		sw := max(targetNode.W*scale, 1)
		sh := max(targetNode.H*scale, 1)
		tx := clampFloat32(st.canvasRect.X+sx, st.canvasRect.X, st.canvasRect.X+st.canvasRect.W)
		ty := clampFloat32(st.canvasRect.Y+sy, st.canvasRect.Y, st.canvasRect.Y+st.canvasRect.H)
		trigger := ui.Rect{
			X: tx,
			Y: ty,
			W: min(sw, max(st.canvasRect.X+st.canvasRect.W-tx, 1)),
			H: min(sh, max(st.canvasRect.Y+st.canvasRect.H-ty, 1)),
		}
		spec = bui.PlaceBelow(trigger)
	} else {
		spec = bui.PlaceBelow(st.headerMenuFallbackAnchor(c)).InCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	}

	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID:         "mm-link-pop-" + id,
		Spec:       spec,
		Width:      popW,
		EstHeight:  estH,
		NoPadding:  true,
		Role:       ui.RoleDialog,
		DisableEsc: st.LinkComposing,
		OnClose:    closeLink,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		panel.Padding(theme.Space12, 0).Gap(theme.Space8).Clip().Bind(&st.LinkPanelHandle)
		// The wheel stays inside the popover instead of scrolling the note behind;
		// the candidate list below moves itself.
		panel.HandleInput(swallowScroll)
		linkListH := baseLinkListH
		if maxList := layout.MaxHeight - frameH - theme.Space8 - 2; maxList > 0 {
			linkListH = min(linkListH, max(linkCandidateRowH, maxList))
		}

		panel.Children(func() {
		if st.LinkBrokenNotice {
			warn := ui.Row(c.Key("mm-link-warn-"+id)).MarginX(linkGutter).Padding(theme.Space6, theme.Space8).
				Radius(theme.RadiusSM).Background(pal.WarningSurface).Border(1, pal.Warning.Alpha(0.45))
			warn.Children(func() {
				ui.Text(c, theme.Tr("目标笔记不存在或已移动，请重新选择或移除链接", "Target note missing or moved; pick a new target or remove link")).
					FontSize(theme.FontMeta).TextColor(pal.Warning)
			})
		}

		prevDraft := st.LinkDraft
		// Same inset as the candidate rows, so the typed text and their icons share one left edge.
		linkPadX := theme.Space10
		well, inp := bui.InputWell(c, "mm-link-well-"+id, linkPadX, linkPadX, func() ui.Element {
			return ui.TextInputBase(c.Key("mm-link-in-"+id), &st.LinkDraft).
				FontSize(theme.FontSmall).TextColor(pal.Text).
				Placeholder(theme.Tr("链接到笔记，或输入 https://…", "Link to a note, or type https://…")).
				PlaceholderColor(pal.Placeholder).CaretColor(pal.Accent).
				Bind(&st.LinkHandle).OnTextKey(bui.TakeHostChord)
		})
		well.MarginX(linkGutter).Height(theme.HeightControl).Radius(theme.RadiusMD)
		bui.StyleInputFrame(well, inp, theme.RadiusPill)
		bui.InputEditMenu(inp)
		if st.LinkFocusPending {
			st.LinkFocusPending = false
			inp.Focus(ui.FocusOptions{PreventScroll: true})
			st.LinkHandle.Focus(c)
		}
		liveLinkComposing := inp.Composing()
		st.LinkComposing = liveLinkComposing
		inp.ObserveInput(func(ev ui.InputEvent) {
			switch ev.Kind {
			case ui.InputCompose:
				liveLinkComposing = ev.Text != ""
				st.LinkComposing = liveLinkComposing
			case ui.InputText, ui.InputCommand:
				liveLinkComposing = false
				st.LinkComposing = false
			}
		})
		inp.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown || ev.Key == ui.KeyUnknown || liveLinkComposing || st.LinkComposing {
				return false
			}
			switch ev.Key {
			case ui.KeyTab:
				if ev.Mods == 0 || ev.Mods == ui.Shift {
					return true
				}
			case ui.KeyDown:
				if ev.Mods == 0 && len(filtered) > 0 {
					st.LinkActiveIdx = (st.LinkActiveIdx + 1) % len(filtered)
					st.LinkRevealPending = true
					return true
				}
			case ui.KeyUp:
				if ev.Mods == 0 && len(filtered) > 0 {
					if st.LinkActiveIdx <= 0 {
						st.LinkActiveIdx = len(filtered) - 1
					} else {
						st.LinkActiveIdx--
					}
					st.LinkRevealPending = true
					return true
				}
			case ui.KeyEnter:
				if ev.Mods == 0 {
					if st.LinkActiveIdx >= 0 && st.LinkActiveIdx < len(filtered) {
						st.applyLink(filtered[st.LinkActiveIdx].RelPath, cb)
					} else {
						st.applyLink(st.LinkDraft, cb)
					}
					st.focusCanvas(c, cb)
					return true
				}
			case ui.KeyEscape:
				if ev.Mods == 0 {
					closeLink()
					return true
				}
			}
			return false
		})
		if st.LinkDraft != prevDraft {
			st.LinkActiveIdx = -1
			st.LinkListScroll.Y = 0
		}

		// Scrollable candidate list with relative directory path.
		if len(filtered) > 0 {
			list := bui.VirtualMenuList(c, bui.VirtualMenuListOptions{
				ID:           "mm-link-list-" + id,
				Scroll:       &st.LinkListScroll,
				Count:        len(filtered),
				RowHeight:    linkCandidateRowH,
				Height:       linkListH,
				Cursor:       st.LinkActiveIdx,
				RevealCursor: &st.LinkRevealPending,
				Row: func(idx int) {
					cand := filtered[idx]
					isActive := st.LinkActiveIdx == idx
					row := ui.ButtonBase(c.Key("mm-link-note-" + id + "-" + cand.RelPath)).
						FillWidth().Height(linkCandidateRowH).Shrink(0).PaddingX(theme.Space10).Radius(theme.RadiusSM).
						AlignItems(ui.Center).Justify(ui.Start).Gap(theme.Space10).Cursor(ui.CursorPointer).Label(cand.Title)
					rowHot := row.Hovered() || row.Pressed()
					type mindmapLinkPickerSelectionMatch struct{ id string }
					slide := isActive && glassShell && bui.SlidesSelection(c)
					if glassShell {
						// A sliding capsule, drawn as the row's first child, is the selection surface.
						bui.GlassListRowSurface(row, isActive && !slide, !isActive && rowHot)
					} else if isActive {
						row.Background(pal.SelectionBG)
					} else if rowHot {
						row.Background(pal.MenuHover)
					}
					row.Children(func() {
						icCol := pal.TextSecondary
						if isActive {
							icCol = pal.Accent
						} else if rowHot {
							icCol = pal.Text
						}
						icons.DrawAnimated(c, icons.Note, theme.IconRow, pal.DuoIconColors(icCol), isActive || rowHot)
						infoCol := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(theme.Space2)
						infoCol.Children(func() {
							titleCol := pal.Text
							if isActive && !glassShell {
								titleCol = pal.SelectionFG
							}
							bui.FadeText(c, cand.Title).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
								TextColor(titleCol)
							dispPath := cand.DisplayPath
							if dispPath == "" {
								dispPath = cand.RelPath
							}
							dir := filepath.ToSlash(filepath.Dir(dispPath))
							pathLabel := dispPath
							if dir != "." && dir != "" {
								pathLabel = dir + "/"
							}
							ui.Text(c, pathLabel).FontSize(theme.FontMeta).TextColor(pal.TextSecondary).
								SingleLine().Ellipsis("…").TruncateMiddle()
						})
						if slide {
							bui.SlidingSelectionPill(c, mindmapLinkPickerSelectionMatch{id: id})
						}
					})
					if row.Clicked() {
						st.applyLink(cand.RelPath, cb)
						st.focusCanvas(c, cb)
					}
				},
			})
			sb := bui.StandardScrollbarStyle(pal)
			sb.TrackWidth, sb.ThumbWidth, sb.Square, sb.Flush = linkGutter, 3, false, false
			list.PaddingX(linkGutter).ScrollbarStyle(sb)
			containListScroll(list, &st.LinkListScroll)
		}

		// Footer action bar: [Remove] [Open] ... [Cancel] [Apply]
		btnRow := ui.Row(c.Key("mm-link-btns-" + id)).MarginX(linkGutter).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space6)
		btnRow.Children(func() {
			leftBtns := ui.Row(c.Key("mm-link-lbtns-" + id)).AlignItems(ui.Center).Gap(theme.Space4).Shrink(0)
			leftBtns.Children(func() {
				if strings.TrimSpace(targetNode.Link) != "" {
					remBtn := ui.ButtonBase(c.Key("mm-link-rem-" + id)).Height(theme.HeightCompact).PaddingX(theme.Space8).
						Radius(theme.RadiusMD).Center().Cursor(ui.CursorPointer).
						Label(theme.Tr("移除", "Remove"))
					if remBtn.Hovered() || remBtn.Pressed() {
						remBtn.Background(pal.DangerSurface)
					}
					remBtn.Children(func() {
						ui.Text(c, theme.Tr("移除", "Remove")).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
							TextColor(pal.MenuDangerFG).SingleLine()
					})
					if remBtn.Clicked() {
						st.applyLink("", cb)
						st.focusCanvas(c, cb)
					}
				}
				draftTrim := strings.TrimSpace(st.LinkDraft)
				if draftTrim != "" && st.resolveLinkStatusCached(c.Now(), draftTrim, cb) != LinkStatusBroken {
					openBtn := ui.ButtonBase(c.Key("mm-link-open-"+id)).Height(theme.HeightCompact).PaddingX(theme.Space8).
						Radius(theme.RadiusMD).Border(1, pal.BtnBorder).Background(pal.Paper).Center().Cursor(ui.CursorPointer).
						Label(theme.Tr("打开", "Open"))
					if glassShell {
						bui.GlassControlSurface(openBtn, openBtn.Hovered(), openBtn.Pressed(), false)
					} else if openBtn.Hovered() || openBtn.Pressed() {
						openBtn.Background(pal.Hover)
					}
					openBtn.Children(func() {
						ui.Text(c, theme.Tr("打开", "Open")).FontSize(theme.FontSmall).TextColor(pal.Accent).SingleLine()
					})
					if openBtn.Clicked() {
						st.applyLink(draftTrim, cb)
						st.openNodeLink(c.Now(), targetNode, cb)
					}
				}
			})

			rightBtns := ui.Row(c.Key("mm-link-rbtns-" + id)).AlignItems(ui.Center).Gap(theme.Space6).Shrink(0)
			rightBtns.Children(func() {
				cancel := ui.ButtonBase(c.Key("mm-link-cancel-"+id)).Height(theme.HeightCompact).PaddingX(theme.Space10).
					Radius(theme.RadiusMD).Border(1, pal.BtnBorder).Background(pal.Paper).Center().Cursor(ui.CursorPointer).
					Label(theme.Tr("取消", "Cancel"))
				if glassShell {
					bui.GlassControlSurface(cancel, cancel.Hovered(), cancel.Pressed(), false)
				} else if cancel.Hovered() || cancel.Pressed() {
					cancel.Background(pal.Hover)
				}
				cancel.Children(func() {
					ui.Text(c, theme.Tr("取消", "Cancel")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
				})
				if cancel.Clicked() {
					closeLink()
				}

				okBtn := ui.ButtonBase(c.Key("mm-link-ok-" + id)).Height(theme.HeightCompact).PaddingX(theme.Space12).
					Radius(theme.RadiusMD).Background(pal.Accent).Center().Cursor(ui.CursorPointer).
					Label(theme.Tr("确定", "Apply"))
				if okBtn.Hovered() {
					okBtn.Background(pal.AccentHover)
				}
				okBtn.Children(func() {
					ui.Text(c, theme.Tr("确定", "Apply")).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Paper).SingleLine()
				})
					if okBtn.Clicked() {
						if st.LinkActiveIdx >= 0 && st.LinkActiveIdx < len(filtered) {
							st.applyLink(filtered[st.LinkActiveIdx].RelPath, cb)
						} else {
							st.applyLink(st.LinkDraft, cb)
						}
						st.focusCanvas(c, cb)
					}
				})
			})
		})
	})
}

// --- Grouped Shortcut Cheat-Sheet Popover ---

func (st *BlockState) isShortcutsSeen() bool {
	if st.shortcutsSeenLocal {
		return true
	}
	return st.lastCfgSet && st.lastCfg.ShortcutsSeen
}

func (st *BlockState) markShortcutsSeen(cb Callbacks) {
	if st.isShortcutsSeen() {
		return
	}
	st.shortcutsSeenLocal = true
	if st.lastCfgSet {
		st.lastCfg.ShortcutsSeen = true
	}
	if cb.OnShortcutsSeen != nil {
		cb.OnShortcutsSeen()
	}
}

func (st *BlockState) openShortcutsPopover() {
	st.ShortcutsOpen = true
	st.ShortcutsScroll.Y = 0
	st.ExportMenuOpen = false
	st.LinkNodeID = 0
	st.ImportResult = nil
}

func (st *BlockState) shortcutsInMoreMenu() bool {
	return st.View != ViewSource && (st.View == ViewMap || !st.effectiveCfg().ShowHints) && st.isShortcutsSeen()
}

func (st *BlockState) renderShortcutsPopover(c *ui.Context, id string, cb Callbacks) {
	pal := theme.Ocean()
	closeShortcuts := func() {
		st.ShortcutsOpen = false
		if st.shortcutsPendingSeen {
			st.shortcutsPendingSeen = false
			st.markShortcutsSeen(cb)
		}
		st.restoreFocusAfterPopover(c, cb)
		c.Invalidate()
	}

	k := mmShortcutLabel
	type scEntry struct {
		keys  []string
		label string
	}
	type scGroup struct {
		title string
		items []scEntry
	}
	groups := []scGroup{
		{
			title: theme.Tr("建树与结构", "Tree & Structure"),
			items: []scEntry{
				{[]string{k("Tab", "Tab / Ins")}, theme.Tr("添加子节点", "Add child")},
				{[]string{k("↵", "Enter")}, theme.Tr("下方同级节点", "Add sibling below")},
				{[]string{k("⇧↵", "Shift+Enter")}, theme.Tr("上方同级节点", "Add sibling above")},
				{[]string{k("⇧Tab", "Shift+Tab")}, theme.Tr("插入父节点", "Insert parent")},
				{[]string{k("⇧⌫", "Shift+Del")}, theme.Tr("仅删节点（保留子级）", "Delete node, keep children")},
				{[]string{k("⌥↑↓", "Alt+↑↓")}, theme.Tr("同级上下移动", "Move sibling up / down")},
				{[]string{k("⌥←→", "Alt+←→")}, theme.Tr("升级 / 降级节点", "Promote / demote")},
			},
		},
		{
			title: theme.Tr("折叠、任务与链接", "Fold, Tasks & Links"),
			items: []scEntry{
				{[]string{theme.Tr("空格", "Space"), k("⌘.", "Ctrl+.")}, theme.Tr("折叠 / 展开分支", "Fold / unfold branch")},
				{[]string{k("⌘⇧.", "Ctrl+Shift+.")}, theme.Tr("全部折叠 / 展开", "Fold / unfold all")},
				{[]string{k("⌘⌥T", "Ctrl+Alt+T")}, theme.Tr("设为 / 取消任务", "Toggle task")},
				{[]string{k("⌘↵", "Ctrl+Enter")}, theme.Tr("切换任务完成", "Toggle task done")},
				{[]string{k("⌘L", "Ctrl+L")}, theme.Tr("编辑节点链接", "Edit link")},
				{[]string{k("⌥↵", "Alt+Enter")}, theme.Tr("打开节点链接", "Open link")},
			},
		},
		{
			title: theme.Tr("选中与视图", "Selection & Views"),
			items: []scEntry{
				{[]string{k("⌘⇧A", "Ctrl+Shift+A")}, theme.Tr("选中同级节点", "Select siblings")},
				{[]string{k("⌘⌥A", "Ctrl+Alt+A")}, theme.Tr("选中当前分支", "Select subtree")},
				{[]string{k("⌘1/2/3", "Ctrl+1/2/3")}, theme.Tr("切换导图 / 大纲 / 源码", "Map / Outline / Source")},
				{[]string{k("⌘⇧L", "Ctrl+Shift+L")}, theme.Tr("切换左右 / 平衡布局", "Toggle layout")},
				{[]string{k("⌘⇧↵", "Ctrl+Shift+Enter")}, theme.Tr("进入 / 退出全屏", "Toggle fullscreen")},
				{[]string{k("⌘0", "Ctrl+0")}, theme.Tr("适配画布", "Fit to view")},
			},
		},
		{
			title: theme.Tr("大纲", "Outline"),
			items: []scEntry{
				{[]string{k("⇧↑↓", "Shift+↑↓")}, theme.Tr("多行选中批量操作", "Multi-select rows")},
				{[]string{theme.Tr("拖圆点", "Drag dot")}, theme.Tr("调整顺序或右拖成子项", "Reorder or drag right to nest")},
				{[]string{theme.Tr("点圆点", "Click dot")}, theme.Tr("聚焦此分支（Esc 返回）", "Zoom into branch (Esc back)")},
			},
		},
	}

	glassShell := theme.GlassShellEnabled()
	panelWidth := bui.MenuPx(320)
	capH := bui.MenuPx(380)
	const padX = theme.Space12
	padY := theme.Space12
	if glassShell {
		padY = theme.Space10
	}
	var spec bui.PlacementSpec
	if st.shortcutsFromBottom && st.View == ViewOutline && st.effectiveCfg().ShowHints && st.shortcutsAnchor.W > 0 && st.shortcutsAnchor.H > 0 {
		spec = bui.PlaceAbove(st.shortcutsAnchor).InGlassCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	} else {
		anchor := st.headerMenuFallbackAnchor(c)
		if !st.isShortcutsSeen() && st.shortcutsAnchor.W > 0 && st.shortcutsAnchor.H > 0 {
			anchor = st.shortcutsAnchor
		}
		spec = bui.PlaceBelow(anchor).InCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	}

	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID:           "mm-sc-pop-" + id,
		Spec:         spec,
		Width:        panelWidth,
		EstHeight:    capH,
		MaxHeightCap: capH,
		NoPadding:    true,
		Role:         ui.RoleDialog,
		OnClose:      closeShortcuts,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		panel.Padding(padY, 0).Gap(theme.Space8)
		panel.HandleInput(swallowScroll)
		scrollMaxH := max(layout.MaxHeight-padY*2-(theme.HeightMicro+theme.Space2)-theme.Space8-2, 80)
		panel.Children(func() {
			hdr := ui.Row(c.Key("mm-sc-pop-hdr-" + id)).FillWidth().PaddingX(padX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Shrink(0)
			hdr.Children(func() {
				ui.Text(c, theme.Tr("快捷键速查", "Keyboard Shortcuts")).
					FontSize(theme.FontSmall).FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine()
				hdrRight := ui.Row(c.Key("mm-sc-pop-hdr-r-" + id)).AlignItems(ui.Center).Gap(theme.Space4).Shrink(0)
				hdrRight.Children(func() {
					tutLink := ui.ButtonBase(c.Key("mm-sc-tut-" + id)).
						Height(theme.HeightMicro + theme.Space2).PaddingX(theme.Space6).Radius(theme.RadiusSM).
						AlignItems(ui.Center).Gap(theme.Space4).Cursor(ui.CursorPointer).Shrink(0).
						Label(theme.Tr("动画教程", "Guide")).KeepFocus()
					tutHot := tutLink.Hovered() || tutLink.Pressed()
					tutFG := pal.Accent
					if glassShell {
						bui.GlassControlSurface(tutLink, tutLink.Hovered(), tutLink.Pressed(), false)
					} else if tutHot {
						tutLink.Background(pal.SelectionBG)
					}
					tutLink.Children(func() {
						icons.DrawAnimated(c, icons.Video, theme.IconMicro, pal.MonoIconColors(tutFG), tutHot)
						ui.Text(c, theme.Tr("动画教程", "Guide")).
							FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(tutFG).SingleLine()
					})
					if tutLink.Clicked() {
						st.OpenTutorial(false)
						c.Invalidate()
					}

					closeBtn := st.keepCanvasButtonFocus(c, bui.IconButton(c, icons.Close, bui.IconButtonOptions{
						ID:       "mm-sc-close-" + id,
						Label:    theme.Tr("关闭", "Close"),
						Size:     theme.HeightMicro + theme.Space2,
						IconSize: theme.IconMicro,
						Radius:   theme.RadiusSM,
					}))
					if closeBtn.Clicked() {
						closeShortcuts()
					}
				})
			})

			scr := bui.Scroll(c.Key("mm-sc-scroll-"+id), &st.ShortcutsScroll).FillWidth().MaxHeight(scrollMaxH)
			sb := bui.StandardScrollbarStyle(pal)
			sb.TrackWidth, sb.ThumbWidth, sb.Radius, sb.Square, sb.Flush = padX, 3, 1.5, false, false
			if glassShell && theme.GlassUsesOpaqueSurface(c.Preferences()) {
				sb.ThumbWidth = theme.Space4
				sb.Radius = theme.Space2
				sb.Thumb = pal.TextSecondary
				sb.Hover = pal.Text
				sb.Active = pal.Text
			} else {
				sb.Thumb = pal.ScrollThumb
				sb.Hover = pal.ScrollThumbHover
				sb.Active = pal.TextSecondary.Alpha(0.75)
			}
			scr.ScrollbarStyle(sb)
			bui.ScrollEdgeFade(scr, &st.ShortcutsScroll, 0)
			containListScroll(scr, &st.ShortcutsScroll)
			scr.Children(func() {
				list := ui.Column(c).FillWidth().Gap(theme.Space12).Padding(theme.Space2, padX, theme.Space4, padX)
				list.Children(func() {
					for _, g := range groups {
						grp := ui.Column(c).FillWidth().Gap(theme.Space6)
						grp.Children(func() {
							ui.Text(c, g.title).FontSize(theme.FontMeta).FontWeight(theme.WeightTitle).
								TextColor(pal.TextSecondary).SingleLine()
							for _, it := range g.items {
								row := ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space8)
								row.Children(func() {
									ui.Text(c, it.label).FontSize(theme.FontSmall).TextColor(pal.Text).
										Grow(1).Shrink(1).MinWidth(0).FixedLineHeight(theme.LineSmall)
									keysRow := ui.Row(c).AlignItems(ui.Center).Gap(theme.Space2).Shrink(0)
									keysRow.Children(func() {
										for _, kk := range it.keys {
											bui.Keycap(c, kk)
										}
									})
								})
							}
						})
					}
				})
			})
		})
	})
}

// --- Import Result Card (with one-click Undo Import) ---

func (st *BlockState) renderImportResultCard(c *ui.Context, id string, topInset float32, cb Callbacks) {
	rep := st.ImportResult
	if rep == nil {
		return
	}
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	inset := theme.Space12
	if glassShell {
		inset = theme.GlassShellPad
	}
	card := ui.Column(c.Key("mm-imp-res-"+id)).Absolute().Top(topInset+inset).Right(inset).
		Width(232).Padding(theme.Space12, theme.Space16).Gap(theme.Space4).
		TransformOrigin(1, 0).Transition(bui.PopoverSpringTransition())
	bui.FloatingSurface(card, bui.FloatingPopover)
	if card.OverlayShortcut(0, ui.KeyEscape) {
		st.ImportResult = nil
		st.ImportUndoBefore = ""
		st.ImportUndoAfter = ""
		st.restoreFocusAfterPopover(c, cb)
		return
	}
	card.Children(func() {
		name := filepath.Base(rep.FileName)
		if name == "" || name == "." {
			name = "mindmap"
		}
		bui.FadeText(c, theme.Tr("已导入 ", "Imported ")+name).
			FontSize(theme.FontSmall).FontWeight(theme.WeightTitle).TextColor(pal.Text).
			Margin(0, 0, theme.Space4, 0)

		renderStatRow := func(label, val string, dropped bool) {
			row := ui.Row(c).FillWidth().Height(theme.HeightCompact).AlignItems(ui.Center).Justify(ui.SpaceBetween)
			row.Children(func() {
				lblCol := pal.Text
				if dropped {
					lblCol = pal.TextSecondary
				}
				t := ui.Text(c, label).FontSize(theme.FontSmall).TextColor(lblCol).SingleLine()
				if dropped {
					t.Strikethrough()
				}
				ui.Text(c, val).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			})
		}

		renderStatRow(theme.Tr("节点", "Nodes"), fmt.Sprintf("%d", rep.Nodes), false)
		if rep.Tasks > 0 {
			renderStatRow(theme.Tr("任务", "Tasks"), fmt.Sprintf("%d", rep.Tasks), false)
		}
		if rep.Links > 0 {
			renderStatRow(theme.Tr("链接", "Links"), fmt.Sprintf("%d", rep.Links), false)
		}

		droppedFmt := func(n int) string {
			return fmt.Sprintf("%d %s", n, theme.Tr("未导入", "skipped"))
		}
		if rep.Relationships > 0 {
			renderStatRow(theme.Tr("关联线", "Relationships"), droppedFmt(rep.Relationships), true)
		}
		if rep.Summaries > 0 {
			renderStatRow(theme.Tr("概要", "Summaries"), droppedFmt(rep.Summaries), true)
		}
		if rep.Boundaries > 0 {
			renderStatRow(theme.Tr("外框", "Boundaries"), droppedFmt(rep.Boundaries), true)
		}
		if rep.Notes > 0 {
			renderStatRow(theme.Tr("备注", "Notes"), droppedFmt(rep.Notes), true)
		}
		if rep.Callouts > 0 {
			renderStatRow(theme.Tr("标注", "Callouts"), droppedFmt(rep.Callouts), true)
		}
		if rep.Images > 0 {
			renderStatRow(theme.Tr("图片", "Images"), droppedFmt(rep.Images), true)
		}
		if rep.ExtraSheets > 0 {
			renderStatRow(theme.Tr("其余画布", "Extra Sheets"), droppedFmt(rep.ExtraSheets), true)
		}

		btnRow := ui.Row(c.Key("mm-imp-btns-"+id)).FillWidth().Margin(theme.Space6, 0, 0, 0).Gap(theme.Space6)
		btnRow.Children(func() {
			if st.canUndoImport(cb) {
				undoBtn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key("mm-imp-undo-"+id)).Grow(1).Shrink(1).MinWidth(0).Height(theme.HeightCompact).
					Radius(theme.RadiusMD).Border(1, pal.BtnBorder).Background(pal.Paper).Center().Cursor(ui.CursorPointer).
					Label(theme.Tr("撤销导入", "Undo Import")))
				if glassShell {
					bui.GlassControlSurface(undoBtn, undoBtn.Hovered(), undoBtn.Pressed(), false)
				} else if undoBtn.Hovered() || undoBtn.Pressed() {
					undoBtn.Background(pal.Hover)
				}
				undoBtn.Children(func() {
					ui.Text(c, theme.Tr("撤销导入", "Undo Import")).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
						TextColor(pal.TextSecondary).SingleLine()
				})
				if undoBtn.Clicked() {
					st.opUndoImport(cb)
					st.focusCanvas(c, cb)
					c.Invalidate()
				}
			}

			okBtn := st.keepCanvasButtonFocus(c, ui.ButtonBase(c.Key("mm-imp-ok-"+id)).Grow(1).Shrink(1).MinWidth(0).Height(theme.HeightCompact).
				Radius(theme.RadiusMD).Border(1, pal.BtnBorder).Background(pal.Paper).Center().Cursor(ui.CursorPointer).
				Label(theme.Tr("知道了", "Got it")))
			if glassShell {
				bui.GlassControlSurface(okBtn, okBtn.Hovered(), okBtn.Pressed(), false)
			} else if okBtn.Hovered() || okBtn.Pressed() {
				okBtn.Background(pal.Hover)
			}
			okBtn.Children(func() {
				ui.Text(c, theme.Tr("知道了", "Got it")).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
					TextColor(pal.Text).SingleLine()
			})
			if okBtn.Clicked() {
				st.ImportResult = nil
				st.ImportUndoBefore = ""
				st.ImportUndoAfter = ""
				st.focusCanvas(c, cb)
			}
		})
	})
}

// Let plain vertical input bubble to the note. With mixed deltas MyGo would
// move the horizontal strip first and discard the vertical component.
func (st *BlockState) stripScroll(state *ui.ScrollState, cb Callbacks) func(ui.InputEvent) bool {
	return func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll || ev.DY == 0 || math.Abs(float64(ev.DY)) < math.Abs(float64(ev.DX)) || ev.Mods&ui.Shift != 0 {
			return false
		}
		if !st.Fullscreen {
			return ev.DX != 0 && cb.OnDocumentScroll != nil && cb.OnDocumentScroll(ev)
		}
		state.X = clampFloat32(state.X+ev.DY, 0, state.MaxX)
		return true
	}
}

func (st *BlockState) renderHintBar(c *ui.Context, id string, cb Callbacks) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	bar := ui.Row(c.Key("mm-hint-bar-" + id)).FillWidth().Height(theme.HeightControl).Shrink(0).AlignItems(ui.Center).Clip()
	if glassShell {
		bui.GlassCapsuleSurface(bar).Width(ui.Auto).AlignSelf(ui.Stretch).
			Margin(theme.Space4, theme.GlassShellPad, theme.GlassShellPad, theme.GlassShellPad).PaddingX(theme.Space4)
	} else {
		bar.Background(pal.HintBand)
	}

	handleHintInput := st.stripScroll(&st.HintScroll, cb)
	if st.Fullscreen {
		bar.HandleInput(handleHintInput)
	}

	bar.Children(func() {
		strip := ui.ScrollHorizontal(c.Key("mm-hint-scroll-" + id)).
			Grow(1).Shrink(1).MinWidth(0).FillHeight().
			AlignItems(ui.Center).PaddingX(theme.Space10).Gap(theme.Space10).
			Scrollbars(false).TrackScroll(&st.HintScroll)
		// Only the scrolling hint strip hands focus back to the canvas on click;
		// the pinned Shortcuts button must still receive its own pointer events.
		strip.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 && st.View == ViewMap && st.EditingID == 0 && st.LinkNodeID == 0 {
				st.focusCanvas(c, cb)
				return true
			}
			return handleHintInput(ev)
		})
		if glassShell && !theme.GlassUsesOpaqueSurface(c.Preferences()) {
			maskHorizontalScrollEdge(strip, &st.HintScroll, pal.Text)
		}
		strip.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if glassShell || st.HintScroll.MaxX <= 1 {
				return
			}
			fadeAlphas := [3]float32{0.92, 0.58, 0.25}
			const bandW float32 = 7
			if st.HintScroll.X > 1 {
				for i, a := range fadeAlphas {
					p.Fill(ui.Rect{X: r.X + float32(i)*bandW, Y: r.Y + 1, W: bandW, H: r.H - 1}, pal.HintBand.Alpha(a), 0)
				}
			}
			if st.HintScroll.X < st.HintScroll.MaxX-1 {
				for i, a := range fadeAlphas {
					x := r.X + r.W - float32(i+1)*bandW
					p.Fill(ui.Rect{X: x, Y: r.Y + 1, W: bandW, H: r.H - 1}, pal.HintBand.Alpha(a), 0)
				}
			}
		})
		strip.Children(func() {
			type hintItem struct {
				keys      []string
				dotKey    bool
				label     string
				highlight bool
				divider   bool
			}
			k := mmShortcutLabel
			var items []hintItem
			switch {
			case st.View == ViewOutline:
				items = []hintItem{
					{keys: []string{k("↵", "Enter")}, label: theme.Tr("新行", "New")},
					{keys: []string{k("⇧↵", "Shift+Enter"), k("⌥↵", "Alt+Enter")}, label: theme.Tr("换行", "Break")},
					{keys: []string{"Tab", k("⇧Tab", "Shift+Tab")}, label: theme.Tr("缩进", "Indent")},
					{keys: []string{k("⌥↑↓", "Alt+↑↓")}, label: theme.Tr("移动", "Move")},
					{keys: []string{k("⌘↵", "Ctrl+Enter")}, label: theme.Tr("待办", "Todo")},
					{keys: []string{k("⌘.", "Ctrl+.")}, label: theme.Tr("折叠", "Fold")},
					{keys: []string{k("⌘D", "Ctrl+D")}, label: theme.Tr("副本", "Dup")},
					{keys: []string{k("⌘L", "Ctrl+L")}, label: theme.Tr("链接", "Link")},
				}
				if st.OutlineZoomID != 0 {
					items = append(items, hintItem{keys: []string{"Esc"}, label: theme.Tr("返回上级", "Zoom out")})
				} else {
					items = append(items, hintItem{dotKey: true, label: theme.Tr("点圆点聚焦", "Click dot to zoom")})
				}
			case st.EditingID != 0:
				items = []hintItem{
					{keys: []string{k("⇧↵", "Shift+Enter")}, label: theme.Tr("换行", "Newline"), highlight: true, divider: true},
					{keys: []string{"Tab"}, label: theme.Tr("子节点", "Child")},
					{keys: []string{k("↵", "Enter")}, label: theme.Tr("完成", "Done")},
				}
			default:
				items = []hintItem{
					{keys: []string{theme.Tr("右键拖动", "Right-drag")}, label: theme.Tr("平移画布", "Pan canvas"), highlight: true, divider: true},
				}
				if !cb.ReadOnly {
					items = append(items,
						hintItem{keys: []string{"Tab"}, label: theme.Tr("子节点", "Child")},
						hintItem{keys: []string{k("⌥↑↓←→", "Alt+↑↓←→")}, label: theme.Tr("移动", "Move")},
					)
				}
				items = append(items,
					hintItem{keys: []string{theme.Tr("空格", "Space")}, label: theme.Tr("折叠", "Fold")},
				)
			}
			for i, it := range items {
				itemRow := ui.Row(c.Key(fmt.Sprintf("mm-hint-%d", i))).AlignItems(ui.Center).Gap(theme.Space4).Shrink(0)
				itemRow.Children(func() {
					if it.dotKey {
						dotKey := ui.Row(c.Key("hint-dot")).Size(theme.KeycapHeight, theme.KeycapHeight).
							Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
						if theme.GlassShellEnabled() {
							g := pal.Glass(false)
							bg := g.SegmentTrackBG
							border := g.ControlBorder
							bw := theme.GlassBorderWidth
							if theme.GlassUsesOpaqueSurface(c.Preferences()) {
								bg = bg.Over(pal.Card)
								bg.A = 255
								border = pal.GlassOutlineOn(bg)
								bw = theme.GlassAccessibleBorderWidth
							}
							dotKey.Radius(theme.RadiusSM).Background(bg).Border(bw, border)
						} else {
							dotKey.Radius(theme.RadiusXS).Background(pal.Shell)
						}
						dotKey.Children(func() {
							ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(pal.Accent)
						})
					}
					for ki, key := range it.keys {
						if it.highlight {
							bui.KeycapWithOptions(c.Key(fmt.Sprintf("hint-k-%d", ki)), key, bui.KeycapOptions{Accent: true})
						} else {
							bui.Keycap(c.Key(fmt.Sprintf("hint-k-%d", ki)), key)
						}
					}
					lblCol := pal.TextSecondary
					lblWeight := theme.WeightRegular
					if it.highlight {
						lblCol = pal.Text
						lblWeight = theme.WeightControl
					}
					ui.Text(c.Key("hint-lbl"), it.label).FontSize(theme.FontMeta).FontWeight(lblWeight).
						TextColor(lblCol).SingleLine().Shrink(0)
				})
				if it.divider && i < len(items)-1 {
					ui.Box(c.Key(fmt.Sprintf("mm-hint-div-%d", i))).Size(1, theme.Space12).Background(pal.Hairline).Shrink(0)
				}
			}
		})

		// Pinned right-side Tutorial & Shortcuts buttons. 教程按钮只在未看过时露出，看过后永久收进快捷键面板。
		unseen := st.lastCfgSet && !st.lastCfg.TutorialSeen
		if unseen || st.TutorialOpen {
			ui.Box(c).Size(1, theme.Space12).Background(pal.Hairline).Shrink(0)
			tutBtn := ui.ButtonBase(c.Key("mm-tut-btn-"+id)).
				Height(theme.HeightCompact).PaddingX(theme.Space10).Margin(0, theme.Space4, 0, theme.Space4).
				Radius(theme.RadiusMD).AlignItems(ui.Center).Gap(theme.Space4).
				Cursor(ui.CursorPointer).Shrink(0).Label(theme.Tr("教程", "Guide")).KeepFocus()
			bui.Tooltip(c, tutBtn, theme.Tr("观看快捷键动画教程", "Watch animated shortcut guide"))
			tutHot := tutBtn.Hovered() || tutBtn.Pressed()
			tutFG := pal.TextSecondary
			tutBG := ui.Transparent
			tutBD := ui.Transparent
			if st.TutorialOpen {
				tutBG = pal.Accent
				tutFG = pal.Paper
				tutBD = pal.Accent
			} else if unseen {
				tutBG = pal.SelectionBG
				tutFG = pal.Accent
				tutBD = pal.Accent.Alpha(0.35)
				if tutHot {
					tutFG = pal.AccentHover
					tutBD = pal.Accent
				}
			} else if tutHot {
				tutBG = pal.Hover
				tutFG = pal.Text
			}
			if glassShell {
				bui.GlassControlSurface(tutBtn, tutBtn.Hovered(), tutBtn.Pressed(), st.TutorialOpen || unseen)
				if st.TutorialOpen {
					tutFG = pal.Accent
				}
			} else {
				tutBtn.Background(tutBG).Border(1, tutBD)
			}
			tutBtn.Children(func() {
				icons.DrawAnimated(c, icons.Video, theme.IconMicro, pal.MonoIconColors(tutFG), st.TutorialOpen || tutHot || unseen)
				ui.Text(c, theme.Tr("教程", "Guide")).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
					TextColor(tutFG).SingleLine()
			})
			if tutBtn.Clicked() {
				if st.TutorialOpen {
					st.CloseTutorial(cb)
				} else {
					st.OpenTutorial(unseen)
				}
				c.Invalidate()
			}
		}

		ui.Box(c.Key("mm-sc-sep-"+id)).Size(1, theme.Space12).Background(pal.Hairline).Shrink(0)
		scBtn := ui.ButtonBase(c.Key("mm-sc-btn-" + id)).
			Height(theme.HeightControl).PaddingX(theme.Space8).AlignItems(ui.Center).Gap(theme.Space4).
			Cursor(ui.CursorPointer).Shrink(0).Label(theme.Tr("快捷键", "Shortcuts")).KeepFocus()
		bui.TooltipShortcut(c, scBtn, theme.Tr("快捷键速查", "Keyboard shortcuts"), mmShortcutLabel("⌘⇧/", "Ctrl+Shift+/"))
		scHot := scBtn.Hovered() || scBtn.Pressed()
		scFG := pal.TextSecondary
		if glassShell {
			scBtn.Height(theme.GlassCapsuleBtnSize).Radius(theme.RadiusPill)
			if st.ShortcutsOpen || scHot {
				bui.GlassControlSurface(scBtn, scBtn.Hovered(), scBtn.Pressed(), st.ShortcutsOpen)
			}
		}
		if st.ShortcutsOpen {
			if !glassShell {
				scBtn.Background(pal.SelectionBG)
			}
			scFG = pal.Accent
		} else if scHot {
			if !glassShell {
				scBtn.Background(pal.Hover)
			}
			scFG = pal.Text
		}
		scBtn.Children(func() {
			icons.DrawAnimated(c, icons.HelpCircle, theme.IconMicro, pal.MonoIconColors(scFG), st.ShortcutsOpen || scHot)
			ui.Text(c, theme.Tr("快捷键", "Keys")).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
				TextColor(scFG).SingleLine()
		})
		scBtn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			if st.shortcutsFromBottom || st.isShortcutsSeen() {
				st.shortcutsAnchor = r
			}
		})
		if scBtn.Clicked() {
			if st.ShortcutsOpen {
				st.ShortcutsOpen = false
			} else {
				if b := scBtn.Bounds(); b.W > 0 && b.H > 0 {
					st.shortcutsAnchor = b
				}
				st.shortcutsFromBottom = true
				st.openShortcutsPopover()
			}
			if st.EditingID != 0 {
				if el := c.Resolve(st.EditHandle); el.Valid() {
					el.Focus(ui.FocusOptions{PreventScroll: true})
				} else {
					st.EditHandle.Focus(c)
				}
			} else {
				st.focusCanvas(c, cb)
			}
		}
	})

	bar.DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.Line(r.X, r.Y+0.5, r.X+r.W, r.Y+0.5, 1, pal.Hairline)
	})
}

func clampFloat32(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
