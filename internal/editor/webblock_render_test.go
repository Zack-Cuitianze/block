package editor

import (
	"fmt"
	"strings"
	"testing"

	"block/internal/markdown"
	"block/internal/model"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func webBlockDoc(t *testing.T, language, body string) *model.Doc {
	t.Helper()
	src := "前一段。\n\n```" + language + "\n" + body + "\n```\n\n后一段。\n"
	return markdown.ParseMarkdown(src)
}

func firstWebBlockID(t *testing.T, doc *model.Doc) model.BlockID {
	t.Helper()
	for i := range doc.Blocks {
		if _, ok := ParseWebSpec(&doc.Blocks[i]); ok {
			return doc.Blocks[i].ID
		}
	}
	t.Fatalf("no web block in doc")
	return 0
}

func TestWebBlockRendersCard(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web height=300", "https://example.com/guide")
	s := NewSession("/tmp/web.md", doc, nil, nil)

	var asked []model.BlockID
	s.OnWebView = func(id model.BlockID, spec WebSpec) (ui.NativeWebView, bool) {
		asked = append(asked, id)
		if spec.URL != "https://example.com/guide" || spec.Height != 300 {
			t.Errorf("host got spec %+v", spec)
		}
		return nil, false
	}

	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()

	if len(asked) != 1 {
		t.Fatalf("host asked for %d views, want 1", len(asked))
	}
	id := asked[0]
	r, ok := appUi.TargetBounds(webProbeID(id, "card"))
	if !ok {
		t.Fatalf("web card has no bounds")
	}
	if want := 32 + 1 + 300 + 12; r.H < float32(want)-1 || r.H > float32(want)+1 {
		t.Errorf("card height = %v, want %v", r.H, want)
	}
	if _, ok := appUi.TargetBounds(webProbeID(id, "bar")); !ok {
		t.Errorf("toolbar missing")
	}
}

func TestWebBlockExplainsABlockedAddress(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web", "javascript:alert(1)")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) {
		t.Fatalf("host must not be asked for a blocked URL")
		return nil, false
	}
	s.OnWebBlockEditor = func(int, WebSpec) {}
	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	id := firstWebBlockID(t, doc)
	if _, ok := appUi.TargetBounds(webProbeID(id, "card")); !ok {
		t.Errorf("a blocked block should still draw its card and explain itself")
	}
	if _, ok := appUi.TargetBounds(webProbeID(id, "notice")); !ok {
		t.Errorf("a blocked block should show the blocked notice")
	}
	if _, ok := appUi.TargetBounds(webProbeID(id, "edit")); !ok {
		t.Errorf("a blocked block should offer a way to fix the address")
	}
	if s.webEditing[id] {
		t.Errorf("a blocked block should not silently turn into code")
	}
}

func TestWebBlockAsksBeforeLoadingALocalFile(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web height=300", "file:///Users/zack/pages/mine.html")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	asked := 0
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) {
		asked++
		return nil, false
	}
	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	id := firstWebBlockID(t, doc)
	if asked != 0 {
		t.Fatalf("a local file must not load before the reader agrees, asked %d", asked)
	}
	if _, ok := appUi.TargetBounds(webProbeID(id, "card")); !ok {
		t.Fatalf("the card should still be drawn, asking first")
	}
	if _, ok := appUi.TargetBounds(fmt.Sprintf("web-gate-icon-%d", id)); !ok {
		t.Fatalf("the gate should be on screen")
	}

	btn, ok := appUi.TargetBounds(webProbeID(id, "gate-open"))
	if !ok {
		t.Fatalf("the gate should offer a way to go on")
	}
	tt.Press(btn.X+btn.W/2, btn.Y+btn.H/2)
	tt.Release(btn.X+btn.W/2, btn.Y+btn.H/2)
	tt.Frame()
	if asked == 0 {
		t.Fatalf("after agreeing the host should be asked for the view")
	}
	if !s.webBlockApproved(id, "file:///Users/zack/pages/mine.html") {
		t.Fatalf("approval should stick to the block")
	}
	if s.webBlockApproved(id, "file:///Users/zack/pages/other.html") {
		t.Fatalf("changing the path should ask again")
	}
}

func TestWebURLPolicyOf(t *testing.T) {
	cases := []struct {
		raw    string
		policy WebURLPolicy
		path   string
	}{
		{"https://example.com/x", WebURLAllow, ""},
		{"HTTP://example.com", WebURLAllow, ""},
		{"http://", WebURLBlocked, ""},
		{"file:///Users/zack/a.html", WebURLAskLocal, "/Users/zack/a.html"},
		{"file:///Users/zack/a%20b.html", WebURLAskLocal, "/Users/zack/a b.html"},
		{"file://", WebURLBlocked, ""},
		{"javascript:alert(1)", WebURLBlocked, ""},
		{"data:text/html,<b>x</b>", WebURLBlocked, ""},
		{"block-plugin://x/y", WebURLBlocked, ""},
		{"", WebURLBlocked, ""},
	}
	for _, c := range cases {
		policy, path := WebURLPolicyOf(c.raw)
		if policy != c.policy || path != c.path {
			t.Errorf("WebURLPolicyOf(%q) = %v, %q; want %v, %q", c.raw, policy, path, c.policy, c.path)
		}
	}
}

func TestWebBlockPrunesViewWhenBlockLeaves(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web", "https://example.com")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) {
		return nil, false // nil views are not cached; cache one by hand below
	}
	var dropped []model.BlockID
	s.OnWebViewDrop = func(id model.BlockID) { dropped = append(dropped, id) }

	// Pretend the host handed us a view for the block, then remove the block.
	blockID := firstWebBlockID(t, doc)
	s.webViews[blockID] = nil
	doc.Blocks = doc.Blocks[:0]
	s.pruneOrphanWebViews()

	if len(dropped) != 1 || dropped[0] != blockID {
		t.Fatalf("dropped = %v, want [%v]", dropped, blockID)
	}
	if _, ok := s.webViews[blockID]; ok {
		t.Fatalf("view still cached")
	}
}

func TestWebBlockRailResizeWritesHeight(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web height=300", "https://example.com/")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) { return nil, false }

	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()

	id := firstWebBlockID(t, doc)
	rail, ok := appUi.TargetBounds(webProbeID(id, "rail"))
	if !ok || rail.H <= 0 {
		t.Fatalf("rail frame not recorded: %+v", rail)
	}

	x, y := rail.X+rail.W/2, rail.Y+rail.H/2
	tt.Press(x, y)
	tt.Move(x, y+100)
	tt.Frame()
	tt.Release(x, y+100)
	tt.Frame()

	var lang string
	for i := range doc.Blocks {
		if doc.Blocks[i].ID == id {
			lang = doc.Blocks[i].Language
		}
	}
	if lang != "web height=400" {
		t.Fatalf("fence language = %q, want height written back", lang)
	}
	if _, live := s.webHeights[id]; live {
		t.Errorf("live drag height outlived the drag")
	}
}

func TestWebScrollHandoffMovesNote(t *testing.T) {
	s := NewSession("/tmp/scroll.md", markdown.ParseMarkdown("一段。\n"), nil, nil)
	s.bodyScroll = ui.ScrollState{Y: 100, MaxY: 400}

	s.AddWebScroll(120)
	if !s.SpendWebScroll() {
		t.Fatalf("handoff did not move the note")
	}
	if s.bodyScroll.Y != 220 {
		t.Fatalf("note scrolled to %v, want 220", s.bodyScroll.Y)
	}

	s.AddWebScroll(1000)
	s.SpendWebScroll()
	if s.bodyScroll.Y != 400 {
		t.Fatalf("note overscrolled to %v, want clamp at 400", s.bodyScroll.Y)
	}
	if s.SpendWebScroll() {
		t.Errorf("empty handoff reported movement")
	}
}

func TestWithWebHeight(t *testing.T) {
	cases := []struct {
		in   string
		h    float32
		want string
	}{
		{"web", 300, "web height=300"},
		{"web height=420", 500, "web height=500"},
		{"web  height=420 wide", 257, "web height=260 wide"},
		{"web wide", 240, "web wide height=240"},
	}
	for _, c := range cases {
		if got := withWebHeight(c.in, c.h); got != c.want {
			t.Errorf("withWebHeight(%q, %v) = %q, want %q", c.in, c.h, got, c.want)
		}
	}
}

func TestWebIconComesFromHost(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web", "https://example.com/")
	s := NewSession("/tmp/icon.md", doc, nil, nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) { return nil, false }
	asked := 0
	s.OnWebIcon = func(model.BlockID) ui.ImageSource {
		asked++
		return nil
	}
	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	if asked == 0 {
		t.Fatalf("editor never asked the host for a favicon")
	}
}

func TestWebBlockEdgesShowResizeCursor(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web height=300", "https://example.com/")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) { return nil, false }

	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	id := firstWebBlockID(t, doc)
	card, ok := appUi.TargetBounds(webProbeID(id, "card"))
	if !ok || card.W <= 0 {
		t.Fatalf("card has no bounds: %+v", card)
	}

	midY := card.Y + card.H/2
	for _, c := range []struct {
		name string
		x, y float32
		want ui.Cursor
	}{
		{"right", card.X + card.W + 3, midY, ui.CursorResizeEW},
		{"bottom", card.X + card.W/2, card.Y + card.H - 4, ui.CursorResizeNS},
	} {
		tt.Move(c.x, c.y)
		tt.Frame()
		if got := tt.Cursor(); got != c.want {
			t.Errorf("%s edge cursor = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestWebBlockRightEdgeWritesWidth(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web height=300", "https://example.com/")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) { return nil, false }

	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	id := firstWebBlockID(t, doc)
	card, ok := appUi.TargetBounds(webProbeID(id, "card"))
	if !ok {
		t.Fatalf("card has no bounds")
	}

	x, y := card.X+card.W+2, card.Y+card.H/2
	tt.Press(x, y)
	tt.Move(x-160, y)
	tt.Frame()
	tt.Release(x-160, y)
	tt.Frame()

	var lang string
	for i := range doc.Blocks {
		if doc.Blocks[i].ID == id {
			lang = doc.Blocks[i].Language
		}
	}
	if !strings.HasPrefix(lang, "web ") || !strings.Contains(lang, "width=") {
		t.Fatalf("fence language = %q, want a width written back", lang)
	}
}

func BenchmarkRenderNoteWithWebBlocks(b *testing.B) {
	var src strings.Builder
	src.WriteString("# 笔记\n\n")
	for i := 0; i < 4; i++ {
		src.WriteString("一段普通正文，用来占位。\n\n")
		src.WriteString("```web height=420\nhttps://example.com\n```\n\n")
	}
	doc := markdown.ParseMarkdown(src.String())
	s := NewSession("note.md", doc, markdown.NewCodec(), nil)
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) { return nil, false }
	tt := ui.NewTester(func(c *ui.Context) { s.Render(c, 900, false) }, 900, 700)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func TestWebBlockBarFollowsThePageInside(t *testing.T) {
	s := newWebBlockTestSession(t, "# N\n\n```web height=300\nhttps://google.com/search?q=apple\n```\n")
	b := &s.doc.Blocks[1]
	tt0 := ui.NewTester(func(c *ui.Context) { s.Render(c, 800, false) }, 900, 700)
	tt0.Frame()

	// The reader clicked through to another site inside the block.
	s.SetWebLocation(b.ID, "https://www.apple.com/mac/")
	tt := ui.NewTester(func(c *ui.Context) { s.Render(c, 800, false) }, 900, 700)
	tt.Frame()
	bar, ok := appUi.TargetBounds(webProbeID(b.ID, "bar"))
	if !ok || bar.W <= 0 {
		t.Fatal("bar was not drawn")
	}
	if got := s.webLocation(b.ID); got != "https://www.apple.com/mac/" {
		t.Fatalf("location = %q", got)
	}
	// Dropping the view (block removed) forgets it.
	s.RetryWebBlock(b.ID)
	if got := s.webLocation(b.ID); got != "" {
		t.Fatalf("location after drop = %q", got)
	}
}

func TestWebBlockTitleCanBeRenamed(t *testing.T) {
	appUi.ResetSmoke()
	doc := webBlockDoc(t, "web height=300", "https://example.com/guide")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	id := firstWebBlockID(t, s.Doc())
	lang := func() string {
		for i := range s.Doc().Blocks {
			if s.Doc().Blocks[i].ID == id {
				return s.Doc().Blocks[i].Language
			}
		}
		return ""
	}

	s.SetWebBlockName(id, `我的 "页面"`)
	spec, ok := s.WebBlockSpecFor(id)
	if !ok || spec.Name != `我的 "页面"` {
		t.Fatalf("name not written: %+v", spec)
	}
	if got := lang(); !strings.Contains(got, `name='我的 "页面"'`) {
		t.Fatalf("fence language = %q", got)
	}

	tt0 := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt0.Frame()
	r, ok := appUi.TargetBounds(webProbeID(id, "title"))
	if !ok {
		t.Fatalf("title has no bounds")
	}
	tt0.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt0.Frame()
	tt0.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt0.Frame()
	if !s.WebBlockRenaming(id) {
		t.Fatalf("double-clicking the title did not start renaming")
	}
	s.webRenameText = "双击改名"
	tt0.Frame()
	tt0.Key(0, ui.KeyEnter)
	tt0.Frame()
	if spec, _ := s.WebBlockSpecFor(id); spec.Name != "双击改名" || s.WebBlockRenaming(id) {
		t.Fatalf("Enter did not commit the name: %+v renaming=%v", spec, s.WebBlockRenaming(id))
	}

	s.SetWebBlockName(id, `我的 "页面"`)
	s.BeginWebRename(id)
	if !s.WebBlockRenaming(id) || s.webRenameText != `我的 "页面"` {
		t.Fatalf("rename did not start with the current name: %q", s.webRenameText)
	}
	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	if _, ok := appUi.TargetBounds(webProbeID(id, "rename")); !ok {
		t.Fatalf("rename field is not on screen")
	}

	s.webRenameText = "新名字"
	s.CommitWebRename(id)
	spec, _ = s.WebBlockSpecFor(id)
	if spec.Name != "新名字" || s.WebBlockRenaming(id) {
		t.Fatalf("rename not committed: %+v renaming=%v", spec, s.WebBlockRenaming(id))
	}

	s.SetWebBlockName(id, "")
	spec, _ = s.WebBlockSpecFor(id)
	if spec.Name != "" || strings.Contains(lang(), "name=") {
		t.Fatalf("empty name not removed: %+v %q", spec, lang())
	}
}
