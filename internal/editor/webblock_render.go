package editor

import (
	"fmt"
	"strings"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// The card is document content, so it is built like the rest of the editor:
// rows with explicit heights, hairlines instead of separators, and the accent
// reserved for the state the reader is interacting with.

func (s *Session) renderWebBlock(c *ui.Context, idx int, b *model.Block, spec WebSpec, isFocused, isHovered, readOnly bool) {
	pal := theme.Ocean()
	id := b.ID
	height := s.webBlockHeight(id, spec)
	width := s.webBlockWidth(id, spec)

	barH := s.scale(theme.HeightControl)
	railH := s.scale(webBlockRailHeight)
	radius := s.scale(theme.RadiusLG)
	totalH := barH + s.scale(1) + s.scale(height) + railH

	border := pal.Hairline
	if s.webResize[id] != nil {
		border = pal.Accent
	} else if isFocused || isHovered {
		// A quiet hover edge: the card is an object in the note, not a toolbar.
		border = pal.BtnBorder
	}

	// The wrapper leaves room for the right-hand resize strip, which has to
	// sit outside the card: a native page would otherwise swallow the drag.
	wrap := ui.Column(c.Key(fmt.Sprintf("web-wrap-%d", id))).FillWidth().Shrink(0).Height(totalH)
	wrap.Children(func() {
		card := ui.Column(c.Key(fmt.Sprintf("web-card-%d", id))).FillWidth().Height(totalH).
			Radius(radius).Clip().Border(1, border).Background(pal.Paper)
		if width > 0 {
			card.MaxWidth(width)
		}
		card.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if appUi.IsProbeEnabled() {
				appUi.RecordBounds(webBlockProbeID(id, "card"), r)
			}
			s.webCardRect[id] = r
			s.webWrapRect[id] = ui.Rect{X: r.X, Y: r.Y, W: s.editorContentWidth(), H: r.H}
		})
		if !readOnly {
			card.ContextMenu(func(m *ui.Menu) {
				s.webBlockContextMenu(c, m, idx, id, spec)
			})
		}
		card.Children(func() {
			s.renderWebBar(c, idx, b, spec, barH, readOnly)
			ui.Box(c).FillWidth().Height(s.scale(1)).Shrink(0).Background(pal.Hairline)
			body := ui.Box(c.Key(fmt.Sprintf("web-body-%d", id))).FillWidth().Height(s.scale(height)).Shrink(0).Background(pal.Paper)
			body.Children(func() {
				s.renderWebBody(c, idx, b, spec, height, readOnly)
			})
			s.renderWebRail(c, id, spec, railH)
		})

		// One edge is enough: the page below is native, so the pointer can
		// only reliably find the frame on the side that is not covered.
		cardW := s.webCardRect[id].W
		if cardW <= 0 {
			cardW = s.editorContentWidth()
		}
		s.renderWebResizeEdge(c, id, spec, width, "right", totalH, cardW)
	})
}

// webBarHeading picks what the card says on the left. A reader-given name wins
// over the page's own title; without one the page title is the best label until
// the address can fill in.
func webBarHeading(spec WebSpec, status WebStatus, raw string) (string, string) {
	title, detail := WebBlockHeading(spec, raw)
	if strings.TrimSpace(spec.Name) == "" && status.Kind == WebStatusReady {
		if pageTitle := strings.TrimSpace(status.Title); pageTitle != "" {
			title = pageTitle
		}
	}
	if title == "" {
		title = theme.Tr("网页块", "Web page")
	}
	return title, detail
}

// renderWebBar is the card's single row: what page this is on the left, what
// can be done with it on the right. It is deliberately not a browser bar — no
// address field, no tabs, no forward button (HIG "Web views").
func (s *Session) renderWebBar(c *ui.Context, idx int, b *model.Block, spec WebSpec, barH float32, readOnly bool) {
	pal := theme.Ocean()
	id := b.ID
	raw := spec.URL
	if loc := s.webLocation(id); loc != "" {
		raw = loc
	}
	title, detail := webBarHeading(spec, s.WebStatusFor(id), raw)
	if detail == "" {
		host, rest := webHostPath(raw)
		detail = host
		if strings.TrimSpace(title) == host {
			detail = rest
		}
	}
	line := s.scale(theme.LineSmall)

	bar := ui.Row(c.Key(fmt.Sprintf("web-bar-%d", id))).FillWidth().Height(barH).Shrink(0).
		PaddingX(s.scale(theme.Space10)).AlignItems(ui.Center).Gap(s.scale(theme.Space8)).
		Background(pal.Sidebar)
	appUi.Probe(bar, webBlockProbeID(id, "bar"))
	bar.Children(func() {
		chip := s.scale(16)
		fav := ui.Box(c.Key(fmt.Sprintf("web-fav-%d", id))).Size(chip, chip).Shrink(0).Center().Clip().
			Radius(s.scale(theme.RadiusXS))
		appUi.Probe(fav, webBlockProbeID(id, "favicon"))
		fav.Children(func() {
			if icon := s.webIconFor(id); icon != nil {
				ui.Image(c, icon).Size(chip, chip)
				return
			}
			icons.Draw(c, icons.Globe, s.scale(14), pal.DuoIconColors(pal.TextSecondary))
		})

		// Text rows keep a fixed height: text in a plain flex row stretches
		// in this engine and would move the icons off the bar.
		titleH := line
		if s.webRename[id] {
			// The field is taller than a text line; give the slot its height so
			// it centers on the bar instead of hanging out of a clipped row.
			titleH = s.scale(24) // 20pt well + 1pt border + 2pt breathing room
		}
		textBox := ui.Column(c.Key(fmt.Sprintf("web-title-%d", id))).Grow(1).Shrink(1).Height(titleH)
		appUi.Probe(textBox, webBlockProbeID(id, "title"))
		textBox.ContextMenu(func(m *ui.Menu) {
			if m.Item(theme.Tr("重命名", "Rename")).Chosen() {
				s.BeginWebRename(id)
			}
		})
		if textBox.DoubleClicked() {
			s.BeginWebRename(id)
		}
		textBox.Children(func() {
			if s.webRename[id] {
				// Keep the rename field as quiet as the sidebar's search field:
				// a small rounded well with a leading glyph, not a boxed form.
				chrome := pal.ShellChrome()
				boxH := s.scale(20)
				border := chrome.FieldBorder
				if s.webRenameSeen[id] {
					border = chrome.FieldBorderHover
				}
				box := ui.Row(c.Key(fmt.Sprintf("web-rename-box-%d", id))).Height(boxH).
					Margin(s.scale(2), 0, s.scale(2), 0).
					FillWidth().MaxWidth(s.scale(340)).PaddingX(s.scale(7)).
					Gap(s.scale(5)).AlignItems(ui.Center).
					Radius(s.scale(theme.RadiusPill)).Background(chrome.FieldBG).
					Border(1, border)
				appUi.Probe(box, webBlockProbeID(id, "rename"))
				box.Children(func() {
					icons.Draw(c, icons.Pencil, s.scale(12), pal.DuoIconColors(pal.TextSecondary))
					in := ui.TextInputBase(c, &s.webRenameText).Height(boxH - s.scale(6)).
						FixedLineHeight(boxH - s.scale(6)).
						FontSize(s.scale(theme.FontSmall))
					in.FillWidth().MinWidth(0).Background(ui.Transparent)
					in.AutoFocus().Placeholder(theme.Tr("名称", "Name"))
					if in.Focused() {
						s.webRenameSeen[id] = true
					} else if s.webRenameSeen[id] {
						s.CommitWebRename(id)
					}
					if in.Submitted() {
						s.CommitWebRename(id)
					}
				})
				return
			}
			row := ui.Row(c).FillWidth().Height(line).AlignItems(ui.Center).Gap(s.scale(theme.Space6))
			row.Children(func() {
				ui.Text(c, title).FontSize(s.scale(theme.FontSmall)).LineHeight(line).
					FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().
					MinWidth(0).Shrink(1).Ellipsis("…")
				if detail != "" {
					ui.Text(c, detail).FontSize(s.scale(theme.FontSmall)).LineHeight(line).
						TextColor(pal.TextSecondary).SingleLine().
						MinWidth(0).Shrink(1).Ellipsis("…")
				}
			})
		})

		s.renderWebBarActions(c, id, spec, readOnly)
	})
}

func (s *Session) renderWebBarActions(c *ui.Context, id model.BlockID, spec WebSpec, readOnly bool) {
	status := s.WebStatusFor(id)
	loading := status.Kind == WebStatusLoading
	policy, _ := WebURLPolicyOf(spec.URL)
	approved := policy != WebURLAskLocal || s.webBlockApproved(id, spec.URL)
	usable := policy == WebURLAllow || (policy == WebURLAskLocal && approved)

	back := appUi.IconButton(c, icons.ArrowLeft, appUi.IconButtonOptions{
		ID:       fmt.Sprintf("web-back-%d", id),
		Label:    theme.Tr("后退", "Back"),
		Tooltip:  theme.Tr("后退", "Back"),
		Size:     s.scale(theme.HeightMicro),
		IconSize: s.scale(theme.IconChrome),
		Disabled: readOnly || !status.CanBack,
	})
	appUi.Probe(back, webBlockProbeID(id, "back"))
	if back.Clicked() && !readOnly && status.CanBack && s.OnWebAction != nil {
		s.OnWebAction(id, WebActionBack)
	}

	label := theme.Tr("重新载入", "Reload page")
	if loading {
		label = theme.Tr("停止加载", "Stop loading")
	}
	reload := appUi.IconButton(c, icons.Refresh, appUi.IconButtonOptions{
		ID:       fmt.Sprintf("web-reload-%d", id),
		Label:    label,
		Tooltip:  label,
		Size:     s.scale(theme.HeightMicro),
		IconSize: s.scale(theme.IconChrome),
		Loading:  loading,
		Disabled: readOnly || !usable,
	})
	appUi.Probe(reload, webBlockProbeID(id, "reload"))
	if reload.Clicked() && !readOnly && usable && s.OnWebAction != nil {
		if loading {
			s.OnWebAction(id, WebActionStop)
		} else {
			s.OnWebAction(id, WebActionReload)
		}
	}

	external := appUi.IconButton(c, icons.LinkOpen, appUi.IconButtonOptions{
		ID:       fmt.Sprintf("web-external-%d", id),
		Label:    theme.Tr("在浏览器中打开", "Open in browser"),
		Tooltip:  theme.Tr("在浏览器中打开", "Open in browser"),
		Size:     s.scale(theme.HeightMicro),
		IconSize: s.scale(theme.IconChrome),
		Disabled: readOnly || policy != WebURLAllow,
	})
	appUi.Probe(external, webBlockProbeID(id, "external"))
	if external.Clicked() && !readOnly && s.OnWebAction != nil {
		s.OnWebAction(id, WebActionExternal)
	}

	expand := appUi.IconButton(c, icons.WindowMax, appUi.IconButtonOptions{
		ID:       fmt.Sprintf("web-expand-%d", id),
		Label:    theme.Tr("放大显示", "Expand to a window"),
		Tooltip:  theme.Tr("放大显示", "Expand to a window"),
		Size:     s.scale(theme.HeightMicro),
		IconSize: s.scale(theme.IconChrome),
		Disabled: readOnly || policy == WebURLBlocked ||
			(policy == WebURLAskLocal && !s.webBlockApproved(id, spec.URL)),
	})
	appUi.Probe(expand, webBlockProbeID(id, "expand"))
	if expand.Clicked() && !readOnly && s.OnWebExpand != nil {
		s.OnWebExpand(id)
	}
}

// renderWebBody picks the one state the card is in. The order matters: a
// blocked address explains itself before anything is requested, a local file
// asks first, and a page that failed says why instead of spinning forever.
func (s *Session) renderWebBody(c *ui.Context, idx int, b *model.Block, spec WebSpec, height float32, readOnly bool) {
	id := b.ID
	policy, localPath := WebURLPolicyOf(spec.URL)
	switch {
	case policy == WebURLBlocked:
		if strings.TrimSpace(spec.URL) == "" {
			s.renderWebEmpty(c, idx, id, spec,
				theme.Tr("还没有网页地址", "No web address yet"),
				theme.Tr("添加一个地址，网页会显示在这里。", "Add an address to show a page here."),
				theme.Tr("填写地址", "Add an address"), readOnly)
			return
		}
		s.renderWebEmpty(c, idx, id, spec, theme.Tr("这个地址无法显示", "This address can’t be shown"),
			WebURLIssue(spec.URL), theme.Tr("更换地址", "Change address"), readOnly)
		return
	case policy == WebURLAskLocal && !s.webBlockApproved(id, spec.URL) && !s.webGateDismissed[id]:
		s.renderWebGate(c, id, spec, localPath, height, readOnly)
		return
	}

	status := s.WebStatusFor(id)
	if status.Kind == WebStatusFailed {
		s.renderWebFailed(c, id, idx, spec, status.Err, readOnly)
		return
	}
	if s.WebViewsCovered != nil && s.WebViewsCovered() {
		// A dialog is up over the document. The native page paints above
		// the app's own layer, so unmount it while something covers it:
		// the view stays alive and reappears when the dialog closes.
		ui.Box(c.Key(fmt.Sprintf("web-cover-%d", id))).Fill().Background(theme.Ocean().Paper)
		return
	}
	if !s.webBlockNearViewport(id) {
		// Far off screen: keep whatever page already exists, but do not ask
		// for a new one. A long note with several blocks stays responsive and
		// only spends a web process on the pages the reader can see.
		ui.Box(c.Key(fmt.Sprintf("web-park-%d", id))).Fill().Background(theme.Ocean().Paper)
		return
	}
	wv := s.webViewFor(b, spec)
	if wv == nil {
		if status.Kind == WebStatusLoading {
			s.renderWebLoading(c, id)
			return
		}
		s.renderWebIdle(c, id, readOnly)
		return
	}
	ui.WebView(c.Key(fmt.Sprintf("web-view-%d", id)), wv).Fill()
}

// renderWebEmpty is both the new-block state and the blocked-address state.
// It offers a way forward instead of dead-ending in source code.
func (s *Session) renderWebEmpty(c *ui.Context, idx int, id model.BlockID, spec WebSpec, title, detail, action string, readOnly bool) {
	pal := theme.Ocean()
	col := ui.Column(c.Key(fmt.Sprintf("web-empty-%d", id))).Fill().Center().Gap(s.scale(theme.Space8))
	appUi.Probe(col, webBlockProbeID(id, "notice"))
	col.Children(func() {
		iconBox := ui.Box(c.Key(fmt.Sprintf("web-empty-icon-%d", id))).Size(s.scale(22), s.scale(22)).Shrink(0).Center()
		iconBox.Children(func() {
			icons.Draw(c, icons.Globe, s.scale(20), pal.DuoIconColors(pal.TextSecondary))
		})
		lineTitle := s.scale(theme.LineBody)
		row := ui.Row(c).Height(lineTitle).Shrink(0).Center()
		row.Children(func() {
			ui.Text(c, title).FontSize(s.scale(theme.FontBody)).LineHeight(lineTitle).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
		})
		if detail != "" {
			s.renderWebStateText(c, detail, s.scale(theme.FontSmall), s.scale(theme.LineSmall), pal.TextSecondary, s.scale(420))
		}
		if readOnly || s.OnWebBlockEditor == nil {
			return
		}
		row = ui.Row(c).Height(s.scale(theme.HeightControl)).Shrink(0).Center()
		row.Children(func() {
			btn := appUi.ActionButton(c, fmt.Sprintf("web-empty-edit-%d", id),
				action, nil, appUi.ButtonSecondary, false)
			appUi.Probe(btn, webBlockProbeID(id, "edit"))
			if btn.Clicked() {
				s.OnWebBlockEditor(idx, spec)
			}
		})
	})
}

// renderWebIdle is the state before a page has been requested, with an
// explicit button: loading a page from the network is the reader's choice,
// not a side effect of opening a note.
func (s *Session) renderWebIdle(c *ui.Context, id model.BlockID, readOnly bool) {
	pal := theme.Ocean()
	col := ui.Column(c.Key(fmt.Sprintf("web-idle-%d", id))).Fill().Center().Gap(s.scale(theme.Space8))
	col.Children(func() {
		s.renderWebStateText(c, theme.Tr("网页和笔记互不相通，关闭笔记时清除。",
			"The page stays separate from the note."),
			s.scale(theme.FontSmall), s.scale(theme.LineSmall), pal.TextSecondary, s.scale(420))
		row := ui.Row(c).Height(s.scale(theme.HeightControl)).Shrink(0).Center()
		row.Children(func() {
			btn := appUi.ActionButton(c, fmt.Sprintf("web-load-%d", id),
				theme.Tr("载入网页", "Load page"), nil, appUi.ButtonSecondary, readOnly)
			if btn.Clicked() && !readOnly {
				s.LoadWebBlock(id)
			}
		})
	})
}

// renderWebLoading covers the moment between asking for a view and the page
// painting its first frame.
func (s *Session) renderWebLoading(c *ui.Context, id model.BlockID) {
	pal := theme.Ocean()
	col := ui.Column(c.Key(fmt.Sprintf("web-loading-%d", id))).Fill().Center()
	col.Children(func() {
		ui.Spinner(c).FontSize(s.scale(theme.IconChrome)).TextColor(pal.Accent).
			Label(theme.Tr("正在载入网页", "Loading page"))
	})
}

// renderWebFailed is the inline error state: what failed, what can be done,
// and a way out to the browser. Never a modal — a note can hold many blocks.
func (s *Session) renderWebFailed(c *ui.Context, id model.BlockID, idx int, spec WebSpec, message string, readOnly bool) {
	pal := theme.Ocean()
	if message == "" {
		message = theme.Tr("网页没有载入。", "The page did not load.")
	}
	policy, _ := WebURLPolicyOf(spec.URL)
	col := ui.Column(c.Key(fmt.Sprintf("web-failed-%d", id))).Fill().Center().Gap(s.scale(theme.Space8))
	col.Children(func() {
		iconBox := ui.Box(c.Key(fmt.Sprintf("web-failed-icon-%d", id))).Size(s.scale(22), s.scale(22)).Shrink(0).Center()
		iconBox.Children(func() {
			icons.Draw(c, icons.LinkOff, s.scale(20), pal.DuoIconColors(pal.TextSecondary))
		})
		lineTitle := s.scale(theme.LineBody)
		row := ui.Row(c).Height(lineTitle).Shrink(0).Center()
		row.Children(func() {
			ui.Text(c, theme.Tr("这个网页载入失败", "This page didn’t load")).
				FontSize(s.scale(theme.FontBody)).LineHeight(lineTitle).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
		})
		s.renderWebStateText(c, message, s.scale(theme.FontSmall), s.scale(theme.LineSmall), pal.TextSecondary, s.scale(430))
		row = ui.Row(c).Height(s.scale(theme.HeightControl)).Shrink(0).Center().Gap(s.scale(theme.Space8))
		row.Children(func() {
			retry := appUi.ActionButton(c, fmt.Sprintf("web-retry-%d", id),
				theme.Tr("重试", "Try Again"), nil, appUi.ButtonPrimary, readOnly)
			appUi.Probe(retry, webBlockProbeID(id, "retry"))
			if retry.Clicked() && !readOnly {
				s.RetryWebBlock(id)
				c.Invalidate()
			}
			if policy == WebURLAllow {
				open := appUi.ActionButton(c, fmt.Sprintf("web-failed-open-%d", id),
					theme.Tr("在浏览器中打开", "Open in Browser"), nil, appUi.ButtonGhost, readOnly)
				if open.Clicked() && !readOnly && s.OnWebAction != nil {
					s.OnWebAction(id, WebActionExternal)
				}
			}
			edit := appUi.ActionButton(c, fmt.Sprintf("web-failed-edit-%d", id),
				theme.Tr("编辑地址", "Edit Address"), nil, appUi.ButtonGhost,
				readOnly || s.OnWebBlockEditor == nil)
			if edit.Clicked() && !readOnly && s.OnWebBlockEditor != nil {
				s.OnWebBlockEditor(idx, spec)
			}
		})
	})
}

// renderWebGate is the one confirmation a local page has to pass. Nothing has
// been requested when it is showing: the page path is on screen, and both
// answers are equally reachable.
func (s *Session) renderWebGate(c *ui.Context, id model.BlockID, spec WebSpec, path string, height float32, readOnly bool) {
	pal := theme.Ocean()
	pad := s.scale(theme.Space24)
	lineBody := s.scale(theme.LineBody)
	lineMeta := s.scale(theme.LineMeta)
	contentW := s.webCardRect[id].W
	if contentW <= 0 {
		contentW = s.editorContentWidth()
	}
	innerW := max(contentW-pad*2, 200)

	col := ui.Column(c.Key(fmt.Sprintf("web-gate-%d", id))).FillWidth().Height(s.scale(height)).
		Padding(pad).Gap(s.scale(theme.Space8))
	col.Children(func() {
		head := ui.Row(c).FillWidth().Height(lineBody).Shrink(0).Gap(s.scale(theme.Space8)).AlignItems(ui.Center)
		head.Children(func() {
			iconBox := ui.Box(c.Key(fmt.Sprintf("web-gate-icon-%d", id))).Size(s.scale(20), s.scale(20)).Shrink(0).Center()
			appUi.Probe(iconBox, webBlockProbeID(id, "gate-icon"))
			iconBox.Children(func() {
				icons.Draw(c, icons.FileLock, s.scale(18), pal.DuoIconColors(pal.TextSecondary))
			})
			ui.Text(c, theme.Tr("这是一个本地网页文件", "This is a local web page")).
				FontSize(s.scale(theme.FontBody)).LineHeight(lineBody).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().
				MaxWidth(innerW - s.scale(28))
		})
		pathRow := ui.Row(c).FillWidth().Height(lineMeta).Shrink(0)
		pathRow.Children(func() {
			ui.Text(c, path).FontSize(s.scale(theme.FontSmall)).LineHeight(lineMeta).
				TextColor(pal.TextSecondary).SingleLine().Ellipsis("…").MaxWidth(innerW)
		})
		s.renderWebGateHint(c, innerW)
		row := ui.Row(c).Height(s.scale(theme.HeightControl)).Shrink(0).Gap(s.scale(theme.Space8)).AlignItems(ui.Center)
		row.Children(func() {
			open := appUi.ActionButton(c, fmt.Sprintf("web-gate-open-%d", id),
				theme.Tr("仍然打开", "Open Anyway"), nil, appUi.ButtonSecondary, readOnly)
			appUi.Probe(open, webBlockProbeID(id, "gate-open"))
			if open.Clicked() && !readOnly {
				s.ApproveWebBlock(id, spec.URL)
				c.Invalidate()
			}
			leave := appUi.ActionButton(c, fmt.Sprintf("web-gate-back-%d", id),
				theme.Tr("暂不打开", "Not Now"), nil, appUi.ButtonPrimary, readOnly)
			appUi.Probe(leave, webBlockProbeID(id, "gate-back"))
			if leave.Clicked() && !readOnly {
				s.webGateDismissed[id] = true
				c.Invalidate()
			}
		})
	})
}

// renderWebStateText draws one line per row: the layout engine gives bare
// multi-line text the whole remaining height, which would scatter its lines
// across the card. Each row is a fixed-height, single line instead.
func (s *Session) renderWebStateText(c *ui.Context, text string, size, line float32, color ui.Color, width float32) {
	for _, part := range strings.Split(text, "\n") {
		row := ui.Row(c).FillWidth().Height(line).Shrink(0).Center()
		row.Children(func() {
			ui.Text(c, part).FontSize(size).LineHeight(line).
				TextColor(color).Center().MaxWidth(width).SingleLine().Ellipsis("…")
		})
	}
}

// renderWebGateHint is the local-file explanation, split into two rows so it
// stays readable at any card width.
func (s *Session) renderWebGateHint(c *ui.Context, width float32) {
	pal := theme.Ocean()
	line := s.scale(theme.LineSmall)
	lines := []string{
		theme.Tr("本地网页可以运行脚本，读到同目录里的其它文件。",
			"A local page can run script and read files beside it."),
		theme.Tr("确定是你自己的文件，再打开。", "Open it only if you trust the file."),
	}
	for _, part := range lines {
		row := ui.Row(c).FillWidth().Height(line).Shrink(0)
		row.Children(func() {
			ui.Text(c, part).FontSize(s.scale(theme.FontSmall)).LineHeight(line).
				TextColor(pal.TextSecondary).MaxWidth(width).SingleLine().Ellipsis("…")
		})
	}
}

// renderWebRail is the strip along the card's bottom edge. It is the one part
// of the frame the pointer can always reach, so the height lives there.
func (s *Session) renderWebRail(c *ui.Context, id model.BlockID, spec WebSpec, railH float32) {
	pal := theme.Ocean()
	rail := ui.Row(c.Key(fmt.Sprintf("web-rail-%d", id))).FillWidth().Height(railH).Shrink(0).Center()
	rail.Cursor(ui.CursorResizeNS)
	hot := rail.Hovered() || s.webResize[id] != nil
	s.dragWebEdge(rail, id, "bottom", spec, 0)
	rail.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if appUi.IsProbeEnabled() {
			appUi.RecordBounds(webBlockProbeID(id, "rail"), r)
		}
		gripW := min(r.W*0.12, s.scale(40))
		gripH := max(s.scale(3), 3)
		col := pal.BtnBorder
		if hot {
			col = pal.TextSecondary
		}
		p.Fill(ui.Rect{X: r.X + (r.W-gripW)/2, Y: r.Y + (railH-gripH)/2, W: gripW, H: gripH}, col, gripH/2)
	})
}

// renderWebResizeEdge is the right-hand strip that changes the card's width.
func (s *Session) renderWebResizeEdge(c *ui.Context, id model.BlockID, spec WebSpec, width float32, edge string, cardH, cardW float32) {
	el := ui.Box(c.Key(fmt.Sprintf("web-edge-%s-%d", edge, id))).Absolute()
	thickness := s.scale(webBlockEdgeWidth)
	el.Top(0).Left(cardW).Width(thickness).Height(cardH).Cursor(ui.CursorResizeEW)
	s.dragWebEdge(el, id, edge, spec, width)
}

// dragWebEdge turns the pointer's movement on one edge into the card's size
// and writes the result back into the fence on release.
func (s *Session) dragWebEdge(el ui.Element, id model.BlockID, edge string, spec WebSpec, width float32) {
	dx, dy, held := el.Dragged()
	st := s.webResize[id]
	if held {
		if st == nil {
			if width <= 0 {
				width = s.webCardRect[id].W
			}
			if width <= 0 {
				width = s.webBlockWidth(id, spec)
			}
			if width <= 0 {
				width = s.editorContentWidth()
			}
			st = &webResizeState{edge: edge, h: s.webBlockHeight(id, spec), w: width, column: s.webWrapRect[id].W}
			s.webResize[id] = st
		}
		switch edge {
		case "bottom":
			st.h = clampWebHeight(st.h + dy)
			s.webHeights[id] = st.h
		case "right":
			st.w = clampWebWidth(st.w+dx, st.column)
			s.webWidths[id] = st.w
		}
		return
	}
	if st == nil || st.edge != edge {
		return
	}
	delete(s.webResize, id)
	if edge == "bottom" {
		delete(s.webHeights, id)
		s.SetWebBlockHeight(id, st.h)
		return
	}
	delete(s.webWidths, id)
	s.SetWebBlockWidth(id, st.w, st.column)
}

// editorContentWidth is the width of the note's text column.
func (s *Session) editorContentWidth() float32 {
	if w := s.scale(theme.EditorStandardWidth); w > 0 {
		return w
	}
	return s.scale(672)
}

// webBlockWidth reports the card's own width this frame; zero follows the
// note column.
func (s *Session) webBlockWidth(id model.BlockID, spec WebSpec) float32 {
	w := spec.Width
	if queued, ok := s.webWidths[id]; ok && queued > 0 {
		w = queued
	}
	if w <= 0 {
		return 0
	}
	return clampWebWidth(w, s.webWrapRect[id].W)
}

func clampWebWidth(w, column float32) float32 {
	if column > 0 {
		return min(max(w, webBlockMinWidth), column)
	}
	return min(max(w, webBlockMinWidth), webBlockMaxWidth)
}

// webBlockContextMenu gathers the card's commands in one place. Every item is
// also reachable some other way — the bar's buttons, the dialog, or the note's
// own menu — which is what HIG asks of a context menu.
func (s *Session) webBlockContextMenu(c *ui.Context, m *ui.Menu, idx int, id model.BlockID, spec WebSpec) {
	status := s.WebStatusFor(id)
	policy, _ := WebURLPolicyOf(spec.URL)
	live := policy == WebURLAllow || (policy == WebURLAskLocal && s.webBlockApproved(id, spec.URL))
	if m.Item(theme.Tr("放大显示", "Expand to a Window")).Disabled(s.OnWebExpand == nil || !live).Chosen() &&
		s.OnWebExpand != nil && live {
		s.OnWebExpand(id)
	}
	m.Separator()
	if m.Item(theme.Tr("重新载入", "Reload Page")).Disabled(!live).Chosen() && s.OnWebAction != nil {
		s.OnWebAction(id, WebActionReload)
	}
	if m.Item(theme.Tr("在浏览器中打开", "Open in Browser")).Disabled(policy != WebURLAllow).Chosen() && s.OnWebAction != nil {
		s.OnWebAction(id, WebActionExternal)
	}
	if m.Item(theme.Tr("拷贝网页地址", "Copy Page Address")).Chosen() {
		address := s.webLocation(id)
		if address == "" {
			address = spec.URL
		}
		c.Services().WriteClipboard(address)
	}
	if status.Kind == WebStatusFailed && m.Item(theme.Tr("重试", "Try Again")).Chosen() {
		s.RetryWebBlock(id)
	}
	m.Separator()
	if m.Item(theme.Tr("编辑地址", "Edit Address")).Disabled(s.OnWebBlockEditor == nil).Chosen() && s.OnWebBlockEditor != nil {
		s.OnWebBlockEditor(idx, spec)
	}
	if m.Item(theme.Tr("编辑源码", "Edit Source")).Chosen() {
		s.SetWebEditing(id)
	}
	m.Separator()
	if m.Item(theme.Tr("删除网页块", "Remove Web Block")).Danger().Chosen() {
		s.deleteBlock(idx)
	}
}

// Copy used by the blocked and empty states; kept here so the model file has
// no dependency on the theme package.
func themeNoURL() string {
	return theme.Tr("还没有填写地址。", "No address yet.")
}

func themeInvalidURL() string {
	return theme.Tr("这个地址不完整，检查一下拼写。", "That address isn’t complete — check the spelling.")
}

func themeCredentialURL() string {
	return theme.Tr("地址里带着用户名或密码，网页块不会打开这类链接。",
		"Addresses with a username or password aren’t opened here.")
}

func themeUnsupportedURL(scheme string) string {
	if scheme == "" {
		return themeInvalidURL()
	}
	return fmt.Sprintf(theme.Tr("网页块只打开 http、https 和本地网页文件。\n不打开 %s 这类链接。",
		"Web blocks open http, https, and local pages.\nThey do not open %s links."), scheme)
}

func themeLocalFileLabel() string {
	return theme.Tr("本地文件", "Local file")
}

var _ = strings.TrimSpace
