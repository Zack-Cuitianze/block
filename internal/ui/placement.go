package ui

import (
	"math"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	DefaultMargin     = theme.PopoverMargin
	DefaultGap        = theme.PopoverGap
	DefaultCascadeGap = theme.SubmenuGap
	MinScrollHeight   float32 = 80
)

type AlignXKind uint8

const (
	AlignLeft AlignXKind = iota
	AlignPinLeft
	AlignRight
	AlignCenter
	AlignCascadeRight
)

type AlignX struct {
	Kind       AlignXKind
	CascadeGap float32
}

func CascadeRight(gap float32) AlignX {
	if gap <= 0 {
		gap = MenuPx(DefaultCascadeGap)
	}
	return AlignX{Kind: AlignCascadeRight, CascadeGap: gap}
}

func CascadeRightDefault() AlignX {
	return CascadeRight(0)
}

// PlacementSpec mirrors thinkly-fast/src/ui/placement.rs 1:1 for intelligent
// viewport-aware floating menu, toolbar, link card, and cascading submenu placement.
type PlacementSpec struct {
	Trigger       ui.Rect
	Viewport      *ui.Rect
	Gap           float32
	Margin        float32
	AlignX        AlignX
	ReserveHeight float32
	PreferAbove   bool
}

func PlaceBelow(trigger ui.Rect) PlacementSpec {
	return PlacementSpec{
		Trigger: trigger,
		Gap:     MenuPx(DefaultGap),
		Margin:  MenuPx(DefaultMargin),
		AlignX:  AlignX{Kind: AlignLeft},
	}
}

func PlaceAbove(trigger ui.Rect) PlacementSpec {
	s := PlaceBelow(trigger)
	s.PreferAbove = true
	return s
}

func PlaceAtPoint(x, y float32) PlacementSpec {
	s := PlaceBelow(ui.Rect{X: x, Y: y, W: 0, H: 0})
	s.Gap = MenuPx(theme.ContextMenuOffset)
	return s
}

// InCapsule expands Trigger vertically to the outer rim of an enclosing pill
// capsule (defaulting to theme.GlassCapsuleHeight) so menus opening above or
// below a button inside a capsule clear the capsule rim by the standard Gap.
func (s PlacementSpec) InCapsule(capsuleHeight ...float32) PlacementSpec {
	if s.Trigger.H <= 0 {
		return s
	}
	capH := theme.GlassCapsuleHeight
	if len(capsuleHeight) > 0 && capsuleHeight[0] > 0 {
		capH = capsuleHeight[0]
	}
	inset := max((MenuPx(capH)-s.Trigger.H)*0.5, 0)
	if inset > 0 {
		s.Trigger.Y -= inset
		s.Trigger.H += 2 * inset
	}
	return s
}

// InGlassCapsule applies InCapsule only when the Liquid Glass shell is active,
// for chrome toolbars that wrap controls in a glass capsule only in glass mode.
func (s PlacementSpec) InGlassCapsule(capsuleHeight ...float32) PlacementSpec {
	if !theme.GlassShellEnabled() {
		return s
	}
	return s.InCapsule(capsuleHeight...)
}

func (s PlacementSpec) WithViewport(vp ui.Rect) PlacementSpec {
	s.Viewport = &vp
	return s
}

func (s PlacementSpec) WithGap(gap float32) PlacementSpec {
	s.Gap = gap
	return s
}

func (s PlacementSpec) WithMargin(margin float32) PlacementSpec {
	s.Margin = margin
	return s
}

func (s PlacementSpec) WithAlignX(a AlignX) PlacementSpec {
	s.AlignX = a
	return s
}

func (s PlacementSpec) WithReserveHeight(h float32) PlacementSpec {
	s.ReserveHeight = h
	return s
}

func intersectRect(a, b ui.Rect) ui.Rect {
	x1 := max(a.X, b.X)
	y1 := max(a.Y, b.Y)
	x2 := min(a.X+a.W, b.X+b.W)
	y2 := min(a.Y+a.H, b.Y+b.H)
	if x2 < x1 {
		x2 = x1
	}
	if y2 < y1 {
		y2 = y1
	}
	return ui.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

func safeLimits(spec PlacementSpec, winW, winH float32) (minX, maxX, minY, maxY float32) {
	area := ui.Rect{X: 0, Y: 0, W: winW, H: winH}
	if spec.Viewport != nil && spec.Viewport.W > 0 && spec.Viewport.H > 0 {
		area = intersectRect(*spec.Viewport, area)
	}
	minX = area.X + spec.Margin
	maxX = max(area.X+area.W-spec.Margin, minX)
	minY = area.Y + spec.Margin
	maxY = max(area.Y+area.H-spec.Margin, minY)
	return
}

func verticalSpace(spec PlacementSpec, minY, maxY float32) (above, below float32) {
	above = spec.Trigger.Y - spec.Gap - minY
	below = maxY - (spec.Trigger.Y + spec.Trigger.H + spec.Gap)
	return
}

func placeAbove(spec PlacementSpec, spaceAbove, spaceBelow, needH float32) bool {
	if spec.PreferAbove {
		return spaceAbove >= needH || spaceAbove >= spaceBelow
	}
	return spaceBelow < needH && spaceAbove > spaceBelow
}

func fitAxis(raw, size, minV, maxV float32) float32 {
	room := max(maxV-minV, 0)
	if size >= room {
		return minV
	}
	return max(min(raw, maxV-size), minV)
}

func AvailableHeightForSpec(spec PlacementSpec, winW, winH, capH float32) float32 {
	_, _, minY, maxY := safeLimits(spec, winW, winH)
	room := max(maxY-minY, 0)
	pointAnchor := spec.Trigger.W <= 0 && spec.Trigger.H <= 0
	// Point-anchored context menus and right-cascading submenus are fitted across
	// the entire safe viewport height in ResolvePlacement, so they should expand
	// fully unless they exceed the viewport (or an explicit capH).
	if pointAnchor || spec.AlignX.Kind == AlignCascadeRight {
		if capH > 0 {
			return min(room, capH)
		}
		return room
	}
	spaceAbove, spaceBelow := verticalSpace(spec, minY, maxY)
	needH := capH
	if needH <= 0 || needH > room {
		needH = room
	}
	if spec.ReserveHeight > 0 && spec.ReserveHeight < needH {
		needH = spec.ReserveHeight
	}
	needH = min(needH, room)
	avail := spaceBelow
	if placeAbove(spec, spaceAbove, spaceBelow, needH) {
		avail = spaceAbove
	}
	avail = max(avail, 0)
	if capH > 0 {
		return min(avail, capH)
	}
	return avail
}

func MaxHeightForSpec(spec PlacementSpec, winW, winH, capH float32) float32 {
	_, _, minY, maxY := safeLimits(spec, winW, winH)
	room := max(maxY-minY, 0)
	minH := MenuPx(MinScrollHeight)
	if room < minH {
		minH = room
	}
	return max(AvailableHeightForSpec(spec, winW, winH, capH), minH)
}

// ResolvedPlacement holds the rounded top-left coordinate along with the
// transform origin and directional entrance offset derived from anchor layout.
type ResolvedPlacement struct {
	X, Y             float32
	OriginX, OriginY float32
	EnterX, EnterY   float32
	Above            bool
	FlippedX         bool
}

// ResolveOrigin computes the exact rounded top-left window coordinate (x, y)
// for a floating surface of size (menuW, menuH) inside (winW, winH).
func ResolveOrigin(spec PlacementSpec, menuW, menuH, winW, winH float32) (float32, float32) {
	p := ResolvePlacement(spec, menuW, menuH, winW, winH)
	return p.X, p.Y
}

// ResolvePlacement computes the rounded top-left coordinate, transform origin,
// and directional entrance offset for a floating surface of size (menuW, menuH).
func ResolvePlacement(spec PlacementSpec, menuW, menuH, winW, winH float32) ResolvedPlacement {
	minX, maxX, minY, maxY := safeLimits(spec, winW, winH)
	pointAnchor := spec.Trigger.W <= 0 && spec.Trigger.H <= 0
	left := spec.Trigger.X
	right := spec.Trigger.X + spec.Trigger.W - menuW
	fits := func(x float32) bool { return x >= minX && x+menuW <= maxX }

	var rawX float32
	switch spec.AlignX.Kind {
	case AlignLeft:
		if !pointAnchor && !fits(left) && fits(right) {
			rawX = right
		} else {
			rawX = left
		}
	case AlignPinLeft:
		rawX = left
	case AlignRight:
		if !pointAnchor && !fits(right) && fits(left) {
			rawX = left
		} else {
			rawX = right
		}
	case AlignCenter:
		rawX = spec.Trigger.X + spec.Trigger.W*0.5 - menuW*0.5
	case AlignCascadeRight:
		gap := spec.AlignX.CascadeGap
		if gap <= 0 {
			gap = MenuPx(DefaultCascadeGap)
		}
		rightX := spec.Trigger.X + spec.Trigger.W + gap
		if rightX+menuW <= maxX {
			rawX = rightX
		} else {
			leftX := spec.Trigger.X - gap - menuW
			if leftX >= minX {
				rawX = leftX
			} else {
				rawX = rightX
			}
		}
	}

	if spec.AlignX.Kind == AlignCascadeRight || pointAnchor {
		x := fitAxis(rawX, menuW, minX, maxX)
		var y float32
		if pointAnchor {
			y = fitAxis(spec.Trigger.Y+spec.Trigger.H+spec.Gap, menuH, minY, maxY)
		} else {
			y = fitAxis(spec.Trigger.Y, menuH, minY, maxY)
		}
		rx := float32(math.Round(float64(x)))
		ry := float32(math.Round(float64(y)))
		if spec.AlignX.Kind == AlignCascadeRight {
			flippedX := rawX < spec.Trigger.X
			enterDist := MenuPx(5)
			originX, enterX := float32(0), -enterDist
			if flippedX {
				originX, enterX = 1, enterDist
			}
			return ResolvedPlacement{
				X:        rx,
				Y:        ry,
				OriginX:  originX,
				OriginY:  0.12,
				EnterX:   enterX,
				EnterY:   0,
				FlippedX: flippedX,
			}
		}
		originX := float32(0)
		if x+menuW*0.5 < spec.Trigger.X {
			originX = 1
		}
		above := y+menuH*0.5 < spec.Trigger.Y
		enterDist := MenuPx(4)
		originY, enterY := float32(0), -enterDist
		if above {
			originY, enterY = 1, enterDist
		}
		return ResolvedPlacement{
			X:       rx,
			Y:       ry,
			OriginX: originX,
			OriginY: originY,
			EnterY:  enterY,
			Above:   above,
		}
	}

	x := fitAxis(rawX, menuW, minX, maxX)

	spaceAbove, spaceBelow := verticalSpace(spec, minY, maxY)
	roomY := max(maxY-minY, 0)
	needH := menuH
	if spec.ReserveHeight > needH {
		needH = spec.ReserveHeight
	}
	needH = min(needH, roomY)
	above := placeAbove(spec, spaceAbove, spaceBelow, needH)
	var idealY float32
	if above {
		idealY = spec.Trigger.Y - spec.Gap - menuH
	} else {
		idealY = spec.Trigger.Y + spec.Trigger.H + spec.Gap
	}
	y := fitAxis(idealY, menuH, minY, maxY)
	enterDist := MenuPx(5)
	originY, enterY := float32(0), -enterDist
	if above {
		originY, enterY = 1, enterDist
	}
	originX := float32(0.5)
	if menuW > 0 {
		cx := spec.Trigger.X + spec.Trigger.W*0.5
		originX = max(min((cx-x)/menuW, 0.94), 0.06)
	}
	return ResolvedPlacement{
		X:       float32(math.Round(float64(x))),
		Y:       float32(math.Round(float64(y))),
		OriginX: originX,
		OriginY: originY,
		EnterY:  enterY,
		Above:   above,
	}
}

// ApplyPlacementMotion sets the resolved transform origin and directional
// popover transition on el.
func ApplyPlacementMotion(el ui.Element, p ResolvedPlacement) ui.Element {
	return el.TransformOrigin(p.OriginX, p.OriginY).Transition(PopoverTransitionForPlacement(p))
}
