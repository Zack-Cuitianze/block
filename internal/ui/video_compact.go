package ui

import (
	"strings"
	"time"

	"block/internal/icons"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// CompactVideoOptions describes a poster and a one-row player in a narrow panel.
type CompactVideoOptions struct {
	ID, Label string
	Height    float32
	Duration  time.Duration
	Poster    ui.ImageSource
	OnPlay    func()
	OnExpand  func()
	OnDismiss func()
}

// RenderCompactVideo keeps the controls outside the stage's hit target. Only
// pressing the poster requests a player. The owner retains it across expansion.
func RenderCompactVideo(c *ui.Context, player *ui.VideoPlayer, st *VideoControlState, opts CompactVideoOptions) {
	loadVideoIcons()
	pal := theme.Ocean()
	id := opts.ID
	now := c.Now()
	label := opts.Label
	closeLabel := theme.Tr("不看演示", "Skip demo")
	if player != nil {
		closeLabel = theme.Tr("关闭演示", "Close demo")
		label = theme.Tr("继续播放", "Resume")
		if player.Playing() {
			label = theme.Tr("暂停", "Pause")
			c.After(100 * time.Millisecond)
		}
	}
	frame := ui.Box(c.Key(id)).FillWidth().Height(opts.Height).Shrink(0).
		Radius(theme.RadiusLG).Background(pal.LightboxStageBG()).Clip()
	DisableContextMenu(frame)
	frame.Children(func() {
		stage := ui.ButtonBase(c.Key(id + "-stage")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Center().Cursor(ui.CursorPointer).Label(label)
		stage.Children(func() {
			if player != nil {
				ui.Video(c, player).Fill().Fit(ui.Contain).IgnoreInput(true)
			}
			if opts.Poster != nil && (player == nil || !player.Ready()) {
				ui.Image(c, opts.Poster).Absolute().Top(0).Right(0).Bottom(0).Left(0).Fit(ui.Cover).IgnoreInput(true)
			}
			if player == nil || !player.Ready() || player.Buffering() {
				const size = 44
				bg := pal.LightboxChromeBG()
				if stage.Hovered() {
					bg = pal.ImageOverlayBadgeHoverBG()
				}
				ui.Box(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Center().IgnoreInput(true).Children(func() {
					ui.Box(c).Size(size, size).Radius(theme.RadiusPill).Center().Background(bg).Border(1, pal.LightboxChromeBorder()).Children(func() {
						if player == nil {
							ui.Icon(c, svgVidPlay).Size(theme.IconChrome, theme.IconChrome).TextColor(pal.LightboxChromeFG()).Margin(0, 0, 0, theme.Space2)
						} else {
							SparkleLoader(c, theme.IconChrome, pal.LightboxChromeFG(), pal.LightboxChromeMutedFG())
						}
					})
				})
			}
		})
		if player == nil {
			Probe(stage, id+"-play")
			ui.Box(c).Absolute().Left(theme.Space8).Bottom(theme.Space8).Height(theme.LineBody).
				PaddingX(theme.Space6).Radius(theme.RadiusSM).Background(pal.LightboxChromeBG()).Center().IgnoreInput(true).Children(func() {
				compactVideoTime(c, opts.Duration)
			})
		} else {
			Probe(stage, id+"-stage")
			renderCompactVideoDock(c, player, st, opts, now)
		}
		ui.Box(c).Absolute().Top(theme.Space6).Right(theme.Space6).Radius(theme.RadiusPill).Background(pal.LightboxChromeBG()).Children(func() {
			closeBtn := renderLightboxToolbarIcon(c, id+"-dismiss", icons.Close, closeLabel, "", theme.HeightChrome, theme.IconInline, true, false, false, false)
			Probe(closeBtn, id+"-dismiss")
			if closeBtn.Clicked() {
				opts.OnDismiss()
			}
		})
		if stage.Clicked() {
			if player == nil {
				opts.OnPlay()
			} else {
				st.TogglePlayPause(uiVideoTarget{p: player}, now)
			}
		}
	})
}

func compactVideoTime(c *ui.Context, d time.Duration) {
	ApplyUIFontFeatures(ui.Text(c, strings.TrimPrefix(FormatMediaDuration(d), "0")).
		FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(theme.Ocean().LightboxChromeFG()).
		SingleLine().Shrink(0), "tnum")
}

func renderCompactVideoDock(c *ui.Context, player *ui.VideoPlayer, st *VideoControlState, opts CompactVideoOptions, now time.Time) {
	pal := theme.Ocean()
	target := uiVideoTarget{p: player}
	id := opts.ID
	ui.Row(c.Key(id + "-dock")).Absolute().Left(0).Right(0).Bottom(0).Height(theme.HeightControl + theme.Space2).
		PaddingX(theme.Space6).AlignItems(ui.Center).Gap(theme.Space4).Background(pal.LightboxChromeBG()).Children(func() {
		button := func(suffix string, icon *ui.SVG, label string) bool {
			key := id + suffix
			return Probe(renderVideoGlyphButton(c, key, icon, label, "", false, true), key).Clicked()
		}
		playIcon, playTip := svgVidPlay, theme.Tr("继续播放", "Resume")
		if player.Playing() {
			playIcon, playTip = svgVidPause, theme.Tr("暂停", "Pause")
		}
		if button("-play", playIcon, playTip) {
			st.TogglePlayPause(target, now)
		}
		pos := player.Position()
		if st.Scrubbing {
			pos = st.ScrubTarget
		}
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			renderVideoScrubber(c, id+"-scrubber", pal, true, target, st, pos, player.Duration(), nil)
		})
		compactVideoTime(c, pos)
		volumeIcon, volumeTip := svgVidVolHigh, theme.Tr("静音", "Mute")
		if player.Muted() || player.Volume() <= 0.001 {
			volumeIcon, volumeTip = svgVidVolMute, theme.Tr("取消静音", "Unmute")
		}
		if button("-mute", volumeIcon, volumeTip) {
			st.ToggleMute(target, now)
		}
		if button("-expand", svgVidExpand, theme.Tr("放大到整个窗口", "Expand to window")) {
			opts.OnExpand()
		}
	})
}
