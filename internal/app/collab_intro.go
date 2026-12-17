package app

import (
	_ "embed"
	"time"

	"block/internal/theme"
	bui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

// Only the poster ships with the app. Neither opening the panel nor skipping
// the demo touches the network.
//
//go:embed intro/collab-cover.jpg
var collabPoster []byte

const collabIntroHeight = (collabPanelWidth - 2*theme.Space10) * 9 / 16

func (w *Workspace) playCollabIntro() {
	w.startCollabIntro(false)
}

func (w *Workspace) startCollabIntro(inline bool) {
	const site = "https://block.cooool.top/assets/block-"
	const hd = "collab-v1-zh.mp4" // H.264 edition, also used by earlier clients.
	w.playIntroStream(collabFilm, []introSource{
		{url: site + "collab-v2-zh.mp4"},
		{url: site + hd},
		{url: "https://raw.githubusercontent.com/" + updater.PublicRepo + "/main/assets/remote/" + hd},
	}, inline)
}

func (wc *workspaceCollab) hasIntro() bool {
	p := wc.w.introPlayer
	return wc.introOffer || p != nil && p.inline
}

func (wc *workspaceCollab) dismissIntro() {
	wc.introOffer = false
	if p := wc.w.introPlayer; p != nil && p.inline {
		wc.w.closeIntroPlayer()
	}
}

func (wc *workspaceCollab) playIntro() {
	wc.introOffer = false
	wc.w.startCollabIntro(true)
}

func (wc *workspaceCollab) renderIntro(c *ui.Context) {
	wrap := ui.Box(c.Key("collab-intro-card")).FillWidth().Shrink(0).Padding(theme.Space10, theme.Space10, 0, theme.Space10)
	cover := *ui.Local(wrap, "collab-cover", func() ui.ImageSource {
		img, _ := ui.DecodeImage(collabPoster)
		return img
	})
	var player *ui.VideoPlayer
	var controls *bui.VideoControlState
	p := wc.w.introPlayer
	if p != nil && p.inline {
		player, controls = p.player, &p.controls
	}
	wrap.Children(func() {
		bui.RenderCompactVideo(c, player, controls, bui.CompactVideoOptions{
			ID: string(collabFilm), Label: theme.Tr("播放协同工作教程，时长 36 秒", "Play the collaboration tutorial in Chinese, 36 seconds"),
			Height: collabIntroHeight, Poster: cover, Duration: 36 * time.Second,
			OnPlay: wc.playIntro,
			OnDismiss: func() {
				wc.dismissIntro()
				c.Invalidate()
			},
			OnExpand: func() {
				// Cover just this window. Do not enter native fullscreen.
				p.theater = bui.VideoTheaterState{Active: true}
				c.Invalidate()
			},
		})
	})
}
