package plugins

import (
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/semver"

	"block/internal/files"
	"block/internal/theme"
)

// Use package metadata for identity so updates and saved presets follow
// the original store package even if its display name changes.
var solidShellID, glassShellID string
var solidShellSeed builtinSeed

//go:embed shells/*
var shellPackages embed.FS

func init() {
	dirs, err := shellPackages.ReadDir("shells")
	if err != nil {
		panic(err)
	}
	for _, pkg := range dirs {
		dir := "shells/" + pkg.Name()
		raw, err := shellPackages.ReadFile(dir + "/manifest.json")
		var manifest struct {
			StoreAppEntry
			Contributes Contributes `json:"contributes"`
		}
		if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.ID != pkg.Name() || len(manifest.Contributes.Themes) == 0 {
			panic("invalid embedded theme: " + dir)
		}
		entry := manifest.StoreAppEntry
		data, err := shellPackages.ReadFile(dir + "/" + manifest.Contributes.Themes[0].File)
		skin, parseErr := theme.ParseThemeSkinJSON(data)
		if err != nil || parseErr != nil {
			panic("invalid embedded theme skin: " + dir)
		}
		entry.DownloadURL = "builtin://" + entry.ID
		entry.Verified = true
		switch skin.ShellStyle {
		case "solid":
			solidShellID = entry.ID
			solidShellSeed = builtinSeed{Entry: entry, FS: shellPackages, Sub: dir}
		case "glass":
			glassShellID = entry.ID
		}
	}
}

// Older profiles recorded initialization even when another theme prevented
// Vellum from installing. Record this once only after Vellum is present.
const shellMarker = ".vellum-initialized"

// Only offer the default once per profile. Keep the marker outside the
// cache and package directories so clearing the cache or uninstalling a
// theme never reinstalls it. A profile with a chosen theme keeps it.
func (s *StoreManager) preinstallShell(installed []InstalledApp) []InstalledApp {
	// Update verified copies before resolving saved light/dark choices,
	// including store installs on macOS.
	entry := solidShellSeed.Entry
	for i, app := range installed {
		m := app.Manifest
		if m.ID != entry.ID || app.Dev || app.NeedsUpdate || !strings.EqualFold(m.Repo, entry.Repo) || semver.Compare("v"+m.Version, "v"+entry.Version) >= 0 {
			continue
		}
		source := "catalog-github:" + entry.Repo
		if sourceMatchesInstalled(app.InstallDir, "builtin:"+m.ID, nil) {
			source = "builtin:" + m.ID
		}
		if !sourceMatchesInstalled(app.InstallDir, source, nil) {
			continue
		}
		updated, err := s.installSeed(solidShellSeed, source, &entry, installPolicy{allowReplace: true, enforceSourceMatch: true, forbidEscalation: true})
		if err != nil {
			files.LogErrorf("update bundled shell: %v", err)
		} else {
			installed[i] = *updated
		}
	}
	marker := filepath.Join(s.DataRoot, shellMarker)
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return installed
	}
	install := true
	for _, app := range installed {
		if app.Manifest.ID == solidShellID {
			install = false
			break
		}
	}
	if install {
		app, err := s.installSeed(solidShellSeed, "builtin:"+solidShellID, nil, installPolicy{forbidEscalation: true})
		if err != nil {
			files.LogErrorf("install default appearance: %v", err)
			return installed
		}
		installed = append(installed, *app)
	}
	if err := os.Mkdir(marker, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		files.LogErrorf("record default appearance: %v", err)
	}
	return installed
}
