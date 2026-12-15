package mindmap

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// Sheet boundaries and per-node annotations travel with Markdown. No metadata
// is emitted for an ordinary, unstyled, single-sheet map.
const sheetPrefix = "<!-- @sheet "
const nodePrefix = "<!-- @map "

const rightHoldThreshold = 180 * time.Millisecond
const workspaceNoticeDuration = 2100 * time.Millisecond

type sheet struct {
	Name       string
	Source     string
	camera     [2]Camera
	folds      map[string]bool
	selPaths   []string
	selMarkID  string
}
type workspace struct {
	beforeSource    string
	beforeSelection *HistorySelection
	sheets         []sheet
	active         int
	hand           bool
	tool           string
	popup          string
	draft          string
	markID         string
	selectedMarkID string
	previewLook     *mapLook
	lookScroll      ui.ScrollState
	relationDrag    *relationDrag
	anchor         ui.Rect
	field          ui.Handle
	focusField     bool
	tabScroll       ui.ScrollState
	scrollActiveTab bool
	menuSheetIdx    int
	tabDragGate     bui.DragGate

	// Right-click / hand / middle-button pan gesture state machine:
	// "" -> "pressed" (grab hand) -> 180ms "held" (grabbing hand) -> >=4px "pan" (panning)
	panState      string
	panRight      bool
	panDownAt     time.Time
	panPrevCam    Camera
	panFoldIDs    [2]int
	panDownWorldX float32
	panDownWorldY float32
	panMoved      bool
	ctxWorldX     float32
	ctxWorldY     float32
	ctxDirect     bool

	// Live canvas hover pointer (canvas-local DIPs) for dashed relation preview.
	pointerX   float32
	pointerY   float32
	pointerIn  bool
	canvasRect ui.Rect

	// Dynamic hint pill overrides: toolbar hover hint and timed toast notice.
	noticeText  string
	noticeUntil time.Time
}
type mark struct {
	BendX  float32 `json:"bx,omitempty"`
	BendY  float32 `json:"by,omitempty"`
	Side   string  `json:"side,omitempty"`
	Offset float32 `json:"offset,omitempty"`
	ID    string `json:"id"`
	Kind  string `json:"k"`
	End   bool   `json:"e,omitempty"`
	Text  string `json:"t,omitempty"`
	Tone  int    `json:"c,omitempty"`
	Style int    `json:"s,omitempty"`
}
type decoration struct {
	Look mapLook `json:"look,omitempty"`
	// Zero follows the balanced split. A negative value means all branches are on the left.
	Split int    `json:"split,omitempty"`
	Style int    `json:"s,omitempty"`
	Tone  int    `json:"c,omitempty"`
	Marks []mark `json:"m,omitempty"`
}

func annotation(prefix string, data any) string {
	raw, _ := json.Marshal(data)
	return prefix + base64.RawStdEncoding.EncodeToString(raw) + " -->"
}
func decodeAnnotation(s, prefix string, out any) bool {
	if !strings.HasPrefix(s, prefix) || !strings.HasSuffix(s, " -->") {
		return false
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(s, prefix), " -->"))
	return err == nil && json.Unmarshal(raw, out) == nil
}
func splitDecoration(line string) (string, decoration) {
	i := strings.LastIndex(line, nodePrefix)
	var d decoration
	if i >= 0 && decodeAnnotation(strings.TrimSpace(line[i:]), nodePrefix, &d) {
		return strings.TrimRight(line[:i], " \t"), d
	}
	return line, decoration{}
}
func splitSheets(src string) []sheet {
	var sheets []sheet
	start := 0
	name := ""
	if strings.Contains(src, sheetPrefix) {
		for offset := 0; offset < len(src); {
			line, _, _ := strings.Cut(src[offset:], "\n")
			var label string
			if decodeAnnotation(strings.TrimSpace(line), sheetPrefix, &label) && strings.TrimSpace(label) != "" {
				if offset > 0 {
					sheets = append(sheets, sheet{Name: name, Source: strings.TrimSuffix(src[start:offset], "\n")})
				}
				name = label
				start = min(len(src), offset+len(line)+1)
			}
			offset += len(line) + 1
		}
	}
	return append(sheets, sheet{Name: name, Source: src[start:]})
}
func (st *BlockState) sheetSource() string {
	if len(st.sheets) == 0 {
		return st.LastSource
	}
	return st.sheets[st.active].Source
}
func (st *BlockState) joined(source string) string {
	if len(st.sheets) == 0 {
		return source
	}
	var b strings.Builder
	for i, s := range st.sheets {
		if i > 0 {
			b.WriteByte('\n')
		}
		if s.Name != "" {
			b.WriteString(annotation(sheetPrefix, s.Name))
			b.WriteByte('\n')
		}
		if i == st.active {
			b.WriteString(source)
		} else {
			b.WriteString(s.Source)
		}
	}
	return b.String()
}
func normalizeSourceNewlines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}
func (st *BlockState) syncSheetSource(src string, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	if normalizeSourceNewlines(src) == normalizeSourceNewlines(st.sheetSource()) {
		return
	}
	full := st.joined(src)
	st.SyncSource(full, Config{})
	if cb.OnChange != nil {
		cb.OnChange(full)
	}
}
func (st *BlockState) loadSheets(src string) bool {
	sheets := splitSheets(src)
	activeKept := false
	if len(st.sheets) > 0 {
		prevActive := st.active
		if prevActive < 0 || prevActive >= len(st.sheets) {
			prevActive = 0
		}
		name := st.sheets[prevActive].Name
		old := make(map[string]sheet, len(st.sheets))
		for _, prev := range st.sheets {
			old[prev.Name] = prev
		}
		matchedActive := -1
		for i := range sheets {
			if sheets[i].Name == name {
				matchedActive = i
			}
			if prev, ok := old[sheets[i].Name]; ok {
				sheets[i].camera = prev.camera
				sheets[i].folds = prev.folds
				sheets[i].selPaths = prev.selPaths
				sheets[i].selMarkID = prev.selMarkID
			}
		}
		if matchedActive >= 0 {
			st.active = matchedActive
			activeKept = true
		} else if prevActive == 0 && len(sheets) > 0 && (name == "" || (len(sheets) == 1 && sheets[0].Name == "")) {
			prev := st.sheets[0]
			sheets[0].camera = prev.camera
			sheets[0].folds = prev.folds
			sheets[0].selPaths = prev.selPaths
			sheets[0].selMarkID = prev.selMarkID
			st.active = 0
			activeKept = true
		}
	}
	st.sheets = sheets
	if st.active < 0 {
		st.active = 0
	}
	st.active = min(st.active, len(sheets)-1)
	return activeKept
}
func (st *BlockState) sheetName(i int) string {
	if s := st.sheets[i].Name; s != "" {
		return s
	}
	return fmt.Sprintf(theme.Tr("画布 %d", "Sheet %d"), i+1)
}
func captureSelectionPaths(root *Node, primary int, multi map[int]bool) []string {
	if root == nil || (primary == 0 && len(multi) == 0) {
		return nil
	}
	var out []string
	var primaryPath string
	// Only materialise paths for selected topics, even on wide maps.
	var walk func(n *Node, path []byte)
	walk = func(n *Node, path []byte) {
		if n == nil {
			return
		}
		if !n.Virtual {
			if n.ID == primary {
				primaryPath = string(path)
			} else if multi[n.ID] {
				out = append(out, string(path))
			}
		}
		for idx, ch := range n.Children {
			walk(ch, strconv.AppendInt(append(path, '/'), int64(idx), 10))
		}
	}
	walk(root, []byte("r"))
	if primaryPath != "" {
		return append([]string{primaryPath}, out...)
	}
	return out
}

func resolveSelectionPaths(root *Node, paths []string) (int, map[int]bool) {
	if root == nil || len(paths) == 0 {
		return 0, nil
	}
	var primary int
	var selected map[int]bool
	for _, path := range paths {
		n := root
		for part := range strings.SplitSeq(path, "/") {
			if part == "r" {
				continue
			}
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(n.Children) {
				n = nil
				break
			}
			n = n.Children[i]
		}
		if n == nil || n.Virtual {
			continue
		}
		if primary == 0 {
			primary = n.ID
			continue
		}
		if selected == nil {
			selected = map[int]bool{primary: true}
		}
		selected[n.ID] = true
	}
	return primary, selected
}

func (st *BlockState) saveViewport() {
	if len(st.sheets) == 0 {
		return
	}
	s := &st.sheets[st.active]
	s.folds = captureFoldPaths(st.Root)
	s.selPaths = captureSelectionPaths(st.Root, st.SelectedID, st.SelectedIDs)
	s.selMarkID = st.selectedMarkID
	slot := 0
	if st.Fullscreen {
		slot = 1
	}
	s.camera[slot] = st.Camera
}
func (st *BlockState) activate(i int) {
	st.clearTransientNodeState()
	st.clearPanGesture(false)
	st.hand = false
	st.active = i
	st.scrollActiveTab = true
	st.Root = ParseMarkdown(st.sheetSource())
	st.NextID = maxNodeID(st.Root)
	st.SelectedID = 0
	st.SelectedIDs = nil
	st.selectedMarkID = ""
	st.OutlineZoomID = 0
	st.OutlineFocusID = 0
	st.OutlineSelNodeID = 0
	st.outlineRangeSet = nil
	st.SourceSelAnchor, st.SourceSelHead = 0, 0
	st.OutlineUndoNodeID = 0
	st.fsSavedInlineCamValid = false
	st.fsCamAnimActive = false
	s := st.sheets[i]
	restoreFoldPaths(st.Root, s.folds)
	if pID, multi := resolveSelectionPaths(st.Root, s.selPaths); pID != 0 {
		st.SelectedID = pID
		st.SelectedIDs = multi
	} else if s.selMarkID != "" {
		if _, ok := st.findMark(s.selMarkID); ok {
			st.selectedMarkID = s.selMarkID
		}
	}
	slot := 0
	if st.Fullscreen {
		slot = 1
	}
	st.Camera = s.camera[slot]
	st.CameraInit = st.Camera.Scale > 0
	st.AutoFitPending = !st.CameraInit
	st.EnsureVisiblePending = false
	st.invalidateLinkStatusCache()
	if st.FindOpen {
		st.recomputeFind(false)
	}
}
func (st *BlockState) sheetAction(op string, i int, cb Callbacks) {
	if i < 0 || i >= len(st.sheets) || (cb.ReadOnly && op != "go") {
		return
	}
	if st.EditingID != 0 {
		st.finishEdit(!cb.ReadOnly, cb)
	}
	st.saveViewport()
	if op == "go" {
		st.activate(i)
		return
	}
	switch op {
	case "new", "copy", "delete", "rename":
	default:
		return
	}
	if op == "delete" && len(st.sheets) == 1 {
		return
	}
	if op == "delete" {
		if peer, locked := st.lockedSheetPeer(i); locked {
			st.showNotice(time.Now(), fmt.Sprintf(theme.Tr("%s 正在此画布编辑，暂不可删除", "%s is editing this sheet; delete locked"), mindMapPeerDisplayName(peer.Name)))
			return
		}
	}
	if op == "rename" {
		trimmed := strings.TrimSpace(st.draft)
		if trimmed == "" || trimmed == st.sheetName(i) {
			return
		}
	}
	st.pushUndo()
	if ensureTopicNames(st.Root, 0) {
		st.sheets[st.active].Source = SerializeMarkdown(st.Root)
	}
	for j := range st.sheets {
		st.sheets[j].Name = st.sheetName(j)
	}
	unique := func(name string, skip int) string {
		base := name
		for suffix := 2; ; suffix++ {
			found := false
			for j, s := range st.sheets {
				if j != skip && s.Name == name {
					found = true
					break
				}
			}
			if !found {
				return name
			}
			name = fmt.Sprintf("%s %d", base, suffix)
		}
	}
	switch op {
	case "new", "copy":
		s := sheet{Name: fmt.Sprintf(theme.Tr("画布 %d", "Sheet %d"), len(st.sheets)+1), Source: theme.Tr("# 中心主题", "# Central Topic")}
		if op == "copy" {
			s.Name = st.sheetName(i) + theme.Tr(" 副本", " copy")
			s.Source = st.sheets[i].Source
		}
		s.Name = unique(s.Name, -1)
		if op == "copy" {
			insertAt := i + 1
			st.sheets = append(st.sheets, sheet{})
			copy(st.sheets[insertAt+1:], st.sheets[insertAt:])
			st.sheets[insertAt] = s
			i = insertAt
		} else {
			st.sheets = append(st.sheets, s)
			i = len(st.sheets) - 1
		}
	case "delete":
		st.sheets = append(st.sheets[:i], st.sheets[i+1:]...)
		i = min(i, len(st.sheets)-1)
	case "rename":
		st.sheets[i].Name = unique(strings.TrimSpace(st.draft), i)
	}
	st.activate(i)
	st.LastSource = st.joined(st.sheetSource())
	if cb.OnChange != nil {
		cb.OnChange(st.LastSource)
	}
	if op == "new" {
		st.setSingleSelection(st.rootTopicID())
		st.beginEdit(FirstTopic(st.Root), true)
	}
}

func (st *BlockState) moveSheet(from, to int, cb Callbacks) {
	if cb.ReadOnly || from < 0 || from >= len(st.sheets) || to < 0 || to >= len(st.sheets) || from == to {
		return
	}
	if st.EditingID != 0 {
		st.finishEdit(true, cb)
	}
	st.saveViewport()
	st.pushUndo()
	if ensureTopicNames(st.Root, 0) {
		st.sheets[st.active].Source = SerializeMarkdown(st.Root)
	}
	for j := range st.sheets {
		st.sheets[j].Name = st.sheetName(j)
	}
	moved := st.sheets[from]
	if from < to {
		copy(st.sheets[from:to], st.sheets[from+1:to+1])
	} else {
		copy(st.sheets[to+1:from+1], st.sheets[to:from])
	}
	st.sheets[to] = moved
	nextActive := st.active
	if st.active == from {
		nextActive = to
	} else if from < st.active && st.active <= to {
		nextActive--
	} else if to <= st.active && st.active < from {
		nextActive++
	}
	st.activate(nextActive)
	st.LastSource = st.joined(st.sheetSource())
	if cb.OnChange != nil {
		cb.OnChange(st.LastSource)
	}
}

// HistorySelection uses paths because parsing Markdown assigns fresh IDs.
// It lives only in undo history, never in the note itself.
type HistorySelection struct {
	Sheet int
	Paths []string
	Mark  string
}

func (st *BlockState) HistorySelection() HistorySelection {
	return HistorySelection{Sheet: st.active, Paths: captureSelectionPaths(st.Root, st.SelectedID, st.SelectedIDs), Mark: st.selectedMarkID}
}

// TakeHistorySelection hands the host the selection from before the edit.
// The Markdown in the host still points at that revision during OnChange.
func (st *BlockState) TakeHistorySelection(source string) *HistorySelection {
	before, ok := st.beforeSelection, st.beforeSource == source
	st.beforeSelection, st.beforeSource = nil, ""
	if !ok {
		return nil
	}
	return before
}

func (st *BlockState) RestoreHistorySelection(sel HistorySelection) {
	if sel.Sheet >= 0 && sel.Sheet < len(st.sheets) && sel.Sheet != st.active {
		st.saveViewport()
		st.activate(sel.Sheet)
	}
	st.SelectedID, st.SelectedIDs = resolveSelectionPaths(st.Root, sel.Paths)
	st.selectedMarkID = ""
	if sel.Mark != "" {
		if _, ok := st.findMark(sel.Mark); ok {
			st.selectMark(sel.Mark)
		}
	}
	st.EnsureVisiblePending = st.SelectedID != 0
}

type workspaceSnapshot struct {
	Sheets    []sheet
	Root      *Node
	Selection HistorySelection
}

func (st *BlockState) snapshot() []byte {
	sel := st.HistorySelection()
	st.beforeSelection, st.beforeSource = &sel, st.LastSource
	data, _ := json.Marshal(workspaceSnapshot{Sheets: st.sheets, Root: st.Root, Selection: sel})
	return data
}
func (st *BlockState) restoreSnapshot(data []byte) bool {
	var snap workspaceSnapshot
	if json.Unmarshal(data, &snap) != nil || snap.Root == nil {
		return false
	}
	st.clearTransientNodeState()
	st.sheets, st.active, st.Root = snap.Sheets, snap.Selection.Sheet, snap.Root
	st.Root.RepairParents(nil)
	st.NextID = max(st.NextID, maxNodeID(st.Root))
	st.AutoFitPending = !st.CameraInit
	st.RestoreHistorySelection(snap.Selection)
	return true
}
func walkMap(n *Node, visit func(*Node)) {
	if n == nil {
		return
	}
	if !n.Virtual {
		visit(n)
	}
	for _, ch := range n.Children {
		walkMap(ch, visit)
	}
}
func (st *BlockState) selection() []*Node {
	if len(st.SelectedIDs) == 0 {
		if n := st.canvasNode(st.SelectedID); n != nil {
			return []*Node{n}
		}
		return nil
	}
	var list []*Node
	walkMap(st.Root, func(n *Node) {
		if n.ID == st.SelectedID || st.SelectedIDs[n.ID] {
			list = append(list, n)
		}
	})
	return list
}
func (st *BlockState) toggleTasks(cb Callbacks) {
	nodes := st.selection()
	if cb.ReadOnly || len(nodes) == 0 {
		return
	}
	if lock, ok := st.lockedInSelection(false); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	unset := true
	for _, n := range nodes {
		unset = unset && n.Task != nil
	}
	st.pushUndo()
	for _, n := range nodes {
		if unset {
			n.Task = nil
		} else if n.Task == nil {
			n.Task = BoolPtr(false)
		}
	}
	st.commitChange(cb)
}

// Weight each branch once, including collapsed descendants.
func updateProgress(n *Node) (float32, bool) {
	n.group = false
	n.progress = 0
	all := len(n.Children) > 0
	for _, ch := range n.Children {
		v, ok := updateProgress(ch)
		all = all && ok
		n.progress += v
	}
	if all {
		n.group = true
		n.progress /= float32(len(n.Children))
		return n.progress, true
	}
	if n.Task != nil && *n.Task {
		return 1, true
	}
	return 0, n.Task != nil
}
func setDone(n *Node, done bool) {
	if n.Task != nil {
		*n.Task = done
	}
	if n.group {
		for _, ch := range n.Children {
			setDone(ch, done)
		}
	}
}
func rekeyMarkers(root *Node) {
	ids := map[string]string{}
	walkMap(root, func(n *Node) {
		for i, m := range n.Decor.Marks {
			if ids[m.ID] == "" {
				ids[m.ID] = rand.Text()
			}
			n.Decor.Marks[i].ID = ids[m.ID]
		}
	})
}

func (st *BlockState) showNotice(now time.Time, text string) {
	if now.IsZero() {
		now = time.Now()
	}
	st.noticeText = text
	st.noticeUntil = now.Add(workspaceNoticeDuration)
}

// Use the original camera so coalesced moves (even a release without
// a final move event) follow the pointer without accumulating drift.
func (st *BlockState) movePan(x, y float32) {
	dx, dy := x-st.panStartX, y-st.panStartY
	if st.Camera.Scale <= 0 || (!st.panMoved && dx*dx+dy*dy < 16) {
		return
	}
	st.panMoved = true
	st.panState = "pan"
	st.fsCamAnimActive = false
	if st.SpaceHeld {
		st.SpaceUsedForPan = true
	}
	if st.panPrevCam.Scale > 0 {
		st.Camera.X = st.panPrevCam.X - dx/st.Camera.Scale
		st.Camera.Y = st.panPrevCam.Y - dy/st.Camera.Scale
	} else {
		st.Camera.X -= (x - st.PanLastX) / st.Camera.Scale
		st.Camera.Y -= (y - st.PanLastY) / st.Camera.Scale
	}
	st.PanLastX, st.PanLastY = x, y
}

func (st *BlockState) clearPanGesture(restoreCam bool) {
	if restoreCam && st.Panning && st.panPrevCam.Scale > 0 {
		st.Camera = st.panPrevCam
	}
	st.Panning = false
	st.panState = ""
	st.panRight = false
	st.panDownAt = time.Time{}
	st.panFoldIDs = [2]int{}
	st.panMoved = false
}

func (st *BlockState) resetTools() {
	st.previewLook = nil
	st.popup = ""
	st.tool = ""
	st.markID = ""
	st.focusField = false
	st.ctxDirect = false
}

func (st *BlockState) selectMark(id string) {
	st.resetTools()
	st.setSingleSelection(0)
	st.selectedMarkID = id
}

func (st *BlockState) findMark(id string) (mark, bool) {
	if st.Root == nil || id == "" {
		return mark{}, false
	}
	if scene := st.panScene(); scene != nil {
		if shape := scene.marker(id); shape != nil {
			return shape.mark, true
		}
	}
	var found mark
	var ok bool
	walkMap(st.Root, func(n *Node) {
		if ok {
			return
		}
		for _, m := range n.Decor.Marks {
			if m.ID == id {
				found = m
				ok = true
				return
			}
		}
	})
	return found, ok
}

func (st *BlockState) deleteSelectedMark(cb Callbacks) bool {
	if cb.ReadOnly || st.selectedMarkID == "" {
		return false
	}
	st.markID = st.selectedMarkID
	st.editAppearance(-1, -1, "delete", cb)
	st.selectedMarkID = ""
	return true
}

func (st *BlockState) addMarker(now time.Time, kind string, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	nodes := st.selection()
	if kind == st.tool {
		st.resetTools()
		return
	}
	if lock, ok := st.lockedInSelection(false); ok {
		st.resetTools()
		st.notifyNodeLocked(now, lock)
		return
	}
	if len(nodes) == 0 || (kind == "relation" && len(nodes) == 1) {
		st.selectedMarkID = ""
		st.popup = ""
		st.markID = ""
		st.tool = kind
		return
	}
	if kind == "relation" && len(nodes) > 2 {
		st.resetTools()
		st.showNotice(now, theme.Tr("关联线需要两个主题", "A relation needs two topics"))
		return
	}
	if kind != "relation" && len(nodes) > 1 {
		for i, n := range nodes {
			if n.Parent != nodes[0].Parent || n.Dir != nodes[0].Dir || n.IndexInParent() != nodes[0].IndexInParent()+i {
				st.resetTools()
				st.showNotice(now, theme.Tr("请选择相邻的同级主题", "Select adjacent sibling topics"))
				return
			}
		}
	}
	if kind == "relation" && nodes[0].ID == st.SelectedID {
		nodes[0], nodes[1] = nodes[1], nodes[0]
	}
	// Reopening the same annotation edits it instead of stacking identical paths.
	for _, candidate := range nodes[0].Decor.Marks {
		if candidate.Kind != kind || candidate.End {
			continue
		}
		count := 0
		matches := true
		walkMap(st.Root, func(n *Node) {
			for _, m := range n.Decor.Marks {
				if m.ID == candidate.ID {
					count++
					matches = matches && (n.ID == st.SelectedID || st.SelectedIDs[n.ID])
				}
			}
		})
		if matches && count == len(nodes) {
			st.openMark(candidate)
			return
		}
	}
	m := mark{ID: rand.Text(), Kind: kind}
	if kind == "summary" {
		m.Text = theme.Tr("概要", "Summary")
	}
	st.pushTreeUndo()
	for i, n := range nodes {
		m.End = kind == "relation" && i == 1
		n.Decor.Marks = append(n.Decor.Marks, m)
	}
	st.commitChange(cb)
	if kind == "relation" {
		st.selectMark(m.ID)
	} else {
		st.openMark(m)
	}
}
func (st *BlockState) openMark(m mark) {
	st.resetTools()
	st.setSingleSelection(0)
	st.selectedMarkID = m.ID
	st.popup = m.Kind
	st.markID = m.ID
	st.draft = m.Text
	st.focusField = m.Kind != "frame"
}
func (st *BlockState) editAppearance(style, tone int, op string, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	if st.markID == "" {
		if lock, ok := st.lockedInSelection(false); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	}
	pushed := false
	ensurePush := func() {
		if !pushed {
			if st.markID != "" {
				st.captureRows()
			}
			st.pushUndo()
			pushed = true
		}
	}
	walkMap(st.Root, func(n *Node) {
		if st.markID == "" {
			if n.ID == st.SelectedID || st.SelectedIDs[n.ID] {
				if style >= 0 && n.Decor.Style != style {
					ensurePush()
					n.Decor.Style = style
				}
				if tone >= 0 && n.Decor.Tone != tone {
					ensurePush()
					n.Decor.Tone = tone
				}
			}
			return
		}
		for i := range n.Decor.Marks {
			m := &n.Decor.Marks[i]
			if m.ID != st.markID {
				continue
			}
			if op == "delete" {
				ensurePush()
				n.Decor.Marks = append(n.Decor.Marks[:i], n.Decor.Marks[i+1:]...)
				break
			}
			if style >= 0 && m.Style != style {
				ensurePush()
				m.Style = style
			}
			if tone >= 0 && m.Tone != tone {
				ensurePush()
				m.Tone = tone
			}
			if op == "apply" {
				trimmed := strings.TrimSpace(st.draft)
				if m.Text != trimmed {
					ensurePush()
					m.Text = trimmed
				}
			} else if op == "" && (m.Kind == "summary" || m.Kind == "relation" || m.Kind == "frame") {
				if trimmed := strings.TrimSpace(st.draft); (m.Kind != "summary" || trimmed != "") && m.Text != trimmed {
					ensurePush()
					m.Text = trimmed
				}
			}
		}
	})
	if pushed {
		st.commitChange(cb)
	}
	if op == "delete" {
		st.selectedMarkID = ""
		st.resetTools()
	} else if op != "" {
		st.resetTools()
	}
}

func (st *BlockState) saveDiffSheetCamera() {
	if st == nil || len(st.sheets) == 0 || st.active < 0 || st.active >= len(st.sheets) {
		return
	}
	if st.CameraInit && st.Camera.Scale > 0 {
		st.sheets[st.active].camera[0] = st.Camera
	}
	if st.Root != nil && !st.cameraMoving() {
		st.sheets[st.active].folds = captureFoldPaths(st.Root)
	}
}

// syncDiffState aligns BlockState's per-sheet viewport/fold cache with diff without
// disturbing existing camera zoom/pan coordinates.
func (st *BlockState) syncDiffState(diff *MapDiff, cfg Config) {
	if st == nil {
		return
	}
	if !st.LayoutSet {
		st.Layout = cfg.DefaultLayout
		if st.Layout == "" {
			st.Layout = LayoutBoth
		}
		st.LayoutSet = true
	}
	if diff == nil || len(diff.Sheets) == 0 {
		st.Root = nil
		st.Measure.ClearDiffMeta()
		st.diffEpoch = 0
		return
	}

	// Persist current sheet camera/folds before aligning sheet list.
	if len(st.sheets) > 0 && st.active >= 0 && st.active < len(st.sheets) {
		if st.CameraInit && st.Camera.Scale > 0 {
			st.sheets[st.active].camera[0] = st.Camera
		}
		if st.Root != nil && st.diffLastPtr == diff && !st.cameraMoving() {
			st.sheets[st.active].folds = captureFoldPaths(st.Root)
		}
	}

	if st.diffLastPtr != diff || len(st.sheets) != len(diff.Sheets) {
		prevByName := make(map[string]sheet, len(st.sheets))
		for _, prev := range st.sheets {
			if prev.Name != "" {
				prevByName[prev.Name] = prev
			}
		}
		var prevFirst sheet
		hasPrevFirst := len(st.sheets) > 0
		if hasPrevFirst {
			prevFirst = st.sheets[0]
		}
		nextSheets := make([]sheet, len(diff.Sheets))
		for i, sd := range diff.Sheets {
			nextSheets[i].Name = sd.Name
			if prev, ok := prevByName[sd.Name]; ok && sd.Name != "" {
				nextSheets[i].camera = prev.camera
				nextSheets[i].folds = prev.folds
			} else if prev, ok := prevByName[sd.OldName]; ok && sd.OldName != "" {
				nextSheets[i].camera = prev.camera
				nextSheets[i].folds = prev.folds
			} else if i == 0 && hasPrevFirst && (sd.OldName == "" || prevFirst.Name == "") {
				nextSheets[i].camera = prevFirst.camera
				nextSheets[i].folds = prevFirst.folds
			}
		}
		st.sheets = nextSheets
		target := diff.ActiveSheet()
		st.active = target
		st.Camera = st.sheets[target].camera[0]
		st.CameraInit = st.Camera.Scale > 0
		st.AutoFitPending = !st.CameraInit
		st.EnsureVisiblePending = false
		st.SelectedID = 0
		st.SelectedIDs = nil
		st.HoveredID = 0
		st.HoveredHit = HitNone
		st.diffLastPtr = diff
		st.diffLastSheetIdx = target
	} else if target := diff.ActiveSheet(); target != st.active {
		st.active = target
		st.scrollActiveTab = true
		st.Camera = st.sheets[target].camera[0]
		st.CameraInit = st.Camera.Scale > 0
		st.AutoFitPending = !st.CameraInit
		st.EnsureVisiblePending = false
		st.SelectedID = 0
		st.SelectedIDs = nil
		st.HoveredID = 0
		st.HoveredHit = HitNone
		st.diffLastSheetIdx = target
	}

	sd := &diff.Sheets[st.active]
	if diff.ViewMode() == DiffShowAfter {
		st.Root = sd.AfterRoot
	} else {
		st.Root = sd.MergedRoot
	}
	if st.Root != nil && !st.cameraMoving() && len(st.sheets[st.active].folds) > 0 {
		restoreFoldPaths(st.Root, st.sheets[st.active].folds)
	}
	// Encode diff epoch, view mode, and sheet index into layout cache epoch without touching Camera.
	st.diffEpoch = (diff.epoch << 12) | (uint64(diff.ViewMode()) << 8) | uint64(st.active&0xff) | 1
}

func (st *BlockState) switchDiffSheet(diff *MapDiff, idx int, onSheet func(int)) {
	if st == nil || diff == nil || idx < 0 || idx >= len(diff.Sheets) {
		return
	}
	st.saveDiffSheetCamera()
	diff.SetActiveSheet(idx)
	target := diff.ActiveSheet()
	if target != st.active && target >= 0 && target < len(st.sheets) {
		st.active = target
		st.scrollActiveTab = true
		st.Camera = st.sheets[target].camera[0]
		st.CameraInit = st.Camera.Scale > 0
		st.AutoFitPending = !st.CameraInit
		st.EnsureVisiblePending = false
		st.SelectedID = 0
		st.SelectedIDs = nil
		st.HoveredID = 0
		st.HoveredHit = HitNone
		st.diffLastSheetIdx = target
	}
	if onSheet != nil {
		onSheet(target)
	}
}
