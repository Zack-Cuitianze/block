package updater

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"block/internal/updater/bpatch"
	"golang.org/x/sys/unix"
)

const deltaBasePrefix = ".delta-base-"

func macDeltaBasePath(dataDir string) string {
	return filepath.Join(updatesRoot(dataDir), deltaBasePrefix+strconv.Itoa(os.Getpid()))
}

func (bases deltaBases) addRunningMacBundle(dataDir string) {
	if dataDir == "" {
		return
	}
	base := macDeltaBasePath(dataDir)
	if _, digest, err := bpatch.HashMacBundleBase(base); err == nil {
		bases[digest] = base
	}
}

// A local install can atomically replace Block.app while the old process
// keeps running. Pin its original contents with a copy-on-write clone. The
// clone is input only, never an installation target or a launchable .app.
func pinMacDeltaBase(dataDir, bundle string) {
	if dataDir == "" || strings.Contains(bundle, "/AppTranslocation/") || strings.HasPrefix(bundle, "/Volumes/") {
		return
	}
	root := updatesRoot(dataDir)
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), deltaBasePrefix)
		if !ok || !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(suffix)
		if err == nil && pid > 0 && strconv.Itoa(pid) == suffix && !isProcessAlive(pid) {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
	base := macDeltaBasePath(dataDir)
	// A reused PID must not inherit a stale clone. A filesystem that cannot
	// clone cheaply keeps using the installed bundle without a full copy.
	_ = os.RemoveAll(base)
	if err := unix.Clonefile(bundle, base, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY); err != nil {
		_ = os.RemoveAll(base)
	}
}
