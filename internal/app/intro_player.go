package app

import (
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type introKind string

const (
	mindMapFilm introKind = "mindmap-intro"
	collabFilm  introKind = "collab-intro"
)

// The one-time offers and the always-available store link share one native
// player, independent of the user's current notebook, page and fullscreen mode.
type introPlayback struct {
	player   *ui.VideoPlayer
	controls bui.VideoControlState
	theater  bui.VideoTheaterState
	kind     introKind
	stream   *introStream // nil for a film built into the app
}

func (w *Workspace) showIntroPlayer(player *ui.VideoPlayer, kind introKind) {
	w.introPlayer = &introPlayback{
		player: player, kind: kind,
		theater: bui.VideoTheaterState{Active: true},
	}
	player.SetMuted(false).SetLoop(false).Play()
	w.RequestRedraw()
}

func (w *Workspace) closeIntroPlayer() {
	if p := w.introPlayer; p != nil {
		if p.stream != nil && p.stream.cancel != nil {
			p.stream.cancel()
		}
		p.theater.Exit()
		p.player.Pause()
		p.player.Close()
		w.introPlayer = nil
	}
}

func (w *Workspace) renderIntroPlayer(c *ui.Context) bool {
	p := w.introPlayer
	if p == nil {
		return false
	}
	switch {
	case !p.theater.Active:
		w.closeIntroPlayer()
	case p.stream != nil && !w.watchIntroStream(c, p):
		w.closeIntroPlayer()
		w.introPlaybackFailed()
	case p.stream == nil && p.player.Err() != nil:
		w.closeIntroPlayer()
		w.collabIntroFailed()
	case p.player.Ended() && !p.player.Loop():
		if p.kind == collabFilm {
			w.closeIntroPlayer()
		} else {
			w.StopMindMapIntro()
		}
	default:
		bui.ClearWebViewHoles()
		ui.Box(c.Key("workspace-root")).Fill().Background(theme.Ocean().LightboxStageBG())
		opts := bui.VideoPlayerOptions{ID: string(p.kind), Label: theme.Tr("思维导图", "Mind Maps")}
		if p.kind == collabFilm {
			opts.Label = theme.Tr("协同工作", "Collaboration")
		}
		bui.RenderVideoTheater(c, p.player, &p.controls, &p.theater, opts)
		return true
	}
	c.Invalidate()
	return false
}
