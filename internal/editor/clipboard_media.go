package editor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"image/png"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"block/internal/blockview"
	"block/internal/media"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Rich selection metadata stays in memory. Other apps receive only a random
// handle alongside the actual files and self-contained HTML.
const clipboardSelection transfer.Format = "application/x-block-selection"

// Local tabs can share the last validated selection. A collaboration guest's
// selection stays inside its own invitation, even in the same process.
var localClipboard atomic.Pointer[clipboardSnapshot]

type clipboardState struct {
	copied  *clipboardSnapshot
	pending string
	cut     func()
	paste   *clipboardTarget
}

type clipboardSnapshot struct {
	token, md, plain string
	rows             [][]model.TableCell
	dir              string
	batch            clipboardBatch
	files            map[string]string // original reference -> validated local file
}

// ClipboardAsset describes one occurrence, in document order. The browser
// resolves only the host-approved digest, never a guest filesystem path.
type ClipboardAsset struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Inline string `json:"inline,omitempty"`
	src    string
	link   bool
}

type clipboardAssets []ClipboardAsset

// ClipboardImageKeys lets a LAN guest start fetching off-screen originals
// when a group of pictures is selected, without serializing the document.
func (s *Session) ClipboardImageKeys() []string {
	if !s.hasMultiBlockSelection() || s.IsLightboxOpen() {
		return nil
	}
	a, b := s.orderedSelection()
	if b.Block-a.Block >= maxImportedFiles {
		return nil
	}
	var keys []string
	for i := a.Block; i <= b.Block; i++ {
		blk := &s.doc.Blocks[i]
		if blk.Kind != model.BlockImage {
			return nil
		}
		if !isDataImageURI(blk.ImageSrc) {
			keys = append(keys, blockview.AssetKey(blk.ImageSrc))
		}
	}
	return keys
}

func (a *clipboardAssets) add(src string, link bool) string {
	item := ClipboardAsset{src: src, link: link}
	if isDataImageURI(src) {
		item.Inline = src
	} else {
		item.Key = blockview.AssetKey(src)
		item.Name = clipboardFilename(src)
	}
	*a = append(*a, item)
	return "block-asset:" + strconv.Itoa(len(*a)-1)
}

func clipboardFilename(src string) string {
	src = stripMediaQueryFragment(src)
	if decoded, err := url.PathUnescape(src); err == nil {
		src = decoded
	}
	return filepath.Base(strings.ReplaceAll(src, `\`, "/"))
}

func clipboardLabel(label, src string) string {
	if label == "" {
		return ""
	}
	path := strings.TrimSpace(label)
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	path = strings.ReplaceAll(path, `\`, "/")
	if label == src || strings.HasPrefix(path, "/") || strings.HasPrefix(path, "assets/") ||
		strings.Contains(path, "/assets/") || strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../") ||
		strings.HasPrefix(strings.ToLower(path), "file:") || (len(path) >= 3 && path[1:3] == ":/") {
		if isDataImageURI(src) {
			return ""
		}
		return clipboardFilename(label)
	}
	return label
}

func clipboardAttachment(link string) bool {
	if link == "" || strings.Contains(link, ":") {
		return false
	}
	rel, err := media.RelativePath(".", stripMediaQueryFragment(link))
	return err == nil && strings.HasPrefix(filepath.ToSlash(rel), "assets/")
}

func clipboardSpanText(spans []model.Span) string {
	var out strings.Builder
	for _, sp := range spans {
		if sp.ImageSrc == "" && !clipboardAttachment(sp.Link) {
			out.WriteString(sp.Text)
		}
	}
	return out.String()
}

func clipboardRowsText(rows [][]model.TableCell) string {
	var lines []string
	for _, row := range rows {
		cols := make([]string, len(row))
		for i, cell := range row {
			cols[i] = sanitizeTableCellTSV(clipboardSpanText(cell.Spans))
		}
		lines = append(lines, strings.Join(cols, "\t"))
	}
	return strings.Join(lines, "\n")
}

func clipboardDocText(doc *model.Doc) string {
	var parts []string
	for _, b := range doc.Blocks {
		var text string
		switch b.Kind {
		case model.BlockImage:
			continue
		case model.BlockTable:
			if b.Table != nil {
				text = clipboardRowsText(b.Table.Rows)
			}
		case model.BlockDivider, model.BlockCode, model.BlockRawHTML:
			text = b.PlainText()
		default:
			text = clipboardSpanText(b.Spans)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// Do not apply a delayed cut or paste to another block, table cell or revision.
type clipboardTarget struct {
	doc                  *model.Doc
	rev                  uint64
	focus                int
	anchor, head         Position
	table, textSelection model.BlockID
	row, col             int
}

func (s *Session) clipboardTarget() clipboardTarget {
	return clipboardTarget{
		doc: s.doc, rev: s.DocRev(), focus: s.focusedBlock,
		anchor: s.selAnchor, head: s.selHead,
		table: s.tableActiveBlock, textSelection: s.tableTextSelBlock,
		row: s.tableActiveRow, col: s.tableActiveCol,
	}
}

func (s *Session) cutAfterCopy(copySelection func() bool, remove func()) bool {
	if s.readOnly || s.IsCollabReadOnly() {
		return copySelection()
	}
	target := s.clipboardTarget()
	cut := func() {
		if !s.readOnly && !s.IsCollabReadOnly() && target == s.clipboardTarget() {
			remove()
		}
	}
	s.clipboard.cut = cut
	defer func() { s.clipboard.cut = nil }()
	if !copySelection() {
		return false
	}
	if s.OnCopySelection == nil && s.clipboard.pending == "" {
		cut()
	}
	return true
}

func (s *Session) writeClipboardContent(svc ui.Services, plain, md, fragment string, assets clipboardAssets, rows [][]model.TableCell) bool {
	s.clipboard.pending, s.clipboard.paste = "", nil
	// Only the browser bridge can acknowledge a rich or file cut on Web.
	if runtime.GOOS == "js" && s.clipboard.cut != nil && s.OnCopySelection == nil {
		return false
	}
	if len(assets) == 0 {
		if s.OnCopySelection != nil {
			return s.OnCopySelection("", plain, md, fragment, nil, s.clipboard.cut)
		}
		var data transfer.Data
		if fragment == "" {
			data = transfer.TextData(plain)
		} else {
			data = transfer.New(transfer.NewItem(
				transfer.Bytes(transfer.Text, []byte(plain)),
				transfer.Bytes(transfer.Markdown, []byte(md)),
				transfer.Bytes(transfer.HTML, []byte(fragment)),
			))
		}
		if !bui.WriteClipboardData(svc, data, s.onNotify) {
			return false
		}
		if s.blockViews.remote == nil {
			localClipboard.Store(nil)
		}
		return true
	}
	if strings.TrimSpace(plain) == "" {
		plain = ""
	}
	snap := &clipboardSnapshot{token: rand.Text(), md: md, plain: plain, rows: rows}
	if s.OnCopySelection != nil {
		// Normalize inline data URIs before passing them to the browser. Only
		// the same raster formats and static SVG accepted by the editor qualify.
		for i, asset := range assets {
			if asset.Inline != "" {
				raw, mime, _ := (clipboardSource{}).material(context.Background(), asset)
				if mime == "" {
					return false
				}
				assets[i].Inline = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
			}
		}
		s.clipboard.copied = snap
		return s.OnCopySelection(snap.token, plain, "", fragment, assets, s.clipboard.cut)
	}
	source := clipboardSource{dir: s.mediaDir(), root: s.projectRootDir(), fetch: s.blockViews.remote}
	write := func(data transfer.Data) bool {
		if len(data.Items()) == 0 {
			snap.batch.discard()
			if s.onNotify != nil {
				s.onNotify(theme.Tr("未能读取全部文件，未复制选区", "Could not read all selected files. Nothing was copied."), "warning")
			}
			return false
		}
		if mygo.App.IsReady() {
			if err := snap.batch.publish(data); err != nil {
				snap.batch.discard()
				if s.onNotify != nil {
					s.onNotify(theme.Tr("写入剪贴板失败，已保留原内容", "Could not write to the clipboard. The original content is unchanged."), "warning")
				}
				return false
			}
		} else if !bui.WriteClipboardData(svc, data, s.onNotify) {
			snap.batch.discard()
			return false
		}
		if source.fetch == nil {
			localClipboard.Store(snap)
		} else {
			s.clipboard.copied = snap
		}
		return true
	}
	if host, ok := s.host.(pathAsyncHost); ok {
		// Keep reads, image conversion, and base64 encoding off the UI thread.
		// A newer command or a closed tab invalidates this particular write.
		s.clipboard.pending = snap.token
		cut := s.clipboard.cut
		go func() {
			data := source.build(snap, fragment, assets)
			host.RunOnMain(func() {
				if s.clipboard.pending != snap.token {
					go snap.batch.discard()
					return
				}
				paste := s.clipboard.paste
				s.clipboard.pending, s.clipboard.paste = "", nil
				if !write(data) || s.readOnly || s.IsCollabReadOnly() {
					return
				}
				current := s.clipboardTarget()
				if cut != nil {
					cut()
				}
				if paste != nil && *paste == current {
					s.pasteMediaSnapshot(snap)
				}
				s.requestRedraw()
			})
		}()
		return true
	}
	return write(source.build(snap, fragment, assets))
}

type clipboardSource struct {
	dir, root string
	fetch     func(context.Context, string, int) *blockview.View
}

// material returns both the validated bytes for rich targets and, for local
// content, an OS file-list entry. File paths are never a text representation.
func (c clipboardSource) material(ctx context.Context, item ClipboardAsset) (raw []byte, mime, path string) {
	src := item.src
	file := clipboardAttachment(src)
	switch {
	case item.Inline != "":
		raw, _, _ = decodeDataURIImageBytes(src)
	case c.fetch != nil:
		if v := c.fetch(ctx, item.Key, 10<<20); v != nil {
			switch {
			case len(v.Image) > 0:
				raw = v.Image
			case v.SVG != "":
				raw = []byte(v.SVG)
			case file:
				raw = v.File
			}
		}
	case isRemoteImageSource(src):
		raw, _, _ = peekRemoteImageRaw(src)
	default:
		ref := stripMediaQueryFragment(src)
		dir := c.dir
		if _, err := media.RelativePath(dir, ref); err != nil {
			var ok bool
			dir, ref, ok = resolveProjectScopedMedia(c.dir, c.root, src)
			if !ok {
				return nil, "", ""
			}
		}
		path, _ = media.LocalTarget(dir, ref)
		if path == "" {
			return nil, "", ""
		}
		// A link to a file is only an attachment inside the note's assets.
		// Never export a symlink to another part of the notebook as a file.
		if file {
			base, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return nil, "", ""
			}
			base, err = filepath.Abs(base)
			if err != nil {
				return nil, "", ""
			}
			rel, err := filepath.Rel(filepath.Join(base, "assets"), path)
			if err != nil || !filepath.IsLocal(rel) {
				return nil, "", ""
			}
		}
		f, info, err := media.OpenLocal(dir, ref, media.MaxImportBytes)
		if err != nil {
			return nil, "", ""
		}
		defer f.Close()
		if info.Size() <= media.MaxImageBytes && info.Size() > 0 {
			raw, err = media.ReadFile(f, media.MaxImageBytes)
			if err != nil {
				return nil, "", ""
			}
		} else if !file && IsSupportedVideoPath(src) {
			// A larger local video needs only its verified file-list entry.
			var head [512]byte
			n, _ := f.ReadAt(head[:], 0)
			file = media.IsVideo(head[:n])
		}
	}
	if _, format, err := media.ImageConfig(raw); err == nil {
		return raw, media.ImageMIME(format), path
	}
	if looksLikeSVG(raw) && blockview.StaticSVG(string(raw)) {
		return raw, "image/svg+xml", path
	}
	if (file || (IsSupportedVideoPath(src) && media.IsVideo(raw))) && (len(raw) > 0 || path != "") {
		mime = "application/octet-stream"
		switch strings.ToLower(filepath.Ext(item.Name)) {
		case ".mp4", ".m4v":
			mime = "video/mp4"
		case ".webm":
			mime = "video/webm"
		case ".mov":
			mime = "video/quicktime"
		case ".pdf":
			mime = "application/pdf"
		case ".m4a":
			mime = "audio/mp4"
		case ".mp3":
			mime = "audio/mpeg"
		case ".wav":
			mime = "audio/wav"
		}
		return raw, mime, path
	}
	return nil, "", ""
}

func (c clipboardSource) build(snap *clipboardSnapshot, fragment string, assets clipboardAssets) transfer.Data {
	token, plain := snap.token, snap.plain
	snap.dir, snap.files = c.dir, make(map[string]string)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	multi := plain == "" && len(assets) > 1 && len(assets) <= maxImportedFiles && !strings.Contains(fragment, "<table")
	var embedded []transfer.Representation
	var pngBytes []byte
	// Leave space for HTML and base64 expansion under the native 64 MiB limit.
	budget := 44 << 20
	var replacements []string
	for i, item := range assets {
		raw, mime, path := c.material(ctx, item)
		if mime == "" {
			return transfer.Data{}
		}
		// Native file lists need a separate file for each occurrence. Use
		// existing files directly, staging just missing and repeated rasters.
		// Only verified originals belong to snap.files for internal paste.
		if multi && !item.link && (path == "" || snap.files[item.src] != "") &&
			strings.HasPrefix(mime, "image/") && mime != "image/svg+xml" {
			if !snap.batch.add(token, raw, mime) {
				return transfer.Data{}
			}
		} else if path != "" {
			snap.batch.paths = append(snap.batch.paths, path)
			snap.files[item.src] = path
		}
		if len(raw) > 0 && len(raw) <= budget {
			budget -= len(raw)
			if path == "" {
				embedded = append(embedded, transfer.Bytes(transfer.Format(mime), raw))
			}
			attr := "src"
			if item.link {
				attr = "href"
			}
			replacements = append(replacements, fmt.Sprintf(`%s="block-asset:%d"`, attr, i), attr+`="data:`+mime+";base64,"+base64.StdEncoding.EncodeToString(raw)+`"`)
		}
		if plain == "" && len(assets) == 1 && strings.HasPrefix(mime, "image/") {
			if mime == "image/png" {
				if path != "" {
					pngBytes = raw
				}
			} else if img, _, _, err := media.DecodeRaster(raw); err == nil {
				var buf bytes.Buffer
				if png.Encode(&buf, img) == nil && buf.Len() <= media.MaxImageBytes {
					pngBytes = buf.Bytes()
				}
			}
		}
	}
	paths := snap.batch.paths
	reps := []transfer.Representation{transfer.Bytes(clipboardSelection, []byte(token))}
	if plain != "" {
		reps = append(reps, transfer.Bytes(transfer.Text, []byte(plain)))
	}
	if len(pngBytes) > 0 {
		reps = append(reps, transfer.Bytes(transfer.PNG, pngBytes))
	}
	if len(replacements) == 2*len(assets) {
		fragment = strings.NewReplacer(replacements...).Replace(fragment)
		reps = append(reps, transfer.Bytes(transfer.HTML, []byte(fragment)))
	} else if len(paths) != len(assets) {
		return transfer.Data{}
	}
	if len(paths) == len(assets) {
		return clipboardFiles(paths, reps, plain == "")
	}
	// Rich selections that cannot be represented as a complete file list
	// still offer each embedded original on multi-item pasteboards.
	snap.batch.discard()
	snap.batch = clipboardBatch{}
	if len(embedded) == len(assets) {
		items := []transfer.Item{transfer.NewItem(append(reps, embedded[0])...)}
		for _, file := range embedded[1:] {
			items = append(items, transfer.NewItem(file))
		}
		return transfer.New(items...)
	}
	return transfer.New(transfer.NewItem(reps...))
}

func (s *Session) pasteCopiedMedia(svc ui.Services) bool {
	if s.clipboard.pending != "" {
		// A fast paste while selecting large files should never paste the
		// previous clipboard contents, even if the copy ends up failing.
		target := s.clipboardTarget()
		s.clipboard.paste = &target
		return true
	}
	clip := s.clipboard.copied
	if s.blockViews.remote == nil && s.OnCopySelection == nil {
		clip = localClipboard.Load()
	}
	if clip == nil {
		return false
	}
	token, err := svc.ReadClipboardData(clipboardSelection).Read(clipboardSelection)
	if err != nil || string(token) != clip.token {
		return false
	}
	return s.pasteMediaSnapshot(clip)
}

// PasteCopiedSelection restores only this web invitation's own copy. A cut
// can release the old text input before the next block takes keyboard focus.
func (s *Session) PasteCopiedSelection(c *ui.Context, token string) bool {
	clip := s.clipboard.copied
	if clip == nil || clip.token != token || s.inlineTitleEditing || (s.HasAnyFocus(c) && !s.HasFocus(c)) {
		return false
	}
	return s.pasteMediaSnapshot(clip)
}

func (s *Session) pasteMediaSnapshot(clip *clipboardSnapshot) bool {
	if s.readOnly || s.IsCollabReadOnly() || s.doc == nil || len(s.doc.Blocks) == 0 {
		return false
	}
	// Literal editors must never receive the private Markdown containing paths.
	if !s.hasMultiBlockSelection() && !s.hasWholeAtomicSelection() && s.focusedBlock >= 0 && s.focusedBlock < len(s.doc.Blocks) {
		if kind := s.doc.Blocks[s.focusedBlock].Kind; kind == model.BlockCode || kind == model.BlockRawHTML {
			s.PasteText(clip.plain)
			return true
		}
	}
	md, rows := clip.md, clip.rows
	if len(clip.files) != 0 && clip.dir != s.mediaDir() {
		// Only paths from our own validated snapshot are eligible for import.
		// Never treat another application's file list as an access grant.
		var ok bool
		md, rows, ok = s.importCopiedMedia(clip)
		if !ok {
			if s.onNotify != nil {
				s.onNotify(theme.Tr("未能导入全部文件，未粘贴选区", "Could not import all files. Nothing was pasted."), "warning")
			}
			return true
		}
	} else if s.sharedBlocks != nil {
		for ref := range clip.files {
			s.sharedBlocks.allow(ref)
		}
	}
	if len(rows) > 0 && s.isTablePasteTarget() {
		if strings.Contains(md, "]:") && s.pasteMarkdownSource(md) {
			return true
		}
		s.pasteTableCellsGrid(rows)
	} else {
		s.PasteText(md)
	}
	return true
}

func (s *Session) importCopiedMedia(clip *clipboardSnapshot) (string, [][]model.TableCell, bool) {
	if s.codec == nil || len(clip.files) > maxImportedFiles {
		return "", nil, false
	}
	var refs, paths []string
	for ref, path := range clip.files {
		refs, paths = append(refs, ref), append(paths, path)
	}
	blocks := s.copyFileAssets(paths, false, false)
	if len(blocks) != len(paths) {
		// copyFileAssets creates unique files. A partial selection will not
		// be inserted, so roll back only those new files from this attempt.
		if len(blocks) != 0 {
			if root, err := s.openAssetRoot(); err == nil {
				defer root.Close()
				for _, b := range blocks {
					eachAsset(b, func(src string) { _ = root.Remove(filepath.Base(src)) })
				}
			}
		}
		return "", nil, false
	}
	replacement := make(map[string]string)
	for i, b := range blocks {
		eachAsset(b, func(src string) {
			replacement[refs[i]] = src
			if s.sharedBlocks != nil {
				s.sharedBlocks.allow(src)
			}
		})
	}
	rewrite := func(ref *string) {
		if src, ok := replacement[*ref]; ok {
			*ref = src
		}
	}
	if len(clip.rows) > 0 {
		grid := (&model.TableData{Rows: clip.rows}).Clone()
		visitAssetRefs(&model.Block{Table: grid}, rewrite)
		var lines []string
		for _, row := range grid.Rows {
			var cells []string
			for _, cell := range row {
				cells = append(cells, serializeInlineBlockMarkdown(cell.Spans, s.codec))
			}
			lines = append(lines, strings.Join(cells, "\t"))
		}
		return strings.Join(lines, "\n"), grid.Rows, true
	}
	doc := s.codec.Parse(clip.md)
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		visitAssetRefs(b, func(ref *string) {
			if replacement[*ref] != "" {
				rewrite(ref)
				b.Dirty, b.CleanSource = true, ""
			}
		})
	}
	return strings.TrimSuffix(s.serializeBlocks(doc.Blocks), "\n"), nil, true
}
