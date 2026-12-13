//go:build blockperf

package editor

import (
	"time"
	"unicode/utf8"
)

// BenchmarkInput runs the editor's actual change handler and the next layout
// index update, without a window. Force an undo boundary on every keystroke.
func (s *Session) BenchmarkInput(idx int, text string) {
	s.lastUndoAt = time.Time{}
	s.focusedBlock = idx
	n := utf8.RuneCountInString(text)
	if t := s.doc.Blocks[idx].Table; t != nil {
		row := len(t.Rows) - 1
		s.tableActiveBlock, s.tableActiveRow, s.tableActiveCol = s.doc.Blocks[idx].ID, row, len(t.Rows[row])-1
		s.applyTableCellTextEdit(idx, row, s.tableActiveCol, text, n, n, 0)
	} else {
		s.applyBlockTextEdit(idx, text, n)
	}
	s.ensureVirtIndex(960, nil)
	s.Outline()
}

// BenchmarkViewport returns the indexed document height at the current zoom.
func (s *Session) BenchmarkViewport(width float32) float32 {
	s.lastVirtSig = width*1000 + s.zoom()
	return s.ensureVirtIndex(s.lastVirtSig, nil).totalHeight()
}

// BenchmarkTableWidths measures the first layout, including repeated values
// within the table but no measurements retained from previous frames.
func (s *Session) BenchmarkTableWidths(idx int, width float32) []float32 {
	b := &s.doc.Blocks[idx]
	delete(s.tableColCache, b.ID)
	widths, _ := s.resolveTableColWidths(b.ID, b.Table, width)
	return widths
}

func (s *Session) BenchmarkCursor(offset int) (int, int, bool) {
	s.focusedBlock = 0
	s.selHead = Position{Block: 0, Offset: offset}
	s.selAnchor = s.selHead
	return s.CollabCursorUTF16()
}
