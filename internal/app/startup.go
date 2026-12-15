package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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
	startupShellSettleDelay = 16 * time.Millisecond
	startupHydrationSoftCap = 180 * time.Millisecond
	startupIconBudget       = 32 * time.Millisecond
)

type startupRevealFrame struct {
	Active  bool
	Opacity float32
}

type startupState struct {
	deferred       bool
	phase          atomic.Int32
	shellOnce      sync.Once
	pendingNote    string    // protected by Workspace.mu
	revealFrame    time.Time // UI thread only
	revealElapsed  time.Duration
	bgOnce         sync.Once
	fontsOnce      sync.Once
	fontsDone      chan struct{}
	closed         atomic.Bool
	mu             sync.Mutex
	onContentReady func()
	onPostReveal   func()
}

// SetStartupHooks registers callbacks invoked by the deferred startup pipeline
// once core content is ready (for launch args/deep links) and after the entrance
// or its background warmup deadline (for non-critical background services).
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

func (w *Workspace) stepStartupReveal(c *ui.Context) startupRevealFrame {
	if w.startupPhase() != startupPhaseReveal {
		return startupRevealFrame{Opacity: 1}
	}
	s := &w.startup
	if s.revealFrame.IsZero() {
		// Disable component entrances on the first content frame.
		c.DisableAnimations()
	}
	hidden := c.WindowHidden()
	if hidden {
		// The visibility notification will request the next visible frame.
		s.revealFrame = time.Time{}
	} else {
		if !s.revealFrame.IsZero() {
			// A slow first layout or a missed refresh must not consume the
			// whole fade in one step. Normal frames track the display clock.
			delta := c.Now().Sub(s.revealFrame)
			s.revealElapsed += min(max(delta, 0), blockui.ContentArrival/4)
		}
		s.revealFrame = c.Now()
	}
	if c.Preferences().ReduceMotion || s.revealElapsed >= blockui.ContentArrival {
		w.finishStartupReveal()
		return startupRevealFrame{Opacity: 1}
	}
	if !hidden {
		c.AnimationFrame()
	}
	return startupRevealFrame{Active: true, Opacity: blockui.ArrivalOpacity(s.revealElapsed)}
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
		w.startStartupFontWarmup()
		time.AfterFunc(startupShellSettleDelay, func() {
			if w.startup.closed.Load() {
				return
			}
			w.startup.phase.CompareAndSwap(int32(startupPhaseShell), int32(startupPhaseLoading))
			go w.runStartupContentHydration()
		})
	})
}

func (w *Workspace) startStartupFontWarmup() <-chan struct{} {
	w.startup.fontsOnce.Do(func() {
		done := make(chan struct{})
		w.startup.fontsDone = done
		dataDir := w.dataDir
		go func() {
			defer close(done)
			if w.startup.closed.Load() {
				return
			}
			theme.EnsureBuiltinCodeFonts()
			if runtime.GOOS != "darwin" || theme.NeedsHarmonyFont() {
				files.LoadCachedHarmonyFonts(dataDir)
			}
		}()
	})
	return w.startup.fontsDone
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
		if pb := persistedBindings[clean]; pb.ConfineRoot != "" && (pb.ConfineRel == "" || pb.RootIdentity == "" || pb.FileIdentity == "") {
			continue
		}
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

	// Only declarative icon data and built-in font registration compete for this
	// short budget; registering code fonts before the first content frame avoids
	// wiping MyGo's global text layout cache right after startup reveal.
	fontsDone := w.startStartupFontWarmup()
	iconsDone := make(chan struct{})
	iconTimer := time.NewTimer(startupIconBudget)
	defer iconTimer.Stop()
	go func() {
		if sup := w.Plugins(); sup != nil {
			sup.PrepareFileIcons()
		}
		close(iconsDone)
		if !w.startup.closed.Load() && !w.isStartupEmptyShell() {
			w.RequestRedraw()
		}
	}()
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

	// Record identity constraints before any tab can be lazily opened. The
	// regular background loader checks them and parses Markdown off-thread.
	bindings := make(map[string]model.VerifiedFileTarget)
	for _, path := range cleanTabs {
		pb := persistedBindings[path]
		if pb.ConfineRoot != "" || pb.FileIdentity != "" {
			bindings[path] = model.VerifiedFileTarget{
				AbsPath:         path,
				ConfineRoot:     pb.ConfineRoot,
				ConfineRel:      pb.ConfineRel,
				RootIdentity:    pb.RootIdentity,
				FileIdentity:    pb.FileIdentity,
				EnforceIdentity: true,
			}
		}
	}
	var result preparedNoteLoad
	go func() {
		defer close(noteDone)
		if active == "" || w.startup.closed.Load() {
			return
		}
		binding, bound := bindings[active]
		result = w.loadNotePayloadBackground(context.Background(), active, binding, bound, startupRoot)
		// Session setup also reads persisted annotations and restores folds.
		// Keep it within the same background budget as Markdown parsing.
		if result.err == nil && result.cf.Kind == model.OpenKindMarkdown && !w.startup.closed.Load() {
			result.sess = w.newEditorSession(active, result.doc)
		}
	}()

	// A slow directory must not hide an already prepared note. Read results
	// only after the corresponding close, including at the timeout boundary.
	capTimer := time.NewTimer(startupHydrationSoftCap)
	treeWait, noteWait := treeDone, noteDone
wait:
	for treeWait != nil || noteWait != nil {
		select {
		case <-treeWait:
			treeWait = nil
		case <-noteWait:
			noteWait = nil
		case <-capTimer.C:
			break wait
		}
	}
	capTimer.Stop()
	var iconsWait <-chan struct{} = iconsDone
	fontsWait := fontsDone
waitAssets:
	for iconsWait != nil || fontsWait != nil {
		select {
		case <-iconsWait:
			iconsWait = nil
		case <-fontsWait:
			fontsWait = nil
		case <-iconTimer.C:
			break waitAssets
		}
	}
	finished := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	treeFinished, noteFinished := finished(treeDone), finished(noteDone)
	snapshot := treeFinished && usedSnapshot
	iconsReady := finished(iconsDone)
	fontsReady := finished(fontsDone)
	if !fontsReady {
		go func() {
			<-fontsDone
			if !w.startup.closed.Load() {
				w.InvalidateAllWindows()
			}
		}()
	}

	if w.startup.closed.Load() {
		<-noteDone
		result.sess.Close()
		return
	}

	finishNote := func() {
		if active == "" {
			return
		}
		w.mu.Lock()
		pending := w.startup.pendingNote == active
		w.startup.pendingNote = ""
		wanted := pending && !w.startup.closed.Load() && w.state.ActiveTab == active && w.state.Folder == startupRoot &&
			w.sessions[active] == nil && w.surfaces[active] == nil && containsString(w.state.OpenTabs, active)
		var closedTabs []string
		var closedActive string
		if wanted && result.err != nil {
			// Never fall through to an unchecked synchronous retry of a stale binding.
			w.state.OpenTabs, w.state.ActiveTab, _ = w.tabOps.CloseTab(w.state.OpenTabs, active, active)
			delete(w.tabBindings, active)
			closedTabs = append([]string(nil), w.state.OpenTabs...)
			closedActive = w.state.ActiveTab
		}
		w.mu.Unlock()
		if !wanted || result.err != nil {
			if wanted && result.err != nil {
				w.persistTabs(closedTabs, closedActive)
			}
			result.sess.Close()
			return
		}
		w.installPreparedNoteOnMain(result)
		w.mu.Lock()
		if w.nav.Current() != active {
			w.nav.Push(active)
		}
		w.recentNotes.Touch(active)
		w.mu.Unlock()
		w.lastNotifiedNote = active
	}

	installActive := func() {
		w.restoreGlobalRecentNotes()
		w.restoreNotebookUIState(startupRoot)
		w.mu.Lock()
		// Respect any tabs already opened externally (e.g. Finder Open-With or deep links)
		// while async hydration was in flight.
		tabsMutated := !stringSlicesEqual(w.state.OpenTabs, rawTabs) || w.state.ActiveTab != rawActive
		if !tabsMutated && w.state.Folder == startupRoot {
			w.startup.pendingNote = active
			for path, binding := range bindings {
				if _, ok := w.tabBindings[path]; !ok {
					w.tabBindings[path] = binding
				}
			}
			w.state.OpenTabs = cleanTabs
			w.state.ActiveTab = active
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

		if noteFinished {
			finishNote()
		}
	}

	w.startup.mu.Lock()
	onContentReady := w.startup.onContentReady
	w.startup.mu.Unlock()

	applyAndReveal := func() {
		if w.startup.closed.Load() {
			if noteFinished {
				result.sess.Close()
			}
			return
		}
		installActive()
		if onContentReady != nil {
			onContentReady()
		}
		files.LogInfof("startup phase: content_ready=%dms snapshot=%v icons=%v", time.Since(processStartedAt).Milliseconds(), snapshot, iconsReady)
		w.startup.phase.Store(int32(startupPhaseReveal))
		// Keep services available in a hidden window. The wall clock must
		// never finish an animation that the renderer has not shown yet.
		time.AfterFunc(blockui.ContentArrival+200*time.Millisecond, func() {
			if !w.startup.closed.Load() && w.startupPhase() == startupPhaseReveal {
				w.triggerPostRevealWarmup()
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
				result.sess.Close()
				return
			}
			applyNote := func() { finishNote(); w.RequestRedraw() }
			if mygo.App.IsReady() {
				mygo.RunOnMain(applyNote)
			} else {
				applyNote()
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

// Stagger background work so it does not compete with the entrance.
func (w *Workspace) triggerPostRevealWarmup() {
	w.startup.bgOnce.Do(func() {
		w.startup.mu.Lock()
		onPostReveal := w.startup.onPostReveal
		w.startup.mu.Unlock()

		// Tier 1 (T+40ms): recovery draft check, annotations cache warmup, inactive tab
		// pruning, notebook registry snapshot, and full plugin supervisor hydration.
		// Built-in code fonts already warmed in parallel during empty-shell hydration.
		time.AfterFunc(40*time.Millisecond, func() {
			if w.startup.closed.Load() {
				return
			}
			go func() {
				files.WarmUIState()
				files.WarmNoteAnnotations(w.dataDir)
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
	validatedInfos := make(map[string]os.FileInfo)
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
			validatedInfos[clean] = info
		} else {
			pruned = true
		}
	}

	if len(restoredBindings) > 0 || len(validatedInfos) > 0 {
		w.mu.Lock()
		if len(restoredBindings) > 0 {
			if w.tabBindings == nil {
				w.tabBindings = make(map[string]model.VerifiedFileTarget, len(restoredBindings))
			}
			for k, v := range restoredBindings {
				if b, exists := w.tabBindings[k]; !exists || b.FileInfo == nil && b.FileIdentity == v.FileIdentity {
					w.tabBindings[k] = v
				}
			}
		}
		for k, info := range validatedInfos {
			w.setTabFileInfoLocked(k, info)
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
	// Building the view does not mean it has painted. Arm the next phase
	// only once the renderer has actually drawn the complete empty shell.
	root.DrawOver(func(_ *ui.Painter, bounds ui.Rect) {
		blockui.RecordBounds("workspace-root", bounds)
		w.markStartupShellPainted()
	})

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
					blockui.Probe(panelCard, "workspace-panel-card")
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
}
