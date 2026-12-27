package plugins

import (
	"encoding/json"
	"errors"
)

// Coordinates always refer to the underlying records, including the header.
// In particular, a sorted view does not silently change a command's target.
type TableRequest struct {
	Row, Column, Rows, Columns int
	Op, Expected               string
	Values                     [][]string
}

type tableHost interface {
	PluginTable(pluginID string, req TableRequest, valid func() bool) (any, error)
}

func (s *Supervisor) dispatchTableMethod(rt *Runtime, method string, params json.RawMessage, action *systemAction) (any, *rpcError) {
	m := rt.manifest
	if !m.HasPermission(PermTableRead) {
		return nil, missingPerm(PermTableRead)
	}
	var req TableRequest
	switch method {
	case "host.table.read":
		var p struct {
			Row      int    `json:"row"`
			Column   int    `json:"column"`
			Rows     int    `json:"rows"`
			Columns  int    `json:"columns"`
			Expected string `json:"expected_selection"`
		}
		if err := decodeStrictCryptoParams(params, &p); err != nil {
			return nil, rpcErr(-32602, "invalid table range")
		}
		req = TableRequest{Row: p.Row, Column: p.Column, Rows: p.Rows, Columns: p.Columns, Expected: p.Expected}
	case "host.table.edit":
		if !m.HasPermission(PermTableWrite) {
			return nil, missingPerm(PermTableWrite)
		}
		var p struct {
			Row      int         `json:"row"`
			Column   int         `json:"column"`
			Op       string      `json:"op"`
			Expected string      `json:"expected_selection"`
			Values   [][]*string `json:"values"`
		}
		if len(params) > maxPluginNoteWrite || decodeStrictCryptoParams(params, &p) != nil || p.Op == "" || p.Expected == "" {
			return nil, rpcErr(-32602, "table edit requires op and expected_selection, with at most 4 MiB of data")
		}
		req = TableRequest{Op: p.Op, Row: p.Row, Column: p.Column, Expected: p.Expected}
		if p.Op == "set" {
			if len(p.Values) == 0 || len(p.Values) > 4096 || len(p.Values[0]) == 0 || len(p.Values[0]) > 4096/len(p.Values) {
				return nil, rpcErr(-32602, "expected 1 to 4096 cells")
			}
			for _, row := range p.Values {
				if len(row) != len(p.Values[0]) {
					return nil, rpcErr(-32602, "expected a rectangular array of strings")
				}
				line := make([]string, len(row))
				for i, cell := range row {
					if cell == nil {
						return nil, rpcErr(-32602, "null is not a cell value")
					}
					line[i] = *cell
				}
				req.Values = append(req.Values, line)
			}
		} else if p.Values != nil {
			return nil, rpcErr(-32602, "only set accepts values")
		}
	default:
		return nil, rpcErr(-32601, "unknown table method")
	}
	ui, ok := s.cfg.UI.(tableHost)
	if !ok {
		return nil, rpcErr(-32005, "no active table")
	}
	if action != nil && action.insertSelection != "" {
		if req.Expected != "" && action.insertSelection != req.Expected {
			return nil, rpcErr(-32006, "command selection changed")
		}
		req.Expected = action.insertSelection
	}
	allowed := s.systemInteractiveAllowed(rt, action, true)
	if !allowed() {
		return nil, rpcErr(-32007, "table access requires a user action")
	}
	// A command can spend time waiting for its runtime before its first read.
	// Pin that read to the invoking file, even if no selection token exists yet.
	note, pinned := s.contrib.runningCommandNote(m.ID)
	valid := func() bool {
		if !allowed() {
			return false
		}
		if action.commandFile != "" && s.cfg.GetActiveNote != nil {
			return action.commandFile == s.cfg.GetActiveNote()
		}
		return !pinned || note != "" && note == s.ActiveNoteRel()
	}
	res, err := ui.PluginTable(m.ID, req, valid)
	if errors.Is(err, ErrNoteConflict) {
		return nil, rpcErr(-32006, err.Error())
	}
	if err != nil {
		return nil, rpcErr(-32004, err.Error())
	}
	return res, nil
}
