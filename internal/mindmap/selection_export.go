package mindmap

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"block/internal/theme"
)

// SelectionSnapshot describes the currently selected MindMap node(s) and their
// full descendant subtrees in a clean, AI-readable MindMap format.
type SelectionSnapshot struct {
	Key             string // stable identity key for change/dismiss tracking
	SheetName       string // active sheet name when multi-sheet or explicitly named
	NodePath        string // ancestor breadcrumb when a single non-root node is selected
	SelectedCount   int    // number of selected top-level nodes/branches
	DescendantCount int    // total descendant nodes under the selected nodes
	Markdown        string // clean MindMap markdown without opaque @map/@topic-pos annotations
	ChipLabel       string // compact composer selection chip text
	Tooltip         string // rich hover tooltip describing the selected MindMap scope
	MessageMarker   string // compact marker shown in the sent user message bubble
}

// SelectionKey returns a cheap change-detection key for the active MindMap selection
// without serializing Markdown.
func (st *BlockState) SelectionKey() (string, bool) {
	if st == nil || st.Root == nil {
		return "", false
	}
	switch st.View {
	case ViewSource:
		if st.SourceSelAnchor == st.SourceSelHead {
			return "", false
		}
		lo, hi := st.SourceSelAnchor, st.SourceSelHead
		if lo > hi {
			lo, hi = hi, lo
		}
		return fmt.Sprintf("src:%d:%d:%d", st.active, lo, hi), true

	case ViewOutline:
		if len(st.outlineRangeSet) > 0 {
			ids := make([]int, 0, len(st.outlineRangeSet))
			for id := range st.outlineRangeSet {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			var b strings.Builder
			b.WriteString("out:")
			b.WriteString(strconv.Itoa(st.active))
			for _, id := range ids {
				b.WriteByte(':')
				b.WriteString(strconv.Itoa(id))
			}
			return b.String(), true
		}
		if st.OutlineSelNodeID != 0 && st.OutlineSelStart != st.OutlineSelEnd {
			lo, hi := st.OutlineSelStart, st.OutlineSelEnd
			if lo > hi {
				lo, hi = hi, lo
			}
			return fmt.Sprintf("outsel:%d:%d:%d:%d", st.active, st.OutlineSelNodeID, lo, hi), true
		}
		return "", false

	default: // ViewMap
		if st.hasMultiSelect() {
			ids := make([]int, 0, len(st.SelectedIDs))
			for id := range st.SelectedIDs {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			var b strings.Builder
			b.WriteString("mapm:")
			b.WriteString(strconv.Itoa(st.active))
			for _, id := range ids {
				b.WriteByte(':')
				b.WriteString(strconv.Itoa(id))
			}
			return b.String(), true
		}
		if st.SelectedID == 0 || st.canvasNode(st.SelectedID) == nil {
			return "", false
		}
		return fmt.Sprintf("map:%d:%d", st.active, st.SelectedID), true
	}
}

// ExportSelectionSnapshot builds an AI-ready MindMap selection snapshot containing
// the selected node(s) and all of their descendants.
func (st *BlockState) ExportSelectionSnapshot() (SelectionSnapshot, bool) {
	if st == nil || st.Root == nil {
		return SelectionSnapshot{}, false
	}
	key, ok := st.SelectionKey()
	if !ok {
		return SelectionSnapshot{}, false
	}
	sheetLabel := st.activeSheetLabelForAI()

	if st.View == ViewSource {
		src := st.sheetSource()
		runes := []rune(src)
		lo, hi := st.SourceSelAnchor, st.SourceSelHead
		if lo > hi {
			lo, hi = hi, lo
		}
		lo = clampInt(lo, 0, len(runes))
		hi = clampInt(hi, lo, len(runes))
		if hi <= lo {
			return SelectionSnapshot{}, false
		}
		selected := stripMindMapAnnotations(string(runes[lo:hi]))
		if strings.TrimSpace(selected) == "" {
			return SelectionSnapshot{}, false
		}
		firstLine := compactNodeTitle(selected)
		chip := firstLine
		if chip == "" {
			chip = theme.Tr("思维导图源码片段", "Mind map source")
		}
		tooltip := theme.Tr("思维导图源码", "Mind map source")
		if sheetLabel != "" {
			tooltip += " · " + sheetLabel
		}
		if firstLine != "" {
			tooltip += " · " + truncateRunes(firstLine, 48)
		}
		return SelectionSnapshot{
			Key:           key,
			SheetName:     sheetLabel,
			Markdown:      selected,
			ChipLabel:     truncateRunes(chip, 36),
			Tooltip:       tooltip,
			MessageMarker: theme.Tr("思维导图：", "Mind map: ") + truncateRunes(chip, 14),
		}, true
	}

	var nodes []*Node
	if st.View == ViewOutline {
		if len(st.outlineRangeSet) > 0 {
			nodes = st.outlineRangeTops(st.outlineActiveRoot())
		} else if st.OutlineSelNodeID != 0 && st.OutlineSelStart != st.OutlineSelEnd {
			if n := st.Root.FindByID(st.OutlineSelNodeID); n != nil && !n.Virtual {
				nodes = []*Node{n}
			}
		}
	} else {
		nodes = st.topLevelSelectedNodes()
	}
	if len(nodes) == 0 {
		return SelectionSnapshot{}, false
	}

	var mdParts []string
	totalDesc := 0
	for _, n := range nodes {
		if n == nil || n.Virtual {
			continue
		}
		mdParts = append(mdParts, serializeSubtreeCleanForAI(n))
		totalDesc += n.DescendantCount()
	}
	if len(mdParts) == 0 {
		return SelectionSnapshot{}, false
	}
	md := strings.Join(mdParts, "\n")

	var nodePath string
	if len(nodes) == 1 && !nodes[0].IsTopic() {
		nodePath = buildNodeBreadcrumb(nodes[0])
	}

	firstTitle := compactNodeTitle(nodes[0].Text)
	if firstTitle == "" {
		firstTitle = theme.Tr("未命名节点", "Untitled node")
	}

	var chipLabel string
	if len(nodes) == 1 {
		if totalDesc > 0 {
			chipLabel = fmt.Sprintf(theme.Tr("%s · +%d 子节点", "%s · +%d children"), firstTitle, totalDesc)
		} else {
			chipLabel = firstTitle
		}
	} else {
		shortFirst := truncateRunes(firstTitle, 12)
		if totalDesc > 0 {
			chipLabel = fmt.Sprintf(theme.Tr("%s 等 %d 节点 · +%d 子节点", "%s +%d nodes · +%d children"), shortFirst, len(nodes), totalDesc)
		} else {
			chipLabel = fmt.Sprintf(theme.Tr("%s 等 %d 个节点", "%s +%d nodes"), shortFirst, len(nodes))
		}
	}

	var tipParts []string
	tipHeader := theme.Tr("思维导图", "Mind map")
	if sheetLabel != "" {
		tipHeader += " · " + sheetLabel
	}
	tipParts = append(tipParts, tipHeader)
	if len(nodes) == 1 {
		if totalDesc > 0 {
			tipParts = append(tipParts, fmt.Sprintf(theme.Tr("%s（含 %d 个子节点）", "%s (%d descendants)"), truncateRunes(firstTitle, 36), totalDesc))
		} else {
			tipParts = append(tipParts, truncateRunes(firstTitle, 40))
		}
		if nodePath != "" {
			tipParts = append(tipParts, theme.Tr("路径：", "Path: ")+truncateRunes(nodePath, 60))
		}
	} else {
		names := make([]string, 0, min(len(nodes), 3))
		for i := 0; i < len(nodes) && i < 3; i++ {
			t := compactNodeTitle(nodes[i].Text)
			if t == "" {
				t = theme.Tr("未命名节点", "Untitled")
			}
			names = append(names, truncateRunes(t, 16))
		}
		joined := strings.Join(names, "、")
		if len(nodes) > 3 {
			joined += "…"
		}
		if totalDesc > 0 {
			tipParts = append(tipParts, fmt.Sprintf(theme.Tr("已选 %d 个节点（含 %d 个子节点）：%s", "%d nodes selected (%d descendants): %s"), len(nodes), totalDesc, joined))
		} else {
			tipParts = append(tipParts, fmt.Sprintf(theme.Tr("已选 %d 个节点：%s", "%d nodes selected: %s"), len(nodes), joined))
		}
	}

	var msgMarker string
	if len(nodes) == 1 {
		msgMarker = theme.Tr("思维导图：", "Mind map: ") + truncateRunes(firstTitle, 14)
	} else {
		msgMarker = fmt.Sprintf(theme.Tr("思维导图：%s 等%d项", "Mind map: %s +%d"), truncateRunes(firstTitle, 10), len(nodes))
	}

	return SelectionSnapshot{
		Key:             key,
		SheetName:       sheetLabel,
		NodePath:        nodePath,
		SelectedCount:   len(nodes),
		DescendantCount: totalDesc,
		Markdown:        md,
		ChipLabel:       chipLabel,
		Tooltip:         strings.Join(tipParts, "\n"),
		MessageMarker:   msgMarker,
	}, true
}

func (st *BlockState) activeSheetLabelForAI() string {
	if len(st.sheets) == 0 || st.active < 0 || st.active >= len(st.sheets) {
		return ""
	}
	if len(st.sheets) > 1 || strings.TrimSpace(st.sheets[st.active].Name) != "" {
		return st.sheetName(st.active)
	}
	return ""
}

// serializeSubtreeCleanForAI serializes n and all of its descendants (including
// currently folded branches) as clean Block MindMap Markdown without opaque
// <!-- @map ... --> or <!-- @topic-pos ... --> annotations.
func serializeSubtreeCleanForAI(n *Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var writeCleanNode func(cur *Node, marker string, depth int)
	writeCleanNode = func(cur *Node, marker string, depth int) {
		if depth > 0 {
			b.WriteString(strings.Repeat("  ", depth))
		}
		b.WriteString(marker)
		if cur.Task != nil {
			if *cur.Task {
				b.WriteString(" [x]")
			} else {
				b.WriteString(" [ ]")
			}
		}
		if text := formatNodeText(cur); text != "" {
			b.WriteByte(' ')
			b.WriteString(text)
		}
		b.WriteByte('\n')
		nextDepth := depth + 1
		if marker == "#" {
			nextDepth = 0
		}
		for _, ch := range cur.Children {
			writeCleanNode(ch, "-", nextDepth)
		}
	}
	if n.IsTopic() {
		writeCleanNode(n, "#", 0)
	} else {
		writeCleanNode(n, "-", 0)
	}
	return strings.TrimRight(b.String(), "\n")
}

func buildNodeBreadcrumb(n *Node) string {
	if n == nil {
		return ""
	}
	var parts []string
	for cur := n; cur != nil && !cur.Virtual; cur = cur.Parent {
		t := compactNodeTitle(cur.Text)
		if t == "" {
			t = theme.Tr("未命名节点", "Untitled")
		}
		parts = append(parts, t)
	}
	slices.Reverse(parts)
	return strings.Join(parts, " > ")
}

func compactNodeTitle(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.Join(strings.Fields(s), " ")
}

func stripMindMapAnnotations(src string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		cleaned, _ := splitDecoration(line)
		cleaned = stripTopicPos(cleaned)
		if strings.HasPrefix(strings.TrimSpace(cleaned), sheetPrefix) {
			continue
		}
		out = append(out, cleaned)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
