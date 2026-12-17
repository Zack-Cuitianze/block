package app

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"block/internal/collab"
	"block/internal/editor"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	qrcode "github.com/skip2/go-qrcode"
)

const (
	collabPanelWidth    float32 = 296
	collabQRCodeSize    float32 = 152
	collabCompactQRSize float32 = 78
)

// The bitmap and the fragment that generated it live only while this panel is open.
type inviteCode struct {
	link   string
	bitmap *ui.Bitmap
}

func (q *inviteCode) set(link string) {
	if q.link == link {
		return
	}
	*q = inviteCode{link: link}
	if link == "" {
		return
	}
	if code, err := qrcode.New(link, qrcode.Medium); err == nil {
		q.bitmap = ui.NewBitmap(code.Image(-6))
	}
}

func (w *Workspace) HasCollabModalOpen() bool {
	return w.collab != nil && (w.collab.invite != nil || w.collab.panelOpen)
}

func (w *Workspace) collabLive(path string) bool {
	return w.collabBadgeForPath(path) == collabBadgeLive
}

type collabTitlebarSummary struct {
	Active     bool
	AnyActive  bool
	Paused     bool
	TotalCount int
	StatusText string
	Peers      []collab.PeerCursor
}

func collabPhaseLabel(s collab.ClientSnapshot) string {
	switch s.Phase {
	case collab.PhaseConnected:
		if s.Role == collab.RoleView {
			return theme.Tr("只读协同", "Viewing")
		}
		if len(s.Peers) > 1 {
			return fmt.Sprintf(theme.Tr("%d 人协同", "%d online"), len(s.Peers))
		}
		return theme.Tr("协同中", "Sharing")
	case collab.PhaseConnecting:
		return theme.Tr("连接中…", "Connecting…")
	case collab.PhaseRevoked:
		return theme.Tr("协同已结束", "Sharing ended")
	default:
		return theme.Tr("协同暂停", "Paused")
	}
}

func collabRowMeta(s collab.ClientSnapshot) string {
	switch s.Phase {
	case collab.PhaseConnected:
		if s.Role == collab.RoleView {
			return theme.Tr("只读", "Read-only")
		}
		if len(s.Peers) > 1 {
			return fmt.Sprintf(theme.Tr("%d 人", "%d"), len(s.Peers))
		}
		return theme.Tr("在线", "Live")
	case collab.PhaseConnecting:
		return theme.Tr("连接中", "Connecting")
	case collab.PhaseRevoked:
		return theme.Tr("已失效", "Expired")
	default:
		return theme.Tr("暂停", "Paused")
	}
}

func (w *Workspace) collabSummaryForTitlebar(path string) collabTitlebarSummary {
	if w.collab == nil || (len(w.collab.notes) == 0 && len(w.collab.folders) == 0) {
		return collabTitlebarSummary{}
	}
	total := len(w.collab.folders)
	anyHealthy := false
	for _, f := range w.collab.folders {
		if f.phase == collab.PhaseConnected || f.phase == collab.PhaseConnecting {
			anyHealthy = true
		}
	}
	for _, n := range w.collab.notes {
		if n.ownedByFolder == "" {
			total++
		}
		if n.phase == collab.PhaseConnected || n.phase == collab.PhaseConnecting {
			anyHealthy = true
		}
	}
	clean := ""
	if path != "" {
		clean = filepath.Clean(path)
	}
	if clean != "" {
		if n := w.collab.notes[clean]; n != nil && n.ownedByFolder == "" {
			s := n.client.Snapshot()
			peers := s.Peers
			if s.Phase != collab.PhaseConnected {
				peers = nil
			}
			return collabTitlebarSummary{
				Active:     true,
				AnyActive:  true,
				Paused:     s.Phase != collab.PhaseConnected && s.Phase != collab.PhaseConnecting,
				TotalCount: total,
				StatusText: collabPhaseLabel(s),
				Peers:      peers,
			}
		}
		if f := w.collab.owningFolderForNote(clean); f != nil {
			s := f.client.Snapshot()
			peers := w.collab.mergedFolderPeers(f)
			if s.Phase != collab.PhaseConnected {
				peers = nil
			}
			status := theme.Tr("文件夹协同中", "Folder sharing")
			if s.Phase == collab.PhaseConnecting {
				status = theme.Tr("连接中…", "Connecting…")
			} else if s.Phase != collab.PhaseConnected {
				status = theme.Tr("协同暂停", "Paused")
			} else if len(peers) > 1 {
				status = fmt.Sprintf(theme.Tr("%d 人协同", "%d online"), len(peers))
			}
			return collabTitlebarSummary{
				Active:     true,
				AnyActive:  true,
				Paused:     s.Phase != collab.PhaseConnected && s.Phase != collab.PhaseConnecting,
				TotalCount: total,
				StatusText: status,
				Peers:      peers,
			}
		}
	}
	status := fmt.Sprintf(theme.Tr("%d 项协同中", "%d sharing"), total)
	if !anyHealthy {
		status = fmt.Sprintf(theme.Tr("%d 项协同暂停", "%d paused"), total)
	}
	return collabTitlebarSummary{
		AnyActive:  true,
		Paused:     !anyHealthy,
		TotalCount: total,
		StatusText: status,
	}
}

func renderTitlebarCollabButton(c *ui.Context, p TitlebarProps) {
	if p.OnToggleCollab == nil || p.MenuState == nil {
		return
	}
	m := p.MenuState
	pal := theme.Ocean()
	active := p.CollabAnyActive
	label := theme.Tr("协同工作", "Collaboration")
	if active && p.CollabStatusText != "" {
		label += theme.Tr("，", ", ") + p.CollabStatusText
	}
	var tipSpec *bui.TooltipSpec
	if !p.CollabOpen {
		first := bui.TooltipRow{Trigger: theme.Tr("协同工作", "Collaboration")}
		rows := []bui.TooltipRow{first}
		if active {
			rows[0].Badge = p.CollabStatusText
			now := time.Now()
			var editingNames []string
			for _, peer := range p.CollabPeers {
				if !peer.IsSelf && peer.IsActivelyEditing(now) {
					n := strings.TrimSpace(peer.Name)
					if n == "" {
						n = theme.Tr("访客", "Guest")
					}
					editingNames = append(editingNames, n)
				}
			}
			if len(editingNames) > 0 {
				rows = append(rows, bui.TooltipRow{
					Detail: fmt.Sprintf(theme.Tr("%s 正在编写", "%s editing"), strings.Join(editingNames, "、")),
				})
			}
			if p.CollabActive && p.CollabTotalCount > 1 {
				rows = append(rows, bui.TooltipRow{
					Detail: fmt.Sprintf(theme.Tr("另有 %d 篇笔记正在协同", "%d other notes sharing"), p.CollabTotalCount-1),
				})
			} else if !p.CollabActive && p.CollabTotalCount > 0 {
				rows = append(rows, bui.TooltipRow{
					Detail: fmt.Sprintf(theme.Tr("当前笔记未开启，共 %d 篇正在协同", "Current note not shared, %d active"), p.CollabTotalCount),
				})
			}
		}
		tipSpec = &bui.TooltipSpec{
			Placement: bui.TooltipBelow,
			Rows:      rows,
		}
	}

	activeStyle := bui.ActiveAccentFlat
	if active {
		activeStyle = bui.ActiveAccent
	}
	opts := bui.IconButtonOptions{
		ID:          "titlebar-collab",
		Label:       label,
		TooltipSpec: tipSpec,
		Active:      active || p.CollabOpen,
		ActiveStyle: activeStyle,
		AlwaysDuo:   active,
		ChromeHover: true,
	}
	if active && p.CollabPaused {
		opts.RestColor = pal.Warning
	}
	if theme.GlassShellEnabled() {
		opts.Size = theme.GlassCapsuleBtnSize
		opts.Radius = theme.RadiusPill
	}
	btn := bui.IconButton(c, icons.Collab, opts)
	if b := btn.Bounds(); b.W > 0 {
		m.CollabAnchor = b
	}
	if active {
		showCount := p.CollabTotalCount > 1
		showPausedDot := !showCount && p.CollabPaused
		showPeerDot := !showCount && !showPausedDot && (len(p.CollabPeers) > 1 || !p.CollabActive)
		if showCount {
			btn.Children(func() {
				chipBG := pal.Accent
				chipFG := pal.AccentText
				if p.CollabPaused {
					chipBG = pal.Warning
				}
				chip := ui.Box(c).Absolute().Top(0).Right(0).Height(13).MinWidth(13).PaddingX(theme.Space2).
					Center().Radius(theme.RadiusPill).Background(chipBG).IgnoreInput(true)
				if theme.GlassShellEnabled() {
					chip.Top(-1).Right(-1).Height(15).MinWidth(15).Border(theme.GlassBadgeRingWidth, titlebarBadgeRim(c, pal))
				}
				chip.Children(func() {
					ui.Text(c, strconv.Itoa(p.CollabTotalCount)).FontSize(theme.FontMicro).LineHeight(1).
						FontWeight(theme.WeightControl).TextColor(chipFG).SingleLine()
				})
			})
		} else if showPausedDot || showPeerDot {
			dotColor := pal.Accent
			if showPausedDot {
				dotColor = pal.Warning
			}
			ring := titlebarBadgeRim(c, pal)
			btn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				bui.RecordBounds("titlebar-collab", r)
				paintTitlebarBadgeDot(pt, r, 5.5, 3, dotColor, ring)
			})
		}
	}
	if btn.RightClicked() {
		if p.CollabAnyActive {
			if p.OnCollabPinLocked != nil {
				p.OnCollabPinLocked()
			}
		} else {
			p.toggleToolPin(toolCollab)
		}
	} else if btn.Clicked() {
		p.OnToggleCollab()
	}
}

func (w *Workspace) renderCollabOverlay(c *ui.Context, path string, isNote, canShow bool) {
	m := w.tabMenu
	if w.collab != nil && w.collab.invite != nil {
		wc := w.collab
		link := *wc.invite
		name := link.NoteTitle
		if name == "" {
			name = theme.Tr("协同笔记", "shared note")
		}
		u, _ := url.Parse(link.ServerURL)
		open := true
		role := theme.Tr("一起编辑", "edit together")
		if link.Role == collab.RoleView {
			role = theme.Tr("只读查看", "view only")
		}
		ok, _ := bui.ConfirmDialog(c, &open, bui.ConfirmDialogOptions{ID: "collab-join", Width: 400, Title: fmt.Sprintf(theme.Tr("加入「%s」？", "Join “%s”?"), name), Description: fmt.Sprintf(theme.Tr("来自 %s 的邀请，加入后可%s。", "Invitation from %s (%s)"), u.Host, role), ConfirmLabel: theme.Tr("加入协同", "Join")})
		if !open {
			wc.invite = nil
		}
		if ok {
			wc.join(link)
		}
		return
	}
	// Closing settings from within its own frame can already have restored the panel.
	if !canShow && !w.modals.IsSettingsOpen() && w.collab != nil && w.collab.panelOpen && w.wasInSettings {
		return
	}
	if !canShow || m.anyOpen() || w.modals.HasActiveModal() || w.hasActivePluginModal() {
		if w.collab != nil && w.collab.panelOpen {
			w.collab.closePanel()
		}
		return
	}
	if w.collab == nil || !w.collab.panelOpen {
		return
	}
	cleanPath := ""
	if isNote && path != "" {
		cleanPath = filepath.Clean(path)
	}
	wc := w.collab
	if !isNote && len(wc.notes) == 0 && len(wc.folders) == 0 {
		wc.closePanel()
		return
	}
	dismiss := func() { wc.closePanel() }
	bui.WithMenuScale(1, func() {
		anchor := m.CollabAnchor
		inCapsule := anchor.W > 0
		if !inCapsule {
			vw, _ := bui.MenuViewport(c)
			anchor = ui.Rect{X: vw - theme.Space24, Y: theme.GlassTitlebarHeight, W: 1, H: 1}
		}
		spec := placeBelowTitlebarAnchor(anchor, inCapsule).WithAlignX(bui.AlignX{Kind: bui.AlignRight})
		activeFolder := wc.resolvePanelFolder(cleanPath)
		estHeight := bui.MenuPx(190)
		if activeFolder != nil {
			snap := activeFolder.client.Snapshot()
			if activeFolder.phase == collab.PhaseConnected {
				wc.codePath = activeFolder.dir
				wc.code.set(wc.mgr.BuildFolderInviteURL(activeFolder.client, snap.DefaultRole))
				if wc.code.bitmap != nil {
					estHeight = bui.MenuPx(246)
					if wc.qrZoomed {
						estHeight += bui.MenuPx(184)
					}
				}
			}
			merged := wc.mergedFolderPeers(activeFolder)
			if len(merged) > 1 {
				estHeight += bui.MenuPx(36 + float32(min(len(merged)-1, 4))*36)
			}
		} else if cleanPath != "" {
			if n := wc.notes[cleanPath]; n != nil && n.phase == collab.PhaseConnected {
				snap := n.client.Snapshot()
				if snap.Mode != collab.ModePlan1Guest {
					wc.codePath = cleanPath
					wc.code.set(wc.mgr.BuildInviteURL(n.client, snap.DefaultRole))
				}
				if wc.codePath == cleanPath && wc.code.bitmap != nil {
					estHeight = bui.MenuPx(246)
					if wc.qrZoomed {
						estHeight += bui.MenuPx(184)
					}
				}
				if snap.Mode != collab.ModePlan1Guest && len(snap.Peers) > 1 {
					estHeight += bui.MenuPx(36 + float32(min(len(snap.Peers)-1, 4))*36)
				}
			}
		}
		otherCount := 0
		for d := range wc.folders {
			if activeFolder == nil || d != activeFolder.dir {
				otherCount++
			}
		}
		for p, n := range wc.notes {
			if n.ownedByFolder != "" {
				continue
			}
			if activeFolder != nil || p != cleanPath {
				otherCount++
			}
		}
		if cleanPath == "" && activeFolder == nil {
			estHeight = bui.MenuPx(96) + bui.MenuPx(float32(min(otherCount, 5))*30)
		} else if otherCount > 0 {
			estHeight += bui.MenuPx(44) + bui.MenuPx(float32(min(otherCount, 4))*30)
		}
		// Keep the film in view when the QR code or guest list grows. Only
		// the controls below it scroll, including when replay starts at the bottom.
		introHeight := float32(0)
		if wc.hasIntro() {
			introHeight = bui.MenuPx(collabIntroHeight + theme.Space10)
		}
		if activeFolder != nil || wc.notes[cleanPath] != nil {
			estHeight += bui.MenuPx(theme.HeightLarge)
		}
		bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
			ID: "collab-panel", Spec: spec, Width: bui.MenuPx(collabPanelWidth), EstHeight: estHeight + introHeight,
			Role: ui.RoleDialog, NoPadding: true, OnClose: dismiss,
		}, func(card ui.Element, layout bui.FloatingMenuLayout) {
			card.Label(theme.Tr("协同工作", "Collaboration")).Children(func() {
				if introHeight > 0 {
					wc.renderIntro(c)
				}
				bui.Scroll(c.Key("collab-panel-scroll")).Column().FillWidth().MaxHeight(layout.MaxHeight - introHeight).Children(func() {
					wc.renderPanel(c, cleanPath, dismiss)
				})
			})
		})
	})
}

func (wc *workspaceCollab) resolvePanelFolder(activeNotePath string) *collabFolder {
	if wc.activeFolderPanel != "" {
		if f := wc.folders[wc.activeFolderPanel]; f != nil {
			return f
		}
		wc.activeFolderPanel = ""
	}
	if activeNotePath != "" {
		if n := wc.notes[activeNotePath]; n == nil || n.ownedByFolder != "" {
			if f := wc.owningFolderForNote(activeNotePath); f != nil {
				return f
			}
		}
	}
	return nil
}

func (wc *workspaceCollab) mergedFolderPeers(f *collabFolder) []collab.PeerCursor {
	if f == nil {
		return nil
	}
	rootSnap := f.client.Snapshot()
	byKey := make(map[string]collab.PeerCursor)
	var selfPeer *collab.PeerCursor
	for _, p := range rootSnap.Peers {
		if p.IsSelf {
			cp := p
			selfPeer = &cp
			continue
		}
		k := p.GuestID
		if k == "" {
			k = p.PeerID
		}
		byKey[k] = p
	}
	for childPath := range f.childPaths {
		cn := wc.notes[childPath]
		if cn == nil {
			continue
		}
		cs := cn.client.Snapshot()
		for _, p := range cs.Peers {
			if p.IsSelf {
				continue
			}
			k := p.GuestID
			if k == "" {
				k = p.PeerID
			}
			prev, ok := byKey[k]
			if !ok {
				byKey[k] = p
			} else {
				if p.Name != "" {
					prev.Name = p.Name
				}
				if p.ColorHex != "" {
					prev.ColorHex = p.ColorHex
				}
				if p.DeviceHint != "" {
					prev.DeviceHint = p.DeviceHint
				}
				if p.Role != "" {
					prev.Role = p.Role
				}
				if p.Editing || (!prev.Editing && !p.EditingAt.IsZero()) {
					prev.Editing = p.Editing
					prev.EditingAt = p.EditingAt
				}
				if p.Activity != "" {
					prev.Activity = p.Activity
				}
				if rel, err := filepath.Rel(f.dir, childPath); err == nil && !strings.HasPrefix(rel, "..") {
					prev.ActiveRelPath = filepath.ToSlash(rel)
				}
				byKey[k] = prev
			}
			if !ok {
				if rel, err := filepath.Rel(f.dir, childPath); err == nil && !strings.HasPrefix(rel, "..") {
					p.ActiveRelPath = filepath.ToSlash(rel)
					byKey[k] = p
				}
			}
		}
	}
	out := make([]collab.PeerCursor, 0, len(byKey)+1)
	if selfPeer != nil {
		out = append(out, *selfPeer)
	}
	guestStart := len(out)
	for _, p := range byKey {
		out = append(out, p)
	}
	sort.Slice(out[guestStart:], func(i, j int) bool {
		a, b := out[guestStart+i], out[guestStart+j]
		if a.GuestID != b.GuestID {
			return a.GuestID < b.GuestID
		}
		return a.PeerID < b.PeerID
	})
	return out
}

func (wc *workspaceCollab) renderFolderPanelCard(c *ui.Context, f *collabFolder, dismiss func()) {
	pal := theme.Ocean()
	snap := f.client.Snapshot()
	public := snap.Mode == collab.ModePlan2Connect
	defaultRole := snap.DefaultRole
	if defaultRole != collab.RoleView {
		defaultRole = collab.RoleEdit
	}
	readOnlyDefault := defaultRole == collab.RoleView
	busy := snap.Phase == collab.PhaseConnecting
	ready := snap.Phase == collab.PhaseConnected
	retry := !busy && !ready && snap.Phase != collab.PhaseHostOffline && snap.Phase != collab.PhaseRevoked && snap.Phase != collab.PhaseIncompatible
	folderName := filepath.Base(f.dir)

	heading := fmt.Sprintf(theme.Tr("文件夹「%s」协同中", "Sharing folder “%s”"), folderName)
	desc := fmt.Sprintf(theme.Tr("共 %d 篇笔记，拿到链接的人可浏览并编辑已有笔记。", "%d notes. Guests can browse and edit existing notes."), f.noteCount)
	if readOnlyDefault {
		desc = fmt.Sprintf(theme.Tr("共 %d 篇笔记，拿到链接的人可浏览并只读查看。", "%d notes. Guests can browse in view-only mode."), f.noteCount)
	}
	if public {
		if readOnlyDefault {
			desc = fmt.Sprintf(theme.Tr("共 %d 篇笔记，可通过公网只读浏览整个文件夹。", "%d notes. View-only folder access over the internet."), f.noteCount)
		} else {
			desc = fmt.Sprintf(theme.Tr("共 %d 篇笔记，可通过公网浏览并编辑已有笔记。", "%d notes. Edit existing notes over the internet."), f.noteCount)
		}
	}
	switch {
	case busy:
		heading = theme.Tr("正在开启文件夹协同…", "Starting folder sharing…")
	case snap.Phase == collab.PhaseHostOffline:
		heading = theme.Tr("文件夹协同已暂停", "Folder sharing paused")
		desc = theme.Tr("重新连上局域网后会自动继续。", "Sharing will resume when you rejoin the local network.")
	case snap.Phase == collab.PhaseIncompatible:
		heading = theme.Tr("暂时无法协同", "Cannot connect")
		desc = theme.Tr("请将 Block 和协同服务更新到最新版本。", "Update Block and the sharing service.")
	case retry:
		heading = theme.Tr("文件夹协同已暂停", "Folder sharing paused")
		desc = theme.Tr("暂时无法连接，网络恢复后会自动重试。", "Reconnecting automatically when the network returns.")
	}
	mergedPeers := wc.mergedFolderPeers(f)
	if ready && len(mergedPeers) == 2 {
		heading = fmt.Sprintf(theme.Tr("正在与%s协同「%s」", "Sharing with %s in “%s”"), wc.mgr.DisplayNameForGuest(mergedPeers[1].GuestID, mergedPeers[1].Name), folderName)
	} else if ready && len(mergedPeers) > 2 {
		heading = fmt.Sprintf(theme.Tr("%d 人正在协同「%s」", "%d online in “%s”"), len(mergedPeers), folderName)
	}
	activeProblem := ""
	if wc.problem != "" && (wc.problemPath == "" || wc.problemPath == f.dir) {
		activeProblem = wc.problem
		desc = activeProblem
	}

	openSettings := func() {
		dismiss()
		wc.returnOpen = true
		wc.returnTo = f.dir
		wc.w.OpenSettings(wc.w.modals.CollabTab)
	}

	ui.Column(c).FillWidth().Padding(theme.Space12, theme.Space12).Gap(theme.Space10).Children(func() {
		ui.Row(c).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ic := pal.DuoIconColors(pal.TextSecondary)
			if ready {
				ic = pal.LitDuoIconColors(pal.Accent)
			}
			icons.DrawAnimated(c, icons.FolderOpen, theme.IconRow, ic, ready)
			bui.FadeText(c, heading).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightTitle).TextColor(pal.Text).Grow(1).MinWidth(0)
			if ready && f.noteCount > 0 {
				ui.Text(c, fmt.Sprintf(theme.Tr("%d 篇", "%d"), f.noteCount)).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.TextSecondary).SingleLine().Shrink(0)
			}
			if bui.IconButton(c, icons.Sliders, bui.IconButtonOptions{ID: "collab-settings", Size: theme.IconButtonBox, IconSize: theme.IconInline, Label: theme.Tr("协同设置", "Settings"), Tooltip: theme.Tr("协同设置", "Settings"), ChromeHover: true}).Clicked() {
				openSettings()
			}
			if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "collab-dismiss", Size: theme.IconButtonBox, IconSize: theme.IconInline, Label: theme.Tr("收起协同", "Close"), ChromeHover: true}).Margin(0, -theme.Space4, 0, 0).Clicked() {
				dismiss()
			}
		})

		if activeProblem != "" || !ready {
			fg := pal.TextSecondary
			if activeProblem != "" {
				fg = pal.Danger
			}
			ui.Text(c, desc).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(fg).FillWidth().Wrap()
		}

		roleIdx := 0
		if readOnlyDefault {
			roleIdx = 1
		}
		copyLabel := theme.Tr("复制链接", "Copy link")
		copyIcon := icons.TbLink
		copyStyle := bui.ButtonPrimary
		switch {
		case busy:
			copyLabel = theme.Tr("连接中…", "Connecting…")
		case retry:
			copyLabel = theme.Tr("立即重试", "Retry")
			copyIcon = icons.Refresh
		case ready:
			if wc.copiedPath == f.dir {
				if left := time.Until(wc.copiedUntil); left > 0 {
					c.After(left)
					copyLabel = theme.Tr("已复制链接", "Copied")
					copyIcon = icons.Check
					copyStyle = bui.ButtonAccentSoft
				}
			}
		}

		if ready && wc.codePath == f.dir && wc.code.bitmap != nil {
			ui.Row(c.Key("collab-folder-share-card")).FillWidth().Padding(theme.Space10).Gap(theme.Space10).AlignItems(ui.Center).
				Radius(theme.RadiusMD).Background(pal.Hover).Border(1, pal.Hairline).Children(func() {
				qrBtn := ui.Box(c).Key("collab-qr-toggle").Size(collabCompactQRSize, collabCompactQRSize).
					Radius(theme.RadiusSM).Center().Cursor(ui.CursorPointer).
					Label(theme.Tr("点击放大或收起二维码", "Toggle QR size"))
				qrBtn.Children(func() {
					qr := ui.Image(c, wc.code.bitmap).Size(collabCompactQRSize, collabCompactQRSize).Radius(theme.RadiusSM).IgnoreInput(true)
					bui.Probe(qr, "collab-qr")
				})
				if qrBtn.Clicked() {
					wc.qrZoomed = !wc.qrZoomed
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space8).Children(func() {
					button := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "collab-invite", Label: copyLabel, Leading: &copyIcon, Style: copyStyle, Height: theme.ModalButtonHeight, Pill: true, Truncate: true}).FillWidth()
					if button.Clicked() {
						wc.copyFolderInvite(f.dir, f.client)
					}
					if bui.SegmentedControlWithOptions(c, "collab-folder-default-role", &roleIdx, []bui.SegmentOption{
						{Label: theme.Tr("允许编辑", "Can edit")},
						{Label: theme.Tr("只读", "Read-only")},
					}, bui.SegmentedControlOptions{FillWidth: true, TrackHeight: theme.HeightCompact}) {
						nextRole := collab.RoleEdit
						if roleIdx == 1 {
							nextRole = collab.RoleView
						}
						wc.setFolderDefaultRole(f, nextRole)
						wc.codePath = f.dir
						wc.code.set(wc.mgr.BuildFolderInviteURL(f.client, nextRole))
						if wc.copiedPath == f.dir {
							wc.copiedPath = ""
							wc.copiedUntil = time.Time{}
						}
					}
				})
			})
			if wc.qrZoomed {
				ui.Column(c).FillWidth().Padding(theme.Space10).Gap(theme.Space6).AlignItems(ui.Center).
					Radius(theme.RadiusMD).Background(pal.Hover).Border(1, pal.Hairline).Children(func() {
					ui.Image(c, wc.code.bitmap).Size(collabQRCodeSize, collabQRCodeSize).Radius(theme.RadiusSM).
						Label(theme.Tr("手机扫码，用浏览器打开共享文件夹", "Scan to open shared folder in a browser"))
					if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
						ID:          "collab-qr-collapse",
						Label:       theme.Tr("点击收起", "Collapse"),
						Style:       bui.ButtonGhost,
						Height:      theme.HeightCompact - 4,
						PaddingX:    theme.Space8,
						CompactText: true,
					}).Clicked() {
						wc.qrZoomed = false
					}
				})
			}
		} else {
			button := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "collab-invite", Label: copyLabel, Leading: &copyIcon, Style: copyStyle, Loading: busy, Height: theme.ModalButtonHeight, Pill: true, Truncate: true}).FillWidth()
			if button.Clicked() && !busy {
				if retry {
					f.copyOnConnect = true
					f.client.RetryNow()
				} else {
					wc.copyFolderInvite(f.dir, f.client)
				}
			}
		}
	})

	if ready {
		var onlineGuests []collab.PeerCursor
		for _, p := range mergedPeers {
			if !p.IsSelf {
				onlineGuests = append(onlineGuests, p)
			}
		}
		if len(onlineGuests) > 0 {
			bui.MenuDivider(c, pal.Hairline, 0)
			wc.renderOnlineGuestsSection(c, onlineGuests, f.dir, func(peerID, guestID, reason string) {
				wc.kickFolderPeer(f, peerID, guestID, reason)
			})
		}
	}

	bui.MenuDivider(c.Key("collab-folder-end-div"), pal.Hairline, 0)
	ui.Box(c.Key("collab-folder-end-wrap")).FillWidth().Padding(theme.Space8, theme.Space10).Children(func() {
		stopIcon := icons.Stop
		endLabel := theme.Tr("结束本次协同", "End sharing")
		if busy {
			endLabel = theme.Tr("取消协同", "Cancel")
		}
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
			ID:      "collab-end",
			Label:   endLabel,
			Leading: &stopIcon,
			Style:   bui.ButtonDanger,
			Height:  theme.ModalButtonHeight,
		}).FillWidth().Clicked() {
			wc.stopFolder(f.dir)
			if len(wc.notes) == 0 && len(wc.folders) == 0 {
				dismiss()
			}
			if !busy {
				wc.w.notify(fmt.Sprintf(theme.Tr("文件夹「%s」协同已结束，原链接已失效", "Folder sharing ended for “%s”."), folderName), "success")
			}
		}
	})
}

func (wc *workspaceCollab) renderPanel(c *ui.Context, path string, dismiss func()) {
	pal := theme.Ocean()
	activeFolder := wc.resolvePanelFolder(path)
	var n *collabNote
	var snap collab.ClientSnapshot
	if activeFolder == nil && path != "" {
		n = wc.notes[path]
		if n != nil {
			snap = n.client.Snapshot()
		}
	}
	guest := activeFolder == nil && snap.Mode == collab.ModePlan1Guest
	public := (activeFolder != nil && activeFolder.client.Snapshot().Mode == collab.ModePlan2Connect) ||
		snap.Mode == collab.ModePlan2Connect || (n == nil && activeFolder == nil && wc.mgr.Config().PublicEnabled)
	hint := theme.Tr("请保持本机 Block 在线", "Keep Block online on this device")
	if guest {
		hint = theme.Tr("发起人需保持 Block 在线", "The host must keep Block online")
	}

	if activeFolder != nil {
		wc.renderFolderPanelCard(c, activeFolder, dismiss)
	} else if path != "" {
		name := files.DisplayName(filepath.Base(path))
		if guest && snap.NoteTitle != "" {
			name = snap.NoteTitle
		}
		defaultRole := wc.mgr.DefaultRole()
		if n != nil && !guest {
			defaultRole = snap.DefaultRole
			if defaultRole != collab.RoleView {
				defaultRole = collab.RoleEdit
			}
		}
		readOnlyDefault := defaultRole == collab.RoleView

		heading := fmt.Sprintf(theme.Tr("一起编辑「%s」", "Share “%s”"), name)
		if readOnlyDefault {
			heading = fmt.Sprintf(theme.Tr("只读共享「%s」", "Share “%s” read-only"), name)
		}
		desc := theme.Tr("仅同一局域网内拿到链接的人可编辑。", "Only people on this network with the link can edit.")
		if readOnlyDefault {
			desc = theme.Tr("仅同一局域网内拿到链接的人可只读查看。", "Only people on this network with the link can view.")
		}
		if public {
			desc = theme.Tr("拿到链接的人可通过公网一起编辑。", "Anyone with the link can edit over the internet.")
			if readOnlyDefault {
				desc = theme.Tr("拿到链接的人可通过公网只读查看。", "Anyone with the link can view over the internet.")
			}
		}
		busy := snap.Phase == collab.PhaseConnecting
		ready := snap.Phase == collab.PhaseConnected
		retry := false
		switch {
		case busy:
			heading = theme.Tr("正在连接…", "Connecting…")
		case ready:
			heading = fmt.Sprintf(theme.Tr("「%s」协同中", "Sharing “%s”"), name)
			if !guest && wc.codePath == path && wc.code.bitmap != nil {
				desc = theme.Tr("同一局域网内，扫码或打开链接即可编辑。", "Scan or open the link on this network to edit.")
				if readOnlyDefault {
					desc = theme.Tr("同一局域网内，扫码或打开链接即可只读查看。", "Scan or open the link on this network to view.")
				}
				if public {
					desc = theme.Tr("任何人扫码或打开链接都可通过公网编辑。", "Anyone can scan or open this link to edit online.")
					if readOnlyDefault {
						desc = theme.Tr("任何人扫码或打开链接都可通过公网只读查看。", "Anyone can scan or open this link to view online.")
					}
				}
			}
			if guest {
				desc = theme.Tr("你可以和发起人一起编辑这篇笔记。", "You can edit this note together.")
				if snap.Role == collab.RoleView {
					desc = theme.Tr("你可以实时查看这篇笔记。", "You can view this note in real time.")
				}
			}
			if len(snap.Peers) == 2 {
				heading = fmt.Sprintf(theme.Tr("正在与%s协同", "Editing with %s"), wc.mgr.DisplayNameForGuest(snap.Peers[1].GuestID, snap.Peers[1].Name))
			} else if len(snap.Peers) > 2 {
				heading = fmt.Sprintf(theme.Tr("%d 人正在协同", "%d people online"), len(snap.Peers))
			}
		case snap.Mode == collab.ModePlan1Host && snap.Phase == collab.PhaseHostOffline:
			heading = theme.Tr("协同已暂停", "Sharing paused")
			desc = theme.Tr("重新连上局域网后会自动继续。", "Sharing will resume when you rejoin the local network.")
			hint = theme.Tr("本机已离线", "This device is offline")
		case snap.Phase == collab.PhaseRevoked:
			heading = theme.Tr("邀请已失效", "Invitation expired")
			desc = theme.Tr("请向发起人索取新的邀请链接。", "Ask the host for a new link.")
		case snap.Phase == collab.PhaseIncompatible:
			heading = theme.Tr("暂时无法协同", "Cannot connect")
			desc = theme.Tr("请将 Block 和协同服务更新到最新版本。", "Update Block and the sharing service.")
		case n != nil:
			heading = theme.Tr("协同已暂停", "Sharing paused")
			desc = theme.Tr("暂时无法连接，网络恢复后会自动重试。", "Reconnecting automatically when the network returns.")
			if guest {
				desc = theme.Tr("暂时连不上发起人的 Block，正在自动重试。", "Waiting for the host to come back online.")
			}
			retry = true
		}
		activeProblem := ""
		if wc.problem != "" && (wc.problemPath == "" || wc.problemPath == path) {
			activeProblem = wc.problem
			desc = activeProblem
		}
		openNoteSettings := func() {
			dismiss()
			wc.returnOpen = true
			wc.returnTo = path
			wc.w.OpenSettings(wc.w.modals.CollabTab)
		}
		hostActiveCard := n != nil && !guest
		ui.Column(c).FillWidth().Padding(theme.Space12).Gap(theme.Space10).Children(func() {
			ui.Row(c).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				if n != nil {
					ic := pal.DuoIconColors(pal.TextSecondary)
					if ready {
						ic = pal.LitDuoIconColors(pal.Accent)
					}
					icons.DrawAnimated(c, icons.Collab, theme.IconRow, ic, ready)
				}
				bui.FadeText(c, heading).FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).Grow(1).MinWidth(0)
				if !guest {
					if bui.IconButton(c, icons.Sliders, bui.IconButtonOptions{ID: "collab-settings", Size: theme.IconButtonBox, IconSize: theme.IconInline, Label: theme.Tr("协同设置", "Settings"), Tooltip: theme.Tr("协同设置", "Settings"), ChromeHover: true}).Clicked() {
						openNoteSettings()
					}
				}
				if !wc.hasIntro() && bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "collab-dismiss", Size: theme.IconButtonBox, IconSize: theme.IconInline, Label: theme.Tr("收起协同", "Close"), ChromeHover: true}).Margin(0, -theme.Space4, 0, 0).Clicked() {
					dismiss()
				}
			})
			if !hostActiveCard || activeProblem != "" || !ready {
				fg := pal.TextSecondary
				if activeProblem != "" {
					fg = pal.Danger
				}
				ui.Text(c, desc).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(fg).FillWidth().Wrap().Margin(-theme.Space6, 0, 0, 0)
			}
			roleIdx := 0
			if readOnlyDefault {
				roleIdx = 1
			}
			if ready && !guest && wc.codePath == path && wc.code.bitmap != nil {
				copyLabel := theme.Tr("复制链接", "Copy link")
				copyIcon := icons.TbLink
				copyStyle := bui.ButtonPrimary
				if wc.copiedPath == path {
					if left := time.Until(wc.copiedUntil); left > 0 {
						c.After(left)
						copyLabel = theme.Tr("已复制链接", "Copied")
						copyIcon = icons.Check
						copyStyle = bui.ButtonAccentSoft
					}
				}
				ui.Row(c.Key("collab-note-share-card")).FillWidth().Padding(theme.Space10).Gap(theme.Space10).AlignItems(ui.Center).
					Radius(theme.RadiusMD).Background(pal.Hover).Border(1, pal.Hairline).Children(func() {
					qrBtn := ui.Box(c).Key("collab-qr-toggle").Size(collabCompactQRSize, collabCompactQRSize).
						Radius(theme.RadiusSM).Center().Cursor(ui.CursorPointer).
						Label(theme.Tr("点击放大或收起二维码", "Toggle QR size"))
					qrBtn.Children(func() {
						qr := ui.Image(c, wc.code.bitmap).Size(collabCompactQRSize, collabCompactQRSize).Radius(theme.RadiusSM).IgnoreInput(true)
						bui.Probe(qr, "collab-qr")
					})
					if qrBtn.Clicked() {
						wc.qrZoomed = !wc.qrZoomed
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space8).Children(func() {
						button := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "collab-invite", Label: copyLabel, Leading: &copyIcon, Style: copyStyle, Height: theme.ModalButtonHeight, Pill: true, Truncate: true}).FillWidth()
						if button.Clicked() {
							wc.copyInvite(path, n.client)
						}
						if bui.SegmentedControlWithOptions(c, "collab-default-role", &roleIdx, []bui.SegmentOption{
							{Label: theme.Tr("允许编辑", "Can edit")},
							{Label: theme.Tr("只读", "Read-only")},
						}, bui.SegmentedControlOptions{FillWidth: true, TrackHeight: theme.HeightCompact}) {
							nextRole := collab.RoleEdit
							if roleIdx == 1 {
								nextRole = collab.RoleView
							}
							wc.mgr.SetDefaultRole(nextRole)
							n.client.SetDefaultRole(nextRole)
							wc.codePath = path
							wc.code.set(wc.mgr.BuildInviteURL(n.client, nextRole))
							if wc.copiedPath == path {
								wc.copiedPath = ""
								wc.copiedUntil = time.Time{}
							}
						}
					})
				})
				if wc.qrZoomed {
					ui.Column(c).FillWidth().Padding(theme.Space10).Gap(theme.Space6).AlignItems(ui.Center).
						Radius(theme.RadiusMD).Background(pal.Hover).Border(1, pal.Hairline).Children(func() {
						ui.Image(c, wc.code.bitmap).Size(collabQRCodeSize, collabQRCodeSize).Radius(theme.RadiusSM).
							Label(theme.Tr("手机扫码，用浏览器打开笔记", "Scan to open in a browser"))
						if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
							ID:          "collab-qr-collapse",
							Label:       theme.Tr("点击收起", "Collapse"),
							Style:       bui.ButtonGhost,
							Height:      theme.HeightCompact - 4,
							PaddingX:    theme.Space8,
							CompactText: true,
						}).Clicked() {
							wc.qrZoomed = false
						}
					})
				}
			} else {
				if !guest {
					if bui.SegmentedControlWithOptions(c, "collab-default-role", &roleIdx, []bui.SegmentOption{
						{Label: theme.Tr("允许编辑", "Can edit")},
						{Label: theme.Tr("只读", "Read-only")},
					}, bui.SegmentedControlOptions{FillWidth: true, TrackHeight: theme.HeightControl}) {
						nextRole := collab.RoleEdit
						if roleIdx == 1 {
							nextRole = collab.RoleView
						}
						wc.mgr.SetDefaultRole(nextRole)
						if n != nil {
							n.client.SetDefaultRole(nextRole)
						}
					}
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
					if n == nil || retry || busy {
						label := theme.Tr("复制链接", "Copy link")
						icon := icons.TbLink
						style := bui.ButtonPrimary
						switch {
						case busy:
							label = theme.Tr("连接中…", "Connecting…")
						case retry:
							label = theme.Tr("立即重试", "Retry")
							icon = icons.Refresh
						}
						action := label
						if n == nil {
							action = theme.Tr("开启协同并复制链接", "Start sharing and copy link")
							if public {
								label = theme.Tr("开启公网协同并复制链接", "Share online and copy link")
								action = label
							}
						}
						button := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
							ID: "collab-invite", Label: label, AccessibilityLabel: action,
							Leading: &icon, Style: style, Loading: busy, Height: theme.HeightControl + theme.Space2,
							Pill: true, Grow: 1, Truncate: true,
						})
						if button.Clicked() && !busy {
							if n == nil {
								wc.start(path)
							} else if retry {
								n.copyOnConnect = !guest
								n.client.RetryNow()
							}
						}
					}
					if n != nil && guest {
						if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "collab-end", Label: theme.Tr("退出协同", "Leave"), Style: bui.ButtonSecondary, Height: theme.ModalButtonHeight, Pill: true, Grow: 1}).Clicked() {
							wc.stop(path)
							if len(wc.notes) == 0 && len(wc.folders) == 0 {
								dismiss()
							}
						}
					}
				})
			}
		})
		if ready && !guest {
			var onlineGuests []collab.PeerCursor
			for _, p := range snap.Peers {
				if !p.IsSelf {
					onlineGuests = append(onlineGuests, p)
				}
			}
			if len(onlineGuests) > 0 {
				bui.MenuDivider(c, pal.Hairline, 0)
				wc.renderOnlineGuestsSection(c, onlineGuests, "", func(peerID, guestID, reason string) {
					n.client.KickPeer(peerID, guestID, reason)
				})
			}
		}
		if hostActiveCard {
			bui.MenuDivider(c.Key("collab-note-end-div"), pal.Hairline, 0)
			ui.Box(c.Key("collab-note-end-wrap")).FillWidth().Padding(theme.Space8, theme.Space10).Children(func() {
				stopIcon := icons.Stop
				endLabel := theme.Tr("结束本次协同", "End sharing")
				if busy {
					endLabel = theme.Tr("取消协同", "Cancel")
				}
				if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:      "collab-end",
					Label:   endLabel,
					Leading: &stopIcon,
					Style:   bui.ButtonDanger,
					Height:  theme.ModalButtonHeight,
				}).FillWidth().Clicked() {
					wc.stop(path)
					if len(wc.notes) == 0 && len(wc.folders) == 0 {
						dismiss()
					}
					if !busy {
						wc.w.notify(theme.Tr("协同已结束，原链接已失效", "Sharing ended. The link has expired."), "success")
					}
				}
			})
		}
	}

	var listFolders []string
	for _, d := range wc.sortedFolderDirs() {
		if activeFolder == nil || d != activeFolder.dir {
			listFolders = append(listFolders, d)
		}
	}
	var listPaths []string
	for _, p := range wc.sortedNotePaths() {
		if cn := wc.notes[p]; cn != nil && cn.ownedByFolder != "" {
			continue
		}
		if activeFolder != nil || p != path {
			listPaths = append(listPaths, p)
		}
	}
	if len(listFolders) > 0 || len(listPaths) > 0 {
		if path != "" || activeFolder != nil {
			bui.MenuDivider(c, pal.Hairline, 0)
		}
		wc.renderActiveNotesList(c, listFolders, listPaths, path == "" && activeFolder == nil, dismiss)
	}

	bui.MenuDivider(c, pal.Hairline, 0)
	ui.Row(c.Key("collab-footer")).FillWidth().Gap(theme.Space6).AlignItems(ui.Center).
		Padding(theme.Space4, theme.Space12).MinHeight(theme.HeightLarge).Children(func() {
		if path == "" && activeFolder == nil {
			if bui.IconButton(c, icons.Sliders, bui.IconButtonOptions{
				ID: "collab-settings", Tooltip: theme.Tr("协同设置", "Settings"), Variant: bui.IconPlain,
			}).Clicked() {
				dismiss()
				wc.returnOpen = true
				wc.returnTo = path
				wc.w.OpenSettings(wc.w.modals.CollabTab)
			}
		}
		if path != "" && activeFolder == nil && (n == nil || snap.Phase == collab.PhaseConnected) {
			ui.Box(c).Size(theme.Space6, theme.Space6).Shrink(0).Radius(theme.RadiusPill).Background(pal.Success)
		}
		ui.Text(c, hint).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).Grow(1).MinWidth(0).Wrap()
		if !wc.hasIntro() {
			if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
				ID: "collab-intro-replay", Label: theme.Tr("回看演示", "Watch demo"),
				Style: bui.ButtonLink, Height: theme.HeightCompact, PaddingX: theme.Space4, CompactText: true,
			}).Clicked() {
				wc.playIntro()
			}
		}
	})
}

func formatGuestLastSeen(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return theme.Tr("刚刚", "Just now")
	case d < time.Hour:
		return fmt.Sprintf(theme.Tr("%d 分钟前", "%dm ago"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(theme.Tr("%d 小时前", "%dh ago"), int(d.Hours()))
	default:
		return t.Local().Format("01-02 15:04")
	}
}

func (wc *workspaceCollab) renderOnlineGuestsSection(c *ui.Context, guests []collab.PeerCursor, folderDir string, onKick func(peerID, guestID, reason string)) {
	pal := theme.Ocean()
	now := time.Now()
	var activeSess *editor.Session
	var activeSummaries map[string]string
	if activePath := wc.w.ActiveNotePath(); activePath != "" {
		if n := wc.notes[filepath.Clean(activePath)]; n != nil && n.session != nil {
			activeSess = n.session
			activeSummaries = activeSess.CollabPeerSummaries(now)
		}
	}
	ui.Column(c).FillWidth().Padding(theme.Space10, theme.Space12).Gap(theme.Space6).Children(func() {
		ui.Text(c, fmt.Sprintf(theme.Tr("在线访客（%d）", "Online guests (%d)"), len(guests))).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).PaddingX(theme.Space4)
		ui.Column(c).FillWidth().Gap(theme.Space4).Children(func() {
			for i, p := range guests {
				key := fmt.Sprintf("collab-guest-%d", i)
				guestKey := p.GuestID
				if guestKey == "" {
					guestKey = p.PeerID
				}
				displayName := wc.mgr.DisplayNameForGuest(p.GuestID, p.Name)
				dotColor := theme.CollabColor(p.ColorHex, pal)
				editingThis := wc.renamingGuestID != "" && wc.renamingGuestID == guestKey
				isEditing := p.IsActivelyEditing(now)

				ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).Gap(theme.Space6).PaddingX(theme.Space4).Children(func() {
					dot := ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(dotColor).Shrink(0)
					if isEditing {
						dot.Border(theme.Space2, dotColor.Alpha(0.35))
					}
					if editingThis {
						autoFocus := wc.renameAutoFocus
						wc.renameAutoFocus = false
						frame, field := bui.TextInput(c, &wc.renameDraft, bui.TextInputOptions{
							ID:          key + "-rename-input",
							Placeholder: theme.Tr("输入备注名", "Add alias"),
							AutoFocus:   autoFocus,
							Height:      theme.HeightCompact,
						})
						frame.Grow(1).MinWidth(0)
						commit := field.Submitted()
						if bui.IconButton(c, icons.Check, bui.IconButtonOptions{
							ID:      key + "-rename-save",
							Variant: bui.IconPlain,
							Tooltip: theme.Tr("保存备注", "Save alias"),
						}).Clicked() {
							commit = true
						}
						if bui.IconButton(c, icons.Close, bui.IconButtonOptions{
							ID:      key + "-rename-cancel",
							Variant: bui.IconPlain,
							Tooltip: theme.Tr("取消", "Cancel"),
						}).Clicked() {
							wc.renamingGuestID = ""
							wc.renameDraft = ""
						}
						if commit {
							if p.GuestID != "" {
								wc.mgr.SetGuestAlias(p.GuestID, wc.renameDraft)
							}
							wc.renamingGuestID = ""
							wc.renameDraft = ""
						}
						return
					}

					var subtitle string
					inCurrentNote := activeSummaries[p.PeerID] != ""
					if inCurrentNote {
						subtitle = activeSummaries[p.PeerID]
					} else if p.ActiveRelPath != "" {
						noteName := strings.TrimSuffix(filepath.Base(p.ActiveRelPath), filepath.Ext(p.ActiveRelPath))
						if isEditing {
							subtitle = fmt.Sprintf(theme.Tr("正在「%s」编写", "Editing \"%s\""), noteName)
						} else {
							subtitle = fmt.Sprintf(theme.Tr("查看「%s」", "Viewing \"%s\""), noteName)
						}
					} else if isEditing {
						subtitle = theme.Tr("正在编写", "Editing")
					}
					deviceTags := collab.DeviceTags(p.DeviceHint)
					canJump := inCurrentNote || (folderDir != "" && p.ActiveRelPath != "")
					infoBtn := ui.ButtonBase(c.Key(key+"-jump")).Grow(1).MinWidth(0).Radius(theme.RadiusSM).
						Padding(theme.Space2, theme.Space4).AlignItems(ui.Center).Label(displayName)
					if canJump {
						infoBtn.Cursor(ui.CursorPointer)
						if infoBtn.Hovered() {
							infoBtn.Background(pal.Hover)
						}
						bui.Tooltip(c, infoBtn, theme.Tr("点击跳转到该协作者位置", "Click to jump to collaborator"))
					}
					infoBtn.Children(func() {
						ui.Column(c).FillWidth().MinWidth(0).Gap(0).Children(func() {
							bui.FadeText(c, displayName).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
								FontWeight(theme.WeightControl).TextColor(pal.Text)
							if subtitle != "" || len(deviceTags) > 0 {
								subCol := pal.TextSecondary
								if isEditing {
									subCol = dotColor
								}
								ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
									if subtitle != "" {
										bui.FadeText(c, subtitle).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
											TextColor(subCol).Shrink(1).MinWidth(0)
									}
									for _, tag := range deviceTags {
										bui.SemanticTag(c, bui.TagOptions{Label: tag, Compact: true, Truncate: true}).Shrink(1).MinWidth(0)
									}
								})
							}
						})
					})
					if canJump && infoBtn.Clicked() {
						if inCurrentNote && activeSess != nil {
							activeSess.JumpToCollabPeer(p.PeerID)
						} else if folderDir != "" && p.ActiveRelPath != "" {
							targetPath := filepath.Join(folderDir, filepath.FromSlash(p.ActiveRelPath))
							_ = wc.w.OpenNote(targetPath, 0)
						}
						wc.closePanel()
					}

					if p.GuestID != "" {
						if bui.IconButton(c, icons.Pencil, bui.IconButtonOptions{
							ID:      key + "-rename",
							Variant: bui.IconPlain,
							Tooltip: theme.Tr("备注名称", "Rename guest"),
						}).Clicked() {
							wc.renamingGuestID = guestKey
							if rec, ok := wc.mgr.GuestByID(p.GuestID); ok && rec.Alias != "" {
								wc.renameDraft = rec.Alias
							} else {
								wc.renameDraft = displayName
							}
							wc.renameAutoFocus = true
						}
					}

					isEdit := p.Role == collab.RoleEdit
					roleLabel := theme.Tr("只读", "Read-only")
					roleStyle := bui.ButtonSecondary
					if isEdit {
						roleLabel = theme.Tr("可编辑", "Edit")
						roleStyle = bui.ButtonAccentSoft
					}
					if p.GuestID != "" {
						if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
							ID:          key + "-role",
							Label:       roleLabel,
							Style:       roleStyle,
							Height:      theme.HeightCompact - 4,
							PaddingX:    theme.Space8,
							Pill:        true,
							CompactText: true,
						}).Clicked() {
							nextPolicy := collab.GuestPolicyEdit
							if isEdit {
								nextPolicy = collab.GuestPolicyView
							}
							wc.mgr.SetGuestPolicy(p.GuestID, nextPolicy)
						}
					} else {
						ui.Text(c, roleLabel).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.TextSecondary).SingleLine()
					}

					if bui.IconButton(c, icons.LinkOff, bui.IconButtonOptions{
						ID:      key + "-kick",
						Variant: bui.IconPlain,
						Tooltip: theme.Tr("移出本次协同", "Remove from session"),
						Danger:  true,
					}).Clicked() {
						if onKick != nil {
							onKick(p.PeerID, p.GuestID, theme.Tr("发起人已将你移出本次协同", "You were removed by the host"))
						}
						wc.w.notify(fmt.Sprintf(theme.Tr("已将「%s」移出本次协同", "Removed “%s” from collaboration"), displayName), "success")
					}
				})
			}
		})
	})
}

func (wc *workspaceCollab) renderActiveNotesList(c *ui.Context, folderDirs, paths []string, standalone bool, dismiss func()) {
	pal := theme.Ocean()
	totalOther := len(folderDirs) + len(paths)
	title := fmt.Sprintf(theme.Tr("其他正在协同（%d）", "Other active (%d)"), totalOther)
	if standalone {
		title = fmt.Sprintf(theme.Tr("正在协同（%d）", "Active collaborations (%d)"), totalOther)
	}
	padY := theme.Space10
	if standalone {
		padY = theme.Space12
	}
	totalAll := len(wc.folders)
	for _, n := range wc.notes {
		if n.ownedByFolder == "" {
			totalAll++
		}
	}
	ui.Column(c).FillWidth().Padding(padY, theme.Space8).Gap(theme.Space6).Children(func() {
		ui.Row(c).FillWidth().PaddingX(theme.Space8).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
			bui.FadeText(c, title).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
			if totalAll > 1 {
				if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{
					ID:          "collab-stop-all",
					Label:       theme.Tr("全部结束", "End all"),
					Style:       bui.ButtonLink,
					Height:      theme.HeightCompact,
					PaddingX:    theme.Space4,
					CompactText: true,
				}).Clicked() {
					wc.stopAll()
				}
			}
			if standalone {
				if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "collab-dismiss", Size: theme.IconButtonBox, IconSize: theme.IconInline, Label: theme.Tr("收起协同", "Close"), ChromeHover: true}).Margin(0, -theme.Space4, 0, 0).Clicked() {
					dismiss()
				}
			}
		})
		ui.Column(c).FillWidth().Gap(theme.Space2).Children(func() {
			for i, dir := range folderDirs {
				f := wc.folders[dir]
				if f == nil {
					continue
				}
				snap := f.client.Snapshot()
				itemReady := snap.Phase == collab.PhaseConnected
				itemName := filepath.Base(dir)
				meta := fmt.Sprintf(theme.Tr("%d 篇", "%d notes"), f.noteCount)
				dotColor := pal.Warning
				if itemReady || snap.Phase == collab.PhaseConnecting {
					dotColor = pal.Accent
				}
				rowKey := fmt.Sprintf("collab-folder-item-%d", i)
				ui.Row(c.Key(rowKey)).FillWidth().AlignItems(ui.Center).Gap(theme.Space4).Children(func() {
					jumpBtn := ui.ButtonBase(c.Key(rowKey + "-open")).Grow(1).MinWidth(0).Height(theme.HeightCompact).
						PaddingX(theme.Space8).Gap(theme.Space8).Radius(theme.RadiusMD).AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Label(itemName + theme.Tr("，文件夹，", ", folder, ") + meta)
					hov, prs := jumpBtn.Hovered(), jumpBtn.Pressed()
					bui.ChoiceRowSurface(jumpBtn, false, hov, prs, false)
					jumpBtn.Children(func() {
						ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(dotColor).Shrink(0)
						bui.FadeText(c, itemName).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
							TextColor(pal.Text).Grow(1).MinWidth(0)
						bui.SemanticTag(c, bui.TagOptions{Label: theme.Tr("文件夹", "Folder"), Compact: true})
						ui.Text(c, meta).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
							TextColor(pal.TextSecondary).SingleLine().Shrink(0)
					})
					if jumpBtn.Clicked() {
						wc.activeFolderPanel = dir
						wc.code = inviteCode{}
						wc.codePath = ""
					}
					if itemReady {
						copyIcon := icons.LinkCopy
						copyTip := theme.Tr("复制文件夹链接", "Copy folder link")
						if wc.copiedPath == dir {
							if left := time.Until(wc.copiedUntil); left > 0 {
								c.After(left)
								copyIcon = icons.Check
								copyTip = theme.Tr("文件夹链接已复制", "Link copied")
							}
						}
						if bui.IconButton(c, copyIcon, bui.IconButtonOptions{
							ID:      rowKey + "-copy",
							Variant: bui.IconPlain,
							Tooltip: copyTip,
						}).Clicked() {
							wc.copyFolderInvite(dir, f.client)
						}
					}
					if bui.IconButton(c, icons.LinkOff, bui.IconButtonOptions{
						ID:      rowKey + "-stop",
						Variant: bui.IconPlain,
						Tooltip: theme.Tr("结束文件夹协同", "End folder sharing"),
						Danger:  true,
					}).Clicked() {
						wc.stopFolder(dir)
						wc.w.notify(fmt.Sprintf(theme.Tr("文件夹「%s」协同已结束", "Folder sharing ended for “%s”"), itemName), "success")
					}
				})
			}
			for i, itemPath := range paths {
				n := wc.notes[itemPath]
				if n == nil {
					continue
				}
				snap := n.client.Snapshot()
				itemGuest := snap.Mode == collab.ModePlan1Guest
				itemReady := snap.Phase == collab.PhaseConnected
				itemName := files.DisplayName(filepath.Base(itemPath))
				if itemGuest && snap.NoteTitle != "" {
					itemName = snap.NoteTitle
				}
				meta := collabRowMeta(snap)
				dotColor := pal.Warning
				if itemReady || snap.Phase == collab.PhaseConnecting {
					dotColor = pal.Accent
				}
				rowKey := fmt.Sprintf("collab-item-%d", i)
				ui.Row(c.Key(rowKey)).FillWidth().AlignItems(ui.Center).Gap(theme.Space4).Children(func() {
					jumpBtn := ui.ButtonBase(c.Key(rowKey + "-open")).Grow(1).MinWidth(0).Height(theme.HeightCompact).
						PaddingX(theme.Space8).Gap(theme.Space8).Radius(theme.RadiusMD).AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Label(itemName + theme.Tr("，", ", ") + meta)
					hov, prs := jumpBtn.Hovered(), jumpBtn.Pressed()
					bui.ChoiceRowSurface(jumpBtn, false, hov, prs, false)
					jumpBtn.Children(func() {
						ui.Box(c).Size(theme.Space6, theme.Space6).Radius(theme.RadiusPill).Background(dotColor).Shrink(0)
						bui.FadeText(c, itemName).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
							TextColor(pal.Text).Grow(1).MinWidth(0)
						ui.Text(c, meta).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
							TextColor(pal.TextSecondary).SingleLine().Shrink(0)
					})
					if jumpBtn.Clicked() {
						wc.keepPanelOnSwitch = true
						wc.w.openCollabNotePath(itemPath)
					}
					if !itemGuest && itemReady {
						copyIcon := icons.LinkCopy
						copyTip := theme.Tr("复制邀请链接", "Copy link")
						if wc.copiedPath == itemPath {
							if left := time.Until(wc.copiedUntil); left > 0 {
								c.After(left)
								copyIcon = icons.Check
								copyTip = theme.Tr("邀请链接已复制", "Link copied")
							}
						}
						if bui.IconButton(c, copyIcon, bui.IconButtonOptions{
							ID:      rowKey + "-copy",
							Variant: bui.IconPlain,
							Tooltip: copyTip,
						}).Clicked() {
							wc.copyInvite(itemPath, n.client)
						}
					}
					endTip := theme.Tr("结束协同", "End sharing")
					if itemGuest {
						endTip = theme.Tr("退出协同", "Leave")
					}
					if bui.IconButton(c, icons.LinkOff, bui.IconButtonOptions{
						ID:      rowKey + "-stop",
						Variant: bui.IconPlain,
						Tooltip: endTip,
						Danger:  true,
					}).Clicked() {
						wc.stop(itemPath)
						if !itemGuest {
							wc.w.notify(fmt.Sprintf(theme.Tr("「%s」协同已结束", "Sharing ended for “%s”"), itemName), "success")
						}
					}
				})
			}
		})
	})
}

func (w *Workspace) openCollabNotePath(path string) {
	clean := filepath.Clean(path)
	if clean == "" {
		return
	}
	w.mu.RLock()
	nb := w.state.Folder
	w.mu.RUnlock()
	if nb != "" && isSameOrDescendant(clean, nb) {
		_ = w.openNoteInternal(clean, false, true, 0)
		return
	}
	if err := w.OpenExternalFile(clean); err != nil {
		w.setNotice(err.Error())
	}
}

func (w *Workspace) renderCollabSettings(c *ui.Context) {
	if !w.collaborationEnabled() {
		return
	}
	wc := w.ensureCollab()
	if wc.settings == nil {
		w.collabSettingsChanged(true)
	}
	d := wc.settings
	pal := theme.Ocean()
	cfg := wc.mgr.Config()
	submit := false
	ui.Column(c.Key("collab-settings-body")).FillWidth().Gap(theme.Space12).Children(func() {
		bui.SettingsGroup(c, theme.Tr("邀请范围", "Invitation access"), nil, func() {
			bui.SettingsRowFrame(ui.Row(c)).PaddingY(theme.Space10).Children(func() {
				label := theme.Tr("允许公网协同", "Allow internet access")
				ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space4).Children(func() {
					ui.Text(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).FontWeight(theme.WeightControl).TextColor(pal.Text)
					hint := theme.Tr("默认仅限同一局域网。开启后可通过自部署服务邀请其他网络的人。", "By default, invitations work on your local network. Use your own server to invite others over the internet.")
					if d.public {
						hint = theme.Tr("通过你自己部署的服务，邀请其他网络的人一起编辑。", "Use your own server to collaborate across networks.")
					}
					ui.Text(c, hint).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary).FillWidth().Wrap()
				})
				if bui.SwitchWithOptions(c, bui.SwitchOptions{ID: "collab-public", Label: label, Value: &d.public, Disabled: d.checking}) {
					d.problem = ""
				}
			})
			if d.public {
				label := theme.Tr("自部署服务地址", "Server address")
				bui.SettingsRow(c, label, func() {
					frame, field := bui.TextInput(c, &d.server, bui.TextInputOptions{ID: "collab-server", Label: label, Placeholder: "https://collab.example.com", Disabled: d.checking, Height: theme.HeightControl})
					frame.Grow(1).MinWidth(0).MaxWidth(380)
					if field.Changed() {
						d.problem = ""
					}
					submit = field.Submitted()
				})
			}
		})
		ui.Text(c, theme.Tr("只有这台电脑上的 Block 在线，且你已为笔记开启协同，受邀人才能加入和同步。", "Guests can join and sync only while Block is online here and sharing is enabled for the note.")).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.TextSecondary).FillWidth().Wrap()
		if d.problem != "" {
			ui.Text(c.Key("collab-settings-problem"), d.problem).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Danger).FillWidth().Wrap()
		}
		if d.public != cfg.PublicEnabled || (d.public && strings.TrimSpace(d.server) != cfg.PublicServer) {
			hosts := wc.mgr.HostedNotes()
			activeClean := ""
			if cur := w.ActiveNotePath(); cur != "" {
				activeClean = filepath.Clean(cur)
			}
			restart := activeClean != "" && slices.Contains(hosts, activeClean)
			label := theme.Tr("保存并返回", "Save and return")
			if restart {
				label = theme.Tr("保存并复制新链接", "Save and copy new link")
			}
			if d.checking {
				label = theme.Tr("正在连接…", "Connecting…")
			}
			ui.Row(c.Key("collab-settings-save-bar")).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(theme.Space12).Children(func() {
				if len(hosts) > 0 {
					warning := theme.Tr("原邀请链接会失效，其他笔记将结束协同。", "Existing links will expire. Sharing will end for other notes.")
					if restart && len(hosts) == 1 {
						warning = theme.Tr("保存后，当前笔记的原邀请链接将失效。", "Saving will invalidate the current invitation link.")
					}
					ui.Text(c, warning).Grow(1).MinWidth(0).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).Wrap()
				}
				btn := bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: "collab-save", Label: label, Style: bui.ButtonPrimary, Pill: true, Loading: d.checking, Height: theme.HeightLarge})
				if btn.Clicked() || submit {
					wc.saveSettings(d)
				}
			})
		}
		wc.renderRememberedGuestsSettings(c, d)
	})
}

func (wc *workspaceCollab) renderRememberedGuestsSettings(c *ui.Context, d *collabSettings) {
	pal := theme.Ocean()
	allGuests := wc.mgr.ListGuests()
	policyOptions := []bui.SelectOption{
		{ID: "follow", Value: string(collab.GuestPolicyFollow), Label: theme.Tr("跟随分享", "Follow share")},
		{ID: "edit", Value: string(collab.GuestPolicyEdit), Label: theme.Tr("允许编辑", "Can edit")},
		{ID: "view", Value: string(collab.GuestPolicyView), Label: theme.Tr("总是只读", "Always view")},
		{ID: "deny", Value: string(collab.GuestPolicyDeny), Label: theme.Tr("禁止访问", "Blocked")},
	}
	if d.guestDrops == nil {
		d.guestDrops = make(map[string]*bui.DropdownSelectState)
	}
	header := fmt.Sprintf(theme.Tr("已记住的访客（%d）", "Remembered guests (%d)"), len(allGuests))
	bui.SettingsGroup(c.Key("collab-remembered-guests"), header, nil, func() {
		bui.SettingsRowFrame(ui.Row(c)).PaddingY(theme.Space8).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			frame, _ := bui.TextInput(c, &d.guestSearch, bui.TextInputOptions{
				ID:          "collab-guests-search",
				Placeholder: theme.Tr("搜索备注、昵称或设备…", "Search alias, name or device…"),
				Height:      theme.HeightCompact,
			})
			frame.Grow(1).MinWidth(0)
			bui.SegmentedControlWithOptions(c, "collab-guests-filter", &d.guestFilter, []bui.SegmentOption{
				{Label: theme.Tr("全部", "All")},
				{Label: theme.Tr("已命名", "Named")},
				{Label: theme.Tr("已禁止", "Blocked")},
			}, bui.SegmentedControlOptions{TrackHeight: theme.HeightCompact})
		})

		query := strings.ToLower(strings.TrimSpace(d.guestSearch))
		var filtered []collab.GuestRecord
		for _, g := range allGuests {
			if d.guestFilter == 1 && strings.TrimSpace(g.Alias) == "" {
				continue
			}
			if d.guestFilter == 2 && g.Policy != collab.GuestPolicyDeny {
				continue
			}
			if query != "" {
				hay := strings.ToLower(g.Alias + " " + g.SelfName + " " + g.DeviceHint + " " + g.GuestID)
				if !strings.Contains(hay, query) {
					continue
				}
			}
			filtered = append(filtered, g)
		}

		if len(filtered) == 0 {
			emptyMsg := theme.Tr("暂无已记住的访客。有人打开你的协同链接后会自动记录在这里，支持备注和独立权限。", "No remembered guests yet. Visitors appear here automatically once they join a shared note.")
			if len(allGuests) > 0 {
				emptyMsg = theme.Tr("没有匹配的访客记录。", "No matching guests.")
			}
			ui.Row(c).FillWidth().Padding(theme.Space16, theme.Space12).Justify(ui.Center).Children(func() {
				ui.Text(c, emptyMsg).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).Wrap()
			})
			return
		}

		for _, g := range filtered {
			rowKey := "collab-saved-guest-" + g.GuestID
			dotColor := theme.CollabColor(g.ColorHex, pal)
			displayName := g.DisplayName()
			editingThis := wc.renamingGuestID == g.GuestID
			dropState := d.guestDrops[g.GuestID]
			if dropState == nil {
				dropState = &bui.DropdownSelectState{Compact: true}
				d.guestDrops[g.GuestID] = dropState
			}
			var metaTags []string
			if g.Alias != "" && g.SelfName != "" && g.SelfName != g.Alias {
				metaTags = append(metaTags, g.SelfName)
			}
			if g.DeviceHint != "" {
				metaTags = append(metaTags, collab.DeviceTags(g.DeviceHint)...)
			}
			if seen := formatGuestLastSeen(g.LastSeenAt); seen != "" {
				metaTags = append(metaTags, seen)
			}

			bui.SettingsRowFrame(ui.Row(c.Key(rowKey))).PaddingY(theme.Space8).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(theme.Space8, theme.Space8).Radius(theme.RadiusPill).Background(dotColor).Shrink(0)
				if editingThis {
					autoFocus := wc.renameAutoFocus
					wc.renameAutoFocus = false
					frame, field := bui.TextInput(c, &wc.renameDraft, bui.TextInputOptions{
						ID:          rowKey + "-input",
						Placeholder: theme.Tr("输入备注名", "Add alias"),
						AutoFocus:   autoFocus,
						Height:      theme.HeightCompact,
					})
					frame.Grow(1).MinWidth(0)
					commit := field.Submitted()
					if bui.IconButton(c, icons.Check, bui.IconButtonOptions{
						ID:      rowKey + "-save",
						Variant: bui.IconPlain,
						Tooltip: theme.Tr("保存备注", "Save alias"),
					}).Clicked() {
						commit = true
					}
					if bui.IconButton(c, icons.Close, bui.IconButtonOptions{
						ID:      rowKey + "-cancel",
						Variant: bui.IconPlain,
						Tooltip: theme.Tr("取消", "Cancel"),
					}).Clicked() {
						wc.renamingGuestID = ""
						wc.renameDraft = ""
					}
					if commit {
						wc.mgr.SetGuestAlias(g.GuestID, wc.renameDraft)
						wc.renamingGuestID = ""
						wc.renameDraft = ""
					}
				} else {
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
						bui.FadeText(c, displayName).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
							FontWeight(theme.WeightControl).TextColor(pal.Text)
						if len(metaTags) > 0 {
							ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Clip().Children(func() {
								for _, t := range metaTags {
									bui.SemanticTag(c, bui.TagOptions{Label: t, Compact: true, Truncate: true}).Shrink(1).MinWidth(0)
								}
							})
						}
					})
					if bui.IconButton(c, icons.Pencil, bui.IconButtonOptions{
						ID:      rowKey + "-rename",
						Variant: bui.IconPlain,
						Tooltip: theme.Tr("修改备注", "Rename"),
					}).Clicked() {
						wc.renamingGuestID = g.GuestID
						if g.Alias != "" {
							wc.renameDraft = g.Alias
						} else {
							wc.renameDraft = displayName
						}
						wc.renameAutoFocus = true
					}
				}

				policyVal := string(collab.NormalizeGuestPolicy(g.Policy))
				if bui.DropdownSelect(c, rowKey+"-policy", &policyVal, policyOptions, dropState, theme.Tr("跟随分享", "Follow share")) {
					wc.mgr.SetGuestPolicy(g.GuestID, collab.GuestPolicy(policyVal))
				}

				if bui.IconButton(c, icons.Trash, bui.IconButtonOptions{
					ID:      rowKey + "-delete",
					Variant: bui.IconPlain,
					Tooltip: theme.Tr("移除访客记录", "Forget guest"),
					Danger:  true,
				}).Clicked() {
					if wc.renamingGuestID == g.GuestID {
						wc.renamingGuestID = ""
						wc.renameDraft = ""
					}
					delete(d.guestDrops, g.GuestID)
					wc.mgr.DeleteGuest(g.GuestID)
				}
			})
		}
	})
}
