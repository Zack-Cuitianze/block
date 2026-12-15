package ai

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"block/internal/files"
	"block/internal/fuzzy"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

// PanelRenderOptions customizes how RenderPanelWithOptions draws the AI panel
// when hosted inside a floating glass overlay (e.g. over fullscreen MindMap).
type PanelRenderOptions struct {
	FloatingGlass bool   // render translucent glass chrome even when the outer shell is solid
	OnClose       func() // replace the AI-fullscreen button with a close button
	CloseShortcut string // optional tooltip shortcut for the close button
}

func (c *Controller) panelGlassStyle() bool {
	return theme.GlassShellEnabled() || c.glassOverlayMode
}

// RenderPanel renders the complete AI assistant side/fullscreen panel.
func (c *Controller) RenderPanel(cUI *ui.Context) {
	c.RenderPanelWithOptions(cUI, PanelRenderOptions{})
}

// RenderPanelWithOptions renders the AI assistant panel with optional floating-glass
// overlay styling and close callback.
func (c *Controller) RenderPanelWithOptions(cUI *ui.Context, opts PanelRenderOptions) {
	prevGlassOverlay := c.glassOverlayMode
	c.glassOverlayMode = opts.FloatingGlass
	defer func() { c.glassOverlayMode = prevGlassOverlay }()
	c.mu.Lock()
	if !c.providerCfg.Enabled {
		c.mu.Unlock()
		return
	}
	c.services = cUI.Services()
	shouldProbe := !c.panelProbedOnce && !c.mockResponder
	c.mu.Unlock()
	if shouldProbe {
		c.PrewarmModelsAsync()
	}

	c.refreshPickerIfNeeded()
	c.flushPendingClipboard(cUI.Services())

	// Also covers launch, notebook switches and a panel left open across the limit.
	c.mu.Lock()
	c.rotateIdleConversationLocked()
	c.mu.Unlock()

	pal := theme.Ocean()
	c.mu.RLock()
	fullscreen := c.open && c.fullscreen
	panelW := c.panelWidth
	if panelW <= 0 {
		panelW = defaultPanelWidth
	}
	if !fullscreen && c.renderWidth > 0 {
		panelW = c.renderWidth
	}
	provCfg := c.providerCfg
	selectedBackend := c.selectedBackendLocked()
	builtinConfigured := c.isBackendConfiguredLocked(model.BackendBuiltin)
	conv := c.findConvLocked(c.currentID)
	hasMessages := conv != nil && len(conv.Messages) > 0
	streaming := c.isConvStreamingLocked(c.currentID)
	c.mu.RUnlock()

	blocked := !provCfg.Enabled || (selectedBackend == model.BackendBuiltin && !builtinConfigured)
	_, winH := cUI.Size()
	centered := fullscreen && !hasMessages && !streaming && !blocked && winH >= 680
	c.mu.Lock()
	c.emptyCentered = centered
	c.mu.Unlock()

	glassShell := c.panelGlassStyle()
	panel := ui.Column(cUI.Key("ai-chat-panel")).FillHeight().TextColor(pal.Text)
	if !glassShell {
		panel.Background(pal.Paper)
	}
	if fullscreen {
		panel.FillWidth().Grow(1)
	} else {
		panel.Width(panelW).Shrink(0)
	}
	if b := panel.Bounds(); b.W > 0 {
		c.mu.Lock()
		c.panelBox = b
		c.mu.Unlock()
	}
	bui.Probe(panel, "ai-chat-panel")
	chrome := ensureStreamChrome(panel)

	c.mu.RLock()
	_, pickerOpen := activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	anyOverlayOpen := c.historyOpen || c.deckOpen || c.lightboxOpen
	c.mu.RUnlock()
	if !anyOverlayOpen && pickerOpen && panel.Shortcut(0, ui.KeyEscape) {
		c.mu.Lock()
		c.pickerDismissed = true
		c.mu.Unlock()
	}

	floatingComposer := glassShell && !theme.GlassUsesOpaqueSurface(cUI.Preferences()) && !centered
	panel.Children(func() {
		c.renderPanelHeader(cUI, pal, fullscreen, blocked, panelW, opts)

		if blocked {
			c.renderBlockedCover(cUI, pal, fullscreen, provCfg.Enabled)
			return
		}

		c.renderMessageStream(cUI, pal, fullscreen, chrome)
		if glassShell && !opts.FloatingGlass && !theme.GlassUsesOpaqueSurface(cUI.Preferences()) && c.messagesScroll.Y > theme.Space2 {
			bui.GlassTopScrollEdge(cUI, "ai-header-scroll-edge", pal.Glass(false).SlabBG)
		}
		if floatingComposer {
			dock := ui.Column(cUI.Key("ai-composer-dock")).Absolute().Bottom(0).Left(0).Right(0).ZIndex(5).PassThrough()
			dock.Children(func() {
				c.renderPicker(cUI, pal, fullscreen, false)
				dockBase := ui.Column(cUI.Key("ai-composer-dock-base")).FillWidth().PassThrough()
				if h := dockBase.LayoutBounds().H; h > 0 {
					c.mu.Lock()
					changed := math.Abs(float64(h-c.composerDockH)) > 0.5
					c.composerDockH = h
					c.mu.Unlock()
					if changed {
						c.requestRedraw()
					}
				}
				dockBase.Children(func() {
					c.renderTurnError(cUI, pal, fullscreen)
					c.renderDeferredDraftBanner(cUI, pal, fullscreen)
					c.renderComposerArea(cUI, pal, fullscreen, panelW, centered)
				})
			})
		} else {
			c.mu.Lock()
			c.composerDockH = 0
			c.mu.Unlock()
			c.renderTurnError(cUI, pal, fullscreen)
			c.renderDeferredDraftBanner(cUI, pal, fullscreen)
			if !centered {
				c.renderPicker(cUI, pal, fullscreen, false)
			}
			c.renderComposerArea(cUI, pal, fullscreen, panelW, centered)
		}
		tail := ui.Column(cUI.Key("ai-composer-tail")).FillWidth().MinHeight(0)
		if centered {
			tail.Grow(1)
		} else {
			tail.Height(0)
		}
		tail.Children(func() {
			if centered {
				c.renderPicker(cUI, pal, fullscreen, true)
			}
		})
	})

	c.renderAttachmentLightbox(cUI)
}

func (c *Controller) renderPanelHeader(cUI *ui.Context, pal theme.Palette, fullscreen bool, blocked bool, panelW float32, opts PanelRenderOptions) {
	c.mu.RLock()
	pluginMode := c.isCurrentPluginModeLocked()
	title := theme.Tr("新会话", "New Chat")
	if conv := c.findConvLocked(c.currentID); conv != nil {
		title = displayConversationTitle(*conv)
	} else if pluginMode {
		title = theme.Tr("创建插件", "Create Plugin")
	}
	histOpen := c.historyOpen
	c.mu.RUnlock()

	glassShell := c.panelGlassStyle()
	header := bui.DockHeaderGlass(cUI, "ai-header", !blocked && !theme.GlassUsesOpaqueSurface(cUI.Preferences()), fullscreen, glassShell)

	var histAnchor ui.Element
	renderHeaderButtons := func() {
		btnSize := float32(0)
		btnRad := float32(0)
		if glassShell {
			btnSize = theme.GlassCapsuleBtnSize
			btnRad = theme.RadiusPill
		}
		if !blocked {
			newBtn := bui.IconButton(cUI, icons.AiPlus, bui.IconButtonOptions{
				ID:      "ai-new-chat",
				Label:   theme.Tr("新建会话", "New chat"),
				Tooltip: theme.Tr("新建会话", "New chat"),
				Size:    btnSize,
				Radius:  btnRad,
			})
			if newBtn.Clicked() {
				c.NewConversation()
			}
		}

		if !blocked {
			histBtn := bui.IconButton(cUI, icons.History, bui.IconButtonOptions{
				ID:      "ai-history-toggle",
				Label:   theme.Tr("历史会话", "Chat history"),
				Tooltip: theme.Tr("历史会话", "Chat history"),
				Active:  histOpen,
				Size:    btnSize,
				Radius:  btnRad,
			})
			histAnchor = histBtn
			if b := histBtn.Bounds(); b.W > 0 {
				c.mu.Lock()
				c.histTriggerBox = b
				c.mu.Unlock()
			}
			if histBtn.Clicked() {
				c.mu.Lock()
				c.historyOpen = !c.historyOpen
				if c.historyOpen {
					c.deckOpen = false
					c.pickerDismissed = true
				}
				c.mu.Unlock()
			}
		}

		if opts.OnClose != nil {
			closeTip := theme.Tr("关闭面板", "Close panel")
			closeBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
				ID:       "ai-overlay-close",
				Label:    closeTip,
				Tooltip:  closeTip,
				Shortcut: bui.FormatShortcutDisplay(opts.CloseShortcut),
				Size:     btnSize,
				Radius:   btnRad,
			})
			if closeBtn.Clicked() {
				opts.OnClose()
			}
		} else {
			fsIcon := icons.WindowMax
			fsTip := theme.Tr("全屏", "Full screen")
			if fullscreen {
				fsIcon = icons.WindowRestore
				fsTip = theme.Tr("切回侧栏", "Switch to sidebar")
			}
			fsBtn := bui.IconButton(cUI, fsIcon, bui.IconButtonOptions{
				ID:      "ai-fullscreen-toggle",
				Label:   fsTip,
				Tooltip: fsTip,
				Active:  fullscreen,
				Size:    btnSize,
				Radius:  btnRad,
			})
			if fsBtn.Clicked() {
				c.ToggleFullscreen()
			}
		}
	}
	header.Children(func() {
		if pluginMode {
			icons.Draw(cUI.Key("ai-header-plugin-icon"), icons.Sparkles, theme.IconAction, pal.DuoIconColors(pal.Accent)).Shrink(0)
		}
		bui.DockTitle(cUI.Key("ai-header-title"), title, fullscreen)
		ui.Spacer(cUI.Key("ai-header-spacer"))

		if glassShell {
			capRow := bui.GlassCapsuleSurface(
				ui.Row(cUI.Key("ai-header-capsule")).Shrink(0).PaddingX(theme.Space4).Gap(theme.Space2).AlignItems(ui.Center),
			)
			capRow.Children(renderHeaderButtons)
		} else {
			renderHeaderButtons()
		}
	})

	if !blocked && histAnchor.Valid() {
		c.renderHistoryPopover(cUI, pal, histAnchor, fullscreen, panelW)
	}
}

func (c *Controller) renderHistoryPopover(cUI *ui.Context, pal theme.Palette, anchor ui.Element, fullscreen bool, panelW float32) {
	c.mu.RLock()
	if !c.historyOpen {
		c.mu.RUnlock()
		return
	}
	trigger := c.histTriggerBox
	panelBox := c.panelBox
	convs := make([]model.Conversation, 0, len(c.convs))
	for _, conv := range c.convs {
		if len(conv.Messages) > 0 && c.convMatchesActiveNotebookLocked(conv) {
			convs = append(convs, conv)
		}
	}
	curID := c.currentID
	c.mu.RUnlock()

	winW, winH := cUI.Size()
	if winW <= 0 {
		winW = 1100
	}
	if winH <= 0 {
		winH = 760
	}
	if panelBox.W <= 0 {
		px := max(winW-panelW, 0)
		if fullscreen {
			px = 0
			panelW = winW
		}
		panelBox = ui.Rect{X: px, Y: 0, W: panelW, H: winH}
	}
	glassShell := c.panelGlassStyle()
	headerH, inset, buttonSize := theme.DockHeaderHeight, theme.Space8, theme.ChromeBoxSize
	if fullscreen {
		headerH = theme.TitleBarHeight
	}
	if glassShell {
		headerH, inset, buttonSize = theme.GlassTitlebarHeight, theme.GlassShellPad, theme.GlassCapsuleBtnSize
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{
			X: max(panelBox.X+panelBox.W-42, inset),
			Y: panelBox.Y + (headerH-buttonSize)/2,
			W: buttonSize,
			H: buttonSize,
		}
	}

	menuRoom := panelW
	if fullscreen {
		menuRoom = winW
	}
	menuW := min(max(menuRoom-32, 220), 320)
	menuW = min(menuW, max(winW-16, 1))
	capH := float32(304)
	if fullscreen {
		capH = 420
	}
	historyMaxH := min(max(winH-140, 160), capH)
	spec := bui.PlaceBelow(trigger).InGlassCapsule().WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	rowH, menuPad := theme.HeightControl, theme.MenuPadding
	estH := float32(44)
	if len(convs) > 0 {
		estH = float32(len(convs))*rowH + float32(max(len(convs)-1, 0))*theme.Space2 + menuPad*2 + 2
	}

	renderHistoryBody := func(panel ui.Element, innerH float32) {
		panel.Padding(menuPad).Gap(theme.Space2)
		type histMenuCursorKey struct{}
		histCursor := ui.Local(panel, histMenuCursorKey{}, func() int { return -1 })
		bui.ObserveMenuPointer(cUI, panel, histCursor)
		if len(convs) > 0 {
			if *histCursor >= len(convs) {
				*histCursor = len(convs) - 1
			}
			down := panel.OverlayShortcut(0, ui.KeyDown)
			right := panel.OverlayShortcut(0, ui.KeyRight)
			up := panel.OverlayShortcut(0, ui.KeyUp)
			left := panel.OverlayShortcut(0, ui.KeyLeft)
			enter := panel.OverlayShortcut(0, ui.KeyEnter)
			switch {
			case down || right:
				*histCursor = (*histCursor + 1 + len(convs)) % len(convs)
			case up || left:
				if *histCursor < 0 {
					*histCursor = len(convs) - 1
				} else {
					*histCursor = (*histCursor - 1 + len(convs)) % len(convs)
				}
			case enter && *histCursor >= 0 && *histCursor < len(convs):
				c.SelectConversation(convs[*histCursor].ID)
				return
			}
		}

		panel.Children(func() {
			if len(convs) == 0 {
				ui.Text(cUI, theme.Tr("暂无历史会话", "No chat history")).
					FontSize(theme.FontBody).TextColor(pal.TextSecondary).Padding(theme.Space12)
				return
			}

			bui.Scroll(cUI.Key("ai-history-scroll"), &c.historyScroll).
				FillWidth().MaxHeight(max(innerH, 48)).Children(func() {
				ui.Column(cUI).FillWidth().Gap(2).Children(func() {
					const rowGap float32 = 2
					pitch := rowH + rowGap
					total := len(convs)
					startIdx, endIdx := 0, total
					if total > 40 && !bui.IsProbeEnabled() {
						scrollY := max(c.historyScroll.Y, 0)
						viewH := max(innerH, 48)
						overscan := max(viewH*0.5, pitch*4)
						startIdx = max(int((scrollY-overscan)/pitch), 0)
						endIdx = min(int((scrollY+viewH+overscan)/pitch)+1, total)
						if *histCursor >= 0 && *histCursor < total {
							if *histCursor < startIdx {
								startIdx = *histCursor
							}
							if *histCursor >= endIdx {
								endIdx = *histCursor + 1
							}
						}
					}
					if startIdx > 0 {
						ui.Box(cUI.Key("ai-history-top-spacer")).FillWidth().Height(max(float32(startIdx)*pitch-rowGap, 0)).Shrink(0)
					}
					for idx := startIdx; idx < endIdx; idx++ {
						conv := convs[idx]
						convID := conv.ID
						active := convID == curID
						highlighted := idx == *histCursor
						rowID := fmt.Sprintf("conv-%d", convID)
						rowRadius := theme.RadiusMD
						if theme.GlassShellEnabled() {
							rowRadius = theme.RadiusListG
						}
						row := ui.Row(cUI.Key(rowID)).FillWidth().Height(rowH).PaddingX(8).Gap(8).
							AlignItems(ui.Center).Radius(rowRadius).
							Transition(probeSafeTransition(bui.CascadeItemTransition(idx, false)))
						bui.RevealOnHighlight(row, highlighted)
						hovered := highlighted || (*histCursor < 0 && row.Hovered())
						ais := pal.AISurface()
						if theme.GlassShellEnabled() && active {
							bui.GlassListSelectedSurface(row)
						} else {
							bg := ui.Transparent
							if active {
								bg = ais.SelectedBG
							} else if hovered {
								bg = ais.HoverBG
							}
							bui.AnimateSurfaceColors(row, bg, ui.Transparent, false)
						}
						bui.TactileCard(row, hovered, false, false, false)
						bui.Probe(row, rowID)
						row.Children(func() {
							convTitle := displayConversationTitle(conv)
							selBtn := ui.ButtonBase(cUI.Key("sel-" + rowID)).Grow(1).MinWidth(0).FillHeight().Gap(theme.Space6).
								AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).Label(convTitle)
							selBtn.Children(func() {
								if conv.Mode == model.ConvModePlugin {
									icons.Draw(cUI, icons.Sparkles, theme.IconMicro, pal.DuoIconColors(pal.Accent)).Shrink(0)
								}
								bui.FadeText(cUI, convTitle).FontSize(theme.FontBody).TextColor(pal.Text).MinWidth(0)
							})
							if selBtn.Clicked() {
								c.SelectConversation(convID)
							}

							ui.Text(cUI, backendLabel(conv.Backend)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine().Shrink(0)

							delID := fmt.Sprintf("conv-del-%d", convID)
							delBtn := bui.IconButton(cUI, icons.Trash, bui.IconButtonOptions{
								ID:       delID,
								Label:    theme.Tr("删除会话 ", "Delete ") + convTitle,
								Size:     22,
								IconSize: 14,
								Danger:   true,
							})
							if delBtn.Clicked() {
								c.deleteConversation(convID)
							}
						})
					}
					if endIdx < total {
						ui.Box(cUI.Key("ai-history-bot-spacer")).FillWidth().Height(max(float32(total-endIdx)*pitch-rowGap, 0)).Shrink(0)
					}
				})
			})
		})
	}

	if !fullscreen {
		bui.FloatingMenuPanel(cUI, bui.FloatingMenuPanelOptions{
			ID:            "ai-history-list",
			Spec:          spec,
			Width:         menuW,
			EstHeight:     estH,
			MaxHeightCap:  historyMaxH,
			NoPadding:     true,
			DisableMotion: bui.IsProbeEnabled(),
			OnClose: func() {
				c.mu.Lock()
				c.historyOpen = false
				c.mu.Unlock()
			},
		}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
			renderHistoryBody(panel, layout.InnerMaxHeight)
		})
		return
	}

	// Full-screen mode docks history as a full-height right drawer instead of a small popover.
	scrimBox := ui.Rect{X: panelBox.X, Y: panelBox.Y + headerH, W: panelBox.W, H: max(panelBox.H-headerH, 0)}
	menuW = min(theme.AIHistoryDrawerWidth, max(panelBox.W-2*inset, 1))
	x := panelBox.X + panelBox.W - menuW - inset
	y := scrimBox.Y
	maxH := max(scrimBox.H-inset, 48)
	rowH = theme.AIHistoryDrawerRowHeight
	if glassShell {
		menuPad = theme.GlassShellPad
	}

	ui.Overlay(cUI, func() {
		scrim := ui.Box(cUI.Key("ai-history-scrim")).Absolute().
			Left(scrimBox.X).Top(scrimBox.Y).Width(scrimBox.W).Height(scrimBox.H).
			Background(pal.Scrim()).
			Transition(ui.ElementTransition{
				Duration: time.Duration(theme.MotionMs) * time.Millisecond,
				Ease:     ui.EaseOut,
				Enter:    &ui.Motion{Opacity: 0.01},
				Exit:     &ui.Motion{},
			})
		if scrim.Clicked() {
			c.mu.Lock()
			c.historyOpen = false
			c.mu.Unlock()
		}

		panel := ui.Column(cUI.Key("ai-history-popover")).Absolute().Left(x).Top(y).
			Width(menuW).MaxHeight(maxH).Height(maxH).
			TransformOrigin(1, 0.5).Transition(probeSafeTransition(bui.PopoverSpringTransitionDir(6, 0)))
		panel = bui.FloatingSurface(panel, bui.FloatingDrawer)
		bui.Probe(panel, "ai-history-list")

		innerH := bui.MenuInnerMaxHeight(maxH)
		if glassShell {
			innerH -= 2 * (menuPad - theme.MenuPadding)
		}
		renderHistoryBody(panel, innerH)

		if panel.OverlayShortcut(0, ui.KeyEscape) || (!anchor.PressedInside() && panel.PressedOutside()) {
			c.mu.Lock()
			c.historyOpen = false
			c.mu.Unlock()
		}
	})
}

func (c *Controller) deleteConversation(id uint64) {
	c.mu.Lock()
	c.finishConvTurnLocked(id)
	delete(c.runs, id)
	if c.currentID == id {
		c.clearStreamRedrawLocked()
		c.currentID = 0
		c.draftPluginMode = false
		c.draftText = ""
		c.draftRefs = nil
		c.draftSkills = nil
		c.draftAttachments = nil
		c.resetInlineAttachmentStateLocked()
		c.retryDraft = nil
		c.composerEpoch++
	}
	delete(c.tabDrafts, id)
	delete(c.reopenedAt, id)
	before := len(c.deferredDrafts)
	c.deferredDrafts = slices.DeleteFunc(c.deferredDrafts, func(d model.SentDraft) bool {
		return d.Conversation == id
	})
	if len(c.deferredDrafts) != before {
		c.persistFailedDraftsLocked()
	}
	filtered := c.convs[:0]
	for _, conv := range c.convs {
		if conv.ID != id {
			filtered = append(filtered, conv)
		}
	}
	clear(c.convs[len(filtered):])
	c.convs = filtered
	c.persistChatsLocked()
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) renderBlockedCover(cUI *ui.Context, pal theme.Palette, fullscreen bool, enabled bool) {
	title := theme.Tr("先完成 AI Agent 配置", "Configure AI Agent")
	cta := theme.Tr("前往设置", "Open AI Agent Settings")
	mascot := icons.MascotAIGreeting
	if icons.HasIllustration(icons.MascotAIDisabled, pal) {
		mascot = icons.MascotAIDisabled
	}
	if !enabled {
		title = theme.Tr("先启用 AI Agent", "Enable AI Agent")
		mascot = icons.MascotAIDisabled
	}
	width := theme.EmptyActionWidth
	if fullscreen {
		width = theme.EmptyStateWidth
	}
	cUI.Key("ai-empty-cover")
	bui.EmptyStage(cUI, ui.Transparent, width, func() {
		icons.Mascot(cUI, mascot, theme.EmptyMascotCompactSize)
		bui.EmptyHeading(cUI, title).Margin(theme.Space16, 0, 0, 0)
		ui.Box(cUI).Margin(theme.Space16, 0, 0, 0).Children(func() {
			lead := icons.ArrowRight
			btn := bui.ActionButton(cUI, "ai-cover-settings", cta, &lead, bui.ButtonPrimary, false)
			if btn.Clicked() && c.host != nil {
				c.host.OpenSettings("ai")
			}
		})
	})
}

func (c *Controller) renderEmptySuggestions(cUI *ui.Context, pal theme.Palette, fullscreen bool, minH float32) {
	c.mu.RLock()
	centered := c.emptyCentered
	c.mu.RUnlock()

	greeting := func() {
		if icons.HasIllustration(icons.MascotAIGreeting, pal) && minH >= theme.EmptyMascotSize*3 {
			size := theme.EmptyMascotCompactSize
			if fullscreen {
				size = theme.EmptyMascotSize
			}
			icons.Mascot(cUI, icons.MascotAIGreeting, size).Margin(0, 0, theme.Space16, 0)
		}
	}
	if centered {
		col := ui.Column(cUI.Key("ai-empty-state")).FillWidth().Justify(ui.End).AlignItems(ui.Center).
			Padding(theme.Space16, theme.Space16, theme.Space24, theme.Space16)
		if minH > 0 {
			col.MinHeight(minH)
		}
		col.Children(func() {
			greeting()
			ui.Text(cUI, theme.Tr("我们来做些什么？", "What shall we work on?")).
				FontSize(theme.FontPage).FixedLineHeight(theme.LinePage).FontWeight(theme.WeightTitle).TextColor(pal.Text).TextAlign(ui.Center)
		})
		return
	}

	col := ui.Column(cUI.Key("ai-empty-state")).FillWidth().Padding(theme.Space24, theme.Space16).Center()
	if minH > 0 {
		col.MinHeight(minH)
	}
	titleFont, titleLine := theme.FontTitle, theme.LineTitle
	if fullscreen {
		titleFont, titleLine = theme.FontSettingsTitle, theme.LineSettingsTitle
	}
	col.Children(func() {
		greeting()
		ui.Text(cUI, theme.Tr("我们来做些什么？", "What shall we work on?")).
			FontSize(titleFont).FixedLineHeight(titleLine).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).TextAlign(ui.Center)
	})
}

func distinctModelGroups(opts []ModelOption) int {
	seen := make(map[string]struct{}, 4)
	for _, m := range opts {
		if g := strings.TrimSpace(m.Group); g != "" {
			seen[g] = struct{}{}
		}
	}
	return len(seen)
}

// Model group headers: groups after the first get a hairline divider and
// extra air above, and the label is an accent-tinted, bolder caption so
// provider sections read apart at a glance (glass and paper shells alike).
const (
	modelGroupGapAbove = theme.Space8
	modelGroupPadAbove = theme.Space8
)

func modelGroupHeaderHeight(first bool) float32 {
	return modelGroupHeaderHeightWithTrailing(first, 0)
}

func modelGroupHeaderHeightWithTrailing(first bool, trailingH float32) float32 {
	h := max(theme.LineMeta, trailingH) + theme.Space4
	if first {
		return h + theme.Space2
	}
	return h + modelGroupGapAbove + 1 + modelGroupPadAbove
}

func renderModelGroupHeader(cUI *ui.Context, pal theme.Palette, key, label string, first bool, padX float32) {
	renderModelGroupHeaderWithTrailing(cUI, pal, key, label, first, padX, nil)
}

func renderModelGroupHeaderWithTrailing(cUI *ui.Context, pal theme.Palette, key, label string, first bool, padX float32, trailing func()) {
	ui.Column(cUI.Key(key)).FillWidth().MinWidth(0).Children(func() {
		if !first {
			line := pal.Hairline
			if theme.GlassShellEnabled() {
				line = pal.Glass(false).SettingsRowDivider
			}
			ui.Box(cUI).FillWidth().Height(modelGroupGapAbove)
			ui.Box(cUI).FillWidth().Height(1).Margin(0, padX).Background(line)
		}
		top := theme.Space2
		if !first {
			top = modelGroupPadAbove
		}
		ui.Row(cUI).FillWidth().MinWidth(0).Padding(top, padX, theme.Space4, padX).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Box(cUI).Width(5).Height(5).Radius(theme.RadiusPill).Background(pal.Accent).Shrink(0)
			ui.Row(cUI).Grow(1).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				bui.FadeText(cUI, label).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).FontWeight(theme.WeightTitle).
					TextColor(pal.Accent).Shrink(1).MinWidth(0)
			})
			if trailing != nil {
				trailing()
			}
		})
	})
}

func estimateModelListHeight(opts []ModelOption, rowH, gap, padY float32, showGroups bool) float32 {
	h := padY * 2
	if len(opts) == 0 {
		return h
	}
	items := 0
	lastGroup := ""
	for i, m := range opts {
		if showGroups {
			if grp := strings.TrimSpace(m.Group); grp != "" && grp != lastGroup {
				lastGroup = grp
				h += modelGroupHeaderHeight(i == 0)
				items++
			}
		}
		h += rowH
		items++
	}
	if items > 1 {
		h += float32(items-1) * gap
	}
	return h
}

// Both model pickers have fixed rows but variable provider headings. Keep the
// keyboard target mounted across jumps so RevealOnHighlight can still find it;
// a spacer replaces each skipped run, including any headings and list gaps.
func renderModelRows(cUI *ui.Context, scrollY, viewport float32, cursor, count int, groupAt func(int) string, draw func(int, string, ui.ElementTransition)) {
	firstGroup, grouped := "", false
	for i := range count {
		g := strings.TrimSpace(groupAt(i))
		if g == "" {
			continue
		}
		if firstGroup != "" && g != firstGroup {
			grouped = true
			break
		}
		firstGroup = g
	}
	const gap = theme.Space2
	const pitch = theme.HeightControl + gap
	const overscan = 4 * pitch
	virtual := count > 24
	y, skipped := float32(theme.Space6), float32(0)
	flush := func(i int) {
		if skipped > 0 {
			ui.Box(cUI.Key(fmt.Sprintf("model-spacer-%d", i))).FillWidth().Height(skipped - gap).Shrink(0)
			skipped = 0
		}
	}
	lastGroup := ""
	for i := range count {
		header := ""
		h := float32(pitch)
		if grouped {
			if g := strings.TrimSpace(groupAt(i)); g != "" && g != lastGroup {
				lastGroup, header = g, g
				h += modelGroupHeaderHeight(i == 0) + gap
			}
		}
		top := y
		y += h
		if virtual && i != cursor && (y < scrollY-overscan || top > scrollY+viewport+overscan) {
			skipped += h
			continue
		}
		flush(i)
		// Rows arriving during a wheel or keyboard scroll must not fade in late.
		tr := ui.ElementTransition{Duration: -1, ExitDuration: -1}
		if !virtual || (scrollY <= 0 && top < viewport) {
			tr = probeSafeTransition(bui.CascadeItemTransition(i, false))
		}
		draw(i, header, tr)
	}
	flush(count)
}

func isModelOptionSelected(activeKind model.BackendKind, curModel, curProvider, normPrimary, optValue string, allOptions ...ModelOption) bool {
	if curModel == optValue {
		return true
	}
	if activeKind == model.BackendAgy {
		if base, _, ok := matchAgyModelSelection(curModel, allOptions); ok && base == optValue {
			return true
		}
		return false
	}
	if activeKind != model.BackendBuiltin {
		return false
	}
	curProv, curPure := splitProviderModelRef(strings.TrimSpace(curModel))
	optProv, optPure := splitProviderModelRef(optValue)
	if curPure == "" || curPure != optPure {
		return false
	}
	effCurProv := curProv
	if effCurProv == "" {
		effCurProv = strings.TrimSpace(curProvider)
	}
	if effCurProv == "" {
		effCurProv = normPrimary
	}
	effOptProv := optProv
	if effOptProv == "" {
		effOptProv = normPrimary
	}
	if effCurProv == effOptProv {
		return true
	}
	// Fallback: when stored curModel has no provider:: prefix and effCurProv+curPure
	// does not match any option in allOptions, match by exact pure model name.
	if curProv == "" && len(allOptions) > 0 {
		for _, o := range allOptions {
			if o.Value == curModel {
				return false
			}
			op, om := splitProviderModelRef(o.Value)
			if op == "" {
				op = normPrimary
			}
			if om == curPure && op == effCurProv {
				return false
			}
		}
		return true
	}
	return false
}

func needsModelLabelTooltip(label string) bool {
	return len([]rune(label)) > 28
}

func (c *Controller) renderDeckPopover(cUI *ui.Context, pal theme.Palette, anchor ui.Element, fullscreen bool, panelW float32) {
	c.mu.RLock()
	if !c.deckOpen {
		c.mu.RUnlock()
		return
	}
	trigger := c.deckTriggerBox
	panelBox := c.panelBox
	visible := c.configuredBackendsLocked()
	selected := c.selectedBackendLocked()
	if len(visible) > 0 && !slices.Contains(visible, selected) {
		selected = visible[0]
	}
	search := c.deckSearch
	models := c.visibleModelsLocked(selected)
	rawModelCount := len(c.backendModels[selected])
	mStatus := c.modelStatus[selected]
	curModel := c.effectiveBackendModelLocked(selected)
	curThinking := c.backendThinkingLocked(selected)
	thinkLevels, effThinking := c.modelThinkingStateLocked(selected, curModel, curThinking)
	curProvider := strings.TrimSpace(c.providerCfg.Provider)
	normPrimary := normalizeProviderConfig(c.providerCfg).Provider
	c.mu.RUnlock()

	winW, winH := cUI.Size()
	if winW <= 0 {
		winW = 1100
	}
	if winH <= 0 {
		winH = 760
	}
	if panelBox.W <= 0 {
		px := max(winW-panelW, 0)
		if fullscreen {
			px = 0
			panelW = winW
		}
		panelBox = ui.Rect{X: px, Y: 0, W: panelW, H: winH}
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: max(panelBox.X+16, 16), Y: max(winH-54, 80), W: 140, H: 30}
	}

	glassShell := theme.GlassShellEnabled()
	g := pal.Glass(false)
	sepW := float32(1)
	sepCol := pal.Hairline
	if glassShell {
		sepW = theme.GlassBorderWidth
		sepCol = g.SettingsRowDivider
	}
	isMultiBackend := len(visible) > 1
	wide := fullscreen || panelW >= 500
	var targetW float32
	switch {
	case isMultiBackend && fullscreen:
		targetW = 420
	case isMultiBackend:
		targetW = min(max(panelW-24, 348), 388)
	case fullscreen:
		targetW = 360
	default:
		targetW = min(max(panelW-24, 296), 340)
	}
	popW := min(targetW, max(winW-16, 260))
	showLeftRail := isMultiBackend && popW >= 340

	spec := bui.PlaceAbove(trigger).WithAlignX(bui.AlignX{Kind: bui.AlignPinLeft})
	maxH := bui.MaxHeightForSpec(spec, winW, winH, max(winH-16, bui.MinScrollHeight))

	headerH := float32(38)
	if showLeftRail {
		headerH = 40
	}
	tabSz, tabIco := theme.HeightChrome, float32(15)
	rowH := theme.HeightControl
	rowPX := theme.Space10
	listGap := theme.Space2
	listPadY := theme.Space6
	maxRows := 7
	if wide {
		tabSz, tabIco = theme.HeightCompact, theme.IconAction
		maxRows = 8
	}
	if fullscreen {
		maxRows = 9
	}
	footerH := theme.HeightCompact + theme.Space6*2 + sepW

	type deckModelFilterCacheKey struct{}
	type deckModelFilterCache struct {
		valid    bool
		query    string
		count    int
		hash     uint64
		filtered []ModelOption
	}
	deckCache := ui.Local(anchor, deckModelFilterCacheKey{}, func() deckModelFilterCache { return deckModelFilterCache{} })
	filterDeckModels := func(rawQ string) []ModelOption {
		q := strings.TrimSpace(rawQ)
		if q == "" {
			return models
		}
		mh := hashModelOptions64(models)
		if deckCache.valid && deckCache.query == q && deckCache.count == len(models) && deckCache.hash == mh {
			return deckCache.filtered
		}
		type scoredModel struct {
			opt   ModelOption
			score int
		}
		var scored []scoredModel
		for _, m := range models {
			if sc, ok := fuzzy.Score(q, []string{m.Label, m.Value}, []string{m.Group}, true); ok {
				scored = append(scored, scoredModel{opt: m, score: sc})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		out := make([]ModelOption, len(scored))
		for i, s := range scored {
			out[i] = s.opt
		}
		*deckCache = deckModelFilterCache{
			valid: true, query: q, count: len(models), hash: mh, filtered: out,
		}
		return out
	}
	lowQ := strings.TrimSpace(search)
	filtered := filterDeckModels(lowQ)

	// Keep a consistent default minimum height across backends so switching
	// providers or filtering never shifts the popover under the cursor.
	listMaxH := theme.Space6 + theme.Space8 + float32(maxRows)*rowH + float32(maxRows-1)*listGap
	overhead := headerH + footerH + sepW + 2
	baseListH := min(listMaxH, max(maxH-overhead, 64))
	effectiveListH := baseListH
	popH := min(baseListH+overhead, maxH)
	if len(thinkLevels) == 0 {
		effectiveListH = max(popH-(headerH+sepW+2), 64)
	}

	showTopBackendTabs := isMultiBackend && !showLeftRail
	allContentH := estimateModelListHeight(models, rowH, listGap, listPadY, distinctModelGroups(models) >= 2)
	showSearch := allContentH > baseListH || lowQ != "" || c.deckSearchHandle.Focused(cUI)

	ais := pal.AISurface()
	renderBackendTab := func(k model.BackendKind, sz, ico float32) {
		cardID := "ai-backend-" + backendProbeSuffix(k)
		active := k == selected
		btnRad := theme.RadiusMD
		if glassShell {
			btnRad = theme.RadiusListG
		}
		btn := ui.ButtonBase(cUI.Key(cardID)).Size(sz, sz).Shrink(0).Center().
			Radius(btnRad).Cursor(ui.CursorPointer).
			Label(backendLabel(k))
		bui.Tooltip(cUI, btn, backendLabel(k))
		hovered := btn.Hovered()
		pressed := btn.Pressed()
		bg := ui.Transparent
		if active || pressed {
			bg = ais.SelectedBG
		} else if hovered {
			bg = ais.HoverBG
		}
		if glassShell && active {
			bui.GlassListSelectedSurface(btn)
		} else if glassShell && (hovered || pressed) {
			bui.GlassControlSurface(btn, hovered, pressed, false).Radius(theme.RadiusListG)
		} else {
			bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
		}
		bui.TactileButton(btn, hovered, pressed, false)
		bui.Probe(btn, cardID)
		btn.Children(func() {
			icCol := pal.TextSecondary
			if active || hovered || pressed {
				icCol = pal.Text
			}
			icons.Brand(cUI, k, ico, icCol)
		})
		if btn.Clicked() {
			c.mu.Lock()
			if c.isConvStreamingLocked(c.currentID) {
				c.setTurnErrorLocked(c.currentID, theme.Tr("请等待当前回复结束后再切换 Agent", "Wait for the current response before changing agent"), false)
				c.mu.Unlock()
			} else {
				changed := c.selectedBackendLocked() != k
				c.selectBackendLocked(k)
				if changed {
					c.deckSearch = ""
					c.deckScroll.Y = 0
				}
				shouldRefresh := !c.mockResponder
				c.mu.Unlock()
				if shouldRefresh {
					c.refreshModelsAsync(k)
				}
				if changed {
					c.mu.RLock()
					selected = c.selectedBackendLocked()
					models = c.visibleModelsLocked(selected)
					rawModelCount = len(c.backendModels[selected])
					mStatus = c.modelStatus[selected]
					curModel = c.effectiveBackendModelLocked(selected)
					curThinking = c.backendThinkingLocked(selected)
					thinkLevels, effThinking = c.modelThinkingStateLocked(selected, curModel, curThinking)
					c.mu.RUnlock()
					lowQ = ""
					filtered = models
					c.requestRedraw()
				}
			}
		}
	}

	bui.FloatingMenuPanel(cUI, bui.FloatingMenuPanelOptions{
		ID:            "ai-deck",
		Spec:          spec,
		Width:         popW,
		EstHeight:     popH,
		MaxHeightCap:  max(winH-16, bui.MinScrollHeight),
		NoPadding:     true,
		FixedHeight:   true,
		DisableMotion: bui.IsProbeEnabled(),
		OnClose: func() {
			c.mu.Lock()
			c.deckOpen = false
			c.mu.Unlock()
		},
	}, func(panel ui.Element, _ bui.FloatingMenuLayout) {
		panel.Children(func() {
			ui.Row(cUI).Grow(1).MinHeight(0).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Children(func() {
				// 1. Left full-height rail (only when multiple configured backends exist).
				if showLeftRail {
					rail := ui.Column(cUI).Width(44).Shrink(0).
						Padding(theme.Space4, theme.Space6, theme.Space6, theme.Space6).Gap(theme.Space4).
						AlignItems(ui.Center).
						BorderWidth(0, sepW, 0, 0).BorderColor(sepCol)
					if !glassShell {
						rail.Background(ais.RailBG)
					}
					rail.Children(func() {
						for _, kind := range visible {
							renderBackendTab(kind, theme.HeightControl, theme.IconAction)
						}
					})
				}

				centerCol := ui.Column(cUI.Key("ai-deck-center")).Grow(1).MinWidth(0)
				type deckModelCursorKey struct{}
				deckCursor := ui.Local(centerCol, deckModelCursorKey{}, func() int { return -1 })
				bui.ObserveMenuPointer(cUI, centerCol, deckCursor)
				if *deckCursor >= len(filtered) {
					*deckCursor = len(filtered) - 1
				}
				centerCol.Children(func() {
					// 2. Header: optional search input + narrow multi-backend tabs + refresh/settings.
					ui.Row(cUI).FillWidth().MinWidth(0).Height(headerH).Padding(0, theme.Space6, 0, theme.Space10).Gap(theme.Space6).AlignItems(ui.Center).
						BorderWidth(0, 0, sepW, 0).BorderColor(sepCol).Children(func() {
						if showSearch {
							icons.Draw(cUI.Key("ai-deck-search-icon"), icons.FindSearch, theme.IconInline, pal.DuoIconColors(pal.Placeholder))
							q := search
							sInput := ui.TextInputBase(cUI.Key("ai-deck-search"), &q).
								Grow(1).MinWidth(0).Height(24).Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
								CaretColor(pal.Accent).CaretWidth(2).
								Placeholder(theme.Tr("搜索模型…", "Search models…")).PlaceholderColor(pal.Placeholder).
								Bind(&c.deckSearchHandle).AutoFocus()
							bui.InputEditMenu(sInput)
							bui.Probe(sInput, "ai-deck-search")
							if sInput.Changed() {
								*deckCursor = 0
								c.deckScroll.Y = 0
								lowQ = strings.TrimSpace(q)
								filtered = filterDeckModels(lowQ)
								c.mu.Lock()
								c.deckSearch = q
								c.mu.Unlock()
							}
							sInput.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
								switch k.Key {
								case ui.KeyEscape:
									c.mu.Lock()
									c.deckOpen = false
									c.mu.Unlock()
									return true
								case ui.KeyDown:
									if len(filtered) > 0 {
										*deckCursor = (*deckCursor + 1 + len(filtered)) % len(filtered)
									}
									return true
								case ui.KeyUp:
									if len(filtered) > 0 {
										if *deckCursor <= 0 {
											*deckCursor = len(filtered) - 1
										} else {
											*deckCursor--
										}
									}
									return true
								case ui.KeyEnter:
									if *deckCursor >= 0 && *deckCursor < len(filtered) {
										pickVal := filtered[*deckCursor].Value
										c.mu.Lock()
										if c.isConvStreamingLocked(c.currentID) {
											c.setTurnErrorLocked(c.currentID, theme.Tr("请等待当前回复结束后再切换模型", "Wait for the current response before changing model"), false)
										} else {
											if err := c.setBackendModelLocked(selected, pickVal); err != nil {
												files.LogWarnf("ai: save model selection failed: %v", err)
											}
											c.deckOpen = false
										}
										c.mu.Unlock()
										return true
									}
								}
								return false
							}))
						} else {
							hdrTitle := backendLabel(selected)
							if len(visible) == 0 {
								hdrTitle = theme.Tr("模型", "Models")
							}
							bui.FadeText(cUI.Key("ai-deck-hdr-title"), hdrTitle).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
						}

						ui.Row(cUI.Key("ai-deck-hdr-actions")).Shrink(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
							if showTopBackendTabs {
								for _, kind := range visible {
									renderBackendTab(kind, tabSz, tabIco)
								}
								ui.Box(cUI).Size(sepW, 14).Shrink(0).Margin(0, 3).Background(sepCol)
							}

							isLoading := mStatus == "loading"
							refLbl := theme.Tr("刷新模型列表", "Refresh models")
							if isLoading {
								refLbl = theme.Tr("正在刷新模型…", "Refreshing models…")
							}
							refBtn := ui.ButtonBase(cUI.Key("ai-deck-refresh")).Size(tabSz, tabSz).Shrink(0).Center().
								Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Disabled(isLoading).DimDisabled(false).Label(refLbl)
							if isLoading {
								refBtn.Cursor(ui.CursorDefault)
							}
							bui.Tooltip(cUI, refBtn, refLbl)
							refHov := !isLoading && refBtn.Hovered()
							refPrs := !isLoading && refBtn.Pressed()
							refBG := ui.Transparent
							if refPrs {
								refBG = ais.SelectedBG
							} else if refHov {
								refBG = ais.HoverBG
							}
							if glassShell && (refHov || refPrs) {
								bui.GlassControlSurface(refBtn, refHov, refPrs, false).Radius(theme.RadiusListG)
							} else {
								bui.AnimateSurfaceColors(refBtn, refBG, ui.Transparent, false)
							}
							bui.TactileButton(refBtn, refHov, refPrs, false)
							bui.Probe(refBtn, "ai-deck-refresh")
							refBtn.Children(func() {
								if isLoading {
									ui.Spinner(cUI).FontSize(tabIco).TextColor(pal.Accent)
								} else {
									icCol := pal.Placeholder
									if refHov || refPrs {
										icCol = pal.Text
									}
									icons.DrawAnimated(cUI, icons.Refresh, tabIco, pal.DuoIconColors(icCol), refHov || refPrs)
								}
							})
							if refBtn.Clicked() && !isLoading {
								c.forceRefreshModelsAsync(selected)
							}

							setLbl := theme.Tr("AI Agent 设置", "AI Agent settings")
							setBtn := ui.ButtonBase(cUI.Key("ai-deck-settings")).Size(tabSz, tabSz).Shrink(0).Center().
								Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(setLbl)
							bui.Tooltip(cUI, setBtn, setLbl)
							setHov := setBtn.Hovered()
							setPrs := setBtn.Pressed()
							setBG := ui.Transparent
							if setPrs {
								setBG = ais.SelectedBG
							} else if setHov {
								setBG = ais.HoverBG
							}
							if glassShell && (setHov || setPrs) {
								bui.GlassControlSurface(setBtn, setHov, setPrs, false).Radius(theme.RadiusListG)
							} else {
								bui.AnimateSurfaceColors(setBtn, setBG, ui.Transparent, false)
							}
							bui.TactileButton(setBtn, setHov, setPrs, false)
							bui.Probe(setBtn, "ai-deck-settings")
							setBtn.Children(func() {
								icCol := pal.Placeholder
								if setHov || setPrs {
									icCol = pal.Text
								}
								icons.DrawAnimated(cUI, icons.Sliders, tabIco, pal.DuoIconColors(icCol), setHov || setPrs)
							})
							if setBtn.Clicked() {
								c.mu.Lock()
								c.deckOpen = false
								c.mu.Unlock()
								if c.host != nil {
									c.host.OpenSettings("ai")
								}
							}
						})
					})

					// 3. Model list (aligned flush with group titles, trailing check for active model).
					deckList := bui.Scroll(cUI.Key("ai-deck-models"), &c.deckScroll).
						Grow(1).MinHeight(0).FillWidth().Padding(theme.Space6, theme.Space6, theme.Space8, theme.Space6).Gap(listGap)
					bui.ScrollEdgeFade(deckList, &c.deckScroll, effectiveListH)
					deckList.Children(func() {
						emptyDeckH := max(effectiveListH-theme.Space6-theme.Space8-2, 48)
						if len(visible) == 0 {
							ui.Column(cUI).FillWidth().Height(emptyDeckH).Center().Padding(theme.Space12).Children(func() {
								ui.Text(cUI, theme.Tr("暂无已配置供应商", "No configured providers")).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
							})
							return
						}
						if rawModelCount == 0 && mStatus == "loading" {
							renderDeckModelSkeleton(cUI, pal, rowH, rowPX, listGap, min(maxRows, 6))
							return
						}
						if len(filtered) == 0 {
							msg := theme.Tr("暂无可选模型", "No models available")
							if lowQ != "" {
								msg = theme.Tr("无匹配模型", "No matching models")
							} else if strings.HasPrefix(mStatus, "error:") {
								msg = theme.Tr("无法获取模型", "Models unavailable")
							}
							ui.Column(cUI).FillWidth().Height(emptyDeckH).Center().Padding(theme.Space12).Children(func() {
								ui.Text(cUI, msg).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
							})
							return
						}
						groupAt := func(i int) string { return filtered[i].Group }
						renderModelRows(cUI, c.deckScroll.Y, effectiveListH, *deckCursor, len(filtered), groupAt, func(idx int, grp string, tr ui.ElementTransition) {
							if grp != "" {
								renderModelGroupHeader(cUI, pal, fmt.Sprintf("ai-model-grp-%d-%s", idx, grp), grp, idx == 0, rowPX)
							}
							m := filtered[idx]
							active := isModelOptionSelected(selected, curModel, curProvider, normPrimary, m.Value, models...)
							highlighted := idx == *deckCursor
							mID := fmt.Sprintf("ai-model-%d", idx)
							row := ui.ButtonBase(cUI.Key(mID)).FillWidth().MinWidth(0).Height(rowH).PaddingX(rowPX).Gap(theme.Space8).
								AlignItems(ui.Center).Radius(theme.RadiusMD).
								Cursor(ui.CursorPointer).Label(m.Label).
								Transition(tr)
							if needsModelLabelTooltip(m.Label) {
								bui.Tooltip(cUI, row, m.Label)
							}
							bui.RevealOnHighlight(row, highlighted)
							hovered := highlighted || (*deckCursor < 0 && row.Hovered())
							pressed := row.Pressed()
							bg := ui.Transparent
							if active || pressed {
								bg = ais.SelectedBG
							} else if hovered {
								bg = ais.HoverBG
							}
							if glassShell && active {
								bui.GlassListSelectedSurface(row)
							} else {
								bui.AnimateSurfaceColors(row, bg, ui.Transparent, false)
								if glassShell {
									row.Radius(theme.RadiusListG)
								}
							}
							bui.TactileCard(row, hovered, pressed, false, false)
							bui.Probe(row, mID)
							row.Children(func() {
								fw := theme.WeightRegular
								if active {
									fw = theme.WeightControl
								}
								var marks [][2]int
								if lowQ != "" {
									marks = fuzzy.HighlightRanges(m.Label, lowQ)
								}
								bui.HighlightedTextMiddle(cUI, m.Label, marks, theme.FontBody, fw, pal.Text, pal.SearchHighlight).Grow(1).MinWidth(0)
								if active {
									ui.Box(cUI).Shrink(0).Center().Children(func() {
										icons.DrawAnimated(cUI, icons.Check, theme.IconInline, pal.MinimalIconColors(pal.Text), active)
									})
								}
							})
							if row.Clicked() {
								c.mu.Lock()
								if c.isConvStreamingLocked(c.currentID) {
									c.setTurnErrorLocked(c.currentID, theme.Tr("请等待当前回复结束后再切换模型", "Wait for the current response before changing model"), false)
								} else {
									if err := c.setBackendModelLocked(selected, m.Value); err != nil {
										files.LogWarnf("ai: save model selection failed: %v", err)
									}
									c.deckOpen = false
								}
								c.mu.Unlock()
							}
						})
					})

					// 4. Footer: dynamic thinking level bar (hidden when the active model is not configurable).
					if len(thinkLevels) > 0 {
						ui.Row(cUI).FillWidth().MinWidth(0).Padding(theme.Space6).Gap(theme.Space6).AlignItems(ui.Center).
							BorderWidth(sepW, 0, 0, 0).BorderColor(sepCol).Children(func() {
							thinkTip := ui.Box(cUI).Size(theme.HeightCompact, theme.HeightCompact).Shrink(0).Center()
							bui.Tooltip(cUI, thinkTip, theme.Tr("思考强度", "Thinking Level"))
							thinkTip.Children(func() {
								icons.Draw(cUI, icons.ToolThink, theme.IconInline, pal.DuoIconColors(pal.TextSecondary))
							})
							ui.Row(cUI).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
								for _, lv := range thinkLevels {
									level := lv.Value
									isAct := effThinking == level
									btnID := "ai-thinking-" + level
									btn := ui.ButtonBase(cUI.Key(btnID)).Grow(1).MinWidth(0).Height(theme.HeightCompact).Center().
										Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(lv.Label)
									hovered := btn.Hovered()
									pressed := btn.Pressed()
									bg := ui.Transparent
									if isAct || pressed {
										bg = ais.SelectedBG
									} else if hovered {
										bg = ais.HoverBG
									}
									if glassShell && isAct {
										bui.GlassListSelectedSurface(btn)
									} else {
										bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
										if glassShell {
											btn.Radius(theme.RadiusListG)
										}
									}
									bui.TactileButton(btn, hovered, pressed, false)
									bui.Probe(btn, btnID)
									btn.Children(func() {
										col := pal.TextSecondary
										fw := theme.WeightRegular
										if isAct {
											col, fw = pal.Text, theme.WeightControl
										} else if hovered || pressed {
											col = pal.Text
										}
										ui.Text(cUI, lv.Label).FontSize(theme.FontSmall).FontWeight(fw).TextColor(col).SingleLine()
									})
									if btn.Clicked() {
										c.mu.Lock()
										if err := c.setBackendThinkingLocked(selected, level); err != nil {
											files.LogWarnf("ai: save thinking level failed: %v", err)
										}
										c.mu.Unlock()
									}
								}
							})
						})
					}
				})
			})
		})
	})
}

func renderDeckModelSkeleton(cUI *ui.Context, pal theme.Palette, rowH, rowPX, listGap float32, rows int) {
	const skeletonPeriod = 1600 * time.Millisecond
	alpha := float32(0.75)
	if !cUI.Preferences().ReduceMotion {
		phase := float64(time.Now().UnixNano()%int64(skeletonPeriod)) / float64(skeletonPeriod)
		alpha = float32(0.45 + 0.45*(0.5+0.5*math.Cos(2*math.Pi*phase)))
		cUI.Invalidate()
	}
	widths := []float32{56, 38, 48, 34, 52, 40, 30}
	count := min(max(rows, 1), len(widths))
	skel := ui.Column(cUI.Key("ai-deck-skeleton")).FillWidth().MinWidth(0).Gap(listGap).
		Opacity(alpha).Role(ui.RoleStatus).Label(theme.Tr("正在获取模型…", "Loading models…"))
	bui.Probe(skel, "ai-deck-skeleton")
	skel.Children(func() {
		for i := range count {
			ui.Row(cUI.Key("ai-deck-skeleton-" + strconv.Itoa(i))).FillWidth().MinWidth(0).
				Height(rowH).PaddingX(rowPX).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Column(cUI).Grow(1).MinWidth(0).Children(func() {
					ui.Box(cUI).WidthPercent(widths[i]).Height(theme.StoreSkeletonLineH).
						Radius(theme.RadiusXS).Background(pal.Selected)
				})
			})
		}
	})
}

func backendLabel(k model.BackendKind) string {
	if k == model.BackendBuiltin {
		return theme.Tr("内置 AI", "Built-in AI")
	}
	return k.DisplayName()
}

func settingsSelectedSurface(pal theme.Palette) ui.Color {
	return pal.AISurface().TintedSelectedBG
}

func trailingMetaBadge(cUI *ui.Context, tag string) {
	if tag == "" {
		return
	}
	ui.Row(cUI).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
		bui.MetaBadge(cUI, tag)
	})
}

func formatBackendVersionTag(st BackendStatus, hasStatus bool) string {
	if !hasStatus {
		return ""
	}
	switch st.State {
	case BackendStateReady, BackendStateInstalled:
		for _, part := range strings.Fields(st.Version) {
			hasDigit := false
			for _, r := range part {
				if r >= '0' && r <= '9' {
					hasDigit = true
					break
				}
			}
			if hasDigit {
				if strings.HasPrefix(part, "v") {
					return part
				}
				return "v" + part
			}
		}
		return ""
	case BackendStateUnauth:
		return theme.Tr("未登录", "Sign in")
	case BackendStateUnsupported, BackendStateError:
		return theme.Tr("异常", "Error")
	default:
		return ""
	}
}

// RenderSettingsTab renders the Settings > AI Agent tab.
func (c *Controller) RenderSettingsTab(cUI *ui.Context) {
	c.mu.Lock()
	c.services = cUI.Services()
	shouldProbe := c.providerCfg.Enabled && !c.settingsProbedOnce && !c.mockResponder
	if shouldProbe {
		c.settingsProbedOnce = true
	}
	initAnnotKind := c.annotCfg.Backend
	if initAnnotKind == "" {
		initAnnotKind = model.BackendBuiltin
	}
	c.mu.Unlock()
	if shouldProbe {
		c.probeAllBackendsAsync()
		c.refreshVisibleModelsAsync()
		c.refreshAnnotationModelsAsync(initAnnotKind)
	}

	pal := theme.Ocean()

	c.mu.RLock()
	cfg := cloneProviderConfig(c.providerCfg)
	backends := cloneBackendsConfig(c.backendsCfg)
	recognized := c.recognizedBackendsLocked()
	cliAgents := c.addedCLIAgentsLocked()
	expandedProv := c.settingsExpandedProv
	testing := c.settingsTesting
	testingProv := c.settingsTestingProv
	testOK := c.settingsTestOK
	testErr := c.settingsTestErr
	if c.providerError != nil {
		testErr = providerCredentialsMessage(c.providerError)
	}
	annotCfg := c.annotCfg
	annotOpen := c.annotMenuOpen
	modelMgrOpen := c.modelMgrOpen
	provModalOpen := c.addProvModalOpen
	agentModalOpen := c.addAgentModalOpen
	c.mu.RUnlock()

	provEntries := orderedProviderEntries(cfg)
	if expandedProv != "" {
		found := false
		for _, p := range provEntries {
			if p.ID == expandedProv {
				found = true
				break
			}
		}
		if !found && len(provEntries) > 0 {
			expandedProv = provEntries[0].ID
		}
	}

	glassShell := theme.GlassShellEnabled()
	sectionGap := theme.SettingsSectionGap
	if glassShell {
		sectionGap = theme.Space20
	}
	root := ui.Column(cUI.Key("ai-settings-section")).FillWidth().MinWidth(0).Gap(sectionGap)
	bui.Probe(root, "ai-settings-section")

	var secW float32
	if !glassShell {
		secW = root.Bounds().W
		if secW <= 0 {
			winW, _ := cUI.Size()
			if winW <= 0 {
				winW = 860
			}
			if winW >= 920 {
				secW = winW - 240 - 56
			} else if winW >= 560 {
				secW = winW - 56
			} else {
				secW = max(winW-32, 280)
			}
		}
	}

	root.Children(func() {
		// 0. Master AI Agent toggle row.
		bui.SettingsSection(cUI, func() {
			en := cfg.Enabled
			bui.SettingsRow(cUI, theme.Tr("启用 AI Agent", "Enable AI Agent"), func() {
				if bui.TogglePill(cUI, "ai-enabled-switch", theme.Tr("启用 AI Agent", "Enable AI Agent"), &en, false) {
					cfg.Enabled = en
					_ = c.SaveProviderConfig(cfg)
				}
			})
		})

		if !cfg.Enabled {
			return
		}

		renderProviders := func() {
			bui.SettingsSectionTitle(cUI, theme.Tr("API 供应商", "API Providers"), func() {
				plusIcon := icons.Plus
				addBtn := bui.SettingsTextAction(cUI, "ai-add-provider-btn", theme.Tr("添加", "Add"), &plusIcon)
				addBtn.Label(theme.Tr("添加供应商", "Add Provider"))
				if addBtn.Clicked() {
					c.openAddProviderModal()
				}
			})

			providers := ui.Column(cUI.Key("ai-providers-card")).FillWidth().MinWidth(0)
			if glassShell {
				providers.Gap(theme.Space10)
			}
			providers.Children(func() {
				for _, entry := range provEntries {
					p := entry
					isExpanded := expandedProv == p.ID
					rowID := "ai-provider-row-" + p.ID
					toggleID := "ai-provider-toggle-" + p.ID

					card := ui.Column(cUI.Key("prov-item-" + p.ID)).FillWidth().MinWidth(0)
					if glassShell {
						bui.GroupCardSurface(card).Padding(theme.Space4, theme.GlassGroupPadX)
					}
					card.Children(func() {
						row := ui.Row(cUI).FillWidth().MinWidth(0).MinHeight(theme.SettingsListRowHeight).
							Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween)
						rowHov := row.Hovered()

						toggleExpand := func() {
							c.mu.Lock()
							nextExp := p.ID
							if isExpanded {
								nextExp = ""
							}
							c.settingsExpandedProv = nextExp
							c.settingsTestErr = ""
							c.settingsTestOK = false
							c.mu.Unlock()
							if nextExp != "" && p.Enabled {
								_ = c.ActivateProviderEntry(p.ID)
							}
						}

						row.Children(func() {
							selBtn := ui.ButtonBase(cUI.Key(rowID)).Grow(1).MinWidth(0).Height(theme.SettingsListRowHeight).
								Gap(theme.Space10).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(p.Name)
							bui.Probe(selBtn, rowID)
							selBtn.Children(func() {
								ui.Box(cUI).Size(20, 20).Shrink(0).Center().Children(func() {
									icons.DrawAnimated(cUI, p.Icon, theme.IconRow, pal.MonoIconColors(p.BrandColor), isExpanded || rowHov)
								})
								bui.FadeText(cUI, p.Name).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
									FontWeight(theme.WeightRegular).TextColor(pal.Text).
									Shrink(1).MinWidth(0)
								showHost := !p.KeyOnly && p.Host != "" && (glassShell || secW >= 380)
								if showHost {
									host := ui.Text(cUI, p.Host).Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
										TextColor(pal.TextSecondary).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
									if glassShell {
										host.Grow(1).Basis(0).MinWidth(0)
									}
								}
								if !glassShell || !showHost {
									ui.Box(cUI).Grow(1).MinWidth(theme.Space4)
								}
							})
							if selBtn.Clicked() {
								toggleExpand()
							}

							ui.Row(cUI).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0).Children(func() {
								c.renderModelManagerTrigger(cUI, pal, true, p.ID, "", "ai-provider-models-"+p.ID)

								chev := icons.ChevronDown
								chevLbl := theme.Tr("展开", "Expand")
								if isExpanded {
									chev = icons.ChevronUp
									chevLbl = theme.Tr("收起", "Collapse")
								}
								chevBtn := ui.ButtonBase(cUI.Key(rowID+"-chev")).Size(theme.HeightChrome, theme.HeightChrome).
									Center().Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(chevLbl + " " + p.Name)
								if glassShell {
									chevBtn.Radius(theme.RadiusPill).Expanded(isExpanded)
									if chevBtn.Hovered() || chevBtn.Pressed() || chevBtn.FocusVisible() {
										bui.GlassControlSurface(chevBtn, chevBtn.Hovered(), chevBtn.Pressed(), isExpanded)
									}
								} else if chevBtn.Hovered() {
									chevBtn.Background(pal.Hover)
								}
								chevBtn.Children(func() {
									icons.DrawAnimated(cUI, chev, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), chevBtn.Hovered() || chevBtn.Pressed())
								})
								if chevBtn.Clicked() {
									toggleExpand()
								}

								on := p.Enabled
								if bui.TogglePill(cUI, toggleID, p.Name, &on, false) {
									if err := c.SetProviderEntryEnabled(p.ID, on); err != nil {
										c.mu.Lock()
										c.settingsExpandedProv = p.ID
										c.settingsTestErr = err.Error()
										c.mu.Unlock()
									}
								}
							})
						})

						if isExpanded {
							c.renderProviderDetailRows(cUI, pal, p, len(provEntries) > 1, testing && (testingProv == "" || testingProv == p.ID), testOK && (testingProv == "" || testingProv == p.ID), testErr, secW)
						}
					})
				}
			})
		}
		if glassShell {
			ui.Column(cUI.Key("ai-provider-section")).FillWidth().MinWidth(0).Children(renderProviders)
		} else {
			bui.SettingsSection(cUI, renderProviders)
		}

		// 2. Local CLI Agents: grouped card + "+ 添加" text action.
		bui.SettingsGroup(cUI, theme.Tr("本机 Agent", "Local Agents"), func() {
			plusIcon := icons.Plus
			addAgBtn := bui.SettingsTextAction(cUI, "ai-add-agent-btn", theme.Tr("添加", "Add"), &plusIcon)
			addAgBtn.Label(theme.Tr("添加 Agent", "Add Agent"))
			if addAgBtn.Clicked() {
				c.openAddAgentModal()
			}
		}, func() {
			ui.Column(cUI.Key("ai-agents-card")).FillWidth().MinWidth(0).Children(func() {
				if len(cliAgents) == 0 {
					bui.SettingsRowFrame(ui.Row(cUI.Key("ai-agents-empty"))).MinHeight(theme.SettingsListRowHeight).
						Justify(ui.SpaceBetween).Children(func() {
						ui.Text(cUI, theme.Tr("尚未添加本机 Agent", "No local agents added")).
							FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						addIc := icons.AiPlus
						empBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
							ID:       "ai-empty-add-agent",
							Label:    theme.Tr("立即添加", "Add Now"),
							Leading:  &addIc,
							Style:    bui.ButtonSecondary,
							Height:   theme.HeightCompact,
							PaddingX: theme.Space10,
						})
						if empBtn.Clicked() {
							c.openAddAgentModal()
						}
					})
					return
				}

				for idx, kind := range cliAgents {
					k := kind
					opt := backends.Adapters[string(k)]
					enabled := isBackendEnabled(backends, k)
					suffix := backendProbeSuffix(k)
					cardID := "ai-backend-card-" + suffix
					toggleID := "ai-backend-toggle-" + suffix
					lbl := strings.TrimSpace(opt.Name)
					if lbl == "" {
						lbl = backendLabel(k)
					}

					c.mu.RLock()
					st, hasSt := c.backendStatuses[k]
					c.mu.RUnlock()
					verTag := formatBackendVersionTag(st, hasSt)
					if verTag == "" && hasSt && st.State == BackendStateMissing {
						verTag = theme.Tr("未检测到 CLI", "CLI not found")
					}

					agItem := ui.Column(cUI.Key("ag-item-" + suffix)).FillWidth().MinWidth(0)
					if idx > 0 && glassShell {
						agItem.BorderWidth(theme.GlassBorderWidth, 0, 0, 0).BorderColor(pal.Glass(false).SettingsRowDivider)
					}
					agItem.Children(func() {
						row := ui.Row(cUI).FillWidth().MinWidth(0).MinHeight(theme.SettingsListRowHeight).
							Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween)
						rowHov := row.Hovered()

						row.Children(func() {
							nameRow := ui.Row(cUI.Key(cardID)).Grow(1).Basis(0).MinWidth(theme.Space24 * 5).Height(theme.SettingsListRowHeight).
								Gap(theme.Space10).AlignItems(ui.Center)
							bui.Probe(nameRow, cardID)
							nameRow.Children(func() {
								ui.Box(cUI).Size(20, 20).Shrink(0).Center().Children(func() {
									icons.Brand(cUI, k, theme.IconRow, pal.Text)
								})
								bui.FadeText(cUI, lbl).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
									FontWeight(theme.WeightRegular).TextColor(pal.Text).
									Shrink(1).MinWidth(0)
								ui.Box(cUI).Grow(1).MinWidth(theme.Space4)
							})

							ui.Row(cUI).Gap(theme.Space6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
								delAg := bui.IconButton(cUI, icons.Trash, bui.IconButtonOptions{
									ID:      "ai-agent-delete-" + suffix,
									Label:   theme.Tr("移除 Agent", "Remove Agent"),
									Tooltip: theme.Tr("移除 Agent", "Remove Agent"),
									Variant: bui.IconPlain,
									Danger:  true,
								}).Shrink(0)
								if !rowHov && !delAg.Hovered() {
									delAg.Opacity(0)
								}
								if delAg.Clicked() {
									if err := c.RemoveAgentEntry(k); err != nil {
										c.mu.Lock()
										c.settingsTestErr = err.Error()
										c.mu.Unlock()
									}
								}

								trailingMetaBadge(cUI, verTag)

								c.renderModelManagerTrigger(cUI, pal, false, "", k, "ai-agent-models-"+suffix)

								on := enabled
								if bui.TogglePill(cUI, toggleID, lbl, &on, false) {
									c.mu.Lock()
									c.settingsFocused = k
									c.mu.Unlock()
									if err := c.SetBackendEnabled(k, on); err != nil {
										c.mu.Lock()
										c.settingsTestErr = err.Error()
										c.mu.Unlock()
									}
								}
							})
						})

						c.renderAgentStatusHint(cUI, pal, k, st, hasSt)
					})
				}
			})
		})

		// Programmatic priority probes for backend promotion.
		ui.Row(cUI).Height(0).Clip().Children(func() {
			for _, kind := range recognized {
				k := kind
				pillID := "ai-priority-pill-" + backendProbeSuffix(k)
				pb := ui.ButtonBase(cUI.Key(pillID)).Size(1, 1).Label(pillID)
				bui.Probe(pb, pillID)
				if pb.Clicked() {
					_ = c.PromoteBackend(k)
				}
			}
		})

		// 3. General Features (`普通功能` -> `标注功能`).
		annotAnchor := c.renderGeneralFeaturesSection(cUI, pal, annotCfg, annotOpen)

		if cfg.Enabled && annotOpen {
			c.renderAnnotationModelPopover(cUI, pal, recognized, backends, annotAnchor)
		}
		if cfg.Enabled && modelMgrOpen {
			c.renderModelManagerPopover(cUI, pal)
		}

		if provModalOpen {
			c.renderAddProviderModal(cUI, pal)
		}
		if agentModalOpen {
			c.renderAddAgentModal(cUI, pal, backends)
		}
	})
}

func backendProbeSuffix(k model.BackendKind) string {
	switch k {
	case model.BackendBuiltin:
		return "Builtin"
	case model.BackendCodex:
		return "Codex"
	case model.BackendClaude:
		return "Claude"
	case model.BackendDsh:
		return "Dsh"
	case model.BackendPi:
		return "Pi"
	case model.BackendAgy:
		return "Agy"
	case model.BackendCursor:
		return "Cursor"
	case model.BackendCopilot:
		return "Copilot"
	case model.BackendOpenCode:
		return "OpenCode"
	case model.BackendCodeBuddy:
		return "CodeBuddy"
	case model.BackendKimi:
		return "Kimi"
	case model.BackendQwen:
		return "Qwen"
	default:
		return string(k)
	}
}

func renderAISettingsField(cUI *ui.Context, pal theme.Palette, label string, stackFields bool, controls func()) {
	labelWidth := theme.SettingsFormLabelWidth
	renderLabel := func() ui.Element {
		return ui.Text(cUI, label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(pal.TextSecondary).SingleLine()
	}
	if theme.GlassShellEnabled() {
		ui.Row(cUI).FillWidth().MinWidth(0).MinHeight(theme.HeightControl).Gap(theme.Space8).
			Wrap().AlignItems(ui.Center).Children(func() {
			renderLabel().MinWidth(labelWidth).Shrink(0)
			ui.Row(cUI).Grow(1).MinWidth(0).Basis(labelWidth * 3).AlignItems(ui.Center).Children(controls)
		})
	} else if stackFields {
		ui.Column(cUI).FillWidth().MinWidth(0).Gap(theme.Space6).Children(func() {
			renderLabel()
			controls()
		})
	} else {
		ui.Row(cUI).FillWidth().MinWidth(0).MinHeight(theme.HeightControl).Gap(theme.Space12).AlignItems(ui.Center).Children(func() {
			renderLabel().Width(labelWidth).Shrink(0).Ellipsis("…")
			controls()
		})
	}
}

func (c *Controller) renderProviderDetailRows(cUI *ui.Context, pal theme.Palette, p ProviderEntry, canDelete, testing, testOK bool, testErr string, secW float32) {
	c.mu.RLock()
	showKey := c.settingsProvShowKey[p.ID] || c.settingsShowKey
	c.mu.RUnlock()

	glassShell := theme.GlassShellEnabled()
	stackFields := secW > 0 && secW < 420
	indentLeft := theme.Space24 + theme.Space6
	if glassShell {
		indentLeft = 0
	} else if stackFields {
		indentLeft = theme.Space16
	}

	detail := ui.Column(cUI.Key("prov-detail-" + p.ID)).FillWidth().MinWidth(0).Gap(theme.Space10)
	if glassShell {
		detail.Padding(theme.Space12, 0, theme.Space10, 0).
			BorderWidth(theme.GlassBorderWidth, 0, 0, 0).BorderColor(pal.Glass(false).SettingsRowDivider)
	} else {
		detail.Padding(theme.Space2, 0, theme.Space16, indentLeft)
	}
	detail.Children(func() {
		resetTestState := func() {
			c.mu.Lock()
			c.settingsTestOK = false
			c.settingsTestErr = ""
			c.mu.Unlock()
		}
		if !p.KeyOnly {
			// Protocol
			protoIdx := 0
			if p.Protocol == model.ProtocolAnthropic {
				protoIdx = 1
			}
			renderProtoControls := func() {
				if bui.SettingsSegmented(cUI, "ai-prov-proto-"+p.ID, &protoIdx, []bui.SegmentOption{
					{ID: "ai-prov-openai-" + p.ID, Label: theme.Tr("OpenAI 协议", "OpenAI")},
					{ID: "ai-prov-claude-" + p.ID, Label: theme.Tr("Claude 协议", "Claude")},
				}) {
					nextProto := model.ProtocolOpenAI
					if protoIdx == 1 {
						nextProto = model.ProtocolAnthropic
					}
					_ = c.UpdateProviderEntry(p.ID, func(prof *model.ProviderProfile) {
						prof.Protocol = nextProto
					})
					resetTestState()
				}
			}
			renderAISettingsField(cUI, pal, theme.Tr("协议类型", "Protocol"), stackFields, renderProtoControls)

			// Base URL
			renderBaseURLInput := func() {
				u := p.BaseURL
				frame, in := bui.TextInput(cUI, &u, bui.TextInputOptions{
					ID:          "ai-settings-baseurl-" + p.ID,
					Placeholder: "https://api.example.com/v1",
					Height:      theme.HeightControl,
				})
				frame.Grow(1).MinWidth(0).FillWidth().Radius(theme.RadiusMD)
				bui.Probe(frame, "ai-settings-baseurl")
				if in.Changed() {
					_ = c.UpdateProviderEntry(p.ID, func(prof *model.ProviderProfile) {
						prof.BaseURL = u
					})
					resetTestState()
				}
			}
			renderAISettingsField(cUI, pal, theme.Tr("接口地址", "Base URL"), stackFields, renderBaseURLInput)
		}

		// API Key
		renderAPIKeyControls := func() {
			ui.Row(cUI).Grow(1).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				k := p.APIKey
				frame, in := bui.TextInput(cUI, &k, bui.TextInputOptions{
					ID:          "ai-settings-apikey-" + p.ID,
					Placeholder: "sk-…",
					Password:    !showKey,
					Height:      theme.HeightControl,
				})
				frame.Grow(1).MinWidth(0).Radius(theme.RadiusMD)
				bui.Probe(frame, "ai-settings-apikey")
				if in.Changed() {
					_ = c.UpdateProviderEntry(p.ID, func(prof *model.ProviderProfile) {
						prof.APIKey = k
					})
					resetTestState()
				}
				toggleLbl := theme.Tr("显示", "Show")
				toggleIc := icons.Eye
				if showKey {
					toggleLbl = theme.Tr("隐藏", "Hide")
					toggleIc = icons.EyeOff
				}
				tBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
					ID:       "ai-toggle-key",
					Label:    toggleLbl,
					Leading:  &toggleIc,
					Style:    bui.ButtonGhost,
					Height:   theme.HeightCompact,
					PaddingX: theme.Space8,
				})
				if tBtn.Clicked() {
					c.mu.Lock()
					if c.settingsProvShowKey == nil {
						c.settingsProvShowKey = make(map[string]bool)
					}
					c.settingsProvShowKey[p.ID] = !showKey
					c.mu.Unlock()
				}
			})
		}
		renderAISettingsField(cUI, pal, theme.Tr("API 密钥", "API Key"), stackFields, renderAPIKeyControls)

		// Delete Provider & Test Connection
		actions := ui.Row(cUI).FillWidth().MinWidth(0).Padding(theme.Space2, 0, 0, 0).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween)
		if glassShell {
			actions.Wrap()
		}
		actions.Children(func() {
			trashIc := icons.Trash
			delBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
				ID:       "ai-provider-delete-" + p.ID,
				Label:    theme.Tr("删除", "Delete"),
				Leading:  &trashIc,
				Style:    bui.ButtonDanger,
				Disabled: !canDelete,
				Height:   theme.HeightCompact,
				PaddingX: theme.Space10,
			})
			if !canDelete {
				bui.Tooltip(cUI, delBtn, theme.Tr("至少保留一个 API 供应商", "Keep at least one API provider"))
			} else if delBtn.Clicked() {
				_ = c.RemoveProviderEntry(p.ID)
			}

			testLabel := theme.Tr("连接测试", "Test Connection")
			testIc := icons.Zap
			testStyle := bui.ButtonSecondary
			testAlwaysDuo := true
			if testing {
				testLabel = theme.Tr("测试中…", "Testing…")
			} else if testOK {
				testLabel = theme.Tr("连接正常", "Connected")
				testIc = icons.Check
				testStyle = bui.ButtonSuccess
				testAlwaysDuo = false
			}
			testBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
				ID:        "ai-test",
				Label:     testLabel,
				Leading:   &testIc,
				AlwaysDuo: testAlwaysDuo,
				Style:     testStyle,
				Disabled:  testing,
				Loading:   testing,
				Height:    theme.HeightCompact,
				PaddingX:  theme.Space10,
			})
			if testBtn.Clicked() && !testing {
				c.runProviderConnectionTestAsync(p.ID)
			}
		})

		if testErr != "" {
			ui.Text(cUI, testErr).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.Danger)
		}
	})
}

// renderAgentStatusHint only shows up when the CLI needs attention (missing,
// signed out, failed); a healthy agent is a single row with nothing to tune.
func (c *Controller) renderAgentStatusHint(cUI *ui.Context, pal theme.Palette, k model.BackendKind, st BackendStatus, hasSt bool) {
	suffix := backendProbeSuffix(k)
	installCmd, loginCmd := AgentDriverGuide(k)

	c.mu.RLock()
	probing := c.settingsAgentProbing[k]
	probeErr := c.settingsAgentProbeErr[k]
	c.mu.RUnlock()

	var text, cmd string
	isErr := false
	if hasSt {
		switch st.State {
		case BackendStateMissing:
			text = theme.Tr("未检测到 CLI，安装后点「重新检测」", "CLI not found; install it, then verify")
			if strings.TrimSpace(st.Message) != "" {
				text = st.Message
			}
			cmd = installCmd
		case BackendStateUnauth:
			text = theme.Tr("CLI 尚未登录，请在终端执行登录", "Not signed in; run sign-in command in terminal")
			if loginCmd == "" && strings.TrimSpace(st.Message) != "" {
				text = st.Message
			}
			cmd = loginCmd
		case BackendStateUnsupported:
			text = strings.TrimSpace(st.Message)
			if text == "" {
				text = theme.Tr("当前 CLI 版本不受支持，请升级后重试", "This CLI version is not supported; please upgrade and try again")
			}
			cmd = installCmd
			isErr = true
		case BackendStateError:
			text = strings.TrimSpace(st.Message)
			if text == "" {
				text = probeErr
			}
			if text == "" {
				text = theme.Tr("CLI 检测失败", "CLI verification failed")
			}
			isErr = true
		}
	}
	if text == "" && probeErr != "" {
		text, isErr = probeErr, true
	}
	if text == "" {
		return
	}
	textCol := pal.TextSecondary
	if isErr {
		textCol = pal.Danger
	}

	ui.Row(cUI.Key("ag-hint-"+suffix)).FillWidth().MinWidth(0).Wrap().
		Padding(0, 0, theme.Space12, theme.Space24+theme.Space6).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Text(cUI, text).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(textCol).Grow(1).MinWidth(120).SingleLine().Ellipsis("…")
		ui.Row(cUI).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if cmd != "" {
				cpIc := icons.Copy
				cpBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
					ID:       "ai-agent-copy-cmd-" + suffix,
					Label:    cmd,
					Leading:  &cpIc,
					Style:    bui.ButtonSecondary,
					Height:   theme.HeightCompact,
					PaddingX: theme.Space10,
				})
				if cpBtn.Clicked() {
					cUI.WriteClipboard(cmd)
				}
			}
			probeLabel := theme.Tr("重新检测", "Verify")
			if probing {
				probeLabel = theme.Tr("检测中…", "Checking…")
			}
			probeIc := icons.Refresh
			reprobeBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
				ID:       "ai-agent-reprobe-" + suffix,
				Label:    probeLabel,
				Leading:  &probeIc,
				Style:    bui.ButtonSecondary,
				Disabled: probing,
				Loading:  probing,
				Height:   theme.HeightCompact,
				PaddingX: theme.Space10,
			})
			if reprobeBtn.Clicked() && !probing {
				c.reprobeSingleBackendAsync(k)
			}
		})
	})
}

func (c *Controller) reprobeSingleBackendAsync(kind model.BackendKind) {
	c.mu.Lock()
	if c.settingsAgentProbing == nil {
		c.settingsAgentProbing = make(map[model.BackendKind]bool)
	}
	if c.settingsAgentProbeOK == nil {
		c.settingsAgentProbeOK = make(map[model.BackendKind]bool)
	}
	if c.settingsAgentProbeErr == nil {
		c.settingsAgentProbeErr = make(map[model.BackendKind]string)
	}
	if c.settingsAgentProbeSeq == nil {
		c.settingsAgentProbeSeq = make(map[model.BackendKind]uint64)
	}
	if c.settingsAgentProbing[kind] {
		c.mu.Unlock()
		return
	}
	c.settingsAgentProbing[kind] = true
	delete(c.settingsAgentProbeOK, kind)
	delete(c.settingsAgentProbeErr, kind)
	c.settingsAgentProbeSeq[kind]++
	seq := c.settingsAgentProbeSeq[kind]
	binPath := c.backendsCfg.Adapters[string(kind)].BinaryPath
	ov, hasOv := c.statusOverrides[kind]
	isMock := c.mockResponder
	c.mu.Unlock()
	c.requestRedraw()

	go func() {
		start := time.Now()
		var st BackendStatus
		if hasOv && strings.TrimSpace(binPath) == "" {
			st = ov
		} else {
			st = ProbeBackendWithPath(kind, binPath)
		}
		if !isMock && !hasOv {
			if rem := 180*time.Millisecond - time.Since(start); rem > 0 {
				time.Sleep(rem)
			}
		}
		refreshModels := false
		c.mu.Lock()
		if c.settingsAgentProbeSeq[kind] != seq {
			c.mu.Unlock()
			return
		}
		c.settingsAgentProbing[kind] = false
		c.backendStatuses[kind] = st
		c.ensureValidSelectionLocked()
		switch st.State {
		case BackendStateReady, BackendStateInstalled:
			c.settingsAgentProbeOK[kind] = true
			delete(c.settingsAgentProbeErr, kind)
			refreshModels = !c.mockResponder
		default:
			c.settingsAgentProbeOK[kind] = false
			msg := strings.TrimSpace(st.Message)
			if msg == "" {
				switch st.State {
				case BackendStateMissing:
					msg = theme.Tr("未检测到可用的 CLI 可执行文件", "CLI executable not found")
				case BackendStateUnauth:
					msg = theme.Tr("CLI 尚未登录，请在终端完成登录", "CLI is not signed in; sign in via terminal")
				case BackendStateUnsupported:
					msg = theme.Tr("当前 CLI 版本不受支持", "This CLI version is not supported")
				default:
					msg = theme.Tr("CLI 检测失败，请检查可执行路径", "CLI verification failed; check the executable path")
				}
			}
			c.settingsAgentProbeErr[kind] = msg
		}
		c.mu.Unlock()
		if refreshModels {
			c.refreshModelsAsync(kind)
		}
		c.requestRedraw()
	}()
}

func (c *Controller) openAddProviderModal() {
	c.mu.Lock()
	c.modelMgrOpen = false
	c.addProvModalOpen = true
	c.addProvPreset = "openai"
	c.addProvName = theme.Tr("OpenAI 兼容", "OpenAI Compatible")
	c.addProvProto = model.ProtocolOpenAI
	c.addProvBaseURL = "https://api.openai.com/v1"
	c.addProvAPIKey = ""
	c.addProvShowKey = false
	c.addProvTesting = false
	c.addProvTestOK = false
	c.addProvTestErr = ""
	c.mu.Unlock()
	c.requestRedraw()
}

func (c *Controller) renderAddProviderModal(cUI *ui.Context, pal theme.Palette) {
	c.mu.RLock()
	open := c.addProvModalOpen
	selPreset := c.addProvPreset
	draftName := c.addProvName
	draftProto := c.addProvProto
	draftURL := c.addProvBaseURL
	draftKey := c.addProvAPIKey
	showKey := c.addProvShowKey
	testing := c.addProvTesting
	testOK := c.addProvTestOK
	testErr := c.addProvTestErr
	c.mu.RUnlock()

	if !open {
		return
	}

	modalOpen := open
	title := theme.Tr("添加供应商", "Add Provider")
	ais := pal.AISurface()

	bui.Dialog(cUI, "ai-add-provider-modal", title, &modalOpen, bui.ModalLayout{
		Width:     436,
		MaxHeight: 540,
		Centered:  true,
	}, func() {
		ui.Column(cUI).FillWidth().MinWidth(0).Padding(18, 20).Gap(14).Children(func() {
			// Header
			ui.Row(cUI).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Text(cUI, title).FontSize(theme.FontTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine()
				closeBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
					ID:      "ai-add-provider-close",
					Label:   theme.Tr("关闭", "Close"),
					Variant: bui.IconPlain,
				})
				if closeBtn.Clicked() {
					modalOpen = false
				}
			})

			// Exact 3 provider capsules: DeepSeek / OpenAI 兼容 / Claude 协议
			ui.Row(cUI).FillWidth().MinWidth(0).Wrap().Gap(theme.Space4).Children(func() {
				for _, preset := range providerPresets {
					pr := preset
					isSel := selPreset == pr.ID
					lbl := theme.Tr(pr.Zh, pr.En)
					chipID := "ai-preset-" + pr.ID
					chip := ui.ButtonBase(cUI.Key(chipID)).Grow(1).MinWidth(108).Height(theme.HeightCompact).PaddingX(theme.Space10).Gap(theme.Space6).
						AlignItems(ui.Center).Justify(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(lbl)
					hov := chip.Hovered()
					prs := chip.Pressed()
					bg := ui.Transparent
					bd := ui.Transparent
					if isSel {
						bg = pal.Selected
					} else if prs {
						bg = ais.SelectedBG
					} else if hov {
						bg = ais.HoverBG
					}
					bui.AnimateSurfaceColors(chip, bg, bd, true)
					bui.TactileCard(chip, hov, prs, isSel, false)
					bui.Probe(chip, chipID)
					chip.Children(func() {
						col := pal.TextSecondary
						if isSel || hov || prs {
							col = pal.Text
						}
						icons.DrawAnimated(cUI, pr.Icon, 14, pal.MonoIconColors(pr.BrandColor), hov || prs)
						ui.Text(cUI, lbl).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(col).SingleLine()
					})
					if chip.Clicked() {
						c.mu.Lock()
						c.addProvPreset = pr.ID
						c.addProvName = theme.Tr(pr.Zh, pr.En)
						c.addProvProto = pr.Protocol
						c.addProvBaseURL = pr.BaseURL
						c.addProvTestOK = false
						c.addProvTestErr = ""
						c.mu.Unlock()
					}
				}
			})

			// Stacked full-width fields
			selManaged := managedProviderPreset(selPreset) != nil
			ui.Column(cUI).FillWidth().MinWidth(0).Gap(10).Children(func() {
				if !selManaged {
					ui.Column(cUI.Key("ai-add-provider-name-col")).FillWidth().MinWidth(0).Gap(5).Children(func() {
						ui.Text(cUI, theme.Tr("名称", "Name")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
						nm := draftName
						nmFrame, nmIn := bui.TextInput(cUI, &nm, bui.TextInputOptions{
							ID:          "ai-add-provider-name",
							Placeholder: theme.Tr("例如 DeepSeek / 自定义中转", "e.g. DeepSeek / Custom Endpoint"),
							Height:      theme.HeightControl,
						})
						nmFrame.FillWidth().MinWidth(0).Radius(theme.RadiusMD)
						if nmIn.Changed() {
							c.mu.Lock()
							c.addProvName = nm
							c.mu.Unlock()
						}
					})

					ui.Column(cUI.Key("ai-add-provider-url-col")).FillWidth().MinWidth(0).Gap(5).Children(func() {
						ui.Text(cUI, theme.Tr("接口地址", "Base URL")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
						u := draftURL
						uFrame, uIn := bui.TextInput(cUI, &u, bui.TextInputOptions{
							ID:          "ai-add-provider-baseurl",
							Placeholder: "https://api.example.com/v1",
							Height:      theme.HeightControl,
						})
						uFrame.FillWidth().MinWidth(0).Radius(theme.RadiusMD)
						if uIn.Changed() {
							c.mu.Lock()
							c.addProvBaseURL = u
							c.addProvTestOK = false
							c.addProvTestErr = ""
							c.mu.Unlock()
						}
					})
				}

				ui.Column(cUI.Key("ai-add-provider-apikey-col")).FillWidth().MinWidth(0).Gap(5).Children(func() {
					ui.Text(cUI, theme.Tr("API 密钥", "API Key")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
					ui.Row(cUI).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						k := draftKey
						kFrame, kIn := bui.TextInput(cUI, &k, bui.TextInputOptions{
							ID:          "ai-add-provider-apikey",
							Placeholder: "sk-…",
							Password:    !showKey,
							Height:      theme.HeightControl,
						})
						kFrame.Grow(1).MinWidth(0).Radius(theme.RadiusMD)
						if kIn.Changed() {
							c.mu.Lock()
							c.addProvAPIKey = k
							c.addProvTestOK = false
							c.addProvTestErr = ""
							c.mu.Unlock()
						}
						lbl := theme.Tr("显示", "Show")
						visIc := icons.Eye
						if showKey {
							lbl = theme.Tr("隐藏", "Hide")
							visIc = icons.EyeOff
						}
						visBtn := bui.ActionButton(cUI, "ai-add-toggle-key", lbl, &visIc, bui.ButtonSecondary, false)
						if visBtn.Clicked() {
							c.mu.Lock()
							c.addProvShowKey = !showKey
							c.mu.Unlock()
						}
					})
				})
			})

			if testErr != "" {
				ui.Box(cUI.Key("ai-add-provider-test-err")).FillWidth().MinWidth(0).Padding(theme.Space8, theme.Space12).Radius(theme.RadiusMD).
					Background(pal.DangerSurface).Children(func() {
					ui.Text(cUI, testErr).FontSize(theme.FontBody).TextColor(pal.Danger)
				})
			}

			// Footer actions
			ui.Row(cUI.Key("ai-add-provider-footer")).FillWidth().MinWidth(0).Wrap().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				tLbl := theme.Tr("连接测试", "Test")
				tIcon := icons.Zap
				tStyle := bui.ButtonSecondary
				tAlwaysDuo := true
				if testing {
					tLbl = theme.Tr("测试中…", "Testing…")
				} else if testOK {
					tLbl = theme.Tr("连接正常", "Connected")
					tIcon = icons.Check
					tStyle = bui.ButtonSuccess
					tAlwaysDuo = false
				}
				tBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
					ID:        "ai-add-provider-test",
					Label:     tLbl,
					Leading:   &tIcon,
					AlwaysDuo: tAlwaysDuo,
					Style:     tStyle,
					Disabled:  testing,
					Loading:   testing,
				})
				if tBtn.Clicked() && !testing {
					c.runAddDraftConnectionTestAsync()
				}

				ui.Row(cUI).Gap(8).AlignItems(ui.Center).Children(func() {
					cancelBtn := bui.BtnCancel(cUI, "ai-add-provider-cancel", bui.PresetOptions{})
					if cancelBtn.Clicked() {
						modalOpen = false
					}
					subIc := icons.Check
					submitBtn := bui.ActionButton(cUI, "ai-add-provider-submit", theme.Tr("添加并启用", "Add & Enable"), &subIc, bui.ButtonPrimary, false)
					if submitBtn.Clicked() {
						if !selManaged && strings.TrimSpace(draftURL) == "" {
							c.mu.Lock()
							c.addProvTestErr = theme.Tr("请填写接口地址", "Please enter a Base URL")
							c.mu.Unlock()
						} else if _, err := c.AddProviderEntry(selPreset, draftName, draftProto, draftURL, draftKey); err != nil {
							c.mu.Lock()
							c.addProvTestErr = err.Error()
							c.mu.Unlock()
						} else {
							modalOpen = false
						}
					}
				})
			})
		})
	})

	if !modalOpen {
		c.mu.Lock()
		c.addProvModalOpen = false
		c.mu.Unlock()
	}
}

func (c *Controller) openAddAgentModal() {
	c.mu.Lock()
	c.modelMgrOpen = false
	pick := model.BackendCodex
	for _, k := range c.detectedCLIAgentsLocked() {
		if !c.backendsCfg.Adapters[string(k)].Added {
			pick = k
			break
		}
	}
	opt := c.backendsCfg.Adapters[string(pick)]
	nm := strings.TrimSpace(opt.Name)
	if nm == "" {
		nm = backendLabel(pick)
	}
	st, hasSt := c.backendStatuses[pick]
	if ov, hasOv := c.statusOverrides[pick]; hasOv {
		st, hasSt = ov, true
	}
	c.addAgentModalOpen = true
	c.addAgentStep = 1
	c.addAgentKind = pick
	c.addAgentName = nm
	c.addAgentProbing = false
	c.addAgentStatus = st
	c.addAgentHasStatus = hasSt
	c.addAgentCopiedCmd = ""
	c.addAgentErr = ""
	c.addAgentShowAll = false
	c.addAgentScroll = ui.ScrollState{}
	shouldProbe := !c.mockResponder
	c.mu.Unlock()

	if shouldProbe {
		c.probeAllBackendsAsync()
	}
	c.requestRedraw()
}

func (c *Controller) runAddAgentProbeAsync() {
	c.mu.Lock()
	if c.addAgentProbing {
		c.mu.Unlock()
		return
	}
	kind := c.addAgentKind
	binPath := c.backendsCfg.Adapters[string(kind)].BinaryPath
	ov, hasOv := c.statusOverrides[kind]
	c.addAgentProbing = true
	c.addAgentErr = ""
	c.mu.Unlock()
	c.requestRedraw()

	go func() {
		var st BackendStatus
		if hasOv && strings.TrimSpace(binPath) == "" {
			st = ov
		} else {
			st = ProbeBackendWithPath(kind, binPath)
		}
		c.mu.Lock()
		c.addAgentProbing = false
		if c.addAgentKind == kind {
			c.addAgentStatus = st
			c.addAgentHasStatus = true
			// A mistyped draft path says nothing about the installed CLI.
			if st.State != BackendStateMissing || strings.TrimSpace(binPath) == "" {
				c.backendStatuses[kind] = st
			}
		}
		c.mu.Unlock()
		c.requestRedraw()
	}()
}

func (c *Controller) renderAddAgentModal(cUI *ui.Context, pal theme.Palette, backends model.AIBackendsConfig) {
	c.mu.RLock()
	open := c.addAgentModalOpen
	step := c.addAgentStep
	selKind := c.addAgentKind
	draftName := c.addAgentName
	probing := c.addAgentProbing
	curStatus := c.addAgentStatus
	hasCurStatus := c.addAgentHasStatus
	copiedCmd := c.addAgentCopiedCmd
	errMsg := c.addAgentErr
	showAll := c.addAgentShowAll
	isMock := c.mockResponder
	if !hasCurStatus {
		if st, ok := c.backendStatuses[selKind]; ok {
			curStatus, hasCurStatus = st, true
		} else if ov, ok := c.statusOverrides[selKind]; ok {
			curStatus, hasCurStatus = ov, true
		}
	}
	var detectedDrivers, undetectedDrivers []model.BackendKind
	if open && step <= 1 {
		for _, k := range model.AllBackends {
			if k == model.BackendBuiltin {
				continue
			}
			if c.isCLIDetectedLocked(k) {
				detectedDrivers = append(detectedDrivers, k)
			} else {
				undetectedDrivers = append(undetectedDrivers, k)
			}
		}
	}
	statuses := make(map[model.BackendKind]BackendStatus, len(c.backendStatuses)+len(c.statusOverrides))
	for k, v := range c.backendStatuses {
		statuses[k] = v
	}
	for k, v := range c.statusOverrides {
		statuses[k] = v
	}
	_, hasSelOverride := c.statusOverrides[selKind]
	c.mu.RUnlock()

	if !open {
		return
	}
	if step < 1 {
		step = 1
	}

	modalOpen := open
	title := theme.Tr("添加本机 Agent", "Add Local Agent")
	ais := pal.AISurface()

	bui.Dialog(cUI, "ai-add-agent-modal", title, &modalOpen, bui.ModalLayout{
		Width:     440,
		MaxHeight: 580,
		Centered:  true,
	}, func() {
		ui.Column(cUI).FillWidth().MinWidth(0).Padding(18, 20).Gap(14).Children(func() {
			// Step 1: T3 Code style Agent Catalog picker -> clicking any row advances to Step 2 configuration.
			if step == 1 {
				ui.Row(cUI).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
					ui.Text(cUI, title).FontSize(theme.FontTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine()
					closeBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
						ID:      "ai-add-agent-close",
						Label:   theme.Tr("关闭", "Close"),
						Variant: bui.IconPlain,
					})
					if closeBtn.Clicked() {
						modalOpen = false
					}
				})

				if len(detectedDrivers) == 0 {
					ui.Column(cUI.Key("ai-agent-none")).FillWidth().MinWidth(0).Padding(theme.Space10, theme.Space12).Gap(theme.Space4).
						Radius(theme.RadiusMD).Background(ais.RailBG).Children(func() {
						ui.Text(cUI, theme.Tr("未检测到本机 CLI Agent", "No local CLI agents detected")).
							FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text)
						ui.Text(cUI, theme.Tr("Block 通过命令行版（CLI）接入，不含桌面客户端；选择下方工具可查看安装命令。", "Block connects to CLI tools (not desktop apps). Pick an agent below to view its install command.")).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
					})
				}

				drivers := detectedDrivers
				if len(detectedDrivers) == 0 || showAll {
					drivers = make([]model.BackendKind, 0, len(detectedDrivers)+len(undetectedDrivers))
					drivers = append(drivers, detectedDrivers...)
					drivers = append(drivers, undetectedDrivers...)
				}

				listMaxH := float32(360)
				if len(detectedDrivers) == 0 {
					listMaxH = 300
				}
				bui.Scroll(cUI.Key("ai-add-agent-step1-scroll"), &c.addAgentScroll).FillWidth().MaxHeight(listMaxH).Children(func() {
					step1Card := ui.Column(cUI.Key("ai-add-agent-step1")).FillWidth().MinWidth(0).Clip()
					if theme.GlassShellEnabled() {
						bui.GroupCardSurface(step1Card)
					} else {
						step1Card.Radius(theme.RadiusLG).Background(pal.Card)
					}
					step1Card.Children(func() {
						for _, drv := range drivers {
							k := drv
							suffix := backendProbeSuffix(k)
							alreadyAdded := backends.Adapters[string(k)].Added
							lbl := backendLabel(k)
							rowID := "ai-agent-driver-" + suffix

							st, hasSt := statuses[k]
							badge := ""
							if alreadyAdded {
								badge = theme.Tr("已添加", "Added")
							} else if hasSt {
								switch st.State {
								case BackendStateReady, BackendStateInstalled:
									ver := formatBackendVersionTag(st, true)
									if ver != "" {
										badge = ver
									} else {
										badge = theme.Tr("已就绪", "Ready")
									}
								case BackendStateUnauth:
									badge = theme.Tr("未登录", "Sign in")
								case BackendStateError:
									badge = theme.Tr("需检查", "Check")
								case BackendStateMissing:
									badge = theme.Tr("未安装", "Not installed")
								}
							} else if _, ok := resolveAutoCLIBinary(string(k)); ok {
								badge = theme.Tr("已安装", "Installed")
							} else {
								badge = theme.Tr("未安装", "Not installed")
							}

							btn := ui.ButtonBase(cUI.Key(rowID)).FillWidth().MinWidth(0).Height(40).PaddingX(14).Gap(10).
								AlignItems(ui.Center).Justify(ui.SpaceBetween).Cursor(ui.CursorPointer).Label(lbl)
							hov := btn.Hovered()
							prs := btn.Pressed()
							bg := ui.Transparent
							if prs {
								bg = ais.SelectedBG
							} else if hov {
								bg = pal.Hover
							}
							bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
							bui.Probe(btn, rowID)
							btn.Children(func() {
								ui.Row(cUI).Gap(10).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(theme.Space24 * 5).Children(func() {
									ui.Box(cUI).Size(28, 28).Shrink(0).Center().Radius(theme.RadiusSM).
										Background(ais.CapsuleBG).Children(func() {
										icons.Brand(cUI, k, 16, pal.Text)
									})
									bui.FadeText(cUI, lbl).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).
										Grow(1).MinWidth(0)
								})

								ui.Row(cUI).Gap(8).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
									trailingMetaBadge(cUI, badge)
									ui.Box(cUI).Shrink(0).Center().Children(func() {
										icons.DrawAnimated(cUI, icons.ChevronRight, 14, pal.DuoIconColors(pal.TextSecondary), hov || prs)
									})
								})
							})
							if btn.Clicked() {
								opt := backends.Adapters[string(k)]
								nm := strings.TrimSpace(opt.Name)
								if nm == "" {
									nm = backendLabel(k)
								}
								c.mu.Lock()
								c.addAgentKind = k
								c.addAgentStep = 2
								c.addAgentName = nm
								c.addAgentStatus = statuses[k]
								_, c.addAgentHasStatus = statuses[k]
								c.addAgentCopiedCmd = ""
								c.addAgentErr = ""
								shouldProbe := !c.mockResponder
								c.mu.Unlock()
								if shouldProbe {
									c.runAddAgentProbeAsync()
								}
							}
						}
					})
				})

				ui.Row(cUI).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
					ui.Row(cUI).Gap(8).AlignItems(ui.Center).Children(func() {
						rescanIc := icons.Refresh
						rescanBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
							ID:       "ai-add-agent-rescan",
							Label:    theme.Tr("重新扫描", "Rescan"),
							Leading:  &rescanIc,
							Style:    bui.ButtonSecondary,
							Height:   theme.HeightCompact,
							PaddingX: theme.Space10,
						})
						if rescanBtn.Clicked() && !isMock {
							c.probeAllBackendsAsync()
						}
						if len(detectedDrivers) > 0 && len(undetectedDrivers) > 0 {
							toggleLbl := theme.Tr("查看全部支持", "Show All")
							if showAll {
								toggleLbl = theme.Tr("仅看已检测", "Detected Only")
							}
							toggleBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
								ID:       "ai-add-agent-toggle-all",
								Label:    toggleLbl,
								Style:    bui.ButtonSecondary,
								Height:   theme.HeightCompact,
								PaddingX: theme.Space10,
							})
							if toggleBtn.Clicked() {
								c.mu.Lock()
								c.addAgentShowAll = !c.addAgentShowAll
								c.mu.Unlock()
							}
						}
					})
					cancelBtn := bui.BtnCancel(cUI, "ai-add-agent-cancel", bui.PresetOptions{})
					if cancelBtn.Clicked() {
						modalOpen = false
					}
				})
				return
			}

			// Step 2: environment check + display name
			ui.Row(cUI).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Row(cUI).Gap(8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					backBtn := bui.IconButton(cUI, icons.ChevronLeft, bui.IconButtonOptions{
						ID:      "ai-add-agent-back",
						Label:   theme.Tr("返回选择", "Back"),
						Tooltip: theme.Tr("返回上一步", "Back"),
						Variant: bui.IconPlain,
					})
					if backBtn.Clicked() {
						c.mu.Lock()
						c.addAgentStep = 1
						c.addAgentErr = ""
						c.mu.Unlock()
					}
					icons.Brand(cUI, selKind, 18, pal.Text)
					bui.FadeText(cUI, backendLabel(selKind)).FontSize(theme.FontTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).Grow(1).MinWidth(0)
				})
				closeBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
					ID:      "ai-add-agent-close",
					Label:   theme.Tr("关闭", "Close"),
					Variant: bui.IconPlain,
				})
				if closeBtn.Clicked() {
					modalOpen = false
				}
			})

			autoBin, hasAutoBin := resolveAutoCLIBinary(string(selKind))
			installCmd, loginCmd := AgentDriverGuide(selKind)
			ui.Column(cUI).FillWidth().MinWidth(0).Padding(10, 12).Gap(8).Radius(theme.RadiusMD).
				Background(ais.RailBG).Children(func() {
				statusLine := theme.Tr("正在检测本机 CLI 环境…", "Checking local CLI environment…")
				var actionCmd, tag, binPath string
				if probing {
					statusLine = theme.Tr("正在检测可执行文件与登录状态…", "Verifying binary and login status…")
				} else if hasCurStatus {
					ver := formatBackendVersionTag(curStatus, true)
					switch curStatus.State {
					case BackendStateReady, BackendStateInstalled:
						statusLine = theme.Tr("已检测到可用 CLI", "CLI detected and ready")
						tag = ver
					case BackendStateUnauth:
						statusLine = theme.Tr("已检测到 CLI，请先在终端完成登录", "CLI installed; sign in via terminal")
						if loginCmd == "" && curStatus.Message != "" {
							statusLine = curStatus.Message
						}
						tag = theme.Tr("未登录", "Sign in")
						actionCmd = loginCmd
					case BackendStateUnsupported:
						statusLine = curStatus.Message
						actionCmd = installCmd
					case BackendStateError:
						if strings.TrimSpace(curStatus.Message) != "" {
							statusLine = curStatus.Message
						} else {
							statusLine = theme.Tr("CLI 检测失败，请检查安装状态或可执行路径", "CLI verification failed; check installation or path")
						}
						tag = theme.Tr("检测失败", "Failed")
						actionCmd = installCmd
					default:
						if strings.TrimSpace(curStatus.Message) != "" {
							statusLine = curStatus.Message
						} else {
							statusLine = theme.Tr("未在系统 PATH 中检测到可执行文件", "CLI not found in system PATH")
						}
						if curStatus.State == BackendStateMissing {
							tag = theme.Tr("未安装", "Missing")
						}
						actionCmd = installCmd
					}
				} else if hasAutoBin {
					statusLine = theme.Tr("已定位可执行文件", "Located binary")
					binPath = autoBin
				} else {
					statusLine = theme.Tr("未在系统 PATH 中检测到可执行文件", "CLI not found in system PATH")
					tag = theme.Tr("未安装", "Missing")
					actionCmd = installCmd
				}

				ui.Row(cUI).FillWidth().MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ic := icons.HelpCircle
					icCol := pal.TextSecondary
					if hasCurStatus && (curStatus.State == BackendStateReady || curStatus.State == BackendStateInstalled) {
						ic = icons.Check
						icCol = pal.Accent
					}
					if binPath != "" {
						ui.Row(cUI).Gap(theme.Space8).AlignItems(ui.Center).Shrink(0).Children(func() {
							icons.Draw(cUI, ic, 15, pal.DuoIconColors(icCol))
							ui.Text(cUI, statusLine).FontSize(theme.FontBody).TextColor(pal.Text).SingleLine()
						})
						pathText := ui.Text(cUI, binPath).Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
							TextColor(pal.TextSecondary).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
						bui.Tooltip(cUI, pathText, binPath)
					} else {
						ui.Row(cUI).Gap(theme.Space8).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(theme.Space24 * 5).Children(func() {
							icons.Draw(cUI, ic, 15, pal.DuoIconColors(icCol))
							ui.Text(cUI, statusLine).FontSize(theme.FontBody).TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
						trailingMetaBadge(cUI, tag)
					}
				})

				if actionCmd != "" {
					cmdRow := ui.Row(cUI).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).
						Padding(6, 10)
					if theme.GlassShellEnabled() {
						g := pal.Glass(false)
						cmdRow.Radius(theme.RadiusListG).Background(g.ControlBG).Border(1, g.ControlBorder)
					} else {
						cmdRow.Radius(theme.RadiusSM).Background(pal.Card)
					}
					cmdRow.Children(func() {
						ui.Text(cUI, actionCmd).Font("monospace").FontSize(theme.FontSmall).TextColor(pal.TextSecondary).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
						cpLbl := theme.Tr("复制", "Copy")
						cpIc := icons.Copy
						if copiedCmd == actionCmd {
							cpLbl = theme.Tr("已复制", "Copied")
							cpIc = icons.Check
						}
						cpBtn := bui.ActionButton(cUI, "ai-add-agent-copy-cmd", cpLbl, &cpIc, bui.ButtonSecondary, false)
						if cpBtn.Clicked() {
							cUI.WriteClipboard(actionCmd)
							c.mu.Lock()
							c.addAgentCopiedCmd = actionCmd
							c.mu.Unlock()
						}
					})
				}
			})

			ui.Column(cUI).FillWidth().MinWidth(0).Gap(10).Children(func() {
				ui.Column(cUI.Key("ai-add-agent-name-col")).FillWidth().MinWidth(0).Gap(5).Children(func() {
					ui.Text(cUI, theme.Tr("显示名称", "Display Name")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
					nm := draftName
					nmFrame, nmIn := bui.TextInput(cUI, &nm, bui.TextInputOptions{
						ID:          "ai-add-agent-name",
						Placeholder: backendLabel(selKind),
						Height:      theme.HeightControl,
					})
					nmFrame.FillWidth().MinWidth(0).Radius(theme.RadiusMD)
					if nmIn.Changed() {
						c.mu.Lock()
						c.addAgentName = nm
						c.mu.Unlock()
					}
				})

			})

			if errMsg != "" {
				ui.Box(cUI.Key("ai-add-agent-err")).FillWidth().MinWidth(0).Padding(8, 12).Radius(theme.RadiusMD).
					Background(pal.DangerSurface).Children(func() {
					ui.Text(cUI, errMsg).FontSize(theme.FontBody).TextColor(pal.Danger)
				})
			}

			ui.Row(cUI.Key("ai-add-agent-footer")).FillWidth().MinWidth(0).Wrap().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				reLbl := theme.Tr("重新检测", "Verify")
				if probing {
					reLbl = theme.Tr("检测中…", "Checking…")
				}
				reIc := icons.Refresh
				reBtn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
					ID:       "ai-add-agent-probe",
					Label:    reLbl,
					Leading:  &reIc,
					Style:    bui.ButtonSecondary,
					Disabled: probing,
					Loading:  probing,
				})
				if reBtn.Clicked() && !probing {
					c.runAddAgentProbeAsync()
				}

				ui.Row(cUI).Gap(8).AlignItems(ui.Center).Children(func() {
					backIc := icons.ArrowLeft
					backBtn := bui.ActionButton(cUI, "ai-add-agent-step1-btn", theme.Tr("上一步", "Back"), &backIc, bui.ButtonSecondary, false)
					if backBtn.Clicked() {
						c.mu.Lock()
						c.addAgentStep = 1
						c.addAgentErr = ""
						c.mu.Unlock()
					}
					subLbl := theme.Tr("添加并启用", "Add & Enable")
					if backends.Adapters[string(selKind)].Added {
						subLbl = theme.Tr("保存配置", "Save")
					}
					subIc := icons.Check
					submitBtn := bui.ActionButton(cUI, "ai-add-agent-submit", subLbl, &subIc, bui.ButtonPrimary, false)
					if submitBtn.Clicked() {
						hasCustomBin := strings.TrimSpace(backends.Adapters[string(selKind)].BinaryPath) != ""
						if !isMock && !hasSelOverride && !hasAutoBin && !hasCustomBin && (!hasCurStatus || curStatus.State == BackendStateMissing) {
							c.mu.Lock()
							c.addAgentErr = theme.Tr("未检测到 CLI，请先执行上方安装命令，再点「重新检测」", "CLI not found; run the install command above, then click Verify")
							c.mu.Unlock()
							return
						}
						if err := c.AddAgentEntry(selKind, draftName); err != nil {
							c.mu.Lock()
							c.addAgentErr = err.Error()
							c.mu.Unlock()
						} else {
							modalOpen = false
						}
					}
				})
			})
		})
	})

	if !modalOpen {
		c.mu.Lock()
		c.addAgentModalOpen = false
		c.mu.Unlock()
	}
}

func (c *Controller) renderGeneralFeaturesSection(cUI *ui.Context, pal theme.Palette, annotCfg model.AnnotationConfig, annotOpen bool) ui.Element {
	c.mu.Lock()
	changed, needRefresh := c.ensureValidAnnotationConfigLocked()
	annotCfg = c.annotCfg
	kind := annotCfg.Backend
	if kind == "" {
		kind = model.BackendBuiltin
	}
	lbl := c.modelLabelLocked(kind, strings.TrimSpace(annotCfg.Model))
	tipGroup, tipModel := c.modelLabelPartsLocked(kind, strings.TrimSpace(annotCfg.Model))
	_, effAnnotThinking := c.modelThinkingStateLocked(kind, strings.TrimSpace(annotCfg.Model), annotCfg.Thinking)
	errTargetKind := kind
	if annotOpen && c.annotMenuBackend != "" {
		errTargetKind = c.annotMenuBackend
	}
	annotModelStatus := c.modelStatus[errTargetKind]
	canRefresh := needRefresh != "" && c.providerCfg.Enabled && !c.mockResponder && (changed || c.modelStatus[needRefresh] == "")
	c.mu.Unlock()
	if canRefresh {
		c.refreshAnnotationModelsAsync(needRefresh)
	}
	if lbl == "" {
		lbl = backendLabel(kind)
	}
	thinkLbl := thinkingDisplayLabel(effAnnotThinking)
	if tipModel == "" {
		tipModel = lbl
	}
	annotErr := strings.TrimPrefix(annotModelStatus, "error:")
	if annotErr == annotModelStatus {
		annotErr = ""
	}

	var trigAnchor ui.Element
	bui.SettingsGroup(cUI, theme.Tr("模型设置", "Models"), nil, func() {

		bui.SettingsRow(cUI, theme.Tr("默认模型", "Default Model"), func() {
			glassShell := theme.GlassShellEnabled()
			trigH := theme.HeightControl
			trigRad := theme.RadiusMD
			if glassShell {
				trigH = theme.HeightCompact
				trigRad = theme.RadiusPill
			}
			trig := ui.ButtonBase(cUI.Key("annotation-model-trigger")).Height(trigH).PaddingX(theme.Space12).Gap(theme.Space8).
				MaxWidth(360).Shrink(1).MinWidth(0).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Radius(trigRad).Cursor(ui.CursorPointer).
				Label(lbl)
			bui.RichTooltip(cUI, trig, bui.TooltipSpec{
				Placement: bui.TooltipAbove,
				Rows: []bui.TooltipRow{
					{
						LeadingBadge: tipGroup,
						Trigger:      tipModel,
						Badge:        thinkLbl,
						BadgeTone:    bui.TooltipToneAccent,
					},
				},
			})
			trigAnchor = trig
			ais := pal.AISurface()
			hovered := trig.Hovered()
			pressed := trig.Pressed()
			if glassShell {
				bui.GlassControlSurface(trig, hovered, pressed, annotOpen).Radius(theme.RadiusPill)
			} else {
				bg := ais.CapsuleBG
				if annotOpen {
					bg = settingsSelectedSurface(pal)
				} else if pressed {
					bg = ais.SelectedBG
				} else if hovered {
					bg = ais.HoverBG
				}
				bui.AnimateSurfaceColors(trig, bg, ui.Transparent, false)
			}
			bui.TactileCard(trig, hovered, pressed, false, false)
			trig.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				c.mu.Lock()
				c.annotMenuTriggerBox = r
				c.mu.Unlock()
				bui.RecordBounds("annotation-model-trigger", r)
			})
			trig.Children(func() {
				ui.Row(cUI).Gap(theme.Space8).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
					icons.Brand(cUI, kind, theme.IconAction, pal.Text)
					ui.Text(cUI, lbl).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
				})
				ui.Row(cUI).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0).Children(func() {
					trailingMetaBadge(cUI, thinkLbl)
					chev := icons.ChevronDown
					if annotOpen {
						chev = icons.ChevronUp
					}
					icons.DrawAnimated(cUI, chev, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), hovered || pressed || annotOpen)
				})
			})
			if trig.Clicked() {
				c.mu.Lock()
				c.annotMenuOpen = !c.annotMenuOpen
				nextOpen := c.annotMenuOpen
				if nextOpen {
					c.modelMgrOpen = false
					c.annotMenuSearch = ""
					_, _ = c.ensureValidAnnotationConfigLocked()
					if c.annotCfg.Backend != "" {
						c.annotMenuBackend = c.annotCfg.Backend
					} else {
						c.annotMenuBackend = c.latestAvailableBackendLocked()
					}
				}
				targetKind := c.annotMenuBackend
				c.mu.Unlock()
				if nextOpen {
					c.refreshAnnotationModelsAsync(targetKind)
				}
			}
		})

		if annotErr != "" {
			ui.Text(cUI, annotErr).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
		}

		c.renderDeepAISettingRow(cUI)
	})
	return trigAnchor
}

func (c *Controller) renderAnnotationModelPopover(cUI *ui.Context, pal theme.Palette, recognized []model.BackendKind, backends model.AIBackendsConfig, anchor ui.Element) {
	c.mu.RLock()
	trigger := c.annotMenuTriggerBox
	activeKind := c.annotMenuBackend
	annotCfg := c.annotCfg
	query := strings.TrimSpace(c.annotMenuSearch)
	configuredOrder := c.configuredBackendsLocked()
	normPrimary := normalizeProviderConfig(c.providerCfg).Provider
	if activeKind == "" || !slices.Contains(configuredOrder, activeKind) {
		if slices.Contains(configuredOrder, annotCfg.Backend) {
			activeKind = annotCfg.Backend
		} else if len(configuredOrder) > 0 {
			activeKind = configuredOrder[0]
		} else {
			activeKind = model.BackendBuiltin
		}
	}
	choices := c.visibleModelsLocked(activeKind)
	status := c.modelStatus[activeKind]
	annotThinkModel := ""
	if activeKind == annotCfg.Backend {
		annotThinkModel = strings.TrimSpace(annotCfg.Model)
	} else if len(choices) > 0 {
		annotThinkModel = choices[0].Value
	}
	annotThinkLevels, effAnnotThinking := c.modelThinkingStateLocked(activeKind, annotThinkModel, annotCfg.Thinking)
	c.mu.RUnlock()
	_ = recognized
	_ = backends

	winW, winH := cUI.Size()
	if winW <= 0 {
		winW = 1100
	}
	if winH <= 0 {
		winH = 760
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: max(winW-220, 16), Y: max(winH-120, 80), W: 180, H: 34}
	}

	isMultiBackend := len(configuredOrder) > 1
	popW := min(float32(316), max(winW-16, 260))
	if isMultiBackend {
		popW = min(float32(364), max(winW-16, 260))
	}
	showLeftRail := isMultiBackend && popW >= 340
	targetH := float32(296)
	spec := bui.PlaceAbove(trigger).WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	maxH := bui.MaxHeightForSpec(spec, winW, winH, targetH)
	popH := min(targetH, maxH)

	ais := pal.AISurface()
	glassShell := theme.GlassShellEnabled()
	g := pal.Glass(false)
	sepW := float32(1)
	sepCol := pal.Hairline
	if glassShell {
		sepW = theme.GlassBorderWidth
		sepCol = g.SettingsRowDivider
	}

	searchH := float32(38)
	if showLeftRail {
		searchH = 40
	}
	topRailH := float32(0)
	if isMultiBackend && !showLeftRail {
		topRailH = 40
	}
	footerH := theme.HeightCompact + theme.Space6*2 + sepW
	if len(annotThinkLevels) == 0 {
		footerH = 0
	}
	listViewportNoSearch := max(popH-footerH-topRailH, 64)
	showSearch := true // keeps the refresh button reachable even for short lists
	scrollH := listViewportNoSearch
	if showSearch {
		scrollH = max(listViewportNoSearch-searchH, 64)
	}

	renderBackendBtn := func(bk model.BackendKind) {
		id := "annotation-backend-" + backendProbeSuffix(bk)
		sel := bk == activeKind
		btnRad := theme.RadiusMD
		if glassShell {
			btnRad = theme.RadiusListG
		}
		btn := ui.ButtonBase(cUI.Key(id)).Size(theme.HeightControl, theme.HeightControl).Shrink(0).Center().
			Radius(btnRad).Cursor(ui.CursorPointer).Label(backendLabel(bk))
		bui.Tooltip(cUI, btn, backendLabel(bk))
		hovered := btn.Hovered()
		pressed := btn.Pressed()
		bg := ui.Transparent
		if sel || pressed {
			bg = ais.SelectedBG
		} else if hovered {
			bg = ais.HoverBG
		}
		if glassShell && sel {
			bui.GlassListSelectedSurface(btn)
		} else if glassShell && (hovered || pressed) {
			bui.GlassControlSurface(btn, hovered, pressed, false).Radius(theme.RadiusListG)
		} else {
			bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
		}
		bui.TactileButton(btn, hovered, pressed, false)
		bui.Probe(btn, id)
		btn.Children(func() {
			icCol := pal.TextSecondary
			if sel || hovered || pressed {
				icCol = pal.Text
			}
			icons.Brand(cUI, bk, theme.IconAction, icCol)
		})
		if btn.Clicked() {
			c.mu.Lock()
			c.annotMenuBackend = bk
			c.annotMenuSearch = ""
			c.annotMenuScroll.Y = 0
			c.mu.Unlock()
			c.refreshAnnotationModelsAsync(bk)
		}
	}

	bui.FloatingMenuPanel(cUI, bui.FloatingMenuPanelOptions{
		ID:            "annotation-model-menu",
		Spec:          spec,
		Width:         popW,
		EstHeight:     targetH,
		MaxHeightCap:  targetH,
		NoPadding:     true,
		FixedHeight:   true,
		DisableMotion: bui.IsProbeEnabled(),
		OnClose: func() {
			c.mu.Lock()
			c.annotMenuOpen = false
			c.mu.Unlock()
		},
	}, func(panel ui.Element, _ bui.FloatingMenuLayout) {
		panel.Children(func() {
			ui.Row(cUI).Grow(1).MinHeight(0).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Children(func() {
				// 1. Left full-height rail (only when multiple backends are configured).
				if showLeftRail {
					rail := ui.Column(cUI).Width(44).Shrink(0).
						Padding(theme.Space4, theme.Space6, theme.Space6, theme.Space6).Gap(theme.Space4).
						AlignItems(ui.Center).
						BorderWidth(0, sepW, 0, 0).BorderColor(sepCol)
					if !glassShell {
						rail.Background(ais.RailBG)
					}
					rail.Children(func() {
						for _, b := range configuredOrder {
							renderBackendBtn(b)
						}
					})
				}

				// 2. Main column: optional narrow top rail + optional search + model list + bottom thinking bar.
				annotCol := ui.Column(cUI.Key("annot-model-col")).Grow(1).MinWidth(0)
				type annotModelCursorKey struct{}
				annotCursor := ui.Local(annotCol, annotModelCursorKey{}, func() int { return -1 })
				bui.ObserveMenuPointer(cUI, annotCol, annotCursor)
				type indexedAnnotChoice struct {
					idx   int
					opt   ModelOption
					score int
				}
				type annotFilterCacheKey struct{}
				type annotFilterCache struct {
					valid    bool
					query    string
					count    int
					hash     uint64
					filtered []indexedAnnotChoice
				}
				annotCache := ui.Local(annotCol, annotFilterCacheKey{}, func() annotFilterCache { return annotFilterCache{} })
				filterAnnotChoices := func(rawQ string) []indexedAnnotChoice {
					q := strings.TrimSpace(rawQ)
					mh := hashModelOptions64(choices)
					if annotCache.valid && annotCache.query == q && annotCache.count == len(choices) && annotCache.hash == mh {
						return annotCache.filtered
					}
					var out []indexedAnnotChoice
					for idx, m := range choices {
						if q == "" {
							out = append(out, indexedAnnotChoice{idx: idx, opt: m})
						} else if sc, ok := fuzzy.Score(q, []string{m.Label, m.Value}, []string{m.Group}, true); ok {
							out = append(out, indexedAnnotChoice{idx: idx, opt: m, score: sc})
						}
					}
					if q != "" {
						sort.SliceStable(out, func(i, j int) bool {
							return out[i].score > out[j].score
						})
					}
					*annotCache = annotFilterCache{
						valid: true, query: q, count: len(choices), hash: mh, filtered: out,
					}
					return out
				}
				filteredAnnot := filterAnnotChoices(query)
				if *annotCursor >= len(filteredAnnot) {
					*annotCursor = len(filteredAnnot) - 1
				}
				annotCol.Children(func() {
					if isMultiBackend && !showLeftRail {
						ui.Row(cUI).FillWidth().MinWidth(0).Height(topRailH).PaddingX(theme.Space6).Gap(theme.Space4).
							AlignItems(ui.Center).BorderWidth(0, 0, sepW, 0).BorderColor(sepCol).Children(func() {
							for _, b := range configuredOrder {
								renderBackendBtn(b)
							}
						})
					}

					if showSearch {
						ui.Row(cUI).FillWidth().MinWidth(0).Height(searchH).PaddingX(theme.Space10).Gap(theme.Space8).
							AlignItems(ui.Center).BorderWidth(0, 0, sepW, 0).BorderColor(sepCol).Children(func() {
							icons.Draw(cUI, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
							in := ui.TextInputBase(cUI.Key("annotation-model-search"), &c.annotMenuSearch).
								Grow(1).MinWidth(0).Height(28).Padding(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
								CaretColor(pal.Accent).CaretWidth(2).
								Placeholder(theme.Tr("搜索模型…", "Search models…")).PlaceholderColor(pal.Placeholder).Bind(&c.annotSearchHandle).AutoFocus()
							bui.InputEditMenu(in)
							bui.Probe(in, "annotation-model-search")
							if in.Changed() {
								*annotCursor = 0
								c.annotMenuScroll.Y = 0
								query = strings.TrimSpace(c.annotMenuSearch)
								filteredAnnot = filterAnnotChoices(query)
							}
							in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
								switch k.Key {
								case ui.KeyEscape:
									c.mu.Lock()
									c.annotMenuOpen = false
									c.mu.Unlock()
									return true
								case ui.KeyDown:
									if len(filteredAnnot) > 0 {
										*annotCursor = (*annotCursor + 1 + len(filteredAnnot)) % len(filteredAnnot)
									}
									return true
								case ui.KeyUp:
									if len(filteredAnnot) > 0 {
										if *annotCursor <= 0 {
											*annotCursor = len(filteredAnnot) - 1
										} else {
											*annotCursor--
										}
									}
									return true
								case ui.KeyEnter:
									if *annotCursor >= 0 && *annotCursor < len(filteredAnnot) {
										pickVal := filteredAnnot[*annotCursor].opt.Value
										c.mu.Lock()
										next := c.annotCfg
										next.Backend = activeKind
										if activeKind == model.BackendBuiltin {
											if prov, _ := splitProviderModelRef(pickVal); prov != "" {
												next.Provider = prov
											} else if np := normalizeProviderConfig(c.providerCfg).Provider; np != "" {
												next.Provider = np
											}
										} else {
											next.Provider = ""
										}
										next.Model = pickVal
										_ = c.saveAnnotationConfigLocked(next)
										c.annotMenuOpen = false
										c.mu.Unlock()
										return true
									}
								}
								return false
							}))
							isAnnotLoading := status == "loading"
							annotRefTip := theme.Tr("刷新模型列表", "Refresh models")
							if isAnnotLoading {
								annotRefTip = theme.Tr("正在刷新模型…", "Refreshing models…")
							}
							annotRefBtn := bui.IconButton(cUI, icons.Refresh, bui.IconButtonOptions{
								ID:       "annotation-model-refresh",
								Label:    annotRefTip,
								Tooltip:  annotRefTip,
								Variant:  bui.IconPlain,
								Size:     26,
								IconSize: theme.IconInline,
								Loading:  isAnnotLoading,
							})
							if annotRefBtn.Clicked() && !isAnnotLoading {
								c.forceRefreshAnnotationModelsAsync(activeKind)
							}
						})
					}

					models := bui.Scroll(cUI.Key("annotation-model-list"), &c.annotMenuScroll).
						Grow(1).MinHeight(0).FillWidth().Padding(theme.Space6, theme.Space6, theme.Space8, theme.Space6).Gap(theme.Space2)
					bui.ScrollEdgeFade(models, &c.annotMenuScroll, scrollH)
					models.Children(func() {
						emptyAnnotH := max(scrollH-theme.Space6-theme.Space8-2, 48)
						if len(configuredOrder) == 0 {
							ui.Column(cUI).FillWidth().Height(emptyAnnotH).Center().Padding(theme.Space12).Children(func() {
								ui.Text(cUI, theme.Tr("暂无已配置供应商", "No configured providers")).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
							})
							return
						}
						if len(filteredAnnot) == 0 {
							msg := theme.Tr("暂无可选模型", "No models available")
							if status == "loading" {
								msg = theme.Tr("正在获取模型…", "Loading models…")
							} else if query != "" && len(choices) > 0 {
								msg = theme.Tr("无匹配模型", "No matching models")
							} else if strings.HasPrefix(status, "error:") {
								msg = theme.Tr("无法获取模型", "Models unavailable")
							}
							ui.Column(cUI).FillWidth().Height(emptyAnnotH).Center().Padding(theme.Space12).Children(func() {
								ui.Text(cUI, msg).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
							})
							return
						}

						groupAt := func(i int) string { return filteredAnnot[i].opt.Group }
						renderModelRows(cUI, c.annotMenuScroll.Y, scrollH, *annotCursor, len(filteredAnnot), groupAt, func(pos int, group string, tr ui.ElementTransition) {
							if group != "" {
								renderModelGroupHeader(cUI, pal, fmt.Sprintf("annotation-model-grp-%d-%s", pos, group), group, pos == 0, theme.Space10)
							}
							entry := filteredAnnot[pos]
							idx, opt := entry.idx, entry.opt
							isAct := annotCfg.Backend == activeKind && isModelOptionSelected(activeKind, annotCfg.Model, annotCfg.Provider, normPrimary, opt.Value, choices...)
							highlighted := pos == *annotCursor
							rowID := fmt.Sprintf("annotation-model-%d", idx)
							row := ui.ButtonBase(cUI.Key(rowID)).FillWidth().MinWidth(0).Height(theme.HeightControl).PaddingX(theme.Space10).Gap(theme.Space8).
								AlignItems(ui.Center).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(opt.Label).
								Transition(tr)
							if needsModelLabelTooltip(opt.Label) {
								bui.Tooltip(cUI, row, opt.Label)
							}
							bui.RevealOnHighlight(row, highlighted)
							hovered := highlighted || (*annotCursor < 0 && row.Hovered())
							pressed := row.Pressed()
							bg := ui.Transparent
							if isAct || pressed {
								bg = ais.SelectedBG
							} else if hovered {
								bg = ais.HoverBG
							}
							if glassShell && isAct {
								bui.GlassListSelectedSurface(row)
							} else {
								bui.AnimateSurfaceColors(row, bg, ui.Transparent, false)
								if glassShell {
									row.Radius(theme.RadiusListG)
								}
							}
							bui.TactileCard(row, hovered, pressed, false, false)
							bui.Probe(row, rowID)
							row.Children(func() {
								fw := theme.WeightRegular
								if isAct {
									fw = theme.WeightControl
								}
								var marks [][2]int
								if query != "" {
									marks = fuzzy.HighlightRanges(opt.Label, query)
								}
								bui.HighlightedTextMiddle(cUI, opt.Label, marks, theme.FontBody, fw, pal.Text, pal.SearchHighlight).Grow(1).MinWidth(0)
								if isAct {
									ui.Box(cUI).Shrink(0).Center().Children(func() {
										icons.DrawAnimated(cUI, icons.Check, theme.IconInline, pal.MinimalIconColors(pal.Text), isAct)
									})
								}
							})
							if row.Clicked() {
								c.mu.Lock()
								next := c.annotCfg
								next.Backend = activeKind
								if activeKind == model.BackendBuiltin {
									if prov, _ := splitProviderModelRef(opt.Value); prov != "" {
										next.Provider = prov
									} else if np := normalizeProviderConfig(c.providerCfg).Provider; np != "" {
										next.Provider = np
									}
								} else {
									next.Provider = ""
								}
								next.Model = opt.Value
								if err := c.saveAnnotationConfigLocked(next); err != nil {
									files.LogWarnf("ai: save annotation model failed: %v", err)
								}
								c.annotMenuOpen = false
								c.mu.Unlock()
							}
						})
					})

					// 3. Bottom thinking level bar (dynamic per-model levels; hidden when not configurable).
					if len(annotThinkLevels) > 0 {
						ui.Row(cUI).FillWidth().MinWidth(0).Padding(theme.Space6).Gap(theme.Space6).AlignItems(ui.Center).
							BorderWidth(sepW, 0, 0, 0).BorderColor(sepCol).Children(func() {
							thinkTip := ui.Box(cUI).Size(theme.HeightCompact, theme.HeightCompact).Shrink(0).Center()
							bui.Tooltip(cUI, thinkTip, theme.Tr("思考强度", "Thinking Level"))
							thinkTip.Children(func() {
								icons.Draw(cUI, icons.ToolThink, theme.IconInline, pal.DuoIconColors(pal.TextSecondary))
							})
							ui.Row(cUI).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
								for _, lv := range annotThinkLevels {
									level := lv.Value
									isAct := effAnnotThinking == level
									btnID := "annotation-thinking-" + level
									btn := ui.ButtonBase(cUI.Key(btnID)).Grow(1).MinWidth(0).Height(theme.HeightCompact).Center().
										Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(lv.Label)
									hovered := btn.Hovered()
									pressed := btn.Pressed()
									bg := ui.Transparent
									if isAct || pressed {
										bg = ais.SelectedBG
									} else if hovered {
										bg = ais.HoverBG
									}
									if glassShell && isAct {
										bui.GlassListSelectedSurface(btn)
									} else {
										bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
										if glassShell {
											btn.Radius(theme.RadiusListG)
										}
									}
									bui.TactileButton(btn, hovered, pressed, false)
									bui.Probe(btn, btnID)
									btn.Children(func() {
										col := pal.TextSecondary
										fw := theme.WeightRegular
										if isAct {
											col, fw = pal.Text, theme.WeightControl
										} else if hovered || pressed {
											col = pal.Text
										}
										ui.Text(cUI, lv.Label).FontSize(theme.FontSmall).FontWeight(fw).TextColor(col).SingleLine()
									})
									if btn.Clicked() {
										c.mu.Lock()
										next := c.annotCfg
										next.Thinking = level
										if err := c.saveAnnotationConfigLocked(next); err != nil {
											files.LogWarnf("ai: save annotation thinking level failed: %v", err)
										}
										c.mu.Unlock()
									}
								}
							})
						})
					}
				})
			})
		})
	})
}

func (c *Controller) runProviderConnectionTestAsync(provID string) {
	c.mu.Lock()
	if c.settingsTesting {
		c.mu.Unlock()
		return
	}
	c.settingsTesting = true
	c.settingsTestingProv = provID
	c.settingsTestOK = false
	c.settingsTestErr = ""
	c.mu.Unlock()
	c.requestRedraw()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cfg := c.ProviderConfig()
		entries := orderedProviderEntries(cfg)
		for _, e := range entries {
			if e.ID == provID {
				cfg.Enabled = true
				cfg.Provider = e.ID
				cfg.Protocol = e.Protocol
				cfg.BaseURL = e.BaseURL
				cfg.APIKey = e.APIKey
				cfg.Model = e.Model
				break
			}
		}
		err := testBuiltinConnection(ctx, cfg)
		c.mu.Lock()
		c.settingsTesting = false
		if err != nil {
			c.settingsTestOK = false
			c.settingsTestErr = err.Error()
		} else {
			c.settingsTestOK = true
			c.settingsTestErr = ""
		}
		c.mu.Unlock()
		if err == nil {
			c.forceRefreshModelsAsync(model.BackendBuiltin)
		}
		c.requestRedraw()
	}()
}

func (c *Controller) runAddDraftConnectionTestAsync() {
	c.mu.Lock()
	if c.addProvTesting {
		c.mu.Unlock()
		return
	}
	c.addProvTesting = true
	c.addProvTestOK = false
	c.addProvTestErr = ""
	draft := model.AIProviderConfig{
		Enabled:  true,
		Provider: c.addProvPreset,
		Protocol: c.addProvProto,
		BaseURL:  c.addProvBaseURL,
		APIKey:   c.addProvAPIKey,
	}
	c.mu.Unlock()
	c.requestRedraw()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := testBuiltinConnection(ctx, draft)
		c.mu.Lock()
		c.addProvTesting = false
		if err != nil {
			c.addProvTestOK = false
			c.addProvTestErr = err.Error()
		} else {
			c.addProvTestOK = true
			c.addProvTestErr = ""
		}
		c.mu.Unlock()
		c.requestRedraw()
	}()
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func removeString(list []string, target string) []string {
	out := list[:0]
	for _, s := range list {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}

func boolToBorder(v bool) float32 {
	if v {
		return 1
	}
	return 0
}

// probeSafeTransition keeps Scheme B enter/exit physics in normal app runs while
// settling layout transitions immediately when layout probes are active so
// frame-0 TargetBounds/TargetCenter probes match hit-test coordinates.
func probeSafeTransition(tr ui.ElementTransition) ui.ElementTransition {
	if bui.IsProbeEnabled() {
		tr.Animation = nil
		tr.Duration = -1
		tr.ExitDuration = -1
	}
	return tr
}

func renderSkinAIIndicator(cUI *ui.Context, pal theme.Palette, spec *theme.ThemeSkinAIIndicator, streaming bool, glintProg float32) {
	if spec == nil {
		return
	}
	accent := pal.Accent
	if strings.TrimSpace(spec.Accent) != "" {
		if c, err := theme.ParseHexColor(spec.Accent); err == nil {
			accent = c
		}
	}
	label := strings.TrimSpace(spec.Label.Resolve(string(theme.Language())))
	if label == "" {
		if streaming {
			label = theme.Tr("生成中", "Generating")
		} else {
			label = theme.Tr("已完成", "Ready")
		}
	}
	opacity := float32(1)
	if !streaming && glintProg > 0 {
		opacity = max(1-glintProg, 0)
		if !cUI.Preferences().ReduceMotion {
			cUI.After(16 * time.Millisecond)
		} else if glintProg < 1 {
			remMs := max(int64(float32(1300)*(1-glintProg))+20, 20)
			cUI.After(time.Duration(remMs) * time.Millisecond)
		}
	}
	ais := pal.AISurface()
	card := ui.Row(cUI.Key("ai-skin-indicator")).FillWidth().Height(36).PaddingX(theme.Space12).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Radius(theme.RadiusMD).
		Background(ais.WellBG)
	card.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 4 || r.H <= 4 || p.Preferences().ReduceMotion {
			return
		}
		if streaming {
			const periodMs int64 = 1800
			phase := float32(p.Now().UnixMilli()%periodMs) / float32(periodMs)
			sweepX := r.X + (r.W * phase)
			barW := min(r.W*0.35, 96)
			x := max(r.X+1, sweepX-barW/2)
			w := max(min(barW, r.X+r.W-1-x), 0)
			if w > 0 {
				p.Fill(ui.Rect{X: x, Y: r.Y + r.H - 2, W: w, H: 1.5}, accent.Alpha(0.65), 1)
			}
			p.AnimationFrameRate(60)
		} else if glintProg > 0 {
			p.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}, accent.Alpha(0.75*opacity), theme.RadiusMD, 1.5)
		}
	})
	card.Children(func() {
		ui.Row(cUI.Key("ai-skin-indicator-left")).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
			ui.Box(cUI.Key("ai-skin-indicator-dot")).Size(7, 7).Radius(theme.RadiusPill).
				Background(accent.Alpha(opacity))
			ui.Text(cUI, label).FontSize(theme.FontMeta).FontWeight(theme.WeightControl).
				TextColor(pal.Text.Alpha(opacity)).SingleLine()
		})
	})
}
