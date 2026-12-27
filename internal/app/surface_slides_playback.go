package app

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type slideEffect struct {
	office.Animation
	path []ui.Point
}

type slidePreview struct {
	page                      *office.Node
	entered, start            time.Time
	effects                   []slideEffect
	backdrop                  map[string]slidePose
	group, groups, previous   int
	transition                string
	waitFor                   string
	manualDisabled            bool
	duration, advance, finish time.Duration
	confirm                   bool
}

func (w *slideDeck) startPreview(c *ui.Context, v *officeView) {
	w.mode = 0
	page := w.pages[w.current].root
	previous := -1
	if v.playing && v.show.page != page {
		for i := range w.pages {
			if w.pages[i].root == v.show.page {
				previous = i
				break
			}
		}
	}
	v.selected = nil
	v.playing = true
	tr := page.Child("transition")
	p := slidePreview{page: page, entered: c.Now(), previous: previous, transition: transitionName(tr)}
	p.manualDisabled = tr.Attr("advClick") == "0" || tr.Attr("advClick") == "false"
	if p.transition != "" {
		if previous >= 0 {
			p.backdrop = v.show.poses(c)
		}
		p.duration = 500 * time.Millisecond
		switch tr.Attr("spd") {
		case "slow":
			p.duration = 1500 * time.Millisecond
		case "med":
			p.duration = time.Second
		}
		if ms, err := strconv.ParseUint(tr.Attr("dur"), 10, 32); err == nil {
			p.duration = time.Duration(min(ms, 60000)) * time.Millisecond
		}
	}
	if ms, err := strconv.ParseUint(tr.Attr("advTm"), 10, 32); err == nil {
		p.advance = time.Duration(max(1, ms)) * time.Millisecond
	}
	t := w.timeline()
	for _, a := range t.Effects {
		p.groups = max(p.groups, a.ClickGroup)
		f := slideEffect{Animation: a}
		if a.Kind == "motion" {
			f.path = slideMotionPath(a.Path)
		}
		p.effects = append(p.effects, f)
	}
	p.beginGroup(0, p.entered.Add(p.duration))
	v.show = p
	c.Invalidate()
}

func (p *slidePreview) beginGroup(index int, now time.Time) {
	p.group = index
	p.start = now
	p.finish = 0
	p.waitFor = ""
	for _, f := range p.effects {
		if f.ClickGroup == index {
			p.finish = max(p.finish, time.Duration(f.Offset+f.Duration)*time.Millisecond)
		} else if f.ClickGroup == index+1 && f.Trigger != "" {
			p.waitFor = f.Trigger
		}
	}
}

func (w *slideDeck) advance(c *ui.Context, s *TabSurface, forward bool) {
	p := &s.office.show
	switch {
	case forward && p.waitFor != "":
		return
	case forward && p.group < p.groups:
		p.beginGroup(p.group+1, maxTime(c.Now(), p.entered.Add(p.duration)))
	case !forward && p.group > 0:
		p.beginGroup(p.group-1, c.Now())
		p.start = p.start.Add(-p.finish)
	case forward:
		w.navigate(c, s, w.current+1)
	default:
		w.navigate(c, s, w.current-1)
	}
	c.Invalidate()
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (w *slideDeck) previewTools(c *ui.Context, s *TabSurface, width float32) {
	v, p := s.office, &s.office.show
	if p.page != w.pages[w.current].root {
		w.startPreview(c, v)
	}
	if officeButton(c, "ppt-stop", icons.Close, theme.Tr("退出预览", "Stop preview")) || c.Shortcut(0, ui.KeyEscape) {
		v.playing = false
		c.Invalidate()
		return
	}
	if width > 395 {
		ui.Text(c, theme.Tr("动画预览", "Animation preview")).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
		if officeButton(c, "ppt-replay", icons.Refresh, theme.Tr("重新播放", "Replay")) {
			w.startPreview(c, v)
		}
	}
	if p.groups > 0 && width > 350 {
		ui.Text(c, strconv.Itoa(p.group)+" / "+strconv.Itoa(p.groups)).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
	}
	if p.waitFor != "" && width > 495 {
		name := theme.Tr("对象 ", "shape ") + p.waitFor
		if canvas := w.pages[w.current].canvas; canvas != nil {
			for _, o := range canvas.objects {
				if o.id == p.waitFor && o.name != "" {
					name = o.name
					break
				}
			}
		}
		bui.FadeText(c, theme.Tr("点击 ", "Click ")+name).MaxWidth(min(180, width-460)).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
	}
	if officeButton(c, "ppt-previous-step", icons.ArrowLeft, theme.Tr("上一步", "Previous step")) || c.Shortcut(0, ui.KeyLeft) {
		w.advance(c, s, false)
		return
	}
	if officeButton(c, "ppt-next-step", icons.ArrowRight, theme.Tr("下一步", "Next step")) || c.Shortcut(0, ui.KeyRight) || c.Shortcut(0, ui.KeySpace) {
		w.advance(c, s, true)
		return
	}
	if p.advance > 0 && p.group == p.groups && w.current+1 < len(w.pages) {
		left := p.advance + p.finish - c.Now().Sub(p.start)
		if left <= 0 {
			w.navigate(c, s, w.current+1)
		} else {
			c.After(left)
		}
	}
}

type slidePose struct {
	alpha, scale, zoom, mask, rotation, x, y, fly float32
	direction                                     string
}

// A click starts its own time origin, including for all simultaneous and
// delayed effects attached to it. Previous groups hold their final values.
func (p *slidePreview) poses(c *ui.Context) map[string]slidePose {
	out := make(map[string]slidePose)
	ms := float32(c.Now().Sub(p.start)) / float32(time.Millisecond)
	for _, f := range p.effects {
		r, ok := out[f.Target]
		if !ok {
			r = slidePose{alpha: 1, scale: 1, zoom: 1, mask: 1}
		}
		if f.ClickGroup > p.group || f.ClickGroup == p.group && ms < float32(f.Offset) {
			if f.ClickGroup == p.group {
				c.After(time.Duration(f.Offset)*time.Millisecond - c.Now().Sub(p.start))
			}
			if !ok && f.Entrance {
				r.alpha = 0
			}
			out[f.Target] = r
			continue
		}
		u := float32(1)
		if f.ClickGroup == p.group {
			u = min(1, max(0, (ms-float32(f.Offset))/float32(max(1, f.Duration))))
			if u < 1 {
				c.AnimationFrame()
			}
		}
		if f.Entrance || f.Exit {
			r.alpha, r.mask, r.fly, r.zoom, r.direction = 1, 1, 0, 1, f.Direction
			if f.Exit {
				u = 1 - u
			}
			if u <= 0 {
				r.alpha = 0
			}
			switch strings.TrimSuffix(f.Kind, "Out") {
			case "fade":
				r.alpha = u
			case "wipe":
				r.mask = u
			case "zoom":
				r.zoom = u
			case "fly":
				r.fly = 1 - u
			}
		} else {
			switch f.Kind {
			case "motion":
				if len(f.path) > 1 {
					k := u * float32(len(f.path)-1)
					i := min(int(k), len(f.path)-2)
					a, b := f.path[i], f.path[i+1]
					r.x += a.X + (b.X-a.X)*(k-float32(i))
					r.y += a.Y + (b.Y-a.Y)*(k-float32(i))
				}
			case "spin":
				r.rotation += u * f.Amount
			case "grow", "shrink":
				if f.Amount > 0 {
					r.scale = max(.001, min(100, r.scale*(1+u*(f.Amount-1))))
				}
			}
		}
		out[f.Target] = r
	}
	return out
}

func (pose slidePose) apply(box ui.Element, r, group ui.Rect, w *slideDeck, angle float32) {
	if pose.alpha <= 0 {
		box.Opacity(0)
		return
	}
	pose.scale *= pose.zoom
	dx, dy := r.X-group.X+(r.W-group.W)/2, r.Y-group.Y+(r.H-group.H)/2
	x, y := slideVector(dx*pose.scale, dy*pose.scale, pose.rotation)
	x += pose.x*w.width - dx
	y += pose.y*w.height - dy
	switch pose.direction {
	case "r":
		x += pose.fly * (w.width - group.X)
	case "u":
		y -= pose.fly * (group.Y + group.H)
	case "d":
		y += pose.fly * (w.height - group.Y)
	default:
		x -= pose.fly * (group.X + group.W)
	}
	box.Translate(x, y).Rotate(angle+pose.rotation).Scale(pose.scale, pose.scale).Opacity(pose.alpha)
	if pose.mask < 1 {
		mask := theme.TailFadeMaskX(1, max(0, pose.mask-.002), pose.mask, 0)
		switch pose.direction {
		case "r":
			mask.Angle = 270
		case "u":
			mask.Angle = 180
		case "d":
			mask.Angle = 0
		}
		box.MaskLinearGradient(mask)
	}
}

var motionParts = regexp.MustCompile(`[MLCZEmclze]|[+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`)

// Parse PresentationML motion paths once per preview. Coordinates are fractions
// of the slide size. A malformed or very large path never affects the file.
func slideMotionPath(path string) []ui.Point {
	if len(path) > 16384 || strings.IndexFunc(path, func(r rune) bool {
		return !strings.ContainsRune("MLCZEmclze0123456789.-+, \n\r\t", r)
	}) >= 0 {
		return nil
	}
	parts := motionParts.FindAllString(path, 1025)
	if len(parts) < 3 || len(parts) > 1024 || strings.ToUpper(parts[0]) != "M" {
		return nil
	}
	var pts []ui.Point
	var cur, start ui.Point
	cmd := ""
	for len(parts) > 0 {
		if len(parts[0]) == 1 && strings.ContainsAny(parts[0], "MLCZEmclze") {
			cmd, parts = parts[0], parts[1:]
		}
		a := strings.ToUpper(cmd)
		switch a {
		case "":
			return nil
		case "E":
			return pts
		case "Z":
			pts = append(pts, start)
			cur = start
			cmd = ""
			continue
		}
		count := 2
		if a == "C" {
			count = 6
		}
		if len(parts) < count {
			return nil
		}
		var v [6]float32
		for i, s := range parts[:count] {
			x, err := strconv.ParseFloat(s, 32)
			if err != nil || math.Abs(x) > 100 {
				return nil
			}
			v[i] = float32(x)
			if a != cmd {
				if i%2 == 0 {
					v[i] += cur.X
				} else {
					v[i] += cur.Y
				}
			}
		}
		parts = parts[count:]
		if a == "C" {
			for i := 1; i <= 20; i++ {
				t := float32(i) / 20
				u := 1 - t
				pts = append(pts, ui.Point{
					X: u*u*u*cur.X + 3*u*u*t*v[0] + 3*u*t*t*v[2] + t*t*t*v[4],
					Y: u*u*u*cur.Y + 3*u*u*t*v[1] + 3*u*t*t*v[3] + t*t*t*v[5],
				})
			}
		} else {
			pts = append(pts, ui.Point{X: v[0], Y: v[1]})
			if a == "M" {
				start = pts[len(pts)-1]
				if cmd == "M" {
					cmd = "L"
				} else {
					cmd = "l"
				}
			}
		}
		cur = pts[len(pts)-1]
		if len(pts) > 2048 || max(cur.X, cur.Y) > 100 || min(cur.X, cur.Y) < -100 {
			return nil
		}
	}
	return pts
}
