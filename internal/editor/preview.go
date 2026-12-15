package editor

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/model"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// PreviewAsset is media supplied by a read-only document's resource loader.
type PreviewAsset struct {
	Image       ui.ImageSource
	Animation   *ui.VideoPlayer
	Video       []byte
	Loading     bool
	Unavailable bool
}

// NewReadOnlyPreview renders a document without workspace, file or link access.
// The caller owns media loading and passes load=false to inspect a video before playback is requested.
func NewReadOnlyPreview(doc *model.Doc, codec model.MarkdownCodec, media func(src string, video, load bool) PreviewAsset) *Session {
	session := NewSession("", doc, codec, nil)
	session.SetMinimal(true)
	session.embedded = true
	session.readOnly = true
	session.renderMarkdownCodeBlocks = DefaultRenderMarkdownCodeBlocks()
	if media == nil {
		media = func(string, bool, bool) PreviewAsset { return PreviewAsset{Unavailable: true} }
	}
	session.previewMedia = media
	return session
}

// SetFlushRows 去掉块行的左缩进，让文字贴着宿主自己的内边距排版。
func (s *Session) SetFlushRows(flush bool) { s.flushRows = flush }

// NewNotePreview 是搜索右栏用的只读笔记预览：和编辑器一样的渲染，笔记里的本地图片照常显示，
// 自带虚拟化滚动容器（支持大笔记块级/表格/长代码块虚拟化），没有工作区、批注和查找栏，也不抢弹窗的快捷键。
func NewNotePreview(notePath string, doc *model.Doc, codec model.MarkdownCodec) *Session {
	session := NewSession(notePath, doc, codec, nil)
	session.SetMinimal(true)
	session.notePreview = true
	session.flushRows = true
	session.readOnly = true
	session.findBarHidden = true
	session.renderMarkdownCodeBlocks = DefaultRenderMarkdownCodeBlocks()
	session.previewPadTop = 8
	session.previewPadRight = 20
	session.previewPadBottom = 16
	session.previewPadLeft = 20
	return session
}

// SetPreviewPadding sets the inner canvas padding for a notePreview session.
func (s *Session) SetPreviewPadding(top, right, bottom, left float32) {
	if s == nil {
		return
	}
	s.previewPadTop = top
	s.previewPadRight = right
	s.previewPadBottom = bottom
	s.previewPadLeft = left
}

// SetPreviewMaxWidth constrains the centered body column width inside a notePreview session.
func (s *Session) SetPreviewMaxWidth(maxW float32) {
	if s == nil {
		return
	}
	s.previewMaxW = maxW
}

// ResetScroll resets the session's scroll position to the top-left.
func (s *Session) ResetScroll() {
	if s == nil {
		return
	}
	s.cancelPendingScrollRestore()
	s.bodyScroll.X = 0
	s.bodyScroll.Y = 0
}

// HighlightSearch 在只读预览里标出 query 的每一处并滚到第一处，不显示查找栏。
// 多个词的关键词整串找不到时，退到其中最长的那个词。返回标出的处数。
func (s *Session) HighlightSearch(query string) int {
	if s == nil {
		return 0
	}
	q := strings.TrimSpace(query)
	s.findBarHidden = true
	s.findOpen = q != ""
	s.findQuery = q
	s.refreshFindMatches()
	if len(s.findMatches) == 0 && s.doc != nil && q != "" {
		// Fall back to unified body search highlights (multi-token and strict body-pinyin)
		// so pinyin matches highlight and scroll to the matched Han text in the preview.
		for idx := range s.doc.Blocks {
			plain := s.doc.Blocks[idx].PlainText()
			if plain == "" {
				continue
			}
			ranges := files.FindBodyHighlights(plain, q)
			if len(ranges) == 0 {
				continue
			}
			lastByte, lastRune := 0, 0
			for _, br := range ranges {
				if br[0] < 0 || br[1] > len(plain) || br[0] >= br[1] {
					continue
				}
				if br[0] >= lastByte {
					lastRune += utf8.RuneCountInString(plain[lastByte:br[0]])
				} else {
					lastRune = utf8.RuneCountInString(plain[:br[0]])
				}
				startRune := lastRune
				matchRunes := utf8.RuneCountInString(plain[br[0]:br[1]])
				endRune := startRune + matchRunes
				lastByte = br[1]
				lastRune = endRune
				s.findMatches = append(s.findMatches, findMatch{
					BlockIdx:  idx,
					StartRune: startRune,
					EndRune:   endRune,
				})
			}
		}
	}
	if len(s.findMatches) == 0 {
		if fields := strings.Fields(q); len(fields) > 1 {
			longest := ""
			for _, f := range fields {
				if utf8.RuneCountInString(f) > utf8.RuneCountInString(longest) {
					longest = f
				}
			}
			s.findQuery = longest
			s.refreshFindMatches()
		}
	}
	s.findCurrent = 0
	if len(s.findMatches) == 0 {
		s.findOpen = false
		return 0
	}
	s.jumpToFindMatch(s.findMatches[0])
	return len(s.findMatches)
}

// SetPreviewMediaHooks connects a read-only preview session (such as the App Store
// README view) to a host-owned media lightbox so clicking images/videos expands them
// and active video players are never mounted twice simultaneously.
func (s *Session) SetPreviewMediaHooks(
	onOpen func(src string, isVideo bool),
	isExpanded func(src string) (thisExpanded bool, anyLightboxOpen bool),
) {
	if s == nil {
		return
	}
	s.onPreviewMediaOpen = onOpen
	s.isPreviewMediaExpanded = isExpanded
}

// ResolvePreviewVideoPlayer returns (creating if loaded) the shared *ui.VideoPlayer
// for src so the inline preview and host lightbox reuse the same playback session.
func (s *Session) ResolvePreviewVideoPlayer(src string) (*ui.VideoPlayer, bool) {
	if s == nil {
		return nil, false
	}
	return s.resolveVideoPlayer(src)
}

// PauseAllVideos ends any active temporary 3x boost and pauses every loaded video player.
func (s *Session) PauseAllVideos() {
	if s == nil {
		return
	}
	for src, p := range s.videoPlayers {
		if p == nil {
			continue
		}
		if st := s.videoCtrlStates[src]; st != nil {
			st.EndPlayerBoost(p)
		}
		p.Pause()
	}
}

func (s *Session) previewExpandedState(src string) (bool, bool) {
	if s == nil || s.isPreviewMediaExpanded == nil {
		return false, false
	}
	return s.isPreviewMediaExpanded(src)
}

func (s *Session) videoCtrlState(src string) *appUi.VideoControlState {
	if s.videoCtrlStates == nil {
		s.videoCtrlStates = make(map[string]*appUi.VideoControlState)
	}
	st, ok := s.videoCtrlStates[src]
	if !ok {
		st = &appUi.VideoControlState{BaseRate: 1.0, SavedVolume: 1.0}
		s.videoCtrlStates[src] = st
	}
	return st
}

func (s *Session) ClosePreview() {
	s.closeVideoPlayers()
}

func IsPreviewVideo(src string) bool {
	u, err := url.Parse(src)
	return err == nil && IsSupportedVideoPath(u.Path)
}
