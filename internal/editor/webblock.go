package editor

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"block/internal/model"
)

// A ```web block shows a live page inside the note. Everything lives in the
// plain Markdown: the fence's info string carries the attributes and the
// first non-empty line of the body is the URL, so another editor still sees
// an ordinary code block.
//
//	```web height=420
//	https://example.com
//	```
//
// The fence stays the source of truth. Anything the reader can change (the
// address, the size) is written back into it, and a file edited elsewhere is
// read the next time the block renders.

const (
	webBlockDefaultHeight float32 = 420
	webBlockMinHeight     float32 = 240
	webBlockMaxHeight     float32 = 1200
	webBlockMinWidth      float32 = 320
	webBlockMaxWidth      float32 = 1600
	// webBlockEdgeWidth is the strip along the card's right side that takes
	// the pointer, so the frame resizes where the pointer already expects it.
	webBlockEdgeWidth float32 = 6
	// webBlockRailHeight is the strip along the bottom edge, the same idea.
	webBlockRailHeight float32 = 12
)

// WebSpec is one web block's resolved settings.
type WebSpec struct {
	URL    string
	Height float32
	// Width is the card's own width; zero means it follows the note column.
	Width float32
	// Name replaces the page's host in the card's bar when set.
	Name string
	// Links is read from older fences. Pages now always stay in their block,
	// so nothing writes or consults it.
	Links bool
}

// WebAction is what the card or its expanded window asks the host to do.
type WebAction uint8

const (
	WebActionBack WebAction = iota
	WebActionForward
	WebActionReload
	WebActionStop
	WebActionExternal
)

// ParseWebSpec reports whether b is a web block and how it should render. A
// web block without a usable URL still parses: it renders an inviting empty
// state instead of falling back to showing source code.
func ParseWebSpec(b *model.Block) (WebSpec, bool) {
	if b == nil || b.Kind != model.BlockCode {
		return WebSpec{}, false
	}
	fields := strings.Fields(b.Language)
	if len(fields) == 0 || !strings.EqualFold(fields[0], "web") {
		return WebSpec{}, false
	}
	spec := WebSpec{Height: webBlockDefaultHeight}
	for _, field := range webAttrs(b.Language) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = unquoteWebAttrValue(value)
		switch {
		case strings.EqualFold(key, "height"), strings.EqualFold(key, "width"):
			n, err := strconv.ParseFloat(value, 32)
			if err != nil || n <= 0 {
				continue
			}
			if strings.EqualFold(key, "height") {
				spec.Height = float32(n)
			} else {
				spec.Width = float32(n)
			}
		case strings.EqualFold(key, "name"):
			spec.Name = value
		case strings.EqualFold(key, "links"):
			spec.Links = strings.EqualFold(value, "allow") || strings.EqualFold(value, "yes") ||
				strings.EqualFold(value, "true") || value == "1"
		}
	}
	spec.Height = clampWebHeight(spec.Height)
	if spec.Width > 0 {
		spec.Width = min(max(spec.Width, webBlockMinWidth), webBlockMaxWidth)
	}
	spec.URL = normalizeWebURL(firstWebURL(b.Code))
	return spec, true
}

// webAttrs splits a fence info string into key=value tokens, keeping quoted
// values such as name="My page" in one piece. The first token is the language.
func webAttrs(lang string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range lang {
		switch {
		case quote != 0:
			cur.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
			cur.WriteRune(r)
		case r == ' ' || r == '\t' || r == '\n':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// unquoteWebAttrValue strips the quotes around a value. Backslash escapes are
// kept as typed: the fence is written by hand as often as by Block.
func unquoteWebAttrValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if q := value[0]; (q == '"' || q == '\'') && value[len(value)-1] == q {
			return value[1 : len(value)-1]
		}
	}
	return strings.Trim(value, `"'`)
}

// webAttrName is the lower-case key of one info-string token.
func webAttrName(token string) string {
	key, _, _ := strings.Cut(token, "=")
	return strings.ToLower(strings.TrimSpace(key))
}

// WebBlockDraft is what the insert dialog collects for a new block.
type WebBlockDraft struct {
	URL    string
	Name   string
	Height float32
}

// WebBlockLanguage builds the fence info string for a draft.
func WebBlockLanguage(d WebBlockDraft) string {
	parts := []string{"web"}
	h := d.Height
	if h <= 0 {
		h = webBlockDefaultHeight
	}
	parts = append(parts, "height="+strconv.Itoa(int(math.Round(float64(h)/10))*10))
	if name := strings.TrimSpace(d.Name); name != "" {
		parts = append(parts, "name="+webFenceValue(name))
	}
	return strings.Join(parts, " ")
}

// webFenceValue quotes a reader-supplied name for the fence. The attribute
// splitter understands single and double quotes but not backslash escapes, so
// a name that contains double quotes is wrapped in single quotes, and one that
// contains both has its double quotes folded to single ones.
func webFenceValue(s string) string {
	if strings.Contains(s, `"`) {
		if !strings.Contains(s, `'`) {
			return "'" + s + "'"
		}
		s = strings.ReplaceAll(s, `"`, `'`)
	}
	return `"` + s + `"`
}

// InsertWebBlock turns the block at idx into a web block for the draft.
func (s *Session) InsertWebBlock(idx int, d WebBlockDraft) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	s.pushUndo()
	b := &s.doc.Blocks[idx]
	b.Kind = model.BlockCode
	b.Language = WebBlockLanguage(d)
	b.ShowSource = false
	b.Code = strings.TrimSpace(d.URL)
	b.Spans = nil
	b.Dirty = true
	delete(s.webEditing, b.ID)
	s.FocusBlock(idx)
	s.markDirty()
}

// UpdateWebBlock rewrites an existing web fence from the edit dialog: the
// height stays unless the dialog carried one, and the old page is forgotten
// so the host loads the new address.
func (s *Session) UpdateWebBlock(idx int, d WebBlockDraft) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	if old, ok := ParseWebSpec(b); ok && d.Height == 0 {
		d.Height = old.Height
	}
	// The icon belongs to the page, not to the block: a new address needs a
	// new one.
	delete(s.webIcons, b.ID)
	s.RetryWebBlock(b.ID)
	s.pushUndo()
	b.Kind = model.BlockCode
	b.Language = WebBlockLanguage(d)
	b.ShowSource = false
	b.Code = strings.TrimSpace(d.URL)
	b.Spans = nil
	b.Dirty = true
	delete(s.webEditing, b.ID)
	s.FocusBlock(idx)
	s.markDirty()
}

// firstWebURL returns the first non-blank line of the block body.
func firstWebURL(code string) string {
	for _, line := range strings.Split(code, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// normalizeWebURL completes a bare host typed in the fence ("example.com/x")
// with https://, so a block works without the scheme.
func normalizeWebURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, "://") || strings.HasPrefix(raw, "//") {
		return raw
	}
	if strings.ContainsAny(raw, " \t") || !strings.Contains(raw, ".") {
		return raw
	}
	return "https://" + raw
}

// WebURLPolicy is what a web block does with a URL before anything loads.
type WebURLPolicy uint8

const (
	// WebURLAllow means the URL loads without asking: http and https.
	WebURLAllow WebURLPolicy = iota
	// WebURLAskLocal means a local file; the card asks first, then loads it.
	WebURLAskLocal
	// WebURLBlocked means the URL never loads here.
	WebURLBlocked
)

// WebURLPolicyOf decides how a web block treats raw, and returns the file path
// for local pages. Only web pages load silently; a file the reader points at
// loads after one confirmation, because a note can carry a path that runs
// script against the reader's own disk.
func WebURLPolicyOf(raw string) (WebURLPolicy, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return WebURLBlocked, ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return WebURLBlocked, ""
	}
	// Credentials in an address are a phishing pattern: a link can claim a
	// different site than the one it opens. Refuse them here.
	if u.User != nil {
		return WebURLBlocked, ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return WebURLBlocked, ""
		}
		return WebURLAllow, ""
	case "file":
		path := filepath.FromSlash(u.Path)
		if path == "" || path == "." {
			return WebURLBlocked, ""
		}
		return WebURLAskLocal, path
	}
	return WebURLBlocked, ""
}

// WebURLSupported reports whether raw loads in a web block without asking.
func WebURLSupported(raw string) bool {
	policy, _ := WebURLPolicyOf(raw)
	return policy == WebURLAllow
}

// WebURLIssue explains, in the reader's words, why an address cannot show in
// the card. The blocked state uses it instead of a generic refusal.
func WebURLIssue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return themeNoURL()
	}
	u, err := url.Parse(raw)
	if err != nil {
		return themeInvalidURL()
	}
	if u.User != nil {
		return themeCredentialURL()
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return themeInvalidURL()
		}
		return ""
	case "file":
		return ""
	}
	return themeUnsupportedURL(strings.ToLower(u.Scheme))
}

// webHostPath splits a URL into the two halves the card's bar shows: the host
// to emphasise, and the path to mute.
func webHostPath(raw string) (host, path string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(raw), ""
	}
	host = u.Host
	if u.Path != "" && u.Path != "/" {
		path = u.Path
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return host, path
}

// SplitWebHostPath splits a URL into the host shown on the toolbar and the
// rest of the path.
func SplitWebHostPath(raw string) (host, path string) {
	return webHostPath(raw)
}

// WebBlockHeading returns the card's two title lines for the current location.
// A page that moved shows where it is now; the fence's name only describes the
// page it started on, so it is not used once the reader has navigated away.
func WebBlockHeading(spec WebSpec, location string) (title, detail string) {
	raw := strings.TrimSpace(location)
	if raw == "" {
		raw = strings.TrimSpace(spec.URL)
	}
	// A name the reader gave the block is the block's label. It stays put
	// when the page navigates or a site's own <title> arrives; the live
	// address is the detail beside it.
	name := strings.TrimSpace(spec.Name)
	if policy, path := WebURLPolicyOf(raw); policy == WebURLAskLocal {
		if name != "" {
			return name, themeLocalFileLabel()
		}
		return filepath.Base(path), themeLocalFileLabel()
	}
	if raw == "" {
		return name, ""
	}
	host, rest := webHostPath(raw)
	if name != "" {
		return name, host
	}
	return host, rest
}

// WebBlockTitleText is the window title of the expanded page: the page's own
// title once it has one, otherwise the address it is showing.
func WebBlockTitleText(spec WebSpec, title, location string) string {
	if name := strings.TrimSpace(spec.Name); name != "" {
		return name
	}
	if t := strings.TrimSpace(title); t != "" {
		return t
	}
	if location != "" {
		if host, _ := webHostPath(location); host != "" {
			return host
		}
	}
	if host, _ := webHostPath(spec.URL); host != "" {
		return host
	}
	return "网页块"
}

// webBlockProbeID names the probe of one part of a web block.
func webBlockProbeID(id model.BlockID, part string) string {
	return fmt.Sprintf("web-%s-%d", part, id)
}
