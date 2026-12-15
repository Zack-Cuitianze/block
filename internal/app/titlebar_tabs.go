package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/plugins/pluginui"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Tab metrics (thinkly-fast app_tabs_menu.rs / app_tabs.rs).
const (
	tabAnimMs    = 100
	tabBasisW    = 220
	tabMinW      = 120
	tabEdgeFadeW = 18
	tabListMenuW = 300
	tabMaxW      = 220
	tabCloseSlot = 18
	// 只有选中的标签为常驻的关闭按钮多占一块宽度；其余标签左右留白对称，
	// 悬停时文字尾部淡出，关闭按钮浮在上面，宽度不变。
	tabActiveExtraW     = theme.Space6 + tabCloseSlot + theme.Space6 - theme.Space10
	tabNaturalMinW      = 56 // 两三个字的短标签，悬停时也要留得下字
	tabTailFadeW        = 20
	singleTabMaxW       = 240
	tabPillH            = 28
	tabStripGap         = 6
	tabDragSpacerW      = 16
	tabGhostMinW        = 96
	tabGhostMaxW        = 180
	tabGhostDefaultExtW = 124
	tabGhostHysteresis  = 8
)

var tabFileDropOptions = transfer.DropOptions{
	Formats:    []transfer.Format{transfer.FileList},
	Operations: transfer.Copy,
}

// tabBarDragPayload unifies sidebar note drags and tab-reorder drags on a
// single ui.DragOver / ui.Drop registration because mygo stores one accepts
// predicate per element.
type tabBarDragPayload interface {
	tabBarDragInfo() (paths []string, isTab bool)
}

func (d treeDragItem) tabBarDragInfo() ([]string, bool) {
	if len(d.FilePaths) > 0 {
		return d.FilePaths, false
	}
	if d.IsDir || d.Path == "" {
		return nil, false
	}
	return []string{d.Path}, false
}

func (d tabDragItem) tabBarDragInfo() ([]string, bool) {
	if d.Path == "" {
		return nil, true
	}
	return []string{d.Path}, true
}

// tabTextWidth measures with the chrome's font features, which widen some
// glyphs (a capital I): without them a title that fits would be cut.
func tabTextWidth(c *ui.Context, s string) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: s, Size: theme.FontSmall, Weight: theme.WeightRegular,
		Features: strings.Join(theme.UIFontFeatures(), ",")})
	return w
}

func ghostPillWidth(c *ui.Context, label string, external bool) float32 {
	if external && label == "" {
		return tabGhostDefaultExtW
	}
	w := tabTextWidth(c, label)
	w += 2*theme.Space10 + theme.IconInline + theme.Space6 + 4
	return min(max(w, tabGhostMinW), tabGhostMaxW)
}

func shouldShowGhostSlot(p TitlebarProps, m *TabMenuState) bool {
	if m == nil || !m.GhostActive {
		return false
	}
	if m.GhostSourcePath != "" {
		if srcIdx := slices.Index(p.Tabs, m.GhostSourcePath); srcIdx >= 0 {
			if m.GhostIndex == srcIdx || m.GhostIndex == srcIdx+1 {
				return false
			}
		}
	}
	return true
}

func recordTabGhostMid(m *TabMenuState, ix, total int, r ui.Rect) {
	if m == nil || m.GhostActive || r.W <= 0 || ix < 0 || ix >= total {
		return
	}
	if len(m.ghostTabMids) != total {
		m.ghostTabMids = make([]float32, total)
	}
	m.ghostTabMids[ix] = r.X + r.W*0.5
}

func computeTabInsertIndex(m *TabMenuState, tabCount int, winX float32) int {
	if tabCount <= 0 {
		return 0
	}
	if m == nil || len(m.ghostTabMids) != tabCount {
		return tabCount
	}
	if m.GhostActive && m.GhostIndex >= 0 && m.GhostIndex <= tabCount {
		keep := true
		if m.GhostIndex > 0 && winX < m.ghostTabMids[m.GhostIndex-1]-tabGhostHysteresis {
			keep = false
		}
		if m.GhostIndex < tabCount && winX > m.ghostTabMids[m.GhostIndex]+tabGhostHysteresis {
			keep = false
		}
		if keep {
			return m.GhostIndex
		}
	}
	for i, mid := range m.ghostTabMids {
		if winX < mid {
			return i
		}
	}
	return tabCount
}

func handleTitlebarTabDrop(c *ui.Context, p TitlebarProps, containerEl ui.Element) bool {
	m := p.MenuState
	if p.InSettings || p.AIImmersive {
		m.ClearGhost()
		return false
	}

	b := containerEl.Bounds()
	// 只在拖拽悬停/放下时才读指针：PointerPosition 会让鼠标在顶栏上每动一下都整窗重建。
	resolveInsertIdx := func(overNow bool) int {
		px, _, hasPos := containerEl.PointerPosition()
		winX := b.X + b.W
		// External OS drags update rt.pointerX/Y without always setting rt.pointerIn,
		// so accept local px within bounds whenever a drag is confirmed over containerEl.
		if hasPos || (overNow && b.W > 0 && px >= 0 && px <= b.W) {
			winX = b.X + px
			if m != nil {
				m.ghostLastHitX = winX
				m.ghostHasHitX = true
			}
		} else if m != nil && m.ghostHasHitX {
			winX = m.ghostLastHitX
		}
		return computeTabInsertIndex(m, len(p.Tabs), winX)
	}

	activeOver := false

	// 1 & 2. Unified in-app drag-in: sidebar note(s) (treeDragItem) + tab reorder (tabDragItem).
	if p.OnDropNoteToTab != nil || (len(p.Tabs) > 1 && p.OnReorderTab != nil) {
		if dragged, over := ui.DragOver[tabBarDragPayload](containerEl); over && dragged != nil {
			paths, isTab := dragged.tabBarDragInfo()
			if len(paths) > 0 && ((!isTab && p.OnDropNoteToTab != nil) || (isTab && len(p.Tabs) > 1 && p.OnReorderTab != nil)) {
				path := paths[0]
				insertIdx := resolveInsertIdx(true)
				activeOver = true
				if m != nil {
					label := tabTitle(path)
					if len(paths) > 1 {
						label = fmt.Sprintf("%s +%d", label, len(paths)-1)
					}
					ext := isTab && isExternalFile(path, p.NotebookPath)
					m.GhostActive = true
					m.GhostIndex = insertIdx
					m.GhostLabel = label
					m.GhostExternal = ext
					m.GhostSourcePath = path
					m.GhostWidth = ghostPillWidth(c, label, ext)
				}
			}
		}
		if dropped, ok := ui.Drop[tabBarDragPayload](containerEl); ok && dropped != nil {
			insertIdx := resolveInsertIdx(false)
			paths, isTab := dropped.tabBarDragInfo()
			m.ClearGhost()
			if len(paths) > 0 {
				if !isTab && p.OnDropNoteToTab != nil {
					for i, fp := range paths {
						p.OnDropNoteToTab(fp, insertIdx+i)
					}
				} else if isTab && len(p.Tabs) > 1 && p.OnReorderTab != nil {
					path := paths[0]
					srcIdx := slices.Index(p.Tabs, path)
					if srcIdx >= 0 && insertIdx != srcIdx && insertIdx != srcIdx+1 {
						if insertIdx <= 0 {
							if p.Tabs[0] != path {
								p.OnReorderTab(path, p.Tabs[0], false)
							}
						} else {
							targetIdx := min(insertIdx-1, len(p.Tabs)-1)
							if p.Tabs[targetIdx] != path {
								p.OnReorderTab(path, p.Tabs[targetIdx], true)
							}
						}
					}
				}
			}
			return false
		}
	}

	// 3. External OS file drag-in (e.g. Finder).
	if p.AcceptsFileDrop && p.OnDropFilesToTab != nil {
		if _, over := ui.DataDragOver(containerEl, tabFileDropOptions); over {
			insertIdx := resolveInsertIdx(true)
			activeOver = true
			if m != nil {
				label := theme.Tr("松手打开标签", "Drop to open")
				m.GhostActive = true
				m.GhostIndex = insertIdx
				m.GhostLabel = label
				m.GhostExternal = true
				m.GhostSourcePath = ""
				m.GhostWidth = ghostPillWidth(c, label, true)
			}
		}
		if dropped, ok := ui.DropData(containerEl, tabFileDropOptions); ok {
			insertIdx := resolveInsertIdx(false)
			m.ClearGhost()
			if paths, err := dropped.Data.Files(); err == nil && len(paths) > 0 {
				p.OnDropFilesToTab(paths, insertIdx)
			}
			return false
		}
	}

	if !activeOver {
		m.ClearGhost()
		return false
	}
	return m != nil && m.GhostActive
}

func renderTabGhostPill(c *ui.Context, p TitlebarProps, m *TabMenuState) {
	if m == nil || !m.GhostActive {
		return
	}
	pal := theme.Ocean()
	w := m.GhostWidth
	if w <= 0 {
		w = tabGhostDefaultExtW
	}
	radius := theme.RadiusMD
	if theme.GlassShellEnabled() {
		radius = theme.RadiusPill
	}
	c.Key("tab-ghost-slot")
	ghost := ui.Row(c).Width(w).Height(tabPillH).Shrink(0).
		PaddingX(theme.Space10).Gap(theme.Space6).
		Radius(radius).AlignItems(ui.Center).Justify(ui.Start).Clip().
		Background(pal.Accent.Alpha(0.11)).
		Border(1, pal.Accent.Alpha(0.65)).
		Transition(tabTransition())
	ghost.Children(func() {
		icon := icons.FileIconOrDefault(filepath.Base(m.GhostSourcePath))
		if m.GhostExternal {
			icon = icons.LinkOpen
		}
		icons.DrawAnimated(c, icon, theme.IconInline, pal.DuoIconColors(pal.Accent), false)
		tabLabel(c, m.GhostLabel, pal.Accent)
	})
}

// tabTransition is the short open/close/reflow motion of a multi-tab pill.
func tabTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &blockui.SpringPanel,
		ExitDuration: tabAnimMs * time.Millisecond,
		ExitEase:     ui.CubicBezier(0.22, 1, 0.36, 1),
		Position:     true,
		Enter:        &ui.Motion{Collapse: true, Opacity: 0},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0},
	}
}

// tabTailMask fades a pill's text out where its close button (or dirty dot)
// shows; k is how far the button has come in.
func tabTailMask(w, k float32) ui.LinearGradient {
	end := max(w-theme.Space6-tabCloseSlot-theme.Space2, 1)
	start := max(end-min(tabTailFadeW, (end-theme.Space10)*0.6), 0)
	return theme.TailFadeMaskX(w, start, end, 1-k)
}

// multiTabStripChrome is the tab cell width that is not pills: padding, gaps,
// the active pill's close button, the new-tab button and the drag spacer.
func multiTabStripChrome(n int) float32 {
	gaps := float32(n-1)*tabStripGap + tabActiveExtraW
	if theme.GlassShellEnabled() {
		return gaps + 2*theme.Space4 + theme.GlassCapsuleBtnSize + theme.Space2
	}
	// Solid chrome has 4 px padding on each side and 4 px gaps
	// between the strip, the new-tab button and the drag spacer.
	return gaps + 4*theme.Space4 + theme.ChromeBoxSize + tabDragSpacerW
}

func titlebarTabCustomIcon(p TitlebarProps, path string) (plugins.ResolvedFileIcon, bool) {
	if len(p.FileIcons) == 0 || isExternalFile(path, p.NotebookPath) {
		return plugins.ResolvedFileIcon{}, false
	}
	rel := sidebarRelPath(p.NotebookPath, path)
	if rel == "" {
		return plugins.ResolvedFileIcon{}, false
	}
	ic, ok := p.FileIcons[rel]
	return ic, ok
}

type tabIconChange struct {
	index                        int
	fromWidth, toWidth, fromIcon float32
}

// Measure a strip only when its geometry changes. Both the header and
// the scroll view use it, including during every frame of a tab switch.
type tabStripMetrics struct {
	iconStart, iconFrame time.Time
	changes              []tabIconChange
	tabs                 []tabMetric
	sorted               []float32
	notebook             string
	lang                 model.LanguageMode
	font                 uint64
	glass                bool
}

type tabMetric struct {
	path, title, suffix, iconKey         string
	external, hasIcon, hasBadge, hasPlan bool
	width, iconSpace                     float32
}

func (t *tabMetric) decorations(p *TitlebarProps) (icon, badge, plan bool) {
	if t.iconKey != "" {
		_, icon = p.FileIcons[t.iconKey]
	}
	return icon,
		p.CollabBadge != nil && p.CollabBadge(t.path) != collabBadgeNone,
		p.PlanPending != nil && p.PlanPending(t.path)
}

func (m *tabStripMetrics) matches(p *TitlebarProps) bool {
	if m == nil || len(m.tabs) != len(p.Tabs) || m.notebook != p.NotebookPath ||
		m.glass != theme.GlassShellEnabled() || m.lang != theme.Language() || m.font != theme.FontEpoch() {
		return false
	}
	for i, path := range p.Tabs {
		t := &m.tabs[i]
		if path != t.path {
			return false
		}
		// An icon can move to a different file without the map changing size.
		if icon, badge, plan := t.decorations(p); icon != t.hasIcon || badge != t.hasBadge || plan != t.hasPlan {
			return false
		}
	}
	return true
}

// Interpolate the measured space, including the gap. Moving just the pill
// would leave the capsule, new-tab button and overflow threshold jumping.
func (m *tabStripMetrics) stepIcons(c *ui.Context) {
	if len(m.changes) == 0 {
		return
	}
	if m.iconFrame == c.Now() {
		c.AnimationFrame()
		return
	}
	m.iconFrame = c.Now()
	progress := blockui.ArrivalOpacity(m.iconFrame.Sub(m.iconStart))
	if c.Instant() || c.Preferences().ReduceMotion {
		progress = 1
	}
	for _, change := range m.changes {
		t := &m.tabs[change.index]
		target := float32(0)
		if t.hasIcon {
			target = 1
		}
		t.width = change.fromWidth + (change.toWidth-change.fromWidth)*progress
		t.iconSpace = change.fromIcon + (target-change.fromIcon)*progress
	}
	for i := range m.tabs {
		m.sorted[i] = m.tabs[i].width
	}
	slices.Sort(m.sorted)
	if progress < 1 {
		c.AnimationFrame()
	} else {
		m.changes = nil
	}
}

func measureTabStrip(c *ui.Context, p TitlebarProps) *tabStripMetrics {
	var prev *tabStripMetrics
	if p.MenuState != nil {
		prev = p.MenuState.tabMetrics
		if prev.matches(&p) {
			prev.stepIcons(c)
			return prev
		}
	}
	m := &tabStripMetrics{
		tabs: make([]tabMetric, len(p.Tabs)), sorted: make([]float32, len(p.Tabs)),
		notebook: p.NotebookPath, glass: theme.GlassShellEnabled(), lang: theme.Language(), font: theme.FontEpoch(),
	}
	dirSuffixes := tabDirSuffixes(p.Tabs)
	for i, path := range p.Tabs {
		t := &m.tabs[i]
		t.path, t.title, t.suffix = path, tabTitle(path), dirSuffixes[path]
		t.external = isExternalFile(path, p.NotebookPath)
		if !t.external {
			t.iconKey = sidebarRelPath(p.NotebookPath, path)
		}
		t.hasIcon, t.hasBadge, t.hasPlan = t.decorations(&p)
		w := tabTextWidth(c, t.title)
		w += 2*theme.Space10 + 1
		if t.suffix != "" {
			sw := tabTextWidth(c, t.suffix)
			w += theme.Space6 + sw
		}
		if t.external {
			// Reserve the wider active layout even for inactive external files.
			w += theme.HeightMicro + theme.Space4 + theme.Space6 - theme.Space10
		} else if t.hasIcon {
			w += theme.IconInline + theme.Space6
		}
		if t.hasBadge {
			w += theme.IconMicro + theme.Space6
		}
		if t.hasPlan {
			w += theme.Space6 + theme.Space6
		}
		if !m.glass {
			w = min(w, tabMaxW)
		}
		w = max(w, tabNaturalMinW)
		t.width, m.sorted[i] = w, w
		if t.hasIcon {
			t.iconSpace = 1
		}
		if prev != nil && prev.notebook == m.notebook && i < len(prev.tabs) && prev.tabs[i].path == path {
			old := prev.tabs[i]
			if old.iconSpace != t.iconSpace {
				m.iconStart = c.Now()
				m.changes = append(m.changes, tabIconChange{i, old.width, w, old.iconSpace})
			}
		}
	}
	if len(m.changes) != 0 {
		m.stepIcons(c)
	} else {
		slices.Sort(m.sorted)
	}
	if p.MenuState != nil {
		p.MenuState.tabMetrics = m
	}
	return m
}

func renderTabCollabBadge(c *ui.Context, state collabBadgeState) {
	if state == collabBadgeNone {
		return
	}
	pal := theme.Ocean()
	tint := pal.Accent
	if state == collabBadgePaused {
		tint = pal.Warning
	}
	icons.DrawStroke(c.Key("tab-collab-badge"), icons.Collab, theme.IconMicro, tint)
}

// A shared cap shrinks only long titles. Reuse the sorted widths for
// resize, drag previews, and the second pass when the list button appears.
func (m *tabStripMetrics) widthLimit(centerW, reserve float32) float32 {
	if len(m.sorted) == 0 {
		return 0
	}
	if centerW <= 0 {
		return m.sorted[len(m.sorted)-1]
	}
	avail := centerW - multiTabStripChrome(len(m.sorted)) - reserve
	for i, w := range m.sorted {
		rest := float32(len(m.sorted) - i)
		if w*rest > avail {
			return max(tabMinW, avail/rest)
		}
		avail -= w
	}
	return m.sorted[len(m.sorted)-1]
}

func tabLabel(c *ui.Context, label string, fg ui.Color) {
	blockui.FadeText(c, label).FontSize(theme.FontSmall).LineHeight(20.0 / theme.FontSmall).
		FontWeight(theme.WeightRegular).TextColor(fg).Shrink(1).MinWidth(0)
}

func tabDirtyDot(c *ui.Context) ui.Element {
	return ui.Box(c).Size(6, 6).Shrink(0).Radius(theme.RadiusPill).Background(theme.Ocean().Accent)
}

func renderTabPlanDot(c *ui.Context) {
	dot := ui.Box(c.Key("tab-plan-dot")).Size(theme.Space6, theme.Space6).Shrink(0).Radius(theme.RadiusPill).Background(theme.Ocean().Accent)
	blockui.Tooltip(c, dot, theme.Tr("AI 待审阅修改", "Pending AI edit"))
}

// Track the list button against the space lost by the strip, rather than
// starting a second timed animation after the toolbar has moved.
type tabListMotion struct {
	start, end, from float32
}

func (m *TabMenuState) tabListProgress(strip ui.Element, centerW float32, count int) float32 {
	if count > 1 && !m.TabListOpen && centerW > 0 {
		if m.railMeasuring {
			return m.tabListT
		}
		if m.railRemaining != 0 {
			if !m.tabsOverflow {
				m.listMotion = tabListMotion{}
				return strip.Jump("capsule-morph", 0)
			}
			// Once the pills are at their minima, tabsFitW is their width
			// without the list button. Stop as soon as they fit again.
			lost := m.tabsFitW - centerW
			end := max(0, lost+m.railRemaining)
			if end <= 0.5 {
				end = 0
			}
			a := &m.listMotion
			if a.start == a.end || end-a.end > 0.5 || end-a.end < -0.5 {
				// A reversal keeps the visible fraction, even when a third
				// document with a different tool width interrupts the move.
				*a = tabListMotion{start: lost, end: end, from: m.tabListT}
				if m.tabListT == 0 && end > 0 {
					a.start = 0
				}
			}
			if a.end != a.start {
				t := smoothStep((lost - a.start) / (a.end - a.start))
				target := float32(0)
				if a.end > 0 {
					target = 1
				}
				return strip.Jump("capsule-morph", a.from+(target-a.from)*t)
			}
		}
	}
	m.listMotion = tabListMotion{}
	return blockui.CapsuleMorphTo(strip, count > 1 && (m.tabsOverflow || m.TabListOpen))
}

// renderTabStrip lays out the pills; past their tabMinW minimum the strip scrolls.
func renderTabStrip(c *ui.Context, p TitlebarProps, centerW, availW float32, viewportResized bool) {
	// Pills are sized from the last frame's cell width: ask for one more
	// frame whenever it changed so they settle on the current one. A cell
	// with no width yet asks once (tabCenterW -1), never every frame.
	cellChanged := false
	if m := p.MenuState; m != nil {
		cellChanged = centerW > 0 && centerW != m.tabCenterW
		switch {
		case centerW > 0 && centerW != m.tabCenterW:
			m.tabCenterW = centerW
			c.After(16 * time.Millisecond)
		case centerW <= 0 && m.tabCenterW >= 0:
			m.tabCenterW = -1
			c.After(16 * time.Millisecond)
		}
	}
	showGhost := shouldShowGhostSlot(p, p.MenuState)
	ghostReserveW := float32(0)
	if showGhost && p.MenuState != nil {
		gw := p.MenuState.GhostWidth
		if gw <= 0 {
			gw = tabGhostDefaultExtW
		}
		ghostReserveW = gw + tabStripGap
	}
	c.Key("titlebar-tab-strip")
	strip := ui.ScrollHorizontal(c).FillHeight().Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(tabStripGap).Scrollbars(false)
	listMoving := false
	metrics := measureTabStrip(c, p)
	limit := metrics.widthLimit(centerW, ghostReserveW)
	if m := p.MenuState; m != nil {
		used := multiTabStripChrome(len(metrics.tabs)) + ghostReserveW
		for i := range metrics.tabs {
			used += min(metrics.tabs[i].width, limit)
		}
		m.tabsOverflow = len(p.Tabs) > 1 && centerW > 0 && used > centerW+0.5
		m.tabsFitW = used
		// The list button eases in and out, and the pills yield to it in step.
		m.tabListT = m.tabListProgress(strip, centerW, len(p.Tabs))
		listMoving = m.tabListT > 0 && m.tabListT < 1
		if m.tabListT > 0 {
			size, gap := titlebarButtonMetrics()
			limit = metrics.widthLimit(centerW, ghostReserveW+(size+gap)*m.tabListT)
		}
	}
	var middleClosePath string
	shouldReveal := false
	if p.MenuState != nil {
		scroll := &p.MenuState.TabScroll
		strip.TrackScroll(scroll)
		// Prefer scrolling the open note. Horizontal swipes and Shift+wheel
		// still reach the tab strip, as does a wheel without a scrollable note.
		svc := c.Services()
		strip.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.DX != 0 || ev.DY == 0 || scroll.MaxX <= 0.5 {
				return false
			}
			if p.OnDocumentScroll != nil && p.OnDocumentScroll(ev) {
				return true
			}
			scroll.X = min(max(scroll.X+ev.DY, 0), scroll.MaxX)
			svc.Invalidate()
			return true
		})
		if mask, ok := theme.ScrollEdgeMaskX(scroll.X > 0.5, scroll.MaxX > 0.5 && scroll.X < scroll.MaxX-0.5, strip.Bounds().W, min(tabEdgeFadeW, scroll.MaxX)); ok {
			strip.MaskLinearGradient(mask)
		}
		if p.MenuState.MiddleClosePath != "" {
			middleClosePath = p.MenuState.MiddleClosePath
			p.MenuState.MiddleClosePath = ""
		}
		postResizeReveal := p.MenuState.revealActiveTab && !viewportResized
		if postResizeReveal {
			p.MenuState.revealActiveTab = false
		}
		// Changing only the selection cannot move a strip that already fits.
		canScroll := p.MenuState.tabsOverflow || scroll.MaxX > 0.5
		shouldReveal = cellChanged || listMoving || postResizeReveal || p.MenuState.LastTabCount != len(p.Tabs) ||
			(canScroll && p.MenuState.LastActiveTab != p.ActiveTab)
		// Pill bounds lag a frame and a new pill still grows in: keep nudging
		// for a short while instead of scrolling once from stale geometry.
		if shouldReveal {
			p.MenuState.tabRevealUntil = c.Now().Add(180 * time.Millisecond)
			p.MenuState.tabRevealTarget = -1
		}
		shouldReveal = c.Now().Before(p.MenuState.tabRevealUntil)
		if shouldReveal {
			c.After(16 * time.Millisecond)
		}
		p.MenuState.tabStripRect = strip.Bounds()
		p.MenuState.activeTabRect = ui.Rect{}
	}
	blockui.Probe(strip, "titlebar-tab-strip")
	strip.Children(func() {
		if len(p.Tabs) == 1 {
			if showGhost && p.MenuState.GhostIndex <= 0 {
				renderTabGhostPill(c, p, p.MenuState)
			}
			renderSingleTab(c, p, &metrics.tabs[0], centerW, availW)
			if showGhost && p.MenuState.GhostIndex >= 1 {
				renderTabGhostPill(c, p, p.MenuState)
			}
			return
		}
		for ix := range metrics.tabs {
			if showGhost && p.MenuState.GhostIndex == ix {
				renderTabGhostPill(c, p, p.MenuState)
			}
			renderMultiTab(c, p, ix, &metrics.tabs[ix], limit, shouldReveal, !cellChanged && !listMoving && !viewportResized, middleClosePath)
		}
		if showGhost && p.MenuState.GhostIndex >= len(p.Tabs) {
			renderTabGhostPill(c, p, p.MenuState)
		}
	})
	if p.MenuState != nil {
		p.MenuState.LastActiveTab = p.ActiveTab
		p.MenuState.LastTabCount = len(p.Tabs)
	}
}

func tabTitle(path string) string {
	if label := noteDisplayTitle(path, false); label != "" {
		return label
	}
	return theme.Tr("未命名", "Untitled")
}

// renderTitlebarNotebookIcon draws the active notebook's custom icon (or monogram
// badge) in the titlebar breadcrumb / zero-tab header, and makes it clickable when
// the custom icon picker is active.
func renderTitlebarNotebookIcon(c *ui.Context, p TitlebarProps, nbTitle string, rowEl ui.Element) {
	pal := theme.Ocean()
	drawGlyph := func(lineHot, accentHot bool) {
		if p.NotebookIcon != nil {
			lineCol := pal.TextSecondary
			if lineHot {
				lineCol = pal.Text
			}
			ic := pal.TintedDuoIconColors(theme.NormalizeIconTint(p.NotebookIcon.Tint), lineCol, false)
			drawAssignedFileIcon(c, *p.NotebookIcon, theme.IconRow, ic, accentHot)
			return
		}
		blockui.MonogramBadge(c, nbTitle)
	}
	if !p.NotebookIconPicker || p.OnClickNotebookIcon == nil {
		passiveFileIcon(c, func() { drawGlyph(true, false) })
		return
	}
	iconBtn := ui.ButtonBase(c.Key("titlebar-nb-icon")).
		Size(theme.IconButtonBox, theme.IconButtonBox).Shrink(0).Center().
		Radius(theme.RadiusSM).Cursor(ui.CursorPointer).FocusRing(false).
		Label(theme.Tr("更换图标", "Change Icon"))
	iHov := iconBtn.Hovered()
	iPrs := iconBtn.Pressed()
	active := p.NotebookIconPickerActive
	tileBG := ui.Transparent
	tileBD := ui.Transparent
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		switch {
		case active || iPrs:
			tileBG = g.CapsuleActiveBG
		case iHov:
			tileBG = g.CapsuleHoverBG
		}
	} else {
		switch {
		case active:
			tileBG, tileBD = pal.IconTileActive()
		case iHov || iPrs:
			tileBG = pal.SidebarIconTileHover()
		}
	}
	blockui.AnimateSurfaceColors(iconBtn, tileBG, tileBD, false)
	blockui.TactileButton(iconBtn, iHov || active, iPrs, false)
	if !active {
		blockui.RichTooltip(c, iconBtn, blockui.TooltipSpec{
			Placement: blockui.TooltipBelow,
			Rows:      []blockui.TooltipRow{{Trigger: theme.Tr("更换图标", "Change Icon")}},
		})
	}
	iconBtn.Children(func() {
		drawGlyph(true, iHov || iPrs || active)
	})
	blockui.Probe(iconBtn, "titlebar-nb-icon")
	iconRect := iconBtn.Bounds()
	rowRect := rowEl.Bounds()
	if active && p.OnUpdateNotebookIconBounds != nil && iconRect.W > 0 {
		p.OnUpdateNotebookIconBounds(iconRect, rowRect)
	}
	if iconBtn.Clicked() {
		p.OnClickNotebookIcon(iconRect, rowRect)
	}
}

func renderExtPathButton(c *ui.Context, p TitlebarProps, path string) {
	pal := theme.Ocean()
	open := p.MenuState != nil && p.MenuState.ExtPathMenuOpen && p.MenuState.ExtPathMenuPath == path
	btn := ui.ButtonBase(c.Key("tab-ext-path:"+path)).
		Size(22, 22).Shrink(0).Center().Radius(theme.RadiusPill).
		Cursor(ui.CursorPointer).FocusRing(false).
		Label(theme.Tr("文件位置", "File Location"))
	if p.MenuState != nil {
		btn.Bind(&p.MenuState.ExtPathTrigger)
	}
	hovered := btn.Hovered()
	pressed := btn.Pressed()
	bg := ui.Transparent
	fg := pal.TextSecondary
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		switch {
		case pressed || open:
			bg = g.CapsuleActiveBG
			fg = pal.Text
		case hovered:
			bg = g.CapsuleHoverBG
			fg = pal.Text
		}
	} else {
		switch {
		case pressed || open:
			bg = pal.Selected
			fg = pal.Text
		case hovered:
			bg = pal.Hover
			fg = pal.Text
		}
	}
	blockui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	blockui.TactileButton(btn, hovered || open, pressed, false)
	if !open {
		blockui.RichTooltip(c, btn, blockui.TooltipSpec{
			Placement: blockui.TooltipBelow,
			Rows:      []blockui.TooltipRow{{Trigger: theme.Tr("文件位置", "File Location")}},
		})
	}
	btn.Children(func() {
		icons.DrawAnimated(c, icons.FolderReveal, theme.IconInline, pal.DuoIconColors(fg), hovered || pressed || open)
	})
	blockui.Probe(btn, "tab-ext-path")
	b := btn.Bounds()
	if open && p.MenuState != nil && b.W > 0 {
		p.MenuState.ExtPathMenuAnchor = b
	}
	if btn.Clicked() && p.MenuState != nil {
		if open {
			p.MenuState.Close()
		} else {
			p.MenuState.Close()
			p.MenuState.ExtPathMenuOpen = true
			p.MenuState.ExtPathMenuPath = path
			p.MenuState.ExtPathMenuAnchor = b
			p.MenuState.MenuTrigger = &p.MenuState.ExtPathTrigger
		}
	}
}

func renderTabIconSlot(c *ui.Context, p TitlebarProps, tab *tabMetric, fg ui.Color, lit bool) {
	t := tab.iconSpace
	if t <= 0 && !tab.hasIcon {
		return
	}
	slot := ui.Row(c.Key("tab-icon")).Shrink(0).Height(theme.IconInline).Width(theme.IconInline * t)
	if t < 1 {
		slot.Margin(0, -theme.Space6*(1-t), 0, 0).ClipX().Opacity(t)
	}
	if tab.hasIcon {
		icon := p.FileIcons[tab.iconKey]
		slot.Children(func() {
			drawAssignedFileIcon(c, icon, theme.IconInline, theme.Ocean().TintedDuoIconColors(theme.NormalizeIconTint(icon.Tint), fg, false), lit)
		})
	}
}

// renderSingleTab renders the notebook badge + breadcrumb + active page title on the drag area.
// In narrow windows or tight center cells, the notebook prefix collapses so the filename stays readable.
func renderSingleTab(c *ui.Context, p TitlebarProps, tab *tabMetric, centerW, availW float32) {
	path := tab.path
	pal := theme.Ocean()
	vpW, _ := c.Size()
	dirty := p.IsDirty != nil && p.IsDirty(path)
	external := isExternalFile(path, p.NotebookPath)
	compactCrumb := isNarrowTitlebar(vpW, availW) || (centerW > 0 && centerW < 240)
	nbTitle := ""
	if !external && p.NotebookPath != "" {
		nbTitle = noteDisplayTitle(p.NotebookPath, true)
	}

	title := tabTitle(path)
	if theme.GlassShellEnabled() {
		padX, iconGap := theme.Space10, theme.Space6
		if compactCrumb {
			padX, iconGap = theme.Space6, theme.Space4
		}
		c.Key("tab:" + path)
		pill := ui.Row(c).Height(tabPillH).MinWidth(0).Shrink(1).
			PaddingX(padX).Gap(iconGap).Radius(theme.RadiusPill).
			AlignItems(ui.Center).Clip().DragWindow().
			Role(ui.RoleTab).AccessSelected(true).Label(title)
		labelColor := pal.Text
		if p.TitleScrolledPast {
			g := pal.Glass(false)
			pill.Background(g.CapsuleActiveBG)
			if g.CapsuleActiveHighlight.A > 0 {
				pill.InsetShadow(0, 1, 0, 0, g.CapsuleActiveHighlight)
			}
			if g.CapsuleActiveBorder.A > 0 {
				pill.Border(0.5, g.CapsuleActiveBorder)
			}
			labelColor = g.CapsuleActiveFG
		}
		if centerW > 0 {
			pill.MaxWidth(max(centerW-2*theme.Space4, 1))
		}
		if !external && nbTitle != "" {
			blockui.RichTooltip(c, pill, blockui.TooltipSpec{
				Rows: []blockui.TooltipRow{
					{Trigger: nbTitle + " / " + title},
				},
			})
		}
		pill.Children(func() {
			if external {
				renderExtPathButton(c, p, path)
			} else if customIcon, ok := titlebarTabCustomIcon(p, path); ok {
				drawAssignedFileIcon(c, customIcon, theme.IconInline,
					pal.TintedDuoIconColors(theme.NormalizeIconTint(customIcon.Tint), labelColor, false), pill.Hovered() || pill.Pressed())
			} else {
				icons.DrawAnimated(c, icons.FileIconOrDefault(filepath.Base(path)), theme.IconInline, pal.DuoIconColors(pal.TextSecondary), false)
			}
			blockui.FadeText(c.Key("tab-title"), title).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightControl).TextColor(labelColor).Shrink(1).MinWidth(0)
			if p.CollabBadge != nil {
				renderTabCollabBadge(c, p.CollabBadge(path))
			}
			if p.PlanPending != nil && p.PlanPending(path) {
				renderTabPlanDot(c)
			} else if dirty {
				tabDirtyDot(c)
			}
		})
		recordTabGhostMid(p.MenuState, 0, 1, pill.Bounds())
		if p.OnFocusNoteTitle != nil && pill.WindowDoubleClicked() {
			p.OnFocusNoteTitle()
		}
		if blockui.IsProbeEnabled() {
			pill.DrawOver(func(_ *ui.Painter, r ui.Rect) {
				blockui.RecordBounds("tab-0", r)
				blockui.RecordBounds("tab:"+path, r)
			})
		}
		return
	}

	if nbTitle != "" && !compactCrumb {
		c.Key("titlebar-nb-crumb")
		crumb := ui.Row(c).Height(tabPillH).PaddingX(6).Gap(5).Shrink(0).
			AlignItems(ui.Center).DragWindow()
		crumb.Children(func() {
			renderTitlebarNotebookIcon(c, p, nbTitle, crumb)
			blockui.FadeText(c, nbTitle).FontSize(theme.FontBody).LineHeight(20.0 / theme.FontBody).
				TextColor(pal.TextSecondary).MaxWidth(120).Shrink(0)
		})
		blockui.Probe(crumb, "titlebar-nb-crumb")
		ui.Text(c, "/").FontSize(theme.FontBody).TextColor(pal.Placeholder).SingleLine().Shrink(0)
	}

	c.Key("tab:" + path)
	pill := ui.Row(c).Height(tabPillH).MinWidth(0).MaxWidth(singleTabMaxW).Shrink(1).
		Padding(0, 8, 0, 6).Gap(theme.Space6).Radius(theme.RadiusMD).AlignItems(ui.Center).Clip().DragWindow().
		Role(ui.RoleTab).AccessSelected(true).Label(title)
	labelWeight := theme.WeightRegular
	if p.TitleScrolledPast {
		pill.Background(pal.Paper).Border(1, pal.Hairline)
		labelWeight = theme.WeightControl
	}
	if !external && compactCrumb && nbTitle != "" {
		blockui.RichTooltip(c, pill, blockui.TooltipSpec{
			Rows: []blockui.TooltipRow{
				{Trigger: nbTitle + " / " + title},
			},
		})
	}
	pill.Children(func() {
		if external {
			renderExtPathButton(c, p, path)
		} else {
			renderTabIconSlot(c, p, tab, pal.Text, pill.Hovered() || pill.Pressed())
		}
		blockui.FadeText(c.Key("tab-title"), title).FontSize(theme.FontSmall).LineHeight(20.0 / theme.FontSmall).
			FontWeight(labelWeight).TextColor(pal.Text).Shrink(1).MinWidth(0)
		if p.CollabBadge != nil {
			renderTabCollabBadge(c, p.CollabBadge(path))
		}
		if p.PlanPending != nil && p.PlanPending(path) {
			renderTabPlanDot(c)
		} else if dirty {
			tabDirtyDot(c)
		}
	})
	recordTabGhostMid(p.MenuState, 0, 1, pill.Bounds())
	if p.OnFocusNoteTitle != nil && pill.WindowDoubleClicked() {
		p.OnFocusNoteTitle()
	}
	if blockui.IsProbeEnabled() {
		pill.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			blockui.RecordBounds("tab-0", r)
			blockui.RecordBounds("tab:"+path, r)
		})
	}
}

func renderMultiTab(c *ui.Context, p TitlebarProps, ix int, tab *tabMetric, limit float32, shouldReveal, animateWidth bool, middleClosePath string) {
	pal := theme.Ocean()
	path, label, dirSuffix, external := tab.path, tab.title, tab.suffix, tab.external
	tabW := min(tab.width, limit)
	truncated := tabW < tab.width-0.5
	active := path == p.ActiveTab
	if active {
		tabW += tabActiveExtraW
	}
	dirty := p.IsDirty != nil && p.IsDirty(path)
	a11yLabel := label
	if dirSuffix != "" {
		a11yLabel = label + ", " + dirSuffix
	}
	pillPadL := float32(0)
	if active && external {
		pillPadL = theme.Space4
	}
	// The pill taking or losing its close button grows in step with its
	// neighbours moving; a resized strip follows at once.
	motion := tabTransition()
	motion.Width = true
	c.Key("tab:" + path)
	pill := ui.Row(c).Width(tabW).Shrink(0).Height(tabPillH).Padding(0, 0, 0, pillPadL).Gap(theme.Space6).
		Radius(theme.RadiusMD).AlignItems(ui.Center).Justify(ui.Start).Clip()
	if !p.StartupReveal {
		if !animateWidth || (p.MenuState != nil && p.MenuState.tabMetrics.iconFrame == c.Now()) {
			// The toolbar or icon already drives both size and position. A
			// second position spring would let widening pills overlap.
			motion = ui.ElementTransition{Duration: -1}
		}
		pill.Transition(motion)
	}
	showPathTip := (external && !active) || (!external && dirSuffix != "")
	if (showPathTip || truncated) && (p.MenuState == nil || !p.MenuState.anyOpen()) {
		tip := label
		if showPathTip {
			tip = theme.DisplayFolderPath(path)
		}
		blockui.RichTooltip(c, pill, blockui.TooltipSpec{
			Placement: blockui.TooltipBelow,
			Rows:      []blockui.TooltipRow{{Trigger: tip}},
		})
	}
	if menu := p.MenuState; menu != nil {
		pill.ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerDown && ev.Button == 2 {
				menu.MiddleClosePath = path
			}
		})
	}

	recordTabGhostMid(p.MenuState, ix, len(p.Tabs), pill.Bounds())
	isDraggingSelf := p.MenuState != nil && p.MenuState.GhostActive && p.MenuState.GhostSourcePath == path
	if isDraggingSelf {
		pill.Opacity(0.38)
	}

	hovered := pill.Hovered()
	tabCtxOpen := p.MenuState != nil && p.MenuState.TabMenuOpen && p.MenuState.TabMenuPath == path
	chrome := pal.ShellChrome()
	fg := pal.TextSecondary
	if theme.GlassShellEnabled() {
		g := pal.Glass(false)
		pill.Radius(theme.RadiusPill).Border(0.5, ui.Transparent)
		switch {
		case active:
			pill.Background(g.CapsuleActiveBG)
			if g.CapsuleActiveHighlight.A > 0 {
				pill.InsetShadow(0, 1, 0, 0, g.CapsuleActiveHighlight)
			}
			if g.CapsuleActiveBorder.A > 0 {
				pill.Border(0.5, g.CapsuleActiveBorder)
			}
			fg = g.CapsuleActiveFG
		case hovered || tabCtxOpen:
			pill.Background(g.CapsuleHoverBG)
			fg = pal.Text
		default:
			fg = pal.Text
		}
	} else {
		switch {
		case active:
			blockui.Elevate(pill.Background(pal.Paper), theme.ElevationCard)
			fg = pal.Text
		case hovered || tabCtxOpen:
			pill.Background(chrome.Hover)
			fg = pal.Text
		}
	}

	closeHover, closeClicked := false, false
	tailSlot := func(el ui.Element) ui.Element {
		return el.Absolute().Right(theme.Space6).Top((tabPillH-tabCloseSlot)/2).Size(tabCloseSlot, tabCloseSlot).Center()
	}
	closeBtn := func(opacity float32) {
		c.Key("tab-close:" + path)
		cb := tailSlot(ui.ButtonBase(c)).Opacity(opacity).Radius(theme.RadiusXS).
			Cursor(ui.CursorPointer).Label(fmt.Sprintf(theme.Tr("关闭标签页「%s」", "Close Tab %s"), label))
		if theme.GlassShellEnabled() {
			cb.Radius(theme.RadiusPill)
		}
		closeHover = cb.Hovered()
		closePress := cb.Pressed()
		ic := pal.DuoIconColors(pal.TextSecondary)
		cbBG := ui.Transparent
		if active {
			cbBG = chrome.Hover
		}
		if closeHover || closePress {
			cbBG = chrome.Hover
			if active {
				cbBG = pal.Selected
			}
			ic = pal.DuoIconColors(pal.Text)
		}
		blockui.AnimateSurfaceColors(cb, cbBG, ui.Transparent, false)
		blockui.TactileButton(cb, closeHover, closePress, false)
		cb.Children(func() { icons.DrawAnimated(c, icons.Close, theme.IconMicro, ic, closeHover || closePress) })
		if blockui.IsProbeEnabled() {
			id := fmt.Sprintf("tab-close-%d", ix)
			blockui.Probe(cb, id)
		}
		closeClicked = cb.Clicked()
	}

	// A pill cut off by the strip's edge keeps its whole title.
	clipped := false
	if m := p.MenuState; m != nil && m.tabStripRect.W > 0 {
		if b := pill.Bounds(); b.W > 0 {
			clipped = b.X < m.tabStripRect.X-0.5 || b.X+b.W > m.tabStripRect.X+m.tabStripRect.W+0.5
		}
	}
	// FocusWithin keeps the close button reachable via keyboard Tab on any tab.
	pointed := hovered || pill.FocusWithin()
	tailTarget := float32(0)
	if active || (!clipped && (pointed || dirty)) {
		tailTarget = 1
	}
	tail := min(max(pill.AnimateTo("tab-tail", tailTarget, blockui.FadeTail), 0), 1)

	var sel ui.Element
	pill.Children(func() {
		selPadL, selPadR := theme.Space10, theme.Space10
		if active {
			selPadR += tabActiveExtraW
		}
		if active && external {
			renderExtPathButton(c, p, path)
			selPadL = 0
		}
		sel = ui.ButtonBase(c.Key("tab-select:"+path)).Grow(1).MinWidth(0).FillHeight().Padding(0, selPadR, 0, selPadL).Gap(theme.Space6).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer).
			FocusRing(false).Role(ui.RoleTab).AccessSelected(active).Label(a11yLabel)
		if !active && tail > 0.01 {
			sel.MaskLinearGradient(tabTailMask(tabW, tail))
		}
		if p.OnReorderTab != nil {
			var gate *blockui.DragGate
			if p.MenuState != nil {
				gate = &p.MenuState.TabDragGate
			}
			gate.Attach(sel, path, tabDragItem{Path: path}, blockui.DefaultDragThreshold)
		}
		if tabCtxOpen {
			sel.Bind(&p.MenuState.TabCtxTrigger)
		}
		sel.Children(func() {
			if external && !active {
				icons.DrawAnimated(c, icons.LinkOpen, theme.IconMicro, pal.DuoIconColors(pal.MenuMuted), hovered || sel.Pressed())
			} else if !external {
				renderTabIconSlot(c, p, tab, fg, active || hovered || sel.Pressed())
			}
			tabLabel(c.Key("tab-title"), label, fg)
			if dirSuffix != "" {
				tabLabel(c.Key("tab-dir-suffix"), dirSuffix, pal.MenuMuted)
			}
			if p.CollabBadge != nil {
				renderTabCollabBadge(c, p.CollabBadge(path))
			}
			if tab.hasPlan {
				renderTabPlanDot(c)
			}
		})
		switch {
		case dirty && !pointed && tailTarget > 0:
			tailSlot(ui.Box(c)).Opacity(tail).Children(func() { tabDirtyDot(c) })
		case active || tail > 0.01:
			closeBtn(tail)
		}
	})
	if active && p.MenuState != nil {
		p.MenuState.activeTabRect = pill.Bounds()
		if shouldReveal {
			revealActiveTabPill(p.MenuState, p.MenuState.activeTabRect)
		}
	}
	if blockui.IsProbeEnabled() {
		pill.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			blockui.RecordBounds(fmt.Sprintf("tab-%d", ix), r)
			blockui.RecordBounds("tab:"+path, r)
		})
	}

	btn, pressing := sel.PressedButton()
	midTriggered := middleClosePath == path || (p.MenuState == nil && pressing && btn == 2)
	rightClicked := sel.RightClicked() || pill.RightClicked()
	switch {
	case closeClicked || midTriggered:
		if p.MenuState != nil {
			p.MenuState.Close()
		}
		if p.OnCloseTab != nil {
			p.OnCloseTab(path)
		}
	case rightClicked && p.MenuState != nil:
		b := pill.Bounds()
		tx, ty := b.X+8, b.Y+b.H+4
		if px, py, ok := pill.PointerPosition(); ok {
			tx, ty = b.X+px, b.Y+py
		}
		p.MenuState.Close()
		p.MenuState.TabMenuOpen = true
		p.MenuState.TabMenuIndex = ix
		p.MenuState.TabMenuPath = path
		p.MenuState.TabMenuX = tx
		p.MenuState.TabMenuY = ty
		p.MenuState.MenuTrigger = &p.MenuState.TabCtxTrigger
	case active && p.OnFocusNoteTitle != nil && sel.DoubleClicked() && !closeHover && !sel.Dragging():
		if p.MenuState != nil {
			p.MenuState.Close()
		}
		p.OnFocusNoteTitle()
	case ((pressing && btn == 0) || sel.Clicked()) && !closeHover && !active && !sel.Dragging():
		if p.MenuState != nil {
			p.MenuState.Close()
		}
		// thinkly-fast activates on mouse down; Clicked covers a press and
		// release landing in one frame.
		if p.OnSelectTab != nil {
			p.OnSelectTab(path)
		}
	}
}

// renderTabListButton is the "all tabs" trigger beside the new-tab button; it
// only shows while the pills overflow the strip, easing in and out by tabListT.
func renderTabListButton(c *ui.Context, p TitlebarProps) {
	m := p.MenuState
	if m == nil || len(p.Tabs) < 2 || m.tabListT <= 0 {
		return
	}
	opts := blockui.IconButtonOptions{
		ID:          "tab-list",
		Size:        theme.ChromeBoxSize,
		IconSize:    16,
		Active:      m.TabListOpen,
		ChromeHover: true,
	}
	if theme.GlassShellEnabled() {
		opts.Size, opts.IconSize, opts.Radius = theme.GlassCapsuleBtnSize, theme.IconAction, theme.RadiusPill
	}
	if !m.TabListOpen {
		opts.Tooltip = fmt.Sprintf(theme.Tr("全部标签页（%d）", "All Tabs (%d)"), len(p.Tabs))
	}
	slot := ui.Row(c.Key("tab-list-slot")).Shrink(0).AlignItems(ui.Center)
	if t := m.tabListT; t < 1 {
		// The row's gap before the slot grows with it as well.
		_, gap := titlebarButtonMetrics()
		slot.Width(opts.Size*t).Margin(0, 0, 0, -gap*(1-t)).ClipX().Opacity(smoothStep(t)).
			IgnoreInput(!m.TabListOpen)
	}
	var btn ui.Element
	slot.Children(func() { btn = blockui.IconButton(c, icons.ChevronDown, opts) })
	btn.Bind(&m.TabListTrigger)
	b := btn.Bounds()
	if m.TabListOpen && b.W > 0 {
		m.TabListAnchor = b
	}
	if btn.Clicked() {
		open := !m.TabListOpen
		m.Close()
		if open {
			m.TabListOpen = true
			m.TabListAnchor = b
			m.MenuTrigger = &m.TabListTrigger
			m.MenuCursor = slices.Index(p.Tabs, p.ActiveTab)
			m.MenuCursorID = "tab-list:" + p.ActiveTab
			m.tabListReveal = true
		}
	}
}

func buildTabListItems(p TitlebarProps) []blockui.MenuItemSpec {
	dirSuffixes := tabDirSuffixes(p.Tabs)
	extIcon := icons.LinkOpen
	items := make([]blockui.MenuItemSpec, 0, len(p.Tabs))
	for _, path := range p.Tabs {
		path := path
		it := blockui.MenuItemSpec{
			ID:       "tab-list:" + path,
			Label:    tabTitle(path),
			Hint:     dirSuffixes[path],
			HintFlex: true,
			Checked:  path == p.ActiveTab,
			OnClick: func() {
				p.MenuState.Close()
				if path != p.ActiveTab && p.OnSelectTab != nil {
					p.OnSelectTab(path)
				}
			},
		}
		if p.IsDirty != nil && p.IsDirty(path) {
			it.Shortcut = "●"
		}
		if isExternalFile(path, p.NotebookPath) {
			it.Icon = &extIcon
			if it.Hint == "" {
				it.Hint = theme.DisplayFolderPath(filepath.Dir(path))
			}
		} else if ci, ok := titlebarTabCustomIcon(p, path); ok {
			it.CustomIcon = func(c *ui.Context, size float32, colors theme.IconColors) {
				pluginui.DrawFileIconAnimated(c, ci.Ref, ci.Spec, size, colors, false)
			}
		} else {
			ic := icons.FileIconOrDefault(filepath.Base(path))
			it.Icon = &ic
		}
		items = append(items, it)
	}
	return items
}

func renderTabListMenu(c *ui.Context, p TitlebarProps, scrim ui.Element, vpW, vpH float32) {
	m := p.MenuState
	if len(p.Tabs) < 2 {
		m.Close()
		return
	}
	items := buildTabListItems(p)
	menuW := min(float32(tabListMenuW), max(vpW-16, 1))
	anchor := m.TabListAnchor
	if anchor.W <= 0 {
		anchor = ui.Rect{X: vpW * 0.5, Y: theme.TitleBarHeight, W: 22, H: 22}
	}
	spec := placeBelowTitlebarAnchor(anchor, true)
	estH := estimateMenuHeight(items)
	blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
		ID:           "tab-list-menu",
		Spec:         spec,
		Width:        menuW,
		EstHeight:    estH,
		MaxHeightCap: 420,
		AutoFocus:    true,
		Inline:       true,
		OnClose:      func() { m.CloseAndRestoreFocus(c) },
	}, func(card ui.Element, layout blockui.FloatingMenuLayout) {
		navigateTitlebarMenu(c, card, items, m)
		reveal := m.MenuRevealCursor || m.tabListReveal
		m.tabListReveal = false
		card.Children(func() {
			blockui.Scroll(c).FillWidth().MaxHeight(layout.InnerMaxHeight).Children(func() {
				ui.Column(c).FillWidth().Gap(theme.MenuGap).Children(func() {
					for i, it := range items {
						row := blockui.MenuRow(c, it, i == m.MenuCursor)
						if reveal && i == m.MenuCursor {
							blockui.RevealActiveItem(row)
						}
					}
				})
			})
		})
		if card.PressedOutside() {
			m.Close()
		}
	})
}

// The header already animates the available width. Track its moving edge
// directly so a second scroll spring cannot clip the active tab mid-flight.
func (m *TabMenuState) followFindEdge(centerW float32) {
	pill, strip := m.activeTabRect, m.tabStripRect
	if pill.W <= 0 || strip.W <= 0 || !m.tabsOverflow || m.GhostActive {
		return
	}
	size, gap := titlebarButtonMetrics()
	w := centerW - (multiTabStripChrome(1) - tabActiveExtraW) - (size+gap)*m.tabListT
	if w <= 0 || w >= strip.W-0.5 {
		return
	}
	margin := min(float32(tabEdgeFadeW), max(0, (w-pill.W)/2))
	shift := pill.X - strip.X + min(pill.W, w) + margin - w
	if shift > 0 {
		m.TabScroll.X += shift
	}
}

// revealActiveTabPill scrolls the strip only as far as it takes to show the
// active pill clear of the edge fade; a pill already in view never moves.
func revealActiveTabPill(m *TabMenuState, pill ui.Rect) {
	if m == nil || pill.W <= 0 || m.tabStripRect.W <= 0 {
		return
	}
	scroll := &m.TabScroll
	// A narrow strip cannot satisfy two fixed fade margins. Keep a single
	// stable edge when even the active tab is wider than the viewport.
	margin := min(float32(tabEdgeFadeW), max(0, (m.tabStripRect.W-pill.W)/2))
	left := pill.X - m.tabStripRect.X
	right := left + pill.W
	target := scroll.X
	switch {
	case pill.W >= m.tabStripRect.W || left < margin-0.5:
		target += left - margin
	case right > m.tabStripRect.W-margin+0.5:
		target += right - (m.tabStripRect.W - margin)
	default:
		return
	}
	target = min(max(target, 0), scroll.MaxX)
	if target == scroll.X || (m.tabRevealTarget >= 0 && target > m.tabRevealTarget-0.5 && target < m.tabRevealTarget+0.5) {
		return
	}
	m.tabRevealTarget = target
	// Finish with the pill transition, within the reveal window. A longer
	// glide can otherwise hide a tab selected on a quick reversal.
	scroll.ScrollTo(target, scroll.Y, blockui.SpringTactile)
}
