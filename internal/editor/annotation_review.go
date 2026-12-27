package editor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// The selection belongs to one opening of one note. Never infer consent from
// a pending state, including when a late AI response changes the list.
type annotationReview struct {
	spec     bui.PlacementSpec
	selected map[string]bool
	scroll   ui.ScrollState
	cursor   int
}

func reviewableAnnotation(a *model.Annotation) bool {
	return a != nil && !a.Applied && (strings.TrimSpace(a.Note) != "" || a.RewritePrompt != "" || a.Answer != "" || a.RewriteResult != "")
}

func (s *Session) AnnotationSummary() (count int, busy bool) {
	if s.minimal || s.annotationsDisabled {
		return
	}
	s.ensureAnnotationsLoaded()
	for _, a := range s.annotations {
		if reviewableAnnotation(a) {
			count++
			busy = busy || a.RewriteBusy
		}
	}
	return
}

func (s *Session) OpenAnnotationReview(spec bui.PlacementSpec) {
	if s.annotReview != nil {
		s.annotReview = nil
		return
	}
	s.FlushAnnotationDrafts()
	if s.toolbarPop == "comment" || s.annotationsDisabled || s.minimal {
		return
	}
	s.annotDeleteID = ""
	s.closeOutline(0)
	s.annotReview = &annotationReview{spec: spec, selected: make(map[string]bool), cursor: -1}
	s.requestRedraw()
}

func (s *Session) locateAnnotation(ann *model.Annotation) {
	s.annotReview, s.annotDeleteID = nil, ""
	a, b, ok := s.annotationEndpoints(ann)
	if !ok {
		return
	}
	if a.Block == b.Block && b.Offset > a.Offset {
		s.jumpToFindMatch(findMatch{BlockIdx: a.Block, StartRune: a.Offset, EndRune: b.Offset})
	} else {
		s.jumpTo(a.Block, -1, -1)
	}
	s.annotFlashID, s.annotFlashAt = ann.ID, time.Time{}
	s.requestRedraw()
}

func (s *Session) renderAnnotationReview(c *ui.Context) {
	review := s.annotReview
	if review == nil {
		return
	}
	var rows []*model.Annotation
	for _, ann := range s.annotations {
		if !reviewableAnnotation(ann) {
			continue
		}
		rows = append(rows, ann)
		if !s.canSendAnnotation(ann) {
			delete(review.selected, ann.ID)
		}
	}
	if len(rows) == 0 || s.annotationsDisabled {
		s.annotReview = nil
		return
	}
	slices.SortStableFunc(rows, func(a, b *model.Annotation) int {
		if d := cmp.Compare(s.blockIndexByID(a.StartBlockID), s.blockIndexByID(b.StartBlockID)); d != 0 {
			return d
		}
		return cmp.Compare(a.StartOffset, b.StartOffset)
	})
	bui.WithMenuScale(1, func() { s.annotationReviewPanel(c, review, rows) })
}

func (s *Session) annotationReviewPanel(c *ui.Context, r *annotationReview, rows []*model.Annotation) {
	const rowH float32 = 52
	pal := theme.Ocean()
	canSend := false
	all := true
	nav := make([]bui.MenuItemSpec, len(rows))
	for i, a := range rows {
		pending := s.canSendAnnotation(a)
		if pending {
			canSend = true
			all = all && r.selected[a.ID]
		}
		nav[i] = bui.MenuItemSpec{ID: "annotation-review-item", OnClick: func() {
			if pending {
				r.selected[a.ID] = !r.selected[a.ID]
			} else {
				s.locateAnnotation(a)
			}
		}}
	}
	// Keep the footer reachable even when the note has hundreds of cards.
	fixed := 2*theme.Space12 + theme.HeightCompact + theme.Space10
	if canSend {
		fixed += theme.HeightCompact + theme.LineSmall + 3*theme.Space10 + theme.Space2
	}
	listH := bui.MenuListHeight(len(rows), rowH)
	closePanel := func() { s.annotReview = nil }
	bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
		ID: "annotation-review", Width: 364, Spec: r.spec, EstHeight: fixed + listH, NoPadding: true,
		Role: ui.RoleDialog, AutoFocus: true, OnClose: closePanel,
	}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
		prev := r.cursor
		bui.NavigateMenu(c, panel, nav, &r.cursor)
		reveal := r.cursor >= 0 && r.cursor != prev
		panel.Padding(theme.Space12).Gap(theme.Space10).Children(func() {
			ui.Row(c).FillWidth().Height(theme.HeightCompact).AlignItems(ui.Center).Children(func() {
				ui.Text(c, theme.Tr("本篇批注", "Annotations")).Grow(1).MinWidth(0).SingleLine().FontSize(theme.FontBody).FontWeight(theme.WeightTitle).TextColor(pal.Text)
				if !canSend {
					return
				}
				label := theme.Tr("全选", "Select all")
				if all {
					label = theme.Tr("取消全选", "Deselect all")
				}
				if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "annotation-review-all", Label: label, Style: bui.ButtonGhost, Height: theme.HeightCompact}).Clicked() {
					for _, a := range rows {
						if s.canSendAnnotation(a) {
							r.selected[a.ID] = !all
						}
					}
				}
			})
			bui.VirtualMenuList(c, bui.VirtualMenuListOptions{
				ID: "annotation-review-list", Scroll: &r.scroll, Count: len(rows), RowHeight: rowH,
				Height: min(listH, max(layout.MaxHeight-fixed, rowH)), Cursor: r.cursor, RevealCursor: &reveal,
				Row: func(i int) {
					a := rows[i]
					pending := s.canSendAnnotation(a)
					ui.Row(c.Key("review-row-" + a.ID)).FillWidth().Height(rowH).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
						body := ui.ButtonBase(c.Key("review-select-" + a.ID)).Grow(1).MinWidth(0).Height(rowH).PaddingX(theme.Space6).Gap(theme.Space8).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(annotationQuote(a) + " " + a.Note)
						bui.Probe(body, "review-select-"+a.ID)
						bui.ListRowSurface(body, false, i == r.cursor || r.cursor < 0 && body.Hovered())
						body.Children(func() {
							if canSend {
								if pending {
									bui.CheckboxMark(c, r.selected[a.ID], body.Hovered(), body.Pressed(), false)
								} else {
									ui.Box(c).Width(theme.IconRow).Shrink(0)
								}
							}
							ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
								bui.FadeText(c, annotationQuote(a)).FillWidth().MinWidth(0).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
								bodyText := a.Note
								if bodyText == "" {
									bodyText = a.RewritePrompt
								}
								bui.FadeText(c, bodyText).FillWidth().MinWidth(0).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
							})
						})
						if body.Clicked() {
							nav[i].OnClick()
						}
						if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "review-locate-" + a.ID, Label: theme.Tr("定位", "Locate"), Style: bui.ButtonGhost, Height: theme.HeightCompact}).Clicked() {
							s.locateAnnotation(a)
						}
					})
				},
			})
			if !canSend {
				return
			}
			bui.Divider(c)
			ui.Text(c, theme.Tr("AI 会收到勾选的批注和本篇正文。", "AI receives the selected annotations and note text.")).FillWidth().FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
			var selected []*model.Annotation
			for _, a := range rows {
				if r.selected[a.ID] && s.canSendAnnotation(a) {
					selected = append(selected, a)
				}
			}
			ui.Row(c).FillWidth().Gap(theme.Space6).Justify(ui.End).Children(func() {
				if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "annotation-review-cancel", Label: theme.Tr("取消", "Cancel"), Style: bui.ButtonGhost, Height: theme.HeightCompact}).Clicked() {
					closePanel()
				}
				label := fmt.Sprintf(theme.Tr("交给 AI (%d)", "Send to AI (%d)"), len(selected))
				if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "annotation-review-submit", Label: label, Style: bui.ButtonPrimary, Height: theme.HeightCompact, Disabled: len(selected) == 0}).Clicked() && len(selected) > 0 && s.annotReview == r {
					if s.startAnnotationGeneration(selected) > 0 {
						closePanel()
					}
				}
			})
		})
	})
}
