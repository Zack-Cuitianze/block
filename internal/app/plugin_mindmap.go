package app

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"block/internal/editor"
	"block/internal/mindmap"
	"block/internal/plugins"
)

func mindMapToken(sess *editor.Session, block int, st *mindmap.BlockState) string {
	key, _ := st.SelectionKey()
	identity := fmt.Sprintf("%s/%d/%p/%d/%s/%d/%s", pluginSelectionToken(sess), block, st.Root, st.ActiveSheetIndex(), st.Layout, st.SelectedID, key)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func (h *pluginHostUI) MindMap(req plugins.MindMapRequest, valid func() bool) (plugins.MindMapSelection, error) {
	var res plugins.MindMapSelection
	err := h.applyPluginEditorEdit(req.PluginID, func(out *pluginEditOutcome) {
		w := h.w
		tab := w.ActiveNotePath()
		if !valid() || !h.pluginWorkspaceAvailable() || tab == "" || w.noteSourceActive(tab) || w.SurfaceFor(tab) != nil {
			out.err = errors.New("no active mind map canvas")
			return
		}
		sess := w.SessionFor(tab)
		if sess == nil || !sess.IsMarkdownNote() {
			out.err = errors.New("no active mind map editor")
			return
		}
		write := req.Layout != "" || req.NodeIDs != nil
		block, st, err := sess.ActiveMindMapCanvas(write)
		if err != nil {
			out.err = err
			return
		}
		if write && req.ExpectedSelection != mindMapToken(sess, block, st) {
			out.err = plugins.ErrNoteConflict
			return
		}
		switch {
		case req.NodeIDs != nil:
			if !st.SelectCanvasNodes(req.NodeIDs) {
				out.err = plugins.ErrInvalidMindMapSelection
				return
			}
			w.RequestRedraw()
		case req.Layout != "" && req.Layout != string(st.Layout):
			layout := mindmap.LayoutMode(req.Layout)
			if !layout.Valid() {
				out.err = plugins.ErrInvalidMindMapLayout
				return
			}
			out.rollback, out.err = sess.SetMindMapLayout(layout)
			if out.err != nil {
				return
			}
			out.activeTab, out.sess = tab, sess
		}
		res = plugins.MindMapSelection{
			Note: w.Plugins().ActiveNoteRel(), Block: block + 1, Sheet: st.ActiveSheetIndex() + 1,
			Layout: string(st.Layout), SelectionToken: mindMapToken(sess, block, st), SelectedIDs: []int{},
		}
		if st.SelectedID != 0 {
			res.SelectedIDs = append(res.SelectedIDs, st.SelectedID)
		}
		st.CanvasNodes(func(id, parent int, text string) bool {
			node := plugins.MindMapNode{ID: id, ParentID: parent}
			if id != st.SelectedID && st.SelectedIDs[id] {
				res.SelectedIDs = append(res.SelectedIDs, id)
			}
			if id == st.SelectedID || st.SelectedIDs[id] || (req.ReadNote && res.Note != "") {
				node.Text = &text
			}
			res.Nodes = append(res.Nodes, node)
			return true
		})
	})
	if err != nil {
		return plugins.MindMapSelection{}, err
	}
	return res, nil
}
