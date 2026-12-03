package app

import (
	"path/filepath"
	"runtime"
	"time"

	"block/internal/editor"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// webBlockStageBarCentre is where the window buttons sit in the stage window:
// TrafficLightPosition puts their top edge at 12, so their middle is at 18,
// and the band is the app's own titlebar height so the row lands on it.
const (
	webBlockStageLead float32 = 84
)

// webBlockStage is one web block opened in a window of its own, so a page laid
// out for a desktop viewport gets a desktop viewport, with the app's own
// window buttons where every other window leaves them.
type webBlockStage struct {
	ws   *Workspace
	sess *editor.Session
	id   model.BlockID
	spec editor.WebSpec

	win  *mygo.Window
	view *mygo.WebView
	url  string

	// canBack reports whether the page has somewhere to go back to, so the
	// arrow can stand for the page's history rather than for closing.
	canBack bool

	// closeCount counts close requests, which the headless tester can watch.
	closeCount int
}

// openWebBlockStage shows the block in its own window.
func (w *Workspace) openWebBlockStage(sess *editor.Session, id model.BlockID) {
	if sess == nil {
		return
	}
	_, spec := w.webBlocksFor(sess).stageView(id)
	if spec.URL == "" {
		if fromFence, ok := sess.WebBlockSpecFor(id); ok {
			spec = fromFence
		}
	}
	if spec.URL == "" {
		return
	}
	// macOS keeps a window made inside a full screen space inside that
	// space, where a fresh page never paints. Leave full screen first and
	// open the stage once the space has settled.
	if main := w.Window(); main != nil && !main.IsDestroyed() && main.IsFullScreen() {
		w.stagePendingSess, w.stagePendingID, w.stagePendingAt = sess, id, time.Now()
		main.SetFullScreen(false)
		w.RequestRedraw()
		return
	}
	w.CloseWebBlockStage()
	st := &webBlockStage{ws: w, sess: sess, id: id, spec: spec, url: spec.URL}
	w.webStage = st
	create := func() { st.create() }
	if mygo.App.IsReady() {
		create()
	} else {
		mygo.App.WhenReady(create)
	}
}

// flushPendingWebStage opens a stage that had to wait for full screen to end.
func (w *Workspace) flushPendingWebStage() {
	sess, id := w.stagePendingSess, w.stagePendingID
	if sess == nil || id == 0 {
		return
	}
	if time.Since(w.stagePendingAt) < 300*time.Millisecond {
		return
	}
	if main := w.Window(); main != nil && !main.IsDestroyed() && main.IsFullScreen() {
		return
	}
	w.stagePendingSess, w.stagePendingID = nil, 0
	w.openWebBlockStage(sess, id)
}

// CloseWebBlockStage closes the expanded window, if any.
func (w *Workspace) CloseWebBlockStage() {
	st := w.webStage
	if st == nil {
		return
	}
	w.webStage = nil
	if st.win != nil && !st.win.IsDestroyed() {
		st.win.Close()
	}
}

// WebBlockStageOpen reports whether a block is open in its own window.
func (w *Workspace) WebBlockStageOpen() bool { return w.webStage != nil }

func (s *webBlockStage) create() {
	if s.ws.webStage != s {
		return
	}
	title := s.spec.Name
	if title == "" {
		title, _ = editor.SplitWebHostPath(s.spec.URL)
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:                title,
		Width:                1180,
		Height:               820,
		MinWidth:             720,
		MinHeight:            520,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 20, Y: 13},
		BackgroundColor:      stagePaletteHex(theme.Ocean().Paper),
		Content:              ui.View(s.render),
		Page:                 mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
	})
	win.OnClosed(func() {
		if s.ws.webStage == s {
			s.ws.webStage = nil
		}
		if s.view != nil {
			if !s.view.IsDestroyed() {
				s.view.Destroy()
			}
			s.view = nil
		}
		s.ws.RequestRedraw()
	})
	s.win = win
	win.Show()
	win.Invalidate()
}

// ensureView makes the stage's own page the first time the window paints, so
// the page is part of the tree from the frame that shows it.
func (s *webBlockStage) ensureView() {
	if s.view != nil || s.win == nil || s.win.IsDestroyed() {
		return
	}
	view, err := s.win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: stagePaletteHex(theme.Ocean().Paper),
		Page: mygo.PageOptions{
			Session:   webBlockStore(),
			Untrusted: true,
			DevTools:  mygo.DevToolsDisabled,
		},
	})
	if err != nil || view == nil {
		return
	}
	s.view = view
	s.load()
	if page := view.Page(); page != nil {
		page.OnDidNavigate(func(string) { s.trackHistory(page) })
		page.OnDidFinishLoad(func() {
			s.trackHistory(page)
			s.invalidate()
		})
		s.trackHistory(page)
	}
}

// trackHistory refreshes the back arrow's state and repaints the bar.
func (s *webBlockStage) trackHistory(page *mygo.Page) {
	canBack := page != nil && page.CanGoBack()
	if canBack == s.canBack {
		return
	}
	s.canBack = canBack
	s.invalidate()
}

// invalidate repaints the stage window, if it still exists.
func (s *webBlockStage) invalidate() {
	if s.win != nil && !s.win.IsDestroyed() {
		s.win.Invalidate()
	}
}

// goBack steps the page back through its own history.
func (s *webBlockStage) goBack() {
	if s.view == nil {
		return
	}
	if page := s.view.Page(); page != nil && page.CanGoBack() {
		page.GoBack()
	}
}

// load points the stage's own page at the block's address.
func (s *webBlockStage) load() {
	if s.view == nil {
		return
	}
	page := s.view.Page()
	if policy, local := editor.WebURLPolicyOf(s.spec.URL); policy == editor.WebURLAskLocal && local != "" {
		if err := page.LoadFile(filepath.FromSlash(local)); err != nil {
			s.url = s.spec.URL
		}
		return
	}
	if err := page.LoadURL(s.spec.URL); err != nil {
		s.url = s.spec.URL
		return
	}
	s.url = s.spec.URL
}

func (s *webBlockStage) close() {
	s.closeCount++
	if s.win != nil && !s.win.IsDestroyed() {
		s.win.Close()
	}
}

func (s *webBlockStage) reload() {
	if s.view == nil || s.view.Page() == nil {
		return
	}
	s.view.Page().Reload()
}

func (s *webBlockStage) render(c *ui.Context) {
	pal := theme.Ocean()
	s.ensureView()
	if c.Shortcut(0, ui.KeyEscape) {
		s.close()
		return
	}
	root := ui.Column(c.Key("web-stage")).Fill().Background(pal.Paper)
	root.Children(func() {
		lead := float32(theme.Space12)
		if runtime.GOOS == "darwin" {
			lead = webBlockStageLead
			if tb := c.TitleBar(); tb.Left > 0 {
				lead = float32(tb.Left) + theme.Space8
			}
		}
		// The band is exactly the titlebar this window reports, so its row is
		// centred on the same line macOS draws the window buttons on.
		barH := TitlebarHeight
		if tb := c.TitleBar(); tb.Height > 0 {
			barH = float32(tb.Height)
		}
		bar := ui.Row(c.Key("web-stage-bar")).FillWidth().Height(barH).Shrink(0).
			AlignItems(ui.Center).Background(pal.Paper).DragWindow()
		blockui.Probe(bar, "web-stage-bar")
		bar.Children(func() {
			// Three cells: equal sides keep the title in the window's centre,
			// and every cell is a drag handle for the whole band.
			sideW := lead + theme.HeightCompact + theme.Space24
			left := ui.Row(c).Width(sideW).Shrink(0).FillHeight().
				AlignItems(ui.Center).Justify(ui.Start).Padding(0, 0, 0, lead).DragWindow()
			left.Children(func() {
				// The arrow walks the page's history; closing is the cross's job.
				back := blockui.IconButton(c, icons.ArrowLeft, blockui.IconButtonOptions{
					ID:          "web-stage-back",
					Label:       theme.Tr("后退", "Back"),
					Size:        theme.HeightCompact,
					IconSize:    theme.IconRow,
					ChromeHover: true,
				})
				if !s.canBack {
					back.Opacity(theme.DisabledOpacity).Cursor(ui.CursorDefault)
				}
				if back.Clicked() && s.canBack {
					s.goBack()
				}
			})
			title := s.spec.Name
			hostLabel := ""
			if title == "" {
				title, hostLabel = editor.SplitWebHostPath(s.url)
				hostLabel = ""
			} else {
				_, hostLabel = editor.SplitWebHostPath(s.url)
			}
			mid := ui.Row(c).Grow(1).FillHeight().AlignItems(ui.Center).Justify(ui.Center).
				Gap(theme.Space8).DragWindow()
			mid.Children(func() {
				blockui.Probe(ui.Text(c, title).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
					FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().Ellipsis("…"),
					"web-stage-title")
				if hostLabel != "" {
					ui.Text(c, hostLabel).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
						TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
				}
			})
			right := ui.Row(c).Width(sideW).Shrink(0).FillHeight().AlignItems(ui.Center).
				Justify(ui.End).Gap(theme.Space6).Padding(0, theme.Space8, 0, 0).DragWindow()
			right.Children(func() {
				if blockui.IconButton(c, icons.Refresh, blockui.IconButtonOptions{
					ID:          "web-stage-reload",
					Label:       theme.Tr("刷新", "Reload"),
					Size:        26,
					IconSize:    16,
					ChromeHover: true,
				}).Clicked() {
					s.reload()
				}
				if blockui.IconButton(c, icons.LinkOpen, blockui.IconButtonOptions{
					ID:          "web-stage-external",
					Label:       theme.Tr("在浏览器打开", "Open in browser"),
					Size:        26,
					IconSize:    16,
					ChromeHover: true,
				}).Clicked() {
					openWebBlockExternally(s.url)
				}
				if blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
					ID:          "web-stage-close",
					Label:       theme.Tr("关闭", "Close"),
					Size:        26,
					IconSize:    16,
					ChromeHover: true,
				}).Clicked() {
					s.close()
				}
			})
		})

		// The page starts right under the band, so the band is exactly the
		// titlebar the window reports and the row is centred in it.
		body := ui.Column(c.Key("web-stage-body")).Fill().
			Padding(0, theme.Space12, theme.Space12, theme.Space12)
		blockui.Probe(body, "web-stage-body")
		body.Children(func() {
			if s.view == nil {
				ui.Column(c).Fill().Center().Children(func() {
					ui.Text(c, theme.Tr("这个网页块还没有准备好", "This web block is not ready yet")).
						FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
				})
				return
			}
			holder := ui.Column(c.Key("web-stage-holder")).Fill().Radius(theme.RadiusLG).
				Clip().Border(1, pal.Hairline).Background(pal.Paper)
			holder.Children(func() {
				ui.WebView(c.Key("web-stage-view"), s.view).Fill()
			})
		})
	})
}
