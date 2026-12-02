package app

import (
	"block/internal/theme"
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/modals"
	"block/internal/model"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func TestWebScrollDelta(t *testing.T) {
	if dy, ok := webScrollDelta("420:1719850000123"); !ok || dy != 420 {
		t.Fatalf("webScrollDelta = %v, %v; want 420, true", dy, ok)
	}
	if _, ok := webScrollDelta("nocolon"); ok {
		t.Errorf("accepted a title with no delta")
	}
	if _, ok := webScrollDelta("0:1"); ok {
		t.Errorf("accepted a zero delta")
	}
}

func TestDecodeICO32Bit(t *testing.T) {
	// 2x2, 32bpp BGRA, bottom-up: the first row written is the bottom one.
	pixels := []byte{
		0xff, 0x00, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff, // bottom row: blue, white
		0x00, 0x00, 0xff, 0xff, 0x00, 0xff, 0x00, 0xff, // top row: red, green
	}
	header := make([]byte, 40)
	binary.LittleEndian.PutUint32(header[0:], 40)
	binary.LittleEndian.PutUint32(header[4:], 2)
	binary.LittleEndian.PutUint32(header[8:], 4) // height doubled, as ICO stores the mask
	binary.LittleEndian.PutUint16(header[12:], 1)
	binary.LittleEndian.PutUint16(header[14:], 32)

	dir := make([]byte, 6+16)
	binary.LittleEndian.PutUint16(dir[2:], 1)
	binary.LittleEndian.PutUint16(dir[4:], 1)
	entry := dir[6:]
	entry[0], entry[1] = 2, 2
	binary.LittleEndian.PutUint16(entry[4:], 1)
	binary.LittleEndian.PutUint16(entry[6:], 32)
	binary.LittleEndian.PutUint32(entry[8:], uint32(len(header)+len(pixels)))
	binary.LittleEndian.PutUint32(entry[12:], uint32(len(dir)))

	data := append(append(append([]byte{}, dir...), header...), pixels...)
	img := decodeICO(data)
	if img == nil {
		t.Fatalf("decodeICO returned nil")
	}
	if b := img.Bounds(); b.Dx() != 2 || b.Dy() != 2 {
		t.Fatalf("decoded size = %v, want 2x2", b)
	}
	r, g, b, _ := img.At(0, 0).RGBA()
	if r>>8 != 0xff || g>>8 != 0 || b>>8 != 0 {
		t.Fatalf("top-left pixel = %v, want red", img.At(0, 0))
	}
}

func TestHTMLAttrAndIconURL(t *testing.T) {
	tag := `<link rel="apple-touch-icon" href="/static/apple-touch/wikipedia.png">`
	if got := htmlAttr(tag, "href"); got != "/static/apple-touch/wikipedia.png" {
		t.Fatalf("htmlAttr = %q", got)
	}
	if got := absoluteIconURL("https://www.wikipedia.org", "/static/icon.png"); got != "https://www.wikipedia.org/static/icon.png" {
		t.Fatalf("absolute path icon = %q", got)
	}
	if got := absoluteIconURL("https://a.example", "//cdn.example/i.png"); got != "https://cdn.example/i.png" {
		t.Fatalf("protocol-relative icon = %q", got)
	}
}

func TestWebBlockStageOpensAndCloses(t *testing.T) {
	dataDir := t.TempDir()
	files.SetDataDirOverride(dataDir)
	t.Cleanup(func() { files.SetDataDirOverride("") })

	nb := filepath.Join(t.TempDir(), "nb")
	if err := os.MkdirAll(nb, 0o755); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(nb, "Note.md")
	if err := os.WriteFile(notePath, []byte("# Title\n\n```web height=300\nhttps://example.com\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := NewWorkspace(dataDir)
	if err := ws.SetNotebook(nb); err != nil {
		t.Fatal(err)
	}
	if err := ws.OpenNote(notePath, 0); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(ws.Render, 1200, 760)
	tt.Frame()

	sess := ws.SessionFor(notePath)
	if sess == nil {
		t.Fatal("no session for the note")
	}
	ws.openWebBlockStage(sess, model.BlockID(1))
	tt.Frame()
	if _, ok := blockui.TargetBounds("web-stage-close"); !ok {
		t.Fatal("stage has no close button")
	}
	if _, ok := blockui.TargetBounds("web-stage-back"); !ok {
		t.Fatal("stage has no way back to the note")
	}
	bar, ok := blockui.TargetBounds("web-stage-bar")
	if want := theme.GlassTitlebarHeight; !ok || bar.H != want {
		t.Fatalf("stage bar = %+v, %v; want the window's titlebar band (%v)", bar, ok, want)
	}
	// The band is centred on the traffic lights, and the page's name sits in
	// the middle of the window rather than right after the back button.
	title, _ := blockui.TargetBounds("web-stage-title")
	if centre := title.Y + title.H/2; centre < webStageBarCentre-2 || centre > webStageBarCentre+2 {
		t.Fatalf("stage title centre = %v; want it on the window buttons' line (%v)", centre, webStageBarCentre)
	}
	if centre := title.X + title.W/2; centre < bar.W/2-2 || centre > bar.W/2+2 {
		t.Fatalf("stage title x centre = %v; want it centred in the bar (%v)", centre, bar.W/2)
	}
	// The window buttons take the left corner; the page actions hug the right edge.
	if title, _ := blockui.TargetBounds("web-stage-title"); title.X < 80 {
		t.Fatalf("stage title X = %v; want it clear of the window buttons", title.X)
	}
	if close, ok := blockui.TargetBounds("web-stage-close"); !ok || close.X+close.W > 1200-8 {
		t.Fatalf("stage close = %+v, %v; want it within 8pt of the right edge", close, ok)
	}
	// The page starts below the bar, never under the window buttons.
	if bodyRect, ok := blockui.TargetBounds("web-stage-body"); !ok || bodyRect.Y < bar.H {
		t.Fatalf("stage body should start under the bar (%v), got %+v, %v", bar.H, bodyRect, ok)
	}
	// Escape leaves the stage even when no page exists for the block.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ws.WebBlockStageOpen() {
		t.Fatal("escape did not leave the expanded stage")
	}
}

func TestSameSite(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"desmos.com", "www.desmos.com", true},
		{"www.desmos.com", "desmos.com", true},
		{"desmos.com:443", "www.desmos.com", true},
		{"example.com", "example.org", false},
		{"", "example.com", false},
	}
	for _, tc := range cases {
		if got := sameSite(tc.a, tc.b); got != tc.want {
			t.Errorf("sameSite(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestWebBlockStageButtonsLightUpOnHover(t *testing.T) {
	dataDir := t.TempDir()
	files.SetDataDirOverride(dataDir)
	t.Cleanup(func() { files.SetDataDirOverride("") })

	nb := filepath.Join(t.TempDir(), "nb")
	if err := os.MkdirAll(nb, 0o755); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(nb, "Note.md")
	if err := os.WriteFile(notePath, []byte("# Title\n\n```web height=300\nhttps://example.com\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := NewWorkspace(dataDir)
	if err := ws.SetNotebook(nb); err != nil {
		t.Fatal(err)
	}
	if err := ws.OpenNote(notePath, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(ws.Render, 1200, 760)
	tt.Frame()

	ws.openWebBlockStage(ws.SessionFor(notePath), model.BlockID(1))
	tt.Frame()

	btn, ok := blockui.TargetBounds("web-stage-close")
	if !ok {
		t.Fatal("no close button to hover")
	}
	x, y := int(btn.X+btn.W/2), int(btn.Y+3)
	rest := tt.Image().RGBAAt(x, y)

	tt.Move(btn.X+btn.W/2, btn.Y+btn.H/2)
	for i := 0; i < 30; i++ {
		tt.Frame()
	}
	hot := tt.Image().RGBAAt(x, y)
	if rest == hot {
		t.Fatalf("stage button did not light up on hover: both %v", rest)
	}
}

func TestWebBlockResultFromSpec(t *testing.T) {
	cases := []struct {
		url  string
		kind string
		want string
	}{
		{"file:///tmp/site/index.html", "file", "/tmp/site/index.html"},
		{"file:///tmp/my%20site/index.html", "file", "/tmp/my site/index.html"},
		{"http://127.0.0.1:3000/", "local", "127.0.0.1:3000"},
		{"http://localhost:8080", "local", "localhost:8080"},
		{"https://example.com/a", "internet", ""},
	}
	for _, tc := range cases {
		res := webBlockResultFromSpec(editor.WebSpec{URL: tc.url})
		got := ""
		switch res.Kind {
		case modals.WebBlockLocalFile:
			got = "file"
		case modals.WebBlockLocalSite:
			got = "local"
		default:
			got = "internet"
		}
		if got != tc.kind {
			t.Fatalf("%s: kind = %s, want %s", tc.url, got, tc.kind)
		}
		if tc.kind == "file" && res.Path != tc.want {
			t.Fatalf("%s: path = %q, want %q", tc.url, res.Path, tc.want)
		}
		if tc.kind == "local" && res.Host != tc.want {
			t.Fatalf("%s: host = %q, want %q", tc.url, res.Host, tc.want)
		}
	}
}

func TestWebBlockLinkPolicyFollowsTheFence(t *testing.T) {
	v := &webBlockView{siteHost: "desmos.com"}
	if !v.allowsLink("https://www.desmos.com/calculator", false) {
		t.Fatal("same site with www should stay in the block")
	}
	if v.allowsLink("https://www.bing.com/", false) {
		t.Fatal("another site should leave the block")
	}

	// Editing the fence to bing.com moves the boundary with it.
	v.spec.URL = "https://bing.com"
	v.siteHost = webURLHost(v.spec.URL)
	v.firstLoad = false
	if !v.allowsLink("https://www.bing.com/search?q=x", false) {
		t.Fatal("the edited address should load inside the block")
	}
	if v.allowsLink("https://desmos.com/", false) {
		t.Fatal("the old site should no longer be allowed")
	}

	// A brand-new load gets one grace navigation for the site's own redirect.
	v.firstLoad = true
	if !v.allowsLink("https://cn.bing.com/", false) {
		t.Fatal("the first navigation should be allowed")
	}

	// A link the reader clicked stays in the block even when the switch is off,
	// while a jump the page starts on its own still goes to the browser.
	v.firstLoad = false
	if !v.allowsLink("https://apple.com/", true) {
		t.Fatal("a clicked link should stay in the block")
	}
	if v.allowsLink("https://apple.com/", false) {
		t.Fatal("a jump the page starts itself should leave the block")
	}
}

func TestWebBlockFaviconCacheIsShared(t *testing.T) {
	origin := "https://cache-test.example"
	icon := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	faviconCacheMu.Lock()
	faviconCache[origin] = faviconEntry{src: icon, done: true}
	faviconCacheMu.Unlock()
	t.Cleanup(func() {
		faviconCacheMu.Lock()
		delete(faviconCache, origin)
		faviconCacheMu.Unlock()
	})

	h := &webBlockHost{
		views:      map[model.BlockID]*webBlockView{},
		icons:      map[model.BlockID]ui.ImageSource{},
		iconsByURL: map[string]ui.ImageSource{},
		iconTried:  map[string]bool{},
	}
	h.fetchIcon(model.BlockID(1), origin+"/some/page")
	h.mu.Lock()
	got := h.icons[model.BlockID(1)]
	h.mu.Unlock()
	if got == nil {
		t.Fatal("a cached icon should be handed to the block without a fetch")
	}
	if len(h.iconTried) != 0 {
		t.Fatalf("cache hit should not mark a fetch, tried = %v", h.iconTried)
	}
}

func TestClosingANoteClosesItsStage(t *testing.T) {
	dataDir := t.TempDir()
	files.SetDataDirOverride(dataDir)
	t.Cleanup(func() { files.SetDataDirOverride("") })

	nb := filepath.Join(t.TempDir(), "nb")
	if err := os.MkdirAll(nb, 0o755); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(nb, "Note.md")
	if err := os.WriteFile(notePath, []byte("# T\n\n```web\nhttps://example.com\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := NewWorkspace(dataDir)
	if err := ws.SetNotebook(nb); err != nil {
		t.Fatal(err)
	}
	if err := ws.OpenNote(notePath, 0); err != nil {
		t.Fatal(err)
	}
	sess := ws.SessionFor(notePath)
	ws.openWebBlockStage(sess, model.BlockID(1))
	if !ws.WebBlockStageOpen() {
		t.Fatal("stage should be open")
	}
	ws.releaseWebBlocks(sess)
	if ws.WebBlockStageOpen() {
		t.Fatal("closing the note should close its expanded view")
	}
}

func TestARepeatedClickKeepsLinksInsideTheBlock(t *testing.T) {
	v := &webBlockView{siteHost: "google.com"}
	if v.allowsLink("https://www.apple.com/", false) {
		t.Fatal("without a click a jump to another site leaves the block")
	}
	v.lastClick = time.Now()
	if !v.allowsLink("https://www.apple.com/", false) {
		t.Fatal("a navigation right after a click stays in the block")
	}
	v.lastClick = time.Now().Add(-5 * time.Second)
	if v.allowsLink("https://www.apple.com/", false) {
		t.Fatal("a stale click should not count")
	}
}
