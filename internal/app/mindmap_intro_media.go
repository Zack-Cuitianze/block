package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

const (
	introStallLimit = 6 * time.Second
	introFinalLimit = 20 * time.Second
)

// A direct URL can be passed straight to the native player. Other sources
// need an HTTP request with a custom header first.
type introSource struct {
	url string
	// The mainland mirror hands out a short-lived address on request.
	ticket bool
	// GitHub Contents returns the film itself with the raw media header.
	contentSHA256 string
}

func (s introSource) direct() bool {
	return !s.ticket && s.contentSHA256 == ""
}

// introSources lists the 4K film first, then H.264 editions that start faster
// and play without HEVC support. The last one does not depend on the site.
func introSources(lang model.LanguageMode) []introSource {
	suffix := "-zh.mp4"
	if lang == model.LangEn {
		suffix = "-en.mp4"
	}
	const site = "https://block.cooool.top/assets/block-"
	return []introSource{
		{url: site + "mindmap-v2" + suffix},
		{url: site + "mindmap-v1" + suffix},
		{url: site + "mindmap-v1" + suffix, ticket: true},
		{url: "https://raw.githubusercontent.com/" + updater.PublicRepo + "/main/assets/remote/mindmap-v1" + suffix},
	}
}

// Nothing is written to disk. Only the last resort holds a full film in memory.
type introStream struct {
	sources []introSource
	next    int
	waiting time.Time     // when the picture stopped moving
	at      time.Duration // last position that played
	resume  bool
	cancel  context.CancelFunc // set while a fallback request is in flight
}

// watchIntroStream moves on to the next source when one fails or stalls, and
// reports false once none is left.
func (w *Workspace) watchIntroStream(c *ui.Context, p *introPlayback) bool {
	s, player := &p.stream, p.player
	if s.cancel != nil {
		return true
	}
	if player.Err() == nil {
		if player.Ready() && s.resume {
			s.resume = false
			player.Seek(s.at)
		}
		if player.Ready() && !player.Buffering() {
			s.at, s.waiting = player.Position(), time.Time{}
			return true
		}
		if !player.Playing() {
			s.waiting = time.Time{}
			return true
		}
		now := c.Now()
		if s.waiting.IsZero() {
			s.waiting = now
		}
		limit := introStallLimit
		if s.next >= len(s.sources) {
			if player.Ready() {
				return true // Nothing left to try. Let it catch up.
			}
			limit = introFinalLimit
		}
		if now.Sub(s.waiting) < limit {
			c.After(250 * time.Millisecond)
			return true
		}
	}
	return w.openNextIntroSource(p)
}

func (w *Workspace) openNextIntroSource(p *introPlayback) bool {
	s := &p.stream
	for s.next < len(s.sources) {
		source := s.sources[s.next]
		s.next++
		if source.direct() {
			if p.switchTo(source.url, nil) {
				return true
			}
			continue
		}
		timeout := 8 * time.Second
		if source.contentSHA256 != "" {
			timeout = 45 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		s.cancel = cancel
		go func() {
			defer cancel()
			var url string
			var data []byte
			if source.ticket {
				url = introMirrorURL(ctx, source.url)
			} else {
				data = introContents(ctx, source)
			}
			w.RunOnMain(func() {
				if w.introPlayer != p {
					return
				}
				s.cancel = nil
				// A slow stream can recover during the fetch. Don't rewind it.
				if p.player.Err() == nil && p.player.Ready() && !p.player.Buffering() {
					s.waiting = time.Time{}
					return
				}
				if !p.switchTo(url, data) && !w.openNextIntroSource(p) {
					w.closeIntroPlayer()
					w.introPlaybackFailed(p.kind)
				}
				w.RequestRedraw()
			})
		}()
		return true
	}
	return false
}

func introContents(ctx context.Context, source introSource) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	const maxBytes = 25 << 20
	if res.StatusCode != http.StatusOK || res.ContentLength > maxBytes {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxBytes {
		return nil
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != source.contentSHA256 {
		return nil
	}
	return data
}

// introMirrorURL asks the site for a mirror address. The site admits only
// mainland requests with available budget, so an empty result is normal.
func introMirrorURL(ctx context.Context, url string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("X-Block-Fallback", "cos")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	dst, err := res.Location()
	if err != nil || dst.Scheme != "https" || dst.User != nil ||
		dst.Host != "block-store-1257312034.cos.ap-guangzhou.myqcloud.com" {
		return ""
	}
	return dst.String()
}

// playIntroFilm is only reached from the play button. Showing the card never
// opens a connection or prepares a player.
func (w *Workspace) playIntroFilm() {
	m := w.mindMapIntro
	if m == nil || w.introPlayer != nil {
		return
	}
	m.failed = false
	w.playIntroStream(mindMapFilm, introSources(theme.Language()), false)
}
