package plugins

import (
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"block/internal/files"
	"golang.org/x/mod/semver"
)

// The editor and transport stay native. Only this bundled package can
// activate them. Sharing still requires an explicit action in the editor.
//
//go:embed collaboration
var collaborationFiles embed.FS

var collaborationEntry StoreAppEntry

func init() {
	raw, err := collaborationFiles.ReadFile("collaboration/manifest.json")
	if err != nil || json.Unmarshal(raw, &collaborationEntry) != nil || collaborationEntry.ID == "" {
		panic("invalid collaboration package")
	}
	collaborationEntry.DownloadURL = "builtin://" + collaborationEntry.ID
	collaborationEntry.Verified = true
	RegisterBuiltinCatalogApp(collaborationEntry, collaborationFiles, "collaboration")
}

func CollaborationEntry() StoreAppEntry { return collaborationEntry }

// Install once per profile. The marker survives removal, and the store count
// distinguishes an earlier manual uninstall when upgrading an existing profile.
func (s *StoreManager) preinstallCollaboration(apps []InstalledApp) []InstalledApp {
	entry := collaborationEntry
	marker := filepath.Join(s.DataRoot, ".preinstalled-"+entry.ID)
	index := -1
	for i, app := range apps {
		if app.Manifest.ID == entry.ID {
			index = i
			break
		}
	}
	if index < 0 {
		if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
			return apps
		}
		if _, err := os.Lstat(filepath.Join(s.AppsRoot, entry.ID)); !errors.Is(err, os.ErrNotExist) {
			return apps
		}
		counts := s.StoreInstallCounts()
		if counts == nil || counts[entry.ID] > 0 || !s.IsEnabled(entry.ID) {
			return apps
		}
	}
	// Refresh only verified older bundled copies. The installer preserves
	// disabled state on replacement and refuses changes of origin or permissions.
	if index < 0 || (apps[index].nativeCollaboration && !apps[index].Dev && !apps[index].NeedsUpdate &&
		semver.Compare("v"+apps[index].Manifest.Version, "v"+entry.Version) < 0) {
		app, err := s.installBuiltin(entry.ID, &entry, installPolicy{forbidEscalation: true})
		if err != nil {
			files.LogErrorf("preinstall collaboration: %v", err)
			return apps
		}
		if index < 0 {
			apps = append(apps, *app)
		} else {
			apps[index] = *app
		}
	}
	if err := os.Mkdir(marker, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		files.LogErrorf("record preinstalled collaboration: %v", err)
	}
	return apps
}

func (s *Supervisor) CollaborationEnabled() bool {
	if s == nil {
		return false
	}
	app, ok := s.GetInstalled(collaborationEntry.ID)
	return ok && app.Enabled && app.nativeCollaboration && !app.Dev
}

func isNativeCollaboration(id, dir string) bool {
	return id == collaborationEntry.ID && sourceMatchesInstalled(dir, "builtin:"+id, nil)
}
