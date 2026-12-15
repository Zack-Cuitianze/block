package ui

import (
	"fmt"
	"math"
	"time"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// renderVideoCapsuleDock draws the floating player controls as one glass capsule in the titlebar's
// design language: play · seek · time · scrubber · duration · volume · speed · fullscreen.
func renderVideoCapsuleDock(c *ui.Context, player *ui.VideoPlayer, st *VideoControlState, opts VideoPlayerOptions, now time.Time, theater bool) {
	pal := theme.Ocean()
	target := uiVideoTarget{p: player}
	interact := func() {
		if opts.OnInteract != nil {
			opts.OnInteract()
		}
	}
	muted := func() ui.Color {
		if theater {
			return pal.LightboxChromeMutedFG()
		}
		return pal.TextSecondary
	}()

	wrap := ui.Column(c.Key(opts.ID + "-dock")).Absolute().
		Left(theme.Space12).Right(theme.Space12).Bottom(max(opts.BottomInset, theme.Space12)).
		AlignItems(ui.Center).Gap(theme.Space6).Transition(videoChromeTransition())
	st.DockHovered = wrap.Hovered()
	wrap.Children(func() {
		if st.SpeedMenuOpen {
			renderVideoSpeedCapsule(c, opts.ID+"-speed-tray", st, target, now, theater)
		}

		capsule := ui.Row(c.Key(opts.ID+"-capsule")).FillWidth().MaxWidth(theme.VideoDockMaxWidth).
			Padding(0, theme.Space8, 0, theme.Space4).Gap(theme.Space4).AlignItems(ui.Center)
		if opts.OnPrev != nil {
			capsule.Padding(0, theme.Space8, 0, theme.Space8)
		}
		videoCapsuleSurface(capsule, theater)
		capsule.Children(func() {
			dur := player.Duration()
			pos := player.Position()
			if player.Ended() && dur > 0 {
				pos = dur
			}
			if st.Scrubbing {
				pos = st.ScrubTarget
			}

			playIcon, playTip := svgVidPlay, theme.Tr("播放", "Play")
			if player.Playing() {
				playIcon, playTip = svgVidPause, theme.Tr("暂停", "Pause")
			} else if player.Ended() {
				playIcon, playTip = svgVidReplay, theme.Tr("重新播放", "Replay")
			}
			renderVideoSiblingButton(c, opts, theater, false)
			playBtn := renderVideoPlayButton(c, opts.ID+"-play", playIcon, playTip, theater)
			if opts.PlayProbeID != "" {
				Probe(playBtn, opts.PlayProbeID)
			}
			if playBtn.Clicked() {
				interact()
				st.TogglePlayPause(target, now)
			}
			renderVideoSiblingButton(c, opts, theater, true)
			if opts.OnPrev != nil || opts.OnNext != nil {
				ui.Box(c).Width(theme.Space4)
			}
			if renderVideoGlyphButton(c, opts.ID+"-rew", svgVidRewind, theme.Tr("后退 5 秒", "Rewind 5s"), "←", false, theater).Clicked() {
				interact()
				st.SeekBy(target, -videoSeekStep, now)
			}
			if renderVideoGlyphButton(c, opts.ID+"-fwd", svgVidForward, theme.Tr("快进 5 秒（按住 → 3 倍速）", "Forward 5s (Hold → for 3x)"), "→", false, theater).Clicked() {
				interact()
				st.SeekBy(target, videoSeekStep, now)
			}

			timeText := func(key string, d time.Duration) {
				ApplyUIFontFeatures(ui.Text(c.Key(key), FormatMediaDuration(d)).
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					TextColor(muted).SingleLine().Shrink(0), "tnum")
			}
			ui.Box(c.Key("dock-gap-l")).Width(theme.Space4)
			timeText("dock-pos", pos)
			ui.Box(c.Key("dock-scrubber-wrap")).Grow(1).MinWidth(theme.VideoVolumeSliderW).Children(func() {
				renderVideoScrubber(c, opts.ID+"-scrubber", pal, theater, target, st, pos, dur, opts.OnInteract)
			})
			if dur > 0 {
				timeText("dock-dur", dur)
			}
			ui.Box(c.Key("dock-gap-r")).Width(theme.Space4)

			vol := player.Volume()
			isMuted := player.Muted() || vol <= 0.001
			volIcon, volTip := svgVidVolHigh, theme.Tr("静音", "Mute")
			if isMuted {
				volIcon, volTip = svgVidVolMute, theme.Tr("取消静音", "Unmute")
			} else if vol < 0.5 {
				volIcon = svgVidVolLow
			}
			if renderVideoGlyphButton(c, opts.ID+"-mute", volIcon, volTip, "M", false, theater).Clicked() {
				interact()
				st.ToggleMute(target, now)
			}
			renderVideoVolumeSlider(c, opts.ID+"-vol", pal, theater, target, st, vol, isMuted, opts.OnInteract)

			shownRate := st.effectiveBaseRate(target)
			if st.BoostActive {
				shownRate = videoBoostRate
			}
			speedActive := st.BoostActive || st.SpeedMenuOpen || math.Abs(shownRate-1.0) > 0.01
			speedBtn := renderVideoTextPill(c, opts.ID+"-speed", formatPlaybackRate(shownRate), theme.Tr("倍速", "Speed"), speedActive, theater)
			RichTooltip(c, speedBtn, TooltipSpec{
				Placement: TooltipAbove,
				Rows: []TooltipRow{
					{Trigger: theme.Tr("切换播放倍速", "Playback speed"), Shortcut: "< / >"},
					{Trigger: theme.Tr("按住右键 / → 3x 倍速", "Hold Right / → for 3x")},
				},
			})
			if speedBtn.Clicked() {
				interact()
				st.SpeedMenuOpen = !st.SpeedMenuOpen
			}

			if opts.OnToggleFullscreen != nil {
				fsIcon, fsTip := svgVidExpand, theme.Tr("全屏", "Fullscreen")
				if opts.IsFullscreen {
					fsIcon, fsTip = svgVidExitExpand, theme.Tr("退出全屏", "Exit Fullscreen")
				}
				if renderVideoGlyphButton(c, opts.ID+"-fullscreen", fsIcon, fsTip, "F", opts.IsFullscreen, theater).Clicked() {
					interact()
					opts.OnToggleFullscreen()
				}
			}
			if opts.OnOpenExternal != nil {
				var openBtn ui.Element
				tip := theme.Tr("用默认播放器打开", "Open in default player")
				if theater {
					openBtn = renderLightboxToolbarIcon(c, opts.ID+"-open-ext", icons.LinkOpen, tip, "", theme.IconButtonBox, theme.IconInline, true, false, false, false)
				} else {
					openBtn = IconButton(c, icons.LinkOpen, IconButtonOptions{
						ID:       opts.ID + "-open-ext",
						Label:    tip,
						Tooltip:  tip,
						Size:     theme.IconButtonBox,
						IconSize: theme.IconInline,
						Radius:   theme.RadiusPill,
					})
				}
				if openBtn.Clicked() {
					player.Pause()
					opts.OnOpenExternal()
				}
			}
		})
	})
}

// renderVideoTextPill is a ghost pill button holding short text, as the speed control.
func renderVideoTextPill(c *ui.Context, id, text, label string, active, theater bool) ui.Element {
	pal := theme.Ocean()
	btn := ui.ButtonBase(c.Key(id)).Height(theme.IconButtonBox).PaddingX(theme.Space8).
		Center().Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(label).FocusRing(false)
	hovered, pressed := btn.Hovered(), btn.Pressed()
	bg, fg := ui.Transparent, pal.TextSecondary
	if theater {
		fg = pal.LightboxChromeMutedFG()
		switch {
		case active || pressed:
			bg, fg = pal.LightboxChromeActive(), pal.LightboxChromeFG()
		case hovered:
			bg, fg = pal.LightboxChromeHover(), pal.LightboxChromeFG()
		}
	} else {
		switch {
		case active || pressed:
			bg, fg = pal.Selected, pal.Text
		case hovered:
			bg, fg = pal.Hover, pal.Text
		}
	}
	AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	btn.Children(func() {
		ApplyUIFontFeatures(ui.Text(c, text).
			FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
			FontWeight(theme.WeightControl).TextColor(fg).SingleLine(), "tnum")
	})
	return btn
}

// renderVideoSpeedCapsule is the small capsule of playback rates floating above the dock.
func renderVideoSpeedCapsule(c *ui.Context, id string, st *VideoControlState, target videoControlTarget, now time.Time, theater bool) {
	cur := st.effectiveBaseRate(target)
	tray := ui.Row(c.Key(id)).PaddingX(theme.Space6).Gap(theme.Space2).AlignItems(ui.Center).
		Transition(videoBadgeTransition())
	videoCapsuleSurface(tray, theater)
	tray.Children(func() {
		for _, rate := range videoPlaybackRates {
			r := rate
			lbl := formatPlaybackRate(r)
			btn := renderVideoTextPill(c, fmt.Sprintf("%s-%s", id, lbl), lbl, lbl, math.Abs(cur-r) < 0.01, theater)
			if btn.Clicked() {
				st.SetBaseRate(target, r, now)
				st.SpeedMenuOpen = false
			}
		}
	})
}
