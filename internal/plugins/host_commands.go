package plugins

import (
	"context"
	"encoding/json"
	"time"
)

// Registering a command is exempt. Invoking other people's commands is not.
const PermCommandsExecute Permission = "commands:execute"

type CallableCommand struct {
	PluginID  string `json:"plugin_id,omitempty"`
	ID        string `json:"command_id"`
	Title     string `json:"title"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type commandHost interface {
	// An empty id queries the current surface without executing anything.
	BuiltinCommands(id string, allowed func() bool) ([]CallableCommand, error)
}

func (s *Supervisor) dispatchCommandMethod(rt *Runtime, method string, params json.RawMessage, action *systemAction) (any, *rpcError) {
	if !rt.manifest.HasPermission(PermCommandsExecute) {
		return nil, missingPerm(PermCommandsExecute)
	}
	var pluginID, commandID string
	switch method {
	case "host.commands.list":
		var p struct{}
		if err := decodeStrictCryptoParams(params, &p); err != nil {
			return nil, rpcErr(-32602, "expected empty params")
		}
	case "host.commands.execute":
		var p struct {
			PluginID  json.RawMessage `json:"plugin_id"`
			CommandID string          `json:"command_id"`
		}
		if err := decodeStrictCryptoParams(params, &p); err != nil || !contribIDRe.MatchString(p.CommandID) {
			return nil, rpcErr(-32602, "expected command_id and optional plugin_id")
		}
		if p.PluginID != nil && (json.Unmarshal(p.PluginID, &pluginID) != nil || !pluginIDRe.MatchString(pluginID)) {
			return nil, rpcErr(-32602, "invalid plugin_id")
		}
		commandID = p.CommandID
	}
	if s == nil {
		return nil, rpcErr(-32005, "command host unavailable")
	}
	host, ok := s.cfg.UI.(commandHost)
	if !ok || !s.systemInteractiveAllowed(rt, action, false)() {
		return nil, rpcErr(-32005, "command host or caller unavailable")
	}
	interactive := s.systemInteractiveAllowed(rt, action, true)
	note, pinned := s.contrib.runningCommandNote(rt.manifest.ID)
	allowed := func() bool {
		return interactive() && (!pinned || note == s.ActiveNoteRel())
	}
	if commandID != "" && !allowed() {
		return nil, rpcErr(-32007, "commands require a direct user action")
	}
	if pluginID != "" {
		if err := s.executeSharedCommand(host, rt, action, pluginID, commandID, allowed); err != nil {
			return nil, err
		}
	} else {
		items, err := host.BuiltinCommands(commandID, allowed)
		if err != nil {
			return nil, rpcErr(-32005, err.Error())
		}
		if commandID == "" {
			loc := s.Locale()
			for _, app := range s.enabledContribs(func(c *Contributes) bool { return len(c.Commands) > 0 }) {
				m := &app.Manifest
				if m.ID == rt.manifest.ID || app.NeedsUpdate {
					continue
				}
				reason := sharedCommandRestriction(&rt.manifest, m)
				if reason == "" && s.commandTargetBusy(m.ID) {
					reason = "target plugin is busy"
				}
				for _, cmd := range m.Contributes.Commands {
					if cmd.Hidden || !cmd.AllowPluginCalls {
						continue
					}
					items = append(items, CallableCommand{PluginID: m.ID, ID: cmd.ID, Title: cmd.Title.Resolve(loc), Available: reason == "", Reason: reason})
				}
			}
			if !allowed() {
				for i := range items {
					items[i].Available, items[i].Reason = false, "direct user action required"
				}
			}
			return map[string]any{"commands": items}, nil
		}
	}
	return map[string]bool{"ok": true}, nil
}

// File grants, secrets, executables and network scopes are plugin-specific.
// Matching the permission name alone would still let a caller borrow access.
func sharedCommandRestriction(caller, target *Manifest) string {
	for _, p := range target.Permissions {
		if !IsSensitivePermission(p) {
			continue
		}
		switch p {
		case PermNotesRead, PermNotesWrite, PermNotesPath, PermEditorRead, PermEditorEdit, PermCommandsExecute:
			if !caller.HasPermission(p) {
				return "caller lacks a target permission"
			}
		default:
			return "target uses non-transferable permissions"
		}
	}
	return ""
}

func (s *Supervisor) sharedCommandAllowed(caller, target *Manifest, id string) bool {
	if target.Contributes == nil || s.hidden(target.ID, "commands", id) || sharedCommandRestriction(caller, target) != "" {
		return false
	}
	for _, cmd := range target.Contributes.Commands {
		if cmd.ID == id {
			return !cmd.Hidden && cmd.AllowPluginCalls
		}
	}
	return false
}

func (s *Supervisor) commandTargetBusy(pluginID string) bool {
	l := s.getPluginRPCLock(pluginID)
	l.mu.Lock()
	busy := l.locked
	l.mu.Unlock()
	return busy || s.IsPluginBusyAnyNotebook(pluginID)
}

func (s *Supervisor) executeSharedCommand(host commandHost, rt *Runtime, action *systemAction, pluginID, id string, allowed func() bool) *rpcError {
	if pluginID == rt.manifest.ID {
		return rpcErr(-32001, "a plugin cannot call itself")
	}
	app, ok := s.GetInstalled(pluginID)
	if !ok || !app.Enabled || app.NeedsUpdate || !s.sharedCommandAllowed(&rt.manifest, &app.Manifest, id) {
		return rpcErr(-32005, "command unavailable, hidden or not shared with this caller")
	}
	// The caller already owns its RPC lock. Never wait for a second lock,
	// including when two independent, simultaneous commands call each other.
	unlock, ok := s.tryLockPluginRPC(pluginID)
	if !ok {
		return rpcErr(-32006, "target plugin is busy")
	}
	defer unlock()
	if s.IsPluginBusyAnyNotebook(pluginID) {
		return rpcErr(-32006, "target plugin is busy")
	}
	// Starting a runtime can take long enough for the target installation,
	// user visibility override or calling surface to change.
	current := func() bool {
		if _, err := host.BuiltinCommands("", allowed); err != nil || !allowed() || s.hidden(pluginID, "commands", id) {
			return false
		}
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.checkRuntimeStartAllowedLocked(action.ctx, pluginID, app) == nil
	}
	if !current() {
		return rpcErr(-32007, "command surface unavailable")
	}
	ctx, cancel := context.WithTimeout(action.ctx, 15*time.Second)
	defer cancel()
	// Do not forward the user's interactive scope or the caller's payload.
	// In particular the target cannot start another host.commands.execute.
	ctx = context.WithValue(ctx, systemActionKey{}, systemAction{background: true})
	target, err := s.ensureRuntime(ctx, pluginID, action.notebookRoot)
	if err != nil {
		return rpcErr(-32005, "target plugin could not start")
	}
	if !current() || !s.systemInteractiveAllowed(target, nil, false)() || !s.sharedCommandAllowed(&rt.manifest, &target.manifest, id) {
		return rpcErr(-32007, "command or user action expired")
	}
	res, err := target.Command(ctx, id, CommandContext{Source: "plugin", CallerPluginID: rt.manifest.ID})
	// Status, clipboard data, action bindings and raw errors belong to the
	// target. Only report whether the synchronous invocation succeeded.
	if err != nil || (res.OK != nil && !*res.OK) {
		return rpcErr(-32004, "target plugin command failed")
	}
	return nil
}
