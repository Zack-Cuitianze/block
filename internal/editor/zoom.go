package editor

import (
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
)

func (s *Session) zoom() float32 {
	if s.minimal {
		return 1.0
	}
	z := theme.Zoom()
	if z <= 0 {
		return 1.0
	}
	return z
}

func (s *Session) menuScale() float32 {
	return s.zoom()
}

func (s *Session) scale(px float32) float32 {
	return px * s.zoom()
}

func (s *Session) standardWidth() float32 {
	return max(theme.EditorStandardWidth*s.zoom(), s.fullBodyW)
}

// updateFullBodyWidth fixes this frame's full-width body once the canvas width
// is known. It keeps the outline rail's minimum side margin, so the body never
// runs under the rail or the scrollbar. Previews, embeds and quick notes keep
// their own column.
func (s *Session) updateFullBodyWidth() {
	s.fullBodyW = 0
	if !theme.FullWidth() || s.embedded || s.notePreview || s.minimal || s.viewportWidth <= 0 {
		return
	}
	side := theme.OutlineRailMinLeftMargin + 1
	s.fullBodyW = max(s.viewportWidth-theme.ScrollGutter-2*side-s.leftContentGutter()-s.rightContentInset(), 0)
}

// SetCompactGutter keeps the block grip and heading fold controls available
// on narrow screens without reserving a second full gutter on the right.
func (s *Session) SetCompactGutter(compact bool) {
	s.compactGutter = compact
}

func (s *Session) handleWidth() float32 {
	if s.compactGutter {
		if s.readOnly {
			return s.scale(12)
		}
		return s.scale(50) // two 24px controls and their gap
	}
	return editorHandleWidth * s.zoom()
}

func (s *Session) rowGap() float32 {
	if s.compactGutter {
		return s.scale(4)
	}
	return editorRowGap * s.zoom()
}

func (s *Session) markerWidth() float32 {
	return editorMarkerWidth * s.zoom()
}

func (s *Session) indentStep() float32 {
	return editorIndentStep * s.zoom()
}

func (s *Session) codeFontSize() float32 {
	return 14 * s.zoom()
}

func (s *Session) tableMetrics() (fontSize, lineHeight, minRowH, minColW, maxColW, padY, padX float32) {
	z := s.zoom()
	return tableCellFontSize * z, tableCellLineHeight * z, tableMinRowHeight * z,
		tableMinColWidth * z, tableMaxColWidth * z, 6 * z, 10 * z
}

const editorBandBleed float32 = 8

func (s *Session) bandBleed() float32 {
	return editorBandBleed * s.zoom()
}

func (s *Session) outerFlowWidth() float32 {
	return s.standardWidth() + s.leftContentGutter() + s.rightContentInset()
}

func (s *Session) calloutFirstLineCenter(fontSize, lh float32) float32 {
	return s.scale(10) + fontSize*lh/2
}

// blockHandleTopScaled centers the gutter controls on the block's first line.
func (s *Session) blockHandleTopScaled(idx int, b *model.Block) float32 {
	return s.blockFirstLineCenter(idx, b) - s.scale(24)/2
}

// blockFirstLineCenter is the vertical center of the block's first row of
// content, measured from the top of its body: the first text line, the header
// bar of a card, or the first table row. Images and mind maps have no first
// line, so their controls stay near the top edge.
func (s *Session) blockFirstLineCenter(idx int, b *model.Block) float32 {
	const cardBorder float32 = 1
	fontSize, _, lh := s.textMetrics(b.Kind)
	lineH := fontSize * lh
	switch b.Kind {
	case model.BlockImage:
		return s.scale(16)
	case model.BlockDivider:
		return s.scale(18) / 2
	case model.BlockTable:
		// Cells center their text, so a wrapped neighbor pushes the first line down.
		_, cellLineH, minRowH, _, _, _, _ := s.tableMetrics()
		center := minRowH / 2
		if cell, ok := s.tableCellRect(b.ID, 0, 0); ok {
			center = cell.H / 2
			if _, _, _, origin, ok := s.tableCellTextLayout(b, 0, 0); ok {
				center = origin.Y - cell.Y + cellLineH/2
			}
		}
		return appUi.TableGridRuleWidth + center
	case model.BlockCode, model.BlockRawHTML:
		if isFrontmatterBlock(idx, b) {
			return s.scale(12) + s.codeFontSize()*1.5/2
		}
		return s.scale(theme.Space6 + theme.HeightMicro/2)
	}
	if s.embedLink(b) != "" {
		if st := s.fileEmbeds[b.ID]; st != nil && st.open {
			return cardBorder + embedTitleHeight/2
		}
		// The link text is centered in its row until it wraps past the row height.
		textH := lineH
		if r, ok := s.blockTextRect(b.ID); ok {
			textH = max(textH, r.H)
		}
		return max(s.embedLinkRowHeight()-textH, 0)/2 + lineH/2
	}
	if _, _, ok := s.matchBlockDecorator(b); ok {
		return cardBorder + s.scale(6) + lineH/2
	}
	if b.Kind == model.BlockCallout {
		return cardBorder + s.calloutFirstLineCenter(fontSize, lh)
	}
	if b.Kind == model.BlockQuote || b.QuoteDepth > 0 {
		return s.scale(2) + lineH/2
	}
	return lineH / 2
}
