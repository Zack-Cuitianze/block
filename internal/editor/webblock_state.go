package editor

import (
	"math"
	"strconv"
	"strings"

	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

// WebStatusKind is how far a block's page has got.
type WebStatusKind uint8

const (
	// WebStatusNone means nothing has been requested for this block yet.
	WebStatusNone WebStatusKind = iota
	// WebStatusLoading means the page is on its way.
	WebStatusLoading
	// WebStatusReady means the page finished loading.
	WebStatusReady
	// WebStatusFailed means loading failed; the card shows the error.
	WebStatusFailed
)

// WebStatus is what the card knows about its page this frame. The host pushes
// it; the editor never polls a native view for it, so the card stays correct
// even after the view was thrown away and recreated.
type WebStatus struct {
	Kind       WebStatusKind
	Err        string
	Title      string
	CanBack    bool
	CanForward bool
}

// SetWebLoading marks a block as loading and drops the previous error.
func (s *Session) SetWebLoading(id model.BlockID) {
	s.webStatusMu.Lock()
	defer s.webStatusMu.Unlock()
	st := s.webStatus[id]
	st.Kind = WebStatusLoading
	st.Err = ""
	s.webStatus[id] = st
}

// SetWebReady records a finished load and the page's navigation state.
func (s *Session) SetWebReady(id model.BlockID, title string, canBack, canForward bool) {
	s.webStatusMu.Lock()
	defer s.webStatusMu.Unlock()
	st := s.webStatus[id]
	st.Kind = WebStatusReady
	st.Err = ""
	st.Title = title
	st.CanBack = canBack
	st.CanForward = canForward
	s.webStatus[id] = st
}

// SetWebFailed records a failed load with a reader-facing message.
func (s *Session) SetWebFailed(id model.BlockID, message string) {
	s.webStatusMu.Lock()
	defer s.webStatusMu.Unlock()
	st := s.webStatus[id]
	st.Kind = WebStatusFailed
	st.Err = message
	s.webStatus[id] = st
}

// SetWebTitle records the page's title without changing its load state.
func (s *Session) SetWebTitle(id model.BlockID, title string) {
	s.webStatusMu.Lock()
	defer s.webStatusMu.Unlock()
	st := s.webStatus[id]
	st.Title = title
	s.webStatus[id] = st
}

// SetWebHistory records whether the page can go back or forward.
func (s *Session) SetWebHistory(id model.BlockID, canBack, canForward bool) {
	s.webStatusMu.Lock()
	defer s.webStatusMu.Unlock()
	st := s.webStatus[id]
	st.CanBack = canBack
	st.CanForward = canForward
	s.webStatus[id] = st
}

// WebStatusFor returns the block's current status.
func (s *Session) WebStatusFor(id model.BlockID) WebStatus {
	s.webStatusMu.Lock()
	defer s.webStatusMu.Unlock()
	return s.webStatus[id]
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

// webViewFor returns the block's native view, creating it on first use. It is
// nil while the block waits to load, which is what the placeholder draws.
func (s *Session) webViewFor(b *model.Block, spec WebSpec) ui.NativeWebView {
	if s.webViews == nil {
		s.webViews = make(map[model.BlockID]ui.NativeWebView)
	}
	// ForgetWebViews drops these maps together; make sure the per-block flags
	// exist again before the first request after a window rebuild.
	if s.webAsked == nil {
		s.webAsked = make(map[model.BlockID]bool)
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
	// Far off screen a block asks for nothing until the reader scrolls to it
	// (or presses Load): no point paying for a page nobody can see.
	if !s.webForced[b.ID] && !s.webBlockNearViewport(b.ID) {
		return nil
	}
	if s.WebStatusFor(b.ID).Kind == WebStatusFailed && !s.webForced[b.ID] {
		// The card is showing an error with its own Retry button. Asking the
		// host again every frame would turn a dead page into a retry loop.
		return nil
	}
	// Every block owns a whole browser process. Once a couple are running,
	// wait to start the next one until its card is near the viewport, so
	// opening a long note does not spawn a dozen of them at once.
	if !s.webForced[b.ID] && len(s.webStarted) >= webEagerViews && !s.webBlockNearViewport(b.ID) {
		return nil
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
	s.SetWebLoading(b.ID)
	wv, ok := s.OnWebView(b.ID, spec)
	if !ok || wv == nil {
		// The window may not exist yet (first frame of a note) or the view
		// could not be made; ask again in a moment instead of leaving the
		// block empty for the rest of the session.
		delete(s.webAsked, b.ID)
		if s.webRetryAt == nil {
			s.webRetryAt = make(map[model.BlockID]uint64)
		}
		s.webRetryAt[b.ID] = s.frame + webViewRetryFrames
		delete(s.webStarted, b.ID)
		return nil
	}
	delete(s.webRetryAt, b.ID)
	delete(s.webForced, b.ID)
	if s.webViews == nil {
		s.webViews = make(map[model.BlockID]ui.NativeWebView)
	}
	s.webViews[b.ID] = wv
	return wv
}

// LoadWebBlock starts a page the reader asked for by hand, bypassing the
// note's eager-load budget.
func (s *Session) LoadWebBlock(id model.BlockID) {
	// A dismissed local-file prompt comes back rather than starting a file
	// that was never allowed.
	if spec, ok := s.WebBlockSpecFor(id); ok {
		if policy, _ := WebURLPolicyOf(spec.URL); policy == WebURLAskLocal && !s.webBlockApproved(id, spec.URL) {
			if s.webGateDismissed != nil {
				delete(s.webGateDismissed, id)
			}
			return
		}
	}
	if s.webForced == nil {
		s.webForced = make(map[model.BlockID]bool)
	}
	s.webForced[id] = true
	delete(s.webAsked, id)
	if s.webRetryAt != nil {
		delete(s.webRetryAt, id)
	}
	s.webStatusMu.Lock()
	st := s.webStatus[id]
	if st.Kind == WebStatusFailed {
		st.Kind = WebStatusNone
		st.Err = ""
	}
	s.webStatus[id] = st
	s.webStatusMu.Unlock()
}

// RetryWebBlock forgets a failed attempt so the next frame asks the host
// again; the error state's Retry button and the context menu call it.
func (s *Session) RetryWebBlock(id model.BlockID) {
	delete(s.webAsked, id)
	if wv, ok := s.webViews[id]; ok && wv != nil {
		if s.OnWebViewDrop != nil {
			s.OnWebViewDrop(id)
		}
		delete(s.webViews, id)
	}
	if s.webForced == nil {
		s.webForced = make(map[model.BlockID]bool)
	}
	// The reader asked for this one by hand: it may start even when the note
	// is already holding its budget of views.
	s.webForced[id] = true
	s.SetWebLocation(id, "")
	delete(s.webStarted, id)
	if s.webRetryAt != nil {
		delete(s.webRetryAt, id)
	}
	s.webStatusMu.Lock()
	st := s.webStatus[id]
	st = WebStatus{}
	s.webStatus[id] = st
	s.webStatusMu.Unlock()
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
	s.webRetryAt = nil
	s.webForced = nil
}

// webBlockApproved reports whether the reader already said yes to this block's
// local file. The answer is tied to the URL: editing the fence asks again.
// WebBlockApproved reports whether a local page has been allowed to open.
func (s *Session) WebBlockApproved(id model.BlockID, raw string) bool {
	return s.webBlockApproved(id, raw)
}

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

// SetWebEditing puts a block back into its fence for repair, dropping its
// page so the old one does not keep running behind the source.
func (s *Session) SetWebEditing(id model.BlockID) {
	if s.webEditing == nil {
		s.webEditing = make(map[model.BlockID]bool)
	}
	s.webEditing[id] = true
	if s.OnWebViewDrop != nil {
		s.OnWebViewDrop(id)
	}
	delete(s.webViews, id)
	delete(s.webAsked, id)
	delete(s.webStarted, id)
}

// pruneOrphanWebViews drops the state of web blocks that left the document,
// so deleting or replacing a block releases its page instead of keeping it
// alive until the note closes.
func (s *Session) pruneOrphanWebViews() {
	if s.doc == nil {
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
		delete(s.webAsked, id)
		delete(s.webStarted, id)
		s.webStatusMu.Lock()
		delete(s.webStatus, id)
		s.webStatusMu.Unlock()
		delete(s.webLoc, id)
		delete(s.webAllowed, id)
		delete(s.webGateDismissed, id)
		s.webIconMu.Lock()
		delete(s.webIcons, id)
		s.webIconMu.Unlock()
		if s.OnWebViewDrop != nil {
			s.OnWebViewDrop(id)
		}
	}
}

// webIconFor returns the site's favicon once the host has fetched it; nil
// means "draw the globe", which is also the state before anything was fetched.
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
// bar can show it; an empty string falls back to the fence.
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
	// Keep the queue inside what the note can actually travel, so wheeling
	// past the end does not park a jump for later, and report whether
	// anything moved (the caller only repaints when it did).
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

// webResizeState is one drag on one edge: what it started from, and where it
// has brought the card so far.
type webResizeState struct {
	edge   string
	h      float32
	w      float32
	column float32
}

// SetWebBlockHeight writes a new height into the fence, rounded to ten points
// so a drag does not produce a different number on every pixel.
func (s *Session) SetWebBlockHeight(id model.BlockID, h float32) {
	if s.doc == nil {
		return
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.ID != id {
			continue
		}
		next := withWebAttr(b.Language, "height", strconv.Itoa(int(math.Round(float64(clampWebHeight(h))/10))*10))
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

// SetWebBlockName writes the block's own name into the fence. An empty name
// removes the attribute; the page's title still labels the card in that case.
func (s *Session) SetWebBlockName(id model.BlockID, name string) {
	if s.doc == nil {
		return
	}
	name = strings.TrimSpace(name)
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.ID != id {
			continue
		}
		next := b.Language
		if name == "" {
			next = withoutWebAttr(next, "name")
		} else {
			next = withWebAttr(next, "name", webFenceValue(name))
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

// BeginWebRename puts the block's title into editing mode, with the current
// name as the starting text.
func (s *Session) BeginWebRename(id model.BlockID) {
	spec, ok := s.WebBlockSpecFor(id)
	if !ok {
		return
	}
	if s.webRename == nil {
		s.webRename = make(map[model.BlockID]bool)
	}
	if s.webRenameSeen == nil {
		s.webRenameSeen = make(map[model.BlockID]bool)
	}
	s.webRename[id] = true
	s.webRenameText = spec.Name
	delete(s.webRenameSeen, id)
}

// WebBlockRenaming reports whether the block's title is being edited.
func (s *Session) WebBlockRenaming(id model.BlockID) bool {
	return s.webRename[id]
}

// CommitWebRename writes the edited name into the fence and leaves editing.
func (s *Session) CommitWebRename(id model.BlockID) {
	if !s.webRename[id] {
		return
	}
	s.SetWebBlockName(id, s.webRenameText)
	delete(s.webRename, id)
	delete(s.webRenameSeen, id)
}

// CancelWebRename leaves editing without changing the block.
func (s *Session) CancelWebRename(id model.BlockID) {
	delete(s.webRename, id)
	delete(s.webRenameSeen, id)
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
			next = withWebAttr(b.Language, "width", strconv.Itoa(int(math.Round(float64(w)/10))*10))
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
// token exactly as it was typed — names with spaces included.
func withWebAttr(lang, key, value string) string {
	tokens := webAttrs(lang)
	out := make([]string, 0, len(tokens)+1)
	done := false
	for i, token := range tokens {
		if i == 0 {
			out = append(out, token)
			continue
		}
		if webAttrName(token) == strings.ToLower(key) {
			out = append(out, key+"="+value)
			done = true
			continue
		}
		out = append(out, token)
	}
	if !done {
		out = append(out, key+"="+value)
	}
	return strings.Join(out, " ")
}

func withoutWebAttr(lang, key string) string {
	tokens := webAttrs(lang)
	out := make([]string, 0, len(tokens))
	for i, token := range tokens {
		if i > 0 && webAttrName(token) == strings.ToLower(key) {
			continue
		}
		out = append(out, token)
	}
	return strings.Join(out, " ")
}

// webViewRetryFrames is how many renders to wait before asking a failed view
// request again (roughly a fifth of a second at 60fps).
const webViewRetryFrames uint64 = 12

// webEagerViews is how many web views a note may start without looking at
// where the blocks are; the rest wait until the reader scrolls close.
const webEagerViews = 2

// webBlockNearViewport reports whether the block's card (placed by the
// previous frame) is within a viewport of the visible area.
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
