package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/mod/semver"

	"block/internal/files"
	"block/internal/plugins/wasmrt"
)

const (
	TargetApp            = "blockmd"
	PluginTopic          = "blockmd-plugin"
	URLScheme            = "blockmd"
	CurrentSchemaVersion = 1
)

type Permission string

const (
	PermStorage        Permission = "storage"
	PermNotesRead      Permission = "notes:read"
	PermNotesWrite     Permission = "notes:write"
	PermNetwork        Permission = "network"
	PermEventNoteSaved Permission = "events:note_saved"
	PermSystemFS       Permission = "system:fs"
	PermSystemExec     Permission = "system:exec"
	PermAIComplete     Permission = "ai:complete"
	PermEventsURI      Permission = "events:uri"
)

var validPermissions = map[Permission]bool{
	PermStorage:        true,
	PermNotesRead:      true,
	PermNotesWrite:     true,
	PermNetwork:        true,
	PermEventNoteSaved: true,
	PermSystemFS:       true,
	PermSystemExec:     true,
	PermAIComplete:     true,
	PermEventsURI:      true,
}

func PermissionLabel(p Permission, locale string) string {
	en := strings.HasPrefix(strings.ToLower(locale), "en")
	if text, ok := systemPermissions[p]; ok {
		if en {
			return text[1]
		}
		return text[0]
	}
	switch p {
	case PermStorage:
		if en {
			return "Plugin Storage"
		}
		return "独立存储"
	case PermNotesRead:
		if en {
			return "Read Notes"
		}
		return "读取笔记"
	case PermNotesWrite:
		if en {
			return "Write Notes"
		}
		return "写入笔记"
	case PermNetwork:
		if en {
			return "Network"
		}
		return "网络请求"
	case PermEventNoteSaved:
		if en {
			return "Save Hook"
		}
		return "保存触发"
	case PermSystemFS:
		if en {
			return "Scoped File Access"
		}
		return "受控文件读写"
	case PermSystemExec:
		if en {
			return "Allowlisted Executables"
		}
		return "受控命令行工具"
	case PermAIComplete:
		if en {
			return "AI Completion"
		}
		return "AI 生成"
	case PermEventsURI:
		if en {
			return "External URI Links"
		}
		return "外部链接唤起"
	default:
		if l, ok := contribPermissionLabel(p, en); ok {
			return l
		}
		return string(p)
	}
}

// PermissionDescription returns the built-in localized explanation of what
// granting p allows a plugin to do.
func PermissionDescription(p Permission, locale string) string {
	en := strings.HasPrefix(strings.ToLower(locale), "en")
	if text, ok := systemPermissions[p]; ok {
		if en {
			return text[3]
		}
		return text[2]
	}
	switch p {
	case PermStorage:
		if en {
			return "Read and write this plugin's isolated private settings and state under apps-data."
		}
		return "读写该插件专属的私有配置与状态文件（位于 apps-data 目录）。"
	case PermNotesRead:
		if en {
			return "List and read Markdown notes and folder structure in open notebooks."
		}
		return "列出并读取当前已打开笔记本中的 Markdown 笔记与目录结构。"
	case PermNotesWrite:
		if en {
			return "Create, modify, or update Markdown note files in open notebooks."
		}
		return "在当前已打开笔记本中创建、修改或更新笔记文件。"
	case PermNetwork:
		if en {
			return "Self-declared by the plugin (such as sync, image hosting, or remote APIs). Block does not sandbox outbound network access."
		}
		return "插件自述会发起外部网络请求（如同步、图床或调用远程 API）；Block 不在进程层拦截联网。"
	case PermEventNoteSaved:
		if en {
			return "Receive notifications whenever a note is saved so the plugin can run automatic workflows."
		}
		return "在用户保存笔记后接收事件通知，以便自动触发同步或后续处理。"
	case PermSystemFS:
		if en {
			return "Read and write files inside plugin data, Downloads, known notebooks, and paths explicitly granted via pickers or drag-and-drop."
		}
		return "在插件数据目录、下载目录、已知笔记本以及通过选择框或拖放明确授权的路径内读写文件。"
	case PermSystemExec:
		if en {
			return "Run specific allowlisted executables declared in the manifest without a shell inside granted directories."
		}
		return "以无 Shell 方式运行清单白名单声明的特定外部程序，并在授权目录内执行。"
	case PermAIComplete:
		if en {
			return "Call the configured AI model on demand to generate text or open the AI panel with a prompt."
		}
		return "按需调用已配置的 AI 模型生成文本，或携带提示词打开 AI 面板。"
	case PermEventsURI:
		if en {
			return "Allow external websites or apps to invoke this plugin with parameters via blockmd://plugin/<id>/<action> links."
		}
		return "允许外部网页或应用点击 blockmd://plugin/<id>/<action> 链接唤起该插件并传入参数。"
	default:
		if d, ok := contribPermissionDescription(p, en); ok {
			return d
		}
		return string(p)
	}
}

// PermissionImpactExamples lists concrete, plain-language examples of what a
// plugin holding p could do, shown before install so users can judge the risk.
func PermissionImpactExamples(p Permission, locale string) []string {
	en := strings.HasPrefix(strings.ToLower(locale), "en")
	pick := func(zh, enText []string) []string {
		if en {
			return enText
		}
		return zh
	}
	switch p {
	case PermNotesRead:
		return pick(
			[]string{"看到你所有笔记的全文，包括日记、密码备忘等私密内容", "配合「网络请求」时，可以把笔记内容发到外部服务器"},
			[]string{"See the full text of every note, including journals or saved passwords", "Combined with Network, it could send note content to an outside server"},
		)
	case PermNotesWrite:
		return pick(
			[]string{"新建、改写或清空笔记内容", "批量修改 YAML 属性（如标签），改动可能不好逐条撤销"},
			[]string{"Create, rewrite, or empty notes", "Bulk-edit YAML properties such as tags; changes may be hard to undo one by one"},
		)
	case PermNotesPath:
		return pick(
			[]string{"知道笔记在硬盘上的完整位置，路径里可能带有你的系统用户名"},
			[]string{"Learn where notes live on disk; paths may include your system username"},
		)
	case PermTableRead:
		return pick([]string{"读取当前工作表的单元格与公式，包括未选中的区域"}, []string{"Read cells and formulas, including unselected ranges in the active sheet"})
	case PermTableWrite:
		return pick([]string{"修改当前表格中的数据，插入或删除行列"}, []string{"Change data and insert or delete rows and columns in the active table"})
	case PermEditorRead:
		return pick(
			[]string{"读取你正在编辑的内容和选中的文字"},
			[]string{"Read what you are editing and the text you select"},
		)
	case PermEditorEdit:
		return pick(
			[]string{"在光标处插入或替换文字，调整导图选区和布局"},
			[]string{"Insert or replace text at the cursor and change mind map selections and layouts"},
		)
	case PermSystemSecrets:
		return pick(
			[]string{"在系统钥匙串里保存你填写的 Token、密码（只能碰自己存的那份）"},
			[]string{"Store tokens or passwords you enter in the system keychain (only its own entries)"},
		)
	case PermClipboardRead:
		return pick(
			[]string{"在你点击操作时读到刚复制的内容，可能包含密码或验证码"},
			[]string{"Read what you just copied when you click, which may include passwords or codes"},
		)
	case PermClipboardWrite:
		return pick(
			[]string{"覆盖你剪贴板里原有的内容"},
			[]string{"Overwrite what is currently on your clipboard"},
		)
	case PermSystemTrash:
		return pick(
			[]string{"经你确认后，把笔记本里的文件移到回收站"},
			[]string{"Move notebook files to the trash after you confirm"},
		)
	case PermSystemOpen:
		return pick(
			[]string{"在浏览器里打开网页链接", "在访达 / 文件管理器里定位文件"},
			[]string{"Open web links in your browser", "Reveal files in Finder or your file manager"},
		)
	case PermSystemDialogs:
		return pick(
			[]string{"弹出选择框，你选中的文件或文件夹会交给它处理"},
			[]string{"Show a picker; the file or folder you choose is handed to it"},
		)
	case PermSystemFS:
		return pick(
			[]string{"读写下载目录和笔记本里的文件，包括非笔记文件", "覆盖或新建文件，例如导出、同步时写入大量数据"},
			[]string{"Read and write files in Downloads and notebooks, not just notes", "Overwrite or create files, for example when exporting or syncing"},
		)
	case PermSystemExec:
		return pick(
			[]string{"运行它声明过的电脑程序（如 git、pandoc），这些程序能做什么就能做什么", "程序运行时可能修改或生成文件、联网"},
			[]string{"Run the programs it declares (such as git or pandoc), with whatever power those programs have", "Those programs may change files or go online while running"},
		)
	case PermAIComplete:
		return pick(
			[]string{"用你配置的 AI 模型生成文字，会消耗你的 API 额度", "把笔记片段作为提示词发给 AI 服务商"},
			[]string{"Generate text with your configured AI model, using your API quota", "Send note excerpts to the AI provider as part of a prompt"},
		)
	case PermNetwork:
		return pick(
			[]string{"连接任意网站或服务器，上传或下载数据", "配合「读取笔记」时，笔记内容可能被发到外部"},
			[]string{"Connect to any website or server to upload or download data", "Combined with Read Notes, note content could leave your computer"},
		)
	case PermEventsURI:
		return pick(
			[]string{"外部网页、邮件或其他应用中的 blockmd:// 链接可直接唤起该插件并传入参数", "若插件对外部链接参数缺少确认，可能被诱导执行写入笔记或联网操作"},
			[]string{"Clicking a blockmd:// link in an external website, email, or app can invoke this plugin and pass parameters to it", "If the plugin does not validate or confirm parameters, a crafted link could trigger note writes or network actions"},
		)
	case PermCommandsExecute:
		return pick(
			[]string{"切换侧栏、调整缩放或打开查找", "触发其他插件公开的操作，可能在已有权限范围内修改笔记"},
			[]string{"Toggle the sidebar, change zoom or open Find", "Trigger another plugin’s shared action, which can change notes within existing permissions"},
		)
	default:
		return nil
	}
}

// PermissionCategory groups sensitive permissions shown in install and update
// confirmation modals. Only permissions in these 5 categories require explicit
// user confirmation; all UI/storage/workspace-event capabilities are exempt.
type PermissionCategory string

const (
	PermCategoryNotes       PermissionCategory = "notes"
	PermCategoryCredentials PermissionCategory = "credentials"
	PermCategoryClipboard   PermissionCategory = "clipboard"
	PermCategorySystem      PermissionCategory = "system"
	PermCategoryNetwork     PermissionCategory = "network"
)

// PermissionCategoryOrder defines the stable display order of the 5 sensitive categories.
var PermissionCategoryOrder = []PermissionCategory{
	PermCategoryNotes,
	PermCategoryCredentials,
	PermCategoryClipboard,
	PermCategorySystem,
	PermCategoryNetwork,
}

// PermissionCategoryOf returns the sensitive category of p, or ("", false) when
// p does not require user consent (UI contributions, private storage, events,
// OS notifications, and dock badge).
func PermissionCategoryOf(p Permission) (PermissionCategory, bool) {
	switch p {
	case PermNotesRead, PermNotesWrite, PermNotesPath, PermEditorRead, PermEditorEdit, PermTableRead, PermTableWrite:
		return PermCategoryNotes, true
	case PermSystemSecrets:
		return PermCategoryCredentials, true
	case PermClipboardRead, PermClipboardWrite:
		return PermCategoryClipboard, true
	case PermSystemTrash, PermSystemOpen, PermSystemDialogs, PermSystemFS, PermSystemExec, PermAIComplete, PermEventsURI, PermCommandsExecute:
		return PermCategorySystem, true
	case PermNetwork:
		return PermCategoryNetwork, true
	default:
		return "", false
	}
}

// IsSensitivePermission reports whether p belongs to one of the 5 user-consent
// permission categories.
func IsSensitivePermission(p Permission) bool {
	_, ok := PermissionCategoryOf(p)
	return ok
}

// IsExemptPermission reports whether p is a valid permission that is now granted
// automatically without needing to be declared in manifest.permissions.
// Event hooks (events:note_saved, events:system, events:workspace) remain silent
// opt-in subscription flags (never prompting the user) and therefore return false.
func IsExemptPermission(p Permission) bool {
	if !validPermissions[p] || IsSensitivePermission(p) {
		return false
	}
	return p != PermEventNoteSaved && p != PermEventsSystem && p != PermEventsUI
}

// PermissionCategoryLabel returns the localized heading for a sensitive category.
func PermissionCategoryLabel(cat PermissionCategory, locale string) string {
	en := strings.HasPrefix(strings.ToLower(locale), "en")
	switch cat {
	case PermCategoryNotes:
		if en {
			return "Notes & Editor"
		}
		return "笔记与编辑"
	case PermCategoryCredentials:
		if en {
			return "System Credentials"
		}
		return "系统凭据"
	case PermCategoryClipboard:
		if en {
			return "Clipboard"
		}
		return "剪贴板"
	case PermCategorySystem:
		if en {
			return "System Files & Actions"
		}
		return "系统文件与外部操作"
	case PermCategoryNetwork:
		if en {
			return "Network Access (Self-Declared)"
		}
		return "网络访问（插件自述）"
	default:
		return string(cat)
	}
}

// SensitivePermissions filters perms to sensitive permissions in stable order (deduped).
func SensitivePermissions(perms []Permission) []Permission {
	if len(perms) == 0 {
		return nil
	}
	seen := make(map[Permission]bool, len(perms))
	out := make([]Permission, 0, len(perms))
	for _, p := range perms {
		if !IsSensitivePermission(p) || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// AddedSensitivePermissions returns sensitive permissions present in next that
// were not declared in current.
func AddedSensitivePermissions(current, next []Permission) []Permission {
	if len(next) == 0 {
		return nil
	}
	have := make(map[Permission]bool, len(current))
	for _, p := range current {
		if IsSensitivePermission(p) {
			have[p] = true
		}
	}
	seen := make(map[Permission]bool, len(next))
	var added []Permission
	for _, p := range next {
		if !IsSensitivePermission(p) || have[p] || seen[p] {
			continue
		}
		seen[p] = true
		added = append(added, p)
	}
	return added
}

// ClonePermissionReasons returns a shallow copy of reasons, or nil when empty.
func ClonePermissionReasons(reasons map[Permission]LocalizedText) map[Permission]LocalizedText {
	if len(reasons) == 0 {
		return nil
	}
	out := make(map[Permission]LocalizedText, len(reasons))
	for k, v := range reasons {
		out[k] = v
	}
	return out
}

type Surface string

const (
	SurfaceSettingsPage Surface = "settings_page"
	// SurfaceToast is passed to plugin.action when a user clicks an action
	// button on a notification banner created by host.ui.toast.
	SurfaceToast Surface = "toast"
)

var validSurfaces = map[Surface]bool{
	SurfaceSettingsPage: true,
}

type LocalizedText struct {
	Zh string `json:"zh"`
	En string `json:"en"`
}

func (t LocalizedText) Resolve(locale string) string {
	if strings.HasPrefix(strings.ToLower(locale), "en") && strings.TrimSpace(t.En) != "" {
		return strings.TrimSpace(t.En)
	}
	if strings.TrimSpace(t.Zh) != "" {
		return strings.TrimSpace(t.Zh)
	}
	return strings.TrimSpace(t.En)
}

func (t LocalizedText) IsEmpty() bool {
	return strings.TrimSpace(t.Zh) == "" && strings.TrimSpace(t.En) == ""
}

type EntrySpec struct {
	JS   string `json:"js,omitempty"`
	Wasm string `json:"wasm,omitempty"`
}

// IsEmpty reports whether no sandbox entry is configured.
func (e EntrySpec) IsEmpty() bool {
	return e.JS == "" && e.Wasm == ""
}

// DuoIconSpec describes an Ocean Paper Scheme A two-tone icon in 24x24 space.
type DuoIconSpec struct {
	ViewBox         string   `json:"view_box"`
	FillPaths       []string `json:"fill_paths,omitempty"`
	StrokePaths     []string `json:"stroke_paths"`
	AccentPaths     []string `json:"accent_paths,omitempty"`
	AccentFillPaths []string `json:"accent_fill_paths,omitempty"`
}

// DefaultPluginIconSpec returns a built-in Ocean Paper two-tone 24x24 icon
// automatically assigned to local dev plugins that omit manifest.icon.
func DefaultPluginIconSpec() DuoIconSpec {
	return DuoIconSpec{
		ViewBox: "0 0 24 24",
		FillPaths: []string{
			"M6 4.5H10A1.5 1.5 0 0 1 11.5 6V10A1.5 1.5 0 0 1 10 11.5H6A1.5 1.5 0 0 1 4.5 10V6A1.5 1.5 0 0 1 6 4.5Z",
			"M14 12.5H18A1.5 1.5 0 0 1 19.5 14V18A1.5 1.5 0 0 1 18 19.5H14A1.5 1.5 0 0 1 12.5 18V14A1.5 1.5 0 0 1 14 12.5Z",
		},
		StrokePaths: []string{
			"M6 4.5H10A1.5 1.5 0 0 1 11.5 6V10A1.5 1.5 0 0 1 10 11.5H6A1.5 1.5 0 0 1 4.5 10V6A1.5 1.5 0 0 1 6 4.5Z",
			"M14 4.5H18A1.5 1.5 0 0 1 19.5 6V10A1.5 1.5 0 0 1 18 11.5H14A1.5 1.5 0 0 1 12.5 10V6A1.5 1.5 0 0 1 14 4.5Z",
			"M6 12.5H10A1.5 1.5 0 0 1 11.5 14V18A1.5 1.5 0 0 1 10 19.5H6A1.5 1.5 0 0 1 4.5 18V14A1.5 1.5 0 0 1 6 12.5Z",
			"M14 12.5H18A1.5 1.5 0 0 1 19.5 14V18A1.5 1.5 0 0 1 18 19.5H14A1.5 1.5 0 0 1 12.5 18V14A1.5 1.5 0 0 1 14 12.5Z",
		},
		AccentPaths: []string{"M16 6.75V9.25M14.75 8H17.25"},
	}
}

// ValidateOptions controls strictness during manifest validation.
type ValidateOptions struct {
	LocalDev bool
}

var knownManifestTopKeys = map[string]bool{
	"app":                true,
	"schema_version":     true,
	"id":                 true,
	"category":           true,
	"name":               true,
	"version":            true,
	"beta":               true,
	"author":             true,
	"repo":               true,
	"summary":            true,
	"entry":              true,
	"permissions":        true,
	"permission_reasons": true,
	"network_domains":    true,
	"exec_allowlist":     true,
	"surfaces":           true,
	"icon":               true,
	"ai":                 true,
	"contributes":        true,
}

func isPluginCheckCLI() bool {
	if len(os.Args) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(os.Args[0]))
	return strings.Contains(base, "block-plugin-check") || strings.Contains(base, "block-store-crawler")
}

func isLocalDevSource(source string) bool {
	s := strings.TrimSpace(source)
	return strings.HasPrefix(s, devSourcePrefix) ||
		strings.HasPrefix(s, "archive:") ||
		strings.HasPrefix(s, "directory:")
}

func hasLocalTrackMarker(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	raw, err := readPluginFile(root, localTrackFile, 32)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(raw)) == "v1:local"
}

func isLocalDevPluginDir(pluginDir string) bool {
	if strings.TrimSpace(pluginDir) == "" || isPluginCheckCLI() {
		return false
	}
	clean := filepath.Clean(pluginDir)
	parent := filepath.Base(filepath.Dir(clean))
	if parent == "apps-dev" {
		return true
	}
	if filepath.Base(clean) == "candidate" && strings.HasPrefix(parent, "stage-dev-") {
		return true
	}
	return isDevInstalled(clean, filepath.Base(clean)) || hasLocalTrackMarker(clean)
}

// AppStoreIconSpec returns the three-tiles-plus-add icon for the App Store sidebar entry.
func AppStoreIconSpec() DuoIconSpec {
	return DuoIconSpec{
		ViewBox: "0 0 24 24",
		FillPaths: []string{
			"M6 4.25H9A1.75 1.75 0 0 1 10.75 6V9A1.75 1.75 0 0 1 9 10.75H6A1.75 1.75 0 0 1 4.25 9V6A1.75 1.75 0 0 1 6 4.25Z",
			"M15 4.25H18A1.75 1.75 0 0 1 19.75 6V9A1.75 1.75 0 0 1 18 10.75H15A1.75 1.75 0 0 1 13.25 9V6A1.75 1.75 0 0 1 15 4.25Z",
			"M6 13.25H9A1.75 1.75 0 0 1 10.75 15V18A1.75 1.75 0 0 1 9 19.75H6A1.75 1.75 0 0 1 4.25 18V15A1.75 1.75 0 0 1 6 13.25Z",
		},
		StrokePaths: []string{
			"M6 4.25H9A1.75 1.75 0 0 1 10.75 6V9A1.75 1.75 0 0 1 9 10.75H6A1.75 1.75 0 0 1 4.25 9V6A1.75 1.75 0 0 1 6 4.25Z",
			"M15 4.25H18A1.75 1.75 0 0 1 19.75 6V9A1.75 1.75 0 0 1 18 10.75H15A1.75 1.75 0 0 1 13.25 9V6A1.75 1.75 0 0 1 15 4.25Z",
			"M6 13.25H9A1.75 1.75 0 0 1 10.75 15V18A1.75 1.75 0 0 1 9 19.75H6A1.75 1.75 0 0 1 4.25 18V15A1.75 1.75 0 0 1 6 13.25Z",
		},
		AccentPaths: []string{"M16.5 13.5V19.5M13.5 16.5H19.5"},
	}
}

type Manifest struct {
	App               string                       `json:"app"`
	SchemaVersion     int                          `json:"schema_version"`
	ID                string                       `json:"id"`
	Category          Category                     `json:"category,omitempty"`
	Name              LocalizedText                `json:"name"`
	Version           string                       `json:"version"`
	Beta              bool                         `json:"beta,omitempty"`
	Author            string                       `json:"author"`
	Repo              string                       `json:"repo,omitempty"`
	Summary           LocalizedText                `json:"summary"`
	Entry             EntrySpec                    `json:"entry,omitempty"`
	Permissions       []Permission                 `json:"permissions,omitempty"`
	PermissionReasons map[Permission]LocalizedText `json:"permission_reasons,omitempty"`
	NetworkDomains    []string                     `json:"network_domains,omitempty"`
	ExecAllowlist     []string                     `json:"exec_allowlist,omitempty"`
	Surfaces          []Surface                    `json:"surfaces,omitempty"`
	Icon              DuoIconSpec                  `json:"icon"`
	AI                *PluginAI                    `json:"ai,omitempty"`
	Contributes       *Contributes                 `json:"contributes,omitempty"`
}

// EffectiveCategory returns the canonical App Store category for m.
func (m *Manifest) EffectiveCategory() Category {
	if m == nil {
		return CategoryTools
	}
	hasLangs := m.Contributes != nil && len(m.Contributes.Languages) > 0
	return ResolveCategory(m.Category, hasLangs)
}

// CategoryNotice explains how m's category could be declared better, or
// returns "" when the manifest declares a current category explicitly.
func (m *Manifest) CategoryNotice() string {
	if m == nil {
		return ""
	}
	if m.Category == "" {
		return fmt.Sprintf("manifest.category is not declared; the plugin defaults to %q", m.EffectiveCategory())
	}
	if RetiredCategory(m.Category) {
		return fmt.Sprintf("manifest.category %q is retired; use %q", m.Category, m.EffectiveCategory())
	}
	return ""
}

// IsDeclarativeOnly reports whether a plugin needs no persistent RPC backend.
func (m *Manifest) IsDeclarativeOnly() bool {
	if m == nil {
		return false
	}
	if !m.Entry.IsEmpty() || len(m.Surfaces) > 0 || m.Contributes == nil {
		return false
	}
	c := *m.Contributes
	if len(c.BlockDecorators) > 0 && len(m.Permissions) == 0 {
		// Standalone renderers use short-lived, isolated JS instances. They
		// need neither a persistent RPC backend nor host API permissions.
		for _, b := range c.BlockDecorators {
			if b.BlockKind != "code" {
				return false
			}
		}
		c.BlockDecorators = nil
		return !c.hasRuntimeContributions()
	}
	if c.hasRuntimeContributions() {
		return false
	}
	if len(m.Contributes.FileViewers) > 0 {
		for _, p := range m.Permissions {
			if p != PermNotesWrite && p != PermSystemFS {
				return false
			}
		}
		return true
	}
	return len(m.Permissions) == 0 && (len(c.BlockTypes) > 0 ||
		m.Category == CategoryLanguage && len(c.Languages) > 0)
}

var (
	pluginIDRe             = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	semverRe               = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
	repoSlugRe             = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	execAllowlistNameRe    = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	versionedInterpreterRe = regexp.MustCompile(`^(pythonw?|pyw?)[0-9]+(\.[0-9]+)*$`)
)

var forbiddenExecPrograms = map[string]bool{
	"sh":         true,
	"bash":       true,
	"zsh":        true,
	"dash":       true,
	"fish":       true,
	"cmd":        true,
	"cmd.exe":    true,
	"powershell": true,
	"pwsh":       true,
	"python":     true,
	"pythonw":    true,
	"py":         true,
	"pyw":        true,
	"node":       true,
	"perl":       true,
	"ruby":       true,
	"osascript":  true,
}

func validateExecAllowlistProgram(prog string) error {
	if prog == "" || prog != strings.TrimSpace(prog) {
		return errors.New("manifest.exec_allowlist entries must not be empty or have surrounding whitespace")
	}
	if prog == "." || prog == ".." || !execAllowlistNameRe.MatchString(prog) {
		return fmt.Errorf("manifest.exec_allowlist entry %q must be a bare executable basename matching ^[a-zA-Z0-9._-]+$", prog)
	}
	lower := strings.ToLower(prog)
	base := lower
	for _, ext := range []string{".exe", ".cmd", ".bat", ".com"} {
		if trimmed, ok := strings.CutSuffix(base, ext); ok {
			base = trimmed
			break
		}
	}
	if forbiddenExecPrograms[lower] || forbiddenExecPrograms[base] || versionedInterpreterRe.MatchString(base) {
		return fmt.Errorf("manifest.exec_allowlist forbids shell or script interpreter %q", prog)
	}
	return nil
}

func validateNetworkDomain(domain string) error {
	if domain == "" || domain != strings.TrimSpace(domain) {
		return errors.New("manifest.network_domains entries must not be empty or have surrounding whitespace")
	}
	if strings.ContainsAny(domain, " \t\r\n\x00/?#@\\") || strings.Contains(domain, "://") {
		return fmt.Errorf("manifest.network_domains entry %q must be a host or *.domain pattern without scheme or path", domain)
	}
	if strings.Contains(domain, "*") {
		if !strings.HasPrefix(domain, "*.") || strings.Count(domain, "*") != 1 || len(domain) <= 2 || strings.HasSuffix(domain, ".") {
			return fmt.Errorf("manifest.network_domains wildcard %q must have form *.example.com", domain)
		}
	}
	return nil
}

var errRetiredPluginEntry = errors.New("该插件使用已停用的旧版运行方式，请更新到新版。 This plugin uses a retired runtime. Please update it to a newer version.")

func LoadManifest(pluginDir string) (*Manifest, error) {
	return loadManifestWithOptions(pluginDir, isLocalDevPluginDir(pluginDir))
}

func loadManifestWithOptions(pluginDir string, localDev bool) (*Manifest, error) {
	raw, err := readManifest(pluginDir)
	if err != nil {
		return nil, err
	}
	var m *Manifest
	if localDev && !isPluginCheckCLI() {
		var warnings []string
		m, warnings, err = ParseManifestLenient(raw)
		if err != nil {
			return nil, err
		}
		if len(warnings) > 0 {
			files.LogWarnf("dev manifest %s normalized (%d warnings): %s", pluginDir, len(warnings), strings.Join(warnings, "; "))
		}
	} else {
		m, err = DecodeManifestStrict(raw)
		if err != nil {
			return nil, err
		}
	}
	if m.Contributes != nil {
		for _, d := range m.Contributes.BlockDecorators {
			if d.BlockKind == "code" {
				if err := wasmrt.ValidateEntryFile(pluginDir, d.Renderer, 2<<20, ".js", ".mjs"); err != nil {
					return nil, fmt.Errorf("block_decorators %q: %w", d.ID, err)
				}
			}
		}
	}
	return m, nil
}

// LoadManifestLenient reads manifest.json using the local-dev lenient track,
// returning non-fatal normalization warnings alongside the validated Manifest.
func LoadManifestLenient(pluginDir string) (*Manifest, []string, error) {
	raw, err := readManifest(pluginDir)
	if err != nil {
		return nil, nil, err
	}
	return ParseManifestLenient(raw)
}

// loadInstalledManifest reads metadata for an existing installation, including
// packages whose retired entry can be replaced by a sandboxed update.
func loadInstalledManifest(pluginDir string) (*Manifest, bool, error) {
	return loadInstalledManifestWithOptions(pluginDir, isLocalDevPluginDir(pluginDir))
}

func loadInstalledManifestWithOptions(pluginDir string, localDev bool) (*Manifest, bool, error) {
	raw, err := readManifest(pluginDir)
	if err != nil {
		return nil, false, err
	}
	if (localDev || isLocalDevPluginDir(pluginDir)) && !isPluginCheckCLI() {
		m, _, lerr := parseManifestLenientCore(raw)
		retired := errors.Is(lerr, errRetiredPluginEntry) && m != nil && m.Entry.IsEmpty()
		if lerr != nil && !retired {
			return nil, false, lerr
		}
		if _, verr := m.validateWithOptions(retired, ValidateOptions{LocalDev: true}); verr != nil {
			return nil, false, verr
		}
		return m, retired, nil
	}
	m, err := decodeManifest(raw)
	retired := errors.Is(err, errRetiredPluginEntry) && m.Entry.IsEmpty()
	if err != nil && !retired {
		return nil, false, err
	}
	if _, err := m.validateWithOptions(retired, ValidateOptions{}); err != nil {
		return nil, false, err
	}
	return m, retired, nil
}

func readManifest(pluginDir string) ([]byte, error) {
	root, err := os.OpenRoot(pluginDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := readPluginFile(root, "manifest.json", 256*1024)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read manifest.json: %w（请确认插件根目录存在 manifest.json）", err)
		}
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}
	return raw, nil
}

func DecodeManifestStrict(raw []byte) (*Manifest, error) {
	m, err := decodeManifest(raw)
	if err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// ParseManifestLenient decodes and validates manifest.json with local-dev
// relaxations (auto bilingual text, default icon, Windows path normalization,
// unknown fields and emoji downgraded to warnings). Public store checks and
// block-plugin-check continue to use DecodeManifestStrict.
func ParseManifestLenient(raw []byte) (*Manifest, []string, error) {
	m, warnings, err := parseManifestLenientCore(raw)
	if err != nil {
		return nil, warnings, err
	}
	valWarnings, err := m.validateWithOptions(false, ValidateOptions{LocalDev: true})
	warnings = append(warnings, valWarnings...)
	if err != nil {
		return nil, warnings, err
	}
	return m, warnings, nil
}

func parseManifestLenientCore(raw []byte) (*Manifest, []string, error) {
	var warnings []string
	if dupErr := checkNoDuplicateJSONKeys(raw); dupErr != nil {
		warnings = append(warnings, "manifest.json: "+dupErr.Error())
	}
	normalized, normWarnings, err := normalizeLenientManifestJSON(raw)
	if err != nil {
		return nil, warnings, err
	}
	warnings = append(warnings, normWarnings...)
	var decoded struct {
		Manifest
		Entry struct {
			EntrySpec
			RetiredCommand json.RawMessage `json:"command"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(normalized, &decoded); err != nil {
		return nil, warnings, formatManifestDecodeError(err)
	}
	decoded.Manifest.Entry = decoded.Entry.EntrySpec
	if decoded.Entry.RetiredCommand != nil {
		return &decoded.Manifest, warnings, errRetiredPluginEntry
	}
	return &decoded.Manifest, warnings, nil
}

func normalizeLenientManifestJSON(raw []byte) ([]byte, []string, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, nil, formatManifestDecodeError(err)
	}
	if root == nil {
		return nil, nil, errors.New("decode manifest.json: root must be a JSON object（manifest.json 顶层必须是 JSON 对象 {...}）")
	}
	var warnings []string
	var unknownKeys []string
	for k := range root {
		if !knownManifestTopKeys[k] {
			unknownKeys = append(unknownKeys, k)
		}
	}
	if len(unknownKeys) > 0 {
		sort.Strings(unknownKeys)
		warnings = append(warnings, fmt.Sprintf("ignored unknown manifest field(s): %s", strings.Join(unknownKeys, ", ")))
	}

	if v, ok := root["app"].(string); !ok || strings.TrimSpace(v) == "" {
		root["app"] = TargetApp
		warnings = append(warnings, fmt.Sprintf("manifest.app missing; defaulted to %q", TargetApp))
	}
	if v, ok := root["schema_version"]; !ok || v == nil {
		root["schema_version"] = CurrentSchemaVersion
		warnings = append(warnings, fmt.Sprintf("manifest.schema_version missing; defaulted to %d", CurrentSchemaVersion))
	} else if f, ok := v.(float64); ok && f == 0 {
		root["schema_version"] = CurrentSchemaVersion
		warnings = append(warnings, fmt.Sprintf("manifest.schema_version was 0; defaulted to %d", CurrentSchemaVersion))
	}
	if v, ok := root["version"].(string); !ok || strings.TrimSpace(v) == "" {
		root["version"] = "0.1.0"
		warnings = append(warnings, "manifest.version missing; defaulted to \"0.1.0\"")
	}
	if v, ok := root["author"].(string); !ok || strings.TrimSpace(v) == "" {
		root["author"] = "local"
		warnings = append(warnings, "manifest.author missing; defaulted to \"local\"")
	}

	normalizeLocalizedField(root, "name", "manifest.name", &warnings)
	normalizeLocalizedField(root, "summary", "manifest.summary", &warnings)
	if pr, ok := root["permission_reasons"].(map[string]any); ok {
		for k := range pr {
			normalizeLocalizedField(pr, k, "manifest.permission_reasons."+k, &warnings)
		}
	}

	if entryStr, ok := root["entry"].(string); ok {
		clean := normalizeLenientRelPath(entryStr, "manifest.entry", &warnings)
		lower := strings.ToLower(clean)
		if strings.HasSuffix(lower, ".wasm") {
			root["entry"] = map[string]any{"wasm": clean}
		} else if clean != "" {
			root["entry"] = map[string]any{"js": clean}
		}
		warnings = append(warnings, "manifest.entry string converted to {\"js\": ...} object")
	} else if entryObj, ok := root["entry"].(map[string]any); ok {
		normalizePathField(entryObj, "js", "manifest.entry.js", &warnings)
		normalizePathField(entryObj, "wasm", "manifest.entry.wasm", &warnings)
	}

	if needsDefaultIconMap(root["icon"]) {
		root["icon"] = defaultIconMap()
		warnings = append(warnings, "manifest.icon missing or incomplete; assigned default two-tone icon")
	}

	if contrib, ok := root["contributes"].(map[string]any); ok {
		normalizeLenientContributes(contrib, &warnings)
	}

	out, err := json.Marshal(root)
	if err != nil {
		return nil, warnings, err
	}
	return out, warnings, nil
}

func defaultIconMap() map[string]any {
	ic := DefaultPluginIconSpec()
	return map[string]any{
		"view_box":     ic.ViewBox,
		"fill_paths":   ic.FillPaths,
		"stroke_paths": ic.StrokePaths,
		"accent_paths": ic.AccentPaths,
	}
}

func needsDefaultIconMap(raw any) bool {
	if raw == nil {
		return true
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return true
	}
	strokes, ok := m["stroke_paths"].([]any)
	return !ok || len(strokes) == 0
}

func normalizeLocalizedField(obj map[string]any, key, field string, warnings *[]string) {
	raw, exists := obj[key]
	if !exists || raw == nil {
		return
	}
	normalize := strings.TrimSpace
	if key == "template" {
		// Preserve whitespace in the actual content inserted into a note.
		normalize = func(s string) string { return s }
	}
	switch v := raw.(type) {
	case string:
		s := normalize(v)
		obj[key] = map[string]any{"zh": s, "en": s}
		*warnings = append(*warnings, fmt.Sprintf("%s string auto-expanded to bilingual {zh, en}", field))
	case map[string]any:
		zh, _ := v["zh"].(string)
		en, _ := v["en"].(string)
		zh = normalize(zh)
		en = normalize(en)
		if zh != "" && en == "" {
			v["en"] = zh
			*warnings = append(*warnings, fmt.Sprintf("%s.en missing; mirrored from zh", field))
		} else if en != "" && zh == "" {
			v["zh"] = en
			*warnings = append(*warnings, fmt.Sprintf("%s.zh missing; mirrored from en", field))
		}
	}
}

func normalizeLenientRelPath(raw, field string, warnings *[]string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return trimmed
	}
	fixed := strings.ReplaceAll(trimmed, "\\", "/")
	for strings.HasPrefix(fixed, "./") {
		fixed = strings.TrimPrefix(fixed, "./")
	}
	if fixed != raw {
		*warnings = append(*warnings, fmt.Sprintf("%s normalized %q -> %q", field, raw, fixed))
	}
	return fixed
}

func normalizePathField(obj map[string]any, key, field string, warnings *[]string) {
	s, ok := obj[key].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return
	}
	obj[key] = normalizeLenientRelPath(s, field, warnings)
}

func normalizeLenientContributes(contrib map[string]any, warnings *[]string) {
	for _, listKey := range []string{
		"titlebar_buttons", "settings_sections", "commands", "page_menu",
		"editor_menu", "slash_menu", "sidebar_menu", "tab_menu", "panels", "sidebar_sections",
		"file_badges", "file_icons", "backdrops", "block_decorators", "block_types",
		"status_items", "menubar_items", "dialogs", "languages", "themes",
		"stages", "file_viewers", "uri_handlers",
	} {
		arr, ok := contrib[listKey].([]any)
		if !ok {
			continue
		}
		for i, elem := range arr {
			item, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			prefix := fmt.Sprintf("contributes.%s[%d]", listKey, i)
			normalizeLocalizedField(item, "title", prefix+".title", warnings)
			normalizeLocalizedField(item, "description", prefix+".description", warnings)
			normalizeLocalizedField(item, "name", prefix+".name", warnings)
			normalizeLocalizedField(item, "tooltip", prefix+".tooltip", warnings)
			normalizeLocalizedField(item, "text", prefix+".text", warnings)
			normalizeLocalizedField(item, "empty_placeholder", prefix+".empty_placeholder", warnings)
			if listKey == "block_types" {
				normalizeLocalizedField(item, "template", prefix+".template", warnings)
			}

			switch listKey {
			case "titlebar_buttons", "panels", "sidebar_sections", "file_badges", "backdrops", "menubar_items":
				if needsDefaultIconMap(item["icon"]) {
					item["icon"] = defaultIconMap()
					*warnings = append(*warnings, prefix+".icon missing; assigned default two-tone icon")
				}
			}
			if listKey == "titlebar_buttons" || listKey == "menubar_items" {
				if menu, ok := item["menu"].([]any); ok {
					for mi, me := range menu {
						if mObj, ok := me.(map[string]any); ok {
							normalizeLocalizedField(mObj, "title", fmt.Sprintf("%s.menu[%d].title", prefix, mi), warnings)
						}
					}
				}
			}
			switch listKey {
			case "stages", "file_viewers":
				normalizePathField(item, "entry", prefix+".entry", warnings)
			case "themes":
				normalizePathField(item, "file", prefix+".file", warnings)
			case "file_icons":
				normalizePathField(item, "pack", prefix+".pack", warnings)
			case "languages":
				normalizePathField(item, "grammar", prefix+".grammar", warnings)
			}
		}
	}
}

func formatManifestDecodeError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "unknown field") {
		return fmt.Errorf("decode manifest.json: %w（包含未识别字段，请检查拼写或删除多余字段）", err)
	}
	if strings.Contains(msg, "cannot unmarshal string into Go struct field") && strings.Contains(msg, "LocalizedText") {
		return fmt.Errorf("decode manifest.json: %w（双语字段需写为 {\"zh\": \"...\", \"en\": \"...\"}）", err)
	}
	return fmt.Errorf("decode manifest.json: %w（请检查 JSON 语法，如逗号、引号与括号配对）", err)
}

func decodeManifest(raw []byte) (*Manifest, error) {
	if err := checkNoDuplicateJSONKeys(raw); err != nil {
		return nil, fmt.Errorf("decode manifest.json: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var decoded struct {
		Manifest
		Entry struct {
			EntrySpec
			RetiredCommand json.RawMessage `json:"command"`
		} `json:"entry"`
	}
	if err := dec.Decode(&decoded); err != nil {
		return nil, formatManifestDecodeError(err)
	}
	decoded.Manifest.Entry = decoded.Entry.EntrySpec
	if decoded.Entry.RetiredCommand != nil {
		return &decoded.Manifest, errRetiredPluginEntry
	}
	return &decoded.Manifest, nil
}

func checkNoDuplicateJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := scanJSONValueNoDupKeys(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("manifest.json must contain exactly one JSON object")
	}
	return nil
}

func scanJSONValueNoDupKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]bool)
		for dec.More() {
			ktok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := ktok.(string)
			if !ok {
				return errors.New("expected string key")
			}
			if seen[key] {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = true
			if err := scanJSONValueNoDupKeys(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := scanJSONValueNoDupKeys(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	return nil
}

// HasDeclaredPermission reports whether p is explicitly listed in m.Permissions.
func (m *Manifest) HasDeclaredPermission(p Permission) bool {
	if m == nil {
		return false
	}
	for _, item := range m.Permissions {
		if item == p {
			return true
		}
	}
	return false
}

// HasPermission reports whether the plugin is allowed to use capability p.
// Exempt UI, private storage, OS notification, and dock-badge capabilities are
// granted automatically without needing manifest declaration. Event hooks
// (events:*) remain opt-in subscriptions checked against manifest.permissions.
func (m *Manifest) HasPermission(p Permission) bool {
	if m == nil {
		return false
	}
	if IsExemptPermission(p) {
		return true
	}
	return m.HasDeclaredPermission(p)
}

// RedundantPermissions returns permissions declared in m.Permissions that are
// now exempt and no longer need to be declared.
func (m *Manifest) RedundantPermissions() []Permission {
	if m == nil || len(m.Permissions) == 0 {
		return nil
	}
	var out []Permission
	for _, p := range m.Permissions {
		if IsExemptPermission(p) {
			out = append(out, p)
		}
	}
	return out
}

// ToastToneIconSpec returns an Ocean Paper Scheme A 24x24 icon for a built-in
// notification tone ("success", "warning", "error", or "info").
func ToastToneIconSpec(tone string) DuoIconSpec {
	switch normalizeTone(tone) {
	case "success":
		return DuoIconSpec{
			ViewBox:     "0 0 24 24",
			FillPaths:   []string{"M12 3A9 9 0 1 1 3 12A9 9 0 0 1 12 3Z"},
			StrokePaths: []string{"M12 3A9 9 0 1 1 3 12A9 9 0 0 1 12 3Z"},
			AccentPaths: []string{"M8.5 12.4L10.9 14.8L15.8 9.6"},
		}
	case "warning":
		return DuoIconSpec{
			ViewBox:     "0 0 24 24",
			FillPaths:   []string{"M10.42 4.65L3.12 17.3A1.8 1.8 0 0 0 4.68 20H19.32A1.8 1.8 0 0 0 20.88 17.3L13.58 4.65A1.8 1.8 0 0 0 10.42 4.65Z"},
			StrokePaths: []string{"M10.42 4.65L3.12 17.3A1.8 1.8 0 0 0 4.68 20H19.32A1.8 1.8 0 0 0 20.88 17.3L13.58 4.65A1.8 1.8 0 0 0 10.42 4.65Z"},
			AccentPaths: []string{"M12 9.2V13.6M12 16.6V16.7"},
		}
	case "error":
		return DuoIconSpec{
			ViewBox:     "0 0 24 24",
			FillPaths:   []string{"M12 3A9 9 0 1 1 3 12A9 9 0 0 1 12 3Z"},
			StrokePaths: []string{"M12 3A9 9 0 1 1 3 12A9 9 0 0 1 12 3Z"},
			AccentPaths: []string{"M9.2 9.2L14.8 14.8M14.8 9.2L9.2 14.8"},
		}
	default:
		return DuoIconSpec{
			ViewBox:     "0 0 24 24",
			FillPaths:   []string{"M12 3A9 9 0 1 1 3 12A9 9 0 0 1 12 3Z"},
			StrokePaths: []string{"M12 3A9 9 0 1 1 3 12A9 9 0 0 1 12 3Z"},
			AccentPaths: []string{"M12 11.2V16M12 8.2V8.3"},
		}
	}
}

func (m *Manifest) HasSurface(s Surface) bool {
	for _, item := range m.Surfaces {
		if item == s {
			return true
		}
	}
	return m.hasContribSurface(s)
}

// HasSettingsPage reports whether m declares a dedicated Settings page.
func (m *Manifest) HasSettingsPage() bool {
	if m == nil {
		return false
	}
	return m.HasSurface(SurfaceSettingsPage)
}

func (m *Manifest) Validate() error {
	_, err := m.validateWithOptions(false, ValidateOptions{})
	return err
}

// ValidateWithOptions validates m under strict (default) or LocalDev lenient rules,
// returning non-fatal warnings collected when LocalDev is true.
func (m *Manifest) ValidateWithOptions(opts ValidateOptions) ([]string, error) {
	return m.validateWithOptions(false, opts)
}

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func (m *Manifest) validateWithOptions(retiredEntry bool, opts ValidateOptions) ([]string, error) {
	var warnings []string
	if err := m.validateAI(); err != nil {
		return warnings, err
	}
	if m.App != TargetApp {
		return warnings, fmt.Errorf("manifest.app must be %q, got %q（应写为 \"app\": \"blockmd\"）", TargetApp, m.App)
	}
	if m.SchemaVersion != CurrentSchemaVersion {
		return warnings, fmt.Errorf("manifest.schema_version must be %d, got %d（应写为 \"schema_version\": 1）", CurrentSchemaVersion, m.SchemaVersion)
	}
	if !pluginIDRe.MatchString(m.ID) {
		return warnings, fmt.Errorf("manifest.id %q must match %s（ID 仅允许 2–48 位小写字母、数字和连字符 -，例如 \"my-pdf-viewer\"）", m.ID, pluginIDRe.String())
	}
	if m.Category != "" && !AcceptedCategory(m.Category) {
		if opts.LocalDev {
			warnings = append(warnings, fmt.Sprintf("manifest.category %q invalid; defaulted to %q", m.Category, CategoryTools))
			m.Category = ""
		} else {
			return warnings, fmt.Errorf("manifest.category %q is not a valid category (allowed: %s)", m.Category, AllowedCategoryNames())
		}
	}
	hasLanguages := m.Contributes != nil && len(m.Contributes.Languages) > 0
	if hasLanguages && m.Category != CategoryLanguage {
		if opts.LocalDev && m.Category == "" {
			m.Category = CategoryLanguage
			warnings = append(warnings, fmt.Sprintf("manifest.category missing for language plugin; defaulted to %q", CategoryLanguage))
		} else {
			return warnings, fmt.Errorf("manifest.category must be %q when contributes.languages is declared", CategoryLanguage)
		}
	}
	if opts.LocalDev {
		if strings.TrimSpace(m.Name.Zh) == "" && strings.TrimSpace(m.Name.En) != "" {
			m.Name.Zh = strings.TrimSpace(m.Name.En)
		} else if strings.TrimSpace(m.Name.En) == "" && strings.TrimSpace(m.Name.Zh) != "" {
			m.Name.En = strings.TrimSpace(m.Name.Zh)
		}
	}
	if strings.TrimSpace(m.Name.Zh) == "" || strings.TrimSpace(m.Name.En) == "" {
		return warnings, errors.New("manifest.name.zh and manifest.name.en are both required（请填写插件名称 name）")
	}
	if ContainsEmoji(m.Name.Zh) || ContainsEmoji(m.Name.En) {
		if opts.LocalDev {
			warnings = append(warnings, "manifest.name contains emoji (allowed in local dev; remove before publishing to App Store)")
		} else {
			return warnings, errors.New("manifest.name must not contain emoji")
		}
	}
	// Validation must agree with the store's update comparison
	// (golang.org/x/mod/semver), otherwise a version could pass here but
	// sort as invalid and never surface as an update.
	if !semverRe.MatchString(m.Version) || !semver.IsValid("v"+m.Version) {
		return warnings, fmt.Errorf("manifest.version %q must be valid semver (e.g. 1.0.0)（版本号需符合 x.y.z，例如 \"1.0.0\"）", m.Version)
	}
	if strings.TrimSpace(m.Author) == "" {
		return warnings, errors.New("manifest.author is required（请填写作者名 author）")
	}
	if ContainsEmoji(m.Author) {
		if opts.LocalDev {
			warnings = append(warnings, "manifest.author contains emoji (allowed in local dev; remove before publishing)")
		} else {
			return warnings, errors.New("manifest.author must not contain emoji")
		}
	}
	if m.Repo != "" && !repoSlugRe.MatchString(m.Repo) {
		if opts.LocalDev {
			warnings = append(warnings, fmt.Sprintf("manifest.repo %q is not owner/repo; ignored in local dev", m.Repo))
			m.Repo = ""
		} else {
			return warnings, fmt.Errorf("manifest.repo %q must match owner/repo", m.Repo)
		}
	}
	if opts.LocalDev {
		if strings.TrimSpace(m.Summary.Zh) == "" && strings.TrimSpace(m.Summary.En) == "" {
			m.Summary = m.Name
			warnings = append(warnings, "manifest.summary missing; defaulted to manifest.name")
		} else if strings.TrimSpace(m.Summary.Zh) == "" {
			m.Summary.Zh = strings.TrimSpace(m.Summary.En)
		} else if strings.TrimSpace(m.Summary.En) == "" {
			m.Summary.En = strings.TrimSpace(m.Summary.Zh)
		}
		if utf8.RuneCountInString(m.Summary.Zh) > 80 {
			m.Summary.Zh = truncateUTF8Runes(m.Summary.Zh, 80)
			warnings = append(warnings, "manifest.summary.zh exceeded 80 chars; truncated in local dev")
		}
		if utf8.RuneCountInString(m.Summary.En) > 140 {
			m.Summary.En = truncateUTF8Runes(m.Summary.En, 140)
			warnings = append(warnings, "manifest.summary.en exceeded 140 chars; truncated in local dev")
		}
	}
	if strings.TrimSpace(m.Summary.Zh) == "" || strings.TrimSpace(m.Summary.En) == "" {
		return warnings, errors.New("manifest.summary.zh and manifest.summary.en are both required（请填写插件简介 summary）")
	}
	if utf8.RuneCountInString(m.Summary.Zh) > 80 || utf8.RuneCountInString(m.Summary.En) > 140 {
		return warnings, errors.New("manifest.summary exceeds length limit (zh<=80, en<=140)")
	}
	if ContainsEmoji(m.Summary.Zh) || ContainsEmoji(m.Summary.En) {
		if opts.LocalDev {
			warnings = append(warnings, "manifest.summary contains emoji (allowed in local dev; remove before publishing)")
		} else {
			return warnings, errors.New("manifest.summary must not contain emoji")
		}
	}
	if opts.LocalDev {
		if strings.Contains(m.Entry.JS, "\\") {
			fixed := strings.ReplaceAll(m.Entry.JS, "\\", "/")
			warnings = append(warnings, fmt.Sprintf("manifest.entry.js normalized %q -> %q", m.Entry.JS, fixed))
			m.Entry.JS = fixed
		}
		if strings.Contains(m.Entry.Wasm, "\\") {
			fixed := strings.ReplaceAll(m.Entry.Wasm, "\\", "/")
			warnings = append(warnings, fmt.Sprintf("manifest.entry.wasm normalized %q -> %q", m.Entry.Wasm, fixed))
			m.Entry.Wasm = fixed
		}
	}
	hasJS := m.Entry.JS != ""
	hasWasm := m.Entry.Wasm != ""
	switch {
	case hasJS && hasWasm:
		return warnings, errors.New("manifest.entry must specify at most one of js or wasm")
	case hasJS:
		if _, err := wasmrt.ValidateEntryPath(m.Entry.JS, ".js", ".mjs"); err != nil {
			return warnings, fmt.Errorf("manifest.entry.js: %w（请填写相对路径，例如 \"main.js\"）", err)
		}
	case hasWasm:
		if _, err := wasmrt.ValidateEntryPath(m.Entry.Wasm, ".wasm"); err != nil {
			return warnings, fmt.Errorf("manifest.entry.wasm: %w（请填写相对路径，例如 \"plugin.wasm\"）", err)
		}
	case !retiredEntry && !m.IsDeclarativeOnly():
		return warnings, errors.New("manifest.entry must specify one of js or wasm（需配置 \"entry\": {\"js\": \"main.js\"}，或声明纯声明式 contributes.file_viewers / languages / block_types / block_decorators(code)）")
	}
	seenPerm := map[Permission]bool{}
	for _, p := range m.Permissions {
		if !validPermissions[p] {
			return warnings, fmt.Errorf("manifest.permissions contains unknown permission %q（请核对权限名拼写，如 notes:read、system:fs、system:open）", p)
		}
		if seenPerm[p] {
			if opts.LocalDev {
				warnings = append(warnings, fmt.Sprintf("manifest.permissions duplicates %q", p))
				continue
			}
			return warnings, fmt.Errorf("manifest.permissions duplicates %q", p)
		}
		seenPerm[p] = true
	}
	if opts.LocalDev && len(m.Permissions) > len(seenPerm) {
		dedup := make([]Permission, 0, len(seenPerm))
		added := map[Permission]bool{}
		for _, p := range m.Permissions {
			if !added[p] {
				added[p] = true
				dedup = append(dedup, p)
			}
		}
		m.Permissions = dedup
	}
	for perm, reason := range m.PermissionReasons {
		if !validPermissions[perm] {
			if opts.LocalDev {
				warnings = append(warnings, fmt.Sprintf("manifest.permission_reasons contains unknown permission %q; ignored in local dev", perm))
				delete(m.PermissionReasons, perm)
				continue
			}
			return warnings, fmt.Errorf("manifest.permission_reasons contains unknown permission %q", perm)
		}
		if !seenPerm[perm] {
			if opts.LocalDev {
				warnings = append(warnings, fmt.Sprintf("manifest.permission_reasons[%q] not in permissions; ignored in local dev", perm))
				delete(m.PermissionReasons, perm)
				continue
			}
			return warnings, fmt.Errorf("manifest.permission_reasons[%q] requires %q in manifest.permissions", perm, perm)
		}
		zh := strings.TrimSpace(reason.Zh)
		en := strings.TrimSpace(reason.En)
		if zh == "" && en == "" {
			if opts.LocalDev {
				delete(m.PermissionReasons, perm)
				warnings = append(warnings, fmt.Sprintf("manifest.permission_reasons[%q] empty; ignored in local dev", perm))
				continue
			}
			return warnings, fmt.Errorf("manifest.permission_reasons[%q] must provide zh or en text", perm)
		}
		if utf8.RuneCountInString(zh) > 80 || utf8.RuneCountInString(en) > 140 {
			if opts.LocalDev {
				m.PermissionReasons[perm] = LocalizedText{
					Zh: truncateUTF8Runes(zh, 80),
					En: truncateUTF8Runes(en, 140),
				}
				warnings = append(warnings, fmt.Sprintf("manifest.permission_reasons[%q] exceeded length limit; truncated in local dev", perm))
			} else {
				return warnings, fmt.Errorf("manifest.permission_reasons[%q] exceeds length limit (zh<=80, en<=140)", perm)
			}
		}
		if ContainsEmoji(zh) || ContainsEmoji(en) {
			if opts.LocalDev {
				warnings = append(warnings, fmt.Sprintf("manifest.permission_reasons[%q] contains emoji (allowed in local dev)", perm))
			} else {
				return warnings, fmt.Errorf("manifest.permission_reasons[%q] must not contain emoji", perm)
			}
		}
	}
	seenSurf := map[Surface]bool{}
	for _, s := range m.Surfaces {
		if !validSurfaces[s] {
			return warnings, fmt.Errorf("manifest.surfaces contains unsupported surface %q (only \"settings_page\" is supported)", s)
		}
		if seenSurf[s] {
			return warnings, fmt.Errorf("manifest.surfaces duplicates %q", s)
		}
		seenSurf[s] = true
	}
	if len(m.NetworkDomains) > 64 {
		return warnings, errors.New("manifest.network_domains allows at most 64 entries")
	}
	seenDomains := map[string]bool{}
	for _, d := range m.NetworkDomains {
		if err := validateNetworkDomain(d); err != nil {
			return warnings, err
		}
		key := strings.ToLower(d)
		if seenDomains[key] {
			return warnings, fmt.Errorf("manifest.network_domains duplicates %q", d)
		}
		seenDomains[key] = true
	}
	if len(m.ExecAllowlist) > 8 {
		return warnings, errors.New("manifest.exec_allowlist allows at most 8 entries")
	}
	seenExec := map[string]bool{}
	for _, prog := range m.ExecAllowlist {
		if !retiredEntry {
			if err := validateExecAllowlistProgram(prog); err != nil {
				return warnings, err
			}
		}
		if seenExec[prog] {
			return warnings, fmt.Errorf("manifest.exec_allowlist duplicates %q", prog)
		}
		seenExec[prog] = true
	}
	if opts.LocalDev && len(m.Icon.StrokePaths) == 0 {
		m.Icon = DefaultPluginIconSpec()
		warnings = append(warnings, "manifest.icon missing; assigned default two-tone icon")
	}
	if err := validateContribIcon("manifest.icon", m.Icon); err != nil {
		if opts.LocalDev {
			m.Icon = DefaultPluginIconSpec()
			warnings = append(warnings, fmt.Sprintf("manifest.icon invalid (%v); replaced with default two-tone icon in local dev", err))
		} else {
			return warnings, err
		}
	}
	contribWarnings, err := m.validateContributesWithOptions(opts)
	warnings = append(warnings, contribWarnings...)
	if err != nil {
		return warnings, err
	}
	return warnings, nil
}

// ContainsEmoji enforces Ocean Paper's no-emoji rule across manifest & declarative UI copy.
func ContainsEmoji(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x1F300 && r <= 0x1FAFF:
			return true
		case r >= 0x2600 && r <= 0x27BF:
			return true
		case r >= 0xFE00 && r <= 0xFE0F:
			return true
		case r >= 0x1F000 && r <= 0x1F2FF: // mahjong, cards, enclosed alphanumerics, regional indicators
			return true
		case r >= 0xE0020 && r <= 0xE007F: // tag sequences (subdivision flags)
			return true
		case r == 0x200D || r == 0x20E3: // ZWJ, keycap
			return true
		case r == 0x203C || r == 0x2049 || r == 0x24C2:
			return true
		case r == 0x231A || r == 0x231B || r == 0x2328 || r == 0x23CF:
			return true
		case r >= 0x23E9 && r <= 0x23F3, r >= 0x23F8 && r <= 0x23FA:
			return true
		case r >= 0x2B05 && r <= 0x2B07, r == 0x2B1B, r == 0x2B1C, r == 0x2B50, r == 0x2B55:
			return true
		case r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299:
			return true
		}
	}
	return false
}
