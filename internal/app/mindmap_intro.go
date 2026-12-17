package app

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"block/internal/files"
)

// One offer per local profile, independent of notebooks, tabs and app updates.
// Only the primary process arms it, never window activation or a tray restore.
type mindMapIntro struct {
	marker       string
	offer, shown bool
	failed       bool
	appeared     time.Time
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
		// Earlier versions downloaded the film here. It now streams.
		_ = os.RemoveAll(filepath.Join(dataDir, "cache", "mindmap-intro"))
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
	w.mindMapIntro = nil
}
