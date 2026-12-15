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
	remote    func(context.Context, string) []byte
	entries   map[string]*previewEntry
	access    uint64
}

type previewEntry struct {
	lastUsed uint64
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
	renderers := map[string]blockview.Renderer{}
	for lang, id := range cat.Languages {
		renderers[lang] = blockview.Renderer{ID: id, Render: func(ctx context.Context, code string) *blockview.View {
			return blockview.PluginView(fetch(ctx, blockview.CodeKey(lang, code)), code)
		}}
	}
	s.blockViews = blockPreviewState{remote: fetch, renderers: renderers, layouts: cat.Layouts}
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

func (s *Session) lookupPreview(key string, load func(context.Context) *blockview.View) *previewEntry {
	s.blockViews.access++
	entries := s.blockViews.entries
	if e := entries[key]; e != nil {
		e.lastUsed = s.blockViews.access
		select {
		case <-e.done:
			if e.view != nil {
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
	select {
	case blockRenderSlots <- struct{}{}:
	default:
		return nil
	}
	if len(entries) >= 64 {
		var oldest string
		for id, e := range entries {
			if oldest == "" || e.lastUsed < entries[oldest].lastUsed {
				oldest = id
			}
		}
		delete(entries, oldest)
	}
	entry := &previewEntry{done: make(chan struct{}), lastUsed: s.blockViews.access}
	entries[key] = entry
	remote := s.blockViews.remote != nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		entry.view = load(ctx)
		if v := entry.view; v != nil {
			if v.SVG != "" && blockview.StaticSVG(v.SVG) {
				entry.image, _ = parseLocalSVG([]byte(v.SVG))
			} else if len(v.Image) > 0 {
				entry.image, _ = decodeEditorImage(v.Image, "", v.Mime)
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

func (s *Session) pluginPreview(lang, code string) *previewEntry {
	r := s.blockViews.renderers[lang]
	if r.Render == nil || len(code) > blockview.MaxCode || code == "" {
		return nil
	}
	return s.lookupPreview(r.ID+blockview.CodeKey(lang, code), func(ctx context.Context) *blockview.View { return r.Render(ctx, code) })
}

func (s *Session) remoteImage(src string) (ui.ImageSource, bool) {
	fetch := s.blockViews.remote
	key := blockview.AssetKey(src)
	e := s.lookupPreview(key, func(ctx context.Context) *blockview.View {
		var v blockview.View
		if json.Unmarshal(fetch(ctx, key), &v) != nil {
			return nil
		}
		v.Rows = nil
		return &v
	})
	if e == nil {
		return nil, false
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
				taskWrap := ui.Row(c.Key(id + "-wrap")).FillWidth().AlignItems(ui.Center).Padding(theme.Space2, theme.Space4)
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
			if row.Line > 0 && !readOnly {
				el.Cursor(ui.CursorPointer)
			}
			el.Children(func() {
				ui.Text(c, row.Label).FontSize(s.scale(theme.FontBody)).TextColor(pal.Text).Grow(1).Shrink(1).MinWidth(0)
				value := row.Value
				if row.Line > 0 && row.Line <= len(lines) && value == "" {
					value = lines[row.Line-1]
				}
				if value != "" && value != row.Label {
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
