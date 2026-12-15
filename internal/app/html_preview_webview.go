package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"block/internal/files"
	"block/internal/media"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	htmlPreviewMaxCached        = 6
	htmlPreviewPlaceholderCardW = float32(440)
	htmlPreviewShellName        = "__block_shell.html"
	htmlPreviewVideoPosterName  = "__block_poster.jpg"
	htmlPreviewPathPrefix       = "/__p/"
)

const htmlPreviewPreloadScript = `(function(){
  var imgCount = 0;
  function enhance(root) {
    if (!root || root.nodeType !== 1 && root.nodeType !== 9) return;
    if (root.tagName === 'IMG') {
      if (root.__blkSeen) return;
      root.__blkSeen = 1;
      imgCount++;
      if (!root.hasAttribute('decoding')) root.setAttribute('decoding', 'async');
      if (imgCount > 6 && !root.hasAttribute('loading')) root.setAttribute('loading', 'lazy');
      return;
    }
    if (root.tagName === 'VIDEO') {
      if (!root.hasAttribute('preload')) root.setAttribute('preload', 'metadata');
      return;
    }
    if (!root.querySelectorAll) return;
    var imgs = root.querySelectorAll('img');
    for (var i = 0; i < imgs.length; i++) {
      var im = imgs[i];
      if (im.__blkSeen) continue;
      im.__blkSeen = 1;
      imgCount++;
      if (!im.hasAttribute('decoding')) im.setAttribute('decoding', 'async');
      if (imgCount > 6 && !im.hasAttribute('loading')) im.setAttribute('loading', 'lazy');
    }
    var vids = root.querySelectorAll('video');
    for (var j = 0; j < vids.length; j++) {
      var vd = vids[j];
      if (!vd.hasAttribute('preload')) vd.setAttribute('preload', 'metadata');
    }
  }
  try {
    var obs = new MutationObserver(function(muts) {
      for (var i = 0; i < muts.length; i++) {
        var added = muts[i].addedNodes;
        for (var j = 0; j < added.length; j++) {
          if (added[j].nodeType === 1) enhance(added[j]);
        }
      }
    });
    obs.observe(document.documentElement || document, { childList: true, subtree: true });
    document.addEventListener('DOMContentLoaded', function() {
      enhance(document);
      obs.disconnect();
    }, { once: true });
  } catch (_) {}
})();`

type previewShellKind uint8

const (
	previewKindHTML previewShellKind = iota
	previewKindPDF
	previewKindVideo
	previewKindAudio
	previewKindImage
)

func classifyPreviewShellKind(surf *TabSurface) previewShellKind {
	if surf == nil {
		return previewKindHTML
	}
	switch {
	case surf.IsHTML:
		return previewKindHTML
	case surf.IsPDF:
		return previewKindPDF
	case surf.IsVideo:
		return previewKindVideo
	case surf.IsAudio:
		return previewKindAudio
	default:
		return previewKindImage
	}
}

type previewThemeColors struct {
	bg     string
	fg     string
	cardBg string
	border string
}

func previewThemeFromPalette(pal theme.Palette) previewThemeColors {
	return previewThemeColors{
		bg:     stagePaletteHex(pal.Paper),
		fg:     stagePaletteHex(pal.Text),
		cardBg: stagePaletteHex(pal.Card),
		border: stagePaletteHex(pal.Hairline),
	}
}

var (
	htmlPreviewRuntimeOnce sync.Once
	htmlPreviewRuntimeErr  error
	htmlPreviewPort        int
	htmlPreviewBaseHost    string
	htmlPreviewServer      *http.Server
)

type htmlPreviewSession struct {
	inlineTarget *model.VerifiedFileTarget
	page         *mygo.Page
	dir          string
	entryName    string
	filePath     string
	kind         previewShellKind
	isSVG        bool
	getLiveHTML  func() (string, bool)
	getTheme     func() previewThemeColors
}

var htmlPreviewSessions = struct {
	mu sync.RWMutex
	m  map[string]*htmlPreviewSession
}{
	m: make(map[string]*htmlPreviewSession),
}

func newHTMLPreviewToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func registerHTMLPreviewSession(token string, sess *htmlPreviewSession) {
	if token == "" || sess == nil {
		return
	}
	htmlPreviewSessions.mu.Lock()
	htmlPreviewSessions.m[token] = sess
	htmlPreviewSessions.mu.Unlock()
}

func unregisterHTMLPreviewSession(token string) {
	if token == "" {
		return
	}
	htmlPreviewSessions.mu.Lock()
	delete(htmlPreviewSessions.m, token)
	htmlPreviewSessions.mu.Unlock()
}

func lookupHTMLPreviewSession(token string) (*htmlPreviewSession, bool) {
	if token == "" {
		return nil, false
	}
	htmlPreviewSessions.mu.RLock()
	sess, ok := htmlPreviewSessions.m[token]
	htmlPreviewSessions.mu.RUnlock()
	return sess, ok
}

// RegisterHTMLPreviewRuntime starts the in-process read-only 127.0.0.1 HTTP/1.1 streaming server once.
func RegisterHTMLPreviewRuntime() error {
	htmlPreviewRuntimeOnce.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			htmlPreviewRuntimeErr = err
			return
		}
		tcpAddr, ok := ln.Addr().(*net.TCPAddr)
		if !ok || tcpAddr.Port <= 0 {
			_ = ln.Close()
			htmlPreviewRuntimeErr = errors.New("failed to determine local preview server port")
			return
		}
		htmlPreviewPort = tcpAddr.Port
		htmlPreviewBaseHost = fmt.Sprintf("127.0.0.1:%d", htmlPreviewPort)
		srv := &http.Server{
			Handler:           http.HandlerFunc(serveHTMLPreviewHTTP),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		htmlPreviewServer = srv
		go func() {
			if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				files.LogWarnf("local preview http server stopped: %v", serveErr)
			}
		}()
	})
	return htmlPreviewRuntimeErr
}

func normalizeHTMLPreviewRelPath(rawPath, entryName string) (string, error) {
	if strings.ContainsRune(rawPath, 0) {
		return "", errors.New("invalid html preview asset path")
	}
	clean := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if clean == "" || clean == "." {
		return entryName, nil
	}
	return clean, nil
}

func htmlPreviewContentTypeForFile(relPath string, f *os.File) string {
	ext := strings.ToLower(path.Ext(relPath))
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".xhtml":
		return "application/xhtml+xml; charset=utf-8"
	case ".js", ".mjs", ".cjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".apng":
		return "image/apng"
	case ".bmp":
		return "image/bmp"
	case ".ico":
		return "image/x-icon"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov", ".qt":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".ogv":
		return "video/ogg"
	case ".avi":
		return "video/x-msvideo"
	case ".mpg", ".mpeg", ".m2v":
		return "video/mpeg"
	case ".3gp":
		return "video/3gpp"
	case ".3g2":
		return "video/3gpp2"
	case ".m2ts":
		return "video/mp2t"
	case ".dv":
		return "video/x-dv"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".opus":
		return "audio/opus"
	case ".pdf":
		return "application/pdf"
	case ".wasm":
		return "application/wasm"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".glb":
		return "model/gltf-binary"
	case ".gltf":
		return "model/gltf+json"
	}
	if mt := mime.TypeByExtension(ext); mt != "" {
		return mt
	}
	if f != nil {
		var buf [512]byte
		n, _ := f.Read(buf[:])
		_, _ = f.Seek(0, io.SeekStart)
		if n > 0 {
			return http.DetectContentType(buf[:n])
		}
	}
	return "application/octet-stream"
}

var errHTMLPreviewPathBlocked = errors.New("html preview asset path blocked")

func isHTMLPreviewASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isHTMLPreviewRelativeSubpath(rel string) bool {
	if rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func htmlPreviewFileURLToLocalPath(u *url.URL) (string, bool) {
	if u == nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	rawPath := u.Path
	host := strings.TrimSpace(u.Host)
	if strings.ContainsRune(rawPath, 0) || strings.ContainsRune(host, 0) {
		return "", false
	}
	if runtime.GOOS == "windows" {
		switch {
		case host == "" || strings.EqualFold(host, "localhost"):
			if len(rawPath) >= 3 && rawPath[0] == '/' && isHTMLPreviewASCIIAlpha(rawPath[1]) && rawPath[2] == ':' {
				rawPath = rawPath[1:]
			}
			if len(rawPath) == 2 && isHTMLPreviewASCIIAlpha(rawPath[0]) && rawPath[1] == ':' {
				rawPath += "/"
			}
		case len(host) == 2 && isHTMLPreviewASCIIAlpha(host[0]) && host[1] == ':':
			if rawPath == "" {
				rawPath = "/"
			}
			rawPath = host + rawPath
		default:
			rawPath = "//" + host + rawPath
		}
	} else {
		if host != "" && !strings.EqualFold(host, "localhost") {
			return "", false
		}
		if !strings.HasPrefix(rawPath, "/") {
			return "", false
		}
	}
	localPath := filepath.Clean(filepath.FromSlash(rawPath))
	if localPath == "" || !filepath.IsAbs(localPath) {
		return "", false
	}
	return localPath, true
}

func htmlPreviewLocalFileURL(token, relSlash, rawQuery, escapedFragment string) string {
	segs := strings.Split(relSlash, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	target := fmt.Sprintf("http://%s%s%s/%s", htmlPreviewBaseHost, htmlPreviewPathPrefix, token, strings.Join(segs, "/"))
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	if escapedFragment != "" {
		target += "#" + escapedFragment
	}
	return target
}

// hasCrossVolumeSymlinkSegment walks each existing path component with os.Lstat
// (never following reparse points into remote/other volumes) and reports whether
// any symlink/junction points outside expectedVol on Windows.
func hasCrossVolumeSymlinkSegment(localPath, expectedVol string) bool {
	vol := filepath.VolumeName(localPath)
	if !strings.EqualFold(vol, expectedVol) {
		return true
	}
	rest := strings.TrimPrefix(localPath[len(vol):], string(os.PathSeparator))
	if rest == "" {
		return false
	}
	cur := vol + string(os.PathSeparator)
	for _, seg := range strings.Split(rest, string(os.PathSeparator)) {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			return true
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(cur)
			if err != nil {
				return true
			}
			linkTarget = strings.TrimPrefix(linkTarget, `\??\`)
			if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, `\\`) {
				if !strings.EqualFold(filepath.VolumeName(linkTarget), expectedVol) {
					return true
				}
			}
		}
	}
	return false
}

func htmlPreviewTargetForFileURL(
	u *url.URL,
	baseDir, baseToken string,
	entry *htmlPreviewEntry,
	getTheme func() previewThemeColors,
	userInitiated bool,
) (string, bool) {
	if entry == nil || entry.kind != previewKindHTML {
		return "", false
	}
	localPath, ok := htmlPreviewFileURLToLocalPath(u)
	if !ok {
		return "", false
	}

	// Decide same-volume vs cross-volume purely from paths before touching the
	// filesystem so non-user-initiated UNC links never trigger SMB I/O.
	var (
		sameVolume bool
		relSlash   string
		volumeRoot string
	)
	if rel, relErr := filepath.Rel(baseDir, localPath); relErr == nil && isHTMLPreviewRelativeSubpath(rel) {
		sameVolume = true
		relSlash = filepath.ToSlash(rel)
	} else if runtime.GOOS == "windows" {
		if !userInitiated {
			return "", false
		}
		vol := filepath.VolumeName(localPath)
		if vol == "" {
			return "", false
		}
		if len(vol) == 2 && isHTMLPreviewASCIIAlpha(vol[0]) && vol[1] == ':' {
			vol = strings.ToUpper(vol)
		}
		volumeRoot = vol + string(os.PathSeparator)
		volRel, volErr := filepath.Rel(volumeRoot, localPath)
		if volErr != nil || !isHTMLPreviewRelativeSubpath(volRel) {
			return "", false
		}
		relSlash = filepath.ToSlash(volRel)
	} else {
		return "", false
	}

	if sameVolume && !userInitiated && runtime.GOOS == "windows" {
		if hasCrossVolumeSymlinkSegment(localPath, filepath.VolumeName(baseDir)) {
			return "", false
		}
	}

	info, err := os.Stat(localPath)
	if err != nil || info.IsDir() {
		return "", false
	}
	if sameVolume && !userInitiated && runtime.GOOS == "windows" {
		if resolved, evalErr := filepath.EvalSymlinks(localPath); evalErr != nil ||
			!strings.EqualFold(filepath.VolumeName(resolved), filepath.VolumeName(baseDir)) {
			return "", false
		}
	}

	targetToken := baseToken
	if !sameVolume {
		volTok, tokOK := entry.ensureVolumeToken(volumeRoot, getTheme)
		if !tokOK {
			return "", false
		}
		targetToken = volTok
	}
	return htmlPreviewLocalFileURL(targetToken, relSlash, u.RawQuery, u.EscapedFragment()), true
}

func openHTMLPreviewFile(baseDir, relPath string) (*os.File, os.FileInfo, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, nil, errHTMLPreviewPathBlocked
	}
	f, err := os.Open(filepath.Join(baseDir, filepath.FromSlash(relPath)))
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, os.ErrNotExist
	}
	return f, info, nil
}

func setHTMLPreviewSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
}

func parsePreviewTokenAndPath(urlPath string) (token string, rest string, ok bool) {
	if !strings.HasPrefix(urlPath, htmlPreviewPathPrefix) {
		return "", "", false
	}
	tail := urlPath[len(htmlPreviewPathPrefix):]
	slash := strings.IndexByte(tail, '/')
	if slash <= 0 {
		return "", "", false
	}
	token = tail[:slash]
	rest = tail[slash:]
	if len(token) != 32 {
		return "", "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", "", false
		}
	}
	return token, rest, true
}

func etagMatches(ifNoneMatch, etag string) bool {
	if strings.TrimSpace(ifNoneMatch) == "" || etag == "" {
		return false
	}
	if strings.TrimSpace(ifNoneMatch) == "*" {
		return true
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		p := strings.TrimSpace(part)
		p = strings.TrimPrefix(p, "W/")
		if p == etag {
			return true
		}
	}
	return false
}

func renderPreviewShellHTML(sess *htmlPreviewSession, rev string) string {
	tc := previewThemeColors{bg: "#ffffff", fg: "#1a1a1a", cardBg: "#f7f7f7", border: "#e2e2e2"}
	if sess.getTheme != nil {
		tc = sess.getTheme()
	}
	escapedSrc := "./" + url.PathEscape(sess.entryName)
	if rev != "" {
		escapedSrc += "?v=" + url.QueryEscape(rev)
	}
	escapedTitle := html.EscapeString(sess.entryName)

	switch sess.kind {
	case previewKindVideo:
		posterSrc := "./" + htmlPreviewVideoPosterName
		if rev != "" {
			posterSrc += "?v=" + url.QueryEscape(rev)
		}
		videoSrc := escapedSrc + "#t=0.001"
		return fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<style>
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:100%%;height:100%%;overflow:hidden;background:%s;color:%s;font-family:-apple-system,BlinkMacSystemFont,sans-serif}
body{display:flex;align-items:center;justify-content:center}
video{max-width:100%%;max-height:100%%;width:100%%;height:100%%;object-fit:contain;outline:none;background:transparent}
#err{display:none;padding:16px 24px;border-radius:10px;background:%s;border:1px solid %s;font-size:14px}
</style></head><body>
<video id="v" controls playsinline preload="metadata" poster="%s" src="%s"></video>
<div id="err">当前视频格式不支持预览</div>
<script>
var v=document.getElementById('v'),err=document.getElementById('err');
v.addEventListener('error',function(){v.style.display='none';err.style.display='block';});
window.__blockSetTheme=function(bg,fg,cardBg,border){
  document.documentElement.style.background=bg;
  document.body.style.background=bg;
  document.body.style.color=fg;
  err.style.background=cardBg;
  err.style.borderColor=border;
};
window.addEventListener('keydown',function(e){
  if(e.metaKey||e.ctrlKey||e.altKey)return;
  if(e.code==='Space'){e.preventDefault();v.paused?v.play():v.pause();}
  else if(e.code==='ArrowLeft'){e.preventDefault();v.currentTime=Math.max(0,v.currentTime-5);}
  else if(e.code==='ArrowRight'){e.preventDefault();v.currentTime=Math.min(v.duration||Infinity,v.currentTime+5);}
  else if(e.code==='ArrowUp'){e.preventDefault();v.volume=Math.min(1,v.volume+0.1);}
  else if(e.code==='ArrowDown'){e.preventDefault();v.volume=Math.max(0,v.volume-0.1);}
  else if(e.key==='m'||e.key==='M'){e.preventDefault();v.muted=!v.muted;}
  else if(e.key==='f'||e.key==='F'){e.preventDefault();if(document.fullscreenElement){document.exitFullscreen();}else if(v.requestFullscreen){v.requestFullscreen();}}
});
</script></body></html>`, tc.bg, tc.fg, tc.cardBg, tc.border, html.EscapeString(posterSrc), html.EscapeString(videoSrc))

	case previewKindAudio:
		return fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<style>
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:100%%;height:100%%;overflow:hidden;background:%s;color:%s;font-family:-apple-system,BlinkMacSystemFont,sans-serif}
body{display:flex;align-items:center;justify-content:center;padding:24px}
#card{width:min(460px,100%%);padding:24px;border-radius:14px;background:%s;border:1px solid %s;display:flex;flex-direction:column;gap:16px}
#title{font-size:15px;font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
audio{width:100%%;outline:none}
</style></head><body>
<div id="card"><div id="title">%s</div><audio controls preload="metadata" src="%s"></audio></div>
<script>
var card=document.getElementById('card');
window.__blockSetTheme=function(bg,fg,cardBg,border){
  document.documentElement.style.background=bg;
  document.body.style.background=bg;
  document.body.style.color=fg;
  card.style.background=cardBg;
  card.style.borderColor=border;
};
</script></body></html>`, tc.bg, tc.fg, tc.cardBg, tc.border, escapedTitle, html.EscapeString(escapedSrc))

	default: // previewKindImage (SVG + raster/animated images)
		return fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<style>
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:100%%;height:100%%;overflow:hidden;background:%s;color:%s;user-select:none;-webkit-user-select:none}
#stage{width:100%%;height:100%%;display:flex;align-items:center;justify-content:center;cursor:grab;overflow:hidden}
#stage.dragging{cursor:grabbing}
#img{max-width:100%%;max-height:100%%;transform-origin:center center;will-change:transform;pointer-events:none}
</style></head><body>
<div id="stage"><img id="img" src="%s" alt="%s" decoding="async"></div>
<script>
var stage=document.getElementById('stage'),img=document.getElementById('img');
var scale=1,fitMode=true,tx=0,ty=0,dragging=false,sx=0,sy=0;
function apply(){
  if(fitMode){
    img.style.maxWidth='100%%';
    img.style.maxHeight='100%%';
    img.style.transform='translate('+tx+'px,'+ty+'px) scale('+scale+')';
  }else{
    img.style.maxWidth='none';
    img.style.maxHeight='none';
    img.style.transform='translate('+tx+'px,'+ty+'px) scale('+scale+')';
  }
}
window.__blockSetZoom=function(z,fit){
  fitMode=!!fit;
  scale=fitMode?1:Math.max(0.1,Math.min(16,Number(z)||1));
  if(fitMode){tx=0;ty=0;}
  apply();
};
window.__blockSetTheme=function(bg,fg){
  document.documentElement.style.background=bg;
  document.body.style.background=bg;
  document.body.style.color=fg;
};
stage.addEventListener('wheel',function(e){
  e.preventDefault();
  fitMode=false;
  var sens=e.ctrlKey?0.01:0.0025;
  var factor=Math.exp(-e.deltaY*sens);
  var prev=scale;
  scale=Math.max(0.1,Math.min(16,scale*factor));
  var ratio=scale/prev;
  var rect=stage.getBoundingClientRect();
  var cx=e.clientX-(rect.left+rect.width/2);
  var cy=e.clientY-(rect.top+rect.height/2);
  tx=cx-(cx-tx)*ratio;
  ty=cy-(cy-ty)*ratio;
  apply();
},{passive:false});
stage.addEventListener('mousedown',function(e){
  if(e.button!==0)return;
  dragging=true;sx=e.clientX-tx;sy=e.clientY-ty;
  stage.classList.add('dragging');
});
window.addEventListener('mousemove',function(e){
  if(!dragging)return;
  tx=e.clientX-sx;ty=e.clientY-sy;
  apply();
});
window.addEventListener('mouseup',function(){
  if(!dragging)return;
  dragging=false;
  stage.classList.remove('dragging');
});
stage.addEventListener('dblclick',function(){
  fitMode=true;scale=1;tx=0;ty=0;
  apply();
});
apply();
</script></body></html>`, tc.bg, tc.fg, html.EscapeString(escapedSrc), escapedTitle)
	}
}

func serveHTMLPreviewHTTP(w http.ResponseWriter, r *http.Request) {
	setHTMLPreviewSecurityHeaders(w.Header())

	if r == nil || r.URL == nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.User != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	token, restPath, ok := parsePreviewTokenAndPath(r.URL.Path)
	viaReferer := false
	refRestPath := ""
	if !ok {
		// Support root-relative asset URLs (e.g. /assets/app.js) referenced by
		// same-origin preview pages via their same-origin Referer token.
		if ref := strings.TrimSpace(r.Referer()); ref != "" && htmlPreviewBaseHost != "" {
			if refURL, err := url.Parse(ref); err == nil &&
				strings.EqualFold(refURL.Scheme, "http") &&
				strings.EqualFold(refURL.Host, htmlPreviewBaseHost) {
				if refToken, refRest, refOK := parsePreviewTokenAndPath(refURL.Path); refOK {
					token = refToken
					restPath = r.URL.Path
					refRestPath = refRest
					ok = true
					viaReferer = true
				}
			}
		}
	}
	if !ok {
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	sess, ok := lookupHTMLPreviewSession(token)
	if !ok || sess == nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	relPath, err := normalizeHTMLPreviewRelPath(restPath, sess.entryName)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// 根相对路径（/assets/x）仍优先按发起页所在目录找，找不到再回到预览根。
	if viaReferer {
		baseEntry := sess.entryName
		if baseEntry == "" && refRestPath != "" {
			if normRef, refErr := normalizeHTMLPreviewRelPath(refRestPath, ""); refErr == nil {
				baseEntry = normRef
			}
		}
		if entryDir := path.Dir(baseEntry); entryDir != "." && entryDir != "" {
			cand := path.Join(entryDir, relPath)
			if info, statErr := os.Stat(filepath.Join(sess.dir, filepath.FromSlash(cand))); statErr == nil && info.Mode().IsRegular() {
				relPath = cand
			}
		}
	}

	if relPath == htmlPreviewShellName && sess.kind != previewKindHTML && sess.kind != previewKindPDF {
		shellHTML := renderPreviewShellHTML(sess, r.URL.Query().Get("v"))
		data := []byte(shellHTML)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
		return
	}

	if relPath == htmlPreviewVideoPosterName && sess.kind == previewKindVideo {
		entryAbsPath := sess.filePath
		if entryAbsPath == "" && sess.dir != "" && sess.entryName != "" {
			entryAbsPath = filepath.Join(sess.dir, sess.entryName)
		}
		if entryAbsPath == "" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		res, err := media.ExtractVideoPoster(ctx, entryAbsPath)
		if err != nil || len(res.JPEG) == 0 {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.Itoa(len(res.JPEG)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(res.JPEG)
		}
		return
	}

	if relPath == sess.entryName && sess.getLiveHTML != nil {
		if live, hasLive := sess.getLiveHTML(); hasLive {
			data := []byte(live)
			w.Header().Set("Cache-Control", "no-cache")
			if sess.isSVG {
				w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			} else {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}
	}

	var f *os.File
	var info os.FileInfo
	if sess.inlineTarget != nil {
		if sess.kind == previewKindHTML {
			w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'self' data: blob:; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'")
		}
		f, info, err = openInlineAsset(sess.inlineTarget, relPath)
	} else {
		f, info, err = openHTMLPreviewFile(sess.dir, relPath)
	}
	if err != nil {
		switch {
		case errors.Is(err, errHTMLPreviewPathBlocked):
			http.Error(w, "forbidden", http.StatusForbidden)
		case os.IsNotExist(err):
			http.Error(w, "not found", http.StatusNotFound)
		default:
			http.Error(w, "unable to read preview asset", http.StatusInternalServerError)
		}
		return
	}
	defer f.Close()

	etag := fmt.Sprintf("\"%x-%x\"", info.Size(), info.ModTime().UnixNano())
	w.Header().Set("ETag", etag)

	isEntryDoc := relPath == sess.entryName && (sess.kind == previewKindHTML || sess.isSVG)
	if viaReferer {
		w.Header().Add("Vary", "Referer")
		w.Header().Set("Cache-Control", "no-store")
	} else if isEntryDoc {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=300, must-revalidate")
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	w.Header().Set("Content-Type", htmlPreviewContentTypeForFile(relPath, f))
	http.ServeContent(w, r, filepath.Base(relPath), info.ModTime(), f)
}

func isExternalHTTPURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

// isHTMLPreviewAppScheme 只放行交给系统处理的邮件、电话链接。
func isHTMLPreviewAppScheme(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "mailto", "tel", "sms", "facetime":
		return true
	}
	return false
}

func isHTMLPreviewLocalURL(rawURL, token string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.EqualFold(trimmed, "about:blank") {
		return true
	}
	return isAllowedHTMLPreviewNavigation(trimmed, token)
}

func isAllowedHTMLPreviewNavigation(rawURL, token string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if strings.EqualFold(trimmed, "about:blank") {
		return true
	}
	if strings.TrimSpace(token) == "" || htmlPreviewBaseHost == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	if !strings.EqualFold(u.Host, htmlPreviewBaseHost) {
		return false
	}
	return strings.HasPrefix(u.Path, htmlPreviewPathPrefix+token+"/")
}

func htmlPreviewEntryURL(token, entryName string, kind previewShellKind, rev uint64) string {
	target := entryName
	if kind != previewKindHTML && kind != previewKindPDF {
		target = htmlPreviewShellName
	}
	segs := strings.Split(target, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("http://%s%s%s/%s?v=%d", htmlPreviewBaseHost, htmlPreviewPathPrefix, token, strings.Join(segs, "/"), rev)
}

type htmlPreviewEntry struct {
	path        string
	token       string
	win         *mygo.Window
	wv          *mygo.WebView
	page        *mygo.Page
	unsubNav    func()
	entryName   string
	kind        previewShellKind
	lastRev     uint64
	lastUsed    uint64
	pageZoom    float64
	lastZoom    float32
	lastZoomFit bool
	zoomSynced  bool
	surf        atomic.Pointer[TabSurface]

	extraMu     sync.Mutex
	extraTokens map[string]string
	destroyed   bool
}

func (e *htmlPreviewEntry) ensureVolumeToken(volumeRoot string, getTheme func() previewThemeColors) (string, bool) {
	if e == nil || e.kind != previewKindHTML || strings.TrimSpace(volumeRoot) == "" {
		return "", false
	}
	key := strings.ToLower(volumeRoot)
	e.extraMu.Lock()
	if e.destroyed {
		e.extraMu.Unlock()
		return "", false
	}
	if tok, ok := e.extraTokens[key]; ok {
		e.extraMu.Unlock()
		return tok, true
	}
	e.extraMu.Unlock()

	tok, err := newHTMLPreviewToken()
	if err != nil {
		return "", false
	}

	e.extraMu.Lock()
	if e.destroyed {
		e.extraMu.Unlock()
		return "", false
	}
	if existing, ok := e.extraTokens[key]; ok {
		e.extraMu.Unlock()
		return existing, true
	}
	if e.extraTokens == nil {
		e.extraTokens = make(map[string]string)
	}
	e.extraTokens[key] = tok
	registerHTMLPreviewSession(tok, &htmlPreviewSession{
		page:     e.page,
		dir:      volumeRoot,
		kind:     previewKindHTML,
		getTheme: getTheme,
	})
	e.extraMu.Unlock()
	return tok, true
}

func (e *htmlPreviewEntry) isLocalURL(rawURL string) bool {
	if e == nil {
		return isHTMLPreviewLocalURL(rawURL, "")
	}
	if isHTMLPreviewLocalURL(rawURL, e.token) {
		return true
	}
	e.extraMu.Lock()
	defer e.extraMu.Unlock()
	for _, tok := range e.extraTokens {
		if isHTMLPreviewLocalURL(rawURL, tok) {
			return true
		}
	}
	return false
}

func (e *htmlPreviewEntry) destroy() {
	if e == nil {
		return
	}
	e.extraMu.Lock()
	e.destroyed = true
	extra := make([]string, 0, len(e.extraTokens))
	for _, tok := range e.extraTokens {
		extra = append(extra, tok)
	}
	e.extraTokens = nil
	e.extraMu.Unlock()

	unregisterHTMLPreviewSession(e.token)
	for _, tok := range extra {
		unregisterHTMLPreviewSession(tok)
	}
	if e.unsubNav != nil {
		e.unsubNav()
		e.unsubNav = nil
	}
	if e.wv != nil && !e.wv.IsDestroyed() {
		e.wv.Destroy()
	}
	e.wv = nil
	e.page = nil
}

type htmlPreviewController struct {
	w *Workspace

	mu        sync.Mutex
	entries   map[string]*htmlPreviewEntry
	useClock  uint64
	failedWin *mygo.Window
	failedErr map[string]string
	lastTheme previewThemeColors
}

func newHTMLPreviewController(w *Workspace) *htmlPreviewController {
	return &htmlPreviewController{
		w:         w,
		entries:   make(map[string]*htmlPreviewEntry),
		failedErr: make(map[string]string),
	}
}

func (c *htmlPreviewController) currentTheme() previewThemeColors {
	c.mu.Lock()
	tc := c.lastTheme
	c.mu.Unlock()
	return tc
}

func (c *htmlPreviewController) ensureEntry(win *mygo.Window, pal theme.Palette, surf *TabSurface, rev uint64) (*htmlPreviewEntry, string, bool) {
	if c == nil || surf == nil || strings.TrimSpace(surf.Path) == "" {
		return nil, "", false
	}
	cleanPath := filepath.Clean(surf.Path)
	kind := classifyPreviewShellKind(surf)
	tc := previewThemeFromPalette(pal)

	c.mu.Lock()
	c.lastTheme = tc
	if win == nil || win.IsDestroyed() {
		c.mu.Unlock()
		return nil, "", false
	}
	if existing, ok := c.entries[cleanPath]; ok {
		if existing.wv != nil && !existing.wv.IsDestroyed() && existing.win == win && existing.kind == kind {
			c.useClock++
			existing.lastUsed = c.useClock
			existing.surf.Store(surf)
			page := existing.page
			needReload := existing.lastRev != rev
			// 用户正在预览里浏览外部网页时不把他拽回来，等退回本地页再刷新。
			if needReload && page != nil && !existing.isLocalURL(page.URL()) {
				needReload = false
			} else {
				existing.lastRev = rev
			}
			targetURL := htmlPreviewEntryURL(existing.token, existing.entryName, existing.kind, rev)
			c.mu.Unlock()
			if needReload && page != nil && existing.kind == previewKindHTML && existing.isLocalURL(page.URL()) && page.URL() != "" && !strings.EqualFold(page.URL(), "about:blank") {
				// 原地刷新，不往浏览历史里塞一条同页记录。
				page.ReloadIgnoringCache()
			} else if needReload && page != nil {
				if err := page.LoadURL(targetURL); err != nil {
					files.LogWarnf("reload html preview URL %s failed: %v", targetURL, err)
				}
			}
			return existing, "", false
		}
		delete(c.entries, cleanPath)
		c.mu.Unlock()
		existing.destroy()
		c.mu.Lock()
	}

	if c.failedWin == win {
		if errMsg, ok := c.failedErr[cleanPath]; ok && errMsg != "" {
			c.mu.Unlock()
			return nil, errMsg, false
		}
	} else {
		c.failedWin = win
		clear(c.failedErr)
	}
	c.mu.Unlock()

	if err := RegisterHTMLPreviewRuntime(); err != nil {
		files.LogErrorf("register html preview runtime failed: %v", err)
		c.recordFailure(win, cleanPath, err.Error())
		return nil, err.Error(), false
	}

	token, err := newHTMLPreviewToken()
	if err != nil {
		c.recordFailure(win, cleanPath, err.Error())
		return nil, err.Error(), false
	}

	pageOpts := mygo.PageOptions{
		DevTools:         mygo.DevToolsDisabled,
		PinchZoom:        true,
		PictureInPicture: true,
		SwipeNavigation:  true,
	}
	if kind == previewKindHTML {
		pageOpts.PreloadScript = htmlPreviewPreloadScript
	}

	wv, err := win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: tc.bg,
		Page:            pageOpts,
	})
	if err != nil {
		c.recordFailure(win, cleanPath, err.Error())
		return nil, err.Error(), false
	}

	page := wv.Page()
	if page == nil {
		wv.Destroy()
		errMsg := "html preview webview page unavailable"
		c.recordFailure(win, cleanPath, errMsg)
		return nil, errMsg, false
	}

	entryName := filepath.Base(cleanPath)
	baseDir := filepath.Dir(cleanPath)
	if kind == previewKindHTML {
		// 不设范围：以磁盘根为根，页面引用硬盘上任何位置的资源都能加载。
		root := filepath.VolumeName(cleanPath) + string(os.PathSeparator)
		if rel, relErr := filepath.Rel(root, cleanPath); relErr == nil {
			baseDir = root
			entryName = filepath.ToSlash(rel)
		}
	}
	entry := &htmlPreviewEntry{
		path:      cleanPath,
		token:     token,
		win:       win,
		wv:        wv,
		page:      page,
		entryName: entryName,
		kind:      kind,
		lastRev:   rev,
		pageZoom:  1.0,
	}
	entry.surf.Store(surf)

	registerHTMLPreviewSession(token, &htmlPreviewSession{
		page:      page,
		dir:       baseDir,
		entryName: entryName,
		filePath:  cleanPath,
		kind:      kind,
		isSVG:     surf.IsSVG,
		getLiveHTML: func() (string, bool) {
			s := entry.surf.Load()
			if s == nil || !s.HasSource || !s.IsDirty() {
				return "", false
			}
			return s.CurrentText(), true
		},
		getTheme: c.currentTheme,
	})

	// 像浏览器一样：链接（含 target=_blank / window.open）都在预览区原地打开，
	// 靠顶栏前进后退、Cmd+[ / Cmd+]、双指轻扫回来。
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if isExternalHTTPURL(req.URL) {
			if err := page.LoadURL(req.URL); err != nil {
				files.LogWarnf("open html preview link %s failed: %v", req.URL, err)
			}
		} else if u, err := url.Parse(strings.TrimSpace(req.URL)); err == nil && strings.EqualFold(u.Scheme, "file") && kind == previewKindHTML {
			if req.UserInitiated {
				if target, ok := htmlPreviewTargetForFileURL(u, baseDir, token, entry, c.currentTheme, true); ok {
					if err := page.LoadURL(target); err != nil {
						files.LogWarnf("open html preview file link %s failed: %v", req.URL, err)
					}
				}
			}
		} else if req.UserInitiated && isHTMLPreviewAppScheme(req.URL) {
			go func(u string) { _ = mygo.Shell.OpenExternal(u) }(req.URL)
		}
		return nil
	})
	unsubWill := page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e == nil {
			return
		}
		u, err := url.Parse(strings.TrimSpace(e.URL))
		if err != nil {
			return
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "about", "data", "blob", "javascript", "":
			return
		case "file":
			// file:// 链接转成本地预览地址，继续在预览区里打开。
			if kind == previewKindHTML {
				e.PreventDefault()
				if target, ok := htmlPreviewTargetForFileURL(u, baseDir, token, entry, c.currentTheme, e.UserInitiated); ok {
					go func() { _ = page.LoadURL(target) }()
				}
			}
			return
		}
		e.PreventDefault()
		if e.UserInitiated {
			go func(u string) { _ = mygo.Shell.OpenExternal(u) }(e.URL)
		}
	})
	page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return true })
	// 右键菜单不放浏览器自带的重新加载、前进后退、检查元素；剩下的（复制、查询等）照常。
	unsubMenu := page.OnContextMenu(func(e *mygo.ContextMenuEvent) {
		if e == nil || e.Menu == nil {
			return
		}
		e.Menu.Remove(mygo.ContextMenuReload, mygo.ContextMenuStop, mygo.ContextMenuBack, mygo.ContextMenuForward, mygo.ContextMenuInspect)
		for _, it := range e.Menu.Items() {
			if it.Type != mygo.MenuItemSeparator && it.IsVisible() {
				return
			}
		}
		e.Menu = nil
	})
	var redraw func()
	if c.w != nil {
		redraw = c.w.RequestRedraw
	}
	unsubDid := page.OnDidNavigate(func(string) {
		if redraw != nil {
			redraw()
		}
	})
	entry.unsubNav = func() {
		unsubMenu()
		unsubWill()
		unsubDid()
	}

	var evicted []*htmlPreviewEntry
	c.mu.Lock()
	if win.IsDestroyed() {
		c.mu.Unlock()
		entry.destroy()
		return nil, "", false
	}
	if existing, ok := c.entries[cleanPath]; ok && existing.wv != nil && !existing.wv.IsDestroyed() && existing.win == win && existing.kind == kind {
		c.useClock++
		existing.lastUsed = c.useClock
		existing.surf.Store(surf)
		c.mu.Unlock()
		entry.destroy()
		return existing, "", false
	}
	c.useClock++
	entry.lastUsed = c.useClock
	c.entries[cleanPath] = entry
	delete(c.failedErr, cleanPath)

	for len(c.entries) > htmlPreviewMaxCached {
		var oldestKey string
		var oldest *htmlPreviewEntry
		for k, v := range c.entries {
			if k == cleanPath {
				continue
			}
			if oldest == nil || v.lastUsed < oldest.lastUsed {
				oldestKey = k
				oldest = v
			}
		}
		if oldest == nil {
			break
		}
		delete(c.entries, oldestKey)
		evicted = append(evicted, oldest)
	}
	c.mu.Unlock()

	for _, old := range evicted {
		old.destroy()
	}

	targetURL := htmlPreviewEntryURL(token, entryName, kind, rev)
	if err := page.LoadURL(targetURL); err != nil {
		files.LogWarnf("load html preview URL %s failed: %v", targetURL, err)
	}
	return entry, "", false
}

func (c *htmlPreviewController) liveEntry(p string) *htmlPreviewEntry {
	if c == nil || strings.TrimSpace(p) == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[filepath.Clean(p)]
	if entry == nil || entry.wv == nil || entry.wv.IsDestroyed() || entry.page == nil {
		return nil
	}
	return entry
}

func (c *htmlPreviewController) livePage(p string) (*mygo.Page, string) {
	entry := c.liveEntry(p)
	if entry == nil {
		return nil, ""
	}
	return entry.page, entry.token
}

// CanGoBack 报告预览页自身的浏览历史能否后退。
func (c *htmlPreviewController) CanGoBack(p string) bool {
	page, _ := c.livePage(p)
	return page != nil && page.CanGoBack()
}

// CanGoForward 报告预览页自身的浏览历史能否前进。
func (c *htmlPreviewController) CanGoForward(p string) bool {
	page, _ := c.livePage(p)
	return page != nil && page.CanGoForward()
}

// GoBack 在预览页里后退一步；没有可退的历史时返回 false。
func (c *htmlPreviewController) GoBack(p string) bool {
	page, _ := c.livePage(p)
	if page == nil || !page.CanGoBack() {
		return false
	}
	page.GoBack()
	return true
}

// GoForward 在预览页里前进一步；没有可进的历史时返回 false。
func (c *htmlPreviewController) GoForward(p string) bool {
	page, _ := c.livePage(p)
	if page == nil || !page.CanGoForward() {
		return false
	}
	page.GoForward()
	return true
}

// ExternalURL 返回预览区当前正在浏览的外部网址；仍停在本地文件时返回空。
func (c *htmlPreviewController) ExternalURL(p string) string {
	entry := c.liveEntry(p)
	if entry == nil || entry.page == nil {
		return ""
	}
	if u := entry.page.URL(); isExternalHTTPURL(u) && !entry.isLocalURL(u) {
		return u
	}
	return ""
}

// AdjustZoom adjusts the WebView page zoom factor for an active preview entry (Cmd+/Cmd-/Cmd0).
func (c *htmlPreviewController) AdjustZoom(p string, delta int) bool {
	if c == nil || strings.TrimSpace(p) == "" {
		return false
	}
	cleanPath := filepath.Clean(p)
	c.mu.Lock()
	entry := c.entries[cleanPath]
	if entry == nil || entry.wv == nil || entry.wv.IsDestroyed() || entry.page == nil {
		c.mu.Unlock()
		return false
	}
	z := entry.pageZoom
	if z <= 0 {
		z = 1.0
	}
	switch {
	case delta > 0:
		z *= 1.1
	case delta < 0:
		z /= 1.1
	default:
		z = 1.0
	}
	if z < 0.25 {
		z = 0.25
	} else if z > 4.0 {
		z = 4.0
	}
	entry.pageZoom = z
	page := entry.page
	c.mu.Unlock()

	page.SetZoomFactor(z)
	return true
}

func (c *htmlPreviewController) recordFailure(win *mygo.Window, cleanPath, errMsg string) {
	c.mu.Lock()
	if c.failedWin != win {
		c.failedWin = win
		clear(c.failedErr)
	}
	c.failedErr[cleanPath] = errMsg
	c.mu.Unlock()
}

func (c *htmlPreviewController) renderPlaceholder(uiCtx *ui.Context, pal theme.Palette, surf *TabSurface, errMsg string, onOpenInBrowser func(), onSwitchToSource func()) {
	title := ""
	if surf != nil {
		title = filepath.Base(surf.Path)
	}

	wrap := ui.Column(uiCtx.Key("html-preview-stage")).
		Fill().MinWidth(0).MinHeight(0).
		Background(pal.Shell).
		Padding(theme.Space24).
		Justify(ui.Center).
		AlignItems(ui.Center)
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		wrap.Background(pal.Paper)
	}
	blockui.Probe(wrap, "html-preview-stage")
	wrap.Children(func() {
		card := ui.Column(uiCtx.Key("html-preview-placeholder")).
			Width(htmlPreviewPlaceholderCardW).MaxWidth(htmlPreviewPlaceholderCardW).MinWidth(0).
			Padding(theme.Space24).Gap(theme.Space12)
		if glassShell {
			blockui.GroupCardSurface(card.FillWidth())
		} else {
			blockui.Elevate(card.Background(pal.Card).Border(1, pal.Hairline).Radius(theme.RadiusLG), theme.ElevationCard)
		}
		card.Children(func() {
			if title != "" {
				blockui.FadeText(uiCtx, title).
					FillWidth().MinWidth(0).
					FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
					FontWeight(theme.WeightTitle).TextColor(pal.Text)
			}

			if strings.TrimSpace(errMsg) != "" {
				message := ui.Text(uiCtx, errMsg).
					FillWidth().MinWidth(0).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.Danger)
				if glassShell {
					message.Wrap()
				}
			}

			actions := ui.Row(uiCtx.Key("html-preview-placeholder-actions")).
				FillWidth().MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Gap(theme.Space8)
			if glassShell {
				actions.Wrap()
			}
			actions.Children(func() {
				if surf != nil && surf.HasSource && onSwitchToSource != nil {
					srcLabel := theme.Tr("查看源码", "View Source")
					srcBtn := ui.ButtonBase(uiCtx.Key("html-preview-switch-source-btn")).
						Height(theme.HeightControl).Padding(0, theme.Space16).
						Center().Cursor(ui.CursorPointer).Label(srcLabel)
					if glassShell {
						blockui.GlassControlSurface(srcBtn, srcBtn.Hovered(), srcBtn.Pressed(), false)
					} else {
						srcBtn.Radius(theme.RadiusMD).Background(pal.Hover).Border(1, pal.BtnBorder)
					}
					srcBtn.Children(func() {
						ui.Text(uiCtx, srcLabel).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.Text)
					})
					if srcBtn.Clicked() {
						onSwitchToSource()
					}
				}

				if onOpenInBrowser != nil {
					openLabel := theme.Tr("在浏览器中打开", "Open in Browser")
					if surf != nil && !surf.IsHTML {
						openLabel = theme.Tr("用默认应用打开", "Open in Default App")
					}
					openBtn := ui.ButtonBase(uiCtx.Key("html-preview-open-browser-btn")).
						Height(theme.HeightControl).Padding(0, theme.Space16).
						Radius(theme.RadiusMD).Center().Cursor(ui.CursorPointer).
						Background(pal.Accent).Border(1, pal.Accent).
						Label(openLabel)
					if glassShell {
						openBtn.Radius(theme.RadiusPill)
					}
					openBtn.Children(func() {
						ui.Text(uiCtx, openLabel).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.Paper)
					})
					if openBtn.Clicked() {
						onOpenInBrowser()
					}
				}
			})
		})
	})
}

// Render displays the native preview WebView for surf, or a themed placeholder when headless or unavailable.
func (c *htmlPreviewController) Render(uiCtx *ui.Context, pal theme.Palette, surf *TabSurface, rev uint64, onOpenInBrowser func(), onSwitchToSource func()) {
	if c == nil || surf == nil {
		return
	}
	var win *mygo.Window
	if c.w != nil {
		win = c.w.Window()
	}
	if win == nil || win.IsDestroyed() {
		c.renderPlaceholder(uiCtx, pal, surf, "", onOpenInBrowser, onSwitchToSource)
		return
	}

	entry, errMsg, loading := c.ensureEntry(win, pal, surf, rev)
	if loading {
		wrap := ui.Column(uiCtx.Key("html-preview-stage")).Fill().MinWidth(0).MinHeight(0).Background(pal.Paper)
		blockui.Probe(wrap, "html-preview-stage")
		return
	}
	if entry == nil || entry.wv == nil || entry.wv.IsDestroyed() {
		c.renderPlaceholder(uiCtx, pal, surf, errMsg, onOpenInBrowser, onSwitchToSource)
		return
	}

	if entry.kind == previewKindImage && entry.page != nil {
		c.mu.Lock()
		changed := !entry.zoomSynced || entry.lastZoom != surf.Zoom || entry.lastZoomFit != surf.ZoomFitMode
		if changed {
			entry.lastZoom = surf.Zoom
			entry.lastZoomFit = surf.ZoomFitMode
			entry.zoomSynced = true
		}
		page := entry.page
		c.mu.Unlock()
		if changed {
			js := fmt.Sprintf("window.__blockSetZoom&&window.__blockSetZoom(%g,%t);", surf.Zoom, surf.ZoomFitMode)
			go func() {
				_, _ = page.Eval(js)
			}()
		}
	}

	wrap := ui.Column(uiCtx.Key("html-preview-stage")).Fill().MinWidth(0).MinHeight(0)
	blockui.Probe(wrap, "html-preview-stage")
	wrap.Children(func() {
		ui.WebView(uiCtx.Key("html-preview-webview-"+entry.token), entry.wv).Fill().
			DrawOver(func(_ *ui.Painter, r ui.Rect) {
				blockui.SetWebViewHole(r)
			})
	})
	handleWebViewSurfaceShortcuts(uiCtx, surf, entry.wv, entry.page, entry.kind == previewKindImage)
}

// handleWebViewSurfaceShortcuts focuses a newly opened WebView tab when allowed and
// forwards standard OS edit commands (Select All / Copy / Cut / Paste / Undo / Redo)
// from the host surface when the WebView does not yet hold keyboard focus.
func handleWebViewSurfaceShortcuts(c *ui.Context, surf *TabSurface, wv *mygo.WebView, page *mygo.Page, isImageShell bool) {
	if c == nil || surf == nil {
		return
	}
	if surf.focusPending {
		surf.focusPending = false
		if !isImageShell && surf.shortcutsAllowed && !c.FocusTakesText() && wv != nil && !wv.IsDestroyed() {
			wv.Focus()
		}
	}
	if !surf.shortcutsAllowed || c.FocusTakesText() {
		return
	}
	mac := theme.IsMacOS()
	if isImageShell {
		if c.Shortcut(ui.Cmd, ui.KeyC) || (!mac && c.Shortcut(ui.Ctrl, ui.KeyInsert)) {
			if surf.IsSVG && surf.HasCopyableText() {
				if txt := surf.CurrentText(); txt != "" {
					c.Services().WriteClipboard(txt)
					if surf.OnNotify != nil {
						surf.OnNotify(theme.Tr("已复制 SVG 源码", "Copied SVG source"), "success")
					}
				}
				return
			}
			if err := copyImageFileToClipboard(surf.Path, c.Services()); err != nil {
				if surf.OnNotify != nil {
					surf.OnNotify(fmt.Sprintf(theme.Tr("复制图片失败：%v", "Failed to copy image: %v"), err), "error")
				}
			} else if surf.OnNotify != nil {
				surf.OnNotify(theme.Tr("已复制图片", "Copied image"), "success")
			}
		}
		return
	}
	if page == nil || wv == nil || wv.IsDestroyed() {
		return
	}
	runPageEdit := func(js string) {
		wv.Focus()
		go func() {
			_, _ = page.Eval(js)
		}()
	}
	switch {
	case c.Shortcut(ui.Cmd, ui.KeyA):
		runPageEdit(`(function(){try{if(!document.execCommand('selectAll')&&document.body&&window.getSelection){var r=document.createRange();r.selectNodeContents(document.body);var s=window.getSelection();s.removeAllRanges();s.addRange(r);}}catch(_){}})()`)
	case c.Shortcut(ui.Cmd, ui.KeyC) || (!mac && c.Shortcut(ui.Ctrl, ui.KeyInsert)):
		runPageEdit(`try{document.execCommand('copy')}catch(_){}`)
	case c.Shortcut(ui.Cmd, ui.KeyX) || (!mac && c.Shortcut(ui.Shift, ui.KeyDelete)):
		runPageEdit(`try{document.execCommand('cut')}catch(_){}`)
	case c.Shortcut(ui.Cmd, ui.KeyV) ||
		c.Shortcut(ui.Cmd|ui.Shift, ui.KeyV) ||
		c.Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyV) ||
		(!mac && c.Shortcut(ui.Shift, ui.KeyInsert)):
		runPageEdit(`try{document.execCommand('paste')}catch(_){}`)
	case c.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Cmd, ui.KeyY):
		runPageEdit(`try{document.execCommand('redo')}catch(_){}`)
	case c.Shortcut(ui.Cmd, ui.KeyZ):
		runPageEdit(`try{document.execCommand('undo')}catch(_){}`)
	}
}

// ClosePath destroys and removes the cached WebView for the given file path.
func (c *htmlPreviewController) ClosePath(p string) {
	if c == nil || strings.TrimSpace(p) == "" {
		return
	}
	cleanPath := filepath.Clean(p)
	c.mu.Lock()
	entry := c.entries[cleanPath]
	delete(c.entries, cleanPath)
	delete(c.failedErr, cleanPath)
	c.mu.Unlock()
	if entry != nil {
		entry.destroy()
	}
}

// NotifyThemeChanged updates the background color and shell theme of all active preview WebViews.
func (c *htmlPreviewController) NotifyThemeChanged(pal theme.Palette) {
	if c == nil {
		return
	}
	tc := previewThemeFromPalette(pal)
	type target struct {
		wv    *mygo.WebView
		page  *mygo.Page
		shell bool
	}
	c.mu.Lock()
	c.lastTheme = tc
	targets := make([]target, 0, len(c.entries))
	for _, entry := range c.entries {
		if entry != nil && entry.wv != nil && !entry.wv.IsDestroyed() {
			targets = append(targets, target{
				wv:    entry.wv,
				page:  entry.page,
				shell: entry.kind != previewKindHTML && entry.kind != previewKindPDF,
			})
		}
	}
	c.mu.Unlock()

	themeJS := fmt.Sprintf("window.__blockSetTheme&&window.__blockSetTheme(%s,%s,%s,%s);",
		strconv.Quote(tc.bg), strconv.Quote(tc.fg), strconv.Quote(tc.cardBg), strconv.Quote(tc.border))
	for _, t := range targets {
		_ = t.wv.SetBackgroundColor(tc.bg)
		if t.shell && t.page != nil {
			p := t.page
			go func() {
				_, _ = p.Eval(themeJS)
			}()
		}
	}
}

// DestroyAll destroys all active preview WebViews and unregisters their tokens.
func (c *htmlPreviewController) DestroyAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	all := make([]*htmlPreviewEntry, 0, len(c.entries))
	for _, entry := range c.entries {
		all = append(all, entry)
	}
	clear(c.entries)
	clear(c.failedErr)
	c.failedWin = nil
	c.mu.Unlock()
	for _, entry := range all {
		entry.destroy()
	}
}
