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
	}
	frame.Children(func() {
		sheet := ui.Column(c).Absolute().Left(0).Top(0).Size(w.width, w.height).
			TransformOrigin(0, 0).Scale(scale, scale)
		canvas.background.apply(sheet)
		sheet.Children(func() {
			canvas.background.picture(c, s, w.width, w.height)
			for i := range canvas.shapes {
				shape := &canvas.shapes[i]
				r := shape.box
				if shape.angle == 0 && (r.X >= w.width || r.Y >= w.height || r.X+r.W < 0 || r.Y+r.H < 0) {
					continue // Still reachable in the outline.
				}
				live := !thumbnail && len(shape.paragraphs) != 0 && shape.paragraphs[0].node.Part == page.root.Part
				shape.draw(c, s, live)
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

func (o *slideShape) draw(c *ui.Context, s *TabSurface, interactive bool) {
	r := o.box
	box := ui.Column(c).Absolute().Left(r.X).Top(r.Y).Size(max(r.W, 1), max(r.H, 1)).Rotate(o.angle)
	if !interactive {
		box.IgnoreInput(true)
	}
	switch o.geometry {
	case "line", "straightConnector1", "ellipse", "triangle", "diamond":
		box.Draw(o.vector)
	default:
		o.paint.apply(box)
		if o.geometry == "roundRect" {
			box.Radius(min(r.W, r.H) / 6)
		}
		if o.stroke.A != 0 && o.thickness > 0 {
			box.Border(o.thickness, o.stroke)
		}
	}
	box.Clip().Justify(o.alignment).Padding(o.padding[:]...).Children(func() {
		if !o.paint.picture(c, s, r.W, r.H) && o.fallback != "" {
			ui.Text(c, o.fallback).FillWidth().Wrap().TextAlign(ui.Center).
				FontSize(theme.FontBody).TextColor(slideBlack).IgnoreInput(true)
		}
		for i := range o.paragraphs {
			o.drawParagraph(c, s, &o.paragraphs[i], interactive)
		}
	})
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
