package collab

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"block/internal/theme"
)

const (
	// ProtocolMinVersion & ProtocolMaxVersion define negotiated collab compatibility bounds.
	// 1.3 requires an authenticated, connected host before serving any document.
	ProtocolMinVersion     = "1.3"
	ProtocolMaxVersion     = "1.3"
	CurrentProtocolVersion = ProtocolMaxVersion
	closeShareEnded        = 4101
	closeHostOffline       = 4102
	heartbeatTimeout       = 32 * time.Second
	DefaultRelayPort       = 17420
	DefaultMaxMessageBytes = 16 << 20 // 16 MiB
)

// TunnelKind chooses an optional external exposure provider in Plan 1.
type TunnelKind string

const (
	TunnelNone       TunnelKind = "none"
	TunnelTailscale  TunnelKind = "tailscale"
	TunnelCloudflare TunnelKind = "cloudflare"
)

// ServerMode distinguishes Plan 1 embedded host from Plan 2 standalone server.
type ServerMode string

const (
	ModePlan1Host    ServerMode = "plan1_host"
	ModePlan1Guest   ServerMode = "plan1_guest"
	ModePlan2Connect ServerMode = "plan2_connect"
)

// ConnectionPhase represents UI-facing live state for a note collab session.
type ConnectionPhase string

const (
	PhaseDisconnected  ConnectionPhase = "disconnected"
	PhaseConnecting    ConnectionPhase = "connecting"
	PhaseConnected     ConnectionPhase = "connected"
	PhaseReconnecting  ConnectionPhase = "reconnecting"
	PhaseReconnectStop ConnectionPhase = "reconnect_stopped"
	PhaseHostOffline   ConnectionPhase = "host_offline"
	PhaseIncompatible  ConnectionPhase = "incompatible"
	PhaseRevoked       ConnectionPhase = "revoked"
	PhaseError         ConnectionPhase = "error"
)

// WireMessageType identifies every message carried over WebSocket.
type WireMessageType string

const (
	MsgHello          WireMessageType = "hello"
	MsgHelloAck       WireMessageType = "hello_ack"
	MsgError          WireMessageType = "error"
	MsgSyncStep1      WireMessageType = "sync_step1"
	MsgSyncStep2      WireMessageType = "sync_step2"
	MsgSyncUpdate     WireMessageType = "sync_update"
	MsgSyncAck        WireMessageType = "sync_ack"
	MsgAwareness      WireMessageType = "awareness"
	MsgPeerJoined     WireMessageType = "peer_joined"
	MsgPeerLeft       WireMessageType = "peer_left"
	MsgPing           WireMessageType = "ping"
	MsgPong           WireMessageType = "pong"
	MsgCompactRoom    WireMessageType = "compact_room"
	MsgRotateKey      WireMessageType = "rotate_key"
	MsgRevoked        WireMessageType = "revoked"
	MsgPreviewRequest WireMessageType = "preview_request"
	MsgPreview        WireMessageType = "preview"
	MsgRequestSync    WireMessageType = "request_sync"
	MsgRoomPolicy     WireMessageType = "room_policy"
	MsgRoleChanged    WireMessageType = "role_changed"
	MsgFolderManifest WireMessageType = "folder_manifest"
	MsgFolderOpen     WireMessageType = "folder_open"
	MsgFolderReady    WireMessageType = "folder_ready"
)

// WireErrorCode provides machine-readable failure classifications for diagnostics & recovery.
type WireErrorCode string

const (
	ErrCodeProtocolIncompatible WireErrorCode = "protocol_incompatible"
	ErrCodeInvalidPasscode      WireErrorCode = "invalid_passcode"
	ErrCodeReadOnlyRejected     WireErrorCode = "read_only_rejected"
	ErrCodeEpochMismatch        WireErrorCode = "epoch_mismatch"
	ErrCodePasscodeRotated      WireErrorCode = "passcode_rotated"
	ErrCodeHostStopped          WireErrorCode = "host_stopped"
	ErrCodeShareEnded           WireErrorCode = "share_ended"
	ErrCodeRoomNotFound         WireErrorCode = "room_not_found"
	ErrCodeBadRequest           WireErrorCode = "bad_request"
	ErrCodeGuestDenied          WireErrorCode = "guest_denied"
)

// WireEnvelope is the outer WebSocket JSON message envelope.
// Notice DocumentCipher is opaque encrypted bytes; relays forward and store it blindly.
type WireEnvelope struct {
	Type           WireMessageType     `json:"type"`
	Seq            uint64              `json:"seq,omitempty"`
	RoomID         string              `json:"roomId,omitempty"`
	PeerID         string              `json:"peerId,omitempty"`
	KeyEpoch       uint64              `json:"keyEpoch,omitempty"`
	SentAtUnixMs   int64               `json:"sentAtUnixMs,omitempty"`
	CipherPayload  []byte              `json:"cipherPayload,omitempty"`  // AES-256-GCM ciphertext (never plaintext)
	PlainStateVec  []byte              `json:"plainStateVec,omitempty"`  // CRDT state vector (clocks only, zero text)
	EncryptedItems [][]byte            `json:"encryptedItems,omitempty"` // batch of ciphertext updates / snapshot chunks
	Hello          *HelloPayload       `json:"hello,omitempty"`
	HelloAck       *HelloAck           `json:"helloAck,omitempty"`
	Error          *ErrorPayload       `json:"error,omitempty"`
	RotateKey      *RotatePayload      `json:"rotateKey,omitempty"`
	Policy         *RoomPolicyPayload  `json:"policy,omitempty"`
	RoleChanged    *RoleChangedPayload `json:"roleChanged,omitempty"`
	PeerInfo       *PeerInfoPayload    `json:"peerInfo,omitempty"`
}

type HelloPayload struct {
	ProtocolMin    string               `json:"protocolMin"`
	ProtocolMax    string               `json:"protocolMax"`
	ClientVersion  string               `json:"clientVersion"`
	RoomID         string               `json:"roomId"`
	PeerID         string               `json:"peerId"`
	GuestID        string               `json:"guestId,omitempty"`
	GuestToken     string               `json:"guestToken,omitempty"`
	DeviceHint     string               `json:"deviceHint,omitempty"`
	AuthToken      string               `json:"authToken"`           // base64/hex of EditToken or ViewToken (never E2EEKey)
	EditTokenHash  string               `json:"editTokenHash"`       // SHA256(EditToken) set when creating/initializing room
	ViewTokenHash  string               `json:"viewTokenHash"`       // SHA256(ViewToken) set when creating/initializing room
	HostToken      string               `json:"hostToken,omitempty"` // private per-session credential, never in an invite
	CreateIfAbsent bool                 `json:"createIfAbsent"`      // host/first writer can initialize missing room
	RequestedRole  RoomRole             `json:"requestedRole"`
	DefaultRole    RoomRole             `json:"defaultRole,omitempty"` // host-configured default role for guests
	GuestRules     map[string]GuestRule `json:"guestRules,omitempty"`  // host-configured per-guest rules
	NoteTitleHint  string               `json:"noteTitleHint,omitempty"`
}

type RoomPolicyPayload struct {
	DefaultRole RoomRole             `json:"defaultRole,omitempty"`
	GuestRules  map[string]GuestRule `json:"guestRules,omitempty"`
	KickPeerID  string               `json:"kickPeerId,omitempty"`
	KickGuestID string               `json:"kickGuestId,omitempty"`
	KickReason  string               `json:"kickReason,omitempty"`
}

type RoleChangedPayload struct {
	Role   RoomRole `json:"role"`
	Reason string   `json:"reason,omitempty"`
}

type PeerInfoPayload struct {
	PeerID        string   `json:"peerId"`
	GuestID       string   `json:"guestId,omitempty"`
	GuestAuthHash string   `json:"guestAuthHash,omitempty"`
	DeviceHint    string   `json:"deviceHint,omitempty"`
	Role          RoomRole `json:"role"`
}

type HelloAck struct {
	Accepted           bool              `json:"accepted"`
	WebClient          bool              `json:"webClient"`
	WebEditor          bool              `json:"webEditor"`
	BlockPreviews      bool              `json:"blockPreviews"`
	NegotiatedProtocol string            `json:"negotiatedProtocol"`
	ServerVersion      string            `json:"serverVersion"`
	ServerMinProtocol  string            `json:"serverMinProtocol"`
	ServerMaxProtocol  string            `json:"serverMaxProtocol"`
	RoomID             string            `json:"roomId"`
	Role               RoomRole          `json:"role"`
	KeyEpoch           uint64            `json:"keyEpoch"`
	HasSnapshot        bool              `json:"hasSnapshot"`
	EncryptedSnapshot  []byte            `json:"encryptedSnapshot,omitempty"`
	EncryptedUpdates   [][]byte          `json:"encryptedUpdates,omitempty"`
	EncryptedManifest  []byte            `json:"encryptedManifest,omitempty"`
	OnlinePeerIDs      []string          `json:"onlinePeerIds,omitempty"`
	OnlinePeers        []PeerInfoPayload `json:"onlinePeers,omitempty"`
}

type ErrorPayload struct {
	Code              WireErrorCode `json:"code"`
	Message           string        `json:"message"`
	ServerMinProtocol string        `json:"serverMinProtocol,omitempty"`
	ServerMaxProtocol string        `json:"serverMaxProtocol,omitempty"`
	CanFallbackRead   bool          `json:"canFallbackRead,omitempty"`
}

type RotatePayload struct {
	NewKeyEpoch      uint64 `json:"newKeyEpoch"`
	NewEditTokenHash string `json:"newEditTokenHash"`
	NewViewTokenHash string `json:"newViewTokenHash"`
	ReencryptedState []byte `json:"reencryptedState"`
}

// AwarenessPayload is encrypted with E2EEKey inside MsgAwareness before reaching relay!
type AwarenessPayload struct {
	PeerID        string   `json:"peerId"`
	GuestID       string   `json:"guestId,omitempty"`
	Name          string   `json:"name"`
	ColorHex      string   `json:"colorHex"`
	Role          RoomRole `json:"role"`
	BlockIdx      int      `json:"blockIdx"`
	FocusOffset   int      `json:"focusOffset"` // rune offset inside block
	AnchorIdx     int      `json:"anchorIdx"`
	AnchorOff     int      `json:"anchorOff"`
	CaretRelPos   []byte   `json:"caretRelPos,omitempty"` // Yjs RelativePosition in whole MD
	Target        string   `json:"target,omitempty"`
	SelRelPos     []byte   `json:"selRelPos,omitempty"`
	Editing       bool     `json:"editing,omitempty"`
	EditingAtMs   int64    `json:"editingAtMs,omitempty"`
	Activity      string   `json:"activity,omitempty"`
	ActiveRelPath string   `json:"activeRelPath,omitempty"`
	UpdatedAtMs   int64    `json:"updatedAtMs"`
}

// PeerCursor exposes decoded live collaborator info for rendering avatars & editor carets.
type PeerCursor struct {
	PeerID                 string
	GuestID                string
	DeviceHint             string
	Name                   string
	ColorHex               string
	Role                   RoomRole
	BlockIdx               int
	FocusOffset            int
	AnchorIdx              int
	AnchorOff              int
	caretRelPos, selRelPos []byte // Resolved against the current document when painting.
	Target                 string
	Editing                bool
	EditingAt              time.Time
	Activity               string
	ActiveRelPath          string
	IsSelf                 bool
	LastSeen               time.Time
}

// IsActivelyEditing reports whether this collaborator is currently typing or modifying content.
func (p PeerCursor) IsActivelyEditing(now time.Time) bool {
	if !p.Editing {
		return false
	}
	if p.EditingAt.IsZero() {
		return now.Sub(p.LastSeen) <= 3500*time.Millisecond
	}
	return now.Sub(p.EditingAt) <= 3200*time.Millisecond
}

// CollaboratorPalette lists accessible high-contrast cursor colors paired with Ocean Paper.
var CollaboratorPalette = []string{
	"#3b82f6", // 海蓝
	"#10b981", // 翡翠
	"#f97316", // 珊瑚橙
	"#8b5cf6", // 紫罗兰
	"#ec4899", // 玫红
	"#06b6d4", // 青碧
	"#eab308", // 琥珀
}

func PickCollaboratorColor(peerID string) string {
	if peerID == "" {
		return CollaboratorPalette[0]
	}
	var sum uint32
	for i := 0; i < len(peerID); i++ {
		sum = sum*31 + uint32(peerID[i])
	}
	return CollaboratorPalette[int(sum)%len(CollaboratorPalette)]
}

// DefaultNickname resolves a sensible Chinese-friendly default peer name without accounts.
func DefaultNickname() string {
	if v := strings.TrimSpace(os.Getenv("USER")); v != "" {
		return v
	}
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		return u.Username
	}
	if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
		return strings.Split(h, ".")[0]
	}
	return theme.Tr("协作者", "Collaborator")
}

// CollabLink represents a browser invitation or a native Block deep link.
type CollabLink struct {
	Raw       string
	ServerURL string
	RoomID    string
	NoteTitle string
	Secret    string
	Role      RoomRole
	Scope     string
}

// BuildInviteURL keeps the whole invitation in the fragment. HTTP receives only /collab/.
func BuildInviteURL(serverURL, roomID, noteTitle, secret string, role RoomRole) string {
	frag := url.Values{}
	frag.Set("room", roomID)
	if title := strings.TrimSpace(noteTitle); title != "" {
		frag.Set("name", title)
	}
	frag.Set("key", secret)
	if role != "" {
		frag.Set("role", string(role))
	}
	return NormalizeHTTPBaseURL(serverURL) + "/collab/#" + frag.Encode()
}

// BuildFolderInviteURL creates a folder-scoped collaboration invitation link.
func BuildFolderInviteURL(serverURL, roomID, folderName, secret string, role RoomRole) string {
	frag := url.Values{}
	frag.Set("room", roomID)
	if title := strings.TrimSpace(folderName); title != "" {
		frag.Set("name", title)
	}
	frag.Set("key", secret)
	if role != "" {
		frag.Set("role", string(role))
	}
	frag.Set("scope", ScopeFolder)
	return NormalizeHTTPBaseURL(serverURL) + "/collab/#" + frag.Encode()
}

// ParseCollabURL also accepts block://collab and blockmd://collab links from older clients.
func ParseCollabURL(raw string) (CollabLink, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return CollabLink{}, errors.New(theme.Tr("邀请链接不能为空", "Invite link is required"))
	}
	u, err := url.Parse(raw)
	if err != nil {
		return CollabLink{}, fmt.Errorf(theme.Tr("邀请链接格式无效：%w", "The invite link is invalid: %w"), err)
	}
	scheme := strings.ToLower(u.Scheme)
	q := u.Query()
	frag, _ := url.ParseQuery(u.EscapedFragment())
	switch {
	case (scheme == "http" || scheme == "https") && strings.HasSuffix(u.Path, "/collab/"):
		u.Path = strings.TrimSuffix(u.Path, "/collab/")
		u.Fragment, u.RawFragment = "", ""
		q.Set("server", u.String())
		q.Set("room", frag.Get("room"))
		q.Set("name", frag.Get("name"))
	case (scheme == "block" || scheme == "blockmd") && strings.EqualFold(u.Host, "collab"):
	default:
		return CollabLink{}, errors.New(theme.Tr("不是有效的 Block 协同邀请链接", "That isn’t a Block invite link"))
	}
	server := NormalizeHTTPBaseURL(q.Get("server"))
	room := strings.TrimSpace(q.Get("room"))
	secret := strings.TrimSpace(frag.Get("key"))
	if secret == "" {
		secret = strings.TrimSpace(q.Get("key"))
	}
	role := RoomRole(strings.TrimSpace(frag.Get("role")))
	if role != RoleView {
		role = RoleEdit
	}
	if strings.HasPrefix(secret, readOnlySecretPrefix) {
		role = RoleView
	}
	if _, err := sanitizeRoomComponent(room); err != nil || secret == "" {
		return CollabLink{}, errors.New(theme.Tr("邀请链接不完整，请让发起人重新复制", "The invite link is incomplete. Ask the host to copy it again"))
	}
	if _, err := validateServer(q.Get("server"), true); err != nil {
		return CollabLink{}, err
	}
	return CollabLink{
		Raw:       raw,
		ServerURL: server,
		RoomID:    room,
		NoteTitle: strings.TrimSpace(q.Get("name")),
		Secret:    secret,
		Role:      role,
		Scope:     strings.TrimSpace(frag.Get("scope")),
	}, nil
}

// PublicServerURL accepts only a TLS endpoint. Plain HTTP is reserved for local invites.
func PublicServerURL(raw string) (string, error) { return validateServer(raw, false) }

func validateServer(raw string, allowLocal bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.RawPath == "" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme == "https" || (allowLocal && u.Scheme == "http" && (ip.IsPrivate() || ip.IsLoopback())) {
			return NormalizeHTTPBaseURL(u.String()), nil
		}
	}
	return "", errors.New(theme.Tr("请填写以 https:// 开头的自部署服务地址", "Enter a self-hosted server address that starts with https://"))
}

// NormalizeHTTPBaseURL normalizes http(s)/ws(s)/host:port inputs into canonical http:// or https:// base URL.
func NormalizeHTTPBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "ws://"):
		s = "http://" + s[5:]
	case strings.HasPrefix(lower, "wss://"):
		s = "https://" + s[6:]
	case !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://"):
		if strings.HasPrefix(lower, "127.0.0.1") || strings.HasPrefix(lower, "localhost") || isPrivateOrIPLiteral(s) {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return s
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/")
}

// ToWebSocketURL converts an http(s) base URL to a ws(s) /ws endpoint URL.
func ToWebSocketURL(baseURL string) (string, error) {
	norm := NormalizeHTTPBaseURL(baseURL)
	if norm == "" {
		return "", errors.New(theme.Tr("服务器地址不能为空", "Server address is required"))
	}
	u, err := url.Parse(norm)
	if err != nil || u.Host == "" {
		return "", errors.New(theme.Tr("服务器地址格式无效", "The server address is invalid"))
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf(theme.Tr("不支持的协议：%s", "Unsupported protocol: %s"), u.Scheme)
	}
	basePath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(basePath, "/ws") {
		u.Path = basePath + "/ws"
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func isPrivateOrIPLiteral(hostPort string) bool {
	host := hostPort
	if h, _, err := net.SplitHostPort(strings.Split(hostPort, "/")[0]); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return net.ParseIP(host) != nil
}

// NegotiateProtocol compares client [min,max] with server [min,max] using semver major.minor.
func NegotiateProtocol(cMin, cMax, sMin, sMax string) (agreed string, ok bool) {
	cMinN, err1 := parseSemverMinor(cMin)
	cMaxN, err2 := parseSemverMinor(cMax)
	sMinN, err3 := parseSemverMinor(sMin)
	sMaxN, err4 := parseSemverMinor(sMax)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return "", false
	}
	if cMinN[0] != sMaxN[0] && sMinN[0] != cMaxN[0] && (cMaxN[0] < sMinN[0] || sMaxN[0] < cMinN[0]) {
		return "", false
	}
	low := cMinN
	if compareSemver(sMinN, low) > 0 {
		low = sMinN
	}
	high := cMaxN
	if compareSemver(sMaxN, high) < 0 {
		high = sMaxN
	}
	if compareSemver(low, high) > 0 {
		return "", false
	}
	return fmt.Sprintf("%d.%d", high[0], high[1]), true
}

func parseSemverMinor(v string) ([2]int, error) {
	var res [2]int
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return res, errors.New("bad version")
	}
	var maj, min int
	if _, err := fmt.Sscanf(parts[0], "%d", &maj); err != nil {
		return res, err
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &min); err != nil {
		return res, err
	}
	return [2]int{maj, min}, nil
}

func compareSemver(a, b [2]int) int {
	if a[0] != b[0] {
		if a[0] < b[0] {
			return -1
		}
		return 1
	}
	if a[1] != b[1] {
		if a[1] < b[1] {
			return -1
		}
		return 1
	}
	return 0
}

// HealthResponse is returned by GET /health on both Plan 1 host and Plan 2 relay.
type HealthResponse struct {
	Status      string `json:"status"`
	Service     string `json:"service"`
	Version     string `json:"version"`
	ProtocolMin string `json:"protocolMin"`
	ProtocolMax string `json:"protocolMax"`
	UptimeSec   int64  `json:"uptimeSec"`
	Mode        string `json:"mode"`
	TLSEnabled  bool   `json:"tlsEnabled"`
	WebClient   bool   `json:"webClient"`
}

// RoomSummary holds zero-knowledge room telemetry for the Admin panel (no plaintext).
type RoomSummary struct {
	RoomID        string    `json:"roomId"`
	OnlineCount   int       `json:"onlineCount"`
	CipherBytes   int64     `json:"cipherBytes"`
	UpdateCount   int       `json:"updateCount"`
	KeyEpoch      uint64    `json:"keyEpoch"`
	UpdatedAt     time.Time `json:"updatedAt"`
	NoteTitleHint string    `json:"noteTitleHint,omitempty"`
	Active        bool      `json:"active"`
}

// RelayOverview summarizes the relay state for Plan 2 Admin & Backup UI.
type RelayOverview struct {
	ServerURL   string        `json:"serverUrl"`
	UptimeSec   int64         `json:"uptimeSec"`
	ProtocolMin string        `json:"protocolMin"`
	ProtocolMax string        `json:"protocolMax"`
	ActiveConns int           `json:"activeConns"`
	RoomCount   int           `json:"roomCount"`
	TotalBytes  int64         `json:"totalBytes"`
	BackupDir   string        `json:"backupDir"`
	AutoBackup  bool          `json:"autoBackup"`
	Rooms       []RoomSummary `json:"rooms"`
}

// ServerProfile is a saved Plan 2 standalone server preset in client config.
type ServerProfile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	AdminToken string `json:"adminToken,omitempty"`
	LastRoomID string `json:"lastRoomId,omitempty"`
	Passcode   string `json:"passcode,omitempty"`
	AutoJoin   bool   `json:"autoJoin,omitempty"`
}

// ClientConfig persists user collab settings cleanly inside <AppDataDir>/collab.json.
type ClientConfig struct {
	Nickname        string          `json:"nickname"`
	DeviceSecret    string          `json:"deviceSecret,omitempty"`
	LANAutoDiscover bool            `json:"lanAutoDiscover"`
	E2EEEnabled     bool            `json:"e2eeEnabled"`
	LocalSnapshot   bool            `json:"localSnapshot"`
	PreferredPort   int             `json:"preferredPort"`
	SessionOnlyTun  bool            `json:"sessionOnlyTunnel"`
	AutoBackup      bool            `json:"autoBackup"`
	PublicEnabled   bool            `json:"publicEnabled,omitempty"`
	PublicServer    string          `json:"publicServer,omitempty"`
	DefaultRole     RoomRole        `json:"defaultRole,omitempty"`
	SavedServers    []ServerProfile `json:"savedServers,omitempty"`
}

func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		Nickname:        DefaultNickname(),
		LANAutoDiscover: true,
		E2EEEnabled:     true,
		LocalSnapshot:   true,
		PreferredPort:   DefaultRelayPort,
		SessionOnlyTun:  true,
		AutoBackup:      true,
		DefaultRole:     RoleEdit,
	}
}

// DiagnosticStepResult reports one stage of the 3-step speedtest or 4-step diagnostic tool.
type DiagnosticStepResult struct {
	Step      int    `json:"step"`
	Title     string `json:"title"`
	Status    string `json:"status"` // "pending", "running", "ok", "warn", "error"
	LatencyMs int64  `json:"latencyMs"`
	Detail    string `json:"detail"`
	Hint      string `json:"hint,omitempty"`
}

// DiagnosticReport aggregates the 4-step network + key + protocol check.
type DiagnosticReport struct {
	StartedAt   time.Time              `json:"startedAt"`
	CompletedAt time.Time              `json:"completedAt"`
	ServerURL   string                 `json:"serverUrl"`
	RoomID      string                 `json:"roomId"`
	Passed      bool                   `json:"passed"`
	FailedStep  int                    `json:"failedStep"`
	Summary     string                 `json:"summary"`
	TotalRTTMs  int64                  `json:"totalRttMs"`
	AgreedProto string                 `json:"agreedProto,omitempty"`
	Steps       []DiagnosticStepResult `json:"steps"`
}

func (r DiagnosticReport) FormatCopyReport() string {
	var sb strings.Builder
	sb.WriteString(theme.Tr("Block 实时协同连接诊断报告\n", "Block live collaboration diagnostics\n"))
	sb.WriteString(fmt.Sprintf(theme.Tr("时间：%s\n", "Time: %s\n"), r.StartedAt.Format("2006-01-02 15:04:05")))
	sb.WriteString(fmt.Sprintf(theme.Tr("服务地址：%s\n", "Server: %s\n"), r.ServerURL))
	if r.RoomID != "" {
		sb.WriteString(fmt.Sprintf(theme.Tr("房间 ID：%s\n", "Room ID: %s\n"), r.RoomID))
	}
	sb.WriteString(fmt.Sprintf(theme.Tr("结论：%s\n\n", "Result: %s\n\n"), r.Summary))
	for _, st := range r.Steps {
		icon := "○"
		switch st.Status {
		case "ok":
			icon = "✓"
		case "warn":
			icon = "!"
		case "error":
			icon = "✗"
		}
		sb.WriteString(fmt.Sprintf(theme.Tr("%s 步骤 %d：%s（%d ms）：%s\n", "%s Step %d: %s (%d ms): %s\n"), icon, st.Step, st.Title, st.LatencyMs, st.Detail))
		if st.Hint != "" {
			sb.WriteString(fmt.Sprintf(theme.Tr("  建议：%s\n", "  Tip: %s\n"), st.Hint))
		}
	}
	return sb.String()
}

// NoteRoomBinding links a local workspace note path to its active or cached room config.
type NoteRoomBinding struct {
	NotePath  string     `json:"notePath"`
	Mode      ServerMode `json:"mode"`
	ServerURL string     `json:"serverUrl"`
	RoomID    string     `json:"roomId"`
	Secret    string     `json:"secret"`
	Role      RoomRole   `json:"role"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

func RoomCacheDir(dataDir string) string {
	return filepath.Join(dataDir, "collab")
}

// Helper for marshaling envelope safely
func marshalEnvelope(env WireEnvelope) ([]byte, error) {
	return json.Marshal(env)
}

func unmarshalEnvelope(data []byte) (WireEnvelope, error) {
	var env WireEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return WireEnvelope{}, err
	}
	return env, nil
}
