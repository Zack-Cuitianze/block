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
	"strconv"
	"strings"
	"time"

	"block/internal/model"
	"block/internal/theme"
)

// acpAgent describes a CLI that speaks the Agent Client Protocol over stdio.
type acpAgent struct {
	args       []string
	authMethod string // authenticate before session/new when set
	canIsolate bool   // can run with Block's note tools only
}

var acpAgents = map[model.BackendKind]acpAgent{
	model.BackendCursor:    {args: []string{"acp"}, authMethod: "cursor_login", canIsolate: true},
	model.BackendCopilot:   {args: []string{"--acp"}, canIsolate: true},
	model.BackendOpenCode:  {args: []string{"acp"}, canIsolate: true},
	model.BackendCodeBuddy: {args: []string{"--acp"}, canIsolate: true},
	// Kimi reads files without asking, and Qwen starts side requests with write tools.
	model.BackendKimi: {args: []string{"acp"}},
	model.BackendQwen: {args: []string{"--acp"}},
}

func isACPAgent(kind model.BackendKind) bool {
	_, ok := acpAgents[kind]
	return ok
}

// usesMCPBridge reports whether kind reaches notes through Block's per-turn MCP server.
func usesMCPBridge(kind model.BackendKind) bool {
	return kind == model.BackendClaude || kind == model.BackendCodex || kind == model.BackendAgy || isACPAgent(kind)
}

func blockMCPToolNames(webSearch, pluginMode bool) []string {
	names := []string{"loadSkill", "listPages", "searchNotes", "readPage", "executeBatchPlan"}
	if webSearch {
		names = append(names, "webSearch", "webFetch")
	}
	if pluginMode {
		names = append(names, pluginMCPToolNames...)
	}
	return names
}

// acpLaunch returns the arguments and extra environment for one turn. dir is the
// per-turn temp directory, which is also the working directory when isolated.
func acpLaunch(kind model.BackendKind, dir string, nativeTools, webSearch, pluginMode bool) (args, env []string, err error) {
	agent := acpAgents[kind]
	args = append(args, agent.args...)
	if kind == model.BackendCodeBuddy {
		// Deferred loading hides MCP tools behind a tool that isolated mode denies.
		env = append(env, "CODEBUDDY_DEFER_TOOL_LOADING=false")
	}
	if nativeTools {
		return args, env, nil
	}
	if !agent.canIsolate {
		return nil, nil, fmt.Errorf(theme.Tr("%s 无法在受限模式下运行，请切换 Agent。",
			"%s cannot run in restricted mode; switch agents."), kind.DisplayName())
	}
	tools := blockMCPToolNames(webSearch, pluginMode)
	withPrefix := func(prefix string) string {
		names := make([]string, len(tools))
		for i, name := range tools {
			names[i] = prefix + name
		}
		return strings.Join(names, ",")
	}
	switch kind {
	case model.BackendCursor:
		cfg, _ := json.Marshal(map[string]any{"permissions": map[string]any{
			"allow": []string{"Mcp(block:*)"},
			"deny":  []string{"Shell(*)", "Read(**)", "Write(**)", "WebFetch(*)"},
		}})
		if err := os.MkdirAll(filepath.Join(dir, ".cursor"), 0o700); err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, ".cursor", "cli.json"), cfg, 0o600); err != nil {
			return nil, nil, err
		}
	case model.BackendCopilot:
		args = append(args, "--disable-builtin-mcps", "--no-custom-instructions",
			"--available-tools="+withPrefix("block-"), "--allow-tool=block")
	case model.BackendOpenCode:
		// Agent rules come after the user's global rules, so those cannot reopen a denied tool.
		cfg, _ := json.Marshal(map[string]any{
			"default_agent": "block",
			"agent": map[string]any{"block": map[string]any{
				"mode": "primary",
				// OpenCode applies the last match; "*" sorts before "block_*" in the encoded map.
				"permission": map[string]string{"*": "deny", "block_*": "allow"},
			}},
		})
		env = append(env, "OPENCODE_CONFIG_CONTENT="+string(cfg))
	case model.BackendCodeBuddy:
		names := withPrefix("mcp__block__")
		args = append(args, "--tools", names, "--setting-sources", "", "--permission-mode", "dontAsk", "--allowedTools", names)
		env = append(env, "CODEBUDDY_DISABLE_AUTO_MEMORY=1")
	}
	return args, env, nil
}

func acpSignInMessage(kind model.BackendKind) string {
	_, login := AgentDriverGuide(kind)
	return fmt.Sprintf(theme.Tr("请先在终端运行 %s 完成登录", "Run %s in a terminal to sign in first"), login)
}

// acpConn is one JSON-RPC conversation with an ACP agent.
type acpConn struct {
	kind      model.BackendKind
	ctx       context.Context
	scanner   *lineReader
	out       *json.Encoder
	nextID    int
	onUpdate  func(frame map[string]any)
	onRequest func(frame map[string]any) map[string]any // nil result means unsupported
}

func (a *acpConn) call(method string, params map[string]any) (map[string]any, error) {
	a.nextID++
	id := a.nextID
	if err := a.out.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for a.ctx.Err() == nil && a.scanner.Scan() {
		var frame map[string]any
		dec := json.NewDecoder(bytes.NewReader(a.scanner.Bytes()))
		dec.UseNumber()
		if dec.Decode(&frame) != nil {
			continue
		}
		if frame["method"] != nil {
			if frame["id"] == nil {
				if a.onUpdate != nil {
					a.onUpdate(frame)
				}
				continue
			}
			reply := map[string]any{"jsonrpc": "2.0", "id": frame["id"]}
			var result map[string]any
			if a.onRequest != nil {
				result = a.onRequest(frame)
			}
			if result != nil {
				reply["result"] = result
			} else {
				reply["error"] = map[string]any{"code": -32601, "message": "Unsupported ACP request"}
			}
			if err := a.out.Encode(reply); err != nil {
				return nil, err
			}
			continue
		}
		if !rpcIDMatches(frame["id"], strconv.Itoa(id)) {
			continue
		}
		if frame["error"] != nil {
			msg := rpcErrorMessage(frame["error"])
			if low := strings.ToLower(msg); strings.Contains(low, "authentication required") || strings.Contains(low, "not logged in") {
				msg = acpSignInMessage(a.kind)
			}
			if msg == "" {
				msg = method
			}
			return nil, fmt.Errorf("%s: %s", a.kind.DisplayName(), msg)
		}
		result, _ := frame["result"].(map[string]any)
		return result, nil
	}
	if err := a.ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.scanner.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%s %s", a.kind.DisplayName(), theme.Tr("进程意外退出", "process exited unexpectedly"))
}

// open initializes the agent and starts a session.
func (a *acpConn) open(dir string, mcpServers []map[string]any) (init, session map[string]any, sessionID string, err error) {
	init, err = a.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	if err != nil {
		return nil, nil, "", err
	}
	if method := acpAgents[a.kind].authMethod; method != "" {
		if _, err = a.call("authenticate", map[string]any{"methodId": method}); err != nil {
			return nil, nil, "", err
		}
	}
	session, err = a.call("session/new", map[string]any{"cwd": dir, "mcpServers": mcpServers})
	if err != nil {
		return nil, nil, "", err
	}
	sessionID, _ = session["sessionId"].(string)
	if sessionID == "" {
		return nil, nil, "", fmt.Errorf("%s %s", a.kind.DisplayName(), theme.Tr("未返回会话 ID", "did not return a session ID"))
	}
	return init, session, sessionID, nil
}

type acpConfigOption struct {
	id      string
	current string
	choices []ModelOption
}

func acpFindConfigOption(session map[string]any, category string) (acpConfigOption, bool) {
	list, _ := session["configOptions"].([]any)
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		id, _ := m["id"].(string)
		cat, _ := m["category"].(string)
		if id == "" || (cat != category && id != category) {
			continue
		}
		opt := acpConfigOption{id: id}
		opt.current, _ = m["currentValue"].(string)
		var collect func(items []any, group string)
		collect = func(items []any, group string) {
			for _, rawItem := range items {
				item, _ := rawItem.(map[string]any)
				name, _ := item["name"].(string)
				if nested, ok := item["options"].([]any); ok {
					collect(nested, name)
					continue
				}
				value, _ := item["value"].(string)
				if value == "" {
					continue
				}
				if name == "" {
					name = value
				}
				opt.choices = append(opt.choices, ModelOption{Value: value, Label: name, Group: group})
			}
		}
		items, _ := m["options"].([]any)
		collect(items, "")
		return opt, true
	}
	return acpConfigOption{}, false
}

// acpModels returns the model choices and, when models are a config option, its ID.
func acpModels(session map[string]any) (opts []ModelOption, current, configID string) {
	if opt, ok := acpFindConfigOption(session, "model"); ok {
		return opt.choices, opt.current, opt.id
	}
	models, _ := session["models"].(map[string]any)
	current, _ = models["currentModelId"].(string)
	list, _ := models["availableModels"].([]any)
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		id, _ := m["modelId"].(string)
		if id == "" {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			name = id
		}
		opts = append(opts, ModelOption{Value: id, Label: name})
	}
	return opts, current, ""
}

func listACPModels(parent context.Context, kind model.BackendKind) ([]ModelOption, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "block-ai-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	cmd := cliCommand(ctx, string(kind), acpAgents[kind].args...)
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
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stopClosing := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer func() {
		stopClosing()
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	conn := &acpConn{kind: kind, ctx: ctx, scanner: newLineReader(stdout), out: json.NewEncoder(stdin)}
	init, session, sessionID, err := conn.open(dir, []map[string]any{})
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New(kind.DisplayName() + " model list timed out")
		}
		return nil, err
	}
	// Discovery must not leave an empty entry in the user's session history.
	caps, _ := init["agentCapabilities"].(map[string]any)
	sessionCaps, _ := caps["sessionCapabilities"].(map[string]any)
	for _, action := range []string{"delete", "close"} {
		if _, ok := sessionCaps[action]; ok {
			closeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			conn.ctx = closeCtx
			stopRead := context.AfterFunc(closeCtx, func() { _ = stdout.Close() })
			_, _ = conn.call("session/"+action, map[string]any{"sessionId": sessionID})
			stopRead()
			stop()
			break
		}
	}
	opts, current, _ := acpModels(session)
	// The first choice is the default, so it has to be the one the user's CLI uses.
	for i, opt := range opts {
		if opt.Value == current {
			copy(opts[1:i+1], opts[:i])
			opts[0] = opt
			break
		}
	}
	return opts, nil
}

func acpBlockTool(label string) bool {
	if strings.Contains(label, "(block MCP Server)") { // Qwen
		return true
	}
	for _, prefix := range []string{"mcp__block__", "block: ", "block-", "block_"} {
		if name, ok := strings.CutPrefix(label, prefix); ok {
			label = name
			break
		}
	}
	// Cursor titles approval requests "block-readPage: readPage".
	label, _, _ = strings.Cut(label, ":")
	_, ok := trimBlockMCPToolPrefix(label)
	return ok
}

func (c *Controller) streamACP(turn *assistantTurn, kind model.BackendKind, scanner *lineReader, stdin io.Writer, dir, prompt, modelName string, bridge *mcpBridgeServer) error {
	titles := make(map[string]string)
	conn := &acpConn{kind: kind, ctx: turn.ctx, scanner: scanner, out: json.NewEncoder(stdin)}
	conn.onRequest = func(frame map[string]any) map[string]any {
		if frame["method"] != "session/request_permission" {
			return nil
		}
		// Isolated agents get Block's tools preapproved, so anything they ask for is outside the policy.
		want := []string{"reject_once", "reject_always"}
		if turn.nativeTools {
			want = []string{"allow_once", "allow_always"}
		}
		params, _ := frame["params"].(map[string]any)
		options, _ := params["options"].([]any)
		for _, kindWanted := range want {
			for _, raw := range options {
				opt, _ := raw.(map[string]any)
				id, _ := opt["optionId"].(string)
				if opt["kind"] == kindWanted && id != "" {
					return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": id}}
				}
			}
		}
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}
	prompting := false
	conn.onUpdate = func(frame map[string]any) {
		if frame["method"] != "session/update" {
			return
		}
		params, _ := frame["params"].(map[string]any)
		upd, _ := params["update"].(map[string]any)
		if upd["sessionUpdate"] == "available_commands_update" {
			c.recordLiveACPCommands(kind, dir, upd)
			return
		}
		if !prompting {
			return
		}
		switch upd["sessionUpdate"] {
		case "agent_message_chunk":
			content, _ := upd["content"].(map[string]any)
			text, _ := content["text"].(string)
			if kind == model.BackendCopilot && !turn.nativeTools && strings.HasPrefix(text, "Info: Disabled tools:") {
				return
			}
		case "tool_call", "tool_call_update":
			id, _ := upd["toolCallId"].(string)
			title, _ := upd["title"].(string)
			if title == "" {
				title = titles[id]
				upd["title"] = title
			} else if id != "" {
				titles[id] = title
			}
			// The MCP bridge already records Block tool calls; Cursor's placeholder title precedes the real one.
			if acpBlockTool(title) || title == "MCP: tool" {
				c.mu.Lock()
				if st := c.runs[turn.convID]; st != nil && st.serial == turn.serial && st.partialText.Len() > 0 {
					st.needTextBreak = true
				}
				c.mu.Unlock()
				return
			}
		}
		c.handleCLIStreamFrame(turn.convID, turn.serial, frame)
	}

	_, session, sessionID, err := conn.open(dir, []map[string]any{{
		"type": "http", "name": "block", "url": bridge.addr,
		"headers": []map[string]string{{"name": "Authorization", "value": "Bearer " + bridge.token}},
	}})
	if err != nil {
		return err
	}
	c.handleCLIStreamFrame(turn.convID, turn.serial, map[string]any{"type": "session", "id": sessionID})

	if kind == model.BackendCursor && !turn.nativeTools {
		if _, err := conn.call("session/set_mode", map[string]any{"sessionId": sessionID, "modeId": "ask"}); err != nil {
			return err
		}
	}
	_, current, modelConfig := acpModels(session)
	if modelName != "" && modelName != "default" && modelName != current {
		if modelConfig != "" {
			_, err = conn.call("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": modelConfig, "value": modelName})
		} else {
			_, err = conn.call("session/set_model", map[string]any{"sessionId": sessionID, "modelId": modelName})
		}
		if err != nil {
			return err
		}
	}
	if opt, ok := acpFindConfigOption(session, "thought_level"); ok && turn.thinking != opt.current {
		for _, choice := range opt.choices {
			if choice.Value == turn.thinking {
				// Some models reject a level; the turn still works at the agent's default.
				_, _ = conn.call("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": opt.id, "value": choice.Value})
				break
			}
		}
	}
	prompting = true
	_, err = conn.call("session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": prompt}},
	})
	return err
}

// probeACPAgent checks that the binary is the expected CLI and, where cheap, its sign-in state.
func probeACPAgent(ctx context.Context, kind model.BackendKind) BackendStatus {
	out, err := cliCommand(ctx, string(kind), "--version").Output()
	if err != nil {
		return BackendStatus{State: BackendStateError, Message: fmt.Sprintf(theme.Tr("无法检测 %s 版本", "Failed to detect %s version"), kind.DisplayName())}
	}
	ver, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if kind == model.BackendCopilot {
		// AWS Copilot installs a binary with the same name.
		rest, ok := strings.CutPrefix(ver, "GitHub Copilot CLI ")
		if !ok {
			return BackendStatus{State: BackendStateMissing}
		}
		ver = strings.TrimSuffix(strings.TrimSpace(rest), ".")
	}
	if kind != model.BackendCursor {
		return BackendStatus{State: BackendStateInstalled, Version: ver}
	}
	authCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, _ := cliCommand(authCtx, string(kind), "status", "--format", "json").Output()
	var auth struct {
		IsAuthenticated *bool `json:"isAuthenticated"`
	}
	if json.Unmarshal(raw, &auth) != nil || auth.IsAuthenticated == nil {
		return BackendStatus{State: BackendStateInstalled, Version: ver}
	}
	if !*auth.IsAuthenticated {
		return BackendStatus{State: BackendStateUnauth, Version: ver, Message: acpSignInMessage(kind)}
	}
	return BackendStatus{State: BackendStateReady, Version: ver}
}
