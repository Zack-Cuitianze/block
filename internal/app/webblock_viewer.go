package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"block/internal/editor"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// A web block expands into a window of its own, not into the note's window.
// That is the shape the system already gives a web page: a title bar, the
// reader's own window controls, and one page. Taking the note's window away
// would hide the note and turn Escape into a trap (HIG "Going full screen",
// "Web views").
type webBlockViewer struct {
	host *webBlockHost
	id   model.BlockID
	spec editor.WebSpec

	win       *mygo.Window
	wv        *mygo.WebView
	page      *mygo.Page
	url       string
	title     string
	siteHost  string
	lastClick time.Time
	// dir is the folder a local page may read; empty for web pages.
	dir     string
	loading bool
	failed  string
	closed  bool

	mu      sync.Mutex
	loadSeq int
}

// beginLoad marks the page as loading and returns a ticket the stall watchdog
// checks: a later load (or a finish) invalidates the older timer.
func (v *webBlockViewer) beginLoad() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.loadSeq++
	v.loading = true
	v.failed = ""
	return v.loadSeq
}

func (v *webBlockViewer) finishLoad() {
	v.mu.Lock()
	v.loading = false
	v.failed = ""
	v.mu.Unlock()
}

func (v *webBlockViewer) failLoad(message string) {
	v.mu.Lock()
	v.loading = false
	v.failed = message
	v.mu.Unlock()
}

// loadState is what render may ask for without touching the fields the
// watchdog goroutine owns.
func (v *webBlockViewer) loadState() (bool, string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.loading, v.failed
}

// watchLoad marks the viewer as loading and restarts its stall watchdog. The
// expanded window must fail the same way the card does when a page never
// answers.
func (v *webBlockViewer) watchLoad() {
	ticket := v.beginLoad()
	if v.win != nil && !v.win.IsDestroyed() {
		v.win.Invalidate()
	}
	time.AfterFunc(webBlockLoadTimeout, func() {
		if v.stall(ticket) && v.win != nil && !v.win.IsDestroyed() {
			v.win.Invalidate()
		}
	})
}

// allows is the card's rule, applied to the expanded window.
func (v *webBlockViewer) allows(target string) bool {
	return webLinkAllowed(target)
}

func (v *webBlockViewer) clickedRecently() bool {
	return !v.lastClick.IsZero() && time.Since(v.lastClick) < 2*time.Second
}

func (v *webBlockViewer) stall(ticket int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if ticket != v.loadSeq || !v.loading {
		return false
	}
	v.loading = false
	v.failed = theme.Tr("这个网页加载超时了。可以再试一次，或者在浏览器中打开。",
		"This page is taking too long. Try again, or open it in a browser.")
	return true
}

// openViewer expands a block into its own window, or brings the open window
// back to the front. The note keeps the block itself alive behind it, muted,
// so returning does not reload the page.
func (h *webBlockHost) openViewer(id model.BlockID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if v := h.viewer[id]; v != nil && v.win != nil && !v.closed {
		win := v.win
		h.mu.Unlock()
		win.Show()
		win.Focus()
		return
	}
	h.mu.Unlock()

	spec, ok := h.sess.WebBlockSpecFor(id)
	if !ok {
		webLogf("viewer: no spec for block %d", id)
		return
	}
	webLogf("viewer: opening block %d url=%s", id, spec.URL)
	title := editor.WebBlockTitleText(spec, "", spec.URL)
	v := &webBlockViewer{host: h, id: id, spec: spec, url: spec.URL, title: title}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           title,
		Width:           980,
		Height:          720,
		MinWidth:        520,
		MinHeight:       360,
		BackgroundColor: stagePaletteHex(theme.Ocean().Paper),
		Content:         ui.View(v.render),
		Page:            mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
	})
	v.win = win
	win.OnClosed(func() { h.viewerClosed(id, v) })
	win.Show()
	win.Focus()
	webLogf("viewer: shown block %d", id)

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		win.Close()
		return
	}
	h.viewer[id] = v
	// The note's copy of the page pauses while the expanded one is in front:
	// two copies of the same video would both keep playing.
	if view := h.views[id]; view != nil && view.page != nil {
		view.page.SetAudioMuted(true)
	}
	h.mu.Unlock()

	if err := v.createWebView(); err != nil {
		v.failLoad(theme.Tr("这个网页打不开。", "This page can’t be opened."))
		webLogf("viewer web view for block %d failed: %v", id, err)
		win.Invalidate()
	}
}

func (v *webBlockViewer) createWebView() error {
	win := v.win
	wv, err := win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: stagePaletteHex(theme.Ocean().Paper),
		Page: mygo.PageOptions{
			Session:   webBlockStore(),
			Untrusted: true,
			DevTools:  mygo.DevToolsDisabled,
		},
	})
	if err != nil {
		return err
	}
	page := wv.Page()
	if page == nil {
		wv.Destroy()
		return fmt.Errorf("web view has no page")
	}
	v.wv = wv
	v.page = page

	page.SetCertificateErrorHandler(func(mygo.CertificateError) bool { return false })
	page.SetPermissionHandler(func(req mygo.PermissionRequest) bool { return false })

	v.siteHost = webURLHost(v.url)
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e == nil {
			return
		}
		if editor.WebURLSupported(e.URL) {
			if v.allows(e.URL) {
				v.watchLoad()
				return
			}
			e.PreventDefault()
			openWebBlockExternally(e.URL)
			return
		}
		if webLocalAllowed(v.dir, e.URL) {
			v.watchLoad()
			return
		}
		e.PreventDefault()
		openWebBlockExternally(e.URL)
	})
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		target := strings.TrimSpace(req.URL)
		if target == "" {
			return nil
		}
		if webWindowStaysInBlock(target, v.dir) {
			v.lastClick = time.Now()
			v.watchLoad()
			_ = page.LoadURL(target)
			return nil
		}
		openWebBlockExternally(target)
		return nil
	})
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		if e == nil {
			return
		}
		// The expanded page does not need the note's scroll hand-off; its own
		// window scrolls with the trackpad like any other window.
		if rest, ok := strings.CutPrefix(e.Title, "bws"+v.host.nonce+":"); ok {
			_ = rest
			return
		}
		if rest, ok := strings.CutPrefix(e.Title, "bwc"+v.host.nonce+":"); ok {
			_ = rest
			v.lastClick = time.Now()
			return
		}
		v.title = e.Title
		if v.win != nil && !v.win.IsDestroyed() {
			v.win.SetTitle(v.heading())
		}
	})
	page.OnDidNavigate(func(url string) {
		target := strings.TrimSpace(url)
		if target == "" {
			return
		}
		v.url = target
		if site := webURLHost(target); site != "" {
			v.siteHost = site
		}
		v.win.Invalidate()
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		if err == nil || err.Code == -999 {
			return
		}
		v.failLoad(webLoadMessage(err))
		v.win.Invalidate()
	})
	page.OnDidFinishLoad(func() {
		v.finishLoad()
		if v.win != nil {
			v.win.SetTitle(v.heading())
		}
		v.win.Invalidate()
	})

	policy, localPath := editor.WebURLPolicyOf(v.spec.URL)
	v.watchLoad()
	var loadErr error
	if policy == editor.WebURLAskLocal {
		v.dir = filepath.Dir(localPath)
		loadErr = page.LoadFile(localPath)
	} else {
		loadErr = page.LoadURL(v.spec.URL)
	}
	if loadErr != nil {
		return loadErr
	}
	if v.win != nil {
		v.win.Invalidate()
	}
	return nil
}

// heading is the name the window shows: the reader's label for the block, or
// the page's own title once it has one. The address stays in the row beside it.
func (v *webBlockViewer) heading() string {
	if name := strings.TrimSpace(v.spec.Name); name != "" {
		return name
	}
	if title := strings.TrimSpace(v.title); title != "" {
		return title
	}
	return editor.WebBlockTitleText(v.spec, "", v.url)
}

// render draws the window: one action row and the page. The row follows the
// same rules as the card's bar — no address field, no tabs — plus the history
// a full page legitimately needs.
func (v *webBlockViewer) render(c *ui.Context) {
	pal := theme.Ocean()
	loading, failed := v.loadState()
	col := ui.Column(c.Key("web-viewer")).Fill().FillWidth()
	col.Children(func() {
		row := ui.Row(c.Key("web-viewer-bar")).FillWidth().Height(36).Shrink(0).
			PaddingX(theme.Space12).AlignItems(ui.Center).Gap(theme.Space8).
			Background(pal.Sidebar)
		row.Children(func() {
			back := appUi.IconButton(c, icons.ArrowLeft, appUi.IconButtonOptions{
				ID: "web-viewer-back", Label: theme.Tr("后退", "Back"),
				Size: 24, IconSize: theme.IconChrome,
				Disabled: v.page == nil || !v.page.CanGoBack(),
			})
			if back.Clicked() && v.page != nil {
				v.page.GoBack()
			}
			forward := appUi.IconButton(c, icons.ArrowRight, appUi.IconButtonOptions{
				ID: "web-viewer-forward", Label: theme.Tr("前进", "Forward"),
				Size: 24, IconSize: theme.IconChrome,
				Disabled: v.page == nil || !v.page.CanGoForward(),
			})
			if forward.Clicked() && v.page != nil {
				v.page.GoForward()
			}
			label := theme.Tr("重新载入", "Reload page")
			if loading {
				label = theme.Tr("停止加载", "Stop loading")
			}
			reload := appUi.IconButton(c, icons.Refresh, appUi.IconButtonOptions{
				ID: "web-viewer-reload", Label: label,
				Size: 24, IconSize: theme.IconChrome, Loading: loading,
				Disabled: v.page == nil,
			})
			if reload.Clicked() && v.page != nil {
				if loading {
					v.page.Stop()
					v.finishLoad()
				} else {
					ticket := v.beginLoad()
					time.AfterFunc(webBlockLoadTimeout, func() {
						if v.stall(ticket) && v.win != nil && !v.win.IsDestroyed() {
							v.win.Invalidate()
						}
					})
					v.page.Reload()
				}
			}
			external := appUi.IconButton(c, icons.LinkOpen, appUi.IconButtonOptions{
				ID: "web-viewer-external", Label: theme.Tr("在浏览器中打开", "Open in browser"),
				Size: 24, IconSize: theme.IconChrome,
				Disabled: !editor.WebURLSupported(v.spec.URL),
			})
			if external.Clicked() {
				url := v.url
				if url == "" {
					url = v.spec.URL
				}
				openWebBlockExternally(url)
			}
			ui.Box(c).Width(theme.Space8)
			title := v.heading()
			if title == "" {
				title = editor.WebBlockTitleText(v.spec, "", v.url)
			}
			titleBox := ui.Column(c.Key("web-viewer-title")).Grow(1).Shrink(1).Height(theme.LineMeta)
			titleBox.Children(func() {
				ui.Text(c, title).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).
					TextColor(pal.Text).SingleLine().Ellipsis("…")
			})
			if host := webURLHost(v.url); host != "" && host != title {
				ui.Text(c, host).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).
					SingleLine().Ellipsis("…").MaxWidth(220)
			}
		})

		body := ui.Box(c.Key("web-viewer-body")).FillWidth().Grow(1).Shrink(1).Background(pal.Paper)
		body.Children(func() {
			switch {
			case failed != "":
				col := ui.Column(c.Key("web-viewer-failed")).Fill().Center().Gap(theme.Space8)
				col.Children(func() {
					ui.Text(c, failed).FontSize(theme.FontMeta).TextColor(pal.TextSecondary).Center().MaxWidth(420)
					if btn := appUi.ActionButton(c, "web-viewer-try", theme.Tr("重试", "Try Again"), nil, appUi.ButtonPrimary, v.page == nil); btn.Clicked() && v.page != nil {
						ticket := v.beginLoad()
						time.AfterFunc(webBlockLoadTimeout, func() {
							if v.stall(ticket) && v.win != nil && !v.win.IsDestroyed() {
								v.win.Invalidate()
							}
						})
						v.page.Reload()
					}
				})
			case v.wv == nil:
				col := ui.Column(c.Key("web-viewer-loading")).Fill().Center()
				col.Children(func() {
					ui.Spinner(c).FontSize(theme.IconChrome).TextColor(pal.Accent)
				})
			default:
				ui.WebView(c.Key("web-viewer-page"), v.wv).Fill()
			}
		})
	})
}

// viewerClosed tears the expanded page down. The note's copy stays where it
// was, so closing the window returns to the same scroll position, not a reload.
func (h *webBlockHost) viewerClosed(id model.BlockID, v *webBlockViewer) {
	if h == nil || v == nil || v.closed {
		return
	}
	v.closed = true
	h.mu.Lock()
	if h.viewer[id] == v {
		delete(h.viewer, id)
	}
	if view := h.views[id]; view != nil && view.page != nil {
		view.page.SetAudioMuted(false)
	}
	h.mu.Unlock()
	if v.page != nil && v.wv != nil && !v.wv.IsDestroyed() {
		v.wv.Destroy()
	}
}

func (h *webBlockHost) closeViewer(id model.BlockID) {
	h.mu.Lock()
	v := h.viewer[id]
	h.mu.Unlock()
	if v != nil && v.win != nil && !v.closed {
		v.win.Close()
	}
}
