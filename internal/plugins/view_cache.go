package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"block/internal/files"
)

const (
	viewCacheDirName      = "view-cache"
	maxViewCacheFileBytes = 512 * 1024
)

type cachedSettingsView struct {
	PluginID      string         `json:"plugin_id"`
	PluginVersion string         `json:"plugin_version"`
	NotebookRoot  string         `json:"notebook_root"`
	Locale        string         `json:"locale"`
	Page          *UIPage        `json:"page"`
	Values        map[string]any `json:"values,omitempty"`
}

var viewCacheLocks sync.Map // cachePath -> *sync.Mutex

func viewCacheFileLock(path string) *sync.Mutex {
	mu, _ := viewCacheLocks.LoadOrStore(path, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func (s *Supervisor) settingsViewCachePath(pluginID string) string {
	if s == nil || s.store == nil || strings.TrimSpace(s.store.CacheRoot) == "" || strings.TrimSpace(pluginID) == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(pluginID))
	for _, r := range pluginID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	name := b.String()
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return filepath.Join(s.store.CacheRoot, viewCacheDirName, name+".json")
}

// loadCachedSettingsView returns the last cleanly rendered Settings page for
// pluginID when its version, notebook root, and locale match, enabling 0ms
// first-frame display on cold app launch or while a background sync runs.
func (s *Supervisor) loadCachedSettingsView(pluginID, pluginVersion, nbRoot, locale string) (*UIPage, map[string]any, bool) {
	path := s.settingsViewCachePath(pluginID)
	if path == "" {
		return nil, nil, false
	}
	mu := viewCacheFileLock(path)
	mu.Lock()
	raw, err := os.ReadFile(path)
	mu.Unlock()
	if err != nil || len(raw) == 0 || len(raw) > maxViewCacheFileBytes {
		return nil, nil, false
	}
	var snap cachedSettingsView
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, nil, false
	}
	if snap.PluginID != pluginID ||
		snap.PluginVersion != pluginVersion ||
		cleanNotebookKey(snap.NotebookRoot) != cleanNotebookKey(nbRoot) ||
		normalizeLocale(snap.Locale) != normalizeLocale(locale) ||
		snap.Page == nil {
		return nil, nil, false
	}
	vals := snap.Values
	if vals == nil {
		vals = map[string]any{}
	}
	return snap.Page, vals, true
}

func (s *Supervisor) saveCachedSettingsViewAsync(pluginID, pluginVersion, nbRoot, locale string, page *UIPage, values map[string]any) {
	if s == nil || page == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	path := s.settingsViewCachePath(pluginID)
	if path == "" {
		return
	}
	// Snapshot values before spawning so caller mutations cannot race with json.Marshal.
	valCopy := make(map[string]any, len(values))
	for k, v := range values {
		valCopy[k] = v
	}
	snap := cachedSettingsView{
		PluginID:      pluginID,
		PluginVersion: pluginVersion,
		NotebookRoot:  nbRoot,
		Locale:        normalizeLocale(locale),
		Page:          page,
		Values:        valCopy,
	}
	s.cacheWG.Add(1)
	go func() {
		defer s.cacheWG.Done()
		raw, err := json.Marshal(snap)
		if err != nil || len(raw) == 0 || len(raw) > maxViewCacheFileBytes {
			return
		}
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			files.LogWarnf("plugins: create view cache dir failed: %v", err)
			return
		}
		mu := viewCacheFileLock(path)
		mu.Lock()
		defer mu.Unlock()
		if err := files.WriteFileAtomic(path, raw, 0o600); err != nil {
			files.LogWarnf("plugins: write view cache failed (%s): %v", pluginID, err)
		}
	}()
}

func (s *Supervisor) deleteCachedSettingsView(pluginID string) {
	path := s.settingsViewCachePath(pluginID)
	if path == "" {
		return
	}
	mu := viewCacheFileLock(path)
	mu.Lock()
	_ = os.Remove(path)
	mu.Unlock()
}
