package ui

import "math"

// ShortTextAdvances is scoped to a single pass, font, weight and size.
// Only use with the default macOS fonts for integer-ceiled widths. Core
// Text kerns digits and inserts extra spacing at digit/Han boundaries.
// Look up adjacent pairs as well as each initial glyph.
type ShortTextAdvances map[[2]rune]struct{ width, height float32 }

func (a ShortTextAdvances) Measure(text string, minText, maxText float32, shape func(string) (float32, float32)) (float32, float32, bool) {
	if len(text) > 48 || text == "" {
		return 0, 0, false
	}
	var w, h float32
	var prev rune
	for _, ch := range text {
		// A trailing space has no advance in MeasureText. Measure an
		// internal space together with the following glyph.
		if ch == ' ' {
			if prev == 0 || prev == ' ' {
				return 0, 0, false
			}
			prev = ch
			continue
		}
		key := [2]rune{prev, ch}
		v, ok := a[key]
		if !ok {
			if len(a) >= 512 || !(ch >= '0' && ch <= '9' || ch >= 0x4e00 && ch <= 0x9fff) {
				return 0, 0, false
			}
			if prev == 0 {
				v.width, v.height = shape(string(ch))
			} else if prev == ' ' {
				v.width, v.height = shape(string(key[:]))
			} else {
				lead := [2]rune{0, prev}
				g, ok := a[lead]
				if !ok {
					g.width, g.height = shape(string(prev))
					a[lead] = g
				}
				v.width, v.height = shape(string(key[:]))
				v.width -= g.width
			}
			a[key] = v
		}
		w += v.width
		h = max(h, v.height)
		prev = ch
	}
	if prev == ' ' {
		return 0, 0, false
	}
	// Use native measurement when accumulated float32 rounding could
	// change the integer ceiling, except where the min/max already clamps it.
	tolerance := float64(len(text)+2) * float64(math.Nextafter32(w+128, float32(math.Inf(1)))-(w+128))
	if w >= minText-.01 && w <= maxText+.01 && math.Abs(float64(w)-math.Round(float64(w))) <= tolerance {
		return 0, 0, false
	}
	return w, h, true
}
