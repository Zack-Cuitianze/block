package pluginui

import (
	"fmt"
	"html"
	"slices"
	"strings"
	"sync"

	"block/internal/icons"
	"block/internal/plugins"
	"block/internal/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var (
	specSVGMu     sync.RWMutex
	specSVGCache  = make(map[string]*ui.SVG)
	menuIconMu    sync.RWMutex
	menuIconCache = make(map[string]ui.MenuIcon)
)

const (
	maxSpecSVGCacheEntries  = 512
	maxMenuIconCacheEntries = 256
)

// DrawDuoSpec renders an Ocean Paper Scheme A two-tone icon from a declarative DuoIconSpec
// by assembling cached viewBox="0 0 24 24" SVG layers for fill, stroke, and accent paths.
func DrawDuoSpec(c *ui.Context, spec plugins.DuoIconSpec, size float32, colors theme.IconColors) {
	if size <= 0 {
		return
	}
	root := ui.Box(c).Size(size, size).Shrink(0)
	drawDuoLayers(root, spec, colors.Fill, colors.Line, colors.Accent)
}

// DrawDuoSpecAnimated renders a plugin DuoIconSpec whose geometry stays fixed while
// its fill and accent layers transition smoothly on hover/active.
func DrawDuoSpecAnimated(c *ui.Context, spec plugins.DuoIconSpec, size float32, colors theme.IconColors, active bool) {
	if size <= 0 {
		return
	}
	root := ui.Box(c).Size(size, size).Shrink(0)
	fillTarget, lineTarget, accTarget := colors.Fill, colors.Line, colors.Accent
	fillAnim, lineAnim, accAnim := icons.IconFadeOut, icons.IconFadeOut, icons.IconFadeOut
	if active && colors.Lit {
		fillTarget = colors.LitFill
		accTarget = colors.LitAccent
		fillAnim = icons.IconLitFill
		accAnim = icons.IconLitAccent
	}
	var fillCol, lineCol, accCol ui.Color
	if len(spec.FillPaths) > 0 {
		fillCol = root.AnimateColor("pIcoFill", fillTarget, fillAnim)
	}
	if len(spec.StrokePaths) > 0 {
		lineCol = root.AnimateColor("pIcoLine", lineTarget, lineAnim)
	}
	if len(spec.AccentPaths) > 0 || len(spec.AccentFillPaths) > 0 {
		accCol = root.AnimateColor("pIcoAcc", accTarget, accAnim)
	}
	drawDuoLayers(root, spec, fillCol, lineCol, accCol)
}

// A mounted icon keeps just its four current layers. A hover or palette
// change can repaint them without reassembling SVG from the path strings.
type duoLayer struct {
	paths []string
	svg   *ui.SVG
	color ui.Color
}

type duoPaint struct {
	layers [4]duoLayer
	draw   func(*ui.Painter, ui.Rect)
}

func (l *duoLayer) set(kind string, paths []string, c ui.Color) {
	if len(paths) == 0 {
		*l = duoLayer{}
		return
	}
	l.color = c
	if c.A != 0 && !slices.Equal(paths, l.paths) {
		l.paths = slices.Clone(paths)
		l.svg = cachedLayerSVG(kind, paths)
	}
}

func (v *duoPaint) paint(p *ui.Painter, r ui.Rect) {
	for i := range v.layers {
		l := &v.layers[i]
		if l.svg != nil && l.color.A > 0 {
			p.Icon(l.svg, r, l.color)
		}
	}
}

func drawDuoLayers(root ui.Element, spec plugins.DuoIconSpec, fill, line, accent ui.Color) {
	v := ui.Local(root, "duoPaint", func() duoPaint { return duoPaint{} })
	if v == nil {
		return
	}
	v.layers[0].set("fill", spec.FillPaths, fill)
	v.layers[1].set("stroke", spec.StrokePaths, line)
	v.layers[2].set("accent", spec.AccentPaths, accent)
	v.layers[3].set("fill", spec.AccentFillPaths, accent)
	if v.draw == nil {
		v.draw = v.paint
	}
	root.Draw(v.draw)
}

// DrawTitlebarIcon resolves the same host-owned slot in the toolbar and drawer.
func DrawTitlebarIcon(c *ui.Context, b plugins.ResolvedTitlebarButton, size float32, colors theme.IconColors, active bool) {
	if custom := theme.SkinIcon(b.SlotID); custom != nil {
		icons.DrawProductIcon(c, custom, size, colors, active)
		return
	}
	DrawDuoSpecAnimated(c, b.Icon, size, colors, active)
}

// DrawFileIcon renders a resolved custom file icon (either a host built-in ref
// or an inline DuoIconSpec) at the given size and colors.
func DrawFileIcon(c *ui.Context, ref string, spec plugins.DuoIconSpec, size float32, colors theme.IconColors) {
	if ref != "" {
		icons.DrawFileRef(c, icons.Icon(ref), size, colors, false, false)
		return
	}
	DrawDuoSpec(c, spec, size, colors)
}

// DrawFileIconAnimated renders a resolved custom file icon with staggered color lighting.
func DrawFileIconAnimated(c *ui.Context, ref string, spec plugins.DuoIconSpec, size float32, colors theme.IconColors, active bool) {
	if ref != "" {
		icons.DrawFileRef(c, icons.Icon(ref), size, colors, true, active)
		return
	}
	DrawDuoSpecAnimated(c, spec, size, colors, active)
}

// DrawUIIcon renders a plugin UI icon: a host built-in glyph by name, or an inline vector.
func DrawUIIcon(c *ui.Context, ic plugins.UIIcon, size float32, colors theme.IconColors) {
	if ic.Chip != "" || ic.Dot {
		ui.Box(c).Size(size, size).Shrink(0).Center().Children(func() {
			if ic.Dot {
				drawChipDot(c)
			}
		})
		return
	}
	if ic.Name != "" {
		icons.Draw(c, icons.Icon(ic.Name), size, colors)
		return
	}
	DrawDuoSpec(c, ic.Spec(), size, colors)
}

// DrawUIIconAnimated renders a plugin UI icon with staggered color lighting on hover/active.
func DrawUIIconAnimated(c *ui.Context, ic plugins.UIIcon, size float32, colors theme.IconColors, active bool) {
	if ic.Chip != "" || ic.Dot {
		ui.Box(c).Size(size, size).Shrink(0).Center().Children(func() {
			if ic.Dot {
				drawChipDot(c)
			}
		})
		return
	}
	if ic.Name != "" {
		icons.DrawAnimated(c, icons.Icon(ic.Name), size, colors, active)
		return
	}
	DrawDuoSpecAnimated(c, ic.Spec(), size, colors, active)
}

func drawChipDot(c *ui.Context) {
	ui.Box(c).Size(theme.Space8-1, theme.Space8-1).Shrink(0).Radius(theme.RadiusPill).Background(theme.Ocean().AnnotSendDot)
}

// DrawUIChip renders a text chip such as the titlebar "Send all" segment.
func DrawUIChip(c *ui.Context, ic plugins.UIIcon) ui.Element {
	pal := theme.Ocean()
	chip := ui.Row(c).Height(theme.IconButtonBox).PaddingX(theme.Space8).Gap(theme.Space6).Shrink(0).
		Radius(theme.RadiusSM).AlignItems(ui.Center)
	fg := pal.Text
	if ic.Dot {
		chip.Background(pal.Selected)
		fg = pal.AnnotSendFG
	}
	chip.Children(func() {
		if ic.Dot {
			drawChipDot(c)
		}
		if ic.Chip != "" {
			ui.Text(c, ic.Chip).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
		}
	})
	return chip
}

// BuildMenuIcon builds and caches a native colored ui.MenuIcon from a plugin DuoIconSpec.
func BuildMenuIcon(spec plugins.DuoIconSpec, colors theme.IconColors) ui.MenuIcon {
	raw := assembleColoredSVG(spec, colors)
	if raw == "" {
		return nil
	}
	menuIconMu.RLock()
	cached, ok := menuIconCache[raw]
	menuIconMu.RUnlock()
	if ok {
		return cached
	}
	parsed, err := ui.ParseSVG([]byte(raw))
	var out ui.MenuIcon
	if err == nil && parsed != nil {
		if ic, icErr := mygo.NewMenuIconSVG(parsed, false); icErr == nil && ic != nil {
			out = ic
		}
	}
	menuIconMu.Lock()
	if len(menuIconCache) >= maxMenuIconCacheEntries {
		clear(menuIconCache)
	}
	menuIconCache[raw] = out
	menuIconMu.Unlock()
	return out
}

func svgRGBA(c ui.Color) (hex string, opacity string) {
	s := c.SRGB()
	hex = fmt.Sprintf("#%02x%02x%02x", s.R, s.G, s.B)
	if s.A >= 255 {
		return hex, "1"
	}
	return hex, fmt.Sprintf("%.3f", float64(s.A)/255.0)
}

func assembleColoredSVG(spec plugins.DuoIconSpec, colors theme.IconColors) string {
	var b strings.Builder
	hasPath := false
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">`)
	writeGroup := func(fill bool, paths []string, col ui.Color) {
		if col.A == 0 || len(paths) == 0 {
			return
		}
		hex, op := svgRGBA(col)
		if fill {
			b.WriteString(`<g fill="`)
			b.WriteString(hex)
			b.WriteString(`" fill-opacity="`)
			b.WriteString(op)
			b.WriteString(`" fill-rule="evenodd" stroke="none">`)
		} else {
			b.WriteString(`<g fill="none" stroke="`)
			b.WriteString(hex)
			b.WriteString(`" stroke-opacity="`)
			b.WriteString(op)
			b.WriteString(`" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">`)
		}
		for _, p := range paths {
			trimmed := strings.TrimSpace(p)
			if trimmed == "" {
				continue
			}
			hasPath = true
			b.WriteString(`<path d="`)
			b.WriteString(html.EscapeString(trimmed))
			b.WriteString(`"/>`)
		}
		b.WriteString(`</g>`)
	}
	writeGroup(true, spec.FillPaths, colors.Fill)
	writeGroup(false, spec.StrokePaths, colors.Line)
	writeGroup(false, spec.AccentPaths, colors.Accent)
	writeGroup(true, spec.AccentFillPaths, colors.Accent)
	if !hasPath {
		return ""
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func cachedLayerSVG(layer string, paths []string) *ui.SVG {
	raw := icons.AssembleLayerSVG(layer, paths)
	if raw == "" {
		return nil
	}
	specSVGMu.RLock()
	cached, ok := specSVGCache[raw]
	specSVGMu.RUnlock()
	if ok {
		return cached
	}
	parsed, err := ui.ParseSVG([]byte(raw))
	if err != nil {
		parsed = nil
	}
	specSVGMu.Lock()
	if len(specSVGCache) >= maxSpecSVGCacheEntries {
		clear(specSVGCache)
	}
	specSVGCache[raw] = parsed
	specSVGMu.Unlock()
	return parsed
}
