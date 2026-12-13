package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"block/internal/blockview"
	"block/internal/collab"
	"block/internal/editor"
	"block/internal/files"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

type collabBadgeState uint8

const (
	collabBadgeNone collabBadgeState = iota
	collabBadgeLive
	collabBadgePaused
)

// Only the UI thread touches notes, panels and editor sessions. Transport callbacks
// mark the latest document/presence dirty, so an old room cannot overwrite a new one.
type workspaceCollab struct {
	w                 *Workspace
	mgr               *collab.Manager
	notes             map[string]*collabNote
	remote, awareness sync.Map
	panelOpen         bool
	lastActiveTab     string
	keepPanelOnSwitch bool
	codePath          string
	code              inviteCode
	copiedPath        string
	copiedUntil       time.Time
	problemPath       string
	problem           string
	invite            *collab.CollabLink
	settings          *collabSettings
	returnTo          string
	returnOpen        bool
	renamingGuestID   string
	renameDraft       string
	renameAutoFocus   bool
}

type collabNote struct {
	client                 *collab.RoomClient
	session                *editor.Session
	startedAt              time.Time
	lastPeerRev            uint64
	lastPushedRev          uint64
	lastCursorAt           time.Time
	lastStatAt             time.Time
	lastDiskMD             string
	lastTarget             string
	cursorWakePending      bool
	lastAnchor, lastHead   int
	copyOnConnect, joining bool
	phase                  collab.ConnectionPhase
	guestDecorators        []editor.BlockDecorator
	nextCatalog            time.Time
	catalogJSON            string
}

type collabSettings struct {
	public, checking bool
	server, problem  string
	cancel           context.CancelFunc
	guestSearch      string
	guestFilter      int
	guestDrops       map[string]*bui.DropdownSelectState
}

func (w *Workspace) collaborationEnabled() bool {
	return w.Plugins().CollaborationEnabled()
}

func (w *Workspace) ensureCollab() *workspaceCollab {
	if w.collab == nil {
		wc := &workspaceCollab{w: w, notes: make(map[string]*collabNote)}
		wc.mgr = collab.NewManager(w.dataDir, updater.CurrentVersion(), collab.RoomClientCallbacks{
			OnRemoteMarkdown: func(_, room, _ string) { wc.remote.Store(room, true); w.RequestRedraw() },
			OnAwareness:      func(_, room string) { wc.awareness.Store(room, true); w.RequestRedraw() },
			OnStateChanged:   func(_, _ string) { w.RequestRedraw() },
			OnNotification: func(msg, tone string) {
				if msg != "" {
					w.RunOnMain(func() { w.notify(msg, tone) })
				}
			},
		})
		w.collab = wc
	}
	return w.collab
}

func (wc *workspaceCollab) openPanel(active string) {
	wc.panelOpen = true
	wc.lastActiveTab = filepath.Clean(active)
	if active == "" {
		wc.lastActiveTab = ""
	}
	wc.code = inviteCode{}
	wc.codePath = ""
	wc.copiedPath = ""
	wc.copiedUntil = time.Time{}
	wc.problemPath = ""
	wc.problem = ""
	wc.renamingGuestID = ""
	wc.renameDraft = ""
	wc.renameAutoFocus = false
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) closePanel() {
	if !wc.panelOpen && wc.problem == "" && wc.code.link == "" {
		return
	}
	wc.panelOpen = false
	wc.keepPanelOnSwitch = false
	wc.code = inviteCode{}
	wc.codePath = ""
	wc.copiedPath = ""
	wc.copiedUntil = time.Time{}
	wc.problemPath = ""
	wc.problem = ""
	wc.renamingGuestID = ""
	wc.renameDraft = ""
	wc.renameAutoFocus = false
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) show(path string) {
	if path == "" {
		wc.closePanel()
		return
	}
	wc.openPanel(path)
}

// toggleCollab only opens or closes the collaboration panel; starting a session
// requires an explicit action inside the panel or from the sidebar menu.
func (w *Workspace) toggleCollab(path string) {
	if !w.collaborationEnabled() {
		return
	}
	wc := w.ensureCollab()
	if wc.panelOpen {
		wc.closePanel()
		return
	}
	wc.openPanel(path)
}

func (w *Workspace) startCollabForNote(path string) {
	if !w.collaborationEnabled() {
		return
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" {
		return
	}
	wc := w.ensureCollab()
	active := ""
	if cur := w.ActiveNotePath(); cur != "" {
		active = filepath.Clean(cur)
	}
	if active == clean {
		wc.openPanel(clean)
	}
	wc.start(clean)
}

func (w *Workspace) stopCollabForNote(path string) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || w.collab == nil {
		return
	}
	n := w.collab.notes[clean]
	if n == nil {
		return
	}
	snap := n.client.Snapshot()
	guest := snap.Mode == collab.ModePlan1Guest
	busy := snap.Phase == collab.PhaseConnecting
	w.collab.stop(clean)
	if !guest && !busy {
		w.notify(theme.Tr("协同已结束，原链接已失效", "Sharing ended. The link has expired."), "success")
	} else if guest {
		w.notify(theme.Tr("已退出协同", "Left collaboration"), "success")
	}
}

func (w *Workspace) copyCollabLinkForNote(path string) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || w.collab == nil {
		return
	}
	n := w.collab.notes[clean]
	if n == nil {
		return
	}
	w.collab.copyInvite(clean, n.client)
}

func (w *Workspace) stopCollabUnderDir(dir string) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || w.collab == nil {
		return
	}
	var targets []string
	for p := range w.collab.notes {
		if p != cleanDir && isSameOrDescendant(p, cleanDir) {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		return
	}
	for _, p := range targets {
		w.collab.stop(p)
	}
	w.notify(fmt.Sprintf(theme.Tr("已结束文件夹内 %d 篇笔记的协同", "Ended sharing for %d notes in folder"), len(targets)), "success")
}

func (wc *workspaceCollab) stopAll() {
	if len(wc.notes) == 0 {
		return
	}
	paths := make([]string, 0, len(wc.notes))
	for p := range wc.notes {
		paths = append(paths, p)
	}
	for _, p := range paths {
		wc.stop(p)
	}
	wc.closePanel()
	wc.w.notify(theme.Tr("已结束全部协同，原链接均已失效", "Ended all sharing. Previous links have expired."), "success")
}

func (wc *workspaceCollab) start(path string) {
	if wc.w.collab != wc || !wc.w.collaborationEnabled() {
		return
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" {
		wc.setProblem("", theme.Tr("请先打开一篇已保存的笔记。", "Open a saved note first."))
		return
	}
	if wc.notes[clean] != nil {
		return
	}
	w := wc.w
	w.mu.RLock()
	sess := w.sessions[clean]
	unsupported := w.virtualPreview[clean] || w.draftTabs[clean]
	w.mu.RUnlock()
	if unsupported || isDraftTabPath(clean) {
		wc.setProblem(clean, theme.Tr("请先打开一篇已保存的笔记。", "Open a saved note first."))
		return
	}
	var initialMD string
	if sess != nil {
		if w.noteSourceActive(clean) {
			w.syncNoteSourceBuffer()
		}
		initialMD = sess.Markdown()
	} else {
		if !files.IsMarkdown(clean) {
			wc.setProblem(clean, theme.Tr("仅支持对 Markdown 笔记开启协同。", "Collaboration is only available for Markdown notes."))
			return
		}
		raw, err := os.ReadFile(clean)
		if err != nil {
			wc.setProblem(clean, theme.Tr("无法读取笔记文件，请重试。", "Could not read the note file. Please try again."))
			return
		}
		initialMD = strings.ReplaceAll(string(raw), "\r\n", "\n")
	}
	wc.setProblem("", "")
	rc, err := wc.mgr.StartShare(clean, files.DisplayName(filepath.Base(clean)), initialMD)
	if err != nil {
		wc.setProblem(clean, err.Error())
		if !wc.panelOpen {
			w.setNotice(err.Error())
		}
		w.RequestRedraw()
		return
	}
	var pushedRev uint64
	if sess != nil {
		wc.provideBlocks(rc, sess)
		pushedRev = sess.DocRev()
	}
	wc.notes[clean] = &collabNote{
		client:        rc,
		session:       sess,
		startedAt:     time.Now(),
		lastPushedRev: pushedRev,
		lastStatAt:    time.Now(),
		lastDiskMD:    initialMD,
		copyOnConnect: true,
		lastHead:      -1,
		lastAnchor:    -1,
	}
	w.RequestRedraw()
}

func (wc *workspaceCollab) setProblem(path, msg string) {
	wc.problemPath = path
	wc.problem = msg
}

func (wc *workspaceCollab) copyInvite(path string, rc *collab.RoomClient) {
	clean := filepath.Clean(path)
	wc.copiedPath = ""
	wc.copiedUntil = time.Time{}
	wc.setProblem("", "")
	link := wc.mgr.BuildInviteURL(rc, rc.DefaultRole())
	active := ""
	if cur := wc.w.ActiveNotePath(); cur != "" {
		active = filepath.Clean(cur)
	}
	if wc.panelOpen && active == clean {
		wc.codePath = clean
		wc.code.set(link)
	}
	name := files.DisplayName(filepath.Base(clean))
	if link == "" {
		wc.setProblem(clean, theme.Tr("暂时无法生成链接，请检查网络后重试。", "Check your connection and try again."))
	} else if err := mygo.Clipboard.Write(transfer.TextData(link)); err != nil {
		wc.setProblem(clean, theme.Tr("协同已开启，链接复制失败，请再试一次。", "Sharing is on. Try copying the link again."))
	} else if wc.panelOpen {
		wc.copiedPath = clean
		wc.copiedUntil = time.Now().Add(2600 * time.Millisecond)
		if active != clean {
			wc.w.notify(fmt.Sprintf(theme.Tr("已复制「%s」的邀请链接", "Copied link for “%s”"), name), "success")
		}
	} else {
		wc.w.notify(fmt.Sprintf(theme.Tr("「%s」邀请链接已复制", "Link copied for “%s”"), name), "success")
	}
	if wc.problem != "" && !wc.panelOpen {
		wc.w.setNotice(wc.problem)
	}
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) stop(path string) {
	clean := filepath.Clean(path)
	n := wc.notes[clean]
	if n == nil {
		return
	}
	delete(wc.notes, clean)
	if wc.codePath == clean {
		wc.code = inviteCode{}
		wc.codePath = ""
	}
	if wc.copiedPath == clean {
		wc.copiedPath = ""
		wc.copiedUntil = time.Time{}
	}
	if wc.problemPath == clean {
		wc.setProblem("", "")
	}
	if n.session != nil {
		n.session.ClearCollabState()
	}
	room := n.client.Snapshot().RoomID
	wc.mgr.StopNoteCollab(clean)
	wc.remote.Delete(room)
	wc.awareness.Delete(room)
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) rebase(from, to string) {
	for path, n := range wc.notes {
		if next, ok := rebasePath(path, from, to); ok && next != path {
			cleanNext := filepath.Clean(next)
			wc.mgr.RebindNotePath(path, cleanNext, files.DisplayName(filepath.Base(cleanNext)))
			delete(wc.notes, path)
			wc.notes[cleanNext] = n
			if wc.codePath == path {
				wc.codePath = cleanNext
				wc.code = inviteCode{}
			}
			if wc.copiedPath == path {
				wc.copiedPath = cleanNext
			}
			if wc.problemPath == path {
				wc.problemPath = cleanNext
			}
		}
	}
}

func (wc *workspaceCollab) sortedNotePaths() []string {
	if len(wc.notes) == 0 {
		return nil
	}
	paths := make([]string, 0, len(wc.notes))
	for p := range wc.notes {
		paths = append(paths, p)
	}
	sort.Slice(paths, func(i, j int) bool {
		ni, nj := wc.notes[paths[i]], wc.notes[paths[j]]
		if !ni.startedAt.Equal(nj.startedAt) {
			return ni.startedAt.Before(nj.startedAt)
		}
		return paths[i] < paths[j]
	})
	return paths
}

func (w *Workspace) OpenCollabInviteURL(raw string) {
	link, err := collab.ParseCollabURL(raw)
	if err != nil {
		w.setNotice(theme.Tr("邀请链接不完整或无效，请向发起人索取新链接。", "Invalid invitation. Ask for a new link."))
		return
	}
	if !w.collaborationEnabled() {
		id := plugins.CollaborationEntry().ID
		if sup := w.Plugins(); sup != nil && sup.IsInstalled(id) {
			w.OpenSettings(w.modals.CollabTab)
		} else {
			w.OpenPluginStoreSource(id)
		}
		w.notify(theme.Tr("请先安装并启用「协同工作」，再打开邀请链接。", "Install and enable Collaboration, then reopen the invitation."), "info")
		return
	}
	w.modals.CloseSettings()
	w.exportCtrl.Close()
	w.historyView.Close()
	w.tabMenu.Close()
	wc := w.ensureCollab()
	wc.closePanel()
	wc.invite = &link
	w.RequestRedraw()
}

func (wc *workspaceCollab) join(link collab.CollabLink) {
	if wc.w.collab != wc || !wc.w.collaborationEnabled() {
		return
	}
	for path, n := range wc.notes {
		s := n.client.Snapshot()
		if s.RoomID == link.RoomID && s.Secret == link.Secret {
			if err := wc.w.OpenExternalFile(path); err != nil {
				wc.w.setNotice(err.Error())
			}
			return
		}
	}
	// Keep each accepted invitation separate from any previous local copy.
	// Only a single portable file name may come from the invitation.
	dir := filepath.Join(wc.w.dataDir, "collab-notes")
	if err := os.MkdirAll(dir, 0700); err != nil {
		wc.w.setNotice(err.Error())
		return
	}
	folder, err := os.MkdirTemp(dir, "note-")
	if err != nil {
		wc.w.setNotice(err.Error())
		return
	}
	name := strings.TrimSpace(link.NoteTitle)
	if name == "" || len(name) > 200 || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\:*?"<>|`) || strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0 || !filepath.IsLocal(name+".md") {
		name = theme.Tr("协同笔记", "Shared note")
	}
	path := filepath.Clean(filepath.Join(folder, name+".md"))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		_ = os.Remove(folder)
		wc.w.setNotice(err.Error())
		return
	}
	_ = f.Close()
	if err := wc.w.OpenExternalFile(path); err != nil {
		_ = os.Remove(path)
		_ = os.Remove(folder)
		wc.w.setNotice(err.Error())
		return
	}
	sess := wc.w.SessionFor(path)
	if sess == nil {
		wc.w.setNotice(theme.Tr("无法打开协同笔记", "Could not open the shared note"))
		return
	}
	rc, err := wc.mgr.JoinInviteLink(path, link.NoteTitle, link, "", "")
	if err != nil {
		wc.w.setNotice(err.Error())
		return
	}
	sess.SetCollabReadOnly(true)
	sess.SetRemoteBlocks(blockview.Catalog{}, rc.FetchPreview)
	wc.notes[path] = &collabNote{
		client:        rc,
		session:       sess,
		startedAt:     time.Now(),
		lastPushedRev: sess.DocRev(),
		lastStatAt:    time.Now(),
		joining:       true,
		lastHead:      -1,
		lastAnchor:    -1,
	}
	wc.openPanel(path)
}

func (w *Workspace) HasActiveCollab(path string) bool {
	return w != nil && w.collab != nil && w.collab.mgr.ClientForNote(path) != nil
}

func (w *Workspace) hasAnyActiveCollab() bool {
	return w != nil && w.collab != nil && len(w.collab.notes) > 0
}

func (w *Workspace) collabBadgeForPath(path string) collabBadgeState {
	if w == nil || w.collab == nil || path == "" {
		return collabBadgeNone
	}
	n := w.collab.notes[filepath.Clean(path)]
	if n == nil {
		return collabBadgeNone
	}
	if n.phase == collab.PhaseConnected || n.phase == collab.PhaseConnecting {
		return collabBadgeLive
	}
	return collabBadgePaused
}

func (w *Workspace) collabBadgeForDir(dir string) collabBadgeState {
	if w == nil || w.collab == nil || len(w.collab.notes) == 0 || dir == "" {
		return collabBadgeNone
	}
	cleanDir := filepath.Clean(dir)
	state := collabBadgeNone
	for p, n := range w.collab.notes {
		if p != cleanDir && isSameOrDescendant(p, cleanDir) {
			if n.phase == collab.PhaseConnected || n.phase == collab.PhaseConnecting {
				return collabBadgeLive
			}
			state = collabBadgePaused
		}
	}
	return state
}

func (w *Workspace) collabCountUnderDir(dir string) int {
	if w == nil || w.collab == nil || len(w.collab.notes) == 0 || dir == "" {
		return 0
	}
	cleanDir := filepath.Clean(dir)
	count := 0
	for p := range w.collab.notes {
		if p != cleanDir && isSameOrDescendant(p, cleanDir) {
			count++
		}
	}
	return count
}

func (w *Workspace) collabCanCopyLink(path string) bool {
	if w == nil || w.collab == nil || path == "" {
		return false
	}
	n := w.collab.notes[filepath.Clean(path)]
	if n == nil || n.phase != collab.PhaseConnected {
		return false
	}
	return n.client.Snapshot().Mode != collab.ModePlan1Guest
}

func (w *Workspace) collabIsGuest(path string) bool {
	if w == nil || w.collab == nil || path == "" {
		return false
	}
	n := w.collab.notes[filepath.Clean(path)]
	if n == nil {
		return false
	}
	return n.client.Snapshot().Mode == collab.ModePlan1Guest
}

func (w *Workspace) ForkAndMergeCollabDisk(path, disk string) (string, error) {
	if w != nil && w.collab != nil {
		if rc := w.collab.mgr.ClientForNote(path); rc != nil {
			md, _, err := rc.ForkAndMergeDisk(disk)
			return md, err
		}
	}
	return "", fmt.Errorf("当前笔记未开启协同")
}

func (w *Workspace) NotifyCollabDiskSaved(path string) {
	if w != nil && w.collab != nil {
		if rc := w.collab.mgr.ClientForNote(path); rc != nil {
			rc.MarkDiskSaved()
		}
	}
}

func (wc *workspaceCollab) persistBackgroundMarkdown(path, md string) {
	clean := filepath.Clean(path)
	if !files.IsMarkdown(clean) {
		return
	}
	go func() {
		wc.w.bgSaveMu.Lock()
		defer wc.w.bgSaveMu.Unlock()
		if _, err := os.Stat(clean); err != nil {
			return
		}
		if _, err := files.WriteNoteAtomic(clean, md); err != nil {
			files.LogWarnf("background collab save failed: path=%s err=%v", clean, err)
			return
		}
		wc.w.NotifyCollabDiskSaved(clean)
	}()
}

func (wc *workspaceCollab) syncNotes(tabs []string, active string) {
	cleanActive := ""
	if active != "" {
		cleanActive = filepath.Clean(active)
	}
	if wc.panelOpen && wc.lastActiveTab != cleanActive {
		if wc.keepPanelOnSwitch {
			wc.keepPanelOnSwitch = false
			wc.lastActiveTab = cleanActive
			wc.code = inviteCode{}
			wc.codePath = ""
		} else {
			wc.closePanel()
		}
	}
	now := time.Now()
	for path, n := range wc.notes {
		rc := n.client
		s := rc.Snapshot()

		wc.w.mu.RLock()
		sess := wc.w.sessions[path]
		open := sess != nil && slices.Contains(tabs, path)
		wc.w.mu.RUnlock()

		// Periodically check that hosted background files still exist on disk.
		if !open && s.Mode != collab.ModePlan1Guest && now.Sub(n.lastStatAt) >= 2*time.Second {
			n.lastStatAt = now
			if _, err := os.Stat(path); os.IsNotExist(err) {
				wc.stop(path)
				continue
			}
		}

		reattached := false
		if open {
			if n.session != sess {
				n.session = sess
				reattached = true
				n.lastAnchor, n.lastHead = -1, -1
				if s.Mode == collab.ModePlan1Guest {
					sess.SetRemoteBlocks(blockview.Catalog{}, rc.FetchPreview)
					n.nextCatalog = time.Time{}
				} else {
					wc.provideBlocks(rc, sess)
				}
			}
		} else if n.session != nil {
			n.session = nil
			n.lastAnchor, n.lastHead = -1, -1
		}

		changed := n.phase != s.Phase
		n.phase = s.Phase
		if changed && wc.codePath == path && s.Phase != collab.PhaseConnected {
			wc.code = inviteCode{}
			wc.codePath = ""
		}
		if open && s.Mode == collab.ModePlan1Guest && s.Phase == collab.PhaseConnected && (changed || reattached || now.After(n.nextCatalog)) {
			wc.fetchCatalog(n, changed || reattached)
		}
		if changed && s.Phase == collab.PhaseConnected {
			n.lastAnchor, n.lastHead = -1, -1
		}
		if n.copyOnConnect && s.Phase != collab.PhaseConnecting && (s.Phase != collab.PhaseReconnecting || !wc.panelOpen || cleanActive != path) {
			n.copyOnConnect = false
			if s.Phase == collab.PhaseConnected {
				wc.copyInvite(path, rc)
			}
		}
		_, remote := wc.remote.LoadAndDelete(s.RoomID)
		if open {
			if remote || reattached || (n.joining && s.Phase == collab.PhaseConnected) {
				md := rc.Markdown()
				if md != "" && sess.Markdown() != md {
					wc.w.mu.RLock()
					disk := wc.w.lastDiskMarkdown[path].editorText
					wc.w.mu.RUnlock()
					sess.ApplyCollabRemoteDoc(wc.w.codec.Parse(md), disk)
				}
				n.lastPushedRev = sess.DocRev()
				n.lastDiskMD = md
			}
			if n.joining && s.Phase == collab.PhaseConnected {
				n.joining = false
				if wc.panelOpen && cleanActive == path {
					wc.closePanel()
				}
			}
			sess.SetCollabReadOnly(n.joining || s.Role == collab.RoleView)
			if _, ok := wc.awareness.LoadAndDelete(s.RoomID); ok || changed || reattached || remote || n.lastPeerRev != sess.DocRev() {
				n.lastPeerRev = sess.DocRev()
				var peers []editor.CollabPeerOverlay
				for _, p := range s.Peers {
					if p.IsSelf || s.Phase != collab.PhaseConnected {
						continue
					}
					anchor, head, valid := rc.ResolveSelection(p)
					if !valid {
						continue
					}
					peers = append(peers, editor.CollabPeerOverlay{ClientID: p.PeerID, Name: wc.mgr.DisplayNameForGuest(p.GuestID, p.Name), ColorHex: p.ColorHex, Anchor: anchor, Head: head, Target: p.Target, ReadOnly: p.Role == collab.RoleView, LastSeen: p.LastSeen})
				}
				sess.SetCollabPeers(peers)
			}
		} else {
			wc.awareness.Delete(s.RoomID)
			if remote && s.Phase == collab.PhaseConnected {
				md := rc.Markdown()
				if md != "" && md != n.lastDiskMD {
					n.lastDiskMD = md
					wc.persistBackgroundMarkdown(path, md)
				}
			}
			if n.joining && s.Phase == collab.PhaseConnected {
				n.joining = false
			}
		}
	}
}

func (w *Workspace) syncCollabFrame(sess *editor.Session, path string) {
	if w.collab == nil || sess == nil || path == "" {
		return
	}
	n := w.collab.notes[filepath.Clean(path)]
	if n == nil || n.joining || sess != n.session {
		return
	}
	if rev := sess.DocRev(); rev != n.lastPushedRev && !sess.IsCollabReadOnly() {
		n.lastPushedRev = rev
		var md string
		if n.phase == collab.PhaseConnected {
			md = sess.CollabMarkdown()
		} else {
			md = sess.Markdown()
		}
		n.lastDiskMD = md
		n.client.PushLocalMarkdown(md)
	}
	if n.phase != collab.PhaseConnected {
		return
	}
	blk, off, aIdx, aOff, head, anchor, target := sess.CollabSelectionInfo()
	if anchor == n.lastAnchor && head == n.lastHead && target == n.lastTarget {
		return
	}
	// A click can be the last frame. Schedule the trailing update even when idle.
	if delay := 80*time.Millisecond - time.Since(n.lastCursorAt); delay > 0 {
		if !n.cursorWakePending {
			n.cursorWakePending = true
			time.AfterFunc(delay, w.RequestRedraw)
		}
		return
	}
	n.cursorWakePending = false
	n.lastAnchor, n.lastHead, n.lastTarget, n.lastCursorAt = anchor, head, target, time.Now()
	n.client.SendAwareness(blk, off, aIdx, aOff, head, anchor, target)
}

func (w *Workspace) collabSettingsChanged(open bool) {
	if open && !w.collaborationEnabled() {
		return
	}
	if open {
		wc := w.ensureCollab()
		cfg := wc.mgr.Config()
		wc.settings = &collabSettings{
			public:     cfg.PublicEnabled,
			server:     cfg.PublicServer,
			guestDrops: make(map[string]*bui.DropdownSelectState),
		}
		return
	}
	if wc := w.collab; wc != nil {
		if wc.settings != nil && wc.settings.cancel != nil {
			wc.settings.cancel()
		}
		wc.settings = nil
		reopen := wc.returnOpen
		path := wc.returnTo
		wc.returnTo = ""
		wc.returnOpen = false
		if reopen && !w.modals.IsSettingsOpen() {
			if path == "" || filepath.Clean(path) == filepath.Clean(w.ActiveNotePath()) {
				wc.openPanel(w.ActiveNotePath())
			}
		}
	}
}

func (wc *workspaceCollab) saveSettings(d *collabSettings) {
	if d.checking {
		return
	}
	if !d.public {
		wc.applyAccess(d)
		return
	}
	base, err := collab.PublicServerURL(d.server)
	if err != nil {
		d.problem = theme.Tr("请填写以 https:// 开头的自部署服务地址。", "Enter an HTTPS address for your server.")
		return
	}
	d.server = base
	d.checking = true
	d.problem = ""
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	d.cancel = cancel
	go func() {
		defer cancel()
		result := collab.TestServerQuick(ctx, base)
		wc.w.RunOnMain(func() {
			if wc.settings != d || wc.w.collab != wc || !wc.w.collaborationEnabled() {
				return
			}
			d.checking = false
			switch {
			case !result.HealthOK || result.ServerMode != "relay" && result.ServerMode != "standalone":
				d.problem = theme.Tr("无法连接自部署服务，请检查地址后重试。", "Could not reach your server. Check the address and try again.")
			case !result.ProtoOK:
				d.problem = theme.Tr("请先更新自部署服务，以便在发起人离线时暂停协同。", "Update the server to pause sharing when the host goes offline.")
			case !result.WebClient:
				d.problem = theme.Tr("无法打开网页版，请检查自部署服务是否已更新，并开放了 /collab/ 路径。", "Update the server and make sure /collab/ is accessible.")
			case !result.OK:
				d.problem = theme.Tr("连接失败，请稍后重试。", "Connection failed. Please try again.")
			default:
				wc.applyAccess(d)
			}
			wc.w.RequestRedraw()
		})
	}()
}

func (wc *workspaceCollab) applyAccess(d *collabSettings) {
	if err := wc.mgr.SaveAccess(d.public, d.server); err != nil {
		d.problem = theme.Tr("未能保存协同设置，请重试。", "Could not save sharing settings. Please retry.")
		return
	}
	path := ""
	if cur := wc.w.ActiveNotePath(); cur != "" {
		path = filepath.Clean(cur)
	}
	hosts := wc.mgr.HostedNotes()
	// Never publish other open notes to a newly selected public service.
	for _, p := range hosts {
		wc.stop(p)
	}
	wc.w.modals.CloseSettings()
	if path != "" && slices.Contains(hosts, path) {
		wc.openPanel(path)
		wc.start(path)
	}
	wc.w.RequestRedraw()
}

func (w *Workspace) ShutdownCollab() {
	if w != nil && w.collab != nil {
		wc := w.collab
		if wc.settings != nil && wc.settings.cancel != nil {
			wc.settings.cancel()
		}
		for _, n := range wc.notes {
			if n.session != nil {
				n.session.ClearCollabState()
			}
		}
		wc.mgr.Shutdown()
		w.collab = nil
	}
}

// SeedCollabPreview uses the real note and controls without writing to the clipboard.
func (w *Workspace) SeedCollabPreview(scene string) {
	if !w.collaborationEnabled() {
		return
	}
	wc := w.ensureCollab()
	path := ""
	if cur := w.ActiveNotePath(); cur != "" {
		path = filepath.Clean(cur)
	}
	switch scene {
	case "collab-plan2", "collab-settings":
		w.OpenSettings(w.modals.CollabTab)
		wc.settings.public = true
	case "collab-join":
		wc.invite = &collab.CollabLink{NoteTitle: files.DisplayName(filepath.Base(path)), ServerURL: "https://collab.example.com"}
	case "collab-plan1", "collab-start":
		wc.openPanel(path)
	default:
		if sess := w.ActiveSession(); sess != nil && path != "" {
			rc, err := wc.mgr.StartPlan1Host(path, files.DisplayName(filepath.Base(path)), sess.Markdown(), "")
			if err == nil {
				wc.provideBlocks(rc, sess)
				wc.notes[path] = &collabNote{
					client:        rc,
					session:       sess,
					startedAt:     time.Now(),
					lastPushedRev: sess.DocRev(),
					lastStatAt:    time.Now(),
					lastDiskMD:    sess.Markdown(),
				}
			}
		}
		wc.openPanel(path)
		wc.copiedPath = path
		wc.copiedUntil = time.Now().Add(time.Minute)
	}
	w.RequestRedraw()
}
