package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"block/internal/files"
)

const (
	maxFileViewerExtensions = 32
	defaultPluginViewerPrio = 85
	minPluginViewerPriority = -1000
	maxPluginViewerPriority = 1000
	defaultPluginViewerIcon = "file-code"
)

var fileViewerBareExtRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]{0,31}$`)

// FileViewerIcon identifies an optional file format icon for a contributed
// file viewer. In manifest.json it may be either a built-in icon identifier
// string (e.g. "file-csv", "table", "book") or an Ocean Paper two-tone
// DuoIconSpec object.
type FileViewerIcon struct {
	Ref  string
	Spec *DuoIconSpec
}

// UnmarshalJSON decodes either a built-in icon name string or a DuoIconSpec object.
func (ic *FileViewerIcon) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*ic = FileViewerIcon{}
		return nil
	}
	switch trimmed[0] {
	case '"':
		var ref string
		if err := json.Unmarshal(trimmed, &ref); err != nil {
			return err
		}
		*ic = FileViewerIcon{Ref: strings.TrimSpace(ref)}
		return nil
	case '{':
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		var spec DuoIconSpec
		if err := dec.Decode(&spec); err != nil {
			return err
		}
		*ic = FileViewerIcon{Spec: &spec}
		return nil
	default:
		return errors.New("contributes.file_viewers.icon must be a built-in icon string or a two-tone icon object")
	}
}

// MarshalJSON encodes Ref as a JSON string or Spec as a JSON object.
func (ic FileViewerIcon) MarshalJSON() ([]byte, error) {
	if ic.Spec != nil {
		return json.Marshal(ic.Spec)
	}
	if ic.Ref != "" {
		return json.Marshal(ic.Ref)
	}
	return []byte("null"), nil
}

// FileViewerContrib chooses an offline WebView or Block's table editor.
// A native table declaration never gives plugin code access to file bytes.
type FileViewerContrib struct {
	ID         string          `json:"id"`
	Title      LocalizedText   `json:"title"`
	Extensions []string        `json:"extensions"`
	Entry      string          `json:"entry,omitempty"`
	Renderer   string          `json:"renderer,omitempty"`
	Separator  string          `json:"separator,omitempty"`
	Icon       *FileViewerIcon `json:"icon,omitempty"`
	Editable   bool            `json:"editable,omitempty"`
	OSAssoc    *bool           `json:"os_assoc,omitempty"`
	Priority   int             `json:"priority,omitempty"`
}

// OSAssocEnabled reports whether this file viewer opts into OS "Open With"
// registration (defaults to true when os_assoc is omitted).
func (fv FileViewerContrib) OSAssocEnabled() bool {
	if fv.OSAssoc == nil {
		return true
	}
	return *fv.OSAssoc
}

// EffectivePriority returns the registry priority used when matching file
// extensions. Omitted or 0 defaults to 85 (above generic built-in code/text
// 80, below built-in rich formats like Markdown/PDF/media at 100).
func (fv FileViewerContrib) EffectivePriority() int {
	if fv.Priority == 0 {
		return defaultPluginViewerPrio
	}
	return fv.Priority
}

// NormalizedExtensions returns deduplicated, sorted lowercase bare extensions
// (without leading ".") for fv.
func (fv FileViewerContrib) NormalizedExtensions() []string {
	seen := make(map[string]struct{}, len(fv.Extensions))
	out := make([]string, 0, len(fv.Extensions))
	for _, raw := range fv.Extensions {
		bare, ok := normalizeFileViewerExtension(raw)
		if !ok {
			continue
		}
		if _, dup := seen[bare]; dup {
			continue
		}
		seen[bare] = struct{}{}
		out = append(out, bare)
	}
	sort.Strings(out)
	return out
}

// PluginFileViewerInfo is the active host-resolved descriptor for one enabled
// plugin file viewer.
type PluginFileViewerInfo struct {
	PluginID   string
	PluginRoot string
	ViewerID   string
	Title      LocalizedText
	Extensions []string
	Entry      string
	Icon       *FileViewerIcon
	Editable   bool
	CanWrite   bool
	OSAssoc    bool
	Priority   int
}

func normalizeFileViewerExtension(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, ".")
	if s == "" || !fileViewerBareExtRe.MatchString(s) {
		return "", false
	}
	return s, true
}

func validateFileViewerEntryPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("contributes.file_viewers.entry is required")
	}
	if strings.ContainsAny(p, "\\:\x00\r\n") || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("contributes.file_viewers.entry %q must be a relative slash path", raw)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("contributes.file_viewers.entry %q escapes plugin directory", raw)
	}
	if !strings.HasPrefix(clean, "web/") || clean == "web/" {
		return "", fmt.Errorf("contributes.file_viewers.entry %q must reside inside web/", raw)
	}
	return clean, nil
}

func validateFileViewerContrib(fv FileViewerContrib) error {
	_, err := validateFileViewerContribWithOptions(fv, ValidateOptions{})
	return err
}

func validateFileViewerContribWithOptions(fv FileViewerContrib, opts ValidateOptions) (string, error) {
	warn, err := validateContribTextWithOptions("contributes.file_viewers.title", fv.Title, opts)
	if err != nil {
		return "", err
	}
	if len(fv.Extensions) == 0 {
		return warn, fmt.Errorf("contributes.file_viewers %q must declare at least one extension", fv.ID)
	}
	if len(fv.Extensions) > maxFileViewerExtensions {
		return warn, fmt.Errorf("contributes.file_viewers %q allows at most %d extensions", fv.ID, maxFileViewerExtensions)
	}
	seenExt := make(map[string]struct{}, len(fv.Extensions))
	for _, raw := range fv.Extensions {
		bare, ok := normalizeFileViewerExtension(raw)
		if !ok {
			return warn, fmt.Errorf("contributes.file_viewers %q has invalid extension %q (expected e.g. \".csv\" or \"csv\")", fv.ID, raw)
		}
		if !isSafeAssocExtension("." + bare) {
			return warn, fmt.Errorf("contributes.file_viewers %q forbids unsafe system extension %q", fv.ID, "."+bare)
		}
		if fv.Renderer == "table" {
			p := "data." + bare
			if files.IsMarkdown(p) || files.IsHTMLPath(p) || files.IsImagePath(p) || files.IsSVGPath(p) ||
				files.IsPDFPath(p) || files.IsAudioPath(p) || files.IsVideoPath(p) || bare == "xls" || bare == "xlsx" {
				return warn, fmt.Errorf("table viewer %q requires delimited text, not .%s", fv.ID, bare)
			}
		}
		if _, dup := seenExt[bare]; dup {
			return warn, fmt.Errorf("contributes.file_viewers %q duplicates extension %q", fv.ID, "."+bare)
		}
		seenExt[bare] = struct{}{}
	}
	switch fv.Renderer {
	case "table":
		if fv.Entry != "" || len(fv.Separator) != 1 || !strings.Contains(",;|\t", fv.Separator) {
			return warn, fmt.Errorf("table viewer %q requires a comma, semicolon, pipe or tab separator and no entry", fv.ID)
		}
	case "", "web":
		if fv.Separator != "" {
			return warn, fmt.Errorf("contributes.file_viewers %q: separator requires renderer table", fv.ID)
		}
		if _, err := validateFileViewerEntryPath(fv.Entry); err != nil {
			return warn, fmt.Errorf("contributes.file_viewers %q: %w", fv.ID, err)
		}
	default:
		return warn, fmt.Errorf("contributes.file_viewers %q: unknown renderer %q", fv.ID, fv.Renderer)
	}
	if fv.Icon != nil {
		hasRef := strings.TrimSpace(fv.Icon.Ref) != ""
		hasSpec := fv.Icon.Spec != nil
		if hasRef == hasSpec {
			return warn, fmt.Errorf("contributes.file_viewers %q icon must specify either a built-in icon name or a two-tone icon object", fv.ID)
		}
		if hasRef {
			if !fileIconIDRe.MatchString(strings.TrimSpace(fv.Icon.Ref)) {
				return warn, fmt.Errorf("contributes.file_viewers %q icon ref %q is invalid", fv.ID, fv.Icon.Ref)
			}
		} else {
			if err := validateContribIcon(fmt.Sprintf("contributes.file_viewers.%s.icon", fv.ID), *fv.Icon.Spec); err != nil {
				return warn, err
			}
		}
	}
	if fv.Priority < minPluginViewerPriority || fv.Priority > maxPluginViewerPriority {
		return warn, fmt.Errorf("contributes.file_viewers %q priority must be between %d and %d", fv.ID, minPluginViewerPriority, maxPluginViewerPriority)
	}
	return warn, nil
}

func (fv FileViewerContrib) checkedEntry(root *os.Root) (string, error) {
	if err := validateFileViewerContrib(fv); err != nil {
		return "", err
	}
	if fv.Renderer == "table" {
		return "", nil
	}
	clean, err := validateFileViewerEntryPath(fv.Entry)
	if err != nil {
		return "", err
	}
	f, _, err := openPluginFile(root, clean)
	if err != nil {
		return "", fmt.Errorf("file_viewers %q entry %s: %w", fv.ID, clean, err)
	}
	return clean, f.Close()
}

// ValidatePluginFileViewers verifies that every WebView entry exists inside
// a real non-symlink web/ directory. Offline isolation is enforced by WebView
// CSP and ContentRules rather than raw byte scanning.
func ValidatePluginFileViewers(pluginDir string, m *Manifest) error {
	if m == nil || m.Contributes == nil || len(m.Contributes.FileViewers) == 0 {
		return nil
	}
	root, err := os.OpenRoot(pluginDir)
	if err != nil {
		return err
	}
	defer root.Close()

	web := false
	for _, fv := range m.Contributes.FileViewers {
		if _, err := fv.checkedEntry(root); err != nil {
			return err
		}
		web = web || fv.Renderer != "table"
	}
	if !web {
		return nil
	}
	webInfo, err := root.Lstat("web")
	if err != nil {
		return fmt.Errorf("file_viewers web directory: %w", err)
	}
	if webInfo.Mode()&os.ModeSymlink != 0 || !webInfo.IsDir() {
		return errors.New("file_viewers web directory must be a real directory")
	}

	if err := fs.WalkDir(root.FS(), "web", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := root.Lstat(rel)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("file_viewer asset %s must not be a symlink", rel)
		}
		if d.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("file_viewer asset %s must be a regular file", rel)
		}
		return nil
	}); err != nil {
		return err
	}

	return nil
}

func pluginViewerKey(pluginID, viewerID string) string {
	return pluginID + "\x00" + viewerID
}

func cloneFileViewerIcon(ic *FileViewerIcon) *FileViewerIcon {
	if ic == nil {
		return nil
	}
	cp := FileViewerIcon{Ref: ic.Ref}
	if ic.Spec != nil {
		specCopy := *ic.Spec
		specCopy.FillPaths = append([]string(nil), ic.Spec.FillPaths...)
		specCopy.StrokePaths = append([]string(nil), ic.Spec.StrokePaths...)
		specCopy.AccentPaths = append([]string(nil), ic.Spec.AccentPaths...)
		specCopy.AccentFillPaths = append([]string(nil), ic.Spec.AccentFillPaths...)
		cp.Spec = &specCopy
	}
	return &cp
}

func clonePluginFileViewerInfo(info PluginFileViewerInfo) PluginFileViewerInfo {
	cp := info
	if len(info.Extensions) > 0 {
		cp.Extensions = append([]string(nil), info.Extensions...)
	}
	cp.Icon = cloneFileViewerIcon(info.Icon)
	return cp
}

type fileViewerSnapshot struct {
	byKey    map[string]PluginFileViewerInfo // pluginID\x00viewerID -> info
	byPlugin map[string][]PluginFileViewerInfo
	plugins  map[string]struct{}
}

func newFileViewerSnapshot() *fileViewerSnapshot {
	return &fileViewerSnapshot{
		byKey:    make(map[string]PluginFileViewerInfo),
		byPlugin: make(map[string][]PluginFileViewerInfo),
		plugins:  make(map[string]struct{}),
	}
}

var (
	activeFileViewersMu    sync.Mutex
	activeFileViewersSnap  atomic.Pointer[fileViewerSnapshot]
	activeFileViewersGen   atomic.Uint64
	activeFileViewerExtGen atomic.Uint64
	activeFileViewerExtKey string
)

func fileViewerExtensionsKey(snap *fileViewerSnapshot) string {
	if snap == nil || len(snap.byKey) == 0 {
		return ""
	}
	seen := make(map[string]struct{})
	for _, info := range snap.byKey {
		for _, ext := range info.Extensions {
			seen[ext] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return ""
	}
	list := make([]string, 0, len(seen))
	for ext := range seen {
		list = append(list, ext)
	}
	sort.Strings(list)
	return strings.Join(list, ",")
}

func canPluginFileViewerWrite(m Manifest, fv FileViewerContrib) bool {
	if !fv.Editable {
		return false
	}
	return m.HasDeclaredPermission(PermNotesWrite) || m.HasDeclaredPermission(PermSystemFS)
}

func fileViewerFormatSpecID(pluginID, viewerID string) string {
	return fmt.Sprintf("plugin.%s.%s", pluginID, viewerID)
}

// SyncActiveFileViewers synchronizes all enabled installed plugins'
// contributes.file_viewers into files.DefaultFileTypeRegistry() and updates
// the active viewer lookup snapshot. Disabled, uninstalled, or invalid viewers
// are automatically unregistered.
func SyncActiveFileViewers(installed []InstalledApp) {
	next := newFileViewerSnapshot()
	type regEntry struct {
		info PluginFileViewerInfo
		spec files.FileFormatSpec
	}
	var toRegister []regEntry

	for _, app := range installed {
		if !app.Enabled || app.InstallDir == "" || app.Manifest.Contributes == nil || len(app.Manifest.Contributes.FileViewers) == 0 {
			continue
		}
		if app.Manifest.ID == DiagnosticsPluginID {
			continue
		}
		root, err := os.OpenRoot(app.InstallDir)
		if err != nil {
			continue
		}
		for _, fv := range app.Manifest.Contributes.FileViewers {
			cleanEntry, err := fv.checkedEntry(root)
			if err != nil {
				continue
			}
			exts := fv.NormalizedExtensions()
			if len(exts) == 0 {
				continue
			}
			info := PluginFileViewerInfo{
				PluginID:   app.Manifest.ID,
				PluginRoot: filepath.Clean(app.InstallDir),
				ViewerID:   fv.ID,
				Title:      fv.Title,
				Extensions: exts,
				Entry:      cleanEntry,
				Icon:       cloneFileViewerIcon(fv.Icon),
				Editable:   fv.Editable,
				CanWrite:   canPluginFileViewerWrite(app.Manifest, fv),
				OSAssoc:    fv.OSAssocEnabled(),
				Priority:   fv.EffectivePriority(),
			}
			key := pluginViewerKey(info.PluginID, info.ViewerID)
			next.byKey[key] = info
			next.byPlugin[info.PluginID] = append(next.byPlugin[info.PluginID], info)
			next.plugins[info.PluginID] = struct{}{}

			name := strings.TrimSpace(fv.Title.Resolve("en"))
			if name == "" {
				name = strings.TrimSpace(fv.Title.Resolve("zh"))
			}
			if name == "" {
				name = fv.ID
			}
			// Register the resolved icon with the spec. Re-syncing a changed
			// viewer replaces both together, without a second lookup on every row.
			defaultIcon := defaultPluginViewerIcon
			if fv.Icon != nil && strings.TrimSpace(fv.Icon.Ref) != "" {
				defaultIcon = strings.TrimSpace(fv.Icon.Ref)
			}
			spec := files.FileFormatSpec{
				ID:            fileViewerFormatSpecID(info.PluginID, info.ViewerID),
				Name:          name,
				Source:        files.FormatSourcePlugin,
				PluginID:      info.PluginID,
				ViewerID:      info.ViewerID,
				Extensions:    exts,
				Category:      files.CategoryCustom,
				RendererKind:  files.RendererPluginViewer,
				OSAssoc:       info.OSAssoc,
				OSRole:        files.OSRoleViewer,
				OSHandlerRank: files.OSRankAlternate,
				DefaultIcon:   defaultIcon,
				Editable:      info.Editable,
				Priority:      info.Priority,
			}
			if fv.Renderer == "table" {
				spec.RendererKind = files.RendererSource
				spec.TableSeparator = fv.Separator
			}
			toRegister = append(toRegister, regEntry{info: info, spec: spec})
		}
		_ = root.Close()
	}

	activeFileViewersMu.Lock()
	prev := activeFileViewersSnap.Load()
	reg := files.DefaultFileTypeRegistry()
	if prev != nil {
		for pid := range prev.plugins {
			reg.UnregisterPluginFormats(pid)
		}
	}
	for pid := range next.plugins {
		reg.UnregisterPluginFormats(pid)
	}
	for _, item := range toRegister {
		if err := reg.RegisterFormat(item.spec); err != nil {
			files.LogWarnf("register plugin file_viewer %s/%s failed: %v", item.info.PluginID, item.info.ViewerID, err)
		}
	}
	activeFileViewersSnap.Store(next)
	activeFileViewersGen.Add(1)
	if nextExtKey := fileViewerExtensionsKey(next); nextExtKey != activeFileViewerExtKey {
		activeFileViewerExtKey = nextExtKey
		activeFileViewerExtGen.Add(1)
	}
	activeFileViewersMu.Unlock()
}

// UnregisterPluginFileViewers removes all file_viewer formats registered by
// pluginID from FileTypeRegistry and the active viewer snapshot.
func UnregisterPluginFileViewers(pluginID string) int {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return 0
	}
	activeFileViewersMu.Lock()
	defer activeFileViewersMu.Unlock()

	removed := files.UnregisterPluginFormats(pid)
	prev := activeFileViewersSnap.Load()
	if prev != nil {
		if _, had := prev.plugins[pid]; had {
			next := newFileViewerSnapshot()
			for k, info := range prev.byKey {
				if info.PluginID == pid {
					continue
				}
				next.byKey[k] = info
				next.byPlugin[info.PluginID] = append(next.byPlugin[info.PluginID], info)
				next.plugins[info.PluginID] = struct{}{}
			}
			activeFileViewersSnap.Store(next)
			activeFileViewersGen.Add(1)
			if nextExtKey := fileViewerExtensionsKey(next); nextExtKey != activeFileViewerExtKey {
				activeFileViewerExtKey = nextExtKey
				activeFileViewerExtGen.Add(1)
			}
		}
	}
	return removed
}

// FileViewerGeneration returns a monotonic counter incremented whenever active
// plugin file viewers change.
func FileViewerGeneration() uint64 {
	return activeFileViewersGen.Load()
}

// FileViewerExtensionsGeneration returns a monotonic counter incremented only
// when the set of active file_viewer extensions changes (used to rescan file trees).
func FileViewerExtensionsGeneration() uint64 {
	return activeFileViewerExtGen.Load()
}

// ResolvePluginFileViewer looks up an active file viewer by pluginID and viewerID.
func ResolvePluginFileViewer(pluginID, viewerID string) (PluginFileViewerInfo, bool) {
	info, ok := activeViewerInfo(pluginID, viewerID)
	// Native table registrations never provide a WebView entry, including
	// when a previously open web viewer is replaced by a native one.
	return info, ok && info.Entry != ""
}

func activeViewerInfo(pluginID, viewerID string) (PluginFileViewerInfo, bool) {
	snap := activeFileViewersSnap.Load()
	if snap == nil {
		return PluginFileViewerInfo{}, false
	}
	info, ok := snap.byKey[pluginViewerKey(strings.TrimSpace(pluginID), strings.TrimSpace(viewerID))]
	if !ok {
		return PluginFileViewerInfo{}, false
	}
	return clonePluginFileViewerInfo(info), true
}

// ResolvePluginFileViewerForPath resolves the active plugin file viewer bound
// to filePath via FileTypeRegistry, if any.
func ResolvePluginFileViewerForPath(filePath string) (PluginFileViewerInfo, bool) {
	spec, ok := files.MatchPath(filePath)
	if !ok || spec.Source != files.FormatSourcePlugin || spec.RendererKind != files.RendererPluginViewer {
		return PluginFileViewerInfo{}, false
	}
	return ResolvePluginFileViewer(spec.PluginID, spec.ViewerID)
}

// ResolvePluginFileViewerIconSpec returns the optional custom DuoIconSpec
// declared by the plugin file viewer handling filePath.
func ResolvePluginFileViewerIconSpec(filePath string) (*DuoIconSpec, bool) {
	spec, ok := files.MatchPath(filePath)
	if !ok || spec.Source != files.FormatSourcePlugin || spec.ViewerID == "" {
		return nil, false
	}
	info, ok := activeViewerInfo(spec.PluginID, spec.ViewerID)
	if !ok || info.Icon == nil || info.Icon.Spec == nil {
		return nil, false
	}
	return cloneFileViewerIcon(info.Icon).Spec, true
}
