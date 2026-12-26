package updater

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"block/internal/files"
)

const (
	maxUpdateBytes     int64 = 2 << 30
	macBundleID              = "dev.eachann.block"
	macLegacyID              = "com.block.notes"
	macLegacyThinklyID       = "dev.eachann.thinkly-fast"
	stageDirPrefix           = ".block-update-"
	lsregisterBinary         = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
)

var (
	stageDirPattern    = regexp.MustCompile(`^\.block-update-[0-9a-fA-F]+$`)
	lsregisterSuffixRe = regexp.MustCompile(`\s+\(0x[0-9a-fA-F]+\)\s*$`)
)

func markMacNeverIndex(dir string) {
	if runtime.GOOS != "darwin" || dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, ".metadata_never_index"), nil, 0o600)
}

// VerifiedRecord persists a verified, staged update in <dataDir>/app-updates/ready.json.
type VerifiedRecord struct {
	Version        string         `json:"version"`
	Tag            string         `json:"tag"`
	AssetName      string         `json:"asset_name"`
	DownloadURL    string         `json:"download_url"`
	SHA256         string         `json:"sha256"`
	Size           int64          `json:"size"`
	ArchivePath    string         `json:"archive_path"`
	PublishedAt    string         `json:"published_at,omitempty"`
	ReleaseURL     string         `json:"release_url,omitempty"`
	Channel        string         `json:"channel,omitempty"`
	ReleaseChannel ReleaseChannel `json:"release_channel,omitempty"`
	InPlace        bool           `json:"in_place"`
	ApplyMode      string         `json:"apply_mode,omitempty"`
	DeltaAssetName string         `json:"delta_asset_name,omitempty"`
	DeltaSHA256    string         `json:"delta_sha256,omitempty"`
	TargetSHA256   string         `json:"target_sha256,omitempty"`
	deltaVerified  bool           // Fresh download only. A persisted stage always requires revalidation.
}

// EffectiveReleaseChannel returns the normalized release channel associated with this staged record.
func (r VerifiedRecord) EffectiveReleaseChannel() ReleaseChannel {
	return NormalizeReleaseChannel(string(r.ReleaseChannel))
}

type installStageRecord struct {
	Path        string `json:"path"`
	FromVersion string `json:"from_version,omitempty"`
	Version     string `json:"version"`
}

func updatesRoot(dataDir string) string {
	return filepath.Join(dataDir, "app-updates")
}

func readyRecordPath(dataDir string) string {
	return filepath.Join(updatesRoot(dataDir), "ready.json")
}

// A restart that brings the same Windows binary back must not keep offering
// the same swap. Use the full installer until a different build starts.
func windowsDeltaFailed(dataDir, runningVersion string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	raw, err := os.ReadFile(readyRecordPath(dataDir) + ".delta-attempt")
	return err == nil && strings.TrimSpace(string(raw)) == runningVersion
}

func stageRecordPath(dataDir string) string {
	return filepath.Join(updatesRoot(dataDir), "install-stage.json")
}

// preparedStageRecord tracks a prepared update stage (and its optional exit-watcher)
// built ahead of time so clicking restart is instant and closing/killing the app still applies it.
type preparedStageRecord struct {
	Path        string `json:"path"`
	Bundle      string `json:"bundle"`
	Version     string `json:"version"`
	ArchivePath string `json:"archive_path"`
	SHA256      string `json:"sha256"`
	ApplyMode   string `json:"apply_mode,omitempty"`
	ParentPID   int    `json:"parent_pid,omitempty"`
	WatcherPID  int    `json:"watcher_pid,omitempty"`
}

func preparedRecordPath(dataDir string) string {
	return filepath.Join(updatesRoot(dataDir), "prepared-stage.json")
}

func validPreparedStagePath(dataDir, p string) bool {
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	switch runtime.GOOS {
	case "darwin":
		return stageDirPattern.MatchString(filepath.Base(p))
	case "linux":
		return strings.HasPrefix(filepath.Base(p), "block-appimage-update-")
	case "windows":
		return filepath.Clean(p) == filepath.Clean(filepath.Join(updatesRoot(dataDir), "win-exit-stage"))
	default:
		return false
	}
}

func readPreparedStage(dataDir string) (preparedStageRecord, bool) {
	var p preparedStageRecord
	raw, err := os.ReadFile(preparedRecordPath(dataDir))
	if err != nil || json.Unmarshal(raw, &p) != nil || !validPreparedStagePath(dataDir, p.Path) {
		return p, false
	}
	return p, true
}

func writePreparedStage(dataDir string, p preparedStageRecord) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return files.WriteFileAtomic(preparedRecordPath(dataDir), raw, 0o600)
}

func disarmPreparedStage(p preparedStageRecord) {
	if p.Path != "" {
		_ = os.WriteFile(filepath.Join(p.Path, "cancel"), []byte("1\n"), 0o600)
	}
	if p.WatcherPID > 0 && (runtime.GOOS != "windows" || p.ParentPID == os.Getpid()) {
		stopWatcherProcess(p.WatcherPID)
	}
}

// Once a relaunch has been requested or the old bundle moved, only the
// installer may remove this stage. It still needs started and the backup
// even after the new process has consumed the ready and prepared records.
func macInstallerOwnsStage(stage string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	for _, name := range []string{"relaunch", "previous.bundle"} {
		if _, err := os.Lstat(filepath.Join(stage, name)); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

func discardPreparedStage(dataDir string) {
	if p, ok := readPreparedStage(dataDir); ok && !macInstallerOwnsStage(p.Path) {
		disarmPreparedStage(p)
		_ = os.RemoveAll(p.Path)
	}
	_ = os.Remove(preparedRecordPath(dataDir))
}

func isPreparedWatcherActive(p preparedStageRecord) bool {
	return p.ParentPID == os.Getpid() && p.WatcherPID > 0 && isProcessAlive(p.WatcherPID)
}

// usablePreparedStage returns a prepared stage matching rec and the running app, if still intact.
func usablePreparedStage(dataDir string, rec *VerifiedRecord) (preparedStageRecord, bool) {
	p, ok := readPreparedStage(dataDir)
	if !ok || rec == nil || p.Version != rec.Version || p.ArchivePath != rec.ArchivePath || p.SHA256 != rec.SHA256 || p.ApplyMode != rec.ApplyMode {
		return p, false
	}
	switch runtime.GOOS {
	case "darwin":
		bundle, err := installedMacBundle()
		if err != nil || bundle != p.Bundle || filepath.Dir(p.Path) != filepath.Dir(bundle) || macInstallerOwnsStage(p.Path) {
			return p, false
		}
		if st, err := os.Lstat(filepath.Join(p.Path, "next.bundle")); err != nil || !st.IsDir() {
			return p, false
		}
		if st, err := os.Lstat(filepath.Join(p.Path, "install.sh")); err != nil || !st.Mode().IsRegular() {
			return p, false
		}
		return p, true
	case "linux":
		target := strings.TrimSpace(os.Getenv("APPIMAGE"))
		if target == "" || target != p.Bundle {
			return p, false
		}
		if st, err := os.Lstat(filepath.Join(p.Path, "install.sh")); err != nil || !st.Mode().IsRegular() {
			return p, false
		}
		return p, true
	case "windows":
		if p.Bundle != rec.ArchivePath {
			return p, false
		}
		if st, err := os.Stat(rec.ArchivePath); err != nil || !st.Mode().IsRegular() {
			return p, false
		}
		if st, err := os.Lstat(filepath.Join(p.Path, "watch.ps1")); err != nil || !st.Mode().IsRegular() {
			return p, false
		}
		return p, true
	default:
		return p, false
	}
}

func spawnExitWatcher(dataDir string, cmd *exec.Cmd) (int, error) {
	installLogPath := InstallLogFilePath(dataDir)
	_ = os.MkdirAll(filepath.Dir(installLogPath), 0o755)
	logFile, _ := os.OpenFile(installLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	configureDetachedProcess(cmd)
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		defer logFile.Close()
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func armUnixStageWatcher(dataDir string, p preparedStageRecord) (preparedStageRecord, error) {
	if os.Getenv("BLOCK_MOCK_UPDATE") == "1" || os.Getenv("MYGO_AUTOMATION") != "" {
		return p, nil
	}
	if isPreparedWatcherActive(p) {
		return p, nil
	}
	// Stop any stale watcher from an earlier run before re-arming for this PID.
	if p.WatcherPID > 0 && (runtime.GOOS != "windows" || p.ParentPID == os.Getpid()) {
		stopWatcherProcess(p.WatcherPID)
	}
	_ = os.Remove(filepath.Join(p.Path, "cancel"))
	_ = os.Remove(filepath.Join(p.Path, "relaunch"))

	scriptPath := filepath.Join(p.Path, "install.sh")
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if err := os.WriteFile(scriptPath, []byte(macSwapInstallerScript), 0o700); err != nil {
			return p, err
		}
		cmd = exec.Command("/bin/sh", scriptPath, p.Bundle, p.Path, fmt.Sprintf("%d", os.Getpid()), p.Version, readyRecordPath(dataDir), preparedRecordPath(dataDir))
	case "linux":
		if err := os.WriteFile(scriptPath, []byte(linuxAppImageInstallerScript), 0o700); err != nil {
			return p, err
		}
		cmd = exec.Command("/bin/sh", scriptPath, p.Bundle, p.ArchivePath, fmt.Sprintf("%d", os.Getpid()), p.Path, readyRecordPath(dataDir), preparedRecordPath(dataDir))
	default:
		return p, nil
	}
	pid, err := spawnExitWatcher(dataDir, cmd)
	if err != nil {
		logWarn("prepare.watcher_start_failed", "version", p.Version, "err", err)
		return p, err
	}
	p.ParentPID = os.Getpid()
	p.WatcherPID = pid
	if err := writePreparedStage(dataDir, p); err != nil {
		disarmPreparedStage(p)
		return p, err
	}
	logInfo("prepare.watcher_armed", "version", p.Version, "watcher_pid", pid, "stage", p.Path)
	return p, nil
}

// PrepareInstall does the slow verification, unpack, copy and signature check in the background
// and arms a detached exit-watcher so clicking restart is instant AND closing or force-killing
// the app still applies the verified update cleanly.
func PrepareInstall(dataDir string, rec *VerifiedRecord, alreadyVerified bool) error {
	if rec == nil || !rec.InPlace {
		return nil
	}
	if !alreadyVerified {
		if err := validateReadyFromOfficialSource(dataDir, CurrentVersion(), rec); err != nil {
			return err
		}
	}
	if err := prepareInstallStage(dataDir, rec); err != nil {
		return err
	}
	return armPreparedInstall(dataDir, rec)
}

// Keep slow unpacking separate so the service can recheck ownership before arming.
func prepareInstallStage(dataDir string, rec *VerifiedRecord) error {
	if _, ok := usablePreparedStage(dataDir, rec); ok {
		return nil
	}
	start := time.Now()
	switch runtime.GOOS {
	case "darwin":
		var bundle, stage string
		var err error
		if rec.ApplyMode == ApplyModeDeltaBundle {
			bundle, stage, err = reuseMacDeltaStage(rec)
		} else {
			bundle, stage, err = buildMacStage(rec, false)
		}
		if err != nil {
			logWarn("prepare.failed", "version", rec.Version, "err", err)
			return err
		}
		if prev, ok := readPreparedStage(dataDir); ok && filepath.Clean(prev.Path) != filepath.Clean(stage) {
			discardPreparedStage(dataDir)
		}
		p := preparedStageRecord{Path: stage, Bundle: bundle, Version: rec.Version, ArchivePath: rec.ArchivePath, SHA256: rec.SHA256, ApplyMode: rec.ApplyMode}
		if err := writePreparedStage(dataDir, p); err != nil {
			if rec.ApplyMode != ApplyModeDeltaBundle {
				_ = os.RemoveAll(stage)
			}
			return err
		}
		logInfo("prepare.ok", "version", rec.Version, "stage", stage, "apply_mode", rec.ApplyMode, "elapsed_ms", time.Since(start).Milliseconds())
		return nil

	case "linux":
		target := strings.TrimSpace(os.Getenv("APPIMAGE"))
		if target == "" || !strings.HasSuffix(strings.ToLower(rec.ArchivePath), ".appimage") {
			return nil
		}
		if err := os.Chmod(rec.ArchivePath, 0o755); err != nil {
			return err
		}
		stage, err := os.MkdirTemp("", "block-appimage-update-*")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, "install.sh"), []byte(linuxAppImageInstallerScript), 0o700); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
		discardPreparedStage(dataDir)
		p := preparedStageRecord{Path: stage, Bundle: target, Version: rec.Version, ArchivePath: rec.ArchivePath, SHA256: rec.SHA256}
		if err := writePreparedStage(dataDir, p); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
		logInfo("prepare.ok", "version", rec.Version, "stage", stage, "elapsed_ms", time.Since(start).Milliseconds())
		return nil
	}
	return nil
}

func armPreparedInstall(dataDir string, rec *VerifiedRecord) error {
	p, ok := usablePreparedStage(dataDir, rec)
	if ok && isPreparedWatcherActive(p) {
		return nil
	}
	switch runtime.GOOS {
	case "darwin", "linux":
		if ok {
			_, err := armUnixStageWatcher(dataDir, p)
			return err
		}
	case "windows":
		if ok {
			// The stored PID of this inactive watcher may already be recycled.
			_ = os.Remove(preparedRecordPath(dataDir))
		}
		if os.Getenv("BLOCK_MOCK_UPDATE") == "1" || os.Getenv("MYGO_AUTOMATION") != "" {
			return nil
		}
		discardPreparedStage(dataDir)
		armed, err := armWindowsExitUpdater(dataDir, rec)
		if err != nil {
			logWarn("prepare.watcher_start_failed", "version", rec.Version, "err", err)
			return err
		}
		if armed.WatcherPID > 0 {
			if err := writePreparedStage(dataDir, armed); err != nil {
				disarmPreparedStage(armed)
				return err
			}
			logInfo("prepare.watcher_armed", "version", rec.Version, "watcher_pid", armed.WatcherPID, "stage", armed.Path)
		}
		return nil
	}
	return nil
}

func feedCachePathForChannel(dataDir string, ch ReleaseChannel) string {
	if NormalizeReleaseChannel(string(ch)) == ReleaseNightly {
		return filepath.Join(updatesRoot(dataDir), "feed-cache-nightly.json")
	}
	return filepath.Join(updatesRoot(dataDir), "feed-cache.json")
}

func lsregisterPruneMarkerPath(dataDir string) string {
	return filepath.Join(updatesRoot(dataDir), "lsregister-pruned.json")
}

type lsregisterPruneMarker struct {
	Executable string `json:"executable"`
	Bundle     string `json:"bundle"`
	Version    string `json:"version"`
}

// PickPlatformAsset chooses the allowlisted installer for the running OS/arch and reports
// whether it supports automatic in-place restart replacement vs opening an external installer.
func PickPlatformAsset(assets []ReleaseAsset, goos, goarch string) (picked *ReleaseAsset, inPlace bool, pkgManaged bool) {
	findByName := func(name string) *ReleaseAsset {
		for i := range assets {
			if assets[i].Name == name {
				cp := assets[i]
				return &cp
			}
		}
		return nil
	}

	switch goos {
	case "darwin":
		switch goarch {
		case "arm64":
			return findByName("block-macos-arm64.dmg"), true, false
		case "amd64":
			return findByName("block-macos-x64.dmg"), true, false
		}
	case "windows":
		if goarch == "amd64" {
			return findByName("block-windows-x64-setup.exe"), true, false
		}
	case "linux":
		if goarch == "amd64" {
			if os.Getenv("APPIMAGE") != "" {
				return findByName("block-linux-x64.AppImage"), true, false
			}
			if isLinuxSystemPackageManaged() {
				return nil, false, true
			}
			return findByName("block-linux-x64.deb"), false, false
		}
	}
	return nil, false, true
}

func isLinuxSystemPackageManaged() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return false
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if out, err := exec.Command("pacman", "-Qo", exe).Output(); err == nil && len(out) > 0 {
		return true
	}
	if out, err := exec.Command("rpm", "-qf", exe).Output(); err == nil {
		s := strings.ToLower(strings.TrimSpace(string(out)))
		if s != "" && !strings.Contains(s, "not owned") {
			return true
		}
	}
	return false
}

// VerifyFileSHA256 checks that path exists and matches expectedHex (64 hex chars).
func VerifyFileSHA256(path, expectedHex string) error {
	want := strings.ToLower(strings.TrimSpace(expectedHex))
	if len(want) != 64 {
		return errors.New("missing update SHA-256 checksum")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return fmt.Errorf("SHA-256 mismatch: expected %s, got %s", want[:12], got[:12])
	}
	return nil
}

// DownloadProgressCallback reports live download progress, speed (MB/s), and active channel.
type DownloadProgressCallback func(downloaded, total int64, speedMBps float64, channel string, preparing bool)

// DownloadAndStage downloads the verified asset across candidate sources, verifies SHA-256,
// and persists ready.json for in-place updates.
func DownloadAndStage(
	ctx context.Context,
	dataDir string,
	entry ReleaseEntry,
	asset ReleaseAsset,
	inPlace bool,
	mode SourceMode,
	onProgress DownloadProgressCallback,
	commitGuard ...func(commit func() error) error,
) (*VerifiedRecord, error) {
	return DownloadAndStageRouted(ctx, dataDir, entry, asset, inPlace, mode, ChannelProbe{}, ChannelProbe{}, onProgress, commitGuard...)
}

// DownloadAndStageRouted downloads and stages an update using live channel probe hints
// to route SourceAuto to the fastest available route with automatic failover.
func DownloadAndStageRouted(
	ctx context.Context,
	dataDir string,
	entry ReleaseEntry,
	asset ReleaseAsset,
	inPlace bool,
	mode SourceMode,
	mirrorHint, githubHint ChannelProbe,
	onProgress DownloadProgressCallback,
	commitGuard ...func(commit func() error) error,
) (*VerifiedRecord, error) {
	rec, _, err := downloadAndStageInternal(ctx, dataDir, entry, asset, inPlace, mode, mirrorHint, githubHint, onProgress, commitGuard...)
	return rec, err
}

// Only a matching attachment confirms the official digest. A transient outage
// leaves the feed checksum as the fallback, unlike a definitive 404 on every tag.
func verifyAssetDigestAgainstOfficialGitHub(ctx context.Context, entry ReleaseEntry, asset ReleaseAsset) (bool, error) {
	lookupTags := []string{entry.Tag}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(entry.Tag)), "v") {
		lookupTags = append(lookupTags, "v"+entry.Version)
	}
	relCh := ReleaseStable
	if entry.IsNightly() {
		relCh = ReleaseNightly
	}
	expectedSHA := asset.EffectiveSHA256()
	for _, tag := range lookupTags {
		verifyCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		rel, rawAssets, err := fetchOfficialReleaseRawByTagForChannel(verifyCtx, tag, relCh)
		cancel()
		if err != nil {
			if errors.Is(err, errReleaseNotFound) {
				continue
			}
			if errors.Is(err, errReleaseRejected) {
				logError("download.official_release_rejected", "version", entry.Version, "tag", tag, "err", err.Error())
				return false, fmt.Errorf("%w: release is not published on this update channel", errStagedIntegrity)
			}
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			logWarn("download.official_digest_check_unreachable", "version", entry.Version, "tag", tag, "asset", asset.Name, "err", SanitizeNetworkError(err))
			return false, nil
		}
		if rel == nil {
			continue
		}
		assets := rel.Assets
		if isDeltaAssetName(asset.Name) {
			assets = rawAssets
		}
		for _, a := range assets {
			if a.Name == asset.Name {
				if a.DownloadURL != asset.DownloadURL || !strings.EqualFold(a.EffectiveSHA256(), expectedSHA) {
					logError("download.official_digest_mismatch", "version", entry.Version, "asset", asset.Name)
					return false, fmt.Errorf("%w: asset digest does not match official GitHub release", errStagedIntegrity)
				}
				return true, nil
			}
		}
		logError("download.official_asset_missing", "version", entry.Version, "asset", asset.Name)
		return false, fmt.Errorf("%w: asset not listed in official GitHub release", errStagedIntegrity)
	}
	logError("download.official_release_missing", "version", entry.Version, "asset", asset.Name)
	return false, fmt.Errorf("%w: %w for %s", errStagedIntegrity, errReleaseNotFound, entry.Tag)
}

func downloadAndStageInternal(
	ctx context.Context,
	dataDir string,
	entry ReleaseEntry,
	asset ReleaseAsset,
	inPlace bool,
	mode SourceMode,
	mirrorHint, githubHint ChannelProbe,
	onProgress DownloadProgressCallback,
	commitGuard ...func(commit func() error) error,
) (*VerifiedRecord, []NodeProbe, error) {
	expectedSHA := asset.EffectiveSHA256()
	version, _, _, validVersion := ParseReleaseTag(entry.Tag)
	if !validVersion || version != entry.Version || !IsTrustedReleaseAsset(asset, entry.Tag) || asset.Size > maxUpdateBytes {
		logError("download.untrusted_metadata", "version", entry.Version, "asset", asset.Name)
		return nil, nil, errors.New("release asset metadata is invalid")
	}

	route := resolveDownloadRoute(ctx, mode, mirrorHint, githubHint)
	// A failed direct patch can still be recovered from the chunk index.
	if inPlace && windowsDeltaFailed(dataDir, CurrentVersion()) {
		logInfo("download.delta_skipped", "version", entry.Version, "reason", "previous_swap_failed")
	} else if inPlace {
		if len(entry.Deltas) == 0 && !entry.signedMirror && mode != SourceMirror {
			entry.Deltas = recoverDeltaMetadata(ctx, entry, asset)
		}
		selections, skipReason := selectDeltasForDownload(dataDir, entry, asset, CurrentVersion())
		for i := range selections {
			sel := &selections[i]
			rec, deltaErr := downloadAndApplyDelta(ctx, dataDir, entry, asset, sel, route, onProgress, commitGuard...)
			if deltaErr == nil {
				return rec, nil, nil
			}
			if ctx.Err() != nil || errors.Is(deltaErr, context.Canceled) {
				logInfo("download.cancelled", "version", entry.Version, "asset", sel.Delta.Name)
				return nil, nil, context.Canceled
			}
			if errors.Is(deltaErr, errDeltaBaseMismatch) {
				logInfo("download.delta_skipped", "version", entry.Version, "reason", "no_baseline_match")
				continue
			}
			logWarn("download.delta_fallback",
				"version", entry.Version,
				"asset", sel.Delta.Name,
				"reason", sanitizeDiagString(deltaErr.Error(), dataDir),
			)
		}
		if skipReason != "" {
			logInfo("download.delta_skipped", "version", entry.Version, "asset", asset.Name, "reason", skipReason)
		}
	}

	cands := route.candidates(asset.DownloadURL)
	if len(cands) == 0 {
		logError("download.untrusted_url", "version", entry.Version, "url", asset.DownloadURL)
		return nil, nil, errors.New("untrusted release download URL")
	}

	verDir := filepath.Join(updatesRoot(dataDir), entry.Version)
	if err := os.MkdirAll(verDir, 0o700); err != nil {
		logError("download.mkdir_failed", "dir", verDir, "err", err)
		return nil, nil, err
	}
	markMacNeverIndex(updatesRoot(dataDir))
	markMacNeverIndex(verDir)
	finalPath := filepath.Join(verDir, asset.Name)
	tempDir, err := os.MkdirTemp(verDir, ".download-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tempDir)
	partPath := filepath.Join(tempDir, asset.Name)

	logInfo("download.start", "version", entry.Version, "asset", asset.Name, "expected_bytes", asset.Size, "sha256", expectedSHA[:16], "mode", mode, "candidates", len(cands))

	var usedChannel string
	var lastErr error
	attempts := make([]NodeProbe, 0, len(cands))
	for idx, cand := range cands {
		if ctx.Err() != nil {
			_ = os.Remove(partPath)
			logInfo("download.cancelled", "version", entry.Version, "err", ctx.Err())
			return nil, attempts, ctx.Err()
		}
		_ = os.Remove(partPath)
		started := time.Now()
		logInfo("download.attempt", "version", entry.Version, "asset", asset.Name, "attempt", idx+1, "host", cand.Host)
		err := downloadOneSource(ctx, cand, partPath, asset.Size, expectedSHA, onProgress, nil)
		elapsedMs := time.Since(started).Milliseconds()
		if err == nil {
			usedChannel = cand.Channel
			lastErr = nil
			logInfo("download.checksum_matched", "version", entry.Version, "asset", asset.Name, "channel", cand.Channel, "host", cand.Host, "elapsed_ms", elapsedMs)
			break
		}
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			_ = os.Remove(partPath)
			logInfo("download.cancelled", "version", entry.Version)
			return nil, attempts, ctx.Err()
		}
		errKind, sanErr := classifyNetworkError(err, 0)
		attempts = append(attempts, NodeProbe{
			Channel:   cand.Channel,
			Host:      candidateHost(cand),
			Kind:      "asset",
			Status:    ProbeFailed,
			LatencyMs: elapsedMs,
			ErrorKind: errKind,
			Error:     sanErr,
			ProbedAt:  time.Now(),
		})
		logWarn("download.source_failed", "version", entry.Version, "asset", asset.Name, "attempt", idx+1, "channel", cand.Channel, "host", cand.Host, "elapsed_ms", elapsedMs, "err_kind", errKind, "err", sanErr)
		lastErr = err
	}
	if lastErr != nil {
		_ = os.Remove(partPath)
		logError("download.all_sources_failed", "version", entry.Version, "asset", asset.Name, "err", SanitizeNetworkError(lastErr))
		return nil, attempts, lastErr
	}

	// A freshly verified signed manifest already binds this installer to the
	// GitHub release digest. Unsigned feeds still need independent corroboration.
	if !entry.signedMirror && (usedChannel == ChannelMirror || !inPlace) {
		if matched, verifyErr := verifyAssetDigestAgainstOfficialGitHub(ctx, entry, asset); verifyErr != nil {
			_ = os.Remove(partPath)
			return nil, attempts, verifyErr
		} else if matched {
			logInfo("download.official_digest_matched", "version", entry.Version, "asset", asset.Name)
		}
	}

	recRelCh := ReleaseStable
	if entry.IsNightly() {
		recRelCh = ReleaseNightly
	}
	rec := &VerifiedRecord{
		Version:        entry.Version,
		Tag:            entry.Tag,
		AssetName:      asset.Name,
		DownloadURL:    asset.DownloadURL,
		SHA256:         expectedSHA,
		Size:           asset.Size,
		ArchivePath:    finalPath,
		PublishedAt:    entry.PublishedAt,
		ReleaseURL:     entry.HTMLURL,
		Channel:        usedChannel,
		ReleaseChannel: recRelCh,
		InPlace:        inPlace,
	}
	doCommit := func() error {
		if ctx.Err() != nil {
			_ = os.Remove(partPath)
			logInfo("download.cancelled", "version", entry.Version, "err", ctx.Err())
			return ctx.Err()
		}
		if err := os.Rename(partPath, finalPath); err != nil {
			_ = os.Remove(partPath)
			logError("download.rename_failed", "from", partPath, "to", finalPath, "err", err)
			return err
		}
		if inPlace {
			raw, err := json.MarshalIndent(rec, "", "  ")
			if err != nil {
				return err
			}
			if err := files.WriteFileAtomic(readyRecordPath(dataDir), raw, 0o600); err != nil {
				logError("ready.persist_failed", "version", entry.Version, "err", err)
				return err
			}
			logInfo("ready.persisted", "version", entry.Version, "record", readyRecordPath(dataDir))
		}
		return nil
	}
	if len(commitGuard) > 0 && commitGuard[0] != nil {
		if err := commitGuard[0](doCommit); err != nil {
			return nil, attempts, err
		}
	} else if err := doCommit(); err != nil {
		return nil, attempts, err
	}
	return rec, attempts, nil
}

func downloadOneSource(
	ctx context.Context,
	cand LabeledURL,
	destPath string,
	expectedSize int64,
	expectedSHA string,
	onProgress DownloadProgressCallback,
	checkHeader func(io.Reader) error,
) error {
	body, contentLen, err := openDownloadBytes(ctx, cand.URL, 0, 0, 0)
	if err != nil {
		return err
	}
	defer body.Close()

	if expectedSize > 0 && contentLen >= 0 && contentLen != expectedSize {
		return errors.New("download response length differs from manifest")
	}
	if expectedSize > maxUpdateBytes || contentLen > maxUpdateBytes {
		return errors.New("update package is too large")
	}
	total := expectedSize
	if total <= 0 && contentLen > 0 {
		total = contentLen
	}

	// Inspect the beginning of this same response before publishing progress.
	// Replay every inspected byte through the regular size and digest checks.
	var source io.Reader = body
	if checkHeader != nil {
		var prefix bytes.Buffer
		if err := checkHeader(io.TeeReader(body, &prefix)); err != nil {
			return err
		}
		source = io.MultiReader(&prefix, body)
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var written int64
	started := time.Now()
	var lastTick time.Time

	if onProgress != nil {
		onProgress(0, total, 0, cand.Channel, false)
	}

	for {
		n, rErr := source.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if _, wErr := f.Write(chunk); wErr != nil {
				return wErr
			}
			hasher.Write(chunk)
			written += int64(n)
			if written > maxUpdateBytes || (total > 0 && written > total) {
				return errors.New("downloaded size exceeded manifest size")
			}
			now := time.Now()
			if onProgress != nil && now.Sub(lastTick) >= 80*time.Millisecond {
				lastTick = now
				secs := now.Sub(started).Seconds()
				speed := 0.0
				if secs > 0.05 {
					speed = (float64(written) / (1024.0 * 1024.0)) / secs
				}
				onProgress(written, total, speed, cand.Channel, false)
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return rErr
		}
	}
	transferDuration := time.Since(started)

	if err := f.Sync(); err != nil {
		return err
	}
	if expectedSize > 0 && written != expectedSize {
		return fmt.Errorf("incomplete download (%d / %d bytes)", written, expectedSize)
	}
	gotHex := hex.EncodeToString(hasher.Sum(nil))
	if gotHex != strings.ToLower(expectedSHA) {
		logError("download.checksum_mismatch", "channel", cand.Channel, "url", cand.URL, "expected", expectedSHA[:16], "got", gotHex[:16])
		return fmt.Errorf("checksum mismatch from %s", cand.Channel)
	}
	if onProgress != nil {
		speed := float64(written) / (1024 * 1024 * transferDuration.Seconds())
		onProgress(written, written, speed, cand.Channel, true)
	}
	return nil
}

// prepareMacAppFromDMG copies directly into a fresh private stage beside the
// installed app. The caller validates the staged copy after the DMG is detached.
func prepareMacAppFromDMG(dmgPath, stage, expectedVersion string) (string, error) {
	mountDir, err := os.MkdirTemp("", "block-dmg-mnt-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(mountDir)

	attach := exec.Command("/usr/bin/hdiutil", "attach", "-nobrowse", "-noautoopen", "-readonly", "-mountpoint", mountDir, dmgPath)
	if out, err := attach.CombinedOutput(); err != nil {
		return "", fmt.Errorf("mount DMG failed: %s", strings.TrimSpace(string(out)))
	}
	srcApp := filepath.Join(mountDir, "Block.app")
	defer func() {
		_ = exec.Command(lsregisterBinary, "-u", srcApp).Run()
		_ = exec.Command("/usr/bin/hdiutil", "detach", mountDir, "-force").Run()
	}()

	if err := validateMacBundle(srcApp, expectedVersion); err != nil {
		return "", fmt.Errorf("invalid Block.app in DMG: %w", err)
	}

	dstApp := filepath.Join(stage, "next.bundle")
	if out, err := exec.Command("/usr/bin/ditto", srcApp, dstApp).CombinedOutput(); err != nil {
		logError("install.stage_ditto_failed", "err", strings.TrimSpace(string(out)))
		return "", fmt.Errorf("stage update failed: %s", strings.TrimSpace(string(out)))
	}
	return dstApp, nil
}

func validateMacBundle(bundlePath, expectedVersion string) error {
	st, err := os.Lstat(bundlePath)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid macOS application bundle")
	}
	plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
	extractKey := func(k string) (string, error) {
		out, err := exec.Command("/usr/bin/plutil", "-extract", k, "raw", "-o", "-", plistPath).Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	id, err := extractKey("CFBundleIdentifier")
	if err != nil || (id != macBundleID && id != macLegacyID) {
		return fmt.Errorf("bundle identifier mismatch (%s)", id)
	}
	if expectedVersion != "" {
		ver, err := extractKey("CFBundleShortVersionString")
		if err != nil || ver == "" || CompareVersion(ver, expectedVersion) != 0 {
			return fmt.Errorf("bundle version mismatch (%s != %s)", ver, expectedVersion)
		}
	}
	exePath := filepath.Join(bundlePath, "Contents", "MacOS", "block")
	lipoOut, err := exec.Command("/usr/bin/lipo", "-archs", exePath).Output()
	if err != nil {
		return errors.New("unable to inspect update binary architecture")
	}
	wantArch := "x86_64"
	if runtime.GOARCH == "arm64" {
		wantArch = "arm64"
	}
	if !slices.Contains(strings.Fields(string(lipoOut)), wantArch) {
		return fmt.Errorf("update architecture mismatch (expected %s)", wantArch)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--verbose=2", bundlePath).CombinedOutput(); err != nil {
		return fmt.Errorf("update bundle signature verification failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func installedMacBundle() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if !strings.HasSuffix(bundle, ".app") {
		return "", errors.New("current process is not running inside a macOS .app bundle")
	}
	return bundle, nil
}

func livesInUpdateStage(bundle string) bool {
	for _, part := range strings.Split(filepath.Clean(bundle), string(filepath.Separator)) {
		if stageDirPattern.MatchString(part) {
			return true
		}
	}
	return false
}

func shouldPruneMacRegistrations(dataDir, runningVersion, resolvedExe, canonicalBundle string, acknowledgedUpdate bool) bool {
	if acknowledgedUpdate {
		return true
	}
	if dataDir == "" {
		return false
	}
	raw, err := os.ReadFile(lsregisterPruneMarkerPath(dataDir))
	if err != nil {
		return true
	}
	var marker lsregisterPruneMarker
	if json.Unmarshal(raw, &marker) != nil {
		return true
	}
	if marker.Executable != resolvedExe || marker.Bundle != canonicalBundle {
		return true
	}
	if runningVersion != "" && marker.Version != runningVersion {
		return true
	}
	return false
}

func writeLSRegisterPruneMarker(dataDir string, marker lsregisterPruneMarker) {
	if dataDir == "" {
		return
	}
	_ = os.MkdirAll(updatesRoot(dataDir), 0o700)
	if data, err := json.Marshal(marker); err == nil {
		_ = os.WriteFile(lsregisterPruneMarkerPath(dataDir), data, 0o600)
	}
}

func pruneDuplicateMacRegistrations(canonicalBundle string) {
	if runtime.GOOS != "darwin" || canonicalBundle == "" {
		return
	}
	canonical := filepath.Clean(canonicalBundle)
	if real, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = real
	}
	cmd := exec.Command(lsregisterBinary, "-dump")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		return
	}
	seen := make(map[string]struct{})
	var stale []string
	var curPath, curID string
	isTargetID := func(id string) bool {
		return id == macBundleID || id == macLegacyID || id == macLegacyThinklyID
	}
	flush := func() {
		if curPath != "" && isTargetID(curID) {
			clean := filepath.Clean(curPath)
			if real, err := filepath.EvalSymlinks(clean); err == nil {
				clean = real
			}
			if clean != canonical {
				if _, dup := seen[curPath]; !dup {
					seen[curPath] = struct{}{}
					stale = append(stale, curPath)
				}
			}
		}
		curPath = ""
		curID = ""
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(line, "--------------------------------------------------------------------------------") {
			flush()
			continue
		}
		if curPath == "" && strings.HasPrefix(line, "path:") {
			curPath = strings.TrimSpace(lsregisterSuffixRe.ReplaceAllString(line[len("path:"):], ""))
		} else if curID == "" && strings.HasPrefix(line, "identifier:") {
			curID = strings.TrimSpace(lsregisterSuffixRe.ReplaceAllString(line[len("identifier:"):], ""))
		}
	}
	flush()
	_ = cmd.Wait()

	for _, p := range stale {
		_ = exec.Command(lsregisterBinary, "-u", p).Run()
	}
	if len(stale) > 0 {
		_ = exec.Command(lsregisterBinary, "-f", canonical).Run()
		logInfo("startup.lsregister_pruned", "count", len(stale), "canonical", canonical)
	}
}

func refreshMacDocumentIconCacheOnce(updatesDir, bundle string) {
	if runtime.GOOS != "darwin" || updatesDir == "" || bundle == "" {
		return
	}
	docIcon := filepath.Join(bundle, "Contents", "Resources", "DocumentIcon.icns")
	if _, err := os.Stat(docIcon); err != nil {
		return
	}
	marker := filepath.Join(updatesDir, ".docicon-v1")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	_ = exec.Command(lsregisterBinary, "-f", bundle).Run()
	if out, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_CACHE_DIR").Output(); err == nil {
		cacheDir := strings.TrimSpace(string(out))
		if cacheDir != "" {
			if ents, rErr := os.ReadDir(cacheDir); rErr == nil {
				for _, ent := range ents {
					if strings.HasPrefix(ent.Name(), "com.apple.iconservices") {
						_ = os.RemoveAll(filepath.Join(cacheDir, ent.Name()))
					}
				}
			}
		}
	}
	_ = exec.Command("/usr/bin/killall", "iconservicesagent").Run()
	_ = os.WriteFile(marker, []byte("1\n"), 0o600)
}

// AcknowledgeStartupAndClean signals any pending macOS install stage that the new version
// launched cleanly, logs rollback anomalies if an older version booted after an attempted swap,
// cleans sibling stage directories, and prunes outdated cached downloads.
func AcknowledgeStartupAndClean(dataDir, runningVersion string) {
	acknowledgeStartup(dataDir, runningVersion)
	cleanStartupCache(dataDir, runningVersion)
}

func acknowledgeStartup(dataDir, runningVersion string) {
	root := updatesRoot(dataDir)
	_ = os.MkdirAll(root, 0o700)
	markMacNeverIndex(root)

	exe, _ := os.Executable()
	resolvedExe := filepath.Clean(exe)
	if realExe, err := filepath.EvalSymlinks(resolvedExe); err == nil {
		resolvedExe = realExe
	}
	logInfo("startup.init", "running_version", runningVersion, "os", runtime.GOOS, "arch", runtime.GOARCH, "exe", exe)

	if runtime.GOOS == "darwin" {
		if bundle, err := installedMacBundle(); err == nil && !livesInUpdateStage(bundle) {
			acknowledgedUpdate := false
			if raw, rErr := os.ReadFile(stageRecordPath(dataDir)); rErr == nil {
				var st installStageRecord
				if json.Unmarshal(raw, &st) == nil && filepath.Dir(st.Path) == filepath.Dir(bundle) &&
					stageDirPattern.MatchString(filepath.Base(st.Path)) {
					stageInfo, stageErr := os.Lstat(st.Path)
					if stageErr == nil && stageInfo.IsDir() && CompareVersion(runningVersion, st.Version) == 0 {
						if err := os.WriteFile(filepath.Join(st.Path, "started"), []byte(fmt.Sprintf("%d", os.Getpid())), 0o600); err == nil {
							_ = os.Remove(stageRecordPath(dataDir))
							acknowledgedUpdate = true
							logInfo("startup.install_acknowledged", "from_version", st.FromVersion, "installed_version", runningVersion, "stage", st.Path)
						}
					}
				}
			}
			pinMacDeltaBase(dataDir, bundle)
			canonicalBundle := filepath.Clean(bundle)
			if realBundle, bErr := filepath.EvalSymlinks(canonicalBundle); bErr == nil {
				canonicalBundle = realBundle
			}
			if shouldPruneMacRegistrations(dataDir, runningVersion, resolvedExe, canonicalBundle, acknowledgedUpdate) {
				pruneDuplicateMacRegistrations(bundle)
				writeLSRegisterPruneMarker(dataDir, lsregisterPruneMarker{
					Executable: resolvedExe,
					Bundle:     canonicalBundle,
					Version:    runningVersion,
				})
			}
			refreshMacDocumentIconCacheOnce(root, bundle)
		}
	}
}

func cleanStartupCache(dataDir, runningVersion string) {
	root := updatesRoot(dataDir)
	// The updater owns .new and .old through its relaunch check. Removing
	// either here races the swap and can destroy the only rollback copy.
	failedSwap := windowsDeltaFailed(dataDir, runningVersion)
	if failedSwap {
		logWarn("startup.windows_delta_not_applied", "running_version", runningVersion, "fallback", "full")
	} else if runtime.GOOS == "windows" {
		_ = os.Remove(readyRecordPath(dataDir) + ".delta-attempt")
	}

	var keepVer string
	if raw, err := os.ReadFile(readyRecordPath(dataDir)); err == nil {
		var rec VerifiedRecord
		if json.Unmarshal(raw, &rec) == nil && CompareVersion(rec.Version, runningVersion) > 0 &&
			!(failedSwap && rec.ApplyMode == ApplyModeDeltaExe) {
			keepVer = rec.Version
		} else {
			cleanupDeltaBundleStage(&rec)
			_ = os.Remove(readyRecordPath(dataDir))
		}
	}
	if p, ok := readPreparedStage(dataDir); !ok || keepVer == "" || p.Version != keepVer {
		discardPreparedStage(dataDir)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if name == keepVer {
			continue
		}
		if _, _, _, ok := ParseReleaseTag(name); ok {
			if runtime.GOOS == "darwin" {
				_ = exec.Command(lsregisterBinary, "-u", filepath.Join(root, name, "unpacked", "Block.app")).Run()
			}
			_ = os.RemoveAll(filepath.Join(root, name))
			logInfo("startup.pruned_old_cache", "version", name)
		}
	}
}

// RestoreReady validates a persisted ready.json across restarts without re-downloading.
func RestoreReady(dataDir, runningVersion string) (*VerifiedRecord, bool) {
	return RestoreReadyForChannel(dataDir, runningVersion, ReleaseStable)
}

// RestoreReadyForChannel validates a persisted ready.json across restarts against ch.
func RestoreReadyForChannel(dataDir, runningVersion string, ch ReleaseChannel) (*VerifiedRecord, bool) {
	raw, err := os.ReadFile(readyRecordPath(dataDir))
	if err != nil {
		return nil, false
	}
	var rec VerifiedRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		logWarn("restore.invalid_json", "err", err)
		_ = os.Remove(readyRecordPath(dataDir))
		return nil, false
	}
	relCh := NormalizeReleaseChannel(string(ch))
	if err := validateReadyFromOfficialSourceForChannel(dataDir, runningVersion, &rec, relCh); err != nil {
		logWarn("restore.untrusted_update", "err", err)
		if errors.Is(err, errStagedIntegrity) {
			_ = os.Remove(readyRecordPath(dataDir))
			discardPreparedStage(dataDir)
			cleanupDeltaBundleStage(&rec)
		}
		return nil, false
	}
	logInfo("restore.ready_ok", "version", rec.Version, "archive", rec.ArchivePath)
	return &rec, true
}

func matchOfficialReleaseAsset(release ReleaseEntry, rec *VerifiedRecord, fileSize int64) (*ReleaseAsset, bool) {
	if release.Version != rec.Version {
		return nil, false
	}
	tagMatches := release.Tag == rec.Tag
	if !tagMatches {
		// Allow legacy ready.json records that stored unprefixed version in Tag to re-bind
		// when the asset URL and SHA-256 still match the official release.
		normRecVer, _, _, ok := ParseReleaseTag(rec.Tag)
		tagMatches = ok && normRecVer == release.Version && strings.EqualFold(release.Tag, "v"+release.Version)
	}
	if !tagMatches {
		return nil, false
	}
	official, inPlace, _ := PickPlatformAsset(release.Assets, runtime.GOOS, runtime.GOARCH)
	if inPlace && official != nil && official.Name == rec.AssetName && official.DownloadURL == rec.DownloadURL &&
		(official.Size <= 0 || official.Size == fileSize) &&
		strings.EqualFold(official.EffectiveSHA256(), rec.SHA256) {
		rec.Tag = release.Tag
		return official, true
	}
	return nil, false
}

var errStagedIntegrity = errors.New("staged update integrity failed")

// A ready record is a hint about a local download. GitHub remains authoritative.
func validateReadyFromOfficialSource(dataDir, runningVersion string, rec *VerifiedRecord) error {
	return validateReadyFromOfficialSourceForChannel(dataDir, runningVersion, rec, rec.EffectiveReleaseChannel())
}

func validateReadyFromOfficialSourceForChannel(dataDir, runningVersion string, rec *VerifiedRecord, relCh ReleaseChannel) error {
	relCh = NormalizeReleaseChannel(string(relCh))
	version, _, _, valid := ParseReleaseTag(rec.Version)
	if !valid || version != rec.Version || CompareVersion(rec.Version, runningVersion) <= 0 {
		return fmt.Errorf("%w: staged update version is invalid", errStagedIntegrity)
	}
	asset := ReleaseAsset{Name: rec.AssetName, DownloadURL: rec.DownloadURL, SHA256: rec.SHA256}
	if !rec.InPlace || !IsTrustedReleaseAsset(asset, rec.Tag) {
		return fmt.Errorf("%w: staged update metadata is invalid", errStagedIntegrity)
	}
	if rec.ApplyMode != ApplyModeFull {
		return validateDeltaReadyFromOfficialSourceForChannel(dataDir, rec, relCh)
	}
	expected := filepath.Join(updatesRoot(dataDir), rec.Version, rec.AssetName)
	if filepath.Clean(rec.ArchivePath) != expected {
		return fmt.Errorf("%w: staged update path does not match the platform asset", errStagedIntegrity)
	}
	root, err := filepath.EvalSymlinks(updatesRoot(dataDir))
	if err != nil {
		return fmt.Errorf("%w: %v", errStagedIntegrity, err)
	}
	resolved, err := filepath.EvalSymlinks(expected)
	if err != nil || resolved != filepath.Join(root, rec.Version, rec.AssetName) {
		return fmt.Errorf("%w: staged update must stay in its cache directory", errStagedIntegrity)
	}
	info, err := os.Stat(expected)
	if err != nil {
		return fmt.Errorf("%w: %v", errStagedIntegrity, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxUpdateBytes {
		return fmt.Errorf("%w: staged update file type or size is invalid", errStagedIntegrity)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	if rec.Channel == ChannelMirror {
		if release := signedMirrorRelease(ctx, relCh, rec.Tag); release != nil {
			official, ok := matchOfficialReleaseAsset(*release, rec, info.Size())
			if !ok {
				return fmt.Errorf("%w: installer differs from signed release", errStagedIntegrity)
			}
			if err := VerifyFileSHA256(expected, official.EffectiveSHA256()); err != nil {
				return fmt.Errorf("%w: %v", errStagedIntegrity, err)
			}
			return nil
		}
	}
	releases, _, _, _, fetchErr := FetchReleasesForChannel(ctx, SourceGitHub, relCh)
	checkedPlatformAsset := false
	if fetchErr == nil {
		for _, release := range releases {
			if release.Version == rec.Version && release.Tag == rec.Tag {
				if platformAsset, _, _ := PickPlatformAsset(release.Assets, runtime.GOOS, runtime.GOARCH); platformAsset != nil {
					checkedPlatformAsset = true
				}
			}
			if official, ok := matchOfficialReleaseAsset(release, rec, info.Size()); ok {
				if shaErr := VerifyFileSHA256(expected, official.EffectiveSHA256()); shaErr != nil {
					return fmt.Errorf("%w: %v", errStagedIntegrity, shaErr)
				}
				return nil
			}
		}
	}
	if !checkedPlatformAsset {
		// Under frequent releases (or feed outage), verify directly against GitHub's exact tag release API
		// with its own fresh timeout budget so an earlier feed timeout cannot starve tag verification.
		lookupTags := []string{rec.Tag}
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(rec.Tag)), "v") {
			lookupTags = append(lookupTags, "v"+rec.Version)
		}
		var transientErr error
		for _, tag := range lookupTags {
			tagCtx, tagCancel := context.WithTimeout(context.Background(), 15*time.Second)
			rel, tagErr := FetchReleaseByTagForChannel(tagCtx, tag, relCh)
			tagCancel()
			if tagErr != nil {
				if errors.Is(tagErr, errReleaseRejected) {
					return fmt.Errorf("%w: %v", errStagedIntegrity, tagErr)
				}
				if !errors.Is(tagErr, errReleaseNotFound) {
					transientErr = tagErr
				}
				continue
			}
			if rel == nil {
				continue
			}
			if official, ok := matchOfficialReleaseAsset(*rel, rec, info.Size()); ok {
				if shaErr := VerifyFileSHA256(expected, official.EffectiveSHA256()); shaErr != nil {
					return fmt.Errorf("%w: %v", errStagedIntegrity, shaErr)
				}
				return nil
			}
			return fmt.Errorf("%w: staged update does not match the official platform release", errStagedIntegrity)
		}
		if transientErr != nil {
			return fmt.Errorf("cannot verify the staged update with GitHub: %w", transientErr)
		}
		if fetchErr != nil {
			return fmt.Errorf("cannot verify the staged update with GitHub: %w", fetchErr)
		}
	}
	return fmt.Errorf("%w: staged update does not match the official platform release", errStagedIntegrity)
}

const macSwapInstallerScript = `#!/bin/sh
set -eu
target="$1"
stage="$2"
parent_pid="$3"
target_ver="$4"
ready_file="${5:-}"
prepared_file="${6:-}"
ts() { date "+%Y-%m-%dT%H:%M:%S%z"; }
log() { printf "%s [install.sh] %s\n" "$(ts)" "$*"; }

swapping=0
echo "$$" > "$stage/watcher.pid"
log "armed target=$target stage=$stage parent_pid=$parent_pid target_ver=$target_ver"

remove_stage() {
  rm -rf "$stage"
}
rollback() {
  log "WARN executing rollback for target=$target"
  if [ -d "$stage/previous.bundle" ]; then
    if [ -e "$target" ] && ! mv "$target" "$stage/failed.bundle"; then
      log "ERROR rollback could not move the new bundle; backup kept at $stage/previous.bundle"
      exit 1
    fi
    if ! mv "$stage/previous.bundle" "$target"; then
      log "ERROR rollback could not restore the old bundle; backup kept at $stage/previous.bundle"
      exit 1
    fi
  fi
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$target" >/dev/null 2>&1 || true
  if [ -f "$stage/relaunch" ]; then
    /usr/bin/open "$target" || true
  fi
  remove_stage
  log "rollback complete"
}
on_signal() {
  trap - HUP INT TERM
  if [ "$swapping" -eq 1 ]; then
    rollback
  else
    log "watcher stopped before swap"
  fi
  exit 0
}
trap on_signal HUP INT TERM

while kill -0 "$parent_pid" 2>/dev/null; do
  if [ -f "$stage/cancel" ]; then
    log "watcher canceled for stage=$stage"
    exit 0
  fi
  if [ ! -d "$stage/next.bundle" ]; then
    log "stage missing while waiting; exiting"
    exit 0
  fi
  sleep 0.5
done

if [ -f "$stage/cancel" ] || [ ! -d "$stage/next.bundle" ]; then
  log "watcher canceled or stage missing after parent exit; skipping swap"
  exit 0
fi
if [ ! -d "$target" ]; then
  log "WARN target bundle missing ($target); skipping swap"
  exit 0
fi

relaunch=0
if [ -f "$stage/relaunch" ]; then
  relaunch=1
fi
log "parent exited; begin swap (relaunch=$relaunch)"

swapping=1
if ! mv "$target" "$stage/previous.bundle"; then
  log "ERROR mv current bundle to previous.bundle failed"
  swapping=0
  if [ "$relaunch" -eq 1 ]; then
    /usr/bin/open "$target" || true
  fi
  remove_stage
  exit 1
fi
if ! mv "$stage/next.bundle" "$target"; then
  log "ERROR mv next.bundle to target failed"
  rollback
  exit 1
fi
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$target" >/dev/null 2>&1 || true

if [ "$relaunch" -eq 0 ]; then
  [ -n "$ready_file" ] && rm -f "$ready_file" || true
  [ -n "$prepared_file" ] && rm -f "$prepared_file" || true
  swapping=0
  remove_stage
  log "silent exit update to v$target_ver succeeded"
  exit 0
fi

log "bundle swapped into place; launching updated app"
opened=0
for attempt in 1 2 3 4 5; do
  if /usr/bin/open "$target"; then
    opened=1
    break
  fi
  log "WARN open attempt $attempt failed; retrying"
  sleep 0.5
done
if [ "$opened" -ne 1 ]; then
  log "ERROR open updated target failed"
  rollback
  exit 1
fi

count=0
while [ ! -f "$stage/started" ] || [ ! -s "$stage/started" ]; do
  count=$((count + 1))
  if [ "$count" -gt 60 ]; then
    if ! /usr/bin/pgrep -f "$target/Contents/MacOS/block" >/dev/null 2>&1; then
      log "ERROR updated process not running after 60s; rolling back"
      rollback
      exit 1
    fi
    log "WARN updated process did not acknowledge startup; backup kept at $stage/previous.bundle"
    exit 1
  fi
  sleep 1
done
swapping=0
log "handshake confirmed ($stage/started); update to v$target_ver succeeded"
remove_stage
`

const linuxAppImageInstallerScript = `#!/bin/sh
set -eu
target="$1"
next_bin="$2"
parent_pid="$3"
stage="${4:-}"
ready_file="${5:-}"
prepared_file="${6:-}"
ts() { date "+%Y-%m-%dT%H:%M:%S%z"; }
log() { printf "%s [install-linux.sh] %s\n" "$(ts)" "$*"; }

swapping=0
if [ -n "$stage" ] && [ -d "$stage" ]; then
  echo "$$" > "$stage/watcher.pid"
fi
log "armed parent_pid=$parent_pid target=$target"

on_signal() {
  trap - HUP INT TERM
  if [ "$swapping" -eq 0 ]; then
    log "watcher stopped before swap"
    exit 0
  fi
  exit 1
}
trap on_signal HUP INT TERM

while kill -0 "$parent_pid" 2>/dev/null; do
  if [ -n "$stage" ] && [ -f "$stage/cancel" ]; then
    log "watcher canceled"
    exit 0
  fi
  if [ ! -f "$next_bin" ]; then
    log "staged binary missing; exiting"
    exit 0
  fi
  sleep 0.5
done

if [ -n "$stage" ] && [ -f "$stage/cancel" ]; then
  log "watcher canceled after parent exit; skipping swap"
  exit 0
fi
if [ ! -f "$next_bin" ]; then
  log "staged binary missing after parent exit; skipping swap"
  exit 0
fi

relaunch=1
if [ -n "$stage" ] && [ ! -f "$stage/relaunch" ]; then
  relaunch=0
fi
log "parent exited; begin swap (relaunch=$relaunch)"

target_dir="$(dirname "$target")"
target_base="$(basename "$target")"
staged="$target_dir/.${target_base}.next.$$"
backup="$target_dir/.${target_base}.bak.$$"
swapped=0

cleanup() {
  rm -f "$staged"
  if [ "$swapped" -eq 0 ]; then
    rm -f "$backup"
  fi
}
trap cleanup EXIT

rollback() {
  log "rolling back AppImage to $backup"
  rm -f "$staged"
  if [ -f "$backup" ]; then
    mv -f "$backup" "$target" || true
  fi
}

swapping=1
cp "$next_bin" "$staged"
chmod 755 "$staged"
if [ -f "$target" ]; then
  cp -p "$target" "$backup"
fi
if ! mv -f "$staged" "$target"; then
  log "ERROR atomic swap failed"
  rollback
  exit 1
fi
swapped=1

if [ "$relaunch" -eq 0 ]; then
  rm -f "$backup" "$next_bin"
  [ -n "$ready_file" ] && rm -f "$ready_file" || true
  [ -n "$prepared_file" ] && rm -f "$prepared_file" || true
  [ -n "$stage" ] && rm -rf "$stage" || true
  swapping=0
  log "silent exit update of AppImage succeeded"
  exit 0
fi

log "swapped AppImage at $target; relaunching"
"$target" >/dev/null 2>&1 &
new_pid=$!
sleep 2
if ! kill -0 "$new_pid" 2>/dev/null; then
  log "ERROR updated AppImage exited immediately; rolling back"
  rollback
  "$target" >/dev/null 2>&1 &
  exit 1
fi
rm -f "$backup" "$next_bin"
[ -n "$ready_file" ] && rm -f "$ready_file" || true
[ -n "$prepared_file" ] && rm -f "$prepared_file" || true
[ -n "$stage" ] && rm -rf "$stage" || true
swapping=0
log "updated AppImage running (pid=$new_pid)"
`

// InstallReady verifies the staged package, flushes workspace data via flushBeforeQuit,
// spawns (or signals) the platform atomic replacement helper, and invokes quitApp.
func InstallReady(dataDir string, rec *VerifiedRecord, isEn bool, flushBeforeQuit func() error, quitApp func(func() error) error) error {
	if rec == nil || quitApp == nil {
		return errors.New("no staged update ready to install")
	}
	fromVer := CurrentVersion()
	logInfo("install.begin", "from_version", fromVer, "to_version", rec.Version, "archive", rec.ArchivePath)

	prepared, fastPath := usablePreparedStage(dataDir, rec)
	if !fastPath || !isPreparedWatcherActive(prepared) {
		if err := validateReadyFromOfficialSource(dataDir, fromVer, rec); err != nil {
			logError("install.verification_failed", "version", rec.Version, "archive", rec.ArchivePath, "err", err)
			return err
		}
	}

	installLogPath := InstallLogFilePath(dataDir)
	_ = os.MkdirAll(filepath.Dir(installLogPath), 0o755)

	switch runtime.GOOS {
	case "darwin":
		if fastPath && isPreparedWatcherActive(prepared) {
			flushStart := time.Now()
			if flushBeforeQuit != nil {
				if err := flushBeforeQuit(); err != nil {
					return fmt.Errorf("cannot save changes before updating: %w", err)
				}
			}
			logInfo("install.flush_ok", "elapsed_ms", time.Since(flushStart).Milliseconds())
			stRaw, _ := json.Marshal(installStageRecord{Path: prepared.Path, FromVersion: fromVer, Version: rec.Version})
			return quitApp(func() error {
				if err := os.WriteFile(stageRecordPath(dataDir), stRaw, 0o600); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(prepared.Path, "relaunch"), []byte("1\n"), 0o600); err != nil {
					_ = os.Remove(stageRecordPath(dataDir))
					return err
				}
				_ = os.Remove(preparedRecordPath(dataDir))
				logInfo("install.watcher_signaled_relaunch", "watcher_pid", prepared.WatcherPID, "stage", prepared.Path)
				return nil
			})
		}

		var bundle, stage string
		if fastPath {
			bundle, stage = prepared.Bundle, prepared.Path
			_ = os.Remove(preparedRecordPath(dataDir))
			if err := os.WriteFile(filepath.Join(stage, "install.sh"), []byte(macSwapInstallerScript), 0o700); err != nil {
				_ = os.RemoveAll(stage)
				return err
			}
			logInfo("install.prepared_stage", "stage", stage)
		} else if rec.ApplyMode == ApplyModeDeltaBundle {
			var err error
			if bundle, stage, err = reuseMacDeltaStage(rec); err != nil {
				return err
			}
			_ = os.Remove(preparedRecordPath(dataDir))
			logInfo("install.delta_bundle_stage", "stage", stage)
		} else {
			var err error
			if bundle, stage, err = buildMacStage(rec, isEn); err != nil {
				return err
			}
		}
		_ = os.Remove(filepath.Join(stage, "cancel"))
		if err := os.WriteFile(filepath.Join(stage, "relaunch"), []byte("1\n"), 0o600); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
		scriptPath := filepath.Join(stage, "install.sh")

		flushStart := time.Now()
		if flushBeforeQuit != nil {
			if err := flushBeforeQuit(); err != nil {
				_ = os.RemoveAll(stage)
				return fmt.Errorf("cannot save changes before updating: %w", err)
			}
		}
		stRaw, _ := json.Marshal(installStageRecord{Path: stage, FromVersion: fromVer, Version: rec.Version})
		if err := os.WriteFile(stageRecordPath(dataDir), stRaw, 0o600); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
		logInfo("install.flush_ok", "elapsed_ms", time.Since(flushStart).Milliseconds())

		logFile, _ := os.OpenFile(installLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		cmd := exec.Command("/bin/sh", scriptPath, bundle, stage, fmt.Sprintf("%d", os.Getpid()), rec.Version, readyRecordPath(dataDir), preparedRecordPath(dataDir))
		configureDetachedProcess(cmd)
		if logFile != nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
			defer logFile.Close()
		}
		err := startInstallerOnQuit(dataDir, cmd, quitApp)
		if err != nil {
			_ = os.RemoveAll(stage)
			_ = os.Remove(stageRecordPath(dataDir))
		}
		return err

	case "linux":
		target := strings.TrimSpace(os.Getenv("APPIMAGE"))
		if target == "" || !strings.HasSuffix(strings.ToLower(rec.ArchivePath), ".appimage") {
			if isEn {
				return errors.New("Please open the downloaded package to complete installation")
			}
			return errors.New("请打开已下载的安装包完成更新")
		}
		if fastPath && isPreparedWatcherActive(prepared) {
			if flushBeforeQuit != nil {
				if err := flushBeforeQuit(); err != nil {
					return fmt.Errorf("cannot save changes before updating: %w", err)
				}
			}
			return quitApp(func() error {
				if err := os.WriteFile(filepath.Join(prepared.Path, "relaunch"), []byte("1\n"), 0o600); err != nil {
					return err
				}
				_ = os.Remove(preparedRecordPath(dataDir))
				logInfo("install.watcher_signaled_relaunch", "watcher_pid", prepared.WatcherPID, "stage", prepared.Path)
				return nil
			})
		}
		if err := os.Chmod(rec.ArchivePath, 0o755); err != nil {
			logError("install.chmod_failed", "err", err)
			return err
		}
		stage, err := os.MkdirTemp("", "block-appimage-update-*")
		if err != nil {
			return err
		}
		scriptPath := filepath.Join(stage, "install.sh")
		if err := os.WriteFile(scriptPath, []byte(linuxAppImageInstallerScript), 0o700); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, "relaunch"), []byte("1\n"), 0o600); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
		if flushBeforeQuit != nil {
			if err := flushBeforeQuit(); err != nil {
				_ = os.RemoveAll(stage)
				return fmt.Errorf("cannot save changes before updating: %w", err)
			}
		}
		logFile, _ := os.OpenFile(installLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		cmd := exec.Command("/bin/sh", scriptPath, target, rec.ArchivePath, fmt.Sprintf("%d", os.Getpid()), stage, readyRecordPath(dataDir), preparedRecordPath(dataDir))
		configureDetachedProcess(cmd)
		if logFile != nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
			defer logFile.Close()
		}
		err = startInstallerOnQuit(dataDir, cmd, quitApp)
		if err != nil {
			_ = os.RemoveAll(stage)
		}
		return err

	case "windows":
		if rec.ApplyMode == ApplyModeDeltaExe {
			if filepath.Base(rec.ArchivePath) != deltaWindowsStagedName {
				return errors.New("invalid Windows delta update file")
			}
			if flushBeforeQuit != nil {
				if err := flushBeforeQuit(); err != nil {
					return fmt.Errorf("cannot save changes before updating: %w", err)
				}
			}
			if !fastPath || !isPreparedWatcherActive(prepared) {
				// Arm before quitting so a launch error leaves the app open.
				if err := PrepareInstall(dataDir, rec, true); err != nil {
					return err
				}
				prepared, fastPath = usablePreparedStage(dataDir, rec)
				if !fastPath || !isPreparedWatcherActive(prepared) {
					return errors.New("Windows update helper is unavailable")
				}
			}
			return quitApp(func() error {
				// Only record an attempt after all cancellable quit checks pass.
				// This also covers a helper blocked by Windows before it can log.
				if err := os.WriteFile(readyRecordPath(dataDir)+".delta-attempt", []byte(fromVer), 0o600); err != nil {
					logWarn("install.windows_attempt_record_failed", "err", err)
				}
				files.LogInfof("updater restart: mode=delta from=%s to=%s", fromVer, rec.Version)
				if err := os.WriteFile(filepath.Join(prepared.Path, "relaunch"), []byte("1\n"), 0o600); err != nil {
					return err
				}
				_ = os.Remove(preparedRecordPath(dataDir))
				logInfo("install.watcher_signaled_relaunch", "watcher_pid", prepared.WatcherPID, "stage", prepared.Path)
				return nil
			})
		}

		if !strings.HasSuffix(strings.ToLower(rec.ArchivePath), ".exe") {
			return errors.New("invalid Windows installer")
		}
		if flushBeforeQuit != nil {
			if err := flushBeforeQuit(); err != nil {
				return fmt.Errorf("cannot save changes before updating: %w", err)
			}
		}
		// Mark relaunch on any active exit-watcher before launching the /UPDATE installer
		// so both don't race to run NSIS. Restore if launch fails (e.g. UAC canceled).
		relaunchMarker := ""
		if fastPath && prepared.Path != "" {
			relaunchMarker = filepath.Join(prepared.Path, "relaunch")
			_ = os.WriteFile(relaunchMarker, []byte("1\n"), 0o600)
		}
		// Launch the silent updater BEFORE quitting so any UAC cancellation
		// (only needed for legacy/machine-wide Program Files installs) keeps
		// Block open and ready.
		if err := launchWindowsUpdater(rec.ArchivePath); err != nil {
			if relaunchMarker != "" {
				_ = os.Remove(relaunchMarker)
			}
			logError("install.windows_launch_failed", "err", err)
			return err
		}
		files.LogInfof("updater restart: mode=full from=%s to=%s", fromVer, rec.Version)
		logInfo("install.windows_installer_launched", "path", rec.ArchivePath)
		return quitApp(func() error {
			if fastPath {
				disarmPreparedStage(prepared)
				_ = os.Remove(preparedRecordPath(dataDir))
			}
			return nil
		})
	}

	return errors.New("unsupported platform for automatic install")
}

func startInstallerOnQuit(dataDir string, cmd *exec.Cmd, quitApp func(func() error) error) error {
	return quitApp(func() error {
		if err := cmd.Start(); err != nil {
			logError("install.spawn_helper_failed", "err", err)
			return err
		}
		logInfo("install.helper_spawned", "helper_pid", cmd.Process.Pid)
		_ = cmd.Process.Release()
		return nil
	})
}

// buildMacStage stages the bundle from the DMG beside the running app, verifies it and writes
// the swap script. It is the slow half of a macOS install and can run ahead of time via PrepareInstall.
func buildMacStage(rec *VerifiedRecord, isEn bool) (bundle, stage string, err error) {
	bundle, err = installedMacBundle()
	if err != nil {
		logError("install.not_app_bundle", "err", err)
		if isEn {
			return "", "", errors.New("Updates can only be installed from a packaged Block.app")
		}
		return "", "", errors.New("仅打包后的 Block.app 支持原位重启更新")
	}
	if strings.Contains(bundle, "/AppTranslocation/") || strings.HasPrefix(bundle, "/Volumes/") {
		logError("install.readonly_location", "bundle", bundle)
		if isEn {
			return "", "", errors.New("Move Block.app to /Applications before installing updates")
		}
		return "", "", errors.New("请先将 Block 移入「应用程序」文件夹后再执行更新")
	}
	parent := filepath.Dir(bundle)
	probe, err := os.CreateTemp(parent, ".block-writecheck-*")
	if err != nil {
		logError("install.permission_denied", "parent", parent, "err", err)
		if isEn {
			return "", "", fmt.Errorf("No write permission in %s", parent)
		}
		return "", "", fmt.Errorf("应用所在目录无写入权限：%s", parent)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)

	stage, err = os.MkdirTemp(parent, stageDirPrefix)
	if err != nil {
		logError("install.stage_mkdir_failed", "stage", stage, "err", err)
		return "", "", err
	}
	markMacNeverIndex(stage)
	nextApp, err := prepareMacAppFromDMG(rec.ArchivePath, stage, rec.Version)
	if err != nil {
		_ = os.RemoveAll(stage)
		return "", "", err
	}
	_ = exec.Command(lsregisterBinary, "-u", nextApp).Run()
	if err := validateMacBundle(nextApp, rec.Version); err != nil {
		_ = os.RemoveAll(stage)
		logError("install.stage_validate_failed", "err", err)
		return "", "", err
	}
	scriptPath := filepath.Join(stage, "install.sh")
	if err := os.WriteFile(scriptPath, []byte(macSwapInstallerScript), 0o700); err != nil {
		_ = os.RemoveAll(stage)
		logError("install.write_script_failed", "err", err)
		return "", "", err
	}
	return bundle, stage, nil
}

// reuseMacDeltaStage validates and arms an already-materialized macOS delta stage directory
// (skipping DMG hdiutil attach and ditto) so it flows into macSwapInstallerScript directly.
func reuseMacDeltaStage(rec *VerifiedRecord) (bundle, stage string, err error) {
	bundle, err = installedMacBundle()
	if err != nil {
		return "", "", err
	}
	if livesInUpdateStage(bundle) || strings.Contains(bundle, "/AppTranslocation/") || strings.HasPrefix(bundle, "/Volumes/") {
		return "", "", errors.New("cannot apply macOS delta update from read-only or staged bundle")
	}
	cleanArchive := filepath.Clean(rec.ArchivePath)
	stage = filepath.Dir(cleanArchive)
	if filepath.Base(cleanArchive) != "next.bundle" ||
		filepath.Dir(stage) != filepath.Dir(bundle) ||
		!stageDirPattern.MatchString(filepath.Base(stage)) {
		return "", "", fmt.Errorf("%w: invalid macOS delta stage path", errStagedIntegrity)
	}
	stageInfo, err := os.Lstat(stage)
	if err != nil || !stageInfo.IsDir() || stageInfo.Mode()&os.ModeSymlink != 0 || macInstallerOwnsStage(stage) {
		return "", "", fmt.Errorf("%w: invalid macOS delta stage directory", errStagedIntegrity)
	}
	st, err := os.Lstat(cleanArchive)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%w: staged macOS delta bundle is missing", errStagedIntegrity)
	}
	scriptPath := filepath.Join(stage, "install.sh")
	if err := os.WriteFile(scriptPath, []byte(macSwapInstallerScript), 0o700); err != nil {
		return "", "", err
	}
	return bundle, stage, nil
}
