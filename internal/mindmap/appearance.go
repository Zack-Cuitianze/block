package mindmap

import (
	"time"

	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type appearance struct {
	layout LayoutMode
	look   mapLook
}

type appearancePanel struct {
	tab                int
	logicDir           LayoutMode
	lookScroll         ui.ScrollState
	hoverCard, preview appearance
	hoverStart         time.Time
	originalLayout     LayoutMode
	originalCamera     Camera
	originalCanvas     ui.Rect
	panelInset         float32
}

func appearanceLabel() string { return theme.Tr("布局与风格", "Layout & style") }

func (st *BlockState) restoreLayout() {
	mode := sheetLayout(st.Root, st.defaultLayout)
	if mode != st.Layout {
		st.Layout = mode
		st.refitMap()
	}
}

func (st *BlockState) displayLayout() LayoutMode {
	if st.popup == "looks" && st.preview.layout != "" {
		return st.preview.layout
	}
	return st.Layout
}

func (st *BlockState) refitMap() {
	st.fsCamAnimActive = false
	st.camGlide = camGlide{}
	st.zoomGlide = zoomGlide{}
	st.reflow.finish()
	st.AutoFitPending = true
	st.EnsureVisiblePending = false
}

func (st *BlockState) fitCanvas(b Bounds, w, h float32) Camera {
	if st.popup == "looks" {
		w -= st.panelInset
	}
	if st.Fullscreen {
		top := mindMapHeaderHeight() + theme.Space8
		if !st.selectionBarInHeader && st.SelectedID != 0 {
			top += theme.GlassCapsuleHeight + theme.Space8
		}
		cam := FitCamera(b, w, max(1, h-top-52), 28, 12)
		cam.Y -= top / cam.Scale
		return cam
	}
	return fitWorkspace(b, w, h)
}

func (st *BlockState) openLooks(anchor ui.Rect, cb Callbacks) {
	if cb.ReadOnly || st.Root == nil {
		return
	}
	if st.EditingID != 0 {
		st.finishEdit(true, cb)
	}
	st.resetTools()
	st.ExportMenuOpen = false
	st.anchor, st.popup = anchor, "looks"
	st.originalLayout, st.originalCamera = st.Layout, st.Camera
	st.originalCanvas = st.canvasRect
	if st.Layout == LayoutLeft || st.Layout == LayoutRight {
		st.logicDir = st.Layout
	}
	if st.logicDir == "" {
		st.logicDir = LayoutRight
	}
	st.lookScroll.Y = 0
}

func (st *BlockState) endAppearancePreview() {
	if st.originalLayout == "" {
		return
	}
	// Cancelled previews and style-only changes preserve a manually panned map.
	resized := st.originalCanvas.W != st.canvasRect.W || st.originalCanvas.H != st.canvasRect.H
	if st.Layout == st.originalLayout && st.originalCamera.Scale > 0 && !resized {
		st.Camera = st.originalCamera
		st.AutoFitPending = false
	} else {
		st.refitMap()
	}
	st.originalLayout, st.panelInset = "", 0
	st.preview, st.hoverCard = appearance{}, appearance{}
}

// ToggleLayout keeps the existing quick switch for the shortcut and block menu.
func (st *BlockState) ToggleLayout(cb Callbacks) {
	if st == nil {
		return
	}
	next := LayoutBoth
	if st.Layout == LayoutBoth {
		next = LayoutRight
	}
	if cb.ReadOnly {
		st.Layout = next
		st.refitMap()
		return
	}
	st.applyAppearance(appearance{next, sheetLook(st.Root)}, cb)
}

// A click is one history entry. Hover only changes layout/paint inputs, never
// document annotations, shared previews, or export state.
func (st *BlockState) applyAppearance(a appearance, cb Callbacks) bool {
	return st.applyAppearanceWith(a, cb, st.commitChange)
}

func (st *BlockState) applyAppearanceWith(a appearance, cb Callbacks, commit func(Callbacks)) bool {
	if cb.ReadOnly || st.Root == nil || !a.layout.Valid() {
		return false
	}
	changeLayout := a.layout != st.Layout
	changeLook := a.look != sheetLook(st.Root)
	if !changeLayout && !changeLook {
		return true
	}
	topics := Topics(st.Root)
	for _, n := range topics {
		if peer, ok := st.lockedByPeer(n.ID); ok {
			st.notifyNodeLocked(time.Now(), peer)
			return false
		}
	}
	st.pushUndo()
	for _, n := range topics {
		if changeLook {
			n.Decor.Look = a.look
		}
		if changeLayout {
			n.Decor.Layout = a.layout
		}
	}
	if changeLayout {
		st.Layout = a.layout
		if a.layout == LayoutLeft || a.layout == LayoutRight {
			st.logicDir = a.layout
		}
		st.refitMap()
	}
	commit(cb)
	return true
}

func (st *BlockState) updatePreview(c *ui.Context, hovered appearance) {
	if st.hoverCard != hovered {
		st.hoverCard, st.hoverStart = hovered, c.Now()
	}
	if hovered.layout != "" {
		if wait := 100*time.Millisecond - c.Now().Sub(st.hoverStart); wait > 0 {
			c.After(wait)
			return
		}
	}
	if hovered != st.preview {
		before := st.displayLayout()
		st.preview = hovered
		if before != st.displayLayout() {
			st.refitMap()
		}
		c.Invalidate()
	}
}

func (st *BlockState) renderLooks(c *ui.Context, id string, cb Callbacks, closePanel func()) {
	anchor := st.anchor
	// Align with the outer end of the toolbar, leaving the largest possible
	// uninterrupted rectangle for the live preview.
	if r := st.canvasRect; r.W > 0 {
		anchor.X = r.X + r.W - theme.Space12 - anchor.W
	}
	spec := bui.PlaceBelow(anchor).InCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	width := clampFloat32(st.canvasRect.W*.46, bui.MenuPx(278), bui.MenuPx(336))
	spec, width = st.inlinePopupSpec(c, spec, width)
	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID: id + "-looks", Spec: spec, Width: width, EstHeight: bui.MenuPx(400), Focusable: true, OnClose: closePanel,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		panel.HandleInput(swallowScroll)
		r, pl := st.canvasRect, layout.Placement
		available := pl.X - r.X - bui.MenuPx(theme.Space8)
		compact := available < 280
		inset := float32(0)
		if !compact && pl.Y < r.Y+r.H && pl.Y+bui.MenuPx(400) > r.Y {
			inset = max(0, r.W-available)
		}
		if st.panelInset != inset {
			st.panelInset = inset
			st.refitMap()
			c.Invalidate()
		}
		var hover appearance
		panel.Children(func() {
			ui.Column(c).FillWidth().Padding(bui.MenuPx(theme.Space8)).Gap(bui.MenuPx(theme.Space8)).Children(func() {
				st.appearanceTabs(c, id, closePanel)
				scroll := bui.Scroll(c.Key(id+"-looks-scroll"), &st.lookScroll).FillWidth()
				scroll.MaxHeight(max(1, layout.InnerMaxHeight-bui.MenuPx(theme.HeightControl+3*theme.Space8)))
				containListScroll(scroll, &st.lookScroll)
				scroll.Children(func() {
					hover = st.appearanceGrid(c, id, func(a appearance) {
						if st.applyAppearance(a, cb) && compact {
							closePanel()
						}
						c.Invalidate()
					})
				})
			})
		})
		if st.popup == "looks" {
			st.updatePreview(c, hover)
		}
	})
}

func (st *BlockState) appearanceTabs(c *ui.Context, id string, closePanel func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(bui.MenuPx(theme.Space8)).Children(func() {
		ui.Box(c).Width(0).MinWidth(0).Grow(1).Children(func() {
			if bui.SegmentedControlWithOptions(c, id+"-looks-tabs", &st.tab, []bui.SegmentOption{
				{ID: id + "-tab-layout", Label: theme.Tr("布局", "Layout")}, {ID: id + "-tab-style", Label: theme.Tr("风格", "Style")},
			}, bui.SegmentedControlOptions{FillWidth: true, TrackHeight: bui.MenuPx(theme.HeightControl)}) {
				st.lookScroll.Y = 0
				c.Invalidate()
			}
		})
		if st.mapButton(c, id+"-looks-close", icons.Close, theme.Tr("关闭", "Close"), false).Clicked() {
			closePanel()
		}
	})
}

type appearanceTile struct {
	key, name string
	a         appearance
}

func (st *BlockState) appearanceGrid(c *ui.Context, id string, choose func(appearance)) (hover appearance) {
	current := appearance{st.Layout, sheetLook(st.Root)}
	height := bui.MenuPx(118)
	var tiles []appearanceTile
	if st.tab == 0 {
		tiles = []appearanceTile{
			{"both", theme.Tr("左右导图", "Mind map"), appearance{LayoutBoth, current.look}},
			{"logic", theme.Tr("逻辑图", "Logic"), appearance{st.logicDir, current.look}},
			{"timeline", theme.Tr("时间轴", "Timeline"), appearance{LayoutTimeline, current.look}},
			{"org", theme.Tr("组织结构图", "Org chart"), appearance{LayoutOrg, current.look}},
		}
	} else {
		height = bui.MenuPx(104)
		for _, look := range []mapLook{businessLook, minimalLook, rainbowLook, morandiLook, pillLook, chartLook} {
			tiles = append(tiles, appearanceTile{"look-" + look.key(), look.name(), appearance{current.layout, look}})
		}
	}
	observe := func(b ui.Element, a appearance) {
		if b.Hovered() {
			hover = a
		}
		if b.Clicked() {
			// A quick click must take effect even before the hover delay expires.
			st.hoverCard, st.hoverStart = a, time.Time{}
			choose(a)
		}
	}
	ui.Column(c).FillWidth().Gap(bui.MenuPx(theme.Space8)).Children(func() {
		for i := 0; i < len(tiles); i += 2 {
			ui.Row(c).FillWidth().Gap(bui.MenuPx(theme.Space8)).Children(func() {
				for _, t := range tiles[i:min(i+2, len(tiles))] {
					key := id + "-" + t.key
					ui.Box(c.Key(key + "-cell")).Width(0).MinWidth(0).Grow(1).Height(height).Children(func() {
						sample := t.a
						if t.key == "logic" && (st.preview.layout == LayoutLeft || st.preview.layout == LayoutRight) {
							sample.layout = st.preview.layout
						}
						observe(appearanceCard(c, key, t.name, sample, t.a == current), t.a)
						if t.key == "logic" {
							logicButtons(c, key, current, observe)
						}
					})
				}
			})
		}
	})
	return hover
}

func logicButtons(c *ui.Context, key string, current appearance, observe func(ui.Element, appearance)) {
	for _, dir := range []LayoutMode{LayoutLeft, LayoutRight} {
		glyph, label := icons.ArrowLeft, theme.Tr("向左逻辑图", "Left logic chart")
		if dir == LayoutRight {
			glyph, label = icons.ArrowRight, theme.Tr("向右逻辑图", "Right logic chart")
		}
		b := bui.IconButton(c, glyph, bui.IconButtonOptions{
			ID: key + "-" + string(dir), Label: label, Tooltip: label, Active: current.layout == dir,
			Size: bui.MenuPx(theme.HeightCompact), IconSize: bui.MenuPx(theme.IconAction), Radius: bui.MenuPx(theme.RadiusSM),
		})
		b.Absolute().Bottom(bui.MenuPx(theme.Space4))
		if dir == LayoutLeft {
			b.Left(bui.MenuPx(theme.Space6))
		} else {
			b.Right(bui.MenuPx(theme.Space6))
		}
		observe(b, appearance{dir, current.look})
	}
}
