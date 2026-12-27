package app

import (
	"strconv"
	"strings"

	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (w *slideDeck) drawPage(c *ui.Context, s *TabSurface, index int, scale float32, thumbnail bool) {
	page := &w.pages[index]
	if page.canvas == nil {
		page.canvas = w.layout(page.root)
	}
	frame := ui.Column(c.Key("slide-frame-"+strconv.Itoa(index))).Size(w.width*scale, w.height*scale).Shrink(0).
		Clip().Background(slideWhite)
	if !thumbnail {
		bui.Elevate(frame, theme.ElevationCard)
		bui.Probe(frame, "slides-paper")
		if w.editEnabled(s) {
			w.pointer = paperPointer(c, frame, scale)
		}
	}
	playing := !thumbnail && s.office.playing
	group := s.office.show.group
	frame.Children(func() {
		var poses map[string]slidePose
		x, y, z, alpha, mask := float32(0), float32(0), float32(1), float32(1), float32(1)
		reverse := false
		if playing {
			p := &s.office.show
			poses = p.poses(c)
			if elapsed := c.Now().Sub(p.entered); elapsed < p.duration && p.duration > 0 {
				c.AnimationFrame()
				t := max(0, float32(elapsed)/float32(p.duration))
				var dx, dy float32
				switch p.transition {
				case "fade":
					alpha = t
				case "push-l", "push-r", "push-u", "push-d":
					switch p.transition {
					case "push-l":
						dx = w.width
					case "push-r":
						dx = -w.width
					case "push-u":
						dy = w.height
					case "push-d":
						dy = -w.height
					}
					x, y = dx*(1-t), dy*(1-t)
				case "wipe-l", "wipe-r":
					mask, reverse = t, strings.HasSuffix(p.transition, "-l")
				case "zoom-in":
					z = t
					x, y = w.width*(1-t)/2, w.height*(1-t)/2
				default:
					alpha = t
				}
				if p.previous >= 0 && p.previous < len(w.pages) {
					back := &w.pages[p.previous]
					if back.canvas == nil {
						back.canvas = w.layout(back.root)
					}
					w.paintCanvas(c, s, back, scale, -dx*t, -dy*t, 1, 1, false, true, p.backdrop)
				}
			}
		}
		w.paintCanvas(c, s, page, scale*z, x, y, alpha, mask, reverse, !thumbnail, poses)
	})
	if playing && frame.Clicked() {
		p := &s.office.show
		if p.group == group && (p.group < p.groups || !p.manualDisabled) {
			w.advance(c, s, true)
		}
	}
}

func (w *slideDeck) paintCanvas(c *ui.Context, s *TabSurface, page *slidePage, scale, x, y, alpha, mask float32, reverse, live bool, poses map[string]slidePose) {
	if scale <= 0 || alpha <= 0 || mask <= 0 {
		return
	}
	canvas := page.canvas
	sheet := ui.Column(c.Key(page.root)).Absolute().Left(x*w.scale).Top(y*w.scale).Size(w.width, w.height).TransformOrigin(0, 0).Scale(scale, scale).Opacity(alpha)
	if mask < 1 {
		g := theme.TailFadeMaskX(1, max(0, mask-.002), mask, 0)
		if reverse {
			g.Angle = 270
		}
		sheet.MaskLinearGradient(g)
	}
	canvas.background.apply(sheet)
	if live && w.editEnabled(s) && sheet.Clicked() && s.finishOfficeEdit() {
		w.clearObject()
		s.office.selected = nil
		c.Invalidate()
	}
	if s.office.playing {
		if s.office.show.waitFor != "" && page.root == s.office.show.page {
			sheet.PassThrough()
		} else {
			sheet.IgnoreInput(true)
		}
	}
	sheet.Children(func() {
		canvas.background.picture(c, s, w.width, w.height)
		for i := range canvas.shapes {
			shape := w.previewShape(&canvas.shapes[i])
			r := shape.box
			if poses == nil && shape.angle == 0 && (r.X >= w.width || r.Y >= w.height || r.X+r.W < 0 || r.Y+r.H < 0) {
				continue
			}
			shape.draw(c, s, w, live && shape.node.Part == page.root.Part, poses)
		}
		if live {
			w.drawSelection(c, s)
		}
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

func (o *slideShape) draw(c *ui.Context, s *TabSurface, w *slideDeck, live bool, poses map[string]slidePose) {
	r := o.box
	contentW := r.W - o.padding[1] - o.padding[3]
	contentH := r.H - o.padding[0] - o.padding[2]
	hasTextBox := len(o.paragraphs) > 0 && contentW > 0 && contentH > 0
	box := ui.Column(c).Absolute().Left(r.X).Top(r.Y).Size(max(r.W, 1), max(r.H, 1)).Rotate(o.angle)
	visible := true
	if live && len(poses) > 0 {
		if pose, ok := poses[o.node.Find("cNvPr").Attr("id")]; ok {
			pose.apply(box, r, r, w, o.angle)
			visible = pose.alpha > 0
		} else if o.object != nil {
			if pose, ok := poses[o.object.id]; ok {
				pose.apply(box, r, o.object.box, w, o.angle)
				visible = pose.alpha > 0
			}
		}
	}
	interactive := live && w.editEnabled(s)
	p := &s.office.show
	trigger := visible && live && s.office.playing && p.waitFor != "" && p.page.Part == o.node.Part &&
		(o.node.Find("cNvPr").Attr("id") == p.waitFor || o.object != nil && o.object.id == p.waitFor)
	if trigger {
		box.Cursor(ui.CursorPointer)
		if box.Clicked() {
			p.beginGroup(p.group+1, maxTime(c.Now(), p.entered.Add(p.duration)))
			c.Invalidate()
		}
	} else if !interactive {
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
		if interactive || trigger {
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
		p.StrokePath(path.MoveTo(left, top).LineTo(right, bottom), o.thickness, o.stroke)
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
