package plugins

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Descriptions are untrusted plugin data. They never register an executable entry.
type PluginAI struct {
	Capabilities []PluginCapability `json:"capabilities"`
}
type PluginCapability struct {
	ID                    string   `json:"id"`
	Description           string   `json:"description"`
	Entry                 string   `json:"entry"`
	Command               string   `json:"command,omitempty"`
	RequiresConfiguration bool     `json:"requires_configuration,omitempty"`
	SideEffects           []string `json:"side_effects,omitempty"`
}

func (m Manifest) validateAI() error {
	if m.AI == nil {
		return nil
	}
	if len(m.AI.Capabilities) == 0 || len(m.AI.Capabilities) > 32 {
		return fmt.Errorf("ai.capabilities requires 1..32 entries")
	}
	seen := map[string]bool{}
	for _, c := range m.AI.Capabilities {
		if seen[c.ID] || !contribIDRe.MatchString(c.ID) || strings.TrimSpace(c.Description) == "" || utf8.RuneCountInString(c.Description) > 240 || strings.ContainsAny(c.Description, "\r\n\x00") {
			return fmt.Errorf("invalid or duplicate ai.capabilities entry %q", c.ID)
		}
		seen[c.ID] = true
		switch c.Entry {
		case "settings":
			if !m.HasSettingsPage() || c.Command != "" {
				return fmt.Errorf("ai.capabilities %q requires settings_page and no command", c.ID)
			}
		case "command":
			if !m.Contributes.hasCommand(c.Command) {
				return fmt.Errorf("unknown ai.capabilities command %q", c.Command)
			}
			for _, cmd := range m.Contributes.Commands {
				if cmd.ID == c.Command && cmd.Hidden {
					return fmt.Errorf("hidden ai.capabilities command %q", c.Command)
				}
			}
		default:
			return fmt.Errorf("ai.capabilities entry must be settings or command")
		}
		if len(c.SideEffects) > 16 {
			return fmt.Errorf("too many side_effects for %q", c.ID)
		}
		for _, v := range c.SideEffects {
			if !contribIDRe.MatchString(v) {
				return fmt.Errorf("invalid side_effect %q", v)
			}
		}
	}
	return nil
}

func (s *Supervisor) installedPluginIndex() string {
	items := make([]map[string]any, 0)
	for _, a := range s.Installed() {
		m := a.Manifest
		item := map[string]any{"id": m.ID, "name": m.Name.Resolve(s.Locale()), "summary": m.Summary.Resolve(s.Locale()), "version": m.Version, "enabled": a.Enabled, "dev": a.Dev, "has_settings_page": m.HasSettingsPage(), "needs_update": a.NeedsUpdate}
		if m.AI != nil {
			item["ai"] = m.AI
		}
		items = append(items, item)
	}
	return marshalPrettyJSON(map[string]any{"plugins": items})
}

func (s *Supervisor) describePlugin(a InstalledApp, out map[string]any) {
	m := a.Manifest
	out["name"] = m.Name.Resolve(s.Locale())
	out["has_settings_page"] = m.HasSettingsPage()
	out["needs_update"] = a.NeedsUpdate
	out["settings_visible"] = m.HasSettingsPage() && s.SettingsEntryVisible(m.ID)
	out["permissions"] = m.Permissions
	out["surfaces"] = m.Surfaces
	out["contributes"] = m.Contributes
	if m.AI != nil {
		out["ai"] = m.AI
	}
	events := []Permission{}
	for _, p := range m.Permissions {
		if strings.HasPrefix(string(p), "events:") {
			events = append(events, p)
		}
	}
	out["events"] = events
	hidden := []string{}
	for key, hide := range s.displayPrefs().Hidden {
		if hide && strings.HasPrefix(key, m.ID+"/") {
			hidden = append(hidden, strings.TrimPrefix(key, m.ID+"/"))
		}
	}
	out["hidden_entries"] = hidden
	commands := []map[string]string{}
	for _, cmd := range s.Commands() {
		if cmd.PluginID == m.ID {
			shortcut := cmd.Shortcut
			if s.cfg.CommandShortcut != nil {
				shortcut = s.cfg.CommandShortcut(m.ID, cmd.ID, shortcut)
			}
			commands = append(commands, map[string]string{"id": cmd.ID, "title": cmd.Title, "shortcut": shortcut})
		}
	}
	out["available_commands"] = commands
}

// A request authorizes nothing until the host's own action button is pressed.
// Pin the installation, workspace and target through the plugin RPC queue.
type commandApproval struct {
	plugin, command, target, expired string
	binding                          *ToastActionBinding
	until                            time.Time
}

func (s *Supervisor) commandTarget() string {
	if s.cfg.GetActiveNote != nil {
		return s.cfg.GetActiveNote()
	}
	return ""
}
func (a *commandApproval) valid(s *Supervisor) bool {
	if time.Now().After(a.until) || s.commandTarget() != a.target {
		return false
	}
	if ok, _ := s.toastActionBindingValid(a.plugin, a.binding); !ok {
		return false
	}
	for _, cmd := range s.Commands() {
		if cmd.PluginID == a.plugin && cmd.ID == a.command {
			return true
		}
	}
	return false
}
func (s *Supervisor) requestPluginCommand(raw json.RawMessage) (string, bool) {
	var args struct {
		ID      string `json:"id"`
		Command string `json:"command_id"`
	}
	if json.Unmarshal(raw, &args) != nil || args.ID == "" || args.Command == "" {
		return "id and command_id are required", true
	}
	if s.cfg.UI == nil {
		return "interactive Block window required", true
	}
	id := args.ID
	binding := s.captureToastActionBinding(id, "", s.NotebookRoot(), s.notebookEpoch.Load())
	app, ok := s.GetInstalled(id)
	if !ok || !app.Enabled || app.NeedsUpdate {
		return "plugin unavailable", true
	}
	binding.PluginVersion = app.Manifest.Version
	loc := s.Locale()
	a := &commandApproval{plugin: id, command: args.Command, binding: binding, target: s.commandTarget(), until: time.Now().Add(30 * time.Second), expired: LocalizedText{Zh: "请求过期或目标已变，未执行命令", En: "Request expired or target changed. Command cancelled."}.Resolve(loc)}
	if !a.valid(s) {
		return "command unavailable or hidden", true
	}
	title := ""
	for _, cmd := range app.Manifest.Contributes.Commands {
		if cmd.ID == a.command {
			title = cmd.Title.Resolve(loc)
		}
	}
	var once sync.Once
	req := ToastRequest{Message: LocalizedText{Zh: "允许 AI 执行插件命令？", En: "Allow AI to run this plugin command?"}.Resolve(loc), Tone: "warning", Duration: 30 * time.Second,
		Body: fmt.Sprintf("%s (%s / %s)", title, id, a.command), Action: &ToastAction{ID: "approve-command", Label: LocalizedText{Zh: "执行一次", En: "Run once"}.Resolve(loc)},
		OnAction: func() {
			once.Do(func() {
				if !a.valid(s) {
					s.NotifyHost(ToastRequest{Message: a.expired, Tone: "warning"})
					return
				}
				cc := CommandContext{Source: "palette", Note: s.ActiveNoteRel(), File: a.target}
				if s.cfg.CommandSelection != nil && app.Manifest.HasPermission(PermEditorRead) {
					cc.Selection = s.cfg.CommandSelection()
				}
				s.runCommandAsync(id, a.command, cc, a)
			})
		}}
	r := s.NotifyHost(req)
	if !r.Shown && !r.Queued {
		return "confirmation unavailable", true
	}
	return marshalPrettyJSON(map[string]any{"status": "pending_user_confirmation", "id": id, "command_id": a.command, "expires_in_seconds": 30}), false
}
