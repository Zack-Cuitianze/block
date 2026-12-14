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

type parsedMindMapTarget struct {
	mode       string
	paths      []string
	selAnchor  int
	selHead    int
	hasTextPos bool
}

func parseMindMapTarget(target string) (parsedMindMapTarget, bool) {
	rest, ok := strings.CutPrefix(target, "mm:")
	if !ok || rest == "" {
		return parsedMindMapTarget{}, false
	}
	var out parsedMindMapTarget
	switch {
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
			if !ok || err != nil {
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

func (st *BlockState) localCollabTarget() (string, bool) {
	if st == nil || !st.lastHasFocus || st.Root == nil {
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
		return "", false

	default: // ViewMap
		if st.EditingID != 0 {
			if p := nodePathOf(st.Root, st.EditingID); p != "" {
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
		paths := st.encodeSelectedPaths(st.SelectedID, st.SelectedIDs)
		if paths != "" {
			return "mm:map:" + paths, false
		}
		return "", false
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

// FocusPeerTarget centers the canvas or focuses the outline row for a remote collaborator's target.
func (st *BlockState) FocusPeerTarget(target string) bool {
	if st == nil || st.Root == nil {
		return false
	}
	parsed, ok := parseMindMapTarget(target)
	if !ok || len(parsed.paths) == 0 {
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
		return false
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
		return theme.Tr("编辑中", "Editing")
	case "outedit":
		return theme.Tr("大纲·编辑中", "Outline · editing")
	case "link":
		return theme.Tr("编辑链接", "Link")
	case "drag":
		return theme.Tr("拖拽中", "Moving")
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

// paintNodePeerRings draws refined soft surface tint + outer glow + crisp border around a mind-map node.
func paintNodePeerRings(p *ui.Painter, r ui.Rect, radius, step float32, peers []PeerNodePresence, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 {
		return
	}
	limit := min(len(peers), 3)
	for i := range limit {
		peer := peers[i]
		editing := isMindMapPeerActivelyEditing(peer)
		col := peer.Color
		if i == 0 {
			p.Fill(r, theme.CollabSurfaceTint(peer.ColorHex, pal, editing), radius)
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
		if editing {
			haloW = 2.6 + 1.2*mindMapPulseFactor(now)
		}
		p.Stroke(r, theme.CollabGlowColor(peer.ColorHex, pal, editing), radius, haloW)
		strokeW := float32(1.5)
		if editing {
			strokeW = 1.9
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
	label := mindMapPeerDisplayName(peer.Name)
	if hint := mindMapPeerModeHint(peer); hint != "" {
		label += " · " + hint
	}
	sp := ui.Span{Text: label, Size: theme.FontMicro, Weight: theme.WeightControl, Color: ink}
	tw, th := p.MeasureText(0, sp)
	const padX float32 = 6
	const padY float32 = 2.5
	dotBlockW := float32(8)
	if editing {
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
	if editing {
		pulse := mindMapPulseFactor(now)
		halo := ui.Rect{X: pillR.X - 1.5, Y: pillR.Y - 1.5, W: pillR.W + 3, H: pillR.H + 3}
		p.Fill(halo, col.Alpha(0.18+0.16*pulse), theme.RadiusPill)
	}
	p.Fill(pillR, col, theme.RadiusPill)
	p.Stroke(pillR, theme.CollabBadgeBorder(col, pal), theme.RadiusPill, 0.75)

	cy := pillR.Y + pillR.H*0.5
	if editing {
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
