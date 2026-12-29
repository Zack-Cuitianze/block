package modals

import (
	"net/url"
	"strings"
	"testing"

	internalui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func TestWebBlockDialogValidatesAndNormalizes(t *testing.T) {
	cases := []struct {
		name    string
		kind    WebBlockKind
		url     string
		host    string
		path    string
		wantURL string
		wantErr bool
	}{
		{name: "bare domain gets https", kind: WebBlockInternet, url: "example.com/docs", wantURL: "https://example.com/docs"},
		{name: "credentials are refused", kind: WebBlockInternet, url: "https://me:secret@example.com", wantErr: true},
		{name: "incomplete address is refused", kind: WebBlockInternet, url: "https://", wantErr: true},
		{name: "localhost is a local site", kind: WebBlockLocalSite, host: "localhost:3000", wantURL: "http://localhost:3000"},
		{name: "port counts as a local site", kind: WebBlockLocalSite, host: "127.0.0.1:8765", wantURL: "http://127.0.0.1:8765"},
		{name: "a bare word is not a site", kind: WebBlockLocalSite, host: "notes", wantErr: true},
		{name: "html files only", kind: WebBlockLocalFile, path: "/tmp/page.txt", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{webBlockKind: tc.kind, webBlockURL: tc.url, webBlockHost: tc.host, webBlockPath: tc.path}
			var got *WebBlockResult
			m.webBlockSubmit = func(r WebBlockResult) { got = &r }
			m.submitWebBlock()
			if tc.wantErr {
				if got != nil {
					t.Fatalf("submitted %+v, want an inline error", *got)
				}
				if strings.TrimSpace(m.webBlockErr) == "" {
					t.Fatal("no inline error was set")
				}
				return
			}
			if got == nil {
				t.Fatalf("no result, error = %q", m.webBlockErr)
			}
			if got.URL != tc.wantURL {
				t.Fatalf("URL = %q, want %q", got.URL, tc.wantURL)
			}
		})
	}
}

func TestWebBlockDialogKeepsTheNameForEveryKind(t *testing.T) {
	cases := []struct {
		kind WebBlockKind
		url  string
		host string
		path string
	}{
		{kind: WebBlockInternet, url: "example.com"},
		{kind: WebBlockLocalSite, host: "127.0.0.1:8765"},
		{kind: WebBlockLocalFile, path: "/tmp/page.html"},
	}
	for _, tc := range cases {
		m := &Manager{
			webBlockKind: tc.kind,
			webBlockURL:  tc.url,
			webBlockHost: tc.host,
			webBlockPath: tc.path,
			webBlockName: "我的页面",
		}
		var got *WebBlockResult
		m.webBlockSubmit = func(r WebBlockResult) { got = &r }
		m.submitWebBlock()
		if got == nil {
			t.Fatalf("kind %v: no result, error = %q", tc.kind, m.webBlockErr)
		}
		if got.Name != "我的页面" {
			t.Fatalf("kind %v: name = %q, want 我的页面", tc.kind, got.Name)
		}
	}
}

func TestWebBlockPickerKeepsTheTypedName(t *testing.T) {
	m, _, _ := setupManager(t)
	var got *WebBlockResult
	m.OpenWebBlockPicker(nil, func(r WebBlockResult) { got = &r })

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			m.RenderModals(c)
		})
	}, 900, 720)

	click := func(probe string) {
		t.Helper()
		r, ok := internalui.TargetBounds(probe)
		if !ok {
			t.Fatalf("missing probe %q", probe)
		}
		tt.ClickAt(r.X+r.W*0.5, r.Y+r.H*0.5)
		tt.Frame()
	}

	click("web-block-url")
	tt.Type("example.com")
	click("web-block-name")
	tt.Type("MyPage")
	click("web-block-add")

	if got == nil {
		t.Fatalf("dialog did not submit, error = %q", m.webBlockErr)
	}
	if got.Name != "MyPage" {
		t.Fatalf("submitted name = %q, want MyPage", got.Name)
	}
	if got.URL != "https://example.com" {
		t.Fatalf("submitted URL = %q", got.URL)
	}
}

func TestFileURLEscapesReservedCharacters(t *testing.T) {
	got := fileURL("/tmp/my site/a#b?c%d.html")
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("fileURL made an unparseable URL: %v", err)
	}
	if u.Scheme != "file" {
		t.Fatalf("scheme = %q", u.Scheme)
	}
	if got == "file:///tmp/my site/a#b?c%d.html" {
		t.Fatal("reserved characters were not escaped")
	}
	if !strings.Contains(got, "%23") || !strings.Contains(got, "%3F") || !strings.Contains(got, "%25") {
		t.Fatalf("fileURL = %q, want escaped # ? %%", got)
	}
}
