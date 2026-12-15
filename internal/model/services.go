package model

// MarkdownCodec decouples the Block Editor and AI subsystems from the concrete
// parser/serializer package so subsystems can compile and test independently.
type MarkdownCodec interface {
	Parse(src string) *Doc
	Serialize(doc *Doc) string
	NormalizePaste(raw string) string
	ConvertHTMLPaste(htmlRaw, plainFallback string) (string, bool)
}

// WorkspaceHost exposes notebook, note, search, and history hooks
// to the Editor, AI Panel, and Modals without creating circular imports.
type WorkspaceHost interface {
	ActiveNotebook() string
	Notebooks() []string
	ActiveNotePath() string
	ListNotebookFiles(root string) ([]FileEntry, error)
	SearchWorkspace(query string, allNotebooks bool) ([]SearchHit, error)
	ReadNote(absPath string) (string, error)
	WriteNote(absPath string, content string) error
	OpenNote(absPath string, lineHint int) error
	FlushNoteForExternalWrite(path string)
	NotifyExternalFileChanged(path string)
	OpenSettings(tab string)
	RequestRedraw()
}
