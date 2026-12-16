package ui

import (
	"math"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// SelectOption describes one selectable entry in DropdownSelect.
type SelectOption struct {
	ID     string
	Value  string
	Label  string
	Hint   string
	Swatch ui.Color
}

// DropdownSelectState holds transient popover state for a single DropdownSelect control.
type DropdownSelectState struct {
	Open        bool
	TriggerRect ui.Rect
	Scroll      ui.ScrollState
	Cursor      int
	// MenuWidth, when set, is the menu's minimum width (default 144 or the trigger width).
	MenuWidth float32
	// Compact fixes the trigger and menu width to fit the widest option (with room for the checkmark)
	// instead of using the 180px form-field minimum.
	Compact bool
	// FitTrigger sizes an inline trigger to its current value, keeping the menu wide enough for every option.
	FitTrigger bool
	// Borderless renders the trigger with a transparent background and no border at rest,
	// revealing a light hover background on interaction.
	Borderless bool
	// PreferAbove opens the menu above TriggerRect when space permits.
	PreferAbove bool
	// AlignLeft pins the menu's left edge to TriggerRect instead of right-aligning.
	AlignLeft bool
}

// DropdownSelect renders an Ocean Paper dropdown trigger button and viewport-aware floating menu.
func DropdownSelect(
	c *ui.Context,
	id string,
	value *string,
	options []SelectOption,
	state *DropdownSelectState,
	placeholder string,
) bool {
	if state == nil || value == nil {
		return false
	}
	curVal := *value
	activeLabel := placeholder
	var activeSwatch ui.Color
	for _, opt := range options {
		if opt.Value == curVal {
			activeLabel = opt.Label
			activeSwatch = opt.Swatch
			break
		}
	}
	if activeLabel == "" && len(options) > 0 {
		activeLabel = options[0].Label
		activeSwatch = options[0].Swatch
	}

	open := state.Open

	if id != "" {
		c.Key(id)
	}
	btn := DropdownTrigger(c, DropdownTriggerOptions{
		Label:      activeLabel,
		Swatch:     activeSwatch,
		Open:       open,
		Borderless: state.Borderless,
	}).MaxWidth(theme.AIPanelDefaultWidth)
	if state.FitTrigger {
		textW, _ := c.MeasureText(0, ui.Span{Text: activeLabel, Size: theme.FontBody})
		chrome := theme.Space12 + theme.Space8 + theme.IconInline + theme.Space10
		if activeSwatch.A > 0 {
			chrome += theme.IconInline + theme.Space8
		}
		btn.Width(float32(math.Ceil(float64(textW))) + chrome + theme.Space2).Shrink(0)
	} else if state.Compact {
		btn.Width(compactSelectWidth(c, options, placeholder)).Shrink(0)
	} else {
		btn.Width(180).MinWidth(0).Shrink(1)
	}

	btn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		state.TriggerRect = r
		if id != "" && IsProbeEnabled() {
			RecordBounds(id, r)
		}
	})

	if btn.Clicked() {
		state.Open = !state.Open
		state.Cursor = -1
	}

	changed := false
	var menuMinW float32
	if state.FitTrigger && state.Open {
		menuMinW = compactSelectWidthScaled(c, options, placeholder, MenuScale())
	}
	if picked := selectMenu(c, id, options, state, curVal, menuMinW); picked >= 0 {
		if nextVal := options[picked].Value; nextVal != *value {
			*value = nextVal
			changed = true
		}
	}
	return changed
}

// DropdownTriggerOptions configures DropdownTrigger.
type DropdownTriggerOptions struct {
	ID      string
	Label   string
	Leading *icons.Icon // optional glyph before the label
	Swatch  ui.Color    // optional colour dot before the label
	Open    bool        // menu is showing: lit surface, chevron flips up
	// Borderless keeps the trigger transparent at rest and only tints on hover,
	// for triggers that sit inside a panel row instead of a form.
	Borderless bool
}

// DropdownTrigger is the button that opens a dropdown menu: optional icon or
// swatch, the current value fading out when long, and a chevron. Width is left
// to the caller (Width / FillWidth / Grow); the caller owns the menu and reads
// Clicked() to toggle it.
func DropdownTrigger(c *ui.Context, opts DropdownTriggerOptions) ui.Element {
	pal := theme.Ocean()
	if opts.ID != "" {
		c.Key(opts.ID)
	}
	open := opts.Open
	trigH := theme.HeightControl
	trigRad := theme.RadiusMD
	if inSettingsSection() {
		trigH = theme.HeightCompact
		trigRad = theme.RadiusSM
	}
	btn := ui.ButtonBase(c).
		Height(trigH).
		Padding(0, theme.Space10, 0, theme.Space12).
		AlignItems(ui.Center).
		Justify(ui.SpaceBetween).
		Gap(theme.Space8).
		Radius(trigRad).
		Cursor(ui.CursorPointer).
		Expanded(open).
		Label(opts.Label)
	if opts.Leading != nil {
		btn.Padding(0, theme.Space10)
	}
	hovered := btn.Hovered()
	pressed := btn.Pressed()
	var bg ui.Color
	if opts.Borderless {
		bg = ui.Transparent
		if pressed {
			bg = pal.Selected
		} else if hovered || open {
			bg = pal.Hover
		}
	} else {
		_, bg, _ = pal.SecondaryButtonColors(false, hovered || open, pressed)
	}
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		bd := ui.Transparent
		if opts.Borderless {
			bg = glassGhostBackground(g, hovered, pressed, open)
		} else {
			bg = glassControlBackground(g, hovered, pressed, open)
			bd = g.ControlBorder
		}
		applyGlassControlColors(btn.Radius(theme.RadiusPill), pal, c.Preferences(), bg, bd)
		glassControlFocus(btn, pal, bg)
	} else {
		AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	TactileCard(btn, hovered, pressed, open, false)
	lit := open || hovered || pressed
	btn.Children(func() {
		if opts.Leading != nil {
			ic := pal.DuoIconColors(pal.TextSecondary)
			if lit {
				ic = pal.DuoIconColors(pal.Text)
			}
			icons.Draw(c.Key("select-leading"), *opts.Leading, theme.IconRow, ic)
		}
		if opts.Swatch.A > 0 {
			ui.Box(c.Key("select-swatch")).Size(theme.IconInline, theme.IconInline).Radius(theme.RadiusPill).Background(opts.Swatch).Shrink(0)
		}
		FadeText(c.Key("select-label"), opts.Label).
			FontSize(theme.FontBody).
			FixedLineHeight(theme.LineBody).
			TextColor(pal.Text).
			Grow(1).
			MinWidth(0)
		glyph := icons.ChevronDown
		if open {
			glyph = icons.ChevronUp
		}
		ic := pal.DuoIconColors(pal.TextSecondary)
		if lit {
			ic = pal.DuoIconColors(pal.Text)
		}
		icons.DrawAnimated(c.Key("select-chevron"), glyph, theme.IconInline, ic, lit)
	})
	if opts.ID != "" {
		Probe(btn, opts.ID)
	}
	return btn
}

// SelectMenu renders the floating option menu below state.TriggerRect while state.Open is set,
// so custom triggers can reuse DropdownSelect's popover. It returns the picked index, or -1.
func SelectMenu(c *ui.Context, id string, options []SelectOption, state *DropdownSelectState, curVal string) int {
	contentW := compactSelectWidthScaled(c, options, "", MenuScale())
	return selectMenu(c, id, options, state, curVal, max(MenuPx(theme.SelectCompactMinWidth), contentW))
}

func selectMenu(c *ui.Context, id string, options []SelectOption, state *DropdownSelectState, curVal string, minW float32) int {
	pickedIdx := -1
	if !state.Open || state.TriggerRect.W <= 0 || state.TriggerRect.H <= 0 || len(options) == 0 {
		return pickedIdx
	}
	winW, _ := MenuViewport(c)
	popW := max(state.TriggerRect.W, minW, state.MenuWidth)
	popW = min(popW, max(winW-MenuPx(theme.Space16), MenuPx(160)))
	if state.MenuWidth <= 0 {
		popW = min(popW, MenuPx(theme.MenuMaxWidth))
	}

	capH := MenuPx(280)
	alignX := AlignX{Kind: AlignRight}
	if state.AlignLeft {
		alignX = AlignX{Kind: AlignLeft}
	}
	spec := PlaceBelow(state.TriggerRect)
	if state.PreferAbove {
		spec = PlaceAbove(state.TriggerRect)
	}
	gap := MenuPx(theme.MenuGap)
	estH := float32(len(options))*(menuItemHeight()+gap) + MenuPx(theme.MenuPadding)*2
	reserveH := float32(len(options))*MenuPx(30) + MenuPx(theme.Space12)
	if theme.GlassShellEnabled() {
		// The gap is only between rows; the floating menu adds a hairline on each edge.
		estH += theme.GlassBorderWidth*2 - gap
		reserveH = estH
	}
	spec = spec.
		WithAlignX(alignX).
		WithReserveHeight(min(reserveH, capH))

	menuID := ""
	if id != "" {
		menuID = id + "-menu"
	}
	hoverScope := menuID
	if hoverScope == "" {
		hoverScope = "select-menu"
	}

	FloatingMenuPanel(c, FloatingMenuPanelOptions{
		ID:           menuID,
		Spec:         spec,
		Width:        popW,
		EstHeight:    estH,
		MaxHeightCap: capH,
		Role:         ui.RoleMenu,
		OnClose: func() {
			if pickedIdx < 0 {
				state.Open = false
			}
		},
	}, func(panel ui.Element, layout FloatingMenuLayout) {
		ObserveMenuPointer(c, panel, &state.Cursor)
		panel.Children(func() {
			Scroll(c, &state.Scroll).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
				ui.Column(c).FillWidth().Gap(gap).Children(func() {
					for idx, opt := range options {
						i := idx
						o := opt
						rowID := o.ID
						if rowID == "" && id != "" {
							rowID = id + "-opt-" + o.Value
						}
						var customIcon func(c *ui.Context, size float32, colors theme.IconColors)
						if o.Swatch.A > 0 {
							swatch := o.Swatch
							customIcon = func(c *ui.Context, _ float32, _ theme.IconColors) {
								dot := MenuPx(theme.IconInline)
								ui.Box(c).Size(dot, dot).Radius(theme.RadiusPill).Background(swatch).Shrink(0)
							}
						}
						MenuRow(c, MenuItemSpec{
							ID:         rowID,
							Label:      o.Label,
							Hint:       o.Hint,
							CustomIcon: customIcon,
							Checked:    o.Value == curVal,
							HoverScope: hoverScope,
							OnClick: func() {
								pickedIdx = i
								state.Open = false
							},
						}, state.Cursor == i)
					}
				})
			})
		})
	})
	return pickedIdx
}

func compactSelectWidth(c *ui.Context, options []SelectOption, placeholder string) float32 {
	return compactSelectWidthScaled(c, options, placeholder, 1)
}

func compactSelectWidthScaled(c *ui.Context, options []SelectOption, placeholder string, scale float32) float32 {
	if scale <= 0 {
		scale = 1
	}
	var maxContentW float32
	measure := func(text string) float32 {
		if text == "" {
			return 0
		}
		w, _ := c.MeasureText(0, ui.Span{Text: text, Size: theme.FontBody * scale})
		return w
	}
	if w := measure(placeholder); w > maxContentW {
		maxContentW = w
	}
	for _, opt := range options {
		rowW := measure(opt.Label)
		if opt.Swatch.A > 0 {
			rowW += (theme.IconInline + theme.Space8) * scale
		}
		if opt.Hint != "" {
			hw, _ := c.MeasureText(0, ui.Span{Text: opt.Hint, Font: "monospace", Size: theme.FontMeta * scale})
			rowW += theme.Space8*scale + hw
		}
		if rowW > maxContentW {
			maxContentW = rowW
		}
	}
	// MenuSurface border (2) + MenuPadding*2 + MenuRow PaddingX*2 + Gap + IconMenuCheck + breathing room.
	menuChrome := 2 + (theme.MenuPadding*2+theme.Space10*2+theme.Space8+theme.IconMenuCheck+theme.Space24)*scale
	w := float32(math.Ceil(float64(maxContentW + menuChrome)))
	w = max(w, theme.SelectCompactMinWidth*scale)
	return min(w, theme.MenuMaxWidth*scale)
}
