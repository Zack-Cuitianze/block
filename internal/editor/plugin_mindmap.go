package editor

import (
	"errors"
	"strings"

	"block/internal/mindmap"
)

// Opening Find can switch a map out of its source view or close a link
// editor. Automated workspace commands must leave those interactions alone.
func (s *Session) MindMapBlocksPluginCommands() bool {
	_, _, st := s.activeMindMapForSelection(nil)
	return s.hasActiveMindMapLocalModalOrEdit() || (st != nil && !st.CanChangeCanvas())
}

// ActiveMindMapCanvas uses the same fullscreen/focused-block precedence as
// AI selection. Never resurrect a stale canvas after a reload or view change.
func (s *Session) ActiveMindMapCanvas(edit bool) (int, *mindmap.BlockState, error) {
	idx, _, st := s.activeMindMapForSelection(nil)
	if st == nil || st.Root == nil || st.View != mindmap.ViewMap || s.isBlockHiddenByFold(idx) ||
		st.LastSource != s.doc.Blocks[idx].Code {
		return 0, nil, errors.New("no active mind map canvas")
	}
	if edit && (s.readOnly || s.IsCollabReadOnly() || s.hasNonOutlineBlockingOverlay() ||
		s.hasActiveMindMapLocalModalOrEdit() || !st.CanChangeCanvas()) {
		return 0, nil, errors.New("mind map is read-only or busy")
	}
	return idx, st, nil
}

// SetMindMapLayout records the same block undo and collaboration state as
// the native layout picker. Keep the pre-edit node paths for save rollback.
func (s *Session) SetMindMapLayout(mode mindmap.LayoutMode) (HostEditRollback, error) {
	idx, st, err := s.ActiveMindMapCanvas(true)
	if err != nil {
		return HostEditRollback{}, err
	}
	prev := s.doc.Blocks[idx]
	rb := s.CaptureHostEditRollback()
	rb.preEditSnap.mindMap = &mindMapUndo{block: prev.ID, selection: st.HistorySelection()}
	if !st.SetCanvasLayout(mode, s.mindMapCallbacks(nil, prev.ID, false)) {
		return HostEditRollback{}, errors.New("mind map layout is locked")
	}
	// Keep the original fence when the body can be replaced verbatim.
	// The Markdown writer validates CleanSource against the updated block.
	if !prev.Dirty && prev.CleanSource != "" && prev.Code != "" {
		open, body, _ := strings.Cut(prev.CleanSource, "\n")
		if tail, ok := strings.CutPrefix(body, prev.Code); ok && (strings.HasPrefix(tail, "\n") || strings.HasPrefix(tail, "\r\n")) {
			b := &s.doc.Blocks[idx]
			b.CleanSource = open + "\n" + b.Code + tail
			b.Dirty = false
		}
	}
	return rb, nil
}
