package office

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// MotionPoint stores a normalized slide coordinate. C has two control points
// followed by the endpoint. Lowercase commands are expanded for editing.
type MotionPoint struct {
	Command byte
	X, Y    float32
}

var motionParts = regexp.MustCompile(`[MLCZEmclze]|[+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`)

// FormatMotionPath always emits explicit commands and a leading zero for
// fractional coordinates. Office interprets ".2" without the decimal point.
func FormatMotionPath(points []MotionPoint) string {
	var buf strings.Builder
	for _, p := range points {
		if p.Command != 0 {
			buf.WriteByte(p.Command)
			buf.WriteByte(' ')
		}
		if p.Command != 'Z' {
			for _, v := range []float32{p.X, p.Y} {
				buf.WriteString(strconv.FormatFloat(float64(v), 'f', -1, 32))
				buf.WriteByte(' ')
			}
		}
	}
	buf.WriteByte('E')
	return buf.String()
}

func writablePath(path string) string {
	points := MotionPath(path)
	if len(points) < 2 {
		return ""
	}
	formatted := FormatMotionPath(points)
	if len(formatted) > 65536 {
		return ""
	}
	return formatted
}

func MotionPath(path string) []MotionPoint {
	if len(path) > 65536 {
		return nil
	}
	offsets := motionParts.FindAllStringIndex(path, 4097)
	if len(offsets) > 4096 || len(offsets) < 3 || !strings.EqualFold(path[offsets[0][0]:offsets[0][1]], "M") {
		return nil
	}
	var parts []string
	last := 0
	for _, p := range offsets {
		if strings.Trim(path[last:p[0]], " \r\n\t,") != "" {
			return nil
		}
		parts = append(parts, path[p[0]:p[1]])
		last = p[1]
	}
	if strings.TrimSpace(path[last:]) != "" {
		return nil
	}
	var out []MotionPoint
	var cur, start MotionPoint
	cmd := ""
	for len(parts) > 0 {
		if len(parts[0]) == 1 && strings.ContainsAny(parts[0], "MLCZEmclze") {
			cmd, parts = parts[0], parts[1:]
		}
		name := strings.ToUpper(cmd)
		switch name {
		case "":
			return nil
		case "E":
			if len(parts) > 0 {
				return nil
			}
			return out
		case "Z":
			cur = start
			cur.Command = 'Z'
			out = append(out, cur)
			cmd = ""
			continue
		}
		count := 2
		if name == "C" {
			count = 6
		}
		if len(parts) < count {
			return nil
		}
		for j := 0; j < count; j += 2 {
			x, e1 := strconv.ParseFloat(parts[j], 32)
			y, e2 := strconv.ParseFloat(parts[j+1], 32)
			if name != cmd {
				x += float64(cur.X)
				y += float64(cur.Y)
			}
			if e1 != nil || e2 != nil || math.Abs(x) > 100 || math.Abs(y) > 100 {
				return nil
			}
			p := MotionPoint{X: float32(x), Y: float32(y)}
			if j == 0 {
				p.Command = name[0]
			}
			out = append(out, p)
		}
		parts = parts[count:]
		cur = out[len(out)-1]
		if name == "M" {
			start = cur
			if cmd == "M" {
				cmd = "L"
			} else {
				cmd = "l"
			}
		}
	}
	return out
}
