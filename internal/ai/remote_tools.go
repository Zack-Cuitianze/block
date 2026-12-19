package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"block/internal/theme"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Only the built-in chat owns these sessions. The local-agent bridge has its own tool set.
type turnRemote struct {
	server remoteServer
	conn   *remoteConnection
}

func (t *assistantTurn) remoteDefinitions() []any {
	if len(t.remotes) == 0 {
		return nil
	}
	var names []string
	for i, r := range t.remotes {
		names = append(names, fmt.Sprintf("%d=%s", i+1, r.server.Name))
	}
	server := map[string]any{"type": "integer", "minimum": 1, "maximum": len(names), "description": "Server number: " + strings.Join(names, ", ")}
	def := func(name, desc string, props map[string]any, required ...string) any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": desc, "parameters": schema}}
	}
	return []any{
		def("searchMCPTools", "Find available external tools by name or description. Omit query to browse. Follow nextOffset for more schemas. Use the returned server number and exact tool name with callMCPTool.", map[string]any{"server": server, "query": map[string]any{"type": "string"}, "offset": map[string]any{"type": "integer", "minimum": 0}}),
		def("callMCPTool", "Run an external tool found by searchMCPTools. Pass an object matching its inputSchema.", map[string]any{"server": server, "name": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object", "additionalProperties": true}}, "server", "name", "arguments"),
	}
}

func (c *Controller) remoteEnabled(server remoteServer) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.providerCfg.Enabled && slices.ContainsFunc(c.builtinOpts.Servers, func(item remoteServer) bool { return item.ID == server.ID && item.Enabled })
}

func (c *Controller) remoteResult(s remoteServer, conn *remoteConnection, err error) {
	c.mu.Lock()
	if i := slices.IndexFunc(c.builtinOpts.Servers, func(item remoteServer) bool { return item.ID == s.ID && item.Enabled }); i >= 0 {
		if c.remoteErrors == nil {
			c.remoteErrors = make(map[string]error)
		}
		c.remoteErrors[s.ID] = err
		if errors.Is(err, errMCPAuth) {
			c.remoteAuthNeeded = s.ID
		} else if c.remoteAuthNeeded == s.ID {
			c.remoteAuthNeeded = ""
		}
		if err == nil && conn != nil {
			c.builtinOpts.Servers[i].Count = len(conn.tools)
		}
	}
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) remoteConnect(ctx context.Context, r *turnRemote) (*remoteConnection, error) {
	if !c.remoteEnabled(r.server) {
		return nil, errors.New(theme.Tr("MCP 服务器配置已更改，请重新发送。", "MCP server configuration changed. Start a new turn."))
	}
	if r.conn != nil {
		return r.conn, nil
	}
	headers, err := r.server.headers(ctx)
	if err == nil {
		r.conn, err = connectRemote(ctx, r.server.URL, headers)
	}
	if r.conn != nil {
		session := r.conn.session
		context.AfterFunc(ctx, func() { session.Close() })
	}
	if ctx.Err() == nil {
		c.remoteResult(r.server, r.conn, err)
	}
	return r.conn, err
}

type remoteToolArguments struct {
	Server, Offset int
	Query, Name    string
	Arguments      json.RawMessage
}

// Discover on demand instead of adding hundreds of definitions to every API request.
// Tool calls in one turn are serialized by handleBuiltinToolCalls.
func (c *Controller) executeRemote(turn *assistantTurn, name string, input toolArguments) string {
	fail := func(message string) string { return marshalJSON(map[string]any{"error": message}) }
	a := input.remote
	if input.invalid || a == nil || a.Server < 0 || a.Server > len(turn.remotes) || a.Offset < 0 || len(turn.remotes) == 0 {
		return fail("Invalid MCP parameters or unavailable server")
	}
	if name == "callMCPTool" {
		if a.Server == 0 || a.Name == "" {
			return fail("Use searchMCPTools to find the server and tool name")
		}
		if len(a.Arguments) == 0 {
			a.Arguments = json.RawMessage(`{}`)
		}
		if a.Arguments[0] != '{' {
			return fail("arguments must be an object")
		}
		r := &turn.remotes[a.Server-1]
		conn, err := c.remoteConnect(turn.ctx, r)
		if err != nil {
			return fail(remoteMessage(err))
		}
		if !slices.ContainsFunc(conn.tools, func(t *mcp.Tool) bool { return t.Name == a.Name }) {
			return fail("Unknown MCP tool. Use searchMCPTools.")
		}
		if !c.remoteEnabled(r.server) {
			return fail("MCP server disabled or changed")
		}
		result, err := conn.session.CallTool(turn.ctx, &mcp.CallToolParams{Name: a.Name, Arguments: a.Arguments})
		if err != nil {
			err = conn.transport.failure(err)
			if turn.ctx.Err() == nil {
				c.remoteResult(r.server, conn, err)
			}
			return fail(remoteMessage(err))
		}
		c.remoteResult(r.server, conn, nil)
		return marshalJSON(result)
	}
	query := strings.ToLower(strings.TrimSpace(a.Query))
	matches := make([]any, 0)
	var failures []string
	for i := range turn.remotes {
		if a.Server != 0 && a.Server != i+1 {
			continue
		}
		r := &turn.remotes[i]
		conn, err := c.remoteConnect(turn.ctx, r)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%d: %s", i+1, remoteMessage(err)))
			continue
		}
		for _, tool := range conn.tools {
			if query != "" && !strings.Contains(strings.ToLower(conn.name+" "+tool.Name+" "+tool.Description), query) {
				continue
			}
			matches = append(matches, map[string]any{"server": i + 1, "name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema})
		}
	}
	start := min(a.Offset, len(matches))
	end := min(start+10, len(matches))
	out := map[string]any{"total": len(matches), "tools": matches[start:end]}
	if end < len(matches) {
		out["nextOffset"] = end
	}
	if len(failures) > 0 {
		out["errors"] = failures
	}
	return marshalJSON(out)
}
