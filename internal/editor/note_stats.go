package editor

import (
	"unicode"
	"unicode/utf8"

	"block/internal/model"
)

type noteStatsCache struct {
	rev                uint64
	characters, blocks int
}

func noteCharacters(text string) (count int) {
	for _, ch := range text {
		if !unicode.IsSpace(ch) {
			count++
		}
	}
	return count
}

func noteSpanCharacters(spans []model.Span) (count int) {
	for i, span := range spans {
		// Match PlainText even if an imported span split a UTF-8 sequence.
		if i > 0 && len(span.Text) > 0 && !utf8.RuneStart(span.Text[0]) {
			return noteCharacters(model.PlainTextOfSpans(spans))
		}
		count += noteCharacters(span.Text)
	}
	return count
}

// NoteStats counts non-whitespace characters and content blocks in the live note.
func (s *Session) NoteStats() (characters, blocks int) {
	if s.doc == nil {
		return 0, 0
	}
	if cached := s.statsCache; cached.rev != 0 && cached.rev == s.docRev {
		return cached.characters, cached.blocks
	}
	for i := range s.doc.Blocks {
		block := &s.doc.Blocks[i]
		if isFrontmatterBlock(i, block) {
			continue
		}
		switch block.Kind {
		case model.BlockDivider:
			// The rule counts as a block, without its Markdown marker.
		case model.BlockCode, model.BlockRawHTML, model.BlockImage:
			characters += noteCharacters(block.PlainText())
		case model.BlockTable:
			// PlainText inserts only whitespace between cells and rows.
			if block.Table != nil {
				for _, row := range block.Table.Rows {
					for i := range row {
						characters += noteSpanCharacters(row[i].Spans)
					}
				}
			}
		default:
			count := noteSpanCharacters(block.Spans)
			if count == 0 && block.Kind == model.BlockParagraph {
				continue
			}
			characters += count
		}
		blocks++
	}
	s.statsCache = noteStatsCache{rev: s.docRev, characters: characters, blocks: blocks}
	return characters, blocks
}
