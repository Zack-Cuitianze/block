package collab

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"golang.org/x/text/language"
)

// The production, development and relay builds compile the editor and copy
// its matching Go browser runtime before embedding these assets. No CDN.
//
//go:generate bun web/bundle.ts
//go:generate go run -C ../.. ./scripts/build-web.go
//go:embed web/index.html web/*.gz
var webFiles embed.FS

const webClientVersion = "3"

// The same invite may be opened by guests with different preferences. Never
// change the desktop theme or put the visitor's language in the shared link.
type webLanguage string

func (l webLanguage) Tr(zh, en string) string {
	if l == "zh-CN" {
		return zh
	}
	return en
}

func guestLanguage(r *http.Request) webLanguage {
	tags, _, _ := language.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	for _, tag := range tags {
		base, _, _ := tag.Raw()
		switch base.String() {
		case "zh":
			return "zh-CN"
		case "en":
			return "en"
		}
	}
	return "en"
}

// Both pages are static. Prepare them once, only if someone opens an invite.
// This also localizes the first paint and the message for disabled JavaScript.
var webPages = sync.OnceValue(func() map[webLanguage]string {
	index := template.Must(template.ParseFS(webFiles, "web/index.html"))
	pages := make(map[webLanguage]string, 2)
	for _, lang := range []webLanguage{"zh-CN", "en"} {
		var page strings.Builder
		if err := index.Execute(&page, lang); err != nil {
			panic(err)
		}
		pages[lang] = page.String()
	}
	return pages
})

var webEditorAvailable = func() bool {
	for _, name := range []string{"web/wasm_exec.js.gz", "web/editor.wasm.gz"} {
		f, err := webFiles.Open(name)
		if err != nil {
			return false
		}
		_ = f.Close()
	}
	return true
}()

func (rs *RelayServer) registerWebClient(mux *http.ServeMux) {
	mux.HandleFunc("GET /collab/{$}", rs.webAsset("text/html; charset=utf-8", "index.html"))
	mux.HandleFunc("GET /collab/client.js", rs.webAsset("text/javascript; charset=utf-8", "client.js.gz"))
	mux.HandleFunc("GET /collab/preview-worker.js", rs.webAsset("text/javascript; charset=utf-8", "preview-worker.js.gz"))
	mux.HandleFunc("GET /collab/client.css", rs.webAsset("text/css; charset=utf-8", "client.css.gz"))
	mux.HandleFunc("GET /collab/wasm_exec.js", rs.webAsset("text/javascript; charset=utf-8", "wasm_exec.js.gz"))
	mux.HandleFunc("GET /collab/editor.wasm", rs.webAsset("application/wasm", "editor.wasm.gz"))
}

func (rs *RelayServer) allowPeer(r *http.Request) bool {
	if rs.cfg.Mode != "embedded" {
		return true
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return ip.IsLoopback() || isLANPeer(ip)
}

func (rs *RelayServer) webAsset(kind, name string) http.HandlerFunc {
	path := "web/" + name
	tag := ""
	if strings.HasSuffix(name, ".gz") {
		if f, err := webFiles.Open(path); err == nil {
			h := sha256.New()
			_, _ = io.Copy(h, f)
			_ = f.Close()
			tag = fmt.Sprintf(`W/"%x"`, h.Sum(nil)[:12])
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !rs.allowPeer(r) {
			http.Error(w, guestLanguage(r).Tr("仅限局域网", "Local network access only"), http.StatusForbidden)
			return
		}
		if !webEditorAvailable {
			http.Error(w, guestLanguage(r).Tr("请更新发起人的 Block 或协同服务。", "Ask the host to update Block or the collaboration server."), http.StatusServiceUnavailable)
			return
		}
		h := w.Header()
		h.Set("Content-Type", kind)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Block-Web-Client", webClientVersion)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self'; frame-src blob:; style-src 'self' 'unsafe-inline'; img-src data: blob:; media-src blob:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if name == "index.html" {
			lang := guestLanguage(r)
			page := webPages()[lang]
			h.Set("Content-Length", fmt.Sprint(len(page)))
			h.Set("Content-Language", string(lang))
			h.Set("Vary", "Accept-Language")
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, page)
			}
			return
		}
		f, err := webFiles.Open(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		if tag != "" {
			// Revalidate the large, note-independent editor without caching documents.
			h.Set("Cache-Control", "private, no-cache")
			h.Set("ETag", tag)
			h.Set("Vary", "Accept-Encoding")
			if r.Header.Get("If-None-Match") == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				if r.Method == http.MethodHead {
					return
				}
				stream, err := gzip.NewReader(f)
				if err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				defer stream.Close()
				_, _ = io.Copy(w, stream)
				return
			}
			h.Set("Content-Encoding", "gzip")
		}
		if info, err := f.Stat(); err == nil {
			h.Set("Content-Length", fmt.Sprint(info.Size()))
		}
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, f)
		}
	}
}
