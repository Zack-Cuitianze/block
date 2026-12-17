package collab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"block/internal/files"
	"block/internal/theme"
)

// Manager coordinates Plan 1 (embedded host + tunnels), Plan 2 (standalone server connect & admin),
// active RoomClients per note path, and persistent config inside AppDataDir.
type Manager struct {
	mu      sync.RWMutex
	dataDir string
	version string
	cfg     ClientConfig

	hostServer      *RelayServer
	hostAdminSecret string
	lanAddrs        []string
	tunnels         *TunnelManager

	clientsByPath map[string]*RoomClient
	foldersByPath map[string]*RoomClient
	guests        map[string]GuestRecord
	callbacks     RoomClientCallbacks
	closed        atomic.Bool
}

func NewManager(dataDir, version string, callbacks RoomClientCallbacks) *Manager {
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	m := &Manager{
		dataDir:       dataDir,
		version:       version,
		cfg:           DefaultClientConfig(),
		clientsByPath: make(map[string]*RoomClient),
		foldersByPath: make(map[string]*RoomClient),
		guests:        make(map[string]GuestRecord),
	}
	m.callbacks = RoomClientCallbacks{
		OnRemoteMarkdown: callbacks.OnRemoteMarkdown,
		OnStateChanged:   callbacks.OnStateChanged,
		OnAwareness:      callbacks.OnAwareness,
		OnNotification:   callbacks.OnNotification,
		OnFolderOpen:     callbacks.OnFolderOpen,
		OnPeerSeen: func(rc *RoomClient, peerID, guestID, authHash, selfName, deviceHint, colorHex string) {
			if guestID != "" {
				if _, ok := m.RememberGuest(guestID, authHash, selfName, deviceHint, colorHex); !ok && rc != nil {
					rc.KickPeer(peerID, "", "访客身份校验失败")
					return
				}
			}
			if callbacks.OnPeerSeen != nil {
				callbacks.OnPeerSeen(rc, peerID, guestID, authHash, selfName, deviceHint, colorHex)
			}
		},
	}
	m.tunnels = NewTunnelManager(func() {
		if !m.closed.Load() && m.callbacks.OnStateChanged != nil {
			m.callbacks.OnStateChanged("", "")
		}
	})
	m.loadConfig()
	m.ensureDeviceSecret()
	m.loadGuests()
	m.tunnels.SetSessionOnly(m.cfg.SessionOnlyTun)
	return m
}

func (m *Manager) ensureDeviceSecret() {
	m.mu.Lock()
	if strings.TrimSpace(m.cfg.DeviceSecret) == "" {
		m.cfg.DeviceSecret = GenerateDeviceSecret()
		if err := m.saveConfigLocked(); err != nil {
			files.LogWarnf("collab: save device secret failed: %v", err)
		}
	}
	m.mu.Unlock()
}

func (m *Manager) LocalGuestIdentity() (guestID, guestToken string) {
	m.mu.RLock()
	sec := m.cfg.DeviceSecret
	m.mu.RUnlock()
	if strings.TrimSpace(sec) == "" {
		m.ensureDeviceSecret()
		m.mu.RLock()
		sec = m.cfg.DeviceSecret
		m.mu.RUnlock()
	}
	gid, tok, _ := DeriveGuestIdentity(sec)
	return gid, tok
}

func (m *Manager) Shutdown() {
	m.closed.Store(true)
	m.mu.Lock()
	clients := make([]*RoomClient, 0, len(m.clientsByPath)+len(m.foldersByPath))
	for _, c := range m.clientsByPath {
		clients = append(clients, c)
	}
	for _, c := range m.foldersByPath {
		clients = append(clients, c)
	}
	clear(m.clientsByPath)
	clear(m.foldersByPath)
	srv := m.hostServer
	m.hostServer = nil
	m.mu.Unlock()

	for _, c := range clients {
		c.Close()
	}
	if m.tunnels != nil {
		m.tunnels.Stop()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Stop(ctx)
		cancel()
	}
}

func (m *Manager) configPath() string {
	return filepath.Join(m.dataDir, "collab", "config.json")
}

func (m *Manager) loadConfig() {
	if m.dataDir == "" {
		return
	}
	raw, err := os.ReadFile(m.configPath())
	if err != nil {
		return
	}
	var loaded ClientConfig
	if json.Unmarshal(raw, &loaded) != nil {
		return
	}
	if loaded.Nickname == "" {
		loaded.Nickname = DefaultNickname()
	}
	if loaded.PreferredPort <= 0 {
		loaded.PreferredPort = DefaultRelayPort
	}
	if loaded.DefaultRole != RoleView {
		loaded.DefaultRole = RoleEdit
	}
	if len(loaded.SavedServers) == 0 {
		loaded.SavedServers = DefaultClientConfig().SavedServers
	}
	m.mu.Lock()
	m.cfg = loaded
	m.mu.Unlock()
}

func (m *Manager) saveConfigLocked() error {
	if m.dataDir == "" {
		return errors.New(theme.Tr("没有可用的设置目录", "No settings folder is available"))
	}
	raw, err := json.MarshalIndent(m.cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomic(m.configPath(), raw, 0o600)
}

// SaveAccess changes only the default route. It never starts a share by itself.
func (m *Manager) SaveAccess(enabled bool, server string) error {
	if enabled {
		base, err := PublicServerURL(server)
		if err != nil {
			return err
		}
		server = base
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.cfg
	m.cfg.PublicEnabled = enabled
	if enabled {
		m.cfg.PublicServer = server
	}
	if err := m.saveConfigLocked(); err != nil {
		m.cfg = old
		return err
	}
	return nil
}

func (m *Manager) HostedNotes() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var paths []string
	for path, rc := range m.clientsByPath {
		if rc.mode != ModePlan1Guest {
			paths = append(paths, path)
		}
	}
	return paths
}

func (m *Manager) DefaultRole() RoomRole {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cfg.DefaultRole == RoleView {
		return RoleView
	}
	return RoleEdit
}

func (m *Manager) SetDefaultRole(role RoomRole) {
	if role != RoleView {
		role = RoleEdit
	}
	m.UpdateConfig(func(c *ClientConfig) {
		c.DefaultRole = role
	})
}

func (m *Manager) Config() ClientConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cp := m.cfg
	cp.SavedServers = append([]ServerProfile(nil), m.cfg.SavedServers...)
	return cp
}

func (m *Manager) UpdateConfig(fn func(*ClientConfig)) {
	m.mu.Lock()
	fn(&m.cfg)
	sessOnly := m.cfg.SessionOnlyTun
	if err := m.saveConfigLocked(); err != nil {
		files.LogWarnf("collab: save config failed: %v", err)
	}
	m.mu.Unlock()
	if m.tunnels != nil {
		m.tunnels.SetSessionOnly(sessOnly)
	}
}

// ClientForNote returns the active RoomClient attached to notePath, if any.
func (m *Manager) ClientForNote(notePath string) *RoomClient {
	if notePath == "" {
		return nil
	}
	clean := filepath.Clean(notePath)
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.clientsByPath[clean]
}

// RebindNotePath updates the note path mapping when a file is renamed or saved from draft.
func (m *Manager) RebindNotePath(oldPath, newPath, newTitle string) {
	if oldPath == "" || newPath == "" {
		return
	}
	cOld := filepath.Clean(oldPath)
	cNew := filepath.Clean(newPath)
	m.mu.Lock()
	c := m.clientsByPath[cOld]
	if c != nil && cOld != cNew {
		delete(m.clientsByPath, cOld)
		m.clientsByPath[cNew] = c
	}
	m.mu.Unlock()
	if c != nil {
		c.SetNotePath(cNew, newTitle)
	}
}

// StopNoteCollab stops sharing or disconnects from the note's collaborative session.
func (m *Manager) StopNoteCollab(notePath string) {
	clean := filepath.Clean(notePath)
	m.mu.Lock()
	c := m.clientsByPath[clean]
	delete(m.clientsByPath, clean)
	remaining := len(m.clientsByPath) + len(m.foldersByPath)
	srv := m.hostServer
	stopServer := srv != nil && c != nil && c.mode == ModePlan1Host
	for _, other := range m.clientsByPath {
		if other.mode == ModePlan1Host {
			stopServer = false
			break
		}
	}
	if stopServer {
		for _, other := range m.foldersByPath {
			if other.mode == ModePlan1Host {
				stopServer = false
				break
			}
		}
	}
	if stopServer {
		m.hostServer = nil
		m.lanAddrs = nil
	}
	m.mu.Unlock()

	if c != nil {
		if c.mode == ModePlan1Host && srv != nil {
			srv.EndRoom(c.roomID)
		}
		c.Close()
	}
	if stopServer {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = srv.Stop(ctx)
		cancel()
	}
	// If no Plan 1 host notes remain active, cleanly stop external tunnel if sessionOnly
	if remaining == 0 && m.tunnels != nil && m.tunnels.SessionOnly() {
		m.tunnels.Stop()
	}
	if m.callbacks.OnStateChanged != nil {
		m.callbacks.OnStateChanged(clean, "")
	}
}

func (m *Manager) ensurePlan1HostLocked() (*RelayServer, string, error) {
	if m.closed.Load() {
		return nil, "", errors.New(theme.Tr("协同已关闭", "Collaboration is off"))
	}
	if m.hostServer != nil {
		return m.hostServer, m.hostAdminSecret, nil
	}
	port := m.cfg.PreferredPort
	if port <= 0 {
		port = DefaultRelayPort
	}
	adminSecret := GenerateHostAdminSecret()
	srv, err := NewRelayServer(RelayConfig{
		ListenAddr: fmt.Sprintf("0.0.0.0:%d", port),
		DataDir:    filepath.Join(m.dataDir, "collab-host"),
		AdminToken: adminSecret,
		Mode:       "embedded",
		Version:    m.version,
		AutoBackup: m.cfg.AutoBackup,
	})
	if err != nil {
		return nil, "", err
	}
	if err := srv.Start(); err != nil {
		// Retry on OS-assigned ephemeral port if preferred port is occupied
		srv2, err2 := NewRelayServer(RelayConfig{
			ListenAddr: "0.0.0.0:0",
			DataDir:    filepath.Join(m.dataDir, "collab-host"),
			AdminToken: adminSecret,
			Mode:       "embedded",
			Version:    m.version,
			AutoBackup: m.cfg.AutoBackup,
		})
		if err2 != nil {
			return nil, "", err
		}
		if errStart := srv2.Start(); errStart != nil {
			return nil, "", errStart
		}
		srv = srv2
	}
	m.hostServer = srv
	m.hostAdminSecret = adminSecret
	m.lanAddrs = DiscoverLANAddresses()
	return srv, adminSecret, nil
}

// HostStatus summarizes the local Plan 1 server + active tunnel state.
type HostStatus struct {
	Running     bool
	Port        int
	LocalURL    string
	LANURLs     []string
	Tunnel      TunnelStatus
	PreferredIP string
}

func (m *Manager) HostStatus(kind TunnelKind) HostStatus {
	m.mu.RLock()
	srv := m.hostServer
	lan := append([]string(nil), m.lanAddrs...)
	m.mu.RUnlock()

	var st HostStatus
	if srv != nil {
		st.Running = true
		st.Port = srv.Port()
		st.LocalURL = srv.LocalBaseURL()
		if len(lan) == 0 {
			lan = DiscoverLANAddresses()
		}
		for _, ip := range lan {
			st.LANURLs = append(st.LANURLs, fmt.Sprintf("http://%s:%d", ip, st.Port))
		}
		if len(lan) > 0 {
			st.PreferredIP = lan[0]
		}
	}
	if m.tunnels != nil {
		if kind == "" {
			k, _, _, _ := m.tunnels.ActiveInfo()
			kind = k
		}
		st.Tunnel = m.tunnels.DetectStatus(kind)
	}
	return st
}

// BestInviteServerURL never publishes a loopback address or a tunnel as a LAN invitation.
func (m *Manager) BestInviteServerURL(client *RoomClient) string {
	if client != nil {
		snap := client.Snapshot()
		if snap.Mode != ModePlan1Host {
			return snap.ServerURL
		}
	}
	m.mu.RLock()
	srv := m.hostServer
	m.mu.RUnlock()
	if srv != nil {
		if ips := DiscoverLANAddresses(); len(ips) > 0 {
			return fmt.Sprintf("http://%s:%d", ips[0], srv.Port())
		}
	}
	return ""
}

// StartPlan1Host starts or attaches a local Plan 1 host room for notePath and connects a host RoomClient.
func (m *Manager) StartPlan1Host(notePath, noteTitle, initialMD, customSecret string) (*RoomClient, error) {
	if notePath == "" {
		return nil, errors.New(theme.Tr("请先打开或保存一篇笔记", "Open or save a note first"))
	}
	clean := filepath.Clean(notePath)

	m.mu.Lock()
	if existing := m.clientsByPath[clean]; existing != nil {
		m.mu.Unlock()
		return existing, nil
	}
	srv, _, err := m.ensurePlan1HostLocked()
	nick := m.cfg.Nickname
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}

	roomID := GenerateRoomID()
	secret := strings.TrimSpace(customSecret)
	if secret == "" {
		secret = GeneratePasscode()
	}
	keys, err := DeriveRoomKeys(roomID, secret)
	if err != nil {
		return nil, err
	}

	rc := NewRoomClient(
		m.dataDir, clean, noteTitle,
		ModePlan1Host, srv.LocalBaseURL(), roomID, keys,
		nick, initialMD, m.callbacks,
	)
	rc.SetDefaultRole(m.DefaultRole())
	rc.SetGuestRules(m.GuestRulesSnapshot())

	return m.attach(clean, rc, true)
}

func (m *Manager) attach(path string, rc *RoomClient, host bool) (*RoomClient, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed.Load() || m.clientsByPath[path] != nil {
		rc.cancel()
		return nil, errors.New(theme.Tr("当前协同状态已变化，请重试", "The session changed. Try again"))
	}
	m.clientsByPath[path] = rc
	rc.Start(host)
	return rc, nil
}

// StartShare always creates a fresh invitation, never reviving a previously shared room.
func (m *Manager) StartShare(path, title, markdown string) (*RoomClient, error) {
	return m.StartShareWithRole(path, title, markdown, m.DefaultRole())
}

// StartShareWithRole starts a note share using a specific default guest role.
func (m *Manager) StartShareWithRole(path, title, markdown string, defaultRole RoomRole) (*RoomClient, error) {
	if defaultRole != RoleView {
		defaultRole = RoleEdit
	}
	cfg := m.Config()
	if !cfg.PublicEnabled {
		if len(DiscoverLANAddresses()) == 0 {
			return nil, errors.New(theme.Tr("请连接局域网后重试", "Connect to a local network and try again"))
		}
		rc, err := m.StartPlan1Host(path, title, markdown, "")
		if err == nil && rc != nil {
			rc.SetDefaultRole(defaultRole)
		}
		return rc, err
	}
	base, err := PublicServerURL(cfg.PublicServer)
	if err != nil {
		return nil, err
	}
	id := GenerateRoomID()
	keys, err := DeriveRoomKeys(id, GeneratePasscode())
	if err != nil {
		return nil, err
	}
	clean := filepath.Clean(path)
	rc := NewRoomClient(m.dataDir, clean, title, ModePlan2Connect, base, id, keys, cfg.Nickname, markdown, m.callbacks)
	rc.SetDefaultRole(defaultRole)
	rc.SetGuestRules(m.GuestRulesSnapshot())
	return m.attach(clean, rc, true)
}

func (m *Manager) FolderClient(dirPath string) *RoomClient {
	if dirPath == "" {
		return nil
	}
	clean := filepath.Clean(dirPath)
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.foldersByPath[clean]
}

func (m *Manager) HostedFolders() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.foldersByPath))
	for p := range m.foldersByPath {
		out = append(out, p)
	}
	return out
}

func (m *Manager) RebindFolderPath(oldDir, newDir, newName string) {
	if oldDir == "" || newDir == "" {
		return
	}
	cOld := filepath.Clean(oldDir)
	cNew := filepath.Clean(newDir)
	m.mu.Lock()
	c := m.foldersByPath[cOld]
	if c != nil && cOld != cNew {
		delete(m.foldersByPath, cOld)
		m.foldersByPath[cNew] = c
	}
	m.mu.Unlock()
	if c != nil {
		c.SetNotePath(cNew, newName)
	}
}

// StartFolderShare creates a fresh folder root room supporting on-demand child note collaboration.
func (m *Manager) StartFolderShare(dirPath, dirName string) (*RoomClient, error) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" {
		return nil, errors.New(theme.Tr("文件夹路径不能为空", "Folder path is required"))
	}
	if dirName == "" {
		dirName = filepath.Base(clean)
	}
	m.mu.RLock()
	if existing := m.foldersByPath[clean]; existing != nil {
		m.mu.RUnlock()
		return existing, nil
	}
	m.mu.RUnlock()

	cfg := m.Config()
	roomID := GenerateFolderRoomID()
	keys, err := DeriveRoomKeys(roomID, GeneratePasscode())
	if err != nil {
		return nil, err
	}

	var mode ServerMode
	var serverURL string
	if !cfg.PublicEnabled {
		if len(DiscoverLANAddresses()) == 0 {
			return nil, errors.New(theme.Tr("请连接局域网后重试", "Connect to a local network and try again"))
		}
		m.mu.Lock()
		srv, _, sErr := m.ensurePlan1HostLocked()
		m.mu.Unlock()
		if sErr != nil {
			return nil, sErr
		}
		mode = ModePlan1Host
		serverURL = srv.LocalBaseURL()
	} else {
		base, bErr := PublicServerURL(cfg.PublicServer)
		if bErr != nil {
			return nil, bErr
		}
		mode = ModePlan2Connect
		serverURL = base
	}

	rc := NewRoomClient(m.dataDir, clean, dirName, mode, serverURL, roomID, keys, cfg.Nickname, "", m.callbacks)
	rc.SetFolderMode(true)
	rc.SetDefaultRole(m.DefaultRole())
	rc.SetGuestRules(m.GuestRulesSnapshot())

	m.mu.Lock()
	if m.closed.Load() || m.foldersByPath[clean] != nil {
		m.mu.Unlock()
		rc.cancel()
		return nil, errors.New(theme.Tr("当前协同状态已变化，请重试", "The session changed. Try again"))
	}
	m.foldersByPath[clean] = rc
	m.mu.Unlock()

	rc.Start(true)
	return rc, nil
}

// StopFolderShare ends the folder root room and tears down the embedded relay if idle.
func (m *Manager) StopFolderShare(dirPath string) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" {
		return
	}
	m.mu.Lock()
	c := m.foldersByPath[clean]
	delete(m.foldersByPath, clean)
	remaining := len(m.clientsByPath) + len(m.foldersByPath)
	srv := m.hostServer
	stopServer := srv != nil && c != nil && c.mode == ModePlan1Host
	for _, other := range m.clientsByPath {
		if other.mode == ModePlan1Host {
			stopServer = false
			break
		}
	}
	if stopServer {
		for _, other := range m.foldersByPath {
			if other.mode == ModePlan1Host {
				stopServer = false
				break
			}
		}
	}
	if stopServer {
		m.hostServer = nil
		m.lanAddrs = nil
	}
	m.mu.Unlock()

	if c != nil {
		if c.mode == ModePlan1Host && srv != nil {
			srv.EndRoom(c.roomID)
		}
		c.Close()
	}
	if stopServer {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = srv.Stop(ctx)
		cancel()
	}
	if remaining == 0 && m.tunnels != nil && m.tunnels.SessionOnly() {
		m.tunnels.Stop()
	}
	if m.callbacks.OnStateChanged != nil {
		m.callbacks.OnStateChanged(clean, "")
	}
}

// BuildFolderInviteURL builds a folder-scoped invite URL for a hosted folder room.
func (m *Manager) BuildFolderInviteURL(client *RoomClient, role RoomRole) string {
	if client == nil {
		return ""
	}
	snap := client.Snapshot()
	if snap.Phase != PhaseConnected || snap.Mode == ModePlan1Guest {
		return ""
	}
	serverURL := m.BestInviteServerURL(client)
	if serverURL == "" {
		return ""
	}
	if role == "" {
		role = snap.DefaultRole
	}
	if role != RoleView {
		role = RoleEdit
	}
	secret := snap.Secret
	if role == RoleView {
		client.mu.RLock()
		secret = client.keys.ReadOnlySecret()
		client.mu.RUnlock()
	}
	return BuildFolderInviteURL(serverURL, snap.RoomID, snap.NoteTitle, secret, role)
}

// ConnectPlan2 joins or initializes a room on a user-deployed standalone Plan 2 server.
func (m *Manager) ConnectPlan2(notePath, noteTitle, serverURL, roomID, secret, initialMD string, createIfAbsent bool) (*RoomClient, error) {
	if notePath == "" {
		return nil, errors.New(theme.Tr("请先打开一篇用于协同的笔记", "Open a note to share first"))
	}
	clean := filepath.Clean(notePath)
	baseURL := NormalizeHTTPBaseURL(serverURL)
	if baseURL == "" {
		return nil, errors.New(theme.Tr("服务器地址不能为空", "Server address is required"))
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		roomID = GenerateRoomID()
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		secret = GeneratePasscode()
	}
	keys, err := DeriveRoomKeys(roomID, secret)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if old := m.clientsByPath[clean]; old != nil {
		old.Close()
	}
	nick := m.cfg.Nickname
	m.mu.Unlock()

	rc := NewRoomClient(
		m.dataDir, clean, noteTitle,
		ModePlan2Connect, baseURL, roomID, keys,
		nick, initialMD, m.callbacks,
	)
	m.mu.Lock()
	m.clientsByPath[clean] = rc
	// Remember server profile URL/room cleanly (never logging secrets in URL)
	updated := false
	for i := range m.cfg.SavedServers {
		if NormalizeHTTPBaseURL(m.cfg.SavedServers[i].URL) == baseURL {
			m.cfg.SavedServers[i].LastRoomID = roomID
			updated = true
			break
		}
	}
	if !updated {
		m.cfg.SavedServers = append(m.cfg.SavedServers, ServerProfile{
			ID:         fmt.Sprintf("srv-%d", time.Now().UnixMilli()),
			Name:       strings.TrimPrefix(strings.TrimPrefix(baseURL, "https://"), "http://"),
			URL:        baseURL,
			LastRoomID: roomID,
		})
	}
	m.saveConfigLocked()
	m.mu.Unlock()

	rc.Start(createIfAbsent)
	return rc, nil
}

// JoinInviteLink connects as a guest (Plan 1 Guest or Plan 2 Guest) from a parsed block://collab link.
func (m *Manager) JoinInviteLink(notePath, noteTitle string, link CollabLink, overrideSecret, nickname string) (*RoomClient, error) {
	if notePath == "" {
		return nil, errors.New(theme.Tr("目标笔记路径不能为空", "Note path is required"))
	}
	clean := filepath.Clean(notePath)
	secret := strings.TrimSpace(overrideSecret)
	if secret == "" {
		secret = link.Secret
	}
	keys, err := DeriveRoomKeys(link.RoomID, secret)
	if err != nil {
		return nil, err
	}
	if link.Role == RoleView {
		keys.Role = RoleView
	}

	m.mu.Lock()
	if strings.TrimSpace(nickname) != "" {
		m.cfg.Nickname = strings.TrimSpace(nickname)
		m.saveConfigLocked()
	}
	nick := m.cfg.Nickname
	m.mu.Unlock()

	mode := ModePlan1Guest
	rc := NewRoomClient(
		m.dataDir, clean, noteTitle,
		mode, link.ServerURL, link.RoomID, keys,
		nick, "", m.callbacks,
	)
	gid, gtok := m.LocalGuestIdentity()
	rc.SetGuestIdentity(gid, gtok, "Block 桌面端")
	return m.attach(clean, rc, false)
}

// StartTunnel starts Tailscale or Cloudflare external tunnel pointing to Plan 1 host port.
func (m *Manager) StartTunnel(kind TunnelKind) error {
	m.mu.Lock()
	srv, _, err := m.ensurePlan1HostLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.tunnels.Start(kind, srv.Port())
}

func (m *Manager) StopTunnel() {
	if m.tunnels != nil {
		m.tunnels.Stop()
	}
}

func (m *Manager) TunnelManager() *TunnelManager {
	return m.tunnels
}

// BuildInviteURL returns a browser invitation for the active client and selected role.
func (m *Manager) BuildInviteURL(client *RoomClient, role RoomRole) string {
	if client == nil {
		return ""
	}
	snap := client.Snapshot()
	if snap.Phase != PhaseConnected || snap.Mode == ModePlan1Guest {
		return ""
	}
	serverURL := m.BestInviteServerURL(client)
	if serverURL == "" {
		return ""
	}
	if role == "" {
		role = snap.DefaultRole
	}
	if role != RoleView {
		role = RoleEdit
	}
	secret := snap.Secret
	if role == RoleView {
		client.mu.RLock()
		secret = client.keys.ReadOnlySecret()
		client.mu.RUnlock()
	}
	return BuildInviteURL(serverURL, snap.RoomID, snap.NoteTitle, secret, role)
}

// FetchAdminOverview loads zero-knowledge server overview either from the local Plan 1 server
// or over HTTP from a remote Plan 2 server.
func (m *Manager) FetchAdminOverview(ctx context.Context, serverURL, adminToken string) (RelayOverview, error) {
	m.mu.RLock()
	localSrv := m.hostServer
	m.mu.RUnlock()

	base := NormalizeHTTPBaseURL(serverURL)
	if localSrv != nil && (base == "" || base == NormalizeHTTPBaseURL(localSrv.LocalBaseURL())) {
		return localSrv.Overview(localSrv.LocalBaseURL()), nil
	}
	if base == "" {
		return RelayOverview{}, errors.New(theme.Tr("服务器地址不能为空", "Server address is required"))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/admin/overview", nil)
	if err != nil {
		return RelayOverview{}, err
	}
	if strings.TrimSpace(adminToken) != "" {
		req.Header.Set("X-Block-Admin-Token", strings.TrimSpace(adminToken))
	}
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return RelayOverview{}, errors.New(friendlyNetErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return RelayOverview{}, errors.New(theme.Tr("管理密钥（Admin Token）无效或未填写", "The admin token is missing or invalid"))
	}
	if resp.StatusCode != http.StatusOK {
		return RelayOverview{}, fmt.Errorf(theme.Tr("服务器返回异常状态 HTTP %d", "The server returned HTTP %d"), resp.StatusCode)
	}
	var ov RelayOverview
	if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil {
		return RelayOverview{}, err
	}
	if ov.ServerURL == "" {
		ov.ServerURL = base
	}
	return ov, nil
}

// TriggerSnapshotCleanup runs stale encrypted snapshot cleanup locally or via HTTP API.
func (m *Manager) TriggerSnapshotCleanup(ctx context.Context, serverURL, adminToken string) (removed int, freed int64, err error) {
	m.mu.RLock()
	localSrv := m.hostServer
	m.mu.RUnlock()

	base := NormalizeHTTPBaseURL(serverURL)
	if localSrv != nil && (base == "" || base == NormalizeHTTPBaseURL(localSrv.LocalBaseURL())) {
		return localSrv.CleanupSnapshots(24 * time.Hour)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/admin/cleanup", nil)
	if err != nil {
		return 0, 0, err
	}
	if strings.TrimSpace(adminToken) != "" {
		req.Header.Set("X-Block-Admin-Token", strings.TrimSpace(adminToken))
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return 0, 0, errors.New(friendlyNetErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return 0, 0, errors.New(theme.Tr("管理密钥无效", "The admin token is invalid"))
	}
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf(theme.Tr("清理失败：HTTP %d", "Cleanup failed: HTTP %d"), resp.StatusCode)
	}
	var out struct {
		RemovedRooms int   `json:"removedRooms"`
		FreedBytes   int64 `json:"freedBytes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, 0, err
	}
	return out.RemovedRooms, out.FreedBytes, nil
}

// DownloadEncryptedBackup downloads the encrypted .tar.gz backup bundle to destPath.
func (m *Manager) DownloadEncryptedBackup(ctx context.Context, serverURL, adminToken, destPath string) (int64, error) {
	m.mu.RLock()
	localSrv := m.hostServer
	m.mu.RUnlock()

	base := NormalizeHTTPBaseURL(serverURL)
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(destPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	if localSrv != nil && (base == "" || base == NormalizeHTTPBaseURL(localSrv.LocalBaseURL())) {
		if err := localSrv.store.ExportEncryptedBackup(f); err != nil {
			return 0, err
		}
		info, _ := f.Stat()
		if info != nil {
			return info.Size(), nil
		}
		return 0, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/admin/backup", nil)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(adminToken) != "" {
		req.Header.Set("X-Block-Admin-Token", strings.TrimSpace(adminToken))
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return 0, errors.New(friendlyNetErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return 0, errors.New(theme.Tr("管理密钥无效，无法导出备份", "The admin token is invalid, so the backup can’t be exported"))
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf(theme.Tr("导出备份失败：HTTP %d", "Backup export failed: HTTP %d"), resp.StatusCode)
	}
	return io.Copy(f, resp.Body)
}

// DeploySnippets returns copyable one-click deployment scripts matching Plan2Deploy.dc.html.
type DeploySnippets struct {
	DockerCmd  string
	BinaryCmd  string
	ComposeYML string
}

func BuildDeploySnippets(port int, domain, adminToken string) DeploySnippets {
	if port <= 0 {
		port = DefaultRelayPort
	}
	if strings.TrimSpace(domain) == "" {
		domain = "collab.example.com"
	}
	if strings.TrimSpace(adminToken) == "" {
		adminToken = "change-me-admin-token"
	}
	docker := fmt.Sprintf(
		"docker run -d --name block-relay --restart unless-stopped \\\n  -p %d:%d \\\n  -v block_relay_data:/data \\\n  -e BLOCK_DOMAIN=%s \\\n  -e BLOCK_ADMIN_TOKEN=%s \\\n  ghcr.io/block-notes/block-relay:latest",
		port, port, domain, adminToken,
	)
	binary := fmt.Sprintf(
		"./block --relay --listen 0.0.0.0:%d --data ./block-relay-data \\\n  --domain %s --admin-token %s",
		port, domain, adminToken,
	)
	compose := fmt.Sprintf(
		"services:\n  block-relay:\n    image: ghcr.io/block-notes/block-relay:latest\n    restart: unless-stopped\n    ports:\n      - \"%d:%d\"\n    environment:\n      BLOCK_LISTEN: \"0.0.0.0:%d\"\n      BLOCK_DATA: \"/data\"\n      BLOCK_DOMAIN: \"%s\"\n      BLOCK_ADMIN_TOKEN: \"%s\"\n    volumes:\n      - ./relay-data:/data\n    healthcheck:\n      test: [\"CMD\", \"wget\", \"-qO-\", \"http://127.0.0.1:%d/health\"]\n      interval: 30s\n      timeout: 5s\n      retries: 3\n",
		port, port, port, domain, adminToken, port,
	)
	return DeploySnippets{
		DockerCmd:  docker,
		BinaryCmd:  binary,
		ComposeYML: compose,
	}
}
