package export

import (
	"fmt"
	"time"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const largePNGBytes = 10_000_000

// These choices belong to a single measured export, not to the next note.
type pngSaveState struct {
	large, small, menu, pending bool
	smallLabel                  string
	smallFailed                 bool
	savedSize                   string
	savedUntil                  time.Time
}

func exportSizeLabel(format model.ExportFormat, n int) string {
	if format == model.ExportPNG && n >= 1_000_000 {
		return fmt.Sprintf("%.1f MB", float64(n)/1_000_000)
	}
	return bui.FormatBytesIEC(uint64(n))
}

func (c *Controller) renderSaveButton(ctx *ui.Context, pal theme.Palette, format model.ExportFormat, busy bool) {
	c.mu.Lock()
	opt, original, saving, key := c.pngSave, c.sizeLabel, c.saving, c.sizeKey
	c.mu.Unlock()
	label := saveButtonLabel(format)
	confirmed := !busy && opt.savedSize != "" && time.Now().Before(opt.savedUntil)
	split := format == model.ExportPNG && opt.large && !busy && !confirmed
	fg, bg := pal.InkPrimaryColors(false, false)
	row := ui.Row(ctx.Key("export-save-row")).FillWidth().Height(38).AlignItems(ui.Center)
	if split || saving || opt.pending || confirmed {
		radius := theme.RadiusMD
		if theme.GlassShellEnabled() {
			radius = theme.RadiusPill
		}
		row.Background(bg).Radius(radius).Clip()
	}
	row.Children(func() {
		if confirmed {
			text := theme.Tr("已保存", "Saved") + "  " + opt.savedSize
			row.Background(pal.SuccessSurface).Label(text).Justify(ui.Center).Gap(theme.Space6)
			bui.Probe(row, "export-saved")
			icons.DrawAnimated(ctx.Key("export-saved-icon"), icons.Check, theme.IconAction, pal.MonoIconColors(pal.Success), false)
			ui.Text(ctx, text).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Success).SingleLine()
			return
		}
		if saving || opt.pending {
			text := theme.Tr("正在保存…", "Saving…")
			if opt.pending {
				text = theme.Tr("正在准备图片…", "Preparing image…")
			}
			bar := bui.ProgressBarIndeterminate(ctx, "export-saving", 38, fg.Alpha(0.2)).Absolute().Left(0).Right(0).Top(0).Background(ui.Transparent).Label(text)
			bui.Probe(bar, "export-saving")
			ui.Text(ctx, text).FillWidth().TextAlign(ui.Center).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(fg).SingleLine()
			return
		}
		if !split {
			if renderFooterButton(ctx, pal, "export-save", label, icons.Download, true, busy).Clicked() {
				c.triggerSave()
			}
			return
		}
		label = theme.Tr("保存原图", "Save Original") + "  " + original
		if opt.small {
			label = theme.Tr("保存小图", "Save Small") + "  " + opt.smallLabel
		}
		download := icons.Download
		save := bui.ActionButtonWithOptions(ctx, bui.ActionButtonOptions{ID: "export-save", Label: label, Leading: &download, Style: bui.ButtonPrimary, Height: 38, PaddingX: theme.Space6, Grow: 1, Truncate: true})
		if save.Clicked() {
			c.triggerSave()
			return
		}
		bui.VDivider(ctx, theme.Space20).Background(fg.Alpha(0.3))
		glyph := icons.ChevronDown
		if opt.menu {
			glyph = icons.ChevronUp
		}
		tip := theme.Tr("选择图片大小", "Choose image size")
		arrow := bui.ActionButtonWithOptions(ctx, bui.ActionButtonOptions{
			ID: "export-png-size", AccessibilityLabel: tip, Style: bui.ButtonPrimary,
			Leading: &glyph, Height: 38, Width: 38,
		}).Gap(0).Shrink(0)
		if !opt.menu {
			bui.Tooltip(ctx, arrow, tip)
		}
		if arrow.Clicked() {
			c.mu.Lock()
			c.pngSave.menu = !opt.menu
			c.mu.Unlock()
			c.pngCursor = 0
			if opt.small {
				c.pngCursor = 1
			}
			ctx.Invalidate()
		}
	})
	if !split || !opt.menu {
		return
	}
	closeMenu := func() {
		c.mu.Lock()
		c.pngSave.menu = false
		c.mu.Unlock()
		ctx.Invalidate()
	}
	choose := func(small bool) {
		c.mu.Lock()
		if c.currentSizeKeyLocked() == key && !c.actionRunning && (!small || c.pngSave.smallLabel != "") {
			c.pngSave.small = small
			c.notice, c.savedPath, c.copied = "", "", false
		}
		c.mu.Unlock()
		closeMenu()
	}
	hint := opt.smallLabel
	if opt.smallFailed {
		hint = theme.Tr("不可用", "Unavailable")
	} else if hint == "" {
		hint = theme.Tr("计算中…", "Sizing…")
	}
	items := []bui.MenuItemSpec{
		{ID: "export-png-original", Label: theme.Tr("原图", "Original"), Hint: original, Checked: !opt.small, OnClick: func() { choose(false) }},
		{ID: "export-png-small", Label: theme.Tr("小图（清晰度稍低）", "Small (less detail)"), Hint: hint, Checked: opt.small, Disabled: opt.smallLabel == "", OnClick: func() { choose(true) }},
	}
	bui.WithMenuScale(1, func() {
		bounds := row.Bounds()
		bui.FloatingMenuList(ctx, bui.FloatingMenuOptions{ID: "export-png-menu", Spec: bui.PlaceAbove(bounds), Width: bounds.W, Items: items, Cursor: &c.pngCursor, OnClose: closeMenu})
	})
}
