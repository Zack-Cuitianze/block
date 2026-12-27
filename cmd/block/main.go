package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"block/assets"
	"block/internal/app"
	"block/internal/editor"
	"block/internal/feedback"
	"block/internal/files"
	"block/internal/installer"
	"block/internal/modals"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/ja"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/locales/zh-Hant"
	"github.com/egoist/mygo/ui"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--to-block" {
		var err error
		if os.Args[2] == "install" {
			err = syncNoteSkill(true)
		} else {
			err = plugins.RunNoteBridge(os.Args[2], updater.CurrentVersion(), os.Stdin, os.Stdout)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if maybeRunMacOpenRelay() {
		return
	}
	if files.MaybeRunDarwinPickerHelper() {
		return
	}
	theme.ConfigureDefaultFontSmoothing()

	var (
		dataDirFlag         string
		notebookFlag        string
		hiddenFlag          bool
		smokeFlag           bool
		smokeOnceFlag       bool
		mockAIFlag          bool
		versionFlag         bool
		cleanupFileAssocFlg bool
		relayFlag           bool
		relayListenFlag     string
		relayDataFlag       string
		relayDomainFlag     string
		relayAdminTokFlag   string
	)
	flag.StringVar(&dataDirFlag, "data-dir", "", "Override Block application data directory")
	flag.StringVar(&notebookFlag, "notebook", "", "Open a specific notebook folder on launch")
	flag.BoolVar(&hiddenFlag, "hidden", false, "Create windows hidden (for background automation)")
	flag.BoolVar(&smokeFlag, "smoke", false, "Enable visual smoke HUD and interactive smoke runner")
	flag.BoolVar(&smokeOnceFlag, "smoke-once", false, "Run headless/automated full click acceptance suite once and exit")
	flag.BoolVar(&mockAIFlag, "mock-ai", false, "Enable deterministic offline AI responder for E2E verification")
	flag.BoolVar(&versionFlag, "version", false, "Print version and exit")
	flag.BoolVar(&cleanupFileAssocFlg, "cleanup-file-associations", false, "Remove current user's Block-managed OS file associations and exit")
	flag.BoolVar(&relayFlag, "relay", false, "Run headless standalone zero-knowledge collaboration relay server")
	flag.StringVar(&relayListenFlag, "listen", "", "Listen address for --relay server (default :17420 or BLOCK_LISTEN)")
	flag.StringVar(&relayDataFlag, "data", "", "Encrypted snapshot directory for --relay server (default ./block-relay-data or BLOCK_DATA)")
	flag.StringVar(&relayDomainFlag, "domain", "", "Public domain advertised by --relay server (or BLOCK_DOMAIN)")
	flag.StringVar(&relayAdminTokFlag, "admin-token", "", "Admin API token for --relay server (or BLOCK_ADMIN_TOKEN)")
	var syncSysLinuxDesktopFlg bool
	var cleanupSysLinuxDesktopFlg bool
	var syncUserLinuxFileAssocFlg bool
	var requireDesktopSessionFlg bool
	var printLinuxHelperIDFlg bool
	flag.BoolVar(&syncSysLinuxDesktopFlg, "sync-system-linux-desktop", false, "Sync system Linux block.desktop with default-app protection and exit")
	flag.BoolVar(&cleanupSysLinuxDesktopFlg, "cleanup-system-linux-desktop", false, "Remove Block-managed system Linux default-app pins and exit")
	flag.BoolVar(&syncUserLinuxFileAssocFlg, "sync-user-linux-file-associations", false, "Sync current non-root user's protected Linux Open-With associations and exit")
	flag.BoolVar(&requireDesktopSessionFlg, "require-desktop-session", false, "With --sync-user-linux-file-associations, skip silently when XDG_CURRENT_DESKTOP is unset")
	flag.BoolVar(&printLinuxHelperIDFlg, "print-linux-helper-id", false, "Print this installation's Linux helper desktop ID and exit")
	installerUIFlag := flag.Bool("installer-ui", false, "Show the Windows setup window (started by the setup executable)")
	flag.Parse()

	if *installerUIFlag {
		os.Exit(installer.Run())
	}
	if relayFlag {
		os.Exit(runRelayCLI(relayListenFlag, relayDataFlag, relayDomainFlag, relayAdminTokFlag))
	}
	if versionFlag {
		fmt.Println(updater.CurrentVersion())
		return
	}
	if printLinuxHelperIDFlg {
		if id := plugins.LinuxHelperDesktopID(); id != "" {
			fmt.Println(id)
		}
		return
	}
	if syncSysLinuxDesktopFlg {
		if err := plugins.SyncSystemLinuxDesktop(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if cleanupSysLinuxDesktopFlg {
		if err := plugins.CleanupSystemLinuxDesktop(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if syncUserLinuxFileAssocFlg {
		if dataDirFlag != "" {
			files.SetDataDirOverride(dataDirFlag)
		}
		if err := plugins.SyncLinuxUserFileAssociations(files.AppDataDir(), requireDesktopSessionFlg); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if cleanupFileAssocFlg {
		isolated := dataDirFlag != "" || strings.TrimSpace(os.Getenv("BLOCK_DATA_DIR")) != ""
		if dataDirFlag != "" {
			files.SetDataDirOverride(dataDirFlag)
		}
		if err := plugins.CleanupFileAssociations(files.AppDataDir(), isolated); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	isIsolatedRun := smokeFlag || smokeOnceFlag || dataDirFlag != "" || os.Getenv("MYGO_AUTOMATION") != ""

	if smokeOnceFlag {
		code := runSmokeOnceCLI(dataDirFlag)
		os.Exit(code)
	}

	if !isIsolatedRun {
		app.ConfigureRuntimeMemory()
	}

	if !isIsolatedRun {
		if !mygo.App.RequestSingleInstanceLock() {
			if strings.TrimSpace(os.Getenv("BLOCK_DATA_DIR")) == "" {
				_ = plugins.SyncCurrentExecFileAssociations(files.AppDataDir())
			}
			return
		}
		if strings.TrimSpace(os.Getenv("BLOCK_DATA_DIR")) == "" {
			plugins.SetFileAssociationSyncEnabled(true)
		}
	}
	launchArgs := append([]string(nil), flag.Args()...)
	launchWD, _ := os.Getwd()
	initialExternalPath := ""
	if notebookFlag == "" {
		for _, raw := range launchArgs {
			if raw == "" || raw == "-psn_" || strings.HasPrefix(raw, "-") {
				continue
			}
			lower := strings.ToLower(strings.TrimSpace(raw))
			if strings.HasPrefix(lower, "block://") || strings.HasPrefix(lower, "blockmd://") {
				continue
			}
			candidate := app.ResolveExternalPath(raw, launchWD)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				initialExternalPath = candidate
				break
			}
		}
	}

	leaseDir := dataDirFlag
	if leaseDir == "" {
		leaseDir = files.AppDataDir()
	}
	lease, leaseErr := plugins.DesktopNoteLease(leaseDir)
	if leaseErr != nil {
		fmt.Fprintln(os.Stderr, leaseErr)
		return
	}
	defer lease.Close()
	if !isIsolatedRun && os.Getenv("BLOCK_DATA_DIR") == "" {
		go func() {
			if err := syncNoteSkill(false); err != nil {
				files.LogWarnf("to-block: %v", err)
			}
		}()
	}

	mygo.App.SetName("Block")
	mygo.App.SetLanguages("en", "zh-Hans", "zh-Hant", "ja")
	if smokeFlag || os.Getenv("MYGO_AUTOMATION") != "" {
		bui.EnableSmokeMode()
	}
	// Marks the start of a run in the log before the workspace logs the notes
	// it opens; "app started" below follows once the window is set up.
	files.LogInfof("app launch: version=%s os=%s arch=%s", updater.CurrentVersion(), runtime.GOOS, runtime.GOARCH)
	useDeferredStartup := !smokeFlag && !smokeOnceFlag && !hiddenFlag && os.Getenv("MYGO_AUTOMATION") == ""
	ws := app.NewWorkspaceWithOptions(dataDirFlag, app.WorkspaceOptions{
		DeferredStartup:     useDeferredStartup,
		InitialExternalPath: initialExternalPath,
	})
	installCrashOutput()
	if !isIsolatedRun {
		theme.SetHarmonyFontEnsurer(func() {
			go files.EnsureHarmonyFontsAsync(files.AppDataDir(), ws.InvalidateAllWindows)
		})
		theme.SetExportFontEnsurer(func(families []string) {
			files.EnsureExportFontsAsync(files.AppDataDir(), families, ws.InvalidateAllWindows)
		})
		if !useDeferredStartup && (runtime.GOOS != "darwin" || theme.NeedsHarmonyFont()) {
			files.EnsureHarmonyFontsAsync(files.AppDataDir(), ws.InvalidateAllWindows)
		}
	}
	ws.SetPersistWindowBounds(!smokeFlag && !smokeOnceFlag && !hiddenFlag)
	if mockAIFlag {
		ws.AI().EnableMockResponder(true)
	}
	var launchStoreLink string
	var pendingPluginURIs []string
	const maxPendingPluginURIs = 16
	applyLaunchTargets := func() {
		if notebookFlag != "" {
			_ = ws.SetNotebook(notebookFlag)
		}
		if len(launchArgs) == 0 {
			return
		}
		for _, raw := range launchArgs {
			if raw == "" || strings.HasPrefix(raw, "-psn_") {
				continue
			}
			lower := strings.ToLower(strings.TrimSpace(raw))
			if strings.HasPrefix(lower, "block://") || strings.HasPrefix(lower, "blockmd://") {
				trimmed := strings.TrimSpace(raw)
				if u, err := url.Parse(trimmed); err == nil && u.User == nil {
					switch strings.ToLower(u.Host) {
					case "open":
						if p := u.Query().Get("path"); p != "" {
							_ = ws.OpenDeepLinkedFile(p)
						}
					case "collab":
						launchStoreLink = trimmed
					case "store", "install", "settings":
						launchStoreLink = trimmed
					case "plugin":
						if len(pendingPluginURIs) < maxPendingPluginURIs {
							pendingPluginURIs = append(pendingPluginURIs, trimmed)
						}
					}
				}
				continue
			}
			_ = ws.OpenExternalTarget(raw, launchWD)
		}
	}
	if !useDeferredStartup {
		applyLaunchTargets()
	}

	st := ws.State()
	if !useDeferredStartup && !isIsolatedRun && strings.TrimSpace(os.Getenv("BLOCK_DATA_DIR")) == "" {
		go func() {
			_ = plugins.SyncCurrentExecFileAssociations(files.AppDataDir())
		}()
	}
	switch st.Theme {
	case model.ThemeDark:
		mygo.Theme.SetSource(mygo.ThemeDark)
	case model.ThemeLight:
		mygo.Theme.SetSource(mygo.ThemeLight)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
	files.LogInfof("app started: version=%s os=%s arch=%s lang=%s theme=%s",
		updater.CurrentVersion(), runtime.GOOS, runtime.GOARCH, theme.Language(), st.Theme)

	isQuitting := false

	var openMainWindow func() *mygo.Window

	revealMainWindow := func() *mygo.Window {
		w := openMainWindow()
		if hiddenFlag {
			return w
		}
		if w != nil {
			w.Restore()
			w.Show()
			w.Focus()
			modals.EnsureWindowSurfaceFocus(w)
		}
		if mygo.App.IsReady() {
			mygo.App.Focus()
		}
		return w
	}
	ws.OnRevealMainWindow = func() {
		_ = revealMainWindow()
	}
	ws.OnCloseMainWindow = func() {
		if win := ws.Window(); win != nil {
			win.Close()
		}
	}
	ws.OnQuitApp = func() {
		mygo.App.Quit()
	}

	dismissSearch := func() {
		ws.Modals().CloseSearch()
	}

	findInActiveView := func(replace bool) {
		if ws.SearchWindow().IsFocused() {
			return
		}
		if ws.QuickNote().IsFocused() {
			ws.QuickNote().OpenFind(replace)
			return
		}
		dismissSearch()
		ws.TriggerFind(replace)
	}

	menuActions := app.MenuActions{
		OnAbout: func() {
			dismissSearch()
			ws.Modals().OpenAbout()
		},
		OnCheckUpdates: func() {
			dismissSearch()
			revealMainWindow()
			ws.Modals().OpenUpdaterAndCheck()
		},
		OnPerformance: func() {
			dismissSearch()
			ws.Modals().OpenPerformance()
		},
		OnSettings: func() {
			dismissSearch()
			ws.ToggleSettings()
		},
		OnNewNote: func() {
			dismissSearch()
			_, _ = ws.CreateNewNote()
		},
		OnNewFolder: func() {
			dismissSearch()
			_, _ = ws.CreateNewFolder()
		},
		OnNewTab: func() {
			dismissSearch()
			ws.OpenNewTab()
		},
		OnOpenFolder: func() {
			dismissSearch()
			ws.ChooseNotebookDialog()
		},
		OnSave: func() {
			if ws.QuickNote().IsFocused() {
				_ = ws.QuickNote().Flush()
				return
			}
			dismissSearch()
			if ws.Modals().HasActiveModal() || ws.Modals().IsSettingsOpen() || ws.Export().IsOpen() || ws.IsPageHistoryOpen() {
				return
			}
			ws.SaveActiveDocument()
		},
		OnQuickNote: func() {
			dismissSearch()
			ws.QuickNote().TriggerHotkey()
		},
		OnSearch: func() {
			// A search shortcut in either small window must stay there.
			mainWin := ws.Window()
			if mainWin == nil || !mainWin.IsFocused() || !mainWin.IsVisible() {
				if modals.MarkSearchTriggered() {
					ws.SearchWindow().Toggle()
				}
				return
			}
			ws.SearchWindow().Hide()
			revealMainWindow()
			ws.Modals().OpenSearch(false)
			ws.RequestRedraw()
		},
		OnExportImage: func() {
			dismissSearch()
			ws.OpenExportStage()
		},
		OnCloseTab: func(win *mygo.Window) {
			if ws.SearchWindow().IsFocused() {
				ws.SearchWindow().Hide()
				return
			}
			if ws.QuickNote().IsFocused() {
				ws.QuickNote().Hide()
				return
			}
			if ws.Modals().IsSearchOpen() {
				ws.Modals().CloseSearch()
				return
			}
			ws.CloseActiveTab()
		},
		OnReopenTab: func() {
			dismissSearch()
			ws.ReopenClosedTab()
		},
		OnFind:        func() { findInActiveView(false) },
		OnFindReplace: func() { findInActiveView(true) },
		OnCommandPalette: func() {
			dismissSearch()
			ws.ToggleCommandPalette()
		},
		OnToggleFullScreen: func() {
			dismissSearch()
			ws.ToggleFullScreen()
		},
		OnToggleSidebar: func() {
			dismissSearch()
			ws.ToggleSidebar(0)
		},
		OnToggleAIPanel: func() {
			dismissSearch()
			ws.ToggleAIPanel()
		},
		OnZoomReset: func() {
			if ws.Modals().IsRecordingShortcut() {
				return
			}
			if ws.QuickNote().IsFocused() {
				ws.QuickNote().HandleZoomShortcut(0)
				return
			}
			if ws.SearchWindow().IsFocused() {
				ws.SearchWindow().HandleZoomShortcut(0)
				return
			}
			if ws.Modals().IsSearchOpen() {
				ws.Modals().ResetSearchWindow()
				return
			}
			if ws.Modals().HasActiveModal() || ws.Export().IsOpen() || ws.IsPageHistoryOpen() {
				return
			}
			ws.HandleZoomShortcut(0)
		},
		OnZoomIn: func() {
			if ws.Modals().IsRecordingShortcut() {
				return
			}
			if ws.QuickNote().IsFocused() {
				ws.QuickNote().HandleZoomShortcut(1)
				return
			}
			if ws.SearchWindow().IsFocused() {
				ws.SearchWindow().HandleZoomShortcut(1)
				return
			}
			if ws.Modals().IsSearchOpen() {
				ws.StepAppZoom(1)
				return
			}
			if ws.Modals().HasActiveModal() || ws.Export().IsOpen() || ws.IsPageHistoryOpen() {
				return
			}
			ws.HandleZoomShortcut(1)
		},
		OnZoomOut: func() {
			if ws.Modals().IsRecordingShortcut() {
				return
			}
			if ws.QuickNote().IsFocused() {
				ws.QuickNote().HandleZoomShortcut(-1)
				return
			}
			if ws.SearchWindow().IsFocused() {
				ws.SearchWindow().HandleZoomShortcut(-1)
				return
			}
			if ws.Modals().IsSearchOpen() {
				ws.StepAppZoom(-1)
				return
			}
			if ws.Modals().HasActiveModal() || ws.Export().IsOpen() || ws.IsPageHistoryOpen() {
				return
			}
			ws.HandleZoomShortcut(-1)
		},
		OnNextTab: func() {
			dismissSearch()
			ws.StepTab(1)
		},
		OnPrevTab: func() {
			dismissSearch()
			ws.StepTab(-1)
		},
		OnNavigateBack: func() {
			dismissSearch()
			ws.HandleNavigationShortcut(false)
		},
		OnNavigateFwd: func() {
			dismissSearch()
			ws.HandleNavigationShortcut(true)
		},
	}

	buildShortcutsMap := func(cur model.AppState) map[string]string {
		return map[string]string{
			"global_summon":  modals.EffectiveShortcut(cur, "global_summon"),
			"quick_note":     modals.EffectiveShortcut(cur, "quick_note"),
			"search":         modals.EffectiveShortcut(cur, "search"),
			"find":           modals.EffectiveShortcut(cur, "find"),
			"new_note":       modals.EffectiveShortcut(cur, "new_note"),
			"toggle_sidebar": modals.EffectiveShortcut(cur, "toggle_sidebar"),
			"toggle_ai":      modals.EffectiveShortcut(cur, "toggle_ai"),
			"export_image":   modals.EffectiveShortcut(cur, "export_image"),
			"performance":    modals.EffectiveShortcut(cur, "performance"),
		}
	}

	syncMenu := func(cur model.AppState) {
		editor.SetFindShortcut(modals.EffectiveShortcut(cur, "find"))
		actions := menuActions
		if !ws.AI().Enabled() {
			actions.OnToggleAIPanel = nil
		}
		mygo.App.SetMenu(app.BuildMenuBar(buildShortcutsMap(cur), actions))
	}
	// AppKit may unhide Block asynchronously even for a nonactivating panel.
	// Keep that activation owned by the small-window session, even if it is
	// dismissed before a native notification arrives. When the main workspace
	// was hidden by Hide App, restore that native hidden state after the last
	// small window closes, so the next explicit app switch can restore it.
	var hiddenByApp, panelRequested, hidingApp bool
	preparePanel := func() {
		if hiddenByApp || (runtime.GOOS == "darwin" && mygo.App.IsReady() && mygo.App.IsHidden()) {
			panelRequested = true
		}
	}
	finishPanel := func() {
		if runtime.GOOS != "darwin" || !mygo.App.IsReady() || isQuitting || hidingApp ||
			!hiddenByApp || !panelRequested || ws.QuickNote().IsVisible() || ws.SearchWindow().IsVisible() {
			return
		}
		if mygo.App.IsHidden() {
			panelRequested = false
			return
		}
		// Do not hide an unrelated visible or minimized workspace. This only
		// undoes AppKit's incidental unhide while the workspace was orderOut.
		mainWin := ws.Window()
		if mainWin != nil && !mainWin.IsDestroyed() && (mainWin.IsVisible() || mainWin.IsMinimized()) {
			return
		}
		mygo.App.Hide()
	}
	ws.SearchWindow().OnShowRequested = preparePanel
	ws.SearchWindow().OnHidden = finishPanel
	ws.QuickNote().OnShowRequested = preparePanel
	ws.QuickNote().OnHidden = finishPanel

	syncMenuAndHotkeys := func(cur model.AppState) {
		syncMenu(cur)
		if !mygo.App.IsReady() || isIsolatedRun {
			return
		}
		mygo.GlobalShortcut.UnregisterAll()
		if quickAccel := bui.ToMyGoAccelerator(modals.EffectiveShortcut(cur, "quick_note")); quickAccel != "" {
			_ = mygo.GlobalShortcut.Register(quickAccel, func() {
				if ws.Modals().IsRecordingShortcut() {
					return
				}
				dismissSearch()
				ws.QuickNote().TriggerHotkey()
			})
		}
		if summonAccel := bui.ToMyGoAccelerator(modals.EffectiveShortcut(cur, "global_summon")); summonAccel != "" {
			_ = mygo.GlobalShortcut.Register(summonAccel, func() {
				if ws.Modals().IsRecordingShortcut() || !modals.MarkSearchTriggered() {
					return
				}
				// Global summon belongs to the floating search window even when
				// the main workspace is hidden, minimized, closed or focused.
				ws.SearchWindow().Toggle()
			})
		}
	}

	ws.OnAppMenuOrHotkeysChanged = syncMenuAndHotkeys
	syncMenu(st)

	var bgTray *mygo.Tray
	var bgTrayOffClick func()
	destroyBgTray := func() {
		if bgTrayOffClick != nil {
			bgTrayOffClick()
			bgTrayOffClick = nil
		}
		if bgTray != nil {
			bgTray.Destroy()
			bgTray = nil
		}
	}
	syncTray := func(cur model.AppState) {
		if runtime.GOOS == "darwin" || isIsolatedRun || !mygo.App.IsReady() {
			return
		}
		mygo.RunOnMain(func() {
			if !cur.CloseToTray || isQuitting {
				destroyBgTray()
				return
			}
			if bgTray == nil {
				iconData := assets.AppIcon48PNG()
				if len(iconData) == 0 {
					files.LogWarnf("tray icon is empty")
					return
				}
				tray, err := mygo.NewTray(mygo.TrayOptions{
					ID:      "block.app.tray",
					Icon:    iconData,
					ToolTip: "Block",
				})
				if err != nil {
					files.LogWarnf("tray create failed: %v", err)
					return
				}
				bgTray = tray
				bgTrayOffClick = tray.OnClick(func() {
					revealMainWindow()
				})
			}
			bgTray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
				{
					Label: theme.Tr("打开 Block", "Open Block"),
					Click: func(*mygo.MenuItem, *mygo.Window) {
						revealMainWindow()
					},
				},
				mygo.Separator(),
				{
					Label: theme.Tr("退出 Block", "Quit Block"),
					Click: func(*mygo.MenuItem, *mygo.Window) {
						mygo.App.Quit()
					},
				},
			}))
		})
	}
	ws.OnCloseToTrayChanged = syncTray

	openMainWindow = func() *mygo.Window {
		if existing := ws.Window(); existing != nil && !existing.IsDestroyed() {
			if !hiddenFlag {
				if mygo.App.IsReady() && !existing.IsFullScreen() && !existing.IsMaximized() &&
					!app.IsMainRectVisibleOnDisplays(existing.Bounds(), mygo.Screen.Displays()) {
					resolved := ws.ResolveMainWindowOptions()
					existing.SetBounds(resolved.Rect)
				}
				existing.Restore()
				existing.Show()
				existing.Focus()
			}
			return existing
		}
		resolved := ws.ResolveMainWindowOptions()
		tbHeight, trafficX, centerY := bui.MainTitleBarGeometry()
		// Use the standard button radius until AppKit reports the actual size.
		const radius = theme.TitleBarHeight/2 - theme.TrafficY
		trafficPt := &mygo.Point{X: int(trafficX), Y: int(centerY - radius)}
		winOpts := mygo.WindowOptions{
			Title:                "Block",
			Width:                resolved.Rect.Width,
			Height:               resolved.Rect.Height,
			MinWidth:             int(app.WindowMinW),
			MinHeight:            int(app.WindowMinH),
			Hidden:               hiddenFlag,
			Maximized:            resolved.Maximized,
			FullScreen:           resolved.Fullscreen,
			TitleBarStyle:        mygo.TitleBarHidden,
			HideWindowButtons:    bui.CustomWindowControls(),
			TitleBarHeight:       int(tbHeight),
			TrafficLightPosition: trafficPt,
			BackgroundColor:      "light-dark(#f0f2f4, #14191e)",
			Content:              ui.View(ws.Render),
			Page:                 mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
		}
		if resolved.HasPosition {
			winOpts.X = resolved.Rect.X
			winOpts.Y = resolved.Rect.Y
		}
		winOpts.Vibrancy = app.MainWindowVibrancy(ws.State())
		win := mygo.NewWindow(winOpts)
		modals.EnsureWindowSurfaceFocus(win)
		app.InitWindowGlass(win, winOpts.Vibrancy)
		app.InitTrafficLights(win, trafficPt.X, trafficPt.Y)
		ws.AttachWindow(win)
		win.OnShow(func() { hiddenByApp, panelRequested = false, false })
		win.OnBlur(func() {
			if !isQuitting {
				app.ScheduleMemoryRelease(3 * time.Second)
			}
		})
		if resolved.HasPosition && resolved.Rect.X == 0 && resolved.Rect.Y == 0 &&
			!resolved.Maximized && !resolved.Fullscreen && !hiddenFlag {
			win.SetBounds(resolved.Rect)
		}
		win.OnClose(func(e *mygo.CloseEvent) {
			if isQuitting {
				return
			}
			if (runtime.GOOS == "darwin" || (ws.State().CloseToTray && bgTray != nil)) && !isIsolatedRun {
				if err := ws.FlushDirtySessions(); err != nil {
					e.PreventDefault()
					return
				}
				ws.FlushBackgroundState()
				ws.AI().Flush()
				e.PreventDefault()
				win.Hide()
				app.ScheduleMemoryRelease(1500 * time.Millisecond)
				return
			}
			// On Windows/Linux without an active background tray (and isolated runs),
			// closing the main window must quit the entire app rather than leaving
			// hidden Quick Note / Search panels alive. Route through App.Quit() so
			// OnBeforeQuit flushes or cancels cleanly while the main window is still intact.
			e.PreventDefault()
			mygo.App.Quit()
		})
		win.OnClosed(func() {
			if !isQuitting && ((runtime.GOOS != "darwin" && (!ws.State().CloseToTray || bgTray == nil)) || isIsolatedRun) {
				mygo.App.Quit()
			}
		})
		return win
	}

	pluginSystemAttached := false
	handleDeepLink := func(rawURL string) {
		u, err := url.Parse(rawURL)
		if err != nil || u.User != nil {
			return
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "block" && scheme != "blockmd" {
			return
		}
		switch strings.ToLower(u.Host) {
		case "quick":
			ws.QuickNote().Show()
		case "collab":
			if !mygo.App.IsReady() {
				launchStoreLink = rawURL
				return
			}
			revealMainWindow()
			ws.OpenCollabInviteURL(rawURL)
		case "open":
			if p := u.Query().Get("path"); p != "" {
				if mygo.App.IsReady() {
					revealMainWindow()
				}
				_ = ws.OpenDeepLinkedFile(p)
			}
		case "settings":
			if !mygo.App.IsReady() {
				launchStoreLink = rawURL
				return
			}
			revealMainWindow()
			if pid := strings.TrimSpace(u.Query().Get("plugin")); pid != "" {
				ws.OpenSettings(modals.TabPluginPrefix + pid)
			} else if tab := strings.TrimSpace(u.Query().Get("tab")); tab != "" {
				ws.OpenSettings(tab)
			} else {
				ws.OpenSettings("appearance")
			}
		case "store", "install":
			if !mygo.App.IsReady() {
				launchStoreLink = rawURL
				return
			}
			revealMainWindow()
			target := strings.TrimSpace(u.Query().Get("repo"))
			if target == "" {
				target = strings.TrimSpace(u.Query().Get("url"))
			}
			if target == "" {
				target = strings.TrimSpace(u.Query().Get("id"))
			}
			ws.OpenPluginStoreSource(target)
		case "plugin":
			if !mygo.App.IsReady() || !pluginSystemAttached {
				if len(pendingPluginURIs) < maxPendingPluginURIs {
					pendingPluginURIs = append(pendingPluginURIs, rawURL)
				}
				return
			}
			revealMainWindow()
			ws.HandlePluginURI(rawURL)
		}
	}

	mygo.App.OnSecondInstance(func(args []string, wd string) {
		revealMainWindow()
		endOfFlags := false
		for _, raw := range args {
			if raw == "" {
				continue
			}
			if !endOfFlags {
				if raw == "--" {
					endOfFlags = true
					continue
				}
				if strings.HasPrefix(raw, "-") {
					continue
				}
			}
			lower := strings.ToLower(strings.TrimSpace(raw))
			if strings.HasPrefix(lower, "block://") || strings.HasPrefix(lower, "blockmd://") {
				handleDeepLink(strings.TrimSpace(raw))
				continue
			}
			_ = ws.OpenExternalTarget(raw, wd)
		}
	})

	mygo.App.OnOpenFile(func(path string) {
		if strings.TrimSpace(path) == "" {
			return
		}
		if mygo.App.IsReady() {
			revealMainWindow()
		}
		_ = ws.OpenExternalTarget(path, "")
	})

	mygo.App.OnOpenURL(handleDeepLink)
	var launchNotification string
	if !smokeFlag && os.Getenv("MYGO_AUTOMATION") == "" {
		mygo.App.OnNotificationClick(func(id string) {
			if !pluginSystemAttached {
				launchNotification = id
				return
			}
			ws.HandlePluginNotificationClick(id)
		})
	}

	mygo.App.OnWindowAllClosed(func() {
		if (runtime.GOOS != "darwin" && (!ws.State().CloseToTray || bgTray == nil)) || isIsolatedRun {
			mygo.App.Quit()
		}
	})

	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hiddenFlag {
			mainWin := ws.Window()
			if !hasVisibleWindows || mainWin == nil || mainWin.IsDestroyed() || !mainWin.IsVisible() || mainWin.IsMinimized() {
				openMainWindow()
			}
		}
	})

	mygo.App.OnDidResignActive(func() {
		if !isQuitting {
			app.ScheduleMemoryRelease(3 * time.Second)
		}
	})

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if err := ws.FlushDirtySessionsForQuit(); err != nil {
			e.PreventDefault()
			return
		}
		if err := ws.QuickNote().Flush(); err != nil {
			e.PreventDefault()
			return
		}
		isQuitting = true
		ws.StopMindMapIntro()
		app.CancelScheduledMemoryRelease()
		ws.StopExternalSync()
		modals.SetAppQuitting(true)
		if u := ws.Updater(); u != nil && u.Snapshot().Status == updater.StatusReady {
			ws.RecordLastUpdatedFrom(updater.CurrentVersion())
		}
		ws.FlushBackgroundState()
		ws.AI().Shutdown()
		ws.MarkCleanExit()
		if sup := ws.Plugins(); sup != nil {
			sup.ShutdownAll()
		}
		ws.CleanupPluginStage()
		destroyBgTray()
		files.ShutdownFileDialogs()
		plugins.WaitFileAssociationSyncTimeout(50 * time.Millisecond)
	})

	mygo.App.OnQuitCanceled(func() {
		isQuitting = false
		modals.SetAppQuitting(false)
		ws.ResumeExternalSync()
		ws.ResumeTelemetrySession()
		files.ResumeFileDialogs()
	})

	startDeferredServices := func() {
		if isQuitting {
			return
		}
		if !hiddenFlag && !smokeFlag && os.Getenv("MYGO_AUTOMATION") == "" {
			ws.StartMindMapIntro()
		}
		if !smokeFlag && os.Getenv("MYGO_AUTOMATION") == "" {
			ws.AttachPluginSystem(func() { revealMainWindow() })
			ws.StartPluginDevWatch()
			if sup := ws.Plugins(); sup != nil {
				go func() {
					if err := sup.StartMCPServer(); err != nil {
						files.LogErrorf("start plugin mcp server failed: %v", err)
					}
				}()
			}
			pluginSystemAttached = true
			if launchNotification != "" {
				ws.HandlePluginNotificationClick(launchNotification)
				launchNotification = ""
			}
			if len(pendingPluginURIs) > 0 {
				queued := pendingPluginURIs
				pendingPluginURIs = nil
				revealMainWindow()
				for _, uri := range queued {
					ws.HandlePluginURI(uri)
				}
			}
		}
		if launchStoreLink != "" {
			handleDeepLink(launchStoreLink)
			launchStoreLink = ""
		}
		if !isIsolatedRun {
			if runtime.GOOS != "darwin" || theme.NeedsHarmonyFont() {
				go files.EnsureHarmonyFontsAsync(files.AppDataDir(), ws.InvalidateAllWindows)
			}
			if strings.TrimSpace(os.Getenv("BLOCK_DATA_DIR")) == "" {
				go func() {
					_ = plugins.SyncCurrentExecFileAssociations(files.AppDataDir())
				}()
			}
			go feedback.CleanTemp()
		}
		if !smokeFlag && !smokeOnceFlag && os.Getenv("MYGO_AUTOMATION") == "" {
			time.AfterFunc(450*time.Millisecond, func() {
				if isQuitting {
					return
				}
				ws.AI().PrewarmModelsAsync()
				if !hiddenFlag {
					files.PrewarmFileDialogs()
				}
			})
		}
		if (!isIsolatedRun || os.Getenv("BLOCK_MOCK_UPDATE") == "1") && ws.Updater() != nil {
			time.AfterFunc(600*time.Millisecond, func() {
				if !isQuitting {
					ws.Updater().StartAutomatic()
				}
			})
		}
		app.ScheduleMemoryRelease(5 * time.Second)
	}

	if useDeferredStartup {
		ws.SetStartupHooks(applyLaunchTargets, startDeferredServices)
	}

	mygo.App.WhenReady(func() {
		if !isIsolatedRun {
			editor.EnableCollabClipboard()
		}
		prevDark := theme.IsDark()
		theme.SetThemeMode(ws.State().Theme, mygo.Theme.IsDark())
		if sup := ws.Plugins(); sup != nil && prevDark != theme.IsDark() {
			sup.SyncTheme()
		}
		mygo.Theme.OnUpdated(func() {
			dark := theme.IsDark()
			theme.SetThemeMode(ws.State().Theme, mygo.Theme.IsDark())
			if sup := ws.Plugins(); sup != nil && dark != theme.IsDark() {
				sup.SyncTheme()
			}
			ws.NotifyPluginStageThemeChanged()
			ws.SearchWindow().Invalidate()
			ws.QuickNote().RefreshStyle()
			ws.RequestRedraw()
		})

		openMainWindow()
		if !useDeferredStartup {
			if !smokeFlag && os.Getenv("MYGO_AUTOMATION") == "" {
				ws.AttachPluginSystem(func() { revealMainWindow() })
				ws.StartPluginDevWatch()
				if sup := ws.Plugins(); sup != nil {
					if err := sup.StartMCPServer(); err != nil {
						files.LogErrorf("start plugin mcp server failed: %v", err)
					}
				}
				pluginSystemAttached = true
				if launchNotification != "" {
					ws.HandlePluginNotificationClick(launchNotification)
					launchNotification = ""
				}
				if len(pendingPluginURIs) > 0 {
					queued := pendingPluginURIs
					pendingPluginURIs = nil
					revealMainWindow()
					for _, uri := range queued {
						ws.HandlePluginURI(uri)
					}
				}
			}
			if !smokeFlag && !smokeOnceFlag && os.Getenv("MYGO_AUTOMATION") == "" {
				ws.AI().PrewarmModelsAsync()
			}
			if launchStoreLink != "" {
				handleDeepLink(launchStoreLink)
				launchStoreLink = ""
			}
			ws.QuickNote().AttachDesktop()
			ws.SearchWindow().AttachDesktop()
		}
		if runtime.GOOS == "darwin" && !hiddenFlag {
			// Order the workspace out before macOS hides the app. Otherwise
			// ordering either floating window front restores the workspace too.
			modals.ObserveAppVisibility(func() {
				hidingApp = true
				panelRequested = false
				defer func() { hidingApp = false }()
				w := ws.Window()
				if w != nil && !w.IsDestroyed() && w.IsVisible() && !w.IsMinimized() {
					hiddenByApp = true
					w.Hide()
				}
				// Clear controller visibility too. Otherwise a hidden panel can
				// suppress workspace activation or consume the next shortcut.
				if ws.QuickNote().IsVisible() {
					ws.QuickNote().Hide()
				}
				ws.SearchWindow().Hide()
			}, func() {
				if hiddenByApp && !panelRequested && !mygo.App.IsHidden() {
					openMainWindow()
				}
			})
			// Cmd-Tab can activate Block without another unhide after a panel
			// was dismissed. Quick Note itself activates Block to receive input.
			mygo.App.OnDidBecomeActive(func() {
				if hiddenByApp && !panelRequested && !hidingApp && !mygo.App.IsHidden() && !ws.QuickNote().IsVisible() && !ws.SearchWindow().IsVisible() {
					openMainWindow()
				}
			})
		}
		syncMenuAndHotkeys(ws.State())
		syncTray(ws.State())
		if !useDeferredStartup {
			if (!isIsolatedRun || os.Getenv("BLOCK_MOCK_UPDATE") == "1") && ws.Updater() != nil {
				ws.Updater().StartAutomatic()
			}
			app.ScheduleMemoryRelease(5 * time.Second)
		}
	})

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		for sig := range sigCh {
			files.LogInfof("received exit signal: %v", sig)
			if !mygo.App.IsReady() {
				break
			}
			// Quit posts to the main thread. MyGo starts its exit timeout
			// only after saving succeeds and the quit is accepted.
			mygo.App.Quit()
		}
		_ = ws.FlushDirtySessionsForQuit()
		if q := ws.QuickNote(); q != nil {
			_ = q.Flush()
		}
		ws.FlushBackgroundState()
		if a := ws.AI(); a != nil {
			a.Shutdown()
		}
		os.Exit(0)
	}()

	if err := mygo.App.Run(); err != nil {
		files.LogErrorf("App.Run exited with error: %v", err)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
