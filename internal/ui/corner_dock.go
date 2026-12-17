package ui

import (
	"math"
	"slices"
	"strings"
	"time"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	// CornerDockEditor anchors to the active editor/workspace pane's top-right corner.
	CornerDockEditor = "editor"
	// CornerDockWindow anchors to the full window's top-right corner.
	CornerDockWindow = "window"
)

const (
	// CornerDockOrderFindBar places find bars at the top of the corner dock.
	CornerDockOrderFindBar = 100
	// CornerDockOrderToast places global/plugin toasts below find bars.
	CornerDockOrderToast = 200
)

// CornerDockTopOffset is relative to the paper, whose glass toolbar already
// includes one shell gap on each side. Classic chrome sits outside the paper.
func CornerDockTopOffset(hasToolbar bool) float32 {
	if !theme.GlassShellEnabled() {
		return theme.FindBarTopOffset
	}
	if hasToolbar {
		return theme.GlassTopOverlayClear
	}
	return theme.GlassShellPad
}

// FindCapsuleMinInput is the resting query width when the rail has room.
const FindCapsuleMinInput float32 = 120

// FindCapsuleInputWidth shares the same resting width and input-method
// allowance between note and source queries.
func FindCapsuleInputWidth(c *ui.Context, query, compose string, composing bool, maxW float32) float32 {
	// Text still being composed by an input method is not in the query yet.
	textW, _ := c.MeasureText(0, ui.Span{Text: query + compose, Size: theme.FontBody})
	if composing && compose == "" {
		textW += theme.Space24 * 2
	}
	holdW, _ := c.MeasureText(0, ui.Span{Text: theme.Tr("查找…", "Find…"), Size: theme.FontBody})
	w := float32(math.Ceil(float64(max(textW, holdW)))) + theme.Space8
	// An empty or short query still gets a field wide enough to read as one.
	return min(max(w, min(FindCapsuleMinInput, maxW)), max(maxW, theme.Space24*2))
}

// FindCapsuleCountWidth uses the same tabular figures as the visible
// counter, so moving from one match to the next leaves the field in place.
func FindCapsuleCountWidth(c *ui.Context, text string) float32 {
	if text == "" {
		return 0
	}
	// Reserve enough digits for the last match, even while on the first.
	if _, total, ok := strings.Cut(text, " / "); ok {
		text = total + " / " + total
	}
	features := strings.Join(append(theme.UIFontFeatures(), "tnum"), ",")
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: theme.FontSmall, Features: features})
	return theme.Space8 + float32(math.Ceil(float64(w))) + theme.Space4
}

// FindCapsuleCount draws the count or the no-match / invalid-query message.
func FindCapsuleCount(c *ui.Context, text string, width float32, color ui.Color) {
	ui.Row(c.Key("find-count")).Width(width).Shrink(0).Padding(0, theme.Space4, 0, theme.Space8).
		AlignItems(ui.Center).Justify(ui.End).Children(func() {
		ApplyUIFontFeatures(ui.Text(c, text).FontSize(theme.FontSmall).TextColor(color).SingleLine(), "tnum")
	})
}

// FindBarHeight includes both borders and the optional second row in note and source views.
func FindBarHeight(replacing bool) float32 {
	h := theme.FindBarHeight
	if theme.GlassShellEnabled() {
		h += 2 * (theme.GlassBorderWidth - theme.FindBarBorderWidth)
	}
	if replacing {
		h += theme.HeightControl + theme.Space4
	}
	return h
}

// CornerDockPreview expands a compact top-right affordance on deliberate
// hover or keyboard focus. Its content stays inert until a button is pressed.
func CornerDockPreview(c *ui.Context, key string, width, height float32) (ui.Element, float32) {
	// Leave a strip for the titlebar tooltips that open just above.
	card := ui.Box(c.Key(key)).Shrink(0).Margin(theme.Space24, 0, 0, 0)
	FloatingSurface(card, FloatingPopover)
	hovered := ui.Local(card, "preview-hover", func() time.Time { return time.Time{} })
	expand := card.FocusWithin()
	if _, _, inside := card.PointerPosition(); inside {
		if hovered.IsZero() {
			*hovered = c.Now()
		}
		if remaining := 220*time.Millisecond - c.Now().Sub(*hovered); remaining > 0 {
			c.After(remaining)
		} else {
			expand = true
		}
	} else {
		*hovered = time.Time{}
	}
	var reveal float32
	if expand {
		reveal = 1
	}
	if !c.Preferences().ReduceMotion {
		reveal = min(max(RevealTo(card, "expand", reveal), 0), 1)
	}
	card.Size(theme.HeightControl+(width-theme.HeightControl)*reveal,
		theme.HeightControl+(height-theme.HeightControl)*reveal).Radius(theme.RadiusLG).Clip()
	return card, reveal
}

// CornerDockAnchor defines the top-right anchor and layout constraints for a corner dock.
type CornerDockAnchor struct {
	Top      float32
	Right    float32
	MaxWidth float32 // optional; <= 0 omits MaxWidth on the dock column
	Gap      float32 // optional; <= 0 defaults to theme.Space10
	Snap     bool    // true skips SpringPanelTo for Top/Right
}

// ToastWidthBounds returns the hug-content width range for a top-right toast
// card living in a column colW wide: max = clamp(colW*ratio, floor, ActionWidth),
// shrinking to colW minus narrow insets when the column cannot fit the floor;
// min = PillMinWidth (never above max). colW <= 0 falls back to ActionWidth.
func ToastWidthBounds(colW float32) (minW, maxW float32) {
	maxW = theme.ToastBannerActionWidth
	if colW > 0 {
		maxW = min(max(colW*theme.ToastBannerMaxRatio, theme.ToastBannerMaxFloor), theme.ToastBannerActionWidth)
		maxW = min(maxW, max(colW-2*theme.ToastBannerNarrowInset, 1))
	}
	minW = min(theme.ToastBannerPillMinWidth, maxW)
	return minW, maxW
}

// CornerDockItem is a single overlay item registered into a corner dock for the current frame.
type CornerDockItem struct {
	Key    string
	Order  int
	Render func(c *ui.Context)
	// UnderlayHeight reports the space used below the anchor after rendering,
	// before the previous frame's bounds catch up with a changed row count.
	UnderlayHeight func(top float32) float32
}

type cornerDockRegistryKey struct{}

type cornerDockSlot struct {
	anchor    CornerDockAnchor
	hasAnchor bool
	items     []CornerDockItem
	underH    float32 // height already drawn by RenderCornerDockUnderlay this frame
}

type cornerDockRegistry struct {
	hosted bool
	order  []string
	docks  map[string]*cornerDockSlot
}

func cornerDockReg(c *ui.Context) *cornerDockRegistry {
	if c == nil || !c.Root().Valid() {
		return nil
	}
	return ui.Local(c.Root(), cornerDockRegistryKey{}, func() cornerDockRegistry {
		return cornerDockRegistry{
			docks: make(map[string]*cornerDockSlot),
		}
	})
}

func (r *cornerDockRegistry) ensureSlot(dockID string) *cornerDockSlot {
	if r.docks == nil {
		r.docks = make(map[string]*cornerDockSlot)
	}
	slot, ok := r.docks[dockID]
	if !ok {
		slot = &cornerDockSlot{}
		r.docks[dockID] = slot
		r.order = append(r.order, dockID)
	}
	return slot
}

// BeginCornerDocks resets per-frame corner dock registrations and marks the
// current frame as host-managed so components defer rendering until RenderCornerDocks.
func BeginCornerDocks(c *ui.Context) {
	reg := cornerDockReg(c)
	if reg == nil {
		return
	}
	reg.hosted = true
	for _, slot := range reg.docks {
		slot.items = slot.items[:0]
		slot.hasAnchor = false
		slot.underH = 0
	}
}

// HasCornerDockHost reports whether BeginCornerDocks was called for the current frame.
func HasCornerDockHost(c *ui.Context) bool {
	reg := cornerDockReg(c)
	return reg != nil && reg.hosted
}

// SetCornerDockAnchor sets the top-right anchor for dockID in the current frame.
func SetCornerDockAnchor(c *ui.Context, dockID string, anchor CornerDockAnchor) {
	reg := cornerDockReg(c)
	if reg == nil || dockID == "" {
		return
	}
	slot := reg.ensureSlot(dockID)
	slot.anchor = anchor
	slot.hasAnchor = true
}

// CornerDockMaxWidth returns the anchor's configured MaxWidth for dockID in the
// current frame, or 0 if unset.
func CornerDockMaxWidth(c *ui.Context, dockID string) float32 {
	reg := cornerDockReg(c)
	if reg == nil || dockID == "" {
		return 0
	}
	slot := reg.docks[dockID]
	if slot == nil || !slot.hasAnchor {
		return 0
	}
	return slot.anchor.MaxWidth
}

// RegisterCornerDockItem queues an overlay item in dockID for the current frame.
// Items with the same non-empty Key replace any earlier registration in the same frame.
func RegisterCornerDockItem(c *ui.Context, dockID string, item CornerDockItem) {
	reg := cornerDockReg(c)
	if reg == nil || dockID == "" || item.Render == nil {
		return
	}
	slot := reg.ensureSlot(dockID)
	if item.Key != "" {
		for i := range slot.items {
			if slot.items[i].Key == item.Key {
				slot.items[i] = item
				return
			}
		}
	}
	slot.items = append(slot.items, item)
}

// RenderCornerDockUnderlay renders dockID's items ordered before toasts (find bars)
// right away, so chrome menus and modals drawn later in the frame cover them.
// Toasts stay queued for RenderCornerDocks, which keeps them stacked below.
// The dock's anchor must already be set.
func RenderCornerDockUnderlay(c *ui.Context, dockID string) {
	reg := cornerDockReg(c)
	if reg == nil {
		return
	}
	slot := reg.docks[dockID]
	if slot == nil {
		return
	}
	var under, rest []CornerDockItem
	for _, it := range slot.items {
		if it.Order < CornerDockOrderToast {
			under = append(under, it)
		} else {
			rest = append(rest, it)
		}
	}
	if len(under) == 0 {
		return
	}
	slot.items = append(slot.items[:0], rest...)
	slot.underH = renderCornerDockColumn(c, dockID+"-under", slot.anchor, under)
	if len(under) == 1 && under[0].UnderlayHeight != nil {
		slot.underH = under[0].UnderlayHeight(slot.anchor.Top)
	}
}

// RenderCornerDocks renders every corner dock that has registered items this frame,
// stacking items vertically from top to bottom by Order, then clears the frame queue.
func RenderCornerDocks(c *ui.Context) {
	reg := cornerDockReg(c)
	if reg == nil {
		return
	}
	defer func() {
		reg.hosted = false
		for _, slot := range reg.docks {
			slot.items = slot.items[:0]
			slot.hasAnchor = false
			slot.underH = 0
		}
	}()

	for _, dockID := range reg.order {
		slot := reg.docks[dockID]
		if slot == nil || len(slot.items) == 0 {
			continue
		}
		items := append([]CornerDockItem(nil), slot.items...)
		if h := slot.underH; h > 0 {
			items = append(items, CornerDockItem{
				Order: CornerDockOrderFindBar,
				Render: func(c *ui.Context) {
					ui.Box(c.Key("corner-dock-under-spacer")).Width(1).Height(h).Shrink(0).PassThrough()
				},
			})
		}
		renderCornerDockColumn(c, dockID, slot.anchor, items)
	}
}

// renderCornerDockColumn draws items top to bottom by Order at anchor and returns
// the column's laid-out height.
func renderCornerDockColumn(c *ui.Context, id string, anchor CornerDockAnchor, items []CornerDockItem) float32 {
	slices.SortStableFunc(items, func(a, b CornerDockItem) int {
		return a.Order - b.Order
	})
	gap := anchor.Gap
	if gap <= 0 {
		gap = theme.Space10
	}
	var height float32
	ui.Overlay(c, func() {
		col := ui.Column(c.Key("corner-dock-" + id)).Absolute()
		top := anchor.Top
		right := anchor.Right
		if !anchor.Snap {
			top = SpringPanelTo(col, "corner-dock-top-"+id, top)
			sprung := SpringPanelTo(col, "corner-dock-right-"+id, right)
			if strings.HasPrefix(id, CornerDockEditor) {
				// A right panel docking in narrows the editor pane: the column
				// may ease back out but never lag over the incoming panel.
				sprung = max(sprung, right)
			}
			right = sprung
		}
		col.Top(top).Right(right).Gap(gap).AlignItems(ui.End).PassThrough()
		if anchor.MaxWidth > 0 {
			col.MaxWidth(anchor.MaxWidth)
		}
		height = col.Bounds().H
		col.Children(func() {
			for _, it := range items {
				it.Render(c)
			}
		})
	})
	return height
}
