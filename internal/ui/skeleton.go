package ui

import (
	"math"
	"time"

	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// skeletonPeriod is one full breathe cycle shared by every loading skeleton.
const skeletonPeriod = 1600 * time.Millisecond

// SkeletonPulse is the shared breathing opacity for a loading skeleton; apply
// it to the skeleton's outer container so every bar breathes in unison. It
// keeps frames coming while animating; Reduce Motion holds it still.
func SkeletonPulse(c *ui.Context) float32 {
	if c.Preferences().ReduceMotion {
		return 0.8
	}
	phase := float64(time.Now().UnixNano()%int64(skeletonPeriod)) / float64(skeletonPeriod)
	c.Invalidate()
	return float32(0.55 + 0.45*(0.5+0.5*math.Cos(2*math.Pi*phase)))
}

// SkeletonBar is one placeholder block in a loading skeleton. Callers size it
// (Size, WidthPercent + Height, FillWidth) and may round it further.
func SkeletonBar(c *ui.Context) ui.Element {
	return ui.Box(c).Radius(theme.RadiusXS).Background(theme.Ocean().Selected).Shrink(0)
}
