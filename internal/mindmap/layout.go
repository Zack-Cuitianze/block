package mindmap

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	layoutHGap        float32 = 48
	layoutRootGap     float32 = 76
	layoutVGapPrimary float32 = 18
	layoutVGapLeaf    float32 = 9
	layoutRootH       float32 = 40
	layoutPrimaryH    float32 = 30
	layoutLeafH       float32 = 24
	layoutRootLineH   float32 = 21
	layoutBranchLineH float32 = 18

	layoutTaskBox        float32 = 13
	layoutTaskGap        float32 = 5
	layoutLinkBadge      float32 = 16
	layoutLinkGap        float32 = 5
	layoutFoldStem       float32 = 8
	layoutFoldPillH      float32 = 18
	layoutFoldPillMinW   float32 = 24
	layoutFoldPillPadX   float32 = 6
	layoutActionBtnR     float32 = 7.5
	layoutDiffBadgeW     float32 = 14
	layoutDiffOldLineH   float32 = theme.FontMeta + theme.Space4
	layoutDiffActionBtnR float32 = 8.0
	minDiffActionScreenR float32 = 7.5
)

// Bounds holds the world-space bounding box of a laid-out mind map.
type Bounds struct {
	MinX, MinY float32
	MaxX, MaxY float32
}

func (b Bounds) Width() float32  { return b.MaxX - b.MinX }
func (b Bounds) Height() float32 { return b.MaxY - b.MinY }

// Camera maps world coordinates to screen coordinates:
//
//	screenX = (worldX - X) * Scale
//	screenY = (worldY - Y) * Scale
type Camera struct {
	X     float32
	Y     float32
	Scale float32
}

func (cam Camera) WorldToScreen(wx, wy float32) (float32, float32) {
	return (wx - cam.X) * cam.Scale, (wy - cam.Y) * cam.Scale
}

func (cam Camera) ScreenToWorld(sx, sy float32) (float32, float32) {
	if cam.Scale <= 0 {
		return sx, sy
	}
	return sx/cam.Scale + cam.X, sy/cam.Scale + cam.Y
}

// HitKind distinguishes what part of a node was clicked.
type HitKind uint8

const (
	HitNone HitKind = iota
	HitNode
	HitCheckbox
	HitFoldBadge
	HitLinkBadge
	HitHoverFold
	HitDiffAccept
	HitDiffReject
)

// HitResult identifies the clicked mind map element.
type HitResult struct {
	Kind HitKind
	Node *Node
}

// TextMeasurer is satisfied by both *ui.Painter and *ui.Context so layout
// during build and paint shares exact native text measurements.
type TextMeasurer interface {
	MeasureText(width float32, spans ...ui.Span) (float32, float32)
}

func validMeasurer(tm TextMeasurer) TextMeasurer {
	switch v := tm.(type) {
	case nil:
		return nil
	case *ui.Painter:
		if v == nil {
			return nil
		}
	case *ui.Context:
		if v == nil {
			return nil
		}
	}
	return tm
}

type nodeSize struct {
	w, h float32
}

// MeasureCache caches estimated or measured node sizes so repeated pan/zoom frames are O(1).
type MeasureCache struct {
	sizes        map[measureKey]nodeSize
	overrideID   int
	overrideText string
	diffMeta     map[int]*DiffNodeMeta
}

// SetDiffMeta attaches per-node diff metadata during diff-view measurement so modified
// nodes reserve space for their micro-badge and struck-through previous text line.
func (mc *MeasureCache) SetDiffMeta(meta map[int]*DiffNodeMeta) {
	if mc == nil {
		return
	}
	mc.diffMeta = meta
}

// ClearDiffMeta removes any active diff measurement metadata.
func (mc *MeasureCache) ClearDiffMeta() {
	if mc == nil {
		return
	}
	mc.diffMeta = nil
}

// SetTextOverride temporarily substitutes text for nodeID during layout measurement
// (e.g. live inline editing or IME composition) without mutating the node itself.
func (mc *MeasureCache) SetTextOverride(nodeID int, text string) {
	if mc == nil {
		return
	}
	mc.overrideID = nodeID
	mc.overrideText = text
}

// ClearTextOverride removes any active inline editing size override.
func (mc *MeasureCache) ClearTextOverride() {
	if mc == nil {
		return
	}
	mc.overrideID = 0
	mc.overrideText = ""
}

// TextOverride returns the active inline editing override (nodeID, text).
func (mc *MeasureCache) TextOverride() (int, string) {
	if mc == nil {
		return 0, ""
	}
	return mc.overrideID, mc.overrideText
}

// Keep the displayed Y in the same runtime coordinates used by hit testing,
// annotation bounds and connectors. Export lays out an independent clone.
type movingRow struct {
	node     *Node
	from, to float32
	dir      int
}

type mapReflow struct {
	rows  []movingRow
	start time.Time
}

func (st *BlockState) captureRows() {
	if st.View != ViewMap || !st.layoutCacheValid || st.layoutCacheRoot != st.Root || !st.mapMotionEnabled() {
		return
	}
	r := &st.reflow
	if len(r.rows) > 0 && r.start.IsZero() {
		return // One snapshot for a batch fold.
	}
	// Capture the displayed positions first. Even if the next change cancels
	// the previous one, never reuse a cache containing intermediate positions.
	if !r.start.IsZero() {
		st.layoutCacheValid = false
	}
	*r = mapReflow{}
	var visit func(*Node)
	visit = func(n *Node) {
		if !n.Virtual && n.W > 0 {
			r.rows = append(r.rows, movingRow{node: n, from: n.Y, dir: n.Dir})
		}
		if !n.Folded {
			for _, ch := range n.Children {
				visit(ch)
			}
		}
	}
	visit(st.Root)
}

func (r *mapReflow) finish() {
	if !r.start.IsZero() {
		for _, row := range r.rows {
			row.node.Y = row.to
		}
	}
	*r = mapReflow{}
}

func (r *mapReflow) retarget(editID int) {
	if len(r.rows) == 0 {
		return
	}
	now := time.Now()
	if r.start.IsZero() {
		r.start = now
	}
	moving := r.rows[:0]
	for _, row := range r.rows {
		n := row.node
		if n.ID == editID || n.Dir != row.dir || n.Y == row.from {
			continue
		}
		row.to = n.Y
		moving = append(moving, row)
	}
	r.rows = moving
	if len(moving) == 0 {
		*r = mapReflow{}
		return
	}
	r.sample(now, editID)
}

func (r *mapReflow) sample(now time.Time, editID int) {
	if r.start.IsZero() {
		return
	}
	t := motionPhase(now, r.start, branchDuration)
	if t >= 1 {
		r.finish()
		return
	}
	for i := range r.rows {
		row := &r.rows[i]
		if row.node.ID == editID {
			row.from = row.to
		}
		row.node.Y = lerpFloat32(row.from, row.to, t)
	}
}

// ensureLayout returns the cached world bounds for st.Root when nothing affecting
// layout geometry has changed, avoiding O(N) re-layout on pan/zoom/hover frames.
func (st *BlockState) ensureLayout(tm TextMeasurer) Bounds {
	if st == nil || st.Root == nil {
		return Bounds{}
	}
	hasTM := validMeasurer(tm) != nil
	fontEpoch := theme.FontEpoch()
	overrideID, overrideTxt := st.Measure.TextOverride()
	// A captured pan changes only the camera. Recheck the signature on
	// release, and invalidate immediately for edits or folds during capture.
	treeHash, nodeCount := st.layoutCacheTreeHash, st.layoutCacheNodeCount
	if st.panScene() == nil {
		treeHash, nodeCount = computeLayoutSignature(st.Root)
	}
	if st.layoutCacheValid &&
		st.layoutCacheRoot == st.Root &&
		st.layoutCacheMode == st.Layout &&
		st.layoutCacheFontEpoch == fontEpoch &&
		st.layoutCacheHasMeasurer == hasTM &&
		st.layoutCacheOverrideID == overrideID &&
		st.layoutCacheOverrideTxt == overrideTxt &&
		st.layoutCacheTreeHash == treeHash &&
		st.layoutCacheNodeCount == nodeCount &&
		st.layoutCacheDiffEpoch == st.diffEpoch {
		if st.reflow.start.IsZero() {
			st.reflow = mapReflow{}
			st.ensureSceneIndex(nodeCount)
		}
		return st.layoutCacheBounds
	}
	anchor := st.foldAnchor
	st.foldAnchor = nil
	if anchor == nil && overrideID != 0 && st.layoutCacheOverrideID == overrideID && st.layoutCacheRoot == st.Root {
		anchor = st.Root.FindByID(overrideID)
	}
	var oldY float32
	if anchor != nil {
		oldY = anchor.Y
	}
	bounds := ComputeLayout(st.Root, st.Layout, tm, &st.Measure)
	if anchor != nil && st.CameraInit && !st.AutoFitPending && !st.fsAnimActive && st.Root.FindByID(anchor.ID) == anchor {
		// Preserve the anchor's screen position and interpolate all other rows
		// from their previous screen coordinates in the translated camera.
		dy := anchor.Y - oldY
		st.Camera.Y += dy
		for i := range st.reflow.rows {
			st.reflow.rows[i].from += dy
		}
	}
	st.reflow.retarget(st.EditingID)
	st.scene = nil
	st.ensureSceneIndex(nodeCount)
	st.layoutCacheValid = true
	st.layoutCacheRoot = st.Root
	st.layoutCacheMode = st.Layout
	st.layoutCacheFontEpoch = fontEpoch
	st.layoutCacheHasMeasurer = hasTM
	st.layoutCacheOverrideID = overrideID
	st.layoutCacheOverrideTxt = overrideTxt
	st.layoutCacheTreeHash = treeHash
	st.layoutCacheNodeCount = nodeCount
	st.layoutCacheDiffEpoch = st.diffEpoch
	st.layoutCacheBounds = bounds
	return bounds
}

// computeLayoutSignature computes a fast, allocation-free FNV-1a structural fingerprint
// of all node fields that affect ComputeLayout geometry.
func computeLayoutSignature(root *Node) (uint64, int) {
	if root == nil {
		return 0, 0
	}
	const (
		offset64 = uint64(14695981039346656037)
		prime64  = uint64(1099511628211)
	)
	h := offset64
	count := 0
	mixUint64 := func(v uint64) {
		h ^= v
		h *= prime64
	}
	mixString := func(s string) {
		mixUint64(uint64(len(s)))
		for i := 0; i < len(s); i++ {
			h ^= uint64(s[i])
			h *= prime64
		}
	}
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			mixUint64(0xdeadbeef)
			return
		}
		count++
		mixUint64(uint64(n.ID))
		mixString(n.Text)
		mixString(n.Link)
		mixUint64(uint64(n.Decor.Tone))
		mixUint64(uint64(n.Decor.Style))
		mixUint64(uint64(n.Decor.Split))
		mixUint64(uint64(n.Decor.Look))
		for _, m := range n.Decor.Marks {
			mixString(m.ID)
			mixString(m.Text)
			mixString(m.Kind)
			mixString(m.Side)
			mixUint64(uint64(math.Float32bits(m.Offset)))
			mixUint64(uint64(m.Style))
			mixUint64(uint64(m.Tone))
			if m.End {
				mixUint64(1)
			}
		}
		var flags uint64
		if n.Task != nil {
			if *n.Task {
				flags |= 1 << 4
			}
			flags |= 1 << 0
		}
		if n.Folded {
			flags |= 1 << 1
		}
		if n.Virtual {
			flags |= 1 << 2
		}
		if n.HasPos {
			flags |= 1 << 3
		}
		mixUint64(flags)
		if n.HasPos {
			mixUint64(uint64(math.Float32bits(n.PosX)))
			mixUint64(uint64(math.Float32bits(n.PosY)))
		}
		mixUint64(uint64(len(n.Children)))
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(root)
	return h, count
}

type measureKey struct {
	text      string
	oldText   string
	depth     int
	hasTask   bool
	hasLink   bool
	diffBadge bool
}

// MeasureNodeWidth returns the horizontal DIP width of node n, caching by (text, depth, hasTask, hasLink).
func (mc *MeasureCache) MeasureNodeWidth(n *Node, tm TextMeasurer) float32 {
	w, _ := mc.MeasureNodeSize(n, tm)
	return w
}

// MeasureNodeSize returns the DIP (width, height) of node n, supporting multi-line text.
func (mc *MeasureCache) MeasureNodeSize(n *Node, tm TextMeasurer) (float32, float32) {
	tm = validMeasurer(tm)
	text := n.Text
	if mc != nil && mc.overrideID != 0 && n.ID == mc.overrideID {
		text = mc.overrideText
	}
	hasLink := strings.TrimSpace(n.Link) != ""
	var oldText string
	var diffBadge bool
	if mc != nil && mc.diffMeta != nil {
		if dm := mc.diffMeta[n.ID]; dm != nil && dm.Kind != DiffUnchanged {
			diffBadge = true
			if dm.Kind == DiffModified && dm.OldText != "" && dm.OldText != text {
				oldText = singleLineDiffPreview(dm.OldText)
			}
		}
	}
	if mc == nil {
		return estimateNodeSizeText(text, oldText, n.Depth, n.Task != nil || n.group, hasLink, diffBadge, tm)
	}
	if mc.sizes == nil {
		mc.sizes = make(map[measureKey]nodeSize, 64)
	}
	k := measureKey{
		text:      text,
		oldText:   oldText,
		depth:     min(n.Depth, 2),
		hasTask:   n.Task != nil || n.group,
		hasLink:   hasLink,
		diffBadge: diffBadge,
	}
	if sz, ok := mc.sizes[k]; ok {
		return sz.w, sz.h
	}
	if len(mc.sizes) > 8192 {
		clear(mc.sizes)
	}
	w, h := estimateNodeSizeText(text, oldText, n.Depth, k.hasTask, hasLink, diffBadge, tm)
	if tm != nil {
		mc.sizes[k] = nodeSize{w: w, h: h}
	}
	return w, h
}

func nodeBaseHeight(depth int) float32 {
	switch depth {
	case 0:
		return layoutRootH
	case 1:
		return layoutPrimaryH
	default:
		return layoutLeafH
	}
}

func nodeLineHeight(depth int) float32 {
	if depth == 0 {
		return layoutRootLineH
	}
	return layoutBranchLineH
}

func nodeFontSize(depth int) float32 {
	if depth == 0 {
		return theme.FontTitle
	}
	return theme.FontSmall
}

func nodeFontWeight(depth int) int {
	switch depth {
	case 0:
		return theme.WeightTitle
	case 1:
		return theme.WeightControl
	default:
		return theme.WeightRegular
	}
}

func fallbackLineWidth(line string, sz float32) float32 {
	var units float32
	for _, r := range line {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) || (r >= 0xFF00 && r <= 0xFFEF):
			units += 1.02
		case r == ' ':
			units += 0.34
		case unicode.IsUpper(r):
			units += 0.68
		default:
			units += 0.56
		}
	}
	return units * sz
}

func estimateNodeSizeText(text, oldText string, depth int, hasTask, hasLink, diffBadge bool, tm TextMeasurer) (float32, float32) {
	lines := strings.Split(text, "\n")
	sz := nodeFontSize(depth)
	wt := nodeFontWeight(depth)
	var textW float32
	for _, line := range lines {
		if line == "" {
			continue
		}
		var lw float32
		if tm != nil {
			lw, _ = tm.MeasureText(0, ui.Span{Text: line, Size: sz, Weight: wt})
		} else {
			lw = fallbackLineWidth(line, sz)
		}
		if lw > textW {
			textW = lw
		}
	}
	if oldText != "" {
		var ow float32
		if tm != nil {
			ow, _ = tm.MeasureText(0, ui.Span{Text: oldText, Size: theme.FontMeta, Weight: theme.WeightRegular})
		} else {
			ow = fallbackLineWidth(oldText, theme.FontMeta)
		}
		if ow > textW {
			textW = ow
		}
	}
	var padX float32
	switch depth {
	case 0:
		padX = 36
	case 1:
		padX = 24
	default:
		padX = 16
	}
	if diffBadge {
		padX += layoutDiffBadgeW
	}
	if hasTask {
		padX += layoutTaskBox + layoutTaskGap
	}
	if hasLink {
		padX += layoutLinkBadge + layoutLinkGap
	}
	minW := float32(44)
	if depth == 0 {
		minW = 76
	} else if depth == 1 {
		minW = 54
	}
	w := max(float32(math.Ceil(float64(textW+padX))), minW)
	h := nodeBaseHeight(depth) + float32(max(len(lines)-1, 0))*nodeLineHeight(depth)
	if oldText != "" {
		h += layoutDiffOldLineH
	}
	return w, h
}

// Keep annotations intact even when an imported map has no explicit side split.
func topicSplit(root *Node) int {
	k := (len(root.Children) + 1) / 2
	if root.Decor.Split != 0 {
		k = max(0, min(len(root.Children), root.Decor.Split))
	}
	var first map[string]int
	for i, ch := range root.Children {
		for _, m := range ch.Decor.Marks {
			if m.Kind != "frame" && m.Kind != "summary" {
				continue
			}
			if first == nil {
				first = map[string]int{}
			}
			if j, ok := first[m.ID]; !ok {
				first[m.ID] = i
			} else if j < k && i >= k {
				k = i + 1
			}
		}
	}
	return k
}

// ComputeLayout performs an O(N) MindNode-style tree layout and returns the world bounding box.
func ComputeLayout(root *Node, mode LayoutMode, tm TextMeasurer, mc *MeasureCache) Bounds {
	if root == nil {
		return Bounds{}
	}
	tm = validMeasurer(tm)
	if root.Virtual {
		return includeMarkers(root, computeForestLayout(root, mode, tm, mc))
	}
	updateProgress(root)

	// Static exports combine multiple sheets. Carry each topic's look
	// through its own subtree so they can share a single paint pass.
	topicLook := sheetLook(root)
	root.markWidths = nil
	// Pass 1: annotate Depth, Branch, W, H.
	var prep func(n, parent *Node, depth, branch int)
	prep = func(n, parent *Node, depth, branch int) {
		n.Parent = parent
		n.Depth = depth
		n.layoutLook = topicLook
		if tm != nil {
			for _, m := range n.Decor.Marks {
				if m.Text == "" || root.markWidths[m.Text] > 0 {
					continue
				}
				if root.markWidths == nil {
					root.markWidths = make(map[string]float32)
				}
				w, _ := tm.MeasureText(0, ui.Span{Text: truncateRunes(m.Text, 28), Size: theme.FontBody, Weight: theme.WeightControl})
				root.markWidths[m.Text] = w
			}
		}
		n.customTone = n.Decor.Tone > 0 && n.Decor.Tone <= 6 || depth > 1 && parent.customTone
		if n.Decor.Tone > 0 && n.Decor.Tone <= 6 {
			branch = n.Decor.Tone - 1
		}
		n.Branch = branch
		n.W, n.H = mc.MeasureNodeSize(n, tm)
		for i, ch := range n.Children {
			b := branch
			if depth == 0 {
				b = i
			}
			prep(ch, n, depth+1, b)
		}
	}
	prep(root, nil, 0, 0)
	split := topicSplit(root)

	// Reserve space only at the two ends of a sibling group. Padding every
	// member would split up the very rows that the frame unites.
	type inset struct{ top, bottom float32 }
	margins := map[*Node]inset{}
	reserve := func(list []*Node) {
		type span struct {
			first, last *Node
			title       bool
		}
		var spans map[string]span
		var inset float32
		for _, ch := range list {
			var pad float32
			for _, m := range ch.Decor.Marks {
				if m.Kind != "frame" && m.Kind != "summary" {
					continue
				}
				pad += markPad
				if spans == nil {
					spans = make(map[string]span)
				}
				v := spans[m.ID]
				if v.first == nil {
					v.first = ch
					v.title = m.Kind == "frame" && m.Text != ""
				}
				v.last = ch
				spans[m.ID] = v
			}
			inset = max(inset, pad)
		}
		// Finish a curve before entering the widest frame in its column.
		// The right and left columns of a balanced map keep independent gaps.
		for _, ch := range list {
			ch.branchInset = inset
		}
		for _, v := range spans {
			a := margins[v.first]
			a.top += markPad
			if v.title {
				a.top += frameHeader
			}
			margins[v.first] = a
			b := margins[v.last]
			b.bottom += markPad
			margins[v.last] = b
		}
	}
	// Pass 2: bottom-up subtree height.
	vgap := func(depth int) float32 {
		if depth == 0 {
			return layoutVGapPrimary
		}
		return layoutVGapLeaf
	}
	sumHeight := func(depth int, list []*Node) float32 {
		if len(list) == 0 {
			return 0
		}
		var sum float32
		g := vgap(depth)
		for i, ch := range list {
			sum += ch.SubH + margins[ch].top + margins[ch].bottom
			if i > 0 {
				sum += g
			}
		}
		return sum
	}
	var calcSub func(n *Node) float32
	calcSub = func(n *Node) float32 {
		if !n.IsOpen() {
			n.SubH = n.H
			return n.SubH
		}
		for _, ch := range n.Children {
			calcSub(ch)
		}
		if n == root && mode == LayoutBoth {
			k := split
			reserve(n.Children[:k])
			reserve(n.Children[k:])
		} else {
			reserve(n.Children)
		}
		n.SubH = max(n.H, sumHeight(n.Depth, n.Children))
		return n.SubH
	}
	calcSub(root)

	// Pass 3: top-down placement.
	gapFor := func(base float32, children []*Node) float32 {
		if len(children) == 0 {
			return base
		}
		return base + max(0, children[0].branchInset-markPad)
	}
	var place func(n *Node, x, y float32, dir int)
	place = func(n *Node, x, y float32, dir int) {
		n.Dir = dir
		if dir > 0 {
			n.X = x
		} else {
			n.X = x - n.W
		}
		n.Y = y
		if !n.IsOpen() {
			return
		}
		g := vgap(n.Depth)
		curY := y - sumHeight(n.Depth, n.Children)/2
		gap := layoutHGap
		if n.Depth == 0 {
			gap = layoutRootGap
		}
		gap = gapFor(gap, n.Children)
		nextX := n.X - gap
		if dir > 0 {
			nextX = n.X + n.W + gap
		}
		for _, ch := range n.Children {
			curY += margins[ch].top
			place(ch, nextX, curY+ch.SubH/2, dir)
			curY += ch.SubH + margins[ch].bottom + g
		}
	}

	if mode == LayoutBoth && root.IsOpen() {
		k := split
		rightKids := root.Children[:k]
		leftKids := root.Children[k:]
		root.X = -root.W / 2
		root.Y = 0
		root.Dir = 1

		curY := -sumHeight(0, rightKids) / 2
		for _, ch := range rightKids {
			curY += margins[ch].top
			place(ch, root.W/2+gapFor(layoutRootGap, rightKids), curY+ch.SubH/2, 1)
			curY += ch.SubH + margins[ch].bottom + layoutVGapPrimary
		}
		curY = -sumHeight(0, leftKids) / 2
		for _, ch := range leftKids {
			curY += margins[ch].top
			place(ch, -root.W/2-gapFor(layoutRootGap, leftKids), curY+ch.SubH/2, -1)
			curY += ch.SubH + margins[ch].bottom + layoutVGapPrimary
		}
	} else if mode == LayoutBoth {
		// Keep a collapsed root centered so folding doesn't shift it sideways.
		place(root, -root.W/2, 0, 1)
	} else {
		place(root, 0, 0, 1)
	}

	// Pass 4: compute world bounds (including fold badges).
	bounds := Bounds{
		MinX: float32(1e9),
		MinY: float32(1e9),
		MaxX: float32(-1e9),
		MaxY: float32(-1e9),
	}
	var walkBounds func(n *Node)
	walkBounds = func(n *Node) {
		bounds.MinX = min(bounds.MinX, n.X)
		bounds.MaxX = max(bounds.MaxX, n.X+n.W)
		bounds.MinY = min(bounds.MinY, n.Y-n.H/2)
		bounds.MaxY = max(bounds.MaxY, n.Y+n.H/2)
		if n.Folded && len(n.Children) > 0 {
			// Same measured capsule as painting/hit-testing (export geometry at 1:1).
			fb := nodeFoldBadgeAtScale(n, 1, true)
			bounds.MinX = min(bounds.MinX, fb.x-2)
			bounds.MaxX = max(bounds.MaxX, fb.x+fb.w+2)
			bounds.MinY = min(bounds.MinY, fb.y-2)
			bounds.MaxY = max(bounds.MaxY, fb.y+fb.h+2)
			return
		}
		for _, ch := range n.Children {
			walkBounds(ch)
		}
	}
	walkBounds(root)
	if bounds.MinX > bounds.MaxX {
		return Bounds{}
	}
	return includeMarkers(root, bounds)
}

// Camera zoom range: 5% to 500%.
const (
	minCameraScale float32 = 0.05
	maxCameraScale float32 = 5.0
)

// layoutTopicGap is the vertical gap between stacked central topics on one canvas.
const layoutTopicGap float32 = 72

// topicMinGap is the closest two central-topic trees may sit; dragging is blocked
// inside it and layout pushes overlapping topics apart by it.
const topicMinGap float32 = 24

func (b Bounds) shifted(dx, dy float32) Bounds {
	return Bounds{MinX: b.MinX + dx, MinY: b.MinY + dy, MaxX: b.MaxX + dx, MaxY: b.MaxY + dy}
}

// overlapsWithin reports whether b and o come closer than gap.
func (b Bounds) overlapsWithin(o Bounds, gap float32) bool {
	return b.MinX < o.MaxX+gap && b.MaxX+gap > o.MinX && b.MinY < o.MaxY+gap && b.MaxY+gap > o.MinY
}

// computeForestLayout lays out every central topic as its own tree. Dragged topics
// sit where the user pinned them; the rest stack below everything placed so far.
// Any topic that would overlap an earlier one is pushed down until it is clear, so
// trees never pile up even after a branch grows into a neighbour.
func computeForestLayout(forest *Node, mode LayoutMode, tm TextMeasurer, mc *MeasureCache) Bounds {
	forest.Depth = -1
	forest.Folded = false // the invisible forest root must never hide its topics
	forest.Branch = 0
	forest.Dir = 1
	forest.W, forest.H, forest.SubH = 0, 0, 0
	forest.X, forest.Y = 0, 0
	all := Bounds{}
	have := false
	placed := make([]Bounds, 0, len(forest.Children))
	for _, topic := range forest.Children {
		b := ComputeLayout(topic, mode, tm, mc)
		topic.Parent = forest
		var dx, dy float32
		switch {
		case topic.HasPos:
			dx = topic.PosX - (topic.X + topic.W/2)
			dy = topic.PosY - topic.Y
		case !have:
			dy = -b.MinY
		default:
			dy = all.MaxY + layoutTopicGap - b.MinY
		}
		b = b.shifted(dx, dy)
		for iter := 0; iter <= len(placed); iter++ {
			moved := false
			for _, pb := range placed {
				if b.overlapsWithin(pb, topicMinGap) {
					push := pb.MaxY + topicMinGap - b.MinY
					dy += push
					b = b.shifted(0, push)
					moved = true
				}
			}
			if !moved {
				break
			}
		}
		shiftSubtree(topic, dx, dy)
		topic.TopicBounds = b
		placed = append(placed, b)
		if !have {
			all = b
			have = true
		} else {
			all.MinX = min(all.MinX, b.MinX)
			all.MinY = min(all.MinY, b.MinY)
			all.MaxX = max(all.MaxX, b.MaxX)
			all.MaxY = max(all.MaxY, b.MaxY)
		}
	}
	return all
}

func shiftSubtree(n *Node, dx, dy float32) {
	n.X += dx
	n.Y += dy
	for _, ch := range n.Children {
		shiftSubtree(ch, dx, dy)
	}
}

// FitCamera computes a Camera that centers the mind map within a viewport of (vw, vh).
func FitCamera(bounds Bounds, vw, vh, padX, padY float32) Camera {
	if vw <= 0 {
		vw = 600
	}
	if vh <= 0 {
		vh = 360
	}
	bw := max(bounds.Width()+padX*2, 1)
	bh := max(bounds.Height()+padY*2, 1)
	s := min(float32(1.0), min(vw/bw, vh/bh))
	if s < minCameraScale {
		s = minCameraScale
	}
	visW := vw / s
	visH := vh / s
	return Camera{
		X:     (bounds.MinX+bounds.MaxX)/2 - visW/2,
		Y:     (bounds.MinY+bounds.MaxY)/2 - visH/2,
		Scale: s,
	}
}

type worldCircle struct {
	cx, cy, r float32
}

func (c worldCircle) hit(wx, wy, pad float32) bool {
	dx, dy := wx-c.cx, wy-c.cy
	rr := c.r + pad
	return dx*dx+dy*dy <= rr*rr
}

func nodePadRight(n *Node) float32 {
	switch n.Depth {
	case 0:
		return 14
	case 1:
		return 10
	default:
		return 6
	}
}

const (
	minLinkBadgeScreenR float32 = 5.5
	minActionBtnScreenR float32 = 6.0
	minFoldPillScreenH  float32 = 14.0
	minFoldStemScreen   float32 = 5.0
)

func effectiveWorldRadius(worldR, scale, minScreenR float32) float32 {
	if scale <= 0 {
		scale = 1
	}
	if minScreenR <= 0 {
		return worldR
	}
	return max(worldR, minScreenR/scale)
}

func nodeAnchor(n *Node) (edgeX, ay, sign float32) {
	ay = n.Y

	dir := n.Dir
	if dir == 0 {
		dir = 1
	}
	if dir < 0 {
		return n.X, ay, -1
	}
	return n.X + n.W, ay, 1
}

type foldBadgeLayout struct {
	x, y, w, h float32 // world-space capsule rect
	nearX      float32 // world X of capsule edge closest to node
	stem       float32 // world stem length from node edge to nearX
	cy         float32 // world Y center of stem and capsule
	effScale   float32 // screen scale used for capsule and label
	textW      float32 // screen-space shaped label width
	glyphs     []ui.Glyph
	fm         ui.FontMetrics
}

func (fb foldBadgeLayout) hit(wx, wy, pad float32) bool {
	r := fb.h*0.5 + pad
	cy := fb.cy
	leftCX := fb.x + fb.h*0.5
	rightCX := fb.x + fb.w - fb.h*0.5
	if wx >= leftCX && wx <= rightCX {
		return wy >= cy-r && wy <= cy+r
	}
	cx := leftCX
	if wx > rightCX {
		cx = rightCX
	}
	dx, dy := wx-cx, wy-cy
	return dx*dx+dy*dy <= r*r
}

func nodeFoldBadgeBase(n *Node, scale float32, exportMode bool) (edgeX, ay, sign, stem, nearX, worldH, effScale float32) {
	if scale <= 0 {
		scale = 1
	}
	edgeX, ay, sign = nodeAnchor(n)
	effScale = scale
	stem = layoutFoldStem
	if !exportMode {
		if layoutFoldPillH*scale < minFoldPillScreenH {
			effScale = minFoldPillScreenH / layoutFoldPillH
		}
		stem = max(layoutFoldStem, minFoldStemScreen/scale)
	}
	worldH = layoutFoldPillH * (effScale / scale)
	nearX = edgeX + sign*stem
	return
}

type foldLabelKey struct {
	label string
	size  float32
}

type foldLabelShape struct {
	glyphs []ui.Glyph
	textW  float32
	fm     ui.FontMetrics
}

var foldLabelCache struct {
	sync.Mutex
	m map[foldLabelKey]foldLabelShape
}

// shapeFoldLabel caches shaped capsule digits per (label, font size) so painting
// and hit-testing don't reshape text every frame.
func shapeFoldLabel(label string, size float32) foldLabelShape {
	key := foldLabelKey{label: label, size: size}
	foldLabelCache.Lock()
	defer foldLabelCache.Unlock()
	if s, ok := foldLabelCache.m[key]; ok {
		return s
	}
	if foldLabelCache.m == nil || len(foldLabelCache.m) > 256 {
		foldLabelCache.m = make(map[foldLabelKey]foldLabelShape)
	}
	fnt := ui.Font{
		Family: theme.DefaultUIFontStack(),
		Size:   size,
		Weight: theme.WeightControl,
	}
	s := foldLabelShape{glyphs: ui.Shape(label, fnt), fm: fnt.Metrics()}
	for _, g := range s.glyphs {
		s.textW = max(s.textW, g.X+g.Advance)
	}
	foldLabelCache.m[key] = s
	return s
}

// foldBadgeCoarseRect is a cheap upper bound of the capsule rect (no text shaping),
// used for viewport culling and hit-test rejection.
func foldBadgeCoarseRect(n *Node, scale float32, exportMode bool) (x0, y0, x1, y1 float32) {
	_, ay, sign, _, nearX, worldH, effScale := nodeFoldBadgeBase(n, scale, exportMode)
	maxW := max(layoutFoldPillMinW, float32(10)*theme.FontMicro) * (effScale / scale)
	x0, x1 = nearX, nearX+maxW
	if sign < 0 {
		x0, x1 = nearX-maxW, nearX
	}
	return x0, ay - worldH*0.5, x1, ay + worldH*0.5
}

func nodeFoldBadgeAtScale(n *Node, scale float32, exportMode bool) foldBadgeLayout {
	if scale <= 0 {
		scale = 1
	}
	return foldBadgeWithCount(n, scale, exportMode, n.DescendantCount())
}

func foldBadgeWithCount(n *Node, scale float32, exportMode bool, count int) foldBadgeLayout {
	_, ay, sign, stem, nearX, worldH, effScale := nodeFoldBadgeBase(n, scale, exportMode)
	shaped := shapeFoldLabel(strconv.Itoa(count), theme.FontMicro*effScale)
	glyphs, textW := shaped.glyphs, shaped.textW
	screenW := max(layoutFoldPillMinW*effScale, textW+layoutFoldPillPadX*2*effScale)
	worldW := screenW / scale
	x := nearX
	if sign < 0 {
		x = nearX - worldW
	}
	return foldBadgeLayout{
		x:        x,
		y:        ay - worldH*0.5,
		w:        worldW,
		h:        worldH,
		nearX:    nearX,
		stem:     stem,
		cy:       ay,
		effScale: effScale,
		textW:    textW,
		glyphs:   glyphs,
		fm:       shaped.fm,
	}
}

func nodeLinkBadgeCircle(n *Node) worldCircle {
	cx := n.X + n.W - nodePadRight(n) - layoutLinkBadge*0.5
	cy := nodeFirstLineCenterY(n)
	return worldCircle{cx: cx, cy: cy, r: layoutLinkBadge * 0.5}
}

func nodeLinkBadgeCircleAtScale(n *Node, scale float32) worldCircle {
	base := nodeLinkBadgeCircle(n)
	base.r = effectiveWorldRadius(base.r, scale, minLinkBadgeScreenR)
	return base
}

// nodeFoldButtonAtScale places the collapse (−) button on the branch edge of an expanded parent.
// That spot only ever folds: a collapsed node shows its count capsule there instead.
func nodeFoldButtonAtScale(n *Node, readOnly bool, scale float32) (btn worldCircle, show bool) {
	if n == nil || readOnly || n.Folded || len(n.Children) == 0 {
		return
	}
	if scale <= 0 {
		scale = 1
	}
	r := effectiveWorldRadius(layoutActionBtnR, scale, minActionBtnScreenR)
	edgeX, ay, sign := nodeAnchor(n)
	return worldCircle{cx: edgeX + sign*max(float32(12), r+4/scale), cy: ay, r: r}, true
}

func isNodeVisibleInTree(n *Node) bool {
	if n == nil {
		return false
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Folded {
			return false
		}
	}
	return true
}

func hoverBridgeHit(n *Node, wx, wy, targetX, targetHalfH, hitPad float32) bool {
	edgeX, ay, _ := nodeAnchor(n)
	dx := targetX - edgeX
	if dx == 0 {
		return false
	}
	t := (wx - edgeX) / dx
	if t < 0 || t > 1 {
		return false
	}
	nTop, nBot := n.Y-n.H/2, n.Y+n.H/2
	tTop, tBot := ay-targetHalfH-hitPad, ay+targetHalfH+hitPad
	startTop := min(nTop, tTop)
	startBot := max(nBot, tBot)
	top := startTop + (tTop-startTop)*t
	bot := startBot + (tBot-startBot)*t
	return wy >= top && wy <= bot
}

// HitTestWithActions extends HitTestAtScale by testing the floating collapse (−) button
// on activeIDs (hovered node, then the single selected node) and preserving a tapered
// hover bridge between the node edge and that button or fold capsule.
func HitTestWithActions(root *Node, activeIDs [2]int, readOnly bool, wx, wy, scale float32) HitResult {
	hit := hitActionsCore(root, activeIDs, readOnly, wx, wy, scale)
	if hit.Node != nil || root == nil {
		return hit
	}
	return hitTestExtendedAtScale(root, wx, wy, scale)
}

func hitActionsCore(root *Node, activeIDs [2]int, readOnly bool, wx, wy, scale float32) HitResult {
	if root == nil {
		return HitResult{}
	}
	if scale <= 0 {
		scale = 1
	}
	hitPad := 2.0 / scale
	if !readOnly {
		seen := [2]int{}
		for idx, id := range activeIDs {
			if id == 0 || (idx == 1 && id == seen[0]) {
				continue
			}
			seen[idx] = id
			n := root.FindByID(id)
			if n == nil || !isNodeVisibleInTree(n) {
				continue
			}
			if btn, show := nodeFoldButtonAtScale(n, readOnly, scale); show && btn.hit(wx, wy, hitPad) {
				return HitResult{Kind: HitHoverFold, Node: n}
			}
		}
	}

	hit := hitTestCoreAtScale(root, wx, wy, scale)
	if hit.Kind != HitNone {
		return hit
	}

	// Keep hover sticky across the small corridor between the hovered node's edge and its action button or fold badge.
	if activeIDs[0] != 0 {
		if n := root.FindByID(activeIDs[0]); n != nil && isNodeVisibleInTree(n) {
			if n.Folded && len(n.Children) > 0 {
				_, _, sign, _, nearX, worldH, _ := nodeFoldBadgeBase(n, scale, false)
				// Extend to the cap's circle center so the bridge meets the capsule hit shape without a gap.
				if hoverBridgeHit(n, wx, wy, nearX+sign*worldH*0.5, worldH*0.5, hitPad) {
					return HitResult{Kind: HitNone, Node: n}
				}
			} else if btn, show := nodeFoldButtonAtScale(n, readOnly, scale); show && hoverBridgeHit(n, wx, wy, btn.cx, btn.r, hitPad) {
				return HitResult{Kind: HitNone, Node: n}
			}
		}
	}
	return HitResult{}
}

// nodeDiffActionButtonsAtScale places the ✓ / ✕ circular action buttons just outside
// a changed node's outward edge (clear of any collapsed count capsule), clamping to
// a minimum 7.5px screen radius so they remain clickable at every zoom level.
func nodeDiffActionButtonsAtScale(n *Node, scale float32) (acceptBtn, rejectBtn worldCircle) {
	if n == nil {
		return
	}
	if scale <= 0 {
		scale = 1
	}
	r := effectiveWorldRadius(layoutDiffActionBtnR, scale, minDiffActionScreenR)
	edgeX, _, sign := nodeAnchor(n)
	cy := n.Y
	startX := edgeX
	if n.Folded && len(n.Children) > 0 {
		fb := nodeFoldBadgeAtScale(n, scale, false)
		if sign > 0 {
			startX = fb.x + fb.w
		} else {
			startX = fb.x
		}
	}
	gap := max(float32(6), 5/scale)
	btnGap := max(float32(4), 4/scale)
	if sign > 0 {
		acceptBtn = worldCircle{cx: startX + gap + r, cy: cy, r: r}
		rejectBtn = worldCircle{cx: startX + gap + r*3 + btnGap, cy: cy, r: r}
	} else {
		rejectBtn = worldCircle{cx: startX - gap - r, cy: cy, r: r}
		acceptBtn = worldCircle{cx: startX - gap - r*3 - btnGap, cy: cy, r: r}
	}
	return acceptBtn, rejectBtn
}

func hoverDiffBridgeHit(n *Node, wx, wy, scale, hitPad float32) bool {
	if n == nil {
		return false
	}
	acceptBtn, rejectBtn := nodeDiffActionButtonsAtScale(n, scale)
	edgeX, _, sign := nodeAnchor(n)
	farX := rejectBtn.cx + rejectBtn.r
	if sign < 0 {
		farX = acceptBtn.cx - acceptBtn.r
	}
	dx := farX - edgeX
	if dx == 0 {
		return false
	}
	t := (wx - edgeX) / dx
	if t < 0 || t > 1 {
		return false
	}
	nTop, nBot := n.Y-n.H/2, n.Y+n.H/2
	tTop, tBot := n.Y-acceptBtn.r-hitPad, n.Y+acceptBtn.r+hitPad
	startTop := min(nTop, tTop)
	startBot := max(nBot, tBot)
	top := startTop + (tTop-startTop)*t
	bot := startBot + (tBot-startBot)*t
	return wy >= top && wy <= bot
}

// HitTestWithDiffActions tests ✓ / ✕ vector buttons on hovered/selected changed nodes
// before core node/fold-badge hit testing, keeping a sticky hover bridge to both buttons.
func HitTestWithDiffActions(root *Node, activeIDs [2]int, diffMeta map[int]*DiffNodeMeta, wx, wy, scale float32) HitResult {
	if root == nil {
		return HitResult{}
	}
	if scale <= 0 {
		scale = 1
	}
	hitPad := 2.0 / scale
	if len(diffMeta) > 0 {
		seen := [2]int{}
		for idx, id := range activeIDs {
			if id == 0 || (idx == 1 && id == seen[0]) {
				continue
			}
			seen[idx] = id
			dm := diffMeta[id]
			if dm == nil || dm.Kind == DiffUnchanged {
				continue
			}
			n := root.FindByID(id)
			if n == nil || !isNodeVisibleInTree(n) {
				continue
			}
			acceptBtn, rejectBtn := nodeDiffActionButtonsAtScale(n, scale)
			if acceptBtn.hit(wx, wy, hitPad) {
				return HitResult{Kind: HitDiffAccept, Node: n}
			}
			if rejectBtn.hit(wx, wy, hitPad) {
				return HitResult{Kind: HitDiffReject, Node: n}
			}
		}
	}

	hit := hitTestCoreAtScale(root, wx, wy, scale)
	if hit.Kind != HitNone {
		return hit
	}

	if activeIDs[0] != 0 {
		if n := root.FindByID(activeIDs[0]); n != nil && isNodeVisibleInTree(n) {
			if dm := diffMeta[n.ID]; dm != nil && dm.Kind != DiffUnchanged {
				if hoverDiffBridgeHit(n, wx, wy, scale, hitPad) {
					return HitResult{Kind: HitNone, Node: n}
				}
			}
			if n.Folded && len(n.Children) > 0 {
				_, _, sign, _, nearX, worldH, _ := nodeFoldBadgeBase(n, scale, false)
				if hoverBridgeHit(n, wx, wy, nearX+sign*worldH*0.5, worldH*0.5, hitPad) {
					return HitResult{Kind: HitNone, Node: n}
				}
			}
		}
	}
	return hitTestExtendedAtScale(root, wx, wy, scale)
}

// HitTest finds which node, link badge, task checkbox, or fold badge lies under world point (wx, wy).
func HitTest(root *Node, wx, wy float32) HitResult {
	return HitTestAtScale(root, wx, wy, 1)
}

// HitTestAtScale matches the rendered minimum screen-space geometry for badges at any zoom level.
func HitTestAtScale(root *Node, wx, wy, scale float32) HitResult {
	if hit := hitTestCoreAtScale(root, wx, wy, scale); hit.Kind != HitNone {
		return hit
	}
	return hitTestExtendedAtScale(root, wx, wy, scale)
}

// hitTestCoreAtScale tests badges, checkboxes and the painted node rects only.
func hitTestCoreAtScale(root *Node, wx, wy, scale float32) HitResult {
	if root == nil {
		return HitResult{}
	}
	if scale <= 0 {
		scale = 1
	}
	badgePad := 2.0 / scale

	// Fold capsules: collect candidates in paint order, then test topmost-first,
	// exact shape before the tolerance pad, so overlapping capsules at low zoom
	// expand the one actually drawn under the pointer.
	var badges []*Node
	var collect func(n *Node)
	collect = func(n *Node) {
		if n.Folded {
			if len(n.Children) > 0 {
				x0, y0, x1, y1 := foldBadgeCoarseRect(n, scale, false)
				if wx >= x0-badgePad && wx <= x1+badgePad && wy >= y0-badgePad && wy <= y1+badgePad {
					badges = append(badges, n)
				}
			}
			return
		}
		for _, ch := range n.Children {
			collect(ch)
		}
	}
	collect(root)
	if len(badges) > 0 {
		fbs := make([]foldBadgeLayout, len(badges))
		for i, n := range badges {
			fbs[i] = nodeFoldBadgeAtScale(n, scale, false)
		}
		for _, pad := range [2]float32{0, badgePad} {
			for i := len(badges) - 1; i >= 0; i-- {
				if fbs[i].hit(wx, wy, pad) {
					return HitResult{Kind: HitFoldBadge, Node: badges[i]}
				}
			}
		}
	}

	var hit HitResult
	var walk func(n *Node) bool
	walk = func(n *Node) bool {
		if n.Virtual {
			for _, ch := range n.Children {
				if walk(ch) {
					return true
				}
			}
			return false
		}

		// Check link badge using the exact scale-clamped circle geometry used for painting.
		if strings.TrimSpace(n.Link) != "" {
			lb := nodeLinkBadgeCircleAtScale(n, scale)
			if lb.hit(wx, wy, badgePad) {
				hit = HitResult{Kind: HitLinkBadge, Node: n}
				return true
			}
		}

		// Pass 1: Core node rect.
		top := n.Y - n.H/2 - 2
		bot := n.Y + n.H/2 + 3
		if wx >= n.X-2 && wx <= n.X+n.W+2 && wy >= top && wy <= bot {
			if n.Task != nil || n.group {
				tx := nodeContentLeft(n)
				ty := nodeFirstLineCenterY(n)
				if wx >= tx-3 && wx <= tx+layoutTaskBox+4 && wy >= ty-layoutTaskBox/2-3 && wy <= ty+layoutTaskBox/2+3 {
					hit = HitResult{Kind: HitCheckbox, Node: n}
					return true
				}
			}
			hit = HitResult{Kind: HitNode, Node: n}
			return true
		}

		if n.Folded {
			return false
		}
		for _, ch := range n.Children {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	walk(root)
	return hit
}

// hitTestExtendedAtScale widens node rows horizontally and captures the child end of
// incoming connectors, keeping vertical padding tight so blank gaps between compact
// rows still start box selection.
func hitTestExtendedAtScale(root *Node, wx, wy, scale float32) HitResult {
	if root == nil {
		return HitResult{}
	}
	if scale <= 0 {
		scale = 1
	}
	inPad := clampFloat32(6.0/scale, 4.0, 10.0)
	outPad := clampFloat32(3.0/scale, 2.5, 5.0)
	const rowPadTop = float32(2)
	const rowPadBot = float32(3)
	lineTol := clampFloat32(3.0/scale, 3.0, 6.0)
	lineTol2 := lineTol * lineTol

	var bestNode *Node
	bestDist2 := float32(1e18)
	var walkExtended func(n *Node)
	walkExtended = func(n *Node) {
		if n.Virtual {
			for _, ch := range n.Children {
				walkExtended(ch)
			}
			return
		}
		dir := n.Dir
		if dir == 0 {
			dir = 1
		}
		x0, x1 := n.X-inPad, n.X+n.W+outPad
		if dir < 0 {
			x0, x1 = n.X-outPad, n.X+n.W+inPad
		}
		y0, y1 := n.Y-n.H/2-rowPadTop, n.Y+n.H/2+rowPadBot
		if wx >= x0 && wx <= x1 && wy >= y0 && wy <= y1 {
			if d2 := nodeRectDist2(n, wx, wy); d2 < bestDist2 {
				bestDist2 = d2
				bestNode = n
			}
		}

		if n.Parent != nil && !n.Parent.Virtual {
			par := n.Parent
			px := par.X
			if dir > 0 {
				px = par.X + par.W
			}
			py := par.Y
			nx := n.X + n.W
			if dir > 0 {
				nx = n.X
			}
			ny := n.Y
			// Leave the parent's hover-action bridge corridor untouched while capturing the child end.
			if float32(math.Abs(float64(wx-px))) > 14 {
				minCX, maxCX := min(px, nx)-lineTol, max(px, nx)+lineTol
				minCY, maxCY := min(py, ny)-lineTol, max(py, ny)+lineTol
				if wx >= minCX && wx <= maxCX && wy >= minCY && wy <= maxCY {
					var buf [33][2]float32
					look := n.layoutLook
					pts := look.points(&buf, px, py, nx, ny, 1, n.Depth == 1, n.branchInset)
					for i := 1; i < len(pts); i++ {
						// A common vertical stem has no single selectable child.
						if (n.Depth > 1 && i < len(pts)-6 && look != sketchLook && look != pillLook) || (look == chartLook && i < len(pts)-1) {
							continue
						}
						prevX, prevY := pts[i-1][0], pts[i-1][1]
						curX, curY := pts[i][0], pts[i][1]
						if d2 := pointSegDist2(wx, wy, prevX, prevY, curX, curY); d2 <= lineTol2 && d2 < bestDist2 {
							bestDist2 = d2
							bestNode = n
						}

					}
				}
			}
		}

		if n.Folded {
			return
		}
		for _, ch := range n.Children {
			walkExtended(ch)
		}
	}
	walkExtended(root)
	if bestNode != nil {
		return HitResult{Kind: HitNode, Node: bestNode}
	}
	return HitResult{}
}

func cubicBezier1D(p0, p1, p2, p3, t float32) float32 {
	u := 1 - t
	return u*u*u*p0 + 3*u*u*t*p1 + 3*u*t*t*p2 + t*t*t*p3
}

func pointSegDist2(px, py, ax, ay, bx, by float32) float32 {
	abx, aby := bx-ax, by-ay
	apx, apy := px-ax, py-ay
	abLen2 := abx*abx + aby*aby
	if abLen2 <= 1e-6 {
		return apx*apx + apy*apy
	}
	t := clampFloat32((apx*abx+apy*aby)/abLen2, 0, 1)
	cx, cy := ax+t*abx, ay+t*aby
	dx, dy := px-cx, py-cy
	return dx*dx + dy*dy
}

func nodeRectDist2(n *Node, wx, wy float32) float32 {
	dx := max(float32(0), max(n.X-wx, wx-(n.X+n.W)))
	dy := max(float32(0), max((n.Y-n.H*0.5)-wy, wy-(n.Y+n.H*0.5)))
	return dx*dx + dy*dy
}

// DragDropPos indicates where a dragged node will be placed relative to a target node.
type DragDropPos uint8

const (
	DropNone DragDropPos = iota
	DropInside
	DropBefore
	DropAfter
)

// dropSlot returns the insertion index before detaching the selected branches.
func dropSlot(nodes []*Node, target *Node, pos DragDropPos) (*Node, int) {
	if len(nodes) == 0 || target == nil {
		return nil, 0
	}
	for _, n := range nodes {
		if n.IsTopic() || n.Parent == nil || n.IsAncestorOf(target) {
			return nil, 0
		}
	}
	parent, idx := target, len(target.Children)
	switch pos {
	case DropInside:
	case DropBefore, DropAfter:
		if target.IsTopic() || target.Parent == nil {
			return nil, 0
		}
		parent, idx = target.Parent, target.IndexInParent()
		if pos == DropAfter {
			idx++
		}
	default:
		return nil, 0
	}
	start := idx
	if pos != DropAfter {
		start -= len(nodes)
	}
	if start >= 0 && start+len(nodes) <= len(parent.Children) && slices.Equal(parent.Children[start:start+len(nodes)], nodes) {
		return nil, 0
	}
	return parent, idx
}

func hitTestDropTarget(root *Node, nodes []*Node, wx, wy float32) (*Node, DragDropPos) {
	if root == nil || len(nodes) == 0 {
		return nil, DropNone
	}
	moving := make(map[*Node]bool, len(nodes))
	for _, n := range nodes {
		moving[n] = true
	}
	// Dragging onto the dragged node itself or any visible descendant always cancels.
	var hitSelfOrDesc func(n *Node) bool
	hitSelfOrDesc = func(n *Node) bool {
		if wx >= n.X-4 && wx <= n.X+n.W+4 && wy >= n.Y-n.H/2-4 && wy <= n.Y+n.H/2+4 {
			return true
		}
		if n.Folded {
			return false
		}
		for _, ch := range n.Children {
			if hitSelfOrDesc(ch) {
				return true
			}
		}
		return false
	}
	for _, n := range nodes {
		if hitSelfOrDesc(n) {
			return nil, DropNone
		}
	}
	// Prefer nesting over the body of a node,
	// clearly past its outward edge (mirrored for left-side branches), or over the root topic.
	var insideTarget *Node
	var findInside func(n *Node) bool
	findInside = func(n *Node) bool {
		if moving[n] {
			return false
		}
		if n.Virtual {
			for _, ch := range n.Children {
				if findInside(ch) {
					return true
				}
			}
			return false
		}
		if n.IsTopic() {
			padX := float32(10)
			if !n.IsOpen() {
				padX = 48
			}
			if wx >= n.X-padX && wx <= n.X+n.W+padX && wy >= n.Y-n.H/2-10 && wy <= n.Y+n.H/2+10 {
				insideTarget = n
				return true
			}
		} else {
			dir := n.Dir
			if dir == 0 {
				dir = 1
			}
			// Leave narrow strips along the top and bottom for sibling sorting.
			if wx >= n.X-5 && wx <= n.X+n.W+5 && wy >= n.Y-n.H*.35 && wy <= n.Y+n.H*.35 {
				insideTarget = n
				return true
			}
			outward := wx - (n.X + n.W)
			if dir < 0 {
				outward = n.X - wx
			}
			const minOutward = float32(0)
			maxOutward := float32(68)
			if n.IsOpen() {
				maxOutward = max(layoutHGap*0.55, minOutward+8)
			}
			dy := float32(math.Abs(float64(wy - n.Y)))
			if outward >= minOutward && outward <= maxOutward && dy <= n.H*0.5 {
				insideTarget = n
				return true
			}
		}
		if n.Folded {
			return false
		}
		for _, ch := range n.Children {
			if findInside(ch) {
				return true
			}
		}
		return false
	}
	if findInside(root) {
		if parent, _ := dropSlot(nodes, insideTarget, DropInside); parent == nil {
			return nil, DropNone
		}
		return insideTarget, DropInside
	}

	// Step 2: Reorder / reparent by finding the nearest sibling gap vertically within
	// the hovered branch column (supports same-branch and cross-branch sibling lists).
	type siblingGroup struct {
		parent   *Node
		dir      int
		siblings []*Node
	}
	var groups []siblingGroup
	var collectGroups func(p *Node)
	collectGroups = func(p *Node) {
		if p == nil || !p.IsOpen() || moving[p] {
			return
		}
		if p.IsTopic() {
			var rightSibs, leftSibs []*Node
			for _, ch := range p.Children {
				if ch.Dir < 0 {
					leftSibs = append(leftSibs, ch)
				} else {
					rightSibs = append(rightSibs, ch)
				}
			}
			if len(rightSibs) > 0 {
				groups = append(groups, siblingGroup{parent: p, dir: 1, siblings: rightSibs})
			}
			if len(leftSibs) > 0 {
				groups = append(groups, siblingGroup{parent: p, dir: -1, siblings: leftSibs})
			}
		} else {
			dir := p.Dir
			if dir == 0 {
				dir = 1
			}
			groups = append(groups, siblingGroup{parent: p, dir: dir, siblings: p.Children})
		}
		for _, ch := range p.Children {
			collectGroups(ch)
		}
	}
	collectGroups(root)

	// In the two-sided layout the root's children are split by index, so a slot only
	// counts when the moved node would really land on that side after the move.
	landsOnSide := func(g siblingGroup, target *Node, pos DragDropPos) bool {
		topic := g.parent
		bothMode := topic.IsTopic() && topic.W > 0 && float32(math.Abs(float64(topic.X+topic.W/2))) < 0.5
		if !bothMode {
			return true
		}
		n := len(topic.Children)
		idx := target.IndexInParent()
		if pos == DropAfter {
			idx++
		}
		targetIndex := idx
		for i, ch := range topic.Children {
			if moving[ch] && i < targetIndex {
				idx--
			}
		}
		for _, node := range nodes {
			if node.Parent != topic {
				n++
			}
		}
		k := (n + 1) / 2
		if g.dir > 0 {
			return idx < k
		}
		return idx >= k
	}

	var bestTarget *Node
	bestPos := DropNone
	bestDy := float32(0)
	bestDx := float32(0)
	hasBest := false

	for _, g := range groups {
		sibs := g.siblings
		first := sibs[0]
		last := sibs[len(sibs)-1]
		gMinY := min(first.Y-first.H*0.5, first.Y-first.SubH*0.5) - 24
		gMaxY := max(last.Y+last.H*0.5, last.Y+last.SubH*0.5) + 24
		if wy < gMinY || wy > gMaxY {
			continue
		}

		slotIdx := len(sibs)
		for i, s := range sibs {
			if wy < s.Y {
				slotIdx = i
				break
			}
		}

		// Insertion gap of this slot: the vertical span the indicator line sits in.
		var candTarget *Node
		var candPos DragDropPos
		var refA, refB *Node
		var gapTop, gapBot float32
		switch {
		case slotIdx == 0:
			candTarget, candPos, refA = first, DropBefore, first
			gapTop, gapBot = first.Y-first.H*0.5-24, first.Y-first.H*0.5
		case slotIdx == len(sibs):
			candTarget, candPos, refA = last, DropAfter, last
			gapTop, gapBot = last.Y+last.H*0.5, last.Y+last.H*0.5+24
		default:
			prev := sibs[slotIdx-1]
			next := sibs[slotIdx]
			refA, refB = prev, next
			prevBot := prev.Y + prev.H*0.5
			nextTop := next.Y - next.H*0.5
			gapTop, gapBot = prevBot, nextTop
			if wy <= (prevBot+nextTop)*0.5 {
				candTarget, candPos = prev, DropAfter
			} else {
				candTarget, candPos = next, DropBefore
			}
		}

		nearX := first.X
		if g.dir < 0 {
			nearX = first.X + first.W
		}
		var minX, maxX float32
		if g.dir > 0 {
			minX = nearX
			maxX = max(nearX+56, refA.X+refA.W)
			if refB != nil {
				maxX = max(maxX, refB.X+refB.W)
			}
		} else {
			maxX = nearX
			minX = min(nearX-56, refA.X)
			if refB != nil {
				minX = min(minX, refB.X)
			}
		}
		if wx < minX-20 || wx > maxX+20 {
			continue
		}
		if !landsOnSide(g, candTarget, candPos) {
			continue
		}

		// Vertical distance to the slot's own gap decides first; among equally close
		// slots, the column whose near edge the pointer most recently crossed wins.
		dy := float32(0)
		if wy < gapTop {
			dy = gapTop - wy
		} else if wy > gapBot {
			dy = wy - gapBot
		}
		dx := wx - nearX
		if g.dir < 0 {
			dx = nearX - wx
		}
		if dx < 0 {
			dx = 1000 - dx
		}
		if !hasBest || dy < bestDy-4 || (dy <= bestDy+4 && dx < bestDx) {
			hasBest = true
			bestDy, bestDx = dy, dx
			bestTarget, bestPos = candTarget, candPos
		}
	}

	if parent, _ := dropSlot(nodes, bestTarget, bestPos); !hasBest || parent == nil {
		return nil, DropNone
	}
	return bestTarget, bestPos
}

func nodeContentLeft(n *Node) float32 {
	switch n.Depth {
	case 0:
		return n.X + 18
	case 1:
		return n.X + 12
	default:
		return n.X + 8
	}
}

func nodeTextCenterY(n *Node) float32 {

	return n.Y
}

func nodeFirstLineCenterY(n *Node) float32 {
	lineH := nodeLineHeight(n.Depth)
	textBlockH := max(n.H-(nodeBaseHeight(n.Depth)-lineH), lineH)
	return nodeTextCenterY(n) - textBlockH*0.5 + lineH*0.5
}

func motionPhase(now, start time.Time, duration time.Duration) float32 {
	if start.IsZero() {
		return 1
	}
	t := clampFloat32(float32(now.Sub(start))/float32(duration), 0, 1)
	return t * t * (3 - 2*t)
}

func (m *nodeMotion) progress(now time.Time, target float32) float32 {
	if m == nil || m.task.IsZero() {
		return target
	}
	return lerpFloat32(m.fromProgress, target, motionPhase(now, m.task, taskDuration))
}

type branchTip struct {
	inset       float32
	customTone  bool
	x, y        float32
	dir, branch int
}

func incomingTip(n *Node) branchTip {
	x, y := n.X, n.Y
	if n.Dir < 0 {
		x += n.W
	}

	return branchTip{x: x, y: y, dir: n.Dir, branch: n.Branch, inset: n.branchInset, customTone: n.customTone}
}

// selShape is a selection highlight in world units, so one shape can glide
// between a pill, a card and a leaf while the camera moves.
type selShape struct {
	x, y, w, h, rad float32
	fill, stroke    float32 // alpha of the tint and of the accent outline
	width           float32 // outline width before zoom
}

func (a selShape) lerp(b selShape, t float32) selShape {
	return selShape{
		x: lerpFloat32(a.x, b.x, t), y: lerpFloat32(a.y, b.y, t),
		w: lerpFloat32(a.w, b.w, t), h: lerpFloat32(a.h, b.h, t),
		rad:  lerpFloat32(a.rad, b.rad, t),
		fill: lerpFloat32(a.fill, b.fill, t), stroke: lerpFloat32(a.stroke, b.stroke, t),
		width: lerpFloat32(a.width, b.width, t),
	}
}

// nodeSelShape mirrors the resting single-selection look painted by PaintScene.
func nodeSelShape(n *Node) selShape {
	const pad = 3
	ring := selShape{x: n.X - pad, y: n.Y - n.H/2 - pad, w: n.W + pad*2, h: n.H + pad*2, stroke: 1, width: 1.6}
	style := n.layoutLook.preset(n)
	switch {
	case style > 0:
		if pr := presetRadius(ui.Rect{W: n.W, H: n.H}, style, 1); pr > 0 {
			ring.rad = pr + pad
		}
		return ring
	case n.Depth == 0:
		ring.rad = min(n.H*0.5, layoutRootH*0.5) + pad
		return ring
	case n.Depth == 1:
		return selShape{x: n.X, y: n.Y - n.H/2, w: n.W, h: n.H, rad: theme.RadiusMD, fill: 1, stroke: 1, width: 1.5}
	default:
		return selShape{x: n.X, y: n.Y - n.H/2, w: n.W, h: max(n.H, 1), rad: theme.RadiusSM, fill: 1, stroke: 0.75, width: 1.1}
	}
}

// PaintOptions configures how PaintScene renders a mind map onto a ui.Painter.
type PaintOptions struct {
	previewLook   *mapLook
	scene         *sceneIndex
	motions       map[*Node]*nodeMotion
	focus         *focusFx
	SelectedID    int
	SelectedIDs   map[int]bool
	PeerPresences map[int][]PeerNodePresence
	Now           time.Time
	HoveredID     int
	HoveredHit    HitKind
	EditingID     int
	Palette       theme.Palette
	// Background fills the viewport before painting if FillBackground is true.
	FillBackground bool
	Background     ui.Color
	// ForceLabels keeps node text visible even at small export scales.
	ForceLabels bool
	ReadOnly    bool
	ExportMode  bool

	// LinkStatusFn classifies a node's link target for visual badge styling.
	LinkStatusFn func(target string) LinkStatus

	// Canvas find highlight state.
	FindActive    bool
	FindMatchIDs  map[int]bool
	FindCurrentID int

	// Drag-and-drop preview state (all zero when not dragging).
	DragNodeID   int
	DragTargetID int
	DragPos      DragDropPos
	DragGhostX   float32 // Pointer X relative to viewport r.X
	DragGhostY   float32 // Pointer Y relative to viewport r.Y

	// Box-selection marquee in canvas-local DIPs relative to r.X, r.Y.
	BoxSelectActive bool
	BoxSelectRect   ui.Rect

	// Active selected annotation mark ID (frame / summary / relation).
	SelectedMarkID string
	HoveredMarkID  string
	relationDrag   *relationDrag

	// Live dashed relation preview while picking the destination topic.
	RelationPreviewFromID int
	RelationPreviewX      float32
	RelationPreviewY      float32

	// FoldButtonID keeps the collapse (−) button visible on the selected node without hover.
	FoldButtonID int

	// Diff enables read-only tree-diff visual annotations and ✓ / ✕ hover buttons when non-nil.
	Diff *PaintDiffOptions
}

// PaintDiffOptions configures semantic diff node styling and per-node ✓ / ✕ action buttons.
type PaintDiffOptions struct {
	Meta             map[int]*DiffNodeMeta
	AncestorOfChange map[int]bool
	Colors           theme.MindMapDiffColors
	ActionNodeIDs    [2]int
}

// PaintScene renders the entire mind map (edges, nodes, checkboxes, links, fold badges,
// selection ring) into viewport r using Camera cam. Uses viewport culling so 10,000+ nodes
// render smoothly at 60fps. Shared by both the live interactive canvas and PNG/PDF export.
func PaintScene(p *ui.Painter, root *Node, r ui.Rect, cam Camera, opt PaintOptions) {
	if p == nil || root == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	pal := opt.Palette
	bg := opt.Background
	if bg.A == 0 {
		bg = pal.CodeBG
	}
	if opt.FillBackground {
		p.Fill(r, bg, 0)
	}
	if opt.ExportMode {
		opt.previewLook = nil
	}
	scale := cam.Scale
	if scale <= 0 {
		scale = 1
	}

	isDragged := func(n *Node) bool {
		if opt.DragNodeID == 0 {
			return false
		}
		for ; n != nil; n = n.Parent {
			if n.ID == opt.DragNodeID || opt.SelectedIDs[n.ID] && !n.IsTopic() {
				return true
			}
		}
		return false
	}
	var draggedNode *Node
	if opt.DragNodeID != 0 {
		draggedNode = root.FindByID(opt.DragNodeID)
	}

	// Visible world rect with margin for curves and strokes.
	margin := float32(64) / scale
	visMinX := cam.X - margin
	visMaxX := cam.X + r.W/scale + margin
	visMinY := cam.Y - margin
	visMaxY := cam.Y + r.H/scale + margin

	wxToScreen := func(wx float32) float32 { return r.X + (wx-cam.X)*scale }
	wyToScreen := func(wy float32) float32 { return r.Y + (wy-cam.Y)*scale }
	now := opt.Now
	if now.IsZero() {
		now = time.Now()
	}

	// A single selection moving to another node glides there instead of blinking.
	var glideTo *Node
	var glideShape selShape
	glideT := float32(1)
	if fx := opt.focus; fx != nil {
		fx.hasCur = false
		if fx.to != nil && !fx.start.IsZero() && fx.to.W > 0 && fx.to.ID == opt.SelectedID && opt.EditingID == 0 &&
			len(opt.SelectedIDs) <= 1 && opt.DragNodeID == 0 && !opt.BoxSelectActive {
			if t := clampFloat32(float32(now.Sub(fx.start))/float32(focusDuration), 0, 1); t < 1 {
				glideT = 1 - (1-t)*(1-t)*(1-t)
				glideShape = fx.fromShape.lerp(nodeSelShape(fx.to), glideT)
				glideTo = fx.to
				fx.cur, fx.hasCur = glideShape, true
			}
		}
	}

	p.Clip(r, 0, func() {
		view := Bounds{visMinX, visMinY, visMaxX, visMaxY}
		var marks []*markerShape
		if opt.scene != nil {
			marks = opt.scene.marks
		} else {
			marks = markerShapes(root)
		}
		var selectedRelation *markerShape
		if !opt.ExportMode && opt.SelectedMarkID != "" {
			for i, a := range marks {
				if a.ID != opt.SelectedMarkID || a.Kind != "relation" {
					continue
				}
				selectedRelation = a
				if d := opt.relationDrag; d != nil && d.id == a.ID && d.moved {
					preview := *a
					if d.bending {
						preview.applyBend(d.deltaX, d.deltaY)
					} else {
						preview.anchors[d.end] = d.anchor
						preview.route(root, marks)
					}
					marks = append([]*markerShape(nil), marks...)
					marks[i] = &preview
					selectedRelation = &preview
				}
				break
			}
		}
		paintMarkers(p, marks, pal, cam, r, opt.SelectedMarkID, opt.HoveredMarkID, opt.previewLook)
		// Paint the same branch geometry for live, animated and exported maps.
		var fan branchFan
		var paintEdges func(*Node, time.Time, int)
		paintEdges = func(n *Node, opened time.Time, level int) {
			m := opt.motions[n]
			look := n.paintLook(opt.previewLook)
			col := look.color(n, pal)

			var diffDashedEdge bool
			if opt.Diff != nil {
				dc := opt.Diff.Colors
				if dm := opt.Diff.Meta[n.ID]; dm != nil && dm.Kind != DiffUnchanged {

					switch dm.Kind {
					case DiffAdded:
						col = dc.AddEdge
						if dm.Decision == DecisionRejected {
							col = col.Alpha(dc.RejectedFade)
						}
					case DiffModified:
						col = dc.ModEdge
						if dm.Decision == DecisionRejected {
							col = col.Alpha(dc.RejectedFade)
						}
					case DiffDeleted:
						if dm.Decision == DecisionRejected {
							col = col.Alpha(dc.RejectedFade)
						} else {
							col = dc.DelEdge
							diffDashedEdge = true
						}
					}
				} else if opt.Diff.AncestorOfChange[n.ID] {
					col = col.Alpha(dc.AncestorEdge)
				} else {
					col = col.Alpha(dc.DimAlpha)
				}
			}
			if isDragged(n) {
				col = col.Alpha(0.35)
			} else if opt.FindActive && !opt.FindMatchIDs[n.ID] {
				col = col.Alpha(0.28)
			}
			if n.Parent != nil && !n.Parent.Virtual && !n.Virtual {
				par := n.Parent
				d := n.Dir
				px := par.X
				if d > 0 {
					px = par.X + par.W
				}
				py := par.Y
				tip := incomingTip(n)
				nx, ny := tip.x, tip.y
				edgeMinX := min(px, min(n.X, n.X+n.W))
				edgeMaxX := max(px, max(n.X, n.X+n.W))
				edgeMinY := min(py, ny)
				edgeMaxY := max(py, ny)
				if edgeMaxX >= visMinX && edgeMinX <= visMaxX && edgeMaxY >= visMinY && edgeMinY <= visMaxY {
					if opt.scene != nil && opt.Diff == nil && !opt.FindActive && draggedNode == nil && !n.Folded && look != pillLook && look != sketchLook && look != chartLook && fan.overlaps(n, nx-px, py, ny, scale, view) {
						return
					}
					start := opened
					if !opened.IsZero() {
						start = opened.Add(time.Duration(min(level, 2)) * branchStagger)
					}
					if m != nil && m.born.After(opened) {
						start = m.born
					}
					t := motionPhase(now, start, branchDuration)
					sw := float32(1.6)
					if n.Depth == 1 {
						sw = 2.2
					}
					width := max(sw*scale, 1)
					drawBranch(p, wxToScreen(px), wyToScreen(py), wxToScreen(nx), wyToScreen(ny), scale, n.Depth == 1, t, width, col, diffDashedEdge, wyToScreen(visMinY), wyToScreen(visMaxY), look, n.branchInset)
				}
			}

			if n.Folded && len(n.Children) > 0 {
				if m != nil && len(m.closing) > 0 {
					remaining := 1 - motionPhase(now, m.fold, 150*time.Millisecond)
					for _, tip := range m.closing {
						if remaining <= 0 {
							break
						}
						x, y := n.X, n.Y
						if tip.dir > 0 {
							x += n.W
						}
						if max(y, tip.y) < visMinY || min(y, tip.y) > visMaxY || max(x, tip.x) < visMinX || min(x, tip.x) > visMaxX {
							continue
						}
						drawBranch(p, wxToScreen(x), wyToScreen(y), wxToScreen(tip.x), wyToScreen(tip.y), scale, n.Depth == 0, remaining, max(1.6*scale, 1), look.color(&Node{Branch: tip.branch, Depth: n.Depth + 1, customTone: tip.customTone}, pal).Alpha(remaining), false, wyToScreen(visMinY), wyToScreen(visMaxY), look, tip.inset)
					}
				}
				edgeX, by, sign, _, nearX, worldH, _ := nodeFoldBadgeBase(n, scale, opt.ExportMode)
				startX := edgeX
				// Tuck stem inside the opaque fold capsule so there is never an antialiasing seam.
				tuckEndX := nearX + sign*(worldH*0.25)
				if max(startX, tuckEndX) >= visMinX && min(startX, tuckEndX) <= visMaxX && by >= visMinY && by <= visMaxY {
					bc := look.color(n, pal)
					if isDragged(n) {
						bc = bc.Alpha(0.35)
					} else if opt.FindActive && !opt.FindMatchIDs[n.ID] {
						bc = bc.Alpha(0.28)
					}
					p.Line(wxToScreen(startX), wyToScreen(by), wxToScreen(tuckEndX), wyToScreen(by), max(1.6*scale, 1), bc)
				}
				return
			}
			if opt.scene != nil {
				return
			}
			if m != nil && !m.fold.IsZero() && opened.IsZero() {
				opened, level = m.fold, -1
			}
			for i, ch := range n.Children {
				start := opened
				if level == -1 && !opened.IsZero() {
					start = opened.Add(time.Duration(min(i, 3)) * siblingStagger)
				}
				paintEdges(ch, start, level+1)
			}
		}
		if opt.scene != nil {
			opt.scene.eachVisible(view, &fan, func(n *Node) { paintEdges(n, time.Time{}, 0) })
		} else {
			paintEdges(root, time.Time{}, 0)
		}

		if glideTo != nil {
			s := glideShape
			gr := ui.Rect{X: wxToScreen(s.x), Y: wyToScreen(s.y), W: s.w * scale, H: s.h * scale}
			if s.fill > 0 {
				p.Fill(gr, pal.SelectionBG.Alpha(s.fill), s.rad*scale)
			}
			p.Stroke(gr, pal.Accent.Alpha(s.stroke), s.rad*scale, max(s.width*scale, 1))
		}

		// Pass 2: Nodes, checkboxes, labels, link badges, fold badges, hover & selection rings.
		resolveLinkStatus := func(raw string) LinkStatus {
			if strings.TrimSpace(raw) == "" {
				return LinkStatusNone
			}
			if opt.LinkStatusFn != nil {
				return opt.LinkStatusFn(raw)
			}
			if ClassifyLink(raw) == LinkWeb {
				return LinkStatusExternal
			}
			return LinkStatusValid
		}

		type peerBadgeAnchor struct {
			bounds ui.Rect
			peers  []PeerNodePresence
		}
		var peerBadgeAnchors []peerBadgeAnchor

		var paintNodes func(n *Node)
		paintNodes = func(n *Node) {
			m := opt.motions[n]
			look := n.paintLook(opt.previewLook)
			col := look.color(n, pal)
			dimmed := isDragged(n)
			isFindMatch := opt.FindActive && opt.FindMatchIDs[n.ID]
			isFindCurrent := opt.FindActive && n.ID == opt.FindCurrentID
			findDimmed := opt.FindActive && !isFindMatch
			nodeVisible := !n.Virtual && n.X+n.W >= visMinX && n.X <= visMaxX && n.Y+n.H/2 >= visMinY && n.Y-n.H/2 <= visMaxY

			if nodeVisible {
				sx := wxToScreen(n.X)
				sy := wyToScreen(n.Y - n.H/2)
				sw := n.W * scale
				sh := n.H * scale
				rect := ui.Rect{X: sx, Y: sy, W: sw, H: sh}

				isEditing := n.ID == opt.EditingID
				haloScale, haloFade := float32(1), float32(0)
				if isEditing && m != nil && !m.born.IsZero() {
					t := motionPhase(now, m.born, branchDuration)
					haloScale = t * (1 + 1.6*(1-t))
				} else if fx := opt.focus; fx != nil && fx.edit == n {
					t := motionPhase(now, fx.editStart, focusDuration)
					if isEditing && fx.editIn {
						haloScale = t * (1 + 1.6*(1-t))
					} else if !isEditing && !fx.editIn {
						haloFade = 1 - t
					}
				}
				isPrimary := n.ID == opt.SelectedID && !isEditing
				isSelected := (isPrimary || opt.SelectedIDs[n.ID]) && !isEditing
				multiActive := len(opt.SelectedIDs) > 1
				isHovered := n.ID == opt.HoveredID && !isSelected && !isEditing && opt.DragNodeID == 0
				// While the highlight is still gliding in, only the label wears the selected ink.
				selInk := isSelected
				if n == glideTo {
					isSelected = false
				}
				hasLink := strings.TrimSpace(n.Link) != ""
				linkStatus := LinkStatusNone
				if hasLink {
					linkStatus = resolveLinkStatus(n.Link)
				}

				pad := float32(3) * scale
				ringR := ui.Rect{X: sx - pad, Y: sy - pad, W: sw + pad*2, H: sh + pad*2}
				rootRad := min(sh*0.5, layoutRootH*0.5*scale)
				presetStyle := look.preset(n)
				hasPreset := presetStyle > 0
				ringRad := theme.RadiusLG * scale
				if hasPreset {
					if pr := presetRadius(rect, presetStyle, scale); pr > 0 {
						ringRad = pr + pad
					} else {
						ringRad = 0
					}
				} else if n.Depth == 0 {
					ringRad = rootRad + pad
				}

				leafR := ui.Rect{X: sx, Y: sy, W: sw, H: max(n.H*scale, 1)}
				leafRad := theme.RadiusSM * scale
				dimFactor := float32(1)
				if dimmed {
					dimFactor = 0.35
				} else if findDimmed {
					dimFactor = 0.28
				}

				if haloFade > 0 {
					// Leaving edit mode: the focus halo settles back into the node.
					s := nodeSelShape(n)
					hw := float32(3) * haloFade
					haloCol := col
					if n.Depth == 0 || hasPreset {
						haloCol = pal.Accent
					}
					haloRad := float32(0)
					if s.rad > 0 {
						haloRad = (s.rad + hw) * scale
					}
					p.Fill(ui.Rect{X: wxToScreen(s.x - hw), Y: wyToScreen(s.y - hw), W: (s.w + hw*2) * scale, H: (s.h + hw*2) * scale},
						haloCol.Alpha(0.26*haloFade*dimFactor), haloRad)
				}

				var dm *DiffNodeMeta
				var isDiffChanged bool
				var diffOldText string
				var diffStrikeMain bool
				var diffRejected bool
				var diffAccepted bool
				if opt.Diff != nil {
					if cand := opt.Diff.Meta[n.ID]; cand != nil && cand.Kind != DiffUnchanged {
						dm = cand
						isDiffChanged = true
						diffAccepted = dm.Decision == DecisionAccepted
						diffRejected = dm.Decision == DecisionRejected
						if dm.Kind == DiffModified && dm.OldText != "" && dm.OldText != n.Text {
							diffOldText = singleLineDiffPreview(dm.OldText)
						}
						if dm.Kind == DiffDeleted {
							diffStrikeMain = true
						}
						if diffRejected {
							dimFactor *= opt.Diff.Colors.RejectedFade
						}
					} else {
						unchangedAlpha := opt.Diff.Colors.DimAlpha
						if n.Depth == 0 {
							unchangedAlpha = max(unchangedAlpha, 0.56)
						}
						dimFactor *= unchangedAlpha
					}
				}

				if isDiffChanged {
					dc := opt.Diff.Colors
					cardR := rect
					cardRad := theme.RadiusMD * scale
					switch n.Depth {
					case 0:
						cardRad = rootRad
					case 1:
						cardRad = theme.RadiusMD * scale
					default:
						cardR = leafR
						cardRad = leafRad
					}
					var fillCol, borderCol ui.Color
					var dashedBorder bool
					switch dm.Kind {
					case DiffAdded:
						fillCol, borderCol = dc.AddBG, dc.AddBorder
					case DiffModified:
						fillCol, borderCol = dc.ModBG, dc.ModBorder
					case DiffDeleted:
						fillCol, borderCol = dc.DelBG, dc.DelBorder
						dashedBorder = true
					}
					if diffAccepted {
						fillCol = bg.Mix(fillCol, 0.46)
						borderCol = dc.AcceptedBorder
					} else if diffRejected {
						fillCol = bg.Mix(fillCol, 0.32)
						borderCol = borderCol.Alpha(dc.RejectedFade)
					}
					p.Fill(cardR, fillCol, cardRad)
					strokeW := max(1.0*scale, 1.0)
					if dashedBorder {
						dashedBox(p, cardR, cardRad, strokeW, borderCol)
					} else {
						p.Stroke(cardR, borderCol, cardRad, strokeW)
					}
					if isSelected {
						selR := ui.Rect{X: cardR.X - pad, Y: cardR.Y - pad, W: cardR.W + pad*2, H: cardR.H + pad*2}
						p.Stroke(selR, pal.Accent, cardRad+pad, max(1.5*scale, 1.2))
					} else if isHovered {
						selR := ui.Rect{X: cardR.X - pad*0.7, Y: cardR.Y - pad*0.7, W: cardR.W + pad*1.4, H: cardR.H + pad*1.4}
						p.Stroke(selR, borderCol.Alpha(0.75), cardRad+pad*0.7, max(1.1*scale, 1.0))
					}
				} else if hasPreset {
					nodeRad := presetRadius(rect, presetStyle, scale)
					if isEditing {
						haloW := float32(3.5) * scale * haloScale
						haloR := ui.Rect{X: sx - haloW, Y: sy - haloW, W: sw + haloW*2, H: sh + haloW*2}
						haloRad := float32(0)
						if nodeRad > 0 {
							haloRad = nodeRad + haloW
						}
						p.Fill(haloR, pal.Accent.Alpha(0.24), haloRad)
					}
					paintPreset(p, rect, presetStyle, col, pal, scale)
					if isEditing {
						p.Stroke(rect, pal.Accent, nodeRad, max(1.5*scale, 1.2))
					} else if isSelected {
						ringStroke := pal.Accent
						if multiActive && !isPrimary {
							ringStroke = pal.Accent.Alpha(0.75)
						}
						if dimFactor < 1 {
							ringStroke = ringStroke.Alpha(0.45)
						}
						p.Stroke(ringR, ringStroke, ringRad, max(1.6*scale, 1.2))
					} else if isHovered {
						p.Stroke(ringR, pal.Accent.Alpha(0.45), ringRad, max(1, scale*1.2))
					}
				} else {
					switch n.Depth {
					case 0:
						if isEditing {
							haloW := float32(3.5) * scale * haloScale
							haloR := ui.Rect{X: sx - haloW, Y: sy - haloW, W: sw + haloW*2, H: sh + haloW*2}
							haloAlpha := float32(0.24)
							if pal.Dark {
								haloAlpha = 0.30
							}
							p.Fill(haloR, pal.Accent.Alpha(haloAlpha), rootRad+haloW)
							p.Fill(rect, pal.Text, rootRad)
							p.Stroke(rect, pal.Accent, rootRad, max(1.5*scale, 1.2))
						} else {
							rootBG := pal.Text
							if dimFactor < 1 {
								rootBG = rootBG.Alpha(dimFactor)
							}
							p.Fill(rect, rootBG, rootRad)
						}
					case 1:
						rad := theme.RadiusMD * scale
						if isEditing {
							haloW := float32(3.5) * scale * haloScale
							haloR := ui.Rect{X: sx - haloW, Y: sy - haloW, W: sw + haloW*2, H: sh + haloW*2}
							haloAlpha := float32(0.22)
							mixT := float32(0.10)
							if pal.Dark {
								haloAlpha = 0.28
								mixT = 0.16
							}
							p.Fill(haloR, col.Alpha(haloAlpha), rad+haloW)
							p.Fill(rect, pal.Card.Mix(col, mixT), rad)
							p.Stroke(rect, col, rad, max(1.6*scale, 1.2))
						} else {
							fillCol := col.Alpha(0.13)
							strokeCol := col
							strokeW := max(1.2*scale, 1)
							if isSelected {
								fillCol = pal.SelectionBG
								strokeCol = pal.Accent
								strokeW = max(1.5*scale, 1.2)
								if multiActive {
									if isPrimary {
										strokeW = max(1.9*scale, 1.5)
									} else {
										strokeCol = pal.Accent.Alpha(0.70)
									}
								}
								if dimFactor < 1 {
									fillCol = fillCol.Alpha(0.45)
									strokeCol = strokeCol.Alpha(0.45)
								}
							} else {
								if isHovered {
									fillCol = col.Alpha(0.22)
								}
								if dimFactor < 1 {
									fillCol = col.Alpha(0.06)
									strokeCol = col.Alpha(dimFactor)
								}
							}
							p.Fill(rect, fillCol, rad)
							p.Stroke(rect, strokeCol, rad, strokeW)
						}
					default:
						if isEditing {
							// Same box as the selection highlight, so entering and leaving edit
							// mode never resizes it and the branch line stays whole underneath.
							editLeafR := leafR
							haloW := float32(3.0) * scale * haloScale
							haloR := ui.Rect{
								X: editLeafR.X - haloW,
								Y: editLeafR.Y - haloW,
								W: editLeafR.W + haloW*2,
								H: editLeafR.H + haloW*2,
							}
							haloAlpha := float32(0.20)
							mixT := float32(0.09)
							if pal.Dark {
								haloAlpha = 0.28
								mixT = 0.14
							}
							p.Fill(haloR, col.Alpha(haloAlpha), leafRad+haloW)
							p.Fill(editLeafR, pal.Card.Mix(col, mixT), leafRad)
							p.Stroke(editLeafR, col, leafRad, max(1.5*scale, 1.1))
						} else if isSelected {
							selBG := pal.SelectionBG
							strokeCol := pal.Accent.Alpha(0.75)
							strokeW := max(1.1*scale, 1.0)
							if multiActive {
								if isPrimary {
									strokeCol = pal.Accent
									strokeW = max(1.4*scale, 1.1)
								} else {
									strokeCol = pal.Accent.Alpha(0.65)
								}
							}
							if dimFactor < 1 {
								selBG = selBG.Alpha(0.45)
								strokeCol = strokeCol.Alpha(0.45)
							}
							p.Fill(leafR, selBG, leafRad)
							p.Stroke(leafR, strokeCol, leafRad, strokeW)
						} else if isHovered {
							hoverAlpha := float32(0.06)
							if pal.Dark {
								hoverAlpha = 0.08
							}
							p.Fill(leafR, pal.Text.Alpha(hoverAlpha), leafRad)
						}
					}

				}
				// Find match highlight fill & active match focus ring.
				if isFindMatch && !isEditing {
					hlFill := pal.FindMatch
					if isFindCurrent {
						hlFill = pal.FindActive
					}
					switch n.Depth {
					case 0:
						p.Fill(ringR, hlFill.Alpha(0.45), ringRad)
						if isFindCurrent {
							p.Stroke(ringR, pal.FindRing, ringRad, max(2*scale, 1.6))
						}
					case 1:
						rad := theme.RadiusMD * scale
						p.Fill(rect, hlFill.Alpha(0.55), rad)
						if isFindCurrent {
							p.Stroke(ringR, pal.FindRing, ringRad, max(2*scale, 1.6))
						}
					default:
						p.Fill(leafR, hlFill.Alpha(0.65), leafRad)
						if isFindCurrent {
							p.Stroke(leafR, pal.FindRing, leafRad, max(1.8*scale, 1.4))
						}
					}
				}

				// Highlight drop-inside target beneath label so text stays sharp.
				if opt.DragNodeID != 0 && n.ID == opt.DragTargetID && opt.DragPos == DropInside {
					if n.Depth > 1 {
						p.Fill(leafR, pal.Accent.Alpha(0.14), leafRad)
					} else {
						p.Fill(ringR, pal.Accent.Alpha(0.14), ringRad)
					}
				}

				tx := nodeContentLeft(n)
				ty := nodeTextCenterY(n)
				if isDiffChanged && diffOldText != "" {
					ty -= layoutDiffOldLineH * 0.5
				}
				if isDiffChanged {
					dc := opt.Diff.Colors
					badgeCY := nodeFirstLineCenterY(n)
					if diffOldText != "" {
						badgeCY = ty
					}
					badgeCX := tx + (layoutDiffBadgeW-4)*0.5
					paintDiffNodeBadge(p, wxToScreen(badgeCX), wyToScreen(badgeCY), scale, dm, dc)
					tx += layoutDiffBadgeW
				}
				if n.Task != nil || n.group {
					cbCenterY := nodeFirstLineCenterY(n)
					if isDiffChanged && diffOldText != "" {
						cbCenterY = ty
					}
					cbX := wxToScreen(tx)
					cbY := wyToScreen(cbCenterY - layoutTaskBox/2)
					cbS := layoutTaskBox * scale
					cbR := ui.Rect{X: cbX, Y: cbY, W: cbS, H: cbS}
					cbRad := float32(3.5) * scale
					if n.group {
						ink := pal.Text
						if look.dark(n) {
							ink = pal.Paper
						}
						paintPie(p, cbR, m.progress(now, n.progress), ink.Alpha(dimFactor))
					} else {
						target := float32(0)
						if *n.Task {
							target = 1
						}
						t := m.progress(now, target)
						if t < 1 {
							p.Fill(cbR, pal.Paper, cbRad)
							p.Stroke(cbR, pal.TextSecondary.Alpha(dimFactor*(1-t)), cbRad, max(1.2*scale, 1))
						}
						if t > 0 {
							acc := pal.Accent
							p.Fill(cbR, acc.Alpha(dimFactor*min(1, t*2)), cbRad)
							var ck ui.Path
							ck.Cap(ui.RoundCap).Join(ui.RoundJoin)
							ck.MoveTo(cbX+cbS*0.24, cbY+cbS*0.52)
							a, b := min(t*3, 1), max(0, (t*3-1)*0.5)
							ck.LineTo(cbX+cbS*(0.24+0.19*a), cbY+cbS*(0.52+0.19*a))
							if b > 0 {
								ck.LineTo(cbX+cbS*(0.43+0.33*b), cbY+cbS*(0.71-0.41*b))
							}
							p.StrokePath(&ck, max(1.5*scale, 1), pal.Paper)
						}
					}
					tx += layoutTaskBox + layoutTaskGap
				}

				if !isEditing {
					txtColor := pal.Text
					if isDiffChanged {
						if dm.Kind == DiffDeleted {
							txtColor = opt.Diff.Colors.DelText
						} else {
							txtColor = pal.Text
						}
					} else if look.dark(n) {
						txtColor = pal.Paper
					} else if hasLink {
						if linkStatus == LinkStatusBroken {
							txtColor = pal.Warning
						} else {
							txtColor = pal.Accent
						}
					} else if selInk && (n.Task == nil || !*n.Task) {
						txtColor = pal.SelectionFG
					}
					if n.Task != nil && *n.Task {
						txtColor = txtColor.Alpha(0.55)
					}
					if dimFactor < 1 {
						txtColor = txtColor.Alpha(dimFactor)
					}

					fontSize := nodeFontSize(n.Depth) * scale
					if opt.ForceLabels || fontSize >= 5 {
						if fontSize < 2.5 {
							fontSize = 2.5
						}
						// One weight in every state: the node is sized for it, and a heavier
						// selected label re-centres and visibly shifts on each selection.
						wt := nodeFontWeight(n.Depth)
						lines := strings.Split(n.Text, "\n")
						lineH := nodeLineHeight(n.Depth) * scale
						totalH := float32(len(lines)) * lineH
						textTop := wyToScreen(ty) - totalH*0.5

						textAreaRight := n.X + n.W - nodePadRight(n)
						if hasLink {
							textAreaRight -= layoutLinkBadge + layoutLinkGap
						}
						// Rich text sizes each line box for the theme's base font size; match it to the
						// node font so glyphs sit optically centered instead of sinking toward the bottom.
						th0 := p.Theme()
						baseSize := th0.FontSize
						th0.FontSize = fontSize
						for i, line := range lines {
							if line == "" {
								continue
							}
							sp := ui.Span{
								Text:   line,
								Size:   fontSize,
								Weight: wt,
								Color:  txtColor,
							}
							tw, th := p.MeasureText(0, sp)
							drawX := wxToScreen(tx)
							if n.Task == nil && !n.group && !isDiffChanged {
								if hasLink {
									availW := max((textAreaRight-tx)*scale, tw)
									drawX = wxToScreen(tx) + (availW-tw)*0.5
								} else {
									drawX = sx + (sw-tw)*0.5
								}
							}
							lineCenterY := textTop + (float32(i)+0.5)*lineH
							p.RichText(drawX, lineCenterY-th*0.5, 0, sp)
							if diffStrikeMain {
								p.Line(drawX, lineCenterY, drawX+tw, lineCenterY, max(1.0*scale, 0.9), txtColor)
							}
						}
						// Second line struck-through previous text for DiffModified nodes.
						if isDiffChanged && diffOldText != "" {
							oldFontSize := max(theme.FontMeta*scale, 2.5)
							oldCol := opt.Diff.Colors.ModOldText
							if dimFactor < 1 {
								oldCol = oldCol.Alpha(dimFactor)
							}
							th0.FontSize = oldFontSize
							oldSp := ui.Span{
								Text:   diffOldText,
								Size:   oldFontSize,
								Weight: theme.WeightRegular,
								Color:  oldCol,
							}
							ow, oh := p.MeasureText(0, oldSp)
							oldDrawX := wxToScreen(tx)
							oldCenterY := wyToScreen(n.Y + n.H*0.5 - layoutDiffOldLineH*0.5 - 1.5)
							if n.Depth > 1 {
								oldCenterY = wyToScreen(n.Y + (n.H)*0.5 - layoutDiffOldLineH*0.5 - 1.0)
							}
							p.RichText(oldDrawX, oldCenterY-oh*0.5, 0, oldSp)
							p.Line(oldDrawX, oldCenterY, oldDrawX+ow, oldCenterY, max(0.95*scale, 0.8), oldCol)
						}
						th0.FontSize = baseSize
					}
				}

				// Clickable link indicator badge on ALL depths (including root depth 0!).
				if hasLink {
					lb := nodeLinkBadgeCircle(n)
					if !opt.ExportMode {
						lb = nodeLinkBadgeCircleAtScale(n, scale)
					}
					badgeHot := !opt.ExportMode && n.ID == opt.HoveredID && opt.HoveredHit == HitLinkBadge
					badgeAlpha := dimFactor
					if isEditing {
						badgeAlpha *= 0.45
					}
					paintLinkBadge(p, wxToScreen(lb.cx), wyToScreen(lb.cy), lb.r*scale, scale, pal, linkStatus, n.Depth == 0, badgeHot, badgeAlpha)
				}

				// Root node uses an outset selection pill ring; depth >= 1 uses soft selection tint.
				if isSelected && n.Depth == 0 && !hasPreset && !isDiffChanged {
					ringStroke := pal.Accent
					if multiActive && !isPrimary {
						ringStroke = pal.Accent.Alpha(0.75)
					}
					if dimFactor < 1 {
						ringStroke = ringStroke.Alpha(0.45)
					}
					p.Stroke(ringR, ringStroke, ringRad, max(1.6*scale, 1.2))
				}
				if peers := opt.PeerPresences[n.ID]; len(peers) > 0 && !opt.ExportMode {
					bounds, radius := ringR, ringRad
					if n.Depth > 1 {
						bounds, radius = leafR, leafRad
					}
					paintNodePeerRings(p, bounds, radius, 2, peers, pal, now)
					peerBadgeAnchors = append(peerBadgeAnchors, peerBadgeAnchor{bounds: bounds, peers: peers})
				}
				if opt.DragNodeID != 0 && n.ID == opt.DragTargetID && opt.DragPos == DropInside {
					if n.Depth > 1 {
						p.Stroke(leafR, pal.Accent, leafRad, max(1.6*scale, 1.2))
					} else {
						p.Stroke(ringR, pal.Accent, ringRad, max(2*scale, 1.5))
					}
				}
			}

			// Fold capsule (hidden descendant count) when collapsed.
			if n.Folded && len(n.Children) > 0 {
				cx0, cy0, cx1, cy1 := foldBadgeCoarseRect(n, scale, opt.ExportMode)
				if cx1 >= visMinX && cx0 <= visMaxX && cy1 >= visMinY && cy0 <= visMaxY {
					var fb foldBadgeLayout
					if opt.scene != nil {
						fb = foldBadgeWithCount(n, scale, opt.ExportMode, opt.scene.foldCounts[n])
					} else {
						fb = nodeFoldBadgeAtScale(n, scale, opt.ExportMode)
					}
					bc := look.color(n, pal)
					dimFactor := float32(1)
					if dimmed {
						dimFactor = 0.35
					} else if findDimmed {
						dimFactor = 0.28
					}
					isHot := !opt.ExportMode && n.ID == opt.HoveredID && opt.HoveredHit == HitFoldBadge
					mixT := float32(0.12)
					if pal.Dark {
						mixT = 0.18
					}
					if isHot {
						mixT = 0.24
						if pal.Dark {
							mixT = 0.34
						}
					}
					// Keep capsule fill opaque against bg so the incoming stem ends cleanly at the border.
					fillC := bg.Mix(bc, mixT*dimFactor)
					strokeC := bc.Alpha(0.80 * dimFactor)
					strokeW := max(1.2*scale, 1.0)
					if isHot {
						strokeC = bc.Alpha(dimFactor)
						strokeW = max(1.5*scale, 1.1)
					}
					txtC := pal.Text
					if dimFactor < 1 {
						txtC = txtC.Alpha(dimFactor)
					}
					sx := wxToScreen(fb.x)
					sy := wyToScreen(fb.y)
					sw := fb.w * scale
					sh := fb.h * scale
					if m != nil && !m.fold.IsZero() {
						t := motionPhase(now, m.fold, branchDuration)
						// A small squeeze and release around the fixed count and hit area.
						inset := sh * (1 - t) * (0.13 - 0.28*t)
						sy += inset
						sh -= 2 * inset
					}
					rad := sh * 0.5
					badgeR := ui.Rect{X: sx, Y: sy, W: sw, H: sh}
					p.Fill(badgeR, fillC, rad)
					p.Stroke(badgeR, strokeC, rad, strokeW)
					if peers := opt.PeerPresences[n.ID]; len(peers) > 0 && !opt.ExportMode {
						for _, fp := range peers {
							if fp.FoldedHint {
								p.Stroke(ui.Rect{X: badgeR.X - 1.5, Y: badgeR.Y - 1.5, W: badgeR.W + 3, H: badgeR.H + 3}, fp.Color, rad+1.5, 1.6)
								break
							}
						}
					}

					scx := sx + sw*0.5
					scy := sy + sh*0.5
					textX := scx - fb.textW*0.5
					baselineY := scy + (fb.fm.Ascent-fb.fm.Descent)*0.5
					p.Glyphs(fb.glyphs, textX, baselineY, txtC)
				}
				return
			}
			if opt.scene == nil {
				for _, ch := range n.Children {
					paintNodes(ch)
				}
			}
		}
		if opt.scene != nil {
			opt.scene.eachVisible(view, nil, paintNodes)
		} else {
			paintNodes(root)
		}

		// Pass 2.4: Floating collaborator pill badges above nodes (drawn above all edges & nodes).
		if !opt.ExportMode && len(peerBadgeAnchors) > 0 {
			for _, anc := range peerBadgeAnchors {
				badgeY := anc.bounds.Y - 21
				if badgeY < r.Y+4 {
					badgeY = anc.bounds.Y + anc.bounds.H + 4
				}
				paintMindMapPeerBadgeRow(p, anc.bounds.X, badgeY, r, anc.peers, pal, now, false)
			}
		}

		// Pass 2.5: Collapse (−) button on the hovered and the selected node.
		if !opt.ExportMode && !opt.ReadOnly && opt.EditingID == 0 && opt.DragNodeID == 0 {
			ids := [2]int{opt.FoldButtonID, opt.HoveredID}
			if ids[0] == ids[1] {
				ids[0] = 0
			}
			for _, id := range ids {
				if id == 0 {
					continue
				}
				n := root.FindByID(id)
				if n == nil || !isNodeVisibleInTree(n) {
					continue
				}
				btn, show := nodeFoldButtonAtScale(n, opt.ReadOnly, scale)
				if !show {
					continue
				}
				col := n.paintLook(opt.previewLook).color(n, pal)
				if n.Depth == 0 {
					col = pal.Accent
				}
				hot := id == opt.HoveredID && opt.HoveredHit == HitHoverFold
				paintFoldButton(p, wxToScreen(btn.cx), wyToScreen(btn.cy), btn.r*scale, scale, pal, bg, col, hot)
			}
		}

		// Pass 2.6: Diff ✓ / ✕ circular vector action buttons on hovered/selected changed nodes.
		if !opt.ExportMode && opt.Diff != nil && len(opt.Diff.Meta) > 0 {
			ids := opt.Diff.ActionNodeIDs
			if ids[0] == ids[1] {
				ids[1] = 0
			}
			dc := opt.Diff.Colors
			for _, id := range ids {
				if id == 0 {
					continue
				}
				dm := opt.Diff.Meta[id]
				if dm == nil || dm.Kind == DiffUnchanged {
					continue
				}
				n := root.FindByID(id)
				if n == nil || !isNodeVisibleInTree(n) {
					continue
				}
				acceptBtn, rejectBtn := nodeDiffActionButtonsAtScale(n, scale)
				acceptHot := id == opt.HoveredID && opt.HoveredHit == HitDiffAccept
				rejectHot := id == opt.HoveredID && opt.HoveredHit == HitDiffReject
				paintDiffActionButton(p, wxToScreen(acceptBtn.cx), wyToScreen(acceptBtn.cy), acceptBtn.r*scale, scale, true, acceptHot, dm.Decision == DecisionAccepted, dc)
				paintDiffActionButton(p, wxToScreen(rejectBtn.cx), wyToScreen(rejectBtn.cy), rejectBtn.r*scale, scale, false, rejectHot, dm.Decision == DecisionRejected, dc)
			}
		}

		// Pass 3: Drag-and-drop insertion indicator and semantic floating ghost card.
		if draggedNode != nil {
			var targetNode *Node
			if opt.DragTargetID != 0 {
				targetNode = root.FindByID(opt.DragTargetID)
			}
			if targetNode != nil && (opt.DragPos == DropBefore || opt.DragPos == DropAfter) {
				lineY := targetNode.Y - targetNode.H/2 - 4
				if opt.DragPos == DropAfter {
					lineY = targetNode.Y + targetNode.H/2 + 4
				}
				sx1 := wxToScreen(targetNode.X)
				sx2 := wxToScreen(targetNode.X + targetNode.W)
				sy := wyToScreen(lineY)
				p.Line(sx1, sy, sx2, sy, max(2.2*scale, 2), pal.Accent)
				dotX := sx1
				if targetNode.Dir < 0 {
					dotX = sx2
				}
				dotR := max(3.5*scale, 3)
				p.Fill(ui.Rect{X: dotX - dotR, Y: sy - dotR, W: dotR * 2, H: dotR * 2}, pal.Accent, dotR)
			}

			// Preview the connection to the future parent without changing the tree.
			if targetNode != nil && opt.DragPos != DropNone {
				parent := targetNode
				if opt.DragPos != DropInside {
					parent = targetNode.Parent
				}
				if parent != nil && !parent.Virtual {
					x := parent.X
					if targetNode.Dir > 0 {
						x += parent.W
					}
					drawBranch(p, wxToScreen(x), wyToScreen(parent.Y), r.X+opt.DragGhostX, r.Y+opt.DragGhostY, scale, parent.Depth == 0, 1, max(1.5, 1.5*scale), pal.Accent.Alpha(.75), true, r.Y, r.Y+r.H, parent.layoutLook, 0)
				}
			}
			// Floating ghost card following pointer with live drop-position semantics.
			label := truncateRunes(strings.ReplaceAll(strings.TrimSpace(draggedNode.Text), "\n", " "), 18)
			if label == "" {
				label = " "
			}
			if count := len(opt.SelectedIDs); count > 1 {
				label += " × " + strconv.Itoa(count)
			}
			titleSpan := ui.Span{Text: label, Size: theme.FontSmall, Weight: theme.WeightControl, Color: pal.Text}
			tw, th := p.MeasureText(0, titleSpan)

			hasValidDrop := targetNode != nil && opt.DragPos != DropNone
			hintText := theme.Tr("松手取消", "Release to cancel")
			hintColor := pal.TextSecondary
			borderColor := pal.MenuBorder
			if hasValidDrop {
				borderColor = pal.Accent
				hintColor = pal.Accent
				tLbl := truncateRunes(strings.ReplaceAll(strings.TrimSpace(targetNode.Text), "\n", " "), 12)
				if tLbl == "" {
					tLbl = theme.Tr("节点", "Node")
				}
				switch opt.DragPos {
				case DropInside:
					hintText = theme.Tr("↳ 放入「"+tLbl+"」下", "↳ Into \""+tLbl+"\"")
				case DropBefore:
					hintText = theme.Tr("↑ 移到「"+tLbl+"」前", "↑ Before \""+tLbl+"\"")
				case DropAfter:
					hintText = theme.Tr("↓ 移到「"+tLbl+"」后", "↓ After \""+tLbl+"\"")
				}
			}

			hintSpan := ui.Span{Text: hintText, Size: theme.FontMeta, Weight: theme.WeightControl, Color: hintColor}
			hw, hh := p.MeasureText(0, hintSpan)

			contentW := max(tw, hw)
			pillW := min(max(contentW+theme.Space20, 76), 248)
			pillH := th + hh + theme.Space12 + 2
			gx := r.X + opt.DragGhostX + theme.Space12
			gy := r.Y + opt.DragGhostY - pillH*0.5
			if gx+pillW > r.X+r.W-6 {
				gx = r.X + opt.DragGhostX - pillW - theme.Space10
			}
			if gx < r.X+6 {
				gx = r.X + 6
			}
			if gy+pillH > r.Y+r.H-6 {
				gy = r.Y + r.H - pillH - 6
			}
			if gy < r.Y+6 {
				gy = r.Y + 6
			}
			pillR := ui.Rect{X: gx, Y: gy, W: pillW, H: pillH}
			p.Fill(pillR, pal.Menu.Alpha(0.95), theme.RadiusMD)
			p.Stroke(pillR, borderColor, theme.RadiusMD, 1.4)
			p.Clip(pillR, theme.RadiusMD, func() {
				p.RichText(gx+theme.Space10, gy+theme.Space6, 0, titleSpan)
				p.RichText(gx+theme.Space10, gy+theme.Space6+th+2, 0, hintSpan)
			})
		}

		// Pass 4: Translucent box-selection marquee.
		if opt.BoxSelectActive && (opt.BoxSelectRect.W > 0 || opt.BoxSelectRect.H > 0) {
			mr := ui.Rect{
				X: r.X + opt.BoxSelectRect.X,
				Y: r.Y + opt.BoxSelectRect.Y,
				W: max(opt.BoxSelectRect.W, 1),
				H: max(opt.BoxSelectRect.H, 1),
			}
			fillCol := pal.Accent.Alpha(0.10)
			if pal.Dark {
				fillCol = pal.Accent.Alpha(0.16)
			}
			p.Fill(mr, fillCol, theme.RadiusXS)
			p.Stroke(mr, pal.Accent.Alpha(0.65), theme.RadiusXS, 1)
		}

		if a := selectedRelation; a != nil {
			for _, i := range []int{0, 3} {
				x, y := r.X+(a.x[i]-cam.X)*cam.Scale, r.Y+(a.y[i]-cam.Y)*cam.Scale
				dot := ui.Rect{X: x - 5, Y: y - 5, W: 10, H: 10}
				p.Fill(dot, pal.Paper, 5)
				p.Stroke(dot, pal.Accent, 5, 2)
			}
		}
		// Pass 5: Live dashed preview while picking the destination of a relation.
		if !opt.ExportMode && opt.RelationPreviewFromID != 0 {
			if from := root.FindByID(opt.RelationPreviewFromID); from != nil && isNodeVisibleInTree(from) {
				paintRelationPreview(p, from, opt.RelationPreviewX, opt.RelationPreviewY, pal, cam, r)
			}
		}
	})
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func paintLinkBadge(p *ui.Painter, cx, cy, sr, scale float32, pal theme.Palette, status LinkStatus, isRoot, isHot bool, alpha float32) {
	if sr <= 0 {
		return
	}
	r := ui.Rect{X: cx - sr, Y: cy - sr, W: sr * 2, H: sr * 2}
	var bg, border, fg ui.Color
	switch status {
	case LinkStatusBroken:
		if isRoot {
			bg = pal.Warning
			border = pal.Paper.Alpha(0.5)
			fg = pal.Paper
		} else {
			bg = pal.WarningSurface
			if isHot {
				bg = pal.Warning.Alpha(0.24)
			}
			border = pal.Warning
			fg = pal.Warning
		}
	default:
		if isRoot {
			bgAlpha := float32(0.18)
			if isHot {
				bgAlpha = 0.34
			}
			bg = pal.Paper.Alpha(bgAlpha)
			border = pal.Paper.Alpha(0.45)
			fg = pal.Paper
		} else {
			bgAlpha := float32(0.12)
			if isHot {
				bgAlpha = 0.26
			}
			bg = pal.Accent.Alpha(bgAlpha)
			border = pal.Accent.Alpha(0.38)
			if isHot {
				border = pal.Accent
			}
			fg = pal.Accent
		}
	}
	if alpha < 1 {
		bg = bg.Alpha(alpha)
		border = border.Alpha(alpha)
		fg = fg.Alpha(alpha)
	}

	p.Fill(r, bg, sr)
	p.Stroke(r, border, sr, max(1.0*scale, 0.9))

	sw := max(1.3*scale, 1.0)
	switch status {
	case LinkStatusBroken:
		// Crisp exclamation mark inside warning badge.
		var ex ui.Path
		ex.Cap(ui.RoundCap)
		ex.MoveTo(cx, cy-sr*0.42)
		ex.LineTo(cx, cy+sr*0.08)
		p.StrokePath(&ex, sw, fg)
		dotR := max(0.95*scale, 0.8)
		p.Fill(ui.Rect{X: cx - dotR, Y: cy + sr*0.36 - dotR, W: dotR * 2, H: dotR * 2}, fg, dotR)
	case LinkStatusExternal:
		// Crisp external-link northeast arrow (↗).
		d := sr * 0.38
		var arr ui.Path
		arr.Cap(ui.RoundCap).Join(ui.RoundJoin)
		arr.MoveTo(cx-d, cy+d)
		arr.LineTo(cx+d, cy-d)
		arr.MoveTo(cx-d*0.1, cy-d)
		arr.LineTo(cx+d, cy-d)
		arr.LineTo(cx+d, cy+d*0.1)
		p.StrokePath(&arr, sw, fg)
	default:
		// Crisp interlocking note-link glyph (two tilted link brackets + bridge).
		d := sr * 0.42
		var ln ui.Path
		ln.Cap(ui.RoundCap).Join(ui.RoundJoin)
		// Top-right hook
		ln.MoveTo(cx-d*0.1, cy-d*0.55)
		ln.LineTo(cx+d*0.45, cy-d*0.55)
		ln.LineTo(cx+d*0.45, cy+d*0.05)
		// Bottom-left hook
		ln.MoveTo(cx+d*0.1, cy+d*0.55)
		ln.LineTo(cx-d*0.45, cy+d*0.55)
		ln.LineTo(cx-d*0.45, cy-d*0.05)
		// Diagonal link bar
		ln.MoveTo(cx-d*0.32, cy+d*0.32)
		ln.LineTo(cx+d*0.32, cy-d*0.32)
		p.StrokePath(&ln, sw, fg)
	}
}

func paintFoldButton(p *ui.Painter, cx, cy, sr, scale float32, pal theme.Palette, canvas, accent ui.Color, isHot bool) {
	if sr <= 0 {
		return
	}
	r := ui.Rect{X: cx - sr, Y: cy - sr, W: sr * 2, H: sr * 2}
	// The button sits on top of the connectors, so every state needs an opaque fill.
	fill := pal.Card.Over(canvas)
	border := accent.Alpha(0.55)
	fg := pal.TextSecondary
	if isHot {
		fill = pal.Hover.Over(fill)
		border = accent
		fg = pal.Text
	}
	p.Fill(r, fill, sr)
	p.Stroke(r, border, sr, max(1.1*scale, 1.0))
	arm := sr * 0.44
	var glyph ui.Path
	glyph.Cap(ui.RoundCap)
	glyph.MoveTo(cx-arm, cy)
	glyph.LineTo(cx+arm, cy)
	p.StrokePath(&glyph, max(1.4*scale, 1.1), fg)
}

func paintDiffNodeBadge(p *ui.Painter, cx, cy, scale float32, dm *DiffNodeMeta, dc theme.MindMapDiffColors) {
	if dm == nil || scale <= 0 {
		return
	}
	arm := max(3.2*scale, 2.2)
	sw := max(1.4*scale, 1.1)
	if dm.Decision == DecisionAccepted {
		var ck ui.Path
		ck.Cap(ui.RoundCap).Join(ui.RoundJoin)
		ck.MoveTo(cx-arm*0.85, cy+arm*0.05)
		ck.LineTo(cx-arm*0.18, cy+arm*0.72)
		ck.LineTo(cx+arm*0.95, cy-arm*0.65)
		p.StrokePath(&ck, sw, dc.AcceptedBadgeFG)
		return
	}
	var col ui.Color
	switch dm.Kind {
	case DiffAdded:
		col = dc.AddBadgeFG
	case DiffModified:
		col = dc.ModBadgeFG
	case DiffDeleted:
		col = dc.DelBadgeFG
	default:
		return
	}
	if dm.Decision == DecisionRejected {
		col = dc.RejectedBadgeFG
	}
	var g ui.Path
	g.Cap(ui.RoundCap).Join(ui.RoundJoin)
	switch dm.Kind {
	case DiffAdded:
		g.MoveTo(cx-arm, cy).LineTo(cx+arm, cy)
		g.MoveTo(cx, cy-arm).LineTo(cx, cy+arm)
	case DiffDeleted:
		g.MoveTo(cx-arm, cy).LineTo(cx+arm, cy)
	case DiffModified:
		g.MoveTo(cx-arm, cy+arm*0.15).
			CubeTo(cx-arm*0.35, cy-arm*0.85, cx+arm*0.35, cy+arm*0.85, cx+arm, cy-arm*0.15)
	}
	p.StrokePath(&g, sw, col)
}

func paintDiffActionButton(p *ui.Painter, cx, cy, sr, scale float32, accept, isHot, isActive bool, dc theme.MindMapDiffColors) {
	if sr <= 0 {
		return
	}
	r := ui.Rect{X: cx - sr, Y: cy - sr, W: sr * 2, H: sr * 2}
	var fill, border, fg ui.Color
	if accept {
		fill, border, fg = dc.AcceptBG, dc.AcceptBorder, dc.AcceptFG
		if isHot || isActive {
			fill, border, fg = dc.AcceptHoverBG, dc.AcceptHoverBG, dc.AcceptHoverFG
		}
	} else {
		fill, border, fg = dc.RejectBG, dc.RejectBorder, dc.RejectFG
		if isHot || isActive {
			fill, border, fg = dc.RejectHoverBG, dc.RejectHoverBG, dc.RejectHoverFG
		}
	}
	p.Fill(r, fill, sr)
	p.Stroke(r, border, sr, max(1.0*scale, 1.0))

	sw := max(1.45, sr*0.21)
	var glyph ui.Path
	glyph.Cap(ui.RoundCap).Join(ui.RoundJoin)
	if accept {
		glyph.MoveTo(cx-sr*0.38, cy+sr*0.04)
		glyph.LineTo(cx-sr*0.08, cy+sr*0.34)
		glyph.LineTo(cx+sr*0.42, cy-sr*0.30)
	} else {
		d := sr * 0.30
		glyph.MoveTo(cx-d, cy-d).LineTo(cx+d, cy+d)
		glyph.MoveTo(cx+d, cy-d).LineTo(cx-d, cy+d)
	}
	p.StrokePath(&glyph, sw, fg)
}
