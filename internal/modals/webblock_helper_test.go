package modals

import (
	"os"
	"path/filepath"
	"testing"

	"block/internal/model"
	"block/internal/theme"
)

// stubHost is the smallest WorkspaceHost that satisfies the modal manager's
// calls in the web block dialog tests.
type stubHost struct {
	activeNotebook string
	notebooks      []string
	activeNote     string
	openedPath     string
	openedLine     int
	written        map[string]string
	redraws        int
}

func newStubHost(nb string) *stubHost {
	return &stubHost{
		activeNotebook: nb,
		notebooks:      []string{nb},
		written:        make(map[string]string),
	}
}

func (h *stubHost) ActiveNotebook() string { return h.activeNotebook }
func (h *stubHost) Notebooks() []string    { return h.notebooks }
func (h *stubHost) ActiveNotePath() string { return h.activeNote }
func (h *stubHost) ListNotebookFiles(string) ([]model.FileEntry, error) {
	return nil, nil
}
func (h *stubHost) SearchWorkspace(string, bool) ([]model.SearchHit, error) {
	return nil, nil
}
func (h *stubHost) ReadNote(p string) (string, error) {
	if s, ok := h.written[p]; ok {
		return s, nil
	}
	b, err := os.ReadFile(p)
	return string(b), err
}
func (h *stubHost) WriteNote(absPath string, content string) error {
	h.written[absPath] = content
	return os.WriteFile(absPath, []byte(content), 0o644)
}
func (h *stubHost) OpenNote(absPath string, lineHint int) error {
	h.openedPath = absPath
	h.openedLine = lineHint
	return nil
}
func (h *stubHost) FlushNoteForExternalWrite(string) error { return nil }
func (h *stubHost) NotifyExternalFileChanged(string)       {}
func (h *stubHost) OpenSettings(string)                    {}
func (h *stubHost) RequestRedraw()                         { h.redraws++ }

func setupManager(t *testing.T) (*Manager, *stubHost, *model.AppState) {
	t.Helper()
	theme.SetLanguage(model.LangZh)
	tmp := t.TempDir()
	nb := filepath.Join(tmp, "notebook")
	if err := os.MkdirAll(nb, 0o755); err != nil {
		t.Fatal(err)
	}
	host := newStubHost(nb)
	state := model.DefaultAppState(model.LangZh)
	state.Folder = nb
	state.Notebooks = []string{nb}

	m := NewManager(filepath.Join(tmp, "data"), host)
	m.GetState = func() model.AppState { return state }
	m.OnStateChanged = func(fn func(*model.AppState)) { fn(&state) }
	return m, host, &state
}
