package editor

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"block/internal/blockview"
	"block/internal/codepreview"
	"block/internal/markdown"
	"block/internal/media"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
)

// SharedBlocks lives for one invitation. Its allowlist comes from the original
// note and explicit local imports. An edit received over the wire can change a
// diagram, but cannot grant read access to another file on the host.
type SharedBlocks struct {
	dir, root   string
	allowed     sync.Map
	layouts     atomic.Value // immutable map from code digest to host layout
	layoutRev   uint64       // editor thread only
	renderers   func() map[string]blockview.Renderer
	decorations func() []blockview.Decoration
	mu          sync.Mutex
	indexed     string
	blocks      map[string]model.Block
	refs        map[string]bool
	cache       map[string][]byte
	size        int
}

func (s *Session) ShareBlocks(renderers func() map[string]blockview.Renderer, decorations func() []blockview.Decoration) *SharedBlocks {
	b := &SharedBlocks{
		dir: s.mediaDir(), root: s.projectRootDir(), renderers: renderers,
		decorations: decorations, cache: make(map[string][]byte),
	}
	for _, blk := range s.doc.Blocks {
		eachAsset(blk, b.allow)
	}
	s.sharedBlocks = b
	s.publishSharedLayouts()
	return b
}

// Publish the fallback layout for maps without an explicit sheet layout.
// The rendering worker must never access live editor state.
func (s *Session) publishSharedLayouts() {
	if s.sharedBlocks == nil {
		return
	}
	layouts := make(map[string]string)
	for _, blk := range s.doc.Blocks {
		if blk.Kind != model.BlockCode || codepreview.CanonicalLanguage(blk.Language) != "mindmap" || len(blk.Code) > blockview.MaxCode {
			continue
		}
		layout := s.effectiveMindMapConfig().DefaultLayout
		if st := s.mindMapStates[blk.ID]; st != nil && st.Layout != "" {
			layout = st.Layout
		}
		if layout.Valid() && layout != mindmap.LayoutRight {
			layouts[blockview.CodeKey("mindmap", blk.Code)] = string(layout)
		}
	}
	s.sharedBlocks.layoutRev = s.DocRev()
	s.sharedBlocks.layouts.Store(layouts)
}

func eachAsset(b model.Block, fn func(string)) {
	visitAssetRefs(&b, func(ref *string) { fn(*ref) })
}

// Walk only real media and link fields, never identical text in prose or code.
func visitAssetRefs(b *model.Block, fn func(*string)) {
	if b.ImageSrc != "" {
		fn(&b.ImageSrc)
	}
	visit := func(spans []model.Span) {
		for i := range spans {
			sp := &spans[i]
			if sp.ImageSrc != "" {
				fn(&sp.ImageSrc)
			}
			if sp.Link != "" && !strings.Contains(sp.Link, ":") {
				fn(&sp.Link)
			}
		}
	}
	visit(b.Spans)
	if b.Table != nil {
		for _, row := range b.Table.Rows {
			for _, cell := range row {
				visit(cell.Spans)
			}
		}
	}
}

func (b *SharedBlocks) allow(src string) { b.allowed.Store(blockview.AssetKey(src), src) }

// Resolve is invoked on the connection worker, never in the editor frame.
func (b *SharedBlocks) Resolve(ctx context.Context, key, md string) []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	renderers := b.renderers()
	layouts, _ := b.layouts.Load().(map[string]string)
	if key == "catalog" {
		accent := func(dark bool) string {
			color := theme.OceanForMode(dark).Accent
			return fmt.Sprintf("#%02x%02x%02x", color.R, color.G, color.B)
		}
		cat := blockview.Catalog{
			Languages: make(map[string]string), Layouts: layouts, Decorations: b.decorations(),
			LightAccent: accent(false), DarkAccent: accent(true), Zoom: theme.Zoom(),
		}
		for lang, r := range renderers {
			cat.Languages[lang] = blockview.CodeKey(lang, r.ID)
		}
		raw, _ := json.Marshal(cat)
		return raw
	}
	if b.blocks == nil || b.indexed != md {
		b.blocks = make(map[string]model.Block)
		b.refs = make(map[string]bool)
		for _, blk := range markdown.ParseMarkdown(md).Blocks {
			if blk.Kind == model.BlockCode && len(blk.Code) <= blockview.MaxCode {
				lang := codepreview.CanonicalLanguage(blk.Language)
				b.blocks[blockview.CodeKey(lang, blk.Code)] = blk
			}
			eachAsset(blk, func(src string) { b.refs[blockview.AssetKey(src)] = true })
		}
		b.indexed = md
	}
	blk, code := b.blocks[key]
	src, allowed := b.allowed.Load(key)
	if !code && !(allowed && b.refs[key]) {
		return nil
	}
	lang := codepreview.CanonicalLanguage(blk.Language)
	plugin := renderers[lang]
	blk.MindMapLayout = layouts[key]
	cacheKey := key + plugin.ID + blk.MindMapLayout
	if hit := b.cache[cacheKey]; hit != nil {
		return hit
	}
	var v *blockview.View
	if code {
		switch lang {
		case "mindmap":
			v = sharedMindMap(blk)
		case "mermaid":
			if svg := markdown.MermaidSVG(blk.Code); svg != "" {
				v = &blockview.View{SVG: svg, Title: "Mermaid"}
			}
		default:
			if plugin.Render != nil {
				v = plugin.Render(ctx, blk.Code)
			}
		}
	} else {
		v = b.asset(src.(string))
	}
	if v == nil || ctx.Err() != nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > 10<<20 {
		return nil
	}
	if b.size+len(raw) > 24<<20 || len(b.cache) >= 256 {
		clear(b.cache)
		b.size = 0
	}
	b.cache[cacheKey] = raw
	b.size += len(raw)
	return raw
}

func sharedMindMap(blk model.Block) *blockview.View {
	if strings.Count(blk.Code, "\n") > 1500 {
		return nil
	}
	root := mindmap.ParseMarkdown(blk.Code)
	if root == nil {
		return nil
	}
	view := &blockview.View{Title: root.Text, Mime: "image/png"}
	var lines []int
	for i, line := range strings.Split(blk.Code, "\n") {
		if strings.TrimSpace(line) != "" && !mindmap.IsSheetHeader(line) {
			lines = append(lines, i+1)
		}
	}
	// List-only maps have a synthetic center. A multi-topic forest has a
	// non-painted parent. All real topics follow source order in both layouts.
	synthetic := root.DescendantCount()+1 > len(lines) && !root.Virtual
	idx := 0
	rgba, err := mindmap.RenderInteractive(root, mindmap.LayoutMode(blk.MindMapLayout), theme.OceanLight, func(n *mindmap.Node, rect [4]float32) {
		if synthetic && n.Parent == nil || idx >= len(lines) {
			return
		}
		view.Nodes = append(view.Nodes, blockview.Node{Line: lines[idx], Depth: n.Depth, Label: n.Text, Task: n.Task, Rect: rect})
		idx++
	})
	if err != nil {
		return nil
	}
	if idx != len(lines) {
		view.Nodes = nil
	}
	view.Image, err = mindmap.EncodePNG(rgba)
	if err != nil {
		return nil
	}
	return view
}

const maxSharedFile = 7 << 20

func (b *SharedBlocks) asset(src string) *blockview.View {
	var raw []byte
	var err error
	switch {
	case isDataImageURI(src):
		raw, _, err = decodeDataURIImageBytes(src)
	case isRemoteImageSource(src):
		raw, _, _ = peekRemoteImageRaw(src)
	default:
		f, e := openLocalImageFile(b.dir, b.root, src, maxSharedFile)
		if e != nil {
			return nil
		}
		defer f.Close()
		raw, err = media.ReadFile(f, maxSharedFile)
	}
	if err != nil || len(raw) == 0 || len(raw) > maxSharedFile {
		return nil
	}
	if _, format, err := media.ImageConfig(raw); err == nil {
		return &blockview.View{Image: raw, Mime: media.ImageMIME(format)}
	}
	if looksLikeSVG(raw) && blockview.StaticSVG(string(raw)) {
		return &blockview.View{SVG: string(raw)}
	}
	// Only note attachments are downloadable. Ordinary links to other notes,
	// configuration files and arbitrary local documents are not shared.
	rel, err := media.RelativePath(b.dir, src)
	if err != nil || !strings.HasPrefix(filepath.ToSlash(rel), "assets/") {
		return nil
	}
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".pdf", ".txt", ".csv", ".docx", ".xlsx", ".pptx", ".zip", ".mp4", ".webm", ".mp3", ".m4a", ".wav", ".mov":
		return &blockview.View{Title: filepath.Base(rel), File: raw}
	}
	return nil
}
