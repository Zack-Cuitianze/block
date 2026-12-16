package smoke

import (
	"block/internal/feedback"
	"block/internal/files"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"block/internal/app"
	"block/internal/markdown"
	"block/internal/modals"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/theme"
	blockui "block/internal/ui"
	"block/internal/updater"
	"github.com/egoist/mygo/ui"
)

const defaultSceneShotOutDir = "/Users/eachann/Work/block/tmp/shots"

// ShotSize describes an offscreen render viewport in logical pixels.
type ShotSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ProbeAnomaly records a blockui probe with non-positive dimensions or
// coordinates extending outside the rendered window viewport.
type ProbeAnomaly struct {
	ID     string  `json:"id"`
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	W      float32 `json:"w"`
	H      float32 `json:"h"`
	Reason string  `json:"reason"`
}

// SceneShotResult summarizes one rendered (scene, theme, size) snapshot.
type SceneShotResult struct {
	Scene      string         `json:"scene"`
	Theme      string         `json:"theme"`
	Size       string         `json:"size"`
	Width      int            `json:"width"`
	Height     int            `json:"height"`
	ImagePath  string         `json:"image_path"`
	ProbeCount int            `json:"probe_count"`
	Anomalies  []ProbeAnomaly `json:"anomalies,omitempty"`
	DurationMs int64          `json:"duration_ms"`
}

// SceneShotSummary is written to summary.json in the output directory.
type SceneShotSummary struct {
	GeneratedAt  string            `json:"generated_at"`
	OutputDir    string            `json:"output_dir"`
	TotalShots   int               `json:"total_shots"`
	AnomalyCount int               `json:"anomaly_count"`
	Shots        []SceneShotResult `json:"shots"`
}

// SceneShotConfig controls offscreen scene snapshot generation.
type SceneShotConfig struct {
	Scenes []string
	Themes []string
	Sizes  []ShotSize
	OutDir string
}

// ParseSceneShotEnv reads BLOCK_SHOT_SCENES, BLOCK_SHOT_THEMES, BLOCK_SHOT_SIZES,
// and BLOCK_SHOT_OUT. If BLOCK_SHOT_SCENES is empty, ok is false.
func ParseSceneShotEnv() (SceneShotConfig, bool, error) {
	rawScenes := strings.TrimSpace(os.Getenv("BLOCK_SHOT_SCENES"))
	if rawScenes == "" {
		return SceneShotConfig{}, false, nil
	}
	scenes := splitCSVLower(rawScenes)
	if len(scenes) == 0 {
		return SceneShotConfig{}, false, nil
	}

	rawThemes := strings.TrimSpace(os.Getenv("BLOCK_SHOT_THEMES"))
	if rawThemes == "" {
		rawThemes = "light,dark"
	}
	themes := splitCSVLower(rawThemes)
	for _, th := range themes {
		if th != "light" && th != "dark" {
			return SceneShotConfig{}, false, fmt.Errorf("unsupported BLOCK_SHOT_THEMES entry %q (want light or dark)", th)
		}
	}

	rawSizes := strings.TrimSpace(os.Getenv("BLOCK_SHOT_SIZES"))
	if rawSizes == "" {
		rawSizes = "1280x800,760x560"
	}
	var sizes []ShotSize
	for _, token := range splitCSVLower(rawSizes) {
		sz, err := parseShotSize(token)
		if err != nil {
			return SceneShotConfig{}, false, err
		}
		sizes = append(sizes, sz)
	}

	outDir := strings.TrimSpace(os.Getenv("BLOCK_SHOT_OUT"))
	if outDir == "" {
		outDir = defaultSceneShotOutDir
	}

	return SceneShotConfig{
		Scenes: scenes,
		Themes: themes,
		Sizes:  sizes,
		OutDir: outDir,
	}, true, nil
}

func splitCSVLower(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseShotSize(raw string) (ShotSize, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(raw)), "x")
	if len(parts) != 2 {
		return ShotSize{}, fmt.Errorf("invalid BLOCK_SHOT_SIZES entry %q (want WxH)", raw)
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return ShotSize{}, fmt.Errorf("invalid BLOCK_SHOT_SIZES dimensions %q", raw)
	}
	return ShotSize{Width: w, Height: h}, nil
}

// RunSceneShots renders every (scene, theme, size) combination offscreen with
// ui.Tester, exports PNGs and summary.json into cfg.OutDir, and checks all
// registered blockui probes for non-positive size or viewport overflow.
func RunSceneShots(baseTempDir string, cfg SceneShotConfig) (*SceneShotSummary, error) {
	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir out dir: %w", err)
	}
	if strings.TrimSpace(baseTempDir) == "" {
		tmp, err := os.MkdirTemp("", "block-scene-shot-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		baseTempDir = tmp
	}

	prevDark := theme.IsDark()
	prevLang := theme.Language()
	defer func() {
		theme.SetDark(prevDark)
		theme.SetLanguage(prevLang)
	}()
	theme.SetLanguage(model.LangZh)

	summary := &SceneShotSummary{
		GeneratedAt: time.Now().Format(time.RFC3339),
		OutputDir:   cfg.OutDir,
	}

	shotIndex := 0
	for _, scene := range cfg.Scenes {
		for _, th := range cfg.Themes {
			for _, sz := range cfg.Sizes {
				shotIndex++
				res, err := renderSingleSceneShot(baseTempDir, shotIndex, scene, th, sz, cfg.OutDir)
				if err != nil {
					return summary, err
				}
				summary.Shots = append(summary.Shots, res)
				summary.TotalShots++
				summary.AnomalyCount += len(res.Anomalies)
			}
		}
	}

	summaryPath := filepath.Join(cfg.OutDir, "summary.json")
	raw, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return summary, fmt.Errorf("marshal summary.json: %w", err)
	}
	if err := os.WriteFile(summaryPath, append(raw, '\n'), 0o644); err != nil {
		return summary, fmt.Errorf("write summary.json: %w", err)
	}
	return summary, nil
}

func renderSingleSceneShot(baseTempDir string, idx int, scene, th string, sz ShotSize, outDir string) (SceneShotResult, error) {
	t0 := time.Now()
	shotDir := filepath.Join(baseTempDir, fmt.Sprintf("shot-%02d-%s-%s-%dx%d", idx, scene, th, sz.Width, sz.Height))
	dataDir := filepath.Join(shotDir, "app-data")
	nbDir := filepath.Join(shotDir, "notebook")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return SceneShotResult{}, err
	}
	if scene == "store" {
		catalog, err := os.ReadFile(filepath.Join("..", "..", "store", "store-index.json"))
		if err != nil {
			return SceneShotResult{}, err
		}
		cacheDir := plugins.NewStoreManager(dataDir).CacheRoot
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			return SceneShotResult{}, err
		}
		if err := os.WriteFile(filepath.Join(cacheDir, "store-index.json"), catalog, 0o644); err != nil {
			return SceneShotResult{}, err
		}
	}
	if err := os.MkdirAll(filepath.Join(nbDir, "Projects"), 0o755); err != nil {
		return SceneShotResult{}, err
	}

	sampleNotePath := filepath.Join(nbDir, "Ocean Paper.md")
	sampleContent := strings.Join([]string{
		"# Ocean Paper 设计基线",
		"",
		"这是一段用于离屏渲染与布局自检的示例笔记，包含常规段落、待办与代码块。",
		"",
		"- [x] 完成离线场景快照器",
		"- [ ] 检查亮暗色与宽窄窗几何边界",
		"",
		"```go",
		"package main",
		"",
		"func main() {",
		`    println("Ocean Paper")`,
		"}",
		"```",
		"",
	}, "\n")
	if scene == "mindmap" || scene == "mindmap-tutorial" {
		sampleContent = strings.Join([]string{
			"# 项目计划",
			"",
			"```mindmap",
			"- 项目计划",
			"  - 规划",
			"  - 设计",
			"    - 视觉",
			"    - 原型",
			"  - 发布",
			"```",
			"",
		}, "\n")
	}
	if scene == "md-code-default" || scene == "md-code-menu" || scene == "md-code-rendered" {
		sampleContent = strings.Join([]string{
			"````markdown",
			"## 轻量 Block 视图",
			"支持 **粗体**、*斜体*、~~删除线~~、`行内代码` 与 [安全链接](https://example.com)。",
			"- 无序要点",
			"1. 有序步骤",
			"- [x] 已完成任务（只读）",
			"- [ ] 待办任务（只读）",
			"> 单层引用块",
			"---",
			"> [!TIP]",
			"> 轻量化单层渲染，不递归套娃。",
			"| 能力 | 状态 |",
			"| --- | --- |",
			"| 轻量渲染 | 已开启 |",
			"![架构示意](diagram.png)",
			"```markdown",
			"# 嵌套 Markdown 保持源码",
			"```",
			"```mermaid",
			"A --> B",
			"```",
			"````",
			"",
			"```markdown",
			"**第二个 Markdown 块**：全局切换后与上方代码块**同步**渲染。",
			"```",
			"",
		}, "\n")
	}
	if err := os.WriteFile(sampleNotePath, []byte(sampleContent), 0o644); err != nil {
		return SceneShotResult{}, err
	}
	if scene == "search-table" {
		rows := []string{"# 账号表", "", "| 名称 | Key | 密钥 | 用途 |", "| --- | --- | --- | --- |"}
		for i := 1; i <= 30; i++ {
			secret := "—"
			if i%3 == 0 {
				secret = fmt.Sprintf("密钥: %d7aa03418602dc9ec65296adeacc655abcdef", i)
			}
			if i == 18 || i == 25 {
				secret = fmt.Sprintf("Zephyr 密钥: %d7aa03418602dc9ec65296", i)
			}
			rows = append(rows, fmt.Sprintf("| svc-%d | sk-%d-13b9dc19438341cd-e6zona-a5abc268ffee0011 | %s | 第 %d 个服务的用途 |", i, i, secret, i))
		}
		content := []byte(strings.Join(rows, "\n") + "\n")
		// BLOCK_SHOT_NOTE 可换成一篇真实笔记（先自行脱敏）来复现搜索问题。
		if src := strings.TrimSpace(os.Getenv("BLOCK_SHOT_NOTE")); src != "" {
			raw, err := os.ReadFile(src)
			if err != nil {
				return SceneShotResult{}, err
			}
			content = raw
		}
		if err := os.WriteFile(filepath.Join(nbDir, "账号表.md"), content, 0o644); err != nil {
			return SceneShotResult{}, err
		}
	}
	if err := os.WriteFile(filepath.Join(nbDir, "Projects", "Roadmap.md"), []byte("# Roadmap\n\n- Q4 Release\n"), 0o644); err != nil {
		return SceneShotResult{}, err
	}

	if strings.HasPrefix(scene, "move-picker") {
		for _, dir := range []string{
			"skills/agents", "skills/arena/agents", "skills/design/artifact-type/reference",
			"skills/design/scripts/editor", "skills/github", "skills/learnings", "Archive/2025",
		} {
			if err := os.MkdirAll(filepath.Join(nbDir, filepath.FromSlash(dir)), 0o755); err != nil {
				return SceneShotResult{}, err
			}
		}
		if err := os.WriteFile(filepath.Join(nbDir, "skills", "design", "Canvas.md"), []byte("# Canvas\n"), 0o644); err != nil {
			return SceneShotResult{}, err
		}
	}

	blockui.ResetSmoke()
	defer blockui.ResetSmoke()
	defer theme.SetLanguage(model.LangZh)

	dark := th == "dark"

	if strings.HasPrefix(scene, "collab") || scene == "tool-drawer-pinned" {
		store := plugins.NewStoreManager(dataDir)
		if _, err := store.InstallEntryExplicit(context.Background(), plugins.CollaborationEntry()); err != nil {
			return SceneShotResult{}, fmt.Errorf("install collaboration for preview: %w", err)
		}
	}
	ws := app.NewWorkspace(dataDir)
	defer func() {
		ws.ShutdownCollab()
		if sup := ws.Plugins(); sup != nil {
			sup.ShutdownAll()
		}
	}()
	// The first-run guide only shows while the profile has no notebook.
	if !strings.HasPrefix(scene, "onboarding") {
		if err := ws.SetNotebook(nbDir); err != nil {
			return SceneShotResult{}, fmt.Errorf("SetNotebook: %w", err)
		}
		if err := ws.OpenNote(sampleNotePath, 0); err != nil {
			return SceneShotResult{}, fmt.Errorf("OpenNote: %w", err)
		}
	}

	tt := ui.NewTester(ws.Render, sz.Width, sz.Height)
	theme.SetDark(dark)
	tt.SetDark(dark)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	switch scene {
	case "workspace", "mindmap":
		// Already in active workspace with sample note open.
	case "onboarding", "onboarding-solid", "onboarding-folder":
		var clicks []string
		switch scene {
		case "onboarding-solid":
			clicks = []string{"onboarding-theme-solid", "onboarding-full-width"}
		case "onboarding-folder":
			clicks = []string{"onboarding-next", "onboarding-folder-new"}
		}
		for _, id := range clicks {
			if err := clickTarget(tt, id); err != nil {
				return SceneShotResult{}, err
			}
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
		}
	case "brand-menu":
		if err := clickTarget(tt, "app-brand-mark"); err != nil {
			return SceneShotResult{}, err
		}
		tt.Frame()
		tt.Advance(popupSettle)
	case "tool-drawer", "tool-drawer-pinned":
		actions := []string{"titlebar-tools"}
		if scene == "tool-drawer-pinned" {
			actions = append(actions, "tools-pin-collab", "tools-pin-feedback")
		}
		for _, id := range actions {
			if err := clickTarget(tt, id); err != nil {
				return SceneShotResult{}, err
			}
			tt.Frame()
			tt.Advance(popupSettle)
		}
	case "pdf":
		pdfPath := filepath.Join(nbDir, "Ocean Paper Guide.pdf")
		if src := strings.TrimSpace(os.Getenv("BLOCK_SHOT_PDF")); src != "" {
			raw, err := os.ReadFile(src)
			if err != nil {
				return SceneShotResult{}, fmt.Errorf("read BLOCK_SHOT_PDF: %w", err)
			}
			if err := os.WriteFile(pdfPath, raw, 0o644); err != nil {
				return SceneShotResult{}, err
			}
		} else {
			pdfMD := strings.Join([]string{
				"# Ocean Paper PDF 视觉规范",
				"",
				"这份多页样例用于验证 Block 原生 PDF 查看器的高清光栅化、亮暗色画布层次、纸张阴影以及底部 Liquid Glass 悬浮胶囊工具栏。",
				"",
				"## 1. 排版与纸张比例",
				"",
				"内容优先、克制紧凑、严格对齐、全局一致。亮色模式呈现温润纸面质感，暗色模式使用沉静石墨层次，避免刺眼的系统灰底与突兀 HUD。",
				"",
				"- 翻页组：上一页、紧凑等宽页码指示（1 / N）、下一页",
				"- 缩放组：缩小、缩放比例重置、放大、适应宽度 / 适应整页切换",
				"- 操作组：在访达中显示、用默认应用打开（移除本地无意义的下载图标）",
				"",
				"```go",
				"doc, err := pdf.Open(path)",
				"if err != nil {",
				"    return err",
				"}",
				"defer doc.Close()",
				"```",
				"",
				"## 2. 第二页滚动与缓存验证",
				"",
				strings.Repeat("Ocean Paper 保持清晰边缘与细腻阴影，在 Retina 屏幕上以 2x 分辨率异步光栅化每一页，确保中英文正文、代码与矢量图形锐利可读。\n\n", 14),
			}, "\n")
			doc := markdown.ParseMarkdown(pdfMD)
			prefs := model.ExportPreferences{
				Format: model.ExportPDF,
				Style:  model.ExportThemeMono,
			}
			if err := markdown.ExportToFile(doc, sampleNotePath, pdfPath, model.ExportPDF, prefs); err != nil {
				return SceneShotResult{}, fmt.Errorf("export sample pdf: %w", err)
			}
		}
		if err := ws.OpenNote(pdfPath, 0); err != nil {
			return SceneShotResult{}, fmt.Errorf("open sample pdf: %w", err)
		}
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	case "mindmap-tutorial":
		if sess := ws.ActiveSession(); sess != nil {
			sess.OpenFirstMindMapTutorial(true)
		}
	case "settings":
		ws.OpenSettings("appearance")
	case "settings-font":
		// Body font picker with the keyboard cursor on the row next to the checked one.
		ws.OpenSettings("appearance")
		if err := clickTarget(tt, "settings-body-font-trigger"); err != nil {
			return SceneShotResult{}, err
		}
		tt.Frame()
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyDown)
	case "settings-ai":
		ws.OpenSettings("ai")
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		tt.Frame()
		if pt, ok := blockui.TargetCenter("annotation-model-trigger"); ok {
			tt.ClickAt(pt.X, pt.Y)
		}
	case "settings-ai-models":
		ws.AI().SeedModelManagerPreview()
		ws.OpenSettings("ai")
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		tt.Frame()
		if pt, ok := blockui.TargetCenter("ai-provider-models-openai"); ok {
			tt.ClickAt(pt.X, pt.Y)
		}
		for i := 0; i < 6; i++ {
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
		}
	case "settings-folders", "settings-folders-en", "settings-folders-input", "settings-folders-typed":
		ignoredA := filepath.Join(nbDir, "TeamA", "Archive")
		ignoredB := filepath.Join(nbDir, "TeamB", "Archive")
		if err := os.MkdirAll(ignoredA, 0o755); err != nil {
			return SceneShotResult{}, err
		}
		if err := os.MkdirAll(ignoredB, 0o755); err != nil {
			return SceneShotResult{}, err
		}
		if ws.Modals().OnStateChanged != nil {
			ws.Modals().OnStateChanged(func(st *model.AppState) {
				hideAssets := true
				st.HideAssetsFolder = &hideAssets
				st.FolderRules = []model.FolderRule{
					{Pattern: "build", Hidden: true},
					{Pattern: "drafts", Hidden: false},
					{Pattern: "^tmp-", Regex: true, Hidden: true},
					{Pattern: "very-long-archive-folder-name-for-ellipsis-check", Hidden: true},
				}
				st.IgnoredSearchFolders = []string{ignoredA, ignoredB}
			})
		}
		// Saving state re-applies its theme and language, so set both afterwards.
		ws.OpenSettings("folders")
		if scene == "settings-folders-en" {
			theme.SetLanguage(model.LangEn)
		}
		theme.SetDark(dark)
		tt.SetDark(dark)
		if scene == "settings-folders-input" || scene == "settings-folders-typed" {
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			if err := clickTarget(tt, "settings-folder-rule-add"); err != nil {
				return SceneShotResult{}, err
			}
			if scene == "settings-folders-typed" {
				tt.Type("node_modules")
			}
		}
	case "store":
		ws.OpenSettings(modals.TabAppStore)
	case "store-create-guide":
		ws.OpenSettings(modals.TabAppStore)
		tt.Frame()
		tt.Advance(80 * time.Millisecond)
		tt.Frame()
		if err := clickTarget(tt, "app-store-create-plugin"); err != nil {
			return SceneShotResult{}, err
		}
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
	case "ai-plugin":
		ws.AI().SeedPluginPreview(false)
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
	case "ai-plugin-done":
		ws.AI().SeedPluginPreview(true)
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
	case "ai-slash-picker":
		ws.AI().SeedSlashPickerPreview(0)
		tt.Frame()
		tt.Advance(150 * time.Millisecond)
	case "ai-slash-picker-skill":
		ws.AI().SeedSlashPickerPreview(2)
		tt.Frame()
		tt.Advance(150 * time.Millisecond)
	case "export", "export-ai":
		if !ws.OpenExportStage() {
			return SceneShotResult{}, fmt.Errorf("OpenExportStage returned false for scene %q", scene)
		}
		if scene == "export-ai" {
			ws.Export().SetAIProvider(func() bool { return true }, func(context.Context, string, string) (string, error) {
				return "", errors.New("HTTP 402 insufficient_balance_error")
			})
			ws.Export().ToggleAIDeco()
			for i := 0; i < 6; i++ {
				tt.Frame()
				tt.Advance(50 * time.Millisecond)
			}
			if pt, ok := blockui.TargetCenter("export-options"); ok {
				tt.Scroll(pt.X, pt.Y, 0, 2000)
				tt.Frame()
				tt.Advance(300 * time.Millisecond)
				tt.Frame()
			}
		}
	case "search", "search-open", "search-table":
		ws.Modals().OpenSearch(false)
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		if scene == "search-table" {
			q := strings.TrimSpace(os.Getenv("BLOCK_SHOT_QUERY"))
			if q == "" {
				q = "Zephyr"
			}
			tt.Type(q)
		} else {
			tt.Type("Ocean")
		}
		for i := 0; i < 6; i++ {
			tt.Advance(150 * time.Millisecond)
			tt.Frame()
		}
		// BLOCK_SHOT_PRESS：搜索框开着时按一个快捷键（如 cmd-n），看它是否照常生效。
		if spec := os.Getenv("BLOCK_SHOT_PRESS"); spec != "" && scene == "search" {
			if mods, key, ok := blockui.ParseShortcut(spec); ok {
				tt.Key(mods, key)
				for i := 0; i < 4; i++ {
					tt.Advance(150 * time.Millisecond)
					tt.Frame()
				}
			}
		}
		// BLOCK_SHOT_MORE：预览出来后再接着打字、按 ↓，用来确认预览没抢走输入框的键盘。
		if more := os.Getenv("BLOCK_SHOT_MORE"); more != "" && scene == "search" {
			tt.Type(more)
			tt.Advance(150 * time.Millisecond)
			tt.Frame()
			tt.Key(0, ui.KeyDown)
			for i := 0; i < 4; i++ {
				tt.Advance(150 * time.Millisecond)
				tt.Frame()
			}
		}
		if scene == "search-open" || scene == "search-table" {
			tt.Key(0, ui.KeyEnter)
			for i := 0; i < 4; i++ {
				tt.Advance(150 * time.Millisecond)
				tt.Frame()
			}
			if scene == "search-table" {
				// 查找栏已带好关键词，再按回车应跳到下一处；BLOCK_SHOT_ENTERS 控制按几次。
				// 负数表示按 Shift+回车往回跳。
				enters, mods := 1, ui.Modifiers(0)
				if n, err := strconv.Atoi(os.Getenv("BLOCK_SHOT_ENTERS")); err == nil {
					enters = n
				}
				if enters < 0 {
					enters, mods = -enters, ui.Shift
				}
				for k := 0; k < enters; k++ {
					tt.Key(mods, ui.KeyEnter)
					for i := 0; i < 4; i++ {
						tt.Advance(150 * time.Millisecond)
						tt.Frame()
					}
				}
			}
		}
	case "feedback":
		now := time.Now().UTC()
		at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
		ws.Modals().PreviewFeedbackConversation(feedback.Conversation{ID: "shot", Messages: []feedback.Message{
			{ID: "m1", Role: feedback.RoleUser, Message: "插入表格后，撤销会把整段文字一起撤掉。", At: at(3 * time.Hour),
				Files: []feedback.MessageFile{{Index: 0, Name: "block.log", Kind: "log"}}},
			{ID: "m2", Role: feedback.RoleAuthor, Message: "收到。能截一下插入表格那一刻吗？", At: at(2 * time.Hour)},
			{ID: "m2r", Role: feedback.RoleAuthor, Recalled: true, At: at(2 * time.Hour)},
			{ID: "m3", Role: feedback.RoleUser, Message: "就是这里，按一次撤销整段都没了。", At: at(20 * time.Minute)},
			{ID: "m4", Role: feedback.RoleAuthor, Message: "复现了，下个版本修好。", At: at(5 * time.Minute)},
		}})
		ws.Modals().OpenFeedback()
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
		tt.Frame()
	case "feedback-log":
		files.LogActionf("click titlebar-feedback")
		files.LogWarnf("ui stall: frame=%dms", 640)
		files.LogWarnf("ui stall: frame=%dms", 812)
		ws.Modals().OpenFeedback()
		for i := 0; i < 20; i++ {
			time.Sleep(20 * time.Millisecond)
			tt.Frame()
		}
		if err := clickTarget(tt, "feedback-log-view"); err != nil {
			return SceneShotResult{}, err
		}
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	case "move-picker", "move-picker-search":
		// 右键一篇嵌套的笔记，打开「移动到…」面板；-search 再输入搜索词。
		for _, dir := range []string{"skills", filepath.Join("skills", "design")} {
			if err := clickTarget(tt, "tree-row:"+filepath.Join(nbDir, dir)); err != nil {
				return SceneShotResult{}, err
			}
			tt.Advance(popupSettle)
		}
		if err := rightClickTarget(tt, "tree-row:"+filepath.Join(nbDir, "skills", "design", "Canvas.md")); err != nil {
			return SceneShotResult{}, err
		}
		tt.Advance(popupSettle)
		if err := clickTarget(tt, "tree-move-row"); err != nil {
			return SceneShotResult{}, err
		}
		tt.Advance(popupSettle)
		if scene == "move-picker-search" {
			tt.Type("agents")
		}
		tt.Frame()
		tt.Advance(popupSettle)
	case "find":
		tt.Key(ui.Cmd, ui.KeyF)
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Type("Ocean")
	case "toast":
		ws.ShowToast(plugins.ToastRequest{
			Message:  "系统已关闭 Block 的通知权限，开启后可接收提醒。",
			Tone:     "warning",
			Action:   &plugins.ToastAction{ID: "open-system-settings", Label: "前往系统设置"},
			OnAction: func() {},
		})
		ws.ShowToast(plugins.ToastRequest{
			Message:  "已自动同步「Ocean Paper」到云端工作区",
			Tone:     "info",
			Duration: 4 * time.Second,
		})
		tt.Frame()
		tt.Advance(1100 * time.Millisecond)
		tt.Frame()
	case "toast-tones":
		ws.ShowToast(plugins.ToastRequest{
			Message:  "已导出 PDF 到桌面",
			Tone:     "success",
			Duration: 4 * time.Second,
		})
		ws.ShowToast(plugins.ToastRequest{
			Message:  "网络连接较慢，正在重试同步",
			Tone:     "warning",
			Duration: 6 * time.Second,
		})
		ws.ShowToast(plugins.ToastRequest{
			Message: "保存失败：无法写入目标文件夹",
			Body:    "请检查磁盘空间或目录权限后重试。",
			Tone:    "error",
		})
		tt.Frame()
		tt.Advance(1200 * time.Millisecond)
		tt.Frame()
	case "ai-models":
		ws.AI().SeedModelDeckPreview()
		for i := 0; i < 8; i++ {
			tt.Frame()
			tt.Advance(60 * time.Millisecond)
		}
	case "ai-models-agy":
		ws.AI().SeedAgyModelDeckPreview("gemini-4-neon", "xhigh")
		for i := 0; i < 8; i++ {
			tt.Frame()
			tt.Advance(60 * time.Millisecond)
		}
	case "ai-models-agy-claude":
		ws.AI().SeedAgyModelDeckPreview("claude-opus-5-5", "xhigh")
		for i := 0; i < 8; i++ {
			tt.Frame()
			tt.Advance(60 * time.Millisecond)
		}
	case "ai-models-agy-orch":
		ws.AI().SeedAgyModelDeckPreview("gemini-pro-orchestrator-neon", "high")
		for i := 0; i < 8; i++ {
			tt.Frame()
			tt.Advance(60 * time.Millisecond)
		}
	case "ai":
		ws.AI().SeedScenePreview(false)
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
	case "ai-stream":
		ws.AI().SeedScenePreview(true)
		for i := 0; i < 12; i++ {
			tt.Frame()
			tt.Advance(20 * time.Millisecond)
		}
	case "updater-titlebar-downloading", "updater-titlebar-preparing", "updater-titlebar-ready", "updater-titlebar-installing",
		"updater-titlebar-downloading-solid", "updater-titlebar-ready-solid":
		if strings.HasSuffix(scene, "-solid") {
			theme.SetActiveSkin("scene-shot", &theme.ThemeSkinSpec{ShellStyle: "solid"})
			defer theme.ClearActiveSkin("scene-shot")
		}
		status := strings.TrimSuffix(strings.TrimPrefix(scene, "updater-titlebar-"), "-solid")
		ws.Modals().SetUpdaterPreview(updaterShotSnapshot("updater-"+status, ""), false)
	case "updater-ready", "updater-downloading", "updater-installing", "updater-error", "updater-versions", "updater-ready-en", "updater-downloading-en", "updater-source-menu":
		if strings.HasSuffix(scene, "-en") {
			theme.SetLanguage(model.LangEn)
		}
		ws.Modals().OpenUpdaterPreview(updaterShotSnapshot(scene, filepath.Join(dataDir, "logs", "updater-install.log")))
		if scene == "updater-source-menu" {
			tt.Frame()
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
			pt, ok := blockui.TargetCenter("updater-source-btn")
			if !ok {
				return SceneShotResult{}, fmt.Errorf("missing updater-source-btn target for scene %q", scene)
			}
			tt.ClickAt(pt.X, pt.Y)
		}
	case "collab", "collab-start", "collab-settings", "collab-plan1", "collab-plan2", "collab-join", "collab-diag", "collab-security":
		ws.SeedCollabPreview(scene)
		tt.Frame()
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	case "md-code-default":
		if sess := ws.ActiveSession(); sess != nil && sess.RenderMarkdownCodeBlocks() {
			return SceneShotResult{}, fmt.Errorf("expected RenderMarkdownCodeBlocks=false in scene %q", scene)
		}
	case "md-code-menu", "md-code-rendered":
		sess := ws.ActiveSession()
		if sess == nil || sess.Doc() == nil {
			return SceneShotResult{}, fmt.Errorf("missing active session for scene %q", scene)
		}
		firstIdx := -1
		var mdBlockIDs []model.BlockID
		for i, b := range sess.Doc().Blocks {
			if b.Kind == model.BlockCode && strings.EqualFold(strings.TrimSpace(b.Language), "markdown") {
				if firstIdx < 0 {
					firstIdx = i
				}
				mdBlockIDs = append(mdBlockIDs, b.ID)
			}
		}
		if firstIdx < 0 || len(mdBlockIDs) < 2 {
			return SceneShotResult{}, fmt.Errorf("expected at least 2 markdown code blocks for scene %q, got %d", scene, len(mdBlockIDs))
		}
		sess.FocusBlock(firstIdx)
		tt.Frame()
		tt.Advance(popupSettle)
		tt.Frame()
		langBtnID := fmt.Sprintf("code-lang-%d", mdBlockIDs[0])
		if err := clickTarget(tt, langBtnID); err != nil {
			return SceneShotResult{}, err
		}
		tt.Frame()
		tt.Advance(popupSettle)
		tt.Frame()
		if _, ok := blockui.TargetBounds("code-lang-md-render-toggle"); !ok {
			return SceneShotResult{}, fmt.Errorf("missing code-lang-md-render-toggle probe in scene %q", scene)
		}
		if scene == "md-code-rendered" {
			if err := clickTarget(tt, "code-lang-md-render-toggle"); err != nil {
				return SceneShotResult{}, err
			}
			tt.Frame()
			tt.Advance(popupSettle)
			tt.Frame()
			if !sess.RenderMarkdownCodeBlocks() {
				return SceneShotResult{}, fmt.Errorf("clicking code-lang-md-render-toggle did not enable RenderMarkdownCodeBlocks")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			tt.Advance(popupSettle)
			tt.Frame()
			if _, stillOpen := blockui.TargetBounds("code-lang-md-render-toggle"); stillOpen {
				tt.ClickAt(380, 120)
				tt.Frame()
				tt.Advance(popupSettle)
				tt.Frame()
			}
			for _, id := range mdBlockIDs {
				pid := fmt.Sprintf("code-preview-%d", id)
				if _, ok := blockui.TargetBounds(pid); !ok {
					return SceneShotResult{}, fmt.Errorf("missing rendered preview probe %q in scene %q", pid, scene)
				}
			}
		}
	default:
		return SceneShotResult{}, fmt.Errorf("unknown scene %q (supported: workspace, settings, settings-font, settings-ai, settings-folders, settings-folders-en, settings-folders-input, settings-folders-typed, store, export, export-ai, find, toast, toast-tones, search, search-open, search-table, ai, ai-models, ai-stream, md-code-default, md-code-menu, md-code-rendered, updater-ready, updater-downloading, updater-installing, updater-error, updater-versions, updater-ready-en, updater-downloading-en, updater-source-menu, updater-titlebar-downloading, updater-titlebar-preparing, updater-titlebar-ready, updater-titlebar-installing, updater-titlebar-downloading-solid, updater-titlebar-ready-solid)", scene)
	}

	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	img := tt.Image()
	if img == nil {
		return SceneShotResult{}, fmt.Errorf("ui.Tester.Image() returned nil for %s/%s/%dx%d", scene, th, sz.Width, sz.Height)
	}

	sizeLabel := fmt.Sprintf("%dx%d", sz.Width, sz.Height)
	outName := fmt.Sprintf("%s_%s_%s.png", scene, th, sizeLabel)
	outPath := filepath.Join(outDir, outName)
	f, err := os.Create(outPath)
	if err != nil {
		return SceneShotResult{}, fmt.Errorf("create %s: %w", outPath, err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return SceneShotResult{}, fmt.Errorf("encode %s: %w", outPath, err)
	}
	if err := f.Close(); err != nil {
		return SceneShotResult{}, fmt.Errorf("close %s: %w", outPath, err)
	}

	targets := blockui.AllTargets()
	anomalies := inspectProbeBounds(targets, sz.Width, sz.Height)

	return SceneShotResult{
		Scene:      scene,
		Theme:      th,
		Size:       sizeLabel,
		Width:      sz.Width,
		Height:     sz.Height,
		ImagePath:  outPath,
		ProbeCount: len(targets),
		Anomalies:  anomalies,
		DurationMs: time.Since(t0).Milliseconds(),
	}, nil
}

func inspectProbeBounds(targets map[string]ui.Rect, viewW, viewH int) []ProbeAnomaly {
	const eps = float32(0.5)
	scrollRect, hasChatScroll := targets["ai-chat-scroll"]
	var anomalies []ProbeAnomaly
	for id, r := range targets {
		var reasons []string
		if r.W <= 0 || r.H <= 0 {
			reasons = append(reasons, "non-positive size")
		}
		if hasChatScroll && isAIChatScrollChild(id) {
			if r.X < scrollRect.X-eps || r.X+r.W > scrollRect.X+scrollRect.W+eps {
				reasons = append(reasons, "exceeds scroll horizontal bounds")
			}
		} else if r.X < -eps || r.Y < -eps || r.X+r.W > float32(viewW)+eps || r.Y+r.H > float32(viewH)+eps {
			reasons = append(reasons, "exceeds viewport bounds")
		}
		if len(reasons) > 0 {
			anomalies = append(anomalies, ProbeAnomaly{
				ID:     id,
				X:      r.X,
				Y:      r.Y,
				W:      r.W,
				H:      r.H,
				Reason: strings.Join(reasons, "; "),
			})
		}
	}
	return anomalies
}

func isAIChatScrollChild(id string) bool {
	switch id {
	case "ai-user-message", "ai-assistant-message", "ai-process-card", "ai-process-toggle", "ai-process-steps", "ai-process-live", "ai-process-trail":
		return true
	}
	return strings.HasPrefix(id, "ai-process-tool-")
}

func updaterShotSnapshot(scene, logPath string) updater.Snapshot {
	releases := []updater.ReleaseEntry{
		{
			Version:     "1.0.942",
			Tag:         "v1.0.942",
			PublishedAt: "2026-11-18T12:00:00Z",
			HTMLURL:     updater.PublicReleasesWebURL,
			Zh: updater.LocalizedNotes{
				Highlights:   "本次更新带来更轻盈的更新弹窗体验与更稳健的后台校验。",
				New:          []string{"图标：新增 GitHub 品牌图标"},
				Improvements: []string{"关于：简化关于对话框中的操作和仓库按钮", "标题栏：品牌菜单中移除了 GitHub 发布说明入口"},
				Fixes:        []string{"编辑器：修复只读映像下更新提示缺失的问题"},
			},
			En: updater.LocalizedNotes{
				Highlights:   "A lighter update sheet with steadier background verification.",
				New:          []string{"Icons: Added GitHub brand icon"},
				Improvements: []string{"About: Simplified action and repository buttons", "Titlebar: Removed GitHub release link from brand menu"},
				Fixes:        []string{"Editor: Fixed missing update prompt on read-only images"},
			},
		},
		{
			Version:     "1.0.941",
			Tag:         "v1.0.941",
			PublishedAt: "2026-11-16T09:30:00Z",
			HTMLURL:     updater.PublicReleasesWebURL,
			Zh: updater.LocalizedNotes{
				New:   []string{"商店：新增瀑布流卡片与一键安装"},
				Fixes: []string{"批注：修复窄窗口下批注栏宽度计算偏差"},
			},
			En: updater.LocalizedNotes{
				New:   []string{"Store: Added masonry cards and one-click install"},
				Fixes: []string{"Annotations: Fixed rail width in narrow windows"},
			},
		},
	}
	notes := updater.AggregateReleases(releases, "1.0.940", "")
	snap := updater.Snapshot{
		Status:         updater.StatusReady,
		CurrentVersion: "1.0.940",
		LatestVersion:  "1.0.942",
		PublishedAt:    "2026-11-18T12:00:00Z",
		ReleaseURL:     updater.PublicReleasesWebURL,
		SourceMode:     updater.SourceAuto,
		ActiveChannel:  "mirror",
		FetchLatencyMs: 38,
		ViewMode:       updater.ViewMerged,
		InPlace:        true,
		LogPath:        logPath,
		Notes:          notes,
	}
	switch scene {
	case "updater-downloading", "updater-downloading-en":
		snap.Status = updater.StatusDownloading
		snap.Percent = 42
		snap.SpeedMBps = 0.6
		snap.DownloadedBytes = 5_637_144
		snap.TotalBytes = 13_421_772
	case "updater-preparing":
		snap.Status = updater.StatusDownloading
		snap.Preparing = true
		snap.Percent = 100
		snap.DownloadedBytes = 13_421_772
		snap.TotalBytes = snap.DownloadedBytes
	case "updater-installing":
		snap.Status = updater.StatusInstalling
		snap.Percent = 100
	case "updater-error":
		snap.Status = updater.StatusError
		snap.SourceMode = updater.SourceMirror
		snap.FetchLatencyMs = 1240
		snap.ErrorMessage = "校验安装包失败：SHA-256 摘要不匹配，请重试或切换线路"
	case "updater-versions":
		snap.ViewMode = updater.ViewByVersion
	case "updater-ready-en":
		snap.SourceMode = updater.SourceMirror
	}
	return snap
}
