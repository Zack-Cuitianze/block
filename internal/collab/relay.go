package collab

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"block/internal/theme"
)

// RelayConfig configures either an embedded Plan 1 Host or a Plan 2 Standalone Relay.
type RelayConfig struct {
	ListenAddr string
	DataDir    string
	Domain     string // public hostname / TLS reverse-proxy host hint
	AdminToken string // required for /api/admin/* in standalone mode; optional if empty on localhost Plan 1
	Mode       string // "embedded" or "standalone"
	Version    string
	AutoBackup bool
}

type relayConn struct {
	id            string
	roomID        string
	role          RoomRole
	guestID       string
	guestAuthHash string
	deviceHint    string
	ws            *websocket.Conn
	sendCh        chan []byte
	done          chan struct{}
	closedOnce    sync.Once
}

func (c *relayConn) enqueue(msg []byte) {
	select {
	case c.sendCh <- msg:
	default:
		// Reconnect from the room snapshot rather than silently losing an edit or its acknowledgement.
		c.close()
	}
}

func (c *relayConn) close() {
	c.closedOnce.Do(func() {
		// A broadcast can still hold this peer after it left the room.
		close(c.done)
		_ = c.ws.Close()
	})
}

func (c *relayConn) disconnect(code int) {
	_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
	c.close()
}

type activeRoom struct {
	host           *relayConn // live only, never restored from disk
	meta           *StoredRoomMeta
	defaultRole    RoomRole
	guestRules     map[string]GuestRule
	folderManifest []byte
	snap           []byte
	updates        [][]byte
	peers          map[string]*relayConn
}

func (rm *activeRoom) effectiveDefaultRole() RoomRole {
	if rm.defaultRole == RoleView {
		return RoleView
	}
	return RoleEdit
}

func (rm *activeRoom) effectiveRoleForGuest(guestID string) (role RoomRole, denied bool) {
	if guestID != "" && rm.guestRules != nil {
		if rule, ok := rm.guestRules[guestID]; ok {
			switch rule.Policy {
			case GuestPolicyDeny:
				return RoleView, true
			case GuestPolicyEdit:
				return RoleEdit, false
			case GuestPolicyView:
				return RoleView, false
			}
		}
	}
	return rm.effectiveDefaultRole(), false
}

// RelayServer is the shared zero-knowledge relay & room kernel used identically
// by Plan 1 (Block embedded host) and Plan 2 (standalone relay server).
type RelayServer struct {
	cfg       RelayConfig
	store     *CipherStore
	startedAt time.Time

	mu        sync.RWMutex
	rooms     map[string]*activeRoom
	server    *http.Server
	listener  net.Listener
	boundPort int
	closed    bool

	upgrader websocket.Upgrader
}

func NewRelayServer(cfg RelayConfig) (*RelayServer, error) {
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = fmt.Sprintf("0.0.0.0:%d", DefaultRelayPort)
	}
	if strings.TrimSpace(cfg.Mode) == "" {
		cfg.Mode = "standalone"
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = "dev"
	}
	store, err := NewCipherStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	rs := &RelayServer{
		cfg:       cfg,
		store:     store,
		startedAt: time.Now(),
		rooms:     make(map[string]*activeRoom),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  16 << 10,
			WriteBufferSize: 16 << 10,
			CheckOrigin:     func(r *http.Request) bool { return true },
		},
	}
	// Preload room metadata into memory so admin overview lists persisted rooms even when idle.
	if stored, err := store.ListRooms(); err == nil {
		for _, m := range stored {
			_, snap, updates, lErr := store.LoadRoom(m.RoomID)
			if lErr == nil {
				mc := m
				rs.rooms[m.RoomID] = &activeRoom{
					meta:    &mc,
					snap:    snap,
					updates: updates,
					peers:   make(map[string]*relayConn),
				}
			}
		}
	}
	return rs, nil
}

func (rs *RelayServer) Start() error {
	ln, err := net.Listen("tcp", rs.cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf(theme.Tr("监听端口失败（%s）：%w", "Couldn’t listen on %s: %w"), rs.cfg.ListenAddr, err)
	}
	mux := http.NewServeMux()
	rs.registerWebClient(mux)
	mux.HandleFunc("/health", rs.handleHealth)
	mux.HandleFunc("/ws", rs.handleWS)
	mux.HandleFunc("/api/admin/overview", rs.handleAdminOverview)
	mux.HandleFunc("/api/admin/cleanup", rs.handleAdminCleanup)
	mux.HandleFunc("/api/admin/backup", rs.handleAdminBackup)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	rs.mu.Lock()
	rs.listener = ln
	rs.server = srv
	if addr, ok := ln.Addr().(*net.TCPAddr); ok {
		rs.boundPort = addr.Port
	}
	rs.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

func (rs *RelayServer) Port() int {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	return rs.boundPort
}

func (rs *RelayServer) LocalBaseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", rs.Port())
}

// Addr returns the live bound TCP address of the relay server.
func (rs *RelayServer) Addr() string {
	if rs == nil {
		return ""
	}
	rs.mu.RLock()
	ln := rs.listener
	addr := rs.cfg.ListenAddr
	rs.mu.RUnlock()
	if ln != nil {
		return ln.Addr().String()
	}
	return addr
}

func (rs *RelayServer) Stop(ctx context.Context) error {
	rs.mu.Lock()
	if rs.closed {
		rs.mu.Unlock()
		return nil
	}
	rs.closed = true
	srv := rs.server
	// Notify peers host stopped cleanly
	msg, _ := marshalEnvelope(WireEnvelope{
		Type: WireMessageType(MsgRevoked),
		Error: &ErrorPayload{
			Code:    ErrCodeHostStopped,
			Message: "房主已停止共享连接",
		},
	})
	for _, rm := range rs.rooms {
		for _, p := range rm.peers {
			p.enqueue(msg)
			p.close()
		}
		clear(rm.peers)
		rm.host = nil
	}
	rs.mu.Unlock()

	if srv != nil {
		return srv.Shutdown(ctx)
	}
	return nil
}

// EndRoom invalidates the invite even if the embedded listener stays up for other notes.
func (rs *RelayServer) EndRoom(roomID string) {
	rs.mu.Lock()
	rm := rs.rooms[roomID]
	if rm == nil {
		rs.mu.Unlock()
		return
	}
	peers := rs.detachRoomLocked(rm, true)
	rs.mu.Unlock()
	for _, p := range peers {
		p.disconnect(closeShareEnded)
	}
}

func (rs *RelayServer) detachRoomLocked(rm *activeRoom, ended bool) []*relayConn {
	rm.host = nil
	if ended {
		rm.meta.HostTokenHash = ""
		rm.meta.EditTokenHash = ""
		rm.meta.ViewTokenHash = ""
		_ = rs.store.SaveMeta(rm.meta)
	}
	peers := make([]*relayConn, 0, len(rm.peers))
	for _, p := range rm.peers {
		peers = append(peers, p)
	}
	clear(rm.peers)
	return peers
}

func (rs *RelayServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp := HealthResponse{
		Status:      "ok",
		Service:     "block-collab-relay",
		WebClient:   webEditorAvailable,
		Version:     rs.cfg.Version,
		ProtocolMin: ProtocolMinVersion,
		ProtocolMax: ProtocolMaxVersion,
		UptimeSec:   int64(time.Since(rs.startedAt).Seconds()),
		Mode:        rs.cfg.Mode,
		TLSEnabled:  strings.HasPrefix(strings.ToLower(rs.cfg.Domain), "https://"),
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func (rs *RelayServer) authorizeAdmin(r *http.Request) bool {
	if rs.cfg.AdminToken == "" {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		return rs.cfg.Mode == "embedded" || (ip != nil && ip.IsLoopback())
	}
	got := strings.TrimSpace(r.Header.Get("X-Block-Admin-Token"))
	if got == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	if len(got) != len(rs.cfg.AdminToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(rs.cfg.AdminToken)) == 1
}

func (rs *RelayServer) Overview(serverURL string) RelayOverview {
	rs.mu.RLock()
	defer rs.mu.RUnlock()

	activeConns := 0
	var totalBytes int64
	summaries := make([]RoomSummary, 0, len(rs.rooms))
	for _, rm := range rs.rooms {
		online := len(rm.peers)
		activeConns += online
		sz := rm.meta.SnapshotBytes + rm.meta.UpdatesBytes
		totalBytes += sz
		summaries = append(summaries, RoomSummary{
			RoomID:        rm.meta.RoomID,
			OnlineCount:   online,
			CipherBytes:   sz,
			UpdateCount:   rm.meta.UpdateCount,
			KeyEpoch:      rm.meta.KeyEpoch,
			UpdatedAt:     rm.meta.UpdatedAt,
			NoteTitleHint: rm.meta.NoteTitleHint,
			Active:        online > 0,
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].Active != summaries[j].Active {
			return summaries[i].Active
		}
		return summaries[i].UpdatedAt.After(summaries[j].UpdatedAt)
	})
	if serverURL == "" {
		serverURL = rs.LocalBaseURL()
	}
	return RelayOverview{
		ServerURL:   serverURL,
		UptimeSec:   int64(time.Since(rs.startedAt).Seconds()),
		ProtocolMin: ProtocolMinVersion,
		ProtocolMax: ProtocolMaxVersion,
		ActiveConns: activeConns,
		RoomCount:   len(summaries),
		TotalBytes:  totalBytes,
		BackupDir:   rs.store.RootDir(),
		AutoBackup:  rs.cfg.AutoBackup,
		Rooms:       summaries,
	}
}

func (rs *RelayServer) CleanupSnapshots(maxAge time.Duration) (removed int, freed int64, err error) {
	rs.mu.Lock()
	active := make(map[string]bool)
	for id, rm := range rs.rooms {
		if len(rm.peers) > 0 {
			active[id] = true
		}
	}
	rs.mu.Unlock()

	removed, freed, err = rs.store.PruneIdleRooms(active, maxAge)
	if err != nil {
		return removed, freed, err
	}
	if removed > 0 {
		rs.mu.Lock()
		for id := range rs.rooms {
			if _, ok := active[id]; !ok {
				if _, _, _, lErr := rs.store.LoadRoom(id); errors.Is(lErr, os.ErrNotExist) {
					delete(rs.rooms, id)
				}
			}
		}
		rs.mu.Unlock()
	}
	return removed, freed, nil
}

func (rs *RelayServer) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if !rs.authorizeAdmin(r) {
		http.Error(w, "未授权的管理访问", http.StatusUnauthorized)
		return
	}
	ov := rs.Overview("")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(ov)
}

func (rs *RelayServer) handleAdminCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "仅支持 POST", http.StatusMethodNotAllowed)
		return
	}
	if !rs.authorizeAdmin(r) {
		http.Error(w, "未授权的管理访问", http.StatusUnauthorized)
		return
	}
	removed, freed, err := rs.CleanupSnapshots(24 * time.Hour)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"removedRooms": removed,
		"freedBytes":   freed,
	})
}

func (rs *RelayServer) handleAdminBackup(w http.ResponseWriter, r *http.Request) {
	if !rs.authorizeAdmin(r) {
		http.Error(w, "未授权的管理访问", http.StatusUnauthorized)
		return
	}
	name := fmt.Sprintf("block-collab-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	if err := rs.store.ExportEncryptedBackup(w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (rs *RelayServer) handleWS(w http.ResponseWriter, r *http.Request) {
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(remote)
	if !rs.allowPeer(r) {
		http.Error(w, "仅限局域网", http.StatusForbidden)
		return
	}
	ws, err := rs.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(DefaultMaxMessageBytes)

	// Step 1: Must receive MsgHello within 10s
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, firstRaw, err := ws.ReadMessage()
	if err != nil {
		_ = ws.Close()
		return
	}
	_ = ws.SetReadDeadline(time.Time{})

	helloEnv, err := unmarshalEnvelope(firstRaw)
	if err != nil || helloEnv.Type != MsgHello || helloEnv.Hello == nil {
		rs.sendWSErrorAndClose(ws, ErrCodeBadRequest, "握手请求格式无效")
		return
	}
	h := helloEnv.Hello

	// Step 2: Protocol compatibility negotiation
	agreedProto, ok := NegotiateProtocol(h.ProtocolMin, h.ProtocolMax, ProtocolMinVersion, ProtocolMaxVersion)
	if !ok {
		errEnv, _ := marshalEnvelope(WireEnvelope{
			Type: MsgError,
			Error: &ErrorPayload{
				Code:              ErrCodeProtocolIncompatible,
				Message:           fmt.Sprintf("协同协议版本不兼容：客户端支持 %s–%s，服务器支持 %s–%s", h.ProtocolMin, h.ProtocolMax, ProtocolMinVersion, ProtocolMaxVersion),
				ServerMinProtocol: ProtocolMinVersion,
				ServerMaxProtocol: ProtocolMaxVersion,
				CanFallbackRead:   true,
			},
		})
		_ = ws.WriteMessage(websocket.TextMessage, errEnv)
		_ = ws.Close()
		return
	}

	roomID, err := sanitizeRoomComponent(h.RoomID)
	if err != nil {
		rs.sendWSErrorAndClose(ws, ErrCodeBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(h.PeerID) == "" {
		rs.sendWSErrorAndClose(ws, ErrCodeBadRequest, "缺少设备节点标识")
		return
	}

	authRaw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(h.AuthToken))
	if err != nil || len(authRaw) == 0 {
		rs.sendWSErrorAndClose(ws, ErrCodeInvalidPasscode, "访问密码或授权凭证无效")
		return
	}
	authHash := HashTokenHex(authRaw)
	hostHash := HashTokenHex([]byte(h.HostToken))
	isHost := hostHash != ""
	if isHost && (rs.cfg.Mode == "embedded" && !ip.IsLoopback() || h.RequestedRole != RoleEdit) {
		rs.sendWSErrorAndClose(ws, ErrCodeInvalidPasscode, "无法验证发起人")
		return
	}

	rs.mu.Lock()
	if rs.closed {
		rs.mu.Unlock()
		_ = ws.Close()
		return
	}
	rm := rs.rooms[roomID]
	if rm == nil {
		// Check disk
		if meta, snap, updates, lErr := rs.store.LoadRoom(roomID); lErr == nil {
			rm = &activeRoom{
				meta:    meta,
				snap:    snap,
				updates: updates,
				peers:   make(map[string]*relayConn),
			}
			rs.rooms[roomID] = rm
		}
	}
	if rm == nil {
		if !isHost || !h.CreateIfAbsent || !EqualTokenHashes(authHash, h.EditTokenHash) || h.ViewTokenHash == "" {
			rs.mu.Unlock()
			rs.sendWSErrorAndClose(ws, ErrCodeRoomNotFound, "房间不存在或尚未由房主初始化")
			return
		}
		now := time.Now().UTC()
		meta := &StoredRoomMeta{
			RoomID:        roomID,
			KeyEpoch:      1,
			EditTokenHash: h.EditTokenHash,
			ViewTokenHash: h.ViewTokenHash,
			HostTokenHash: hostHash,
			NoteTitleHint: h.NoteTitleHint,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := rs.store.SaveMeta(meta); err != nil {
			rs.mu.Unlock()
			rs.sendWSErrorAndClose(ws, ErrCodeBadRequest, "保存房间元数据失败")
			return
		}
		defaultRole := RoleEdit
		if h.DefaultRole == RoleView {
			defaultRole = RoleView
		}
		rm = &activeRoom{
			meta:        meta,
			defaultRole: defaultRole,
			guestRules:  make(map[string]GuestRule),
			peers:       make(map[string]*relayConn),
		}
		rs.rooms[roomID] = rm
	}

	if rm.meta.HostTokenHash == "" {
		rs.mu.Unlock()
		rs.sendWSErrorAndClose(ws, ErrCodeShareEnded, "邀请已失效，请向发起人索取新链接")
		return
	}
	if isHost && !EqualTokenHashes(hostHash, rm.meta.HostTokenHash) {
		rs.mu.Unlock()
		rs.sendWSErrorAndClose(ws, ErrCodeInvalidPasscode, "无法验证发起人")
		return
	}
	if isHost {
		if h.DefaultRole == RoleEdit || h.DefaultRole == RoleView {
			rm.defaultRole = h.DefaultRole
		}
		if rm.guestRules == nil {
			rm.guestRules = make(map[string]GuestRule)
		}
		for gid, rule := range h.GuestRules {
			if sid := sanitizeGuestID(gid); sid != "" {
				rule.Policy = NormalizeGuestPolicy(rule.Policy)
				rm.guestRules[sid] = rule
			}
		}
	}

	guestID := sanitizeGuestID(h.GuestID)
	guestAuthHash := ""
	if strings.TrimSpace(h.GuestToken) != "" {
		guestAuthHash = HashTokenHex([]byte(strings.TrimSpace(h.GuestToken)))
	}
	deviceHint := strings.TrimSpace(h.DeviceHint)
	if len([]rune(deviceHint)) > 48 {
		deviceHint = string([]rune(deviceHint)[:48])
	}

	// Authenticate presented token against stored SHA-256 hashes (Zero-Knowledge!)
	var grantedRole RoomRole
	switch {
	case EqualTokenHashes(authHash, rm.meta.EditTokenHash):
		if isHost {
			grantedRole = RoleEdit
		} else {
			if guestID != "" {
				if rm.guestRules == nil {
					rm.guestRules = make(map[string]GuestRule)
				}
				if existing, ok := rm.guestRules[guestID]; ok && existing.AuthHash != "" && (guestAuthHash == "" || !EqualTokenHashes(guestAuthHash, existing.AuthHash)) {
					rs.mu.Unlock()
					rs.sendWSErrorAndClose(ws, ErrCodeGuestDenied, "访客身份校验失败")
					return
				}
			}
			roleForGuest, denied := rm.effectiveRoleForGuest(guestID)
			if denied {
				rs.mu.Unlock()
				rs.sendWSErrorAndClose(ws, ErrCodeGuestDenied, "发起人已禁止此设备访问")
				return
			}
			grantedRole = roleForGuest
			if h.RequestedRole == RoleView && (guestID == "" || rm.guestRules[guestID].Policy != GuestPolicyEdit) {
				grantedRole = RoleView
			}
		}
	case EqualTokenHashes(authHash, rm.meta.ViewTokenHash):
		if isHost {
			grantedRole = RoleView
		} else {
			if guestID != "" {
				if rm.guestRules == nil {
					rm.guestRules = make(map[string]GuestRule)
				}
				if existing, ok := rm.guestRules[guestID]; ok && existing.AuthHash != "" && (guestAuthHash == "" || !EqualTokenHashes(guestAuthHash, existing.AuthHash)) {
					rs.mu.Unlock()
					rs.sendWSErrorAndClose(ws, ErrCodeGuestDenied, "访客身份校验失败")
					return
				}
			}
			roleForGuest, denied := rm.effectiveRoleForGuest(guestID)
			if denied {
				rs.mu.Unlock()
				rs.sendWSErrorAndClose(ws, ErrCodeGuestDenied, "发起人已禁止此设备访问")
				return
			}
			grantedRole = roleForGuest
		}
	default:
		rs.mu.Unlock()
		rs.sendWSErrorAndClose(ws, ErrCodeInvalidPasscode, "访问密码错误或已被房主重置")
		return
	}

	if !isHost && guestID != "" && guestAuthHash != "" {
		if rm.guestRules == nil {
			rm.guestRules = make(map[string]GuestRule)
		}
		rule := rm.guestRules[guestID]
		if rule.AuthHash == "" {
			rule.Policy = NormalizeGuestPolicy(rule.Policy)
			rule.AuthHash = guestAuthHash
			rm.guestRules[guestID] = rule
		}
	}

	if !isHost && rm.host == nil {
		rs.mu.Unlock()
		rs.sendWSErrorAndClose(ws, ErrCodeHostStopped, "发起人的 Block 暂时离线")
		return
	}
	if isHost && grantedRole != RoleEdit || !isHost && rm.host.id == h.PeerID {
		rs.mu.Unlock()
		rs.sendWSErrorAndClose(ws, ErrCodeInvalidPasscode, "无法验证发起人")
		return
	}
	if isHost && rm.host != nil {
		delete(rm.peers, rm.host.id)
		rm.host.close()
	}
	// Evict duplicate connection with same peerID gracefully
	if prev := rm.peers[h.PeerID]; prev != nil {
		delete(rm.peers, h.PeerID)
		prev.close()
	}

	conn := &relayConn{
		id:            h.PeerID,
		roomID:        roomID,
		role:          grantedRole,
		guestID:       guestID,
		guestAuthHash: guestAuthHash,
		deviceHint:    deviceHint,
		ws:            ws,
		sendCh:        make(chan []byte, 256),
		done:          make(chan struct{}),
	}
	if isHost {
		rm.host = conn
	}
	rm.peers[conn.id] = conn

	onlineIDs := make([]string, 0, len(rm.peers))
	var onlinePeers []PeerInfoPayload
	for pid, p := range rm.peers {
		onlineIDs = append(onlineIDs, pid)
		if isHost && p != conn {
			onlinePeers = append(onlinePeers, PeerInfoPayload{
				PeerID:        p.id,
				GuestID:       p.guestID,
				GuestAuthHash: p.guestAuthHash,
				DeviceHint:    p.deviceHint,
				Role:          p.role,
			})
		}
	}
	hostConn := rm.host
	snapCopy := append([]byte(nil), rm.snap...)
	manifestCopy := append([]byte(nil), rm.folderManifest...)
	updatesCopy := make([][]byte, len(rm.updates))
	for i, u := range rm.updates {
		updatesCopy[i] = append([]byte(nil), u...)
	}
	epoch := rm.meta.KeyEpoch
	rs.mu.Unlock()

	if !isHost && hostConn != nil && hostConn != conn {
		if joinedMsg, jErr := marshalEnvelope(WireEnvelope{
			Type:   MsgPeerJoined,
			RoomID: roomID,
			PeerID: conn.id,
			PeerInfo: &PeerInfoPayload{
				PeerID:        conn.id,
				GuestID:       conn.guestID,
				GuestAuthHash: conn.guestAuthHash,
				DeviceHint:    conn.deviceHint,
				Role:          conn.role,
			},
		}); jErr == nil {
			hostConn.enqueue(joinedMsg)
		}
	}

	ackBytes, err := marshalEnvelope(WireEnvelope{
		Type:     MsgHelloAck,
		RoomID:   roomID,
		PeerID:   conn.id,
		KeyEpoch: epoch,
		HelloAck: &HelloAck{
			Accepted:           true,
			WebClient:          webEditorAvailable,
			WebEditor:          webEditorAvailable,
			BlockPreviews:      true,
			NegotiatedProtocol: agreedProto,
			ServerVersion:      rs.cfg.Version,
			ServerMinProtocol:  ProtocolMinVersion,
			ServerMaxProtocol:  ProtocolMaxVersion,
			RoomID:             roomID,
			Role:               grantedRole,
			KeyEpoch:           epoch,
			HasSnapshot:        len(snapCopy) > 0,
			EncryptedSnapshot:  snapCopy,
			EncryptedUpdates:   updatesCopy,
			EncryptedManifest:  manifestCopy,
			OnlinePeerIDs:      onlineIDs,
			OnlinePeers:        onlinePeers,
		},
	})
	ended := false
	defer func() { rs.removePeer(conn, ended) }()
	_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err != nil || ws.WriteMessage(websocket.TextMessage, ackBytes) != nil {
		return
	}

	// Writer goroutine
	go func() {
		defer conn.close()
		for {
			select {
			case <-conn.done:
				return
			case payload := <-conn.sendCh:
				_ = conn.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.ws.WriteMessage(websocket.TextMessage, payload); err != nil {
					return
				}
			}
		}
	}()

	// A suspended laptop cannot keep authorizing guests through a half-open socket.
	for {
		_ = ws.SetReadDeadline(time.Now().Add(heartbeatTimeout))
		_, raw, err := ws.ReadMessage()
		if err != nil {
			ended = websocket.IsCloseError(err, closeShareEnded)
			break
		}
		env, err := unmarshalEnvelope(raw)
		if err != nil {
			continue
		}
		rs.handleConnMessage(conn, env)
	}
}

func (rs *RelayServer) handleConnMessage(conn *relayConn, env WireEnvelope) {
	switch env.Type {
	case MsgPing:
		pong, _ := marshalEnvelope(WireEnvelope{
			Type:         MsgPong,
			Seq:          env.Seq,
			SentAtUnixMs: env.SentAtUnixMs,
		})
		conn.enqueue(pong)

	case MsgPreviewRequest, MsgPreview:
		// Ephemeral, targeted data. Only the authenticated host may answer.
		// Never append previews to a document snapshot or its update log.
		rs.mu.Lock()
		rm := rs.rooms[conn.roomID]
		var to *relayConn
		if rm != nil && rm.host != nil && rm.peers[conn.id] == conn && env.KeyEpoch == rm.meta.KeyEpoch {
			if env.Type == MsgPreviewRequest && conn != rm.host && len(env.CipherPayload) <= 128 {
				to = rm.host
			} else if env.Type == MsgPreview && conn == rm.host {
				to = rm.peers[env.PeerID]
			}
		}
		rs.mu.Unlock()
		if to != nil && to != conn && len(env.CipherPayload) > 0 {
			raw, err := marshalEnvelope(WireEnvelope{Type: env.Type, RoomID: conn.roomID, PeerID: conn.id, KeyEpoch: env.KeyEpoch, Seq: env.Seq, CipherPayload: env.CipherPayload})
			if err == nil {
				to.enqueue(raw)
			}
		}

	case MsgFolderManifest:
		if len(env.CipherPayload) == 0 {
			return
		}
		var peers []*relayConn
		rs.mu.Lock()
		rm := rs.rooms[conn.roomID]
		if rm != nil && rm.host == conn && (env.KeyEpoch == 0 || env.KeyEpoch == rm.meta.KeyEpoch) {
			rm.folderManifest = append([]byte(nil), env.CipherPayload...)
			for pid, p := range rm.peers {
				if pid != conn.id {
					peers = append(peers, p)
				}
			}
		}
		rs.mu.Unlock()
		if len(peers) > 0 {
			env.PeerID = conn.id
			if raw, err := marshalEnvelope(env); err == nil {
				for _, p := range peers {
					p.enqueue(raw)
				}
			}
		}

	case MsgFolderOpen, MsgFolderReady:
		rs.mu.Lock()
		rm := rs.rooms[conn.roomID]
		var to *relayConn
		if rm != nil && rm.host != nil && rm.peers[conn.id] == conn && (env.KeyEpoch == 0 || env.KeyEpoch == rm.meta.KeyEpoch) {
			if env.Type == MsgFolderOpen && conn != rm.host && len(env.CipherPayload) > 0 && len(env.CipherPayload) <= 4096 {
				to = rm.host
			} else if env.Type == MsgFolderReady && conn == rm.host {
				to = rm.peers[env.PeerID]
			}
		}
		rs.mu.Unlock()
		if to != nil && to != conn && len(env.CipherPayload) > 0 {
			raw, err := marshalEnvelope(WireEnvelope{
				Type:          env.Type,
				RoomID:        conn.roomID,
				PeerID:        conn.id,
				KeyEpoch:      env.KeyEpoch,
				Seq:           env.Seq,
				CipherPayload: env.CipherPayload,
			})
			if err == nil {
				to.enqueue(raw)
			}
		}

	case MsgAwareness, MsgRequestSync, MsgSyncStep1:
		// Both edit and view roles can exchange ephemeral encrypted awareness & sync requests.
		rs.broadcastExcept(conn.roomID, conn.id, env)

	case MsgSyncStep2, MsgSyncUpdate:
		rs.mu.Lock()
		if conn.role != RoleEdit {
			rs.mu.Unlock()
			errMsg, _ := marshalEnvelope(WireEnvelope{
				Type:   MsgError,
				RoomID: conn.roomID,
				Error: &ErrorPayload{
					Code:    ErrCodeReadOnlyRejected,
					Message: "只读成员无权修改协同文档内容",
				},
			})
			conn.enqueue(errMsg)
			return
		}
		rm := rs.rooms[conn.roomID]
		if rm == nil || rm.host == nil || rm.peers[conn.id] != conn {
			rs.mu.Unlock()
			return
		}
		if env.KeyEpoch != 0 && env.KeyEpoch != rm.meta.KeyEpoch {
			rs.mu.Unlock()
			errMsg, _ := marshalEnvelope(WireEnvelope{
				Type:   MsgError,
				RoomID: conn.roomID,
				Error: &ErrorPayload{
					Code:    ErrCodeEpochMismatch,
					Message: "协同密钥版本已变更，请重新输入最新密码",
				},
			})
			conn.enqueue(errMsg)
			return
		}
		if len(env.CipherPayload) > 0 {
			cp := append([]byte(nil), env.CipherPayload...)
			rm.updates = append(rm.updates, cp)
			_ = rs.store.AppendCipherUpdate(rm.meta, cp)
		}
		peers := make([]*relayConn, 0, len(rm.peers))
		for pid, p := range rm.peers {
			if pid != conn.id {
				peers = append(peers, p)
			}
		}
		rs.mu.Unlock()

		env.PeerID = conn.id
		raw, err := marshalEnvelope(env)
		if err == nil {
			for _, p := range peers {
				p.enqueue(raw)
			}
			// Browser clients retain unacknowledged edits in memory for reconnect.
			if env.Seq != 0 && len(env.CipherPayload) > 0 {
				ack, _ := marshalEnvelope(WireEnvelope{Type: MsgSyncAck, RoomID: conn.roomID, Seq: env.Seq})
				conn.enqueue(ack)
			}
		}

	case MsgCompactRoom:
		if conn.role != RoleEdit || len(env.CipherPayload) == 0 {
			return
		}
		rs.mu.Lock()
		rm := rs.rooms[conn.roomID]
		if rm != nil && rm.host == conn && (env.KeyEpoch == 0 || env.KeyEpoch == rm.meta.KeyEpoch) {
			cp := append([]byte(nil), env.CipherPayload...)
			rm.snap = cp
			rm.updates = nil
			_ = rs.store.ReplaceSnapshot(rm.meta, cp)
		}
		rs.mu.Unlock()

	case MsgRoomPolicy:
		if env.Policy == nil {
			return
		}
		pol := env.Policy
		type roleUpdate struct {
			conn *relayConn
			role RoomRole
		}
		var roleUpdates []roleUpdate
		var kicked []*relayConn
		kickReason := strings.TrimSpace(pol.KickReason)
		if kickReason == "" {
			kickReason = "发起人已暂停你的访问权限"
		}
		rs.mu.Lock()
		rm := rs.rooms[conn.roomID]
		if rm != nil && rm.host == conn {
			if pol.DefaultRole == RoleEdit || pol.DefaultRole == RoleView {
				rm.defaultRole = pol.DefaultRole
			}
			if len(pol.GuestRules) > 0 {
				if rm.guestRules == nil {
					rm.guestRules = make(map[string]GuestRule)
				}
				for gid, rule := range pol.GuestRules {
					sid := sanitizeGuestID(gid)
					if sid == "" {
						continue
					}
					if rule.Policy == "" {
						delete(rm.guestRules, sid)
					} else {
						prev := rm.guestRules[sid]
						if rule.AuthHash == "" {
							rule.AuthHash = prev.AuthHash
						}
						rule.Policy = NormalizeGuestPolicy(rule.Policy)
						rm.guestRules[sid] = rule
					}
				}
			}
			for pid, p := range rm.peers {
				if p == conn {
					continue
				}
				if (pol.KickPeerID != "" && pid == pol.KickPeerID) || (pol.KickGuestID != "" && p.guestID == pol.KickGuestID) {
					kicked = append(kicked, p)
					delete(rm.peers, pid)
					continue
				}
				targetRole, denied := rm.effectiveRoleForGuest(p.guestID)
				if denied {
					kicked = append(kicked, p)
					delete(rm.peers, pid)
					continue
				}
				if p.role != targetRole {
					p.role = targetRole
					roleUpdates = append(roleUpdates, roleUpdate{conn: p, role: targetRole})
				}
			}
		}
		rs.mu.Unlock()

		for _, u := range roleUpdates {
			reason := "发起人已允许编辑"
			if u.role == RoleView {
				reason = "发起人已切换为只读查看"
			}
			if msg, err := marshalEnvelope(WireEnvelope{
				Type:   MsgRoleChanged,
				RoomID: conn.roomID,
				RoleChanged: &RoleChangedPayload{
					Role:   u.role,
					Reason: reason,
				},
			}); err == nil {
				u.conn.enqueue(msg)
			}
		}
		if len(kicked) > 0 {
			revokeMsg, _ := marshalEnvelope(WireEnvelope{
				Type:   MsgRevoked,
				RoomID: conn.roomID,
				Error: &ErrorPayload{
					Code:    ErrCodeGuestDenied,
					Message: kickReason,
				},
			})
			for _, p := range kicked {
				p.enqueue(revokeMsg)
				p.close()
				rs.broadcastExcept(conn.roomID, p.id, WireEnvelope{
					Type:   MsgPeerLeft,
					RoomID: conn.roomID,
					PeerID: p.id,
				})
			}
		}

	case MsgRotateKey:
		if conn.role != RoleEdit || env.RotateKey == nil {
			return
		}
		rk := env.RotateKey
		if rk.NewEditTokenHash == "" || rk.NewViewTokenHash == "" {
			return
		}
		rs.mu.Lock()
		rm := rs.rooms[conn.roomID]
		if rm == nil || rm.host != conn {
			rs.mu.Unlock()
			return
		}
		rm.meta.KeyEpoch = rk.NewKeyEpoch
		rm.meta.EditTokenHash = rk.NewEditTokenHash
		rm.meta.ViewTokenHash = rk.NewViewTokenHash
		rm.snap = append([]byte(nil), rk.ReencryptedState...)
		rm.updates = nil
		_ = rs.store.ReplaceSnapshot(rm.meta, rm.snap)

		var kicked []*relayConn
		for pid, p := range rm.peers {
			if pid != conn.id {
				kicked = append(kicked, p)
				delete(rm.peers, pid)
			}
		}
		rs.mu.Unlock()

		revokeMsg, _ := marshalEnvelope(WireEnvelope{
			Type:   MsgRevoked,
			RoomID: conn.roomID,
			Error: &ErrorPayload{
				Code:    ErrCodePasscodeRotated,
				Message: "房主已重置访问密码，旧邀请链接已失效",
			},
		})
		for _, p := range kicked {
			p.enqueue(revokeMsg)
			p.close()
		}
	}
}

func (rs *RelayServer) broadcastExcept(roomID, senderID string, env WireEnvelope) {
	env.PeerID = senderID
	raw, err := marshalEnvelope(env)
	if err != nil {
		return
	}
	rs.mu.RLock()
	rm := rs.rooms[roomID]
	var peers []*relayConn
	if rm != nil {
		peers = make([]*relayConn, 0, len(rm.peers))
		for pid, p := range rm.peers {
			if pid != senderID {
				peers = append(peers, p)
			}
		}
	}
	rs.mu.RUnlock()
	for _, p := range peers {
		p.enqueue(raw)
	}
}

func (rs *RelayServer) removePeer(conn *relayConn, ended bool) {
	rs.mu.Lock()
	rm := rs.rooms[conn.roomID]
	if rm != nil && rm.host == conn {
		delete(rm.peers, conn.id)
		guests := rs.detachRoomLocked(rm, ended)
		rs.mu.Unlock()
		conn.close()
		code := closeHostOffline
		if ended {
			code = closeShareEnded
		}
		for _, guest := range guests {
			guest.disconnect(code)
		}
		return
	}
	shouldNotify := false
	if rm != nil && rm.peers[conn.id] == conn {
		delete(rm.peers, conn.id)
		shouldNotify = true
	}
	rs.mu.Unlock()
	conn.close()
	if shouldNotify {
		rs.broadcastExcept(conn.roomID, conn.id, WireEnvelope{
			Type:   MsgPeerLeft,
			RoomID: conn.roomID,
			PeerID: conn.id,
		})
	}
}

func (rs *RelayServer) sendWSErrorAndClose(ws *websocket.Conn, code WireErrorCode, msg string) {
	raw, _ := marshalEnvelope(WireEnvelope{
		Type:  MsgError,
		Error: &ErrorPayload{Code: code, Message: msg},
	})
	_ = ws.WriteMessage(websocket.TextMessage, raw)
	_ = ws.Close()
}

func isLANPeer(ip net.IP) bool {
	if !ip.IsPrivate() {
		return false
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if subnet, ok := a.(*net.IPNet); ok && subnet.IP.IsPrivate() && subnet.Contains(ip) {
			return true
		}
	}
	return false
}

// DiscoverLANAddresses returns usable non-loopback local IPv4 addresses sorted consistently.
func DiscoverLANAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() {
				continue
			}
			v4 := ip.To4()
			if v4 == nil || !v4.IsPrivate() {
				continue
			}
			s := v4.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		// Prefer standard private LAN ranges (192.168.*, 10.*, 172.16-31.*)
		si, sj := lanScore(out[i]), lanScore(out[j])
		if si != sj {
			return si > sj
		}
		return out[i] < out[j]
	})
	return out
}

func lanScore(ip string) int {
	switch {
	case strings.HasPrefix(ip, "192.168."):
		return 3
	case strings.HasPrefix(ip, "10."):
		return 2
	case strings.HasPrefix(ip, "172."):
		return 1
	default:
		return 0
	}
}
