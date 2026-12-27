package editor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"block/internal/blockview"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type blockPreviewState struct {
	renderers map[string]blockview.Renderer
	layouts   map[string]string
	remote    func(context.Context, string, int) *blockview.View
	decode    func(context.Context, []byte) ui.ImageSource
	scrolling bool
	entries   map[string]*previewEntry
	access    uint64
}

type previewEntry struct {
	lastUsed uint64
	frame    uint64
	shown    bool
	retryAt  time.Time
	done     chan struct{}
	view     *blockview.View
	image    ui.ImageSource
}

func (s *Session) SetBlockRenderers(renderers map[string]blockview.Renderer) {
	if s.blockViews.remote == nil {
		s.blockViews.renderers = renderers
	}
}

func (s *Session) SetRemoteBlocks(cat blockview.Catalog, fetch func(context.Context, string) []byte) {
	s.SetRemoteViews(func(ctx context.Context, key string, limit int) *blockview.View {
		raw := fetch(ctx, key)
		var v blockview.View
		if len(raw) > limit || json.Unmarshal(raw, &v) != nil {
			return nil
		}
		return &v
	}, nil)
	s.UpdateRemoteCatalog(cat)
}

// SetRemoteViews starts a new invitation. A browser can unpack and decode
// authenticated previews in a worker instead of blocking the WASM event loop.
func (s *Session) SetRemoteViews(fetch func(context.Context, string, int) *blockview.View, decode func(context.Context, []byte) ui.ImageSource) {
	s.clipboard = clipboardState{}
	s.blockViews = blockPreviewState{remote: fetch, decode: decode}
}

// A catalog can arrive after the first previews. Renderer IDs already key
// their own results, so keep the current note's images and in-flight loads.
func (s *Session) UpdateRemoteCatalog(cat blockview.Catalog) {
	fetch := s.blockViews.remote
	renderers := map[string]blockview.Renderer{}
	for lang, id := range cat.Languages {
		renderers[lang] = blockview.Renderer{ID: id, Render: func(ctx context.Context, code string) *blockview.View {
			return blockview.ValidatePluginView(fetch(ctx, blockview.CodeKey(lang, code), 2<<20), code)
		}}
	}
	s.blockViews.renderers, s.blockViews.layouts = renderers, cat.Layouts
	// A reconnect can make previously unavailable assets accessible again.
	for key, e := range s.blockViews.entries {
		select {
		case <-e.done:
			if e.view == nil {
				delete(s.blockViews.entries, key)
			}
		default:
		}
	}
}

func (s *Session) sharedLayout(code string) mindmap.LayoutMode {
	if len(s.blockViews.layouts) != 0 {
		if layout := mindmap.LayoutMode(s.blockViews.layouts[blockview.CodeKey("mindmap", code)]); layout.Valid() {
			return layout
		}
	}
	return mindmap.LayoutRight
}

// Render off the UI thread and publish immutable results to the next frame.
var blockRenderSlots = make(chan struct{}, 3)

func (s *Session) lookupPreview(key string, native bool, load func(context.Context) *blockview.View) *previewEntry {
	s.blockViews.access++
	entries := s.blockViews.entries
	if e := entries[key]; e != nil {
		e.lastUsed, e.frame = s.blockViews.access, s.imageFrameGen
		select {
		case <-e.done:
			if e.view != nil {
				// Keep the mounted placeholder stable during a gesture. Never hide
				// a preview that's already on screen when scrolling starts.
				if !e.shown && s.blockViews.scrolling {
					return nil
				}
				e.shown = true
				return e
			}
			if e.retryAt.IsZero() || time.Now().Before(e.retryAt) {
				return nil
			}
		default:
			return nil
		}
	}
	if entries == nil {
		entries = make(map[string]*previewEntry)
		s.blockViews.entries = entries
	}
	if !native {
		select {
		case blockRenderSlots <- struct{}{}:
		default:
			return nil
		}
	}
	s.trimPreviews()
	entry := &previewEntry{done: make(chan struct{}), lastUsed: s.blockViews.access, frame: s.imageFrameGen}
	entries[key] = entry
	if native {
		// Native fields must stay mounted between keystrokes. Only the bounded
		// host-only text projector runs here, never JS, network or image work.
		entry.view = load(context.Background())
		close(entry.done)
		if entry.view == nil {
			return nil
		}
		entry.shown = true
		return entry
	}
	remote, decode := s.blockViews.remote != nil, s.blockViews.decode
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		entry.view = load(ctx)
		if v := entry.view; v != nil {
			if v.SVG != "" && blockview.StaticSVG(v.SVG) {
				entry.image, _ = parseLocalSVG([]byte(v.SVG))
			} else if len(v.Image) > 0 {
				if decode != nil && v.Mime != "image/svg+xml" {
					entry.image = decode(ctx, v.Image)
				} else {
					entry.image, _ = decodeEditorImage(v.Image, "", v.Mime)
				}
			}
			v.Image = nil
			v.SVG = ""
			if entry.image == nil && len(v.Rows) == 0 {
				entry.view = nil
			}
		}
		if entry.view == nil && remote {
			entry.retryAt = time.Now().Add(20 * time.Second)
		}
		close(entry.done)
		<-blockRenderSlots
		s.requestRedraw()
	}()
	return nil
}

// A count limit alone can retain gigabytes of decoded pixels in WASM.
// Keep in-flight work and both sides of a frame transition pinned.
func (s *Session) trimPreviews() {
	entries := s.blockViews.entries
	limit := maxSessionImagePixels
	if s.blockViews.decode != nil {
		limit = 32 << 20
	}
	for {
		var oldest string
		pixels := 0
		for id, e := range entries {
			select {
			case <-e.done:
				if e.image != nil {
					w, h := ui.ImageSize(e.image)
					pixels += int(w * h)
				}
				if e.frame+1 < s.imageFrameGen && (oldest == "" || e.lastUsed < entries[oldest].lastUsed) {
					oldest = id
				}
			default:
			}
		}
		if oldest == "" || (len(entries) < maxSessionCachedImages && pixels < limit) {
			return
		}
		delete(entries, oldest)
	}
}

func (s *Session) pluginPreview(lang, code string) *previewEntry {
	r := s.blockViews.renderers[lang]
	if r.Render == nil || len(code) > blockview.MaxCode || code == "" {
		return nil
	}
	return s.lookupPreview(r.ID+blockview.CodeKey(lang, code), r.NativeTitle != "", func(ctx context.Context) *blockview.View { return r.Render(ctx, code) })
}

func remoteImageKey(src string) string {
	if isDataImageURI(src) {
		return src // already in memory, avoid rehashing a large inline URL every frame
	}
	return blockview.AssetKey(src)
}

// Pending includes previews queued for a slot or waiting for scroll to settle.
func (s *Session) remoteImagePending(src string) bool {
	if e := s.blockViews.entries[remoteImageKey(src)]; e != nil {
		select {
		case <-e.done:
			return e.view != nil
		default:
		}
	}
	return true
}

func (s *Session) remoteImage(src string) (ui.ImageSource, bool) {
	fetch := s.blockViews.remote
	key := remoteImageKey(src)
	e := s.lookupPreview(key, false, func(ctx context.Context) *blockview.View {
		if isDataImageURI(src) {
			raw, mime, err := decodeDataURIImageBytes(src)
			if err != nil {
				return nil
			}
			return &blockview.View{Image: raw, Mime: mime}
		}
		v := fetch(ctx, key, 10<<20)
		if v != nil {
			v.Rows, v.File, v.Nodes = nil, nil, nil
		}
		return v
	})
	if e == nil {
		return nil, false
	}
	if w, h := ui.ImageSize(e.image); w > 0 && h > 0 {
		s.imageMu.Lock()
		if s.imageAspect == nil {
			s.imageAspect = make(map[string]float32)
		}
		s.imageAspect[src] = h / w
		s.imageMu.Unlock()
	}
	return e.image, e.image != nil
}

func (s *Session) renderPluginPreview(c *ui.Context, idx int, b *model.Block, e *previewEntry, readOnly bool) {
	v := e.view
	pal := theme.Ocean()
	now := time.Now()
	previewPeers := s.collabCodePreviewPeers(idx, b)
	linePeers := make(map[int][]CollabPeerOverlay)
	for _, pp := range previewPeers {
		if pp.hasOff && pp.line > 0 {
			linePeers[pp.line] = append(linePeers[pp.line], pp.peer)
		}
	}
	wrap := ui.Column(c.Key(fmt.Sprintf("plugin-preview-%d", b.ID))).FillWidth().Gap(s.scale(8))
	bui.DisableContextMenu(wrap)
	wrap.Children(func() {
		if v.Title != "" {
			ui.Text(c, v.Title).FontSize(s.scale(theme.FontEditor)).FontWeight(theme.WeightTitle).TextColor(pal.Text).FillWidth()
		}
		if e.image != nil {
			ui.Image(c, e.image).FillWidth()
		}
		lines := strings.Split(b.Code, "\n")
		for i, row := range v.Rows {
			id := fmt.Sprintf("preview-row-%d-%d", b.ID, i)
			rowPeers := linePeers[row.Line]
			if row.Task {
				if row.Line < 1 || row.Line > len(lines) {
					continue
				}
				line := lines[row.Line-1]
				m := blockview.TaskPattern.FindStringSubmatchIndex(line)
				if m == nil {
					continue
				}
				checked := line[m[4]] != ' '
				taskWrap := ui.Row(c.Key(id+"-wrap")).FillWidth().AlignItems(ui.Center).Padding(theme.Space2, theme.Space4)
				if len(rowPeers) > 0 {
					taskWrap.DrawOver(func(p *ui.Painter, r ui.Rect) {
						paintCollabPreviewRow(p, r, rowPeers, pal, now)
					})
				}
				taskWrap.Children(func() {
					if bui.Checkbox(c, id, row.Label, &checked, readOnly) && !readOnly {
						mark := " "
						if checked {
							mark = "x"
						}
						lines[row.Line-1] = line[:m[4]] + mark + line[m[5]:]
						s.applyBlockTextEdit(idx, strings.Join(lines, "\n"), 0)
					}
				})
				continue
			}
			el := ui.Row(c.Key(id)).FillWidth().AlignItems(ui.Center).Gap(theme.Space8).Padding(theme.Space2, theme.Space4)
			if len(rowPeers) > 0 {
				el.DrawOver(func(p *ui.Painter, r ui.Rect) {
					paintCollabPreviewRow(p, r, rowPeers, pal, now)
				})
			}
			if row.ValueStart > 0 && row.Line > 0 && row.Line <= len(lines) && !readOnly {
				line := lines[row.Line-1]
				el.Children(func() {
					ui.Text(c, row.Label).FontSize(s.scale(theme.FontBody)).TextColor(pal.Text).Shrink(1).MinWidth(0)
					value := row.Value
					frame, in := bui.TextInput(c, &value, bui.TextInputOptions{ID: id + "-field", Label: row.Label})
					frame.Grow(1).Shrink(1).MinWidth(0)
					if in.Focused() {
						s.frameTabChildFocused = true
					}
					if in.Changed() && value != row.Value && row.ValueStart <= len(line) {
						lines[row.Line-1] = line[:row.ValueStart] + value
						off := len([]rune(strings.Join(lines[:row.Line], "\n")))
						s.applyBlockTextEdit(idx, strings.Join(lines, "\n"), off)
					}
				})
				continue
			}
			if row.Line > 0 && !readOnly {
				el.Cursor(ui.CursorPointer)
			}
			el.Children(func() {
				ui.Text(c, row.Label).FontSize(s.scale(theme.FontBody)).TextColor(pal.Text).Grow(1).Shrink(1).MinWidth(0)
				value := row.Value
				if row.Line > 0 && row.Line <= len(lines) && value == "" && row.ValueStart == 0 {
					value = lines[row.Line-1]
				}
				if value != "" && (value != row.Label || row.ValueStart > 0) {
					ui.Text(c, value).FontSize(s.scale(theme.FontBody)).TextColor(pal.TextSecondary).Shrink(1).MinWidth(0)
				}
			})
			if row.Line > 0 && row.Line <= len(lines) && !readOnly && el.Clicked() {
				b.ShowSource = true
				s.persistCodeShowSource()
				off := len([]rune(strings.Join(lines[:row.Line], "\n")))
				s.selHead = Position{Block: idx, Offset: off}
				s.selAnchor = s.selHead
				s.notifyFocusBlock(idx)
				s.selSyncPending = true
			}
		}
	})
}
