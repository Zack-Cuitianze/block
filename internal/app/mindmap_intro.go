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
	"github.com/egoist/mygo/ui/video"
)

// One offer per local profile, independent of notebooks, tabs and app updates.
// Only the primary process arms it, never window activation or a tray restore.
type mindMapIntro struct {
	marker                string
	offer, shown          bool
	lang                  model.LanguageMode
	cancel                context.CancelFunc
	download              sync.Mutex
	failed, compatibility bool
	appeared              time.Time
}

func (w *Workspace) StartMindMapIntro() {
	if w.mindMapIntro != nil || !w.mindMapIntroStarted.CompareAndSwap(false, true) {
		return
	}
	dataDir := w.dataDir
	go func() {
		if w.startup.closed.Load() {
			return
		}
		marker := filepath.Join(dataDir, "mindmap-intro-v1")
		state, err := os.ReadFile(marker)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if files.WriteFileAtomic(marker, []byte("pending"), 0o600) != nil {
				return
			}
		case err != nil || string(state) != "pending":
			return
		}
		intro := &mindMapIntro{marker: marker, offer: err == nil}
		w.RunOnMain(func() {
			if w.startup.closed.Load() || w.mindMapIntro != nil {
				return
			}
			w.mindMapIntro = intro
			if intro.offer {
				w.RequestRedraw()
			}
		})
	}()
}

func (m *mindMapIntro) cancelDownload() {
	if m != nil && m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
}

// Only reached from the play button, or its codec fallback. Do not inspect
// cached video, open a connection, or prepare a player just to show the card.
func (w *Workspace) playIntroFilm() {
	m := w.mindMapIntro
	if m == nil || m.cancel != nil || w.introPlayer != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	lang := theme.Language()
	compatibility := m.compatibility && m.lang == lang
	m.lang, m.failed = lang, false
	film := localizedIntroFilm(lang, compatibility)
	cache := filepath.Join(w.dataDir, "cache", "mindmap-intro")
	go func() {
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
		if ctx.Err() != nil {
			return
		}
		w.RunOnMain(func() {
			if ctx.Err() != nil || w.mindMapIntro != m {
				return
			}
			m.cancelDownload()
			w.RequestRedraw()
			if lang != theme.Language() || w.introPlayer != nil {
				return
			}
			if path == "" {
				m.failed = true
				return
			}
			m.compatibility = compatibility
			player, err := video.Open(path)
			if err != nil {
				w.introPlaybackFailed()
				return
			}
			w.showIntroPlayer(player, mindMapFilm)
		})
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

// StopMindMapIntro releases this session's film on dismissal or quit.
func (w *Workspace) StopMindMapIntro() {
	w.closeIntroPlayer()
	m := w.mindMapIntro
	if m == nil {
		return
	}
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

// Some native players report missing HEVC support only after playback starts.
func (w *Workspace) introPlaybackFailed() {
	m := w.mindMapIntro
	if m == nil || m.lang != theme.Language() {
		return
	}
	if !m.compatibility {
		m.compatibility = true
		w.playIntroFilm()
		return
	}
	m.failed = true
	w.notify(theme.Tr("无法播放思维导图短片", "Unable to play the mind map film"), "error")
}
