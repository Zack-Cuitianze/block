package ui

import (
	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Settings layout primitives: a wide centred content column with flat
// borderless sections, clean section titles, and subtle hairline row dividers.

var (
	settingsSectionRows        []int
	settingsStandaloneHasTitle bool
	settingsStandaloneRows     int
)

// inSettingsSection reports whether rendering is currently inside a SettingsSection.
func inSettingsSection() bool {
	return len(settingsSectionRows) > 0
}

// SettingsSection renders a settings card column; place SettingsRow /
// SettingsRowFrame children inside. For titled groups in Liquid Glass mode,
// prefer SettingsGroup / SettingsGroupWithIcon so the section heading sits
// cleanly above the soft-paper card.
func SettingsSection(c *ui.Context, children func()) ui.Element {
	nested := len(settingsSectionRows) > 0
	settingsSectionRows = append(settingsSectionRows, 0)
	defer func() {
		settingsSectionRows = settingsSectionRows[:len(settingsSectionRows)-1]
		if !nested {
			settingsStandaloneHasTitle = false
		}
	}()
	col := ui.Column(c).FillWidth().MinWidth(0)
	if !nested && theme.GlassShellEnabled() {
		GroupCardSurface(col).Padding(theme.Space4, theme.GlassGroupPadX, theme.Space4, theme.GlassGroupPadX)
	}
	return col.Children(children)
}

// SettingsGroup renders a titled settings section: in Liquid Glass mode the
// heading sits directly on the paper canvas above a soft-paper card; in classic
// solid mode it renders as a single flat section column.
func SettingsGroup(c *ui.Context, title string, trailing func(), children func()) ui.Element {
	return SettingsGroupWithIcon(c, nil, title, trailing, children)
}

// SettingsGroupWithIcon is SettingsGroup with an optional leading icon slot.
func SettingsGroupWithIcon(c *ui.Context, leading func(), title string, trailing func(), children func()) ui.Element {
	if !theme.GlassShellEnabled() {
		return SettingsSection(c, func() {
			if title != "" || leading != nil || trailing != nil {
				SettingsSectionTitleWithIcon(c, leading, title, trailing)
			}
			children()
		})
	}
	return ui.Column(c).FillWidth().MinWidth(0).Children(func() {
		if title != "" || leading != nil || trailing != nil {
			SettingsSectionTitleWithIcon(c, leading, title, trailing)
		}
		SettingsSection(c, children)
	})
}

// SettingsSectionTitle renders a section heading with an optional trailing
// action (e.g. SettingsTextAction) on the right.
func SettingsSectionTitle(c *ui.Context, title string, trailing func()) {
	SettingsSectionTitleWithIcon(c, nil, title, trailing)
}

// SettingsSectionTitleWithIcon renders a section heading with an optional
// leading icon slot and trailing action.
func SettingsSectionTitleWithIcon(c *ui.Context, leading func(), title string, trailing func()) {
	pal := theme.Ocean()
	inCard := len(settingsSectionRows) > 0
	if inCard {
		settingsSectionRows[len(settingsSectionRows)-1] = 0
	} else {
		settingsStandaloneHasTitle = true
		settingsStandaloneRows = 0
	}
	hdr := ui.Row(c).FillWidth().MinWidth(0).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space12).
		MinHeight(theme.SettingsSectionTitleH).Margin(0, 0, theme.Space6, 0)
	titleSize, titleLine := theme.FontBody, theme.LineBody
	titleWeight := theme.WeightTitle
	titleColor := pal.Text
	if theme.GlassShellEnabled() && !inCard {
		hdr.Padding(0, theme.Space4)
		titleSize, titleLine = theme.FontSmall, theme.LineSmall
		titleWeight = theme.WeightControl
		titleColor = pal.TextSecondary
	}
	hdr.Children(func() {
		ui.Row(c).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
			if leading != nil {
				leading()
			}
			FadeText(c, title).FontSize(titleSize).FixedLineHeight(titleLine).FontWeight(titleWeight).
				TextColor(titleColor).MinWidth(0).Shrink(1)
		})
		if trailing != nil {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space4).Children(trailing)
		}
	})
}

// SettingsRowFrame styles a settings row with standard minimum height and, in
// Liquid Glass grouped cards, a whisper-thin top hairline between sibling rows.
func SettingsRowFrame(el ui.Element) ui.Element {
	if n := len(settingsSectionRows); n > 0 {
		isFirst := settingsSectionRows[n-1] == 0
		settingsSectionRows[n-1]++
		el.FillWidth().MinWidth(0).MinHeight(theme.SettingsRowHeight).
			AlignItems(ui.Center).Gap(theme.Space16)
		if !isFirst && theme.GlassShellEnabled() {
			el.BorderWidth(theme.GlassBorderWidth, 0, 0, 0).
				BorderColor(theme.Ocean().Glass(false).SettingsRowDivider)
		}
		return el
	}
	if settingsStandaloneHasTitle {
		settingsStandaloneRows++
	}
	el.FillWidth().MinWidth(0).MinHeight(theme.SettingsRowHeight).
		AlignItems(ui.Center).Gap(theme.Space16)
	return el
}

// SettingsRow renders "label …… control" on a hairline-separated card row.
func SettingsRow(c *ui.Context, label string, control func()) ui.Element {
	pal := theme.Ocean()
	return SettingsRowFrame(ui.Row(c)).Justify(ui.SpaceBetween).Children(func() {
		FadeText(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightRegular).
			TextColor(pal.Text).MinWidth(0).Shrink(1)
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Gap(theme.Space12).Children(control)
	})
}

// SettingsTextAction renders a borderless accent text button (optional
// leading icon), used for section-level actions such as "+ 添加".
func SettingsTextAction(c *ui.Context, id, label string, leading *icons.Icon) ui.Element {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(id)).Height(theme.HeightChrome).PaddingX(theme.Space8).Gap(theme.Space4).
		AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(label)
	hov := btn.Hovered()
	prs := btn.Pressed()
	bg := ui.Transparent
	if prs {
		bg = pal.Selected
	} else if hov {
		bg = pal.Hover
	}
	fg := pal.Accent
	if theme.GlassShellEnabled() {
		bg = glassGhostBackground(pal.Glass(false), hov, prs, false)
		fg = pal.GlassTextColor(fg, bg)
		applyGlassControlColors(btn.Radius(theme.RadiusPill), pal, c.Preferences(), bg, ui.Transparent)
		glassControlFocus(btn, pal, bg)
	} else {
		AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	Probe(btn, id)
	btn.Children(func() {
		if leading != nil {
			icons.Draw(c, *leading, theme.IconMicro, pal.DuoIconColors(fg))
		}
		ui.Text(c, label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).
			TextColor(fg).SingleLine()
	})
	return btn
}

// SettingsSegmented shares the standard segmented control.
func SettingsSegmented(c *ui.Context, id string, active *int, options []SegmentOption) bool {
	return SegmentedControl(c, id, active, options)
}

// MonoChip renders a compact inline monospace value badge (hostnames, versions,
// addresses): monospace FontMeta on CodeBG with RadiusXS and 2×6 padding.
func MonoChip(c *ui.Context, text string) ui.Element {
	pal := theme.Ocean()
	chip := ui.Row(c).Padding(theme.MonoChipPadY, theme.MonoChipPadX).AlignItems(ui.Center).Shrink(0)
	if theme.GlassShellEnabled() {
		styleMetadataBadge(c, chip, pal, theme.RadiusXS)
	} else {
		chip.Radius(theme.RadiusXS).Background(pal.CodeBG)
	}
	return chip.Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
			FontWeight(theme.WeightMono).TextColor(pal.TextSecondary).SingleLine()
	})
}
