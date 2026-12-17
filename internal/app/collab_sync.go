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
	folders           map[string]*collabFolder
	remote, awareness sync.Map
	panelOpen         bool
	introOffer        bool
	activeFolderPanel string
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
	qrZoomed          bool
}

type collabFolder struct {
	dir              string
	client           *collab.RoomClient
	startedAt        time.Time
	phase            collab.ConnectionPhase
	copyOnConnect    bool
	lastScanAt       time.Time
	lastManifestSig  string
	noteCount        int
	childPaths       map[string]bool
	lastSelfRelPath  string
	lastSelfEditing  bool
	lastSelfActivity string
	lastPresenceAt   time.Time
}

type collabNote struct {
	client                 *collab.RoomClient
	session                *editor.Session
	ownedByFolder          string
	startedAt              time.Time
	lastPeerRev            uint64
	lastPushedRev          uint64
	lastCursorAt           time.Time
	lastStatAt             time.Time
	lastDiskMD             string
	lastTarget             string
	lastEditing            bool
	lastActivity           string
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
		wc := &workspaceCollab{
			w:       w,
			notes:   make(map[string]*collabNote),
			folders: make(map[string]*collabFolder),
		}
		wc.mgr = collab.NewManager(w.dataDir, updater.CurrentVersion(), collab.RoomClientCallbacks{
			OnRemoteMarkdown: func(_, room, _ string) { wc.remote.Store(room, true); w.RequestRedraw() },
			OnAwareness:      func(_, room string) { wc.awareness.Store(room, true); w.RequestRedraw() },
			OnStateChanged:   func(_, _ string) { w.RequestRedraw() },
			OnNotification: func(msg, tone string) {
				if msg != "" {
					w.RunOnMain(func() { w.notify(msg, tone) })
				}
			},
			OnFolderOpen: func(folderRC *collab.RoomClient, peerID string, seq uint64, relPath string) {
				if folderRC == nil {
					return
				}
				folderDir := folderRC.Snapshot().NotePath
				w.RunOnMain(func() {
					if w.collab == wc {
						wc.handleFolderOpen(folderDir, folderRC, peerID, seq, relPath)
					}
				})
			},
		})
		w.collab = wc
	}
	return w.collab
}

func (wc *workspaceCollab) openPanel(active string) {
	wc.panelOpen = true
	wc.activeFolderPanel = ""
	wc.lastActiveTab = filepath.Clean(active)
	if active == "" {
		wc.lastActiveTab = ""
	}
	wc.code = inviteCode{}
	wc.codePath = ""
	wc.qrZoomed = false
	wc.copiedPath = ""
	wc.copiedUntil = time.Time{}
	wc.problemPath = ""
	wc.problem = ""
	wc.renamingGuestID = ""
	wc.renameDraft = ""
	wc.renameAutoFocus = false
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) openFolderPanel(dir string) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" {
		return
	}
	wc.panelOpen = true
	wc.activeFolderPanel = cleanDir
	if cur := wc.w.ActiveNotePath(); cur != "" {
		wc.lastActiveTab = filepath.Clean(cur)
	} else {
		wc.lastActiveTab = ""
	}
	wc.code = inviteCode{}
	wc.codePath = ""
	wc.qrZoomed = false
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
	wc.dismissIntro()
	wc.panelOpen = false
	wc.activeFolderPanel = ""
	wc.keepPanelOnSwitch = false
	wc.code = inviteCode{}
	wc.codePath = ""
	wc.qrZoomed = false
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
	// Only an explicit titlebar / Tools action claims the first-use cover.
	// Invitations, sidebar actions and restoring settings must not consume it.
	wc.introOffer = claimReleaseNotice(w.dataDir, theme.Tr("collab-intro-v2", "collab-intro-v2-en"))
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
	if w.collab.folders[cleanDir] != nil {
		w.stopCollabFolder(cleanDir)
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

func (w *Workspace) startCollabForFolder(dir string) {
	if !w.collaborationEnabled() {
		return
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" {
		return
	}
	wc := w.ensureCollab()
	if wc.folders[cleanDir] != nil {
		wc.openFolderPanel(cleanDir)
		return
	}
	wc.startFolder(cleanDir)
	wc.openFolderPanel(cleanDir)
}

func (w *Workspace) copyCollabLinkForFolder(dir string) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || w.collab == nil {
		return
	}
	f := w.collab.folders[cleanDir]
	if f == nil {
		return
	}
	w.collab.copyFolderInvite(cleanDir, f.client)
}

func (w *Workspace) stopCollabFolder(dir string) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || w.collab == nil {
		return
	}
	if w.collab.folders[cleanDir] == nil {
		return
	}
	name := filepath.Base(cleanDir)
	w.collab.stopFolder(cleanDir)
	w.notify(fmt.Sprintf(theme.Tr("文件夹「%s」协同已结束，原链接已失效", "Folder sharing ended for “%s”."), name), "success")
}

func (w *Workspace) collabFolderActive(dir string) bool {
	if w == nil || w.collab == nil || dir == "" {
		return false
	}
	return w.collab.folders[filepath.Clean(dir)] != nil
}

func (w *Workspace) collabFolderCanCopyLink(dir string) bool {
	if w == nil || w.collab == nil || dir == "" {
		return false
	}
	f := w.collab.folders[filepath.Clean(dir)]
	return f != nil && f.phase == collab.PhaseConnected
}

func (wc *workspaceCollab) stopAll() {
	if len(wc.notes) == 0 && len(wc.folders) == 0 {
		return
	}
	folderDirs := make([]string, 0, len(wc.folders))
	for d := range wc.folders {
		folderDirs = append(folderDirs, d)
	}
	for _, d := range folderDirs {
		wc.stopFolder(d)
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

func (wc *workspaceCollab) startFolder(dir string) {
	if wc.w.collab != wc || !wc.w.collaborationEnabled() {
		return
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" {
		return
	}
	if wc.folders[cleanDir] != nil {
		return
	}
	manifest, sig, err := collab.ScanFolderManifest(cleanDir, wc.mgr.DefaultRole())
	if err != nil {
		wc.setProblem(cleanDir, err.Error())
		if !wc.panelOpen {
			wc.w.setNotice(err.Error())
		}
		wc.w.RequestRedraw()
		return
	}
	wc.setProblem("", "")
	rc, err := wc.mgr.StartFolderShare(cleanDir, filepath.Base(cleanDir))
	if err != nil {
		wc.setProblem(cleanDir, err.Error())
		if !wc.panelOpen {
			wc.w.setNotice(err.Error())
		}
		wc.w.RequestRedraw()
		return
	}
	_ = rc.PublishFolderManifest(manifest)
	noteCount := 0
	for _, e := range manifest.Entries {
		if !e.IsDir {
			noteCount++
		}
	}
	wc.folders[cleanDir] = &collabFolder{
		dir:             cleanDir,
		client:          rc,
		startedAt:       time.Now(),
		copyOnConnect:   true,
		lastScanAt:      time.Now(),
		lastManifestSig: sig,
		noteCount:       noteCount,
		childPaths:      make(map[string]bool),
	}
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) stopFolder(dir string) {
	cleanDir := filepath.Clean(dir)
	f := wc.folders[cleanDir]
	if f == nil {
		return
	}
	delete(wc.folders, cleanDir)
	if wc.activeFolderPanel == cleanDir {
		wc.activeFolderPanel = ""
	}
	if wc.codePath == cleanDir {
		wc.code = inviteCode{}
		wc.codePath = ""
	}
	if wc.copiedPath == cleanDir {
		wc.copiedPath = ""
		wc.copiedUntil = time.Time{}
	}
	if wc.problemPath == cleanDir {
		wc.setProblem("", "")
	}
	for childPath := range f.childPaths {
		if cn := wc.notes[childPath]; cn != nil && cn.ownedByFolder == cleanDir {
			wc.stop(childPath)
		}
	}
	wc.mgr.StopFolderShare(cleanDir)
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) copyFolderInvite(dir string, rc *collab.RoomClient) {
	cleanDir := filepath.Clean(dir)
	wc.copiedPath = ""
	wc.copiedUntil = time.Time{}
	wc.setProblem("", "")
	link := wc.mgr.BuildFolderInviteURL(rc, rc.DefaultRole())
	if wc.panelOpen && wc.activeFolderPanel == cleanDir {
		wc.codePath = cleanDir
		wc.code.set(link)
	}
	name := filepath.Base(cleanDir)
	if link == "" {
		wc.setProblem(cleanDir, theme.Tr("暂时无法生成链接，请检查网络后重试。", "Check your connection and try again."))
	} else if err := mygo.Clipboard.Write(transfer.TextData(link)); err != nil {
		wc.setProblem(cleanDir, theme.Tr("文件夹协同已开启，链接复制失败，请再试一次。", "Folder sharing is on. Try copying the link again."))
	} else if wc.panelOpen {
		wc.copiedPath = cleanDir
		wc.copiedUntil = time.Now().Add(2600 * time.Millisecond)
		if wc.activeFolderPanel != cleanDir {
			wc.w.notify(fmt.Sprintf(theme.Tr("已复制文件夹「%s」的协同链接", "Copied link for folder “%s”"), name), "success")
		}
	} else {
		wc.w.notify(fmt.Sprintf(theme.Tr("文件夹「%s」协同链接已复制", "Link copied for folder “%s”"), name), "success")
	}
	if wc.problem != "" && !wc.panelOpen {
		wc.w.setNotice(wc.problem)
	}
	wc.w.RequestRedraw()
}

func (wc *workspaceCollab) setFolderDefaultRole(f *collabFolder, role collab.RoomRole) {
	if f == nil {
		return
	}
	wc.mgr.SetDefaultRole(role)
	f.client.SetDefaultRole(role)
	for childPath := range f.childPaths {
		if cn := wc.notes[childPath]; cn != nil {
			cn.client.SetDefaultRole(role)
		}
	}
	if manifest, sig, err := collab.ScanFolderManifest(f.dir, role); err == nil {
		f.lastManifestSig = sig
		_ = f.client.PublishFolderManifest(manifest)
	}
}

func (wc *workspaceCollab) kickFolderPeer(f *collabFolder, peerID, guestID, reason string) {
	if f == nil {
		return
	}
	f.client.KickPeer(peerID, guestID, reason)
	for childPath := range f.childPaths {
		if cn := wc.notes[childPath]; cn != nil {
			cn.client.KickPeer(peerID, guestID, reason)
		}
	}
}

func (wc *workspaceCollab) handleFolderOpen(folderDir string, folderRC *collab.RoomClient, peerID string, seq uint64, relPath string) {
	cleanDir := filepath.Clean(folderDir)
	f := wc.folders[cleanDir]
	if f == nil || f.client != folderRC {
		return
	}
	absPath, err := collab.SafeJoinFolderRel(cleanDir, relPath)
	if err != nil {
		_ = folderRC.SendFolderReady(peerID, seq, collab.FolderOpenResponse{
			RelPath: relPath,
			Error:   err.Error(),
		})
		return
	}
	cn := wc.notes[absPath]
	if cn == nil {
		var startErr error
		cn, startErr = wc.startChildNoteForFolder(f, absPath)
		if startErr != nil {
			_ = folderRC.SendFolderReady(peerID, seq, collab.FolderOpenResponse{
				RelPath: relPath,
				Error:   startErr.Error(),
			})
			return
		}
	}
	childRC := cn.client
	title := files.DisplayName(filepath.Base(absPath))
	go func() {
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			snap := childRC.Snapshot()
			if snap.Phase == collab.PhaseConnected {
				key := snap.Secret
				role := snap.DefaultRole
				if role == collab.RoleView {
					// Use read-only secret when default is view, relay still grants edit if guest has override.
					if keys, kErr := collab.DeriveRoomKeys(snap.RoomID, snap.Secret); kErr == nil {
						key = keys.ReadOnlySecret()
					}
				}
				_ = folderRC.SendFolderReady(peerID, seq, collab.FolderOpenResponse{
					RelPath: relPath,
					Title:   title,
					RoomID:  snap.RoomID,
					Key:     key,
					Role:    role,
				})
				return
			}
			if snap.Phase == collab.PhaseRevoked || snap.Phase == collab.PhaseError || snap.Phase == collab.PhaseDisconnected {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		_ = folderRC.SendFolderReady(peerID, seq, collab.FolderOpenResponse{
			RelPath: relPath,
			Error:   "打开笔记超时，请重试",
		})
	}()
}

func (wc *workspaceCollab) startChildNoteForFolder(f *collabFolder, absPath string) (*collabNote, error) {
	clean := filepath.Clean(absPath)
	if existing := wc.notes[clean]; existing != nil {
		f.childPaths[clean] = true
		return existing, nil
	}
	w := wc.w
	w.mu.RLock()
	sess := w.sessions[clean]
	w.mu.RUnlock()

	var initialMD string
	if sess != nil {
		if w.noteSourceActive(clean) {
			w.syncNoteSourceBuffer()
		}
		initialMD = sess.Markdown()
	} else {
		raw, err := os.ReadFile(clean)
		if err != nil {
			return nil, fmt.Errorf("无法读取笔记文件")
		}
		initialMD = strings.ReplaceAll(string(raw), "\r\n", "\n")
	}
	rc, err := wc.mgr.StartShareWithRole(clean, files.DisplayName(filepath.Base(clean)), initialMD, f.client.DefaultRole())
	if err != nil {
		return nil, err
	}
	var pushedRev uint64
	if sess != nil {
		wc.provideBlocks(rc, sess)
		pushedRev = sess.DocRev()
	}
	cn := &collabNote{
		client:        rc,
		session:       sess,
		ownedByFolder: f.dir,
		startedAt:     time.Now(),
		lastPushedRev: pushedRev,
		lastStatAt:    time.Now(),
		lastDiskMD:    initialMD,
		copyOnConnect: false,
		lastHead:      -1,
		lastAnchor:    -1,
	}
	wc.notes[clean] = cn
	f.childPaths[clean] = true
	w.RequestRedraw()
	return cn, nil
}

func (wc *workspaceCollab) sortedFolderDirs() []string {
	if len(wc.folders) == 0 {
		return nil
	}
	dirs := make([]string, 0, len(wc.folders))
	for d := range wc.folders {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool {
		fi, fj := wc.folders[dirs[i]], wc.folders[dirs[j]]
		if !fi.startedAt.Equal(fj.startedAt) {
			return fi.startedAt.Before(fj.startedAt)
		}
		return dirs[i] < dirs[j]
	})
	return dirs
}

func (wc *workspaceCollab) owningFolderForNote(path string) *collabFolder {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || len(wc.folders) == 0 {
		return nil
	}
	var best *collabFolder
	for dir, f := range wc.folders {
		if clean != dir && isSameOrDescendant(clean, dir) {
			if best == nil || len(dir) > len(best.dir) {
				best = f
			}
		}
	}
	return best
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
	unsupported := w.draftTabs[clean]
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
	for dir, f := range wc.folders {
		if next, ok := rebasePath(dir, from, to); ok && next != dir {
			cleanNext := filepath.Clean(next)
			wc.mgr.RebindFolderPath(dir, cleanNext, filepath.Base(cleanNext))
			delete(wc.folders, dir)
			f.dir = cleanNext
			rebuiltChildren := make(map[string]bool, len(f.childPaths))
			for cp := range f.childPaths {
				if cn, ok := rebasePath(cp, from, to); ok {
					rebuiltChildren[filepath.Clean(cn)] = true
				} else {
					rebuiltChildren[cp] = true
				}
			}
			f.childPaths = rebuiltChildren
			wc.folders[cleanNext] = f
			if wc.activeFolderPanel == dir {
				wc.activeFolderPanel = cleanNext
			}
			if wc.codePath == dir {
				wc.codePath = cleanNext
				wc.code = inviteCode{}
			}
		}
	}
	for path, n := range wc.notes {
		if n.ownedByFolder != "" {
			if nextDir, ok := rebasePath(n.ownedByFolder, from, to); ok {
				n.ownedByFolder = filepath.Clean(nextDir)
			}
		}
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
	return w != nil && w.collab != nil && (len(w.collab.notes) > 0 || len(w.collab.folders) > 0)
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
	if w == nil || w.collab == nil || (len(w.collab.notes) == 0 && len(w.collab.folders) == 0) || dir == "" {
		return collabBadgeNone
	}
	cleanDir := filepath.Clean(dir)
	if f := w.collab.folders[cleanDir]; f != nil {
		if f.phase == collab.PhaseConnected || f.phase == collab.PhaseConnecting {
			return collabBadgeLive
		}
		return collabBadgePaused
	}
	state := collabBadgeNone
	for d, f := range w.collab.folders {
		if d != cleanDir && isSameOrDescendant(d, cleanDir) {
			if f.phase == collab.PhaseConnected || f.phase == collab.PhaseConnecting {
				return collabBadgeLive
			}
			state = collabBadgePaused
		}
	}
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
	for dir, f := range wc.folders {
		s := f.client.Snapshot()
		changed := f.phase != s.Phase
		f.phase = s.Phase
		if changed && wc.codePath == dir && s.Phase != collab.PhaseConnected {
			wc.code = inviteCode{}
			wc.codePath = ""
		}
		if f.copyOnConnect && s.Phase != collab.PhaseConnecting && (s.Phase != collab.PhaseReconnecting || !wc.panelOpen || wc.activeFolderPanel != dir) {
			f.copyOnConnect = false
			if s.Phase == collab.PhaseConnected {
				wc.copyFolderInvite(dir, f.client)
			}
		}
		if now.Sub(f.lastScanAt) >= 2500*time.Millisecond {
			f.lastScanAt = now
			manifest, sig, err := collab.ScanFolderManifest(dir, f.client.DefaultRole())
			if err != nil {
				wc.stopFolder(dir)
				continue
			}
			if sig != f.lastManifestSig {
				f.lastManifestSig = sig
				count := 0
				for _, e := range manifest.Entries {
					if !e.IsDir {
						count++
					}
				}
				f.noteCount = count
				_ = f.client.PublishFolderManifest(manifest)
			}
		}
	}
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
				var selfPeerID string
				for _, p := range s.Peers {
					if p.IsSelf {
						selfPeerID = p.PeerID
						continue
					}
					if s.Phase != collab.PhaseConnected {
						continue
					}
					anchor, head, valid := rc.ResolveSelection(p)
					if !valid {
						if !strings.HasPrefix(p.Target, "title:") {
							continue
						}
						anchor, head = 0, 0
					}
					peers = append(peers, editor.CollabPeerOverlay{
						ClientID:  p.PeerID,
						Name:      wc.mgr.DisplayNameForGuest(p.GuestID, p.Name),
						ColorHex:  p.ColorHex,
						Anchor:    anchor,
						Head:      head,
						Target:    p.Target,
						ReadOnly:  p.Role == collab.RoleView,
						Editing:   p.Editing,
						EditingAt: p.EditingAt,
						Activity:  p.Activity,
						LastSeen:  p.LastSeen,
					})
				}
				sess.SetCollabLocalClientID(selfPeerID)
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

func (w *Workspace) collabPeersForPath(path string) []collab.PeerCursor {
	if w.collab == nil || path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	seen := make(map[string]collab.PeerCursor)
	if n := w.collab.notes[clean]; n != nil && n.phase == collab.PhaseConnected {
		for _, p := range n.client.Snapshot().Peers {
			if p.IsSelf {
				continue
			}
			k := p.GuestID
			if k == "" {
				k = p.PeerID
			}
			seen[k] = p
		}
	}
	for dir, f := range w.collab.folders {
		if f.phase != collab.PhaseConnected || !isSameOrDescendant(clean, dir) {
			continue
		}
		rel, err := filepath.Rel(dir, clean)
		if err != nil {
			continue
		}
		slashRel := filepath.ToSlash(rel)
		for _, p := range f.client.Snapshot().Peers {
			if p.IsSelf || p.ActiveRelPath != slashRel {
				continue
			}
			k := p.GuestID
			if k == "" {
				k = p.PeerID
			}
			if _, exists := seen[k]; !exists {
				seen[k] = p
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]collab.PeerCursor, 0, len(seen))
	for _, p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PeerID < out[j].PeerID })
	return out
}

func (w *Workspace) syncCollabFrame(sess *editor.Session, path string) {
	if w.collab == nil || sess == nil || path == "" {
		return
	}
	clean := filepath.Clean(path)
	loc := sess.CollabLocalState()

	// Broadcast the host's active note and editing status to any covering shared folder room,
	// even if no guest has opened this specific child note yet.
	for dir, f := range w.collab.folders {
		if f.phase != collab.PhaseConnected || !isSameOrDescendant(clean, dir) {
			continue
		}
		rel, err := filepath.Rel(dir, clean)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		slashRel := filepath.ToSlash(rel)
		if slashRel != f.lastSelfRelPath || loc.Editing != f.lastSelfEditing || loc.Activity != f.lastSelfActivity {
			if time.Since(f.lastPresenceAt) >= 120*time.Millisecond || slashRel != f.lastSelfRelPath {
				f.lastSelfRelPath = slashRel
				f.lastSelfEditing = loc.Editing
				f.lastSelfActivity = loc.Activity
				f.lastPresenceAt = time.Now()
				f.client.SendFolderPresence(slashRel, loc.Editing, loc.Activity)
			}
		}
	}

	n := w.collab.notes[clean]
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
	if loc.U16Anchor == n.lastAnchor && loc.U16Head == n.lastHead && loc.Target == n.lastTarget && loc.Editing == n.lastEditing && loc.Activity == n.lastActivity {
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
	n.lastAnchor, n.lastHead, n.lastTarget = loc.U16Anchor, loc.U16Head, loc.Target
	n.lastEditing, n.lastActivity, n.lastCursorAt = loc.Editing, loc.Activity, time.Now()
	n.client.SendAwareness(loc.BlockIdx, loc.FocusOff, loc.AnchorIdx, loc.AnchorOff, loc.U16Head, loc.U16Anchor, loc.Target, loc.Editing, loc.Activity)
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
	folderHosts := wc.mgr.HostedFolders()
	// Never publish other open notes or folders to a newly selected public service.
	for _, d := range folderHosts {
		wc.stopFolder(d)
	}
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
		wc.dismissIntro()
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
