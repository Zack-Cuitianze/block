package theme

import (
	"sync/atomic"

	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

// Keep stock palettes immutable. Theme plugins can use the same accent on a different paper.
type appearancePair struct {
	accent      model.AccentColor
	light, dark Palette
}

var builtInAppearance atomic.Pointer[appearancePair]

func SetAppearance(accent model.AccentColor) {
	if accent == model.AccentBlue {
		builtInAppearance.Store(nil)
		return
	}
	pair := &appearancePair{accent: accent, light: OceanLight, dark: OceanDark}
	pair.light.applyAccent(accent)
	pair.dark.applyAccent(accent)
	builtInAppearance.Store(pair)
}

// AccentSwatch is the vivid pigment shown in the picker. Text and small
// strokes use darker shades on paper and lighter shades against graphite.
func AccentSwatch(accent model.AccentColor, dark bool) ui.Color {
	switch accent {
	case model.AccentGreen:
		if dark {
			return ui.Hex("#83d987")
		}
		return ui.Hex("#62c55f")
	case model.AccentClay:
		if dark {
			return ui.Hex("#f1a17d")
		}
		return ui.Hex("#d5794f")
	default:
		if dark {
			return ui.Hex("#8ab4ff")
		}
		return OceanLight.Accent
	}
}

func (p *Palette) applyAccent(accent model.AccentColor) {
	swatch := AccentSwatch(accent, p.Dark)
	p.Accent = swatch
	if p.Dark {
		p.Link = swatch.Mix(p.Text, 0.14)
		p.AccentHover = swatch.Mix(p.Text, 0.18)
		p.AccentPressed = swatch.Mix(p.Paper, 0.15)
		p.SelectionBG = p.Paper.Mix(swatch, 0.29)
		p.SelectionFG = swatch.Mix(p.Text, 0.40)
		p.IconLitFill = p.Sidebar.Mix(swatch, 0.28)
		p.IconLitShade = p.Sidebar.Mix(swatch, 0.48)
	} else {
		switch accent {
		case model.AccentGreen:
			p.Accent, p.Link = ui.Hex("#398844"), ui.Hex("#30743a")
		case model.AccentClay:
			p.Accent, p.Link = ui.Hex("#bd633c"), ui.Hex("#a04a28")
		}
		p.AccentHover = p.Accent.Mix(p.Text, 0.12)
		p.AccentPressed = p.Accent.Mix(p.Text, 0.25)
		p.SelectionBG = p.Paper.Mix(swatch, 0.26)
		p.SelectionFG = p.Link.Mix(p.Text, 0.25)
		p.IconLitFill = p.Paper.Mix(swatch, 0.34)
		p.IconLitShade = p.Paper.Mix(swatch, 0.55)
	}
	p.IconLitDetail = p.Link
	p.ListBullet = p.Accent
	p.TodoRingHover = p.Accent
	p.TooltipAccent = p.Link
	p.AnnotationDone = p.SelectionBG
	p.AnnotSendFG = p.SelectionFG
}
