package editor

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"block/internal/codepreview"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func (s *Session) overlayViewport(c *ui.Context) (vp ui.Rect, winW, winH float32) {
	winW, winH = c.Size()
	if winW <= 0 {
		winW = max(s.editorRect.X+s.viewportWidth, s.viewportWidth)
	}
	if winH <= 0 {
		winH = s.viewportHeight
	}
	if winW <= 0 {
		winW = 1024
	}
	if winH <= 0 {
		winH = 720
	}
	vp = ui.Rect{X: 0, Y: 0, W: winW, H: winH}
	if s.scrollRect.W > 0 && s.scrollRect.H > 0 {
		vp = s.scrollRect
	} else if s.editorRect.W > 0 && s.editorRect.H > 0 {
		vp = s.editorRect
	}
	return vp, winW, winH
}

func (s *Session) recordOverlayBtn(key string, el ui.Element) {
	if key == "" || !el.Valid() {
		return
	}
	if r := el.LayoutBounds(); r.W > 0 && r.H > 0 {
		if s.overlayBtnRects == nil {
			s.overlayBtnRects = make(map[string]ui.Rect)
		}
		s.overlayBtnRects[key] = r
	}
}

func (s *Session) recordOverlayPanel(key string, el ui.Element) {
	if key == "" || !el.Valid() {
		return
	}
	if r := el.LayoutBounds(); r.W > 0 && r.H > 0 {
		if s.overlayPanelRects == nil {
			s.overlayPanelRects = make(map[string]ui.Rect)
		}
		s.overlayPanelRects[key] = r
	}
}

func (s *Session) measuredOrEstSize(key string, estW, estH float32) (float32, float32) {
	if r, ok := s.overlayPanelRects[key]; ok {
		if r.W > 0 {
			estW = r.W
		}
		if r.H > 0 {
			estH = r.H
		}
	}
	return estW, estH
}

func (s *Session) clearToolbarBtnRects() {
	for k := range s.overlayBtnRects {
		if strings.HasPrefix(k, "tb-") {
			delete(s.overlayBtnRects, k)
		}
	}
}

func (s *Session) overlayBtnBounds(key string) (ui.Rect, bool) {
	if r, ok := s.overlayBtnRects[key]; ok && r.W > 0 && r.H > 0 {
		return r, true
	}
	return ui.Rect{}, false
}

func clampOverlayExtent(v, vpExtent, margin float32) float32 {
	if maxExtent := max(vpExtent-2*margin, 1); v > maxExtent {
		return maxExtent
	}
	return v
}

func editorMenuRowHeight() float32 {
	return appUi.MenuRowHeight()
}

func estimateEditorMenuHeight(itemCount, sepCount int) float32 {
	totalRows := itemCount + sepCount
	if totalRows == 0 {
		return appUi.MenuPx(theme.MenuPadding) * 2
	}
	separatorH := 1 + 2*appUi.MenuPx(theme.MenuSeparatorMarginY)
	h := appUi.MenuPx(theme.MenuPadding)*2 + float32(itemCount)*editorMenuRowHeight() + float32(sepCount)*separatorH
	if totalRows > 1 {
		h += float32(totalRows-1) * appUi.MenuPx(theme.MenuGap)
	}
	return h
}

// --- 1. In-Note Find Bar (Cmd+F) ---

func (s *Session) findCountText() string {
	if s.findQuery == "" {
		return ""
	}
	if len(s.findMatches) == 0 {
		return theme.Tr("无结果", "No results")
	}
	return fmt.Sprintf("%d / %d", s.findCurrent+1, len(s.findMatches))
}

func (s *Session) renderFindBar(c *ui.Context) {
	if !s.findOpen || s.findBarHidden {
		return
	}
	if s.findInCapsule {
		s.renderFindReplaceDock(c)
		return
	}
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	vp, winW, _ := s.overlayViewport(c)
	insetRight := float32(20)
	if glassShell || (vp.W > 0 && vp.W < 420) {
		insetRight = theme.Space8
	}
	maxBarW := max(vp.W-insetRight*2, 220)
	inputW := float32(180)
	if vp.W > 0 && vp.W < 420 {
		inputW = clampFloat32(180-(420-vp.W), 72, 180)
	}

	canReplace := !s.readOnly
	padLeft := theme.Space10
	if canReplace {
		padLeft = theme.Space4
	}
	barW := float32(0)
	if glassShell {
		padLeft = theme.Space4
		maxBarW = max(vp.W-2*insetRight, 0)
		prefixW := theme.IconRow + theme.Space4
		if canReplace {
			prefixW += theme.HeightControl + theme.Space4
		}
		countW, _ := c.MeasureText(0, ui.Span{Text: s.findCountText(), Size: theme.FontMeta})
		dividerW := 1 + 2*theme.Space2
		tailW := countW + 2*theme.Space6 + dividerW + 3*theme.HeightControl + 5*theme.Space4
		if canReplace && s.findReplaceOpen {
			oneW, _ := c.MeasureText(0, ui.Span{Text: theme.Tr("替换", "Replace"), Size: theme.FontBody})
			allW, _ := c.MeasureText(0, ui.Span{Text: theme.Tr("全部替换", "Replace all"), Size: theme.FontBody})
			tailW = max(tailW, oneW+allW+4*theme.Space8+3*theme.Space4)
		}
		chromeW := float32(math.Ceil(float64(prefixW+tailW))) + 2*theme.Space4 + theme.FindBarBorderWidth*2
		barW = min(maxBarW, 180+chromeW)
		inputW = max(barW-chromeW, 0)
	}

	hosted := appUi.HasCornerDockHost(c)
	if !hosted {
		topOffset := appUi.CornerDockTopOffset(!s.embedded && !s.minimal)
		barH := appUi.FindBarHeight(canReplace && s.findReplaceOpen)
		topY := clampFloat32(vp.Y+topOffset, vp.Y+theme.Space8, max(vp.Y+vp.H-barH-theme.Space6, vp.Y+theme.Space8))
		rightX := max(winW-(vp.X+vp.W), 0) + insetRight
		appUi.SetCornerDockAnchor(c, appUi.CornerDockEditor, appUi.CornerDockAnchor{
			Top:   topY,
			Right: rightX,
			Snap:  true,
		})
	}

	appUi.RegisterCornerDockItem(c, appUi.CornerDockEditor, appUi.CornerDockItem{
		Key:            "find-bar",
		Order:          appUi.CornerDockOrderFindBar,
		UnderlayHeight: func(float32) float32 { return appUi.FindBarHeight(canReplace && s.findReplaceOpen) },
		Render: func(c *ui.Context) {
			bar := ui.Column(c.Key("find-bar")).MaxWidth(maxBarW).
				Padding(theme.Space4, theme.Space4, theme.Space4, padLeft).Gap(theme.Space4).
				TransformOrigin(1, 0).Transition(appUi.PopoverSpringTransition())
			appUi.FloatingSurface(bar, appUi.FloatingFindBar)
			if glassShell {
				bar.Width(barW)
			}
			bar.HandleInput(s.ForwardDocumentScroll)
			appUi.Probe(bar, "find-bar")
			s.recordOverlayPanel("find-bar", bar)

			bar.Children(func() {
				row := ui.Row(c.Key("find-row")).Gap(theme.Space4).AlignItems(ui.Center)
				if glassShell {
					row.FillWidth()
				}
				row.Children(func() {
					if canReplace {
						glyph, label := icons.ChevronRight, theme.Tr("展开替换", "Show replace")
						if s.findReplaceOpen {
							glyph, label = icons.ChevronDown, theme.Tr("收起替换", "Hide replace")
						}
						toggle := appUi.IconButton(c, glyph, appUi.IconButtonOptions{
							ID:       "find-replace-toggle",
							Label:    label,
							Tooltip:  label,
							Shortcut: formatShortcutDisplay("⌥⌘F", "Ctrl+H"),
							Size:     theme.HeightControl,
							IconSize: theme.IconInline,
						})
						if toggle.Clicked() {
							s.findReplaceOpen = !s.findReplaceOpen
							if s.findReplaceOpen {
								s.findReplaceFocusPending = true
							} else {
								s.findFocusPending = true
							}
						}
					}
					icons.DrawAnimated(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary), s.findQuery != "")

					in := s.renderFindInput(c, inputW, canReplace)
					if glassShell {
						in.MinWidth(0).Shrink(1)
					}

					ui.Row(c).PaddingX(theme.Space6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, s.findCountText()).FontSize(theme.FontMeta).TextColor(pal.TextSecondary).SingleLine()
					})

					ui.Box(c).Width(1).Height(theme.IconChrome).Margin(0, theme.Space2).Background(pal.SidebarBorder)

					prevBtn := appUi.IconButton(c, icons.ChevronUp, appUi.IconButtonOptions{
						ID:       "find-prev",
						Label:    theme.Tr("上一处", "Previous match"),
						Tooltip:  theme.Tr("上一处", "Previous match"),
						Shortcut: formatShortcutDisplay("⇧↩", "Shift+Enter"),
						Size:     theme.HeightControl,
						IconSize: theme.IconInline,
						Disabled: len(s.findMatches) == 0,
					})
					if prevBtn.Clicked() {
						s.FindPrev()
					}

					nextBtn := appUi.IconButton(c, icons.ChevronDown, appUi.IconButtonOptions{
						ID:       "find-next",
						Label:    theme.Tr("下一处", "Next match"),
						Tooltip:  theme.Tr("下一处", "Next match"),
						Shortcut: formatShortcutDisplay("↩", "Enter"),
						Size:     theme.HeightControl,
						IconSize: theme.IconInline,
						Disabled: len(s.findMatches) == 0,
					})
					if nextBtn.Clicked() {
						s.FindNext()
					}

					closeBtn := appUi.IconButton(c, icons.Close, appUi.IconButtonOptions{
						ID:       "find-close",
						Label:    theme.Tr("关闭查找", "Close find"),
						Tooltip:  theme.Tr("关闭查找", "Close find"),
						Shortcut: "Esc",
						Size:     theme.HeightControl,
						IconSize: theme.IconInline,
					})
					if closeBtn.Clicked() {
						s.CloseFind()
					}
				})
				if canReplace && s.findReplaceOpen {
					s.renderFindReplaceRow(c, inputW, false)
				}
			})
		},
	})
	if !hosted {
		appUi.RenderCornerDocks(c)
	}
}

// findCapsuleInputWidth sizes the capsule's query field to its text, within maxW.
func (s *Session) findCapsuleInputWidth(c *ui.Context, maxW float32) float32 {
	// Text still being composed by an input method is not in the query yet.
	textW, _ := c.MeasureText(0, ui.Span{Text: s.findQuery + s.findCompose, Size: theme.FontBody})
	if s.findComposing && s.findCompose == "" {
		textW += theme.Space24 * 2
	}
	holdW, _ := c.MeasureText(0, ui.Span{Text: theme.Tr("查找…", "Find…"), Size: theme.FontBody})
	w := float32(math.Ceil(float64(max(textW, holdW)))) + theme.Space8
	// An empty or short query still gets a field wide enough to read as one.
	return clampFloat32(w, min(findCapsuleMinInput, maxW), max(maxW, theme.Space24*2))
}

// findCapsuleMinInput is the capsule query field's resting width.
const findCapsuleMinInput float32 = 120

// FindCapsuleWidth is the width RenderFindCapsule will take, so the titlebar
// can grow its capsule toward it before the content is laid out.
func (s *Session) FindCapsuleWidth(c *ui.Context, maxInputW float32) float32 {
	w := theme.Space10 + s.findCapsuleInputWidth(c, maxInputW) + theme.GlassCapsuleBtnSize
	if count := s.findCountText(); count != "" {
		countW, _ := c.MeasureText(0, ui.Span{Text: count, Size: theme.FontSmall})
		w += theme.Space8 + float32(math.Ceil(float64(countW))) + theme.Space4
	}
	if len(s.findMatches) > 0 {
		w += 2 * theme.GlassCapsuleBtnSize
	}
	return w
}

// SetFindInCapsule moves find from the floating bar into the titlebar capsule,
// which the host then draws with RenderFindCapsule.
func (s *Session) SetFindInCapsule(on bool) {
	s.findInCapsule = on
}

// FindCapsuleOpen reports whether the titlebar capsule should show find.
func (s *Session) FindCapsuleOpen() bool {
	return s.findInCapsule && s.hasVisibleFindBar()
}

// RenderFindCapsule draws find as the content of the titlebar capsule: the
// query, the match count and close, plus previous/next once there are matches
// to step through. live is false while the capsule is animating shut, when the
// query is shown as plain text.
func (s *Session) RenderFindCapsule(c *ui.Context, live bool, maxInputW float32) {
	pal := theme.Ocean()
	inputW := s.findCapsuleInputWidth(c, maxInputW)
	row := ui.Row(c.Key("find-capsule")).Shrink(0).AlignItems(ui.Center).Padding(0, 0, 0, theme.Space10)
	appUi.Probe(row, "find-bar")
	row.Children(func() {
		if live {
			s.renderFindInput(c, inputW, !s.readOnly)
		} else {
			ui.Row(c).Width(inputW).Height(theme.HeightCompact).Shrink(0).AlignItems(ui.Center).ClipX().Children(func() {
				text, color := s.findQuery, pal.Text
				if text == "" {
					text, color = theme.Tr("查找…", "Find…"), pal.Placeholder
				}
				ui.Text(c, text).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(color).SingleLine()
			})
		}
		if count := s.findCountText(); count != "" {
			ui.Row(c.Key("find-count")).Shrink(0).Padding(0, theme.Space4, 0, theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, count).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			})
		}
		button := func(id string, icon icons.Icon, label, shortcut string) bool {
			return appUi.IconButton(c, icon, appUi.IconButtonOptions{
				ID: id, Label: label, Tooltip: label, Shortcut: shortcut,
				Size: theme.GlassCapsuleBtnSize, IconSize: theme.IconInline, Radius: theme.RadiusPill,
				ChromeHover: true,
			}).Clicked() && live
		}
		if len(s.findMatches) > 0 {
			if button("find-prev", icons.ChevronUp, theme.Tr("上一处", "Previous match"), formatShortcutDisplay("⇧↩", "Shift+Enter")) {
				s.FindPrev()
			}
			if button("find-next", icons.ChevronDown, theme.Tr("下一处", "Next match"), formatShortcutDisplay("↩", "Enter")) {
				s.FindNext()
			}
		}
		if button("find-close", icons.Close, theme.Tr("关闭查找", "Close find"), "Esc") {
			s.CloseFind()
		}
	})
}

// renderFindReplaceDock hangs the replace row under the titlebar capsule while
// find lives in it.
func (s *Session) renderFindReplaceDock(c *ui.Context) {
	if s.readOnly || !s.findReplaceOpen {
		delete(s.overlayPanelRects, "find-bar")
		return
	}
	appUi.RegisterCornerDockItem(c, appUi.CornerDockEditor, appUi.CornerDockItem{
		Key:            "find-bar",
		Order:          appUi.CornerDockOrderFindBar,
		UnderlayHeight: func(float32) float32 { return appUi.FindBarHeight(false) },
		Render: func(c *ui.Context) {
			bar := ui.Column(c.Key("find-replace-bar")).
				Padding(theme.Space4, theme.Space4, theme.Space4, theme.Space12+theme.Space2).
				TransformOrigin(1, 0).Transition(appUi.PopoverSpringTransitionDir(0, -4))
			appUi.FloatingSurface(bar, appUi.FloatingFindBar).Radius(theme.RadiusPill)
			bar.HandleInput(s.ForwardDocumentScroll)
			appUi.Probe(bar, "find-replace-bar")
			s.recordOverlayPanel("find-bar", bar)
			bar.Children(func() {
				s.renderFindReplaceRow(c, 132, true)
			})
		},
	})
}

// renderFindInput draws the query field shared by the floating bar and the titlebar capsule.
func (s *Session) renderFindInput(c *ui.Context, inputW float32, canReplace bool) ui.Element {
	pal := theme.Ocean()
	in := ui.TextInputBase(c.Key("find-input"), &s.findQuery).Width(inputW).Height(theme.HeightCompact).
		Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
		Placeholder(theme.Tr("查找…", "Find…")).PlaceholderColor(pal.Placeholder).Label("find-input").
		Bind(&s.findInputHandle)
	appUi.InputEditMenu(in)
	appUi.Probe(in, "find-input")
	// Remember what the input method is composing so the capsule can make room for it.
	in.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputCompose:
			s.findCompose = ev.Text
		case ui.InputText:
			s.findCompose = ""
		}
		return false
	})
	if s.findComposing = in.Composing(); !s.findComposing {
		s.findCompose = ""
	}
	in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEnter {
			if k.Mods == ui.Shift {
				s.FindPrev()
			} else {
				s.FindNext()
			}
			return true
		}
		if k.Key == ui.KeyF3 && (k.Mods == 0 || k.Mods == ui.Shift) {
			if k.Mods == ui.Shift {
				s.FindPrev()
			} else {
				s.FindNext()
			}
			return true
		}
		if theme.IsMacOS() && k.Key == ui.KeyG && (k.Mods == ui.Cmd || k.Mods == ui.Cmd|ui.Shift) {
			if k.Mods&ui.Shift != 0 {
				s.FindPrev()
			} else {
				s.FindNext()
			}
			return true
		}
		if canReplace && ((!theme.IsMacOS() && k.Mods == ui.Cmd && k.Key == ui.KeyH) ||
			(theme.IsMacOS() && k.Mods == ui.Cmd|ui.Alt && k.Key == ui.KeyF)) {
			s.findReplaceOpen = true
			s.findReplaceFocusPending = true
			c.Invalidate()
			return true
		}
		if k.Key == ui.KeyEscape {
			s.CloseFind()
			return true
		}
		if k.Key == ui.KeyTab && k.Mods == 0 && canReplace {
			s.findReplaceOpen = true
			s.findReplaceFocusPending = true
			c.Invalidate()
			return true
		}
		if k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift) {
			return true
		}
		return false
	}))
	if s.findFocusPending {
		in.Focus()
		s.findFocusPending = false
	}
	if in.Changed() {
		s.SetFindQuery(s.findQuery)
	}
	return in
}

// renderFindReplaceRow draws the replace field and its two actions. hug is the
// standalone capsule under the titlebar: no lead-in aligning it with a find row above.
func (s *Session) renderFindReplaceRow(c *ui.Context, inputW float32, hug bool) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled() && !hug
	row := ui.Row(c.Key("find-replace-row")).Gap(theme.Space4).AlignItems(ui.Center)
	if glassShell {
		row.FillWidth()
	}
	row.Children(func() {
		if !hug {
			lead := ui.Box(c).Width(theme.HeightControl + theme.Space4 + theme.IconRow).Height(theme.IconRow)
			if glassShell {
				lead.Shrink(0)
			}
		}

		in := ui.TextInputBase(c.Key("find-replace-input"), &s.findReplace).Width(inputW).Height(theme.HeightCompact).
			Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
			Placeholder(theme.Tr("替换为…", "Replace…")).PlaceholderColor(pal.Placeholder).Label("find-replace-input").
			Bind(&s.findReplaceHandle)
		if glassShell {
			in.MinWidth(0).Shrink(1)
		}
		appUi.InputEditMenu(in)
		appUi.Probe(in, "find-replace-input")
		in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
				s.ReplaceAllFind()
				return true
			case k.Key == ui.KeyEnter && k.Mods == 0:
				s.ReplaceCurrentFind()
				return true
			case k.Key == ui.KeyF3 && (k.Mods == 0 || k.Mods == ui.Shift):
				if k.Mods == ui.Shift {
					s.FindPrev()
				} else {
					s.FindNext()
				}
				return true
			case theme.IsMacOS() && k.Key == ui.KeyG && (k.Mods == ui.Cmd || k.Mods == ui.Cmd|ui.Shift):
				if k.Mods&ui.Shift != 0 {
					s.FindPrev()
				} else {
					s.FindNext()
				}
				return true
			case k.Key == ui.KeyEscape:
				s.CloseFind()
				return true
			case k.Key == ui.KeyTab && k.Mods == ui.Shift:
				s.findFocusPending = true
				c.Invalidate()
				return true
			case k.Key == ui.KeyTab && k.Mods == 0:
				return true
			}
			return false
		}))
		if s.findReplaceFocusPending {
			in.Focus()
			s.findReplaceFocusPending = false
		}

		ui.Box(c).Grow(1)
		none := len(s.findMatches) == 0
		one := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
			ID: "find-replace-one", Label: theme.Tr("替换", "Replace"), Style: appUi.ButtonGhost,
			Height: theme.HeightControl, PaddingX: theme.Space8, RegularWeight: true, Disabled: none,
		})
		appUi.Probe(one, "find-replace-one")
		if one.Clicked() {
			s.ReplaceCurrentFind()
		}
		all := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
			ID: "find-replace-all", Label: theme.Tr("全部替换", "Replace all"), Style: appUi.ButtonGhost,
			Height: theme.HeightControl, PaddingX: theme.Space8, RegularWeight: true, Disabled: none,
		})
		appUi.Probe(all, "find-replace-all")
		if all.Clicked() {
			s.ReplaceAllFind()
		}
	})
}

// --- 2. Single-Row Adaptive Selection Floating Toolbar & Format Popovers ---

type toolbarItemKind uint8

const (
	tbAIRewrite toolbarItemKind = iota
	tbComment
	tbReaction
	tbBold
	tbItalic
	tbUnderline
	tbStrike
	tbCode
	tbPalette
	tbLink
)

type toolbarItemSpec struct {
	Kind       toolbarItemKind
	ID         string
	Group      uint8
	Width      float32
	Icon       icons.Icon
	Label      string
	Shortcut   string
	HasSubmenu bool
}

func (s *Session) hasEnabledToolbarItems() bool {
	caps := s.toolbarCapabilities()
	if caps.AIRewrite && !s.aiDisabled && !s.readOnly && s.isMarkdownNote() && s.canReplaceSelection() && s.hasNonEmptySelection() {
		return true
	}
	if !s.minimal && !s.annotationsDisabled && (caps.Comment || caps.Reaction) {
		return true
	}
	return caps.RichText || caps.Link
}

func (s *Session) enabledToolbarItems(caps toolbarCaps) []toolbarItemSpec {
	var items []toolbarItemSpec
	btnW := appUi.MenuPx(theme.HeightCompact)
	if caps.AIRewrite && !s.aiDisabled && !s.readOnly && s.isMarkdownNote() && s.canReplaceSelection() && s.hasNonEmptySelection() {
		items = append(items, toolbarItemSpec{
			Kind: tbAIRewrite, ID: "tb-ai", Group: 0, Width: btnW,
			Icon: icons.Sparkles, Label: theme.Tr("AI 改写", "AI Rewrite"),
		})
	}
	if !s.minimal && !s.annotationsDisabled {
		if caps.Comment {
			items = append(items, toolbarItemSpec{
				Kind: tbComment, ID: "tb-comment", Group: 1, Width: btnW,
				Icon: icons.TbComment, Label: theme.Tr("添加批注", "Add annotation"),
				Shortcut: formatShortcutDisplay("⌥⌘M", "Ctrl+Alt+M"),
			})
		}
		if caps.Reaction {
			items = append(items, toolbarItemSpec{
				Kind: tbReaction, ID: "tb-reaction", Group: 1, Width: btnW,
				Icon: icons.TbReaction, Label: theme.Tr("添加表情回应", "Add reaction"),
			})
		}
	}
	if caps.RichText {
		if caps.Bold {
			items = append(items, toolbarItemSpec{
				Kind: tbBold, ID: "tb-bold", Group: 3, Width: btnW,
				Icon: icons.TbBold, Label: theme.Tr("粗体", "Bold"),
				Shortcut: formatShortcutDisplay("⌘B", "Ctrl+B"),
			})
		}
		items = append(items,
			toolbarItemSpec{
				Kind: tbItalic, ID: "tb-italic", Group: 3, Width: btnW,
				Icon: icons.TbItalic, Label: theme.Tr("斜体", "Italic"),
				Shortcut: formatShortcutDisplay("⌘I", "Ctrl+I"),
			},
			toolbarItemSpec{
				Kind: tbUnderline, ID: "tb-underline", Group: 3, Width: btnW,
				Icon: icons.TbUnderline, Label: theme.Tr("下划线", "Underline"),
				Shortcut: formatShortcutDisplay("⌘U", "Ctrl+U"),
			},
			toolbarItemSpec{
				Kind: tbStrike, ID: "tb-strike", Group: 3, Width: btnW,
				Icon: icons.TbStrike, Label: theme.Tr("删除线", "Strikethrough"),
				Shortcut: formatShortcutDisplay("⇧⌘S", "Ctrl+Shift+S"),
			},
			toolbarItemSpec{
				Kind: tbCode, ID: "tb-code", Group: 3, Width: btnW,
				Icon: icons.TbCode, Label: theme.Tr("行内代码", "Inline code"),
				Shortcut: formatShortcutDisplay("⌘E", "Ctrl+E"),
			},
			toolbarItemSpec{
				Kind: tbPalette, ID: "tb-palette", Group: 3, Width: appUi.MenuPx(41),
				Icon: icons.TbPalette, Label: theme.Tr("文本与高亮颜色", "Text and highlight color"), HasSubmenu: true,
			},
		)
	}
	if caps.Link {
		items = append(items, toolbarItemSpec{
			Kind: tbLink, ID: "tb-link", Group: 5, Width: btnW,
			Icon: icons.TbLink, Label: theme.Tr("链接", "Link"),
			Shortcut: formatShortcutDisplay("⇧⌘K", "Ctrl+Shift+K"),
		})
	}
	return items
}

func sequenceToolbarWidth(items []toolbarItemSpec, withMore bool) float32 {
	if len(items) == 0 && !withMore {
		return 0
	}
	w := appUi.MenuPx(14)
	if theme.GlassShellEnabled() {
		w = 2 * appUi.MenuPx(theme.Space4)
	}
	sameGap := appUi.MenuPx(2)
	groupGap := appUi.MenuPx(13)
	hasPrev := false
	var prevGroup uint8
	for _, it := range items {
		if hasPrev {
			if prevGroup == it.Group {
				w += sameGap
			} else {
				w += groupGap
			}
		}
		w += it.Width
		prevGroup = it.Group
		hasPrev = true
	}
	if withMore {
		if hasPrev {
			w += groupGap
		}
		w += appUi.MenuPx(28)
	}
	return w
}

func splitForRoom(enabled []toolbarItemSpec, room float32) (keep int, width float32) {
	full := sequenceToolbarWidth(enabled, false)
	if full <= room {
		return len(enabled), full
	}
	for k := len(enabled) - 1; k >= 0; k-- {
		if w := sequenceToolbarWidth(enabled[:k], true); w <= room {
			return k, w
		}
	}
	return 0, sequenceToolbarWidth(nil, true)
}

func (s *Session) toolbarItemActive(kind toolbarItemKind) bool {
	switch kind {
	case tbBold:
		return s.selectedFormat().marks&model.MarkBold != 0
	case tbItalic:
		return s.selectedFormat().marks&model.MarkItalic != 0
	case tbUnderline:
		return s.selectedFormat().marks&model.MarkUnderline != 0
	case tbStrike:
		return s.selectedFormat().marks&model.MarkStrike != 0
	case tbCode:
		return s.selectedFormat().marks&model.MarkCode != 0
	case tbPalette:
		fg, bg := s.selectionColors()
		return fg != "default" || bg != "default" || s.toolbarPop == "palette"
	case tbLink:
		return s.selectionLinkURL() != "" || s.toolbarPop == "link"
	case tbComment:
		return s.toolbarPop == "comment"
	case tbReaction:
		return s.toolbarPop == "reactions"
	default:
		return false
	}
}

func (s *Session) runToolbarItem(kind toolbarItemKind, fromMore bool) {
	if fromMore && kind != tbPalette {
		s.toolbarPop = ""
	}
	switch kind {
	case tbAIRewrite:
		s.OpenInlineAIOnSelection()
	case tbComment:
		if !s.minimal && !s.annotationsDisabled {
			s.toggleToolbarPop("comment")
		}
	case tbReaction:
		if !s.minimal && !s.annotationsDisabled {
			s.toggleToolbarPop("reactions")
		}
	case tbBold:
		s.ToggleMarkOnSelection(model.MarkBold)
	case tbItalic:
		s.ToggleMarkOnSelection(model.MarkItalic)
	case tbUnderline:
		s.ToggleMarkOnSelection(model.MarkUnderline)
	case tbStrike:
		s.ToggleMarkOnSelection(model.MarkStrike)
	case tbCode:
		s.ToggleMarkOnSelection(model.MarkCode)
	case tbPalette:
		s.toggleToolbarPop("palette")
	case tbLink:
		if s.toolbarPop != "link" {
			s.linkDraft = s.selectionLinkURL()
			s.linkFocusPending = true
		}
		s.toggleToolbarPop("link")
	}
}

func runeOffsetToUTF16(text string, runeOff int) int {
	if runeOff <= 0 || text == "" {
		return 0
	}
	units := 0
	i := 0
	for _, r := range text {
		if i >= runeOff {
			break
		}
		units += utf16.RuneLen(r)
		i++
	}
	return units
}

func (s *Session) selectionAnchorRect(vp ui.Rect) (rect ui.Rect, isWholeTable bool, visible bool) {
	return s.selectionSpanRects(vp, false)
}

func (s *Session) selectionComposerAnchorRect(vp ui.Rect) (rect ui.Rect, visible bool) {
	r, _, ok := s.selectionSpanRects(vp, true)
	return r, ok
}

func (s *Session) selectionSpanRects(vp ui.Rect, union bool) (rect ui.Rect, isWholeTable bool, visible bool) {
	if s.doc == nil || !s.hasNonEmptySelection() {
		return ui.Rect{}, false, false
	}
	a, b := s.orderedSelection()
	if a.Block < 0 || a.Block >= len(s.doc.Blocks) {
		return ui.Rect{}, false, false
	}
	hasVP := s.scrollRect.W > 0 && s.scrollRect.H > 0
	inVP := func(r ui.Rect) bool {
		if !hasVP {
			return true
		}
		return r.Y+r.H > vp.Y && r.Y < vp.Y+vp.H
	}

	if a.Block == b.Block && s.doc.Blocks[a.Block].Kind == model.BlockTable {
		blk := &s.doc.Blocks[a.Block]
		rlen := s.blockSelectionLen(a.Block)
		if a.Offset == 0 && b.Offset >= rlen {
			if r, ok := s.blockRect(blk.ID); ok && r.W > 0 {
				tbl := ui.Rect{
					X: r.X + s.leftContentGutter(),
					Y: r.Y,
					W: max(r.W-s.leftContentGutter()-s.rightContentInset(), 40),
					H: r.H,
				}
				return tbl, true, inVP(tbl)
			}
		} else if blk.Table != nil {
			if row, col, relLo, relHi, ok := tableCellAtRuneRange(blk.Table, a.Offset, b.Offset); ok {
				if _, cPlain, lay, origin, okL := s.tableCellTextLayout(blk, row, col); okL && lay != nil {
					if rects := lay.SelectionRects(ui.TextInputRange{
						Start: utf8RuneToUTF16(cPlain, relLo),
						End:   utf8RuneToUTF16(cPlain, relHi),
					}); len(rects) > 0 {
						sel := ui.Rect{
							X: origin.X + rects[0].X,
							Y: origin.Y + rects[0].Y,
							W: rects[0].W,
							H: rects[0].H,
						}
						for _, sr := range rects[1:] {
							x0 := min(sel.X, origin.X+sr.X)
							y0 := min(sel.Y, origin.Y+sr.Y)
							x1 := max(sel.X+sel.W, origin.X+sr.X+sr.W)
							y1 := max(sel.Y+sel.H, origin.Y+sr.Y+sr.H)
							sel = ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
						}
						if sel.W > 0 && sel.H > 0 {
							return sel, false, inVP(sel)
						}
					}
				}
				if cr, okC := s.tableCellRect(blk.ID, row, col); okC && cr.W > 0 {
					return cr, false, inVP(cr)
				}
			}
		}
	}

	var best ui.Rect
	found := false
	sawMeasured := false
	mergeCand := func(cand ui.Rect) bool {
		if !inVP(cand) {
			return false
		}
		if !found {
			best = cand
			found = true
			return true
		}
		if union {
			x0 := min(best.X, cand.X)
			y0 := min(best.Y, cand.Y)
			x1 := max(best.X+best.W, cand.X+cand.W)
			y1 := max(best.Y+best.H, cand.Y+cand.H)
			best = ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			return true
		}
		if cand.Y < best.Y {
			best = cand
		}
		return true
	}
	mergeText := func(tr ui.Rect, rects []ui.Rect) bool {
		accepted := false
		for _, sr := range rects {
			cand := ui.Rect{X: tr.X + sr.X, Y: tr.Y + sr.Y, W: max(sr.W, 2), H: max(sr.H, 16)}
			if mergeCand(cand) {
				accepted = true
			}
		}
		return accepted
	}
	first, last := a.Block, min(b.Block, len(s.doc.Blocks)-1)
	if hasVP && !s.embedded && s.virtIndexActive() {
		// Only nearby rows can anchor a toolbar or composer. Include both
		// sides of any pending scroll compensation while heights settle.
		debt := s.virtIndex.debt
		lo, hi := s.virtWindow(vp.Y-max(debt, 0), vp.Y+vp.H-min(debt, 0))
		sawMeasured = first < lo || last >= hi
		first, last = max(first, lo), min(last, hi-1)
	}
	for idx := first; idx <= last; idx++ {
		if a.Block != b.Block && idx == b.Block && b.Offset == 0 && s.blockSelectionLen(idx) > 0 {
			break
		}
		// Shaping offscreen blocks on every frame makes large selections stall.
		if r, ok := s.blockRect(s.doc.Blocks[idx].ID); ok && r.H > 0 && !inVP(r) {
			sawMeasured = true
			continue
		}
		lo, hi, _, selOk := s.blockSelectionSpanRange(idx)
		if !selOk || hi <= lo {
			continue
		}
		blk := &s.doc.Blocks[idx]
		if tr, ok := s.blockTextRect(blk.ID); ok && tr.W > 0 && tr.H > 0 {
			sawMeasured = true
			var layout *ui.TextLayout
			var plain string
			if blk.Kind == model.BlockCode || blk.Kind == model.BlockRawHTML {
				if st := s.activeCodeView(blk); hasVP && st != nil {
					// Use only the visible lines, including their actual wrapped heights.
					anyVisible := false
					for _, i := range st.mounted {
						ch := &st.chunks[i]
						if !ch.painted || hi <= ch.startRune || lo > ch.endRune {
							continue
						}
						r := s.codeChunkRect(ch, tr)
						if !inVP(r) {
							continue
						}
						ch.layout(r.W, resolvedCodeFont(), s.codeFontSize())
						if mergeText(r, ch.selectionRects(lo, hi)) {
							anyVisible = true
						}
					}
					if anyVisible {
						continue
					}
				} else {
					plain = blk.Code
					layout = s.cachedShapeBlock(blk.ID, plain, nil, 0, resolvedCodeFont(), s.codeFontSize(), theme.WeightRegular, 1.5, tr.W, false)
				}
			} else if blk.Kind != model.BlockTable && blk.Kind != model.BlockImage && blk.Kind != model.BlockDivider {
				plain = blk.PlainText()
				fontSize, weight, lh := s.textMetrics(blk.Kind)
				layout = s.cachedShapeBlock(blk.ID, plain, blk.Spans, idx, resolvedEditorFont(), fontSize, weight, lh, tr.W, true)
			}
			if layout != nil {
				u0 := runeOffsetToUTF16(plain, lo)
				u1 := runeOffsetToUTF16(plain, hi)
				if mergeText(tr, layout.SelectionRects(ui.TextInputRange{Start: u0, End: u1})) {
					continue
				}
			}
		}
		if r, ok := s.blockRect(blk.ID); ok && r.W > 0 {
			sawMeasured = true
			cand := ui.Rect{
				X: r.X + s.leftContentGutter(),
				Y: r.Y,
				W: max(r.W-s.leftContentGutter()-s.rightContentInset(), 24),
				H: max(r.H, 24),
			}
			mergeCand(cand)
		}
	}
	if found {
		return best, false, true
	}
	if sawMeasured && hasVP {
		return ui.Rect{}, false, false
	}
	return ui.Rect{X: vp.X + 120, Y: vp.Y + 60, W: 80, H: 24}, false, true
}

func (s *Session) toolbarDropSpec(btnID string, align appUi.AlignXKind, vp ui.Rect) appUi.PlacementSpec {
	var trigger ui.Rect
	var ok bool
	inToolbar := false
	if s.IsSelectionToolbarOpen() {
		trigger, ok = s.overlayBtnBounds(btnID)
		if !ok {
			trigger, ok = s.overlayBtnBounds("tb-more")
		}
		if ok {
			inToolbar = true
		}
	} else {
		switch btnID {
		case "tb-comment":
			trigger, ok = s.overlayBtnBounds("img-tb-comment")
		case "tb-reaction":
			trigger, ok = s.overlayBtnBounds("img-tb-reaction")
		}
		if !ok {
			trigger, ok = s.overlayBtnBounds(btnID)
		}
		if ok {
			inToolbar = true
		}
	}
	if !ok && s.toolbarRect.W > 0 && s.toolbarRect.H > 0 {
		trigger = s.toolbarRect
		ok = true
	}
	if !ok && s.focusedBlock >= 0 && s.focusedBlock < len(s.doc.Blocks) {
		if r, rOk := s.blockRect(s.doc.Blocks[s.focusedBlock].ID); rOk && r.W > 0 {
			trigger = r
			ok = true
		}
	}
	if !ok {
		trigger = ui.Rect{X: vp.X + 120, Y: vp.Y + 60, W: 28, H: 28}
	}
	spec := appUi.PlaceBelow(trigger).WithViewport(vp).WithAlignX(appUi.AlignX{Kind: align})
	if inToolbar {
		if theme.GlassShellEnabled() {
			spec = spec.InGlassCapsule()
		} else {
			spec = spec.InCapsule(38)
		}
	}
	return spec
}

func (s *Session) renderSelectionToolbar(c *ui.Context) {
	if s.annotationsDisabled && (s.toolbarPop == "comment" || s.toolbarPop == "reactions") {
		s.toolbarPop = ""
	}
	if (!s.IsSelectionToolbarOpen() && s.toolbarPop == "") || s.isMouseDragging() {
		s.clearToolbarBtnRects()
		return
	}
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	vp, winW, winH := s.overlayViewport(c)
	margin := appUi.MenuPx(theme.Space8)
	room := max(vp.W-2*margin, 1)
	barH, padX, buttonRadius := appUi.MenuPx(38), appUi.MenuPx(theme.Space6), appUi.MenuPx(theme.RadiusSM)
	iconButtonRadius := float32(0)
	if glassShell {
		barH, padX, buttonRadius = appUi.MenuPx(theme.GlassCapsuleHeight), appUi.MenuPx(theme.Space4), theme.RadiusPill
		iconButtonRadius = theme.RadiusPill
	}
	btnSize := appUi.MenuPx(theme.HeightCompact)
	iconAction := appUi.MenuPx(theme.IconAction)
	iconMicro := appUi.MenuPx(theme.IconMicro)
	space2 := appUi.MenuPx(theme.Space2)
	space4 := appUi.MenuPx(theme.Space4)
	space6 := appUi.MenuPx(theme.Space6)
	caps := s.toolbarCapabilities()
	enabled := s.enabledToolbarItems(caps)
	keep, barW := splitForRoom(enabled, room)
	inline := enabled[:keep]
	overflow := enabled[keep:]
	if s.toolbarPop == "more" && len(overflow) == 0 {
		s.toolbarPop = ""
	}

	barOpen := s.IsSelectionToolbarOpen()
	var selRect ui.Rect
	var isWholeTable, selVisible bool
	if barOpen {
		selRect, isWholeTable, selVisible = s.selectionAnchorRect(vp)
		if !selVisible {
			barOpen = false
		}
	}
	if !barOpen {
		s.clearToolbarBtnRects()
	}

	ui.Overlay(c, func() {
		if barOpen {
			align := appUi.AlignPinLeft
			if isWholeTable {
				align = appUi.AlignCenter
			}
			spec := appUi.PlaceAbove(selRect).WithViewport(vp).
				WithAlignX(appUi.AlignX{Kind: align}).WithGap(appUi.MenuPx(8)).WithMargin(margin)
			estW := barW
			if !glassShell {
				if r, ok := s.overlayPanelRects["selection-toolbar"]; ok && r.W > 0 && math.Abs(float64(r.W-barW)) < float64(appUi.MenuPx(24)) {
					estW = r.W
				}
			}
			pl := appUi.ResolvePlacement(spec, estW, barH, winW, winH)

			bar := appUi.ApplyPlacementMotion(
				ui.Row(c.Key("selection-toolbar")).Absolute().Left(pl.X).Top(pl.Y).
					Height(barH).PaddingX(padX).Gap(space2).AlignItems(ui.Center),
				pl,
			)
			if glassShell {
				appUi.GlassCapsuleSurface(bar)
			} else {
				bar.Padding(space4, padX)
				appUi.FloatingSurface(bar, appUi.FloatingPopover)
			}
			bar.HandleInput(s.ForwardDocumentScroll)
			bar.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				s.toolbarRect = r
				if s.overlayPanelRects == nil {
					s.overlayPanelRects = make(map[string]ui.Rect)
				}
				s.overlayPanelRects["selection-toolbar"] = r
				appUi.RecordBounds("selection-toolbar", r)
			})

			s.clearToolbarBtnRects()
			bar.Children(func() {
				hasPrev := false
				var prevGroup uint8
				for _, item := range inline {
					it := item
					if hasPrev && prevGroup != it.Group {
						toolbarDivider(c)
					}
					hasPrev = true
					prevGroup = it.Group

					if it.Kind == tbAIRewrite {
						aiBtn := ui.ButtonBase(c.Key("tb-ai")).Height(btnSize).Width(btnSize).
							Center().Radius(buttonRadius).Cursor(ui.CursorPointer).
							Label(it.Label)
						aiHovered := aiBtn.Hovered()
						aiPressed := aiBtn.Pressed()
						aiBG := pal.Selected
						if aiHovered && !aiPressed {
							aiBG = pal.Hover
						}
						appUi.AnimateSurfaceColors(aiBtn, aiBG, pal.Accent, true)
						appUi.TactileCard(aiBtn, aiHovered, aiPressed, true, false)
						appUi.RichTooltip(c, aiBtn, appUi.TooltipSpec{
							Pill:      true,
							Placement: appUi.TooltipAbove,
							Rows:      []appUi.TooltipRow{{Trigger: it.Label}},
						})
						aiBtn.Children(func() {
							icons.DrawAnimated(c, icons.Sparkles, iconAction, pal.DuoIconColors(pal.Accent), aiHovered || aiPressed)
						})
						appUi.Probe(aiBtn, "tb-ai")
						s.recordOverlayBtn("tb-ai", aiBtn)
						if aiBtn.Clicked() {
							s.runToolbarItem(tbAIRewrite, false)
						}
						continue
					}

					active := s.toolbarItemActive(it.Kind)
					if it.HasSubmenu {
						btn := ui.ButtonBase(c.Key(it.ID)).Height(btnSize).MinWidth(appUi.MenuPx(41)).PaddingX(space6).Gap(space2).
							Center().Radius(buttonRadius).Cursor(ui.CursorPointer).Label(it.Label)
						btnHovered := btn.Hovered()
						btnPressed := btn.Pressed()
						if !active {
							appUi.RichTooltip(c, btn, appUi.TooltipSpec{
								Pill:      true,
								Placement: appUi.TooltipAbove,
								Rows:      []appUi.TooltipRow{{Trigger: it.Label, Shortcut: it.Shortcut}},
							})
						}
						btnBG := ui.Transparent
						if active || btnPressed {
							btnBG = pal.Selected
						} else if btnHovered {
							btnBG = pal.Hover
						}
						appUi.AnimateSurfaceColors(btn, btnBG, ui.Transparent, false)
						appUi.TactileCard(btn, btnHovered, btnPressed, active, false)
						btn.Children(func() {
							ic := pal.DuoIconColors(pal.TextSecondary)
							if active {
								ic = pal.LitDuoIconColors(pal.Text)
							} else if btnHovered || btnPressed {
								ic = pal.DuoIconColors(pal.Text)
							}
							icons.DrawAnimated(c, it.Icon, iconAction, ic, active || btnHovered || btnPressed)
							icons.DrawAnimated(c, icons.TbChevron, iconMicro, pal.HoverIconColors(btnHovered || btnPressed), active || btnHovered || btnPressed)
						})
						appUi.Probe(btn, it.ID)
						s.recordOverlayBtn(it.ID, btn)
						if it.ID == "tb-comment" && btn.Pressed() {
							s.commentBtnPressed = true
						}
						if btn.Clicked() {
							s.runToolbarItem(it.Kind, false)
						}
						if it.Kind == tbPalette && btn.RightClicked() {
							s.toolbarPop = ""
							s.ApplyLastFormatColorsOnSelection()
						}
					} else {
						btn := appUi.IconButton(c, it.Icon, appUi.IconButtonOptions{
							ID:           it.ID,
							Label:        it.Label,
							Tooltip:      it.Label,
							Shortcut:     it.Shortcut,
							TooltipPill:  true,
							TooltipAbove: true,
							Size:         btnSize,
							IconSize:     iconAction,
							Radius:       iconButtonRadius,
							Active:       active,
						})
						s.recordOverlayBtn(it.ID, btn)
						if it.ID == "tb-comment" && btn.Pressed() {
							s.commentBtnPressed = true
						}
						if btn.Clicked() {
							s.runToolbarItem(it.Kind, false)
						}
					}
				}

				if len(overflow) > 0 {
					if hasPrev {
						toolbarDivider(c)
					}
					moreActive := s.toolbarPop == "more"
					for _, ov := range overflow {
						if s.toolbarItemActive(ov.Kind) {
							moreActive = true
							break
						}
					}
					moreLbl := theme.Tr("更多格式", "More formatting")
					moreTip := moreLbl
					if s.toolbarPop == "more" {
						moreTip = ""
					}
					moreBtn := appUi.IconButton(c, icons.More, appUi.IconButtonOptions{
						ID: "tb-more", Label: moreLbl, Tooltip: moreTip,
						TooltipPill: true, TooltipAbove: true,
						Size: btnSize, IconSize: iconAction, Radius: iconButtonRadius, Active: moreActive,
					})
					s.recordOverlayBtn("tb-more", moreBtn)
					if moreBtn.Clicked() {
						s.toggleToolbarPop("more")
					}
				}
			})
		}

		// Toolbar sub-popovers anchored directly to measured trigger buttons
		switch s.toolbarPop {
		case "more":
			s.renderToolbarMoreMenu(c, vp, overflow)
		case "palette":
			s.renderPalettePanel(c, vp)
		case "link":
			s.renderLinkCardPopover(c, vp)
		case "reactions":
			if !s.annotationsDisabled {
				s.renderReactionPicker(c, vp)
			}
		case "comment":
			if !s.annotationsDisabled {
				s.renderCommentComposer(c, vp)
			}
		}
	})
}

func (s *Session) renderToolbarMoreMenu(c *ui.Context, vp ui.Rect, overflow []toolbarItemSpec) {
	if len(overflow) == 0 {
		return
	}
	margin := appUi.MenuPx(theme.PopoverMargin)
	menuW := clampOverlayExtent(appUi.MenuPx(228), vp.W, margin)
	spec := s.toolbarDropSpec("tb-more", appUi.AlignRight, vp)
	specs := make([]appUi.MenuItemSpec, 0, len(overflow)+4)
	paletteID := ""
	var prevGroup uint8
	for i, item := range overflow {
		it := item
		if i > 0 && prevGroup != it.Group {
			specs = append(specs, appUi.MenuItemSpec{Separator: true})
		}
		prevGroup = it.Group
		ic := it.Icon
		if it.Kind == tbPalette {
			paletteID = fmt.Sprintf("toolbar-more-item-%d", i)
		}
		specs = append(specs, appUi.MenuItemSpec{
			ID:         fmt.Sprintf("toolbar-more-item-%d", i),
			Label:      it.Label,
			Shortcut:   it.Shortcut,
			Icon:       &ic,
			Checked:    s.toolbarItemActive(it.Kind),
			HasSubmenu: it.HasSubmenu,
			OnClick: func() {
				s.runToolbarItem(it.Kind, true)
			},
		})
	}

	appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
		ID:           "toolbar-more-menu",
		Spec:         spec,
		Width:        menuW,
		EstHeight:    appUi.EstimateMenuHeight(specs),
		MaxHeightCap: clampOverlayExtent(appUi.MenuPx(304), vp.H, margin),
		Role:         ui.RoleMenu,
		Inline:       true,
	}, func(panel ui.Element, layout appUi.FloatingMenuLayout) {
		appUi.NavigateMenu(c, panel, specs, &s.toolbarMoreIndex)
		s.recordOverlayPanel("toolbar-more-menu", panel)

		panel.Children(func() {
			appUi.Scroll(c.Key("toolbar-more-scroll")).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
				ui.Column(c.Key("toolbar-more-list")).FillWidth().Gap(appUi.MenuPx(theme.MenuGap)).Children(func() {
					for i, sp := range specs {
						row := appUi.MenuRow(c, sp, i == s.toolbarMoreIndex)
						if paletteID != "" && sp.ID == paletteID && row.RightClicked() {
							s.toolbarPop = ""
							s.ApplyLastFormatColorsOnSelection()
						}
					}
				})
			})
		})
		if panel.PressedOutside() {
			s.toolbarPop = ""
		}
	})
}

func toolbarDivider(c *ui.Context) {
	pal := theme.Ocean()
	ui.Box(c).Width(1).Height(appUi.MenuPx(20)).MarginX(appUi.MenuPx(theme.Space4)).Background(pal.Hairline)
}

func (s *Session) toggleToolbarPop(name string) {
	if (name == "comment" || name == "reactions") && (s.minimal || s.annotationsDisabled) {
		if s.toolbarPop == name {
			s.toolbarPop = ""
		}
		return
	}
	if s.toolbarPop == name {
		s.toolbarPop = ""
		return
	}
	s.toolbarPop = name
	s.toolbarMoreIndex = -1
	if name == "comment" {
		s.flushAnnotationEdit()
		s.commentDraft = ""
		s.commentFocusPending = true
	}
}

type localMenuCursorKey struct{}

func (s *Session) renderPalettePanel(c *ui.Context, vp ui.Rect) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	dark := pal.Dark
	margin := appUi.MenuPx(theme.PopoverMargin)
	menuW := clampOverlayExtent(appUi.MenuPx(196), vp.W, margin)
	spec := s.toolbarDropSpec("tb-palette", appUi.AlignLeft, vp)
	curFG, curBG := s.selectionColors()

	swatches := theme.FormatPalette(dark)
	limit := min(len(swatches), 6)
	bgChoices := []string{"default", "yellow"}
	totalChoices := limit + len(bgChoices)

	menuPad := appUi.MenuPx(theme.MenuPadding)
	menuGap := appUi.MenuPx(theme.MenuGap)
	space4 := appUi.MenuPx(theme.Space4)
	space8 := appUi.MenuPx(theme.Space8)
	space10 := appUi.MenuPx(theme.Space10)
	fontSmall := appUi.MenuPx(theme.FontSmall)
	lineSmall := appUi.MenuPx(theme.LineSmall)
	fontBody := appUi.MenuPx(theme.FontBody)
	iconAction := appUi.MenuPx(theme.IconAction)
	iconCheck := appUi.MenuPx(theme.IconMenuCheck)
	swatchRadius := appUi.MenuPx(theme.RadiusXS)

	rawH := menuPad*2 + 2 +
		2*(lineSmall+space4*2) +
		(1 + space4*2) +
		float32(totalChoices)*editorMenuRowHeight() +
		float32(totalChoices+2)*menuGap
	_, measH := s.measuredOrEstSize("palette-panel", menuW, rawH)

	appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
		ID:           "palette-panel",
		Spec:         spec,
		Width:        menuW,
		EstHeight:    measH,
		MaxHeightCap: clampOverlayExtent(max(rawH+appUi.MenuPx(32), appUi.MenuPx(380)), vp.H, margin),
		Role:         ui.RoleMenu,
		Inline:       true,
	}, func(panel ui.Element, layout appUi.FloatingMenuLayout) {
		cur := ui.Local(panel, localMenuCursorKey{}, func() int { return -1 })
		appUi.ObserveMenuPointer(c, panel, cur)
		if totalChoices > 0 {
			down := panel.OverlayShortcut(0, ui.KeyDown)
			right := panel.OverlayShortcut(0, ui.KeyRight)
			up := panel.OverlayShortcut(0, ui.KeyUp)
			left := panel.OverlayShortcut(0, ui.KeyLeft)
			enter := panel.OverlayShortcut(0, ui.KeyEnter)
			switch {
			case down || right:
				*cur = (*cur + 1 + totalChoices) % totalChoices
			case up || left:
				if *cur < 0 {
					*cur = totalChoices - 1
				} else {
					*cur = (*cur - 1 + totalChoices) % totalChoices
				}
			case enter && *cur >= 0 && *cur < totalChoices:
				if *cur < limit {
					name := swatches[*cur].Name
					s.ApplyColorOnSelection(&name, nil)
				} else {
					bg := bgChoices[*cur-limit]
					s.ApplyColorOnSelection(nil, &bg)
				}
				s.toolbarPop = ""
			}
		}
		s.recordOverlayPanel("palette-panel", panel)

		panel.Children(func() {
			appUi.Scroll(c.Key("palette-scroll")).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
				ui.Column(c.Key("palette-list")).FillWidth().Gap(menuGap).Children(func() {
					ui.Text(c, theme.Tr("文字颜色", "Text color")).FontSize(fontSmall).FontWeight(theme.WeightControl).
						TextColor(pal.MenuMuted).Padding(space4, space10)
					rowH := editorMenuRowHeight()
					rowRadius := appUi.MenuPx(theme.RadiusMD)
					hoverBG := pal.MenuHover
					if glassShell {
						rowRadius = appUi.MenuPx(theme.RadiusListG)
						hoverBG = pal.Glass(false).MenuHoverBG
					}
					for i, sw := range swatches[:limit] {
						name := sw.Name
						lbl := sw.Zh
						if theme.IsEn() {
							lbl = sw.En
						}
						highlighted := *cur == i
						row := ui.ButtonBase(c.Key("fg-sw-" + name)).FillWidth().Height(rowH).PaddingX(space10).Gap(space8).
							AlignItems(ui.Center).Radius(rowRadius).Cursor(ui.CursorPointer).Label(lbl)
						appUi.RevealOnHighlight(row, highlighted)
						rowHovered := *cur < 0 && row.Hovered()
						rowPressed := row.Pressed()
						rowBG := ui.Transparent
						if curFG == name || rowPressed {
							rowBG = pal.Selected
						} else if highlighted || rowHovered {
							rowBG = hoverBG
						}
						slide := glassShell && curFG == name && appUi.SlidesSelection(c)
						if glassShell {
							// A sliding capsule, drawn as the row's first child, is the selection surface.
							appUi.GlassListRowSurface(row, !slide && (curFG == name || rowPressed), curFG != name && (highlighted || rowHovered))
						} else {
							appUi.AnimateSurfaceColors(row, rowBG, ui.Transparent, false)
						}
						row.Children(func() {
							if slide {
								appUi.SlidingSelectionPill(c, colorFGSelectionMatch{session: s})
							}
							ui.Box(c).Size(iconAction, iconAction).Radius(swatchRadius).Background(sw.FG).Border(1, pal.Hairline)
							ui.Text(c, lbl).FontSize(fontBody).TextColor(pal.Text).Grow(1).SingleLine()
							if curFG == name {
								icons.DrawAnimated(c, icons.Check, iconCheck, pal.MinimalIconColors(pal.Text), rowHovered || rowPressed || highlighted)
							}
						})
						appUi.Probe(row, "fg-sw-"+name)
						if row.Clicked() {
							s.ApplyColorOnSelection(&name, nil)
							s.toolbarPop = ""
						}
					}

					appUi.MenuDivider(c, pal.MenuSeparator, space4)
					ui.Text(c, theme.Tr("高亮背景", "Highlight")).FontSize(fontSmall).FontWeight(theme.WeightControl).
						TextColor(pal.MenuMuted).Padding(space4, space10)

					for j, bgName := range bgChoices {
						lbl := theme.Tr("无高亮", "None")
						swatchCol := pal.Paper
						if bgName == "yellow" {
							lbl = theme.Tr("黄色", "Yellow")
							if cVal, ok := theme.ResolveNamedBG("yellow", dark); ok {
								swatchCol = cVal
							}
						}
						highlighted := *cur == limit+j
						row := ui.ButtonBase(c.Key("bg-sw-" + bgName)).FillWidth().Height(rowH).PaddingX(space10).Gap(space8).
							AlignItems(ui.Center).Radius(rowRadius).Cursor(ui.CursorPointer).Label(lbl)
						appUi.RevealOnHighlight(row, highlighted)
						rowHovered := *cur < 0 && row.Hovered()
						rowPressed := row.Pressed()
						rowBG := ui.Transparent
						if curBG == bgName || rowPressed {
							rowBG = pal.Selected
						} else if highlighted || rowHovered {
							rowBG = hoverBG
						}
						slide := glassShell && curBG == bgName && appUi.SlidesSelection(c)
						if glassShell {
							// A sliding capsule, drawn as the row's first child, is the selection surface.
							appUi.GlassListRowSurface(row, !slide && (curBG == bgName || rowPressed), curBG != bgName && (highlighted || rowHovered))
						} else {
							appUi.AnimateSurfaceColors(row, rowBG, ui.Transparent, false)
						}
						row.Children(func() {
							if slide {
								appUi.SlidingSelectionPill(c, colorBGSelectionMatch{session: s})
							}
							ui.Box(c).Size(iconAction, iconAction).Radius(swatchRadius).Background(swatchCol).Border(1, pal.BtnBorder)
							ui.Text(c, lbl).FontSize(fontBody).TextColor(pal.Text).Grow(1).SingleLine()
							if curBG == bgName {
								icons.DrawAnimated(c, icons.Check, iconCheck, pal.MinimalIconColors(pal.Text), rowHovered || rowPressed || highlighted)
							}
						})
						appUi.Probe(row, "bg-sw-"+bgName)
						if row.Clicked() {
							bg := bgName
							s.ApplyColorOnSelection(nil, &bg)
							s.toolbarPop = ""
						}
					}
				})
			})
		})
		if panel.PressedOutside() {
			s.toolbarPop = ""
		}
	})
}

func (s *Session) renderLinkCardPopover(c *ui.Context, vp ui.Rect) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	hasLink := s.selectionLinkURL() != ""
	estW := appUi.MenuPx(320)
	if hasLink {
		estW = appUi.MenuPx(354)
	}
	margin := appUi.MenuPx(theme.PopoverMargin)
	cardW := clampOverlayExtent(estW, vp.W, margin)
	_, cardH := s.measuredOrEstSize("format-link-card", cardW, appUi.MenuPx(48))
	spec := s.toolbarDropSpec("tb-link", appUi.AlignLeft, vp)

	space6 := appUi.MenuPx(theme.Space6)
	space8 := appUi.MenuPx(theme.Space8)
	space10 := appUi.MenuPx(theme.Space10)
	btnSize := appUi.MenuPx(theme.HeightCompact)

	appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
		ID:        "format-link-card",
		Spec:      spec,
		Width:     cardW,
		EstHeight: cardH,
		NoPadding: true,
		Role:      ui.RoleDialog,
		Inline:    true,
	}, func(card ui.Element, _ appUi.FloatingMenuLayout) {
		s.recordOverlayPanel("format-link-card", card)

		card.Children(func() {
			ui.Row(c.Key("format-link-row")).FillWidth().Padding(space8, space10).Gap(space6).AlignItems(ui.Center).Children(func() {
				linkPadX := space8
				if glassShell {
					linkPadX = space10
				}
				well, in := appUi.InputWell(c, "link-input-well", linkPadX, linkPadX, func() ui.Element {
					return ui.TextInputBase(c.Key("link-input"), &s.linkDraft).FontSize(appUi.MenuPx(theme.FontBody)).FixedLineHeight(appUi.MenuPx(theme.LineBody)).
						TextColor(pal.Text).Placeholder("https://...").PlaceholderColor(pal.Placeholder).Label("link-url").
						Bind(&s.linkInputHandle)
				})
				well.Grow(1).MinWidth(0).Height(btnSize).Radius(appUi.MenuPx(theme.RadiusSM))
				appUi.StyleInputFrame(well, in, theme.RadiusPill)
				appUi.InputEditMenu(in)
				in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						s.toolbarPop = ""
						return true
					}
					if k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift) {
						return true
					}
					return false
				}))
				if s.linkFocusPending {
					in.Focus()
					s.linkFocusPending = false
				}
				if in.Submitted() {
					s.ApplyLinkOnSelection(s.linkDraft)
					s.toolbarPop = ""
				}

				chkIc := icons.Check
				applyOpts := appUi.ActionButtonOptions{ID: "link-apply", Label: theme.Tr("应用", "Apply"), Leading: &chkIc, Style: appUi.ButtonPrimary}
				if glassShell {
					applyOpts.Height, applyOpts.PaddingX = btnSize, space10
				} else {
					applyOpts.Height, applyOpts.PaddingX, applyOpts.Radius = appUi.MenuPx(theme.HeightControl), appUi.MenuPx(theme.Space12), appUi.MenuPx(theme.RadiusMD)
				}
				applyBtn := appUi.ActionButtonWithOptions(c, applyOpts)
				if applyBtn.Clicked() {
					s.ApplyLinkOnSelection(s.linkDraft)
					s.toolbarPop = ""
				}
				if hasLink {
					rmLbl := theme.Tr("移除链接", "Remove link")
					rmBtn := appUi.IconButton(c, icons.LinkOff, appUi.IconButtonOptions{
						ID: "link-remove", Label: rmLbl, Tooltip: rmLbl, Size: btnSize, IconSize: appUi.MenuPx(theme.IconAction), Danger: true,
					})
					if rmBtn.Clicked() {
						s.ApplyLinkOnSelection("")
						s.toolbarPop = ""
					}
				}
			})
		})
		if card.PressedOutside() {
			s.toolbarPop = ""
		}
	})
}

var reactionEmojis = []string{"👍", "❤️", "🎉", "🤔", "👀", "🔥", "✅", "💡"}

func reactionPickerMetrics(vpW, padY, padX, gap, margin, btnSize float32, glassShell bool) (w, h float32, rows int) {
	borderW := float32(2)
	if glassShell {
		borderW = 1
	}
	frameW := 2*padX + borderW
	itemW := btnSize + gap
	fullW := frameW + float32(len(reactionEmojis))*itemW - gap
	w = clampOverlayExtent(fullW, vpW, margin)
	cols := max(1, int((w-frameW+gap)/itemW))
	rows = (len(reactionEmojis) + cols - 1) / cols
	h = 2*padY + borderW + float32(rows)*itemW - gap
	return w, h, rows
}

func (s *Session) renderReactionPicker(c *ui.Context, vp ui.Rect) {
	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	padY := appUi.MenuPx(theme.Space6)
	padX := appUi.MenuPx(theme.Space8)
	gap := appUi.MenuPx(theme.Space4)
	margin := appUi.MenuPx(theme.PopoverMargin)
	btnSize := appUi.MenuPx(theme.HeightCompact)
	w, h, rows := reactionPickerMetrics(vp.W, padY, padX, gap, margin, btnSize, glassShell)
	spec := s.toolbarDropSpec("tb-reaction", appUi.AlignCenter, vp)

	btnRadius := appUi.MenuPx(theme.RadiusMD)
	if glassShell {
		btnRadius = appUi.MenuPx(theme.RadiusListG)
	}
	emojiSize := appUi.MenuPx(theme.FontTitle)

	appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
		ID:        "annotate-reactions",
		Spec:      spec,
		Width:     w,
		EstHeight: h,
		NoPadding: true,
		Inline:    true,
	}, func(bar ui.Element, _ appUi.FloatingMenuLayout) {
		s.recordOverlayPanel("annotate-reactions", bar)
		bar.Children(func() {
			row := ui.Row(c.Key("annotate-reactions-row")).FillWidth().Padding(padY, padX).Gap(gap).AlignItems(ui.Center)
			if rows > 1 {
				row.Wrap()
			}
			row.Children(func() {
				for idx, emoji := range reactionEmojis {
					id := fmt.Sprintf("pick-emoji-%d", idx)
					btn := ui.ButtonBase(c.Key(id)).Size(btnSize, btnSize).Shrink(0).Center().Radius(btnRadius).
						Cursor(ui.CursorPointer).Label(emoji)
					btnHovered := btn.Hovered()
					btnPressed := btn.Pressed()
					btnBG := ui.Transparent
					if btnPressed {
						btnBG = pal.Selected
					} else if btnHovered && glassShell {
						btnBG = pal.Glass(false).MenuHoverBG
					} else if btnHovered {
						btnBG = pal.Hover
					}
					appUi.AnimateSurfaceColors(btn, btnBG, ui.Transparent, false)
					appUi.TactileButton(btn, btnHovered, btnPressed, false)
					btn.Children(func() {
						ui.Text(c, emoji).FontSize(emojiSize)
					})
					appUi.Probe(btn, id)
					if btn.Clicked() {
						s.AddReaction(emoji)
						s.toolbarPop = ""
					}
				}
			})
		})
		if bar.PressedOutside() {
			s.toolbarPop = ""
		}
	})
}

const annotationComposerWidth float32 = 320

func isAnnotationSubmitKey(k ui.TextKey) bool {
	return k.Key == ui.KeyEnter && k.Mods == 0
}

func (s *Session) commentComposerSpec(vp ui.Rect, h float32) (appUi.PlacementSpec, bool) {
	gap := appUi.MenuPx(theme.PopoverGap)
	margin := appUi.MenuPx(theme.PopoverMargin)
	if s.hasNonEmptySelection() {
		selRect, ok := s.selectionComposerAnchorRect(vp)
		if !ok {
			return appUi.PlacementSpec{}, false
		}
		tb := s.toolbarRect
		// If the selection toolbar flipped below the selection (near the top edge of the viewport),
		// stack the composer below the toolbar so it never covers the toolbar or selected text.
		if tb.H > 0 && tb.Y >= selRect.Y+selRect.H-1 {
			return appUi.PlaceBelow(tb).WithViewport(vp).
				WithAlignX(appUi.AlignX{Kind: appUi.AlignPinLeft}), true
		}
		// Normal case: place directly below the selection.
		if selRect.Y+selRect.H+gap+h <= vp.Y+vp.H-margin {
			return appUi.PlaceBelow(selRect).WithViewport(vp).
				WithAlignX(appUi.AlignX{Kind: appUi.AlignPinLeft}), true
		}
		// Tight bottom edge: if the toolbar is above the selection, place the composer above the toolbar
		// instead of flipping into the toolbar's slot.
		if tb.H > 0 && tb.Y+tb.H <= selRect.Y+1 {
			return appUi.PlaceAbove(tb).WithViewport(vp).
				WithAlignX(appUi.AlignX{Kind: appUi.AlignPinLeft}), true
		}
		return appUi.PlaceBelow(selRect).WithViewport(vp).
			WithAlignX(appUi.AlignX{Kind: appUi.AlignPinLeft}), true
	}
	return s.toolbarDropSpec("tb-comment", appUi.AlignLeft, vp), true
}

func (s *Session) renderCommentComposer(c *ui.Context, vp ui.Rect) {
	pal := theme.Ocean()
	margin := appUi.MenuPx(theme.PopoverMargin)
	w := clampOverlayExtent(appUi.MenuPx(annotationComposerWidth), vp.W, margin)
	_, h := s.measuredOrEstSize("annotate-composer", w, appUi.MenuPx(34))
	spec, ok := s.commentComposerSpec(vp, h)
	if !ok {
		s.commentFocusPending = true
		return
	}

	space4 := appUi.MenuPx(theme.Space4)
	space6 := appUi.MenuPx(theme.Space6)
	space10 := appUi.MenuPx(theme.Space10)
	btnSize := appUi.MenuPx(theme.HeightMicro)

	appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
		ID:        "annotate-composer",
		Spec:      spec,
		Width:     w,
		EstHeight: h,
		NoPadding: true,
		Role:      ui.RoleDialog,
		Inline:    true,
	}, func(card ui.Element, _ appUi.FloatingMenuLayout) {
		s.recordOverlayPanel("annotate-composer", card)

		card.Children(func() {
			ui.Row(c.Key("annotate-composer-row")).FillWidth().Padding(space4, space6, space4, space10).Gap(space6).AlignItems(ui.End).Children(func() {
				submitted := false
				submit := func() {
					if submitted || s.toolbarPop != "comment" {
						return
					}
					if strings.TrimSpace(s.commentDraft) != "" {
						submitted = true
						s.AddAnnotation(s.commentDraft)
						s.commentDraft = ""
						s.toolbarPop = ""
						s.selAnchor = s.selHead
						s.selSyncPending = true
					}
				}
				in := ui.TextAreaBase(c.Key("comment-input"), &s.commentDraft).Grow(1).MinWidth(0).Lines(1, 4).
					Padding(0).FontSize(appUi.MenuPx(theme.FontBody)).FixedLineHeight(appUi.MenuPx(theme.LineBody)).TextColor(pal.Text).CaretColor(pal.Accent).
					Placeholder(theme.Tr("添加批注…", "Add annotation…")).PlaceholderColor(pal.Placeholder).Label("annotation-note").
					Bind(&s.commentHandle)
				appUi.AutoHideScrollbars(c, in)
				appUi.InputEditMenu(in)
				composing := in.Composing()
				in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
					if composing {
						return false
					}
					switch {
					case k.Key == ui.KeyEscape:
						s.commentDraft = ""
						s.toolbarPop = ""
						return true
					case isAnnotationSubmitKey(k):
						if submitted || s.toolbarPop != "comment" {
							return true
						}
						s.commentDraft = k.Text()
						submit()
						return true
					}
					return false
				}))
				if s.commentFocusPending {
					in.Focus()
					s.commentFocusPending = false
				}
				hasText := strings.TrimSpace(s.commentDraft) != ""
				btn := ui.ButtonBase(c.Key("annotate-submit")).Size(btnSize, btnSize).Shrink(0).Center().
					Radius(theme.RadiusPill).Disabled(!hasText).
					Label(theme.Tr("保存", "Save"))
				if hasText {
					btn.Cursor(ui.CursorPointer)
				}
				btnHovered := btn.Hovered() && hasText
				btnPressed := btn.Pressed() && hasText
				btnBG := ui.Transparent
				iconColor := pal.Placeholder
				if hasText {
					btnBG = pal.Accent
					if btnHovered {
						btnBG = pal.AccentHover
					}
					iconColor = pal.AccentText
				}
				appUi.AnimateSurfaceColors(btn, btnBG, ui.Transparent, false)
				appUi.TactileButton(btn, btnHovered, btnPressed, !hasText)
				btn.Children(func() {
					icons.DrawAnimated(c, icons.ArrowUp, appUi.MenuPx(theme.IconInline), pal.MonoIconColors(iconColor), btnHovered || btnPressed)
				})
				appUi.Probe(btn, "annotate-submit")
				if btn.Clicked() {
					submit()
				}
			})
		})
		if card.PressedOutside() && !s.commentBtnPressed {
			s.toolbarPop = ""
		}
	})
}

// Callout 5-state semantic style & dropdown menu (aligned with src/ui/callout_controls.rs)

type calloutStyle = theme.CalloutColors

var allCalloutKinds = []model.CalloutKind{
	model.CalloutNote,
	model.CalloutTip,
	model.CalloutImportant,
	model.CalloutWarning,
	model.CalloutCaution,
}

func calloutTone(kind model.CalloutKind, dark bool) theme.CalloutColors {
	if pal := theme.Ocean(); pal.Dark == dark {
		return pal.Callout(kind)
	}
	if dark {
		return theme.OceanDark.Callout(kind)
	}
	return theme.OceanLight.Callout(kind)
}

// calloutIcon follows GitHub alert semantics: info / bulb / speech bubble / triangle / octagon.
func calloutIcon(kind model.CalloutKind) icons.Icon {
	switch kind {
	case model.CalloutTip:
		return icons.CalloutTip
	case model.CalloutImportant:
		return icons.CalloutImportant
	case model.CalloutWarning:
		return icons.CalloutWarning
	case model.CalloutCaution:
		return icons.CalloutCaution
	}
	return icons.CalloutNote
}

func calloutLabel(kind model.CalloutKind) string {
	switch kind {
	case model.CalloutTip:
		return theme.Tr("技巧", "Tip")
	case model.CalloutImportant:
		return theme.Tr("重要", "Important")
	case model.CalloutWarning:
		return theme.Tr("警告", "Warning")
	case model.CalloutCaution:
		return theme.Tr("注意", "Caution")
	default:
		return theme.Tr("提示", "Note")
	}
}

func (s *Session) renderCalloutMenuOverlay(c *ui.Context) {
	if s.calloutMenuBlock == 0 {
		return
	}
	idx := s.blockIndexByID(s.calloutMenuBlock)
	if idx < 0 || s.doc.Blocks[idx].Kind != model.BlockCallout {
		s.calloutMenuBlock = 0
		return
	}
	pal := theme.Ocean()
	dark := pal.Dark
	b := &s.doc.Blocks[idx]
	curKind := b.Callout
	if curKind == "" {
		curKind = model.CalloutNote
	}

	trigger, ok := s.overlayBtnBounds(fmt.Sprintf("callout-icon-%d", b.ID))
	if !ok {
		trigger = s.blockRectValue(b.ID)
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: 120, Y: 100, W: 140, H: 28}
	}
	vp, _, _ := s.overlayViewport(c)
	margin := appUi.MenuPx(theme.PopoverMargin)
	menuW := clampOverlayExtent(appUi.MenuPx(204), vp.W, margin)
	glassShell := theme.GlassShellEnabled()
	rowH, rowRadius, hoverBG := appUi.MenuPx(theme.HeightControl), appUi.MenuPx(theme.RadiusSM), pal.Hover
	if glassShell {
		rowH, rowRadius, hoverBG = appUi.MenuPx(theme.GlassMenuItemHeight), appUi.MenuPx(theme.RadiusListG), pal.Glass(false).MenuHoverBG
	}
	menuPad := appUi.MenuPx(theme.MenuPadding)
	menuGap := appUi.MenuPx(theme.MenuGap)
	space8 := appUi.MenuPx(theme.Space8)
	padX := appUi.MenuPx(theme.Space10) - 1
	iconRow := appUi.MenuPx(theme.IconRow)
	fontBody := appUi.MenuPx(theme.FontBody)
	fontMeta := appUi.MenuPx(theme.FontMeta)

	spec := appUi.PlaceBelow(trigger).WithViewport(vp)
	rawH := menuPad*2 + float32(len(allCalloutKinds))*rowH + float32(len(allCalloutKinds)-1)*menuGap

	ui.Overlay(c, func() {
		appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
			ID:           "callout-kind-menu",
			Spec:         spec,
			Width:        menuW,
			EstHeight:    rawH,
			MaxHeightCap: clampOverlayExtent(appUi.MenuPx(304), vp.H, margin),
			Role:         ui.RoleMenu,
			Inline:       true,
		}, func(shell ui.Element, layout appUi.FloatingMenuLayout) {
			appUi.ObserveMenuPointer(c, shell, &s.calloutMenuIndex)
			total := len(allCalloutKinds)
			down := shell.OverlayShortcut(0, ui.KeyDown)
			right := shell.OverlayShortcut(0, ui.KeyRight)
			up := shell.OverlayShortcut(0, ui.KeyUp)
			left := shell.OverlayShortcut(0, ui.KeyLeft)
			enter := shell.OverlayShortcut(0, ui.KeyEnter)
			switch {
			case down || right:
				s.calloutMenuIndex = (s.calloutMenuIndex + 1 + total) % total
			case up || left:
				if s.calloutMenuIndex < 0 {
					s.calloutMenuIndex = total - 1
				} else {
					s.calloutMenuIndex = (s.calloutMenuIndex - 1 + total) % total
				}
			case enter && s.calloutMenuIndex >= 0 && s.calloutMenuIndex < total:
				k := allCalloutKinds[s.calloutMenuIndex]
				s.setCalloutKind(b.ID, &k)
				return
			}
			s.recordOverlayPanel("callout-kind-menu", shell)

			shell.Children(func() {
				appUi.Scroll(c.Key("callout-kind-scroll")).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
					ui.Column(c.Key("callout-kind-list")).FillWidth().Gap(menuGap).Children(func() {
						for ix, k := range allCalloutKinds {
							kind := k
							st := calloutTone(kind, dark)
							checked := kind == curKind
							highlighted := s.calloutMenuIndex == ix
							row := ui.ButtonBase(c.Key(fmt.Sprintf("callout-opt-%d", ix))).FillWidth().Height(rowH).
								PaddingX(padX).Gap(space8).AlignItems(ui.Center).Radius(rowRadius).Cursor(ui.CursorPointer).
								Label(calloutLabel(kind))
							appUi.RevealOnHighlight(row, highlighted)
							rowHovered := s.calloutMenuIndex < 0 && row.Hovered()
							rowPressed := row.Pressed()
							rowBG, rowBD := ui.Transparent, ui.Transparent
							if checked {
								rowBG, rowBD = pal.Selected, pal.SelectedBorder
							} else if rowPressed {
								rowBG = pal.Selected
							} else if highlighted || rowHovered {
								rowBG = hoverBG
							}
							slide := glassShell && checked && appUi.SlidesSelection(c)
							if glassShell {
								// A sliding capsule, drawn as the row's first child, is the selection surface.
								appUi.GlassListRowSurface(row, !slide && (checked || rowPressed), !checked && (highlighted || rowHovered))
							} else {
								appUi.AnimateSurfaceColors(row, rowBG, rowBD, true)
							}
							row.Children(func() {
								if slide {
									appUi.SlidingSelectionPill(c, calloutKindSelectionMatch{session: s})
								}
								kindIC := pal.TintedIconColors(st.Accent)
								kindIC.Fill = st.IconFill
								icons.Draw(c, calloutIcon(kind), iconRow, kindIC)
								ui.Text(c, calloutLabel(kind)).FontSize(fontBody).FontWeight(boolToWeight(checked)).TextColor(pal.Text).Grow(1).SingleLine()
								ui.Text(c, string(kind)).Font("monospace").FontSize(fontMeta).TextColor(pal.TextSecondary).SingleLine()
							})
							appUi.Probe(row, fmt.Sprintf("callout-opt-%d", ix))
							if row.Clicked() {
								s.setCalloutKind(b.ID, &kind)
							}
						}
					})
				})
			})

			if shell.PressedOutside() {
				s.calloutMenuBlock = 0
			}
		})
	})
}

func boolToWeight(on bool) int {
	if on {
		return theme.WeightTitle
	}
	return theme.WeightRegular
}

// --- 3. Slash & Handle Block Menu Overlay (with internal scroll containment) ---

// Keep native wheel/trackpad scrolling continuous, then settle on a full row.
// Keyboard navigation must reveal the active command even across separators.
func (m *blockMenuState) alignSlashScroll(c *ui.Context, entries []blockMenuItem, height, pitch float32) {
	y := m.Scroll.Y
	if m.revealActive && !m.PointerActive && m.ActiveIndex >= 0 && m.ActiveIndex < len(entries) {
		row := 0
		for _, item := range entries[:m.ActiveIndex] {
			if !item.Separator {
				row++
			}
		}
		top := float32(row) * pitch
		y = min(top, max(y, top+editorMenuRowHeight()-height))
	} else {
		now := c.Now()
		if y != m.lastScrollY {
			m.lastScrollY = y
			m.snapAt = now.Add(100 * time.Millisecond)
		}
		if now.Before(m.snapAt) {
			c.After(m.snapAt.Sub(now))
			return
		}
	}
	m.Scroll.Y = float32(math.Round(float64(y/pitch))) * pitch
	m.lastScrollY = m.Scroll.Y
	m.snapAt = time.Time{}
}

func (s *Session) renderBlockMenuOverlay(c *ui.Context) {
	if s.blockMenu == nil {
		return
	}
	entries := s.slashMenuEntries()
	if len(entries) == 0 {
		return
	}
	menu := s.blockMenu
	vp, winW, winH := s.overlayViewport(c)
	margin := appUi.MenuPx(theme.Space8)
	menuW := appUi.MenuPx(224)
	if menu.Mode == menuSlash {
		menuW = appUi.MenuPx(248)
	}
	menuW = clampOverlayExtent(menuW, vp.W, margin)

	var trigger ui.Rect
	if menu.BlockIdx >= 0 && menu.BlockIdx < len(s.doc.Blocks) {
		bid := s.doc.Blocks[menu.BlockIdx].ID
		if menu.Mode == menuHandle {
			if gr, ok := s.overlayBtnBounds(fmt.Sprintf("block-grip-%d", bid)); ok {
				trigger = gr
			}
		}
		if trigger.W <= 0 {
			if tr, ok := s.blockTextRect(bid); ok && tr.W > 0 {
				trigger = tr
			} else if r, ok := s.blockRect(bid); ok && r.W > 0 {
				trigger = ui.Rect{
					X: r.X + s.leftContentGutter(),
					Y: r.Y,
					W: max(r.W-s.leftContentGutter()-s.rightContentInset(), 120),
					H: r.H,
				}
			}
		}
	}
	if trigger.W <= 0 {
		trigger = menu.TriggerRect
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: vp.X + 80, Y: vp.Y + 80, W: 200, H: 28}
	}

	capH := clampOverlayExtent(appUi.MenuPx(304), vp.H, margin)
	spec := appUi.PlaceBelow(trigger).WithViewport(vp).WithReserveHeight(capH)
	maxH := appUi.MaxHeightForSpec(spec, winW, winH, capH)
	itemCount, sepCount := 0, 0
	for _, item := range entries {
		if item.Separator {
			sepCount++
		} else {
			itemCount++
		}
	}
	estH := min(estimateEditorMenuHeight(itemCount, sepCount), maxH)
	innerH := appUi.MenuInnerMaxHeight(maxH)
	gap := appUi.MenuPx(theme.MenuGap)
	pitch := editorMenuRowHeight() + gap
	// In long slash menus dividers share the inter-row gap so both ends
	// of the viewport can land on whole commands at any menu scale.
	snapRows := menu.Mode == menuSlash && estH+2 > maxH && innerH >= editorMenuRowHeight()
	if snapRows {
		visible := min(itemCount, int((innerH+gap)/pitch))
		innerH = appUi.MenuListHeight(visible, editorMenuRowHeight())
		estH = innerH + 2*appUi.MenuPx(theme.MenuPadding) + 2
	}
	autoFocus := false
	if menu.Mode == menuHandle && s.focusedBlock >= 0 && s.focusedBlock < len(s.doc.Blocks) {
		fk := s.doc.Blocks[s.focusedBlock].Kind
		autoFocus = fk == model.BlockCode || fk == model.BlockRawHTML
	}

	ui.Overlay(c, func() {
		appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
			ID:           "block-menu",
			Spec:         spec,
			Width:        menuW,
			EstHeight:    estH,
			MaxHeightCap: capH,
			Role:         ui.RoleMenu,
			Focusable:    autoFocus,
			AutoFocus:    autoFocus,
			Inline:       true,
		}, func(shell ui.Element, _ appUi.FloatingMenuLayout) {
			svc := c.Services()
			shell.HandleInput(func(ev ui.InputEvent) bool {
				switch ev.Kind {
				case ui.InputPointerMove:
					if !menu.PointerActive || menu.ActiveIndex >= 0 {
						menu.PointerActive = true
						menu.ActiveIndex = -1
						return true
					}
				case ui.InputScroll:
					// 滚轮同样视为鼠标接管：不吞事件以便内部 Scroll 正常滚动，同时让悬停立即接管高亮。
					if !menu.PointerActive || menu.ActiveIndex >= 0 {
						menu.PointerActive = true
						menu.ActiveIndex = -1
						svc.Invalidate()
					}
				}
				return false
			})
			down := shell.OverlayShortcut(0, ui.KeyDown)
			right := shell.OverlayShortcut(0, ui.KeyRight)
			up := shell.OverlayShortcut(0, ui.KeyUp)
			left := shell.OverlayShortcut(0, ui.KeyLeft)
			enter := shell.OverlayShortcut(0, ui.KeyEnter)
			switch {
			case down || right:
				s.stepSlashMenu(true)
			case up || left:
				s.stepSlashMenu(false)
			case enter:
				if s.activateSlashMenu(svc) {
					c.Invalidate()
					return
				}
			}
			s.recordOverlayPanel("block-menu", shell)

			shell.Children(func() {
				if snapRows {
					menu.alignSlashScroll(c, entries, innerH, pitch)
				}
				menu.revealActive = false
				sc := appUi.Scroll(c.Key("block-menu-scroll"), &menu.Scroll).FillWidth().MaxHeight(innerH)
				sc.Children(func() {
					list := ui.Column(c.Key("block-menu-list")).FillWidth().Gap(appUi.MenuPx(theme.MenuGap))
					list.Children(func() {
						for i, item := range entries {
							if item.Separator {
								if !snapRows {
									appUi.MenuRow(c, appUi.MenuItemSpec{Separator: true}, false)
								}
								continue
							}
							cmd := item.Kind
							extIdx := item.ExtIndex
							ic := cmdIcon(cmd)
							if cmd == cmdExtension && item.ExtIcon != "" {
								ic = item.ExtIcon
							}
							shortcut, hint := item.Hint, ""
							if menu.Mode == menuSlash {
								shortcut, hint = "", item.Hint
							}
							row := appUi.MenuRow(c, appUi.MenuItemSpec{
								ID:            fmt.Sprintf("block-menu-item-%d", i),
								Label:         item.Label,
								Shortcut:      shortcut,
								Hint:          hint,
								Icon:          &ic,
								Danger:        item.Danger,
								Disabled:      item.Disabled,
								SuppressHover: !menu.PointerActive,
								OnClick: func() {
									if !item.Disabled {
										if cmd == cmdExtension {
											s.executeSlashExtension(menu.BlockIdx, menu.Mode, extIdx, trigger)
										} else {
											s.executeBlockCmd(svc, menu.BlockIdx, menu.Mode, cmd)
										}
									}
								},
							}, !menu.PointerActive && i == menu.ActiveIndex)
							if snapRows && i > 0 && entries[i-1].Separator {
								inset, col := appUi.MenuPx(theme.MenuSeparatorInset), theme.Ocean().MenuSeparator
								row.DrawOver(func(p *ui.Painter, r ui.Rect) {
									p.Fill(ui.Rect{X: r.X + inset, Y: r.Y - (gap+1)/2, W: max(0, r.W-2*inset), H: 1}, col, 0)
								})
							}
							if menu.PointerActive && row.Hovered() && !item.Disabled {
								menu.ActiveIndex = i
							}
						}
					})
				})
			})

			if shell.PressedOutside() {
				s.blockMenu = nil
			}
		})
	})
}

func cmdIcon(cmd blockCmdKind) icons.Icon {
	switch cmd {
	case cmdTurnParagraph:
		return icons.Text
	case cmdTurnH1:
		return icons.Heading1
	case cmdTurnH2:
		return icons.Heading2
	case cmdTurnH3:
		return icons.Heading3
	case cmdTurnBullet:
		return icons.ListBullet
	case cmdTurnNumbered:
		return icons.ListNumbered
	case cmdTurnTodo:
		return icons.Todo
	case cmdTurnQuote:
		return icons.Quote
	case cmdCallout:
		return icons.Callout
	case cmdCode:
		return icons.Code
	case cmdCodeMermaid, cmdCodeMindMap:
		return icons.Diagram
	case cmdCodeMath:
		return icons.Math
	case cmdTable:
		return icons.Table
	case cmdDivider:
		return icons.Divider
	case cmdImage:
		return icons.Image
	case cmdAI:
		return icons.Sparkles
	case cmdDuplicate:
		return icons.Duplicate
	case cmdMoveUp:
		return icons.ArrowUp
	case cmdMoveDown:
		return icons.ArrowDown
	case cmdDelete:
		return icons.Trash
	case cmdMediaFullscreen:
		return icons.Maximize
	case cmdAlignLeft:
		return icons.AlignLeft
	case cmdAlignCenter:
		return icons.AlignCenter
	case cmdAlignRight:
		return icons.AlignRight
	case cmdOpenExternal:
		return icons.LinkOpen
	case cmdTableToggleHeader:
		return icons.Table
	case cmdMindMapToggleLayout:
		return icons.Columns
	case cmdMindMapFullscreen:
		return icons.Maximize
	case cmdMindMapExport:
		return icons.Download
	default:
		return icons.Text
	}
}

// --- 4. Code Block Language Picker & Table Menu & Image Sub-Popovers ---

func (s *Session) renderCodeLangMenuOverlay(c *ui.Context) {
	if s.codeLangMenuBlock == 0 {
		return
	}
	idx := s.blockIndexByID(s.codeLangMenuBlock)
	if idx < 0 {
		s.codeLangMenuBlock = 0
		return
	}
	b := &s.doc.Blocks[idx]
	curCanon := codepreview.CanonicalLanguage(b.Language)

	vp, _, _ := s.overlayViewport(c)
	trigger, ok := s.overlayBtnBounds(fmt.Sprintf("code-lang-%d", b.ID))
	if !ok {
		if r, rOk := s.blockRect(b.ID); rOk && r.W > 0 {
			trigger = ui.Rect{X: max(r.X+r.W-88, r.X), Y: r.Y + 6, W: 80, H: 22}
		} else {
			trigger = ui.Rect{X: vp.X + 200, Y: vp.Y + 100, W: 80, H: 22}
		}
	}
	margin := appUi.MenuPx(theme.PopoverMargin)
	menuW := clampOverlayExtent(appUi.MenuPx(200), vp.W, margin)
	capH := clampOverlayExtent(appUi.MenuPx(304), vp.H, margin)
	spec := appUi.PlaceBelow(trigger).WithViewport(vp).WithAlignX(appUi.AlignX{Kind: appUi.AlignRight}).WithReserveHeight(capH)

	specs := make([]appUi.MenuItemSpec, 0, len(codeLanguages))
	for i, lang := range codeLanguages {
		opt := lang
		specs = append(specs, appUi.MenuItemSpec{
			ID:      fmt.Sprintf("code-lang-item-%d", i),
			Label:   opt.Label,
			Checked: curCanon == opt.Tag,
			OnClick: func() {
				s.pushUndo()
				b.Language = opt.Tag
				b.Dirty = true
				b.CleanSource = ""
				s.codeLangMenuBlock = 0
				s.markDirty()
			},
		})
	}

	ui.Overlay(c, func() {
		appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
			ID:           "code-lang-menu",
			Spec:         spec,
			Width:        menuW,
			EstHeight:    estimateEditorMenuHeight(len(codeLanguages), 0),
			MaxHeightCap: capH,
			Role:         ui.RoleMenu,
			Focusable:    true,
			AutoFocus:    true,
			Inline:       true,
		}, func(shell ui.Element, layout appUi.FloatingMenuLayout) {
			cur := ui.Local(shell, localMenuCursorKey{}, func() int {
				s.codeLangScroll = ui.ScrollState{}
				return -1
			})
			appUi.NavigateMenu(c, shell, specs, cur)
			s.recordOverlayPanel("code-lang-menu", shell)
			shell.Children(func() {
				appUi.Scroll(c.Key("code-lang-scroll"), &s.codeLangScroll).FillWidth().MaxHeight(layout.InnerMaxHeight).
					Children(func() {
						ui.Column(c.Key("code-lang-list")).FillWidth().Gap(appUi.MenuPx(theme.MenuGap)).Children(func() {
							for i, sp := range specs {
								appUi.MenuRow(c, sp, i == *cur)
							}
						})
					})
			})
			if shell.PressedOutside() {
				s.codeLangMenuBlock = 0
			}
		})
	})
}

func (s *Session) renderTableMenuOverlay(c *ui.Context) {
	s.renderTableBorderMenuOverlay(c)
}

// --- 6. Right-side annotations & block-foot fallback ---

const (
	annotationCardMinWidth     float32 = 180
	annotationCardWideMinWidth float32 = 360
)

type annotationLayoutMode uint8

const (
	annotLayoutBelow annotationLayoutMode = iota
	annotLayoutNarrow
	annotLayoutWide
)

func annotationLayoutForWidth(maxW float32) annotationLayoutMode {
	if maxW <= 0 {
		return annotLayoutBelow
	}
	if maxW < annotationCardWideMinWidth {
		return annotLayoutNarrow
	}
	return annotLayoutWide
}

func annotationContentPadLeft(mode annotationLayoutMode) float32 {
	if mode == annotLayoutNarrow {
		return 0
	}
	return theme.Space20
}

type anchoredAnnotation struct {
	ann     *model.Annotation
	blockID model.BlockID
}

type annotationFrame struct {
	railLeft, railWidth float32
	right               []anchoredAnnotation
	below               map[model.BlockID][]*model.Annotation
	hovered             string
	pickerAnn           *model.Annotation
	pickerAnchor        ui.Element
}

func (s *Session) placeAnnotations(c *ui.Context, canvasLeft, canvasWidth float32) annotationFrame {
	var frame annotationFrame
	if s.minimal || len(s.annotations) == 0 {
		return frame
	}
	// Match the centered document flow. Leave room for the widest block's
	// bleed, the gap next to it, and the scrollbar at the right edge.
	flowWidth := min(canvasWidth, s.outerFlowWidth())
	bodyRight := canvasLeft + (canvasWidth+flowWidth)*0.5 - s.rightContentInset()
	frame.railLeft = bodyRight + s.bandBleed() + theme.Space8
	frame.railWidth = max(canvasLeft+canvasWidth-theme.ScrollGutter-frame.railLeft, 0)

	countW, _ := c.MeasureText(0, ui.Span{Text: "1", Size: theme.FontBody, Weight: theme.WeightControl})
	for _, ann := range s.annotations {
		if !isAnnotationVisible(ann) {
			continue
		}
		need := annotationCardMinWidth
		if isReactionOnlyAnnotation(ann) {
			need = 0
		}
		for _, emoji := range ann.Reactions {
			iconW, _ := c.MeasureText(0, ui.Span{Text: emoji, Size: theme.FontBody})
			need = max(need, iconW+countW+2*theme.Space8+theme.Space4+2) // Include the pill's border.
		}
		right := frame.railWidth >= need
		start := s.blockIndexByID(ann.StartBlockID)
		end := s.blockIndexByID(ann.EndBlockID)
		block := max(start, end)
		if right && start >= 0 {
			block = start
		}
		block = s.visibleAnnotationAnchorIndex(block)
		if block < 0 {
			continue
		}
		blockID := s.doc.Blocks[block].ID
		if right {
			frame.right = append(frame.right, anchoredAnnotation{ann: ann, blockID: blockID})
			continue
		}
		if frame.below == nil {
			frame.below = make(map[model.BlockID][]*model.Annotation)
		}
		frame.below[blockID] = append(frame.below[blockID], ann)
	}
	return frame
}

func isReactionOnlyAnnotation(ann *model.Annotation) bool {
	return ann != nil && ann.Note == "" && ann.RewriteResult == "" && ann.Answer == "" && ann.RewritePrompt == "" && ann.AIError == "" && len(ann.Reactions) > 0
}

func (s *Session) renderReactionPill(c *ui.Context, id string, ann *model.Annotation, emoji string) {
	active := s.activeAnnotID == ann.ID || s.hoveredAnnotID == ann.ID || s.reactionPickerAnnotID == ann.ID
	rc := theme.Ocean().ReactionPill(active)
	pill := ui.ButtonBase(c.Key(id)).Height(theme.IconButtonBox).PaddingX(theme.Space8).Gap(theme.Space4).Radius(theme.RadiusPill).
		AlignItems(ui.Center).Justify(ui.Center).
		Cursor(ui.CursorPointer).Label(emoji)
	pillHovered := pill.Hovered()
	pillPressed := pill.Pressed()
	pillBG := rc.BG
	if pillHovered {
		pillBG = rc.HoverBG
		s.frameAnnotations.hovered = ann.ID
	}
	if theme.GlassShellEnabled() {
		appUi.GlassControlSurface(pill, pillHovered, pillPressed, active)
	} else {
		appUi.AnimateSurfaceColors(pill, pillBG, rc.Border, true)
	}
	appUi.TactileCard(pill, pillHovered, pillPressed, active, false)
	pill.Children(func() {
		ui.Text(c, emoji).FontSize(theme.FontBody)
		ui.Text(c, "1").FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(rc.FG)
	})
	appUi.Probe(pill, id)
	if pill.Clicked() {
		s.reactionPickerAnnotID = ""
		s.toggleReactionByID(ann.ID, emoji)
	}
	rightClicked := !s.readOnly && pill.RightClicked()
	if rightClicked {
		if s.reactionPickerAnnotID == ann.ID {
			s.reactionPickerAnnotID = ""
		} else {
			s.reactionPickerAnnotID = ann.ID
		}
	}
	if !s.readOnly && s.reactionPickerAnnotID == ann.ID && (!s.frameAnnotations.pickerAnchor.Valid() || rightClicked) {
		s.frameAnnotations.pickerAnn = ann
		s.frameAnnotations.pickerAnchor = pill
	}
}

func (s *Session) annotationBlockInEditMode(ann *model.Annotation) bool {
	if ann == nil || s.readOnly || s.doc == nil || s.annotInlineEditBlock == 0 || s.focusedBlock < 0 || s.focusedBlock >= len(s.doc.Blocks) {
		return false
	}
	if s.doc.Blocks[s.focusedBlock].ID != s.annotInlineEditBlock {
		return false
	}
	aIdx := s.blockIndexByID(ann.StartBlockID)
	bIdx := s.blockIndexByID(ann.EndBlockID)
	if aIdx < 0 || bIdx < 0 {
		return false
	}
	if aIdx > bIdx {
		aIdx, bIdx = bIdx, aIdx
	}
	return s.focusedBlock >= aIdx && s.focusedBlock <= bIdx
}

// renderAnnotationItem draws one annotation. An annotation keeps its size at
// every text zoom, so the popups it opens do too.
func (s *Session) renderAnnotationItem(c *ui.Context, ann *model.Annotation, maxW float32) {
	appUi.WithMenuScale(1, func() { s.renderAnnotationItemBody(c, ann, maxW) })
}

func (s *Session) renderAnnotationItemBody(c *ui.Context, ann *model.Annotation, maxW float32) {
	pal := theme.Ocean()
	mode := annotationLayoutForWidth(maxW)
	editing := s.editingAnnotID == ann.ID && !s.readOnly
	busy := !s.aiDisabled && !editing && ann.RewriteBusy
	activeVer, verIdx, verTotal, hasVer := s.activeAnnotationVersion(ann)
	isResult := !s.aiDisabled && !editing && !busy && hasVer

	padTop, padRight, padBottom, padLeft := theme.Space8, theme.Space8, theme.Space8, theme.Space10
	if mode == annotLayoutBelow {
		padTop, padRight, padBottom, padLeft = theme.Space10, theme.Space12, theme.Space12, theme.Space12
	}
	glassShell := theme.GlassShellEnabled()
	if glassShell {
		padTop, padRight, padBottom, padLeft = theme.Space8, theme.Space8, theme.Space8, theme.Space8
		if mode == annotLayoutBelow {
			padTop, padRight, padBottom, padLeft = theme.Space12, theme.Space12, theme.Space12, theme.Space12
		}
	}
	card := ui.Column(c.Key("annotation-card-"+ann.ID)).MinWidth(0).
		Padding(padTop, padRight, padBottom, padLeft).
		Gap(theme.Space6).Clip().
		Transition(appUi.GutterHandleTransition())
	if maxW > 0 {
		card.Width(maxW).MaxWidthPercent(100)
	} else {
		card.FillWidth()
	}
	cardHovered := card.Hovered()
	if cardHovered {
		s.frameAnnotations.hovered = ann.ID
	}
	hot := cardHovered || s.hoveredAnnotID == ann.ID
	if glassShell {
		appUi.GroupCardSurface(card)
		if hot || editing || busy {
			card.Border(0.5, pal.SelectedBorder)
		}
	} else {
		borderCol := pal.Hairline
		if hot || editing || busy {
			borderCol = pal.SelectedBorder
		}
		appUi.AnimateSurfaceColors(card.Radius(theme.RadiusLG), pal.Menu, borderCol, true)
	}
	appUi.Probe(card, "annotation-card-"+ann.ID)
	if annPeers := s.collabAnnotationPeers(ann.ID); len(annPeers) > 0 {
		now := time.Now()
		card.DrawOver(func(p *ui.Painter, r ui.Rect) {
			paintCollabCardFrame(p, r, theme.RadiusLG, annPeers, pal, now, false)
			paintCollabBadgeRow(p, r.X+r.W-6, r.Y+4, r, annPeers, nil, pal, now, true)
		})
	}
	card.Children(func() {
		switch {
		case editing:
			s.renderAnnotationHeader(c, ann, false, false)
			s.renderAnnotationEditor(c, ann)
		case busy:
			s.renderAnnotationBusy(c, ann, mode)
		case isResult:
			s.renderAnnotationResultBar(c, ann, activeVer, verIdx, verTotal, mode)
		default:
			if mode == annotLayoutNarrow {
				s.renderAnnotationHeader(c, ann, false, hot && !s.readOnly)
				s.renderAnnotationNote(c, ann)
			} else {
				s.renderAnnotationNoteBar(c, ann)
			}
		}
	})
	if editing && card.PressedOutside() {
		s.commitAnnotationEdit(ann.ID)
	}
}

// renderAnnotationHeader draws the quote row: marker, quoted source text, hover actions.
func (s *Session) renderAnnotationHeader(c *ui.Context, ann *model.Annotation, isResult, showActions bool) {
	pal := theme.Ocean()
	ui.Row(c).FillWidth().MinWidth(0).Height(theme.HeightMicro).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		ui.Row(c).Width(theme.IconInline).Shrink(0).Center().Children(func() {
			if isResult {
				icons.Draw(c, icons.Sparkles, theme.IconInline, pal.DuoIconColors(pal.Accent))
			} else {
				ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(pal.AnnotSendDot)
			}
		})
		head := ann.QuotedText
		if isResult {
			head = theme.Tr("AI 改写", "AI rewrite")
			if ann.Answer != "" {
				head = theme.Tr("AI 回答", "AI answer")
			}
		}
		appUi.FadeText(c, head).Grow(1).Shrink(1).MinWidth(0).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
		if !showActions {
			return
		}
		delBtn := appUi.IconButton(c, icons.Trash, appUi.IconButtonOptions{
			ID: "annotation-delete-" + ann.ID, Label: theme.Tr("删除批注", "Delete annotation"), Size: theme.HeightMicro, IconSize: theme.IconInline, Danger: true,
		})
		if delBtn.Clicked() {
			s.deleteAnnotationByID(ann.ID)
		}
	})
}

// renderAnnotationNoteBar draws the compact Scheme C full-width note bar (C1).
func (s *Session) renderAnnotationNoteBar(c *ui.Context, ann *model.Annotation) {
	pal := theme.Ocean()
	noteTxt := ann.Note
	if noteTxt == "" && !s.aiDisabled {
		noteTxt = ann.RewritePrompt
	}
	ui.Row(c).FillWidth().MinWidth(0).MinHeight(theme.HeightCompact).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		ui.Box(c).Size(theme.Space6, theme.Space6).Shrink(0).Radius(theme.RadiusPill).Background(pal.AnnotSendDot)
		if s.readOnly {
			ui.Text(c, noteTxt).Grow(1).Shrink(1).MinWidth(0).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
		} else {
			body := ui.ButtonBase(c.Key("annotation-edit-" + ann.ID)).Grow(1).Shrink(1).MinWidth(0).
				Cursor(ui.CursorText).Label(theme.Tr("编辑批注", "Edit annotation"))
			body.Children(func() {
				ui.Text(c, noteTxt).FillWidth().MinWidth(0).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
			})
			if body.Clicked() {
				s.beginAnnotationEdit(ann)
			}
		}
		if s.readOnly {
			return
		}
		delBtn := appUi.IconButton(c, icons.Trash, appUi.IconButtonOptions{
			ID: "annotation-delete-" + ann.ID, Label: theme.Tr("删除批注", "Delete annotation"), Size: theme.HeightCompact, IconSize: theme.IconInline, Danger: true,
		})
		if delBtn.Clicked() {
			s.deleteAnnotationByID(ann.ID)
		}
		canRewrite := !s.aiDisabled && (ann.RewritePrompt != "" || (strings.TrimSpace(ann.Note) != "" && s.annotationAIResponder != nil))
		if canRewrite {
			sparkles := icons.Sparkles
			apply := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
				ID: "annotation-accept-" + ann.ID, Label: theme.Tr("按批注改写", "Rewrite"), Leading: &sparkles,
				Style: appUi.ButtonSecondary, Height: theme.HeightCompact,
			})
			if apply.Clicked() {
				if ann.RewritePrompt != "" {
					annID, prompt := ann.ID, ann.RewritePrompt
					s.runOrDeferFlowMutation(func() {
						s.ApplyAnnotationRewrite(annID, prompt)
					})
				} else {
					s.GenerateAnnotationByID(ann.ID)
				}
			}
		}
	})
}

func (s *Session) renderAnnotationNote(c *ui.Context, ann *model.Annotation) {
	pal := theme.Ocean()
	noteTxt := ann.Note
	if noteTxt == "" && !s.aiDisabled {
		noteTxt = ann.RewritePrompt
	}
	if n := len(ann.Thread); n > 0 && !s.aiDisabled {
		if prev := strings.Join(strings.Fields(ann.Thread[n-1].A), " "); prev != "" {
			ui.Text(c, prev).FillWidth().MinWidth(0).SingleLine().
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Placeholder)
		}
	}
	if noteTxt != "" {
		if s.readOnly {
			ui.Text(c, noteTxt).FillWidth().MinWidth(0).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
		} else {
			body := ui.ButtonBase(c.Key("annotation-edit-" + ann.ID)).FillWidth().MinWidth(0).
				Cursor(ui.CursorText).Label(theme.Tr("编辑批注", "Edit annotation"))
			body.Children(func() {
				ui.Text(c, noteTxt).FillWidth().MinWidth(0).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
			})
			if body.Clicked() {
				s.beginAnnotationEdit(ann)
			}
		}
	}
	canRewrite := !s.aiDisabled && !s.readOnly && (ann.RewritePrompt != "" || (strings.TrimSpace(ann.Note) != "" && s.annotationAIResponder != nil))
	if !canRewrite {
		return
	}
	sparkles := icons.Sparkles
	ui.Row(c).FillWidth().Padding(theme.Space4, 0, 0, 0).Justify(ui.End).Children(func() {
		apply := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
			ID: "annotation-accept-" + ann.ID, Label: theme.Tr("按批注改写", "Rewrite"), Leading: &sparkles,
			Style: appUi.ButtonSecondary, Height: theme.HeightCompact,
		})
		if apply.Clicked() {
			if ann.RewritePrompt != "" {
				annID, prompt := ann.ID, ann.RewritePrompt
				s.runOrDeferFlowMutation(func() {
					s.ApplyAnnotationRewrite(annID, prompt)
				})
			} else {
				s.GenerateAnnotationByID(ann.ID)
			}
		}
	})
}

// renderAnnotationBusy renders the in-flight generation bar (C3) with stop control and prompt history.
func (s *Session) renderAnnotationBusy(c *ui.Context, ann *model.Annotation, mode annotationLayoutMode) {
	pal := theme.Ocean()
	isFollowup := len(ann.Thread) > 0
	statusLabel := theme.Tr("思考中…", "Thinking…")
	if isFollowup {
		statusLabel = theme.Tr("正在按追问改写…", "Revising follow-up…")
	}
	ui.Row(c).FillWidth().MinWidth(0).MinHeight(theme.HeightCompact).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		ui.Row(c).Width(theme.IconInline).Shrink(0).Center().Children(func() {
			ui.Spinner(c).FontSize(theme.IconInline).TextColor(pal.Accent)
		})
		ui.Text(c, statusLabel).Grow(1).Shrink(1).MinWidth(0).SingleLine().
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
		if !s.readOnly {
			stopIc := icons.Stop
			stopBtn := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
				ID: "ann-stop-" + ann.ID, Label: theme.Tr("停止", "Stop"), Leading: &stopIc,
				Style: appUi.ButtonSecondary, Height: theme.HeightCompact,
			})
			if stopBtn.Clicked() {
				s.CancelAnnotationGeneration(ann.ID)
			}
		}
	})
	prompts := make([]string, 0, len(ann.Thread)+1)
	for _, t := range ann.Thread {
		prompts = append(prompts, t.Q)
	}
	if strings.TrimSpace(ann.Note) != "" {
		prompts = append(prompts, ann.Note)
	}
	if len(prompts) > 0 {
		s.renderAnnotationPromptHistory(c, ann.ID, prompts, len(prompts)-1, false, mode)
	}
}

// renderAnnotationResultBar renders Scheme C's control bar for single-turn (C2) and multi-turn (C4) results.
func (s *Session) renderAnnotationResultBar(c *ui.Context, ann *model.Annotation, activeVer annotationVersion, verIdx, verTotal int, mode annotationLayoutMode) {
	pal := theme.Ocean()
	narrow := mode == annotLayoutNarrow
	isAnswer := activeVer.Kind == model.AnnotationReplyAnswer
	versions := annotationVersions(ann)

	renderActions := func() {
		if s.readOnly {
			return
		}
		if isAnswer {
			checkIc := icons.Check
			padX := theme.Space10
			if narrow {
				padX = theme.Space8
			}
			done := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
				ID: "ann-answer-done-" + ann.ID, Label: theme.Tr("知道了", "Got it"), Leading: &checkIc,
				Style: appUi.ButtonSecondary, SecondaryShellBG: true, Height: theme.HeightCompact, PaddingX: padX,
			})
			if done.Clicked() {
				s.deleteAnnotationByID(ann.ID)
			}
			return
		}
		dismiss := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
			ID: "ann-dismiss-" + ann.ID, Label: theme.Tr("忽略", "Dismiss"),
			Style: appUi.ButtonGhost, Height: theme.HeightCompact,
		})
		if dismiss.Clicked() {
			s.dismissAnnotationRewrite(ann.ID)
		}
		acc := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
			ID: "ann-accept-" + ann.ID, Label: theme.Tr("替换原文", "Replace"),
			Style: appUi.ButtonPrimary, Height: theme.HeightCompact,
		})
		if acc.Clicked() {
			annID, text := ann.ID, activeVer.Text
			s.runOrDeferFlowMutation(func() {
				s.ApplyAnnotationRewrite(annID, text)
			})
		}
	}

	inlinePromptInHeader := mode == annotLayoutBelow && isAnswer && verTotal == 1 && strings.TrimSpace(activeVer.Prompt) != ""
	actionsBelow := narrow && (!isAnswer || theme.GlassShellEnabled())

	// Top row: sparkles + version switcher / title / inline prompt + right-aligned actions.
	ui.Row(c).FillWidth().MinWidth(0).MinHeight(theme.HeightCompact).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		ui.Row(c).Width(theme.IconInline).Shrink(0).Center().Children(func() {
			icons.Draw(c, icons.Sparkles, theme.IconInline, pal.DuoIconColors(pal.Accent))
		})
		switch {
		case verTotal > 1:
			ui.Row(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
				prevBtn := appUi.IconButton(c, icons.ChevronLeft, appUi.IconButtonOptions{
					ID: "ann-ver-prev-" + ann.ID, Label: theme.Tr("上一版", "Previous version"),
					Size: theme.IconButtonBox, IconSize: theme.IconMicro, Disabled: verIdx <= 0,
				})
				if prevBtn.Clicked() && verIdx > 0 {
					s.setAnnotationVersion(ann.ID, verIdx-1)
				}
				ui.Text(c, fmt.Sprintf("%d / %d", verIdx+1, verTotal)).SingleLine().
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.TextSecondary)
				nextBtn := appUi.IconButton(c, icons.ChevronRight, appUi.IconButtonOptions{
					ID: "ann-ver-next-" + ann.ID, Label: theme.Tr("下一版", "Next version"),
					Size: theme.IconButtonBox, IconSize: theme.IconMicro, Disabled: verIdx >= verTotal-1,
				})
				if nextBtn.Clicked() && verIdx < verTotal-1 {
					s.setAnnotationVersion(ann.ID, verIdx+1)
				}
			})
		case !narrow && !isAnswer:
			ui.Text(c, theme.Tr("批注", "Note")).Shrink(0).SingleLine().
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Placeholder)
			appUi.FadeText(c, activeVer.Prompt).Grow(1).Shrink(1).MinWidth(0).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
		case inlinePromptInHeader:
			ui.Text(c, theme.Tr("AI 回答", "AI answer")).Shrink(0).SingleLine().
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
			ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Padding(0, 0, 0, theme.Space8).AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				ui.Text(c, theme.Tr("批注", "Note")).Shrink(0).SingleLine().
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Placeholder)
				appUi.FadeText(c, activeVer.Prompt).Grow(1).Shrink(1).MinWidth(0).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Text)
			})
		default:
			head := theme.Tr("AI 改写", "AI rewrite")
			if isAnswer {
				head = theme.Tr("AI 回答", "AI answer")
			}
			appUi.FadeText(c, head).Grow(1).Shrink(1).MinWidth(0).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
		}
		if !actionsBelow && !s.readOnly {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(theme.Space4).Children(renderActions)
		}
	})

	// Multi-turn prompt history (or single-turn prompt when not already placed in the header).
	if verTotal > 1 || narrow || (isAnswer && !inlinePromptInHeader) {
		prompts := make([]string, len(versions))
		for i, v := range versions {
			prompts[i] = v.Prompt
		}
		if len(prompts) > 0 && (verTotal > 1 || strings.TrimSpace(prompts[0]) != "") {
			s.renderAnnotationPromptHistory(c, ann.ID, prompts, verIdx, verTotal > 1, mode)
		}
	}

	// Body preview: always shown for AI answers; for rewrites, shown only when the paragraph
	// is focused for editing (so inline diff in the paragraph yields cleanly to the editor input).
	padLeft := annotationContentPadLeft(mode)
	renderBodyWrap := func(fn func()) {
		ui.Box(c).FillWidth().MinWidth(0).Padding(theme.Space2, 0, theme.Space2, padLeft).Children(func() {
			col := ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space4)
			if mode == annotLayoutBelow {
				col.MaxWidth(theme.AnnotBelowContentMaxWidth)
			}
			col.Children(fn)
		})
	}
	if isAnswer {
		renderBodyWrap(func() {
			s.annotationMarkdown(c, activeVer.Text, mode)
		})
	} else if s.annotationBlockInEditMode(ann) {
		renderBodyWrap(func() {
			fontSize, lineH := theme.FontBody, theme.LineTitle
			switch mode {
			case annotLayoutNarrow:
				fontSize, lineH = theme.FontSmall, theme.LineBody
			case annotLayoutBelow:
				fontSize, lineH = theme.FontEditor, theme.LineEditor
				if q := strings.TrimSpace(ann.QuotedText); q != "" {
					ui.Text(c, q).FillWidth().MinWidth(0).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineBody).TextColor(pal.Placeholder).Strikethrough()
				}
			}
			ui.Text(c, activeVer.Text).FillWidth().MinWidth(0).
				FontSize(fontSize).FixedLineHeight(lineH).TextColor(pal.SelectionFG)
		})
	}

	// Narrow rail fallback: put rewrite actions on their own right-aligned row above follow-up.
	if actionsBelow && !s.readOnly {
		ui.Row(c).FillWidth().Padding(theme.Space2, 0, 0, 0).AlignItems(ui.Center).Justify(ui.End).Gap(theme.Space4).Children(renderActions)
	}

	s.renderAnnotationFollowup(c, ann, verTotal > 1, mode)
}

// renderAnnotationPromptHistory displays initial note + follow-up rounds, folding middle turns when > 2.
func (s *Session) renderAnnotationPromptHistory(c *ui.Context, id string, prompts []string, activeIdx int, selectable bool, mode annotationLayoutMode) {
	pal := theme.Ocean()
	padLeft := annotationContentPadLeft(mode)
	expanded := s.annotThreadExpanded != nil && s.annotThreadExpanded[id]

	renderTurnRow := func(turnIdx int, text string) {
		label := theme.Tr("追问", "Follow-up")
		if turnIdx == 0 {
			label = theme.Tr("批注", "Note")
		} else if len(prompts) > 2 {
			label = fmt.Sprintf(theme.Tr("追问 %d", "Follow-up %d"), turnIdx)
		}
		isActive := turnIdx == activeIdx
		txtCol := pal.TextSecondary
		if isActive {
			txtCol = pal.Text
		}
		rowFn := func() {
			ui.Text(c, label).Shrink(0).SingleLine().
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Placeholder)
			ui.Text(c, text).Grow(1).Shrink(1).MinWidth(0).
				FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(txtCol)
		}
		if selectable {
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("ann-turn-%s-%d", id, turnIdx))).FillWidth().MinWidth(0).
				Radius(theme.RadiusSM).Padding(theme.Space2, theme.Space4).AlignItems(ui.Start).Gap(theme.Space8).
				Cursor(ui.CursorPointer).Label(label)
			slide := theme.GlassShellEnabled() && isActive && appUi.SlidesSelection(c)
			if theme.GlassShellEnabled() {
				// A sliding capsule, drawn as the row's first child, is the selection surface.
				appUi.GlassListRowSurface(btn, isActive && !slide, !isActive && btn.Hovered())
			} else if btn.Hovered() {
				btn.Background(pal.Hover)
			}
			btn.Children(func() {
				if slide {
					appUi.SlidingSelectionPill(c, annotTurnSelectionMatch{session: s, id: id})
				}
				rowFn()
			})
			if btn.Clicked() {
				s.setAnnotationVersion(id, turnIdx)
			}
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Start).Gap(theme.Space8).Children(rowFn)
	}

	histCol := ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, padLeft).Gap(theme.Space2)
	if mode == annotLayoutBelow {
		histCol.MaxWidth(theme.AnnotBelowContentMaxWidth + padLeft)
	}
	histCol.Children(func() {
		n := len(prompts)
		if n <= 2 || expanded {
			for i, p := range prompts {
				renderTurnRow(i, p)
			}
			if n > 2 {
				toggle := ui.ButtonBase(c.Key("ann-thread-toggle-" + id)).Height(theme.HeightMicro).PaddingX(theme.Space4).
					Radius(theme.RadiusSM).AlignItems(ui.Center).Gap(theme.Space4).Cursor(ui.CursorPointer).
					Label(theme.Tr("收起历史", "Collapse history"))
				if toggle.Hovered() {
					toggle.Background(pal.Hover)
				}
				toggle.Children(func() {
					icons.DrawAnimated(c, icons.ChevronUp, theme.IconMicro, pal.DuoIconColors(pal.Placeholder), toggle.Hovered() || toggle.Pressed())
					ui.Text(c, theme.Tr("收起历史", "Collapse history")).SingleLine().
						FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.Placeholder)
				})
				if toggle.Clicked() {
					if s.annotThreadExpanded == nil {
						s.annotThreadExpanded = make(map[string]bool)
					}
					s.annotThreadExpanded[id] = false
					s.requestRedraw()
				}
			}
			return
		}

		// Folded view for 3+ rounds: show first note, fold toggle, and active/latest follow-up.
		renderTurnRow(0, prompts[0])
		hidden := n - 2
		showMidActive := activeIdx > 0 && activeIdx < n-1
		if showMidActive {
			hidden = n - 3
		}
		if hidden > 0 {
			lbl := fmt.Sprintf(theme.Tr("展开其余 %d 条追问", "Show %d earlier follow-ups"), hidden)
			toggle := ui.ButtonBase(c.Key("ann-thread-toggle-" + id)).Height(theme.HeightMicro).PaddingX(theme.Space4).
				Radius(theme.RadiusSM).AlignItems(ui.Center).Gap(theme.Space4).Cursor(ui.CursorPointer).Label(lbl)
			if toggle.Hovered() {
				toggle.Background(pal.Hover)
			}
			toggle.Children(func() {
				icons.DrawAnimated(c, icons.ChevronDown, theme.IconMicro, pal.DuoIconColors(pal.Placeholder), toggle.Hovered() || toggle.Pressed())
				ui.Text(c, lbl).SingleLine().
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.Placeholder)
			})
			if toggle.Clicked() {
				if s.annotThreadExpanded == nil {
					s.annotThreadExpanded = make(map[string]bool)
				}
				s.annotThreadExpanded[id] = true
				s.requestRedraw()
			}
		}
		if showMidActive {
			renderTurnRow(activeIdx, prompts[activeIdx])
		}
		renderTurnRow(n-1, prompts[n-1])
	})
}

// renderAnnotationFollowup is the rounded follow-up input bar under an AI reply: type, Enter or click arrow to send.
func (s *Session) renderAnnotationFollowup(c *ui.Context, ann *model.Annotation, hasMultipleTurns bool, mode annotationLayoutMode) {
	if s.readOnly || s.aiDisabled || s.annotationAIResponder == nil {
		return
	}
	pal := theme.Ocean()
	if s.followupDrafts == nil {
		s.followupDrafts = make(map[string]*string)
	}
	draft := s.followupDrafts[ann.ID]
	if draft == nil {
		draft = new(string)
		s.followupDrafts[ann.ID] = draft
	}
	ph := theme.Tr("不满意？继续追问…", "Not quite right? Ask a follow-up…")
	if hasMultipleTurns {
		ph = theme.Tr("还想怎么改？继续追问…", "Refine further…")
	}
	hasDraft := strings.TrimSpace(*draft) != ""
	id := ann.ID

	padTop, padLeft := float32(0), float32(0)
	if mode == annotLayoutBelow {
		padTop, padLeft = theme.Space2, theme.Space20
	}
	ui.Box(c).FillWidth().MinWidth(0).Padding(padTop, 0, 0, padLeft).Children(func() {
		field := ui.Row(c.Key("ann-followup-wrap-"+id)).FillWidth().MinWidth(0).MinHeight(theme.HeightControl).
			Padding(theme.Space4, theme.Space4, theme.Space4, theme.Space10).Gap(theme.Space6).AlignItems(ui.Center)
		if theme.GlassShellEnabled() {
			appUi.GlassControlSurface(field, field.Hovered(), false, false).Radius(theme.RadiusMD)
		} else {
			field.Radius(theme.RadiusMD).Background(pal.Shell)
		}
		field.Children(func() {
			in := ui.TextAreaBase(c.Key("ann-followup-"+id), draft).Grow(1).Shrink(1).MinWidth(0).Lines(1, 4).
				Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
				Placeholder(ph).PlaceholderColor(pal.Placeholder).Label(theme.Tr("追问", "Follow up"))
			appUi.AutoHideScrollbars(c, in)
			appUi.InputEditMenu(in)
			appUi.Probe(in, "ann-followup-"+id)
			composing := in.Composing()
			in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
				if composing {
					return false
				}
				switch {
				case k.Key == ui.KeyEscape:
					*draft = ""
					return true
				case k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift):
					return true
				case isAnnotationSubmitKey(k):
					if s.SendAnnotationFollowup(id, k.Text()) {
						delete(s.followupDrafts, id)
					}
					return true
				}
				return false
			}))
			if in.Focused() {
				s.frameTabChildFocused = true
			}

			sendBG := pal.BtnBorder
			sendFG := pal.AccentText
			if hasDraft {
				sendBG = pal.Accent
			}
			sendBtn := ui.ButtonBase(c.Key("ann-followup-send-"+id)).Size(theme.IconButtonBox, theme.IconButtonBox).
				Shrink(0).Center().Radius(theme.RadiusPill).Background(sendBG).
				Label(theme.Tr("发送追问", "Send follow-up"))
			if hasDraft {
				sendBtn.Cursor(ui.CursorPointer)
				if sendBtn.Hovered() {
					sendBtn.Background(pal.AccentHover)
				}
			} else {
				sendBtn.Disabled(true)
			}
			sendBtn.Children(func() {
				icons.Draw(c, icons.ArrowUp, theme.IconMicro, pal.MonoIconColors(sendFG))
			})
			appUi.Probe(sendBtn, "ann-followup-send-"+id)
			if hasDraft && sendBtn.Clicked() {
				if s.SendAnnotationFollowup(id, *draft) {
					delete(s.followupDrafts, id)
				}
			}
		})
	})
}

// Mixed-axis trackpad events otherwise end at the first horizontal scroller,
// even when the vertical component is much larger. Leave pure Y to MyGo.
func (s *Session) scrollOverStrip(ev ui.InputEvent) bool {
	return ev.DX != 0 && s.ForwardDocumentScroll(ev)
}

// ForwardDocumentScroll routes vertical gestures from controls outside the
// scroll tree to the paper. Menus and fullscreen views keep their own input.
func (s *Session) ForwardDocumentScroll(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputScroll || ev.DY == 0 || ev.Mods&(ui.Ctrl|ui.Cmd|ui.Shift) != 0 ||
		math.Abs(float64(ev.DX)) > math.Abs(float64(ev.DY)) || s.bodyScroll.MaxY <= 0 ||
		s.previewMedia != nil {
		return false
	}
	for _, st := range s.mindMapStates {
		if st != nil && st.IsFullscreenOverlayActive() {
			return false
		}
	}
	s.scrollInputSeen = true
	if !ev.Precise {
		// A wheel notch glides as it does over the page itself.
		from := s.bodyScroll.Y
		if s.bodyScroll.Scrolling() && (s.railWheelTo-from)*ev.DY > 0 {
			from = s.railWheelTo
		}
		if next := min(max(from+ev.DY, 0), s.bodyScroll.MaxY); next != from {
			s.railWheelTo = next
			s.bodyScroll.ScrollTo(s.bodyScroll.X, next, ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut})
		}
		return true
	}
	next := min(max(s.bodyScroll.Y+ev.DY, 0), s.bodyScroll.MaxY)
	if next != s.bodyScroll.Y {
		s.bodyScroll.Y = next
		if s.bodyScroll.Scrolling() {
			s.bodyScroll.ScrollTo(s.bodyScroll.X, next, ui.Animation{})
		}
	}
	return true
}

// renderAnnotationEditor edits the note in place: Enter or clicking outside saves, Shift+Enter breaks the line, Esc cancels.
func (s *Session) renderAnnotationEditor(c *ui.Context, ann *model.Annotation) {
	pal := theme.Ocean()
	in := ui.TextAreaBase(c.Key("edit-ann-"+ann.ID), &s.editingAnnotText).FillWidth().MinWidth(0).Lines(1, 8).
		Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
		Placeholder(theme.Tr("写下批注…", "Write a note…")).PlaceholderColor(pal.Placeholder).Label(theme.Tr("批注内容", "Annotation")).
		Bind(&s.editingHandle)
	appUi.AutoHideScrollbars(c, in)
	appUi.InputEditMenu(in)
	composing := in.Composing()
	in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
		if composing {
			return false
		}
		switch {
		case k.Key == ui.KeyEscape:
			s.editingAnnotID = ""
			return true
		case k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift):
			return true
		case isAnnotationSubmitKey(k):
			if s.editingAnnotID != ann.ID {
				return true
			}
			s.editingAnnotText = k.Text()
			s.commitAnnotationEdit(ann.ID)
			return true
		}
		return false
	}))
	if in.Focused() {
		s.frameTabChildFocused = true
	}
	if s.editingFocusPending {
		in.Focus()
		s.editingFocusPending = false
	}
}

// flushAnnotationEdit saves an open annotation draft before the editor drops its transient state.
func (s *Session) flushAnnotationEdit() {
	if s.editingAnnotID != "" {
		s.commitAnnotationEdit(s.editingAnnotID)
	}
}

// beginAnnotationEdit opens the card for editing, first saving any other card left open.
func (s *Session) beginAnnotationEdit(ann *model.Annotation) {
	if s.editingAnnotID == ann.ID {
		return
	}
	if s.toolbarPop == "comment" {
		s.toolbarPop = ""
	}
	s.flushAnnotationEdit()
	s.editingAnnotID = ann.ID
	s.editingAnnotText = ann.Note
	if s.editingAnnotText == "" {
		s.editingAnnotText = ann.RewritePrompt
	}
	s.editingFocusPending = true
}

// commitAnnotationEdit saves the draft into whichever field the card shows
// (the note, or the rewrite prompt of a prompt-only card); clearing it removes the annotation.
func (s *Session) commitAnnotationEdit(id string) {
	s.ensureAnnotationsLoaded()
	text := strings.TrimSpace(s.editingAnnotText)
	for _, ann := range s.annotations {
		if ann.ID != id {
			continue
		}
		promptOnly := ann.Note == "" && ann.RewritePrompt != ""
		if text == "" && len(ann.Reactions) == 0 && (promptOnly || ann.RewritePrompt == "") {
			s.editingAnnotID = ""
			s.deleteAnnotationByID(id)
			return
		}
		if promptOnly {
			s.editingAnnotID = ""
			if text != "" && text != ann.RewritePrompt {
				s.pushUndo()
				ann.RewritePrompt = text
				s.persistAnnotations()
			}
			return
		}
		s.updateAnnotationNote(id, text)
		return
	}
	s.editingAnnotID = ""
}

func (s *Session) estimateAnnotationRowMetrics(ann *model.Annotation, isEditing bool) (height, stepGap float32) {
	if isReactionOnlyAnnotation(ann) {
		return 24, 4
	}
	stepGap = 8
	switch {
	case isEditing:
		height = 64
	case !s.aiDisabled && ann.Answer != "":
		lines := max((len([]rune(ann.Answer))+15)/16, 1)
		height = 96 + float32(lines-1)*theme.LineBody
	case !s.aiDisabled && ann.RewriteResult != "":
		height = 154
	default:
		lines := max((len([]rune(ann.Note))+11)/12, 1)
		height = 64 + float32(lines-1)*theme.LineBody
		if !s.aiDisabled && ann.RewritePrompt != "" {
			height += 36
		}
	}
	if len(ann.Reactions) > 0 {
		height += 28
	}
	return height, stepGap
}

func (s *Session) renderAnnotationRail(c *ui.Context) {
	frame := &s.frameAnnotations
	if len(frame.right) == 0 {
		s.setAnnotExtraBottom(0)
		return
	}
	railTop := s.editorRect.Y
	railHeight := s.editorRect.H
	if railHeight <= 0 {
		railHeight = s.viewportHeight - railTop
	}

	type railEntry struct {
		ann     *model.Annotation
		targetY float32
		height  float32
		gap     float32
	}
	rows := make([]railEntry, 0, len(frame.right))
	for _, anchored := range frame.right {
		ann := anchored.ann
		idx := s.blockIndexByID(anchored.blockID)
		if idx < 0 {
			continue
		}
		targetY := s.canvasTopPad() - s.bodyScroll.Y
		if r, ok := s.blockRect(anchored.blockID); ok {
			targetY = r.Y - railTop
			if prev := s.prevVisibleBlock(idx); prev != nil {
				targetY += s.blockGap(prev, &s.doc.Blocks[idx])
			}
		}
		h, g := s.estimateAnnotationRowMetrics(ann, s.editingAnnotID == ann.ID)
		if mh := s.annotRowHeights[ann.ID]; mh > 0 {
			h = mh
		}
		rows = append(rows, railEntry{ann: ann, targetY: targetY, height: h, gap: g})
	}
	slices.SortStableFunc(rows, func(a, b railEntry) int {
		return cmp.Compare(a.targetY, b.targetY)
	})

	// Cards stacked past the document end need room below it, or the last ones can never scroll into view.
	stackBottom := float32(-math.MaxFloat32)
	for _, row := range rows {
		stackBottom = max(row.targetY, stackBottom+row.gap) + row.height
	}
	extra := float32(0)
	if last := s.visibleAnnotationAnchorIndex(-1); last >= 0 {
		if r, ok := s.blockRect(s.doc.Blocks[last].ID); ok {
			tail := s.scale(editorBottomPad)
			if !s.readOnly {
				tail += s.scale(120)
			}
			extra = max(stackBottom+theme.Space24-(r.Y+r.H-railTop)-tail, 0)
		}
	}
	s.setAnnotExtraBottom(extra)

	ui.Overlay(c, func() {
		rail := ui.Box(c.Key("annotation-rail")).Absolute().Left(frame.railLeft).Top(railTop).
			Width(frame.railWidth).Height(railHeight).PassThrough().Clip()
		appUi.Probe(rail, "annotation-rail")
		rail.Children(func() {
			bottom := float32(-math.MaxFloat32)
			for _, row := range rows {
				ann := row.ann
				top := max(row.targetY, bottom+row.gap)
				bottom = top + row.height
				if bottom <= 0 || top >= railHeight {
					if ann.ID == s.editingAnnotID {
						s.editingFocusPending = true
					}
					continue
				}

				slot := ui.Column(c.Key("annotation-wrap-" + ann.ID)).Absolute().Top(top).Left(0).
					Width(frame.railWidth).AlignItems(ui.Start).Gap(theme.Space4).
					HandleInput(s.ForwardDocumentScroll)
				slot.DrawOver(func(_ *ui.Painter, r ui.Rect) {
					if r.H > 0 {
						if s.annotRowHeights == nil {
							s.annotRowHeights = make(map[string]float32)
						}
						if prev, ok := s.annotRowHeights[ann.ID]; !ok || math.Abs(float64(prev-r.H)) > 1 {
							s.annotRowHeights[ann.ID] = r.H
							c.Invalidate()
						}
					}
				})
				slot.Children(func() {
					if !isReactionOnlyAnnotation(ann) {
						s.renderAnnotationItem(c, ann, frame.railWidth)
					}
					if len(ann.Reactions) > 0 {
						ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
							for rIdx, em := range ann.Reactions {
								s.renderReactionPill(c, fmt.Sprintf("reaction-pill-%s-%d", ann.ID, rIdx), ann, em)
							}
						})
					}
				})
			}
		})
		if rail.FocusWithin() && !s.frameTabChildFocused {
			rail.Shortcut(0, ui.KeyTab)
			rail.Shortcut(ui.Shift, ui.KeyTab)
		}
	})
}

func (s *Session) setAnnotExtraBottom(v float32) {
	if math.Abs(float64(v-s.annotExtraBottom)) > 1 {
		s.annotExtraBottom = v
		s.requestRedraw()
	}
}

func (s *Session) visibleAnnotationAnchorIndex(anchor int) int {
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		return -1
	}
	if anchor < 0 {
		for k := len(s.doc.Blocks) - 1; k >= 0; k-- {
			if !s.isBlockHiddenByFold(k) {
				return k
			}
		}
		return 0
	}
	if s.isBlockHiddenByFold(anchor) {
		for k := anchor - 1; k >= 0; k-- {
			if !s.isBlockHiddenByFold(k) {
				return k
			}
		}
	}
	return anchor
}

func (s *Session) renderBlockAnnotationsFoot(c *ui.Context, b *model.Block) {
	anchored := s.frameAnnotations.below[b.ID]
	if len(anchored) == 0 {
		return
	}
	botPad := theme.Space2
	if b.Kind == model.BlockTable {
		botPad = theme.Space10
	}

	strip := ui.Column(c.Key(fmt.Sprintf("annotate-foot-%d", b.ID))).FillWidth().MinWidth(0).
		Padding(theme.Space6, 0, botPad, 0).Gap(theme.Space6).AlignItems(ui.Start)
	appUi.DisableContextMenu(strip)
	strip.Children(func() {
		if slices.ContainsFunc(anchored, func(ann *model.Annotation) bool { return len(ann.Reactions) > 0 }) {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
				for _, ann := range anchored {
					if len(ann.Reactions) > 0 {
						s.renderReactionPill(c, fmt.Sprintf("annotation-marker-%s", ann.ID), ann, ann.Reactions[0])
					}
				}
			})
		}
		for _, ann := range anchored {
			if !isReactionOnlyAnnotation(ann) {
				s.renderAnnotationItem(c, ann, 0)
			}
		}
	})
}

func (s *Session) renderAnnotationReactionPicker(c *ui.Context) {
	if s.reactionPickerAnnotID == "" {
		return
	}
	targetAnn := s.frameAnnotations.pickerAnn
	anchor := s.frameAnnotations.pickerAnchor
	if targetAnn == nil || targetAnn.ID != s.reactionPickerAnnotID || !anchor.Valid() {
		s.reactionPickerAnnotID = ""
		return
	}

	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	vp, _, _ := s.overlayViewport(c)
	anchorRect := anchor.Bounds()
	padY := appUi.MenuPx(theme.Space4)
	padX := appUi.MenuPx(theme.Space6)
	gap := appUi.MenuPx(theme.Space4)
	margin := appUi.MenuPx(theme.PopoverMargin)
	btnSize := appUi.MenuPx(theme.HeightCompact)
	w, h, rows := reactionPickerMetrics(vp.W, padY, padX, gap, margin, btnSize, glassShell)
	spec := appUi.PlaceBelow(anchorRect).WithViewport(vp).
		WithAlignX(appUi.AlignX{Kind: appUi.AlignPinLeft})
	btnRadius := appUi.MenuPx(theme.RadiusMD)
	if glassShell {
		btnRadius = appUi.MenuPx(theme.RadiusListG)
	}
	emojiSize := appUi.MenuPx(theme.FontTitle)
	ui.Overlay(c, func() {
		appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
			ID:        "foot-reaction-picker",
			Spec:      spec,
			Width:     w,
			EstHeight: h,
			NoPadding: true,
			Inline:    true,
		}, func(picker ui.Element, _ appUi.FloatingMenuLayout) {
			s.recordOverlayPanel("foot-reaction-picker", picker)
			picker.Children(func() {
				row := ui.Row(c.Key("foot-reaction-picker-row-"+targetAnn.ID)).FillWidth().Padding(padY, padX).Gap(gap).AlignItems(ui.Center)
				if rows > 1 {
					row.Wrap()
				}
				row.Children(func() {
					for eIdx, emoji := range reactionEmojis {
						btnID := fmt.Sprintf("foot-pick-emoji-%s-%d", targetAnn.ID, eIdx)
						selected := slices.Contains(targetAnn.Reactions, emoji)
						btn := ui.ButtonBase(c.Key(btnID)).Size(btnSize, btnSize).Shrink(0).Center().Radius(btnRadius).
							Cursor(ui.CursorPointer).Label(emoji)
						btnHovered := btn.Hovered()
						btnPressed := btn.Pressed()
						btnBG, btnBD := ui.Transparent, ui.Transparent
						if selected {
							btnBG, btnBD = pal.Selected, pal.SelectedBorder
						} else if btnPressed {
							btnBG = pal.Selected
						} else if btnHovered {
							btnBG = pal.Hover
						}
						if glassShell {
							if selected {
								appUi.GlassListSelectedSurface(btn)
							} else {
								if btnHovered && !btnPressed {
									btnBG = pal.Glass(false).MenuHoverBG
								}
								btn.Background(btnBG).Border(0.5, ui.Transparent)
							}
						} else {
							appUi.AnimateSurfaceColors(btn, btnBG, btnBD, selected)
						}
						appUi.TactileButton(btn, btnHovered, btnPressed, false)
						btn.Children(func() {
							ui.Text(c, emoji).FontSize(emojiSize)
						})
						appUi.Probe(btn, btnID)
						if btn.Clicked() {
							s.reactionPickerAnnotID = ""
							s.toggleReactionByID(targetAnn.ID, emoji)
						}
					}
				})
			})
			if picker.PressedOutside() || picker.OverlayShortcut(0, ui.KeyEscape) {
				s.reactionPickerAnnotID = ""
				c.Invalidate()
			}
		})
	})
}

type colorFGSelectionMatch struct{ session *Session }
type colorBGSelectionMatch struct{ session *Session }
type calloutKindSelectionMatch struct{ session *Session }
type annotTurnSelectionMatch struct {
	session *Session
	id      string
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
