package app

import (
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

const (
	// webStageBand is the strip the window's buttons live in. The page runs under
	// it: the controls float over the page in a glass pill, the way the window
	// buttons themselves do.
	webStageBand float32 = 0
	// webStagePillH is the height of the frosted capsule.
	webStagePillH float32 = 28
	// webStagePillTop puts the capsule on the window
	// buttons' line, so it reads as part of the window chrome instead of
	// hanging above it.
	webStagePillTop float32 = 20
	// webStageLead keeps the pill clear of the window buttons on macOS.
	webStageLead float32 = 84
	// webStageTitleMax caps the host and path shown in the pill.
	webStageTitleMax float32 = 360
)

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
	canBack, canForward := false, false
	if view != nil {
		if page := view.Page(); page != nil {
			canBack, canForward = page.CanGoBack(), page.CanGoForward()
		}
	}
	raw := spec.URL
	if loc := stage.sess.WebBlockLocation(stage.id); loc != "" {
		raw = loc
	}
	hostPart, pathPart := editor.SplitWebHostPath(raw)
	if hostPart == "" {
		hostPart = spec.Name
	}

	root := ui.Column(c.Key("web-stage")).Fill().Background(pal.Paper)
	root.Children(func() {
		// The page owns everything under the window buttons' strip.
		body := ui.Column(c.Key("web-stage-body")).Fill().
			Padding(webStageBand, 0, 0, 0)
		body.Children(func() {
			holder := ui.Column(c.Key("web-stage-holder")).Fill().
				Clip().Background(pal.Paper)
			blockui.Probe(holder, "web-stage-body")
			holder.Children(func() {
				if view == nil {
					ui.Column(c).Fill().Center().Children(func() {
						ui.Text(c, theme.Tr("这个网页块还没有准备好", "This web block is not ready yet")).
							FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
					})
					return
				}
				ui.WebView(c.Key("web-stage-view"), view).Fill()
			})
		})

		// A thin strip at the very top still drags the window without taking
		// clicks away from the page.
		ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(8).DragWindow()

		lead := webStageLead
		if tb := c.TitleBar(); tb.Left > 0 {
			lead = float32(tb.Left) + theme.Space8
		}
		pill := ui.Row(c.Key("web-stage-pill")).Absolute().Left(lead).Top(webStagePillTop).
			Height(webStagePillH).PaddingX(theme.Space4).Gap(theme.Space2).
			AlignItems(ui.Center).DragWindow()
		// A translucent capsule over the page. The renderer's backdrop blur can
		// only sample our own layer, not the page's native view, so the capsule
		// is tinted rather than blurred: the page still shows through it.
		cap := pal.Menu
		cap.A = 236
		pill.Radius(theme.RadiusPill).Clip().Background(cap).Border(0.5, pal.MenuBorder)
		blockui.Elevate(pill, theme.ElevationPopover)
		blockui.Probe(pill, "web-stage-pill")
		pill.Children(func() {
			back := blockui.IconButton(c, icons.ArrowLeft, blockui.IconButtonOptions{
				ID:          "web-stage-back",
				Label:       theme.Tr("后退", "Back"),
				Size:        22,
				IconSize:    13,
				ChromeHover: true,
			})
			if !canBack {
				back.Opacity(theme.DisabledOpacity).Cursor(ui.CursorDefault)
			}
			if back.Clicked() && canBack {
				if page := view.Page(); page != nil {
					page.GoBack()
				}
			}
			forward := blockui.IconButton(c, icons.ArrowRight, blockui.IconButtonOptions{
				ID:          "web-stage-forward",
				Label:       theme.Tr("前进", "Forward"),
				Size:        22,
				IconSize:    13,
				ChromeHover: true,
			})
			if !canForward {
				forward.Opacity(theme.DisabledOpacity).Cursor(ui.CursorDefault)
			}
			if forward.Clicked() && canForward {
				if page := view.Page(); page != nil {
					page.GoForward()
				}
			}
			ui.Box(c).Width(1).Height(theme.Space12).Shrink(0).Background(pal.Hairline)
			// The address: the site's own icon, then its host and the path it
			// is at, so a page inside a site still says where it is.
			label := ui.Row(c).Grow(1).Height(webStagePillH).AlignItems(ui.Center).
				Gap(theme.Space6).MaxWidth(webStageTitleMax)
			label.Children(func() {
				if icon := host.icon(stage.id); icon != nil {
					ui.Image(c, icon).Size(14, 14).Shrink(0)
				} else {
					ui.Column(c).Width(14).Height(14).Shrink(0).Center().Children(func() {
						icons.Draw(c, icons.Globe, 12, pal.DuoIconColors(pal.TextSecondary))
					})
				}
				blockui.Probe(ui.Text(c, hostPart).
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine(),
					"web-stage-host")
				if pathPart != "" {
					ui.Text(c, pathPart).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
						TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
				}
			})
			if blockui.IconButton(c, icons.Refresh, blockui.IconButtonOptions{
				ID:          "web-stage-reload",
				Label:       theme.Tr("刷新", "Reload"),
				Size:        22,
				IconSize:    13,
				ChromeHover: true,
			}).Clicked() {
				host.perform(editor.WebActionReload, stage.id)
			}
			if blockui.IconButton(c, icons.LinkOpen, blockui.IconButtonOptions{
				ID:          "web-stage-external",
				Label:       theme.Tr("在浏览器打开", "Open in browser"),
				Size:        22,
				IconSize:    13,
				ChromeHover: true,
			}).Clicked() {
				openWebBlockExternally(raw)
			}
			if blockui.IconButton(c, icons.Close, blockui.IconButtonOptions{
				ID:          "web-stage-close",
				Label:       theme.Tr("关闭", "Close"),
				Size:        22,
				IconSize:    13,
				ChromeHover: true,
			}).Clicked() {
				w.CloseWebBlockStage()
			}
		})
	})
}
