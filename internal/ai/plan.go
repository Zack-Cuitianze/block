package ai

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"block/internal/codepreview"
	"block/internal/markdown"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
)

var mapMetadata = regexp.MustCompile(`<!-- @(sheet|map|pos)\b[^\r\n]*?-->`)

var htmlTableTagRE = regexp.MustCompile(`(?i)<(/?)(table|thead|tbody|tfoot|tr|td|th)(?:\s[^>]*|/)?>`)

func stripInlineCodeSpans(line string) string {
	spans := bui.CodeSpans(line)
	if len(spans) == 0 {
		return line
	}
	buf := []byte(line)
	for _, sp := range spans {
		for k := sp[0]; k < sp[1] && k < len(buf); k++ {
			buf[k] = ' '
		}
	}
	return string(buf)
}

func unclosedConstructs(src string) []string {
	var issues []string
	var fenceChar byte
	var fenceWidth int
	inFence := false
	tableDepth := 0
	innerDepth := map[string]int{}

	hasOpenInner := func() bool {
		for _, n := range innerDepth {
			if n > 0 {
				return true
			}
		}
		return false
	}
	resetInner := func() {
		for k := range innerDepth {
			innerDepth[k] = 0
		}
	}

	for _, raw := range strings.Split(src, "\n") {
		trimmed := strings.TrimLeft(raw, " \t")
		if inFence {
			w := 0
			for w < len(trimmed) && trimmed[w] == fenceChar {
				w++
			}
			if w >= fenceWidth && strings.TrimSpace(trimmed[w:]) == "" {
				inFence = false
			}
			continue
		}
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			w := 0
			for w < len(trimmed) && trimmed[w] == ch {
				w++
			}
			if w >= 3 && !(ch == '`' && strings.ContainsRune(trimmed[w:], '`')) {
				inFence = true
				fenceChar = ch
				fenceWidth = w
				continue
			}
		}
		clean := stripInlineCodeSpans(raw)
		for _, m := range htmlTableTagRE.FindAllStringSubmatch(clean, -1) {
			full := m[0]
			closing := m[1] == "/"
			tag := strings.ToLower(m[2])
			if !closing && strings.HasSuffix(full, "/>") {
				continue
			}
			if tag == "table" {
				if closing {
					if tableDepth == 0 {
						issues = append(issues, "orphan_html_table_tag")
					} else {
						tableDepth--
						if tableDepth == 0 && hasOpenInner() {
							issues = append(issues, "unclosed_html_table_tag")
							resetInner()
						}
					}
				} else {
					tableDepth++
				}
				continue
			}
			if closing {
				if tableDepth == 0 || innerDepth[tag] == 0 {
					issues = append(issues, "orphan_html_table_tag")
				} else {
					innerDepth[tag]--
				}
			} else {
				if tableDepth == 0 {
					issues = append(issues, "orphan_html_table_tag")
				} else {
					innerDepth[tag]++
				}
			}
		}
	}
	if inFence {
		issues = append(issues, "unclosed_fence")
	}
	for range tableDepth {
		issues = append(issues, "unclosed_html_table")
	}
	if hasOpenInner() {
		issues = append(issues, "unclosed_html_table_tag")
	}
	return issues
}

func extractMindMapBlocks(src string) []string {
	var blocks []string
	var fenceChar byte
	var fenceWidth int
	inFence := false
	isMindMap := false
	var buf strings.Builder

	for _, raw := range strings.Split(src, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimLeft(line, " \t")
		if inFence {
			w := 0
			for w < len(trimmed) && trimmed[w] == fenceChar {
				w++
			}
			if w >= fenceWidth && strings.TrimSpace(trimmed[w:]) == "" {
				if isMindMap {
					blocks = append(blocks, buf.String())
					buf.Reset()
					isMindMap = false
				}
				inFence = false
				continue
			}
			if isMindMap {
				if buf.Len() > 0 {
					buf.WriteByte('\n')
				}
				buf.WriteString(line)
			}
			continue
		}
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			w := 0
			for w < len(trimmed) && trimmed[w] == ch {
				w++
			}
			if w >= 3 && !(ch == '`' && strings.ContainsRune(trimmed[w:], '`')) {
				inFence = true
				fenceChar = ch
				fenceWidth = w
				info := strings.TrimSpace(trimmed[w:])
				lang := info
				if sp := strings.IndexAny(info, " \t"); sp >= 0 {
					lang = info[:sp]
				}
				isMindMap = codepreview.CanonicalLanguage(lang) == "mindmap"
				buf.Reset()
			}
		}
	}
	return blocks
}

// ValidateMarkdownPreflight is shared by built-in AI and external note tools.
func ValidateMarkdownPreflight(before, after string) error {
	if strings.ContainsRune(after, 0) {
		return errors.New("Markdown contains a NUL byte")
	}
	prev := unclosedConstructs(before)
	for _, code := range unclosedConstructs(after) {
		found := false
		for i, p := range prev {
			if p == code {
				prev = append(prev[:i], prev[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return errors.New(theme.Tr("最终内容包含新增的未闭合代码围栏或破损 HTML 表格标签", "The result adds an unclosed code fence or malformed HTML table tags"))
		}
	}
	afterMaps := extractMindMapBlocks(after)
	if strings.Contains(before, "<!-- @") {
		// Count duplicates too: coordinates may be shared across sheets.
		preserved := make(map[string]int)
		for _, block := range afterMaps {
			for _, tag := range mapMetadata.FindAllString(block, -1) {
				preserved[tag]++
			}
		}
		for _, block := range extractMindMapBlocks(before) {
			for _, tag := range mapMetadata.FindAllString(block, -1) {
				preserved[tag]--
				if preserved[tag] < 0 {
					return errors.New("mindmap metadata lost or changed; preserve @sheet, @map and @pos")
				}
			}
		}
	}
	if len(afterMaps) > 0 {
		prevCounts := make(map[string]int)
		for _, blk := range extractMindMapBlocks(before) {
			prevCounts[blk]++
		}
		for _, blk := range afterMaps {
			if prevCounts[blk] > 0 {
				prevCounts[blk]--
				continue
			}
			if err := mindmap.ValidateSourceSyntax(blk); err != nil {
				return fmt.Errorf("%s: %w", theme.Tr("思维导图代码块语法有误", "Mind map block syntax error"), err)
			}
		}
	}
	doc := markdown.ParseMarkdown(after)
	if len(afterMaps) > 0 {
		// CleanRaw can round-trip verbatim even when a fence became plain text.
		renderable := make(map[string]int)
		for _, b := range doc.Blocks {
			if b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mindmap" {
				renderable[strings.TrimSpace(strings.ReplaceAll(b.Code, "\r\n", "\n"))]++
			}
		}
		for _, src := range afterMaps {
			key := strings.TrimSpace(src)
			renderable[key]--
			if renderable[key] < 0 {
				return errors.New(theme.Tr("导图未完整解析，请检查围栏与缩进", "Mind map did not parse completely; check fences and indentation"))
			}
		}
	}
	if markdown.SerializeMarkdown(doc) != after {
		return errors.New(theme.Tr("Block 解析后内容发生变化，已停止写入，请核对原文", "Markdown round trip changed content; original preserved"))
	}
	return nil
}

func validateRelativePagePath(page string) error {
	if strings.TrimSpace(page) == "" || !filepath.IsLocal(filepath.FromSlash(page)) || strings.ContainsAny(page, "\\:\x00") {
		return errors.New(theme.Tr("无效的笔记路径", "Invalid note path"))
	}
	for _, part := range strings.Split(page, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return errors.New(theme.Tr("无效的笔记路径", "Invalid note path"))
		}
	}
	return nil
}
func parseQuestionCard(reqID string, args map[string]any) *model.QuestionCard {
	rawList, _ := args["questions"].([]any)
	if len(rawList) == 0 && (args["q"] != nil || args["question"] != nil) {
		rawList = []any{args}
	}
	var items []model.QuestionItem
	for i, raw := range rawList {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		prompt, _ := m["q"].(string)
		if prompt == "" {
			prompt, _ = m["question"].(string)
		}
		prompt = strings.TrimSpace(prompt)
		if prompt == "" {
			continue
		}
		multi, _ := m["multiSelect"].(bool)
		if !multi {
			if t, _ := m["type"].(string); t == "check" || t == "checkbox" || t == "multi" {
				multi = true
			}
		}
		var opts []model.QuestionOption
		if rawOpts, ok := m["options"].([]any); ok {
			for _, o := range rawOpts {
				switch v := o.(type) {
				case string:
					if s := strings.TrimSpace(v); s != "" {
						opts = append(opts, model.QuestionOption{Label: s})
					}
				case map[string]any:
					lbl, _ := v["label"].(string)
					desc, _ := v["description"].(string)
					if s := strings.TrimSpace(lbl); s != "" {
						opts = append(opts, model.QuestionOption{Label: s, Description: desc})
					}
				}
			}
		}
		items = append(items, model.QuestionItem{
			ID:          fmt.Sprintf("q-%d", i),
			Prompt:      prompt,
			Options:     opts,
			MultiSelect: multi,
		})
	}
	return &model.QuestionCard{
		RequestID: reqID,
		Questions: items,
	}
}

// SubmitQuestion submits or skips an interactive question card and resumes builtin turns when applicable.
func (c *Controller) SubmitQuestion(convID uint64, msgIdx int, skipped bool) {
	c.mu.Lock()
	conv := c.findConvLocked(convID)
	if conv == nil || msgIdx < 0 || msgIdx >= len(conv.Messages) {
		c.mu.Unlock()
		return
	}
	qcard := conv.Messages[msgIdx].Question
	var turn *assistantTurn
	if st := c.runStateLocked(convID); st != nil {
		turn = st.turn
	}
	if qcard == nil || qcard.Submitted || c.currentID != convID ||
		(!c.mockResponder && (!c.turnActiveLocked(turn) || turn.questionIndex != msgIdx)) {
		c.mu.Unlock()
		return
	}
	qKey := fmt.Sprintf("q-%d-%d", convID, msgIdx)
	st := c.questionUI[qKey]
	answersMap := make(map[string]string)
	var items []map[string]any

	for qi := range qcard.Questions {
		q := &qcard.Questions[qi]
		var chosenLabels []string
		q.Chosen = nil
		if !skipped && st != nil {
			for idx, on := range st.answers[qi] {
				if on && idx >= 0 && idx < len(q.Options) {
					q.Chosen = append(q.Chosen, idx)
					chosenLabels = append(chosenLabels, q.Options[idx].Label)
				}
			}
			if custom := strings.TrimSpace(st.customText[qi]); custom != "" {
				q.CustomText = custom
				chosenLabels = append(chosenLabels, custom)
			}
		}
		joined := strings.Join(chosenLabels, ", ")
		if joined != "" {
			answersMap[q.Prompt] = joined
		}
		items = append(items, map[string]any{
			"question": q.Prompt,
			"selected": chosenLabels,
			"answer":   joined,
		})
	}
	qcard.Submitted = true
	if st != nil {
		st.submitted = true
	}

	status := "answered"
	if skipped && len(answersMap) == 0 {
		status = "skipped"
	}
	payload := marshalJSON(map[string]any{
		"status":  status,
		"answers": answersMap,
		"items":   items,
	})
	toolCallID := conv.Messages[msgIdx].ToolCallID
	isMock := c.mockResponder
	isBuiltin := conv.Backend == "" || conv.Backend == model.BackendBuiltin
	if toolCallID != "" {
		c.pushMessageToConvLocked(convID, model.ChatMessage{
			Role:       "tool",
			Content:    payload,
			ToolCallID: toolCallID,
		})
	} else {
		c.pushMessageToConvLocked(convID, model.ChatMessage{
			Role:    "assistant",
			Content: theme.Tr("已收到你的选择。", "Preferences recorded."),
		})
	}
	step := 0
	if !isMock && isBuiltin && toolCallID != "" {
		step = turn.nextStep
		turn.questionIndex = -1
		c.ensureRunStateLocked(convID).streaming = true
		c.scrollToBottom = true
		c.scrollToBottomForce = true
	}
	c.persistChatsLocked()
	c.mu.Unlock()
	c.requestRedraw()

	if step > 0 {
		c.startBuiltinTurn(turn, step)
	}
}

// RespondApproval records an approval card decision (Allow/Deny/Skip) with retry on failure.
func (c *Controller) RespondApproval(convID uint64, msgIdx int, decision model.ApprovalDecision) bool {
	c.mu.Lock()
	conv := c.findConvLocked(convID)
	if conv == nil || msgIdx < 0 || msgIdx >= len(conv.Messages) {
		c.mu.Unlock()
		return false
	}
	card := conv.Messages[msgIdx].Approval
	if card == nil || card.Decision != model.ApprovalPending || !c.mockResponder || c.currentID != convID ||
		(decision != model.ApprovalAllow && decision != model.ApprovalDeny && decision != model.ApprovalSkip) {
		c.mu.Unlock()
		return false
	}
	if c.mockApprovalFailOnce {
		c.mockApprovalFailOnce = false
		card.Failed = true
		card.ErrorText = theme.Tr("审批提交失败，请重试", "Approval submission failed, please retry")
		aKey := fmt.Sprintf("a-%d-%d", convID, msgIdx)
		if st := c.approvalUI[aKey]; st != nil {
			st.submitted = false
		}
		c.mu.Unlock()
		c.requestRedraw()
		return false
	}
	card.Decision = decision
	card.Failed = false
	card.ErrorText = ""
	aKey := fmt.Sprintf("a-%d-%d", convID, msgIdx)
	if st := c.approvalUI[aKey]; st != nil {
		st.submitted = true
	}
	c.persistChatsLocked()
	c.mu.Unlock()
	c.requestRedraw()
	return true
}
