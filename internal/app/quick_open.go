package app

import "block/internal/model"

// OpenQuickOpen takes an immutable snapshot of the already scanned workspace tree.
func (w *Workspace) OpenQuickOpen() {
	if w.modals.IsSettingsOpen() || w.exportCtrl.IsOpen() || w.IsPageHistoryOpen() || w.hasActivePluginModal() || w.HasCollabModalOpen() {
		return
	}
	w.mu.RLock()
	root := w.state.Folder
	revision := w.entriesRevision
	recent := w.recentNotes.CandidatesDesc()
	entries := quickOpenEntries(w.entries)
	w.mu.RUnlock()
	w.palette.Close()
	w.modals.OpenQuickOpen(root, entries, recent, func() {
		w.mu.RLock()
		nextRoot, nextRevision := w.state.Folder, w.entriesRevision
		if nextRoot == root && nextRevision == revision {
			w.mu.RUnlock()
			return
		}
		nextEntries := quickOpenEntries(w.entries)
		nextRecent := w.recentNotes.CandidatesDesc()
		w.mu.RUnlock()
		revision = nextRevision
		w.modals.UpdateQuickOpen(nextRoot, nextEntries, nextRecent)
	})
}

// Caller holds w.mu while copying the tree; the picker owns the returned slice.
func quickOpenEntries(tree []model.FileEntry) []model.FileEntry {
	var entries []model.FileEntry
	var collect func([]model.FileEntry)
	collect = func(nodes []model.FileEntry) {
		for _, entry := range nodes {
			if entry.IsDir {
				collect(entry.Children)
			} else {
				entries = append(entries, entry)
			}
		}
	}
	collect(tree)
	return entries
}

// recentNotePaths lists recently opened notes, newest first.
func (w *Workspace) recentNotePaths() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.recentNotes.CandidatesDesc()
}
