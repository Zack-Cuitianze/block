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
		// macOS lists Vellum from the store and has no separate glass package.
		if !theme.SolidShellPlatform() {
			continue
		}
		RegisterBuiltinCatalogApp(entry, shellPackages, dir)
	}
}

// IsDefaultShell reports whether the catalog item ships preinstalled.
func IsDefaultShell(id string) bool {
	return theme.SolidShellPlatform() && id != "" && id == solidShellID
}

const (
	shellMarker      = ".shell-initialized"
	glassShellMarker = ".shell-glass-default"
)

// solidShellProfile reports a Windows or Linux profile created while the
// solid layout was the default. It keeps that layout; everyone else starts
// on glass and picks Vellum explicitly.
func solidShellProfile(dataRoot string) bool {
	if !theme.SolidShellPlatform() {
		return false
	}
	if _, err := os.Lstat(filepath.Join(dataRoot, shellMarker)); err != nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(dataRoot, glassShellMarker))
	return errors.Is(err, os.ErrNotExist)
}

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
	// Record the glass default first: a crash in between leaves a fresh profile.
	if err := os.Mkdir(filepath.Join(s.DataRoot, glassShellMarker), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		files.LogErrorf("record default appearance: %v", err)
		return installed
	}
	install := true
	for _, app := range installed {
		m := app.Manifest
		if m.ID == solidShellID || m.ID == glassShellID || (app.Enabled && m.Contributes != nil && len(m.Contributes.Themes) > 0) {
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
