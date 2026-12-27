package files

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
	"unsafe"

	"block/internal/model"
	"block/internal/theme"
)

const (
	// Above either layout budget use the editable source view. Neither is a
	// limit on opening, saving, copying or validating the complete file.
	RichTextBytes = 5 << 20
	RichLineBytes = 200 << 10
	// PreviewLimit is the maximum file size (16 MiB) read for image/SVG previews.
	PreviewLimit int64 = 16 * 1024 * 1024
	// HighlightLimit is the maximum UTF-8 text length (128 KiB) eligible for syntax highlighting.
	HighlightLimit = 128 * 1024

	eagerImagePreviewBytes int64 = 4 * 1024 * 1024
	sniffBytes                   = 4096
)

var (
	utf8BOM    = []byte{0xEF, 0xBB, 0xBF}
	utf16LEBOM = []byte{0xFF, 0xFE}
	utf16BEBOM = []byte{0xFE, 0xFF}
)

var rasterImageExts = map[string]bool{
	"png":  true,
	"jpg":  true,
	"jpeg": true,
	"gif":  true,
	"webp": true,
	"bmp":  true,
	"ico":  true,
	"avif": true,
	"apng": true,
}

var animatedImageExts = map[string]bool{
	"gif":  true,
	"webp": true,
	"avif": true,
	"apng": true,
}

var videoExts = map[string]bool{
	"mp4":  true,
	"m4v":  true,
	"mov":  true,
	"qt":   true,
	"webm": true,
	"mkv":  true,
	"ogv":  true,
	"avi":  true,
	"mpg":  true,
	"mpeg": true,
	"m2v":  true,
	"3gp":  true,
	"3g2":  true,
	"m2ts": true,
	"dv":   true,
}

var audioExts = map[string]bool{
	"mp3":  true,
	"m4a":  true,
	"wav":  true,
	"ogg":  true,
	"flac": true,
	"aac":  true,
	"opus": true,
}

var knownTextExts = map[string]bool{
	"txt": true, "text": true, "log": true, "csv": true, "tsv": true,
	"toml": true, "ini": true, "cfg": true, "cnf": true, "conf": true, "env": true, "properties": true,
	"sgmodule": true, "sgsnippet": true, "dconf": true, "lpx": true, "plugin": true, "module": true, "qx": true, "snippet": true, "list": true, "stoverride": true,
	"nginx": true, "nginxconf": true, "caddy": true, "caddyfile": true, "sshconfig": true, "xcconfig": true, "hosts": true,
	"htaccess": true, "apacheconf": true, "vhost": true, "haproxy": true, "cron": true, "crontab": true, "procfile": true, "pip": true,
	"service": true, "socket": true, "timer": true, "target": true, "mount": true, "desktop": true, "inf": true,
	"json": true, "jsonc": true, "json5": true, "jsonl": true, "ndjson": true, "xml": true, "svg": true, "xsl": true,
	"html": true, "htm": true, "xhtml": true, "css": true, "scss": true, "less": true,
	"hbs": true, "handlebars": true, "mustache": true, "hjs": true, "ejs": true,
	"tmpl": true, "gotmpl": true, "gohtml": true, "tpl": true,
	"http": true, "rest": true, "prisma": true, "thrift": true,
	"yml": true, "yaml": true,
	"js": true, "jsx": true, "mjs": true, "cjs": true,
	"ts": true, "tsx": true, "mts": true, "cts": true,
	"py": true, "rs": true, "go": true, "java": true,
	"c": true, "h": true, "cc": true, "cpp": true, "hpp": true, "hh": true,
	"cs": true, "rb": true, "php": true, "lua": true, "sql": true,
	"sh": true, "bash": true, "zsh": true, "fish": true, "ps1": true, "psm1": true, "psd1": true, "ps1xml": true, "bat": true, "cmd": true,
	"vue": true, "svelte": true, "astro": true,
	"lock": true, "gradle": true, "groovy": true, "gvy": true, "gy": true, "gsh": true, "cmake": true, "just": true,
	"mod": true, "sum": true, "work": true, "plist": true, "entitlements": true, "strings": true, "pbxproj": true,
	"rst": true, "tex": true, "latex": true, "ltx": true,
	"lean": true, "mmd": true, "mermaid": true, "bib": true, "graphql": true, "proto": true, "zig": true,
	"kt": true, "kts": true, "swift": true, "dart": true,
	"ex": true, "exs": true, "heex": true, "leex": true, "eex": true, "erl": true, "hs": true, "ml": true, "clj": true, "scala": true,
	"diff": true, "patch": true,
	"gitignore": true, "dockerignore": true, "npmignore": true, "prettierignore": true, "eslintignore": true, "cursorignore": true, "hgignore": true, "ignore": true, "editorconfig": true,
	"npmrc": true, "prettierrc": true, "eslintrc": true, "babelrc": true,
	"markdown": true, "mdx": true,
}

func extOf(path string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
}

// KnownTextExtensions returns the sorted dot-prefixed text, config, and code
// file extensions recognized by Block.
func KnownTextExtensions() []string {
	out := make([]string, 0, len(knownTextExts))
	for ext := range knownTextExts {
		out = append(out, "."+ext)
	}
	sort.Strings(out)
	return out
}

// IsSVGPath reports whether path has an .svg extension (case-insensitive).
func IsSVGPath(path string) bool {
	return extOf(path) == "svg"
}

// IsHTMLPath reports whether path has an .html, .htm, or .xhtml extension (case-insensitive).
func IsHTMLPath(path string) bool {
	ext := extOf(path)
	return ext == "html" || ext == "htm" || ext == "xhtml"
}

// IsImagePath reports whether path has a supported raster image or SVG extension.
func IsImagePath(path string) bool {
	ext := extOf(path)
	return ext == "svg" || rasterImageExts[ext]
}

// IsVideoPath reports whether path has a supported video extension.
func IsVideoPath(path string) bool {
	return videoExts[extOf(path)]
}

// IsAudioPath reports whether path has a supported audio extension.
func IsAudioPath(path string) bool {
	return audioExts[extOf(path)]
}

// IsPDFPath reports whether path has a .pdf extension (case-insensitive).
func IsPDFPath(path string) bool {
	return extOf(path) == "pdf"
}

// IsAnimatedImagePath reports whether path has an animated-capable image extension.
func IsAnimatedImagePath(path string) bool {
	return animatedImageExts[extOf(path)]
}

// LanguageTagForPath maps a file path's extension to its canonical language tag.
func LanguageTagForPath(path string) string {
	switch extOf(path) {
	case "csv":
		return "csv"
	case "latex", "math", "tex", "katex":
		return "latex"
	case "markdown", "md":
		return "markdown"
	case "mermaid", "mmd":
		return "mermaid"
	case "bash", "sh", "shell", "zsh", "fish":
		return "bash"
	case "css":
		return "css"
	case "go", "golang":
		return "go"
	case "html", "htm", "xhtml":
		return "html"
	case "javascript", "js", "jsx", "mjs", "cjs":
		return "javascript"
	case "json", "jsonc":
		return "json"
	case "lean", "lean4":
		return "lean"
	case "python", "py":
		return "python"
	case "rust", "rs":
		return "rust"
	case "sql":
		return "sql"
	case "typescript", "ts", "tsx", "mts", "cts":
		return "typescript"
	case "xml", "svg", "xsl", "ps1xml":
		return "xml"
	case "yaml", "yml", "yaml-frontmatter", "frontmatter":
		return "yaml"
	default:
		return "plaintext"
	}
}

// ErrNotRegularFile is returned when a non-regular filesystem node (FIFO, socket,
// device, or directory) is encountered where a regular file is required.
var ErrNotRegularFile = errors.New("not a regular file")

// OpenRegularNonBlockNoFollow opens path without blocking on FIFOs and without
// following a final-component symlink (on Unix), verifying regular-file mode on
// the opened descriptor.
func OpenRegularNonBlockNoFollow(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|oNonBlockFlag|oNoFollowFlag, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, ErrNotRegularFile
	}
	return f, info, nil
}

// OpenRootRegularNonBlockNoFollow opens rel strictly inside root without blocking
// on FIFOs and without following a final-component symlink (on Unix), verifying
// regular-file mode on the opened descriptor.
func OpenRootRegularNonBlockNoFollow(root *os.Root, rel string) (*os.File, os.FileInfo, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|oNonBlockFlag|oNoFollowFlag, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, ErrNotRegularFile
	}
	return f, info, nil
}

// ReadBoundedRegular reads up to capBytes from a regular file using O_NONBLOCK
// and descriptor-level mode verification so FIFOs/devices never block.
func ReadBoundedRegular(path string, capBytes int64) ([]byte, bool, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|oNonBlockFlag, 0)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("not a regular file")
	}

	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > capBytes {
		return data, true, nil
	}
	return data, false, nil
}

// RootDirIdentityToken returns the FileInfo and stable cross-restart identity token
// of the directory bound to root by opening "." directly through root.
func RootDirIdentityToken(root *os.Root) (os.FileInfo, string, error) {
	if root == nil {
		return nil, "", errors.New("nil root")
	}
	d, err := root.Open(".")
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = d.Close() }()
	info, err := d.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", errors.New("root is not a directory")
	}
	return info, FileIdentityToken(info, d), nil
}

// FileIdentityMatches checks whether info/f matches a previously recorded identity token.
func FileIdentityMatches(info os.FileInfo, f *os.File, token string) bool {
	if token == "" {
		return false
	}
	got := FileIdentityToken(info, f)
	return got != "" && got == token
}

func verifyNoSymlinkPathInRoot(root *os.Root, cleanRel string) error {
	parts := strings.Split(filepath.ToSlash(cleanRel), "/")
	for i := range parts {
		prefix := filepath.FromSlash(strings.Join(parts[:i+1], "/"))
		info, err := root.Lstat(prefix)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrNotRegularFile
		}
	}
	return nil
}

// ClassifyFile inspects path and classifies how it should be opened in the editor,
// aligning with thinkly-fast/src/files/classify.rs.
// Opens once with O_NONBLOCK and verifies regular-file mode on the opened descriptor
// so a TOCTOU swap to a FIFO/device never blocks the UI thread.
func ClassifyFile(path string) (model.ClassifiedFile, error) {
	cf, _, _, err := ClassifyFileWithInfo(path)
	return cf, err
}

// ClassifyFileWithInfo classifies path from a single non-blocking open descriptor
// and also returns the opened file's FileInfo and stable cross-restart identity token.
func ClassifyFileWithInfo(path string) (model.ClassifiedFile, os.FileInfo, string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|oNonBlockFlag, 0)
	if err != nil {
		return model.ClassifiedFile{}, nil, "", fmt.Errorf("%s: %w", theme.Tr("无法读取", "Cannot read"), err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return model.ClassifiedFile{}, nil, "", fmt.Errorf("%s: %w", theme.Tr("无法读取", "Cannot read"), err)
	}
	id := FileIdentityToken(info, f)
	cf, err := ClassifyFileHandle(path, f, info)
	if err != nil {
		return model.ClassifiedFile{}, nil, "", err
	}
	return cf, info, id, nil
}

// ClassifyFileInRoot opens and classifies confineRel strictly inside confineRoot via os.Root,
// verifying both the root directory identity and the target regular file identity.
func ClassifyFileInRoot(confineRoot, confineRel string, expectedRootInfo os.FileInfo, expectedRootID string, expectedFileInfo os.FileInfo, expectedFileID string) (cf model.ClassifiedFile, fInfo os.FileInfo, fID string, rInfo os.FileInfo, rID string, err error) {
	return inspectFileInRoot(confineRoot, confineRel, expectedRootInfo, expectedRootID, expectedFileInfo, expectedFileID, ClassifyFileHandle)
}

// VerifyFileInRoot checks a restored tab against its original root and file
// without reading the contents. Activation repeats the identity checks on
// the descriptor used to classify and read the file.
func VerifyFileInRoot(binding model.PersistedTabBinding) (model.VerifiedFileTarget, error) {
	if binding.RootIdentity == "" || binding.FileIdentity == "" {
		return model.VerifiedFileTarget{}, errors.New("missing persisted file identity")
	}
	_, info, id, rootInfo, rootID, err := inspectFileInRoot(binding.ConfineRoot, binding.ConfineRel, nil, binding.RootIdentity, nil, binding.FileIdentity, nil)
	if err != nil {
		return model.VerifiedFileTarget{}, err
	}
	return model.VerifiedFileTarget{
		AbsPath:     filepath.Join(binding.ConfineRoot, binding.ConfineRel),
		ConfineRoot: binding.ConfineRoot, ConfineRel: binding.ConfineRel,
		ConfineRootInfo: rootInfo, FileInfo: info,
		RootIdentity: rootID, FileIdentity: id, EnforceIdentity: true,
	}, nil
}

type classifyHandle func(string, *os.File, os.FileInfo) (model.ClassifiedFile, error)

func inspectFileInRoot(confineRoot, confineRel string, expectedRootInfo os.FileInfo, expectedRootID string, expectedFileInfo os.FileInfo, expectedFileID string, classify classifyHandle) (cf model.ClassifiedFile, fInfo os.FileInfo, fID string, rInfo os.FileInfo, rID string, err error) {
	if strings.TrimSpace(confineRoot) == "" {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("无效的受限目录", "Invalid confined directory"))
	}
	cleanRel := filepath.Clean(confineRel)
	if cleanRel == "." || !filepath.IsLocal(cleanRel) {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("目标路径超出允许范围", "Target path escapes allowed directory"))
	}
	root, err := os.OpenRoot(confineRoot)
	if err != nil {
		return model.ClassifiedFile{}, nil, "", nil, "", err
	}
	defer func() { _ = root.Close() }()

	rInfo, rID, err = RootDirIdentityToken(root)
	if err != nil {
		return model.ClassifiedFile{}, nil, "", nil, "", err
	}
	if expectedRootInfo != nil && !os.SameFile(rInfo, expectedRootInfo) {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("受限目录身份已变化", "Confined root directory identity changed"))
	}
	if expectedRootID != "" && rID != expectedRootID {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("受限目录身份已变化", "Confined root directory identity changed"))
	}
	if err = verifyNoSymlinkPathInRoot(root, cleanRel); err != nil {
		return model.ClassifiedFile{}, nil, "", nil, "", err
	}
	linfo, err := root.Lstat(cleanRel)
	if err != nil {
		return model.ClassifiedFile{}, nil, "", nil, "", err
	}
	if !linfo.Mode().IsRegular() {
		return model.ClassifiedFile{}, nil, "", nil, "", ErrNotRegularFile
	}
	f, fInfo, err := OpenRootRegularNonBlockNoFollow(root, cleanRel)
	if err != nil {
		return model.ClassifiedFile{}, nil, "", nil, "", err
	}
	defer func() { _ = f.Close() }()

	if !os.SameFile(linfo, fInfo) {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("目标文件身份已变化", "Target file identity changed"))
	}
	fID = FileIdentityToken(fInfo, f)
	if expectedFileInfo != nil && !os.SameFile(fInfo, expectedFileInfo) {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("目标文件身份已变化", "Target file identity changed"))
	}
	if expectedFileID != "" && fID != expectedFileID {
		return model.ClassifiedFile{}, nil, "", nil, "", errors.New(theme.Tr("目标文件身份已变化", "Target file identity changed"))
	}
	if classify != nil {
		cf, err = classify(filepath.Join(confineRoot, cleanRel), f, fInfo)
		if err != nil {
			return model.ClassifiedFile{}, nil, "", nil, "", err
		}
	}
	return cf, fInfo, fID, rInfo, rID, nil
}

// ClassifyFileHandle classifies an already-opened file descriptor without re-opening
// path from disk. Preview reads are bounded. Text must be read in full.
func ClassifyFileHandle(path string, f *os.File, info os.FileInfo) (model.ClassifiedFile, error) {
	if f == nil || info == nil {
		return model.ClassifiedFile{}, errors.New("missing file handle")
	}
	if !info.Mode().IsRegular() {
		return model.ClassifiedFile{
			Kind:   model.OpenKindBlocked,
			Reason: theme.Tr("此文件类型暂不支持", "This file type is not supported"),
		}, nil
	}

	rawSize := info.Size()
	if spec, ok := MatchPath(path); ok && spec.RendererKind == RendererPluginViewer {
		return model.ClassifiedFile{
			Kind:    model.OpenKindPreview,
			RawSize: rawSize,
		}, nil
	}
	if IsVideoPath(path) || IsAudioPath(path) || IsPDFPath(path) {
		return model.ClassifiedFile{
			Kind:    model.OpenKindPreview,
			RawSize: rawSize,
		}, nil
	}
	if isOfficePath(path) {
		data, err := io.ReadAll(io.LimitReader(f, PreviewLimit+1))
		if err != nil {
			return model.ClassifiedFile{}, err
		}
		return classifyOffice(data, rawSize), nil
	}

	if IsImagePath(path) && !IsSVGPath(path) {
		if rawSize <= eagerImagePreviewBytes && !IsAnimatedImagePath(path) {
			data, err := io.ReadAll(io.LimitReader(f, eagerImagePreviewBytes+1))
			if err != nil {
				return model.ClassifiedFile{}, fmt.Errorf("%s: %w", theme.Tr("无法读取", "Cannot read"), err)
			}
			if int64(len(data)) > eagerImagePreviewBytes {
				size := int64(len(data))
				if fi, sErr := f.Stat(); sErr == nil && fi.Size() > size {
					size = fi.Size()
				}
				return model.ClassifiedFile{
					Kind:    model.OpenKindPreview,
					RawSize: size,
				}, nil
			}
			return model.ClassifiedFile{
				Kind:         model.OpenKindPreview,
				PreviewBytes: data,
				RawSize:      int64(len(data)),
			}, nil
		}
		return model.ClassifiedFile{
			Kind:    model.OpenKindPreview,
			RawSize: rawSize,
		}, nil
	}

	// Reject an obvious binary before allocating space for a large file.
	if rawSize > RichTextBytes {
		var head [sniffBytes]byte
		if _, err := f.ReadAt(head[:], 0); err != nil {
			return model.ClassifiedFile{}, err
		}
		if binarySourcePrefix(head[:], rawSize) {
			return model.ClassifiedFile{Kind: model.OpenKindBlocked, RawSize: rawSize, Reason: theme.Tr("包含二进制内容", "File contains binary data")}, nil
		}
	}
	data, err := readFileSnapshot(f, info)
	if err != nil {
		return model.ClassifiedFile{}, fmt.Errorf("%s: %w", theme.Tr("无法读取", "Cannot read"), err)
	}
	return classifyBytes(path, data), nil
}

// readFileSnapshot uses the already verified descriptor. A short read, growth
// or change during the read must never turn a prefix into an editable document.
func readFileSnapshot(f *os.File, info os.FileInfo) ([]byte, error) {
	if info.Size() < 0 || int64(int(info.Size())) != info.Size() {
		return nil, errors.New(theme.Tr("内存地址空间不足", "File exceeds addressable memory"))
	}
	data := make([]byte, int(info.Size()))
	for off := 0; off < len(data); {
		n, err := f.ReadAt(data[off:off+min(256<<10, len(data)-off)], int64(off))
		if err != nil {
			return nil, err
		}
		off += n
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, after) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, errors.New(theme.Tr("读取时文件已变化，请重新打开", "File changed while reading. Reopen it."))
	}
	return data, nil
}

// ownedText consumes private snapshot bytes that will never be mutated again.
// Avoid keeping a second file-sized copy just to turn the bytes into a string.
func ownedText(data []byte) string {
	return unsafe.String(unsafe.SliceData(data), len(data))
}

func readVerifiedNote(f *os.File, info os.FileInfo) (string, int64, error) {
	data, err := readFileSnapshot(f, info)
	if err != nil {
		return "", 0, err
	}
	if !utf8.Valid(data) {
		return "", 0, errors.New(theme.Tr("不是有效的 UTF-8", "Not valid UTF-8"))
	}
	if hasBinaryControls(data) {
		return "", 0, errors.New(theme.Tr("包含二进制内容", "File contains binary data"))
	}
	return ownedText(data), fingerprintBytes(data), nil
}

// ClassifyBytes owns a private snapshot even if the caller reuses data.
func ClassifyBytes(path string, data []byte) model.ClassifiedFile {
	return classifyBytes(path, bytes.Clone(data))
}

func ClassifyNotebookNote(root *os.Root, name string) (model.ClassifiedFile, os.FileInfo, error) {
	expected, err := root.Lstat(name)
	if err != nil {
		return model.ClassifiedFile{}, nil, err
	}
	if !expected.Mode().IsRegular() {
		return model.ClassifiedFile{}, nil, errors.New("notebook note must be a regular file")
	}
	file, err := root.OpenFile(name, os.O_RDONLY|oNonBlockFlag, 0)
	if err != nil {
		return model.ClassifiedFile{}, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return model.ClassifiedFile{}, nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(expected, info) {
		return model.ClassifiedFile{}, nil, errors.New("notebook note changed while opening")
	}
	cf, err := ClassifyFileHandle(name, file, info)
	return cf, info, err
}

func isOfficePath(path string) bool {
	switch extOf(path) {
	case "xls", "xlsx", "doc", "docx", "ppt", "pptx":
		return true
	}
	return false
}

func classifyOffice(data []byte, size int64) model.ClassifiedFile {
	if size > PreviewLimit || int64(len(data)) > PreviewLimit {
		return model.ClassifiedFile{Kind: model.OpenKindBlocked, RawSize: size,
			Reason: theme.Tr("Office 文件超过 16 MiB，请用默认应用打开。", "This Office file exceeds 16 MiB. Open it in the default app.")}
	}
	return model.ClassifiedFile{Kind: model.OpenKindPreview, PreviewBytes: data, RawSize: size}
}

func classifyBytes(path string, data []byte) model.ClassifiedFile {
	rawSize := int64(len(data))
	if spec, ok := MatchPath(path); ok && spec.RendererKind == RendererPluginViewer {
		return model.ClassifiedFile{
			Kind:    model.OpenKindPreview,
			RawSize: rawSize,
		}
	}
	if isOfficePath(path) {
		return classifyOffice(data, rawSize)
	}
	markdown := IsMarkdown(filepath.Base(path))
	if markdown && utf8.Valid(data) && !hasBinaryControls(data) {
		text := ownedText(data)
		if !PreferSourceEditor(text) {
			return model.ClassifiedFile{Kind: model.OpenKindMarkdown, Text: text, RawSize: rawSize}
		}
	}
	return classifySource(path, data, nil)
}

func classifySource(path string, data []byte, forced *model.TextEncoding) model.ClassifiedFile {
	rawSize := int64(len(data))
	svg, html := IsSVGPath(path), IsHTMLPath(path)
	src, uncertain, errMsg := decodeSource(path, data, svg, forced)
	if uncertain || forced != nil && errMsg != "" {
		return model.ClassifiedFile{Kind: model.OpenKindBlocked, Reason: errMsg, RawSize: rawSize, UncertainEncoding: uncertain}
	}
	if errMsg != "" {
		if (svg || html) && rawSize <= RichTextBytes {
			cf := model.ClassifiedFile{Kind: model.OpenKindPreview, RawSize: rawSize}
			if svg {
				cf.PreviewBytes = data
			}
			return cf
		}
		if !IsMarkdown(path) && !knownTextExts[extOf(path)] {
			errMsg = theme.Tr("此文件类型暂不支持", "This file type is not supported")
		}
		return model.ClassifiedFile{Kind: model.OpenKindBlocked, Reason: errMsg, RawSize: rawSize}
	}
	src.Lightweight = rawSize > RichTextBytes || PreferSourceEditor(src.Text)
	kind := model.OpenKindSource
	if src.Lightweight {
		src.Highlight, src.HTML, src.SVG = false, false, false
	} else if svg {
		kind = model.OpenKindPreview
	}
	return model.ClassifiedFile{Kind: kind, Source: &src, RawSize: rawSize}
}

// IsEditableMarkdown includes notes displayed as lossless, editable source.
func IsEditableMarkdown(path string, cf model.ClassifiedFile) bool {
	return IsMarkdown(path) && (cf.Kind == model.OpenKindMarkdown ||
		(cf.Kind == model.OpenKindSource && cf.Source != nil && !cf.Source.BinaryPlist && !cf.Source.ReadOnly))
}

func decodeSource(path string, data []byte, svg bool, forced *model.TextEncoding) (model.SourceFile, bool, string) {
	if !svg && !IsMarkdown(path) && IsBinaryPlist(data) {
		xmlText, err := DecodeBinaryPlist(data)
		if err != nil {
			return model.SourceFile{}, false, theme.Tr("无法解析二进制 Plist 文件", "Failed to decode binary plist")
		}
		lang := LanguageTagForPath(path)
		if lang == "plaintext" {
			lang = "xml"
		}
		return model.SourceFile{
			Text:            xmlText,
			BinaryPlist:     true,
			DiskFingerprint: fingerprintBytes(data),
			Language:        lang,
			Highlight:       len(xmlText) <= HighlightLimit,
		}, false, ""
	}
	src, uncertain, errMsg := decodeText(data, forced)
	if errMsg != "" {
		return model.SourceFile{}, uncertain, errMsg
	}
	src.DiskFingerprint = fingerprintBytes(data)
	src.Language = LanguageTagForPath(path)
	src.Highlight = len(src.Text) <= HighlightLimit
	src.HTML, src.SVG = IsHTMLPath(path), svg
	return src, false, ""
}

// PreferSourceEditor keeps expensive block parsing and previews off the
// critical path. A long logical line is rendered in pieces without inserting LF.
func PreferSourceEditor(text string) bool {
	if len(text) > RichTextBytes {
		return true
	}
	for len(text) > RichLineBytes {
		end := strings.IndexAny(text[:RichLineBytes+1], "\r\n")
		if end < 0 {
			return true
		}
		text = text[end+1:]
	}
	return false
}

func hasBinaryControls(data []byte) bool {
	for _, b := range data {
		if b == 0 || (b < 0x20 && b != '\t' && b != '\n' && b != '\r') {
			return true
		}
	}
	return false
}
