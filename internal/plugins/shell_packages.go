package plugins

import (
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"block/internal/files"
	"block/internal/theme"
)

// Use package metadata for identity so updates and saved presets follow
// the original store package even if its display name changes.
var solidShellID, glassShellID string

//go:embed shells/*
var shellPackages embed.FS

func init() {
	if !theme.SolidShellDefault() {
		return
	}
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
		switch skin.ShellStyle {
		case "solid":
			solidShellID = entry.ID
		case "glass":
			glassShellID = entry.ID
		}
		entry.DownloadURL = "builtin://" + entry.ID
		entry.Verified = true
		RegisterBuiltinCatalogApp(entry, shellPackages, dir)
	}
}

// IsDefaultShell reports whether the catalog item ships preinstalled.
func IsDefaultShell(id string) bool {
	return id != "" && id == solidShellID
}

// Only offer the default once per profile. Keep the marker outside the
// cache and package directories so clearing the cache or uninstalling a
// theme never reinstalls it. A profile with a chosen theme keeps it.
func (s *StoreManager) preinstallShell(installed []InstalledApp) []InstalledApp {
	if !theme.SolidShellDefault() {
		return installed
	}
	marker := filepath.Join(s.DataRoot, ".shell-initialized")
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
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
		app, err := s.installBuiltin(solidShellID, nil, installPolicy{forbidEscalation: true})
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
