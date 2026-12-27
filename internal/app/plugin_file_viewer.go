package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"block/internal/files"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	pluginFileViewerMaxCached  = 6
	pluginFileViewerFilePath   = "/__block_file__"
	pluginFileViewerCardW      = float32(440)
	pluginFileViewerThemeEvent = "block:viewer-theme"
	pluginFileViewerCSP        = pluginStageCSP
)

const pluginFileViewerPreloadScript = `(() => {
  if (window.blockView) return;
  const initTheme = __BLOCK_VIEWER_THEME__;
  const reportErr = (detail) => {
    try {
      const text = String(detail || "").trim();
      if (text) window.mygo.call("blockFileViewer.ReportError", text.slice(0, 2000)).catch(() => {});
    } catch (_) {}
  };
  let errCount = 0;
  const emitCaptured = (prefix, msg) => {
    if (errCount >= 30) return;
    errCount++;
    reportErr(prefix + ": " + msg);
  };
  window.addEventListener("error", (ev) => {
    if (ev && ev.message) {
      const loc = ev.filename ? " (" + ev.filename + ":" + (ev.lineno || 0) + ":" + (ev.colno || 0) + ")" : "";
      emitCaptured("window.error", ev.message + loc);
      return;
    }
    const t = ev && ev.target;
    if (t && t !== window && (t.src || t.href)) {
      emitCaptured("resource.error", (t.tagName || "ELEMENT") + " failed to load " + (t.src || t.href));
    }
  }, true);
  window.addEventListener("unhandledrejection", (ev) => {
    const r = ev && ev.reason;
    const msg = r && r.stack ? r.stack : (r && r.message ? r.message : String(r));
    emitCaptured("unhandledrejection", msg);
  });
  if (typeof console !== "undefined" && typeof console.error === "function") {
    const origErr = console.error.bind(console);
    console.error = (...args) => {
      try {
        const msg = args.map((a) => (a instanceof Error ? (a.stack || a.message) : (typeof a === "string" ? a : JSON.stringify(a)))).join(" ");
        emitCaptured("console.error", msg);
      } catch (_) {}
      return origErr(...args);
    };
  }
  const applyTheme = (t) => {
    if (!t) return;
    const mode = t.theme || (t.dark ? "dark" : "light");
    if (document.documentElement) {
      document.documentElement.dataset.theme = mode;
    }
    if (typeof window.__blockSetTheme === "function") {
      try { window.__blockSetTheme(mode, t); } catch (_) {}
    }
  };
  // MyGo decodes calls concurrently, so stamp edits before sending their payloads.
  let editRev = 0;
  window.blockView = Object.freeze({
    getFileInfo: () => window.mygo.call("blockFileViewer.GetFileInfo"),
    readText: () => window.mygo.call("blockFileViewer.ReadText"),
    readBase64: () => window.mygo.call("blockFileViewer.ReadBase64"),
    getFileUrl: () => window.mygo.call("blockFileViewer.GetFileURL"),
    markDirty: (dirty) => window.mygo.call("blockFileViewer.MarkDirty", !!dirty, ++editRev),
    save: (content) => window.mygo.call("blockFileViewer.Save", content, ++editRev),
    openWithDefaultApp: () => window.mygo.call("blockFileViewer.OpenWithDefaultApp"),
    revealInFolder: () => window.mygo.call("blockFileViewer.RevealInFolder"),
    reportError: (detail) => window.mygo.call("blockFileViewer.ReportError", String(detail ?? "")),
    onThemeChange: (fn) => window.mygo.on("block:viewer-theme", fn),
  });
  applyTheme(initTheme);
  document.addEventListener("DOMContentLoaded", () => {
    applyTheme(initTheme);
    window.mygo.on("block:viewer-theme", applyTheme);
  }, { once: true });
})();`

type pluginViewerThemePayload struct {
	Theme  string `json:"theme"`
	Dark   bool   `json:"dark"`
	Bg     string `json:"bg"`
	Fg     string `json:"fg"`
	CardBg string `json:"cardBg"`
	Border string `json:"border"`
}

func pluginViewerThemeFromPalette(pal theme.Palette) pluginViewerThemePayload {
	mode := "light"
	if pal.Dark {
		mode = "dark"
	}
	return pluginViewerThemePayload{
		Theme:  mode,
		Dark:   pal.Dark,
		Bg:     stagePaletteHex(pal.Paper),
		Fg:     stagePaletteHex(pal.Text),
		CardBg: stagePaletteHex(pal.Card),
		Border: stagePaletteHex(pal.Hairline),
	}
}

func buildPluginFileViewerPreload(pal theme.Palette) string {
	raw, err := json.Marshal(pluginViewerThemeFromPalette(pal))
	if err != nil {
		raw = []byte("null")
	}
	return strings.ReplaceAll(pluginFileViewerPreloadScript, "__BLOCK_VIEWER_THEME__", string(raw))
}

var (
	pluginFileViewerRuntimeOnce sync.Once
	pluginFileViewerRuntimeErr  error
	pluginFileViewerThemeEv     *mygo.Event[pluginViewerThemePayload]
)

type pluginFileViewerPageBinding struct {
	workspace  *Workspace
	pluginID   string
	viewerID   string
	pluginRoot string
	entry      string
	filePath   string
	editable   bool
	canWrite   bool
	version    *pluginViewerFileVersion
	surf       *atomic.Pointer[TabSurface]
}

var pluginFileViewerPages = struct {
	mu sync.RWMutex
	m  map[*mygo.Page]pluginFileViewerPageBinding
}{
	m: make(map[*mygo.Page]pluginFileViewerPageBinding),
}

func registerPluginFileViewerPage(page *mygo.Page, b pluginFileViewerPageBinding) {
	if page == nil {
		return
	}
	if b.canWrite {
		b.version = &pluginViewerFileVersion{}
	}
	pluginFileViewerPages.mu.Lock()
	pluginFileViewerPages.m[page] = b
	pluginFileViewerPages.mu.Unlock()
}

func unregisterPluginFileViewerPage(page *mygo.Page) {
	if page == nil {
		return
	}
	pluginFileViewerPages.mu.Lock()
	delete(pluginFileViewerPages.m, page)
	pluginFileViewerPages.mu.Unlock()
}

func lookupPluginFileViewerPage(page *mygo.Page) (pluginFileViewerPageBinding, bool) {
	if page == nil {
		return pluginFileViewerPageBinding{}, false
	}
	pluginFileViewerPages.mu.RLock()
	b, ok := pluginFileViewerPages.m[page]
	pluginFileViewerPages.mu.RUnlock()
	return b, ok
}

// RegisterPluginFileViewerRuntime registers the shared block-plugin:// protocol,
// per-tab blockFileViewer IPC bridge, and theme change event once.
func RegisterPluginFileViewerRuntime() error {
	pluginFileViewerRuntimeOnce.Do(func() {
		if err := RegisterPluginStageRuntime(); err != nil {
			pluginFileViewerRuntimeErr = err
			return
		}
		mygo.BindAs("blockFileViewer", &pluginFileViewerBridge{})
		pluginFileViewerThemeEv = mygo.NewEvent[pluginViewerThemePayload](pluginFileViewerThemeEvent)
	})
	return pluginFileViewerRuntimeErr
}

func setFileViewerOfflineHeaders(h http.Header) {
	h.Set("Content-Security-Policy", pluginFileViewerCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

// handlePluginFileViewerProtocolRequest serves either the plugin's own web/
// assets or the single tab-bound file at /__block_file__ under block-plugin://.
func handlePluginFileViewerProtocolRequest(w http.ResponseWriter, r *http.Request, b pluginFileViewerPageBinding) {
	setFileViewerOfflineHeaders(w.Header())

	if r == nil || r.URL == nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if b.pluginID == "" || b.pluginRoot == "" || b.filePath == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.URL.User != nil || r.URL.Port() != "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	reqPluginID, hostOK := parsePluginStageHost(r.URL.Host)
	if !hostOK {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !strings.EqualFold(reqPluginID, b.pluginID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if _, active := plugins.ResolvePluginFileViewer(b.pluginID, b.viewerID); !active {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == pluginFileViewerFilePath {
		servePluginFileViewerBoundFile(w, r, b)
		return
	}
	if strings.HasPrefix(r.URL.Path, pluginStageAssetPrefix) {
		var sup *plugins.Supervisor
		if b.workspace != nil {
			sup = b.workspace.Plugins()
		}
		servePluginSameOriginAsset(w, r, sup, b.pluginID)
		return
	}

	rawLower := strings.ToLower(r.URL.RawPath)
	if strings.Contains(rawLower, "..") || strings.Contains(rawLower, "%2e%2e") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	relPath, err := normalizeStageWebRelPath(r.URL.Path)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	f, info, root, err := openStageWebFileStream(b.pluginRoot, relPath)
	if err != nil {
		switch {
		case errors.Is(err, errStagePathBlocked):
			http.Error(w, "forbidden", http.StatusForbidden)
		case os.IsNotExist(err):
			http.Error(w, "not found", http.StatusNotFound)
		default:
			http.Error(w, "unable to read viewer asset", http.StatusInternalServerError)
		}
		return
	}
	defer root.Close()
	defer f.Close()

	w.Header().Set("Content-Type", stageContentType(relPath))
	http.ServeContent(w, r, path.Base(relPath), info.ModTime(), f)
}

func openVerifiedBoundFile(b pluginFileViewerPageBinding) (*os.File, os.FileInfo, error) {
	cleanPath := filepath.Clean(b.filePath)
	if strings.TrimSpace(b.filePath) == "" {
		return nil, nil, errors.New("bound file path unavailable")
	}
	linfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, nil, errors.New("bound file must be a regular non-symlink file")
	}
	f, actual, err := files.OpenRegularNonBlockNoFollow(cleanPath)
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(linfo, actual) {
		_ = f.Close()
		return nil, nil, errors.New("bound file identity changed during open")
	}
	return f, actual, nil
}

// Only an editable viewer needs a baseline. Reading again after an external
// change must not silently authorise overwriting that change. Only a successful
// save advances this page's version. Never hold the controller lock over I/O.
type pluginViewerFileVersion struct {
	mu    sync.Mutex
	known bool
	fp    int64
}

func (b pluginFileViewerPageBinding) expectedFingerprint(f *os.File, info os.FileInfo, data []byte) (int64, error) {
	v := b.version
	if v == nil {
		return 0, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.known {
		return v.fp, nil
	}

	// A viewer can save without first requesting the file contents. In
	// that case check the opening identity and timestamps before hashing.
	if f == nil {
		file, disk, err := openVerifiedBoundFile(b)
		if err != nil {
			return 0, err
		}
		defer file.Close()
		if !os.SameFile(info, disk) || info.Size() != disk.Size() || !info.ModTime().Equal(disk.ModTime()) {
			return 0, errors.New(theme.Tr("磁盘上的文件已修改，未覆盖", "The file changed on disk and was not overwritten"))
		}
		f = file
	}

	// Match files.WriteBytesConditionalFingerprintChecked on the raw bytes.
	// For Range clients scan once, without buffering the file or seeking it.
	h := fnv.New64a()
	n := int64(len(data))
	if data != nil {
		_, _ = h.Write(data)
	} else {
		var err error
		n, err = io.Copy(h, io.NewSectionReader(f, 0, info.Size()))
		if err != nil {
			return 0, err
		}
	}
	after, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if n != info.Size() || n != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return 0, errors.New(theme.Tr("读取时文件已变化，请重新打开", "File changed while reading. Reopen it."))
	}
	v.fp, v.known = int64(h.Sum64()), true
	return v.fp, nil
}

func servePluginFileViewerBoundFile(w http.ResponseWriter, r *http.Request, b pluginFileViewerPageBinding) {
	f, info, err := openVerifiedBoundFile(b)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	defer f.Close()
	if r.Method == http.MethodGet {
		if _, err := b.expectedFingerprint(f, info, nil); err != nil {
			http.Error(w, "file changed while reading", http.StatusConflict)
			return
		}
	}

	name := filepath.Base(b.filePath)
	w.Header().Set("Content-Type", stageContentType(name))
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func controlledViewerDisplayPath(w *Workspace, filePath string) string {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" {
		return ""
	}
	if w != nil {
		var roots []string
		if activeRoot := strings.TrimSpace(w.State().Folder); activeRoot != "" {
			roots = append(roots, activeRoot)
		}
		roots = append(roots, w.Notebooks()...)
		for _, root := range roots {
			cleanRoot := filepath.Clean(strings.TrimSpace(root))
			if cleanRoot == "" {
				continue
			}
			rel, err := filepath.Rel(cleanRoot, clean)
			if err == nil && rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.Base(clean)
}

type pluginFileViewerBridge struct{}

func resolveBridgeFileViewer(ctx context.Context) (pluginFileViewerPageBinding, *TabSurface, plugins.PluginFileViewerInfo, error) {
	page := mygo.CallerPage(ctx)
	b, ok := lookupPluginFileViewerPage(page)
	if !ok || b.workspace == nil || b.filePath == "" {
		return pluginFileViewerPageBinding{}, nil, plugins.PluginFileViewerInfo{}, errors.New("file viewer page is not registered")
	}
	info, active := plugins.ResolvePluginFileViewer(b.pluginID, b.viewerID)
	if !active {
		return pluginFileViewerPageBinding{}, nil, plugins.PluginFileViewerInfo{}, errors.New("plugin file viewer is no longer active")
	}
	var surf *TabSurface
	if b.surf != nil {
		surf = b.surf.Load()
	}
	return b, surf, info, nil
}

func (s *pluginFileViewerBridge) GetFileInfo(ctx context.Context) (map[string]any, error) {
	b, surf, info, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return nil, err
	}
	var size int64
	if st, statErr := os.Lstat(b.filePath); statErr == nil && st.Mode().IsRegular() {
		size = st.Size()
	} else if surf != nil {
		c := b.workspace.pluginViewerCtrl
		c.mu.Lock()
		size = surf.FileSize
		c.mu.Unlock()
	}
	pal := theme.Ocean()
	tp := pluginViewerThemeFromPalette(pal)
	canWrite := info.Editable && info.CanWrite
	name := filepath.Base(b.filePath)
	ext := strings.ToLower(filepath.Ext(name))
	return map[string]any{
		"plugin_id": b.pluginID,
		"viewer_id": b.viewerID,
		"path":      controlledViewerDisplayPath(b.workspace, b.filePath),
		"name":      name,
		"ext":       ext,
		"size":      size,
		"editable":  canWrite,
		"readonly":  !canWrite,
		"theme":     tp.Theme,
		"dark":      tp.Dark,
		"locale":    string(theme.Language()),
		"palette":   tp,
	}, nil
}

func readVerifiedBoundFileBytes(b pluginFileViewerPageBinding) ([]byte, error) {
	f, info, err := openVerifiedBoundFile(b)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if _, err := b.expectedFingerprint(f, info, data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *pluginFileViewerBridge) ReadText(ctx context.Context) (string, error) {
	b, _, _, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return "", err
	}
	data, err := readVerifiedBoundFileBytes(b)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (s *pluginFileViewerBridge) ReadBase64(ctx context.Context) (string, error) {
	b, _, _, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return "", err
	}
	data, err := readVerifiedBoundFileBytes(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func (s *pluginFileViewerBridge) GetFileURL(ctx context.Context) (string, error) {
	b, surf, _, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return "", err
	}
	var rev uint64
	if surf != nil {
		c := b.workspace.pluginViewerCtrl
		c.mu.Lock()
		rev = surf.HTMLPreviewRev
		c.mu.Unlock()
	}
	return fmt.Sprintf("%s?v=%d", pluginFileViewerFilePath, rev), nil
}

func (s *pluginFileViewerBridge) OpenWithDefaultApp(ctx context.Context) (map[string]any, error) {
	b, _, _, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return nil, err
	}
	f, _, err := openVerifiedBoundFile(b)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	if plugins.IsForbiddenExecutableFile(b.filePath) {
		return nil, errors.New("refusing to launch executable or script file from file viewer")
	}
	if !mygo.App.IsReady() {
		return nil, plugins.ErrSystemUnavailable
	}
	var openErr error
	done := make(chan struct{})
	mygo.RunOnMain(func() {
		defer close(done)
		win := b.workspace.Window()
		if win == nil || !win.IsFocused() {
			openErr = plugins.ErrSystemCanceled
			return
		}
		openErr = mygo.Shell.OpenPath(b.filePath)
	})
	select {
	case <-done:
	case <-ctx.Done():
		return nil, plugins.ErrSystemCanceled
	}
	if openErr != nil {
		return nil, openErr
	}
	return map[string]any{"ok": true}, nil
}

func (s *pluginFileViewerBridge) RevealInFolder(ctx context.Context) (map[string]any, error) {
	b, _, _, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return nil, err
	}
	f, _, err := openVerifiedBoundFile(b)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	if !mygo.App.IsReady() {
		return nil, plugins.ErrSystemUnavailable
	}
	var revealErr error
	done := make(chan struct{})
	mygo.RunOnMain(func() {
		defer close(done)
		win := b.workspace.Window()
		if win == nil || !win.IsFocused() {
			revealErr = plugins.ErrSystemCanceled
			return
		}
		mygo.Shell.ShowItemInFolder(b.filePath)
	})
	select {
	case <-done:
	case <-ctx.Done():
		return nil, plugins.ErrSystemCanceled
	}
	if revealErr != nil {
		return nil, revealErr
	}
	return map[string]any{"ok": true}, nil
}

func (s *pluginFileViewerBridge) ReportError(ctx context.Context, detail string) error {
	page := mygo.CallerPage(ctx)
	b, ok := lookupPluginFileViewerPage(page)
	if !ok || b.workspace == nil {
		return errors.New("file viewer page is not registered")
	}
	msg := strings.TrimSpace(detail)
	if msg == "" {
		return nil
	}
	if sup := b.workspace.Plugins(); sup != nil {
		sup.RecordWebViewError(b.pluginID, fmt.Sprintf("[viewer:%s] %s", b.viewerID, msg))
	}
	return nil
}

func (c *pluginFileViewerController) boundEntryLocked(b pluginFileViewerPageBinding, surf *TabSurface) *pluginFileViewerEntry {
	entry := c.entries[b.filePath]
	if entry == nil || &entry.surf != b.surf || surf == nil || entry.surf.Load() != surf {
		return nil
	}
	return entry
}

// MyGo replaces the page context on navigation. A fresh preload restarts its
// sequence, while calls without a stamp follow the order accepted here.
func (e *pluginFileViewerEntry) editRevLocked(ctx context.Context, seq []uint64) uint64 {
	if e.pageDone != ctx.Done() {
		e.pageDone = ctx.Done()
		e.dirtyRev, e.saveRev = 0, 0
	}
	if len(seq) != 0 && seq[0] != 0 {
		return seq[0]
	}
	return e.dirtyRev + 1
}

func (s *pluginFileViewerBridge) MarkDirty(ctx context.Context, dirty bool, seq ...uint64) (map[string]any, error) {
	b, surf, info, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return nil, err
	}
	if !info.Editable || !info.CanWrite {
		return nil, errors.New("file viewer does not have write permission")
	}
	c := b.workspace.pluginViewerCtrl
	c.mu.Lock()
	entry := c.boundEntryLocked(b, surf)
	if entry == nil || ctx.Err() != nil {
		c.mu.Unlock()
		return nil, errors.New("file viewer page is no longer current")
	}
	if rev := entry.editRevLocked(ctx, seq); rev > entry.dirtyRev {
		entry.dirtyRev = rev
		entry.dirtyAfterSave = dirty
		surf.PluginViewerDirty.Store(dirty || c.saves[b.filePath] != nil)
	}
	c.mu.Unlock()
	b.workspace.RequestRedraw()
	return map[string]any{"ok": true, "dirty": dirty}, nil
}

func (s *pluginFileViewerBridge) Save(ctx context.Context, content any, seq ...uint64) (map[string]any, error) {
	b, surf, info, err := resolveBridgeFileViewer(ctx)
	if err != nil {
		return nil, err
	}
	if !info.Editable || !info.CanWrite {
		return nil, errors.New("file viewer does not have write permission")
	}

	c := b.workspace.pluginViewerCtrl
	c.mu.Lock()
	entry := c.boundEntryLocked(b, surf)
	if entry == nil || ctx.Err() != nil {
		c.mu.Unlock()
		return nil, errors.New("file viewer page is no longer current")
	}
	rev := entry.editRevLocked(ctx, seq)
	if rev <= entry.saveRev {
		c.mu.Unlock()
		return nil, errors.New("file viewer save superseded by a newer save")
	}
	entry.saveRev = rev
	if rev > entry.dirtyRev {
		entry.dirtyRev = rev
		entry.dirtyAfterSave = true
	}
	// Pin before waiting. Only saves of the same path wait for each other,
	// and the controller lock never spans I/O or callbacks.
	prev, done := c.saves[b.filePath], make(chan struct{})
	c.saves[b.filePath] = done
	surf.PluginViewerDirty.Store(true)
	c.mu.Unlock()

	saved := false
	defer func() {
		c.mu.Lock()
		if c.saves[b.filePath] == done {
			delete(c.saves, b.filePath)
			if c.boundEntryLocked(b, surf) == entry {
				if saved && entry.pageDone == ctx.Done() && entry.dirtyRev == rev {
					entry.dirtyAfterSave = false
				}
				surf.PluginViewerDirty.Store(entry.dirtyAfterSave)
			}
		}
		c.mu.Unlock()
		close(done)
		b.workspace.RequestRedraw()
	}()
	if prev != nil {
		<-prev
	}

	var data []byte
	switch v := content.(type) {
	case string:
		data = []byte(v)
	case map[string]any:
		rawB64, ok := v["base64"].(string)
		if !ok {
			return nil, errors.New("save payload object must contain a base64 string field")
		}
		decoded, decErr := base64.StdEncoding.DecodeString(rawB64)
		if decErr != nil {
			return nil, fmt.Errorf("invalid base64 content: %w", decErr)
		}
		data = decoded
	default:
		return nil, errors.New("save content must be a UTF-8 string or {base64: string}")
	}

	cleanPath := filepath.Clean(b.filePath)
	if surf.GetBinding == nil || b.version == nil {
		return nil, errors.New("bound file target unavailable")
	}
	// The second result means confinement or enforced identity. An ordinary
	// file opened from Finder also has a verified path and file identity.
	target, _ := surf.GetBinding()
	if target.FileInfo == nil || filepath.Clean(target.AbsPath) != cleanPath ||
		(target.ConfineRoot != "" && filepath.Join(target.ConfineRoot, target.ConfineRel) != cleanPath) {
		return nil, errors.New("bound file target mismatch")
	}
	expected, err := b.expectedFingerprint(nil, target.FileInfo, nil)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	current := c.boundEntryLocked(b, surf) == entry && ctx.Err() == nil
	c.mu.Unlock()
	if !current {
		return nil, errors.New("file viewer page is no longer current")
	}
	if info, ok := plugins.ResolvePluginFileViewer(b.pluginID, b.viewerID); !ok || !info.Editable || !info.CanWrite {
		return nil, errors.New("file viewer does not have write permission")
	}
	var newFP int64
	var newInfo os.FileInfo
	var newID string
	if target.ConfineRoot != "" {
		newFP, newInfo, newID, err = files.WriteBytesConditionalFingerprintInRoot(
			target.ConfineRoot, target.ConfineRel, data, expected, target.ConfineRootInfo, target.FileInfo)
	} else {
		newFP, newInfo, newID, err = files.WriteBytesConditionalFingerprintChecked(cleanPath, data, expected, target.FileInfo)
	}
	if err != nil {
		return nil, err
	}
	b.version.mu.Lock()
	b.version.fp = newFP
	b.version.mu.Unlock()
	c.mu.Lock()
	current = c.boundEntryLocked(b, surf) == entry
	if current {
		surf.FileSize = newInfo.Size()
		surf.BumpHTMLPreviewRev()
	}
	c.mu.Unlock()
	if current && surf.OnSavedIdentity != nil {
		surf.OnSavedIdentity(newInfo, newID)
	}
	saved = true
	return map[string]any{"ok": true, "size": len(data)}, nil
}

type pluginFileViewerEntry struct {
	path       string
	pluginID   string
	viewerID   string
	entryPath  string
	viewerGen  uint64
	win        *mygo.Window
	wv         *mygo.WebView
	page       *mygo.Page
	unsubNav   func()
	surf       atomic.Pointer[TabSurface]
	lastRev    uint64
	lastUsed   uint64
	pageZoom   float64
	lastDark   bool
	lastLocale string

	// Edit ordering is guarded by controller.mu.
	pageDone       <-chan struct{}
	dirtyRev       uint64
	saveRev        uint64
	dirtyAfterSave bool
}

func (e *pluginFileViewerEntry) destroy() {
	if e == nil {
		return
	}
	unregisterPluginFileViewerPage(e.page)
	if e.unsubNav != nil {
		e.unsubNav()
		e.unsubNav = nil
	}
	if e.wv != nil && !e.wv.IsDestroyed() {
		e.wv.Destroy()
	}
	e.wv = nil
	e.page = nil
}

type pluginFileViewerController struct {
	w *Workspace

	mu        sync.Mutex
	entries   map[string]*pluginFileViewerEntry
	saves     map[string]chan struct{} // pending saves by path, retained across ClosePath
	useClock  uint64
	failedWin *mygo.Window
	failedErr map[string]string
}

func newPluginFileViewerController(w *Workspace) *pluginFileViewerController {
	return &pluginFileViewerController{
		w:         w,
		entries:   make(map[string]*pluginFileViewerEntry),
		saves:     make(map[string]chan struct{}),
		failedErr: make(map[string]string),
	}
}

func (c *pluginFileViewerController) recordFailure(win *mygo.Window, cleanPath, errMsg string) {
	c.mu.Lock()
	if c.failedWin != win {
		c.failedWin = win
		clear(c.failedErr)
	}
	c.failedErr[cleanPath] = errMsg
	c.mu.Unlock()
}

func (e *pluginFileViewerEntry) dirty() bool {
	surf := e.surf.Load()
	return surf != nil && surf.PluginViewerDirty.Load()
}

// Choose again after WebView creation, since a page may have become dirty.
func (c *pluginFileViewerController) oldestCleanLocked() *pluginFileViewerEntry {
	var oldest *pluginFileViewerEntry
	for _, e := range c.entries {
		if !e.dirty() && (oldest == nil || e.lastUsed < oldest.lastUsed) {
			oldest = e
		}
	}
	return oldest
}

func viewerCacheFullMessage() string {
	return theme.Tr("所有查看器都有未保存的修改，请先保存其中一个文件。", "All viewers have unsaved changes. Save a file to open another viewer.")
}

func (c *pluginFileViewerController) ensureEntry(win *mygo.Window, pal theme.Palette, surf *TabSurface) (*pluginFileViewerEntry, string, bool) {
	if c == nil || surf == nil || strings.TrimSpace(surf.Path) == "" {
		return nil, "", false
	}
	cleanPath := filepath.Clean(surf.Path)
	info, ok := plugins.ResolvePluginFileViewer(surf.PluginViewerPluginID, surf.PluginViewerID)
	if !ok {
		info, ok = plugins.ResolvePluginFileViewerForPath(cleanPath)
	}
	curGen := plugins.FileViewerGeneration()
	locale := string(theme.Language())
	dark := pal.Dark

	c.mu.Lock()
	if win == nil || win.IsDestroyed() {
		c.mu.Unlock()
		return nil, "", false
	}
	previous := c.entries[cleanPath]
	if previous == nil && c.saves[cleanPath] != nil {
		// A forced close detached the writer. Reopen after its final redraw.
		c.mu.Unlock()
		return nil, "", true
	}
	if !ok {
		if previous != nil && !previous.dirty() {
			delete(c.entries, cleanPath)
		} else {
			previous = nil
		}
		delete(c.failedErr, cleanPath)
		c.mu.Unlock()
		previous.destroy()
		return nil, theme.Tr("负责打开此文件格式的插件已停用或卸载。", "The plugin viewer for this file format is disabled or uninstalled."), false
	}
	if existing := previous; existing != nil {
		dirty := existing.dirty()
		if existing.wv != nil && !existing.wv.IsDestroyed() && existing.win == win &&
			existing.pluginID == info.PluginID && existing.viewerID == info.ViewerID &&
			existing.entryPath == info.Entry && (existing.viewerGen == curGen || dirty) &&
			(!dirty || existing.surf.Load() == surf) {
			c.useClock++
			existing.lastUsed = c.useClock
			existing.surf.Store(surf)
			themeChanged := existing.lastDark != dark
			existing.lastDark = dark
			existing.lastLocale = locale
			page := existing.page
			wv := existing.wv
			c.mu.Unlock()
			if themeChanged && page != nil {
				pushPluginViewerTheme(wv, page, pal)
			}
			return existing, "", false
		}
		if dirty {
			c.mu.Unlock()
			return nil, theme.Tr("原查看器有未保存的修改，请恢复原查看器后保存。", "Restore the original viewer to save your changes."), false
		}
	} else if len(c.entries) >= pluginFileViewerMaxCached && c.oldestCleanLocked() == nil {
		c.mu.Unlock()
		return nil, viewerCacheFullMessage(), false
	}

	if c.failedWin == win {
		if errMsg, hasErr := c.failedErr[cleanPath]; hasErr && errMsg != "" {
			c.mu.Unlock()
			return nil, errMsg, false
		}
	} else {
		c.failedWin = win
		clear(c.failedErr)
	}
	c.mu.Unlock()

	if err := RegisterPluginFileViewerRuntime(); err != nil {
		files.LogErrorf("register plugin file viewer runtime failed: %v", err)
		c.recordFailure(win, cleanPath, err.Error())
		return nil, err.Error(), false
	}

	var onReady func()
	if c.w != nil {
		onReady = c.w.RequestRedraw
	}
	rules, rulesReady := ensurePluginStageContentRules(onReady)
	if !rulesReady {
		return nil, "", true
	}

	devTools := mygo.DevToolsDisabled
	if c.w != nil {
		if sup := c.w.Plugins(); sup != nil && sup.IsDevPlugin(info.PluginID) {
			devTools = mygo.DevToolsEnabled
		}
	}
	wv, err := win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: stagePaletteHex(pal.Paper),
		Page: mygo.PageOptions{
			PreloadScript: buildPluginFileViewerPreload(pal),
			ContentRules:  rules,
			DevTools:      devTools,
			PinchZoom:     true,
		},
	})
	if err != nil {
		c.recordFailure(win, cleanPath, err.Error())
		return nil, err.Error(), false
	}

	page := wv.Page()
	if page == nil {
		wv.Destroy()
		errMsg := "plugin file viewer webview page unavailable"
		c.recordFailure(win, cleanPath, errMsg)
		return nil, errMsg, false
	}

	entry := &pluginFileViewerEntry{
		path:       cleanPath,
		pluginID:   info.PluginID,
		viewerID:   info.ViewerID,
		entryPath:  info.Entry,
		viewerGen:  curGen,
		win:        win,
		wv:         wv,
		page:       page,
		pageZoom:   1.0,
		lastDark:   dark,
		lastLocale: locale,
	}
	entry.surf.Store(surf)

	registerPluginFileViewerPage(page, pluginFileViewerPageBinding{
		workspace:  c.w,
		pluginID:   info.PluginID,
		viewerID:   info.ViewerID,
		pluginRoot: info.PluginRoot,
		entry:      info.Entry,
		filePath:   cleanPath,
		editable:   info.Editable,
		canWrite:   info.CanWrite,
		surf:       &entry.surf,
	})

	page.SetWindowOpenHandler(func(_ mygo.WindowOpenRequest) *mygo.WindowOptions {
		return nil
	})
	pluginID := info.PluginID
	entry.unsubNav = page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e == nil {
			return
		}
		if !isAllowedStageNavigation(e.URL, pluginID) {
			e.PreventDefault()
		}
	})

	relEntry := strings.TrimPrefix(info.Entry, "web/")
	targetURL := pluginStageScheme + "://" + info.PluginID + "/" + strings.TrimPrefix(relEntry, "/")
	if err := page.LoadURL(targetURL); err != nil {
		entry.destroy()
		files.LogWarnf("load plugin file viewer URL %s failed: %v", targetURL, err)
		c.recordFailure(win, cleanPath, err.Error())
		return nil, err.Error(), false
	}

	c.mu.Lock()
	if win.IsDestroyed() {
		c.mu.Unlock()
		entry.destroy()
		return nil, "", false
	}
	if c.entries[cleanPath] != previous || c.saves[cleanPath] != nil || (previous != nil && previous.dirty()) {
		c.mu.Unlock()
		entry.destroy()
		if onReady != nil {
			onReady()
		}
		return nil, "", true
	}
	evicted := previous
	if evicted == nil && len(c.entries) >= pluginFileViewerMaxCached {
		evicted = c.oldestCleanLocked()
		if evicted == nil {
			c.mu.Unlock()
			entry.destroy()
			return nil, viewerCacheFullMessage(), false
		}
		delete(c.entries, evicted.path)
	}
	c.useClock++
	entry.lastUsed = c.useClock
	entry.lastRev = surf.HTMLPreviewRev
	surf.PluginViewerPluginID = info.PluginID
	surf.PluginViewerID = info.ViewerID
	surf.PluginViewerEditable = info.Editable
	c.entries[cleanPath] = entry
	delete(c.failedErr, cleanPath)
	c.mu.Unlock()
	evicted.destroy()
	return entry, "", false
}

func pushPluginViewerTheme(wv *mygo.WebView, page *mygo.Page, pal theme.Palette) {
	tp := pluginViewerThemeFromPalette(pal)
	if wv != nil && !wv.IsDestroyed() {
		_ = wv.SetBackgroundColor(tp.Bg)
	}
	if page == nil {
		return
	}
	if pluginFileViewerThemeEv != nil {
		_ = pluginFileViewerThemeEv.EmitPage(page, tp)
	}
	rawPayload, err := json.Marshal(tp)
	if err != nil {
		return
	}
	js := fmt.Sprintf("try{if(document.documentElement){document.documentElement.dataset.theme=%s;}if(typeof window.__blockSetTheme==='function'){window.__blockSetTheme(%s,%s);}}catch(_){}",
		strconv.Quote(tp.Theme), strconv.Quote(tp.Theme), string(rawPayload))
	go func() {
		_, _ = page.Eval(js)
	}()
}

// NotifyThemeChanged synchronizes theme palette changes to all open plugin file viewer WebViews.
func (c *pluginFileViewerController) NotifyThemeChanged(pal theme.Palette) {
	if c == nil {
		return
	}
	type target struct {
		wv   *mygo.WebView
		page *mygo.Page
	}
	c.mu.Lock()
	targets := make([]target, 0, len(c.entries))
	for _, entry := range c.entries {
		if entry != nil && entry.wv != nil && !entry.wv.IsDestroyed() {
			entry.lastDark = pal.Dark
			targets = append(targets, target{wv: entry.wv, page: entry.page})
		}
	}
	c.mu.Unlock()
	for _, t := range targets {
		pushPluginViewerTheme(t.wv, t.page, pal)
	}
}

// AdjustZoom adjusts page zoom for an open plugin file viewer tab (Cmd+/Cmd-/Cmd0).
func (c *pluginFileViewerController) AdjustZoom(p string, delta int) bool {
	if c == nil || strings.TrimSpace(p) == "" {
		return false
	}
	cleanPath := filepath.Clean(p)
	c.mu.Lock()
	entry := c.entries[cleanPath]
	if entry == nil || entry.wv == nil || entry.wv.IsDestroyed() || entry.page == nil {
		c.mu.Unlock()
		return false
	}
	z := entry.pageZoom
	if z <= 0 {
		z = 1.0
	}
	switch {
	case delta > 0:
		z *= 1.1
	case delta < 0:
		z /= 1.1
	default:
		z = 1.0
	}
	if z < 0.25 {
		z = 0.25
	} else if z > 4.0 {
		z = 4.0
	}
	entry.pageZoom = z
	page := entry.page
	c.mu.Unlock()
	page.SetZoomFactor(z)
	return true
}

// ClosePath destroys and removes the cached plugin file viewer WebView for p.
func (c *pluginFileViewerController) ClosePath(p string) {
	if c == nil || strings.TrimSpace(p) == "" {
		return
	}
	cleanPath := filepath.Clean(p)
	c.mu.Lock()
	entry := c.entries[cleanPath]
	delete(c.entries, cleanPath)
	delete(c.failedErr, cleanPath)
	c.mu.Unlock()
	if entry != nil {
		entry.destroy()
	}
}

// DestroyAll destroys all cached plugin file viewer WebViews and unregisters their pages.
func (c *pluginFileViewerController) DestroyAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	all := make([]*pluginFileViewerEntry, 0, len(c.entries))
	for _, entry := range c.entries {
		all = append(all, entry)
	}
	clear(c.entries)
	clear(c.failedErr)
	c.failedWin = nil
	c.mu.Unlock()
	for _, entry := range all {
		entry.destroy()
	}
}

func (c *pluginFileViewerController) renderPlaceholder(uiCtx *ui.Context, pal theme.Palette, surf *TabSurface, errMsg string, onOpenExternal func()) {
	title := ""
	if surf != nil {
		title = filepath.Base(surf.Path)
	}
	wrap := ui.Column(uiCtx.Key("plugin-file-viewer-stage")).
		Fill().MinWidth(0).MinHeight(0).
		Background(pal.Shell).
		Padding(theme.Space24).
		Justify(ui.Center).
		AlignItems(ui.Center)
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		wrap.Background(pal.Paper)
	}
	bui.Probe(wrap, "plugin-file-viewer-stage")
	wrap.Children(func() {
		card := ui.Column(uiCtx.Key("plugin-file-viewer-placeholder")).
			Width(pluginFileViewerCardW).MaxWidth(pluginFileViewerCardW).MinWidth(0).
			Padding(theme.Space24).Gap(theme.Space12)
		if glassShell {
			bui.GroupCardSurface(card.FillWidth())
		} else {
			bui.Elevate(card.Background(pal.Card).Border(1, pal.Hairline).Radius(theme.RadiusLG), theme.ElevationCard)
		}
		card.Children(func() {
			if title != "" {
				bui.FadeText(uiCtx, title).
					FillWidth().MinWidth(0).
					FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
					FontWeight(theme.WeightTitle).TextColor(pal.Text)
			}
			if strings.TrimSpace(errMsg) != "" {
				msg := ui.Text(uiCtx, errMsg).
					FillWidth().MinWidth(0).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.Danger)
				if glassShell {
					msg.Wrap()
				}
			}
			if onOpenExternal != nil {
				actions := ui.Row(uiCtx.Key("plugin-file-viewer-placeholder-actions")).
					FillWidth().MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Gap(theme.Space8)
				actions.Children(func() {
					openLabel := theme.Tr("用默认应用打开", "Open in default app")
					openBtn := ui.ButtonBase(uiCtx.Key("plugin-file-viewer-open-external-btn")).
						Height(theme.HeightControl).Padding(0, theme.Space16).
						Radius(theme.RadiusMD).Center().Cursor(ui.CursorPointer).
						Background(pal.Accent).Border(1, pal.Accent).
						Label(openLabel)
					if glassShell {
						openBtn.Radius(theme.RadiusPill)
					}
					openBtn.Children(func() {
						ui.Text(uiCtx, openLabel).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.Paper)
					})
					if openBtn.Clicked() {
						onOpenExternal()
					}
				})
			}
		})
	})
}

// Render displays the isolated per-tab plugin file viewer WebView for surf.
func (c *pluginFileViewerController) Render(uiCtx *ui.Context, pal theme.Palette, surf *TabSurface, onOpenExternal func()) {
	if c == nil || surf == nil {
		return
	}
	var win *mygo.Window
	if c.w != nil {
		win = c.w.Window()
	}
	if win == nil || win.IsDestroyed() {
		c.renderPlaceholder(uiCtx, pal, surf, "", onOpenExternal)
		return
	}
	entry, errMsg, loading := c.ensureEntry(win, pal, surf)
	if loading {
		wrap := ui.Column(uiCtx.Key("plugin-file-viewer-stage")).Fill().MinWidth(0).MinHeight(0).Background(pal.Paper)
		bui.Probe(wrap, "plugin-file-viewer-stage")
		return
	}
	if entry == nil || entry.wv == nil || entry.wv.IsDestroyed() {
		c.renderPlaceholder(uiCtx, pal, surf, errMsg, onOpenExternal)
		return
	}
	wrap := ui.Column(uiCtx.Key("plugin-file-viewer-stage")).Fill().MinWidth(0).MinHeight(0)
	bui.Probe(wrap, "plugin-file-viewer-stage")
	wrap.Children(func() {
		ui.WebView(uiCtx.Key("plugin-file-viewer-webview-"+entry.pluginID+"-"+entry.viewerID+"-"+entry.path), entry.wv).Fill().
			DrawOver(func(_ *ui.Painter, r ui.Rect) {
				bui.SetWebViewHole(r)
			})
	})
	handleWebViewSurfaceShortcuts(uiCtx, surf, entry.wv, entry.page, false)
}

// RenderPluginFileViewer renders the per-tab plugin file viewer for surf.
func (w *Workspace) RenderPluginFileViewer(c *ui.Context, pal theme.Palette, surf *TabSurface) {
	if w == nil || w.pluginViewerCtrl == nil || surf == nil {
		return
	}
	path := surf.Path
	onOpenExternal := func() {
		if path == "" {
			return
		}
		if !mygo.App.IsReady() {
			c.OpenURL(LocalFileURL(path))
			return
		}
		go func(target string) {
			if err := mygo.Shell.OpenPath(target); err != nil {
				files.LogWarnf("open file in default app failed: path=%s err=%v", target, err)
			}
		}(path)
	}
	w.pluginViewerCtrl.Render(c, pal, surf, onOpenExternal)
}
