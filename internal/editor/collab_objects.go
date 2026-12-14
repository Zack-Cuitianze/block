package editor

import (
	"strings"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

func (s *Session) collabObjectTarget(idx int) string {
	if !s.collabAtomicBlock(idx) {
		return ""
	}
	b := &s.doc.Blocks[idx]
	if b.Kind == model.BlockImage {
		if s.imgResizeBlock == b.ID {
			return "image:resize"
		}
		if s.imagePopBlock == b.ID {
			if s.imagePopKind != "" {
				return "image:" + s.imagePopKind
			}
			return "image:more"
		}
		if IsSupportedVideoPath(b.ImageSrc) && (s.focusedBlock == idx || (s.activeVideoSrc != "" && s.activeVideoSrc == b.ImageSrc)) {
			return "video:view"
		}
		if s.hasWholeAtomicSelection() || (s.focusedBlock == idx && s.hasFocusedAtomicBlock()) {
			return "image:select"
		}
		return ""
	}
	if b.Kind == model.BlockCode && s.isPreviewOnlyCodeBlock(idx) && !s.isMindMapBlock(idx) {
		if s.hasWholeAtomicSelection() || (s.focusedBlock == idx && s.hasFocusedAtomicBlock()) {
			return "code:preview"
		}
		return ""
	}
	if s.hasWholeAtomicSelection() || (s.focusedBlock == idx && !s.isMindMapBlock(idx) && s.hasFocusedAtomicBlock()) {
		return "block"
	}
	return ""
}

func isCollabObjectPeer(b *model.Block, peer CollabPeerOverlay) bool {
	if b == nil {
		return false
	}
	t := peer.Target
	switch b.Kind {
	case model.BlockImage:
		return t == "block" || t == "image:select" || t == "image:resize" || t == "image:crop" ||
			t == "image:alt" || t == "image:size" || t == "image:more" || t == "image:lightbox" || t == "video:view"
	case model.BlockDivider:
		return t == "block"
	case model.BlockCode:
		// Preview-only code blocks (Mermaid / LaTeX / CSV / Plugin) also reflect peers editing their source!
		return t == "block" || t == "code:preview" || t == "code:lang" || t == ""
	}
	return t == "block"
}

// Draw inside the measured control so selection never moves or resizes content,
// and anchor a crisp Ocean Paper collaborator badge at the top-right corner.
func (s *Session) paintCollabObject(p *ui.Painter, r ui.Rect, idx int, radius float32, pal theme.Palette) {
	if s == nil || s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) || r.W <= 6 || r.H <= 6 {
		return
	}
	b := &s.doc.Blocks[idx]
	// MindMap renders its own fine-grained node/outline/source presence directly inside the card.
	if s.isMindMapBlock(idx) {
		var wholePeers []CollabPeerOverlay
		for _, peer := range s.collabTargetPeers(idx) {
			if peer.Target == "block" {
				wholePeers = append(wholePeers, peer)
			}
		}
		if len(wholePeers) == 0 {
			return
		}
		now := time.Now()
		paintCollabCardFrame(p, r, radius, wholePeers, pal, now, false)
		paintCollabBadgeRow(p, r.X+r.W-6, r.Y+6, r, wholePeers, nil, pal, now, true)
		return
	}

	peers := s.collabBlockPeers(idx)
	var matched []CollabPeerOverlay
	for _, peer := range peers {
		if isCollabObjectPeer(b, peer) {
			matched = append(matched, peer)
		}
	}
	if len(matched) == 0 {
		return
	}
	now := time.Now()
	fillTint := b.Kind == model.BlockDivider
	paintCollabCardFrame(p, r, radius, matched, pal, now, fillTint)

	badgeY := r.Y + 6
	clamp := r
	if b.Kind == model.BlockDivider {
		badgeY = r.Y - 20
		clamp = ui.Rect{}
	}
	paintCollabBadgeRow(p, r.X+r.W-6, badgeY, clamp, matched, func(peer CollabPeerOverlay) string {
		if b.Kind == model.BlockCode && peer.Target == "" {
			if peer.IsActivelyEditing(now) {
				return theme.Tr("源码·编写中", "Source · editing")
			}
			return theme.Tr("源码", "Source")
		}
		if b.Kind == model.BlockImage && (peer.Target == "image:select" || peer.Target == "block") {
			if IsSupportedVideoPath(b.ImageSrc) {
				return theme.Tr("视频", "Video")
			}
			return theme.Tr("图片", "Image")
		}
		if b.Kind == model.BlockDivider {
			return theme.Tr("分割线", "Divider")
		}
		if strings.HasPrefix(peer.Target, "code:preview") {
			return theme.Tr("预览", "Preview")
		}
		return ""
	}, pal, now, true)
}
