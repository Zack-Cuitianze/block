package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type planSidebarBadge uint8

const (
	planBadgeNone planSidebarBadge = iota
	planBadgeModified
	planBadgeCreated
)

type planReviewBarState struct {
	menuOpen    bool
	menuAnchor  ui.Rect
	menuCursor  int
	menuTrigger ui.Handle
	planID      string
}

func (s *planReviewBarState) Close() bool {
	if !s.menuOpen {
		return false
	}
	s.menuOpen = false
	s.menuCursor = -1
	return true
}

func (s *planReviewBarState) CloseAndRestoreFocus(c *ui.Context) bool {
	had := s.Close()
	if had {
		s.menuTrigger.Focus(c)
	}
	return had
}

type planPendingIndex struct {
	planID   string
	files    map[string]planSidebarBadge
	dirs     map[string]bool
	opByPath map[string]int
}

func planOpFilename(page string) string {
	name := filepath.FromSlash(strings.TrimSpace(page))
	if name == "" {
		return ""
	}
	if !files.IsMarkdown(name) {
		name += ".md"
	}
	return name
}

func planOpDisplayName(page string) string {
	name := planOpFilename(page)
	if name == "" {
		return page
	}
	return filepath.ToSlash(name)
}

func (w *Workspace) resolvePlanWorkspaceRoot(planRoot string) string {
	if planRoot == "" {
		return ""
	}
	cleanPlanRoot := filepath.Clean(planRoot)
	activeNB := w.ActiveNotebook()
	if activeNB != "" {
		cleanActive := filepath.Clean(activeNB)
		if cleanActive == cleanPlanRoot {
			return cleanActive
		}
		if resolved, err := filepath.EvalSymlinks(cleanActive); err == nil && filepath.Clean(resolved) == cleanPlanRoot {
			return cleanActive
		}
	}
	for _, nb := range w.Notebooks() {
		cleanNB := filepath.Clean(nb)
		if cleanNB == cleanPlanRoot {
			return cleanNB
		}
		if resolved, err := filepath.EvalSymlinks(cleanNB); err == nil && filepath.Clean(resolved) == cleanPlanRoot {
			return cleanNB
		}
	}
	return cleanPlanRoot
}

func (w *Workspace) buildPlanPendingIndex() planPendingIndex {
	if w == nil || w.ai == nil {
		return planPendingIndex{}
	}
	ap := w.ai.ActivePlanSnapshot()
	if ap == nil || ap.Plan == nil || ap.Plan.Status != "pending" || !ap.Plan.HasPendingOps() {
		return planPendingIndex{}
	}
	plan := ap.Plan
	wsRoot := w.resolvePlanWorkspaceRoot(plan.Root)
	canonRoot := filepath.Clean(plan.Root)
	idx := planPendingIndex{
		planID:   plan.ID,
		files:    make(map[string]planSidebarBadge, len(plan.Ops)*2),
		dirs:     make(map[string]bool),
		opByPath: make(map[string]int, len(plan.Ops)*2),
	}
	addDirs := func(filePath, root string) {
		if root == "" {
			return
		}
		cleanRoot := filepath.Clean(root)
		dir := filepath.Dir(filePath)
		for dir != "" && dir != cleanRoot {
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			if !strings.HasPrefix(dir, cleanRoot+string(filepath.Separator)) {
				break
			}
			idx.dirs[dir] = true
			dir = parent
		}
	}
	for i, op := range plan.Ops {
		name := planOpFilename(op.Page)
		if name == "" {
			continue
		}
		absPath := filepath.Clean(filepath.Join(wsRoot, name))
		idx.opByPath[absPath] = i
		var canonPath string
		if canonRoot != "" && canonRoot != wsRoot {
			canonPath = filepath.Clean(filepath.Join(canonRoot, name))
			idx.opByPath[canonPath] = i
		}
		if op.Decision != model.PlanDecisionPending {
			continue
		}
		badge := planBadgeModified
		if op.Kind == model.PlanOpCreateNote {
			badge = planBadgeCreated
		}
		idx.files[absPath] = badge
		addDirs(absPath, wsRoot)
		if canonPath != "" {
			idx.files[canonPath] = badge
			addDirs(canonPath, canonRoot)
		}
	}
	return idx
}

func (w *Workspace) planOpIndexForPath(plan *model.BatchPlan, absPath string) int {
	if plan == nil || plan.Root == "" || absPath == "" {
		return -1
	}
	cleanPath := filepath.Clean(absPath)
	wsRoot := w.resolvePlanWorkspaceRoot(plan.Root)
	canonRoot := filepath.Clean(plan.Root)
	for i, op := range plan.Ops {
		name := planOpFilename(op.Page)
		if name == "" {
			continue
		}
		if filepath.Clean(filepath.Join(wsRoot, name)) == cleanPath {
			return i
		}
		if canonRoot != "" && canonRoot != wsRoot && filepath.Clean(filepath.Join(canonRoot, name)) == cleanPath {
			return i
		}
	}
	if resolved, err := filepath.EvalSymlinks(cleanPath); err == nil {
		cleanResolved := filepath.Clean(resolved)
		if cleanResolved != cleanPath {
			for i, op := range plan.Ops {
				name := planOpFilename(op.Page)
				if name == "" {
					continue
				}
				if filepath.Clean(filepath.Join(canonRoot, name)) == cleanResolved {
					return i
				}
			}
		}
	}
	return -1
}

func (w *Workspace) planBadgeForPath(path string) planSidebarBadge {
	if len(w.planFrameIdx.files) == 0 || path == "" {
		return planBadgeNone
	}
	return w.planFrameIdx.files[filepath.Clean(path)]
}

func (w *Workspace) planDirHasPending(dir string) bool {
	if len(w.planFrameIdx.dirs) == 0 || dir == "" {
		return false
	}
	return w.planFrameIdx.dirs[filepath.Clean(dir)]
}

func (w *Workspace) planPendingForPath(path string) bool {
	return w.planBadgeForPath(path) != planBadgeNone
}

func (w *Workspace) shouldShowPlanReviewBar() bool {
	if w == nil || w.ai == nil {
		return false
	}
	ap := w.ai.ActivePlanSnapshot()
	return ap != nil && ap.Plan != nil && ap.Plan.Status == "pending" && len(ap.Plan.Ops) > 1 && ap.Plan.HasPendingOps()
}

func (w *Workspace) renderPlanReviewBar(c *ui.Context, pal theme.Palette, activeTab string) {
	if w == nil || w.ai == nil {
		return
	}
	ap := w.ai.ActivePlanSnapshot()
	if ap == nil || ap.Plan == nil || ap.Plan.Status != "pending" || len(ap.Plan.Ops) <= 1 || !ap.Plan.HasPendingOps() {
		w.planReviewBar.Close()
		return
	}
	plan := ap.Plan
	if w.planReviewBar.planID != plan.ID {
		w.planReviewBar.Close()
		w.planReviewBar.planID = plan.ID
	}

	totalOps := len(plan.Ops)
	pendingCount := plan.PendingOpCount()
	curIdx := w.planOpIndexForPath(plan, activeTab)
	var curOp model.PlanOp
	curPending := false
	curLabel := theme.Tr("选择待审阅页面", "Choose page to review")
	if curIdx >= 0 && curIdx < totalOps {
		curOp = plan.Ops[curIdx]
		curPending = curOp.Decision == model.PlanDecisionPending
		curLabel = planOpDisplayName(curOp.Page)
	}
	inFlight := w.ai.PlanInFlight(plan.ID)
	canSwitch := !inFlight && !(curPending && pendingCount <= 1)
	canActPage := !inFlight && curIdx >= 0 && curPending

	blockui.WithMenuScale(1, func() {
		wrap := ui.Column(c.Key("plan-review-bar-wrap")).FillWidth().Shrink(0).Background(pal.Paper)
		wrap.Children(func() {
			bar := ui.Row(c.Key("plan-review-bar")).FillWidth().Height(theme.HeightControl).
				Padding(0, theme.Space12).Gap(theme.Space8).AlignItems(ui.Center).
				Background(pal.Hover.Alpha(0.35))
			blockui.Probe(bar, "plan-review-bar")
			bar.Children(func() {
				// Left: prev/next navigation, counter, and clickable file picker.
				ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
					prevBtn := blockui.IconButton(c, icons.ChevronLeft, blockui.IconButtonOptions{
						ID:       "plan-bar-prev",
						Label:    theme.Tr("上一页", "Previous page"),
						Tooltip:  theme.Tr("上一页", "Previous page"),
						Size:     theme.IconButtonBox,
						IconSize: theme.IconButtonGlyph,
						Disabled: !canSwitch,
					})
					if prevBtn.Clicked() && canSwitch {
						w.planReviewBar.Close()
						w.SwitchPlanPage(-1)
					}

					nextBtn := blockui.IconButton(c, icons.ChevronRight, blockui.IconButtonOptions{
						ID:       "plan-bar-next",
						Label:    theme.Tr("下一页", "Next page"),
						Tooltip:  theme.Tr("下一页", "Next page"),
						Size:     theme.IconButtonBox,
						IconSize: theme.IconButtonGlyph,
						Disabled: !canSwitch,
					})
					if nextBtn.Clicked() && canSwitch {
						w.planReviewBar.Close()
						w.SwitchPlanPage(1)
					}

					counterText := fmt.Sprintf(theme.Tr("余 %d / %d", "%d / %d left"), pendingCount, totalOps)
					if curIdx >= 0 {
						counterText = fmt.Sprintf("%d / %d", curIdx+1, totalOps)
					}
					ui.Text(c, counterText).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).SingleLine().Shrink(0)

					picker := ui.ButtonBase(c.Key("plan-bar-picker")).
						MinWidth(0).Shrink(1).Height(theme.HeightChrome).
						Padding(0, theme.Space8).Gap(theme.Space6).
						AlignItems(ui.Center).Radius(theme.RadiusSM).
						Cursor(ui.CursorPointer).FocusRing(false).
						Label(curLabel)
					picker.Bind(&w.planReviewBar.menuTrigger)
					pHov := picker.Hovered()
					pPrs := picker.Pressed()
					pBG := ui.Transparent
					switch {
					case w.planReviewBar.menuOpen || pPrs:
						pBG = pal.Selected
					case pHov:
						pBG = pal.Hover
					}
					blockui.AnimateSurfaceColors(picker, pBG, ui.Transparent, false)
					blockui.TactileButton(picker, pHov || w.planReviewBar.menuOpen, pPrs, false)
					blockui.Probe(picker, "plan-bar-picker")
					picker.Children(func() {
						if curIdx >= 0 {
							dotCol := pal.Accent
							switch {
							case curOp.Decision == model.PlanDecisionAccepted:
								dotCol = pal.Success
							case curOp.Decision == model.PlanDecisionRejected:
								dotCol = pal.TextSecondary
							case curOp.Kind == model.PlanOpCreateNote:
								dotCol = pal.Success
							}
							ui.Box(c.Key("plan-bar-picker-dot")).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
						}
						blockui.FadeText(c.Key("plan-bar-picker-label"), curLabel).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightControl).TextColor(pal.Text).
							Shrink(1).MinWidth(0)
						icons.Draw(c.Key("plan-bar-picker-chev"), icons.ChevronDown, theme.IconMicro, pal.DuoIconColors(pal.TextSecondary)).Shrink(0)
					})
					b := picker.Bounds()
					if w.planReviewBar.menuOpen && b.W > 0 {
						w.planReviewBar.menuAnchor = b
					}
					if picker.Clicked() {
						if w.planReviewBar.menuOpen {
							w.planReviewBar.Close()
						} else {
							w.tabMenu.Close()
							w.sidebarUI.ClosePopups()
							w.planReviewBar.menuOpen = true
							w.planReviewBar.menuAnchor = b
							w.planReviewBar.menuCursor = curIdx
						}
					}
				})

				// Right: per-page discard/keep + divider + all discard/keep.
				ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Shrink(0).Children(func() {
					rejPageBtn := blockui.ActionButtonWithOptions(c, blockui.ActionButtonOptions{
						ID:          "plan-bar-reject-page",
						Label:       theme.Tr("撤回本页", "Discard page"),
						Style:       blockui.ButtonGhost,
						Height:      theme.HeightCompact,
						CompactText: true,
						Disabled:    !canActPage,
					})
					if rejPageBtn.Clicked() && canActPage {
						w.planReviewBar.Close()
						_ = w.RejectPlanPage(plan.ID, curOp.Page)
					}

					accPageBtn := blockui.ActionButtonWithOptions(c, blockui.ActionButtonOptions{
						ID:          "plan-bar-accept-page",
						Label:       theme.Tr("保留本页", "Keep page"),
						Style:       blockui.ButtonSecondary,
						Height:      theme.HeightCompact,
						CompactText: true,
						Disabled:    !canActPage,
					})
					if accPageBtn.Clicked() && canActPage {
						w.planReviewBar.Close()
						_ = w.AcceptPlanPage(plan.ID, curOp.Page, "", false)
					}

					ui.Box(c).Width(1).Height(theme.Space16).Background(pal.Hairline).Shrink(0)

					rejAllBtn := blockui.ActionButtonWithOptions(c, blockui.ActionButtonOptions{
						ID:          "plan-bar-reject-all",
						Label:       theme.Tr("全部撤回", "Discard all"),
						Style:       blockui.ButtonGhost,
						Height:      theme.HeightCompact,
						CompactText: true,
						Disabled:    inFlight,
					})
					if rejAllBtn.Clicked() && !inFlight {
						w.planReviewBar.Close()
						_ = w.RejectAllPendingPlanPages(plan.ID)
					}

					accAllBtn := blockui.ActionButtonWithOptions(c, blockui.ActionButtonOptions{
						ID:          "plan-bar-accept-all",
						Label:       theme.Tr("全部保留", "Keep all"),
						Style:       blockui.ButtonPrimary,
						Height:      theme.HeightCompact,
						CompactText: true,
						Disabled:    inFlight,
					})
					if accAllBtn.Clicked() && !inFlight {
						w.planReviewBar.Close()
						_ = w.AcceptAllPendingPlanPages(plan.ID)
					}
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.Hairline).Shrink(0)
		})
	})

	if w.planReviewBar.menuOpen {
		anchor := w.planReviewBar.menuAnchor
		planSnap := plan
		w.deferChromePopup(func() {
			w.renderPlanReviewPageMenu(c, planSnap, curIdx, anchor)
		})
	}
}

func (w *Workspace) renderPlanReviewPageMenu(c *ui.Context, plan *model.BatchPlan, curIdx int, anchor ui.Rect) {
	if plan == nil || len(plan.Ops) == 0 {
		w.planReviewBar.Close()
		return
	}
	blockui.WithMenuScale(1, func() {
		items := make([]blockui.MenuItemSpec, 0, len(plan.Ops))
		for i, op := range plan.Ops {
			idx := i
			label := planOpDisplayName(op.Page)
			hint := theme.Tr("修改", "Edit")
			switch {
			case op.Decision == model.PlanDecisionAccepted:
				hint = theme.Tr("已保留", "Kept")
			case op.Decision == model.PlanDecisionRejected:
				hint = theme.Tr("已撤回", "Discarded")
			case op.Kind == model.PlanOpCreateNote:
				hint = theme.Tr("新建", "New")
			}
			ic := icons.FileIconOrDefault(filepath.Base(label))
			disabled := op.Decision == model.PlanDecisionRejected && op.Kind == model.PlanOpCreateNote
			items = append(items, blockui.MenuItemSpec{
				ID:       fmt.Sprintf("plan-review-page-%d", idx),
				Label:    label,
				Hint:     hint,
				Icon:     &ic,
				Checked:  idx == curIdx,
				Disabled: disabled,
				OnClick: func() {
					w.planReviewBar.Close()
					w.OpenPlanPage(idx)
				},
			})
		}

		vpW, _ := blockui.MenuViewport(c)
		menuW := min(blockui.MenuPx(theme.MenuMaxWidth), max(vpW-blockui.MenuPx(theme.Space16), 1))
		estH := blockui.MenuListHeight(len(items), blockui.MenuRowHeight()) + blockui.MenuPx(theme.MenuPadding*2)
		spec := blockui.PlaceBelow(anchor)
		blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
			ID:           "plan-review-page-menu",
			Spec:         spec,
			Width:        menuW,
			EstHeight:    estH,
			MaxHeightCap: blockui.MenuPx(320),
			AutoFocus:    true,
			OnClose: func() {
				w.planReviewBar.CloseAndRestoreFocus(c)
			},
		}, func(card ui.Element, layout blockui.FloatingMenuLayout) {
			blockui.ObserveMenuPointer(c, card, &w.planReviewBar.menuCursor)
			blockui.NavigateMenu(c, card, items, &w.planReviewBar.menuCursor)
			card.Children(func() {
				blockui.Scroll(c).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
					ui.Column(c).FillWidth().Gap(blockui.MenuPx(theme.MenuGap)).Children(func() {
						for i, it := range items {
							blockui.MenuRow(c, it, i == w.planReviewBar.menuCursor)
						}
					})
				})
			})
			if card.PressedOutside() {
				w.planReviewBar.Close()
			}
		})
	})
}
