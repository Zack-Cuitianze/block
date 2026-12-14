package ai

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"block/internal/fuzzy"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

func modelMgrAnchorKey(isAPI bool, provID string, kind model.BackendKind) string {
	if isAPI {
		return "api:" + strings.TrimSpace(provID)
	}
	return "agent:" + string(kind)
}

func (c *Controller) openModelManagerPopover(isAPI bool, provID string, kind model.BackendKind) {
	c.mu.Lock()
	sameTarget := c.modelMgrOpen && c.modelMgrIsAPI == isAPI &&
		((isAPI && c.modelMgrProvID == provID) || (!isAPI && c.modelMgrBackend == kind))
	if sameTarget {
		c.modelMgrOpen = false
		c.mu.Unlock()
		return
	}
	c.modelMgrOpen = true
	c.modelMgrIsAPI = isAPI
	c.modelMgrProvID = provID
	c.modelMgrBackend = kind
	c.modelMgrSearch = ""
	c.modelMgrScroll.Y = 0
	c.annotMenuOpen = false
	c.mu.Unlock()

	if isAPI {
		c.refreshProviderModelsAsync(provID, false)
	} else {
		c.refreshModelsAsync(kind)
	}
}

func (c *Controller) renderModelManagerTrigger(cUI *ui.Context, pal theme.Palette, isAPI bool, provID string, kind model.BackendKind, btnID string) {
	c.mu.RLock()
	active := c.modelMgrOpen && c.modelMgrIsAPI == isAPI &&
		((isAPI && c.modelMgrProvID == provID) || (!isAPI && c.modelMgrBackend == kind))
	var enabledCnt, totalCnt int
	if isAPI {
		enabledCnt, totalCnt = c.providerEnabledModelCountLocked(provID)
	} else {
		enabledCnt, totalCnt = c.backendEnabledModelCountLocked(kind)
	}
	c.mu.RUnlock()

	anchorKey := modelMgrAnchorKey(isAPI, provID, kind)
	glassShell := theme.GlassShellEnabled()

	btnRad := theme.RadiusXS
	if glassShell {
		btnRad = theme.RadiusPill
	}
	btnLabel := theme.Tr("模型", "Models")
	ariaLbl := btnLabel
	if totalCnt > 0 {
		ariaLbl = fmt.Sprintf("%s %d", btnLabel, enabledCnt)
	}
	// Sized like the version badge beside it.
	btn := ui.ButtonBase(cUI.Key(btnID)).Height(theme.KeycapHeight).PaddingX(theme.Space6).Gap(theme.Space4).
		Shrink(0).AlignItems(ui.Center).Radius(btnRad).Cursor(ui.CursorPointer).Label(ariaLbl)
	hovered := btn.Hovered()
	pressed := btn.Pressed()
	if glassShell {
		bui.GlassControlSurface(btn, hovered, pressed, active).Radius(theme.RadiusPill)
	} else {
		bg := pal.Paper
		bdr := pal.BtnBorder
		if active {
			bg = pal.SelectionBG
			bdr = pal.Accent
		} else if pressed {
			bg = pal.Selected
		} else if hovered {
			bg = pal.Hover
		}
		bui.AnimateSurfaceColors(btn, bg, bdr, false)
		btn.BorderWidth(1)
	}
	bui.TactileButton(btn, hovered, pressed, false)
	btn.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		c.mu.Lock()
		if c.modelMgrAnchors == nil {
			c.modelMgrAnchors = make(map[string]ui.Rect)
		}
		c.modelMgrAnchors[anchorKey] = r
		c.mu.Unlock()
		bui.RecordBounds(btnID, r)
	})
	btn.Children(func() {
		lblCol := pal.TextSecondary
		lblWeight := theme.WeightRegular
		if active {
			lblCol = pal.Accent
			lblWeight = theme.WeightControl
		} else if hovered || pressed {
			lblCol = pal.Text
		}
		ui.Text(cUI, btnLabel).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
			FontWeight(lblWeight).TextColor(lblCol).SingleLine()
		if totalCnt > 0 {
			ui.Text(cUI, strconv.Itoa(enabledCnt)).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
				FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
		}
	})
	if btn.Clicked() {
		c.openModelManagerPopover(isAPI, provID, kind)
	}
}

type managedModelGroup struct {
	key   string
	label string
	items []managedModelItem
}

// groupManagedModels splits a provider's models into enabled (pinned ones stay
// on top, as buildManagedItems orders them) and disabled sections.
func groupManagedModels(items []managedModelItem) []managedModelGroup {
	var on, off []managedModelItem
	for _, it := range items {
		if it.Enabled {
			on = append(on, it)
		} else {
			off = append(off, it)
		}
	}
	out := make([]managedModelGroup, 0, 2)
	if len(on) > 0 {
		out = append(out, managedModelGroup{key: "on", label: theme.Tr("已启用", "Enabled"), items: on})
	}
	if len(off) > 0 {
		out = append(out, managedModelGroup{key: "off", label: theme.Tr("未启用", "Disabled"), items: off})
	}
	return out
}

func estimateManagedModelListHeight(groups []managedModelGroup, rowH, gap, padTop, padBot float32) float32 {
	h := padTop + padBot
	count := 0
	for gi, grp := range groups {
		h += modelGroupHeaderHeightWithTrailing(gi == 0, theme.HeightMicro)
		h += float32(len(grp.items)) * rowH
		count += 1 + len(grp.items)
	}
	if count > 1 {
		h += float32(count-1) * gap
	}
	return h
}

func (c *Controller) renderModelManagerPopover(cUI *ui.Context, pal theme.Palette) {
	c.mu.RLock()
	if !c.modelMgrOpen {
		c.mu.RUnlock()
		return
	}
	isAPI := c.modelMgrIsAPI
	provID := c.modelMgrProvID
	kind := c.modelMgrBackend
	query := strings.TrimSpace(c.modelMgrSearch)
	anchorKey := modelMgrAnchorKey(isAPI, provID, kind)
	trigger := c.modelMgrAnchors[anchorKey]

	var title string
	var apiIcon icons.Icon
	var apiBrandColor ui.Color
	var items []managedModelItem
	var status string
	if isAPI {
		entries := orderedProviderEntries(c.providerCfg)
		for _, e := range entries {
			if e.ID == provID {
				title = e.Name
				apiIcon = e.Icon
				apiBrandColor = e.BrandColor
				break
			}
		}
		if title == "" {
			title = provID
		}
		items, status = c.managedProviderModelsLocked(provID)
	} else {
		if opt, ok := c.backendsCfg.Adapters[string(kind)]; ok && strings.TrimSpace(opt.Name) != "" {
			title = strings.TrimSpace(opt.Name)
		} else {
			title = backendLabel(kind)
		}
		items, status = c.managedBackendModelsLocked(kind)
	}
	c.mu.RUnlock()

	winW, winH := cUI.Size()
	if winW <= 0 {
		winW = 1100
	}
	if winH <= 0 {
		winH = 760
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: max(winW-220, 16), Y: 120, W: 72, H: theme.IconButtonBox}
	}

	ais := pal.AISurface()
	glassShell := theme.GlassShellEnabled()
	g := pal.Glass(false)
	sepW := float32(1)
	sepCol := pal.Hairline
	if glassShell {
		sepW = theme.GlassBorderWidth
		sepCol = g.SettingsRowDivider
	}

	headerH := float32(40)
	searchH := float32(40)
	listPadTop := theme.Space6
	listPadBot := theme.Space8
	listGap := theme.Space2
	chromeH := headerH + searchH + sepW*2

	type scoredManagedItem struct {
		item  managedModelItem
		score int
	}
	var filtered []managedModelItem
	if query == "" {
		filtered = items
	} else {
		var scored []scoredManagedItem
		for _, it := range items {
			if sc, ok := fuzzy.Score(query, []string{it.Label, it.RawValue}, nil, true); ok {
				scored = append(scored, scoredManagedItem{item: it, score: sc})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		filtered = make([]managedModelItem, len(scored))
		for i, s := range scored {
			filtered[i] = s.item
		}
	}

	groups := groupManagedModels(filtered)
	isLoading := status == "loading"

	// Sized by the unfiltered list, so typing a search does not resize it.
	estListH := float32(128)
	if len(items) == 0 && isLoading {
		estListH = listPadTop + listPadBot + 6*theme.HeightControl + 5*listGap
	} else if len(items) > 0 {
		estListH = max(estimateManagedModelListHeight(groupManagedModels(items), theme.HeightControl, listGap, listPadTop, listPadBot), 120)
	}
	popW := min(float32(328), max(winW-theme.Space16, 260))
	targetH := min(max(chromeH+estListH, 200), 420)
	spec := bui.PlaceBelow(trigger).WithAlignX(bui.AlignX{Kind: bui.AlignRight})
	popH := min(targetH, bui.MaxHeightForSpec(spec, winW, winH, targetH))
	listH := max(popH-chromeH, 72)

	bui.FloatingMenuPanel(cUI, bui.FloatingMenuPanelOptions{
		ID:            "ai-model-manager-popover",
		Spec:          spec,
		Width:         popW,
		EstHeight:     popH,
		MaxHeightCap:  targetH,
		NoPadding:     true,
		FixedHeight:   true,
		DisableMotion: bui.IsProbeEnabled(),
		OnClose: func() {
			c.mu.Lock()
			c.modelMgrOpen = false
			c.mu.Unlock()
		},
	}, func(panel ui.Element, _ bui.FloatingMenuLayout) {
		panel.Children(func() {
			// 1. Header: provider icon + name + refresh + close.
			ui.Row(cUI).FillWidth().MinWidth(0).Height(headerH).Padding(0, theme.Space8, 0, theme.Space12).
				Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).
				BorderWidth(0, 0, sepW, 0).BorderColor(sepCol).Children(func() {
				ui.Row(cUI).Grow(1).MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Box(cUI).Size(theme.IconRow, theme.IconRow).Shrink(0).Center().Children(func() {
						if isAPI {
							icons.Draw(cUI, apiIcon, theme.IconRow, pal.MonoIconColors(apiBrandColor))
						} else {
							icons.Brand(cUI, kind, theme.IconRow, pal.Text)
						}
					})
					ui.Text(cUI, title).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
						FontWeight(theme.WeightTitle).TextColor(pal.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})

				ui.Row(cUI).Shrink(0).Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
					refTip := theme.Tr("刷新模型", "Refresh models")
					if isLoading {
						refTip = theme.Tr("正在刷新…", "Refreshing…")
					}
					refBtn := bui.IconButton(cUI, icons.Refresh, bui.IconButtonOptions{
						ID:       "ai-model-mgr-refresh",
						Label:    refTip,
						Tooltip:  refTip,
						Variant:  bui.IconPlain,
						Size:     theme.HeightChrome,
						IconSize: theme.IconInline,
						Loading:  isLoading,
					})
					if refBtn.Clicked() && !isLoading {
						if isAPI {
							c.refreshProviderModelsAsync(provID, true)
						} else {
							c.forceRefreshModelsAsync(kind)
						}
					}

					closeBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
						ID:       "ai-model-mgr-close",
						Label:    theme.Tr("关闭", "Close"),
						Tooltip:  theme.Tr("关闭", "Close"),
						Variant:  bui.IconPlain,
						Size:     theme.HeightChrome,
						IconSize: theme.IconInline,
					})
					if closeBtn.Clicked() {
						c.mu.Lock()
						c.modelMgrOpen = false
						c.mu.Unlock()
					}
				})
			})

			// 2. Search bar.
			ui.Row(cUI).FillWidth().MinWidth(0).Height(searchH).Padding(0, theme.Space10, 0, theme.Space12).
				Gap(theme.Space8).AlignItems(ui.Center).
				BorderWidth(0, 0, sepW, 0).BorderColor(sepCol).Children(func() {
				ui.Box(cUI).Size(theme.HeightMicro, theme.HeightMicro).Shrink(0).Center().Children(func() {
					icons.Draw(cUI, icons.FindSearch, theme.IconInline, pal.DuoIconColors(pal.Placeholder))
				})
				in := ui.TextInputBase(cUI.Key("ai-model-mgr-search"), &c.modelMgrSearch).
					Grow(1).MinWidth(0).Height(theme.HeightCompact).Padding(0).
					FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
					CaretColor(pal.Accent).CaretWidth(2).
					Placeholder(theme.Tr("搜索模型", "Search models")).PlaceholderColor(pal.Placeholder).
					Bind(&c.modelMgrSearchHdl)
				bui.InputEditMenu(in)
				bui.Probe(in, "ai-model-mgr-search")
				if in.Changed() {
					c.modelMgrScroll.Y = 0
				}
				in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						c.mu.Lock()
						c.modelMgrOpen = false
						c.mu.Unlock()
						return true
					}
					return false
				}))
			})

			// 3. Model list in enabled/disabled sections; clicking a row toggles it.
			list := bui.Scroll(cUI.Key("ai-model-mgr-list"), &c.modelMgrScroll).
				Grow(1).MinHeight(0).FillWidth().Padding(listPadTop, theme.Space6, listPadBot, theme.Space6).Gap(listGap)
			bui.ScrollEdgeFade(list, &c.modelMgrScroll, listH)
			list.Children(func() {
				emptyH := max(listH-listPadTop-listPadBot-2, 48)
				if len(items) == 0 && isLoading {
					renderDeckModelSkeleton(cUI, pal, theme.HeightControl, theme.Space8, listGap, 6)
					return
				}
				if len(filtered) == 0 {
					msg := theme.Tr("暂无可用模型", "No models available")
					switch {
					case status == "unconfigured":
						msg = theme.Tr("请先填写连接信息", "Configure connection first")
					case strings.HasPrefix(status, "error:"):
						msg = theme.Tr("无法获取模型", "Models unavailable")
					case query != "" && len(items) > 0:
						msg = theme.Tr("无匹配模型", "No matching models")
					}
					ui.Column(cUI).FillWidth().Height(emptyH).Center().Padding(theme.Space12).Children(func() {
						ui.Text(cUI, msg).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
					})
					return
				}

				noShrink := float32(0)
				seenIDs := make(map[string]int, len(filtered))
				for gi, grp := range groups {
					allEnabled := grp.key == "on"
					actionLabel := theme.Tr("全选", "Select all")
					if allEnabled {
						actionLabel = theme.Tr("取消全选", "Deselect all")
					}
					renderModelGroupHeaderWithTrailing(cUI, pal, "ai-model-mgr-grp-"+grp.key, grp.label, gi == 0, theme.Space6, func() {
						btn := bui.ActionButtonWithOptions(cUI, bui.ActionButtonOptions{
							ID:            "ai-model-mgr-grp-toggle-" + grp.key,
							Label:         actionLabel,
							Style:         bui.ButtonGhost,
							Height:        theme.HeightMicro,
							PaddingX:      theme.Space6,
							Radius:        theme.RadiusSM,
							Shrink:        &noShrink,
							CompactText:   true,
							RegularWeight: true,
						})
						bui.Probe(btn, "ai-model-mgr-grp-toggle-"+grp.key)
						if btn.Clicked() {
							ids := make([]string, 0, len(grp.items))
							for _, it := range grp.items {
								ids = append(ids, it.CanonicalID)
							}
							if isAPI {
								_ = c.SetProviderModelsEnabled(provID, ids, !allEnabled)
							} else {
								_ = c.SetBackendModelsEnabled(kind, ids, !allEnabled)
							}
						}
					})

					for _, it := range grp.items {
						item := it
						// A provider may list one ID twice; element keys must stay unique.
						seenIDs[item.CanonicalID]++
						uid := item.CanonicalID
						if n := seenIDs[uid]; n > 1 {
							uid = fmt.Sprintf("%s#%d", uid, n)
						}
						toggleItem := func(next bool) {
							if isAPI {
								_ = c.SetProviderModelEnabled(provID, item.CanonicalID, next)
							} else {
								_ = c.SetBackendModelEnabled(kind, item.CanonicalID, next)
							}
						}
						// Keyed by model, not position: toggling moves a row between sections.
						row := ui.Row(cUI.Key("ai-model-mgr-row-" + uid)).FillWidth().MinWidth(0).Height(theme.HeightControl).
							PaddingX(theme.Space6).Gap(theme.Space6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if !glassShell {
							row.Radius(theme.RadiusSM)
						}
						rowHov := row.Hovered()
						bui.ListRowSurface(row, false, rowHov)
						if row.Pressed() {
							row.Background(ais.SelectedBG)
						}
						bui.Probe(row, "ai-model-mgr-row-"+uid)
						if row.Clicked() {
							toggleItem(!item.Enabled)
						}
						row.Children(func() {
							starID := "ai-model-mgr-star-" + uid
							starTip := theme.Tr("置顶常用", "Pin model")
							if item.Pinned {
								starTip = theme.Tr("取消置顶", "Unpin model")
							}
							starBtn := ui.ButtonBase(cUI.Key(starID)).Size(theme.HeightMicro, theme.HeightMicro).
								Shrink(0).Center().Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(starTip)
							starHov := starBtn.Hovered()
							starVis := item.Pinned || rowHov || starHov || starBtn.FocusVisible()
							if !starVis {
								starBtn.Opacity(0)
							}
							if starVis {
								bui.Tooltip(cUI, starBtn, starTip)
							}
							bui.Probe(starBtn, starID)
							starBtn.Children(func() {
								ic := pal.DuoIconColors(pal.TextSecondary)
								if item.Pinned {
									ic = pal.LitDuoIconColors(pal.Accent)
								} else if starHov {
									ic = pal.DuoIconColors(pal.Accent)
								}
								icons.DrawAnimated(cUI, icons.Star, theme.IconInline, ic, item.Pinned || starHov || starBtn.Pressed())
							})
							if starBtn.Clicked() {
								nextPin := !item.Pinned
								if isAPI {
									_ = c.SetProviderModelPinned(provID, item.CanonicalID, nextPin)
								} else {
									_ = c.SetBackendModelPinned(kind, item.CanonicalID, nextPin)
								}
							}

							nameCol := pal.Text
							if !item.Enabled {
								nameCol = pal.TextSecondary
							}
							nameWrap := ui.Row(cUI).Grow(1).MinWidth(0).AlignItems(ui.Center)
							if !item.Enabled {
								nameWrap.Opacity(theme.DisabledOpacity)
							}
							if item.RawValue != "" && item.RawValue != item.Label {
								bui.Tooltip(cUI, nameWrap, item.RawValue)
							} else if needsModelLabelTooltip(item.Label) {
								bui.Tooltip(cUI, nameWrap, item.Label)
							}
							nameWrap.Children(func() {
								if query != "" {
									marks := fuzzy.HighlightRanges(item.Label, query)
									bui.HighlightedTextMiddle(cUI, item.Label, marks, theme.FontBody, theme.WeightRegular, nameCol, pal.SearchHighlight).
										Grow(1).MinWidth(0)
								} else {
									ui.Text(cUI, item.Label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
										FontWeight(theme.WeightRegular).TextColor(nameCol).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
								}
							})

							on := item.Enabled
							if bui.TogglePill(cUI, "ai-model-mgr-toggle-"+uid, item.Label, &on, false) {
								toggleItem(on)
							}
						})
					}
				}
			})
		})
	})
}
