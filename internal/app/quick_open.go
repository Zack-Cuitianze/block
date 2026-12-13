package app

import "block/internal/model"

// OpenQuickOpen takes an immutable snapshot of the already scanned workspace tree.
func (w *Workspace) OpenQuickOpen() {
	if w.modals.IsSettingsOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() || w.hasActivePluginModal() || w.HasCollabModalOpen() {
		return
	}
	w.mu.RLock()
	root := w.state.Folder
	recent := w.recentNotes.CandidatesDesc()
	var entries []model.FileEntry
	var collect func([]model.FileEntry)
	collect = func(tree []model.FileEntry) {
		for _, entry := range tree {
			if entry.IsDir {
				collect(entry.Children)
			} else {
				entries = append(entries, entry)
			}
		}
	}
	collect(w.entries)
	w.mu.RUnlock()
	w.palette.Close()
	w.modals.OpenQuickOpen(root, entries, recent)
}
