package app

import (
	"time"

	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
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
	stream   introStream
	inline   bool // return to the collaboration panel when leaving the theater
}

// Only a play or replay action may create a player or connect to a film source.
func (w *Workspace) playIntroStream(kind introKind, sources []introSource, inline bool) {
	if w.introPlayer != nil {
		return
	}
	for i, source := range sources {
		if !source.direct() {
			continue
		}
		player, err := video.OpenURL(source.url)
		if err != nil {
			continue
		}
		w.introPlayer = &introPlayback{
			player: player, kind: kind, inline: inline,
			theater: bui.VideoTheaterState{Active: !inline},
			stream:  introStream{sources: sources, next: i + 1},
		}
		player.SetMuted(false).SetLoop(false).Play()
		w.RequestRedraw()
		return
	}
	w.introPlaybackFailed(kind)
}

// switchTo replaces the player in place, keeping the viewer's position and
// sound settings, so the stage never flashes the app underneath.
func (p *introPlayback) switchTo(url string, data []byte) bool {
	var player *ui.VideoPlayer
	var err error
	switch {
	case len(data) > 0:
		player, err = video.OpenData(data)
	case url != "":
		player, err = video.OpenURL(url)
	default:
		return false
	}
	if err != nil {
		return false
	}
	old := p.player
	player.SetMuted(old.Muted()).SetVolume(old.Volume()).SetRate(old.Rate()).SetLoop(old.Loop())
	old.Pause()
	old.Close()
	player.Play()
	p.player = player
	p.stream.waiting, p.stream.resume = time.Time{}, p.stream.at > 0
	return true
}

func (w *Workspace) introPlaybackFailed(kind introKind) {
	if kind == collabFilm {
		w.notify(theme.Tr("无法播放协同工作演示，请检查网络后重试", "Unable to play the collaboration demo. Check your connection and try again."), "error")
		return
	}
	if m := w.mindMapIntro; m != nil {
		m.failed = true
	}
	w.notify(theme.Tr("无法播放思维导图短片，请检查网络后重试", "Unable to play the mind map film. Check your connection and try again."), "error")
}

func (w *Workspace) closeIntroPlayer() {
	if p := w.introPlayer; p != nil {
		if p.stream.cancel != nil {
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
	case !p.inline && !p.theater.Active:
		w.closeIntroPlayer()
	case !w.watchIntroStream(c, p):
		w.closeIntroPlayer()
		w.introPlaybackFailed(p.kind)
	case p.player.Ended() && !p.player.Loop():
		if p.kind == collabFilm {
			w.closeIntroPlayer()
		} else {
			w.StopMindMapIntro()
		}
	case !p.theater.Active:
		// The ordinary workspace frame draws the player in the popover.
		return false
	default:
		bui.ClearWebViewHoles()
		ui.Box(c.Key("workspace-root")).Fill().Background(theme.Ocean().LightboxStageBG())
		opts := bui.VideoPlayerOptions{ID: string(p.kind), Label: theme.Tr("思维导图", "Mind maps")}
		if p.kind == collabFilm {
			opts.Label = theme.Tr("协同工作", "Collaboration")
		}
		bui.RenderVideoTheater(c, p.player, &p.controls, &p.theater, opts)
		return true
	}
	c.Invalidate()
	return false
}
