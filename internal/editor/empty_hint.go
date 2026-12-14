package editor

import (
	"time"

	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type emptyHintSpec struct {
	Text     string
	MenuKeys bool
	Armed    bool
}

// SetPlaceholder overrides the empty-document placeholder text on the first paragraph.
func (s *Session) SetPlaceholder(text string) {
	if s == nil {
		return
	}
	s.placeholder = text
}

func (s *Session) emptyHintFor(b *model.Block, deleteArmed bool) *emptyHintSpec {
	if b == nil || b.PlainText() != "" || b.Kind == model.BlockTable || b.Kind == model.BlockImage ||
		b.Kind == model.BlockDivider || b.Kind == model.BlockCode || b.Kind == model.BlockRawHTML {
		return nil
	}
	switch b.Kind {
	case model.BlockParagraph:
		if deleteArmed {
			return &emptyHintSpec{
				Text:  theme.Tr("再次按删除键删除此行", "Press Backspace again to delete this line"),
				Armed: true,
			}
		}
		if s.placeholder != "" && s.isEmptyDocument() {
			return &emptyHintSpec{
				Text:     s.placeholder,
				MenuKeys: !s.minimal,
			}
		}
		if s.minimal {
			return &emptyHintSpec{
				Text: theme.Tr("记下想法，输入 / 插入块…", "Jot an idea, type / for blocks…"),
			}
		}
		return &emptyHintSpec{
			Text:     theme.Tr("开始输入…", "Start typing…"),
			MenuKeys: true,
		}
	case model.BlockHeading1:
		return &emptyHintSpec{Text: theme.Tr("标题 1", "Heading 1")}
	case model.BlockHeading2:
		return &emptyHintSpec{Text: theme.Tr("标题 2", "Heading 2")}
	case model.BlockHeading3:
		return &emptyHintSpec{Text: theme.Tr("标题 3", "Heading 3")}
	case model.BlockHeading4:
		return &emptyHintSpec{Text: theme.Tr("标题 4", "Heading 4")}
	case model.BlockHeading5:
		return &emptyHintSpec{Text: theme.Tr("标题 5", "Heading 5")}
	case model.BlockHeading6:
		return &emptyHintSpec{Text: theme.Tr("标题 6", "Heading 6")}
	default:
		return nil
	}
}

// Paint on the row behind the handle and marker, without changing text bounds.
func (s *Session) paintWritingBand(line ui.Element, b *model.Block, empty bool, pal theme.Palette) {
	alpha := float32(0.55)
	if empty {
		alpha = 1
	}
	alpha = line.AnimateTo("writing-band", alpha, ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.CubicBezier(0.2, 0.8, 0.25, 1)})
	fill := pal.HintBand.Alpha(alpha)
	bleed := s.bandBleed() + s.scale(2)
	left := s.handleWidth() - s.scale(24+5)
	// On indented rows, keep the band clear of ancestor guides.
	if b.Indent > 0 || b.Kind.IsHeading() {
		left = s.leftContentGutter() + float32(min(max(b.Indent, 0), 12))*s.indentStep() - bleed
	}
	pad := s.scale(2)
	line.Draw(func(p *ui.Painter, r ui.Rect) {
		band := ui.Rect{X: r.X + left, Y: r.Y - pad, W: max(0, r.W-left+bleed), H: r.H + 2*pad}
		p.Fill(band, fill, theme.RadiusSM)
		if empty {
			appUi.RecordBounds("empty-line-band", band)
		}
	})
}

func (s *Session) renderEmptyHintRow(c *ui.Context, hint *emptyHintSpec, fontSize float32, weight int, lh float32) {
	if hint == nil {
		return
	}
	pal := theme.Ocean()
	hintCol := pal.Placeholder
	if hint.Armed {
		hintCol = pal.Danger
	}
	linePx := fontSize * lh
	hintRow := ui.Row(c.Key("empty-hint-row")).Absolute().Top(0).Left(0).Right(0).Height(linePx).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).IgnoreInput(true)
	hintRow.Children(func() {
		txt := ui.Text(c, hint.Text).FontSize(fontSize).FontWeight(weight).TextColor(hintCol).SingleLine()
		if edFont := resolvedEditorFont(); edFont != "" {
			txt.Font(edFont)
		}
		stdW := s.standardWidth()
		availBody := stdW
		if s.viewportWidth > 0 {
			availBody = max(s.viewportWidth-s.leftContentGutter()-s.rightContentInset(), 0)
		}
		if hint.MenuKeys && min(availBody, stdW) >= s.scale(220) {
			keys := ui.Row(c.Key("empty-hint-menu-keys")).AlignItems(ui.Center).Gap(theme.Space6)
			keys.Children(func() {
				if s.minimal {
					appUi.Keycap(c, "/")
				} else {
					for _, capLbl := range []string{"/", "、"} {
						appUi.Keycap(c, capLbl)
					}
					ui.Text(c, theme.Tr("菜单", "Menu")).FontSize(s.scale(theme.FontSmall)).TextColor(hintCol).SingleLine()
				}
			})
			appUi.Probe(keys, "empty-hint-menu-keys")
		}
	})
}
