package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	uiStateFileName        = "ui-state.json"
	uiStateVersion         = 1
	uiStateDebounce        = 300 * time.Millisecond
	maxUIStateNotes        = 800
	maxUIStateNotebooks    = 64
	maxUIStateRecentNotes  = 48
	maxUIStatePluginCards  = 512
	maxUIStateNavEntries   = 64
	maxUIStateClosedTabs   = 32
	maxUIStateRecentMoves  = 16
)

// EmbedViewState stores per-embed UI state (expanded/collapsed, preview height,
// and inline PDF reading position/zoom) without touching Markdown content.
type EmbedViewState struct {
	Open      bool    `json:"open,omitempty"`
	Height    float32 `json:"height,omitempty"`
	PDFPage   int     `json:"pdf_page,omitempty"`
	PDFScroll float32 `json:"pdf_scroll,omitempty"`
	PDFZoom   string  `json:"pdf_zoom,omitempty"`
	PDFScale  float32 `json:"pdf_scale,omitempty"`
}

// MindMapCameraState stores a persisted viewport camera (zoom & pan) for a mind map sheet.
type MindMapCameraState struct {
	Scale float32 `json:"scale,omitempty"`
	PanX  float32 `json:"pan_x,omitempty"`
	PanY  float32 `json:"pan_y,omitempty"`
	Set   bool    `json:"set,omitempty"`
}

// MindMapSheetState stores per-sheet folded nodes and inline/fullscreen cameras.
type MindMapSheetState struct {
	Folds     []string            `json:"folds,omitempty"`
	InlineCam *MindMapCameraState `json:"inline_cam,omitempty"`
	FullCam   *MindMapCameraState `json:"full_cam,omitempty"`
}

// MindMapViewState stores per-mindmap-block view preferences.
type MindMapViewState struct {
	InlineHeight float32                      `json:"inline_height,omitempty"`
	ActiveSheet  string                       `json:"active_sheet,omitempty"`
	ViewMode     string                       `json:"view_mode,omitempty"`
	Sheets       map[string]MindMapSheetState `json:"sheets,omitempty"`
}

// NoteViewState stores per-note or per-file-tab UI state keyed by cleaned path.
type NoteViewState struct {
	Embeds         map[string]EmbedViewState   `json:"embeds,omitempty"`
	MindMaps       map[string]MindMapViewState `json:"mindmaps,omitempty"`
	FoldedHeadings []string                    `json:"folded_headings,omitempty"`
	CodeShowSource map[string]bool             `json:"code_show_source,omitempty"`
	ScrollY        float32                     `json:"scroll_y,omitempty"`
	SourceMode     bool                        `json:"source_mode,omitempty"`
	CSVSeparator   string                      `json:"csv_separator,omitempty"`

	// Standalone non-Markdown file tab state (image / SVG / HTML / PDF).
	Zoom        float32 `json:"zoom,omitempty"`
	ZoomFit     *bool   `json:"zoom_fit,omitempty"`
	PDFPage     int     `json:"pdf_page,omitempty"`
	PDFScroll   float32 `json:"pdf_scroll,omitempty"`
	PDFZoomMode string  `json:"pdf_zoom_mode,omitempty"`

	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// ClosedTabState records one closed tab entry for Cmd+Shift+T restoration.
type ClosedTabState struct {
	Path  string `json:"path"`
	Index int    `json:"index"`
}

// NotebookUIState stores per-notebook workspace UI state (sidebar tree, tabs, navigation).
type NotebookUIState struct {
	ExpandedDirs   []string         `json:"expanded_dirs,omitempty"`
	TreeScrollY    float32          `json:"tree_scroll_y,omitempty"`
	RecentMoveDirs []string         `json:"recent_move_dirs,omitempty"`
	OpenTabs       []string         `json:"open_tabs,omitempty"`
	ActiveTab      string           `json:"active_tab,omitempty"`
	NavEntries     []string         `json:"nav_entries,omitempty"`
	NavCursor      int              `json:"nav_cursor,omitempty"`
	ClosedTabs     []ClosedTabState `json:"closed_tabs,omitempty"`
	UpdatedAt      int64            `json:"updated_at,omitempty"`
}

// UIState is the top-level schema for AppDataDir/ui-state.json.
type UIState struct {
	Version     int                        `json:"version,omitempty"`
	Notes       map[string]NoteViewState   `json:"notes,omitempty"`
	Notebooks   map[string]NotebookUIState `json:"notebooks,omitempty"`
	RecentNotes []string                   `json:"recent_notes,omitempty"`
	PluginCards map[string]bool            `json:"plugin_cards,omitempty"`
	StoreSort   string                     `json:"store_sort,omitempty"`
	StoreSource string                     `json:"store_source,omitempty"`
}

type uiStateCache struct {
	loaded   bool
	path     string
	readErr  error
	data     UIState
	dirty    bool
	dirtySeq uint64
	timer    *time.Timer
}

var (
	uiStateWriteMu        sync.Mutex
	uiStateMu             sync.Mutex
	uiState               uiStateCache
	uiStateTempSeq        atomic.Uint64
	cleanUIStateTempsOnce sync.Once
)

func uiStateFilePath() string {
	return filepath.Join(AppDataDir(), uiStateFileName)
}

func newEmptyUIState() UIState {
	return UIState{
		Version:     uiStateVersion,
		Notes:       make(map[string]NoteViewState),
		Notebooks:   make(map[string]NotebookUIState),
		PluginCards: make(map[string]bool),
	}
}

func sanitizeFloat32Val(v float32) float32 {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return v
}

func sanitizeNonNegFloat32(v float32) float32 {
	v = sanitizeFloat32Val(v)
	if v < 0 {
		return 0
	}
	return v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneCameraState(c *MindMapCameraState) *MindMapCameraState {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

func cloneMindMapSheetState(s MindMapSheetState) MindMapSheetState {
	out := MindMapSheetState{
		InlineCam: cloneCameraState(s.InlineCam),
		FullCam:   cloneCameraState(s.FullCam),
	}
	if len(s.Folds) > 0 {
		out.Folds = append([]string(nil), s.Folds...)
	}
	return out
}

func cloneMindMapViewState(m MindMapViewState) MindMapViewState {
	out := MindMapViewState{
		InlineHeight: m.InlineHeight,
		ActiveSheet:  m.ActiveSheet,
		ViewMode:     m.ViewMode,
	}
	if len(m.Sheets) > 0 {
		out.Sheets = make(map[string]MindMapSheetState, len(m.Sheets))
		for k, sh := range m.Sheets {
			out.Sheets[k] = cloneMindMapSheetState(sh)
		}
	}
	return out
}

func cloneNoteViewState(st NoteViewState) NoteViewState {
	out := NoteViewState{
		ScrollY:      st.ScrollY,
		SourceMode:   st.SourceMode,
		CSVSeparator: st.CSVSeparator,
		Zoom:         st.Zoom,
		ZoomFit:      cloneBoolPtr(st.ZoomFit),
		PDFPage:      st.PDFPage,
		PDFScroll:    st.PDFScroll,
		PDFZoomMode:  st.PDFZoomMode,
		UpdatedAt:    st.UpdatedAt,
	}
	if len(st.Embeds) > 0 {
		out.Embeds = make(map[string]EmbedViewState, len(st.Embeds))
		maps.Copy(out.Embeds, st.Embeds)
	}
	if len(st.MindMaps) > 0 {
		out.MindMaps = make(map[string]MindMapViewState, len(st.MindMaps))
		for k, mm := range st.MindMaps {
			out.MindMaps[k] = cloneMindMapViewState(mm)
		}
	}
	if len(st.FoldedHeadings) > 0 {
		out.FoldedHeadings = append([]string(nil), st.FoldedHeadings...)
	}
	if len(st.CodeShowSource) > 0 {
		out.CodeShowSource = make(map[string]bool, len(st.CodeShowSource))
		maps.Copy(out.CodeShowSource, st.CodeShowSource)
	}
	return out
}

func cloneNotebookUIState(st NotebookUIState) NotebookUIState {
	out := NotebookUIState{
		TreeScrollY: st.TreeScrollY,
		ActiveTab:   st.ActiveTab,
		NavCursor:   st.NavCursor,
		UpdatedAt:   st.UpdatedAt,
	}
	if len(st.ExpandedDirs) > 0 {
		out.ExpandedDirs = append([]string(nil), st.ExpandedDirs...)
	}
	if len(st.RecentMoveDirs) > 0 {
		out.RecentMoveDirs = append([]string(nil), st.RecentMoveDirs...)
	}
	if len(st.OpenTabs) > 0 {
		out.OpenTabs = append([]string(nil), st.OpenTabs...)
	}
	if len(st.NavEntries) > 0 {
		out.NavEntries = append([]string(nil), st.NavEntries...)
	}
	if len(st.ClosedTabs) > 0 {
		out.ClosedTabs = append([]ClosedTabState(nil), st.ClosedTabs...)
	}
	return out
}

func sanitizeCameraState(c *MindMapCameraState) *MindMapCameraState {
	if c == nil || !c.Set {
		return nil
	}
	scale := sanitizeFloat32Val(c.Scale)
	panX := sanitizeFloat32Val(c.PanX)
	panY := sanitizeFloat32Val(c.PanY)
	if scale <= 0 {
		return nil
	}
	return &MindMapCameraState{
		Scale: scale,
		PanX:  panX,
		PanY:  panY,
		Set:   true,
	}
}

func dedupStringsPreserveOrder(items []string, cleanPath bool) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if cleanPath {
			s = filepath.Clean(s)
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeNoteViewState(st *NoteViewState) {
	if st == nil {
		return
	}
	st.ScrollY = sanitizeNonNegFloat32(st.ScrollY)
	st.Zoom = sanitizeNonNegFloat32(st.Zoom)
	if st.PDFPage < 0 {
		st.PDFPage = 0
	}
	st.PDFScroll = sanitizeNonNegFloat32(st.PDFScroll)
	st.PDFZoomMode = strings.TrimSpace(st.PDFZoomMode)
	switch st.CSVSeparator {
	case ",", "\t", ";", "|":
	default:
		st.CSVSeparator = ""
	}

	if len(st.Embeds) > 0 {
		cleanEmbeds := make(map[string]EmbedViewState, len(st.Embeds))
		for k, ev := range st.Embeds {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			ev.Height = sanitizeNonNegFloat32(ev.Height)
			if ev.PDFPage < 0 {
				ev.PDFPage = 0
			}
			ev.PDFScroll = sanitizeNonNegFloat32(ev.PDFScroll)
			ev.PDFZoom = strings.TrimSpace(ev.PDFZoom)
			ev.PDFScale = sanitizeNonNegFloat32(ev.PDFScale)
			if !ev.Open && ev.Height == 0 && ev.PDFPage == 0 && ev.PDFScroll == 0 && ev.PDFZoom == "" && ev.PDFScale == 0 {
				continue
			}
			cleanEmbeds[k] = ev
		}
		if len(cleanEmbeds) == 0 {
			st.Embeds = nil
		} else {
			st.Embeds = cleanEmbeds
		}
	} else {
		st.Embeds = nil
	}

	if len(st.MindMaps) > 0 {
		cleanMM := make(map[string]MindMapViewState, len(st.MindMaps))
		for k, mm := range st.MindMaps {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			mm.InlineHeight = sanitizeNonNegFloat32(mm.InlineHeight)
			mm.ActiveSheet = strings.TrimSpace(mm.ActiveSheet)
			mm.ViewMode = strings.TrimSpace(mm.ViewMode)
			if len(mm.Sheets) > 0 {
				cleanSheets := make(map[string]MindMapSheetState, len(mm.Sheets))
				for sk, sh := range mm.Sheets {
					sk = strings.TrimSpace(sk)
					if sk == "" {
						continue
					}
					sh.Folds = dedupStringsPreserveOrder(sh.Folds, false)
					sh.InlineCam = sanitizeCameraState(sh.InlineCam)
					sh.FullCam = sanitizeCameraState(sh.FullCam)
					if len(sh.Folds) == 0 && sh.InlineCam == nil && sh.FullCam == nil {
						continue
					}
					cleanSheets[sk] = sh
				}
				if len(cleanSheets) == 0 {
					mm.Sheets = nil
				} else {
					mm.Sheets = cleanSheets
				}
			} else {
				mm.Sheets = nil
			}
			if mm.InlineHeight == 0 && mm.ActiveSheet == "" && mm.ViewMode == "" && len(mm.Sheets) == 0 {
				continue
			}
			cleanMM[k] = mm
		}
		if len(cleanMM) == 0 {
			st.MindMaps = nil
		} else {
			st.MindMaps = cleanMM
		}
	} else {
		st.MindMaps = nil
	}

	st.FoldedHeadings = dedupStringsPreserveOrder(st.FoldedHeadings, false)

	if len(st.CodeShowSource) > 0 {
		cleanCode := make(map[string]bool, len(st.CodeShowSource))
		for k, show := range st.CodeShowSource {
			k = strings.TrimSpace(k)
			if k == "" || !show {
				continue
			}
			cleanCode[k] = true
		}
		if len(cleanCode) == 0 {
			st.CodeShowSource = nil
		} else {
			st.CodeShowSource = cleanCode
		}
	} else {
		st.CodeShowSource = nil
	}
}

func isNoteViewStateEmpty(st NoteViewState) bool {
	return len(st.Embeds) == 0 &&
		len(st.MindMaps) == 0 &&
		len(st.FoldedHeadings) == 0 &&
		len(st.CodeShowSource) == 0 &&
		st.ScrollY == 0 &&
		!st.SourceMode &&
		st.CSVSeparator == "" &&
		st.Zoom == 0 &&
		st.ZoomFit == nil &&
		st.PDFPage == 0 &&
		st.PDFScroll == 0 &&
		st.PDFZoomMode == ""
}

func cameraStateEqual(a, b *MindMapCameraState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func noteViewStateEqual(a, b NoteViewState) bool {
	if a.ScrollY != b.ScrollY || a.SourceMode != b.SourceMode || a.CSVSeparator != b.CSVSeparator ||
		a.Zoom != b.Zoom || !boolPtrEqual(a.ZoomFit, b.ZoomFit) ||
		a.PDFPage != b.PDFPage || a.PDFScroll != b.PDFScroll || a.PDFZoomMode != b.PDFZoomMode {
		return false
	}
	if !slices.Equal(a.FoldedHeadings, b.FoldedHeadings) {
		return false
	}
	if !maps.Equal(a.CodeShowSource, b.CodeShowSource) {
		return false
	}
	if !maps.Equal(a.Embeds, b.Embeds) {
		return false
	}
	if len(a.MindMaps) != len(b.MindMaps) {
		return false
	}
	for k, ma := range a.MindMaps {
		mb, ok := b.MindMaps[k]
		if !ok || ma.InlineHeight != mb.InlineHeight || ma.ActiveSheet != mb.ActiveSheet || ma.ViewMode != mb.ViewMode || len(ma.Sheets) != len(mb.Sheets) {
			return false
		}
		for sk, sa := range ma.Sheets {
			sb, ok := mb.Sheets[sk]
			if !ok || !slices.Equal(sa.Folds, sb.Folds) || !cameraStateEqual(sa.InlineCam, sb.InlineCam) || !cameraStateEqual(sa.FullCam, sb.FullCam) {
				return false
			}
		}
	}
	return true
}

func sanitizeNotebookUIState(st *NotebookUIState) {
	if st == nil {
		return
	}
	st.ExpandedDirs = dedupStringsPreserveOrder(st.ExpandedDirs, true)
	st.TreeScrollY = sanitizeNonNegFloat32(st.TreeScrollY)
	st.RecentMoveDirs = dedupStringsPreserveOrder(st.RecentMoveDirs, true)
	if len(st.RecentMoveDirs) > maxUIStateRecentMoves {
		st.RecentMoveDirs = st.RecentMoveDirs[:maxUIStateRecentMoves]
	}
	st.OpenTabs = dedupStringsPreserveOrder(st.OpenTabs, true)
	st.ActiveTab = strings.TrimSpace(st.ActiveTab)
	if st.ActiveTab != "" {
		st.ActiveTab = filepath.Clean(st.ActiveTab)
		if len(st.OpenTabs) > 0 && !slices.Contains(st.OpenTabs, st.ActiveTab) {
			st.ActiveTab = st.OpenTabs[0]
		}
	}
	if len(st.OpenTabs) == 0 {
		st.ActiveTab = ""
	}
	if len(st.NavEntries) > 0 {
		cleanNav := make([]string, 0, len(st.NavEntries))
		cursor := st.NavCursor
		for i, raw := range st.NavEntries {
			p := strings.TrimSpace(raw)
			if p == "" {
				if i <= cursor {
					cursor--
				}
				continue
			}
			p = filepath.Clean(p)
			if len(cleanNav) > 0 && cleanNav[len(cleanNav)-1] == p {
				if i <= cursor {
					cursor--
				}
				continue
			}
			cleanNav = append(cleanNav, p)
		}
		if len(cleanNav) > maxUIStateNavEntries {
			drop := len(cleanNav) - maxUIStateNavEntries
			cleanNav = append([]string(nil), cleanNav[drop:]...)
			cursor -= drop
		}
		st.NavEntries = cleanNav
		if len(cleanNav) == 0 {
			st.NavCursor = -1
		} else {
			if cursor < 0 {
				cursor = 0
			} else if cursor >= len(cleanNav) {
				cursor = len(cleanNav) - 1
			}
			st.NavCursor = cursor
		}
	} else {
		st.NavEntries = nil
		st.NavCursor = -1
	}
	if len(st.ClosedTabs) > 0 {
		cleanClosed := make([]ClosedTabState, 0, len(st.ClosedTabs))
		for _, item := range st.ClosedTabs {
			p := strings.TrimSpace(item.Path)
			if p == "" {
				continue
			}
			p = filepath.Clean(p)
			// Keep only the latest occurrence (top of stack).
			for i := len(cleanClosed) - 1; i >= 0; i-- {
				if cleanClosed[i].Path == p {
					cleanClosed = append(cleanClosed[:i], cleanClosed[i+1:]...)
				}
			}
			cleanClosed = append(cleanClosed, ClosedTabState{Path: p, Index: item.Index})
		}
		if len(cleanClosed) > maxUIStateClosedTabs {
			cleanClosed = append([]ClosedTabState(nil), cleanClosed[len(cleanClosed)-maxUIStateClosedTabs:]...)
		}
		st.ClosedTabs = cleanClosed
	} else {
		st.ClosedTabs = nil
	}
}

func isNotebookUIStateEmpty(st NotebookUIState) bool {
	return len(st.ExpandedDirs) == 0 &&
		st.TreeScrollY == 0 &&
		len(st.RecentMoveDirs) == 0 &&
		len(st.OpenTabs) == 0 &&
		st.ActiveTab == "" &&
		len(st.NavEntries) == 0 &&
		len(st.ClosedTabs) == 0
}

func notebookUIStateEqual(a, b NotebookUIState) bool {
	return a.TreeScrollY == b.TreeScrollY &&
		a.ActiveTab == b.ActiveTab &&
		a.NavCursor == b.NavCursor &&
		slices.Equal(a.ExpandedDirs, b.ExpandedDirs) &&
		slices.Equal(a.RecentMoveDirs, b.RecentMoveDirs) &&
		slices.Equal(a.OpenTabs, b.OpenTabs) &&
		slices.Equal(a.NavEntries, b.NavEntries) &&
		slices.Equal(a.ClosedTabs, b.ClosedTabs)
}

func sanitizeUIState(st *UIState) {
	if st == nil {
		return
	}
	st.Version = uiStateVersion
	if st.Notes == nil {
		st.Notes = make(map[string]NoteViewState)
	} else {
		clean := make(map[string]NoteViewState, len(st.Notes))
		for rawPath, nv := range st.Notes {
			p := strings.TrimSpace(rawPath)
			if p == "" {
				continue
			}
			cp := filepath.Clean(p)
			sanitizeNoteViewState(&nv)
			if isNoteViewStateEmpty(nv) {
				continue
			}
			if prev, exists := clean[cp]; !exists || nv.UpdatedAt >= prev.UpdatedAt {
				clean[cp] = nv
			}
		}
		st.Notes = clean
	}
	if st.Notebooks == nil {
		st.Notebooks = make(map[string]NotebookUIState)
	} else {
		clean := make(map[string]NotebookUIState, len(st.Notebooks))
		for rawRoot, nb := range st.Notebooks {
			r := strings.TrimSpace(rawRoot)
			if r == "" {
				continue
			}
			cr := filepath.Clean(r)
			sanitizeNotebookUIState(&nb)
			if isNotebookUIStateEmpty(nb) {
				continue
			}
			if prev, exists := clean[cr]; !exists || nb.UpdatedAt >= prev.UpdatedAt {
				clean[cr] = nb
			}
		}
		st.Notebooks = clean
	}
	st.RecentNotes = dedupStringsPreserveOrder(st.RecentNotes, true)
	if len(st.RecentNotes) > maxUIStateRecentNotes {
		st.RecentNotes = st.RecentNotes[:maxUIStateRecentNotes]
	}
	if st.PluginCards == nil {
		st.PluginCards = make(map[string]bool)
	} else {
		clean := make(map[string]bool, len(st.PluginCards))
		for k, v := range st.PluginCards {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			clean[k] = v
		}
		st.PluginCards = clean
	}
	st.StoreSort = strings.TrimSpace(st.StoreSort)
	st.StoreSource = strings.TrimSpace(st.StoreSource)
}

func pruneUIStateLocked() {
	if len(uiState.data.Notes) > maxUIStateNotes {
		type entry struct {
			key string
			at  int64
		}
		list := make([]entry, 0, len(uiState.data.Notes))
		for k, v := range uiState.data.Notes {
			list = append(list, entry{key: k, at: v.UpdatedAt})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].at != list[j].at {
				return list[i].at < list[j].at
			}
			return list[i].key < list[j].key
		})
		drop := len(list) - maxUIStateNotes
		for i := range drop {
			delete(uiState.data.Notes, list[i].key)
		}
	}
	if len(uiState.data.Notebooks) > maxUIStateNotebooks {
		type entry struct {
			key string
			at  int64
		}
		list := make([]entry, 0, len(uiState.data.Notebooks))
		for k, v := range uiState.data.Notebooks {
			list = append(list, entry{key: k, at: v.UpdatedAt})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].at != list[j].at {
				return list[i].at < list[j].at
			}
			return list[i].key < list[j].key
		})
		drop := len(list) - maxUIStateNotebooks
		for i := range drop {
			delete(uiState.data.Notebooks, list[i].key)
		}
	}
	if len(uiState.data.RecentNotes) > maxUIStateRecentNotes {
		uiState.data.RecentNotes = append([]string(nil), uiState.data.RecentNotes[:maxUIStateRecentNotes]...)
	}
	if len(uiState.data.PluginCards) > maxUIStatePluginCards {
		keys := make([]string, 0, len(uiState.data.PluginCards))
		for k := range uiState.data.PluginCards {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		drop := len(keys) - maxUIStatePluginCards
		for i := range drop {
			delete(uiState.data.PluginCards, keys[i])
		}
	}
}

func ensureUIStateLoadedLocked() {
	path := uiStateFilePath()
	if uiState.loaded && uiState.path == path {
		return
	}
	if uiState.timer != nil {
		uiState.timer.Stop()
		uiState.timer = nil
	}
	uiState = uiStateCache{
		loaded: true,
		path:   path,
		data:   newEmptyUIState(),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		uiState.readErr = err
		LogWarnf("load ui-state failed (%s), skipping writes to protect file: %v", path, err)
		return
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return
	}
	var parsed UIState
	if err := json.Unmarshal(raw, &parsed); err != nil {
		uiState.readErr = err
		LogWarnf("parse ui-state failed (%s), skipping writes to protect file: %v", path, err)
		return
	}
	sanitizeUIState(&parsed)
	uiState.data = parsed
}

func markUIStateDirtyLocked() {
	if uiState.readErr != nil {
		return
	}
	uiState.dirty = true
	uiState.dirtySeq++
	if uiState.timer != nil {
		uiState.timer.Reset(uiStateDebounce)
		return
	}
	uiState.timer = time.AfterFunc(uiStateDebounce, func() {
		if err := FlushUIState(); err != nil {
			LogWarnf("flush ui-state failed: %v", err)
		}
	})
}

// WarmUIState preloads AppDataDir/ui-state.json into the in-memory cache.
func WarmUIState() {
	uiStateMu.Lock()
	ensureUIStateLoadedLocked()
	uiStateMu.Unlock()
}

// GetNoteViewState returns a deep copy of the persisted view state for path.
func GetNoteViewState(path string) NoteViewState {
	if strings.TrimSpace(path) == "" {
		return NoteViewState{}
	}
	clean := filepath.Clean(path)
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	st, ok := uiState.data.Notes[clean]
	if !ok {
		return NoteViewState{}
	}
	return cloneNoteViewState(st)
}

// UpdateNoteViewState mutates the persisted view state for path and schedules a debounced save.
func UpdateNoteViewState(path string, fn func(*NoteViewState)) {
	if fn == nil || strings.TrimSpace(path) == "" {
		return
	}
	clean := filepath.Clean(path)
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()

	prev, existed := uiState.data.Notes[clean]
	next := cloneNoteViewState(prev)
	fn(&next)
	sanitizeNoteViewState(&next)

	if isNoteViewStateEmpty(next) {
		if existed {
			delete(uiState.data.Notes, clean)
			markUIStateDirtyLocked()
		}
		return
	}
	if existed && noteViewStateEqual(prev, next) {
		return
	}
	next.UpdatedAt = time.Now().Unix()
	uiState.data.Notes[clean] = next
	markUIStateDirtyLocked()
}

func rebasePathWithPrefix(path, cleanOld, sepPrefix, cleanNew string) (string, bool) {
	if path == "" {
		return "", false
	}
	cp := filepath.Clean(path)
	if cp == cleanOld {
		return cleanNew, true
	}
	if strings.HasPrefix(cp, sepPrefix) {
		return filepath.Join(cleanNew, strings.TrimPrefix(cp, sepPrefix)), true
	}
	return path, false
}

func matchesPathOrDescendant(path, cleanTarget, sepPrefix string) bool {
	if path == "" {
		return false
	}
	cp := filepath.Clean(path)
	return cp == cleanTarget || strings.HasPrefix(cp, sepPrefix)
}

func rebaseSlicePaths(list []string, cleanOld, sepPrefix, cleanNew string) ([]string, bool) {
	if len(list) == 0 {
		return list, false
	}
	changed := false
	out := make([]string, len(list))
	for i, p := range list {
		if next, ok := rebasePathWithPrefix(p, cleanOld, sepPrefix, cleanNew); ok {
			out[i] = next
			changed = true
		} else {
			out[i] = p
		}
	}
	if !changed {
		return list, false
	}
	return out, true
}

func removeMatchingPaths(list []string, cleanTarget, sepPrefix string) ([]string, bool) {
	if len(list) == 0 {
		return list, false
	}
	changed := false
	out := make([]string, 0, len(list))
	for _, p := range list {
		if matchesPathOrDescendant(p, cleanTarget, sepPrefix) {
			changed = true
			continue
		}
		out = append(out, p)
	}
	if !changed {
		return list, false
	}
	return out, true
}

func rebaseNotebookReferencesLocked(cleanOld, cleanNew string) bool {
	sepPrefix := cleanOld + string(filepath.Separator)
	changed := false

	if nextRecent, ok := rebaseSlicePaths(uiState.data.RecentNotes, cleanOld, sepPrefix, cleanNew); ok {
		uiState.data.RecentNotes = dedupStringsPreserveOrder(nextRecent, true)
		if len(uiState.data.RecentNotes) > maxUIStateRecentNotes {
			uiState.data.RecentNotes = uiState.data.RecentNotes[:maxUIStateRecentNotes]
		}
		changed = true
	}

	keys := make([]string, 0, len(uiState.data.Notebooks))
	for k := range uiState.data.Notebooks {
		keys = append(keys, k)
	}
	for _, root := range keys {
		nb := uiState.data.Notebooks[root]
		nbChanged := false
		if next, ok := rebaseSlicePaths(nb.ExpandedDirs, cleanOld, sepPrefix, cleanNew); ok {
			nb.ExpandedDirs = next
			nbChanged = true
		}
		if next, ok := rebaseSlicePaths(nb.RecentMoveDirs, cleanOld, sepPrefix, cleanNew); ok {
			nb.RecentMoveDirs = next
			nbChanged = true
		}
		if next, ok := rebaseSlicePaths(nb.OpenTabs, cleanOld, sepPrefix, cleanNew); ok {
			nb.OpenTabs = next
			nbChanged = true
		}
		if next, ok := rebasePathWithPrefix(nb.ActiveTab, cleanOld, sepPrefix, cleanNew); ok {
			nb.ActiveTab = next
			nbChanged = true
		}
		if next, ok := rebaseSlicePaths(nb.NavEntries, cleanOld, sepPrefix, cleanNew); ok {
			nb.NavEntries = next
			nbChanged = true
		}
		if len(nb.ClosedTabs) > 0 {
			for i := range nb.ClosedTabs {
				if next, ok := rebasePathWithPrefix(nb.ClosedTabs[i].Path, cleanOld, sepPrefix, cleanNew); ok {
					nb.ClosedTabs[i].Path = next
					nbChanged = true
				}
			}
		}
		newRoot, rootMoved := rebasePathWithPrefix(root, cleanOld, sepPrefix, cleanNew)
		if nbChanged {
			sanitizeNotebookUIState(&nb)
			nb.UpdatedAt = time.Now().Unix()
			changed = true
		}
		if rootMoved {
			delete(uiState.data.Notebooks, root)
			if !isNotebookUIStateEmpty(nb) {
				uiState.data.Notebooks[newRoot] = nb
			}
			changed = true
		} else if nbChanged {
			if isNotebookUIStateEmpty(nb) {
				delete(uiState.data.Notebooks, root)
			} else {
				uiState.data.Notebooks[root] = nb
			}
		}
	}
	return changed
}

// MoveNoteViewState re-keys view state and workspace references when a note or file is renamed/moved.
func MoveNoteViewState(oldPath, newPath string) {
	MoveDirViewState(oldPath, newPath)
}

// MoveDirViewState re-keys view state for oldDir and all entries beneath oldDir/ to newDir.
func MoveDirViewState(oldDir, newDir string) {
	if strings.TrimSpace(oldDir) == "" || strings.TrimSpace(newDir) == "" {
		return
	}
	cleanOld := filepath.Clean(oldDir)
	cleanNew := filepath.Clean(newDir)
	if cleanOld == cleanNew {
		return
	}
	sepPrefix := cleanOld + string(filepath.Separator)

	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()

	moved := false
	keys := make([]string, 0, len(uiState.data.Notes))
	for k := range uiState.data.Notes {
		keys = append(keys, k)
	}
	for _, k := range keys {
		next, ok := rebasePathWithPrefix(k, cleanOld, sepPrefix, cleanNew)
		if !ok {
			continue
		}
		st := uiState.data.Notes[k]
		delete(uiState.data.Notes, k)
		st.UpdatedAt = time.Now().Unix()
		uiState.data.Notes[next] = st
		moved = true
	}
	if rebaseNotebookReferencesLocked(cleanOld, cleanNew) {
		moved = true
	}
	if moved {
		markUIStateDirtyLocked()
	}
}

// MoveNotebookUIState re-keys notebook UI state and all descendant note states when a notebook moves.
func MoveNotebookUIState(oldRoot, newRoot string) {
	MoveDirViewState(oldRoot, newRoot)
}

// DeleteNoteViewState removes persisted view state and workspace references for path (and descendants if directory).
func DeleteNoteViewState(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	cleanTarget := filepath.Clean(path)
	sepPrefix := cleanTarget + string(filepath.Separator)

	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()

	changed := false
	for k := range uiState.data.Notes {
		if matchesPathOrDescendant(k, cleanTarget, sepPrefix) {
			delete(uiState.data.Notes, k)
			changed = true
		}
	}
	if nextRecent, ok := removeMatchingPaths(uiState.data.RecentNotes, cleanTarget, sepPrefix); ok {
		uiState.data.RecentNotes = nextRecent
		changed = true
	}
	for root, nb := range uiState.data.Notebooks {
		if matchesPathOrDescendant(root, cleanTarget, sepPrefix) {
			delete(uiState.data.Notebooks, root)
			changed = true
			continue
		}
		nbChanged := false
		if next, ok := removeMatchingPaths(nb.ExpandedDirs, cleanTarget, sepPrefix); ok {
			nb.ExpandedDirs = next
			nbChanged = true
		}
		if next, ok := removeMatchingPaths(nb.RecentMoveDirs, cleanTarget, sepPrefix); ok {
			nb.RecentMoveDirs = next
			nbChanged = true
		}
		if next, ok := removeMatchingPaths(nb.OpenTabs, cleanTarget, sepPrefix); ok {
			nb.OpenTabs = next
			nbChanged = true
		}
		if matchesPathOrDescendant(nb.ActiveTab, cleanTarget, sepPrefix) {
			nb.ActiveTab = ""
			nbChanged = true
		}
		if len(nb.NavEntries) > 0 {
			nextNav := make([]string, 0, len(nb.NavEntries))
			cursor := nb.NavCursor
			navRemoved := false
			for i, p := range nb.NavEntries {
				if matchesPathOrDescendant(p, cleanTarget, sepPrefix) {
					if i <= cursor {
						cursor--
					}
					navRemoved = true
					continue
				}
				nextNav = append(nextNav, p)
			}
			if navRemoved {
				nb.NavEntries = nextNav
				nb.NavCursor = cursor
				nbChanged = true
			}
		}
		if len(nb.ClosedTabs) > 0 {
			nextClosed := make([]ClosedTabState, 0, len(nb.ClosedTabs))
			closedRemoved := false
			for _, ct := range nb.ClosedTabs {
				if matchesPathOrDescendant(ct.Path, cleanTarget, sepPrefix) {
					closedRemoved = true
					continue
				}
				nextClosed = append(nextClosed, ct)
			}
			if closedRemoved {
				nb.ClosedTabs = nextClosed
				nbChanged = true
			}
		}
		if nbChanged {
			sanitizeNotebookUIState(&nb)
			if isNotebookUIStateEmpty(nb) {
				delete(uiState.data.Notebooks, root)
			} else {
				nb.UpdatedAt = time.Now().Unix()
				uiState.data.Notebooks[root] = nb
			}
			changed = true
		}
	}
	if changed {
		markUIStateDirtyLocked()
	}
}

// GetNotebookUIState returns a deep copy of the persisted UI state for notebook root.
func GetNotebookUIState(root string) NotebookUIState {
	if strings.TrimSpace(root) == "" {
		return NotebookUIState{NavCursor: -1}
	}
	clean := filepath.Clean(root)
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	st, ok := uiState.data.Notebooks[clean]
	if !ok {
		return NotebookUIState{NavCursor: -1}
	}
	return cloneNotebookUIState(st)
}

// UpdateNotebookUIState mutates the persisted UI state for notebook root and schedules a debounced save.
func UpdateNotebookUIState(root string, fn func(*NotebookUIState)) {
	if fn == nil || strings.TrimSpace(root) == "" {
		return
	}
	clean := filepath.Clean(root)
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()

	prev, existed := uiState.data.Notebooks[clean]
	var next NotebookUIState
	if existed {
		next = cloneNotebookUIState(prev)
	} else {
		next = NotebookUIState{NavCursor: -1}
	}
	fn(&next)
	sanitizeNotebookUIState(&next)

	if isNotebookUIStateEmpty(next) {
		if existed {
			delete(uiState.data.Notebooks, clean)
			markUIStateDirtyLocked()
		}
		return
	}
	if existed && notebookUIStateEqual(prev, next) {
		return
	}
	next.UpdatedAt = time.Now().Unix()
	uiState.data.Notebooks[clean] = next
	markUIStateDirtyLocked()
}

// GetRecentNotes returns a copy of the persisted global recent notes list (newest first).
func GetRecentNotes() []string {
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	if len(uiState.data.RecentNotes) == 0 {
		return nil
	}
	return append([]string(nil), uiState.data.RecentNotes...)
}

// SetRecentNotes replaces the persisted global recent notes list (capped at 48 entries).
func SetRecentNotes(paths []string) {
	cleaned := dedupStringsPreserveOrder(paths, true)
	if len(cleaned) > maxUIStateRecentNotes {
		cleaned = cleaned[:maxUIStateRecentNotes]
	}
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	if slices.Equal(uiState.data.RecentNotes, cleaned) {
		return
	}
	uiState.data.RecentNotes = cleaned
	markUIStateDirtyLocked()
}

// GetPluginCardExpanded returns the persisted expanded state of a plugin sidebar section/card.
func GetPluginCardExpanded(key string) (bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return false, false
	}
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	v, ok := uiState.data.PluginCards[key]
	return v, ok
}

// SetPluginCardExpanded persists the expanded state of a plugin sidebar section/card.
func SetPluginCardExpanded(key string, expanded bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	if prev, ok := uiState.data.PluginCards[key]; ok && prev == expanded {
		return
	}
	if uiState.data.PluginCards == nil {
		uiState.data.PluginCards = make(map[string]bool)
	}
	uiState.data.PluginCards[key] = expanded
	markUIStateDirtyLocked()
}

// GetPluginStorePrefs returns the persisted plugin store sort and source preferences.
func GetPluginStorePrefs() (sortMode, source string) {
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	return uiState.data.StoreSort, uiState.data.StoreSource
}

// SetPluginStorePrefs persists the plugin store sort and source preferences.
func SetPluginStorePrefs(sortMode, source string) {
	sortMode = strings.TrimSpace(sortMode)
	source = strings.TrimSpace(source)
	uiStateMu.Lock()
	defer uiStateMu.Unlock()
	ensureUIStateLoadedLocked()
	if uiState.data.StoreSort == sortMode && uiState.data.StoreSource == source {
		return
	}
	uiState.data.StoreSort = sortMode
	uiState.data.StoreSource = source
	markUIStateDirtyLocked()
}

// FlushUIState cancels any pending debounce timer and synchronously writes pending
// UI state changes to AppDataDir/ui-state.json atomically.
func FlushUIState() error {
	uiStateWriteMu.Lock()
	defer uiStateWriteMu.Unlock()

	uiStateMu.Lock()
	if uiState.timer != nil {
		uiState.timer.Stop()
		uiState.timer = nil
	}
	if !uiState.loaded || !uiState.dirty {
		uiStateMu.Unlock()
		return nil
	}
	if uiState.readErr != nil {
		err := uiState.readErr
		uiStateMu.Unlock()
		LogWarnf("skipping ui-state write because initial read failed: %v", err)
		return err
	}
	pruneUIStateLocked()
	uiState.data.Version = uiStateVersion
	raw, err := json.MarshalIndent(&uiState.data, "", "  ")
	if err != nil {
		uiStateMu.Unlock()
		return err
	}
	raw = append(raw, '\n')
	snapPath := uiState.path
	snapSeq := uiState.dirtySeq
	uiStateMu.Unlock()

	writeErr := writeUIStateAtomic(snapPath, raw)

	uiStateMu.Lock()
	if writeErr == nil && uiState.path == snapPath && uiState.dirtySeq == snapSeq {
		uiState.dirty = false
	}
	uiStateMu.Unlock()
	return writeErr
}

func writeUIStateAtomic(path string, data []byte) error {
	parent := filepath.Dir(path)
	if parent == "" || parent == "." {
		return fmt.Errorf("invalid ui-state path %q", path)
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}

	var (
		tmpPath string
		tmpFile *os.File
	)
	pid := os.Getpid()
	for range 64 {
		seq := uiStateTempSeq.Add(1)
		candidate := filepath.Join(parent, fmt.Sprintf(".ui-state-%d-%d.tmp", pid, seq))
		f, openErr := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr == nil {
			tmpPath = candidate
			tmpFile = f
			break
		}
		if !errors.Is(openErr, os.ErrExist) {
			return openErr
		}
	}
	if tmpFile == nil {
		return errors.New("failed to create temporary ui-state file")
	}

	commitErr := func() error {
		if _, err := tmpFile.Write(data); err != nil {
			_ = tmpFile.Close()
			return err
		}
		if err := tmpFile.Sync(); err != nil {
			_ = tmpFile.Close()
			return err
		}
		if err := tmpFile.Close(); err != nil {
			return err
		}
		if err := os.Rename(tmpPath, path); err != nil {
			return err
		}
		if dir, err := os.Open(parent); err == nil {
			_ = dir.Sync()
			_ = dir.Close()
		}
		return nil
	}()
	if commitErr != nil {
		_ = os.Remove(tmpPath)
	}

	cleanUIStateTempsOnce.Do(func() {
		cleanStaleUIStateTemps(parent)
	})
	return commitErr
}

func cleanStaleUIStateTemps(parent string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	now := time.Now()
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".ui-state-") && strings.HasSuffix(name, ".tmp") {
			if info, err := entry.Info(); err == nil {
				if now.Sub(info.ModTime()) > 60*time.Second {
					_ = os.Remove(filepath.Join(parent, name))
				}
			}
		}
	}
}
