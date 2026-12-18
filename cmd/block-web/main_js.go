//go:build js && wasm

// The invitation page owns transport and browser permissions. All document
// layout, input, undo and block interaction run in the regular Block editor.
package main

import (
	"context"
	"encoding/json"
	"image"
	"path/filepath"
	"strings"
	"syscall/js"
	"time"

	"block/editorkit"
	"block/internal/blockview"
	"block/internal/editor"
	"block/internal/markdown"
	"block/internal/media"
	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type guest struct {
	page         js.Value
	window       *mygo.Window
	kit          *editorkit.Session
	rev          uint64
	source       string
	writable     bool
	target       string
	editing      bool
	activity     string
	anchor, head int
	history      int
	// WebSocket callbacks only enqueue state. Update the live session on
	// the next UI frame, before handling any local input for that frame.
	next                    *string
	lightAccent, darkAccent string
	catalog                 *blockview.Catalog
	resetPreviews           bool
	peers                   []editor.CollabPeerOverlay
	selfID                  string
	jumpPeerID              string
	lastSummaries           string
	actions                 []string
	pastes                  []string
	scroll                  []ui.InputEvent
	previews                map[int]chan []js.Value
	serial                  int
}

func (g *guest) applyAppearance() {
	dark := mygo.Theme.IsDark()
	accent := g.lightAccent
	if dark {
		accent = g.darkAccent
	}
	editorkit.SetAppearance(editorkit.Appearance{Dark: dark, Lang: mygo.App.Locale(), Accent: accent})
}

func main() {
	g := &guest{page: js.Global().Get("blockPage"), anchor: -1, head: -1, history: -1, previews: make(map[int]chan []js.Value)}
	js.Global().Delete("blockPage")
	mygo.App.SetName("Block")
	// MyGo sets the document language at startup. Keep it in sync with the
	// server-rendered controls, including on subsequent appearance changes.
	mygo.App.SetLanguages(js.Global().Get("document").Get("documentElement").Get("lang").String())
	mygo.App.WhenReady(func() {
		g.applyAppearance()
		mygo.Theme.OnUpdated(func() { g.applyAppearance(); g.redraw() })
		editorkit.EnsureFonts()
		g.source = g.page.Call("document").String()
		g.kit = editorkit.New(g.source, editorkit.Options{OnRedraw: g.redraw, OpenURL: func(raw string) { g.page.Call("open", raw) }})
		s := g.kit.Editor()
		doc := js.Global().Get("document")
		// The invitation supplies a display name, never a local path or Markdown block.
		name := doc.Call("getElementById", "title").Get("textContent").String()
		s.SetNotePath(filepath.Base(name + ".md"))
		s.SetCanvasTopPad(0)
		s.SetInlineTitleEnabled(true)
		s.OnOpenLocalLink = func(src string) { g.page.Call("attachment", blockview.AssetKey(src)) }
		s.SetRemoteViews(g.fetch, g.bitmap)
		s.OnCopySelection = func(token, plain, md, fragment string, assets []editor.ClipboardAsset, cutting bool) bool {
			items, err := json.Marshal(assets)
			return err == nil && g.page.Call("copySelection", token, plain, md, fragment, string(items), cutting).Bool()
		}
		s.SetCollabReadOnly(true)
		s.SetOutlineForceNarrow(true)
		g.rev = g.kit.Revision()
		g.window = mygo.NewWindow(mygo.WindowOptions{Title: doc.Get("title").String(), Content: ui.View(g.render)})
		g.page.Call("ready", js.FuncOf(g.receive))
	})
	if err := mygo.App.Run(); err != nil {
		panic(err)
	}
}

func (g *guest) redraw() {
	if g.window != nil {
		g.window.Invalidate()
	}
}

func (g *guest) receive(_ js.Value, args []js.Value) any {
	switch args[0].String() {
	case "document":
		md := args[1].String()
		g.next = &md
	case "access":
		g.writable = args[1].Bool()
		g.target = "" // Refresh the selected image after a reconnect.
		if !g.writable {
			g.actions, g.pastes = nil, nil
		}
	case "peers":
		var peers []editor.CollabPeerOverlay
		if json.Unmarshal([]byte(args[1].String()), &peers) == nil {
			now := time.Now()
			for i := range peers {
				peers[i].LastSeen = now
				if peers[i].Editing {
					peers[i].EditingAt = now
				}
			}
			g.peers = peers
		}
	case "self":
		if len(args) > 1 {
			g.selfID = args[1].String()
		}
	case "jumpPeer":
		if len(args) > 1 {
			g.jumpPeerID = args[1].String()
		}
	case "resetPreviews":
		g.resetPreviews = true
	case "catalog":
		var cat blockview.Catalog
		if json.Unmarshal([]byte(args[1].String()), &cat) == nil {
			g.catalog = &cat
		}
	case "preview", "bitmap":
		id := args[1].Int()
		if ch := g.previews[id]; ch != nil {
			delete(g.previews, id)
			ch <- args[2:]
		}
		return nil
	case "scroll":
		g.scroll = append(g.scroll, ui.InputEvent{Kind: ui.InputScroll, DY: float32(args[1].Float()), Precise: args[2].Bool()})
	case "copyLightbox":
		// Browser copy arrives as a command without an overlay keydown.
		// Send it synchronously while the clipboard event is writable.
		s := g.kit.Editor()
		return s.IsLightboxOpen() && s.CopySelection(ui.Services{})
	case "pasteSelection":
		if g.writable {
			g.pastes = append(g.pastes, args[1].String())
		}
	case "action":
		if g.writable {
			g.actions = append(g.actions, args[1].String())
		}
	}
	g.redraw()
	return nil
}

// Called by the editor's background image and plugin loaders, never by a
// JavaScript event handler. The host resolves the digest against this note.
func (g *guest) request(ctx context.Context, method string, args ...any) []js.Value {
	g.serial++
	id := g.serial
	ch := make(chan []js.Value, 1)
	g.previews[id] = ch
	defer delete(g.previews, id)
	g.page.Call(method, append([]any{id}, args...)...)
	select {
	case data := <-ch:
		return data
	case <-ctx.Done():
		return nil
	}
}

func (g *guest) fetch(ctx context.Context, key string, limit int) *blockview.View {
	args := g.request(ctx, "preview", key, limit > 2<<20)
	if len(args) != 3 || !args[0].Truthy() || args[0].Length() > limit || (args[2].Truthy() && args[2].Int() > limit) {
		return nil
	}
	raw := make([]byte, args[0].Length())
	js.CopyBytesToGo(raw, args[0])
	var v blockview.View
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	if data := args[1]; data.Truthy() {
		if data.Length() > limit || len(v.Image) != 0 {
			return nil
		}
		v.Image = make([]byte, data.Length())
		js.CopyBytesToGo(v.Image, data)
	}
	return &v
}

func (g *guest) bitmap(ctx context.Context, raw []byte) ui.ImageSource {
	cfg, _, err := media.ImageConfig(raw)
	if err != nil {
		return nil
	}
	data := js.Global().Get("Uint8Array").New(len(raw))
	js.CopyBytesToJS(data, raw)
	args := g.request(ctx, "bitmap", data, cfg.Width*cfg.Height)
	if len(args) == 0 {
		return nil
	}
	if !args[0].Truthy() {
		// Older browsers without OffscreenCanvas still display the image.
		if bmp, err := ui.DecodeBitmap(raw); err == nil {
			return bmp
		}
		return nil
	}
	w, h := args[1].Int(), args[2].Int()
	if !media.ImageSizeOK(w, h) || w*h != cfg.Width*cfg.Height || args[0].Length() != 4*w*h {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	js.CopyBytesToGo(img.Pix, args[0])
	return ui.NewBitmap(img)
}

func (g *guest) render(c *ui.Context) {
	s := g.kit.Editor()
	if g.resetPreviews {
		s.SetRemoteViews(g.fetch, g.bitmap)
		g.resetPreviews = false
	}
	if md := g.next; md != nil {
		g.next = nil
		if *md != g.source {
			g.source = *md
			s.ApplyCollabRemoteDoc(markdown.ParseMarkdown(*md), *md)
			g.rev = g.kit.Revision()
		}
	}
	if g.catalog != nil {
		g.lightAccent, g.darkAccent = g.catalog.LightAccent, g.catalog.DarkAccent
		g.applyAppearance()
		if g.catalog.Zoom > 0 {
			theme.SetZoom(g.catalog.Zoom)
		}
		s.UpdateRemoteCatalog(*g.catalog)
		s.SetBlockDecorators(editor.BlockDecorators(g.catalog.Decorations))
		g.catalog = nil
	}
	if g.selfID != "" {
		s.SetCollabLocalClientID(g.selfID)
	}
	if g.peers != nil {
		s.SetCollabPeers(g.peers)
		g.peers = nil
	}
	if g.jumpPeerID != "" {
		s.JumpToCollabPeer(g.jumpPeerID)
		g.jumpPeerID = ""
	}
	s.SetCollabReadOnly(!g.writable)
	for _, ev := range g.scroll {
		s.ForwardDocumentScroll(ev)
	}
	g.scroll = g.scroll[:0]
	for _, action := range g.actions {
		switch action {
		case "undo":
			s.Undo()
		case "redo":
			s.Redo()
		case "bold":
			s.ToggleMarkOnSelection(model.MarkBold)
		case "heading":
			s.SetSelectionBlockKind(model.BlockHeading2, true)
		case "list":
			s.SetSelectionBlockKind(model.BlockBullet, true)
		case "task":
			s.SetSelectionBlockKind(model.BlockTodo, true)
		}
		s.EnsureEditorFocus()
	}
	g.actions = nil
	for _, token := range g.pastes {
		if s.PasteCopiedSelection(c, token) {
			s.EnsureEditorFocus()
		}
	}
	g.pastes = nil
	w, h := c.Size()
	s.SetCompactGutter(w < 600)
	g.kit.Render(c, w, h)
	if rev := g.kit.Revision(); rev != g.rev {
		g.rev = rev
		if g.writable {
			md := g.kit.Markdown()
			if md != g.source {
				g.source = md
				g.page.Call("change", md)
			}
		}
	}
	history := 0
	if s.CanUndo() {
		history |= 1
	}
	if s.CanRedo() {
		history |= 2
	}
	if history != g.history {
		g.history = history
		g.page.Call("history", history)
	}
	loc := s.CollabLocalState()
	if loc.U16Anchor != g.anchor || loc.U16Head != g.head || loc.Target != g.target || loc.Editing != g.editing || loc.Activity != g.activity {
		g.anchor, g.head, g.target, g.editing, g.activity = loc.U16Anchor, loc.U16Head, loc.Target, loc.Editing, loc.Activity
		// Prepare only selected pictures for the synchronous LAN copy event.
		// Asset keys stay local to this page, outside collaboration presence.
		var imageKey string
		if loc.Target == "image:select" || loc.Activity == "lightbox" {
			src := strings.TrimSpace(s.ClipboardImageSource())
			if strings.HasPrefix(src, "data:image/") {
				imageKey = src
			} else if src != "" {
				imageKey = blockview.AssetKey(src)
			}
		}
		g.page.Call("selectImage", imageKey, loc.Activity == "lightbox", strings.Join(s.ClipboardImageKeys(), ","))
		g.page.Call("cursor", loc.U16Anchor, loc.U16Head, loc.Target, loc.Editing, loc.Activity)
	}
	if raw, err := json.Marshal(s.CollabPeerSummaries(time.Now())); err == nil {
		sumStr := string(raw)
		if sumStr != g.lastSummaries {
			g.lastSummaries = sumStr
			g.page.Call("summaries", sumStr)
		}
	}
}
