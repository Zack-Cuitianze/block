package editor

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"block/internal/codepreview"
	"block/internal/files"
	"block/internal/markdown"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func init() {
	markdown.RegisterMindMapRenderer(mindmap.RenderMarkdownRaster)
}

const maxMindMapImportBytes = 32 * 1024 * 1024 // 32 MiB hard read cap for imported files

// MindMapAIHost carries workspace AI overlay state into fullscreen MindMap chrome.
type MindMapAIHost struct {
	AIOpen            bool
	AIShortcut        string
	OnToggleAI        func()
	RightOverlayInset float32
	BlockEscape       bool
}

// SetMindMapAIHost updates workspace AI overlay integration for MindMap blocks.
func (s *Session) SetMindMapAIHost(host MindMapAIHost) {
	if s == nil {
		return
	}
	s.mindMapAIHost = host
}

// SetMindMapConfig updates the native MindMap renderer configuration.
func (s *Session) SetMindMapConfig(cfg mindmap.Config) {
	if s == nil {
		return
	}
	prevTheme := s.mindMapCfg.InitialExportTheme
	s.mindMapCfg = cfg
	s.mindMapCfgSet = true
	if cfg.InitialExportTheme != prevTheme {
		if et := mindmap.ParseExportTheme(cfg.InitialExportTheme); et != "" {
			for _, st := range s.mindMapStates {
				if st != nil {
					st.ExportTheme = et
				}
			}
		}
	}
}

// SetNotifyFunc registers a host toast callback used for MindMap import/export feedback.
func (s *Session) SetNotifyFunc(fn func(msg, tone string)) {
	if s == nil {
		return
	}
	s.onNotify = fn
}

// SetMindMapTutorialSeenFunc registers a host callback invoked when the user
// dismisses the first-use MindMap tutorial onboarding so it persists in AppState.
func (s *Session) SetMindMapTutorialSeenFunc(fn func()) {
	if s == nil {
		return
	}
	s.onMindMapTutorialSeen = fn
}

// SetMindMapShortcutsSeenFunc registers a host callback invoked when the user
// clicks the top-level MindMap shortcuts button once so it collapses into the
// overflow menu and persists in AppState.
func (s *Session) SetMindMapShortcutsSeenFunc(fn func()) {
	if s == nil {
		return
	}
	s.onMindMapShortcutsSeen = fn
}

// SetMindMapExportThemeChangeFunc registers a host callback invoked when the user
// changes the MindMap raster/PDF export background theme so it persists in AppState.
func (s *Session) SetMindMapExportThemeChangeFunc(fn func(theme string)) {
	if s == nil {
		return
	}
	s.onMindMapExportThemeChange = fn
}

func (s *Session) effectiveMindMapConfig() mindmap.Config {
	if s != nil && s.mindMapCfgSet {
		return s.mindMapCfg
	}
	cfg := mindmap.DefaultConfig()
	cfg.Enabled = true
	return cfg
}

func (s *Session) mindMapState(id model.BlockID) *mindmap.BlockState {
	if s.mindMapStates == nil {
		s.mindMapStates = make(map[model.BlockID]*mindmap.BlockState)
	}
	if st, ok := s.mindMapStates[id]; ok && st != nil {
		return st
	}
	st := mindmap.NewBlockState(s.effectiveMindMapConfig())
	s.mindMapStates[id] = st
	s.restoreMindMapViewState(id, st)
	return st
}

// HasMindMapFullscreen reports whether any live MindMap block in this session is open in fullscreen.
// Any stale Fullscreen flag belonging to a deleted or converted block is cleared automatically.
func (s *Session) HasMindMapFullscreen() bool {
	if s == nil || len(s.mindMapStates) == 0 {
		return false
	}
	live := make(map[model.BlockID]bool)
	if s.doc != nil {
		for i := range s.doc.Blocks {
			b := &s.doc.Blocks[i]
			if b.Kind == model.BlockCode && codepreview.CanonicalLanguage(b.Language) == "mindmap" {
				live[b.ID] = true
			}
		}
	}
	active := false
	for id, st := range s.mindMapStates {
		if st == nil {
			continue
		}
		if !live[id] {
			st.CancelFullscreen()
			continue
		}
		if st.Fullscreen {
			active = true
		}
	}
	return active
}

func (s *Session) hasMindMapStateMatching(pred func(*mindmap.BlockState) bool) bool {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return false
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		if st := s.mindMapStates[b.ID]; st != nil && pred(st) {
			return true
		}
	}
	return false
}

func (s *Session) clearMindMapFocus() {
	if s == nil || len(s.mindMapStates) == 0 {
		return
	}
	for _, st := range s.mindMapStates {
		if st != nil {
			st.ClearFocus()
		}
	}
}

func (s *Session) clearOtherMindMapFocus(keepID model.BlockID) {
	if s == nil || len(s.mindMapStates) == 0 {
		return
	}
	for id, st := range s.mindMapStates {
		if st != nil && id != keepID {
			st.ClearFocus()
		}
	}
}

// HasMindMapFocus reports whether any live MindMap block currently owns keyboard focus.
func (s *Session) HasMindMapFocus(c *ui.Context) bool {
	return c != nil && s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.HasFocus(c)
	})
}

// HasMindMapEscapeOwner reports whether any live MindMap block currently owns Escape
// (inline node editing, IME composition, find/link inputs, popovers, drag/box-select,
// multi-selection, outline zoom, or fullscreen overlay).
func (s *Session) HasMindMapEscapeOwner(c *ui.Context) bool {
	return s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.HasEscapeOwner(c)
	})
}

// HasMindMapZoomOwner reports whether any live MindMap block currently owns canvas zoom shortcuts.
func (s *Session) HasMindMapZoomOwner(c *ui.Context) bool {
	return s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.HasZoomOwner(c)
	})
}

// HasMindMapFindActive reports whether any live MindMap block has its in-canvas
// Find bar open and currently owns focus (or fullscreen).
func (s *Session) HasMindMapFindActive(c *ui.Context) bool {
	return s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.HasFindActive(c)
	})
}

// CapturesMindMapShortcut reports whether any focused live MindMap block handles
// the given keyboard shortcut in its current view and state.
func (s *Session) CapturesMindMapShortcut(c *ui.Context, mods ui.Modifiers, key ui.Key) bool {
	return c != nil && s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.CapturesShortcut(c, mods, key)
	})
}

// HasMindMapCanvasFocus reports whether a MindMap canvas (not one of its text
// fields) currently holds keyboard focus.
func (s *Session) HasMindMapCanvasFocus(c *ui.Context) bool {
	return c != nil && s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.HasCanvasFocus(c)
	})
}

func (s *Session) hasActiveMindMapLocalModalOrEdit() bool {
	return s.hasMindMapStateMatching(func(st *mindmap.BlockState) bool {
		return st.EditingID != 0 || st.LinkNodeID != 0 || st.LinkComposing || st.FindOpen || st.FindComposing || st.ComposeText != "" || st.OutlineComposing || st.SourceComposing || st.TutorialOpen || st.ShortcutsOpen || st.ExportMenuOpen || st.ImportResult != nil || st.BoxSelecting || st.Panning || st.DragActive || st.DragNodeID != 0
	})
}

func (s *Session) disposeMindMaps() {
	if s == nil {
		return
	}
	for _, st := range s.mindMapStates {
		if st != nil {
			st.Dispose()
		}
	}
}

func (s *Session) pauseMindMapTutorials() {
	if s == nil {
		return
	}
	for _, st := range s.mindMapStates {
		if st != nil {
			st.PauseTutorial()
		}
	}
}

// CloseMindMapFullscreen exits fullscreen mode for any active MindMap block.
func (s *Session) CloseMindMapFullscreen() {
	if s == nil {
		return
	}
	for id, st := range s.mindMapStates {
		if st != nil && st.IsFullscreenOverlayActive() {
			st.ExitFullscreen(s.mindMapCallbacks(nil, id, s.readOnly))
		}
	}
}

func (s *Session) dismissMindMapTransient() bool {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return false
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		if st := s.mindMapStates[b.ID]; st != nil && st.DismissTransient(s.mindMapCallbacks(nil, b.ID, s.readOnly)) {
			return true
		}
	}
	return false
}

// HandleMindMapZoom handles Cmd+0 / Cmd+= / Cmd+- / 100% reset from the native menu bar when
// a MindMap block is open in fullscreen or currently active in Map view.
// mode: 0 = fit, 2 = 100%, >0 = zoom in, <0 = zoom out.
func (s *Session) HandleMindMapZoom(mode int) bool {
	return s.HandleMindMapZoomContext(nil, mode)
}

// HandleMindMapZoomContext routes zoom shortcuts using live focus context when available.
func (s *Session) HandleMindMapZoomContext(c *ui.Context, mode int) bool {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return false
	}
	var target *mindmap.BlockState
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		st := s.mindMapStates[b.ID]
		if st == nil || st.View != mindmap.ViewMap {
			continue
		}
		if st.Fullscreen {
			target = st
			break
		}
		if st.HasZoomOwner(c) {
			target = st
		}
	}
	if target == nil {
		return false
	}
	switch {
	case mode == 0:
		target.FitCanvas()
	case mode == 2:
		target.ResetZoom()
	case mode > 0:
		target.ZoomBy(1.15)
	default:
		target.ZoomBy(1.0 / 1.15)
	}
	return true
}

// OpenMindMapFind opens the in-canvas find bar when a MindMap block is open in
// fullscreen or currently holds focus.
func (s *Session) OpenMindMapFind() bool {
	return s.openMindMapFind(nil)
}

func (s *Session) openMindMapFind(c *ui.Context) bool {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return false
	}
	var target *mindmap.BlockState
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		st := s.mindMapStates[b.ID]
		if st == nil {
			continue
		}
		if st.Fullscreen {
			target = st
			break
		}
		if st.HasFindOwner(c) {
			target = st
		}
	}
	if target == nil {
		return false
	}
	target.OpenFind()
	return true
}

func (s *Session) mindMapCallbacks(c *ui.Context, blockID model.BlockID, readOnly bool) mindmap.Callbacks {
	return mindmap.Callbacks{
		OnDocumentScroll: s.ForwardDocumentScroll,
		ReadOnly:         readOnly,
		OnChange: func(newMarkdown string) {
			if readOnly || s.doc == nil {
				return
			}
			idx := s.blockIndexByID(blockID)
			if idx < 0 || idx >= len(s.doc.Blocks) {
				return
			}
			b := &s.doc.Blocks[idx]
			if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
				return
			}
			if b.Code == newMarkdown {
				return
			}
			snap := s.captureBlockUndo(idx, tableCellKey{})
			if st := s.mindMapStates[blockID]; st != nil {
				if prev := st.TakeHistorySelection(b.Code); prev != nil {
					snap.mindMap = &mindMapUndo{block: blockID, selection: *prev}
				}
			}
			s.pushUndoSnapshot(snap)
			defer s.reuseTextEditIndexes(idx, b, *b, s.docRev)
			b.Code = newMarkdown
			b.Dirty = true
			b.CleanSource = ""
			s.markDirty()
		},
		OnUndo: func() {
			if !readOnly {
				s.Undo()
			}
		},
		OnRedo: func() {
			if !readOnly {
				s.Redo()
			}
		},
		CanUndo: s.CanUndo,
		CanRedo: s.CanRedo,
		OnOpenLink: func(target string) {
			if c != nil {
				s.openBlockLink(c.Services(), target)
			}
		},
		OnCheckLinkStatus: func(target string) mindmap.LinkStatus {
			if strings.TrimSpace(target) == "" {
				return mindmap.LinkStatusNone
			}
			if mindmap.ClassifyLink(target) == mindmap.LinkWeb {
				return mindmap.LinkStatusExternal
			}
			known, exists := s.CheckLocalLinkExists(target)
			if !known || exists {
				return mindmap.LinkStatusValid
			}
			return mindmap.LinkStatusBroken
		},
		OnListNotes: func() []mindmap.NoteCandidate {
			if s.host == nil {
				return nil
			}
			nb := s.host.ActiveNotebook()
			if nb == "" {
				return nil
			}
			entries, err := s.host.ListNotebookFiles(nb)
			if err != nil {
				return nil
			}
			noteDir := ""
			if strings.TrimSpace(s.notePath) != "" {
				noteDir = s.mediaDir()
			}
			projRoot := s.projectRootDir()
			if projRoot == "" {
				projRoot = nb
			}
			anchor := s.pathScopeSnapshot(noteDir, projRoot)
			sameTarget := func(rel, targetAbs string) bool {
				res := resolveMarkdownLocalTarget(rel, noteDir, projRoot, anchor)
				if !res.exists || res.isDir {
					return false
				}
				if filepath.Clean(res.absPath) == filepath.Clean(targetAbs) {
					return true
				}
				fiA, errA := os.Stat(res.absPath)
				fiB, errB := os.Stat(targetAbs)
				return errA == nil && errB == nil && os.SameFile(fiA, fiB)
			}
			var out []mindmap.NoteCandidate
			var walk func(list []model.FileEntry)
			walk = func(list []model.FileEntry) {
				for _, e := range list {
					if e.IsDir {
						walk(e.Children)
						continue
					}
					if !e.IsMarkdown {
						continue
					}
					nbRel, rErr := filepath.Rel(nb, e.Path)
					if rErr != nil {
						nbRel = e.RawName
					}
					displayRel := filepath.ToSlash(nbRel)
					linkRel := displayRel
					if noteDir != "" {
						if noteRel, nErr := filepath.Rel(noteDir, e.Path); nErr == nil && noteRel != "" {
							cand := filepath.ToSlash(noteRel)
							if sameTarget(cand, e.Path) {
								linkRel = cand
							}
						}
					}
					out = append(out, mindmap.NoteCandidate{
						Title:       e.Name,
						RelPath:     linkRel,
						DisplayPath: displayRel,
					})
				}
			}
			walk(entries)
			return out
		},
		OnPickImportFile: func(onImported func(root *mindmap.Node, report mindmap.ImportReport)) {
			if onImported == nil || s.doc == nil {
				return
			}
			idx := s.blockIndexByID(blockID)
			if idx < 0 || idx >= len(s.doc.Blocks) {
				return
			}
			expectedNote := s.notePath
			expectedRev := s.docRev
			expectedCode := s.doc.Blocks[idx].Code
			defaultDir := ""
			if expectedNote != "" {
				defaultDir = filepath.Dir(expectedNote)
			}
			go func() {
				paths, err := files.OpenDialog(nil, mygo.OpenDialogOptions{
					Title:       theme.Tr("导入思维导图", "Import mind map"),
					DefaultPath: defaultDir,
					Filters: []mygo.FileFilter{
						{
							Name:       theme.Tr("思维导图文件", "Mind map files"),
							Extensions: []string{"xmind", "mm", "opml", "md", "markdown"},
						},
					},
				})
				if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
					return
				}
				picked := paths[0]
				data, readErr := readFileBounded(picked, maxMindMapImportBytes)
				var root *mindmap.Node
				var report mindmap.ImportReport
				var parseErr error
				if readErr == nil {
					root, report, parseErr = mindmap.ImportBytes(picked, data)
				}
				mygo.RunOnMain(func() {
					if readErr != nil {
						if s.onNotify != nil {
							s.onNotify(theme.Tr("读取文件失败：", "Failed to read file: ")+readErr.Error(), "danger")
						}
						if s.host != nil {
							s.host.RequestRedraw()
						}
						return
					}
					if parseErr != nil {
						if s.onNotify != nil {
							s.onNotify(theme.Tr("导入失败：", "Import failed: ")+parseErr.Error(), "danger")
						}
						if s.host != nil {
							s.host.RequestRedraw()
						}
						return
					}
					// Verify session, active note, block identity/kind, and document version before applying.
					if s.doc == nil || s.notePath != expectedNote || (s.host != nil && expectedNote != "" && s.host.ActiveNotePath() != expectedNote) {
						if s.onNotify != nil {
							s.onNotify(theme.Tr("原笔记已切换或关闭，已取消导入", "Original note was switched or closed; import cancelled"), "warning")
						}
						return
					}
					curIdx := s.blockIndexByID(blockID)
					if curIdx < 0 || curIdx >= len(s.doc.Blocks) {
						if s.onNotify != nil {
							s.onNotify(theme.Tr("目标思维导图块已删除，已取消导入", "Target mind map block was deleted; import cancelled"), "warning")
						}
						return
					}
					curBlock := &s.doc.Blocks[curIdx]
					if curBlock.Kind != model.BlockCode || codepreview.CanonicalLanguage(curBlock.Language) != "mindmap" {
						if s.onNotify != nil {
							s.onNotify(theme.Tr("目标块类型已变更，已取消导入", "Target block kind changed; import cancelled"), "warning")
						}
						return
					}
					if s.docRev != expectedRev || curBlock.Code != expectedCode {
						if s.onNotify != nil {
							s.onNotify(theme.Tr("导入期间导图内容已被修改，请重新导入以避免覆盖", "Mind map changed during import; retry to avoid overwriting newer edits"), "warning")
						}
						return
					}
					onImported(root, report)
					if s.host != nil {
						s.host.RequestRedraw()
					}
				})
			}()
		},
		OnSaveExportFile: func(defaultName, ext string, data []byte, onDone func(savedPath string, err error)) {
			ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
			if ext == "" {
				ext = "md"
			}
			fileName := filepath.Base(strings.TrimSpace(defaultName))
			if fileName == "" || fileName == "." || fileName == ".." {
				fileName = "mindmap"
			}
			if !strings.HasSuffix(strings.ToLower(fileName), "."+ext) {
				fileName += "." + ext
			}
			fallbackDir := ""
			if s.notePath != "" {
				fallbackDir = filepath.Dir(s.notePath)
			}
			targetDir := files.DownloadsDir(fallbackDir)
			if strings.TrimSpace(targetDir) == "" {
				targetDir = "."
			}
			go func() {
				if mkErr := os.MkdirAll(targetDir, 0o755); mkErr != nil {
					mygo.RunOnMain(func() {
						if onDone != nil {
							onDone("", mkErr)
						}
						if s.host != nil {
							s.host.RequestRedraw()
						}
					})
					return
				}
				dest, writeErr := files.ReserveUniqueFile(filepath.Join(targetDir, fileName))
				if writeErr == nil {
					if writeErr = files.WriteFileAtomic(dest, data, 0o644); writeErr != nil {
						_ = os.Remove(dest)
					}
				}
				if writeErr == nil && mygo.App.IsReady() {
					mygo.Shell.ShowItemInFolder(dest)
				}
				mygo.RunOnMain(func() {
					if onDone != nil {
						onDone(dest, writeErr)
					}
					if s.host != nil {
						s.host.RequestRedraw()
					}
				})
			}()
		},
		OnNotify: func(msg, tone string) {
			if s.onNotify != nil {
				s.onNotify(msg, tone)
			}
		},
		OnTutorialSeen: func() {
			s.mindMapTutorialAutoShown = true
			if s.onMindMapTutorialSeen != nil {
				s.onMindMapTutorialSeen()
			}
		},
		OnShortcutsSeen: func() {
			s.mindMapCfg.ShortcutsSeen = true
			if s.onMindMapShortcutsSeen != nil {
				s.onMindMapShortcutsSeen()
			}
		},
		OnExportThemeChange: func(mode string) {
			s.mindMapCfg.InitialExportTheme = mode
			if et := mindmap.ParseExportTheme(mode); et != "" {
				for _, other := range s.mindMapStates {
					if other != nil {
						other.ExportTheme = et
					}
				}
			}
			if s.onMindMapExportThemeChange != nil {
				s.onMindMapExportThemeChange(mode)
			}
		},
		OnViewStateChange: func(snap mindmap.PersistedViewState) {
			s.persistMindMapViewState(blockID, snap)
		},
		AIOpen:            s.mindMapAIHost.AIOpen,
		AIShortcut:        s.mindMapAIHost.AIShortcut,
		OnToggleAI:        s.mindMapAIHost.OnToggleAI,
		RightOverlayInset: s.mindMapAIHost.RightOverlayInset,
		BlockEscape:       s.mindMapAIHost.BlockEscape,
		OnRequestFocus: func() {
			if idx := s.blockIndexByID(blockID); idx >= 0 {
				s.focusedBlock = idx
				s.selAnchor = Position{Block: idx, Offset: 0}
				s.selHead = Position{Block: idx, Offset: 0}
				s.multiSelFocusPending = false
				s.focusPending = false
				s.focusPreventScroll = false
				s.selSyncPending = false
				s.tableActiveBlock = 0
				s.caretHidden = false
				s.detachedCompose = ""
			}
		},
	}
}

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d MiB import size limit", maxBytes/(1024*1024))
	}
	return data, nil
}

// HandleMindMapNavigation also handles mice that send the system navigation
// shortcuts. Consume them even when there is no edit to undo or redo.
func (s *Session) HandleMindMapNavigation(forward bool) bool {
	if s == nil || s.doc == nil || s.mindMapHistoryTarget == 0 || s.lightbox.Open || s.previewMedia != nil {
		return false
	}
	id := s.mindMapHistoryTarget
	st := s.mindMapStates[id]
	i := s.blockIndexByID(id)
	if st == nil || i < 0 || i >= len(s.doc.Blocks) {
		return false
	}
	b := &s.doc.Blocks[i]
	if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
		return false
	}
	st.NavigateHistory(forward, s.mindMapCallbacks(nil, id, s.readOnly))
	return true
}

func (s *Session) mindMapHistoryKeys(c *ui.Context, id model.BlockID, fullscreen bool) {
	s.mindMapHistoryTarget = id
	// MyGo delivers mouse side buttons as keys, independent of text focus.
	back, forward := c.Shortcut(0, ui.KeyBack), c.Shortcut(0, ui.KeyForward)
	if fullscreen {
		// The workspace suspends its own shortcuts in fullscreen.
		back = back || c.Shortcut(ui.Cmd, ui.KeyBracketLeft)
		forward = forward || c.Shortcut(ui.Cmd, ui.KeyBracketRight)
	}
	if (back || forward) && !c.ShortcutRepeated() && s.HandleMindMapNavigation(forward) {
		c.Invalidate()
	}
}

func (s *Session) renderMindMapCodeBlock(c *ui.Context, idx int, b *model.Block, isFocused, _ bool, readOnly bool) {
	st := s.mindMapState(b.ID)
	st.SetEditorBounds(s.editorRect)
	if isFocused && s.focusPending && !s.needsDetachedSelectionFocus() {
		st.RequestFocus(s.focusPreventScroll)
		s.focusPending = false
		s.focusPreventScroll = false
		s.selSyncPending = false
	}
	cfg := s.effectiveMindMapConfig()
	id := fmt.Sprintf("block-%d", b.ID)
	cb := s.mindMapCallbacks(c, b.ID, readOnly)
	cb.LocalClientID = s.collabLocalClientID()
	cb.PeerSelections = s.collabMindMapPeers(idx)
	cb.OnHostNavKey = func(key ui.Key, mods ui.Modifiers) bool {
		if !s.outlinePanelCapturesNav(nil) || !isOutlineNavKey(key, mods) {
			return false
		}
		return s.handleOutlinePanelKey(c, key, mods)
	}
	prevLayout := st.Layout
	if s.blockViews.remote != nil {
		cfg.DefaultLayout = s.sharedLayout(b.Code)
	}
	bui.WithMenuScale(1, func() {
		if st.RenderInline(c, id, b.Code, cfg, isFocused, cb) {
			s.mindMapHistoryKeys(c, b.ID, false)
		}
	})
	if s.sharedBlocks != nil && (st.Layout != prevLayout || s.sharedBlocks.layoutRev != s.DocRev()) {
		s.publishSharedLayouts()
	}
	if st.HasTabFocus(c) {
		s.frameTabChildFocused = true
	}
}

func (s *Session) renderMindMapFullscreen(c *ui.Context, readOnly bool) {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return
	}
	_ = s.HasMindMapFullscreen()
	cfg := s.effectiveMindMapConfig()
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		st := s.mindMapStates[b.ID]
		if st == nil || !st.IsFullscreenOverlayActive() {
			continue
		}
		st.SetEditorBounds(s.editorRect)
		id := fmt.Sprintf("block-%d", b.ID)
		cb := s.mindMapCallbacks(c, b.ID, readOnly)
		cb.LocalClientID = s.collabLocalClientID()
		cb.PeerSelections = s.collabMindMapPeers(i)
		prevLayout := st.Layout
		if s.blockViews.remote != nil {
			cfg.DefaultLayout = s.sharedLayout(b.Code)
		}
		bui.WithMenuScale(1, func() {
			st.RenderFullscreen(c, id, b.Code, cfg, cb)
			if st.Fullscreen {
				s.mindMapHistoryKeys(c, b.ID, true)
			}
		})
		if s.sharedBlocks != nil && st.Layout != prevLayout {
			s.publishSharedLayouts()
		}
		if st.HasTabFocus(c) {
			s.frameTabChildFocused = true
		}
		return
	}
}

func (s *Session) renderMindMapTutorialOverlay(c *ui.Context, readOnly bool) {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		st := s.mindMapStates[b.ID]
		if st == nil || !st.TutorialOpen {
			continue
		}
		id := fmt.Sprintf("block-%d", b.ID)
		cb := s.mindMapCallbacks(c, b.ID, readOnly)
		bui.WithMenuScale(1, func() {
			st.RenderTutorialOverlay(c, id, cb)
		})
		return
	}
}

// OpenFirstMindMapTutorial opens the animated tutorial for the first MindMap block
// in this session (used for visual verification and programmatic triggers).
func (s *Session) OpenFirstMindMapTutorial(firstRun bool) bool {
	if s == nil || s.doc == nil {
		return false
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		st := s.mindMapState(b.ID)
		st.OpenTutorial(firstRun)
		return true
	}
	return false
}

func (s *Session) activeMindMapForSelection(c *ui.Context) (blockIdx int, blockID model.BlockID, st *mindmap.BlockState) {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return -1, 0, nil
	}
	// 1. A fullscreen MindMap always owns selection context.
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		if st := s.mindMapStates[b.ID]; st != nil && st.Fullscreen {
			return i, b.ID, st
		}
	}
	// 2. If the editor has a regular text/block selection, let text selection win.
	if s.hasNonEmptySelection() {
		return -1, 0, nil
	}
	// 3. Otherwise check the currently focused MindMap block (persists even after
	//    clicking into the AI composer so the selection chip stays attached).
	if s.focusedBlock >= 0 && s.focusedBlock < len(s.doc.Blocks) && s.isMindMapBlock(s.focusedBlock) {
		b := &s.doc.Blocks[s.focusedBlock]
		if st := s.mindMapStates[b.ID]; st != nil {
			return s.focusedBlock, b.ID, st
		}
	}
	if c != nil {
		for i := range s.doc.Blocks {
			b := &s.doc.Blocks[i]
			if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
				continue
			}
			if st := s.mindMapStates[b.ID]; st != nil && st.HasFocus(c) {
				return i, b.ID, st
			}
		}
	}
	return -1, 0, nil
}

func (s *Session) syncMindMapLayoutsToDoc() {
	if s == nil || s.doc == nil || len(s.mindMapStates) == 0 {
		return
	}
	for i := range s.doc.Blocks {
		b := &s.doc.Blocks[i]
		if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
			continue
		}
		if st := s.mindMapStates[b.ID]; st != nil && st.Layout != "" {
			b.MindMapLayout = string(st.Layout)
		}
	}
}
