package app

import (
	"embed"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// Desktop-only, so the shared web editor never ships a second copy.
//
//go:embed intro/collab-cover.jpg intro/collab-zh.mp4
var collabMedia embed.FS

// The cover is a separate still. Even a long hover never opens the MP4.
func collabCover() ui.ImageSource {
	data, err := collabMedia.ReadFile("intro/collab-cover.jpg")
	if err != nil {
		return nil
	}
	img, _ := ui.DecodeImage(data)
	return img
}

func (w *Workspace) playCollabIntro() {
	if w.introPlayer != nil {
		return
	}
	w.mindMapIntro.cancelDownload()
	raw, err := collabMedia.ReadFile("intro/collab-zh.mp4")
	if err == nil {
		if player, err := video.OpenData(raw); err == nil {
			w.showIntroPlayer(player, collabFilm)
			return
		}
	}
	w.collabIntroFailed()
}

func (w *Workspace) collabIntroFailed() {
	w.notify(theme.Tr("无法播放协同工作短片", "Unable to play the collaboration film"), "error")
}

// This stays in the normal notice queue, including its original one-time
// marker, dismiss action and link to the built-in store listing.
func (h *pluginHostUI) renderCollabIntro(c *ui.Context, t pluginToast, limit float32) {
	// Installation from elsewhere in Settings should also retire the offer.
	if h.w.Plugins().IsInstalled(plugins.CollaborationEntry().ID) {
		h.finishToast(t.ID)
		return
	}
	width := min(limit, 276)
	const actions = theme.HeightCompact + theme.Space4
	const footer = theme.HeightControl + 2*theme.Space2
	card, reveal := bui.CornerDockPreview(c, "collab-intro-card", width, width*9/16+footer+actions, false)
	card.Children(func() {
		label := theme.Tr("播放局域网协同演示", "Watch in Chinese")
		play := ui.ButtonBase(c.Key("collab-intro-play")).Absolute().Left(0).Right(0).Top(0).Bottom(actions * reveal).Cursor(ui.CursorPointer).
			Radius(theme.RadiusLG).Label(t.Message + " · " + label)
		bui.Probe(play, "collab-intro-play")
		if reveal < 0.5 {
			play.Children(func() {
				icons.Duo(c, icons.Collab, theme.IconChrome, true).Opacity(1 - 2*reveal).IgnoreInput(true)
			})
		}
		if reveal > 0 {
			cover := *ui.Local(card, "collab-cover", collabCover)
			play.Draw(func(p *ui.Painter, r ui.Rect) {
				image := r
				image.H = max(0, r.H-footer*reveal)
				if cover != nil {
					p.Image(cover, image, ui.Cover)
					p.Fill(image, theme.Ocean().Menu.Alpha(1-reveal), 0)
				}
				if reveal > 0.8 {
					drawIntroFooter(p, r, label, "0:30", (reveal-0.8)*5)
				}
			})
		}
		if reveal > 0.94 {
			store := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
				ID: "collab-intro-store", Label: t.Action.Label, Style: bui.ButtonLink, CompactText: true,
				Height: theme.HeightCompact, PaddingX: theme.Space4,
			}).Absolute().Left(theme.Space12).Bottom(theme.Space4)
			bui.Probe(store, "collab-intro-store")
			if store.Clicked() {
				if taken, ok := h.takeToast(t.ID); ok && taken.OnAction != nil {
					taken.OnAction()
				}
				c.Invalidate()
				return
			}
			closeBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
				ID: "collab-intro-dismiss", Variant: bui.IconPlain, Label: theme.Tr("不再提醒", "Dismiss"),
			}).Absolute().Right(theme.Space6).Bottom(theme.Space4)
			bui.Probe(closeBtn, "collab-intro-dismiss")
			if closeBtn.Clicked() {
				h.finishToast(t.ID)
				c.Invalidate()
				return
			}
		}
		if play.Clicked() {
			h.w.playCollabIntro()
			c.Invalidate()
		}
	})
}
