package collab

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"block/internal/theme"
)

const readOnlySecretPrefix = "ro1."

// RoomRole controls write authority on both the client editor and zero-knowledge relay.
type RoomRole string

const (
	RoleEdit RoomRole = "edit"
	RoleView RoomRole = "view"
)

// RoomKeys holds symmetric E2EE keys and server authentication tokens derived strictly on-device.
// The server never receives MasterKey or E2EEKey — only SHA-256 hashes of EditToken / ViewToken.
type RoomKeys struct {
	RoomID        string
	Role          RoomRole
	Secret        string // original secret passed by user / link fragment
	E2EEKey       [32]byte
	EditToken     []byte // 32 bytes; non-empty only when Role == RoleEdit
	ViewToken     []byte // 32 bytes; always present
	EditTokenHash string // hex SHA-256 of EditToken (empty if Role == RoleView)
	ViewTokenHash string // hex SHA-256 of ViewToken
	SafetyCode    string // human-verifiable E2EE fingerprint e.g. "4F9A C21E 88B3"
}

// GenerateRoomID returns a URL-safe compact random room identifier.
func GenerateRoomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "note-" + hex.EncodeToString(b[:])
}

// GeneratePasscode returns a readable high-entropy room passcode ("blk-xxxx-xxxx-xxxx").
func GeneratePasscode() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	var out [12]byte
	for i := range raw {
		out[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	return fmt.Sprintf("blk-%s-%s-%s", string(out[0:4]), string(out[4:8]), string(out[8:12]))
}

// GenerateHostAdminSecret returns a high-entropy random token used for Plan 2 admin/host endpoints.
func GenerateHostAdminSecret() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return "adm-" + base64.RawURLEncoding.EncodeToString(b[:])
}

// DeriveRoomKeys derives client-side E2EE key and auth tokens from (roomID, secret).
// If secret starts with "ro1.", the caller receives only E2EE decryption + read-only auth
// and mathematically cannot forge EditToken.
func DeriveRoomKeys(roomID, secret string) (RoomKeys, error) {
	roomID = strings.TrimSpace(roomID)
	secret = strings.TrimSpace(secret)
	if roomID == "" {
		return RoomKeys{}, errors.New(theme.Tr("房间标识不能为空", "Room ID is required"))
	}
	if secret == "" {
		return RoomKeys{}, errors.New(theme.Tr("访问密码或协同密钥不能为空", "Passcode or key is required"))
	}

	if strings.HasPrefix(secret, readOnlySecretPrefix) {
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(secret, readOnlySecretPrefix))
		if err != nil || len(raw) != 64 {
			return RoomKeys{}, errors.New(theme.Tr("只读访问密钥格式无效", "The read-only key is invalid"))
		}
		var keys RoomKeys
		keys.RoomID = roomID
		keys.Role = RoleView
		keys.Secret = secret
		copy(keys.E2EEKey[:], raw[:32])
		keys.ViewToken = append([]byte(nil), raw[32:64]...)
		keys.ViewTokenHash = HashTokenHex(keys.ViewToken)
		keys.SafetyCode = computeSafetyCode(roomID, keys.E2EEKey)
		return keys, nil
	}

	master := sha256.Sum256([]byte("block-collab-master-v1:" + roomID + ":" + secret))
	e2eeKey := sha256.Sum256(append([]byte("block-collab-e2ee-v1:"), master[:]...))

	editMAC := hmac.New(sha256.New, master[:])
	_, _ = editMAC.Write([]byte("block-collab-auth-edit:" + roomID))
	editTok := editMAC.Sum(nil)

	viewMAC := hmac.New(sha256.New, master[:])
	_, _ = viewMAC.Write([]byte("block-collab-auth-view:" + roomID))
	viewTok := viewMAC.Sum(nil)

	return RoomKeys{
		RoomID:        roomID,
		Role:          RoleEdit,
		Secret:        secret,
		E2EEKey:       e2eeKey,
		EditToken:     editTok,
		ViewToken:     viewTok,
		EditTokenHash: HashTokenHex(editTok),
		ViewTokenHash: HashTokenHex(viewTok),
		SafetyCode:    computeSafetyCode(roomID, e2eeKey),
	}, nil
}

// ReadOnlySecret packs E2EEKey and ViewToken into a read-only share secret ("ro1.<b64>")
// without exposing the edit master key or EditToken.
func (k RoomKeys) ReadOnlySecret() string {
	buf := make([]byte, 64)
	copy(buf[:32], k.E2EEKey[:])
	copy(buf[32:], k.ViewToken)
	return readOnlySecretPrefix + base64.RawURLEncoding.EncodeToString(buf)
}

// ActiveAuthToken returns the auth proof matching the caller's role.
func (k RoomKeys) ActiveAuthToken() []byte {
	if k.Role == RoleEdit && len(k.EditToken) > 0 {
		return k.EditToken
	}
	return k.ViewToken
}

// HashTokenHex returns lowercase SHA-256 hex digest of an auth token.
func HashTokenHex(token []byte) string {
	if len(token) == 0 {
		return ""
	}
	s := sha256.Sum256(token)
	return hex.EncodeToString(s[:])
}

// EqualTokenHashes compares two hex SHA-256 token digests in constant time.
func EqualTokenHashes(a, b string) bool {
	if a == "" || b == "" || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func computeSafetyCode(roomID string, key [32]byte) string {
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte("block-collab-safety-v1:" + roomID))
	sum := mac.Sum(nil)
	h := strings.ToUpper(hex.EncodeToString(sum[:6]))
	return fmt.Sprintf("%s %s %s", h[0:4], h[4:8], h[8:12])
}

// EncryptPayload encrypts plaintext using AES-256-GCM bound to epoch and AAD.
// Wire format: [epoch:8B BE][nonce:12B][ciphertext+tag].
func EncryptPayload(key [32]byte, epoch uint64, aad, plaintext []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	var hdr [8]byte
	binary.BigEndian.PutUint64(hdr[:], epoch)
	fullAAD := make([]byte, len(hdr)+len(aad))
	copy(fullAAD, hdr[:])
	copy(fullAAD[len(hdr):], aad)

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plaintext, fullAAD)
	out := make([]byte, 8+len(nonce)+len(sealed))
	copy(out[:8], hdr[:])
	copy(out[8:8+len(nonce)], nonce)
	copy(out[8+len(nonce):], sealed)
	return out, nil
}

// DecryptPayload decrypts AES-256-GCM ciphertext produced by EncryptPayload.
func DecryptPayload(key [32]byte, aad, packed []byte) (epoch uint64, plaintext []byte, err error) {
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return 0, nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return 0, nil, err
	}
	nonceSize := gcm.NonceSize()
	if len(packed) < 8+nonceSize+gcm.Overhead() {
		return 0, nil, errors.New(theme.Tr("密文数据长度无效", "The encrypted data is incomplete"))
	}
	epoch = binary.BigEndian.Uint64(packed[:8])
	nonce := packed[8 : 8+nonceSize]
	ciphertext := packed[8+nonceSize:]

	fullAAD := make([]byte, 8+len(aad))
	copy(fullAAD[:8], packed[:8])
	copy(fullAAD[8:], aad)

	plain, err := gcm.Open(nil, nonce, ciphertext, fullAAD)
	if err != nil {
		return epoch, nil, errors.New(theme.Tr("端到端解密失败：密钥不匹配或数据已损坏", "Couldn’t decrypt: the key doesn’t match or the data is damaged"))
	}
	return epoch, plain, nil
}
