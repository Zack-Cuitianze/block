package plugins

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"block/internal/files"
)

// Early Ocean releases named this scene without shipping its tracks.
//
//go:embed scenes/*.scene.json
var bundledScenes embed.FS

// Retired built-in palettes and the store theme that replaced each. The list
// belongs to the host, so a downloaded theme cannot opt itself into a migration.
//
//go:embed scenes/legacy-themes.json
var legacyThemesJSON []byte

type legacyTheme struct {
	ID     string `json:"id"`
	Legacy string `json:"legacy_palette"`
	Preset string `json:"preset"`
}

// migrateLegacyTheme gives a profile that used a retired built-in palette
// its store theme once. Offline profiles retry on the next launch. The marker
// lives outside the package so uninstalling never reinstalls it.
func (s *Supervisor) migrateLegacyTheme(catalog *StoreIndex) {
	var themes []legacyTheme
	if s.cfg.LegacyPalette == "" || catalog == nil || json.Unmarshal(legacyThemesJSON, &themes) != nil {
		return
	}
	var def legacyTheme
	for _, t := range themes {
		if t.Legacy == s.cfg.LegacyPalette {
			def = t
		}
	}
	if def.ID == "" {
		return
	}
	marker := filepath.Join(s.store.DataRoot, ".preinstalled-"+def.ID)
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return
	}
	if _, err := os.Lstat(filepath.Join(s.store.AppsRoot, def.ID)); !errors.Is(err, os.ErrNotExist) {
		return
	}
	if pair := s.displayPrefs().Themes; pair != nil {
		for _, key := range []string{pair.Light, pair.Dark} {
			if id, _, _ := strings.Cut(key, "/"); id != "" && id != solidShellID && id != glassShellID {
				return
			}
		}
	}
	for _, entry := range catalog.Apps {
		if entry.ID != def.ID || !entry.Verified || !IsOfficialRepo(entry.Repo) {
			continue
		}
		s.mu.Lock()
		if s.stopping || s.installingID != "" || s.storeInstalling[entry.ID] {
			s.mu.Unlock()
			return
		}
		s.storeInstalling[entry.ID] = true
		s.mu.Unlock()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			inst, err := s.store.InstallEntry(ctx, entry)
			if err != nil {
				// Stay quiet: this was not asked for, and the next launch retries.
				files.LogErrorf("migrate legacy theme: %v", err)
				s.mu.Lock()
				delete(s.storeInstalling, entry.ID)
				s.mu.Unlock()
				s.notifyChanged()
				return
			}
			s.finishInstallAsync(entry.ID, inst, nil, func(id string) {
				key := id + "/" + def.Preset
				if err := errors.Join(s.SelectTheme(false, key), s.SelectTheme(true, key)); err != nil {
					files.LogErrorf("migrate legacy theme: %v", err)
				}
				if err := os.Mkdir(marker, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
					files.LogErrorf("record migrated theme: %v", err)
				}
			}, false)
		}()
		return
	}
}
