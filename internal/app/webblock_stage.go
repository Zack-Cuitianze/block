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
type webBlockStage struct {
	sess *editor.Session
	id   model.BlockID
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
	w.webStage = nil
	w.RequestRedraw()
}

// WebBlockStageOpen reports whether a block is expanded to the window.
func (w *Workspace) WebBlockStageOpen() bool { return w.webStage != nil }

// webStageBarCentre is where macOS centres the window buttons inside a glass
// shell window, measured from the top of the window. The expanded stage draws
// its own bar and has to put its content on that same line; webStageBarTopPad
// is the row padding that lands a GlassTitlebarHeight bar on it.
const (
	webStageBarCentre float32 = 34
	webStageBarTopPad float32 = 16
)

func (w *Workspace) renderWebBlockStage(c *ui.Context) {
	pal := theme.Ocean()
	stage := w.webStage
	host := w.webBlocksFor(stage.sess)
	view, spec := host.stageView(stage.id)
	if view != nil && view.IsDestroyed() {
		// The page went away while the window was open: fall back to the note
		// instead of showing an empty staged frame.
		w.CloseWebBlockStage()
		return
	}

	if !w.modals.HasActiveModal() && c.Shortcut(0, ui.KeyEscape) {
		w.CloseWebBlockStage()
		return
	}
	root := ui.Column(c.Key("web-stage")).Fill().Background(pal.Shell)
	root.Children(func() {
		// The expanded view is a reading window, so it gets its own chrome: the
		// same 40pt bar Block uses everywhere, with the window buttons' corner
		// left empty, a way back, and the page's own actions on the right.
		lead := float32(theme.Space12)
		if runtime.GOOS == "darwin" {
			lead = 84
		}
		// The window keeps macOS's own titlebar band, and the traffic lights sit
		// on a line that is lower than the 36pt row the app draws elsewhere. Give
		// the bar that band's height and centre its content on the same line, so
		// the buttons and the page's own controls read as one row.
		barH, barTop := TitlebarHeight, float32(0)
		if blockui.MacTrafficLightClear() {
			barH = theme.GlassTitlebarHeight
			barTop = webStageBarTopPad
		}
		bar := ui.Row(c.Key("web-stage-bar")).FillWidth().Height(barH).Shrink(0).
			Padding(barTop, theme.Space8, 0, lead).AlignItems(ui.Center).Gap(theme.Space6).
			Background(pal.Shell)
		blockui.Probe(bar, "web-stage-bar")
		bar.Children(func() {
			if blockui.IconButton(c, icons.ArrowLeft, blockui.IconButtonOptions{
				ID:          "web-stage-back",
				Label:       theme.Tr("回到笔记", "Back to note"),
				Size:        theme.HeightCompact,
				IconSize:    theme.IconRow,
				ChromeHover: true,
			}).Clicked() {
				w.CloseWebBlockStage()
			}
			ui.Box(c).Width(theme.Space4)
			title := spec.Name
			hostLabel := ""
			if title == "" {
				title, hostLabel = editor.SplitWebHostPath(spec.URL)
				hostLabel = ""
			} else {
				_, hostLabel = editor.SplitWebHostPath(spec.URL)
			}
			blockui.Probe(ui.Text(c, title).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().Ellipsis("…"),
				"web-stage-title")
			if hostLabel != "" {
				ui.Text(c, hostLabel).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
			}
			ui.Box(c).Grow(1)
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
				openWebBlockExternally(spec.URL)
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

		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(pal.Hairline)
		body := ui.Column(c.Key("web-stage-body")).Fill().
			Padding(theme.Space12, theme.Space12, 0, theme.Space12)
		blockui.Probe(body, "web-stage-body")
		body.Children(func() {
			if view == nil {
				ui.Column(c).Fill().Center().Gap(theme.Space8).Children(func() {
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
