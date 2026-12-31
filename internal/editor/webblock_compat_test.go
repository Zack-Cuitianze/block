package editor

import (
	"math"
	"strconv"

	"block/internal/model"
)

// webProbeID is the older name for one part's probe; the card renderer moved
// to webBlockProbeID when the file was split.
func webProbeID(id model.BlockID, part string) string { return webBlockProbeID(id, part) }

// withWebHeight writes a height as a rounded fence attribute.
func withWebHeight(lang string, h float32) string {
	rounded := int(math.Round(float64(h)/10)) * 10
	return withWebAttr(lang, "height", strconv.Itoa(rounded))
}
