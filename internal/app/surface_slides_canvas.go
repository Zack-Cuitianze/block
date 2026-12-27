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
	motion := !thumbnail && w.mode == 0 && w.editEnabled(s) && w.panel.open && w.selectedObject() != nil
	frame := ui.Column(c.Key("slide-frame-"+strconv.Itoa(index))).Size(w.width*scale, w.height*scale).Shrink(0).Background(slideWhite)
	if !motion {
		frame.Clip()
	}
	if !thumbnail {
		bui.Elevate(frame, theme.ElevationCard)
		bui.Probe(frame, "slides-paper")
		if w.editEnabled(s) {
			w.pointer = paperPointer(c, frame, scale)
		}
	}
	playing := !thumbnail && s.office.playing
	group, triggered := s.office.show.group, s.office.show.triggered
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
		if motion {
			// The page itself is clipped, but an animation can travel into
			// the surrounding workspace. Keep handles in the stage overlay.
			ui.Box(c.Key("ppt-motion-layer")).Absolute().Top(0).Left(0).Size(w.width, w.height).
				TransformOrigin(0, 0).Scale(scale, scale).PassThrough().Children(func() {
				w.drawMotion(c, s, frame, scale)
			})
		}
	})
	if playing && frame.Clicked() {
		p := &s.office.show
		if p.group == group && triggered == p.triggered && (p.group < p.groups || !p.manualDisabled) {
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
	if live && w.editEnabled(s) && w.panel.open && w.selectedObject() != nil {
		sheet.Clip()
	}
	canvas.background.apply(sheet)
	if live && w.editEnabled(s) && sheet.Clicked() && s.finishOfficeEdit() {
		w.clearObject()
		s.office.selected = nil
		c.Invalidate()
	}
	if s.office.playing {
		if len(s.office.show.triggers) > 0 && page.root == s.office.show.page {
			sheet.PassThrough()
		} else {
			sheet.IgnoreInput(true)
		}
	}
	sheet.Children(func() {
		canvas.background.picture(c, s, w.width, w.height, false, false)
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

func (paint slidePaint) picture(c *ui.Context, s *TabSurface, width, height float32, horizontal, vertical bool) bool {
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
	sx, sy := float32(1), float32(1)
	if horizontal {
		x, sx = inset("r"), -1
	}
	if vertical {
		y, sy = inset("b"), -1
	}
	ui.Image(c, img).Absolute().Scale(sx, sy).Left(-x*sw).Top(-y*sh).Size(sw, sh).Fit(ui.FillBox).IgnoreInput(true)
	return true
}

func (o *slideShape) draw(c *ui.Context, s *TabSurface, w *slideDeck, live bool, poses map[string]slidePose) {
	r := o.box
	contentW := r.W - o.padding[1] - o.padding[3]
	contentH := r.H - o.padding[0] - o.padding[2]
	hasTextBox := len(o.paragraphs) > 0 && contentW > 0 && contentH > 0
	box := ui.Column(c).Absolute().Left(r.X).Top(r.Y).Size(max(r.W, 1), max(r.H, 1)).Rotate(o.angle)
	visible := true
	var paragraphs []paragraphPose
	if live && len(poses) > 0 {
		if pose, ok := poses[o.node.Find("cNvPr").Attr("id")]; ok {
			pivot := r
			if o.geometry == "cell" && o.object != nil && o.object.node == o.node {
				pivot = o.object.box
			}
			pose.apply(box, r, pivot, w, o.angle)
			visible = pose.alpha > 0
			paragraphs = pose.paragraphs
		} else if o.object != nil {
			if pose, ok := poses[o.object.id]; ok {
				pose.apply(box, r, o.object.box, w, o.angle)
				visible = pose.alpha > 0
				paragraphs = pose.paragraphs
			}
		}
	}
	interactive := live && w.editEnabled(s)
	p := &s.office.show
	id := ""
	if visible && live && s.office.playing && len(p.triggers) > 0 && p.page.Part == o.node.Part {
		id = o.node.Find("cNvPr").Attr("id")
		if p.triggers[id] == nil && o.object != nil {
			id = o.object.id
		}
	}
	trigger := id != "" && p.triggers[id] != nil
	if trigger {
		box.Cursor(ui.CursorPointer)
		if box.Clicked() {
			p.trigger(id, c.Now())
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
	case "line", "straightConnector1", "ellipse", "triangle", "diamond", "custom":
		box.Draw(o.vector)
		if interactive || trigger {
			box.HitTest(o.contains)
		}
	default:
		o.paint.apply(box)
		if o.geometry == "roundRect" {
			box.Radius(min(r.W, r.H) / 6)
		}
		if o.edges != nil {
			box.DrawOver(o.drawCellEdges)
		} else if o.stroke.A != 0 && o.thickness > 0 {
			box.Border(o.thickness, o.stroke)
		}
	}
	box.Clip().Children(func() {
		if o.node.Local == "graphicFrame" && o.geometry != "cell" && s.drawOfficeChart(c, o.node, ui.Rect{W: r.W, H: r.H}) {
			return
		}
		if !o.paint.picture(c, s, r.W, r.H, o.flipH, o.flipV) && o.fallback != "" {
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
					line := o.drawParagraph(c, s, w, &o.paragraphs[i], interactive)
					for _, span := range paragraphs {
						if i+1 >= span.first && i+1 <= span.last {
							span.pose.apply(line, r, r, w, 0)
						}
					}
				}
			})
		}
	})
}

func (o *slideShape) contains(x, y float32, r ui.Rect) bool {
	u, v := (x-r.X)/max(1, r.W), (y-r.Y)/max(1, r.H)
	a, b := max(2*u-1, 1-2*u), max(2*v-1, 1-2*v)
	switch o.geometry {
	case "custom":
		for _, shape := range o.paths {
			// Stroke-only artwork remains draggable by its bounding box.
			if !shape.fill || shape.path(r, o.flipH, o.flipV).Contains(x, y) {
				return true
			}
		}
		return false
	case "ellipse":
		return a*a+b*b <= 1
	case "triangle":
		if o.flipV {
			v = 1 - v
		}
		return a <= v
	case "diamond":
		return a+b <= 1
	case "line", "straightConnector1":
		if o.flipH != o.flipV {
			v = 1 - v
		}
		return max(u-v, v-u)*min(r.W, r.H) <= max(4, o.thickness/2)
	}
	return true
}

func (o *slideShape) vector(p *ui.Painter, r ui.Rect) {
	if o.geometry == "custom" {
		for _, shape := range o.paths {
			o.paintPath(p, shape.path(r, o.flipH, o.flipV), shape.fill, shape.stroke)
		}
		return
	}
	left, right := r.X, r.X+r.W
	top, bottom := r.Y, r.Y+r.H
	x, y := r.X+r.W/2, r.Y+r.H/2
	path := &ui.Path{}
	switch o.geometry {
	case "line", "straightConnector1":
		if o.flipH != o.flipV {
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
		if o.flipV {
			top, bottom = bottom, top
		}
		path.MoveTo(x, top).LineTo(right, bottom).LineTo(left, bottom).Close()
	case "diamond":
		path.MoveTo(x, top).LineTo(right, y).LineTo(x, bottom).LineTo(left, y).Close()
	}
	o.paintPath(p, path, true, true)
}

func (o *slideShape) paintPath(p *ui.Painter, path *ui.Path, fill, stroke bool) {
	if fill && o.paint.gradient != nil {
		p.FillPathGradient(path, *o.paint.gradient)
	} else if fill && o.paint.color.A != 0 {
		p.FillPath(path, o.paint.color)
	}
	if stroke && o.stroke.A != 0 && o.thickness > 0 {
		p.StrokePath(path, o.thickness, o.stroke)
	}
}

type slideCellEdge struct {
	ink   ui.Color
	width float32
}

func (o *slideShape) drawCellEdges(p *ui.Painter, r ui.Rect) {
	x, y := r.X, r.Y
	x1, y1 := x+r.W, y+r.H
	if o.flipH {
		x, x1 = x1, x
	}
	if o.flipV {
		y, y1 = y1, y
	}
	corners := [5]ui.Point{{X: x, Y: y}, {X: x1, Y: y}, {X: x1, Y: y1}, {X: x, Y: y1}, {X: x, Y: y}}
	for i, edge := range o.edges {
		if edge.width <= 0 || edge.ink.A == 0 {
			continue
		}
		a, b := corners[i], corners[i+1]
		p.StrokePath((&ui.Path{}).MoveTo(a.X, a.Y).LineTo(b.X, b.Y), edge.width, edge.ink)
	}
}
