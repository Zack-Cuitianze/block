package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SourceMode controls how Block selects between domestic acceleration mirrors and native GitHub.
type SourceMode string

const (
	SourceAuto   SourceMode = "auto"
	SourceMirror SourceMode = "mirror"
	SourceGitHub SourceMode = "github"
)

// Logical update channels.
const (
	ChannelMirror = "mirror"
	ChannelGitHub = "github"
)

// ProbeStatus represents the probing lifecycle state of a channel or endpoint node.
type ProbeStatus string

const (
	ProbeIdle    ProbeStatus = "idle"
	ProbeProbing ProbeStatus = "probing"
	ProbeOK      ProbeStatus = "ok"
	ProbeFailed  ProbeStatus = "failed"
)

// NodeProbe records the latest probe measurement for a single endpoint node.
type NodeProbe struct {
	Channel    string
	Host       string
	Kind       string
	Status     ProbeStatus
	LatencyMs  int64
	HTTPStatus int
	ErrorKind  string
	Error      string
	ProbedAt   time.Time
}

// ChannelProbe summarizes the health and fastest latency of a logical update channel.
type ChannelProbe struct {
	Channel    string
	Status     ProbeStatus
	LatencyMs  int64
	HTTPStatus int
	ErrorKind  string
	Error      string
	BestHost   string
	ProbedAt   time.Time
	Nodes      []NodeProbe
}

// Clone returns a deep copy of ChannelProbe safe to read outside locks.
func (c ChannelProbe) Clone() ChannelProbe {
	out := c
	if len(c.Nodes) > 0 {
		out.Nodes = append([]NodeProbe(nil), c.Nodes...)
	}
	return out
}

// FeedFetchResult carries fetched release entries along with routing and probe telemetry.
type FeedFetchResult struct {
	Entries     []ReleaseEntry
	Channel     string
	Host        string
	LatencyMs   int64
	RawFeed     []byte
	MirrorProbe *ChannelProbe
	GitHubProbe *ChannelProbe
}

// NormalizeSourceMode normalizes persisted state strings into a valid SourceMode.
func NormalizeSourceMode(raw string) SourceMode {
	switch SourceMode(strings.ToLower(strings.TrimSpace(raw))) {
	case SourceMirror:
		return SourceMirror
	case SourceGitHub:
		return SourceGitHub
	default:
		return SourceAuto
	}
}

const (
	// Web Block fork: updates are built, released and served from our own fork
	// so the custom Web Block changes survive official releases.
	PublicRepo           = "Zack-Cuitianze/block"
	PublicReleasesWebURL = "https://github.com/Zack-Cuitianze/block/releases"
	maxFeedBytes         = 4 * 1024 * 1024
	headerTimeout        = 12 * time.Second
	probeTimeout         = 6 * time.Second
	probeFreshTTL        = 60 * time.Second
	stallTimeout         = 20 * time.Second
)

var allowlistedInstallers = map[string]bool{
	"block-macos-arm64.dmg":       true,
	"block-macos-x64.dmg":         true,
	"block-windows-x64-setup.exe": true,
	"block-linux-x64.deb":         true,
	"block-linux-x64.AppImage":    true,
}

// LabeledURL pairs a candidate endpoint URL with its display channel kind ("mirror" | "github").
type LabeledURL struct {
	URL            string
	Host           string
	Channel        string // "mirror" | "github"
	Kind           string // "feed" | "github-api" | "asset"
	ReleaseChannel ReleaseChannel
}

// IsTrustedReleaseAsset verifies that an installer belongs to the official repo & allowlist and carries a valid SHA-256.
func IsTrustedReleaseAsset(asset ReleaseAsset, tag string) bool {
	if !allowlistedInstallers[asset.Name] {
		return false
	}
	if asset.EffectiveSHA256() == "" {
		return false
	}
	cleanTag := strings.TrimSpace(tag)
	vTag := cleanTag
	if cleanTag != "" && !strings.HasPrefix(strings.ToLower(cleanTag), "v") {
		vTag = "v" + cleanTag
	}
	expected := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", PublicRepo, url.PathEscape(cleanTag), asset.Name)
	expectedV := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", PublicRepo, url.PathEscape(vTag), asset.Name)
	return asset.DownloadURL == expected || asset.DownloadURL == expectedV
}

func newHTTPTransportClient(respHeaderTimeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment
	tr.ResponseHeaderTimeout = respHeaderTimeout
	return &http.Client{Transport: tr}
}

var sharedHTTPClient = newHTTPTransportClient(headerTimeout)

type ghAPIRawRelease struct {
	TagName     string         `json:"tag_name"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt string         `json:"published_at"`
	Body        string         `json:"body"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	Assets      []ReleaseAsset `json:"assets"`
}

var mirrorHosts = []string{cosHost, edgeHost}

func rawFeedURL() string {
	return rawFeedURLForChannel(ReleaseStable)
}

func rawFeedURLForChannel(ch ReleaseChannel) string {
	path := "updates/feed.json"
	if NormalizeReleaseChannel(string(ch)) == ReleaseNightly {
		path = "updates/nightly-feed.json"
	}
	return fmt.Sprintf("https://raw.githubusercontent.com/%s/main/%s?t=%d", PublicRepo, path, time.Now().Unix())
}

func orderedMirrorHosts(hint ChannelProbe) []string {
	type scored struct {
		host string
		tier int // 0=ok, 1=idle/probing, 2=failed
		ms   int64
		idx  int
	}
	byHost := make(map[string]NodeProbe, len(hint.Nodes))
	for _, n := range hint.Nodes {
		byHost[n.Host] = n
	}
	list := make([]scored, len(mirrorHosts))
	for i, h := range mirrorHosts {
		tier := 1
		var ms int64
		if n, ok := byHost[h]; ok {
			switch n.Status {
			case ProbeOK:
				tier = 0
				ms = n.LatencyMs
			case ProbeFailed:
				tier = 2
			}
		}
		list[i] = scored{host: h, tier: tier, ms: ms, idx: i}
	}
	slices.SortFunc(list, func(a, b scored) int {
		if a.tier != b.tier {
			return a.tier - b.tier
		}
		if a.tier == 0 && a.ms != b.ms {
			if a.ms < b.ms {
				return -1
			}
			return 1
		}
		return a.idx - b.idx
	})
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.host
	}
	return out
}

// DefaultChannelProbe returns an idle ChannelProbe pre-populated with all configured nodes for channel.
func DefaultChannelProbe(channel string) ChannelProbe {
	switch channel {
	case ChannelMirror:
		nodes := make([]NodeProbe, len(mirrorHosts))
		for i, h := range mirrorHosts {
			nodes[i] = NodeProbe{Channel: ChannelMirror, Host: h, Kind: "feed", Status: ProbeIdle}
		}
		return ChannelProbe{Channel: ChannelMirror, Status: ProbeIdle, Nodes: nodes}
	case ChannelGitHub:
		return ChannelProbe{
			Channel: ChannelGitHub,
			Status:  ProbeIdle,
			Nodes: []NodeProbe{
				{Channel: ChannelGitHub, Host: "raw.githubusercontent.com", Kind: "feed", Status: ProbeIdle},
				{Channel: ChannelGitHub, Host: "api.github.com", Kind: "github-api", Status: ProbeIdle},
			},
		}
	default:
		return ChannelProbe{Channel: channel, Status: ProbeIdle}
	}
}

func mirrorFeedCandidates(hint ChannelProbe) []LabeledURL {
	return mirrorFeedCandidatesForChannel(hint, ReleaseStable)
}

func mirrorFeedCandidatesForChannel(hint ChannelProbe, ch ReleaseChannel) []LabeledURL {
	relCh := NormalizeReleaseChannel(string(ch))
	hosts := orderedMirrorHosts(hint)
	out := make([]LabeledURL, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, mirrorFeed(h, relCh))
	}
	return out
}

func githubFeedCandidates() []LabeledURL {
	return githubFeedCandidatesForChannel(ReleaseStable)
}

func githubFeedCandidatesForChannel(ch ReleaseChannel) []LabeledURL {
	relCh := NormalizeReleaseChannel(string(ch))
	// 稳定版兜底时多取一些，避免最近一页全是每夜版而找不到稳定版。
	perPage := 30
	if relCh == ReleaseStable {
		perPage = 100
	}
	return []LabeledURL{
		{URL: rawFeedURLForChannel(relCh), Host: "raw.githubusercontent.com", Channel: ChannelGitHub, Kind: "feed", ReleaseChannel: relCh},
		{URL: fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=%d", PublicRepo, perPage), Host: "api.github.com", Channel: ChannelGitHub, Kind: "github-api", ReleaseChannel: relCh},
	}
}

// CandidateAssetURLs expands an official GitHub Release asset URL into ordered mirror and/or native download URLs.
func CandidateAssetURLs(canonicalURL string, mode SourceMode) []LabeledURL {
	return CandidateAssetURLsRouted(canonicalURL, mode, ChannelProbe{}, ChannelProbe{})
}

// CandidateAssetURLsRouted expands an official GitHub Release asset URL using live channel probes
// so SourceAuto prioritizes the fastest reachable route and SourceMirror/SourceGitHub strictly honor mode.
func CandidateAssetURLsRouted(canonicalURL string, mode SourceMode, mirrorHint, githubHint ChannelProbe) []LabeledURL {
	if !strings.HasPrefix(canonicalURL, "https://github.com/"+PublicRepo+"/releases/download/") {
		return nil
	}
	mirrors := []LabeledURL{{URL: edgeAssetURL(canonicalURL), Host: edgeHost, Channel: ChannelMirror, Kind: "asset"}}
	gh := LabeledURL{URL: canonicalURL, Host: "github.com", Channel: ChannelGitHub, Kind: "asset"}

	switch mode {
	case SourceMirror:
		return mirrors
	case SourceGitHub:
		return []LabeledURL{gh}
	default:
		preferGitHub := githubHint.Status == ProbeOK &&
			(mirrorHint.Status != ProbeOK || (mirrorHint.LatencyMs > 0 && githubHint.LatencyMs > 0 && githubHint.LatencyMs < mirrorHint.LatencyMs))
		if preferGitHub {
			out := make([]LabeledURL, 0, 1+len(mirrors))
			out = append(out, gh)
			out = append(out, mirrors...)
			return out
		}
		out := make([]LabeledURL, 0, len(mirrors)+1)
		out = append(out, mirrors...)
		out = append(out, gh)
		return out
	}
}

const maxCachedMetadataBytes = 1 << 20

// Only the fixed metadata endpoints use this cache. Keep an immutable copy of
// the original response, never caller-owned entries or an unsigned disk file.
type cachedMetadata struct {
	etag, signature, body, fetchedAt string
}

var (
	metadataMu    sync.Mutex
	metadataCache = make(map[string]cachedMetadata)
)

func metadataCacheKey(u *url.URL, ch ReleaseChannel) string {
	key := u.String()
	if u.Host == "raw.githubusercontent.com" {
		// This endpoint adds a new cache-busting timestamp on every request.
		key, _, _ = strings.Cut(key, "?t=")
	}
	return key + "#" + string(ch)
}

func classifyNetworkError(err error, httpStatus int) (kind, sanitized string) {
	if err == nil {
		return "", ""
	}
	sanitized = SanitizeNetworkError(err)
	lower := strings.ToLower(err.Error())

	var ne net.Error
	var de *net.DNSError
	var oe *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "timeout", sanitized
	case errors.Is(err, context.Canceled):
		return "canceled", sanitized
	case errors.As(err, &de):
		return "dns", sanitized
	case strings.Contains(lower, "x509:") || strings.Contains(lower, "tls:") || strings.Contains(lower, "certificate"):
		return "tls", sanitized
	case strings.Contains(lower, "untrusted release metadata redirect"):
		return "redirect", sanitized
	case httpStatus == http.StatusForbidden || httpStatus == http.StatusTooManyRequests:
		return "rate_limit", sanitized
	case httpStatus >= 400:
		return "http", sanitized
	case errors.As(err, &oe) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		strings.Contains(lower, "connection refused") || strings.Contains(lower, "connection reset"):
		return "connect", sanitized
	case strings.Contains(lower, "json") || strings.Contains(lower, "feed") || strings.Contains(lower, "releases"):
		return "parse", sanitized
	default:
		return "network", sanitized
	}
}

func candidateHost(cand LabeledURL) string {
	if cand.Host != "" {
		return cand.Host
	}
	if u, err := url.Parse(cand.URL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return cand.Channel
}

func isHTTPSDefaultPort(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	port := u.Port()
	return port == "" || port == "443"
}

func isTrustedMetadataRedirect(cand LabeledURL, reqURL, nextURL *url.URL) bool {
	if !isHTTPSDefaultPort(nextURL) {
		return false
	}
	nextHost := strings.ToLower(nextURL.Hostname())
	reqHost := strings.ToLower(reqURL.Hostname())
	// 跳转只能落到与原请求同一通道的清单，避免稳定版请求被引到每夜版清单（反之亦然）。
	feedSuffix := "/updates/feed.json"
	if strings.Contains(reqURL.Path, "/updates/nightly-feed.json") {
		feedSuffix = "/updates/nightly-feed.json"
	}
	officialFeedPath := "/" + PublicRepo + "/main" + feedSuffix
	officialAPIPathPrefix := "/repos/" + PublicRepo + "/releases"

	if nextHost == "raw.githubusercontent.com" {
		return nextURL.Path == officialFeedPath
	}
	if nextHost == "api.github.com" {
		return cand.Channel == ChannelGitHub && strings.HasPrefix(nextURL.Path, officialAPIPathPrefix)
	}
	if cand.Channel == ChannelMirror {
		sameOrSub := nextHost == reqHost || strings.HasSuffix(nextHost, "."+reqHost)
		if !sameOrSub {
			return false
		}
		return strings.Contains(nextURL.Path, PublicRepo+"/main"+feedSuffix)
	}
	return false
}

func isTrustedDownloadRedirect(reqURL, nextURL *url.URL) bool {
	if !isHTTPSDefaultPort(nextURL) {
		return false
	}
	nextHost := strings.ToLower(nextURL.Hostname())
	reqHost := strings.ToLower(reqURL.Hostname())
	if nextHost == cosHost {
		slot := reqURL.Query().Get("slot")
		return reqHost == edgeHost && nextURL.User == nil && mirrorSlot.MatchString(slot) &&
			nextURL.EscapedPath() == "/"+cosPrefix+slot && nextURL.Query().Get("q-signature") != ""
	}
	if nextHost == reqHost || strings.HasSuffix(nextHost, "."+reqHost) {
		return true
	}
	switch nextHost {
	case "github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"codeload.github.com":
		return true
	}
	return strings.HasSuffix(nextHost, ".githubusercontent.com")
}

func fetchOneCandidateDetailed(ctx context.Context, cand LabeledURL, timeout time.Duration, useETag bool) ([]ReleaseEntry, []byte, NodeProbe, error) {
	started := time.Now()
	host := candidateHost(cand)
	node := NodeProbe{
		Channel: cand.Channel,
		Host:    host,
		Kind:    cand.Kind,
		Status:  ProbeFailed,
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cand.URL, nil)
	if err != nil {
		node.ProbedAt = time.Now()
		node.ErrorKind, node.Error = classifyNetworkError(err, 0)
		return nil, nil, node, err
	}
	req.Header.Set("User-Agent", "Block-Updater/"+CurrentVersion())
	req.Header.Set("Cache-Control", "no-cache")

	relCh := NormalizeReleaseChannel(string(cand.ReleaseChannel))
	etagKey := metadataCacheKey(req.URL, relCh)
	var cached cachedMetadata
	fromDisk := false
	if useETag {
		metadataMu.Lock()
		cached = metadataCache[etagKey]
		metadataMu.Unlock()
		if cached.etag == "" && cand.URL == mirrorFeed(cosHost, relCh).URL {
			if path, _ := ctx.Value(mirrorCacheFile{}).(string); path != "" {
				cached = diskMirrorValidator(path)
				fromDisk = cached.etag != ""
			}
		}
		if cached.etag != "" {
			req.Header.Set("If-None-Match", cached.etag)
		}
	}

	client := *sharedHTTPClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !isTrustedMetadataRedirect(cand, req.URL, next.URL) {
			return errors.New("untrusted release metadata redirect")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		node.LatencyMs = time.Since(started).Milliseconds()
		node.ProbedAt = time.Now()
		node.ErrorKind, node.Error = classifyNetworkError(err, 0)
		return nil, nil, node, err
	}
	defer resp.Body.Close()

	node.HTTPStatus = resp.StatusCode
	notModified := resp.StatusCode == http.StatusNotModified && cached.etag != ""
	if !notModified && resp.StatusCode != http.StatusOK {
		node.LatencyMs = time.Since(started).Milliseconds()
		node.ProbedAt = time.Now()
		httpErr := fmt.Errorf("HTTP %d", resp.StatusCode)
		node.ErrorKind, node.Error = classifyNetworkError(httpErr, resp.StatusCode)
		return nil, nil, node, httpErr
	}

	var raw []byte
	limit := maxFeedBytes
	if cand.Kind == "github-api" {
		// A stable lookup can contain 100 releases with verbose per-asset
		// GitHub metadata, including all platforms' incremental patches.
		limit = 2 * maxFeedBytes
	}
	signature := resp.Header.Get("X-Cos-Meta-Ed25519")
	fetchedAt := time.Now().UTC().Format(time.RFC3339)
	if notModified {
		// A 304 confirms identity only. Recheck the original signature,
		// freshness and asset policy just as for a newly received feed.
		raw, fetchedAt = []byte(cached.body), cached.fetchedAt
		if !fromDisk {
			signature = cached.signature
		}
	} else {
		raw, err = io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	}
	elapsedMs := time.Since(started).Milliseconds()
	if err != nil {
		node.LatencyMs = elapsedMs
		node.ProbedAt = time.Now()
		node.ErrorKind, node.Error = classifyNetworkError(err, resp.StatusCode)
		return nil, nil, node, err
	}
	if len(raw) > limit {
		sizeErr := errors.New("update metadata exceeds the size limit")
		node.LatencyMs = elapsedMs
		node.ProbedAt = time.Now()
		node.ErrorKind, node.Error = classifyNetworkError(sizeErr, resp.StatusCode)
		return nil, nil, node, sizeErr
	}

	var entries []ReleaseEntry
	var feedBytes []byte
	if cand.Kind == "feed" {
		if host == cosHost {
			if err := verifyMirrorFeed(relCh, raw, signature); err != nil {
				// Some proxies omit metadata on 304. Never trust disk bytes
				// without a fresh signature. Retry once within the same deadline.
				if fromDisk && notModified {
					resp.Body.Close()
					return fetchOneCandidateDetailed(reqCtx, cand, timeout, false)
				}
				node.LatencyMs, node.ProbedAt = elapsedMs, time.Now()
				node.ErrorKind, node.Error = "integrity", err.Error()
				return nil, nil, node, err
			}
		}
		var parseErr error
		entries, parseErr = ParseFeedBytesForChannel(raw, relCh)
		if parseErr != nil {
			node.LatencyMs = elapsedMs
			node.ProbedAt = time.Now()
			node.ErrorKind, node.Error = classifyNetworkError(parseErr, resp.StatusCode)
			return nil, nil, node, parseErr
		}
		if host == cosHost && len(entries) > 0 {
			entries[0].signedMirror = true
		}
		feedBytes = raw
	} else {
		var parseErr error
		entries, parseErr = parseGitHubAPIReleasesForChannel(raw, relCh)
		if parseErr != nil {
			node.LatencyMs = elapsedMs
			node.ProbedAt = time.Now()
			node.ErrorKind, node.Error = classifyNetworkError(parseErr, resp.StatusCode)
			return nil, nil, node, parseErr
		}
		feedBytes, _ = json.Marshal(FeedDocument{
			SchemaVersion: 1,
			Repo:          PublicRepo,
			UpdatedAt:     fetchedAt,
			LatestVersion: entries[0].Version,
			LatestTag:     entries[0].Tag,
			Releases:      entries,
		})
	}

	if !notModified || fromDisk {
		etag := strings.TrimSpace(resp.Header.Get("ETag"))
		metadataMu.Lock()
		if etag != "" && len(etag) <= 1024 && len(raw) <= maxCachedMetadataBytes && len(signature) <= 1024 {
			metadataCache[etagKey] = cachedMetadata{etag, signature, string(raw), fetchedAt}
		} else {
			delete(metadataCache, etagKey)
		}
		metadataMu.Unlock()
	}

	if elapsedMs < 1 {
		elapsedMs = 1
	}
	node.Status = ProbeOK
	node.LatencyMs = elapsedMs
	node.ProbedAt = time.Now()
	return entries, feedBytes, node, nil
}

// ParseFeedBytes validates and decodes updates/feed.json bytes.
func ParseFeedBytes(raw []byte) ([]ReleaseEntry, error) {
	return parseFeedBytes(raw, false)
}

// ParseFeedBytesForChannel validates and decodes feed bytes filtered for ch.
func ParseFeedBytesForChannel(raw []byte, ch ReleaseChannel) ([]ReleaseEntry, error) {
	return parseFeedBytes(raw, NormalizeReleaseChannel(string(ch)) == ReleaseStable)
}

func parseFeedBytes(raw []byte, stableOnly bool) ([]ReleaseEntry, error) {
	var doc FeedDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if len(doc.Releases) == 0 {
		return nil, errors.New("empty update feed")
	}
	out := make([]ReleaseEntry, 0, len(doc.Releases))
	for idx, r := range doc.Releases {
		if stableOnly && r.IsNightly() {
			continue
		}
		ver, tag, _, ok := ParseReleaseTag(r.Tag)
		if !ok {
			ver, tag, _, ok = ParseReleaseTag(r.Version)
			if !ok {
				continue
			}
			if !strings.HasPrefix(strings.ToLower(tag), "v") {
				tag = "v" + ver
			}
		} else if strings.TrimSpace(r.Version) != "" {
			if v2, _, _, ok2 := ParseReleaseTag(r.Version); ok2 && v2 != ver {
				continue
			}
		}
		r.Version = ver
		r.Tag = tag
		filtered := make([]ReleaseAsset, 0, len(r.Assets))
		for _, a := range r.Assets {
			if IsTrustedReleaseAsset(a, r.Tag) {
				a.SHA256 = a.EffectiveSHA256()
				filtered = append(filtered, a)
			}
		}
		if idx == 0 && len(r.Assets) > 0 && len(filtered) == 0 {
			logWarn("check.feed_assets_rejected", "version", r.Version, "tag", r.Tag, "raw_assets", len(r.Assets))
		}
		r.Assets = filtered
		if len(r.Deltas) > 0 {
			filteredDeltas := make([]DeltaAsset, 0, len(r.Deltas))
			for _, d := range r.Deltas {
				if IsTrustedDeltaAsset(r.Tag, d) {
					d.SHA256 = d.EffectiveSHA256()
					d.FromSHA256 = normalizeSHA256Hex(d.FromSHA256)
					d.ToSHA256 = normalizeSHA256Hex(d.ToSHA256)
					filteredDeltas = append(filteredDeltas, d)
				}
			}
			r.Deltas = filteredDeltas
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, errors.New("no valid releases in feed")
	}
	slices.SortFunc(out, func(a, b ReleaseEntry) int {
		return CompareVersion(b.Version, a.Version)
	})
	hasAnyTrustedAsset := false
	for _, entry := range out {
		if len(entry.Assets) > 0 {
			hasAnyTrustedAsset = true
			break
		}
	}
	if !hasAnyTrustedAsset {
		return nil, fmt.Errorf("release feed starting at %s has no trusted installer assets", out[0].Tag)
	}
	return out, nil
}

func parseGitHubAPIReleases(raw []byte) ([]ReleaseEntry, error) {
	return parseGitHubAPIReleasesForChannel(raw, ReleaseStable)
}

func parseGitHubAPIReleasesForChannel(raw []byte, ch ReleaseChannel) ([]ReleaseEntry, error) {
	stableOnly := NormalizeReleaseChannel(string(ch)) == ReleaseStable
	var list []ghAPIRawRelease
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]ReleaseEntry, 0, len(list))
	for _, item := range list {
		if item.Draft || (stableOnly && item.Prerelease) {
			continue
		}
		ver, tag, _, ok := ParseReleaseTag(item.TagName)
		if !ok {
			continue
		}
		zh, en := ParseReleaseBody(item.Body)
		filtered := make([]ReleaseAsset, 0, len(item.Assets))
		for _, a := range item.Assets {
			if IsTrustedReleaseAsset(a, tag) {
				a.SHA256 = a.EffectiveSHA256()
				filtered = append(filtered, a)
			}
		}
		htmlURL := item.HTMLURL
		if htmlURL == "" {
			htmlURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", PublicRepo, url.PathEscape(tag))
		}
		entryCh := string(ReleaseStable)
		if item.Prerelease {
			entryCh = string(ReleaseNightly)
		}
		out = append(out, ReleaseEntry{
			apiAssets:   item.Assets,
			Version:     ver,
			Tag:         tag,
			PublishedAt: item.PublishedAt,
			HTMLURL:     htmlURL,
			Prerelease:  item.Prerelease,
			Channel:     entryCh,
			Zh:          zh,
			En:          en,
			Assets:      filtered,
		})
	}
	if len(out) == 0 {
		return nil, errors.New("no published releases found")
	}
	slices.SortFunc(out, func(a, b ReleaseEntry) int {
		return CompareVersion(b.Version, a.Version)
	})
	return out, nil
}

var errReleaseNotFound = errors.New("release tag not found")

// errReleaseRejected means GitHub answered but the release is a draft or belongs to another channel.
var errReleaseRejected = errors.New("release rejected by official metadata")

// FetchReleaseByTag retrieves one authoritative stable release directly from GitHub by exact tag.
func FetchReleaseByTag(ctx context.Context, tag string) (*ReleaseEntry, error) {
	return FetchReleaseByTagForChannel(ctx, tag, ReleaseStable)
}

// FetchReleaseByTagForChannel retrieves one authoritative published release directly from GitHub by exact tag.
func FetchReleaseByTagForChannel(ctx context.Context, tag string, ch ReleaseChannel) (*ReleaseEntry, error) {
	rel, _, err := fetchOfficialReleaseRawByTagForChannel(ctx, tag, ch)
	return rel, err
}

func fetchOfficialReleaseRawByTagForChannel(ctx context.Context, tag string, ch ReleaseChannel) (*ReleaseEntry, []ReleaseAsset, error) {
	cleanTag := strings.TrimSpace(tag)
	if cleanTag == "" {
		return nil, nil, errReleaseNotFound
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", PublicRepo, url.PathEscape(cleanTag))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Block-Updater/"+CurrentVersion())
	req.Header.Set("Cache-Control", "no-cache")

	client := *sharedHTTPClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || next.URL.Scheme != "https" || next.URL.Host != req.URL.Host {
			return errors.New("untrusted release metadata redirect")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil, fmt.Errorf("%w: HTTP 404", errReleaseNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > maxFeedBytes {
		return nil, nil, errors.New("release metadata exceeds the size limit")
	}
	var item ghAPIRawRelease
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, nil, err
	}
	stableOnly := NormalizeReleaseChannel(string(ch)) == ReleaseStable
	if item.Draft || (stableOnly && item.Prerelease) {
		return nil, nil, fmt.Errorf("%w: release is not published for this channel", errReleaseRejected)
	}
	ver, parsedTag, _, ok := ParseReleaseTag(item.TagName)
	if !ok {
		return nil, nil, fmt.Errorf("%w: release tag is invalid", errReleaseRejected)
	}
	zh, en := ParseReleaseBody(item.Body)
	filtered := make([]ReleaseAsset, 0, len(item.Assets))
	rawAssets := make([]ReleaseAsset, 0, len(item.Assets))
	for _, a := range item.Assets {
		a.SHA256 = a.EffectiveSHA256()
		rawAssets = append(rawAssets, a)
		if IsTrustedReleaseAsset(a, parsedTag) {
			filtered = append(filtered, a)
		}
	}
	htmlURL := item.HTMLURL
	if htmlURL == "" {
		htmlURL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", PublicRepo, url.PathEscape(parsedTag))
	}
	entryCh := string(ReleaseStable)
	if item.Prerelease {
		entryCh = string(ReleaseNightly)
	}
	return &ReleaseEntry{
		apiAssets:   rawAssets,
		Version:     ver,
		Tag:         parsedTag,
		PublishedAt: item.PublishedAt,
		HTMLURL:     htmlURL,
		Prerelease:  item.Prerelease,
		Channel:     entryCh,
		Zh:          zh,
		En:          en,
		Assets:      filtered,
	}, rawAssets, nil
}

func summarizeChannelProbe(channel string, nodes []NodeProbe) ChannelProbe {
	cp := ChannelProbe{
		Channel: channel,
		Status:  ProbeIdle,
		Nodes:   append([]NodeProbe(nil), nodes...),
	}
	var bestOK *NodeProbe
	anyProbing := false
	anyFailed := false
	allFailedTimeout := true
	var repFail *NodeProbe
	var latestProbed time.Time

	for i := range nodes {
		n := &nodes[i]
		if n.ProbedAt.After(latestProbed) {
			latestProbed = n.ProbedAt
		}
		switch n.Status {
		case ProbeOK:
			if bestOK == nil || n.LatencyMs < bestOK.LatencyMs {
				bestOK = n
			}
		case ProbeProbing:
			anyProbing = true
		case ProbeFailed:
			anyFailed = true
			if n.ErrorKind != "timeout" {
				allFailedTimeout = false
			}
			if repFail == nil || (repFail.ErrorKind == "canceled" && n.ErrorKind != "canceled") {
				repFail = n
			}
		}
	}

	switch {
	case bestOK != nil:
		cp.Status = ProbeOK
		cp.LatencyMs = bestOK.LatencyMs
		cp.BestHost = bestOK.Host
		cp.HTTPStatus = bestOK.HTTPStatus
		cp.ProbedAt = bestOK.ProbedAt
	case anyProbing:
		cp.Status = ProbeProbing
	case anyFailed:
		cp.Status = ProbeFailed
		cp.ProbedAt = latestProbed
		if repFail != nil {
			cp.HTTPStatus = repFail.HTTPStatus
			cp.ErrorKind = repFail.ErrorKind
			cp.Error = repFail.Error
		}
		if allFailedTimeout {
			cp.ErrorKind = "timeout"
		}
	}
	return cp
}

// ProbeChannel concurrently probes every endpoint node configured for channel ("mirror" or "github").
func ProbeChannel(
	ctx context.Context,
	channel string,
	hint ChannelProbe,
	useETag bool,
	onUpdate func(ChannelProbe),
) (ChannelProbe, []ReleaseEntry, []byte) {
	return ProbeChannelForReleaseChannel(ctx, channel, ReleaseStable, hint, useETag, onUpdate)
}

// ProbeChannelForReleaseChannel concurrently probes every endpoint node configured for transport channel and release channel.
func ProbeChannelForReleaseChannel(
	ctx context.Context,
	channel string,
	relCh ReleaseChannel,
	hint ChannelProbe,
	useETag bool,
	onUpdate func(ChannelProbe),
) (ChannelProbe, []ReleaseEntry, []byte) {
	var cands []LabeledURL
	if channel == ChannelMirror {
		cands = mirrorFeedCandidatesForChannel(hint, relCh)
	} else {
		cands = githubFeedCandidatesForChannel(relCh)
	}

	nodes := make([]NodeProbe, len(cands))
	for i, cand := range cands {
		nodes[i] = NodeProbe{
			Channel: channel,
			Host:    candidateHost(cand),
			Kind:    cand.Kind,
			Status:  ProbeProbing,
		}
	}
	var (
		mu             sync.Mutex
		emitMu         sync.Mutex
		emitSeq        uint64
		lastEmittedSeq uint64
		winEntries     []ReleaseEntry
		winRaw         []byte
		winLatency     int64
		wg             sync.WaitGroup
	)
	emit := func(seq uint64, cp ChannelProbe) {
		if onUpdate == nil {
			return
		}
		emitMu.Lock()
		defer emitMu.Unlock()
		if seq <= lastEmittedSeq {
			return
		}
		lastEmittedSeq = seq
		onUpdate(cp)
	}
	if onUpdate != nil {
		emitSeq++
		emit(emitSeq, summarizeChannelProbe(channel, nodes))
	}
	for i, cand := range cands {
		wg.Add(1)
		go func(idx int, c LabeledURL) {
			defer wg.Done()
			entries, raw, node, err := fetchOneCandidateDetailed(ctx, c, probeTimeout, useETag)
			if err == nil && len(entries) > 0 {
				logInfo("probe.node_ok", "channel", c.Channel, "host", node.Host, "kind", c.Kind, "latency_ms", node.LatencyMs, "http_status", node.HTTPStatus)
			} else {
				logWarn("probe.node_fail", "channel", c.Channel, "host", node.Host, "kind", c.Kind, "latency_ms", node.LatencyMs, "http_status", node.HTTPStatus, "err_kind", node.ErrorKind, "err", node.Error)
			}
			mu.Lock()
			nodes[idx] = node
			if err == nil && len(entries) > 0 && (winEntries == nil || node.LatencyMs < winLatency) {
				winEntries = entries
				winRaw = raw
				winLatency = node.LatencyMs
			}
			emitSeq++
			seq := emitSeq
			cp := summarizeChannelProbe(channel, nodes)
			mu.Unlock()
			emit(seq, cp)
		}(i, cand)
	}
	wg.Wait()

	mu.Lock()
	finalCP := summarizeChannelProbe(channel, nodes)
	entries := winEntries
	raw := winRaw
	mu.Unlock()
	return finalCP, entries, raw
}

func fetchChannelSequential(
	ctx context.Context,
	channel string,
	relCh ReleaseChannel,
	hint ChannelProbe,
) (ChannelProbe, []ReleaseEntry, []byte, error) {
	var cands []LabeledURL
	if channel == ChannelMirror {
		cands = mirrorFeedCandidatesForChannel(hint, relCh)
	} else {
		cands = githubFeedCandidatesForChannel(relCh)
	}

	cp := DefaultChannelProbe(channel)
	nodeIndex := make(map[string]int, len(cp.Nodes))
	for i, n := range cp.Nodes {
		nodeIndex[n.Host] = i
	}

	var lastErr error
	for _, cand := range cands {
		if ctx.Err() != nil {
			return summarizeChannelProbe(channel, cp.Nodes), nil, nil, ctx.Err()
		}
		timeout := headerTimeout
		if channel == ChannelMirror {
			timeout = 3 * time.Second
		}
		entries, raw, node, fErr := fetchOneCandidateDetailed(ctx, cand, timeout, true)
		if idx, ok := nodeIndex[node.Host]; ok {
			cp.Nodes[idx] = node
		} else {
			cp.Nodes = append(cp.Nodes, node)
		}
		if fErr == nil && len(entries) > 0 {
			logInfo("check.candidate_ok", "channel", cand.Channel, "host", node.Host, "kind", cand.Kind, "latency_ms", node.LatencyMs, "releases", len(entries), "latest", entries[0].Version)
			return summarizeChannelProbe(channel, cp.Nodes), entries, raw, nil
		}
		logWarn("check.candidate_failover", "channel", cand.Channel, "host", node.Host, "kind", cand.Kind, "latency_ms", node.LatencyMs, "http_status", node.HTTPStatus, "err_kind", node.ErrorKind, "err", node.Error)
		lastErr = fErr
	}
	if lastErr == nil {
		lastErr = errors.New("all channel candidates failed")
	}
	return summarizeChannelProbe(channel, cp.Nodes), nil, nil, lastErr
}

// FetchReleases retrieves authoritative release metadata for mode without prior probe hints.
func FetchReleases(ctx context.Context, mode SourceMode) (entries []ReleaseEntry, channel string, latencyMs int64, rawFeed []byte, err error) {
	return FetchReleasesForChannel(ctx, mode, ReleaseStable)
}

// FetchReleasesForChannel retrieves authoritative release metadata for mode and release channel without prior probe hints.
func FetchReleasesForChannel(ctx context.Context, mode SourceMode, relCh ReleaseChannel) (entries []ReleaseEntry, channel string, latencyMs int64, rawFeed []byte, err error) {
	res, err := FetchReleasesRoutedForChannel(ctx, mode, relCh, ChannelProbe{}, ChannelProbe{}, nil)
	if err != nil {
		return nil, "", 0, nil, err
	}
	return res.Entries, res.Channel, res.LatencyMs, res.RawFeed, nil
}

// FetchReleasesRouted fetches release metadata honoring mode and using live probe hints
// to route SourceAuto to the fastest available channel with automatic failover.
func FetchReleasesRouted(
	ctx context.Context,
	mode SourceMode,
	mirrorHint, githubHint ChannelProbe,
	onProbeUpdate func(channel string, cp ChannelProbe),
) (FeedFetchResult, error) {
	return FetchReleasesRoutedForChannel(ctx, mode, ReleaseStable, mirrorHint, githubHint, onProbeUpdate)
}

// FetchReleasesRoutedForChannel fetches release metadata honoring source mode and release channel.
func FetchReleasesRoutedForChannel(
	ctx context.Context,
	mode SourceMode,
	relCh ReleaseChannel,
	mirrorHint, githubHint ChannelProbe,
	onProbeUpdate func(channel string, cp ChannelProbe),
) (FeedFetchResult, error) {
	norm := NormalizeSourceMode(string(mode))
	relCh = NormalizeReleaseChannel(string(relCh))
	logInfo("check.fetch_start", "mode", norm, "channel", relCh)

	switch norm {
	case SourceGitHub:
		cp, entries, raw, err := fetchChannelSequential(ctx, ChannelGitHub, relCh, githubHint)
		if onProbeUpdate != nil {
			onProbeUpdate(ChannelGitHub, cp)
		}
		if err != nil {
			logError("check.all_failed", "mode", norm, "err", SanitizeNetworkError(err))
			return FeedFetchResult{GitHubProbe: &cp}, err
		}
		return FeedFetchResult{
			Entries:     entries,
			Channel:     ChannelGitHub,
			Host:        cp.BestHost,
			LatencyMs:   cp.LatencyMs,
			RawFeed:     raw,
			GitHubProbe: &cp,
		}, nil

	case SourceMirror:
		cp, entries, raw, mirrorErr := fetchChannelSequential(ctx, ChannelMirror, relCh, mirrorHint)
		if onProbeUpdate != nil {
			onProbeUpdate(ChannelMirror, cp)
		}
		if mirrorErr != nil || len(entries) == 0 || cp.Status != ProbeOK {
			err := errors.New("all mirror sources failed")
			if cp.Error != "" {
				err = errors.New(cp.Error)
			} else if ctx.Err() != nil {
				err = ctx.Err()
			}
			logError("check.all_failed", "mode", norm, "err", SanitizeNetworkError(err))
			return FeedFetchResult{MirrorProbe: &cp}, err
		}
		return FeedFetchResult{
			Entries:     entries,
			Channel:     ChannelMirror,
			Host:        cp.BestHost,
			LatencyMs:   cp.LatencyMs,
			RawFeed:     raw,
			MirrorProbe: &cp,
		}, nil

	default: // SourceAuto
		now := time.Now()
		freshMirror := mirrorHint.Status == ProbeOK && !mirrorHint.ProbedAt.IsZero() && now.Sub(mirrorHint.ProbedAt) <= probeFreshTTL
		freshGitHub := githubHint.Status == ProbeOK && !githubHint.ProbedAt.IsZero() && now.Sub(githubHint.ProbedAt) <= probeFreshTTL

		if freshMirror || freshGitHub {
			order := []string{ChannelMirror, ChannelGitHub}
			if freshGitHub && (!freshMirror || githubHint.LatencyMs < mirrorHint.LatencyMs) {
				order = []string{ChannelGitHub, ChannelMirror}
			}
			var res FeedFetchResult
			var lastErr error
			for i, ch := range order {
				hint := mirrorHint
				if ch == ChannelGitHub {
					hint = githubHint
				}
				// Give the primary channel a capped budget so a slow/hanging primary cannot
				// starve failover to the backup channel within the overall check context.
				chCtx := ctx
				var chCancel context.CancelFunc
				if i == 0 && len(order) > 1 {
					budget := 9 * time.Second
					if dl, ok := ctx.Deadline(); ok {
						if rem := time.Until(dl); rem > 2*time.Second {
							half := rem/2 + time.Second
							if half < budget {
								budget = half
							}
						}
					}
					chCtx, chCancel = context.WithTimeout(ctx, budget)
				}
				cp, entries, raw, err := fetchChannelSequential(chCtx, ch, relCh, hint)
				if chCancel != nil {
					chCancel()
				}
				if ch == ChannelMirror {
					cpCopy := cp
					res.MirrorProbe = &cpCopy
				} else {
					cpCopy := cp
					res.GitHubProbe = &cpCopy
				}
				if onProbeUpdate != nil {
					onProbeUpdate(ch, cp)
				}
				if err == nil && len(entries) > 0 {
					res.Entries = entries
					res.Channel = ch
					res.Host = cp.BestHost
					res.LatencyMs = cp.LatencyMs
					res.RawFeed = raw
					return res, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = errors.New("all update sources failed")
			}
			logError("check.all_failed", "mode", norm, "err", SanitizeNetworkError(lastErr))
			return res, lastErr
		}

		return fetchColdFeed(ctx, relCh, mirrorHint, githubHint, onProbeUpdate)
	}
}

// fetchColdFeed starts the preferred node immediately. A failure starts the
// next candidate at once. A slow node gets a short head start. Interleave
// channels so one blocked network cannot consume the whole check budget.
// Explicit diagnostics still probe all nodes in ProbeChannelForReleaseChannel.
func fetchColdFeed(ctx context.Context, ch ReleaseChannel, mirrorHint, githubHint ChannelProbe, onUpdate func(string, ChannelProbe)) (FeedFetchResult, error) {
	first, second := mirrorFeedCandidatesForChannel(mirrorHint, ch), githubFeedCandidatesForChannel(ch)
	if githubHint.Status == ProbeOK && (mirrorHint.Status != ProbeOK || githubHint.LatencyMs < mirrorHint.LatencyMs) {
		first, second = second, first
	}
	queue := make([]LabeledURL, 0, len(first)+len(second))
	for i := range max(len(first), len(second)) {
		if i < len(first) {
			queue = append(queue, first[i])
		}
		if i < len(second) {
			queue = append(queue, second[i])
		}
	}
	delay := 400 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		delay = min(delay, time.Until(deadline)/time.Duration(len(queue)+1))
	}
	race, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		node    NodeProbe
		entries []ReleaseEntry
		raw     []byte
	}
	done := make(chan outcome, len(queue))
	var res FeedFetchResult
	// Only the caller publishes state, so a canceled request cannot overwrite
	// a later check, and no node is left permanently marked "probing".
	nodes := map[string][]NodeProbe{
		ChannelMirror: DefaultChannelProbe(ChannelMirror).Nodes,
		ChannelGitHub: DefaultChannelProbe(ChannelGitHub).Nodes,
	}
	publish := func(channel string) {
		cp := summarizeChannelProbe(channel, nodes[channel])
		if channel == ChannelMirror {
			res.MirrorProbe = &cp
		} else {
			res.GitHubProbe = &cp
		}
		if onUpdate != nil {
			onUpdate(channel, cp)
		}
	}
	setNode := func(n NodeProbe) {
		for i, old := range nodes[n.Channel] {
			if old.Host == n.Host {
				nodes[n.Channel][i] = n
				break
			}
		}
		publish(n.Channel)
	}
	finish := func() {
		cancel()
		for channel, group := range nodes {
			changed := false
			for i := range group {
				if group[i].Status == ProbeProbing {
					group[i].Status = ProbeIdle
					changed = true
				}
			}
			if changed {
				publish(channel)
			}
		}
	}
	pending := 0
	for len(queue) > 0 || pending > 0 {
		var next <-chan time.Time
		if len(queue) > 0 && ctx.Err() == nil {
			c := queue[0]
			queue = queue[1:]
			pending++
			setNode(NodeProbe{Channel: c.Channel, Host: candidateHost(c), Kind: c.Kind, Status: ProbeProbing})
			go func() {
				entries, raw, node, _ := fetchOneCandidateDetailed(race, c, probeTimeout, true)
				done <- outcome{node, entries, raw}
			}()
			if len(queue) > 0 {
				next = time.After(delay)
			}
		}
		select {
		case <-ctx.Done():
			finish()
			return res, ctx.Err()
		case <-next:
			continue
		case out := <-done:
			pending--
			n := out.node
			setNode(n)
			if n.Status == ProbeOK && len(out.entries) > 0 {
				res.Entries, res.RawFeed = out.entries, out.raw
				res.Channel, res.Host, res.LatencyMs = n.Channel, n.Host, n.LatencyMs
				finish()
				logInfo("probe.node_ok", "channel", n.Channel, "host", n.Host, "kind", n.Kind, "latency_ms", n.LatencyMs, "http_status", n.HTTPStatus)
				return res, nil
			}
			logWarn("probe.node_fail", "channel", n.Channel, "host", n.Host, "kind", n.Kind, "latency_ms", n.LatencyMs, "http_status", n.HTTPStatus, "err_kind", n.ErrorKind, "err", n.Error)
		}
	}
	errMsg := "all update sources failed"
	if res.MirrorProbe != nil && res.MirrorProbe.Error != "" {
		errMsg = res.MirrorProbe.Error
	} else if res.GitHubProbe != nil && res.GitHubProbe.Error != "" {
		errMsg = res.GitHubProbe.Error
	}
	logError("check.all_failed", "mode", SourceAuto, "err", errMsg)
	return res, errors.New(errMsg)
}

// stalledBody aborts an HTTP stream if zero bytes arrive within stallTimeout.
type stalledBody struct {
	body        io.ReadCloser
	resolvedURL string
	cancel      context.CancelFunc
	timeout     time.Duration
	lastNs      atomic.Int64
	stalled     atomic.Bool
	closed      atomic.Bool
	timer       *time.Timer
}

func openDownloadStream(ctx context.Context, rawURL, expectedSHA string) (io.ReadCloser, int64, error) {
	return openDownloadBytes(ctx, rawURL, expectedSHA, 0, 0, 0)
}

// A nonzero size requires the exact [start,end) response. Never accept a
// 200 and silently transfer the whole archive for each missing range.
func openDownloadBytes(ctx context.Context, rawURL, expectedSHA string, start, end, size int64) (*stalledBody, int64, error) {
	if size != 0 && (start < 0 || start >= end || end > size || size > maxUpdateBytes) {
		return nil, 0, errors.New("invalid update byte range")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, err
	}
	if !isHTTPSDefaultPort(u) {
		return nil, 0, fmt.Errorf("update download requires HTTPS: %s", rawURL)
	}
	reqCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Block-Updater/"+CurrentVersion())
	if size != 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end-1))
		req.Header.Set("Accept-Encoding", "identity")
	}
	client := *sharedHTTPClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !isTrustedDownloadRedirect(req.URL, next.URL) {
			return errors.New("untrusted release download redirect")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return nil, 0, err
	}
	if size != 0 {
		expected := fmt.Sprintf("bytes %d-%d/%d", start, end-1, size)
		if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("Content-Range") != expected ||
			(resp.ContentLength >= 0 && resp.ContentLength != end-start) {
			resp.Body.Close()
			cancel()
			return nil, 0, fmt.Errorf("invalid update range response (HTTP %d)", resp.StatusCode)
		}
	} else if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return nil, 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.Request.URL.Hostname() == cosHost && !strings.EqualFold(resp.Header.Get("X-Cos-Meta-Sha256"), expectedSHA) {
		resp.Body.Close()
		cancel()
		return nil, 0, errors.New("mirror slot no longer matches this release")
	}
	sb := &stalledBody{
		body:        resp.Body,
		resolvedURL: resp.Request.URL.String(),
		cancel:      cancel,
		timeout:     stallTimeout,
	}
	sb.lastNs.Store(time.Now().UnixNano())
	sb.timer = time.AfterFunc(stallTimeout/4, sb.watch)
	return sb, resp.ContentLength, nil
}

func (s *stalledBody) watch() {
	if s.closed.Load() {
		return
	}
	if time.Since(time.Unix(0, s.lastNs.Load())) >= s.timeout {
		s.stalled.Store(true)
		s.cancel()
		return
	}
	s.timer.Reset(s.timeout / 4)
}

func (s *stalledBody) Read(p []byte) (int, error) {
	n, err := s.body.Read(p)
	if n > 0 {
		s.lastNs.Store(time.Now().UnixNano())
	}
	if err != nil && s.stalled.Load() {
		return n, errors.New("download stream stalled (no data for 20s)")
	}
	return n, err
}

func (s *stalledBody) Close() error {
	s.closed.Store(true)
	if s.timer != nil {
		s.timer.Stop()
	}
	s.cancel()
	return s.body.Close()
}
