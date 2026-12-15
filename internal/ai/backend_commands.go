package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
)

const (
	backendCommandFreshTTL   = 15 * time.Second
	backendCommandErrorRetry = 5 * time.Second
	acpCommandDrainWindow    = 3 * time.Second
)

// BackendCommand describes one slash command dynamically discovered from a
// third-party AI backend (never maintained as a static hardcoded list).
type BackendCommand struct {
	Name        string
	Description string
	InputHint   string
	Aliases     []string
	Source      string
}

type backendCommandCacheEntry struct {
	workDir     string
	commands    []BackendCommand
	loading     bool
	refreshedAt time.Time
	lastErr     string
	gen         uint64
}

type backendCommandsStore struct {
	entries map[model.BackendKind]*backendCommandCacheEntry
	genSeq  uint64
}

func (c *Controller) backendCommandEntryLocked(kind model.BackendKind) *backendCommandCacheEntry {
	if c.backendCommands.entries == nil {
		c.backendCommands.entries = make(map[model.BackendKind]*backendCommandCacheEntry)
	}
	ent := c.backendCommands.entries[kind]
	if ent == nil {
		ent = &backendCommandCacheEntry{}
		c.backendCommands.entries[kind] = ent
	}
	return ent
}

// SetBackendCommandsForTest injects discovered backend commands directly (for tests and previews).
func (c *Controller) SetBackendCommandsForTest(kind model.BackendKind, cmds []BackendCommand) {
	c.mu.Lock()
	ent := c.backendCommandEntryLocked(kind)
	ent.workDir = c.activeRootLocked()
	ent.commands = normalizeBackendCommands(cmds)
	ent.loading = false
	ent.refreshedAt = time.Now()
	ent.lastErr = ""
	c.pickerCache.valid = false
	c.mu.Unlock()
}

// RefreshBackendCommandsAsync triggers an asynchronous command discovery refresh for kind.
func (c *Controller) RefreshBackendCommandsAsync(kind model.BackendKind, force bool) {
	c.ensureBackendCommandsAsync(kind, force)
}

// InvalidateBackendCommands clears the freshness timestamp for kind (or all backends when kind == "").
func (c *Controller) InvalidateBackendCommands(kind model.BackendKind) {
	c.mu.Lock()
	if kind == "" {
		for _, ent := range c.backendCommands.entries {
			ent.refreshedAt = time.Time{}
		}
	} else if ent := c.backendCommands.entries[kind]; ent != nil {
		ent.refreshedAt = time.Time{}
	}
	c.pickerCache.valid = false
	c.mu.Unlock()
}

func (c *Controller) backendCommandsLocked(kind model.BackendKind) []BackendCommand {
	if kind == "" || kind == model.BackendBuiltin {
		return nil
	}
	ent := c.backendCommands.entries[kind]
	if ent == nil {
		return nil
	}
	return ent.commands
}

func (c *Controller) backendCommandsLoadingLocked(kind model.BackendKind) bool {
	if kind == "" || kind == model.BackendBuiltin {
		return false
	}
	ent := c.backendCommands.entries[kind]
	return ent != nil && ent.loading
}

func (c *Controller) backendCommandsHashLocked(kind model.BackendKind) (uint64, int) {
	cmds := c.backendCommandsLocked(kind)
	h := fnvOffset64
	for i := range cmds {
		h = hashString64(h, cmds[i].Name)
		h = hashString64(h, cmds[i].Description)
		h = hashString64(h, cmds[i].InputHint)
	}
	return h, len(cmds)
}

func (c *Controller) ensureBackendCommandsAsync(kind model.BackendKind, force bool) {
	if kind == "" || kind == model.BackendBuiltin {
		return
	}
	c.mu.Lock()
	if c.mockResponder || !c.providerCfg.Enabled || !supportsCLI(kind) || !c.isCLIAvailableLocked(kind) {
		c.mu.Unlock()
		return
	}
	workDir := strings.TrimSpace(c.activeRootLocked())
	ent := c.backendCommandEntryLocked(kind)
	workDirChanged := ent.workDir != workDir
	if !force && !workDirChanged {
		if ent.loading {
			c.mu.Unlock()
			return
		}
		if !ent.refreshedAt.IsZero() {
			ttl := backendCommandFreshTTL
			if ent.lastErr != "" && len(ent.commands) == 0 {
				ttl = backendCommandErrorRetry
			}
			if time.Since(ent.refreshedAt) < ttl {
				c.mu.Unlock()
				return
			}
		}
	}
	c.backendCommands.genSeq++
	gen := c.backendCommands.genSeq
	ent.gen = gen
	ent.workDir = workDir
	ent.loading = true
	if workDirChanged {
		// Keep previous commands visible during stale-while-revalidate unless none exist,
		// so the picker never flashes empty on quick folder switches.
		c.pickerCache.valid = false
	}
	opt := c.backendsCfg.Adapters[string(kind)]
	if strings.TrimSpace(opt.BinaryPath) != "" {
		setCustomCLIBinaryPath(kind, opt.BinaryPath)
	}
	c.mu.Unlock()
	c.requestRedraw()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmds, err := DiscoverBackendCommands(ctx, kind, workDir)
		if err != nil {
			files.LogWarnf("ai backend commands refresh failed: backend=%s err=%v", kind, err)
		}
		norm := normalizeBackendCommands(cmds)
		c.mu.Lock()
		ent := c.backendCommandEntryLocked(kind)
		changed := false
		if ent.gen == gen {
			ent.loading = false
			ent.refreshedAt = time.Now()
			if err != nil {
				ent.lastErr = err.Error()
			} else {
				ent.lastErr = ""
				if !backendCommandsEqual(ent.commands, norm) {
					ent.commands = norm
					c.pickerCache.valid = false
					changed = true
				}
			}
			// Always redraw once loading completes if the picker may show a loading indicator.
			changed = true
		}
		c.mu.Unlock()
		if changed {
			c.requestRedraw()
		}
	}()
}

// recordLiveACPCommands updates the cached command list when a live ACP session
// pushes an `available_commands_update` notification.
func (c *Controller) recordLiveACPCommands(kind model.BackendKind, workDir string, upd map[string]any) {
	if kind == "" || kind == model.BackendBuiltin {
		return
	}
	cmds, ok := parseACPCommandsUpdate(upd)
	if !ok {
		return
	}
	c.mu.Lock()
	ent := c.backendCommandEntryLocked(kind)
	if workDir != "" && ent.workDir == "" {
		ent.workDir = workDir
	}
	changed := !backendCommandsEqual(ent.commands, cmds)
	ent.commands = cmds
	ent.refreshedAt = time.Now()
	ent.lastErr = ""
	if changed {
		c.pickerCache.valid = false
	}
	c.mu.Unlock()
	if changed {
		c.requestRedraw()
	}
}

func (c *Controller) pickerBackendCommandItemsLocked(selected model.BackendKind, existingLower map[string]bool) []pickItem {
	cmds := c.backendCommandsLocked(selected)
	if len(cmds) == 0 {
		return nil
	}
	out := make([]pickItem, 0, len(cmds))
	for _, cmd := range cmds {
		key := strings.ToLower(cmd.Name)
		if key == "" || existingLower[key] {
			continue
		}
		existingLower[key] = true
		hint := cmd.Description
		if hint == "" && cmd.InputHint != "" {
			hint = cmd.InputHint
		}
		out = append(out, pickItem{
			kind:      pickBackendCommand,
			value:     cmd.Name,
			label:     "/" + cmd.Name,
			hint:      hint,
			backend:   selected,
			aliases:   cmd.Aliases,
			inputHint: cmd.InputHint,
		})
	}
	return out
}

func (c *Controller) applyBackendCommandPickLocked(it pickItem, token string) (string, bool) {
	if !strings.HasSuffix(c.draftText, token) {
		return c.draftText, false
	}
	rest := c.draftText[:len(c.draftText)-len(token)]
	c.pickIndex = 0
	c.draftText = rest + "/" + it.value + " "
	c.composerSelectEnd = true
	if c.tabDrafts != nil {
		c.saveTabDraftLocked()
	}
	c.persistActiveDraftLocked()
	return c.draftText, true
}

func formatBackendCommandTooltipBody(it pickItem) string {
	body := strings.TrimSpace(it.hint)
	argHint := strings.TrimSpace(it.inputHint)
	if argHint != "" && argHint != body {
		if body == "" {
			body = argHint
		} else {
			body = argHint + "\n" + body
		}
	}
	return pickerTooltipBody(body)
}

func pickerSlashHeaderTitle(selected model.BackendKind, cmdLoading, hasBackendCmds bool) string {
	if cmdLoading && !hasBackendCmds && selected != "" && selected != model.BackendBuiltin {
		return fmt.Sprintf(theme.Tr("指令与技能 · 正在读取 %s 指令…", "Commands & Skills · Loading %s commands…"), selected.DisplayName())
	}
	return theme.Tr("指令与技能", "Commands & Skills")
}

// leadingSlashCommand extracts the command name from a prompt starting with "/<cmd>".
// It returns ok=false for Unix file paths like "/Users/foo/bar" unless explicitly matched
// against a discovered backend command.
func (c *Controller) isLeadingBackendCommandLocked(kind model.BackendKind, text string) bool {
	if kind == "" || kind == model.BackendBuiltin {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") || len(trimmed) < 2 {
		return false
	}
	rest := trimmed[1:]
	if idx := strings.IndexAny(rest, " \t\r\n"); idx >= 0 {
		rest = rest[:idx]
	}
	if rest == "" {
		return false
	}
	for _, cmd := range c.backendCommandsLocked(kind) {
		if strings.EqualFold(cmd.Name, rest) {
			return true
		}
		for _, al := range cmd.Aliases {
			if strings.EqualFold(al, rest) {
				return true
			}
		}
	}
	return isCleanSlashCommandToken(rest)
}

func isCleanSlashCommandToken(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false
	}
	hasAlphaNum := false
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			hasAlphaNum = true
			continue
		}
		switch r {
		case '-', '_', ':', '.':
		default:
			return false
		}
	}
	return hasAlphaNum
}

// cliTurnPromptWithLeadingCommand keeps a native third-party slash command on line 1
// so CLIs that match `^/<command>` execute it natively, while placing Block workspace,
// history, and attachment context right underneath.
func cliTurnPromptWithLeadingCommand(scope notebookScope, messages []model.ChatMessage, userIndex int, leadingCommand bool) string {
	if !leadingCommand {
		return cliTurnPrompt(scope, messages, userIndex)
	}
	var entries []string
	for i := 0; i < userIndex; i++ {
		m := messages[i]
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		raw := m.Content
		if m.Role == "user" {
			raw = formatHistoricalUserMessage(m)
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		entries = append(entries, m.Role+": "+raw)
	}
	m := messages[userIndex]
	curText := strings.TrimSpace(userMessageModelText(m, true))
	ctxHeader := formatTurnContextBlock(scope)
	var prompt strings.Builder
	prompt.WriteString(curText)
	if ctxHeader != "" {
		prompt.WriteString("\n\n")
		prompt.WriteString(ctxHeader)
	}
	if len(entries) > 0 {
		prompt.WriteString("\n\nPrevious chat messages:\n")
		for _, entry := range entries {
			prompt.WriteString(entry)
			prompt.WriteString("\n")
		}
	}
	if m.Context != "" {
		prompt.WriteString(m.Context)
	}
	return prompt.String()
}

// DiscoverBackendCommands dynamically queries kind for its currently available native
// slash commands and skills without relying on any hardcoded command list.
func DiscoverBackendCommands(ctx context.Context, kind model.BackendKind, workDir string) ([]BackendCommand, error) {
	if kind == "" || kind == model.BackendBuiltin {
		return nil, nil
	}
	if !isCLIInstalled(kind) {
		return nil, nil
	}
	switch kind {
	case model.BackendClaude:
		return discoverClaudeCommands(ctx, workDir)
	case model.BackendCodex:
		return discoverCodexCommands(ctx, workDir)
	case model.BackendPi:
		return discoverPiCommands(ctx, workDir)
	case model.BackendDsh:
		return discoverDshCommands(workDir), nil
	case model.BackendAgy:
		return discoverACPCommands(ctx, model.BackendAgy, []string{"acp", "--process-per-session"}, "", workDir)
	default:
		if agent, ok := acpAgents[kind]; ok {
			return discoverACPCommands(ctx, kind, agent.args, agent.authMethod, workDir)
		}
		return nil, nil
	}
}

func resolveDiscoveryWorkDir(workDir string) (dir string, cleanup func(), err error) {
	workDir = strings.TrimSpace(workDir)
	if workDir != "" {
		if info, statErr := os.Stat(workDir); statErr == nil && info.IsDir() {
			return workDir, func() {}, nil
		}
	}
	tmp, err := os.MkdirTemp("", "block-ai-cmds-")
	if err != nil {
		return "", func() {}, err
	}
	return tmp, func() { _ = os.RemoveAll(tmp) }, nil
}

func collapseSingleLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

func normalizeBackendCommands(in []BackendCommand) []BackendCommand {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]int, len(in))
	out := make([]BackendCommand, 0, len(in))
	for _, raw := range in {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw.Name), "/"))
		if name == "" {
			continue
		}
		desc := collapseSingleLine(raw.Description)
		hint := collapseSingleLine(raw.InputHint)
		var aliases []string
		for _, a := range raw.Aliases {
			a = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), "/"))
			if a != "" && !strings.EqualFold(a, name) {
				aliases = append(aliases, a)
			}
		}
		key := strings.ToLower(name)
		if idx, exists := seen[key]; exists {
			if out[idx].Description == "" && desc != "" {
				out[idx].Description = desc
			}
			if out[idx].InputHint == "" && hint != "" {
				out[idx].InputHint = hint
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, BackendCommand{
			Name:        name,
			Description: desc,
			InputHint:   hint,
			Aliases:     aliases,
			Source:      strings.TrimSpace(raw.Source),
		})
	}
	return out
}

func backendCommandsEqual(a, b []BackendCommand) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Description != b[i].Description || a[i].InputHint != b[i].InputHint || a[i].Source != b[i].Source {
			return false
		}
		if !slicesEqual(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}

// parseACPCommandsUpdate extracts availableCommands from an ACP `session/update`
// payload whose `sessionUpdate` is `"available_commands_update"`.
func parseACPCommandsUpdate(upd map[string]any) ([]BackendCommand, bool) {
	if upd == nil {
		return nil, false
	}
	if kind, _ := upd["sessionUpdate"].(string); kind != "available_commands_update" {
		return nil, false
	}
	rawList, ok := upd["availableCommands"].([]any)
	if !ok {
		return nil, true
	}
	cmds := make([]BackendCommand, 0, len(rawList))
	for _, raw := range rawList {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		name, _ := m["name"].(string)
		desc, _ := m["description"].(string)
		var inputHint string
		if inp, ok := m["input"].(map[string]any); ok {
			inputHint, _ = inp["hint"].(string)
		}
		cmds = append(cmds, BackendCommand{
			Name:        name,
			Description: desc,
			InputHint:   inputHint,
			Source:      "acp",
		})
	}
	return normalizeBackendCommands(cmds), true
}

// discoverACPCommands opens a temporary ACP session, captures `available_commands_update`
// notifications (including asynchronous notifications pushed right after `session/new`),
// and closes/deletes the temporary session cleanly before terminating the subprocess.
func discoverACPCommands(parent context.Context, kind model.BackendKind, args []string, authMethod, workDir string) ([]BackendCommand, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	dir, cleanup, err := resolveDiscoveryWorkDir(workDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	cmd := cliCommand(ctx, string(kind), args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stopClosing := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer func() {
		stopClosing()
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	type readItem struct {
		frame map[string]any
		err   error
	}
	framesCh := make(chan readItem, 64)
	go func() {
		defer close(framesCh)
		scanner := newLineReader(stdout)
		for scanner.Scan() {
			var frame map[string]any
			dec := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
			dec.UseNumber()
			if dec.Decode(&frame) != nil {
				continue
			}
			framesCh <- readItem{frame: frame}
		}
		if err := scanner.Err(); err != nil {
			framesCh <- readItem{err: err}
		}
	}()

	enc := json.NewEncoder(stdin)
	nextID := 0
	var discovered []BackendCommand
	gotUpdate := false

	handleFrame := func(frame map[string]any) error {
		if frame["method"] == nil {
			return nil
		}
		if frame["id"] != nil {
			return enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      frame["id"],
				"error":   map[string]any{"code": -32601, "message": "Unsupported ACP request"},
			})
		}
		if method, _ := frame["method"].(string); method == "session/update" {
			params, _ := frame["params"].(map[string]any)
			upd, _ := params["update"].(map[string]any)
			if cmds, ok := parseACPCommandsUpdate(upd); ok {
				discovered = cmds
				if len(cmds) > 0 {
					gotUpdate = true
				}
			}
		}
		return nil
	}

	call := func(callCtx context.Context, method string, params map[string]any) (map[string]any, error) {
		nextID++
		id := nextID
		if err := enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		}); err != nil {
			return nil, err
		}
		for {
			select {
			case <-callCtx.Done():
				return nil, callCtx.Err()
			case item, ok := <-framesCh:
				if !ok {
					return nil, fmt.Errorf("%s process exited unexpectedly", kind.DisplayName())
				}
				if item.err != nil {
					return nil, item.err
				}
				frame := item.frame
				if frame["method"] != nil {
					if err := handleFrame(frame); err != nil {
						return nil, err
					}
					continue
				}
				if !rpcIDMatches(frame["id"], strconv.Itoa(id)) {
					continue
				}
				if frame["error"] != nil {
					return nil, fmt.Errorf("%s: %s", kind.DisplayName(), rpcErrorMessage(frame["error"]))
				}
				res, _ := frame["result"].(map[string]any)
				return res, nil
			}
		}
	}

	initRes, err := call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	if authMethod != "" {
		if _, err := call(ctx, "authenticate", map[string]any{"methodId": authMethod}); err != nil {
			return nil, err
		}
	}
	sessionRes, err := call(ctx, "session/new", map[string]any{
		"cwd":        dir,
		"mcpServers": []map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	sessionID, _ := sessionRes["sessionId"].(string)

	// ACP agents commonly push available_commands_update asynchronously right after
	// session/new returns (e.g. ~15ms for agy, ~1.5s for cursor-agent). Wait briefly
	// and stop immediately once the notification arrives.
	if !gotUpdate {
		timer := time.NewTimer(acpCommandDrainWindow)
		defer timer.Stop()
	drainLoop:
		for !gotUpdate {
			select {
			case <-ctx.Done():
				break drainLoop
			case <-timer.C:
				break drainLoop
			case item, ok := <-framesCh:
				if !ok || item.err != nil {
					break drainLoop
				}
				if err := handleFrame(item.frame); err != nil {
					break drainLoop
				}
			}
		}
	}

	// Clean up the temporary discovery session so it does not pollute user session history.
	if sessionID != "" {
		caps, _ := initRes["agentCapabilities"].(map[string]any)
		sessionCaps, _ := caps["sessionCapabilities"].(map[string]any)
		for _, action := range []string{"delete", "close"} {
			if _, ok := sessionCaps[action]; ok {
				closeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				_, _ = call(closeCtx, "session/"+action, map[string]any{"sessionId": sessionID})
				stop()
				break
			}
		}
	}

	return discovered, nil
}

// parseClaudeInitializeCommands parses the `commands` array from Claude CLI's
// stream-json `control_request` `initialize` response.
func parseClaudeInitializeCommands(raw []any) []BackendCommand {
	cmds := make([]BackendCommand, 0, len(raw))
	for _, entry := range raw {
		m, _ := entry.(map[string]any)
		if m == nil {
			continue
		}
		if hidden, _ := m["isHidden"].(bool); hidden {
			continue
		}
		if hidden, _ := m["hidden"].(bool); hidden {
			continue
		}
		name, _ := m["name"].(string)
		desc, _ := m["menuDescription"].(string)
		if strings.TrimSpace(desc) == "" {
			desc, _ = m["description"].(string)
		}
		argHint, _ := m["argumentHint"].(string)
		var aliases []string
		if rawAliases, ok := m["aliases"].([]any); ok {
			for _, a := range rawAliases {
				if s, ok := a.(string); ok && strings.TrimSpace(s) != "" {
					aliases = append(aliases, s)
				}
			}
		}
		src := "claude"
		if builtin, _ := m["builtin"].(bool); builtin {
			src = "builtin"
		}
		cmds = append(cmds, BackendCommand{
			Name:        name,
			Description: desc,
			InputHint:   argHint,
			Aliases:     aliases,
			Source:      src,
		})
	}
	return normalizeBackendCommands(cmds)
}

func discoverClaudeCommands(parent context.Context, workDir string) ([]BackendCommand, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	dir, cleanup, err := resolveDiscoveryWorkDir(workDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	// Omit `--setting-sources ""` so Claude dynamically returns built-in, plugin,
	// user, and workspace commands matching Block's native execution mode.
	cmd := cliCommand(
		ctx,
		"claude",
		"-p",
		"--verbose",
		"--tools", "",
		"--strict-mcp-config",
		"--permission-mode", "dontAsk",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	)
	cmd.Dir = dir
	cmd.Env = envWithout(cmd.Env, "CLAUDECODE")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	initReq := `{"type":"control_request","request_id":"block_commands","request":{"subtype":"initialize","hooks":null}}` + "\n"
	if _, err := io.WriteString(stdin, initReq); err != nil {
		return nil, err
	}

	type result struct {
		cmds []BackendCommand
		err  error
	}
	done := make(chan result, 1)
	go func() {
		scanner := newLineReader(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var frame map[string]any
			if json.Unmarshal([]byte(line), &frame) != nil {
				continue
			}
			respWrap, _ := frame["response"].(map[string]any)
			if respWrap == nil {
				continue
			}
			if reqID, _ := respWrap["request_id"].(string); reqID != "block_commands" {
				continue
			}
			respBody, _ := respWrap["response"].(map[string]any)
			if respBody == nil {
				done <- result{err: errors.New("Claude initialize response missing body")}
				return
			}
			rawCmds, _ := respBody["commands"].([]any)
			done <- result{cmds: parseClaudeInitializeCommands(rawCmds)}
			return
		}
		if err := scanner.Err(); err != nil {
			done <- result{err: err}
			return
		}
		done <- result{err: errors.New("Claude exited before returning commands")}
	}()

	select {
	case res := <-done:
		return res.cmds, res.err
	case <-ctx.Done():
		return nil, errors.New("Claude command discovery timed out")
	}
}

// parseCodexSkillsList parses the `result` object from Codex app-server's `skills/list`.
func parseCodexSkillsList(res map[string]any) []BackendCommand {
	if res == nil {
		return nil
	}
	data, _ := res["data"].([]any)
	var cmds []BackendCommand
	for _, entry := range data {
		bucket, _ := entry.(map[string]any)
		if bucket == nil {
			continue
		}
		skills, _ := bucket["skills"].([]any)
		for _, rawSkill := range skills {
			sm, _ := rawSkill.(map[string]any)
			if sm == nil {
				continue
			}
			if enabled, ok := sm["enabled"].(bool); ok && !enabled {
				continue
			}
			name, _ := sm["name"].(string)
			desc, _ := sm["shortDescription"].(string)
			if strings.TrimSpace(desc) == "" {
				if iface, ok := sm["interface"].(map[string]any); ok {
					desc, _ = iface["shortDescription"].(string)
				}
			}
			if strings.TrimSpace(desc) == "" {
				desc, _ = sm["description"].(string)
			}
			scope, _ := sm["scope"].(string)
			cmds = append(cmds, BackendCommand{
				Name:        name,
				Description: desc,
				Source:      scope,
			})
		}
	}
	return normalizeBackendCommands(cmds)
}

func userCodexHome() string {
	if v := strings.TrimSpace(platformLookupEnv("CODEX_HOME")); v != "" {
		return expandHomePath(v)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// scanCodexCustomPrompts dynamically reads user prompt slash commands from
// `$CODEX_HOME/prompts/*.md` (no hardcoded command list).
func scanCodexCustomPrompts(codexHome string) []BackendCommand {
	if strings.TrimSpace(codexHome) == "" {
		return nil
	}
	promptsDir := filepath.Join(codexHome, "prompts")
	entries, err := os.ReadDir(promptsDir)
	if err != nil {
		return nil
	}
	var cmds []BackendCommand
	for _, ent := range entries {
		if ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		if !strings.EqualFold(filepath.Ext(ent.Name()), ".md") {
			continue
		}
		stem := strings.TrimSuffix(ent.Name(), filepath.Ext(ent.Name()))
		if strings.TrimSpace(stem) == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(promptsDir, ent.Name()))
		if err != nil {
			continue
		}
		meta := parseCommandFrontmatter(string(raw))
		desc := meta.description
		if desc == "" {
			desc = firstPromptSummaryLine(string(raw))
		}
		cmds = append(cmds, BackendCommand{
			Name:        stem,
			Description: desc,
			InputHint:   meta.argumentHint,
			Source:      "prompt",
		})
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
	return normalizeBackendCommands(cmds)
}

func discoverCodexCommands(parent context.Context, workDir string) ([]BackendCommand, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	dir, cleanup, err := resolveDiscoveryWorkDir(workDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	cmd := cliCommand(ctx, "codex", "app-server")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	type result struct {
		cmds []BackendCommand
		err  error
	}
	done := make(chan result, 1)
	go func() {
		scanner := newLineReader(stdout)
		sendRPC := func(payload map[string]any) error {
			raw, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(stdin, "%s\n", raw)
			return err
		}
		waitResponse := func(wantID int) (map[string]any, error) {
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if !strings.HasPrefix(line, "{") {
					continue
				}
				var msg map[string]any
				if json.Unmarshal([]byte(line), &msg) != nil {
					continue
				}
				_, hasMethod := msg["method"]
				idNum, hasID := rpcIntID(msg["id"])
				if hasID && !hasMethod && idNum == wantID {
					if errObj, hasErr := msg["error"]; hasErr && errObj != nil {
						return nil, errors.New(rpcErrorMessage(errObj))
					}
					res, _ := msg["result"].(map[string]any)
					return res, nil
				}
				if msg["id"] != nil && hasMethod {
					_ = sendRPC(map[string]any{
						"id":    msg["id"],
						"error": map[string]any{"code": -32601, "message": "Requests are disabled during command discovery"},
					})
				}
			}
			return nil, errors.New("Codex app-server exited")
		}

		if err := sendRPC(map[string]any{
			"id":     1,
			"method": "initialize",
			"params": map[string]any{
				"clientInfo":   map[string]any{"name": "block", "version": "1"},
				"capabilities": map[string]any{"experimentalApi": true},
			},
		}); err != nil {
			done <- result{err: err}
			return
		}
		initRes, err := waitResponse(1)
		if err != nil {
			done <- result{err: err}
			return
		}
		if err := sendRPC(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
			done <- result{err: err}
			return
		}

		if err := sendRPC(map[string]any{
			"id":     2,
			"method": "skills/list",
			"params": map[string]any{"cwds": []string{dir}, "forceReload": true},
		}); err != nil {
			done <- result{err: err}
			return
		}
		skillsRes, err := waitResponse(2)
		if err != nil {
			// Fallback for older Codex builds that do not accept `forceReload`.
			if err2 := sendRPC(map[string]any{
				"id":     3,
				"method": "skills/list",
				"params": map[string]any{"cwds": []string{dir}},
			}); err2 != nil {
				done <- result{err: err}
				return
			}
			skillsRes, err = waitResponse(3)
			if err != nil {
				done <- result{err: err}
				return
			}
		}

		cmds := parseCodexSkillsList(skillsRes)
		codexHome, _ := initRes["codexHome"].(string)
		if strings.TrimSpace(codexHome) == "" {
			codexHome = userCodexHome()
		}
		if prompts := scanCodexCustomPrompts(codexHome); len(prompts) > 0 {
			cmds = normalizeBackendCommands(append(cmds, prompts...))
		}
		done <- result{cmds: cmds}
	}()

	select {
	case res := <-done:
		return res.cmds, res.err
	case <-ctx.Done():
		return nil, errors.New("Codex command discovery timed out")
	}
}

// parsePiGetCommandsResponse parses the `data.commands` array from Pi RPC `get_commands`.
func parsePiGetCommandsResponse(data map[string]any) []BackendCommand {
	if data == nil {
		return nil
	}
	rawCmds, _ := data["commands"].([]any)
	cmds := make([]BackendCommand, 0, len(rawCmds))
	for _, entry := range rawCmds {
		m, _ := entry.(map[string]any)
		if m == nil {
			continue
		}
		name, _ := m["name"].(string)
		desc, _ := m["description"].(string)
		src, _ := m["source"].(string)
		cmds = append(cmds, BackendCommand{
			Name:        name,
			Description: desc,
			Source:      src,
		})
	}
	return normalizeBackendCommands(cmds)
}

func discoverPiCommands(parent context.Context, workDir string) ([]BackendCommand, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	dir, cleanup, err := resolveDiscoveryWorkDir(workDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	cmd := cliCommand(ctx, "pi", "--mode", "rpc", "--no-session")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	req := `{"id":"block_commands","type":"get_commands"}` + "\n"
	if _, err := io.WriteString(stdin, req); err != nil {
		return nil, err
	}

	type result struct {
		cmds []BackendCommand
		err  error
	}
	done := make(chan result, 1)
	go func() {
		scanner := newLineReader(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var frame map[string]any
			if json.Unmarshal([]byte(line), &frame) != nil {
				continue
			}
			if typ, _ := frame["type"].(string); typ != "response" {
				continue
			}
			if id, _ := frame["id"].(string); id != "block_commands" {
				continue
			}
			if okVal, hasOK := frame["success"].(bool); hasOK && !okVal {
				errMsg, _ := frame["error"].(string)
				if errMsg == "" {
					errMsg = "Pi get_commands failed"
				}
				done <- result{err: errors.New(errMsg)}
				return
			}
			data, _ := frame["data"].(map[string]any)
			done <- result{cmds: parsePiGetCommandsResponse(data)}
			return
		}
		if err := scanner.Err(); err != nil {
			done <- result{err: err}
			return
		}
		done <- result{err: errors.New("Pi exited before returning commands")}
	}()

	select {
	case res := <-done:
		return res.cmds, res.err
	case <-ctx.Done():
		return nil, errors.New("Pi command discovery timed out")
	}
}

var dshSkillNameRE = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func userDshAgentsHome() string {
	if v := strings.TrimSpace(platformLookupEnv("DSH_AGENTS_HOME")); v != "" {
		return expandHomePath(v)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".agents")
}

// discoverDshCommands dynamically scans the exact filesystem skill roots that
// `@deepseek-ai/dsh-skill-filesystem` loads and `@deepseek-ai/dsh-tool-skill`
// invokes via `/<skill-name>` gestures.
func discoverDshCommands(workDir string) []BackendCommand {
	var roots []string
	if wd := strings.TrimSpace(workDir); wd != "" {
		roots = append(roots,
			filepath.Join(wd, ".dsh", "skills"),
			filepath.Join(wd, ".agents", "skills"),
		)
	}
	if dshHome := userDshHome(); dshHome != "" {
		roots = append(roots, filepath.Join(dshHome, "skills"))
	}
	if agentsHome := userDshAgentsHome(); agentsHome != "" {
		roots = append(roots, filepath.Join(agentsHome, "skills"))
	}
	return scanDshSkillRoots(roots)
}

func scanDshSkillRoots(roots []string) []BackendCommand {
	var cmds []BackendCommand
	seenRoots := make(map[string]bool, len(roots))
	for _, root := range roots {
		clean := filepath.Clean(root)
		if clean == "" || seenRoots[clean] {
			continue
		}
		seenRoots[clean] = true
		entries, err := os.ReadDir(clean)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			entryName := ent.Name()
			if strings.HasPrefix(entryName, ".") {
				continue
			}
			full := filepath.Join(clean, entryName)
			info, err := os.Stat(full) // follows symlinks like dsh-skill-filesystem
			if err != nil {
				continue
			}
			var skillPath string
			if info.IsDir() {
				candidate := filepath.Join(full, "SKILL.md")
				if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
					skillPath = candidate
				}
			} else if strings.EqualFold(filepath.Ext(entryName), ".md") {
				skillPath = full
			}
			if skillPath == "" {
				continue
			}
			raw, err := os.ReadFile(skillPath)
			if err != nil {
				continue
			}
			meta := parseCommandFrontmatter(string(raw))
			if meta.userInvocableFalse {
				continue
			}
			if meta.name == "" || meta.description == "" || !dshSkillNameRE.MatchString(meta.name) {
				continue
			}
			cmds = append(cmds, BackendCommand{
				Name:        meta.name,
				Description: meta.description,
				InputHint:   meta.argumentHint,
				Source:      "skill",
			})
		}
	}
	return normalizeBackendCommands(cmds)
}

type commandFrontmatter struct {
	name               string
	description        string
	argumentHint       string
	userInvocableFalse bool
}

func parseCommandFrontmatter(body string) commandFrontmatter {
	var out commandFrontmatter
	out.name, out.description = parseSkillFrontmatter(body)

	normalized := strings.TrimPrefix(body, "\uFEFF")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start >= len(lines) || strings.TrimSpace(lines[start]) != "---" {
		return out
	}
	for i := start + 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "---" || t == "..." {
			break
		}
		key, val, ok := strings.Cut(t, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		switch key {
		case "argument-hint", "argument_hint":
			if val != "" {
				out.argumentHint = val
			}
		case "user-invocable", "user_invocable":
			if strings.EqualFold(val, "false") {
				out.userInvocableFalse = true
			}
		}
	}
	return out
}

func firstPromptSummaryLine(body string) string {
	normalized := strings.TrimPrefix(body, "\uFEFF")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i < len(lines) && strings.TrimSpace(lines[i]) == "---" {
		i++
		for i < len(lines) {
			t := strings.TrimSpace(lines[i])
			i++
			if t == "---" || t == "..." {
				break
			}
		}
	}
	for ; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		t = strings.TrimSpace(strings.TrimLeft(t, "#"))
		if t != "" {
			return t
		}
	}
	return ""
}
