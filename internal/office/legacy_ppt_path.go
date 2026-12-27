package office

import (
	"fmt"
	"strings"
)

type pptPoint struct{ x, y int64 }

// Keep geometry coordinates local. OfficeArt vertices may extend beyond the
// shape, so neither clamp them to its anchor nor scale them to page units.
func (s *pptShape) customPaths() string {
	if s.badSegments {
		return ""
	}
	if len(s.vertices) == 0 {
		// msosptHomePlate has an adjustable shoulder. Its adjustment uses
		// a 21600-unit coordinate instead of DrawingML's aspect ratio.
		if x, ok := s.props[0x147]; ok && s.kind == 15 && x <= 21600 {
			return fmt.Sprintf(`<a:path w="21600" h="21600"><a:moveTo><a:pt x="0" y="0"/></a:moveTo><a:lnTo><a:pt x="%d" y="0"/></a:lnTo><a:lnTo><a:pt x="21600" y="10800"/></a:lnTo><a:lnTo><a:pt x="%d" y="21600"/></a:lnTo><a:lnTo><a:pt x="0" y="21600"/></a:lnTo><a:close/></a:path>`, x, x)
		}
		return ""
	}
	limit := func(key uint16) int64 {
		if v, ok := s.props[key]; ok {
			return int64(int32(v))
		}
		return 21600
	}
	left, top := int64(int32(s.props[0x140])), int64(int32(s.props[0x141]))
	width, height := limit(0x142)-left, limit(0x143)-top
	if width <= 0 || height <= 0 {
		return ""
	}
	points := make([]pptPoint, len(s.vertices)/s.stride)
	for i := range points {
		v := s.vertices[i*s.stride:]
		var x, y int64
		if s.stride == 4 {
			x, y = int64(int16(legacyLE.Uint16(v))), int64(int16(legacyLE.Uint16(v[2:])))
		} else {
			a, b := legacyLE.Uint32(v), legacyLE.Uint32(v[4:])
			if a>>7 == 0x80000000>>7 || b>>7 == 0x80000000>>7 {
				return "" // Guide references are not literal coordinates.
			}
			x, y = int64(int32(a)), int64(int32(b))
		}
		points[i] = pptPoint{x - left, y - top}
	}
	var paths, commands strings.Builder
	var current, first pptPoint
	var noFill, noLine bool
	flush := func() {
		if commands.Len() == 0 {
			return
		}
		fmt.Fprintf(&paths, `<a:path w="%d" h="%d"`, width, height)
		if noFill {
			paths.WriteString(` fill="none"`)
		}
		if noLine {
			paths.WriteString(` stroke="0"`)
		}
		paths.WriteString(">")
		paths.WriteString(commands.String())
		paths.WriteString("</a:path>")
		commands.Reset()
		noFill, noLine = false, false
	}
	emit := func(tag string, pts ...pptPoint) {
		fmt.Fprintf(&commands, "<a:%s>", tag)
		for _, p := range pts {
			fmt.Fprintf(&commands, `<a:pt x="%d" y="%d"/>`, p.x, p.y)
			current = p
		}
		fmt.Fprintf(&commands, "</a:%s>", tag)
	}
	// Consume only the vertices the segment actually owns. A bad segment
	// must never shift the rest of the path or leave half a curve behind.
	draw := func(kind, count int) bool {
		switch kind {
		case 0, 1:
			step := 1 + 2*kind
			if commands.Len() == 0 || count > len(points)/step {
				return false
			}
			for range count {
				if step == 1 {
					emit("lnTo", points[0])
				} else {
					emit("cubicBezTo", points[:3]...)
				}
				points = points[step:]
			}
		case 2:
			if len(points) == 0 {
				return false
			}
			first, points = points[0], points[1:]
			emit("moveTo", first)
		case 3:
			if commands.Len() == 0 {
				return false
			}
			commands.WriteString("<a:close/>")
			current = first
		case 4:
			flush()
		case 5:
			escape, n := count>>8, count&255
			switch {
			case escape == 9: // Elevate quadratic segments to cubics.
				if commands.Len() == 0 || n%2 != 0 || n > len(points) {
					return false
				}
				for range n / 2 {
					control, end := points[0], points[1]
					third := func(p pptPoint) pptPoint {
						return pptPoint{(p.x + 2*control.x) / 3, (p.y + 2*control.y) / 3}
					}
					emit("cubicBezTo", third(current), third(end), end)
					points = points[2:]
				}
			case escape == 10:
				noFill = true
			case escape == 11:
				noLine = true
			case escape >= 12 && escape <= 20:
				// Editing handles for the next vertex consume no points.
			default:
				return false
			}
		default:
			return false
		}
		return true
	}
	if len(s.segments) == 0 {
		kind, ok := s.props[0x144]
		if !ok {
			kind = 1 // msoshapeLinesClosed
		}
		if kind > 3 || !draw(2, 0) || len(points) == 0 {
			return ""
		}
		if kind < 2 {
			draw(0, len(points))
		} else {
			draw(1, len(points)/3)
		}
		if kind&1 != 0 {
			draw(3, 1)
		}
	} else {
		for i := 0; i < len(s.segments); i += 2 {
			cmd := int(legacyLE.Uint16(s.segments[i:]))
			if !draw(cmd>>13, cmd&0x1fff) {
				return ""
			}
		}
	}
	if len(points) != 0 {
		return ""
	}
	flush()
	return paths.String()
}
