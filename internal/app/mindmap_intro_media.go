package app

import (
	"context"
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

// introSource is one address the system player can stream the film from.
type introSource struct {
	url string
	// The mainland mirror hands out a short-lived address on request.
	ticket bool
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

// introStream follows a film played straight from the network. Nothing is
// saved to disk: the system player buffers only what it is about to show.
type introStream struct {
	sources []introSource
	next    int
	waiting time.Time     // when the picture stopped moving
	at      time.Duration // last position that played
	resume  bool
	cancel  context.CancelFunc // set while the mirror address is requested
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
		if !source.ticket {
			if p.switchTo(source.url) {
				return true
			}
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		s.cancel = cancel
		go func() {
			url := introMirrorURL(ctx, source.url)
			w.RunOnMain(func() {
				cancel()
				if w.introPlayer != p {
					return
				}
				s.cancel = nil
				if (url == "" || !p.switchTo(url)) && !w.openNextIntroSource(p) {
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
