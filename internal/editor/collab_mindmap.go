package editor

import (
	"strings"
	"time"

	"block/internal/codepreview"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
)

func (s *Session) collabMindMapTarget(idx int) (string, bool) {
	if s == nil || s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return "", false
	}
	b := &s.doc.Blocks[idx]
	if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
		return "", false
	}
	st := s.mindMapStates[b.ID]
	if st == nil || st.LastSource != b.Code {
		return "", false
	}
	if s.focusedBlock != idx && !st.Fullscreen {
		return "", false
	}
	return st.CollabTarget()
}

func (s *Session) collabMindMapPeers(idx int) []mindmap.PeerSelection {
	pal := theme.Ocean()
	now := time.Now()
	var selections []mindmap.PeerSelection
	for _, peer := range s.collabBlockPeers(idx) {
		target := peer.Target
		if target == "" {
			target = "mm:canvas"
		}
		if strings.HasPrefix(target, "mm:") {
			selections = append(selections, mindmap.PeerSelection{
				ClientID: peer.ClientID,
				Name:     peer.DisplayName(),
				Target:   target,
				Color:    theme.CollabColor(peer.ColorHex, pal),
				ColorHex: peer.ColorHex,
				Editing:  peer.IsActivelyEditing(now),
				ReadOnly: peer.ReadOnly,
			})
		}
	}
	return selections
}
