package ui

import (
	"math"
	"time"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

const (
	videoPulseDuration    = 520 * time.Millisecond
	videoConfettiDuration = 1400 * time.Millisecond
	videoSpamWindow       = 2 * time.Second
	videoSpamCount        = 6
	videoConfettiPieces   = 18
)

// notePlayToggle records a play/pause for the center pulse and the rapid-toggle easter egg.
func (s *VideoControlState) notePlayToggle(playing bool, now time.Time) {
	s.pulseAt = now
	s.pulsePlaying = playing
	if s.toggleBurstAt.IsZero() || now.Sub(s.toggleBurstAt) > videoSpamWindow {
		s.toggleBurstAt = now
		s.toggleBurst = 0
	}
	s.toggleBurst++
	if s.toggleBurst == videoSpamCount {
		s.showOSD(theme.Tr("手速真快，歇会儿吧", "Easy there, speedy fingers"), now)
	}
}

// videoChromeFG returns the primary foreground for player chrome: light over the theater stage, ink otherwise.
func videoChromeFG(pal theme.Palette, theater bool) ui.Color {
	if theater {
		return pal.LightboxChromeFG()
	}
	return pal.Text
}

// videoCapsuleSurface styles el as a floating capsule in the titlebar's design language.
func videoCapsuleSurface(el ui.Element, theater bool) ui.Element {
	if theater {
		if theme.GlassShellEnabled() {
			return FloatingSurface(el, FloatingMediaToolbar).Height(theme.GlassCapsuleHeight).Radius(theme.RadiusPill)
		}
		return SolidMediaCapsuleSurface(el)
	}
	if theme.GlassShellEnabled() {
		return GlassCapsuleSurface(el)
	}
	return SolidCapsuleSurface(el)
}

// renderVideoCenterBadge draws the large paused/ended button over the stage: a quiet capsule-glass disc.
func renderVideoCenterBadge(c *ui.Context, key string, glyph *ui.SVG, theater bool) {
	pal := theme.Ocean()
	size := theme.VideoPlayBadgeSize
	nudge := float32(0)
	if glyph == svgVidPlay {
		nudge = theme.Space2 // a triangle's optical centre sits right of its box centre
	}
	ui.Box(c.Key(key)).Absolute().Top(0).Right(0).Bottom(0).Left(0).Center().IgnoreInput(true).
		Transition(videoBadgeTransition()).Children(func() {
		disc := ui.Box(c).Size(size, size).Center()
		switch {
		case theater && theme.GlassShellEnabled():
			FloatingSurface(disc, FloatingMediaChrome)
		case theater:
			SolidMediaCapsuleSurface(disc)
		case theme.GlassShellEnabled():
			GlassCapsuleSurface(disc)
		default:
			SolidCapsuleSurface(disc)
		}
		disc.Size(size, size).Radius(theme.RadiusPill)
		disc.Children(func() {
			if glyph != nil {
				ui.Icon(c, glyph).Size(theme.VideoPlayBadgeGlyph, theme.VideoPlayBadgeGlyph).
					TextColor(videoChromeFG(pal, theater)).Margin(0, 0, 0, nudge)
			}
		})
	})
}

// renderVideoPlayButton draws the dock's primary play/pause/replay control as an ink-filled disc.
func renderVideoPlayButton(c *ui.Context, id string, glyph *ui.SVG, tip string, theater bool) ui.Element {
	pal := theme.Ocean()
	size := theme.VideoPlayButtonSize
	btn := ui.ButtonBase(c.Key(id)).Size(size, size).Center().
		Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(tip).FocusRing(false)
	hovered, pressed := btn.Hovered(), btn.Pressed()
	bg, fg := pal.Text, pal.Paper
	if theater {
		bg, fg = pal.LightboxChromeFG(), pal.LightboxStageBG()
	}
	if pressed || hovered {
		bg = bg.Alpha(0.86)
	}
	AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	scale := float32(1)
	if pressed {
		scale = 0.92
	}
	scale = btn.AnimateTo("press", scale, SpringTactile)
	btn.Scale(scale, scale)
	RichTooltip(c, btn, TooltipSpec{
		Placement: TooltipAbove,
		Rows:      []TooltipRow{{Trigger: tip, Shortcut: "Space"}},
	})
	nudge := float32(0)
	if glyph == svgVidPlay {
		nudge = 1
	}
	btn.Children(func() {
		if glyph != nil {
			ui.Icon(c, glyph).Size(theme.IconInline, theme.IconInline).TextColor(fg).Margin(0, 0, 0, nudge)
		}
	})
	return btn
}

// renderVideoPulse draws the brief ripple in the stage centre after play/pause.
func renderVideoPulse(c *ui.Context, key string, st *VideoControlState, now time.Time, theater bool) {
	if st.pulseAt.IsZero() {
		return
	}
	el := now.Sub(st.pulseAt)
	if el < 0 || el >= videoPulseDuration {
		return
	}
	c.After(16 * time.Millisecond)
	t := float32(el) / float32(videoPulseDuration)
	ease := 1 - (1-t)*(1-t)*(1-t)
	pal := theme.Ocean()
	ring := videoChromeFG(pal, theater || pal.Dark).Alpha(0.45 * (1 - t))
	if !theater && !pal.Dark {
		ring = pal.Paper.Alpha(0.7 * (1 - t))
	}
	var glyph *ui.SVG
	if st.pulsePlaying {
		glyph = svgVidPlay
	}
	fg := ring.Alpha(0.9 * (1 - t))
	ui.Box(c.Key(key)).Absolute().Top(0).Right(0).Bottom(0).Left(0).Center().IgnoreInput(true).Opacity(1).Children(func() {
		box := ui.Box(c).Size(theme.VideoPulseSize, theme.VideoPulseSize).Center()
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
			rad := theme.VideoPlayBadgeSize*0.5 + (r.W*0.5-theme.VideoPlayBadgeSize*0.5)*ease
			circle := &ui.Path{}
			circle.Circle(cx, cy, rad)
			p.StrokePath(circle, theme.VideoPlayRingWidth*(1-t*0.6), ring)
		})
		box.Children(func() {
			if glyph != nil {
				s := theme.VideoPlayBadgeGlyph * (1 + 0.25*ease)
				ui.Icon(c, glyph).Size(s, s).TextColor(fg)
			}
		})
	})
}

// renderVideoConfetti scatters a short burst of sparks when a video plays to its natural end.
func renderVideoConfetti(c *ui.Context, key string, st *VideoControlState, now time.Time) {
	if st.confettiAt.IsZero() {
		return
	}
	el := now.Sub(st.confettiAt)
	if el < 0 || el >= videoConfettiDuration {
		return
	}
	c.After(16 * time.Millisecond)
	t := float32(el) / float32(videoConfettiDuration)
	pal := theme.Ocean()
	colors := []ui.Color{pal.Accent, pal.Success, pal.Warning, pal.AccentHover, pal.Danger}
	ui.Box(c.Key(key)).Absolute().Top(0).Right(0).Bottom(0).Left(0).IgnoreInput(true).Opacity(1).Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		ease := 1 - (1-t)*(1-t)
		reach := theme.VideoPulseSize * 0.9
		for i := 0; i < videoConfettiPieces; i++ {
			a := 2*math.Pi*float64(i)/videoConfettiPieces + float64(i%3)*0.17
			dist := theme.VideoPlayBadgeSize*0.6 + reach*ease*(0.7+0.3*float32(i%4)/3)
			fall := theme.Space24 * t * t // a little gravity
			x := cx + dist*float32(math.Cos(a))
			y := cy + dist*float32(math.Sin(a)) + fall
			s := theme.Space6 * (1 - 0.5*t)
			col := colors[i%len(colors)].Alpha(1 - t)
			rad := s * 0.5
			if i%2 == 1 {
				rad = s * 0.2
			}
			p.Fill(ui.Rect{X: x - s*0.5, Y: y - s*0.5, W: s, H: s}, col, rad)
		}
	})
}

// renderVideoContextMenu draws the stage's right-click menu (loop, fill) at the pointer.
func renderVideoContextMenu(c *ui.Context, id string, player *ui.VideoPlayer, st *VideoControlState, opts VideoPlayerOptions, now time.Time) {
	if !st.menuOpen || player == nil {
		return
	}
	target := uiVideoTarget{p: player}
	closeMenu := func() { st.menuOpen = false }
	loopIcon := icons.Refresh
	var items []MenuItemSpec
	if opts.InLightbox && opts.OnToggleFullscreen != nil {
		fsIcon := icons.Maximize
		fsLabel := theme.Tr("全屏", "Fullscreen")
		if opts.IsFullscreen {
			fsLabel = theme.Tr("退出全屏", "Exit Fullscreen")
		}
		items = append(items, MenuItemSpec{
			ID:       id + "-fullscreen",
			Label:    fsLabel,
			Shortcut: "F",
			Icon:     &fsIcon,
			OnClick: func() {
				closeMenu()
				opts.OnToggleFullscreen()
			},
		})
	}
	items = append(items, MenuItemSpec{
		ID:       id + "-loop",
		Label:    theme.Tr("循环播放", "Loop"),
		Shortcut: "R",
		Icon:     &loopIcon,
		Checked:  player.Loop(),
		OnClick: func() {
			st.ToggleLoop(target, now)
			closeMenu()
		},
	})
	if opts.InLightbox && opts.OnToggleFill != nil {
		fillIcon := icons.Image
		items = append(items, MenuItemSpec{
			ID:      id + "-fill",
			Label:   theme.Tr("铺满画面", "Fill Frame"),
			Icon:    &fillIcon,
			Checked: opts.FillMode,
			OnClick: func() {
				opts.OnToggleFill()
				closeMenu()
			},
		})
	}
	if opts.OnPrev != nil || opts.OnNext != nil {
		items = append(items, MenuItemSpec{Separator: true})
	}
	if opts.OnPrev != nil {
		prevIcon := icons.ChevronLeft
		items = append(items, MenuItemSpec{
			ID:       id + "-prev",
			Label:    theme.Tr("上一个视频", "Previous Video"),
			Shortcut: "⇧P",
			Icon:     &prevIcon,
			OnClick: func() {
				closeMenu()
				opts.OnPrev()
			},
		})
	}
	if opts.OnNext != nil {
		nextIcon := icons.ChevronRight
		items = append(items, MenuItemSpec{
			ID:       id + "-next",
			Label:    theme.Tr("下一个视频", "Next Video"),
			Shortcut: "⇧N",
			Icon:     &nextIcon,
			OnClick: func() {
				closeMenu()
				opts.OnNext()
			},
		})
	}
	FloatingMenuList(c, FloatingMenuOptions{
		ID:      id,
		Spec:    PlaceAtPoint(st.menuX, st.menuY),
		Width:   MenuPx(theme.VideoMenuWidth),
		Items:   items,
		Cursor:  &st.menuCursor,
		OnClose: closeMenu,
	})
}
