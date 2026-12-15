package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// WorkspaceOptions controls how a Workspace hydrates on construction.
type WorkspaceOptions struct {
	// DeferredStartup renders an instant empty main shell on frame 1 with zero
	// animations, then asynchronously loads the notebook tree and active note
	// and transitions them in with a GPU-composited entrance before waking
	// background subsystems (fonts, plugins, MCP, search index, updater).
	DeferredStartup bool
}

type startupPhase int32

const (
	startupPhaseReady   startupPhase = 0
	startupPhaseShell   startupPhase = 1
	startupPhaseLoading startupPhase = 2
	startupPhaseReveal  startupPhase = 3
)

const (
	startupShellSettleDelay   = 16 * time.Millisecond
	startupHydrationSoftCap   = 180 * time.Millisecond
	startupRevealTotalDur     = 320 * time.Millisecond
	startupRevealChromeDur    = 190 * time.Millisecond
	startupRevealSidebarStart = 35 * time.Millisecond
	startupRevealSidebarDur   = 200 * time.Millisecond
	startupRevealContentStart = 65 * time.Millisecond
	startupRevealContentDur   = 210 * time.Millisecond
	startupRevealDecoStart    = 110 * time.Millisecond
	startupRevealDecoDur      = 210 * time.Millisecond
)

type startupRevealFrame struct {
	Active   bool
	ChromeP  float32
	SidebarP float32
	ContentP float32
	DecoP    float32
}

type startupState struct {
	deferred       bool
	phase          atomic.Int32
	shellOnce      sync.Once
	revealStart    atomic.Int64
	bgOnce         sync.Once
	closed         atomic.Bool
	mu             sync.Mutex
	onContentReady func()
	onPostReveal   func()
}

// SetStartupHooks registers callbacks invoked by the deferred startup pipeline
// once core content is ready (for launch args/deep links) and once the entrance
// animation completes (for non-critical background services).
func (w *Workspace) SetStartupHooks(onContentReady, onPostReveal func()) {
	w.startup.mu.Lock()
	w.startup.onContentReady = onContentReady
	w.startup.onPostReveal = onPostReveal
	w.startup.mu.Unlock()
}

// DeferredStartup reports whether this workspace was constructed in staged startup mode.
func (w *Workspace) DeferredStartup() bool {
	return w != nil && w.startup.deferred
}

func (w *Workspace) startupPhase() startupPhase {
	if w == nil || !w.startup.deferred {
		return startupPhaseReady
	}
	return startupPhase(w.startup.phase.Load())
}

func (w *Workspace) isStartupEmptyShell() bool {
	p := w.startupPhase()
	return p == startupPhaseShell || p == startupPhaseLoading
}

func (w *Workspace) isStartupSettled() bool {
	return w.startupPhase() == startupPhaseReady
}

func (w *Workspace) stopStartupPipeline() {
	if w == nil {
		return
	}
	w.startup.closed.Store(true)
}

func easeOutCubic(u float32) float32 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	inv := 1 - u
	return 1 - inv*inv*inv
}

func revealCurve(elapsed, start, dur time.Duration) float32 {
	if elapsed <= start {
		return 0
	}
	if dur <= 0 || elapsed >= start+dur {
		return 1
	}
	return easeOutCubic(float32(elapsed-start) / float32(dur))
}

func (w *Workspace) stepStartupReveal(c *ui.Context) startupRevealFrame {
	if w.startupPhase() != startupPhaseReveal {
		return startupRevealFrame{ChromeP: 1, SidebarP: 1, ContentP: 1, DecoP: 1}
	}
	if c.Preferences().ReduceMotion {
		w.finishStartupReveal()
		return startupRevealFrame{ChromeP: 1, SidebarP: 1, ContentP: 1, DecoP: 1}
	}
	started := w.startup.revealStart.Load()
	now := time.Now().UnixNano()
	if started <= 0 {
		started = now
		w.startup.revealStart.Store(started)
	}
	elapsed := time.Duration(max(now-started, 0))
	if elapsed >= startupRevealTotalDur {
		w.finishStartupReveal()
		return startupRevealFrame{ChromeP: 1, SidebarP: 1, ContentP: 1, DecoP: 1}
	}
	c.AnimationFrame()
	return startupRevealFrame{
		Active:   true,
		ChromeP:  revealCurve(elapsed, 0, startupRevealChromeDur),
		SidebarP: revealCurve(elapsed, startupRevealSidebarStart, startupRevealSidebarDur),
		ContentP: revealCurve(elapsed, startupRevealContentStart, startupRevealContentDur),
		DecoP:    revealCurve(elapsed, startupRevealDecoStart, startupRevealDecoDur),
	}
}

func (w *Workspace) finishStartupReveal() {
	if !w.startup.phase.CompareAndSwap(int32(startupPhaseReveal), int32(startupPhaseReady)) {
		return
	}
	files.LogInfof("startup phase: reveal_done=%dms", time.Since(processStartedAt).Milliseconds())
	w.triggerPostRevealWarmup()
}

// markStartupShellPainted records the first empty-shell paint and schedules
// Phase 2 async hydration after one vsync so the empty frame reaches the screen
// before any disk I/O or animation CPU wakes up.
func (w *Workspace) markStartupShellPainted() {
	w.startup.shellOnce.Do(func() {
		d := time.Since(processStartedAt)
		if d < 0 {
			d = 0
		}
		w.startupNanos.Store(d.Nanoseconds())
		files.LogInfof("startup phase: shell_painted=%dms", d.Milliseconds())
		time.AfterFunc(startupShellSettleDelay, func() {
			if w.startup.closed.Load() {
				return
			}
			w.startup.phase.CompareAndSwap(int32(startupPhaseShell), int32(startupPhaseLoading))
			go w.runStartupContentHydration()
		})
	})
}

func (w *Workspace) runStartupContentHydration() {
	if w.startup.closed.Load() {
		return
	}

	w.mu.RLock()
	startupRoot := w.state.Folder
	rawTabs := append([]string(nil), w.state.OpenTabs...)
	rawActive := w.state.ActiveTab
	persistedBindings := make(map[string]model.PersistedTabBinding, len(w.state.TabBindings))
	for k, v := range w.state.TabBindings {
		persistedBindings[k] = v
	}
	opts := w.scanOptionsLocked()
	w.mu.RUnlock()

	// Fast in-memory sanitization of tab list without blocking on per-tab os.Stat.
	cleanTabs := make([]string, 0, len(rawTabs))
	seen := make(map[string]bool, len(rawTabs))
	for _, p := range rawTabs {
		if strings.TrimSpace(p) == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		cleanTabs = append(cleanTabs, clean)
	}
	active := ""
	if strings.TrimSpace(rawActive) != "" {
		active = filepath.Clean(rawActive)
		if !seen[active] {
			active = ""
		}
	}
	if active == "" && len(cleanTabs) > 0 {
		active = cleanTabs[0]
	}

	treeDone := make(chan struct{})
	noteDone := make(chan struct{})

	var (
		startupMove  string
		rootAvail    bool
		usedSnapshot bool
	)

	// Branch A: Notebook root reconciliation + instant tree snapshot (or live scan).
	go func() {
		defer close(treeDone)
		if startupRoot == "" || w.startup.closed.Load() {
			return
		}
		move, avail := w.reconcileNotebookRoot(startupRoot)
		if move != "" && !w.rebaseNotebookRoot(startupRoot, move) {
			move = ""
		}
		effectiveRoot := startupRoot
		if move != "" {
			effectiveRoot = move
		}
		if avail && move == "" {
			w.bindNotebookTracker(effectiveRoot)
		}
		startupMove, rootAvail = move, avail
		if !avail && move == "" {
			return
		}
		if cached, ok := files.LoadTreeSnapshot(w.dataDir, effectiveRoot, opts); ok {
			w.mu.Lock()
			if w.state.Folder == effectiveRoot && w.entries == nil {
				w.entries = cached
				w.entriesRevision++
				usedSnapshot = true
			}
			w.mu.Unlock()
			return
		}
		w.rescanNotebook()
	}()

	// Branch B: Load ONLY the active tab off the main thread (read + Markdown AST parse).
	type activeResult struct {
		clean     string
		cf        *model.ClassifiedFile
		binding   *model.VerifiedFileTarget
		prep      *model.PreparedTabTarget
		payload   *preparedNoteLoad
		failed    bool
	}
	var actRes activeResult
	go func() {
		defer close(noteDone)
		if active == "" || w.startup.closed.Load() {
			return
		}
		actRes.clean = active
		if pb, hasPB := persistedBindings[active]; hasPB && (pb.ConfineRoot != "" || pb.FileIdentity != "") {
			if pb.ConfineRoot != "" {
				if pb.ConfineRel != "" && pb.RootIdentity != "" && pb.FileIdentity != "" {
					if cf, fInfo, fID, rInfo, rID, err := files.ClassifyFileInRoot(
						pb.ConfineRoot, pb.ConfineRel, nil, pb.RootIdentity, nil, pb.FileIdentity,
					); err == nil {
						b := model.VerifiedFileTarget{
							AbsPath:         active,
							ConfineRoot:     pb.ConfineRoot,
							ConfineRel:      pb.ConfineRel,
							ConfineRootInfo: rInfo,
							FileInfo:        fInfo,
							RootIdentity:    rID,
							FileIdentity:    fID,
							EnforceIdentity: true,
						}
						noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(active, startupRoot)
						prep := model.PreparedTabTarget{
							TabPath:           active,
							Verified:          b,
							NoteDir:           noteDir,
							NoteDirInfo:       noteDirInfo,
							ProjRoot:          projRoot,
							ProjRootInfo:      projRootInfo,
							NoteBelongsToProj: belongs,
						}
						actRes.cf, actRes.binding, actRes.prep = &cf, &b, &prep
						return
					}
				}
				actRes.failed = true
				return
			}
			f, fInfo, err := files.OpenRegularNonBlockNoFollow(active)
			if err != nil {
				actRes.failed = true
				return
			}
			okID := files.FileIdentityMatches(fInfo, f, pb.FileIdentity)
			var cf model.ClassifiedFile
			var cfErr error
			if okID {
				cf, cfErr = files.ClassifyFileHandle(active, f, fInfo)
			}
			_ = f.Close()
			if !okID || cfErr != nil {
				actRes.failed = true
				return
			}
			b := model.VerifiedFileTarget{
				AbsPath:         active,
				FileInfo:        fInfo,
				FileIdentity:    pb.FileIdentity,
				EnforceIdentity: true,
			}
			noteDir, noteDirInfo, projRoot, projRootInfo, belongs := capturePathScopeAnchor(active, startupRoot)
			prep := model.PreparedTabTarget{
				TabPath:           active,
				Verified:          b,
				NoteDir:           noteDir,
				NoteDirInfo:       noteDirInfo,
				ProjRoot:          projRoot,
				ProjRootInfo:      projRootInfo,
				NoteBelongsToProj: belongs,
			}
			actRes.cf, actRes.binding, actRes.prep = &cf, &b, &prep
			return
		}
		if info, err := os.Stat(active); err != nil || !info.Mode().IsRegular() {
			actRes.failed = true
			return
		}
		res := w.loadNotePayloadBackground(context.Background(), active, model.VerifiedFileTarget{}, false, startupRoot)
		if res.err != nil {
			actRes.failed = true
			return
		}
		actRes.payload = &res
	}()

	// Wait for both branches with a soft cap so a slow drive never stalls reveal.
	capTimer := time.NewTimer(startupHydrationSoftCap)
	waitChan := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		case <-capTimer.C:
			return false
		}
	}
	treeFinished := waitChan(treeDone)
	noteFinished := false
	if treeFinished {
		noteFinished = waitChan(noteDone)
	}
	capTimer.Stop()

	if w.startup.closed.Load() {
		return
	}

	installActive := func() {
		if w.startup.closed.Load() {
			return
		}
		w.mu.Lock()
		// Respect any tabs already opened externally (e.g. Finder Open-With or deep links)
		// while async hydration was in flight.
		tabsMutated := !stringSlicesEqual(w.state.OpenTabs, rawTabs) || w.state.ActiveTab != rawActive
		if !tabsMutated {
			w.state.OpenTabs = cleanTabs
			w.state.ActiveTab = active
		}
		if actRes.binding != nil {
			if w.tabBindings == nil {
				w.tabBindings = make(map[string]model.VerifiedFileTarget)
			}
			w.tabBindings[actRes.clean] = *actRes.binding
		}
		folder := w.state.Folder
		targetActive := w.state.ActiveTab
		if targetActive != "" && folder != "" && strings.HasPrefix(targetActive, folder+string(filepath.Separator)) {
			dir := filepath.Dir(targetActive)
			for dir != "" && dir != folder && strings.HasPrefix(dir, folder) {
				w.sidebarUI.ExpandedDirs[dir] = true
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
		w.mu.Unlock()

		if !tabsMutated && noteFinished && active != "" {
			switch {
			case actRes.cf != nil && actRes.binding != nil && actRes.prep != nil:
				w.installClassifiedTabPrepared(actRes.clean, *actRes.cf, actRes.binding, actRes.prep, true)
			case actRes.payload != nil:
				w.installPreparedNoteOnMain(*actRes.payload)
				w.syncSessionActivePlan(actRes.clean, nil)
			}
			if !actRes.failed {
				w.nav.Push(active)
				w.recentNotes.Touch(active)
				w.lastNotifiedNote = active
			}
		}
	}

	w.startup.mu.Lock()
	onContentReady := w.startup.onContentReady
	w.startup.mu.Unlock()

	applyAndReveal := func() {
		if w.startup.closed.Load() {
			return
		}
		installActive()
		if onContentReady != nil {
			onContentReady()
		}
		files.LogInfof("startup phase: content_ready=%dms snapshot=%v", time.Since(processStartedAt).Milliseconds(), usedSnapshot)
		w.startup.revealStart.Store(time.Now().UnixNano())
		w.startup.phase.Store(int32(startupPhaseReveal))
		// Guarantee background warmup starts even if the window is hidden or minimized mid-reveal.
		time.AfterFunc(startupRevealTotalDur+200*time.Millisecond, func() {
			if !w.startup.closed.Load() {
				w.finishStartupReveal()
			}
		})
		w.RequestRedraw()
	}

	if mygo.App.IsReady() {
		mygo.RunOnMain(applyAndReveal)
	} else {
		applyAndReveal()
	}

	// If note or tree exceeded the soft cap, finish installing when ready.
	if !noteFinished {
		go func() {
			<-noteDone
			if w.startup.closed.Load() {
				return
			}
			finishNote := func() {
				if active == "" || actRes.failed {
					return
				}
				if actRes.binding != nil {
					w.mu.Lock()
					if w.tabBindings == nil {
						w.tabBindings = make(map[string]model.VerifiedFileTarget)
					}
					w.tabBindings[actRes.clean] = *actRes.binding
					w.mu.Unlock()
				}
				switch {
				case actRes.cf != nil && actRes.binding != nil && actRes.prep != nil:
					w.installClassifiedTabPrepared(actRes.clean, *actRes.cf, actRes.binding, actRes.prep, true)
				case actRes.payload != nil:
					w.installPreparedNoteOnMain(*actRes.payload)
					w.syncSessionActivePlan(actRes.clean, nil)
				}
				w.nav.Push(active)
				w.recentNotes.Touch(active)
				w.lastNotifiedNote = active
				w.RequestRedraw()
			}
			if mygo.App.IsReady() {
				mygo.RunOnMain(finishNote)
			} else {
				finishNote()
			}
		}()
	}

	// Background follow-up: refresh cached snapshot against disk and handle notebook move/unavailable notifications.
	go func() {
		<-treeDone
		if w.startup.closed.Load() {
			return
		}
		if usedSnapshot {
			if w.rescanNotebook() {
				w.RequestRedraw()
			}
		} else if !treeFinished {
			w.RequestRedraw()
		}
		if startupMove != "" {
			if mygo.App.IsReady() {
				mygo.RunOnMain(func() { w.notifyNotebookMoved(startupMove) })
			} else {
				w.notifyNotebookMoved(startupMove)
			}
		} else if startupRoot != "" && !rootAvail {
			w.checkNotebookAvailability()
		}
	}()
}

// triggerPostRevealWarmup wakes non-critical subsystems on a gentle staggered
// schedule after the reveal animation completes so zero frames are dropped.
func (w *Workspace) triggerPostRevealWarmup() {
	w.startup.bgOnce.Do(func() {
		w.startup.mu.Lock()
		onPostReveal := w.startup.onPostReveal
		w.startup.mu.Unlock()

		// Tier 1 (T+40ms): built-in code fonts, recovery draft check, inactive tab pruning,
		// notebook registry snapshot, and full plugin supervisor hydration.
		time.AfterFunc(40*time.Millisecond, func() {
			if w.startup.closed.Load() {
				return
			}
			go func() {
				theme.EnsureBuiltinCodeFonts()
				w.InvalidateAllWindows()
			}()
			go func() {
				if recPath, recContent, version, ok := files.LatestVersionedRecoveryDraft(); ok {
					w.mu.Lock()
					if w.recoveryPath == "" {
						w.recoveryPath = recPath
						w.recoveryContent = recContent
						w.recoveryVersion = version
					}
					w.mu.Unlock()
					w.RequestRedraw()
				}
				_ = files.WarmNotebookSnapshotIn(w.dataDir)
				w.validateInactiveStartupTabs()
			}()
			go func() {
				if sup := w.Plugins(); sup != nil {
					sup.Hydrate()
				}
				if w.startup.closed.Load() {
					return
				}
				if onPostReveal != nil {
					if mygo.App.IsReady() {
						mygo.RunOnMain(onPostReveal)
					} else {
						onPostReveal()
					}
				}
				if sup := w.Plugins(); sup != nil {
					sup.WarmupAppearancePluginsAsync()
				}
				files.LogInfof("startup phase: plugins_ready=%dms", time.Since(processStartedAt).Milliseconds())
			}()
		})

		// Tier 2 (T+550ms): notebook FS watcher & maintenance.
		time.AfterFunc(550*time.Millisecond, func() {
			if w.startup.closed.Load() {
				return
			}
			w.StartNotebookMaintenance()
			if folder := w.ActiveNotebook(); folder != "" {
				w.ensureNotebookWatcher(folder)
			}
		})

		// Tier 3 (T+1200ms): full-text search index across all notebooks.
		time.AfterFunc(1200*time.Millisecond, func() {
			if w.startup.closed.Load() {
				return
			}
			w.warmSearchIndexAsync(false)
			files.LogInfof("startup phase: bg_ready=%dms", time.Since(processStartedAt).Milliseconds())
		})
	})
}

// validateInactiveStartupTabs silently verifies non-active persisted tabs off
// the main thread and prunes entries whose files no longer exist.
func (w *Workspace) validateInactiveStartupTabs() {
	w.mu.RLock()
	tabs := append([]string(nil), w.state.OpenTabs...)
	active := w.state.ActiveTab
	persistedBindings := make(map[string]model.PersistedTabBinding, len(w.state.TabBindings))
	for k, v := range w.state.TabBindings {
		persistedBindings[k] = v
	}
	w.mu.RUnlock()
	if len(tabs) <= 1 {
		return
	}

	valid := make([]string, 0, len(tabs))
	restoredBindings := make(map[string]model.VerifiedFileTarget)
	pruned := false
	for _, p := range tabs {
		clean := filepath.Clean(p)
		if clean == active || isDraftTabPath(clean) {
			valid = append(valid, clean)
			continue
		}
		if pb, hasPB := persistedBindings[clean]; hasPB && (pb.ConfineRoot != "" || pb.FileIdentity != "") {
			if pb.ConfineRoot != "" {
				if pb.ConfineRel == "" || pb.RootIdentity == "" || pb.FileIdentity == "" {
					pruned = true
					continue
				}
				_, fInfo, fID, rInfo, rID, err := files.ClassifyFileInRoot(
					pb.ConfineRoot, pb.ConfineRel, nil, pb.RootIdentity, nil, pb.FileIdentity,
				)
				if err != nil {
					pruned = true
					continue
				}
				valid = append(valid, clean)
				restoredBindings[clean] = model.VerifiedFileTarget{
					AbsPath:         clean,
					ConfineRoot:     pb.ConfineRoot,
					ConfineRel:      pb.ConfineRel,
					ConfineRootInfo: rInfo,
					FileInfo:        fInfo,
					RootIdentity:    rID,
					FileIdentity:    fID,
					EnforceIdentity: true,
				}
				continue
			}
			f, fInfo, err := files.OpenRegularNonBlockNoFollow(clean)
			if err != nil {
				pruned = true
				continue
			}
			okID := files.FileIdentityMatches(fInfo, f, pb.FileIdentity)
			_ = f.Close()
			if !okID {
				pruned = true
				continue
			}
			valid = append(valid, clean)
			restoredBindings[clean] = model.VerifiedFileTarget{
				AbsPath:         clean,
				FileInfo:        fInfo,
				FileIdentity:    pb.FileIdentity,
				EnforceIdentity: true,
			}
			continue
		}
		if info, err := os.Stat(clean); err == nil && info.Mode().IsRegular() {
			valid = append(valid, clean)
		} else {
			pruned = true
		}
	}

	if len(restoredBindings) > 0 {
		w.mu.Lock()
		if w.tabBindings == nil {
			w.tabBindings = make(map[string]model.VerifiedFileTarget, len(restoredBindings))
		}
		for k, v := range restoredBindings {
			if _, exists := w.tabBindings[k]; !exists {
				w.tabBindings[k] = v
			}
		}
		w.mu.Unlock()
	}
	if !pruned {
		return
	}
	w.mu.Lock()
	if !stringSlicesEqual(w.state.OpenTabs, tabs) {
		// User already mutated tabs; leave their live tab list untouched.
		w.mu.Unlock()
		return
	}
	nextActive := w.state.ActiveTab
	if nextActive != "" && !containsString(valid, nextActive) {
		if len(valid) > 0 {
			nextActive = valid[0]
		} else {
			nextActive = ""
		}
	}
	w.state.OpenTabs = valid
	w.state.ActiveTab = nextActive
	w.mu.Unlock()
	w.persistTabs(valid, nextActive)
	w.RequestRedraw()
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// renderStartupEmptyShell paints the exact structural frame of the main window
// (window ground/glass, docked empty sidebar slab, rounded empty paper card)
// with zero content and zero animations so the window appears instantaneously.
func (w *Workspace) renderStartupEmptyShell(
	c *ui.Context,
	pal theme.Palette,
	chrome theme.ShellChromeColors,
	layout ShellLayout,
	glassShell, glassActive bool,
	shellGround ui.Color,
) {
	c.Key("workspace-root")
	root := ui.Column(c).Fill().Background(shellGround).TextColor(pal.Text).Clip()
	if glassShell {
		root.Padding(theme.GlassShellPad)
	}
	if feats := theme.UIFontFeatures(); len(feats) > 0 {
		root.FontFeatures(feats...)
	}
	blockui.Probe(root, "workspace-root")

	root.Children(func() {
		if glassShell {
			pad := theme.GlassShellPad
			ui.Box(c.Key("shell-drag-top")).Absolute().Left(0).Right(0).Top(0).Height(pad).DragWindow()
			ui.Box(c.Key("shell-drag-bottom")).Absolute().Left(0).Right(0).Bottom(0).Height(pad).DragWindow()
			ui.Box(c.Key("shell-drag-right")).Absolute().Right(0).Top(pad).Bottom(pad).Width(pad).DragWindow()
		} else {
			ui.Box(c.Key("titlebar")).FillWidth().Height(TitlebarHeight).Shrink(0).DragWindow()
		}

		body := ui.Row(c.Key("workspace-body")).Grow(1).MinHeight(0).FillWidth()
		var dockGap float32
		if glassShell {
			dockGap = theme.GlassShellPad
		}
		body.Children(func() {
			ui.Row(c.Key("workspace-body-shell")).Fill().Children(func() {
				if layout.SidebarDocked && !layout.SidebarDrawer {
					sb := ui.Column(c.Key("startup-empty-sidebar")).Width(layout.SidebarWidth).FillHeight().Shrink(0)
					if dockGap > 0 {
						sb.Margin(0, dockGap, 0, 0)
					}
					if glassShell {
						blockui.GlassSlabSurface(sb, glassActive)
					}
				}
				cardLeft := theme.SolidShellInset
				if layout.SidebarDocked || glassShell {
					cardLeft = 0
				}
				cardPadRight, cardPadBottom := theme.SolidShellInset, theme.SolidShellInset
				if glassShell {
					cardPadRight, cardPadBottom = 0, 0
				}
				ui.Row(c.Key("workspace-panel-slot")).Grow(1).MinWidth(0).FillHeight().
					Padding(0, cardPadRight, cardPadBottom, cardLeft).Children(func() {
					cardElev := theme.ElevationCard
					if pal.Dark && pal.SkinRepaintsShell() {
						cardElev = theme.ElevationDialog
					}
					cardRad := theme.RadiusLG
					if glassShell {
						cardRad = theme.RadiusSlab
					}
					panelCard := blockui.Elevate(
						ui.Row(c.Key("workspace-panel-card")).Fill().Radius(cardRad).Clip().
							Background(chrome.Card),
						cardElev,
					)
					if glassShell && theme.GlassUsesOpaqueSurface(c.Preferences()) {
						panelCard.Border(theme.GlassBorderWidth, pal.Glass(false).PaperBorder)
					}
					panelCard.Children(func() {
						theme.WithSurface("paper", func() {
							paperPal := theme.Ocean()
							ui.Column(c.Key("stage-workspace")).Grow(1).FillHeight().Background(paperPal.Paper)
						})
					})
				})
			})
		})
	})
	if glassActive {
		c.Root().Background(ui.Transparent)
	}

	w.markStartupShellPainted()
}
