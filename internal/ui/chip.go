package ui

import (
	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// ChipStyle picks the visual emphasis of a Chip button.
type ChipStyle uint8

const (
	ChipDefault ChipStyle = iota
	ChipPrimary
	ChipMuted
)

// ChipOptions configures a reusable compact chip button.
type ChipOptions struct {
	ID      string
	Label   string
	Hint    string
	Tooltip string
	Style   ChipStyle
}

// Chip renders an Ocean Paper compact action chip with optional trailing key hint.
func Chip(c *ui.Context, opts ChipOptions) ui.Element {
	pal := theme.Ocean()
	if opts.ID != "" {
		c.Key(opts.ID)
	}
	btn := ui.ButtonBase(c).Height(theme.HeightMicro).AlignItems(ui.Center).
		Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(opts.Label).
		PaddingX(theme.Space8).Gap(theme.Space4)
	glassMode := theme.GlassShellEnabled()
	fg, hint := pal.Text, pal.Accent
	weight := theme.WeightRegular
	if opts.Style == ChipPrimary {
		fg, weight = pal.Accent, theme.WeightControl
	} else if opts.Style == ChipMuted {
		fg = pal.TextSecondary
	}
	hovered, pressed := btn.Hovered(), btn.Pressed()
	if glassMode {
		g := pal.Glass(false)
		bg := glassGhostBackground(g, hovered, pressed, false)
		if opts.Style == ChipPrimary {
			bg = glassToneBackground(pal.Accent, hovered, pressed)
		}
		applyGlassControlColors(btn.Radius(theme.RadiusPill), pal, c.Preferences(), bg, ui.Transparent)
		glassControlFocus(btn, pal, bg)
		fg, hint = pal.GlassTextColor(fg, bg), pal.GlassTextColor(hint, bg)
	} else {
		switch {
		case opts.Style == ChipPrimary && hovered:
			btn.Background(pal.Accent.Alpha(0.18))
		case opts.Style == ChipPrimary:
			btn.Background(pal.Accent.Alpha(0.12))
		case hovered:
			btn.Background(pal.Hover)
		}
	}
	if opts.Tooltip != "" {
		Tooltip(c, btn, opts.Tooltip)
	}
	btn.Children(func() {
		label := ui.Text(c, opts.Label).FontSize(theme.FontMeta).FontWeight(weight).TextColor(fg).SingleLine()
		if glassMode {
			label.FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall)
		}
		if opts.Hint != "" {
			ShortcutLabel(c, opts.Hint, ShortcutLabelStyle{
				Font:       "monospace",
				FontSize:   theme.FontMeta,
				LineHeight: theme.LineMeta,
				FontWeight: theme.WeightMono,
				Color:      hint,
				IsShortcut: true,
			})
		}
	})
	if opts.ID != "" {
		Probe(btn, opts.ID)
	}
	return btn
}

// ChipSurface styles a Row as a compact borderless tag/prompt chip container.
func ChipSurface(el ui.Element, active bool) ui.Element {
	pal := theme.Ocean()
	bg := pal.CodeBG
	if active {
		bg = pal.Hover
	}
	el.Height(theme.HeightMicro).Padding(0, theme.Space4, 0, theme.Space8).Gap(theme.Space2).AlignItems(ui.Center)
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		bg = glassControlBackground(g, false, false, active)
		return glassSurfaceFill(el.Radius(theme.RadiusPill), nil, bg, bg.Over(pal.Card)).
			Border(theme.GlassBorderWidth, g.ControlBorder)
	}
	return el.Radius(theme.RadiusSM).Background(bg)
}

// BetaBadge renders an Ocean Paper borderless "Beta" status pill for preview plugins/features.
func BetaBadge(c *ui.Context, compact bool) {
	warningStatusPill(c, "Beta", compact)
}

// DelistedBadge renders a warning status pill for installed plugins removed from the App Store.
func DelistedBadge(c *ui.Context, compact bool) {
	warningStatusPill(c, theme.Tr("已下架", "Delisted"), compact)
}

func warningStatusPill(c *ui.Context, label string, compact bool) {
	pal := theme.Ocean()
	h := theme.HeightMicro
	padX := theme.Space8
	if compact {
		h = theme.KeycapHeight
		padX = theme.Space6
	}
	badge := ui.Row(c).Height(h).PaddingX(padX).Radius(theme.RadiusPill).Shrink(0).AlignItems(ui.Center)
	fg := pal.Warning
	if theme.GlassShellEnabled() {
		bg := glassToneBackground(pal.Warning, false, false)
		applyGlassControlColors(badge, pal, c.Preferences(), bg, ui.Transparent)
		fg = pal.GlassTextColor(fg, bg)
	} else {
		badge.Background(pal.WarningSurface)
	}
	badge.Children(func() {
		ui.Text(c, label).
			FontSize(theme.FontSmall).
			FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightRegular).
			TextColor(fg).
			SingleLine()
	})
}

// BetaBadgePlain renders a muted, borderless 12px "Beta" text label for dense lists such as sidebars.
func BetaBadgePlain(c *ui.Context) {
	pal := theme.Ocean()
	ui.Text(c, "Beta").
		FontSize(theme.FontSmall).
		FixedLineHeight(theme.LineSmall).
		FontWeight(theme.WeightRegular).
		TextColor(pal.TextSecondary).
		SingleLine().
		Shrink(0)
}

func monochromeStatusBadge(c *ui.Context, label string, compact bool) {
	pal := theme.Ocean()
	h := theme.HeightMicro
	if compact {
		h = theme.KeycapHeight
	}
	ui.Row(c).Height(h).Gap(theme.Space4).Shrink(0).AlignItems(ui.Center).Children(func() {
		icons.Draw(c, icons.Check, theme.IconMicro, pal.MinimalIconColors(pal.TextSecondary))
		ui.Text(c, label).
			FontSize(theme.FontSmall).
			FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightRegular).
			TextColor(pal.TextSecondary).
			SingleLine()
	})
}

// OfficialBadge renders an Ocean Paper "Official" badge for verified first-party plugins.
func OfficialBadge(c *ui.Context, compact bool) {
	monochromeStatusBadge(c, theme.Tr("官方", "Official"), compact)
}

// ReviewedBadge renders an Ocean Paper "Reviewed" badge for plugins from trusted reviewed authors.
func ReviewedBadge(c *ui.Context, compact bool) {
	monochromeStatusBadge(c, theme.Tr("已审核", "Reviewed"), compact)
}

// CommunityBadge renders a neutral outlined "Community" pill for third-party
// plugins not reviewed by Block. Same geometry as BetaBadge so adjacent badges
// share one centerline; the tooltip states the authorship boundary without
// implying the plugin is unsafe.
func CommunityBadge(c *ui.Context, compact bool) {
	pal := theme.Ocean()
	h := theme.HeightMicro
	padX := theme.Space8
	if compact {
		h = theme.KeycapHeight
		padX = theme.Space6
	}
	badge := ui.Row(c).Height(h).PaddingX(padX).Shrink(0).AlignItems(ui.Center)
	styleMetadataBadge(c, badge, pal, theme.RadiusPill)
	badge.Children(func() {
		ui.Text(c, theme.Tr("社区", "Community")).
			FontSize(theme.FontSmall).
			FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightRegular).
			TextColor(pal.TextSecondary).
			SingleLine()
	})
	Tooltip(c, badge, theme.Tr("由第三方开发者独立开发与维护，非 Block 出品", "Built and maintained by an independent developer, not by Block"))
}

// FileExtBadge renders a subtle Ocean Paper extension pill (e.g. JSON, PNG, MDX)
// beside non-.md entries in the file tree so note rows stay uncluttered while
// non-note formats remain identifiable at a glance.
func FileExtBadge(c *ui.Context, ext string, active bool) {
	pal := theme.Ocean()
	fg := pal.MenuMuted
	if active || theme.GlassShellEnabled() {
		fg = pal.TextSecondary
	}
	badge := ui.Row(c).Height(theme.KeycapHeight).PaddingX(theme.Space4).Shrink(0).AlignItems(ui.Center)
	styleMetadataBadge(c, badge, pal, theme.RadiusXS).Children(func() {
		ui.Text(c, ext).
			Font("monospace").
			FontSize(theme.FontMeta).
			FixedLineHeight(theme.LineMeta).
			FontWeight(theme.WeightMono).
			TextColor(fg).
			SingleLine()
	})
}

// MetaBadge renders an Ocean Paper compact metadata pill (e.g. HTML, UTF-8, version tags)
// using the default UI font stack. It sizes to its content and middle-truncates only when
// constrained by its parent row.
func MetaBadge(c *ui.Context, label string) {
	if label == "" {
		return
	}
	pal := theme.Ocean()
	badge := ui.Row(c).Height(theme.KeycapHeight).MinWidth(0).Shrink(1).PaddingX(theme.Space6).AlignItems(ui.Center)
	styleMetadataBadge(c, badge, pal, theme.RadiusXS).Children(func() {
		ui.Text(c, label).
			FontSize(theme.FontSmall).
			FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).
			TextColor(pal.TextSecondary).
			Shrink(1).
			MinWidth(0).
			SingleLine().
			Ellipsis("…").
			TruncateMiddle()
	})
}

// TagTone selects the semantic colour role of a SemanticTag pill.
type TagTone uint8

const (
	TagNeutral TagTone = iota
	TagAccent
	TagWarning
	TagSuccess
	TagDanger
	TagOutline
)

// TagOptions configures an Ocean Paper semantic metadata tag.
type TagOptions struct {
	Label    string
	Tone     TagTone
	Mono     bool
	Pill     bool
	Compact  bool
	Truncate bool
	Leading  func(fg ui.Color)
}

// SemanticTag renders an Ocean Paper / Liquid Glass compact metadata tag that
// replaces inline middle-dot separators across lists, headers, bars and popovers.
func SemanticTag(c *ui.Context, opts TagOptions) ui.Element {
	if opts.Label == "" && opts.Leading == nil {
		return ui.Element{}
	}
	pal := theme.Ocean()
	h := theme.HeightMicro
	padX := theme.Space8
	if opts.Compact {
		h = theme.KeycapHeight
		padX = theme.Space6
	}
	rad := theme.RadiusBadge
	if opts.Pill {
		rad = theme.RadiusPill
	}
	tag := ui.Row(c).Height(h).PaddingX(padX).Gap(theme.Space4).AlignItems(ui.Center)
	if opts.Truncate {
		tag.MinWidth(0).Shrink(1)
	} else {
		tag.Shrink(0)
	}

	fg := pal.TextSecondary
	weight := theme.WeightControl
	if opts.Mono {
		weight = theme.WeightMono
	}
	glassMode := theme.GlassShellEnabled()
	switch opts.Tone {
	case TagAccent:
		fg = pal.Accent
		if glassMode {
			bg := glassToneBackground(pal.Accent, false, false)
			applyGlassControlColors(tag.Radius(theme.RadiusPill), pal, c.Preferences(), bg, ui.Transparent)
			fg = pal.GlassTextColor(fg, bg)
		} else {
			tag.Radius(rad).Background(pal.Accent.Alpha(0.12))
		}
	case TagWarning:
		fg = pal.Warning
		if glassMode {
			bg := glassToneBackground(pal.Warning, false, false)
			applyGlassControlColors(tag.Radius(theme.RadiusPill), pal, c.Preferences(), bg, ui.Transparent)
			fg = pal.GlassTextColor(fg, bg)
		} else {
			tag.Radius(rad).Background(pal.WarningSurface)
		}
	case TagSuccess:
		fg = pal.Success
		if glassMode {
			bg := glassToneBackground(pal.Success, false, false)
			applyGlassControlColors(tag.Radius(theme.RadiusPill), pal, c.Preferences(), bg, ui.Transparent)
			fg = pal.GlassTextColor(fg, bg)
		} else {
			tag.Radius(rad).Background(pal.SuccessSurface)
		}
	case TagDanger:
		fg = pal.Danger
		if glassMode {
			bg := glassToneBackground(pal.Danger, false, false)
			applyGlassControlColors(tag.Radius(theme.RadiusPill), pal, c.Preferences(), bg, ui.Transparent)
			fg = pal.GlassTextColor(fg, bg)
		} else {
			tag.Radius(rad).Background(pal.DangerSurface)
		}
	case TagOutline:
		fg = pal.TextSecondary
		if glassMode {
			g := pal.Glass(false)
			applyGlassControlColors(tag.Radius(theme.RadiusPill), pal, c.Preferences(), g.ControlBG, g.ControlBorder)
		} else {
			tag.Radius(rad).Background(pal.Card).Border(1, pal.Hairline)
		}
	default:
		styleMetadataBadge(c, tag, pal, rad)
	}

	tag.Children(func() {
		if opts.Leading != nil {
			opts.Leading(fg)
		}
		if opts.Label != "" {
			txt := ui.Text(c, opts.Label).
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				FontWeight(weight).
				TextColor(fg).
				SingleLine()
			if opts.Mono {
				txt.Font("monospace").FontFeatures(append(theme.UIFontFeatures(), "tnum")...)
			}
			if opts.Truncate {
				txt.MinWidth(0).Shrink(1).Ellipsis("…")
			}
		}
	})
	return tag
}

// CountTag renders a non-shrinking tabular-nums counter pill (e.g. "3 处", "7", "12/48").
func CountTag(c *ui.Context, label string, accent bool) ui.Element {
	tone := TagNeutral
	if accent {
		tone = TagAccent
	}
	return SemanticTag(c, TagOptions{
		Label:   label,
		Tone:    tone,
		Mono:    true,
		Pill:    true,
		Compact: true,
	})
}

// MetricChip renders a compact outlined stat chip with a bold monospace number and muted unit
// (e.g. "18 节点", "4 任务", "2 链接").
func MetricChip(c *ui.Context, value, unit string) ui.Element {
	if value == "" && unit == "" {
		return ui.Element{}
	}
	pal := theme.Ocean()
	chip := ui.Row(c).Height(theme.KeycapHeight).PaddingX(theme.Space6).Gap(theme.Space4).
		Shrink(0).AlignItems(ui.Center)
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		applyGlassControlColors(chip.Radius(theme.RadiusPill), pal, c.Preferences(), g.ControlBG, g.ControlBorder)
	} else {
		chip.Radius(theme.RadiusBadge).Background(pal.Card).Border(1, pal.Hairline)
	}
	chip.Children(func() {
		if value != "" {
			ui.Text(c, value).
				Font("monospace").
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightTitle).
				FontFeatures(append(theme.UIFontFeatures(), "tnum")...).
				TextColor(pal.Text).
				SingleLine()
		}
		if unit != "" {
			ui.Text(c, unit).
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightRegular).
				TextColor(pal.TextSecondary).
				SingleLine()
		}
	})
	return chip
}

func styleMetadataBadge(c *ui.Context, badge ui.Element, pal theme.Palette, solidRadius float32) ui.Element {
	if theme.GlassShellEnabled() {
		return applyGlassControlColors(badge.Radius(theme.RadiusPill), pal, c.Preferences(), pal.Glass(false).ListSelectedBG, ui.Transparent)
	}
	return badge.Radius(solidRadius).Background(pal.MenuHover)
}
