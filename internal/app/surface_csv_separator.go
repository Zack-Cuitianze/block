package app

import (
	"strings"

	"block/internal/files"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const csvSeparators = ",\t;|"

func parseCSVProjection(text string, sep byte, detect bool) *csvSheet {
	fallback := sep
	if detect {
		sep = guessCSVSeparator(text, sep)
	}
	sheet := parseDelimitedSheet(text, sep)
	sheet.separator = sep
	if !detect || sheet.tooLarge || sheet.badLine == 0 && (sheet.uniformRecords() || sep == fallback && sheet.repeatedSeparator()) {
		return sheet
	}
	// A comma in the title of a semicolon file can look like a
	// delimiter until a later quoted field or single-column body disproves it.
	// Switch only if a complete alternative parse gives a regular table.
	for _, candidate := range csvSeparators {
		if byte(candidate) == sep || !strings.ContainsRune(text, candidate) {
			continue
		}
		other := parseDelimitedSheet(text, byte(candidate))
		if len(other.columns) > 2 && other.uniformRecords() {
			return other
		}
	}
	return sheet
}

// Do not reinterpret a valid ragged CSV or TSV just because a punctuation
// mark in its values happens to occur the same number of times on each row.
func (g *csvSheet) repeatedSeparator() bool {
	found := false
	for _, row := range g.rows {
		if len(row) > 1 {
			if found {
				return true
			}
			found = true
		}
	}
	return false
}

func (g *csvSheet) uniformRecords() bool {
	for _, row := range g.rows {
		if len(row) != 0 && len(row) != len(g.columns)-1 {
			return false
		}
	}
	return true
}

// Sample logical records without allocating a field for each delimiter in
// a very wide row. The full CSV parser still validates every record. Prefer
// the extension when its delimiter already splits the first record.
func guessCSVSeparator(text string, fallback byte) byte {
	text = strings.TrimLeft(strings.TrimPrefix(text, "\ufeff"), "\r\n")
	var first, score [128]int
	records := 0
	for len(text) > 0 && records < 16 {
		var count [128]int
		quoted := false
		i := 0
		for ; i < len(text); i++ {
			ch := text[i]
			if ch == '"' {
				quoted = !quoted // doubled quotes toggle twice
			} else if !quoted {
				if ch == '\n' {
					break
				}
				switch ch {
				case ',', '\t', ';', '|':
					count[ch]++
				}
			}
		}
		text = strings.TrimLeft(text[i:], "\r\n")
		if records == 0 {
			if count[fallback] > 0 {
				return fallback
			}
			first = count
		}
		for _, sep := range csvSeparators {
			if first[sep] != 0 && count[sep] != 0 {
				score[sep]++
				if count[sep] == first[sep] {
					score[sep]++
				}
			}
		}
		records++
	}
	best := fallback
	for _, sep := range csvSeparators {
		if score[sep] > score[best] || score[sep] == score[best] && first[sep] > first[best] {
			best = byte(sep)
		}
	}
	// Punctuation found only in a title is weak evidence of a delimiter.
	if records > 1 && score[best] <= 2 {
		return fallback
	}
	return best
}

func (s *TabSurface) renderCSVSeparator(c *ui.Context) {
	v := s.csv
	options := []bui.SelectOption{
		{ID: "csv-separator-auto", Label: theme.Tr("自动识别", "Auto-detect")},
		{ID: "csv-separator-comma", Value: ",", Label: theme.Tr("逗号", "Comma"), Hint: ","},
		{ID: "csv-separator-tab", Value: "\t", Label: theme.Tr("制表符", "Tab"), Hint: "Tab"},
		{ID: "csv-separator-semicolon", Value: ";", Label: theme.Tr("分号", "Semicolon"), Hint: ";"},
		{ID: "csv-separator-pipe", Value: "|", Label: theme.Tr("竖线", "Pipe"), Hint: "|"},
	}
	choice := ""
	if v.manualSeparator {
		choice = string(v.separator)
	} else {
		for _, opt := range options[1:] {
			if opt.Value == string(v.separator) {
				options[0].Label = theme.Tr("自动（"+opt.Label+"）", "Auto ("+opt.Label+")")
				break
			}
		}
	}
	v.separatorMenu.FitTrigger, v.separatorMenu.Borderless = true, true
	if bui.DropdownSelect(c, "csv-separator", &choice, options, &v.separatorMenu, theme.Tr("分隔符", "Delimiter")) {
		s.setCSVSeparator(choice)
		c.Invalidate()
	}
}

// Reinterpret the same source buffer. No conversion, edit or undo entry.
func (s *TabSurface) setCSVSeparator(choice string) {
	v := s.csv
	if s.book != nil || v.fixedSeparator || !s.finishCSVEdit() {
		return
	}
	files.UpdateNoteViewState(s.Path, func(st *files.NoteViewState) {
		st.CSVSeparator = choice
	})
	v.manualSeparator = choice != ""
	if v.manualSeparator {
		v.separator = choice[0]
	} else {
		v.separator = defaultCSVSeparator(s.Path)
	}
	v.buffer, v.sheet, v.ready, v.pending, v.target = nil, nil, nil, nil, nil
	v.find.sheet = nil
	s.RequestFocus()
}
