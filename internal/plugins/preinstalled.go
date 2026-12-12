package plugins

import (
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"block/internal/files"
	"golang.org/x/mod/semver"
)

// The package directories are unmodified store releases. The index belongs to the
// installer, so downloading a theme cannot opt it into a profile migration.
//
//go:embed preinstalled
var defaultPackages embed.FS

type preinstalledTheme struct {
	ID       string   `json:"id"`
	Legacy   string   `json:"legacy_palette"`
	Preset   string   `json:"preset"`
	Previous string   `json:"previous_preset"`
	Scenes   []string `json:"scenes"`
	entry    StoreAppEntry
}

var defaultThemes []preinstalledTheme
var bundledScenes = map[string]string{}

func init() {
	raw, err := defaultPackages.ReadFile("preinstalled/index.json")
	if err != nil || json.Unmarshal(raw, &defaultThemes) != nil {
		panic("invalid preinstalled theme index")
	}
	for i := range defaultThemes {
		def := &defaultThemes[i]
		dir := "preinstalled/" + def.ID
		data, err := defaultPackages.ReadFile(dir + "/manifest.json")
		if err != nil || json.Unmarshal(data, &def.entry) != nil || def.entry.ID != def.ID || !IsOfficialRepo(def.entry.Repo) {
			panic("invalid preinstalled theme: " + dir)
		}
		def.entry.DownloadURL = "builtin://" + def.ID
		def.entry.Verified = true
		RegisterBuiltinCatalogApp(def.entry, defaultPackages, dir)
		for _, name := range def.Scenes {
			bundledScenes[name] = dir + "/themes/" + name + ".scene.json"
		}
	}
}

// Run before starting any plugin. Respect disabled, local, newer or explicitly
// selected themes. Keep the marker outside the plugin's uninstallable data.
func (s *StoreManager) preinstallThemes(apps []InstalledApp, legacy string, registry *contribRegistry, prefs *displayPreferences) []InstalledApp {
	for _, def := range defaultThemes {
		marker := filepath.Join(s.DataRoot, ".preinstalled-"+def.ID)
		_, markerErr := os.Lstat(marker)
		if markerErr != nil && !errors.Is(markerErr, os.ErrNotExist) {
			continue
		}
		id := def.ID
		migrate := legacy != "" && legacy == def.Legacy && !prefs.Hidden[displayKey(id, "themes", "*")]
		if other := prefs.Preferred["themes"]; other != "" && other != id {
			migrate = false
		}
		index := -1
		for i, a := range apps {
			if a.Manifest.ID == id {
				index = i
				continue
			}
			if a.Enabled && registry.themeSkins[a.Manifest.ID].Enabled && a.Manifest.ID != solidShellID && a.Manifest.ID != glassShellID {
				migrate = false
			}
		}
		// After first install, refresh only older bundled copies. Respect uninstall and store updates.
		if markerErr == nil {
			if index < 0 || semver.Compare("v"+apps[index].Manifest.Version, "v"+def.entry.Version) >= 0 || !sourceMatchesInstalled(apps[index].InstallDir, "builtin:"+id, nil) {
				continue
			}
			migrate = false
		}
		previous := registry.themeSkins[id]
		if previous.ID != "" && previous.ID != def.Previous {
			migrate = false
		}
		fresh := index < 0
		if !fresh {
			old := apps[index]
			migrate = migrate && old.Enabled
			if old.Dev || old.NeedsUpdate || !strings.EqualFold(old.Manifest.Repo, def.entry.Repo) || !sourceMatchesInstalled(old.InstallDir, "catalog-github:"+def.entry.Repo, &def.entry) {
				migrate = false
			} else if semver.Compare("v"+old.Manifest.Version, "v"+def.entry.Version) < 0 {
				updated, err := s.installBuiltin(id, &def.entry, installPolicy{allowReplace: true, forbidEscalation: true})
				if err != nil {
					files.LogErrorf("upgrade preinstalled theme: %v", err)
					continue
				}
				apps[index] = *updated
			}
		} else {
			if _, err := os.Lstat(filepath.Join(s.AppsRoot, id)); !errors.Is(err, os.ErrNotExist) {
				continue
			}
			app, err := s.installBuiltin(id, &def.entry, installPolicy{forbidEscalation: true, startDisabled: !migrate})
			if err != nil {
				files.LogErrorf("preinstall theme: %v", err)
				continue
			}
			index = len(apps)
			apps = append(apps, *app)
		}
		if markerErr == nil {
			continue
		}
		if migrate {
			if _, ok := apps[index].Manifest.Contributes.themeByID(def.Preset); ok {
				for key, st := range registry.themeSkins {
					if st.Enabled {
						st.Enabled = false
						registry.themeSkins[key] = st
					}
				}
				registry.themeSkins[id] = ThemeSkinState{ID: def.Preset, SkinID: def.Preset, Enabled: true}
				registry.saveLocked()
			}
		}
		if err := os.Mkdir(marker, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			files.LogErrorf("record preinstalled theme: %v", err)
		}
	}
	return apps
}
