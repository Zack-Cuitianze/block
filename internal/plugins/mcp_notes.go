package plugins

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/files"
)

const (
	mcpListNotesDefaultLimit   = 200
	mcpListNotesMaxLimit       = 1000
	mcpSearchNotesDefaultLimit = 50
	mcpSearchNotesMaxLimit     = 200
	mcpSearchMaxFileBytes      = 2 * 1024 * 1024 // 2 MiB
	mcpSearchMaxQueryBytes     = 1024
	mcpSearchPreviewMaxRunes   = 200
)

var (
	errMCPMissingExpectedRevision = errors.New("conflict: target note already exists; expected_revision is required to prevent blind overwrite")
	errMCPSearchLimitReached      = errors.New("mcp search limit reached")
)

func mcpNoteToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "list_notebooks",
			"description": "List all notebooks registered in Block with their id, name, absolute path, and active status.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           map[string]any{},
			},
		},
		{
			"name":        "list_notes",
			"description": "List Markdown notes in a registered Block notebook (default: active notebook), skipping .git, hidden entries, and ignored directories.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"notebook_root": map[string]any{
						"type":        "string",
						"description": "Optional registered notebook absolute path or notebook ID. Defaults to the active notebook.",
					},
					"prefix": map[string]any{
						"type":        "string",
						"description": "Optional relative slash-path prefix filter (e.g. \"Projects/\" or \"2026-\").",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of notes to return (default 200, max 1000).",
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Number of matching notes to skip for pagination (default 0).",
					},
				},
			},
		},
		{
			"name":        "search_notes",
			"description": "Search note paths and UTF-8 Markdown note contents in a registered Block notebook, returning matching lines and previews.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"required":             []string{"query"},
				"additionalProperties": false,
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "Non-empty search substring to match against note paths and lines.",
					},
					"notebook_root": map[string]any{
						"type":        "string",
						"description": "Optional registered notebook absolute path or notebook ID. Defaults to the active notebook.",
					},
					"case_sensitive": map[string]any{
						"type":        "boolean",
						"description": "Whether matching is case-sensitive (default false).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of matches to return (default 50, max 200).",
					},
				},
			},
		},
		{
			"name":        "read_note",
			"description": "Read a UTF-8 Markdown note from a registered Block notebook, returning its content and SHA-256 revision for optimistic concurrency.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"required":             []string{"path"},
				"additionalProperties": false,
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Notebook-relative path to a visible Markdown note (e.g. \"Inbox/todo.md\").",
					},
					"notebook_root": map[string]any{
						"type":        "string",
						"description": "Optional registered notebook absolute path or notebook ID. Defaults to the active notebook.",
					},
				},
			},
		},
		{
			"name":        "write_note",
			"description": "Create or safely update a Markdown note in a registered Block notebook. Updating an existing note strictly requires a matching expected_revision from read_note; omitting expected_revision is only allowed when creating a brand-new note.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"required":             []string{"path", "content"},
				"additionalProperties": false,
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Notebook-relative path to a visible Markdown note (e.g. \"Inbox/note.md\").",
					},
					"content": map[string]any{
						"type":        "string",
						"description": "Full UTF-8 Markdown content to write.",
					},
					"notebook_root": map[string]any{
						"type":        "string",
						"description": "Optional registered notebook absolute path or notebook ID. Defaults to the active notebook.",
					},
					"expected_revision": map[string]any{
						"type":        "string",
						"description": "Required when updating an existing note: must match the SHA-256 revision returned by read_note. Omit only when creating a new note.",
					},
				},
			},
		},
		{
			"name":        "open_note",
			"description": "Open an existing Markdown note from a registered Block notebook in the Block editor.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"required":             []string{"path"},
				"additionalProperties": false,
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Notebook-relative path to an existing visible Markdown note.",
					},
					"notebook_root": map[string]any{
						"type":        "string",
						"description": "Optional registered notebook absolute path or notebook ID. Defaults to the active notebook.",
					},
				},
			},
		},
	}
}

func (s *Supervisor) resolveMCPNotebookRoot(requested string) (string, error) {
	if s == nil {
		return "", errors.New("plugin supervisor is unavailable")
	}
	req := strings.TrimSpace(requested)
	if req == "" {
		active := strings.TrimSpace(s.NotebookRoot())
		if active == "" {
			return "", errors.New("no active notebook folder")
		}
		req = active
	}
	infos := s.NotebookInfos()
	for _, info := range infos {
		if info.ID == req {
			return info.Path, nil
		}
	}
	for _, allowed := range s.Notebooks() {
		allowedAbs, err := filepath.Abs(allowed)
		if err != nil {
			allowedAbs = filepath.Clean(allowed)
		}
		if files.DeterministicFallbackNotebookID(allowedAbs) == req {
			return allowedAbs, nil
		}
	}
	reqAbs, err := filepath.Abs(req)
	if err != nil {
		reqAbs = filepath.Clean(req)
	}
	reqCanon := reqAbs
	if resolved, err := filepath.EvalSymlinks(reqAbs); err == nil && resolved != "" {
		reqCanon = filepath.Clean(resolved)
	}
	for _, allowed := range s.Notebooks() {
		allowedAbs, err := filepath.Abs(allowed)
		if err != nil {
			allowedAbs = filepath.Clean(allowed)
		}
		if allowedAbs == reqAbs {
			return allowedAbs, nil
		}
		allowedCanon := allowedAbs
		if resolved, err := filepath.EvalSymlinks(allowedAbs); err == nil && resolved != "" {
			allowedCanon = filepath.Clean(resolved)
		}
		if allowedCanon == reqCanon {
			return allowedAbs, nil
		}
	}
	return "", fmt.Errorf("notebook root %q is not registered in host", requested)
}

func (s *Supervisor) resolveMCPNotePath(requestedRoot, rel string) (string, string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", "", errors.New("note path is empty")
	}
	if strings.ContainsAny(rel, "\\:\x00\r\n") || strings.HasPrefix(rel, "/") {
		return "", "", fmt.Errorf("unsafe note path %q", rel)
	}
	rootAbs, err := s.resolveMCPNotebookRoot(requestedRoot)
	if err != nil {
		return "", "", err
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if !filepath.IsLocal(cleaned) || strings.Contains(cleaned, ":") || !files.IsMarkdown(cleaned) {
		return "", "", fmt.Errorf("path %q escapes notebook root or is not a Markdown note", rel)
	}
	for part := range strings.SplitSeq(cleaned, string(filepath.Separator)) {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return "", "", errors.New("notes must be visible Markdown files inside the notebook")
		}
	}
	return rootAbs, cleaned, nil
}

func (s *Supervisor) openValidatedNoteInEditor(requestedRoot, rel string) (string, string, error) {
	rootPath, cleanRel, err := s.resolveMCPNotePath(requestedRoot, rel)
	if err != nil {
		return "", "", err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	if err := checkPluginParents(root, cleanRel); err != nil {
		return "", "", err
	}
	info, err := root.Lstat(cleanRel)
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() {
		return "", "", errors.New("target note must be a regular file")
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		return "", "", err
	}
	content, err := readPluginFile(root, cleanRel, maxPluginNote)
	if err != nil {
		return "", "", err
	}
	if !utf8.Valid(content) {
		return "", "", errors.New("note file is not valid UTF-8")
	}
	relSlash := filepath.ToSlash(cleanRel)
	absPath := filepath.Join(rootPath, cleanRel)
	switch {
	case s.cfg.OpenNote != nil:
		if err := s.cfg.OpenNote(absPath); err != nil {
			return "", "", err
		}
	case s.cfg.UI != nil:
		if err := s.cfg.UI.OpenNote(rootPath, relSlash, rootInfo, content, nil); err != nil {
			return "", "", err
		}
	default:
		return "", "", errors.New("host editor open is unavailable")
	}
	return rootPath, relSlash, nil
}

func (s *Supervisor) toolListNotebooks(rawArgs json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		var args struct{}
		if err := decodeStrictCryptoParams(rawArgs, &args); err != nil {
			return fmt.Sprintf("invalid arguments: %v", err), true
		}
	}
	activeRaw := strings.TrimSpace(s.NotebookRoot())
	activeAbs := ""
	if activeRaw != "" {
		if abs, err := filepath.Abs(activeRaw); err == nil {
			activeAbs = abs
		} else {
			activeAbs = filepath.Clean(activeRaw)
		}
	}
	infos := s.NotebookInfos()
	infoByPath := make(map[string]NotebookInfo, len(infos))
	for _, nb := range infos {
		p := nb.Path
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		infoByPath[p] = nb
	}
	type item struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Path   string `json:"path"`
		Active bool   `json:"active"`
	}
	nbs := s.Notebooks()
	out := make([]item, 0, len(nbs))
	for _, rawPath := range nbs {
		p := rawPath
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		id := ""
		if nb, ok := infoByPath[p]; ok && files.IsSafeNotebookID(nb.ID) {
			id = nb.ID
		} else {
			id = files.DeterministicFallbackNotebookID(p)
		}
		out = append(out, item{
			ID:     id,
			Name:   filepath.Base(p),
			Path:   p,
			Active: activeAbs != "" && p == activeAbs,
		})
	}
	return marshalPrettyJSON(map[string]any{
		"active_notebook": activeAbs,
		"count":           len(out),
		"notebooks":       out,
	}), false
}

func normalizeMCPPrefix(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if strings.ContainsAny(p, "\\:\x00\r\n") {
		return "", fmt.Errorf("invalid prefix %q", raw)
	}
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", nil
	}
	for seg := range strings.SplitSeq(strings.TrimSuffix(p, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("invalid prefix %q", raw)
		}
	}
	return p, nil
}

func shouldSkipMCPDir(name string, ignored map[string]struct{}) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	if ignored != nil {
		if _, ok := ignored[name]; ok {
			return true
		}
	}
	return false
}

func (s *Supervisor) toolListNotes(rawArgs json.RawMessage) (string, bool) {
	var args struct {
		NotebookRoot string `json:"notebook_root"`
		Prefix       string `json:"prefix"`
		Limit        int    `json:"limit"`
		Offset       int    `json:"offset"`
	}
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		if err := decodeStrictCryptoParams(rawArgs, &args); err != nil {
			return fmt.Sprintf("invalid arguments: %v", err), true
		}
	}
	if args.Limit < 0 {
		return "limit must not be negative", true
	}
	if args.Offset < 0 {
		return "offset must not be negative", true
	}
	limit := args.Limit
	if limit == 0 {
		limit = mcpListNotesDefaultLimit
	}
	if limit > mcpListNotesMaxLimit {
		limit = mcpListNotesMaxLimit
	}
	prefix, err := normalizeMCPPrefix(args.Prefix)
	if err != nil {
		return err.Error(), true
	}
	nbRoot, err := s.resolveMCPNotebookRoot(args.NotebookRoot)
	if err != nil {
		return err.Error(), true
	}
	root, err := os.OpenRoot(nbRoot)
	if err != nil {
		return fmt.Sprintf("open notebook root failed: %v", err), true
	}
	defer root.Close()

	ignored := s.IgnoredDirs()
	all := make([]NoteMeta, 0, 64)
	err = fs.WalkDir(root.FS(), ".", func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == "." {
			return nil
		}
		if entry.IsDir() {
			if shouldSkipMCPDir(entry.Name(), ignored) {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") || !entry.Type().IsRegular() || !files.IsMarkdown(entry.Name()) {
			return nil
		}
		relSlash := filepath.ToSlash(p)
		if prefix != "" && !strings.HasPrefix(relSlash, prefix) {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		all = append(all, NoteMeta{
			Path:    relSlash,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC().Format(time.RFC3339),
		})
		return nil
	})
	if err != nil {
		return fmt.Sprintf("list notes failed: %v", err), true
	}
	slices.SortFunc(all, func(a, b NoteMeta) int {
		return strings.Compare(a.Path, b.Path)
	})
	total := len(all)
	start := min(args.Offset, total)
	end := min(start+limit, total)
	page := all[start:end]
	return marshalPrettyJSON(map[string]any{
		"notebook_root": nbRoot,
		"total":         total,
		"offset":        args.Offset,
		"limit":         limit,
		"truncated":     end < total,
		"notes":         page,
	}), false
}

func makeSearchPreview(line, needle string, caseSensitive bool) string {
	cleaned := strings.TrimRight(line, "\r\n")
	if utf8.RuneCountInString(cleaned) <= mcpSearchPreviewMaxRunes {
		return cleaned
	}
	idx := -1
	if caseSensitive {
		idx = strings.Index(cleaned, needle)
	} else {
		idx = strings.Index(strings.ToLower(cleaned), strings.ToLower(needle))
	}
	if idx < 0 {
		return truncateRunes(cleaned, mcpSearchPreviewMaxRunes)
	}
	runes := []rune(cleaned)
	matchRune := utf8.RuneCountInString(cleaned[:idx])
	start := max(0, matchRune-mcpSearchPreviewMaxRunes/3)
	end := min(len(runes), start+mcpSearchPreviewMaxRunes)
	if end-start < mcpSearchPreviewMaxRunes && start > 0 {
		start = max(0, end-mcpSearchPreviewMaxRunes)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

func (s *Supervisor) toolSearchNotes(rawArgs json.RawMessage) (string, bool) {
	var args struct {
		Query         string `json:"query"`
		NotebookRoot  string `json:"notebook_root"`
		CaseSensitive bool   `json:"case_sensitive"`
		Limit         int    `json:"limit"`
	}
	if err := decodeStrictCryptoParams(rawArgs, &args); err != nil {
		return fmt.Sprintf("invalid arguments: %v", err), true
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return "query is required", true
	}
	if len(query) > mcpSearchMaxQueryBytes {
		return fmt.Sprintf("query exceeds maximum length (%d bytes)", mcpSearchMaxQueryBytes), true
	}
	if args.Limit < 0 {
		return "limit must not be negative", true
	}
	limit := args.Limit
	if limit == 0 {
		limit = mcpSearchNotesDefaultLimit
	}
	if limit > mcpSearchNotesMaxLimit {
		limit = mcpSearchNotesMaxLimit
	}
	nbRoot, err := s.resolveMCPNotebookRoot(args.NotebookRoot)
	if err != nil {
		return err.Error(), true
	}
	root, err := os.OpenRoot(nbRoot)
	if err != nil {
		return fmt.Sprintf("open notebook root failed: %v", err), true
	}
	defer root.Close()

	needle := query
	if !args.CaseSensitive {
		needle = strings.ToLower(query)
	}
	matchText := func(text string) bool {
		if args.CaseSensitive {
			return strings.Contains(text, needle)
		}
		return strings.Contains(strings.ToLower(text), needle)
	}

	type searchMatch struct {
		Path    string `json:"path"`
		Line    int    `json:"line"`
		Preview string `json:"preview"`
	}
	matches := make([]searchMatch, 0, min(limit, 32))
	truncated := false
	ignored := s.IgnoredDirs()

	walkErr := fs.WalkDir(root.FS(), ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == "." {
			return nil
		}
		if entry.IsDir() {
			if shouldSkipMCPDir(entry.Name(), ignored) {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") || !entry.Type().IsRegular() || !files.IsMarkdown(entry.Name()) {
			return nil
		}
		relSlash := filepath.ToSlash(p)
		if matchText(relSlash) {
			if len(matches) >= limit {
				truncated = true
				return errMCPSearchLimitReached
			}
			matches = append(matches, searchMatch{
				Path:    relSlash,
				Line:    0,
				Preview: relSlash,
			})
		}
		info, infoErr := entry.Info()
		if infoErr != nil || info.Size() > mcpSearchMaxFileBytes {
			return nil
		}
		data, readErr := readPluginFile(root, filepath.FromSlash(relSlash), mcpSearchMaxFileBytes)
		if readErr != nil || len(data) == 0 {
			return nil
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return nil
		}
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 0, 64*1024), mcpSearchMaxFileBytes+1)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if matchText(line) {
				if len(matches) >= limit {
					truncated = true
					return errMCPSearchLimitReached
				}
				matches = append(matches, searchMatch{
					Path:    relSlash,
					Line:    lineNo,
					Preview: makeSearchPreview(line, query, args.CaseSensitive),
				})
			}
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errMCPSearchLimitReached) {
		return fmt.Sprintf("search notes failed: %v", walkErr), true
	}
	return marshalPrettyJSON(map[string]any{
		"notebook_root": nbRoot,
		"query":         query,
		"count":         len(matches),
		"truncated":     truncated,
		"matches":       matches,
	}), false
}

func (s *Supervisor) toolReadNote(rawArgs json.RawMessage) (string, bool) {
	var args struct {
		Path         string `json:"path"`
		NotebookRoot string `json:"notebook_root"`
	}
	if err := decodeStrictCryptoParams(rawArgs, &args); err != nil {
		return fmt.Sprintf("invalid arguments: %v", err), true
	}
	rootPath, cleanRel, err := s.resolveMCPNotePath(args.NotebookRoot, args.Path)
	if err != nil {
		return err.Error(), true
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return fmt.Sprintf("open notebook root failed: %v", err), true
	}
	defer root.Close()
	if err := checkPluginParents(root, cleanRel); err != nil {
		return err.Error(), true
	}
	b, err := readPluginFile(root, cleanRel, maxPluginNote)
	if err != nil {
		return err.Error(), true
	}
	if !utf8.Valid(b) {
		return "note file is not valid UTF-8", true
	}
	return marshalPrettyJSON(map[string]any{
		"notebook_root": rootPath,
		"path":          filepath.ToSlash(cleanRel),
		"content":       string(b),
		"revision":      noteRevision(b),
	}), false
}

func (s *Supervisor) toolWriteNote(rawArgs json.RawMessage) (string, bool) {
	var args struct {
		Path             string  `json:"path"`
		Content          *string `json:"content"`
		NotebookRoot     string  `json:"notebook_root"`
		ExpectedRevision *string `json:"expected_revision"`
	}
	if err := decodeStrictCryptoParams(rawArgs, &args); err != nil {
		return fmt.Sprintf("invalid arguments: %v", err), true
	}
	if args.Content == nil {
		return "content is required", true
	}
	content := *args.Content
	if !utf8.ValidString(content) {
		return "note content must be valid UTF-8", true
	}
	if len(content) > maxPluginNote {
		return fmt.Sprintf("note exceeds maximum size (%d bytes)", maxPluginNote), true
	}

	rootPath, cleanRel, err := s.resolveMCPNotePath(args.NotebookRoot, args.Path)
	if err != nil {
		return err.Error(), true
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return fmt.Sprintf("open notebook root failed: %v", err), true
	}
	defer root.Close()
	if err := checkPluginParents(root, cleanRel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err.Error(), true
	}

	hasExpected := args.ExpectedRevision != nil && strings.TrimSpace(*args.ExpectedRevision) != ""
	expectedRev := ""
	if hasExpected {
		expectedRev = strings.ToLower(strings.TrimSpace(*args.ExpectedRevision))
	}

	absPath := filepath.Join(rootPath, cleanRel)
	created := false
	write := func() (bool, error) {
		if _, err := s.resolveMCPNotebookRoot(rootPath); err != nil {
			return false, err
		}
		prior, readErr := readPluginFile(root, cleanRel, maxPluginNote)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return false, readErr
		}
		exists := readErr == nil
		if exists {
			if !utf8.Valid(prior) {
				return false, errors.New("note file is not valid UTF-8")
			}
			// Hard safety invariant: existing notes MUST provide a matching expected_revision.
			if !hasExpected {
				return false, errMCPMissingExpectedRevision
			}
			if noteRevision(prior) != expectedRev {
				return false, ErrNoteConflict
			}
			created = false
			expCopy := expectedRev
			return writePluginNote(root, cleanRel, content, &expCopy)
		}
		// Target does not exist yet: reject a stale non-empty expected_revision;
		// otherwise pass empty expected revision so concurrent creation is atomically rejected.
		if hasExpected {
			return false, ErrNoteConflict
		}
		created = true
		emptyExp := ""
		return writePluginNote(root, cleanRel, content, &emptyExp)
	}

	var changed bool
	if s.cfg.ApplyNoteWrite != nil {
		changed, err = s.cfg.ApplyNoteWrite(absPath, content, write)
	} else {
		s.mcpNoteMu.Lock()
		changed, err = write()
		s.mcpNoteMu.Unlock()
	}
	if err != nil {
		return err.Error(), true
	}
	if changed {
		s.NotifyNoteSaved(absPath)
	}
	return marshalPrettyJSON(map[string]any{
		"ok":            true,
		"notebook_root": rootPath,
		"path":          filepath.ToSlash(cleanRel),
		"created":       created,
		"changed":       changed,
		"revision":      noteRevision([]byte(content)),
	}), false
}

func (s *Supervisor) toolOpenNote(rawArgs json.RawMessage) (string, bool) {
	var args struct {
		Path         string `json:"path"`
		NotebookRoot string `json:"notebook_root"`
	}
	if err := decodeStrictCryptoParams(rawArgs, &args); err != nil {
		return fmt.Sprintf("invalid arguments: %v", err), true
	}
	rootPath, relSlash, err := s.openValidatedNoteInEditor(args.NotebookRoot, args.Path)
	if err != nil {
		return err.Error(), true
	}
	return marshalPrettyJSON(map[string]any{
		"ok":            true,
		"notebook_root": rootPath,
		"path":          relSlash,
	}), false
}
