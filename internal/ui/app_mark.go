package ui

import (
	"strings"
	"sync"
	"unicode/utf8"

	"block/assets"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

var (
	catMarkOnce sync.Once
	catMarkImg  [2]ui.ImageSource // [light, dark]
)

func loadCatMark(dark bool) ui.ImageSource {
	catMarkOnce.Do(func() {
		for i, name := range []string{"app-icon/cat-mark.png", "app-icon/cat-mark-dark.png"} {
			if data, err := assets.Read(name); err == nil && len(data) > 0 {
				if img, decErr := ui.DecodeImage(data); decErr == nil {
					catMarkImg[i] = img
				}
			}
		}
	})
	if dark {
		return catMarkImg[1]
	}
	return catMarkImg[0]
}

// AppMarkOptions configures the titlebar brand button.
type AppMarkOptions struct {
	Label       string
	Tooltip     string
	TooltipSpec *TooltipSpec
	Active      bool // brand menu is open
	UpdateDot   bool // an application update is waiting
}

// AppMarkImage draws the background-free cat mark at size×size, adapting to light/dark themes.
func AppMarkImage(c *ui.Context, size float32) {
	if img := loadCatMark(theme.Ocean().Dark); img != nil {
		ui.Image(c, img).Size(size, size).Shrink(0)
	}
}

// AppMarkButtonWidth is the reserved width of the "cooool.top" titlebar brand button
// when computing available titlebar width before its first layout pass.
const AppMarkButtonWidth float32 = 72

// AppMarkButton renders the "cooool.top" titlebar brand button; clicking it opens
// the brand menu (version, updates, website, plugin store, about).
func AppMarkButton(c *ui.Context, o AppMarkOptions) ui.Element {
	pal := theme.Ocean()
	const id = "app-brand-mark"
	c.Key(id)
	a11yLabel := strings.TrimSpace(o.Label)
	if a11yLabel == "" {
		a11yLabel = "cooool.top"
	}
	btn := ui.ButtonBase(c).Height(theme.ChromeBoxSize).PaddingX(theme.Space4).Shrink(0).Center().
		Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(a11yLabel)
	if !o.Active {
		if o.TooltipSpec != nil {
			RichTooltip(c, btn, *o.TooltipSpec)
		} else {
			Tooltip(c, btn, o.Tooltip)
		}
	}
	hovered, pressed := btn.Hovered(), btn.Pressed()
	bg, border := ui.Transparent, ui.Transparent
	switch {
	case o.Active:
		bg = pal.Selected
		border = pal.SelectedBorder
	case pressed || hovered:
		bg = pal.ShellChrome().Hover
	}
	glassMode := theme.GlassShellEnabled()
	var g theme.GlassColors
	if glassMode {
		g = pal.Glass(false)
		prefs := c.Preferences()
		width := theme.GlassBorderWidth
		if theme.GlassUsesOpaqueSurface(prefs) {
			width = theme.GlassAccessibleBorderWidth
		}
		// Keep the auto-sized wordmark stable when the active rim appears.
		btn.Border(width, ui.Transparent)
		bg = glassGhostBackground(g, hovered, pressed, o.Active)
		if o.Active {
			border = g.ListSelectedBorder
		}
		applyGlassControlColors(btn.Radius(theme.RadiusPill), pal, prefs, bg, border)
		glassControlFocus(btn, pal, bg)
	} else {
		// Reserve the border so opening the menu does not shift the wordmark.
		AnimateSurfaceColors(btn, bg, border, true)
	}
	TactileButton(btn, hovered, pressed, false)
	fg := pal.Text.Alpha(0.55)
	if glassMode {
		fg = pal.TextSecondary
	}
	if o.Active || hovered || pressed {
		fg = pal.Text
	}
	btn.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, "cooool").FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightTitle).TextColor(fg).SingleLine()
			ui.Text(c, ".top").FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightRegular).TextColor(fg).SingleLine()
		})
	})
	if o.UpdateDot {
		dot, size := pal.UpdaterColors().BadgeDot, theme.UpdaterBadgeDotSize
		// DrawOver replaces the smoke probe's, so record its bounds here too.
		btn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			RecordBounds(id, r)
			rect := ui.Rect{X: r.X + r.W - size - 2, Y: r.Y + 2, W: size, H: size}
			if glassMode {
				ground := g.CapsuleBG.Over(g.ShellBG)
				if theme.GlassUsesOpaqueSurface(pt.Preferences()) {
					ground = pal.Menu
				}
				paintBadgeRing(pt, rect, bg.Over(ground))
			}
			pt.Fill(rect, dot, size/2)
		})
	} else {
		Probe(btn, id)
	}
	return btn
}

func paintBadgeRing(p *ui.Painter, badge ui.Rect, background ui.Color) {
	ring := theme.GlassBadgeRingWidth
	outer := ui.Rect{X: badge.X - ring, Y: badge.Y - ring, W: badge.W + 2*ring, H: badge.H + 2*ring}
	p.Fill(outer, background, outer.H/2)
}

// MonogramBadge renders an 18x18 rounded semantic badge showing the first rune of title
// (used for notebook identity in the titlebar breadcrumb and sidebar footer switcher).
func MonogramBadge(c *ui.Context, title string) ui.Element {
	pal := theme.Ocean()
	chrome := pal.ShellChrome()
	glyph := "B"
	trimmed := strings.TrimSpace(title)
	if trimmed != "" {
		r, _ := utf8.DecodeRuneInString(trimmed)
		if r != utf8.RuneError {
			glyph = strings.ToUpper(string(r))
		}
	}
	badge := ui.Box(c).Size(18, 18).Shrink(0).Radius(theme.RadiusBadge).Center().Background(pal.IconFill)
	badge.Children(func() {
		ui.Text(c, glyph).FontSize(theme.FontMicro).FixedLineHeight(theme.LineMeta).FontWeight(theme.WeightTitle).
			TextColor(chrome.BadgeFG).SingleLine()
	})
	return badge
}
