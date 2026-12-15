package editor

import (
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"block/internal/files"
)

// foldMemory keeps folded headings per note for the app's lifetime, so a note
// reopened after its session was evicted (tab switch, preview replace, reload)
// shows the same folds. Block IDs are regenerated on parse, so headings are
// keyed by level + text + occurrence instead.
var foldMemory = struct {
	sync.Mutex
	byPath map[string]map[string]bool
}{byPath: make(map[string]map[string]bool)}

func foldMemoryKey(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

// headingFoldKeys returns a stable key for every heading index in the doc.
func (s *Session) headingFoldKeys(fn func(idx int, key string)) {
	if s.doc == nil {
		return
	}
	seen := make(map[string]int)
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if !b.Kind.IsHeading() {
			continue
		}
		base := strconv.Itoa(int(b.Kind)) + "\x00" + b.PlainText()
		n := seen[base]
		seen[base] = n + 1
		fn(i, base+"\x00"+strconv.Itoa(n))
	}
}

// rememberFolds snapshots the current folded headings for this note in memory
// and persists them to the per-note UI view state store.
func (s *Session) rememberFolds() {
	path := foldMemoryKey(s.notePath)
	if path == "" || s.doc == nil {
		return
	}
	var keys map[string]bool
	var sortedKeys []string
	if len(s.folded) > 0 {
		keys = make(map[string]bool, len(s.folded))
		s.headingFoldKeys(func(idx int, key string) {
			if s.folded[s.doc.Blocks[idx].ID] {
				keys[key] = true
				sortedKeys = append(sortedKeys, key)
			}
		})
		slices.Sort(sortedKeys)
	}
	foldMemory.Lock()
	if len(keys) == 0 {
		delete(foldMemory.byPath, path)
	} else {
		foldMemory.byPath[path] = keys
	}
	foldMemory.Unlock()

	if s.persistsViewState() {
		files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
			nv.FoldedHeadings = sortedKeys
		})
	}
}

// restoreFolds replaces the folded set with what was remembered for this note,
// falling back to persisted UI state on a fresh app launch.
func (s *Session) restoreFolds() {
	clear(s.folded)
	path := foldMemoryKey(s.notePath)
	if path == "" {
		return
	}
	foldMemory.Lock()
	keys, ok := foldMemory.byPath[path]
	foldMemory.Unlock()
	if !ok && s.persistsViewState() {
		if persisted := files.GetNoteViewState(s.notePath).FoldedHeadings; len(persisted) > 0 {
			loaded := make(map[string]bool, len(persisted))
			for _, k := range persisted {
				if k != "" {
					loaded[k] = true
				}
			}
			if len(loaded) > 0 {
				foldMemory.Lock()
				if existing, exists := foldMemory.byPath[path]; exists {
					keys = existing
				} else {
					foldMemory.byPath[path] = loaded
					keys = loaded
				}
				foldMemory.Unlock()
			}
		}
	}
	if len(keys) == 0 {
		return
	}
	s.headingFoldKeys(func(idx int, key string) {
		if keys[key] {
			s.folded[s.doc.Blocks[idx].ID] = true
		}
	})
}

func moveFoldMemory(oldPath, newPath string) {
	oldKey, newKey := foldMemoryKey(oldPath), foldMemoryKey(newPath)
	if oldKey == "" || newKey == "" || oldKey == newKey {
		return
	}
	foldMemory.Lock()
	if keys, ok := foldMemory.byPath[oldKey]; ok {
		foldMemory.byPath[newKey] = keys
		delete(foldMemory.byPath, oldKey)
	}
	foldMemory.Unlock()
}
