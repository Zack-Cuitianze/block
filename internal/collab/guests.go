package collab

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"block/internal/theme"
)

// GuestPolicy configures how a remembered guest is authorized across shares.
type GuestPolicy string

const (
	GuestPolicyFollow GuestPolicy = "follow"
	GuestPolicyEdit   GuestPolicy = "edit"
	GuestPolicyView   GuestPolicy = "view"
	GuestPolicyDeny   GuestPolicy = "deny"
)

// GuestRule is sent by the host to the relay for zero-account guest enforcement.
type GuestRule struct {
	Policy   GuestPolicy `json:"policy"`
	AuthHash string      `json:"authHash,omitempty"`
}

// GuestRecord stores a remembered visitor locally on the host device.
type GuestRecord struct {
	GuestID     string      `json:"guestId"`
	AuthHash    string      `json:"authHash,omitempty"`
	Alias       string      `json:"alias,omitempty"`
	SelfName    string      `json:"selfName,omitempty"`
	DeviceHint  string      `json:"deviceHint,omitempty"`
	Policy      GuestPolicy `json:"policy"`
	ColorHex    string      `json:"colorHex,omitempty"`
	FirstSeenAt time.Time   `json:"firstSeenAt"`
	LastSeenAt  time.Time   `json:"lastSeenAt"`
}

func (g GuestRecord) DisplayName() string {
	if s := strings.TrimSpace(g.Alias); s != "" {
		return s
	}
	if s := strings.TrimSpace(g.SelfName); s != "" {
		return s
	}
	return defaultGuestName(g.GuestID)
}

func defaultGuestName(guestID string) string {
	name := theme.Tr("访客", "Guest")
	if len(guestID) >= 4 {
		name += " " + strings.ToUpper(guestID[len(guestID)-4:])
	}
	return name
}

func NormalizeGuestPolicy(p GuestPolicy) GuestPolicy {
	switch p {
	case GuestPolicyEdit, GuestPolicyView, GuestPolicyDeny, GuestPolicyFollow:
		return p
	default:
		return GuestPolicyFollow
	}
}

// GenerateDeviceSecret creates a persistent 32-byte device secret for no-account guest identity.
func GenerateDeviceSecret() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// DeriveGuestIdentity deterministically derives a public guestId and a private guestToken
// from a local deviceSecret, matching web/crypto.js byte-for-byte.
func DeriveGuestIdentity(deviceSecret string) (guestID, guestToken, guestAuthHash string) {
	deviceSecret = strings.TrimSpace(deviceSecret)
	if deviceSecret == "" {
		return "", "", ""
	}
	idSum := sha256.Sum256([]byte("block-guest-id-v1:" + deviceSecret))
	guestID = "gst-" + hex.EncodeToString(idSum[:8])
	tokSum := sha256.Sum256([]byte("block-guest-auth-v1:" + deviceSecret))
	guestToken = base64.RawURLEncoding.EncodeToString(tokSum[:])
	guestAuthHash = HashTokenHex([]byte(guestToken))
	return guestID, guestToken, guestAuthHash
}

func sanitizeGuestID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) < 4 || len(id) > 64 {
		return ""
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return ""
		}
	}
	return id
}

func (m *Manager) guestsPath() string {
	return filepath.Join(m.dataDir, "collab", "guests.json")
}

func (m *Manager) loadGuests() {
	if m.dataDir == "" {
		return
	}
	raw, err := os.ReadFile(m.guestsPath())
	if err != nil {
		return
	}
	var list []GuestRecord
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	m.mu.Lock()
	if m.guests == nil {
		m.guests = make(map[string]GuestRecord)
	}
	for _, g := range list {
		id := sanitizeGuestID(g.GuestID)
		if id == "" {
			continue
		}
		g.GuestID = id
		g.Policy = NormalizeGuestPolicy(g.Policy)
		m.guests[id] = g
	}
	m.mu.Unlock()
}

func (m *Manager) saveGuestsLocked() error {
	if m.dataDir == "" {
		return nil
	}
	list := make([]GuestRecord, 0, len(m.guests))
	for _, g := range m.guests {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].LastSeenAt.Equal(list[j].LastSeenAt) {
			return list[i].LastSeenAt.After(list[j].LastSeenAt)
		}
		return list[i].GuestID < list[j].GuestID
	})
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomic(m.guestsPath(), raw, 0o600)
}

func (m *Manager) guestRulesLocked() map[string]GuestRule {
	if len(m.guests) == 0 {
		return nil
	}
	rules := make(map[string]GuestRule, len(m.guests))
	for id, g := range m.guests {
		if g.Policy != GuestPolicyFollow || g.AuthHash != "" {
			rules[id] = GuestRule{
				Policy:   NormalizeGuestPolicy(g.Policy),
				AuthHash: g.AuthHash,
			}
		}
	}
	return rules
}

// GuestRulesSnapshot returns a copy of all locally remembered guest policies and auth hashes.
func (m *Manager) GuestRulesSnapshot() map[string]GuestRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.guestRulesLocked()
}

// ListGuests returns all remembered guests sorted by most recently seen.
func (m *Manager) ListGuests() []GuestRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]GuestRecord, 0, len(m.guests))
	for _, g := range m.guests {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeenAt.Equal(out[j].LastSeenAt) {
			return out[i].LastSeenAt.After(out[j].LastSeenAt)
		}
		return out[i].GuestID < out[j].GuestID
	})
	return out
}

// GuestByID looks up a remembered guest record.
func (m *Manager) GuestByID(guestID string) (GuestRecord, bool) {
	id := sanitizeGuestID(guestID)
	if id == "" {
		return GuestRecord{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.guests[id]
	return g, ok
}

// DisplayNameForGuest returns the host-assigned alias if set, otherwise the visitor's name.
func (m *Manager) DisplayNameForGuest(guestID, fallback string) string {
	if g, ok := m.GuestByID(guestID); ok {
		if s := strings.TrimSpace(g.Alias); s != "" {
			return s
		}
		if strings.TrimSpace(fallback) != "" {
			return strings.TrimSpace(fallback)
		}
		return g.DisplayName()
	}
	if s := strings.TrimSpace(fallback); s != "" {
		return s
	}
	return defaultGuestName(guestID)
}

// RememberGuest records or refreshes a visitor seen on a hosted room.
// Returns ok=false if the guest presented an authHash conflicting with a previously bound identity.
func (m *Manager) RememberGuest(guestID, authHash, selfName, deviceHint, colorHex string) (GuestRecord, bool) {
	id := sanitizeGuestID(guestID)
	if id == "" {
		return GuestRecord{}, true
	}
	now := time.Now().UTC()
	selfName = strings.TrimSpace(selfName)
	deviceHint = strings.TrimSpace(deviceHint)
	colorHex = strings.TrimSpace(colorHex)

	var broadcastRule *GuestRule
	var hosted []*RoomClient

	m.mu.Lock()
	if m.guests == nil {
		m.guests = make(map[string]GuestRecord)
	}
	rec, exists := m.guests[id]
	if exists && rec.AuthHash != "" && authHash != "" && !EqualTokenHashes(rec.AuthHash, authHash) {
		m.mu.Unlock()
		return rec, false
	}
	dirty := !exists
	if !exists {
		rec = GuestRecord{
			GuestID:     id,
			AuthHash:    authHash,
			Policy:      GuestPolicyFollow,
			ColorHex:    PickCollaboratorColor(id),
			FirstSeenAt: now,
		}
		if authHash != "" {
			rule := GuestRule{Policy: rec.Policy, AuthHash: rec.AuthHash}
			broadcastRule = &rule
		}
	} else if rec.AuthHash == "" && authHash != "" {
		rec.AuthHash = authHash
		dirty = true
		rule := GuestRule{Policy: NormalizeGuestPolicy(rec.Policy), AuthHash: rec.AuthHash}
		broadcastRule = &rule
	}
	if selfName != "" && rec.SelfName != selfName {
		rec.SelfName = selfName
		dirty = true
	}
	if deviceHint != "" && rec.DeviceHint != deviceHint {
		rec.DeviceHint = deviceHint
		dirty = true
	}
	if colorHex != "" && rec.ColorHex != colorHex {
		rec.ColorHex = colorHex
		dirty = true
	}
	if now.Sub(rec.LastSeenAt) >= 30*time.Second {
		dirty = true
	}
	rec.LastSeenAt = now
	m.guests[id] = rec
	if dirty {
		_ = m.saveGuestsLocked()
	}
	if broadcastRule != nil {
		for _, c := range m.clientsByPath {
			if c.mode != ModePlan1Guest {
				hosted = append(hosted, c)
			}
		}
		for _, c := range m.foldersByPath {
			if c.mode != ModePlan1Guest {
				hosted = append(hosted, c)
			}
		}
	}
	m.mu.Unlock()

	if broadcastRule != nil {
		for _, c := range hosted {
			c.SetGuestRule(id, *broadcastRule)
		}
	}
	return rec, true
}

// SetGuestAlias saves or clears the host-assigned remark name for a remembered guest.
func (m *Manager) SetGuestAlias(guestID, alias string) {
	id := sanitizeGuestID(guestID)
	if id == "" {
		return
	}
	alias = strings.TrimSpace(alias)
	if len([]rune(alias)) > 32 {
		alias = string([]rune(alias)[:32])
	}
	m.mu.Lock()
	if m.guests == nil {
		m.guests = make(map[string]GuestRecord)
	}
	rec, ok := m.guests[id]
	if !ok {
		now := time.Now().UTC()
		rec = GuestRecord{
			GuestID:     id,
			Policy:      GuestPolicyFollow,
			ColorHex:    PickCollaboratorColor(id),
			FirstSeenAt: now,
			LastSeenAt:  now,
		}
	}
	if rec.Alias == alias {
		m.mu.Unlock()
		return
	}
	rec.Alias = alias
	m.guests[id] = rec
	_ = m.saveGuestsLocked()
	m.mu.Unlock()
	if m.callbacks.OnStateChanged != nil {
		m.callbacks.OnStateChanged("", "")
	}
}

// SetGuestPolicy updates a guest's persistent permission policy and applies it live to all hosted rooms.
func (m *Manager) SetGuestPolicy(guestID string, policy GuestPolicy) {
	id := sanitizeGuestID(guestID)
	if id == "" {
		return
	}
	policy = NormalizeGuestPolicy(policy)
	m.mu.Lock()
	if m.guests == nil {
		m.guests = make(map[string]GuestRecord)
	}
	rec, ok := m.guests[id]
	if !ok {
		now := time.Now().UTC()
		rec = GuestRecord{
			GuestID:     id,
			ColorHex:    PickCollaboratorColor(id),
			FirstSeenAt: now,
			LastSeenAt:  now,
		}
	}
	rec.Policy = policy
	m.guests[id] = rec
	_ = m.saveGuestsLocked()
	rule := GuestRule{Policy: policy, AuthHash: rec.AuthHash}
	hosted := make([]*RoomClient, 0, len(m.clientsByPath)+len(m.foldersByPath))
	for _, c := range m.clientsByPath {
		if c.mode != ModePlan1Guest {
			hosted = append(hosted, c)
		}
	}
	for _, c := range m.foldersByPath {
		if c.mode != ModePlan1Guest {
			hosted = append(hosted, c)
		}
	}
	m.mu.Unlock()

	for _, c := range hosted {
		c.SetGuestRule(id, rule)
	}
	if m.callbacks.OnStateChanged != nil {
		m.callbacks.OnStateChanged("", "")
	}
}

// DeleteGuest forgets a locally remembered visitor and resets their room override to follow default.
func (m *Manager) DeleteGuest(guestID string) {
	id := sanitizeGuestID(guestID)
	if id == "" {
		return
	}
	m.mu.Lock()
	if _, ok := m.guests[id]; !ok {
		m.mu.Unlock()
		return
	}
	delete(m.guests, id)
	_ = m.saveGuestsLocked()
	hosted := make([]*RoomClient, 0, len(m.clientsByPath)+len(m.foldersByPath))
	for _, c := range m.clientsByPath {
		if c.mode != ModePlan1Guest {
			hosted = append(hosted, c)
		}
	}
	for _, c := range m.foldersByPath {
		if c.mode != ModePlan1Guest {
			hosted = append(hosted, c)
		}
	}
	m.mu.Unlock()

	for _, c := range hosted {
		c.SetGuestRule(id, GuestRule{Policy: ""})
	}
	if m.callbacks.OnStateChanged != nil {
		m.callbacks.OnStateChanged("", "")
	}
}
