package app

import (
	"time"

	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// titlebarPopupOpen reports a menu or panel occupying the top-right corner.
// Corner docks paint above those, so the intro offer steps aside meanwhile.
func (w *Workspace) titlebarPopupOpen() bool {
	m := w.tabMenu
	return m != nil && (m.anyOpen() || m.drawerExpanded && m.drawerProgress > 0) || w.collab != nil && w.collab.panelOpen
}

func (w *Workspace) registerMindMapIntro(c *ui.Context) {
	m := w.mindMapIntro
	if !m.offer || w.titlebarPopupOpen() {
		return
	}
	bui.RegisterCornerDockItem(c, bui.CornerDockEditor, bui.CornerDockItem{
		Key: "mindmap-intro", Order: bui.CornerDockOrderToast + 1,
		Render: w.renderIntroCard,
	})
}

func (w *Workspace) renderIntroCard(c *ui.Context) {
	m := w.mindMapIntro
	if m == nil {
		return
	}
	limit := bui.CornerDockMaxWidth(c, bui.CornerDockEditor)
	width := float32(276)
	if limit > 0 {
		width = min(width, limit)
	}
	if width < 232 {
		return
	}
	now := c.Now()
	if m.appeared.IsZero() {
		m.appeared = now
	}
	m.markShown()
	card, reveal := bui.CornerDockPreview(c, "mindmap-intro-card", width, theme.HeightControl+132)
	growth := float32(1)
	if !c.Preferences().ReduceMotion {
		growth = min(1, max(0, float32(now.Sub(m.appeared))/float32(650*time.Millisecond)))
		if growth < 1 {
			c.Invalidate()
		}
	}
	label := theme.Tr("在笔记里画思维导图", "Mind maps in notes")
	if m.failed {
		label = theme.Tr("重新播放短片", "Try again")
	}
	card.Children(func() {
		play := ui.ButtonBase(c.Key("mindmap-intro-play")).Fill().Cursor(ui.CursorPointer).
			Radius(theme.RadiusLG).Label(label)
		bui.Probe(play, "mindmap-intro-play")
		play.Draw(func(p *ui.Painter, r ui.Rect) {
			drawIntroMap(p, r, reveal, growth, label)
		})
		// The pointer starts at the top right. Keep the close target out of its
		// path while the card grows to the left and down.
		if reveal > 0.94 {
			closeBtn := bui.IconButton(c, icons.Close, bui.IconButtonOptions{
				ID: "mindmap-intro-dismiss", Variant: bui.IconPlain, Label: theme.Tr("不再提醒", "Dismiss"),
			}).Absolute().Right(theme.Space6).Bottom(theme.Space6)
			bui.Probe(closeBtn, "mindmap-intro-dismiss")
			if closeBtn.Clicked() {
				w.StopMindMapIntro()
				c.Invalidate()
				return
			}
		}
		if play.Clicked() {
			w.playIntroFilm()
			c.Invalidate()
		}
	})
}

// Grow the same three branches from the small glyph into a labelled map.
// Paint at the current device scale rather than enlarging a raster thumbnail.
func drawIntroMap(p *ui.Painter, r ui.Rect, t, growth float32, label string) {
	pal := theme.Ocean()
	colors := pal.MindMapBranchColors()
	mix := func(a, b float32) float32 { return a + (b-a)*t }
	cx, cy := r.X+mix(10, r.W*0.25), r.Y+mix(16, 64)
	rootW, rootH := mix(8, 94), mix(7, 30)
	end := r.X + mix(24, r.W*0.60)
	fade := min(1, max(0, (t-0.72)/0.28))
	text := func(x, y float32, s string, size float32, color ui.Color) {
		span := ui.Span{Text: s, Size: size, Weight: theme.WeightControl, Color: color.Alpha(fade)}
		width, height := p.MeasureText(0, span)
		p.RichText(x-width/2, y-height/2, 0, span)
	}
	nodes := [3]string{theme.Tr("行程安排", "Itinerary"), theme.Tr("摄影装备", "Camera gear"), theme.Tr("拍摄地点", "Photo spots")}
	for i, node := range nodes {
		ink := colors[[3]int{0, 1, 3}[i]]
		f := min(1, max(0, growth*1.6-float32(i)*0.30))
		f = 1 - (1-f)*(1-f)*(1-f)
		y := cy + float32(i-1)*mix(7, 36)*f
		x0 := cx + rootW/2
		x := x0 + (end-x0)*f
		mid := (x0 + x) / 2
		var path ui.Path
		path.MoveTo(x0, cy)
		path.CubeTo(mid, cy, mid, y, x, y)
		p.StrokePath(&path, 1.5, ink)
		d := mix(3.4, 5) * f
		p.Fill(ui.Rect{X: x - d/2, Y: y - d/2, W: d, H: d}, ink, theme.RadiusPill)
		if fade > 0 {
			text(x+(r.X+r.W-x)/2-theme.Space4, y, node, theme.FontSmall, pal.Text)
		}
	}
	root := ui.Rect{X: cx - rootW/2, Y: cy - rootH/2, W: rootW, H: rootH}
	p.Fill(root, pal.Accent.Alpha(0.12), theme.RadiusMD)
	p.Stroke(root, pal.Accent, theme.RadiusMD, 1.5)
	if fade == 0 {
		return
	}
	text(cx, cy, theme.Tr("极光之旅", "Aurora Trip"), theme.FontBody, pal.Text)
	drawIntroFooter(p, r, label, "0:40", fade)
}

func drawIntroFooter(p *ui.Painter, r ui.Rect, label, duration string, fade float32) {
	pal := theme.Ocean()
	y := r.Y + r.H - (theme.HeightControl/2 + theme.Space2)
	p.Line(r.X+theme.Space12, y-(theme.HeightControl/2+theme.Space2), r.X+r.W-theme.Space12, y-(theme.HeightControl/2+theme.Space2), 1, pal.Hairline.Over(pal.Menu).Alpha(fade))
	var play ui.Path
	x := r.X + theme.Space16
	play.MoveTo(x, y-5)
	play.LineTo(x+8, y)
	play.LineTo(x, y+5)
	play.Close()
	p.FillPath(&play, pal.Accent.Alpha(fade))
	span := ui.Span{Text: label, Size: theme.FontSmall, Weight: theme.WeightControl, Color: pal.Text.Alpha(fade)}
	_, h := p.MeasureText(0, span)
	p.RichText(x+theme.Space16, y-h/2, 0, span)
	if r.W >= 232 {
		span = ui.Span{Text: duration, Size: theme.FontMeta, Weight: theme.WeightControl, Color: pal.TextSecondary.Alpha(fade)}
		width, height := p.MeasureText(0, span)
		p.RichText(r.X+r.W-56-width/2, y-height/2, 0, span)
	}
}
