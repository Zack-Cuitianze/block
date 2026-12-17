package ui

import (
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// CountBadgeOptions configures a CountBadge.
type CountBadgeOptions struct {
	// Color is the fill; the zero value uses the accent.
	Color ui.Color
	// Floating pins the badge to the top-right corner of its icon button.
	Floating bool
	// Rim separates a floating badge from the icon under it; transparent hides it.
	Rim ui.Color
}

// CountBadge renders the filled counter pill for unread, update and room counts,
// either inline at the end of a row or floating on an icon button. Neutral
// counters inside text rows use CountTag instead.
func CountBadge(c *ui.Context, label string, opts CountBadgeOptions) ui.Element {
	pal := theme.Ocean()
	bg := opts.Color
	if bg.A <= 0 {
		bg = pal.Accent
	}
	badge := ui.Box(c).Height(theme.CountBadgeSize).MinWidth(theme.CountBadgeSize).PaddingX(theme.Space4).
		Shrink(0).Center().Radius(theme.RadiusPill).Background(bg).IgnoreInput(true)
	if opts.Floating {
		badge.Absolute().Top(-theme.Space2).Right(-theme.Space2)
		if opts.Rim.A > 0 {
			badge.Border(theme.GlassBadgeRingWidth, opts.Rim)
		}
	}
	badge.Children(func() {
		ui.Text(c, label).FontSize(theme.FontMicro).LineHeight(1).
			FontWeight(theme.WeightControl).TextColor(pal.AccentText).SingleLine().Shrink(0)
	})
	return badge
}
