package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"block/internal/files"
	"block/internal/theme"
)

const startupSkinCacheVersion = 1

type startupSkinCache struct {
	Version    int                  `json:"version"`
	LightOwner string               `json:"light_owner,omitempty"`
	LightSpec  *theme.ThemeSkinSpec `json:"light_spec,omitempty"`
	DarkOwner  string               `json:"dark_owner,omitempty"`
	DarkSpec   *theme.ThemeSkinSpec `json:"dark_spec,omitempty"`
}

func startupSkinCachePath(appDataDir string) string {
	dir := strings.TrimSpace(appDataDir)
	if dir == "" {
		dir = files.AppDataDir()
	}
	return filepath.Join(dir, "cache", "startup-skin.json")
}

// ApplyCachedStartupSkin restores the last active theme skin from a tiny local
// JSON cache before the full plugin supervisor initializes, avoiding any color
// or glass/solid shell flash on frame 1.
func ApplyCachedStartupSkin(appDataDir string) bool {
	raw, err := os.ReadFile(startupSkinCachePath(appDataDir))
	if err != nil || len(raw) == 0 {
		return false
	}
	var cache startupSkinCache
	if err := json.Unmarshal(raw, &cache); err != nil || cache.Version != startupSkinCacheVersion {
		return false
	}
	var owner string
	var spec *theme.ThemeSkinSpec
	if theme.IsDark() {
		owner, spec = cache.DarkOwner, cache.DarkSpec
	} else {
		owner, spec = cache.LightOwner, cache.LightSpec
	}
	if spec == nil {
		theme.ClearActiveSkin("")
		return true
	}
	theme.SetActiveSkin(owner, spec)
	return true
}

func (s *Supervisor) saveStartupSkinCacheLocked() {
	if s == nil || strings.TrimSpace(s.cfg.AppDataDir) == "" {
		return
	}
	pair := s.displayPrefs().Themes
	cache := startupSkinCache{Version: startupSkinCacheVersion}
	if pair != nil {
		if pair.skins[0] != nil {
			owner, _, _ := strings.Cut(pair.Light, "/")
			if !s.hidden(owner, "themes", "*") {
				spec := *pair.skins[0]
				spec.UI = theme.SkinUI{}
				spec.OfferedUI = theme.SkinUI{}
				cache.LightOwner = owner
				cache.LightSpec = &spec
			}
		}
		if pair.skins[1] != nil {
			owner, _, _ := strings.Cut(pair.Dark, "/")
			if !s.hidden(owner, "themes", "*") {
				spec := *pair.skins[1]
				spec.UI = theme.SkinUI{}
				spec.OfferedUI = theme.SkinUI{}
				cache.DarkOwner = owner
				cache.DarkSpec = &spec
			}
		}
	}
	path := startupSkinCachePath(s.cfg.AppDataDir)
	s.cacheWG.Add(1)
	go func() {
		defer s.cacheWG.Done()
		raw, err := json.Marshal(cache)
		if err != nil {
			files.LogWarnf("plugins: marshal startup skin cache failed: %v", err)
			return
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			files.LogWarnf("plugins: create startup skin cache dir failed: %v", err)
			return
		}
		if err := files.WriteFileAtomic(path, raw, 0o600); err != nil {
			files.LogWarnf("plugins: write startup skin cache failed: %v", err)
		}
	}()
}
