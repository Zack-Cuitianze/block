package ai

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"block/internal/systemintegration"
	"block/internal/theme"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/http/httpguts"
)

const (
	builtinOptionsFile = "ai-builtin.json"
	mcpService         = "Block.MCP.Headers"
)

type builtinOptions struct {
	SendPrompt bool           `json:"sendPrompt"`
	Prompt     string         `json:"prompt"`
	Servers    []remoteServer `json:"servers,omitempty"`
}

// A replacement gets a new ID. A failed edit cannot overwrite working credentials.
type remoteServer struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Name       string `json:"name"`
	Count      int    `json:"count"`
	Enabled    bool   `json:"enabled"`
	HasHeaders bool   `json:"hasHeaders,omitempty"`
}

type remoteHeader struct {
	Name, Value string
	Visible     bool `json:"-"`
}

func remoteEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New(theme.Tr("请输入完整的 HTTP 或 HTTPS 服务器地址。", "Enter a full HTTP or HTTPS server URL."))
	}
	return u, nil
}

func remoteHeaders(rows []remoteHeader) (http.Header, error) {
	h := make(http.Header)
	for _, row := range rows {
		key, val := strings.TrimSpace(row.Name), strings.TrimSpace(row.Value)
		if val == "" && (key == "" || strings.EqualFold(key, "Authorization")) {
			continue
		}
		if !httpguts.ValidHeaderFieldName(key) || val == "" || !httpguts.ValidHeaderFieldValue(val) {
			return nil, errors.New(theme.Tr("请检查请求头名称和值。", "Check the header names and values."))
		}
		switch http.CanonicalHeaderKey(key) {
		case "Host", "Content-Length", "Content-Type", "Accept", "Connection", "Transfer-Encoding", "Upgrade", "Trailer", "Mcp-Session-Id", "Mcp-Protocol-Version", "Proxy-Authorization":
			return nil, errors.New(theme.Tr("该请求头由连接自动管理。", "This header is managed by the connection."))
		}
		h.Add(key, val)
	}
	return h, nil
}

var errMCPKeychain = errors.New("MCP keychain unavailable")
var errMCPAuth = errors.New("MCP authorization failed")

// Bind credentials to this exact endpoint, including its path, even if the JSON file is edited.
func (s remoteServer) secret(ctx context.Context, op, value string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(s.ID+"\x00"+s.URL)))
	v, err := systemintegration.Secret(ctx, "host.secrets."+op, mcpService, key, value)
	if err != nil {
		return "", errMCPKeychain
	}
	return v, nil
}

func (s remoteServer) headers(ctx context.Context) ([]remoteHeader, error) {
	if !s.HasHeaders {
		return nil, nil
	}
	v, err := s.secret(ctx, "get", "")
	var rows []remoteHeader
	if err != nil || json.Unmarshal([]byte(v), &rows) != nil || len(rows) == 0 {
		return nil, errMCPKeychain
	}
	return rows, nil
}

type remoteTransport struct {
	headers http.Header
	denied  atomic.Bool
}

func (r *remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for key, values := range r.headers {
		req.Header[key] = slices.Clone(values)
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if res != nil && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
		r.denied.Store(true)
	}
	return res, err
}

// Never forward server responses, connection errors or request headers into diagnostics.
func (r *remoteTransport) failure(err error) error {
	if r.denied.Load() {
		return errMCPAuth
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New(theme.Tr("连接超时，请检查 MCP 服务器。", "MCP server timed out."))
	}
	return errors.New(theme.Tr("MCP 请求失败，请检查服务器地址和连接。", "MCP request failed. Check the URL and connection."))
}

func remoteMessage(err error) string {
	switch {
	case errors.Is(err, errMCPAuth):
		return theme.Tr("服务器拒绝访问（401 / 403），请检查请求头。", "Access denied (401 / 403). Check request headers.")
	case errors.Is(err, errMCPKeychain):
		return theme.Tr("无法访问系统钥匙串，请检查系统权限。", "Cannot access the system keychain. Check system permissions.")
	default:
		return err.Error()
	}
}

type remoteConnection struct {
	session   *mcp.ClientSession
	transport *remoteTransport
	tools     []*mcp.Tool
	name      string
}

func connectRemote(ctx context.Context, endpoint string, rows []remoteHeader) (*remoteConnection, error) {
	u, err := remoteEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	headers, err := remoteHeaders(rows)
	if err != nil {
		return nil, err
	}
	rt := &remoteTransport{headers: headers}
	client := mcp.NewClient(&mcp.Implementation{Name: "Block", Version: "1"}, &mcp.ClientOptions{Logger: slog.New(slog.DiscardHandler), Capabilities: &mcp.ClientCapabilities{}})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: u.String(), DisableStandaloneSSE: true, MaxRetries: -1, HTTPClient: &http.Client{Transport: rt, Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil)
	if err != nil {
		return nil, rt.failure(err)
	}
	conn := &remoteConnection{session: session, transport: rt, name: u.Hostname()}
	if info := session.InitializeResult().ServerInfo; info != nil && strings.TrimSpace(info.Name) != "" {
		conn.name = strings.TrimSpace(info.Name)
	}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil || tool == nil || tool.Name == "" || ctx.Err() != nil {
			session.Close()
			return nil, rt.failure(err)
		}
		conn.tools = append(conn.tools, tool)
	}
	return conn, nil
}

// Only the non-secret connection metadata is written to ai-builtin.json.
func prepareRemote(endpoint string, rows []remoteHeader) (remoteServer, error) {
	s := remoteServer{ID: rand.Text(), Enabled: true}
	u, err := remoteEndpoint(endpoint)
	if err != nil {
		return s, err
	}
	s.URL = u.String()
	rows = slices.DeleteFunc(slices.Clone(rows), func(h remoteHeader) bool {
		return strings.TrimSpace(h.Value) == "" && (strings.TrimSpace(h.Name) == "" || strings.EqualFold(strings.TrimSpace(h.Name), "Authorization"))
	})
	conn, err := connectRemote(context.Background(), s.URL, rows)
	if err != nil {
		return s, err
	}
	defer conn.session.Close()
	s.Name, s.Count = conn.name, len(conn.tools)
	if len(rows) > 0 {
		data, err := json.Marshal(rows)
		if err != nil {
			return s, errMCPKeychain
		}
		if _, err = s.secret(context.Background(), "set", string(data)); err != nil {
			return s, err
		}
		s.HasHeaders = true
	}
	return s, nil
}
