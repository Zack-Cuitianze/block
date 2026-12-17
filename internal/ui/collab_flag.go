package ui

import (
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// CollabFlagSpans renders a presence flag as the name plus a lighter activity span.
func CollabFlagSpans(name, activity string, ink ui.Color) []ui.Span {
	spans := []ui.Span{{Text: name, Size: theme.FontSmall, Weight: theme.WeightControl, Color: ink}}
	if activity != "" {
		spans = append(spans, ui.Span{Text: "  " + activity, Size: theme.FontSmall, Color: ink.Alpha(0.78)})
	}
	return spans
}
