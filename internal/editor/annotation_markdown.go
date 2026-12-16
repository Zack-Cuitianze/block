package editor

import (
	"block/internal/theme"
	appUi "block/internal/ui"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type annotMDKey struct {
	text, muted, accent, codeBG, hairline, quoteBar ui.Color
	fontSize, lineHeight                            float32
}

func annotationAnswerTypography(mode annotationLayoutMode) (fontSize, lineHeight float32) {
	switch mode {
	case annotLayoutNarrow:
		return theme.FontSmall, theme.LineBody / theme.FontSmall
	case annotLayoutBelow:
		return theme.FontEditor, theme.LineHeading / theme.FontEditor
	default:
		return theme.FontBody, theme.LineTitle / theme.FontBody
	}
}

// annotationMarkdown renders an AI answer read-only as Markdown, styled like the AI panel.
func (s *Session) annotationMarkdown(c *ui.Context, text string, mode annotationLayoutMode) {
	pal := theme.Ocean()
	fontSize, lineHeight := annotationAnswerTypography(mode)
	key := annotMDKey{pal.Text, pal.TextSecondary, pal.Accent, pal.CodeBlockBG, pal.Hairline, pal.QuoteBar, fontSize, lineHeight}
	if s.annotMDOpts.Theme == nil || s.annotMDKey != key {
		s.annotMDKey = key
		s.annotMDOpts.Theme = &markdown.Theme{
			FontSize:            fontSize,
			LineHeight:          lineHeight,
			Text:                pal.Text,
			Muted:               pal.TextSecondary,
			Link:                pal.Accent,
			Strong:              pal.Text,
			StrongWeight:        600,
			Code:                pal.Text,
			CodeBackground:      pal.CodeBlockBG,
			CodeBlockBackground: pal.CodeBlockBG,
			CodeBlockBorder:     pal.Hairline,
			Rule:                pal.Hairline,
			TableBorder:         pal.Hairline,
			TableHeader:         pal.CodeBlockBG,
			// The view is built under the menu theme, so name what it would
			// otherwise take from the window's.
			QuoteBar:        pal.QuoteBar,
			QuoteText:       pal.TextSecondary,
			CodeBlockRadius: theme.RadiusSM + 2,
			Checkbox:        pal.Accent,
		}
	}
	svc := c.Services()
	s.annotMDOpts.OnLink = func(url string) {
		if ui.SafeToOpen(url) {
			s.openExternalURL(svc, url)
		} else if _, inline := decodeInlinePathLink(url); !inline {
			// Comments can come from other people: local targets stay inside the notebook.
			s.openBlockLink(svc, url)
		}
	}
	appUi.MenuThemed(c).FillWidth().MinWidth(0).Children(func() {
		markdown.View(c, text, &s.annotMDOpts)
	})
}
