package ui

import (
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// TooltipPlacement controls whether the Ocean Paper tooltip prefers below or above the anchor.
type TooltipPlacement uint8

const (
	TooltipBelow TooltipPlacement = iota
	TooltipAbove
	TooltipLeading
)

// TooltipTone selects the semantic color for a row's leading trigger phrase.
type TooltipTone uint8

const (
	TooltipToneDefault TooltipTone = iota
	TooltipToneAccent
	TooltipToneDanger
)

// TooltipRow describes one row inside an Ocean Paper tooltip card.
type TooltipRow struct {
	LeadingBadge string
	Trigger      string
	TriggerTone  TooltipTone
	Badge        string
	BadgeTone    TooltipTone
	BadgeMono    bool
	Detail       string
	SplitDetail  bool
	Chips        []string
	Shortcut     string
}

// TooltipSpec configures a single-row or multi-row Ocean Paper tooltip (Scheme C).
type TooltipSpec struct {
	Rows        []TooltipRow
	Pill        bool
	Danger      bool
	Placement   TooltipPlacement
	Description string
}

func (s TooltipSpec) accessibilityText() string {
	if s.Description != "" {
		return s.Description
	}
	var parts []string
	for _, r := range s.Rows {
		var segs []string
		if r.LeadingBadge != "" {
			segs = append(segs, r.LeadingBadge)
		}
		if r.Trigger != "" {
			segs = append(segs, r.Trigger)
		}
		if r.Badge != "" {
			segs = append(segs, r.Badge)
		}
		if r.Detail != "" {
			segs = append(segs, r.Detail)
		}
		if len(r.Chips) > 0 {
			segs = append(segs, strings.Join(r.Chips, " "))
		}
		if r.Shortcut != "" {
			segs = append(segs, r.Shortcut)
		}
		if len(segs) > 0 {
			parts = append(parts, strings.Join(segs, " "))
		}
	}
	return strings.Join(parts, ", ")
}

func styleTooltipSurface(tip, anchor ui.Element, _ theme.Palette, spec TooltipSpec) {
	tip.Transition(TooltipFadeTransition()).AttachedOrigin()
	FloatingSurface(tip, FloatingTooltip)
	if spec.Pill {
		tip.Radius(theme.RadiusPill)
	}
	ApplyUIFontFeatures(tip)
	offset := MenuPx(theme.TooltipOffset)
	switch spec.Placement {
	case TooltipAbove:
		tip.AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, offset, 0)
	case TooltipLeading:
		tip.AttachTo(anchor, ui.AnchorLeft, ui.AnchorRight).Margin(0, MenuPx(theme.Space16), 0, 0)
	default:
		tip.AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(offset, 0, 0, 0)
	}
}

func tooltipPalette(c *ui.Context) theme.Palette {
	pal := theme.Ocean()
	if !theme.GlassShellEnabled() {
		return pal
	}
	if !theme.GlassUsesOpaqueSurface(c.Preferences()) {
		// Test the text against the least favorable backdrop under the tint.
		pal.TooltipBG = pal.Glass(false).MenuBG.Over(pal.Text)
	} else {
		pal.TooltipBG.A = 255
	}
	pal.TooltipAccent = pal.GlassTextColor(pal.TooltipAccent, pal.TooltipBG)
	pal.TooltipDanger = pal.GlassTextColor(pal.TooltipDanger, pal.TooltipBG)
	return pal
}

func renderTooltipShortcutPill(c *ui.Context, pal theme.Palette, shortcut string, _ bool) {
	ShortcutLabel(c, shortcut, ShortcutLabelStyle{
		Font:       "monospace",
		FontSize:   MenuPx(theme.FontMeta),
		LineHeight: MenuPx(theme.LineMeta),
		FontWeight: theme.WeightMono,
		Color:      pal.TooltipSecondaryFG(),
		IsShortcut: true,
	})
}

func renderTooltipMetaBadge(c *ui.Context, pal theme.Palette, label string, tone TooltipTone, mono bool) {
	if label == "" {
		return
	}
	bg := pal.TooltipPillBG
	fg := pal.TooltipPillFG
	switch tone {
	case TooltipToneAccent:
		bg = pal.Accent.Alpha(0.14)
		fg = pal.TooltipAccent
	case TooltipToneDanger:
		bg = pal.DangerSurface
		fg = pal.TooltipDanger
	}
	rad := MenuPx(theme.RadiusXS)
	if theme.GlassShellEnabled() {
		rad = theme.RadiusPill
	}
	pill := ui.Row(c).Height(MenuPx(theme.KeycapHeight)).PaddingX(MenuPx(theme.Space6)).
		Radius(rad).Background(bg).Shrink(0).AlignItems(ui.Center)
	pill.Children(func() {
		txt := ui.Text(c, label).
			FontSize(MenuPx(theme.FontSmall)).
			FixedLineHeight(MenuPx(theme.LineSmall)).
			TextColor(fg).
			SingleLine()
		if mono {
			txt.Font("monospace").FontWeight(theme.WeightMono).
				FontFeatures(append(theme.UIFontFeatures(), "tnum")...)
		} else {
			txt.FontWeight(theme.WeightControl)
		}
	})
}

func renderTooltipRow(c *ui.Context, pal theme.Palette, row TooltipRow, pill bool) {
	if row.LeadingBadge != "" {
		renderTooltipMetaBadge(c, pal, row.LeadingBadge, TooltipToneDefault, false)
	}
	triggerCol := pal.TooltipPrimaryFG()
	switch row.TriggerTone {
	case TooltipToneAccent:
		triggerCol = pal.TooltipAccent
	case TooltipToneDanger:
		triggerCol = pal.TooltipDanger
	}
	if row.Trigger != "" {
		triggerWeight := theme.WeightRegular
		if row.Detail != "" || row.Badge != "" || len(row.Chips) > 0 || row.TriggerTone != TooltipToneDefault {
			triggerWeight = theme.WeightControl
		}
		ShortcutLabel(c, row.Trigger, ShortcutLabelStyle{
			FontSize:   MenuPx(theme.FontSmall),
			LineHeight: MenuPx(theme.LineSmall),
			FontWeight: triggerWeight,
			Color:      triggerCol,
		}).MinWidth(0).Shrink(1).Ellipsis("…")
	}
	if row.Badge != "" {
		renderTooltipMetaBadge(c, pal, row.Badge, row.BadgeTone, row.BadgeMono)
	}
	if row.Detail != "" {
		ShortcutLabel(c, row.Detail, ShortcutLabelStyle{
			FontSize:   MenuPx(theme.FontSmall),
			LineHeight: MenuPx(theme.LineSmall),
			FontWeight: theme.WeightRegular,
			Color:      pal.TooltipSecondaryFG(),
		}).MinWidth(0).Shrink(1).Ellipsis("…")
	}
	for _, ch := range row.Chips {
		if ch != "" {
			renderTooltipMetaBadge(c, pal, ch, TooltipToneDefault, true)
		}
	}
	if row.Shortcut != "" {
		renderTooltipShortcutPill(c, pal, row.Shortcut, pill)
	}
}

// RichTooltip attaches an Ocean Paper tooltip card (single-row, shortcut-badge, split, or multi-row divided) to anchor.
func RichTooltip(c *ui.Context, anchor ui.Element, spec TooltipSpec) ui.Element {
	if len(spec.Rows) == 0 {
		return anchor
	}
	if desc := spec.accessibilityText(); desc != "" {
		anchor.Description(desc)
	}
	pal := tooltipPalette(c)
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		styleTooltipSurface(tip, anchor, pal, spec)
		width, _ := c.Size()
		if width > 0 {
			tip.MaxWidth(max(width-2*MenuPx(theme.Space12), 1))
		}
		if len(spec.Rows) == 1 {
			row := spec.Rows[0]
			gap := MenuPx(theme.TooltipGapDefault)
			if !row.SplitDetail && row.Shortcut == "" && row.Detail != "" {
				gap = MenuPx(theme.TooltipGapCompact)
			}
			padX := MenuPx(theme.TooltipPadXDefault)
			if row.Shortcut != "" && !spec.Pill {
				padX = MenuPx(theme.TooltipPadXCompact)
			}
			padY := MenuPx(theme.TooltipPadY)
			tip.Padding(padY, padX, padY, padX).AlignItems(ui.Center).Justify(ui.Center)
			tip.Children(func() {
				ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(gap).Children(func() {
					renderTooltipRow(c, pal, row, spec.Pill)
				})
			})
			return
		}
		tip.Children(func() {
			ui.Column(c).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
				for i, r := range spec.Rows {
					row := r
					if i > 0 {
						ui.Box(c).Height(1).FillWidth().Background(pal.TooltipDivider)
					}
					gap := MenuPx(theme.TooltipGapCompact)
					if row.Shortcut != "" || row.SplitDetail {
						gap = MenuPx(theme.TooltipGapDefault)
					}
					padY, padX := MenuPx(theme.Space6), MenuPx(theme.Space12)
					ui.Row(c).MinWidth(0).Padding(padY, padX, padY, padX).AlignItems(ui.Center).Gap(gap).Children(func() {
						renderTooltipRow(c, pal, row, false)
					})
				}
			})
		})
	})
	return anchor
}

// Tooltip attaches a single-line Ocean Paper tooltip card to anchor.
func Tooltip(c *ui.Context, anchor ui.Element, text string) ui.Element {
	if text == "" {
		return anchor
	}
	return RichTooltip(c, anchor, TooltipSpec{
		Rows:        []TooltipRow{{Trigger: text}},
		Description: text,
	})
}

// WrappedTooltip uses the shared tooltip surface for text that may span several lines.
func WrappedTooltip(c *ui.Context, anchor ui.Element, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	anchor.Description(text)
	pal := tooltipPalette(c)
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		styleTooltipSurface(tip, anchor, pal, TooltipSpec{Placement: TooltipAbove})
		width, _ := c.Size()
		margin := MenuPx(theme.Space12)
		maxWidth := MenuPx(460)
		if width > 2*margin {
			maxWidth = min(maxWidth, width-2*margin)
		}
		tip.MaxWidth(maxWidth).Padding(MenuPx(theme.TooltipPadY), MenuPx(theme.TooltipPadXDefault))
		tip.Children(func() {
			ui.Text(c, text).MinWidth(0).FontSize(MenuPx(theme.FontSmall)).
				FixedLineHeight(MenuPx(theme.LineSmall)).TextColor(pal.TooltipPrimaryFG())
		})
	})
}

// TooltipShortcut attaches an Ocean Paper tooltip with primary action label and a rounded shortcut badge.
func TooltipShortcut(c *ui.Context, anchor ui.Element, label, shortcut string) ui.Element {
	if label == "" && shortcut == "" {
		return anchor
	}
	return RichTooltip(c, anchor, TooltipSpec{
		Rows: []TooltipRow{{Trigger: label, Shortcut: shortcut}},
	})
}

// TooltipSplit attaches a single-row Ocean Paper tooltip with a primary label and hairline-separated secondary note.
func TooltipSplit(c *ui.Context, anchor ui.Element, primary, detail string) ui.Element {
	if primary == "" {
		return anchor
	}
	if detail == "" {
		return Tooltip(c, anchor, primary)
	}
	return RichTooltip(c, anchor, TooltipSpec{
		Rows: []TooltipRow{{Trigger: primary, Detail: detail, SplitDetail: true}},
	})
}

// TooltipCardSpec configures a multi-line Ocean Paper informational tooltip card
// with a title, optional monospace code identifier, primary body, and optional muted note.
type TooltipCardSpec struct {
	Title     string
	TitleTone TooltipTone
	Code      string
	Body      string
	Note      string
	Placement TooltipPlacement
	MaxWidth  float32
}

func renderTooltipCardBody(c *ui.Context, tip ui.Element, anchor ui.Element, pal theme.Palette, spec TooltipCardSpec) {
	title := strings.TrimSpace(spec.Title)
	code := strings.TrimSpace(spec.Code)
	body := strings.TrimSpace(spec.Body)
	note := strings.TrimSpace(spec.Note)
	styleTooltipSurface(tip, anchor, pal, TooltipSpec{Placement: spec.Placement})
	width, _ := c.Size()
	margin := MenuPx(theme.Space12)
	maxWidth := MenuPx(340)
	if spec.MaxWidth > 0 {
		maxWidth = MenuPx(spec.MaxWidth)
	}
	if width > 2*margin {
		maxWidth = min(maxWidth, width-2*margin)
	}
	tip.MaxWidth(maxWidth).Padding(MenuPx(theme.Space8), MenuPx(theme.Space12))
	titleCol := pal.TooltipPrimaryFG()
	switch spec.TitleTone {
	case TooltipToneAccent:
		titleCol = pal.TooltipAccent
	case TooltipToneDanger:
		titleCol = pal.TooltipDanger
	}
	tip.Children(func() {
		ui.Column(c).MinWidth(0).Gap(MenuPx(theme.Space4)).Children(func() {
			if title != "" || code != "" {
				ui.Row(c.Key("tip-hdr")).MinWidth(0).AlignItems(ui.Center).Gap(MenuPx(theme.Space6)).Wrap().Children(func() {
					if title != "" {
						ui.Text(c.Key("tip-title"), title).FontSize(MenuPx(theme.FontSmall)).FixedLineHeight(MenuPx(theme.LineSmall)).
							FontWeight(theme.WeightControl).TextColor(titleCol).SingleLine()
					}
					if code != "" {
						ui.Text(c.Key("tip-code"), code).Font("monospace").FontSize(MenuPx(theme.FontMeta)).FixedLineHeight(MenuPx(theme.LineMeta)).
							FontWeight(theme.WeightMono).TextColor(pal.TooltipSecondaryFG()).SingleLine()
					}
				})
			}
			if body != "" {
				ui.Text(c.Key("tip-body"), body).MinWidth(0).FontSize(MenuPx(theme.FontSmall)).
					FixedLineHeight(MenuPx(theme.LineSmall)).TextColor(pal.TooltipPrimaryFG())
			}
			if note != "" {
				noteMargin := MenuPx(theme.Space2)
				ui.Box(c.Key("tip-note-div")).FillWidth().Height(1).Background(pal.TooltipDivider).Margin(noteMargin, 0, noteMargin, 0)
				ui.Text(c.Key("tip-note"), note).MinWidth(0).FontSize(MenuPx(theme.FontSmall)).
					FixedLineHeight(MenuPx(theme.LineSmall)).TextColor(pal.TooltipSecondaryFG())
			}
		})
	})
}

// TooltipCard attaches a multi-line structured Ocean Paper tooltip card to anchor.
func TooltipCard(c *ui.Context, anchor ui.Element, spec TooltipCardSpec) ui.Element {
	title := strings.TrimSpace(spec.Title)
	body := strings.TrimSpace(spec.Body)
	note := strings.TrimSpace(spec.Note)
	if title == "" && body == "" && note == "" {
		return anchor
	}
	var a11y []string
	if title != "" {
		a11y = append(a11y, title)
	}
	if body != "" {
		a11y = append(a11y, body)
	}
	if note != "" {
		a11y = append(a11y, note)
	}
	anchor.Description(strings.Join(a11y, theme.Tr("，", ", ")))
	pal := tooltipPalette(c)
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		renderTooltipCardBody(c, tip, anchor, pal, spec)
	})
	return anchor
}

// AttachedTooltipCard renders an immediately visible Ocean Paper tooltip card
// anchored to target inside an Overlay (used when keyboard selection in a list
// highlights an item while input focus remains in a text field).
func AttachedTooltipCard(c *ui.Context, key any, anchor ui.Element, spec TooltipCardSpec, probeID string) {
	title := strings.TrimSpace(spec.Title)
	body := strings.TrimSpace(spec.Body)
	note := strings.TrimSpace(spec.Note)
	if title == "" && body == "" && note == "" {
		return
	}
	pal := tooltipPalette(c)
	ui.Overlay(c, func() {
		tip := ui.Box(c.Key(key)).PassThrough().IgnoreInput(true)
		renderTooltipCardBody(c, tip, anchor, pal, spec)
		if probeID != "" {
			Probe(tip, probeID)
		}
	})
}

// TooltipTrigger attaches a semantic trigger+effect tooltip (Ocean blue accent or destructive red).
func TooltipTrigger(c *ui.Context, anchor ui.Element, trigger, detail string, danger bool) ui.Element {
	tone := TooltipToneAccent
	if danger {
		tone = TooltipToneDanger
	}
	return RichTooltip(c, anchor, TooltipSpec{
		Danger: danger,
		Rows: []TooltipRow{{
			Trigger:     trigger,
			TriggerTone: tone,
			Detail:      detail,
		}},
	})
}
