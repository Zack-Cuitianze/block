package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	cosHost         = "block-store-1257312034.cos.ap-guangzhou.myqcloud.com"
	cosPrefix       = "api/store/desktop/"
	edgeHost        = "block.cooool.top"
	edgeRoot        = "https://" + edgeHost + "/api/updates/"
	mirrorPublicKey = "hkVK3PpzB5my39hV+jrBGuKj9cjRPs5n+DwgH52+Fgk="
)

func feedFilename(ch ReleaseChannel) string {
	if ch == ReleaseNightly {
		return "nightly-feed.json"
	}
	return "feed.json"
}

func mirrorFeed(host string, ch ReleaseChannel) LabeledURL {
	root := edgeRoot
	if host == cosHost {
		root = "https://" + cosHost + "/" + cosPrefix + "updates/"
	}
	return LabeledURL{URL: root + feedFilename(ch), Host: host, Channel: ChannelMirror, Kind: "feed", ReleaseChannel: ch}
}

// The sync job signs the exact bytes and the object key only after comparing
// every asset with the GitHub release. Neither bucket writes nor an unsigned
// on-disk cache alone can authorize installation. Reject old signed snapshots.
func validMirrorSignature(name string, raw []byte, signature string) bool {
	key, _ := base64.StdEncoding.DecodeString(mirrorPublicKey)
	sig, err := base64.StdEncoding.DecodeString(signature)
	prefix := cosPrefix + "updates/" + name + "\n"
	return err == nil && ed25519.Verify(key, append([]byte(prefix), raw...), sig)
}

// A marker may only skip a background check for the exact installed build.
// Failure, a different version or stale mirror always triggers normal routing.
func mirrorCurrent(ctx context.Context, ch ReleaseChannel) bool {
	ctx, cancel := context.WithTimeout(ctx, 1600*time.Millisecond)
	defer cancel()
	name := strings.TrimSuffix(feedFilename(ch), "feed.json") + "version.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+cosHost+"/"+cosPrefix+"updates/"+name, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Cache-Control", "no-cache")
	client := *sharedHTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1025))
	if err != nil || len(raw) > 1024 || !validMirrorSignature(name, raw, res.Header.Get("X-Cos-Meta-Ed25519")) {
		return false
	}
	var head struct {
		Tag     string `json:"latest_tag"`
		Checked int64  `json:"cos_checked"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Tag != "v"+CurrentVersion() {
		return false
	}
	age := time.Now().Unix() - head.Checked
	return age >= -600 && age <= 26*3600
}

// The file is local to one check and channel. Never put unsigned bytes in
// the shared metadata cache, or reuse them for GitHub and third-party hosts.
type mirrorCacheFile struct{}

// COS uses the quoted MD5 of a single-part object as its HTTP ETag. This
// is only a bandwidth hint. A 304 must carry an independent valid Ed25519
// signature over exactly these bytes, and pass the usual freshness checks.
func diskMirrorValidator(path string) cachedMetadata {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxCachedMetadataBytes {
		return cachedMetadata{}
	}
	raw, err := os.ReadFile(path)
	if err != nil || int64(len(raw)) != st.Size() {
		return cachedMetadata{}
	}
	h := md5.New()
	if _, err = h.Write(raw); err != nil {
		return cachedMetadata{}
	}
	return cachedMetadata{etag: `"` + hex.EncodeToString(h.Sum(nil)) + `"`, body: string(raw)}
}

func verifyMirrorFeed(ch ReleaseChannel, raw []byte, signature string) error {
	if !validMirrorSignature(feedFilename(ch), raw, signature) {
		return errors.New("invalid mirror feed signature")
	}
	var doc struct {
		Checked  int64  `json:"cos_checked"`
		Repo     string `json:"repo"`
		Tag      string `json:"latest_tag"`
		Releases []struct {
			Tag string `json:"tag"`
		} `json:"releases"`
	}
	now := time.Now().Unix()
	if json.Unmarshal(raw, &doc) != nil || doc.Repo != PublicRepo || len(doc.Releases) == 0 || doc.Releases[0].Tag != doc.Tag ||
		doc.Checked > now+600 || doc.Checked < now-7*86400 {
		return errors.New("expired or invalid mirror feed")
	}
	return nil
}

// Only the head release was checked against GitHub's asset digests by the
// signing workflow. Older or superseded downloads use exact-tag verification.
func signedMirrorRelease(ctx context.Context, ch ReleaseChannel, tag string) *ReleaseEntry {
	entries, _, _, err := fetchOneCandidateDetailed(ctx, mirrorFeed(cosHost, ch), 2500*time.Millisecond, false)
	if err != nil || len(entries) == 0 || entries[0].Tag != tag || !entries[0].signedMirror {
		return nil
	}
	return &entries[0]
}

var mirrorSlot = regexp.MustCompile(`^(stable|nightly)/[ab]/(delta-([0-9]|[1-3][0-9])\.bpatch|block-[a-zA-Z0-9.-]+)$`)

func downloadCandidates(canonical, slot string, mode SourceMode, mirrorHint, githubHint ChannelProbe) []LabeledURL {
	candidates := CandidateAssetURLsRouted(canonical, mode, mirrorHint, githubHint)
	if mode == SourceGitHub || len(candidates) == 0 || !mirrorSlot.MatchString(slot) {
		return candidates
	}
	// The Worker checks the current inventory, then reserves the whole file
	// before issuing a short-lived URL. Keep the plain edge URL as a retry.
	cos := LabeledURL{Host: edgeHost, URL: edgeAssetURL(canonical) + "?slot=" + slot, Channel: ChannelMirror, Kind: "asset"}
	if candidates[0].Channel == ChannelGitHub && mirrorHint.BestHost != cosHost {
		return slices.Insert(candidates, 1, cos)
	}
	return slices.Insert(candidates, 0, cos)
}

func edgeAssetURL(canonical string) string {
	return edgeRoot + strings.TrimPrefix(canonical, "https://github.com/"+PublicRepo+"/releases/download/")
}
