package app

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/media"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// videoStartState is how a tab's next player should begin, handed over by the video it replaces.
type videoStartState struct {
	set      bool
	autoplay bool
	volume   float64
	muted    bool
	loop     bool
	rate     float64
}

// videoProgressInterval is how often a playing video's position is written down.
const videoProgressInterval = 5 * time.Second

// saveVideoProgress records where the open player is, so the file resumes there next time.
func (s *TabSurface) saveVideoProgress() {
	// An untouched player may still report 0 while its opening seek lands; saving that would
	// wipe the remembered position.
	if p := s.videoPlayer; p != nil && p.Err() == nil && s.videoMoved {
		rememberVideoProgress(s.Path, p.Position(), p.Duration(), p.Ended())
	}
}

// trackVideoProgress saves the position every few seconds while playing and right when playback stops.
func (s *TabSurface) trackVideoProgress(c *ui.Context, p *ui.VideoPlayer) {
	now := c.Now()
	playing := p.Playing()
	if !s.videoMoved {
		pos := p.Position()
		s.videoMoved = playing || s.videoCtrl.Scrubbing ||
			(pos > 0 && (pos-s.videoOpenPos).Abs() > time.Second)
	}
	if (playing && now.Sub(s.videoProgressAt) >= videoProgressInterval) || (!playing && s.videoWasPlaying) {
		s.videoProgressAt = now
		s.saveVideoProgress()
	}
	s.videoWasPlaying = playing
}

// videoSiblings returns the folder's previous and next video, listing the folder off the UI
// thread on first use; both are empty until then or when this is the only video.
func (s *TabSurface) videoSiblings() (prev, next string) {
	s.imgMu.Lock()
	defer s.imgMu.Unlock()
	if s.videoSiblingsAsked {
		return s.videoPrev, s.videoNext
	}
	s.videoSiblingsAsked = true
	path, onRedraw := s.Path, s.OnRedraw
	if path == "" || onRedraw == nil || testing.Testing() || blockui.IsProbeEnabled() {
		return "", ""
	}
	go func() {
		prev, next := files.SiblingVideos(path)
		if prev == "" && next == "" {
			return
		}
		s.imgMu.Lock()
		s.videoPrev, s.videoNext = prev, next
		s.imgMu.Unlock()
		onRedraw()
	}()
	return "", ""
}

// ensureVideoPlayer lazily opens the tab's own video player (streamed from disk).
func (s *TabSurface) ensureVideoPlayer() *ui.VideoPlayer {
	if s == nil || !s.IsVideo || s.videoFailed || s.Path == "" {
		return nil
	}
	if p := s.videoPlayer; p != nil {
		if p.Err() == nil {
			return p
		}
		p.Close()
		s.videoPlayer = nil
		s.videoFailed = true
		return nil
	}
	p, err := video.Open(s.Path)
	if err != nil {
		files.LogWarnf("open video tab failed: path=%s err=%v", s.Path, err)
		s.videoFailed = true
		return nil
	}
	p.Pause()
	start := s.videoStart
	s.videoStart = videoStartState{}
	if start.set {
		p.SetVolume(start.volume).SetMuted(start.muted).SetLoop(start.loop)
		if start.rate > 0 {
			p.SetRate(start.rate)
		}
	} else if s.GetVideoPrefs != nil {
		vol, hasVol, muted, rate, fill := s.GetVideoPrefs()
		if hasVol {
			p.SetVolume(vol)
			s.videoCtrl.SavedVolume = vol
		}
		if muted {
			p.SetMuted(true)
		}
		if rate > 0 {
			p.SetRate(rate)
			s.videoCtrl.BaseRate = rate
		}
		s.videoFill = fill
		s.videoPrefInit = true
		s.lastPrefVol = p.Volume()
		s.lastPrefMuted = p.Muted()
		s.lastPrefRate = p.Rate()
		s.lastPrefFill = fill
	}
	s.videoOpenPos, s.videoMoved = 0, false
	if pos := s.videoCtrl.SavedPosition; pos > 0 {
		p.Seek(pos)
		s.videoOpenPos = pos
	} else if !s.videoResumeChecked {
		// First open of this tab: pick up where the file was left last time.
		if pos := lookupVideoProgress(s.Path); pos > 0 {
			p.Seek(pos)
			s.videoOpenPos = pos
			s.videoCtrl.NoteResumed(pos)
		}
	}
	s.videoResumeChecked = true
	if start.autoplay {
		p.Play()
	}
	s.videoPlayer = p
	return p
}

// releaseVideo stops and frees the tab's player, keeping the position so it resumes there.
func (s *TabSurface) releaseVideo() {
	if s == nil || s.videoPlayer == nil {
		return
	}
	s.videoTheater.Exit()
	p := s.videoPlayer
	s.videoCtrl.EndPlayerBoost(p)
	s.saveVideoProgress()
	s.videoWasPlaying = false
	s.videoCtrl.SavedPosition = p.Position()
	p.Pause()
	p.Close()
	s.videoPlayer = nil
	s.videoCtrl.ResetTransient()
}

// videoCoverImage returns the video's cover, extracting it off the UI thread on first use
// (embedded artwork, else a representative frame); nil until it is ready or when there is none.
func (s *TabSurface) videoCoverImage() ui.ImageSource {
	s.imgMu.Lock()
	defer s.imgMu.Unlock()
	if s.videoCoverAsked {
		return s.videoCover
	}
	s.videoCoverAsked = true
	path, onRedraw := s.Path, s.OnRedraw
	if path == "" || onRedraw == nil || testing.Testing() || blockui.IsProbeEnabled() {
		return nil
	}
	go func() {
		res, err := media.ExtractVideoPoster(context.Background(), path)
		if err != nil || len(res.JPEG) == 0 {
			return
		}
		img, err := ui.DecodeImage(res.JPEG)
		if err != nil || img == nil {
			return
		}
		s.imgMu.Lock()
		s.videoCover = img
		s.imgMu.Unlock()
		onRedraw()
	}()
	return nil
}

// IsVideoTheaterActive reports whether this video tab is currently in fullscreen theater mode.
func (s *TabSurface) IsVideoTheaterActive() bool {
	return s != nil && s.IsVideo && s.videoTheater.Active
}

// renderVideoPreview draws a video file tab with Block's own player, the same one the expanded viewer uses.
func (s *TabSurface) renderVideoPreview(c *ui.Context, onOpenExternal func(path string)) {
	pal := theme.Ocean()
	player := s.ensureVideoPlayer()
	if player == nil {
		c.Key("video-preview-failed")
		blockui.EmptyStage(c, pal.Paper, theme.EmptyStateWidth, func() {
			icons.Mascot(c, icons.MascotReadError, theme.EmptyMascotSize)
			blockui.EmptyHeading(c, filepath.Base(s.Path))
			blockui.EmptyLead(c, theme.Tr("当前视频格式不支持预览", "This video format can't be previewed")).
				MaxWidth(theme.EmptyActionWidth)
			ui.Row(c).Margin(theme.Space20, 0, 0, 0).Children(func() {
				ic := icons.LinkOpen
				btn := blockui.ActionButton(c, "video-open-external", theme.Tr("用默认应用打开", "Open in Default App"), &ic, blockui.ButtonSecondary, false)
				if btn.Clicked() && onOpenExternal != nil {
					onOpenExternal(s.Path)
				}
			})
		})
		return
	}
	s.trackVideoProgress(c, player)
	c.Key("video-preview-stage")
	stage := ui.Box(c).Fill().Background(pal.Paper)
	blockui.Probe(stage, "video-preview-stage")
	stage.Children(func() {
		opts := blockui.VideoPlayerOptions{
			ID:                "tab-video",
			Label:             filepath.Base(s.Path),
			FillMode:          s.videoFill,
			Poster:            s.videoCoverImage(),
			PosterUntilPlayed: true,
			OnToggleFill: func() {
				s.videoFill = !s.videoFill
			},
		}
		if open := s.OnOpenSiblingVideo; open != nil {
			if prev, next := s.videoSiblings(); prev != "" && next != "" {
				opts.OnPrev = func() { open(s, prev) }
				opts.OnNext = func() { open(s, next) }
			}
		}
		if s.videoTheater.Active {
			// Fullscreen: the player moves to a window-covering layer; the tab underneath stays blank.
			blockui.RenderVideoTheater(c, player, &s.videoCtrl, &s.videoTheater, opts)
			return
		}
		opts.StageWidth, opts.StageHeight = previewStageSize(c, stage)
		opts.InLightbox = true
		opts.FollowTheme = true
		opts.CaptureKeys = true
		opts.HandleKeyboard = true
		opts.AllowVolumeKeys = true
		opts.OnToggleFullscreen = func() {
			s.videoTheater.Enter()
			c.Invalidate()
		}
		blockui.RenderVideoPlayer(c, player, &s.videoCtrl, opts)
	})
	s.syncVideoPrefs(player)
}

func (s *TabSurface) syncVideoPrefs(p *ui.VideoPlayer) {
	if s == nil || p == nil || s.OnVideoPrefsChanged == nil || s.videoCtrl.VolScrubbing || s.videoCtrl.BoostActive {
		return
	}
	vol := p.Volume()
	muted := p.Muted()
	rate := s.videoCtrl.BaseRate
	if rate <= 0 {
		rate = p.Rate()
	}
	fill := s.videoFill
	if !s.videoPrefInit {
		s.videoPrefInit = true
		s.lastPrefVol = vol
		s.lastPrefMuted = muted
		s.lastPrefRate = rate
		s.lastPrefFill = fill
		return
	}
	if math.Abs(vol-s.lastPrefVol) < 0.005 && muted == s.lastPrefMuted && math.Abs(rate-s.lastPrefRate) < 0.005 && fill == s.lastPrefFill {
		return
	}
	s.lastPrefVol = vol
	s.lastPrefMuted = muted
	s.lastPrefRate = rate
	s.lastPrefFill = fill
	s.OnVideoPrefsChanged(vol, muted, rate, fill)
}

// videoHandoff carries a player's fullscreen mode and listening settings to the video that
// replaces it in the tab, while that video loads.
type videoHandoff struct {
	path     string
	theater  blockui.VideoTheaterState
	ctrl     blockui.VideoControlState
	start    videoStartState
	deadline time.Time
}

// videoHandoffTimeout bounds how long fullscreen waits on a black stage for the next video.
const videoHandoffTimeout = 4 * time.Second

// openSiblingVideo replaces from's tab with the video at path, keeping fullscreen, volume and
// speed, and starts playing it.
func (w *Workspace) openSiblingVideo(from *TabSurface, path string) {
	if w == nil || from == nil || path == "" || w.videoHandoff != nil {
		return
	}
	h := &videoHandoff{deadline: time.Now().Add(videoHandoffTimeout)}
	h.start = videoStartState{set: true, autoplay: true, volume: 1}
	if p := from.videoPlayer; p != nil {
		from.videoCtrl.EndPlayerBoost(p)
		h.start.volume, h.start.muted, h.start.loop, h.start.rate = p.Volume(), p.Muted(), p.Loop(), p.Rate()
	}
	h.ctrl.CarryFrom(&from.videoCtrl)
	// The old tab must not take the window out of fullscreen as it closes.
	h.theater, from.videoTheater = from.videoTheater, blockui.VideoTheaterState{}
	w.videoHandoff = h
	if err := w.openNoteInternalPos(path, false, true, 0, 0); err != nil {
		w.videoHandoff = nil
		from.videoTheater = h.theater
		w.setNotice(err.Error())
		return
	}
	w.mu.RLock()
	h.path = w.state.ActiveTab
	w.mu.RUnlock()
	w.RequestRedraw()
}

// settleVideoHandoff gives a pending handoff to the surface it waited for, or drops it when the
// tab went elsewhere. While still waiting in fullscreen it keeps the window covered.
func (w *Workspace) settleVideoHandoff(c *ui.Context, activeTab string, activeSurf *TabSurface) {
	h := w.videoHandoff
	if h == nil {
		return
	}
	switch {
	case activeTab == h.path && activeSurf != nil && activeSurf.IsVideo:
		if activeSurf.videoPlayer == nil {
			activeSurf.videoStart = h.start
			activeSurf.videoCtrl.CarryFrom(&h.ctrl)
		}
		activeSurf.videoTheater = h.theater
	case activeTab == h.path && activeSurf == nil && time.Now().Before(h.deadline):
		blockui.RenderVideoTheaterCurtain(c, "tab-video", &h.theater)
		return
	default:
		h.theater.Exit()
	}
	w.videoHandoff = nil
}
