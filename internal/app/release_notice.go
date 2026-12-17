package app

import (
	"errors"
	"os"
	"path/filepath"

	"block/internal/files"
	"block/internal/plugins"
	"github.com/egoist/mygo/ui"
)

// A release opts in with one stable ID. Leave the ID unchanged across builds,
// languages and channels, or return an empty ID for a silent release.
func (w *Workspace) releaseNotice() (string, plugins.ToastRequest) {
	return "", plugins.ToastRequest{}
}

// Claim before drawing, never on dismissal. Atomic creation arbitrates between
// windows and processes. Keep the marker outside settings, cache and sync data.
func claimReleaseNotice(root, id string) bool {
	if root == "" || id == "" || !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
		return false
	}
	dir := filepath.Join(root, "shown-notices")
	if err := os.MkdirAll(dir, 0700); err != nil {
		files.LogErrorf("prepare release notices: %v", err)
		return false
	}
	if err := os.Mkdir(filepath.Join(dir, id), 0700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			files.LogErrorf("record release notice: %v", err)
		}
		return false
	}
	return true
}

// Only the foreground workspace may claim a notice. Wait for a free stack so
// an announcement cannot evict a user message or expire unseen in the queue.
func (h *pluginHostUI) presentReleaseNotice(c *ui.Context) {
	w := h.w
	if h.noticeChecked || !c.WindowActive() || w.Window() == nil || w.Plugins() == nil || w.modals.HasActiveModal() || w.HasCollabModalOpen() || w.palette.IsOpen() || h.hasDialog() {
		return
	}
	id, req := w.releaseNotice()
	if id == "" || req.Message == "" {
		h.noticeChecked = true
		if id != "" {
			claimReleaseNotice(w.dataDir, id)
		}
		return
	}
	h.enqueueToast(req, id)
}
