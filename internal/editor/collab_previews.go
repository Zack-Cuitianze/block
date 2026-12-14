package editor

import (
	"fmt"
	"strings"
	"time"

	"block/internal/codepreview"
	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// csvCellAtOffset maps a rune offset inside CSV source text to a 0-based (row, col)
// matching codepreview.ParseCSVLimited (skipping blank lines and honoring quoted commas).
func csvCellAtOffset(src string, runeOff int) (row, col int, ok bool) {
	if src == "" {
		return 0, 0, false
	}
	if runeOff < 0 {
		runeOff = 0
	}
	rPos := 0
	nonEmptyRow := -1
	for line := range strings.SplitSeq(src, "\n") {
		lineRunes := len([]rune(line))
		lineEnd := rPos + lineRunes
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			nonEmptyRow++
		}
		if runeOff <= lineEnd {
			if trimmed == "" {
				if nonEmptyRow < 0 {
					return 0, 0, false
				}
				return nonEmptyRow, 0, true
			}
			rel := runeOff - rPos
			inQuotes := false
			curCol := 0
			ri := 0
			runes := []rune(line)
			for ri < len(runes) && ri < rel {
				ch := runes[ri]
				if ch == '"' && inQuotes && ri+1 < len(runes) && runes[ri+1] == '"' {
					ri += 2
					continue
				}
				if ch == '"' {
					inQuotes = !inQuotes
				} else if ch == ',' && !inQuotes {
					curCol++
				}
				ri++
			}
			return nonEmptyRow, curCol, true
		}
		rPos = lineEnd + 1
	}
	if nonEmptyRow < 0 {
		return 0, 0, false
	}
	return nonEmptyRow, 0, true
}

// mermaidTargetAtOffset projects a source cursor rune offset to the matching Mermaid edge index or node ID.
func mermaidTargetAtOffset(src string, runeOff int, nodes []string, edges []codepreview.MermaidEdge) (edgeIdx int, nodeID string) {
	edgeIdx = -1
	if src == "" {
		return -1, ""
	}
	lineNum := codeLineAtOffset(src, max(runeOff, 0))
	cur := 1
	var targetLine string
	for line := range strings.SplitSeq(src, "\n") {
		if cur == lineNum {
			targetLine = strings.TrimSpace(line)
			break
		}
		cur++
	}
	if targetLine == "" || strings.HasPrefix(targetLine, "%%") {
		return -1, ""
	}
	// Try matching an edge whose From and To identifiers both appear on this line.
	for i, e := range edges {
		if e.From != "" && e.To != "" && strings.Contains(targetLine, e.From) && strings.Contains(targetLine, e.To) {
			return i, ""
		}
	}
	// Otherwise match the first node identifier mentioned on this line.
	for _, n := range nodes {
		if n != "" && strings.Contains(targetLine, n) {
			return -1, n
		}
	}
	return -1, ""
}

// collabCodePreviewPeers collects remote peers currently inside block idx along with their resolved
// 1-based source line and rune offset (for cross-view CSV/Mermaid/LaTeX/Plugin highlighting).
type collabCodePreviewPeer struct {
	peer    CollabPeerOverlay
	runeOff int
	line    int
	hasOff  bool
}

func (s *Session) collabCodePreviewPeers(idx int, b *model.Block) []collabCodePreviewPeer {
	if s == nil || b == nil {
		return nil
	}
	peers := s.collabBlockPeers(idx)
	if len(peers) == 0 {
		return nil
	}
	out := make([]collabCodePreviewPeer, 0, len(peers))
	for _, peer := range peers {
		item := collabCodePreviewPeer{peer: peer}
		if peer.Target == "" && peer.Head >= 0 {
			off := s.peerRuneOffsetInBlock(peer, idx)
			item.runeOff = off
			item.line = codeLineAtOffset(b.Code, off)
			item.hasOff = true
		}
		out = append(out, item)
	}
	return out
}

// collabCodeHeaderHint formats a concise location tag for a collaborator inside a code/frontmatter/HTML block header.
func (s *Session) collabCodeHeaderHint(idx int, b *model.Block, peer CollabPeerOverlay, now time.Time) string {
	editing := peer.IsActivelyEditing(now)
	switch peer.Target {
	case "code:lang":
		return theme.Tr("切换语言", "Language")
	case "code:preview":
		return theme.Tr("预览", "Preview")
	}
	if peer.Target == "" && peer.Head >= 0 {
		off := s.peerRuneOffsetInBlock(peer, idx)
		if isFrontmatterBlock(idx, b) {
			if key := frontmatterKeyAtOffset(b.Code, off); key != "" {
				if editing {
					return fmt.Sprintf("%s·%s", truncateCollabRunes(key, 10), theme.Tr("编写中", "editing"))
				}
				return truncateCollabRunes(key, 10)
			}
		}
		canon := codepreview.CanonicalLanguage(b.Language)
		if canon == "csv" {
			if r, c, ok := csvCellAtOffset(b.Code, off); ok {
				if editing {
					return fmt.Sprintf(theme.Tr("%d行%d列·编写中", "R%dC%d · editing"), r+1, c+1)
				}
				return fmt.Sprintf(theme.Tr("%d行%d列", "R%dC%d"), r+1, c+1)
			}
		}
		line := codeLineAtOffset(b.Code, off)
		if line > 0 {
			if editing {
				return fmt.Sprintf("L%d·%s", line, theme.Tr("编写中", "editing"))
			}
			return fmt.Sprintf("L%d", line)
		}
	}
	return CollabActivityLabel(peer, "", now)
}

// collabAnnotationPeers returns remote collaborators currently viewing or editing annotation annID.
func (s *Session) collabAnnotationPeers(annID string) []CollabPeerOverlay {
	if s == nil || annID == "" {
		return nil
	}
	peers := s.collabPeersSnapshot()
	if len(peers) == 0 {
		return nil
	}
	editT := "annot:edit:" + annID
	viewT := "annot:view:" + annID
	var out []CollabPeerOverlay
	for _, p := range peers {
		if p.Target == editT || p.Target == viewT {
			out = append(out, p)
		}
	}
	return out
}

// paintCollabCSVCell draws fine-grained collaborator presence on a single CSV preview table cell.
func paintCollabCSVCell(p *ui.Painter, r ui.Rect, peers []CollabPeerOverlay, row, col int, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 || r.W <= 2 || r.H <= 2 {
		return
	}
	paintCollabCardFrame(p, r, theme.RadiusXS, peers, pal, now, true)
	paintCollabBadgeRow(p, r.X+r.W-2, r.Y-18, ui.Rect{}, peers, func(peer CollabPeerOverlay) string {
		if peer.IsActivelyEditing(now) {
			return fmt.Sprintf(theme.Tr("%d行%d列·编写中", "R%dC%d · editing"), row+1, col+1)
		}
		return fmt.Sprintf(theme.Tr("%d行%d列", "R%dC%d"), row+1, col+1)
	}, pal, now, true)
}

// paintCollabPreviewRow highlights a specific plugin preview row or Mermaid edge row with left rail + badge.
func paintCollabPreviewRow(p *ui.Painter, r ui.Rect, peers []CollabPeerOverlay, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 || r.W <= 4 || r.H <= 4 {
		return
	}
	primary := peers[0]
	editing := primary.IsActivelyEditing(now)
	col := theme.CollabColor(primary.ColorHex, pal)
	p.Fill(r, theme.CollabSurfaceTint(primary.ColorHex, pal, editing), theme.RadiusXS)
	p.Stroke(r, col.Alpha(0.65), theme.RadiusXS, 1.2)
	p.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 2, W: 2.5, H: max(r.H-4, 10)}, col, theme.RadiusPill)
	paintCollabBadgeRow(p, r.X+r.W-4, r.Y+max((r.H-17)*0.5, 1), r, peers, func(peer CollabPeerOverlay) string {
		if peer.IsActivelyEditing(now) {
			return theme.Tr("编写中", "Editing")
		}
		return theme.Tr("源码", "Source")
	}, pal, now, true)
}
