package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"block/internal/model"

	"github.com/klauspost/compress/s2"
)

const (
	// Limit both transient compression memory and the maximum expansion
	// accepted from an on-disk Snappy block.
	maxCompressedHistorySize = 8 << 20
	maxHistorySnapshots      = 100
	maxMyersDiffDepth        = 1024
	historySnapCacheMax      = 32
	historySnapCacheBytes    = 16 << 20
)

var (
	historyMu  sync.Mutex
	historySeq atomic.Uint64

	historyCacheMu   sync.RWMutex
	historySnapLRU   []historySnapCacheItem
	historySnapMap   map[historySnapCacheKey]int
	historySnapBytes int

	historyCodecBuf   []byte
	historyIdxCache   historyJSONCache[historyIndex]
	historyMetasCache historyJSONCache[[]model.HistorySnapshot]
)

type historySnapCacheKey struct {
	root   string
	note   string
	snapID string
}

type historySnapCacheItem struct {
	key     historySnapCacheKey
	content string
}

func historyCacheKey(notePath, snapID string) historySnapCacheKey {
	note := notePath
	if filepath.IsAbs(note) {
		note = filepath.Clean(note)
	} else if abs, err := normalizeAbsPath(note); err == nil {
		note = abs
	}
	return historySnapCacheKey{
		root:   filepath.Clean(historyRootDir()),
		note:   note,
		snapID: snapID,
	}
}

// PeekHistorySnapshot returns a previously verified snapshot from the in-memory LRU cache in O(1) without disk I/O.
func PeekHistorySnapshot(notePath, snapshotID string) (string, bool) {
	if !safeHistoryComponent(snapshotID) {
		return "", false
	}
	key := historyCacheKey(notePath, snapshotID)
	historyCacheMu.RLock()
	if idx, ok := historySnapMap[key]; ok && idx >= 0 && idx < len(historySnapLRU) {
		content := historySnapLRU[idx].content
		historyCacheMu.RUnlock()
		return content, true
	}
	historyCacheMu.RUnlock()
	return "", false
}

func putHistorySnapCache(notePath, snapshotID, content string) {
	if len(content) > historySnapCacheBytes/2 {
		return
	}
	key := historyCacheKey(notePath, snapshotID)
	historyCacheMu.Lock()
	defer historyCacheMu.Unlock()
	if historySnapMap == nil {
		historySnapMap = make(map[historySnapCacheKey]int, historySnapCacheMax)
	}
	item := historySnapCacheItem{key: key, content: content}
	if idx, ok := historySnapMap[key]; ok {
		historySnapBytes -= len(historySnapLRU[idx].content)
		copy(historySnapLRU[idx:], historySnapLRU[idx+1:])
		historySnapLRU[len(historySnapLRU)-1] = item
	} else {
		historySnapLRU = append(historySnapLRU, item)
	}
	historySnapBytes += len(content)
	for len(historySnapLRU) > 1 && (len(historySnapLRU) > historySnapCacheMax || historySnapBytes > historySnapCacheBytes) {
		evicted := historySnapLRU[0]
		delete(historySnapMap, evicted.key)
		historySnapBytes -= len(evicted.content)
		historySnapLRU[0] = historySnapCacheItem{}
		historySnapLRU = historySnapLRU[1:]
	}
	for i := range historySnapLRU {
		historySnapMap[historySnapLRU[i].key] = i
	}
}

func evictHistorySnapCacheNote(root, notePath string, snapIDs ...string) {
	historyCacheMu.Lock()
	defer historyCacheMu.Unlock()
	if len(historySnapLRU) == 0 {
		return
	}
	if len(snapIDs) == 0 {
		// Clear all entries for this root (e.g. after relocate).
		kept := historySnapLRU[:0]
		historySnapBytes = 0
		clear(historySnapMap)
		for _, item := range historySnapLRU {
			if item.key.root == root {
				continue
			}
			historySnapMap[item.key] = len(kept)
			kept = append(kept, item)
			historySnapBytes += len(item.content)
		}
		clear(historySnapLRU[len(kept):])
		historySnapLRU = kept
		return
	}
	drop := make(map[string]struct{}, len(snapIDs))
	for _, id := range snapIDs {
		drop[id] = struct{}{}
	}
	note := filepath.Clean(notePath)
	kept := historySnapLRU[:0]
	historySnapBytes = 0
	clear(historySnapMap)
	for _, item := range historySnapLRU {
		if item.key.root == root && item.key.note == note {
			if _, ok := drop[item.key.snapID]; ok {
				continue
			}
		}
		historySnapMap[item.key] = len(kept)
		kept = append(kept, item)
		historySnapBytes += len(item.content)
	}
	clear(historySnapLRU[len(kept):])
	historySnapLRU = kept
}

type historyIndex struct {
	Pages map[string]string `json:"pages"`
}

func historyRootDir() string {
	return filepath.Join(AppDataDir(), "History")
}

func historyIndexPath() string {
	return filepath.Join(historyRootDir(), "index.json")
}

func safeHistoryComponent(val string) bool {
	if len(val) == 0 || len(val) > 96 {
		return false
	}
	for i := range len(val) {
		c := val[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func historyPageDir(pageID string) (string, error) {
	if !safeHistoryComponent(pageID) {
		return "", errors.New("invalid history page id")
	}
	root := filepath.Clean(historyRootDir())
	dir := filepath.Clean(filepath.Join(root, pageID))
	if dir != root && !strings.HasPrefix(dir, root+string(filepath.Separator)) {
		return "", errors.New("history page id escapes history root")
	}
	return dir, nil
}

func uniqueHistoryToken(prefix string) string {
	seq := historySeq.Add(1)
	return fmt.Sprintf("%s_%x_%x_%x", prefix, time.Now().UnixNano(), seq, os.Getpid())
}

// The editor already holds the complete string. Feed SHA-256 bounded
// chunks so even an uncompressed paste needs no second document-sized
// allocation. Splitting a UTF-8 sequence is safe for a byte hash.
func historyStringHash(content string) string {
	var buf [16 << 10]byte
	h := sha256.New()
	for len(content) != 0 {
		n := copy(buf[:], content)
		h.Write(buf[:n])
		content = content[n:]
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func normalizeHistoryComparable(content string) string {
	if content == "" {
		return ""
	}
	if strings.IndexByte(content, '\r') >= 0 {
		content = strings.ReplaceAll(content, "\r\n", "\n")
		content = strings.ReplaceAll(content, "\r", "\n")
	}
	lines := strings.Split(content, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// Keep one immutable index and one active page under historyMu. The first
// read after a write checks the actual bytes before trusting the file stamp:
// another process may have replaced the file immediately after our rename.
type historyJSONCache[T any] struct {
	path    string
	info    os.FileInfo
	written []byte
	value   T
}

func (c *historyJSONCache[T]) load(path string, validate func(T) error) (T, error) {
	var value T
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	if c.path == path && c.info != nil && c.info.Size() == info.Size() &&
		c.info.ModTime().Equal(info.ModTime()) && os.SameFile(c.info, info) {
		return c.value, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	if c.path == path && c.written != nil && bytes.Equal(c.written, raw) {
		value = c.value
	} else {
		if err := json.Unmarshal(raw, &value); err != nil {
			return value, err
		}
		if validate != nil {
			if err := validate(value); err != nil {
				return value, err
			}
		}
	}
	*c = historyJSONCache[T]{path: path, info: info, value: value}
	return value, nil
}

func (c *historyJSONCache[T]) save(path string, value T) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := writeBytesAtomic(path, raw, false); err != nil {
		return err
	}
	*c = historyJSONCache[T]{path: path, written: raw, value: value}
	return nil
}

func loadHistoryIndexLocked() (*historyIndex, error) {
	idx, err := historyIdxCache.load(historyIndexPath(), nil)
	if err != nil {
		return nil, err
	}
	if idx.Pages == nil {
		idx.Pages = make(map[string]string)
	}
	return &idx, nil
}

func saveHistoryIndexLocked(idx *historyIndex) error {
	return historyIdxCache.save(historyIndexPath(), *idx)
}

func allocHistoryPageIDLocked() (string, error) {
	root := historyRootDir()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	for range 64 {
		id := uniqueHistoryToken("p")
		if !safeHistoryComponent(id) {
			continue
		}
		dir, err := historyPageDir(id)
		if err != nil {
			return "", err
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		marker := filepath.Join(dir, "page.id")
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			_ = os.RemoveAll(dir)
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		_, writeErr := f.WriteString(id)
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			_ = os.RemoveAll(dir)
			if writeErr != nil {
				return "", writeErr
			}
			if syncErr != nil {
				return "", syncErr
			}
			return "", closeErr
		}
		return id, nil
	}
	return "", errors.New("could not allocate a unique history page id")
}

func lookupHistoryKey(idx *historyIndex, notePath string) (string, string, error) {
	key, err := normalizeAbsPath(notePath)
	if err != nil {
		return "", "", err
	}
	if id, ok := idx.Pages[key]; ok {
		return key, id, nil
	}
	if notePath != key {
		if id, ok := idx.Pages[notePath]; ok {
			return notePath, id, nil
		}
	}
	return key, "", nil
}

func getOrCreateHistoryPageLocked(idx *historyIndex, notePath string) (string, string, error) {
	key, id, err := lookupHistoryKey(idx, notePath)
	if err != nil {
		return "", "", err
	}
	absKey, err := normalizeAbsPath(notePath)
	if err != nil {
		return "", "", err
	}
	if id != "" {
		if _, dirErr := historyPageDir(id); dirErr != nil {
			return "", "", dirErr
		}
		if key != absKey {
			idx.Pages = maps.Clone(idx.Pages)
			delete(idx.Pages, key)
			idx.Pages[absKey] = id
			if saveErr := saveHistoryIndexLocked(idx); saveErr != nil {
				delete(idx.Pages, absKey)
				idx.Pages[key] = id
				return "", "", saveErr
			}
		}
		return absKey, id, nil
	}

	id, err = allocHistoryPageIDLocked()
	if err != nil {
		return "", "", err
	}
	idx.Pages = maps.Clone(idx.Pages)
	idx.Pages[absKey] = id
	if saveErr := saveHistoryIndexLocked(idx); saveErr != nil {
		delete(idx.Pages, absKey)
		if dir, dirErr := historyPageDir(id); dirErr == nil {
			_ = os.RemoveAll(dir)
		}
		return "", "", saveErr
	}
	return absKey, id, nil
}

func loadHistoryMetasLocked(pageID string) ([]model.HistorySnapshot, error) {
	dir, err := historyPageDir(pageID)
	if err != nil {
		return nil, err
	}
	metas, err := historyMetasCache.load(filepath.Join(dir, "versions.json"), func(metas []model.HistorySnapshot) error {
		for _, m := range metas {
			if !safeHistoryComponent(m.ID) {
				return errors.New("invalid snapshot id in versions.json")
			}
		}
		return nil
	})
	// Force append to detach before pruning or writing a new generation.
	return metas[:len(metas):len(metas)], err
}

func saveHistoryMetasLocked(pageID string, metas []model.HistorySnapshot) error {
	dir, err := historyPageDir(pageID)
	if err != nil {
		return err
	}
	return historyMetasCache.save(filepath.Join(dir, "versions.json"), metas)
}

// Version IDs are opaque and survive older clients rewriting versions.json.
// Keep v_*.md intact and distinguish independent Snappy blocks by prefix.
const snappyHistoryToken = "vs1"

func historySnapshotName(id string) string {
	if strings.HasPrefix(id, snappyHistoryToken+"_") {
		return id + ".md.snappy"
	}
	return id + ".md"
}

// Store each version independently, with its original size and SHA-256.
// Short or incompressible notes keep the existing plain Markdown format.
// Reuse one small buffer under historyMu; a large paste must not pin it.
func encodeHistorySnapshotLocked(content string) ([]byte, string) {
	// Compare rounded sizes: a 5 KiB note can shrink from two blocks to
	// one even when the difference in payload is less than 4 KiB.
	const block = 4 << 10
	if len(content) <= block || len(content) > maxCompressedHistorySize {
		return nil, "v"
	}
	var encoded []byte
	if len(content) <= 64<<10 {
		// Stay in the small-input encoder. Larger snapshots use the
		// faster path to bound the time spent holding historyMu.
		encoded = s2.EncodeSnappyBetter(historyCodecBuf, []byte(content))
	} else {
		encoded = s2.EncodeSnappy(historyCodecBuf, []byte(content))
	}
	if cap(encoded) <= 256<<10 {
		historyCodecBuf = encoded[:cap(encoded)]
	}
	if len(content)-len(encoded) < len(content)/8 || (len(content)-1)/block == (len(encoded)-1)/block {
		return nil, "v"
	}
	return encoded, snappyHistoryToken
}

func writeSnapshotFileLocked(pageID, content string) (string, error) {
	dir, err := historyPageDir(pageID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	encoded, prefix := encodeHistorySnapshotLocked(content)
	for range 64 {
		id := uniqueHistoryToken(prefix)
		if !safeHistoryComponent(id) {
			continue
		}
		path := filepath.Join(dir, historySnapshotName(id))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		var writeErr error
		if encoded != nil {
			_, writeErr = f.Write(encoded)
		} else {
			_, writeErr = f.WriteString(content)
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			_ = os.Remove(path)
			if writeErr != nil {
				return "", writeErr
			}
			if syncErr != nil {
				return "", syncErr
			}
			return "", closeErr
		}
		return id, nil
	}
	return "", errors.New("could not allocate an immutable snapshot file")
}

func removeEmptyHistoryPageLocked(idx *historyIndex, key, pageID string) {
	if pageID != "" {
		if dir, dirErr := historyPageDir(pageID); dirErr == nil {
			_ = os.RemoveAll(dir)
		}
	}
	if idx != nil && key != "" {
		if _, exists := idx.Pages[key]; exists {
			idx.Pages = maps.Clone(idx.Pages)
			delete(idx.Pages, key)
			_ = saveHistoryIndexLocked(idx)
		}
	}
}

// RecordHistorySnapshot saves a deduplicated snapshot for notePath.
// If the latest snapshot already has the identical SHA-256 content hash, no new
// snapshot is written and the existing latest snapshot is returned.
func RecordHistorySnapshot(notePath, content, summary string) (*model.HistorySnapshot, error) {
	snap, err := recordHistorySnapshot(notePath, content, summary)
	if err != nil {
		LogWarnf("history snapshot record failed: path=%s err=%v", notePath, err)
	}
	return snap, err
}

func recordHistorySnapshot(notePath, content, summary string) (*model.HistorySnapshot, error) {
	comparable := normalizeHistoryComparable(content)
	if comparable == "" {
		return nil, nil
	}

	historyMu.Lock()
	defer historyMu.Unlock()

	idx, err := loadHistoryIndexLocked()
	if err != nil {
		return nil, err
	}
	absKey, pageID, err := getOrCreateHistoryPageLocked(idx, notePath)
	if err != nil {
		return nil, err
	}
	metas, err := loadHistoryMetasLocked(pageID)
	if err != nil {
		return nil, err
	}

	if n := len(metas); n > 0 && metas[n-1].Size == len(content) {
		last := metas[n-1]
		if cached, ok := PeekHistorySnapshot(absKey, last.ID); ok && cached == content {
			return &last, nil
		}
	}
	hash := historyStringHash(content)
	if n := len(metas); n > 0 && metas[n-1].ContentHash == hash {
		last := metas[n-1]
		return &last, nil
	}

	effectiveHash := historyStringHash(comparable)
	if n := len(metas); n > 0 {
		last := metas[n-1]
		lastEffective := last.EffectiveHash
		if lastEffective == "" {
			lastContent, ok := PeekHistorySnapshot(absKey, last.ID)
			if !ok {
				if loaded, readErr := readSnapshotContentLocked(pageID, &last); readErr == nil {
					lastContent = loaded
					putHistorySnapCache(absKey, last.ID, loaded)
					ok = true
				}
			}
			if ok {
				lastEffective = historyStringHash(normalizeHistoryComparable(lastContent))
			}
		}
		if lastEffective != "" && lastEffective == effectiveHash {
			return &last, nil
		}
	}

	snapID, err := writeSnapshotFileLocked(pageID, content)
	if err != nil {
		if len(metas) == 0 {
			removeEmptyHistoryPageLocked(idx, absKey, pageID)
		}
		return nil, err
	}

	snap := model.HistorySnapshot{
		ID:            snapID,
		NotePath:      absKey,
		Timestamp:     time.Now().Unix(),
		ContentHash:   hash,
		EffectiveHash: effectiveHash,
		Size:          len(content),
		Summary:       summary,
	}
	// Keep the original version and the newest entries. The cached
	// previous generation stays immutable even if saving this one fails.
	var pruned []model.HistorySnapshot
	if len(metas) >= maxHistorySnapshots {
		start := len(metas) - maxHistorySnapshots + 2
		pruned = metas[1:start]
		next := make([]model.HistorySnapshot, 1, maxHistorySnapshots)
		next[0] = metas[0]
		metas = append(next, metas[start:]...)
	}
	metas = append(metas, snap)

	if err := saveHistoryMetasLocked(pageID, metas); err != nil {
		if dir, dirErr := historyPageDir(pageID); dirErr == nil {
			_ = os.Remove(filepath.Join(dir, historySnapshotName(snapID)))
		}
		if len(metas) <= 1 {
			removeEmptyHistoryPageLocked(idx, absKey, pageID)
		}
		return nil, err
	}

	if len(pruned) > 0 {
		prunedIDs := make([]string, 0, len(pruned))
		if dir, dirErr := historyPageDir(pageID); dirErr == nil {
			for _, old := range pruned {
				_ = os.Remove(filepath.Join(dir, historySnapshotName(old.ID)))
				prunedIDs = append(prunedIDs, old.ID)
			}
		}
		evictHistorySnapCacheNote(filepath.Clean(historyRootDir()), absKey, prunedIDs...)
	}
	putHistorySnapCache(absKey, snapID, content)

	return &snap, nil
}

// ListHistorySnapshots returns stored snapshots for notePath ordered newest first.
func ListHistorySnapshots(notePath string) ([]model.HistorySnapshot, error) {
	snaps, err := listHistorySnapshots(notePath)
	if err != nil {
		LogWarnf("history list failed: path=%s err=%v", notePath, err)
	}
	return snaps, err
}

func listHistorySnapshots(notePath string) ([]model.HistorySnapshot, error) {
	historyMu.Lock()
	defer historyMu.Unlock()

	idx, err := loadHistoryIndexLocked()
	if err != nil {
		return nil, err
	}
	key, pageID, err := lookupHistoryKey(idx, notePath)
	if err != nil {
		return nil, err
	}
	if pageID == "" {
		return nil, nil
	}
	metas, err := loadHistoryMetasLocked(pageID)
	if err != nil {
		return nil, err
	}
	if len(metas) == 0 {
		removeEmptyHistoryPageLocked(idx, key, pageID)
		return nil, nil
	}
	out := make([]model.HistorySnapshot, len(metas))
	for i := range metas {
		out[i] = metas[len(metas)-1-i]
	}
	return out, nil
}

// ReadHistorySnapshot loads and verifies a stored snapshot by ID.
func ReadHistorySnapshot(notePath, snapshotID string) (string, error) {
	text, err := readHistorySnapshot(notePath, snapshotID)
	if err != nil {
		LogWarnf("history snapshot read failed: path=%s err=%v", notePath, err)
	}
	return text, err
}

func readHistorySnapshot(notePath, snapshotID string) (string, error) {
	if !safeHistoryComponent(snapshotID) {
		return "", errors.New("invalid snapshot id")
	}
	if cached, ok := PeekHistorySnapshot(notePath, snapshotID); ok {
		return cached, nil
	}

	historyMu.Lock()
	defer historyMu.Unlock()

	idx, err := loadHistoryIndexLocked()
	if err != nil {
		return "", err
	}
	key, pageID, err := lookupHistoryKey(idx, notePath)
	if err != nil {
		return "", err
	}
	if pageID == "" {
		return "", errors.New("version not found")
	}
	metas, err := loadHistoryMetasLocked(pageID)
	if err != nil {
		return "", err
	}
	if len(metas) == 0 {
		removeEmptyHistoryPageLocked(idx, key, pageID)
		return "", errors.New("version not found")
	}

	var targetMeta *model.HistorySnapshot
	for i := range metas {
		if metas[i].ID == snapshotID {
			targetMeta = &metas[i]
			break
		}
	}
	if targetMeta == nil {
		return "", errors.New("version not found")
	}

	text, err := readSnapshotContentLocked(pageID, targetMeta)
	if err != nil {
		return "", err
	}
	putHistorySnapCache(notePath, snapshotID, text)
	return text, nil
}

func readSnapshotContentLocked(pageID string, targetMeta *model.HistorySnapshot) (string, error) {
	dir, err := historyPageDir(pageID)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, historySnapshotName(targetMeta.ID)))
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(targetMeta.ID, snappyHistoryToken+"_") {
		n, err := s2.DecodedLen(data)
		if err != nil || n != targetMeta.Size || n > maxCompressedHistorySize {
			return "", errors.New("invalid compressed snapshot size")
		}
		data, err = s2.Decode(historyCodecBuf, data)
		if err != nil {
			return "", err
		}
		if cap(data) <= 256<<10 {
			historyCodecBuf = data[:cap(data)]
		}
	}
	if sha256Hex(data) != targetMeta.ContentHash {
		return "", errors.New("snapshot checksum mismatch")
	}
	return string(data), nil
}

func relocateHistory(fromPath, toPath string, isDir bool) error {
	fromAbs, err := normalizeAbsPath(fromPath)
	if err != nil {
		return err
	}
	toAbs, err := normalizeAbsPath(toPath)
	if err != nil {
		return err
	}

	historyMu.Lock()
	defer historyMu.Unlock()

	idx, err := loadHistoryIndexLocked()
	if err != nil {
		return err
	}
	if len(idx.Pages) == 0 {
		return nil
	}

	type edit struct {
		oldKey string
		newKey string
	}
	var edits []edit
	fromPrefix := fromAbs + string(filepath.Separator)
	for key := range idx.Pages {
		cleanKey := filepath.Clean(key)
		var newKey string
		if isDir {
			if cleanKey == fromAbs {
				newKey = toAbs
			} else if strings.HasPrefix(cleanKey, fromPrefix) {
				newKey = filepath.Join(toAbs, strings.TrimPrefix(cleanKey, fromPrefix))
			} else {
				continue
			}
		} else if cleanKey == fromAbs {
			newKey = toAbs
		} else {
			continue
		}
		if newKey != key {
			edits = append(edits, edit{oldKey: key, newKey: newKey})
		}
	}
	if len(edits) == 0 {
		return nil
	}

	idx.Pages = maps.Clone(idx.Pages)
	for _, e := range edits {
		id := idx.Pages[e.oldKey]
		delete(idx.Pages, e.oldKey)
		idx.Pages[e.newKey] = id
	}
	evictHistorySnapCacheNote(filepath.Clean(historyRootDir()), "")
	return saveHistoryIndexLocked(idx)
}

type diffOp uint8

const (
	diffKeep diffOp = iota
	diffDel
	diffIns
)

// DiffHistoryLines computes a line-level diff for version history, ignoring
// blank lines so whitespace-only changes never appear as diff noise or skew alignment.
func DiffHistoryLines(oldText, newText string) []model.DiffLine {
	oldLines, oldNums := filterNonBlankDiffLines(oldText)
	newLines, newNums := filterNonBlankDiffLines(newText)
	if len(oldLines) == 0 && len(newLines) == 0 {
		return nil
	}
	diff := DiffLines(strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"))
	for i := range diff {
		if diff[i].OldLine > 0 && diff[i].OldLine <= len(oldNums) {
			diff[i].OldLine = oldNums[diff[i].OldLine-1]
		}
		if diff[i].NewLine > 0 && diff[i].NewLine <= len(newNums) {
			diff[i].NewLine = newNums[diff[i].NewLine-1]
		}
	}
	return diff
}

func filterNonBlankDiffLines(s string) ([]string, []int) {
	raw := splitDiffLines(s)
	if len(raw) == 0 {
		return nil, nil
	}
	lines := make([]string, 0, len(raw))
	nums := make([]int, 0, len(raw))
	for i, line := range raw {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
		nums = append(nums, i+1)
	}
	return lines, nums
}

// DiffLines computes a Myers line-level diff between oldText and newText.
func DiffLines(oldText, newText string) []model.DiffLine {
	if oldText == newText {
		if oldText == "" {
			return nil
		}
		lines := splitDiffLines(oldText)
		out := make([]model.DiffLine, len(lines))
		for i, line := range lines {
			out[i] = model.DiffLine{
				Kind:    model.DiffEqual,
				OldLine: i + 1,
				NewLine: i + 1,
				Text:    line,
			}
		}
		return out
	}

	a := splitDiffLines(oldText)
	b := splitDiffLines(newText)
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}

	// Trim identical prefix & suffix in O(N) so Myers only touches the changed window.
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}

	aMid := a[prefix : n-suffix]
	bMid := b[prefix : m-suffix]

	out := make([]model.DiffLine, 0, max(n, m)+16)
	for i := 0; i < prefix; i++ {
		out = append(out, model.DiffLine{
			Kind:    model.DiffEqual,
			OldLine: i + 1,
			NewLine: i + 1,
			Text:    a[i],
		})
	}

	if len(aMid) == 0 {
		for j, line := range bMid {
			out = append(out, model.DiffLine{
				Kind:    model.DiffInsert,
				NewLine: prefix + j + 1,
				Text:    line,
			})
		}
	} else if len(bMid) == 0 {
		for i, line := range aMid {
			out = append(out, model.DiffLine{
				Kind:    model.DiffDelete,
				OldLine: prefix + i + 1,
				Text:    line,
			})
		}
	} else {
		ops := myersDiffLines(aMid, bMid)
		oi, ni := 0, 0
		for _, op := range ops {
			switch op {
			case diffKeep:
				if oi >= len(aMid) || ni >= len(bMid) {
					continue
				}
				out = append(out, model.DiffLine{
					Kind:    model.DiffEqual,
					OldLine: prefix + oi + 1,
					NewLine: prefix + ni + 1,
					Text:    aMid[oi],
				})
				oi++
				ni++
			case diffDel:
				if oi >= len(aMid) {
					continue
				}
				out = append(out, model.DiffLine{
					Kind:    model.DiffDelete,
					OldLine: prefix + oi + 1,
					Text:    aMid[oi],
				})
				oi++
			case diffIns:
				if ni >= len(bMid) {
					continue
				}
				out = append(out, model.DiffLine{
					Kind:    model.DiffInsert,
					NewLine: prefix + ni + 1,
					Text:    bMid[ni],
				})
				ni++
			}
		}
		for oi < len(aMid) {
			out = append(out, model.DiffLine{
				Kind:    model.DiffDelete,
				OldLine: prefix + oi + 1,
				Text:    aMid[oi],
			})
			oi++
		}
		for ni < len(bMid) {
			out = append(out, model.DiffLine{
				Kind:    model.DiffInsert,
				NewLine: prefix + ni + 1,
				Text:    bMid[ni],
			})
			ni++
		}
	}

	aSufBase := n - suffix
	bSufBase := m - suffix
	for i := 0; i < suffix; i++ {
		out = append(out, model.DiffLine{
			Kind:    model.DiffEqual,
			OldLine: aSufBase + i + 1,
			NewLine: bSufBase + i + 1,
			Text:    a[aSufBase+i],
		})
	}
	return out
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	if strings.IndexByte(s, '\r') >= 0 {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func myersDiffLines(a, b []string) []diffOp {
	n, m := len(a), len(b)
	if n == 0 {
		ops := make([]diffOp, m)
		for i := range ops {
			ops[i] = diffIns
		}
		return ops
	}
	if m == 0 {
		ops := make([]diffOp, n)
		for i := range ops {
			ops[i] = diffDel
		}
		return ops
	}

	// Intern middle lines to compact uint32 IDs so Myers inner loop compares integers.
	intern := make(map[string]uint32, n+m)
	aID := make([]uint32, n)
	bID := make([]uint32, m)
	var nextID uint32 = 1
	for i, line := range a {
		id, ok := intern[line]
		if !ok {
			id = nextID
			nextID++
			intern[line] = id
		}
		aID[i] = id
	}
	for i, line := range b {
		id, ok := intern[line]
		if !ok {
			id = nextID
			nextID++
			intern[line] = id
		}
		bID[i] = id
	}

	maxD := n + m
	if maxD > maxMyersDiffDepth {
		maxD = maxMyersDiffDepth
	}
	offset := maxD + 1
	slots := 2*maxD + 3
	v := make([]int, slots)
	trace := make([][]int, 0, min(maxD+1, 128))
	reachedD := -1

	for d := 0; d <= maxD; d++ {
		snap := make([]int, 2*d+1)
		copy(snap, v[offset-d:offset+d+1])
		trace = append(trace, snap)

		found := false
		for k := -d; k <= d; k += 2 {
			kIdx := k + offset
			if kIdx < 0 || kIdx >= slots {
				return replaceAllOps(n, m)
			}
			var fromBelow bool
			if k == -d {
				fromBelow = true
			} else if k == d {
				fromBelow = false
			} else {
				leftIdx, downIdx := k-1+offset, k+1+offset
				if leftIdx < 0 || downIdx >= slots {
					return replaceAllOps(n, m)
				}
				fromBelow = v[leftIdx] < v[downIdx]
			}
			var x int
			if fromBelow {
				downIdx := k + 1 + offset
				if downIdx < 0 || downIdx >= slots {
					return replaceAllOps(n, m)
				}
				x = v[downIdx]
			} else {
				leftIdx := k - 1 + offset
				if leftIdx < 0 || leftIdx >= slots {
					return replaceAllOps(n, m)
				}
				x = v[leftIdx] + 1
			}
			if x > n {
				return replaceAllOps(n, m)
			}
			y := x - k
			if y < 0 {
				return replaceAllOps(n, m)
			}
			for x < n && y < m && aID[x] == bID[y] {
				x++
				y++
			}
			v[kIdx] = x
			if x >= n && y >= m {
				reachedD = d
				found = true
				break
			}
		}
		if found {
			break
		}
	}

	if reachedD < 0 {
		return replaceAllOps(n, m)
	}
	ops, ok := backtrackMyers(trace, reachedD, n, m)
	if !ok {
		return replaceAllOps(n, m)
	}
	return ops
}

func replaceAllOps(n, m int) []diffOp {
	ops := make([]diffOp, 0, n+m)
	for range n {
		ops = append(ops, diffDel)
	}
	for range m {
		ops = append(ops, diffIns)
	}
	return ops
}

func backtrackMyers(trace [][]int, d, n, m int) ([]diffOp, bool) {
	var ops []diffOp
	x, y := n, m

	for step := d; step >= 1; step-- {
		vPrev := trace[step]
		snapOffset := step
		k := x - y
		var fromBelow bool
		if k == -step {
			fromBelow = true
		} else if k == step {
			fromBelow = false
		} else {
			leftIdx, downIdx := k-1+snapOffset, k+1+snapOffset
			if leftIdx < 0 || downIdx >= len(vPrev) {
				return nil, false
			}
			fromBelow = vPrev[leftIdx] < vPrev[downIdx]
		}
		prevK := k - 1
		if fromBelow {
			prevK = k + 1
		}
		prevIdx := prevK + snapOffset
		if prevIdx < 0 || prevIdx >= len(vPrev) {
			return nil, false
		}
		prevX := vPrev[prevIdx]
		prevY := prevX - prevK
		if prevY < 0 || prevX > x || prevY > y {
			return nil, false
		}
		for x > prevX && y > prevY {
			ops = append(ops, diffKeep)
			x--
			y--
		}
		if x == prevX && y == prevY+1 {
			ops = append(ops, diffIns)
			y--
		} else if y == prevY && x == prevX+1 {
			ops = append(ops, diffDel)
			x--
		} else {
			return nil, false
		}
	}

	if x != y && x != 0 && y != 0 {
		return nil, false
	}
	for x > 0 && y > 0 {
		ops = append(ops, diffKeep)
		x--
		y--
	}
	for x > 0 {
		ops = append(ops, diffDel)
		x--
	}
	for y > 0 {
		ops = append(ops, diffIns)
		y--
	}

	for l, r := 0, len(ops)-1; l < r; l, r = l+1, r-1 {
		ops[l], ops[r] = ops[r], ops[l]
	}
	return ops, true
}
