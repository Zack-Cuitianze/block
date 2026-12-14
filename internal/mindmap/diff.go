package mindmap

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"block/internal/textmerge"
	"block/internal/theme"
)

// DiffKind classifies a node or sheet change in a mindmap diff.
type DiffKind uint8

const (
	DiffUnchanged DiffKind = iota
	DiffAdded
	DiffModified
	DiffDeleted
)

// DiffDecision records the user's review decision for a changed node.
// DecisionPending defaults to keeping the proposed change in preview/composition.
type DiffDecision uint8

const (
	DecisionPending DiffDecision = iota
	DecisionAccepted
	DecisionRejected
)

// DiffViewMode selects between the annotated diff tree and the clean projected result.
type DiffViewMode uint8

const (
	DiffShowChanges DiffViewMode = iota
	DiffShowAfter
)

// DiffStats summarizes node-level additions, modifications, and deletions.
type DiffStats struct {
	Added    int
	Modified int
	Deleted  int
}

// Total returns the total number of changed nodes.
func (s DiffStats) Total() int {
	return s.Added + s.Modified + s.Deleted
}

// DiffNodeMeta holds diff metadata for a node inside SheetDiff.MergedRoot.
type DiffNodeMeta struct {
	EntryID   int
	Kind      DiffKind
	Decision  DiffDecision
	OldText   string
	OldNode   *Node
	NewNode   *Node
	MovedHint string
}

// SheetDiff holds the diff tree, projected tree, and per-node decisions for one sheet.
type SheetDiff struct {
	Name            string
	OldName         string
	Kind            DiffKind
	OrigSource      string
	MergedRoot      *Node
	AfterRoot       *Node
	Meta            map[int]*DiffNodeMeta
	ChangeCount     int
	UnresolvedCount int
	Stats           DiffStats

	hasExplicitName  bool
	oldExplicitName  bool
	ancestorOfChange map[int]bool
}

// HasChanges reports whether this sheet has any node or sheet-level changes.
func (s *SheetDiff) HasChanges() bool {
	if s == nil {
		return false
	}
	return s.ChangeCount > 0 || s.Kind != DiffUnchanged || s.Name != s.OldName
}

// DisplayName returns the user-facing sheet tab label.
func (s *SheetDiff) DisplayName(idx int) string {
	if s != nil {
		if strings.TrimSpace(s.Name) != "" {
			return s.Name
		}
		if strings.TrimSpace(s.OldName) != "" {
			return s.OldName
		}
	}
	return fmt.Sprintf(theme.Tr("画布 %d", "Sheet %d"), idx+1)
}

// MapDiff holds the complete multi-sheet tree diff and interactive review state.
type MapDiff struct {
	Sheets   []SheetDiff
	Active   int
	viewMode DiffViewMode
	epoch    uint64
}

// ComputeDiff computes a tree-level diff between two mindmap Markdown sources.
func ComputeDiff(beforeSrc, afterSrc string) *MapDiff {
	beforeNorm := normalizeDiffSource(beforeSrc)
	afterNorm := normalizeDiffSource(afterSrc)

	beforeEmpty := strings.TrimSpace(beforeNorm) == ""
	afterEmpty := strings.TrimSpace(afterNorm) == ""

	d := &MapDiff{
		viewMode: DiffShowChanges,
		epoch:    1,
	}
	if beforeEmpty && afterEmpty {
		return d
	}

	var beforeSheets, afterSheets []sheet
	if !beforeEmpty {
		beforeSheets = splitSheets(beforeNorm)
	}
	if !afterEmpty {
		afterSheets = splitSheets(afterNorm)
	}

	pairs := alignSheets(beforeSheets, afterSheets)
	d.Sheets = make([]SheetDiff, 0, len(pairs))
	for _, p := range pairs {
		d.Sheets = append(d.Sheets, buildSheetDiff(p.before, p.after))
	}

	// Default Active to the first sheet with changes (or 0 if none).
	d.Active = 0
	for i := range d.Sheets {
		if d.Sheets[i].HasChanges() {
			d.Active = i
			break
		}
	}
	return d
}

func normalizeDiffSource(src string) string {
	norm := normalizeSourceNewlines(src)
	if inner, ok := extractFencedMindMap(norm); ok {
		norm = inner
	}
	return norm
}

type sheetPair struct {
	before *sheet
	after  *sheet
}

func alignSheets(before, after []sheet) []sheetPair {
	if len(before) == 0 {
		out := make([]sheetPair, len(after))
		for i := range after {
			s := after[i]
			out[i] = sheetPair{after: &s}
		}
		return out
	}
	if len(after) == 0 {
		out := make([]sheetPair, len(before))
		for i := range before {
			s := before[i]
			out[i] = sheetPair{before: &s}
		}
		return out
	}

	matchedAfter := make([]int, len(before))
	for i := range matchedAfter {
		matchedAfter[i] = -1
	}
	afterUsed := make([]bool, len(after))

	// Pass 1: exact non-empty sheet name match.
	for bi := range before {
		if before[bi].Name == "" {
			continue
		}
		for ai := range after {
			if !afterUsed[ai] && after[ai].Name == before[bi].Name {
				matchedAfter[bi] = ai
				afterUsed[ai] = true
				break
			}
		}
	}

	// Pass 2: unnamed first sheet pairing.
	if matchedAfter[0] < 0 && before[0].Name == "" && !afterUsed[0] {
		matchedAfter[0] = 0
		afterUsed[0] = true
	} else if matchedAfter[0] < 0 && !afterUsed[0] && after[0].Name == "" {
		matchedAfter[0] = 0
		afterUsed[0] = true
	}

	// Pass 3: match remaining sheets by root topic title, or 1-to-1 single remaining sheet.
	unmatchedBefore := make([]int, 0)
	for bi := range before {
		if matchedAfter[bi] < 0 {
			unmatchedBefore = append(unmatchedBefore, bi)
		}
	}
	unmatchedAfter := make([]int, 0)
	for ai := range after {
		if !afterUsed[ai] {
			unmatchedAfter = append(unmatchedAfter, ai)
		}
	}
	if len(unmatchedBefore) > 0 && len(unmatchedAfter) > 0 {
		beforeTitle := make(map[int]string, len(unmatchedBefore))
		for _, bi := range unmatchedBefore {
			if top := FirstTopic(ParseMarkdown(before[bi].Source)); top != nil {
				beforeTitle[bi] = top.Text
			}
		}
		afterTitle := make(map[int]string, len(unmatchedAfter))
		for _, ai := range unmatchedAfter {
			if top := FirstTopic(ParseMarkdown(after[ai].Source)); top != nil {
				afterTitle[ai] = top.Text
			}
		}
		for _, bi := range unmatchedBefore {
			bt := beforeTitle[bi]
			if bt == "" {
				continue
			}
			for _, ai := range unmatchedAfter {
				if !afterUsed[ai] && afterTitle[ai] == bt {
					matchedAfter[bi] = ai
					afterUsed[ai] = true
					break
				}
			}
		}
		// If exactly one unmatched remains on each side, pair them as a renamed/edited sheet.
		remB, remA := -1, -1
		cntB, cntA := 0, 0
		for _, bi := range unmatchedBefore {
			if matchedAfter[bi] < 0 {
				remB = bi
				cntB++
			}
		}
		for _, ai := range unmatchedAfter {
			if !afterUsed[ai] {
				remA = ai
				cntA++
			}
		}
		if cntB == 1 && cntA == 1 {
			matchedAfter[remB] = remA
			afterUsed[remA] = true
		}
	}

	// Build output order: preserve after order, interleaving deleted before sheets near their neighbours.
	beforeForAfter := make([]int, len(after))
	for i := range beforeForAfter {
		beforeForAfter[i] = -1
	}
	for bi, ai := range matchedAfter {
		if ai >= 0 {
			beforeForAfter[ai] = bi
		}
	}
	var out []sheetPair
	emittedBefore := make([]bool, len(before))
	emitDeletedUpTo := func(limitBi int) {
		for bi := 0; bi < limitBi; bi++ {
			if !emittedBefore[bi] && matchedAfter[bi] < 0 {
				s := before[bi]
				out = append(out, sheetPair{before: &s})
				emittedBefore[bi] = true
			}
		}
	}
	for ai := range after {
		if bi := beforeForAfter[ai]; bi >= 0 {
			emitDeletedUpTo(bi)
			sb := before[bi]
			sa := after[ai]
			out = append(out, sheetPair{before: &sb, after: &sa})
			emittedBefore[bi] = true
		} else {
			sa := after[ai]
			out = append(out, sheetPair{after: &sa})
		}
	}
	emitDeletedUpTo(len(before))
	return out
}

type metaDraft struct {
	node *Node
	meta *DiffNodeMeta
}

func buildSheetDiff(before, after *sheet) SheetDiff {
	// Entire sheet added.
	if before == nil && after != nil {
		root := ParseMarkdown(after.Source)
		var drafts []metaDraft
		merged := cloneSubtreeAsDiff(root, DiffAdded, &drafts)
		sd := SheetDiff{
			Name:            after.Name,
			Kind:            DiffAdded,
			hasExplicitName: after.Name != "",
		}
		finalizeSheetDiff(&sd, merged, drafts)
		return sd
	}
	// Entire sheet deleted.
	if before != nil && after == nil {
		root := ParseMarkdown(before.Source)
		var drafts []metaDraft
		merged := cloneSubtreeAsDiff(root, DiffDeleted, &drafts)
		sd := SheetDiff{
			Name:            before.Name,
			OldName:         before.Name,
			Kind:            DiffDeleted,
			OrigSource:      before.Source,
			hasExplicitName: before.Name != "",
			oldExplicitName: before.Name != "",
		}
		finalizeSheetDiff(&sd, merged, drafts)
		return sd
	}

	// Paired sheet: fast path when identical verbatim.
	if before.Name == after.Name && normalizeSourceNewlines(before.Source) == normalizeSourceNewlines(after.Source) {
		root := ParseMarkdown(before.Source)
		return SheetDiff{
			Name:            before.Name,
			OldName:         before.Name,
			Kind:            DiffUnchanged,
			OrigSource:      before.Source,
			MergedRoot:      root,
			AfterRoot:       root,
			Meta:            map[int]*DiffNodeMeta{},
			hasExplicitName: before.Name != "",
			oldExplicitName: before.Name != "",
		}
	}

	oldRoot := ParseMarkdown(before.Source)
	newRoot := ParseMarkdown(after.Source)
	oldTopics := Topics(oldRoot)
	newTopics := Topics(newRoot)

	var drafts []metaDraft
	var mergedTopics []*Node
	if len(oldTopics) == 1 && len(newTopics) == 1 {
		mergedTopics = []*Node{alignPairedNode(oldTopics[0], newTopics[0], &drafts)}
	} else {
		mergedTopics = alignNodeLists(oldTopics, newTopics, &drafts)
	}

	var merged *Node
	if len(mergedTopics) == 1 {
		merged = mergedTopics[0]
		merged.Parent = nil
	} else if len(mergedTopics) > 1 {
		merged = &Node{Virtual: true, Children: mergedTopics}
	} else {
		merged = &Node{Text: defaultCentralTopicText()}
	}

	sd := SheetDiff{
		Name:            after.Name,
		OldName:         before.Name,
		OrigSource:      before.Source,
		hasExplicitName: after.Name != "",
		oldExplicitName: before.Name != "",
	}
	finalizeSheetDiff(&sd, merged, drafts)
	if sd.ChangeCount > 0 || sd.Name != sd.OldName {
		sd.Kind = DiffModified
	} else {
		sd.Kind = DiffUnchanged
	}
	return sd
}

func cloneSubtreeAsDiff(n *Node, kind DiffKind, drafts *[]metaDraft) *Node {
	if n == nil {
		return nil
	}
	cp := cloneNodeShallow(n)
	if !n.Virtual {
		m := &DiffNodeMeta{Kind: kind}
		if kind == DiffAdded {
			m.NewNode = cloneNodeShallow(n)
		} else if kind == DiffDeleted {
			m.OldNode = cloneNodeShallow(n)
		}
		*drafts = append(*drafts, metaDraft{node: cp, meta: m})
	}
	if len(n.Children) > 0 {
		cp.Children = make([]*Node, len(n.Children))
		for i, ch := range n.Children {
			child := cloneSubtreeAsDiff(ch, kind, drafts)
			child.Parent = cp
			cp.Children[i] = child
		}
	}
	return cp
}

func cloneNodeShallow(n *Node) *Node {
	if n == nil {
		return nil
	}
	cp := &Node{
		Decor:   decoration{Style: n.Decor.Style, Tone: n.Decor.Tone, Marks: append([]mark(nil), n.Decor.Marks...)},
		Text:    n.Text,
		Link:    n.Link,
		Folded:  n.Folded,
		Virtual: n.Virtual,
		PosX:    n.PosX,
		PosY:    n.PosY,
		HasPos:  n.HasPos,
	}
	if n.Task != nil {
		cp.Task = BoolPtr(*n.Task)
	}
	return cp
}

func nodeFieldsEqual(a, b *Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Text != b.Text || a.Link != b.Link {
		return false
	}
	if (a.Task == nil) != (b.Task == nil) {
		return false
	}
	if a.Task != nil && *a.Task != *b.Task {
		return false
	}
	if a.Decor.Style != b.Decor.Style || a.Decor.Tone != b.Decor.Tone {
		return false
	}
	if !slices.Equal(a.Decor.Marks, b.Decor.Marks) {
		return false
	}
	if a.HasPos != b.HasPos {
		return false
	}
	if a.HasPos && (a.PosX != b.PosX || a.PosY != b.PosY) {
		return false
	}
	return true
}

func alignPairedNode(oldN, newN *Node, drafts *[]metaDraft) *Node {
	cp := cloneNodeShallow(newN)
	kind := DiffUnchanged
	oldText := ""
	if !nodeFieldsEqual(oldN, newN) {
		kind = DiffModified
		if oldN.Text != newN.Text {
			oldText = oldN.Text
		}
	}
	*drafts = append(*drafts, metaDraft{
		node: cp,
		meta: &DiffNodeMeta{
			Kind:    kind,
			OldText: oldText,
			OldNode: cloneNodeShallow(oldN),
			NewNode: cloneNodeShallow(newN),
		},
	})
	cp.Children = alignNodeLists(oldN.Children, newN.Children, drafts)
	for _, ch := range cp.Children {
		ch.Parent = cp
	}
	return cp
}

// alignNodeLists aligns sibling lists in three passes:
//  1. Exact text anchor match via textmerge.MatchIndices (preserves monotone skeleton).
//  2. Within each unmatched gap, similarity pairing into DiffModified.
//  3. Remaining unmatched nodes classified as DiffDeleted / DiffAdded.
func alignNodeLists(before, after []*Node, drafts *[]metaDraft) []*Node {
	if len(before) == 0 && len(after) == 0 {
		return nil
	}
	if len(before) == 0 {
		out := make([]*Node, len(after))
		for i, n := range after {
			out[i] = cloneSubtreeAsDiff(n, DiffAdded, drafts)
		}
		return out
	}
	if len(after) == 0 {
		out := make([]*Node, len(before))
		for i, n := range before {
			out[i] = cloneSubtreeAsDiff(n, DiffDeleted, drafts)
		}
		return out
	}

	// Pass 1: exact text anchors via textmerge.MatchIndices.
	matches := textmerge.MatchIndices(
		before,
		after,
		func(a, b **Node) bool { return (*a).Text == (*b).Text },
		func(a **Node) string { return (*a).Text },
	)

	var out []*Node
	prevB, prevA := 0, 0
	for bi, ai := range matches {
		if ai < 0 {
			continue
		}
		if bi > prevB || ai > prevA {
			out = append(out, alignGap(before[prevB:bi], after[prevA:ai], drafts)...)
		}
		out = append(out, alignPairedNode(before[bi], after[ai], drafts))
		prevB = bi + 1
		prevA = ai + 1
	}
	if prevB < len(before) || prevA < len(after) {
		out = append(out, alignGap(before[prevB:], after[prevA:], drafts)...)
	}
	return out
}

type simCandidate struct {
	bi  int
	ai  int
	sim float64
}

func alignGap(before, after []*Node, drafts *[]metaDraft) []*Node {
	if len(before) == 0 {
		out := make([]*Node, len(after))
		for i, n := range after {
			out[i] = cloneSubtreeAsDiff(n, DiffAdded, drafts)
		}
		return out
	}
	if len(after) == 0 {
		out := make([]*Node, len(before))
		for i, n := range before {
			out[i] = cloneSubtreeAsDiff(n, DiffDeleted, drafts)
		}
		return out
	}

	// Pass 2: greedy similarity pairing for modified nodes within this gap.
	var cands []simCandidate
	for bi, bn := range before {
		for ai, an := range after {
			sim, childOverlap := nodeSimilarity(bn, an)
			if sim >= 0.42 || (childOverlap > 0 && sim >= 0.22) {
				cands = append(cands, simCandidate{bi: bi, ai: ai, sim: sim})
			}
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].sim != cands[j].sim {
			return cands[i].sim > cands[j].sim
		}
		di := cands[i].bi - cands[i].ai
		if di < 0 {
			di = -di
		}
		dj := cands[j].bi - cands[j].ai
		if dj < 0 {
			dj = -dj
		}
		if di != dj {
			return di < dj
		}
		if cands[i].bi != cands[j].bi {
			return cands[i].bi < cands[j].bi
		}
		return cands[i].ai < cands[j].ai
	})

	bToA := make([]int, len(before))
	for i := range bToA {
		bToA[i] = -1
	}
	aToB := make([]int, len(after))
	for i := range aToB {
		aToB[i] = -1
	}
	for _, c := range cands {
		if bToA[c.bi] >= 0 || aToB[c.ai] >= 0 {
			continue
		}
		bToA[c.bi] = c.ai
		aToB[c.ai] = c.bi
	}

	// Pass 3: emit unmatched before (DiffDeleted), paired (DiffModified), and unmatched after (DiffAdded)
	// in a natural interleaved order.
	var out []*Node
	emittedB := make([]bool, len(before))
	emitDeletedUpTo := func(limit int) {
		for bi := 0; bi < limit; bi++ {
			if !emittedB[bi] && bToA[bi] < 0 {
				out = append(out, cloneSubtreeAsDiff(before[bi], DiffDeleted, drafts))
				emittedB[bi] = true
			}
		}
	}
	for ai, an := range after {
		if bi := aToB[ai]; bi >= 0 {
			emitDeletedUpTo(bi)
			out = append(out, alignPairedNode(before[bi], an, drafts))
			emittedB[bi] = true
		} else {
			// Emit any pending deletions before trailing additions if no matched anchors remain ahead.
			hasLaterAnchor := false
			for k := ai + 1; k < len(after); k++ {
				if aToB[k] >= 0 {
					hasLaterAnchor = true
					break
				}
			}
			if !hasLaterAnchor {
				emitDeletedUpTo(len(before))
			}
			out = append(out, cloneSubtreeAsDiff(an, DiffAdded, drafts))
		}
	}
	emitDeletedUpTo(len(before))
	return out
}

func nodeSimilarity(a, b *Node) (sim float64, childOverlap float64) {
	ts := textSimilarity(a.Text, b.Text)
	if len(a.Children) == 0 && len(b.Children) == 0 {
		return ts, 0
	}
	co := childTitleOverlap(a.Children, b.Children)
	return 0.70*ts + 0.30*co, co
}

func textSimilarity(a, b string) float64 {
	ra := []rune(strings.ToLower(strings.TrimSpace(a)))
	rb := []rune(strings.ToLower(strings.TrimSpace(b)))
	if len(ra) == 0 && len(rb) == 0 {
		return 1
	}
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	if len(ra) > 96 {
		ra = ra[:96]
	}
	if len(rb) > 96 {
		rb = rb[:96]
	}
	// Two-row rune LCS length.
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			if ra[i-1] == rb[j-1] {
				curr[j] = prev[j-1] + 1
			} else if prev[j] >= curr[j-1] {
				curr[j] = prev[j]
			} else {
				curr[j] = curr[j-1]
			}
		}
		prev, curr = curr, prev
		clear(curr)
	}
	lcs := prev[len(rb)]
	return 2.0 * float64(lcs) / float64(len(ra)+len(rb))
}

func childTitleOverlap(a, b []*Node) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	setA := make(map[string]int, len(a))
	for _, n := range a {
		if t := strings.TrimSpace(n.Text); t != "" {
			setA[t]++
		}
	}
	inter := 0
	totalB := 0
	for _, n := range b {
		t := strings.TrimSpace(n.Text)
		if t == "" {
			continue
		}
		totalB++
		if setA[t] > 0 {
			inter++
			setA[t]--
		}
	}
	union := len(a) + totalB - inter
	if union <= 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func finalizeSheetDiff(sd *SheetDiff, merged *Node, drafts []metaDraft) {
	if merged == nil {
		return
	}
	merged.RepairParents(nil)
	merged.AssignIDs(0)
	updateProgress(merged)
	sd.MergedRoot = merged
	sd.Meta = make(map[int]*DiffNodeMeta, len(drafts))
	for _, dr := range drafts {
		if dr.node == nil || dr.meta == nil {
			continue
		}
		dr.meta.EntryID = dr.node.ID
		sd.Meta[dr.node.ID] = dr.meta
	}
	annotateMovedHints(sd)
	recomputeSheetMetrics(sd)
	sd.AfterRoot = projectSheetAfterRoot(sd)
}

func annotateMovedHints(sd *SheetDiff) {
	if sd == nil || sd.MergedRoot == nil {
		return
	}
	deletedByText := make(map[string][]*Node)
	addedByText := make(map[string][]*Node)
	walkMap(sd.MergedRoot, func(n *Node) {
		m := sd.Meta[n.ID]
		if m == nil {
			return
		}
		key := strings.TrimSpace(n.Text)
		if key == "" {
			return
		}
		switch m.Kind {
		case DiffDeleted:
			deletedByText[key] = append(deletedByText[key], n)
		case DiffAdded:
			addedByText[key] = append(addedByText[key], n)
		}
	})
	for key, dels := range deletedByText {
		adds := addedByText[key]
		if len(dels) != 1 || len(adds) != 1 {
			continue
		}
		dn, an := dels[0], adds[0]
		if dn.Parent == an.Parent {
			continue
		}
		if dm := sd.Meta[dn.ID]; dm != nil && an.Parent != nil && !an.Parent.Virtual {
			dm.MovedHint = fmt.Sprintf(theme.Tr("移至「%s」下", "Moved under \"%s\""), truncateRunes(an.Parent.Text, 16))
		}
		if am := sd.Meta[an.ID]; am != nil && dn.Parent != nil && !dn.Parent.Virtual {
			am.MovedHint = fmt.Sprintf(theme.Tr("移自「%s」", "Moved from \"%s\""), truncateRunes(dn.Parent.Text, 16))
		}
	}
}

func recomputeSheetMetrics(sd *SheetDiff) {
	if sd == nil {
		return
	}
	sd.Stats = DiffStats{}
	sd.ChangeCount = 0
	sd.UnresolvedCount = 0
	sd.ancestorOfChange = make(map[int]bool)
	if sd.MergedRoot == nil {
		return
	}
	walkMap(sd.MergedRoot, func(n *Node) {
		m := sd.Meta[n.ID]
		if m == nil || m.Kind == DiffUnchanged {
			return
		}
		switch m.Kind {
		case DiffAdded:
			sd.Stats.Added++
		case DiffModified:
			sd.Stats.Modified++
		case DiffDeleted:
			sd.Stats.Deleted++
		}
		sd.ChangeCount++
		if m.Decision == DecisionPending {
			sd.UnresolvedCount++
		}
		for p := n.Parent; p != nil && !p.Virtual; p = p.Parent {
			sd.ancestorOfChange[p.ID] = true
		}
	})
}

func projectSheetAfterRoot(sd *SheetDiff) *Node {
	if sd == nil || sd.MergedRoot == nil {
		return nil
	}
	proj := projectNode(sd.MergedRoot, sd.Meta)
	if proj == nil {
		return nil
	}
	proj.RepairParents(nil)
	proj.AssignIDs(0)
	cleanMarksOnRoot(proj)
	updateProgress(proj)
	return proj
}

func projectNode(n *Node, meta map[int]*DiffNodeMeta) *Node {
	if n == nil {
		return nil
	}
	if n.Virtual {
		var kids []*Node
		for _, ch := range n.Children {
			if pc := projectNode(ch, meta); pc != nil {
				kids = append(kids, pc)
			}
		}
		if len(kids) == 0 {
			return nil
		}
		if len(kids) == 1 {
			kids[0].Parent = nil
			kids[0].HasPos = false
			return kids[0]
		}
		forest := &Node{Virtual: true, Children: kids}
		for _, k := range kids {
			k.Parent = forest
		}
		return forest
	}

	m := meta[n.ID]
	var base *Node
	if m == nil || m.Kind == DiffUnchanged {
		base = cloneNodeShallow(n)
	} else {
		switch m.Kind {
		case DiffAdded:
			if m.Decision == DecisionRejected {
				return nil
			}
			if m.NewNode != nil {
				base = cloneNodeShallow(m.NewNode)
			} else {
				base = cloneNodeShallow(n)
			}
		case DiffDeleted:
			if m.Decision != DecisionRejected {
				return nil
			}
			if m.OldNode != nil {
				base = cloneNodeShallow(m.OldNode)
			} else {
				base = cloneNodeShallow(n)
			}
		case DiffModified:
			if m.Decision == DecisionRejected && m.OldNode != nil {
				base = cloneNodeShallow(m.OldNode)
			} else if m.NewNode != nil {
				base = cloneNodeShallow(m.NewNode)
			} else {
				base = cloneNodeShallow(n)
			}
		}
	}
	if base == nil {
		return nil
	}
	for _, ch := range n.Children {
		if pc := projectNode(ch, meta); pc != nil {
			pc.Parent = base
			base.Children = append(base.Children, pc)
		}
	}
	return base
}

func cleanMarksOnRoot(root *Node) {
	if root == nil {
		return
	}
	counts := map[string]int{}
	walkMap(root, func(n *Node) {
		for _, m := range n.Decor.Marks {
			counts[m.ID]++
		}
	})
	walkMap(root, func(n *Node) {
		if len(n.Decor.Marks) == 0 {
			return
		}
		n.Decor.Marks = slices.DeleteFunc(n.Decor.Marks, func(m mark) bool {
			return m.Kind == "relation" && counts[m.ID] != 2
		})
	})
}

// Stats returns the aggregate DiffStats across all sheets.
func (d *MapDiff) Stats() DiffStats {
	if d == nil {
		return DiffStats{}
	}
	var total DiffStats
	for i := range d.Sheets {
		total.Added += d.Sheets[i].Stats.Added
		total.Modified += d.Sheets[i].Stats.Modified
		total.Deleted += d.Sheets[i].Stats.Deleted
	}
	return total
}

// HasChanges reports whether any sheet in the diff contains changes.
func (d *MapDiff) HasChanges() bool {
	if d == nil {
		return false
	}
	for i := range d.Sheets {
		if d.Sheets[i].HasChanges() {
			return true
		}
	}
	return false
}

// UnresolvedCount returns the number of changed nodes still in DecisionPending state.
func (d *MapDiff) UnresolvedCount() int {
	if d == nil {
		return 0
	}
	total := 0
	for i := range d.Sheets {
		total += d.Sheets[i].UnresolvedCount
	}
	return total
}

// SetDecision updates the decision for a single changed node while preserving
// strict tree topology cascade invariants:
//   - Accepting an Added child also accepts all Added ancestors.
//   - Rejecting an Added node cascades rejection to its Added subtree.
//   - Rejecting a Deleted node (keeping it) also rejects/keeps all Deleted ancestors.
//   - Accepting a Deleted node cascades deletion to its Deleted subtree.
//   - Modified toggles only itself.
func (d *MapDiff) SetDecision(sheetIdx int, entryID int, dec DiffDecision) {
	if d == nil || sheetIdx < 0 || sheetIdx >= len(d.Sheets) || entryID == 0 {
		return
	}
	sd := &d.Sheets[sheetIdx]
	if sd.MergedRoot == nil {
		return
	}
	meta := sd.Meta[entryID]
	if meta == nil || meta.Kind == DiffUnchanged {
		return
	}
	node := sd.MergedRoot.FindByID(entryID)
	if node == nil {
		return
	}

	meta.Decision = dec

	switch meta.Kind {
	case DiffAdded:
		switch dec {
		case DecisionAccepted:
			for p := node.Parent; p != nil && !p.Virtual; p = p.Parent {
				if pm := sd.Meta[p.ID]; pm != nil && pm.Kind == DiffAdded {
					pm.Decision = DecisionAccepted
				}
			}
		case DecisionPending:
			for p := node.Parent; p != nil && !p.Virtual; p = p.Parent {
				if pm := sd.Meta[p.ID]; pm != nil && pm.Kind == DiffAdded && pm.Decision == DecisionRejected {
					pm.Decision = DecisionPending
				}
			}
		case DecisionRejected:
			var cascade func(cur *Node)
			cascade = func(cur *Node) {
				for _, ch := range cur.Children {
					if cm := sd.Meta[ch.ID]; cm != nil && cm.Kind == DiffAdded {
						cm.Decision = DecisionRejected
					}
					cascade(ch)
				}
			}
			cascade(node)
		}

	case DiffDeleted:
		switch dec {
		case DecisionRejected:
			// Keeping a deleted descendant requires keeping its deleted ancestors.
			for p := node.Parent; p != nil && !p.Virtual; p = p.Parent {
				if pm := sd.Meta[p.ID]; pm != nil && pm.Kind == DiffDeleted {
					pm.Decision = DecisionRejected
				}
			}
		case DecisionAccepted:
			// Confirming deletion of a parent cascades deletion to its deleted subtree.
			var cascade func(cur *Node)
			cascade = func(cur *Node) {
				for _, ch := range cur.Children {
					if cm := sd.Meta[ch.ID]; cm != nil && cm.Kind == DiffDeleted {
						cm.Decision = DecisionAccepted
					}
					cascade(ch)
				}
			}
			cascade(node)
		case DecisionPending:
			// Pending deletes the node; ensure no kept deleted descendant is orphaned.
			var cascade func(cur *Node)
			cascade = func(cur *Node) {
				for _, ch := range cur.Children {
					if cm := sd.Meta[ch.ID]; cm != nil && cm.Kind == DiffDeleted && cm.Decision == DecisionRejected {
						cm.Decision = DecisionPending
					}
					cascade(ch)
				}
			}
			cascade(node)
		}

	case DiffModified:
		// Modified only toggles itself.
	}

	recomputeSheetMetrics(sd)
	sd.AfterRoot = projectSheetAfterRoot(sd)
	d.epoch++
}

// AcceptAll marks every changed node across all sheets as DecisionAccepted.
func (d *MapDiff) AcceptAll() {
	d.setAllDecisions(DecisionAccepted)
}

// RejectAll marks every changed node across all sheets as DecisionRejected.
func (d *MapDiff) RejectAll() {
	d.setAllDecisions(DecisionRejected)
}

// ResetDecisions resets every changed node across all sheets to DecisionPending.
func (d *MapDiff) ResetDecisions() {
	d.setAllDecisions(DecisionPending)
}

func (d *MapDiff) setAllDecisions(dec DiffDecision) {
	if d == nil {
		return
	}
	for i := range d.Sheets {
		sd := &d.Sheets[i]
		for _, m := range sd.Meta {
			if m != nil && m.Kind != DiffUnchanged {
				m.Decision = dec
			}
		}
		recomputeSheetMetrics(sd)
		sd.AfterRoot = projectSheetAfterRoot(sd)
	}
	d.epoch++
}

func (s *SheetDiff) allChangesRejected() bool {
	if s == nil {
		return false
	}
	hasAny := false
	for _, m := range s.Meta {
		if m == nil || m.Kind == DiffUnchanged {
			continue
		}
		hasAny = true
		if m.Decision != DecisionRejected {
			return false
		}
	}
	return hasAny
}

// ComposeMarkdown projects the current review decisions back into valid mindmap Markdown,
// preserving @pos/@map/@sheet annotations and passing unchanged sheets through verbatim.
func (d *MapDiff) ComposeMarkdown() string {
	if d == nil || len(d.Sheets) == 0 {
		return ""
	}
	type outSheet struct {
		name     string
		explicit bool
		source   string
	}
	var out []outSheet
	for i := range d.Sheets {
		sd := &d.Sheets[i]
		if !sd.HasChanges() && sd.OrigSource != "" {
			out = append(out, outSheet{
				name:     sd.Name,
				explicit: sd.hasExplicitName,
				source:   sd.OrigSource,
			})
			continue
		}
		if sd.AfterRoot == nil {
			continue
		}
		if sd.allChangesRejected() && sd.OrigSource != "" {
			out = append(out, outSheet{
				name:     sd.OldName,
				explicit: sd.oldExplicitName,
				source:   sd.OrigSource,
			})
			continue
		}
		name := sd.Name
		explicit := sd.hasExplicitName
		if name == "" && sd.OldName != "" {
			name = sd.OldName
			explicit = sd.oldExplicitName
		}
		out = append(out, outSheet{
			name:     name,
			explicit: explicit,
			source:   SerializeMarkdown(sd.AfterRoot),
		})
	}
	if len(out) == 0 {
		return ""
	}
	if len(out) == 1 && !out[0].explicit {
		return out[0].source
	}
	var b strings.Builder
	for i, s := range out {
		if i > 0 {
			b.WriteByte('\n')
		}
		if s.name != "" {
			b.WriteString(annotation(sheetPrefix, s.name))
			b.WriteByte('\n')
		} else if len(out) > 1 {
			b.WriteString(annotation(sheetPrefix, fmt.Sprintf(theme.Tr("画布 %d", "Sheet %d"), i+1)))
			b.WriteByte('\n')
		}
		b.WriteString(s.source)
	}
	return b.String()
}

// SetActiveSheet selects the active sheet index for diff viewing.
func (d *MapDiff) SetActiveSheet(idx int) {
	if d == nil || len(d.Sheets) == 0 {
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(d.Sheets) {
		idx = len(d.Sheets) - 1
	}
	d.Active = idx
}

// ActiveSheet returns the active sheet index.
func (d *MapDiff) ActiveSheet() int {
	if d == nil || len(d.Sheets) == 0 {
		return 0
	}
	if d.Active < 0 {
		return 0
	}
	if d.Active >= len(d.Sheets) {
		return len(d.Sheets) - 1
	}
	return d.Active
}

// SetViewMode switches between DiffShowChanges and DiffShowAfter.
func (d *MapDiff) SetViewMode(mode DiffViewMode) {
	if d == nil {
		return
	}
	if d.viewMode != mode {
		d.viewMode = mode
		d.epoch++
	}
}

// ViewMode returns the active diff view mode.
func (d *MapDiff) ViewMode() DiffViewMode {
	if d == nil {
		return DiffShowChanges
	}
	return d.viewMode
}

// singleLineDiffPreview collapses newlines into spaces for rendering struck-through old text cleanly.
func singleLineDiffPreview(s string) string {
	s = strings.TrimSpace(normalizeSourceNewlines(s))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\n", " ")
	return truncateRunes(s, 48)
}
