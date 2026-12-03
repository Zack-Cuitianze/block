package app

import (
	"runtime"

	"block/internal/editor"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// webBlockStage is one web block blown up to the whole window, so a page laid
// out for a desktop viewport gets a desktop viewport.
//
// It stays inside the note's own window: a page of a window made on the side
// never painted on macOS (the load was started and the engine left it
// unloaded), while the window's own page has painted its blocks all along.
type webBlockStage struct {
	sess *editor.Session
	id   model.BlockID
	// closeCount counts close requests, which the headless tester can watch.
	closeCount int
}

// openWebBlockStage shows the block at window size.
func (w *Workspace) openWebBlockStage(sess *editor.Session, id model.BlockID) {
	if sess == nil {
		return
	}
	w.webStage = &webBlockStage{sess: sess, id: id}
	w.RequestRedraw()
}

// CloseWebBlockStage leaves the expanded view.
func (w *Workspace) CloseWebBlockStage() {
	if w.webStage == nil {
		return
	}
	w.webStage.closeCount++
	w.webStage = nil
	w.RequestRedraw()
}

// WebBlockStageOpen reports whether a block is expanded to the window.
func (w *Workspace) WebBlockStageOpen() bool { return w.webStage != nil }

func (w *Workspace) renderWebBlockStage(c *ui.Context) {
	pal := theme.Ocean()
	stage := w.webStage
	host := w.webBlocksFor(stage.sess)
	view, spec := host.stageView(stage.id)
	if spec.URL == "" {
		if fromFence, ok := stage.sess.WebBlockSpecFor(stage.id); ok {
			spec = fromFence
		}
	}
	if view != nil && view.IsDestroyed() {
		// The page went away while it was expanded: fall back to the note
		// instead of showing an empty framed window.
		w.CloseWebBlockStage()
		return
	}
	if !w.modals.HasActiveModal() && c.Shortcut(0, ui.KeyEscape) {
		w.CloseWebBlockStage()
		return
	}
	canBack := false
	if view != nil {
		if p := view.Page(); p != nil {
			canBack = p.CanGoBack()
		}
	}
	raw := spec.URL
	if loc := stage.sess.WebBlockLocation(stage.id); loc != "" {
		raw = loc
	}
	title := spec.Name
	hostLabel := ""
	if title == "" {
		title, _ = editor.SplitWebHostPath(raw)
	} else {
		_, hostLabel = editor.SplitWebHostPath(raw)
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
		// The band is exactly the titlebar this window reports, so its row sits
		// on the line macOS draws the window buttons on.
		barH := TitlebarHeight
		if tb := c.TitleBar(); tb.Height > 0 {
			barH = float32(tb.Height)
		}
		bar := ui.Row(c.Key("web-stage-bar")).FillWidth().Height(barH).Shrink(0).
			AlignItems(ui.Center).Background(pal.Paper).DragWindow()
		blockui.Probe(bar, "web-stage-bar")
		bar.Children(func() {
			sideW := lead + theme.HeightCompact + theme.Space12
			left := ui.Row(c).Width(sideW).Shrink(0).FillHeight().AlignItems(ui.Center).
				Justify(ui.Start).Padding(0, 0, 0, lead).DragWindow()
			left.Children(func() {
				back := blockui.IconButton(c, icons.ArrowLeft, blockui.IconButtonOptions{
					ID:          "web-stage-back",
					Label:       theme.Tr("后退", "Back"),
					Size:        theme.HeightCompact,
					IconSize:    theme.IconRow,
					ChromeHover: true,
				})
				if !canBack {
					back.Opacity(theme.DisabledOpacity).Cursor(ui.CursorDefault)
				}
				if back.Clicked() && canBack {
					if p := view.Page(); p != nil {
						p.GoBack()
					}
				}
			})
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
					host.perform(editor.WebActionReload, stage.id)
				}
				if blockui.IconButton(c, icons.LinkOpen, blockui.IconButtonOptions{
					ID:          "web-stage-external",
					Label:       theme.Tr("在浏览器打开", "Open in browser"),
					Size:        26,
					IconSize:    16,
					ChromeHover: true,
				}).Clicked() {
					openWebBlockExternally(raw)
				}
				if blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
					ID:          "web-stage-close",
					Label:       theme.Tr("关闭", "Close"),
					Size:        26,
					IconSize:    16,
					ChromeHover: true,
				}).Clicked() {
					w.CloseWebBlockStage()
				}
			})
		})

		body := ui.Column(c.Key("web-stage-body")).Fill().
			Padding(0, theme.Space12, theme.Space12, theme.Space12)
		blockui.Probe(body, "web-stage-body")
		body.Children(func() {
			if view == nil {
				ui.Column(c).Fill().Center().Children(func() {
					ui.Text(c, theme.Tr("这个网页块还没有准备好", "This web block is not ready yet")).
						FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
				})
				return
			}
			holder := ui.Column(c.Key("web-stage-holder")).Fill().Radius(theme.RadiusLG).
				Clip().Border(1, pal.Hairline).Background(pal.Paper)
			holder.Children(func() {
				ui.WebView(c.Key("web-stage-view"), view).Fill()
			})
		})
	})
}

// webBlockStageLead keeps the window buttons' corner clear on macOS.
const webBlockStageLead float32 = 84
