package mindmap

import (
	"encoding/json"
	"strings"
)

// CanChangeCanvas excludes transient tools and gestures. Never end a user's
// edit, commit a layout preview, or discard a pending cut on a plugin's behalf.
func (st *BlockState) CanChangeCanvas() bool {
	return st.View == ViewMap && st.Root != nil && st.popup == "" && st.tool == "" && st.selectedMarkID == "" &&
		st.pendingCut == nil && st.relationDrag == nil && st.TopicDragID == 0 && st.panState == "" &&
		!st.inlineHeightResizing && st.EditCompose == "" && !st.EditFocusPending && !st.LinkFocusPending &&
		!st.FindFocusPending && st.pendingView == ""
}

// CanvasNodes visits selectable nodes on this sheet in document order. A
// folded node itself stays selectable, but its hidden descendants do not.
func (st *BlockState) CanvasNodes(yield func(id, parent int, text string) bool) {
	var visit func(n *Node, parent int) bool
	visit = func(n *Node, parent int) bool {
		if !yield(n.ID, parent, n.Text) {
			return false
		}
		if !n.Folded {
			for _, child := range n.Children {
				if !visit(child, n.ID) {
					return false
				}
			}
		}
		return true
	}
	for _, root := range Topics(st.Root) {
		if !visit(root, 0) {
			return
		}
	}
}

func (st *BlockState) ActiveSheetIndex() int { return st.active }

// SelectCanvasNodes validates the whole selection before changing it.
func (st *BlockState) SelectCanvasNodes(ids []int) bool {
	selected := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || selected[id] {
			return false
		}
		selected[id] = true
	}
	remaining := len(ids)
	if remaining > 0 {
		st.CanvasNodes(func(id, _ int, _ string) bool {
			if selected[id] {
				remaining--
			}
			return remaining != 0
		})
	}
	if remaining != 0 {
		return false
	}
	st.setSingleSelection(0)
	if len(ids) != 0 {
		st.SelectedID = ids[0]
	}
	if len(ids) > 1 {
		st.SelectedIDs = selected
	}
	st.EnsureVisiblePending = st.SelectedID != 0
	return true
}

func (st *BlockState) SetCanvasLayout(layout LayoutMode, cb Callbacks) bool {
	return st.applyAppearanceWith(appearance{layout, sheetLook(st.Root)}, cb, st.commitCanvasLayout)
}

// Only patch central-topic annotations. A full tree serialization can round
// @pos coordinates, renumber lists, update task groups and drop future fields.
func (st *BlockState) commitCanvasLayout(cb Callbacks) {
	lines := strings.Split(st.sheetSource(), "\n")
	topLevel := 0
	for i, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		eol := rawLine[len(line):]
		if strings.TrimSpace(line) == "" {
			continue
		}
		head, _ := splitDecoration(line)
		level, _, heading := parseHeadingLine(stripTopicPos(strings.TrimSpace(head)))
		if topLevel != 0 && (!heading || level > topLevel) {
			continue
		}
		if topLevel == 0 {
			topLevel = level
			if !heading {
				// A list has an implicit central topic. A metadata-only line
				// keeps it implicit and leaves the first item's own marks alone.
				if _, _, list := parseListLine(head); list {
					lines[i] = annotation(nodePrefix, decoration{Layout: st.Layout}) + eol + "\n" + rawLine
					break
				}
			}
		}
		var fields map[string]json.RawMessage
		prefix, suffix := head, ""
		if head != line {
			start := strings.LastIndex(line, nodePrefix)
			raw := strings.TrimSpace(line[start:])
			decodeAnnotation(raw, nodePrefix, &fields)
			prefix, suffix = line[:start], line[start+len(raw):]
		} else if head != "" {
			prefix += " "
		}
		if fields == nil {
			fields = map[string]json.RawMessage{}
		}
		fields["layout"], _ = json.Marshal(st.Layout)
		lines[i] = prefix + annotation(nodePrefix, fields) + suffix + eol
		if !heading {
			break
		}
	}
	if strings.TrimSpace(st.sheetSource()) == "" {
		lines[0] = annotation(nodePrefix, decoration{Layout: st.Layout})
	}
	st.scene = nil
	st.commitSheetSource(strings.Join(lines, "\n"), cb)
}
