package ui

import (
	"math"
	"runtime"
	"testing"
	"time"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Scheme A uses short ease-out transitions with immediate state colors.
var (
	motionEase     = ui.CubicBezier(0.2, 0.8, 0.25, 1)
	treeDrawerEase = ui.CubicBezier(0.22, 1, 0.36, 1)

	// Shared scalar presets for controls and panel layout.
	SpringTactile = ui.Animation{Duration: 100 * time.Millisecond, Ease: motionEase}
	SpringPanel   = ui.Animation{Duration: 150 * time.Millisecond, Ease: motionEase}
	jumpScroll    = ui.Animation{Duration: 160 * time.Millisecond, Ease: motionEase}

	// Sidebar tree damped-drawer presets (Scheme A: smooth open, crisp close).
	TreeDrawerOpen  = ui.Animation{Duration: 220 * time.Millisecond, Ease: treeDrawerEase}
	TreeDrawerClose = ui.Animation{Duration: 150 * time.Millisecond, Ease: treeDrawerEase}
	TreeChevronAnim = ui.Animation{Duration: 180 * time.Millisecond, Ease: treeDrawerEase}

	// A titlebar capsule swapping its content: unhurried in, a little quicker out.
	capsuleMorphIn  = ui.Animation{Duration: 260 * time.Millisecond, Ease: treeDrawerEase}
	capsuleMorphOut = ui.Animation{Duration: 200 * time.Millisecond, Ease: treeDrawerEase}

	// FadeColor is used where the moving indicator itself also changes tint.
	FadeColor = ui.Animation{
		Duration:  80 * time.Millisecond,
		Ease:      motionEase,
		Oklab:     true,
		NonMotion: true,
	}

	// FadeTail swaps the end of a line for a button, as a tab's title for its close button.
	FadeTail = ui.Animation{Duration: 140 * time.Millisecond, Ease: motionEase, NonMotion: true}

	// HeroSurfaceFade smoothly blends showcase card gradients and ambient glows
	// across featured carousel slides in Oklab space.
	HeroSurfaceFade = ui.Animation{
		Duration:  380 * time.Millisecond,
		Ease:      treeDrawerEase,
		Oklab:     true,
		NonMotion: true,
	}

	dockOpenAnim, dockCloseAnim = nativeDockAnimations(runtime.GOOS)
)

func nativeDockAnimations(goos string) (open, close ui.Animation) {
	switch goos {
	case "darwin":
		// Core Animation default curve (NSSplitView sidebar collapse).
		ease := ui.CubicBezier(0.25, 0.1, 0.25, 1)
		return ui.Animation{Duration: 250 * time.Millisecond, Ease: ease},
			ui.Animation{Duration: 200 * time.Millisecond, Ease: ease}
	case "windows":
		// Fluent 2 accelerate/decelerate curves.
		return ui.Animation{Duration: 250 * time.Millisecond, Ease: ui.CubicBezier(0, 0, 0, 1)},
			ui.Animation{Duration: 167 * time.Millisecond, Ease: ui.CubicBezier(0.7, 0, 1, 0.5)}
	default:
		// libadwaita adw_spring_params_new(1, 0.5, 500) critically damped spring.
		spring := ui.Animation{Spring: ui.SpringOptions{Mass: 0.5, Stiffness: 500, Damping: 31.6227766}}
		return spring, spring
	}
}

// DockAnimation returns the OS-native open or close animation for docked panels.
func DockAnimation(open bool) ui.Animation {
	if open {
		return dockOpenAnim
	}
	return dockCloseAnim
}

// DockRevealTo animates a docked panel's 0–1 reveal progress using the
// OS-native open/close curve, snapping immediately under tests.
func DockRevealTo(el ui.Element, key string, open bool) float32 {
	target := float32(0)
	if open {
		target = 1
	}
	if testing.Testing() {
		return target
	}
	return el.AnimateTo(key, target, DockAnimation(open))
}

// AIDockMorphTransition is a lightweight no-op transition for the docked AI
// panel: open/close motion is driven by DockPanel, while fullscreen switching
// cross-fades the workspace shell as a single GPU-composited layer so long
// chat streams never relayout every frame.
func AIDockMorphTransition() ui.ElementTransition {
	return ui.ElementTransition{Duration: -1}
}

// StageCrossfadeTransition keeps both stages at their final size. Scaling
// the whole AI surface forces transformed shadow and glyph rasterization.
func StageCrossfadeTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     160 * time.Millisecond,
		Ease:         treeDrawerEase,
		ExitDuration: 120 * time.Millisecond,
		ExitEase:     treeDrawerEase,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0.02},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// TreeDrawerProgress animates a sidebar folder drawer between 0 (collapsed) and
// 1 (expanded), snapping immediately during tests.
func TreeDrawerProgress(el ui.Element, key string, expanded bool) (float32, bool) {
	target := float32(0)
	anim := TreeDrawerClose
	if expanded {
		target = 1
		anim = TreeDrawerOpen
	}
	if testing.Testing() {
		return target, true
	}
	p := el.AnimateTo(key, target, anim)
	settled := el.Settled(key)
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	if settled || almostZero(p-target, 0.001) {
		return target, true
	}
	return p, false
}

// JumpScrollAnimation returns the scroll animation for in-document jumps,
// snapping immediately during tests or initial tab mount when smooth is false.
func JumpScrollAnimation(smooth bool) *ui.Animation {
	if !smooth || testing.Testing() {
		return nil
	}
	return &jumpScroll
}

func almostZero(v, eps float32) bool {
	return float32(math.Abs(float64(v))) <= eps
}

// TactileButton and TactileCard give controls a small press response.
func TactileButton(el ui.Element, _ bool, pressed, disabled bool) ui.Element {
	return pressScale(el, pressed && !disabled, 0.98)
}

func TactileCard(el ui.Element, _ bool, pressed, _, disabled bool) ui.Element {
	return pressScale(el, pressed && !disabled, 0.99)
}

func pressScale(el ui.Element, pressed bool, pressedScale float32) ui.Element {
	if testing.Testing() {
		return el
	}
	target := float32(1)
	if pressed {
		target = pressedScale
	}
	return el.AnimatePose(ui.Pose{Scale: target}, SpringTactile)
}

// AnimateSurfaceColors applies the current interaction state during the same frame.
func AnimateSurfaceColors(el ui.Element, bg, border ui.Color, hasBorder bool) ui.Element {
	if bg.A > 0 {
		el.Background(bg)
	}
	if hasBorder {
		el.Border(1, border)
	}
	return el
}

// DockedPanelTransition animates docked side rails inside a surface (Export Options,
// Outline Rail) opening and collapsing shut while leaving drag resizing lag-free.
// The shell's file tree and AI panel use DockPanel, which moves the layout itself.
func DockedPanelTransition(fromRight bool) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	dx := float32(-8)
	if fromRight {
		dx = 8
	}
	return ui.ElementTransition{
		Animation:    &SpringPanel,
		ExitDuration: 110 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Enter:        &ui.Motion{Collapse: true, X: dx, Opacity: 0.02},
		Exit:         &ui.Motion{Collapse: true, X: dx, Opacity: 0},
	}
}

// PanelContentSwapTransition cross-fades what a persistent panel shows (the
// file tree and the settings navigation inside the docked sidebar slot)
// without moving or resizing the slot itself.
func PanelContentSwapTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     120 * time.Millisecond,
		Ease:         motionEase,
		ExitDuration: 90 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0.02},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// FloatingDrawerTransition animates the narrow-viewport floating sidebar drawer
// with a brief slide from the leading edge.
func FloatingDrawerTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Animation:    &SpringPanel,
		ExitDuration: 110 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{X: -12, Opacity: 0.02},
		Exit:         &ui.Motion{X: -12, Opacity: 0},
	}
}

// EdgeFloatCardTransition slides the floating Sidebar and AI cards from their edge.
func EdgeFloatCardTransition(fromRight bool) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	dx := float32(-8)
	if fromRight {
		dx = 8
	}
	return ui.ElementTransition{
		Animation:    &SpringPanel,
		ExitDuration: 110 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{X: dx, Opacity: 0.02},
		Exit:         &ui.Motion{X: dx, Opacity: 0},
	}
}

// SettingsDrawerGenieTransition pulls the narrow Settings floating navigation
// card toward the top-left sidebar toggle on exit (designs/settings-narrow-float
// Scheme A), pairing with TransformOrigin(0.10, 0) so the user's eye follows
// the collapse straight to the expand trigger.
func SettingsDrawerGenieTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     180 * time.Millisecond,
		Ease:         ui.CubicBezier(0.22, 1, 0.36, 1),
		ExitDuration: 240 * time.Millisecond,
		ExitEase:     ui.CubicBezier(0.32, 0, 0.2, 1),
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{X: -12, Y: -10, Scale: 0.92, Opacity: 0.02},
		Exit:         &ui.Motion{X: -18, Y: -22, Scale: 0.16, Opacity: 0},
	}
}

// SpringPanelTo animates a layout scalar (such as handle-safe editor insets)
// smoothly on SpringPanel, snapping immediately under tests or once settled.
func SpringPanelTo(el ui.Element, key string, target float32) float32 {
	if testing.Testing() {
		return target
	}
	v := el.AnimateTo(key, target, SpringPanel)
	if el.Settled(key) || almostZero(v-target, 0.05) {
		return target
	}
	return v
}

// ScrimFadeTransition fades modal and drawer backdrop scrims in and out cleanly.
func ScrimFadeTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     120 * time.Millisecond,
		ExitDuration: 100 * time.Millisecond,
		Ease:         motionEase,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0.02},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// CascadeRowTransition reveals a row with a light staggered delay by index.
func CascadeRowTransition(idx int) ui.ElementTransition {
	return rowRevealTransition(idx, true)
}

// TreeRevealTransition reveals expanded tree rows with a light staggered delay.
func TreeRevealTransition(idx int) ui.ElementTransition {
	return rowRevealTransition(idx, true)
}

// CascadeItemTransition reveals an item with a light staggered delay without collapsing its layout slot.
func CascadeItemTransition(idx int, _ bool) ui.ElementTransition {
	return rowRevealTransition(idx, false)
}

func rowRevealTransition(idx int, collapse bool) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	if idx < 0 {
		idx = 0
	} else if idx > 8 {
		idx = 8
	}
	anim := ui.Animation{
		Duration: 120 * time.Millisecond,
		Ease:     motionEase,
		Delay:    time.Duration(idx) * 16 * time.Millisecond,
	}
	return ui.ElementTransition{
		Animation:    &anim,
		ExitDuration: 70 * time.Millisecond,
		ExitEase:     motionEase,
		ExitDelay:    -1,
		Position:     true,
		Enter:        &ui.Motion{Opacity: 0.01, Collapse: collapse},
		Exit:         &ui.Motion{Opacity: 0, Collapse: collapse},
	}
}

// SurfaceStageTransition uses a small rise when switching primary views.
func SurfaceStageTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Animation:    &SpringPanel,
		ExitDuration: 100 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Enter:        &ui.Motion{Y: 3, Opacity: 0.15},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// ModalSpringTransition gives centered and top-anchored dialogs a short entrance.
func ModalSpringTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Animation:    &SpringPanel,
		ExitDuration: 100 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{Y: -4, Scale: 0.98, Opacity: 0.01},
		Exit:         &ui.Motion{Y: -3, Scale: 0.99, Opacity: 0},
	}
}

// popoverOpenAnim is a smooth ease-out curve for anchored menus and popovers
// without spring overshoot that would jitter 0.5px borders and 1px dividers.
var popoverOpenAnim = ui.Animation{Duration: 180 * time.Millisecond, Ease: treeDrawerEase}

// menuHoverMatch is the identity the hover pill of a menu row shares with the
// pill of the row hovered a frame before, so it slides from there.
type menuHoverMatch struct{}

type scopedMenuHoverMatch struct{ scope string }

var hoverSlideAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond}}

// MenuHoverPillTransition slides a menu's hover highlight from the row the
// pointer or keyboard left to the one it reached, as macOS 26 menus do; with
// nothing to slide from it fades in.
func MenuHoverPillTransition() ui.ElementTransition {
	return MenuHoverPillTransitionFor("")
}

// MenuHoverPillTransitionFor scopes the hover pill match identity so sibling or
// nested menus open at the same time do not slide the pill across menus.
func MenuHoverPillTransitionFor(scope string) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	var match any = menuHoverMatch{}
	if scope != "" {
		match = scopedMenuHoverMatch{scope: scope}
	}
	return ui.ElementTransition{
		Match:        match,
		Colors:       true,
		Animation:    &hoverSlideAnim,
		ExitDuration: -1, // the old pill vanishes at once so a slide leaves no trail
		ExitEase:     motionEase,
		Enter:        &ui.Motion{Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// SelectionPillTransition slides a list's selection capsule to the newly
// selected row along the rows sharing match; with none to slide from it fades in.
func SelectionPillTransition(match any) ui.ElementTransition {
	t := MenuHoverPillTransition()
	if t.Duration < 0 {
		return t
	}
	t.Match = match
	t.Animation = &selectionSlideAnim
	return t
}

var selectionSlideAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.08}}

// PopoverSpringTransition animates anchored menus, Model Deck, Font Picker, and toolbars
// with a smooth scale-and-fade bloom without offscreen blur passes.
func PopoverSpringTransition() ui.ElementTransition {
	return PopoverSpringTransitionDir(0, -5)
}

// PopoverSpringTransitionDir animates a popover entering from offset (dx, dy)
// and retreating halfway on exit, snapping immediately under tests.
func PopoverSpringTransitionDir(dx, dy float32) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Animation:    &popoverOpenAnim,
		ExitDuration: 120 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{X: dx, Y: dy, Scale: 0.96, Opacity: 0.01, Flip: true},
		Exit:         &ui.Motion{X: dx * 0.5, Y: dy * 0.5, Scale: 0.98, Opacity: 0, Flip: true},
	}
}

// PopoverTransitionForPlacement returns the directional popover transition
// matching a resolved anchor placement.
func PopoverTransitionForPlacement(p ResolvedPlacement) ui.ElementTransition {
	return PopoverSpringTransitionDir(p.EnterX, p.EnterY)
}

// TooltipFadeTransition fades tooltips cleanly in and out.
func TooltipFadeTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     100 * time.Millisecond,
		ExitDuration: 90 * time.Millisecond,
		Ease:         motionEase,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0.01},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// OutlinePopoverTransition blooms the outline card/panel smoothly
// from its left-hand rail origin without vertical jump or overshoot.
func OutlinePopoverTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Animation:    &SpringPanel,
		ExitDuration: 90 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Shadows:      true,
		Enter:        &ui.Motion{X: -6, Opacity: 0.01},
		Exit:         &ui.Motion{X: -4, Opacity: 0},
	}
}

// ToastBannerTransition leaves the toolbar stationary. Only cards move.
func ToastBannerTransition(detail, reduceMotion bool) ui.ElementTransition {
	if testing.Testing() || reduceMotion {
		return ui.ElementTransition{Duration: -1}
	}
	duration := 140 * time.Millisecond
	enter := ui.Motion{Opacity: 0.01, Scale: 1}
	if detail {
		duration = 180 * time.Millisecond
		enter.Y = -theme.Space4
	}
	return ui.ElementTransition{
		Animation:    &ui.Animation{Duration: duration, Ease: motionEase},
		ExitDuration: 100 * time.Millisecond,
		ExitEase:     motionEase,
		Enter:        &enter,
		Exit:         &ui.Motion{Opacity: 0, Scale: 1},
	}
}

// GutterHandleTransition shows per-row editor affordances (block handles, the
// trailing add button) without overshoot, entering no slower than it leaves:
// a pointer that leaves and returns mid-animation resumes from the leaving copy
// instead of replaying the whole entrance.
func GutterHandleTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     100 * time.Millisecond,
		Ease:         motionEase,
		ExitDuration: 100 * time.Millisecond,
		ExitEase:     motionEase,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0.02},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// LiveStepSwapTransition swaps the live step line of an AI run: the new step rises in
// from below while the old one lifts away, quick enough to follow bursts of steps.
func LiveStepSwapTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     220 * time.Millisecond,
		Ease:         motionEase,
		ExitDuration: 180 * time.Millisecond,
		ExitEase:     motionEase,
		ExitDelay:    -1,
		Position:     true,
		Enter:        &ui.Motion{Y: 14, Opacity: 0},
		Exit:         &ui.Motion{Y: -14, Opacity: 0},
	}
}

// LiveTrailItemTransition pops a finished-step icon or a reference chip into place.
func LiveTrailItemTransition() ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		Duration:     200 * time.Millisecond,
		Ease:         motionEase,
		ExitDuration: 100 * time.Millisecond,
		Position:     true,
		Enter:        &ui.Motion{Scale: 0.7, Opacity: 0},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// RevealTo animates a 0–1 reveal progress toward target with the panel motion,
// jumping straight to it under tests.
func RevealTo(el ui.Element, key string, target float32) float32 {
	if testing.Testing() {
		return target
	}
	return el.AnimateTo(key, target, SpringPanel)
}

// CapsuleMorphTo animates a titlebar capsule swapping its content: 0 is the
// resting content, 1 the one taking over. It returns exactly 0 or 1 at rest,
// under tests and when the desktop asks for less motion.
func CapsuleMorphTo(el ui.Element, on bool) float32 {
	target, motion := float32(0), capsuleMorphOut
	if on {
		target, motion = 1, capsuleMorphIn
	}
	if testing.Testing() {
		return target
	}
	t := el.AnimateTo("capsule-morph", target, motion)
	if el.Settled("capsule-morph") {
		return target
	}
	return min(1, max(0, t))
}

// SpringTo animates a scalar toward target with the control motion, jumping
// straight to it under tests.
func SpringTo(el ui.Element, key string, target float32) float32 {
	if testing.Testing() {
		return target
	}
	return el.AnimateTo(key, target, SpringTactile)
}

// ResizeHandleTransition fades an image resize grip in and out, on hover or
// when the picture is selected. Position and size stay with the picture:
// only color and the short enter/exit motion run.
func ResizeHandleTransition(inward float32) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	return ui.ElementTransition{
		// Keep position and height tied to the image during resize.
		Colors:       true,
		Duration:     90 * time.Millisecond,
		Ease:         motionEase,
		ExitDuration: 70 * time.Millisecond,
		Enter:        &ui.Motion{X: min(max(inward, -3), 3), Opacity: 0.3},
		Exit:         &ui.Motion{Opacity: 0},
	}
}

// CarouselSlideExit returns the directional exit motion for a carousel slide
// leaving its host card. Pair with Element.ChildExit on the slide container.
func CarouselSlideExit(dir int) ui.Motion {
	d := float32(1)
	if dir < 0 {
		d = -1
	}
	return ui.Motion{X: -40 * d, Opacity: 0, Scale: 0.985}
}

// CarouselSlideTransition slides and cross-fades a featured carousel slide
// along the navigation direction (dir >= 0 forward, dir < 0 backward).
func CarouselSlideTransition(dir int) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	d := float32(1)
	if dir < 0 {
		d = -1
	}
	exit := CarouselSlideExit(dir)
	return ui.ElementTransition{
		Duration:     360 * time.Millisecond,
		Ease:         treeDrawerEase,
		ExitDuration: 240 * time.Millisecond,
		ExitEase:     ui.CubicBezier(0.32, 0, 0.2, 1),
		Colors:       true,
		Enter:        &ui.Motion{X: 48 * d, Opacity: 0.01, Scale: 0.985},
		Exit:         &exit,
	}
}

// CarouselArtParallaxTransition adds subtle horizontal depth to a carousel
// slide's illustration as it enters alongside the copy column.
func CarouselArtParallaxTransition(dir int) ui.ElementTransition {
	if testing.Testing() {
		return ui.ElementTransition{Duration: -1}
	}
	d := float32(1)
	if dir < 0 {
		d = -1
	}
	return ui.ElementTransition{
		Duration:     420 * time.Millisecond,
		Ease:         treeDrawerEase,
		ExitDuration: 240 * time.Millisecond,
		ExitEase:     ui.CubicBezier(0.32, 0, 0.2, 1),
		Enter:        &ui.Motion{X: 22 * d, Scale: 0.96, Opacity: 0.01},
		Exit:         &ui.Motion{X: -22 * d, Scale: 0.96, Opacity: 0},
	}
}
