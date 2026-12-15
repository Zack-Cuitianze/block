package mindmap

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	minInlineHeightOverride float32 = 180
	maxInlineHeightOverride float32 = 1600
	viewStateCheckInterval          = 350 * time.Millisecond
)

// PersistedCameraState captures a mindmap sheet's saved zoom and pan state.
type PersistedCameraState struct {
	Scale float32
	PanX  float32
	PanY  float32
	Set   bool
}

// PersistedSheetState captures per-sheet folded nodes and inline/fullscreen cameras.
type PersistedSheetState struct {
	Folds     []string
	InlineCam *PersistedCameraState
	FullCam   *PersistedCameraState
}

// PersistedViewState captures per-mindmap-block view preferences stored outside Markdown.
type PersistedViewState struct {
	InlineHeight float32
	ActiveSheet  string
	ViewMode     string
	Sheets       map[string]PersistedSheetState
}

// ParseExportTheme normalizes a persisted export theme string.
func ParseExportTheme(raw string) ExportTheme {
	switch ExportTheme(strings.ToLower(strings.TrimSpace(raw))) {
	case ExportThemeLight:
		return ExportThemeLight
	case ExportThemeDark:
		return ExportThemeDark
	case ExportThemeAuto:
		return ExportThemeAuto
	default:
		return ""
	}
}

func sheetPersistKey(idx int, name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed != "" {
		return trimmed
	}
	return "#" + strconv.Itoa(idx)
}

// FirstSheetRootTitle extracts the cleaned central topic text of the first sheet
// in a mindmap code block so the host can build a stable block key across restarts.
func FirstSheetRootTitle(src string) string {
	sheets := splitSheets(src)
	if len(sheets) == 0 {
		return ""
	}
	for rawLine := range strings.SplitSeq(sheets[0].Source, "\n") {
		line, _ := splitDecoration(rawLine)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if _, rest, ok := parseHeadingLine(stripTopicPos(trimmed)); ok {
			_, restText := parseTaskPrefix(rest)
			text, _ := parseInlineLink(restText)
			return strings.TrimSpace(text)
		}
		if _, content, ok := parseListLine(line); ok {
			_, restText := parseTaskPrefix(content)
			text, _ := parseInlineLink(restText)
			return strings.TrimSpace(text)
		}
		_, restText := parseTaskPrefix(trimmed)
		text, _ := parseInlineLink(restText)
		return strings.TrimSpace(text)
	}
	return ""
}

func quantizeCoord(v float32) float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0
	}
	return float32(math.Round(float64(v)*100) / 100)
}

func quantizeScale(v float32) float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v <= 0 {
		return 0
	}
	return float32(math.Round(float64(v)*1000) / 1000)
}

func cameraToPersisted(cam Camera) *PersistedCameraState {
	scale := quantizeScale(cam.Scale)
	if scale <= 0 {
		return nil
	}
	return &PersistedCameraState{
		Scale: scale,
		PanX:  quantizeCoord(cam.X),
		PanY:  quantizeCoord(cam.Y),
		Set:   true,
	}
}

func persistedToCamera(c *PersistedCameraState) Camera {
	if c == nil || !c.Set {
		return Camera{}
	}
	scale := quantizeScale(c.Scale)
	if scale <= 0 {
		return Camera{}
	}
	return Camera{
		X:     quantizeCoord(c.PanX),
		Y:     quantizeCoord(c.PanY),
		Scale: scale,
	}
}

func persistedCamEqual(a, b *PersistedCameraState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func persistedViewStateEqual(a, b PersistedViewState) bool {
	if a.InlineHeight != b.InlineHeight || a.ActiveSheet != b.ActiveSheet || a.ViewMode != b.ViewMode || len(a.Sheets) != len(b.Sheets) {
		return false
	}
	for k, sa := range a.Sheets {
		sb, ok := b.Sheets[k]
		if !ok || !slices.Equal(sa.Folds, sb.Folds) || !persistedCamEqual(sa.InlineCam, sb.InlineCam) || !persistedCamEqual(sa.FullCam, sb.FullCam) {
			return false
		}
	}
	return true
}

func clonePersistedCam(c *PersistedCameraState) *PersistedCameraState {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

func clonePersistedViewState(v PersistedViewState) PersistedViewState {
	out := PersistedViewState{
		InlineHeight: v.InlineHeight,
		ActiveSheet:  v.ActiveSheet,
		ViewMode:     v.ViewMode,
	}
	if len(v.Sheets) > 0 {
		out.Sheets = make(map[string]PersistedSheetState, len(v.Sheets))
		for k, s := range v.Sheets {
			cp := PersistedSheetState{
				InlineCam: clonePersistedCam(s.InlineCam),
				FullCam:   clonePersistedCam(s.FullCam),
			}
			if len(s.Folds) > 0 {
				cp.Folds = append([]string(nil), s.Folds...)
			}
			out.Sheets[k] = cp
		}
	}
	return out
}

// ApplyPersistedViewState restores persisted per-block view state (inline height,
// active sheet, view mode, per-sheet folds and cameras) onto st without mutating Markdown.
func (st *BlockState) ApplyPersistedViewState(src string, cfg Config, saved PersistedViewState) {
	if st == nil {
		return
	}
	st.SyncSource(src, cfg)

	if saved.InlineHeight >= minInlineHeightOverride && saved.InlineHeight <= maxInlineHeightOverride {
		st.inlineHeightOverride = saved.InlineHeight
	} else {
		st.inlineHeightOverride = 0
	}

	switch ViewMode(strings.TrimSpace(saved.ViewMode)) {
	case ViewOutline:
		st.View = ViewOutline
	case ViewSource:
		st.View = ViewSource
	case ViewMap:
		st.View = ViewMap
	}

	if len(st.sheets) > 0 && len(saved.Sheets) > 0 {
		for i := range st.sheets {
			key := sheetPersistKey(i, st.sheets[i].Name)
			shSaved, ok := saved.Sheets[key]
			if !ok && st.sheets[i].Name != "" {
				// Fallback to positional key if sheet was renamed from unnamed.
				shSaved, ok = saved.Sheets["#"+strconv.Itoa(i)]
			}
			if !ok {
				continue
			}
			if len(shSaved.Folds) > 0 {
				folds := make(map[string]bool, len(shSaved.Folds))
				for _, p := range shSaved.Folds {
					if p != "" {
						folds[p] = true
					}
				}
				st.sheets[i].folds = folds
			}
			if cam := persistedToCamera(shSaved.InlineCam); cam.Scale > 0 {
				st.sheets[i].camera[0] = cam
			}
			if cam := persistedToCamera(shSaved.FullCam); cam.Scale > 0 {
				st.sheets[i].camera[1] = cam
			}
		}
	}

	targetIdx := 0
	if len(st.sheets) > 0 && strings.TrimSpace(saved.ActiveSheet) != "" {
		want := strings.TrimSpace(saved.ActiveSheet)
		found := -1
		for i := range st.sheets {
			if st.sheets[i].Name == want || sheetPersistKey(i, st.sheets[i].Name) == want {
				found = i
				break
			}
		}
		if found < 0 && strings.HasPrefix(want, "#") {
			if idx, err := strconv.Atoi(strings.TrimPrefix(want, "#")); err == nil && idx >= 0 && idx < len(st.sheets) {
				found = idx
			}
		}
		if found >= 0 {
			targetIdx = found
		}
	}

	if len(st.sheets) > 0 {
		st.activate(targetIdx)
		st.scrollActiveTab = false
	}
	st.lastSavedViewState = clonePersistedViewState(st.SnapshotPersistedViewState())
	st.hasSavedViewState = true
}

// SnapshotPersistedViewState captures the current persistable view state for st.
func (st *BlockState) SnapshotPersistedViewState() PersistedViewState {
	if st == nil {
		return PersistedViewState{}
	}
	var out PersistedViewState
	if st.inlineHeightOverride >= minInlineHeightOverride && st.inlineHeightOverride <= maxInlineHeightOverride {
		out.InlineHeight = float32(math.Round(float64(st.inlineHeightOverride)))
	}
	if st.View == ViewOutline || st.View == ViewSource {
		out.ViewMode = string(st.View)
	}

	if len(st.sheets) > 0 {
		active := st.active
		if active < 0 || active >= len(st.sheets) {
			active = 0
		}
		if active > 0 || strings.TrimSpace(st.sheets[active].Name) != "" {
			out.ActiveSheet = sheetPersistKey(active, st.sheets[active].Name)
		}

		sheetsOut := make(map[string]PersistedSheetState)
		for i, sh := range st.sheets {
			key := sheetPersistKey(i, sh.Name)
			foldsMap := sh.folds
			inlineCam := sh.camera[0]
			fullCam := sh.camera[1]
			if i == active {
				if st.Root != nil {
					foldsMap = captureFoldPaths(st.Root)
				}
				if !st.fsAnimActive {
					if st.Fullscreen {
						if st.CameraInit && !st.AutoFitPending && st.Camera.Scale > 0 {
							fullCam = st.Camera
						}
						if st.fsSavedInlineCamValid && st.fsSavedInlineCam.Scale > 0 {
							inlineCam = st.fsSavedInlineCam
						}
					} else if st.CameraInit && !st.AutoFitPending && st.Camera.Scale > 0 {
						inlineCam = st.Camera
					}
				}
			}

			var shOut PersistedSheetState
			if len(foldsMap) > 0 {
				folds := make([]string, 0, len(foldsMap))
				for k, v := range foldsMap {
					if v && k != "" {
						folds = append(folds, k)
					}
				}
				if len(folds) > 0 {
					slices.Sort(folds)
					shOut.Folds = folds
				}
			}
			shOut.InlineCam = cameraToPersisted(inlineCam)
			shOut.FullCam = cameraToPersisted(fullCam)
			if len(shOut.Folds) > 0 || shOut.InlineCam != nil || shOut.FullCam != nil {
				sheetsOut[key] = shOut
			}
		}
		if len(sheetsOut) > 0 {
			out.Sheets = sheetsOut
		}
	} else if st.Root != nil {
		// Single-sheet fallback before loadSheets has populated st.sheets.
		var shOut PersistedSheetState
		foldsMap := captureFoldPaths(st.Root)
		if len(foldsMap) > 0 {
			folds := make([]string, 0, len(foldsMap))
			for k := range maps.Keys(foldsMap) {
				if k != "" {
					folds = append(folds, k)
				}
			}
			if len(folds) > 0 {
				slices.Sort(folds)
				shOut.Folds = folds
			}
		}
		if !st.fsAnimActive && st.CameraInit && !st.AutoFitPending && st.Camera.Scale > 0 {
			if st.Fullscreen {
				shOut.FullCam = cameraToPersisted(st.Camera)
			} else {
				shOut.InlineCam = cameraToPersisted(st.Camera)
			}
		}
		if len(shOut.Folds) > 0 || shOut.InlineCam != nil || shOut.FullCam != nil {
			out.Sheets = map[string]PersistedSheetState{"#0": shOut}
		}
	}

	return out
}

func (st *BlockState) isViewStateSettled(now time.Time) bool {
	if st == nil || st.Panning || st.inlineHeightResizing || st.fsAnimActive || st.zoomGlide.active {
		return false
	}
	if !st.camGlide.start.IsZero() && now.Sub(st.camGlide.start) < camGlideDuration {
		return false
	}
	if !st.gestureUntil.IsZero() && now.Before(st.gestureUntil) {
		return false
	}
	return true
}

func (st *BlockState) notifyViewStateNow(cb Callbacks) {
	if st == nil || cb.OnViewStateChange == nil {
		return
	}
	snap := st.SnapshotPersistedViewState()
	if st.hasSavedViewState && persistedViewStateEqual(snap, st.lastSavedViewState) {
		return
	}
	st.lastSavedViewState = clonePersistedViewState(snap)
	st.hasSavedViewState = true
	cb.OnViewStateChange(snap)
}

func (st *BlockState) maybeNotifyViewState(now time.Time, cb Callbacks) {
	if st == nil || cb.OnViewStateChange == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	if !st.isViewStateSettled(now) {
		return
	}
	if !st.lastViewStateCheck.IsZero() && now.Sub(st.lastViewStateCheck) < viewStateCheckInterval {
		return
	}
	st.lastViewStateCheck = now
	st.notifyViewStateNow(cb)
}
