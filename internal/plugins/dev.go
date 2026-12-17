package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
)

// DevPluginState describes how a plugin found in the development folder relates
// to what is installed in Block.
type DevPluginState int

const (
	// DevPluginNew is not installed under its manifest ID.
	DevPluginNew DevPluginState = iota
	// DevPluginSynced is installed from the development folder and up to date.
	DevPluginSynced
	// DevPluginChanged is installed from the development folder, and its source
	// changed in a way that waits for an explicit click.
	DevPluginChanged
	// DevPluginConflict shares its ID with a plugin installed from elsewhere.
	DevPluginConflict
	// DevPluginInvalid cannot be installed; Err says why.
	DevPluginInvalid
)

// DevPlugin is one direct child of the development folder that has a manifest.
type DevPlugin struct {
	Dir    string
	Folder string
	ID     string
	Name   LocalizedText
	Icon   DuoIconSpec
	State  DevPluginState
	Err    string
}

const (
	devSourcePrefix  = "dev:"
	devAutoRetryBase = time.Second
	devAutoRetryMax  = 10
)

var errDevNeedsManualClick = errors.New("dev plugin requires manual install")

// DevRoot returns <BlockAppData>/apps-dev, where plugin sources under
// development live. It is never scanned as an installation directory.
func (s *StoreManager) DevRoot() string {
	return filepath.Join(filepath.Dir(s.AppsRoot), "apps-dev")
}

// DevRoot returns the plugin development folder.
func (s *Supervisor) DevRoot() string {
	return s.store.DevRoot()
}

// HostVersion returns the running Block desktop version string.
func (s *Supervisor) HostVersion() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.HostVersion)
}

// PickFile opens the native OS file picker filtered to extensions and delivers
// the chosen path to onPicked.
func (s *Supervisor) PickFile(title string, extensions []string, onPicked func(path string)) {
	if s == nil || !s.CanPickFile() || onPicked == nil {
		return
	}
	s.cfg.PickFile(title, "", extensions, func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		onPicked(p)
		s.notifyChanged()
	})
}

// InstallPastedPluginAsync parses pasted AI plugin output (or a local path/URL),
// writes parsed files into apps-dev/<id>, and triggers the standard dev or
// manual install flow with permission confirmation. Returns true when an async
// installation was started; returns false and invokes onError on parse or
// validation failure so the dialog can stay open with inline feedback.
func (s *Supervisor) InstallPastedPluginAsync(
	raw string,
	onNeedsConfirm func(*StagedPlugin),
	onInstalled func(pluginID string),
	onError func(errMsg string),
) bool {
	if s == nil || s.isStopping() {
		return false
	}
	res, err := ParsePastedPlugin(raw)
	if err != nil {
		if onError != nil {
			onError(err.Error())
		}
		return false
	}
	if res.Kind == PasteKindSource {
		started := s.StageManualInstallAsync(res.Source, onNeedsConfirm, onInstalled)
		if !started && onError != nil {
			if normalizeLocale(s.Locale()) == "en" {
				onError("Another plugin installation is in progress. Please wait and try again.")
			} else {
				onError("当前有其他插件正在安装，请稍候再试")
			}
		}
		return started
	}
	dir, err := s.store.WritePastedPluginToDev(res)
	if err != nil {
		if onError != nil {
			onError(formatStoreError(err, s.Locale()))
		}
		return false
	}
	s.RefreshDevPluginsAsync()
	started := s.StageDevInstallAsync(dir, onNeedsConfirm, onInstalled)
	if !started && onError != nil {
		if normalizeLocale(s.Locale()) == "en" {
			onError("Another plugin installation is in progress. Please wait and try again.")
		} else {
			onError("当前有其他插件正在安装，请稍候再试")
		}
	}
	return started
}

// DevPlugins returns the latest development folder snapshot. It does no I/O.
func (s *Supervisor) DevPlugins() []DevPlugin {
	s.devMu.Lock()
	defer s.devMu.Unlock()
	if len(s.devPlugins) == 0 {
		return nil
	}
	return slices.Clone(s.devPlugins)
}

// RefreshDevPluginsAsync rescans the development folder without installing.
func (s *Supervisor) RefreshDevPluginsAsync() {
	s.triggerDevSync(false, false)
}

// SyncDevPluginsAsync rescans the development folder and reinstalls changed
// plugins that the user already installed from it.
func (s *Supervisor) SyncDevPluginsAsync() {
	s.triggerDevSync(true, false)
}

// StageDevInstallAsync installs or reinstalls the plugin in dir after an
// explicit click. onNeedsConfirm receives the staged package when it needs
// consent, including when it replaces a plugin installed from another source.
func (s *Supervisor) StageDevInstallAsync(dir string, onNeedsConfirm func(*StagedPlugin), onInstalled func(pluginID string)) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	s.mu.Lock()
	if s.stopping || s.storeBusyLocked() {
		s.mu.Unlock()
		return false
	}
	s.installingID = "__dev__"
	s.storeErr = ""
	s.storeNotice = ""
	s.mu.Unlock()
	s.notifyChanged()

	go func() {
		staged, err := s.store.stageDevDirectory(dir)
		if err != nil {
			s.finishInstallAsync("__dev__", nil, err, nil, false)
			return
		}
		needsConfirm := staged.NeedsConfirmation() || (staged.IsUpdate && staged.SourceChanged)
		if !needsConfirm {
			s.mu.Lock()
			stopping := s.stopping
			if stopping {
				s.installingID = ""
				s.replacingID = ""
			}
			s.mu.Unlock()
			if stopping {
				staged.Cleanup()
				return
			}
			var approved []Permission
			if staged.Previous != nil {
				approved = staged.Previous.Permissions
			}
			inst, commitErr := s.store.CommitStagedPlugin(staged, approved)
			s.finishInstallAsync("__dev__", inst, commitErr, onInstalled, staged.IsUpdate)
			return
		}
		s.mu.Lock()
		stopping := s.stopping
		s.installingID = ""
		s.replacingID = ""
		s.mu.Unlock()
		if stopping || onNeedsConfirm == nil {
			staged.Cleanup()
			s.notifyChanged()
			return
		}
		onNeedsConfirm(staged)
		s.notifyChanged()
	}()
	return true
}

// CreateDevPluginAsync writes a minimal runnable plugin into the development
// folder, rescans it, and reveals the new folder in the file manager.
func (s *Supervisor) CreateDevPluginAsync() {
	if s.isStopping() {
		return
	}
	go func() {
		dir, err := s.store.createDevPluginScaffold()
		if err != nil {
			locale := s.Locale()
			title := "创建开发插件失败"
			if normalizeLocale(locale) == "en" {
				title = "Failed to create dev plugin"
			}
			s.NotifyHost(ToastRequest{
				Message: title,
				Body:    formatStoreError(err, locale),
				Tone:    "error",
			})
			return
		}
		s.RefreshDevPluginsAsync()
		revealDevPathInOS(dir)
	}()
}

// OpenDevFolder creates the development folder if needed and opens it.
func (s *Supervisor) OpenDevFolder() {
	dir := s.DevRoot()
	if strings.TrimSpace(dir) == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		locale := s.Locale()
		title := "无法打开开发文件夹"
		if normalizeLocale(locale) == "en" {
			title = "Can't open the development folder"
		}
		s.NotifyHost(ToastRequest{Message: title, Body: formatStoreError(err, locale), Tone: "error"})
		return
	}
	openDevFolderInOS(dir)
}

func (s *Supervisor) isStopping() bool {
	s.mu.RLock()
	stopping := s.stopping
	s.mu.RUnlock()
	return stopping
}

func (s *Supervisor) stopDevRetryTimer() {
	s.devMu.Lock()
	if s.devRetryTimer != nil {
		s.devRetryTimer.Stop()
		s.devRetryTimer = nil
	}
	s.devRetryCount = 0
	s.devMu.Unlock()
}

// triggerDevSync starts a scan, or queues one behind the scan that is running.
// Only an installing scan replaces a pending retry: a plain refresh, such as the
// one after every install, must not drop a reinstall that waits for its turn.
func (s *Supervisor) triggerDevSync(autoInstall, isRetry bool) {
	if s.isStopping() {
		return
	}
	s.devMu.Lock()
	defer s.devMu.Unlock()
	if autoInstall {
		if s.devRetryTimer != nil {
			s.devRetryTimer.Stop()
			s.devRetryTimer = nil
		}
		if !isRetry {
			s.devRetryCount = 0
		}
	}
	if s.devSyncRunning {
		s.devSyncPending = true
		s.devSyncInstall = s.devSyncInstall || autoInstall
		return
	}
	s.devSyncRunning = true
	go s.runDevSyncLoop(autoInstall)
}

func (s *Supervisor) runDevSyncLoop(autoInstall bool) {
	for {
		needRetry := false
		if !s.isStopping() {
			needRetry = s.runDevSyncOnce(autoInstall)
		}
		// ShutdownAll takes devMu while it holds mu, so mu is never taken under devMu.
		stopping := s.isStopping()

		s.devMu.Lock()
		if s.devSyncPending && !stopping {
			autoInstall = s.devSyncInstall || needRetry
			s.devSyncPending = false
			s.devSyncInstall = false
			s.devMu.Unlock()
			continue
		}
		s.devSyncRunning = false
		s.devSyncPending = false
		s.devSyncInstall = false
		switch {
		case stopping:
		case needRetry && s.devRetryCount < devAutoRetryMax:
			s.devRetryCount++
			delay := devAutoRetryBase * time.Duration(min(s.devRetryCount, 5))
			s.devRetryTimer = time.AfterFunc(delay, func() { s.triggerDevSync(true, true) })
		case autoInstall && !needRetry:
			s.devRetryCount = 0
		}
		s.devMu.Unlock()
		return
	}
}

func (s *Supervisor) recordDevPromptedHash(pluginID, dirHash string) {
	if s == nil || pluginID == "" || dirHash == "" {
		return
	}
	s.devMu.Lock()
	if s.devPromptedHashes == nil {
		s.devPromptedHashes = make(map[string]string)
	}
	s.devPromptedHashes[pluginID] = dirHash
	s.devMu.Unlock()
}

func (s *Supervisor) hasDevPromptedHash(pluginID, dirHash string) bool {
	if s == nil || pluginID == "" || dirHash == "" {
		return false
	}
	s.devMu.Lock()
	got := s.devPromptedHashes[pluginID]
	s.devMu.Unlock()
	return got != "" && got == dirHash
}

func (s *Supervisor) clearDevPromptedHash(pluginID string) {
	if s == nil || pluginID == "" {
		return
	}
	s.devMu.Lock()
	delete(s.devPromptedHashes, pluginID)
	s.devMu.Unlock()
}

type devAutoCandidate struct {
	index   int
	dirHash string
}

func (s *Supervisor) runDevSyncOnce(autoInstall bool) bool {
	installedList, _ := s.store.ListInstalled()
	installedByID := make(map[string]InstalledApp, len(installedList))
	for _, app := range installedList {
		installedByID[app.Manifest.ID] = app
	}

	items, candidates := s.store.scanDevPlugins(installedByID)
	needRetry := false
	reinstalledAny := false

	if autoInstall {
		for _, cand := range candidates {
			if s.isStopping() {
				break
			}
			item := &items[cand.index]
			origState := item.State
			err, retryable := s.autoInstallDevPlugin(item.Dir, item.ID, cand.dirHash)
			if retryable {
				needRetry = true
				item.State = origState
				continue
			}
			if errors.Is(err, errDevNeedsManualClick) {
				item.State = origState
				continue
			}
			if err != nil {
				item.State = origState
				item.Err = err.Error()
				continue
			}
			item.State = DevPluginSynced
			item.Err = ""
			reinstalledAny = true
		}
	}

	s.devMu.Lock()
	changed := !reflect.DeepEqual(s.devPlugins, items)
	s.devPlugins = items
	s.devMu.Unlock()

	if changed || reinstalledAny {
		s.notifyChanged()
	}
	return needRetry
}

func (s *Supervisor) autoInstallDevPlugin(dir, id, dirHash string) (error, bool) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return nil, false
	}
	if s.storeBusyLocked() || s.isPluginBusyLocked(id) {
		s.mu.Unlock()
		return nil, true
	}
	s.installingID = "__dev_auto__:" + id
	s.mu.Unlock()

	staged, err := s.store.stageDevDirectory(dir)
	if err != nil {
		s.clearAutoDevInstallLock("")
		return err, false
	}

	isFreshInstall := !staged.IsUpdate
	sourceChanged := staged.IsUpdate && staged.SourceChanged
	needsConfirm := false
	if isFreshInstall {
		needsConfirm = len(SensitivePermissions(staged.Manifest.Permissions)) > 0
	} else if sourceChanged || staged.Previous == nil || len(staged.Added) > 0 || !manifestSecurityEqual(*staged.Previous, staged.Manifest) {
		needsConfirm = true
	}

	if needsConfirm {
		s.clearAutoDevInstallLock("")
		if dirHash == "" {
			if h, hashErr := hashDevContent(dir); hashErr == nil {
				dirHash = h
			}
		}
		if s.cfg.OnPermissionPrompt != nil && !s.hasDevPromptedHash(id, dirHash) {
			s.recordDevPromptedHash(id, dirHash)
			openAfterConfirm := isFreshInstall || sourceChanged
			s.cfg.OnPermissionPrompt(staged, sourceChanged, func(installedID string) {
				s.clearDevPromptedHash(installedID)
				s.notifyPluginAutoInstalled(installedID, openAfterConfirm)
			})
		} else {
			staged.Cleanup()
		}
		return errDevNeedsManualClick, false
	}

	var approved []Permission
	if staged.Previous != nil {
		approved = staged.Previous.Permissions
	}
	inst, commitErr := s.store.CommitStagedPlugin(staged, approved)
	if commitErr != nil {
		s.clearAutoDevInstallLock(id)
		if errors.Is(commitErr, errPluginActiveTask) {
			return nil, true
		}
		return commitErr, false
	}

	installedList, _ := s.store.ListInstalled()
	s.mu.Lock()
	prevReplacing := s.replacingID
	s.installingID = ""
	s.replacingID = ""
	langSnap := s.applyInstalledLocked(inst, installedList)
	var reloadTargets []viewKey
	if prevReplacing != "" && (inst == nil || prevReplacing != inst.Manifest.ID) {
		reloadTargets = s.recoverViewsAfterReplaceLocked(prevReplacing)
	}
	langSeq := NextLanguageSyncSeq()
	ignoredDirsChanged := s.refreshIgnoredDirsLocked()
	s.mu.Unlock()

	s.clearDevPromptedHash(inst.Manifest.ID)
	s.notifyIgnoredDirsChanged(ignoredDirsChanged)
	for _, k := range reloadTargets {
		go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
	}
	s.syncActiveLanguagesAndViewers(langSnap, langSeq)
	s.warmupPluginAsync(inst.Manifest.ID)
	if inst.Manifest.HasSurface(SurfaceSettingsPage) {
		s.ReloadPluginViewAsync(inst.Manifest.ID)
	}
	s.notifyMenubarChanged()
	s.notifySystemEventSubscribersChanged()
	if isFreshInstall {
		s.notifyPluginAutoInstalled(inst.Manifest.ID, true)
	}
	return nil, false
}

func (s *Supervisor) clearAutoDevInstallLock(failedID string) {
	s.mu.Lock()
	prevReplacing := s.replacingID
	s.installingID = ""
	s.replacingID = ""
	var reloadTargets []viewKey
	if prevReplacing != "" {
		reloadTargets = s.recoverViewsAfterReplaceLocked(prevReplacing)
	} else if failedID != "" {
		reloadTargets = s.recoverViewsAfterReplaceLocked(failedID)
	}
	s.mu.Unlock()
	for _, k := range reloadTargets {
		go s.reloadSurfaceViewForNotebookAsync(k.pluginID, k.notebookRoot, k.surface)
	}
	s.notifyChanged()
}

func isDevInstalled(dir, id string) bool {
	if dir == "" || id == "" {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	want := installSourceRecord(devSourcePrefix + id)
	raw, err := readPluginFile(root, installSourceFile, int64(len(want)+16))
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(raw)) == want
}

func isDevSkippedEntry(name string, isDir bool) bool {
	switch name {
	case "node_modules", ".git", "__pycache__", ".venv", ".next":
		return true
	case ".DS_Store", installSourceFile, localTrackFile: // skip Block install metadata if an installed plugin is copied as a start
		return !isDir
	default:
		return false
	}
}

func stringSliceSetEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	ac := slices.Clone(a)
	bc := slices.Clone(b)
	sort.Strings(ac)
	sort.Strings(bc)
	return slices.Equal(ac, bc)
}

// manifestSecurityEqual reports whether updating an installed dev plugin from a
// to b stays within the previously approved security boundary: no new sensitive
// permissions, and unchanged network_domains / exec_allowlist. Changes to
// contributes, surfaces, entry, or metadata hot-reload seamlessly.
func manifestSecurityEqual(a, b Manifest) bool {
	if len(AddedSensitivePermissions(a.Permissions, b.Permissions)) > 0 {
		return false
	}
	if !stringSliceSetEqual(a.NetworkDomains, b.NetworkDomains) {
		return false
	}
	if !stringSliceSetEqual(a.ExecAllowlist, b.ExecAllowlist) {
		return false
	}
	return true
}

func (s *StoreManager) scanDevPlugins(installedByID map[string]InstalledApp) ([]DevPlugin, []devAutoCandidate) {
	devRoot := s.DevRoot()
	entries, err := os.ReadDir(devRoot)
	if err != nil {
		return nil, nil
	}

	type scanned struct {
		item     DevPlugin
		manifest *Manifest
	}
	var list []scanned
	idCounts := make(map[string]int)

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		dir := filepath.Join(devRoot, name)
		if _, err := os.Lstat(filepath.Join(dir, "manifest.json")); errors.Is(err, os.ErrNotExist) {
			continue
		}
		m, _, err := LoadManifestLenient(dir)
		if err != nil {
			list = append(list, scanned{
				item: DevPlugin{
					Dir:    dir,
					Folder: name,
					State:  DevPluginInvalid,
					Err:    err.Error(),
				},
			})
			continue
		}
		idCounts[m.ID]++
		list = append(list, scanned{
			item: DevPlugin{
				Dir:    dir,
				Folder: name,
				ID:     m.ID,
				Name:   m.Name,
				Icon:   m.Icon,
			},
			manifest: m,
		})
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].item.Folder < list[j].item.Folder
	})

	out := make([]DevPlugin, len(list))
	var autoCandidates []devAutoCandidate
	s.stateMu.Lock()
	dismissed := s.loadDevDismissed()
	s.stateMu.Unlock()

	for i, sc := range list {
		item := sc.item
		if sc.manifest == nil {
			out[i] = item
			continue
		}
		if idCounts[sc.manifest.ID] > 1 {
			item.State = DevPluginInvalid
			item.Err = fmt.Sprintf("duplicate plugin id %q", sc.manifest.ID)
			out[i] = item
			continue
		}
		devHash, err := hashDevContent(item.Dir)
		if err != nil {
			item.State = DevPluginInvalid
			item.Err = err.Error()
			out[i] = item
			continue
		}
		inst, ok := installedByID[sc.manifest.ID]
		if !ok {
			item.State = DevPluginNew
			out[i] = item
			if dismissed[sc.manifest.ID] == devHash {
				continue
			}
			autoCandidates = append(autoCandidates, devAutoCandidate{index: i, dirHash: devHash})
			continue
		}
		if !inst.Dev {
			item.State = DevPluginConflict
			out[i] = item
			autoCandidates = append(autoCandidates, devAutoCandidate{index: i, dirHash: devHash})
			continue
		}
		instHash, err := hashDevContent(inst.InstallDir)
		if err == nil && devHash == instHash {
			item.State = DevPluginSynced
			out[i] = item
			continue
		}
		item.State = DevPluginChanged
		out[i] = item
		autoCandidates = append(autoCandidates, devAutoCandidate{index: i, dirHash: devHash})
	}

	return out, autoCandidates
}

func (s *StoreManager) stageDevDirectory(dir string) (*StagedPlugin, error) {
	cleanDir := filepath.Clean(dir)
	cleanRoot := filepath.Clean(s.DevRoot())
	base := filepath.Base(cleanDir)
	if cleanDir == cleanRoot || filepath.Dir(cleanDir) != cleanRoot || base == "" || strings.HasPrefix(base, ".") {
		return nil, errors.New("dev plugin must be a direct child of the development folder")
	}
	info, err := os.Lstat(cleanDir)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, errors.New("dev plugin directory must not be a symlink")
	}
	m, _, err := LoadManifestLenient(cleanDir)
	if err != nil {
		return nil, err
	}
	expectedID := m.ID
	source := devSourcePrefix + expectedID

	if err := s.EnsureDirs(); err != nil {
		return nil, err
	}
	stagingDir, err := os.MkdirTemp(s.CacheRoot, "stage-dev-*")
	if err != nil {
		return nil, err
	}
	s.registerStageDir(stagingDir)
	realStaging, err := filepath.EvalSymlinks(stagingDir)
	if err != nil {
		s.unregisterStageDir(stagingDir)
		_ = os.RemoveAll(stagingDir)
		return nil, err
	}
	if rel, err := filepath.Rel(cleanDir, realStaging); err == nil && filepath.IsLocal(rel) {
		s.unregisterStageDir(stagingDir)
		_ = os.RemoveAll(stagingDir)
		return nil, errors.New("plugin source contains the installation staging directory")
	}
	pluginRoot := filepath.Join(stagingDir, "candidate")
	if err := copyDevDirRecursive(cleanDir, pluginRoot); err != nil {
		s.unregisterStageDir(stagingDir)
		_ = os.RemoveAll(stagingDir)
		return nil, err
	}
	staged, err := s.finalizeStagedPlugin(stagingDir, pluginRoot, source, nil)
	if err != nil {
		return nil, err
	}
	if staged.Manifest.ID != expectedID {
		staged.Cleanup()
		return nil, fmt.Errorf("staged dev plugin id %q does not match expected %q", staged.Manifest.ID, expectedID)
	}
	return staged, nil
}

func copyDevDirRecursive(src, dst string) error {
	source, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	target, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer target.Close()
	budget := packageBudget{paths: make(map[string]struct{})}
	return fs.WalkDir(source.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != "." && isDevSkippedEntry(entry.Name(), entry.IsDir()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name, err := budget.addPath(path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return target.MkdirAll(name, 0o755)
		}
		in, info, err := openPluginFile(source, name)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := budget.addFile(name, info.Size()); err != nil {
			return err
		}
		return writePackageFile(target, name, in, info.Size(), info.Mode())
	})
}

// hashDevContent digests what a development install copies, within the package
// limits, so a source folder and its installed copy compare equal.
func hashDevContent(dir string) (string, error) {
	h := sha256.New()
	budget := packageBudget{paths: make(map[string]struct{})}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if isDevSkippedEntry(d.Name(), d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if _, err := budget.addPath(slashRel); err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin package must not contain symlinks (%s)", slashRel)
		}
		if d.IsDir() {
			fmt.Fprintf(h, "D:%d:%s\n", len(slashRel), slashRel)
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("plugin package contains unsupported entry %s", slashRel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := budget.addFile(slashRel, info.Size()); err != nil {
			return err
		}
		execBit := 0
		if info.Mode().Perm()&0o111 != 0 {
			execBit = 1
		}
		fmt.Fprintf(h, "F:%d:%s:%d:%d\n", len(slashRel), slashRel, execBit, info.Size())
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *StoreManager) createDevPluginScaffold() (string, error) {
	devRoot := s.DevRoot()
	if err := os.MkdirAll(devRoot, 0o755); err != nil {
		return "", err
	}

	taken := make(map[string]bool)
	if installed, err := s.ListInstalled(); err == nil {
		for _, app := range installed {
			taken[app.Manifest.ID] = true
		}
	}
	if cat := s.LoadCachedOrSeedCatalog(); cat != nil {
		for _, app := range cat.Apps {
			taken[app.ID] = true
		}
	}

	// Another folder may already use the ID in its manifest.
	inDev, _ := s.scanDevPlugins(nil)
	for _, p := range inDev {
		taken[p.ID] = true
	}

	pluginID := ""
	for n := 1; n <= 999; n++ {
		cand := "my-plugin"
		if n > 1 {
			cand = fmt.Sprintf("my-plugin-%d", n)
		}
		if taken[cand] {
			continue
		}
		if _, err := os.Lstat(filepath.Join(devRoot, cand)); err == nil {
			continue
		}
		pluginID = cand
		break
	}
	if pluginID == "" {
		return "", errors.New("no available plugin id in development folder")
	}

	tmpDir, err := os.MkdirTemp(devRoot, ".creating-*")
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	manifestBytes, err := buildDevScaffoldManifest(pluginID)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "main.js"), []byte(devScaffoldMainJS), 0o644); err != nil {
		return "", err
	}

	finalDir := filepath.Join(devRoot, pluginID)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		return "", err
	}
	cleanup = false
	return finalDir, nil
}

func buildDevScaffoldManifest(pluginID string) ([]byte, error) {
	m := Manifest{
		App:           "blockmd",
		SchemaVersion: 1,
		ID:            pluginID,
		Category:      CategoryTools,
		Name: LocalizedText{
			Zh: "我的插件",
			En: "My plugin",
		},
		Version: "0.1.0",
		Author:  "Block Developer",
		Summary: LocalizedText{
			Zh: "在本地开发目录中创建的示例插件",
			En: "Starter plugin created in the local development folder",
		},
		Entry: EntrySpec{
			JS: "main.js",
		},
		Surfaces: []Surface{SurfaceSettingsPage},
		Icon: DuoIconSpec{
			ViewBox:     "0 0 24 24",
			FillPaths:   []string{"M5 7a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V7Z"},
			StrokePaths: []string{"M5 7a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V7Z"},
			AccentPaths: []string{"M9 12h6", "M12 9v6"},
		},
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

const devScaffoldMainJS = `import { serve } from '/runtime/block-sdk.js';

let locale = 'zh';

function isEn() {
  return String(locale || '').toLowerCase().startsWith('en');
}

function tr(zh, en) {
  return isEn() ? en : zh;
}

function buildPage() {
  return {
    title: tr('我的插件', 'My Plugin'),
    cards: [
      {
        id: 'overview',
        title: tr('开始开发', 'Getting Started'),
        items: [
          {
            kind: 'kv',
            rows: [
              {
                label: tr('状态', 'Status'),
                value: tr('已就绪，修改 main.js 后会自动重装', 'Ready. Edit main.js to reload automatically'),
              },
            ],
          },
        ],
      },
    ],
  };
}

serve((method, params) => {
  if (method === 'plugin.initialize') {
    locale = String(params?.locale || 'zh');
    return { ready: true };
  }
  if (method === 'plugin.render') {
    return { page: buildPage(), values: {} };
  }
  if (method === 'plugin.event') {
    if (params?.event === 'locale.changed' && params.locale) {
      locale = String(params.locale);
      return { handled: true };
    }
    return { handled: false };
  }
  if (method === 'plugin.shutdown') {
    return { ok: true };
  }
  throw new Error(tr('不支持的方法: ' + method, 'Unsupported method: ' + method));
});
`

func openDevFolderInOS(dir string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-a", "Finder", dir)
	case "windows":
		cmd = exec.Command("explorer.exe", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

func revealDevPathInOS(dir string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", dir)
	case "windows":
		cmd = exec.Command("explorer.exe", "/select,"+dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// 用户亲手卸载的开发插件记在 dev-dismissed.json（id → 卸载时的源码哈希）：
// 开发目录同步不再把它当新插件自动装回来，直到源码再改动或用户手动安装。
func (s *StoreManager) devDismissedPath() string {
	return filepath.Join(s.CacheRoot, "dev-dismissed.json")
}

func (s *StoreManager) loadDevDismissed() map[string]string {
	out := map[string]string{}
	if raw, err := os.ReadFile(s.devDismissedPath()); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = map[string]string{}
	}
	return out
}

func (s *StoreManager) saveDevDismissed(m map[string]string) {
	if len(m) == 0 {
		_ = os.Remove(s.devDismissedPath())
		return
	}
	if raw, err := json.MarshalIndent(m, "", "  "); err == nil {
		_ = os.MkdirAll(s.CacheRoot, 0o755)
		_ = os.WriteFile(s.devDismissedPath(), raw, 0o644)
	}
}

// dismissDevSource remembers the current dev source of pluginID so the dev sync
// leaves it uninstalled.
func (s *StoreManager) dismissDevSource(pluginID string) {
	entries, err := os.ReadDir(s.DevRoot())
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(s.DevRoot(), e.Name())
		m, _, err := LoadManifestLenient(dir)
		if err != nil || m.ID != pluginID {
			continue
		}
		h, err := hashDevContent(dir)
		if err != nil {
			return
		}
		s.stateMu.Lock()
		d := s.loadDevDismissed()
		d[pluginID] = h
		s.saveDevDismissed(d)
		s.stateMu.Unlock()
		return
	}
}

func (s *StoreManager) clearDevDismissed(pluginID string) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	d := s.loadDevDismissed()
	if _, ok := d[pluginID]; ok {
		delete(d, pluginID)
		s.saveDevDismissed(d)
	}
}
