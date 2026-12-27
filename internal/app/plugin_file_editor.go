package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"block/internal/plugins"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// Resolve a fresh target for each UI-thread invocation. The buffer, revision
// and selection distinguish a reopened file and a different worksheet.
type pluginFileTarget struct {
	path, note string
	st         *codeed.State
	surf       *TabSurface // nil for a note toggled to Markdown source
	grid       *csvSheet
}

func (s *TabSurface) pluginEditKind() string {
	switch {
	case s == nil || s.ShowsSource():
		return "source"
	case s.csv != nil:
		return "table"
	default:
		return "viewer"
	}
}

func (w *Workspace) pluginFileTarget() (pluginFileTarget, error) {
	path := w.ActiveNotePath()
	t := pluginFileTarget{path: path}
	if path == "" || w.activePluginStage() != nil || w.IsPageHistoryOpen() ||
		w.modals != nil && w.modals.IsSettingsOpen() || w.exportCtrl != nil && w.exportCtrl.IsOpen() {
		return t, errors.New("no active file editor")
	}
	if sup := w.Plugins(); sup != nil {
		t.note = sup.ActiveNoteRel()
	}
	if w.noteSourceActive(path) {
		t.st = w.noteSource.st
	} else if s := w.SurfaceFor(path); s != nil && !s.IsPluginViewer() {
		t.surf = s
		switch {
		case s.ShowsSource():
			t.st = s.ensureCodeState()
		case s.csv != nil && s.csv.edit == nil:
			g := s.csvSnapshot()
			if g == nil || g.tooLarge || g.badLine != 0 {
				return t, errors.New("table is not ready")
			}
			g.arrange()
			t.grid, t.st = g, s.code
		}
	}
	if t.st == nil || t.st.Buffer == nil {
		return t, errors.New("no active source or table selection")
	}
	return t, nil
}

func (t pluginFileTarget) token() string {
	key := sha256.New()
	fmt.Fprintf(key, "%q/%p/%d/", t.path, t.st.Buffer, t.st.Buffer.Version())
	if t.grid == nil {
		fmt.Fprintf(key, "text/%v", t.st.Selections())
	} else {
		g := t.grid
		rows, cols := g.selectedCells()
		fmt.Fprintf(key, "grid/%d/%v/%v/%v/%v/%v/%d", g.separator, g.header, g.sort, g.point(), rows, cols, t.surf.DiskFingerprint)
		if t.surf.book != nil {
			fmt.Fprintf(key, "/%q", t.surf.book.active)
		}
	}
	return fmt.Sprintf("%x", key.Sum(nil))
}

func (t pluginFileTarget) selection() (plugins.EditorSelection, error) {
	sel := plugins.EditorSelection{Note: t.note, Kind: t.surf.pluginEditKind(), Token: t.token(), HasFocus: t.st.Focused(), ReadOnly: t.st.ReadOnly}
	if g := t.grid; g != nil {
		sel.HasFocus = g.focused
		if r, c, ok := g.activeCell(); ok {
			sel.Row, sel.Column = r+1, c+1
		}
		rows, cols := g.selectedCells()
		if len(rows)*len(cols) > csvMaxFields {
			return sel, errors.New("selection too large")
		}
		if len(rows) == 1 && len(cols) == 1 {
			// editor.insert treats a single cell literally, including line breaks.
			sel.Text = g.displayValue(rows[0], cols[0])
		} else {
			sel.Text = g.selectionText(rows, cols)
		}
		if t.surf.book != nil {
			sel.Sheet = t.surf.book.active
		}
	} else {
		sel.Text = t.st.SelectedText()
	}
	if len(sel.Text) > 4<<20 {
		return plugins.EditorSelection{}, errors.New("selection exceeds 4 MiB")
	}
	return sel, nil
}

func (w *Workspace) pluginFileMenu(m *ui.Menu) {
	sup := w.Plugins()
	if sup == nil {
		return
	}
	items := sup.EditorMenuItems()
	if len(items) == 0 {
		return
	}
	m.Separator()
	for _, item := range items {
		if !m.Item(item.Title).Chosen() {
			continue
		}
		t, err := w.pluginFileTarget()
		if err != nil {
			w.setNotice(err.Error())
			return
		}
		sel, err := t.selection()
		if err != nil {
			w.setNotice(err.Error())
			return
		}
		sup.RunCommandAsync(item.PluginID, item.Command, plugins.CommandContext{
			Source: "editor_menu", File: t.path, Note: sel.Note, Selection: sel.Text, InsertSelection: sel.Token,
		})
		return
	}
}

// Use an explicit save so a command can report conflicts to its caller.
func (s *TabSurface) savePluginBuffer() error {
	b := s.code.Buffer
	if err := s.saveSource(); err != nil {
		b.Undo()
		s.codeVersion = b.Version()
		if s.book == nil && !s.Source.Lightweight {
			s.syncBufferToSource()
		}
		return fmt.Errorf("%w: %v", plugins.ErrNoteConflict, err)
	}
	s.codeVersion = b.Version()
	return nil
}

func (t pluginFileTarget) insert(h *pluginHostUI, id, mode, text, expected string) error {
	if expected == "" || expected != t.token() {
		return fmt.Errorf("source or table selection changed: %w", plugins.ErrNoteConflict)
	}
	if t.st.ReadOnly || t.surf != nil && t.surf.Source.ReadOnly {
		return errors.New("editor is read-only")
	}
	if strings.ContainsRune(text, 0) {
		return errors.New("cannot insert a NUL into a text document")
	}
	if t.grid != nil {
		return t.replaceCells(id, mode, text)
	}
	w := h.w
	if t.surf == nil {
		sess := w.SessionFor(t.path)
		if sess == nil || sess.IsCollabReadOnly() {
			return errors.New("note source is read-only")
		}
	} else {
		t.surf.cancelAndWaitAsyncSave()
	}
	st := t.st
	before := st.Selections()
	rev := st.Buffer.Version()
	if len(before) > 1 && len(text) > (4<<20)/len(before) {
		return errors.New("combined edit exceeds 4 MiB")
	}
	// Apply text literally, without clipboard indentation or line distribution.
	edits := make([]codeed.Edit, 0, len(before))
	for _, sel := range before {
		lo, hi := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		if mode == "insert" {
			lo = hi
		}
		edits = append(edits, codeed.Edit{Start: lo, End: hi, Text: text})
	}
	st.Buffer.Edit(edits...)
	if st.Buffer.Version() == rev {
		return nil
	}
	defer w.RequestRedraw()
	if s := t.surf; s != nil {
		s.pluginEditSource = id
		defer func() { s.pluginEditSource = "" }()
		if err := s.savePluginBuffer(); err != nil {
			st.SetSelections(before...)
			return err
		}
		s.RequestFocus()
		if s.IsHTML {
			s.BumpHTMLPreviewRev()
		}
		if s.IsSVG {
			s.reparseSVG()
		}
		return nil
	}
	w.syncNoteSourceBuffer()
	if isDraftTabPath(t.path) {
		return nil
	}
	h.mu.Lock()
	h.insertSource[filepath.Clean(t.path)] = id
	h.mu.Unlock()
	defer h.takeInsertSource(t.path)
	if err := w.flushSingleSessionNoRecovery(t.path, w.SessionFor(t.path).DocRev()); err != nil {
		st.Buffer.Undo()
		st.SetSelections(before...)
		w.syncNoteSourceBuffer()
		return fmt.Errorf("%w: %v", plugins.ErrNoteConflict, err)
	}
	return nil
}
