package app

import (
	"math"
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
	path []slideMotionSample
	key  string
}

type slideTrack struct {
	id            int
	restart       string
	group, groups int
	start         time.Time
}

type slidePreview struct {
	tracks    map[int]*slideTrack
	triggers  map[string][]*slideTrack
	triggered int
	order     []int // indices in activation order, independent of XML order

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
	if w.pages[w.current].hidden() {
		index := w.visiblePage(w.current+1, 1)
		if index < 0 {
			index = w.visiblePage(0, 1)
		}
		if index < 0 {
			v.playing = false
			c.Invalidate()
			return
		}
		w.selectPage(index)
	}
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
	p.prepare(w.timeline().Effects, w.width, w.height)
	p.beginGroup(0, p.entered.Add(p.duration))
	v.show = p
	c.Invalidate()
}

func (p *slidePreview) prepare(effects []office.Animation, width, height float32) {
	p.tracks = make(map[int]*slideTrack)
	p.triggers = make(map[string][]*slideTrack)
	for _, a := range effects {
		if a.Trigger == "" {
			p.groups = max(p.groups, a.ClickGroup)
		} else {
			track := p.tracks[a.Track]
			if track == nil {
				track = &slideTrack{id: a.Track, restart: a.Restart}
				p.tracks[a.Track] = track
				p.triggers[a.Trigger] = append(p.triggers[a.Trigger], track)
			}
			track.groups = max(track.groups, a.ClickGroup)
		}
		f := slideEffect{Animation: a, key: a.Target}
		if a.ParagraphStart != 0 {
			f.key += "@" + strconv.Itoa(a.ParagraphStart) + "-" + strconv.Itoa(a.ParagraphEnd)
		}
		if a.Kind == "motion" {
			f.path = motionSamples(office.MotionPath(a.Path), width, height)
		}
		p.order = append(p.order, len(p.effects))
		p.effects = append(p.effects, f)
	}
	p.updateHint()
}

func (p *slidePreview) updateHint() {
	p.waitFor = ""
	for _, f := range p.effects {
		if tr := p.tracks[f.Track]; tr != nil && tr.group < tr.groups {
			p.waitFor = f.Trigger
			return
		}
	}
}

// Interactive sequences have their own clock. Triggering one neither seeks
// the main sequence nor stops the animations on another trigger.
func (p *slidePreview) trigger(id string, now time.Time) {
	for _, tr := range p.triggers[id] {
		if tr.group == tr.groups {
			if tr.restart == "never" || tr.restart == "whenNotActive" && p.trackPlaying(tr, now) {
				continue
			}
			tr.group = 0
		}
		tr.group++
		p.activate(tr.id, tr.group)
		tr.start = maxTime(now, p.entered.Add(p.duration))
	}
	p.triggered++
	p.updateHint()
}

func (p *slidePreview) trackPlaying(tr *slideTrack, now time.Time) bool {
	for _, f := range p.effects {
		if f.WaitingForEvent || f.Track != tr.id || f.ClickGroup != tr.group {
			continue
		}
		elapsed := now.Sub(tr.start) - time.Duration(f.Offset)*time.Millisecond
		if _, done := f.Progress(float64(elapsed) / float64(time.Millisecond)); !done {
			return true
		}
	}
	return false
}

// Preserve the order within a click group. A later click takes precedence
// over held effects on the same object, even when it restarts an earlier
// branch of the timeline and even if both clicks have the same timestamp.
func (p *slidePreview) activate(track, group int) {
	keep := p.order[:0]
	for _, i := range p.order {
		f := &p.effects[i]
		if f.Track != track || f.ClickGroup != group {
			keep = append(keep, i)
		}
	}
	for i := range p.effects {
		f := &p.effects[i]
		if f.Track == track && f.ClickGroup == group {
			keep = append(keep, i)
		}
	}
	p.order = keep
}

func (p *slidePreview) beginGroup(index int, now time.Time) {
	p.activate(0, index)
	p.group = index
	p.start = now
	p.finish = 0
	for _, f := range p.effects {
		if !f.WaitingForEvent && f.Trigger == "" && f.ClickGroup == index {
			p.finish = max(p.finish, time.Duration(f.Offset+f.Span())*time.Millisecond)
		}
	}
}

func (w *slideDeck) advance(c *ui.Context, s *TabSurface, forward bool) {
	p := &s.office.show
	switch {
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
		bui.FadeText(c, theme.Tr("可点击 ", "Optional click ")+name).MaxWidth(min(180, width-460)).FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
	}
	if officeButton(c, "ppt-previous-step", icons.ArrowLeft, theme.Tr("上一步", "Previous step")) || c.Shortcut(0, ui.KeyLeft) {
		w.advance(c, s, false)
		return
	}
	if officeButton(c, "ppt-next-step", icons.ArrowRight, theme.Tr("下一步", "Next step")) || c.Shortcut(0, ui.KeyRight) || c.Shortcut(0, ui.KeySpace) {
		w.advance(c, s, true)
		return
	}
	if p.advance > 0 && p.group == p.groups && w.visiblePage(w.current+1, 1) >= 0 {
		left := p.advance + p.finish - c.Now().Sub(p.start)
		if left <= 0 {
			w.navigate(c, s, w.current+1)
		} else {
			c.After(left)
		}
	}
}

type paragraphPose struct {
	first, last int
	pose        slidePose
}

func neutralPose() slidePose {
	return slidePose{alpha: 1, scale: 1, zoom: 1, mask: 1}
}

type slidePose struct {
	paragraphs []paragraphPose

	alpha, scale, zoom, mask, rotation, x, y, fly float32
	direction                                     string
}

// A click starts its own time origin, including for all simultaneous and
// delayed effects attached to it. Previous groups hold their final values.
func (p *slidePreview) poses(c *ui.Context) map[string]slidePose {
	out := make(map[string]slidePose)
	now := c.Now()
	// Before any activation the first declared build determines visibility.
	// A pending trigger should never hide a result from a different track.
	for _, f := range p.effects {
		if _, ok := out[f.key]; !ok {
			initial := neutralPose()
			if f.Entrance {
				initial.alpha = 0
			}
			out[f.key] = initial
		}
	}
	for _, idx := range p.order {
		f := &p.effects[idx]
		if f.WaitingForEvent {
			continue
		}
		group, start := p.group, p.start
		if tr := p.tracks[f.Track]; tr != nil {
			group, start = tr.group, tr.start
		}
		r := out[f.key]
		elapsed := now.Sub(start) - time.Duration(f.Offset)*time.Millisecond
		if f.ClickGroup > group || f.ClickGroup == group && elapsed < 0 {
			if f.ClickGroup == group {
				c.After(-elapsed)
			}
			continue
		}
		ms := math.Inf(1)
		if f.ClickGroup == group {
			ms = float64(elapsed) / float64(time.Millisecond)
		}
		u, done := f.Progress(ms)
		if !done {
			c.AnimationFrame()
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
				offset := motionAt(f.path, u)
				r.x += offset.X
				r.y += offset.Y
			case "spin":
				r.rotation += u * f.Amount
			case "grow", "shrink":
				if f.Amount > 0 {
					r.scale = max(.001, min(100, r.scale*(1+u*(f.Amount-1))))
				}
			}
		}
		out[f.key] = r
	}
	// Text builds animate the indicated paragraph range, preserving the
	// frame, other bullet points and the layout reserved by hidden lines.
	for _, f := range p.effects {
		if f.ParagraphStart == 0 {
			continue
		}
		pose, ok := out[f.key]
		if !ok {
			continue
		}
		delete(out, f.key)
		parent, ok := out[f.Target]
		if !ok {
			parent = neutralPose()
		}
		parent.paragraphs = append(parent.paragraphs, paragraphPose{f.ParagraphStart, f.ParagraphEnd, pose})
		out[f.Target] = parent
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
