package editor

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"block/internal/codepreview"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	editorHandleWidth        float32 = 54
	editorRowGap             float32 = 14
	editorRightInset         float32 = editorHandleWidth + editorRowGap
	editorMarkerWidth        float32 = 29.68
	editorIndentStep         float32 = editorMarkerWidth / 2
	editorTopPad             float32 = 64
	editorBottomPad          float32 = 160
	virtualizeBlockThreshold         = 80
)

type virtBlockSpanKey struct {
	first model.BlockID
}

type virtBlockEntry struct {
	id model.BlockID
	h  float32
}

// A handful of tables, code previews or large paragraphs can span many
// screens before the regular block count threshold is reached. Keep this
// check bounded even for densely formatted paragraphs.
func shouldVirtualizeLargeBlocks(blocks []model.Block, active bool) bool {
	const threshold = 8
	if len(blocks) < threshold {
		return false
	}
	// Stay on the same layout as text crosses the cutoff on backspace,
	// undo or redo. Unmounting the index would lose its scroll anchor.
	if active {
		return true
	}
	large := 0
	for i := range blocks {
		b := &blocks[i]
		switch b.Kind {
		case model.BlockTable, model.BlockCode, model.BlockRawHTML, model.BlockImage:
			large++
		default:
			if len(b.Spans) < 32 {
				size := 0
				for j := range b.Spans {
					size += len(b.Spans[j].Text)
				}
				if size < 1024 {
					continue
				}
			}
			large++
		}
		if large >= threshold {
			return true
		}
	}
	return false
}

// Render draws the block editor, its inline blocks, and all floating overlays/rails.
func (s *Session) Render(c *ui.Context, viewportWidth float32, readOnly bool) {
	bui.WithMenuScale(s.menuScale(), func() {
		s.render(c, viewportWidth, readOnly)
	})
}

func (s *Session) render(c *ui.Context, viewportWidth float32, readOnly bool) {
	readOnly = readOnly || s.previewMedia != nil
	if s.doc == nil || len(s.doc.Blocks) == 0 {
		s.doc = model.NewEmptyDoc()
		s.bumpDocRev()
	}
	s.frame++
	s.pruneOrphanVideoPlayers()
	s.pruneEmbeds()
	s.imageMu.Lock()
	s.imageFrameGen++
	s.trimImageCacheLocked("")
	s.imageMu.Unlock()
	s.pruneOrphanWebViews()
	s.SpendWebScroll()
	s.readOnly = readOnly
	if readOnly && (s.notePreview || s.embedded) {
		s.SetRenderMarkdownCodeBlocks(DefaultRenderMarkdownCodeBlocks())
	}
	s.framePathHover = nil
	s.frameTabChildFocused = false
	s.frameCodeComposing = false
	s.frameImageToolbarBlock = 0
	s.mindMapHistoryTarget = 0
	s.frameDeferredMutations = s.frameDeferredMutations[:0]
	if s.lastPressCmdIntact && (!c.WindowActive() || c.Modifiers() != ui.Cmd) {
		s.lastPressCmdIntact = false
	}
	s.ensureAnnotationsLoaded()
	s.pollInlineAI(c)

	winW, winH := c.Size()
	if viewportWidth <= 0 {
		viewportWidth = winW
	}
	if viewportWidth <= 0 {
		viewportWidth = 1024
	}
	if winH <= 0 {
		winH = 720
	}
	s.viewportWidth = viewportWidth
	s.viewportHeight = winH

	s.jumpAlpha = s.jumpHighlight(c)
	s.annotFlashAlpha = s.annotationFlashAlpha(c)
	s.popTriggerPressed = ""

	s.handleGlobalShortcuts(c, readOnly)

	pal := theme.Ocean()
	var root ui.Element
	if s.embedded {
		root = ui.Column(c.Key("editor-root")).FillWidth().MinWidth(0).Bind(&s.rootHandle)
	} else if s.notePreview {
		root = ui.Box(c.Key("editor-root")).Fill().Bind(&s.rootHandle)
	} else {
		root = ui.Box(c.Key("editor-root")).Fill().Background(pal.Paper).Bind(&s.rootHandle)
	}
	// Clear inherited UI-only OpenType features (e.g. macOS ss06/ss07) so editor
	// fonts like bundled Inter (where ss06 enables squared glyphs) keep native
	// character shapes when embedded inside settings or modal trees.
	root.FontFeatures()
	if rb := root.Bounds(); rb.W > 0 && rb.H > 0 {
		s.editorRect = rb
	}
	root.ObserveInput(s.onGutterInput)
	var ptrX, ptrY float32
	var ptrOver bool
	if s.needsRootPointer() {
		ptrX, ptrY, ptrOver = root.PointerPosition()
		if s.typingHidePending {
			s.typingHidePending = false
			if ptrOver {
				s.typingPointer = &ui.Point{X: ptrX, Y: ptrY}
			} else {
				s.typingPointer = &ui.Point{X: -1, Y: -1}
			}
		} else if s.typingPointer != nil && ptrOver && *s.typingPointer != (ui.Point{X: ptrX, Y: ptrY}) {
			s.typingPointer = nil
		}
	}
	s.frameRoot = root
	defer func() { s.frameRoot = ui.Element{} }()

	animEdgeL, animEdgeR := s.animatedEdgeInsets(c, root, ptrX, ptrY, ptrOver)
	canvasWidth := max(viewportWidth-animEdgeL-animEdgeR, 0)
	editorBounds := s.editorRect
	// Measure in layout units before the onboarding window scales the painted editor.
	if layoutW := root.LayoutBounds().W; layoutW > 0 {
		canvasWidth = min(canvasWidth, max(layoutW-animEdgeL-animEdgeR, 0))
	}
	// The host passes a docking panel's target width at once; the full-width
	// body follows the pane it actually has so its right edge is never clipped.
	s.viewportWidth = max(canvasWidth, 240)
	s.updateFullBodyWidth()
	s.frameAnnotations = s.placeAnnotations(c, editorBounds.X+animEdgeL, canvasWidth)

	root.Draw(func(_ *ui.Painter, r ui.Rect) {
		s.editorRect = r
	})
	root.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		s.editorRect = r
		bui.RecordBounds("editor", r)
		if len(s.annotations) > 0 && !nearDocRect(r, editorBounds) {
			c.Invalidate()
		}
	})

	s.preUpdateBlockDrag(c)
	s.preUpdateTableExtend(c)
	s.preUpdateFocusedDrag(c, root)

	root.Children(func() {
		topPad := s.canvasTopPad()
		bottomPad := s.scale(editorBottomPad)
		bottomMinH := s.scale(120)
		if s.embedded {
			bottomPad = 0
			bottomMinH = 0
		} else if s.notePreview {
			topPad = s.previewPadTop
			bottomPad = s.previewPadBottom
			bottomMinH = 0
		} else if s.minimal {
			bottomPad = minimalBottomPad
			bottomMinH = 36
		}
		if s.dragActive && s.dragSavedHeight > 0 {
			bottomMinH += s.dragSavedHeight
		}
		if savedTableH := s.tableExtendSavedHeight(); savedTableH > 0 {
			bottomMinH += savedTableH
		}

		renderCanvas := func() {
			// Center column: max 672px body + symmetric 68px left/right gutters (54px handle gutter + 14px gap) = 808px (scaled by editor zoom).
			outerMaxW := s.outerFlowWidth()
			// 可编辑时底部留白改成一个占位块，悬停它即可知道指针进了「末尾空白区」，
			// 不必每帧读指针位置（那会让鼠标每动一下就整窗重建）。
			colBottomPad := bottomPad
			if !readOnly {
				colBottomPad = 0
			}
			padL, padR := animEdgeL, animEdgeR
			if s.notePreview {
				padL, padR = s.previewPadLeft, s.previewPadRight
			}
			col := ui.Column(c.Key("editor-canvas")).FillWidth().AlignItems(ui.Center).
				Padding(topPad, padR, colBottomPad, padL)
			if s.embedded {
				col.ObserveInput(s.onScrollObserveInput)
				if sb := col.Bounds(); sb.W > 0 && sb.H > 0 {
					s.scrollRect = sb
				}
				col.Draw(func(_ *ui.Painter, r ui.Rect) {
					s.scrollRect = r
				})
				col.DrawOver(func(_ *ui.Painter, r ui.Rect) {
					s.scrollRect = r
				})
			}
			if cb := col.Bounds(); cb.W > 0 && cb.H > 0 {
				s.canvasLayoutOrigin = ui.Point{X: cb.X, Y: cb.Y}
				s.hasCanvasOrigin = true
			} else {
				s.hasCanvasOrigin = false
			}
			if !s.embedded && !s.notePreview {
				if minCanvasH := max(s.minCanvasHeight, s.scrollRect.H); minCanvasH > 0 {
					col.MinHeight(minCanvasH)
				}
			}
			if !readOnly {
				col.Cursor(ui.CursorText)
			}
			svcCanvas := c.Services()
			buildContextMenu := func(m *ui.Menu) {
				canCopy := s.hasNonEmptySelection() || s.hasFocusedAtomicBlock()
				canSelectAll := s.doc != nil && len(s.doc.Blocks) > 0
				if !readOnly {
					if m.Item(theme.Tr("剪切", "Cut")).Disabled(!canCopy).Chosen() {
						s.CutSelection(svcCanvas)
					}
					if m.Item(theme.Tr("拷贝", "Copy")).Disabled(!canCopy).Chosen() {
						s.CopySelection(svcCanvas)
					}
					if m.Item(theme.Tr("粘贴", "Paste")).Chosen() {
						s.PasteFromClipboard(svcCanvas, svcCanvas.ReadClipboard(), false)
					}
					if m.Item(theme.Tr("粘贴并匹配样式", "Paste and match style")).Chosen() {
						s.PastePlainFromClipboard(svcCanvas, svcCanvas.ReadClipboard(), false)
					}
					if m.Item(theme.Tr("删除", "Delete")).Disabled(!canCopy).Chosen() {
						if s.hasNonEmptySelection() {
							s.DeleteSelection()
						} else if s.hasFocusedAtomicBlock() {
							s.deleteBlock(s.focusedBlock)
						}
					}
					m.Separator()
					if m.Item(theme.Tr("全选", "Select all")).Disabled(!canSelectAll).Chosen() {
						s.SelectAllBlocks()
					}
				} else {
					if m.Item(theme.Tr("拷贝", "Copy")).Disabled(!canCopy).Chosen() {
						s.CopySelection(svcCanvas)
					}
					m.Separator()
					if m.Item(theme.Tr("全选", "Select all")).Disabled(!canSelectAll).Chosen() {
						s.SelectAllBlocks()
					}
				}
				s.appendInlinePathContextMenu(m, svcCanvas, "canvas")
				if s.ExtraContextItems != nil {
					if extra := s.ExtraContextItems(); len(extra) > 0 {
						m.Separator()
						add := func(m *ui.Menu, entries []ContextMenuExtra) {
							for _, ex := range entries {
								if ex.Label == "" {
									continue
								}
								it := m.Item(ex.Label)
								if ex.Icon != nil {
									it.Icon(ex.Icon)
								}
								if it.Chosen() && ex.OnChoose != nil {
									ex.OnChoose()
								}
							}
						}
						n := min(len(extra), bui.InlinePluginActions)
						add(m, extra[:n])
						if n < len(extra) {
							m.Submenu(bui.MorePluginActionsLabel(), func(sub *ui.Menu) { add(sub, extra[n:]) })
						}
					}
				}
			}
			bui.ContextMenu(col, buildContextMenu)
			s.updateCanvasMouseSelection(c, root, col, readOnly)
			// Visible paragraphs register again below. Retain just the one
			// being handed from the reading surface to the active input.
			for id := range s.readLayouts {
				if s.focusedBlock < 0 || s.focusedBlock >= len(s.doc.Blocks) || s.doc.Blocks[s.focusedBlock].ID != id {
					delete(s.readLayouts, id)
				}
			}

			col.Children(func() {
				// Top margin spacer preserved for layout symmetry; clicks & marquee drags handled by editor-canvas.
				if !readOnly {
					ui.Box(c.Key("editor-top-margin")).Absolute().Top(0).Left(0).Right(0).Height(topPad).
						Cursor(ui.CursorText)
				}

				s.renderInlineTitle(c, readOnly)

				scrolling := false
				nextHover := -1
				flow := ui.Column(c.Key("editor-flow")).FillWidth()
				if !s.embedded && !s.notePreview {
					flow.MaxWidth(outerMaxW)
				} else if s.notePreview && s.previewMaxW > 0 {
					flow.MaxWidth(s.previewMaxW)
				}
				flow.Children(func() {
					s.inBlockFlow = true
					defer func() { s.inBlockFlow = false }()
					virtSig := viewportWidth*1000 + s.zoom()
					if s.fullBodyW > 0 {
						virtSig = -virtSig // full-width rows wrap differently at the same pane width
					}
					nBlocks := len(s.doc.Blocks)
					virtThreshold := virtualizeBlockThreshold
					if s.blockViews.remote != nil {
						// Even ten image blocks can span many screens. Only mount
						// the viewport, its overscan and active selection endpoints.
						virtThreshold = 0
					} else if s.notePreview || s.embedded {
						virtThreshold = 20
					} else if s.minimal {
						virtThreshold = 30
					}
					canVirt := (!s.embedded || s.readOnly) && (!bui.IsProbeEnabled() || forceVirtInTests) &&
						(nBlocks > virtThreshold || shouldVirtualizeLargeBlocks(s.doc.Blocks, s.virtIndex != nil))
					if !canVirt {
						s.settleVirtDebt()
						s.virtIndex = nil
					}
					s.lastVirtSig = virtSig
					s.virtReady = true

					if s.scrollInputSeen {
						s.scrollInputSeen = false
						s.lastScrollInputAt = c.Now()
					}
					scrolling = s.IsScrollingForHover(c.Now())
					s.blockViews.scrolling = s.blockViews.remote != nil && scrolling
					var frameMeta []frameBlockMeta
					if !canVirt || len(s.folded) > 0 || s.currentDragVirtKey() != 0 {
						frameMeta = s.prepareFrameBlocks()
					}
					renderIdx := func(i int) {
						if s.doc == nil || i < 0 || i >= len(s.doc.Blocks) {
							c.Invalidate()
							return
						}
						if frameMeta != nil && i < len(frameMeta) && frameMeta[i].Hidden {
							return
						}
						if handled, hov := s.renderInlineAIPreviewRow(c, i, readOnly); handled {
							if hov {
								nextHover = i
							}
							return
						}
						if canVirt {
							s.virtIndex.drawing[s.doc.Blocks[i].ID] = struct{}{}
						}
						meta := s.frameBlockMetaAt(i, frameMeta)
						hovered := s.renderBlockRowMeta(c, i, readOnly, meta, &pal)
						if hovered {
							nextHover = i
						}
					}

					if canVirt {
						vi := s.ensureVirtIndex(virtSig, frameMeta)
						vi.beginFrame()
						vi.flowTop = topPad + s.inlineTitleHeight
						if fb := flow.Bounds(); fb.W > 0 {
							vi.flowW = fb.W
							if s.hasCanvasOrigin {
								vi.flowX = fb.X - s.canvasLayoutOrigin.X
								vi.flowTop = fb.Y - s.canvasLayoutOrigin.Y
							}
						} else if vi.flowW <= 0 {
							vi.flowW = min(s.viewportWidth, outerMaxW)
						}

						// Pre-seed scroll Y on the very first frame of a notePreview jump so
						// the virtualized window immediately lands on the matched block without
						// laying out hundreds of preceding blocks first.
						if s.notePreview && s.jump.pending && s.jump.block != 0 && s.bodyScroll.Y == 0 {
							if targetIdx := s.blockIndexByID(s.jump.block); targetIdx > 0 {
								limit := min(targetIdx, 2000)
								for k := 0; k < limit; k++ {
									if !vi.isMeasured(k) {
										vi.setHeight(k, s.estimateVirtBlockHeight(&s.doc.Blocks[k]), false)
									}
								}
								estY := vi.flowTop + vi.offsetY(targetIdx) - s.jumpTopClearance()
								if targetIdx < len(s.doc.Blocks) && s.jump.startRune > 0 {
									tb := &s.doc.Blocks[targetIdx]
									if tb.Kind == model.BlockCode || tb.Kind == model.BlockRawHTML {
										estY += s.codeVirtRuneOffsetY(tb.ID, tb.Code, s.jump.startRune, s.scale(codeHeaderPad))
									}
								}
								if estY > 0 {
									s.bodyScroll.Y = estY
								}
							}
						}

						var visTopY, visBotY float32
						if s.embedded {
							vi.debt = 0
							_, winH := c.Size()
							if winH <= 0 {
								winH = s.viewportHeight
							}
							if winH <= 0 {
								winH = 900
							}
							overscan := max(winH*0.6, 480)
							cb := col.Bounds()
							if cb.W > 0 && cb.H > 0 {
								localTop := max(-cb.Y, 0)
								localBot := max(winH-cb.Y, 0)
								visTopY = max(localTop-vi.flowTop-overscan, 0)
								visBotY = max(localBot-vi.flowTop+overscan, 0)
							} else {
								visTopY = 0
								visBotY = winH + overscan
							}
						} else {
							viewH := s.scrollRect.H
							if viewH <= 0 {
								viewH = s.viewportHeight
							}
							if viewH <= 0 {
								viewH = 900
							}
							if vi.debt != 0 && s.canSettleVirtDebt(c.Now()) {
								s.settleVirtDebt()
							}
							overscan := max(viewH*0.5, 400)
							logicalY := s.bodyScroll.Y + vi.debt
							visTopY = max(logicalY-vi.flowTop-overscan, 0)
							visBotY = max(logicalY-vi.flowTop+viewH+overscan, 0)
						}
						visStart := vi.findIndexAtY(visTopY)
						visEnd := vi.findIndexAtY(visBotY)
						if visEnd < visStart {
							visEnd = visStart
						}
						if visEnd >= nBlocks {
							visEnd = nBlocks - 1
						}

						pinned := s.collectPinnedVirtIndices(nBlocks)
						cursor := 0
						initialHeight := vi.totalHeight()
						// A narrower layout can leave tall estimates behind. If rows
						// shrink on mount, a spacer can land inside the viewport,
						// even between two painted rows when one is pinned. Rebuild
						// from the measured heights without waiting for more input.
						drawGap := func(first int, height float32) {
							gap := ui.Box(c.Key(virtBlockSpanKey{first: s.doc.Blocks[first].ID})).FillWidth().Height(height)
							if !s.embedded && height > 0 {
								prev := gap.Bounds()
								gap.Draw(func(_ *ui.Painter, r ui.Rect) {
									view := s.scrollRect
									// Stop retrying if neither layout nor measurements changed.
									if r.Y < view.Y+view.H && r.Y+r.H > view.Y &&
										(!nearDocRect(prev, r) || vi.totalHeight() != initialHeight) {
										c.Invalidate()
									}
								})
							}
						}
						emitGap := func(lo, hi int) {
							curLen := len(s.doc.Blocks)
							if hi > curLen {
								hi = curLen
							}
							if hi <= lo || lo < 0 || lo >= curLen {
								return
							}
							h := vi.rangeHeight(lo, hi)
							if h > 0 {
								drawGap(lo, h)
							}
						}
						emitIdx := func(idx int) {
							if idx < cursor {
								return
							}
							if idx > cursor {
								emitGap(cursor, idx)
							}
							renderIdx(idx)
							cursor = idx + 1
						}

						p := 0
						for p < len(pinned) && pinned[p] < visStart {
							emitIdx(pinned[p])
							p++
						}
						// The gap right above the rendered window absorbs the height
						// blocks above the viewport gained since their estimate.
						gapH := vi.rangeHeight(cursor, visStart)
						if vi.debt != 0 && (visStart <= cursor || gapH-vi.debt < 0) {
							s.settleVirtDebt()
						}
						vi.debtFrom = visStart
						vi.gapped = visStart > cursor && gapH > 0
						vi.debtRoom = 0
						if vi.gapped && cursor >= 0 && cursor < len(s.doc.Blocks) {
							vi.debtRoom = gapH - vi.debt
							drawGap(cursor, vi.debtRoom)
							cursor = visStart
						} else if visStart > cursor {
							cursor = visStart
						}
						for i := visStart; i <= visEnd; i++ {
							renderIdx(i)
						}
						if visEnd+1 > cursor {
							cursor = visEnd + 1
						}
						for p < len(pinned) {
							if pinned[p] >= cursor {
								emitIdx(pinned[p])
							}
							p++
						}
						if cursor < nBlocks {
							emitGap(cursor, nBlocks)
						}
						vi.endFrame()
					} else {
						for i := 0; i < nBlocks; i++ {
							renderIdx(i)
						}
					}
				})
				s.flushPendingBlockDrop(c)
				s.flushDeferredFlowMutations(c)
				s.settleOrphanedTextDrag(c)

				// Bottom blank space: clicking creates/focuses a trailing paragraph; dragging box-selects blocks.
				blankHovered, tailHovered := false, false
				if !readOnly {
					margin := ui.Box(c.Key("editor-bottom-margin")).FillWidth().MaxWidth(outerMaxW).
						MinHeight(bottomMinH).Grow(1).Cursor(ui.CursorText)
					blankHovered = margin.Hovered()
				}
				if s.annotExtraBottom > 0 {
					tail := ui.Box(c.Key("editor-annotation-tail")).FillWidth().Height(s.annotExtraBottom).Shrink(0)
					tailHovered = tail.Hovered()
				}
				if !readOnly && bottomPad > 0 {
					pad := ui.Box(c.Key("editor-bottom-pad")).FillWidth().Height(bottomPad).Shrink(0)
					if !s.embedded {
						pad.MaxWidth(outerMaxW)
					}
					blankHovered = pad.Hovered() || blankHovered
				}
				if scrolling {
					s.hoveredBlock = -1
					s.trailingPlus = false
				} else {
					nextHover = s.updateTrailingAddHover(c, root, nextHover, readOnly, blankHovered, tailHovered)
					if nextHover != s.hoveredBlock {
						s.hoveredBlock = nextHover
						c.Invalidate()
					}
				}
			})
		}

		if s.embedded {
			col := ui.Box(c.Key("embedded-input-obs")).Fill().ObserveInput(s.onScrollObserveInput)
			col.Children(renderCanvas)
		} else {
			// Main scrollable document body
			scroll := bui.Scroll(c.Key("editor-scroll"), &s.bodyScroll).Fill().
				ObserveInput(s.onScrollObserveInput)
			if sb := scroll.Bounds(); sb.W > 0 && sb.H > 0 {
				s.scrollRect = sb
			}
			renderedScrollRect := s.scrollRect
			scroll.Draw(func(p *ui.Painter, r ui.Rect) {
				s.scrollRect = r
				s.paintBackground(p, r, pal, animEdgeL, animEdgeR)
			})
			scroll.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				s.scrollRect = r
				if !nearDocRect(r, renderedScrollRect) {
					c.Invalidate()
				}
			})
			scroll.Children(renderCanvas)
			s.applyPendingScrollRestore(c)
		}

		if s.needsDetachedSelectionFocus() {
			svc := c.Services()
			caret := s.detachedCaretRect()
			multiFocus := ui.Box(c.Key("multi-sel-focus:"+s.notePath)).Absolute().Left(0).Top(0).Size(0, 0).
				Bind(&s.detachedFocus).TabStop(false).FocusRing(false).TextCaret(caret).
				HandleInput(func(ev ui.InputEvent) bool {
					return s.handleMultiSelectionInput(svc, ev)
				})
			if s.multiSelFocusPending {
				multiFocus.Focus(ui.FocusOptions{PreventScroll: true})
				s.multiSelFocusPending = false
			}
			multiFocused := multiFocus.Focused()
			if multiFocused {
				s.frameTabChildFocused = true
			}
			if !multiFocused && !s.multiSelFocusPending {
				s.detachedCompose = ""
			}
			if !readOnly && s.detachedCompose != "" && multiFocused && c.WindowActive() {
				ui.Box(c.Key("multi-sel-compose")).Absolute().Left(caret.X).Top(caret.Y).
					Padding(bui.MenuPx(theme.Space2), bui.MenuPx(theme.Space6)).Radius(bui.MenuPx(theme.RadiusXS)).
					Background(pal.Paper).Border(1, pal.Accent).IgnoreInput(true).
					Children(func() {
						ui.Text(c, s.detachedCompose).FontSize(bui.MenuPx(theme.FontBody)).TextColor(pal.Text).SingleLine()
					})
			}
		} else {
			s.detachedCompose = ""
		}

		// Render floating overlays
		s.renderTrailingAddOverlay(c, readOnly)
		s.renderBoxSelectMarquee(c)
		s.renderFindBar(c)
		s.renderImageToolbarOverlay(c)
		s.renderSelectionToolbar(c)
		s.renderBlockMenuOverlay(c)
		s.renderSearchPickerOverlay(c)
		s.renderCodeLangMenuOverlay(c)
		s.renderCalloutMenuOverlay(c)
		s.renderTableMenuOverlay(c)
		s.renderInlineAIPanel(c)
		s.pollAnnotationGeneration()
		s.renderAnnotationRail(c)
		// The outline floats above the document and annotation rail, below window popups.
		s.renderOutlineRail(c)
		s.renderAnnotationReactionPicker(c)
		if s.frameAnnotations.hovered != s.hoveredAnnotID {
			s.hoveredAnnotID = s.frameAnnotations.hovered
			c.Invalidate()
		}
		s.renderMediaLightbox(c)
		s.renderMindMapFullscreen(c, readOnly)
		s.renderMindMapTutorialOverlay(c, readOnly)
		s.renderHoveredPathTooltip(c)
		// MindMaps rendered this frame report Tab ownership via frameTabChildFocused;
		// a MindMap that stopped rendering cannot leave a stale claim behind.
		if s.rootHandle.FocusWithin(c) && !s.frameTabChildFocused {
			root.Shortcut(0, ui.KeyTab)
			root.Shortcut(ui.Shift, ui.KeyTab)
		}
		if s.hasMenuPopupOpen() && !s.outlineInputHandle.Focused(c) {
			bui.ReserveMenuNavKeys(c)
			c.Shortcut(0, ui.KeyTab)
			c.Shortcut(ui.Shift, ui.KeyTab)
		} else if s.outlinePanelCapturesNav(c) && !s.outlineInputHandle.Focused(c) {
			s.reserveOutlineNavKeys(c)
		}
	})
	s.maybePersistScrollY(c.Now())
}

func (s *Session) focusOrInsertBottomParagraph() {
	s.insertOrFocusBottomParagraph()
}

// HasAnnotationInputFocused reports whether the floating annotation composer or
// an in-place annotation card editor currently holds keyboard focus.
func (s *Session) HasAnnotationInputFocused(c *ui.Context) bool {
	return s.commentHandle.Focused(c) || s.editingHandle.Focused(c)
}

var findShortcut = func() *atomic.Value { v := &atomic.Value{}; v.Store("cmd-f"); return v }()

// SetFindShortcut sets the chord that opens find-in-note for every editor session.
func SetFindShortcut(spec string) {
	if strings.TrimSpace(spec) == "" {
		spec = "cmd-f"
	}
	findShortcut.Store(spec)
}

// FindShortcut returns the active find chord shared by note and source editors.
func FindShortcut() string {
	return findShortcut.Load().(string)
}

func (s *Session) isFindShortcut(mods ui.Modifiers, key ui.Key) bool {
	m, k, ok := bui.ParseShortcut(FindShortcut())
	return ok && m == mods && k == key
}

func (s *Session) handleGlobalShortcuts(c *ui.Context, readOnly bool) {
	if s.lightbox.Open {
		return
	}
	if s.HasMindMapFullscreen() {
		if s.previewMedia == nil && bui.MatchShortcut(c, FindShortcut()) && s.openMindMapFind(c) {
			c.Invalidate()
		}
		return
	}
	svc := c.Services()
	annotInputFocused := s.HasAnnotationInputFocused(c)
	mindMapFocused := s.HasMindMapFocus(c)
	inlineTitleFocused := s.InlineTitleFocused(c)
	if inlineTitleFocused {
		s.frameTabChildFocused = true
	}
	// Only register window-level clipboard/selectAll shortcuts when no editor input
	// holds focus; otherwise c.Shortcut claims the key in mygo before RichInput /
	// multi-sel-focus HandleInput can handle single-block Cmd+X or staged table Cmd+A.
	canGlobalClip := !s.externalFocus && s.inlineAI == nil && !s.hasVisibleFindBar() && !s.HasFocus(c) && !c.FocusTakesText() && !mindMapFocused && !inlineTitleFocused
	if canGlobalClip && (s.hasNonEmptySelection() || s.hasFocusedAtomicBlock()) && (c.Shortcut(ui.Cmd, ui.KeyC) || (!theme.IsMacOS() && c.Shortcut(ui.Ctrl, ui.KeyInsert))) {
		s.CopySelection(svc)
	}
	if s.previewMedia != nil || s.findBarHidden {
		return
	}
	if bui.MatchShortcut(c, FindShortcut()) {
		if s.openMindMapFind(c) {
			c.Invalidate()
			return
		}
		s.ToggleFind()
	}
	if bui.MatchShortcut(c, bui.FindReplaceShortcut()) {
		s.OpenFindReplace()
	}
	if s.findOpen && !s.HasMindMapFindActive(c) {
		if theme.IsMacOS() {
			if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyG) {
				s.FindPrev()
			} else if c.Shortcut(ui.Cmd, ui.KeyG) {
				s.FindNext()
			}
		} else {
			if c.Shortcut(ui.Shift, ui.KeyF3) {
				s.FindPrev()
			} else if c.Shortcut(0, ui.KeyF3) {
				s.FindNext()
			}
		}
	}
	outlineInputFocused := s.outlineInputHandle.Focused(c)
	mindMapOwnsEsc := s.HasMindMapEscapeOwner(c)
	outlineOwnsEsc := s.outlinePanelCapturesNav(c) || (s.HasOutlinePanelOpen() && (s.isAnyInputComposing() || s.frameCodeComposing))
	if !annotInputFocused && !outlineInputFocused && !mindMapOwnsEsc && !outlineOwnsEsc && !inlineTitleFocused && !s.searchPickerFocused(c) && c.Shortcut(0, ui.KeyEscape) {
		if s.dragBlockID != 0 {
			s.cancelBlockDrag()
		} else if s.isTableExtending() {
			s.cancelTableExtend()
		} else if s.inlineAI != nil {
			s.aiEscape()
		} else if s.searchPicker != nil {
			s.cancelSearchPicker()
		} else if s.findOpen {
			s.CloseFind()
		} else if s.editingAnnotID != "" {
			s.editingAnnotID = ""
			s.editingFocusPending = false
		} else if s.hasAnyOverlayOpen() {
			s.closeTransientOverlays()
		}
	}
	// View-only collaborators have no editable input to handle Select All.
	// Keep selection and copy available while blocking mutations below.
	if canGlobalClip && (!readOnly || s.IsCollabReadOnly()) && !s.hasBlockingOverlay() && c.Shortcut(ui.Cmd, ui.KeyA) {
		s.SelectCurrentBlockOrAll()
	}
	if readOnly || s.externalFocus {
		return
	}
	if s.rootHandle.FocusWithin(c) && !s.hasBlockingOverlay() && !mindMapFocused && !inlineTitleFocused {
		for _, mods := range []ui.Modifiers{ui.Alt, ui.Cmd | ui.Alt} {
			if c.Shortcut(mods, ui.KeyUp) {
				s.rangeShortcut(mods, ui.KeyUp)
				return
			}
			if c.Shortcut(mods, ui.KeyDown) {
				s.rangeShortcut(mods, ui.KeyDown)
				return
			}
		}
		if c.Shortcut(ui.Cmd, ui.KeyD) {
			s.rangeShortcut(ui.Cmd, ui.KeyD)
			return
		}
	}
	if !mindMapFocused && !inlineTitleFocused {
		if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Cmd, ui.KeyY) {
			s.Redo()
		} else if c.Shortcut(ui.Cmd, ui.KeyZ) {
			s.Undo()
		}
	}
	if !annotInputFocused && !mindMapFocused && !inlineTitleFocused {
		for _, sc := range [...]struct {
			mods ui.Modifiers
			key  ui.Key
		}{
			{ui.Cmd, ui.KeyB}, {ui.Cmd, ui.KeyI}, {ui.Cmd, ui.KeyU}, {ui.Cmd, ui.KeyE},
			{ui.Cmd | ui.Shift, ui.KeyX}, {ui.Cmd | ui.Shift, ui.KeyS},
		} {
			if c.Shortcut(sc.mods, sc.key) {
				// 统一走 handleInlineFormatShortcut，共用只读 / 菜单 / 输入法守卫。
				s.handleInlineFormatShortcut(sc.mods, sc.key)
			}
		}
	}
	if canGlobalClip && (s.hasNonEmptySelection() || s.hasFocusedAtomicBlock()) && (c.Shortcut(ui.Cmd, ui.KeyX) || (!theme.IsMacOS() && c.Shortcut(ui.Shift, ui.KeyDelete))) {
		s.CutSelection(svc)
	}
	if canGlobalClip && (c.Shortcut(ui.Cmd|ui.Shift, ui.KeyV) || c.Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyV)) {
		s.PastePlainFromClipboard(svc, svc.ReadClipboard(), false)
	}
	if canGlobalClip && (c.Shortcut(ui.Cmd, ui.KeyV) || (!theme.IsMacOS() && c.Shortcut(ui.Shift, ui.KeyInsert))) {
		s.PasteFromClipboard(svc, svc.ReadClipboard(), false)
	}
	if !mindMapFocused && !inlineTitleFocused {
		s.handleGlobalBlockShortcuts(c)
	}
}

func blockMargins(b *model.Block) (top, bottom float32) {
	if b == nil {
		return 9.6, 9.6
	}
	switch b.Kind {
	case model.BlockHeading1:
		return 0, 8
	case model.BlockHeading2:
		return 35.2, 11
	case model.BlockHeading3:
		return 25.2, 7.2
	case model.BlockHeading4:
		return 20.8, 4.8
	case model.BlockHeading5, model.BlockHeading6:
		return 16.8, 3.5
	case model.BlockQuote:
		return 12.8, 12.8
	case model.BlockDivider:
		return 16.5, 16.5
	default:
		return 9.6, 9.6
	}
}

func blockGutterSpacing(prev, cur *model.Block) float32 {
	if prev == nil {
		return 0
	}
	if prev.Kind.IsList() && cur.Kind.IsList() {
		return 4
	}
	_, above := blockMargins(prev)
	below, _ := blockMargins(cur)
	if prev.Kind == model.BlockHeading1 && !cur.Kind.IsHeading() && cur.Kind != model.BlockDivider && cur.Kind != model.BlockTable {
		below = 0
	}
	if prev.Kind == model.BlockTable {
		nextMT := below
		if cur.Kind == model.BlockTable {
			nextMT = 18
		}
		return max(10+nextMT-24, 0)
	}
	if cur.Kind == model.BlockTable {
		return max(above, 2) + 16
	}
	return max(above, below)
}

func minimalBlockMargins(b *model.Block) (top, bottom float32) {
	if b == nil {
		return 8, 8
	}
	switch b.Kind {
	case model.BlockHeading1:
		return 0, 6
	case model.BlockHeading2:
		return 18, 6
	case model.BlockHeading3:
		return 14, 5
	case model.BlockHeading4:
		return 12, 4
	case model.BlockHeading5, model.BlockHeading6:
		return 10, 3
	case model.BlockQuote:
		return 10, 10
	case model.BlockDivider:
		return 12, 12
	default:
		return 8, 8
	}
}

func (s *Session) blockGap(prev, cur *model.Block) float32 {
	if !s.minimal {
		return blockGutterSpacing(prev, cur) * s.zoom()
	}
	if prev == nil {
		return 0
	}
	if prev.Kind.IsList() && cur.Kind.IsList() {
		return 4
	}
	_, above := minimalBlockMargins(prev)
	below, _ := minimalBlockMargins(cur)
	if prev.Kind == model.BlockHeading1 && !cur.Kind.IsHeading() && cur.Kind != model.BlockDivider && cur.Kind != model.BlockTable {
		below = 0
	}
	if prev.Kind == model.BlockTable {
		nextMT := below
		if cur.Kind == model.BlockTable {
			nextMT = 14
		}
		return max(10+nextMT-24, 0)
	}
	if cur.Kind == model.BlockTable {
		return max(above, 2) + 12
	}
	return max(above, below)
}

func (s *Session) isInlineAIPreviewIndex(idx int) bool {
	if s.inlineAI == nil {
		return false
	}
	lo := min(s.inlineAI.TargetAnchor.Block, s.inlineAI.TargetHead.Block)
	hi := max(s.inlineAI.TargetAnchor.Block, s.inlineAI.TargetHead.Block)
	return idx >= lo-1 && idx <= hi+1
}

func (s *Session) canVirtualizeBlock(idx int, id model.BlockID) (ui.Rect, bool) {
	if idx == 0 || idx == len(s.doc.Blocks)-1 || idx == s.focusedBlock || idx == s.hoveredBlock {
		return ui.Rect{}, false
	}
	if s.dragBlockID != 0 || s.jump.block == id {
		return ui.Rect{}, false
	}
	if s.isMouseDragging() && idx == s.mouseOriginBlock {
		return ui.Rect{}, false
	}
	if s.hasNonEmptySelection() {
		a, b := s.orderedSelection()
		if (idx >= a.Block-1 && idx <= a.Block+1) || (idx >= b.Block-1 && idx <= b.Block+1) {
			return ui.Rect{}, false
		}
	}
	if s.blockMenu != nil && idx == s.blockMenu.BlockIdx {
		return ui.Rect{}, false
	}
	if s.isInlineAIPreviewIndex(idx) {
		return ui.Rect{}, false
	}
	if s.findOpen && s.findCurrent >= 0 && s.findCurrent < len(s.findMatches) && s.findMatches[s.findCurrent].BlockIdx == idx {
		return ui.Rect{}, false
	}
	if s.calloutMenuBlock == id || s.codeLangMenuBlock == id || s.tableMenuBlock == id || s.imagePopBlock == id || s.imgResizeBlock == id || s.isTableExtendingBlock(id) {
		return ui.Rect{}, false
	}
	r, ok := s.blockRect(id)
	if !ok || r.H <= 0 {
		return ui.Rect{}, false
	}
	overscan := max(s.scrollRect.H*1.5, 900)
	if r.Y+r.H < s.scrollRect.Y-overscan || r.Y > s.scrollRect.Y+s.scrollRect.H+overscan {
		return r, true
	}
	return ui.Rect{}, false
}

func (s *Session) renderBlockRow(c *ui.Context, idx int, readOnly bool) bool {
	var prev *model.Block
	for p := idx - 1; p >= 0; p-- {
		if !s.isBlockHiddenByFold(p) {
			prev = &s.doc.Blocks[p]
			break
		}
	}
	pal := theme.Ocean()
	return s.renderBlockRowMeta(c, idx, readOnly, frameBlockMeta{
		PrevVisible: prev,
		List:        s.computeListCtx(idx),
	}, &pal)
}

// The draw callbacks for all blocks in a frame share the same palette.
func (s *Session) renderBlockRowMeta(c *ui.Context, idx int, readOnly bool, meta frameBlockMeta, pal *theme.Palette) bool {
	b := &s.doc.Blocks[idx]
	id := b.ID

	isCollapsedDrag := s.isCollapsedDragRow(id)
	topGap := s.blockGap(meta.PrevVisible, b)
	bandBleed := s.bandBleed()
	leftPad := float32(0)
	if s.minimal && !s.flushRows {
		leftPad = minimalLeftInset
	}
	rightPad := s.rightContentInset()

	isAtomic := b.Kind == model.BlockImage || b.Kind == model.BlockDivider
	row := ui.Column(c.Key(id)).FillWidth().Padding(topGap, rightPad, 0, leftPad)
	s.recordBlockLayoutBounds(id, row)
	if rb := row.Bounds(); rb.H > 0 {
		s.recordVirtMeasuredHeight(idx, rb.H)
	}
	if !readOnly {
		if isAtomic {
			row.Cursor(ui.CursorDefault)
		} else {
			row.Cursor(ui.CursorText)
		}
	}
	isHovered := !s.IsScrollingForHover(c.Now()) && row.Hovered()
	isFocused := s.focusedBlock == idx
	hasBlockFocus := isFocused && isAtomic && (row.FocusWithin() || s.detachedFocus.Focused(c))
	hoveredForHandles := isHovered
	isHighlighted := s.jump.block == id && s.jump.row < 0
	deleteArmed := idx == 0 && s.firstLineDeleteArmed && s.canArmFirstLineDelete()

	dragTarget := s.dragActive && s.dragOverIdx == idx
	var highlightBand func(ui.Rect) ui.Rect
	if isHighlighted {
		leftGutter := s.leftContentGutter()
		rightInset := s.rightContentInset()
		padY := s.scale(theme.Space2)
		highlightBand = func(r ui.Rect) ui.Rect {
			return ui.Rect{
				X: r.X + leftGutter - bandBleed,
				Y: r.Y + topGap - padY,
				W: max(r.W-leftGutter-rightInset+2*bandBleed, 0),
				H: max(r.H-topGap+2*padY, 0),
			}
		}
		row.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(highlightBand(r), pal.EditorSelectionBG().Alpha(s.jumpAlpha), theme.RadiusSM)
		})
	}
	row.DrawOver(func(p *ui.Painter, r ui.Rect) {
		s.recordVirtMeasuredHeight(idx, r.H)
		if s.recordBlockWinRect(id, r) {
			if s.IsSelectionToolbarOpen() || s.inlineAI != nil || s.blockMenu != nil || s.calloutMenuBlock == id || len(s.frameAnnotations.right) > 0 {
				c.Invalidate()
			}
		}
		if bui.IsProbeEnabled() {
			bui.RecordBounds(fmt.Sprintf("block-%d", id), r)
		}
		if highlightBand != nil {
			band := highlightBand(r)
			p.Stroke(band, pal.Editor().JumpRing.Alpha(s.jumpAlpha), theme.RadiusSM, theme.JumpHighlightBorderW)
			bui.RecordBounds("outline-target-highlight", band)
		}
		if b.Kind == model.BlockCode && len(s.collabPeersSnapshot()) > 0 && s.isMindMapBlock(idx) {
			left := s.leftContentGutter()
			s.paintCollabObject(p, ui.Rect{X: r.X + left, Y: r.Y + topGap, W: r.W - left - rightPad, H: r.H - topGap}, idx, theme.RadiusSM, *pal)
		}
		if blockPeers := s.collabBlockPeers(idx); len(blockPeers) > 0 {
			paintCollabGutterRail(p, r, s.leftContentGutter(), topGap, blockPeers, *pal, time.Now())
		}
		if dragTarget {
			s.paintBlockDropMarker(p, r, b, *pal)
		}
	})
	if s.dragActive && s.dragBlockID == id {
		row.Opacity(theme.DraggingOpacity)
	}

	overlayBlocking := s.hasAnyOverlayOpen() || s.hoveredAnnotID != "" || s.imgResizeBlock != 0 || s.isTableExtending()
	isDraggingBlock := s.dragActive && s.dragBlockID != 0
	isDraggingAny := isDraggingBlock || s.isMouseActivelyDragging() || s.isTableExtending()
	tableWholeActive := b.Kind == model.BlockTable && s.isTableWholeSelected(id)
	showIdleHandles := !overlayBlocking && !isDraggingAny && !s.handlesSuppressedByPointer()
	// 块菜单从本块手柄打开时，手柄保持可见并高亮，作为菜单的锚点。
	gripMenuOpen := s.blockMenu != nil && s.blockMenu.Mode == menuHandle && s.blockMenu.BlockIdx == idx
	showHandles := !s.minimal && !readOnly && ((showIdleHandles && (hoveredForHandles || hasBlockFocus)) || (!overlayBlocking && s.dragBlockID == id) || tableWholeActive || gripMenuOpen)
	showBlankAdd := !s.minimal && !readOnly && showIdleHandles && (hoveredForHandles || s.hoveredBlock == idx)
	// A document that is just one blank line keeps its add button visible;
	// it enters by playing the hover animation once instead of popping in.
	soloBlank := !s.minimal && !readOnly && len(s.doc.Blocks) == 1 && isPlainEmptyParagraph(b) &&
		!overlayBlocking && !isDraggingAny
	soloIntro := false
	if soloBlank {
		showBlankAdd = true
		if s.soloAddID != id {
			s.soloAddID, s.soloAddAt = id, time.Now()
		}
		if time.Since(s.soloAddAt) < soloAddIntroDur {
			soloIntro = true
			c.Invalidate()
		}
	} else if s.soloAddID == id {
		s.soloAddID = 0
	}
	isFolded := !s.minimal && !readOnly && b.Kind.IsHeading() && s.folded[id]
	blankPara := isPlainEmptyParagraph(b)
	listCtx := meta.List

	gripHoverBG := pal.Editor().GripHoverBG

	row.Children(func() {
		if s.inlineAI != nil {
			s.paintInlineAIOutline(c, id, topGap)
		}
		var listFontSz, lineH float32
		if b.Kind.IsList() {
			var lh float32
			listFontSz, _, lh = s.textMetrics(b.Kind)
			lineH = listFontSz * lh
		}
		selfStemTop := float32(0)
		showSelfStem := b.Kind.IsList() && listCtx.HasSelfGuide && !isCollapsedDrag
		if showSelfStem {
			selfStemTop = topGap + listStemTopOffset(b.Kind, len(listCtx.Ancestors), listFontSz, lineH, s.zoom())
		}
		drawListGuides(c, id, listCtx, s.leftContentGutter(), s.zoom(), selfStemTop, showSelfStem)
		line := ui.Row(c.Key("row-inner")).FillWidth().AlignItems(ui.Start)
		line.Children(func() {
			if !s.minimal {
				// Keep the gutter width fixed as controls appear and disappear.
				showDeleteArm := !readOnly && !overlayBlocking && !isDraggingAny && deleteArmed
				showFold := !readOnly && b.Kind.IsHeading() && !overlayBlocking && (!isDraggingBlock || s.dragBlockID == id) && (showHandles || isFolded)
				hasGutterControls := showDeleteArm || (blankPara && showBlankAdd) || (!blankPara && showHandles) || showFold

				gutter := ui.Box(c.Key("gutter")).Width(s.handleWidth()).Height(0).Shrink(0).
					Margin(0, s.rowGap(), 0, 0)
				bui.DisableContextMenu(gutter)
				if hasGutterControls {
					gutter.Children(func() {
						btn24 := s.scale(24)
						handleTop := s.blockHandleTopScaled(idx, b)
						if isCollapsedDrag {
							handleTop = (s.scale(theme.HeightCompact) - btn24) * 0.5
						}
						icGutter := s.scale(theme.IconChrome)
						strip := ui.Row(c.Key("handle-strip")).Absolute().Left(0).Right(0).Top(handleTop).Height(btn24).
							Justify(ui.End).AlignItems(ui.Center).Gap(s.scale(2)).PassThrough().
							Transition(bui.GutterHandleTransition())
						strip.Children(func() {
							if showDeleteArm {
								delBtn := ui.ButtonBase(c.Key("first-line-delete-badge")).Size(btn24, btn24).Center().
									Radius(theme.RadiusSM).
									KeepFocus().Cursor(ui.CursorPointer).Label(theme.Tr("删除空行", "Delete empty line"))
								delHovered := delBtn.Hovered()
								delPressed := delBtn.Pressed()
								delBG := pal.DangerSurface
								if delPressed {
									delBG = pal.Danger.Alpha(0.22)
								}
								bui.AnimateSurfaceColors(delBtn, delBG, pal.Danger.Alpha(0.4), true)
								bui.TactileButton(delBtn, delHovered, delPressed, false)
								delKeyHint := theme.Tr("再按 ⌫ 或点击", "Press ⌫ or click")
								if !theme.IsMacOS() {
									delKeyHint = theme.Tr("再按 Backspace 或点击", "Press Backspace or click")
								}
								bui.TooltipTrigger(c, delBtn,
									delKeyHint,
									theme.Tr("删除首行", "to delete first line"),
									true,
								)
								delBtn.Children(func() {
									icons.DrawAnimated(c, icons.KeyBackspace, s.scale(theme.IconAction), pal.TintedIconColors(pal.Danger), delHovered || delPressed)
								})
								bui.Probe(delBtn, "first-line-delete-badge")
								if delBtn.Clicked() {
									s.pressJustBegan = false
									s.deferFlowMutation(func() {
										s.ConfirmFirstLineDelete()
									})
								}
							} else if blankPara {
								if showBlankAdd {
									addID := fmt.Sprintf("block-add-%d", id)
									optClick := theme.Tr("⌥ + 点击", "⌥ + Click")
									if !theme.IsMacOS() {
										optClick = theme.Tr("Alt + 点击", "Alt + Click")
									}
									addTip := bui.TooltipSpec{
										Rows: []bui.TooltipRow{
											{
												Trigger:     theme.Tr("点击", "Click"),
												TriggerTone: bui.TooltipToneAccent,
												Detail:      theme.Tr("打开插入菜单", "to open insert menu"),
											},
											{
												Trigger:     optClick,
												TriggerTone: bui.TooltipToneAccent,
												Detail:      theme.Tr("在上方插入空行", "to insert blank line above"),
											},
										},
									}
									addBtn := bui.IconButton(c, icons.Plus, bui.IconButtonOptions{
										ID:          addID,
										Label:       theme.Tr("插入块", "Insert block"),
										TooltipSpec: &addTip,
										Size:        btn24,
										IconSize:    icGutter,
										ForceHover:  soloIntro,
									})
									addBtn.KeepFocus()
									s.recordOverlayBtn(addID, addBtn)
									if addBtn.Clicked() {
										s.pressJustBegan = false
										if (addBtn.ClickModifiers()&ui.Alt) != 0 && !(idx == 0 && isFrontmatterBlock(0, &s.doc.Blocks[0])) {
											targetID := id
											s.deferFlowMutation(func() {
												targetIdx := s.blockIndexByID(targetID)
												if targetIdx < 0 || (targetIdx == 0 && isFrontmatterBlock(0, &s.doc.Blocks[0])) {
													return
												}
												s.pushUndo()
												s.spliceBlocks(targetIdx, targetIdx, []model.Block{{ID: model.NewBlockID(), Kind: model.BlockParagraph, Dirty: true}})
												s.FocusBlock(targetIdx)
												s.markDirty()
											})
										} else {
											s.FocusBlock(idx)
											trigger := s.blockTextRectValue(id)
											if trigger.W <= 0 {
												if r, ok := s.blockRect(id); ok && r.W > 0 {
													trigger = ui.Rect{
														X: r.X + s.leftContentGutter(),
														Y: r.Y + topGap,
														W: max(r.W-s.leftContentGutter()-s.rightContentInset(), 120),
														H: max(r.H-topGap, 24),
													}
												}
											}
											s.openSlashMenu(idx, trigger)
										}
									}
								}
							} else if showHandles {
								gripID := fmt.Sprintf("block-grip-%d", id)
								grip := ui.ButtonBase(c.Key(gripID)).Size(btn24, btn24).Center().
									Radius(theme.RadiusSM).KeepFocus().Label(theme.Tr("块操作", "Block menu"))
								gripPressed := grip.Pressed()
								gripActive := (s.dragBlockID == id && !s.dragCanceled) || gripMenuOpen
								gripHovered := grip.Hovered()
								if !gripActive && !gripPressed && s.blockMenu == nil && !tableWholeActive {
									clickDetail := theme.Tr("打开块菜单", "to open menu")
									if b.Kind == model.BlockTable {
										clickDetail = theme.Tr("选中整表边框", "to select table")
									} else if !(idx == 0 && isFrontmatterBlock(0, b)) &&
										(!b.PlainTextEquals("") || b.Code != "" || b.Kind == model.BlockImage || b.Kind == model.BlockDivider) {
										clickDetail = theme.Tr("转换块", "to turn into")
									}
									bui.RichTooltip(c, grip, bui.TooltipSpec{
										Rows: []bui.TooltipRow{
											{
												Trigger:     theme.Tr("拖动", "Drag"),
												TriggerTone: bui.TooltipToneAccent,
												Detail:      theme.Tr("调整块顺序", "to move"),
											},
											{
												Trigger:     theme.Tr("点击", "Click"),
												TriggerTone: bui.TooltipToneAccent,
												Detail:      clickDetail,
											},
										},
									})
								}
								if gripActive || gripPressed {
									grip.Cursor(ui.CursorGrabbing)
								} else {
									grip.Cursor(ui.CursorGrab)
								}
								gripBG := ui.Transparent
								gripBD := ui.Transparent
								if tableWholeActive {
									gripBG = pal.Selected
									gripBD = pal.SelectedBorder
								} else if gripActive || gripPressed || gripHovered {
									gripBG = gripHoverBG
								}
								bui.AnimateSurfaceColors(grip, gripBG, gripBD, tableWholeActive)
								bui.TactileButton(grip, gripHovered || gripActive || tableWholeActive, gripPressed, tableWholeActive)
								gripIcon := pal.DuoIconColors(pal.TextSecondary)
								if tableWholeActive {
									gripIcon = pal.LitDuoIconColors(pal.Text)
								} else if gripActive || gripPressed || gripHovered {
									gripIcon = pal.DuoIconColors(pal.Text)
								}
								grip.Children(func() {
									icons.DrawAnimated(c, icons.Drag, icGutter, gripIcon, tableWholeActive || gripActive || gripPressed || gripHovered)
								})
								bui.Probe(grip, gripID)
								s.recordOverlayBtn(gripID, grip)
								s.handleBlockGripGesture(c, grip, idx, id)
							}
							if showFold {
								tip := theme.Tr("折叠章节", "Collapse section")
								childCount := s.headingSectionChildCount(idx)
								var detail string
								if childCount > 0 {
									detail = fmt.Sprintf(theme.Tr("收起 %d 项", "Hide %d"), childCount)
								}
								if isFolded {
									tip = theme.Tr("展开章节", "Expand section")
									if childCount > 0 {
										detail = fmt.Sprintf(theme.Tr("展开 %d 项", "Show %d"), childCount)
									}
								}
								foldSpec := bui.TooltipSpec{
									Rows: []bui.TooltipRow{{
										Trigger:     tip,
										Detail:      detail,
										SplitDetail: detail != "",
									}},
								}
								foldID := fmt.Sprintf("block-fold-%d", id)
								foldBtn := ui.ButtonBase(c.Key(foldID)).Size(btn24, btn24).Center().
									Radius(theme.RadiusMD).Cursor(ui.CursorPointer).KeepFocus().
									Label(theme.Tr("折叠章节", "Toggle fold"))
								bui.RichTooltip(c, foldBtn, foldSpec)
								foldHover := foldBtn.Hovered()
								foldPress := foldBtn.Pressed()
								foldBG := ui.Transparent
								if foldPress {
									foldBG = pal.Selected
								} else if foldHover {
									foldBG = pal.Hover
								}
								bui.AnimateSurfaceColors(foldBtn, foldBG, ui.Transparent, false)
								bui.TactileButton(foldBtn, foldHover, foldPress, false)
								targetDeg := float32(90)
								if isFolded {
									targetDeg = 0
								}
								turnDeg := foldBtn.AnimateTo("foldTurn", targetDeg, bui.SpringTactile)
								foldBtn.Children(func() {
									rotWrap := ui.Box(c).Size(icGutter, icGutter).Shrink(0).Center()
									if turnDeg != 0 {
										rotWrap.Rotate(turnDeg)
									}
									rotWrap.Children(func() {
										ic := pal.HoverIconColors(foldHover || foldPress)
										icons.DrawAnimated(c, icons.ChevronRight, icGutter, ic, foldHover || foldPress)
									})
								})
								bui.Probe(foldBtn, foldID)
								if foldBtn.Clicked() {
									s.pressJustBegan = false
									s.toggleFold(id)
								}
							}
						})
					})
				}
			}

			// List / indent marker gutter (depth-aware bullets, accent numbers, paper-tag todo box)
			indentPx := float32(min(max(b.Indent, 0), 12)) * s.indentStep()
			markerW := s.markerWidth()
			if b.Kind.IsList() {
				marker := ui.Row(c.Key("marker")).Width(markerW+indentPx).Shrink(0).
					Padding(0, 0, 0, indentPx).AlignItems(ui.Start)
				bui.DisableContextMenu(marker)
				if b.Kind != model.BlockTodo {
					marker.Justify(ui.End)
				}
				marker.Children(func() {
					s.renderListMarker(c, idx, b, listCtx, listFontSz, lineH, readOnly)
				})
			} else if indentPx > 0 {
				ui.Box(c.Key("indent-pad")).Width(indentPx).Shrink(0)
			}

			// Standard 672px body column (scaled by editor zoom); all block kinds align to the paragraph text start.
			stdW := s.standardWidth()
			bodyMaxW := max(stdW-indentPx, s.scale(240))
			if b.Kind.IsList() {
				bodyMaxW = max(stdW-markerW-indentPx, s.scale(240))
			}
			// The gutter is fixed and the body is the row's only flexible child.
			// Start at its cap and shrink to fit. An auto width makes MyGo shape
			// every new paragraph twice more for min/max-content measurements.
			body := ui.Column(c.Key("body")).Width(bodyMaxW).Grow(1).Shrink(1).MinWidth(0).MaxWidth(bodyMaxW)
			body.Children(func() {
				if isCollapsedDrag {
					s.renderCollapsedDragBlock(c, idx, b)
				} else {
					s.renderBlockBody(c, line, idx, b, isFocused, isHovered, readOnly, deleteArmed)
				}
			})
		})
		if isHighlighted && s.jump.block == id {
			s.revealJump(c, topGap+s.matchLineOffsetInBlock(idx, b, topGap))
			s.jump.input = nil
		}
	})

	return isHovered
}

func (s *Session) renderBlockBody(c *ui.Context, line ui.Element, idx int, b *model.Block, isFocused, isHovered, readOnly, deleteArmed bool) {
	switch b.Kind {
	case model.BlockDivider:
		s.renderDividerBlock(c, idx, isFocused)
	case model.BlockImage:
		s.renderImageBlock(c, idx, b, isFocused, readOnly)
	case model.BlockTable:
		s.renderTableBlock(c, idx, b, isFocused, isHovered, readOnly)
	case model.BlockCode, model.BlockRawHTML:
		s.renderCodeBlock(c, idx, b, isFocused, isHovered, readOnly)
	default:
		if link := s.embedLink(b); link != "" {
			s.renderFileEmbed(c, line, idx, b, link, isFocused, isHovered, readOnly, deleteArmed)
		} else {
			s.renderRichTextBlock(c, line, idx, b, isFocused, isHovered, readOnly, deleteArmed)
		}
	}
	if !s.minimal {
		if b.Kind.IsHeading() && s.folded[b.ID] {
			if hiddenPeers := s.collabFoldedSectionPeers(idx); len(hiddenPeers) > 0 {
				s.renderFoldedCollabPeersBar(c, b.ID, hiddenPeers)
			}
		}
		s.renderBlockAnnotationsFoot(c, b)
	}
}

func (s *Session) renderDividerBlock(c *ui.Context, idx int, isFocused bool) {
	pal := theme.Ocean()
	_, _, _, isSel := s.blockSelectionSpanRange(idx)
	box := ui.Row(c.Key("divider")).FillWidth().Height(s.scale(18)).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	bui.DisableContextMenu(box)
	lineColor := pal.Hairline
	lineH := float32(1)
	if isSel || (isFocused && !s.canvasSelectingElsewhere(idx)) {
		lineColor = pal.Accent
		lineH = 2
	}
	if isSel {
		box.Background(pal.SelectionBG.Alpha(0.45)).Radius(theme.RadiusXS)
	}
	box.Children(func() {
		ui.Box(c.Key("hr-line")).FillWidth().Height(lineH).Background(lineColor)
	})
	box.DrawOver(func(p *ui.Painter, r ui.Rect) {
		s.paintCollabObject(p, r, idx, theme.RadiusXS, pal)
	})
	bui.Probe(box, fmt.Sprintf("divider-%d", s.doc.Blocks[idx].ID))
}

func resolvedEditorFont() string {
	return theme.ResolvedEditorFont()
}

func resolvedCodeFont() string {
	return theme.ResolvedCodeFont()
}

func blockTextMetrics(kind model.BlockKind) (fontSize float32, weight int, lineHeight float32) {
	switch kind {
	case model.BlockHeading1:
		return 28, theme.WeightTitle, 1.25
	case model.BlockHeading2:
		return 20, theme.WeightTitle, 1.3
	case model.BlockHeading3:
		return 17, theme.WeightTitle, 1.35
	case model.BlockHeading4:
		return 15, theme.WeightTitle, 1.4
	case model.BlockHeading5:
		return 14, theme.WeightTitle, 1.45
	case model.BlockHeading6:
		return 14, 500, 1.45
	default:
		_, _, lhMode := theme.Typography()
		return theme.FontEditor, theme.WeightRegular, lhMode.Factor() // 15px body
	}
}

func (s *Session) textMetrics(kind model.BlockKind) (fontSize float32, weight int, lineHeight float32) {
	if s.minimal {
		switch kind {
		case model.BlockHeading1:
			return 22, theme.WeightTitle, 1.28
		case model.BlockHeading2:
			return 19, theme.WeightTitle, 1.32
		case model.BlockHeading3:
			return 17, theme.WeightTitle, 1.36
		case model.BlockHeading4:
			return 16, theme.WeightTitle, 1.4
		case model.BlockHeading5:
			return 15, theme.WeightTitle, 1.45
		case model.BlockHeading6:
			return 14, 500, 1.45
		}
	}
	fontSize, weight, lh := blockTextMetrics(kind)
	return fontSize * s.zoom(), weight, lh
}

func (s *Session) renderRichTextBlock(c *ui.Context, line ui.Element, idx int, b *model.Block, isFocused, isHovered, readOnly, deleteArmed bool) {
	pal := theme.Ocean()
	dark := pal.Dark
	fontSize, weight, lh := s.textMetrics(b.Kind)

	wrap := ui.Column(c.Key("text-wrap")).FillWidth()
	qDepth := b.QuoteDepth
	if b.Kind == model.BlockQuote && qDepth < 1 {
		qDepth = 1
	}
	isCardContainer := false
	if dec, kind, ok := s.matchBlockDecorator(b); ok {
		st := pal.Callout(decoratorCalloutKind(dec, kind))
		wrap.Padding(s.scale(6), s.scale(12)).Radius(theme.RadiusMD).Background(st.BG).Border(1, st.Border)
		isCardContainer = true
	} else if b.Kind == model.BlockCallout {
		st := calloutTone(b.Callout, dark)
		wrap.Padding(s.scale(10), s.scale(16), s.scale(10), s.scale(44)).Radius(theme.RadiusMD).Background(st.BG).Border(1, st.Border)
		isCardContainer = true
	} else if qDepth > 0 {
		qStep := s.scale(16)
		qBarW := max(2, s.scale(3))
		wrap.Padding(s.scale(2), 0, s.scale(2), float32(qDepth)*qStep).BorderWidth(0, 0, 0, qBarW).BorderColor(pal.QuoteBar)
		if qDepth > 1 {
			qbCol := pal.QuoteBar
			depth := qDepth
			wrap.Draw(func(p *ui.Painter, r ui.Rect) {
				for d := 1; d < depth; d++ {
					bx := r.X + float32(d)*qStep
					p.Fill(ui.Rect{X: bx, Y: r.Y, W: qBarW, H: r.H}, qbCol, 0)
				}
			})
		}
	}
	if isCardContainer {
		if cardPeers := s.collabBlockPeers(idx); len(cardPeers) > 0 {
			now := time.Now()
			wrap.DrawOver(func(p *ui.Painter, r ui.Rect) {
				paintCollabCardFrame(p, r, theme.RadiusMD, cardPeers, pal, now, false)
				paintCollabBadgeRow(p, r.X+r.W-6, r.Y+4, r, cardPeers, nil, pal, now, true)
			})
		}
	}

	wrap.Children(func() {
		if b.Kind == model.BlockCallout {
			st := calloutTone(b.Callout, dark)
			open := s.calloutMenuBlock == b.ID
			curKind := b.Callout
			if curKind == "" {
				curKind = model.CalloutNote
			}
			cBtnSz := s.scale(26)
			// 图标与首行文字垂直居中对齐
			hdrTop := s.calloutFirstLineCenter(fontSize, lh) - cBtnSz/2
			hdr := ui.Row(c.Key("callout-hdr")).Absolute().Top(hdrTop).Left(s.scale(10)).Height(cBtnSz).
				AlignItems(ui.Center)
			bui.DisableContextMenu(hdr)
			hdr.Children(func() {
				toggleMenu := func() {
					if readOnly {
						return
					}
					if s.calloutMenuBlock == b.ID {
						s.calloutMenuBlock = 0
					} else {
						s.calloutMenuBlock = b.ID
						s.calloutMenuIndex = 0
						for i, k := range allCalloutKinds {
							if k == curKind {
								s.calloutMenuIndex = i
								break
							}
						}
					}
				}
				iconID := fmt.Sprintf("callout-icon-%d", b.ID)
				iconBtn := ui.ButtonBase(c.Key(iconID)).Size(cBtnSz, cBtnSz).Center().
					Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(calloutLabel(curKind))
				iconHovered := iconBtn.Hovered()
				iconPressed := iconBtn.Pressed()
				iconBG, iconBD := ui.Transparent, ui.Transparent
				if open {
					iconBG, iconBD = pal.Paper, st.Accent
				} else if iconHovered || iconPressed {
					iconBG, iconBD = pal.Paper, st.Border
				}
				bui.AnimateSurfaceColors(iconBtn, iconBG, iconBD, true)
				bui.TactileButton(iconBtn, iconHovered, iconPressed, false)
				iconBtn.Children(func() {
					calloutIC := pal.TintedIconColors(st.Accent)
					calloutIC.Fill = st.IconFill
					icons.DrawAnimated(c, calloutIcon(curKind), s.scale(16), calloutIC, open || iconHovered || iconPressed)
				})
				bui.Probe(iconBtn, "callout-icon")
				s.recordOverlayBtn(iconID, iconBtn)
				if open {
					s.notePopTrigger("callout", iconBtn)
				}
				if iconBtn.Clicked() {
					toggleMenu()
				}
			})
		}
		inOriginDrag := s.isMouseDragging() && s.mouseOriginBlock == idx
		showInlineDiff := s.blockHasInlineRewrite(idx) && s.annotInlineEditBlock != b.ID
		if isFocused && !readOnly && !s.needsDetachedSelectionFocus() && (!s.hasMultiBlockSelection() || inOriginDrag) && !showInlineDiff {
			s.renderEditableTextBlock(c, line, idx, b, fontSize, weight, lh, deleteArmed)
			s.renderInlineSpanImages(c, b, readOnly)
			return
		}
		textCol := pal.Text
		if b.Kind == model.BlockHeading6 {
			textCol = pal.TextSecondary
		}
		edFont := resolvedEditorFont()
		// Reuse the text already joined for a large collection of runs.
		var runs displaySpans
		var plain string
		if len(b.Spans) >= cacheJoinedTextAt && !showInlineDiff {
			runs = cachedDisplaySpans(wrap, b, fontSize, weight, edFont, &pal)
			plain = runs.text
		} else {
			plain = b.PlainText()
		}
		origPlain := plain
		isDecorated := false
		if dec, _, ok := s.matchBlockDecorator(b); ok {
			isDecorated = true
			plain = decoratorDisplayText(plain, dec)
		}
		var rt ui.Element
		var pathCursor bool
		if isDecorated && plain != "" && (len(b.Spans) == 0 || strings.TrimSpace(origPlain) == "") {
			rt = ui.Text(c.Key("rt-empty"), plain).PreserveSpaces().FontSize(fontSize).FontWeight(weight).LineHeight(lh).
				MinHeight(fontSize * lh).TextColor(pal.Placeholder).FillWidth()
		} else if isDecorated && plain != origPlain && plain != "" {
			rt = ui.Text(c.Key("rt"), plain).PreserveSpaces().FontSize(fontSize).FontWeight(weight).LineHeight(lh).
				MinHeight(fontSize * lh).TextColor(textCol).FillWidth()
		} else if len(b.Spans) == 0 || plain == "" {
			var placeholder string
			if b.Kind.IsHeading() && !readOnly && !s.notePreview {
				if hint := s.emptyHintFor(b, false); hint != nil {
					placeholder = hint.Text
				}
			}
			rt = ui.Text(c.Key("rt-empty"), placeholder).SingleLine().FontSize(fontSize).FontWeight(weight).LineHeight(lh).
				MinHeight(fontSize * lh).TextColor(pal.Placeholder).FillWidth()
			if _, _, _, selOk := s.blockSelectionSpanRange(idx); selOk && s.hasMultiBlockSelection() {
				selFill := pal.EditorSelectionBG()
				scale := min(fontSize/16, 1)
				chipTargetH := float32(math.Round(float64(fontSize + 5*scale)))
				rt.Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 0 || r.H <= 0 {
						return
					}
					h := max(r.H-1, chipTargetH+2)
					p.Fill(ui.Rect{
						X: r.X - theme.EditorSelectionPadX,
						Y: r.Y + (r.H-h)*0.5,
						W: r.W + 2*theme.EditorSelectionPadX,
						H: h,
					}, selFill, theme.EditorSelectionRadius)
				})
			}
		} else if showInlineDiff {
			rt = ui.RichText(c.Key("rt"), s.buildInlineDiffDisplaySpans(idx, b, fontSize, weight)...).PreserveSpaces().FontSize(fontSize).FontWeight(weight).
				LineHeight(lh).MinHeight(fontSize * lh).TextColor(textCol).FillWidth()
			if !readOnly && rt.Clicked() {
				s.annotInlineEditBlock = b.ID
				s.FocusBlock(idx)
			}
		} else {
			if runs.render == nil {
				runs = cachedDisplaySpans(wrap, b, fontSize, weight, edFont, &pal)
			}
			interactiveLinks := isHovered && !s.IsScrollingForHover(c.Now()) && blockHasLink(b)
			bands := s.blockHighlightBands(idx, b, pal, true)
			var rows *bui.ParagraphLayout
			if (len(plain) >= 8192 || len(runs.links) > 0) && b.Kind == model.BlockParagraph && !isDecorated && len(runs.code) == 0 {
				font := ui.Font{Family: edFont, Size: fontSize, Weight: weight, LineHeight: lh}
				var hover *bui.ReadLinkHover
				if interactiveLinks {
					pt, over := s.windowPointerStatus()
					rect, live := s.blockTextRect(b.ID)
					if over && live {
						hover = &bui.ReadLinkHover{
							At:     ui.Point{X: pt.X - rect.X, Y: pt.Y - rect.Y},
							Links:  runs.links,
							Attach: func(el ui.Element) { s.attachLinkTooltip(c, el) },
						}
					}
				}
				rt, rows = bui.ReadParagraph(c, wrap, plain, runs.render, font, textCol, s.initialTextWidth(b, false), hover, bands, runs.opaque)
				if rows != nil {
					if s.readLayouts == nil {
						s.readLayouts = make(map[model.BlockID]mountedParagraph)
					}
					var cache richDisplaySpanCache
					if runs.plain {
						cache = richDisplaySpanCache{source: []model.Span{{Text: plain}}, runs: runs}
					} else {
						cache = *displaySpanCache(wrap)
					}
					cache.runs.text = plain
					s.readLayouts[b.ID] = mountedParagraph{richDisplaySpanCache: cache, layout: rows}
				}
			}
			if rows == nil {
				delete(s.readLayouts, b.ID)
			}
			if interactiveLinks && rows == nil {
				rt = ui.RichText(c.Key("rt")).PreserveSpaces().FontSize(fontSize).FontWeight(weight).
					LineHeight(lh).MinHeight(fontSize * lh).TextColor(textCol).FillWidth()
				rt.Children(func() {
					s.renderDisplaySpansChildren(c, idx, b, fontSize, weight)
				})
			} else if rows == nil {
				rt = ui.RichText(c.Key("rt"), runs.render...).PreserveSpaces().FontSize(fontSize).FontWeight(weight).
					LineHeight(lh).MinHeight(fontSize * lh).TextColor(textCol).FillWidth()
			}
			codeRanges := runs.code
			var pathLinks []bui.RichLinkRange
			cmdActive := c.WindowActive() && c.Modifiers() == ui.Cmd && s.previewMedia == nil
			if rows == nil && (len(bands) > 0 || len(codeRanges) > 0) {
				blockID := b.ID
				spansCopy := b.Spans
				pureSpans := runs.pure
				var selRange [2]int
				if selLo, selHi, _, selOk := s.blockSelectionSpanRange(idx); selOk && selHi > selLo {
					selRange = [2]int{selLo, selHi}
				}
				var ptrWin ui.Point
				var hasPtr bool
				if len(codeRanges) > 0 {
					ptrWin, hasPtr = s.windowPointerStatus()
					if cmdActive && hasPtr && isHovered && !s.IsScrollingForHover(c.Now()) {
						if pPlain, lay, origin, ok := s.richBlockTextLayout(idx, b); ok {
							if pr, hit := s.hoveredInlinePathRange(b.Spans, pPlain, lay, origin, ptrWin, true); hit {
								pathLinks = []bui.RichLinkRange{pr}
								pathCursor = true
							}
						}
					}
				}
				bui.DrawRichDecorations(c, rt, plain, func(w float32) *ui.TextLayout {
					return s.cachedShapeBlock(blockID, plain, spansCopy, idx, edFont, fontSize, weight, lh, w, true)
				}, bui.RichDecorOptions{
					FontSize:     fontSize,
					Spans:        pureSpans,
					Bands:        bands,
					Links:        pathLinks,
					CodeRanges:   codeRanges,
					CodeBG:       pal.InlineCodeBG,
					CodeHoverBG:  pal.InlineCodeHoverBG,
					CodeEditBG:   pal.InlineCodeEditBG,
					SelRange:     selRange,
					OpaqueRanges: runs.opaque,
					LinkColor:    pal.Link,
					CaretPos:     -1,
					HasChipBG:    runs.hasChipBG,
					PointerWin:   ptrWin,
					HasPointer:   hasPtr,
					CmdActive:    cmdActive,
				})
			}
		}
		if edFont != "" {
			rt.Font(edFont)
		}
		// Keep non-editable text solid when swapping back from RichInput on blur
		// so moving focus between blocks never triggers a 180ms arrival flash.
		rt.Opacity(1)
		if pathCursor {
			rt.Cursor(ui.CursorPointer)
		} else {
			rt.Cursor(ui.CursorText)
		}
		s.recordBlockTextLayoutBounds(b.ID, rt)
		rt.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			s.recordBlockTextWinRect(b.ID, r)
		})
		if runs.render == nil || runs.hasImage {
			s.renderInlineSpanImages(c, b, readOnly)
		}
	})
}

func (s *Session) renderInlineSpanImages(c *ui.Context, b *model.Block, readOnly bool) {
	if b == nil || len(b.Spans) == 0 {
		return
	}
	type inlineImgItem struct {
		src        string
		alt        string
		link       string
		imgSrc     ui.ImageSource
		hasImage   bool
		loading    bool
		isRemote   bool
		natW, natH float32
		isBadge    bool
	}
	var items []inlineImgItem
	for i := range b.Spans {
		sp := &b.Spans[i]
		if sp.ImageSrc == "" {
			continue
		}
		src := strings.TrimSpace(sp.ImageSrc)
		if src == "" || IsSupportedVideoPath(src) {
			continue
		}
		it := inlineImgItem{
			src:  src,
			alt:  strings.TrimSpace(sp.Text),
			link: strings.TrimSpace(sp.Link),
		}
		if s.previewMedia != nil {
			asset := s.previewMedia(src, false, true)
			it.imgSrc = asset.Image
			it.hasImage = asset.Image != nil
			it.loading = asset.Loading
		} else {
			it.imgSrc, it.hasImage = s.resolveImageSource(src)
			if !it.hasImage {
				it.loading = s.isImageLoading(src)
				it.isRemote = isRemoteImageSource(src)
			}
		}
		if it.hasImage {
			it.natW, it.natH = ui.ImageSize(it.imgSrc)
			it.isBadge = it.natW > 0 && it.natH > 0 && it.natH <= 64 && it.natW <= 360
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return
	}

	pal := theme.Ocean()
	imagePeers := s.collabTargetPeers(s.blockIndexByID(b.ID))
	col := ui.Column(c.Key(fmt.Sprintf("inline-imgs-%d", b.ID))).FillWidth().Gap(theme.Space8).Margin(theme.Space8, 0, 0, 0)
	bui.DisableContextMenu(col)
	col.Children(func() {
		for i := 0; i < len(items); {
			if items[i].isBadge {
				start := i
				for i < len(items) && items[i].isBadge {
					i++
				}
				row := ui.Row(c.Key(fmt.Sprintf("inline-badges-%d-%d", b.ID, start))).FillWidth().Wrap().AlignItems(ui.Center).Gap(theme.Space6)
				row.Children(func() {
					for j := start; j < i; j++ {
						it := items[j]
						bw, bh := it.natW, it.natH
						if bh > 36 {
							scale := 36 / bh
							bw *= scale
							bh = 36
						}
						box := ui.Box(c.Key(fmt.Sprintf("inline-badge-%d-%d", b.ID, j))).
							Width(bw).Height(bh).Radius(theme.RadiusXS).Clip()
						s.markCollabInlineImage(box, imagePeers, it.src, pal)
						if it.link != "" {
							box.Cursor(ui.CursorPointer)
						} else if s.previewMedia != nil && s.onPreviewMediaOpen != nil {
							box.Cursor(ui.CursorZoomIn)
						}
						box.Children(func() {
							ui.Image(c, themedImageSource(it.imgSrc, pal.Dark)).FillWidth().FillHeight()
						})
						if box.Clicked() {
							if it.link != "" {
								s.openBlockLink(c.Services(), it.link)
							} else if s.previewMedia != nil && s.onPreviewMediaOpen != nil {
								s.onPreviewMediaOpen(it.src, false)
							}
						} else if box.DoubleClicked() && s.previewMedia == nil {
							s.OpenMediaLightboxBySrc(b.ID, it.src)
						}
					}
				})
				continue
			}

			it := items[i]
			idxItem := i
			i++
			previewExpandable := s.previewMedia != nil && it.hasImage && s.onPreviewMediaOpen != nil
			docExpandable := s.previewMedia == nil && it.hasImage
			box := ui.Box(c.Key(fmt.Sprintf("inline-img-%d-%d", b.ID, idxItem))).
				FillWidth().Radius(theme.RadiusSM).Clip().Border(1, pal.Hairline)
			s.markCollabInlineImage(box, imagePeers, it.src, pal)
			if it.hasImage && it.natW > 0 {
				box.MaxWidth(it.natW)
			}
			if previewExpandable || (docExpandable && readOnly) {
				box.Cursor(ui.CursorZoomIn)
			} else if !it.hasImage && !it.loading && it.isRemote && !readOnly {
				box.Cursor(ui.CursorPointer)
			}
			hovered := box.Hovered()
			expandClicked := false
			box.Children(func() {
				if it.hasImage {
					ui.Image(c, themedImageSource(it.imgSrc, pal.Dark)).FillWidth()
					if previewExpandable {
						if bui.DrawMediaExpandBadge(c, fmt.Sprintf("inline-img-expand-%d-%d", b.ID, idxItem), theme.Tr("点击放大", "Click to zoom"), hovered) {
							expandClicked = true
						}
					} else if docExpandable {
						if bui.DrawMediaExpandBadge(c, fmt.Sprintf("inline-img-expand-%d-%d", b.ID, idxItem), theme.Tr("全屏查看", "Fullscreen"), hovered) {
							expandClicked = true
						}
					}
				} else {
					phActive := hovered && !it.loading && it.isRemote && !readOnly
					phBG := pal.CodeBlockBG
					if phActive {
						phBG = pal.Hover
					}
					phH := s.scale(48)
					if it.loading {
						phH = s.scale(56)
					}
					ph := ui.Row(c.Key(fmt.Sprintf("inline-img-ph-%d-%d", b.ID, idxItem))).
						FillWidth().Height(phH).Center().Gap(theme.Space8).PaddingX(theme.Space12)
					bui.AnimateSurfaceColors(ph, phBG, ui.Transparent, false)
					ph.Children(func() {
						if it.loading {
							bui.SparkleLoader(c, theme.IconAction, pal.Accent, pal.AccentHover)
						} else {
							icons.DrawAnimated(c, icons.Image, 18, pal.HoverIconColors(phActive), phActive)
						}
						lbl := it.alt
						if lbl == "" {
							lbl = it.src
						}
						if it.loading && lbl == "" {
							lbl = theme.Tr("正在加载图片…", "Loading image…")
						}
						if phActive {
							bui.SemanticTag(c.Key("inline-img-ph-retry"), bui.TagOptions{
								Label:   theme.Tr("点击重试", "Click to retry"),
								Tone:    bui.TagAccent,
								Pill:    true,
								Compact: true,
							})
						}
						txtCol := pal.TextSecondary
						if phActive {
							txtCol = pal.Text
						}
						if lbl != "" {
							bui.FadeText(c.Key("inline-img-ph-label"), lbl).FontSize(theme.FontBody).TextColor(txtCol).MinWidth(0).Shrink(1)
						}
					})
				}
			})
			if previewExpandable && (expandClicked || box.Clicked()) {
				s.onPreviewMediaOpen(it.src, false)
			} else if docExpandable && (expandClicked || box.DoubleClicked() || (readOnly && box.Clicked())) {
				s.OpenMediaLightboxBySrc(b.ID, it.src)
			} else if !it.hasImage && !it.loading && it.isRemote && !readOnly && box.Clicked() {
				s.retryImageLoad(it.src)
			}
		}
	})
}

func spanLinkAtOffset(b *model.Block, off int) string {
	pos := 0
	for _, sp := range b.Spans {
		next := pos + len([]rune(sp.Text))
		if off >= pos && off <= next && sp.Link != "" && !strings.HasPrefix(sp.Link, inlinePathLinkPrefix) {
			return sp.Link
		}
		pos = next
	}
	return ""
}

func (s *Session) initialTextWidth(b *model.Block, decorated bool) float32 {
	if r, ok := s.blockTextRect(b.ID); ok {
		return r.W
	}
	if !decorated && !s.embedded && !s.notePreview && !s.minimal &&
		(b.Kind == model.BlockParagraph || b.Kind.IsHeading()) && b.Indent == 0 && b.QuoteDepth == 0 {
		return min(s.standardWidth(), s.viewportWidth-s.leftContentGutter()-s.rightContentInset())
	}
	return 0
}

func (s *Session) renderEditableTextBlock(c *ui.Context, line ui.Element, idx int, b *model.Block, fontSize float32, weight int, lh float32, deleteArmed bool) {
	pal := theme.Ocean()
	var mounted mountedParagraph
	var reuse bool
	if len(b.Spans) >= cacheJoinedTextAt {
		if tr, ok := s.blockTextRect(b.ID); ok {
			mounted, reuse = s.paragraphAt(b, tr.W)
			reuse = reuse && mounted.style == newDisplaySpanStyle(fontSize, weight, resolvedEditorFont(), &pal)
		}
	}
	origPlain := mounted.runs.text
	if !reuse {
		origPlain = b.PlainText()
	}
	draft := origPlain
	isDecorated := false
	if dec, _, ok := s.matchBlockDecorator(b); ok {
		isDecorated = true
		draft = decoratorDisplayText(draft, dec)
	}
	decoratedOverride := isDecorated && draft != origPlain
	st := s.richInputState(b.ID)
	if s.jump.block == b.ID {
		s.jump.input = st
	}

	// Stay solid when swapping in for the static text on focus; a newly mounted
	// wrapper would otherwise fade in and read as a flash on click.
	wrap := ui.Box(c.Key("edit-wrap")).FillWidth().Opacity(1)
	showEmptyHint := wrap.FocusWithin() || s.focusPending || (idx == 0 && s.isEmptyDocument())
	var hint *emptyHintSpec
	// IME preedit is visible before it becomes part of the block text.
	if (showEmptyHint || (b.Kind.IsHeading() && !s.notePreview)) && !st.Composing() {
		hint = s.emptyHintFor(b, deleteArmed)
	}
	useFrameSelection := s.canvasOwnsSelection() || s.hasMultiBlockSelection() || s.toolbarPop == "comment"
	bands := s.blockHighlightBands(idx, b, pal, useFrameSelection)
	// Keep the writing surface independent of the placeholder, including IME preedit.
	if showEmptyHint && !s.canvasSelectingElsewhere(idx) && c.WindowActive() && !s.minimal && !s.embedded && !s.notePreview &&
		!isDecorated && b.QuoteDepth == 0 && !deleteArmed && !s.dragActive &&
		!s.hasNonEmptySelection() && len(bands) == 0 && s.jump.block != b.ID &&
		(b.Kind == model.BlockParagraph || b.Kind.IsList() || (b.Kind.IsHeading() && origPlain == "")) {
		s.paintWritingBand(line, b, origPlain == "" && !st.Composing(), pal)
	}

	wrap.Children(func() {
		s.renderEmptyHintRow(c, hint, fontSize, weight, lh)

		textCol := pal.Text
		if b.Kind == model.BlockHeading6 {
			textCol = pal.TextSecondary
		}
		caretCol := pal.Accent
		if deleteArmed {
			caretCol = pal.Danger
		}
		edFont := resolvedEditorFont()
		syncSel := s.selSyncPending && s.selAnchor.Block == idx && s.selHead.Block == idx
		if syncSel {
			s.selSyncPending = false
		}
		carryX, carry := s.takeCarryColumn(syncSel)
		var frameSelRange [2]int
		if useFrameSelection {
			if selLo, selHi, _, selOk := s.blockSelectionSpanRange(idx); selOk && selHi > selLo {
				frameSelRange = [2]int{selLo, selHi}
			}
		}

		svcBlock := c.Services()
		focusBlockID := b.ID
		var richSpans []ui.Span
		var decor spanDecorations
		var initialParagraph *bui.ParagraphLayout
		if reuse && !decoratedOverride {
			initialParagraph = mounted.layout
			richSpans, decor = mounted.runs.pure, mounted.runs.spanDecorations
		} else if s.findOpen && len(b.Spans) > 128 && !decoratedOverride {
			runs := cachedDisplaySpans(wrap, b, fontSize, weight, edFont, &pal)
			richSpans, decor = runs.pure, runs.spanDecorations
		} else if decoratedOverride {
			decor = collectDecorations(b.Spans, fontSize, pal.Dark)
			decor.links, decor.code = nil, nil
		} else {
			richSpans, decor = s.inputDisplaySpans(wrap, b, fontSize, weight, &pal)
		}
		blockLinks := decor.links[:len(decor.links):len(decor.links)]
		if len(decor.code) > 0 && !decoratedOverride && c.WindowActive() && c.Modifiers() == ui.Cmd && s.previewMedia == nil && !s.IsScrollingForHover(c.Now()) && !st.Composing() {
			if ptrWin, hasPtr := s.windowPointerStatus(); hasPtr {
				if pPlain, lay, origin, ok := s.richBlockTextLayout(idx, b); ok {
					if pr, hit := s.hoveredInlinePathRange(b.Spans, pPlain, lay, origin, ptrWin, true); hit {
						blockLinks = append(blockLinks, pr)
					}
				}
			}
		}

		var initialWidth float32
		if len(draft) >= 8192 {
			initialWidth = s.initialTextWidth(b, isDecorated)
		}
		in := bui.RichInput(c, st, bui.RichInputOptions{
			Key:               "input",
			InitialWidth:      initialWidth,
			InitialParagraph:  initialParagraph,
			Text:              draft,
			Spans:             richSpans,
			Font:              edFont,
			FontSize:          fontSize,
			FontWeight:        weight,
			LineHeight:        lh,
			MinHeight:         fontSize * lh,
			TextColor:         textCol,
			SelectionBG:       pal.EditorSelectionBG(),
			SelectionFG:       textCol,
			CaretColor:        caretCol,
			LinkColor:         pal.Link,
			HideCaret:         s.caretHidden,
			SuppressSelection: useFrameSelection,
			SuppressNavKeys:   s.hasMenuPopupOpen(),
			SuppressKey: func(key ui.Key, mods ui.Modifiers) bool {
				return s.outlinePanelCapturesNav(c) && isOutlineNavKey(key, mods)
			},
			SyncSelection: syncSel,
			FocusPending:  s.focusPending,
			GestureClicks: s.rawPressClicks,
			Anchor:        s.selAnchor.Offset,
			Caret:         s.selHead.Offset,
			Bands:         bands,
			Links:         blockLinks,
			CodeRanges:    decor.code,
			CodeBG:        pal.InlineCodeBG,
			CodeHoverBG:   pal.InlineCodeHoverBG,
			CodeEditBG:    pal.InlineCodeEditBG,
			SelRange:      frameSelRange,
			OpaqueRanges:  decor.opaque,
			HasChipBG:     decor.hasChipBG,
			OnBounds: func(r ui.Rect) {
				s.recordBlockTextWinRect(b.ID, r)
			},
			OnChange: func(newText string, _, caret int) {
				s.caretHidden = false
				s.reactionPickerAnnotID = ""
				st.SetOnDetachedReplace(s.insertDetachedTextIntoFocusedBlock)
				s.applyBlockTextEditWithEdge(idx, newText, caret, st.CodeEdge())
				if s.doc != nil && s.focusedBlock == idx && idx < len(s.doc.Blocks) {
					after := &s.doc.Blocks[idx]
					if s.postEditCodeEdge != bui.RichCodeEdgeNone || !after.PlainTextEquals(newText) {
						st.SyncWithCodeEdge(after.PlainText(), s.selAnchor.Offset, s.selHead.Offset, s.postEditCodeEdge)
						s.postEditCodeEdge = bui.RichCodeEdgeNone
						s.selSyncPending = false
					}
				}
			},
			OnText: func(text string, anchor, caret int) bool {
				s.caretHidden = false
				s.reactionPickerAnnotID = ""
				return s.handleBlockTextInput(idx, text, anchor, caret)
			},
			OnSelect: func(anchor, caret int) {
				s.caretHidden = false
				prevOff := -1
				if s.selAnchor.Block == idx && s.selHead.Block == idx && s.selAnchor.Offset == s.selHead.Offset {
					prevOff = s.selHead.Offset
				}
				s.clearAutoConvertState()
				if !s.hasMultiBlockSelection() {
					s.selAnchor = Position{Block: idx, Offset: anchor}
					s.selHead = Position{Block: idx, Offset: caret}
					if prevOff >= 0 && s.doc != nil && idx >= 0 && idx < len(s.doc.Blocks) {
						s.recordRightStyleBias(b.ID, false, tableCellKey{}, s.doc.Blocks[idx].Spans, prevOff, anchor, caret)
					}
				}
			},
			OnCopy: func(svc ui.Services) bool {
				return s.CopySelection(svc)
			},
			OnCut: func(svc ui.Services) bool {
				if s.hasNonEmptySelection() {
					return s.CutSelection(svc)
				}
				return false
			},
			OnPaste: func(svc ui.Services, pasted string) bool {
				return s.PasteFromClipboard(svc, pasted, true)
			},
			OnPastePlain: func(svc ui.Services, pasted string) bool {
				return s.PastePlainFromClipboard(svc, pasted, true)
			},
			OnOpenLink: func(url string) {
				s.openBlockLink(svcBlock, url)
			},
			OnResolveCmdLink: func(pt ui.Point, lay *ui.TextLayout, text string) string {
				if s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) || s.doc.Blocks[idx].ID != focusBlockID {
					return ""
				}
				return s.resolveCmdClickPathAtPoint(s.doc.Blocks[idx].Spans, text, lay, pt)
			},
			OnContextMenu: func(m *ui.Menu) {
				s.appendInlinePathContextMenu(m, svcBlock, fmt.Sprintf("block:%d", focusBlockID))
			},
			CarryColumnX: carryX,
			CarryColumn:  carry,
			OnEdge: func(e bui.RichEdge) bool {
				return s.navigatePastBlock(idx, e)
			},
			OnKey: func(key ui.Key, mods ui.Modifiers, curText string, anchor, caret int) bool {
				s.caretHidden = false
				s.reactionPickerAnnotID = ""
				slashShiftEnter := s.blockMenu != nil && s.blockMenu.Mode == menuSlash && s.blockMenu.BlockIdx == idx && mods == ui.Shift && key == ui.KeyEnter
				if (!slashShiftEnter && s.hasMenuPopupOpen()) || (s.outlinePanelCapturesNav(c) && isOutlineNavKey(key, mods)) {
					return false
				}
				if s.navigateDocEdge(key, mods) {
					return true
				}
				selLo, selHi := min(anchor, caret), max(anchor, caret)

				if s.rangeShortcut(mods, key) {
					return true
				}
				if s.handleBlockAndFormatShortcut(mods, key) {
					return true
				}
				if s.handleInlineFormatShortcut(mods, key) {
					return true
				}

				switch {
				case mods == ui.Cmd && key == ui.KeyA:
					rlen := len([]rune(curText))
					if s.hasMultipleVisibleBlocks() && (rlen == 0 || (selLo == 0 && selHi >= rlen)) {
						s.SelectAllBlocks()
						return true
					}
				case mods == ui.Cmd && key == ui.KeyZ:
					s.Undo()
					return true
				case (mods == ui.Cmd|ui.Shift && key == ui.KeyZ) || (mods == ui.Cmd && key == ui.KeyY):
					s.Redo()
					return true
				case s.isFindShortcut(mods, key):
					if s.HasMindMapFullscreen() && s.OpenMindMapFind() {
						s.requestRedraw()
						return true
					}
					s.ToggleFind()
					return true
				case mods == 0 && key == ui.KeyEnter:
					if s.handleEnterOnBlock(idx, curText, caret) {
						return true
					}
				case mods == ui.Shift && key == ui.KeyEnter:
					if s.handleShiftEnterOnBlock(idx, curText, caret) {
						return true
					}
				case mods == 0 && (key == ui.KeyBackspace || key == ui.KeyDelete):
					if s.hasMultiBlockSelection() {
						return s.DeleteSelection()
					}
					if key == ui.KeyBackspace && selLo == selHi {
						if s.tryUndoInlineAutoConvertBackspace(idx, curText, caret) {
							return true
						}
						if s.handleBackspaceOnBlock(idx, curText, caret) {
							return true
						}
					}
				case (mods == 0 || mods == ui.Shift) && key == ui.KeyTab:
					if s.hasMultiBlockSelection() {
						s.indentMultiBlockSelection(mods == ui.Shift)
						return true
					}
					if b.Kind.IsList() {
						if mods == 0 && b.Indent < 8 {
							s.changeBlock(idx, func(b *model.Block) { b.Indent++ })
						} else if mods == ui.Shift && b.Indent > 0 {
							s.changeBlock(idx, func(b *model.Block) { b.Indent-- })
						}
					}
					return true
				}
				return false
			},
		})
		if in.Focused() {
			s.frameTabChildFocused = true
		}

		s.recordBlockTextLayoutBounds(b.ID, in)
		_ = s.updateFocusedRichInputDrag(c, s.frameRoot, st, idx)

		if s.focusPending {
			in.Focus(ui.FocusOptions{PreventScroll: s.focusPreventScroll})
			s.focusPending = false
			s.focusPreventScroll = false
		}
	})
}

func inlineCodeMetrics(baseSize float32) (padX, padY, radius float32) {
	scale := min(baseSize/16, 1)
	padX = min(baseSize*0.2+0.8*scale, 7)
	targetH := float32(math.Round(float64(baseSize + 5*scale)))
	padY = max((targetH-baseSize*1.32)*0.5, 0)
	radius = max(min(float32(math.Round(float64(4*scale))), 5), 3)
	return
}

func isMacSystemUICJKLeakPunct(r rune) bool {
	switch r {
	case '：', '，', '、', '。', '；', '！', '？',
		'）', '】', '》', '」', '』', '〕', '〉', '｝', '］', '”', '’':
		return true
	default:
		return false
	}
}

// stabilizeSystemUICJKPunctBeforeFontChange works around a macOS CoreText bug where
// trailing fullwidth CJK punctuation shaped with system-ui (.AppleSystemUIFont /
// .PingFangUI) right before a different-font span (such as inline code/math) collapses
// to half-width and leaks its missing advance (+3.75~7.5pt) onto the last glyph of the
// following span. Assigning that trailing punctuation slice to PingFang SC keeps the
// punctuation fullwidth and leaves the following code span's glyph advances exact.
func stabilizeSystemUICJKPunctBeforeFontChange(spans []ui.Span, baseFont string) []ui.Span {
	if runtime.GOOS != "darwin" || len(spans) < 2 || !strings.HasPrefix(baseFont, "system-ui") {
		return spans
	}
	var cuts []int
	needBreak := false
	for i := len(spans) - 1; i >= 0; i-- {
		sp := spans[i]
		if sp.Text == "" {
			continue
		}
		if sp.Font != "" {
			needBreak = true
			continue
		}
		if !needBreak {
			continue
		}
		cut := len(sp.Text)
		for cut > 0 {
			r, sz := utf8.DecodeLastRuneInString(sp.Text[:cut])
			if !isMacSystemUICJKLeakPunct(r) {
				break
			}
			cut -= sz
		}
		if cut < len(sp.Text) {
			if cuts == nil {
				cuts = make([]int, len(spans))
				for k := range cuts {
					cuts[k] = -1
				}
			}
			cuts[i] = cut
			needBreak = cut == 0
		} else {
			needBreak = false
		}
	}
	if cuts == nil {
		return spans
	}
	out := make([]ui.Span, 0, len(spans)+2)
	for i, sp := range spans {
		cut := cuts[i]
		if cut < 0 {
			out = append(out, sp)
			continue
		}
		if cut > 0 {
			head := sp
			head.Text = sp.Text[:cut]
			out = append(out, head)
		}
		punct := sp
		punct.Text = sp.Text[cut:]
		punct.Font = "PingFang SC"
		out = append(out, punct)
	}
	return out
}

// Resolve the theme and code font once per block, including when typing
// changes every cached display run in a densely styled paragraph.
func newDisplaySpanStyle(size float32, weight int, editorFont string, pal *theme.Palette) displaySpanStyle {
	padX, padY, radius := inlineCodeMetrics(size)
	return displaySpanStyle{
		size: size, weight: weight, editorFont: editorFont, codeFont: resolvedCodeFont(),
		dark: pal.Dark, accent: pal.Accent, link: pal.Link, codeFG: pal.InlineCodeFG, codeBG: pal.InlineCodeBG,
		padX: padX, padY: padY, radius: radius,
	}
}

// Keep the layout independent of selection, find matches and annotations.
func (style *displaySpanStyle) pure(sp model.Span) (ui.Span, bool) {
	u := ui.Span{Text: sp.Text}
	if sp.Marks&model.MarkBold != 0 {
		u.Weight = max(style.weight, 600)
	}
	if sp.Marks&model.MarkItalic != 0 {
		u.Italic = true
	}
	if sp.Marks&model.MarkUnderline != 0 {
		u.Underline = true
	}
	if sp.Marks&model.MarkStrike != 0 {
		u.Strikethrough = true
	}
	if sp.Marks&model.MarkSuperscript != 0 {
		u.Size = max(style.size*0.72, 9)
		u.BaselineShift = style.size * 0.34
	} else if sp.Marks&model.MarkSubscript != 0 {
		u.Size = max(style.size*0.72, 9)
		u.BaselineShift = -style.size * 0.18
	}
	hasNamedBG := false
	if sp.Marks&model.MarkCode != 0 {
		u.Font = style.codeFont
		u.Size = style.size
		u.Weight = max(u.Weight, theme.WeightRegular)
		u.Color = style.codeFG
		u.Background = style.codeBG
		u.Radius = style.radius
		u.PaddingX = style.padX
		u.PaddingY = style.padY
	} else if sp.Marks&model.MarkMath != 0 {
		u.Font = style.codeFont
		u.Italic = true
		u.Size = style.size
		u.Weight = max(u.Weight, theme.WeightRegular)
		u.Color = style.accent
		u.Background = style.codeBG
		u.Radius = style.radius
		u.PaddingX = style.padX
		u.PaddingY = style.padY
	}
	if sp.Link != "" {
		u.Color = style.link
	}
	if col, ok := theme.ResolveNamedFG(sp.FGColor, style.dark); ok {
		u.Color = col
	}
	if bg, ok := theme.ResolveNamedBG(sp.BGColor, style.dark); ok {
		u.Background = bg
		u.Radius = 3
		hasNamedBG = true
	}
	return u, hasNamedBG
}

func blockHasLink(b *model.Block) bool {
	if b == nil {
		return false
	}
	for i := range b.Spans {
		if b.Spans[i].Link != "" {
			return true
		}
	}
	return false
}

type plainDisplaySpanKey struct{}

const cacheJoinedTextAt = 512

type displaySpans struct {
	text         string
	hasImage     bool
	plain        bool
	render, pure []ui.Span
	spanDecorations
}

type displaySpanStyle struct {
	size                         float32
	weight                       int
	editorFont, codeFont         string
	dark                         bool
	accent, link, codeFG, codeBG ui.Color
	padX, padY, radius           float32
}

type richDisplaySpanKey struct{}
type richDisplaySpanCache struct {
	style  displaySpanStyle
	source []model.Span
	runs   displaySpans
}

func displaySpanCache(owner ui.Element) *richDisplaySpanCache {
	return ui.Local(owner, richDisplaySpanKey{}, func() richDisplaySpanCache { return richDisplaySpanCache{} })
}

// Cache only immutable text and style on the visible row. Selection,
// hover, search and annotation decorations still follow the current frame.
func cachedDisplaySpans(owner ui.Element, b *model.Block, size float32, weight int, editorFont string, pal *theme.Palette) displaySpans {
	if len(b.Spans) == 1 {
		sp := &b.Spans[0]
		if *sp == (model.Span{Text: sp.Text}) {
			cached := ui.Local(owner, plainDisplaySpanKey{}, func() []ui.Span { return nil })
			if *cached == nil || (*cached)[0].Text != sp.Text {
				*cached = []ui.Span{{Text: sp.Text}}
			}
			return displaySpans{plain: true, render: *cached, pure: *cached}
		}
	}
	style := newDisplaySpanStyle(size, weight, editorFont, pal)
	cached := displaySpanCache(owner)
	if style == cached.style && slices.Equal(cached.source, b.Spans) {
		return cached.runs
	}
	// The editor may mutate spans in place. Compare a snapshot on the next
	// frame, and keep slices handed to the renderer immutable.
	cached.source = slices.Clone(b.Spans)
	cached.style = style
	cached.runs = style.displaySpans(b)
	if len(b.Spans) >= cacheJoinedTextAt {
		cached.runs.text = b.PlainText()
	}
	return cached.runs
}

func (style *displaySpanStyle) displaySpans(b *model.Block) displaySpans {
	size, editorFont := style.size, style.editorFont
	pure := make([]ui.Span, len(b.Spans))
	var render []ui.Span
	hasImage := false
	for i, sp := range b.Spans {
		hasImage = hasImage || sp.ImageSrc != ""
		u, named := style.pure(sp)
		pure[i] = u
		// Only code painted by DrawRichDecorations needs a separate run
		// without the chip background. Most text can share the same spans.
		if sp.Marks&(model.MarkCode|model.MarkMath) != 0 && !named {
			if render == nil {
				render = make([]ui.Span, len(pure))
				copy(render, pure[:i])
			}
			u.Background = ui.Color{}
		}
		if render != nil {
			render[i] = u
		}
	}
	pure = stabilizeSystemUICJKPunctBeforeFontChange(pure, editorFont)
	if render == nil {
		render = pure
	} else {
		render = stabilizeSystemUICJKPunctBeforeFontChange(render, editorFont)
	}
	return displaySpans{hasImage: hasImage, render: render, pure: pure, spanDecorations: collectDecorations(b.Spans, size, style.dark)}
}

func (s *Session) buildPureDisplaySpans(b *model.Block, baseSize float32, baseWeight int) []ui.Span {
	if b == nil || len(b.Spans) == 0 {
		return nil
	}
	pal := theme.Ocean()
	style := newDisplaySpanStyle(baseSize, baseWeight, resolvedEditorFont(), &pal)
	return style.fillPure(make([]ui.Span, len(b.Spans)), b.Spans)
}

func (style *displaySpanStyle) fillPure(out []ui.Span, spans []model.Span) []ui.Span {
	for i := range spans {
		out[i], _ = style.pure(spans[i])
	}
	return stabilizeSystemUICJKPunctBeforeFontChange(out, style.editorFont)
}

// Keep the previous frame intact for layout comparisons and IME callbacks.
// Limit retained storage to the lifetime of the mounted editor or cell.
type inputSpanKey struct{}
type inputSpanBuffers struct {
	current, spare    []ui.Span
	decor, spareDecor spanDecorations
}

func (s *Session) inputDisplaySpans(owner ui.Element, b *model.Block, size float32, weight int, pal *theme.Palette) ([]ui.Span, spanDecorations) {
	buf := ui.Local(owner, inputSpanKey{}, func() inputSpanBuffers { return inputSpanBuffers{} })
	n := len(b.Spans)
	if n < 512 {
		*buf = inputSpanBuffers{}
		return s.buildPureDisplaySpans(b, size, weight), collectDecorations(b.Spans, size, pal.Dark)
	}
	out := buf.spare
	if cap(out) < n || cap(out) > 2*n {
		out = make([]ui.Span, n, n+8)
	} else {
		if n < len(out) {
			clear(out[n:])
		}
		out = out[:n]
	}
	buf.current, buf.spare = out, buf.current
	buf.decor, buf.spareDecor = buf.spareDecor.collect(b.Spans, size, pal.Dark), buf.decor
	style := newDisplaySpanStyle(size, weight, resolvedEditorFont(), pal)
	return style.fillPure(out, b.Spans), buf.decor
}

func (s *Session) buildDisplaySpan(idx int, b *model.Block, sp model.Span, start, end int, style *displaySpanStyle, pal *theme.Palette) (ui.Span, bool) {
	u, hasNamedBG := style.pure(sp)
	if b != nil {
		if !hasNamedBG {
			if annCol, ok := s.annotationHighlightColor(b.ID, start, end, *pal); ok {
				u.Background = annCol
				u.Radius = max(u.Radius, 2)
			}
		}
		if findCol, ok := s.findHighlightColor(idx, start, end, *pal); ok {
			u.Background = findCol
			u.Radius = max(u.Radius, 2)
		}
	}
	if selLo, selHi, _, selOk := s.blockSelectionSpanRange(idx); selOk && end > selLo && start < selHi {
		u.Background = pal.EditorSelectionBG()
		u.Radius = max(u.Radius, theme.EditorSelectionRadius)
	}
	return u, hasNamedBG
}

type spanUIKey struct {
	idx int
}

type tableRowUIKey struct {
	row int
}

type tableRowSkipUIKey struct {
	start int
}

type tableCellPosKey struct {
	row int
	col int
}

type cachedCodeSyntax struct {
	code    string
	canon   string
	dark    bool
	colors  syntaxColorKey
	langGen uint64
	spans   []ui.Span
	ranges  []ui.TextRange
}

type cachedCodePreview struct {
	code         string
	canon        string
	csvRows      [][]string
	csvLayout    *csvPreviewLayout
	csvTruncated bool
	mathText     string
	mathErr      string
	mmdNodes     []string
	mmdLabels    map[string]string
	mmdEdges     []codepreview.MermaidEdge
	mmdLayout    *mermaidNodeLayout
	mmdErr       string
	mdPreview    *markdownCodePreviewData
}

func (s *Session) renderDisplaySpansChildren(c *ui.Context, _ int, b *model.Block, baseSize float32, baseWeight int) {
	pal := theme.Ocean()
	style := newDisplaySpanStyle(baseSize, baseWeight, resolvedEditorFont(), &pal)
	raw := make([]ui.Span, 0, len(b.Spans))
	for _, sp := range b.Spans {
		u, hasNamedBG := style.pure(sp)
		if sp.Marks&(model.MarkCode|model.MarkMath) != 0 && !hasNamedBG {
			u.Background = ui.Color{}
		}
		raw = append(raw, u)
	}
	stabilized := stabilizeSystemUICJKPunctBeforeFontChange(raw, resolvedEditorFont())
	spanLinks := make([]string, len(stabilized))
	if len(stabilized) == len(b.Spans) {
		for i, sp := range b.Spans {
			spanLinks[i] = sp.Link
		}
	} else {
		// Map split spans back to their source span's Link by byte progress.
		srcIdx, srcOff := 0, 0
		for i, u := range stabilized {
			for srcIdx < len(b.Spans) && srcOff >= len(b.Spans[srcIdx].Text) {
				srcIdx++
				srcOff = 0
			}
			if srcIdx < len(b.Spans) {
				spanLinks[i] = b.Spans[srcIdx].Link
				srcOff += len(u.Text)
			}
		}
	}
	for i, u := range stabilized {
		el := ui.RichText(c.Key(spanUIKey{idx: i}), u)
		if spanLinks[i] != "" {
			if el.Hovered() {
				el.Underline()
			}
			s.attachLinkTooltip(c, el)
		}
	}
}

func (s *Session) attachLinkTooltip(c *ui.Context, el ui.Element) {
	if s.readOnly || c.Modifiers() == ui.Cmd {
		el.Cursor(ui.CursorPointer)
	}
	linkTrigger := theme.Tr("⌘ + 点击", "⌘ + Click")
	if s.readOnly {
		linkTrigger = theme.Tr("点击", "Click")
	} else if !theme.IsMacOS() {
		linkTrigger = theme.Tr("Ctrl + 点击", "Ctrl + Click")
	}
	bui.RichTooltip(c, el, bui.TooltipSpec{
		Pill:      true,
		Placement: bui.TooltipAbove,
		Rows: []bui.TooltipRow{{
			Trigger:     linkTrigger,
			TriggerTone: bui.TooltipToneAccent,
			Detail:      theme.Tr("访问链接", "open link"),
		}},
	})
}

func (s *Session) blockHasInlineRewrite(idx int) bool {
	if s.aiDisabled || len(s.annotations) == 0 {
		return false
	}
	for _, ann := range s.annotations {
		if !isAnnotationVisible(ann) {
			continue
		}
		if _, _, ok := s.activeInlineRewrite(ann); !ok {
			continue
		}
		if _, _, ok := s.annotationBlockRange(ann, idx); ok {
			return true
		}
	}
	return false
}

func (s *Session) buildInlineDiffDisplaySpans(idx int, b *model.Block, baseSize float32, baseWeight int) []ui.Span {
	if b == nil || len(b.Spans) == 0 {
		return nil
	}
	pal := theme.Ocean()
	type inlineRW struct {
		lo, hi     int
		text       string
		busy       bool
		insertHere bool
		inserted   bool
	}
	var rewrites []inlineRW
	for _, ann := range s.annotations {
		if !isAnnotationVisible(ann) {
			continue
		}
		rwText, busy, ok := s.activeInlineRewrite(ann)
		if !ok {
			continue
		}
		lo, hi, ok := s.annotationBlockRange(ann, idx)
		if !ok {
			continue
		}
		aIdx := s.blockIndexByID(ann.StartBlockID)
		bIdx := s.blockIndexByID(ann.EndBlockID)
		endIdx := max(aIdx, bIdx)
		rewrites = append(rewrites, inlineRW{
			lo:         lo,
			hi:         hi,
			text:       rwText,
			busy:       busy,
			insertHere: idx == endIdx,
		})
	}

	style := newDisplaySpanStyle(baseSize, baseWeight, resolvedEditorFont(), &pal)
	spans := s.splitSpansForHighlights(idx, b.ID, b.Spans)
	out := make([]ui.Span, 0, len(spans)+len(rewrites))
	pos := 0
	for _, sp := range spans {
		n := len([]rune(sp.Text))
		s0, s1 := pos, pos+n
		inRewrite := false
		for i := range rewrites {
			if s1 > rewrites[i].lo && s0 < rewrites[i].hi {
				inRewrite = true
				break
			}
		}
		if inRewrite {
			u, _ := style.pure(sp)
			u.Strikethrough = true
			u.Color = pal.Placeholder
			u.Background = ui.Color{}
			out = append(out, u)
		} else {
			u, _ := s.buildDisplaySpan(idx, b, sp, s0, s1, &style, &pal)
			out = append(out, u)
		}
		pos = s1
		for i := range rewrites {
			if rewrites[i].insertHere && !rewrites[i].inserted && rewrites[i].hi == pos {
				rewrites[i].inserted = true
				fg := pal.SelectionFG
				bg := pal.AnnotationDone
				if rewrites[i].busy {
					fg = pal.TextSecondary
					bg = pal.Hover
				}
				out = append(out, ui.Span{
					Text:       rewrites[i].text,
					Size:       baseSize,
					Weight:     baseWeight,
					Color:      fg,
					Background: bg,
					Radius:     theme.RadiusXS,
				})
			}
		}
	}
	return stabilizeSystemUICJKPunctBeforeFontChange(out, resolvedEditorFont())
}

func (s *Session) buildDisplaySpans(idx int, b *model.Block, baseSize float32, baseWeight int) []ui.Span {
	if b == nil || len(b.Spans) == 0 {
		return nil
	}
	pal := theme.Ocean()
	style := newDisplaySpanStyle(baseSize, baseWeight, resolvedEditorFont(), &pal)
	spans := s.splitSpansForHighlights(idx, b.ID, b.Spans)
	out := make([]ui.Span, 0, len(spans))
	pos := 0
	for _, sp := range spans {
		n := len([]rune(sp.Text))
		u, _ := s.buildDisplaySpan(idx, b, sp, pos, pos+n, &style, &pal)
		out = append(out, u)
		pos += n
	}
	return stabilizeSystemUICJKPunctBeforeFontChange(out, resolvedEditorFont())
}

func (s *Session) buildInputTextRanges(idx int, b *model.Block) []ui.TextRange {
	pal := theme.Ocean()
	dark := pal.Dark
	var out []ui.TextRange
	pos := 0
	for _, sp := range b.Spans {
		rlen := len([]rune(sp.Text))
		s0, s1 := pos, pos+rlen
		pos = s1
		var tr ui.TextRange
		hasStyle := false
		if sp.Marks&model.MarkBold != 0 {
			tr.Start, tr.End, tr.Weight = s0, s1, 600
			hasStyle = true
		}
		if sp.Marks&model.MarkCode != 0 {
			tr.Start, tr.End, tr.Color = s0, s1, pal.InlineCodeFG
			if tr.Weight == 0 {
				tr.Weight = theme.WeightRegular
			}
			hasStyle = true
		} else if sp.Marks&model.MarkMath != 0 {
			tr.Start, tr.End, tr.Color = s0, s1, pal.Accent
			if tr.Weight == 0 {
				tr.Weight = theme.WeightRegular
			}
			hasStyle = true
		}
		if col, ok := theme.ResolveNamedFG(sp.FGColor, dark); ok {
			tr.Start, tr.End, tr.Color = s0, s1, col
			hasStyle = true
		} else if sp.Link != "" {
			tr.Start, tr.End, tr.Color = s0, s1, pal.Link
			hasStyle = true
		}
		if hasStyle {
			out = append(out, tr)
		}
	}
	// Find matches and selections are painted as bands behind glyphs rather than recolored.
	return out
}

func (s *Session) rangeHasAnnotation(id model.BlockID, start, end int) bool {
	idx := s.blockIndexByID(id)
	for _, ann := range s.annotations {
		aIdx := s.blockIndexByID(ann.StartBlockID)
		bIdx := s.blockIndexByID(ann.EndBlockID)
		if aIdx < 0 || bIdx < 0 || idx < aIdx || idx > bIdx {
			continue
		}
		aOff := 0
		if idx == aIdx {
			aOff = ann.StartOffset
		}
		bOff := 1 << 30
		if idx == bIdx {
			bOff = ann.EndOffset
		}
		if end > aOff && start < bOff {
			return true
		}
	}
	return false
}

// 把落在这一格里的查找命中换成格内坐标的高亮，当前那处用强调色加描边。
func (s *Session) appendTableCellFindBands(out []bui.RichBand, blockIdx, cellBase, cellLen int, pal *theme.Palette) []bui.RichBand {
	if !s.findOpen || len(s.findMatches) == 0 || cellLen <= 0 {
		return out
	}
	for i := s.firstFindMatchEndingAfter(blockIdx, cellBase); i < len(s.findMatches); i++ {
		m := s.findMatches[i]
		if m.BlockIdx != blockIdx || m.StartRune >= cellBase+cellLen {
			break
		}
		lo, hi := max(m.StartRune-cellBase, 0), min(m.EndRune-cellBase, cellLen)
		if hi <= lo {
			continue
		}
		band := bui.RichBand{Start: lo, End: hi, Fill: pal.FindMatch, Radius: theme.RadiusXS, TintOver: true}
		if i == s.findCurrent {
			band.Fill = pal.FindActive
			band.Ring = pal.FindRing
		}
		out = append(out, band)
	}
	return out
}

func (s *Session) rangeHasFindMatch(idx, start, end int) bool {
	if !s.findOpen {
		return false
	}
	i := s.firstFindMatchEndingAfter(idx, start)
	return i < len(s.findMatches) && s.findMatches[i].BlockIdx == idx && s.findMatches[i].StartRune < end
}

// --- Code Block + Syntax Highlight + Preview ---

const (
	codeHeaderPad   = 34
	codePreviewPadY = 12
)

func (s *Session) renderCodeBlock(c *ui.Context, idx int, b *model.Block, isFocused, isHovered, readOnly bool) {
	pal := theme.Ocean()
	dark := pal.Dark
	id := b.ID
	if st := s.codeVirtCache[id]; st != nil {
		// The focused text area has different geometry from the virtual preview.
		st.active = false
		if st.code != b.Code {
			delete(s.codeVirtCache, id)
		}
	}
	canon := codepreview.CanonicalLanguage(b.Language)
	if canon == "mindmap" {
		s.renderMindMapCodeBlock(c, idx, b, isFocused, isHovered, readOnly)
		return
	}
	if spec, isWeb := ParseWebSpec(b); isWeb {
		if s.webEditing[b.ID] && !isFocused {
			delete(s.webEditing, b.ID)
		}
		if !s.webEditing[b.ID] {
			s.renderWebBlock(c, idx, b, spec, isFocused, isHovered, readOnly)
			return
		}
	}
	custom := s.pluginPreview(canon, b.Code)
	previewable := s.isCodeBlockPreviewable(canon, b.Code)
	forceSource := s.codeBlockForceSourceForReadOnlySearch(idx, b)
	previewOnly := s.isPreviewOnlyCodeBlock(idx)
	glassShell := theme.GlassShellEnabled()

	cardRadius := theme.RadiusSM
	if glassShell {
		cardRadius = theme.RadiusMenuG
	}
	// Frontmatter has no language to switch, so it skips the 34px header band and
	// floats only a Copy button over its top-right corner on hover.
	frontmatter := isFrontmatterBlock(idx, b)
	padTop, padBottom := s.scale(codeHeaderPad), s.scale(10)
	if frontmatter {
		padTop, padBottom = s.scale(12), s.scale(12)
	}
	card := ui.Column(c.Key("code-card")).FillWidth().Radius(cardRadius).
		Background(pal.CodeBlockBG).Padding(padTop, s.scale(12), padBottom, s.scale(12)).Gap(s.scale(8))
	codePeers := s.collabBlockPeers(idx)
	_, _, fullCodeSel, codeBlockSelOk := s.blockSelectionSpanRange(idx)
	localCodeFrame := (codeBlockSelOk && (s.hasMultiBlockSelection() || (previewOnly && fullCodeSel))) || (isFocused && previewOnly && !s.canvasSelectingElsewhere(idx))
	if localCodeFrame || len(codePeers) > 0 {
		accent := pal.Accent
		tintFill := codeBlockSelOk && (s.hasMultiBlockSelection() || (previewOnly && fullCodeSel))
		selTint := pal.SelectionBG.Alpha(0.22)
		now := time.Now()
		card.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 1 || r.H <= 1 {
				return
			}
			if localCodeFrame {
				if tintFill {
					p.Fill(r, selTint, cardRadius)
				}
				p.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H - 1}, accent, cardRadius, 1)
			}
			if len(codePeers) > 0 {
				paintCollabCardFrame(p, r, cardRadius, codePeers, pal, now, false)
				if frontmatter {
					paintCollabBadgeRow(p, r.X+r.W-s.scale(10), r.Y+s.scale(6), r, codePeers, func(peer CollabPeerOverlay) string {
						return s.collabCodeHeaderHint(idx, b, peer, now)
					}, pal, now, true)
				}
			}
		})
	}
	bui.Probe(card, fmt.Sprintf("code-card-%d", id))

	card.Children(func() {
		// Top controls bar: left Source toggle (for Mermaid/LaTeX/CSV), right Copy + Lang pill
		hdrRight := s.scale(theme.Space8)
		buttonH, iconButtonRadius := theme.HeightMicro, float32(0)
		if glassShell {
			hdrRight = s.scale(theme.Space12)
			buttonH, iconButtonRadius = s.scale(theme.HeightMicro), theme.RadiusPill
		}
		hdr := ui.Row(c.Key("code-hdr")).Absolute().Top(s.scale(theme.Space6)).Left(s.scale(theme.Space12)).Right(hdrRight).Height(s.scale(theme.HeightMicro)).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(s.scale(theme.Space8))
		bui.DisableContextMenu(hdr)
		hdr.Children(func() {
			left := ui.Row(c.Key("code-hdr-left")).AlignItems(ui.Center).Gap(theme.Space6)
			left.Children(func() {
				if previewable {
					srcOpen := b.ShowSource || strings.TrimSpace(b.Code) == "" || forceSource
					modeIdx := 0
					if srcOpen {
						modeIdx = 1
					}
					if bui.SegmentedControlWithOptions(c, fmt.Sprintf("cb-view-mode-%d", id), &modeIdx, []bui.SegmentOption{
						{ID: fmt.Sprintf("cb-preview-toggle-%d", id), Label: theme.Tr("预览", "Preview")},
						{ID: fmt.Sprintf("cb-source-toggle-%d", id), Label: theme.Tr("源码", "Source")},
					}, bui.SegmentedControlOptions{
						TrackHeight: buttonH,
					}) {
						b.ShowSource = modeIdx == 1
						s.persistCodeShowSource()
						s.virtIndex = nil
						if b.ShowSource && !readOnly {
							endOff := len([]rune(b.Code))
							s.focusedBlock = idx
							s.selAnchor = Position{Block: idx, Offset: endOff}
							s.selHead = s.selAnchor
							s.multiSelFocusPending = false
							s.focusPending = true
							s.selSyncPending = true
						} else if !b.ShowSource && s.focusedBlock == idx && s.needsDetachedSelectionFocus() {
							s.multiSelFocusPending = true
							s.focusPending = false
						}
					}
				}
			})

			right := ui.Row(c.Key("code-hdr-right")).AlignItems(ui.Center).Gap(theme.Space4)
			if glassShell {
				right.MinWidth(0).Shrink(1)
			}
			right.Children(func() {
				if !frontmatter && len(codePeers) > 0 {
					now := time.Now()
					pulse := collabPulseFactor(now)
					maxChips := min(len(codePeers), 2)
					for _, cp := range codePeers[:maxChips] {
						col := theme.CollabColor(cp.ColorHex, pal)
						editing := cp.IsActivelyEditing(now)
						lbl := cp.DisplayName()
						hint := s.collabCodeHeaderHint(idx, b, cp, now)
						chip := ui.Row(c.Key("code-peer-"+cp.ClientID)).
							Height(buttonH).
							Padding(0, theme.Space6).
							Radius(theme.RadiusPill).
							Background(theme.CollabSurfaceTint(cp.ColorHex, pal, editing)).
							Border(1, col.Alpha(0.55)).
							AlignItems(ui.Center).
							Gap(theme.Space4).
							Shrink(0)
						chip.Children(func() {
							dot := ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(col).Shrink(0)
							if editing {
								dot.Border(theme.Space2, col.Alpha(0.28+0.35*pulse))
							}
							ui.Text(c, lbl).FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
							if hint != "" {
								ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
							}
						})
					}
					if len(codePeers) > maxChips {
						ui.Box(c).Height(buttonH).Padding(0, theme.Space6).Radius(theme.RadiusPill).
							Background(pal.Hover).Center().Shrink(0).Children(func() {
							ui.Text(c, fmt.Sprintf("+%d", len(codePeers)-maxChips)).
								FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
						})
					}
				}
				showControls := isFocused || isHovered || s.codeLangMenuBlock == id
				if showControls || previewable {
					if !frontmatter && !previewOnly && !readOnly && isFocused && s.hasNonEmptySelection() {
						selA, selB := s.orderedSelection()
						if selA.Block == idx && selB.Block == idx && selB.Offset > selA.Offset {
							if !s.aiDisabled && s.isMarkdownNote() && s.canReplaceSelection() {
								aiBtn := bui.IconButton(c, icons.Sparkles, bui.IconButtonOptions{
									ID:         fmt.Sprintf("code-ai-%d", id),
									Label:      theme.Tr("AI 改写", "AI rewrite"),
									Size:       buttonH,
									IconSize:   theme.IconInline,
									Radius:     iconButtonRadius,
									CardBorder: glassShell,
								})
								if aiBtn.Clicked() {
									s.OpenInlineAIOnSelection()
								}
							}
							if !s.minimal && !s.annotationsDisabled {
								commentBtn := bui.IconButton(c, icons.TbComment, bui.IconButtonOptions{
									ID:         fmt.Sprintf("code-comment-%d", id),
									Label:      theme.Tr("添加批注", "Add annotation"),
									Size:       buttonH,
									IconSize:   theme.IconInline,
									Radius:     iconButtonRadius,
									CardBorder: glassShell,
								})
								if commentBtn.Clicked() {
									s.toggleToolbarPop("comment")
								}
							}
						}
					}
					copyGlyph := icons.Copy
					if s.codeCopiedBlock == id {
						copyGlyph = icons.Check
					}
					copyBtn := bui.IconButton(c, copyGlyph, bui.IconButtonOptions{
						ID:         fmt.Sprintf("code-copy-%d", id),
						Label:      theme.Tr("复制代码", "Copy code"),
						Size:       buttonH,
						IconSize:   theme.IconInline,
						Radius:     iconButtonRadius,
						CardBorder: glassShell,
					})
					if copyBtn.Clicked() {
						c.Services().WriteClipboard(b.Code)
						s.codeCopiedBlock = id
					}
					if frontmatter {
						return
					}

					codeCols := pal.CodeBlock()
					pillFG := codeCols.PillFG
					pillHoverFG := codeCols.PillHoverFG
					pillBG := codeCols.PillBG
					pillHoverBG := codeCols.PillHoverBG
					langID := fmt.Sprintf("code-lang-%d", id)
					langBtn := ui.ButtonBase(c.Key(langID)).Height(buttonH).PaddingX(theme.Space8).
						Radius(theme.RadiusSM).Center().
						Cursor(ui.CursorPointer).Label(languageDisplayLabel(b.Language))
					langHovered := langBtn.Hovered()
					langPressed := langBtn.Pressed()
					langActive := s.codeLangMenuBlock == id
					langBG := pillBG
					langFG := pillFG
					if langHovered || langPressed || langActive {
						langBG = pillHoverBG
						langFG = pillHoverFG
					}
					if glassShell {
						bui.GlassControlSurface(langBtn.MinWidth(0).Shrink(1), langHovered, langPressed, langActive)
						langFG = pal.TextSecondary
						if langHovered || langPressed || langActive {
							langFG = pal.Text
						}
					} else {
						bui.AnimateSurfaceColors(langBtn, langBG, pal.MenuSeparator, true)
					}
					bui.TactileCard(langBtn, langHovered, langPressed, langActive, false)
					langBtn.Children(func() {
						label := ui.Text(c, languageDisplayLabel(b.Language)).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							FontWeight(theme.WeightRegular).TextColor(langFG).SingleLine()
						if glassShell {
							label.MinWidth(0).Shrink(1).Ellipsis("…")
						}
					})
					bui.Probe(langBtn, langID)
					s.recordOverlayBtn(langID, langBtn)
					if langActive {
						s.notePopTrigger("code-lang", langBtn)
					}
					if langBtn.Clicked() && !readOnly {
						if s.codeLangMenuBlock == id {
							s.codeLangMenuBlock = 0
						} else {
							s.codeLangMenuBlock = id
						}
					}
				}
			})
		})

		// Preview rendering for Mermaid / LaTeX / CSV / Markdown
		showMarkdownPreview := canon == "markdown" && previewable && !b.ShowSource && strings.TrimSpace(b.Code) != "" && !forceSource
		if custom != nil {
			s.renderPluginPreview(c, idx, b, custom, readOnly)
		} else if showMarkdownPreview {
			s.renderCodePreview(c, idx, b, canon, b.Code, readOnly)
		} else if previewable && canon != "markdown" && !forceSource {
			s.renderCodePreview(c, idx, b, canon, b.Code, readOnly)
		}

		// Source code editor or syntax-highlighted view
		if !previewable || b.ShowSource || strings.TrimSpace(b.Code) == "" || forceSource {
			cdFont := resolvedCodeFont()
			codeFG := pal.CodeBlock().TextFG
			codeFontSz := s.codeFontSize()
			codeMinLineH := s.scale(21)
			codeSelMinH := s.scale(19)
			codePlaceholder := theme.Tr("// 输入代码…", "// Write code…")
			peerBands := s.collabHighlightBands(idx, b, pal)
			codeText := b.Code
			drawCodeOverlay := func(p *ui.Painter, r ui.Rect) {
				s.recordBlockTextWinRect(id, r)
				if len(peerBands) > 0 && r.W > 0 {
					layout := s.cachedShapeBlock(id, codeText, nil, idx, cdFont, codeFontSz, theme.WeightRegular, 1.5, r.W, false)
					drawCollabCodeBands(p, r, layout, codeText, 0, peerBands)
				}
			}
			inOriginDrag := s.isMouseDragging() && s.mouseOriginBlock == idx
			if isFocused && !readOnly && !s.needsDetachedSelectionFocus() && (!s.hasMultiBlockSelection() || inOriginDrag) {
				draft := b.Code
				handle := *s.blockHandle(id)
				svc := c.Services()
				ta, codeInput := codeTextArea(c.Key("code-input"), card, &draft, s.selSyncPending || s.focusPending)
				ta.FillWidth().
					Padding(0).BorderWidth(0).Background(ui.Transparent).
					Font(cdFont).FontSize(codeFontSz).LineHeight(1.5).MinHeight(codeMinLineH).TextColor(codeFG).
					Placeholder(codePlaceholder).PlaceholderColor(pal.Placeholder).
					SelectionColor(pal.EditorSelectionBG()).CaretColor(pal.Accent).CaretWidth(2).Bind(&handle)
				bui.AutoHideScrollbars(c, ta)
				bui.ContextMenu(ta, func(m *ui.Menu) {
					m.EditItems()
					if !s.hasNonEmptySelection() {
						return
					}
					canAI := !s.aiDisabled && !readOnly && s.isMarkdownNote() && s.canReplaceSelection()
					canComment := !s.minimal && !s.annotationsDisabled
					if !canAI && !canComment {
						return
					}
					m.Separator()
					if canAI && m.Item(theme.Tr("AI 改写", "AI rewrite")).Chosen() {
						s.OpenInlineAIOnSelection()
					}
					if canComment && m.Item(theme.Tr("添加批注", "Add annotation")).Chosen() {
						s.toggleToolbarPop("comment")
					}
				})
				ta.OnPaste(func(pasted string) bool {
					if s.pasteLargeSource(pasted) {
						return true
					}
					if pasted == "" {
						return s.PasteFromClipboard(svc, "", true)
					}
					return false
				})
				s.recordBlockTextLayoutBounds(id, ta)
				taDragging := s.updateFocusedInputDrag(c, s.frameRoot, ta, idx)
				s.restoreCodeClickSelection(ta, idx)
				syncSel := s.selSyncPending && s.selAnchor.Block == idx && s.selHead.Block == idx
				var codeSelLo, codeSelHi int
				hasCodeSel := false
				if s.canvasOwnsSelection() || s.hasMultiBlockSelection() || (syncSel && s.hasNonEmptySelection()) {
					ta.SelectionColor(ui.Transparent).CaretColor(ui.Transparent)
					if lo, hi, _, selOk := s.blockSelectionSpanRange(idx); selOk && hi > lo {
						codeSelLo, codeSelHi, hasCodeSel = lo, hi, true
					}
				} else if selA, selB := ta.TextSelection(); !syncSel && selA != selB {
					ta.CaretColor(ui.Transparent)
					if !ta.Composing() {
						ta.SelectionColor(ui.Transparent)
						codeSelLo, codeSelHi, hasCodeSel = min(selA, selB), max(selA, selB), true
					}
				}
				if hasCodeSel {
					selFill := pal.EditorSelectionBG()
					blockID := id
					codeText := draft
					lo, hi := codeSelLo, codeSelHi
					ta.Draw(func(p *ui.Painter, r ui.Rect) {
						if r.W <= 0 {
							return
						}
						for _, sr := range s.codeSelectionRects(blockID, codeText, cdFont, codeFontSz, r.W, lo, hi) {
							h := max(sr.H-1, codeSelMinH)
							p.Fill(ui.Rect{
								X: r.X + sr.X - 2,
								Y: r.Y + sr.Y + (sr.H-h)*0.5,
								W: sr.W + 4,
								H: h,
							}, selFill, 4)
						}
					})
				}
				ranges := s.cachedCodeSyntaxFor(id, draft, canon, dark, false).ranges
				if len(ranges) > 0 {
					ta.TextRanges(s.visibleCodeColors(c, ta, draft, ranges, codeMinLineH, syncSel)...)
				}
				s.sizeCodeInput(c, ta, codeInput, draft, codeMinLineH, syncSel, drawCodeOverlay)
				isFullCodeBlockSelected := func(textLen int) bool {
					if textLen <= 0 {
						return true
					}
					a, bSel := s.orderedSelection()
					return a.Block == idx && bSel.Block == idx && a.Offset == 0 && bSel.Offset >= textLen
				}
				codeComposing := ta.Composing()
				if codeComposing {
					s.frameCodeComposing = true
				}
				liveCodeComposing := codeComposing
				ta.ObserveInput(func(ev ui.InputEvent) {
					// Queued input must apply to the latest document binding.
					if codeInput.buffer == nil {
						codeInput.text = ""
					}
					switch ev.Kind {
					case ui.InputCompose:
						liveCodeComposing = ev.Text != ""
						if liveCodeComposing {
							s.frameCodeComposing = true
						}
					case ui.InputText:
						liveCodeComposing = false
					case ui.InputCommand:
						liveCodeComposing = false
						switch ev.Text {
						case "selectAll":
							if s.hasMultipleVisibleBlocks() && isFullCodeBlockSelected(len([]rune(s.doc.Blocks[idx].Code))) {
								s.SelectAllBlocks()
							}
						case "undo", "redo":
							// Intercept native Edit -> Undo/Redo so macOS menu commands route
							// through Session's document undo stack instead of TextAreaBase's local stack.
							s.codeUndoCmd = ev.Text
						}
					}
				})
				prevCode := b.Code
				ta.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
					if !(liveCodeComposing || (codeComposing && k.Text() == prevCode)) && s.outlinePanelCapturesNav(nil) && isOutlineNavKey(k.Key, k.Mods) && s.handleOutlinePanelKey(c, k.Key, k.Mods) {
						return true
					}
					if k.Key == ui.KeyTab && (k.Mods == 0 || k.Mods == ui.Shift) {
						if !s.readOnly {
							cur := k.Text()
							selA := len([]rune(cur))
							selB := selA
							if s.selAnchor.Block == idx && s.selHead.Block == idx {
								selA, selB = s.selAnchor.Offset, s.selHead.Offset
							}
							nextText, nextA, nextB := applyCodeBlockTab(cur, selA, selB, k.Mods == ui.Shift)
							if nextText != cur {
								k.SetText(nextText)
								s.applyBlockTextEdit(idx, nextText, nextB)
								s.selAnchor = Position{Block: idx, Offset: nextA}
								s.selHead = Position{Block: idx, Offset: nextB}
								s.selSyncPending = true
							}
						}
						return true
					}
					if s.navigateFromCodeKey(idx, k.Key, k.Mods, k.Text()) {
						return true
					}
					if k.Mods == ui.Cmd && k.Key == ui.KeyA {
						if s.hasMultipleVisibleBlocks() && isFullCodeBlockSelected(len([]rune(k.Text()))) {
							s.SelectAllBlocks()
							return true
						}
					}
					if k.Mods == ui.Cmd && k.Key == ui.KeyZ {
						s.Undo()
						return true
					}
					if (k.Mods == ui.Cmd|ui.Shift && k.Key == ui.KeyZ) || (k.Mods == ui.Cmd && k.Key == ui.KeyY) {
						s.Redo()
						return true
					}
					if k.Mods == 0 && (k.Key == ui.KeyBackspace || k.Key == ui.KeyDelete) {
						if s.hasMultiBlockSelection() {
							return s.DeleteSelection()
						}
						if k.Key == ui.KeyBackspace && k.Text() == "" {
							return s.handleBackspaceOnBlock(idx, "", 0)
						}
					}
					return false
				}))
				if s.focusPending {
					ta.Focus(ui.FocusOptions{PreventScroll: s.focusPreventScroll})
					s.focusPending = false
					s.focusPreventScroll = false
				}
				if syncSel {
					ta.SetTextSelection(s.selAnchor.Offset, s.selHead.Offset)
					s.selSyncPending = false
				}
				if cmd := s.codeUndoCmd; cmd != "" {
					s.codeUndoCmd = ""
					if cmd == "undo" {
						s.Undo()
					} else {
						s.Redo()
					}
					s.scheduleRebuild(c)
				} else if ta.Changed() && !codeInput.synced {
					_, selEnd := ta.TextSelection()
					s.applyBlockTextEdit(idx, draft, selEnd)
				} else if !s.selSyncPending && !taDragging && ta.Focused() && s.selAnchor.Block == s.selHead.Block &&
					(s.mouseMode == mouseSelNone || s.mouseOriginBlock == idx) {
					// A press on the canvas (another block, the margin) has just set
					// the selection there: the input still focused until the release
					// must not pull it back into the code block.
					selStart, selEnd := ta.TextSelection()
					s.selAnchor = Position{Block: idx, Offset: selStart}
					s.selHead = Position{Block: idx, Offset: selEnd}
				}
				if ta.Focused() {
					s.frameTabChildFocused = true
				}
				s.setBlockHandle(id, handle)
			} else if s.shouldVirtualizeReadOnlyCode(b) {
				s.renderVirtualizedReadOnlyCode(c, idx, b, canon, dark, cdFont, codeFG, codeFontSz, codeMinLineH, codeSelMinH, padTop, peerBands)
			} else {
				spans := s.cachedCodeSyntaxFor(id, b.Code, canon, dark, true).spans
				var rt ui.Element
				if len(spans) == 0 {
					rt = ui.Text(c.Key("code-empty"), codePlaceholder).PreserveSpaces().SingleLine().
						Font(cdFont).FontSize(codeFontSz).LineHeight(1.5).MinHeight(codeMinLineH).TextColor(pal.Placeholder).FillWidth()
					if _, _, _, selOk := s.blockSelectionSpanRange(idx); selOk && s.hasMultiBlockSelection() {
						selFill := pal.EditorSelectionBG()
						rt.Draw(func(p *ui.Painter, r ui.Rect) {
							if r.W <= 0 || r.H <= 0 {
								return
							}
							h := max(r.H-1, codeSelMinH)
							p.Fill(ui.Rect{X: r.X - 2, Y: r.Y + (r.H-h)*0.5, W: r.W + 4, H: h}, selFill, theme.RadiusXS)
						})
					}
				} else {
					rt = ui.RichText(c.Key("code-rt"), spans...).PreserveSpaces().Font(cdFont).
						FontSize(codeFontSz).LineHeight(1.5).MinHeight(codeMinLineH).TextColor(codeFG).FillWidth()
					if selLo, selHi, _, selOk := s.blockSelectionSpanRange(idx); selOk && selHi > selLo {
						selFill := pal.EditorSelectionBG()
						blockID := id
						codeText := b.Code
						lo, hi := selLo, selHi
						rt.Draw(func(p *ui.Painter, r ui.Rect) {
							if r.W <= 0 {
								return
							}
							for _, sr := range s.codeSelectionRects(blockID, codeText, cdFont, codeFontSz, r.W, lo, hi) {
								h := max(sr.H-1, codeSelMinH)
								p.Fill(ui.Rect{
									X: r.X + sr.X - 2,
									Y: r.Y + sr.Y + (sr.H-h)*0.5,
									W: sr.W + 4,
									H: h,
								}, selFill, theme.RadiusXS)
							}
						})
					}
				}
				rt.Opacity(1).Cursor(ui.CursorText)
				s.recordBlockTextLayoutBounds(id, rt)
				rt.DrawOver(drawCodeOverlay)
			}
		}
	})
}

func (s *Session) cachedCodeSyntaxFor(id model.BlockID, code, canon string, dark, display bool) cachedCodeSyntax {
	if s.codeSyntaxCache == nil {
		s.codeSyntaxCache = make(map[model.BlockID]cachedCodeSyntax)
	}
	// Resolve colors once and key the cache on them, so a skin swap or recolor
	// between reads can never pin stale highlight colors.
	synPal := syntaxPalette(dark)
	colors := syntaxColorKey{syn: synPal.Syntax(), add: synPal.DiffAddFG, del: synPal.DiffDelFG}
	langGen := languageGeneration()
	entry, ok := s.codeSyntaxCache[id]
	if !ok || entry.code != code || entry.canon != canon || entry.dark != dark || entry.colors != colors || entry.langGen != langGen {
		entry = cachedCodeSyntax{code: code, canon: canon, dark: dark, colors: colors, langGen: langGen}
		tokens := tokenizeCode(code, canon)
		entry.ranges = make([]ui.TextRange, len(tokens))
		for i, tk := range tokens {
			entry.ranges[i] = ui.TextRange{Start: tk.Start, End: tk.End, Color: colors.color(tk.Kind)}
		}
		s.codeSyntaxCache[id] = entry
	}
	// TextArea consumes ranges directly. Materialize display spans only
	// when the block actually switches to its read-only rich text view.
	if display && entry.spans == nil && code != "" {
		if len(entry.ranges) == 0 {
			entry.spans = []ui.Span{{Text: code}}
		} else {
			r := []rune(code)
			entry.spans = make([]ui.Span, 0, len(entry.ranges)*2+1)
			cursor := 0
			for _, tk := range entry.ranges {
				if tk.Start > cursor {
					entry.spans = append(entry.spans, ui.Span{Text: string(r[cursor:tk.Start])})
				}
				entry.spans = append(entry.spans, ui.Span{Text: string(r[tk.Start:tk.End]), Color: tk.Color})
				cursor = tk.End
			}
			if cursor < len(r) {
				entry.spans = append(entry.spans, ui.Span{Text: string(r[cursor:])})
			}
		}
		s.codeSyntaxCache[id] = entry
	}
	return entry
}

const maxPreviewCSVDataRows = 100

func (s *Session) cachedCodePreviewFor(id model.BlockID, canon, src string) cachedCodePreview {
	if s.codePreviewCache == nil {
		s.codePreviewCache = make(map[model.BlockID]cachedCodePreview)
	}
	if entry, ok := s.codePreviewCache[id]; ok && entry.code == src && entry.canon == canon {
		return entry
	}
	entry := cachedCodePreview{code: src, canon: canon}
	switch canon {
	case "csv":
		entry.csvLayout = &csvPreviewLayout{}
		entry.csvRows, entry.csvTruncated = codepreview.ParseCSVLimited(src, maxPreviewCSVDataRows+1)
	case "latex":
		entry.mathText, entry.mathErr = codepreview.FormatMath(src)
	case "mermaid":
		entry.mmdNodes, entry.mmdLabels, entry.mmdEdges, entry.mmdErr = codepreview.ParseMermaid(src)
		if len(entry.mmdEdges) >= 48 || len(entry.mmdEdges) == 0 && len(entry.mmdNodes) >= 512 {
			entry.mmdLayout = &mermaidNodeLayout{}
		}
	case "markdown":
		entry.mdPreview = buildMarkdownCodePreview(src)
	}
	s.codePreviewCache[id] = entry
	return entry
}

func (s *Session) renderFoldedCollabPeersBar(c *ui.Context, headingID model.BlockID, peers []CollabPeerOverlay) {
	pal := theme.Ocean()
	now := time.Now()
	pulse := collabPulseFactor(now)
	bar := ui.Row(c.Key(fmt.Sprintf("fold-collab-%d", headingID))).
		FillWidth().Wrap().AlignItems(ui.Center).Gap(theme.Space6).
		Margin(theme.Space4, 0, theme.Space2, 0)
	bui.DisableContextMenu(bar)
	bar.Children(func() {
		maxShow := min(len(peers), 3)
		for _, peer := range peers[:maxShow] {
			col := theme.CollabColor(peer.ColorHex, pal)
			editing := peer.IsActivelyEditing(now)
			status := theme.Tr("在折叠章节中", "in folded section")
			if editing {
				status = theme.Tr("正在折叠章节中编写", "editing inside")
			}
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("fold-peer-%d-%s", headingID, peer.ClientID))).
				Height(theme.HeightMicro).
				Padding(0, theme.Space8).
				Radius(theme.RadiusPill).
				Background(theme.CollabSurfaceTint(peer.ColorHex, pal, editing)).
				Border(1, col.Alpha(0.55)).
				AlignItems(ui.Center).
				Gap(theme.Space4).
				Cursor(ui.CursorPointer).
				KeepFocus().
				Label(peer.DisplayName() + theme.Tr("，", ", ") + status)
			if btn.Hovered() {
				btn.Background(col.Alpha(0.22)).Border(1, col)
			}
			btn.Children(func() {
				dot := ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(col).Shrink(0)
				if editing {
					dot.Border(theme.Space2, col.Alpha(0.28+0.35*pulse))
				}
				ui.Text(c, peer.DisplayName()).
					FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
				ui.Text(c, status).FontSize(theme.FontSmall).TextColor(pal.TextSecondary).SingleLine()
			})
			if btn.Clicked() {
				s.JumpToCollabPeer(peer.ClientID)
			}
		}
		if len(peers) > maxShow {
			ui.Box(c).Height(theme.HeightMicro).Padding(0, theme.Space6).Radius(theme.RadiusPill).
				Background(pal.Hover).Center().Children(func() {
				ui.Text(c, fmt.Sprintf("+%d", len(peers)-maxShow)).
					FontSize(theme.FontSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
			})
		}
	})
}

func (s *Session) renderCodePreview(c *ui.Context, idx int, b *model.Block, canon, src string, readOnly bool) {
	const (
		maxPreviewMermaidEdges = 120
	)
	id := b.ID
	pal := theme.Ocean()
	now := time.Now()
	f14 := s.scale(14)
	prev := s.cachedCodePreviewFor(id, canon, src)
	if canon == "markdown" {
		s.renderMarkdownCodePreview(c, idx, b, prev.mdPreview, readOnly)
		return
	}
	previewPeers := s.collabCodePreviewPeers(idx, b)

	if canon == "csv" && len(prev.csvRows) > 0 {
		rows := prev.csvRows
		truncated := prev.csvTruncated
		if len(rows) > maxPreviewCSVDataRows+1 {
			rows = rows[:maxPreviewCSVDataRows+1]
			truncated = true
		}
		maxCols := 0
		for _, row := range rows {
			maxCols = max(maxCols, len(row))
		}
		type csvCellKey struct{ r, c int }
		csvCellPeers := make(map[csvCellKey][]CollabPeerOverlay)
		for _, pp := range previewPeers {
			if pp.hasOff {
				if rr, cc, ok := csvCellAtOffset(src, pp.runeOff); ok && rr >= 0 && rr < len(rows) && cc >= 0 && cc < maxCols {
					csvCellPeers[csvCellKey{r: rr, c: cc}] = append(csvCellPeers[csvCellKey{r: rr, c: cc}], pp.peer)
				}
			}
		}
		renderCSVTable := func() {
			drawGrid := func(minW float32) {
				grid := bui.TableGrid(c.Key("code-preview"), pal.Table().Border)
				bui.DisableContextMenu(grid)
				if minW > 0 {
					grid.MinWidth(minW)
				} else {
					grid.FillWidth()
				}
				if bui.IsProbeEnabled() {
					bui.Probe(grid, fmt.Sprintf("code-preview-%d", id))
				}
				view := s.csvViewport(c, grid, id, prev.csvLayout, rows, maxCols, minW, f14)
				renderPlainTableRowsDecorated(c, grid, rows, f14, s.zoom(), func(cell string) string { return cell }, view, func(r, col int, cellEl ui.Element) {
					if ps := csvCellPeers[csvCellKey{r: r, c: col}]; len(ps) > 0 {
						cellEl.DrawOver(func(p *ui.Painter, rect ui.Rect) {
							paintCollabCSVCell(p, rect, ps, r, col, pal, now)
						})
					}
				})
			}
			if maxCols > 6 {
				minW := float32(maxCols) * 80 * s.zoom()
				sc := bui.ScrollHorizontal(c.Key("code-preview-csv-scroll"), s.tableHScroll(id)).FillWidth().HandleInput(s.scrollOverStrip)
				bui.DisableContextMenu(sc)
				sc.Children(func() {
					drawGrid(minW)
				})
				return
			}
			drawGrid(0)
		}
		if truncated {
			wrap := ui.Column(c.Key("code-preview-csv-wrap")).FillWidth().Gap(theme.Space6)
			bui.DisableContextMenu(wrap)
			wrap.Children(func() {
				renderCSVTable()
				ui.Text(c, fmt.Sprintf(theme.Tr("已省略其余行（仅展示前 %d 行）", "Remaining rows omitted (showing first %d rows)"), maxPreviewCSVDataRows)).
					FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
			})
			return
		}
		renderCSVTable()
		return
	}

	box := ui.Column(c.Key("code-preview")).FillWidth().Padding(s.scale(codePreviewPadY), s.scale(14)).Gap(s.scale(8))
	bui.DisableContextMenu(box)
	if theme.GlassShellEnabled() {
		bui.GroupCardSurface(box).Radius(theme.RadiusMD)
	} else {
		box.Radius(theme.RadiusSM).Background(pal.Paper).Border(1, pal.Hairline)
	}
	if bui.IsProbeEnabled() {
		bui.Probe(box, fmt.Sprintf("code-preview-%d", id))
	}
	if canon == "latex" && len(previewPeers) > 0 {
		var mathPeers []CollabPeerOverlay
		for _, pp := range previewPeers {
			mathPeers = append(mathPeers, pp.peer)
		}
		box.DrawOver(func(p *ui.Painter, r ui.Rect) {
			paintCollabCardFrame(p, r, theme.RadiusSM, mathPeers, pal, now, true)
		})
	}

	box.Children(func() {
		switch canon {
		case "csv":
			ui.Text(c, theme.Tr("CSV 内容为空", "Empty CSV")).FontSize(f14).TextColor(pal.TextSecondary)
		case "latex":
			formatted, errMsg := prev.mathText, prev.mathErr
			if formatted != "" {
				ui.Row(c.Key("math-paper")).FillWidth().Center().Padding(s.scale(8), s.scale(12)).Children(func() {
					ui.Text(c, formatted).FontSize(s.scale(18)).FontWeight(theme.WeightControl).TextColor(pal.Text)
				})
			}
			if errMsg != "" {
				ui.Text(c, errMsg).FontSize(f14).TextColor(pal.Danger)
			}
		case "mermaid":
			nodes, labels, edges, errMsg := prev.mmdNodes, prev.mmdLabels, prev.mmdEdges, prev.mmdErr
			if errMsg != "" {
				ui.Text(c, errMsg).FontSize(f14).TextColor(pal.Danger)
				return
			}
			edgePeers := make(map[int][]CollabPeerOverlay)
			nodePeers := make(map[string][]CollabPeerOverlay)
			for _, pp := range previewPeers {
				if pp.hasOff {
					eIdx, nID := mermaidTargetAtOffset(src, pp.runeOff, nodes, edges)
					if eIdx >= 0 {
						edgePeers[eIdx] = append(edgePeers[eIdx], pp.peer)
					} else if nID != "" {
						nodePeers[nID] = append(nodePeers[nID], pp.peer)
					}
				}
			}
			if len(edges) > 0 {
				renderEdges := edges
				omitted := 0
				if len(renderEdges) > maxPreviewMermaidEdges {
					omitted = len(renderEdges) - maxPreviewMermaidEdges
					renderEdges = renderEdges[:maxPreviewMermaidEdges]
				}
				drawEdges := func(first, end int, measure []ui.Element) {
					for eIdx := first; eIdx < end; eIdx++ {
						e := renderEdges[eIdx]
						row := ui.Row(c.Key(tableRowUIKey{row: eIdx})).AlignItems(ui.Center).Gap(s.scale(8)).Wrap().Padding(theme.Space2, theme.Space4)
						if measure != nil {
							measure[eIdx] = row
						}
						if eps := edgePeers[eIdx]; len(eps) > 0 {
							row.FillWidth().DrawOver(func(p *ui.Painter, r ui.Rect) {
								paintCollabPreviewRow(p, r, eps, pal, now)
							})
						}
						row.Children(func() {
							mermaidNodeBox(c, labels[e.From], f14, nodePeers[e.From], pal, now)
							ui.Text(c, mermaidArrowLabel(e.Label)).FontSize(f14).TextColor(pal.Accent).FontWeight(theme.WeightTitle)
							mermaidNodeBox(c, labels[e.To], f14, nodePeers[e.To], pal, now)
						})
					}
				}
				if prev.mmdLayout == nil {
					drawEdges(0, len(renderEdges), nil)
				} else {
					column := ui.Column(c.Key("mmd-edges")).FillWidth().Gap(s.scale(8))
					first, end, measure := s.mermaidWindow(c, column, b, prev, len(renderEdges))
					column.Children(func() { drawEdges(first, end, measure) })
				}
				if omitted > 0 {
					ui.Text(c, fmt.Sprintf(theme.Tr("已省略其余 %d 条连接", "%d more connections omitted"), omitted)).
						FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
				}
			} else {
				row := ui.Row(c.Key("mmd-nodes")).Gap(s.scale(8)).Wrap()
				first, end, measure := s.mermaidWindow(c, row, b, prev, len(nodes))
				row.Children(func() {
					for i := first; i < end; i++ {
						n := nodes[i]
						el := mermaidNodeBox(c, labels[n], f14, nodePeers[n], pal, now)
						if measure != nil {
							measure[i] = el
						}
					}
				})
			}
		}
	})
}

func mermaidNodeBox(c *ui.Context, label string, fontSize float32, peers []CollabPeerOverlay, pal theme.Palette, now time.Time) ui.Element {
	el := ui.Box(c).Padding(theme.Space6, theme.Space12).Radius(theme.RadiusSM).Background(pal.Selected).Border(1, ui.Transparent)
	if len(peers) > 0 {
		el.DrawOver(func(p *ui.Painter, r ui.Rect) {
			paintCollabCardFrame(p, r, theme.RadiusSM, peers, pal, now, true)
			paintCollabBadgeRow(p, r.X, r.Y-19, ui.Rect{}, peers, nil, pal, now, false)
		})
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(fontSize).FontWeight(theme.WeightControl).TextColor(pal.Text)
	})
	return el
}

// syntaxColorKey is the resolved highlight color set; it doubles as a cache key.
type syntaxColorKey struct {
	syn      theme.SyntaxColors
	add, del ui.Color
}

func (k syntaxColorKey) color(kind syntaxTokenKind) ui.Color {
	syn := k.syn
	switch kind {
	case tokKeyword:
		return syn.Keyword
	case tokString:
		return syn.String
	case tokComment:
		return syn.Comment
	case tokNumber:
		return syn.Number
	case tokType:
		return syn.Type
	case tokFunc:
		return syn.Func
	case tokInserted:
		return k.add
	case tokDeleted:
		return k.del
	default:
		return syn.Default
	}
}

// syntaxPalette returns the current palette, falling back to the stock palette
// when the requested darkness differs from the active surface.
func syntaxPalette(dark bool) theme.Palette {
	pal := theme.Ocean()
	if dark != pal.Dark {
		if dark {
			pal = theme.OceanDark
		} else {
			pal = theme.OceanLight
		}
	}
	return pal
}

func syntaxTokenColor(kind syntaxTokenKind, dark bool) ui.Color {
	pal := syntaxPalette(dark)
	syn := pal.Syntax()
	switch kind {
	case tokKeyword:
		return syn.Keyword
	case tokString:
		return syn.String
	case tokComment:
		return syn.Comment
	case tokNumber:
		return syn.Number
	case tokType:
		return syn.Type
	case tokFunc:
		return syn.Func
	case tokInserted:
		return pal.DiffAddFG
	case tokDeleted:
		return pal.DiffDelFG
	default:
		return syn.Default
	}
}

func codeSyntaxRanges(src, lang string) []ui.TextRange {
	toks := tokenizeCode(src, lang)
	if len(toks) == 0 {
		return nil
	}
	dark := theme.Ocean().Dark
	out := make([]ui.TextRange, len(toks))
	for i, tk := range toks {
		out[i] = ui.TextRange{Start: tk.Start, End: tk.End, Color: syntaxTokenColor(tk.Kind, dark)}
	}
	return out
}

func codeSyntaxSpans(src, lang string) []ui.Span {
	if src == "" {
		return nil
	}
	toks := tokenizeCode(src, lang)
	if len(toks) == 0 {
		return []ui.Span{{Text: src}}
	}
	dark := theme.Ocean().Dark
	r := []rune(src)
	var spans []ui.Span
	cursor := 0
	for _, tk := range toks {
		if tk.Start > cursor {
			spans = append(spans, ui.Span{Text: string(r[cursor:tk.Start])})
		}
		spans = append(spans, ui.Span{Text: string(r[tk.Start:tk.End]), Color: syntaxTokenColor(tk.Kind, dark)})
		cursor = tk.End
	}
	if cursor < len(r) {
		spans = append(spans, ui.Span{Text: string(r[cursor:])})
	}
	return spans
}

// --- Table Block ---

const (
	tableCellFontSize   float32 = 14
	tableCellLineHeight float32 = 21
	tableMinRowHeight   float32 = 34.8
	tableMinColWidth    float32 = 80
	tableMaxColWidth    float32 = 381.5
)

// All cells drawn for one table see the same selection and theme. In
// particular, computing a selection length must never serialize the entire
// table once per visible cell.
type tableDecorationLayoutKey struct{}

type tableCellFrame struct {
	pal                         *theme.Palette
	colors                      theme.TableColors
	editorFont                  string
	fontSize, lineH, padY, padX float32
	selLo, selHi                int
	selected                    bool
	oneBand                     [1]bui.RichBand
	bandLayouts                 bui.PlainBandLayouts
}

func (s *Session) renderTableBlock(c *ui.Context, idx int, b *model.Block, isFocused, isHovered, readOnly bool) {
	pal := theme.Ocean()
	id := b.ID
	if b.Table == nil || len(b.Table.Rows) == 0 || len(b.Table.Rows[0]) == 0 {
		return
	}
	tbl := b.Table
	cols := len(tbl.Rows[0])
	tblCols := pal.Table()
	borderCol := tblCols.Border
	fontSize, lineH, tMinRowH, tMinColW, _, padY, padX := s.tableMetrics()
	frame := tableCellFrame{pal: &pal, colors: tblCols, editorFont: resolvedEditorFont(), fontSize: fontSize, lineH: lineH, padY: padY, padX: padX}
	wrap := ui.Column(c.Key("table-wrap")).FillWidth().Gap(s.scale(4))
	showChrome := !readOnly && ((isHovered && !s.handlesSuppressedByPointer()) || isFocused || s.tableMenuBlock == id || s.isTableExtendingBlock(id) || s.tableResizeBlock == id || s.tableDragBlock == id)
	wrap.Children(func() {
		gridRow := ui.Row(c.Key("table-grid-row")).FillWidth().AlignItems(ui.Stretch)
		gridRow.Children(func() {
			indentPx := float32(min(max(b.Indent, 0), 12)) * s.indentStep()
			availGrid := max(s.standardWidth()-indentPx, s.scale(240))
			if s.viewportWidth > 0 {
				availGrid = min(availGrid, max(s.viewportWidth-s.leftContentGutter()-s.rightContentInset()-indentPx, 0))
			}
			colWidths, needHScroll := s.resolveTableColWidths(id, tbl, availGrid)
			var totalHScrollW float32
			for _, cw := range colWidths {
				totalHScrollW += cw
			}
			totalHScrollW += float32(cols+1) * bui.TableGridRuleWidth

			buildGrid := func() {
				grid := bui.TableGrid(c.Key("table-grid"), borderCol)
				if needHScroll {
					grid.Width(max(totalHScrollW, float32(cols)*tMinColW)).Shrink(0)
				} else {
					grid.FillWidth()
				}
				grid.DrawOver(func(p *ui.Painter, gr ui.Rect) {
					docY := gr.Y - s.scrollRect.Y + s.bodyScroll.Y
					prev, ok := s.tableGridGeoms[id]
					if !ok || math.Abs(float64(prev.docY-docY)) > 0.5 || math.Abs(float64(prev.h-gr.H)) > 0.5 || !prev.hasScreenY || math.Abs(float64(prev.screenY-gr.Y)) > 0.5 {
						if s.tableGridGeoms == nil {
							s.tableGridGeoms = make(map[model.BlockID]tableGridGeom)
						}
						wasZero := !ok || prev.h <= 0
						prev.docY = docY
						prev.screenY = gr.Y
						prev.hasScreenY = true
						prev.h = gr.H
						s.tableGridGeoms[id] = prev
						if wasZero && showChrome {
							c.Invalidate()
						}
					}
					s.paintTableSelectionFrames(p, gr, id, tbl, colWidths, pal, tblCols)
				})
				geom, hasGeom := s.tableGridGeoms[id]
				var cellOffsets [][]int
				if hasGeom && geom.cellOffsetsRev == s.docRev && len(geom.cellOffsets) == len(tbl.Rows) {
					cellOffsets = geom.cellOffsets
				} else {
					var textRunes int
					cellOffsets, textRunes = buildTableCellOffsets(tbl)
					if s.tableGridGeoms == nil {
						s.tableGridGeoms = make(map[model.BlockID]tableGridGeom)
					}
					g := s.tableGridGeoms[id]
					g.cellOffsetsRev = s.docRev
					g.cellOffsets = cellOffsets
					g.textRunes = textRunes
					s.tableGridGeoms[id] = g
					geom = g
				}
				frame.selLo, frame.selHi, _, frame.selected = s.blockSelectionSpanRange(idx)
				firstCol, endCol := 0, cols
				var colX []float32
				var measured []tableCellWidth
				if needHScroll && availGrid > 0 && (!bui.IsProbeEnabled() || forceVirtInTests) {
					colX, firstCol, endCol = tableColumnWindow(colWidths, s.tableHScroll(id).X, availGrid)
					if m := s.tableColCache[id].measured; len(m) == cols*len(tbl.Rows) {
						measured = m
					}
				}
				if colX != nil || geom.colX != nil {
					geom.colX = colX
					s.tableGridGeoms[id] = geom
				}
				grid.Children(func() {
					numRows := len(tbl.Rows)
					virtualize := (!s.embedded || s.readOnly) && numRows > 40 && (!bui.IsProbeEnabled() || forceVirtInTests)

					rowHeightAt := func(r int) float32 {
						if r < len(geom.rowH) && geom.rowH[r] > 0 {
							return geom.rowH[r]
						}
						return tMinRowH
					}

					var mountRow []bool
					if virtualize {
						mountRow = make([]bool, numRows)
						var relTop, relBot float32
						if s.embedded {
							_, winH := c.Size()
							if winH <= 0 {
								winH = s.viewportHeight
							}
							if winH <= 0 {
								winH = 900
							}
							if geom.hasScreenY {
								relTop = -geom.screenY
								relBot = winH - geom.screenY
							} else {
								relTop = 0
								relBot = winH
							}
						} else {
							viewH := s.scrollRect.H
							if viewH <= 0 {
								viewH = s.viewportHeight
							}
							if viewH <= 0 {
								viewH = 900
							}
							if _, h := c.Size(); h > 0 {
								viewH = min(viewH, h)
							}
							tableDocY := geom.docY
							if !hasGeom || geom.h <= 0 {
								if dr, ok := s.blockDocRects[id]; ok && dr.H > 0 {
									tableDocY = dr.Y
								} else if s.virtIndexActive() {
									tableDocY = s.virtIndex.flowTop + s.virtIndex.offsetY(idx) - s.virtDebtAt(idx)
								} else if s.bodyScroll.Y == 0 && !s.notePreview {
									tableDocY = s.canvasTopPad()
								}
							}
							relTop = s.bodyScroll.Y - tableDocY
							relBot = s.bodyScroll.Y + viewH - tableDocY
						}
						visStart := numRows
						visEnd := -1
						var y float32
						for r := 0; r < numRows; r++ {
							rh := rowHeightAt(r)
							if y+rh >= relTop && visStart == numRows {
								visStart = r
							}
							if y <= relBot {
								visEnd = r
							}
							y += rh + bui.TableGridRuleWidth
						}
						if visStart >= numRows {
							visStart = numRows - 1
						}
						if visEnd < 0 {
							visEnd = 0
						}
						// At the document top we know the leading edge. Once scrolling
						// starts, keep the full margin on both sides.
						tableRowOverscan := 8
						if !s.embedded && s.bodyScroll.Y == 0 {
							tableRowOverscan = 1
						}
						visStart = max(0, visStart-tableRowOverscan)
						visEnd = min(numRows-1, visEnd+tableRowOverscan)

						mountRow[0] = true
						for r := visStart; r <= visEnd; r++ {
							mountRow[r] = true
						}
						if s.tableActiveBlock == id && s.tableActiveRow >= 0 && s.tableActiveRow < numRows {
							mountRow[s.tableActiveRow] = true
						}
						if s.jump.block == id && s.jump.row >= 0 && s.jump.row < numRows {
							mountRow[s.jump.row] = true
						}
						if frame.selected && len(cellOffsets) == numRows {
							mountRow[tableRowForOffset(cellOffsets, frame.selLo)] = true
							mountRow[tableRowForOffset(cellOffsets, frame.selHi)] = true
						}
					}

					renderRow := func(rIdx int) {
						row := tbl.Rows[rIdx]
						rowEl := bui.TableGridRow(c.Key(tableRowUIKey{row: rIdx})).MinHeight(tMinRowH)
						if numRows > 40 {
							rowIdx := rIdx
							rowEl.DrawOver(func(_ *ui.Painter, rr ui.Rect) {
								if rr.H <= 0 {
									return
								}
								if s.tableGridGeoms == nil {
									s.tableGridGeoms = make(map[model.BlockID]tableGridGeom)
								}
								g := s.tableGridGeoms[id]
								if len(g.rowH) < numRows {
									grown := make([]float32, numRows)
									copy(grown, g.rowH)
									g.rowH = grown
								}
								if math.Abs(float64(g.rowH[rowIdx]-rr.H)) > 0.5 {
									g.rowH[rowIdx] = rr.H
									s.tableGridGeoms[id] = g
								}
							})
						}
						rowEl.Children(func() {
							skipStart := -1
							for cIdx, colW := range colWidths {
								// Keep the first cell as a row anchor. A wrapping cell
								// can determine the row height even when it's offscreen.
								if cIdx != 0 && (cIdx < firstCol || cIdx >= endCol) &&
									!(s.tableActiveBlock == id && s.tableActiveRow == rIdx && s.tableActiveCol == cIdx) &&
									!(s.jump.block == id && s.jump.row == rIdx && s.jump.col == cIdx) {
									skip := cIdx >= len(row) || len(row[cIdx].Spans) == 0
									if !skip && measured != nil {
										m := measured[rIdx*cols+cIdx]
										skip = m.singleLine && colW+0.5 >= m.width
									}
									if skip {
										if skipStart < 0 {
											skipStart = cIdx
										}
										continue
									}
								}
								if skipStart >= 0 {
									tableColumnSpacer(c, rIdx, skipStart, cIdx, colX)
									skipStart = -1
								}
								if cIdx < len(row) {
									cellBase := 0
									if rIdx < len(cellOffsets) && cIdx < len(cellOffsets[rIdx]) {
										cellBase = cellOffsets[rIdx][cIdx]
									}
									s.renderTableCell(c, idx, id, tbl, rIdx, cIdx, cellBase, colW, &frame, needHScroll, readOnly, gridRow, grid)
								} else {
									tableGridCell(c, rIdx, cIdx, colW, needHScroll).Background(pal.Paper)
								}
							}
							if skipStart >= 0 {
								tableColumnSpacer(c, rIdx, skipStart, cols, colX)
							}
						})
					}

					if !virtualize {
						for rIdx := range tbl.Rows {
							renderRow(rIdx)
						}
						return
					}
					for rIdx := 0; rIdx < numRows; {
						if mountRow[rIdx] {
							renderRow(rIdx)
							rIdx++
							continue
						}
						skipStart := rIdx
						var skippedH float32
						skippedCount := 0
						for rIdx < numRows && !mountRow[rIdx] {
							skippedH += rowHeightAt(rIdx)
							skippedCount++
							rIdx++
						}
						if skippedCount > 1 {
							skippedH += float32(skippedCount-1) * bui.TableGridRuleWidth
						}
						if skippedH > 0 {
							ui.Box(c.Key(tableRowSkipUIKey{start: skipStart})).FillWidth().Height(skippedH).Background(pal.Paper)
						}
					}
				})
			}
			if needHScroll {
				hs := bui.ScrollHorizontal(c.Key("table-hscroll"), s.tableHScroll(id)).Grow(1).Shrink(1).MinWidth(0).HandleInput(s.scrollOverStrip)
				hs.Children(func() {
					buildGrid()
				})
			} else {
				buildGrid()
			}

			if showChrome {
				s.renderTableBorderChrome(c, idx, id, tbl, colWidths, availGrid, needHScroll, isFocused)
			}

			// Right add column bar sits in the right gutter so table width aligns 1:1 with other blocks.
			if showChrome {
				colSlot := ui.Box(c.Key("table-add-col-slot")).Absolute()
				bui.DisableContextMenu(colSlot)
				slotInset := float32(0)
				if s.minimal {
					slotInset = s.scale(2)
					colSlot.Top(slotInset).Bottom(slotInset).Right(s.scale(2)).Width(s.scale(20))
				} else {
					colSlot.Top(0).Bottom(0).Right(-s.scale(26)).Width(s.scale(22))
				}
				colSlot.Children(func() {
					iconSz := s.scale(theme.IconAction)
					iconTop, stickyOK := s.tableAddColIconTop(id, slotInset, iconSz)
					isColDrag := s.isTableExtendingAxis(id, tableExtendCol)
					colCursor := ui.CursorPointer
					if isColDrag {
						colCursor = ui.CursorResizeColumn
					}
					addCol := ui.ButtonBase(c.Key("table-add-col")).Fill().
						Radius(theme.RadiusXS).Cursor(colCursor).
						Label(theme.Tr("添加列", "Add column"))
					if !stickyOK {
						addCol.Center()
					}
					addColActive := addCol.Hovered() || addCol.Pressed() || isColDrag
					addColBG := pal.CodeBlockBG
					if addColActive {
						addColBG = pal.Hover
					}
					bui.AnimateSurfaceColors(addCol, addColBG, ui.Transparent, false)
					bui.TactileCard(addCol, addCol.Hovered(), addCol.Pressed() && !isColDrag, false, isColDrag)
					addCol.Children(func() {
						iconBox := ui.Box(c.Key("table-add-col-icon")).Center().IgnoreInput(true)
						if stickyOK {
							iconBox.Absolute().Left(0).Right(0).Top(iconTop).Height(iconSz)
						}
						iconBox.Children(func() {
							icons.DrawAnimated(c, icons.Plus, iconSz, pal.HoverIconColors(addColActive), addColActive)
						})
					})
					bui.Probe(addCol, "table-add-col")
					s.handleTableExtendGesture(c, addCol, idx, id, tableExtendCol, colWidths)
				})
			}
		})

		// Bottom add row bar (reserve 20px height + 4px gap = 24px EXTEND_ROOM so blocks below never jump)
		rowSlot := ui.Box(c.Key("table-add-row-slot")).FillWidth().Height(s.scale(20))
		bui.DisableContextMenu(rowSlot)
		if showChrome {
			rowSlot.Children(func() {
				isRowDrag := s.isTableExtendingAxis(id, tableExtendRow)
				rowCursor := ui.CursorPointer
				if isRowDrag {
					rowCursor = ui.CursorResizeRow
				}
				addRow := ui.ButtonBase(c.Key("table-add-row")).Fill().Center().
					Radius(theme.RadiusXS).Cursor(rowCursor).
					Label(theme.Tr("添加行", "Add row"))
				addRowActive := addRow.Hovered() || addRow.Pressed() || isRowDrag
				addRowBG := pal.CodeBlockBG
				if addRowActive {
					addRowBG = pal.Hover
				}
				bui.AnimateSurfaceColors(addRow, addRowBG, ui.Transparent, false)
				bui.TactileCard(addRow, addRow.Hovered(), addRow.Pressed() && !isRowDrag, false, isRowDrag)
				addRow.Children(func() {
					icons.DrawAnimated(c, icons.Plus, s.scale(theme.IconAction), pal.HoverIconColors(addRowActive), addRowActive)
				})
				bui.Probe(addRow, "table-add-row")
				s.handleTableExtendGesture(c, addRow, idx, id, tableExtendRow, nil)
			})
		}
	})
}

func (s *Session) renderTableCell(c *ui.Context, blockIdx int, blockID model.BlockID, tbl *model.TableData, rIdx, cIdx, cellBase int, colW float32, frame *tableCellFrame, needHScroll, readOnly bool, gridRowElem, gridElem ui.Element) {
	pal := frame.pal
	tFontSz, tLineH := frame.fontSize, frame.lineH
	cell := &tbl.Rows[rIdx][cIdx]
	inOriginDrag := s.isMouseDragging() && s.mouseOriginBlock == blockIdx
	isCellFocused := !readOnly && s.focusedBlock == blockIdx &&
		s.tableActiveBlock == blockID && s.tableActiveRow == rIdx && s.tableActiveCol == cIdx &&
		!s.needsDetachedSelectionFocus() && (!s.hasMultiBlockSelection() || inOriginDrag)

	txt := cell.PlainText()
	cellLen := utf8.RuneCountInString(txt)
	selLo, selHi, hasBlockSel := frame.selLo, frame.selHi, frame.selected
	cellSelected := hasBlockSel && (s.hasMultiBlockSelection() || !(selLo >= cellBase && selHi <= cellBase+cellLen)) &&
		((cellLen == 0 && selLo <= cellBase && selHi >= cellBase) || (selHi > cellBase && selLo < cellBase+cellLen))

	jumpTarget := s.jump.block == blockID && s.jump.row == rIdx && s.jump.col == cIdx
	box := tableGridCell(c, rIdx, cIdx, colW, needHScroll).Padding(frame.padY, frame.padX)
	s.recordTableCellLayoutBounds(blockID, rIdx, cIdx, box, gridRowElem, gridElem, needHScroll)
	box.DrawOver(func(p *ui.Painter, r ui.Rect) {
		s.recordTableCellWinRect(blockID, rIdx, cIdx, r, needHScroll)
		if jumpTarget {
			p.Stroke(r, pal.Editor().JumpRing.Alpha(s.jumpAlpha), theme.RadiusXS, theme.JumpHighlightBorderW)
			bui.RecordBounds("search-target-cell", r)
		}
	})
	box.Cursor(ui.CursorText)
	bg := s.resolveTableCellFill(blockID, tbl, rIdx, cIdx, *pal, frame.colors, isCellFocused, cellSelected)
	if jumpTarget {
		bg = pal.EditorSelectionBG().Alpha(s.jumpAlpha).Over(bg)
	}
	box.Background(bg)
	weight := tableCellTextWeight(tbl, rIdx, cIdx)
	textCol := pal.Text
	if tbl.IsHeaderCell(rIdx, cIdx) {
		textCol = pal.TextSecondary
	}
	lhFactor := tableCellLineHeight / tableCellFontSize
	edFont := frame.editorFont
	cellAlign := tableCellTextAlign(tbl, rIdx, cIdx)

	box.Children(func() {
		if jumpTarget {
			s.revealJump(c, 0)
		}
		cellBlock := model.Block{ID: blockID, Kind: model.BlockParagraph, Spans: cell.Spans}
		if isCellFocused {
			draft := txt
			cellKey := tableCellKey{BlockID: blockID, Row: rIdx, Col: cIdx}
			st := s.tableInputState(cellKey)
			syncSel := s.selSyncPending && s.selAnchor.Block == blockIdx && s.selHead.Block == blockIdx
			var relA, relB int
			if syncSel {
				relA = clampInt(s.selAnchor.Offset-cellBase, 0, cellLen)
				relB = clampInt(s.selHead.Offset-cellBase, 0, cellLen)
				s.selSyncPending = false
			}
			carryX, carry := s.takeCarryColumn(syncSel)
			useFrameSelection := s.canvasOwnsSelection() || s.hasMultiBlockSelection() || s.hasMultiCellTableSelection()
			var cellBands []bui.RichBand
			var cellSelRange [2]int
			if useFrameSelection && hasBlockSel && selHi > cellBase && selLo < cellBase+cellLen {
				relLo := max(selLo-cellBase, 0)
				relHi := min(selHi-cellBase, cellLen)
				if relHi > relLo {
					cellSelRange = [2]int{relLo, relHi}
					cellBands = []bui.RichBand{{
						Start:        relLo,
						End:          relHi,
						Fill:         pal.EditorSelectionBG(),
						Radius:       theme.EditorSelectionRadius,
						PadX:         theme.EditorSelectionPadX,
						FullLineBand: true,
						TintOver:     true,
					}}
				}
			}
			cellBands = s.appendTableCellFindBands(cellBands, blockIdx, cellBase, cellLen, pal)
			if jumpTarget && s.jump.endRune > s.jump.startRune && s.jump.startRune >= 0 && cellLen > 0 {
				jLo := clampInt(s.jump.startRune, 0, cellLen)
				jHi := clampInt(s.jump.endRune, 0, cellLen)
				if jHi > jLo {
					cellBands = append(cellBands, bui.RichBand{
						Start:    jLo,
						End:      jHi,
						Fill:     pal.Editor().JumpRing.Alpha(s.jumpAlpha * 0.45),
						Radius:   theme.RadiusXS,
						PadX:     1.5,
						TintOver: true,
					})
				}
			}
			svcCell := c.Services()
			cellSpans, decor := s.inputDisplaySpans(box, &cellBlock, tFontSz, weight, pal)
			cellLinks := decor.links[:len(decor.links):len(decor.links)]
			if c.WindowActive() && c.Modifiers() == ui.Cmd && s.previewMedia == nil && !s.IsScrollingForHover(c.Now()) && !st.Composing() {
				if ptrWin, hasPtr := s.windowPointerStatus(); hasPtr {
					if s.doc != nil && blockIdx >= 0 && blockIdx < len(s.doc.Blocks) {
						if _, cPlain, lay, origin, ok := s.tableCellTextLayout(&s.doc.Blocks[blockIdx], rIdx, cIdx); ok {
							if pr, hit := s.hoveredInlinePathRange(cellBlock.Spans, cPlain, lay, origin, ptrWin, true); hit {
								cellLinks = append(cellLinks, pr)
							}
						}
					}
				}
			}
			in := bui.RichInput(c, st, bui.RichInputOptions{
				Key:               "cell-in",
				Text:              draft,
				Spans:             cellSpans,
				Font:              edFont,
				FontSize:          tFontSz,
				FontWeight:        weight,
				LineHeight:        lhFactor,
				MinHeight:         tLineH,
				TextColor:         textCol,
				TextAlign:         cellAlign,
				SelectionBG:       pal.EditorSelectionBG(),
				SelectionFG:       textCol,
				CaretColor:        pal.Accent,
				LinkColor:         pal.Link,
				HideCaret:         s.caretHidden,
				SuppressSelection: useFrameSelection,
				SuppressNavKeys:   s.hasMenuPopupOpen(),
				SuppressKey: func(key ui.Key, mods ui.Modifiers) bool {
					return s.outlinePanelCapturesNav(c) && isOutlineNavKey(key, mods)
				},
				SyncSelection: syncSel,
				FocusPending:  s.focusPending,
				GestureClicks: s.rawPressClicks,
				Anchor:        relA,
				Caret:         relB,
				Bands:         cellBands,
				Links:         cellLinks,
				CodeRanges:    decor.code,
				CodeBG:        pal.InlineCodeBG,
				CodeHoverBG:   pal.InlineCodeHoverBG,
				CodeEditBG:    pal.InlineCodeEditBG,
				SelRange:      cellSelRange,
				OpaqueRanges:  decor.opaque,
				HasChipBG:     decor.hasChipBG,
				CarryColumnX:  carryX,
				CarryColumn:   carry,
				OnEdge: func(e bui.RichEdge) bool {
					return s.navigateFromTableCell(blockIdx, rIdx, cIdx, e)
				},
				OnChange: func(newText string, anchor, caret int) {
					s.caretHidden = false
					s.applyTableCellTextEdit(blockIdx, rIdx, cIdx, newText, anchor, caret, st.CodeEdge())
				},
				OnText: func(text string, anchor, caret int) bool {
					s.caretHidden = false
					return s.handleTableCellTextInput(blockIdx, rIdx, cIdx, text, anchor, caret)
				},
				OnSelect: func(anchor, caret int) {
					s.caretHidden = false
					curBase := s.cellStartOffset(tbl, tableCellKey{BlockID: blockID, Row: rIdx, Col: cIdx})
					prevOff := -1
					if s.selAnchor.Block == blockIdx && s.selHead.Block == blockIdx && s.selAnchor.Offset == s.selHead.Offset {
						prevOff = s.selHead.Offset - curBase
					}
					s.clearAutoConvertState()
					// 跨格拖选期间由 updateFocusedRichTableCellDrag 接管选区，这里再回写单格选区会与之逐帧互相覆盖导致闪烁。
					crossCellDrag := s.isMouseDragging() && s.mouseOriginBlock == blockIdx && s.hasMultiCellTableSelection()
					if !s.hasMultiBlockSelection() && !crossCellDrag {
						s.selAnchor = Position{Block: blockIdx, Offset: curBase + anchor}
						s.selHead = Position{Block: blockIdx, Offset: curBase + caret}
						if prevOff >= 0 {
							s.recordRightStyleBias(blockID, true, tableCellKey{BlockID: blockID, Row: rIdx, Col: cIdx}, cell.Spans, prevOff, anchor, caret)
						}
					}
				},
				OnCopy: func(svc ui.Services) bool {
					return s.CopySelection(svc)
				},
				OnCut: func(svc ui.Services) bool {
					if s.hasNonEmptySelection() {
						return s.CutSelection(svc)
					}
					return false
				},
				OnPaste: func(svc ui.Services, pasted string) bool {
					return s.PasteFromClipboard(svc, pasted, true)
				},
				OnPastePlain: func(svc ui.Services, pasted string) bool {
					return s.PastePlainFromClipboard(svc, pasted, true)
				},
				OnOpenLink: func(url string) {
					s.openBlockLink(svcCell, url)
				},
				OnResolveCmdLink: func(pt ui.Point, lay *ui.TextLayout, text string) string {
					if s.doc == nil || blockIdx < 0 || blockIdx >= len(s.doc.Blocks) || s.doc.Blocks[blockIdx].ID != blockID {
						return ""
					}
					tblNow := s.doc.Blocks[blockIdx].Table
					if tblNow == nil || rIdx < 0 || rIdx >= len(tblNow.Rows) || cIdx < 0 || cIdx >= len(tblNow.Rows[rIdx]) {
						return ""
					}
					return s.resolveCmdClickPathAtPoint(tblNow.Rows[rIdx][cIdx].Spans, text, lay, pt)
				},
				OnContextMenu: func(m *ui.Menu) {
					s.appendInlinePathContextMenu(m, svcCell, fmt.Sprintf("cell:%d:%d:%d", blockID, rIdx, cIdx))
				},
				OnKey: func(key ui.Key, mods ui.Modifiers, curCellText string, cAnchor, cCaret int) bool {
					s.caretHidden = false
					if s.hasMenuPopupOpen() || (s.outlinePanelCapturesNav(c) && isOutlineNavKey(key, mods)) {
						return false
					}
					if s.navigateDocEdge(key, mods) {
						return true
					}
					if mods == ui.Cmd && key == ui.KeyA {
						cLo, cHi := min(cAnchor, cCaret), max(cAnchor, cCaret)
						rlen := len([]rune(curCellText))
						if rlen == 0 || (cLo == 0 && cHi >= rlen) {
							tblLen := s.blockSelectionLen(blockIdx)
							if tblLen > 0 {
								s.tableActiveBlock = 0
								s.SelectRange(blockIdx, 0, blockIdx, tblLen)
								return true
							}
							if s.hasMultipleVisibleBlocks() {
								s.SelectAllBlocks()
								return true
							}
						}
					}
					if key == ui.KeyBackspace && mods == 0 && cAnchor == cCaret {
						if s.tryUndoCellAutoConvertBackspace(blockIdx, rIdx, cIdx, curCellText, cCaret) {
							return true
						}
					}
					if (mods == 0 || mods == ui.Shift) && key == ui.KeyTab {
						if mods == ui.Shift {
							s.stepTableCell(blockID, tbl, rIdx, cIdx, -1)
						} else {
							s.stepTableCell(blockID, tbl, rIdx, cIdx, 1)
						}
						return true
					}
					if key == ui.KeyEnter && mods == ui.Shift {
						if s.handleShiftEnterOnTableCell(blockIdx, rIdx, cIdx, blockID, curCellText, cCaret) {
							return true
						}
					}
					if key == ui.KeyEnter && mods == 0 {
						if cCaret > 0 {
							if res := tryBareURLAutolinkBefore(cell.Spans, []rune(curCellText), cCaret); res.changed {
								s.pushUndo()
								cell.Spans = res.spans
								s.doc.Blocks[blockIdx].Dirty = true
								s.doc.Blocks[blockIdx].CleanSource = ""
								s.markDirty()
							}
						}
						s.stepTableCell(blockID, tbl, rIdx, cIdx, len(tbl.Rows[0]))
						return true
					}
					if s.handleInlineFormatShortcut(mods, key) {
						return true
					}
					if mods == ui.Cmd && key == ui.KeyZ {
						s.Undo()
						return true
					}
					if (mods == ui.Cmd|ui.Shift && key == ui.KeyZ) || (mods == ui.Cmd && key == ui.KeyY) {
						s.Redo()
						return true
					}
					if s.isFindShortcut(mods, key) {
						if s.HasMindMapFullscreen() && s.OpenMindMapFind() {
							s.requestRedraw()
							return true
						}
						s.ToggleFind()
						return true
					}
					return false
				},
			})
			in.Opacity(1)
			if in.Focused() {
				s.frameTabChildFocused = true
			}
			_ = s.updateFocusedRichTableCellDrag(c, s.frameRoot, st, blockIdx, blockID, rIdx, cIdx)
			if s.focusPending {
				in.Focus(ui.FocusOptions{PreventScroll: s.focusPreventScroll})
				s.focusPending = false
				s.focusPreventScroll = false
			}
		} else {
			var t ui.Element
			var cellPathCursor bool
			if txt == "" {
				t = ui.Text(c.Key("cell-txt"), "").PreserveSpaces().FontSize(tFontSz).LineHeight(lhFactor).
					MinHeight(tLineH).FontWeight(weight).TextColor(textCol).FillWidth().Opacity(1)
			} else {
				runs := cachedDisplaySpans(box, &cellBlock, tFontSz, weight, edFont, pal)
				codeRanges := runs.code
				if runs.plain {
					t = ui.Text(c.Key("cell-txt"), txt)
				} else {
					t = ui.RichText(c.Key("cell-txt"), runs.render...)
				}
				t.PreserveSpaces().FontSize(tFontSz).LineHeight(lhFactor).
					MinHeight(tLineH).FontWeight(weight).TextColor(textCol).FillWidth().Opacity(1)
				var cellBands []bui.RichBand
				// One ordinary hit is passed by value. Adding a second
				// band grows past this scratch slot into owned storage.
				plainBand := runs.plain && !jumpTarget
				if plainBand {
					cellBands = frame.oneBand[:0]
				}
				var cellSelRange [2]int
				if hasBlockSel && selHi > cellBase && selLo < cellBase+cellLen {
					relLo := max(selLo-cellBase, 0)
					relHi := min(selHi-cellBase, cellLen)
					if relHi > relLo {
						cellSelRange = [2]int{relLo, relHi}
						band := bui.RichBand{
							Start:        relLo,
							End:          relHi,
							Fill:         pal.EditorSelectionBG(),
							Radius:       theme.EditorSelectionRadius,
							PadX:         theme.EditorSelectionPadX,
							FullLineBand: true,
							TintOver:     true,
						}
						cellBands = append(cellBands, band)
					}
				}
				cellBands = s.appendTableCellFindBands(cellBands, blockIdx, cellBase, cellLen, pal)
				if plainBand && len(cellBands) == 1 {
					font := ui.Font{Family: edFont, Size: tFontSz, Weight: weight, LineHeight: lhFactor}
					if font.Family == "" {
						font.Family = c.Theme().Font
					}
					frame.bandLayouts.DrawPlainBand(t, txt, font, cellAlign, cellBands[0])
					cellBands = nil
				}
				if jumpTarget && s.jump.endRune > s.jump.startRune && s.jump.startRune >= 0 && cellLen > 0 {
					jLo := clampInt(s.jump.startRune, 0, cellLen)
					jHi := clampInt(s.jump.endRune, 0, cellLen)
					if jHi > jLo {
						cellBands = append(cellBands, bui.RichBand{
							Start:    jLo,
							End:      jHi,
							Fill:     pal.Editor().JumpRing.Alpha(s.jumpAlpha * 0.45),
							Radius:   theme.RadiusXS,
							PadX:     1.5,
							TintOver: true,
						})
					}
				}
				var cellPathLinks []bui.RichLinkRange
				cmdActive := c.WindowActive() && c.Modifiers() == ui.Cmd && s.previewMedia == nil
				if len(cellBands) > 0 || len(codeRanges) > 0 {
					spansCopy := runs.pure
					effFont := edFont
					if effFont == "" {
						effFont = c.Theme().Font
					}
					layout := ui.Local(t, tableDecorationLayoutKey{}, func() cachedCellLayout { return cachedCellLayout{} })
					cellPlain := txt
					var ptrWin ui.Point
					var hasPtr bool
					if len(codeRanges) > 0 {
						ptrWin, hasPtr = s.windowPointerStatus()
						if cmdActive && hasPtr && !s.IsScrollingForHover(c.Now()) && s.doc != nil && blockIdx >= 0 && blockIdx < len(s.doc.Blocks) {
							if cr, ok := s.tableCellRect(blockID, rIdx, cIdx); ok && cr.Contains(ptrWin.X, ptrWin.Y) {
								if _, cPlain, lay, origin, ok := s.tableCellTextLayout(&s.doc.Blocks[blockIdx], rIdx, cIdx); ok {
									if pr, hit := s.hoveredInlinePathRange(cellBlock.Spans, cPlain, lay, origin, ptrWin, true); hit {
										cellPathLinks = []bui.RichLinkRange{pr}
										cellPathCursor = true
									}
								}
							}
						}
					}
					bui.DrawRichDecorations(c, t, txt, func(w float32) *ui.TextLayout {
						return layout.shape(cellPlain, spansCopy, effFont, tFontSz, weight, lhFactor, cellAlign, w)
					}, bui.RichDecorOptions{
						FontSize:     tFontSz,
						Spans:        spansCopy,
						Bands:        cellBands,
						Links:        cellPathLinks,
						CodeRanges:   codeRanges,
						CodeBG:       pal.InlineCodeBG,
						CodeHoverBG:  pal.InlineCodeHoverBG,
						CodeEditBG:   pal.InlineCodeEditBG,
						SelRange:     cellSelRange,
						OpaqueRanges: runs.opaque,
						LinkColor:    pal.Link,
						CaretPos:     -1,
						HasChipBG:    runs.hasChipBG,
						PointerWin:   ptrWin,
						HasPointer:   hasPtr,
						CmdActive:    cmdActive,
					})
				}
			}
			if edFont != "" {
				t.Font(edFont)
			}
			if cellPathCursor {
				t.Cursor(ui.CursorPointer)
			} else {
				t.Cursor(ui.CursorText)
			}
			if cellAlign != ui.Start {
				t.TextAlign(cellAlign)
			}
		}
	})
}

func (s *Session) stepTableCell(id model.BlockID, tbl *model.TableData, r, c, delta int) {
	if len(tbl.Rows) == 0 || len(tbl.Rows[0]) == 0 {
		return
	}
	cols := len(tbl.Rows[0])
	total := len(tbl.Rows) * cols
	pos := r*cols + c + delta
	if pos < 0 {
		pos = 0
	}
	if pos >= total {
		s.tableAddRow(id, len(tbl.Rows))
		pos = (len(tbl.Rows) - 1) * cols
	}
	s.tableActiveBlock = id
	s.tableActiveRow = pos / cols
	s.tableActiveCol = pos % cols
	s.focusPending = true
}

func boolToBorder(v bool) float32 {
	if v {
		return 1
	}
	return 0
}

// --- Image Block & Image Toolbar ---

const (
	maxSessionCachedImages = 64
	maxSessionImagePixels  = 128_000_000
	maxConcurrentImageLoad = 6
)

func (s *Session) touchImageOrderLocked(src string) {
	n := len(s.imageOrder)
	if n > 0 && s.imageOrder[n-1] == src {
		return
	}
	out := s.imageOrder[:0]
	for _, k := range s.imageOrder {
		if k != src {
			out = append(out, k)
		}
	}
	s.imageOrder = append(out, src)
}

func (s *Session) storeCachedImageLocked(src string, decoded ui.ImageSource) {
	if s.imageCache == nil {
		s.imageCache = make(map[string]ui.ImageSource)
	}
	if s.imageAspect == nil {
		s.imageAspect = make(map[string]float32)
	}
	if w, h := ui.ImageSize(decoded); w > 0 && h > 0 {
		s.imageAspect[src] = h / w
	}
	s.imageCache[src] = decoded
	s.touchImageOrderLocked(src)
	s.trimImageCacheLocked(src)
}

// trimImageCacheLocked brings the cache back under budget. It also runs every
// frame, so images kept only because they were on screen go once scrolled away.
func (s *Session) trimImageCacheLocked(keep string) {
	pixels := 0
	for _, img := range s.imageCache {
		w, h := ui.ImageSize(img)
		pixels += int(w * h)
	}
	// Evict least-recently-used images that are not in the active render working set.
	// Never evict an image rendered in the current or previous frame, which prevents
	// cache-thrashing flicker loops when visible/overscan images exceed the pixel budget.
	for i := 0; i < len(s.imageOrder) && (len(s.imageCache) > maxSessionCachedImages || pixels > maxSessionImagePixels); {
		evict := s.imageOrder[i]
		if evict == keep || (s.imageFrameGen > 0 && s.imageLastFrame[evict]+1 >= s.imageFrameGen) {
			i++
			continue
		}
		s.imageOrder = append(s.imageOrder[:i], s.imageOrder[i+1:]...)
		if img, ok := s.imageCache[evict]; ok {
			w, h := ui.ImageSize(img)
			pixels -= int(w * h)
			delete(s.imageCache, evict)
		}
		delete(s.imageLastFrame, evict)
	}
}

func (s *Session) mediaBlockWidth(b *model.Block, widthPct float32) float32 {
	if widthPct <= 0 || widthPct > 100 {
		widthPct = 100
	}
	indent := 0
	if b != nil {
		indent = min(max(b.Indent, 0), 12)
	}
	indentPx := float32(indent) * s.indentStep()
	stdW := max(s.standardWidth()-indentPx, s.scale(240))
	availW := min(max(s.editorRect.W-s.leftContentGutter()-s.rightContentInset()-indentPx, 200), stdW)
	if availW <= 0 {
		availW = stdW
	}
	return availW * (widthPct / 100)
}

func (s *Session) imagePlaceholderHeight(b *model.Block, widthPct float32) float32 {
	const defaultH = float32(120)
	if b == nil || b.ImageSrc == "" {
		return defaultH
	}
	s.imageMu.Lock()
	aspect := s.imageAspect[b.ImageSrc]
	s.imageMu.Unlock()
	if aspect <= 0 && s.blockViews.remote != nil {
		aspect = 9.0 / 16
	}
	if aspect <= 0 {
		return defaultH
	}
	imgW := s.mediaBlockWidth(b, widthPct)
	if imgW <= 0 {
		return defaultH
	}
	return clampFloat32(imgW*aspect, s.scale(24), 2400)
}

func (s *Session) videoPlaceholderHeight(b *model.Block, maxHeight float32, vw, vh int) float32 {
	defaultH := theme.VideoPlaceholderHeight
	if maxHeight > 0 && defaultH > maxHeight {
		defaultH = maxHeight
	}
	var aspect float32
	if vw > 0 && vh > 0 {
		aspect = float32(vh) / float32(vw)
	} else if b != nil && b.ImageSrc != "" {
		aspect = s.videoAspect[b.ImageSrc]
	}
	if aspect <= 0 {
		return defaultH
	}
	widthPct := float32(100)
	if b != nil && b.ImageWidth > 0 && b.ImageWidth <= 100 {
		widthPct = b.ImageWidth
	}
	mediaW := s.mediaBlockWidth(b, widthPct)
	if mediaW <= 0 {
		return defaultH
	}
	h := mediaW * aspect
	if maxHeight > 0 && h > maxHeight {
		h = maxHeight
	}
	return clampFloat32(h, 80, 2400)
}

func (s *Session) peekCachedImage(src string) (ui.ImageSource, bool) {
	if src == "" {
		return nil, false
	}
	s.imageMu.Lock()
	cached, ok := s.imageCache[src]
	s.imageMu.Unlock()
	return cached, ok
}

func (s *Session) isImageLoading(src string) bool {
	if src == "" {
		return false
	}
	s.imageMu.Lock()
	loading := s.imageLoading[src]
	s.imageMu.Unlock()
	return loading
}

func (s *Session) canResolveImageSource(src string) bool {
	if strings.TrimSpace(src) == "" {
		return false
	}
	if isDataImageURI(src) || isRemoteImageSource(src) || s.blockViews.remote != nil {
		return true
	}
	return canResolveLocalImageInScope(s.mediaDir(), s.projectRootDir(), src)
}

func (s *Session) retryImageLoad(src string) {
	if src == "" {
		return
	}
	if s.blockViews.remote != nil {
		delete(s.blockViews.entries, remoteImageKey(src))
	}
	s.imageMu.Lock()
	delete(s.imageFailed, src)
	s.imageMu.Unlock()
	s.requestRedraw()
}

func themedImageSource(src ui.ImageSource, dark bool) ui.ImageSource {
	if svg, ok := src.(*ui.SVG); ok && svg != nil {
		return svg.WithDark(dark)
	}
	return src
}

func (s *Session) resolveImageSource(src string) (ui.ImageSource, bool) {
	if strings.TrimSpace(src) == "" {
		return nil, false
	}
	isData := isDataImageURI(src)
	if s.blockViews.remote != nil && (!isData || s.blockViews.decode != nil) {
		return s.remoteImage(src)
	}
	isRemote := !isData && isRemoteImageSource(src)
	dir := s.mediaDir()
	projectRoot := ""
	if !isData && !isRemote {
		projectRoot = s.projectRootDir()
		if !canResolveLocalImageInScope(dir, projectRoot, src) {
			return nil, false
		}
	}
	s.imageMu.Lock()
	if s.imageLastFrame == nil {
		s.imageLastFrame = make(map[string]uint64)
	}
	if s.imageFrameGen > 0 {
		s.imageLastFrame[src] = s.imageFrameGen
	}
	if cached, ok := s.imageCache[src]; ok {
		s.touchImageOrderLocked(src)
		s.imageMu.Unlock()
		return cached, true
	}
	if s.imageFailed[src] {
		s.imageMu.Unlock()
		return nil, false
	}
	// Never hit live remote hosts synchronously on the UI thread or inside offline tests/probes.
	if isRemote && (s.host == nil || testing.Testing() || bui.IsProbeEnabled()) {
		if s.host == nil && !testing.Testing() && !bui.IsProbeEnabled() {
			if raw, ct, ok := peekRemoteImageRaw(src); ok {
				s.imageMu.Unlock()
				if decoded, err := decodeEditorImage(raw, src, ct); err == nil {
					s.imageMu.Lock()
					s.storeCachedImageLocked(src, decoded)
					s.imageMu.Unlock()
					return decoded, true
				}
				return nil, false
			}
		}
		s.imageMu.Unlock()
		return nil, false
	}
	loadImg := func() (ui.ImageSource, error) {
		switch {
		case isData:
			return loadDataURIImage(src)
		case isRemote:
			return loadRemoteImage(src)
		default:
			return loadLocalImageInScope(dir, projectRoot, src)
		}
	}
	if s.host != nil && !testing.Testing() && !bui.IsProbeEnabled() {
		if s.imageLoading == nil {
			s.imageLoading = make(map[string]bool)
		}
		if s.imageLoading[src] || len(s.imageLoading) >= maxConcurrentImageLoad {
			s.imageMu.Unlock()
			return nil, false
		}
		s.imageLoading[src] = true
		epoch := s.imageEpoch
		s.imageMu.Unlock()
		go func() {
			decoded, err := loadImg()
			s.imageMu.Lock()
			if s.imageEpoch != epoch {
				s.imageMu.Unlock()
				return
			}
			delete(s.imageLoading, src)
			if err != nil {
				s.imageFailed[src] = true
			} else {
				s.storeCachedImageLocked(src, decoded)
			}
			s.imageMu.Unlock()
			s.requestRedraw()
		}()
		return nil, false
	}
	s.imageMu.Unlock()

	decoded, err := loadImg()
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if err != nil {
		s.imageFailed[src] = true
		return nil, false
	}
	s.storeCachedImageLocked(src, decoded)
	return decoded, true
}

func (s *Session) renderImageBlock(c *ui.Context, idx int, b *model.Block, isFocused, readOnly bool) {
	pal := theme.Ocean()
	id := b.ID

	align := ui.Start
	switch b.ImageAlign {
	case model.ImageAlignCenter:
		align = ui.Center
	case model.ImageAlignRight:
		align = ui.End
	}
	widthPct := b.ImageWidth
	if widthPct <= 0 || widthPct > 100 {
		widthPct = 100
	}
	dragging := s.imgResizeBlock == id

	_, _, _, imgSelected := s.blockSelectionSpanRange(idx)
	isFocused = isFocused && !s.canvasSelectingElsewhere(idx)
	borderHighlighted := isFocused || dragging || imgSelected
	borderW := s.scale(theme.ImageSelectBorderWidth)
	picBorder := pal.Hairline
	if borderHighlighted {
		picBorder = ui.Transparent
	}
	isVideo := IsSupportedVideoPath(b.ImageSrc)
	if s.previewMedia != nil {
		isVideo = IsPreviewVideo(b.ImageSrc) || strings.Contains(strings.ToLower(b.CleanSource), "<video ")
	}
	var imgSrc ui.ImageSource
	var animation *ui.VideoPlayer
	hasImage := false
	imgLoading := false
	isRemoteImg := false
	if !isVideo {
		if s.previewMedia != nil {
			asset := s.previewMedia(b.ImageSrc, false, true)
			imgSrc, animation = asset.Image, asset.Animation
			hasImage = imgSrc != nil || animation != nil
			imgLoading = asset.Loading
		} else {
			imgSrc, hasImage = s.resolveImageSource(b.ImageSrc)
			if !hasImage {
				imgLoading = s.isImageLoading(b.ImageSrc)
				isRemoteImg = isRemoteImageSource(b.ImageSrc)
				if s.blockViews.remote != nil && (!isDataImageURI(b.ImageSrc) || s.blockViews.decode != nil) {
					// A guest can only retry a host asset, never replace it from disk.
					isRemoteImg = true
					imgLoading = s.remoteImagePending(b.ImageSrc)
				}
			}
		}
	}
	previewExpandable := s.previewMedia != nil && !isVideo && hasImage && s.onPreviewMediaOpen != nil
	docExpandable := s.previewMedia == nil && !isVideo && hasImage
	picCursor := ui.CursorDefault
	if previewExpandable || (docExpandable && readOnly) {
		picCursor = ui.CursorZoomIn
	} else if !readOnly && (isVideo || (!hasImage && !imgLoading)) {
		picCursor = ui.CursorPointer
	}

	outer := ui.Column(c.Key("img-outer")).FillWidth().AlignItems(align)
	bui.DisableContextMenu(outer)
	outer.Children(func() {
		frameWrap := ui.Box(c.Key(fmt.Sprintf("img-wrap-%d", id)))
		frameWrap.Children(func() {
			picRadius := theme.RadiusSM
			if theme.GlassShellEnabled() && isVideo {
				picRadius = theme.RadiusMD
			}
			if (s.embedded || s.notePreview) && readOnly && !isVideo && hasImage && !borderHighlighted {
				picBorder = ui.Transparent
				picRadius = 0
			}
			picBox := ui.Box(c.Key(fmt.Sprintf("img-frame-%d", id))).FillWidth().Radius(picRadius).Clip().
				Cursor(picCursor).Border(1, picBorder)
			picHovered := false
			previewBadgeClicked := false
			docBadgeClicked := false
			if previewExpandable || (docExpandable && readOnly) {
				picHovered = picBox.Hovered()
			} else if !readOnly {
				picHovered = picBox.Hovered()
				if picBox.Clicked() {
					mods := picBox.ClickModifiers()
					s.pressJustBegan = false
					s.firstLineDeleteArmed = false
					s.closeTransientOverlays()
					if mods&ui.Shift != 0 {
						s.selAnchor = s.clampPos(s.selAnchor)
						s.selHead = Position{Block: idx, Offset: s.blockSelectionLen(idx)}
					} else {
						s.selAnchor = Position{Block: idx, Offset: 0}
						s.selHead = s.selAnchor
					}
					s.focusedBlock = idx
					isFocused = true
					_, _, _, imgSelected = s.blockSelectionSpanRange(idx)
					borderHighlighted = true
					picBorder = ui.Transparent
					picBox.Border(1, picBorder)
					if s.needsDetachedSelectionFocus() {
						s.multiSelFocusPending = true
						s.focusPending = false
						s.selSyncPending = false
					}
					s.scheduleRebuild(c)
					if !isVideo && !hasImage && !imgLoading && mods&(ui.Shift|ui.Alt|ui.Cmd) == 0 {
						if isRemoteImg {
							s.retryImageLoad(b.ImageSrc)
						} else {
							s.RequestPickImages(id, true)
						}
					}
				}
			}
			s.recordImageLayoutBounds(id, picBox)
			picBox.DrawOver(func(p *ui.Painter, r ui.Rect) {
				bui.RecordBounds(fmt.Sprintf("image-%d", id), r)
				if s.recordImageWinRect(id, r) && isFocused {
					c.Invalidate()
				}
				if borderHighlighted && r.W > borderW && r.H > borderW {
					p.Stroke(r, pal.Accent, picRadius, borderW)
				}
				s.paintCollabObject(p, r, idx, picRadius, pal)
				if imgSelected && s.hasMultiBlockSelection() {
					p.Fill(r, pal.SelectionBG.Alpha(0.28), theme.RadiusSM)
				}
			})
			if !isVideo && !b.ImageCrop.IsZero() {
				picBox.ClipInsetPercent(b.ImageCrop.Top*100, b.ImageCrop.Right*100, b.ImageCrop.Bottom*100, b.ImageCrop.Left*100, theme.RadiusSM)
			}

			picBox.Children(func() {
				if isVideo {
					s.renderVideoContent(c, id, b)
				} else if animation != nil {
					if animExpanded, _ := s.previewExpandedState(b.ImageSrc); animExpanded {
						aw, ah := animation.Size()
						animH := s.videoPlaceholderHeight(b, 0, aw, ah)
						ui.Column(c).FillWidth().Height(animH).Center().Gap(theme.Space8).Background(pal.CodeBlockBG).Children(func() {
							icons.Duo(c, icons.Image, theme.IconChrome, true)
							ui.Text(c, theme.Tr("正在放大视图中查看", "Viewing in expanded viewer")).
								FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
								TextColor(pal.TextSecondary).SingleLine()
						})
					} else {
						ui.Video(c, animation).FillWidth().Label(b.ImageAlt)
					}
				} else if hasImage {
					ui.Image(c, themedImageSource(imgSrc, pal.Dark)).FillWidth()
				} else {
					phActive := picHovered && !dragging && !imgLoading
					phBG := pal.CodeBlockBG
					if phActive {
						phBG = pal.Hover
					}
					ph := ui.Row(c.Key("img-ph")).FillWidth().Height(s.imagePlaceholderHeight(b, widthPct)).Center().Gap(theme.Space8)
					bui.AnimateSurfaceColors(ph, phBG, ui.Transparent, false)
					ph.Children(func() {
						icCol := pal.HoverIconColors(phActive)
						txtCol := pal.TextSecondary
						if phActive {
							txtCol = pal.Text
						}
						if imgLoading {
							bui.SparkleLoader(c, theme.IconAction, pal.Accent, pal.AccentHover)
						} else {
							icons.DrawAnimated(c, icons.Image, 20, icCol, phActive)
						}
						lbl := b.ImageAlt
						if lbl == "" && s.blockViews.remote == nil {
							lbl = b.ImageSrc
						}
						canRetry := isRemoteImg && !imgLoading && phActive && !readOnly && lbl != ""
						if lbl == "" {
							if imgLoading {
								lbl = theme.Tr("正在加载图片…", "Loading image…")
							} else if !readOnly {
								lbl = theme.Tr("上传图片", "Upload image")
							} else {
								lbl = theme.Tr("图片", "Image")
							}
						}
						if canRetry {
							bui.SemanticTag(c.Key("img-ph-retry"), bui.TagOptions{
								Label:   theme.Tr("点击重试", "Click to retry"),
								Tone:    bui.TagAccent,
								Pill:    true,
								Compact: true,
							})
						}
						ui.Text(c.Key("img-ph-label"), lbl).FontSize(theme.FontBody).TextColor(txtCol).MinWidth(0).Shrink(1)
					})
				}
				if previewExpandable {
					if bui.DrawMediaExpandBadge(c, fmt.Sprintf("img-expand-%d", id), theme.Tr("点击放大", "Click to zoom"), picHovered) {
						previewBadgeClicked = true
					}
				} else if docExpandable {
					if bui.DrawMediaExpandBadge(c, fmt.Sprintf("img-expand-%d", id), theme.Tr("全屏查看", "Fullscreen"), picHovered) {
						docBadgeClicked = true
					}
				}
			})
			if previewExpandable && (previewBadgeClicked || picBox.Clicked()) {
				s.onPreviewMediaOpen(b.ImageSrc, false)
			} else if docExpandable && (docBadgeClicked || picBox.DoubleClicked()) {
				s.OpenMediaLightbox(id)
			}

			// Hover of the frame includes the picture and the grips that stick
			// out past its border, so moving from the picture onto a grip
			// does not hide it. Focus and an in-progress drag keep the
			// grips up; the selection border and image toolbar stay tied
			// to focus.
			gripHover := false
			if !readOnly {
				gripHover = frameWrap.Hovered()
			}
			showResizeHandles := !readOnly && !s.hasMultiBlockSelection() && (isFocused || dragging || gripHover)
			if showResizeHandles {
				scale := float32(1)
				if b.ImageAlign == model.ImageAlignCenter {
					scale = 2
				}
				indentPx := float32(min(max(b.Indent, 0), 12)) * s.indentStep()
				stdW := max(s.standardWidth()-indentPx, s.scale(240))
				availW := min(max(s.editorRect.W-s.leftContentGutter()-s.rightContentInset()-indentPx, 200), stdW)
				if availW <= 0 {
					availW = stdW
				}
				hitW := s.scale(theme.ImageResizeHitWidth)
				strokeW := float32(1)
				if borderHighlighted {
					strokeW = borderW
				}
				edgeOffset := -hitW*0.5 + strokeW*0.5

				anyHeld := false
				for _, side := range []struct {
					probe string
					left  bool
					dir   float32
				}{
					{"img-resize-left", true, -1},
					{"img-resize-right", false, 1},
				} {
					rail := ui.Column(c.Key(fmt.Sprintf("%s-rail-%d", side.probe, id))).Absolute().
						Top(0).Bottom(0).Width(hitW).Center().PassThrough().ClipY().
						Transition(bui.ResizeHandleTransition(-side.dir * s.scale(theme.Space8)))
					if side.left {
						rail.Left(edgeOffset)
					} else {
						rail.Right(edgeOffset)
					}
					var h ui.Element
					rail.Children(func() {
						h = ui.Box(c.Key(fmt.Sprintf("%s-%d", side.probe, id))).
							Width(hitW).HeightPercent(theme.ImageResizeHitHeightPct).Center().Cursor(ui.CursorResizeEW)
						hovered := h.Hovered()
						dx, _, held := h.Dragged()
						pillFill := pal.Accent
						if held {
							pillFill = pal.AccentPressed
						} else if hovered {
							pillFill = pal.AccentHover
						}
						targetExpand := float32(0)
						if hovered || held {
							targetExpand = 1
						}
						expandT := bui.RevealTo(h, "resizeExpand", targetExpand)
						pillW := s.scale(theme.ImageResizePillWidth + (theme.ImageResizePillHoverWidth-theme.ImageResizePillWidth)*expandT)
						pillH := s.scale(theme.ImageResizePillHeight + (theme.ImageResizePillHoverHeight-theme.ImageResizePillHeight)*expandT)
						maxHPct := clampFloat32(
							theme.ImageResizePillMaxHeightPct+(theme.ImageResizePillHoverMaxHeightPct-theme.ImageResizePillMaxHeightPct)*expandT,
							0, 100,
						)
						h.Children(func() {
							pill := ui.Box(c).
								Width(pillW).
								Height(pillH).
								MaxHeightPercent(maxHPct).
								Radius(theme.RadiusPill).
								Background(pillFill).
								IgnoreInput(true)
							bui.Elevate(pill, theme.ElevationRaised)
						})
						bui.Probe(h, side.probe)
						if held {
							anyHeld = true
							if s.imgResizeBlock != id {
								s.imgResizeBlock = id
								s.imgResizeStartPct = widthPct
								s.imgResizeCurPct = widthPct
							}
							if dx != 0 {
								deltaPct := (dx * side.dir * scale / availW) * 100
								s.imgResizeCurPct = clampFloat32(s.imgResizeCurPct+deltaPct, 10, 100)
							}
						}
					})
				}
				if !anyHeld && s.imgResizeBlock == id {
					finalPct := clampFloat32(s.imgResizeCurPct, 10, 100)
					startPct := s.imgResizeStartPct
					s.imgResizeBlock = 0
					if math.Abs(float64(finalPct-startPct)) >= 0.5 {
						widthPct = float32(math.Round(float64(finalPct)))
						s.changeBlock(idx, func(b *model.Block) {
							b.ImageWidth = widthPct
							if widthPct == 100 {
								b.ImageWidth = 0
							}
						})
					}
				}
			}

			// Apply the drag delta to the current layout, including both rails.
			dragging = s.imgResizeBlock == id
			if dragging {
				widthPct = s.imgResizeCurPct
			}
			frameWrap.WidthPercent(widthPct)

			if dragging {
				pctText := fmt.Sprintf("%d%%", int(math.Round(float64(widthPct))))
				badge := ui.Row(c.Key(fmt.Sprintf("img-pct-%d", id))).Absolute().
					Right(bui.MenuPx(theme.Space12)).Bottom(bui.MenuPx(theme.Space10)).Height(bui.MenuPx(theme.HeightCompact)).
					PaddingX(bui.MenuPx(theme.Space8)).Center().IgnoreInput(true).
					Transition(bui.TooltipFadeTransition())
				bui.FloatingSurface(badge, bui.FloatingTooltip)
				if !theme.GlassShellEnabled() {
					badge.Radius(bui.MenuPx(theme.RadiusSM))
				}
				badge.Children(func() {
					t := ui.Text(c, pctText).FontSize(bui.MenuPx(theme.FontBody)).FontWeight(theme.WeightMono).
						TextColor(pal.Text).SingleLine()
					if cdFont := resolvedCodeFont(); cdFont != "" {
						t.Font(cdFont)
					}
				})
			}
		})
	})

	// Defer Floating Image Toolbar rendering until after flow.Children finishes,
	// because its delete button mutates s.doc.Blocks and would invalidate the block loop.
	if isFocused && !readOnly && !dragging && !s.hasMultiBlockSelection() && !s.isMouseDragging() && !s.findOpen && s.inlineAI == nil {
		s.frameImageToolbarBlock = id
	}
}

func (s *Session) deferFlowMutation(fn func()) {
	if fn != nil {
		s.frameDeferredMutations = append(s.frameDeferredMutations, fn)
	}
}

func (s *Session) runOrDeferFlowMutation(fn func()) {
	if fn == nil {
		return
	}
	if s.inBlockFlow {
		s.deferFlowMutation(fn)
		return
	}
	fn()
}

func (s *Session) flushDeferredFlowMutations(c *ui.Context) {
	if len(s.frameDeferredMutations) == 0 {
		return
	}
	fns := make([]func(), len(s.frameDeferredMutations))
	copy(fns, s.frameDeferredMutations)
	s.frameDeferredMutations = s.frameDeferredMutations[:0]
	for _, fn := range fns {
		fn()
	}
	c.Invalidate()
}

func (s *Session) renderImageToolbarOverlay(c *ui.Context) {
	if s.frameImageToolbarBlock == 0 || s.doc == nil {
		return
	}
	idx := s.blockIndexByID(s.frameImageToolbarBlock)
	if idx < 0 || idx >= len(s.doc.Blocks) {
		return
	}
	b := &s.doc.Blocks[idx]
	if b.Kind != model.BlockImage {
		return
	}
	s.renderImageToolbar(c, idx, b)
}

func (s *Session) overlayBounds(c *ui.Context) (minX, maxX, winW, winH float32) {
	vp, winW, winH := s.overlayViewport(c)
	return vp.X + 8, max(vp.X+vp.W-8, vp.X+8), winW, winH
}

func (s *Session) renderImageToolbar(c *ui.Context, idx int, b *model.Block) {
	glassShell := theme.GlassShellEnabled()
	id := b.ID
	vp, winW, winH := s.overlayViewport(c)
	trigger := s.imageRectValue(id)
	if trigger.W <= 0 {
		trigger = s.blockRectValue(id)
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: vp.X + 120, Y: vp.Y + 120, W: 400, H: 120}
	}
	margin := bui.MenuPx(8)
	gap := bui.MenuPx(6)
	maxBarW := max(vp.W-2*margin, 0)
	spec := bui.PlaceAbove(trigger).WithViewport(vp).WithAlignX(bui.AlignX{Kind: bui.AlignCenter}).WithGap(gap).WithMargin(margin)
	padX, barGap, iconButtonRadius := bui.MenuPx(theme.Space6), bui.MenuPx(theme.Space4), bui.MenuPx(theme.RadiusMD)
	btnSize := bui.MenuPx(theme.HeightCompact)
	iconActionSize := bui.MenuPx(theme.IconAction)
	iconRowSize := bui.MenuPx(theme.IconRow)
	divH, divMarginX := bui.MenuPx(20), bui.MenuPx(theme.Space2)
	buttons, dividers := float32(4), float32(1)
	if !s.minimal && !s.annotationsDisabled {
		buttons, dividers = 6, 2
	}
	var barW, barH float32
	if glassShell {
		barH, padX, iconButtonRadius = bui.MenuPx(theme.GlassCapsuleHeight), bui.MenuPx(theme.Space4), theme.RadiusPill
		btnSize = bui.MenuPx(theme.GlassCapsuleBtnSize)
		barW = 2*padX + buttons*btnSize + dividers*(1+2*divMarginX) + (buttons+dividers-1)*barGap
	} else {
		barH = bui.MenuPx(38)
		estW := 2*padX + buttons*btnSize + dividers*(1+2*divMarginX) + (buttons+dividers-1)*barGap
		barW, _ = s.measuredOrEstSize("image-toolbar", estW, barH)
		if barW <= 0 || math.Abs(float64(barW-estW)) > float64(estW)*0.25 {
			barW = estW
		}
	}
	if maxBarW > 0 && barW > maxBarW {
		fit := maxBarW / barW
		padX *= fit
		barGap *= fit
		btnSize *= fit
		iconActionSize *= fit
		iconRowSize *= fit
		divMarginX *= fit
		barW = maxBarW
	}
	pl := bui.ResolvePlacement(spec, barW, barH, winW, winH)

	ui.Overlay(c, func() {
		bar := bui.ApplyPlacementMotion(
			ui.Row(c.Key(fmt.Sprintf("image-toolbar-%d", id))).Absolute().Left(pl.X).Top(pl.Y).
				Height(barH).MaxWidth(maxBarW).PaddingX(padX).Gap(barGap).AlignItems(ui.Center).
				Cursor(ui.CursorDefault),
			pl,
		)
		if glassShell {
			bui.GlassCapsuleSurface(bar).Height(barH)
		} else {
			bui.FloatingSurface(bar, bui.FloatingPopover)
		}
		bar.HandleInput(s.ForwardDocumentScroll)
		bui.Probe(bar, "image-toolbar")
		if !glassShell {
			s.recordOverlayPanel("image-toolbar", bar)
		}

		bar.Children(func() {
			if !s.minimal && !s.annotationsDisabled {
				commentLbl := theme.Tr("添加批注", "Add annotation")
				commentBtn := bui.IconButton(c, icons.TbComment, bui.IconButtonOptions{
					ID: "img-tb-comment", Label: commentLbl, Tooltip: commentLbl,
					Shortcut:    formatShortcutDisplay("⌥⌘M", "Ctrl+Alt+M"),
					TooltipPill: true, TooltipAbove: true,
					Size: btnSize, IconSize: iconActionSize, Radius: iconButtonRadius,
					Active: s.toolbarPop == "comment",
				})
				s.recordOverlayBtn("img-tb-comment", commentBtn)
				s.notePopTrigger("comment", commentBtn)
				if commentBtn.Clicked() {
					s.FocusBlock(idx)
					s.toggleToolbarPop("comment")
				}

				reactLbl := theme.Tr("添加表情回应", "Add reaction")
				reactBtn := bui.IconButton(c, icons.TbReaction, bui.IconButtonOptions{
					ID: "img-tb-reaction", Label: reactLbl, Tooltip: reactLbl,
					TooltipPill: true, TooltipAbove: true,
					Size: btnSize, IconSize: iconActionSize, Radius: iconButtonRadius,
					Active: s.toolbarPop == "reactions",
				})
				s.recordOverlayBtn("img-tb-reaction", reactBtn)
				s.notePopTrigger("reactions", reactBtn)
				if reactBtn.Clicked() {
					s.FocusBlock(idx)
					s.toggleToolbarPop("reactions")
				}

				bui.VDivider(c, divH).MarginX(divMarginX)
			}

			for _, item := range []struct {
				id    string
				glyph icons.Icon
				align model.ImageAlign
				label string
			}{
				{"img-align-left", icons.AlignLeft, model.ImageAlignLeft, theme.Tr("左对齐", "Align left")},
				{"img-align-center", icons.AlignCenter, model.ImageAlignCenter, theme.Tr("居中对齐", "Align center")},
				{"img-align-right", icons.AlignRight, model.ImageAlignRight, theme.Tr("右对齐", "Align right")},
			} {
				btn := bui.IconButton(c, item.glyph, bui.IconButtonOptions{
					ID: item.id, Label: item.label, Tooltip: item.label,
					TooltipPill: true, TooltipAbove: true,
					Size: btnSize, IconSize: iconActionSize, Radius: iconButtonRadius, Active: b.ImageAlign == item.align,
				})
				if btn.Clicked() && b.ImageAlign != item.align {
					s.changeBlock(idx, func(b *model.Block) { b.ImageAlign = item.align })
				}
			}

			bui.VDivider(c, divH).MarginX(divMarginX)

			delLbl := theme.Tr("删除图片", "Delete image")
			delBtn := bui.IconButton(c, icons.Trash, bui.IconButtonOptions{
				ID: "img-delete", Label: delLbl, Tooltip: delLbl,
				TooltipPill: true, TooltipAbove: true,
				Size: btnSize, IconSize: iconRowSize, Radius: iconButtonRadius, Danger: true,
			})
			if delBtn.Clicked() {
				s.closeTransientOverlays()
				s.deleteBlock(idx)
				c.Invalidate()
			}
		})
	})
}

// soloAddIntroDur is how long the single-line add button plays its hover intro.
const soloAddIntroDur = 450 * time.Millisecond

const codeBlockTabWidth = 4

// applyCodeBlockTab indents or outdents code block text around [selStart, selEnd] in runes.
func applyCodeBlockTab(text string, selStart, selEnd int, outdent bool) (string, int, int) {
	rs := []rune(text)
	n := len(rs)
	lo := clampInt(min(selStart, selEnd), 0, n)
	hi := clampInt(max(selStart, selEnd), lo, n)

	hasNewline := false
	for i := lo; i < hi; i++ {
		if rs[i] == '\n' {
			hasNewline = true
			break
		}
	}

	if !outdent && !hasNewline {
		unit := []rune(strings.Repeat(" ", codeBlockTabWidth))
		next := make([]rune, 0, n-(hi-lo)+len(unit))
		next = append(next, rs[:lo]...)
		next = append(next, unit...)
		next = append(next, rs[hi:]...)
		pos := lo + len(unit)
		return string(next), pos, pos
	}

	// Find first line start covering lo, and last line end covering hi.
	lineStart := lo
	for lineStart > 0 && rs[lineStart-1] != '\n' {
		lineStart--
	}
	effHi := hi
	if hasNewline && effHi > lo && rs[effHi-1] == '\n' {
		effHi--
	}

	var out []rune
	out = append(out, rs[:lineStart]...)
	newLo, newHi := lo, hi
	pos := lineStart
	for pos <= n {
		end := pos
		for end < n && rs[end] != '\n' {
			end++
		}
		if outdent {
			rem := 0
			if pos < end && rs[pos] == '\t' {
				rem = 1
			} else {
				for rem < codeBlockTabWidth && pos+rem < end && rs[pos+rem] == ' ' {
					rem++
				}
			}
			if rem > 0 {
				if lo > pos {
					newLo -= min(rem, lo-pos)
				}
				if hi > pos {
					newHi -= min(rem, hi-pos)
				}
			}
			out = append(out, rs[pos+rem:end]...)
		} else {
			for k := 0; k < codeBlockTabWidth; k++ {
				out = append(out, ' ')
			}
			if lo >= pos {
				newLo += codeBlockTabWidth
			}
			if hi >= pos {
				newHi += codeBlockTabWidth
			}
			out = append(out, rs[pos:end]...)
		}
		if end >= n {
			break
		}
		out = append(out, '\n')
		pos = end + 1
		if pos > effHi {
			out = append(out, rs[pos:]...)
			break
		}
	}
	nextText := string(out)
	nextLen := len(out)
	newLo = clampInt(newLo, 0, nextLen)
	newHi = clampInt(newHi, newLo, nextLen)
	if selStart > selEnd {
		return nextText, newHi, newLo
	}
	return nextText, newLo, newHi
}
