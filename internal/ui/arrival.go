package ui

import "time"

// ContentArrival is shared by the startup shell and the desktop painter.
// Opacity only: bounds, text rasterization and hit targets never move.
const ContentArrival = 180 * time.Millisecond

func ArrivalOpacity(elapsed time.Duration) float32 {
	t := min(max(float32(elapsed)/float32(ContentArrival), 0), 1)
	return t * t * (3 - 2*t)
}
