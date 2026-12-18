package export

import (
	"fmt"

	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type mapDetailView struct {
	preview              *paperPreview
	diagram              markdown.ExportMap
	scroll               ui.ScrollState
	zoom, focusX, focusY float32
	center               bool
}

func (c *Controller) mapHitArea(ctx *ui.Context, paper ui.Element, v *paperPreview, scale float32) {
	clicked := paper.Clicked()
	x, y, over := paper.PointerPosition()
	if !over {
		return
	}
	x, y = x/scale, y/scale
	for _, m := range v.page.Maps {
		f := m.Frame
		if x < f.X || y < f.Y || x > f.X+f.W || y > f.Y+f.H {
			continue
		}
		paper.Cursor(ui.CursorPointer)
		bui.Tooltip(ctx, paper, theme.Tr("点击放大思维导图", "Click to enlarge mind map"))
		if clicked {
			c.mapDetail = &mapDetailView{preview: v, diagram: m, zoom: 1.5, focusX: (x - f.X) / f.W * m.Native.W, focusY: (y - f.Y) / f.H * m.Native.H, center: true}
			c.notifyRedraw()
		}
		return
	}
}

func (d *mapDetailView) render(ctx *ui.Context, c *Controller, pal theme.Palette, w, h, top float32) {
	barH := theme.Space24 * 2
	viewH := max(1, h-top-barH)
	zoomBy := func(factor float32) {
		d.focusX = min(d.diagram.Native.W/2, w/(2*d.zoom)) + d.scroll.X/d.zoom
		d.focusY = min(d.diagram.Native.H/2, viewH/(2*d.zoom)) + d.scroll.Y/d.zoom
		d.zoom = min(6, max(0.125, d.zoom*factor))
		d.center = true
	}
	ui.Column(ctx.Key("export-map-detail")).Fill().Padding(top, 0, 0, 0).Children(func() {
		ui.Row(ctx).FillWidth().Height(barH).Shrink(0).Padding(0, theme.Space12).Gap(theme.Space8).Center().Children(func() {
			back := theme.Tr("返回导出预览", "Back to export preview")
			if bui.IconButton(ctx, icons.ArrowLeft, bui.IconButtonOptions{ID: "map-back", Label: back, Tooltip: back}).Clicked() {
				c.mapDetail = nil
				c.notifyRedraw()
			}
			ui.Box(ctx).Grow(1)
			minus := theme.Tr("缩小", "Zoom out")
			if bui.IconButton(ctx, icons.Minus, bui.IconButtonOptions{ID: "map-minus", Label: minus, Tooltip: minus}).Clicked() {
				zoomBy(0.8)
			}
			ui.Text(ctx, fmt.Sprintf("%.0f%%", d.zoom*100)).FontSize(theme.FontSmall).TextColor(pal.Text)
			plus := theme.Tr("放大", "Zoom in")
			if bui.IconButton(ctx, icons.Plus, bui.IconButtonOptions{ID: "map-plus", Label: plus, Tooltip: plus}).Clicked() {
				zoomBy(1.25)
			}
		})
		dw, dh := d.diagram.Native.W*d.zoom, d.diagram.Native.H*d.zoom
		if d.center {
			d.scroll.X = min(max(0, dw-w), max(0, d.focusX*d.zoom-w/2))
			d.scroll.Y = min(max(0, dh-viewH), max(0, d.focusY*d.zoom-viewH/2))
			d.center = false
		}
		bui.ScrollBoth(ctx, &d.scroll).FillWidth().Grow(1).MinHeight(0).Label(theme.Tr("思维导图", "Mind map")).Children(func() {
			ui.Box(ctx).Size(max(w, dw), max(viewH, dh)).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
				dst := ui.Rect{X: r.X + (r.W-dw)/2, Y: r.Y + (r.H-dh)/2, W: dw, H: dh}
				d.diagram.Paint(p, dst, ui.Rect{X: r.X + d.scroll.X, Y: r.Y + d.scroll.Y, W: w, H: viewH})
			})
		})
	})
}
