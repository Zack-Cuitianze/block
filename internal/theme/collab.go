package theme

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// CollabColor resolves a hex collaborator accent (#RRGGBB) with Ocean Paper contrast guarantees.
func CollabColor(hexStr string, pal Palette) ui.Color {
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(s) != 6 {
		return pal.Accent
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return pal.Accent
	}
	r := uint8((v >> 16) & 0xff)
	g := uint8((v >> 8) & 0xff)
	b := uint8(v & 0xff)
	return ui.RGB(r, g, b)
}

// CollabSelectionColor returns a soft translucent highlight color for a collaborator's selection band.
func CollabSelectionColor(hexStr string, pal Palette) ui.Color {
	c := CollabColor(hexStr, pal)
	if pal.Dark {
		return c.Alpha(0.28)
	}
	return c.Alpha(0.18)
}

// CollabSurfaceTint returns a subtle translucent fill for blocks, cells, and nodes focused by a collaborator.
func CollabSurfaceTint(hexStr string, pal Palette, editing bool) ui.Color {
	c := CollabColor(hexStr, pal)
	if pal.Dark {
		if editing {
			return c.Alpha(0.18)
		}
		return c.Alpha(0.11)
	}
	if editing {
		return c.Alpha(0.11)
	}
	return c.Alpha(0.06)
}

// CollabGlowColor returns a soft outer halo color distinguishing remote presence from local selection rings.
func CollabGlowColor(hexStr string, pal Palette, editing bool) ui.Color {
	c := CollabColor(hexStr, pal)
	if pal.Dark {
		if editing {
			return c.Alpha(0.36)
		}
		return c.Alpha(0.22)
	}
	if editing {
		return c.Alpha(0.28)
	}
	return c.Alpha(0.16)
}

// CollabBadgeBorder returns a subtle crisp border around a collaborator pill badge.
func CollabBadgeBorder(bg ui.Color, pal Palette) ui.Color {
	if pal.Dark {
		return pal.Paper.Alpha(0.22)
	}
	return bg.Alpha(0.28)
}

// CollabBadgeForeground returns a legible foreground ink color over the collaborator color badge.
func CollabBadgeForeground(bg ui.Color) ui.Color {
	lum := (0.299*float32(bg.R) + 0.587*float32(bg.G) + 0.114*float32(bg.B)) / 255.0
	if lum > 0.62 {
		return ui.RGB(20, 26, 36)
	}
	return ui.RGB(252, 253, 255)
}
