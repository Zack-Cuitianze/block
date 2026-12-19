package editor

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type docMediaEntry struct {
	blockID  model.BlockID
	blockIdx int
	src      string
	alt      string
	poster   string
}

func (s *Session) collectDocMedia() []docMediaEntry {
	if s == nil || s.doc == nil {
		return nil
	}
	m := s.ensureMediaLoader()
	rev := s.DocRevision()
	if m.docMediaDoc == s.doc && m.docMediaRev == rev {
		return m.docMedia
	}
	// Estimate capacity once for image-heavy notes. A text-only note
	// should not allocate one media entry per paragraph.
	const sampleBlocks = 256
	var out []docMediaEntry
	for i := range s.doc.Blocks {
		if i == sampleBlocks && len(out) >= sampleBlocks/2 {
			out = slices.Grow(out, len(s.doc.Blocks)-i)
		}
		b := &s.doc.Blocks[i]
		if b.Kind == model.BlockImage {
			src := strings.TrimSpace(b.ImageSrc)
			if src == "" {
				continue
			}
			out = append(out, docMediaEntry{
				blockID:  b.ID,
				blockIdx: i,
				src:      src,
				alt:      strings.TrimSpace(b.ImageAlt),
				poster:   strings.TrimSpace(b.ImagePoster),
			})
			continue
		}
		if len(b.Spans) == 0 || len(b.Spans) == 1 && b.Spans[0].ImageSrc == "" {
			continue
		}
		out = appendInlineMedia(out, b, i)
	}
	m.docMediaDoc = s.doc
	m.docMediaRev = rev
	m.docMedia = out
	return out
}

func appendInlineMedia(out []docMediaEntry, b *model.Block, i int) []docMediaEntry {
	first := len(out)
	var seen map[string]struct{}
	for j := range b.Spans {
		sp := &b.Spans[j]
		src := strings.TrimSpace(sp.ImageSrc)
		if src == "" {
			continue
		}
		// A single inline image (even across multiple styled spans)
		// only needs a comparison against its first occurrence.
		if len(out) != first {
			if out[first].src == src {
				continue
			}
			if seen == nil {
				n := 0
				// Count image spans before reserving space in a long paragraph.
				if len(b.Spans)-j > 512 {
					for k := j; k < len(b.Spans); k++ {
						if b.Spans[k].ImageSrc != "" {
							n++
						}
					}
					out = slices.Grow(out, n)
				}
				seen = make(map[string]struct{}, n)
			}
			if _, dup := seen[src]; dup {
				continue
			}
			seen[src] = struct{}{}
		}
		out = append(out, docMediaEntry{
			blockID:  b.ID,
			blockIdx: i,
			src:      src,
			alt:      strings.TrimSpace(sp.Text),
		})
	}
	return out
}

// IsLightboxOpen reports whether the document editor's full-window media lightbox is open.
func (s *Session) IsLightboxOpen() bool {
	return s != nil && s.lightbox.Open
}

func (s *Session) hasFocusedBlockID(id model.BlockID) bool {
	if s == nil || s.doc == nil || s.focusedBlock < 0 || s.focusedBlock >= len(s.doc.Blocks) {
		return false
	}
	return s.doc.Blocks[s.focusedBlock].ID == id
}

// CloseLightbox closes the document media lightbox if open and pauses active playback.
func (s *Session) CloseLightbox() {
	if s == nil || !s.lightbox.Open {
		return
	}
	s.lightbox.Open = false
	s.PauseAllVideos()
}

// OpenMediaLightbox opens the full-window media lightbox focused on the given image/video block.
func (s *Session) OpenMediaLightbox(blockID model.BlockID) {
	s.OpenMediaLightboxBySrc(blockID, "")
}

// OpenMediaLightboxBySrc opens the full-window media lightbox focused on the matching block and optional image src.
func (s *Session) OpenMediaLightboxBySrc(blockID model.BlockID, src string) {
	if s == nil || s.previewMedia != nil || s.doc == nil {
		return
	}
	entries := s.collectDocMedia()
	if len(entries) == 0 {
		return
	}
	src = strings.TrimSpace(src)
	idx := -1
	for i := range entries {
		if entries[i].blockID == blockID && (src == "" || entries[i].src == src) {
			idx = i
			break
		}
	}
	if idx < 0 && src != "" {
		for i := range entries {
			if entries[i].src == src {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return
	}
	s.closeTransientOverlays()
	entry := entries[idx]
	if IsSupportedVideoPath(entry.src) {
		s.activeVideoSrc = entry.src
		if s.videoPlayRequested == nil {
			s.videoPlayRequested = make(map[string]bool)
		}
		s.videoPlayRequested[entry.src] = true
	}
	s.lightbox.Open = true
	s.lightbox.Index = idx
	s.lightbox.ResetView()
}

// mediaExpandedState reports whether src is currently displayed in an open lightbox
// (either preview-owned or document-owned) and whether any lightbox is open.
func (s *Session) mediaExpandedState(src string) (thisExpanded bool, anyLightboxOpen bool) {
	if s == nil {
		return false, false
	}
	if s.previewMedia != nil {
		return s.previewExpandedState(src)
	}
	if !s.lightbox.Open {
		return false, false
	}
	entries := s.collectDocMedia()
	if s.lightbox.Index >= 0 && s.lightbox.Index < len(entries) {
		return entries[s.lightbox.Index].src == src, true
	}
	return false, true
}

func (s *Session) copyLocalMedia(svc ui.Services, src string) bool {
	if s == nil || src == "" {
		return false
	}
	blocks := []model.Block{{Kind: model.BlockImage, ImageSrc: src, Dirty: true}}
	return s.writeRichClipboard(svc, s.serializeBlocks(blocks), &model.Doc{Blocks: blocks})
}

func (s *Session) renderMediaLightbox(c *ui.Context) {
	if s == nil || s.previewMedia != nil || !s.lightbox.Open {
		return
	}
	entries := s.collectDocMedia()
	if len(entries) == 0 {
		s.lightbox.Open = false
		return
	}
	if s.lightbox.Index < 0 {
		s.lightbox.Index = 0
	} else if s.lightbox.Index >= len(entries) {
		s.lightbox.Index = len(entries) - 1
	}

	const lightboxImageWindow = 16
	activeIdx := s.lightbox.Index
	// Resolve the active item first so neighbours never take its decode slot or
	// player budget.
	if active := entries[activeIdx]; IsSupportedVideoPath(active.src) {
		if s.videoPlayRequested == nil {
			s.videoPlayRequested = make(map[string]bool)
		}
		s.videoPlayRequested[active.src] = true
		s.resolveVideoPlayerFor(active.src, true)
	} else {
		s.resolveImageSource(active.src)
	}
	makeItem := func(i int) bui.LightboxItem {
		entry := entries[i]
		isVideo := IsSupportedVideoPath(entry.src)
		name := entry.alt
		if name == "" {
			name = filepath.Base(entry.src)
		}
		if name == "" {
			if isVideo {
				name = theme.Tr("视频", "Video")
			} else {
				name = theme.Tr("图片", "Image")
			}
		}
		item := bui.LightboxItem{
			ID:      fmt.Sprintf("doc-media-%d", entry.blockID),
			Name:    name,
			OpenURL: entry.src,
		}
		if isVideo {
			item.IsVideo = true
			dist := i - activeIdx
			if dist < 0 {
				dist = -dist
			}
			if dist <= lightboxImageWindow {
				if poster, ok, _ := s.resolveVideoPoster(entry.src, entry.poster, true); ok && poster != nil {
					item.Image = poster
				}
			} else if poster := s.videoPosterCache[videoPosterKey(entry.src, entry.poster)]; poster != nil {
				item.Image = poster
			}
			var player *ui.VideoPlayer
			var ok bool
			if i == activeIdx {
				player, ok = s.resolveVideoPlayer(entry.src)
			} else if p := s.videoPlayers[entry.src]; p != nil && p.Err() == nil {
				player, ok = p, true
			}
			if ok && player != nil {
				item.Video = player
				vw, vh := player.Size()
				item.ImageW, item.ImageH = vw, vh
				dur := player.Duration()
				switch {
				case vw > 0 && vh > 0 && dur > 0:
					item.MetaTags = []string{fmt.Sprintf("%d × %d", vw, vh), bui.FormatMediaDuration(dur)}
				case vw > 0 && vh > 0:
					item.MetaTags = []string{fmt.Sprintf("%d × %d", vw, vh)}
				case dur > 0:
					item.MetaTags = []string{bui.FormatMediaDuration(dur)}
				default:
					item.MetaTags = []string{theme.Tr("视频", "Video")}
				}
			} else {
				item.Loading = !s.videoFailed[entry.src] && s.isVideoLoading(entry.src)
				item.Unavailable = s.videoFailed[entry.src] || (i == activeIdx && !item.Loading)
				item.MetaTags = []string{theme.Tr("视频", "Video")}
			}
		} else {
			item.IsImage = true
			dist := i - activeIdx
			if dist < 0 {
				dist = -dist
			}
			var imgSrc ui.ImageSource
			var hasImage bool
			if dist <= lightboxImageWindow {
				imgSrc, hasImage = s.resolveImageSource(entry.src)
			} else {
				imgSrc, hasImage = s.peekCachedImage(entry.src)
			}
			if hasImage && imgSrc != nil {
				item.Image = themedImageSource(imgSrc, theme.IsDark())
				sw, sh := ui.ImageSize(imgSrc)
				item.ImageW = int(math.Round(float64(sw)))
				item.ImageH = int(math.Round(float64(sh)))
				if item.ImageW > 0 && item.ImageH > 0 {
					item.MetaTags = []string{fmt.Sprintf("%d × %d", item.ImageW, item.ImageH)}
				}
			} else {
				resolvable := s.canResolveImageSource(entry.src)
				s.imageMu.Lock()
				item.Unavailable = s.imageFailed[entry.src] || !resolvable
				// Queued for a decode slot counts as loading, not as failed.
				item.Loading = !item.Unavailable && (dist <= lightboxImageWindow || s.imageLoading[entry.src])
				s.imageMu.Unlock()
			}
		}
		return item
	}

	// Keep the existing decode window even when the filmstrip is hidden.
	// Distant thumbnails only peek at cached media if the strip needs them.
	start := max(0, activeIdx-lightboxImageWindow)
	end := min(len(entries), activeIdx+lightboxImageWindow+1)
	nearby := make([]bui.LightboxItem, end-start)
	for j := range nearby {
		nearby[j] = makeItem(start + j)
	}
	itemAt := func(i int) bui.LightboxItem {
		if i >= start && i < end {
			return nearby[i-start]
		}
		return makeItem(i)
	}

	prevIdx := s.lightbox.Index
	cb := bui.LightboxCallbacks{
		OnClose: func() {
			s.PauseAllVideos()
			c.Invalidate()
		},
		OnSelect: func(idx int) {
			if prevIdx != idx {
				s.PauseAllVideos()
			}
			if idx >= 0 && idx < len(entries) && IsSupportedVideoPath(entries[idx].src) {
				s.activeVideoSrc = entries[idx].src
				if s.videoPlayRequested == nil {
					s.videoPlayRequested = make(map[string]bool)
				}
				s.videoPlayRequested[entries[idx].src] = true
			}
			c.Invalidate()
		},
		OnRequestLoad: func(idx int) {
			if idx < 0 || idx >= len(entries) || !IsSupportedVideoPath(entries[idx].src) {
				return
			}
			src := entries[idx].src
			s.activeVideoSrc = src
			if s.videoPlayRequested == nil {
				s.videoPlayRequested = make(map[string]bool)
			}
			s.videoPlayRequested[src] = true
			s.resolveVideoPlayerFor(src, true)
			c.Invalidate()
		},
		OnCopy: func(idx int) bool {
			if idx < 0 || idx >= len(entries) {
				return false
			}
			return s.copyLocalMedia(c.Services(), entries[idx].src)
		},
		OnOpenURL: func(idx int) {
			if idx < 0 || idx >= len(entries) {
				return
			}
			s.PauseAllVideos()
			s.openMediaExternally(c.Services(), entries[idx].src)
		},
	}

	bui.WithMenuScale(1, func() {
		bui.RenderLightboxByIndex(c, "editor-media-lightbox", &s.lightbox, len(entries), itemAt, cb)
	})
}
