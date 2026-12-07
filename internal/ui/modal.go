package ui

import (
	"block/internal/theme"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

var (
	modalDepth       int
	modalFooterDepth int
)

func inModal() bool       { return modalDepth > 0 }
func inModalFooter() bool { return modalFooterDepth > 0 }

// ModalLayout describes a dialog's preferred dimensions in logical pixels.
// By default the card is horizontally centered below the title bar with
// theme.ModalDefaultWidth (480px) when Width is omitted.
type ModalLayout struct {
	Width, MaxHeight float32
	Centered         bool
	Offset           ui.Point
	NoScroll         bool
}

func ModalCard(c *ui.Context, id, title string, open *bool, width, maxHeight float32, body func()) {
	Dialog(c, id, title, open, ModalLayout{Width: width, MaxHeight: maxHeight}, body)
}

func Dialog(c *ui.Context, id, title string, open *bool, layout ModalLayout, body func()) {
	if !*open {
		return
	}
	w, h := c.Size()
	margin := theme.ModalMargin
	top := min(float32(96), max(h/4, 0))
	if layout.Centered {
		margin, top = theme.ModalMarginCentered, theme.ModalMarginCentered
	}
	prefW := layout.Width
	if prefW <= 0 {
		prefW = theme.ModalDefaultWidth
	}
	width := min(prefW, max(w-2*margin, 1))
	height := max(h-top-margin, 1)
	if layout.MaxHeight > 0 {
		height = min(height, layout.MaxHeight)
	}
	ui.Overlay(c, func() {
		layer := ModalLayer(c, id).Padding(top, margin, margin, margin)
		if layout.Centered {
			layer.Justify(ui.Center)
		}
		layer.Children(func() {
			var card ui.Element
			if layout.NoScroll {
				card = ui.Column(c.Key(id)).Clip()
			} else {
				card = Scroll(c.Key(id)).Column()
			}
			card.Width(width).MaxHeight(height).
				Left(layout.Offset.X).Top(layout.Offset.Y).
				Role(ui.RoleDialog).Label(title)
			FloatingSurface(card, FloatingModal)
			Probe(card, id)
			modalDepth++
			defer func() { modalDepth-- }()
			card.Children(body)
			if card.PressedOutside() || layer.OverlayShortcut(0, ui.KeyEscape) {
				*open = false
			}
		})
	})
}

// ModalLayer builds the dimming scrim and focus scope as siblings inside an
// overlay. The renderer can retire each visual independently on dismissal.
func ModalLayer(c *ui.Context, id string) ui.Element {
	scrimMotion := ScrimFadeTransition()
	pal := theme.Ocean()
	ui.Box(c.Key(id + "-scrim")).Absolute().Left(0).Right(0).Top(0).Bottom(0).
		Material(scrimMaterial{blur: glass.Blur{Radius: theme.ScrimBlurRadius}, tint: pal.ScrimBlurTint(), flat: pal.Scrim()}).
		Transition(scrimMotion)
	layer := ui.Column(c.Key(id + "-layer")).Absolute().Left(0).Right(0).Top(0).Bottom(0).
		AlignItems(ui.Center).Modal().TabStop(false).FocusRing(false).Transition(ModalSpringTransition())
	ApplyUIFontFeatures(layer)
	return layer
}

// scrimMaterial blurs the window behind a modal, the way macOS frosts what a
// sheet or Spotlight floats over. With Reduce Transparency, or over a native
// WebView whose pixels cannot be sampled, it falls back to the flat dim.
type scrimMaterial struct {
	blur glass.Blur
	tint ui.Color
	flat ui.Color
}

func (m scrimMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	if theme.GlassUsesOpaqueSurface(p.Preferences()) || overlapsWebViewHole(box) {
		p.FillRadii(box, radii, m.flat)
		return
	}
	m.blur.PaintMaterial(p, box, radii)
	p.FillRadii(box, radii, m.tint)
}

// ModalBody wraps standard modal content with Space20 padding and Space16
// inter-group spacing.
func ModalBody(c *ui.Context, children func()) ui.Element {
	return ui.Column(c).FillWidth().MinWidth(0).Padding(theme.ModalPad).Gap(theme.ModalSectionGap).Children(children)
}

// ModalTitle renders a system modal title (FontBody, title weight, primary text).
func ModalTitle(c *ui.Context, text string) ui.Element {
	pal := theme.Ocean()
	return ui.Text(c, text).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
		FontWeight(theme.WeightTitle).TextColor(pal.Text).MinWidth(0)
}

// ModalDescription renders secondary explanatory copy inside a modal.
func ModalDescription(c *ui.Context, text string) ui.Element {
	pal := theme.Ocean()
	return ui.Text(c, text).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
		FontWeight(theme.WeightRegular).TextColor(pal.TextSecondary).MinWidth(0)
}

// ModalField renders a labelled form field group (Space8 intra-group gap,
// FontBody/WeightControl label, optional FontSmall/TextSecondary help text).
func ModalField(c *ui.Context, label, help string, control func()) ui.Element {
	pal := theme.Ocean()
	return ui.Column(c).FillWidth().MinWidth(0).Gap(theme.ModalGroupGap).Children(func() {
		if label != "" {
			ui.Text(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
		}
		if control != nil {
			control()
		}
		if help != "" {
			ui.Text(c, help).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightRegular).TextColor(pal.TextSecondary).MinWidth(0)
		}
	})
}

// ModalFooter renders the right-aligned pill button bar at the bottom of a
// modal with Space24 top spacing, ModalPad side/bottom insets, and Space10
// button gap. Buttons placed inside automatically use HeightCompact (28),
// ModalButtonPadX (14), and RadiusPill.
func ModalFooter(c *ui.Context, children func()) ui.Element {
	modalFooterDepth++
	defer func() { modalFooterDepth-- }()
	return ui.Row(c).FillWidth().MinWidth(0).Margin(theme.ModalFooterTopGap, 0, 0, 0).
		Padding(0, theme.ModalPad, theme.ModalPad, theme.ModalPad).
		AlignItems(ui.Center).Justify(ui.End).Gap(theme.ModalButtonGap).Children(children)
}

// ConfirmDialogOptions configures a reusable system-style confirmation modal.
type ConfirmDialogOptions struct {
	ID              string
	Title           string
	Description     string
	ConfirmLabel    string
	CancelLabel     string
	Danger          bool
	ConfirmDisabled bool
	Width           float32
}

// ConfirmDialog renders a centered confirmation modal with pill Cancel and
// Confirm/Danger buttons. It closes *open on cancel, confirm, Escape, or
// outside click and reports whether the user confirmed or cancelled.
func ConfirmDialog(c *ui.Context, open *bool, opts ConfirmDialogOptions) (confirmed, cancelled bool) {
	if open == nil || !*open {
		return false, false
	}
	cancelLbl := opts.CancelLabel
	if cancelLbl == "" {
		cancelLbl = theme.Tr("取消", "Cancel")
	}
	confirmLbl := opts.ConfirmLabel
	if confirmLbl == "" {
		confirmLbl = theme.Tr("确定", "Confirm")
	}
	_, winH := c.Size()
	reservedH := 2*theme.ModalPad + theme.ModalSectionGap + theme.ModalFooterTopGap + theme.HeightCompact
	maxContentH := float32(420)
	if winH > 0 {
		maxContentH = max(winH-2*theme.ModalMarginCentered-reservedH, 1)
	}
	wasOpen := *open
	Dialog(c, opts.ID, opts.Title, open, ModalLayout{
		Width:    opts.Width,
		Centered: true,
		NoScroll: true,
	}, func() {
		ModalBody(c, func() {
			Scroll(c.Key(opts.ID + "-content")).Column().FillWidth().MinWidth(0).MinHeight(0).Shrink(1).MaxHeight(maxContentH).Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(theme.ModalGroupGap).Children(func() {
					ModalTitle(c, opts.Title)
					if opts.Description != "" {
						ModalDescription(c, opts.Description)
					}
				})
			})
		})
		ModalFooter(c, func() {
			cancelBtn := ActionButtonWithOptions(c, ActionButtonOptions{
				ID:    opts.ID + "-cancel",
				Label: cancelLbl,
				Style: ButtonModalCancel,
			})
			if cancelBtn.Clicked() {
				cancelled = true
				*open = false
			}
			confirmStyle := ButtonPrimary
			if opts.Danger {
				confirmStyle = ButtonModalDanger
			}
			confirmBtn := ActionButtonWithOptions(c, ActionButtonOptions{
				ID:       opts.ID + "-confirm",
				Label:    confirmLbl,
				Style:    confirmStyle,
				Disabled: opts.ConfirmDisabled,
			})
			if confirmBtn.Clicked() {
				confirmed = true
				*open = false
			}
		})
	})
	if wasOpen && !*open && !confirmed {
		cancelled = true
	}
	return confirmed, cancelled
}
