package editor

import (
	"block/internal/model"
	"block/internal/theme"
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

func (s *Session) blockHandleTopScaled(b *model.Block, topGap float32) float32 {
	z := s.zoom()
	stripH := 24 * z
	if b == nil {
		return 0
	}
	switch {
	case b.Kind == model.BlockTable:
		return (tableMinRowHeight*z - stripH) * 0.5
	case b.Kind == model.BlockImage:
		return 4 * z
	case b.Kind == model.BlockCallout:
		fontSize, _, lh := s.textMetrics(b.Kind)
		return max(s.calloutFirstLineCenter(fontSize, lh)-stripH/2, -topGap)
	case b.Kind == model.BlockDivider:
		return max((18*z-stripH)*0.5, -topGap)
	case b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML:
		return max(5*z, -topGap)
	default:
		fontSize, _, lh := s.textMetrics(b.Kind)
		top := (fontSize*lh - stripH) * 0.5
		if b.Kind == model.BlockQuote || b.QuoteDepth > 0 {
			top += 2 * z
		}
		return max(top, -topGap)
	}
}
