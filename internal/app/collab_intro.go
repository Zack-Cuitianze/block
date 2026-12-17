package app

import (
	_ "embed"
	"time"

	"block/internal/theme"
	bui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

// Only the posters ship with the app. Neither opening the panel nor skipping
// the demo touches the network.
//
//go:embed intro/collab-cover.jpg
var collabPosterZh []byte

//go:embed intro/collab-cover-en.jpg
var collabPosterEn []byte

const collabIntroHeight = (collabPanelWidth - 2*theme.Space10) * 9 / 16

// Keep the SHA-256 of each 1080p file in assets/remote with its poster.
// The last-resort download must match that edit before it reaches the decoder.
func collabIntroMedia() (file string, poster []byte, digest string) {
	if theme.IsEn() {
		return "collab-v1-en.mp4", collabPosterEn, "86871dd41844683c7b94b92408e55c95331970c756df2412cd9092c8f3caf035"
	}
	return "collab-v1-zh.mp4", collabPosterZh, "478ff9e5ba11ae1d974271a66545187808dbd7ff32d3d28db29fdf1dca1fa2f8"
}

func (w *Workspace) playCollabIntro() {
	w.startCollabIntro(false)
}

func (w *Workspace) startCollabIntro(inline bool) {
	const site = "https://block.cooool.top/assets/block-"
	file, _, digest := collabIntroMedia()
	w.playIntroStream(collabFilm, []introSource{
		{url: site + file},
		{url: "https://raw.githubusercontent.com/" + updater.PublicRepo + "/main/assets/remote/" + file},
		{url: "https://api.github.com/repos/" + updater.PublicRepo + "/contents/assets/remote/" + file, contentSHA256: digest},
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
	file, poster, _ := collabIntroMedia()
	cover := *ui.Local(wrap, "collab-cover-"+file, func() ui.ImageSource {
		img, _ := ui.DecodeImage(poster)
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
			ID: string(collabFilm), Label: theme.Tr("播放协同工作教程，时长 36 秒", "Play the collaboration tutorial, 36 seconds"),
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
