package app

import (
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/modals"
	"block/internal/model"
	"github.com/egoist/mygo"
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
	img, err := decodeICO(data)
	if err != nil || img == nil {
		t.Fatalf("decodeICO returned nil, err = %v", err)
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

// firstWebBlockID returns the id of the note's only web fence.
func firstWebBlockID(t *testing.T, sess *editor.Session) model.BlockID {
	t.Helper()
	doc := sess.Doc()
	if doc == nil {
		t.Fatal("no document")
	}
	for i := range doc.Blocks {
		if _, ok := editor.ParseWebSpec(&doc.Blocks[i]); ok {
			return doc.Blocks[i].ID
		}
	}
	t.Fatal("note has no web block")
	return 0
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

func TestEveryPageStaysInTheBlock(t *testing.T) {
	if !webLinkAllowed("https://apple.com/") {
		t.Fatal("an http page should load inside the block")
	}
	if !webWindowStaysInBlock("https://apple.com/", "") {
		t.Fatal("a new-window link should take over the same block")
	}
	if webLinkAllowed("javascript:alert(1)") || webWindowStaysInBlock("javascript:alert(1)", "") {
		t.Fatal("a non-web scheme should never load in the block")
	}

	dir := t.TempDir()
	inside := "file://" + filepath.Join(dir, "next.html")
	outside := "file://" + filepath.Join(t.TempDir(), "next.html")
	if !webWindowStaysInBlock(inside, dir) {
		t.Fatal("a local page may open another page in its own folder")
	}
	if webWindowStaysInBlock(outside, dir) {
		t.Fatal("a local page may not open a page outside its folder")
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

func TestClosingANoteDropsItsWebHost(t *testing.T) {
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
	host := ws.webBlocksFor(sess)
	if host == nil {
		t.Fatal("no host for the note")
	}
	ws.releaseWebBlocks(sess)
	webBlockHostsMu.Lock()
	_, still := webBlockHosts[sess]
	webBlockHostsMu.Unlock()
	if still {
		t.Fatal("closing the note should drop its web host and pages")
	}
}

func TestWebLoadMessagesAreSpecific(t *testing.T) {
	cases := []struct {
		err  *mygo.LoadError
		want string
	}{
		{&mygo.LoadError{Code: -1009, Description: "The Internet connection appears to be offline."}, "offline"},
		{&mygo.LoadError{Code: -1003, Description: "A server with the specified hostname could not be found."}, "typos"},
		{&mygo.LoadError{Code: -1200, Description: "The certificate for this server is invalid."}, "certificate"},
		{&mygo.LoadError{Code: -1004, Description: "Could not connect to the server."}, "Can’t connect"},
		{&mygo.LoadError{Code: -1, Description: "Something else"}, "Try again"},
	}
	for _, tc := range cases {
		if got := webLoadMessage(tc.err); !strings.Contains(got, tc.want) {
			t.Fatalf("webLoadMessage(%d) = %q, want it to mention %q", tc.err.Code, got, tc.want)
		}
	}
	if webLoadMessage(nil) != "" {
		t.Fatal("no error should produce no message")
	}
}
