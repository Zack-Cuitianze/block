package editor

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	"block/internal/media"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

var docPNGMagicHeader = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

type docMediaEntry struct {
	blockID  model.BlockID
	blockIdx int
	src      string
	alt      string
	poster   string
	isVideo  bool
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
	var out []docMediaEntry
	for i := range s.doc.Blocks {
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
				isVideo:  IsSupportedVideoPath(src),
			})
			continue
		}
		if len(b.Spans) == 0 {
			continue
		}
		var seen map[string]bool
		for _, sp := range b.Spans {
			src := strings.TrimSpace(sp.ImageSrc)
			if src == "" {
				continue
			}
			if seen == nil {
				seen = make(map[string]bool, 2)
			}
			if seen[src] {
				continue
			}
			seen[src] = true
			out = append(out, docMediaEntry{
				blockID:  b.ID,
				blockIdx: i,
				src:      src,
				alt:      strings.TrimSpace(sp.Text),
				isVideo:  IsSupportedVideoPath(src),
			})
		}
	}
	m.docMediaDoc = s.doc
	m.docMediaRev = rev
	m.docMedia = out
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
	for i, e := range entries {
		if e.blockID == blockID && (src == "" || e.src == src) {
			idx = i
			break
		}
	}
	if idx < 0 && src != "" {
		for i, e := range entries {
			if e.src == src {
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
	if entry.isVideo {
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

func writeRasterImageToClipboard(svc ui.Services, raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	if bytes.HasPrefix(raw, docPNGMagicHeader) {
		svc.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, raw))))
		return true
	}
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err == nil {
			svc.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes()))))
			return true
		}
	}
	return false
}

func (s *Session) copyLocalMedia(svc ui.Services, src string, isVideo bool) bool {
	if s == nil {
		return false
	}
	if !isVideo {
		if raw, _, ok := peekRemoteImageRaw(src); ok && len(raw) > 0 {
			fallbackURL := media.WebLink(src)
			go func(b []byte, href string) {
				if writeRasterImageToClipboard(svc, b) {
					return
				}
				if href != "" {
					svc.WriteClipboard(href)
				}
			}(raw, fallbackURL)
			return true
		}
		if isDataImageURI(src) {
			if raw, _, err := decodeDataURIImageBytes(src); err == nil && len(raw) > 0 {
				go func(b []byte) {
					if !writeRasterImageToClipboard(svc, b) {
						svc.WriteClipboard(src)
					}
				}(raw)
				return true
			}
		}
		if path, ok := media.LocalTarget(s.mediaDir(), src); ok {
			go func(p string) {
				if raw, err := os.ReadFile(p); err == nil && writeRasterImageToClipboard(svc, raw) {
					return
				}
				svc.WriteClipboard(p)
			}(path)
			return true
		}
		if rootDir, rel, ok := resolveProjectScopedMedia(s.mediaDir(), s.projectRootDir(), src); ok {
			if path, ok := media.LocalTarget(rootDir, rel); ok {
				go func(p string) {
					if raw, err := os.ReadFile(p); err == nil && writeRasterImageToClipboard(svc, raw) {
						return
					}
					svc.WriteClipboard(p)
				}(path)
				return true
			}
		}
	}
	if href := media.WebLink(src); href != "" {
		svc.WriteClipboard(href)
		return true
	}
	if path, ok := media.LocalTarget(s.mediaDir(), src); ok {
		svc.WriteClipboard(path)
		return true
	}
	if src != "" {
		svc.WriteClipboard(src)
		return true
	}
	return false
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
	if active := entries[activeIdx]; active.isVideo {
		if s.videoPlayRequested == nil {
			s.videoPlayRequested = make(map[string]bool)
		}
		s.videoPlayRequested[active.src] = true
		s.resolveVideoPlayerFor(active.src, true)
	} else {
		s.resolveImageSource(active.src)
	}
	items := make([]appUi.LightboxItem, len(entries))
	for i, entry := range entries {
		name := entry.alt
		if name == "" {
			name = filepath.Base(entry.src)
		}
		if name == "" {
			if entry.isVideo {
				name = theme.Tr("视频", "Video")
			} else {
				name = theme.Tr("图片", "Image")
			}
		}
		item := appUi.LightboxItem{
			ID:      fmt.Sprintf("doc-media-%d", entry.blockID),
			Name:    name,
			OpenURL: entry.src,
		}
		if entry.isVideo {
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
					item.MetaTags = []string{fmt.Sprintf("%d × %d", vw, vh), appUi.FormatMediaDuration(dur)}
				case vw > 0 && vh > 0:
					item.MetaTags = []string{fmt.Sprintf("%d × %d", vw, vh)}
				case dur > 0:
					item.MetaTags = []string{appUi.FormatMediaDuration(dur)}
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
		items[i] = item
	}

	prevIdx := s.lightbox.Index
	cb := appUi.LightboxCallbacks{
		OnClose: func() {
			s.PauseAllVideos()
			c.Invalidate()
		},
		OnSelect: func(idx int) {
			if prevIdx != idx {
				s.PauseAllVideos()
			}
			if idx >= 0 && idx < len(entries) && entries[idx].isVideo {
				s.activeVideoSrc = entries[idx].src
				if s.videoPlayRequested == nil {
					s.videoPlayRequested = make(map[string]bool)
				}
				s.videoPlayRequested[entries[idx].src] = true
			}
			c.Invalidate()
		},
		OnRequestLoad: func(idx int) {
			if idx < 0 || idx >= len(entries) || !entries[idx].isVideo {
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
			return s.copyLocalMedia(c.Services(), entries[idx].src, entries[idx].isVideo)
		},
		OnOpenURL: func(idx int) {
			if idx < 0 || idx >= len(entries) {
				return
			}
			s.PauseAllVideos()
			s.openMediaExternally(c.Services(), entries[idx].src)
		},
	}

	appUi.WithMenuScale(1, func() {
		appUi.RenderLightbox(c, "editor-media-lightbox", &s.lightbox, items, cb)
	})
}
