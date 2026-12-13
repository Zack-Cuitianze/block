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
