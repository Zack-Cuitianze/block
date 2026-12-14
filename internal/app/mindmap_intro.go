package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// One offer per local profile, independent of notebooks, tabs and app updates.
// Only the primary process arms it, never window activation or a tray restore.
type mindMapIntro struct {
	marker       string
	offer, shown bool
	lang         model.LanguageMode
	cancel       context.CancelFunc
	download     sync.Mutex
	path         string
	failed       bool

	compatibility, resumePlayback bool

	appeared, hovered time.Time
	player            *ui.VideoPlayer
	controls          bui.VideoControlState
	theater           bui.VideoTheaterState
}

func (w *Workspace) StartMindMapIntro() {
	if w.mindMapIntro != nil {
		return
	}
	marker := filepath.Join(w.dataDir, "mindmap-intro-v1")
	state, err := os.ReadFile(marker)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if files.WriteFileAtomic(marker, []byte("pending"), 0o600) != nil {
			return
		}
	case err != nil || string(state) != "pending":
		return
	}
	w.mindMapIntro = &mindMapIntro{marker: marker, offer: err == nil}
	w.loadIntroFilm()
}

func (w *Workspace) loadIntroFilm() {
	m := w.mindMapIntro
	if m.cancel != nil {
		m.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.lang, m.path, m.failed = theme.Language(), "", false
	compatibility := m.compatibility
	lang := m.lang
	film := localizedIntroFilm(lang, compatibility)
	cache := filepath.Join(w.dataDir, "cache", "mindmap-intro")
	// Let first launch settle, and debounce rapid changes in Settings.
	delay := 1200 * time.Millisecond
	if m.offer {
		delay = 150 * time.Millisecond
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		m.download.Lock()
		if ctx.Err() != nil {
			m.download.Unlock()
			return
		}
		cleanIntroCache(cache, film.file)
		path := film.prepare(ctx, cache, compatibility)
		if path == "" && !compatibility && ctx.Err() == nil {
			// Keep the original mirror available if both 4K routes fail.
			compatibility = true
			path = localizedIntroFilm(lang, true).prepare(ctx, cache, true)
		}
		m.download.Unlock()
		if ctx.Err() == nil {
			w.RunOnMain(func() {
				if ctx.Err() != nil || w.mindMapIntro != m {
					return
				}
				m.path, m.failed = path, path == ""
				if path != "" {
					m.compatibility = compatibility
				}
				if m.resumePlayback && path != "" {
					m.resumePlayback = false
					w.openIntroFilm()
				}
				w.RequestRedraw()
			})
		}
	}()
}

func (m *mindMapIntro) markShown() {
	if m.shown || m.marker == "" {
		return
	}
	// A full or read-only disk must not turn each animation frame into a write.
	if err := files.WriteFileAtomic(m.marker, []byte("seen"), 0o600); err != nil {
		m.marker = ""
		return
	}
	m.shown = true
}

func (w *Workspace) closeIntroPlayer() {
	m := w.mindMapIntro
	if m == nil || m.player == nil {
		return
	}
	m.theater.Exit()
	m.player.Pause()
	m.player.Close()
	m.player = nil
	m.controls = bui.VideoControlState{}
	m.hovered = time.Time{}
}

// StopMindMapIntro frees this session's resources. An interrupted first preload
// stays on disk for the next launch. All files are outside the notebook.
func (w *Workspace) StopMindMapIntro() {
	m := w.mindMapIntro
	if m == nil {
		return
	}
	m.cancel()
	w.closeIntroPlayer()
	w.mindMapIntro = nil
	if m.shown {
		dir := filepath.Join(w.dataDir, "cache", "mindmap-intro")
		go func() {
			m.download.Lock()
			defer m.download.Unlock()
			cleanIntroCache(dir, "")
		}()
	}
}

// Only remove this campaign's known files. Call with the download lock held
// so an interrupted language change cannot delete the new download.
func cleanIntroCache(dir, keep string) {
	for _, lang := range []model.LanguageMode{model.LangZh, model.LangEn} {
		for _, compatibility := range []bool{false, true} {
			name := localizedIntroFilm(lang, compatibility).file
			if name != keep {
				path := filepath.Join(dir, name)
				_ = os.Remove(path)
				_ = os.Remove(path + ".part")
			}
		}
	}
}

func (w *Workspace) playIntroFilm(c *ui.Context) {
	m := w.mindMapIntro
	if m.path == "" {
		if m.failed {
			w.loadIntroFilm()
		}
		return
	}
	w.openIntroFilm()
	c.Invalidate()
}

func (w *Workspace) openIntroFilm() {
	m := w.mindMapIntro
	player, err := video.Open(m.path)
	if err != nil {
		w.introPlaybackFailed()
		return
	}
	// Cover only Block's current content area. Leave the OS window (including
	// an already fullscreen window) untouched on both entry and exit.
	m.theater = bui.VideoTheaterState{Active: true}
	m.player = player
	player.SetMuted(false).SetLoop(false).Play()
}

// Some native players report missing HEVC support only after playback starts.
func (w *Workspace) introPlaybackFailed() {
	m := w.mindMapIntro
	if !m.compatibility {
		m.compatibility, m.resumePlayback = true, true
		w.loadIntroFilm()
		return
	}
	w.notify(theme.Tr("无法播放思维导图短片", "Unable to play the mind map film"), "error")
}

func (w *Workspace) renderIntroPlayer(c *ui.Context) bool {
	m := w.mindMapIntro
	if m == nil {
		return false
	}
	if m.player == nil {
		if m.lang != theme.Language() {
			w.loadIntroFilm()
		}
		return false
	}
	switch {
	case !m.theater.Active:
		w.closeIntroPlayer()
	case m.player.Err() != nil:
		w.closeIntroPlayer()
		w.introPlaybackFailed()
	case m.player.Ended() && !m.player.Loop():
		w.StopMindMapIntro()
	default:
		bui.ClearWebViewHoles()
		ui.Box(c.Key("workspace-root")).Fill().Background(theme.Ocean().LightboxStageBG())
		bui.RenderVideoTheater(c, m.player, &m.controls, &m.theater, bui.VideoPlayerOptions{
			ID: "mindmap-intro", Label: theme.Tr("思维导图", "Mind Maps"),
		})
		return true
	}
	c.Invalidate()
	return false
}
