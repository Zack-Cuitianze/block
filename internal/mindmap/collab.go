package mindmap

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// PeerSelection carries a remote collaborator's live mind-map target and status.
type PeerSelection struct {
	ClientID string
	Name     string
	Target   string
	Color    ui.Color
	ColorHex string
	Editing  bool
	ReadOnly bool
}

// PeerNodePresence is one resolved collaborator anchored on a visible mind-map node.
type PeerNodePresence struct {
	PeerSelection
	Mode       string // "map", "edit", "link", "drag", "out", "outedit", "src"
	SelAnchor  int    // rune offset inside node text (when Mode == "outedit")
	SelHead    int
	HasTextPos bool
	FoldedHint bool // true when bubbled up from a collapsed descendant
}

// TargetSummary describes a collaborator's resolved sheet, mode, and node label.
type TargetSummary struct {
	SheetIdx   int
	SheetName  string
	SheetCount int
	Mode       string // "map", "edit", "link", "drag", "out", "outedit", "src", "canvas"
	NodeText   string
	HasNode    bool
}

type parsedMindMapTarget struct {
	mode       string
	paths      []string
	selAnchor  int
	selHead    int
	hasTextPos bool
}

func parseMindMapTargetWithSheet(target string) (int, parsedMindMapTarget, bool) {
	sheetIdx := 0
	if rest, ok := strings.CutPrefix(target, "mm:sheet:"); ok {
		raw, body, hasBody := strings.Cut(rest, ":")
		if !hasBody {
			return 0, parsedMindMapTarget{}, false
		}
		i, err := strconv.Atoi(raw)
		if err != nil || i < 0 {
			return 0, parsedMindMapTarget{}, false
		}
		sheetIdx = i
		target = "mm:" + body
	}
	parsed, ok := parseMindMapTarget(target)
	if !ok {
		return 0, parsedMindMapTarget{}, false
	}
	return sheetIdx, parsed, true
}

// ParseTargetMode extracts the semantic mind-map mode ("map", "edit", "outedit",
// "link", "drag", "src", "out", "canvas") regardless of whether a sheet prefix is present.
func ParseTargetMode(target string) (string, bool) {
	_, parsed, ok := parseMindMapTargetWithSheet(target)
	if !ok {
		return "", false
	}
	return parsed.mode, true
}

func parseMindMapTarget(target string) (parsedMindMapTarget, bool) {
	rest, ok := strings.CutPrefix(target, "mm:")
	if !ok || rest == "" {
		return parsedMindMapTarget{}, false
	}
	var out parsedMindMapTarget
	switch {
	case rest == "canvas":
		out.mode = "canvas"
		return out, true
	case strings.HasPrefix(rest, "src:"):
		out.mode = "src"
		body := strings.TrimPrefix(rest, "src:")
		parts := strings.SplitN(body, ":", 3)
		if len(parts) >= 2 {
			a, errA := strconv.Atoi(parts[0])
			h, errH := strconv.Atoi(parts[1])
			if errA == nil && errH == nil && a >= 0 && h >= 0 {
				out.selAnchor, out.selHead, out.hasTextPos = a, h, true
			}
		}
		if len(parts) == 3 && parts[2] != "" {
			out.paths = strings.Split(parts[2], ",")
		}
		return out, true
	case strings.HasPrefix(rest, "outedit:"):
		out.mode = "outedit"
		body := strings.TrimPrefix(rest, "outedit:")
		parts := strings.SplitN(body, ":", 3)
		if len(parts) >= 1 && parts[0] != "" {
			out.paths = []string{parts[0]}
		}
		if len(parts) == 3 {
			a, errA := strconv.Atoi(parts[1])
			h, errH := strconv.Atoi(parts[2])
			if errA == nil && errH == nil && a >= 0 && h >= 0 {
				out.selAnchor, out.selHead, out.hasTextPos = a, h, true
			}
		}
		return out, len(out.paths) > 0
	case strings.HasPrefix(rest, "edit:"):
		out.mode = "edit"
		out.paths = strings.Split(strings.TrimPrefix(rest, "edit:"), ",")
		return out, len(out.paths) > 0
	case strings.HasPrefix(rest, "link:"):
		out.mode = "link"
		out.paths = strings.Split(strings.TrimPrefix(rest, "link:"), ",")
		return out, len(out.paths) > 0
	case strings.HasPrefix(rest, "drag:"):
		out.mode = "drag"
		out.paths = strings.Split(strings.TrimPrefix(rest, "drag:"), ",")
		return out, len(out.paths) > 0
	case strings.HasPrefix(rest, "out:"):
		out.mode = "out"
		out.paths = strings.Split(strings.TrimPrefix(rest, "out:"), ",")
		return out, len(out.paths) > 0
	case strings.HasPrefix(rest, "map:"):
		out.mode = "map"
		out.paths = strings.Split(strings.TrimPrefix(rest, "map:"), ",")
		return out, len(out.paths) > 0
	default:
		// Backward-compatible legacy format: "mm:0.1,0.2"
		out.mode = "map"
		out.paths = strings.Split(rest, ",")
		return out, len(out.paths) > 0
	}
}

// nodePathOf returns the dot-separated zero-based path from Topics(root) to nodeID.
func nodePathOf(root *Node, nodeID int) string {
	if root == nil || nodeID == 0 {
		return ""
	}
	var found string
	var visit func([]*Node, []byte)
	visit = func(nodes []*Node, prefix []byte) {
		for i, n := range nodes {
			if found != "" {
				return
			}
			path := strconv.AppendInt(prefix, int64(i), 10)
			if n.ID == nodeID {
				found = string(path)
				return
			}
			if len(n.Children) > 0 {
				visit(n.Children, append(path, '.'))
			}
		}
	}
	var buf [64]byte
	visit(Topics(root), buf[:0])
	return found
}

// sourceOffsetToNodePath maps a rune cursor offset in MindMap Markdown source to the matching node path.
func sourceOffsetToNodePath(src string, root *Node, runeOff int) string {
	if root == nil || src == "" {
		return ""
	}
	// Determine 0-based line index of runeOff.
	lineIdx := 0
	rCount := 0
	for _, r := range src {
		if rCount >= runeOff {
			break
		}
		if r == '\n' {
			lineIdx++
		}
		rCount++
	}
	lines := strings.Split(src, "\n")
	if lineIdx >= len(lines) {
		lineIdx = len(lines) - 1
	}
	// Count non-empty content lines up to lineIdx (skipping blank lines), matching tree pre-order.
	ordinal := -1
	for i := 0; i <= lineIdx; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			ordinal++
		}
	}
	if ordinal < 0 {
		ordinal = 0
	}
	cur := 0
	var matched string
	var last string
	var visit func([]*Node, []byte)
	visit = func(nodes []*Node, prefix []byte) {
		for i, n := range nodes {
			if matched != "" {
				return
			}
			path := strconv.AppendInt(prefix, int64(i), 10)
			pStr := string(path)
			last = pStr
			if cur == ordinal {
				matched = pStr
				return
			}
			cur++
			if len(n.Children) > 0 {
				visit(n.Children, append(path, '.'))
			}
		}
	}
	var buf [64]byte
	visit(Topics(root), buf[:0])
	if matched != "" {
		return matched
	}
	return last
}

// nodePathToSourceLine finds the 0-based source line index corresponding to a node path.
func nodePathToSourceLine(src string, root *Node, targetPath string) int {
	if root == nil || src == "" || targetPath == "" {
		return -1
	}
	ordinal := -1
	cur := 0
	var visit func([]*Node, []byte)
	visit = func(nodes []*Node, prefix []byte) {
		for i, n := range nodes {
			if ordinal >= 0 {
				return
			}
			path := strconv.AppendInt(prefix, int64(i), 10)
			if string(path) == targetPath {
				ordinal = cur
				return
			}
			cur++
			if len(n.Children) > 0 {
				visit(n.Children, append(path, '.'))
			}
		}
	}
	var buf [64]byte
	visit(Topics(root), buf[:0])
	if ordinal < 0 {
		return -1
	}
	seen := 0
	for i, line := range strings.Split(src, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if seen == ordinal {
			return i
		}
		seen++
	}
	return -1
}

// CollabTarget encodes the local user's mind-map view mode, fine-grained node/source selection,
// and active editing state so all three views (Map / Outline / Source) stay mutually visible.
func (st *BlockState) CollabTarget() (string, bool) {
	target, editing := st.localCollabTarget()
	if target != "" && st.active != 0 {
		return fmt.Sprintf("mm:sheet:%d:%s", st.active, strings.TrimPrefix(target, "mm:")), editing
	}
	return target, editing
}

// Keep the original wire format for sheet zero. Identical node paths on
// different sheets must never highlight or focus each other.
func (st *BlockState) sheetPeers(peers []PeerSelection) []PeerSelection {
	if len(peers) == 0 {
		return nil
	}
	out := make([]PeerSelection, 0, len(peers))
	for _, p := range peers {
		index := 0
		if rest, ok := strings.CutPrefix(p.Target, "mm:sheet:"); ok {
			raw, body, ok := strings.Cut(rest, ":")
			i, err := strconv.Atoi(raw)
			if !ok || err != nil || i < 0 {
				continue
			}
			index = i
			p.Target = "mm:" + body
		}
		if index == st.active {
			out = append(out, p)
		}
	}
	return out
}

// peersBySheet groups all collaborator selections in this mind map by 0-based sheet index.
func (st *BlockState) peersBySheet(peers []PeerSelection) map[int][]PeerSelection {
	if len(peers) == 0 {
		return nil
	}
	out := make(map[int][]PeerSelection)
	for _, p := range peers {
		idx := 0
		if rest, ok := strings.CutPrefix(p.Target, "mm:sheet:"); ok {
			raw, _, hasBody := strings.Cut(rest, ":")
			i, err := strconv.Atoi(raw)
			if !hasBody || err != nil || i < 0 {
				continue
			}
			idx = i
		}
		if len(st.sheets) > 0 && idx >= len(st.sheets) {
			idx = len(st.sheets) - 1
		}
		out[idx] = append(out[idx], p)
	}
	return out
}

func formatNodeSummaryText(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", " "), "\n", " "))
	if s == "" {
		return ""
	}
	return truncateRunes(s, 14)
}

func defaultSheetLabel(i int) string {
	return fmt.Sprintf(theme.Tr("画布 %d", "Sheet %d"), i+1)
}

// resolveExactNodeByPath walks the exact dot path ignoring fold state.
func resolveExactNodeByPath(root *Node, path string) *Node {
	if root == nil || path == "" {
		return nil
	}
	nodes := Topics(root)
	var cur *Node
	for _, part := range strings.Split(path, ".") {
		i, err := strconv.ParseUint(part, 10, 31)
		if err != nil || int(i) >= len(nodes) {
			return nil
		}
		cur = nodes[i]
		nodes = cur.Children
	}
	return cur
}

func (st *BlockState) sheetRootForSummary(idx int) *Node {
	if st == nil || idx < 0 || idx >= len(st.sheets) {
		return nil
	}
	if idx == st.active && st.Root != nil {
		return st.Root
	}
	src := st.sheets[idx].Source
	if st.sheetRootCache != nil {
		if cached, ok := st.sheetRootCache[src]; ok {
			return cached
		}
	}
	root := ParseMarkdown(src)
	if st.sheetRootCache == nil {
		st.sheetRootCache = make(map[string]*Node, len(st.sheets))
	} else if len(st.sheetRootCache) > 32 {
		clear(st.sheetRootCache)
	}
	st.sheetRootCache[src] = root
	return root
}

// DescribeTarget resolves a mind-map collab target into human-readable sheet + node labels using live BlockState.
func (st *BlockState) DescribeTarget(target string) (TargetSummary, bool) {
	if st == nil || len(st.sheets) == 0 {
		return TargetSummary{}, false
	}
	sheetIdx, parsed, ok := parseMindMapTargetWithSheet(target)
	if !ok {
		if target == "" {
			return TargetSummary{
				SheetIdx:   0,
				SheetName:  st.sheetName(0),
				SheetCount: len(st.sheets),
				Mode:       "canvas",
			}, true
		}
		return TargetSummary{}, false
	}
	if sheetIdx >= len(st.sheets) {
		sheetIdx = len(st.sheets) - 1
	}
	sum := TargetSummary{
		SheetIdx:   sheetIdx,
		SheetName:  st.sheetName(sheetIdx),
		SheetCount: len(st.sheets),
		Mode:       parsed.mode,
	}
	if len(parsed.paths) > 0 {
		root := st.sheetRootForSummary(sheetIdx)
		n := resolveExactNodeByPath(root, parsed.paths[0])
		if n == nil {
			n, _ = resolveNodeByPath(root, parsed.paths[0])
		}
		if n != nil {
			if txt := formatNodeSummaryText(n.Text); txt != "" {
				sum.NodeText = txt
				sum.HasNode = true
			}
		}
	}
	return sum, true
}

// DescribeTarget resolves a mind-map collab target directly from raw Markdown block source.
func DescribeTarget(source, target string) (TargetSummary, bool) {
	sheets := splitSheets(source)
	if len(sheets) == 0 {
		return TargetSummary{}, false
	}
	sheetIdx, parsed, ok := parseMindMapTargetWithSheet(target)
	if !ok {
		if target == "" {
			name := sheets[0].Name
			if name == "" {
				name = defaultSheetLabel(0)
			}
			return TargetSummary{
				SheetIdx:   0,
				SheetName:  name,
				SheetCount: len(sheets),
				Mode:       "canvas",
			}, true
		}
		return TargetSummary{}, false
	}
	if sheetIdx >= len(sheets) {
		sheetIdx = len(sheets) - 1
	}
	name := sheets[sheetIdx].Name
	if name == "" {
		name = defaultSheetLabel(sheetIdx)
	}
	sum := TargetSummary{
		SheetIdx:   sheetIdx,
		SheetName:  name,
		SheetCount: len(sheets),
		Mode:       parsed.mode,
	}
	if len(parsed.paths) > 0 {
		root := ParseMarkdown(sheets[sheetIdx].Source)
		n := resolveExactNodeByPath(root, parsed.paths[0])
		if n == nil {
			n, _ = resolveNodeByPath(root, parsed.paths[0])
		}
		if n != nil {
			if txt := formatNodeSummaryText(n.Text); txt != "" {
				sum.NodeText = txt
				sum.HasNode = true
			}
		}
	}
	return sum, true
}

func (st *BlockState) localCollabTarget() (string, bool) {
	if st == nil || st.Root == nil || (!st.lastHasFocus && !st.lastInlineFocused && !st.Fullscreen) {
		return "", false
	}
	switch st.View {
	case ViewSource:
		a, h := max(st.SourceSelAnchor, 0), max(st.SourceSelHead, 0)
		nodePath := sourceOffsetToNodePath(st.sheetSource(), st.Root, h)
		editing := st.SourceComposing || !st.lastSourceEditAt.IsZero() && time.Since(st.lastSourceEditAt) < 2500*time.Millisecond
		if nodePath != "" {
			return fmt.Sprintf("mm:src:%d:%d:%s", a, h, nodePath), editing
		}
		return fmt.Sprintf("mm:src:%d:%d", a, h), editing

	case ViewOutline:
		if len(st.outlineRangeSet) > 1 {
			paths := st.encodeSelectedPaths(st.OutlineFocusID, st.outlineRangeSet)
			if paths != "" {
				return "mm:out:" + paths, false
			}
		}
		if st.OutlineFocusID != 0 {
			if p := nodePathOf(st.Root, st.OutlineFocusID); p != "" {
				editing := st.OutlineComposing || !st.lastOutlineEditAt.IsZero() && time.Since(st.lastOutlineEditAt) < 2500*time.Millisecond
				if st.OutlineSelNodeID == st.OutlineFocusID {
					if editing {
						return fmt.Sprintf("mm:outedit:%s:%d:%d", p, max(st.OutlineSelStart, 0), max(st.OutlineSelEnd, 0)), true
					}
					return fmt.Sprintf("mm:out:%s", p), false
				}
				if editing {
					return "mm:outedit:" + p, true
				}
				return "mm:out:" + p, false
			}
		}
		return "mm:canvas", false

	default: // ViewMap
		if st.EditingID != 0 {
			if p := nodePathOf(st.Root, st.EditingID); p != "" {
				return "mm:edit:" + p, true
			}
		}
		if st.ComposeText != "" && st.SelectedID != 0 {
			if p := nodePathOf(st.Root, st.SelectedID); p != "" {
				return "mm:edit:" + p, true
			}
		}
		if st.LinkNodeID != 0 {
			if p := nodePathOf(st.Root, st.LinkNodeID); p != "" {
				return "mm:link:" + p, true
			}
		}
		if st.DragActive && st.DragNodeID != 0 {
			if p := nodePathOf(st.Root, st.DragNodeID); p != "" {
				return "mm:drag:" + p, true
			}
		}
		if st.TopicDragActive && st.TopicDragID != 0 {
			if p := nodePathOf(st.Root, st.TopicDragID); p != "" {
				return "mm:drag:" + p, true
			}
		}
		paths := st.encodeSelectedPaths(st.SelectedID, st.SelectedIDs)
		if paths != "" {
			return "mm:map:" + paths, false
		}
		return "mm:canvas", false
	}
}

func (st *BlockState) encodeSelectedPaths(primary int, selected map[int]bool) string {
	if st == nil || st.Root == nil || (primary == 0 && len(selected) == 0) {
		return ""
	}
	var out strings.Builder
	var visit func([]*Node, []byte)
	visit = func(nodes []*Node, prefix []byte) {
		for i, n := range nodes {
			if len(selected) == 0 && out.Len() > 0 {
				return
			}
			path := strconv.AppendInt(prefix, int64(i), 10)
			if n.ID == primary || selected[n.ID] {
				if out.Len() > 0 {
					out.WriteByte(',')
				}
				out.Write(path)
			}
			if len(n.Children) > 0 {
				visit(n.Children, append(path, '.'))
			}
		}
	}
	var buf [64]byte
	visit(Topics(st.Root), buf[:0])
	return out.String()
}

// resolveNodeByPath locates the target node by dot path, and if an ancestor is folded,
// returns the nearest visible folded ancestor with folded=true so presence never vanishes.
func resolveNodeByPath(root *Node, path string) (node *Node, folded bool) {
	if root == nil || path == "" {
		return nil, false
	}
	nodes := Topics(root)
	var cur *Node
	parts := strings.Split(path, ".")
	for idx, part := range parts {
		i, err := strconv.ParseUint(part, 10, 31)
		if err != nil || int(i) >= len(nodes) {
			return cur, cur != nil
		}
		cur = nodes[i]
		if cur.Folded && idx < len(parts)-1 {
			return cur, true
		}
		nodes = cur.Children
	}
	return cur, false
}

// FocusPeerTarget switches sheets if needed and centers the canvas or focuses the outline row for a remote collaborator's target.
func (st *BlockState) FocusPeerTarget(target string) bool {
	if st == nil || st.Root == nil {
		return false
	}
	sheetIdx, parsed, ok := parseMindMapTargetWithSheet(target)
	if !ok {
		return false
	}
	switched := false
	if len(st.sheets) > 0 && sheetIdx >= 0 && sheetIdx < len(st.sheets) && sheetIdx != st.active {
		st.saveViewport()
		st.activate(sheetIdx)
		switched = true
	}
	if len(parsed.paths) == 0 {
		if switched {
			st.AutoFitPending = true
			return true
		}
		return false
	}
	// Walk full path and expand folded ancestors so the collaborator's node is revealed.
	nodes := Topics(st.Root)
	var targetNode *Node
	for _, part := range strings.Split(parsed.paths[0], ".") {
		i, err := strconv.ParseUint(part, 10, 31)
		if err != nil || int(i) >= len(nodes) {
			break
		}
		targetNode = nodes[i]
		if targetNode.Folded {
			targetNode.Folded = false
		}
		nodes = targetNode.Children
	}
	if targetNode == nil {
		return switched
	}
	st.SelectedID = targetNode.ID
	st.SelectedIDs = nil
	st.EnsureVisiblePending = true
	if st.View == ViewOutline {
		st.OutlineFocusID = targetNode.ID
		st.OutlineFocusPending = true
	}
	return true
}

func resolvePeerPresences(root *Node, peers []PeerSelection) map[int][]PeerNodePresence {
	if root == nil || len(peers) == 0 {
		return nil
	}
	out := make(map[int][]PeerNodePresence)
	for _, peer := range peers {
		parsed, ok := parseMindMapTarget(peer.Target)
		if !ok || len(parsed.paths) == 0 {
			continue
		}
		seenNode := make(map[int]bool)
		for _, path := range parsed.paths {
			n, folded := resolveNodeByPath(root, path)
			if n == nil || seenNode[n.ID] {
				continue
			}
			seenNode[n.ID] = true
			if len(out[n.ID]) < 4 {
				out[n.ID] = append(out[n.ID], PeerNodePresence{
					PeerSelection: peer,
					Mode:          parsed.mode,
					SelAnchor:     parsed.selAnchor,
					SelHead:       parsed.selHead,
					HasTextPos:    parsed.hasTextPos,
					FoldedHint:    folded,
				})
			}
		}
	}
	return out
}

func mindMapPeerModeHint(p PeerNodePresence) string {
	if p.FoldedHint {
		if p.Editing || p.Mode == "edit" || p.Mode == "outedit" {
			return theme.Tr("分支内编辑", "Editing inside")
		}
		return theme.Tr("折叠分支内", "Inside branch")
	}
	switch p.Mode {
	case "edit":
		return theme.Tr("编辑中 · 已锁定", "Editing · Locked")
	case "outedit":
		return theme.Tr("大纲编辑 · 已锁定", "Outline · Locked")
	case "link":
		return theme.Tr("编辑链接 · 已锁定", "Link · Locked")
	case "drag":
		return theme.Tr("拖拽中 · 已锁定", "Moving · Locked")
	case "src":
		if p.Editing {
			return theme.Tr("源码·编辑中", "Source · editing")
		}
		return theme.Tr("源码", "Source")
	case "out":
		if p.Editing {
			return theme.Tr("大纲·编辑中", "Outline · editing")
		}
		return theme.Tr("大纲", "Outline")
	default:
		if p.Editing {
			return theme.Tr("编辑中", "Editing")
		}
		if p.ReadOnly {
			return theme.Tr("只读", "View")
		}
		return ""
	}
}

func mindMapPeerDisplayName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return theme.Tr("协作者", "Collaborator")
	}
	return truncateRunes(name, 12)
}

func mindMapPulseFactor(now time.Time) float32 {
	phase := float64(now.UnixMilli()%1200) / 1200.0 * 2.0 * math.Pi
	return float32(0.5 + 0.5*math.Sin(phase))
}

func isMindMapPeerActivelyEditing(p PeerNodePresence) bool {
	return p.Editing || p.Mode == "edit" || p.Mode == "outedit" || p.Mode == "link" || p.Mode == "drag"
}

// isMindMapPeerLocking reports whether a remote peer currently holds an exclusive node-level edit lock.
func isMindMapPeerLocking(p PeerNodePresence) bool {
	if p.ReadOnly {
		return false
	}
	return p.Mode == "edit" || p.Mode == "outedit" || p.Mode == "link" || p.Mode == "drag"
}

// isMindMapPeerTargetLocking reports whether a raw PeerSelection holds a node-level lock on any sheet.
func isMindMapPeerTargetLocking(p PeerSelection) bool {
	if p.ReadOnly {
		return false
	}
	_, parsed, ok := parseMindMapTargetWithSheet(p.Target)
	if !ok {
		return false
	}
	return parsed.mode == "edit" || parsed.mode == "outedit" || parsed.mode == "link" || parsed.mode == "drag"
}

// refreshPeerLocks builds the active-sheet node lock table from remote peers and yields
// local editing deterministically if both sides entered the same node simultaneously.
func (st *BlockState) refreshPeerLocks(currentSheetPeers []PeerSelection, localClientID string, now time.Time, cb Callbacks) {
	if st == nil {
		return
	}
	if st.Root == nil || len(currentSheetPeers) == 0 {
		if len(st.peerNodeLocks) > 0 {
			clear(st.peerNodeLocks)
		}
		return
	}
	if st.peerNodeLocks == nil {
		st.peerNodeLocks = make(map[int]PeerNodePresence)
	} else {
		clear(st.peerNodeLocks)
	}
	for _, peer := range currentSheetPeers {
		if peer.ReadOnly {
			continue
		}
		parsed, ok := parseMindMapTarget(peer.Target)
		if !ok || len(parsed.paths) == 0 {
			continue
		}
		pres := PeerNodePresence{
			PeerSelection: peer,
			Mode:          parsed.mode,
			SelAnchor:     parsed.selAnchor,
			SelHead:       parsed.selHead,
			HasTextPos:    parsed.hasTextPos,
		}
		if !isMindMapPeerLocking(pres) {
			continue
		}
		for _, path := range parsed.paths {
			n := resolveExactNodeByPath(st.Root, path)
			if n == nil {
				continue
			}
			prev, exists := st.peerNodeLocks[n.ID]
			if !exists || (peer.ClientID != "" && peer.ClientID < prev.ClientID) {
				st.peerNodeLocks[n.ID] = pres
			}
		}
	}
	if len(st.peerNodeLocks) == 0 {
		return
	}
	// Deterministic concurrent-edit tie-breaker: lower ClientID retains the lock;
	// higher ClientID (or unknown local ID) yields cleanly to prevent conflicts.
	shouldYield := func(lock PeerNodePresence) bool {
		if localClientID == "" || lock.ClientID == "" {
			return true
		}
		return localClientID > lock.ClientID
	}
	if st.EditingID != 0 {
		if lock, ok := st.peerNodeLocks[st.EditingID]; ok && shouldYield(lock) {
			st.finishEdit(false, cb)
			st.notifyNodeLocked(now, lock)
		}
	}
	if st.LinkNodeID != 0 {
		if lock, ok := st.peerNodeLocks[st.LinkNodeID]; ok && shouldYield(lock) {
			st.LinkNodeID = 0
			st.LinkFocusPending = false
			st.LinkComposing = false
			st.LinkBrokenNotice = false
			st.LinkHandle.CancelFocus()
			st.notifyNodeLocked(now, lock)
		}
	}
	if st.DragNodeID != 0 {
		if n := st.Root.FindByID(st.DragNodeID); n != nil {
			if lock, ok := st.lockedInSubtree(n); ok && shouldYield(lock) {
				st.resetDrag()
				st.notifyNodeLocked(now, lock)
			}
		}
	}
	if st.TopicDragID != 0 {
		if n := st.Root.FindByID(st.TopicDragID); n != nil {
			if lock, ok := st.lockedInSubtree(n); ok && shouldYield(lock) {
				st.endTopicDrag(false, cb)
				st.notifyNodeLocked(now, lock)
			}
		}
	}
}

func (st *BlockState) lockedByPeer(nodeID int) (PeerNodePresence, bool) {
	if st == nil || nodeID == 0 || len(st.peerNodeLocks) == 0 {
		return PeerNodePresence{}, false
	}
	lock, ok := st.peerNodeLocks[nodeID]
	return lock, ok
}

func (st *BlockState) lockedInSubtree(n *Node) (PeerNodePresence, bool) {
	if st == nil || n == nil || len(st.peerNodeLocks) == 0 {
		return PeerNodePresence{}, false
	}
	if lock, ok := st.peerNodeLocks[n.ID]; ok {
		return lock, true
	}
	for _, ch := range n.Children {
		if lock, ok := st.lockedInSubtree(ch); ok {
			return lock, true
		}
	}
	return PeerNodePresence{}, false
}

func (st *BlockState) lockedInSelection(includeSubtree bool) (PeerNodePresence, bool) {
	if st == nil || len(st.peerNodeLocks) == 0 {
		return PeerNodePresence{}, false
	}
	for _, n := range st.selection() {
		if includeSubtree {
			if lock, ok := st.lockedInSubtree(n); ok {
				return lock, true
			}
		} else if lock, ok := st.lockedByPeer(n.ID); ok {
			return lock, true
		}
	}
	return PeerNodePresence{}, false
}

func (st *BlockState) lockedSheetPeer(sheetIdx int) (PeerSelection, bool) {
	if st == nil || len(st.allSheetPeers) == 0 {
		return PeerSelection{}, false
	}
	for _, p := range st.allSheetPeers[sheetIdx] {
		if isMindMapPeerTargetLocking(p) {
			return p, true
		}
	}
	return PeerSelection{}, false
}

func (st *BlockState) notifyNodeLocked(now time.Time, lock PeerNodePresence) {
	if st == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	name := mindMapPeerDisplayName(lock.Name)
	var msg string
	switch lock.Mode {
	case "drag":
		msg = fmt.Sprintf(theme.Tr("%s 正在拖拽此节点，已锁定", "%s is moving this node (locked)"), name)
	case "link":
		msg = fmt.Sprintf(theme.Tr("%s 正在编辑此节点链接，已锁定", "%s is editing this node's link (locked)"), name)
	default:
		msg = fmt.Sprintf(theme.Tr("%s 正在编辑此节点，已锁定", "%s is editing this node (locked)"), name)
	}
	st.showNotice(now, msg)
}

// paintMiniLockIcon draws a crisp padlock glyph using ui.Painter primitives.
func paintMiniLockIcon(p *ui.Painter, x, y, size float32, col ui.Color) {
	if p == nil || size <= 2 {
		return
	}
	bw := size * 0.78
	bh := size * 0.54
	bx := x + (size-bw)*0.5
	by := y + size - bh
	sw := size * 0.48
	sh := size * 0.46
	sx := x + (size-sw)*0.5
	sy := y + 0.5
	stroke := max(size*0.14, 1.1)
	p.Stroke(ui.Rect{X: sx, Y: sy, W: sw, H: sh + bh*0.35}, col, sw*0.5, stroke)
	p.Fill(ui.Rect{X: bx, Y: by, W: bw, H: bh}, col, max(1.2, size*0.16))
}

// paintNodePeerRings draws refined soft surface tint + outer glow + crisp border around a mind-map node.
func paintNodePeerRings(p *ui.Painter, r ui.Rect, radius, step float32, peers []PeerNodePresence, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 {
		return
	}
	limit := min(len(peers), 3)
	for i := range limit {
		peer := peers[i]
		editing := isMindMapPeerActivelyEditing(peer)
		locking := isMindMapPeerLocking(peer) && !peer.FoldedHint
		col := peer.Color
		if i == 0 {
			p.Fill(r, theme.CollabSurfaceTint(peer.ColorHex, pal, editing || locking), radius)
		}
		r.X -= step
		r.Y -= step
		r.W += 2 * step
		r.H += 2 * step
		if r.W <= 1 || r.H <= 1 {
			return
		}
		radius = max(0, radius+step)
		haloW := float32(2.6)
		if editing || locking {
			haloW = 2.6 + 1.2*mindMapPulseFactor(now)
		}
		p.Stroke(r, theme.CollabGlowColor(peer.ColorHex, pal, editing || locking), radius, haloW)
		strokeW := float32(1.5)
		if editing || locking {
			strokeW = 2.0
		}
		p.Stroke(r, col, radius, strokeW)
	}
}

// paintMindMapPeerBadge draws a sleek Ocean Paper pill badge above a canvas node or at the right edge of an outline/source row.
func paintMindMapPeerBadge(
	p *ui.Painter,
	anchorX, anchorY float32,
	clamp ui.Rect,
	peer PeerNodePresence,
	pal theme.Palette,
	now time.Time,
	alignRight bool,
) ui.Rect {
	if p == nil {
		return ui.Rect{}
	}
	col := peer.Color
	ink := theme.CollabBadgeForeground(col)
	editing := isMindMapPeerActivelyEditing(peer)
	locking := isMindMapPeerLocking(peer) && !peer.FoldedHint
	label := mindMapPeerDisplayName(peer.Name)
	if hint := mindMapPeerModeHint(peer); hint != "" {
		label += " · " + hint
	}
	sp := ui.Span{Text: label, Size: theme.FontMicro, Weight: theme.WeightControl, Color: ink}
	tw, th := p.MeasureText(0, sp)
	const padX float32 = 6
	const padY float32 = 2.5
	dotBlockW := float32(8)
	if locking {
		dotBlockW = 12
	} else if editing {
		dotBlockW = 14
	}
	pillW := padX + dotBlockW + tw + padX
	pillH := max(th+padY*2, 17)

	x := anchorX
	if alignRight {
		x = anchorX - pillW
	}
	y := anchorY
	if clamp.W > 0 {
		minX := clamp.X + 4
		maxX := max(minX, clamp.X+clamp.W-pillW-4)
		x = min(max(x, minX), maxX)
	}
	if clamp.H > 0 {
		minY := clamp.Y + 4
		maxY := max(minY, clamp.Y+clamp.H-pillH-4)
		y = min(max(y, minY), maxY)
	}
	pillR := ui.Rect{X: x, Y: y, W: pillW, H: pillH}
	if editing || locking {
		pulse := mindMapPulseFactor(now)
		halo := ui.Rect{X: pillR.X - 1.5, Y: pillR.Y - 1.5, W: pillR.W + 3, H: pillR.H + 3}
		p.Fill(halo, col.Alpha(0.18+0.16*pulse), theme.RadiusPill)
	}
	p.Fill(pillR, col, theme.RadiusPill)
	p.Stroke(pillR, theme.CollabBadgeBorder(col, pal), theme.RadiusPill, 0.75)

	cy := pillR.Y + pillR.H*0.5
	if locking {
		paintMiniLockIcon(p, pillR.X+padX-0.5, cy-4.5, 9, ink)
	} else if editing {
		basePhase := float64(now.UnixMilli()%900) / 900.0 * 2.0 * math.Pi
		for i := range 3 {
			wave := float32(0.45 + 0.55*math.Sin(basePhase-float64(i)*1.05))
			dy := -1.1 * (wave - 0.5)
			dx := pillR.X + padX + float32(i)*4.2
			p.Fill(ui.Rect{X: dx, Y: cy - 1.3 + dy, W: 2.6, H: 2.6}, ink.Alpha(0.55+0.45*wave), theme.RadiusPill)
		}
	} else {
		p.Fill(ui.Rect{X: pillR.X + padX, Y: cy - 2, W: 4, H: 4}, ink.Alpha(0.85), theme.RadiusPill)
	}
	p.RichText(pillR.X+padX+dotBlockW, cy-th*0.5, 0, sp)
	return pillR
}

func paintMindMapPeerBadgeRow(
	p *ui.Painter,
	anchorX, anchorY float32,
	clamp ui.Rect,
	peers []PeerNodePresence,
	pal theme.Palette,
	now time.Time,
	alignRight bool,
) {
	if p == nil || len(peers) == 0 {
		return
	}
	maxShow := 2
	show := peers
	extra := 0
	if len(peers) > maxShow {
		show = peers[:maxShow]
		extra = len(peers) - maxShow
	}
	const gap float32 = 4
	curX := anchorX
	if alignRight {
		if extra > 0 {
			sp := ui.Span{Text: fmt.Sprintf("+%d", extra), Size: theme.FontMicro, Weight: theme.WeightControl, Color: pal.Text}
			tw, th := p.MeasureText(0, sp)
			pw, ph := tw+10, max(th+5, 17)
			er := ui.Rect{X: curX - pw, Y: anchorY, W: pw, H: ph}
			if clamp.W > 0 {
				er.X = min(max(er.X, clamp.X+4), max(clamp.X+4, clamp.X+clamp.W-pw-4))
			}
			p.Fill(er, pal.Menu, theme.RadiusPill)
			p.Stroke(er, pal.Hairline, theme.RadiusPill, 1)
			p.RichText(er.X+5, er.Y+(er.H-th)*0.5, 0, sp)
			curX = er.X - gap
		}
		for i := len(show) - 1; i >= 0; i-- {
			br := paintMindMapPeerBadge(p, curX, anchorY, clamp, show[i], pal, now, true)
			curX = br.X - gap
		}
		return
	}
	for _, peer := range show {
		br := paintMindMapPeerBadge(p, curX, anchorY, clamp, peer, pal, now, false)
		curX = br.X + br.W + gap
	}
	if extra > 0 {
		sp := ui.Span{Text: fmt.Sprintf("+%d", extra), Size: theme.FontMicro, Weight: theme.WeightControl, Color: pal.Text}
		tw, th := p.MeasureText(0, sp)
		pw, ph := tw+10, max(th+5, 17)
		er := ui.Rect{X: curX, Y: anchorY, W: pw, H: ph}
		if clamp.W > 0 && er.X+er.W > clamp.X+clamp.W-4 {
			er.X = max(clamp.X+4, clamp.X+clamp.W-pw-4)
		}
		p.Fill(er, pal.Menu, theme.RadiusPill)
		p.Stroke(er, pal.Hairline, theme.RadiusPill, 1)
		p.RichText(er.X+5, er.Y+(er.H-th)*0.5, 0, sp)
	}
}

// paintOutlinePeerRow paints a subtle left bar, soft tint, crisp outline, and right-aligned pill badges on an outline row.
func paintOutlinePeerRow(p *ui.Painter, r ui.Rect, peers []PeerNodePresence, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 || r.W <= 4 || r.H <= 4 {
		return
	}
	primary := peers[0]
	editing := isMindMapPeerActivelyEditing(primary)
	p.Fill(r, theme.CollabSurfaceTint(primary.ColorHex, pal, editing), theme.RadiusSM)
	p.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}, primary.Color.Alpha(0.55), theme.RadiusSM, 1)
	bar := ui.Rect{X: r.X + 1, Y: r.Y + 3, W: 2.5, H: max(r.H-6, 10)}
	p.Fill(bar, primary.Color, theme.RadiusPill)
	badgeY := r.Y + max((r.H-17)*0.5, 2)
	paintMindMapPeerBadgeRow(p, r.X+r.W-6, badgeY, r, peers, pal, now, true)
}

func mindMapRuneToUTF16(s string, targetRune int) int {
	if targetRune <= 0 || s == "" {
		return 0
	}
	u16 := 0
	rIdx := 0
	for _, r := range s {
		if rIdx >= targetRune {
			break
		}
		u16 += utf16.RuneLen(r)
		rIdx++
	}
	return u16
}

// paintSourcePeerOverlays draws remote carets, selections, and cross-view line indicators inside ViewSource.
func paintSourcePeerOverlays(p *ui.Painter, r ui.Rect, padX, padY float32, scrollY float32, draft string, root *Node, font ui.Font, peers []PeerSelection, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 || r.W <= padX*2+10 || r.H <= 10 {
		return
	}
	contentW := max(r.W-padX*2, 40)
	layout := ui.ShapeText(draft, font, contentW)
	if layout == nil {
		return
	}
	totalRunes := utf8.RuneCountInString(draft)
	lines := strings.Split(draft, "\n")
	lineStarts := make([]int, len(lines))
	runesSoFar := 0
	for i, line := range lines {
		lineStarts[i] = runesSoFar
		runesSoFar += utf8.RuneCountInString(line) + 1
	}

	p.Clip(r, 0, func() {
		for _, peer := range peers {
			parsed, ok := parseMindMapTarget(peer.Target)
			if !ok {
				continue
			}
			presence := PeerNodePresence{PeerSelection: peer, Mode: parsed.mode}
			col := peer.Color
			editing := isMindMapPeerActivelyEditing(presence)

			if parsed.mode == "src" && parsed.hasTextPos {
				aRune := min(max(parsed.selAnchor, 0), totalRunes)
				hRune := min(max(parsed.selHead, 0), totalRunes)
				aU16 := mindMapRuneToUTF16(draft, aRune)
				hU16 := mindMapRuneToUTF16(draft, hRune)
				if aU16 != hU16 {
					selFill := theme.CollabSelectionColor(peer.ColorHex, pal)
					for _, sr := range layout.SelectionRects(ui.TextInputRange{Start: min(aU16, hU16), End: max(aU16, hU16)}) {
						sr.X += r.X + padX
						sr.Y += r.Y + padY - scrollY
						p.Fill(sr, selFill, theme.RadiusXS)
					}
				}
				cr := layout.Caret(hU16)
				cx := r.X + padX + cr.X
				cy := r.Y + padY - scrollY + cr.Y
				ch := max(cr.H, 16)
				if cy+ch < r.Y || cy > r.Y+r.H {
					continue
				}
				if editing {
					pulse := mindMapPulseFactor(now)
					p.Fill(ui.Rect{X: cx - 2, Y: cy - 1, W: 6, H: ch + 2}, col.Alpha(0.18+0.14*pulse), theme.RadiusXS)
				}
				p.Fill(ui.Rect{X: cx, Y: cy, W: 2, H: ch}, col, theme.RadiusPill)
				p.Fill(ui.Rect{X: cx - 1.5, Y: cy - 1.5, W: 5, H: 5}, col, theme.RadiusPill)
				badgeY := cy - 20
				if badgeY < r.Y+4 {
					badgeY = cy + ch + 3
				}
				paintMindMapPeerBadge(p, cx-2, badgeY, r, presence, pal, now, false)
				continue
			}

			// Cross-view projection: peer is on Map or Outline -> highlight corresponding source line!
			if len(parsed.paths) > 0 {
				lineIdx := nodePathToSourceLine(draft, root, parsed.paths[0])
				if lineIdx >= 0 && lineIdx < len(lineStarts) {
					u16 := mindMapRuneToUTF16(draft, lineStarts[lineIdx])
					cr := layout.Caret(u16)
					ly := r.Y + padY - scrollY + cr.Y
					lh := max(cr.H, 18)
					if ly+lh < r.Y || ly > r.Y+r.H {
						continue
					}
					rowR := ui.Rect{X: r.X + padX - 4, Y: ly - 1, W: contentW + 8, H: lh + 2}
					p.Fill(rowR, theme.CollabSurfaceTint(peer.ColorHex, pal, editing), theme.RadiusXS)
					p.Fill(ui.Rect{X: rowR.X, Y: rowR.Y + 2, W: 2.5, H: max(rowR.H-4, 10)}, col, theme.RadiusPill)
					paintMindMapPeerBadge(p, rowR.X+rowR.W-4, rowR.Y+max((rowR.H-17)*0.5, 1), r, presence, pal, now, true)
				}
			}
		}
	})
}
