package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	defaultPanelWidth     float32 = theme.AIPanelDefaultWidth
	minPanelWidth         float32 = theme.AIPanelMinWidth
	maxPanelWidth         float32 = theme.AIPanelMaxWidth
	streamRedrawInterval          = 8 * time.Millisecond
	draftPersistDelay             = 300 * time.Millisecond
	conversationAgeLimit          = time.Hour
	conversationIdleLimit         = 30 * time.Minute
	chatPersistDelay              = 400 * time.Millisecond
	pickerRefreshCooldown         = 30 * time.Second
)

type tabDraft struct {
	Text        string
	Refs        []string
	Skills      []string
	Attachments []model.Attachment
	Retry       *model.SentDraft
}

type persistedTabDraft struct {
	Text        string             `json:"text,omitempty"`
	Refs        []string           `json:"refs,omitempty"`
	Skills      []string           `json:"skills,omitempty"`
	Attachments []model.Attachment `json:"attachments,omitempty"`
	Retry       *model.SentDraft   `json:"retry,omitempty"`
}

type persistedNotebookSessionState struct {
	Conversation *uint64                      `json:"conversation,omitempty"`
	Text         string                       `json:"text,omitempty"`
	Refs         []string                     `json:"refs,omitempty"`
	Skills       []string                     `json:"skills,omitempty"`
	Attachments  []model.Attachment           `json:"attachments,omitempty"`
	Retry        *model.SentDraft             `json:"retry,omitempty"`
	PluginMode   bool                         `json:"plugin_mode,omitempty"`
	TabDrafts    map[uint64]persistedTabDraft `json:"tab_drafts,omitempty"`
}

type persistedActiveDraft struct {
	ReopenedAt   map[uint64]int64                         `json:"reopened_at,omitempty"`
	Conversation *uint64                                  `json:"conversation"`
	Text         string                                   `json:"text"`
	Refs         []string                                 `json:"refs"`
	Skills       []string                                 `json:"skills"`
	Attachments  []model.Attachment                       `json:"attachments,omitempty"`
	Retry        *model.SentDraft                         `json:"retry,omitempty"`
	PluginMode   bool                                     `json:"plugin_mode,omitempty"`
	TabDrafts    map[uint64]persistedTabDraft             `json:"tab_drafts,omitempty"`
	ByNotebook   map[string]persistedNotebookSessionState `json:"by_notebook,omitempty"`
}

// EditorSelection holds a snapshot of the last non-empty editor selection attached to the composer.
type EditorSelection struct {
	NotePath               string
	Markdown               string
	PlainPreview           string
	Tooltip                string // optional rich tooltip; falls back to PlainPreview
	StartLine              int    // 1-based inclusive start block index
	EndLine                int    // 1-based inclusive end block index
	AnchorBlock            int
	AnchorOffset           int
	HeadBlock              int
	HeadOffset             int
	IsMindMap              bool
	MindMapKey             string
	MindMapSheet           string
	MindMapPath            string
	MindMapNodeCount       int
	MindMapDescendantCount int
	MindMapMessageLabel    string
}

type selectionIdentity struct {
	notePath     string
	anchorBlock  int
	anchorOffset int
	headBlock    int
	headOffset   int
	isMindMap    bool
	mindMapKey   string
}

func (s EditorSelection) identity() selectionIdentity {
	return selectionIdentity{
		notePath:     s.NotePath,
		anchorBlock:  s.AnchorBlock,
		anchorOffset: s.AnchorOffset,
		headBlock:    s.HeadBlock,
		headOffset:   s.HeadOffset,
		isMindMap:    s.IsMindMap,
		mindMapKey:   s.MindMapKey,
	}
}

type pickKind uint8

const (
	pickFolder pickKind = iota
	pickPage
	pickSkill
	pickBackendCommand
	pickNewConv
	pickCreatePlugin
)

type pickItem struct {
	kind      pickKind
	value     string
	label     string
	hint      string
	root      string
	backend   model.BackendKind
	aliases   []string
	inputHint string
}

type questionUIState struct {
	qi         int
	answers    map[int]map[int]bool
	customText map[int]string
	dismissed  bool
	submitted  bool
}

type approvalUIState struct {
	choice    model.ApprovalDecision
	submitted bool
}

type convRunState struct {
	streaming           bool
	serial              uint64
	turn                *assistantTurn
	partialText         strings.Builder
	partialTextSnap     string
	partialTextSnapLen  int
	needTextBreak       bool
	partialThink        strings.Builder
	partialThinkSnap    string
	partialThinkSnapLen int
	claudeStreamedText  bool
	claudeStreamedThink bool
	partialSteps        []model.ProcessStep
	sentDraft           *model.SentDraft
	sentSelection       *EditorSelection
	turnError           string
	turnErrorSettings   bool
}

func (st *convRunState) resetPartialLocked() {
	st.partialText.Reset()
	st.partialTextSnap = ""
	st.partialTextSnapLen = 0
	st.needTextBreak = false
	st.partialThink.Reset()
	st.partialThinkSnap = ""
	st.partialThinkSnapLen = 0
	st.claudeStreamedText = false
	st.claudeStreamedThink = false
	st.partialSteps = nil
}

func (st *convRunState) resetPartialTextLocked() {
	st.partialText.Reset()
	st.partialTextSnap = ""
	st.partialTextSnapLen = 0
	st.needTextBreak = false
}

func (st *convRunState) resetPartialThinkLocked() {
	st.partialThink.Reset()
	st.partialThinkSnap = ""
	st.partialThinkSnapLen = 0
}

func (st *convRunState) partialTextSnapshotLocked() string {
	n := st.partialText.Len()
	if n == 0 {
		st.partialTextSnap = ""
		st.partialTextSnapLen = 0
		return ""
	}
	if st.partialTextSnapLen != n {
		st.partialTextSnap = strings.Clone(st.partialText.String())
		st.partialTextSnapLen = n
	}
	return st.partialTextSnap
}

func (st *convRunState) partialThinkSnapshotLocked() string {
	n := st.partialThink.Len()
	if n == 0 {
		st.partialThinkSnap = ""
		st.partialThinkSnapLen = 0
		return ""
	}
	if st.partialThinkSnapLen != n {
		st.partialThinkSnap = strings.Clone(st.partialThink.String())
		st.partialThinkSnapLen = n
	}
	return st.partialThinkSnap
}

// Controller manages AI assistant state, persistence, protocols, plans, and UI rendering.
type Controller struct {
	mu      sync.RWMutex
	dataDir string
	host    model.WorkspaceHost
	codec   model.MarkdownCodec

	services ui.Services

	open                bool
	preferOpen          bool
	openExplicit        bool
	onOpenChanged       func(bool)
	fullscreen          bool
	preferFullscreen    bool
	onFullscreenChanged func(bool)
	panelWidth          float32
	onPanelWidthChanged func(float32)
	renderWidth         float32
	emptyCentered       bool

	providerCfg   model.AIProviderConfig
	providerError error
	backendsCfg   model.AIBackendsConfig

	convs           []model.Conversation
	currentID       uint64
	activeNotebook  string
	notebookStates  map[string]persistedNotebookSessionState
	pluginBridge    PluginToolBridge
	draftPluginMode bool

	draftText        string
	draftRefs        []string
	draftSkills      []string
	draftAttachments []model.Attachment
	draftSelection   *EditorSelection
	dismissedSel     *selectionIdentity
	retryDraft       *model.SentDraft
	deferredDrafts   []model.SentDraft
	tabDrafts        map[uint64]tabDraft

	composerEpoch           int
	composerHandle          ui.Handle
	composerComposing       bool
	composerSelectEnd       bool
	composerMounted         bool
	composerHasPendingCaret bool
	composerPendingCaret    int
	composerSelStart        int
	composerSelEnd          int
	composerSelValid        bool
	pendingInlineInsert     []model.Attachment
	recentlyRemovedAtts     map[string]model.Attachment
	composerDockH           float32
	messagesList        ui.ListState
	messagesScroll      ui.ScrollState
	scrollToBottom      bool
	scrollToBottomForce bool
	lastScrollY         float32
	lastScrollMaxY      float32
	pickerList          ui.ListState
	mdOpts              markdown.Options
	mdThemeKey          mdPaletteKey
	mdImageScope        string // note folder and notebook mdOpts' images resolved against
	linkProbe           aiLinkProbeCache
	streamCache         *chatStreamCache

	pickIndex        int
	pickerDismissed  bool
	pickerFolder     string
	pickerFolders    []string
	pickerPages      []string
	pickerSkills     []model.SkillSpec
	pickerLoading    bool
	pickerInjected   bool
	pickerRoot       string
	pickerRefreshed  time.Time
	pickerRootMtime  time.Time
	pickerRefreshGen uint64
	pickerSkillCache map[string]cachedSkillEntry
	pickerCache      pickerItemsCache

	historyOpen      bool
	historyScroll    ui.ScrollState
	panelBox         ui.Rect
	histTriggerBox   ui.Rect
	deckOpen         bool
	deckSearch       string
	deckTriggerBox   ui.Rect
	deckSearchHandle ui.Handle
	deckScroll       ui.ScrollState

	backendStatuses   map[model.BackendKind]BackendStatus
	backendModels     map[model.BackendKind][]ModelOption
	filteredModels    map[model.BackendKind][]ModelOption
	backendCommands   backendCommandsStore
	modelStatus       map[model.BackendKind]string
	modelRefreshed    map[model.BackendKind]time.Time
	modelGeneration   map[model.BackendKind]uint64
	providerModels    map[string][]ModelOption
	providerModelStat map[string]string
	providerModelAt   map[string]time.Time
	providerModelGen  map[string]uint64
	modelGenSeq       uint64
	statusOverrides   map[model.BackendKind]BackendStatus
	panelProbedOnce   bool

	runs                  map[uint64]*convRunState
	streamSerial          uint64
	streamRedrawLast      time.Time
	streamRedrawTimer     *time.Timer
	draftPersistTimer     *time.Timer
	draftPersistPending   *persistedActiveDraft
	draftPersistDone      chan struct{}
	modelCachePending     *cachedModelsPayload
	modelCacheDone        chan struct{}
	chatPersistMu         sync.Mutex
	chatPersistTimer      *time.Timer
	chatPersistDirty      bool
	chatPersistSeq        uint64
	chatPersistWrittenSeq uint64
	reopenedAt            map[uint64]int64
	reopenRev             uint64

	mockResponder        bool
	mockApprovalFailOnce bool
	onDismissFloating    func()
	onPickAttachments    func()
	onRevealPath         func(path string)

	mediaCache *attachmentMediaCache

	indicatorWasStreaming bool
	indicatorGlintAt      time.Time
	lightboxOpen          bool              // synchronized under c.mu for cross-thread queries
	lightbox              bui.LightboxState // UI-thread-only persistent state (stable Scroll pointer)
	lightboxSource        attachmentLightboxSource
	clipSeq               uint64
	pendingClip           *pendingAttachmentClip
	onEnabledChanged      func(bool)
	glassOverlayMode      bool

	expandedProcess     map[string]bool
	expandedStepDetails map[string]bool
	expandedNotes       map[string]bool
	questionUI          map[string]*questionUIState
	approvalUI          map[string]*approvalUIState

	ready                 chan struct{}
	settingsFocused       model.BackendKind
	settingsExpandedProv  string
	settingsProbedOnce    bool
	settingsShowKey       bool
	settingsProvShowKey   map[string]bool
	settingsAgentProbing  map[model.BackendKind]bool
	settingsAgentProbeOK  map[model.BackendKind]bool
	settingsAgentProbeErr map[model.BackendKind]string
	settingsAgentProbeSeq map[model.BackendKind]uint64
	settingsTesting       bool
	settingsTestingProv   string
	settingsTestOK        bool
	settingsTestErr       string
	settingsModelStatus   string
	settingsBaseURL       string
	settingsAPIKey        string
	settingsModel         string

	addProvModalOpen bool
	addProvPreset    string
	addProvName      string
	addProvProto     model.Protocol
	addProvBaseURL   string
	addProvAPIKey    string
	addProvShowKey   bool
	addProvTesting   bool
	addProvTestOK    bool
	addProvTestErr   string

	addAgentModalOpen bool
	addAgentStep      int
	addAgentKind      model.BackendKind
	addAgentName      string
	addAgentProbing   bool
	addAgentStatus    BackendStatus
	addAgentHasStatus bool
	addAgentCopiedCmd string
	addAgentErr       string
	addAgentShowAll   bool
	addAgentScroll    ui.ScrollState

	annotCfg            model.AnnotationConfig
	deepAI              bool
	webSearch           bool
	annotMenuOpen       bool
	annotMenuBackend    model.BackendKind
	annotMenuSearch     string
	annotMenuTriggerBox ui.Rect
	annotMenuScroll     ui.ScrollState
	annotSearchHandle   ui.Handle

	modelMgrOpen      bool
	modelMgrIsAPI     bool
	modelMgrProvID    string
	modelMgrBackend   model.BackendKind
	modelMgrSearch    string
	modelMgrAnchors   map[string]ui.Rect
	modelMgrScroll    ui.ScrollState
	modelMgrSearchHdl ui.Handle
}

// NewController initializes an AI Controller backed by dataDir, host, and codec.
func NewController(dataDir string, host model.WorkspaceHost, codec model.MarkdownCodec) *Controller {
	return PrepareController(dataDir)(host, codec)
}

// PrepareController overlaps disk reads with workspace startup. The returned
// initializer binds the host once its notebook root has been reconciled.
func PrepareController(dataDir string) func(model.WorkspaceHost, model.MarkdownCodec) *Controller {
	if strings.TrimSpace(dataDir) == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			dataDir = filepath.Join(cfgDir, "Block")
		} else {
			dataDir = filepath.Join(os.TempDir(), "block-ai")
		}
	}
	ctrl := &Controller{
		dataDir:               dataDir,
		panelWidth:            defaultPanelWidth,
		notebookStates:        make(map[string]persistedNotebookSessionState),
		tabDrafts:             make(map[uint64]tabDraft),
		runs:                  make(map[uint64]*convRunState),
		backendStatuses:       make(map[model.BackendKind]BackendStatus),
		backendModels:         make(map[model.BackendKind][]ModelOption),
		modelStatus:           make(map[model.BackendKind]string),
		modelRefreshed:        make(map[model.BackendKind]time.Time),
		modelGeneration:       make(map[model.BackendKind]uint64),
		providerModels:        make(map[string][]ModelOption),
		providerModelStat:     make(map[string]string),
		providerModelAt:       make(map[string]time.Time),
		providerModelGen:      make(map[string]uint64),
		modelMgrAnchors:       make(map[string]ui.Rect),
		statusOverrides:       make(map[model.BackendKind]BackendStatus),
		expandedProcess:       make(map[string]bool),
		expandedStepDetails:   make(map[string]bool),
		expandedNotes:         make(map[string]bool),
		questionUI:            make(map[string]*questionUIState),
		approvalUI:            make(map[string]*approvalUIState),
		settingsFocused:       model.BackendBuiltin,
		settingsProvShowKey:   make(map[string]bool),
		settingsAgentProbing:  make(map[model.BackendKind]bool),
		settingsAgentProbeOK:  make(map[model.BackendKind]bool),
		settingsAgentProbeErr: make(map[model.BackendKind]string),
		settingsAgentProbeSeq: make(map[model.BackendKind]uint64),
	}
	ctrl.backendStatuses[model.BackendBuiltin] = BackendStatus{
		State:   BackendStateReady,
		Version: "Block",
	}
	ready := make(chan struct{})
	ctrl.ready = ready
	go func() {
		defer close(ready)
		cfg, err := loadProviderConfig(ctrl.dataDir)
		normCfg := normalizeProviderConfig(cfg)
		backendsCfg := ctrl.readBackendsFile()
		statuses := make(map[model.BackendKind]BackendStatus)
		// Cache the initial PATH lookup while the full background probe is pending.
		for _, kind := range model.AllBackends {
			if kind == model.BackendBuiltin || !backendsCfg.Adapters[string(kind)].Added {
				continue
			}
			state := BackendStateMissing
			if isCLIInstalled(kind) {
				state = BackendStateInstalled
			}
			statuses[kind] = BackendStatus{State: state}
		}
		convs := ctrl.readChatsFile()
		deferredDrafts := ctrl.readFailedDraftsFile()
		cachedModels := ctrl.readModelsCacheFile()

		ctrl.mu.Lock()
		ctrl.providerCfg = normCfg
		ctrl.providerError = err
		ctrl.backendsCfg = backendsCfg
		for k, v := range statuses {
			ctrl.backendStatuses[k] = v
		}
		ctrl.applyModelsCacheLocked(cachedModels)
		ctrl.convs = convs
		ctrl.deferredDrafts = deferredDrafts
		ctrl.mu.Unlock()
	}()
	return func(host model.WorkspaceHost, codec model.MarkdownCodec) *Controller {
		<-ready
		ctrl.mu.Lock()
		ctrl.host, ctrl.codec = host, codec
		needAnnotRefresh := ctrl.restoreNotebookState()
		if !ctrl.openExplicit && ctrl.preferOpen && ctrl.providerCfg.Enabled {
			ctrl.open = true
			ctrl.rotateIdleConversationLocked()
		}
		ctrl.settingsExpandedProv = ctrl.providerCfg.Provider
		ctrl.syncSettingsFieldsLocked()
		ctrl.messagesList.FollowEnd = true
		enabled := ctrl.providerCfg.Enabled
		mock := ctrl.mockResponder
		ctrl.mu.Unlock()
		if enabled && !mock && needAnnotRefresh != "" {
			ctrl.refreshAnnotationModelsAsync(needAnnotRefresh)
		}
		return ctrl
	}
}

// PrepareControllerAsync starts loading AI config, chat history, and CLI status
// off the main thread without blocking workspace construction. The returned
// binder immediately returns a thread-safe Controller whose hydrated state
// finishes binding asynchronously and notifies the host once ready.
func PrepareControllerAsync(dataDir string) func(model.WorkspaceHost, model.MarkdownCodec) *Controller {
	if strings.TrimSpace(dataDir) == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			dataDir = filepath.Join(cfgDir, "Block")
		} else {
			dataDir = filepath.Join(os.TempDir(), "block-ai")
		}
	}
	ctrl := &Controller{
		dataDir:               dataDir,
		panelWidth:            defaultPanelWidth,
		notebookStates:        make(map[string]persistedNotebookSessionState),
		tabDrafts:             make(map[uint64]tabDraft),
		runs:                  make(map[uint64]*convRunState),
		backendStatuses:       make(map[model.BackendKind]BackendStatus),
		backendModels:         make(map[model.BackendKind][]ModelOption),
		modelStatus:           make(map[model.BackendKind]string),
		modelRefreshed:        make(map[model.BackendKind]time.Time),
		modelGeneration:       make(map[model.BackendKind]uint64),
		providerModels:        make(map[string][]ModelOption),
		providerModelStat:     make(map[string]string),
		providerModelAt:       make(map[string]time.Time),
		providerModelGen:      make(map[string]uint64),
		modelMgrAnchors:       make(map[string]ui.Rect),
		statusOverrides:       make(map[model.BackendKind]BackendStatus),
		expandedProcess:       make(map[string]bool),
		expandedStepDetails:   make(map[string]bool),
		expandedNotes:         make(map[string]bool),
		questionUI:            make(map[string]*questionUIState),
		approvalUI:            make(map[string]*approvalUIState),
		settingsFocused:       model.BackendBuiltin,
		settingsProvShowKey:   make(map[string]bool),
		settingsAgentProbing:  make(map[model.BackendKind]bool),
		settingsAgentProbeOK:  make(map[model.BackendKind]bool),
		settingsAgentProbeErr: make(map[model.BackendKind]string),
		settingsAgentProbeSeq: make(map[model.BackendKind]uint64),
		ready:                 make(chan struct{}),
	}
	ctrl.backendStatuses[model.BackendBuiltin] = BackendStatus{
		State:   BackendStateReady,
		Version: "Block",
	}
	ctrl.messagesList.FollowEnd = true
	return func(host model.WorkspaceHost, codec model.MarkdownCodec) *Controller {
		ctrl.mu.Lock()
		ctrl.host, ctrl.codec = host, codec
		ctrl.mu.Unlock()
		go func() {
			defer close(ctrl.ready)
			cfg, err := loadProviderConfig(ctrl.dataDir)
			normCfg := normalizeProviderConfig(cfg)
			backendsCfg := ctrl.readBackendsFile()
			statuses := make(map[model.BackendKind]BackendStatus)
			for _, kind := range model.AllBackends {
				if kind == model.BackendBuiltin || !backendsCfg.Adapters[string(kind)].Added {
					continue
				}
				state := BackendStateMissing
				if isCLIInstalled(kind) {
					state = BackendStateInstalled
				}
				statuses[kind] = BackendStatus{State: state}
			}
			convs := ctrl.readChatsFile()
			deferredDrafts := ctrl.readFailedDraftsFile()
			cachedModels := ctrl.readModelsCacheFile()

			ctrl.mu.Lock()
			ctrl.providerCfg = normCfg
			ctrl.providerError = err
			ctrl.backendsCfg = backendsCfg
			for k, v := range statuses {
				ctrl.backendStatuses[k] = v
			}
			ctrl.applyModelsCacheLocked(cachedModels)
			ctrl.convs = convs
			ctrl.deferredDrafts = deferredDrafts
			needAnnotRefresh := ctrl.restoreNotebookState()
			restoredOpen := false
			if !ctrl.openExplicit && ctrl.preferOpen && ctrl.providerCfg.Enabled && !ctrl.open {
				ctrl.open = true
				ctrl.rotateIdleConversationLocked()
				restoredOpen = true
			}
			ctrl.settingsExpandedProv = ctrl.providerCfg.Provider
			ctrl.syncSettingsFieldsLocked()
			enabled := ctrl.providerCfg.Enabled
			mock := ctrl.mockResponder
			onEnabled := ctrl.onEnabledChanged
			h := ctrl.host
			ctrl.mu.Unlock()

			if enabled && onEnabled != nil {
				onEnabled(true)
			}
			if restoredOpen && !mock {
				ctrl.refreshPanelModelsAsync(false)
			}
			if enabled && !mock && needAnnotRefresh != "" {
				ctrl.refreshAnnotationModelsAsync(needAnnotRefresh)
			}
			if h != nil {
				h.RequestRedraw()
			}
		}()
		return ctrl
	}
}

// WaitReady blocks until background initialization finishes (instant when already loaded).
func (c *Controller) WaitReady() {
	if c != nil && c.ready != nil {
		<-c.ready
	}
}

func (c *Controller) restoreNotebookState() model.BackendKind {
	c.activeNotebook = normalizeNotebookRoot(c.activeRootLocked())

	active := c.readActiveDraftFile()
	// A message save may have completed after the draft was written.
	if len(active.ReopenedAt) != 0 {
		c.reopenedAt = make(map[uint64]int64)
		for i := range c.convs {
			conv := &c.convs[i]
			if at := active.ReopenedAt[conv.ID]; at > conv.LastActiveAt {
				conv.LastActiveAt = at
				c.reopenedAt[conv.ID] = at
			}
		}
	}
	if c.inferLegacyConversationNotebooksLocked(active.ByNotebook) {
		c.persistChatsLocked()
	}
	c.notebookStates = make(map[string]persistedNotebookSessionState)
	for rawKey, st := range active.ByNotebook {
		key := normalizeNotebookRoot(rawKey)
		if key == "" {
			continue
		}
		c.notebookStates[key] = c.sanitizeNotebookStateLocked(key, st)
	}
	legacyTop := persistedNotebookSessionState{
		Conversation: active.Conversation,
		Text:         active.Text,
		Refs:         append([]string(nil), active.Refs...),
		Skills:       append([]string(nil), active.Skills...),
		Attachments:  slices.Clone(active.Attachments),
		Retry:        cloneSentDraft(active.Retry),
		PluginMode:   active.PluginMode,
		TabDrafts:    clonePersistedTabDrafts(active.TabDrafts),
	}
	if active.Conversation != nil {
		if conv := c.findConvLocked(*active.Conversation); conv != nil && conv.Notebook != "" {
			if _, exists := c.notebookStates[conv.Notebook]; !exists {
				c.notebookStates[conv.Notebook] = c.sanitizeNotebookStateLocked(conv.Notebook, legacyTop)
			}
		}
	}
	if c.activeNotebook != "" {
		if st, ok := c.notebookStates[c.activeNotebook]; ok {
			c.applyNotebookStateLocked(st, c.activeNotebook)
		} else if active.Conversation == nil && len(active.ByNotebook) == 0 {
			c.applyNotebookStateLocked(legacyTop, c.activeNotebook)
		}
	} else {
		c.applyNotebookStateLocked(legacyTop, "")
	}
	c.ensureValidSelectionLocked()
	c.loadDeepAIConfigLocked()
	c.loadWebSearchConfigLocked()
	return c.loadOrSeedAnnotationConfigLocked()
}

func (c *Controller) loadOrSeedAnnotationConfigLocked() model.BackendKind {
	var cfg model.AnnotationConfig
	if c.readJSONFile("ai-annotations.json", &cfg) && cfg.Backend != "" {
		if cfg.Thinking == "" {
			cfg.Thinking = "high"
		}
		c.annotCfg = cfg
		c.annotMenuBackend = cfg.Backend
		_, needRefresh := c.ensureValidAnnotationConfigLocked()
		return needRefresh
	}
	sel := c.selectedBackendLocked()
	mdl := c.backendModelLocked(sel)
	prov := ""
	if sel == model.BackendBuiltin {
		if entry, ok := latestEnabledProviderEntry(c.providerCfg); ok {
			prov = entry.ID
			if mdl == "" {
				mdl = entry.Model
			}
			if mdl != "" {
				mdl = formatProviderModelRef(entry.ID, mdl)
			}
		} else {
			prov = c.providerCfg.Provider
			if prov == "" {
				prov = "deepseek"
			}
		}
	}
	c.annotCfg = model.AnnotationConfig{
		Backend:  sel,
		Provider: prov,
		Model:    mdl,
		Thinking: c.backendThinkingLocked(sel),
	}
	c.annotMenuBackend = sel
	if err := c.writeJSONFile("ai-annotations.json", c.annotCfg); err != nil {
		files.LogWarnf("ai: write ai-annotations.json failed: %v", err)
	}
	_, needRefresh := c.ensureValidAnnotationConfigLocked()
	return needRefresh
}

func (c *Controller) pickBuiltinAnnotationModelLocked(entry ProviderEntry) (string, bool) {
	normPrimary := normalizeProviderConfig(c.providerCfg).Provider
	cached := c.visibleModelsLocked(model.BackendBuiltin)
	if len(cached) == 0 {
		cached = c.backendModels[model.BackendBuiltin]
	}
	var firstPure string
	matchedEntryModel := false
	_, pureEntryModel := splitProviderModelRef(strings.TrimSpace(entry.Model))
	for _, opt := range cached {
		optProv, optPure := splitProviderModelRef(opt.Value)
		if optProv == "" {
			optProv = normPrimary
		}
		if optProv != entry.ID || strings.TrimSpace(optPure) == "" {
			continue
		}
		if firstPure == "" {
			firstPure = optPure
		}
		if pureEntryModel != "" && optPure == pureEntryModel {
			matchedEntryModel = true
		}
	}
	if pureEntryModel != "" {
		if firstPure == "" || matchedEntryModel {
			return formatProviderModelRef(entry.ID, pureEntryModel), false
		}
		return formatProviderModelRef(entry.ID, firstPure), false
	}
	if firstPure != "" {
		return formatProviderModelRef(entry.ID, firstPure), false
	}
	return "", true
}

func (c *Controller) ensureValidAnnotationConfigLocked() (changed bool, needRefreshKind model.BackendKind) {
	next := c.annotCfg
	if next.Thinking == "" {
		next.Thinking = "high"
	}

	targetBackend := next.Backend
	backendChanged := false
	if targetBackend == "" || !c.isBackendAvailableLocked(targetBackend) {
		targetBackend = c.latestAvailableBackendLocked()
		backendChanged = true
	}

	if targetBackend == model.BackendBuiltin {
		targetProv := ""
		if !backendChanged {
			provFromModel, _ := splitProviderModelRef(strings.TrimSpace(next.Model))
			targetProv = strings.TrimSpace(next.Provider)
			if provFromModel != "" {
				targetProv = provFromModel
			}
		}
		entry, ok := findEnabledProviderEntry(c.providerCfg, targetProv)
		if backendChanged || !ok {
			entry, ok = latestEnabledProviderEntry(c.providerCfg)
			if !ok {
				for _, k := range model.AllBackends {
					if k != model.BackendBuiltin && c.isBackendAvailableLocked(k) {
						targetBackend = k
						backendChanged = true
						break
					}
				}
				if targetBackend == model.BackendBuiltin {
					next.Backend = model.BackendBuiltin
					next.Provider = ""
					next.Model = ""
				}
			} else {
				next.Backend = model.BackendBuiltin
				next.Provider = entry.ID
				mdl, needRef := c.pickBuiltinAnnotationModelLocked(entry)
				next.Model = mdl
				if needRef {
					needRefreshKind = model.BackendBuiltin
				}
			}
		} else {
			next.Backend = model.BackendBuiltin
			next.Provider = entry.ID
			if strings.TrimSpace(next.Model) == "" {
				mdl, needRef := c.pickBuiltinAnnotationModelLocked(entry)
				next.Model = mdl
				if needRef {
					needRefreshKind = model.BackendBuiltin
				}
			} else {
				_, pure := splitProviderModelRef(strings.TrimSpace(next.Model))
				next.Model = formatProviderModelRef(entry.ID, pure)
			}
		}
	}

	if targetBackend != model.BackendBuiltin {
		next.Backend = targetBackend
		next.Provider = ""
		if backendChanged || strings.TrimSpace(next.Model) == "" {
			mdl := strings.TrimSpace(c.backendModelLocked(targetBackend))
			if mdl == "" {
				opts := c.visibleModelsLocked(targetBackend)
				if len(opts) == 0 {
					opts = c.backendModels[targetBackend]
				}
				if len(opts) > 0 {
					mdl = opts[0].Value
				}
			}
			if mdl == "" {
				needRefreshKind = targetBackend
			}
			next.Model = mdl
		}
	}

	if next != c.annotCfg {
		changed = true
		if err := c.saveAnnotationConfigLocked(next); err != nil {
			files.LogWarnf("ai: save ai-annotations.json failed: %v", err)
		}
	}
	if c.annotMenuBackend == "" || !c.isBackendAvailableLocked(c.annotMenuBackend) || changed {
		c.annotMenuBackend = c.annotCfg.Backend
	}
	return changed, needRefreshKind
}

func (c *Controller) saveAnnotationConfigLocked(cfg model.AnnotationConfig) error {
	if cfg.Backend == "" {
		cfg.Backend = model.BackendBuiltin
	}
	if cfg.Thinking == "" {
		cfg.Thinking = "high"
	}
	if err := c.writeJSONFile("ai-annotations.json", cfg); err != nil {
		return err
	}
	c.annotCfg = cfg
	return nil
}

func (c *Controller) filePath(name string) string {
	return filepath.Join(c.dataDir, name)
}

func (c *Controller) readJSONFile(name string, dst any) bool {
	data, err := os.ReadFile(c.filePath(name))
	if err != nil {
		return false
	}
	return json.Unmarshal(data, dst) == nil
}

func (c *Controller) writeJSONFile(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return files.WriteFileAtomic(c.filePath(name), data, 0o600)
}

func configureBackendBinaries(cfg *model.AIBackendsConfig) {
	if cfg.Adapters == nil {
		cfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	for _, k := range model.AllBackends {
		if k == model.BackendBuiltin {
			continue
		}
		setCustomCLIBinaryPath(k, cfg.Adapters[string(k)].BinaryPath)
	}
}

func (c *Controller) readBackendsFile() model.AIBackendsConfig {
	var cfg model.AIBackendsConfig
	if !c.readJSONFile("ai-backends.json", &cfg) {
		cfg.Selected = model.BackendBuiltin
	}
	if cfg.Selected == "" {
		cfg.Selected = model.BackendBuiltin
	}
	if cfg.Adapters != nil {
		for k, opt := range cfg.Adapters {
			if k != string(model.BackendBuiltin) && opt.Enabled != nil && *opt.Enabled {
				opt.Added = true
				cfg.Adapters[k] = opt
			}
		}
	}
	configureBackendBinaries(&cfg)
	return cfg
}

func (c *Controller) readChatsFile() []model.Conversation {
	var convs []model.Conversation
	if !c.readJSONFile("ai-chats.json", &convs) {
		return nil
	}
	return convs
}

func (c *Controller) readActiveDraftFile() persistedActiveDraft {
	var draft persistedActiveDraft
	_ = c.readJSONFile("ai-active-draft.json", &draft)
	return draft
}

func (c *Controller) readFailedDraftsFile() []model.SentDraft {
	var list []model.SentDraft
	_ = c.readJSONFile("ai-failed-drafts.json", &list)
	return list
}

func (c *Controller) snapshotChatsLocked() []model.Conversation {
	keep := make([]model.Conversation, 0, len(c.convs))
	for _, conv := range c.convs {
		if len(conv.Messages) > 0 {
			keep = append(keep, cloneConversation(conv))
		}
	}
	return keep
}

func (c *Controller) persistChatsLocked() {
	c.chatPersistSeq++
	if testing.Testing() {
		c.chatPersistDirty = false
		if c.chatPersistTimer != nil {
			c.chatPersistTimer.Stop()
			c.chatPersistTimer = nil
		}
		c.writeChatsSnapshot(c.snapshotChatsLocked(), c.chatPersistSeq)
		return
	}
	// Coalesce rapid changes before copying the history.
	c.chatPersistDirty = true
	if c.chatPersistTimer == nil {
		c.chatPersistTimer = time.AfterFunc(chatPersistDelay, c.flushPendingChatsAsync)
	}
}

func (c *Controller) flushPendingChatsAsync() {
	c.mu.Lock()
	c.chatPersistTimer = nil
	if !c.chatPersistDirty {
		c.mu.Unlock()
		return
	}
	snap := c.snapshotChatsLocked()
	seq, rev := c.chatPersistSeq, c.reopenRev
	c.mu.Unlock()

	// Keep dirty set until the write finishes so shutdown also waits for it.
	c.flushChatsSnapshot(snap, seq, rev)
}

func (c *Controller) flushChatsSnapshot(snap []model.Conversation, seq, rev uint64) {
	if !c.writeChatsSnapshot(snap, seq) {
		return
	}
	c.mu.Lock()
	if seq == c.chatPersistSeq {
		c.chatPersistDirty = false
		// Don't discard a selection made while the snapshot was being written.
		if rev == c.reopenRev {
			c.reopenedAt = nil
		}
	}
	c.mu.Unlock()
}

func (c *Controller) writeChatsSnapshot(snap []model.Conversation, seq uint64) bool {
	c.chatPersistMu.Lock()
	defer c.chatPersistMu.Unlock()
	if seq <= c.chatPersistWrittenSeq {
		// Only the writer that persisted this snapshot may clear reopen
		// metadata. Flush can capture a newer selection at the same chat seq.
		return false
	}
	data, err := json.Marshal(snap)
	if err != nil {
		files.LogWarnf("ai: marshal ai-chats.json failed: %v", err)
		return false
	}
	if err := files.WriteFileAtomic(c.filePath("ai-chats.json"), data, 0o600); err != nil {
		files.LogWarnf("ai: write ai-chats.json failed: %v", err)
		return false
	}
	c.chatPersistWrittenSeq = seq
	return true
}

// Flush synchronously persists any pending conversation, active draft, and model cache writes to disk
// without interrupting active streaming turns.
func (c *Controller) Flush() {
	c.WaitReady()
	c.mu.Lock()
	if c.chatPersistTimer != nil {
		c.chatPersistTimer.Stop()
		c.chatPersistTimer = nil
	}
	needChats := c.chatPersistDirty
	var snap []model.Conversation
	seq, rev := c.chatPersistSeq, c.reopenRev
	if needChats {
		snap = c.snapshotChatsLocked()
	}
	if c.draftPersistTimer != nil {
		c.cancelDraftPersistLocked()
		c.writeActiveDraftLocked()
	}
	draftDone := c.draftPersistDone
	modelCacheDone := c.modelCacheDone
	c.mu.Unlock()
	if needChats {
		c.flushChatsSnapshot(snap, seq, rev)
	}
	if draftDone != nil {
		<-draftDone
	}
	if modelCacheDone != nil {
		<-modelCacheDone
	}
}

// Shutdown stops any in-flight streaming turns so partial replies and process steps
// are preserved in conversation history, then synchronously flushes all pending AI state to disk.
func (c *Controller) Shutdown() {
	c.WaitReady()
	c.mu.Lock()
	c.stopAllStreamingLocked()
	c.mu.Unlock()
	c.Flush()
}

func (c *Controller) cancelDraftPersistLocked() {
	if c.draftPersistTimer != nil {
		c.draftPersistTimer.Stop()
		c.draftPersistTimer = nil
	}
}

func (c *Controller) schedulePersistActiveDraftLocked() {
	c.cancelDraftPersistLocked()
	var timer *time.Timer
	timer = time.AfterFunc(draftPersistDelay, func() {
		c.mu.Lock()
		if c.draftPersistTimer != timer {
			c.mu.Unlock()
			return
		}
		c.draftPersistTimer = nil
		c.writeActiveDraftLocked()
		c.mu.Unlock()
	})
	c.draftPersistTimer = timer
}

func (c *Controller) persistActiveDraftLocked() {
	c.cancelDraftPersistLocked()
	c.writeActiveDraftLocked()
}

func (c *Controller) writeActiveDraftLocked() {
	curState := c.currentNotebookStateLocked()
	if c.activeNotebook != "" {
		c.notebookStates[c.activeNotebook] = curState
	}
	var byNotebook map[string]persistedNotebookSessionState
	if len(c.notebookStates) > 0 {
		byNotebook = make(map[string]persistedNotebookSessionState, len(c.notebookStates))
		for k, st := range c.notebookStates {
			byNotebook[k] = cloneNotebookSessionState(st)
		}
	}
	draft := persistedActiveDraft{
		ReopenedAt:   maps.Clone(c.reopenedAt),
		Conversation: curState.Conversation,
		Text:         curState.Text,
		Refs:         append([]string(nil), curState.Refs...),
		Skills:       append([]string(nil), curState.Skills...),
		Attachments:  slices.Clone(curState.Attachments),
		Retry:        cloneSentDraft(curState.Retry),
		PluginMode:   curState.PluginMode,
		TabDrafts:    clonePersistedTabDrafts(curState.TabDrafts),
		ByNotebook:   byNotebook,
	}
	if testing.Testing() {
		if err := c.writeJSONFile("ai-active-draft.json", draft); err != nil {
			files.LogWarnf("ai: write ai-active-draft.json failed: %v", err)
		}
		return
	}
	// One writer preserves ordering without holding the UI lock over disk I/O.
	c.draftPersistPending = &draft
	if c.draftPersistDone == nil {
		c.draftPersistDone = make(chan struct{})
		go c.drainDrafts()
	}
}

func (c *Controller) drainDrafts() {
	for {
		c.mu.Lock()
		draft := c.draftPersistPending
		if draft == nil {
			close(c.draftPersistDone)
			c.draftPersistDone = nil
			c.mu.Unlock()
			return
		}
		c.draftPersistPending = nil
		c.mu.Unlock()
		if err := c.writeJSONFile("ai-active-draft.json", draft); err != nil {
			files.LogWarnf("ai: write ai-active-draft.json failed: %v", err)
		}
	}
}

func (c *Controller) persistFailedDraftsLocked() {
	if err := c.writeJSONFile("ai-failed-drafts.json", c.deferredDrafts); err != nil {
		files.LogWarnf("ai: write ai-failed-drafts.json failed: %v", err)
	}
}

func (c *Controller) requestRedraw() {
	c.mu.RLock()
	svc := c.services
	host := c.host
	c.mu.RUnlock()
	if host != nil {
		host.RequestRedraw()
		return
	}
	svc.Invalidate()
}

func (c *Controller) requestStreamRedraw() {
	c.mu.Lock()
	immediate := c.scheduleStreamRedrawLocked()
	c.mu.Unlock()
	if immediate {
		c.requestRedraw()
	}
}

// scheduleStreamRedrawLocked throttles streaming redraws while the caller
// already holds c.mu, avoiding a double lock/unlock per delta. Returns true
// when the caller should invoke c.requestRedraw() immediately after unlocking.
func (c *Controller) scheduleStreamRedrawLocked() bool {
	now := time.Now()
	elapsed := now.Sub(c.streamRedrawLast)
	if elapsed >= streamRedrawInterval {
		if c.streamRedrawTimer != nil {
			c.streamRedrawTimer.Stop()
			c.streamRedrawTimer = nil
		}
		c.streamRedrawLast = now
		return true
	}
	if c.streamRedrawTimer != nil {
		return false
	}
	wait := streamRedrawInterval - elapsed
	var timer *time.Timer
	timer = time.AfterFunc(wait, func() {
		c.mu.Lock()
		if c.streamRedrawTimer != timer {
			c.mu.Unlock()
			return
		}
		c.streamRedrawTimer = nil
		c.streamRedrawLast = time.Now()
		c.mu.Unlock()
		c.requestRedraw()
	})
	c.streamRedrawTimer = timer
	return false
}

func (c *Controller) clearStreamRedrawLocked() {
	if c.streamRedrawTimer != nil {
		c.streamRedrawTimer.Stop()
		c.streamRedrawTimer = nil
	}
	c.streamRedrawLast = time.Time{}
}

func (c *Controller) hasConvLocked(id uint64) bool {
	if id == 0 {
		return false
	}
	for i := range c.convs {
		if c.convs[i].ID == id {
			return true
		}
	}
	return false
}

func (c *Controller) findConvLocked(id uint64) *model.Conversation {
	if id == 0 {
		return nil
	}
	for i := range c.convs {
		if c.convs[i].ID == id {
			return &c.convs[i]
		}
	}
	return nil
}

// IsOpen reports whether the AI panel is open.
func (c *Controller) IsOpen() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.open
}

// SetOnDismissFloating registers a callback invoked when the AI close button is
// clicked while rendered inside a temporary floating edge card.
func (c *Controller) SetOnDismissFloating(fn func()) {
	c.mu.Lock()
	c.onDismissFloating = fn
	c.mu.Unlock()
}

// SetOnPickAttachments registers a callback that opens a native file picker
// and adds chosen files into the AI composer draft.
func (c *Controller) SetOnPickAttachments(fn func()) {
	c.mu.Lock()
	c.onPickAttachments = fn
	c.mu.Unlock()
}

// SetOnRevealPath registers a callback that reveals a cached attachment in Finder / File Manager.
func (c *Controller) SetOnRevealPath(fn func(path string)) {
	c.mu.Lock()
	c.onRevealPath = fn
	c.mu.Unlock()
}

// ContainsPoint reports whether a window-space point falls inside the rendered AI panel.
func (c *Controller) ContainsPoint(x, y float32) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.open || !c.providerCfg.Enabled {
		return false
	}
	if c.fullscreen {
		return true
	}
	b := c.panelBox
	if b.W <= 0 || b.H <= 0 {
		return false
	}
	return x >= b.X && x <= b.X+b.W && y >= b.Y && y <= b.Y+b.H
}

// HasActiveOverlay reports whether the AI panel has an open popup (history, model deck,
// attachment lightbox, or @/slash picker) that should keep a floating edge card alive while interacting.
func (c *Controller) HasActiveOverlay() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, pickerOpen := activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	return c.historyOpen || c.deckOpen || c.lightboxOpen || pickerOpen
}

// BlocksEscape reports whether the AI panel has an active overlay or IME composition
// that should consume Escape before window-level fullscreen exit.
func (c *Controller) BlocksEscape() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, pickerOpen := activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	return c.historyOpen || c.deckOpen || c.lightboxOpen || pickerOpen || c.composerComposing
}

// IsLightboxOpen reports whether the full-window AI attachment lightbox is currently open
// and its owning AI panel is active and enabled.
func (c *Controller) IsLightboxOpen() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lightboxOpen && c.open && c.providerCfg.Enabled
}

// CloseTransientPopups closes transient AI header/composer popups.
func (c *Controller) CloseTransientPopups() {
	c.mu.Lock()
	c.historyOpen = false
	c.deckOpen = false
	c.lightboxOpen = false
	c.pickerDismissed = true
	c.mu.Unlock()
}

// BindOpenPreference restores the last open state (once AI config is ready and enabled)
// and registers a callback invoked whenever the panel open state changes.
func (c *Controller) BindOpenPreference(open bool, onChange func(bool)) {
	c.mu.Lock()
	c.preferOpen = open
	c.onOpenChanged = onChange
	shouldRefresh := false
	if !c.openExplicit && c.providerCfg.Enabled && c.open != open {
		c.open = open
		if open {
			c.rotateIdleConversationLocked()
			shouldRefresh = !c.mockResponder
		}
	}
	c.mu.Unlock()
	if shouldRefresh {
		c.refreshPanelModelsAsync(false)
	}
}

// SetOpen sets the AI panel open state.
func (c *Controller) SetOpen(open bool) {
	c.mu.Lock()
	if open && !c.providerCfg.Enabled {
		c.mu.Unlock()
		return
	}
	dismissFn := c.onDismissFloating
	c.openExplicit = true
	if c.open == open {
		if !open {
			c.historyOpen = false
			c.deckOpen = false
			c.lightboxOpen = false
			c.clipSeq++
			c.pendingClip = nil
		}
		c.mu.Unlock()
		if !open && dismissFn != nil {
			dismissFn()
		}
		return
	}
	c.open = open
	c.preferOpen = open
	if open {
		c.rotateIdleConversationLocked()
	}
	if !open {
		c.fullscreen = c.preferFullscreen
		c.historyOpen = false
		c.deckOpen = false
		c.modelMgrOpen = false
		c.lightboxOpen = false
		c.clipSeq++
		c.pendingClip = nil
		c.draftSelection = nil
	} else {
		c.composerHandle.Focus()
	}
	onOpenChanged := c.onOpenChanged
	shouldRefresh := open && !c.mockResponder
	c.mu.Unlock()
	if onOpenChanged != nil {
		onOpenChanged(open)
	}
	if !open && dismissFn != nil {
		dismissFn()
	}
	if shouldRefresh {
		c.refreshPanelModelsAsync(false)
	}
	c.requestRedraw()
}

// ToggleOpen toggles the AI panel open state.
func (c *Controller) ToggleOpen() {
	c.WaitReady()
	c.mu.Lock()
	if !c.providerCfg.Enabled {
		c.mu.Unlock()
		return
	}
	next := !c.open
	c.open = next
	c.preferOpen = next
	c.openExplicit = true
	if next {
		c.rotateIdleConversationLocked()
	}
	if !next {
		c.fullscreen = c.preferFullscreen
		c.historyOpen = false
		c.deckOpen = false
		c.modelMgrOpen = false
		c.lightboxOpen = false
		c.clipSeq++
		c.pendingClip = nil
		c.draftSelection = nil
	} else {
		c.composerHandle.Focus()
	}
	onOpenChanged := c.onOpenChanged
	shouldRefresh := next && !c.mockResponder
	c.mu.Unlock()
	if onOpenChanged != nil {
		onOpenChanged(next)
	}
	if shouldRefresh {
		c.refreshPanelModelsAsync(false)
	}
	c.requestRedraw()
}

// IsFullscreen reports whether the AI panel is in fullscreen mode.
func (c *Controller) IsFullscreen() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fullscreen
}

// BindFullscreenPreference restores the last choice without opening the panel.
func (c *Controller) BindFullscreenPreference(fullscreen bool, onChange func(bool)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fullscreen = fullscreen
	c.preferFullscreen = fullscreen
	c.onFullscreenChanged = onChange
}

// SetFullscreen temporarily changes the visible panel, e.g. to reveal a new note.
func (c *Controller) SetFullscreen(fs bool) {
	c.mu.Lock()
	if !c.open || c.fullscreen == fs || (fs && !c.providerCfg.Enabled) {
		c.mu.Unlock()
		return
	}
	c.fullscreen = fs
	if fs {
		c.draftSelection = nil
	}
	c.mu.Unlock()
	c.requestRedraw()
}

// ToggleFullscreen toggles fullscreen mode for the AI panel.
func (c *Controller) ToggleFullscreen() {
	c.mu.Lock()
	if !c.providerCfg.Enabled {
		c.mu.Unlock()
		return
	}
	wasOpen := c.open
	if !c.open {
		c.open = true
		c.preferOpen = true
		c.openExplicit = true
		c.fullscreen = true
	} else {
		c.fullscreen = !c.fullscreen
	}
	if c.fullscreen {
		c.draftSelection = nil
	}
	c.preferFullscreen = c.fullscreen
	fullscreen, onChange := c.fullscreen, c.onFullscreenChanged
	onOpenChanged := c.onOpenChanged
	openNow := c.open
	shouldRefresh := !wasOpen && c.open && !c.mockResponder
	c.mu.Unlock()
	if !wasOpen && openNow && onOpenChanged != nil {
		onOpenChanged(true)
	}
	if onChange != nil {
		onChange(fullscreen)
	}
	if shouldRefresh {
		c.refreshPanelModelsAsync(false)
	}
	c.requestRedraw()
}

// PanelWidth returns the current sidebar width of the AI panel.
func (c *Controller) PanelWidth() float32 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.panelWidth <= 0 {
		return defaultPanelWidth
	}
	return c.panelWidth
}

func clampPanelWidth(w float32) float32 {
	if w < minPanelWidth {
		return minPanelWidth
	}
	if w > maxPanelWidth {
		return maxPanelWidth
	}
	return w
}

// BindPanelWidthPreference restores the saved sidebar width (when > 0) and
// registers a callback invoked whenever the user resizes the AI panel.
func (c *Controller) BindPanelWidthPreference(width float32, onChange func(float32)) {
	c.mu.Lock()
	if width > 0 {
		c.panelWidth = clampPanelWidth(width)
	}
	c.onPanelWidthChanged = onChange
	c.mu.Unlock()
}

// SyncPanelWidth clamps and updates the AI panel width without requesting a redraw.
func (c *Controller) SyncPanelWidth(w float32) {
	w = clampPanelWidth(w)
	c.mu.Lock()
	changed := c.panelWidth != w
	c.panelWidth = w
	onChange := c.onPanelWidthChanged
	c.mu.Unlock()
	if changed && onChange != nil {
		onChange(w)
	}
}

// SetPanelWidth clamps and updates the AI panel width.
func (c *Controller) SetPanelWidth(w float32) {
	w = clampPanelWidth(w)
	c.mu.Lock()
	if c.panelWidth == w {
		c.mu.Unlock()
		return
	}
	c.panelWidth = w
	onChange := c.onPanelWidthChanged
	c.mu.Unlock()
	if onChange != nil {
		onChange(w)
	}
	c.requestRedraw()
}

// SetRenderWidth sets the transient per-frame render width without altering PanelWidth.
func (c *Controller) SetRenderWidth(w float32) {
	if w < 0 {
		w = 0
	}
	c.mu.Lock()
	c.renderWidth = w
	c.mu.Unlock()
}

// SetEditorSelection updates the composer's attached editor selection snapshot
// unless the same selection (note, anchor, and head) was dismissed with ×.
func (c *Controller) SetEditorSelection(sel *EditorSelection) {
	if sel == nil || strings.TrimSpace(sel.Markdown) == "" || sel.StartLine <= 0 || sel.EndLine < sel.StartLine {
		c.ClearEditorSelection()
		return
	}
	cp := *sel
	id := cp.identity()

	c.mu.Lock()
	if c.dismissedSel != nil && *c.dismissedSel == id {
		changed := c.draftSelection != nil
		c.draftSelection = nil
		c.mu.Unlock()
		if changed {
			c.requestRedraw()
		}
		return
	}
	c.dismissedSel = nil
	if c.draftSelection != nil && *c.draftSelection == cp {
		c.mu.Unlock()
		return
	}
	c.draftSelection = &cp
	c.mu.Unlock()
	c.requestRedraw()
}

// ClearEditorSelection clears the attached selection snapshot and any sticky dismissal.
func (c *Controller) ClearEditorSelection() {
	c.mu.Lock()
	changed := c.draftSelection != nil
	c.draftSelection = nil
	c.dismissedSel = nil
	c.mu.Unlock()
	if changed {
		c.requestRedraw()
	}
}

// HideEditorSelection clears the attached selection snapshot while preserving sticky dismissal
// (used when the AI sidebar is temporarily hidden, fullscreen, in settings, or disabled).
func (c *Controller) HideEditorSelection() {
	c.mu.Lock()
	changed := c.draftSelection != nil
	c.draftSelection = nil
	c.mu.Unlock()
	if changed {
		c.requestRedraw()
	}
}

// DismissEditorSelection removes the current selection chip and marks its identity sticky-dismissed.
func (c *Controller) DismissEditorSelection() {
	c.mu.Lock()
	if c.draftSelection == nil {
		c.mu.Unlock()
		return
	}
	id := c.draftSelection.identity()
	c.dismissedSel = &id
	c.draftSelection = nil
	c.mu.Unlock()
	c.requestRedraw()
}

// Enabled reports the master AI switch, independent of backend readiness.
func (c *Controller) Enabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.providerCfg.Enabled
}

// SetOnEnabledChanged registers the workspace handler for changes to the master switch.
func (c *Controller) SetOnEnabledChanged(fn func(bool)) {
	c.mu.Lock()
	c.onEnabledChanged = fn
	c.mu.Unlock()
}

// ProviderConfig returns a copy of the built-in AI provider config.
func (c *Controller) ProviderConfig() model.AIProviderConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneProviderConfig(c.providerCfg)
}

// SaveProviderConfig normalizes, saves, and applies the built-in AI provider config.
func (c *Controller) SaveProviderConfig(cfg model.AIProviderConfig) error {
	norm := normalizeProviderConfig(cloneProviderConfig(cfg))
	if norm.Providers == nil {
		norm.Providers = make(map[string]model.ProviderProfile)
	}
	if norm.Provider != "" {
		existing := norm.Providers[norm.Provider]
		existing.Protocol = norm.Protocol
		existing.BaseURL = norm.BaseURL
		existing.APIKey = norm.APIKey
		existing.Model = norm.Model
		if existing.Enabled == nil {
			on := true
			existing.Enabled = &on
		}
		norm.Providers[norm.Provider] = existing
		if !containsString(norm.ProviderOrder, norm.Provider) {
			norm.ProviderOrder = append(norm.ProviderOrder, norm.Provider)
		}
	}
	c.mu.Lock()
	if err := c.saveProviderConfigLocked(norm); err != nil {
		c.mu.Unlock()
		c.requestRedraw()
		return err
	}
	enabledChanged := c.providerCfg.Enabled != norm.Enabled
	c.providerCfg = norm
	closedByDisable := false
	if enabledChanged && !norm.Enabled {
		c.panelProbedOnce = false
		if c.open {
			closedByDisable = true
		}
		c.open = false
		c.preferOpen = false
		c.fullscreen = c.preferFullscreen
		c.historyOpen = false
		c.deckOpen = false
		c.modelMgrOpen = false
		c.lightboxOpen = false
		c.clipSeq++
		c.pendingClip = nil
		c.pickerDismissed = true
		c.draftSelection = nil
		c.stopAllStreamingLocked()
	}
	onOpenChanged := c.onOpenChanged
	onEnabledChanged := c.onEnabledChanged
	if c.settingsExpandedProv == "" {
		c.settingsExpandedProv = norm.Provider
	}
	c.syncSettingsFieldsLocked()
	for _, st := range c.runs {
		if st != nil && st.turnErrorSettings {
			st.turnError = ""
			st.turnErrorSettings = false
		}
	}
	c.invalidateModelCacheLocked(model.BackendBuiltin)
	_, needAnnotRefresh := c.ensureValidAnnotationConfigLocked()
	shouldPrewarm := enabledChanged && norm.Enabled && !c.mockResponder
	shouldRefresh := !shouldPrewarm && norm.Enabled && !c.mockResponder
	c.mu.Unlock()
	if closedByDisable && onOpenChanged != nil {
		onOpenChanged(false)
	}
	if enabledChanged && onEnabledChanged != nil {
		onEnabledChanged(norm.Enabled)
	}
	if shouldPrewarm {
		c.PrewarmModelsAsync()
	} else if shouldRefresh {
		c.forceRefreshModelsAsync(model.BackendBuiltin)
		if needAnnotRefresh != "" && needAnnotRefresh != model.BackendBuiltin {
			c.refreshAnnotationModelsAsync(needAnnotRefresh)
		}
	} else if needAnnotRefresh != "" && norm.Enabled && !c.mockResponder {
		c.refreshAnnotationModelsAsync(needAnnotRefresh)
	}
	c.requestRedraw()
	return nil
}

func (c *Controller) saveProviderConfigLocked(cfg model.AIProviderConfig) error {
	// A controller that could not load its credentials must not save its
	// incomplete in-memory configuration over a recoverable credential record.
	if c.providerError != errProviderCredentialsRead {
		c.providerError = saveProviderConfig(c.dataDir, cfg)
	}
	if c.providerError != nil {
		return errors.New(providerCredentialsMessage(c.providerError))
	}
	return nil
}

// AddProviderEntry appends a new API provider profile, activates & expands it, and ensures BackendBuiltin is enabled.
func (c *Controller) AddProviderEntry(presetID, name string, proto model.Protocol, baseURL, apiKey string) (string, error) {
	cfg := c.ProviderConfig()
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]model.ProviderProfile)
	}
	trimmedName := strings.TrimSpace(name)
	trimmedURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if proto == "" {
		proto = model.ProtocolOpenAI
	}
	if p := managedProviderPreset(presetID); p != nil {
		proto = p.Protocol
		trimmedURL = p.BaseURL
		if trimmedName == "" {
			trimmedName = theme.Tr(p.Zh, p.En)
		}
	} else if p := findProviderPreset(presetID); p != nil {
		if trimmedName == "" {
			trimmedName = theme.Tr(p.Zh, p.En)
		}
		if trimmedURL == "" {
			trimmedURL = p.BaseURL
		}
	}
	if trimmedName == "" {
		if h := endpointHostLabel(trimmedURL); h != "" {
			trimmedName = h
		} else {
			trimmedName = theme.Tr("自定义供应商", "Custom Provider")
		}
	}

	// Pick clean unique ID.
	baseSlug := strings.ToLower(strings.TrimSpace(presetID))
	if baseSlug == "" || baseSlug == "custom" {
		var sb strings.Builder
		for _, r := range strings.ToLower(trimmedName) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				sb.WriteRune(r)
			} else if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "-") {
				sb.WriteByte('-')
			}
		}
		baseSlug = strings.Trim(sb.String(), "-")
		if baseSlug == "" {
			baseSlug = "provider"
		}
	}
	id := baseSlug
	if _, exists := cfg.Providers[id]; exists || id == cfg.Provider {
		for n := 2; ; n++ {
			cand := fmt.Sprintf("%s-%d", baseSlug, n)
			if _, ok := cfg.Providers[cand]; !ok {
				id = cand
				break
			}
		}
	}

	on := true
	cfg.Providers[id] = model.ProviderProfile{
		Name:     trimmedName,
		Protocol: proto,
		BaseURL:  trimmedURL,
		APIKey:   strings.TrimSpace(apiKey),
		Enabled:  &on,
		Custom:   true,
	}
	cfg.ProviderOrder = append(cfg.ProviderOrder, id)
	cfg.Enabled = true
	cfg.Provider = id
	cfg.Protocol = proto
	cfg.BaseURL = trimmedURL
	cfg.APIKey = strings.TrimSpace(apiKey)
	cfg.Model = ""

	if err := c.SaveProviderConfig(cfg); err != nil {
		return "", err
	}
	_ = c.SetBackendEnabled(model.BackendBuiltin, true)
	c.mu.Lock()
	c.settingsExpandedProv = id
	c.settingsTestErr = ""
	c.settingsTestOK = false
	c.mu.Unlock()
	return id, nil
}

// UpdateProviderEntry updates a specific provider profile and syncs active fields if it is the primary provider.
func (c *Controller) UpdateProviderEntry(id string, mutate func(prof *model.ProviderProfile)) error {
	cfg := c.ProviderConfig()
	entries := orderedProviderEntries(cfg)
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]model.ProviderProfile, len(entries))
	}
	for _, e := range entries {
		if _, ok := cfg.Providers[e.ID]; !ok {
			on := e.Enabled
			cfg.Providers[e.ID] = model.ProviderProfile{
				Name:     e.Name,
				Protocol: e.Protocol,
				BaseURL:  e.BaseURL,
				APIKey:   e.APIKey,
				Model:    e.Model,
				Enabled:  &on,
				Custom:   e.Custom,
			}
		}
		if !containsString(cfg.ProviderOrder, e.ID) {
			cfg.ProviderOrder = append(cfg.ProviderOrder, e.ID)
		}
	}
	prof := cfg.Providers[id]
	mutate(&prof)
	prof.BaseURL = strings.TrimRight(strings.TrimSpace(prof.BaseURL), "/")
	prof.APIKey = strings.TrimSpace(prof.APIKey)
	if prof.Protocol == "" {
		prof.Protocol = model.ProtocolOpenAI
	}
	cfg.Providers[id] = prof
	if cfg.Provider == id {
		cfg.Protocol = prof.Protocol
		cfg.BaseURL = prof.BaseURL
		cfg.APIKey = prof.APIKey
		cfg.Model = prof.Model
	}
	return c.SaveProviderConfig(cfg)
}

// ActivateProviderEntry selects id as the active primary API provider when enabled.
func (c *Controller) ActivateProviderEntry(id string) error {
	cfg := c.ProviderConfig()
	entries := orderedProviderEntries(cfg)
	for _, e := range entries {
		if e.ID == id {
			cfg.Provider = e.ID
			cfg.Protocol = e.Protocol
			cfg.BaseURL = e.BaseURL
			cfg.APIKey = e.APIKey
			cfg.Model = e.Model
			return c.SaveProviderConfig(cfg)
		}
	}
	return nil
}

// SetProviderEntryEnabled toggles one API provider entry and syncs BackendBuiltin enablement.
func (c *Controller) SetProviderEntryEnabled(id string, on bool) error {
	cfg := c.ProviderConfig()
	entries := orderedProviderEntries(cfg)
	if !on {
		otherProvEnabled := false
		for _, e := range entries {
			if e.ID != id && e.Enabled {
				otherProvEnabled = true
				break
			}
		}
		if !otherProvEnabled && !c.CanDisableBackend(model.BackendBuiltin) {
			return errors.New(theme.Tr("至少需要保留一个启用的 AI 后端", "At least one AI backend must remain enabled"))
		}
	}

	if err := c.UpdateProviderEntry(id, func(prof *model.ProviderProfile) {
		val := on
		prof.Enabled = &val
	}); err != nil {
		return err
	}

	updated := c.ProviderConfig()
	latestEnabled, hasLatest := latestEnabledProviderEntry(updated)
	if on {
		_ = c.ActivateProviderEntry(id)
		_ = c.SetBackendEnabled(model.BackendBuiltin, true)
	} else if !hasLatest {
		_ = c.SetBackendEnabled(model.BackendBuiltin, false)
	} else if updated.Provider == id {
		_ = c.ActivateProviderEntry(latestEnabled.ID)
	}
	return nil
}

// RemoveProviderEntry deletes a provider entry from ai.json.
func (c *Controller) RemoveProviderEntry(id string) error {
	cfg := c.ProviderConfig()
	entries := orderedProviderEntries(cfg)
	if len(entries) <= 1 {
		return nil
	}
	delete(cfg.Providers, id)
	cfg.ProviderOrder = removeString(append([]string(nil), cfg.ProviderOrder...), id)
	// The active fields still describe the removed provider until a replacement
	// is selected. Do not let orderedProviderEntries reconstruct it from them.
	remaining := slices.DeleteFunc(entries, func(entry ProviderEntry) bool { return entry.ID == id })
	anyEnabled := false
	for _, r := range remaining {
		if r.Enabled {
			anyEnabled = true
			break
		}
	}
	if cfg.Provider == id && len(remaining) > 0 {
		pick := remaining[len(remaining)-1]
		for i := len(remaining) - 1; i >= 0; i-- {
			if remaining[i].Enabled {
				pick = remaining[i]
				break
			}
		}
		cfg.Provider = pick.ID
		cfg.Protocol = pick.Protocol
		cfg.BaseURL = pick.BaseURL
		cfg.APIKey = pick.APIKey
		cfg.Model = pick.Model
	}
	if err := c.SaveProviderConfig(cfg); err != nil {
		return err
	}
	if !anyEnabled {
		_ = c.SetBackendEnabled(model.BackendBuiltin, false)
	}
	c.mu.Lock()
	if c.modelMgrOpen && c.modelMgrIsAPI && c.modelMgrProvID == id {
		c.modelMgrOpen = false
	}
	if c.settingsExpandedProv == id {
		if len(remaining) > 0 {
			c.settingsExpandedProv = remaining[0].ID
		} else {
			c.settingsExpandedProv = ""
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *Controller) syncSettingsFieldsLocked() {
	c.settingsBaseURL = c.providerCfg.BaseURL
	c.settingsAPIKey = c.providerCfg.APIKey
	c.settingsModel = c.providerCfg.Model
}

// BackendsConfig returns a copy of the backend adapter configuration.
func (c *Controller) BackendsConfig() model.AIBackendsConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneBackendsConfig(c.backendsCfg)
}

// SaveBackendsConfig persists and applies the backend adapter configuration.
func (c *Controller) SaveBackendsConfig(cfg model.AIBackendsConfig) error {
	cp := cloneBackendsConfig(cfg)
	c.mu.Lock()
	prev := c.backendsCfg
	c.backendsCfg = cp
	c.ensureValidSelectionLocked()
	toSave := cloneBackendsConfig(c.backendsCfg)
	if err := c.writeJSONFile("ai-backends.json", toSave); err != nil {
		c.backendsCfg = prev
		c.mu.Unlock()
		return err
	}
	for _, kind := range model.AllBackends {
		if kind == model.BackendBuiltin {
			continue
		}
		if prev.Adapters[string(kind)].BinaryPath != cp.Adapters[string(kind)].BinaryPath {
			c.invalidateModelCacheLocked(kind)
			delete(c.backendStatuses, kind)
		} else {
			c.rebuildVisibleModelsLocked(kind)
		}
	}
	configureBackendBinaries(&c.backendsCfg)
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

func isBackendEnabled(cfg model.AIBackendsConfig, kind model.BackendKind) bool {
	if opt, ok := cfg.Adapters[string(kind)]; ok && opt.Enabled != nil {
		return *opt.Enabled
	}
	return kind == model.BackendBuiltin
}

// CanDisableBackend reports whether kind can be disabled while keeping at least one enabled backend.
func (c *Controller) CanDisableBackend(kind model.BackendKind) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.canDisableBackendLocked(kind)
}

func (c *Controller) canDisableBackendLocked(kind model.BackendKind) bool {
	if !isBackendEnabled(c.backendsCfg, kind) {
		return false
	}
	recognized := c.recognizedBackendsLocked()
	enabledCount := 0
	for _, b := range recognized {
		if isBackendEnabled(c.backendsCfg, b) {
			enabledCount++
		}
	}
	return enabledCount > 1
}

// SetBackendEnabled enables or disables a backend while ensuring at least one remains enabled.
func (c *Controller) SetBackendEnabled(kind model.BackendKind, on bool) error {
	c.mu.Lock()
	if !on && !c.canDisableBackendLocked(kind) {
		c.mu.Unlock()
		return errors.New(theme.Tr("至少需要保留一个启用的 AI 后端", "At least one AI backend must remain enabled"))
	}
	prev := cloneBackendsConfig(c.backendsCfg)
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	if on && kind != model.BackendBuiltin {
		opt.Added = true
	}
	val := on
	opt.Enabled = &val
	c.backendsCfg.Adapters[string(kind)] = opt
	c.ensureValidSelectionLocked()
	_, needAnnotRefresh := c.ensureValidAnnotationConfigLocked()
	if err := c.writeJSONFile("ai-backends.json", c.backendsCfg); err != nil {
		c.backendsCfg = prev
		c.mu.Unlock()
		return err
	}
	_, hasOv := c.statusOverrides[kind]
	shouldRefresh := on && c.providerCfg.Enabled && !c.mockResponder && !hasOv && (c.panelProbedOnce || c.settingsProbedOnce)
	canRefreshAnnot := needAnnotRefresh != "" && c.providerCfg.Enabled && !c.mockResponder && (!shouldRefresh || needAnnotRefresh != kind)
	c.mu.Unlock()
	if shouldRefresh {
		c.refreshModelsAsync(kind)
	}
	if canRefreshAnnot {
		c.refreshAnnotationModelsAsync(needAnnotRefresh)
	}
	c.requestRedraw()
	return nil
}

// AddAgentEntry registers and enables a local CLI agent instance (T3 Code style provider onboarding).
func (c *Controller) AddAgentEntry(kind model.BackendKind, displayName string) error {
	if kind == "" || kind == model.BackendBuiltin {
		return errors.New("invalid local agent kind")
	}
	c.mu.Lock()
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	on := true
	opt.Added = true
	opt.Enabled = &on
	opt.Name = strings.TrimSpace(displayName)
	c.backendsCfg.Adapters[string(kind)] = opt
	setCustomCLIBinaryPath(kind, opt.BinaryPath)
	if opt.BinaryPath != "" {
		if st, ok := c.backendStatuses[kind]; ok && st.State == BackendStateMissing {
			delete(c.backendStatuses, kind)
		}
	}
	c.ensureValidSelectionLocked()
	err := c.writeJSONFile("ai-backends.json", c.backendsCfg)
	shouldProbe := !c.mockResponder
	if _, hasOv := c.statusOverrides[kind]; hasOv {
		shouldProbe = false
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if shouldProbe {
		go func() {
			st := ProbeBackend(kind)
			c.mu.Lock()
			c.backendStatuses[kind] = st
			c.ensureValidSelectionLocked()
			_, _ = c.ensureValidAnnotationConfigLocked()
			c.mu.Unlock()
			c.refreshModelsAsync(kind)
			c.requestRedraw()
		}()
	}
	c.requestRedraw()
	return nil
}

// RemoveAgentEntry removes a local CLI agent from the added list.
func (c *Controller) RemoveAgentEntry(kind model.BackendKind) error {
	if kind == model.BackendBuiltin {
		return nil
	}
	c.mu.Lock()
	if isBackendEnabled(c.backendsCfg, kind) && !c.canDisableBackendLocked(kind) {
		c.mu.Unlock()
		return errors.New(theme.Tr("至少需要保留一个启用的 AI 后端", "At least one AI backend must remain enabled"))
	}
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	off := false
	opt.Added = false
	opt.Enabled = &off
	c.backendsCfg.Adapters[string(kind)] = opt
	if c.modelMgrOpen && !c.modelMgrIsAPI && c.modelMgrBackend == kind {
		c.modelMgrOpen = false
	}
	c.resetAgentProbeStateLocked(kind)
	c.invalidateModelCacheLocked(kind)
	c.ensureValidSelectionLocked()
	_, needAnnotRefresh := c.ensureValidAnnotationConfigLocked()
	err := c.writeJSONFile("ai-backends.json", c.backendsCfg)
	canRefreshAnnot := needAnnotRefresh != "" && c.providerCfg.Enabled && !c.mockResponder
	c.mu.Unlock()
	if err == nil && canRefreshAnnot {
		c.refreshAnnotationModelsAsync(needAnnotRefresh)
	}
	c.requestRedraw()
	return err
}

func (c *Controller) resetAgentProbeStateLocked(kind model.BackendKind) {
	if c.settingsAgentProbing != nil {
		delete(c.settingsAgentProbing, kind)
	}
	if c.settingsAgentProbeOK != nil {
		delete(c.settingsAgentProbeOK, kind)
	}
	if c.settingsAgentProbeErr != nil {
		delete(c.settingsAgentProbeErr, kind)
	}
	if c.settingsAgentProbeSeq == nil {
		c.settingsAgentProbeSeq = make(map[model.BackendKind]uint64)
	}
	c.settingsAgentProbeSeq[kind]++
}

// SetBackendLocked sets the locked flag for a backend adapter and persists it.
func (c *Controller) SetBackendLocked(kind model.BackendKind, locked bool) error {
	c.mu.Lock()
	prev := cloneBackendsConfig(c.backendsCfg)
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	opt.Locked = locked
	c.backendsCfg.Adapters[string(kind)] = opt
	if err := c.writeJSONFile("ai-backends.json", c.backendsCfg); err != nil {
		c.backendsCfg = prev
		c.mu.Unlock()
		return err
	}
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

// PromoteBackend enables kind if needed, promotes it to top priority, and selects it.
func (c *Controller) PromoteBackend(kind model.BackendKind) error {
	c.mu.Lock()
	prev := cloneBackendsConfig(c.backendsCfg)
	if c.backendsCfg.Adapters == nil {
		c.backendsCfg.Adapters = make(map[string]model.AIBackendAdapterOptions)
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	if kind != model.BackendBuiltin {
		opt.Added = true
	}
	on := true
	opt.Enabled = &on
	c.backendsCfg.Adapters[string(kind)] = opt

	recognized := c.recognizedBackendsLocked()
	order := c.priorityOrderLocked(recognized)
	nextOrder := make([]model.BackendKind, 0, len(order)+1)
	nextOrder = append(nextOrder, kind)
	for _, b := range order {
		if b != kind {
			nextOrder = append(nextOrder, b)
		}
	}
	c.backendsCfg.Priority = nextOrder
	c.backendsCfg.Selected = kind
	if err := c.writeJSONFile("ai-backends.json", c.backendsCfg); err != nil {
		c.backendsCfg = prev
		c.mu.Unlock()
		return err
	}
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

// EnableMockResponder toggles deterministic offline mock responses for tests and smoke runs.
func (c *Controller) EnableMockResponder(on bool) {
	c.mu.Lock()
	c.mockResponder = on
	c.mu.Unlock()
}

// IsMockEnabled reports whether deterministic mock responses are enabled.
func (c *Controller) IsMockEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.mockResponder
}

// SetMockApprovalFailOnce configures the next approval submission to fail once before succeeding.
func (c *Controller) SetMockApprovalFailOnce(on bool) {
	c.mu.Lock()
	c.mockApprovalFailOnce = on
	c.mu.Unlock()
}

// NewConversation clears the active conversation into a fresh draft and focuses the composer.
func (c *Controller) NewConversation() {
	c.mu.Lock()
	c.saveTabDraftLocked()
	delete(c.tabDrafts, 0)
	delete(c.runs, 0)
	c.currentID = 0
	c.draftPluginMode = false
	c.scrollToBottom = false
	c.scrollToBottomForce = false
	c.draftText = ""
	c.draftRefs = nil
	c.draftSkills = nil
	c.draftAttachments = nil
	c.resetInlineAttachmentStateLocked()
	c.retryDraft = nil
	c.historyOpen = false
	c.lightboxOpen = false
	c.pickIndex = 0
	c.pickerDismissed = false
	c.composerEpoch++
	c.composerHandle.Focus()
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}

// conversationIdle reports whether conv was started at least conversationAgeLimit ago
// and its latest activity is at least conversationIdleLimit ago.
// Conversations saved before CreatedAt/LastActiveAt existed fall back to their ID,
// which is the creation time in Unix milliseconds; other IDs carry no time and never expire.
func conversationIdle(conv *model.Conversation, now time.Time) bool {
	const minTimestampID = 1_000_000_000_000
	var fallback int64
	if conv.ID >= minTimestampID {
		fallback = int64(conv.ID)
	}
	created := conv.CreatedAt
	if created <= 0 {
		created = fallback
	}
	last := conv.LastActiveAt
	if last <= 0 {
		last = created
	}
	if created <= 0 || last <= 0 {
		return false
	}
	return now.Sub(time.UnixMilli(created)) >= conversationAgeLimit &&
		now.Sub(time.UnixMilli(last)) >= conversationIdleLimit
}

// rotateIdleConversationLocked moves an idle conversation to history and starts a
// blank one. Unfinished work (streaming, questions, pending plans, drafts) stays put.
func (c *Controller) rotateIdleConversationLocked() {
	conv := c.findConvLocked(c.currentID)
	if conv == nil || !conversationIdle(conv, time.Now()) ||
		c.historyOpen || c.deckOpen || c.lightboxOpen || c.composerComposing || c.pendingClip != nil ||
		!c.composerDraftEmptyLocked() || c.retryDraft != nil ||
		c.isConvStreamingLocked(conv.ID) || c.hasPendingQuestionLocked() {
		return
	}
	if st := c.runs[conv.ID]; st != nil && st.turn != nil && c.turnActiveLocked(st.turn) {
		return
	}
	c.saveTabDraftLocked()
	delete(c.tabDrafts, 0)
	delete(c.runs, 0)
	c.currentID = 0
	c.draftPluginMode = false
	c.scrollToBottom = false
	c.scrollToBottomForce = false
	c.pickIndex = 0
	c.pickerDismissed = false
	c.persistActiveDraftLocked()
}

// SelectConversation switches to conversation id while isolating per-conversation drafts.
func (c *Controller) SelectConversation(id uint64) {
	c.mu.Lock()
	if id != 0 {
		conv := c.findConvLocked(id)
		if conv == nil || !c.convMatchesActiveNotebookLocked(*conv) {
			c.mu.Unlock()
			return
		}
		// Keep reopen activity with the selection. Rewriting all messages
		// just to update a timestamp makes switching scale with chat history.
		conv.LastActiveAt = time.Now().UnixMilli()
		if c.reopenedAt == nil {
			c.reopenedAt = make(map[uint64]int64)
		}
		c.reopenedAt[id] = conv.LastActiveAt
		c.reopenRev++
	}
	if c.currentID == id {
		c.historyOpen = false
		if id != 0 {
			c.schedulePersistActiveDraftLocked()
			c.scrollToBottom = true
			c.scrollToBottomForce = true
		}
		c.mu.Unlock()
		c.requestRedraw()
		return
	}
	c.saveTabDraftLocked()
	c.currentID = id
	c.scrollToBottom = id != 0
	c.scrollToBottomForce = id != 0
	c.historyOpen = false
	c.lightboxOpen = false
	c.pickIndex = 0
	c.pickerDismissed = false
	td := c.tabDrafts[id]
	c.draftText = td.Text
	c.draftRefs = append([]string(nil), td.Refs...)
	c.draftSkills = append([]string(nil), td.Skills...)
	c.draftAttachments = slices.Clone(td.Attachments)
	c.resetInlineAttachmentStateLocked()
	c.ensureDraftAttachmentTokensLocked()
	if td.Retry != nil {
		cp := *td.Retry
		c.retryDraft = &cp
	} else {
		c.retryDraft = nil
	}
	c.composerEpoch++
	c.composerHandle.Focus()
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}

// OnNotebookSwitched isolates and switches per-notebook conversation selection and drafts
// without interrupting background streaming tasks in other notebooks.
func (c *Controller) OnNotebookSwitched(newRoot string) {
	nextRoot := normalizeNotebookRoot(newRoot)
	c.mu.Lock()
	if nextRoot == c.activeNotebook {
		if c.currentID != 0 && !c.hasConvInActiveNotebookLocked(c.currentID) {
			c.currentID = 0
			c.persistActiveDraftLocked()
		}
		c.mu.Unlock()
		return
	}
	c.saveTabDraftLocked()
	if c.activeNotebook != "" {
		c.notebookStates[c.activeNotebook] = c.currentNotebookStateLocked()
	}
	c.draftSelection = nil
	c.dismissedSel = nil
	c.historyOpen = false
	c.lightboxOpen = false
	c.pickerDismissed = false
	c.pickIndex = 0
	if !c.pickerInjected {
		c.pickerFolder = ""
		c.pickerFolders = nil
		c.pickerPages = nil
		c.pickerSkills = nil
		c.pickerLoading = false
		c.pickerRoot = ""
		c.pickerRefreshed = time.Time{}
		c.pickerRootMtime = time.Time{}
		c.pickerCache.valid = false
	}

	c.activeNotebook = nextRoot
	if nextRoot != "" {
		if st, ok := c.notebookStates[nextRoot]; ok {
			c.applyNotebookStateLocked(st, nextRoot)
		} else {
			c.applyNotebookStateLocked(persistedNotebookSessionState{}, nextRoot)
		}
	} else {
		c.applyNotebookStateLocked(persistedNotebookSessionState{}, "")
	}
	c.saveTabDraftLocked()
	c.scrollToBottom = c.currentID != 0
	c.scrollToBottomForce = c.currentID != 0
	c.composerEpoch++
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) saveTabDraftLocked() {
	var retryCopy *model.SentDraft
	if c.retryDraft != nil {
		cp := *c.retryDraft
		retryCopy = &cp
	}
	c.tabDrafts[c.currentID] = tabDraft{
		Text:        c.draftTextWithPendingAttachmentsLocked(),
		Refs:        append([]string(nil), c.draftRefs...),
		Skills:      append([]string(nil), c.draftSkills...),
		Attachments: slices.Clone(c.draftAttachments),
		Retry:       retryCopy,
	}
}

// Conversations returns a snapshot slice of stored conversations for the active notebook.
func (c *Controller) Conversations() []model.Conversation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []model.Conversation
	for i := range c.convs {
		if c.convMatchesActiveNotebookLocked(c.convs[i]) {
			out = append(out, cloneConversation(c.convs[i]))
		}
	}
	return out
}

// CurrentConversation returns a copy of the active conversation, or nil for a blank new chat.
func (c *Controller) CurrentConversation() *model.Conversation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	conv := c.findConvLocked(c.currentID)
	if conv == nil {
		return nil
	}
	cp := cloneConversation(*conv)
	return &cp
}

// ActiveDraftText returns the current composer draft text.
func (c *Controller) ActiveDraftText() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.draftText
}

// SetDraftText updates the active composer draft text and persists it.
func (c *Controller) SetDraftText(s string) {
	c.mu.Lock()
	c.draftText = s
	c.pickerDismissed = false
	c.pickIndex = 0
	c.saveTabDraftLocked()
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}

// InjectTestFiles populates the reference picker index with synthetic or test file paths.
func (c *Controller) InjectTestFiles(paths []string) {
	foldersSet := make(map[string]struct{})
	pages := make([]string, 0, len(paths))
	skills := make([]model.SkillSpec, 0)
	seenPages := make(map[string]struct{})

	for _, raw := range paths {
		clean := filepath.ToSlash(strings.TrimSpace(raw))
		clean = strings.TrimPrefix(clean, "./")
		if clean == "" {
			continue
		}
		if strings.HasSuffix(clean, "/") {
			dir := strings.TrimSuffix(clean, "/")
			if dir != "" {
				addFolderAncestors(dir, foldersSet)
			}
			continue
		}
		if dir := pathDirSlash(clean); dir != "" && dir != "." {
			addFolderAncestors(dir, foldersSet)
		}
		page := strings.TrimSuffix(clean, ".md")
		if _, dup := seenPages[page]; !dup {
			seenPages[page] = struct{}{}
			pages = append(pages, page)
		}
		if strings.HasSuffix(page, "/SKILL") || page == "SKILL" {
			name := pathBaseSlash(strings.TrimSuffix(page, "SKILL"))
			if name == "" || name == "." {
				name = page
			}
			skills = append(skills, model.SkillSpec{
				ID:          name,
				Name:        name,
				Description: "Workspace skill",
			})
		}
	}

	folders := make([]string, 0, len(foldersSet))
	for f := range foldersSet {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	sort.Strings(pages)

	c.mu.Lock()
	c.pickerFolders = folders
	c.pickerPages = pages
	c.pickerSkills = nil
	for _, sk := range skills {
		c.upsertSkillLocked(sk)
	}
	c.pickerInjected = true
	c.pickerLoading = false
	c.pickerRefreshed = time.Now()
	c.mu.Unlock()
	c.requestRedraw()
}

func addFolderAncestors(dir string, set map[string]struct{}) {
	for dir != "" && dir != "." {
		set[dir] = struct{}{}
		dir = pathDirSlash(dir)
	}
}

func pathDirSlash(p string) string {
	idx := strings.LastIndexByte(p, '/')
	if idx <= 0 {
		return ""
	}
	return p[:idx]
}

func pathBaseSlash(p string) string {
	p = strings.TrimSuffix(p, "/")
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

// SendPrompt submits text (or the current draft when text is empty) as a user prompt.
func (c *Controller) SendPrompt(text string) {
	c.mu.Lock()
	if c.isConvStreamingLocked(c.currentID) || c.hasPendingQuestionLocked() || !c.providerCfg.Enabled {
		c.mu.Unlock()
		return
	}
	if text != "" {
		c.draftText = text
		c.pendingInlineInsert = nil
	} else {
		c.flushPendingInlineInsertLocked()
	}
	original := c.draftText
	question := strings.TrimSpace(original)
	hasAttachments := len(c.draftAttachments) > 0
	if !hasAttachments && (question == "" || question == "@" || question == "/") {
		c.mu.Unlock()
		return
	}
	if hasAttachments && (question == "@" || question == "/") {
		question = ""
	}
	backend := c.selectedBackendLocked()
	var builtinExecCfg model.AIProviderConfig
	if !c.mockResponder && backend != model.BackendBuiltin && !supportsCLI(backend) {
		c.setTurnErrorLocked(c.currentID, theme.Tr("暂不支持此本机 Agent，请选择其他后端。", "This local agent is not supported. Select another backend."), false)
		c.mu.Unlock()
		c.requestRedraw()
		return
	}
	if backend == model.BackendBuiltin && !c.mockResponder {
		builtinExecCfg = c.effectiveBuiltinExecutionConfigLocked()
		if msg, needSettings := validateProviderConfig(builtinExecCfg); msg != "" {
			c.setTurnErrorLocked(c.currentID, msg, needSettings)
			c.mu.Unlock()
			c.requestRedraw()
			return
		}
	}

	if c.currentID == 0 {
		delete(c.tabDrafts, 0)
	}

	refs := append([]string(nil), c.draftRefs...)
	skills := append([]string(nil), c.draftSkills...)
	atts := append([]model.Attachment(nil), c.draftAttachments...)
	existingConv := c.findConvLocked(c.currentID)
	pluginMode := c.draftPluginMode
	if existingConv != nil {
		pluginMode = existingConv.Mode == model.ConvModePlugin
	}
	opt := c.backendsCfg.Adapters[string(backend)]
	nativeTools := supportsCLI(backend)
	if pluginMode {
		nativeTools = true
	}
	attachmentText, images, err := c.prepareAttachments(atts, backend == model.BackendBuiltin, nativeTools)
	if err != nil {
		c.setTurnErrorLocked(c.currentID, err.Error(), false)
		c.mu.Unlock()
		c.requestRedraw()
		return
	}
	var sel *EditorSelection
	if c.draftSelection != nil && !c.fullscreen {
		cp := *c.draftSelection
		sel = &cp
	}
	var scope notebookScope
	if existingConv != nil && existingConv.Notebook != "" {
		scope = scopeForNotebook(c.host, existingConv.Notebook)
		scope.originPage = existingConv.OriginPage
		scope.pageSwitched = conversationPageSwitched(existingConv, scope.page)
	} else {
		scope = captureNotebook(c.host)
		if existingConv == nil {
			scope.originPage = scope.page
			scope.pageSwitched = false
		} else {
			scope.originPage = existingConv.OriginPage
			scope.pageSwitched = conversationPageSwitched(existingConv, scope.page)
		}
	}
	var ctxBuf strings.Builder
	var shownBuf strings.Builder
	notebook, _ := scope.open(c.host)
	if notebook != nil {
		defer notebook.Close()
	}
	activePageReferenced := false
	for _, ref := range refs {
		page := referencePageID(scope.root, ref)
		if page != "" && page == scope.page {
			activePageReferenced = true
		}
		filename, err := noteFilename(page)
		if notebook == nil || err != nil {
			c.setTurnErrorLocked(c.currentID, theme.Tr("请移除无法读取或属于其他笔记本的引用。", "Remove unavailable or out-of-notebook references."), false)
			c.mu.Unlock()
			c.requestRedraw()
			return
		}
		md, err := readNotebookNote(context.Background(), notebook, filename)
		if err != nil {
			c.setTurnErrorLocked(c.currentID, theme.Tr("附件无法读取，请移除后重试。", "An attachment could not be read. Remove it and try again."), false)
			c.mu.Unlock()
			c.requestRedraw()
			return
		}
		shownBuf.WriteString("@" + page + " ")
		ctxBuf.WriteString(fmt.Sprintf(theme.Tr("\n\n# 引用文件：%s（pageId: %s）\n\n%s", "\n\n# Referenced file: %s (pageId: %s)\n\n%s"), page, page, md))
	}
	if sel != nil {
		page, err := notePageID(scope.root, sel.NotePath)
		if err == nil && notebook != nil {
			name, _ := noteFilename(page)
			_, err = inspectNote(notebook, name)
		}
		if err != nil || notebook == nil {
			c.setTurnErrorLocked(c.currentID, theme.Tr("选区不在当前授权笔记本内，请移除后重试。", "The selection is outside the authorized notebook. Remove it and try again."), false)
			c.mu.Unlock()
			c.requestRedraw()
			return
		}
		id := sel.identity()
		c.dismissedSel = &id
	}
	c.draftRefs = nil
	c.draftSkills = nil
	c.draftAttachments = nil
	c.resetInlineAttachmentStateLocked()
	c.draftSelection = nil
	if c.lightboxOpen && c.lightboxSource.isDraft {
		c.lightboxOpen = false
	}
	ctxBuf.WriteString(attachmentText)
	if sel != nil {
		markerText := selectionExcerpt(sel, 16)
		if sel.IsMindMap && strings.TrimSpace(sel.MindMapMessageLabel) != "" {
			markerText = sel.MindMapMessageLabel
		}
		marker := "「" + markerText + "」 "
		shownBuf.WriteString(marker)

		noteName := filepath.Base(sel.NotePath)
		if noteName == "" || noteName == "." || noteName == string(filepath.Separator) {
			noteName = theme.Tr("当前笔记", "current note")
		}
		if sel.IsMindMap {
			ctxBuf.WriteString(formatMindMapSelectionContext(noteName, sel))
		} else {
			var lineLabel string
			if sel.StartLine == sel.EndLine {
				lineLabel = fmt.Sprintf(theme.Tr("第 %d 段", "paragraph %d"), sel.StartLine)
			} else {
				lineLabel = fmt.Sprintf(theme.Tr("第 %d–%d 段", "paragraphs %d–%d"), sel.StartLine, sel.EndLine)
			}
			ctxBuf.WriteString(fmt.Sprintf(theme.Tr("\n\n# 用户选中的内容（来自 %s，%s）\n\n%s", "\n\n# User selection (from %s, %s)\n\n%s"), noteName, lineLabel, sel.Markdown))
		}
	}
	for _, sk := range skills {
		shownBuf.WriteString("/")
		shownBuf.WriteString(sk)
		shownBuf.WriteByte(' ')
		if spec, ok := c.findSkillLocked(sk); ok && spec.Content != "" {
			ctxBuf.WriteString(fmt.Sprintf(theme.Tr("\n\n# 用户调用的 Skill：%s\n\n%s", "\n\n# Skill the user called: %s\n\n%s"), sk, spec.Content))
		}
	}

	content := question
	if shownBuf.Len() > 0 {
		if question == "" {
			content = strings.TrimSpace(shownBuf.String())
		} else {
			content = shownBuf.String() + question
		}
	}

	retryMatch := c.retryDraft != nil &&
		c.canRetryDraftLocked(c.retryDraft) &&
		c.retryDraft.Text == original &&
		slicesEqual(c.retryDraft.Refs, refs) &&
		slicesEqual(c.retryDraft.Skills, skills) &&
		slices.Equal(c.retryDraft.Attachments, atts) &&
		sel == nil

	isFirstTurn := existingConv == nil || (retryMatch && c.retryDraft.MessageIndex == 0)
	if isFirstTurn && !pluginMode && notebook != nil && scope.page != "" && !activePageReferenced {
		if activeCtx := formatInitialActivePageContext(notebook, scope.page); activeCtx != "" {
			ctxBuf.WriteString(activeCtx)
		}
	}

	var sentDraft *model.SentDraft
	if retryMatch {
		cp := *c.retryDraft
		sentDraft = &cp
		conv := c.findConvLocked(c.currentID)
		conv.Messages[cp.MessageIndex].Context = ctxBuf.String()
		conv.Messages[cp.MessageIndex].ActivePage = scope.page
		if conv.Notebook == "" && scope.root != "" {
			conv.Notebook = normalizeNotebookRoot(scope.root)
		}
		conv.LastActiveAt = time.Now().UnixMilli()
		c.persistChatsLocked()
	} else {
		isNewConv := c.currentID == 0
		c.pushMessageLocked(model.ChatMessage{
			Role:                "user",
			Content:             content,
			Context:             ctxBuf.String(),
			Refs:                refs,
			Skills:              skills,
			ActivePage:          scope.page,
			Attachments:         atts,
			AttachmentsSeparate: true,
		})
		conv := c.findConvLocked(c.currentID)
		if conv != nil {
			changedScope := false
			if isNewConv {
				conv.Notebook = normalizeNotebookRoot(scope.root)
				conv.OriginPage = scope.page
				changedScope = true
			} else if conv.Notebook == "" && scope.root != "" {
				conv.Notebook = normalizeNotebookRoot(scope.root)
				changedScope = true
			}
			if changedScope {
				c.persistChatsLocked()
			}
			if len(conv.Messages) > 0 {
				sentDraft = &model.SentDraft{
					Text:         original,
					Refs:         refs,
					Skills:       skills,
					Attachments:  atts,
					Conversation: conv.ID,
					MessageIndex: len(conv.Messages) - 1,
				}
			}
		}
	}

	delete(c.runs, 0)
	c.retryDraft = nil
	c.draftText = ""
	c.pickerDismissed = false
	c.pickIndex = 0
	c.saveTabDraftLocked()
	c.persistActiveDraftLocked()

	isMock := c.mockResponder
	convID := c.currentID
	st := c.ensureRunStateLocked(convID)
	st.sentDraft = sentDraft
	st.sentSelection = sel
	st.turnError = ""
	st.turnErrorSettings = false
	var turn *assistantTurn
	if !isMock {
		ctx, cancel := context.WithCancel(context.Background())
		c.streamSerial++
		conv := c.findConvLocked(convID)
		turnPluginMode := conv != nil && conv.Mode == model.ConvModePlugin
		turnNativeTools := nativeTools || turnPluginMode
		_, effThinking := c.modelThinkingStateLocked(backend, c.effectiveBackendModelLocked(backend), c.backendThinkingLocked(backend))
		turn = &assistantTurn{
			ctx: ctx, cancel: cancel, notebookScope: scope, convID: convID, serial: c.streamSerial,
			cfg: builtinExecCfg, thinking: effThinking,
			nativeTools: turnNativeTools, pluginMode: turnPluginMode, attachmentImages: images, deepUI: c.deepAI, webSearch: c.webSearch,
			userIndex: st.sentDraft.MessageIndex, historyEnd: len(conv.Messages), questionIndex: -1,
		}
		if backend != model.BackendBuiltin {
			if cliPath, ok := resolveConfiguredCLIBinary(string(backend), opt.BinaryPath); ok {
				turn.cliPath = cliPath
			}
		}
		st.turn = turn
		st.serial = turn.serial
		st.streaming = true
		st.resetPartialLocked()
	}
	// 新一轮开始：回到底部并持续跟随，直到用户主动上滑或展开查看旧内容。
	c.scrollToBottom = true
	c.scrollToBottomForce = true
	c.mu.Unlock()

	c.requestRedraw()
	if isMock {
		c.startMockTurn(convID, question)
		return
	}
	if backend == model.BackendBuiltin {
		c.startBuiltinTurn(turn, 0)
	} else {
		c.startExternalTurn(turn, backend)
	}
}

// IsStreaming reports whether the active conversation has an AI response turn in progress.
func (c *Controller) IsStreaming() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isConvStreamingLocked(c.currentID)
}

// StopStreaming cancels any in-flight AI response on the active conversation and preserves partial output.
func (c *Controller) StopStreaming() {
	c.mu.Lock()
	c.stopConvStreamingLocked(c.currentID)
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) stopAllStreamingLocked() {
	ids := make([]uint64, 0, len(c.runs))
	for id := range c.runs {
		ids = append(ids, id)
	}
	for _, id := range ids {
		c.stopConvStreamingLocked(id)
	}
}

func (c *Controller) stopConvStreamingLocked(convID uint64) {
	st := c.runs[convID]
	wasBusy := (st != nil && st.streaming) || c.hasPendingQuestionForConvLocked(convID)
	if wasBusy && convID != 0 {
		c.recordTurnOutcomeForConvLocked(convID, "stopped")
	}
	c.finishConvTurnLocked(convID)
	if st == nil {
		return
	}
	st.sentDraft = nil
	st.sentSelection = nil
	st.streaming = false
	st.serial++
	if convID == c.currentID {
		c.clearStreamRedrawLocked()
	}
	partial := st.partialTextSnapshotLocked()
	partialThink := strings.TrimSpace(st.partialThinkSnapshotLocked())
	var partialSteps []model.ProcessStep
	if len(st.partialSteps) > 0 {
		partialSteps = append([]model.ProcessStep(nil), st.partialSteps...)
	}
	if partialThink != "" {
		partialSteps = append(partialSteps, model.ProcessStep{
			Title:  theme.Tr("思考过程", "Thinking"),
			Detail: partialThink,
			Done:   true,
		})
	}
	st.resetPartialLocked()
	if (strings.TrimSpace(partial) != "" || len(partialSteps) > 0) && convID != 0 {
		c.pushMessageToConvLocked(convID, model.ChatMessage{
			Role:    "assistant",
			Content: partial,
			Process: partialSteps,
		})
	}
}

func (c *Controller) pushMessageLocked(msg model.ChatMessage) {
	if c.currentID == 0 {
		nowMs := time.Now().UnixMilli()
		id := uint64(nowMs)
		if id == 0 {
			id = 1
		}
		for c.hasConvLocked(id) {
			id++
		}
		title := conversationTitleFromMessage(msg)
		mode := ""
		if c.draftPluginMode {
			mode = model.ConvModePlugin
			c.draftPluginMode = false
		}
		conv := model.Conversation{
			ID:        id,
			Title:     title,
			Mode:      mode,
			Notebook:  c.activeNotebook,
			Backend:   c.selectedBackendLocked(),
			CreatedAt: nowMs,
		}
		c.convs = append([]model.Conversation{conv}, c.convs...)
		c.currentID = id
	}
	c.pushMessageToConvLocked(c.currentID, msg)
}

func (c *Controller) pushMessageToConvLocked(convID uint64, msg model.ChatMessage) {
	if conv := c.findConvLocked(convID); conv != nil {
		conv.Messages = append(conv.Messages, msg)
		conv.LastActiveAt = time.Now().UnixMilli()
	}
	c.persistChatsLocked()
}

func (c *Controller) recordTurnOutcomeForConvLocked(convID uint64, outcome string) {
	conv := c.findConvLocked(convID)
	if conv == nil {
		return
	}
	conv.Messages = append(conv.Messages, model.ChatMessage{
		Role:    "turn_outcome",
		Content: outcome,
	})
	conv.LastActiveAt = time.Now().UnixMilli()
	c.persistChatsLocked()
}

func (c *Controller) turnActiveLocked(turn *assistantTurn) bool {
	if turn == nil || turn.ctx.Err() != nil || !c.providerCfg.Enabled {
		return false
	}
	st := c.runs[turn.convID]
	return st != nil && st.turn == turn && st.serial == turn.serial
}

func (c *Controller) finishConvTurnLocked(convID uint64) {
	if st := c.runs[convID]; st != nil && st.turn != nil {
		st.turn.cancel()
		st.turn = nil
	}
}

func (c *Controller) runStateLocked(convID uint64) *convRunState {
	return c.runs[convID]
}

func (c *Controller) ensureRunStateLocked(convID uint64) *convRunState {
	st := c.runs[convID]
	if st == nil {
		st = &convRunState{}
		c.runs[convID] = st
	}
	return st
}

func (c *Controller) isConvStreamingLocked(convID uint64) bool {
	st := c.runs[convID]
	return st != nil && st.streaming
}

func (c *Controller) setTurnErrorLocked(convID uint64, msg string, settings bool) {
	st := c.ensureRunStateLocked(convID)
	st.turnError = msg
	st.turnErrorSettings = settings
}

func (c *Controller) clearTurnErrorLocked(convID uint64) {
	if st := c.runs[convID]; st != nil {
		st.turnError = ""
		st.turnErrorSettings = false
	}
}

func (c *Controller) hasPendingQuestionLocked() bool {
	return c.hasPendingQuestionForConvLocked(c.currentID)
}

func (c *Controller) hasPendingQuestionForConvLocked(convID uint64) bool {
	if st := c.runs[convID]; st != nil && c.turnActiveLocked(st.turn) && st.turn.questionIndex >= 0 {
		return true
	}
	if !c.mockResponder {
		return false
	}
	conv := c.findConvLocked(convID)
	if conv == nil {
		return false
	}
	for i := len(conv.Messages) - 1; i >= 0; i-- {
		m := conv.Messages[i]
		if m.Role == "user" || m.Role == "turn_outcome" {
			break
		}
		if m.Question != nil && !m.Question.Submitted {
			return true
		}
	}
	return false
}

// HasComposerDraft includes attachments, references and skills even when the input is blank.
func (c *Controller) HasComposerDraft() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.composerDraftEmptyLocked()
}

func (c *Controller) composerDraftEmptyLocked() bool {
	return c.draftText == "" && len(c.draftRefs) == 0 && len(c.draftSkills) == 0 && len(c.draftAttachments) == 0
}

func (c *Controller) canRetryDraftLocked(draft *model.SentDraft) bool {
	if draft.Conversation != c.currentID {
		return false
	}
	conv := c.findConvLocked(draft.Conversation)
	if conv == nil || draft.MessageIndex < 0 || draft.MessageIndex >= len(conv.Messages) {
		return false
	}
	for i := len(conv.Messages) - 1; i >= draft.MessageIndex; i-- {
		if msg := conv.Messages[i]; msg.Role == "user" {
			return i == draft.MessageIndex && slices.Equal(msg.Attachments, draft.Attachments)
		}
	}
	return false
}

func (c *Controller) restoreFailedDraftForConvLocked(convID uint64) {
	st := c.runs[convID]
	if st == nil || st.sentDraft == nil {
		return
	}
	draft := *st.sentDraft
	st.sentDraft = nil
	sentSel := st.sentSelection
	st.sentSelection = nil
	conv := c.findConvLocked(draft.Conversation)
	if c.currentID == draft.Conversation && c.composerDraftEmptyLocked() {
		if conv != nil && draft.MessageIndex >= 0 && len(conv.Messages) == draft.MessageIndex+1 {
			conv.Messages = conv.Messages[:len(conv.Messages)-1]
			c.persistChatsLocked()
		} else {
			cp := draft
			c.retryDraft = &cp
		}
		c.draftText = draft.Text
		c.draftRefs = append([]string(nil), draft.Refs...)
		c.draftSkills = append([]string(nil), draft.Skills...)
		c.draftAttachments = slices.Clone(draft.Attachments)
		c.resetInlineAttachmentStateLocked()
		c.ensureDraftAttachmentTokensLocked()
		if sentSel != nil && c.draftSelection == nil {
			c.draftSelection = sentSel
			c.dismissedSel = nil
		}
		c.composerEpoch++
		c.saveTabDraftLocked()
		c.persistActiveDraftLocked()
		return
	}
	c.deferredDrafts = append(c.deferredDrafts, draft)
	c.persistFailedDraftsLocked()
}

func (c *Controller) convMatchesNotebookLocked(conv model.Conversation, notebookRoot string) bool {
	// Both sides are normalized when loaded, created or switched. Never
	// resolve symlinks per row while rendering the notebook's chat history.
	return conv.Notebook == notebookRoot
}

func (c *Controller) convMatchesActiveNotebookLocked(conv model.Conversation) bool {
	return c.convMatchesNotebookLocked(conv, c.activeNotebook)
}

func (c *Controller) hasConvInActiveNotebookLocked(id uint64) bool {
	conv := c.findConvLocked(id)
	return conv != nil && c.convMatchesActiveNotebookLocked(*conv)
}

func tabDraftEmpty(td tabDraft) bool {
	return td.Text == "" && len(td.Refs) == 0 && len(td.Skills) == 0 && len(td.Attachments) == 0 && td.Retry == nil
}

func persistedTabDraftEmpty(td persistedTabDraft) bool {
	return td.Text == "" && len(td.Refs) == 0 && len(td.Skills) == 0 && len(td.Attachments) == 0 && td.Retry == nil
}

func clonePersistedTabDrafts(src map[uint64]persistedTabDraft) map[uint64]persistedTabDraft {
	if len(src) == 0 {
		return nil
	}
	out := make(map[uint64]persistedTabDraft, len(src))
	for id, td := range src {
		if persistedTabDraftEmpty(td) {
			continue
		}
		out[id] = persistedTabDraft{
			Text:        td.Text,
			Refs:        append([]string(nil), td.Refs...),
			Skills:      append([]string(nil), td.Skills...),
			Attachments: slices.Clone(td.Attachments),
			Retry:       cloneSentDraft(td.Retry),
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c *Controller) currentNotebookStateLocked() persistedNotebookSessionState {
	var convPtr *uint64
	if c.currentID != 0 {
		id := c.currentID
		convPtr = &id
	}
	var savedTabs map[uint64]persistedTabDraft
	for id, td := range c.tabDrafts {
		if id == c.currentID || tabDraftEmpty(td) {
			continue
		}
		if id != 0 && !c.hasConvInActiveNotebookLocked(id) {
			continue
		}
		if savedTabs == nil {
			savedTabs = make(map[uint64]persistedTabDraft)
		}
		savedTabs[id] = persistedTabDraft{
			Text:        td.Text,
			Refs:        append([]string(nil), td.Refs...),
			Skills:      append([]string(nil), td.Skills...),
			Attachments: slices.Clone(td.Attachments),
			Retry:       cloneSentDraft(td.Retry),
		}
	}
	return persistedNotebookSessionState{
		Conversation: convPtr,
		Text:         c.draftTextWithPendingAttachmentsLocked(),
		Refs:         append([]string(nil), c.draftRefs...),
		Skills:       append([]string(nil), c.draftSkills...),
		Attachments:  slices.Clone(c.draftAttachments),
		Retry:        cloneSentDraft(c.retryDraft),
		PluginMode:   c.currentID == 0 && c.draftPluginMode,
		TabDrafts:    savedTabs,
	}
}

func (c *Controller) sanitizeNotebookStateLocked(root string, st persistedNotebookSessionState) persistedNotebookSessionState {
	var convPtr *uint64
	if st.Conversation != nil && *st.Conversation != 0 {
		if conv := c.findConvLocked(*st.Conversation); conv != nil && c.convMatchesNotebookLocked(*conv, root) {
			id := *st.Conversation
			convPtr = &id
		}
	}
	var retry *model.SentDraft
	if st.Retry != nil && convPtr != nil && st.Retry.Conversation == *convPtr {
		retry = cloneSentDraft(st.Retry)
	}
	var cleanTabs map[uint64]persistedTabDraft
	for id, td := range st.TabDrafts {
		if persistedTabDraftEmpty(td) {
			continue
		}
		if id != 0 {
			conv := c.findConvLocked(id)
			if conv == nil || !c.convMatchesNotebookLocked(*conv, root) {
				continue
			}
		}
		var tdRetry *model.SentDraft
		if td.Retry != nil && id != 0 && td.Retry.Conversation == id {
			tdRetry = cloneSentDraft(td.Retry)
		}
		clean := persistedTabDraft{
			Text:        td.Text,
			Refs:        append([]string(nil), td.Refs...),
			Skills:      append([]string(nil), td.Skills...),
			Attachments: slices.Clone(td.Attachments),
			Retry:       tdRetry,
		}
		if persistedTabDraftEmpty(clean) {
			continue
		}
		if cleanTabs == nil {
			cleanTabs = make(map[uint64]persistedTabDraft)
		}
		cleanTabs[id] = clean
	}
	return persistedNotebookSessionState{
		Conversation: convPtr,
		Text:         st.Text,
		Refs:         append([]string(nil), st.Refs...),
		Skills:       append([]string(nil), st.Skills...),
		Attachments:  slices.Clone(st.Attachments),
		Retry:        retry,
		PluginMode:   convPtr == nil && st.PluginMode,
		TabDrafts:    cleanTabs,
	}
}

func (c *Controller) applyNotebookStateLocked(st persistedNotebookSessionState, root string) {
	clean := c.sanitizeNotebookStateLocked(root, st)
	if clean.Conversation != nil {
		c.currentID = *clean.Conversation
	} else {
		c.currentID = 0
	}
	c.draftText = clean.Text
	c.draftRefs = append([]string(nil), clean.Refs...)
	c.draftSkills = append([]string(nil), clean.Skills...)
	c.draftAttachments = slices.Clone(clean.Attachments)
	c.resetInlineAttachmentStateLocked()
	c.ensureDraftAttachmentTokensLocked()
	c.retryDraft = cloneSentDraft(clean.Retry)
	c.draftPluginMode = c.currentID == 0 && clean.PluginMode
	c.tabDrafts = make(map[uint64]tabDraft, len(clean.TabDrafts)+1)
	for id, td := range clean.TabDrafts {
		c.tabDrafts[id] = tabDraft{
			Text:        td.Text,
			Refs:        append([]string(nil), td.Refs...),
			Skills:      append([]string(nil), td.Skills...),
			Attachments: slices.Clone(td.Attachments),
			Retry:       cloneSentDraft(td.Retry),
		}
	}
	c.saveTabDraftLocked()
}

func (c *Controller) inferLegacyConversationNotebooksLocked(byNotebook map[string]persistedNotebookSessionState) bool {
	var known []string
	seen := make(map[string]bool)
	// Many conversations share one root. Limit filesystem resolution to
	// once per distinct path for this restore, never across notebook changes.
	roots := make(map[string]string)
	normalize := func(raw string) string {
		if norm, ok := roots[raw]; ok {
			return norm
		}
		norm := normalizeNotebookRoot(raw)
		roots[raw] = norm
		return norm
	}
	addKnown := func(raw string) {
		norm := normalize(raw)
		if norm != "" && !seen[norm] {
			seen[norm] = true
			known = append(known, norm)
		}
	}
	if c.host != nil {
		addKnown(c.host.ActiveNotebook())
		for _, nb := range c.host.Notebooks() {
			addKnown(nb)
		}
	}
	for k := range byNotebook {
		addKnown(k)
	}
	for i := range c.convs {
		addKnown(c.convs[i].Notebook)
	}

	changed := false
	for i := range c.convs {
		conv := &c.convs[i]
		if conv.Notebook != "" {
			norm := normalize(conv.Notebook)
			if norm != conv.Notebook {
				conv.Notebook = norm
				changed = true
			}
			continue
		}
		if inferred := inferNotebookFromConversation(*conv, known); inferred != "" {
			conv.Notebook = inferred
			addKnown(inferred)
			changed = true
		}
	}
	return changed
}

func inferNotebookFromConversation(conv model.Conversation, known []string) string {
	for _, m := range conv.Messages {
		for _, s := range m.Sources {
			for _, nb := range known {
				if pathInsideNotebookRoot(nb, s.Path) {
					return nb
				}
			}
		}
		for _, ref := range m.Refs {
			for _, nb := range known {
				if pathInsideNotebookRoot(nb, ref) {
					return nb
				}
			}
		}
	}
	return ""
}

func pathInsideNotebookRoot(root, abs string) bool {
	if root == "" || !filepath.IsAbs(abs) {
		return false
	}
	normAbs := normalizeNotebookRoot(abs)
	if rel, err := filepath.Rel(root, normAbs); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(abs))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func cloneSentDraft(d *model.SentDraft) *model.SentDraft {
	if d == nil {
		return nil
	}
	cp := *d
	cp.Refs = append([]string(nil), d.Refs...)
	cp.Skills = append([]string(nil), d.Skills...)
	cp.Attachments = slices.Clone(d.Attachments)
	return &cp
}

func cloneNotebookSessionState(st persistedNotebookSessionState) persistedNotebookSessionState {
	var convPtr *uint64
	if st.Conversation != nil {
		id := *st.Conversation
		convPtr = &id
	}
	return persistedNotebookSessionState{
		Conversation: convPtr,
		Text:         st.Text,
		Refs:         append([]string(nil), st.Refs...),
		Skills:       append([]string(nil), st.Skills...),
		Attachments:  slices.Clone(st.Attachments),
		Retry:        cloneSentDraft(st.Retry),
		PluginMode:   st.PluginMode,
		TabDrafts:    clonePersistedTabDrafts(st.TabDrafts),
	}
}

func (c *Controller) activeRootLocked() string {
	if c.host == nil {
		return ""
	}
	if root := strings.TrimSpace(c.host.ActiveNotebook()); root != "" {
		return root
	}
	if nbs := c.host.Notebooks(); len(nbs) > 0 {
		return nbs[0]
	}
	return ""
}

func (c *Controller) activePageLocked(root string) string {
	if c.host == nil {
		return ""
	}
	canonical, err := AuthorizedNotebookRoot(c.host, root)
	if err != nil {
		return ""
	}
	page, _ := notePageID(canonical, c.host.ActiveNotePath())
	return page
}

func (c *Controller) readPageContentLocked(root, page string) string {
	canonical, err := AuthorizedNotebookRoot(c.host, root)
	if err != nil {
		return ""
	}
	dir, err := openNotebook(canonical)
	if err != nil {
		return ""
	}
	defer dir.Close()
	name, err := noteFilename(page)
	if err != nil {
		return ""
	}
	body, _ := readNotebookNote(context.Background(), dir, name)
	return body
}

func (c *Controller) upsertSkillLocked(spec model.SkillSpec) {
	for i := range c.pickerSkills {
		if c.pickerSkills[i].ID == spec.ID || c.pickerSkills[i].Name == spec.Name {
			c.pickerSkills[i] = spec
			return
		}
	}
	c.pickerSkills = append(c.pickerSkills, spec)
}

func (c *Controller) findSkillLocked(name string) (model.SkillSpec, bool) {
	for _, s := range c.pickerSkills {
		if s.ID == name || s.Name == name {
			return s, true
		}
	}
	return model.SkillSpec{}, false
}

type cachedSkillEntry struct {
	fileMtime time.Time
	dirMtime  time.Time
	spec      model.SkillSpec
}

func (c *Controller) refreshPickerIfNeeded() {
	c.mu.Lock()
	tok, active := activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	if !c.pickerInjected && active && strings.HasPrefix(tok, "/") {
		selected := c.selectedBackendLocked()
		c.mu.Unlock()
		c.ensureBackendCommandsAsync(selected, false)
		c.mu.Lock()
		tok, active = activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	}
	if c.pickerInjected || c.host == nil {
		c.mu.Unlock()
		return
	}
	// Only @, / and restored skill references need a notebook scan.
	if !active && len(c.draftSkills) == 0 {
		c.mu.Unlock()
		return
	}
	root := c.activeRootLocked()
	if root == "" {
		c.mu.Unlock()
		return
	}
	rootChanged := c.pickerRoot != root
	if !rootChanged && c.pickerLoading {
		c.mu.Unlock()
		return
	}
	if !rootChanged && !c.pickerRefreshed.IsZero() && time.Since(c.pickerRefreshed) < pickerRefreshCooldown {
		c.mu.Unlock()
		return
	}
	prevSkillCache := make(map[string]cachedSkillEntry, len(c.pickerSkillCache))
	for k, v := range c.pickerSkillCache {
		prevSkillCache[k] = v
	}
	prevRootMtime := c.pickerRootMtime
	if rootChanged {
		c.pickerFolder = ""
		c.pickerFolders = nil
		c.pickerPages = nil
		c.pickerSkills = nil
		c.pickerRootMtime = time.Time{}
		c.pickerRefreshed = time.Time{}
		c.pickerCache.valid = false
		prevRootMtime = time.Time{}
		prevSkillCache = make(map[string]cachedSkillEntry)
	}
	prevHasData := !rootChanged && (len(c.pickerPages) > 0 || len(c.pickerFolders) > 0)
	prevFolders := append([]string(nil), c.pickerFolders...)
	prevPages := append([]string(nil), c.pickerPages...)
	c.pickerRefreshGen++
	refreshGen := c.pickerRefreshGen
	c.pickerLoading = true
	c.pickerRoot = root
	host := c.host
	c.mu.Unlock()

	go func() {
		rootInfo, rootStatErr := os.Stat(root)
		entries, err := host.ListNotebookFiles(root)
		foldersSet := make(map[string]struct{})
		var pages []string
		var skills []model.SkillSpec
		nextSkillCache := make(map[string]cachedSkillEntry)
		skillsChanged := false

		var walk func(list []model.FileEntry)
		walk = func(list []model.FileEntry) {
			for _, ent := range list {
				rel, rerr := filepath.Rel(root, ent.Path)
				if rerr != nil {
					continue
				}
				slash := filepath.ToSlash(rel)
				if ent.IsDir {
					foldersSet[slash] = struct{}{}
					walk(ent.Children)
				} else if ent.IsMarkdown || strings.HasSuffix(strings.ToLower(ent.RawName), ".md") {
					page := strings.TrimSuffix(slash, ".md")
					pages = append(pages, page)
					if strings.HasSuffix(page, "/SKILL") || page == "SKILL" {
						fileInfo, ferr := os.Stat(ent.Path)
						dirInfo, derr := os.Stat(filepath.Dir(ent.Path))
						if cached, ok := prevSkillCache[ent.Path]; ok && ferr == nil && derr == nil &&
							cached.fileMtime.Equal(fileInfo.ModTime()) && cached.dirMtime.Equal(dirInfo.ModTime()) {
							skills = append(skills, cached.spec)
							nextSkillCache[ent.Path] = cached
							continue
						}
						if txt, rErr := host.ReadNote(ent.Path); rErr == nil {
							spec := parseSkillMarkdown(page, txt)
							skills = append(skills, spec)
							entry := cachedSkillEntry{spec: spec}
							if ferr == nil {
								entry.fileMtime = fileInfo.ModTime()
							}
							if derr == nil {
								entry.dirMtime = dirInfo.ModTime()
							}
							nextSkillCache[ent.Path] = entry
							skillsChanged = true
						}
					}
				}
			}
		}
		if err == nil {
			walk(entries)
		}
		if len(nextSkillCache) != len(prevSkillCache) {
			skillsChanged = true
		}
		folders := make([]string, 0, len(foldersSet))
		for f := range foldersSet {
			folders = append(folders, f)
		}
		sort.Strings(folders)
		sort.Strings(pages)

		listsChanged := !prevHasData || !slicesEqual(prevFolders, folders) || !slicesEqual(prevPages, pages)
		rootMtimeUnchanged := rootStatErr == nil && !prevRootMtime.IsZero() && rootInfo.ModTime().Equal(prevRootMtime)
		changed := listsChanged || skillsChanged || !rootMtimeUnchanged

		c.mu.Lock()
		if !c.pickerInjected && c.pickerRoot == root && c.pickerRefreshGen == refreshGen {
			if err == nil {
				if listsChanged {
					c.pickerFolders = folders
					c.pickerPages = pages
					c.pickerCache.valid = false
				}
				if skillsChanged || !prevHasData {
					c.pickerSkills = nil
					for _, sk := range skills {
						c.upsertSkillLocked(sk)
					}
					c.pickerCache.valid = false
				}
				c.pickerSkillCache = nextSkillCache
				if rootStatErr == nil {
					c.pickerRootMtime = rootInfo.ModTime()
				}
				c.pickerRefreshed = time.Now()
			}
			c.pickerLoading = false
		}
		c.mu.Unlock()
		if err == nil && changed {
			c.requestRedraw()
		}
	}()
}

func parseSkillMarkdown(page, body string) model.SkillSpec {
	name := pathBaseSlash(strings.TrimSuffix(page, "SKILL"))
	if name == "" || name == "." {
		name = page
	}
	fmName, fmDesc := parseSkillFrontmatter(body)
	if fmName != "" {
		name = fmName
	}
	return model.SkillSpec{ID: name, Name: name, Description: fmDesc, Content: body}
}

func parseSkillFrontmatter(body string) (name, desc string) {
	normalized := strings.TrimPrefix(body, "\uFEFF")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	var fmLines []string
	if start < len(lines) && strings.TrimSpace(lines[start]) == "---" {
		end := -1
		for i := start + 1; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if t == "---" || t == "..." {
				end = i
				break
			}
		}
		if end > start {
			fmLines = lines[start+1 : end]
		}
	}
	if len(fmLines) == 0 {
		return "", ""
	}

	for i := 0; i < len(fmLines); i++ {
		raw := fmLines[i]
		if len(raw) == 0 || raw[0] == ' ' || raw[0] == '\t' || strings.HasPrefix(strings.TrimSpace(raw), "#") {
			continue
		}
		key, rest, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key != "name" && key != "description" {
			continue
		}
		val, nextIdx := readYAMLFrontmatterValue(fmLines, i, strings.TrimSpace(rest))
		i = nextIdx
		val = collapseSkillInlineText(val)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			desc = val
		}
	}
	return name, desc
}

func readYAMLFrontmatterValue(lines []string, idx int, first string) (string, int) {
	if isYAMLBlockScalarHeader(first) {
		var parts []string
		j := idx + 1
		for j < len(lines) {
			line := lines[j]
			if strings.TrimSpace(line) == "" {
				j++
				continue
			}
			if line[0] != ' ' && line[0] != '\t' {
				break
			}
			parts = append(parts, strings.TrimSpace(line))
			j++
		}
		return strings.Join(parts, " "), j - 1
	}

	if first == "" {
		var parts []string
		j := idx + 1
		for j < len(lines) {
			line := lines[j]
			if strings.TrimSpace(line) == "" {
				j++
				continue
			}
			if line[0] != ' ' && line[0] != '\t' {
				break
			}
			parts = append(parts, strings.TrimSpace(line))
			j++
		}
		return unquoteYAMLScalar(strings.Join(parts, " ")), j - 1
	}

	parts := []string{first}
	j := idx + 1
	for j < len(lines) {
		line := lines[j]
		if strings.TrimSpace(line) == "" {
			break
		}
		if line[0] != ' ' && line[0] != '\t' {
			break
		}
		parts = append(parts, strings.TrimSpace(line))
		j++
	}
	return unquoteYAMLScalar(strings.Join(parts, " ")), j - 1
}

func isYAMLBlockScalarHeader(s string) bool {
	if s == "" || (s[0] != '>' && s[0] != '|') {
		return false
	}
	rest := s[1:]
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if ch == '-' || ch == '+' || (ch >= '1' && ch <= '9') {
			continue
		}
		if ch == ' ' || ch == '\t' {
			return strings.HasPrefix(strings.TrimSpace(rest[i:]), "#") || strings.TrimSpace(rest[i:]) == ""
		}
		return false
	}
	return true
}

func unquoteYAMLScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if s[0] == '"' && s[len(s)-1] == '"' {
			inner := s[1 : len(s)-1]
			inner = strings.ReplaceAll(inner, `\"`, `"`)
			inner = strings.ReplaceAll(inner, `\\`, `\`)
			return inner
		}
		if s[0] == '\'' && s[len(s)-1] == '\'' {
			return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
		}
	}
	return s
}

func collapseSkillInlineText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func firstTitleLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, ">") {
			continue
		}
		return truncateRunes(trim, 24)
	}
	return ""
}

// selectionExcerpt returns the opening runes of an editor selection for compact labels.
func selectionExcerpt(sel *EditorSelection, maxRunes int) string {
	if sel == nil {
		return ""
	}
	runes := []rune(strings.TrimSuffix(sel.PlainPreview, "…"))
	if len(runes) == 0 {
		return theme.Tr("选中内容", "Selection")
	}
	if len(runes) <= maxRunes && !strings.HasSuffix(sel.PlainPreview, "…") {
		return string(runes)
	}
	return strings.TrimRight(string(runes[:min(maxRunes, len(runes))]), " ") + "…"
}

func formatMindMapSelectionContext(noteName string, sel *EditorSelection) string {
	var b strings.Builder
	loc := fmt.Sprintf(theme.Tr("来自 %s，第 %d 块", "from %s, block %d"), noteName, sel.StartLine)
	if sel.MindMapSheet != "" {
		loc += fmt.Sprintf(theme.Tr("，画布：%s", ", sheet: %s"), sel.MindMapSheet)
	}
	b.WriteString(fmt.Sprintf(theme.Tr("\n\n# 用户选中的思维导图节点（%s）\n\n", "\n\n# User-selected mind map nodes (%s)\n\n"), loc))
	b.WriteString(theme.Tr(
		"以下内容是思维导图（`mindmap` 代码块）中当前选中的节点及其全部子节点（`#` 表示中心主题，列表层级缩进表示父子关系）：\n",
		"The following is the currently selected node and all of its descendants from a mind map (`mindmap` code block; `#` is a central topic and list indentation represents parent-child hierarchy):\n",
	))
	if sel.MindMapPath != "" {
		b.WriteString(theme.Tr("- 节点路径：", "- Node path: "))
		b.WriteString(sel.MindMapPath)
		b.WriteByte('\n')
	}
	if sel.MindMapNodeCount > 0 {
		if sel.MindMapDescendantCount > 0 {
			b.WriteString(fmt.Sprintf(
				theme.Tr("- 选中范围：%d 个节点，包含其全部 %d 个子节点\n", "- Selection scope: %d node(s) with all %d descendant(s)\n"),
				sel.MindMapNodeCount, sel.MindMapDescendantCount,
			))
		} else {
			b.WriteString(fmt.Sprintf(
				theme.Tr("- 选中范围：%d 个节点（无子节点）\n", "- Selection scope: %d node(s) (leaf)\n"),
				sel.MindMapNodeCount,
			))
		}
	}
	fence := mindMapSelectionFence(sel.Markdown)
	b.WriteString("\n")
	b.WriteString(fence)
	b.WriteString("mindmap\n")
	b.WriteString(strings.TrimRight(sel.Markdown, "\n"))
	b.WriteString("\n")
	b.WriteString(fence)
	return b.String()
}

func mindMapSelectionFence(body string) string {
	maxRun := 0
	cur := 0
	for i := 0; i < len(body); i++ {
		if body[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	n := max(3, maxRun+1)
	return strings.Repeat("`", n)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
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

func cloneProviderConfig(cfg model.AIProviderConfig) model.AIProviderConfig {
	cp := cfg
	cp.ProviderOrder = append([]string(nil), cfg.ProviderOrder...)
	if cfg.Providers != nil {
		cp.Providers = make(map[string]model.ProviderProfile, len(cfg.Providers))
		for k, v := range cfg.Providers {
			if v.Enabled != nil {
				b := *v.Enabled
				v.Enabled = &b
			}
			v.HiddenModels = slices.Clone(v.HiddenModels)
			v.PinnedModels = slices.Clone(v.PinnedModels)
			cp.Providers[k] = v
		}
	}
	return cp
}

func cloneBackendsConfig(cfg model.AIBackendsConfig) model.AIBackendsConfig {
	cp := cfg
	cp.Priority = append([]model.BackendKind(nil), cfg.Priority...)
	if cfg.Adapters != nil {
		cp.Adapters = make(map[string]model.AIBackendAdapterOptions, len(cfg.Adapters))
		for k, v := range cfg.Adapters {
			if v.Enabled != nil {
				b := *v.Enabled
				v.Enabled = &b
			}
			v.HiddenModels = slices.Clone(v.HiddenModels)
			v.PinnedModels = slices.Clone(v.PinnedModels)
			cp.Adapters[k] = v
		}
	}
	return cp
}

func cloneConversation(conv model.Conversation) model.Conversation {
	cp := conv
	if conv.Messages != nil {
		cp.Messages = make([]model.ChatMessage, len(conv.Messages))
		for i, m := range conv.Messages {
			cp.Messages[i] = m
			if m.Process != nil {
				cp.Messages[i].Process = append([]model.ProcessStep(nil), m.Process...)
			}
			if m.Sources != nil {
				cp.Messages[i].Sources = append([]model.SourceNote(nil), m.Sources...)
			}
			if m.Refs != nil {
				cp.Messages[i].Refs = append([]string(nil), m.Refs...)
			}
			if m.Skills != nil {
				cp.Messages[i].Skills = append([]string(nil), m.Skills...)
			}
			cp.Messages[i].Attachments = slices.Clone(m.Attachments)
			if m.PluginCard != nil {
				pc := *m.PluginCard
				cp.Messages[i].PluginCard = &pc
			}
		}
	}
	return cp
}

// TelemetryBackendCategory returns a coarse, privacy-safe category string for the
// currently configured and active AI backend, or "none" when AI is disabled or unconfigured.
func (c *Controller) TelemetryBackendCategory() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.providerCfg.Enabled {
		return "none"
	}
	kind := c.selectedBackendLocked()
	if kind == model.BackendBuiltin {
		if isBackendEnabled(c.backendsCfg, model.BackendBuiltin) {
			resolved := resolveProviderExecutionConfig(c.providerCfg)
			if builtinReady(resolved) {
				return classifyBuiltinProvider(resolved)
			}
		}
		for _, k := range c.priorityOrderLocked(c.recognizedBackendsLocked()) {
			if k != model.BackendBuiltin && isBackendEnabled(c.backendsCfg, k) {
				return classifyBackendKind(k)
			}
		}
		return "none"
	}
	if !c.isBackendAvailableLocked(kind) {
		return "none"
	}
	return classifyBackendKind(kind)
}

func classifyBackendKind(kind model.BackendKind) string {
	switch kind {
	case model.BackendCodex:
		return "codex"
	case model.BackendClaude:
		return "claude-code"
	case model.BackendAgy:
		return "antigravity"
	case model.BackendPi:
		return "pi"
	case model.BackendDsh:
		return "dsh"
	case model.BackendCursor:
		return "cursor"
	case model.BackendCopilot:
		return "copilot"
	case model.BackendOpenCode:
		return "opencode"
	case model.BackendCodeBuddy:
		return "codebuddy"
	case model.BackendKimi:
		return "kimi"
	case model.BackendQwen:
		return "qwen"
	default:
		return "unknown"
	}
}

func classifyBuiltinProvider(cfg model.AIProviderConfig) string {
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	base := strings.ToLower(strings.TrimSpace(cfg.BaseURL))
	switch {
	case prov == "deepseek" || strings.HasPrefix(prov, "deepseek-") || strings.Contains(base, "api.deepseek.com"):
		return "deepseek"
	case prov == "openai" || strings.HasPrefix(prov, "openai-") || strings.Contains(base, "api.openai.com"):
		return "openai"
	case prov == "anthropic" || prov == "claude" || strings.HasPrefix(prov, "anthropic-") || strings.HasPrefix(prov, "claude-") || strings.Contains(base, "api.anthropic.com"):
		return "claude"
	default:
		return "other"
	}
}
