package app

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"block/internal/editor"
	"block/internal/modals"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// webBlockHost owns the native web views of one note session. A web block is
// a ```web fence; the editor draws its chrome and asks this host for the page.
// Pages are untrusted: they run in their own ephemeral data store, reach no Go
// method, get no permission, open no window, download nothing, and reach no
// site the user did not ask for.
type webBlockHost struct {
	sess *editor.Session
	ws   *Workspace

	mu     sync.Mutex
	views  map[model.BlockID]*webBlockView
	store  *mygo.Session
	closed bool

	// viewer holds the expanded window of the block being viewed, if any.
	viewer map[model.BlockID]*webBlockViewer

	// favicons are fetched off the note's goroutine and handed back to the
	// editor through OnWebIcon, which reads these under mu.
	nonce      string
	icons      map[model.BlockID]ui.ImageSource
	iconsByURL map[string]ui.ImageSource
	iconTried  map[string]bool
}

type webBlockView struct {
	wv    *mygo.WebView
	page  *mygo.Page
	url   string
	title string
	spec  editor.WebSpec
	// dir is the folder a local page was allowed to read; empty for web pages.
	dir string
	// siteHost is the host the fence points at right now; editing the block
	// moves it, so the bar can keep showing where the page lives.
	siteHost  string
	lastClick time.Time
	// loading is true between a load request and its finish or failure; a
	// watchdog uses it to replace a spinner that would otherwise spin on a
	// page that never answers.
	loading bool
}

// One in-memory session for every web block: the cache is shared so a site is
// fetched once, and it still never touches the disk (cleared when Block quits).
var (
	webBlockStoreOnce sync.Once
	webBlockStoreVal  *mygo.Session
)

func webBlockStore() *mygo.Session {
	webBlockStoreOnce.Do(func() { webBlockStoreVal = mygo.NewEphemeralSession() })
	return webBlockStoreVal
}

var (
	webBlockHostsMu sync.Mutex
	webBlockHosts   = map[*editor.Session]*webBlockHost{}
)

// webBlocksFor returns the web block host of sess, creating it on first use.
func (w *Workspace) webBlocksFor(sess *editor.Session) *webBlockHost {
	webBlockHostsMu.Lock()
	defer webBlockHostsMu.Unlock()
	if h, ok := webBlockHosts[sess]; ok {
		return h
	}
	h := &webBlockHost{
		sess:       sess,
		ws:         w,
		views:      map[model.BlockID]*webBlockView{},
		nonce:      newWebNonce(),
		icons:      map[model.BlockID]ui.ImageSource{},
		iconsByURL: map[string]ui.ImageSource{},
		iconTried:  map[string]bool{},
		viewer:     map[model.BlockID]*webBlockViewer{},
	}
	webBlockHosts[sess] = h
	return h
}

// resetWebBlocks drops every cached view, for a window that went full screen,
// was hidden, or was rebuilt: macOS throws native views away across those
// transitions, and a stale view paints nothing.
func (w *Workspace) resetWebBlocks() {
	webBlockHostsMu.Lock()
	hosts := make([]*webBlockHost, 0, len(webBlockHosts))
	for _, h := range webBlockHosts {
		hosts = append(hosts, h)
	}
	webBlockHostsMu.Unlock()
	for _, h := range hosts {
		h.reset()
	}
}

// reset throws the host's views away and lets the editor ask for new ones.
func (h *webBlockHost) reset() {
	if h == nil {
		return
	}
	h.mu.Lock()
	for _, v := range h.views {
		if v != nil && v.wv != nil && !v.wv.IsDestroyed() {
			v.wv.Destroy()
		}
	}
	h.views = map[model.BlockID]*webBlockView{}
	sess := h.sess
	h.mu.Unlock()
	webLogf("reset web views")
	if sess != nil {
		sess.ForgetWebViews()
	}
}

// releaseWebBlocks destroys every web view of sess's note and forgets it.
func (w *Workspace) releaseWebBlocks(sess *editor.Session) {
	webBlockHostsMu.Lock()
	h := webBlockHosts[sess]
	delete(webBlockHosts, sess)
	webBlockHostsMu.Unlock()
	if h != nil {
		h.close()
	}
}

// installWebBlocks wires a note session to its host.
func (w *Workspace) installWebBlocks(sess *editor.Session) {
	host := w.webBlocksFor(sess)
	sess.OnWebView = host.ensure
	sess.OnWebAction = func(id model.BlockID, action editor.WebAction) {
		host.perform(action, id)
	}
	sess.OnWebViewDrop = host.drop
	sess.OnWebIcon = host.icon
}

// icon returns the favicon already fetched for a block, if any.
func (h *webBlockHost) icon(id model.BlockID) ui.ImageSource {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.icons[id]
}

func newWebNonce() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "block"
	}
	return hex.EncodeToString(b[:])
}

func (h *webBlockHost) ensure(id model.BlockID, spec editor.WebSpec) (ui.NativeWebView, bool) {
	if h == nil {
		return nil, false
	}
	// A local page may only open after the reader allowed this exact file.
	// The gate is enforced here as well as in the card, so no menu command or
	// stale state can start a local page on its own.
	if policy, _ := editor.WebURLPolicyOf(spec.URL); policy == editor.WebURLAskLocal {
		if h.sess == nil || !h.sess.WebBlockApproved(id, spec.URL) {
			return nil, false
		}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, false
	}
	if view, ok := h.views[id]; ok && view != nil && !view.wv.IsDestroyed() {
		if view.spec.URL != spec.URL {
			view.url = spec.URL
			view.spec = spec
			view.dir = ""
			view.siteHost = webURLHost(spec.URL)
			delete(h.icons, id)
			if h.sess != nil {
				h.sess.SetWebIcon(id, nil)
				h.sess.SetWebLocation(id, "")
				h.sess.SetWebLoading(id)
			}
			if policy, path := editor.WebURLPolicyOf(spec.URL); policy == editor.WebURLAskLocal {
				view.dir = filepath.Dir(path)
				_ = view.page.LoadFile(path)
			} else {
				_ = view.page.LoadURL(spec.URL)
			}
		}
		wv := view.wv
		h.mu.Unlock()
		return wv, true
	}

	// The window may not exist yet when the session is built, so resolve it at
	// render time rather than caching it.
	var win *mygo.Window
	if h.ws != nil {
		win = h.ws.Window()
	}
	if win == nil || win.IsDestroyed() {
		h.mu.Unlock()
		webLogf("no window for block %d (win=%p)", id, win)
		return nil, false
	}
	store := webBlockStore()
	h.mu.Unlock()

	wv, err := win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: stagePaletteHex(theme.Ocean().Paper),
		Page: mygo.PageOptions{
			Session:       store,
			Untrusted:     true,
			DevTools:      mygo.DevToolsDisabled,
			PreloadScript: webBlockPreloadScript(h.nonce),
		},
	})
	if err != nil {
		webLogf("NewWebView for block %d failed: %v", id, err)
		h.failed(id, err.Error())
		return nil, false
	}
	page := wv.Page()
	if page == nil {
		webLogf("web view for block %d has no page", id)
		wv.Destroy()
		return nil, false
	}

	// A note page gets nothing it did not ask for: no camera, no microphone,
	// no location, and no certificate exception. Denying here is also what
	// keeps the system permission prompt from ever appearing for a note.
	page.SetCertificateErrorHandler(func(mygo.CertificateError) bool { return false })
	page.SetPermissionHandler(func(req mygo.PermissionRequest) bool { return false })

	// A page may stay on its own site; another site only loads inside the block
	// when the fence allows it, and even then a link the reader did not click
	// is handed to the browser rather than quietly replacing the note's page.
	siteHost := webURLHost(spec.URL)
	v := &webBlockView{
		wv: wv, page: page, url: spec.URL, spec: spec,
		siteHost: siteHost,
	}
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e == nil {
			return
		}
		if editor.WebURLSupported(e.URL) {
			if webLinkAllowed(e.URL) {
				if h.sess != nil {
					h.sess.SetWebLoading(id)
				}
				return
			}
			e.PreventDefault()
			openWebBlockExternally(e.URL)
			return
		}
		// A confirmed local page may move inside its own folder, and no
		// further: it cannot wander into another part of the disk.
		if webLocalAllowed(h.localDir(id), e.URL) {
			if h.sess != nil {
				h.sess.SetWebLoading(id)
			}
			return
		}
		e.PreventDefault()
		openWebBlockExternally(e.URL)
	})
	// target="_blank" and window.open do not get a second in-block page: a
	// note card has one page. When the reader clicked the link, the address it
	// names replaces that page; a popup nobody asked for, and anything a card
	// cannot show, goes to the browser instead.
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		target := strings.TrimSpace(req.URL)
		if target == "" {
			return nil
		}
		if webWindowStaysInBlock(target, h.localDir(id)) {
			v.lastClick = time.Now()
			if h.sess != nil {
				h.sess.SetWebLoading(id)
			}
			_ = page.LoadURL(target)
			return nil
		}
		openWebBlockExternally(target)
		return nil
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		if err == nil {
			return
		}
		// A cancelled load is not a failure: the reader navigated away, or the
		// view was torn down on purpose.
		if err.Code == -999 {
			return
		}
		webLogf("web block %d failed: %v", id, err)
		h.failed(id, webLoadMessage(err))
	})
	// The page cannot call back into Go, so it reports "the wheel kept going
	// past my last pixel" by changing its title; hand that to the note.
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		if e == nil {
			return
		}
		if rest, ok := strings.CutPrefix(e.Title, "bwc"+h.nonce+":"); ok {
			_ = rest
			v.lastClick = time.Now()
			return
		}
		rest := strings.TrimPrefix(e.Title, "bws"+h.nonce+":")
		if rest != e.Title {
			if dy, ok := webScrollDelta(rest); ok && h.sess.AddWebScroll(dy) {
				h.invalidate()
			}
			return
		}
		v.title = e.Title
		if h.sess != nil {
			h.sess.SetWebTitle(id, e.Title)
		}
	})
	// The page can move on its own (a search result, a redirect, a link the
	// reader clicked): keep the block's idea of "where we are" in step, and
	// drop the old site's icon so the bar never shows the wrong one.
	page.OnDidNavigate(func(url string) {
		target := strings.TrimSpace(url)
		if target == "" {
			return
		}
		oldHost, newHost := webURLHost(v.url), webURLHost(target)
		v.url = target
		if newHost != "" {
			v.siteHost = newHost
		}
		if h.sess != nil {
			h.sess.SetWebLocation(id, target)
			h.sess.SetWebHistory(id, page.CanGoBack(), page.CanGoForward())
		}
		if !sameSite(newHost, oldHost) {
			h.mu.Lock()
			delete(h.icons, id)
			h.mu.Unlock()
			if h.sess != nil {
				h.sess.SetWebIcon(id, nil)
			}
			h.invalidate()
		}
	})
	page.OnDidFinishLoad(func() {
		webLogf("did finish load %d url=%s", id, v.url)
		h.mu.Lock()
		v.loading = false
		h.mu.Unlock()
		if h.sess != nil {
			h.sess.SetWebReady(id, v.title, page.CanGoBack(), page.CanGoForward())
		}
		// Local pages have no favicon endpoint; fetch only for the web.
		if editor.WebURLSupported(v.url) {
			go h.fetchIcon(id, v.url)
		}
		h.invalidate()
	})

	policy, localPath := editor.WebURLPolicyOf(spec.URL)
	webLogf("create web view %d url=%s (policy=%d)", id, spec.URL, policy)
	if h.sess != nil {
		h.sess.SetWebLoading(id)
	}
	v.loading = true
	loadErr := error(nil)
	dir := ""
	if policy == editor.WebURLAskLocal {
		dir = filepath.Dir(localPath)
		v.dir = dir
		loadErr = page.LoadFile(localPath)
	} else {
		loadErr = page.LoadURL(spec.URL)
	}
	if loadErr != nil {
		webLogf("load %s failed: %v", spec.URL, loadErr)
		wv.Destroy()
		h.failed(id, theme.Tr("网页没有载入。检查地址，或者换一个浏览器打开。",
			"The page didn’t load. Check the address, or open it in a browser."))
		return nil, false
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		wv.Destroy()
		return nil, false
	}
	h.views[id] = v
	h.mu.Unlock()
	h.watchLoad(id, v)
	return wv, true
}

// webBlockLoadTimeout is when a page that never answers stops looking like it
// is about to. HIG "Web views": replace the spinner with an error state; never
// leave it spinning forever.
const webBlockLoadTimeout = 20 * time.Second

func (h *webBlockHost) watchLoad(id model.BlockID, v *webBlockView) {
	time.AfterFunc(webBlockLoadTimeout, func() {
		h.mu.Lock()
		stalled := h.views[id] == v && v.loading && !h.closed
		if stalled {
			v.loading = false
		}
		h.mu.Unlock()
		if !stalled {
			return
		}
		h.failed(id, theme.Tr("这个网页加载超时了。可以再试一次，或者在浏览器中打开。",
			"This page is taking too long. Try again, or open it in a browser."))
	})
}

// failed reports a load failure to the card and drops any half-made view.
func (h *webBlockHost) failed(id model.BlockID, message string) {
	if h == nil {
		return
	}
	if h.sess != nil {
		h.sess.SetWebFailed(id, message)
	}
	h.invalidate()
}

// webLoadMessage turns a WebKit failure into a sentence a reader can act on;
// the numeric code stays in the log, never in the card.
func webLoadMessage(err *mygo.LoadError) string {
	if err == nil {
		return ""
	}
	desc := strings.ToLower(err.Description)
	switch {
	case err.Code == -1009 || strings.Contains(desc, "offline") || strings.Contains(desc, "internet connection"):
		return theme.Tr("网络连接断开了。连上网络后再试。",
			"The internet connection seems to be offline. Reconnect and try again.")
	case err.Code == -1003 || strings.Contains(desc, "host") && strings.Contains(desc, "find"):
		return theme.Tr("找不到这个网站。检查地址的拼写。",
			"That site can’t be found. Check the address for typos.")
	case err.Code == -1200 || err.Code == -1201 || err.Code == -1202 || strings.Contains(desc, "certificate") || strings.Contains(desc, "ssl"):
		return theme.Tr("这个网站的安全证书有问题，Block 不会绕过它。",
			"This site’s security certificate has a problem, and Block won’t bypass it.")
	case err.Code == -1004 || strings.Contains(desc, "connect"):
		return theme.Tr("连不上这个网站。它可能暂时不可用。",
			"Can’t connect to that site. It may be temporarily unavailable.")
	}
	return theme.Tr("网页没有载入。可以再试一次，或者在浏览器中打开。",
		"The page didn’t load. Try again, or open it in a browser.")
}

// localDir returns the folder a block's local page may read, if any.
func (h *webBlockHost) localDir(id model.BlockID) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if view := h.views[id]; view != nil {
		return view.dir
	}
	return ""
}

func (h *webBlockHost) perform(action editor.WebAction, id model.BlockID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	view := h.views[id]
	h.mu.Unlock()
	if view == nil || view.wv.IsDestroyed() {
		return
	}
	switch action {
	case editor.WebActionBack:
		view.page.GoBack()
	case editor.WebActionForward:
		view.page.GoForward()
	case editor.WebActionReload:
		h.mu.Lock()
		view.loading = true
		h.mu.Unlock()
		if h.sess != nil {
			h.sess.SetWebLoading(id)
		}
		view.page.Reload()
		h.watchLoad(id, view)
	case editor.WebActionStop:
		view.page.Stop()
		h.mu.Lock()
		view.loading = false
		h.mu.Unlock()
		if h.sess != nil {
			h.sess.SetWebReady(id, view.title, view.page.CanGoBack(), view.page.CanGoForward())
		}
	case editor.WebActionExternal:
		openWebBlockExternally(view.url)
	}
}

// drop destroys the view of a block that left the document.
func (h *webBlockHost) drop(id model.BlockID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	view := h.views[id]
	delete(h.views, id)
	h.mu.Unlock()
	if view != nil && view.wv != nil && !view.wv.IsDestroyed() {
		view.wv.Destroy()
	}
}

func (h *webBlockHost) close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.closed = true
	views := h.views
	viewers := h.viewer
	h.views = map[model.BlockID]*webBlockView{}
	h.viewer = map[model.BlockID]*webBlockViewer{}
	h.mu.Unlock()
	for _, view := range views {
		if view != nil && view.wv != nil && !view.wv.IsDestroyed() {
			view.wv.Destroy()
		}
	}
	for _, v := range viewers {
		if v != nil && v.win != nil && !v.closed {
			v.win.Close()
		}
	}
}

// webLogf reports web block lifecycle when BLOCK_WEB_LOG is set. It is quiet
// by default so normal runs write nothing to stderr.
func webLogf(format string, args ...any) {
	if os.Getenv("BLOCK_WEB_LOG") == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "[webblock] "+format+"\n", args...)
}

// openWebBlockExternally hands a URL to the system's default browser.
func openWebBlockExternally(raw string) {
	target := strings.TrimSpace(raw)
	if target == "" || blockui.IsProbeEnabled() {
		return
	}
	_ = mygo.Shell.OpenExternal(target)
}

// webBlockPreloadScript runs at document start in a web block's page. The page
// has no bridge to Go, so when the wheel keeps going after the page has reached
// its top or bottom, it writes the leftover distance into the title — Block
// already watches titles — and the note keeps scrolling from there.
func webBlockPreloadScript(nonce string) string {
	return `(function () {
  try {
    var N = "` + nonce + `";
    var pending = 0, scheduled = false;
    function top() {
      var el = document.scrollingElement || document.documentElement;
      return Math.max(window.scrollY || 0, el ? el.scrollTop : 0);
    }
    function atTop() { return top() <= 0.5; }
    function atBottom() {
      var el = document.scrollingElement || document.documentElement;
      var h = Math.max(el ? el.scrollHeight : 0, document.body ? document.body.scrollHeight : 0);
      var vh = window.innerHeight || (el ? el.clientHeight : 0) || 0;
      return top() + vh >= h - 1.5;
    }
    window.addEventListener("wheel", function (e) {
      if (e.ctrlKey || e.metaKey) return;
      var dy = e.deltaY || 0;
      if (!dy) return;
      if (dy < 0 ? !atTop() : !atBottom()) return;
      pending += dy;
      if (scheduled) return;
      scheduled = true;
      requestAnimationFrame(function () {
        scheduled = false;
        var v = Math.round(pending);
        pending = 0;
        if (!v) return;
        document.title = "bws" + N + ":" + v + ":" + Date.now();
      });
    }, { capture: true, passive: true });
    // A click is the reader's own intent; report it so a link to another site
    // stays in the block instead of being mistaken for a page-driven jump.
    window.addEventListener("pointerdown", function () {
      document.title = "bwc" + N + ":" + Date.now();
    }, { capture: true, passive: true });
  } catch (err) {}
})();`
}

// webScrollDelta reads "<delta>:<stamp>" from a title the page posted.
func webScrollDelta(rest string) (float32, bool) {
	head, _, ok := strings.Cut(rest, ":")
	if !ok {
		return 0, false
	}
	v, err := strconv.Atoi(head)
	if err != nil || v == 0 {
		return 0, false
	}
	return float32(v), true
}

func (h *webBlockHost) invalidate() {
	if h == nil || h.ws == nil {
		return
	}
	if win := h.ws.Window(); win != nil {
		win.Invalidate()
	}
}

// fetchIcon looks for the site's own icon and hands it to the block. It runs on
// its own goroutine; the editor reads the result on the render goroutine.
func (h *webBlockHost) fetchIcon(id model.BlockID, raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return
	}
	origin := u.Scheme + "://" + u.Host

	// One fetch per origin for the whole app: opening the same site in another
	// note reuses the icon instead of hitting the network again.
	faviconCacheMu.Lock()
	if entry, ok := faviconCache[origin]; ok && entry.done {
		src := entry.src
		faviconCacheMu.Unlock()
		h.publishIcon(id, src)
		return
	}
	faviconCacheMu.Unlock()

	h.mu.Lock()
	if src, ok := h.iconsByURL[origin]; ok {
		h.mu.Unlock()
		h.publishIcon(id, src)
		return
	}
	if h.iconTried[origin] || h.closed {
		h.mu.Unlock()
		return
	}
	h.iconTried[origin] = true
	h.mu.Unlock()

	src := fetchFavicon(origin)

	faviconCacheMu.Lock()
	faviconCache[origin] = faviconEntry{src: src, done: true}
	faviconCacheMu.Unlock()

	h.mu.Lock()
	h.iconsByURL[origin] = src
	h.mu.Unlock()
	h.publishIcon(id, src)
	h.invalidate()
}

var webBlockHTTP = &http.Client{Timeout: 4 * time.Second}

// fetchFavicon looks for the icon the page itself declares, then for the
// conventional /favicon.ico, and decodes whatever comes back, including the
// PNG and 32-bit bitmap flavours of ICO that most sites ship.
func fetchFavicon(origin string) ui.ImageSource {
	if href := declaredIconURL(origin); href != "" {
		if src := decodeIconURL(href); src != nil {
			return src
		}
	}
	return decodeIconURL(origin + "/favicon.ico")
}

// declaredIconURL reads the page's <link rel="icon"> and returns its absolute
// URL; empty when the page declares none or cannot be read.
func declaredIconURL(origin string) string {
	req, err := http.NewRequest(http.MethodGet, origin+"/", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", webBlockUserAgent)
	resp, err := webBlockHTTP.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return ""
	}
	lower := strings.ToLower(string(head))
	for _, key := range []string{"rel=\"apple-touch-icon\"", "rel=\"shortcut icon\"", "rel=\"icon\""} {
		idx := strings.Index(lower, key)
		if idx < 0 {
			continue
		}
		tagStart := strings.LastIndex(lower[:idx], "<link")
		if tagStart < 0 {
			continue
		}
		tagEnd := strings.Index(lower[tagStart:], ">")
		if tagEnd < 0 {
			continue
		}
		tag := string(head[tagStart : tagStart+tagEnd])
		if href := htmlAttr(tag, "href"); href != "" {
			return absoluteIconURL(origin, href)
		}
	}
	return ""
}

// htmlAttr reads a quoted attribute out of a tag, keeping its case.
func htmlAttr(tag, name string) string {
	lower := strings.ToLower(tag)
	idx := strings.Index(lower, name+"=")
	if idx < 0 {
		return ""
	}
	rest := tag[idx+len(name)+1:]
	rest = strings.TrimLeft(rest, "\"' ")
	if rest == "" {
		return ""
	}
	quote := rest[0]
	if quote == '"' || quote == '\'' {
		end := strings.IndexByte(rest[1:], quote)
		if end < 0 {
			return ""
		}
		return rest[1 : 1+end]
	}
	end := strings.IndexAny(rest, " >")
	if end < 0 {
		end = len(rest)
	}
	return strings.Trim(rest[:end], "\"' \t\r\n")
}

func absoluteIconURL(origin, href string) string {
	if strings.HasPrefix(href, "data:") {
		return href
	}
	base, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(href)
	if err != nil {
		return ""
	}
	return base.ResolveReference(ref).String()
}

const webBlockUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Block/1.0"

// decodeIconURL downloads one icon URL and decodes it to an image source.
func decodeIconURL(raw string) ui.ImageSource {
	if strings.HasPrefix(raw, "data:") {
		comma := strings.IndexByte(raw, ',')
		if comma < 0 || !strings.Contains(raw[:comma], "base64") {
			return nil
		}
		data, err := base64.StdEncoding.DecodeString(raw[comma+1:])
		if err != nil {
			return nil
		}
		return decodeIconBytes(data)
	}
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", webBlockUserAgent)
	resp, err := webBlockHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil || len(data) == 0 {
		return nil
	}
	return decodeIconBytes(data)
}

func decodeIconBytes(data []byte) ui.ImageSource {
	if bm, err := ui.DecodeBitmap(data); err == nil {
		return bm
	}
	if svg, err := ui.ParseSVG(data); err == nil && svg != nil {
		return svg
	}
	if img := decodeICO(data); img != nil {
		return ui.NewBitmap(img)
	}
	return nil
}

// decodeICO picks the largest image out of an .ico file and decodes the PNG or
// 32-bit BGRA entries; anything else falls back to the globe.
func decodeICO(data []byte) image.Image {
	if len(data) < 6 || binary.LittleEndian.Uint16(data[0:]) != 0 || binary.LittleEndian.Uint16(data[2:]) != 1 {
		return nil
	}
	count := int(binary.LittleEndian.Uint16(data[4:]))
	if count <= 0 || len(data) < 6+16*count {
		return nil
	}
	bestOffset, bestSize := 0, -1
	for i := 0; i < count; i++ {
		e := data[6+16*i:]
		w := int(e[0])
		if w == 0 {
			w = 256
		}
		h := int(e[1])
		if h == 0 {
			h = 256
		}
		if w*h > bestSize {
			bestSize, bestOffset = w*h, int(binary.LittleEndian.Uint32(e[12:]))
		}
	}
	if bestOffset <= 0 || bestOffset >= len(data) {
		return nil
	}
	chunk := data[bestOffset:]
	if len(chunk) > 8 && bytes.Equal(chunk[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		if img, err := png.Decode(bytes.NewReader(chunk)); err == nil {
			return img
		}
		return nil
	}
	return decodeICOBitmap(chunk)
}

func decodeICOBitmap(d []byte) image.Image {
	if len(d) < 40 {
		return nil
	}
	hdr := int(binary.LittleEndian.Uint32(d[0:]))
	if hdr < 40 || len(d) < hdr {
		return nil
	}
	w := int(int32(binary.LittleEndian.Uint32(d[4:])))
	h := int(int32(binary.LittleEndian.Uint32(d[8:]))) / 2
	bpp := int(binary.LittleEndian.Uint16(d[14:]))
	compression := binary.LittleEndian.Uint32(d[16:])
	if w <= 0 || h <= 0 || w > 256 || h > 256 || bpp != 32 || compression != 0 {
		return nil
	}
	stride := w * 4
	if len(d) < hdr+stride*h {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := d[hdr+(h-1-y)*stride:]
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: row[x*4+2], G: row[x*4+1], B: row[x*4], A: row[x*4+3]})
		}
	}
	return img
}

// stageView returns the block's live view for the expanded stage, without
// creating one: the stage only shows a page that already exists.
func (h *webBlockHost) stageView(id model.BlockID) (*mygo.WebView, editor.WebSpec) {
	h.mu.Lock()
	view := h.views[id]
	h.mu.Unlock()
	if view == nil || view.wv == nil {
		return nil, editor.WebSpec{}
	}
	return view.wv, view.spec
}

// sameSite reports whether two hosts belong to the same site for the purpose
// of staying inside a block; "www." and a port never count as a different site.
func sameSite(a, b string) bool {
	norm := func(h string) string {
		h = strings.ToLower(strings.TrimSpace(h))
		if i := strings.IndexByte(h, ':'); i >= 0 {
			h = h[:i]
		}
		return strings.TrimPrefix(h, "www.")
	}
	a, b = norm(a), norm(b)
	return a != "" && a == b
}

// webURLHost is the lower-case host a URL points at, or "" when there is none.
func webURLHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// webBlockResultFromSpec turns an existing fence into the dialog's starting
// values, so editing a block looks exactly like creating one.
func webBlockResultFromSpec(spec editor.WebSpec) modals.WebBlockResult {
	res := modals.WebBlockResult{
		Name:   spec.Name,
		Height: spec.Height,
	}
	u, err := url.Parse(strings.TrimSpace(spec.URL))
	if err != nil {
		res.Kind = modals.WebBlockInternet
		res.URL = spec.URL
		return res
	}
	switch strings.ToLower(u.Scheme) {
	case "file":
		res.Kind = modals.WebBlockLocalFile
		res.Path = filepath.FromSlash(u.Path)
		if p, err := url.PathUnescape(u.Path); err == nil {
			res.Path = filepath.FromSlash(p)
		}
		res.URL = spec.URL
	case "http", "https":
		if isLocalHost(u.Host) {
			res.Kind = modals.WebBlockLocalSite
			res.Host = u.Host
		} else {
			res.Kind = modals.WebBlockInternet
		}
		res.URL = spec.URL
	default:
		res.Kind = modals.WebBlockInternet
		res.URL = spec.URL
	}
	return res
}

// isLocalHost reports whether a host points at this machine.
func isLocalHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// webLinkAllowed is the link rule shared by the note's card and the expanded
// window: the fence's own site loads in place, another site only when the fence
// allows it or the reader clicked it. Keeping one function means the two views
// cannot drift apart.
func webLinkAllowed(target string) bool {
	return editor.WebURLSupported(target)
}

// webLocalAllowed keeps a confirmed local page inside the folder the reader
// confirmed, never anywhere else on disk.
func webLocalAllowed(localDir, target string) bool {
	if localDir == "" {
		return false
	}
	policy, path := editor.WebURLPolicyOf(target)
	return policy == editor.WebURLAskLocal && filepath.Dir(path) == localDir
}

// webWindowStaysInBlock decides what a target="_blank" or window.open request
// does: the page itself, or the reader's browser.
func webWindowStaysInBlock(target, localDir string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	return webLinkAllowed(target) || webLocalAllowed(localDir, target)
}

// publishIcon hands a resolved icon to both caches: the host's own (read by the
// stage) and the note's (read by the block's bar, on the render thread).
func (h *webBlockHost) publishIcon(id model.BlockID, src ui.ImageSource) {
	h.mu.Lock()
	if src != nil && !h.closed {
		h.icons[id] = src
	} else {
		delete(h.icons, id)
	}
	sess := h.sess
	h.mu.Unlock()
	if sess != nil {
		sess.SetWebIcon(id, src)
	}
	h.invalidate()
}

// clickedRecently reports whether the reader interacted with the page a moment
// ago; some engines do not mark a click's navigation as user initiated, and the
// block should still follow it.
func (v *webBlockView) clickedRecently() bool {
	return v != nil && !v.lastClick.IsZero() && time.Since(v.lastClick) < 2*time.Second
}

type faviconEntry struct {
	src  ui.ImageSource
	done bool
}

// faviconCache keeps one icon per origin for the whole app, so the same site
// opened from several notes is fetched once.
var (
	faviconCacheMu sync.Mutex
	faviconCache   = map[string]faviconEntry{}
)
