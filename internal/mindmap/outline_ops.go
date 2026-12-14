package mindmap

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// outlineDragItem is the value an outline row drags (grab the bullet, checkbox or row edge).
type outlineDragItem struct{ NodeID int }

// outlineFlatRows lists every visible outline row (titles excluded) in screen order.
func outlineFlatRows(activeRoot *Node) []*Node {
	if activeRoot == nil {
		return nil
	}
	sections := []*Node{activeRoot}
	if activeRoot.Virtual {
		sections = activeRoot.Children
	}
	var out []*Node
	for _, s := range sections {
		out = append(out, outlineVisibleNodes(s)...)
	}
	return out
}

func (st *BlockState) clearOutlineRange() {
	st.OutlineRangeAnchor, st.OutlineRangeHead = 0, 0
	st.outlineRangeSet = nil
}

func (st *BlockState) outlineRangeActive() bool {
	return st.OutlineRangeAnchor != 0 && len(st.outlineRangeSet) > 0
}

// computeOutlineRange refreshes the highlighted row set for this frame; a range whose
// rows vanished, or whose anchor lost the caret, simply ends.
func (st *BlockState) computeOutlineRange(activeRoot *Node) {
	st.outlineRangeSet = nil
	if st.OutlineRangeAnchor == 0 {
		return
	}
	if st.OutlineFocusID != st.OutlineRangeAnchor && !st.OutlineFocusPending {
		st.clearOutlineRange()
		return
	}
	flat := outlineFlatRows(activeRoot)
	a, h := -1, -1
	for i, n := range flat {
		if n.ID == st.OutlineRangeAnchor {
			a = i
		}
		if n.ID == st.OutlineRangeHead {
			h = i
		}
	}
	if a < 0 || h < 0 {
		st.clearOutlineRange()
		return
	}
	if a > h {
		a, h = h, a
	}
	set := make(map[int]bool, h-a+1)
	for _, n := range flat[a : h+1] {
		set[n.ID] = true
	}
	st.outlineRangeSet = set
}

// outlineRangeTops returns the selected rows whose parent is not selected, in screen order.
func (st *BlockState) outlineRangeTops(activeRoot *Node) []*Node {
	set := st.outlineRangeSet
	var out []*Node
	for _, n := range outlineFlatRows(activeRoot) {
		if set[n.ID] && (n.Parent == nil || !set[n.Parent.ID]) {
			out = append(out, n)
		}
	}
	return out
}

// outlineRangeKey routes keys typed while a row range is highlighted. It reports
// whether the key was taken; any other key ends the range and acts normally.
func (st *BlockState) outlineRangeKey(k ui.TextKey, nodeID int, readOnly bool) bool {
	kind := outlineActionKind(0)
	switch {
	case k.Mods == ui.Shift && k.Key == ui.KeyUp:
		kind = outlineActRangeExtendUp
	case k.Mods == ui.Shift && k.Key == ui.KeyDown:
		kind = outlineActRangeExtendDown
	case k.Mods == 0 && k.Key == ui.KeyEscape:
		st.clearOutlineRange()
		return true
	case isMMPrimaryMod(k.Mods) && k.Key == ui.KeyC:
		kind = outlineActRangeCopy
	case readOnly:
	case k.Mods == 0 && (k.Key == ui.KeyBackspace || k.Key == ui.KeyDelete):
		kind = outlineActRangeDelete
	case k.Mods == 0 && k.Key == ui.KeyTab:
		kind = outlineActRangeIndent
	case k.Mods == ui.Shift && k.Key == ui.KeyTab:
		kind = outlineActRangeOutdent
	case k.Mods == ui.Alt && k.Key == ui.KeyUp:
		kind = outlineActRangeMoveUp
	case k.Mods == ui.Alt && k.Key == ui.KeyDown:
		kind = outlineActRangeMoveDown
	case isMMPrimaryMod(k.Mods) && k.Key == ui.KeyX:
		kind = outlineActRangeCut
	case isMMPrimaryMod(k.Mods) && k.Key == ui.KeyZ:
		st.clearOutlineRange()
		return false
	}
	if kind == 0 {
		st.clearOutlineRange()
		return false
	}
	st.outlinePending = &outlineAction{kind: kind, nodeID: nodeID}
	return true
}

// applyOutlineExtAction runs drag-drop, multi-line paste and row-range actions.
func (st *BlockState) applyOutlineExtAction(c *ui.Context, act *outlineAction, activeRoot *Node, cb Callbacks) bool {
	switch act.kind {
	case outlineActPaste:
		st.outlinePasteLines(c, act, activeRoot, cb)
	case outlineActDrop:
		st.outlineDrop(act, cb)
	case outlineActRangeStart:
		st.OutlineRangeAnchor, st.OutlineRangeHead = act.nodeID, act.nodeID
		st.computeOutlineRange(activeRoot)
	case outlineActRangeExtendUp, outlineActRangeExtendDown:
		flat := outlineFlatRows(activeRoot)
		for i, n := range flat {
			if n.ID != st.OutlineRangeHead {
				continue
			}
			j := i - 1
			if act.kind == outlineActRangeExtendDown {
				j = i + 1
			}
			if j >= 0 && j < len(flat) {
				st.OutlineRangeHead = flat[j].ID
			}
			break
		}
		st.computeOutlineRange(activeRoot)
	case outlineActRangeCopy, outlineActRangeCut:
		tops := st.outlineRangeTops(activeRoot)
		if text := serializeNodesForClipboard(tops); text != "" {
			c.Services().WriteClipboard(text)
		}
		if act.kind == outlineActRangeCut && !cb.ReadOnly {
			st.outlineRangeDelete(activeRoot, tops, cb)
		}
	case outlineActRangeDelete:
		st.outlineRangeDelete(activeRoot, st.outlineRangeTops(activeRoot), cb)
	case outlineActRangeIndent:
		st.outlineRangeShift(activeRoot, true, cb)
	case outlineActRangeOutdent:
		st.outlineRangeShift(activeRoot, false, cb)
	case outlineActRangeMoveUp, outlineActRangeMoveDown:
		st.outlineRangeMove(activeRoot, act.kind == outlineActRangeMoveUp, cb)
	default:
		return false
	}
	c.Invalidate()
	return true
}

// refocusOutlineRange keeps the caret on the anchor row after a structural range edit.
func (st *BlockState) refocusOutlineRange() {
	if n := st.Root.FindByID(st.OutlineRangeAnchor); n != nil {
		for p := n.Parent; p != nil; p = p.Parent {
			p.Folded = false
		}
		st.focusOutlineNode(n.ID, utf8.RuneCountInString(n.Text))
	}
}

func (st *BlockState) outlineRangeDelete(activeRoot *Node, tops []*Node, cb Callbacks) {
	if cb.ReadOnly || len(tops) == 0 {
		return
	}
	for _, n := range tops {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	}
	del := make(map[int]bool, len(tops))
	for _, n := range tops {
		del[n.ID] = true
	}
	// Caret lands on the nearest surviving row above, else below, else the title.
	flat := outlineFlatRows(activeRoot)
	inDeleted := func(n *Node) bool {
		for p := n; p != nil; p = p.Parent {
			if del[p.ID] {
				return true
			}
		}
		return false
	}
	var land *Node
	first := -1
	for i, n := range flat {
		if inDeleted(n) {
			if first < 0 {
				first = i
			}
			continue
		}
		if first < 0 {
			land = n
		} else if land == nil {
			land = n
			break
		}
	}
	section := tops[0].TopicOf()
	st.pushUndo()
	st.OutlineUndoNodeID = 0
	for _, n := range tops {
		if idx := n.IndexInParent(); idx >= 0 {
			n.Parent.Children = append(n.Parent.Children[:idx], n.Parent.Children[idx+1:]...)
		}
	}
	st.clearOutlineRange()
	st.commitChange(cb)
	switch {
	case land != nil:
		st.focusOutlineNode(land.ID, utf8.RuneCountInString(land.Text))
	case section != nil:
		st.focusOutlineNode(section.ID, utf8.RuneCountInString(section.Text))
	default:
		st.focusOutlineSection(activeRoot)
	}
}

// outlineRangeShift indents (into the previous sibling) or outdents (after the parent)
// every top-level selected row, keeping their order.
func (st *BlockState) outlineRangeShift(activeRoot *Node, indent bool, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	tops := st.outlineRangeTops(activeRoot)
	if len(tops) == 0 {
		return
	}
	for _, n := range tops {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	}
	pushed := false
	push := func() {
		if !pushed {
			st.pushUndo()
			st.OutlineUndoNodeID = 0
			pushed = true
		}
	}
	if indent {
		stuck := map[int]bool{}
		for _, n := range tops {
			idx := n.IndexInParent()
			if idx <= 0 || stuck[n.Parent.Children[idx-1].ID] {
				stuck[n.ID] = true // first of its siblings: nothing above to nest under
				continue
			}
			push()
			par := n.Parent
			prev := par.Children[idx-1]
			par.Children = append(par.Children[:idx], par.Children[idx+1:]...)
			prev.Folded = false
			n.Parent = prev
			prev.Children = append(prev.Children, n)
		}
	} else {
		for i := len(tops) - 1; i >= 0; i-- {
			n := tops[i]
			par := n.Parent
			if par == nil || par == activeRoot || par.IsTopic() || par.Parent == nil {
				continue
			}
			grand := par.Parent
			idx, parIdx := n.IndexInParent(), par.IndexInParent()
			if idx < 0 || parIdx < 0 {
				continue
			}
			push()
			par.Children = append(par.Children[:idx], par.Children[idx+1:]...)
			n.Parent = grand
			kids := append(grand.Children, nil)
			copy(kids[parIdx+2:], kids[parIdx+1:])
			kids[parIdx+1] = n
			grand.Children = kids
		}
	}
	if pushed {
		st.commitChange(cb)
	}
	st.refocusOutlineRange()
}

// outlineRangeMove swaps a contiguous block of sibling rows with the row above / below.
func (st *BlockState) outlineRangeMove(activeRoot *Node, up bool, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	tops := st.outlineRangeTops(activeRoot)
	if len(tops) == 0 {
		return
	}
	for _, n := range tops {
		if lock, ok := st.lockedInSubtree(n); ok {
			st.notifyNodeLocked(time.Now(), lock)
			return
		}
	}
	par := tops[0].Parent
	first := tops[0].IndexInParent()
	for i, n := range tops {
		if n.Parent != par || n.IndexInParent() != first+i {
			return // only a contiguous sibling block moves as one
		}
	}
	last := first + len(tops) - 1
	kids := par.Children
	if up {
		if first == 0 {
			return
		}
		st.pushUndo()
		moved := kids[first-1]
		copy(kids[first-1:last], kids[first:last+1])
		kids[last] = moved
	} else {
		if last >= len(kids)-1 {
			return
		}
		st.pushUndo()
		moved := kids[last+1]
		copy(kids[first+1:last+2], kids[first:last+1])
		kids[first] = moved
	}
	st.OutlineUndoNodeID = 0
	st.commitChange(cb)
	st.refocusOutlineRange()
}

// outlinePasteLines turns multi-line clipboard text into outline rows: an empty row is
// replaced by them, otherwise they land as siblings right below the current row.
func (st *BlockState) outlinePasteLines(c *ui.Context, act *outlineAction, activeRoot *Node, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	node := activeRoot.FindByID(act.nodeID)
	if node == nil {
		return
	}
	if lock, ok := st.lockedByPeer(node.ID); ok {
		st.notifyNodeLocked(c.Now(), lock)
		return
	}
	nodes := ParseClipboardNodes(c.Services().ReadClipboard())
	if len(nodes) == 0 {
		return
	}
	live := normalizeNodeLineEndings(act.text)
	st.pushUndo()
	st.OutlineUndoNodeID = 0
	node.Text = live
	var parent *Node
	ins := 0
	switch {
	case node.IsTopic() || node == activeRoot:
		// Pasting on a title: new rows become its first children.
		parent, ins = node, 0
		node.Folded = false
	case strings.TrimSpace(live) == "" && node.Task == nil && len(node.Children) == 0:
		parent, ins = node.Parent, node.IndexInParent()
		parent.Children = append(parent.Children[:ins], parent.Children[ins+1:]...)
	default:
		parent, ins = node.Parent, node.IndexInParent()+1
	}
	for _, n := range nodes {
		st.NextID = n.AssignIDs(st.NextID)
		n.Parent = parent
	}
	kids := make([]*Node, 0, len(parent.Children)+len(nodes))
	kids = append(kids, parent.Children[:ins]...)
	kids = append(kids, nodes...)
	kids = append(kids, parent.Children[ins:]...)
	parent.Children = kids
	st.commitChange(cb)
	lastRow := nodes[len(nodes)-1]
	if flat := outlineVisibleNodes(lastRow); len(flat) > 0 {
		lastRow = flat[len(flat)-1]
	}
	st.focusOutlineNode(lastRow.ID, utf8.RuneCountInString(lastRow.Text))
}

// outlineDropPos picks where a dragged row lands on target from the pointer inside it:
// upper half → before; lower half → first child when target shows children, child when
// the pointer is pushed right past the text start, otherwise after.
func outlineDropPos(target *Node, px, py, h float32) DragDropPos {
	if py < h*0.5 {
		return DropBefore
	}
	if len(target.Children) > 0 && !target.Folded {
		return DropInside
	}
	if px > outlineFoldSlotW+outlineMarkSlotW+outlineIndentStep {
		return DropInside
	}
	return DropAfter
}

func outlineCanDrop(dragged, target *Node) bool {
	return dragged != nil && target != nil && dragged != target && !dragged.IsTopic() && !dragged.IsAncestorOf(target)
}

// outlineDrop moves the dragged row; DropInside on a row with visible children (or a
// title) inserts it as the first child, matching where the indicator shows.
func (st *BlockState) outlineDrop(act *outlineAction, cb Callbacks) {
	if cb.ReadOnly {
		return
	}
	dragged := st.Root.FindByID(act.nodeID)
	target := st.Root.FindByID(act.selStart)
	pos := DragDropPos(act.selEnd)
	if !outlineCanDrop(dragged, target) {
		return
	}
	if lock, ok := st.lockedInSubtree(dragged); ok {
		st.notifyNodeLocked(time.Now(), lock)
		return
	}
	if target.IsTopic() {
		pos = DropInside
	}
	var parent *Node
	ins := 0
	switch pos {
	case DropBefore:
		parent, ins = target.Parent, target.IndexInParent()
	case DropAfter:
		parent, ins = target.Parent, target.IndexInParent()+1
	case DropInside:
		parent = target
		if !target.IsTopic() && (len(target.Children) == 0 || target.Folded) {
			ins = len(target.Children)
		}
	default:
		return
	}
	if parent == nil || ins < 0 {
		return
	}
	oldIdx := dragged.IndexInParent()
	if dragged.Parent == parent && (ins == oldIdx || ins == oldIdx+1) {
		return // lands where it already is
	}
	st.pushUndo()
	st.OutlineUndoNodeID = 0
	if dragged.Parent == parent && oldIdx < ins {
		ins--
	}
	old := dragged.Parent
	old.Children = append(old.Children[:oldIdx], old.Children[oldIdx+1:]...)
	parent.Folded = false
	dragged.Parent = parent
	kids := append(parent.Children, nil)
	copy(kids[ins+1:], kids[ins:])
	kids[ins] = dragged
	parent.Children = kids
	st.clearOutlineRange()
	st.commitChange(cb)
	st.focusOutlineNode(dragged.ID, utf8.RuneCountInString(dragged.Text))
}
