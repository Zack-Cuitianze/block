package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"block/internal/model"
	"github.com/egoist/mygo/ui"
)

const maxThemeSkinJSONBytes = 512 * 1024

var skinIDRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ThemeSkinLocalizedText holds bilingual copy embedded in a theme skin JSON.
type ThemeSkinLocalizedText struct {
	Zh string `json:"zh"`
	En string `json:"en"`
}

// Resolve returns the localized copy matching locale, falling back to whichever is non-empty.
func (t ThemeSkinLocalizedText) Resolve(locale string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		if strings.TrimSpace(t.En) != "" {
			return t.En
		}
		return t.Zh
	}
	if strings.TrimSpace(t.Zh) != "" {
		return t.Zh
	}
	return t.En
}

// ThemeSkinFonts declares optional font stacks supplied by a theme skin.
type ThemeSkinFonts struct {
	Serif   string `json:"serif,omitempty"`
	Display string `json:"display,omitempty"`
}

// ThemeSkinQuickNote styles the floating quick-note window when a skin is active.
type ThemeSkinQuickNote struct {
	BorderAccent string                 `json:"border_accent,omitempty"`
	HeaderTint   string                 `json:"header_tint,omitempty"`
	BadgeText    ThemeSkinLocalizedText `json:"badge_text,omitempty"`
	FlashAccent  string                 `json:"flash_accent,omitempty"`
}

// ThemeSkinAIIndicator customizes the AI activity indicator when a skin is active.
type ThemeSkinAIIndicator struct {
	Style  string                 `json:"style,omitempty"`
	Accent string                 `json:"accent,omitempty"`
	Label  ThemeSkinLocalizedText `json:"label,omitempty"`
}

// ThemeSkinSpec describes a declarative plugin theme skin loaded from JSON.
type ThemeSkinSpec struct {
	// The optional companion file is decoded separately for older clients.
	OfferedUI   SkinUI                       `json:"-"`
	UI          SkinUI                       `json:"-"`
	ID          string                       `json:"id"`
	ShellStyle  string                       `json:"shell_style,omitempty"` // "" (platform default) | "glass" | "solid"
	Fonts       ThemeSkinFonts               `json:"fonts,omitempty"`
	ChromeDark  bool                         `json:"chrome_dark,omitempty"`
	Light       map[string]string            `json:"light,omitempty"`
	Dark        map[string]string            `json:"dark,omitempty"`
	Surfaces    map[string]map[string]string `json:"surfaces,omitempty"`
	QuickNote   *ThemeSkinQuickNote          `json:"quick_note,omitempty"`
	AIIndicator *ThemeSkinAIIndicator        `json:"ai_indicator,omitempty"`
}

// ParseHexColor parses "#rrggbb" or "#rrggbbaa" without panicking.
func ParseHexColor(s string) (ui.Color, error) {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) != 7 && len(trimmed) != 9 {
		return ui.Color{}, fmt.Errorf("invalid hex color %q: must be #rrggbb or #rrggbbaa", s)
	}
	if trimmed[0] != '#' {
		return ui.Color{}, fmt.Errorf("invalid hex color %q: must start with #", s)
	}
	parseByte := func(hi, lo byte) (uint8, bool) {
		v1, ok1 := hexNibble(hi)
		v2, ok2 := hexNibble(lo)
		if !ok1 || !ok2 {
			return 0, false
		}
		return (v1 << 4) | v2, true
	}
	r, okR := parseByte(trimmed[1], trimmed[2])
	g, okG := parseByte(trimmed[3], trimmed[4])
	b, okB := parseByte(trimmed[5], trimmed[6])
	if !okR || !okG || !okB {
		return ui.Color{}, fmt.Errorf("invalid hex color %q", s)
	}
	if len(trimmed) == 7 {
		return ui.RGB(r, g, b), nil
	}
	a, okA := parseByte(trimmed[7], trimmed[8])
	if !okA {
		return ui.Color{}, fmt.Errorf("invalid hex color %q", s)
	}
	return ui.RGBA(r, g, b, float32(a)/255.0), nil
}

func hexNibble(c byte) (uint8, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// ParseThemeSkinJSON decodes and validates a theme skin JSON document.
func ParseThemeSkinJSON(raw []byte) (*ThemeSkinSpec, error) {
	if len(raw) == 0 {
		return nil, errors.New("theme skin file is empty")
	}
	if len(raw) > maxThemeSkinJSONBytes {
		return nil, fmt.Errorf("theme skin exceeds %d bytes", maxThemeSkinJSONBytes)
	}
	var spec ThemeSkinSpec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("invalid theme skin JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("trailing data after theme skin JSON object")
	}
	if err := validateThemeSkinSpec(&spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

func validateThemeSkinSpec(spec *ThemeSkinSpec) error {
	if spec == nil {
		return errors.New("theme skin is nil")
	}
	spec.ID = strings.TrimSpace(spec.ID)
	if !skinIDRe.MatchString(spec.ID) {
		return fmt.Errorf("theme skin id %q must match %s", spec.ID, skinIDRe.String())
	}
	spec.ShellStyle = strings.ToLower(strings.TrimSpace(spec.ShellStyle))
	switch spec.ShellStyle {
	case "", "glass", "solid":
	default:
		return fmt.Errorf("theme skin shell_style %q must be \"glass\" or \"solid\"", spec.ShellStyle)
	}
	if len(spec.Light) == 0 && len(spec.Dark) == 0 && len(spec.Surfaces) == 0 && spec.ShellStyle == "" {
		return errors.New("theme skin must define shell_style or at least one of light, dark, or surfaces colors")
	}
	for _, field := range []struct {
		name string
		val  string
	}{
		{"fonts.serif", spec.Fonts.Serif},
		{"fonts.display", spec.Fonts.Display},
	} {
		if strings.ContainsAny(field.val, "\r\n\x00") || len(field.val) > 512 {
			return fmt.Errorf("theme skin %s is invalid", field.name)
		}
	}
	if err := validateSkinColorMap("light", spec.Light); err != nil {
		return err
	}
	if err := validateSkinColorMap("dark", spec.Dark); err != nil {
		return err
	}
	for surf, colors := range spec.Surfaces {
		if strings.TrimSpace(surf) == "" {
			return errors.New("theme skin surfaces key must not be empty")
		}
		if err := validateSkinColorMap("surfaces."+surf, colors); err != nil {
			return err
		}
	}
	if spec.QuickNote != nil {
		for _, pair := range []struct {
			name string
			val  string
		}{
			{"quick_note.border_accent", spec.QuickNote.BorderAccent},
			{"quick_note.header_tint", spec.QuickNote.HeaderTint},
			{"quick_note.flash_accent", spec.QuickNote.FlashAccent},
		} {
			if strings.TrimSpace(pair.val) == "" {
				continue
			}
			if _, err := ParseHexColor(pair.val); err != nil {
				return fmt.Errorf("%s: %w", pair.name, err)
			}
		}
	}
	if spec.AIIndicator != nil && strings.TrimSpace(spec.AIIndicator.Accent) != "" {
		if _, err := ParseHexColor(spec.AIIndicator.Accent); err != nil {
			return fmt.Errorf("ai_indicator.accent: %w", err)
		}
	}
	return nil
}

func validateSkinColorMap(section string, m map[string]string) error {
	for k, v := range m {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("theme skin %s contains empty token key", section)
		}
		if _, err := ParseHexColor(v); err != nil {
			return fmt.Errorf("theme skin %s.%s: %w", section, k, err)
		}
	}
	return nil
}

func cloneThemeSkinSpec(spec *ThemeSkinSpec) *ThemeSkinSpec {
	if spec == nil {
		return nil
	}
	cp := *spec
	if spec.Light != nil {
		cp.Light = maps.Clone(spec.Light)
	}
	if spec.Dark != nil {
		cp.Dark = maps.Clone(spec.Dark)
	}
	if spec.Surfaces != nil {
		cp.Surfaces = make(map[string]map[string]string, len(spec.Surfaces))
		for k, v := range spec.Surfaces {
			cp.Surfaces[k] = maps.Clone(v)
		}
	}
	if spec.QuickNote != nil {
		qn := *spec.QuickNote
		cp.QuickNote = &qn
	}
	if spec.AIIndicator != nil {
		ai := *spec.AIIndicator
		cp.AIIndicator = &ai
	}
	return &cp
}

type skinPaletteCacheKey struct {
	accent      model.AccentColor
	skin        *ThemeSkinSpec
	dark        bool
	normSurface string
}

var (
	skinMu           sync.RWMutex
	activeSkin       *ThemeSkinSpec
	activeSkinFlag   atomic.Bool
	activeSkinOwner  string
	skinPaletteCache map[skinPaletteCacheKey]Palette
	skinChangeSeq    atomic.Uint64
)

// SkinGeneration returns a monotonic counter incremented only when the active
// theme skin actually changes.
func SkinGeneration() uint64 {
	return skinChangeSeq.Load()
}

func skinUIEmpty(v SkinUI) bool {
	return v.Icon == nil &&
		v.Illustration == nil &&
		v.Sidebar.Scene == "" &&
		v.Sidebar.Light == nil &&
		v.Sidebar.Dark == nil &&
		len(v.Sidebar.Layers) == 0 &&
		!v.Sidebar.Drift &&
		v.StartActions == [3]string{}
}

func themeSkinBaseEqual(a, b *ThemeSkinSpec) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.ID != b.ID || a.ShellStyle != b.ShellStyle || a.Fonts != b.Fonts || a.ChromeDark != b.ChromeDark {
		return false
	}
	if !maps.Equal(a.Light, b.Light) || !maps.Equal(a.Dark, b.Dark) {
		return false
	}
	if len(a.Surfaces) != len(b.Surfaces) {
		return false
	}
	for k, av := range a.Surfaces {
		bv, ok := b.Surfaces[k]
		if !ok || !maps.Equal(av, bv) {
			return false
		}
	}
	if (a.QuickNote == nil) != (b.QuickNote == nil) {
		return false
	}
	if a.QuickNote != nil && *a.QuickNote != *b.QuickNote {
		return false
	}
	if (a.AIIndicator == nil) != (b.AIIndicator == nil) {
		return false
	}
	if a.AIIndicator != nil && *a.AIIndicator != *b.AIIndicator {
		return false
	}
	return true
}

// SetActiveSkin activates spec on behalf of pluginID across the workspace.
func SetActiveSkin(pluginID string, spec *ThemeSkinSpec) {
	if spec == nil {
		ClearActiveSkin(pluginID)
		return
	}
	owner := strings.TrimSpace(pluginID)
	cp := cloneThemeSkinSpec(spec)
	skinMu.Lock()
	if activeSkin != nil && activeSkinOwner == owner &&
		themeSkinBaseEqual(activeSkin, cp) &&
		skinUIEmpty(activeSkin.UI) && skinUIEmpty(cp.UI) &&
		skinUIEmpty(activeSkin.OfferedUI) && skinUIEmpty(cp.OfferedUI) {
		skinMu.Unlock()
		return
	}
	prevFonts := ThemeSkinFonts{}
	if activeSkin != nil {
		prevFonts = activeSkin.Fonts
	}
	fontsChanged := prevFonts != cp.Fonts
	activeSkin = cp
	activeSkinFlag.Store(true)
	activeSkinOwner = owner
	skinPaletteCache = nil
	skinChangeSeq.Add(1)
	skinMu.Unlock()
	if fontsChanged {
		maybeEnsureHarmonyFont(cp.Fonts.Serif, cp.Fonts.Display)
		BumpFontEpoch()
	}
}

// ClearActiveSkin clears the active theme skin when pluginID is empty or owns it.
func ClearActiveSkin(pluginID string) {
	owner := strings.TrimSpace(pluginID)
	skinMu.Lock()
	changed := false
	fontsChanged := false
	if activeSkin != nil && (owner == "" || activeSkinOwner == owner) {
		fontsChanged = activeSkin.Fonts != (ThemeSkinFonts{})
		activeSkin = nil
		activeSkinFlag.Store(false)
		activeSkinOwner = ""
		skinPaletteCache = nil
		skinChangeSeq.Add(1)
		changed = true
	}
	skinMu.Unlock()
	if changed && fontsChanged {
		BumpFontEpoch()
	}
}

// ActiveSkin returns a copy of the active theme skin, or nil if none is active.
func ActiveSkin() *ThemeSkinSpec {
	skinMu.RLock()
	defer skinMu.RUnlock()
	return cloneThemeSkinSpec(activeSkin)
}

// skinActive reports whether a theme skin is active without cloning it.
func skinActive() bool {
	return activeSkinFlag.Load()
}

// IsSkinActive reports whether a theme skin is currently active.
func IsSkinActive() bool {
	return skinActive()
}

// ActiveShellStyle returns the active plugin skin's requested shell style
// ("glass", "solid", or "" when using the host default).
func ActiveShellStyle() string {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin == nil {
		return ""
	}
	return activeSkin.ShellStyle
}

// GlassShellEnabled respects explicit shell styles on every platform.
func GlassShellEnabled() bool {
	switch ActiveShellStyle() {
	case "glass":
		return true
	case "solid":
		return false
	default:
		return !SolidShellDefault()
	}
}

// SkinControlsColors lets a plugin color scheme take priority without making
// shell-only plugins (e.g. solid chrome) turn off the built-in appearance.
func SkinControlsColors() bool {
	if !skinActive() {
		return false
	}
	skinMu.RLock()
	defer skinMu.RUnlock()
	s := activeSkin
	return s != nil && (s.ChromeDark || len(s.Light)+len(s.Dark)+len(s.Surfaces) > 0)
}

// A palette paired with UI art may leave both accent colors to Block.
func (s *ThemeSkinSpec) usesAppAccent() bool {
	return s != nil && s.OfferedUI.Sidebar.Scene != "" && s.Light["Paper"] != "" && s.Dark["Paper"] != "" && s.Light["Accent"] == "" && s.Dark["Accent"] == ""
}

func SkinUsesAppAccent() bool {
	skinMu.RLock()
	defer skinMu.RUnlock()
	return activeSkin.usesAppAccent()
}

// SkinRepaintsShell reports whether a built-in or plugin skin replaces p's window surfaces.
// A skin that leaves the stock surfaces untouched only recolors accents, so
// the shell keeps the built-in ground, borders, shadows, and brand artwork.
func (p Palette) SkinRepaintsShell() bool {
	if p.TintedControls {
		return true
	}
	if !skinActive() {
		return false
	}
	if p.Dark {
		return p.Shell != OceanDark.Shell || p.Sidebar != OceanDark.Sidebar ||
			p.Paper != OceanDark.Paper || p.Card != OceanDark.Card ||
			p.Menu != OceanDark.Menu || p.SettingsBG != OceanDark.SettingsBG
	}
	return p.Shell != OceanLight.Shell || p.Sidebar != OceanLight.Sidebar ||
		p.Paper != OceanLight.Paper || p.Card != OceanLight.Card ||
		p.Menu != OceanLight.Menu || p.SettingsBG != OceanLight.SettingsBG
}

// ActiveSkinOwner returns the plugin ID that owns the currently active theme skin.
func ActiveSkinOwner() string {
	skinMu.RLock()
	defer skinMu.RUnlock()
	return activeSkinOwner
}

// ActiveSerifFont returns the active skin's serif font stack, or empty when none is set.
func ActiveSerifFont() string {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin == nil {
		return ""
	}
	return strings.TrimSpace(activeSkin.Fonts.Serif)
}

// ActiveDisplayFont returns the active skin's display font stack, or empty when none is set.
func ActiveDisplayFont() string {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin == nil {
		return ""
	}
	return strings.TrimSpace(activeSkin.Fonts.Display)
}

func normalizeSurface(surface string) string {
	switch surface {
	case "", "paper", "chrome":
		return surface
	default:
		return strings.ToLower(strings.TrimSpace(surface))
	}
}

// ApplySkinPalette overlays the currently active theme skin onto base for surface
// ("paper", "chrome", or ""). When no skin is active, base is returned unchanged.
func ApplySkinPalette(base Palette, surface string) Palette {
	if !activeSkinFlag.Load() {
		return base
	}
	return applySkinPaletteNormalized(base, normalizeSurface(surface))
}

func applySkinPaletteNormalized(base Palette, normSurface string) Palette {
	skinMu.RLock()
	skin := activeSkin
	if skin == nil {
		skinMu.RUnlock()
		return base
	}
	cacheKey := skinPaletteCacheKey{skin: skin, dark: base.Dark, normSurface: normSurface}
	inherit := skin.usesAppAccent()
	if pair := builtInAppearance.Load(); inherit && pair != nil {
		cacheKey.accent = pair.accent
	}
	if cached, ok := skinPaletteCache[cacheKey]; ok {
		skinMu.RUnlock()
		return cached
	}
	skinMu.RUnlock()

	out := resolveSkinPalette(base, normSurface, skin, cacheKey.accent)
	skinMu.Lock()
	if activeSkin == skin {
		if skinPaletteCache == nil {
			skinPaletteCache = make(map[skinPaletteCacheKey]Palette, 6)
		}
		skinPaletteCache[cacheKey] = out
	}
	skinMu.Unlock()
	return out
}

// SkinChoice describes a selectable preset, independent of the current window.
type SkinChoice struct {
	ID, Label string
	Skin      *ThemeSkinSpec
}

// SkinSwatch describes the small material sample only. The window thumbnails
// still use PreviewSkin so they match the actual paper and chrome.
type SkinSwatch struct {
	Top, Body, Depth, Light ui.Color
	Glass                   bool
}

func (c SkinChoice) Swatch(dark bool) SkinSwatch {
	glass := !SolidShellDefault()
	if c.Skin != nil && c.Skin.ShellStyle != "" {
		glass = c.Skin.ShellStyle == "glass"
	}
	// Shell-only skins share the built-in colors. Sample the neutral paper and
	// chrome directly for a solid shell; the default finish uses glass tones.
	if c.Skin == nil || (!c.Skin.ChromeDark && len(c.Skin.Light)+len(c.Skin.Dark)+len(c.Skin.Surfaces) == 0) {
		if c.Skin != nil && c.Skin.ShellStyle == "solid" {
			s := PreviewSkin(dark, c.Skin)
			if dark {
				return SkinSwatch{s.Shell.Mix(s.Text, .14), s.Sidebar, s.Paper, s.Shell, glass}
			}
			return SkinSwatch{s.Paper, s.Sidebar, s.Shell.Mix(s.Text, .06), s.Shell, glass}
		}
		if dark {
			return SkinSwatch{ui.Hex("#768092"), ui.Hex("#343844"), ui.Hex("#101117"), ui.Hex("#a6afc8"), glass}
		}
		return SkinSwatch{ui.Hex("#ffffff"), ui.Hex("#e5e8f1"), ui.Hex("#a2aac1"), ui.Hex("#f5e8fc"), glass}
	}
	s := PreviewSkin(dark, c.Skin)
	base := s.Shell.Mix(s.Sidebar, .5)
	// Amplify subtle surface tints at thumbnail scale. Neutral skins lean
	// on the accent, while already colorful ones retain their own hue.
	lo := min(base.R, base.G, base.B)
	span := max(base.R, base.G, base.B) - lo
	tint := s.Accent
	if span > 0 {
		channel := func(v uint8) uint8 { return uint8(int(v-lo) * 255 / int(span)) }
		hue := ui.RGB(channel(base.R), channel(base.G), channel(base.B))
		tint = tint.Mix(hue, min(.82, float32(span)/24))
	}
	// Bring out the cyan reflections in blue-gray glass without
	// replacing the palette of strongly colored themes.
	if glass && base.B > base.G && base.G > base.R && span >= 8 && span <= 48 {
		if dark {
			return SkinSwatch{ui.Hex("#278daa").Mix(tint, .2), ui.Hex("#12467a").Mix(base, .2), ui.Hex("#06132f").Mix(s.Paper, .4), ui.Hex("#49ddeb").Mix(tint, .2), glass}
		}
		return SkinSwatch{ui.Hex("#e4ffff").Mix(s.Paper, .4), ui.Hex("#7adbec").Mix(tint, .2), ui.Hex("#3465c8").Mix(tint, .3), ui.Hex("#9cfff6").Mix(tint, .2), glass}
	}
	top, depth := s.Paper, base.Mix(tint, .76)
	if dark {
		top, depth = base.Mix(tint, .62), s.Paper
	}
	return SkinSwatch{top, base.Mix(tint, .26), depth, tint, glass}
}

// PreviewSkin resolves a settings thumbnail without changing the active window.
func PreviewSkin(dark bool, skin *ThemeSkinSpec) Palette {
	base := OceanLight
	if dark {
		base = OceanDark
	}
	var accent model.AccentColor
	if pair := builtInAppearance.Load(); pair != nil {
		accent = pair.accent
		if skin == nil || (!skin.ChromeDark && len(skin.Light)+len(skin.Dark)+len(skin.Surfaces) == 0) {
			if dark {
				return pair.dark
			}
			return pair.light
		}
	}
	if skin == nil {
		return base
	}
	paper := resolveSkinPalette(base, "paper", skin, accent)
	if skin.ChromeDark || len(skin.Surfaces["chrome"]) > 0 || len(skin.Surfaces["paper"]) > 0 {
		chrome := resolveSkinPalette(base, "chrome", skin, accent)
		paper.Sidebar, paper.Shell, paper.Selected = chrome.Sidebar, chrome.Shell, chrome.Selected
	}
	return paper
}

func resolveSkinPalette(base Palette, normSurface string, skin *ThemeSkinSpec, accent model.AccentColor) Palette {
	out := base
	switch normSurface {
	case "chrome":
		if skin.ChromeDark && !out.Dark {
			out = OceanDark
			out.Dark = true
		}
	}
	// A light paper surface is the skin's light-mode look. In dark mode the
	// writing surface follows the skin's dark palette instead of staying light.
	skipSurface := normSurface == "paper" && out.Dark && surfaceOverridesLightBackground(skin.Surfaces["paper"])

	applied := make(map[string]bool)
	if out.Dark {
		applyColorMap(&out, skin.Dark, applied)
	} else {
		applyColorMap(&out, skin.Light, applied)
	}
	if skin.usesAppAccent() {
		out.TintedControls = true
		out.applyAccent(accent)
	}
	if normSurface != "" && !skipSurface {
		if surfColors, ok := skin.Surfaces[normSurface]; ok {
			applyColorMap(&out, surfColors, applied)
		}
	}
	if applied["Paper"] || applied["Shell"] {
		if !applied["Card"] {
			out.Card = out.Paper
		}
		if !applied["Menu"] {
			out.Menu = out.Paper
		}
	}
	// Ensure floating menus/popovers remain opaque even if a custom skin specifies
	// a translucent Menu color, preventing full-window backdrops from bleeding through.
	if out.Menu.A < 255 {
		base := out.Paper
		if base.A < 255 {
			shellOpaque := out.Shell
			shellOpaque.A = 255
			base = base.Over(shellOpaque)
		}
		base.A = 255
		out.Menu = out.Menu.Over(base)
	}
	return out
}

func surfaceOverridesLightBackground(colors map[string]string) bool {
	if len(colors) == 0 {
		return false
	}
	for _, key := range []string{"Paper", "Shell"} {
		raw, ok := colors[key]
		if !ok {
			continue
		}
		c, err := ParseHexColor(raw)
		if err != nil {
			continue
		}
		// Perceived luminance threshold: > 0.5 indicates a light surface.
		lum := (0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)) / 255.0
		return lum > 0.5
	}
	return false
}

var paletteColorSetters = map[string]func(*Palette, ui.Color){
	"Shell":               func(p *Palette, c ui.Color) { p.Shell = c },
	"Sidebar":             func(p *Palette, c ui.Color) { p.Sidebar = c },
	"SettingsBG":          func(p *Palette, c ui.Color) { p.SettingsBG = c },
	"Paper":               func(p *Palette, c ui.Color) { p.Paper = c },
	"Card":                func(p *Palette, c ui.Color) { p.Card = c },
	"Menu":                func(p *Palette, c ui.Color) { p.Menu = c },
	"Text":                func(p *Palette, c ui.Color) { p.Text = c },
	"TextSecondary":       func(p *Palette, c ui.Color) { p.TextSecondary = c },
	"Placeholder":         func(p *Palette, c ui.Color) { p.Placeholder = c },
	"Accent":              func(p *Palette, c ui.Color) { p.Accent = c },
	"AccentHover":         func(p *Palette, c ui.Color) { p.AccentHover = c },
	"AccentPressed":       func(p *Palette, c ui.Color) { p.AccentPressed = c },
	"AccentText":          func(p *Palette, c ui.Color) { p.AccentText = c },
	"IconFill":            func(p *Palette, c ui.Color) { p.IconFill = c },
	"IconShade":           func(p *Palette, c ui.Color) { p.IconShade = c },
	"IconDetail":          func(p *Palette, c ui.Color) { p.IconDetail = c },
	"IconLitFill":         func(p *Palette, c ui.Color) { p.IconLitFill = c },
	"IconLitShade":        func(p *Palette, c ui.Color) { p.IconLitShade = c },
	"IconLitDetail":       func(p *Palette, c ui.Color) { p.IconLitDetail = c },
	"Hover":               func(p *Palette, c ui.Color) { p.Hover = c },
	"Selected":            func(p *Palette, c ui.Color) { p.Selected = c },
	"SelectedBorder":      func(p *Palette, c ui.Color) { p.SelectedBorder = c },
	"Hairline":            func(p *Palette, c ui.Color) { p.Hairline = c },
	"SidebarBorder":       func(p *Palette, c ui.Color) { p.SidebarBorder = c },
	"BtnBorder":           func(p *Palette, c ui.Color) { p.BtnBorder = c },
	"CodeBG":              func(p *Palette, c ui.Color) { p.CodeBG = c },
	"QuoteBar":            func(p *Palette, c ui.Color) { p.QuoteBar = c },
	"SelectionBG":         func(p *Palette, c ui.Color) { p.SelectionBG = c },
	"SelectionFG":         func(p *Palette, c ui.Color) { p.SelectionFG = c },
	"Danger":              func(p *Palette, c ui.Color) { p.Danger = c },
	"DangerSurface":       func(p *Palette, c ui.Color) { p.DangerSurface = c },
	"Warning":             func(p *Palette, c ui.Color) { p.Warning = c },
	"WarningSurface":      func(p *Palette, c ui.Color) { p.WarningSurface = c },
	"Success":             func(p *Palette, c ui.Color) { p.Success = c },
	"SuccessSurface":      func(p *Palette, c ui.Color) { p.SuccessSurface = c },
	"DiffAddBG":           func(p *Palette, c ui.Color) { p.DiffAddBG = c },
	"DiffAddFG":           func(p *Palette, c ui.Color) { p.DiffAddFG = c },
	"DiffDelBG":           func(p *Palette, c ui.Color) { p.DiffDelBG = c },
	"DiffDelFG":           func(p *Palette, c ui.Color) { p.DiffDelFG = c },
	"MenuBorder":          func(p *Palette, c ui.Color) { p.MenuBorder = c },
	"MenuIcon":            func(p *Palette, c ui.Color) { p.MenuIcon = c },
	"MenuMuted":           func(p *Palette, c ui.Color) { p.MenuMuted = c },
	"MenuHover":           func(p *Palette, c ui.Color) { p.MenuHover = c },
	"MenuSeparator":       func(p *Palette, c ui.Color) { p.MenuSeparator = c },
	"MenuDangerFG":        func(p *Palette, c ui.Color) { p.MenuDangerFG = c },
	"MenuDangerHoverBG":   func(p *Palette, c ui.Color) { p.MenuDangerHoverBG = c },
	"MenuDangerHoverFG":   func(p *Palette, c ui.Color) { p.MenuDangerHoverFG = c },
	"SwitchTrackOff":      func(p *Palette, c ui.Color) { p.SwitchTrackOff = c },
	"SwitchTrackHover":    func(p *Palette, c ui.Color) { p.SwitchTrackHover = c },
	"SwitchTrackPressed":  func(p *Palette, c ui.Color) { p.SwitchTrackPressed = c },
	"SwitchKnob":          func(p *Palette, c ui.Color) { p.SwitchKnob = c },
	"SwitchKnobOff":       func(p *Palette, c ui.Color) { p.SwitchKnobOff = c },
	"SwitchKnobBorder":    func(p *Palette, c ui.Color) { p.SwitchKnobBorder = c },
	"SwitchKnobShadow":    func(p *Palette, c ui.Color) { p.SwitchKnobShadow = c },
	"TooltipBG":           func(p *Palette, c ui.Color) { p.TooltipBG = c },
	"TooltipBorder":       func(p *Palette, c ui.Color) { p.TooltipBorder = c },
	"TooltipDivider":      func(p *Palette, c ui.Color) { p.TooltipDivider = c },
	"TooltipMuted":        func(p *Palette, c ui.Color) { p.TooltipMuted = c },
	"TooltipAccent":       func(p *Palette, c ui.Color) { p.TooltipAccent = c },
	"TooltipDanger":       func(p *Palette, c ui.Color) { p.TooltipDanger = c },
	"TooltipDangerBorder": func(p *Palette, c ui.Color) { p.TooltipDangerBorder = c },
	"TooltipPillBG":       func(p *Palette, c ui.Color) { p.TooltipPillBG = c },
	"TooltipPillBorder":   func(p *Palette, c ui.Color) { p.TooltipPillBorder = c },
	"TooltipPillFG":       func(p *Palette, c ui.Color) { p.TooltipPillFG = c },
	"ScrollThumb":         func(p *Palette, c ui.Color) { p.ScrollThumb = c },
	"ScrollThumbHover":    func(p *Palette, c ui.Color) { p.ScrollThumbHover = c },
	"Link":                func(p *Palette, c ui.Color) { p.Link = c },
	"InlineCodeFG":        func(p *Palette, c ui.Color) { p.InlineCodeFG = c },
	"InlineCodeBG":        func(p *Palette, c ui.Color) { p.InlineCodeBG = c },
	"InlineCodeHoverBG":   func(p *Palette, c ui.Color) { p.InlineCodeHoverBG = c },
	"InlineCodeEditBG":    func(p *Palette, c ui.Color) { p.InlineCodeEditBG = c },
	"CodeBlockBG":         func(p *Palette, c ui.Color) { p.CodeBlockBG = c },
	"HintBand":            func(p *Palette, c ui.Color) { p.HintBand = c },
	"ListGuide":           func(p *Palette, c ui.Color) { p.ListGuide = c },
	"ListBullet":          func(p *Palette, c ui.Color) { p.ListBullet = c },
	"TodoBG":              func(p *Palette, c ui.Color) { p.TodoBG = c },
	"TodoRing":            func(p *Palette, c ui.Color) { p.TodoRing = c },
	"TodoRingHover":       func(p *Palette, c ui.Color) { p.TodoRingHover = c },
	"AnnotationBG":        func(p *Palette, c ui.Color) { p.AnnotationBG = c },
	"AnnotationActive":    func(p *Palette, c ui.Color) { p.AnnotationActive = c },
	"AnnotationDone":      func(p *Palette, c ui.Color) { p.AnnotationDone = c },
	"AnnotSendFG":         func(p *Palette, c ui.Color) { p.AnnotSendFG = c },
	"AnnotSendDot":        func(p *Palette, c ui.Color) { p.AnnotSendDot = c },
	"FindMatch":           func(p *Palette, c ui.Color) { p.FindMatch = c },
	"FindActive":          func(p *Palette, c ui.Color) { p.FindActive = c },
	"FindRing":            func(p *Palette, c ui.Color) { p.FindRing = c },
	"SearchHighlight":     func(p *Palette, c ui.Color) { p.SearchHighlight = c },
	"OutlineBarLit":       func(p *Palette, c ui.Color) { p.OutlineBarLit = c },
	"OutlineBarDim":       func(p *Palette, c ui.Color) { p.OutlineBarDim = c },
	"CodeLine":            func(p *Palette, c ui.Color) { p.CodeLine = c },
	"GutterText":          func(p *Palette, c ui.Color) { p.GutterText = c },
	"SyntaxKeyword":       func(p *Palette, c ui.Color) { p.SyntaxKeyword = c },
	"SyntaxString":        func(p *Palette, c ui.Color) { p.SyntaxString = c },
	"SyntaxComment":       func(p *Palette, c ui.Color) { p.SyntaxComment = c },
	"SyntaxNumber":        func(p *Palette, c ui.Color) { p.SyntaxNumber = c },
	"SyntaxFunction":      func(p *Palette, c ui.Color) { p.SyntaxFunction = c },
	"SyntaxType":          func(p *Palette, c ui.Color) { p.SyntaxType = c },
	"SyntaxKey":           func(p *Palette, c ui.Color) { p.SyntaxKey = c },
	"SyntaxTag":           func(p *Palette, c ui.Color) { p.SyntaxTag = c },
	"SyntaxLiteral":       func(p *Palette, c ui.Color) { p.SyntaxLiteral = c },
}

func applyColorMap(p *Palette, colors map[string]string, applied map[string]bool) {
	for k, raw := range colors {
		setter, ok := paletteColorSetters[k]
		if !ok {
			continue
		}
		c, err := ParseHexColor(raw)
		if err != nil {
			continue
		}
		setter(p, c)
		if applied != nil {
			applied[k] = true
		}
	}
}
