package app

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"block/internal/icons"
	"block/internal/modals"
	"block/internal/theme"
	blockui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

func showTitlebarUpdate(status updater.Status) bool {
	switch status {
	case updater.StatusDownloading, updater.StatusReady, updater.StatusInstalling:
		return true
	default:
		return false
	}
}

type titlebarUpdateSlot struct {
	shown, target, numberW, gap float32
}

func titlebarUpdateLabel(snap updater.Indicator) string {
	switch snap.Status {
	case updater.StatusDownloading:
		return fmt.Sprintf("%d%%", snap.Percent)
	case updater.StatusReady:
		return theme.Tr("重启更新", "Restart to Update")
	case updater.StatusInstalling:
		return theme.Tr("正在重启…", "Restarting…")
	}
	return ""
}

// Measure the localized button at its final size. Only a status change (or
// a change of language or typeface) gives the rail a new width to animate.
func planTitlebarUpdate(c *ui.Context, bar ui.Element, p TitlebarProps) titlebarUpdateSlot {
	_, gap := titlebarButtonMetrics()
	slot := titlebarUpdateSlot{gap: gap}
	if p.InSettings {
		slot.gap = theme.Space8
		if theme.GlassShellEnabled() {
			slot.gap = theme.Space6
		}
		if p.SidebarWide && p.RenderSettingsTrailing == nil {
			slot.gap = 0
		}
	}
	if showTitlebarUpdate(p.Update.Status) {
		text, icon := titlebarUpdateLabel(p.Update), theme.IconAction
		features := theme.UIFontFeatures()
		if p.Update.Status == updater.StatusDownloading {
			text = "100%"
			features = append(features, "tnum")
		} else if p.Update.Status == updater.StatusInstalling {
			icon = theme.IconMicro
		}
		w, _ := c.MeasureText(0, ui.Span{Text: text, Size: theme.FontSmall, Weight: theme.WeightControl, Features: strings.Join(features, ",")})
		w = float32(math.Ceil(float64(w)))
		if p.Update.Status == updater.StatusDownloading {
			slot.numberW = w
		}
		slot.target = 2*theme.Space8 + icon + theme.Space6 + w + slot.gap
	}
	slot.shown = blockui.SpringPanelTo(bar, "update-width", slot.target)
	return slot
}

func renderTitlebarUpdate(c *ui.Context, p TitlebarProps) {
	s := p.updateSlot
	if s.shown <= 0 && s.target <= 0 {
		return
	}
	// The slot owns the gap all the way to zero. Neither the ring nor the
	// wider restart label can cover the preceding control.
	size, _ := titlebarButtonMetrics()
	slot := ui.Row(c.Key("titlebar-update-slot")).Width(max(0, s.shown-s.gap)).
		Margin(0, 0, 0, min(0, s.shown-s.gap)).Height(size).Shrink(0).ClipX()
	if m := p.MenuState; m != nil && !p.InSettings {
		m.tailExtraW += s.shown
		m.railRemaining += s.target - s.shown
	}
	if s.target <= 0 {
		return
	}
	settled := s.shown == s.target
	slot.Children(func() {
		// Different identities cancel a pending press on the progress button.
		// Until the slot settles the replacement accepts no press at all.
		action := ui.Row(c.Key("update:" + string(p.Update.Status))).Absolute().Right(0).Top(0).Bottom(0).
			Width(s.target - s.gap).AlignItems(ui.Center).IgnoreInput(!settled)
		if !c.Preferences().ReduceMotion && !testing.Testing() {
			action.Transition(ui.ElementTransition{
				Colors: true, AfterExits: true,
				Duration: 90 * time.Millisecond, ExitDuration: 60 * time.Millisecond,
				Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
			})
			if !settled {
				action.Opacity(smoothStep((s.shown/s.target - 0.7) / 0.3))
			}
		}
		action.Children(func() { renderTitlebarUpdateButton(c, p, settled) })
	})
}

func renderTitlebarUpdateButton(c *ui.Context, p TitlebarProps, settled bool) {
	snap := p.Update
	if !showTitlebarUpdate(snap.Status) {
		return
	}

	opts := blockui.ActionButtonOptions{
		ID:                "titlebar-update-action",
		Label:             titlebarUpdateLabel(snap),
		Style:             blockui.ButtonGhost,
		Width:             p.updateSlot.target - p.updateSlot.gap,
		TabularLabelWidth: p.updateSlot.numberW,
		Height:            theme.HeightChrome,
		PaddingX:          theme.Space8,
		Radius:            theme.RadiusSM,
	}
	if theme.GlassShellEnabled() {
		opts.InCapsule = true
		opts.Radius = theme.RadiusPill
	}
	var action func()
	var tooltipRows []blockui.TooltipRow
	switch snap.Status {
	case updater.StatusDownloading:
		row1 := blockui.TooltipRow{
			Trigger: theme.Tr("正在下载更新", "Downloading update"),
		}
		if snap.LatestVersion != "" {
			row1.Trigger = theme.Tr("正在下载", "Downloading")
			row1.Badge = "v" + snap.LatestVersion
			row1.BadgeTone = blockui.TooltipToneAccent
			row1.BadgeMono = true
		}
		tooltipRows = append(tooltipRows, row1)
		speed, remaining := modals.UpdaterDownloadRate(snap, theme.IsEn())
		if speed != "" || remaining != "" {
			tooltipRows = append(tooltipRows, blockui.TooltipRow{
				Badge:     speed,
				BadgeMono: true,
				Detail:    remaining,
			})
		}
		opts.AccessibilityLabel = theme.Tr("查看更新下载进度", "View update download progress") + " " + opts.Label
		opts.LeadingCustom = func(size float32, _ theme.IconColors, _ bool) {
			blockui.UpdateProgressRing(c, size, snap.Percent)
		}
		action = p.OnOpenUpdater
	case updater.StatusReady:
		refresh := icons.Refresh
		opts.Leading = &refresh
		opts.Style = blockui.ButtonPrimary
		action = p.OnInstallUpdate
	case updater.StatusInstalling:
		opts.Loading = true
	}
	btn := blockui.ActionButtonWithOptions(c, opts).Shrink(0)
	if settled && len(tooltipRows) > 0 {
		blockui.RichTooltip(c, btn, blockui.TooltipSpec{
			Placement: blockui.TooltipBelow,
			Rows:      tooltipRows,
		})
	}
	if settled && btn.Clicked() && action != nil {
		action()
	}
}
