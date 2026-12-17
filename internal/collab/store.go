package collab

import (
	"archive/tar"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"block/internal/theme"
)

// StoredRoomMeta contains only zero-knowledge room authentication hashes and ciphertext sizes.
type StoredRoomMeta struct {
	RoomID        string    `json:"roomId"`
	KeyEpoch      uint64    `json:"keyEpoch"`
	EditTokenHash string    `json:"editTokenHash"`
	ViewTokenHash string    `json:"viewTokenHash"`
	HostTokenHash string    `json:"hostTokenHash,omitempty"`
	NoteTitleHint string    `json:"noteTitleHint,omitempty"`
	UpdateCount   int       `json:"updateCount"`
	SnapshotBytes int64     `json:"snapshotBytes"`
	UpdatesBytes  int64     `json:"updatesBytes"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// CipherStore persists encrypted room snapshots and update tails to disk.
// Plaintext Markdown and E2EE keys never enter CipherStore.
type CipherStore struct {
	mu      sync.Mutex
	rootDir string
}

func NewCipherStore(rootDir string) (*CipherStore, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, errors.New(theme.Tr("存储目录不能为空", "Storage folder is required"))
	}
	roomsDir := filepath.Join(rootDir, "rooms")
	if err := os.MkdirAll(roomsDir, 0o700); err != nil {
		return nil, fmt.Errorf(theme.Tr("创建协同存储目录失败：%w", "Couldn’t create the storage folder: %w"), err)
	}
	return &CipherStore{rootDir: rootDir}, nil
}

func (s *CipherStore) RootDir() string {
	return s.rootDir
}

func sanitizeRoomComponent(roomID string) (string, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" || len(roomID) > 96 {
		return "", errors.New(theme.Tr("无效房间 ID", "The room ID is invalid"))
	}
	for i := 0; i < len(roomID); i++ {
		c := roomID[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return "", errors.New(theme.Tr("房间 ID 包含非法字符", "The room ID contains characters that aren’t allowed"))
		}
	}
	return roomID, nil
}

func (s *CipherStore) metaPath(id string) string {
	return filepath.Join(s.rootDir, "rooms", id+".json")
}

func (s *CipherStore) snapPath(id string) string {
	return filepath.Join(s.rootDir, "rooms", id+".snap")
}

func (s *CipherStore) updatesPath(id string) string {
	return filepath.Join(s.rootDir, "rooms", id+".updates")
}

func (s *CipherStore) LoadRoom(roomID string) (*StoredRoomMeta, []byte, [][]byte, error) {
	id, err := sanitizeRoomComponent(roomID)
	if err != nil {
		return nil, nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rawMeta, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, os.ErrNotExist
		}
		return nil, nil, nil, err
	}
	var meta StoredRoomMeta
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		return nil, nil, nil, err
	}
	snap, err := os.ReadFile(s.snapPath(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	updates, err := readLengthPrefixedFrames(s.updatesPath(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	return &meta, snap, updates, nil
}

func (s *CipherStore) SaveMeta(meta *StoredRoomMeta) error {
	id, err := sanitizeRoomComponent(meta.RoomID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeMetaLocked(id, meta)
}

func (s *CipherStore) writeMetaLocked(id string, meta *StoredRoomMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(s.metaPath(id), data, 0o600)
}

func (s *CipherStore) AppendCipherUpdate(meta *StoredRoomMeta, cipherUpdate []byte) error {
	id, err := sanitizeRoomComponent(meta.RoomID)
	if err != nil {
		return err
	}
	if len(cipherUpdate) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.OpenFile(s.updatesPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(cipherUpdate)))
	_, wErr := f.Write(hdr[:])
	if wErr == nil {
		_, wErr = f.Write(cipherUpdate)
	}
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	if cErr != nil {
		return cErr
	}

	meta.UpdateCount++
	meta.UpdatesBytes += int64(4 + len(cipherUpdate))
	meta.UpdatedAt = time.Now().UTC()
	return s.writeMetaLocked(id, meta)
}

func (s *CipherStore) ReplaceSnapshot(meta *StoredRoomMeta, compactedCipher []byte) error {
	id, err := sanitizeRoomComponent(meta.RoomID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := writeFileAtomic(s.snapPath(id), compactedCipher, 0o600); err != nil {
		return err
	}
	_ = os.Remove(s.updatesPath(id))
	meta.SnapshotBytes = int64(len(compactedCipher))
	meta.UpdatesBytes = 0
	meta.UpdateCount = 0
	meta.UpdatedAt = time.Now().UTC()
	return s.writeMetaLocked(id, meta)
}

func (s *CipherStore) ListRooms() ([]StoredRoomMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	roomsDir := filepath.Join(s.rootDir, "rooms")
	entries, err := os.ReadDir(roomsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []StoredRoomMeta
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(roomsDir, e.Name()))
		if err != nil {
			continue
		}
		var meta StoredRoomMeta
		if err := json.Unmarshal(raw, &meta); err != nil || meta.RoomID == "" {
			continue
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// PruneIdleRooms deletes disconnected rooms older than maxAge (or empty orphaned update files).
func (s *CipherStore) PruneIdleRooms(activeRooms map[string]bool, maxAge time.Duration) (removedRooms int, freedBytes int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	roomsDir := filepath.Join(s.rootDir, "rooms")
	entries, err := os.ReadDir(roomsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(roomsDir, e.Name()))
		if rErr != nil {
			continue
		}
		var meta StoredRoomMeta
		if json.Unmarshal(raw, &meta) != nil || meta.RoomID == "" {
			continue
		}
		if activeRooms[meta.RoomID] {
			continue
		}
		stale := maxAge == 0 || meta.UpdatedAt.Before(cutoff)
		empty := meta.SnapshotBytes == 0 && meta.UpdatesBytes == 0
		if stale || empty {
			for _, p := range []string{s.metaPath(meta.RoomID), s.snapPath(meta.RoomID), s.updatesPath(meta.RoomID)} {
				if info, stErr := os.Stat(p); stErr == nil {
					freedBytes += info.Size()
				}
				_ = os.Remove(p)
			}
			removedRooms++
		}
	}
	return removedRooms, freedBytes, nil
}

// ExportEncryptedBackup streams a .tar.gz archive containing only encrypted room snapshots & metadata.
func (s *CipherStore) ExportEncryptedBackup(w io.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	manifest := struct {
		Format    string    `json:"format"`
		CreatedAt time.Time `json:"createdAt"`
		Note      string    `json:"note"`
	}{
		Format:    "block-collab-encrypted-backup-v1",
		CreatedAt: time.Now().UTC(),
		Note:      theme.Tr("仅包含端到端加密密文分片与房间校验哈希，不含任何明文笔记内容。", "Contains only end-to-end encrypted data and room hashes, with no readable note content."),
	}
	manBytes, _ := json.MarshalIndent(manifest, "", "  ")
	if err := writeTarBytes(tw, "manifest.json", manBytes, time.Now().UTC()); err != nil {
		return err
	}

	roomsDir := filepath.Join(s.rootDir, "rooms")
	entries, err := os.ReadDir(roomsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(roomsDir, e.Name())
		data, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		mod := time.Now().UTC()
		if info, stErr := e.Info(); stErr == nil {
			mod = info.ModTime().UTC()
		}
		if err := writeTarBytes(tw, filepath.ToSlash(filepath.Join("rooms", e.Name())), data, mod); err != nil {
			return err
		}
	}
	return nil
}

func writeTarBytes(tw *tar.Writer, name string, data []byte, modTime time.Time) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    int64(len(data)),
		ModTime: modTime,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func readLengthPrefixedFrames(path string) ([][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var frames [][]byte
	for len(data) >= 4 {
		n := int(binary.BigEndian.Uint32(data[:4]))
		data = data[4:]
		if n <= 0 || n > len(data) {
			break
		}
		cp := make([]byte, n)
		copy(cp, data[:n])
		frames = append(frames, cp)
		data = data[n:]
	}
	return frames, nil
}

func writeFileAtomic(target string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}
