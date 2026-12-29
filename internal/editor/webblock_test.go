package editor

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"block/internal/markdown"
	"block/internal/model"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// newWebBlockTestSession parses markdown into a session for web block tests.
func newWebBlockTestSession(t *testing.T, src string) *Session {
	t.Helper()
	doc := markdown.ParseMarkdown(src)
	return NewSession("note.md", doc, markdown.NewCodec(), nil)
}

func webBlock(language, code string) *model.Block {
	return &model.Block{Kind: model.BlockCode, Language: language, Code: code}
}

func TestParseWebSpec(t *testing.T) {
	cases := []struct {
		name    string
		block   *model.Block
		wantOK  bool
		wantURL string
		wantH   float32
	}{
		{
			name:    "plain",
			block:   webBlock("web", "https://example.com/a?b=1\n"),
			wantOK:  true,
			wantURL: "https://example.com/a?b=1",
			wantH:   webBlockDefaultHeight,
		},
		{
			name:    "height attribute",
			block:   webBlock("web height=560", "https://example.com"),
			wantOK:  true,
			wantURL: "https://example.com",
			wantH:   560,
		},
		{
			name:    "height clamped",
			block:   webBlock("web height=40", "https://example.com"),
			wantOK:  true,
			wantURL: "https://example.com",
			wantH:   webBlockMinHeight,
		},
		{
			name:    "case insensitive and padded",
			block:   webBlock("  WEB   Height=300 ", "\n\n https://example.com \n"),
			wantOK:  true,
			wantURL: "https://example.com",
			wantH:   300,
		},
		{
			name:    "no url is still a web block",
			block:   webBlock("web", "   \n"),
			wantOK:  true,
			wantURL: "",
			wantH:   webBlockDefaultHeight,
		},
		{name: "other language", block: webBlock("go", "https://example.com"), wantOK: false},
		{name: "paragraph", block: &model.Block{Kind: model.BlockParagraph}, wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, ok := ParseWebSpec(tc.block)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if spec.URL != tc.wantURL {
				t.Errorf("URL = %q, want %q", spec.URL, tc.wantURL)
			}
			if spec.Height != tc.wantH {
				t.Errorf("Height = %v, want %v", spec.Height, tc.wantH)
			}
		})
	}
}

func TestWebBlockNameOutlivesThePageTitle(t *testing.T) {
	spec := WebSpec{Name: "我的 资料页", URL: "https://example.com/a"}
	title, detail := WebBlockHeading(spec, "https://example.com/b")
	if title != "我的 资料页" || detail != "example.com" {
		t.Fatalf("after navigating: heading = (%q, %q)", title, detail)
	}

	ready := WebStatus{Kind: WebStatusReady, Title: "Example Domain"}
	title, _ = webBarHeading(spec, ready, "https://example.com/a")
	if title != "我的 资料页" {
		t.Fatalf("a reader-given name must beat the page title, got %q", title)
	}

	spec.Name = ""
	title, _ = webBarHeading(spec, ready, "https://example.com/a")
	if title != "Example Domain" {
		t.Fatalf("without a name the page title should show, got %q", title)
	}

	local := WebSpec{Name: "本地资料", URL: "file:///tmp/site/index.html"}
	title, detail = WebBlockHeading(local, "")
	if title != "本地资料" || detail != themeLocalFileLabel() {
		t.Fatalf("local heading = (%q, %q)", title, detail)
	}
}

func TestWebURLSupported(t *testing.T) {
	cases := map[string]bool{
		"https://example.com":       true,
		"http://example.com/x":      true,
		"file:///Users/me/a.md":     false,
		"javascript:alert(1)":       false,
		"data:text/html,<b>x</b>":   false,
		"block-plugin://plug/a":     false,
		"https://":                  false,
		"":                          false,
		"HTTPS://Example.COM/path":  true,
		"https://user:pw@example.c": false,
	}
	for raw, want := range cases {
		if got := WebURLSupported(raw); got != want {
			t.Errorf("WebURLSupported(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestWebHostPath(t *testing.T) {
	host, path := webHostPath("https://paper-docs.dev/guide/chaozhou-street?x=1")
	if host != "paper-docs.dev" {
		t.Errorf("host = %q", host)
	}
	if path != "/guide/chaozhou-street?x=1" {
		t.Errorf("path = %q", path)
	}
	if host, path := webHostPath("https://example.com/"); host != "example.com" || path != "" {
		t.Errorf("root url = %q %q", host, path)
	}
}

func TestNormalizeWebURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"example.com/a?b=1", "https://example.com/a?b=1"},
		{"https://example.com", "https://example.com"},
		{"HTTP://Example.COM/x", "HTTP://Example.COM/x"},
		{"//example.com/x", "//example.com/x"},
		{"localhost:8080", "localhost:8080"},
		{"not a url", "not a url"},
		{"", ""},
	}
	for _, c := range cases {
		if got := normalizeWebURL(c.in); got != c.want {
			t.Errorf("normalizeWebURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseWebSpecCompletesBareHost(t *testing.T) {
	b := &model.Block{Kind: model.BlockCode, Language: "web", Code: "example.com/guide\n"}
	spec, ok := ParseWebSpec(b)
	if !ok || spec.URL != "https://example.com/guide" {
		t.Fatalf("spec = %+v ok=%v, want https://example.com/guide", spec, ok)
	}
	if !WebURLSupported(spec.URL) {
		t.Errorf("completed url should be supported")
	}
}

func TestSlashWebCommandInsertsEditableBlock(t *testing.T) {
	doc := markdown.ParseMarkdown("/\n")
	s := NewSession("/tmp/slash.md", doc, nil, nil)
	s.executeBlockCmd(ui.Services{}, 0, menuSlash, cmdCodeWeb)

	b := &s.doc.Blocks[0]
	if b.Kind != model.BlockCode || b.Language != "web" {
		t.Fatalf("block = kind %v lang %q, want code/web", b.Kind, b.Language)
	}
	if !s.webEditing[b.ID] {
		t.Errorf("inserted web block should start in URL editing mode")
	}
	if s.focusedBlock != 0 {
		t.Errorf("focusedBlock = %d, want 0", s.focusedBlock)
	}

	// Until a URL is typed the block must render as an editable fence, so the
	// reader can fill in the address instead of staring at a blocked card.
	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	if _, ok := appUi.TargetBounds(webProbeID(b.ID, "card")); ok {
		t.Errorf("a fresh web block should not draw the page card yet")
	}
	if _, ok := appUi.TargetBounds(fmt.Sprintf("code-card-%d", b.ID)); !ok {
		t.Errorf("a fresh web block should render its editable fence")
	}
}

func TestWebBlockLanguageRoundTrip(t *testing.T) {
	lang := WebBlockLanguage(WebBlockDraft{
		URL:    "https://example.com/a",
		Name:   "我的 资料页",
		Height: 480,
	})
	if strings.Contains(lang, "links=allow") {
		t.Fatalf("links attribute should no longer be written: %q", lang)
	}
	b := &model.Block{Kind: model.BlockCode, Language: lang, Code: "https://example.com/a"}
	spec, ok := ParseWebSpec(b)
	if !ok {
		t.Fatal("round-tripped language is not a web block")
	}
	if spec.Name != "我的 资料页" {
		t.Fatalf("name = %q, want %q", spec.Name, "我的 资料页")
	}
	if spec.Links {
		t.Fatal("links should no longer be part of a new fence")
	}
	if spec.Height != 480 {
		t.Fatalf("height = %v, want 480", spec.Height)
	}
	if spec.URL != "https://example.com/a" {
		t.Fatalf("url = %q", spec.URL)
	}
}

func TestSlashWebCommandOpensPicker(t *testing.T) {
	doc := &model.Doc{Blocks: []model.Block{{Kind: model.BlockParagraph}}}
	s := NewSession("note.md", doc, markdown.NewCodec(), nil)
	asked := -1
	s.OnWebBlockPicker = func(idx int) { asked = idx }
	s.executeBlockCmd(ui.Services{}, 0, menuSlash, cmdCodeWeb)
	if asked != 0 {
		t.Fatalf("picker idx = %d, want 0", asked)
	}
	if doc.Blocks[0].Kind != model.BlockParagraph {
		t.Fatalf("block kind = %v, want the paragraph untouched until the dialog answers", doc.Blocks[0].Kind)
	}
}

func TestInsertWebBlockWritesFence(t *testing.T) {
	doc := &model.Doc{Blocks: []model.Block{{Kind: model.BlockParagraph}}}
	s := NewSession("note.md", doc, markdown.NewCodec(), nil)
	s.InsertWebBlock(0, WebBlockDraft{URL: "http://127.0.0.1:3000", Name: "本地站点"})
	b := doc.Blocks[0]
	if b.Kind != model.BlockCode || !strings.HasPrefix(b.Language, "web") {
		t.Fatalf("block = %v %q", b.Kind, b.Language)
	}
	if strings.TrimSpace(b.Code) != "http://127.0.0.1:3000" {
		t.Fatalf("code = %q", b.Code)
	}
}

func TestWebBlockEditMenuOpensTheEditor(t *testing.T) {
	s := newWebBlockTestSession(t, "# Notes\n\n```web height=420 name=\"work\"\nhttps://example.com\n```\n")
	if len(s.doc.Blocks) < 2 {
		t.Fatalf("expected a web block, got %d blocks", len(s.doc.Blocks))
	}
	var got int
	var spec WebSpec
	s.OnWebBlockEditor = func(idx int, s2 WebSpec) { got, spec = idx+1, s2 }
	s.executeBlockCmd(ui.Services{}, 1, menuHandle, cmdWebEditURL)
	if got != 2 {
		t.Fatalf("editor callback idx = %d, want 2", got)
	}
	if spec.URL != "https://example.com" || spec.Name != "work" {
		t.Fatalf("editor spec = %+v", spec)
	}
	if s.webEditing[s.doc.Blocks[1].ID] {
		t.Fatal("edit dialog should not drop the block back into raw text")
	}
}

func TestUpdateWebBlockRewritesFenceAndKeepsHeight(t *testing.T) {
	s := newWebBlockTestSession(t, "# Notes\n\n```web height=380\nhttps://example.com\n```\n")
	s.UpdateWebBlock(1, WebBlockDraft{URL: "https://example.org/docs", Name: "资料"})
	lang := s.doc.Blocks[1].Language
	for _, want := range []string{"web", "height=380", `name="资料"`} {
		if !strings.Contains(lang, want) {
			t.Fatalf("Language %q missing %q", lang, want)
		}
	}
	if got := strings.TrimSpace(s.doc.Blocks[1].Code); got != "https://example.org/docs" {
		t.Fatalf("Code = %q", got)
	}
}

func TestUpdateWebBlockForgetsTheOldIcon(t *testing.T) {
	s := newWebBlockTestSession(t, "# Notes\n\n```web\nhttps://desmos.com\n```\n")
	id := s.doc.Blocks[1].ID
	s.webIcons[id] = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 16)))
	s.UpdateWebBlock(1, WebBlockDraft{URL: "https://bing.com"})
	if src, ok := s.webIcons[id]; ok && src != nil {
		t.Fatal("icon cache kept the old site's favicon after the URL changed")
	}
}

func TestWebBlockRetriesAFailedViewRequest(t *testing.T) {
	s := newWebBlockTestSession(t, "# N\n\n```web\nhttps://example.com\n```\n")
	b := &s.doc.Blocks[1]
	spec, ok := ParseWebSpec(b)
	if !ok {
		t.Fatal("block should parse as web")
	}
	asks := 0
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) {
		asks++
		return nil, false
	}
	if v := s.webViewFor(b, spec); v != nil || asks != 1 {
		t.Fatalf("first ask = %v, asks = %d", v, asks)
	}
	// Same frame: no hammering.
	if v := s.webViewFor(b, spec); v != nil || asks != 1 {
		t.Fatalf("second ask in the same frame = %v, asks = %d", v, asks)
	}
	// After the backoff the block tries again instead of staying empty forever.
	s.frame += webViewRetryFrames
	if v := s.webViewFor(b, spec); v != nil || asks != 2 {
		t.Fatalf("ask after backoff = %v, asks = %d", v, asks)
	}
}

func TestWebScrollQueueStaysInsideTheNote(t *testing.T) {
	s := newWebBlockTestSession(t, "# N\n")
	s.bodyScroll.MaxY = 100
	if s.AddWebScroll(-40) {
		t.Fatal("wheeling up at the top should not move the note")
	}
	if got := s.webScrollPending; got != 0 {
		t.Fatalf("pending = %v, want 0", got)
	}
	if !s.AddWebScroll(30) {
		t.Fatal("wheeling down from the top should move the note")
	}
	if got := s.webScrollPending; got != 30 {
		t.Fatalf("pending = %v, want 30", got)
	}
	s.bodyScroll.Y = 100
	s.webScrollPending = 0
	if s.AddWebScroll(80) {
		t.Fatal("wheeling past the end should not queue a jump")
	}
	if got := s.webScrollPending; got != 0 {
		t.Fatalf("pending at the end = %v, want 0", got)
	}
}

func TestWebBlockWaitsUntilItIsNearTheViewport(t *testing.T) {
	doc := "# N\n\n```web\nhttps://a.example\n```\n\n```web\nhttps://b.example\n```\n\n```web\nhttps://c.example\n```\n"
	s := newWebBlockTestSession(t, doc)
	s.scrollRect = ui.Rect{X: 0, Y: 0, W: 800, H: 600}
	asked := map[model.BlockID]int{}
	s.OnWebView = func(id model.BlockID, _ WebSpec) (ui.NativeWebView, bool) {
		asked[id]++
		return nil, false
	}
	var blocks []*model.Block
	for i := range s.doc.Blocks {
		if _, ok := ParseWebSpec(&s.doc.Blocks[i]); ok {
			blocks = append(blocks, &s.doc.Blocks[i])
		}
	}
	if len(blocks) != 3 {
		t.Fatalf("blocks = %d, want 3", len(blocks))
	}
	// Pretend the first two are on screen and the third is far below.
	s.webCardRect[blocks[0].ID] = ui.Rect{X: 0, Y: 100, W: 672, H: 420}
	s.webCardRect[blocks[1].ID] = ui.Rect{X: 0, Y: 600, W: 672, H: 420}
	s.webCardRect[blocks[2].ID] = ui.Rect{X: 0, Y: 9000, W: 672, H: 420}
	for i, b := range blocks {
		spec, _ := ParseWebSpec(b)
		before := len(s.webViews)
		s.webViewFor(b, spec)
		if i < 2 && len(s.webViews) > before {
			t.Fatal("the eager blocks should still ask")
		}
	}
	if len(s.webViews) >= webEagerViews {
		t.Fatalf("views = %d", len(s.webViews))
	}
	if asked[blocks[2].ID] != 0 {
		// The third block is far below the viewport and must not be started yet.
		t.Fatalf("offscreen block was asked %d times", asked[blocks[2].ID])
	}
	// Scrolling to it starts it.
	s.scrollRect.Y = 8800
	s.webViewFor(blocks[2], mustSpec(t, blocks[2]))
}

func mustSpec(t *testing.T, b *model.Block) WebSpec {
	t.Helper()
	spec, ok := ParseWebSpec(b)
	if !ok {
		t.Fatal("not a web block")
	}
	return spec
}

func TestDismissedLocalGateComesBackOnLoad(t *testing.T) {
	doc := "# N\n\n```web\nfile:///tmp/site/index.html\n```\n"
	s := newWebBlockTestSession(t, doc)
	var block *model.Block
	for i := range s.doc.Blocks {
		if _, ok := ParseWebSpec(&s.doc.Blocks[i]); ok {
			block = &s.doc.Blocks[i]
		}
	}
	if block == nil {
		t.Fatal("no web block")
	}
	spec, _ := ParseWebSpec(block)
	s.webGateDismissed[block.ID] = true
	s.LoadWebBlock(block.ID)
	if s.webGateDismissed[block.ID] {
		t.Fatal("Load should bring the local-file prompt back instead of loading the file")
	}
	s.ApproveWebBlock(block.ID, spec.URL)
	if !s.WebBlockApproved(block.ID, spec.URL) {
		t.Fatal("approval should stick to the exact address")
	}
	if s.WebBlockApproved(block.ID, spec.URL+"?x") {
		t.Fatal("approval must not carry over to another address")
	}
}

func TestHandleMenuPlainCodeBlockWithoutLanguageDoesNotPanic(t *testing.T) {
	block := &model.Block{Kind: model.BlockCode, Code: "plain code"}
	items := allHandleMenuItems(0, 1, false, block)
	if len(items) == 0 {
		t.Fatal("plain code block should still expose the common handle menu items")
	}
}
