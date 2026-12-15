package editor

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"block/internal/codepreview"
	"block/internal/files"
	"block/internal/mindmap"
	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

const (
	minEmbedHeight float32 = 180
	maxEmbedHeight float32 = 1600
)

// StatefulFileEmbedHost is optionally implemented by hosts that also persist
// per-embed preview state (such as inline PDF page/scroll/zoom) keyed by
// (notePath, embedKey). Hosts that only implement fileEmbedHost continue to work.
type StatefulFileEmbedHost interface {
	NewFilePreviewWithState(notePath, embedKey string, target model.VerifiedFileTarget) FilePreview
}

func isDraftNotePath(p string) bool {
	base := filepath.Base(p)
	return strings.HasPrefix(base, ".block-draft-") && strings.HasSuffix(base, ".md")
}

func (s *Session) persistsViewState() bool {
	return s != nil && s.notePath != "" && !isDraftNotePath(s.notePath) && !s.minimal && !s.notePreview && !s.embedded && s.previewMedia == nil
}

func normalizeEmbedStateLink(link string) string {
	raw := strings.TrimSpace(link)
	if raw == "" {
		return ""
	}
	if unesc, err := url.PathUnescape(raw); err == nil && strings.TrimSpace(unesc) != "" {
		raw = strings.TrimSpace(unesc)
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && !isWindowsDrivePath(raw) {
		return raw
	}
	cleaned := path.Clean(raw)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// EmbedStateKey builds a stable persistence key for an embedded HTML/PDF block
// from its normalized Markdown link and 0-based occurrence index within the note.
func EmbedStateKey(link string, occ int) string {
	norm := normalizeEmbedStateLink(link)
	if norm == "" {
		return ""
	}
	if occ < 0 {
		occ = 0
	}
	return norm + "#" + strconv.Itoa(occ)
}

func clampEmbedHeight(h float32) float32 {
	if h >= minEmbedHeight && h <= maxEmbedHeight {
		return float32(math.Round(float64(h)))
	}
	return defaultEmbedHeight
}

func (s *Session) embedStateKeys(fn func(idx int, id model.BlockID, link, key string)) {
	if s == nil || s.doc == nil {
		return
	}
	seen := make(map[string]int)
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		link := s.embedLink(b)
		if link == "" {
			continue
		}
		norm := normalizeEmbedStateLink(link)
		if norm == "" {
			continue
		}
		occ := seen[norm]
		seen[norm] = occ + 1
		fn(i, b.ID, link, EmbedStateKey(norm, occ))
	}
}

func (s *Session) embedStateKeyForBlock(targetID model.BlockID) string {
	var found string
	s.embedStateKeys(func(_ int, id model.BlockID, _, key string) {
		if id == targetID {
			found = key
		}
	})
	return found
}

func (s *Session) restoreEmbedStates() {
	if !s.persistsViewState() || s.doc == nil {
		return
	}
	saved := files.GetNoteViewState(s.notePath).Embeds
	if len(saved) == 0 {
		return
	}
	if s.fileEmbeds == nil {
		s.fileEmbeds = make(map[model.BlockID]*fileEmbed)
	}
	s.embedStateKeys(func(_ int, id model.BlockID, link, key string) {
		ev, ok := saved[key]
		if !ok {
			return
		}
		h := clampEmbedHeight(ev.Height)
		if !ev.Open && h == defaultEmbedHeight {
			return
		}
		if cur := s.fileEmbeds[id]; cur != nil && cur.link == link {
			cur.height = h
			if cur.open != ev.Open {
				if !ev.Open {
					cur.release()
				}
				cur.open = ev.Open
			}
			return
		}
		s.fileEmbeds[id] = &fileEmbed{
			link:   link,
			height: h,
			open:   ev.Open,
		}
	})
}

func (s *Session) persistEmbedState(id model.BlockID, st *fileEmbed) {
	if !s.persistsViewState() || st == nil {
		return
	}
	key := s.embedStateKeyForBlock(id)
	if key == "" {
		return
	}
	open := st.open
	height := clampEmbedHeight(st.height)
	files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
		var ev files.EmbedViewState
		if nv.Embeds != nil {
			ev = nv.Embeds[key]
		}
		ev.Open = open
		if height == defaultEmbedHeight && !open {
			ev.Height = 0
		} else {
			ev.Height = height
		}
		if !ev.Open && ev.Height == 0 && ev.PDFPage == 0 && ev.PDFScroll == 0 && ev.PDFZoom == "" && ev.PDFScale == 0 {
			delete(nv.Embeds, key)
			return
		}
		if nv.Embeds == nil {
			nv.Embeds = make(map[string]files.EmbedViewState)
		}
		nv.Embeds[key] = ev
	})
}

func (s *Session) migrateEmbedStateKey(oldKey, newKey string, st *fileEmbed) {
	if !s.persistsViewState() || st == nil {
		return
	}
	stillHasOld := false
	if oldKey != "" && oldKey != newKey {
		s.embedStateKeys(func(_ int, _ model.BlockID, _, k string) {
			if k == oldKey {
				stillHasOld = true
			}
		})
	}
	height := clampEmbedHeight(st.height)
	open := st.open
	files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
		if oldKey != "" && oldKey != newKey && !stillHasOld && nv.Embeds != nil {
			delete(nv.Embeds, oldKey)
		}
		if newKey == "" {
			return
		}
		if nv.Embeds == nil {
			nv.Embeds = make(map[string]files.EmbedViewState)
		}
		ev := files.EmbedViewState{
			Open: open,
		}
		if open || height != defaultEmbedHeight {
			ev.Height = height
		}
		nv.Embeds[newKey] = ev
	})
}

// --- MindMap per-block view state ---

func (s *Session) mindMapStateKeys(fn func(idx int, id model.BlockID, key string)) {
	if s == nil || s.doc == nil {
		return
	}
	seenTitle := make(map[string]int)
	mmIdx := 0
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if !isMindMapBlock(b) {
			continue
		}
		title := strings.TrimSpace(mindmap.FirstSheetRootTitle(b.Code))
		var key string
		if title != "" {
			occ := seenTitle[title]
			seenTitle[title] = occ + 1
			key = title + "#" + strconv.Itoa(occ)
		} else {
			key = "#" + strconv.Itoa(mmIdx)
		}
		mmIdx++
		fn(i, b.ID, key)
	}
}

func (s *Session) mindMapStateKeyForBlock(targetID model.BlockID) (int, string) {
	foundIdx := -1
	var foundKey string
	s.mindMapStateKeys(func(idx int, id model.BlockID, key string) {
		if id == targetID {
			foundIdx = idx
			foundKey = key
		}
	})
	return foundIdx, foundKey
}

func filesToMindMapViewState(in files.MindMapViewState) mindmap.PersistedViewState {
	out := mindmap.PersistedViewState{
		InlineHeight: in.InlineHeight,
		ActiveSheet:  in.ActiveSheet,
		ViewMode:     in.ViewMode,
	}
	if len(in.Sheets) > 0 {
		out.Sheets = make(map[string]mindmap.PersistedSheetState, len(in.Sheets))
		for k, sh := range in.Sheets {
			dst := mindmap.PersistedSheetState{}
			if len(sh.Folds) > 0 {
				dst.Folds = append([]string(nil), sh.Folds...)
			}
			if sh.InlineCam != nil && sh.InlineCam.Set {
				dst.InlineCam = &mindmap.PersistedCameraState{
					Scale: sh.InlineCam.Scale,
					PanX:  sh.InlineCam.PanX,
					PanY:  sh.InlineCam.PanY,
					Set:   true,
				}
			}
			if sh.FullCam != nil && sh.FullCam.Set {
				dst.FullCam = &mindmap.PersistedCameraState{
					Scale: sh.FullCam.Scale,
					PanX:  sh.FullCam.PanX,
					PanY:  sh.FullCam.PanY,
					Set:   true,
				}
			}
			out.Sheets[k] = dst
		}
	}
	return out
}

func mindMapToFilesViewState(in mindmap.PersistedViewState) files.MindMapViewState {
	out := files.MindMapViewState{
		InlineHeight: in.InlineHeight,
		ActiveSheet:  in.ActiveSheet,
		ViewMode:     in.ViewMode,
	}
	if len(in.Sheets) > 0 {
		out.Sheets = make(map[string]files.MindMapSheetState, len(in.Sheets))
		for k, sh := range in.Sheets {
			dst := files.MindMapSheetState{}
			if len(sh.Folds) > 0 {
				dst.Folds = append([]string(nil), sh.Folds...)
			}
			if sh.InlineCam != nil && sh.InlineCam.Set {
				dst.InlineCam = &files.MindMapCameraState{
					Scale: sh.InlineCam.Scale,
					PanX:  sh.InlineCam.PanX,
					PanY:  sh.InlineCam.PanY,
					Set:   true,
				}
			}
			if sh.FullCam != nil && sh.FullCam.Set {
				dst.FullCam = &files.MindMapCameraState{
					Scale: sh.FullCam.Scale,
					PanX:  sh.FullCam.PanX,
					PanY:  sh.FullCam.PanY,
					Set:   true,
				}
			}
			out.Sheets[k] = dst
		}
	}
	return out
}

func (s *Session) restoreMindMapViewState(id model.BlockID, st *mindmap.BlockState) {
	if !s.persistsViewState() || st == nil {
		return
	}
	idx, key := s.mindMapStateKeyForBlock(id)
	if idx < 0 || key == "" {
		return
	}
	nv := files.GetNoteViewState(s.notePath)
	saved, ok := nv.MindMaps[key]
	if !ok {
		return
	}
	st.ApplyPersistedViewState(s.doc.Blocks[idx].Code, s.effectiveMindMapConfig(), filesToMindMapViewState(saved))
}

func (s *Session) persistMindMapViewState(id model.BlockID, snap mindmap.PersistedViewState) {
	if !s.persistsViewState() {
		return
	}
	_, key := s.mindMapStateKeyForBlock(id)
	if key == "" {
		return
	}
	converted := mindMapToFilesViewState(snap)
	files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
		if converted.InlineHeight == 0 && converted.ActiveSheet == "" && converted.ViewMode == "" && len(converted.Sheets) == 0 {
			delete(nv.MindMaps, key)
			return
		}
		if nv.MindMaps == nil {
			nv.MindMaps = make(map[string]files.MindMapViewState)
		}
		nv.MindMaps[key] = converted
	})
}

func (s *Session) persistAllMindMapViewStates() {
	if !s.persistsViewState() || len(s.mindMapStates) == 0 || s.doc == nil {
		return
	}
	updates := make(map[string]files.MindMapViewState)
	var deletes []string
	s.mindMapStateKeys(func(_ int, id model.BlockID, key string) {
		st := s.mindMapStates[id]
		if st == nil || key == "" {
			return
		}
		converted := mindMapToFilesViewState(st.SnapshotPersistedViewState())
		if converted.InlineHeight == 0 && converted.ActiveSheet == "" && converted.ViewMode == "" && len(converted.Sheets) == 0 {
			deletes = append(deletes, key)
			return
		}
		updates[key] = converted
	})
	if len(updates) == 0 && len(deletes) == 0 {
		return
	}
	files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
		for _, key := range deletes {
			delete(nv.MindMaps, key)
		}
		if len(updates) > 0 {
			if nv.MindMaps == nil {
				nv.MindMaps = make(map[string]files.MindMapViewState, len(updates))
			}
			for key, v := range updates {
				nv.MindMaps[key] = v
			}
		}
	})
}

// --- Code block preview/source toggle ---

func (s *Session) codeShowSourceKeys(fn func(idx int, id model.BlockID, key string)) {
	if s == nil || s.doc == nil {
		return
	}
	seen := make(map[string]int)
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || isMindMapBlock(b) || strings.TrimSpace(b.Code) == "" {
			continue
		}
		canon := codepreview.CanonicalLanguage(b.Language)
		norm := strings.ReplaceAll(b.Code, "\r\n", "\n")
		sum := sha256.Sum256([]byte(norm))
		base := canon + ":" + hex.EncodeToString(sum[:8])
		occ := seen[base]
		seen[base] = occ + 1
		fn(i, b.ID, base+"#"+strconv.Itoa(occ))
	}
}

func (s *Session) restoreCodeShowSource() {
	if !s.persistsViewState() || s.doc == nil {
		return
	}
	saved := files.GetNoteViewState(s.notePath).CodeShowSource
	if len(saved) == 0 {
		return
	}
	s.codeShowSourceKeys(func(idx int, _ model.BlockID, key string) {
		if saved[key] {
			s.doc.Blocks[idx].ShowSource = true
		}
	})
}

func (s *Session) persistCodeShowSource() {
	if !s.persistsViewState() || s.doc == nil {
		return
	}
	var active map[string]bool
	s.codeShowSourceKeys(func(idx int, _ model.BlockID, key string) {
		if s.doc.Blocks[idx].ShowSource {
			if active == nil {
				active = make(map[string]bool)
			}
			active[key] = true
		}
	})
	files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
		nv.CodeShowSource = active
	})
}

// --- Document scroll position ---

func (s *Session) initPendingScrollRestore() {
	if !s.persistsViewState() {
		return
	}
	savedY := files.GetNoteViewState(s.notePath).ScrollY
	if savedY > 1 {
		s.pendingRestoreScrollY = savedY
		s.hasPendingRestoreScroll = true
		s.pendingScrollFrames = 0
		s.lastPersistedScrollY = savedY
	} else {
		s.hasPendingRestoreScroll = false
		s.pendingRestoreScrollY = 0
		s.pendingScrollFrames = 0
		s.lastPersistedScrollY = 0
	}
}

func (s *Session) cancelPendingScrollRestore() {
	if s == nil {
		return
	}
	s.hasPendingRestoreScroll = false
	s.pendingScrollFrames = 0
}

func (s *Session) applyPendingScrollRestore(c *ui.Context) {
	if s == nil || !s.hasPendingRestoreScroll {
		return
	}
	if s.jump.pending || s.scrollInputSeen {
		s.cancelPendingScrollRestore()
		return
	}
	if s.scrollRect.H <= 0 {
		return
	}
	s.pendingScrollFrames++
	if s.bodyScroll.MaxY > 0 {
		target := clampFloat32(s.pendingRestoreScrollY, 0, s.bodyScroll.MaxY)
		s.bodyScroll.Y = target
		s.edgeLastScrollY = target
		s.outlineLastScrollY = target
		if s.bodyScroll.MaxY >= s.pendingRestoreScrollY-1 || s.pendingScrollFrames >= 4 {
			s.hasPendingRestoreScroll = false
			s.lastPersistedScrollY = target
		} else if c != nil {
			c.Invalidate()
		}
		return
	}
	if s.pendingScrollFrames >= 3 {
		s.hasPendingRestoreScroll = false
	} else if c != nil {
		c.Invalidate()
	}
}

func (s *Session) maybePersistScrollY(now time.Time) {
	if !s.persistsViewState() || s.hasPendingRestoreScroll || s.bodyScroll.Scrolling() || s.scrollInputSeen {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !s.lastScrollInputAt.IsZero() && now.Sub(s.lastScrollInputAt) < 350*time.Millisecond {
		return
	}
	curY := max(s.bodyScroll.Y, 0)
	if math.Abs(float64(curY-s.lastPersistedScrollY)) < 2 {
		return
	}
	if !s.lastScrollPersistAt.IsZero() && now.Sub(s.lastScrollPersistAt) < 400*time.Millisecond {
		return
	}
	s.lastScrollPersistAt = now
	s.persistScrollY(false)
}

func (s *Session) persistScrollY(force bool) {
	if !s.persistsViewState() || s.hasPendingRestoreScroll {
		return
	}
	curY := float32(math.Round(float64(max(s.bodyScroll.Y, 0))))
	if curY < 2 {
		curY = 0
	}
	if !force && math.Abs(float64(curY-s.lastPersistedScrollY)) < 1 {
		return
	}
	s.lastPersistedScrollY = curY
	files.UpdateNoteViewState(s.notePath, func(nv *files.NoteViewState) {
		nv.ScrollY = curY
	})
}

// --- Unified restore / flush hooks ---

func (s *Session) restorePersistedViewState() {
	s.restoreFolds()
	s.restoreEmbedStates()
	s.restoreCodeShowSource()
	s.initPendingScrollRestore()
}

func (s *Session) persistResizingEmbeds() {
	if !s.persistsViewState() || len(s.fileEmbeds) == 0 {
		return
	}
	for id, st := range s.fileEmbeds {
		if st != nil && st.resizing {
			st.resizing = false
			s.persistEmbedState(id, st)
		}
	}
}

func (s *Session) flushEmbedPreviews() {
	if s == nil || len(s.fileEmbeds) == 0 {
		return
	}
	type previewFlusher interface {
		FlushViewState()
	}
	for _, st := range s.fileEmbeds {
		if st == nil || st.preview == nil {
			continue
		}
		if fp, ok := st.preview.(previewFlusher); ok {
			fp.FlushViewState()
		}
	}
}

func (s *Session) flushPersistedViewState() {
	s.flushEmbedPreviews()
	s.persistResizingEmbeds()
	s.rememberFolds()
	s.persistAllMindMapViewStates()
	s.persistScrollY(true)
}

// FlushViewState synchronously snapshots the session's active UI view state
// (scroll offset, heading folds, mind map states, resizing embeds, and inline
// preview states such as PDF page/scroll) into the per-note UI state store.
func (s *Session) FlushViewState() {
	if s == nil {
		return
	}
	s.flushPersistedViewState()
}
