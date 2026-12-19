package app

import (
	"container/list"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/model"
)

const (
	// noteCacheMaxBytes caps the clean-document LRU cache so it stays well within
	// the 256 MiB GOMEMLIMIT budget configured in memory.go.
	noteCacheMaxBytes int64 = 48 << 20
	// noteCacheMaxItemBytes prevents a single huge document from monopolizing the cache.
	noteCacheMaxItemBytes int64 = 16 << 20
	// warmSessionMaxItems and warmSessionMaxBytes cap parked clean editor.Sessions
	// so switching back and forth between large notes reuses shaped text layouts,
	// measured virtualized heights, outline caches, and scroll state in microseconds.
	warmSessionMaxItems       = 8
	warmSessionMaxBytes int64 = 32 << 20
	// syncOpenThresholdBytes allows small non-markdown files to open synchronously.
	syncOpenThresholdBytes int64 = 64 << 10
	// syncOpenMarkdownThresholdBytes allows small local Markdown notes up to 64 KiB
	// to parse and install synchronously (~1ms) without a loading frame or vsync hop,
	// while larger notes load asynchronously off the UI thread so clicking never stalls.
	syncOpenMarkdownThresholdBytes int64 = 64 << 10
	// maxConcurrentNoteLoads bounds background disk/parse workers under rapid clicking.
	maxConcurrentNoteLoads = 2
)

type cachedNoteEntry struct {
	path            string
	doc             *model.Doc
	fingerprint     int64
	rawSize         int64
	modTimeUnixNano int64
	fileInfo        os.FileInfo
	fileIdentity    string
	confineRoot     string
	confineRel      string
	confineRootInfo os.FileInfo
	rootIdentity    string
	enforceIdentity bool
	approxBytes     int64
}

type noteDocCache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	ll       *list.List
	items    map[string]*list.Element
}

func newNoteDocCache(maxBytes int64) *noteDocCache {
	if maxBytes <= 0 {
		maxBytes = noteCacheMaxBytes
	}
	return &noteDocCache{
		maxBytes: maxBytes,
		ll:       list.New(),
		items:    make(map[string]*list.Element),
	}
}

func estimateDocCacheBytes(doc *model.Doc, rawSize int64) int64 {
	est := rawSize * 3
	if doc != nil {
		blockEst := int64(len(doc.Blocks)) * 256
		if blockEst > est {
			est = blockEst
		}
		if int64(len(doc.CleanRaw))*2 > est {
			est = int64(len(doc.CleanRaw)) * 2
		}
	}
	if est < 4096 {
		est = 4096
	}
	return est
}

func (c *noteDocCache) Put(entry cachedNoteEntry) {
	if c == nil || entry.path == "" || entry.doc == nil || entry.fileInfo == nil {
		return
	}
	// Store an isolated clone so cached AST slices are never shared with live sessions.
	entry.doc = entry.doc.Clone()
	c.PutOwned(entry)
}

// PutOwned stores entry assuming the caller transfers exclusive ownership of entry.doc.
func (c *noteDocCache) PutOwned(entry cachedNoteEntry) {
	if c == nil || entry.path == "" || entry.doc == nil || entry.fileInfo == nil {
		return
	}
	clean := filepath.Clean(entry.path)
	entry.path = clean
	if entry.approxBytes <= 0 {
		entry.approxBytes = estimateDocCacheBytes(entry.doc, entry.rawSize)
	}
	if entry.approxBytes > noteCacheMaxItemBytes || entry.approxBytes > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[clean]; ok {
		old := elem.Value.(*cachedNoteEntry)
		c.curBytes -= old.approxBytes
		*old = entry
		c.curBytes += entry.approxBytes
		c.ll.MoveToFront(elem)
	} else {
		cp := entry
		elem := c.ll.PushFront(&cp)
		c.items[clean] = elem
		c.curBytes += cp.approxBytes
	}
	for c.curBytes > c.maxBytes && c.ll.Len() > 0 {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ev := back.Value.(*cachedNoteEntry)
		delete(c.items, ev.path)
		c.curBytes -= ev.approxBytes
		c.ll.Remove(back)
	}
}

func (c *noteDocCache) Has(path string) bool {
	if c == nil || path == "" {
		return false
	}
	clean := filepath.Clean(path)
	c.mu.Lock()
	_, ok := c.items[clean]
	c.mu.Unlock()
	return ok
}

func (c *noteDocCache) Invalidate(path string) {
	if c == nil || path == "" {
		return
	}
	clean := filepath.Clean(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[clean]; ok {
		ev := elem.Value.(*cachedNoteEntry)
		c.curBytes -= ev.approxBytes
		c.ll.Remove(elem)
		delete(c.items, clean)
	}
}

func (c *noteDocCache) InvalidateUnder(target string) {
	if c == nil || target == "" {
		return
	}
	clean := filepath.Clean(target)
	prefix := clean + string(filepath.Separator)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, elem := range c.items {
		if k == clean || strings.HasPrefix(k, prefix) {
			ev := elem.Value.(*cachedNoteEntry)
			c.curBytes -= ev.approxBytes
			c.ll.Remove(elem)
			delete(c.items, k)
		}
	}
}

func verifyCachedDiskFile(
	clean string,
	snapFileInfo os.FileInfo,
	snapRawSize int64,
	snapModNano int64,
	snapConfineRoot string,
	snapConfineRel string,
	binding model.VerifiedFileTarget,
	hasBind bool,
) (os.FileInfo, bool) {
	var curInfo os.FileInfo
	if hasBind && binding.ConfineRoot != "" {
		if snapConfineRoot != binding.ConfineRoot || snapConfineRel != binding.ConfineRel {
			return nil, false
		}
		root, err := os.OpenRoot(binding.ConfineRoot)
		if err != nil {
			return nil, false
		}
		rInfo, rID, rErr := files.RootDirIdentityToken(root)
		var linfo os.FileInfo
		var lErr error
		if rErr == nil {
			if binding.ConfineRootInfo != nil && !os.SameFile(rInfo, binding.ConfineRootInfo) {
				rErr = errors.New("confined root changed")
			} else if binding.RootIdentity != "" && rID != binding.RootIdentity {
				rErr = errors.New("confined root identity changed")
			} else {
				linfo, lErr = root.Lstat(binding.ConfineRel)
			}
		}
		_ = root.Close()
		if rErr != nil || lErr != nil || !linfo.Mode().IsRegular() {
			return nil, false
		}
		if binding.FileInfo != nil && !os.SameFile(linfo, binding.FileInfo) {
			return nil, false
		}
		curInfo = linfo
	} else {
		linfo, err := os.Lstat(clean)
		if err != nil || !linfo.Mode().IsRegular() {
			return nil, false
		}
		if hasBind && binding.EnforceIdentity && binding.FileInfo != nil && !os.SameFile(linfo, binding.FileInfo) {
			return nil, false
		}
		curInfo = linfo
	}

	if snapFileInfo == nil ||
		!os.SameFile(curInfo, snapFileInfo) ||
		curInfo.Size() != snapRawSize ||
		curInfo.ModTime().UnixNano() != snapModNano {
		return nil, false
	}
	return curInfo, true
}

func (c *noteDocCache) GetVerified(clean string, binding model.VerifiedFileTarget, hasBind bool) (cachedNoteEntry, bool) {
	if c == nil || clean == "" {
		return cachedNoteEntry{}, false
	}
	c.mu.Lock()
	elem, ok := c.items[clean]
	if !ok {
		c.mu.Unlock()
		return cachedNoteEntry{}, false
	}
	snap := *elem.Value.(*cachedNoteEntry)
	c.mu.Unlock()

	curInfo, valid := verifyCachedDiskFile(
		clean, snap.fileInfo, snap.rawSize, snap.modTimeUnixNano,
		snap.confineRoot, snap.confineRel, binding, hasBind,
	)
	if !valid {
		c.Invalidate(clean)
		return cachedNoteEntry{}, false
	}

	c.mu.Lock()
	if curElem, still := c.items[clean]; still {
		c.ll.MoveToFront(curElem)
	}
	c.mu.Unlock()

	// Return a fresh clone so the caller's session owns its own mutable slices.
	snap.doc = snap.doc.Clone()
	snap.fileInfo = curInfo
	return snap, true
}

// TakeVerified removes and returns the cached doc without cloning it, transferring
// ownership directly to the newly opened Session (which will later return to the
// warm session cache on eviction).
func (c *noteDocCache) TakeVerified(clean string, binding model.VerifiedFileTarget, hasBind bool) (cachedNoteEntry, bool) {
	if c == nil || clean == "" {
		return cachedNoteEntry{}, false
	}
	c.mu.Lock()
	elem, ok := c.items[clean]
	if !ok {
		c.mu.Unlock()
		return cachedNoteEntry{}, false
	}
	snap := *elem.Value.(*cachedNoteEntry)
	delete(c.items, clean)
	c.curBytes -= snap.approxBytes
	c.ll.Remove(elem)
	c.mu.Unlock()

	curInfo, valid := verifyCachedDiskFile(
		clean, snap.fileInfo, snap.rawSize, snap.modTimeUnixNano,
		snap.confineRoot, snap.confineRel, binding, hasBind,
	)
	if !valid {
		return cachedNoteEntry{}, false
	}
	snap.fileInfo = curInfo
	return snap, true
}

type warmSessionEntry struct {
	path            string
	sess            *editor.Session
	rawSize         int64
	modTimeUnixNano int64
	fileInfo        os.FileInfo
	fileIdentity    string
	confineRoot     string
	confineRel      string
	confineRootInfo os.FileInfo
	rootIdentity    string
	enforceIdentity bool
	approxBytes     int64
}

type warmSessionCache struct {
	mu       sync.Mutex
	maxItems int
	maxBytes int64
	curBytes int64
	ll       *list.List
	items    map[string]*list.Element
}

func newWarmSessionCache(maxItems int, maxBytes int64) *warmSessionCache {
	if maxItems <= 0 {
		maxItems = warmSessionMaxItems
	}
	if maxBytes <= 0 {
		maxBytes = warmSessionMaxBytes
	}
	return &warmSessionCache{
		maxItems: maxItems,
		maxBytes: maxBytes,
		ll:       list.New(),
		items:    make(map[string]*list.Element),
	}
}

// Put parks a clean editor.Session in the warm LRU cache. Returns true if cached
// (caller must not Close entry.sess); evicted older sessions are returned for closing.
func (c *warmSessionCache) Put(entry warmSessionEntry) (parked bool, evicted []*editor.Session) {
	if c == nil || entry.path == "" || entry.sess == nil || entry.fileInfo == nil {
		return false, nil
	}
	clean := filepath.Clean(entry.path)
	entry.path = clean
	if entry.approxBytes <= 0 {
		entry.approxBytes = estimateDocCacheBytes(entry.sess.Doc(), entry.rawSize)
	}
	if entry.approxBytes > noteCacheMaxItemBytes || entry.approxBytes > c.maxBytes {
		return false, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[clean]; ok {
		old := elem.Value.(*warmSessionEntry)
		c.curBytes -= old.approxBytes
		if old.sess != nil && old.sess != entry.sess {
			evicted = append(evicted, old.sess)
		}
		*old = entry
		c.curBytes += entry.approxBytes
		c.ll.MoveToFront(elem)
	} else {
		cp := entry
		elem := c.ll.PushFront(&cp)
		c.items[clean] = elem
		c.curBytes += cp.approxBytes
	}
	for (c.curBytes > c.maxBytes || c.ll.Len() > c.maxItems) && c.ll.Len() > 0 {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ev := back.Value.(*warmSessionEntry)
		delete(c.items, ev.path)
		c.curBytes -= ev.approxBytes
		c.ll.Remove(back)
		if ev.sess != nil && ev.sess != entry.sess {
			evicted = append(evicted, ev.sess)
		}
	}
	return true, evicted
}

func (c *warmSessionCache) Has(path string) bool {
	if c == nil || path == "" {
		return false
	}
	clean := filepath.Clean(path)
	c.mu.Lock()
	_, ok := c.items[clean]
	c.mu.Unlock()
	return ok
}

func (c *warmSessionCache) TakeVerified(clean string, binding model.VerifiedFileTarget, hasBind bool) (warmSessionEntry, bool, *editor.Session) {
	if c == nil || clean == "" {
		return warmSessionEntry{}, false, nil
	}
	c.mu.Lock()
	elem, ok := c.items[clean]
	if !ok {
		c.mu.Unlock()
		return warmSessionEntry{}, false, nil
	}
	ev := *elem.Value.(*warmSessionEntry)
	delete(c.items, clean)
	c.curBytes -= ev.approxBytes
	c.ll.Remove(elem)
	c.mu.Unlock()

	curInfo, valid := verifyCachedDiskFile(
		clean, ev.fileInfo, ev.rawSize, ev.modTimeUnixNano,
		ev.confineRoot, ev.confineRel, binding, hasBind,
	)
	if !valid {
		return warmSessionEntry{}, false, ev.sess
	}
	ev.fileInfo = curInfo
	return ev, true, nil
}

func (c *warmSessionCache) Invalidate(path string) *editor.Session {
	if c == nil || path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[clean]; ok {
		ev := elem.Value.(*warmSessionEntry)
		c.curBytes -= ev.approxBytes
		c.ll.Remove(elem)
		delete(c.items, clean)
		return ev.sess
	}
	return nil
}

func (c *warmSessionCache) InvalidateUnder(target string) []*editor.Session {
	if c == nil || target == "" {
		return nil
	}
	clean := filepath.Clean(target)
	prefix := clean + string(filepath.Separator)
	var dropped []*editor.Session
	c.mu.Lock()
	for k, elem := range c.items {
		if k == clean || strings.HasPrefix(k, prefix) {
			ev := elem.Value.(*warmSessionEntry)
			c.curBytes -= ev.approxBytes
			c.ll.Remove(elem)
			delete(c.items, k)
			if ev.sess != nil {
				dropped = append(dropped, ev.sess)
			}
		}
	}
	c.mu.Unlock()
	return dropped
}

// Keep the requested position with the load so both fast and delayed
// opens can locate the selected search occurrence after installation.
type noteJump struct {
	line, column int
	hit          *model.SearchHit
}

func (j noteJump) apply(sess *editor.Session, surf *TabSurface) {
	if j.hit != nil {
		if sess != nil {
			sess.OpenSearchHit(*j.hit)
		} else if surf != nil && j.hit.Line > 0 {
			surf.jumpToSourceLine(j.hit.Line, j.hit.Column, true)
		}
	} else if j.line > 0 {
		if sess != nil {
			sess.JumpToSourcePos(j.line, j.column)
		} else if surf != nil {
			surf.JumpToLine(j.line, j.column)
		}
	}
}

type noteLoader struct {
	mu           sync.Mutex
	openSeq      atomic.Uint64
	activeCancel context.CancelFunc
	loadingPath  string
	loadingSeq   uint64
	loadingJump  noteJump
	sem          chan struct{}
	cache        *noteDocCache
	warm         *warmSessionCache

	prefetchMu     sync.Mutex
	prefetchCancel context.CancelFunc
	adjMu          sync.Mutex
	adjCancel      context.CancelFunc
}

func newNoteLoader() *noteLoader {
	return &noteLoader{
		sem:   make(chan struct{}, maxConcurrentNoteLoads),
		cache: newNoteDocCache(noteCacheMaxBytes),
		warm:  newWarmSessionCache(warmSessionMaxItems, warmSessionMaxBytes),
	}
}

func (l *noteLoader) isLoading(clean string) bool {
	if l == nil || clean == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loadingPath == clean
}

func (l *noteLoader) cancelActive() {
	if l == nil {
		return
	}
	l.openSeq.Add(1)
	l.mu.Lock()
	cancel := l.activeCancel
	l.activeCancel = nil
	l.loadingPath = ""
	l.loadingSeq = 0
	l.loadingJump = noteJump{}
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (l *noteLoader) invalidatePath(path string) *editor.Session {
	if l == nil || path == "" {
		return nil
	}
	if l.cache != nil {
		l.cache.Invalidate(path)
	}
	if l.warm != nil {
		return l.warm.Invalidate(path)
	}
	return nil
}

func (l *noteLoader) cancelUnder(target string) []*editor.Session {
	if l == nil || target == "" {
		return nil
	}
	clean := filepath.Clean(target)
	prefix := clean + string(filepath.Separator)
	l.mu.Lock()
	lp := l.loadingPath
	match := lp != "" && (lp == clean || strings.HasPrefix(lp, prefix))
	l.mu.Unlock()
	if match {
		l.cancelActive()
	}
	if l.cache != nil {
		l.cache.InvalidateUnder(clean)
	}
	if l.warm != nil {
		return l.warm.InvalidateUnder(clean)
	}
	return nil
}

func (l *noteLoader) reuseOpen(clean string, jump noteJump) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loadingPath != clean || l.loadingSeq != l.openSeq.Load() {
		return false
	}
	if jump.hit != nil || jump.line > 0 {
		l.loadingJump = jump
	}
	return true
}

func (l *noteLoader) beginAsyncOpen(clean string, jump noteJump) (uint64, context.Context) {
	seq := l.openSeq.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	l.mu.Lock()
	prevCancel := l.activeCancel
	l.activeCancel = cancel
	l.loadingPath = clean
	l.loadingSeq = seq
	l.loadingJump = jump
	l.mu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}
	return seq, ctx
}

func (l *noteLoader) finishAsyncOpen(seq uint64, clean string) (noteJump, bool) {
	if l == nil {
		return noteJump{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loadingSeq != seq || l.loadingPath != clean || l.openSeq.Load() != seq {
		return noteJump{}, false
	}
	jump := l.loadingJump
	l.loadingPath = ""
	l.loadingSeq = 0
	l.loadingJump = noteJump{}
	l.activeCancel = nil
	return jump, true
}

func (l *noteLoader) acquire(ctx context.Context) bool {
	select {
	case l.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (l *noteLoader) release() {
	<-l.sem
}

type preparedNoteLoad struct {
	clean       string
	fromCache   bool
	cf          model.ClassifiedFile
	doc         *model.Doc
	sess        *editor.Session // built off the UI thread, unshared until installed
	surface     *TabSurface     // large source buffer prepared before the UI adopts it
	fingerprint int64
	verified    model.VerifiedFileTarget
	prep        model.PreparedTabTarget
	err         error
}

func (w *Workspace) loadNotePayloadBackground(
	ctx context.Context,
	clean string,
	binding model.VerifiedFileTarget,
	hasBind bool,
	folder string,
) preparedNoteLoad {
	res := preparedNoteLoad{clean: clean}
	if ctx.Err() != nil {
		res.err = ctx.Err()
		return res
	}

	// 1. Try verified LRU cache first (zero full-file read & zero parse).
	if w.loader != nil && w.loader.cache != nil {
		if entry, ok := w.loader.cache.GetVerified(clean, binding, hasBind); ok {
			verified := model.VerifiedFileTarget{
				AbsPath:         clean,
				FileInfo:        entry.fileInfo,
				FileIdentity:    entry.fileIdentity,
				ConfineRoot:     entry.confineRoot,
				ConfineRel:      entry.confineRel,
				ConfineRootInfo: entry.confineRootInfo,
				RootIdentity:    entry.rootIdentity,
				EnforceIdentity: entry.enforceIdentity,
			}
			noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(clean, folder)
			res.fromCache = true
			res.doc = entry.doc
			res.fingerprint = entry.fingerprint
			res.cf = model.ClassifiedFile{Kind: model.OpenKindMarkdown, RawSize: entry.rawSize}
			res.verified = verified
			res.prep = model.PreparedTabTarget{
				TabPath:           clean,
				Verified:          verified,
				NoteDir:           noteDir,
				NoteDirInfo:       noteDirInfo,
				ProjRoot:          projRoot,
				ProjRootInfo:      projRootInfo,
				NoteBelongsToProj: belongs,
			}
			return res
		}
	}

	if ctx.Err() != nil {
		res.err = ctx.Err()
		return res
	}

	// 2. Read and classify from disk honoring ConfineRoot / EnforceIdentity semantics.
	var (
		cf       model.ClassifiedFile
		verified model.VerifiedFileTarget
		err      error
	)
	if hasBind && binding.ConfineRoot != "" {
		var fInfo, rInfo os.FileInfo
		var fID, rID string
		cf, fInfo, fID, rInfo, rID, err = files.ClassifyFileInRoot(
			binding.ConfineRoot, binding.ConfineRel,
			binding.ConfineRootInfo, binding.RootIdentity,
			binding.FileInfo, binding.FileIdentity,
		)
		if err != nil {
			files.LogErrorf("confined note read failed: path=%s err=%v", clean, err)
			res.err = err
			return res
		}
		binding.ConfineRootInfo = rInfo
		binding.RootIdentity = rID
		binding.FileInfo = fInfo
		binding.FileIdentity = fID
		binding.EnforceIdentity = true
		verified = binding
	} else if hasBind && binding.EnforceIdentity {
		f, fInfo, openErr := files.OpenRegularNonBlockNoFollow(clean)
		if openErr != nil {
			files.LogErrorf("checked note read failed: path=%s err=%v", clean, openErr)
			res.err = openErr
			return res
		}
		okID := true
		if binding.FileInfo != nil && !os.SameFile(fInfo, binding.FileInfo) {
			okID = false
		}
		if okID && binding.FileIdentity != "" && !files.FileIdentityMatches(fInfo, f, binding.FileIdentity) {
			okID = false
		}
		if okID {
			cf, err = files.ClassifyFileHandle(clean, f, fInfo)
		} else {
			err = errors.New("target file identity changed")
		}
		fID := files.FileIdentityToken(fInfo, f)
		_ = f.Close()
		if err != nil {
			files.LogErrorf("checked note read failed: path=%s err=%v", clean, err)
			res.err = err
			return res
		}
		binding.FileInfo = fInfo
		binding.FileIdentity = fID
		verified = binding
	} else {
		var fInfo os.FileInfo
		var fID string
		cf, fInfo, fID, err = files.ClassifyFileWithInfo(clean)
		if err != nil {
			files.LogErrorf("note read failed: path=%s err=%v", clean, err)
			res.err = err
			return res
		}
		verified = model.VerifiedFileTarget{
			AbsPath:         clean,
			FileInfo:        fInfo,
			FileIdentity:    fID,
			EnforceIdentity: false,
		}
	}

	if ctx.Err() != nil {
		res.err = ctx.Err()
		return res
	}

	noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(clean, folder)
	res.cf = cf
	res.verified = verified
	res.prep = model.PreparedTabTarget{
		TabPath:           clean,
		Verified:          verified,
		NoteDir:           noteDir,
		NoteDirInfo:       noteDirInfo,
		ProjRoot:          projRoot,
		ProjRootInfo:      projRootInfo,
		NoteBelongsToProj: belongs,
	}

	if cf.Kind == model.OpenKindMarkdown {
		res.doc = w.codec.Parse(cf.Text)
		res.fingerprint = files.TextFingerprint(cf.Text, false)
	} else if cf.Source != nil && cf.Source.Lightweight {
		res.surface = NewTabSurfacePreloaded(clean, cf)
		res.surface.ensureCodeState()
		// Drop the contiguous read buffer before queueing the result.
		res.cf.Source = &res.surface.Source
	}
	return res
}

func (w *Workspace) installPreparedNoteOnMain(res preparedNoteLoad) {
	clean := res.clean
	if res.cf.Kind == model.OpenKindMarkdown {
		files.LogInfof("note opened: path=%s bytes=%d kind=%s cached=%v", clean, res.cf.RawSize, openKindName(res.cf.Kind), res.fromCache)
		doc := res.doc
		if doc == nil {
			doc = w.codec.Parse(res.cf.Text)
		}
		sess := res.sess
		if sess == nil {
			sess = w.newEditorSession(clean, doc)
		} else {
			// Settings may have changed while the session was being built.
			st := w.State()
			sess.SetAIEnabled(w.ai.Enabled())
			sess.SetOutlineViewMode(st.OutlineView)
			sess.SetLastFormatColors(st.LastFormatColors)
			sess.SetRenderMarkdownCodeBlocks(st.RenderMarkdownCodeBlocks)
			sess.OnRenderMarkdownCodeBlocksChange = w.setRenderMarkdownCodeBlocks
		}
		sess.SetDiskFingerprint(res.fingerprint)
		sess.SetPathScopeAnchor(res.prep.NoteDir, res.prep.NoteDirInfo, res.prep.ProjRoot, res.prep.ProjRootInfo, res.prep.NoteBelongsToProj)
		w.mu.Lock()
		if oldSess := w.sessions[clean]; oldSess != nil && oldSess != sess {
			defer w.closeSessionSafely(oldSess)
		}
		if w.noteSourceActiveLocked(clean) {
			w.noteSource = noteSourceView{}
		}
		delete(w.surfaces, clean)
		w.sessions[clean] = sess
		if w.tabBindings == nil {
			w.tabBindings = make(map[string]model.VerifiedFileTarget)
		}
		v := res.verified
		v.AbsPath = clean
		w.tabBindings[clean] = v
		w.setTabFileInfoLocked(clean, v.FileInfo)
		w.mu.Unlock()
		return
	}
	if res.surface != nil {
		w.installTabSurface(clean, res.surface, &res.verified)
		return
	}
	w.installClassifiedTabPrepared(clean, res.cf, &res.verified, &res.prep, true)
}

func (w *Workspace) cacheCleanSessionForEviction(path string, sess *editor.Session, binding model.VerifiedFileTarget) {
	if w.loader == nil || w.loader.cache == nil || sess == nil || binding.FileInfo == nil {
		return
	}
	doc := sess.Doc()
	if doc == nil {
		return
	}
	rawSize := binding.FileInfo.Size()
	entry := cachedNoteEntry{
		path:            filepath.Clean(path),
		doc:             doc,
		fingerprint:     sess.DiskFingerprint(),
		rawSize:         rawSize,
		modTimeUnixNano: binding.FileInfo.ModTime().UnixNano(),
		fileInfo:        binding.FileInfo,
		fileIdentity:    binding.FileIdentity,
		confineRoot:     binding.ConfineRoot,
		confineRel:      binding.ConfineRel,
		confineRootInfo: binding.ConfineRootInfo,
		rootIdentity:    binding.RootIdentity,
		enforceIdentity: binding.EnforceIdentity,
		approxBytes:     estimateDocCacheBytes(doc, rawSize),
	}
	go w.loader.cache.Put(entry)
}

// parkOrCacheCleanSession moves an evicted clean session into the warm session LRU
// so switching back reuses its shaped layouts, virtual height index, outline, and
// scroll position in microseconds. If the session cannot be parked, it falls back
// to caching the parsed doc and safely closing the session.
func (w *Workspace) parkOrCacheCleanSession(path string, sess *editor.Session, binding model.VerifiedFileTarget) {
	if sess == nil {
		return
	}
	clean := filepath.Clean(path)
	if w.loader != nil && w.loader.warm != nil && binding.FileInfo != nil && !isDraftTabPath(clean) {
		doc := sess.Doc()
		if doc != nil && !sess.Dirty() && !sess.IsBusy() && !sess.HasInlineTitleDraft() {
			rawSize := binding.FileInfo.Size()
			approx := estimateDocCacheBytes(doc, rawSize)
			sess.ParkInactive()
			parked, evicted := w.loader.warm.Put(warmSessionEntry{
				path:            clean,
				sess:            sess,
				rawSize:         rawSize,
				modTimeUnixNano: binding.FileInfo.ModTime().UnixNano(),
				fileInfo:        binding.FileInfo,
				fileIdentity:    binding.FileIdentity,
				confineRoot:     binding.ConfineRoot,
				confineRel:      binding.ConfineRel,
				confineRootInfo: binding.ConfineRootInfo,
				rootIdentity:    binding.RootIdentity,
				enforceIdentity: binding.EnforceIdentity,
				approxBytes:     approx,
			})
			for _, old := range evicted {
				w.closeSessionSafely(old)
			}
			if parked {
				return
			}
		}
	}
	w.cacheCleanSessionForEviction(clean, sess, binding)
	w.closeSessionSafely(sess)
}

// tryInstallCachedNoteSync tries to satisfy a note switch synchronously from the
// warm session LRU (~0.05ms) or clean parsed doc LRU (~0.2ms), avoiding any async
// roundtrip, loading frame, or vsync stall.
func (w *Workspace) tryInstallCachedNoteSync(clean string, binding model.VerifiedFileTarget, hasBind bool, folder string) bool {
	if w.loader == nil || clean == "" {
		return false
	}
	// 1. Warm session cache hit: reuse the live Session with all layout & height caches intact.
	if w.loader.warm != nil {
		if entry, ok, stale := w.loader.warm.TakeVerified(clean, binding, hasBind); ok {
			sess := entry.sess
			st := w.State()
			sess.SetAIEnabled(w.ai.Enabled())
			sess.SetOutlineViewMode(st.OutlineView)
			sess.SetLastFormatColors(st.LastFormatColors)
			sess.SetRenderMarkdownCodeBlocks(st.RenderMarkdownCodeBlocks)
			sess.OnRenderMarkdownCodeBlocksChange = w.setRenderMarkdownCodeBlocks
			sess.SetInlineTitleEnabled(st.ShowNoteTitleOn())
			noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(clean, folder)
			sess.SetPathScopeAnchor(noteDir, noteDirInfo, projRoot, projRootInfo, belongs)
			verified := model.VerifiedFileTarget{
				AbsPath:         clean,
				FileInfo:        entry.fileInfo,
				FileIdentity:    entry.fileIdentity,
				ConfineRoot:     entry.confineRoot,
				ConfineRel:      entry.confineRel,
				ConfineRootInfo: entry.confineRootInfo,
				RootIdentity:    entry.rootIdentity,
				EnforceIdentity: entry.enforceIdentity,
			}
			w.mu.Lock()
			if oldSess := w.sessions[clean]; oldSess != nil && oldSess != sess {
				defer w.closeSessionSafely(oldSess)
			}
			if w.noteSourceActiveLocked(clean) {
				w.noteSource = noteSourceView{}
			}
			delete(w.surfaces, clean)
			w.sessions[clean] = sess
			if w.tabBindings == nil {
				w.tabBindings = make(map[string]model.VerifiedFileTarget)
			}
			w.tabBindings[clean] = verified
			w.mu.Unlock()
			files.LogInfof("note opened: path=%s bytes=%d kind=markdown warm=true", clean, entry.rawSize)
			return true
		} else if stale != nil {
			w.closeSessionSafely(stale)
		}
	}

	// 2. Clean parsed doc cache hit (e.g. from hover/sibling prefetch): zero disk read, zero parse, zero clone.
	if w.loader.cache != nil {
		if entry, ok := w.loader.cache.TakeVerified(clean, binding, hasBind); ok {
			verified := model.VerifiedFileTarget{
				AbsPath:         clean,
				FileInfo:        entry.fileInfo,
				FileIdentity:    entry.fileIdentity,
				ConfineRoot:     entry.confineRoot,
				ConfineRel:      entry.confineRel,
				ConfineRootInfo: entry.confineRootInfo,
				RootIdentity:    entry.rootIdentity,
				EnforceIdentity: entry.enforceIdentity,
			}
			noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(clean, folder)
			res := preparedNoteLoad{
				clean:       clean,
				fromCache:   true,
				cf:          model.ClassifiedFile{Kind: model.OpenKindMarkdown, RawSize: entry.rawSize},
				doc:         entry.doc,
				fingerprint: entry.fingerprint,
				verified:    verified,
				prep: model.PreparedTabTarget{
					TabPath:           clean,
					Verified:          verified,
					NoteDir:           noteDir,
					NoteDirInfo:       noteDirInfo,
					ProjRoot:          projRoot,
					ProjRootInfo:      projRootInfo,
					NoteBelongsToProj: belongs,
				},
			}
			w.installPreparedNoteOnMain(res)
			return true
		}
	}
	return false
}

func isMarkdownExtPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

// PrefetchNote warms the clean-document LRU cache for an adjacent or hovered file
// on a cancellable background goroutine without touching UI state.
func (w *Workspace) PrefetchNote(absPath string) {
	if w.loader == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	clean := filepath.Clean(absPath)
	if !isMarkdownExtPath(clean) {
		return
	}
	w.mu.RLock()
	_, hasSess := w.sessions[clean]
	_, hasSurf := w.surfaces[clean]
	binding, hasBind := w.tabBindings[clean]
	folder := w.state.Folder
	w.mu.RUnlock()
	if hasSess || hasSurf {
		return
	}
	if w.loader.warm != nil && w.loader.warm.Has(clean) {
		return
	}
	if w.loader.cache != nil && w.loader.cache.Has(clean) {
		return
	}
	w.loader.prefetchMu.Lock()
	if w.loader.prefetchCancel != nil {
		w.loader.prefetchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.loader.prefetchCancel = cancel
	w.loader.prefetchMu.Unlock()

	go func() {
		defer cancel()
		w.prefetchOnePath(ctx, clean, binding, hasBind, folder)
	}()
}

func (w *Workspace) prefetchOnePath(ctx context.Context, clean string, binding model.VerifiedFileTarget, hasBind bool, folder string) {
	if ctx.Err() != nil || w.loader == nil {
		return
	}
	if !w.loader.acquire(ctx) {
		return
	}
	defer w.loader.release()
	if ctx.Err() != nil {
		return
	}
	if w.loader.warm != nil && w.loader.warm.Has(clean) {
		return
	}
	if w.loader.cache != nil && w.loader.cache.Has(clean) {
		return
	}
	// Only block documents populate the prefetch cache. A hovered source
	// file should not compete with the note the user actually opened.
	if info, err := os.Stat(clean); err != nil || info.Size() > noteCacheMaxItemBytes || info.Size() > files.RichTextBytes {
		return
	}
	res := w.loadNotePayloadBackground(ctx, clean, binding, hasBind, folder)
	if res.err != nil || res.fromCache || res.cf.Kind != model.OpenKindMarkdown || res.doc == nil || res.verified.FileInfo == nil {
		return
	}
	w.loader.cache.PutOwned(cachedNoteEntry{
		path:            clean,
		doc:             res.doc,
		fingerprint:     res.fingerprint,
		rawSize:         res.cf.RawSize,
		modTimeUnixNano: res.verified.FileInfo.ModTime().UnixNano(),
		fileInfo:        res.verified.FileInfo,
		fileIdentity:    res.verified.FileIdentity,
		confineRoot:     res.verified.ConfineRoot,
		confineRel:      res.verified.ConfineRel,
		confineRootInfo: res.verified.ConfineRootInfo,
		rootIdentity:    res.verified.RootIdentity,
		enforceIdentity: res.verified.EnforceIdentity,
		approxBytes:     estimateDocCacheBytes(res.doc, res.cf.RawSize),
	})
}

// prefetchAdjacentSiblings warms the immediate previous and next Markdown siblings
// in the same directory so sequential sidebar browsing opens in <1ms.
func (w *Workspace) prefetchAdjacentSiblings(activePath string) {
	if w.loader == nil || strings.TrimSpace(activePath) == "" {
		return
	}
	clean := filepath.Clean(activePath)
	if !isMarkdownExtPath(clean) {
		return
	}
	w.mu.RLock()
	entries := w.entries
	folder := w.state.Folder
	w.mu.RUnlock()
	if len(entries) == 0 {
		return
	}
	neighbors := findAdjacentMarkdownSiblings(entries, clean)
	if len(neighbors) == 0 {
		return
	}

	w.loader.adjMu.Lock()
	if w.loader.adjCancel != nil {
		w.loader.adjCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.loader.adjCancel = cancel
	w.loader.adjMu.Unlock()

	go func() {
		defer cancel()
		for _, target := range neighbors {
			if ctx.Err() != nil {
				return
			}
			w.mu.RLock()
			_, hasSess := w.sessions[target]
			_, hasSurf := w.surfaces[target]
			binding, hasBind := w.tabBindings[target]
			w.mu.RUnlock()
			if hasSess || hasSurf {
				continue
			}
			w.prefetchOnePath(ctx, target, binding, hasBind, folder)
		}
	}()
}

func findAdjacentMarkdownSiblings(entries []model.FileEntry, cleanTarget string) []string {
	var findIn func(list []model.FileEntry) ([]string, bool)
	findIn = func(list []model.FileEntry) ([]string, bool) {
		for i := range list {
			e := &list[i]
			if !e.IsDir {
				if filepath.Clean(e.Path) == cleanTarget {
					var out []string
					// Prefer next sibling first (most common sequential reading direction), then previous.
					for j := i + 1; j < len(list); j++ {
						if !list[j].IsDir && isMarkdownExtPath(list[j].Path) {
							out = append(out, filepath.Clean(list[j].Path))
							break
						}
					}
					for j := i - 1; j >= 0; j-- {
						if !list[j].IsDir && isMarkdownExtPath(list[j].Path) {
							out = append(out, filepath.Clean(list[j].Path))
							break
						}
					}
					return out, true
				}
				continue
			}
			if len(e.Children) > 0 {
				if res, ok := findIn(e.Children); ok {
					return res, true
				}
			}
		}
		return nil, false
	}
	out, _ := findIn(entries)
	return out
}

// finishAsyncNoteOpen runs on the UI thread. It never replaces a session that
// appeared while the file was loading, and never revives a tab closed meanwhile.
func (w *Workspace) finishAsyncNoteOpen(res preparedNoteLoad, prevTabs []string, prevActive string, jump noteJump) {
	clean := res.clean
	installed := false
	defer w.RequestRedraw()
	defer func() {
		if res.sess != nil && !installed {
			res.sess.Close()
		}
	}()
	w.mu.RLock()
	active := w.state.ActiveTab
	wanted := active == clean || slices.Contains(w.state.OpenTabs, clean)
	_, loaded := w.sessions[clean]
	if !loaded {
		_, loaded = w.surfaces[clean]
	}
	w.mu.RUnlock()
	if !wanted {
		return
	}
	if res.err != nil && !loaded {
		w.abandonFailedOpen(clean, prevTabs, prevActive)
		w.setNotice(res.err.Error())
		return
	}
	if !loaded {
		w.installPreparedNoteOnMain(res)
		installed = true
	}
	w.mu.RLock()
	sess, surf := w.sessions[clean], w.surfaces[clean]
	w.mu.RUnlock()
	jump.apply(sess, surf)
	if active == clean {
		w.emitNoteOpenedIfChanged(clean)
		w.ReconcileExternalChanges("tab-switch")
		w.prefetchAdjacentSiblings(clean)
	}
}

// abandonFailedOpen drops the placeholder tab so a failed load is not retried
// on every frame, and returns to the note shown before it.
func (w *Workspace) abandonFailedOpen(clean string, prevTabs []string, prevActive string) {
	w.mu.Lock()
	slot := slices.Index(w.state.OpenTabs, clean)
	tabs := slices.DeleteFunc(slices.Clone(w.state.OpenTabs), func(p string) bool { return p == clean })
	if w.state.ActiveTab == clean {
		next := prevActive
		if next == clean {
			next = ""
		}
		if next != "" && !slices.Contains(tabs, next) {
			if slices.Contains(prevTabs, next) && slot >= 0 {
				tabs = slices.Insert(tabs, min(slot, len(tabs)), next)
			} else {
				next = ""
			}
		}
		if next == "" && len(tabs) > 0 {
			next = tabs[0]
		}
		w.state.ActiveTab = next
	}
	w.state.OpenTabs = tabs
	delete(w.tabBindings, clean)
	active := w.state.ActiveTab
	snapshot := slices.Clone(tabs)
	w.mu.Unlock()
	w.persistTabs(snapshot, active)
}

// flushReplacedSessionAsync snapshots a dirty replaced tab on the UI thread and
// writes it in the background through the autosave pipeline, which marks it
// saved only when nothing was typed since. On failure the session stays loaded.
func (w *Workspace) flushReplacedSessionAsync(path string) {
	w.mu.RLock()
	sess, surf := w.sessions[path], w.surfaces[path]
	source := w.noteSourceActiveLocked(path)
	inFlight := w.pluginInsertInFlight[path] > 0 || w.pluginInsertInFlight[filepath.Clean(path)] > 0
	generation := w.saveGeneration
	virtual := w.draftTabs[path]
	w.mu.RUnlock()
	if virtual || inFlight {
		return
	}
	if sess == nil || surf != nil || source {
		_ = w.flushSingleSession(path)
		return
	}
	md := sess.Markdown()
	batch := []pendingSessionSave{{path: path, sess: sess, rev: sess.DocRev(), md: md, sessMD: md, hasSessMD: true}}
	go func() {
		w.runAsyncSessionSaves(generation, batch)
		// Queued behind the pipeline's own completion callback.
		w.RunOnMain(func() { w.evictReplacedSession(path, sess) })
	}()
}

func (w *Workspace) evictReplacedSession(path string, sess *editor.Session) {
	clean := filepath.Clean(path)
	w.mu.Lock()
	keep := w.sessions[path] != sess || slices.Contains(w.state.OpenTabs, path) || w.state.ActiveTab == path ||
		w.noteSourceActiveLocked(path) || w.pluginInsertInFlight[path] > 0 || w.pluginInsertInFlight[clean] > 0 ||
		sess.Dirty() || sess.IsBusy() || !w.isSessionCleanAgainstLastDiskLocked(clean, sess)
	if keep {
		w.mu.Unlock()
		return
	}
	bind := w.tabBindings[clean]
	delete(w.sessions, path)
	delete(w.tabBindings, clean)
	delete(w.draftTabs, path)
	delete(w.lastSnapAt, path)
	delete(w.lastDiskMarkdown, clean)
	delete(w.lastDiskCleanRev, clean)
	w.mu.Unlock()
	w.parkOrCacheCleanSession(clean, sess, bind)
}
