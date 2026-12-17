package collab

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"block/internal/theme"
)

// BackoffDurations defines exponential reconnect delays ("1s -> 2s -> 5s -> 15s", stopping after 3m).
var BackoffDurations = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
}

const (
	MaxReconnectWindow = 3 * time.Minute
	HostOfflineProbe   = 15 * time.Second
)

// QuickServerTestResult reports Plan 2 "连接并测试" 3-step live connectivity status.
type QuickServerTestResult struct {
	OK          bool                   `json:"ok"`
	HealthOK    bool                   `json:"healthOk"`
	WebClient   bool                   `json:"webClient"`
	ProtoOK     bool                   `json:"protoOk"`
	LatencyMs   int64                  `json:"latencyMs"`
	ServerProto string                 `json:"serverProto"`
	ServerMode  string                 `json:"serverMode"`
	Summary     string                 `json:"summary"`
	Steps       []DiagnosticStepResult `json:"steps"`
}

// TestServerQuick runs the 3-step Plan 2 live connectivity check:
// 1. Address / /health reachability
// 2. Protocol compatibility check
// 3. Real HTTP/WS latency probe
func TestServerQuick(ctx context.Context, serverURL string) QuickServerTestResult {
	base := NormalizeHTTPBaseURL(serverURL)
	res := QuickServerTestResult{
		Steps: []DiagnosticStepResult{
			{Step: 1, Title: theme.Tr("域名与端口连通", "Address and port"), Status: "running"},
			{Step: 2, Title: theme.Tr("协议版本兼容", "Protocol version"), Status: "pending"},
			{Step: 3, Title: theme.Tr("往返延迟测量", "Round-trip time"), Status: "pending"},
		},
	}
	if base == "" {
		res.Steps[0].Status = "error"
		res.Steps[0].Detail = theme.Tr("服务器地址不能为空", "Server address is required")
		res.Summary = theme.Tr("请输入有效服务器地址", "Enter a valid server address")
		return res
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}
	t0 := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		res.Steps[0].Status = "error"
		res.Steps[0].Detail = theme.Tr("URL 格式错误：", "Invalid URL: ") + err.Error()
		res.Summary = res.Steps[0].Detail
		return res
	}
	resp, err := httpClient.Do(req)
	d1 := time.Since(t0).Milliseconds()
	if err != nil {
		res.Steps[0].Status = "error"
		res.Steps[0].LatencyMs = d1
		res.Steps[0].Detail = friendlyNetErr(err)
		res.Steps[0].Hint = theme.Tr("请确认服务器已启动且防火墙开放了对应端口", "Check that the server is running and the firewall allows the port")
		res.Summary = theme.Tr("无法连接服务器：", "Couldn’t reach the server: ") + res.Steps[0].Detail
		return res
	}
	var h HealthResponse
	decErr := json.NewDecoder(resp.Body).Decode(&h)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || decErr != nil || h.Status != "ok" {
		res.Steps[0].Status = "error"
		res.Steps[0].LatencyMs = d1
		res.Steps[0].Detail = fmt.Sprintf(theme.Tr("/health 返回状态 %d（非正常协同节点）", "/health returned %d (not a collaboration server)"), resp.StatusCode)
		res.Summary = res.Steps[0].Detail
		return res
	}
	res.HealthOK = true
	res.ServerMode = h.Mode
	res.Steps[0].Status = "ok"
	res.Steps[0].LatencyMs = d1
	res.Steps[0].Detail = fmt.Sprintf(theme.Tr("服务正常（%s，v%s）", "Service OK (%s, v%s)"), base, h.Version)

	// Step 2: Protocol compatibility
	agreed, ok := NegotiateProtocol(ProtocolMinVersion, ProtocolMaxVersion, h.ProtocolMin, h.ProtocolMax)
	res.ServerProto = fmt.Sprintf("%s–%s", h.ProtocolMin, h.ProtocolMax)
	if !ok {
		res.Steps[1].Status = "error"
		res.Steps[1].Detail = fmt.Sprintf(theme.Tr("协议版本不匹配（服务端 %s，本地 %s–%s）", "Protocol mismatch (server %s, local %s–%s)"), res.ServerProto, ProtocolMinVersion, ProtocolMaxVersion)
		res.Steps[1].Hint = theme.Tr("请升级 Block 客户端或协同服务端", "Update Block or the collaboration server")
		res.Summary = res.Steps[1].Detail
		return res
	}
	res.ProtoOK = true
	res.Steps[1].Status = "ok"
	res.Steps[1].Detail = fmt.Sprintf(theme.Tr("协议兼容（协商版本 %s）", "Protocol compatible (using %s)"), agreed)

	// Step 3: Check the actual invitation route as well as the warm RTT. A proxy
	// may expose /health and /ws but omit the browser page or redirect it.
	t1 := time.Now()
	req2, _ := http.NewRequestWithContext(ctx, http.MethodHead, base+"/collab/", nil)
	if resp2, err := httpClient.Do(req2); err == nil {
		res.WebClient = h.WebClient && resp2.StatusCode == http.StatusOK && resp2.Header.Get("X-Block-Web-Client") == webClientVersion && resp2.Request.URL.String() == req2.URL.String()
		_ = resp2.Body.Close()
		if res.WebClient {
			// A proxy may route the invitation but block large WASM assets or
			// serve the site's HTML fallback at the same path.
			asset, _ := http.NewRequestWithContext(ctx, http.MethodHead, base+"/collab/editor.wasm", nil)
			wasm, err := httpClient.Do(asset)
			res.WebClient = err == nil && wasm.StatusCode == http.StatusOK && wasm.Request.URL.String() == asset.URL.String() &&
				wasm.Header.Get("X-Block-Web-Client") == webClientVersion && strings.HasPrefix(wasm.Header.Get("Content-Type"), "application/wasm")
			if err == nil {
				_ = wasm.Body.Close()
			}
		}
		res.LatencyMs = max(time.Since(t1).Milliseconds(), 1)
	} else {
		res.LatencyMs = max(d1, 1)
	}
	res.Steps[2].Status = "ok"
	res.Steps[2].LatencyMs = res.LatencyMs
	res.Steps[2].Detail = fmt.Sprintf(theme.Tr("往返延迟 %d ms", "Round trip %d ms"), res.LatencyMs)

	res.OK = true
	res.Summary = fmt.Sprintf(theme.Tr("连接正常，延迟 %d ms，协议 %s", "Connected, %d ms, protocol %s"), res.LatencyMs, agreed)
	return res
}

// DiagnosticTarget defines what RunDiagnostics inspects across 4 real network + E2EE + CRDT stages.
type DiagnosticTarget struct {
	ServerURL string
	RoomID    string
	Secret    string
}

// RunDiagnostics runs the 4-step diagnostic probe matching SharedDiagnostics.dc.html:
// 1. 地址解析 (URL + DNS)
// 2. 端口连通性 (TCP + /health)
// 3. 房间密钥与权限校验 (WebSocket + E2EE key derivation + auth verifier)
// 4. 协议版本与状态同步 (Protocol negotiation + HelloAck/Sync RTT)
func RunDiagnostics(ctx context.Context, target DiagnosticTarget) DiagnosticReport {
	started := time.Now()
	base := NormalizeHTTPBaseURL(target.ServerURL)
	rep := DiagnosticReport{
		StartedAt: started,
		ServerURL: base,
		RoomID:    strings.TrimSpace(target.RoomID),
		Steps: []DiagnosticStepResult{
			{Step: 1, Title: theme.Tr("地址解析", "Address lookup"), Status: "pending"},
			{Step: 2, Title: theme.Tr("端口与服务连通性", "Port and service"), Status: "pending"},
			{Step: 3, Title: theme.Tr("房间密钥与权限校验", "Room key and access"), Status: "pending"},
			{Step: 4, Title: theme.Tr("协议版本与状态同步", "Protocol and sync"), Status: "pending"},
		},
	}
	finish := func(failedStep int, summary string) DiagnosticReport {
		rep.CompletedAt = time.Now()
		rep.FailedStep = failedStep
		rep.Passed = failedStep == 0
		rep.Summary = summary
		return rep
	}

	// Step 1: Parse URL + DNS resolve
	t0 := time.Now()
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		rep.Steps[0].Status = "error"
		rep.Steps[0].Detail = theme.Tr("服务器地址格式无法解析", "The server address couldn’t be parsed")
		rep.Steps[0].Hint = theme.Tr("请检查是否包含正确的 http://、https:// 或 IP:端口", "Check that it starts with http:// or https://, or is IP:port")
		return finish(1, theme.Tr("第 1 步失败：服务器地址格式无效", "Step 1 failed: invalid server address"))
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	addrs, dnsErr := net.DefaultResolver.LookupHost(ctx, host)
	d1 := time.Since(t0).Milliseconds()
	if dnsErr != nil && net.ParseIP(host) == nil {
		rep.Steps[0].Status = "error"
		rep.Steps[0].LatencyMs = d1
		rep.Steps[0].Detail = theme.Tr("DNS 解析失败：", "DNS lookup failed: ") + dnsErr.Error()
		rep.Steps[0].Hint = theme.Tr("请确认域名拼写正确或当前设备已连接到对应局域网 / Tailscale", "Check the domain spelling, or that this device is on the right local network or Tailscale")
		return finish(1, theme.Tr("第 1 步失败：域名无法解析", "Step 1 failed: the domain couldn’t be resolved"))
	}
	resolvedIP := host
	if len(addrs) > 0 {
		resolvedIP = addrs[0]
	}
	rep.Steps[0].Status = "ok"
	rep.Steps[0].LatencyMs = d1
	rep.Steps[0].Detail = fmt.Sprintf(theme.Tr("解析成功：%s:%s", "Resolved to %s:%s"), resolvedIP, port)

	// Step 2: TCP reachability + HTTP /health
	t1 := time.Now()
	dialer := net.Dialer{Timeout: 4 * time.Second}
	rawConn, tcpErr := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if tcpErr != nil {
		rep.Steps[1].Status = "error"
		rep.Steps[1].LatencyMs = time.Since(t1).Milliseconds()
		rep.Steps[1].Detail = friendlyNetErr(tcpErr)
		rep.Steps[1].Hint = theme.Tr("请检查目标服务是否已启动，或检查本地防火墙/路由器端口放行情况", "Check that the service is running and that your firewall or router allows the port")
		return finish(2, theme.Tr("第 2 步失败：端口不可达", "Step 2 failed: the port can’t be reached"))
	}
	_ = rawConn.Close()

	httpClient := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	hResp, hErr := httpClient.Do(req)
	d2 := time.Since(t1).Milliseconds()
	if hErr != nil {
		rep.Steps[1].Status = "error"
		rep.Steps[1].LatencyMs = d2
		rep.Steps[1].Detail = theme.Tr("端口已通但健康检查失败：", "The port is open but the health check failed: ") + friendlyNetErr(hErr)
		rep.Steps[1].Hint = theme.Tr("请确认反向代理已正确转发至 Block 协同服务", "Check that the reverse proxy forwards to the Block collaboration server")
		return finish(2, theme.Tr("第 2 步失败：服务未响应健康检查", "Step 2 failed: no response to the health check"))
	}
	var health HealthResponse
	decErr := json.NewDecoder(hResp.Body).Decode(&health)
	_ = hResp.Body.Close()
	if hResp.StatusCode != http.StatusOK || decErr != nil {
		rep.Steps[1].Status = "error"
		rep.Steps[1].LatencyMs = d2
		rep.Steps[1].Detail = fmt.Sprintf(theme.Tr("HTTP %d（非 Block 协同节点响应）", "HTTP %d (not a Block collaboration server)"), hResp.StatusCode)
		return finish(2, theme.Tr("第 2 步失败：目标端口非协同服务", "Step 2 failed: the port isn’t a collaboration server"))
	}
	rep.Steps[1].Status = "ok"
	rep.Steps[1].LatencyMs = d2
	rep.Steps[1].Detail = fmt.Sprintf(theme.Tr("端口连通且服务在线（v%s，%s）", "Port open and service online (v%s, %s)"), health.Version, health.Mode)

	// Step 3: Local key derivation + WebSocket handshake auth
	t2 := time.Now()
	if rep.RoomID == "" || strings.TrimSpace(target.Secret) == "" {
		rep.Steps[2].Status = "warn"
		rep.Steps[2].LatencyMs = time.Since(t2).Milliseconds()
		rep.Steps[2].Detail = theme.Tr("未提供房间 ID 或密码，跳过房间鉴权实测", "No room ID or passcode, so the access check was skipped")
		rep.Steps[2].Hint = theme.Tr("填入完整房间 ID 与访问密码可校验编辑/只读权限与密码有效性", "Enter the full room ID and passcode to check access and permissions")

		agreed, ok := NegotiateProtocol(ProtocolMinVersion, ProtocolMaxVersion, health.ProtocolMin, health.ProtocolMax)
		if !ok {
			rep.Steps[3].Status = "error"
			rep.Steps[3].Detail = fmt.Sprintf(theme.Tr("协议版本不兼容（服务端 %s–%s）", "Incompatible protocol (server %s–%s)"), health.ProtocolMin, health.ProtocolMax)
			return finish(4, theme.Tr("第 4 步失败：协同协议版本不兼容", "Step 4 failed: incompatible protocol version"))
		}
		rep.AgreedProto = agreed
		rep.Steps[3].Status = "ok"
		rep.Steps[3].Detail = fmt.Sprintf(theme.Tr("协议版本兼容（%s）", "Protocol compatible (%s)"), agreed)
		return finish(0, fmt.Sprintf(theme.Tr("网络与协议正常（协商版本 %s）", "Network and protocol OK (using %s)"), agreed))
	}

	keys, kErr := DeriveRoomKeys(rep.RoomID, target.Secret)
	if kErr != nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].LatencyMs = time.Since(t2).Milliseconds()
		rep.Steps[2].Detail = kErr.Error()
		rep.Steps[2].Hint = theme.Tr("请检查邀请链接中的密码片段是否完整", "Check that the passcode in the invite link is complete")
		return finish(3, theme.Tr("第 3 步失败：本地密钥派生失败", "Step 3 failed: couldn’t derive the local key"))
	}

	wsURL, wsErr := ToWebSocketURL(base)
	if wsErr != nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].Detail = wsErr.Error()
		return finish(3, theme.Tr("第 3 步失败：WebSocket 地址转换失败", "Step 3 failed: couldn’t build the WebSocket address"))
	}
	wsDialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	ws, _, dErr := wsDialer.DialContext(ctx, wsURL, nil)
	if dErr != nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].LatencyMs = time.Since(t2).Milliseconds()
		rep.Steps[2].Detail = theme.Tr("WebSocket 握手失败：", "WebSocket handshake failed: ") + friendlyNetErr(dErr)
		rep.Steps[2].Hint = theme.Tr("若使用 Nginx / Caddy 反向代理，请确认已配置 Upgrade 与 Connection 请求头", "If you use an Nginx or Caddy reverse proxy, set the Upgrade and Connection headers")
		return finish(3, theme.Tr("第 3 步失败：WebSocket 无法建立", "Step 3 failed: couldn’t open a WebSocket"))
	}
	defer ws.Close()

	var diagPID [4]byte
	_, _ = rand.Read(diagPID[:])
	probeID := "diag-" + hex.EncodeToString(diagPID[:])
	helloBytes, _ := marshalEnvelope(WireEnvelope{
		Type:   MsgHello,
		RoomID: rep.RoomID,
		PeerID: probeID,
		Hello: &HelloPayload{
			ProtocolMin:   ProtocolMinVersion,
			ProtocolMax:   ProtocolMaxVersion,
			ClientVersion: "diag",
			RoomID:        rep.RoomID,
			PeerID:        probeID,
			AuthToken:     base64.RawURLEncoding.EncodeToString(keys.ActiveAuthToken()),
			RequestedRole: keys.Role,
		},
	})
	if err := ws.WriteMessage(websocket.TextMessage, helloBytes); err != nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].Detail = theme.Tr("发送鉴权握手失败：", "Couldn’t send the handshake: ") + err.Error()
		return finish(3, theme.Tr("第 3 步失败：发送握手包失败", "Step 3 failed: couldn’t send the handshake"))
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, replyRaw, err := ws.ReadMessage()
	d3 := time.Since(t2).Milliseconds()
	if err != nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].LatencyMs = d3
		rep.Steps[2].Detail = theme.Tr("等待房间鉴权响应超时：", "Timed out waiting for the access check: ") + err.Error()
		return finish(3, theme.Tr("第 3 步失败：服务端未响应鉴权结果", "Step 3 failed: the server didn’t answer the access check"))
	}
	replyEnv, uErr := unmarshalEnvelope(replyRaw)
	if uErr != nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].Detail = theme.Tr("服务端响应格式损坏", "The server’s response was damaged")
		return finish(3, theme.Tr("第 3 步失败：响应解码错误", "Step 3 failed: couldn’t decode the response"))
	}
	if replyEnv.Type == MsgError && replyEnv.Error != nil {
		if replyEnv.Error.Code == ErrCodeProtocolIncompatible {
			rep.Steps[2].Status = "ok"
			rep.Steps[2].LatencyMs = d3
			rep.Steps[2].Detail = theme.Tr("传输通路正常，已进入协议校验阶段", "Connection OK, checking the protocol")
			rep.Steps[3].Status = "error"
			rep.Steps[3].Detail = replyEnv.Error.localizedMessage()
			rep.Steps[3].Hint = theme.Tr("请将两端 Block 升级至兼容版本", "Update Block on both sides to compatible versions")
			return finish(4, theme.Tr("第 4 步失败：协议版本不兼容", "Step 4 failed: incompatible protocol version"))
		}
		rep.Steps[2].Status = "error"
		rep.Steps[2].LatencyMs = d3
		rep.Steps[2].Detail = replyEnv.Error.localizedMessage()
		rep.Steps[2].Hint = theme.Tr("请向房主索取最新邀请链接或重新核对访问密码", "Ask the host for the latest invite link, or check the passcode")
		return finish(3, theme.Tr("第 3 步失败：", "Step 3 failed: ")+replyEnv.Error.localizedMessage())
	}
	if replyEnv.Type != MsgHelloAck || replyEnv.HelloAck == nil {
		rep.Steps[2].Status = "error"
		rep.Steps[2].Detail = theme.Tr("未知的握手应答类型", "Unknown handshake reply")
		return finish(3, theme.Tr("第 3 步失败：握手协议异常", "Step 3 failed: unexpected handshake"))
	}
	ack := replyEnv.HelloAck
	roleText := theme.Tr("可编辑", "Can edit")
	if ack.Role == RoleView {
		roleText = theme.Tr("只读访问", "Read-only")
	}
	rep.Steps[2].Status = "ok"
	rep.Steps[2].LatencyMs = d3
	rep.Steps[2].Detail = fmt.Sprintf(theme.Tr("鉴权通过（%s，安全码 %s）", "Access granted (%s, safety code %s)"), roleText, keys.SafetyCode)

	// Step 4: Protocol negotiation + WebSocket ping/pong RTT
	t3 := time.Now()
	pingBytes, _ := marshalEnvelope(WireEnvelope{Type: MsgPing, Seq: 1, SentAtUnixMs: time.Now().UnixMilli()})
	_ = ws.WriteMessage(websocket.TextMessage, pingBytes)
	_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, _, pingErr := ws.ReadMessage()
	d4 := max(time.Since(t3).Milliseconds(), 1)
	if pingErr != nil {
		rep.Steps[3].Status = "error"
		rep.Steps[3].LatencyMs = d4
		rep.Steps[3].Detail = theme.Tr("协同状态心跳检测失败：", "Heartbeat check failed: ") + pingErr.Error()
		return finish(4, theme.Tr("第 4 步失败：实时心跳测量中断", "Step 4 failed: the heartbeat was interrupted"))
	}
	rep.AgreedProto = ack.NegotiatedProtocol
	rep.TotalRTTMs = d4
	rep.Steps[3].Status = "ok"
	rep.Steps[3].LatencyMs = d4
	rep.Steps[3].Detail = fmt.Sprintf(theme.Tr("同步就绪（协议 %s，实时 RTT %d ms，在线 %d 人）", "Ready to sync (protocol %s, RTT %d ms, %d online)"), ack.NegotiatedProtocol, d4, len(ack.OnlinePeerIDs))

	return finish(0, fmt.Sprintf(theme.Tr("全部 4 项检测通过，延迟 %d ms，协议 %s", "All 4 checks passed, %d ms, protocol %s"), d4, ack.NegotiatedProtocol))
}

func friendlyNetErr(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "connection refused"):
		return theme.Tr("目标端口拒绝连接（服务未运行或端口错误）", "Connection refused (service not running or wrong port)")
	case strings.Contains(s, "i/o timeout") || strings.Contains(s, "DeadlineExceeded"):
		return theme.Tr("连接超时（防火墙拦截或网络不可达）", "Timed out (blocked by a firewall or unreachable)")
	case strings.Contains(s, "no such host"):
		return theme.Tr("主机域名不存在或无法解析", "The host doesn’t exist or can’t be resolved")
	case strings.Contains(s, "certificate"):
		return theme.Tr("TLS / HTTPS 证书校验失败", "TLS / HTTPS certificate check failed")
	default:
		return s
	}
}
