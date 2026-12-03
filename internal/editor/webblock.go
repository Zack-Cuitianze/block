package editor

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// A ```web block shows a live page inside the note. Everything lives in the
// plain Markdown: the fence's info string carries the attributes and the
// first non-empty line of the body is the URL, so another editor still sees
// an ordinary code block.
//
//	```web height=420
//	https://example.com
//	```

const (
	webBlockDefaultHeight float32 = 420
	webBlockMinHeight     float32 = 240
	webBlockMaxHeight     float32 = 1200
	webBlockMinWidth      float32 = 320
	webBlockMaxWidth      float32 = 1600
	// webBlockEdgeWidth is the strip along each side of the card that takes the
	// pointer, so the frame of a web block resizes on every side.
	webBlockEdgeWidth float32 = 6
)

// WebSpec is one web block's resolved settings.
type WebSpec struct {
	URL    string
	Height float32
	// Width is the card's own width; zero means it follows the note column.
	Width float32
	// Name replaces the host in the block's toolbar when set.
	Name string
	// Links lets a page jump to another site inside the block instead of
	// handing the URL to the system browser.
	Links bool
}

// WebAction is what the block's toolbar asks the host to do with its page.
type WebAction uint8

const (
	WebActionBack WebAction = iota
	WebActionForward
	WebActionReload
	WebActionStop
	WebActionExternal
)

// ParseWebSpec reports whether b is a web block and how it should render. A
// web block without a usable URL still parses: it renders the blocked state
// rather than falling back to showing source code.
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
		value = strings.Trim(strings.TrimSpace(value), `"'`)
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
	spec.Height = min(max(spec.Height, webBlockMinHeight), webBlockMaxHeight)
	if spec.Width > 0 {
		spec.Width = min(max(spec.Width, webBlockMinWidth), webBlockMaxWidth)
	}
	spec.URL = normalizeWebURL(firstWebURL(b.Code))
	return spec, true
}

// webAttrs splits a fence info string into key=value tokens, keeping quoted
// values such as name="My page" in one piece.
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

// WebBlockDraft is what the insert dialog collects for a new block.
type WebBlockDraft struct {
	URL    string
	Name   string
	Links  bool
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
	if d.Links {
		parts = append(parts, "links=allow")
	}
	if name := strings.TrimSpace(d.Name); name != "" {
		parts = append(parts, "name="+strconv.Quote(name))
	}
	return strings.Join(parts, " ")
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

// UpdateWebBlock rewrites an existing web fence from the edit dialog: same
// height unless the dialog carried one, and the old URL is forgotten so the
// host loads the new page.
func (s *Session) UpdateWebBlock(idx int, d WebBlockDraft) {
	if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	if old, ok := ParseWebSpec(b); ok {
		if d.Height == 0 {
			d.Height = old.Height
		}
		s.RetryWebBlock(b.ID)
	}
	// The icon belongs to the page, not to the block: a new URL needs a new one.
	delete(s.webIcons, b.ID)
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
	// WebURLBlocked means the scheme never loads here.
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

// webHostPath splits a URL into the two halves the toolbar shows: the host
// to emphasise, and the path to mute.
func webHostPath(raw string) (host, path string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return raw, ""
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

// webHostInitial is the letter in the toolbar's site chip.
func webHostInitial(host string) string {
	h := strings.TrimPrefix(strings.TrimPrefix(host, "www."), "m.")
	if h == "" {
		return "?"
	}
	for _, r := range h {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// webViewFor returns the block's native web view, creating it on first use.
// It is nil until the host has one to show, which is the "not loaded yet"
// state: nothing is requested until someone looks at the block.
func (s *Session) webViewFor(b *model.Block, spec WebSpec) ui.NativeWebView {
	if s.webViews == nil {
		s.webViews = make(map[model.BlockID]ui.NativeWebView)
	}
	if wv, ok := s.webViews[b.ID]; ok && wv != nil {
		// A window that goes full screen (or is hidden and shown again) can
		// throw its native views away. Hand back a live one or ask the host
		// for a new one, never a destroyed view: it would paint nothing.
		if d, ok := wv.(interface{ IsDestroyed() bool }); ok && d.IsDestroyed() {
			delete(s.webViews, b.ID)
			delete(s.webAsked, b.ID)
		} else {
			return wv
		}
	}
	if s.OnWebView == nil {
		return nil
	}
	// Every block owns a whole browser process. Once a couple are running, wait
	// to start the next one until its card is near the viewport, so opening a
	// long note does not spawn a dozen of them at once.
	if !s.webForced[b.ID] && len(s.webStarted) >= webEagerViews && !s.webBlockNearViewport(b.ID) {
		return nil
	}
	// Ask the host once per block: a frame may render several times, and a
	// host that cannot give a view yet (window gone, load failed) should not
	// be hammered on every frame.
	if s.webAsked == nil {
		s.webAsked = make(map[model.BlockID]bool)
	}
	if s.webAsked[b.ID] {
		return nil
	}
	if s.webRetryAt != nil && s.frame < s.webRetryAt[b.ID] {
		return nil
	}
	s.webAsked[b.ID] = true
	if s.webStarted == nil {
		s.webStarted = make(map[model.BlockID]bool)
	}
	s.webStarted[b.ID] = true
	wv, ok := s.OnWebView(b.ID, spec)
	if !ok || wv == nil {
		// The window may not exist yet (first frame of a note) or the load may
		// have failed; ask again in a moment instead of leaving the block empty
		// for the rest of the session.
		delete(s.webAsked, b.ID)
		if s.webRetryAt == nil {
			s.webRetryAt = make(map[model.BlockID]uint64)
		}
		s.webRetryAt[b.ID] = s.frame + webViewRetryFrames
		return nil
	}
	delete(s.webRetryAt, b.ID)
	delete(s.webForced, b.ID)
	s.webViews[b.ID] = wv
	return wv
}

// ForgetWebViews drops every cached native view, so the next frame asks the
// host for fresh ones; call it when the window threw its views away.
func (s *Session) ForgetWebViews() {
	for id := range s.webViews {
		if s.OnWebViewDrop != nil {
			s.OnWebViewDrop(id)
		}
	}
	s.webViews = nil
	s.webAsked = nil
	s.webStarted = nil
}

// WebBlockSpecFor reports the fence settings of one web block, whether or not
// it has a page loaded yet, so the expanded window can open before the block
// itself has rendered.
func (s *Session) WebBlockSpecFor(id model.BlockID) (WebSpec, bool) {
	doc := s.Doc()
	if doc == nil {
		return WebSpec{}, false
	}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.ID != id {
			continue
		}
		return ParseWebSpec(b)
	}
	return WebSpec{}, false
}

// RetryWebBlock forgets the failed attempt for a block so the next frame asks
// the host again; the notice under the toolbar is the button for this.
func (s *Session) RetryWebBlock(id model.BlockID) {
	delete(s.webAsked, id)
	delete(s.webViews, id)
	if s.webForced == nil {
		s.webForced = make(map[model.BlockID]bool)
	}
	// The reader asked for this one by hand: it may start even when the note is
	// already holding its budget of views.
	s.webForced[id] = true
	s.SetWebLocation(id, "")
	delete(s.webStarted, id)
	delete(s.webForced, id)
	if s.webRetryAt != nil {
		delete(s.webRetryAt, id)
	}
}

// webBlockApproved reports whether the reader already said yes to this block's
// local file. The answer is tied to the URL: editing the fence asks again.
func (s *Session) webBlockApproved(id model.BlockID, raw string) bool {
	if s.webAllowed == nil {
		return false
	}
	return s.webAllowed[id] == strings.TrimSpace(raw)
}

// ApproveWebBlock records that the reader chose to load this local file.
func (s *Session) ApproveWebBlock(id model.BlockID, raw string) {
	if s.webAllowed == nil {
		s.webAllowed = make(map[model.BlockID]string)
	}
	s.webAllowed[id] = strings.TrimSpace(raw)
	s.RetryWebBlock(id)
}

// renderWebGate draws the confirmation a local page has to pass. Nothing is
// requested until the reader chooses "仍然打开"; the other button is the way out.
func (s *Session) renderWebGate(c *ui.Context, id model.BlockID, spec WebSpec, path string, height float32) {
	pal := theme.Ocean()
	pad := s.scale(theme.Space24)
	lineBody := s.scale(theme.LineBody)
	lineMeta := s.scale(theme.LineMeta)
	contentW := s.webCardRect[id].W
	if contentW <= 0 {
		contentW = s.editorContentWidth()
	}
	innerW := max(contentW-pad*2, 200)

	col := ui.Column(c.Key(fmt.Sprintf("web-gate-%d", id))).FillWidth().Height(s.scale(height)).
		Padding(pad).Gap(s.scale(theme.Space8))
	col.Children(func() {
		// Rows with explicit heights, the same way the toolbar is built: text
		// inside a plain flex column stretches in this engine, rows do not.
		head := ui.Row(c).FillWidth().Height(lineBody).Shrink(0).Gap(s.scale(theme.Space8)).
			AlignItems(ui.Center)
		head.Children(func() {
			iconBox := ui.Box(c.Key(fmt.Sprintf("web-gate-icon-%d", id))).Size(s.scale(20), s.scale(20)).Shrink(0).Center()
			appUi.Probe(iconBox, webProbeID(id, "gate-icon"))
			iconBox.Children(func() {
				icons.Draw(c, icons.FileLock, s.scale(18), pal.DuoIconColors(pal.TextSecondary))
			})
			ui.Text(c, theme.Tr("这是一个本地网页文件", "This is a local web page")).
				FontSize(s.scale(theme.FontBody)).LineHeight(lineBody).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().
				MaxWidth(innerW - s.scale(28))
		})

		pathRow := ui.Row(c).FillWidth().Height(lineMeta).Shrink(0)
		pathRow.Children(func() {
			ui.Text(c, path).FontSize(s.scale(theme.FontMeta)).LineHeight(lineMeta).
				TextColor(pal.TextSecondary).SingleLine().MaxWidth(innerW)
		})

		hintRow := ui.Row(c).FillWidth().Height(lineMeta).Shrink(0)
		hintRow.Children(func() {
			ui.Text(c, theme.Tr("本地网页可以运行脚本，读到同目录里的其它文件。确定是你自己的文件，再打开。",
				"A local page can run script and read files beside it. Open it only if you meant to.")).
				FontSize(s.scale(theme.FontMeta)).LineHeight(lineMeta).
				TextColor(pal.TextSecondary).SingleLine().MaxWidth(innerW)
		})

		row := ui.Row(c).Height(s.scale(theme.HeightControl)).Shrink(0).
			Gap(s.scale(theme.Space8)).AlignItems(ui.Center)
		row.Children(func() {
			open := appUi.ActionButton(c, fmt.Sprintf("web-gate-open-%d", id),
				theme.Tr("仍然打开", "Open anyway"), nil, appUi.ButtonSecondary, false)
			appUi.Probe(open, webProbeID(id, "gate-open"))
			if open.Clicked() {
				s.ApproveWebBlock(id, spec.URL)
				c.Invalidate()
			}
			blocked := appUi.ActionButton(c, fmt.Sprintf("web-gate-back-%d", id),
				theme.Tr("不打开", "Leave it"), nil, appUi.ButtonGhost, false)
			appUi.Probe(blocked, webProbeID(id, "gate-back"))
			if blocked.Clicked() {
				s.webEditing[id] = true
				if s.OnWebViewDrop != nil {
					s.OnWebViewDrop(id)
				}
				c.Invalidate()
			}
		})
	})
}

func (s *Session) renderWebBlock(c *ui.Context, idx int, b *model.Block, spec WebSpec, isFocused, isHovered, readOnly bool) {
	pal := theme.Ocean()
	id := b.ID
	height := s.webBlockHeight(id, spec)
	width := s.webBlockWidth(id, spec)

	barH := s.scale(theme.HeightControl)
	railH := s.scale(webBlockRailHeight)
	radius := s.scale(theme.RadiusLG)
	totalH := barH + s.scale(1) + s.scale(height) + railH

	border := pal.Hairline
	if s.webResize[id] != nil {
		border = pal.Accent
	}

	// The wrapper gives the edges a place to live outside the card: the
	// pointer finds the resize beside the page, where the native view cannot
	// swallow it.
	wrap := ui.Column(c.Key(fmt.Sprintf("web-wrap-%d", id))).FillWidth().Shrink(0).Height(totalH)
	wrap.Children(func() {
		card := ui.Column(c.Key(fmt.Sprintf("web-card-%d", id))).FillWidth().Height(totalH).
			Radius(radius).Clip().Border(1, border).Background(pal.Paper)
		if width > 0 {
			card.MaxWidth(width)
		}
		card.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if appUi.IsProbeEnabled() {
				appUi.RecordBounds(webProbeID(id, "card"), r)
			}
			s.webCardRect[id] = r
			s.webWrapRect[id] = ui.Rect{X: r.X, Y: r.Y, W: s.editorContentWidth(), H: r.H}
		})

		card.Children(func() {
			s.renderWebBar(c, b, spec, barH, isFocused || isHovered)
			ui.Box(c).FillWidth().Height(s.scale(1)).Shrink(0).Background(pal.Hairline)
			body := ui.Box(c.Key(fmt.Sprintf("web-body-%d", id))).FillWidth().Height(s.scale(height)).Shrink(0).Background(pal.Paper)
			body.Children(func() {
				policy, localPath := WebURLPolicyOf(spec.URL)
				if policy == WebURLBlocked {
					s.renderWebNotice(c, theme.Tr("这个地址 Block 不会打开", "Block will not open this address"),
						spec.URL, theme.Tr("网页块只放行 http、https 和你确认过的本地文件，其它协议交给系统处理。",
							"Web blocks load http, https, and local files you approve. Other protocols go to the system."), false)
					return
				}
				if policy == WebURLAskLocal && !s.webBlockApproved(id, spec.URL) {
					s.renderWebGate(c, id, spec, localPath, height)
					return
				}
				wv := s.webViewFor(b, spec)
				if wv == nil {
					s.renderWebNotice(c, theme.Tr("点一下加载这个网页", "Click to load this page"),
						spec.URL, theme.Tr("加载后网页与笔记互不相通，关闭笔记即清除。",
							"Once loaded the page stays separate from the note and is cleared when the note closes."), true)
					return
				}
				if !s.webBlockNearViewport(id) {
					// Far off screen: leave the page alive but stop compositing
					// it, so a long note with several blocks stays responsive.
					ui.Box(c.Key(fmt.Sprintf("web-park-%d", id))).Fill().Background(pal.Paper)
					return
				}
				ui.WebView(c.Key(fmt.Sprintf("web-view-%d", id)), wv).Fill()
			})
			s.renderWebRail(c, id, spec, railH)
		})

		// The other three sides resize too, just outside the card where the
		// page cannot eat the pointer.
		cardW := s.webCardRect[id].W
		if cardW <= 0 {
			cardW = s.editorContentWidth()
		}
		s.renderWebEdge(c, id, spec, width, "top", totalH)
		s.renderWebEdge(c, id, spec, width, "left", totalH)
		s.renderWebEdge(c, id, spec, width, "right", totalH, cardW)
	})
}

// webBlockRailHeight is the strip along the card's bottom edge; it is the only
// part of a web block the editor can see pointer events on, so resizing lives
// there, exactly where the pointer already looks for it.
const webBlockRailHeight float32 = 12

// renderWebRail draws the card's bottom grip. Pressing it starts a resize the
// note handles with the pointer position; hovering it is the only hint the
// pointer needs that the edge is grabbable.
func (s *Session) renderWebRail(c *ui.Context, id model.BlockID, spec WebSpec, railH float32) {
	pal := theme.Ocean()
	rail := ui.Row(c.Key(fmt.Sprintf("web-rail-%d", id))).FillWidth().Height(railH).Shrink(0).Center()
	rail.Cursor(ui.CursorResizeNS)
	hot := rail.Hovered() || s.webResize[id] != nil
	s.dragWebEdge(rail, id, "bottom", spec, 0)
	rail.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if appUi.IsProbeEnabled() {
			appUi.RecordBounds(webProbeID(id, "rail"), r)
		}
		gripW := min(r.W*0.12, s.scale(40))
		gripH := max(s.scale(3), 3)
		col := pal.BtnBorder
		if hot {
			col = pal.TextSecondary
		}
		p.Fill(ui.Rect{X: r.X + (r.W-gripW)/2, Y: r.Y + (railH-gripH)/2, W: gripW, H: gripH}, col, gripH/2)
	})
}

// renderWebEdge lays one invisible strip over an edge of the card and wires it
// to the same resize the bottom grip uses.
func (s *Session) renderWebEdge(c *ui.Context, id model.BlockID, spec WebSpec, width float32, edge string, args ...float32) {
	el := ui.Box(c.Key(fmt.Sprintf("web-edge-%s-%d", edge, id))).Absolute()
	thickness := s.scale(webBlockEdgeWidth)
	side := float32(0)
	if len(args) > 0 {
		side = args[0]
	}
	switch edge {
	case "top":
		el.Top(0).Left(0).Right(0).Height(thickness).Cursor(ui.CursorResizeNS)
	case "left":
		el.Top(0).Left(-thickness).Width(thickness).Height(side).Cursor(ui.CursorResizeEW)
	case "right":
		cardW := s.editorContentWidth()
		if len(args) > 1 {
			cardW = args[1]
		}
		el.Top(0).Left(cardW).Width(thickness).Height(side).Cursor(ui.CursorResizeEW)
	}
	s.dragWebEdge(el, id, edge, spec, width)
}

// webColumnWidth is how wide the note's column is right now: the card's own
// frame while it fills the column, the editor's column width otherwise.
func (s *Session) webColumnWidth(id model.BlockID) float32 {
	if w := s.webWrapRect[id].W; w > 0 {
		return w
	}
	return s.editorContentWidth()
}

// dragWebEdge turns the pointer's movement on one edge into the card's size and
// writes the result back into the fence when the pointer is released.
func (s *Session) dragWebEdge(el ui.Element, id model.BlockID, edge string, spec WebSpec, width float32) {
	dx, dy, held := el.Dragged()
	st := s.webResize[id]
	if held {
		if st == nil {
			if width <= 0 {
				width = s.webCardRect[id].W
			}
			st = &webResizeState{edge: edge, h: spec.Height, w: width, column: s.webWrapRect[id].W}
			if h, ok := s.webHeights[id]; ok && h > 0 {
				st.h = h
			}
			if w, ok := s.webWidths[id]; ok && w > 0 {
				st.w = w
			}
			s.webResize[id] = st
		}
		switch edge {
		case "top":
			st.h = clampWebHeight(st.h - dy)
			s.webHeights[id] = st.h
		case "bottom":
			st.h = clampWebHeight(st.h + dy)
			s.webHeights[id] = st.h
		case "left":
			st.w = clampWebWidth(st.w-dx, st.column)
			s.webWidths[id] = st.w
		case "right":
			st.w = clampWebWidth(st.w+dx, st.column)
			s.webWidths[id] = st.w
		}
		return
	}
	if st == nil || st.edge != edge {
		return
	}
	delete(s.webResize, id)
	if edge == "top" || edge == "bottom" {
		delete(s.webHeights, id)
		s.SetWebBlockHeight(id, st.h)
		return
	}
	delete(s.webWidths, id)
	s.SetWebBlockWidth(id, st.w, st.column)
}

// editorContentWidth is the width of the note's text column.
func (s *Session) editorContentWidth() float32 {
	if w := s.scale(theme.EditorStandardWidth); w > 0 {
		return w
	}
	return s.scale(672)
}

// webBlockWidth reports the card's own width this frame; zero follows the note
// column.
func (s *Session) webBlockWidth(id model.BlockID, spec WebSpec) float32 {
	w := spec.Width
	if queued, ok := s.webWidths[id]; ok && queued > 0 {
		w = queued
	}
	if w <= 0 {
		return 0
	}
	return clampWebWidth(w, s.webWrapRect[id].W)
}

// clampWebWidth keeps the card inside what the column has to give.
func clampWebWidth(w, column float32) float32 {
	if column > 0 {
		return min(max(w, webBlockMinWidth), column)
	}
	return min(max(w, webBlockMinWidth), webBlockMaxWidth)
}

// webProbeID names the probe of a web block's part, for hit testing and tests.
func webProbeID(id model.BlockID, part string) string {
	return "web-" + part + "-" + strconv.FormatInt(int64(id), 10)
}

func (s *Session) renderWebBar(c *ui.Context, b *model.Block, spec WebSpec, barH float32, active bool) {
	pal := theme.Ocean()
	id := b.ID
	raw := spec.URL
	if loc := s.webLocation(id); loc != "" {
		// The page may have moved inside the block (a search result, a link):
		// the bar follows the page, not the fence it started from.
		raw = loc
	}
	host, path := webHostPath(raw)

	bar := ui.Row(c.Key(fmt.Sprintf("web-bar-%d", id))).FillWidth().Height(barH).Shrink(0).
		PaddingX(s.scale(theme.Space8)).AlignItems(ui.Center).Gap(s.scale(theme.Space6)).
		Background(pal.Sidebar)
	appUi.Probe(bar, webProbeID(id, "bar"))
	bar.Children(func() {
		chipSize := s.scale(16)
		chip := ui.Box(c.Key(fmt.Sprintf("web-fav-%d", id))).Size(chipSize, chipSize).Shrink(0).Center().Clip().
			Radius(s.scale(theme.RadiusXS))
		chip.Children(func() {
			if icon := s.webIconFor(id); icon != nil {
				ui.Image(c, icon).Size(chipSize, chipSize).TextColor(pal.TextSecondary)
				return
			}
			icons.Draw(c, icons.Globe, s.scale(14), pal.DuoIconColors(pal.TextSecondary))
		})
		label := host
		if name := strings.TrimSpace(spec.Name); name != "" {
			label = name
		}
		ui.Text(c, label).FontSize(s.scale(theme.FontMeta)).LineHeight(s.scale(theme.LineMeta)).
			FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
		if path != "" {
			ui.Text(c, path).FontSize(s.scale(theme.FontMeta)).LineHeight(s.scale(theme.LineMeta)).
				TextColor(pal.TextSecondary).SingleLine()
		}
		ui.Box(c).Grow(1)
		s.renderWebBarButton(c, icons.ArrowLeft, "back", id, active, WebActionBack, theme.Tr("后退", "Back"))
		s.renderWebBarButton(c, icons.Refresh, "reload", id, active, WebActionReload, theme.Tr("刷新", "Reload"))
		expand := appUi.IconButton(c, icons.WindowMax, appUi.IconButtonOptions{
			ID:       fmt.Sprintf("web-expand-%d", id),
			Label:    theme.Tr("放大显示", "Expand"),
			Size:     s.scale(theme.HeightMicro),
			IconSize: s.scale(theme.IconInline),
		})
		if expand.Clicked() && s.OnWebExpand != nil {
			s.OnWebExpand(id)
		}
		s.renderWebBarButton(c, icons.LinkOpen, "external", id, active, WebActionExternal, theme.Tr("在浏览器打开", "Open in browser"))
	})
}

func (s *Session) renderWebBarButton(c *ui.Context, glyph icons.Icon, kind string, id model.BlockID, active bool, action WebAction, label string) {
	btn := appUi.IconButton(c, glyph, appUi.IconButtonOptions{
		ID:       fmt.Sprintf("web-%s-%d", kind, id),
		Label:    label,
		Size:     s.scale(theme.HeightMicro),
		IconSize: s.scale(theme.IconInline),
	})
	if btn.Clicked() && s.OnWebAction != nil {
		s.OnWebAction(id, action)
	}
}

// renderWebNotice draws the block's body when there is no page to show: the
// blocked state, or the state before anything has been requested.
func (s *Session) renderWebNotice(c *ui.Context, title, detail, note string, loadable bool) {
	pal := theme.Ocean()
	col := ui.Column(c.Key("web-notice")).Fill().Center().Gap(s.scale(theme.Space6))
	col.Children(func() {
		icon := icons.LinkOff
		if loadable {
			icon = icons.Refresh
		}
		appUi.IconButton(c, icon, appUi.IconButtonOptions{
			ID:       "web-notice-icon",
			Size:     s.scale(theme.HeightLarge),
			IconSize: s.scale(theme.IconChrome),
			Disabled: true,
		})
		ui.Text(c, title).FontSize(s.scale(theme.FontBody)).LineHeight(s.scale(theme.LineBody)).
			FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
		if detail != "" {
			ui.Text(c, detail).FontSize(s.scale(theme.FontMeta)).LineHeight(s.scale(theme.LineMeta)).
				TextColor(pal.TextSecondary).SingleLine()
		}
		ui.Text(c, note).FontSize(s.scale(theme.FontMeta)).LineHeight(s.scale(theme.LineMeta)).
			TextColor(pal.TextSecondary).Center().MaxWidth(s.scale(360))
	})
}

// pruneOrphanWebViews drops the views of web blocks that left the document, so
// deleting or replacing a block releases its page instead of keeping it alive
// until the note closes.
func (s *Session) pruneOrphanWebViews() {
	if len(s.webViews) == 0 || s.doc == nil {
		return
	}
	live := make(map[model.BlockID]bool, len(s.webViews))
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if _, ok := ParseWebSpec(b); ok {
			live[b.ID] = true
		}
	}
	for id := range s.webViews {
		if live[id] {
			continue
		}
		delete(s.webViews, id)
		if s.OnWebViewDrop != nil {
			s.OnWebViewDrop(id)
		}
	}
}

// webIconFor returns the site's favicon once the host has fetched it; nil means
// "draw the globe", which is also the state before anything was fetched.
func (s *Session) webIconFor(id model.BlockID) ui.ImageSource {
	s.webIconMu.Lock()
	src := s.webIcons[id]
	s.webIconMu.Unlock()
	if src != nil {
		return src
	}
	if s.OnWebIcon == nil {
		return nil
	}
	src = s.OnWebIcon(id)
	if src != nil {
		s.SetWebIcon(id, src)
	}
	return src
}

// SetWebIcon publishes a site icon to the block; nil drops the old one, which
// is what happens when the page moves to another site.
func (s *Session) SetWebIcon(id model.BlockID, src ui.ImageSource) {
	s.webIconMu.Lock()
	defer s.webIconMu.Unlock()
	if src == nil {
		delete(s.webIcons, id)
		return
	}
	s.webIcons[id] = src
}

// SetWebLocation records where the page inside a block is right now, so the
// bar can show it; nil-equivalent (an empty string) falls back to the fence.
func (s *Session) SetWebLocation(id model.BlockID, raw string) {
	s.webIconMu.Lock()
	defer s.webIconMu.Unlock()
	if raw == "" {
		delete(s.webLoc, id)
		return
	}
	s.webLoc[id] = raw
}

// WebBlockLocation is where the block's page is now, empty before it moves.
func (s *Session) WebBlockLocation(id model.BlockID) string { return s.webLocation(id) }

func (s *Session) webLocation(id model.BlockID) string {
	s.webIconMu.Lock()
	defer s.webIconMu.Unlock()
	return s.webLoc[id]
}

// webBlockHeight is the height the card uses right now: the live drag value
// while the pointer is down, otherwise what the fence says.
func (s *Session) webBlockHeight(id model.BlockID, spec WebSpec) float32 {
	if h, ok := s.webHeights[id]; ok && h > 0 {
		return clampWebHeight(h)
	}
	return spec.Height
}

func clampWebHeight(h float32) float32 {
	return min(max(h, webBlockMinHeight), webBlockMaxHeight)
}

// AddWebScroll queues the distance the page could not consume because it was
// already at its top or bottom; the next frame moves the note by it.
func (s *Session) AddWebScroll(dy float32) bool {
	if dy == 0 {
		return false
	}
	s.webScrollMu.Lock()
	defer s.webScrollMu.Unlock()
	from := s.bodyScroll.Y
	want := s.webScrollPending + dy
	next := from + want
	if next < 0 {
		next = 0
	}
	if next > s.bodyScroll.MaxY {
		next = s.bodyScroll.MaxY
	}
	// Keep the queue inside what the note can actually travel, so wheeling past
	// the end does not park a jump for later, and report whether anything moved
	// (the caller only repaints when it did).
	s.webScrollPending = next - from
	return next != from
}

// SpendWebScroll moves the note by the queued distance. It reports whether
// anything moved so the caller can request a frame.
func (s *Session) SpendWebScroll() bool {
	s.webScrollMu.Lock()
	dy := s.webScrollPending
	s.webScrollPending = 0
	s.webScrollMu.Unlock()
	if dy == 0 {
		return false
	}
	next := min(max(s.bodyScroll.Y+dy, 0), s.bodyScroll.MaxY)
	if next == s.bodyScroll.Y {
		return false
	}
	s.bodyScroll.Y = next
	return true
}

// webResizeState is one drag on one edge: where it started, and where it has
// brought the card so far.
type webResizeState struct {
	edge   string
	h      float32
	w      float32
	column float32
}

func (s *Session) SetWebBlockHeight(id model.BlockID, h float32) {
	if s.doc == nil {
		return
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.ID != id {
			continue
		}
		next := withWebAttr(b.Language, "height", clampWebHeight(h))
		if next == b.Language {
			return
		}
		s.pushUndo()
		b.Language = next
		b.CleanSource = ""
		s.markDirty()
		return
	}
}

func withWebHeight(lang string, h float32) string {
	return withWebAttr(lang, "height", h)
}

// SetWebBlockWidth gives the block a width of its own, or takes it away again
// when the card has been dragged out to the whole column.
func (s *Session) SetWebBlockWidth(id model.BlockID, w, column float32) {
	if s.doc == nil {
		return
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.ID != id {
			continue
		}
		var next string
		if column > 0 && w >= column-1 {
			next = withoutWebAttr(b.Language, "width")
		} else {
			next = withWebAttr(b.Language, "width", w)
		}
		if next == b.Language {
			return
		}
		s.pushUndo()
		b.Language = next
		b.CleanSource = ""
		s.markDirty()
		return
	}
}

// withWebAttr sets key=value in a fence's info string, keeping every other
// attribute in the order it was typed.
func withWebAttr(lang, key string, value float32) string {
	rounded := int(math.Round(float64(value)/10)) * 10
	fields := strings.Fields(lang)
	out := make([]string, 0, len(fields)+1)
	done := false
	for i, f := range fields {
		if i == 0 {
			out = append(out, f)
			continue
		}
		if k, _, ok := strings.Cut(f, "="); ok && strings.EqualFold(k, key) {
			out = append(out, key+"="+strconv.Itoa(rounded))
			done = true
			continue
		}
		out = append(out, f)
	}
	if !done {
		out = append(out, key+"="+strconv.Itoa(rounded))
	}
	return strings.Join(out, " ")
}

func withoutWebAttr(lang, key string) string {
	fields := strings.Fields(lang)
	out := make([]string, 0, len(fields))
	for i, f := range fields {
		if i > 0 {
			if k, _, ok := strings.Cut(f, "="); ok && strings.EqualFold(k, key) {
				continue
			}
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

// SplitWebHostPath splits a URL into the host shown on the toolbar and the
// rest of the path.
func SplitWebHostPath(raw string) (host, path string) {
	return webHostPath(raw)
}

// webViewRetryFrames is how many renders to wait before asking a failed view
// request again (roughly a fifth of a second at 60fps).
const webViewRetryFrames uint64 = 12

// webEagerViews is how many web views a note may start without looking at
// where the blocks are; the rest wait until the reader scrolls close.
const webEagerViews = 2

// webBlockNearViewport reports whether the block's card (placed by the previous
// frame) is within a viewport of the visible area.
func (s *Session) webBlockNearViewport(id model.BlockID) bool {
	r, ok := s.webCardRect[id]
	if !ok || s.scrollRect.H <= 0 {
		// Nothing placed yet: let it load rather than stall the first frame.
		return true
	}
	top := s.scrollRect.Y - s.scrollRect.H
	bottom := s.scrollRect.Y + 2*s.scrollRect.H
	return r.Y+r.H >= top && r.Y <= bottom
}
