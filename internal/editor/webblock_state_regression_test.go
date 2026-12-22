package editor

import (
	"testing"

	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

// A window that goes full screen throws its native views away; the editor
// forgets its caches and must be able to ask the host for views again.
func TestWebBlockRequestsAgainAfterForgetWebViews(t *testing.T) {
	doc := webBlockDoc(t, "web", "https://example.com/after-forget")
	s := NewSession("/tmp/web.md", doc, nil, nil)
	asked := 0
	s.OnWebView = func(model.BlockID, WebSpec) (ui.NativeWebView, bool) {
		asked++
		return nil, false
	}
	tt := ui.NewTester(makeSessionView(s, false), 900, 700)
	tt.Frame()
	if asked != 1 {
		t.Fatalf("first frame asked for %d views, want 1", asked)
	}
	s.ForgetWebViews()
	tt.Frame()
	if asked != 2 {
		t.Fatalf("after ForgetWebViews the editor asked for %d views, want 2", asked)
	}
}
