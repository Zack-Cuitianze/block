package ui

import (
	"sync"
	"time"

	"block/internal/theme"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

var (
	webViewHoleMu   sync.RWMutex
	webViewHoleRect ui.Rect
)

// SetWebViewHole records the active native WebView hole bounds in window DIPs
// so shader-backed glass floating above a WebView avoids sampling the hole's
// transparent black pixels and turning muddy gray.
func SetWebViewHole(r ui.Rect) {
	webViewHoleMu.Lock()
	webViewHoleRect = r
	webViewHoleMu.Unlock()
}

// ClearWebViewHoles clears the recorded WebView hole when no WebView is visible.
func ClearWebViewHoles() {
	webViewHoleMu.Lock()
	webViewHoleRect = ui.Rect{}
	webViewHoleMu.Unlock()
}

func overlapsWebViewHole(box ui.Rect) bool {
	webViewHoleMu.RLock()
	hole := webViewHoleRect
	webViewHoleMu.RUnlock()
	if hole.W <= 0 || hole.H <= 0 || box.W <= 0 || box.H <= 0 {
		return false
	}
	const pad float32 = 4
	return box.X < hole.X+hole.W+pad &&
		box.X+box.W > hole.X-pad &&
		box.Y < hole.Y+hole.H+pad &&
		box.Y+box.H > hole.Y-pad
}

func applyThemeShadows(el ui.Element, shadows []theme.Shadow) ui.Element {
	for _, s := range shadows {
		el.Shadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	return el
}

// glassSurfaceMaterial paints a tint and optional backdrop effect as one fill.
// Desktop accessibility preferences replace both with a solid fill and an
// inset outline, without changing the surface's layout.
type glassSurfaceMaterial struct {
	effect        ui.Material
	tint          ui.Color
	solid         ui.Color
	webViewBG     ui.Color
	accessibleRim ui.Color
}

func (m glassSurfaceMaterial) BuildMaterial(e ui.Element) ui.Material {
	if b, ok := m.effect.(ui.MaterialBuilder); ok {
		m.effect = b.BuildMaterial(e)
	}
	return m
}

func (m glassSurfaceMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if theme.GlassUsesOpaqueSurface(p.Preferences()) {
		p.FillRadii(box, radii, m.solid)
		p.Stroke(box, m.accessibleRim, radii[0], theme.GlassAccessibleBorderWidth)
		return
	}
	if m.effect != nil && m.webViewBG.A > 0 && overlapsWebViewHole(box) {
		p.FillRadii(box, radii, m.webViewBG)
		return
	}
	if m.effect != nil {
		m.effect.PaintMaterial(p, box, radii)
	}
	if m.tint.A > 0 {
		p.FillRadii(box, radii, m.tint)
	}
}

func glassSurfaceFill(el ui.Element, effect ui.Material, tint, solid ui.Color) ui.Element {
	return glassSurfaceFillWithFallback(el, effect, tint, solid, ui.Transparent)
}

func glassSurfaceFillWithFallback(el ui.Element, effect ui.Material, tint, solid, webViewBG ui.Color) ui.Element {
	solid.A = 255
	return el.Material(glassSurfaceMaterial{
		effect: effect, tint: tint, solid: solid, webViewBG: webViewBG,
		accessibleRim: theme.Ocean().GlassOutlineOn(solid),
	})
}

// FloatingKind identifies the visual tier of a floating overlay surface.
type FloatingKind uint8

const (
	FloatingTooltip FloatingKind = iota
	FloatingMenu
	FloatingPopover
	FloatingFindBar
	FloatingModal
	FloatingDrawer
	FloatingLightboxCard
	FloatingMediaChrome
	FloatingMediaToolbar
	FloatingMediaTooltip
)

func applyFrostedSurface(el ui.Element, radius, blur float32, tint, solid, border, topHighlight ui.Color, shadows []theme.Shadow, clip bool) ui.Element {
	return applyGlassSurface(el, radius, glass.Blur{Radius: blur}, tint, solid, tint, border, topHighlight, shadows, clip)
}

// applyLiquidSurface lays menus and popovers on refracting Liquid Glass: the
// lens rim bends what is under the edge, and a light tint keeps rows legible.
// When floating above a native WebView hole (where framebuffer pixels are empty),
// it falls back to MenuBG so the surface stays bright and crisp instead of gray.
func applyLiquidSurface(el ui.Element, radius float32, g theme.GlassColors, solid ui.Color) ui.Element {
	return applyGlassSurface(el, radius, glass.Glass{}, g.MenuTint, solid, g.MenuBG, g.MenuBorder, ui.Transparent, g.MenuShadows, false)
}

func applyGlassSurface(el ui.Element, radius float32, effect ui.Material, tint, solid, webViewBG, border, topHighlight ui.Color, shadows []theme.Shadow, clip bool) ui.Element {
	glassSurfaceFillWithFallback(el.Radius(radius), effect, tint, solid, webViewBG).
		Border(theme.GlassBorderWidth, border)
	if clip {
		el.Clip()
	}
	if topHighlight.A > 0 {
		el.InsetShadow(0, 1, 0, 0, topHighlight)
	}
	return applyThemeShadows(el, shadows)
}

// FloatingSurface is the single entry point for styling floating overlays
// (tooltips, menus, popovers, find bars, modals, drawers, and lightbox cards).
// In Liquid Glass mode it applies frosted backdrop blur + calibrated theme
// tokens; in classic solid mode it applies solid palette fills, borders, and
// elevation shadows.
func FloatingSurface(el ui.Element, kind FloatingKind) ui.Element {
	pal := theme.Ocean()
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		switch kind {
		case FloatingTooltip:
			return applyFrostedSurface(el, MenuPx(theme.RadiusMenuG), g.MenuBlurRadius, g.MenuBG, pal.TooltipBG, g.MenuBorder, g.MenuTopHighlight, g.MenuShadows, true)
		case FloatingMenu, FloatingPopover:
			return applyLiquidSurface(el, MenuPx(theme.RadiusMenuG), g, pal.Menu)
		case FloatingModal, FloatingDrawer, FloatingLightboxCard:
			return applyFrostedSurface(el, theme.RadiusSlab, g.ModalBlurRadius, g.ModalBG, pal.Menu, g.ModalBorder, g.ModalTopHighlight, g.ModalShadows, kind == FloatingDrawer)
		case FloatingMediaChrome:
			return applyFrostedSurface(el, theme.RadiusSlab, g.MenuBlurRadius, pal.LightboxChromeBG(), pal.LightboxPopoverBG(), pal.LightboxChromeBorder(), ui.Transparent, pal.LightboxPopoverShadows(), false)
		case FloatingMediaToolbar:
			return applyFrostedSurface(el.Height(theme.GlassCapsuleHeight), theme.RadiusPill, g.MenuBlurRadius, pal.LightboxChromeBG(), pal.LightboxPopoverBG(), pal.LightboxChromeBorder(), ui.Transparent, g.CapsuleShadows, false)
		case FloatingMediaTooltip:
			return applyFrostedSurface(el, theme.RadiusMenuG, g.MenuBlurRadius, pal.LightboxPopoverBG(), pal.LightboxPopoverBG(), pal.LightboxChromeBorder(), ui.Transparent, pal.LightboxPopoverShadows(), true)
		default:
			return applyLiquidSurface(el, theme.RadiusMenuG, g, pal.Menu)
		}
	}
	switch kind {
	case FloatingLightboxCard:
		el.Radius(theme.RadiusXL).Background(pal.Menu).Border(1, pal.MenuBorder)
		return Elevate(el, theme.ElevationDialog)
	case FloatingMediaChrome, FloatingMediaToolbar:
		return ElevateLightboxPopover(el.Radius(theme.RadiusXL).Background(pal.LightboxChromeBG()).Border(1, pal.LightboxChromeBorder()))
	case FloatingMediaTooltip:
		return ElevateLightboxPopover(el.Radius(theme.RadiusLG).Background(pal.LightboxPopoverBG()).Border(1, pal.LightboxChromeBorder()).Clip())
	case FloatingTooltip:
		el.Radius(MenuPx(theme.RadiusLG)).Background(pal.TooltipBG).Clip()
		return Elevate(el, theme.ElevationPopover)
	case FloatingMenu:
		el.Radius(MenuPx(theme.RadiusXL)).Background(pal.Menu).Border(1, pal.MenuBorder)
		return Elevate(el, theme.ElevationPopover)
	case FloatingPopover:
		el.Radius(MenuPx(theme.RadiusLG)).Background(pal.Menu).Border(1, pal.MenuBorder)
		return Elevate(el, theme.ElevationPopover)
	case FloatingFindBar:
		el.Radius(theme.RadiusXL).Background(pal.Menu).Border(theme.FindBarBorderWidth, pal.MenuBorder)
		return Elevate(el, theme.ElevationPopover)
	case FloatingModal:
		el.Radius(theme.ModalRadius).Background(pal.Menu)
		return Elevate(el, theme.ElevationDialog)
	case FloatingDrawer:
		el.Radius(theme.ModalRadius).Background(pal.Menu).Clip()
		return Elevate(el, theme.ElevationDialog)
	default:
		el.Radius(theme.RadiusLG).Background(pal.Menu)
		return Elevate(el, theme.ElevationPopover)
	}
}

// GlassSlabSurface styles el as a Scheme C floating glass slab (sidebar, AI panel,
// docked settings sidebar) with 18px radius, translucent tint, top specular
// highlight, and elevation shadow. Under Reduce Transparency / Increase Contrast,
// glassSurfaceFill replaces the tint with an opaque fill and accessible outline.
func GlassSlabSurface(el ui.Element, vibrancy bool) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(vibrancy)
	glassSurfaceFill(el.Radius(theme.RadiusSlab), nil, g.SlabBG, pal.Sidebar).Clip()
	if g.SlabTopHighlight.A > 0 {
		el.InsetShadow(0, 1, 0, 0, g.SlabTopHighlight)
	}
	return applyThemeShadows(el, g.SlabShadows)
}

// GlassDrawerSurface is the compatibility wrapper for floating drawers.
func GlassDrawerSurface(el ui.Element) ui.Element {
	return FloatingSurface(el, FloatingDrawer)
}

// GlassFloatingPanelSurface styles a floating side panel (such as the AI panel
// floating above a fullscreen MindMap canvas) as a frosted translucent glass
// slab with real backdrop blur, hairline specular border, top highlight, and
// elevation shadow, even when the outer window uses the classic solid shell.
func GlassFloatingPanelSurface(el ui.Element) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	return applyFrostedSurface(el, theme.RadiusSlab, g.ModalBlurRadius, g.MenuTint, pal.Menu, g.ModalBorder, g.ModalTopHighlight, g.ModalShadows, true)
}

// GlassCapsuleSurface styles titlebar and panel capsules with refracting glass.
func GlassCapsuleSurface(el ui.Element) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	glassSurfaceFillWithFallback(el.Height(theme.GlassCapsuleHeight).Radius(theme.RadiusPill), glass.Glass{Tint: g.CapsuleTint}, ui.Transparent, pal.Menu, g.MenuBG)
	return applyThemeShadows(el, g.CapsuleShadows)
}

type toolbarCapsuleHoverKey struct{}

const toolbarCapsuleHoverDur = 120 * time.Millisecond

// toolbarCapsuleHover is the rim's fade, moved as the capsule paints.
type toolbarCapsuleHover struct {
	from, target float32
	at           time.Time
}

func (h *toolbarCapsuleHover) value(now time.Time) float32 {
	k := float32(now.Sub(h.at)) / float32(toolbarCapsuleHoverDur)
	if k >= 1 || h.at.IsZero() {
		return h.target
	}
	k = max(k, 0)
	return h.from + (h.target-h.from)*k*(2-k)
}

// Snapshot hover while building. A departing capsule can still paint during
// a transition after its Element has expired. Only the fade needs paint frames.
// Hovered alone keeps the padding and gaps available for window dragging.
type hoverGlassMaterial struct {
	glass     glass.Glass
	lift, rim ui.Color
	soft      bool // 胶囊里是输入框时只留很淡的悬停反馈
	hovered   bool
	st        *toolbarCapsuleHover
}

func (m hoverGlassMaterial) BuildMaterial(e ui.Element) ui.Material {
	m.hovered = e.Hovered()
	m.st = ui.Local(e, toolbarCapsuleHoverKey{}, func() toolbarCapsuleHover { return toolbarCapsuleHover{} })
	return m
}

func (m hoverGlassMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	m.glass.PaintMaterial(p, box, radii)
	if m.st == nil {
		return
	}
	now := p.Now()
	target := float32(0)
	if m.hovered {
		target = 1
	}
	if target != m.st.target {
		m.st.from, m.st.target, m.st.at = m.st.value(now), target, now
	}
	hover := m.st.value(now)
	if hover != m.st.target {
		p.AnimationFrame()
	}
	if hover <= 0 {
		return
	}
	if m.soft {
		hover *= 0.35
	}
	p.FillRadii(box, radii, m.lift.Alpha(hover))
	p.Stroke(box, m.rim.Alpha(hover), radii[0], 1)
}

// SolidCapsuleColors returns the fill and border for a floating pill capsule
// rendered over CodeBG / tinted canvas surfaces in solid (classic) shells.
// In light mode it stays crisp paper white; in dark mode it lifts gently above
// CodeBG instead of sinking into the darker Paper tone.
func SolidCapsuleColors(pal theme.Palette) (bg, border ui.Color) {
	if pal.Dark {
		return pal.CodeBG.Mix(pal.Text, 0.06), pal.Hairline
	}
	return pal.Paper, pal.BtnBorder
}

// SolidCapsuleSurface styles a floating pill capsule in solid (classic) shells
// with clean hairline edges and no drop shadow.
func SolidCapsuleSurface(el ui.Element) ui.Element {
	bg, border := SolidCapsuleColors(theme.Ocean())
	return el.Height(theme.GlassCapsuleHeight).Radius(theme.RadiusPill).Background(bg).Border(1, border)
}

// SolidMediaCapsuleSurface styles a floating dark media pill capsule over
// theater stages (#0c0e12) in solid (classic) shells without drop shadows.
func SolidMediaCapsuleSurface(el ui.Element) ui.Element {
	pal := theme.Ocean()
	return el.Height(theme.GlassCapsuleHeight).Radius(theme.RadiusPill).
		Background(pal.LightboxChromeBG()).Border(1, pal.LightboxChromeBorder())
}

// GlassToolbarCapsuleSurface styles the window titlebar's capsules: the glass
// lights its rim while the pointer is over it, without intercepting window
// drags on the capsule's padding or gaps.
func GlassToolbarCapsuleSurface(el ui.Element) ui.Element {
	return glassToolbarCapsuleSurface(el, false)
}

// GlassToolbarFieldCapsuleSurface is the titlebar capsule that itself serves
// as a text field: hovering only lifts it slightly instead of whitening it.
func GlassToolbarFieldCapsuleSurface(el ui.Element) ui.Element {
	return glassToolbarCapsuleSurface(el, true)
}

func glassToolbarCapsuleSurface(el ui.Element, soft bool) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	glassSurfaceFillWithFallback(el.Height(theme.GlassCapsuleHeight).Radius(theme.RadiusPill), hoverGlassMaterial{glass: glass.Glass{Tint: g.CapsuleTint}, lift: g.CapsuleHoverLift, rim: g.CapsuleHoverRim, soft: soft}, ui.Transparent, pal.Menu, g.MenuBG)
	return applyThemeShadows(el, g.CapsuleShadows)
}

func glassControlBackground(g theme.GlassColors, hovered, pressed, active bool) ui.Color {
	switch {
	case active || pressed:
		return g.CapsuleActiveBG
	case hovered:
		return g.ControlHoverBG
	default:
		return g.ControlBG
	}
}

func glassGhostBackground(g theme.GlassColors, hovered, pressed, active bool) ui.Color {
	if !hovered && !pressed && !active {
		return ui.Transparent
	}
	if pressed || active {
		return g.CapsuleActiveBG
	}
	return g.MenuHoverBG
}

func applyGlassControlColors(el ui.Element, pal theme.Palette, prefs ui.Preferences, bg, border ui.Color) ui.Element {
	borderWidth := theme.GlassBorderWidth
	if theme.GlassUsesOpaqueSurface(prefs) {
		if bg.A > 0 {
			bg = bg.Over(pal.Card)
			bg.A = 255
		}
		if border.A > 0 {
			border = pal.GlassOutlineOn(bg)
			borderWidth = theme.GlassAccessibleBorderWidth
		}
	}
	// Transparent states leave the surrounding glass panel visible.
	if bg.A > 0 {
		el.Background(bg)
	}
	if border.A > 0 {
		el.Border(borderWidth, border)
	}
	return el
}

func glassControlFocus(el ui.Element, pal theme.Palette, bg ui.Color) ui.Element {
	return el.FocusRing(true).FocusRingOffset(-theme.Space2).FocusRingColor(pal.GlassTextColor(pal.Accent, bg))
}

func glassToneBackground(tone ui.Color, hovered, pressed bool) ui.Color {
	switch {
	case pressed:
		return tone.Alpha(0.22)
	case hovered:
		return tone.Alpha(0.16)
	default:
		return tone.Alpha(0.11)
	}
}

// GlassControlSurface styles a pill control on a sidebar or panel slab.
func GlassControlSurface(el ui.Element, hovered, pressed, active bool) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	bg := glassControlBackground(g, hovered, pressed, active)
	glassSurfaceFill(el.Radius(theme.RadiusPill), nil, bg, bg.Over(pal.Sidebar)).
		Border(theme.GlassBorderWidth, g.ControlBorder)
	glassControlFocus(el, pal, bg)
	if g.ControlTopHighlight.A > 0 {
		el.InsetShadow(0, 1, 0, 0, g.ControlTopHighlight)
	}
	return el
}

// GlassBareControlSurface is GlassControlSurface without its outline: a soft
// fill (or none, when ghost) that only lights up on hover and press. Under
// Reduce Transparency / Increase Contrast, glassSurfaceFill paints a solid
// control fill and accessible outline even when ghost is idle.
func GlassBareControlSurface(el ui.Element, hovered, pressed, active, ghost bool) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	solidBG := glassControlBackground(g, hovered, pressed, active)
	bg := solidBG
	if ghost {
		bg = glassGhostBackground(g, hovered, pressed, active)
	}
	glassSurfaceFill(el.Radius(theme.RadiusPill), nil, bg, solidBG.Over(pal.Sidebar))
	glassControlFocus(el, pal, bg)
	return el
}

// GlassModalSurface is the compatibility wrapper for floating modal dialogs.
func GlassModalSurface(el ui.Element) ui.Element {
	return FloatingSurface(el, FloatingModal)
}

// GlassMenuSurface is the compatibility wrapper for floating menus and popovers.
func GlassMenuSurface(el ui.Element) ui.Element {
	return FloatingSurface(el, FloatingMenu)
}

// GlassAIInputSurface styles the AI composer box as a Scheme C 18px glass card.
func GlassAIInputSurface(el ui.Element, focused bool) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	bd := g.AIInputBorder
	if focused {
		bd = g.AIInputFocusBorder
	}
	glassSurfaceFill(el.Radius(theme.RadiusSlab), glass.Blur{Radius: g.ModalBlurRadius}, g.AIInputBG, g.AIInputBG.Over(pal.Card)).
		Border(theme.GlassBorderWidth, bd)
	if g.AIInputTopHighlight.A > 0 {
		el.InsetShadow(0, 1, 0, 0, g.AIInputTopHighlight)
	}
	return applyThemeShadows(el, g.CapsuleShadows)
}

// GlassUserBubbleSurface styles an AI user message bubble on a glass slab.
func GlassUserBubbleSurface(el ui.Element) ui.Element {
	g := theme.Ocean().Glass(false)
	el.Radius(theme.RadiusSlab).Background(g.AIUserBubbleBG)
	if g.AIUserBubbleHighlight.A > 0 {
		el.InsetShadow(0, 1, 0, 0, g.AIUserBubbleHighlight)
	}
	return el
}

// GlassListSelectedSurface highlights a selected row inside a glass slab.
func GlassListSelectedSurface(el ui.Element) ui.Element {
	pal := theme.Ocean()
	g := pal.Glass(false)
	return glassSurfaceFill(el.Radius(MenuPx(theme.RadiusListG)), nil, g.ListSelectedBG, g.ListSelectedBG.Over(pal.Sidebar)).
		Border(theme.GlassBorderWidth, g.ListSelectedBorder)
}

// GlassListRowSurface paints a selectable row on the Liquid Glass shell: the
// selected capsule, or a hover wash, on the list radius. Every state keeps the
// same hairline border width, so a row's content never shifts as the selection
// moves. A row whose selection is drawn by SlidingSelectionPill passes selected
// false.
func GlassListRowSurface(el ui.Element, selected, hovered bool) ui.Element {
	if selected {
		return GlassListSelectedSurface(el)
	}
	el.Radius(MenuPx(theme.RadiusListG)).Border(theme.GlassBorderWidth, ui.Transparent)
	if hovered {
		el.Background(theme.Ocean().Glass(false).MenuHoverBG)
	}
	return el
}

// ListRowSurface paints a selectable row (list item, nav entry, picker option)
// for its state on either shell: GlassListRowSurface on Liquid Glass, and the
// palette's Selected and Hover fills on the classic solid shell. Rows whose
// classic look differs call GlassListRowSurface for the glass half only.
func ListRowSurface(el ui.Element, selected, hovered bool) ui.Element {
	if theme.GlassShellEnabled() {
		return GlassListRowSurface(el, selected, hovered)
	}
	pal := theme.Ocean()
	switch {
	case selected:
		el.Background(pal.Selected)
	case hovered:
		el.Background(pal.Hover)
	}
	return el
}

// ChoiceRowSurface paints a pickable option row (question options, approval
// choices, snapshot lists) with its press feedback: on the classic shell the
// selected row keeps a hairline ring, on Liquid Glass it is the list capsule.
func ChoiceRowSurface(el ui.Element, selected, hovered, pressed, disabled bool) ui.Element {
	if theme.GlassShellEnabled() {
		GlassListRowSurface(el, selected || pressed, hovered)
	} else {
		pal := theme.Ocean()
		bg, bd := ui.Transparent, ui.Transparent
		switch {
		case selected:
			bg, bd = pal.Selected, pal.SelectedBorder
		case pressed:
			bg = pal.Selected
		case hovered:
			bg = pal.Hover
		}
		AnimateSurfaceColors(el, bg, bd, true)
	}
	TactileCard(el, hovered, pressed, selected, disabled)
	return el
}

// SlidesSelection reports whether a selected list row should draw
// SlidingSelectionPill instead of GlassListSelectedSurface: not with the
// opaque surfaces of Reduce Transparency or Increase Contrast.
func SlidesSelection(c *ui.Context) bool {
	return theme.GlassShellEnabled() && !theme.GlassUsesOpaqueSurface(c.Preferences())
}

// SlidingSelectionPill paints the selected-row capsule as an absolute ZIndex(-1)
// overlay; callers MUST place it as the row's last child so mounting/unmounting
// it never shifts earlier sibling indices. Rows sharing match pass the capsule
// between them, so it slides from the old selection to the new one, as the
// Finder sidebar's does. A list synchronized with another animation can opt into
// the same timing.
func SlidingSelectionPill(c *ui.Context, match any, timing ...*ui.Animation) ui.Element {
	g := theme.Ocean().Glass(false)
	t := SelectionPillTransition(match)
	if len(timing) != 0 && timing[0] != nil && t.Animation != nil {
		t.Animation = timing[0]
	}
	return ui.Box(c.Key("selection-pill")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
		Radius(MenuPx(theme.RadiusListG)).Background(g.ListSelectedBG).Border(theme.GlassBorderWidth, g.ListSelectedBorder).
		IgnoreInput(true).ZIndex(-1).Transition(t)
}

// GroupCardSurface styles el as a Liquid Glass grouped block: one solid card per
// group of related rows, floating on the page ground with theme.GlassGroupGap
// between neighbours so the ground shows through as breathing room. Content
// stays solid (glass is reserved for floating layers); callers set padding.
// In classic solid shell mode it is a no-op.
func GroupCardSurface(el ui.Element) ui.Element {
	if !theme.GlassShellEnabled() {
		return el
	}
	g := theme.Ocean().Glass(false)
	el.Radius(theme.RadiusMenuG).Background(g.SettingsCardBG).Border(0.5, g.SettingsCardBorder)
	return el
}

// GlassTopScrollEdge returns a soft macOS-style scroll edge overlay element that
// fades scrolling paper content gently underneath floating titlebar capsules.
func GlassTopScrollEdge(c *ui.Context, key string, bg ui.Color) ui.Element {
	return ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).
		Height(theme.GlassTopOverlayClear + theme.Space8).
		ZIndex(4).
		IgnoreInput(true).
		Material(glass.ScrollEdge{Background: bg})
}

// GlassBottomScrollEdge returns a soft macOS-style scroll edge overlay element
// that fades scrolling content gently above a floating bottom bar or footer.
func GlassBottomScrollEdge(c *ui.Context, key string, bg ui.Color, height float32) ui.Element {
	if height <= 0 {
		height = theme.GlassTopOverlayClear + theme.Space12
	}
	return ui.Box(c.Key(key)).Absolute().Left(0).Bottom(0).Right(0).
		Height(height).
		IgnoreInput(true).
		Material(glass.ScrollEdge{Bottom: true, Background: bg})
}

// Elevate applies the shared shadow stack for level to el.
func Elevate(el ui.Element, level theme.Elevation) ui.Element {
	for _, s := range theme.Ocean().Shadows(level) {
		el.Shadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	return el
}

// ElevateSubtle applies the lightest settings elevation tier (active sidebar
// rows, active segmented control thumb) to el.
func ElevateSubtle(el ui.Element) ui.Element {
	for _, s := range theme.Ocean().SettingsSubtleShadows() {
		el.Shadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	return el
}

// ApplyInputFocusHalo applies the soft 1px translucent accent focus border
// and subtle outer halo to a focused text input.
func ApplyInputFocusHalo(el ui.Element) ui.Element {
	for _, s := range theme.Ocean().InputFocusHalo() {
		el.Shadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	return el
}

// ApplyUIFontFeatures attaches theme.UIFontFeatures() (plus any extra tags such
// as "tnum") to el. When the combined feature list is empty it is a no-op so an
// empty call never wipes inherited features.
func ApplyUIFontFeatures(el ui.Element, extra ...string) ui.Element {
	base := theme.UIFontFeatures()
	if len(base) == 0 && len(extra) == 0 {
		return el
	}
	if len(extra) == 0 {
		el.FontFeatures(base...)
		return el
	}
	if len(base) == 0 {
		el.FontFeatures(extra...)
		return el
	}
	merged := make([]string, 0, len(base)+len(extra))
	merged = append(merged, base...)
	merged = append(merged, extra...)
	el.FontFeatures(merged...)
	return el
}

// ElevateLightboxPopover applies the dark lightbox popover shadows to el.
func ElevateLightboxPopover(el ui.Element) ui.Element {
	for _, s := range theme.Ocean().LightboxPopoverShadows() {
		el.Shadow(s.X, s.Y, s.Blur, s.Spread, s.Color)
	}
	return el
}

// CardSurface styles el as an Ocean Paper card surface (14px subtle-bordered card
// in Liquid Glass mode, borderless card in classic solid mode).
func CardSurface(el ui.Element) ui.Element {
	pal := theme.Ocean()
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		el.Padding(theme.CardPadY, theme.CardPadX, theme.CardPadY, theme.CardPadX).Gap(theme.CardGap).
			Radius(theme.RadiusMenuG).Background(g.SettingsCardBG).Border(0.5, g.SettingsCardBorder)
		return el
	}
	el.Padding(theme.CardPadY, theme.CardPadX, theme.CardPadY, theme.CardPadX).Gap(theme.CardGap).
		Radius(theme.RadiusLG).Background(pal.Card)
	return el
}

// Card renders a full-width card column holding children.
func Card(c *ui.Context, children func()) ui.Element {
	return CardSurface(ui.Column(c).FillWidth().MinWidth(0)).Children(children)
}

// PopoverSurface styles el as a floating popover (link card, image menu,
// comment composer): frosted glass menu in Liquid Glass mode, solid card in solid mode.
func PopoverSurface(el ui.Element) ui.Element {
	el.Transition(PopupTransition())
	ApplyUIFontFeatures(el)
	return FloatingSurface(el, FloatingPopover)
}

// FocusedPopoverSurface styles el as a focused floating input popover.
func FocusedPopoverSurface(el ui.Element) ui.Element {
	el.Transition(PopupTransition())
	ApplyUIFontFeatures(el)
	return FloatingSurface(el, FloatingPopover)
}
