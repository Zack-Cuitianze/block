package editor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	inlineAIPanelWidth  float32 = 380
	inlineAIChipH       float32 = theme.HeightMicro
	inlineAIChipGap     float32 = 5
	inlineAIMaxChipRows int     = 3
	inlineAIPanelInnerW float32 = inlineAIPanelWidth - 16
	inlineAIChipChromeW float32 = 40
)

type PromptScope string

const (
	PromptScopeEdit  PromptScope = "edit"
	PromptScopeEmpty PromptScope = "empty"
)

type PromptPreset string

const (
	PresetContinue   PromptPreset = "continue"
	PresetOutline    PromptPreset = "outline"
	PresetTasks      PromptPreset = "tasks"
	PresetBrainstorm PromptPreset = "brainstorm"
	PresetPolish     PromptPreset = "polish"
	PresetSimplify   PromptPreset = "simplify"
	PresetPlain      PromptPreset = "plain"
	PresetTranslate  PromptPreset = "translate"
)

var emptyPresets = []PromptPreset{
	PresetContinue,
	PresetOutline,
	PresetTasks,
	PresetBrainstorm,
}

var editPresets = []PromptPreset{
	PresetPolish,
	PresetSimplify,
	PresetPlain,
	PresetTranslate,
}

func (p PromptPreset) labels() (zh, en string) {
	switch p {
	case PresetContinue:
		return "续写", "Continue"
	case PresetOutline:
		return "列大纲", "Outline"
	case PresetTasks:
		return "待办清单", "To-do list"
	case PresetBrainstorm:
		return "头脑风暴", "Brainstorm"
	case PresetPolish:
		return "润色", "Polish"
	case PresetSimplify:
		return "精简", "Simplify"
	case PresetPlain:
		return "通俗一点", "Plain language"
	case PresetTranslate:
		return "翻译", "Translate"
	default:
		return string(p), string(p)
	}
}

func (p PromptPreset) Label() string {
	zh, en := p.labels()
	return theme.Tr(zh, en)
}

func (p PromptPreset) MatchesInput(raw string) bool {
	zh, en := p.labels()
	return raw == zh || strings.EqualFold(raw, en)
}

func (p PromptPreset) Prompt() string {
	switch p {
	case PresetContinue:
		return theme.Tr(
			"顺着上文语境自然往下续写，保持语气与结构连贯，不要重复上文。",
			"Continue naturally from the text above. Keep the same voice and structure, and do not repeat what is already written.",
		)
	case PresetOutline:
		return theme.Tr(
			"结合当前主题列出结构清晰的三级标题（###）与要点大纲。",
			"Turn the current topic into a clear outline of level-3 headings (###) and bullet points.",
		)
	case PresetTasks:
		return theme.Tr(
			"生成具体可执行的 Markdown 待办清单，每项使用独立的 `- [ ] ` 行。",
			"Write a concrete Markdown to-do list. Put each item on its own `- [ ] ` line.",
		)
	case PresetBrainstorm:
		return theme.Tr(
			"围绕当前主题发散列出 4 到 5 个有启发性的思路要点，每项使用独立的 `- ` 行。",
			"List 4 or 5 useful ideas about the current topic, each on its own `- ` line.",
		)
	case PresetPolish:
		return theme.Tr(
			"润色给定片段，使表达更清晰流畅，保留原意与关键细节。",
			"Polish the given text so it reads more clearly, while keeping the meaning and important details.",
		)
	case PresetSimplify:
		return theme.Tr(
			"精简给定片段，删去冗余修饰，只保留核心信息。",
			"Shorten the given text. Remove extra wording and keep only the core point.",
		)
	case PresetPlain:
		return theme.Tr(
			"用通俗直白的大白话改写给定片段，去掉生僻黑话或绕口表达。",
			"Rewrite the given text in plain language. Remove jargon and awkward phrasing.",
		)
	case PresetTranslate:
		return theme.Tr(
			"智能中英互译：若给定片段主要为中文则准确自然地翻译成英文；若主要为英文或其他外语则准确自然地翻译成中文。保留专有名词、代码标识符与原有 Markdown 格式。",
			"Translate between Chinese and English: if the text is mostly Chinese, translate it into natural English; if it is mostly English or another language, translate it into natural Chinese. Keep proper nouns, code identifiers, and the existing Markdown formatting.",
		)
	default:
		return ""
	}
}

type promptTarget struct {
	Kind   string       `json:"kind"` // "preset" | "custom"
	Preset PromptPreset `json:"preset,omitempty"`
	Text   string       `json:"text,omitempty"`
}

func (t promptTarget) ShortLabel() string {
	if t.Kind == "preset" {
		return t.Preset.Label()
	}
	return trunc12Runes(t.Text)
}

func (t promptTarget) FullLabel() string {
	if t.Kind == "preset" {
		return t.Preset.Prompt()
	}
	return strings.TrimSpace(t.Text)
}

type promptEntry struct {
	promptTarget
	Starred bool `json:"starred,omitempty"`
}

type storedPrompts struct {
	Edit  []promptEntry `json:"edit"`
	Empty []promptEntry `json:"empty"`
}

type legacySavedPrompt struct {
	Text    string `json:"text"`
	Starred bool   `json:"starred"`
}

type inlinePromptStore struct {
	dir    string
	loaded bool
	data   storedPrompts
}

func seededPresets(scope PromptScope) []promptEntry {
	src := editPresets
	if scope == PromptScopeEmpty {
		src = emptyPresets
	}
	out := make([]promptEntry, len(src))
	for i, p := range src {
		out[i] = promptEntry{
			promptTarget: promptTarget{Kind: "preset", Preset: p},
			Starred:      true,
		}
	}
	return out
}

func defaultSeededPrompts() storedPrompts {
	return storedPrompts{
		Edit:  seededPresets(PromptScopeEdit),
		Empty: seededPresets(PromptScopeEmpty),
	}
}

func sanitizePromptList(items []promptEntry) []promptEntry {
	var starred, unstarred []promptEntry
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		if it.Kind == "custom" {
			it.Text = strings.TrimSpace(it.Text)
			if it.Text == "" {
				continue
			}
		} else if it.Kind != "preset" || it.Preset == "" {
			continue
		}
		key := it.Kind + ":" + string(it.Preset) + ":" + it.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		if it.Starred {
			starred = append(starred, it)
		} else {
			unstarred = append(unstarred, it)
		}
	}
	return append(starred, unstarred...)
}

func trunc12Runes(raw string) string {
	trimmed := strings.TrimSpace(raw)
	runes := []rune(trimmed)
	if len(runes) <= 12 {
		return trimmed
	}
	return string(runes[:12]) + "…"
}

func estimateChipWidth(shortText string) float32 {
	var textW float32
	for _, ch := range shortText {
		if ch < 0x80 {
			switch ch {
			case ' ':
				textW += 3.8
			case 'i', 'l', 'I', '1', '.', ',', ':', ';', '\'', '!', '|':
				textW += 4.2
			case 'm', 'w':
				textW += 8.4
			default:
				if ch >= 'A' && ch <= 'Z' {
					textW += 8.4
				} else {
					textW += 7.2
				}
			}
		} else {
			textW += 13.0
		}
	}
	return min(inlineAIChipChromeW+textW, inlineAIPanelInnerW)
}

func chipRowIndices(items []promptEntry) []int {
	out := make([]int, len(items))
	row := 0
	var x float32
	for i, it := range items {
		w := estimateChipWidth(it.ShortLabel())
		if x > 0 && x+inlineAIChipGap+w > inlineAIPanelInnerW {
			row++
			x = w
		} else {
			if x > 0 {
				x += inlineAIChipGap
			}
			x += w
		}
		out[i] = row
	}
	return out
}

func pruneUnstarredPastMaxRows(items []promptEntry) []promptEntry {
	rows := chipRowIndices(items)
	out := make([]promptEntry, 0, len(items))
	for i, it := range items {
		if it.Starred || rows[i] < inlineAIMaxChipRows {
			out = append(out, it)
		}
	}
	return out
}

func (st *inlinePromptStore) slot(scope PromptScope) *[]promptEntry {
	if scope == PromptScopeEmpty {
		return &st.data.Empty
	}
	return &st.data.Edit
}

func (st *inlinePromptStore) storagePath() string {
	if st.dir == "" {
		return ""
	}
	return filepath.Join(st.dir, "ai-inline-prompts.json")
}

func (st *inlinePromptStore) ensureLoaded() {
	if st.loaded {
		return
	}
	st.loaded = true
	p := st.storagePath()
	if p == "" {
		st.data = defaultSeededPrompts()
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		st.data = defaultSeededPrompts()
		return
	}
	var sp storedPrompts
	if err := json.Unmarshal(raw, &sp); err == nil && (len(sp.Edit) > 0 || len(sp.Empty) > 0) {
		st.data = storedPrompts{
			Edit:  sanitizePromptList(sp.Edit),
			Empty: sanitizePromptList(sp.Empty),
		}
		return
	}
	var legacy []legacySavedPrompt
	if err := json.Unmarshal(raw, &legacy); err == nil {
		edit := seededPresets(PromptScopeEdit)
		for _, wantStar := range []bool{true, false} {
			for _, item := range legacy {
				if item.Starred != wantStar {
					continue
				}
				clean := strings.TrimSpace(item.Text)
				if clean == "" || slices.ContainsFunc(editPresets, func(p PromptPreset) bool { return p.MatchesInput(clean) }) {
					continue
				}
				edit = append(edit, promptEntry{
					promptTarget: promptTarget{Kind: "custom", Text: clean},
					Starred:      item.Starred,
				})
			}
		}
		edit = pruneUnstarredPastMaxRows(sanitizePromptList(edit))
		st.data = storedPrompts{
			Edit:  edit,
			Empty: seededPresets(PromptScopeEmpty),
		}
		st.save()
		return
	}
	st.data = defaultSeededPrompts()
}

func (st *inlinePromptStore) save() {
	p := st.storagePath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if data, err := json.MarshalIndent(st.data, "", "  "); err == nil {
		_ = os.WriteFile(p, data, 0o644)
	}
}

func (st *inlinePromptStore) list(scope PromptScope) []promptEntry {
	st.ensureLoaded()
	src := *st.slot(scope)
	out := make([]promptEntry, len(src))
	copy(out, src)
	return out
}

func (st *inlinePromptStore) record(scope PromptScope, raw string) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return
	}
	st.ensureLoaded()
	slot := st.slot(scope)
	items := *slot
	for i, entry := range items {
		matched := false
		if entry.Kind == "preset" {
			matched = entry.Preset.MatchesInput(clean)
		} else {
			matched = entry.Text == clean
		}
		if matched {
			if entry.Starred {
				return
			}
			items = append(items[:i], items[i+1:]...)
			insertAt := firstUnstarredIndex(items)
			items = slices.Insert(items, insertAt, entry)
			*slot = pruneUnstarredPastMaxRows(items)
			st.save()
			return
		}
	}

	presets := editPresets
	if scope == PromptScopeEmpty {
		presets = emptyPresets
	}
	target := promptTarget{Kind: "custom", Text: clean}
	for _, p := range presets {
		if p.MatchesInput(clean) {
			target = promptTarget{Kind: "preset", Preset: p}
			break
		}
	}
	insertAt := firstUnstarredIndex(items)
	items = slices.Insert(items, insertAt, promptEntry{promptTarget: target, Starred: false})
	*slot = pruneUnstarredPastMaxRows(items)
	st.save()
}

func (st *inlinePromptStore) toggleStar(scope PromptScope, target promptTarget) {
	st.ensureLoaded()
	slot := st.slot(scope)
	items := *slot
	pos := -1
	for i, it := range items {
		if it.promptTarget == target {
			pos = i
			break
		}
	}
	if pos < 0 {
		return
	}
	entry := items[pos]
	items = append(items[:pos], items[pos+1:]...)
	if entry.Starred {
		entry.Starred = false
		items = append(items, entry)
		items = pruneUnstarredPastMaxRows(items)
	} else {
		entry.Starred = true
		insertAt := firstUnstarredIndex(items)
		items = slices.Insert(items, insertAt, entry)
		items = pruneUnstarredPastMaxRows(items)
	}
	*slot = items
	st.save()
}

func firstUnstarredIndex(items []promptEntry) int {
	for i, it := range items {
		if !it.Starred {
			return i
		}
	}
	return len(items)
}

// --- Session Configuration APIs ---

func (s *Session) SetDataDir(dir string) {
	dir = strings.TrimSpace(dir)
	if s.notePath == "" && s.dataDir != dir {
		s.resetMedia()
	}
	s.dataDir = dir
	s.promptStore = &inlinePromptStore{dir: s.dataDir}
	s.annotLoadedPath = ""
	s.ensureAnnotationsLoaded()
}

func (s *Session) ensurePromptStore() *inlinePromptStore {
	if s.promptStore == nil {
		s.promptStore = &inlinePromptStore{dir: s.dataDir}
	}
	return s.promptStore
}

func (s *Session) SetInlineAIResponder(fn func(ctx, orig, draft, instruction string) string) {
	s.inlineAIResponder = fn
}

func (s *Session) SetInlineAIStreamResponder(fn func(ctx context.Context, ctxBefore, orig, draft, instruction string, onDelta func(string)) (string, error)) {
	s.inlineAIStreamResponder = fn
}

// --- Inline AI Session State ---

type aiStatusKind uint8

const (
	aiStatusInput aiStatusKind = iota
	aiStatusThinking
)

type aiTargetPart struct {
	BlockID   model.BlockID
	StartRune int
	EndRune   int
	Source    string
}

type aiAsyncResult struct {
	Serial uint64
	Draft  string
	Err    string
}

type inlineAISession struct {
	TargetAnchor  Position
	TargetHead    Position
	TargetChanged bool
	Hidden        bool
	TargetRev     uint64
	Parts         []aiTargetPart
	Original      string
	ContextBefore string
	NotePath      string

	InputText        string
	InputHandle      ui.Handle
	FocusPending     bool
	SelectEndPending bool
	Status           aiStatusKind
	Error            string
	Prompt           string
	RestoreInput     string
	Partial          string
	Draft            string
	Tick             int

	Serial        uint64
	Cancel        *atomic.Bool
	CancelCtx     context.CancelFunc
	StreamMu      sync.Mutex
	StreamPartial string
	StreamedAny   atomic.Bool
	ResultCh      chan aiAsyncResult
	PreviewRect   ui.Rect
	Stream        inlineAIStreamPacer
	BlockCache    inlineAIStreamBlockCache
	Fade          inlineAIStreamFade
}

func (ai *inlineAISession) isEmptyCtx() bool {
	return strings.TrimSpace(ai.Original) == ""
}

// SetAIEnabled updates editor AI actions and cancels an open inline rewrite when disabled.
func (s *Session) SetAIEnabled(enabled bool) {
	if s.aiDisabled == !enabled {
		return
	}
	s.aiDisabled = !enabled
	if s.blockMenu != nil && s.blockMenu.Mode == menuSlash {
		s.blockMenu = nil
	}
	if !enabled {
		s.aiClose()
	}
}

func (s *Session) IsInlineAIOpen() bool {
	return s.inlineAI != nil
}

func inlineAIInputPlaceholder(emptyCtx bool) string {
	if emptyCtx {
		return theme.Tr("写点什么，或直接点下面标签…", "Write something, or pick a tag below…")
	}
	return theme.Tr("怎么改这段话，或直接点下面标签…", "How to edit this, or pick a tag below…")
}

const inlineAIContextRunes = 1000

func (s *Session) precedingContext(start Position) string {
	if s.doc == nil || start.Block < 0 || start.Block >= len(s.doc.Blocks) {
		return ""
	}
	// Walk backwards from the target, counting block boundaries against the same budget.
	var buf [inlineAIContextRunes]rune
	n := len(buf)
	last := start.Block
	if start.Offset <= 0 {
		last--
	}
	for i := last; i >= 0 && n > 0; i-- {
		if i < last {
			n--
			buf[n] = '\n'
			if n == 0 {
				break
			}
		}
		text := s.doc.Blocks[i].PlainText()
		if i == start.Block {
			text = text[:runeOffsetToByteOffset(text, start.Offset)]
		}
		for len(text) > 0 && n > 0 {
			r, size := utf8.DecodeLastRuneInString(text)
			n--
			buf[n] = r
			text = text[:len(text)-size]
		}
	}
	return strings.TrimSpace(string(buf[n:]))
}

func (s *Session) OpenInlineAIOnSelection() {
	if s.aiDisabled || s.readOnly || !s.isMarkdownNote() || !s.canReplaceSelection() || !s.hasNonEmptySelection() {
		return
	}
	a, b := s.orderedSelection()
	var parts []aiTargetPart
	for idx := a.Block; idx <= b.Block && idx < len(s.doc.Blocks); idx++ {
		if idx == b.Block && a.Block != b.Block && b.Offset == 0 {
			break
		}
		lo, hi := s.selectionSpanRange(idx, a, b)
		if lo < hi || idx > a.Block || a.Block == b.Block {
			parts = append(parts, aiTargetPart{
				BlockID:   s.doc.Blocks[idx].ID,
				StartRune: lo,
				EndRune:   hi,
			})
		}
	}
	if len(parts) == 0 {
		return
	}
	orig := s.SelectedMarkdown()
	// Parts are in document order, but Escape must restore the original direction.
	s.startInlineAI(s.selAnchor, s.selHead, parts, orig, s.precedingContext(a))
}

func (s *Session) OpenInlineAIOnBlock(idx int) {
	if s.aiDisabled || s.readOnly || !s.isMarkdownNote() || s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Kind == model.BlockTable {
		return
	}
	text := b.PlainText()
	rlen := utf8.RuneCountInString(text)
	posA := Position{Block: idx, Offset: 0}
	posB := Position{Block: idx, Offset: rlen}
	orig := ""
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "/", "、", "/ai", "、ai":
		// The slash command stays intact until a suggestion is accepted.
	default:
		orig = strings.TrimSpace(s.serializeBlocks([]model.Block{b.Clone()}))
	}
	s.startInlineAI(posA, posB, []aiTargetPart{{BlockID: b.ID, StartRune: 0, EndRune: rlen}}, orig, s.precedingContext(posA))
}

func (s *Session) startInlineAI(anchor, head Position, parts []aiTargetPart, original, ctxBefore string) {
	if s.inlineAI != nil || s.toolbarInputOpen() {
		return
	}
	s.toolbarPop = ""
	s.blockMenu = nil
	s.calloutMenuBlock = 0
	s.selAnchor = head
	s.selHead = head
	for i := range parts {
		idx := s.blockIndexByID(parts[i].BlockID)
		parts[i].Source = s.serializeBlocks([]model.Block{s.doc.Blocks[idx].Clone()})
	}
	s.inlineAI = &inlineAISession{
		TargetAnchor:  anchor,
		TargetHead:    head,
		Parts:         parts,
		Original:      original,
		ContextBefore: ctxBefore,
		NotePath:      s.notePath,
		FocusPending:  true,
		Status:        aiStatusInput,
		Cancel:        &atomic.Bool{},
		TargetRev:     s.docRev,
	}
}

func (s *Session) cancelInlineAI() {
	if s.inlineAI != nil {
		if s.inlineAI.Cancel != nil {
			s.inlineAI.Cancel.Store(true)
		}
		if s.inlineAI.CancelCtx != nil {
			s.inlineAI.CancelCtx()
			s.inlineAI.CancelCtx = nil
		}
	}
}

func (s *Session) pollInlineAI(c *ui.Context) {
	now := time.Now()
	instantSettle := bui.IsProbeEnabled()
	if c != nil {
		now = c.Now()
		instantSettle = instantSettle || c.Preferences().ReduceMotion
	}
	needFrame, committed := s.stepInlineAI(now, instantSettle)
	if c != nil {
		if committed {
			c.Invalidate()
		} else if needFrame {
			c.AnimationFrame()
		}
	}
}

func (s *Session) stepInlineAI(now time.Time, instantSettle bool) (needFrame bool, committed bool) {
	ai := s.inlineAI
	if ai == nil || ai.Status != aiStatusThinking {
		return false, false
	}
	ai.Tick++

	if !ai.Stream.Draining() {
		ai.StreamMu.Lock()
		rawPartial := ai.StreamPartial
		ai.StreamMu.Unlock()
		if rawPartial != "" {
			ai.Stream.SetTarget(cleanInlineAIStreamTarget(rawPartial, false))
		}
		if ai.ResultCh != nil {
			select {
			case res := <-ai.ResultCh:
				if s.handleInlineAIResult(res, now, false, instantSettle) {
					return false, true
				}
			default:
			}
		}
	}

	if s.inlineAI == nil || s.inlineAI.Status != aiStatusThinking {
		return false, false
	}

	if instantSettle {
		if ai.Stream.Draining() {
			ai.Stream.FlushToTarget(now)
			ai.Partial = ai.Stream.DisplayText()
			if s.commitInlineAIDraft(ai.Stream.FinalDraft()) {
				return false, true
			}
			return false, false
		}
		advanced := ai.Stream.FlushToTarget(now)
		ai.Partial = ai.Stream.DisplayText()
		if advanced || !ai.BlockCache.hasCache {
			ai.BlockCache.Update(ai.Partial, s.parseMarkdownDoc)
		}
		ai.Fade.Reset()
		return false, false
	}

	advanced, needPacerFrame, readyToCommit := ai.Stream.Step(now)
	ai.Partial = ai.Stream.DisplayText()
	if advanced || !ai.BlockCache.hasCache {
		ai.BlockCache.Update(ai.Partial, s.parseMarkdownDoc)
		ai.Fade.Observe(ai.BlockCache.TotalRunes(), now)
	}
	if readyToCommit {
		if s.commitInlineAIDraft(ai.Stream.FinalDraft()) {
			return false, true
		}
		return false, false
	}
	return needPacerFrame || ai.Fade.HasActive(now), false
}

func (s *Session) restoreInlineAIInput(errMsg string) {
	ai := s.inlineAI
	if ai == nil {
		return
	}
	ai.Error = errMsg
	ai.Status = aiStatusInput
	ai.InputText = ai.RestoreInput
	ai.Partial = ""
	ai.StreamedAny.Store(false)
	ai.Stream.Reset()
	ai.BlockCache.Reset()
	ai.Fade.Reset()
	ai.FocusPending = true
	ai.SelectEndPending = true
}

func (s *Session) commitInlineAIDraft(clean string) bool {
	ai := s.inlineAI
	if ai == nil {
		return false
	}
	if !s.checkInlineAITarget() {
		s.restoreInlineAIInput(ai.Error)
		return false
	}
	firstIdx := s.blockIndexByID(ai.Parts[0].BlockID)
	lastIdx := s.blockIndexByID(ai.Parts[len(ai.Parts)-1].BlockID)
	s.selAnchor = Position{Block: firstIdx, Offset: ai.Parts[0].StartRune}
	s.selHead = Position{Block: lastIdx, Offset: ai.Parts[len(ai.Parts)-1].EndRune}
	if !s.ReplaceAIMarkdown(clean) {
		s.restoreInlineAIInput(theme.Tr("无法在当前选区应用此格式，请选择完整块后重试", "Select whole blocks to apply this format"))
		return false
	}
	s.inlineAI = nil
	s.focusPending = true
	s.selSyncPending = true
	return true
}

func (s *Session) handleInlineAIResult(res aiAsyncResult, now time.Time, immediateIfUnstreamed bool, instantSettle bool) bool {
	ai := s.inlineAI
	if ai == nil || res.Serial != ai.Serial || ai.Status != aiStatusThinking {
		return false
	}
	if res.Err != "" {
		s.restoreInlineAIInput(res.Err)
		return false
	}
	clean := cleanInlineAIMarkdown(res.Draft)
	if clean == "" {
		s.restoreInlineAIInput(theme.Tr("AI 未返回可写入的内容。", "AI returned an empty response."))
		return false
	}
	if instantSettle || (immediateIfUnstreamed && !ai.StreamedAny.Load()) {
		return s.commitInlineAIDraft(clean)
	}
	ai.Stream.BeginDrain(clean, now)
	if ai.Stream.PendingBytes() == 0 {
		return s.commitInlineAIDraft(clean)
	}
	return false
}

func (s *Session) aiSubmitInput() {
	ai := s.inlineAI
	if ai == nil || ai.TargetChanged || ai.Status == aiStatusThinking {
		return
	}
	scope := PromptScopeEdit
	if ai.isEmptyCtx() {
		scope = PromptScopeEmpty
	}
	text := strings.TrimSpace(ai.InputText)
	if text == "" {
		return
	}
	s.ensurePromptStore().record(scope, text)
	presets := editPresets
	if scope == PromptScopeEmpty {
		presets = emptyPresets
	}
	instruction := text
	for _, p := range presets {
		if p.MatchesInput(text) {
			instruction = p.Prompt()
			break
		}
	}
	s.aiRun(instruction, text)
}

func (s *Session) aiRunPromptTarget(target promptTarget) {
	ai := s.inlineAI
	if ai == nil || ai.Status == aiStatusThinking {
		return
	}
	if target.Kind == "preset" {
		s.aiRun(target.Preset.Prompt(), ai.InputText)
		return
	}
	clean := strings.TrimSpace(target.Text)
	if clean != "" {
		s.aiRun(clean, ai.InputText)
	}
}

func (s *Session) aiTogglePromptStar(scope PromptScope, target promptTarget) {
	s.ensurePromptStore().toggleStar(scope, target)
}

func (s *Session) aiStop() {
	ai := s.inlineAI
	if ai == nil {
		return
	}
	s.cancelInlineAI()
	ai.Serial++
	s.restoreInlineAIInput("")
}

func (s *Session) aiEscape() {
	ai := s.inlineAI
	if ai == nil {
		return
	}
	if ai.Status == aiStatusThinking {
		s.aiStop()
		return
	}
	if s.aiClose() {
		s.restoreSelectionFocus()
	}
}

func (s *Session) aiClose() bool {
	ai := s.inlineAI
	if ai == nil {
		return false
	}
	// A click elsewhere or a changed target is not an instruction to reselect
	// the original range. Never restore a detached caret by old block index.
	restore := !ai.Hidden && s.selAnchor == ai.TargetHead && s.selHead == ai.TargetHead && s.validateInlineAITarget()
	s.cancelInlineAI()
	s.inlineAI = nil
	if restore {
		s.SelectRange(ai.TargetAnchor.Block, ai.TargetAnchor.Offset, ai.TargetHead.Block, ai.TargetHead.Offset)
		s.focusPending = !s.multiSelFocusPending
	}
	return restore
}

func (s *Session) aiRun(instruction, restoreInput string) {
	ai := s.inlineAI
	if ai == nil || !s.checkInlineAITarget() {
		return
	}
	s.cancelInlineAI()
	cancel := &atomic.Bool{}
	runCtx, cancelCtx := context.WithCancel(context.Background())
	ai.Cancel = cancel
	ai.CancelCtx = cancelCtx
	ai.Serial++
	serial := ai.Serial
	ai.Prompt = instruction
	ai.RestoreInput = restoreInput
	ai.Error = ""
	prevDraft := ""
	ai.Partial = ""
	ai.StreamMu.Lock()
	ai.StreamPartial = ""
	ai.StreamMu.Unlock()
	ai.StreamedAny.Store(false)
	ai.Stream.Reset()
	ai.BlockCache.Reset()
	ai.Fade.Reset()
	ai.Tick = 0
	ai.Status = aiStatusThinking
	ai.InputText = ""

	if s.inlineAIStreamResponder == nil && s.inlineAIResponder == nil {
		cancelCtx()
		ai.CancelCtx = nil
		s.handleInlineAIResult(aiAsyncResult{Serial: serial, Err: theme.Tr("AI 未就绪，请先在设置里配置 AI。", "AI is not ready. Set up AI in Settings first.")}, time.Now(), true, bui.IsProbeEnabled())
		return
	}

	resCh := make(chan aiAsyncResult, 1)
	ai.ResultCh = resCh
	streamResponder := s.inlineAIStreamResponder
	responder := s.inlineAIResponder
	ctxBefore := ai.ContextBefore
	orig := ai.Original

	go func() {
		defer cancelCtx()
		if streamResponder != nil {
			var acc strings.Builder
			var redrawMu sync.Mutex
			var lastRedraw time.Time
			var trailingTimer *time.Timer
			const streamRedrawInterval = 16 * time.Millisecond
			scheduleStreamRedraw := func() {
				redrawMu.Lock()
				elapsed := time.Since(lastRedraw)
				if elapsed >= streamRedrawInterval {
					lastRedraw = time.Now()
					if trailingTimer != nil {
						trailingTimer.Stop()
						trailingTimer = nil
					}
					redrawMu.Unlock()
					s.requestRedraw()
					return
				}
				if trailingTimer == nil {
					wait := streamRedrawInterval - elapsed
					trailingTimer = time.AfterFunc(wait, func() {
						redrawMu.Lock()
						trailingTimer = nil
						lastRedraw = time.Now()
						redrawMu.Unlock()
						if !cancel.Load() {
							s.requestRedraw()
						}
					})
				}
				redrawMu.Unlock()
			}
			stopStreamTimer := func() {
				redrawMu.Lock()
				if trailingTimer != nil {
					trailingTimer.Stop()
					trailingTimer = nil
				}
				redrawMu.Unlock()
			}
			defer stopStreamTimer()

			out, err := streamResponder(runCtx, ctxBefore, orig, prevDraft, instruction, func(chunk string) {
				if cancel.Load() || chunk == "" {
					return
				}
				acc.WriteString(chunk)
				cur := acc.String()
				ai.StreamedAny.Store(true)
				ai.StreamMu.Lock()
				ai.StreamPartial = cur
				ai.StreamMu.Unlock()
				scheduleStreamRedraw()
			})
			stopStreamTimer()
			if cancel.Load() || runCtx.Err() == context.Canceled {
				return
			}
			if err != nil {
				resCh <- aiAsyncResult{Serial: serial, Err: err.Error()}
			} else {
				resCh <- aiAsyncResult{Serial: serial, Draft: out}
			}
			s.requestRedraw()
			return
		}
		out := responder(ctxBefore, orig, prevDraft, instruction)
		if cancel.Load() {
			return
		}
		resCh <- aiAsyncResult{Serial: serial, Draft: out}
		s.requestRedraw()
	}()

	// Fast synchronous mocks/responders settle immediately without flashing Thinking state;
	// slow or streamed providers stay in Thinking so the user sees smooth streaming and can cancel with Esc / Stop.
	// ReduceMotion / Probe instant-settle is enforced in pollInlineAI -> stepInlineAI on the frame clock.
	select {
	case res := <-resCh:
		s.handleInlineAIResult(res, time.Time{}, true, false)
	case <-time.After(15 * time.Millisecond):
	}
}

func (s *Session) validateInlineAITarget() bool {
	ai := s.inlineAI
	if ai == nil || ai.TargetChanged || s.aiDisabled || s.readOnly || s.notePath != ai.NotePath || s.doc == nil || len(ai.Parts) == 0 {
		return false
	}
	first := s.blockIndexByID(ai.Parts[0].BlockID)
	if first < 0 || first+len(ai.Parts) > len(s.doc.Blocks) {
		return false
	}
	for i, part := range ai.Parts {
		block := &s.doc.Blocks[first+i]
		if block.ID != part.BlockID || part.Source != s.serializeBlocks([]model.Block{block.Clone()}) {
			return false
		}
	}
	return true
}

func (s *Session) checkInlineAITarget() bool {
	if s.validateInlineAITarget() {
		return true
	}
	s.inlineAI.Error = theme.Tr("原文或选区已变化，请重新选择后再试。", "The text or selection target changed. Select it again.")
	return false
}

// ReplaceAIMarkdown replaces the current selection with Markdown-parsed native blocks in one undo step.
func (s *Session) ReplaceAIMarkdown(source string) bool {
	if s.doc == nil || len(s.doc.Blocks) == 0 || !s.canReplaceSelection() {
		return false
	}
	a, b := s.orderedSelection()
	if a.Block < 0 || b.Block >= len(s.doc.Blocks) {
		return false
	}
	first, last := a.Block, b.Block
	if first != last && s.crossesHiddenFold(first, last) && !s.selectionCoversWholeDoc(a, b) {
		return false
	}

	norm := strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	startBlk := &s.doc.Blocks[first]

	// Literal replacement in code blocks or empty replacement.
	if (first == last && (startBlk.Kind == model.BlockCode || startBlk.Kind == model.BlockRawHTML)) || norm == "" {
		s.pushUndo()
		s.replaceRangeWithPlain(a, b, norm)
		return true
	}

	parsed := s.parseMarkdownDoc(norm)
	if parsed == nil || len(parsed.Blocks) == 0 {
		return false
	}
	blocks := make([]model.Block, len(parsed.Blocks))
	for i, blk := range parsed.Blocks {
		blk.ID = model.NewBlockID()
		blk.Dirty = true
		blk.CleanSource = ""
		if i == 0 && (startBlk.DecoratorPrefix != "" || startBlk.DecoratorKind != "") {
			blk.DecoratorPrefix = startBlk.DecoratorPrefix
			blk.DecoratorKind = startBlk.DecoratorKind
		}
		blocks[i] = blk
	}

	isInline := len(blocks) == 1 && blocks[0].Kind == model.BlockParagraph && blocks[0].Indent == 0

	// Single-cell table replacement: inline only, preserving cell boundaries.
	if first == last && startBlk.Kind == model.BlockTable && startBlk.Table != nil {
		rlen := len([]rune(startBlk.PlainText()))
		if a.Offset != 0 || b.Offset != rlen {
			row, col, relLo, relHi, ok := tableCellAtRuneRange(startBlk.Table, a.Offset, b.Offset)
			if !ok {
				return false
			}
			if !isInline {
				return false
			}
			s.pushUndo()
			cell := &startBlk.Table.Rows[row][col]
			cellRunes := len([]rune(cell.PlainText()))
			var merged []model.Span
			merged = append(merged, sliceSpans(cell.Spans, 0, relLo)...)
			merged = append(merged, blocks[0].Spans...)
			merged = append(merged, sliceSpans(cell.Spans, relHi, cellRunes)...)
			cell.Spans = normalizeSpans(merged)
			startBlk.Dirty = true
			startBlk.CleanSource = ""
			newOffset := a.Offset + len([]rune(blocks[0].PlainText()))
			s.focusedBlock = first
			s.selAnchor = Position{Block: first, Offset: newOffset}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.markDirty()
			return true
		}
	}

	// When a cross-block selection stops at offset 0 of a trailing code/table/atomic block,
	// zero content of that block is selected — keep it untouched outside the splice range.
	effectiveLast := last
	effectiveEndOff := b.Offset
	if first < last && b.Offset == 0 {
		tk := s.doc.Blocks[last].Kind
		if tk == model.BlockCode || tk == model.BlockRawHTML || tk == model.BlockTable || tk == model.BlockImage || tk == model.BlockDivider {
			effectiveLast = last - 1
			effectiveEndOff = len([]rune(s.doc.Blocks[effectiveLast].PlainText()))
		}
	}

	// Inline replacement across rich-text blocks (no tables, atomic blocks, or code blocks).
	allRich := true
	for i := first; i <= effectiveLast; i++ {
		k := s.doc.Blocks[i].Kind
		if k == model.BlockTable || k == model.BlockImage || k == model.BlockDivider || k == model.BlockCode || k == model.BlockRawHTML {
			allRich = false
			break
		}
	}
	if isInline && allRich {
		s.pushUndo()
		prefix := sliceSpans(s.doc.Blocks[first].Spans, 0, a.Offset)
		lastRunes := len([]rune(s.doc.Blocks[effectiveLast].PlainText()))
		suffix := sliceSpans(s.doc.Blocks[effectiveLast].Spans, effectiveEndOff, lastRunes)
		var merged []model.Span
		merged = append(merged, prefix...)
		merged = append(merged, blocks[0].Spans...)
		merged = append(merged, suffix...)
		updated := s.doc.Blocks[first].Clone()
		updated.Spans = normalizeSpans(merged)
		updated.Dirty = true
		updated.CleanSource = ""
		s.spliceBlocks(first, effectiveLast+1, []model.Block{updated})
		caret := a.Offset + len([]rune(blocks[0].PlainText()))
		s.focusedBlock = first
		s.selAnchor = Position{Block: first, Offset: caret}
		s.selHead = s.selAnchor
		s.focusPending = true
		s.selSyncPending = true
		s.markDirty()
		return true
	}

	// Structural multi-block splice.
	s.pushUndo()
	var inserted []model.Block
	if a.Offset > 0 && first < len(s.doc.Blocks) {
		firstBlk := &s.doc.Blocks[first]
		if firstBlk.Kind == model.BlockCode || firstBlk.Kind == model.BlockRawHTML {
			runes := []rune(firstBlk.Code)
			cut := clampInt(a.Offset, 0, len(runes))
			if cut > 0 {
				pb := firstBlk.Clone()
				pb.Code = string(runes[:cut])
				pb.Dirty = true
				pb.CleanSource = ""
				inserted = append(inserted, pb)
			}
		} else if firstBlk.Kind == model.BlockTable && firstBlk.Table != nil {
			total := len([]rune(firstBlk.PlainText()))
			cut := clampInt(a.Offset, 0, total)
			if cut > 0 {
				pb := firstBlk.Clone()
				clearTableRangeAt(pb.Table, cut, total, "")
				pb.Dirty = true
				pb.CleanSource = ""
				inserted = append(inserted, pb)
			}
		} else if firstBlk.Kind != model.BlockTable {
			prefix := sliceSpans(firstBlk.Spans, 0, a.Offset)
			if len(prefix) > 0 {
				pb := firstBlk.Clone()
				pb.Spans = prefix
				pb.Dirty = true
				pb.CleanSource = ""
				inserted = append(inserted, pb)
			}
		}
	}
	inserted = append(inserted, blocks...)
	pastedEndIdx := first + len(inserted) - 1
	if effectiveLast < len(s.doc.Blocks) {
		lastBlk := &s.doc.Blocks[effectiveLast]
		if lastBlk.Kind == model.BlockCode || lastBlk.Kind == model.BlockRawHTML {
			runes := []rune(lastBlk.Code)
			cut := clampInt(effectiveEndOff, 0, len(runes))
			if cut < len(runes) {
				sb := lastBlk.Clone()
				sb.ID = model.NewBlockID()
				sb.Code = string(runes[cut:])
				sb.Dirty = true
				sb.CleanSource = ""
				inserted = append(inserted, sb)
			}
		} else if lastBlk.Kind == model.BlockTable && lastBlk.Table != nil {
			total := len([]rune(lastBlk.PlainText()))
			cut := clampInt(effectiveEndOff, 0, total)
			if cut < total {
				sb := lastBlk.Clone()
				sb.ID = model.NewBlockID()
				clearTableRangeAt(sb.Table, 0, cut, "")
				sb.Dirty = true
				sb.CleanSource = ""
				inserted = append(inserted, sb)
			}
		} else if lastBlk.Kind != model.BlockTable {
			lastRunes := len([]rune(lastBlk.PlainText()))
			if effectiveEndOff < lastRunes {
				suffix := sliceSpans(lastBlk.Spans, effectiveEndOff, lastRunes)
				if len(suffix) > 0 {
					sb := model.Block{ID: model.NewBlockID(), Kind: model.BlockParagraph, Spans: suffix, Dirty: true}
					inserted = append(inserted, sb)
				}
			}
		}
	}
	s.spliceBlocks(first, effectiveLast+1, inserted)
	endIdx := clampInt(pastedEndIdx, 0, len(s.doc.Blocks)-1)
	endOff := len([]rune(s.doc.Blocks[endIdx].PlainText()))
	s.focusedBlock = endIdx
	s.selAnchor = Position{Block: endIdx, Offset: endOff}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
	return true
}

func (s *Session) replaceRangeWithPlain(a, b Position, plain string) {
	first, last := a.Block, b.Block
	if first == last {
		blk := &s.doc.Blocks[first]
		if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
			runes := []rune(blk.Code)
			lo := clampInt(a.Offset, 0, len(runes))
			hi := clampInt(b.Offset, lo, len(runes))
			ins := []rune(plain)
			next := append(append(slices.Clone(runes[:lo]), ins...), runes[hi:]...)
			blk.SetText(string(next))
			s.focusedBlock = first
			s.selAnchor = Position{Block: first, Offset: lo + len(ins)}
			s.selHead = s.selAnchor
			s.focusPending = true
			s.selSyncPending = true
			s.markDirty()
			return
		}
	}
	prefix := sliceSpans(s.doc.Blocks[first].Spans, 0, a.Offset)
	lastRunes := len([]rune(s.doc.Blocks[last].PlainText()))
	suffix := sliceSpans(s.doc.Blocks[last].Spans, b.Offset, lastRunes)
	var merged []model.Span
	merged = append(merged, prefix...)
	if plain != "" {
		merged = append(merged, model.Span{Text: plain})
	}
	merged = append(merged, suffix...)
	updated := s.doc.Blocks[first].Clone()
	updated.Spans = normalizeSpans(merged)
	updated.Dirty = true
	updated.CleanSource = ""
	s.spliceBlocks(first, last+1, []model.Block{updated})
	caret := a.Offset + len([]rune(plain))
	s.focusedBlock = first
	s.selAnchor = Position{Block: first, Offset: caret}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
}

func cleanInlineAIMarkdown(raw string) string {
	trimmed := strings.TrimLeft(raw, " \t\r\n")
	if strings.HasPrefix(trimmed, "```") {
		rest := strings.TrimPrefix(trimmed, "```")
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			lang := strings.ToLower(strings.TrimSpace(rest[:nl]))
			if lang == "" || lang == "markdown" || lang == "md" {
				body := strings.TrimRight(rest[nl+1:], " \t\r\n")
				body = strings.TrimSuffix(body, "```")
				return strings.TrimSpace(body)
			}
		}
	}
	return strings.TrimSpace(raw)
}

// --- Paper Live Preview Rendering ---

func (s *Session) paintInlineAIOutline(c *ui.Context, blockID model.BlockID, topGap float32) {
	ai := s.inlineAI
	if ai == nil || ai.TargetChanged || ai.Status != aiStatusInput {
		return
	}
	isPart := false
	for _, p := range ai.Parts {
		if p.BlockID == blockID {
			isPart = true
			break
		}
	}
	if !isPart {
		return
	}
	pal := theme.Ocean()
	leftGutter := s.leftContentGutter()
	rightInset := s.rightContentInset()
	bleed := s.bandBleed()
	padY := s.scale(3)
	ui.Box(c.Key(fmt.Sprintf("inline-ai-outline-%d", blockID))).
		Absolute().Top(0).Left(0).Right(0).Bottom(0).IgnoreInput(true).
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			ring := ui.Rect{
				X: r.X + leftGutter - bleed,
				Y: r.Y + topGap - padY,
				W: max(r.W-leftGutter-rightInset+2*bleed, 0),
				H: max(r.H-topGap+2*padY, 0),
			}
			p.StrokeDashed(ring, pal.Accent.Alpha(0.85), 10, 1)
			if ai.Parts[0].BlockID == blockID {
				ai.PreviewRect = ring
			} else {
				ai.PreviewRect = unionRect(ai.PreviewRect, ring)
			}
			bui.RecordBounds("inline-ai-preview", ai.PreviewRect)
		})
}

func (s *Session) renderInlineAIPreviewRow(c *ui.Context, idx int, readOnly bool) (handled bool, hovered bool) {
	ai := s.inlineAI
	if ai == nil || ai.Status != aiStatusThinking || len(ai.Parts) == 0 {
		return false, false
	}
	firstIdx := s.blockIndexByID(ai.Parts[0].BlockID)
	lastIdx := s.blockIndexByID(ai.Parts[len(ai.Parts)-1].BlockID)
	if firstIdx < 0 || lastIdx < 0 {
		return false, false
	}
	lo, hi := min(firstIdx, lastIdx), max(firstIdx, lastIdx)
	if idx < lo || idx > hi {
		return false, false
	}
	if idx > lo {
		// Merged into the lead preview row.
		return true, false
	}

	pal := theme.Ocean()
	tintBG := pal.Editor().InlineAIDiffTint
	delFG := pal.DiffDelFG
	delBG := pal.DiffDelBG
	now := c.Now()
	staticVisual := inlineStreamStaticVisual(c.Preferences().ReduceMotion)

	source := ai.Partial
	parsedBlocks := ai.BlockCache.Update(source, s.parseMarkdownDoc)
	if !staticVisual {
		ai.Fade.Observe(ai.BlockCache.TotalRunes(), now)
	}
	runeStarts := ai.BlockCache.BlockRuneStarts()
	fader := ai.Fade.Fader(now, staticVisual)
	activelyFlowing := ai.Stream.PendingBytes() > 0 || (!ai.Stream.LastAdvanceAt().IsZero() && now.Sub(ai.Stream.LastAdvanceAt()) < 180*time.Millisecond)

	outerMaxW := s.outerFlowWidth()
	bleed := s.bandBleed()
	row := ui.Row(c.Key(fmt.Sprintf("ai-preview-%d", ai.Parts[0].BlockID))).
		FillWidth().MaxWidth(outerMaxW).Padding(6, max(s.rightContentInset()-bleed, 0), 6, max(s.leftContentGutter()-bleed, 0))
	s.recordBlockLayoutBounds(ai.Parts[0].BlockID, row)
	row.Children(func() {
		box := ui.Column(c.Key("inline-ai-preview-box")).FillWidth().MaxWidth(s.standardWidth()+2*bleed).
			Padding(8, 10).Gap(0).Radius(theme.RadiusLG).Background(tintBG)
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			p.StrokeDashed(r, pal.Accent, theme.RadiusLG, 1)
		})
		box.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			if ai.PreviewRect != r {
				ai.PreviewRect = r
				c.Invalidate()
			}
			bui.RecordBounds("inline-ai-preview", r)
		})

		box.Children(func() {
			if !ai.isEmptyCtx() {
				for pIdx, part := range ai.Parts {
					bIdx := s.blockIndexByID(part.BlockID)
					if bIdx < 0 {
						continue
					}
					blk := &s.doc.Blocks[bIdx]
					txt := blk.PlainText()
					if txt == "" {
						continue
					}
					runes := []rune(txt)
					s0 := clampInt(part.StartRune, 0, len(runes))
					s1 := clampInt(part.EndRune, s0, len(runes))
					if s0 == s1 {
						continue
					}
					frag := string(runes[s0:s1])
					ui.Box(c.Key(fmt.Sprintf("ai-struck-%d", pIdx))).FillWidth().Padding(theme.Space2, theme.Space6).Margin(0, 0, theme.Space4, 0).Radius(theme.RadiusSM).Background(delBG).
						Children(func() {
							ui.Text(c, frag).FontSize(s.scale(theme.FontEditor)).TextColor(delFG).Strikethrough().FillWidth()
						})
				}
			}

			if len(parsedBlocks) == 0 && ai.Status == aiStatusThinking {
				caretW := max(s.scale(2), 2)
				caretH := max(s.scale(18), 14)
				ui.Row(c.Key("aip-wait-cursor")).Height(max(s.scale(24), 20)).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(caretW, caretH).DrawOver(func(p *ui.Painter, r ui.Rect) {
						sv := inlineStreamStaticVisual(p.Preferences().ReduceMotion)
						alpha := inlineStreamCursorAlpha(p.Now(), sv, false)
						p.Fill(r, pal.Accent.Alpha(alpha), theme.RadiusXS)
						if !sv {
							p.AnimationFrame()
						}
					})
				})
			}

			numByIndent := make(map[int]int)
			for bIdx := range parsedBlocks {
				blk := &parsedBlocks[bIdx]
				for ind := range numByIndent {
					if ind > blk.Indent {
						delete(numByIndent, ind)
					}
				}
				numRun := 0
				if blk.Kind == model.BlockNumbered {
					if blk.ListIndex > 0 && numByIndent[blk.Indent] == 0 {
						numByIndent[blk.Indent] = blk.ListIndex
					} else {
						numByIndent[blk.Indent]++
					}
					numRun = numByIndent[blk.Indent]
				} else if !blk.Kind.IsList() && blk.Indent <= 0 {
					clear(numByIndent)
				}
				var prevBlk *model.Block
				if bIdx > 0 {
					prevBlk = &parsedBlocks[bIdx-1]
				}
				topGap := blockGutterSpacing(prevBlk, blk)
				if bIdx == 0 {
					topGap = 0
				}
				baseRune := 0
				if bIdx < len(runeStarts) {
					baseRune = runeStarts[bIdx]
				}
				isLast := bIdx == len(parsedBlocks)-1
				ui.Column(c.Key(fmt.Sprintf("aip-slot-%d", bIdx))).FillWidth().Padding(topGap, 0, 0, 0).Children(func() {
					s.renderPreviewNativeBlock(c, bIdx, blk, numRun, baseRune, fader, isLast, activelyFlowing)
				})
			}
		})
	})
	_ = readOnly
	return true, row.Hovered()
}

func (s *Session) renderPreviewNativeBlock(c *ui.Context, idx int, b *model.Block, listNum int, baseRune int, fader func(int) float32, isLast bool, activelyFlowing bool) {
	pal := theme.Ocean()
	fontSize, weight, lh := s.textMetrics(b.Kind)
	renderTrailingCursorRow := func() {
		caretW := max(s.scale(2), 2)
		caretH := max(s.scale(16), 12)
		ui.Row(c.Key(fmt.Sprintf("aip-tail-cur-%d", idx))).Height(max(s.scale(20), 16)).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(caretW, caretH).DrawOver(func(p *ui.Painter, r ui.Rect) {
				sv := inlineStreamStaticVisual(p.Preferences().ReduceMotion)
				alpha := inlineStreamCursorAlpha(p.Now(), sv, activelyFlowing)
				p.Fill(r, pal.Accent.Alpha(alpha), theme.RadiusXS)
				if !sv {
					p.AnimationFrame()
				}
			})
		})
	}
	renderRich := func(spans []ui.Span, fillWidth bool) ui.Element {
		spans = applyFadeToSpans(spans, pal.Text, baseRune, fader)
		if isLast {
			spans = appendInlineStreamCursor(spans, fontSize)
		}
		var el ui.Element
		if len(spans) == 0 {
			el = ui.Text(c, " ").FontSize(fontSize).LineHeight(lh)
		} else {
			el = ui.RichText(c, spans...).FontSize(fontSize).FontWeight(weight).LineHeight(lh).TextColor(pal.Text)
			if isLast {
				s.paintInlineStreamCursor(el, pal, activelyFlowing)
			}
		}
		if fillWidth {
			el.FillWidth()
		} else {
			el.Grow(1).MinWidth(0)
		}
		return el
	}
	switch b.Kind {
	case model.BlockDivider:
		hr := ui.Box(c.Key(fmt.Sprintf("aip-hr-%d", idx))).FillWidth().Height(1).MarginY(theme.Space6).Background(pal.Hairline)
		if fader != nil {
			if a := fader(baseRune); a < 0.999 {
				hr.Opacity(a)
			}
		}
		if isLast {
			renderTrailingCursorRow()
		}
	case model.BlockCode, model.BlockRawHTML:
		codeSize := theme.FontBody
		ui.Column(c.Key(fmt.Sprintf("aip-code-%d", idx))).FillWidth().Padding(theme.Space10, theme.Space12).Radius(theme.RadiusSM).
			Background(pal.CodeBlockBG).Children(func() {
			codeSpans := []ui.Span{{
				Text:  b.Code,
				Font:  resolvedCodeFont(),
				Size:  codeSize,
				Color: pal.Text,
			}}
			codeSpans = applyFadeToSpans(codeSpans, pal.Text, baseRune, fader)
			if isLast {
				codeSpans = appendInlineStreamCursor(codeSpans, codeSize)
			}
			rt := ui.RichText(c, codeSpans...).Font(resolvedCodeFont()).FontSize(codeSize).LineHeight(1.5).TextColor(pal.Text).FillWidth()
			if isLast {
				s.paintInlineStreamCursor(rt, pal, activelyFlowing)
			}
		})
	case model.BlockCallout:
		st := calloutTone(b.Callout, pal.Dark)
		card := ui.Box(c.Key(fmt.Sprintf("aip-callout-%d", idx))).FillWidth().
			Padding(38, theme.Space16, theme.Space12, 44).Radius(theme.RadiusLG).Background(st.BG).Border(1, st.Border)
		card.Children(func() {
			ui.Row(c).Absolute().Left(theme.Space12).Top(theme.Space6).Height(theme.HeightChrome).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				calloutIC := pal.TintedIconColors(st.Accent)
				calloutIC.Fill = st.IconFill
				icons.Draw(c, calloutIcon(b.Callout), 16, calloutIC)
				ui.Text(c, calloutLabel(b.Callout)).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(st.Text).SingleLine()
			})
			renderRich(s.buildDisplaySpans(0, b, fontSize, weight), true)
		})
	case model.BlockTable:
		if b.Table == nil || len(b.Table.Rows) == 0 || len(b.Table.Rows[0]) == 0 {
			return
		}
		grid := bui.TableGrid(c.Key(fmt.Sprintf("aip-tbl-%d", idx)), pal.Table().Border).FillWidth()
		if fader != nil {
			if a := fader(baseRune); a < 0.999 {
				grid.Opacity(a)
			}
		}
		renderPlainTableRows(c, grid, b.Table.Rows, theme.FontBody, 1, model.TableCell.PlainText)
		if isLast {
			renderTrailingCursorRow()
		}
	case model.BlockBullet, model.BlockNumbered, model.BlockTodo:
		depth := min(max(b.Indent, 0)/2, 3)
		indentPx := float32(min(max(b.Indent, 0), 12)) * editorIndentStep
		lineH := fontSize * lh
		ui.Row(c.Key(fmt.Sprintf("aip-list-%d", idx))).FillWidth().AlignItems(ui.Start).Children(func() {
			marker := ui.Row(c).Width(editorMarkerWidth+indentPx).Height(lineH).Shrink(0).Padding(0, 0, 0, indentPx)
			if b.Kind == model.BlockTodo {
				top := max((lineH-theme.CheckboxSize)*0.5, 0)
				marker.AlignItems(ui.Start).Children(func() {
					bui.TodoBox(c, ui.Box(c).Margin(top, 0, 0, 4.8), bui.TodoBoxOptions{Checked: b.Checked, Static: true})
				})
			} else {
				marker.Justify(ui.End).AlignItems(ui.Center).Children(func() {
					if b.Kind == model.BlockNumbered {
						col := pal.TextSecondary
						if depth == 0 {
							col = pal.Accent
						}
						ui.Text(c, fmt.Sprintf("%d", max(listNum, 1))).Font(resolvedCodeFont()).
							FontSize(fontSize*0.84).FontWeight(theme.WeightMono).TextColor(col).Padding(0, theme.Space8, 0, 0).SingleLine()
					} else {
						d := float32(5)
						if depth == 0 {
							d = 6
						}
						ui.Row(c).Height(lineH).AlignItems(ui.Center).Padding(0, 11-d/2, 0, 0).Children(func() {
							dot := ui.Box(c).Size(d, d).Radius(d / 2)
							switch depth {
							case 0:
								dot.Background(pal.Accent)
							case 1:
								dot.Background(pal.ListBullet)
							default:
								dot.Border(1.25, pal.ListBullet)
							}
						})
					}
				})
			}
			renderRich(s.buildDisplaySpans(0, b, fontSize, weight), false)
		})
	default:
		wrap := ui.Column(c.Key(fmt.Sprintf("aip-txt-%d", idx))).FillWidth()
		if b.Kind == model.BlockQuote {
			wrap.Padding(theme.Space2, 0, theme.Space2, theme.Space16).BorderWidth(0, 0, 0, 3).BorderColor(pal.QuoteBar)
		}
		wrap.Children(func() {
			renderRich(s.buildDisplaySpans(0, b, fontSize, weight), true)
		})
	}
}

// --- Floating Inline AI Panel ---

func (s *Session) renderInlineAIPanel(c *ui.Context) {
	ai := s.inlineAI
	if ai == nil {
		return
	}
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	busy := ai.Status == aiStatusThinking
	emptyCtx := ai.isEmptyCtx()

	vp, winW, winH := s.overlayViewport(c)
	if !ai.TargetChanged && ai.TargetRev != s.docRev {
		s.refreshInlineAITarget()
		busy = ai.Status == aiStatusThinking
	}
	if !busy && s.hasVisibleFindBar() {
		return
	}
	trigger := ai.PreviewRect
	if ai.TargetChanged {
		ai.Hidden = false
		trigger = draftRecoveryAnchor(vp)
	} else if !busy {
		a, b := orderedPositions(ai.TargetAnchor, ai.TargetHead)
		var visible bool
		if a == b {
			trigger = s.blockRectValue(ai.Parts[0].BlockID)
			visible = overlapsViewport(trigger, vp)
		} else {
			trigger, _, visible = s.rangeAnchorRect(vp, a, b)
		}
		if !visible {
			if !ai.Hidden {
				ai.InputHandle.CancelFocus()
			}
			ai.Hidden = true
			return
		}
		if ai.Hidden {
			ai.Hidden = false
			ai.FocusPending = !s.externalFocus && (!c.FocusTakesText() || ai.InputHandle.Focused(c))
		}
	} else if !overlapsViewport(trigger, vp) {
		// Even away from the rewrite, the Stop button must stay reachable.
		trigger = draftRecoveryAnchor(vp)
	}

	margin := bui.MenuPx(theme.Space12)
	gap := bui.MenuPx(10)
	panelW := min(bui.MenuPx(inlineAIPanelWidth), max(vp.W-2*margin, 0))
	heightLarge := bui.MenuPx(theme.HeightLarge)
	heightMicro := bui.MenuPx(theme.HeightMicro)
	space2 := bui.MenuPx(theme.Space2)
	space4 := bui.MenuPx(theme.Space4)
	space8 := bui.MenuPx(theme.Space8)
	space10 := bui.MenuPx(theme.Space10)
	space12 := bui.MenuPx(theme.Space12)
	fontSmall := bui.MenuPx(theme.FontSmall)
	chipH := bui.MenuPx(inlineAIChipH)
	chipGap := bui.MenuPx(inlineAIChipGap)
	chipAreaH := chipH*float32(inlineAIMaxChipRows) + chipGap*float32(inlineAIMaxChipRows-1)

	estH := bui.MenuPx(140)
	switch ai.Status {
	case aiStatusThinking:
		estH = heightLarge
	case aiStatusInput:
		scope := PromptScopeEdit
		if emptyCtx {
			scope = PromptScopeEmpty
		}
		entries := s.ensurePromptStore().list(scope)
		if len(entries) == 0 || ai.TargetChanged {
			estH = heightLarge
		} else {
			rows := chipRowIndices(entries)
			numRows := min(rows[len(rows)-1]+1, inlineAIMaxChipRows)
			chipsH := float32(numRows)*chipH + float32(max(numRows-1, 0))*chipGap
			estH = heightLarge + 1 + space8*2 + chipsH
		}
	}
	if ai.Error != "" {
		estH += bui.MenuPx(theme.LineSmall) + space8
	}
	sizeKey := fmt.Sprintf("inline-ai-%d", ai.Status)
	_, estH = s.measuredOrEstSize(sizeKey, panelW, estH)

	align := bui.AlignPinLeft
	if ai.TargetChanged {
		align = bui.AlignCenter
	}
	spec := bui.PlaceBelow(trigger).WithViewport(vp).
		WithAlignX(bui.AlignX{Kind: align}).WithGap(gap).WithMargin(margin)
	maxH := max(vp.H-2*margin, 0)
	estH = min(estH, maxH)
	pl := bui.ResolvePlacement(spec, panelW, estH, winW, winH)

	ui.Overlay(c, func() {
		shell := bui.ApplyPlacementMotion(
			bui.MenuShellSurface(
				ui.Column(c.Key("inline-ai")).Absolute().Left(pl.X).Top(pl.Y).Width(panelW).MaxHeight(maxH).Gap(0),
			),
			pl,
		)
		bui.Probe(shell, "inline-ai")
		s.recordOverlayPanel(sizeKey, shell)

		shell.Children(func() {
			if ai.Error != "" {
				ui.Text(c, ai.Error).FontSize(fontSmall).TextColor(pal.Danger).Padding(space8, space12, 0, space12).FillWidth()
			}

			// Capsule input or Thinking row
			capsule := ui.Row(c.Key("inline-ai-capsule")).FillWidth().Height(heightLarge).Padding(0, space8, 0, space12).
				Gap(space8).AlignItems(ui.Center)
			if glassShell {
				capsule.PaddingX(space10)
			}

			capsule.Children(func() {
				if busy {
					dotSz := bui.MenuPx(6)
					ui.Box(c).Size(dotSz, dotSz).DrawOver(func(p *ui.Painter, r ui.Rect) {
						sv := inlineStreamStaticVisual(p.Preferences().ReduceMotion)
						alpha := inlineStreamCursorAlpha(p.Now(), sv, true)
						p.Fill(r, pal.Accent.Alpha(alpha), theme.RadiusPill)
						if !sv {
							p.AnimationFrame()
						}
					})
					lbl := theme.Tr("正在生成…", "Generating…")
					ui.Text(c, lbl).FontSize(fontSmall).TextColor(pal.TextSecondary).Grow(1).SingleLine()
					stopBtn := ui.ButtonBase(c.Key("ai-stop")).Height(heightMicro).PaddingX(space8).Center().Radius(bui.MenuPx(theme.RadiusSM)).
						Cursor(ui.CursorPointer).Label(theme.Tr("停止", "Stop"))
					if glassShell {
						bui.GlassControlSurface(stopBtn, stopBtn.Hovered(), stopBtn.Pressed(), false)
					} else if stopBtn.Hovered() {
						stopBtn.Background(pal.Hover)
					}
					stopBtn.Children(func() {
						ui.Text(c, theme.Tr("停止", "Stop")).FontSize(fontSmall).TextColor(pal.TextSecondary).SingleLine()
					})
					bui.Probe(stopBtn, "ai-stop")
					if stopBtn.Clicked() {
						s.aiStop()
					}
				} else {
					icons.Draw(c, icons.Sparkles, bui.MenuPx(theme.IconInline), pal.DuoIconColors(pal.Accent))
					ph := inlineAIInputPlaceholder(emptyCtx)
					in := ui.TextInputBase(c.Key("inline-ai-input"), &ai.InputText).Grow(1).Height(bui.MenuPx(24)).Padding(0).
						FontSize(fontSmall).TextColor(pal.Text).CaretColor(pal.Accent).CaretWidth(2).
						Placeholder(ph).PlaceholderColor(pal.Placeholder).
						Label("inline-ai-input").Bind(&ai.InputHandle)
					if glassShell {
						in.MinWidth(0).Shrink(1)
					}
					bui.InputEditMenu(in)
					bui.Probe(in, "inline-ai-input")
					composing := in.Composing()
					in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
						if composing {
							return false
						}
						if k.Key == ui.KeyEscape && k.Mods == 0 {
							s.aiEscape()
							return true
						}
						if k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift) {
							return true
						}
						if k.Key == ui.KeyEnter && k.Mods == 0 {
							ai.InputText = k.Text()
							s.aiSubmitInput()
							return true
						}
						return false
					}))
					if ai.FocusPending {
						in.Focus()
						ai.FocusPending = false
					}
					if ai.SelectEndPending {
						n := utf8.RuneCountInString(ai.InputText)
						in.SetTextSelection(n, n)
						ai.SelectEndPending = false
					}
					if !composing && in.Submitted() {
						s.aiSubmitInput()
					}

					canSend := !ai.TargetChanged && !composing && strings.TrimSpace(ai.InputText) != ""
					sendBtn := bui.SendButton(c, bui.SendButtonOptions{
						ID: "ai-send", Label: theme.Tr("发送（回车）", "Send (Enter)"),
						Enabled: canSend, Size: heightMicro, IconSize: bui.MenuPx(theme.IconMicro),
					})
					bui.WrappedTooltip(c, sendBtn, fmt.Sprintf(theme.Tr("在线 AI 服务会收到指令、选区或当前块的内容（空白时为草稿），以及紧邻其前的最多 %d 个字符。", "Online AI receives your instruction, the selection or current block (draft if empty), and up to %d characters immediately before it."), inlineAIContextRunes))
					if sendBtn.Clicked() && canSend {
						s.aiSubmitInput()
					}
				}
			})

			if ai.TargetChanged {
				return
			}
			switch ai.Status {
			case aiStatusInput:
				scope := PromptScopeEdit
				if emptyCtx {
					scope = PromptScopeEmpty
				}
				entries := s.ensurePromptStore().list(scope)
				if len(entries) > 0 {
					footer := inlineAIFooter(ui.Column(c.Key("ai-chip-footer")), pal).Padding(space8)
					footer.Children(func() {
						renderGrid := func() {
							grid := ui.Row(c.Key("ai-chip-grid")).FillWidth().Wrap().AlignItems(ui.Center).Gap(chipGap)
							if !glassShell {
								grid.MaxHeight(chipAreaH).Clip()
							}
							grid.Children(func() {
								for ix, entry := range entries {
									it := entry
									short := it.ShortLabel()
									full := it.FullLabel()
									chip := ui.Row(c.Key(fmt.Sprintf("ai-chip-%d", ix)))
									if glassShell {
										if it.Kind != "preset" {
											short = full
										}
										bui.GlassControlSurface(chip, chip.Hovered(), false, it.Starred).
											Height(chipH).Padding(0, space4, 0, space8).Gap(space2).
											AlignItems(ui.Center).MaxWidthPercent(100)
									} else {
										bui.ChipSurface(chip, it.Starred).
											Height(chipH).Padding(0, space4, 0, space8).Gap(space2).
											Radius(bui.MenuPx(theme.RadiusSM))
									}
									chip.Children(func() {
										runID := fmt.Sprintf("ai-saved-prompt-%d", ix)
										runBtn := ui.ButtonBase(c.Key(runID)).Height(chipH).PaddingX(space2).
											AlignItems(ui.Center).Radius(bui.MenuPx(theme.RadiusXS)).Cursor(ui.CursorPointer).Label(full)
										if glassShell {
											runBtn.MinWidth(0).Shrink(1).MaxWidth(max(panelW-2*space8-bui.MenuPx(inlineAIChipChromeW), 0))
										}
										if full != "" {
											bui.Tooltip(c, runBtn, full)
										}
										runBtn.Children(func() {
											fg := pal.Text
											if runBtn.Hovered() {
												fg = pal.Accent
											}
											label := ui.Text(c, short).FontSize(fontSmall).TextColor(fg).SingleLine()
											if glassShell {
												label.MinWidth(0).Shrink(1).Ellipsis("…")
											}
										})
										bui.Probe(runBtn, runID)
										if runBtn.Clicked() {
											s.aiRunPromptTarget(it.promptTarget)
										}

										starID := fmt.Sprintf("ai-saved-star-%d", ix)
										starTip := theme.Tr("收藏该提示词（防被新输入顶掉）", "Star prompt to keep permanently")
										if it.Starred {
											starTip = theme.Tr("取消收藏该提示词", "Unstar prompt")
										}
										starSz := bui.MenuPx(20)
										starBtn := ui.ButtonBase(c.Key(starID)).Size(starSz, starSz).Center().Radius(bui.MenuPx(theme.RadiusXS)).
											Cursor(ui.CursorPointer).Label(starTip)
										if glassShell {
											starBtn.Shrink(0).Radius(theme.RadiusPill)
										}
										bui.Tooltip(c, starBtn, starTip)
										if starBtn.Hovered() {
											starBtn.Background(pal.Hover)
										}
										starBtn.Children(func() {
											ic := pal.DuoIconColors(pal.TextSecondary)
											if it.Starred {
												ic = pal.LitDuoIconColors(pal.Accent)
											}
											icons.DrawAnimated(c, icons.Star, bui.MenuPx(13), ic, it.Starred || starBtn.Hovered() || starBtn.Pressed())
										})
										bui.Probe(starBtn, starID)
										if starBtn.Clicked() {
											s.aiTogglePromptStar(scope, it.promptTarget)
										}
									})
								}
							})
						}
						if glassShell {
							bui.Scroll(c.Key("ai-chip-scroll")).FillWidth().MaxHeight(chipAreaH).Children(renderGrid)
						} else {
							renderGrid()
						}
					})
				}
			}
		})

		if shell.PressedOutside() {
			if ai.Status == aiStatusInput && strings.TrimSpace(ai.InputText) == "" {
				s.aiClose()
			}
		}
	})
}

func unionRect(a, b ui.Rect) ui.Rect {
	if a.W <= 0 || a.H <= 0 {
		return b
	}
	if b.W <= 0 || b.H <= 0 {
		return a
	}
	x1 := min(a.X, b.X)
	y1 := min(a.Y, b.Y)
	x2 := max(a.X+a.W, b.X+b.W)
	y2 := max(a.Y+a.H, b.Y+b.H)
	return ui.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

func (s *Session) parseMarkdownDoc(src string) *model.Doc {
	if s.codec != nil {
		return s.codec.Parse(src)
	}
	return fallbackParsePaste(src)
}

func (s *Session) serializeBlocks(blocks []model.Block) string {
	doc := &model.Doc{Blocks: blocks, TrailingLine: "\n"}
	if s.codec != nil {
		return s.codec.Serialize(doc)
	}
	return fallbackSerialize(doc)
}

func (s *Session) isMarkdownNote() bool {
	if s.notePath == "" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(s.notePath))
	return ext == "" || ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func (s *Session) canReplaceSelection() bool {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return false
	}
	a, b := s.orderedSelection()
	if a.Block < 0 || b.Block >= len(s.doc.Blocks) {
		return false
	}
	if a.Block != b.Block && s.crossesHiddenFold(a.Block, b.Block) && !s.selectionCoversWholeDoc(a, b) {
		return false
	}
	return true
}

func (s *Session) crossesHiddenFold(first, last int) bool {
	for i := first; i <= last && i < len(s.doc.Blocks); i++ {
		if s.isBlockHiddenByFold(i) {
			return true
		}
	}
	return false
}

func (s *Session) selectionCoversWholeDoc(a, b Position) bool {
	if s.doc == nil || len(s.doc.Blocks) <= 1 {
		return false
	}
	lastIdx := len(s.doc.Blocks) - 1
	return a.Block == 0 && a.Offset == 0 && b.Block == lastIdx && b.Offset == s.blockSelectionLen(lastIdx)
}

func tableCellAtRuneRange(tbl *model.TableData, startRune, endRune int) (row, col, relLo, relHi int, ok bool) {
	if tbl == nil || startRune > endRune {
		return 0, 0, 0, 0, false
	}
	pos := 0
	for rIdx, r := range tbl.Rows {
		for cIdx, cell := range r {
			clen := utf8.RuneCountInString(cell.PlainText())
			cStart, cEnd := pos, pos+clen
			if startRune >= cStart && endRune <= cEnd {
				return rIdx, cIdx, startRune - cStart, endRune - cStart, true
			}
			if startRune <= cEnd {
				// The range crosses a separator. No later cell can contain it.
				return 0, 0, 0, 0, false
			}
			pos = cEnd
			if cIdx+1 < len(r) {
				pos++ // '\t'
			}
		}
		if rIdx+1 < len(tbl.Rows) {
			pos++ // '\n'
		}
	}
	return 0, 0, 0, 0, false
}

// inlineAIFooter separates the actions from the prompt without covering the panel's glass.
func inlineAIFooter(el ui.Element, pal theme.Palette) ui.Element {
	el.FillWidth().BorderWidth(1, 0, 0, 0).BorderColor(pal.Hairline)
	if !theme.GlassShellEnabled() {
		r := bui.MenuPx(theme.RadiusXLInner)
		el.Background(pal.CodeBlockBG).Radius(0, 0, r, r)
	}
	return el
}
