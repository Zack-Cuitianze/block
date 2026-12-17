package collab

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"block/internal/files"
	"block/internal/theme"
	"github.com/gorilla/websocket"
)

type RoomClientCallbacks struct {
	OnRemoteMarkdown func(notePath, roomID, markdown string)
	OnStateChanged   func(notePath, roomID string)
	OnAwareness      func(notePath, roomID string)
	OnNotification   func(message, tone string)
	OnPeerSeen       func(roomClient *RoomClient, peerID, guestID, authHash, selfName, deviceHint, colorHex string)
	OnFolderOpen     func(roomClient *RoomClient, peerID string, seq uint64, relPath string)
}

type cachedClientState struct {
	RoomID        string    `json:"roomId"`
	KeyEpoch      uint64    `json:"keyEpoch"`
	BaseSnapCrypt []byte    `json:"baseSnapCrypt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// RoomClient manages one collaborative note's CRDT doc, E2EE encryption,
// WebSocket transport, awareness, and offline/backoff reconnect lifecycle.
type RoomClient struct {
	mu sync.RWMutex

	notePath    string
	noteTitle   string
	dataDir     string
	mode        ServerMode
	serverURL   string
	roomID      string
	keys        RoomKeys
	defaultRole RoomRole
	guestRules  map[string]GuestRule
	keyEpoch    uint64
	peerID      string
	guestID     string
	guestToken  string
	deviceHint  string
	nickname    string
	colorHex    string

	crdt          *CRDTDocument
	hasLocalSeed  bool   // initial Markdown or restored cache may contain offline changes
	baseStateSnap []byte // S0 Yjs binary snapshot aligned with disk Markdown for 3-way fork merges
	diskRev       uint64 // protected with baseStateSnap by mu

	// Serialize cache writers so an older snapshot can never land last.
	cacheMu    sync.Mutex
	cacheRev   uint64
	cacheEpoch uint64

	phase             ConnectionPhase
	lastError         string
	agreedProto       string
	serverMinProto    string
	serverMaxProto    string
	rttMs             int64
	pendingOfflineOps int
	reconnectAttempt  int
	reconnectStarted  time.Time
	lastConnectedAt   time.Time
	lastSyncAt        time.Time
	lastProbeAt       time.Time
	hostOffline       bool
	lanUnavailable    bool
	needsCompact      bool

	ws              *websocket.Conn
	sendCh          chan []byte
	peers           map[string]PeerCursor
	presence        []byte
	lastPresence    *AwarenessPayload
	lastEditSentAt  time.Time
	isFolder        bool
	folderManifest  []byte
	previewProvider PreviewProvider
	previewSeq      uint64
	previewPending  map[uint64]chan []byte

	callbacks RoomClientCallbacks
	ctx       context.Context
	cancel    context.CancelFunc
	wakeCh    chan struct{}
}

func NewRoomClient(
	dataDir, notePath, noteTitle string,
	mode ServerMode,
	serverURL, roomID string,
	keys RoomKeys,
	nickname, initialMD string,
	callbacks RoomClientCallbacks,
) *RoomClient {
	var pid [6]byte
	_, _ = rand.Read(pid[:])
	peerID := "peer-" + hex.EncodeToString(pid[:])
	cid := randomCRDTClientID()
	crdtDoc := NewCRDTDocument(cid, initialMD)
	baseSnap := crdtDoc.SnapshotState()

	ctx, cancel := context.WithCancel(context.Background())
	if nickname == "" {
		nickname = DefaultNickname()
	}

	rc := &RoomClient{
		notePath:      notePath,
		noteTitle:     noteTitle,
		dataDir:       dataDir,
		mode:          mode,
		serverURL:     NormalizeHTTPBaseURL(serverURL),
		roomID:        roomID,
		keys:          keys,
		defaultRole:   RoleEdit,
		guestRules:    make(map[string]GuestRule),
		keyEpoch:      1,
		peerID:        peerID,
		nickname:      nickname,
		colorHex:      PickCollaboratorColor(peerID),
		crdt:          crdtDoc,
		baseStateSnap: baseSnap,
		hasLocalSeed:  initialMD != "",
		phase:         PhaseConnecting,
		peers:         make(map[string]PeerCursor),
		callbacks:     callbacks,
		ctx:           ctx,
		cancel:        cancel,
		wakeCh:        make(chan struct{}, 1),
	}
	rc.loadLocalCache()
	return rc
}

func (rc *RoomClient) Start(createIfAbsent bool) {
	var hostToken string
	if createIfAbsent {
		// This credential lives only as long as this share. It is unrelated to the link key.
		hostToken = GenerateHostAdminSecret()
	}
	go rc.connectionLoop(hostToken)
}

func (rc *RoomClient) Close() {
	rc.mu.Lock()
	ws := rc.ws
	rc.ws = nil
	rc.sendCh = nil
	rc.phase = PhaseDisconnected
	rc.cancel()
	rc.mu.Unlock()
	if ws != nil {
		if rc.mode != ModePlan1Guest {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeShareEnded, ""), time.Now().Add(500*time.Millisecond))
		}
		_ = ws.Close()
	}
	rc.persistLocalCache()
}

func (rc *RoomClient) RetryNow() {
	rc.mu.Lock()
	rc.reconnectAttempt = 0
	rc.reconnectStarted = time.Time{}
	rc.hostOffline = false
	if rc.phase == PhaseReconnectStop || rc.phase == PhaseHostOffline || rc.phase == PhaseError {
		rc.phase = PhaseConnecting
	}
	rc.mu.Unlock()
	select {
	case rc.wakeCh <- struct{}{}:
	default:
	}
	rc.notifyStateChanged()
}

func (rc *RoomClient) cacheFilePath() string {
	if rc.dataDir == "" {
		return ""
	}
	safeID, err := sanitizeRoomComponent(rc.roomID)
	if err != nil {
		return ""
	}
	return filepath.Join(rc.dataDir, "collab", "client-cache", safeID+".json")
}

func (rc *RoomClient) persistLocalCache() {
	if rc.dataDir == "" {
		return
	}
	rc.cacheMu.Lock()
	defer rc.cacheMu.Unlock()
	rc.mu.RLock()
	keys, epoch := rc.keys, rc.keyEpoch
	rc.mu.RUnlock()

	known := rc.cacheRev
	if epoch != rc.cacheEpoch {
		known = 0
	}
	snap, rev := rc.crdt.snapshotSince(known)
	if snap == nil {
		return
	}
	p := rc.cacheFilePath()
	if p == "" {
		return
	}
	enc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("cache:"+rc.roomID), snap)
	if err != nil {
		files.LogWarnf("collab: encrypt local cache failed (room=%s): %v", rc.roomID, err)
		return
	}
	item := cachedClientState{
		RoomID:        rc.roomID,
		KeyEpoch:      epoch,
		BaseSnapCrypt: enc,
		UpdatedAt:     time.Now().UTC(),
	}
	raw, err := json.Marshal(item)
	if err != nil {
		files.LogWarnf("collab: marshal local cache failed (room=%s): %v", rc.roomID, err)
		return
	}
	if err := writeFileAtomic(p, raw, 0o600); err != nil {
		files.LogWarnf("collab: write local cache failed (room=%s): %v", rc.roomID, err)
		return
	}
	rc.cacheRev, rc.cacheEpoch = rev, epoch
}

func (rc *RoomClient) loadLocalCache() {
	p := rc.cacheFilePath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var item cachedClientState
	if json.Unmarshal(raw, &item) != nil || len(item.BaseSnapCrypt) == 0 {
		return
	}
	rc.mu.RLock()
	keys := rc.keys
	rc.mu.RUnlock()
	epoch, snap, err := DecryptPayload(keys.E2EEKey, []byte("cache:"+rc.roomID), item.BaseSnapCrypt)
	if err != nil || len(snap) == 0 {
		return
	}
	if err := rc.crdt.LoadSnapshot(snap); err == nil {
		rc.mu.Lock()
		if epoch > rc.keyEpoch {
			rc.keyEpoch = epoch
		}
		rc.baseStateSnap = snap
		rc.hasLocalSeed = true
		rc.mu.Unlock()
	}
}

// StatusSnapshot returns a copy of live connection telemetry safe for UI rendering.
type ClientSnapshot struct {
	NotePath          string
	NoteTitle         string
	Mode              ServerMode
	ServerURL         string
	RoomID            string
	Role              RoomRole
	DefaultRole       RoomRole
	SafetyCode        string
	Secret            string
	KeyEpoch          uint64
	PeerID            string
	Nickname          string
	ColorHex          string
	Phase             ConnectionPhase
	LastError         string
	AgreedProto       string
	ServerMinProto    string
	ServerMaxProto    string
	RTTMs             int64
	PendingOfflineOps int
	ReconnectAttempt  int
	LastSyncAt        time.Time
	LastProbeAt       time.Time
	HostOffline       bool
	Peers             []PeerCursor
}

func (rc *RoomClient) Snapshot() ClientSnapshot {
	rc.mu.RLock()
	defer rc.mu.RUnlock()

	now := time.Now()
	peers := make([]PeerCursor, 0, len(rc.peers)+1)
	peers = append(peers, PeerCursor{
		PeerID:     rc.peerID,
		GuestID:    rc.guestID,
		DeviceHint: rc.deviceHint,
		Name:       rc.nickname,
		ColorHex:   rc.colorHex,
		Role:       rc.keys.Role,
		IsSelf:     true,
		LastSeen:   now,
	})
	for _, p := range rc.peers {
		if now.Sub(p.LastSeen) > 45*time.Second {
			continue
		}
		peers = append(peers, p)
	}
	phase := rc.phase
	if phase == PhaseConnected && rc.lanUnavailable {
		phase = PhaseHostOffline
	}
	return ClientSnapshot{
		NotePath:          rc.notePath,
		NoteTitle:         rc.noteTitle,
		Mode:              rc.mode,
		ServerURL:         rc.serverURL,
		RoomID:            rc.roomID,
		Role:              rc.keys.Role,
		DefaultRole:       rc.defaultRole,
		SafetyCode:        rc.keys.SafetyCode,
		Secret:            rc.keys.Secret,
		KeyEpoch:          rc.keyEpoch,
		PeerID:            rc.peerID,
		Nickname:          rc.nickname,
		ColorHex:          rc.colorHex,
		Phase:             phase,
		LastError:         rc.lastError,
		AgreedProto:       rc.agreedProto,
		ServerMinProto:    rc.serverMinProto,
		ServerMaxProto:    rc.serverMaxProto,
		RTTMs:             rc.rttMs,
		PendingOfflineOps: rc.pendingOfflineOps,
		ReconnectAttempt:  rc.reconnectAttempt,
		LastSyncAt:        rc.lastSyncAt,
		LastProbeAt:       rc.lastProbeAt,
		HostOffline:       rc.hostOffline,
		Peers:             peers,
	}
}

func (rc *RoomClient) SetNotePath(newPath, newTitle string) {
	rc.mu.Lock()
	rc.notePath = newPath
	if newTitle != "" {
		rc.noteTitle = newTitle
	}
	rc.mu.Unlock()
}

func (rc *RoomClient) SetServerURL(newURL string) {
	rc.mu.Lock()
	rc.serverURL = NormalizeHTTPBaseURL(newURL)
	rc.mu.Unlock()
}

func (rc *RoomClient) SetNickname(name string) {
	name = sanitizeNickname(name)
	if name == "" {
		return
	}
	rc.mu.Lock()
	rc.nickname = name
	rc.mu.Unlock()
}

func (rc *RoomClient) SetGuestIdentity(guestID, guestToken, deviceHint string) {
	rc.mu.Lock()
	rc.guestID = sanitizeGuestID(guestID)
	rc.guestToken = strings.TrimSpace(guestToken)
	rc.deviceHint = strings.TrimSpace(deviceHint)
	rc.mu.Unlock()
}

func (rc *RoomClient) SetGuestRules(rules map[string]GuestRule) {
	rc.mu.Lock()
	if rc.mode == ModePlan1Guest {
		rc.mu.Unlock()
		return
	}
	rc.guestRules = make(map[string]GuestRule, len(rules))
	for id, r := range rules {
		if sid := sanitizeGuestID(id); sid != "" {
			rc.guestRules[sid] = r
		}
	}
	roomID := rc.roomID
	peerID := rc.peerID
	epoch := rc.keyEpoch
	phase := rc.phase
	sendRules := make(map[string]GuestRule, len(rc.guestRules))
	for k, v := range rc.guestRules {
		sendRules[k] = v
	}
	rc.mu.Unlock()
	if phase == PhaseConnected && len(sendRules) > 0 {
		rc.trySendEnvelope(WireEnvelope{
			Type:     MsgRoomPolicy,
			RoomID:   roomID,
			PeerID:   peerID,
			KeyEpoch: epoch,
			Policy:   &RoomPolicyPayload{GuestRules: sendRules},
		})
	}
}

func (rc *RoomClient) SetGuestRule(guestID string, rule GuestRule) {
	sid := sanitizeGuestID(guestID)
	if sid == "" {
		return
	}
	rc.mu.Lock()
	if rc.mode == ModePlan1Guest {
		rc.mu.Unlock()
		return
	}
	if rc.guestRules == nil {
		rc.guestRules = make(map[string]GuestRule)
	}
	if rule.Policy == "" {
		delete(rc.guestRules, sid)
	} else {
		rc.guestRules[sid] = rule
	}
	for pid, p := range rc.peers {
		if p.GuestID == sid {
			switch rule.Policy {
			case GuestPolicyEdit:
				p.Role = RoleEdit
				rc.peers[pid] = p
			case GuestPolicyView:
				p.Role = RoleView
				rc.peers[pid] = p
			case GuestPolicyFollow, "":
				p.Role = rc.defaultRole
				rc.peers[pid] = p
			}
		}
	}
	roomID := rc.roomID
	peerID := rc.peerID
	epoch := rc.keyEpoch
	rc.mu.Unlock()
	rc.trySendEnvelope(WireEnvelope{
		Type:     MsgRoomPolicy,
		RoomID:   roomID,
		PeerID:   peerID,
		KeyEpoch: epoch,
		Policy: &RoomPolicyPayload{
			GuestRules: map[string]GuestRule{sid: rule},
		},
	})
	rc.notifyStateChanged()
}

func (rc *RoomClient) KickPeer(targetPeerID, targetGuestID, reason string) {
	rc.mu.Lock()
	if rc.mode == ModePlan1Guest {
		rc.mu.Unlock()
		return
	}
	roomID := rc.roomID
	peerID := rc.peerID
	epoch := rc.keyEpoch
	if targetPeerID != "" {
		delete(rc.peers, targetPeerID)
	}
	if targetGuestID != "" {
		for pid, p := range rc.peers {
			if p.GuestID == targetGuestID {
				delete(rc.peers, pid)
			}
		}
	}
	rc.mu.Unlock()
	rc.trySendEnvelope(WireEnvelope{
		Type:     MsgRoomPolicy,
		RoomID:   roomID,
		PeerID:   peerID,
		KeyEpoch: epoch,
		Policy: &RoomPolicyPayload{
			KickPeerID:  targetPeerID,
			KickGuestID: targetGuestID,
			KickReason:  reason,
		},
	})
	rc.notifyStateChanged()
}

func (rc *RoomClient) SetFolderMode(enabled bool) {
	rc.mu.Lock()
	rc.isFolder = enabled
	rc.mu.Unlock()
}

func (rc *RoomClient) IsFolder() bool {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return rc.isFolder
}

// PublishFolderManifest encrypts and broadcasts the latest folder directory tree to guests.
func (rc *RoomClient) PublishFolderManifest(manifest FolderManifest) error {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	rc.mu.RLock()
	keys := rc.keys
	epoch := rc.keyEpoch
	roomID := rc.roomID
	peerID := rc.peerID
	rc.mu.RUnlock()

	enc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("folder:"+roomID), raw)
	if err != nil {
		return err
	}
	rc.mu.Lock()
	rc.folderManifest = enc
	rc.mu.Unlock()
	rc.trySendEnvelope(WireEnvelope{
		Type:          MsgFolderManifest,
		RoomID:        roomID,
		PeerID:        peerID,
		KeyEpoch:      epoch,
		CipherPayload: enc,
	})
	return nil
}

// SendFolderReady encrypts and returns child note room credentials to the requesting guest.
func (rc *RoomClient) SendFolderReady(targetPeerID string, seq uint64, resp FolderOpenResponse) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	rc.mu.RLock()
	keys := rc.keys
	epoch := rc.keyEpoch
	roomID := rc.roomID
	rc.mu.RUnlock()

	enc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("fready:"+targetPeerID+":"+roomID), raw)
	if err != nil {
		return err
	}
	rc.trySendEnvelope(WireEnvelope{
		Type:          MsgFolderReady,
		RoomID:        roomID,
		PeerID:        targetPeerID,
		KeyEpoch:      epoch,
		Seq:           seq,
		CipherPayload: enc,
	})
	return nil
}

func (rc *RoomClient) DefaultRole() RoomRole {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	if rc.defaultRole == RoleView {
		return RoleView
	}
	return RoleEdit
}

// SetDefaultRole updates the host's default guest role and pushes it live to the relay.
func (rc *RoomClient) SetDefaultRole(role RoomRole) {
	if role != RoleView {
		role = RoleEdit
	}
	rc.mu.Lock()
	if rc.mode == ModePlan1Guest {
		rc.mu.Unlock()
		return
	}
	changed := rc.defaultRole != role
	rc.defaultRole = role
	for pid, p := range rc.peers {
		if p.GuestID != "" {
			if r, ok := rc.guestRules[p.GuestID]; ok && (r.Policy == GuestPolicyEdit || r.Policy == GuestPolicyView) {
				continue
			}
		}
		p.Role = role
		rc.peers[pid] = p
	}
	roomID := rc.roomID
	peerID := rc.peerID
	epoch := rc.keyEpoch
	rc.mu.Unlock()
	if changed {
		rc.trySendEnvelope(WireEnvelope{
			Type:     MsgRoomPolicy,
			RoomID:   roomID,
			PeerID:   peerID,
			KeyEpoch: epoch,
			Policy:   &RoomPolicyPayload{DefaultRole: role},
		})
		rc.notifyStateChanged()
	}
}

func sanitizeNickname(s string) string {
	return strings.TrimSpace(s)
}

func (rc *RoomClient) Markdown() string {
	return rc.crdt.Markdown()
}

// PushLocalMarkdown commits a local editor change into the CRDT and encrypts/sends the delta.
func (rc *RoomClient) PushLocalMarkdown(md string) {
	rc.mu.RLock()
	role := rc.keys.Role
	keys := rc.keys
	epoch := rc.keyEpoch
	rc.mu.RUnlock()

	if role == RoleView {
		// Defensive guard: read-only sessions never broadcast local changes.
		return
	}
	update, changed := rc.crdt.CommitLocalMarkdown(md)
	if !changed || len(update) == 0 {
		return
	}
	enc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("sync:"+rc.roomID), update)
	if err != nil {
		return
	}
	rc.trySendEnvelope(WireEnvelope{
		Type: MsgSyncUpdate, RoomID: rc.roomID, PeerID: rc.peerID,
		KeyEpoch: epoch, CipherPayload: enc,
	})
	rc.persistLocalCache()
}

// MarkDiskSaved records the current CRDT snapshot as S0 aligned with the file written to disk.
func (rc *RoomClient) MarkDiskSaved() {
	// Capture S0 before waiting for an encrypted cache write. A peer can
	// edit the live document during that wait without changing the disk file.
	rc.mu.RLock()
	known := rc.diskRev
	rc.mu.RUnlock()
	if snap, rev := rc.crdt.snapshotSince(known); snap != nil {
		rc.mu.Lock()
		if rev > rc.diskRev {
			rc.baseStateSnap, rc.diskRev = snap, rev
		}
		rc.mu.Unlock()
	}
	rc.persistLocalCache()
}

// ForkAndMergeDisk merges an external disk edit into CRDT using base S0 and emits encrypted delta.
func (rc *RoomClient) ForkAndMergeDisk(diskMD string) (mergedMD string, changed bool, err error) {
	rc.mu.RLock()
	baseSnap := rc.baseStateSnap
	keys := rc.keys
	epoch := rc.keyEpoch
	rc.mu.RUnlock()

	if keys.Role == RoleView {
		return rc.crdt.Markdown(), false, nil
	}
	mergedMD, outUpdate, changed, err := rc.crdt.ForkAndMergeDisk(baseSnap, diskMD)
	if err != nil {
		return "", false, err
	}
	if len(outUpdate) > 0 {
		enc, encErr := EncryptPayload(keys.E2EEKey, epoch, []byte("sync:"+rc.roomID), outUpdate)
		if encErr == nil {
			rc.trySendEnvelope(WireEnvelope{
				Type: MsgSyncUpdate, RoomID: rc.roomID, PeerID: rc.peerID,
				KeyEpoch: epoch, CipherPayload: enc,
			})
		}
	}
	rc.MarkDiskSaved()
	return mergedMD, changed, nil
}

// ResolveSelection follows insertions and deletions made since the last presence packet.
func (rc *RoomClient) ResolveSelection(p PeerCursor) (anchor, head int, ok bool) {
	head, ok = rc.crdt.ResolveRelativeCursor(p.caretRelPos)
	if !ok {
		return 0, 0, false
	}
	anchor, found := rc.crdt.ResolveRelativeCursor(p.selRelPos)
	if !found {
		anchor = head
	}
	return anchor, head, true
}

// SendAwareness encrypts cursor & selection coordinates + relative position + live activity and broadcasts to peers.
func (rc *RoomClient) SendAwareness(blockIdx, focusOffset, anchorIdx, anchorOff, globalU16Caret, globalU16Anchor int, target string, editing bool, activity string) {
	rc.mu.RLock()
	phase := rc.phase
	keys := rc.keys
	epoch := rc.keyEpoch
	peerID := rc.peerID
	guestID := rc.guestID
	nick := rc.nickname
	colorHex := rc.colorHex
	rc.mu.RUnlock()

	if phase != PhaseConnected {
		return
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	ap := AwarenessPayload{
		PeerID:      peerID,
		GuestID:     guestID,
		Name:        nick,
		ColorHex:    colorHex,
		Role:        keys.Role,
		BlockIdx:    blockIdx,
		FocusOffset: focusOffset,
		AnchorIdx:   anchorIdx,
		AnchorOff:   anchorOff,
		Target:      target,
		Editing:     editing,
		Activity:    activity,
		UpdatedAtMs: nowMs,
	}
	if editing {
		ap.EditingAtMs = nowMs
	}
	if globalU16Caret >= 0 {
		ap.CaretRelPos = rc.crdt.EncodeRelativeCursor(globalU16Caret)
		ap.SelRelPos = rc.crdt.EncodeRelativeCursor(globalU16Anchor)
	}
	raw, err := json.Marshal(ap)
	if err != nil {
		return
	}
	enc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("aware:"+rc.roomID), raw)
	if err != nil {
		return
	}
	apCopy := ap
	rc.mu.Lock()
	rc.presence = enc
	rc.lastPresence = &apCopy
	if editing {
		rc.lastEditSentAt = now
	}
	rc.mu.Unlock()
	rc.trySendEnvelope(WireEnvelope{
		Type:          MsgAwareness,
		RoomID:        rc.roomID,
		PeerID:        peerID,
		KeyEpoch:      epoch,
		CipherPayload: enc,
	})
}

// SendFolderPresence broadcasts which note in a shared folder the local user is viewing or editing.
func (rc *RoomClient) SendFolderPresence(activeRelPath string, editing bool, activity string) {
	rc.mu.RLock()
	phase := rc.phase
	keys := rc.keys
	epoch := rc.keyEpoch
	peerID := rc.peerID
	guestID := rc.guestID
	nick := rc.nickname
	colorHex := rc.colorHex
	rc.mu.RUnlock()

	if phase != PhaseConnected {
		return
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	ap := AwarenessPayload{
		PeerID:        peerID,
		GuestID:       guestID,
		Name:          nick,
		ColorHex:      colorHex,
		Role:          keys.Role,
		Editing:       editing,
		Activity:      activity,
		ActiveRelPath: activeRelPath,
		UpdatedAtMs:   nowMs,
	}
	if editing {
		ap.EditingAtMs = nowMs
	}
	raw, err := json.Marshal(ap)
	if err != nil {
		return
	}
	enc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("aware:"+rc.roomID), raw)
	if err != nil {
		return
	}
	apCopy := ap
	rc.mu.Lock()
	rc.presence = enc
	rc.lastPresence = &apCopy
	if editing {
		rc.lastEditSentAt = now
	}
	rc.mu.Unlock()
	rc.trySendEnvelope(WireEnvelope{
		Type:          MsgAwareness,
		RoomID:        rc.roomID,
		PeerID:        peerID,
		KeyEpoch:      epoch,
		CipherPayload: enc,
	})
}

// RotatePasscode swaps to a new room passcode, bumps KeyEpoch, re-encrypts full CRDT state,
// pushes RotateKey to relay (revoking all existing invite links immediately), and saves local cache.
func (rc *RoomClient) RotatePasscode(newSecret string) (RoomKeys, error) {
	rc.mu.Lock()
	if rc.keys.Role != RoleEdit {
		rc.mu.Unlock()
		return RoomKeys{}, errors.New(theme.Tr("仅编辑权限或房主可重置访问密码", "Only the host or editors can reset the passcode"))
	}
	newKeys, err := DeriveRoomKeys(rc.roomID, newSecret)
	if err != nil {
		rc.mu.Unlock()
		return RoomKeys{}, err
	}
	newEpoch := rc.keyEpoch + 1
	rc.mu.Unlock()

	fullSnap := rc.crdt.SnapshotState()
	reencSnap, err := EncryptPayload(newKeys.E2EEKey, newEpoch, []byte("sync:"+rc.roomID), fullSnap)
	if err != nil {
		return RoomKeys{}, err
	}

	env := WireEnvelope{
		Type:     MsgRotateKey,
		RoomID:   rc.roomID,
		PeerID:   rc.peerID,
		KeyEpoch: newEpoch,
		RotateKey: &RotatePayload{
			NewKeyEpoch:      newEpoch,
			NewEditTokenHash: newKeys.EditTokenHash,
			NewViewTokenHash: newKeys.ViewTokenHash,
			ReencryptedState: reencSnap,
		},
	}

	rc.mu.Lock()
	rc.keys = newKeys
	rc.keyEpoch = newEpoch
	rc.mu.Unlock()

	_ = rc.trySendEnvelope(env)
	rc.persistLocalCache()
	rc.notifyStateChanged()
	return newKeys, nil
}

func (rc *RoomClient) trySendEnvelope(env WireEnvelope) bool {
	raw, err := marshalEnvelope(env)
	// Publish a failed sync under the same lock the handshake uses to
	// decide whether a joining guest has offline work to send.
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if env.Type == MsgSyncUpdate {
		rc.needsCompact = true
	}
	if err == nil && rc.sendCh != nil && rc.phase == PhaseConnected {
		select {
		case rc.sendCh <- raw:
			return true
		default:
		}
	}
	if env.Type == MsgSyncUpdate {
		rc.pendingOfflineOps++
	}
	return false
}

func (rc *RoomClient) connectionLoop(hostToken string) {
	for {
		if rc.ctx.Err() != nil {
			return
		}
		err, code := rc.connectAndServeOnce(hostToken)
		if rc.ctx.Err() != nil {
			return
		}
		// Terminal protocol or auth revocations do not auto-retry silently forever.
		if code == ErrCodeProtocolIncompatible || code == ErrCodeInvalidPasscode || code == ErrCodePasscodeRotated || code == ErrCodeShareEnded || code == ErrCodeRoomNotFound || code == ErrCodeGuestDenied {
			rc.notifyStateChanged()
			select {
			case <-rc.ctx.Done():
				return
			case <-rc.wakeCh:
				continue
			}
		}

		var wait time.Duration
		rc.mu.Lock()
		if code == ErrCodeHostStopped || (rc.mode == ModePlan1Guest && err != nil) {
			rc.hostOffline = true
			rc.phase = PhaseHostOffline
			rc.lastProbeAt = time.Now()
			rc.lastError = theme.Tr("房主当前离线，可继续本地编辑，系统将每 15 秒静默探测一次", "The host is offline. Keep editing locally; Block checks again every 15 seconds")
			wait = HostOfflineProbe
		} else {
			if rc.reconnectStarted.IsZero() {
				rc.reconnectStarted = time.Now()
			}
			elapsed := time.Since(rc.reconnectStarted)
			if elapsed >= MaxReconnectWindow && hostToken == "" {
				rc.phase = PhaseReconnectStop
				rc.lastError = theme.Tr("自动重连已达 3 分钟上限，请检查网络后手动重连（本地编辑与快照已安全保留）", "Couldn’t reconnect for 3 minutes. Check your network and reconnect manually. Your local edits are safe")
				rc.mu.Unlock()
				rc.notifyStateChanged()
				select {
				case <-rc.ctx.Done():
					return
				case <-rc.wakeCh:
					continue
				}
			}
			rc.phase = PhaseReconnecting
			idx := rc.reconnectAttempt
			if idx >= len(BackoffDurations) {
				idx = len(BackoffDurations) - 1
			}
			wait = BackoffDurations[idx]
			rc.reconnectAttempt++
			if err != nil {
				rc.lastError = friendlyNetErr(err)
			}
		}
		rc.mu.Unlock()
		rc.notifyStateChanged()

		timer := time.NewTimer(wait)
		select {
		case <-rc.ctx.Done():
			timer.Stop()
			return
		case <-rc.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (rc *RoomClient) connectAndServeOnce(hostToken string) (error, WireErrorCode) {
	rc.mu.RLock()
	serverURL := rc.serverURL
	roomID := rc.roomID
	keys := rc.keys
	peerID := rc.peerID
	guestID := rc.guestID
	guestToken := rc.guestToken
	deviceHint := rc.deviceHint
	defaultRole := rc.defaultRole
	var guestRules map[string]GuestRule
	if hostToken != "" && len(rc.guestRules) > 0 {
		guestRules = make(map[string]GuestRule, len(rc.guestRules))
		for k, v := range rc.guestRules {
			guestRules[k] = v
		}
	}
	rc.mu.RUnlock()

	wsURL, err := ToWebSocketURL(serverURL)
	if err != nil {
		rc.setPhaseError(PhaseError, err.Error())
		return err, ErrCodeBadRequest
	}

	dialCtx, cancel := context.WithTimeout(rc.ctx, 8*time.Second)
	dialer := websocket.Dialer{HandshakeTimeout: 6 * time.Second}
	ws, _, err := dialer.DialContext(dialCtx, wsURL, nil)
	cancel()
	if err != nil {
		return err, ""
	}
	defer ws.Close()
	ws.SetReadLimit(DefaultMaxMessageBytes)
	_ = ws.SetWriteDeadline(time.Now().Add(8 * time.Second))

	helloEnv := WireEnvelope{
		Type:   MsgHello,
		RoomID: roomID,
		PeerID: peerID,
		Hello: &HelloPayload{
			ProtocolMin:    ProtocolMinVersion,
			ProtocolMax:    ProtocolMaxVersion,
			ClientVersion:  "1.0",
			RoomID:         roomID,
			PeerID:         peerID,
			GuestID:        guestID,
			GuestToken:     guestToken,
			DeviceHint:     deviceHint,
			AuthToken:      base64.RawURLEncoding.EncodeToString(keys.ActiveAuthToken()),
			EditTokenHash:  keys.EditTokenHash,
			ViewTokenHash:  keys.ViewTokenHash,
			HostToken:      hostToken,
			CreateIfAbsent: hostToken != "",
			RequestedRole:  keys.Role,
			DefaultRole:    defaultRole,
			GuestRules:     guestRules,
		},
	}
	helloBytes, _ := marshalEnvelope(helloEnv)
	if err := ws.WriteMessage(websocket.TextMessage, helloBytes); err != nil {
		return err, ""
	}

	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, ackRaw, err := ws.ReadMessage()
	if err != nil {
		return err, ""
	}
	_ = ws.SetReadDeadline(time.Time{})

	ackEnv, err := unmarshalEnvelope(ackRaw)
	if err != nil {
		return err, ErrCodeBadRequest
	}
	if ackEnv.Type == MsgError && ackEnv.Error != nil {
		e := ackEnv.Error
		switch e.Code {
		case ErrCodeProtocolIncompatible:
			rc.mu.Lock()
			rc.phase = PhaseIncompatible
			rc.lastError = e.localizedMessage()
			rc.serverMinProto = e.ServerMinProtocol
			rc.serverMaxProto = e.ServerMaxProtocol
			rc.mu.Unlock()
		case ErrCodeInvalidPasscode, ErrCodePasscodeRotated, ErrCodeShareEnded, ErrCodeRoomNotFound, ErrCodeGuestDenied:
			rc.setPhaseError(PhaseRevoked, e.localizedMessage())
		default:
			rc.setPhaseError(PhaseError, e.localizedMessage())
		}
		return errors.New(e.localizedMessage()), e.Code
	}
	if ackEnv.Type != MsgHelloAck || ackEnv.HelloAck == nil || !ackEnv.HelloAck.Accepted {
		return errors.New(theme.Tr("服务端拒绝协同握手", "The server refused the connection")), ErrCodeBadRequest
	}
	ack := ackEnv.HelloAck
	if ack.NegotiatedProtocol != CurrentProtocolVersion || ack.RoomID != roomID || (hostToken != "" && (!ack.WebClient || !ack.WebEditor || !ack.BlockPreviews)) {
		err := errors.New(theme.Tr("请更新协同服务后重试", "Update the collaboration server and try again"))
		rc.setPhaseError(PhaseIncompatible, err.Error())
		return err, ErrCodeProtocolIncompatible
	}

	// Authenticate the whole batch before mutating the local document.
	updates := make([][]byte, 0, 1+len(ack.EncryptedUpdates))
	aad := []byte("sync:" + roomID)
	var remoteSnap []byte
	if ack.HasSnapshot && len(ack.EncryptedSnapshot) > 0 {
		_, remoteSnap, err = DecryptPayload(keys.E2EEKey, aad, ack.EncryptedSnapshot)
		if err != nil {
			rc.setPhaseError(PhaseRevoked, err.Error())
			return err, ErrCodeInvalidPasscode
		}
		updates = append(updates, remoteSnap)
	}
	for _, enc := range ack.EncryptedUpdates {
		_, update, err := DecryptPayload(keys.E2EEKey, aad, enc)
		if err != nil {
			rc.setPhaseError(PhaseRevoked, err.Error())
			return err, ErrCodeInvalidPasscode
		}
		updates = append(updates, update)
	}
	_, remoteChanged, err := rc.crdt.applyRemoteUpdates(updates)
	if err != nil {
		return err, ErrCodeBadRequest
	}

	sendCh := make(chan []byte, 256)
	rc.mu.Lock()
	if rc.ctx.Err() != nil {
		rc.mu.Unlock()
		return rc.ctx.Err(), ""
	}
	firstJoin := rc.lastConnectedAt.IsZero() && rc.mode == ModePlan1Guest
	notePath := rc.notePath
	rc.ws = ws
	rc.sendCh = sendCh
	rc.phase = PhaseConnected
	rc.lastError = ""
	rc.agreedProto = ack.NegotiatedProtocol
	rc.serverMinProto = ack.ServerMinProtocol
	rc.serverMaxProto = ack.ServerMaxProtocol
	rc.keyEpoch = ack.KeyEpoch
	rc.keys.Role = ack.Role
	rc.hostOffline = false
	rc.reconnectAttempt = 0
	rc.reconnectStarted = time.Time{}
	rc.lastConnectedAt = time.Now()
	rc.lastSyncAt = time.Now()
	wasOfflinePending := rc.pendingOfflineOps > 0
	freshGuest := firstJoin && !rc.hasLocalSeed && !wasOfflinePending
	rc.pendingOfflineOps = 0
	nowJoined := time.Now()
	for _, pi := range ack.OnlinePeers {
		if pi.PeerID == "" || pi.PeerID == peerID {
			continue
		}
		cur := rc.peers[pi.PeerID]
		cur.PeerID = pi.PeerID
		if pi.GuestID != "" {
			cur.GuestID = pi.GuestID
		}
		if pi.DeviceHint != "" {
			cur.DeviceHint = pi.DeviceHint
		}
		if pi.Role != "" {
			cur.Role = pi.Role
		}
		if cur.ColorHex == "" {
			cur.ColorHex = PickCollaboratorColor(pi.PeerID)
		}
		cur.LastSeen = nowJoined
		rc.peers[pi.PeerID] = cur
	}
	rc.mu.Unlock()

	if hostToken != "" && rc.callbacks.OnPeerSeen != nil {
		for _, pi := range ack.OnlinePeers {
			if pi.PeerID != "" && pi.PeerID != peerID {
				rc.callbacks.OnPeerSeen(rc, pi.PeerID, pi.GuestID, pi.GuestAuthHash, "", pi.DeviceHint, PickCollaboratorColor(pi.PeerID))
			}
		}
	}

	if (remoteChanged || firstJoin) && rc.callbacks.OnRemoteMarkdown != nil {
		rc.callbacks.OnRemoteMarkdown(notePath, rc.roomID, rc.crdt.Markdown())
	}
	if wasOfflinePending && rc.callbacks.OnNotification != nil {
		rc.callbacks.OnNotification(theme.Tr("重连成功，离线期间的编辑已自动无冲突合并", "Reconnected. Your offline edits were merged"), "success")
	}

	// A new guest has nothing to send back. On reconnect compare actual
	// CRDT state, never just text, so deletes and offline edits survive.
	rc.mu.RLock()
	isFolder := rc.isFolder
	cachedManifest := append([]byte(nil), rc.folderManifest...)
	rc.mu.RUnlock()

	if isFolder && hostToken != "" && len(cachedManifest) > 0 {
		if manMsg, mErr := marshalEnvelope(WireEnvelope{
			Type:          MsgFolderManifest,
			RoomID:        roomID,
			PeerID:        peerID,
			KeyEpoch:      ack.KeyEpoch,
			CipherPayload: cachedManifest,
		}); mErr == nil {
			sendCh <- manMsg
		}
	}

	if !isFolder && ack.Role == RoleEdit && !freshGuest {
		fullUpdate := rc.crdt.SnapshotState()
		if len(fullUpdate) > 0 && (hostToken != "" || !bytes.Equal(remoteSnap, fullUpdate)) {
			if enc, eErr := EncryptPayload(keys.E2EEKey, ack.KeyEpoch, []byte("sync:"+roomID), fullUpdate); eErr == nil {
				syncMsg, _ := marshalEnvelope(WireEnvelope{
					Type:          MsgSyncUpdate,
					RoomID:        roomID,
					PeerID:        peerID,
					KeyEpoch:      ack.KeyEpoch,
					CipherPayload: enc,
				})
				sendCh <- syncMsg
				if hostToken != "" && !ack.HasSnapshot {
					compactMsg, _ := marshalEnvelope(WireEnvelope{
						Type:          MsgCompactRoom,
						RoomID:        roomID,
						PeerID:        peerID,
						KeyEpoch:      ack.KeyEpoch,
						CipherPayload: enc,
					})
					sendCh <- compactMsg
				}
			}
		}
	}

	rc.SendAwareness(0, 0, 0, 0, -1, -1, "", false, "")
	rc.notifyStateChanged()

	connCtx, connCancel := context.WithCancel(rc.ctx)
	defer connCancel()

	// Writer + Ping + Periodic 30s Compaction goroutine
	go func() {
		pingTicker := time.NewTicker(10 * time.Second)
		defer pingTicker.Stop()
		// The relay only accepts compactions from the room host.
		var compact <-chan time.Time
		if hostToken != "" {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			compact = ticker.C
		}
		var pingSeq uint64
		for {
			select {
			case <-connCtx.Done():
				return
			case msg, ok := <-sendCh:
				if !ok {
					return
				}
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := ws.WriteMessage(websocket.TextMessage, msg); err != nil {
					_ = ws.Close()
					return
				}
			case <-pingTicker.C:
				// The embedded host keeps its loopback socket even when Wi-Fi drops.
				if rc.mode == ModePlan1Host {
					offline := len(DiscoverLANAddresses()) == 0
					rc.mu.Lock()
					changed := rc.lanUnavailable != offline
					rc.lanUnavailable = offline
					rc.mu.Unlock()
					if changed {
						rc.notifyStateChanged()
					}
				}
				rc.repeatPresence()
				pingSeq++
				pBytes, _ := marshalEnvelope(WireEnvelope{
					Type:         MsgPing,
					Seq:          pingSeq,
					SentAtUnixMs: time.Now().UnixMilli(),
				})
				_ = ws.SetWriteDeadline(time.Now().Add(8 * time.Second))
				if err := ws.WriteMessage(websocket.TextMessage, pBytes); err != nil {
					_ = ws.Close()
					return
				}
			case <-compact:
				rc.mu.Lock()
				needC := rc.needsCompact && rc.keys.Role == RoleEdit
				if needC {
					rc.needsCompact = false
				}
				k := rc.keys
				ep := rc.keyEpoch
				rc.mu.Unlock()
				if needC {
					snap := rc.crdt.SnapshotState()
					if enc, eErr := EncryptPayload(k.E2EEKey, ep, []byte("sync:"+roomID), snap); eErr == nil {
						cBytes, _ := marshalEnvelope(WireEnvelope{
							Type:          MsgCompactRoom,
							RoomID:        roomID,
							PeerID:        peerID,
							KeyEpoch:      ep,
							CipherPayload: enc,
						})
						select {
						case sendCh <- cBytes:
						default:
						}
					}
				}
			}
		}
	}()

	var previews chan WireEnvelope
	if hostToken != "" {
		previews = make(chan WireEnvelope, 64)
		go rc.servePreviews(connCtx, previews)
	}
	var exitCode WireErrorCode
	for {
		_ = ws.SetReadDeadline(time.Now().Add(heartbeatTimeout))
		_, raw, rErr := ws.ReadMessage()
		if rErr != nil {
			if websocket.IsCloseError(rErr, closeShareEnded) {
				rc.setPhaseError(PhaseRevoked, theme.Tr("发起人已结束协同", "The host ended the session"))
				exitCode = ErrCodeShareEnded
			}
			err = rErr
			break
		}
		env, uErr := unmarshalEnvelope(raw)
		if uErr != nil {
			continue
		}
		if env.Type == MsgPreviewRequest {
			select {
			case previews <- env:
			default:
			}
			continue
		}
		if env.Type == MsgPreview && hostToken == "" {
			rc.receivePreview(env)
			continue
		}
		code, terminal := rc.handleIncomingEnvelope(env)
		if terminal {
			exitCode = code
			err = errors.New(rc.Snapshot().LastError)
			break
		}
	}

	rc.mu.Lock()
	if rc.ws == ws {
		rc.ws = nil
		rc.sendCh = nil
		clear(rc.peers)
	}
	rc.mu.Unlock()
	return err, exitCode
}

func (rc *RoomClient) repeatPresence() {
	rc.mu.RLock()
	enc, epoch := rc.presence, rc.keyEpoch
	keys := rc.keys
	last := rc.lastPresence
	lastEdit := rc.lastEditSentAt
	rc.mu.RUnlock()
	if last != nil {
		ap := *last
		ap.UpdatedAtMs = time.Now().UnixMilli()
		if ap.Editing && time.Since(lastEdit) > 2600*time.Millisecond {
			ap.Editing = false
			ap.EditingAtMs = 0
		}
		if raw, err := json.Marshal(ap); err == nil {
			if reEnc, err := EncryptPayload(keys.E2EEKey, epoch, []byte("aware:"+rc.roomID), raw); err == nil {
				enc = reEnc
				rc.mu.Lock()
				rc.presence = reEnc
				apCopy := ap
				rc.lastPresence = &apCopy
				rc.mu.Unlock()
			}
		}
	}
	if len(enc) > 0 {
		rc.trySendEnvelope(WireEnvelope{Type: MsgAwareness, RoomID: rc.roomID, PeerID: rc.peerID, KeyEpoch: epoch, CipherPayload: enc})
	}
}

func (rc *RoomClient) handleIncomingEnvelope(env WireEnvelope) (WireErrorCode, bool) {
	switch env.Type {
	case MsgPong:
		if env.SentAtUnixMs > 0 {
			rtt := time.Now().UnixMilli() - env.SentAtUnixMs
			if rtt < 1 {
				rtt = 1
			}
			rc.mu.Lock()
			rc.rttMs = rtt
			rc.mu.Unlock()
		}

	case MsgSyncUpdate, MsgSyncStep2:
		if len(env.CipherPayload) == 0 {
			return "", false
		}
		rc.mu.RLock()
		keys := rc.keys
		notePath := rc.notePath
		rc.mu.RUnlock()

		_, plain, err := DecryptPayload(keys.E2EEKey, []byte("sync:"+rc.roomID), env.CipherPayload)
		if err != nil {
			return "", false
		}
		md, changed, aErr := rc.crdt.ApplyRemoteUpdate(plain)
		if aErr != nil {
			return "", false
		}
		rc.mu.Lock()
		rc.lastSyncAt = time.Now()
		rc.mu.Unlock()
		if changed && rc.callbacks.OnRemoteMarkdown != nil {
			rc.callbacks.OnRemoteMarkdown(notePath, rc.roomID, md)
		}
		rc.notifyStateChanged()

	case MsgFolderOpen:
		if len(env.CipherPayload) == 0 || env.PeerID == "" || env.PeerID == rc.peerID {
			return "", false
		}
		rc.mu.RLock()
		keys := rc.keys
		isHost := rc.mode != ModePlan1Guest && rc.isFolder
		rc.mu.RUnlock()
		if !isHost || rc.callbacks.OnFolderOpen == nil {
			return "", false
		}
		_, plain, err := DecryptPayload(keys.E2EEKey, []byte("fopen:"+rc.roomID), env.CipherPayload)
		if err != nil {
			return "", false
		}
		var req FolderOpenRequest
		if json.Unmarshal(plain, &req) != nil || strings.TrimSpace(req.RelPath) == "" {
			return "", false
		}
		go rc.callbacks.OnFolderOpen(rc, env.PeerID, env.Seq, req.RelPath)

	case MsgPeerJoined:
		if env.PeerInfo == nil || env.PeerInfo.PeerID == "" || env.PeerInfo.PeerID == rc.peerID {
			return "", false
		}
		pi := env.PeerInfo
		rc.mu.Lock()
		cur := rc.peers[pi.PeerID]
		cur.PeerID = pi.PeerID
		if pi.GuestID != "" {
			cur.GuestID = pi.GuestID
		}
		if pi.DeviceHint != "" {
			cur.DeviceHint = pi.DeviceHint
		}
		if pi.Role != "" {
			cur.Role = pi.Role
		}
		if cur.ColorHex == "" {
			cur.ColorHex = PickCollaboratorColor(pi.PeerID)
		}
		cur.LastSeen = time.Now()
		rc.peers[pi.PeerID] = cur
		notePath := rc.notePath
		isHost := rc.mode != ModePlan1Guest
		rc.mu.Unlock()
		if isHost && rc.callbacks.OnPeerSeen != nil {
			rc.callbacks.OnPeerSeen(rc, pi.PeerID, pi.GuestID, pi.GuestAuthHash, cur.Name, pi.DeviceHint, cur.ColorHex)
		}
		rc.repeatPresence()
		if rc.callbacks.OnAwareness != nil {
			rc.callbacks.OnAwareness(notePath, rc.roomID)
		}
		rc.notifyStateChanged()

	case MsgAwareness:
		if len(env.CipherPayload) == 0 {
			return "", false
		}
		rc.mu.RLock()
		keys := rc.keys
		notePath := rc.notePath
		isHost := rc.mode != ModePlan1Guest
		rc.mu.RUnlock()

		_, plain, err := DecryptPayload(keys.E2EEKey, []byte("aware:"+rc.roomID), env.CipherPayload)
		if err != nil {
			return "", false
		}
		var ap AwarenessPayload
		if json.Unmarshal(plain, &ap) != nil || ap.PeerID == "" || ap.PeerID == rc.peerID {
			return "", false
		}
		rc.mu.Lock()
		prev, known := rc.peers[ap.PeerID]
		guestID := prev.GuestID
		if guestID == "" {
			guestID = sanitizeGuestID(ap.GuestID)
		}
		deviceHint := prev.DeviceHint
		now := time.Now()
		var editingAt time.Time
		if ap.Editing {
			editingAt = now
		} else if !prev.EditingAt.IsZero() && now.Sub(prev.EditingAt) <= 3200*time.Millisecond && ap.EditingAtMs > 0 {
			editingAt = prev.EditingAt
		}
		activeRelPath := ap.ActiveRelPath
		if activeRelPath == "" && prev.ActiveRelPath != "" && !rc.isFolder {
			activeRelPath = prev.ActiveRelPath
		}
		rc.peers[ap.PeerID] = PeerCursor{
			PeerID:        ap.PeerID,
			GuestID:       guestID,
			DeviceHint:    deviceHint,
			Name:          ap.Name,
			ColorHex:      ap.ColorHex,
			Role:          ap.Role,
			BlockIdx:      ap.BlockIdx,
			FocusOffset:   ap.FocusOffset,
			AnchorIdx:     ap.AnchorIdx,
			AnchorOff:     ap.AnchorOff,
			caretRelPos:   ap.CaretRelPos,
			selRelPos:     ap.SelRelPos,
			Target:        ap.Target,
			Editing:       ap.Editing,
			EditingAt:     editingAt,
			Activity:      ap.Activity,
			ActiveRelPath: activeRelPath,
			LastSeen:      now,
		}
		rc.mu.Unlock()
		if isHost && guestID != "" && rc.callbacks.OnPeerSeen != nil {
			rc.callbacks.OnPeerSeen(rc, ap.PeerID, guestID, "", ap.Name, deviceHint, ap.ColorHex)
		}
		if !known {
			rc.repeatPresence()
		}
		if rc.callbacks.OnAwareness != nil {
			rc.callbacks.OnAwareness(notePath, rc.roomID)
		}

	case MsgPeerLeft:
		rc.mu.Lock()
		delete(rc.peers, env.PeerID)
		notePath := rc.notePath
		rc.mu.Unlock()
		if rc.callbacks.OnAwareness != nil {
			rc.callbacks.OnAwareness(notePath, rc.roomID)
		}

	case MsgRoleChanged:
		if env.RoleChanged == nil {
			return "", false
		}
		nextRole := env.RoleChanged.Role
		if nextRole != RoleEdit && nextRole != RoleView {
			return "", false
		}
		rc.mu.Lock()
		isGuest := rc.mode == ModePlan1Guest
		prevRole := rc.keys.Role
		if isGuest {
			rc.keys.Role = nextRole
		}
		rc.mu.Unlock()
		if isGuest && prevRole != nextRole {
			if rc.callbacks.OnNotification != nil {
				msg := localizeWireText(env.RoleChanged.Reason)
				if msg == "" {
					if nextRole == RoleView {
						msg = theme.Tr("发起人已切换为只读查看", "The host switched you to read-only")
					} else {
						msg = theme.Tr("发起人已允许编辑", "The host allowed you to edit")
					}
				}
				rc.callbacks.OnNotification(msg, "info")
			}
			rc.SendAwareness(0, 0, 0, 0, -1, -1, "", false, "")
			rc.notifyStateChanged()
		}

	case MsgRevoked:
		msg := theme.Tr("协同会话已终止", "The session has ended")
		code := ErrCodeHostStopped
		if env.Error != nil {
			if env.Error.Message != "" {
				msg = env.Error.localizedMessage()
			}
			if env.Error.Code != "" {
				code = env.Error.Code
			}
		}
		if code == ErrCodeHostStopped {
			rc.setPhaseError(PhaseHostOffline, msg)
		} else {
			rc.setPhaseError(PhaseRevoked, msg)
		}
		if rc.callbacks.OnNotification != nil {
			rc.callbacks.OnNotification(msg, "warning")
		}
		return code, true

	case MsgError:
		if env.Error != nil {
			if env.Error.Code == ErrCodeReadOnlyRejected {
				rc.mu.Lock()
				rc.keys.Role = RoleView
				rc.lastError = env.Error.localizedMessage()
				rc.mu.Unlock()
				if rc.callbacks.OnNotification != nil {
					rc.callbacks.OnNotification(env.Error.localizedMessage(), "warning")
				}
				rc.notifyStateChanged()
				return "", false
			}
			rc.setPhaseError(PhaseError, env.Error.localizedMessage())
			if env.Error.Code == ErrCodeEpochMismatch || env.Error.Code == ErrCodeInvalidPasscode || env.Error.Code == ErrCodeProtocolIncompatible {
				return env.Error.Code, true
			}
		}
	}
	return "", false
}

func (rc *RoomClient) setPhaseError(phase ConnectionPhase, msg string) {
	rc.mu.Lock()
	rc.phase = phase
	rc.lastError = msg
	rc.mu.Unlock()
}

func (rc *RoomClient) notifyStateChanged() {
	if rc.callbacks.OnStateChanged != nil {
		rc.mu.RLock()
		path := rc.notePath
		rc.mu.RUnlock()
		rc.callbacks.OnStateChanged(path, rc.roomID)
	}
}
