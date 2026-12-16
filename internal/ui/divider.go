package ui

import (
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// Divider is a full-width 1px hairline between stacked blocks (panel header
// and body, card sections). Menus use MenuDivider instead.
func Divider(c *ui.Context) ui.Element {
	return ui.Box(c).FillWidth().Height(1).Shrink(0).Background(theme.Ocean().Hairline)
}

// VDivider is a 1px vertical hairline between inline items in a toolbar or
// meta row; height is the visible line length.
func VDivider(c *ui.Context, height float32) ui.Element {
	return ui.Box(c).Size(1, height).Shrink(0).Background(theme.Ocean().Hairline)
}
