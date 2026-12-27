package plugins

import (
	"encoding/json"
	"errors"
)

type MindMapSelection struct {
	Note           string        `json:"note"`
	Block          int           `json:"block"`
	Sheet          int           `json:"sheet"`
	Layout         string        `json:"layout"`
	SelectionToken string        `json:"selection_token"`
	SelectedIDs    []int         `json:"selected_ids"`
	Nodes          []MindMapNode `json:"nodes"`
}

type MindMapNode struct {
	ID       int     `json:"id"`
	ParentID int     `json:"parent_id"`
	Text     *string `json:"text,omitempty"`
}

type MindMapRequest struct {
	PluginID          string
	ExpectedSelection string
	NodeIDs           []int
	Layout            string
	ReadNote          bool
}

type mindMapHost interface {
	MindMap(req MindMapRequest, valid func() bool) (MindMapSelection, error)
}

var ErrInvalidMindMapSelection = errors.New("unknown, folded or duplicate mind map node")
var ErrInvalidMindMapLayout = errors.New("invalid mind map layout")

func (s *Supervisor) dispatchMindMapMethod(rt *Runtime, method string, params json.RawMessage, action *systemAction) (any, *rpcError) {
	m := &rt.manifest
	if !m.HasPermission(PermEditorRead) {
		return nil, missingPerm(PermEditorRead)
	}
	write := method != "host.mindmap.selection"
	if write && !m.HasPermission(PermEditorEdit) {
		return nil, missingPerm(PermEditorEdit)
	}
	req := MindMapRequest{PluginID: m.ID, ReadNote: m.HasPermission(PermNotesRead)}
	switch method {
	case "host.mindmap.selection":
		var p struct{}
		if err := decodeStrictCryptoParams(params, &p); err != nil {
			return nil, rpcErr(-32602, "expected empty params")
		}
	case "host.mindmap.select":
		var p struct {
			Expected string `json:"expected_selection"`
			IDs      []int  `json:"node_ids"`
		}
		if err := decodeStrictCryptoParams(params, &p); err != nil || p.IDs == nil || p.Expected == "" {
			return nil, rpcErr(-32602, "expected_selection and node_ids are required")
		}
		req.ExpectedSelection, req.NodeIDs = p.Expected, p.IDs
	case "host.mindmap.layout":
		var p struct {
			Expected string `json:"expected_selection"`
			Layout   string `json:"layout"`
		}
		if err := decodeStrictCryptoParams(params, &p); err != nil || p.Expected == "" || p.Layout == "" {
			return nil, rpcErr(-32602, "expected_selection and layout are required")
		}
		req.ExpectedSelection, req.Layout = p.Expected, p.Layout
	}
	if s == nil {
		return nil, rpcErr(-32005, "mind map unavailable")
	}
	ui, ok := s.cfg.UI.(mindMapHost)
	if !ok {
		return nil, rpcErr(-32005, "mind map unavailable")
	}
	allowed := s.systemInteractiveAllowed(rt, action, write)
	epoch := s.notebookEpoch.Load()
	root := rt.notebookRoot()
	note, pinned := s.contrib.runningCommandNote(m.ID)
	valid := func() bool {
		return allowed() && epoch == s.notebookEpoch.Load() && root == s.NotebookRoot() &&
			(!pinned || (note != "" && note == s.ActiveNoteRel()))
	}
	if !valid() || (write && (action == nil || action.insertSelection != "")) {
		return nil, rpcErr(-32007, "mind map request outside the current action or note")
	}
	res, err := ui.MindMap(req, valid)
	switch {
	case errors.Is(err, ErrNoteConflict):
		return nil, rpcErr(-32006, "mind map selection changed or save failed")
	case errors.Is(err, ErrInvalidMindMapSelection), errors.Is(err, ErrInvalidMindMapLayout):
		return nil, rpcErr(-32602, err.Error())
	case err != nil:
		return nil, rpcErr(-32005, err.Error())
	}
	return res, nil
}
