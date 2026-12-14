package editor

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const inlineTitleDraftPrefix = ".block-draft-"

// InlineTitleCallbacks wires validation and rename/materialization for the paper-top inline title.
type InlineTitleCallbacks struct {
	// Validate 在编辑草稿变化时即时校验（不改盘）；返回 nil 表示合法
	Validate func(notePath, newTitle string) error
	// Commit 在按 Enter 或失焦时执行重命名/物化；返回 error 时保持错误提示
	Commit func(notePath, newTitle string) error
}

// inlineTitleDisplayName computes the editable title shown at the top of the editor paper.
func inlineTitleDisplayName(path string) string {
	if path == "" {
		return ""
	}
	base := filepath.Base(path)
	if strings.HasPrefix(base, inlineTitleDraftPrefix) {
		return ""
	}
	if strings.EqualFold(filepath.Ext(base), ".md") && len(base) > len(".md") {
		return base[:len(base)-len(".md")]
	}
	return base
}

func sanitizeInlineTitle(raw string) string {
	if !strings.ContainsAny(raw, "\r\n\t") {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	prevSpace := false
	for _, r := range raw {
		if r == '\r' || r == '\n' || r == '\t' {
			if b.Len() > 0 && !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = r == ' '
	}
	return strings.TrimRight(b.String(), " ")
}

func (s *Session) inlineTitleFont() ui.Font {
	fontSize := s.scale(theme.FontDisplay)
	lineH := s.scale(theme.LineDisplay)
	return ui.Font{
		Family:     resolvedEditorFont(),
		Size:       fontSize,
		Weight:     theme.WeightTitle,
		LineHeight: lineH / fontSize,
	}
}

func (s *Session) inlineTitleOnLastVisualLine(text string, caret int) (bool, float32) {
	if s.inlineTitleInputRect.W <= 0 || text == "" {
		return true, s.inlineTitleInputRect.X
	}
	lay := ui.ShapeText(text, s.inlineTitleFont(), max(s.inlineTitleInputRect.W, 1))
	line, count, cx := caretLine(lay, text, clampInt(caret, 0, utf8.RuneCountInString(text)))
	return count <= 1 || line >= count-1, s.inlineTitleInputRect.X + cx
}

func (s *Session) inlineTitleCaretOffsetAtX(text string, winX float32) int {
	n := utf8.RuneCountInString(text)
	if n == 0 || s.inlineTitleInputRect.W <= 0 {
		return n
	}
	lay := ui.ShapeText(text, s.inlineTitleFont(), max(s.inlineTitleInputRect.W, 1))
	lines := lay.Lines()
	if len(lines) == 0 {
		return n
	}
	ln := lines[len(lines)-1]
	cp := lay.PositionAt(ui.Point{X: winX - s.inlineTitleInputRect.X, Y: ln.Rect.Y + ln.Rect.H*0.5})
	return clampInt(utf16OffsetToRuneOffset(text, cp.Index), 0, n)
}

func (s *Session) canShowInlineTitle() bool {
	if s == nil {
		return false
	}
	return s.inlineTitleEnabled && !s.embedded && !s.minimal && s.previewMedia == nil && s.isMarkdownNote() && s.notePath != ""
}

func (s *Session) pointInInlineTitleBand(wy float32) bool {
	return s.canShowInlineTitle() && s.inlineTitleRect.H > 0 && wy <= s.inlineTitleRect.Y+s.inlineTitleRect.H
}

// SetInlineTitleEnabled toggles rendering of the paper-top inline note title.
func (s *Session) SetInlineTitleEnabled(enabled bool) {
	if s == nil {
		return
	}
	s.inlineTitleEnabled = enabled
	if !enabled {
		s.inlineTitleDraft = inlineTitleDisplayName(s.notePath)
		s.inlineTitleErr = ""
		s.inlineTitleEditing = false
		s.inlineTitleInputRect = ui.Rect{}
		s.inlineTitleRect = ui.Rect{}
		s.inlineTitleHeight = 0
		s.inlineTitleScrolledPast = false
		s.inlineTitleFocusPending = false
		s.inlineTitleSelectAll = false
		s.inlineTitleFocusAtX = false
		s.inlineTitleFocusX = 0
		s.inlineTitlePendingPaste = ""
		s.inlineTitleSkipBlurOnce = false
		s.inlineTitleComposing = false
		s.inlineTitleWasFocused = false
		s.inlineTitleFocusEntered = false
		return
	}
	if !s.inlineTitleEditing {
		s.inlineTitleDraft = inlineTitleDisplayName(s.notePath)
		s.inlineTitleErr = ""
	}
}

// SetInlineTitleCallbacks installs live validation and commit handlers for the inline note title.
func (s *Session) SetInlineTitleCallbacks(cb InlineTitleCallbacks) {
	if s == nil {
		return
	}
	s.inlineTitleCallbacks = cb
}

// FocusInlineTitle scrolls to the top of the paper and moves keyboard focus into the inline title.
func (s *Session) FocusInlineTitle(selectAll bool) {
	if s == nil || !s.canShowInlineTitle() || s.readOnly {
		return
	}
	if !s.inlineTitleEditing {
		s.inlineTitleDraft = inlineTitleDisplayName(s.notePath)
		s.inlineTitleErr = ""
	}
	s.inlineTitleFocusPending = true
	s.inlineTitleSelectAll = selectAll
	s.inlineTitleFocusAtX = false
	s.inlineTitleFocusX = 0
	s.inlineTitleEditing = true
	s.inlineTitleSkipBlurOnce = false
	s.focusedBlock = -1
	s.focusPending = false
	s.focusPreventScroll = false
	s.multiSelFocusPending = false
	s.selSyncPending = false
	s.tableActiveBlock = 0
	s.navCarry = false
	s.closeTransientOverlays()
	s.bodyScroll.Y = 0
	if s.bodyScroll.Scrolling() {
		s.bodyScroll.ScrollTo(s.bodyScroll.X, 0, ui.Animation{})
	}
}

// FocusInlineTitleAtX moves keyboard focus into the last visual line of the inline title near winX.
func (s *Session) FocusInlineTitleAtX(winX float32) {
	if s == nil || !s.canShowInlineTitle() || s.readOnly {
		return
	}
	s.FocusInlineTitle(false)
	s.inlineTitleFocusAtX = true
	s.inlineTitleFocusX = winX
}

// CancelInlineTitleEdit reverts any uncommitted title draft, clears errors, and cancels pending title focus.
func (s *Session) CancelInlineTitleEdit() {
	if s == nil {
		return
	}
	s.inlineTitleDraft = inlineTitleDisplayName(s.notePath)
	s.inlineTitleErr = ""
	s.inlineTitleEditing = false
	s.inlineTitleFocusPending = false
	s.inlineTitleSelectAll = false
	s.inlineTitleFocusAtX = false
	s.inlineTitleFocusX = 0
	s.inlineTitlePendingPaste = ""
	s.inlineTitleSkipBlurOnce = false
	s.inlineTitleComposing = false
	s.inlineTitleHandle.CancelFocus()
}

// CommitInlineTitle commits the current inline title draft through InlineTitleCallbacks.Commit.
func (s *Session) CommitInlineTitle() error {
	return s.commitInlineTitleInternal(true)
}

// InlineTitleFocused reports whether the inline note title input currently holds keyboard focus.
func (s *Session) InlineTitleFocused(c *ui.Context) bool {
	if s == nil || c == nil {
		return false
	}
	return s.inlineTitleHandle.Focused(c)
}

// InlineTitleFocusEntered reports whether the inline note title freshly gained focus on the current frame.
func (s *Session) InlineTitleFocusEntered() bool {
	return s != nil && s.inlineTitleFocusEntered
}

// HasInlineTitleDraft reports whether the inline note title has an active uncommitted edit or error.
func (s *Session) HasInlineTitleDraft() bool {
	if s == nil || !s.canShowInlineTitle() || !s.inlineTitleEditing {
		return false
	}
	return s.inlineTitleComposing || s.inlineTitleErr != "" || s.inlineTitleDraft != inlineTitleDisplayName(s.notePath)
}

// InlineTitleScrolledPast reports whether the paper has scrolled past the top inline title.
func (s *Session) InlineTitleScrolledPast() bool {
	if s == nil {
		return false
	}
	return s.canShowInlineTitle() && s.inlineTitleScrolledPast
}

func (s *Session) commitInlineTitleInternal(allowEmpty bool) error {
	if s == nil {
		return nil
	}
	current := inlineTitleDisplayName(s.notePath)
	draft := sanitizeInlineTitle(s.inlineTitleDraft)
	trimmed := strings.TrimSpace(draft)
	if trimmed == "" {
		if !allowEmpty && current != "" {
			msg := theme.Tr("标题不能为空", "Title cannot be empty")
			s.inlineTitleErr = msg
			s.inlineTitleEditing = true
			return errors.New(msg)
		}
		s.inlineTitleDraft = current
		s.inlineTitleErr = ""
		s.inlineTitleEditing = false
		return nil
	}
	if trimmed == current {
		s.inlineTitleDraft = current
		s.inlineTitleErr = ""
		s.inlineTitleEditing = false
		return nil
	}
	if s.inlineTitleCallbacks.Commit == nil {
		s.inlineTitleDraft = current
		s.inlineTitleErr = ""
		s.inlineTitleEditing = false
		return nil
	}
	if err := s.inlineTitleCallbacks.Commit(s.notePath, trimmed); err != nil {
		s.inlineTitleErr = err.Error()
		s.inlineTitleEditing = true
		return err
	}
	s.inlineTitleErr = ""
	s.inlineTitleEditing = false
	s.inlineTitleDraft = inlineTitleDisplayName(s.notePath)
	return nil
}

func (s *Session) focusBodyFromTitle(useColumn bool, winX float32) {
	if s == nil {
		return
	}
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		s.inlineTitleHandle.CancelFocus()
		return
	}
	first := s.stepVisibleBlock(-1, 1)
	if first < 0 || first >= len(s.doc.Blocks) {
		first = 0
	}
	if useColumn && winX > 0 {
		pos := s.verticalEntry(first, 1, winX)
		s.placeCaret(pos, false)
		s.rememberColumn(winX)
		s.focusPreventScroll = true
		return
	}
	s.FocusBlock(first)
	s.selAnchor = Position{Block: first, Offset: 0}
	s.selHead = Position{Block: first, Offset: 0}
	s.focusPreventScroll = true
}

func (s *Session) updateInlineTitleScrolledPast() {
	if !s.canShowInlineTitle() {
		s.inlineTitleScrolledPast = false
		return
	}
	titleH := s.inlineTitleHeight
	if titleH <= 0 {
		titleH = s.scale(theme.LineDisplay) + theme.Space6 + s.scale(theme.Space20)
	}
	threshold := s.canvasTopPad() + titleH
	if theme.GlassShellEnabled() {
		threshold -= theme.GlassTopOverlayClear
	}
	const hysteresis float32 = 4
	next := s.inlineTitleScrolledPast
	if !next {
		if s.bodyScroll.Y >= threshold+hysteresis {
			next = true
		}
	} else {
		if s.bodyScroll.Y <= threshold-hysteresis {
			next = false
		}
	}
	if next != s.inlineTitleScrolledPast {
		s.inlineTitleScrolledPast = next
	}
}

func (s *Session) drawCollabTitleSelection(p *ui.Painter, r ui.Rect, pal theme.Palette) {
	var layout *ui.TextLayout
	now := time.Now()
	var titlePeers []CollabPeerOverlay
	for _, peer := range s.collabPeersSnapshot() {
		var start, end int
		if !strings.HasPrefix(peer.Target, "title:") || r.W <= 0 {
			continue
		}
		if _, err := fmt.Sscanf(peer.Target, "title:%d:%d", &start, &end); err != nil {
			continue
		}
		titlePeers = append(titlePeers, peer)
		if layout == nil {
			layout = ui.ShapeText(s.inlineTitleDraft, s.inlineTitleFont(), r.W)
			if layout == nil {
				return
			}
		}
		n := utf8.RuneCountInString(s.inlineTitleDraft)
		a := utf8RuneToUTF16(s.inlineTitleDraft, clampInt(start, 0, n))
		h := utf8RuneToUTF16(s.inlineTitleDraft, clampInt(end, 0, n))
		for _, band := range layout.SelectionRects(ui.TextInputRange{Start: min(a, h), End: max(a, h)}) {
			band.X += r.X
			band.Y += r.Y
			p.Fill(band, theme.CollabSelectionColor(peer.ColorHex, pal), theme.RadiusXS)
		}
		col := theme.CollabColor(peer.ColorHex, pal)
		editing := peer.IsActivelyEditing(now)
		caret := layout.Caret(h)
		cx := r.X + caret.X
		cy := r.Y + caret.Y
		if editing {
			pulse := collabPulseFactor(now)
			p.Fill(ui.Rect{X: cx - 2, Y: cy - 1, W: 6, H: caret.H + 2}, col.Alpha(0.16+0.14*pulse), theme.RadiusXS)
		}
		p.Fill(ui.Rect{X: cx, Y: cy, W: theme.Space2, H: caret.H}, col, theme.RadiusPill)
		p.Fill(ui.Rect{X: cx - 1.5, Y: cy - 1.5, W: 5, H: 5}, col, theme.RadiusPill)
		badgeY := cy - 20
		if badgeY < r.Y+2 {
			badgeY = min(cy+caret.H+2, r.Y+r.H-18)
		}
		paintCollabBadge(p, cx-2, badgeY, r, peer, "", pal, now, false)
	}
	if len(titlePeers) > 0 {
		// Subtle presence rail on the left of the inline title.
		paintCollabGutterRail(p, r, 0, 2, titlePeers, pal, now)
	}
}

func (s *Session) renderInlineTitle(c *ui.Context, readOnly bool) {
	if !s.canShowInlineTitle() {
		s.inlineTitleInputRect = ui.Rect{}
		s.inlineTitleRect = ui.Rect{}
		s.inlineTitleHeight = 0
		s.inlineTitleScrolledPast = false
		s.inlineTitleComposing = false
		s.inlineTitleWasFocused = false
		s.inlineTitleFocusEntered = false
		return
	}

	// The web guest displays the shared title but cannot rename the host's file.
	readOnly = readOnly || (s.blockViews.remote != nil && s.inlineTitleCallbacks.Commit == nil)
	s.updateInlineTitleScrolledPast()

	pal := theme.Ocean()
	wrap := ui.Column(c.Key("editor-inline-title-wrap")).
		FillWidth().
		MaxWidth(s.outerFlowWidth()).
		Padding(0, s.rightContentInset(), s.scale(theme.Space20), s.leftContentGutter())
	if wb := wrap.Bounds(); wb.H > 0 {
		s.inlineTitleRect = wb
		s.inlineTitleHeight = wb.H
	}
	wrap.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		s.inlineTitleRect = r
		s.inlineTitleHeight = r.H
	})

	wrap.Children(func() {
		in := ui.TextAreaBase(c.Key("editor-inline-title"), &s.inlineTitleDraft).
			Bind(&s.inlineTitleHandle).
			FillWidth().
			MinWidth(0).
			Lines(1, 6).
			Padding(0, 0, theme.Space6, 0).
			Label(theme.Tr("笔记标题", "Note title")).
			Placeholder(theme.Tr("输入标题…", "Note title…")).
			PlaceholderColor(pal.Placeholder).
			Font(resolvedEditorFont()).
			FontSize(s.scale(theme.FontDisplay)).
			FixedLineHeight(s.scale(theme.LineDisplay)).
			FontWeight(theme.WeightTitle).
			TextColor(pal.Text).
			CaretColor(pal.Accent).
			CaretWidth(2).
			FocusRing(false).
			ReadOnly(readOnly)
		appUi.AutoHideScrollbars(c, in)
		appUi.InputEditMenu(in)
		appUi.Probe(in, "editor-inline-title")

		if ib := in.Bounds(); ib.W > 0 {
			s.inlineTitleInputRect = ib
		}

		if !readOnly {
			if s.inlineTitlePendingPaste != "" {
				start, end := in.TextSelection()
				in.ReplaceText(start, end, s.inlineTitlePendingPaste)
				s.inlineTitlePendingPaste = ""
			}
			in.OnPaste(func(text string) bool {
				if !strings.ContainsAny(text, "\r\n\t") {
					return false
				}
				s.inlineTitlePendingPaste = sanitizeInlineTitle(text)
				return true
			})
			in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter {
					if k.Mods != 0 {
						return true
					}
					s.inlineTitleDraft = sanitizeInlineTitle(k.Text())
					if err := s.commitInlineTitleInternal(false); err == nil {
						if k.Text() != s.inlineTitleDraft {
							k.SetText(s.inlineTitleDraft)
						}
						s.inlineTitleSkipBlurOnce = true
						s.focusBodyFromTitle(false, 0)
					}
					return true
				}
				if k.Mods == 0 && k.Key == ui.KeyTab {
					s.inlineTitleDraft = sanitizeInlineTitle(k.Text())
					if err := s.commitInlineTitleInternal(true); err == nil {
						if k.Text() != s.inlineTitleDraft {
							k.SetText(s.inlineTitleDraft)
						}
						s.inlineTitleSkipBlurOnce = true
						s.focusBodyFromTitle(false, 0)
					}
					return true
				}
				if k.Mods == 0 && k.Key == ui.KeyDown {
					cur := sanitizeInlineTitle(k.Text())
					if s.inlineTitleSelStart == s.inlineTitleSelEnd {
						if onLast, caretX := s.inlineTitleOnLastVisualLine(cur, s.inlineTitleSelEnd); onLast {
							s.inlineTitleDraft = cur
							if err := s.commitInlineTitleInternal(true); err == nil {
								if k.Text() != s.inlineTitleDraft {
									k.SetText(s.inlineTitleDraft)
								}
								s.inlineTitleSkipBlurOnce = true
								s.focusBodyFromTitle(true, caretX)
							}
							return true
						}
					}
					return false
				}
				if k.Mods == 0 && k.Key == ui.KeyRight {
					cur := k.Text()
					if s.inlineTitleSelStart == s.inlineTitleSelEnd && s.inlineTitleSelEnd >= utf8.RuneCountInString(cur) {
						s.inlineTitleDraft = sanitizeInlineTitle(cur)
						if err := s.commitInlineTitleInternal(true); err == nil {
							if k.Text() != s.inlineTitleDraft {
								k.SetText(s.inlineTitleDraft)
							}
							s.inlineTitleSkipBlurOnce = true
							s.focusBodyFromTitle(false, 0)
						}
						return true
					}
					return false
				}
				if k.Mods == 0 && k.Key == ui.KeyEscape {
					s.CancelInlineTitleEdit()
					k.SetText(s.inlineTitleDraft)
					s.inlineTitleSkipBlurOnce = true
					s.focusBodyFromTitle(false, 0)
					return true
				}
				return false
			}))

			if s.inlineTitleFocusPending {
				if s.inlineTitleSelectAll {
					s.inlineTitleHandle.SelectAll(c)
				} else {
					s.inlineTitleHandle.Focus(c)
					off := utf8.RuneCountInString(s.inlineTitleDraft)
					if s.inlineTitleFocusAtX {
						off = s.inlineTitleCaretOffsetAtX(s.inlineTitleDraft, s.inlineTitleFocusX)
					}
					in.SetTextSelection(off, off)
				}
				s.inlineTitleFocusPending = false
				s.inlineTitleSelectAll = false
				s.inlineTitleFocusAtX = false
				s.inlineTitleFocusX = 0
			}

			composing := in.Composing()
			s.inlineTitleComposing = composing

			if in.Changed() && !composing {
				if cleaned := sanitizeInlineTitle(s.inlineTitleDraft); cleaned != s.inlineTitleDraft {
					s.inlineTitleDraft = cleaned
					c.Invalidate()
				}
				s.inlineTitleEditing = true
				s.inlineTitleSkipBlurOnce = false
				if s.inlineTitleCallbacks.Validate != nil && strings.TrimSpace(s.inlineTitleDraft) != "" {
					if err := s.inlineTitleCallbacks.Validate(s.notePath, s.inlineTitleDraft); err != nil {
						s.inlineTitleErr = err.Error()
					} else {
						s.inlineTitleErr = ""
					}
				} else {
					s.inlineTitleErr = ""
				}
			}

			if in.Submitted() {
				if err := s.commitInlineTitleInternal(false); err == nil {
					s.inlineTitleSkipBlurOnce = true
					s.focusBodyFromTitle(false, 0)
				}
				c.Invalidate()
			}

			if in.FocusLeft() {
				s.inlineTitleComposing = false
				if s.inlineTitleSkipBlurOnce {
					s.inlineTitleSkipBlurOnce = false
				} else if s.inlineTitleEditing {
					_ = s.commitInlineTitleInternal(true)
					c.Invalidate()
				}
			}
		} else {
			s.inlineTitleFocusPending = false
			s.inlineTitleSelectAll = false
			s.inlineTitleFocusAtX = false
			s.inlineTitleFocusX = 0
			s.inlineTitlePendingPaste = ""
			s.inlineTitleComposing = false
		}

		s.inlineTitleSelStart, s.inlineTitleSelEnd = in.TextSelection()
		focused := in.Focused()
		hovered := !readOnly && in.Hovered()
		s.inlineTitleFocusEntered = focused && !s.inlineTitleWasFocused
		s.inlineTitleWasFocused = focused
		if focused {
			s.frameTabChildFocused = true
		}
		hasErr := !readOnly && s.inlineTitleErr != ""
		in.DrawOver(func(p *ui.Painter, r ui.Rect) {
			s.inlineTitleInputRect = r
			s.drawCollabTitleSelection(p, r, pal)
			var lineCol ui.Color
			var lineH float32
			switch {
			case hasErr:
				lineCol = pal.Danger
				lineH = 1.5
			case focused:
				lineCol = pal.Accent.Alpha(0.45)
				lineH = 1
			case hovered:
				lineCol = pal.Hairline
				lineH = 1
			default:
				return
			}
			p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - lineH, W: r.W, H: lineH}, lineCol, 0)
		})

		if hasErr {
			ui.Row(c.Key("editor-inline-title-error")).
				FillWidth().
				Margin(theme.Space6, 0, 0, 0).
				Padding(theme.Space6, theme.Space10).
				Gap(theme.Space8).
				AlignItems(ui.Center).
				Background(pal.DangerSurface).
				Border(1, pal.Danger.Alpha(0.35)).
				Radius(theme.RadiusSM).
				Children(func() {
					ui.Text(c, s.inlineTitleErr).
						FontSize(theme.FontSmall).
						FixedLineHeight(theme.LineSmall).
						TextColor(pal.Danger).
						Grow(1).
						MinWidth(0)
					shrinkZero := float32(0)
					revertBtn := appUi.ActionButtonWithOptions(c, appUi.ActionButtonOptions{
						ID:          "editor-inline-title-revert",
						Label:       theme.Tr("恢复原名", "Revert"),
						Style:       appUi.ButtonGhost,
						Height:      theme.HeightMicro,
						PaddingX:    theme.Space8,
						Radius:      theme.RadiusXS,
						Shrink:      &shrinkZero,
						CompactText: true,
					}).KeepFocus()
					if revertBtn.Clicked() {
						s.CancelInlineTitleEdit()
						c.Invalidate()
					}
				})
		}
	})

	s.updateInlineTitleScrolledPast()
}
