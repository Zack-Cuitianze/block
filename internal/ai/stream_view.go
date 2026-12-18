package ai

import (
	"fmt"
	"html"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type mdPaletteKey struct {
	paper, text, textSecondary, accent, codeBlockBG, inlineCodeBG, hairline ui.Color
}

type cachedMsgEntry struct {
	role          string
	content       string
	toolCallID    string
	procLen       int
	srcLen        int
	attLen        int
	qSubmitted    bool
	appDec        model.ApprovalDecision
	appFailed     bool
	appErr        string
	hasPluginCard bool
	pluginCard    model.PluginInstallCard
	msg           model.ChatMessage
}

type cachedTurnCard struct {
	msgIdx     int
	question   *model.QuestionCard
	approval   *model.ApprovalCard
	pluginCard *model.PluginInstallCard
}

type cachedReply struct {
	replyIdx int
	content  string
}

type cachedTurn struct {
	key                     string
	startIdx                int
	endIdx                  int
	hasUser                 bool
	userText                string
	userAttachments         []model.Attachment
	userAttachmentsSeparate bool
	steps                   []model.ProcessStep
	notes                   []string
	liveSteps               []model.ProcessStep
	liveNotes               []string
	sources                 []model.SourceNote
	hasInteractive          bool
	outcome                 string
	cards                   []cachedTurnCard
	replies                 []cachedReply
	nextReplyIdx            int
	estLines                int
	estBlocks               int
	estEms                  float32
	estHasProc              bool
	estCardCount            int
	estAttH                 float32
}

// turnCopyRowHeight is the height of the reply copy action row (22px row + 4px gap).
const turnCopyRowHeight float32 = 26

func (t *cachedTurn) estimateHeight(m chatMetrics, contentW float32) float32 {
	estH := float32(0)
	parts := 0
	if t.hasUser {
		estH += 44 + t.estAttH
		parts++
	}
	if t.estHasProc {
		estH += 28
		parts++
	}
	if t.estCardCount > 0 {
		estH += float32(t.estCardCount) * 96
		parts += t.estCardCount
	}
	if len(t.replies) > 0 {
		// The copy row is carved out of turnGap, so it adds no height of its own.
		lines := float32(t.estLines)
		if contentW > 0 {
			// Long paragraphs wrap; each block also leaves about half a line unfilled.
			lines = max(lines, t.estEms*m.font/contentW+float32(t.estBlocks)*0.5)
		}
		estH += lines*m.line + float32(t.estBlocks)*m.innerGap
		parts += len(t.replies)
	}
	if len(t.sources) > 0 {
		estH += 40
		parts++
	}
	if parts > 1 {
		estH += float32(parts-1) * m.innerGap
	}
	return max(estH, 40) + m.turnGap
}

type cachedParsedMarkdown struct {
	blockCount int
	lineCount  int
	ems        float32
}

type scrollBottomSignature struct {
	convID          uint64
	turnCount       int
	partialLen      int
	partialThinkLen int
	partialStepsLen int
	lastReplyCount  int
	lastReplyBytes  int
}

type chatStreamCache struct {
	convID             uint64
	lastWidth          float32
	resizing           bool
	lastFullscreen     bool
	msgs               []cachedMsgEntry
	turns              []cachedTurn
	turnHeights        map[string]float32
	mdMeta             map[string]cachedParsedMarkdown
	lastScrollSig      scrollBottomSignature
	lastScrollSigValid bool
	lastScrollContentH float32
}

func newChatStreamCache() *chatStreamCache {
	return &chatStreamCache{
		turnHeights: make(map[string]float32),
		mdMeta:      make(map[string]cachedParsedMarkdown),
	}
}

func cloneSingleMessage(m model.ChatMessage) model.ChatMessage {
	cp := m
	if m.Process != nil {
		cp.Process = append([]model.ProcessStep(nil), m.Process...)
	}
	if m.Sources != nil {
		cp.Sources = append([]model.SourceNote(nil), m.Sources...)
	}
	if m.Refs != nil {
		cp.Refs = append([]string(nil), m.Refs...)
	}
	if m.Skills != nil {
		cp.Skills = append([]string(nil), m.Skills...)
	}
	if m.Attachments != nil {
		cp.Attachments = slices.Clone(m.Attachments)
	}
	if m.Question != nil {
		q := *m.Question
		q.Questions = append([]model.QuestionItem(nil), m.Question.Questions...)
		cp.Question = &q
	}
	if m.Approval != nil {
		a := *m.Approval
		cp.Approval = &a
	}
	if m.PluginCard != nil {
		pc := *m.PluginCard
		cp.PluginCard = &pc
	}
	return cp
}

func msgFingerprintMatches(cached cachedMsgEntry, m model.ChatMessage) bool {
	if cached.role != m.Role || cached.content != m.Content || cached.toolCallID != m.ToolCallID ||
		cached.procLen != len(m.Process) || cached.srcLen != len(m.Sources) || cached.attLen != len(m.Attachments) {
		return false
	}
	qSub := m.Question != nil && m.Question.Submitted
	if cached.qSubmitted != qSub {
		return false
	}
	var appDec model.ApprovalDecision
	var appFailed bool
	var appErr string
	if m.Approval != nil {
		appDec = m.Approval.Decision
		appFailed = m.Approval.Failed
		appErr = m.Approval.ErrorText
	}
	if cached.appDec != appDec || cached.appFailed != appFailed || cached.appErr != appErr {
		return false
	}
	hasPluginCard := m.PluginCard != nil
	var pluginCard model.PluginInstallCard
	if m.PluginCard != nil {
		pluginCard = *m.PluginCard
	}
	return cached.hasPluginCard == hasPluginCard && cached.pluginCard == pluginCard
}

func makeCachedMsgEntry(m model.ChatMessage) cachedMsgEntry {
	qSub := m.Question != nil && m.Question.Submitted
	var appDec model.ApprovalDecision
	var appFailed bool
	var appErr string
	if m.Approval != nil {
		appDec = m.Approval.Decision
		appFailed = m.Approval.Failed
		appErr = m.Approval.ErrorText
	}
	hasPluginCard := m.PluginCard != nil
	var pluginCard model.PluginInstallCard
	if m.PluginCard != nil {
		pluginCard = *m.PluginCard
	}
	return cachedMsgEntry{
		role:          m.Role,
		content:       m.Content,
		toolCallID:    m.ToolCallID,
		procLen:       len(m.Process),
		srcLen:        len(m.Sources),
		attLen:        len(m.Attachments),
		qSubmitted:    qSub,
		appDec:        appDec,
		appFailed:     appFailed,
		appErr:        appErr,
		hasPluginCard: hasPluginCard,
		pluginCard:    pluginCard,
		msg:           cloneSingleMessage(m),
	}
}

// textEms approximates the width of src on one line, in ems: wide scripts take
// a full em per rune, the rest about half.
func textEms(src string) float32 {
	var ems float32
	for _, r := range src {
		switch {
		case r == '\n':
		case r >= 0x2E80:
			ems++
		default:
			ems += 0.5
		}
	}
	return ems
}

func (sc *chatStreamCache) parseMarkdownMeta(src string) cachedParsedMarkdown {
	if meta, ok := sc.mdMeta[src]; ok {
		return meta
	}
	if len(sc.mdMeta) >= 256 {
		clear(sc.mdMeta)
	}
	// Only the placeholder needs an estimate. Parsing every offscreen reply
	// here would build the entire history before the first visible frame.
	blocks := 1 + strings.Count(src, "\n\n")
	lines := 1 + strings.Count(src, "\n") - (blocks - 1)
	meta := cachedParsedMarkdown{blockCount: blocks, lineCount: max(lines, 1), ems: textEms(src)}
	sc.mdMeta[src] = meta
	return meta
}

func (sc *chatStreamCache) syncLocked(found *model.Conversation) {
	if found == nil {
		sc.convID = 0
		sc.msgs = sc.msgs[:0]
		sc.turns = sc.turns[:0]
		clear(sc.turnHeights)
		return
	}
	if sc.convID != found.ID {
		sc.convID = found.ID
		sc.msgs = sc.msgs[:0]
		sc.turns = sc.turns[:0]
		clear(sc.turnHeights)
	}
	messages := found.Messages
	sharedLen := min(len(sc.msgs), len(messages))
	dirtyFrom := 0
	for dirtyFrom < sharedLen && msgFingerprintMatches(sc.msgs[dirtyFrom], messages[dirtyFrom]) {
		dirtyFrom++
	}
	if dirtyFrom == len(sc.msgs) && dirtyFrom == len(messages) {
		return
	}
	if len(messages) < len(sc.msgs) {
		clear(sc.msgs[len(messages):])
		sc.msgs = sc.msgs[:len(messages)]
	}
	for i := dirtyFrom; i < len(messages); i++ {
		m := messages[i]
		if i < len(sc.msgs) && msgFingerprintMatches(sc.msgs[i], m) {
			continue
		}
		entry := makeCachedMsgEntry(m)
		if i < len(sc.msgs) {
			sc.msgs[i] = entry
		} else {
			sc.msgs = append(sc.msgs, entry)
		}
	}
	// Include the preceding turn at a boundary: a changed or new message
	// may now belong to that turn instead of starting a new one.
	rebuildFrom := sort.Search(len(sc.turns), func(i int) bool {
		return sc.turns[i].endIdx >= dirtyFrom
	})
	start := 0
	replyIdx := 0
	if rebuildFrom > 0 {
		prev := &sc.turns[rebuildFrom-1]
		start = prev.endIdx
		replyIdx = prev.nextReplyIdx
	}
	clear(sc.turns[rebuildFrom:])
	sc.turns = sc.turns[:rebuildFrom]
	for start < len(sc.msgs) {
		end := start + 1
		for end < len(sc.msgs) && sc.msgs[end].msg.Role != "user" {
			end++
		}
		turnKey := fmt.Sprintf("%d-%d", found.ID, start)
		ct := cachedTurn{
			key:      turnKey,
			startIdx: start,
			endIdx:   end,
		}
		if sc.msgs[start].msg.Role == "user" {
			ct.hasUser = true
			ct.userText = sc.msgs[start].msg.Content
			ct.userAttachments = sc.msgs[start].msg.Attachments
			ct.userAttachmentsSeparate = sc.msgs[start].msg.AttachmentsSeparate
		}

		var turnSlice []model.ChatMessage
		for idx := start; idx < end; idx++ {
			m := sc.msgs[idx].msg
			turnSlice = append(turnSlice, m)
			if m.Role == "turn_outcome" {
				ct.outcome = m.Content
			}
			if m.Question != nil || m.Approval != nil || m.PluginCard != nil {
				card := cachedTurnCard{
					msgIdx:     idx,
					question:   m.Question,
					approval:   m.Approval,
					pluginCard: m.PluginCard,
				}
				replacedPlugin := false
				if m.PluginCard != nil && m.Question == nil && m.Approval == nil {
					for ci := range ct.cards {
						if ct.cards[ci].pluginCard != nil && ct.cards[ci].pluginCard.PluginID == m.PluginCard.PluginID &&
							ct.cards[ci].question == nil && ct.cards[ci].approval == nil {
							ct.cards[ci] = card
							replacedPlugin = true
							break
						}
					}
				}
				if !replacedPlugin {
					ct.cards = append(ct.cards, card)
				}
				if m.Question != nil && !m.Question.Submitted {
					ct.hasInteractive = true
				}
				if m.Approval != nil && (m.Approval.Decision == model.ApprovalPending || m.Approval.Failed) {
					ct.hasInteractive = true
				}
			}
		}

		ct.steps, ct.notes = collectTurnProcess(turnSlice, false, "", nil)
		ct.sources = collectTurnSources(turnSlice)

		if ct.hasUser {
			ct.estAttH = estimateAttachmentsHeight(ct.userAttachments)
		}
		ct.estHasProc = len(ct.steps) > 0
		ct.estCardCount = len(ct.cards)
		for idx := start; idx < end; idx++ {
			m := sc.msgs[idx].msg
			if m.Role == "assistant" && strings.TrimSpace(m.Content) != "" {
				meta := sc.parseMarkdownMeta(m.Content)
				ct.replies = append(ct.replies, cachedReply{
					replyIdx: replyIdx,
					content:  m.Content,
				})
				ct.estLines += meta.lineCount
				ct.estBlocks += meta.blockCount
				ct.estEms += meta.ems
				replyIdx++
			}
		}
		ct.nextReplyIdx = replyIdx
		sc.turns = append(sc.turns, ct)
		start = end
	}
}

func (c *Controller) renderMessageStream(cUI *ui.Context, pal theme.Palette, fullscreen bool, chrome *streamChromeState) {
	glassShell := c.panelGlassStyle()
	glassEdges := glassShell && !theme.GlassUsesOpaqueSurface(cUI.Preferences())
	c.mu.Lock()
	if c.streamCache == nil {
		c.streamCache = newChatStreamCache()
	}
	sc := c.streamCache
	prevConvID := sc.convID
	found := c.findConvLocked(c.currentID)
	hasConv := found != nil
	pluginMode := c.isCurrentPluginModeLocked()
	sc.syncLocked(found)
	turns := sc.turns
	turnHeights := sc.turnHeights
	panelW := c.panelWidth
	if !fullscreen && c.renderWidth > 0 {
		panelW = c.renderWidth
	} else if fullscreen {
		panelW = bui.FullWindowBounds(cUI).W
	}
	now := cUI.Now()
	resized := sc.lastWidth != panelW || sc.lastFullscreen != fullscreen
	wasResizing := sc.resizing
	// A pause while holding the splitter still belongs to the same drag.
	sc.resizing = !fullscreen && !sc.lastFullscreen && sc.lastWidth > 0 &&
		(resized || sc.resizing) && bui.PrimaryPointerDown(cUI)
	resizing := sc.resizing
	resized = resized || wasResizing && !resizing
	if resized {
		sc.lastScrollSigValid = false
		sc.lastWidth = panelW
		sc.lastFullscreen = fullscreen
		// Keep the last measured height of earlier, offscreen replies
		// until the final width is known.
		if !resizing {
			clear(turnHeights)
		}
	}
	st := c.runStateLocked(c.currentID)
	streaming := st != nil && st.streaming
	if c.indicatorWasStreaming && !streaming {
		c.indicatorGlintAt = now
	}
	c.indicatorWasStreaming = streaming
	indicatorGlintProg := float32(0)
	if !streaming && !c.indicatorGlintAt.IsZero() {
		if el := now.Sub(c.indicatorGlintAt).Seconds(); el >= 0 && el < 1.3 {
			indicatorGlintProg = float32(el / 1.3)
		}
	}
	partial := ""
	partialThink := ""
	var liveSteps []model.ProcessStep
	var liveNotes []string
	partialCount := 0
	if st != nil {
		partial = st.partialTextSnapshotLocked()
		if streaming {
			partialThink = st.partialThinkSnapshotLocked()
		}
	}
	if len(turns) > 0 {
		last := &turns[len(turns)-1]
		if streaming {
			partialCount = len(st.partialSteps)
			liveSteps, liveNotes = last.streamingProcess(partial, st.partialSteps)
		} else {
			last.liveSteps, last.liveNotes = nil, nil
		}
	}
	convID := c.currentID
	if prevConvID != convID {
		c.messagesScroll = ui.ScrollState{}
		c.lastScrollY = 0
		c.lastScrollMaxY = 0
		c.scrollToBottom = convID != 0
		c.scrollToBottomForce = convID != 0
		sc.lastScrollSigValid = false
		sc.lastScrollContentH = 0
	}
	lastScrollSig := sc.lastScrollSig
	lastScrollSigValid := sc.lastScrollSigValid
	lastScrollContentH := sc.lastScrollContentH
	scrollSig := scrollBottomSignature{
		convID:          convID,
		turnCount:       len(turns),
		partialLen:      len(partial),
		partialThinkLen: len(partialThink),
		partialStepsLen: partialCount,
	}
	if len(turns) > 0 {
		lastTurn := &turns[len(turns)-1]
		scrollSig.lastReplyCount = len(lastTurn.replies)
		for _, rep := range lastTurn.replies {
			scrollSig.lastReplyBytes += len(rep.content)
		}
	}
	wasRevealing := chrome != nil && chrome.lastReplyRevealing
	if chrome != nil {
		chrome.lastReplyRevealing = false
	}
	scrollMaxYIncreased := false
	// 贴底跟随：在底部时内容增长（发消息、流式输出、步骤追加）一直跟到底部；
	// 不写 math.MaxFloat32（否则 ScrollIntoView 在 place 夹紧前会把 Y 算成 0 跳到最顶部），
	// 改用底部零高度锚点的 ScrollIntoView(ScrollEnd) 贴底。
	if convID != 0 && prevConvID == convID {
		y, maxY := c.messagesScroll.Y, c.messagesScroll.MaxY
		scrollMaxYIncreased = maxY > c.lastScrollMaxY+0.5
		atBottom := y >= maxY-2
		if c.scrollToBottomForce {
			if atBottom {
				c.scrollToBottomForce = false
			}
		} else if c.scrollToBottom && !atBottom {
			followTail := streaming || wasRevealing || y > c.lastScrollY+0.5
			if !followTail || y < c.lastScrollY-2 {
				c.scrollToBottom = false
			}
		} else if !c.scrollToBottom && atBottom && (y > c.lastScrollY || (c.lastScrollMaxY > 0 && maxY <= 0)) {
			c.scrollToBottom = true
		}
		c.lastScrollY = y
		c.lastScrollMaxY = maxY
	}
	needScrollBottom := c.scrollToBottom && convID != 0
	forceScrollBottom := c.scrollToBottomForce && convID != 0
	emptyCentered := c.emptyCentered
	composerDockH := c.composerDockH
	var expandedSnap map[string]bool
	if len(c.expandedProcess) > 0 {
		expandedSnap = make(map[string]bool, len(c.expandedProcess))
		for k, expanded := range c.expandedProcess {
			if expanded {
				expandedSnap[k] = true
			}
		}
	}
	var expandedStepSnap map[string]bool
	if len(c.expandedStepDetails) > 0 {
		expandedStepSnap = make(map[string]bool, len(c.expandedStepDetails))
		for k, expanded := range c.expandedStepDetails {
			if expanded {
				expandedStepSnap[k] = true
			}
		}
	}
	c.mu.Unlock()

	scrollWrap := ui.Column(cUI.Key("ai-chat-scroll-wrap")).FillWidth().Grow(1).MinHeight(0)
	// Keep the edge fades narrow. A mask covering the entire glass
	// viewport makes MyGo rasterize it and every nested clip at every width.
	var topInset, bottomInset float32
	if !glassShell {
		drawScrollEdgeMasks(scrollWrap, &c.messagesScroll, pal)
	} else if glassEdges {
		if c.messagesScroll.Y > theme.Space2 {
			topInset = theme.GlassTitlebarHeight - theme.Space8
		}
		if !emptyCentered && composerDockH > 0 {
			bottomInset = max(0, composerDockH-theme.GlassGroupGap)
		}
		if topInset > 0 || bottomInset > 0 {
			scrollWrap.ClipInset(topInset, 0, bottomInset, 0, 0)
		}
	}
	scrollWrap.Children(func() {
		scroll := bui.Scroll(cUI.Key("ai-chat-scroll"), &c.messagesScroll).FillWidth().Grow(1).MinHeight(0)
		bui.Probe(scroll, "ai-chat-scroll")
		scroll.ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind != ui.InputScroll {
				return
			}
			c.mu.Lock()
			if ev.DY < 0 {
				c.scrollToBottom = false
				c.scrollToBottomForce = false
			} else if ev.DY > 0 && c.messagesScroll.Y >= c.messagesScroll.MaxY-2 {
				c.scrollToBottom = true
			}
			c.mu.Unlock()
		})
		scrollBounds := scroll.LayoutBounds()
		scrollH := scrollBounds.H
		process := processLayout{
			resizing:      resizing,
			reflow:        resized,
			width:         panelW,
			measureLeft:   3,
			keepPosition:  !needScrollBottom && scrollH > 0,
			viewportTop:   scrollBounds.Y,
			expandedSteps: expandedStepSnap,
		}
		if needScrollBottom && scrollH <= 0 {
			c.requestRedraw()
		}
		scrollY := min(c.messagesScroll.Y, c.messagesScroll.MaxY)
		// On mount the scroll node has no bounds yet. Use the window as a
		// conservative viewport until layout supplies the actual height.
		viewportH := scrollH
		if viewportH <= 0 {
			_, viewportH = cUI.Size()
		}
		overscan := max(viewportH*1.5, 600)
		visTop := scrollY - overscan
		visBot := scrollY + viewportH + overscan

		scroll.Children(func() {
			skipScrollBottom := false
			contentH := float32(0)
			m := chatMetricsFor(fullscreen)
			if glassEdges {
				m.padTop += theme.GlassTitlebarHeight
				if !emptyCentered {
					dockH := composerDockH
					if dockH <= 0 {
						dockH = 124
					}
					m.padBottom += dockH
				}
			}
			if glassShell {
				m.innerGap = max(m.innerGap, theme.GlassGroupGap)
			}
			outer := ui.Column(cUI).FillWidth().Padding(m.padTop, m.padX, m.padBottom, m.padX).Gap(0)
			if hasConv && (len(turns) > 0 || streaming) {
				outer.Selectable()
				bui.InputEditMenu(outer)
			}
			if fullscreen {
				outer.MaxWidth(theme.AIChatColumnMax).Margin(0, ui.Auto)
			}
			outer.Children(func() {
				if !hasConv || (len(turns) == 0 && !streaming) {
					if pluginMode {
						c.renderPluginEmptyState(cUI, pal, fullscreen, max(scrollH-m.padTop-m.padBottom, 0))
					} else {
						c.renderEmptySuggestions(cUI, pal, fullscreen, max(scrollH-m.padTop-m.padBottom, 0))
					}
					return
				}

				const virtualizeThreshold = 8
				contentW := panelW - 2*m.padX
				if fullscreen {
					contentW = min(panelW, theme.AIChatColumnMax) - 2*m.padX
				}
				// ScrollIntoView runs after layout. Build the destination viewport
				// immediately instead of mounting every turn while Y is still zero.
				if (resizing || len(turns) > virtualizeThreshold) && needScrollBottom && (forceScrollBottom || resized || scrollH <= 0) {
					bottom := m.padTop
					for i := range turns {
						h := turnHeights[turns[i].key]
						if h <= 0 {
							h = turns[i].estimateHeight(m, contentW)
						}
						bottom += h
					}
					visTop, visBot = bottom-viewportH-overscan, bottom+overscan
				}
				curY := m.padTop
				// A run of offscreen turns occupies one spacer, regardless of
				// history length. Split at visible or pinned interactive turns.
				spacerStart := -1
				var spacerY float32
				flushSpacer := func() {
					if spacerStart >= 0 {
						ui.Box(cUI.Key("ai-turn-ph-" + turns[spacerStart].key)).FillWidth().Height(curY - spacerY).Shrink(0)
						spacerStart = -1
					}
				}
				for ti := range turns {
					t := &turns[ti]
					isLastTurn := ti == len(turns)-1
					turnStreaming := streaming && isLastTurn

					h := turnHeights[t.key]
					history := len(turns) > virtualizeThreshold && ti < len(turns)-2
					measured := resizing && h > 0 && !isLastTurn
					canVirtualize := (history || measured) && viewportH > 0 &&
						!turnStreaming &&
						!t.hasInteractive &&
						!expandedSnap[t.key]
					if canVirtualize {
						phH := h
						if phH <= 0 {
							phH = t.estimateHeight(m, contentW)
						}
						yBottom := curY + phH
						if yBottom < visTop || curY > visBot {
							if spacerStart < 0 {
								spacerStart, spacerY = ti, curY
							}
							curY = yBottom
							continue
						}
					}

					flushSpacer()
					hasCopyRow := !turnStreaming && len(t.replies) > 0
					turnPadBottom := m.turnGap
					if hasCopyRow {
						turnPadBottom = max(m.turnGap-turnCopyRowHeight, 0)
					}
					turnWrap := ui.Column(cUI.Key("ai-turn-"+t.key)).FillWidth().Gap(m.innerGap).Padding(0, 0, turnPadBottom, 0)
					turnWrap.Children(func() {
						if t.hasUser {
							c.renderUserMessage(cUI, pal, m, convID, t.startIdx, t.userText, t.userAttachments, t.userAttachmentsSeparate)
						}

						if skin := theme.ActiveSkin(); skin != nil && skin.AIIndicator != nil && isLastTurn && (turnStreaming || indicatorGlintProg > 0) {
							renderSkinAIIndicator(cUI, pal, skin.AIIndicator, turnStreaming, indicatorGlintProg)
						}

						steps := t.steps
						notes := t.notes
						thinkText := ""
						if turnStreaming {
							steps, notes = liveSteps, liveNotes
							thinkText = partialThink
						}
						if len(steps) > 0 || (turnStreaming && strings.TrimSpace(thinkText) != "") {
							if c.renderProcessCard(cUI, pal, t.key, t.outcome, steps, notes, turnStreaming, partial, thinkText, expandedSnap[t.key], chrome, &process) {
								skipScrollBottom = true
							}
						}

						if len(t.cards) > 0 {
							renderCards := func() {
								for _, card := range t.cards {
									if card.question != nil {
										c.renderQuestionCard(cUI, pal, m, convID, card.msgIdx, card.question)
									}
									if card.approval != nil {
										c.renderApprovalCard(cUI, pal, m, convID, card.msgIdx, card.approval)
									}
									if card.pluginCard != nil {
										c.renderPluginCard(cUI, pal, m, convID, card.msgIdx, card.pluginCard)
									}
								}
							}
							if glassShell && len(t.cards) > 1 {
								ui.Column(cUI).FillWidth().Gap(theme.GlassGroupGap).Children(renderCards)
							} else {
								renderCards()
							}
						}

						{
							var turnCopyText string
							if hasCopyRow {
								if len(t.replies) == 1 {
									turnCopyText = t.replies[0].content
								} else {
									parts := make([]string, len(t.replies))
									for i, rep := range t.replies {
										parts[i] = rep.content
									}
									turnCopyText = strings.Join(parts, "\n\n")
								}
							}
							nextReplyIdx := t.nextReplyIdx
							for ri, rep := range t.replies {
								showCopy := hasCopyRow && ri == len(t.replies)-1
								c.renderAssistantReply(cUI, pal, fullscreen, convID, rep.replyIdx, rep.content, showCopy, isLastTurn, turnCopyText, false, chrome)
								nextReplyIdx = rep.replyIdx + 1
							}
							if turnStreaming && strings.TrimSpace(partial) != "" {
								c.renderAssistantReply(cUI, pal, fullscreen, convID, nextReplyIdx, partial, false, isLastTurn, "", true, chrome)
							}
						}

					})
					if b := turnWrap.Bounds(); b.H > 0 {
						turnHeights[t.key] = b.H
						curY += b.H
					} else if h > 0 {
						curY += h
					} else {
						curY += t.estimateHeight(m, contentW)
					}
				}
				flushSpacer()
				contentH = curY
			})
			if process.pending {
				cUI.Invalidate()
			}
			anchor := ui.Box(cUI.Key("ai-chat-bottom")).Height(0)
			if needScrollBottom && !skipScrollBottom {
				revealing := chrome != nil && chrome.lastReplyRevealing
				justFinishedReveal := wasRevealing && !revealing
				sigChanged := !lastScrollSigValid || lastScrollSig != scrollSig
				contentHChanged := contentH > lastScrollContentH+0.5 || contentH < lastScrollContentH-0.5
				followTailGrowth := (streaming || revealing || wasRevealing) && (contentHChanged || scrollMaxYIncreased)
				if forceScrollBottom || process.reflow || sigChanged || followTailGrowth || justFinishedReveal || scrollH <= 0 {
					var scrollAnim *ui.Animation
					if (streaming || revealing || justFinishedReveal) && !forceScrollBottom && !resized && !process.reflow {
						scrollAnim = streamingScrollAnimation()
					}
					anchor.ScrollIntoView(ui.ScrollIntoViewOptions{
						Block:     ui.ScrollEnd,
						Animation: scrollAnim,
					})
					c.mu.Lock()
					if c.streamCache != nil && c.streamCache.convID == convID {
						c.streamCache.lastScrollSig = scrollSig
						c.streamCache.lastScrollSigValid = true
						c.streamCache.lastScrollContentH = contentH
					}
					c.mu.Unlock()
				}
			}
		})
		if topInset > 0 {
			bui.GlassTopScrollEdge(cUI, "ai-chat-fade-top", pal.Glass(false).SlabBG).
				Top(topInset).Height(theme.Space8 + theme.Space12)
		}
		if bottomInset > 0 {
			bui.GlassBottomScrollEdge(cUI, "ai-chat-fade-bottom", pal.Glass(false).SlabBG, theme.Space24+theme.Space8).
				Bottom(bottomInset)
		}
	})
}

// The run can update a step in place. Compare its full value under the
// controller lock and reuse the immutable snapshot across resize frames.
// Rebuilding the turn also discards the snapshot of its previous base.
func (t *cachedTurn) streamingProcess(partial string, pending []model.ProcessStep) ([]model.ProcessStep, []string) {
	if len(pending) == 0 {
		t.liveSteps, t.liveNotes = nil, nil
		if live, ok := streamingLiveStep(partial, len(t.steps) > 0); ok {
			return []model.ProcessStep{live}, t.notes
		}
		return t.steps, t.notes
	}
	n := len(t.steps)
	if len(t.liveSteps) == n+len(pending) && slices.Equal(t.liveSteps[n:], pending) {
		return t.liveSteps, t.liveNotes
	}
	t.liveSteps = slices.Concat(t.steps, pending)
	t.liveNotes = t.notes
	var seen map[string]bool
	for i := range pending {
		ref := strings.TrimSpace(pending[i].FileRef)
		if ref == "" {
			continue
		}
		if seen == nil {
			seen = make(map[string]bool, len(t.notes))
			for _, note := range t.notes {
				seen[note] = true
			}
			t.liveNotes = slices.Clip(t.notes)
		}
		if !seen[ref] {
			seen[ref] = true
			t.liveNotes = append(t.liveNotes, ref)
		}
	}
	return t.liveSteps, t.liveNotes
}

// streamingLiveStep is the trailing step of a running turn: a waiting placeholder
// only before any step exists; once text arrives or real steps exist, nothing
// extra is appended so the answer itself leads without redundant rows.
func streamingLiveStep(partial string, haveSteps bool) (model.ProcessStep, bool) {
	st := model.ProcessStep{ID: "streaming", Kind: model.ToolKindThink}
	if strings.TrimSpace(partial) != "" || haveSteps {
		return st, false
	}
	st.Title = theme.Tr("等待模型响应", "Waiting for model response")
	return st, true
}

func (c *Controller) renderUserMessage(cUI *ui.Context, pal theme.Palette, m chatMetrics, convID uint64, idx int, text string, atts []model.Attachment, separate bool) {
	ais := pal.AISurface()
	cleanText := displayUserMessageText(text, atts, separate)
	hasText := strings.TrimSpace(cleanText) != ""
	ui.Row(cUI.Key(fmt.Sprintf("user-row-%d-%d", convID, idx))).FillWidth().Justify(ui.End).
		Transition(probeSafeTransition(bui.CascadeItemTransition(idx, true))).Children(func() {
		ui.Column(cUI).FillWidth().AlignItems(ui.End).Gap(theme.Space6).Children(func() {
			if len(atts) > 0 {
				c.renderUserMessageAttachments(cUI, pal, convID, idx, atts, !hasText)
			}
			if hasText || len(atts) == 0 {
				bubble := ui.Box(cUI).MaxWidthPercent(theme.AIChatBubbleMaxPct).Padding(theme.Space8, theme.Space12)
				if c.panelGlassStyle() {
					bui.GlassUserBubbleSurface(bubble)
					if theme.GlassUsesOpaqueSurface(cUI.Preferences()) {
						bubble.Background(pal.Glass(false).AIUserBubbleBG.Over(pal.Sidebar))
					}
				} else {
					bubble.Radius(theme.RadiusXL).Background(ais.UserBubbleBG)
				}
				bui.Probe(bubble, "ai-user-message")
				bubble.Children(func() {
					lineHeight := float32(20.0 / 14.0)
					if c.panelGlassStyle() {
						lineHeight = m.lineHeight()
					}
					if spans, ok := userMessageAttachmentSpans(cleanText, atts, pal); ok {
						ui.RichText(cUI, spans...).FontSize(m.font).LineHeight(lineHeight).TextColor(pal.Text)
					} else {
						ui.Text(cUI, cleanText).FontSize(m.font).LineHeight(lineHeight).TextColor(pal.Text)
					}
				})
			}
		})
	})
}

func (c *Controller) renderAssistantReply(cUI *ui.Context, pal theme.Palette, fullscreen bool, convID uint64, replyIdx int, text string, copyable bool, alwaysShowCopy bool, copyText string, isStreaming bool, chrome *streamChromeState) {
	boxKey := fmt.Sprintf("reply-%d-%d", convID, replyIdx)
	wrap := ui.Column(cUI.Key(boxKey)).FillWidth().Gap(theme.Space4)
	if !isStreaming {
		wrap.Transition(probeSafeTransition(bui.CascadeItemTransition(replyIdx, false)))
	}
	hoveredWrap := wrap.Hovered()
	focusedWrap := wrap.FocusWithin()
	mdOpts := c.markdownOptions(pal, fullscreen, chrome)

	wrap.Children(func() {
		msgBox := ui.Box(cUI.Key(boxKey + "-md")).FillWidth()
		bui.Probe(msgBox, "ai-assistant-message")
		var mdEl ui.Element
		msgBox.Children(func() {
			if isStreaming {
				mdEl = markdown.Stream(cUI, text, mdOpts)
			} else {
				mdEl = markdown.View(cUI, text, mdOpts)
			}
		})
		if chrome != nil && !streamInstantSettle() && !markdown.Revealed(mdEl) {
			chrome.lastReplyRevealing = true
		}
		if copyable {
			revealed := streamInstantSettle() || markdown.Revealed(mdEl)
			revealTarget := float32(0)
			if revealed {
				revealTarget = 1
			}
			revealAlpha := bui.RevealTo(wrap, "ai-msg-copy-reveal", revealTarget)
			copyID := fmt.Sprintf("ai-msg-copy-%d", replyIdx)
			ui.Row(cUI).FillWidth().Height(22).Justify(ui.Start).AlignItems(ui.Center).Children(func() {
				copyBtn := bui.IconButton(cUI, icons.Copy, bui.IconButtonOptions{
					ID:       copyID,
					Label:    theme.Tr("复制回复", "Copy reply"),
					Tooltip:  theme.Tr("复制", "Copy"),
					Size:     22,
					IconSize: 14,
					Disabled: !revealed,
				})
				op := float32(0)
				if revealed {
					if alwaysShowCopy || hoveredWrap || focusedWrap || copyBtn.Hovered() {
						op = 1
					}
					op *= revealAlpha
				}
				copyBtn.Opacity(op)
				if revealed && copyBtn.Clicked() {
					c.mu.Lock()
					c.cancelPendingClipboardLocked()
					c.mu.Unlock()
					cUI.WriteClipboard(copyText)
				}
			})
		}
	})
}

func (c *Controller) markdownOptions(pal theme.Palette, fullscreen bool, chrome *streamChromeState) *markdown.Options {
	key := mdPaletteKey{
		paper:         pal.Paper,
		text:          pal.Text,
		textSecondary: pal.TextSecondary,
		accent:        pal.Accent,
		codeBlockBG:   pal.CodeBlockBG,
		inlineCodeBG:  pal.InlineCodeBG,
		hairline:      pal.Hairline,
	}
	m := chatMetricsFor(fullscreen)
	codeFont := aiResolvedCodeFont()
	imageScope := ""
	if c.host != nil {
		imageScope = filepath.Dir(c.host.ActiveNotePath()) + "\x00" + c.host.ActiveNotebook()
	}
	if c.mdImageScope != imageScope {
		// A relative address means another file now: drop the cached images.
		c.mdImageScope = imageScope
		c.mdOpts = markdown.Options{}
	}
	if c.mdOpts.Theme == nil || c.mdThemeKey != key || c.mdOpts.Theme.CodeFont != codeFont ||
		c.mdOpts.Theme.FontSize != m.font || c.mdOpts.Theme.LineHeight != m.lineHeight() {
		c.mdThemeKey = key
		c.mdOpts.ShareSelection = true
		c.mdOpts.Reveal = aiMarkdownReveal()
		c.mdOpts.Theme = aiMarkdownTheme(pal, m, chrome)
	}
	if c.mdOpts.CodeBlock == nil {
		c.mdOpts.CodeBlock = c.renderAICodeBlock
	}
	if c.mdOpts.LoadImage == nil {
		c.mdOpts.LoadImage = c.loadMarkdownImage
	}
	if c.mdOpts.CodeLink == nil {
		c.mdOpts.CodeLink = c.resolveAICodeLink
	}
	if c.mdOpts.OnLink == nil {
		c.mdOpts.OnLink = c.openAILink
	}
	return &c.mdOpts
}

func collectTurnProcess(turn []model.ChatMessage, streaming bool, partial string, partialSteps []model.ProcessStep) ([]model.ProcessStep, []string) {
	var steps []model.ProcessStep
	var notes []string
	seenNotes := make(map[string]bool)
	addNote := func(n string) {
		n = strings.TrimSpace(n)
		if n != "" && !seenNotes[n] {
			seenNotes[n] = true
			notes = append(notes, n)
		}
	}

	for _, m := range turn {
		for _, st := range m.Process {
			steps = append(steps, st)
			if st.FileRef != "" {
				addNote(st.FileRef)
			}
		}
		for _, s := range m.Sources {
			addNote(s.Title)
		}
	}
	if streaming {
		for _, st := range partialSteps {
			steps = append(steps, st)
			if st.FileRef != "" {
				addNote(st.FileRef)
			}
		}
		if live, ok := streamingLiveStep(partial, len(steps) > 0); ok {
			steps = append(steps, live)
		}
	}
	return steps, notes
}

// latestStreamLine is the newest non-empty line of a reply being written, as plain text.
func latestStreamLine(s string) string {
	lines := strings.Split(s, "\n")
	// Code is shown as written: print("**hi**") keeps its stars.
	same := make([]int, len(lines))
	code := bui.DiffFenceMask(lines, same)
	// Only a table's own separator is skipped; a later "| --- |" is a data row.
	_, seps := bui.DiffTableRoles(lines, same)
	// Show reference text and skip definitions consumed by the note parser.
	refs, defs := bui.DiffReferences(lines, same)
	// Only a table row's edge bars are its own: "| 是 Shell 的管道符" keeps its "|".
	cols := bui.DiffTableCols(lines, same)
	// Preserve ordered markers that the note reads as literal text.
	nums := bui.DiffListNumbers(lines, same)
	// A setext underline ("===") only makes the line above a heading.
	setext := bui.DiffSetextLevels(lines, same)
	fences, quotes := bui.DiffFenceLines(lines, same)
	// Only a quote's first "[!NOTE]" marks an alert, which shows no text of its own.
	alerts := bui.DiffAlertTitles(lines, same)
	// A formula shows its source without the "$$" lines around it.
	math := bui.DiffMathMask(lines, same)
	// "安装完成\" over more text breaks the line there; at a paragraph's end the "\" is text.
	breaks := bui.DiffHardBreaks(lines, same)
	for i := len(lines) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(lines[i])
		// A fence line is no text of its own: after "```" closes, the code shows.
		if raw == "" || seps[i] || fences[i] || setext[i] < 0 || defs[i] && !code[i] {
			continue
		}
		if math[i] && !code[i] {
			if f := plainMathText(raw); f != "" {
				return plainClip(f)
			}
			continue
		}
		// A quote line with nothing behind its ">" only separates paragraphs.
		if !code[i] && strings.Trim(raw, "> \t") == "" {
			continue
		}
		// A rule ("---") or an alert marker ("> [!NOTE]") is no text.
		if !code[i] && (plainRuleRE.MatchString(raw) || alerts[i] != "") {
			continue
		}
		// "$$x^2$$" alone on its line is a formula too.
		if !code[i] && plainMathLineRE.MatchString(raw) {
			if f := plainMathText(raw); f != "" {
				return plainClip(f)
			}
			continue
		}
		t := raw
		// Code in a quoted fence shows without the quote's markers.
		for q := quotes[i]; q > 0 && strings.HasPrefix(t, ">"); q-- {
			t = strings.TrimPrefix(strings.TrimPrefix(t, ">"), " ")
		}
		if !code[i] {
			if breaks[i] {
				raw = raw[:len(raw)-1]
			}
			if nums[i] == -1 {
				if m := plainParaMarkerRE.FindStringSubmatchIndex(raw); m != nil {
					raw = raw[:m[3]] + `\` + raw[m[3]:]
				}
			}
			// An indented line under paragraph text is text: "    1. 启动服务" keeps "1.".
			if setext[i] == bui.DiffParaText {
				raw = bui.InlineStart(raw)
			}
			t = plainInline(raw, refs[i], cols[i] > 0)
		}
		if t == "" {
			// 只有 ** 等半截标记时保留原文，避免实时行退回“正在生成回答”。
			t = raw
		}
		return plainClip(t)
	}
	return ""
}

// plainURLUnescaper drops the escapes PlainLinks puts on a link's text:
// "<https://x/?q=go&lang=zh>" keeps its "&".
var plainURLUnescaper = strings.NewReplacer(`\\`, `\`, "\\`", "`", `\*`, "*", `\_`, "_", `\~`, "~",
	`\[`, "[", `\]`, "]", `\$`, "$", `\&`, "&", "&#91;", "[", "&#93;", "]")

// plainClip keeps the last 80 characters of a live line.
func plainClip(t string) string {
	if r := []rune(t); len(r) > 80 {
		return "…" + string(r[len(r)-80:])
	}
	return t
}

// plainMathText is a display math line without its "$$" or "\[" "\]" delimiters.
func plainMathText(t string) string {
	for _, d := range [2][2]string{{"$$", "$$"}, {`\[`, `\]`}} {
		t = strings.TrimSuffix(strings.TrimPrefix(t, d[0]), d[1])
	}
	return strings.TrimSpace(t)
}

// plainRuleRE matches a thematic break ("---", "* * *"), behind quote markers too.
var plainRuleRE = regexp.MustCompile(`^(?:>\s*)*(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$`)

// plainMathLineRE matches a one-line display formula ("$$x^2$$", `\[x^2\]`); with
// a closer inside ("$$a$$ + $$b$$") the line holds inline formulas instead.
var plainMathLineRE = regexp.MustCompile(`^(?:\$\$(?:[^$]|\$[^$])+\$\$|\\\[(?:[^\\]|\\[^\]])+\\\])$`)

// plainBreakRE matches a line break tag ("<br>", "<BR/>").
var plainBreakRE = regexp.MustCompile(`(?i)^<br\b`)

// plainTagRE matches an inline HTML tag the note styles ("<kbd>", "</kbd>", "<br/>");
// any other ("<TOKEN>", "<div>") shows as written, as in the note.
var plainTagRE = regexp.MustCompile(`(?i)</?(?:br|b|strong|i|em|u|ins|s|del|strike|code|kbd|samp|mark|sub|sup|small)(?:\s[^<>]*)?/?>`)

// plainBlockPrefixRE matches leading quote and list markers (not "-5") and a heading
// marker after them; what follows a heading is its text: "## 1. 安装" keeps "1.".
// A task item's box goes too: "- [x] 备份完成" reads 备份完成.
var plainBlockPrefixRE = regexp.MustCompile(`^(?:>\s*|(?:[-*+]|\d{1,9}[.)])\s+(?:\[[ xX]\]\s+)?)*(?:#{1,6}\s+)?`)

// plainInlineMathRE matches an inline formula: "\(…\)", "\[…\]" or "$$…$$".
var plainInlineMathRE = regexp.MustCompile(`\\\(.+?\\\)|\\\[.+?\\\]|\$\$.+?\$\$`)

// plainEntityRE matches an HTML entity reference, which ends with ";".
var plainEntityRE = regexp.MustCompile(`&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// plainClosingHashRE matches an ATX heading's optional closing "#"s ("## 安装 ##").
var plainClosingHashRE = regexp.MustCompile(`(?:^|\s+)#+\s*$`)

// plainParaMarkerRE finds an ordered marker ("2." behind any ">") read as paragraph text.
var plainParaMarkerRE = regexp.MustCompile(`^(?:>\s*)*\d{1,9}()[.)]`)

// plainEmphasisREs match **bold**, __bold__, *italic*, _italic_ and ~~struck~~ text.
// Stars may sit inside a word ("设置API**密钥**后"); underscores may not, so
// snake_case stays, and Python's 2**3 or a lone "**" has no closer and stays too.
// Doubled markers go first, so "**x**" is never read as "*" around "*x*", and bold
// may hold italic ("**再看 *配置***").
var plainEmphasisREs = []*regexp.Regexp{
	regexp.MustCompile(`(^|[^*\\])\*\*(\S(?:.*?\S)??)\*\*($|[^*])`),
	regexp.MustCompile(`(^|[^\p{L}\p{N}_\\])__(\S(?:.*?\S)??)__($|[^\p{L}\p{N}_])`),
	// A single "~" may sit inside: "~~20~25 元~~" and "~~1~2~~" are struck through.
	regexp.MustCompile(`(^|[^~\\])~~([^\s~](?:(?:[^~]|~[^~])*?(?:[^\s~]|~[^\s~]))?)~~($|[^~])`),
	// A single "~" between letters or digits is a range ("20~25"), not strikethrough.
	regexp.MustCompile(`(^|[^~\\\p{L}\p{N}])~(\S(?:[^~]*\S)?)~($|[^~\p{L}\p{N}])`),
	// An escaped marker ("*匹配 \* 号*") is text inside, never the closer.
	regexp.MustCompile(`(^|[^*\\])\*((?:\\.|[^\s*\\])(?:(?:\\.|[^*\\])*(?:\\.|[^\s*\\]))?)\*($|[^*])`),
	regexp.MustCompile(`(^|[^\p{L}\p{N}_\\])_((?:\\.|[^\s_\\])(?:(?:\\.|[^_\\])*(?:\\.|[^\s_\\]))?)_($|[^\p{L}\p{N}_])`),
}

// plainEmphasis drops the markers of re's matches in t; a "*" run that can't open
// or close there stays, as in the note: "file*.csv 和 data*.json" keeps both.
func plainEmphasis(re *regexp.Regexp, t string) string {
	// A code or link placeholder stands for text in backticks.
	near := func(r rune) rune {
		if r == '\uE000' || r == '\uE001' {
			return '`'
		}
		return r
	}
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringSubmatchIndex(t, -1) {
		o, c, n := m[3], m[5], m[4]-m[3]
		if t[o] == '*' {
			before, after := '\n', '\n'
			if o > 0 {
				before, _ = utf8.DecodeLastRuneInString(t[:o])
			}
			if c+n < len(t) {
				after, _ = utf8.DecodeRuneInString(t[c+n:])
			}
			first, _ := utf8.DecodeRuneInString(t[o+n:])
			end, _ := utf8.DecodeLastRuneInString(t[:c])
			open, _ := bui.StarFlanks(near(before), near(first))
			_, closes := bui.StarFlanks(near(end), near(after))
			if !open || !closes {
				continue
			}
		}
		b.WriteString(t[last:m[0]])
		b.WriteString(t[m[2]:m[3]])
		b.WriteString(t[m[4]:m[5]])
		b.WriteString(t[m[6]:m[7]])
		last = m[1]
	}
	b.WriteString(t[last:])
	return b.String()
}

// plainEscapeRE matches a backslash escape of ASCII punctuation ("\*" shows "*").
var plainEscapeRE = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")

// plainInline strips the Markdown markers that read as noise in a one-line label.
// refs are the reference labels defined around s (nil: none); a table row loses
// its edge bars.
func plainInline(s string, refs map[string]bool, table bool) string {
	s = strings.TrimSpace(s)
	// Each cell reads on its own, as in the note: "| */src | dist/* |" keeps both
	// stars. A cell's leading "-" or "1." is text, not a list marker.
	if table {
		if cells := bui.ParseDiffTableCells(s); cells != nil {
			for k, c := range cells {
				cells[k] = plainInline(bui.InlineStart(c), refs, false)
			}
			return strings.Join(cells, " | ")
		}
	}
	if strings.Contains(s, "#") {
		if h := plainBlockPrefixRE.FindString(s); strings.Contains(h, "#") {
			s = h + plainClosingHashRE.ReplaceAllString(s[len(h):], "")
		}
	}
	// Links show their text: "[文档](/guide)" reads 文档.
	t := bui.PlainLinks(refs, plainBlockPrefixRE.ReplaceAllString(s, ""))
	// Code spans stand in as placeholders while emphasis markers are stripped, so
	// `**/node_modules/**` keeps its stars and **run `x`** still loses its own.
	var codes []string
	var b strings.Builder
	last := 0
	for _, sp := range bui.CodeSpans(t) {
		b.WriteString(t[last:sp[0]])
		b.WriteString("\uE000" + strconv.Itoa(len(codes)) + "\uE001")
		codes = append(codes, strings.Trim(t[sp[0]:sp[1]], "`"))
		last = sp[1]
	}
	b.WriteString(t[last:])
	t = b.String()
	// A bare link keeps its "_" and "*": "https://example.com/_draft_/index" stays.
	if spans := bui.BareURLs(t); len(spans) > 0 {
		var u strings.Builder
		last := 0
		for _, sp := range spans {
			u.WriteString(t[last:sp[0]])
			u.WriteString("\uE000" + strconv.Itoa(len(codes)) + "\uE001")
			// A "<https://…>" link made text has its markers escaped already.
			codes = append(codes, plainURLUnescaper.Replace(t[sp[0]:sp[1]]))
			last = sp[1]
		}
		u.WriteString(t[last:])
		t = u.String()
	}
	// A formula ("\(a*b*c\)") shows its source, stars and all, like code.
	t = plainInlineMathRE.ReplaceAllStringFunc(t, func(m string) string {
		k := "\uE000" + strconv.Itoa(len(codes)) + "\uE001"
		codes = append(codes, strings.TrimSpace(m[2:len(m)-2]))
		return k
	})
	// Adjacent matches share the space between them, so repeat until settled.
	for prev := ""; prev != t; {
		prev = t
		for _, re := range plainEmphasisREs {
			t = plainEmphasis(re, t)
		}
	}
	// Inline HTML shows its text ("请按 <kbd>Ctrl</kbd>" reads 请按 Ctrl); it goes
	// before entities decode, so "&lt;b&gt;" stays as text.
	t = plainTagRE.ReplaceAllStringFunc(t, func(m string) string {
		// "安装完成<br>验证服务" keeps a break between its parts.
		if plainBreakRE.MatchString(m) {
			return " "
		}
		return ""
	})
	// Stray backticks go; an escaped one ("\`") is a literal backtick.
	t = strings.NewReplacer("\\`", "`", "`", "").Replace(t)
	// Escaped markers ("\**提示**") were never bold; they show without the backslash.
	// An escaped bar ("\| grep error") is text, so it waits out the trim below.
	t = plainEscapeRE.ReplaceAllStringFunc(t, func(m string) string {
		switch m {
		case `\|`:
			return ""
		case `\&`:
			return ""
		}
		return m[1:]
	})
	// Table bars are trimmed before entities and code return, so `| grep error` and
	// "&#124; grep error" keep their pipe.
	if table {
		t = strings.Trim(t, "| ")
	}
	t = strings.ReplaceAll(t, "", "|")
	// Entities show their character ("A &amp; B" reads A & B); "\&amp;" was text.
	// Only a ";"-ended one counts: "?lang=zh&currency=CNY" keeps its "&currency".
	t = plainEntityRE.ReplaceAllStringFunc(t, html.UnescapeString)
	t = strings.ReplaceAll(t, "", "&")
	// Last first: a link's text may hold an earlier placeholder ("<https://x>(`/api`)").
	for k := len(codes) - 1; k >= 0; k-- {
		code := codes[k]
		// In a table row "\|" is a bar even in code: `foo\|bar` reads foo|bar.
		if table {
			code = strings.ReplaceAll(code, `\|`, "|")
		}
		t = strings.Replace(t, "\uE000"+strconv.Itoa(k)+"\uE001", code, 1)
	}
	return strings.TrimSpace(t)
}

func collectTurnSources(turn []model.ChatMessage) []model.SourceNote {
	var out []model.SourceNote
	seen := make(map[string]bool)
	for _, m := range turn {
		for _, s := range m.Sources {
			key := s.Path + "|" + s.Title
			if !seen[key] {
				seen[key] = true
				out = append(out, s)
			}
		}
	}
	return out
}

type processLayout struct {
	expandedSteps          map[string]bool
	width, viewportTop     float32
	resizing, keepPosition bool
	measureLeft            int
	reflow, pending        bool
}

func (c *Controller) renderProcessCard(cUI *ui.Context, pal theme.Palette, turnKey string, outcome string, steps []model.ProcessStep, notes []string, streaming bool, partial string, partialThink string, expanded bool, chrome *streamChromeState, layout *processLayout) bool {
	localScroll := false

	processLive := streaming && strings.TrimSpace(partial) == ""
	activelyThinking := processLive && (strings.TrimSpace(partialThink) != "" ||
		(len(steps) > 0 && steps[len(steps)-1].Kind == model.ToolKindThink && steps[len(steps)-1].ID != "streaming" && !steps[len(steps)-1].Done))
	thinkSecs := updateThinkTiming(chrome, turnKey, cUI.Now(), activelyThinking)

	liveThinkPreview := partialThink
	if activelyThinking && strings.TrimSpace(liveThinkPreview) == "" && len(steps) > 0 {
		last := steps[len(steps)-1]
		if last.Kind == model.ToolKindThink && !last.Done {
			liveThinkPreview = last.Detail
		}
	}

	finishedCount := len(steps)
	if processLive {
		if activelyThinking {
			if len(steps) > 0 {
				last := steps[len(steps)-1]
				if !last.Done && (last.Kind == model.ToolKindThink || last.ID == "streaming") {
					finishedCount = len(steps) - 1
				}
			}
		} else if len(steps) > 0 {
			finishedCount = len(steps) - 1
		}
	}
	liveExpanded := processLive && expanded && finishedCount > 0

	card := ui.Column(cUI.Key("ai-process-card-" + turnKey)).FillWidth().Gap(theme.Space2).
		Transition(probeSafeTransition(bui.CascadeItemTransition(0, false)))
	bui.Probe(card, "ai-process-card")
	bui.RevealOnExpand(card, expanded)

	card.Children(func() {
		if processLive {
			if liveExpanded {
				if c.renderProcessTrailButton(cUI, pal, turnKey, finishedCount, true) {
					localScroll = true
				}
			} else if activelyThinking {
				if finishedCount > 0 {
					ui.Column(cUI.Key("ai-process-live-think-group-" + turnKey)).FillWidth().Gap(0).Children(func() {
						renderThinkingLive(cUI, pal, turnKey, liveThinkPreview, thinkSecs)
						trailRail := ui.Column(cUI.Key("ai-process-trail-rail-"+turnKey)).
							AlignSelf(ui.Stretch).MinWidth(0).
							Margin(0, 0, 0, theme.Space6).
							BorderWidth(0, 0, 0, 1.5).BorderColor(pal.Hairline).
							Padding(theme.Space2, 0, theme.Space2, theme.Space8)
						trailRail.Children(func() {
							if c.renderProcessTrailButton(cUI, pal, turnKey, finishedCount, false) {
								localScroll = true
							}
						})
					})
				} else {
					renderThinkingLive(cUI, pal, turnKey, liveThinkPreview, thinkSecs)
				}
			} else if c.renderProcessLive(cUI, pal, turnKey, steps, false) {
				localScroll = true
			}
		} else {
			headline, toolTags := formatProcessHeadline(steps, outcome, thinkSecs, !expanded)
			toggleBtn := ui.ButtonBase(cUI.Key("ai-process-toggle-" + turnKey)).
				AlignSelf(ui.Start).MaxWidthPercent(100).MinHeight(theme.HeightCompact).
				PaddingX(theme.Space6).Gap(theme.Space6).
				AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(headline)
			active := toggleBtn.Hovered() || toggleBtn.Pressed()
			bg := ui.Transparent
			if active {
				bg = pal.Hover
			}
			bui.AnimateSurfaceColors(toggleBtn, bg, ui.Transparent, true)
			if !expanded && len(toolTags) > 0 {
				chips := make([]string, 0, len(toolTags))
				for _, tg := range toolTags {
					lbl := tg.Title
					if lbl == "" {
						lbl = tg.Detail
					}
					if lbl != "" {
						chips = append(chips, lbl)
					}
				}
				if len(chips) > 0 {
					bui.RichTooltip(cUI, toggleBtn, bui.TooltipSpec{
						Placement: bui.TooltipAbove,
						Rows: []bui.TooltipRow{
							{Trigger: headline},
							{Chips: chips},
						},
					})
				}
			}
			bui.Probe(toggleBtn, "ai-process-toggle")
			toggleBtn.Children(func() {
				leadGlyph := icons.ToolThinkDot
				leadCol := pal.TextSecondary
				if outcome == "failed" {
					leadGlyph = icons.Close
					leadCol = pal.Danger
				} else if active {
					leadCol = pal.Text
				}
				icons.DrawStroke(cUI, leadGlyph, theme.IconInline, leadCol)

				textCol := pal.TextSecondary
				if active {
					textCol = pal.Text
				}
				bui.LiveFadeText(cUI.Key("ai-process-headline-"+turnKey), headline).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(textCol).
					Shrink(1).MinWidth(0)

				chev := icons.ChevronRight
				if expanded {
					chev = icons.ChevronDown
				}
				chevCol := pal.Placeholder
				if active {
					chevCol = pal.TextSecondary
				}
				icons.DrawStroke(cUI, chev, theme.IconMicro, chevCol)
			})
			if toggleBtn.Clicked() {
				c.mu.Lock()
				next := !c.expandedProcess[turnKey]
				c.expandedProcess[turnKey] = next
				if next {
					c.scrollToBottom = false
					c.scrollToBottomForce = false
				}
				c.mu.Unlock()
				if next {
					localScroll = true
				}
			}
		}

		showStepsRail := (!processLive && expanded) || liveExpanded
		if showStepsRail {
			stepsWrap := ui.Column(cUI.Key("ai-process-steps-"+turnKey)).
				AlignSelf(ui.Stretch).MinWidth(0).
				Margin(0, 0, 0, theme.Space12).
				BorderWidth(0, 0, 0, 1.5).BorderColor(pal.Hairline).
				Padding(theme.Space4, 0, theme.Space4, theme.Space8).
				Gap(theme.Space4)
			bui.Probe(stepsWrap, "ai-process-steps")
			stepsWrap.Children(func() {
				listLen := len(steps)
				if processLive {
					listLen = finishedCount
				}
				lastToolStepIdx := -1
				hasIncompleteTool := false
				for i := 0; i < listLen; i++ {
					if steps[i].Kind == model.ToolKindThink {
						continue
					}
					lastToolStepIdx = i
					if !steps[i].Done {
						hasIncompleteTool = true
					}
				}
				// Stable keys keep the groups in place as new steps arrive.
				const groupSize = 12 // fits the open-detail bitset in processGroupMeasure
				virtual := listLen > 2*groupSize
				toolIdx := 0
				for start := 0; start < listLen; start += groupSize {
					end := min(start+groupSize, listLen)
					group := ui.Column(cUI.Key("step-group-" + strconv.Itoa(start))).
						FillWidth().Gap(theme.Space4).Shrink(0)
					offscreen := virtual && !group.InViewMargin(processRowOverscan, 0) && !group.FocusWithin()
					if virtual {
						// The first frame has no previous visibility information.
						if (start == 0 || end == listLen) && group.LayoutBounds().H == 0 {
							offscreen = false
						}
						if h, count := layout.spacer(group, turnKey, steps[start:end], start, offscreen); h > 0 {
							group.Height(h)
							toolIdx += count
							continue
						}
					}
					group.Children(func() {
						// As earlier paragraphs rewrap, keep the same point in
						// the group at the top of the viewport in this layout pass.
						if virtual && layout.keepPosition && (layout.resizing || layout.reflow) {
							r := group.LayoutBounds()
							if offset := layout.viewportTop - r.Y; r.H > 0 && offset >= 0 && offset < r.H+theme.Space4 {
								ui.Box(cUI.Key("resize-anchor")).Absolute().Top(offset).Size(0, 0).
									ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
							}
						}
						for i := start; i < end; i++ {
							st := steps[i]
							if st.Kind == model.ToolKindThink {
								renderProcessThinkBlock(cUI, pal, group, turnKey, i, st)
								continue
							}
							// Only wrapping content needs measuring. Do not reparse
							// every closed command in a mixed group on release.
							if offscreen && !layout.detailOpen(turnKey, i, st) {
								ui.Box(cUI).Height(theme.HeightCompact)
								toolIdx++
								continue
							}
							inferredFail := outcome == "failed" && !hasIncompleteTool && i == lastToolStepIdx
							if c.renderProcessToolRow(cUI, pal, turnKey, outcome, inferredFail, i, toolIdx, st, virtual, layout.expandedSteps) {
								localScroll = true
							}
							toolIdx++
						}
					})
				}

				if liveExpanded {
					if activelyThinking {
						renderThinkingLiveInner(cUI, pal, turnKey, liveThinkPreview, thinkSecs, true)
					} else if len(steps) > 0 {
						liveIdx := len(steps) - 1
						renderProcessLiveRow(cUI, pal, turnKey, liveIdx, steps[liveIdx], true)
					}
				}

				if len(notes) > 0 {
					renderProcessNotesRow(cUI, pal, turnKey, notes)
				}
			})
		}
	})
	return localScroll
}

type thinkFullExpandKey int

func thinkParagraphs(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	var paras []string
	for _, ln := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(ln); trimmed != "" {
			paras = append(paras, trimmed)
		}
	}
	return paras
}

func processStepTitle(st model.ProcessStep) string {
	if st.Kind == model.ToolKindThink {
		if st.Title != "" && isGenericThinkTitle(st.Title) {
			return theme.Tr("思考过程", "Thinking")
		}
		return st.Title
	}
	name := st.ToolName
	if name == "" {
		// Older MCP steps have no ToolName.
		switch st.Title {
		case "查找 MCP 工具", "Find MCP tools":
			name = "searchMCPTools"
		case "调用 MCP 工具", "Run MCP tool":
			name = "callMCPTool"
		default:
			return st.Title
		}
	}
	zh, en := processToolTitles(name)
	if st.Title == zh || st.Title == en {
		return theme.Tr(zh, en)
	}
	return st.Title
}

func isGenericThinkTitle(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "", "思考过程", "思考", "正在思考", "正在思考…", "thinking", "thinking...", "thinking…", "thought", "reasoning":
		return true
	}
	return false
}

func truncateThinkPreview(paras []string, maxLines, maxRunes int) string {
	n := min(len(paras), maxLines)
	joined := strings.Join(paras[:n], "\n")
	if utf8.RuneCountInString(joined) > maxRunes {
		var b strings.Builder
		count := 0
		for _, r := range joined {
			if count >= maxRunes {
				break
			}
			b.WriteRune(r)
			count++
		}
		return strings.TrimRight(b.String(), " \t\n") + "…"
	}
	if len(paras) > maxLines {
		return joined + "…"
	}
	return joined
}

func renderProcessThinkBlock(cUI *ui.Context, pal theme.Palette, group ui.Element, turnKey string, idx int, st model.ProcessStep) {
	paras := thinkParagraphs(st.Detail)
	title := strings.TrimSpace(processStepTitle(st))
	showTitle := title != "" && (!isGenericThinkTitle(title) || len(paras) == 0)
	if !showTitle && len(paras) == 0 {
		return
	}

	thinkBox := ui.Column(cUI.Key(fmt.Sprintf("ai-process-think-%s-%d", turnKey, idx))).
		FillWidth().Padding(theme.Space2, theme.Space6).Gap(theme.Space4)
	// The group stays mounted even when its offscreen rows are skipped.
	fullPtr := ui.Local(group, thinkFullExpandKey(idx), func() bool { return false })

	thinkBox.Children(func() {
		if showTitle {
			ui.Text(cUI.Key("think-title"), title).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).FillWidth()
		}
		if len(paras) > 0 {
			fullText := strings.Join(paras, "\n")
			collapsible := len(paras) > 4 || utf8.RuneCountInString(fullText) > 220
			displayText := fullText
			if collapsible && !*fullPtr {
				displayText = truncateThinkPreview(paras, 3, 180)
			}
			ui.Text(cUI.Key("think-body"), displayText).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				TextColor(pal.TextSecondary.Alpha(0.84)).FillWidth()

			if collapsible {
				moreLabel := theme.Tr("展开完整思考", "Show full thinking")
				if *fullPtr {
					moreLabel = theme.Tr("收起", "Collapse")
				}
				moreBtn := ui.ButtonBase(cUI.Key(fmt.Sprintf("ai-process-think-more-%s-%d", turnKey, idx))).
					AlignSelf(ui.Start).MinHeight(theme.HeightMicro).
					Padding(0, theme.Space4, 0, 0).AlignItems(ui.Center).
					Radius(theme.RadiusXS).Cursor(ui.CursorPointer).Label(moreLabel)
				moreCol := pal.Placeholder
				if moreBtn.Hovered() || moreBtn.Pressed() {
					moreCol = pal.Text
				}
				moreBtn.Children(func() {
					ui.Text(cUI, moreLabel).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(moreCol).SingleLine().Shrink(0)
				})
				if moreBtn.Clicked() {
					*fullPtr = !*fullPtr
				}
			}
		}
	})
}

// Keep only the latest parsed detail with its row, including when a tool
// updates in place. The streaming preview is already plain text.
func processRowDetail(row ui.Element, step model.ProcessStep) string {
	raw := strings.TrimSpace(step.Detail)
	if step.ID == "streaming" || raw == "" {
		return raw
	}
	type detailCache struct{ raw, plain string }
	cache := ui.Local(row, "process-detail", func() detailCache { return detailCache{} })
	if cache.raw != raw {
		cache.raw, cache.plain = raw, plainInline(raw, nil, false)
		if cache.plain == "" {
			cache.plain = raw
		}
	}
	return cache.plain
}

const processRowOverscan = 6 * (theme.HeightCompact + theme.Space4)

func processStepKey(turnKey string, idx int, st model.ProcessStep) string {
	if st.ID != "" {
		return turnKey + "#id:" + st.ID
	}
	return fmt.Sprintf("%s#%d", turnKey, idx)
}

func (layout processLayout) detailOpen(turnKey string, idx int, st model.ProcessStep) bool {
	return len(layout.expandedSteps) > 0 && layout.expandedSteps[processStepKey(turnKey, idx, st)]
}

type processGroupKey struct{}

type processGroupMeasure struct {
	width float32
	rows  []model.ProcessStep
	open  uint16 // one bit per row in the group
}

// Closed tools never wrap. For variable-height groups keep the measured
// height during a drag, then rewrap only changed groups a few at a time.
// A visible group always lays out at the current width.
func (layout *processLayout) spacer(group ui.Element, turnKey string, rows []model.ProcessStep, start int, offscreen bool) (float32, int) {
	prev := ui.Local(group, processGroupKey{}, func() processGroupMeasure { return processGroupMeasure{} })
	tools := 0
	var open uint16
	for i := range rows {
		if rows[i].Kind == model.ToolKindThink {
			continue
		}
		tools++
		if layout.detailOpen(turnKey, start+i, rows[i]) {
			open |= 1 << i
		}
	}
	if tools == len(rows) && open == 0 {
		prev.rows = nil
		if offscreen {
			return float32(tools)*(theme.HeightCompact+theme.Space4) - theme.Space4, tools
		}
		return 0, 0
	}

	same := slices.Equal(prev.rows, rows)
	if h := group.LayoutBounds().H; offscreen && h > 0 && same && prev.open == open {
		if layout.resizing || prev.width == layout.width {
			return h, tools
		}
		if layout.measureLeft == 0 {
			layout.pending = true
			return h, tools
		}
		layout.measureLeft--
		layout.reflow = true
	}
	prev.width, prev.open = layout.width, open
	if !same {
		prev.rows = append(prev.rows[:0], rows...)
	}
	return 0, 0
}

func (c *Controller) renderProcessToolRow(cUI *ui.Context, pal theme.Palette, turnKey string, outcome string, inferredFail bool, stepIdx int, curToolIdx int, st model.ProcessStep, virtual bool, expandedStepSnap map[string]bool) bool {
	localScroll := false
	stepKey := processStepKey(turnKey, stepIdx, st)
	detailOpen := expandedStepSnap[stepKey]

	stepFailed := (outcome == "failed" && !st.Done) || inferredFail
	stepStopped := outcome == "stopped" && !st.Done

	title := processStepTitle(st)
	chipID := fmt.Sprintf("ai-process-tool-chip-%d", curToolIdx)
	row := ui.ButtonBase(cUI.Key(chipID + "-" + turnKey)).
		FillWidth().MinHeight(theme.HeightCompact).PaddingX(theme.Space6).Gap(theme.Space8).
		AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(title)
	// Scrolling a group into view must not replay the entry animation.
	if !virtual {
		row.Transition(probeSafeTransition(bui.CascadeItemTransition(stepIdx, false)))
	}
	hovered := row.Hovered()
	pressed := row.Pressed()
	active := hovered || pressed || detailOpen
	bg := ui.Transparent
	if pressed {
		bg = pal.Selected
	} else if hovered || detailOpen {
		bg = pal.Hover
	}
	bui.AnimateSurfaceColors(row, bg, ui.Transparent, true)
	bui.Probe(row, chipID)

	// The single-line button keeps its height, identity and accessibility
	// label. Preload a few rows beyond the viewport; MyGo invalidates on entry.
	clicked := row.Clicked()
	if !active && !clicked && row.Bounds().H > 0 && !row.InViewMargin(processRowOverscan, 0) {
		return false
	}

	row.Children(func() {
		iconCol := pal.TextSecondary
		if stepFailed {
			iconCol = pal.Danger
		} else if active {
			iconCol = pal.Text
		}
		if st.ID == "streaming" && !st.Done {
			bui.ThinkOrbitLoader(cUI, theme.IconInline, iconCol)
		} else {
			icons.DrawStroke(cUI, processStepIcon(st), theme.IconInline, iconCol)
		}

		detail := processRowDetail(row, st)

		titleCol := pal.Text
		if stepFailed {
			titleCol = pal.Danger
		}
		if live := st.ID == "streaming" && !st.Done; live && detail != "" {
			bui.LiveFadeText(cUI.Key("step-detail"), detail).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				TextColor(pal.Text).Grow(1).MinWidth(0)
		} else {
			stepTitle := bui.LiveFadeText(cUI.Key("step-title"), title).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightControl).TextColor(titleCol).Shrink(0)
			if detail == "" {
				stepTitle.Grow(1).Shrink(1).MinWidth(0)
			} else {
				bui.LiveFadeText(cUI.Key("step-detail"), detail).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
					TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
			}
		}

		chev := icons.ChevronRight
		if detailOpen {
			chev = icons.ChevronDown
		}
		chevCol := pal.Placeholder
		if active {
			chevCol = pal.TextSecondary
		}
		icons.DrawStroke(cUI.Key("step-chev"), chev, theme.IconMicro, chevCol)
	})
	if clicked {
		c.mu.Lock()
		next := !c.expandedStepDetails[stepKey]
		if next {
			c.expandedStepDetails[stepKey] = true
			c.scrollToBottom = false
			c.scrollToBottomForce = false
		} else {
			delete(c.expandedStepDetails, stepKey)
		}
		c.mu.Unlock()
		if next {
			localScroll = true
		}
	}

	type stepDetailRevealKey struct{}
	type stepDetailRevealState struct {
		initialized bool
		open        bool
	}
	detRev := ui.Local(row, stepDetailRevealKey{}, func() stepDetailRevealState {
		return stepDetailRevealState{}
	})
	justOpenedDetail := false
	if !detRev.initialized {
		detRev.initialized = true
		detRev.open = detailOpen
	} else if detailOpen != detRev.open {
		detRev.open = detailOpen
		justOpenedDetail = detailOpen
	}

	if detailOpen {
		detID := fmt.Sprintf("ai-process-tool-detail-%d", curToolIdx)
		detBG := pal.Hover
		if stepFailed {
			detBG = pal.Danger.Alpha(0.10)
		}
		detBox := ui.Column(cUI.Key(detID+"-"+turnKey)).
			AlignSelf(ui.Stretch).MinWidth(0).
			Margin(0, 0, 0, theme.Space24+theme.Space4).
			Background(detBG).Radius(theme.RadiusSM).
			Padding(theme.Space8, theme.Space10).Gap(theme.Space6)
		bui.Probe(detBox, detID)
		if justOpenedDetail {
			localScroll = true
			detBox.ScrollIntoView(ui.ScrollIntoViewOptions{
				Block:     ui.ScrollNearest,
				Animation: bui.JumpScrollAnimation(true),
			})
		}
		detBox.Children(func() {
			rawDetail := strings.TrimSpace(st.Detail)
			if rawDetail != "" {
				ui.Text(cUI, rawDetail).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary).FillWidth()
			}

			statusBase := theme.Tr("执行中…", "Running…")
			statusTextCol := pal.TextSecondary
			if stepFailed {
				statusBase = theme.Tr("执行未完成", "Did not finish")
				statusTextCol = pal.Danger
			} else if stepStopped {
				statusBase = theme.Tr("已停止", "Stopped")
			} else if st.Done {
				statusBase = theme.Tr("已完成", "Completed")
			}
			statusTool, statusTail := strings.TrimSpace(st.ToolName), ""
			if statusTool == "" && rawDetail == "" {
				statusTail = strings.TrimSpace(title)
			}

			ui.Row(cUI.Key("step-detail-status")).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Start).Children(func() {
				ui.Box(cUI).Size(theme.IconMicro, theme.LineSmall).Center().Shrink(0).Children(func() {
					switch {
					case stepFailed:
						icons.DrawStroke(cUI, icons.Close, theme.IconMicro, pal.Danger)
					case stepStopped:
						icons.DrawStroke(cUI, icons.Close, theme.IconMicro, pal.TextSecondary)
					case st.Done:
						icons.DrawStroke(cUI, icons.Check, theme.IconMicro, pal.Success)
					default:
						bui.ThinkOrbitLoader(cUI, theme.IconMicro, pal.TextSecondary)
					}
				})
				status := ui.Text(cUI, statusBase).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(statusTextCol)
				switch {
				case statusTool != "":
					status.Shrink(0)
					ui.Row(cUI).Grow(1).MinWidth(0).Children(func() {
						bui.SemanticTag(cUI, bui.TagOptions{Label: statusTool, Mono: true, Truncate: true})
					})
				case statusTail != "":
					status.Shrink(0)
					ui.Text(cUI, statusTail).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
				default:
					status.Grow(1).MinWidth(0)
				}
			})
		})
	}
	return localScroll
}

func renderProcessNotesRow(cUI *ui.Context, pal theme.Palette, turnKey string, notes []string) {
	ui.Row(cUI.Key("ai-process-notes-"+turnKey)).FillWidth().MinWidth(0).
		Padding(theme.Space2, theme.Space6, 0, theme.Space6).
		AlignItems(ui.Center).Gap(theme.Space6).Wrap().Children(func() {
		ui.Text(cUI, theme.Tr("引用", "Refs")).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(pal.Placeholder).SingleLine().Shrink(0)
		for i, n := range notes {
			if i >= 6 {
				break
			}
			ui.Row(cUI.Key("ai-process-note-"+turnKey+"-"+n)).
				MaxWidthPercent(100).MinWidth(0).
				Background(pal.Hover).Radius(theme.RadiusSM).
				Padding(theme.Space2, theme.Space6).Gap(theme.Space4).
				AlignItems(ui.Center).
				Transition(probeSafeTransition(bui.LiveTrailItemTransition())).
				Children(func() {
					icons.DrawStroke(cUI, icons.Note, theme.IconMicro, pal.TextSecondary)
					ui.Text(cUI, n+".md").
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).
						Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
				})
		}
	})
}

func renderProcessLiveRow(cUI *ui.Context, pal theme.Palette, turnKey string, liveIdx int, live model.ProcessStep, inRail bool) {
	liveID := live.ID
	if liveID == "" {
		liveID = fmt.Sprintf("#%d", liveIdx)
	}
	slot := ui.Box(cUI.Key("ai-process-live-" + turnKey)).FillWidth().Height(theme.HeightCompact).ClipY()
	bui.Probe(slot, "ai-process-live")
	slot.Children(func() {
		// 按步骤身份换 key：新步骤进来时旧行上滑淡出、新行自下滑入；同一步内容增长不重播动画。
		row := ui.Row(cUI.Key(fmt.Sprintf("ai-process-live-row-%s-%d-%s", turnKey, liveIdx, liveID))).
			FillWidth().Height(theme.HeightCompact).Gap(theme.Space8).AlignItems(ui.Center).
			Transition(probeSafeTransition(bui.LiveStepSwapTransition()))
		if inRail {
			row.PaddingX(theme.Space6)
		} else {
			row.PaddingX(0)
		}
		row.Children(func() {
			if live.ID == "streaming" || live.Kind == model.ToolKindThink {
				bui.ThinkOrbitLoader(cUI, theme.IconInline, pal.TextSecondary)
			} else {
				icons.DrawStroke(cUI, processStepIcon(live), theme.IconInline, pal.TextSecondary)
			}
			bui.ShimmerText(cUI, processStepTitle(live), theme.FontBody, theme.WeightControl, pal.TextSecondary, pal.Text).
				Shrink(1).MinWidth(0).Clip()
			detail := processRowDetail(row, live)
			if detail != "" {
				bui.LiveFadeText(cUI, detail).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
					TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
			}
		})
	})
}

func (c *Controller) renderProcessTrailButton(cUI *ui.Context, pal theme.Palette, turnKey string, finishedCount int, expanded bool) bool {
	var trailLabel string
	chev := icons.ChevronRight
	if expanded {
		trailLabel = theme.Tr("收起过程", "Hide steps")
		chev = icons.ChevronDown
	} else if !theme.IsEn() {
		trailLabel = fmt.Sprintf("已完成 %d 步", finishedCount)
	} else if finishedCount == 1 {
		trailLabel = "1 finished step"
	} else {
		trailLabel = fmt.Sprintf("%d finished steps", finishedCount)
	}

	trail := ui.ButtonBase(cUI.Key("ai-process-trail-" + turnKey)).
		AlignSelf(ui.Start).MinHeight(theme.HeightMicro).
		AlignItems(ui.Center).Gap(theme.Space4).PaddingX(theme.Space6).
		Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(trailLabel)
	hovered := trail.Hovered()
	pressed := trail.Pressed()
	bg := ui.Transparent
	if pressed {
		bg = pal.Selected
	} else if hovered {
		bg = pal.Hover
	}
	bui.AnimateSurfaceColors(trail, bg, ui.Transparent, true)
	bui.Probe(trail, "ai-process-trail")
	trail.Children(func() {
		txtCol := pal.TextSecondary
		chevCol := pal.Placeholder
		if hovered || pressed {
			txtCol = pal.Text
			chevCol = pal.TextSecondary
		}
		ui.Text(cUI, trailLabel).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(txtCol).SingleLine().Shrink(0)
		icons.DrawStroke(cUI, chev, theme.IconMicro, chevCol)
	})
	if trail.Clicked() {
		c.mu.Lock()
		next := !c.expandedProcess[turnKey]
		c.expandedProcess[turnKey] = next
		if next {
			c.scrollToBottom = false
			c.scrollToBottomForce = false
		}
		c.mu.Unlock()
		return next
	}
	return false
}

// renderProcessLive draws a running turn with the active step on a single top line
// and a lightweight trail toggle on the shared rail for finished steps.
func (c *Controller) renderProcessLive(cUI *ui.Context, pal theme.Palette, turnKey string, steps []model.ProcessStep, expanded bool) bool {
	if len(steps) == 0 {
		return false
	}
	liveIdx := len(steps) - 1
	renderProcessLiveRow(cUI, pal, turnKey, liveIdx, steps[liveIdx], false)
	if liveIdx == 0 {
		return false
	}
	var toggled bool
	trailRail := ui.Column(cUI.Key("ai-process-trail-rail-"+turnKey)).
		AlignSelf(ui.Stretch).MinWidth(0).
		Margin(0, 0, 0, theme.Space6).
		BorderWidth(0, 0, 0, 1.5).BorderColor(pal.Hairline).
		Padding(theme.Space2, 0, theme.Space2, theme.Space8)
	trailRail.Children(func() {
		toggled = c.renderProcessTrailButton(cUI, pal, turnKey, liveIdx, expanded)
	})
	return toggled
}

func processStepIcon(st model.ProcessStep) icons.Icon {
	name := strings.ToLower(strings.TrimSpace(st.ToolName))
	for _, prefix := range []string{"mcp__block__", "mcp_block_", "block/", "block:", "block-", "block_"} {
		if strings.HasPrefix(name, prefix) {
			name = strings.TrimSpace(strings.TrimPrefix(name, prefix))
			break
		}
	}
	if name != "" {
		switch name {
		case "websearch", "web_search", "search_web", "internet_search":
			return icons.ToolWeb
		case "webfetch", "web_fetch", "fetch_url", "fetch":
			return icons.LinkOpen
		case "searchnotes", "search_notes", "grep", "glob", "find", "search":
			return icons.FindSearch
		case "listpages", "listnotebookfiles", "listnotebooks", "ls", "list_dir":
			return icons.Folder
		case "readpage", "readnote", "read", "read_file", "view_file":
			return icons.Note
		case "executebatchplan", "filechange", "write", "edit", "write_file", "edit_file", "multiedit", "notebookedit":
			return icons.ToolWrite
		case "loadskill", "load_skill", "skill", "agent", "task":
			return icons.ToolSkill
		case "askuserquestion", "askquestion":
			return icons.MessageSquare
		case "bash", "commandexecution", "shell", "run_command", "runcheck", "terminal":
			return icons.ToolTerminal
		default:
			return icons.Plug
		}
	}
	switch st.Kind {
	case model.ToolKindThink:
		return icons.ToolThinkDot
	case model.ToolKindWrite:
		return icons.ToolWrite
	case model.ToolKindRun:
		return icons.ToolTerminal
	default:
		return icons.Note
	}
}
