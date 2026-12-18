package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type sceneLayerFile struct {
	Kind       string    `json:"kind"`
	Part       string    `json:"part"`
	Light      string    `json:"light"`
	Dark       string    `json:"dark"`
	X          float32   `json:"x"`
	Y          float32   `json:"y"`
	Radius     float32   `json:"radius"`
	Stroke     float32   `json:"stroke"`
	Path       string    `json:"path"`
	Points     []float32 `json:"points"`
	To         []float32 `json:"to"`
	Period     float64   `json:"period"`
	Delay      float64   `json:"delay"`
	Opacity    *float32  `json:"opacity"`
	EndOpacity *float32  `json:"end_opacity"`
	Stretch    bool      `json:"stretch"`
	CalmOnly   bool      `json:"calm_only"`
	CalmMotion bool      `json:"calm_motion"`
}

func (v sceneLayerFile) compile() (theme.SceneLayer, error) {
	l := theme.SceneLayer{Kind: v.Kind, Part: v.Part, X: v.X, Y: v.Y, Radius: v.Radius, Stroke: v.Stroke, Path: v.Path, Points: v.Points, To: v.To, Period: v.Period, Delay: v.Delay, Opacity: 1, Stretch: v.Stretch, CalmOnly: v.CalmOnly, CalmMotion: v.CalmMotion}
	if v.Opacity != nil {
		l.Opacity = *v.Opacity
	}
	l.EndOpacity = l.Opacity
	if v.EndOpacity != nil {
		l.EndOpacity = *v.EndOpacity
	}
	if l.Part != "" && l.Part != "orb" && l.Part != "mascot" {
		return l, errors.New("invalid part")
	}
	if l.Opacity < 0 || l.Opacity > 1 || l.EndOpacity < 0 || l.EndOpacity > 1 || l.X < 0 || l.X > 1 || l.Y < 0 || l.Y > 1 || l.Stroke < 0 || l.Stroke > 16 || l.Radius < 0 || l.Radius > 128 {
		return l, errors.New("invalid layer bounds")
	}
	if l.Delay < 0 || l.Delay > 600 || l.Period > 600 || (l.Period != 0 && l.Period < 1) || l.Period == 0 && (len(l.To) > 0 || v.EndOpacity != nil) {
		return l, errors.New("animation requires a period of 1–600 seconds")
	}
	if v.Light == "" && v.Dark == "" {
		return l, errors.New("missing layer color")
	}
	for _, c := range []struct {
		s   string
		dst *ui.Color
	}{{v.Light, &l.Light}, {v.Dark, &l.Dark}} {
		if c.s != "" {
			col, err := theme.ParseHexColor(c.s)
			if err != nil {
				return l, err
			}
			*c.dst = col
		}
	}
	count := 0
	switch l.Kind {
	case "wash":
	case "glow", "disc":
		if l.Radius <= 0 {
			return l, errors.New("missing radius")
		}
	case "", "path":
		if !strings.HasPrefix(l.Path, "M") || len(l.Path) < 2 || len(l.Path) > 64 {
			return l, errors.New("expected a path starting with M, up to 64 commands")
		}
		for _, c := range l.Path {
			switch c {
			case 'M', 'L':
				count += 2
			case 'Q':
				count += 4
			case 'C':
				count += 6
			case 'Z':
			default:
				return l, errors.New("unsupported path command")
			}
		}
	default:
		return l, errors.New("unknown layer kind")
	}
	if len(l.Points) != count || len(l.To) != 0 && len(l.To) != count {
		return l, errors.New("path and coordinate counts differ")
	}
	for _, coords := range [][]float32{l.Points, l.To} {
		for _, v := range coords {
			if v < -512 || v > 512 {
				return l, errors.New("coordinate out of range")
			}
		}
	}
	return l, nil
}

func readScene(root *os.Root, skin, name string) ([]theme.SceneLayer, error) {
	if !contribIDRe.MatchString(name) || strings.ContainsAny(name, "/\\:") {
		return nil, errors.New("invalid scene name")
	}
	file := path.Join(path.Dir(skin), name+".scene.json")
	raw, err := readPluginFile(root, file, 128<<10)
	// Version 1 packs could reference a named scene without including its tracks.
	if errors.Is(err, os.ErrNotExist) {
		if fallback, fallbackErr := bundledScenes.ReadFile("scenes/" + name + ".scene.json"); fallbackErr == nil {
			raw, err = fallback, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if err := checkNoDuplicateJSONKeys(raw); err != nil {
		return nil, err
	}
	var scene struct {
		Version int              `json:"schema_version"`
		Layers  []sceneLayerFile `json:"layers"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&scene); err != nil {
		return nil, err
	}
	if scene.Version != 1 || len(scene.Layers) < 1 || len(scene.Layers) > 64 {
		return nil, errors.New("expected scene schema_version 1 and 1–64 layers")
	}
	layers := make([]theme.SceneLayer, len(scene.Layers))
	for i, v := range scene.Layers {
		layers[i], err = v.compile()
		if err != nil {
			return nil, fmt.Errorf("%s layer %d: %w", file, i+1, err)
		}
	}
	return layers, nil
}
