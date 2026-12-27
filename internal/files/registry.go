package files

import (
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// FileFormatSource identifies whether a registered format comes from Block's
// built-in capabilities or from an installed plugin.
type FileFormatSource string

const (
	FormatSourceBuiltin FileFormatSource = "builtin"
	FormatSourcePlugin  FileFormatSource = "plugin"
)

// FileCategory groups registered file formats by high-level semantic role.
type FileCategory string

const (
	CategoryNote     FileCategory = "note"
	CategoryDocument FileCategory = "document"
	CategoryMedia    FileCategory = "media"
	CategoryCode     FileCategory = "code"
	CategoryCustom   FileCategory = "custom"
)

// RendererKind identifies how Block opens and renders a matched file format.
type RendererKind string

const (
	RendererMarkdown     RendererKind = "markdown"
	RendererPDF          RendererKind = "pdf"
	RendererOffice       RendererKind = "office"
	RendererWorkbook     RendererKind = "workbook"
	RendererImage        RendererKind = "image"
	RendererSVG          RendererKind = "svg"
	RendererHTML         RendererKind = "html"
	RendererVideo        RendererKind = "video"
	RendererAudio        RendererKind = "audio"
	RendererSource       RendererKind = "source"
	RendererPluginViewer RendererKind = "plugin_viewer"
)

// OSAssocRole maps to CFBundleTypeRole ("Editor" or "Viewer").
type OSAssocRole string

const (
	OSRoleEditor OSAssocRole = "Editor"
	OSRoleViewer OSAssocRole = "Viewer"
)

// OSHandlerRank maps to macOS LSHandlerRank ("Owner", "Default", or "Alternate").
type OSHandlerRank string

const (
	OSRankOwner     OSHandlerRank = "Owner"
	OSRankDefault   OSHandlerRank = "Default"
	OSRankAlternate OSHandlerRank = "Alternate"
)

// FileFormatSpec is the single source of truth describing one file format
// supported by Block or a plugin, driving classification, drag-and-drop,
// sidebar icon fallback, and OS "Open With" registration.
type FileFormatSpec struct {
	ID             string           `json:"id"`
	Name           string           `json:"name,omitempty"`
	Source         FileFormatSource `json:"source"`
	PluginID       string           `json:"plugin_id,omitempty"`
	ViewerID       string           `json:"viewer_id,omitempty"`
	Extensions     []string         `json:"extensions,omitempty"`
	Filenames      []string         `json:"filenames,omitempty"`
	MIMETypes      []string         `json:"mime_types,omitempty"`
	Category       FileCategory     `json:"category"`
	RendererKind   RendererKind     `json:"renderer_kind"`
	TableSeparator string           `json:"table_separator,omitempty"`
	OSAssoc        bool             `json:"os_assoc"`
	OSRole         OSAssocRole      `json:"os_role,omitempty"`
	OSHandlerRank  OSHandlerRank    `json:"os_handler_rank,omitempty"`
	OSUTIs         []string         `json:"os_utis,omitempty"`
	DefaultIcon    string           `json:"default_icon,omitempty"`
	Editable       bool             `json:"editable"`
	Priority       int              `json:"priority"`
}

// FormatIconResolver resolves a built-in icon identifier for a file path given
// its matched FileFormatSpec. Returning ("", false) falls back to spec.DefaultIcon
// and then static icon tables.
type FormatIconResolver func(path string, spec FileFormatSpec) (string, bool)

// FileTypeRegistry maintains a thread-safe catalog of all built-in and
// plugin-provided file formats.
type FileTypeRegistry struct {
	mu           sync.RWMutex
	specs        map[string]FileFormatSpec
	byExt        map[string][]string // bare lowercase ext -> sorted spec IDs
	byFilename   map[string][]string // lowercase exact filename -> sorted spec IDs
	iconResolver FormatIconResolver
}

// NewFileTypeRegistry returns an empty FileTypeRegistry.
func NewFileTypeRegistry() *FileTypeRegistry {
	return &FileTypeRegistry{
		specs:      make(map[string]FileFormatSpec),
		byExt:      make(map[string][]string),
		byFilename: make(map[string][]string),
	}
}

var defaultFileTypeRegistry = newBuiltinFileTypeRegistry()

// DefaultFileTypeRegistry returns the process-wide file type registry seeded
// with all built-in formats.
func DefaultFileTypeRegistry() *FileTypeRegistry {
	return defaultFileTypeRegistry
}

func newBuiltinFileTypeRegistry() *FileTypeRegistry {
	r := NewFileTypeRegistry()
	registerBuiltinFormats(r)
	return r
}

func registerBuiltinFormats(r *FileTypeRegistry) {
	mdExts := mapKeysSorted(markdownExtensions)
	imgExts := mapKeysSorted(rasterImageExts)
	vidExts := mapKeysSorted(videoExts)
	audExts := mapKeysSorted(audioExts)

	codeExts := make([]string, 0, len(knownTextExts))
	for ext := range knownTextExts {
		if markdownExtensions[ext] || ext == "svg" || ext == "html" || ext == "htm" || ext == "xhtml" || ext == "txt" || ext == "text" {
			continue
		}
		codeExts = append(codeExts, ext)
	}
	sort.Strings(codeExts)

	builtins := []FileFormatSpec{
		{
			ID:            "builtin.markdown",
			Name:          "Markdown Document",
			Source:        FormatSourceBuiltin,
			Extensions:    mdExts,
			MIMETypes:     []string{"text/markdown", "text/x-markdown"},
			Category:      CategoryNote,
			RendererKind:  RendererMarkdown,
			OSAssoc:       true,
			OSRole:        OSRoleEditor,
			OSHandlerRank: OSRankOwner,
			OSUTIs:        []string{"net.daringfireball.markdown", "public.markdown"},
			DefaultIcon:   "note",
			Editable:      true,
			Priority:      100,
		},
		{
			ID: "builtin.doc", Name: "Word 97–2003 Document", Source: FormatSourceBuiltin,
			Extensions: []string{"doc"}, MIMETypes: []string{"application/msword"},
			Category: CategoryDocument, RendererKind: RendererOffice, Priority: -1001,
		},
		{
			ID: "builtin.ppt", Name: "PowerPoint 97–2003 Presentation", Source: FormatSourceBuiltin,
			Extensions: []string{"ppt"}, MIMETypes: []string{"application/vnd.ms-powerpoint"},
			Category: CategoryDocument, RendererKind: RendererOffice, Priority: -1001,
		},
		{
			ID: "builtin.docx", Name: "Word Document", Source: FormatSourceBuiltin,
			Extensions: []string{"docx"},
			MIMETypes:  []string{"application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
			Category:   CategoryDocument, RendererKind: RendererOffice, Editable: true, Priority: -1001,
		},
		{
			ID: "builtin.pptx", Name: "PowerPoint Presentation", Source: FormatSourceBuiltin,
			Extensions: []string{"pptx"},
			MIMETypes:  []string{"application/vnd.openxmlformats-officedocument.presentationml.presentation"},
			Category:   CategoryDocument, RendererKind: RendererOffice, Editable: true, Priority: -1001,
		},
		{
			ID:           "builtin.xls",
			Name:         "Excel 97–2003 Workbook",
			Source:       FormatSourceBuiltin,
			Extensions:   []string{"xls"},
			MIMETypes:    []string{"application/vnd.ms-excel"},
			Category:     CategoryDocument,
			RendererKind: RendererWorkbook,
			Priority:     -1001,
		},
		{
			ID:           "builtin.xlsx",
			Name:         "Excel Workbook",
			Source:       FormatSourceBuiltin,
			Extensions:   []string{"xlsx"},
			MIMETypes:    []string{"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
			Category:     CategoryDocument,
			RendererKind: RendererWorkbook,
			Editable:     true,
			// Keep existing file-viewer plugins in charge when installed.
			Priority: -1001,
		},
		{
			ID:            "builtin.pdf",
			Name:          "PDF Document",
			Source:        FormatSourceBuiltin,
			Extensions:    []string{"pdf"},
			MIMETypes:     []string{"application/pdf"},
			Category:      CategoryDocument,
			RendererKind:  RendererPDF,
			OSAssoc:       true,
			OSRole:        OSRoleViewer,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"com.adobe.pdf"},
			DefaultIcon:   "file-pdf",
			Editable:      false,
			Priority:      100,
		},
		{
			ID:            "builtin.image",
			Name:          "Image Document",
			Source:        FormatSourceBuiltin,
			Extensions:    imgExts,
			MIMETypes:     []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon", "image/vnd.microsoft.icon", "image/avif", "image/apng"},
			Category:      CategoryMedia,
			RendererKind:  RendererImage,
			OSAssoc:       true,
			OSRole:        OSRoleViewer,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"public.png", "public.jpeg", "com.compuserve.gif", "org.webmproject.webp", "com.microsoft.bmp", "com.microsoft.ico", "public.avif"},
			DefaultIcon:   "image",
			Editable:      false,
			Priority:      100,
		},
		{
			ID:            "builtin.svg",
			Name:          "SVG Image",
			Source:        FormatSourceBuiltin,
			Extensions:    []string{"svg"},
			MIMETypes:     []string{"image/svg+xml"},
			Category:      CategoryMedia,
			RendererKind:  RendererSVG,
			OSAssoc:       true,
			OSRole:        OSRoleEditor,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"public.svg-image"},
			DefaultIcon:   "file-svg",
			Editable:      true,
			Priority:      100,
		},
		{
			ID:            "builtin.html",
			Name:          "HTML Document",
			Source:        FormatSourceBuiltin,
			Extensions:    []string{"html", "htm", "xhtml"},
			MIMETypes:     []string{"text/html", "application/xhtml+xml"},
			Category:      CategoryCode,
			RendererKind:  RendererHTML,
			OSAssoc:       true,
			OSRole:        OSRoleEditor,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"public.html", "public.xhtml"},
			DefaultIcon:   "lang-html",
			Editable:      true,
			Priority:      100,
		},
		{
			ID:            "builtin.video",
			Name:          "Video Document",
			Source:        FormatSourceBuiltin,
			Extensions:    vidExts,
			MIMETypes:     []string{"video/mp4", "video/x-m4v", "video/quicktime", "video/webm", "video/x-matroska", "video/ogg", "video/x-msvideo", "video/mpeg", "video/3gpp", "video/3gpp2", "video/mp2t", "video/x-dv"},
			Category:      CategoryMedia,
			RendererKind:  RendererVideo,
			OSAssoc:       true,
			OSRole:        OSRoleViewer,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"public.mpeg-4", "com.apple.m4v-video", "com.apple.quicktime-movie", "org.webmproject.webm", "org.matroska.mkv", "org.xiph.ogv", "public.avi", "public.mpeg", "public.mpeg-2-video", "public.3gpp", "public.3gpp2", "public.avchd-mpeg-2-transport-stream", "public.dv-movie"},
			DefaultIcon:   "video",
			Editable:      false,
			Priority:      100,
		},
		{
			ID:            "builtin.audio",
			Name:          "Audio Document",
			Source:        FormatSourceBuiltin,
			Extensions:    audExts,
			MIMETypes:     []string{"audio/mpeg", "audio/mp4", "audio/x-m4a", "audio/wav", "audio/x-wav", "audio/ogg", "audio/flac", "audio/aac", "audio/opus"},
			Category:      CategoryMedia,
			RendererKind:  RendererAudio,
			OSAssoc:       true,
			OSRole:        OSRoleViewer,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"public.mp3", "public.mpeg-4-audio", "com.microsoft.waveform-audio", "org.xiph.ogg-audio", "org.xiph.flac", "public.aac-audio"},
			DefaultIcon:   "file-audio",
			Editable:      false,
			Priority:      100,
		},
		{
			ID:            "builtin.plaintext",
			Name:          "Plain Text Document",
			Source:        FormatSourceBuiltin,
			Extensions:    []string{"txt", "text"},
			MIMETypes:     []string{"text/plain"},
			Category:      CategoryDocument,
			RendererKind:  RendererSource,
			OSAssoc:       true,
			OSRole:        OSRoleEditor,
			OSHandlerRank: OSRankAlternate,
			OSUTIs:        []string{"public.plain-text"},
			DefaultIcon:   "lang-plain",
			Editable:      true,
			Priority:      90,
		},
		{
			ID:            "builtin.code",
			Name:          "Block Code and Config Document",
			Source:        FormatSourceBuiltin,
			Extensions:    codeExts,
			Category:      CategoryCode,
			RendererKind:  RendererSource,
			OSAssoc:       true,
			OSRole:        OSRoleEditor,
			OSHandlerRank: OSRankAlternate,
			Editable:      true,
			Priority:      80,
		},
	}

	for _, spec := range builtins {
		_ = r.RegisterFormat(spec)
	}
}

func mapKeysSorted(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, ok := range m {
		if ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func normalizeBareExt(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, ".")
	if s == "" || strings.ContainsAny(s, "/\\ \t\r\n") {
		return ""
	}
	return s
}

func normalizeStringSlice(items []string, transform func(string) string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := transform(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func cloneFileFormatSpec(s FileFormatSpec) FileFormatSpec {
	out := s
	if len(s.Extensions) > 0 {
		out.Extensions = append([]string(nil), s.Extensions...)
	}
	if len(s.Filenames) > 0 {
		out.Filenames = append([]string(nil), s.Filenames...)
	}
	if len(s.MIMETypes) > 0 {
		out.MIMETypes = append([]string(nil), s.MIMETypes...)
	}
	if len(s.OSUTIs) > 0 {
		out.OSUTIs = append([]string(nil), s.OSUTIs...)
	}
	return out
}

func normalizeFileFormatSpec(spec FileFormatSpec) (FileFormatSpec, error) {
	spec.ID = strings.TrimSpace(spec.ID)
	if spec.ID == "" {
		return FileFormatSpec{}, errors.New("file format spec ID is required")
	}
	spec.Name = strings.TrimSpace(spec.Name)
	spec.PluginID = strings.TrimSpace(spec.PluginID)
	spec.ViewerID = strings.TrimSpace(spec.ViewerID)
	spec.DefaultIcon = strings.TrimSpace(spec.DefaultIcon)
	if spec.Source == "" {
		if spec.PluginID != "" {
			spec.Source = FormatSourcePlugin
		} else {
			spec.Source = FormatSourceBuiltin
		}
	}
	if spec.Category == "" {
		spec.Category = CategoryCustom
	}
	if spec.RendererKind == "" {
		if spec.Source == FormatSourcePlugin {
			spec.RendererKind = RendererPluginViewer
		} else {
			spec.RendererKind = RendererSource
		}
	}
	if spec.OSRole == "" {
		if spec.Editable {
			spec.OSRole = OSRoleEditor
		} else {
			spec.OSRole = OSRoleViewer
		}
	}
	if spec.OSHandlerRank == "" {
		spec.OSHandlerRank = OSRankAlternate
	}
	spec.Extensions = normalizeStringSlice(spec.Extensions, normalizeBareExt)
	spec.Filenames = normalizeStringSlice(spec.Filenames, func(raw string) string {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" || strings.ContainsAny(s, "/\\\r\n") {
			return ""
		}
		return s
	})
	spec.MIMETypes = normalizeStringSlice(spec.MIMETypes, func(raw string) string {
		s := strings.ToLower(strings.TrimSpace(raw))
		if idx := strings.IndexByte(s, ';'); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		return s
	})
	spec.OSUTIs = normalizeStringSlice(spec.OSUTIs, func(raw string) string {
		return strings.TrimSpace(raw)
	})
	if len(spec.Extensions) == 0 && len(spec.Filenames) == 0 {
		return FileFormatSpec{}, errors.New("file format spec must declare at least one extension or filename")
	}
	return spec, nil
}

func (r *FileTypeRegistry) compareIDsLocked(aID, bID string) bool {
	a := r.specs[aID]
	b := r.specs[bID]
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if a.Source != b.Source {
		return a.Source == FormatSourceBuiltin
	}
	return a.ID < b.ID
}

func (r *FileTypeRegistry) rebuildIndexesLocked() {
	byExt := make(map[string][]string)
	byFilename := make(map[string][]string)
	for id, spec := range r.specs {
		for _, ext := range spec.Extensions {
			byExt[ext] = append(byExt[ext], id)
		}
		for _, name := range spec.Filenames {
			byFilename[name] = append(byFilename[name], id)
		}
	}
	for ext, ids := range byExt {
		sort.Slice(ids, func(i, j int) bool {
			return r.compareIDsLocked(ids[i], ids[j])
		})
		byExt[ext] = ids
	}
	for name, ids := range byFilename {
		sort.Slice(ids, func(i, j int) bool {
			return r.compareIDsLocked(ids[i], ids[j])
		})
		byFilename[name] = ids
	}
	r.byExt = byExt
	r.byFilename = byFilename
}

// RegisterFormat inserts or updates a FileFormatSpec in the registry.
func (r *FileTypeRegistry) RegisterFormat(spec FileFormatSpec) error {
	norm, err := normalizeFileFormatSpec(spec)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs[norm.ID] = norm
	r.rebuildIndexesLocked()
	return nil
}

// UnregisterFormat removes a single format by ID.
func (r *FileTypeRegistry) UnregisterFormat(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.specs[id]; !ok {
		return false
	}
	delete(r.specs, id)
	r.rebuildIndexesLocked()
	return true
}

// UnregisterPluginFormats removes every format registered by pluginID and
// returns how many entries were removed.
func (r *FileTypeRegistry) UnregisterPluginFormats(pluginID string) int {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	removed := 0
	for id, spec := range r.specs {
		if spec.Source == FormatSourcePlugin && spec.PluginID == pluginID {
			delete(r.specs, id)
			removed++
		}
	}
	if removed > 0 {
		r.rebuildIndexesLocked()
	}
	return removed
}

// MatchPath resolves the highest-priority FileFormatSpec matching path by exact
// filename first, then by file extension.
func (r *FileTypeRegistry) MatchPath(path string) (FileFormatSpec, bool) {
	spec, ok := r.matchPath(path)
	return cloneFileFormatSpec(spec), ok
}

// matchPath borrows immutable registry data. Clone before passing a spec to
// callers or callbacks that may retain or edit the extension and MIME lists.
func (r *FileTypeRegistry) matchPath(path string) (FileFormatSpec, bool) {
	if strings.TrimSpace(path) == "" {
		return FileFormatSpec{}, false
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(path, "\\", "/")))
	ext := normalizeBareExt(filepath.Ext(base))

	r.mu.RLock()
	defer r.mu.RUnlock()

	if ids := r.byFilename[base]; len(ids) > 0 {
		return r.specs[ids[0]], true
	}
	if ext != "" {
		if ids := r.byExt[ext]; len(ids) > 0 {
			return r.specs[ids[0]], true
		}
	}
	return FileFormatSpec{}, false
}

// MatchExtension resolves the highest-priority FileFormatSpec matching ext
// (with or without a leading ".").
func (r *FileTypeRegistry) MatchExtension(ext string) (FileFormatSpec, bool) {
	bare := normalizeBareExt(ext)
	if bare == "" {
		return FileFormatSpec{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if ids := r.byExt[bare]; len(ids) > 0 {
		return cloneFileFormatSpec(r.specs[ids[0]]), true
	}
	return FileFormatSpec{}, false
}

// AllFormats returns a deterministic snapshot of all registered formats.
func (r *FileTypeRegistry) AllFormats() []FileFormatSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.specs))
	for id := range r.specs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return r.compareIDsLocked(ids[i], ids[j])
	})
	out := make([]FileFormatSpec, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneFileFormatSpec(r.specs[id]))
	}
	return out
}

// AllOSAssocFormats returns a deterministic snapshot of all formats with
// OSAssoc enabled.
func (r *FileTypeRegistry) AllOSAssocFormats() []FileFormatSpec {
	all := r.AllFormats()
	out := make([]FileFormatSpec, 0, len(all))
	for _, spec := range all {
		if spec.OSAssoc {
			out = append(out, spec)
		}
	}
	return out
}

// AllRegisteredExtensions returns sorted dot-prefixed extensions across all
// registered formats (both built-in and plugin).
func (r *FileTypeRegistry) AllRegisteredExtensions() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.byExt))
	for bare := range r.byExt {
		out = append(out, "."+bare)
	}
	sort.Strings(out)
	return out
}

// BuiltinPreviewExtensions returns sorted dot-prefixed extensions for all
// built-in viewer-role preview formats (PDF, raster images, video, audio).
func (r *FileTypeRegistry) BuiltinPreviewExtensions() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := make(map[string]struct{}, 32)
	for _, spec := range r.specs {
		if spec.Source != FormatSourceBuiltin || !spec.OSAssoc || spec.OSRole != OSRoleViewer {
			continue
		}
		for _, bare := range spec.Extensions {
			seen["."+bare] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for ext := range seen {
		out = append(out, ext)
	}
	sort.Strings(out)
	return out
}

// IsRegisteredExtension reports whether ext (with or without leading ".") is
// registered in the registry.
func (r *FileTypeRegistry) IsRegisteredExtension(ext string) bool {
	bare := normalizeBareExt(ext)
	if bare == "" {
		return false
	}
	r.mu.RLock()
	_, ok := r.byExt[bare]
	r.mu.RUnlock()
	return ok
}

// IsRegisteredPath reports whether path matches any registered filename or
// extension.
func (r *FileTypeRegistry) IsRegisteredPath(path string) bool {
	_, ok := r.MatchPath(path)
	return ok
}

// OSAssocMIMETypesForExtension returns the sorted MIME types explicitly declared
// by OS-associated formats covering ext (with or without leading ".").
func (r *FileTypeRegistry) OSAssocMIMETypesForExtension(ext string) []string {
	bare := normalizeBareExt(ext)
	if bare == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := r.byExt[bare]
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, id := range ids {
		spec := r.specs[id]
		if !spec.OSAssoc {
			continue
		}
		for _, mt := range spec.MIMETypes {
			if _, dup := seen[mt]; dup {
				continue
			}
			seen[mt] = struct{}{}
			out = append(out, mt)
		}
	}
	sort.Strings(out)
	return out
}

// ExplicitOSAssocMIMETypes returns a set of every MIME type explicitly declared
// by any format with OSAssoc == true.
func (r *FileTypeRegistry) ExplicitOSAssocMIMETypes() map[string]struct{} {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]struct{})
	for _, spec := range r.specs {
		if !spec.OSAssoc {
			continue
		}
		for _, mt := range spec.MIMETypes {
			out[mt] = struct{}{}
		}
	}
	return out
}

// OSAssocUTIs returns sorted UTIs declared by OS-associated formats matching
// source (or all sources when source is empty).
func (r *FileTypeRegistry) OSAssocUTIs(source FileFormatSource) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := make(map[string]struct{})
	var out []string
	for _, spec := range r.specs {
		if !spec.OSAssoc {
			continue
		}
		if source != "" && spec.Source != source {
			continue
		}
		for _, uti := range spec.OSUTIs {
			if _, dup := seen[uti]; dup {
				continue
			}
			seen[uti] = struct{}{}
			out = append(out, uti)
		}
	}
	sort.Strings(out)
	return out
}

// SetFormatIconResolver installs an optional custom icon resolver checked
// before FileFormatSpec.DefaultIcon.
func (r *FileTypeRegistry) SetFormatIconResolver(fn FormatIconResolver) {
	r.mu.Lock()
	r.iconResolver = fn
	r.mu.Unlock()
}

// ResolveFormatIcon resolves an icon identifier for path via the registry's
// custom FormatIconResolver or the matched spec's DefaultIcon.
func (r *FileTypeRegistry) ResolveFormatIcon(path string) (string, bool) {
	spec, ok := r.matchPath(path)
	if !ok {
		return "", false
	}
	r.mu.RLock()
	resolver := r.iconResolver
	r.mu.RUnlock()
	if resolver != nil {
		if iconName, hit := resolver(path, cloneFileFormatSpec(spec)); hit && strings.TrimSpace(iconName) != "" {
			return strings.TrimSpace(iconName), true
		}
	}
	if spec.DefaultIcon != "" {
		return spec.DefaultIcon, true
	}
	return "", false
}

// Package-level helpers delegating to DefaultFileTypeRegistry().

func RegisterFormat(spec FileFormatSpec) error {
	return defaultFileTypeRegistry.RegisterFormat(spec)
}

func UnregisterFormat(id string) bool {
	return defaultFileTypeRegistry.UnregisterFormat(id)
}

func UnregisterPluginFormats(pluginID string) int {
	return defaultFileTypeRegistry.UnregisterPluginFormats(pluginID)
}

func MatchPath(path string) (FileFormatSpec, bool) {
	return defaultFileTypeRegistry.MatchPath(path)
}

func MatchExtension(ext string) (FileFormatSpec, bool) {
	return defaultFileTypeRegistry.MatchExtension(ext)
}

func AllFormats() []FileFormatSpec {
	return defaultFileTypeRegistry.AllFormats()
}

func AllOSAssocFormats() []FileFormatSpec {
	return defaultFileTypeRegistry.AllOSAssocFormats()
}

func AllRegisteredExtensions() []string {
	return defaultFileTypeRegistry.AllRegisteredExtensions()
}

func BuiltinPreviewExtensions() []string {
	return defaultFileTypeRegistry.BuiltinPreviewExtensions()
}

func IsRegisteredExtension(ext string) bool {
	return defaultFileTypeRegistry.IsRegisteredExtension(ext)
}

func IsRegisteredPath(path string) bool {
	return defaultFileTypeRegistry.IsRegisteredPath(path)
}

func SetFormatIconResolver(fn FormatIconResolver) {
	defaultFileTypeRegistry.SetFormatIconResolver(fn)
}

func ResolveFormatIcon(path string) (string, bool) {
	return defaultFileTypeRegistry.ResolveFormatIcon(path)
}
