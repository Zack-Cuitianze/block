package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"block/internal/updater/bpatch"
)

// The feed carries one outgoing link per platform and starting version.
// Accept only strictly increasing routes ending at a trusted head patch.
// A bad route must not interfere with ordinary chunk or full downloads.
func planDeltaChain(entry ReleaseEntry, asset ReleaseAsset, current string, finals map[string]*DeltaAsset) (*DeltaAsset, []DeltaAsset) {
	links := make(map[string]DeltaAsset)
	for _, link := range entry.DeltaHistory {
		_, full, from, to, ok := parseDeltaAssetName(link.Name)
		if !ok || full != asset.Name || from == bpatch.ChunkBaseline || CompareVersion(from, to) >= 0 ||
			CompareVersion(to, entry.Version) >= 0 || !isStrictLowerHexSHA256(link.SHA256) ||
			link.Size < bpatch.HeaderSize || link.Size >= asset.Size {
			continue
		}
		links[from] = DeltaAsset{
			Asset: full, FromVersion: from, Name: link.Name, Size: link.Size, SHA256: link.SHA256,
			DownloadURL: fmt.Sprintf("https://github.com/%s/releases/download/v%s/%s", PublicRepo, to, link.Name),
		}
	}
	var prefix []DeltaAsset
	remaining := asset.Size
	for {
		link, ok := links[current]
		if !ok || link.Size >= remaining {
			return nil, nil
		}
		remaining -= link.Size
		prefix = append(prefix, link)
		_, _, _, current, _ = parseDeltaAssetName(link.Name)
		if final := finals[current]; final != nil && final.Size < remaining {
			return final, prefix
		}
	}
}

// Paths indexed by actual input digest. Only the verified output of the
// previous step is eligible once a chain is under way.
type deltaBases map[string]string

var errDeltaBaseMismatch = errors.New("no matching input for delta patch")

func (bases deltaBases) intermediateInput(h bpatch.Header, kind uint8) (string, error) {
	if h.Kind != kind || (h.Codec != bpatch.CodecBrotli && h.Codec != bpatch.CodecXZ) {
		return "", errors.New("unexpected intermediate patch format")
	}
	base := bases[h.FromHex()]
	if base == "" {
		return "", errDeltaBaseMismatch
	}
	return base, nil
}

// Keep intermediate files private and outside the install location. Nothing
// is launched or marked ready until the final head patch has been applied.
func applyIntermediate(ctx context.Context, dir string, bases deltaBases, patch string, step int, kind uint8) (deltaBases, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, err := bpatch.ReadHeaderFile(patch)
	if err != nil {
		return nil, err
	}
	base, err := bases.intermediateInput(h, kind)
	if err != nil {
		return nil, err
	}
	next := filepath.Join(dir, fmt.Sprintf("step-%d", step))
	apply := bpatch.ApplyFile
	if kind == bpatch.KindMacBundle {
		apply = bpatch.ApplyMacBundle
	}
	// Apply verifies the installed base and the entire output. On macOS
	// the next patch hashes the main executable, not the bundle digest.
	digest, err := apply(patch, base, next, &h)
	if err != nil {
		return nil, fmt.Errorf("apply intermediate patch: %w", err)
	}
	if kind == bpatch.KindMacBundle {
		if _, digest, err = bpatch.HashMacBundleBase(next); err != nil {
			return nil, err
		}
	}
	_ = os.Remove(patch)
	if step > 0 {
		_ = os.RemoveAll(filepath.Join(dir, fmt.Sprintf("step-%d", step-1)))
	}
	return deltaBases{digest: next}, nil
}
