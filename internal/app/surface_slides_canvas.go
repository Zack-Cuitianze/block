package app

import (
	"strconv"

	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (w *slideDeck) drawPage(c *ui.Context, s *TabSurface, index int, scale float32, thumbnail bool) {
	page := &w.pages[index]
	if page.canvas == nil {
		page.canvas = w.layout(page.root)
	}
	canvas := page.canvas
	frame := ui.Column(c.Key("slide-frame-"+strconv.Itoa(index))).Size(w.width*scale, w.height*scale).Shrink(0).
		Clip().Background(slideWhite)
	if !thumbnail {
		bui.Elevate(frame, theme.ElevationCard)
		bui.Probe(frame, "slides-paper")
		if w.editEnabled(s) {
			w.pointer = paperPointer(c, frame, scale)
		}
	}
	frame.Children(func() {
		sheet := ui.Column(c).Absolute().Left(0).Top(0).Size(w.width, w.height).
			TransformOrigin(0, 0).Scale(scale, scale)
		canvas.background.apply(sheet)
		if !thumbnail && w.editEnabled(s) && sheet.Clicked() && s.finishOfficeEdit() {
			w.clearObject()
			s.office.selected = nil
			c.Invalidate()
		}
		sheet.Children(func() {
			canvas.background.picture(c, s, w.width, w.height)
			for i := range canvas.shapes {
				shape := w.previewShape(&canvas.shapes[i])
				r := shape.box
				if shape.angle == 0 && (r.X >= w.width || r.Y >= w.height || r.X+r.W < 0 || r.Y+r.H < 0) {
					continue // Still reachable in the outline.
				}
				live := !thumbnail && shape.node.Part == page.root.Part
				shape.draw(c, s, w, live)
			}
			if !thumbnail {
				w.drawSelection(c, s)
			}
		})
	})
}

func (paint slidePaint) apply(e ui.Element) {
	if paint.gradient != nil {
		e.LinearGradient(*paint.gradient)
	} else {
		e.Background(paint.color)
	}
}

func (paint slidePaint) picture(c *ui.Context, s *TabSurface, width, height float32) bool {
	blip := paint.image.Child("blip")
	if blip == nil {
		return false
	}
	img := s.office.image(blip.Part, blip.Attr("embed"))
	if img == nil {
		return false
	}
	crop := paint.image.Child("srcRect")
	inset := func(key string) float32 { return slideNumber(crop, key, 0) / 100000 }
	x, y := inset("l"), inset("t")
	sw, sh := width/max(0.01, 1-x-inset("r")), height/max(0.01, 1-y-inset("b"))
	ui.Image(c, img).Absolute().Left(-x*sw).Top(-y*sh).Size(sw, sh).Fit(ui.FillBox).IgnoreInput(true)
	return true
}

func (o *slideShape) draw(c *ui.Context, s *TabSurface, w *slideDeck, live bool) {
	r := o.box
	contentW := r.W - o.padding[1] - o.padding[3]
	contentH := r.H - o.padding[0] - o.padding[2]
	hasTextBox := len(o.paragraphs) > 0 && contentW > 0 && contentH > 0
	box := ui.Column(c).Absolute().Left(r.X).Top(r.Y).Size(max(r.W, 1), max(r.H, 1)).Rotate(o.angle)
	if live {
		alpha := s.slideObjectOpacity(c, o.node)
		if s.office.playing && o.object != nil && o.object.node != o.node {
			alpha = min(alpha, s.slideObjectOpacity(c, o.object.node))
		}
		box.Opacity(alpha)
	}
	interactive := live && w.editEnabled(s)
	if !interactive {
		box.IgnoreInput(true)
	} else if o.object != nil {
		if !hasTextBox {
			box.Role(ui.RoleButton).Label(o.object.name).Focusable()
		}
		w.track(c, s, box, o.object, nil, 0, 0, o.angle)
	}
	switch o.geometry {
	case "line", "straightConnector1", "ellipse", "triangle", "diamond":
		box.Draw(o.vector)
		if interactive {
			box.HitTest(o.contains)
		}
	default:
		o.paint.apply(box)
		if o.geometry == "roundRect" {
			box.Radius(min(r.W, r.H) / 6)
		}
		if o.stroke.A != 0 && o.thickness > 0 {
			box.Border(o.thickness, o.stroke)
		}
	}
	box.Clip().Children(func() {
		if o.node.Local == "graphicFrame" && o.geometry != "cell" && s.drawOfficeChart(c, o.node, ui.Rect{W: r.W, H: r.H}) {
			return
		}
		if !o.paint.picture(c, s, r.W, r.H) && o.fallback != "" {
			ui.Text(c, o.fallback).FillWidth().Wrap().TextAlign(ui.Center).
				FontSize(theme.FontBody).TextColor(slideBlack).IgnoreInput(true)
		}
		// Text insets belong to the contents, never to the shape geometry.
		// Even a decorative rule often carries an empty txBody and the
		// default 7.2 pt insets, wider than the rule itself.
		if hasTextBox {
			ui.Column(c).Absolute().Left(o.padding[3]).Top(o.padding[0]).Size(contentW, contentH).
				Justify(o.alignment).PassThrough().Children(func() {
				for i := range o.paragraphs {
					o.drawParagraph(c, s, w, &o.paragraphs[i], interactive)
				}
			})
		}
	})
}

func (o *slideShape) contains(x, y float32, r ui.Rect) bool {
	u, v := (x-r.X)/max(1, r.W), (y-r.Y)/max(1, r.H)
	a, b := max(2*u-1, 1-2*u), max(2*v-1, 1-2*v)
	switch o.geometry {
	case "ellipse":
		return a*a+b*b <= 1
	case "triangle":
		return a <= v
	case "diamond":
		return a+b <= 1
	case "line", "straightConnector1":
		if o.flip {
			v = 1 - v
		}
		return max(u-v, v-u)*min(r.W, r.H) <= max(4, o.thickness/2)
	}
	return true
}

func (o *slideShape) vector(p *ui.Painter, r ui.Rect) {
	left, right := r.X, r.X+r.W
	top, bottom := r.Y, r.Y+r.H
	x, y := r.X+r.W/2, r.Y+r.H/2
	path := &ui.Path{}
	switch o.geometry {
	case "line", "straightConnector1":
		if o.flip {
			top, bottom = bottom, top
		}
		p.Line(left, top, right, bottom, o.thickness, o.stroke)
		return
	case "ellipse":
		// Four cubic arcs approximate an ellipse inside the bounding box.
		a, b := r.W*0.27614238, r.H*0.27614238
		path.MoveTo(x, top).CubeTo(x+a, top, right, y-b, right, y).
			CubeTo(right, y+b, x+a, bottom, x, bottom).
			CubeTo(x-a, bottom, left, y+b, left, y).
			CubeTo(left, y-b, x-a, top, x, top).Close()
	case "triangle":
		path.MoveTo(x, top).LineTo(right, bottom).LineTo(left, bottom).Close()
	case "diamond":
		path.MoveTo(x, top).LineTo(right, y).LineTo(x, bottom).LineTo(left, y).Close()
	}
	if o.paint.gradient != nil {
		p.FillPathGradient(path, *o.paint.gradient)
	} else if o.paint.color.A != 0 {
		p.FillPath(path, o.paint.color)
	}
	if o.stroke.A != 0 && o.thickness > 0 {
		p.StrokePath(path, o.thickness, o.stroke)
	}
}
