package editor

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Cell coordinates are zero-based. Single-cell focus encodes character-level rune offsets
// (`table:cell:r:c:anchor:head`) so remote carets & text selections paint inside the cell.
func (s *Session) collabTableTarget(idx int) string {
	if s == nil || s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) {
		return ""
	}
	b := &s.doc.Blocks[idx]
	tbl := b.Table
	if b.Kind != model.BlockTable || tbl == nil || len(tbl.Rows) == 0 || len(tbl.Rows[0]) == 0 {
		return ""
	}
	if s.tableMenuBlock == b.ID {
		i := s.tableMenuIndex
		switch s.tableMenuKind {
		case "table":
			return "table:all"
		case "row":
			if i >= 0 && i < len(tbl.Rows) {
				return fmt.Sprintf("table:row:%d", i)
			}
		case "col":
			if i >= 0 && i < len(tbl.Rows[0]) {
				return fmt.Sprintf("table:col:%d", i)
			}
		}
		return ""
	}
	if s.hasNonEmptySelection() {
		a, z := s.orderedSelection()
		if a.Block != idx || z.Block != idx {
			return ""
		}
		if row, col, relLo, relHi, ok := tableCellAtRuneRange(tbl, a.Offset, z.Offset); ok {
			// Preserve direction (anchor vs head) inside the cell.
			relA, relH := relLo, relHi
			if s.selAnchor.Block == idx && s.selHead.Block == idx && s.selAnchor.Offset > s.selHead.Offset {
				relA, relH = relHi, relLo
			}
			return fmt.Sprintf("table:cell:%d:%d:%d:%d", row, col, relA, relH)
		}
		// Match renderTableCell at boundaries, including empty cells.
		firstRow, firstCol, lastRow, lastCol := -1, -1, -1, -1
		pos := 0
		for r, row := range tbl.Rows {
			for c, cell := range row {
				end := pos + utf8.RuneCountInString(cell.PlainText())
				if (a.Offset < end && z.Offset > pos) || (pos == end && a.Offset <= pos && z.Offset >= pos) {
					if firstRow < 0 {
						firstRow, firstCol = r, c
					}
					lastRow, lastCol = r, c
				}
				pos = end + 1
				if pos > z.Offset {
					break
				}
			}
			if pos > z.Offset {
				break
			}
		}
		if firstRow < 0 {
			return ""
		}
		if firstRow != lastRow || firstCol != lastCol {
			return fmt.Sprintf("table:range:%d:%d:%d:%d", firstRow, firstCol, lastRow, lastCol)
		}
		return fmt.Sprintf("table:cell:%d:%d", firstRow, firstCol)
	}
	r, c := s.tableActiveRow, s.tableActiveCol
	if s.focusedBlock != idx || s.tableActiveBlock != b.ID || r < 0 || r >= len(tbl.Rows) || c < 0 || c >= len(tbl.Rows[r]) {
		return ""
	}
	if row, col, relLo, _, ok := tableCellAtRuneRange(tbl, s.selHead.Offset, s.selHead.Offset); ok && row == r && col == c {
		return fmt.Sprintf("table:cell:%d:%d:%d:%d", r, c, relLo, relLo)
	}
	return fmt.Sprintf("table:cell:%d:%d", r, c)
}

type collabTableRange struct {
	kind           string // "all", "row", "col", "cell", "range", "resize", "drag_row", "drag_col"
	r0, c0, r1, c1 int
	flow           bool
	hasTextPos     bool
	selA, selH     int
}

func parseCollabTableTarget(target string, rows, cols int) (collabTableRange, bool) {
	var area collabTableRange
	if rows <= 0 || cols <= 0 {
		return area, false
	}
	parts := strings.Split(target, ":")
	if len(parts) < 2 || len(parts) > 6 || parts[0] != "table" {
		return area, false
	}
	parseInt := func(s string) (int, bool) {
		v, err := strconv.Atoi(s)
		return v, err == nil && v >= 0
	}
	switch parts[1] {
	case "all":
		if len(parts) != 2 {
			return area, false
		}
		area.kind = "all"
		area.r1, area.c1 = rows-1, cols-1
	case "row":
		if len(parts) != 3 {
			return area, false
		}
		r, ok := parseInt(parts[2])
		if !ok {
			return area, false
		}
		area.kind = "row"
		area.r0, area.r1, area.c1 = r, r, cols-1
	case "col":
		if len(parts) != 3 {
			return area, false
		}
		c, ok := parseInt(parts[2])
		if !ok {
			return area, false
		}
		area.kind = "col"
		area.c0, area.c1, area.r1 = c, c, rows-1
	case "resize":
		if len(parts) != 3 {
			return area, false
		}
		c, ok := parseInt(parts[2])
		if !ok {
			return area, false
		}
		area.kind = "resize"
		area.c0, area.c1, area.r1 = c, c, rows-1
	case "drag":
		if len(parts) != 4 {
			return area, false
		}
		i, ok := parseInt(parts[3])
		if !ok {
			return area, false
		}
		switch parts[2] {
		case "row":
			area.kind = "drag_row"
			area.r0, area.r1, area.c1 = i, i, cols-1
		case "col":
			area.kind = "drag_col"
			area.c0, area.c1, area.r1 = i, i, rows-1
		default:
			return area, false
		}
	case "cell":
		if len(parts) != 4 && len(parts) != 6 {
			return area, false
		}
		r, okR := parseInt(parts[2])
		c, okC := parseInt(parts[3])
		if !okR || !okC {
			return area, false
		}
		area.kind = "cell"
		area.r0, area.c0, area.r1, area.c1 = r, c, r, c
		if len(parts) == 6 {
			a, okA := parseInt(parts[4])
			h, okH := parseInt(parts[5])
			if okA && okH {
				area.hasTextPos = true
				area.selA, area.selH = a, h
			}
		}
	case "range":
		if len(parts) != 6 {
			return area, false
		}
		r0, ok0 := parseInt(parts[2])
		c0, ok1 := parseInt(parts[3])
		r1, ok2 := parseInt(parts[4])
		c1, ok3 := parseInt(parts[5])
		if !ok0 || !ok1 || !ok2 || !ok3 {
			return area, false
		}
		area.kind = "range"
		area.r0, area.c0, area.r1, area.c1 = r0, c0, r1, c1
		area.flow = true
	default:
		return area, false
	}
	return area, area.r0 <= area.r1 && area.r1 < rows && area.c0 < cols && area.c1 < cols && (area.r0 != area.r1 || area.c0 <= area.c1)
}

func (s *Session) paintCollabTableSelections(p *ui.Painter, id model.BlockID, tbl *model.TableData, pal theme.Palette) {
	idx := s.blockIndexByID(id)
	if idx < 0 || tbl == nil || len(tbl.Rows) == 0 || len(tbl.Rows[0]) == 0 {
		return
	}
	cols := len(tbl.Rows[0])
	now := time.Now()
	blk := &s.doc.Blocks[idx]
	type cellBadgeAnchor struct {
		rect ui.Rect
		peer CollabPeerOverlay
		hint string
		row0 bool
	}
	var anchors []cellBadgeAnchor

	for _, peer := range s.collabTargetPeers(idx) {
		area, ok := parseCollabTableTarget(peer.Target, len(tbl.Rows), cols)
		if !ok {
			continue
		}
		editing := peer.IsActivelyEditing(now)
		fill := theme.CollabSurfaceTint(peer.ColorHex, pal, editing)
		border := theme.CollabColor(peer.ColorHex, pal)
		glow := theme.CollabGlowColor(peer.ColorHex, pal, editing)
		strokeW := s.scale(theme.TableSelectBorderWidth)
		if editing {
			strokeW = max(strokeW, 1.8)
		}

		var anchorRect ui.Rect
		hasAnchor := false
		for r := area.r0; r <= area.r1; r++ {
			lo, hi := area.c0, area.c1
			if area.flow && r > area.r0 {
				lo = 0
			}
			if area.flow && r < area.r1 {
				hi = cols - 1
			}
			hi = min(hi, len(tbl.Rows[r])-1)
			if lo > hi {
				continue
			}
			left, ok := s.tableCellRect(id, r, lo)
			if !ok {
				continue
			}
			right, ok := s.tableCellRect(id, r, hi)
			if !ok || right.X+right.W <= left.X {
				continue
			}
			left.W = right.X + right.W - left.X
			p.Fill(left, fill, theme.RadiusXS)
			p.Stroke(left, glow, theme.RadiusXS, strokeW+1.4)
			p.Stroke(left, border, theme.RadiusXS, strokeW)
			if !hasAnchor {
				anchorRect = left
				hasAnchor = true
			}
		}

		// Character-level remote caret & selection inside the active cell!
		if area.kind == "cell" && area.hasTextPos {
			if _, plain, lay, origin, ok := s.tableCellTextLayout(blk, area.r0, area.c0); ok && lay != nil {
				n := utf8.RuneCountInString(plain)
				aU16 := utf8RuneToUTF16(plain, clampInt(area.selA, 0, n))
				hU16 := utf8RuneToUTF16(plain, clampInt(area.selH, 0, n))
				if aU16 != hU16 {
					selFill := theme.CollabSelectionColor(peer.ColorHex, pal)
					for _, sr := range lay.SelectionRects(ui.TextInputRange{Start: min(aU16, hU16), End: max(aU16, hU16)}) {
						sr.X += origin.X
						sr.Y += origin.Y
						p.Fill(sr, selFill, theme.RadiusXS)
					}
				}
				cr := lay.Caret(hU16)
				ch := max(cr.H, s.scale(tableCellLineHeight))
				cx := origin.X + cr.X
				cy := origin.Y + cr.Y
				if editing {
					pulse := collabPulseFactor(now)
					p.Fill(ui.Rect{X: cx - 2, Y: cy - 1, W: 6, H: ch + 2}, border.Alpha(0.18+0.14*pulse), theme.RadiusXS)
				}
				p.Fill(ui.Rect{X: cx, Y: cy, W: 2, H: ch}, border, theme.RadiusPill)
				p.Fill(ui.Rect{X: cx - 1.5, Y: cy - 1.5, W: 5, H: 5}, border, theme.RadiusPill)
			}
		}

		if hasAnchor {
			var hint string
			switch area.kind {
			case "resize":
				hint = theme.Tr("调整列宽", "Resizing col")
			case "drag_row", "drag_col":
				hint = theme.Tr("移动行列", "Moving")
			case "all":
				hint = theme.Tr("整表", "Table")
			case "row":
				hint = fmt.Sprintf(theme.Tr("第%d行", "Row %d"), area.r0+1)
			case "col":
				hint = fmt.Sprintf(theme.Tr("第%d列", "Col %d"), area.c0+1)
			case "range":
				hint = theme.Tr("多格选中", "Range")
			case "cell":
				if editing {
					hint = fmt.Sprintf(theme.Tr("%d行%d列·编写中", "R%dC%d · editing"), area.r0+1, area.c0+1)
				} else {
					hint = fmt.Sprintf(theme.Tr("%d行%d列", "R%dC%d"), area.r0+1, area.c0+1)
				}
			}
			anchors = append(anchors, cellBadgeAnchor{rect: anchorRect, peer: peer, hint: hint, row0: area.r0 == 0})
		}
	}

	// Paint collaborator badges above each highlighted cell/selection after all cell borders.
	for _, anc := range anchors {
		badgeY := anc.rect.Y - 19
		if anc.row0 {
			badgeY = anc.rect.Y + anc.rect.H + 2
		}
		paintCollabBadge(p, anc.rect.X, badgeY, ui.Rect{}, anc.peer, anc.hint, pal, now, false)
	}
}
