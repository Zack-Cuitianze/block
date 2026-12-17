package modals

import (
	"block/assets"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	internalui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

func renderGlassScrollEdges(c *ui.Context, key string, scroll *ui.ScrollState, bg ui.Color) {
	if !theme.GlassShellEnabled() || theme.GlassUsesOpaqueSurface(c.Preferences()) {
		return
	}
	if scroll.Y > 0.5 {
		internalui.GlassTopScrollEdge(c, key+"-top", bg).Height(theme.Space16)
	}
	if scroll.Y < scroll.MaxY-0.5 {
		internalui.GlassBottomScrollEdge(c, key+"-bottom", bg, theme.Space16).ZIndex(4)
	}
}

// HasActiveModal reports whether any modal dialog is currently open.
func (m *Manager) HasActiveModal() bool {
	return m.quickOpen.open || m.searchOpen || m.aboutOpen || m.IsPerformanceOpen() ||
		m.historyOpen || m.exportOpen || m.updaterOpen
}

// RenderModals draws whichever modal dialog(s) are currently open.
func (m *Manager) RenderModals(c *ui.Context) {
	m.renderOnboardingCompletion(c)
	m.pumpFeedback()
	if m.quickOpen.open {
		m.renderQuickOpen(c)
	}
	if m.searchOpen {
		m.renderSearchModal(c)
	}
	if m.aboutOpen {
		m.renderAboutModal(c)
	}
	m.renderFeedbackOverlays(c)
	if m.IsPerformanceOpen() {
		m.renderPerformanceModal(c)
	}
	if m.historyOpen {
		m.renderHistoryModal(c)
	}
	if m.exportOpen {
		m.renderExportModal(c)
	}
	if m.updaterOpen || !m.updaterProgressCheck.IsZero() {
		snap := m.UpdaterSnapshot()
		m.checkUpdaterProgress(c, snap)
		if m.updaterOpen {
			m.renderUpdaterModal(c, snap)
		}
	}
}

// --- About Modal ---

// OpenAbout opens the About Block dialog.
func (m *Manager) OpenAbout() {
	m.aboutOpen = true
	m.requestRedraw()
}

// CloseAbout closes the About Block dialog.
func (m *Manager) CloseAbout() {
	if !m.aboutOpen {
		return
	}
	m.aboutOpen = false
	m.aboutCopiedAt = time.Time{}
	m.requestRedraw()
}

// IsAboutOpen reports whether the About Block dialog is open.
func (m *Manager) IsAboutOpen() bool {
	return m.aboutOpen
}

var aboutLogo = sync.OnceValue(func() ui.ImageSource {
	data, _ := assets.Read("app-icon/apple-touch-icon.png")
	img, _ := ui.DecodeImage(data)
	return img
})

func (m *Manager) renderAboutModal(c *ui.Context) {
	pal := theme.Ocean()
	open := true
	title := theme.Tr("关于 Block", "About Block")
	internalui.ModalCard(c, "about-modal", title, &open, 344, 0, func() {
		ui.Column(c).FillWidth().Padding(theme.Space24, theme.Space20, theme.Space20, theme.Space20).Gap(theme.Space16).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Absolute().Top(theme.Space10).Right(theme.Space10).Children(func() {
				if internalui.IconButton(c, icons.Close, internalui.IconButtonOptions{ID: "about-close", Label: theme.Tr("关闭", "Close")}).Clicked() {
					m.CloseAbout()
				}
			})
			ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				emblem := ui.Image(c.Key("about-emblem"), aboutLogo()).Size(76, 76).Margin(0, 0, theme.Space4, 0)
				internalui.Probe(emblem, "about-emblem")
				ui.Text(c, "Block").FontSize(theme.FontPage).FixedLineHeight(theme.LinePage).FontWeight(theme.WeightTitle).TextColor(pal.Text)

				ver := updater.CurrentVersion()
				copied := !m.aboutCopiedAt.IsZero() && time.Since(m.aboutCopiedAt) < 1400*time.Millisecond
				verLabel := fmt.Sprintf("%s v%s", theme.Tr("版本", "Version"), ver)
				verFG := pal.TextSecondary
				verBG := ui.Transparent
				if copied {
					verLabel = fmt.Sprintf("%s v%s", theme.Tr("已复制", "Copied"), ver)
					verFG = pal.Success
					verBG = pal.SuccessSurface
				}

				verBtn := ui.ButtonBase(c.Key("about-version")).Padding(theme.Space4, theme.Space12).MaxWidthPercent(100).MinWidth(0).
					AlignItems(ui.Center).Justify(ui.Center).Radius(theme.RadiusPill).Cursor(ui.CursorPointer).Label(verLabel)
				verHover := verBtn.Hovered()
				verPress := verBtn.Pressed()
				if !copied {
					if verPress {
						verBG = pal.Selected
					} else if verHover {
						verBG = pal.Hover
					}
				}
				if theme.GlassShellEnabled() {
					internalui.GlassControlSurface(verBtn, verHover, verPress, copied)
				} else {
					internalui.AnimateSurfaceColors(verBtn, verBG, ui.Transparent, false)
				}
				internalui.TactileButton(verBtn, verHover, verPress, false)
				internalui.Probe(verBtn, "about-version")
				verBtn.Children(func() {
					ui.Text(c, verLabel).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(verFG).
						MaxWidthPercent(100).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
				})
				if verBtn.Clicked() {
					c.Services().WriteClipboard("v" + ver)
					m.aboutCopiedAt = time.Now()
					time.AfterFunc(1450*time.Millisecond, m.requestRedraw)
				}
			})
			ui.Column(c).FillWidth().MinWidth(0).Padding(theme.Space16, 0, 0, 0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					ghIcon := icons.Github
					if internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
						ID:       "about-repo",
						Label:    "GitHub",
						Leading:  &ghIcon,
						Style:    internalui.ButtonSecondary,
						Height:   theme.HeightLarge,
						PaddingX: theme.Space10,
						Grow:     1,
						Truncate: true,
					}).Basis(0).Clicked() {
						c.OpenURL("https://github.com/eachann1024/block")
					}
					privacyIcon := icons.ShieldCheck
					if internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
						ID:       "about-privacy",
						Label:    theme.Tr("隐私政策", "Privacy policy"),
						Leading:  &privacyIcon,
						Style:    internalui.ButtonSecondary,
						Height:   theme.HeightLarge,
						PaddingX: theme.Space10,
						Grow:     1,
						Truncate: true,
					}).Basis(0).Clicked() {
						c.OpenURL("https://block.cooool.top/privacy/")
					}
				})
				if internalui.ActionButtonWithOptions(c, internalui.ActionButtonOptions{
					ID:            "about-open-privacy-settings",
					Label:         theme.Tr("前往设置管理匿名使用统计 →", "Manage usage stats in settings →"),
					Style:         internalui.ButtonGhost,
					Height:        theme.HeightCompact,
					PaddingX:      theme.Space8,
					CompactText:   true,
					RegularWeight: true,
					Truncate:      true,
				}).Clicked() {
					m.CloseAbout()
					m.OpenSettings("about")
				}
			})
		})
	})

	if !open {
		m.CloseAbout()
	}
}

// --- History Modal ---

const (
	historyModalCacheCap       = 24
	historyModalSyncSmallBytes = 16 * 1024
)

type historyModalCacheEntry struct {
	content    string
	cleanLines []string
	diffLines  []model.DiffLine
	err        string
}

func (m *Manager) getHistoryCachedLocked(snapID string) *historyModalCacheEntry {
	if m.historyCache == nil {
		return nil
	}
	entry, ok := m.historyCache[snapID]
	if !ok {
		return nil
	}
	for i, k := range m.historyCacheOrder {
		if k == snapID {
			copy(m.historyCacheOrder[i:], m.historyCacheOrder[i+1:])
			m.historyCacheOrder[len(m.historyCacheOrder)-1] = snapID
			break
		}
	}
	return entry
}

func (m *Manager) putHistoryCachedLocked(snapID string, entry *historyModalCacheEntry) {
	if m.historyCache == nil {
		m.historyCache = make(map[string]*historyModalCacheEntry, historyModalCacheCap)
	}
	if _, exists := m.historyCache[snapID]; exists {
		m.historyCache[snapID] = entry
		m.getHistoryCachedLocked(snapID)
		return
	}
	m.historyCache[snapID] = entry
	m.historyCacheOrder = append(m.historyCacheOrder, snapID)
	for len(m.historyCacheOrder) > historyModalCacheCap {
		oldID := m.historyCacheOrder[0]
		m.historyCacheOrder = m.historyCacheOrder[1:]
		delete(m.historyCache, oldID)
	}
}

func (m *Manager) applyHistoryCachedLocked(entry *historyModalCacheEntry) {
	if entry == nil {
		return
	}
	m.historyErr = entry.err
	m.historySnapContent = entry.content
	m.historyCleanLines = entry.cleanLines
	m.historyDiffLines = entry.diffLines
	m.historyRowHeights = nil
	m.historyRowPrefix = nil
	m.historyCleanHeights = nil
	m.historyCleanPrefix = nil
	m.historyLoading = false
}

func (m *Manager) historySnapshotSize(snapID string) int {
	for _, s := range m.historySnapshots {
		if s.ID == snapID {
			return s.Size
		}
	}
	return 0
}

func (m *Manager) prefetchHistoryModalNeighborsLocked(centerID string, gen uint64) {
	if m.host == nil || m.ReadHistoryFn == nil || len(m.historySnapshots) <= 1 {
		return
	}
	cur := -1
	for i, s := range m.historySnapshots {
		if s.ID == centerID {
			cur = i
			break
		}
	}
	if cur < 0 {
		return
	}
	for _, d := range [...]int{1, -1, 2, -2} {
		ni := cur + d
		if ni < 0 || ni >= len(m.historySnapshots) {
			continue
		}
		nid := m.historySnapshots[ni].ID
		if nid == "" {
			continue
		}
		if _, cached := m.historyCache[nid]; cached {
			continue
		}
		if _, busy := m.historyInFlight[nid]; busy {
			continue
		}
		m.startHistoryModalAsyncLoadLocked(nid, gen, false)
	}
}

func (m *Manager) startHistoryModalAsyncLoadLocked(snapID string, gen uint64, activate bool) {
	if m.ReadHistoryFn == nil || snapID == "" {
		return
	}
	if m.historyInFlight == nil {
		m.historyInFlight = make(map[string]struct{}, 8)
	}
	if _, busy := m.historyInFlight[snapID]; busy {
		return
	}
	m.historyInFlight[snapID] = struct{}{}
	notePath := m.historyNotePath
	curContent := m.historyCurrentContent
	readFn := m.ReadHistoryFn
	diffFn := m.DiffLinesFn
	go func() {
		content, err := readFn(notePath, snapID)
		entry := &historyModalCacheEntry{}
		if err != nil {
			entry.err = err.Error()
		} else {
			entry.content = content
			entry.cleanLines = splitLinesPreserve(content)
			if diffFn != nil {
				entry.diffLines = diffFn(content, curContent)
			} else {
				entry.diffLines = computeMyersDiffLines(content, curContent)
			}
		}
		shouldRedraw := false
		m.historyMu.Lock()
		delete(m.historyInFlight, snapID)
		if m.historyOpen && m.historyLoadGen == gen {
			m.putHistoryCachedLocked(snapID, entry)
			if m.historySelectedID == snapID {
				m.applyHistoryCachedLocked(entry)
				shouldRedraw = true
				if activate {
					m.prefetchHistoryModalNeighborsLocked(snapID, gen)
				}
			}
		}
		m.historyMu.Unlock()
		if shouldRedraw {
			m.requestRedraw()
		}
	}()
}

// OpenHistory opens the version history & Myers Diff comparison modal for `notePath`.
func (m *Manager) OpenHistory(notePath, currentContent string) {
	m.historyMu.Lock()
	m.historyLoadGen++
	m.historyCache = nil
	m.historyCacheOrder = nil
	m.historyInFlight = nil
	m.historyLoading = false
	m.historyOpen = true
	m.historyNotePath = notePath
	m.historyCurrentContent = currentContent
	m.historyMode = "diff"
	m.historyConfirmRestore = false
	m.historyErr = ""
	m.historySnapshots = nil
	m.historySelectedID = ""
	m.historySnapContent = ""
	m.historyCleanLines = nil
	m.historyCleanHeights = nil
	m.historyCleanPrefix = nil
	m.historyDiffLines = nil
	m.historyRowHeights = nil
	m.historyRowPrefix = nil
	m.historyScroll = ui.ScrollState{}
	m.historyMu.Unlock()

	if m.ListHistoryFn != nil {
		snaps, err := m.ListHistoryFn(notePath)
		if err != nil {
			m.historyErr = err.Error()
		} else {
			m.historySnapshots = snaps
			if len(snaps) > 0 {
				m.selectHistorySnapshot(snaps[0].ID)
			}
		}
	}
	m.requestRedraw()
}

// CloseHistory closes the version history modal.
func (m *Manager) CloseHistory() {
	if !m.historyOpen {
		return
	}
	m.historyMu.Lock()
	m.historyLoadGen++
	m.historyLoading = false
	m.historyCache = nil
	m.historyCacheOrder = nil
	m.historyInFlight = nil
	m.historyOpen = false
	m.historyConfirmRestore = false
	m.historyMu.Unlock()
	m.requestRedraw()
}

func (m *Manager) selectHistorySnapshot(snapID string) {
	m.historyMu.Lock()
	m.historySelectedID = snapID
	m.historyConfirmRestore = false
	m.historyRowHeights = nil
	m.historyRowPrefix = nil
	m.historyCleanHeights = nil
	m.historyCleanPrefix = nil
	m.historyScroll = ui.ScrollState{}
	if m.ReadHistoryFn == nil || snapID == "" {
		m.historyLoading = false
		m.historyMu.Unlock()
		return
	}
	gen := m.historyLoadGen
	if cached := m.getHistoryCachedLocked(snapID); cached != nil {
		m.applyHistoryCachedLocked(cached)
		m.prefetchHistoryModalNeighborsLocked(snapID, gen)
		m.historyMu.Unlock()
		return
	}
	if m.host != nil && !internalui.IsProbeEnabled() {
		if sz := m.historySnapshotSize(snapID); sz > 0 && sz <= historyModalSyncSmallBytes {
			if content, ok := files.PeekHistorySnapshot(m.historyNotePath, snapID); ok {
				entry := &historyModalCacheEntry{
					content:    content,
					cleanLines: splitLinesPreserve(content),
				}
				if m.DiffLinesFn != nil {
					entry.diffLines = m.DiffLinesFn(content, m.historyCurrentContent)
				} else {
					entry.diffLines = computeMyersDiffLines(content, m.historyCurrentContent)
				}
				m.putHistoryCachedLocked(snapID, entry)
				m.applyHistoryCachedLocked(entry)
				m.prefetchHistoryModalNeighborsLocked(snapID, gen)
				m.historyMu.Unlock()
				return
			}
		}
		m.historyLoading = true
		m.historyErr = ""
		m.startHistoryModalAsyncLoadLocked(snapID, gen, true)
		m.prefetchHistoryModalNeighborsLocked(snapID, gen)
		m.historyMu.Unlock()
		return
	}
	notePath := m.historyNotePath
	curContent := m.historyCurrentContent
	readFn := m.ReadHistoryFn
	diffFn := m.DiffLinesFn
	m.historyMu.Unlock()

	content, err := readFn(notePath, snapID)
	entry := &historyModalCacheEntry{}
	if err != nil {
		entry.err = err.Error()
	} else {
		entry.content = content
		entry.cleanLines = splitLinesPreserve(content)
		if diffFn != nil {
			entry.diffLines = diffFn(content, curContent)
		} else {
			entry.diffLines = computeMyersDiffLines(content, curContent)
		}
	}
	m.historyMu.Lock()
	m.putHistoryCachedLocked(snapID, entry)
	m.applyHistoryCachedLocked(entry)
	m.historyMu.Unlock()
}

func (m *Manager) restoreSelectedHistory() {
	if m.historySelectedID == "" {
		return
	}
	if m.host != nil {
		if err := m.host.WriteNote(m.historyNotePath, m.historySnapContent); err != nil {
			m.historyErr = err.Error()
			return
		}
	}
	m.CloseHistory()
}

func (m *Manager) renderHistoryModal(c *ui.Context) {
	pal := theme.Ocean()
	open := true
	title := theme.Tr("历史版本对比", "Version history")

	glassShell := theme.GlassShellEnabled()
	const headerHeight = 48
	layout := internalui.ModalLayout{Width: 780, MaxHeight: 560}
	bodyHeight := historyDiffViewHeight
	if glassShell {
		layout.Centered, layout.NoScroll = true, true
		if _, winH := c.Size(); winH > 0 {
			chromeHeight := float32(headerHeight)
			if m.historyConfirmRestore {
				chromeHeight += theme.HeightLarge + 2*theme.Space10 + theme.Space12
			}
			bodyHeight = min(bodyHeight, max(min(layout.MaxHeight, winH-2*theme.ModalMarginCentered)-chromeHeight, 1))
		}
	}

	internalui.Dialog(c, "history-modal", title, &open, layout, func() {
		// Header.
		header := ui.Row(c.Key("history-header")).FillWidth().Height(headerHeight).PaddingX(theme.Space20).Gap(theme.Space12).
			AlignItems(ui.Center).Justify(ui.SpaceBetween)
		if glassShell {
			header.Shrink(0).PaddingX(theme.Space16)
		}
		header.Children(func() {
			noteTitle := filepath.Base(m.historyNotePath)
			showBadge := true
			if noteTitle == "" || noteTitle == "." {
				noteTitle = title
				showBadge = false
			}
			ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				internalui.FadeText(c, noteTitle).FontSize(theme.FontTitle).FontWeight(theme.WeightTitle).
					TextColor(pal.Text).Shrink(1).MinWidth(0)
				if showBadge {
					ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
						internalui.MetaBadge(c, theme.Tr("历史", "History"))
					})
				}
			})

			ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Shrink(0).Children(func() {
				modeIdx := 0
				if m.historyMode == "clean" {
					modeIdx = 1
				}
				if internalui.SegmentedControl(c, "history-mode-seg", &modeIdx, []internalui.SegmentOption{
					{ID: "history-mode-diff", Label: theme.Tr("差异对比", "Diff")},
					{ID: "history-mode-clean", Label: theme.Tr("快照全文", "Snapshot")},
				}) {
					if modeIdx == 0 {
						m.historyMode = "diff"
					} else {
						m.historyMode = "clean"
					}
				}

				histIc := icons.History
				restoreBtn := internalui.ActionButton(c, "history-restore", theme.Tr("恢复此版本", "Restore"), &histIc, internalui.ButtonPrimary, m.historySelectedID == "")
				if restoreBtn.Clicked() {
					m.historyConfirmRestore = true
				}
				cls := internalui.IconButton(c, icons.Close, internalui.IconButtonOptions{
					ID:    "history-close",
					Label: theme.Tr("关闭", "Close"),
				})
				if cls.Clicked() {
					m.CloseHistory()
				}
			})
		})

		// Confirmation banner if restoring.
		if m.historyConfirmRestore {
			bar := ui.Row(c.Key("history-confirm-bar")).Padding(theme.Space10, theme.Space20, theme.Space10, theme.Space20).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space10).
				Transition(internalui.CascadeItemTransition(0, false))
			if glassShell {
				bar.AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Margin(0, theme.Space16, 0, theme.Space16).
					Padding(theme.Space10, theme.Space12).Radius(theme.RadiusMenuG).
					Background(pal.Warning.Alpha(0.12)).Border(0.5, pal.Warning.Alpha(0.35))
			} else {
				bar.FillWidth().Background(pal.WarningSurface).BorderWidth(0, 0, 1, 0).BorderColor(pal.Warning)
			}
			bar.Children(func() {
				prompt := ui.Text(c, theme.Tr("确认用选中的历史快照覆盖当前笔记内容？", "Replace current note with this historical snapshot?")).
					FontSize(theme.FontBody).TextColor(pal.Text)
				buttons := ui.Row(c).Gap(theme.Space8)
				if glassShell {
					prompt.Grow(1).MinWidth(0)
					buttons.Shrink(0)
				}
				buttons.Children(func() {
					cancelBtn := internalui.BtnCancel(c, "history-cancel-restore", internalui.PresetOptions{})
					if cancelBtn.Clicked() {
						m.historyConfirmRestore = false
					}
					confirmIc := icons.History
					confirmBtn := internalui.ActionButton(c, "history-confirm-restore", theme.Tr("确认恢复", "Confirm"), &confirmIc, internalui.ButtonDanger, false)
					if confirmBtn.Clicked() {
						m.restoreSelectedHistory()
					}
				})
			})
		}

		// Two-column body: snapshot list + diff/preview pane.
		body := ui.Row(c.Key("history-body")).FillWidth().Height(bodyHeight)
		if glassShell {
			body.MinWidth(0).Padding(theme.Space12, theme.Space16, theme.Space16, theme.Space16).Gap(theme.GlassGroupGap)
		}
		body.Children(func() {
			// Left snapshot list.
			listCol := internalui.Scroll(c.Key("history-list")).Width(220).FillHeight().Padding(theme.Space10).Gap(theme.Space4)
			if glassShell {
				internalui.GroupCardSurface(listCol).WidthPercent(32).MaxWidth(220).MinWidth(0).Shrink(0).
					Padding(theme.Space8).Clip()
			} else {
				listCol.BorderWidth(0, 1, 0, 0).Background(pal.Sidebar).BorderColor(pal.SidebarBorder)
			}
			listCol.Children(func() {
				if len(m.historySnapshots) == 0 {
					internalui.EmptyList(c, theme.Tr("暂无历史快照", "No history snapshots"), 0)
					return
				}
				for i, snap := range m.historySnapshots {
					s := snap
					selected := s.ID == m.historySelectedID
					rowID := fmt.Sprintf("history-snap-%d", i)
					ts := time.Unix(s.Timestamp, 0).Format("01-02 15:04:05")
					if s.Timestamp <= 0 {
						ts = s.ID
					}
					row := ui.ButtonBase(c.Key(rowID)).FillWidth().Padding(theme.Space8, theme.Space10, theme.Space8, theme.Space10).Gap(theme.Space2).
						Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(ts).
						Transition(internalui.CascadeItemTransition(i, false))
					hovered := row.Hovered()
					pressed := row.Pressed()
					type historySnapshotSelectionMatch struct{}
					slide := glassShell && selected && internalui.SlidesSelection(c)
					if glassShell {
						row.MinWidth(0)
						internalui.GlassListRowSurface(row, !slide && (selected || pressed), hovered)
					} else if selected {
						row.Background(pal.Selected).Border(1, pal.SelectedBorder)
					} else if pressed {
						row.Background(pal.Selected).Border(1, ui.Transparent)
					} else if hovered {
						row.Background(pal.Hover).Border(1, ui.Transparent)
					} else {
						row.Border(1, ui.Transparent)
					}
					internalui.TactileCard(row, hovered, pressed, selected, false)
					row.Children(func() {
						ui.Column(c).FillWidth().Gap(theme.Space2).Children(func() {
							stamp := ui.Text(c, ts).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
							sub := internalui.FormatBytesIEC(uint64(max(s.Size, 0)))
							if s.Summary != "" {
								sub = s.Summary
							}
							detail := ui.Text(c, sub).FontSize(theme.FontBody).TextColor(pal.TextSecondary).SingleLine()
							if glassShell {
								stamp.MinWidth(0).Ellipsis("…")
								detail.MinWidth(0).Ellipsis("…")
							}
						})
						if slide {
							internalui.SlidingSelectionPill(c, historySnapshotSelectionMatch{})
						}
					})
					internalui.Probe(row, rowID)
					if row.Clicked() {
						m.selectHistorySnapshot(s.ID)
					}
				}
			})

			// Right preview/diff pane.
			preview := internalui.Scroll(c.Key("history-preview"), &m.historyScroll).Grow(1).FillHeight().
				Padding(14, 18, 14, 18).Gap(theme.Space4)
			if glassShell {
				internalui.GroupCardSurface(preview).MinWidth(0).Padding(theme.Space12).Clip()
			}
			m.historyMu.Lock()
			histErr := m.historyErr
			histSelID := m.historySelectedID
			histLoading := m.historyLoading
			histMode := m.historyMode
			m.historyMu.Unlock()
			preview.Children(func() {
				ui.Column(c.Key("history-stage-" + histMode)).
					FillWidth().Gap(theme.Space4).Children(func() {
					if histErr != "" {
						ui.Text(c, histErr).FontSize(theme.FontBody).TextColor(pal.Danger)
						return
					}
					if histSelID == "" {
						ui.Text(c, theme.Tr("请选择左侧历史版本查看对比", "Select a snapshot on the left")).
							FontSize(theme.FontBody).TextColor(pal.TextSecondary)
						return
					}
					if histLoading && len(m.historyDiffLines) == 0 && len(m.historyCleanLines) == 0 {
						ui.Text(c, theme.Tr("正在加载版本…", "Loading snapshot…")).
							FontSize(theme.FontBody).TextColor(pal.TextSecondary)
						return
					}
					if histMode == "clean" {
						m.renderHistoryCleanLines(c, pal)
						return
					}
					m.renderHistoryDiffLines(c, pal)
				})
			})
		})
	})

	if !open {
		m.CloseHistory()
	}
}

const (
	historyDiffVirtThreshold         = 60
	historyDiffViewHeight    float32 = 440
	historyDiffOverscanPx    float32 = 300
)

func estimateHistoryDiffRowHeight(text string) float32 {
	runes := utf8.RuneCountInString(text) + 2
	lines := max(1, (runes+55)/56)
	return float32(lines)*theme.LineBody + theme.Space4
}

func (m *Manager) ensureHistoryDiffRowHeights() ([]float32, []float32) {
	n := len(m.historyDiffLines)
	gap := theme.Space4
	if len(m.historyRowHeights) == n && len(m.historyRowPrefix) == n+1 {
		return m.historyRowHeights, m.historyRowPrefix
	}
	heights := make([]float32, n)
	prefix := make([]float32, n+1)
	for i, dl := range m.historyDiffLines {
		h := estimateHistoryDiffRowHeight(dl.Text)
		heights[i] = h
		prefix[i+1] = prefix[i] + h + gap
	}
	m.historyRowHeights = heights
	m.historyRowPrefix = prefix
	return heights, prefix
}

func (m *Manager) ensureHistoryCleanRowHeights() ([]float32, []float32) {
	if len(m.historyCleanLines) == 0 && m.historySnapContent != "" {
		m.historyCleanLines = splitLinesPreserve(m.historySnapContent)
	}
	n := len(m.historyCleanLines)
	gap := theme.Space4
	if len(m.historyCleanHeights) == n && len(m.historyCleanPrefix) == n+1 {
		return m.historyCleanHeights, m.historyCleanPrefix
	}
	heights := make([]float32, n)
	prefix := make([]float32, n+1)
	for i, line := range m.historyCleanLines {
		h := estimateHistoryDiffRowHeight(line)
		heights[i] = h
		prefix[i+1] = prefix[i] + h + gap
	}
	m.historyCleanHeights = heights
	m.historyCleanPrefix = prefix
	return heights, prefix
}

func (m *Manager) renderHistoryCleanLines(c *ui.Context, pal theme.Palette) {
	if len(m.historyCleanLines) == 0 && m.historySnapContent != "" {
		m.historyCleanLines = splitLinesPreserve(m.historySnapContent)
	}
	total := len(m.historyCleanLines)
	if total == 0 {
		return
	}
	renderLine := func(idx int, line string, trackHeight bool) {
		txt := line
		if txt == "" {
			txt = " "
		}
		row := ui.Row(c.Key(fmt.Sprintf("history-clean-row-%d", idx))).FillWidth().Padding(1, theme.Space4, 1, theme.Space4)
		row.Children(func() {
			t := ui.Text(c, txt).FontSize(theme.FontBody).TextColor(pal.Text)
			if theme.GlassShellEnabled() {
				t.Grow(1).MinWidth(0)
			}
		})
		if trackHeight {
			row.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				if r.H > 0 && idx >= 0 && idx < len(m.historyCleanHeights) {
					diff := r.H - m.historyCleanHeights[idx]
					if diff > 0.5 || diff < -0.5 {
						m.historyCleanHeights[idx] = r.H
						if len(m.historyCleanPrefix) == len(m.historyCleanHeights)+1 {
							for k := idx + 1; k < len(m.historyCleanPrefix); k++ {
								m.historyCleanPrefix[k] += diff
							}
						}
					}
				}
			})
		}
	}
	if total <= historyDiffVirtThreshold {
		for i, line := range m.historyCleanLines {
			renderLine(i, line, false)
		}
		return
	}
	_, prefix := m.ensureHistoryCleanRowHeights()
	gap := theme.Space4
	scrollY := max(m.historyScroll.Y, 0)
	winTop := max(scrollY-historyDiffOverscanPx, 0)
	winBot := scrollY + historyDiffViewHeight + historyDiffOverscanPx
	start := sort.Search(total, func(i int) bool { return prefix[i+1] > winTop })
	if start >= total {
		start = total - 1
	}
	end := sort.Search(total, func(i int) bool { return prefix[i] > winBot })
	if end <= start {
		end = min(start+1, total)
	}
	if start > 0 {
		ui.Box(c.Key("history-clean-spacer-top")).FillWidth().Height(max(prefix[start]-gap, 0)).Shrink(0)
	}
	for i := start; i < end; i++ {
		renderLine(i, m.historyCleanLines[i], true)
	}
	if end < total {
		botH := max(prefix[total]-prefix[end]-gap, 0)
		ui.Box(c.Key("history-clean-spacer-bot")).FillWidth().Height(botH).Shrink(0)
	}
}

func (m *Manager) renderHistoryDiffRow(c *ui.Context, pal theme.Palette, idx int, dl model.DiffLine, trackHeight bool) {
	bg := ui.Transparent
	fg := pal.Text
	prefix := "  "
	switch dl.Kind {
	case model.DiffDelete:
		bg = pal.DiffDelBG
		fg = pal.DiffDelFG
		prefix = "- "
	case model.DiffInsert:
		bg = pal.DiffAddBG
		fg = pal.DiffAddFG
		prefix = "+ "
	}
	row := ui.Row(c.Key(fmt.Sprintf("history-diff-row-%d", idx))).FillWidth().Padding(theme.Space2, theme.Space6, theme.Space2, theme.Space6).Radius(theme.RadiusXS).Background(bg).Gap(theme.Space8)
	row.Children(func() {
		text := ui.Text(c, prefix+dl.Text).FontSize(theme.FontBody).TextColor(fg)
		if theme.GlassShellEnabled() {
			text.Grow(1).MinWidth(0)
		}
	})
	if trackHeight {
		row.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			if r.H > 0 && idx >= 0 && idx < len(m.historyRowHeights) {
				diff := r.H - m.historyRowHeights[idx]
				if diff > 0.5 || diff < -0.5 {
					m.historyRowHeights[idx] = r.H
					if len(m.historyRowPrefix) == len(m.historyRowHeights)+1 {
						for k := idx + 1; k < len(m.historyRowPrefix); k++ {
							m.historyRowPrefix[k] += diff
						}
					}
				}
			}
		})
	}
}

func (m *Manager) renderHistoryDiffLines(c *ui.Context, pal theme.Palette) {
	total := len(m.historyDiffLines)
	if total <= historyDiffVirtThreshold {
		for i, dl := range m.historyDiffLines {
			m.renderHistoryDiffRow(c, pal, i, dl, false)
		}
		return
	}

	_, prefix := m.ensureHistoryDiffRowHeights()
	gap := theme.Space4
	scrollY := max(m.historyScroll.Y, 0)
	winTop := max(scrollY-historyDiffOverscanPx, 0)
	winBot := scrollY + historyDiffViewHeight + historyDiffOverscanPx

	start := sort.Search(total, func(i int) bool { return prefix[i+1] > winTop })
	if start >= total {
		start = total - 1
	}
	end := sort.Search(total, func(i int) bool { return prefix[i] > winBot })
	if end <= start {
		end = min(start+1, total)
	}

	if start > 0 {
		ui.Box(c.Key("history-diff-spacer-top")).FillWidth().Height(max(prefix[start]-gap, 0)).Shrink(0)
	}

	for i := start; i < end; i++ {
		m.renderHistoryDiffRow(c, pal, i, m.historyDiffLines[i], true)
	}

	if end < total {
		botH := max(prefix[total]-prefix[end]-gap, 0)
		ui.Box(c.Key("history-diff-spacer-bot")).FillWidth().Height(botH).Shrink(0)
	}
}

// computeMyersDiffLines computes line-level Myers shortest edit script diff.
func computeMyersDiffLines(oldText, newText string) []model.DiffLine {
	return files.DiffLines(oldText, newText)
}

func splitLinesPreserve(s string) []string {
	if s == "" {
		return nil
	}
	if strings.IndexByte(s, '\r') >= 0 {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	return strings.Split(s, "\n")
}

// --- Export Modal ---

// OpenExport opens the Export dialog for `notePath`.
func (m *Manager) OpenExport(notePath string) {
	st := m.currentState()
	fmtChoice := model.ExportMarkdown
	themeChoice := "current"
	includeMeta := false
	if st.ExportPreferences != nil {
		if st.ExportPreferences.Format != "" {
			fmtChoice = st.ExportPreferences.Format
		}
		if st.ExportPreferences.Theme != "" {
			themeChoice = st.ExportPreferences.Theme
		}
		includeMeta = st.ExportPreferences.IncludeMeta
	}
	m.exportOpen = true
	m.exportNotePath = notePath
	m.exportFormat = fmtChoice
	m.exportTheme = themeChoice
	m.exportIncludeMeta = includeMeta
	m.exportOutPath = defaultExportPath(notePath, fmtChoice, st.ExportDirectory)
	m.exportBusy = false
	m.exportStatus = ""
	m.exportErr = ""
	m.requestRedraw()
}

// CloseExport closes the Export dialog.
func (m *Manager) CloseExport() {
	if !m.exportOpen {
		return
	}
	m.exportOpen = false
	m.requestRedraw()
}

func defaultExportPath(notePath string, format model.ExportFormat, exportDir string) string {
	base := filepath.Base(notePath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" || stem == "." {
		stem = "note"
	}
	dir := exportDir
	if strings.TrimSpace(dir) == "" && notePath != "" {
		dir = filepath.Dir(notePath)
	}
	if dir == "" || dir == "." {
		return stem + "." + exportExt(format)
	}
	return filepath.Join(dir, stem+"."+exportExt(format))
}

func exportExt(format model.ExportFormat) string {
	switch format {
	case model.ExportPNG:
		return "png"
	case model.ExportHTML:
		return "html"
	case model.ExportPDF:
		return "pdf"
	case model.ExportDOCX:
		return "docx"
	case model.ExportZIP:
		return "zip"
	default:
		return "md"
	}
}

func replaceExportExt(path string, format model.ExportFormat) string {
	if strings.TrimSpace(path) == "" {
		return "note." + exportExt(format)
	}
	oldExt := filepath.Ext(path)
	return strings.TrimSuffix(path, oldExt) + "." + exportExt(format)
}

func (m *Manager) runExport() {
	outPath := strings.TrimSpace(m.exportOutPath)
	if outPath == "" {
		m.exportErr = theme.Tr("请输入导出路径", "Please enter an output path")
		return
	}
	if m.ExportFn == nil {
		m.exportErr = theme.Tr("当前未接入导出处理器", "Export handler is not configured")
		return
	}
	m.exportBusy = true
	m.exportErr = ""
	m.exportStatus = ""
	err := m.ExportFn(m.exportFormat, outPath)
	m.exportBusy = false
	if err != nil {
		m.exportErr = err.Error()
		return
	}
	m.exportStatus = theme.Tr("已导出到 ", "Exported to ") + outPath
	m.mutateState(func(s *model.AppState) {
		s.ExportPreferences = &model.ExportPreferences{
			Format:      m.exportFormat,
			Theme:       m.exportTheme,
			IncludeMeta: m.exportIncludeMeta,
		}
		s.ExportDirectory = filepath.Dir(outPath)
	})
}

func (m *Manager) renderExportModal(c *ui.Context) {
	pal := theme.Ocean()
	open := true
	title := theme.Tr("导出笔记", "Export note")
	glassShell := theme.GlassShellEnabled()

	internalui.ModalCard(c, "export-modal", title, &open, 520, 480, func() {
		body := ui.Column(c).FillWidth().Padding(theme.ModalPad).Gap(theme.Space16)
		if glassShell {
			body.MinWidth(0).Padding(theme.ModalPad).Gap(theme.GlassGroupGap)
		}
		body.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, title).FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text)
				cls := internalui.IconButton(c, icons.Close, internalui.IconButtonOptions{
					ID:    "export-close",
					Label: theme.Tr("关闭", "Close"),
				})
				if cls.Clicked() {
					m.CloseExport()
				}
			})

			// Format selector.
			formats := []struct {
				fmt   model.ExportFormat
				label string
				icon  icons.Icon
			}{
				{model.ExportMarkdown, "Markdown", icons.Note},
				{model.ExportHTML, "HTML", icons.LangHtml},
				{model.ExportPDF, "PDF", icons.FilePdf},
				{model.ExportPNG, "PNG", icons.Image},
				{model.ExportDOCX, "Word (DOCX)", icons.FileWord},
				{model.ExportZIP, "ZIP", icons.FileArchive},
			}
			formatGroup := ui.Column(c).FillWidth().Gap(theme.Space8)
			if glassShell {
				internalui.GroupCardSurface(formatGroup).MinWidth(0).Padding(theme.GlassGroupPadY, theme.GlassGroupPadX)
			}
			formatGroup.Children(func() {
				ui.Text(c, theme.Tr("导出格式", "Format")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary)
				ui.Row(c).FillWidth().Wrap().Gap(theme.Space8).Children(func() {
					for _, item := range formats {
						style := internalui.ButtonSecondary
						selected := m.exportFormat == item.fmt
						if selected {
							style = internalui.ButtonPrimary
						}
						ic := item.icon
						btn := internalui.ActionButton(c, "export-fmt-"+string(item.fmt), item.label, &ic, style, false)
						if selected {
							btn.Border(1, ui.Transparent)
						}
						if btn.Clicked() && m.exportFormat != item.fmt {
							m.exportFormat = item.fmt
							m.exportOutPath = replaceExportExt(m.exportOutPath, item.fmt)
							m.exportErr = ""
							m.exportStatus = ""
						}
					}
				})
			})

			// Theme and metadata belong with the output path.
			renderOutputOptions := func() {
				themeIdx := 0
				switch m.exportTheme {
				case "light":
					themeIdx = 1
				case "dark":
					themeIdx = 2
				}
				dialogRow(c, theme.Tr("导出主题", "Theme"), func() {
					if internalui.SegmentedControl(c, "export-theme-seg", &themeIdx, []internalui.SegmentOption{
						{Label: theme.Tr("跟随当前", "Current")},
						{Label: theme.Tr("浅色", "Light")},
						{Label: theme.Tr("深色", "Dark")},
					}) {
						m.exportTheme = []string{"current", "light", "dark"}[themeIdx]
					}
				})
				dialogRow(c, theme.Tr("包含前置元数据", "Include Frontmatter"), func() {
					internalui.TogglePill(c, "export-include-meta", theme.Tr("包含元数据", "Include Frontmatter"), &m.exportIncludeMeta, false)
				})

				// Output path.
				ui.Column(c).FillWidth().Gap(theme.Space6).Children(func() {
					ui.Text(c, theme.Tr("输出路径", "Output path")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary)
					frame, in := internalui.TextInput(c, &m.exportOutPath, internalui.TextInputOptions{
						ID:          "export-out-path",
						Placeholder: "note.md",
						Label:       theme.Tr("输出路径", "Output path"),
						Height:      theme.HeightControl,
					})
					frame.FillWidth()
					if in.Submitted() {
						m.runExport()
					}
				})
			}
			if glassShell {
				outputGroup := ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space8)
				internalui.GroupCardSurface(outputGroup).Padding(theme.GlassGroupPadY, theme.GlassGroupPadX).Children(renderOutputOptions)
			} else {
				renderOutputOptions()
			}

			// Footer status + action.
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space10).Children(func() {
				if m.exportErr != "" {
					ui.Text(c, m.exportErr).FontSize(theme.FontBody).TextColor(pal.Danger).Grow(1).MinWidth(0)
				} else if m.exportStatus != "" {
					ui.Text(c, m.exportStatus).FontSize(theme.FontBody).TextColor(pal.Success).Grow(1).MinWidth(0)
				} else {
					ui.Box(c).Grow(1)
				}
				submit := internalui.ActionButton(c, "export-submit", theme.Tr("导出", "Export"), &[]icons.Icon{icons.Download}[0], internalui.ButtonPrimary, m.exportBusy)
				if submit.Clicked() {
					m.runExport()
				}
			})
		})
	})

	if !open {
		m.CloseExport()
	}
}

// dialogRow renders a compact "label …… control" row for dialog forms.
func dialogRow(c *ui.Context, label string, control func()) {
	pal := theme.Ocean()
	ui.Row(c).FillWidth().MinWidth(0).MinHeight(theme.HeightLarge).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space16).Children(func() {
		ui.Text(c, label).FontSize(theme.FontBody).TextColor(pal.Text).SingleLine().Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.End).AlignItems(ui.Center).Children(control)
	})
}
