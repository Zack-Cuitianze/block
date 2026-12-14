package ai

import (
	"fmt"
	"path/filepath"
	"strings"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

func (c *Controller) renderPluginCard(cUI *ui.Context, pal theme.Palette, m chatMetrics, convID uint64, msgIdx int, cardModel *model.PluginInstallCard) {
	if cardModel == nil {
		return
	}
	c.mu.RLock()
	bridge := c.pluginBridge
	c.mu.RUnlock()

	pluginID := strings.TrimSpace(cardModel.PluginID)
	displayName := strings.TrimSpace(cardModel.DisplayName)
	summary := strings.TrimSpace(cardModel.Summary)
	installed := cardModel.Installed
	awaiting := cardModel.AwaitingConfirm
	if bridge != nil && pluginID != "" {
		live := bridge.PluginCardState(pluginID)
		if strings.TrimSpace(live.DisplayName) != "" {
			displayName = strings.TrimSpace(live.DisplayName)
		}
		if strings.TrimSpace(live.Summary) != "" {
			summary = strings.TrimSpace(live.Summary)
		}
		if live.Installed {
			installed = true
			awaiting = false
		}
	}
	if displayName == "" {
		displayName = pluginID
	}

	statusLabel := theme.Tr("已准备", "Ready")
	statusCol := pal.TextSecondary
	if installed {
		statusLabel = theme.Tr("已安装", "Installed")
		statusCol = pal.Success
	} else if awaiting {
		statusLabel = theme.Tr("待确认", "Pending")
		statusCol = pal.Accent
	}

	cardID := fmt.Sprintf("plugin-card-%d-%d-%s", convID, msgIdx, pluginID)
	card := ui.Column(cUI.Key(cardID)).FillWidth().Padding(theme.Space12).Gap(theme.Space8).
		Clip().
		Transition(probeSafeTransition(bui.CascadeItemTransition(msgIdx, false)))
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(card)
	} else {
		card.Radius(theme.RadiusLG).Background(pal.Paper).Border(1, pal.Hairline)
	}
	bui.Probe(card, "ai-plugin-card")

	card.Children(func() {
		ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			icons.Draw(cUI, icons.Package, theme.IconRow, pal.DuoIconColors(pal.Accent)).Shrink(0)
			ui.Text(cUI, displayName).
				FontSize(m.font).
				FontWeight(theme.WeightTitle).
				TextColor(pal.Text).
				Grow(1).
				MinWidth(0).
				SingleLine().
				Ellipsis("…")
			ui.Text(cUI, statusLabel).
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightControl).
				TextColor(statusCol).
				SingleLine().
				Shrink(0)
		})

		if summary != "" {
			ui.Text(cUI, summary).
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				TextColor(pal.TextSecondary).
				FillWidth().
				MinWidth(0).
				SingleLine().
				Ellipsis("…")
		}

		ui.Row(cUI).FillWidth().AlignItems(ui.Center).Justify(ui.End).Children(func() {
			openIc := icons.ArrowRight
			disabled := bridge == nil || pluginID == ""
			btn := bui.ActionButton(cUI, fmt.Sprintf("plugin-card-open-%d", msgIdx), theme.Tr("查看插件", "View Plugin"), &openIc, bui.ButtonAccentOutline, disabled)
			if btn.Clicked() && !disabled {
				bridge.OpenPluginSettings(pluginID)
			}
		})
	})
}

type planCardOpSnap struct {
	page     string
	label    string
	kind     model.PlanOpKind
	decision string
}

func (c *Controller) renderPlanCard(cUI *ui.Context, pal theme.Palette, m chatMetrics, convID uint64, msgIdx int, plan *model.BatchPlan) {
	c.mu.RLock()
	planID := plan.ID
	status := plan.Status
	summary := plan.Summary
	lastError := plan.LastError
	confirmForceUndo := plan.ConfirmForceUndo
	inFlight := c.planInFlight != "" && c.planInFlight == plan.ID
	var firstPage string
	var isCreate bool
	opsSnap := make([]planCardOpSnap, len(plan.Ops))
	for i, op := range plan.Ops {
		lbl := op.Page
		if name, err := noteFilename(op.Page); err == nil {
			lbl = filepath.ToSlash(name)
		}
		opsSnap[i] = planCardOpSnap{
			page:     op.Page,
			label:    lbl,
			kind:     op.Kind,
			decision: op.Decision,
		}
	}
	if len(plan.Ops) > 0 {
		firstPage = plan.Ops[0].Page
		isCreate = plan.Ops[0].Kind == model.PlanOpCreateNote
	}
	activePage := ""
	if c.activePlan != nil && c.activePlan.Plan != nil && c.activePlan.Plan.ID == plan.ID {
		activePage = c.activePlan.Page
	}
	planRoot := plan.Root
	c.mu.RUnlock()

	multiFile := len(opsSnap) > 1
	cardID := fmt.Sprintf("plan-op-%d-0", msgIdx)
	card := ui.Column(cUI.Key(cardID)).FillWidth().Padding(theme.Space12).Gap(theme.Space8).
		Clip().
		Transition(probeSafeTransition(bui.CascadeItemTransition(msgIdx, false)))
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(card)
	} else {
		card.Radius(theme.RadiusLG).Background(pal.Paper).Border(1, pal.Hairline)
	}
	bui.Probe(card, "ai-plan-card")

	pending := status == "pending"
	canOpenNote := status == "applied" || status == "undo_conflict"
	canOpen := pending || canOpenNote
	title := summary
	if !multiFile {
		if firstPage != "" {
			if name, err := noteFilename(firstPage); err == nil {
				title = filepath.ToSlash(name)
			}
		}
	} else if title == "" {
		title = theme.Tr("多页修改", "Multi-page edits")
	}

	badge := theme.Tr("待审阅", "Pending review")
	badgeCol := pal.Accent
	switch status {
	case "applied":
		badge = theme.Tr("已应用", "Applied")
		badgeCol = pal.Success
	case "rejected":
		badge = theme.Tr("已拒绝", "Rejected")
		badgeCol = pal.TextSecondary
	case "undone":
		badge = theme.Tr("已撤回", "Undone")
		badgeCol = pal.TextSecondary
	case "undo_conflict":
		badge = theme.Tr("撤回冲突", "Undo conflict")
		badgeCol = pal.Danger
	}

	card.Children(func() {
		if !multiFile {
			topBtn := ui.ButtonBase(cUI.Key("plan-open-"+cardID)).FillWidth().Padding(theme.Space2, 0).Gap(theme.Space6).
				Column().AlignItems(ui.Start).Label(title)
			if canOpen {
				topBtn.Cursor(ui.CursorPointer)
			}
			titleCol, arrowCol := pal.Text, ui.Transparent
			if canOpen && (topBtn.Hovered() || topBtn.Pressed()) {
				titleCol, arrowCol = pal.Link, pal.Link
			}
			bui.Probe(topBtn, cardID)
			topBtn.Children(func() {
				ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
					ui.Row(cUI).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
						ui.Text(cUI, title).FontSize(m.font).FontWeight(theme.WeightTitle).TextColor(titleCol).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
						if canOpen {
							ui.Text(cUI, "↗").FontSize(m.font).TextColor(arrowCol).Shrink(0)
						}
					})
					if isCreate && pending {
						ui.Text(cUI, theme.Tr("新建预览", "Create preview")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).Shrink(0)
					}
					ui.Text(cUI, badge).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(badgeCol).Shrink(0)
				})
				if summary != "" {
					ui.Text(cUI, summary).FontSize(m.font).TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
				}
			})
			if topBtn.Clicked() && canOpen {
				var linkedPlan *model.BatchPlan
				c.mu.Lock()
				host := c.host
				if pending {
					linkedPlan = c.linkPlanLocked(convID, msgIdx)
				}
				c.mu.Unlock()
				// Only explicit navigation should reveal the editor. Background previews keep chat fullscreen.
				if host != nil && linkedPlan != nil {
					if host.PreviewPlanInEditor(linkedPlan) == nil {
						c.SetFullscreen(false)
					}
				} else if host != nil && canOpenNote && firstPage != "" {
					if path, exists, err := LocatePlanNote(host, planRoot, firstPage); err == nil && exists && host.OpenNote(path, 0) == nil {
						c.SetFullscreen(false)
					}
				}
			}
		} else {
			ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Row(cUI).Grow(1).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					ui.Text(cUI, title).FontSize(m.font).FontWeight(theme.WeightTitle).TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(cUI, fmt.Sprintf(theme.Tr("%d 个页面", "%d pages"), len(opsSnap))).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).SingleLine().Shrink(0)
				})
				ui.Text(cUI, badge).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(badgeCol).Shrink(0)
			})

			ui.Column(cUI).FillWidth().Gap(theme.Space2).Children(func() {
				for idx, op := range opsSnap {
					opStatus := theme.Tr("修改", "Edit")
					opCol := pal.Accent
					switch {
					case op.decision == model.PlanDecisionAccepted:
						opStatus = theme.Tr("已保留", "Kept")
						opCol = pal.Success
					case op.decision == model.PlanDecisionRejected:
						opStatus = theme.Tr("已撤回", "Discarded")
						opCol = pal.TextSecondary
					case status == "applied":
						opStatus = theme.Tr("已保留", "Kept")
						opCol = pal.Success
					case status == "rejected":
						opStatus = theme.Tr("已撤回", "Discarded")
						opCol = pal.TextSecondary
					case status == "undone":
						opStatus = theme.Tr("已撤回", "Undone")
						opCol = pal.TextSecondary
					case op.kind == model.PlanOpCreateNote:
						opStatus = theme.Tr("新建", "New")
						opCol = pal.Success
					}

					isUnwrittenCreate := op.kind == model.PlanOpCreateNote &&
						(op.decision == model.PlanDecisionRejected || status == "rejected" || status == "undone")
					rowCanOpen := !isUnwrittenCreate && ((pending && op.decision == model.PlanDecisionPending) ||
						op.decision == model.PlanDecisionAccepted ||
						canOpenNote ||
						op.kind == model.PlanOpReplace)
					isCurrent := pending && op.decision == model.PlanDecisionPending && activePage == op.page

					rowID := fmt.Sprintf("plan-op-row-%d-%d", msgIdx, idx)
					row := ui.ButtonBase(cUI.Key(rowID)).FillWidth().MinHeight(theme.HeightCompact).
						Padding(theme.Space2, theme.Space6).Gap(theme.Space6).
						AlignItems(ui.Center).Radius(theme.RadiusSM).Label(op.label)
					if rowCanOpen {
						row.Cursor(ui.CursorPointer)
					}
					bui.ListRowSurface(row, isCurrent, rowCanOpen && row.Hovered())
					bui.Probe(row, rowID)
					nameCol := pal.Text
					if op.decision == model.PlanDecisionRejected || status == "rejected" || status == "undone" {
						nameCol = pal.TextSecondary
					}
					row.Children(func() {
						icons.Draw(cUI, icons.FileIconOrDefault(filepath.Base(op.label)), theme.IconMicro, pal.DuoIconColors(pal.TextSecondary)).Shrink(0)
						ui.Text(cUI, op.label).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(nameCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						ui.Text(cUI, opStatus).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(opCol).SingleLine().Shrink(0)
					})
					if row.Clicked() && rowCanOpen {
						c.OpenPlanPage(planID, idx)
						c.SetFullscreen(false)
					}
				}
			})
		}

		if lastError != "" {
			ui.Text(cUI, lastError).
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				TextColor(pal.Danger).
				FillWidth().
				MinWidth(0)
		}

		if status == "undo_conflict" && confirmForceUndo {
			ui.Text(cUI, theme.Tr("强制还原会覆盖当前内容，执行前会自动保存当前版本到历史记录。", "Force restore overwrites current content after saving it to History.")).
				FontSize(theme.FontSmall).
				FixedLineHeight(theme.LineSmall).
				TextColor(pal.TextSecondary).
				FillWidth().
				MinWidth(0)
		}

		if status == "pending" || status == "applied" || status == "undo_conflict" {
			ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
				switch status {
				case "pending":
					rejectLabel := theme.Tr("拒绝", "Reject")
					acceptLabel := theme.Tr("接受", "Accept")
					if multiFile {
						rejectLabel = theme.Tr("全部拒绝", "Reject all")
						acceptLabel = theme.Tr("全部接受", "Accept all")
					}
					rejIc := icons.Close
					rejectBtn := bui.ActionButton(cUI, fmt.Sprintf("plan-reject-%d", msgIdx), rejectLabel, &rejIc, bui.ButtonSecondary, inFlight)
					if rejectBtn.Clicked() && !inFlight {
						_ = c.RejectPlan(convID, msgIdx)
					}
					accIc := icons.Check
					acceptBtn := bui.ActionButton(cUI, fmt.Sprintf("plan-accept-%d", msgIdx), acceptLabel, &accIc, bui.ButtonPrimary, inFlight)
					if acceptBtn.Clicked() && !inFlight {
						_ = c.AcceptPlan(convID, msgIdx)
					}
				case "applied":
					undoIc := icons.TbReset
					undoBtn := bui.ActionButton(cUI, fmt.Sprintf("plan-undo-%d", msgIdx), theme.Tr("撤销", "Undo"), &undoIc, bui.ButtonSecondary, inFlight)
					if undoBtn.Clicked() && !inFlight {
						_ = c.UndoPlan(convID, msgIdx)
					}
				case "undo_conflict":
					if confirmForceUndo {
						cancelBtn := bui.BtnCancel(cUI, fmt.Sprintf("plan-force-undo-cancel-%d", msgIdx), bui.PresetOptions{Disabled: inFlight})
						if cancelBtn.Clicked() && !inFlight {
							c.mu.Lock()
							plan.ConfirmForceUndo = false
							c.mu.Unlock()
							c.requestRedraw()
						}
						forceIc := icons.TbReset
						confirmBtn := bui.ActionButton(cUI, fmt.Sprintf("plan-force-undo-confirm-%d", msgIdx), theme.Tr("确认强制还原", "Confirm restore"), &forceIc, bui.ButtonDanger, inFlight)
						if confirmBtn.Clicked() && !inFlight {
							_ = c.ForceUndoPlan(convID, msgIdx)
						}
					} else {
						retryIc := icons.Refresh
						retryBtn := bui.ActionButton(cUI, fmt.Sprintf("plan-undo-retry-%d", msgIdx), theme.Tr("重试撤销", "Retry undo"), &retryIc, bui.ButtonSecondary, inFlight)
						if retryBtn.Clicked() && !inFlight {
							_ = c.UndoPlan(convID, msgIdx)
						}
						forceIc := icons.TbReset
						forceBtn := bui.ActionButton(cUI, fmt.Sprintf("plan-force-undo-%d", msgIdx), theme.Tr("强制还原", "Force restore"), &forceIc, bui.ButtonDanger, inFlight)
						bui.Tooltip(cUI, forceBtn, theme.Tr("覆盖为修改前版本（当前内容会先保存到历史记录）", "Restore pre-edit version (current content is saved to History first)"))
						if forceBtn.Clicked() && !inFlight {
							c.mu.Lock()
							plan.ConfirmForceUndo = true
							c.mu.Unlock()
							c.requestRedraw()
						}
					}
				}
			})
		}
	})
}

func (c *Controller) renderQuestionCard(cUI *ui.Context, pal theme.Palette, m chatMetrics, convID uint64, msgIdx int, qcard *model.QuestionCard) {
	if len(qcard.Questions) == 0 {
		return
	}
	qKey := fmt.Sprintf("q-%d-%d", convID, msgIdx)
	c.mu.Lock()
	st := c.questionUI[qKey]
	if st == nil {
		st = &questionUIState{
			answers:    make(map[int]map[int]bool),
			customText: make(map[int]string),
		}
		c.questionUI[qKey] = st
	}
	if qcard.Submitted {
		st.submitted = true
	}
	qi := st.qi
	if qi >= len(qcard.Questions) {
		qi = len(qcard.Questions) - 1
	}
	st.qi = qi
	dismissed := st.dismissed
	c.mu.Unlock()

	if qcard.Submitted {
		done := ui.Row(cUI.Key("ai-q-done-" + qKey)).FillWidth().Children(func() {
			ui.Text(cUI, theme.Tr("已提交选择", "Response submitted")).FontSize(theme.FontBody).TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
		})
		bui.Probe(done, "ai-question-card-done")
		return
	}

	if dismissed {
		qIc := icons.HelpCircle
		reopen := bui.ActionButton(cUI, "ai-question-reopen", theme.Tr("展开待确认问题", "Open question"), &qIc, bui.ButtonSecondary, false)
		if reopen.Clicked() {
			c.mu.Lock()
			st.dismissed = false
			c.mu.Unlock()
		}
		return
	}

	q := qcard.Questions[qi]
	total := len(qcard.Questions)
	last := qi+1 >= total

	card := ui.Column(cUI.Key("ai-question-card-" + qKey)).FillWidth().Padding(theme.Space12).Gap(theme.Space8).
		Transition(probeSafeTransition(bui.CascadeItemTransition(0, false)))
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(card)
	} else {
		card.Radius(theme.RadiusLG).Background(pal.Paper).Border(1, pal.Hairline)
	}
	bui.Probe(card, "ai-question-card")

	card.Children(func() {
		ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Start).Children(func() {
			ui.Text(cUI, q.Prompt).FontSize(m.font).FontWeight(theme.WeightTitle).TextColor(pal.Text).Grow(1).MinWidth(0)
			closeBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
				ID:       "ai-question-dismiss",
				Label:    theme.Tr("收起问题", "Dismiss question"),
				Size:     theme.IconButtonBox,
				IconSize: theme.IconButtonGlyph,
			})
			if closeBtn.Clicked() {
				c.mu.Lock()
				st.dismissed = true
				c.mu.Unlock()
			}
		})

		c.mu.RLock()
		pickedMap := st.answers[qi]
		customVal := st.customText[qi]
		c.mu.RUnlock()

		ui.Column(cUI).FillWidth().Gap(theme.Space4).Children(func() {
			for idx, opt := range q.Options {
				optID := fmt.Sprintf("ai-question-opt-%d-%d", qi, idx)
				on := pickedMap != nil && pickedMap[idx]
				row := ui.ButtonBase(cUI.Key(optID+"-"+qKey)).FillWidth().MinHeight(theme.HeightControl).Padding(theme.Space6, theme.Space8).Gap(theme.Space8).
					AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(opt.Label)
				hovered := row.Hovered()
				pressed := row.Pressed()
				bg := ui.Transparent
				bd := ui.Transparent
				if on {
					bg = pal.Selected
					bd = pal.SelectedBorder
				} else if pressed {
					bg = pal.Selected
				} else if hovered {
					bg = pal.Hover
				}
				bui.AnimateSurfaceColors(row, bg, bd, true)
				bui.TactileCard(row, hovered, pressed, on, false)
				bui.Probe(row, optID)
				row.Children(func() {
					ind := ui.Box(cUI).Size(16, 16).Shrink(0).Border(1, pal.BtnBorder).Center()
					if q.MultiSelect {
						ind.Radius(theme.RadiusXS)
					} else {
						ind.Radius(theme.RadiusPill)
					}
					if on {
						ind.BorderColor(pal.Text).Background(pal.Text)
						ind.Children(func() {
							if q.MultiSelect {
								icons.DrawAnimated(cUI, icons.Check, 12, pal.MinimalIconColors(pal.Paper), on)
							} else {
								dot := ui.Box(cUI.Key("qdot-"+optID)).Size(6, 6).Radius(theme.RadiusPill).Background(pal.Paper)
								sc := dot.AnimateTo("qdotSc", 1.0, bui.SpringTactile)
								if sc != 1.0 {
									dot.Scale(sc, sc)
								}
							}
						})
					}
					fg := pal.TextSecondary
					if on {
						fg = pal.Text
					}
					ui.Text(cUI, opt.Label).FontSize(m.font).TextColor(fg).Grow(1).MinWidth(0)
				})
				if row.Clicked() {
					c.mu.Lock()
					if st.answers[qi] == nil {
						st.answers[qi] = make(map[int]bool)
					}
					if q.MultiSelect {
						if st.answers[qi][idx] {
							delete(st.answers[qi], idx)
						} else {
							st.answers[qi][idx] = true
						}
					} else {
						st.answers[qi] = map[int]bool{idx: true}
						st.customText[qi] = ""
					}
					c.mu.Unlock()
				}
			}

			custom := customVal
			frame, in := bui.TextInput(cUI, &custom, bui.TextInputOptions{
				ID:          fmt.Sprintf("ai-q-custom-%s-%d", qKey, qi),
				Placeholder: theme.Tr("其他补充…", "Something else…"),
				Height:      theme.HeightControl,
			})
			frame.FillWidth().Radius(theme.RadiusMD)
			bui.Probe(frame, "ai-question-custom")
			if in.Changed() {
				c.mu.Lock()
				st.customText[qi] = custom
				if !q.MultiSelect && strings.TrimSpace(custom) != "" {
					st.answers[qi] = nil
				}
				c.mu.Unlock()
			}
		})

		hasAnswer := len(pickedMap) > 0 || strings.TrimSpace(customVal) != ""
		// Wraps in a narrow panel, where the pager and English labels do not share a line.
		footer := ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Wrap()
		footer.Children(func() {
			if total > 1 {
				ui.Row(cUI).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0).Children(func() {
					prevBtn := bui.IconButton(cUI, icons.ChevronUp, bui.IconButtonOptions{
						ID:       "ai-question-prev",
						Label:    theme.Tr("上一题", "Previous question"),
						Size:     theme.IconButtonBox,
						IconSize: theme.IconButtonGlyph,
						Disabled: qi == 0,
					})
					if prevBtn.Clicked() && qi > 0 {
						c.mu.Lock()
						st.qi = qi - 1
						c.mu.Unlock()
					}
					ui.Textf(cUI, "%d / %d", qi+1, total).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
					nextBtn := bui.IconButton(cUI, icons.ChevronDown, bui.IconButtonOptions{
						ID:       "ai-question-next",
						Label:    theme.Tr("下一题", "Next question"),
						Size:     theme.IconButtonBox,
						IconSize: theme.IconButtonGlyph,
						Disabled: last,
					})
					if nextBtn.Clicked() && !last {
						c.mu.Lock()
						st.qi = qi + 1
						c.mu.Unlock()
					}
				})
			}

			ui.Row(cUI).Gap(theme.Space8).Shrink(0).Margin(0, 0, 0, ui.Auto).Children(func() {
				skipBtn := bui.BtnSkip(cUI, "ai-question-skip", bui.PresetOptions{})
				if skipBtn.Clicked() {
					c.mu.Lock()
					delete(st.answers, qi)
					st.customText[qi] = ""
					c.mu.Unlock()
					if !last {
						c.mu.Lock()
						st.qi = qi + 1
						c.mu.Unlock()
					} else {
						c.SubmitQuestion(convID, msgIdx, true)
					}
				}
				contLabel := theme.Tr("继续", "Continue")
				contIc := icons.ArrowRight
				if last {
					contLabel = theme.Tr("发送", "Send")
					contIc = icons.Send
				}
				contBtn := bui.ActionButton(cUI, "ai-question-continue", contLabel, &contIc, bui.ButtonPrimary, !hasAnswer)
				if contBtn.Clicked() && hasAnswer {
					if !last {
						c.mu.Lock()
						st.qi = qi + 1
						c.mu.Unlock()
					} else {
						c.SubmitQuestion(convID, msgIdx, false)
					}
				}
			})
		})
	})
}

func (c *Controller) renderApprovalCard(cUI *ui.Context, pal theme.Palette, m chatMetrics, convID uint64, msgIdx int, cardModel *model.ApprovalCard) {
	aKey := fmt.Sprintf("a-%d-%d", convID, msgIdx)
	c.mu.Lock()
	st := c.approvalUI[aKey]
	if st == nil {
		st = &approvalUIState{}
		c.approvalUI[aKey] = st
	}
	if cardModel.Decision != model.ApprovalPending && !cardModel.Failed {
		st.choice = cardModel.Decision
		st.submitted = true
	}
	choice := st.choice
	submitted := st.submitted
	c.mu.Unlock()

	card := ui.Column(cUI.Key("ai-approval-card-" + aKey)).FillWidth().Padding(theme.Space12).Gap(theme.Space8).
		Transition(probeSafeTransition(bui.CascadeItemTransition(0, false)))
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(card)
	} else {
		card.Radius(theme.RadiusLG).Background(pal.Paper).Border(1, pal.Hairline)
	}
	bui.Probe(card, "ai-approval-card")

	card.Children(func() {
		ui.Text(cUI, cardModel.ToolName).FontSize(m.font).FontWeight(theme.WeightTitle).TextColor(pal.Text).FillWidth().MinWidth(0)
		if cardModel.Command != "" {
			ui.Text(cUI, cardModel.Command).Font(aiResolvedCodeFont()).FontSize(theme.FontBody).TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
		}
		if cardModel.Reason != "" {
			ui.Text(cUI, cardModel.Reason).FontSize(m.font).TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
		}

		renderOpt := func(id, label string, dec model.ApprovalDecision) {
			selected := choice == dec
			row := ui.ButtonBase(cUI.Key(id+"-"+aKey)).FillWidth().MinHeight(theme.HeightControl).Padding(theme.Space6, theme.Space8).Gap(theme.Space8).
				AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(label)
			hovered := row.Hovered() && !submitted
			pressed := row.Pressed() && !submitted
			bg := ui.Transparent
			bd := ui.Transparent
			if selected {
				bg = pal.Selected
				bd = pal.SelectedBorder
			} else if pressed {
				bg = pal.Selected
			} else if hovered {
				bg = pal.Hover
			}
			bui.AnimateSurfaceColors(row, bg, bd, true)
			bui.TactileCard(row, hovered, pressed, selected, submitted)
			bui.Probe(row, id)
			if selected {
				bui.Probe(row, "ai-approval-selected-"+string(dec))
			}
			row.Children(func() {
				dot := ui.Box(cUI).Size(16, 16).Shrink(0).Radius(theme.RadiusPill).
					Border(1, pal.BtnBorder).Center()
				if selected {
					dot.BorderColor(pal.Text).Background(pal.Text)
					dot.Children(func() {
						ui.Box(cUI).Size(6, 6).Radius(theme.RadiusPill).Background(pal.Paper)
					})
				}
				fg := pal.TextSecondary
				if selected {
					fg = pal.Text
				}
				ui.Text(cUI, label).FontSize(m.font).TextColor(fg).Grow(1).MinWidth(0)
			})
			if row.Clicked() && !submitted {
				c.mu.Lock()
				st.choice = dec
				c.mu.Unlock()
			}
		}

		ui.Column(cUI).FillWidth().Gap(theme.Space4).Children(func() {
			renderOpt("ai-approval-option-allow", theme.Tr("允许一次", "Allow once"), model.ApprovalAllow)
			renderOpt("ai-approval-option-deny", theme.Tr("拒绝", "Deny"), model.ApprovalDeny)
		})

		if cardModel.Failed && cardModel.ErrorText != "" {
			ui.Text(cUI, cardModel.ErrorText).FontSize(theme.FontBody).TextColor(pal.Danger).FillWidth().MinWidth(0)
		}

		enabled := choice != model.ApprovalPending && !submitted
		ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			skipBtn := bui.BtnSkip(cUI, "ai-approval-skip", bui.PresetOptions{Disabled: submitted})
			if skipBtn.Clicked() && !submitted {
				c.mu.Lock()
				st.choice = model.ApprovalSkip
				st.submitted = true
				c.mu.Unlock()
				c.RespondApproval(convID, msgIdx, model.ApprovalDeny)
			}
			var contBtn ui.Element
			if cardModel.Failed {
				contBtn = bui.BtnRetry(cUI, "ai-approval-continue", bui.PresetOptions{
					Disabled: !enabled,
					Style:    bui.StyleRef(bui.ButtonPrimary),
				})
			} else {
				contIc := icons.ArrowRight
				contBtn = bui.ActionButton(cUI, "ai-approval-continue", theme.Tr("继续", "Continue"), &contIc, bui.ButtonPrimary, !enabled)
			}
			if !enabled {
				bui.Probe(contBtn, "ai-approval-continue-disabled")
			}
			if contBtn.Clicked() && enabled {
				c.mu.Lock()
				st.submitted = true
				c.mu.Unlock()
				c.RespondApproval(convID, msgIdx, choice)
			}
		})
	})
}

func (c *Controller) renderTurnError(cUI *ui.Context, pal theme.Palette, fullscreen bool) {
	c.mu.RLock()
	st := c.runStateLocked(c.currentID)
	var errText string
	var needSettings bool
	if st != nil {
		errText = st.turnError
		needSettings = st.turnErrorSettings
	}
	c.mu.RUnlock()
	if errText == "" {
		return
	}

	m := chatMetricsFor(fullscreen)
	box := ui.Row(cUI.Key("ai-turn-error")).FillWidth().Padding(theme.Space10, m.padX).Gap(theme.Space8).AlignItems(ui.Start).PassThrough()
	if fullscreen {
		box.MaxWidth(theme.AIChatColumnMax).Margin(0, ui.Auto)
	}
	box.Children(func() {
		errRadius := theme.RadiusLG
		if theme.GlassShellEnabled() {
			errRadius = theme.RadiusMenuG
		}
		ui.Column(cUI).Grow(1).MinWidth(0).Padding(theme.Space10, theme.Space12).Gap(theme.Space6).Radius(errRadius).
			Background(pal.DangerSurface).Border(1, pal.Danger.Alpha(0.35)).Children(func() {
			ui.Row(cUI).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(cUI, theme.Tr("本轮失败原因", "Request failed")).FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Danger).Grow(1).MinWidth(0)
				closeErr := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
					ID:       "ai-chat-error-close",
					Label:    theme.Tr("关闭错误提示", "Dismiss error"),
					Size:     theme.IconButtonBox,
					IconSize: theme.IconButtonGlyph,
				})
				if closeErr.Clicked() {
					c.mu.Lock()
					c.clearTurnErrorLocked(c.currentID)
					c.mu.Unlock()
				}
			})
			ui.Text(cUI, errText).FontSize(theme.FontBody).TextColor(pal.Text).FillWidth().MinWidth(0)
			if needSettings && c.host != nil {
				slIc := icons.Sliders
				btn := bui.ActionButton(cUI, "ai-chat-settings", theme.Tr("打开 AI Agent 设置", "Open AI Agent settings"), &slIc, bui.ButtonSecondary, false)
				if btn.Clicked() {
					c.host.OpenSettings("ai")
				}
			}
		})
	})
}

func (c *Controller) renderDeferredDraftBanner(cUI *ui.Context, pal theme.Palette, fullscreen bool) {
	c.mu.RLock()
	canRestore := !c.isConvStreamingLocked(c.currentID) && c.composerDraftEmptyLocked()
	hasDeferred := false
	for _, d := range c.deferredDrafts {
		if d.Conversation == c.currentID || (c.currentID == 0 && c.hasConvInActiveNotebookLocked(d.Conversation)) {
			hasDeferred = true
			break
		}
	}
	c.mu.RUnlock()
	if !hasDeferred {
		return
	}

	m := chatMetricsFor(fullscreen)
	row := ui.Row(cUI.Key("ai-deferred-banner")).FillWidth().Padding(theme.Space4, m.padX).Gap(theme.Space8).AlignItems(ui.Center).PassThrough()
	if fullscreen {
		row.MaxWidth(theme.AIChatColumnMax).Margin(0, ui.Auto)
	}
	renderContents := func() {
		ui.Text(cUI, theme.Tr("上一条未完成的草稿可恢复。", "An unfinished draft can be restored.")).
			FontSize(theme.FontBody).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
		histIc := icons.History
		btn := bui.ActionButton(cUI, "ai-restore-draft", theme.Tr("恢复草稿", "Restore draft"), &histIc, bui.ButtonSecondary, !canRestore)
		if !canRestore {
			bui.Tooltip(cUI, btn, theme.Tr("回复结束且输入框清空后可恢复。", "Restore when the response ends and the composer is empty."))
		}
		if btn.Clicked() {
			c.restoreDeferredDraft()
		}
	}
	row.Children(func() {
		if theme.GlassShellEnabled() {
			card := ui.Row(cUI.Key("ai-deferred-draft-card")).FillWidth().MinWidth(0).
				Padding(theme.Space8).Gap(theme.Space8).AlignItems(ui.Center)
			bui.GroupCardSurface(card).Children(renderContents)
		} else {
			renderContents()
		}
	})
}

func (c *Controller) restoreDeferredDraft() {
	c.mu.Lock()
	if c.isConvStreamingLocked(c.currentID) || !c.composerDraftEmptyLocked() {
		c.mu.Unlock()
		return
	}
	idx := -1
	for i, d := range c.deferredDrafts {
		if d.Conversation == c.currentID || (c.currentID == 0 && c.hasConvInActiveNotebookLocked(d.Conversation)) {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.mu.Unlock()
		return
	}
	d := c.deferredDrafts[idx]
	c.deferredDrafts = append(c.deferredDrafts[:idx], c.deferredDrafts[idx+1:]...)
	if c.currentID == 0 && c.hasConvInActiveNotebookLocked(d.Conversation) {
		c.currentID = d.Conversation
	}
	c.draftText = d.Text
	c.draftRefs = append([]string(nil), d.Refs...)
	c.draftSkills = append([]string(nil), d.Skills...)
	c.draftAttachments = append([]model.Attachment(nil), d.Attachments...)
	c.retryDraft = &d
	c.composerEpoch++
	c.composerSelectEnd = true
	c.saveTabDraftLocked()
	c.persistFailedDraftsLocked()
	c.persistActiveDraftLocked()
	c.mu.Unlock()
	c.requestRedraw()
}
