// Package blockview defines the inert representation shared by native and web
// editors. Views are disposable. Only the original Markdown is ever edited.
package blockview

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/url"
	"regexp"
	"strings"

	"block/internal/media"
)

const MaxCode = 128 << 10

// Fence is inserted by the editor in one undoable step. No plugin command
// runs or receives note content when the user chooses this menu item.
type Fence struct {
	Language string
	Code     string
}

// Renderer is supplied by the local plugin supervisor or by a guest connection.
type Renderer struct {
	ID          string
	NativeTitle string // nonempty only for host-built, synchronous block types
	Render      func(context.Context, string) *View
}

type View struct {
	Title string `json:"title,omitempty"`
	Image []byte `json:"image,omitempty"`
	Mime  string `json:"mime,omitempty"`
	SVG   string `json:"svg,omitempty"`
	Rows  []Row  `json:"rows,omitempty"`
	Nodes []Node `json:"nodes,omitempty"`
	File  []byte `json:"file,omitempty"`
}

type Row struct {
	Label string `json:"label"`
	Value string `json:"value,omitempty"`
	// A positive line binds the control to exactly one line of the fence body.
	Line int  `json:"line,omitempty"`
	Task bool `json:"task,omitempty"`
	// A local native field can edit only the value after this byte offset.
	// Scripts and remote peers cannot request a writable input.
	ValueStart int `json:"-"`
}

type Node struct {
	Line  int        `json:"line"`
	Depth int        `json:"depth"`
	Label string     `json:"label"`
	Task  *bool      `json:"task,omitempty"`
	Rect  [4]float32 `json:"rect"` // normalized left, top, width and height
}

type Decoration struct {
	Kind        string            `json:"kind"`
	Signature   string            `json:"signature"`
	Legacy      string            `json:"legacy,omitempty"`
	Callout     string            `json:"callout"`
	ByKind      map[string]string `json:"byKind,omitempty"`
	Placeholder string            `json:"placeholder,omitempty"`
}

type Catalog struct {
	LightAccent string            `json:"lightAccent,omitempty"`
	DarkAccent  string            `json:"darkAccent,omitempty"`
	Zoom        float32           `json:"zoom,omitempty"`
	Languages   map[string]string `json:"languages"`
	Layouts     map[string]string `json:"layouts,omitempty"`
	Decorations []Decoration      `json:"decorations,omitempty"`
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func CodeKey(language, code string) string {
	return digest("code\x00" + language + "\x00" + strings.ReplaceAll(code, "\r\n", "\n"))
}
func AssetKey(src string) string {
	src = strings.TrimSpace(src)
	if decoded, err := url.PathUnescape(src); err == nil {
		src = decoded
	}
	return digest("asset\x00" + src)
}

var TaskPattern = regexp.MustCompile(`^(\s*(?:(?:[-*+]|[0-9]+[.)]|#{1,6})\s+)?\[)([xX ])\](?:\s|$)`)

// PluginView is also applied to views received by a native guest. No paths,
// event handlers, markup other than static SVG, or custom commands cross over.
func PluginView(raw []byte, code string) *View {
	if len(raw) == 0 || len(raw) > 2<<20 {
		return nil
	}
	var v View
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return ValidatePluginView(&v, code)
}

// ValidatePluginView applies the same restrictions to views unpacked by
// the browser worker and to views received as a single JSON message.
func ValidatePluginView(v *View, code string) *View {
	if v == nil || len(v.Title) > 512 || len(v.Rows) > 256 {
		return nil
	}
	v.File = nil
	v.Nodes = nil
	v.Mime = ""
	if v.SVG != "" {
		if len(v.Image) != 0 || !StaticSVG(v.SVG) {
			return nil
		}
	} else if len(v.Image) > 0 {
		cfg, format, err := media.ImageConfig(v.Image)
		if err != nil || format != "png" || cfg.Width*cfg.Height > 8<<20 {
			return nil
		}
		v.Mime = "image/png"
	} else if len(v.Rows) == 0 {
		return nil
	}
	lines := strings.Split(code, "\n")
	for _, row := range v.Rows {
		if len(row.Label)+len(row.Value) > 4096 || row.Line < 0 || row.Line > len(lines) {
			return nil
		}
		if row.Task && (row.Line == 0 || !TaskPattern.MatchString(lines[row.Line-1])) {
			return nil
		}
	}
	return v
}

// Limit SVG to portable static shapes and text. Never interpret HTML, styles,
// external resources or embedded scripts from a note or plugin.
func StaticSVG(svg string) bool {
	if len(svg) > 1<<20 {
		return false
	}
	d := xml.NewDecoder(strings.NewReader(svg))
	depth, count := 0, 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			return count > 0 && depth == 0
		}
		if err != nil {
			return false
		}
		switch v := t.(type) {
		case xml.StartElement:
			if depth == 0 && (count != 0 || v.Name.Local != "svg") || v.Name.Space != "" && v.Name.Space != "http://www.w3.org/2000/svg" {
				return false
			}
			depth++
			count++
			if depth > 32 || count > 8192 {
				return false
			}
			switch v.Name.Local {
			case "svg", "g", "circle", "ellipse", "rect", "path", "line", "polyline", "polygon", "text", "tspan", "title", "desc":
			default:
				return false
			}
			for _, a := range v.Attr {
				if a.Name.Space != "" {
					return false
				}
				switch a.Name.Local {
				case "xmlns", "width", "height", "viewBox", "preserveAspectRatio", "x", "y", "dx", "dy", "x1", "x2", "y1", "y2", "cx", "cy", "r", "rx", "ry", "d", "points", "transform", "fill", "fill-rule", "fill-opacity", "stroke", "stroke-width", "stroke-opacity", "stroke-linejoin", "stroke-linecap", "stroke-dasharray", "opacity", "font-family", "font-size", "font-weight", "text-anchor", "dominant-baseline", "role", "aria-label":
				default:
					return false
				}
				if (a.Name.Local == "fill" || a.Name.Local == "stroke") && !paint.MatchString(a.Value) {
					return false
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(v)) != "" {
				return false
			}
		case xml.Comment:
		case xml.ProcInst:
			if v.Target != "xml" || count != 0 {
				return false
			}
		default:
			return false
		}
	}
}

var paint = regexp.MustCompile(`^(?:#[A-Fa-f0-9]{3,8}|[a-zA-Z]+|rgba?\([0-9.,% ]+\))$`)
