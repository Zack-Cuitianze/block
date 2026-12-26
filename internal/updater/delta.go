package updater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"block/internal/files"
	"block/internal/updater/bpatch"
)

const (
	ApplyModeFull        = ""
	ApplyModeDeltaBundle = "delta_bundle"
	ApplyModeDeltaExe    = "delta_exe"

	deltaWindowsStagedName = "block.exe.new"
)

var (
	deltaAssetNameRe = regexp.MustCompile(`^block-(macos-arm64|macos-x64|windows-x64|linux-x64)-delta-(\d+\.\d+\.\d+)-to-(\d+\.\d+\.\d+)\.bpatch$`)

	deltaTargetToFullAsset = map[string]string{
		"macos-arm64": "block-macos-arm64.dmg",
		"macos-x64":   "block-macos-x64.dmg",
		"windows-x64": "block-windows-x64-setup.exe",
		"linux-x64":   "block-linux-x64.AppImage",
	}
)

func isStrictLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func decodeSHA256Hex32(s string) ([32]byte, error) {
	var out [32]byte
	if !isStrictLowerHexSHA256(s) {
		return out, errors.New("invalid sha256 hex")
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return out, errors.New("invalid sha256 hex")
	}
	copy(out[:], b)
	return out, nil
}

func isDeltaAssetName(name string) bool {
	return deltaAssetNameRe.MatchString(strings.TrimSpace(name))
}

func parseDeltaAssetName(name string) (target, fullAsset, fromVer, toVer string, ok bool) {
	m := deltaAssetNameRe.FindStringSubmatch(name)
	if len(m) != 4 {
		return "", "", "", "", false
	}
	fullAsset = deltaTargetToFullAsset[m[1]]
	if fullAsset == "" || !allowlistedInstallers[fullAsset] {
		return "", "", "", "", false
	}
	return m[1], fullAsset, m[2], m[3], true
}

func matchesOfficialReleaseURL(downloadURL, tag, assetName string) bool {
	cleanTag := strings.TrimSpace(tag)
	if cleanTag == "" || assetName == "" {
		return false
	}
	vTag := cleanTag
	if !strings.HasPrefix(strings.ToLower(cleanTag), "v") {
		vTag = "v" + cleanTag
	}
	expected := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", PublicRepo, url.PathEscape(cleanTag), assetName)
	expectedV := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", PublicRepo, url.PathEscape(vTag), assetName)
	return downloadURL == expected || downloadURL == expectedV
}

// IsTrustedDeltaAsset verifies that an incremental patch entry belongs to the official repo,
// matches the strict filename & version allowlist, carries valid lowercase SHA-256 digests,
// and uses a supported bpatch format.
func IsTrustedDeltaAsset(tag string, delta DeltaAsset) bool {
	_, expectedAsset, fromVer, toVer, ok := parseDeltaAssetName(delta.Name)
	if !ok {
		return false
	}
	if delta.Asset != expectedAsset {
		return false
	}
	if delta.FromVersion != fromVer || CompareVersion(fromVer, toVer) >= 0 {
		return false
	}
	tagVer, _, _, tagOK := ParseReleaseTag(tag)
	if !tagOK || tagVer != toVer {
		return false
	}
	if !matchesOfficialReleaseURL(delta.DownloadURL, tag, delta.Name) {
		return false
	}
	if delta.SHA256 != "" {
		if !isStrictLowerHexSHA256(delta.SHA256) {
			return false
		}
	} else if !isStrictLowerHexSHA256(strings.TrimPrefix(delta.Digest, "sha256:")) {
		return false
	}
	if !isStrictLowerHexSHA256(delta.FromSHA256) || !isStrictLowerHexSHA256(delta.ToSHA256) {
		return false
	}
	if _, ok := deltaFormatCodec(delta.Format); !ok || (delta.Format == bpatch.FormatChunks) != (fromVer == bpatch.ChunkBaseline) {
		return false
	}
	if delta.Size < bpatch.HeaderSize || delta.Size > maxUpdateBytes {
		return false
	}
	return true
}

func deltaFormatCodec(format string) (uint8, bool) {
	switch format {
	case bpatch.FormatBrotli:
		return bpatch.CodecBrotli, true
	case bpatch.FormatXZ:
		return bpatch.CodecXZ, true
	case bpatch.FormatChunks:
		return bpatch.CodecChunks, true
	default:
		return 0, false
	}
}

// The releases API supplies asset digests but no bpatch headers. Recover the
// two relevant entries by exact tag when the feed was missing or incomplete.
// Never mix a different installer or release channel into the selection.
func recoverDeltaMetadata(ctx context.Context, entry ReleaseEntry, asset ReleaseAsset) []DeltaAsset {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw := entry.apiAssets
	if raw == nil {
		ch := ReleaseStable
		if entry.IsNightly() {
			ch = ReleaseNightly
		}
		release, assets, err := fetchOfficialReleaseRawByTagForChannel(ctx, entry.Tag, ch)
		if err != nil || release == nil || release.Tag != entry.Tag {
			return nil
		}
		raw = assets
	}
	parent, inPlace, _ := PickPlatformAsset(raw, runtime.GOOS, runtime.GOARCH)
	if !inPlace || parent == nil || parent.Name != asset.Name || parent.DownloadURL != asset.DownloadURL ||
		parent.EffectiveSHA256() != asset.EffectiveSHA256() || parent.Size != asset.Size {
		return nil
	}
	var deltas []DeltaAsset
	for _, a := range raw {
		_, full, from, to, ok := parseDeltaAssetName(a.Name)
		if !ok || full != asset.Name || to != entry.Version || (from != CurrentVersion() && from != bpatch.ChunkBaseline) {
			continue
		}
		if delta, err := officialDeltaHeader(ctx, entry.Tag, a); err == nil {
			deltas = append(deltas, delta)
		}
	}
	return deltas
}

func officialDeltaHeader(ctx context.Context, tag string, a ReleaseAsset) (DeltaAsset, error) {
	target, full, from, _, ok := parseDeltaAssetName(a.Name)
	if !ok || !matchesOfficialReleaseURL(a.DownloadURL, tag, a.Name) || a.EffectiveSHA256() == "" ||
		a.Size < bpatch.HeaderSize || a.Size > maxUpdateBytes {
		return DeltaAsset{}, errors.New("invalid official delta metadata")
	}
	body, _, err := openDownloadBytes(ctx, a.DownloadURL, 0, bpatch.HeaderSize, a.Size)
	if err != nil {
		return DeltaAsset{}, err
	}
	defer body.Close()
	h, err := bpatch.ParseHeader(body)
	if err != nil {
		return DeltaAsset{}, err
	}
	d := DeltaAsset{Asset: full, FromVersion: from, Name: a.Name, DownloadURL: a.DownloadURL, Format: h.FormatName(),
		FromSHA256: h.FromHex(), ToSHA256: h.ToHex(), SHA256: a.EffectiveSHA256(), Size: a.Size}
	if (h.Kind == bpatch.KindMacBundle) != strings.HasPrefix(target, "macos-") || !IsTrustedDeltaAsset(tag, d) {
		return DeltaAsset{}, errors.New("untrusted official delta header")
	}
	return d, nil
}

type deltaSelection struct {
	Delta       DeltaAsset
	BasePath    string // The real installation, also used for chunk matching.
	Bases       deltaBases
	ExpectedHdr bpatch.Header
	Prefix      []DeltaAsset
}

// Prefer a direct patch, then a chain of exact patches, then matching blocks
// regardless of the installed release channel or distance to the target.
func selectDeltasForDownload(dataDir string, entry ReleaseEntry, asset ReleaseAsset, currentVersion string) ([]deltaSelection, string) {
	if len(entry.Deltas) == 0 || asset.Size <= 0 {
		return nil, "no_delta_metadata"
	}
	candidates := make([]DeltaAsset, 0, len(entry.Deltas))
	for _, d := range entry.Deltas {
		if !IsTrustedDeltaAsset(entry.Tag, d) {
			continue
		}
		if d.Asset != asset.Name {
			continue
		}
		if d.Format != bpatch.FormatChunks && d.Size >= asset.Size {
			continue
		}
		candidates = append(candidates, d)
	}
	if len(candidates) == 0 {
		return nil, "no_platform_patch"
	}

	var (
		basePath string
		baseHex  string
		kind     uint8
	)

	switch runtime.GOOS {
	case "darwin":
		bundle, err := installedMacBundle()
		if err != nil || livesInUpdateStage(bundle) {
			return nil, "mac_not_bundle"
		}
		if strings.Contains(bundle, "/AppTranslocation/") || strings.HasPrefix(bundle, "/Volumes/") {
			return nil, "mac_readonly_location"
		}
		parent := filepath.Dir(bundle)
		probe, err := os.CreateTemp(parent, ".block-writecheck-*")
		if err != nil {
			return nil, "mac_parent_unwritable"
		}
		probeName := probe.Name()
		_ = probe.Close()
		_ = os.Remove(probeName)

		_, hexDigest, err := bpatch.HashMacBundleBase(bundle)
		if err != nil || !isStrictLowerHexSHA256(hexDigest) {
			return nil, "mac_base_hash_failed"
		}
		basePath = bundle
		baseHex = hexDigest
		kind = bpatch.KindMacBundle

	case "windows":
		exePath, ok := isWindowsDeltaEligible()
		if !ok {
			return nil, "windows_ineligible"
		}
		_, hexDigest, err := bpatch.HashFile(exePath)
		if err != nil || !isStrictLowerHexSHA256(hexDigest) {
			return nil, "windows_base_hash_failed"
		}
		basePath = exePath
		baseHex = hexDigest
		kind = bpatch.KindFile

	case "linux":
		if asset.Name != "block-linux-x64.AppImage" {
			return nil, "linux_not_appimage"
		}
		appImage := strings.TrimSpace(os.Getenv("APPIMAGE"))
		if appImage == "" {
			return nil, "linux_no_appimage_env"
		}
		st, err := os.Stat(appImage)
		if err != nil || !st.Mode().IsRegular() {
			return nil, "linux_appimage_unreadable"
		}
		_, hexDigest, err := bpatch.HashFile(appImage)
		if err != nil || !isStrictLowerHexSHA256(hexDigest) {
			return nil, "linux_base_hash_failed"
		}
		basePath = appImage
		baseHex = hexDigest
		kind = bpatch.KindFile

	default:
		return nil, "unsupported_os"
	}

	// The installed file may already be a different official release. Use a
	// direct patch for either verified base, preferring the stable clone when
	// the bytes are identical. History is keyed by the running version.
	bases := deltaBases{baseHex: basePath}
	if kind == bpatch.KindMacBundle {
		bases.addRunningMacBundle(dataDir)
	}
	fullAssetSHA := asset.EffectiveSHA256()
	var best, chunks *DeltaAsset
	finals := make(map[string]*DeltaAsset)
	for i := range candidates {
		d := &candidates[i]
		// Linux AppImage delta restores the exact official full AppImage file.
		if runtime.GOOS == "linux" && fullAssetSHA != "" && d.ToSHA256 != fullAssetSHA {
			continue
		}
		if d.Format == bpatch.FormatChunks {
			chunks = d
			continue
		}
		finals[d.FromVersion] = d
		if _, ok := bases[d.FromSHA256]; !ok {
			continue
		}
		if best == nil || (d.FromSHA256 != best.FromSHA256 && d.Size < best.Size) {
			best = d
			continue
		}
		if d.FromSHA256 == best.FromSHA256 {
			curBestMatchesVer := best.FromVersion == currentVersion
			candMatchesVer := d.FromVersion == currentVersion
			if (candMatchesVer && !curBestMatchesVer) || (candMatchesVer == curBestMatchesVer && d.Size < best.Size) {
				best = d
			}
		}
	}
	var prefix []DeltaAsset
	if best == nil {
		best, prefix = planDeltaChain(entry, asset, currentVersion, finals)
	}
	var selected []deltaSelection
	for _, d := range []*DeltaAsset{best, chunks} {
		if d == nil {
			continue
		}
		// All three fields were validated by IsTrustedDeltaAsset above.
		codec, _ := deltaFormatCodec(d.Format)
		from, _ := decodeSHA256Hex32(d.FromSHA256)
		to, _ := decodeSHA256Hex32(d.ToSHA256)
		selected = append(selected, deltaSelection{Delta: *d, BasePath: basePath, Bases: bases, Prefix: prefix,
			ExpectedHdr: bpatch.Header{Codec: codec, Kind: kind, FromSHA256: from, ToSHA256: to}})
		prefix = nil
	}
	if len(selected) == 0 {
		return nil, "no_baseline_match"
	}
	return selected, ""
}

// Historical links carry only the patch checksum. Check their base from
// the first 80 bytes, before showing or downloading the rest of the patch.
// The complete patch digest and the output are still verified independently.
func (s *deltaSelection) checkPatchHeader(r io.Reader) error {
	h, err := bpatch.ParseHeader(r)
	if err != nil {
		return err
	}
	if s.Delta.Format == "" {
		_, err = s.Bases.intermediateInput(h, s.ExpectedHdr.Kind)
		return err
	}
	if h != s.ExpectedHdr {
		return errors.New("delta header does not match feed metadata")
	}
	return nil
}

func downloadDeltaPatch(
	ctx context.Context, entry ReleaseEntry, asset ReleaseAsset, sel *deltaSelection, patchPartPath string,
	route downloadRoute, onProgress DownloadProgressCallback,
) (int64, string, bool, error) {
	delta := sel.Delta
	expectedPatchSHA := delta.EffectiveSHA256()
	cands := route.candidates(delta.DownloadURL)
	if len(cands) == 0 {
		return 0, "", false, errors.New("untrusted delta download URL")
	}

	logInfo("download.delta_start",
		"version", entry.Version,
		"asset", delta.Name,
		"format", delta.Format,
		"delta_bytes", delta.Size,
		"full_bytes", asset.Size,
		"mode", route.mode,
		"candidates", len(cands),
	)

	transferSize := delta.Size
	var usedChannel string
	var lastErr error
	for idx, cand := range cands {
		if ctx.Err() != nil {
			_ = os.Remove(patchPartPath)
			return 0, "", false, ctx.Err()
		}
		_ = os.Remove(patchPartPath)
		started := time.Now()
		logInfo("download.attempt", "version", entry.Version, "asset", delta.Name, "attempt", idx+1, "host", cand.Host)
		var err error
		if delta.Format == bpatch.FormatChunks {
			transferSize, err = downloadChunkPatch(ctx, cand, patchPartPath, sel, asset.Size, onProgress)
			if errors.Is(err, errChunksUnavailable) {
				return 0, "", false, err
			}
		} else {
			err = downloadOneSource(ctx, cand, patchPartPath, delta.Size, expectedPatchSHA, onProgress, sel.checkPatchHeader)
			if errors.Is(err, errDeltaBaseMismatch) {
				// Another source can still supply the correct header.
				lastErr = err
				continue
			}
		}
		elapsedMs := time.Since(started).Milliseconds()
		if err == nil {
			usedChannel = cand.Channel
			lastErr = nil
			logInfo("download.delta_checksum_matched", "version", entry.Version, "asset", delta.Name, "channel", cand.Channel, "host", cand.Host, "downloaded_bytes", transferSize, "elapsed_ms", elapsedMs)
			break
		}
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			_ = os.Remove(patchPartPath)
			return 0, "", false, ctx.Err()
		}
		kind, sanErr := classifyNetworkError(err, 0)
		logWarn("download.delta_source_failed", "version", entry.Version, "attempt", idx+1, "asset", delta.Name, "channel", cand.Channel, "host", cand.Host, "elapsed_ms", elapsedMs, "err_kind", kind, "err", sanErr)
		lastErr = err
	}
	if lastErr != nil {
		return 0, "", false, lastErr
	}

	verified := entry.signedMirror || usedChannel == ChannelGitHub
	if !verified {
		patch := ReleaseAsset{Name: delta.Name, DownloadURL: delta.DownloadURL, SHA256: expectedPatchSHA}
		if matched, verifyErr := verifyAssetDigestAgainstOfficialGitHub(ctx, entry, patch); verifyErr != nil {
			return 0, "", false, verifyErr
		} else if matched {
			verified = true
			logInfo("download.official_digest_matched", "version", entry.Version, "asset", delta.Name)
		}
	}

	return transferSize, usedChannel, verified, nil
}

func downloadAndApplyDelta(
	ctx context.Context,
	dataDir string,
	entry ReleaseEntry,
	asset ReleaseAsset,
	sel *deltaSelection,
	route downloadRoute,
	onProgress DownloadProgressCallback,
	commitGuard ...func(commit func() error) error,
) (*VerifiedRecord, error) {
	if sel == nil {
		return nil, errors.New("missing delta selection")
	}
	delta := sel.Delta
	expectedPatchSHA := delta.EffectiveSHA256()
	verDir := filepath.Join(updatesRoot(dataDir), entry.Version)
	if err := os.MkdirAll(verDir, 0o700); err != nil {
		return nil, err
	}
	markMacNeverIndex(updatesRoot(dataDir))
	markMacNeverIndex(verDir)

	tempDir, err := os.MkdirTemp(verDir, ".delta-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tempDir)
	patchPartPath := filepath.Join(tempDir, delta.Name)

	bases := sel.Bases
	var prefixBytes int64
	for _, d := range sel.Prefix {
		prefixBytes += d.Size
	}
	total := prefixBytes + delta.Size
	progress := func(offset int64) DownloadProgressCallback {
		if onProgress == nil || len(sel.Prefix) == 0 {
			return onProgress
		}
		return func(done, _ int64, speed float64, channel string, preparing bool) {
			onProgress(offset+done, total, speed, channel, preparing && offset+done == total)
		}
	}
	if len(sel.Prefix) > 0 {
		logInfo("download.delta_chain", "version", entry.Version, "hops", len(sel.Prefix)+1,
			"transfer_bytes", total, "full_bytes", asset.Size)
	}
	var offset int64
	prefixVerified := true
	for i, d := range sel.Prefix {
		_, _, _, to, _ := parseDeltaAssetName(d.Name)
		intermediate := ReleaseEntry{Tag: "v" + to, Version: to, Channel: entry.Channel, Prerelease: entry.Prerelease}
		path := filepath.Join(tempDir, d.Name)
		step := deltaSelection{Delta: d, Bases: bases, ExpectedHdr: bpatch.Header{Kind: sel.ExpectedHdr.Kind}}
		_, _, verified, err := downloadDeltaPatch(ctx, intermediate, asset, &step, path,
			route, progress(offset))
		if err != nil {
			return nil, err
		}
		prefixVerified = prefixVerified && verified
		bases, err = applyIntermediate(ctx, tempDir, bases, path, i, sel.ExpectedHdr.Kind)
		if err != nil {
			return nil, err
		}
		offset += d.Size
	}
	applyBase := sel.BasePath
	if delta.Format != bpatch.FormatChunks {
		applyBase = bases[delta.FromSHA256]
		if applyBase == "" {
			return nil, errDeltaBaseMismatch
		}
	}
	transferSize, usedChannel, verified, err := downloadDeltaPatch(ctx, entry, asset, sel, patchPartPath,
		route, progress(offset))
	if err != nil {
		return nil, err
	}
	transferSize += offset

	hdr, err := bpatch.ReadHeaderFile(patchPartPath)
	if err != nil {
		return nil, fmt.Errorf("read delta header failed: %w", err)
	}
	if hdr.FormatName() != delta.Format ||
		hdr.Kind != sel.ExpectedHdr.Kind ||
		hdr.FromHex() != delta.FromSHA256 ||
		hdr.ToHex() != delta.ToSHA256 {
		return nil, errors.New("delta header does not match feed metadata")
	}

	recRelCh := ReleaseStable
	if entry.IsNightly() {
		recRelCh = ReleaseNightly
	}

	runCommit := func(doCommit func() error) error {
		if len(commitGuard) > 0 && commitGuard[0] != nil {
			return commitGuard[0](doCommit)
		}
		return doCommit()
	}

	applyStart := time.Now()
	switch runtime.GOOS {
	case "darwin":
		parent := filepath.Dir(sel.BasePath)
		stage, err := os.MkdirTemp(parent, stageDirPrefix)
		if err != nil {
			return nil, fmt.Errorf("create macOS delta stage failed: %w", err)
		}
		stageCommitted := false
		defer func() {
			if !stageCommitted {
				_ = os.RemoveAll(stage)
			}
		}()
		markMacNeverIndex(stage)

		nextBundle := filepath.Join(stage, "next.bundle")
		gotToHex, err := bpatch.ApplyMacBundle(patchPartPath, applyBase, nextBundle, &sel.ExpectedHdr)
		if err != nil {
			return nil, fmt.Errorf("apply macOS delta failed: %w", err)
		}
		if !strings.EqualFold(gotToHex, delta.ToSHA256) {
			return nil, errors.New("macOS delta output digest mismatch")
		}
		_ = exec.Command(lsregisterBinary, "-u", nextBundle).Run()
		if err := validateMacBundle(nextBundle, entry.Version); err != nil {
			return nil, fmt.Errorf("validate macOS delta bundle failed: %w", err)
		}
		scriptPath := filepath.Join(stage, "install.sh")
		if err := os.WriteFile(scriptPath, []byte(macSwapInstallerScript), 0o700); err != nil {
			return nil, fmt.Errorf("write macOS swap script failed: %w", err)
		}

		rec := &VerifiedRecord{
			Version:        entry.Version,
			Tag:            entry.Tag,
			AssetName:      asset.Name,
			DownloadURL:    asset.DownloadURL,
			SHA256:         asset.EffectiveSHA256(),
			Size:           transferSize,
			ArchivePath:    nextBundle,
			PublishedAt:    entry.PublishedAt,
			ReleaseURL:     entry.HTMLURL,
			Channel:        usedChannel,
			ReleaseChannel: recRelCh,
			InPlace:        true,
			ApplyMode:      ApplyModeDeltaBundle,
			DeltaAssetName: delta.Name,
			DeltaSHA256:    expectedPatchSHA,
			TargetSHA256:   delta.ToSHA256,
			deltaVerified:  prefixVerified && verified,
		}
		if err := runCommit(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			discardPreparedStage(dataDir)
			p := preparedStageRecord{
				Path:        stage,
				Bundle:      sel.BasePath,
				Version:     entry.Version,
				ArchivePath: nextBundle,
				SHA256:      rec.SHA256,
				ApplyMode:   ApplyModeDeltaBundle,
			}
			if err := writePreparedStage(dataDir, p); err != nil {
				return err
			}
			raw, err := json.MarshalIndent(rec, "", "  ")
			if err != nil {
				return err
			}
			if err := files.WriteFileAtomic(readyRecordPath(dataDir), raw, 0o600); err != nil {
				return err
			}
			stageCommitted = true
			return nil
		}); err != nil {
			return nil, err
		}
		logInfo("download.delta_applied",
			"version", entry.Version,
			"asset", delta.Name,
			"apply_mode", ApplyModeDeltaBundle,
			"elapsed_ms", time.Since(applyStart).Milliseconds(),
		)
		return rec, nil

	case "windows":
		nextExeTmp := filepath.Join(tempDir, deltaWindowsStagedName)
		gotToHex, err := bpatch.ApplyFile(patchPartPath, applyBase, nextExeTmp, &sel.ExpectedHdr)
		if err != nil {
			return nil, fmt.Errorf("apply Windows delta failed: %w", err)
		}
		if !strings.EqualFold(gotToHex, delta.ToSHA256) {
			return nil, errors.New("Windows delta output digest mismatch")
		}
		finalExePath := filepath.Join(verDir, deltaWindowsStagedName)
		rec := &VerifiedRecord{
			Version:        entry.Version,
			Tag:            entry.Tag,
			AssetName:      asset.Name,
			DownloadURL:    asset.DownloadURL,
			SHA256:         asset.EffectiveSHA256(),
			Size:           transferSize,
			ArchivePath:    finalExePath,
			PublishedAt:    entry.PublishedAt,
			ReleaseURL:     entry.HTMLURL,
			Channel:        usedChannel,
			ReleaseChannel: recRelCh,
			InPlace:        true,
			ApplyMode:      ApplyModeDeltaExe,
			DeltaAssetName: delta.Name,
			DeltaSHA256:    expectedPatchSHA,
			TargetSHA256:   delta.ToSHA256,
			deltaVerified:  prefixVerified && verified,
		}
		if err := runCommit(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_ = os.Remove(finalExePath)
			if err := os.Rename(nextExeTmp, finalExePath); err != nil {
				return err
			}
			raw, err := json.MarshalIndent(rec, "", "  ")
			if err != nil {
				return err
			}
			return files.WriteFileAtomic(readyRecordPath(dataDir), raw, 0o600)
		}); err != nil {
			return nil, err
		}
		logInfo("download.delta_applied",
			"version", entry.Version,
			"asset", delta.Name,
			"apply_mode", ApplyModeDeltaExe,
			"elapsed_ms", time.Since(applyStart).Milliseconds(),
		)
		return rec, nil

	case "linux":
		nextAppImageTmp := filepath.Join(tempDir, asset.Name)
		gotToHex, err := bpatch.ApplyFile(patchPartPath, applyBase, nextAppImageTmp, &sel.ExpectedHdr)
		if err != nil {
			return nil, fmt.Errorf("apply Linux AppImage delta failed: %w", err)
		}
		expectedFullSHA := asset.EffectiveSHA256()
		if !strings.EqualFold(gotToHex, expectedFullSHA) {
			return nil, errors.New("Linux AppImage delta output digest mismatch")
		}
		finalPath := filepath.Join(verDir, asset.Name)
		rec := &VerifiedRecord{
			Version:        entry.Version,
			Tag:            entry.Tag,
			AssetName:      asset.Name,
			DownloadURL:    asset.DownloadURL,
			SHA256:         expectedFullSHA,
			Size:           transferSize,
			ArchivePath:    finalPath,
			PublishedAt:    entry.PublishedAt,
			ReleaseURL:     entry.HTMLURL,
			Channel:        usedChannel,
			ReleaseChannel: recRelCh,
			InPlace:        true,
		}
		if err := runCommit(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_ = os.Remove(finalPath)
			if err := os.Rename(nextAppImageTmp, finalPath); err != nil {
				return err
			}
			raw, err := json.MarshalIndent(rec, "", "  ")
			if err != nil {
				return err
			}
			return files.WriteFileAtomic(readyRecordPath(dataDir), raw, 0o600)
		}); err != nil {
			return nil, err
		}
		logInfo("download.delta_applied",
			"version", entry.Version,
			"asset", delta.Name,
			"apply_mode", "appimage_full",
			"elapsed_ms", time.Since(applyStart).Milliseconds(),
		)
		return rec, nil

	default:
		return nil, errors.New("unsupported platform for delta apply")
	}
}

func validateDeltaReadyFromOfficialSourceForChannel(dataDir string, rec *VerifiedRecord, relCh ReleaseChannel) error {
	switch rec.ApplyMode {
	case ApplyModeDeltaBundle:
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("%w: delta bundle record is not valid on this platform", errStagedIntegrity)
		}
	case ApplyModeDeltaExe:
		if runtime.GOOS != "windows" {
			return fmt.Errorf("%w: delta executable record is not valid on this platform", errStagedIntegrity)
		}
	default:
		return fmt.Errorf("%w: unknown staged apply mode", errStagedIntegrity)
	}

	_, expectedFullAsset, fromVer, toVer, ok := parseDeltaAssetName(rec.DeltaAssetName)
	if !ok || expectedFullAsset != rec.AssetName || toVer != rec.Version || CompareVersion(fromVer, toVer) >= 0 {
		return fmt.Errorf("%w: staged delta asset metadata is invalid", errStagedIntegrity)
	}
	deltaSHA := normalizeSHA256Hex(rec.DeltaSHA256)
	targetSHA := normalizeSHA256Hex(rec.TargetSHA256)
	if deltaSHA == "" || targetSHA == "" {
		return fmt.Errorf("%w: staged delta digests are missing or invalid", errStagedIntegrity)
	}

	// Verify local staged payload first before contacting GitHub.
	switch rec.ApplyMode {
	case ApplyModeDeltaBundle:
		bundle, err := installedMacBundle()
		if err != nil || livesInUpdateStage(bundle) {
			return fmt.Errorf("%w: cannot locate installed macOS bundle", errStagedIntegrity)
		}
		cleanArchive := filepath.Clean(rec.ArchivePath)
		stage := filepath.Dir(cleanArchive)
		if filepath.Base(cleanArchive) != "next.bundle" ||
			filepath.Dir(stage) != filepath.Dir(bundle) ||
			!stageDirPattern.MatchString(filepath.Base(stage)) {
			return fmt.Errorf("%w: staged macOS delta bundle path is outside expected stage", errStagedIntegrity)
		}
		stageInfo, err := os.Lstat(stage)
		if err != nil || !stageInfo.IsDir() || stageInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: staged macOS delta stage directory is invalid", errStagedIntegrity)
		}
		st, err := os.Lstat(cleanArchive)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: staged macOS delta bundle is missing or invalid", errStagedIntegrity)
		}
		if err := validateMacBundle(cleanArchive, rec.Version); err != nil {
			return fmt.Errorf("%w: %v", errStagedIntegrity, err)
		}
		_, gotHex, err := bpatch.HashMacBundle(cleanArchive)
		if err != nil || !strings.EqualFold(gotHex, targetSHA) {
			return fmt.Errorf("%w: staged macOS delta bundle hash mismatch", errStagedIntegrity)
		}

	case ApplyModeDeltaExe:
		if _, eligible := isWindowsDeltaEligible(); !eligible {
			return fmt.Errorf("%w: current Windows installation is not eligible for delta apply", errStagedIntegrity)
		}
		expected := filepath.Join(updatesRoot(dataDir), rec.Version, deltaWindowsStagedName)
		if filepath.Clean(rec.ArchivePath) != expected {
			return fmt.Errorf("%w: staged Windows delta path does not match cache directory", errStagedIntegrity)
		}
		root, err := filepath.EvalSymlinks(updatesRoot(dataDir))
		if err != nil {
			return fmt.Errorf("%w: %v", errStagedIntegrity, err)
		}
		resolved, err := filepath.EvalSymlinks(expected)
		if err != nil || resolved != filepath.Join(root, rec.Version, deltaWindowsStagedName) {
			return fmt.Errorf("%w: staged Windows delta must stay in its cache directory", errStagedIntegrity)
		}
		info, err := os.Stat(expected)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxUpdateBytes {
			return fmt.Errorf("%w: staged Windows delta file is missing or invalid", errStagedIntegrity)
		}
		_, gotHex, err := bpatch.HashFile(expected)
		if err != nil || !strings.EqualFold(gotHex, targetSHA) {
			return fmt.Errorf("%w: staged Windows delta hash mismatch", errStagedIntegrity)
		}
	}

	// Corroborate delta metadata against official GitHub feed (ToSHA256 + DeltaSHA256)
	// and official GitHub Release API (DeltaAssetName official digest == DeltaSHA256).
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	var feedRes FeedFetchResult
	var fetchErr error
	if rec.Channel == ChannelMirror {
		if release := signedMirrorRelease(ctx, relCh, rec.Tag); release != nil {
			feedRes = FeedFetchResult{Host: cosHost, Entries: []ReleaseEntry{*release}}
		}
	}
	if len(feedRes.Entries) == 0 {
		feedRes, fetchErr = FetchReleasesRoutedForChannel(ctx, SourceGitHub, relCh, ChannelProbe{}, ChannelProbe{}, nil)
	}
	signed := feedRes.Host == cosHost
	fetchedOfficialFeed := signed || (fetchErr == nil && strings.EqualFold(strings.TrimSpace(feedRes.Host), "raw.githubusercontent.com"))
	var feedUnavailableErr error
	if fetchErr != nil {
		feedUnavailableErr = fetchErr
	} else if !fetchedOfficialFeed {
		// raw.githubusercontent.com failed and FetchReleasesRoutedForChannel fell back to
		// api.github.com (which does not carry feed-level delta ToSHA256 metadata).
		feedUnavailableErr = errors.New("official raw feed unavailable (fell back to GitHub API)")
	}

	feedDeltaVerified := false
	matchedReleaseTag := rec.Tag
	if fetchedOfficialFeed {
		for _, release := range feedRes.Entries {
			if release.Version != rec.Version {
				continue
			}
			tagMatches := release.Tag == rec.Tag
			if !tagMatches {
				normRecVer, _, _, ok := ParseReleaseTag(rec.Tag)
				tagMatches = ok && normRecVer == release.Version && strings.EqualFold(release.Tag, "v"+release.Version)
			}
			if !tagMatches {
				continue
			}
			// Old feed entries contain release notes only. Verify those by
			// exact tag below, but never override conflicting feed metadata.
			if len(release.Assets) == 0 && len(release.Deltas) == 0 {
				break
			}
			official, inPlace, _ := PickPlatformAsset(release.Assets, runtime.GOOS, runtime.GOARCH)
			if !inPlace || official == nil || official.Name != rec.AssetName ||
				official.DownloadURL != rec.DownloadURL || !strings.EqualFold(official.EffectiveSHA256(), rec.SHA256) {
				return fmt.Errorf("%w: staged delta parent release asset mismatch", errStagedIntegrity)
			}
			for _, d := range release.Deltas {
				if d.Name != rec.DeltaAssetName {
					continue
				}
				if d.Asset != rec.AssetName || !strings.EqualFold(d.EffectiveSHA256(), deltaSHA) ||
					!strings.EqualFold(d.ToSHA256, targetSHA) {
					return fmt.Errorf("%w: staged delta differs from release feed", errStagedIntegrity)
				}
				feedDeltaVerified = true
				matchedReleaseTag = release.Tag
				rec.Tag = release.Tag
				break
			}
			break
		}
	}

	if signed {
		if feedDeltaVerified {
			return nil
		}
		return fmt.Errorf("%w: delta differs from signed release", errStagedIntegrity)
	}

	// Verify official GitHub Release API attachment digest for DeltaAssetName.
	lookupTags := []string{matchedReleaseTag}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(matchedReleaseTag)), "v") {
		lookupTags = append(lookupTags, "v"+rec.Version)
	}
	apiVerified := false
	var apiTransientErr error
	for _, tag := range lookupTags {
		tagCtx, tagCancel := context.WithTimeout(context.Background(), 15*time.Second)
		rel, rawAssets, tagErr := fetchOfficialReleaseRawByTagForChannel(tagCtx, tag, relCh)
		tagCancel()
		if tagErr != nil {
			if errors.Is(tagErr, errReleaseRejected) {
				return fmt.Errorf("%w: %v", errStagedIntegrity, tagErr)
			}
			if !errors.Is(tagErr, errReleaseNotFound) {
				apiTransientErr = tagErr
			}
			continue
		}
		if rel == nil {
			continue
		}
		foundDelta := false
		if !feedDeltaVerified {
			// A newer release can replace the head of the feed before restart.
			// Check both the exact parent installer and the official patch header.
			parent, inPlace, _ := PickPlatformAsset(rel.Assets, runtime.GOOS, runtime.GOARCH)
			if !inPlace || rel.Version != rec.Version || parent == nil || parent.Name != rec.AssetName ||
				parent.DownloadURL != rec.DownloadURL || parent.EffectiveSHA256() != rec.SHA256 {
				return fmt.Errorf("%w: official delta parent mismatch", errStagedIntegrity)
			}
		}
		for _, a := range rawAssets {
			if a.Name == rec.DeltaAssetName {
				foundDelta = true
				if !matchesOfficialReleaseURL(a.DownloadURL, rel.Tag, rec.DeltaAssetName) ||
					!strings.EqualFold(a.EffectiveSHA256(), deltaSHA) {
					return fmt.Errorf("%w: staged delta digest does not match official GitHub release", errStagedIntegrity)
				}
				if !feedDeltaVerified {
					d, err := officialDeltaHeader(ctx, rel.Tag, a)
					if err != nil {
						return fmt.Errorf("cannot verify official patch header: %w", err)
					}
					if d.Asset != rec.AssetName || d.ToSHA256 != targetSHA {
						return fmt.Errorf("%w: staged delta target differs from official patch", errStagedIntegrity)
					}
					rec.Tag = rel.Tag
					return nil
				}
				apiVerified = true
				rec.Tag = rel.Tag
				break
			}
		}
		if !foundDelta {
			return fmt.Errorf("%w: staged delta asset not found in official GitHub release", errStagedIntegrity)
		}
		break
	}

	if feedDeltaVerified && apiVerified {
		return nil
	}
	if feedDeltaVerified && apiTransientErr != nil {
		// Official raw.githubusercontent.com feed verified DeltaSHA256 + ToSHA256;
		// GitHub API hit a transient error or rate limit.
		logWarn("restore.delta_api_unreachable", "version", rec.Version, "asset", rec.DeltaAssetName, "err", SanitizeNetworkError(apiTransientErr))
		return nil
	}
	if !fetchedOfficialFeed && feedUnavailableErr != nil {
		return fmt.Errorf("cannot verify the staged delta update with GitHub: %w", feedUnavailableErr)
	}
	if !feedDeltaVerified {
		return fmt.Errorf("%w: staged delta update does not match official release feed", errStagedIntegrity)
	}
	if !apiVerified && apiTransientErr != nil {
		return fmt.Errorf("cannot verify the staged delta update with GitHub: %w", apiTransientErr)
	}
	return fmt.Errorf("%w: staged delta update does not match official release metadata", errStagedIntegrity)
}

func cleanupDeltaBundleStage(rec *VerifiedRecord) {
	if runtime.GOOS != "darwin" || rec == nil || rec.ApplyMode != ApplyModeDeltaBundle || rec.ArchivePath == "" {
		return
	}
	cleanArchive := filepath.Clean(rec.ArchivePath)
	if filepath.Base(cleanArchive) != "next.bundle" {
		return
	}
	stage := filepath.Dir(cleanArchive)
	if !stageDirPattern.MatchString(filepath.Base(stage)) || macInstallerOwnsStage(stage) {
		return
	}
	_ = os.RemoveAll(stage)
}
