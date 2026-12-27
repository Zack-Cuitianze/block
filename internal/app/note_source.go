package app

import (
	"path/filepath"
	"strings"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// noteSourceView holds the editable Markdown source state of one note tab,
// toggled from the titlebar "more" menu.
type noteSourceView struct {
	tab          string
	st           *codeed.State
	codeVersion  uint64
	text         string
	savedText    string
	dirty        bool
	recordedUndo bool
	docRev       uint64
	focusPending bool
	scrollbars   bui.EditorScrollbars
	tabArrows    bui.EditorTabWhitespace
	findOpen     bool
}

func (w *Workspace) noteSourceActiveLocked(tab string) bool {
	return tab != "" && w.noteSource.st != nil && w.noteSource.tab == tab
}

func (w *Workspace) noteSourceActive(tab string) bool {
	w.mu.RLock()
	active := w.noteSourceActiveLocked(tab)
	w.mu.RUnlock()
	return active
}

func (w *Workspace) noteSourceDirtyLocked(tab string) bool {
	return w.noteSourceActiveLocked(tab) && w.noteSource.dirty
}

func (w *Workspace) noteSourceDirty(tab string) bool {
	w.mu.RLock()
	dirty := w.noteSourceDirtyLocked(tab)
	w.mu.RUnlock()
	return dirty
}

func (w *Workspace) noteSourceCurrentText() string {
	w.mu.RLock()
	st := w.noteSource.st
	text := w.noteSource.text
	ver := w.noteSource.codeVersion
	w.mu.RUnlock()
	if st != nil && st.Buffer != nil && st.Buffer.Version() != ver {
		var sb strings.Builder
		_, _ = st.Buffer.WriteTo(&sb)
		return sb.String()
	}
	return text
}

// PasteLargeSource transfers an ordinary note to the same editor used when a
// large file is opened from disk. The paste is one undoable buffer operation.
func (w *Workspace) PasteLargeSource(sess *editor.Session, md string, lo, hi int, raw string) bool {
	tab := sess.NotePath()
	if !w.canSwitchToLargeSource(tab, sess) {
		return false
	}
	surface := writtenNoteSurface(tab, md, sess.DiskFingerprint())
	st := surface.ensureCodeState()
	// In an existing buffer Edit adopts neighbouring line endings. Insert the
	// complete source into an empty buffer in one undo group so even mixed
	// CRLF, CR and LF in the clipboard are retained byte for byte.
	base := strings.TrimPrefix(md, "\uFEFF")
	bomLen := len(md) - len(base)
	prefix, suffix := base[:max(0, lo-bomLen)], base[max(0, hi-bomLen):]
	next := prefix + raw + suffix
	st.Buffer.Transact(func() {
		st.Buffer.Set("")
		st.Buffer.Set(next)
	})
	end := len(prefix) + len(raw)
	pos := end - strings.Count(next[:end], "\r\n")
	st.Select(pos, pos)
	return w.adoptLargeSource(tab, sess, surface)
}

func (w *Workspace) canSwitchToLargeSource(tab string, sess *editor.Session) bool {
	if sess == nil || w.HasActiveCollab(tab) {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.sessions[tab] == sess && w.pluginInsertInFlight[tab] == 0
}

func (w *Workspace) adoptLargeSource(tab string, sess *editor.Session, surface *TabSurface) bool {
	w.bgSaveMu.Lock()
	defer w.bgSaveMu.Unlock()
	if !w.canSwitchToLargeSource(tab, sess) {
		return false
	}
	if isDraftTabPath(tab) {
		tab = w.materializeDraftWithContent(tab, true)
		if tab == "" {
			return false
		}
		surface.Path, surface.code.Label = tab, filepath.Base(tab)
	}
	surface.DiskFingerprint = sess.DiskFingerprint()
	surface.Source.DiskFingerprint = surface.DiskFingerprint
	surface.setSaveDiverged(sess.Dirty())
	surface.configureLargeSource(sourceHasLongLine(surface.code.Buffer.Snapshot()))
	surface.codeVersion = surface.code.Buffer.Version()
	surface.RequestFocus()
	binding, _ := w.tabBinding(tab)
	w.installTabSurface(tab, surface, &binding)
	surface.scheduleAsyncSourceSave(surface.code.Buffer.Snapshot(), surface.codeVersion)
	w.RequestRedraw()
	return true
}

func (w *Workspace) syncNoteSourceBuffer() {
	w.syncNoteSourceBufferWithDoc("", nil)
}

func (w *Workspace) syncNoteSourceBufferWithDoc(parsedText string, parsed *model.Doc) {
	w.mu.RLock()
	tab := w.noteSource.tab
	st := w.noteSource.st
	ver := w.noteSource.codeVersion
	savedText := w.noteSource.savedText
	recordedUndo := w.noteSource.recordedUndo
	sess := w.sessions[tab]
	w.mu.RUnlock()

	if tab == "" || st == nil || st.Buffer == nil {
		return
	}
	curVer := st.Buffer.Version()
	if curVer == ver {
		return
	}
	var sb strings.Builder
	_, _ = st.Buffer.WriteTo(&sb)
	nextText := sb.String()
	dirty := nextText != savedText

	var nextDocRev uint64
	if sess != nil {
		doc := parsed
		if doc == nil || nextText != parsedText {
			doc = w.codec.Parse(nextText)
		}
		sess.ApplySourceDoc(doc, !recordedUndo, dirty)
		nextDocRev = sess.DocRev()
	}

	w.mu.Lock()
	if w.noteSourceActiveLocked(tab) && w.noteSource.st == st {
		w.noteSource.codeVersion = curVer
		w.noteSource.text = nextText
		w.noteSource.dirty = dirty
		if sess != nil {
			w.noteSource.recordedUndo = true
			w.noteSource.docRev = nextDocRev
		}
	}
	w.mu.Unlock()
}

func (w *Workspace) markNoteSourceSaved(tab, savedText string) {
	w.mu.Lock()
	if w.noteSourceActiveLocked(tab) {
		w.noteSource.savedText = savedText
		w.noteSource.dirty = w.noteSource.text != savedText
		if !w.noteSource.dirty && w.noteSource.st != nil && w.noteSource.st.Buffer != nil &&
			w.noteSource.st.Buffer.Version() == w.noteSource.codeVersion {
			w.noteSource.st.Buffer.MarkSaved()
		}
	}
	w.mu.Unlock()
}

func (w *Workspace) openNoteSourceFind(replace bool) bool {
	w.mu.RLock()
	st := w.noteSource.st
	w.mu.RUnlock()
	if st == nil {
		return false
	}
	opened := false
	if replace && !st.ReadOnly {
		opened = st.Run(codeed.FindReplace)
	} else {
		opened = st.Run(codeed.Find)
	}
	if opened {
		w.mu.Lock()
		if w.noteSource.st == st {
			w.noteSource.findOpen = true
		}
		w.mu.Unlock()
	}
	return opened
}

func (w *Workspace) persistNoteSourceMode(tab string, on bool) {
	if tab == "" || isDraftTabPath(tab) {
		return
	}
	files.UpdateNoteViewState(tab, func(nv *files.NoteViewState) {
		nv.SourceMode = on
	})
}

func (w *Workspace) syncActiveNoteSourceMode(tab string, sess *editor.Session) {
	if tab == "" || sess == nil || isDraftTabPath(tab) {
		w.noteSourceSyncedTab = tab
		return
	}
	if w.noteSourceSyncedTab == tab {
		return
	}
	w.noteSourceSyncedTab = tab
	if w.noteSourceActive(tab) {
		return
	}
	if files.GetNoteViewState(tab).SourceMode {
		w.openNoteSource(tab, sess, false)
	}
}

// Keep the only source buffer until its exact text has been saved.
func (w *Workspace) flushNoteSourceBeforeSwitch(tab string) (string, bool) {
	w.syncNoteSourceBuffer()
	if isDraftTabPath(tab) {
		created, err := w.materializeDraftTab(tab, false)
		if err != nil {
			w.setNotice(err.Error())
			return tab, false
		}
		if created != "" {
			tab = created
		}
	}
	if err := w.flushSingleSession(tab); err != nil {
		w.setNotice(err.Error())
		return tab, false
	}
	w.mu.Lock()
	delete(w.lastDiskMarkdown, filepath.Clean(tab))
	w.mu.Unlock()
	return tab, true
}

func (w *Workspace) toggleNoteSource(tab string, sess *editor.Session) {
	if w.noteSourceActive(tab) {
		savedTab, ok := w.flushNoteSourceBeforeSwitch(tab)
		if !ok {
			return
		}
		w.persistNoteSourceMode(savedTab, false)
		w.mu.Lock()
		w.noteSource = noteSourceView{}
		w.mu.Unlock()
		w.noteSourceSyncedTab = savedTab
		if sess != nil {
			sess.FocusBlock(0)
		}
		w.RequestRedraw()
		return
	}

	if !w.openNoteSource(tab, sess, true) {
		return
	}
	w.persistNoteSourceMode(tab, true)
	w.noteSourceSyncedTab = tab
	w.RequestRedraw()
}

func (w *Workspace) openNoteSource(tab string, sess *editor.Session, focus bool) bool {
	if sess == nil || tab == "" {
		return false
	}
	w.mu.RLock()
	prevSourceTab := w.noteSource.tab
	hasPrevSource := w.noteSource.st != nil && prevSourceTab != "" && prevSourceTab != tab
	lastDiskMD, hasLastDisk := w.lastDiskMarkdown[filepath.Clean(tab)]
	w.mu.RUnlock()

	if hasPrevSource {
		if _, ok := w.flushNoteSourceBeforeSwitch(prevSourceTab); !ok {
			return false
		}
	}

	text := sess.Markdown()
	savedText := text
	sessDirty := sess.Dirty()
	if !sessDirty {
		if diskText, _, err := w.readTabDiskNote(tab); err == nil {
			text = diskText
			savedText = diskText
		}
	} else {
		if hasLastDisk {
			savedText = lastDiskMD.diskText
		} else if diskText, _, err := w.readTabDiskNote(tab); err == nil {
			savedText = diskText
		} else {
			savedText = ""
		}
	}

	buf := codeed.NewBuffer(text)
	buf.SetLanguage(codeed.LanguageForText(filepath.Base(tab), text))
	st := &codeed.State{
		Buffer:   buf,
		Label:    filepath.Base(tab),
		ReadOnly: sess.IsCollabReadOnly(),
	}
	if focus {
		sess.ClearFocus()
	}
	w.mu.Lock()
	w.noteSource = noteSourceView{
		tab:          tab,
		st:           st,
		codeVersion:  buf.Version(),
		text:         text,
		savedText:    savedText,
		dirty:        sessDirty || text != savedText,
		docRev:       sess.DocRev(),
		focusPending: focus,
	}
	w.mu.Unlock()
	return true
}

func (w *Workspace) renderNoteSource(c *ui.Context, sess *editor.Session, findHost *TitlebarProps) {
	pal := theme.Ocean()
	w.mu.RLock()
	tab := w.noteSource.tab
	st := w.noteSource.st
	nsDocRev := w.noteSource.docRev
	nsText := w.noteSource.text
	nsSavedText := w.noteSource.savedText
	findOpen := w.noteSource.findOpen
	w.mu.RUnlock()
	if st == nil {
		return
	}

	if sess != nil && sess.DocRev() != nsDocRev {
		newText := sess.Markdown()
		sessDirty := sess.Dirty()
		if !sessDirty {
			if diskText, _, err := w.readTabDiskNote(tab); err == nil {
				newText = diskText
			}
		}
		if newText != nsText || st.Buffer.String() != newText {
			st.Buffer.Reset(newText)
			st.Buffer.SetLanguage(codeed.LanguageForText(filepath.Base(tab), newText))
		}
		savedText := newText
		if sessDirty {
			savedText = nsSavedText
		}
		w.mu.Lock()
		if w.noteSourceActiveLocked(tab) && w.noteSource.st == st {
			w.noteSource.codeVersion = st.Buffer.Version()
			w.noteSource.text = newText
			w.noteSource.savedText = savedText
			w.noteSource.dirty = sessDirty
			w.noteSource.recordedUndo = false
			w.noteSource.docRev = sess.DocRev()
		}
		w.mu.Unlock()
	}

	z := theme.Zoom()
	if z <= 0 {
		z = 1.0
	}
	st.ReadOnly = sess != nil && sess.IsCollabReadOnly()
	st.Font = ui.Font{Family: sourceCodeFont(), Size: 13 * z}
	st.LineHeight = 1.54
	st.SoftWrap = true
	st.Theme = sourceEditorTheme(pal)
	st.ContextMenu = w.pluginFileMenu
	find := sourceFindFrame{inCapsule: findHost != nil}
	st.Bindings = sourceFindBindings(st.Bindings)
	st.RenderFindBar = find.render

	right, bottom := w.noteSource.scrollbars.Prepare(c, st, findOpen && !find.inCapsule)
	w.noteSource.tabArrows.Prepare(c, st)
	c.Key("note-source:" + tab)
	outer := ui.Column(c).Fill().Background(pal.Paper).Padding(0, right, bottom, 0)
	bui.Probe(outer, "note-source")
	var ed ui.Element
	allowFallback := w.allowSurfaceShortcuts(c)
	outer.Children(func() {
		c.Key("note-source-editor-wrap:" + tab)
		edWrap := ui.Box(c).Fill()
		bui.Probe(edWrap, "note-source-editor")
		edWrap.Children(func() {
			bui.WithMenuScale(z, func() {
				bui.MenuThemed(c).Fill().Children(func() {
					c.Key("note-source-editor:" + tab)
					ed = codeed.View(c, st).Fill()
				})
			})
		})
		w.mu.Lock()
		shouldFocus := w.noteSourceActiveLocked(tab) && w.noteSource.st == st && w.noteSource.focusPending
		if shouldFocus {
			w.noteSource.focusPending = false
		}
		w.mu.Unlock()
		if shouldFocus && allowFallback {
			ed.Focus()
		}
	})
	find.attach(outer, findHost)
	if find.open != findOpen {
		w.mu.Lock()
		if w.noteSourceActiveLocked(tab) && w.noteSource.st == st {
			w.noteSource.findOpen = find.open
		}
		w.mu.Unlock()
		c.Invalidate()
	}
	handleCodeEditorFallbackShortcuts(c, ed, st, find.open, allowFallback)
	w.noteSource.scrollbars.Observe(c, outer, ed, st)
	w.noteSource.tabArrows.Observe(c, ed, st, find.bounds)

	w.mu.RLock()
	prevVer := w.noteSource.codeVersion
	stillActive := w.noteSourceActiveLocked(tab) && w.noteSource.st == st
	w.mu.RUnlock()
	if stillActive && st.Buffer.Version() != prevVer {
		snap := st.Buffer.Snapshot()
		if (snap.Len() > files.RichTextBytes || sourceHasLongLine(snap)) && w.canSwitchToLargeSource(tab, sess) {
			// Keep the source buffer, its undo history and all original line endings.
			surface := writtenNoteSurface(tab, "", sess.DiskFingerprint())
			surface.code = st
			if w.adoptLargeSource(tab, sess, surface) {
				return
			}
		}
		w.syncNoteSourceBuffer()
		w.flushOrScheduleDirtySessions()
	}
}
