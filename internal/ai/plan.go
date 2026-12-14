package ai

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"block/internal/codepreview"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/textmerge"
	"block/internal/theme"
	bui "block/internal/ui"
)

type planPageHost interface {
	PreviewBatchPlanPage(ctx context.Context, plan *model.BatchPlan, opIdx int) error
	ClearPlanPagePreview(planID, page, root string)
}

type planOpsResolverHost interface {
	ResolvePlanReviewOps(plan *model.BatchPlan)
}

type planSelKey struct {
	convID uint64
	msgIdx int
	page   string
}

type diffSelection struct {
	before   string
	after    string
	excluded map[int]bool
	raw      []rawDiffLine
	groups   []int
}

type rawDiffLine struct {
	change int
	text   string
}

// PlanDiffLine represents one line in a selective diff review.
type PlanDiffLine struct {
	Index          int
	SelectionIndex int
	Change         int // -1 delete, 0 equal, +1 insert
	Text           string
	Included       bool
}

// ActivePlanPreview describes the currently linked plan preview in the editor.
type ActivePlanPreview struct {
	ConvID     uint64
	MsgIndex   int
	Plan       *model.BatchPlan
	Page       string
	Path       string
	BeforeText string
	AfterText  string
	IsCreate   bool
}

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

func validateMarkdownPreflight(before, after string) error {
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
	return nil
}

func checkMarkdownPreflight(before, after string) bool {
	return validateMarkdownPreflight(before, after) == nil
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

func (c *Controller) buildMockPlan(args map[string]any, root string) (string, *model.BatchPlan, []model.SourceNote) {
	scope := captureNotebook(c.host)
	if scope.root == "" || root == "" {
		return marshalJSON(map[string]any{"error": "没有可用的授权笔记本"}), nil, nil
	}
	dir, err := openNotebook(scope.root)
	if err != nil {
		return marshalJSON(map[string]any{"error": theme.Tr("没有可用的授权笔记本", "No authorized notebook is available")}), nil, nil
	}
	defer dir.Close()
	return buildBatchPlan(context.Background(), scope, dir, args)
}

func buildBatchPlan(ctx context.Context, scope notebookScope, root *os.Root, args map[string]any) (string, *model.BatchPlan, []model.SourceNote) {
	fail := func(message string) (string, *model.BatchPlan, []model.SourceNote) {
		return marshalJSON(map[string]any{"error": message}), nil, nil
	}
	rawOps, _ := args["operations"].([]any)
	if len(rawOps) == 0 {
		return fail(theme.Tr("每份计划至少需要 1 个操作", "Each plan needs at least 1 operation"))
	}
	var ops []model.PlanOp
	byPage := make(map[string]int)
	expected := make(map[string]string)
	for _, raw := range rawOps {
		if ctx.Err() != nil {
			return fail(theme.Tr("本轮已结束", "This turn has ended"))
		}
		item, ok := raw.(map[string]any)
		if !ok {
			return fail(theme.Tr("无效的计划操作", "Invalid plan operation"))
		}
		kind, _ := item["type"].(string)
		page, _ := item["pageId"].(string)
		if kind == "create" {
			page, _ = item["title"].(string)
			if strings.TrimSpace(page) == "" {
				page = theme.Tr("未命名", "Untitled")
			}
		} else {
			page = strings.TrimSpace(page)
			if page == "" {
				if scope.pageSwitched || scope.page == "" {
					return fail(missingPageIDError(scope))
				}
				page = scope.page
			}
		}
		name, err := noteFilename(page)
		if err != nil {
			return fail(err.Error())
		}
		page = displayPageID(name)
		idx, found := byPage[name]
		if !found {
			before, exists, err := snapshotNotebookNote(ctx, root, name)
			if err != nil || exists == (kind == "create") {
				return fail(theme.Tr("笔记无法用于该操作，请核对原文及目标是否存在", "This note cannot be used. Check the original text and that the target exists."))
			}
			opKind := model.PlanOpReplace
			if !exists {
				opKind = model.PlanOpCreateNote
			}
			idx = len(ops)
			byPage[name] = idx
			expected[page] = before
			ops = append(ops, model.PlanOp{Kind: opKind, Page: page, Old: before, New: before})
		} else if kind == "create" {
			return fail(theme.Tr("同一笔记只能创建一次", "Each note can only be created once"))
		}
		op := &ops[idx]
		switch kind {
		case "create", "edit":
			md, ok := item["markdown"].(string)
			if !ok {
				return fail(theme.Tr("缺少 Markdown 内容", "Missing Markdown content"))
			}
			op.New = md
		case "search_replace":
			oldText, _ := item["oldString"].(string)
			newText, ok := item["newString"].(string)
			if !ok || oldText == "" {
				return fail(theme.Tr("操作无法按顺序应用，请核对原文", "Operations cannot be applied in order. Check the original text."))
			}
			matches := strings.Count(op.New, oldText)
			if matches == 0 {
				return fail(theme.Tr("操作无法按顺序应用，请核对原文", "Operations cannot be applied in order. Check the original text."))
			}
			all, _ := item["replaceAll"].(bool)
			if !all && matches > 1 {
				return fail(fmt.Sprintf(
					theme.Tr("oldString 在原文中匹配到 %d 处，无法唯一定位；请补充更多上下文，或明确设置 replaceAll: true", "oldString matched %d occurrences; provide more surrounding context or set replaceAll: true"),
					matches,
				))
			}
			count := matches
			if !all {
				count = 1
			}
			op.New = strings.Replace(op.New, oldText, newText, count)
		default:
			return fail(theme.Tr("暂不支持该计划操作", "This plan operation is not supported"))
		}
	}
	for _, op := range ops {
		if err := validateMarkdownPreflight(op.Old, op.New); err != nil {
			return fail(err.Error())
		}
	}
	summary, _ := args["summary"].(string)
	if summary == "" {
		summary, _ = args["title"].(string)
	}
	plan := &model.BatchPlan{
		ID: fmt.Sprintf("plan-%d", time.Now().UnixNano()), Summary: strings.TrimSpace(summary),
		Root: scope.root, Ops: ops, Expected: expected, Status: "pending",
	}
	return marshalJSON(map[string]any{
		"status":  "awaiting_approval",
		"message": theme.Tr("方案等待用户确认后写入，请勿重复提交。", "The plan waits for your confirmation before writing. Do not submit it again."),
	}), plan, nil
}

func (c *Controller) linkPlanLocked(convID uint64, msgIdx int) *model.BatchPlan {
	return c.linkPlanOpLocked(convID, msgIdx, -1)
}

func (c *Controller) linkPlanOpLocked(convID uint64, msgIdx int, opIdx int) *model.BatchPlan {
	conv := c.findConvLocked(convID)
	if conv == nil || msgIdx < 0 || msgIdx >= len(conv.Messages) {
		return nil
	}
	plan := conv.Messages[msgIdx].Plan
	if plan == nil || plan.Status != "pending" || len(plan.Ops) == 0 {
		return nil
	}
	ops, err := collapsePlanOps(plan)
	if err != nil || len(ops) == 0 {
		return nil
	}
	if len(ops) != len(plan.Ops) {
		plan.Ops = ops
	}
	if opIdx < 0 || opIdx >= len(plan.Ops) {
		opIdx = plan.NextPendingOpIndex(-1)
		if opIdx < 0 {
			opIdx = 0
		}
	}
	op := plan.Ops[opIdx]
	before, after := op.Old, op.New
	name, err := noteFilename(op.Page)
	if err != nil || plan.Root == "" {
		return nil
	}
	abs := filepath.Join(plan.Root, name)
	isCreate := op.Kind == model.PlanOpCreateNote

	c.activePlan = &ActivePlanPreview{
		ConvID:     convID,
		MsgIndex:   msgIdx,
		Plan:       plan,
		Page:       op.Page,
		Path:       abs,
		BeforeText: before,
		AfterText:  after,
		IsCreate:   isCreate,
	}
	// The editor builds its own block review. Defer line comparison until
	// a caller asks for individual rows.
	c.planSelectionLocked(convID, msgIdx, op.Page, before, after)
	preview := *plan
	preview.Ops = slices.Clone(plan.Ops)
	return &preview
}

func (c *Controller) findPlanLocked(planID string) (uint64, int, *model.BatchPlan) {
	if planID == "" {
		return 0, -1, nil
	}
	if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == planID {
		return c.activePlan.ConvID, c.activePlan.MsgIndex, c.activePlan.Plan
	}
	if conv := c.findConvLocked(c.currentID); conv != nil {
		for i := len(conv.Messages) - 1; i >= 0; i-- {
			if p := conv.Messages[i].Plan; p != nil && p.ID == planID {
				return conv.ID, i, p
			}
		}
	}
	for ci := range c.convs {
		conv := &c.convs[ci]
		for i := len(conv.Messages) - 1; i >= 0; i-- {
			if p := conv.Messages[i].Plan; p != nil && p.ID == planID {
				return conv.ID, i, p
			}
		}
	}
	return 0, -1, nil
}

func finalPlanStatus(plan *model.BatchPlan) string {
	if plan != nil {
		for i := range plan.Ops {
			if plan.Ops[i].Decision == model.PlanDecisionAccepted {
				return "applied"
			}
		}
	}
	return "rejected"
}

func (c *Controller) linkLatestPendingPlanLocked() *model.BatchPlan {
	conv := c.findConvLocked(c.currentID)
	if conv == nil {
		return nil
	}
	for i := len(conv.Messages) - 1; i >= 0; i-- {
		p := conv.Messages[i].Plan
		if p != nil && p.Status == "pending" && len(p.Ops) > 0 {
			return c.linkPlanLocked(conv.ID, i)
		}
	}
	return nil
}

func (c *Controller) previewTurnPlan(turn *assistantTurn, plan *model.BatchPlan) {
	if turn.ctx.Err() == nil {
		c.previewPlan(turn.ctx, plan)
	}
}

func (c *Controller) previewPlanInEditor(plan *model.BatchPlan) {
	c.previewPlan(context.Background(), plan)
}

func (c *Controller) previewPlan(ctx context.Context, plan *model.BatchPlan) {
	if plan == nil || ctx.Err() != nil {
		return
	}
	c.mu.RLock()
	host := c.host
	c.mu.RUnlock()
	if previewHost, ok := host.(interface {
		PreviewBatchPlanContext(context.Context, *model.BatchPlan) error
	}); ok {
		_ = previewHost.PreviewBatchPlanContext(ctx, plan)
	} else if host != nil {
		_ = host.PreviewPlanInEditor(plan)
	}
}

func (c *Controller) clearActivePlanLocked() {
	c.activePlan = nil
}

// ActivePlan returns the currently linked editor plan preview, if any.
func (c *Controller) ActivePlan() *ActivePlanPreview {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.activePlan == nil {
		return nil
	}
	cp := *c.activePlan
	return &cp
}

// ActivePlanSnapshot returns a thread-safe cloned snapshot of the active plan preview.
func (c *Controller) ActivePlanSnapshot() *ActivePlanPreview {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.activePlan == nil || c.activePlan.Plan == nil {
		return nil
	}
	cp := *c.activePlan
	planCopy := *c.activePlan.Plan
	planCopy.Ops = slices.Clone(c.activePlan.Plan.Ops)
	if c.activePlan.Plan.Expected != nil {
		planCopy.Expected = maps.Clone(c.activePlan.Plan.Expected)
	}
	cp.Plan = &planCopy
	return &cp
}

// PlanInFlight reports whether planID is currently executing a disk apply/undo.
func (c *Controller) PlanInFlight(planID string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.planInFlight != "" && (planID == "" || c.planInFlight == planID)
}

// OpenPlanPage switches the editor preview (or opens the note) to opIdx of planID.
func (c *Controller) OpenPlanPage(planID string, opIdx int) {
	c.mu.Lock()
	convID, msgIdx, plan := c.findPlanLocked(planID)
	if plan == nil || opIdx < 0 || opIdx >= len(plan.Ops) {
		c.mu.Unlock()
		return
	}
	op := plan.Ops[opIdx]
	status := plan.Status
	planRoot := plan.Root
	host := c.host
	var linkedPlan *model.BatchPlan
	if status == "pending" && op.Decision == model.PlanDecisionPending {
		linkedPlan = c.linkPlanOpLocked(convID, msgIdx, opIdx)
	}
	c.mu.Unlock()
	if host == nil {
		return
	}
	if linkedPlan != nil {
		if nav, ok := host.(planPageHost); ok {
			_ = nav.PreviewBatchPlanPage(context.Background(), linkedPlan, opIdx)
		} else {
			_ = host.PreviewPlanInEditor(linkedPlan)
		}
	} else if op.Decision == model.PlanDecisionAccepted || status == "applied" || status == "undo_conflict" || op.Kind == model.PlanOpReplace {
		if path, exists, err := LocatePlanNote(host, planRoot, op.Page); err == nil && exists {
			_ = host.OpenNote(path, 0)
		}
	}
	c.requestRedraw()
}

// UpdatePlanPageDraft persists the editor's locally-resolved page Markdown (e.g. after
// partial mindmap node accept/reject) onto the pending PlanOp so switching pages or
// closing tabs never loses local decisions.
func (c *Controller) UpdatePlanPageDraft(planID, page, resolvedNew string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	convID, msgIdx, plan := c.findPlanLocked(planID)
	if plan == nil || plan.Status != "pending" || c.planInFlight == plan.ID {
		return
	}
	opIdx := plan.OpIndexForPage(page)
	if opIdx < 0 || plan.Ops[opIdx].Decision != model.PlanDecisionPending {
		return
	}
	plan.Ops[opIdx].New = resolvedNew
	if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID && c.activePlan.Page == plan.Ops[opIdx].Page {
		c.activePlan.AfterText = resolvedNew
	}
	delete(c.planSelections, planSelKey{convID: convID, msgIdx: msgIdx, page: plan.Ops[opIdx].Page})
}

// AcceptPlanPage atomically applies a single page of a pending multi-page (or single-page)
// plan to disk, marks it accepted, and advances to the next pending page (or finalizes the plan).
func (c *Controller) AcceptPlanPage(planID, page, resolvedNew string, hasResolved bool) error {
	c.mu.Lock()
	convID, msgIdx, plan := c.findPlanLocked(planID)
	if plan == nil || plan.Status != "pending" || !c.providerCfg.Enabled {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划已失效", "The plan is no longer valid"))
	}
	if c.planInFlight != "" {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划无法在当前状态下执行", "The plan cannot run in its current state"))
	}
	if collapsed, err := collapsePlanOps(plan); err == nil && len(collapsed) != len(plan.Ops) {
		plan.Ops = collapsed
	}
	opIdx := plan.OpIndexForPage(page)
	if opIdx < 0 {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划中找不到对应页面", "The page was not found in this plan"))
	}
	if plan.Ops[opIdx].Decision != model.PlanDecisionPending {
		c.mu.Unlock()
		return nil
	}
	op := plan.Ops[opIdx]
	if hasResolved {
		op.New = resolvedNew
	} else {
		op.New = c.selectedPlanTextLocked(convID, msgIdx, op.Page, op.Old, op.New)
	}
	singlePlan := model.BatchPlan{
		ID:       plan.ID,
		Summary:  plan.Summary,
		Root:     plan.Root,
		Ops:      []model.PlanOp{op},
		Expected: map[string]string{op.Page: plan.Expected[op.Page]},
		Status:   "pending",
	}
	host := c.host
	c.planInFlight = plan.ID
	c.mu.Unlock()

	var err error
	if host == nil {
		err = errors.New(theme.Tr("没有可用的工作区", "No workspace is available"))
	} else {
		err = host.ApplyBatchPlan(&singlePlan)
	}

	var linkedNext *model.BatchPlan
	nextIdx := -1
	finished := false
	c.mu.Lock()
	c.planInFlight = ""
	if err != nil {
		plan.LastError = err.Error()
		plan.ConfirmForceUndo = false
		c.persistChatsLocked()
	} else {
		plan.LastError = ""
		plan.ConfirmForceUndo = false
		if len(singlePlan.Ops) > 0 {
			updated := singlePlan.Ops[0]
			updated.Decision = model.PlanDecisionAccepted
			plan.Ops[opIdx] = updated
		} else {
			plan.Ops[opIdx].Decision = model.PlanDecisionAccepted
		}
		if singlePlan.Expected != nil {
			if plan.Expected == nil {
				plan.Expected = make(map[string]string, len(plan.Ops))
			}
			if exp, ok := singlePlan.Expected[op.Page]; ok {
				plan.Expected[op.Page] = exp
			}
		}
		nextIdx = plan.NextPendingOpIndex(opIdx)
		if nextIdx >= 0 {
			linkedNext = c.linkPlanOpLocked(convID, msgIdx, nextIdx)
		} else {
			finished = true
			plan.Status = finalPlanStatus(plan)
			if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID {
				c.clearActivePlanLocked()
			}
		}
		c.persistChatsLocked()
	}
	c.mu.Unlock()

	if err == nil && host != nil {
		if nextIdx >= 0 && linkedNext != nil {
			if nav, ok := host.(planPageHost); ok {
				_ = nav.PreviewBatchPlanPage(context.Background(), linkedNext, nextIdx)
			}
		} else if finished {
			_ = host.RejectBatchPlan(planID)
		}
	}
	c.requestRedraw()
	return err
}

// RejectPlanPage rejects a single page of a pending plan without modifying disk,
// clears its review preview, and advances to the next pending page (or finalizes the plan).
func (c *Controller) RejectPlanPage(planID, page string) error {
	c.mu.Lock()
	convID, msgIdx, plan := c.findPlanLocked(planID)
	if plan == nil || plan.Status != "pending" {
		c.mu.Unlock()
		return nil
	}
	if c.planInFlight == plan.ID {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划无法在当前状态下执行", "The plan cannot run in its current state"))
	}
	opIdx := plan.OpIndexForPage(page)
	if opIdx < 0 {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划中找不到对应页面", "The page was not found in this plan"))
	}
	if plan.Ops[opIdx].Decision != model.PlanDecisionPending {
		c.mu.Unlock()
		return nil
	}
	opPage := plan.Ops[opIdx].Page
	planRoot := plan.Root
	plan.Ops[opIdx].Decision = model.PlanDecisionRejected
	plan.LastError = ""
	plan.ConfirmForceUndo = false
	host := c.host

	var linkedNext *model.BatchPlan
	nextIdx := plan.NextPendingOpIndex(opIdx)
	finished := false
	if nextIdx >= 0 {
		linkedNext = c.linkPlanOpLocked(convID, msgIdx, nextIdx)
	} else {
		finished = true
		plan.Status = finalPlanStatus(plan)
		if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID {
			c.clearActivePlanLocked()
		}
	}
	c.persistChatsLocked()
	c.mu.Unlock()

	if host != nil {
		if nav, ok := host.(planPageHost); ok {
			nav.ClearPlanPagePreview(planID, opPage, planRoot)
			if nextIdx >= 0 && linkedNext != nil {
				_ = nav.PreviewBatchPlanPage(context.Background(), linkedNext, nextIdx)
			}
		}
		if finished {
			_ = host.RejectBatchPlan(planID)
		}
	}
	c.requestRedraw()
	return nil
}

// PlanDiffLines returns the selective diff lines for the specified plan page.
func (c *Controller) PlanDiffLines(convID uint64, msgIdx int, page, before, after string) []PlanDiffLine {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.computePlanDiffLocked(convID, msgIdx, page, before, after)
}

func (c *Controller) planSelectionLocked(convID uint64, msgIdx int, page, before, after string) *diffSelection {
	key := planSelKey{convID: convID, msgIdx: msgIdx, page: page}
	sel, ok := c.planSelections[key]
	if !ok || sel.before != before || sel.after != after {
		sel = &diffSelection{
			before:   before,
			after:    after,
			excluded: make(map[int]bool),
		}
		c.planSelections[key] = sel
	}
	return sel
}

func (c *Controller) computePlanDiffLocked(convID uint64, msgIdx int, page, before, after string) []PlanDiffLine {
	sel := c.planSelectionLocked(convID, msgIdx, page, before, after)
	if sel.raw == nil {
		sel.raw = computeLCSLines(before, after)
		sel.groups = groupDiffLines(sel.raw)
	}
	out := make([]PlanDiffLine, len(sel.raw))
	for i, r := range sel.raw {
		g := sel.groups[i]
		out[i] = PlanDiffLine{
			Index:          i,
			SelectionIndex: g,
			Change:         r.change,
			Text:           r.text,
			Included:       !sel.excluded[g],
		}
	}
	return out
}

// TogglePlanDiffLine toggles inclusion of a diff hunk/row in a pending plan.
func (c *Controller) TogglePlanDiffLine(convID uint64, msgIdx int, page string, selectionIndex int) {
	c.mu.Lock()
	key := planSelKey{convID: convID, msgIdx: msgIdx, page: page}
	if sel, ok := c.planSelections[key]; ok {
		if sel.excluded[selectionIndex] {
			delete(sel.excluded, selectionIndex)
		} else {
			sel.excluded[selectionIndex] = true
		}
	}
	c.mu.Unlock()
	c.requestRedraw()
}

// SelectedPlanText returns the reconstructed Markdown text applying only included diff lines.
func (c *Controller) SelectedPlanText(convID uint64, msgIdx int, page, before, after string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.selectedPlanTextLocked(convID, msgIdx, page, before, after)
}

func (c *Controller) selectedPlanTextLocked(convID uint64, msgIdx int, page, before, after string) string {
	key := planSelKey{convID: convID, msgIdx: msgIdx, page: page}
	sel, ok := c.planSelections[key]
	if !ok || len(sel.excluded) == 0 {
		return after
	}
	lines := c.computePlanDiffLocked(convID, msgIdx, page, before, after)
	// Hidden table separators (and deleted lines that would merge two tables) are
	// settled from the written text before it is assembled.
	texts := make([]string, len(lines))
	changes := make([]int, len(lines))
	applied := make([]bool, len(lines))
	for i, l := range lines {
		texts[i], changes[i], applied[i] = l.Text, l.Change, l.Included
	}
	bui.SyncDiffTableSeps(texts, changes, applied)
	keep := make([]bool, len(lines))
	for i, l := range lines {
		keep[i] = l.Change == 0 || (l.Change < 0) != applied[i]
	}
	var sb strings.Builder
	for i, l := range lines {
		if !keep[i] {
			continue
		}
		if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
			sb.WriteByte('\n')
		}
		sb.WriteString(l.Text)
	}
	return sb.String()
}

// AcceptPlan applies the pending plan to disk/host and records receipts for Undo.
func collapsePlanOps(plan *model.BatchPlan) ([]model.PlanOp, error) {
	var merged []model.PlanOp
	index := make(map[string]int)
	for _, op := range plan.Ops {
		name, err := noteFilename(op.Page)
		if err != nil {
			return nil, err
		}
		if i, ok := index[name]; ok {
			if merged[i].New != op.Old || op.Kind != model.PlanOpReplace {
				return nil, errors.New(theme.Tr("计划的中间版本无法验证", "An intermediate plan version cannot be verified"))
			}
			merged[i].New = op.New
			continue
		}
		if before, ok := plan.Expected[op.Page]; !ok || before != op.Old {
			return nil, errors.New(theme.Tr("计划缺少可验证的原文", "The plan is missing verifiable original text"))
		}
		index[name] = len(merged)
		merged = append(merged, op)
	}
	return merged, nil
}

func (c *Controller) AcceptPlan(convID uint64, msgIdx int) error {
	return c.applyReviewedPlan(convID, msgIdx, nil, false, false)
}

// AcceptEditorPlan applies only the diff selection from the linked editor preview.
func (c *Controller) AcceptEditorPlan(review *model.BatchPlan) error {
	c.mu.RLock()
	active := c.activePlan
	c.mu.RUnlock()
	if review == nil || active == nil || active.Plan.ID != review.ID {
		return errors.New(theme.Tr("计划预览已失效", "The plan preview is no longer valid"))
	}
	return c.applyReviewedPlan(active.ConvID, active.MsgIndex, review, false, false)
}

func (c *Controller) UndoPlan(convID uint64, msgIdx int) error {
	return c.applyReviewedPlan(convID, msgIdx, nil, true, false)
}

// ForceUndoPlan restores the pre-edit note content even after conflicting edits,
// saving the current disk version to History first.
func (c *Controller) ForceUndoPlan(convID uint64, msgIdx int) error {
	return c.applyReviewedPlan(convID, msgIdx, nil, true, true)
}

func (c *Controller) applyReviewedPlan(convID uint64, msgIdx int, review *model.BatchPlan, undo, forceUndo bool) error {
	c.mu.Lock()
	conv := c.findConvLocked(convID)
	if conv == nil || c.currentID != convID || msgIdx < 0 || msgIdx >= len(conv.Messages) || !c.providerCfg.Enabled {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划已失效", "The plan is no longer valid"))
	}
	plan := conv.Messages[msgIdx].Plan
	statusOK := plan != nil && ((undo && (plan.Status == "applied" || plan.Status == "undo_conflict")) || (!undo && plan.Status == "pending"))
	if !statusOK || c.planInFlight != "" ||
		(review != nil && (c.activePlan == nil || c.activePlan.ConvID != convID || c.activePlan.MsgIndex != msgIdx || review.ID != plan.ID)) {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划无法在当前状态下执行", "The plan cannot run in its current state"))
	}
	selected, err := collapsePlanOps(plan)
	if err == nil && len(selected) != len(plan.Ops) {
		plan.Ops = selected
	}

	var targetOps []model.PlanOp
	var targetIndices []int
	if err == nil {
		if undo {
			for i := range selected {
				if selected[i].Decision == model.PlanDecisionRejected {
					continue
				}
				targetOps = append(targetOps, selected[i])
				targetIndices = append(targetIndices, i)
			}
			if len(targetOps) == 0 {
				plan.Status = "undone"
				plan.LastError = ""
				plan.ConfirmForceUndo = false
				if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID {
					c.clearActivePlanLocked()
				}
				c.persistChatsLocked()
				c.mu.Unlock()
				c.requestRedraw()
				return nil
			}
		} else {
			for i := range selected {
				if selected[i].Decision != model.PlanDecisionPending {
					continue
				}
				op := selected[i]
				if review == nil {
					op.New = c.selectedPlanTextLocked(convID, msgIdx, op.Page, op.Old, op.New)
				} else {
					revIdx := i
					if revIdx >= len(review.Ops) || review.Ops[revIdx].Page != op.Page {
						revIdx = review.OpIndexForPage(op.Page)
					}
					if revIdx < 0 || revIdx >= len(review.Ops) {
						err = errors.New(theme.Tr("计划预览已失效", "The plan preview is no longer valid"))
						break
					}
					preview := review.Ops[revIdx]
					if preview.Page != op.Page || preview.Old != op.Old || preview.Kind != op.Kind {
						err = errors.New(theme.Tr("计划预览已失效", "The plan preview is no longer valid"))
						break
					}
					op.New = preview.New
				}
				targetOps = append(targetOps, op)
				targetIndices = append(targetIndices, i)
			}
			if err == nil && len(targetOps) == 0 {
				plan.Status = finalPlanStatus(plan)
				plan.LastError = ""
				plan.ConfirmForceUndo = false
				if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID {
					c.clearActivePlanLocked()
				}
				host := c.host
				c.persistChatsLocked()
				c.mu.Unlock()
				if host != nil {
					_ = host.RejectBatchPlan(plan.ID)
				}
				c.requestRedraw()
				return nil
			}
		}
	}

	writePlan := *plan
	writePlan.Ops = targetOps
	if plan.Expected != nil {
		writePlan.Expected = make(map[string]string, len(targetOps))
		for _, op := range targetOps {
			if exp, ok := plan.Expected[op.Page]; ok {
				writePlan.Expected[op.Page] = exp
			}
		}
	}
	writePlan.ForceUndo = undo && forceUndo
	host := c.host
	c.planInFlight = plan.ID
	c.mu.Unlock()

	if err == nil && !undo && review == nil && host != nil {
		if resolver, ok := host.(planOpsResolverHost); ok {
			resolver.ResolvePlanReviewOps(&writePlan)
		}
	}

	if err == nil {
		switch {
		case host == nil:
			err = errors.New(theme.Tr("没有可用的工作区", "No workspace is available"))
		case undo:
			err = host.UndoLastPlan(&writePlan)
		default:
			err = host.ApplyBatchPlan(&writePlan)
		}
	}

	c.mu.Lock()
	c.planInFlight = ""
	if err != nil {
		plan.LastError = err.Error()
		plan.ConfirmForceUndo = false
		if undo && (errors.Is(err, ErrPlanUndoConflict) || errors.Is(err, ErrPlanContentChanged) || errors.Is(err, ErrPlanLocationChanged)) {
			plan.Status = "undo_conflict"
		}
		c.persistChatsLocked()
	} else {
		plan.LastError = ""
		plan.ConfirmForceUndo = false
		if undo {
			plan.Status = "undone"
		} else {
			for k, origIdx := range targetIndices {
				if k < len(writePlan.Ops) && origIdx < len(plan.Ops) {
					updated := writePlan.Ops[k]
					updated.Decision = model.PlanDecisionAccepted
					plan.Ops[origIdx] = updated
					if writePlan.Expected != nil {
						if plan.Expected == nil {
							plan.Expected = make(map[string]string, len(plan.Ops))
						}
						if exp, ok := writePlan.Expected[updated.Page]; ok {
							plan.Expected[updated.Page] = exp
						}
					}
				}
			}
			plan.Status = "applied"
		}
		if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID {
			c.clearActivePlanLocked()
		}
		c.persistChatsLocked()
	}
	c.mu.Unlock()
	c.requestRedraw()
	return err
}

// DismissEditorPlan updates the controller when the review was rejected from the editor.
func (c *Controller) DismissEditorPlan(planID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if planID == "" || c.planInFlight == planID {
		return
	}
	_, _, plan := c.findPlanLocked(planID)
	if plan == nil || plan.Status != "pending" {
		return
	}
	for i := range plan.Ops {
		if plan.Ops[i].Decision == model.PlanDecisionPending {
			plan.Ops[i].Decision = model.PlanDecisionRejected
		}
	}
	plan.Status = finalPlanStatus(plan)
	plan.LastError = ""
	plan.ConfirmForceUndo = false
	if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == planID {
		c.clearActivePlanLocked()
	}
	c.persistChatsLocked()
}

// RetryPlan rejects a pending plan and resends the user request that produced it.
// The composer draft the user may be typing is kept.
func (c *Controller) RetryPlan(planID string) error {
	c.mu.Lock()
	conv := c.findConvLocked(c.currentID)
	if conv == nil || planID == "" || c.planInFlight == planID {
		c.mu.Unlock()
		return errors.New(theme.Tr("计划已失效", "The plan is no longer valid"))
	}
	if c.isConvStreamingLocked(c.currentID) {
		c.mu.Unlock()
		return errors.New(theme.Tr("AI 正在回复，请稍后重试", "AI is still replying. Try again shortly."))
	}
	var ask *model.ChatMessage
	for i, message := range conv.Messages {
		if plan := message.Plan; plan != nil && plan.ID == planID && plan.Status == "pending" {
			for j := i; j >= 0; j-- {
				if conv.Messages[j].Role == "user" {
					ask = &conv.Messages[j]
					break
				}
			}
			if ask == nil || strings.TrimSpace(ask.Content) == "" {
				break
			}
			for k := range plan.Ops {
				if plan.Ops[k].Decision == model.PlanDecisionPending {
					plan.Ops[k].Decision = model.PlanDecisionRejected
				}
			}
			plan.Status = finalPlanStatus(plan)
			plan.LastError = ""
			plan.ConfirmForceUndo = false
			if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == planID {
				c.clearActivePlanLocked()
			}
			c.persistChatsLocked()
			break
		}
	}
	if ask == nil || strings.TrimSpace(ask.Content) == "" {
		c.mu.Unlock()
		return errors.New(theme.Tr("找不到这次修改对应的请求", "The request for this change was not found"))
	}
	text := ask.Content
	refs, skills := slices.Clone(ask.Refs), slices.Clone(ask.Skills)
	draftText, draftRefs, draftSkills := c.draftText, c.draftRefs, c.draftSkills
	draftAtts, draftSel := c.draftAttachments, c.draftSelection
	c.draftRefs, c.draftSkills, c.draftAttachments, c.draftSelection = refs, skills, nil, nil
	c.mu.Unlock()

	c.SendPrompt(text)

	c.mu.Lock()
	c.draftText, c.draftRefs, c.draftSkills = draftText, draftRefs, draftSkills
	c.draftAttachments, c.draftSelection = draftAtts, draftSel
	c.mu.Unlock()
	c.requestRedraw()
	return nil
}

// RejectPlan cancels any remaining pending ops in a plan without touching files on disk.
func (c *Controller) RejectPlan(convID uint64, msgIdx int) error {
	c.mu.Lock()
	conv := c.findConvLocked(convID)
	if conv == nil || msgIdx < 0 || msgIdx >= len(conv.Messages) {
		c.mu.Unlock()
		return errors.New("plan not found")
	}
	plan := conv.Messages[msgIdx].Plan
	if plan == nil || plan.Status != "pending" || c.planInFlight == plan.ID {
		c.mu.Unlock()
		return nil
	}
	for i := range plan.Ops {
		if plan.Ops[i].Decision == model.PlanDecisionPending {
			plan.Ops[i].Decision = model.PlanDecisionRejected
		}
	}
	plan.Status = finalPlanStatus(plan)
	plan.LastError = ""
	plan.ConfirmForceUndo = false
	if c.activePlan != nil && c.activePlan.ConvID == convID && c.activePlan.MsgIndex == msgIdx {
		c.clearActivePlanLocked()
	}
	host := c.host
	c.persistChatsLocked()
	c.mu.Unlock()
	if host != nil {
		_ = host.RejectBatchPlan(plan.ID)
	}
	c.requestRedraw()
	return nil
}

func computeLCSLines(before, after string) []rawDiffLine {
	left, right := splitInclusiveLines(before), splitInclusiveLines(after)
	matches := textmerge.MatchLines(left, right)
	count := len(right)
	for _, j := range matches {
		if j < 0 {
			count++
		}
	}
	out := make([]rawDiffLine, 0, count)
	next := 0
	for i, j := range matches {
		if j < 0 {
			out = append(out, rawDiffLine{change: -1, text: left[i]})
			continue
		}
		for ; next < j; next++ {
			out = append(out, rawDiffLine{change: 1, text: right[next]})
		}
		out = append(out, rawDiffLine{text: left[i]})
		next = j + 1
	}
	for ; next < len(right); next++ {
		out = append(out, rawDiffLine{change: 1, text: right[next]})
	}
	return out
}

func splitInclusiveLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.SplitAfter(s, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func groupDiffLines(raw []rawDiffLine) []int {
	groups := make([]int, len(raw))
	hasPrev := false
	prevChange := 0
	prevOrdinary := false
	prevGroup := 0

	for i, r := range raw {
		trim := strings.TrimSpace(r.text)
		if r.change == 0 {
			hasPrev = false
			groups[i] = i
		} else if trim == "" {
			if hasPrev && prevChange == r.change {
				groups[i] = prevGroup
			} else {
				groups[i] = i
			}
		} else {
			ordinary := !strings.HasPrefix(trim, "|") && !strings.HasPrefix(strings.ToLower(trim), "<tr")
			if hasPrev && prevChange == r.change && prevOrdinary && ordinary {
				groups[i] = prevGroup
			} else {
				groups[i] = i
			}
			hasPrev = true
			prevChange = r.change
			prevOrdinary = ordinary
			prevGroup = groups[i]
		}
	}
	return groups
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
