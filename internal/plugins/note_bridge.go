package plugins

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"block/internal/files"
)

// Desktop sessions share the lease. A headless call must own it exclusively
// before reading state or touching notes. The OS releases it on process exit.
func noteLease(dir string, desktop bool) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "note-access.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		err = lockNotes(f, desktop)
		if err == nil {
			return f, nil
		}
		if !desktop || time.Now().After(deadline) {
			f.Close()
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func DesktopNoteLease(dir string) (*os.File, error) { return noteLease(dir, true) }

func (s *Supervisor) noteCapabilities() string {
	mode := "desktop"
	if s.cfg.ApplyNoteWrite == nil {
		mode = "offline"
	}
	names := []string{}
	for _, d := range mcpNoteToolDefinitions() {
		name := d["name"].(string)
		if name != "open_note" || mode == "desktop" {
			names = append(names, name)
		}
	}
	return marshalPrettyJSON(map[string]any{
		"version": s.HostVersion(), "mode": mode, "tools": names,
		"max_note_bytes":            nil,
		"max_http_request_bytes":    mcpMaxRequestBytes,
		"multipart_write":           mode == "desktop",
		"pagination_cursors":        s.notePages != nil,
		"full_write_hash_threshold": fullWriteHashThreshold,
		"revision":                  "sha256", "read_source": "saved Markdown", "offset_unit": "UTF-8 bytes",
		"mindmap": "mindmap fence, # root, two-space nested bullets; preserve @sheet @map @pos",
		"writes":  "revision guarded, Markdown preflight and readback",
	})
}

func noteCall(name string, args json.RawMessage, version string, pages *notePaging) (string, bool) {
	known := false
	for _, d := range mcpNoteToolDefinitions() {
		if d["name"] == name {
			known = true
			break
		}
	}
	if !known {
		return "unknown note tool", true
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !utf8.Valid(args) || !json.Valid(args) {
		return "invalid UTF-8 JSON arguments", true
	}
	dir := files.AppDataDir()
	lease, leaseErr := noteLease(dir, false)
	if lease != nil {
		defer lease.Close()
	}
	var info mcpServerFilePayload
	data, err := os.ReadFile(DefaultMCPServerInfoFilePath())
	if err == nil {
		if json.Unmarshal(data, &info) != nil {
			return "invalid Block discovery file", true
		}
		if info.Running && !desktopGone(info.PID) {
			if name == "write_note" && len(args) > mcpMaxRequestBytes/8 {
				return forwardLargeNote(info, args)
			}
			return forwardNote(info, name, args)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err.Error(), true
	}
	if leaseErr != nil {
		return "Block is busy or starting; retry after it is ready", true
	}
	if name == "open_note" {
		return "open_note requires a running desktop", true
	}
	// A headless read must never repair or rename a damaged desktop state.
	var st struct {
		Folder    string   `json:"folder"`
		Notebooks []string `json:"notebooks"`
	}
	if name != "block_capabilities" {
		raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
		if err != nil || json.Unmarshal(raw, &st) != nil {
			return "cannot read Block notebook registry", true
		}
		for _, path := range append(st.Notebooks, st.Folder) {
			if path != "" && !filepath.IsAbs(path) {
				return "invalid notebook registry path", true
			}
		}
	}
	// No store, plugin execution, or background workers for offline access.
	s := &Supervisor{notePages: pages, cfg: SupervisorConfig{AppDataDir: dir, HostVersion: version, GetNotebookRoot: func() string { return st.Folder }, GetNotebooks: func() []string { return st.Notebooks }}}
	result, failed, _ := s.callPluginTool(name, args, PluginToolCallOptions{})
	return result, failed
}

func forwardNote(info mcpServerFilePayload, name string, args json.RawMessage) (string, bool) {
	u, err := url.Parse(info.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "/mcp" || u.RawQuery != "" || u.Fragment != "" || !isValidMCPToken(info.Token) {
		return "invalid Block endpoint", true
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	if err != nil || len(body) > mcpMaxRequestBytes {
		return "request too large or invalid", true
	}
	req, err := http.NewRequest("POST", info.URL, bytes.NewReader(body))
	if err != nil {
		return "invalid Block endpoint", true
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	client := http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "desktop unavailable; verify state before retrying", true
	}
	defer resp.Body.Close()
	var rpc struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
		Error *mcpRPCError
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&rpc) != nil {
		return "desktop response incomplete; read back before retrying", true
	}
	if rpc.Error != nil {
		return rpc.Error.Message, true
	}
	if len(rpc.Result.Content) != 1 {
		return "invalid desktop response", true
	}
	return rpc.Result.Content[0].Text, rpc.Result.IsError
}

// RunNoteBridge supports a one-shot JSON call and a persistent stdio MCP
// session. Resolve the desktop again per request, including after a restart.
func RunNoteBridge(name, version string, in io.Reader, out io.Writer) error {
	if name != "stdio" {
		raw, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		result, failed := noteCall(name, bytes.TrimSpace(raw), version, nil)
		if failed {
			return errors.New(result)
		}
		_, err = fmt.Fprintln(out, result)
		return err
	}
	// Reuse only read indexes across offline calls. Acquire the lease,
	// rediscover the desktop and re-read the notebook registry each time.
	pages := &notePaging{}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64<<10), math.MaxInt)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		var r mcpRPCRequest
		var response mcpRPCResponse
		response.JSONRPC = "2.0"
		if !utf8.Valid(scanner.Bytes()) || json.Unmarshal(scanner.Bytes(), &r) != nil {
			response.ID = json.RawMessage("null")
			response.Error = &mcpRPCError{-32700, "invalid JSON"}
		} else if isRPCNotification(r) {
			continue
		} else {
			response.ID = r.ID
			switch r.Method {
			case "initialize":
				response.Result = map[string]any{"protocolVersion": mcpProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "to-block", "version": version}}
			case "ping":
				response.Result = map[string]any{}
			case "tools/list":
				response.Result = map[string]any{"tools": mcpNoteToolDefinitions()}
			case "tools/call":
				var p struct {
					Name      string
					Arguments json.RawMessage
				}
				if json.Unmarshal(r.Params, &p) != nil {
					response.Error = &mcpRPCError{-32602, "invalid tool arguments"}
					break
				}
				text, failed := noteCall(p.Name, p.Arguments, version, pages)
				response.Result = map[string]any{"isError": failed, "content": []map[string]string{{"type": "text", "text": text}}}
			default:
				response.Error = &mcpRPCError{-32601, "unknown method"}
			}
		}
		if err := enc.Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}
