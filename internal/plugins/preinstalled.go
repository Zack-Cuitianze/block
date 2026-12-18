package plugins

import (
	"context"
	"embed"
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

const (
	legacyOceanPalette = "ocean"
	legacyOceanID      = "block-ocean"
	legacyOceanPreset  = "ocean-salt"
)

// migrateLegacyTheme gives a profile that used the retired built-in ocean
// palette the store theme once. Offline profiles retry on the next launch.
// The marker lives outside the package so uninstalling never reinstalls it.
func (s *Supervisor) migrateLegacyTheme(catalog *StoreIndex) {
	if s.cfg.LegacyPalette != legacyOceanPalette || catalog == nil {
		return
	}
	marker := filepath.Join(s.store.DataRoot, ".preinstalled-"+legacyOceanID)
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return
	}
	if _, err := os.Lstat(filepath.Join(s.store.AppsRoot, legacyOceanID)); !errors.Is(err, os.ErrNotExist) {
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
		if entry.ID != legacyOceanID || !entry.Verified || !IsOfficialRepo(entry.Repo) {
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
				files.LogErrorf("migrate ocean theme: %v", err)
				s.mu.Lock()
				delete(s.storeInstalling, entry.ID)
				s.mu.Unlock()
				s.notifyChanged()
				return
			}
			s.finishInstallAsync(entry.ID, inst, nil, func(id string) {
				key := id + "/" + legacyOceanPreset
				if err := errors.Join(s.SelectTheme(false, key), s.SelectTheme(true, key)); err != nil {
					files.LogErrorf("migrate ocean theme: %v", err)
				}
				if err := os.Mkdir(marker, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
					files.LogErrorf("record migrated theme: %v", err)
				}
			}, false)
		}()
		return
	}
}
