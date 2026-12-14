package mindmap

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Sheet boundaries and per-node annotations travel with Markdown. No metadata
// is emitted for an ordinary, unstyled, single-sheet map.
const sheetPrefix = "<!-- @sheet "
const nodePrefix = "<!-- @map "

type sheet struct {
	Name   string
	Source string
	camera [2]Camera
	folds  map[string]bool
}
type workspace struct {
	sheets     []sheet
	active     int
	hand       bool
	tool       string
	popup      string
	draft      string
	markID     string
	anchor     ui.Rect
	field      ui.Handle
	focusField bool
	tabScroll  ui.ScrollState
}
type mark struct {
	ID    string `json:"id"`
	Kind  string `json:"k"`
	End   bool   `json:"e,omitempty"`
	Text  string `json:"t,omitempty"`
	Tone  int    `json:"c,omitempty"`
	Style int    `json:"s,omitempty"`
}
type decoration struct {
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
func (st *BlockState) syncSheetSource(src string, cb Callbacks) {
	full := st.joined(src)
	st.SyncSource(full, Config{})
	if cb.OnChange != nil {
		cb.OnChange(full)
	}
}
func (st *BlockState) loadSheets(src string) {
	sheets := splitSheets(src)
	if len(st.sheets) > 0 {
		name := st.sheets[st.active].Name
		old := make(map[string]sheet, len(st.sheets))
		for _, prev := range st.sheets {
			old[prev.Name] = prev
		}
		for i := range sheets {
			if sheets[i].Name == name {
				st.active = i
			}
			if prev, ok := old[sheets[i].Name]; ok && prev.Source == sheets[i].Source {
				sheets[i] = prev
			}
		}
	}
	st.sheets = sheets
	st.active = min(st.active, len(sheets)-1)
}
func (st *BlockState) sheetName(i int) string {
	if s := st.sheets[i].Name; s != "" {
		return s
	}
	return fmt.Sprintf(theme.Tr("画布 %d", "Sheet %d"), i+1)
}
func (st *BlockState) saveViewport() {
	if len(st.sheets) == 0 {
		return
	}
	s := &st.sheets[st.active]
	s.folds = captureFoldPaths(st.Root)
	slot := 0
	if st.Fullscreen {
		slot = 1
	}
	s.camera[slot] = st.Camera
}
func (st *BlockState) activate(i int) {
	st.clearTransientNodeState()
	st.hand = false
	st.active = i
	st.Root = ParseMarkdown(st.sheetSource())
	st.NextID = maxNodeID(st.Root)
	st.SelectedID = 0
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
	if i < 0 || i >= len(st.sheets) || cb.ReadOnly && op != "go" {
		return
	}
	if st.EditingID != 0 {
		st.finishEdit(true, cb)
	}
	st.saveViewport()
	if op == "go" {
		st.activate(i)
		return
	}
	if op == "delete" && len(st.sheets) == 1 {
		return
	}
	if op == "rename" && strings.TrimSpace(st.draft) == "" {
		return
	}
	st.pushUndo()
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
		st.sheets = append(st.sheets, s)
		i = len(st.sheets) - 1
	case "delete":
		st.sheets = append(st.sheets[:i], st.sheets[i+1:]...)
		i = min(i, len(st.sheets)-1)
	case "rename":
		st.sheets[i].Name = unique(strings.TrimSpace(st.draft), i)
	case "left", "right":
		j := i - 1
		if op == "right" {
			j = i + 1
		}
		if j >= 0 && j < len(st.sheets) {
			st.sheets[i], st.sheets[j] = st.sheets[j], st.sheets[i]
			i = j
		}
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

type workspaceSnapshot struct {
	Sheets []sheet
	Active int
	Root   *Node
}

func (st *BlockState) snapshot() []byte {
	data, _ := json.Marshal(workspaceSnapshot{st.sheets, st.active, st.Root})
	return data
}
func (st *BlockState) restoreSnapshot(data []byte) *Node {
	var snap workspaceSnapshot
	if json.Unmarshal(data, &snap) != nil || snap.Root == nil {
		return nil
	}
	st.sheets, st.active = snap.Sheets, snap.Active
	snap.Root.RepairParents(nil)
	st.AutoFitPending = true
	return snap.Root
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

func (st *BlockState) resetTools() {
	st.popup = ""
	st.tool = ""
	st.markID = ""
	st.focusField = false
}
func (st *BlockState) addMarker(kind string, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	nodes := st.selection()
	if kind == st.tool {
		st.resetTools()
		return
	}
	if len(nodes) == 0 || kind == "relation" && len(nodes) != 2 {
		if len(nodes) > 1 {
			st.setSingleSelection(st.SelectedID)
		}
		st.tool = kind
		return
	}
	if kind != "relation" {
		for i, n := range nodes {
			if n.Parent != nodes[0].Parent || n.Dir != nodes[0].Dir || n.IndexInParent() != nodes[0].IndexInParent()+i {
				st.tool = "siblings"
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
	st.pushUndo()
	for i, n := range nodes {
		m.End = kind == "relation" && i == 1
		n.Decor.Marks = append(n.Decor.Marks, m)
	}
	st.commitChange(cb)
	st.AutoFitPending = true
	st.openMark(m)
}
func (st *BlockState) openMark(m mark) {
	st.resetTools()
	st.setSingleSelection(0)
	st.popup = m.Kind
	st.markID = m.ID
	st.draft = m.Text
	st.focusField = m.Kind != "frame"
}
func (st *BlockState) editAppearance(style, tone int, op string, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	st.pushUndo()
	walkMap(st.Root, func(n *Node) {
		if st.markID == "" {
			if n.ID == st.SelectedID || st.SelectedIDs[n.ID] {
				if style >= 0 {
					n.Decor.Style = style
				}
				if tone >= 0 {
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
				n.Decor.Marks = append(n.Decor.Marks[:i], n.Decor.Marks[i+1:]...)
				break
			}
			if style >= 0 {
				m.Style = style
			}
			if tone >= 0 {
				m.Tone = tone
			}
			if op == "apply" {
				m.Text = strings.TrimSpace(st.draft)
			}
		}
	})
	st.commitChange(cb)
	if op != "" {
		st.resetTools()
	}
}
