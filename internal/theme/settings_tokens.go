package theme

import "github.com/egoist/mygo/ui"

// Settings, shared control, input, and system modal metrics & colour helpers.
// Kept separate from tokens.go / elevation.go so settings & modal styling stays
// self-contained while referencing the global scale tokens.
const (
	// Settings page canvas & card geometry.
	SettingsCardGap            = Space16
	SettingsCardPadX           = Space16
	SettingsCardPadY           = Space4
	SettingsCardTitlePadTop    = Space12
	SettingsCardTitlePadBottom = Space4
	SettingsPagePad            = Space20
	SettingsPagePadNarrow      = Space16
	SettingsPagePadBottom      = Space24

	// Segmented control track & segment item geometry.

	// Standard form input geometry.
	InputHeight                    = HeightCompact // 28
	InputPadX                      = Space8
	InputMultiLinePadY             = Space6
	InputFocusBorderSpread float32 = 1
	InputFocusHaloBlur     float32 = 2
	InputFocusHaloSpread   float32 = 1.5

	// Compact monospace metadata chip (hostnames, versions, addresses).
	MonoChipPadY = Space2
	MonoChipPadX = Space6

	// Checkbox box dimension.
	CheckboxSize float32 = 16

	// System modal geometry (480px default width, 16px outer radius, 20px padding).
	ModalRadius         float32 = 16
	ModalRadiusInner            = ModalRadius - 1
	ModalDefaultWidth   float32 = 480
	ModalPad                    = Space20
	ModalMargin                 = Space24
	ModalMarginCentered         = Space20
	ModalGroupGap               = Space8
	ModalSectionGap             = Space16
	ModalFooterTopGap           = Space24
	ModalButtonHeight           = HeightCompact // 28
	ModalButtonPadX     float32 = 14
	ModalButtonGap              = Space10

	// Menu & tooltip spacing tokens replacing raw literals in internal/ui.
	MenuSeparatorMarginY float32 = 3
	// MenuSeparatorInset lines the hairline up with the row content; MenuSeparatorFade
	// is the share of its length that melts into the glass at each end.
	MenuSeparatorInset float32 = Space10
	MenuSeparatorFade  float32 = 0.22
	InlineConfirmPadX          = Space8
	TooltipPadY        float32 = 5
	TooltipPadXCompact         = Space10
	TooltipPadXDefault float32 = 11
	TooltipGapCompact  float32 = 5
	TooltipGapDefault  float32 = 7
)

// SettingsCardBG returns the card fill for settings sections: crisp Paper in
// light mode and elevated Card above SettingsBG in dark mode.
func (p Palette) SettingsCardBG() ui.Color {
	if p.Dark {
		return p.Card
	}
	return p.Paper
}

// SettingsNavActiveBG returns the selected row fill in the settings sidebar:
// pure Paper in light mode and a gently lifted neutral surface in dark mode.
func (p Palette) SettingsNavActiveBG() ui.Color {
	if p.Dark {
		if p.SkinRepaintsShell() {
			return p.Card
		}
		return ui.Hex("#2c2c2c")
	}
	return p.Paper
}

// SettingsSubtleShadows returns the lightest elevation tier for raised inline
// surfaces such as the active settings sidebar row and active segmented thumb.
func (p Palette) SettingsSubtleShadows() []Shadow {
	if p.Dark {
		return []Shadow{{0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.28)}}
	}
	return []Shadow{{0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06)}}
}

// InkPrimaryColors returns foreground and background colours for the ink
// primary button: primary text fill with paper ink, inverting cleanly in dark mode.
func (p Palette) InkPrimaryColors(hovered, pressed bool) (fg, bg ui.Color) {
	fg = p.Paper
	bg = p.Text
	if p.Dark {
		if pressed {
			bg = p.Text.Mix(p.Paper, 0.20)
		} else if hovered {
			bg = p.Text.Mix(p.Paper, 0.10)
		}
		return fg, bg
	}
	if pressed {
		bg = p.Text.Mix(ui.Hex("#000000"), 0.28)
	} else if hovered {
		bg = p.Text.Mix(p.Paper, 0.14)
	}
	return fg, bg
}

// SecondaryButtonColors returns foreground, background, and border colours for
// a borderless tonal secondary button.
func (p Palette) SecondaryButtonColors(shellBG, hovered, pressed bool) (fg, bg, bd ui.Color) {
	fg = p.Text
	bd = ui.Transparent
	if p.Dark {
		switch {
		case pressed:
			bg = p.Text.Alpha(0.18)
		case hovered:
			bg = p.Text.Alpha(0.13)
		default:
			bg = p.Text.Alpha(0.08)
		}
		return fg, bg, bd
	}
	switch {
	case pressed:
		bg = p.Text.Alpha(0.14)
	case hovered:
		bg = p.Text.Alpha(0.10)
	default:
		bg = p.Text.Alpha(0.06)
	}
	return fg, bg, bd
}

// DangerButtonColors returns foreground, background, and border colours for a
// borderless soft-tinted danger button.
func (p Palette) DangerButtonColors(hovered, pressed bool) (fg, bg, bd ui.Color) {
	fg = p.Danger
	bd = ui.Transparent
	bg = p.DangerSurface
	if pressed {
		bg = p.DangerSurface.Mix(p.Danger, 0.24)
	} else if hovered {
		bg = p.DangerSurface.Mix(p.Danger, 0.14)
	}
	return fg, bg, bd
}

// ModalCancelColors returns foreground and borderless translucent gray fill for
// cancel pill buttons in modal footers.
func (p Palette) ModalCancelColors(hovered, pressed bool) (fg, bg ui.Color) {
	fg = p.Text
	if p.Dark {
		switch {
		case pressed:
			return fg, p.Text.Alpha(0.20)
		case hovered:
			return fg, p.Text.Alpha(0.14)
		default:
			return fg, p.Text.Alpha(0.09)
		}
	}
	switch {
	case pressed:
		return fg, p.Text.Alpha(0.14)
	case hovered:
		return fg, p.Text.Alpha(0.10)
	default:
		return fg, p.Text.Alpha(0.06)
	}
}

// ModalDangerColors returns white text on solid danger fill for destructive
// modal confirmation pill buttons.
func (p Palette) ModalDangerColors(hovered, pressed bool) (fg, bg ui.Color) {
	fg = p.MenuDangerHoverFG
	bg = p.Danger
	if p.Dark {
		if pressed {
			bg = p.Danger.Mix(ui.Hex("#000000"), 0.16)
		} else if hovered {
			bg = p.Danger.Mix(ui.Hex("#ffffff"), 0.10)
		}
		return fg, bg
	}
	if pressed {
		bg = p.Danger.Mix(ui.Hex("#000000"), 0.18)
	} else if hovered {
		bg = p.Danger.Mix(ui.Hex("#000000"), 0.08)
	}
	return fg, bg
}

// SegmentedTrackBG keeps the same contrast on settings cards and plain surfaces.
func (p Palette) SegmentedTrackBG() ui.Color {
	if p.Dark {
		return p.Paper.Mix(p.Text, 0.13)
	}
	return p.Paper.Mix(p.Text, 0.09)
}

// SegmentedActiveBG is the flat fill behind the selected label.
func (p Palette) SegmentedActiveBG() ui.Color {
	if p.Dark {
		return p.Paper.Mix(p.Text, 0.30)
	}
	return p.Paper
}

// InputSurfaceColors returns borderless tonal background colours for single-line
// and multi-line form inputs.
func (p Palette) InputSurfaceColors(focused, hovered bool) (bg, bd ui.Color) {
	bd = ui.Transparent
	if p.Dark {
		switch {
		case focused:
			bg = p.Text.Alpha(0.095)
		case hovered:
			bg = p.Text.Alpha(0.085)
		default:
			bg = p.Text.Alpha(0.065)
		}
		return bg, bd
	}
	switch {
	case focused:
		bg = p.Text.Alpha(0.075)
	case hovered:
		bg = p.Text.Alpha(0.07)
	default:
		bg = p.Text.Alpha(0.055)
	}
	return bg, bd
}

// InputFocusBorder returns the crisp accent border colour used for focused
// inputs and inline editing fields without muddying the hue.
func (p Palette) InputFocusBorder() ui.Color {
	if p.Dark {
		return p.Accent.Alpha(0.78)
	}
	return p.Accent.Alpha(0.72)
}

// InputFocusHalo returns a zero-jitter two-layer outer focus ring: a crisp 1px
// accent border paired with a soft feathered outer glow.
func (p Palette) InputFocusHalo() []Shadow {
	glowAlpha := float32(0.14)
	if p.Dark {
		glowAlpha = 0.18
	}
	return []Shadow{
		{0, 0, 0, InputFocusBorderSpread, p.InputFocusBorder()},
		{0, 0, InputFocusHaloBlur, InputFocusHaloSpread, p.Accent.Alpha(glowAlpha)},
	}
}

// UpdateActionPalette holds semantic surface, badge, and high-speed progress
// colours for actionable plugin update buttons across the App Store.
type UpdateActionPalette struct {
	FG           ui.Color
	BG           ui.Color
	HoverBG      ui.Color
	PressedBG    ui.Color
	BadgeDisc    ui.Color
	TrackBG      ui.Color
	TrackBorder  ui.Color
	FillStart    ui.Color
	FillEnd      ui.Color
	RailFill     ui.Color
	RailTip      ui.Color
	Sheen        ui.Color
	ProgressText ui.Color
	DoneBG       ui.Color
	DoneTrackBG  ui.Color
	DoneBorder   ui.Color
	DoneFG       ui.Color
}

// UpdateActionColors returns light or dark semantic tokens for store update
// buttons and their live progress-bar state.
func (p Palette) UpdateActionColors() UpdateActionPalette {
	fg := p.AccentText
	if fg.A == 0 {
		fg = readableOn(p.Accent, ui.Hex("#ffffff"), ui.Hex("#111622"), ui.Hex("#ffffff"))
	}
	doneFG := readableOn(p.Success, ui.Hex("#ffffff"), ui.Hex("#111622"), ui.Hex("#ffffff"))
	if p.Dark {
		return UpdateActionPalette{
			FG:           fg,
			BG:           p.Accent,
			HoverBG:      p.AccentHover,
			PressedBG:    p.AccentPressed,
			BadgeDisc:    fg.Alpha(0.20),
			TrackBG:      p.Accent.Alpha(0.14),
			TrackBorder:  p.Accent.Alpha(0.36),
			FillStart:    p.Accent.Alpha(0.20),
			FillEnd:      p.Accent.Alpha(0.34),
			RailFill:     p.Accent,
			RailTip:      ui.RGBA(255, 255, 255, 0.85),
			Sheen:        ui.RGBA(255, 255, 255, 0.16),
			ProgressText: p.Text,
			DoneBG:       p.Success,
			DoneTrackBG:  p.Success.Alpha(0.16),
			DoneBorder:   p.Success.Alpha(0.42),
			DoneFG:       doneFG,
		}
	}
	return UpdateActionPalette{
		FG:           fg,
		BG:           p.Accent,
		HoverBG:      p.AccentHover,
		PressedBG:    p.AccentPressed,
		BadgeDisc:    fg.Alpha(0.24),
		TrackBG:      p.Accent.Alpha(0.09),
		TrackBorder:  p.Accent.Alpha(0.28),
		FillStart:    p.Accent.Alpha(0.16),
		FillEnd:      p.Accent.Alpha(0.28),
		RailFill:     p.Accent,
		RailTip:      ui.RGBA(255, 255, 255, 0.92),
		Sheen:        ui.RGBA(255, 255, 255, 0.42),
		ProgressText: p.AccentPressed,
		DoneBG:       p.Success,
		DoneTrackBG:  p.Success.Alpha(0.12),
		DoneBorder:   p.Success.Alpha(0.34),
		DoneFG:       doneFG,
	}
}
