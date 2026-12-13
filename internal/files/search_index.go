package files

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"block/internal/fuzzy"
	"block/internal/model"
	"block/internal/theme"

	"github.com/klauspost/compress/s2"
)

const (
	// searchIndexMaxBytes caps stored Markdown bytes across all
	// indexed notebook roots so the search index stays comfortably inside the
	// 256 MiB GOMEMLIMIT configured in internal/app/memory.go.
	searchIndexMaxBytes int64 = 64 << 20
	// Small notebooks fit as-is. Compress only substantial collections,
	// where it avoids evicting bodies and rereading them on each keystroke.
	compactSearchRootBytes = 8 << 20
	compactSearchFileBytes = 8 << 10
	// searchIndexMaxWorkers bounds concurrent disk reads when warming or refreshing.
	searchIndexMaxWorkers = 6
	// searchRefreshMinInterval avoids redundant directory stat walks when search
	// is closed and reopened rapidly within a couple of seconds.
	searchRefreshMinInterval = 2 * time.Second
)

type indexedFile struct {
	path                 string
	notebook             string
	stem                 string
	relStem              string
	modTimeNano          int64
	size                 int64
	data                 []byte
	hasData              bool
	compressed           bool
	tooLargeOrBinary     bool
	hasASCIIFoldNonASCII bool
	hasCaseFoldNonASCII  bool
	hanInitialMask       uint32
	firstLine            string
	filter               *bodyFilter
}

type searchIndexRootKey struct {
	root    string
	optsKey string
}

type indexedRoot struct {
	root        string
	optsKey     string
	opts        ScanOptions
	files       []*indexedFile
	byPath      map[string]*indexedFile
	bodyBytes   int64
	lastRefresh time.Time
	lastUsed    time.Time
}

type rootRefresh struct {
	done        chan struct{}
	invalidated bool
	files       []*indexedFile
	changed     bool
	err         error
}

type searchIndex struct {
	mu         sync.RWMutex
	roots      map[searchIndexRootKey]*indexedRoot
	byPath     map[string]*indexedFile
	totalBytes int64
	refreshing map[searchIndexRootKey]*rootRefresh
	version    atomic.Uint64
}

// SearchIndexVersion returns a monotonically increasing revision incremented
// whenever any indexed file is added, modified, moved, or removed.
func SearchIndexVersion() uint64 {
	return defaultSearchIdx.version.Load()
}

var defaultSearchIdx = &searchIndex{
	roots:      make(map[searchIndexRootKey]*indexedRoot),
	byPath:     make(map[string]*indexedFile),
	refreshing: make(map[searchIndexRootKey]*rootRefresh),
}

func searchOptsFingerprint(opts ScanOptions) string {
	var b strings.Builder
	if opts.ShowHidden {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	if opts.HideAssets {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	b.WriteString(strings.ToLower(strings.TrimSpace(opts.AssetsFolder)))
	if len(opts.IgnoredDirs) > 0 {
		dirs := make([]string, 0, len(opts.IgnoredDirs))
		for d := range opts.IgnoredDirs {
			dirs = append(dirs, filepath.Clean(d))
		}
		sort.Strings(dirs)
		for _, d := range dirs {
			b.WriteByte('|')
			b.WriteString(d)
		}
	}
	return b.String()
}

// A negative filter for larger notes. Hash collisions only cause a scan,
// never a hit: actual matching and highlight offsets still use the body.
type bodyFilter struct {
	bits         [16]uint64
	readings     fuzzy.HanReadings
	beforeBridge uint32
}

func filterBit(key uint32) uint32 { return (key * 0x9e3779b1) >> 22 }
func (h *bodyFilter) add(key uint32) {
	k := filterBit(key)
	h.bits[k/64] |= 1 << (k % 64)
}
func (h *bodyFilter) has(key uint32) bool {
	k := filterBit(key)
	return h.bits[k/64]&(1<<(k%64)) != 0
}
func asciiPair(a, b byte) uint32 { return 0x110000 + uint32(a)*128 + uint32(b) }
func indexLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}
func (h *bodyFilter) addASCII(a, b byte) {
	a = indexLower(a)
	if b < utf8.RuneSelf {
		h.add(asciiPair(a, indexLower(b)))
	}
	// Literal prefixes may run straight into a Han syllable, or across
	// separators that the pinyin matcher accepts between syllables.
	if a >= 'a' && a <= 'z' && (b >= utf8.RuneSelf || b == ' ' || b == '-' || b == '_' || b == '/' || b == '.') {
		h.beforeBridge |= 1 << (a - 'a')
	}
}

func (f *indexedFile) mayContainLiteral(raw, folded string, ascii bool) bool {
	h := f.filter
	if h == nil || !f.hasData {
		return true
	}
	if ascii && !f.hasASCIIFoldNonASCII {
		for i := 1; i < len(folded); i++ {
			if !h.has(asciiPair(folded[i-1], folded[i])) {
				return false
			}
		}
	} else if !ascii && !f.hasCaseFoldNonASCII && raw == folded {
		for _, r := range raw {
			if r >= utf8.RuneSelf && !h.has(uint32(r)) {
				return false
			}
		}
	}
	return true
}

func (f *indexedFile) analyze(raw []byte) bool {
	if len(raw) >= 4096 {
		f.filter = new(bodyFilter)
	}
	var valid bool
	f.hasASCIIFoldNonASCII, f.hasCaseFoldNonASCII, f.hanInitialMask, valid = analyzeIndexedBytes(raw, f.filter)
	if !valid {
		f.filter = nil
		return false
	}
	f.firstLine = firstContentLineBytes(raw)
	return true
}

func analyzeIndexedBytes(data []byte, h *bodyFilter) (hasASCIIFoldNonASCII, hasCaseFoldNonASCII bool, hanInitialMask uint32, valid bool) {
	// Non-ASCII metadata only records presence. Remember exact runes so
	// matching low bytes can at worst cause a repeated lookup.
	var recent [256]rune
	var readings *fuzzy.HanReadings
	if h != nil {
		readings = &h.readings
	}
	for i := 0; i < len(data); {
		if data[i] < utf8.RuneSelf {
			if h != nil && i+1 < len(data) {
				h.addASCII(data[i], data[i+1])
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRune(data[i:])
		// An ASCII byte already took the fast path. Width one here can only
		// indicate malformed UTF-8, unlike a correctly encoded U+FFFD.
		if sz == 1 {
			return false, false, 0, false
		}
		i += sz
		slot := byte(r)
		if recent[slot] == r {
			continue
		}
		recent[slot] = r
		if h != nil {
			h.add(uint32(r))
		}
		if r >= 0x4E00 && r <= 0x9FFF {
			hanInitialMask |= fuzzy.IndexHan(r, readings)
			continue
		}
		// Fast skip common CJK/Hangul/Kana/CJK punctuation ranges that never case-fold.
		if (r >= 0xAC00 && r <= 0xD7A3) || (r >= 0x3000 && r <= 0x30FF) || (r >= 0x3400 && r <= 0x4DBF) || (r >= 0xF900 && r <= 0xFAFF) {
			continue
		}
		switch r {
		case 'ß', 'ẞ', '\u0130', '\u212A', '\u017F', '\u0307':
			hasASCIIFoldNonASCII = true
			hasCaseFoldNonASCII = true
		default:
			if !hasCaseFoldNonASCII && unicode.ToLower(r) != r {
				hasCaseFoldNonASCII = true
			}
		}
	}
	return hasASCIIFoldNonASCII, hasCaseFoldNonASCII, hanInitialMask, true
}

// The cache owns compact bytes. A scan worker borrows a decode buffer for
// its whole pass, and only for files that pass the negative filter.
type searchBuffer struct{ data []byte }

var searchBuffers = sync.Pool{New: func() any { return new(searchBuffer) }}

func (b *searchBuffer) release() {
	if cap(b.data) <= 256<<10 {
		searchBuffers.Put(b)
	}
}

func (f *indexedFile) setData(raw []byte, owned, compact bool) {
	if len(raw) > maxSearchFileBytes || !f.analyze(raw) {
		f.tooLargeOrBinary = true
		return
	}
	f.hasData = true
	if compact && len(raw) >= compactSearchFileBytes {
		buf := searchBuffers.Get().(*searchBuffer)
		buf.data = s2.EncodeSnappy(buf.data[:cap(buf.data)], raw)
		if len(buf.data) <= len(raw)*3/4 {
			f.data = bytes.Clone(buf.data)
			f.compressed = true
		}
		buf.release()
		if f.compressed {
			return
		}
	}
	if !owned {
		raw = bytes.Clone(raw)
	}
	f.data = raw
}

// Borrow a worker-local buffer for large candidate files instead of
// allocating a full uncompressed copy of every note during a cold scan.
// A size change or short read falls back to a normal complete read.
func (b *searchBuffer) read(path string, size int64) ([]byte, error) {
	if cap(b.data) < int(size)+1 {
		b.data = make([]byte, size+1)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	n, err := file.Read(b.data[:size+1])
	_ = file.Close()
	if err == nil && int64(n) == size {
		return b.data[:n], nil
	}
	return os.ReadFile(path)
}

func buildIndexedFile(d discoveredSearchFile, allowBody bool, scratch *searchBuffer) *indexedFile {
	f := &indexedFile{
		path: d.fullPath, notebook: d.notebook, stem: d.stem, relStem: d.relStem,
		size: d.info.Size(), modTimeNano: d.info.ModTime().UnixNano(),
	}
	if f.size > maxSearchFileBytes {
		f.tooLargeOrBinary = true
		return f
	}
	if !allowBody {
		return f
	}
	borrow := scratch != nil && f.size >= compactSearchFileBytes
	var raw []byte
	var err error
	if borrow {
		raw, err = scratch.read(f.path, f.size)
	} else {
		raw, err = os.ReadFile(f.path)
	}
	if err != nil {
		f.tooLargeOrBinary = true
		return f
	}
	f.setData(raw, !borrow, borrow)
	return f
}

func buildIndexedFileFromBytes(fullPath, stem, relStem, notebook string, modTimeNano, size int64, raw []byte, compact bool) *indexedFile {
	f := &indexedFile{
		path:        fullPath,
		notebook:    notebook,
		stem:        stem,
		relStem:     relStem,
		modTimeNano: modTimeNano,
		size:        size,
	}
	f.setData(raw, false, compact)
	return f
}

type discoveredSearchFile struct {
	fullPath string
	stem     string
	relStem  string
	notebook string
	info     os.FileInfo
}

func collectRootSearchFiles(ctx context.Context, root string, opts ScanOptions) ([]discoveredSearchFile, error) {
	cleanRoot := filepath.Clean(root)
	if theme.IsSearchFolderIgnored(cleanRoot) {
		return nil, nil
	}
	if info, err := os.Stat(cleanRoot); err != nil || !info.IsDir() {
		return nil, nil
	}
	notebookName := filepath.Base(cleanRoot)
	seen := make(map[string]bool)
	var out []discoveredSearchFile
	var walk func(dir, relPrefix string, depth int) error
	walk = func(dir, relPrefix string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxScanDepth || theme.IsSearchFolderIgnored(dir) {
			return nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			rawName := entry.Name()
			mode := entry.Type()
			if mode.IsDir() {
				if isIgnoredDir(rawName, opts) {
					continue
				}
				fullPath := filepath.Join(dir, rawName)
				nextPrefix := rawName
				if relPrefix != "" {
					nextPrefix = relPrefix + "/" + rawName
				}
				if err := walk(fullPath, nextPrefix, depth+1); err != nil {
					return err
				}
				continue
			}
			if isCommonIgnoredName(rawName) || (!opts.ShowHidden && strings.HasPrefix(rawName, ".")) {
				continue
			}
			if markdownExtension(rawName) == "" {
				continue
			}
			fullPath := filepath.Join(dir, rawName)
			var fileInfo os.FileInfo
			if mode&os.ModeSymlink != 0 {
				st, statErr := os.Stat(fullPath)
				if statErr != nil || !st.Mode().IsRegular() {
					continue
				}
				fileInfo = st
			} else if !mode.IsRegular() {
				continue
			} else {
				info, infoErr := entry.Info()
				if infoErr != nil {
					continue
				}
				fileInfo = info
			}
			if seen[fullPath] {
				continue
			}
			seen[fullPath] = true
			stem := DisplayName(rawName)
			relStem := stem
			if relPrefix != "" {
				relStem = relPrefix + "/" + stem
			}
			out = append(out, discoveredSearchFile{
				fullPath: fullPath,
				stem:     stem,
				relStem:  relStem,
				notebook: notebookName,
				info:     fileInfo,
			})
		}
		return nil
	}
	if err := walk(cleanRoot, "", 0); err != nil {
		return nil, err
	}
	return out, nil
}

func scanIndexedRoot(ctx context.Context, cleanRoot, optsKey string, opts ScanOptions, previous []*indexedFile, bodyBudget int64) (*indexedRoot, bool, error) {
	discovered, err := collectRootSearchFiles(ctx, cleanRoot, opts)
	if err != nil {
		return nil, false, err
	}
	n := len(discovered)
	files := make([]*indexedFile, n)
	// Notifications replace the file slice, but mutate the live path map.
	// Only read the immutable slice outside the lock. Reuse this map below.
	byPath := make(map[string]*indexedFile, n)
	for _, f := range previous {
		byPath[f.path] = f
	}
	changed := previous == nil || len(previous) != n

	var toRead []int
	var cachedBytes atomic.Int64
	if bodyBudget < 0 {
		bodyBudget = 0
	}

	var totalSize int64
	for i, d := range discovered {
		if d.info.Size() <= maxSearchFileBytes {
			totalSize += d.info.Size()
		}
		if old := byPath[d.fullPath]; old != nil &&
			old.stem == d.stem && old.relStem == d.relStem && old.notebook == d.notebook &&
			old.modTimeNano == d.info.ModTime().UnixNano() && old.size == d.info.Size() {
			files[i] = old
			cachedBytes.Add(int64(len(old.data)))
			continue
		}
		changed = true
		toRead = append(toRead, i)
	}

	if len(toRead) > 0 {
		var next atomic.Int64
		// Reserve the source size before reading, then return the saving
		// immediately. Concurrent workers cannot overbook the body budget.
		read := func() {
			var scratch *searchBuffer
			if totalSize >= compactSearchRootBytes {
				scratch = new(searchBuffer)
			}
			for ctx.Err() == nil {
				pos := int(next.Add(1) - 1)
				if pos >= len(toRead) {
					return
				}
				i := toRead[pos]
				d := discovered[i]
				size := d.info.Size()
				allow := size <= maxSearchFileBytes
				if allow && cachedBytes.Add(size) > bodyBudget {
					cachedBytes.Add(-size)
					allow = false
				}
				f := buildIndexedFile(d, allow, scratch)
				if allow {
					used := int64(len(f.data))
					if cachedBytes.Add(used-size) > bodyBudget && used > size {
						cachedBytes.Add(-used)
						f.data, f.hasData, f.compressed, f.filter = nil, false, false, nil
					}
				}
				files[i] = f
			}
		}
		var wg sync.WaitGroup
		workers := min(max(1, runtime.GOMAXPROCS(0)), searchIndexMaxWorkers, len(toRead))
		for i := 1; i < workers; i++ {
			wg.Go(read)
		}
		read()
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
	}

	clear(byPath)
	var actualBytes int64
	for _, f := range files {
		if f == nil {
			continue
		}
		byPath[f.path] = f
		if f.hasData {
			actualBytes += int64(len(f.data))
		}
	}
	now := time.Now()
	return &indexedRoot{
		root:        cleanRoot,
		optsKey:     optsKey,
		opts:        opts,
		files:       files,
		byPath:      byPath,
		bodyBytes:   actualBytes,
		lastRefresh: now,
		lastUsed:    now,
	}, changed, nil
}

func (idx *searchIndex) storeRootLocked(key searchIndexRootKey, next *indexedRoot) {
	if old, ok := idx.roots[key]; ok {
		idx.totalBytes -= old.bodyBytes
		for p, f := range old.byPath {
			if idx.byPath[p] == f {
				delete(idx.byPath, p)
			}
		}
	}
	idx.roots[key] = next
	idx.totalBytes += next.bodyBytes
	for p, f := range next.byPath {
		idx.byPath[p] = f
	}
	idx.evictOverflowLocked(key)
}

func (idx *searchIndex) evictOverflowLocked(keep searchIndexRootKey) {
	for idx.totalBytes > searchIndexMaxBytes && len(idx.roots) > 1 {
		var oldestKey searchIndexRootKey
		var oldestTime time.Time
		found := false
		for k, r := range idx.roots {
			if k == keep {
				continue
			}
			if !found || r.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = r.lastUsed
				found = true
			}
		}
		if !found {
			break
		}
		ev := idx.roots[oldestKey]
		delete(idx.roots, oldestKey)
		idx.totalBytes -= ev.bodyBytes
		for p, f := range ev.byPath {
			if idx.byPath[p] == f {
				delete(idx.byPath, p)
			}
		}
	}
}

func (idx *searchIndex) getOrBuildRoot(ctx context.Context, root string, opts ScanOptions) ([]*indexedFile, error) {
	files, _, err := idx.loadRoot(ctx, root, opts, false, false)
	return files, err
}

// Share one scan per root between background warming, refreshes and searches.
// A warm query may keep reading the last published slice during a refresh.
func (idx *searchIndex) loadRoot(ctx context.Context, root string, opts ScanOptions, refresh, skipRecent bool) ([]*indexedFile, bool, error) {
	key := searchIndexRootKey{root: root, optsKey: searchOptsFingerprint(opts)}
	idx.mu.Lock()
	for {
		if r := idx.roots[key]; r != nil && (!refresh || skipRecent && time.Since(r.lastRefresh) < searchRefreshMinInterval) {
			r.lastUsed = time.Now()
			files := r.files
			idx.mu.Unlock()
			return files, false, nil
		}
		pending := idx.refreshing[key]
		if pending == nil {
			break
		}
		idx.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-pending.done:
			if (pending.err == context.Canceled || pending.err == context.DeadlineExceeded) && ctx.Err() == nil {
				// The search that began the scan went away. A live waiter can take over.
				idx.mu.Lock()
				continue
			}
			return pending.files, pending.changed, pending.err
		}
	}
	job := &rootRefresh{done: make(chan struct{})}
	idx.refreshing[key] = job
	for {
		job.invalidated = false
		var previous []*indexedFile
		otherBytes := idx.totalBytes
		prev := idx.roots[key]
		if prev != nil {
			previous = prev.files
			otherBytes -= prev.bodyBytes
		}
		idx.mu.Unlock()

		budget := max(searchIndexMaxBytes-otherBytes, searchIndexMaxBytes/2)
		next, changed, err := scanIndexedRoot(ctx, root, key.optsKey, opts, previous, budget)
		idx.mu.Lock()
		if err == nil && job.invalidated {
			// An in-app write or move raced the directory walk. Never let
			// the older scan overwrite the newer notification.
			continue
		}
		if err == nil {
			if !changed && prev != nil && idx.roots[key] == prev {
				prev.lastRefresh = next.lastRefresh
				job.files = prev.files
			} else {
				idx.storeRootLocked(key, next)
				job.files = next.files
			}
			if changed {
				idx.version.Add(1)
			}
		}
		job.err, job.changed = err, changed
		delete(idx.refreshing, key)
		close(job.done)
		idx.mu.Unlock()
		return job.files, job.changed, job.err
	}
}

func (idx *searchIndex) invalidateScansLocked(path string) {
	for key, job := range idx.refreshing {
		if isPathWithinCleanRoot(path, key.root) || isPathWithinCleanRoot(key.root, path) {
			job.invalidated = true
		}
	}
}

// IsSearchIndexWarm reports whether every valid non-ignored root in roots
// is already loaded in the in-memory search index for opts.
func IsSearchIndexWarm(roots []string, opts ScanOptions) bool {
	if len(roots) == 0 {
		return false
	}
	optsKey := searchOptsFingerprint(opts)
	defaultSearchIdx.mu.RLock()
	defer defaultSearchIdx.mu.RUnlock()
	checked := 0
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		clean := filepath.Clean(root)
		if theme.IsSearchFolderIgnored(clean) {
			continue
		}
		checked++
		if defaultSearchIdx.roots[searchIndexRootKey{root: clean, optsKey: optsKey}] == nil {
			return false
		}
	}
	return checked > 0
}

// WarmSearchIndexAsync builds the in-memory search index in the background for
// any roots not yet indexed.
func WarmSearchIndexAsync(roots []string, opts ScanOptions) {
	if len(roots) == 0 {
		return
	}
	rootsCopy := append([]string(nil), roots...)
	go func() {
		for _, root := range rootsCopy {
			if root = strings.TrimSpace(root); root != "" && !theme.IsSearchFolderIgnored(filepath.Clean(root)) {
				_, _ = defaultSearchIdx.getOrBuildRoot(context.Background(), filepath.Clean(root), opts)
			}
		}
	}()
}

// RefreshSearchIndexAsync incrementally checks disk mtimes/sizes for roots in
// the background and updates only added, removed, or modified files. If any
// indexed file changed and onChanged is non-nil, onChanged is called once.
func RefreshSearchIndexAsync(roots []string, opts ScanOptions, onChanged func()) {
	refreshSearchIndexAsync(roots, opts, false, onChanged)
}

// RefreshSearchIndexIfStaleAsync is like RefreshSearchIndexAsync, but skips roots
// that were already verified within searchRefreshMinInterval so rapidly closing
// and reopening search does zero redundant directory walks.
func RefreshSearchIndexIfStaleAsync(roots []string, opts ScanOptions, onChanged func()) {
	refreshSearchIndexAsync(roots, opts, true, onChanged)
}

func refreshSearchIndexAsync(roots []string, opts ScanOptions, skipRecent bool, onChanged func()) {
	if len(roots) == 0 {
		return
	}
	seen := make(map[string]bool, len(roots))
	var cleanRoots []string
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		clean := filepath.Clean(root)
		if seen[clean] || theme.IsSearchFolderIgnored(clean) {
			continue
		}
		seen[clean] = true
		cleanRoots = append(cleanRoots, clean)
	}
	if len(cleanRoots) == 0 {
		return
	}

	go func() {
		anyChanged := false
		for _, clean := range cleanRoots {
			_, changed, err := defaultSearchIdx.loadRoot(context.Background(), clean, opts, true, skipRecent)
			anyChanged = anyChanged || (err == nil && changed)
		}
		if anyChanged && onChanged != nil {
			onChanged()
		}
	}()
}

// ReadCachedNoteBytes returns the cached UTF-8 bytes of path from the in-memory
// search index when available and still matching disk size/mtime (or fresh).
func ReadCachedNoteBytes(path string) ([]byte, int64, int64, bool) {
	if path == "" {
		return nil, 0, 0, false
	}
	clean := filepath.Clean(path)
	defaultSearchIdx.mu.RLock()
	f := defaultSearchIdx.byPath[clean]
	defaultSearchIdx.mu.RUnlock()
	if f == nil || !f.hasData {
		return nil, 0, 0, false
	}
	if f.compressed {
		data, err := s2.Decode(nil, f.data)
		return data, f.modTimeNano, f.size, err == nil
	}
	return f.data, f.modTimeNano, f.size, true
}

// NotifySearchIndexFileChanged updates an existing indexed note in place (or
// inserts it into any matching indexed root) after an in-app write.
func NotifySearchIndexFileChanged(path string, content []byte) {
	if path == "" || markdownExtension(filepath.Base(path)) == "" {
		return
	}
	clean := filepath.Clean(path)
	var modTimeNano int64
	size := int64(len(content))
	if info, err := os.Stat(clean); err == nil {
		modTimeNano = info.ModTime().UnixNano()
		size = info.Size()
	} else {
		modTimeNano = time.Now().UnixNano()
	}

	defaultSearchIdx.mu.Lock()
	defer defaultSearchIdx.mu.Unlock()
	defaultSearchIdx.invalidateScansLocked(clean)

	for _, r := range defaultSearchIdx.roots {
		if !isPathWithinCleanRoot(clean, r.root) {
			continue
		}
		rel, err := filepath.Rel(r.root, clean)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		if !r.opts.ShowHidden && hasHiddenSegment(rel) {
			continue
		}
		rawName := filepath.Base(clean)
		stem := DisplayName(rawName)
		relDir := filepath.Dir(rel)
		relStem := stem
		if relDir != "." && relDir != "" {
			relStem = filepath.ToSlash(relDir) + "/" + stem
		}
		notebook := filepath.Base(r.root)
		compact := defaultSearchIdx.totalBytes >= compactSearchRootBytes
		if old := r.byPath[clean]; old != nil && old.compressed {
			compact = true
		}
		nf := buildIndexedFileFromBytes(clean, stem, relStem, notebook, modTimeNano, size, content, compact)

		available := searchIndexMaxBytes - defaultSearchIdx.totalBytes
		if old := r.byPath[clean]; old != nil {
			available += int64(len(old.data))
		}
		if int64(len(nf.data)) > available {
			nf.data, nf.hasData, nf.compressed, nf.filter = nil, false, false, nil
		}
		if old, exists := r.byPath[clean]; exists {
			delta := int64(len(nf.data)) - int64(len(old.data))
			r.bodyBytes += delta
			defaultSearchIdx.totalBytes += delta
			r.byPath[clean] = nf
			nextFiles := make([]*indexedFile, len(r.files))
			copy(nextFiles, r.files)
			for i, it := range nextFiles {
				if it.path == clean {
					nextFiles[i] = nf
					break
				}
			}
			r.files = nextFiles
		} else {
			r.bodyBytes += int64(len(nf.data))
			defaultSearchIdx.totalBytes += int64(len(nf.data))
			r.byPath[clean] = nf
			nextFiles := make([]*indexedFile, len(r.files)+1)
			copy(nextFiles, r.files)
			nextFiles[len(r.files)] = nf
			r.files = nextFiles
		}
		defaultSearchIdx.byPath[clean] = nf
		defaultSearchIdx.version.Add(1)
	}
}

// NotifySearchIndexFileRemoved removes path (or any files under directory path)
// from the in-memory search index.
func NotifySearchIndexFileRemoved(path string) {
	if path == "" {
		return
	}
	clean := filepath.Clean(path)
	prefix := clean + string(filepath.Separator)

	defaultSearchIdx.mu.Lock()
	defer defaultSearchIdx.mu.Unlock()
	defaultSearchIdx.invalidateScansLocked(clean)

	for _, r := range defaultSearchIdx.roots {
		removedAny := false
		for p := range r.byPath {
			if p == clean || strings.HasPrefix(p, prefix) {
				removedAny = true
				break
			}
		}
		if !removedAny {
			continue
		}
		nextFiles := make([]*indexedFile, 0, len(r.files))
		for _, it := range r.files {
			if it.path == clean || strings.HasPrefix(it.path, prefix) {
				delete(r.byPath, it.path)
				if defaultSearchIdx.byPath[it.path] == it {
					delete(defaultSearchIdx.byPath, it.path)
				}
				if it.hasData {
					r.bodyBytes -= int64(len(it.data))
					defaultSearchIdx.totalBytes -= int64(len(it.data))
				}
				continue
			}
			nextFiles = append(nextFiles, it)
		}
		r.files = nextFiles
		defaultSearchIdx.version.Add(1)
	}
}

// NotifySearchIndexPathMoved updates the index after a file or folder rename/move.
func NotifySearchIndexPathMoved(oldPath, newPath string) {
	if oldPath != "" {
		NotifySearchIndexFileRemoved(oldPath)
	}
	if newPath == "" {
		return
	}
	cleanNew := filepath.Clean(newPath)
	info, err := os.Stat(cleanNew)
	if err != nil {
		return
	}
	if info.IsDir() {
		// A cold root may have enumerated the directory without publishing
		// a file slice yet. Invalidate that scan as well as refreshing warm roots.
		defaultSearchIdx.mu.Lock()
		defaultSearchIdx.invalidateScansLocked(cleanNew)
		var toRefresh []struct {
			root string
			opts ScanOptions
		}
		for _, r := range defaultSearchIdx.roots {
			if isPathWithinCleanRoot(cleanNew, r.root) || isPathWithinCleanRoot(r.root, cleanNew) {
				toRefresh = append(toRefresh, struct {
					root string
					opts ScanOptions
				}{r.root, r.opts})
			}
		}
		defaultSearchIdx.mu.Unlock()
		for _, item := range toRefresh {
			RefreshSearchIndexAsync([]string{item.root}, item.opts, nil)
		}
		return
	}
	if markdownExtension(filepath.Base(cleanNew)) == "" || info.Size() > maxSearchFileBytes {
		return
	}
	if raw, err := os.ReadFile(cleanNew); err == nil {
		NotifySearchIndexFileChanged(cleanNew, raw)
	}
}

func isPathWithinCleanRoot(cleanPath, cleanRoot string) bool {
	if cleanPath == cleanRoot {
		return true
	}
	return strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator))
}

func hasHiddenSegment(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(seg, ".") && seg != "." {
			return true
		}
	}
	return false
}

// CountExactMatchesBytes counts non-overlapping literal case-insensitive matches
// of query in raw UTF-8 bytes in O(N) time without allocating.
func CountExactMatchesBytes(data []byte, query string) int {
	q := strings.TrimSpace(query)
	if q == "" || len(data) == 0 {
		return 0
	}
	folded := fuzzy.FoldString(q)
	if folded == "" {
		return 0
	}
	if fuzzy.IsASCII(folded) {
		nLen := len(folded)
		var lps []int
		if nLen >= 8 {
			lps = buildKMPTable(folded)
		}
		count := 0
		pos := 0
		for pos+nLen <= len(data) {
			idx, _ := indexFoldASCIIBytesCtx(context.Background(), data[pos:], folded, lps)
			if idx < 0 {
				break
			}
			count++
			pos += idx + nLen
		}
		return count
	}
	if q == folded {
		return bytes.Count(data, []byte(q))
	}
	return len(fuzzy.FindFoldRanges(string(data), q))
}

// searchIndexedFiles runs a fast multi-core search over pre-indexed in-memory files.
func searchIndexedFiles(ctx context.Context, files []*indexedFile, spec searchQuerySpec) ([]model.SearchHit, error) {
	if len(files) == 0 {
		return nil, nil
	}
	n := len(files)
	workers := min(max(runtime.GOMAXPROCS(0), 1), searchIndexMaxWorkers)
	if n < 24 {
		workers = 1
	} else if workers > n {
		workers = n
	}

	var exactTitleCount atomic.Int32
	var exactBodyCount atomic.Int32

	// Keep a title only when a later body match could improve its snippet.
	// Each worker owns a distinct slot until the first pass has joined.
	type pendingHit struct {
		checked, done bool
		title         *rankedSearchHit
	}
	var pending []pendingHit
	needPass2 := len(spec.foldedTokens) > 1 || spec.pinyinBody
	if needPass2 {
		pending = make([]pendingHit, n)
	}

	type workerOut struct {
		titles []rankedSearchHit
		bodies []rankedSearchHit
	}
	outs := make([]workerOut, workers)

	// Pass 1: Title matching + fast whole-file exact literal body matching (SIMD).
	runPass := func(pass2 bool) error {
		var nextIdx atomic.Int64
		var firstErr atomic.Value
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				buf := searchBuffers.Get().(*searchBuffer)
				defer buf.release()
				var localTitles []rankedSearchHit
				var localBodies []rankedSearchHit
				for {
					i := int(nextIdx.Add(1) - 1)
					if i >= n {
						break
					}
					if i&63 == 0 {
						if err := ctx.Err(); err != nil {
							firstErr.CompareAndSwap(nil, err)
							return
						}
					}
					if int(exactTitleCount.Load()) >= maxSearchHits {
						// Publish this worker's collected hits before leaving the pass.
						break
					}
					if pass2 && pending[i].done {
						continue
					}
					f := files[i]
					if f == nil {
						continue
					}
					skipBody := int(exactBodyCount.Load()) >= maxSearchHits
					if !pass2 {
						ranked, ok, bodyExact, err := inspectIndexedFilePass1(ctx, f, spec, skipBody, buf)
						if err != nil {
							firstErr.CompareAndSwap(nil, err)
							return
						}
						if needPass2 {
							pending[i].checked = true
							if !bodyExact && f.mayMatchSlow(spec) {
								if ok && ranked.titleMatch {
									title := ranked
									pending[i].title = &title
								}
								continue
							}
							pending[i].done = true
						}
						if !ok {
							continue
						}
						if ranked.titleMatch {
							if ranked.titleTier == 0 {
								exactTitleCount.Add(1)
							}
							localTitles = append(localTitles, ranked)
						} else {
							if ranked.bodyTier == 0 {
								exactBodyCount.Add(1)
							}
							localBodies = append(localBodies, ranked)
						}
					} else {
						// Pass 2: multi-token or strict body-pinyin fallback.
						ranked, ok, err := inspectIndexedFilePass2(ctx, f, spec, skipBody, buf, pending[i].title)
						if err != nil {
							firstErr.CompareAndSwap(nil, err)
							return
						}
						if ok {
							if ranked.titleMatch {
								if ranked.titleTier == 0 {
									exactTitleCount.Add(1)
								}
								localTitles = append(localTitles, ranked)
							} else if len(localBodies) < maxSearchHits*4 {
								localBodies = append(localBodies, ranked)
							}
						}
					}
				}
				outs[wid].titles = append(outs[wid].titles, localTitles...)
				outs[wid].bodies = append(outs[wid].bodies, localBodies...)
			}(w)
		}
		wg.Wait()
		if v := firstErr.Load(); v != nil {
			return v.(error)
		}
		return nil
	}

	if err := runPass(false); err != nil {
		return nil, err
	}
	if needPass2 && int(exactTitleCount.Load()) < maxSearchHits && int(exactBodyCount.Load()) < maxSearchHits {
		if err := runPass(true); err != nil {
			return nil, err
		}
	} else if needPass2 {
		// We skipped emitting title-only hits that deferred to Pass 2 if exactBodyCount hit cap;
		// ensure any title-matched file not yet emitted is still included.
		for i, f := range files {
			if pending[i].checked || f == nil {
				if title := pending[i].title; title != nil {
					outs[0].titles = append(outs[0].titles, *title)
				}
				continue
			}
			if titleMatched, titleTier, titleStart, titleScore := matchTitleOrPath(f.stem, f.relStem, spec); titleMatched {
				outs[0].titles = append(outs[0].titles, rankedSearchHit{
					hit: model.SearchHit{
						Path:       f.path,
						Notebook:   f.notebook,
						Title:      f.stem,
						TitleMatch: true,
						Query:      spec.raw,
						Snippet:    f.firstLine,
					},
					titleMatch: true,
					titleTier:  titleTier,
					titleStart: titleStart,
					titleScore: titleScore,
				})
			}
		}
	}

	var titleHits, bodyHits []rankedSearchHit
	for _, o := range outs {
		titleHits = append(titleHits, o.titles...)
		bodyHits = append(bodyHits, o.bodies...)
	}

	sort.Slice(titleHits, func(i, j int) bool {
		a, b := titleHits[i], titleHits[j]
		if a.titleTier != b.titleTier {
			return a.titleTier < b.titleTier
		}
		if a.titleTier <= 2 {
			if a.titleStart != b.titleStart {
				return a.titleStart < b.titleStart
			}
		} else if a.titleScore != b.titleScore {
			return a.titleScore > b.titleScore
		}
		la, lb := strings.ToLower(a.hit.Title), strings.ToLower(b.hit.Title)
		if la != lb {
			return la < lb
		}
		return a.hit.Path < b.hit.Path
	})

	sort.Slice(bodyHits, func(i, j int) bool {
		a, b := bodyHits[i], bodyHits[j]
		if a.bodyTier != b.bodyTier {
			return a.bodyTier < b.bodyTier
		}
		la, lb := strings.ToLower(a.hit.Title), strings.ToLower(b.hit.Title)
		if la != lb {
			return la < lb
		}
		return a.hit.Path < b.hit.Path
	})

	out := make([]model.SearchHit, 0, min(len(titleHits)+len(bodyHits), maxSearchHits))
	for _, h := range titleHits {
		if len(out) >= maxSearchHits {
			break
		}
		out = append(out, h.hit)
	}
	for _, h := range bodyHits {
		if len(out) >= maxSearchHits {
			break
		}
		out = append(out, h.hit)
	}
	return out, nil
}

// A multi-token hit needs every token, unless the whole phrase can
// match phonetically. Avoid decompressing bodies that cannot supply both.
func (f *indexedFile) mayMatchSlow(spec searchQuerySpec) bool {
	if f.mayMatchPinyin(spec) {
		return true
	}
	if f.tooLargeOrBinary || len(spec.foldedTokens) < 2 {
		return false
	}
	for i, token := range spec.foldedTokens {
		if !f.mayContainLiteral(spec.rawTokens[i], token, spec.tokenASCII[i]) &&
			!f.mayMatchReading(spec.rawTokens[i], token, spec.tokenPinyin[i]) {
			return false
		}
	}
	return true
}

// An uncached body has an unknown initial mask, not an empty one.
func (f *indexedFile) mayMatchPinyin(spec searchQuerySpec) bool {
	return f.mayMatchReading(spec.raw, spec.folded, spec.pinyinMatcher)
}

func (f *indexedFile) mayMatchReading(raw, q string, m *fuzzy.BodyPinyinMatcher) bool {
	if m == nil || f.tooLargeOrBinary {
		return false
	}
	if !f.hasData {
		return true
	}
	if !m.CanMatchHanInitialMask(f.hanInitialMask) {
		return false
	}
	h := f.filter
	if h == nil || f.hasASCIIFoldNonASCII || m.CanStartWithHan(&h.readings) {
		return true
	}
	// A literal prefix must start with the first two letters, unless a
	// Han reading or bridge follows the first. Fall back for mixed queries.
	if len(q) < 2 || !fuzzy.IsASCII(raw) || q[0] < 'a' || q[0] > 'z' || q[1] < 'a' || q[1] > 'z' {
		return true
	}
	return h.beforeBridge&(1<<(q[0]-'a')) != 0 || h.has(asciiPair(q[0], q[1]))
}

func indexedFileData(f *indexedFile, buf *searchBuffer) ([]byte, bool, bool, uint32) {
	if f.hasData {
		if !f.compressed {
			return f.data, f.hasASCIIFoldNonASCII, f.hasCaseFoldNonASCII, f.hanInitialMask
		}
		if data, err := s2.Decode(buf.data[:cap(buf.data)], f.data); err == nil {
			buf.data = data
			return data, f.hasASCIIFoldNonASCII, f.hasCaseFoldNonASCII, f.hanInitialMask
		}
	}
	if f.tooLargeOrBinary {
		return nil, false, false, 0
	}
	raw, err := os.ReadFile(f.path)
	if err != nil || int64(len(raw)) > maxSearchFileBytes {
		return nil, false, false, 0
	}
	hasAF, hasCF, hanMask, valid := analyzeIndexedBytes(raw, nil)
	if !valid {
		return nil, false, false, 0
	}
	return raw, hasAF, hasCF, hanMask
}

// findWholeFileExactMatch finds the first exact case-folded occurrence of spec
// in data without splitting lines first, returning the 1-based line number,
// byte column within that line, and the line slice itself.
func findWholeFileExactMatch(ctx context.Context, data []byte, hasASCIIFoldNonASCII, hasCaseFoldNonASCII bool, spec searchQuerySpec) (lineNum, col, end int, lineBytes []byte, ok bool, err error) {
	if len(data) == 0 || spec.folded == "" {
		return 0, 0, 0, nil, false, nil
	}
	if spec.isASCII && !hasASCIIFoldNonASCII {
		pos, scanErr := indexFoldASCIIBytesCtx(ctx, data, spec.folded, spec.kmpLPS)
		if scanErr != nil || pos < 0 {
			return 0, 0, 0, nil, false, scanErr
		}
		lineStart := bytes.LastIndexByte(data[:pos], '\n') + 1
		lineEnd := len(data)
		if nl := bytes.IndexByte(data[pos:], '\n'); nl >= 0 {
			lineEnd = pos + nl
		}
		if lineEnd > lineStart && data[lineEnd-1] == '\r' {
			lineEnd--
		}
		// Reject a match straddling a line break when the query itself contains no newline.
		if pos+len(spec.folded) <= lineEnd {
			lnum := 1 + bytes.Count(data[:lineStart], []byte{'\n'})
			c := pos - lineStart
			return lnum, c, c + len(spec.folded), data[lineStart:lineEnd], true, nil
		}
		// Rare: match touched CR/LF; fall back to line scan.
	} else if !spec.isASCII && !hasCaseFoldNonASCII && spec.raw == spec.folded {
		pos := bytes.Index(data, []byte(spec.raw))
		if pos < 0 {
			return 0, 0, 0, nil, false, nil
		}
		lineStart := bytes.LastIndexByte(data[:pos], '\n') + 1
		lineEnd := len(data)
		if nl := bytes.IndexByte(data[pos:], '\n'); nl >= 0 {
			lineEnd = pos + nl
		}
		if lineEnd > lineStart && data[lineEnd-1] == '\r' {
			lineEnd--
		}
		if pos+len(spec.raw) <= lineEnd {
			lnum := 1 + bytes.Count(data[:lineStart], []byte{'\n'})
			c := pos - lineStart
			return lnum, c, c + len(spec.raw), data[lineStart:lineEnd], true, nil
		}
	}

	// Fallback for files containing rare Unicode case-folding characters (ß, İ, K, ſ, accented uppercase, etc.).
	rest := data
	lnum := 0
	for {
		lnum++
		if lnum&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, 0, 0, nil, false, err
			}
		}
		nl := bytes.IndexByte(rest, '\n')
		var lb []byte
		if nl >= 0 {
			lb = rest[:nl]
			rest = rest[nl+1:]
		} else {
			lb = rest
		}
		if len(lb) > 0 && lb[len(lb)-1] == '\r' {
			lb = lb[:len(lb)-1]
		}
		s, e, matched, matchErr := findFoldMatchBytesCtx(ctx, lb, spec.raw, spec.folded, spec.isASCII, spec.kmpLPS)
		if matchErr != nil {
			return 0, 0, 0, nil, false, matchErr
		}
		if matched {
			return lnum, s, e, lb, true, nil
		}
		if nl < 0 {
			break
		}
	}
	return 0, 0, 0, nil, false, nil
}

func inspectIndexedFilePass1(ctx context.Context, f *indexedFile, spec searchQuerySpec, skipBody bool, buf *searchBuffer) (rankedSearchHit, bool, bool, error) {
	titleMatched, titleTier, titleStart, titleScore := matchTitleOrPath(f.stem, f.relStem, spec)
	if !titleMatched && skipBody {
		return rankedSearchHit{}, false, false, nil
	}

	var data []byte
	var hasAF, hasCF bool
	if f.mayContainLiteral(spec.raw, spec.folded, spec.isASCII) {
		data, hasAF, hasCF, _ = indexedFileData(f, buf)
	}
	if len(data) > 0 && (!skipBody || titleMatched) {
		lnum, s, e, lb, ok, err := findWholeFileExactMatch(ctx, data, hasAF, hasCF, spec)
		if err != nil {
			return rankedSearchHit{}, false, false, err
		}
		if ok {
			lineSnippet := snippetAround(string(lb), s, e)
			var mStart, mEnd int
			if ranges := FindFoldMatches(lineSnippet, spec.raw); len(ranges) > 0 {
				mStart, mEnd = ranges[0][0], ranges[0][1]
			}
			return rankedSearchHit{
				hit: model.SearchHit{
					Path:       f.path,
					Notebook:   f.notebook,
					Title:      f.stem,
					TitleMatch: titleMatched,
					Query:      spec.raw,
					Line:       lnum,
					Column:     s,
					Snippet:    lineSnippet,
					MatchStart: mStart,
					MatchEnd:   mEnd,
				},
				titleMatch: titleMatched,
				titleTier:  titleTier,
				titleStart: titleStart,
				titleScore: titleScore,
				bodyTier:   0,
			}, true, true, nil
		}
	}

	if !titleMatched {
		return rankedSearchHit{}, false, false, nil
	}
	snippet := f.firstLine
	if snippet == "" && len(data) > 0 {
		snippet = firstContentLineBytes(data)
	}
	return rankedSearchHit{
		hit: model.SearchHit{
			Path:       f.path,
			Notebook:   f.notebook,
			Title:      f.stem,
			TitleMatch: true,
			Query:      spec.raw,
			Snippet:    snippet,
		},
		titleMatch: true,
		titleTier:  titleTier,
		titleStart: titleStart,
		titleScore: titleScore,
	}, true, false, nil
}

func inspectIndexedFilePass2(ctx context.Context, f *indexedFile, spec searchQuerySpec, skipBody bool, buf *searchBuffer, title *rankedSearchHit) (rankedSearchHit, bool, error) {
	if title == nil {
		if skipBody {
			return rankedSearchHit{}, false, nil
		}
		title = &rankedSearchHit{}
	}
	data, hasAF, hasCF, hanMask := indexedFileData(f, buf)
	return inspectSearchDataSlow(ctx, data, hasAF, hasCF, hanMask, f.path, f.stem, f.notebook, f.firstLine, title.titleMatch, title.titleTier, title.titleStart, title.titleScore, spec, skipBody)
}
