package plugins

// Host method spec data, part 2 (ui, sidebar, stage, titlebar, status, menubar,
// system, clipboard, secrets, log, perf, store, action). Owned by the host-ui lane.
// Shapes and checks: apiref.go.

var hostMethodSpecsUI = []HostMethodSpec{
	// -----------------------------------------------------------------------
	// host.action.*
	{
		Method:  "host.action.progress",
		Summary: APIText{Zh: "上报正在执行的 plugin.action 进度与分通道状态。", En: "Report live progress and per-channel status for an active plugin.action."},
		Params: []APIFieldSpec{
			{Name: "channel", Type: "string", Note: APIText{Zh: "最多 64 字符，仅允许小写字母、数字、-、_；分通道状态需支持 progress_bar。", En: "At most 64 chars matching [a-z0-9_-]; per-channel status requires progress_bar."}},
			{Name: "progress", Type: "number", Note: APIText{Zh: "0–1 小数；超出范围返回 { ok: false }；传 total > 0 时优先使用 done/total。", En: "Number in 0–1; out-of-range values return { ok: false }; total > 0 takes precedence."}},
			{Name: "done", Type: "number", Note: APIText{Zh: "已完成数，仅在 total > 0 时生效并钳制在 0..total。", En: "Completed count; applied only when total > 0 and clamped to 0..total."}},
			{Name: "total", Type: "number", Note: APIText{Zh: "总数，大于 0 时启用计数进度。", En: "Total count; enables counted progress when > 0."}},
			{Name: "label", Type: "string", Note: APIText{Zh: "状态短文案，最多 32 字符（超出截断）。", En: "Short status label, truncated to 32 chars."}},
			{Name: "tone", Type: `"accent" | "info" | "success" | "warning" | "warn" | "danger" | "error"`},
			{Name: "running", Type: "boolean", Note: APIText{Zh: "是否仍在运行；带 channel 且省略时，除终态色调或进度达 100% 外默认 true。", En: "Whether work is still running; with channel omitted, defaults to true unless terminal tone or 100%."}},
		},
		Returns: "{ ok: boolean }",
		Notes: []APIText{
			{Zh: "推荐用 notifyHost 发送无 id 通知，不占用 8 个并发请求槽；调用前可检查 ui_capabilities 的 action_progress（分通道查 progress_bar）。", En: "Prefer notifyHost (no RPC id) so it does not consume the 8-request concurrency budget; check action_progress (and progress_bar for channels)."},
			{Zh: "空载荷或仅传 done 未传 total 会被忽略并返回 { ok: false }；界面重绘节流约 40ms。", En: "Empty payloads or done without total are ignored with { ok: false }; UI redraws are throttled (~40ms)."},
		},
		Example: `notifyHost("host.action.progress", { done: 3, total: 10, label: "Syncing", channel: "main", tone: "accent" });`,
	},

	// -----------------------------------------------------------------------
	// host.clipboard.*
	{
		Method:     "host.clipboard.read",
		Permission: "system:clipboard_read",
		Summary:    APIText{Zh: "按需读取系统剪贴板中的纯文本、富文本 HTML、Markdown 或图片。", En: "Read plain text, rich HTML, Markdown, or images on demand from the OS clipboard."},
		Params: []APIFieldSpec{
			{Name: "formats", Type: `Array<"text" | "html" | "markdown" | "image">`, Note: APIText{Zh: "按需读取的格式列表；省略或为空时默认 [\"text\"]，不会将大图片默认写入 Wasm 沙盒。", En: "Formats to read on demand; defaults to [\"text\"] when omitted or empty so large images are not pushed into the Wasm sandbox by default."}},
			{Name: "include_html", Type: "boolean", Note: APIText{Zh: "便捷开关：为 true 时将 \"html\" 合并进读取格式列表。", En: "Convenience flag: merges \"html\" into the requested formats when true."}},
			{Name: "include_image", Type: "boolean", Note: APIText{Zh: "便捷开关：为 true 时将 \"image\" 合并进读取格式列表。", En: "Convenience flag: merges \"image\" into the requested formats when true."}},
		},
		Returns: `{ ok: true; text: string; available_formats: Array<"text" | "html" | "markdown" | "image">; html?: string; markdown?: string; image_base64?: string; image_mime?: string; image_width?: number; image_height?: number; image_bytes?: number }`,
		Notes: []APIText{
			{Zh: "必须在用户触发的 plugin.action、plugin.command 或 plugin.stage_action 中调用，且 Block 窗口处于聚焦态，否则报 -32007；无参或传 {} 仅读纯文本，完全兼容旧调用。", En: "Must run inside a user-triggered plugin.action, plugin.command, or plugin.stage_action while Block has window focus (-32007 otherwise); calling with {} reads plain text only for full backward compatibility."},
			{Zh: "上限：text/markdown ≤ 512 KiB、html ≤ 2 MiB、image 原始字节 ≤ 10 MiB，超限或非合法 UTF-8/图片时报 -32002；仅请求 [\"image\"] 且剪贴板无文本时正常返回 text: \"\" 与图片字段。", En: "Limits: text/markdown ≤ 512 KiB, html ≤ 2 MiB, raw image ≤ 10 MiB (-32002 on overflow or invalid UTF-8/image); requesting only [\"image\"] on an image-only clipboard returns text: \"\" with image fields."},
			{Zh: "macOS 兼容 public.png 与 public.tiff（自动转 PNG），Windows/Linux 支持 PNG/JPEG/WebP/GIF；调用前可查 host.system.capabilities 的 clipboard_html 与 clipboard_image。", En: "macOS reads public.png and public.tiff (transcoded to PNG), while Windows/Linux read PNG/JPEG/WebP/GIF; check clipboard_html and clipboard_image in host.system.capabilities."},
		},
		Example: `const { text, html, available_formats } = callHost("host.clipboard.read", { include_html: true });`,
	},
	{
		Method:     "host.clipboard.write",
		Permission: "system:clipboard_write",
		Summary:    APIText{Zh: "向系统剪贴板写入纯文本、富文本 HTML（自动配纯文本兜底）、Markdown 或图片。", En: "Write plain text, rich HTML (with automatic plain-text fallback), Markdown, or an image to the OS clipboard."},
		Params: []APIFieldSpec{
			{Name: "text", Type: "string", Note: APIText{Zh: "纯文本，合法 UTF-8，最多 512 KiB，禁止 NUL。", En: "Plain UTF-8 text, at most 512 KiB, no NUL bytes."}},
			{Name: "html", Type: "string", Note: APIText{Zh: "富文本 HTML，合法 UTF-8，最多 2 MiB，禁止 NUL；未同时传 text 时宿主会自动提取干净纯文本兜底配对写入。", En: "Rich HTML markup, valid UTF-8, at most 2 MiB, no NUL bytes; when text is omitted, the host automatically extracts a clean plain-text fallback."}},
			{Name: "markdown", Type: "string", Note: APIText{Zh: "Markdown 文本，合法 UTF-8，最多 512 KiB，禁止 NUL。", En: "Markdown text, valid UTF-8, at most 512 KiB, no NUL bytes."}},
			{Name: "image_base64", Type: "string", Note: APIText{Zh: "图片 Base64（与 image_path 互斥），解码后 ≤ 10 MiB，仅支持 PNG/JPEG/WebP/GIF，非 PNG 自动转标准 PNG 写入。", En: "Base64 image (mutually exclusive with image_path), ≤ 10 MiB decoded; supports PNG/JPEG/WebP/GIF and transcodes non-PNG images to PNG."}},
			{Name: "image_path", Type: "string", Note: APIText{Zh: "本地图片路径（与 image_base64 互斥），≤ 10 MiB；笔记本相对路径另需 notes:read，外部已授权绝对路径另需 system:fs。", En: "Local image path (mutually exclusive with image_base64), ≤ 10 MiB; notebook-relative paths also require notes:read, and authorized external absolute paths require system:fs."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "配合笔记本相对 image_path 使用的已注册笔记本绝对路径；省略为当前笔记本。", En: "Registered notebook absolute path paired with a notebook-relative image_path; defaults to the active notebook."}},
		},
		Returns: `{ ok: true; formats: Array<"text" | "html" | "markdown" | "image"> }`,
		Notes: []APIText{
			{Zh: "至少提供 text、html、markdown、image_base64、image_path 之一；必须在用户交互动作且窗口聚焦时调用（否则报 -32007）；旧的 { text } 调用 100% 兼容。", En: "At least one of text, html, markdown, image_base64, or image_path is required; must run during an active user interaction while Block has focus (-32007 otherwise); legacy { text } calls remain 100% compatible."},
			{Zh: "单次原始 JSON 入参上限 20 MiB；图片经魔数与完整图像解码校验（拒绝伪装脚本/HTML），非 PNG 统一转 PNG 保证跨端可粘贴；调用前可查 host.system.capabilities 的 clipboard_html 与 clipboard_image。", En: "Raw JSON params are capped at 20 MiB; images are verified by magic bytes and full decode (blocking disguised scripts/HTML) and transcoded to PNG for cross-platform pasting; check clipboard_html and clipboard_image in host.system.capabilities."},
		},
		Example: `callHost("host.clipboard.write", { html: "<h1>Title</h1><p>Hello <b>Block</b></p>" });`,
	},

	// -----------------------------------------------------------------------
	// host.log
	{
		Method:  "host.log",
		Summary: APIText{Zh: "追加结构化诊断日志到宿主 logs/block.log。", En: "Append structured diagnostic log entries to the host logs/block.log."},
		Params: []APIFieldSpec{
			{Name: "entries", Type: `Array<{ level?: "info" | "warn" | "warning" | "error"; event?: string; notebook_root?: string; path?: string; protocol?: string; detail?: string }>`, Required: true, Note: APIText{Zh: "单次最多 200 条（超出截断）；每个字段压成单行并截断至 400 字节。", En: "At most 200 entries per call (extras truncated); each field is flattened to one line and capped at 400 bytes."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "严禁把笔记正文、密码或 Token 等敏感内容写进日志。", En: "Never log note contents, passwords, or tokens."},
			{Zh: "level 省略或未知时按 info 记录；传笔记本相对 path 时会自动解析为绝对路径参与脱敏。", En: "Unknown or omitted level defaults to info; notebook-relative path is resolved to an absolute path for host masking."},
		},
		Example: `callHost("host.log", { entries: [{ level: "info", event: "sync.done", detail: "3 files" }] });`,
	},

	// -----------------------------------------------------------------------
	// host.menubar.*
	{
		Method:     "host.menubar.set",
		Permission: "ui:menubar",
		Summary:    APIText{Zh: "更新系统菜单栏图标的文字、提示与动态菜单项。", En: "Update a system menu bar item's title, tooltip, and dynamic menu entries."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.menubar_items 声明。", En: "Must be declared in manifest contributes.menubar_items."}},
			{Name: "title", Type: "string", Note: APIText{Zh: "图标旁短文字，最多 16 字符且禁 Emoji；传 \"\" 清空。", En: "Short text next to the icon, at most 16 chars without Emoji; \"\" clears."}},
			{Name: "tooltip", Type: "string", Note: APIText{Zh: "悬停提示，最多 200 字符；传 \"\" 恢复清单默认值。", En: "Hover tooltip, at most 200 chars; \"\" restores the manifest default."}},
			{Name: "menu", Type: "Array<{ id?: string; title?: string; subtitle?: string; command?: string; payload?: string; disabled?: boolean; separator?: boolean }>", Note: APIText{Zh: "最多 20 项，显示在静态菜单下方；普通项 title 必填（≤ 60 字）、subtitle ≤ 80 字、payload 为 UTF-8 字符串且 ≤ 4096 字节，command 须已声明（省略自动置灰）；分隔线传 { separator: true }。", En: "At most 20 entries shown below static menu items; non-separator entries require title (≤ 60 chars), subtitle ≤ 80 chars, UTF-8 string payload ≤ 4096 bytes, and a declared command (omitting command disables the row); separators use { separator: true }."}},
			{Name: "clear_menu", Type: "boolean", Note: APIText{Zh: "为 true 时清空全部动态菜单项（优先于 menu）。", En: "Clears all dynamic menu entries when true (takes precedence over menu)."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:menubar 默认放行，无需在 manifest 声明；但必须先在 contributes.menubar_items 声明该 id。", En: "ui:menubar is default-allowed (no manifest permission needed), but id must be declared in contributes.menubar_items."},
			{Zh: "仅内存态，应用重启或插件重载后重置；单次入参上限 512 KiB；动态菜单项的 subtitle/payload/disabled 仅本方法支持，静态清单菜单没有。", En: "In-memory only (resets on restart or reload); raw params capped at 512 KiB; subtitle, payload, and disabled exist only on dynamic entries pushed here."},
			{Zh: "拖放文件或图片到菜单栏图标（menubar_drop）仅 macOS 支持。", En: "Drag-and-drop onto menu bar icons (menubar_drop) is macOS-only."},
		},
		Example: `callHost("host.menubar.set", { id: "quick", title: "3", menu: [{ id: "m1", title: "Recent upload", subtitle: "2m ago", command: "open_item", payload: "abc" }] });`,
	},

	// -----------------------------------------------------------------------
	// host.perf.*
	{
		Method:     "host.perf.snapshot",
		Permission: "notes:read",
		Summary:    APIText{Zh: "获取宿主 CPU、内存占用与 7 类磁盘空间快照。", En: "Read a snapshot of host CPU, RSS memory, and 7 disk usage categories."},
		Params: []APIFieldSpec{
			{Name: "refresh_disk", Type: "boolean", Note: APIText{Zh: "为 true 时重新扫描磁盘占用；默认 false 返回缓存。", En: "Rescan disk usage when true; defaults to false (cached)."}},
		},
		Returns: "{ cpu_percent: number; rss_bytes: number; total_bytes: number; last_scan: string; scan_error?: string; categories: Array<{ id: string; label: string; detail: string; bytes: number; file_count?: number; entries?: Array<{ name: string; path?: string; bytes: number; count?: number }> }> }",
		Notes: []APIText{
			{Zh: "调用前可检查 ui_capabilities 的 host_perf；无界面（CLI）环境不可用，返回 -32005。", En: "Check host_perf in ui_capabilities before calling; unavailable in headless CLI (-32005)."},
			{Zh: "categories 固定包含 7 类：notes、assets、history、recovery、ai_sessions、logs、config。", En: "categories covers 7 buckets: notes, assets, history, recovery, ai_sessions, logs, and config."},
		},
		Example: `const snap = callHost("host.perf.snapshot", { refresh_disk: false });`,
	},

	// -----------------------------------------------------------------------
	// host.secrets.*
	{
		Method:     "host.secrets.delete",
		Permission: "system:secrets",
		Summary:    APIText{Zh: "从系统凭据库删除一条插件专属凭据。", En: "Delete a plugin-isolated credential from the OS keychain."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Required: true, Note: APIText{Zh: "须匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$。", En: "Must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "按数据目录 + 插件 ID + 安装来源隔离；全局凭据操作并发上限为 1（超时 30 秒，繁忙报 -32006）。", En: "Isolated by data directory, plugin ID, and provenance; global concurrency is 1 with a 30s timeout (-32006 when busy)."},
		},
	},
	{
		Method:     "host.secrets.get",
		Permission: "system:secrets",
		Summary:    APIText{Zh: "从系统凭据库读取一条插件专属凭据。", En: "Read a plugin-isolated credential from the OS keychain."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Required: true, Note: APIText{Zh: "须匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$。", En: "Must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$."}},
		},
		Returns: "{ ok: true; found: boolean; value?: string }",
		Notes: []APIText{
			{Zh: "按数据目录 + 插件 ID + 安装来源隔离；found 为 false 时省略 value；全局并发上限为 1（超时 30 秒，繁忙报 -32006）。", En: "Isolated by data directory, plugin ID, and provenance; value is omitted when found is false; global concurrency is 1 (30s timeout, -32006 when busy)."},
		},
		Example: `const { found, value } = callHost("host.secrets.get", { key: "api_token" });`,
	},
	{
		Method:     "host.secrets.set",
		Permission: "system:secrets",
		Summary:    APIText{Zh: "向系统凭据库写入或更新一条插件专属凭据。", En: "Store or update a plugin-isolated credential in the OS keychain."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Required: true, Note: APIText{Zh: "须匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$。", En: "Must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$."}},
			{Name: "value", Type: "string", Required: true, Note: APIText{Zh: "1–1536 字节，禁止 NUL 字符。", En: "1–1536 bytes, no NUL bytes."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "写入系统凭据库（macOS 钥匙串 / Windows 凭据管理器 / Linux Secret Service）；全局并发上限为 1（超时 30 秒，繁忙报 -32006）。", En: "Uses OS credential storage (macOS Keychain, Windows Credential Manager, Linux Secret Service); global concurrency is 1 (30s timeout, -32006 when busy)."},
		},
		Example: `callHost("host.secrets.set", { key: "api_token", value: token });`,
	},

	// -----------------------------------------------------------------------
	// host.sidebar.*
	{
		Method:     "host.sidebar.get_badges",
		Permission: "ui:sidebar",
		Summary:    APIText{Zh: "读取本插件写入的文件树行尾角标映射。", En: "Read file tree trailing badges written by this plugin."},
		Params: []APIFieldSpec{
			{Name: "badge_id", Type: "string", Note: APIText{Zh: "contributes.file_badges 中声明的 id；仅声明 1 个时可省略。", En: "Badge id from contributes.file_badges; optional when only one is declared."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径；省略为当前笔记本。", En: "Registered notebook absolute path; defaults to the active notebook."}},
		},
		Returns: "{ entries: Record<string, { text?: string; tooltip?: string; tone?: string }> }",
		Notes: []APIText{
			{Zh: "ui:sidebar 默认放行，无需声明；声明多个 file_badges 时省略 badge_id 会返回空 entries。", En: "ui:sidebar is default-allowed; omitting badge_id when multiple file_badges are declared returns an empty entries map."},
		},
	},
	{
		Method:     "host.sidebar.get_file_icons",
		Permission: "ui:sidebar",
		Summary:    APIText{Zh: "读取当前笔记本的自定义文件/文件夹图标映射与偏好。", En: "Read custom file, folder, and notebook icon mappings and preferences."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径；省略为当前笔记本。", En: "Registered notebook absolute path; defaults to the active notebook."}},
		},
		Returns: "{ entries: Record<string, { icon: string; tint?: string }>; recent: string[]; notebook_root: string; prefs: { picker: boolean; sync_tabs: boolean; context_menu: boolean } }",
		Notes: []APIText{
			{Zh: "ui:sidebar 默认放行，无需声明；键 \".\" 表示笔记本本身的图标，recent 最多保留 6 项。", En: "ui:sidebar is default-allowed; key \".\" stores the notebook's own icon and recent holds at most 6 icon IDs."},
		},
	},
	{
		Method:     "host.sidebar.get_ignored_dirs",
		Permission: "ui:sidebar",
		Summary:    APIText{Zh: "读取本插件当前设置的运行时目录忽略列表。", En: "Read this plugin's runtime ignored directory names."},
		Returns:    "{ dirs: string[] }",
		Notes: []APIText{
			{Zh: "ui:sidebar 默认放行，无需声明；调用前可检查 ui_capabilities 的 sidebar_ignored_dirs。", En: "ui:sidebar is default-allowed; check sidebar_ignored_dirs in ui_capabilities before calling."},
			{Zh: "仅返回通过 host.sidebar.set_ignored_dirs 写入的运行时列表，不含清单里静态声明的 ignored_dirs。", En: "Returns only runtime names set via host.sidebar.set_ignored_dirs, excluding static contributes.ignored_dirs."},
		},
	},
	{
		Method:     "host.sidebar.set_badges",
		Permission: "ui:sidebar",
		Summary:    APIText{Zh: "写入、局部修补或清空文件树笔记行尾角标。", En: "Set, patch, or clear trailing file tree badges for notes."},
		Params: []APIFieldSpec{
			{Name: "badge_id", Type: "string", Note: APIText{Zh: "contributes.file_badges 中声明的 id；仅声明 1 个时可省略。", En: "Badge id from contributes.file_badges; optional when only one is declared."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径；省略为当前笔记本。", En: "Registered notebook absolute path; defaults to the active notebook."}},
			{Name: "clear", Type: "boolean", Note: APIText{Zh: "为 true 时清空当前笔记本和 badge_id 的全部角标。", En: "Clears all badges for this notebook and badge_id when true."}},
			{Name: "patch", Type: "boolean", Note: APIText{Zh: "为 true 时局部更新（条目传 null 表示删除）；默认 false 整表替换。", En: "Merges into existing badges when true (null deletes a path); defaults to false (full replace)."}},
			{Name: "entries", Type: `Record<string, { text?: string; tooltip?: string; tone?: "accent" | "success" | "warning" | "warn" | "danger" | "error" } | null>`, Note: APIText{Zh: "键为笔记本相对 / 路径，最多 512 项；text ≤ 4 字符、tooltip ≤ 120 字符，均禁 Emoji。", En: "Notebook-relative slash paths, at most 512 entries; text ≤ 4 chars and tooltip ≤ 120 chars, both without Emoji."}},
		},
		Returns: "{ ok: true; count: number }",
		Notes: []APIText{
			{Zh: "ui:sidebar 默认放行，无需声明；但必须先在 manifest contributes.file_badges 声明对应 id，只声明不调用不会显示。", En: "ui:sidebar is default-allowed, but badge_id must be declared in contributes.file_badges; declaring alone renders nothing."},
			{Zh: "会持久化保存；文件树每行最多同时展示 2 个角标。", En: "Persisted across restarts; each sidebar row shows at most 2 badges."},
		},
		Example: `callHost("host.sidebar.set_badges", { patch: true, entries: { "Inbox.md": { text: "NEW", tone: "accent" } } });`,
	},
	{
		Method:     "host.sidebar.set_file_icons",
		Permission: "ui:sidebar",
		Summary:    APIText{Zh: "更新或清空自定义文件、文件夹与笔记本图标及偏好。", En: "Update or clear custom file, folder, and notebook icons and preferences."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径；省略为当前笔记本。", En: "Registered notebook absolute path; defaults to the active notebook."}},
			{Name: "clear", Type: "boolean", Note: APIText{Zh: "为 true 时清空当前笔记本的全部图标映射。", En: "Clears all icon entries for this notebook when true."}},
			{Name: "clear_all", Type: "boolean", Note: APIText{Zh: "为 true 时清空所有笔记本的图标映射及 recent 列表（优先于 clear/patch/entries）。", En: "Clears icon entries and recent list across all notebooks when true (overrides clear/patch/entries)."}},
			{Name: "patch", Type: "boolean", Note: APIText{Zh: "为 true 时局部更新（条目传 null 或空 icon 删除）；默认 false 整表替换。", En: "Merges changes when true (null or empty icon deletes); defaults to false (full replace)."}},
			{Name: "entries", Type: `Record<string, { icon: string; tint?: "none" | "blue" | "teal" | "green" | "amber" | "red" | "purple" } | null>`, Note: APIText{Zh: "键为笔记本相对 / 路径或 \".\"（笔记本本身），单笔记本最多 2048 项；icon 必须在图标包中定义。", En: "Notebook-relative slash paths or \".\" for the notebook itself, at most 2048 per notebook; icon must exist in the declared pack."}},
			{Name: "prefs", Type: "{ picker?: boolean; sync_tabs?: boolean; context_menu?: boolean }", Note: APIText{Zh: "更新选择器、标签页同步、右键菜单开关偏好。", En: "Updates picker, tab sync, and context menu preferences."}},
		},
		Returns: "{ ok: true; count: number; prefs: { picker: boolean; sync_tabs: boolean; context_menu: boolean } }",
		Notes: []APIText{
			{Zh: "ui:sidebar 默认放行，无需声明；但必须先在 manifest contributes.file_icons 声明图标包。", En: "ui:sidebar is default-allowed, but an icon pack must be declared in contributes.file_icons."},
			{Zh: "会持久化保存；clear_all 为 true 时 count 返回被清空的条目总数，其余情况返回当前笔记本剩余条目数。", En: "Persisted across restarts; count is the total cleared count when clear_all is true, otherwise the current notebook's entry count."},
		},
	},
	{
		Method:     "host.sidebar.set_ignored_dirs",
		Permission: "ui:sidebar",
		Summary:    APIText{Zh: "替换或清空本插件的运行时目录忽略列表。", En: "Replace or clear this plugin's runtime ignored directory names."},
		Params: []APIFieldSpec{
			{Name: "dirs", Type: "string[]", Required: true, Note: APIText{Zh: "最多 32 个单层目录名，每项 1–128 字节，不能为 . / .. 或含 /、\\、NUL；传 [] 清空。", En: "At most 32 single directory names (1–128 bytes each, no ., .., /, \\, or NUL); pass [] to clear."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:sidebar 默认放行，无需声明；调用前可检查 ui_capabilities 的 sidebar_ignored_dirs。", En: "ui:sidebar is default-allowed; check sidebar_ignored_dirs in ui_capabilities before calling."},
			{Zh: "仅内存态，插件停用、重载或应用重启后自动清空。", En: "In-memory only; cleared on plugin disable, reload, or app restart."},
		},
		Example: `callHost("host.sidebar.set_ignored_dirs", { dirs: [".generated"] });`,
	},

	// -----------------------------------------------------------------------
	// host.stage.*
	{
		Method:     "host.stage.close",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "关闭本插件当前打开的 WebView 舞台。", En: "Close this plugin's currently open WebView stage."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "目标舞台 id；省略时关闭本插件当前打开的任意舞台。", En: "Stage id to close; omit to close whichever stage of this plugin is open."}},
		},
		Returns: "{ ok: true; closed: boolean }",
		Notes: []APIText{
			{Zh: "需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行，无需在 manifest 声明）。", En: "Accepts any of ui:appearance, ui:commands, or ui:panels (all default-allowed, no manifest declaration needed)."},
			{Zh: "没有匹配的打开舞台时不会报错，返回 closed: false。", En: "Succeeds with closed: false when no matching stage is open."},
		},
	},
	{
		Method:     "host.stage.emit",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "向打开中的舞台 WebView 推送事件载荷。", En: "Push an event payload to an open stage WebView."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "contributes.stages 中的舞台 id；仅声明 1 个时可省略，多个时必填。", En: "Stage id from contributes.stages; optional if only one is declared, required otherwise."}},
			{Name: "event", Type: "string", Required: true, Note: APIText{Zh: "事件名，非空且最多 128 字节，禁换行与 NUL。", En: "Non-empty event name, at most 128 bytes, no newline or NUL."}},
			{Name: "payload", Type: "unknown", Note: APIText{Zh: "任意合法 JSON 载荷，序列化后上限 16 MiB。", En: "Any valid JSON payload, up to 16 MiB serialized."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行），且必须先在 manifest contributes.stages 声明舞台。", En: "Accepts ui:appearance, ui:commands, or ui:panels (all default-allowed), and requires a stage declared in contributes.stages."},
			{Zh: "若舞台当前未打开，推送会被忽略且仍返回 { ok: true }。", En: "Ignored silently with { ok: true } if the stage is not currently open."},
		},
		Example: `callHost("host.stage.emit", { event: "sync.updated", payload: { count: 5 } });`,
	},
	{
		Method:     "host.stage.open",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "打开离线 block-plugin:// WebView 舞台并传入初始状态。", En: "Open an offline block-plugin:// WebView stage with optional initial state."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "contributes.stages 中的舞台 id；仅声明 1 个时可省略，多个时必填。", En: "Stage id from contributes.stages; optional if only one is declared, required otherwise."}},
			{Name: "route", Type: "string", Note: APIText{Zh: "初始路由字符串，最多 256 字节，禁换行与 NUL。", En: "Initial route string, at most 256 bytes, no newline or NUL."}},
			{Name: "room", Type: "string", Note: APIText{Zh: "route 的兼容别名，仅在省略 route 时生效。", En: "Legacy alias for route, used only when route is omitted."}},
			{Name: "state", Type: "unknown", Note: APIText{Zh: "任意合法 JSON 初始状态，序列化后上限 16 MiB。", En: "Any valid JSON initial state, up to 16 MiB serialized."}},
		},
		Returns: "{ ok: true; open: true; stage: { plugin_id: string; plugin_root: string; stage_id: string; title?: string; entry: string; entry_path: string; full_window: boolean; route?: string; state?: unknown } }",
		Notes: []APIText{
			{Zh: "需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行），但必须先在 manifest contributes.stages 声明舞台且入口文件位于 web/ 下。", En: "Accepts ui:appearance, ui:commands, or ui:panels (all default-allowed), and requires contributes.stages with an entry under web/."},
			{Zh: "舞台打开期间沙盒不会空闲回收，不用时请及时调用 host.stage.close。", En: "Idle sandbox eviction is paused while a stage is open; call host.stage.close when done."},
		},
		Example: `callHost("host.stage.open", { id: "board", route: "/home", state: { filter: "all" } });`,
	},
	{
		Method:     "host.stage.state",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "查询本插件舞台的当前打开态、路由与状态。", En: "Query open status, route, and state of this plugin's stage."},
		Returns:    "{ open: false } | { open: true; stage_id: string; route: string; state?: unknown }",
		Notes: []APIText{
			{Zh: "需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行，无需在 manifest 声明）。", En: "Accepts any of ui:appearance, ui:commands, or ui:panels (all default-allowed, no manifest declaration needed)."},
			{Zh: "只能看到本插件自己打开的舞台状态。", En: "Only reports stages opened by this plugin."},
		},
	},

	// -----------------------------------------------------------------------
	// host.status.*
	{
		Method:     "host.status.set",
		Permission: "ui:status",
		Summary:    APIText{Zh: "更新底部状态栏条目的文案、提示与图标。", En: "Update a bottom status bar item's text, tooltip, and icon."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.status_items 声明。", En: "Must be declared in manifest contributes.status_items."}},
			{Name: "text", Type: "string", Note: APIText{Zh: "状态文案，最多 40 字符且禁 Emoji；传 \"\" 清空。", En: "Status text, at most 40 chars without Emoji; \"\" clears."}},
			{Name: "tooltip", Type: "string", Note: APIText{Zh: "悬停提示，最多 200 字符。", En: "Hover tooltip, at most 200 chars."}},
			{Name: "icon", Type: "DuoIconSpec", Note: APIText{Zh: "自定义双色图标（优先级低于 clear_icon）。", En: "Custom two-tone icon (lower precedence than clear_icon)."}},
			{Name: "show_plugin_icon", Type: "boolean", Note: APIText{Zh: "为 true 且未传 icon/clear_icon 时显示插件图标。", En: "Shows the plugin icon when true and neither icon nor clear_icon is set."}},
			{Name: "clear_icon", Type: "boolean", Note: APIText{Zh: "为 true 时清除图标（优先级最高）。", En: "Clears the icon when true (highest precedence)."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:status 默认放行，无需声明；但必须先在 manifest contributes.status_items 声明该 id。", En: "ui:status is default-allowed, but id must be declared in contributes.status_items."},
			{Zh: "仅内存态，切换笔记本时清空；每次调用都会覆盖 text 和 tooltip，但省略图标字段时会保留上次图标。", En: "In-memory and cleared on notebook switch; text and tooltip are replaced every call, while the previous icon is kept if icon fields are omitted."},
		},
		Example: `callHost("host.status.set", { id: "sync", text: "Synced", tooltip: "Last synced 10:20" });`,
	},

	// -----------------------------------------------------------------------
	// host.store.*
	{
		Method:  "host.store.changelog",
		Summary: APIText{Zh: "查询应用商店插件的结构化双语更新日志。", En: "Fetch structured bilingual release notes for an App Store plugin."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "目标插件 ID；省略时查询当前插件自己。", En: "Target plugin ID; defaults to this plugin."}},
			{Name: "locale", Type: "string", Note: APIText{Zh: "首选语言（如 \"zh\"、\"en\"）；省略跟随宿主语言。", En: "Preferred locale (e.g. \"zh\", \"en\"); defaults to the host locale."}},
			{Name: "limit", Type: "number", Note: APIText{Zh: "最多返回的版本数；默认 10，上限 20。", En: "Maximum release entries to return; defaults to 10, capped at 20."}},
		},
		Returns: "{ app?: string; schema_version?: number; id: string; repo?: string; updated_at?: string; latest_version?: string; changelog_url?: string; releases: Array<{ version: string; tag?: string; published_at?: string; html_url?: string; body?: string; zh?: { highlights?: string; new?: string[]; improvements?: string[]; fixes?: string[]; other?: string[] }; en?: { highlights?: string; new?: string[]; improvements?: string[]; fixes?: string[]; other?: string[] } }>; markdown?: string; source?: string }",
		Notes: []APIText{
			{Zh: "调用前可检查 ui_capabilities 的 store_changelog；没有更新日志时报 -32004，拉取失败报 -32005。", En: "Check store_changelog in ui_capabilities before calling; returns -32004 if unavailable and -32005 on fetch errors."},
			{Zh: "总超时 10 秒（单阶段 4 秒），文档上限 1 MiB，单条 release body 上限 8192 字节。", En: "10s total timeout (4s per stage), 1 MiB document cap, and 8192-byte release body cap."},
		},
	},

	// -----------------------------------------------------------------------
	// host.system.*
	{
		Method:     "host.system.badge",
		Permission: "system:badge",
		Summary:    APIText{Zh: "设置或清除应用图标上的数字角标。", En: "Set or clear this plugin's numeric badge on the app icon."},
		Params: []APIFieldSpec{
			{Name: "count", Type: "number", Required: true, Note: APIText{Zh: "整数 0–999；传 0 清除本插件计数。", En: "Integer 0–999; 0 clears this plugin's count."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "system:badge 默认放行，无需在 manifest 声明；单插件与全宿主合计上限均为 999，插件退出时自动扣减。", En: "system:badge is default-allowed; both per-plugin and total host counts cap at 999 and auto-clear on plugin exit."},
			{Zh: "可用性因平台而异，调用前可检查 host.system.capabilities 的 badge。", En: "Platform-dependent; check badge in host.system.capabilities."},
		},
	},
	{
		Method:  "host.system.capabilities",
		Summary: APIText{Zh: "查询当前平台 21 项系统集成能力的可用性布尔表。", En: "Query platform availability for 21 OS integration capabilities."},
		Returns: "{ notify: boolean; notify_click: boolean; secrets: boolean; open_url: boolean; open_file: boolean; workspace_open_file: boolean; reveal: boolean; reveal_path: boolean; open_dialog: boolean; save_dialog: boolean; save_dialog_directory: boolean; save_download: boolean; clipboard_read: boolean; clipboard_write: boolean; clipboard_html: boolean; clipboard_image: boolean; trash: boolean; badge: boolean; wake: boolean; network: boolean; focus: boolean }",
		Notes: []APIText{
			{Zh: "调用前可检查 ui_capabilities 的 system_integration；缺少凭据隔离作用域时 secrets 恒为 false。", En: "Check system_integration in ui_capabilities; secrets is forced to false when credential isolation scope is unset."},
		},
		Example: `const caps = callHost("host.system.capabilities", {});`,
	},
	{
		Method:     "host.system.notify",
		Permission: "system:notify",
		Summary:    APIText{Zh: "发送操作系统原生通知中心横幅。", En: "Send a native OS notification banner."},
		Params: []APIFieldSpec{
			{Name: "title", Type: "string", Required: true, Note: APIText{Zh: "非空，最多 80 字符。", En: "Non-empty, at most 80 chars."}},
			{Name: "body", Type: "string", Required: true, Note: APIText{Zh: "非空，最多 240 字符。", En: "Non-empty, at most 240 chars."}},
			{Name: "tone", Type: `"info" | "success" | "warning" | "warn" | "error" | "danger"`, Note: APIText{Zh: "默认 info。", En: "Defaults to info."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "点击跳转的目标笔记本绝对路径；传此项或 rel_path 需额外声明 notes:read。", En: "Notebook absolute path for click-through; passing this or rel_path also requires notes:read."}},
			{Name: "rel_path", Type: "string", Note: APIText{Zh: "点击跳转的笔记本相对 Markdown 路径；传此项需额外声明 notes:read。", En: "Notebook-relative Markdown path for click-through; also requires notes:read."}},
			{Name: "timeout_ms", Type: "number", Note: APIText{Zh: "投递超时毫秒数，0–15000；默认 15000。", En: "Delivery timeout in ms, 0–15000; defaults to 15000."}},
			{Name: "dedup_key", Type: "string", Note: APIText{Zh: "去重键，最多 128 字节；2 分钟内相同内容与去重键不重复弹出。", En: "Deduplication key, at most 128 bytes; suppresses duplicates for 2 minutes."}},
		},
		Returns: "{ ok: boolean; suppressed: boolean; delivered: boolean; queued?: boolean }",
		Notes: []APIText{
			{Zh: "system:notify 默认放行，无需声明（仅跳笔记需额外声明 notes:read）；限流 10 秒最多 5 条（超限报 -32006），2 分钟去重槽 64 条。", En: "system:notify is default-allowed (note jump additionally needs notes:read); rate-limited to 5 per 10s (-32006) with a 64-slot 2-minute dedup window."},
			{Zh: "被系统排队等待时返回 { ok: false, suppressed: false, queued: true, delivered: false }；macOS 未打包成 .app 的裸二进制无法发系统通知。", En: "Returns { ok: false, suppressed: false, queued: true, delivered: false } when queued; unbundled macOS binaries cannot post notifications."},
		},
	},
	{
		Method:     "host.system.open_dialog",
		Permission: "system:dialogs",
		Summary:    APIText{Zh: "弹出系统原生文件或文件夹选择框。", En: "Show a native OS file or folder picker dialog."},
		Params: []APIFieldSpec{
			{Name: "title", Type: "string", Note: APIText{Zh: "选择框标题，最多 80 字符。", En: "Dialog title, at most 80 chars."}},
			{Name: "default_path", Type: "string", Note: APIText{Zh: "默认打开路径，最多 4096 字节，禁 NUL。", En: "Initial directory or path, at most 4096 bytes, no NUL."}},
			{Name: "extensions", Type: "string[]", Note: APIText{Zh: "后缀过滤列表，最多 32 项；directory 为 true 时禁传。", En: "Allowed extensions, at most 32 items; forbidden when directory is true."}},
			{Name: "directory", Type: "boolean", Note: APIText{Zh: "为 true 时改为选择文件夹。", En: "Pick directories instead of files when true."}},
			{Name: "multiple", Type: "boolean", Note: APIText{Zh: "为 true 时允许多选。", En: "Allow selecting multiple items when true."}},
		},
		Returns: "{ ok: true; paths: string[]; canceled: boolean }",
		Notes: []APIText{
			{Zh: "必须在用户触发的 plugin.action、plugin.command 或 plugin.stage_action 中且窗口聚焦时调用（否则报 -32007）；已有选择框打开时报 -32006。", En: "Requires a user-triggered plugin.action, plugin.command, or plugin.stage_action while Block has focus (-32007 otherwise); returns -32006 if another picker is busy."},
			{Zh: "若插件持有 system:fs，选中路径会自动登记为只读授权路径。", En: "When the plugin holds system:fs, chosen paths are automatically registered as read-only grants."},
		},
		Example: `const res = callHost("host.system.open_dialog", { title: "Select file", extensions: ["pdf", "png"] });`,
	},
	{
		Method:     "host.system.open_file",
		Permission: "system:open",
		Summary:    APIText{Zh: "用系统默认外部软件打开已授权的安全文档或媒体文件。", En: "Open an authorized safe document or media file in the OS default application."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "宿主机绝对路径，须在已授权可读范围内且为普通非符号链接文件。", En: "Host absolute path to an authorized, readable, regular non-symlink file."}},
		},
		Returns: "{ ok: true; path: string }",
		Notes: []APIText{
			{Zh: "需要同时声明 system:open 和 system:fs，且必须在用户交互动作中并保持窗口聚焦（否则报 -32007）。", En: "Requires both system:open and system:fs, and an active user interaction with window focus (-32007 otherwise)."},
			{Zh: "仅放行安全文档/办公/文本/图片/音视频白名单后缀，硬性拦截 59 种可执行文件与脚本以及 data_dir 内受保护文件（报 -32001）。", En: "Only allowlisted document, office, text, image, and media extensions are permitted; 59 executable/script suffixes and protected data_dir files are blocked (-32001)."},
		},
		Example: `callHost("host.system.open_file", { path: absPdfPath });`,
	},
	{
		Method:     "host.system.open_url",
		Permission: "system:open",
		Summary:    APIText{Zh: "在系统默认浏览器中打开 HTTP(S) 链接。", En: "Open an HTTP or HTTPS URL in the OS default browser."},
		Params: []APIFieldSpec{
			{Name: "url", Type: "string", Required: true, Note: APIText{Zh: "仅限 http/https 且无账号密码，最多 4096 字节，禁反斜杠/制表符/换行/NUL。", En: "HTTP/HTTPS URL without credentials, at most 4096 bytes, no backslash, tab, newline, or NUL."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "必须在用户触发的 plugin.action、plugin.command 或 plugin.stage_action 中且窗口聚焦时调用（否则报 -32007）。", En: "Requires a user-triggered plugin.action, plugin.command, or plugin.stage_action while Block has focus (-32007 otherwise)."},
		},
		Example: `callHost("host.system.open_url", { url: "https://example.com" });`,
	},
	{
		Method:     "host.system.reveal",
		Permission: "system:open",
		Summary:    APIText{Zh: "在系统文件管理器中高亮定位笔记本、下载或已授权文件。", En: "Reveal a notebook, Downloads, or authorized file in Finder or Explorer."},
		Params: []APIFieldSpec{
			{Name: "rel_path", Type: "string", Note: APIText{Zh: "笔记本相对 / 路径（与 path 互斥）；使用此模式需额外声明 notes:read。", En: "Notebook-relative slash path (mutually exclusive with path); requires notes:read."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径（搭配 rel_path，省略为当前笔记本；与 path 互斥）。", En: "Registered notebook absolute path used with rel_path (defaults to active; mutually exclusive with path)."}},
			{Name: "path", Type: "string", Note: APIText{Zh: "宿主机绝对路径（与 rel_path/notebook_root 互斥）；downloads_dir 内免 system:fs，其余路径需额外声明 system:fs。", En: "Host absolute path (mutually exclusive with rel_path/notebook_root); paths outside downloads_dir also require system:fs."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "必须在用户交互动作中且窗口聚焦时调用（否则报 -32007）；两套路径参数不可混传。", En: "Requires an active user interaction with window focus (-32007 otherwise); path and rel_path/notebook_root cannot be mixed."},
			{Zh: "传绝对 path 前可检查 host.system.capabilities 的 reveal_path。", En: "Check reveal_path in host.system.capabilities before using absolute path."},
		},
	},
	{
		Method:     "host.system.save_dialog",
		Permission: "system:dialogs",
		Summary:    APIText{Zh: "弹出系统原生保存位置或目录选择框。", En: "Show a native OS save-location or directory picker dialog."},
		Params: []APIFieldSpec{
			{Name: "title", Type: "string", Note: APIText{Zh: "选择框标题，最多 80 字符。", En: "Dialog title, at most 80 chars."}},
			{Name: "default_path", Type: "string", Note: APIText{Zh: "默认保存路径或文件名，最多 4096 字节，禁 NUL。", En: "Default save path or filename, at most 4096 bytes, no NUL."}},
			{Name: "extensions", Type: "string[]", Note: APIText{Zh: "后缀过滤列表，最多 32 项；directory 为 true 时禁传。", En: "Allowed extensions, at most 32 items; forbidden when directory is true."}},
			{Name: "directory", Type: "boolean", Note: APIText{Zh: "为 true 时改为选择保存目录（调用前可查 save_dialog_directory）。", En: "Pick a target directory when true (check save_dialog_directory first)."}},
		},
		Returns: "{ ok: true; paths: string[]; canceled: boolean }",
		Notes: []APIText{
			{Zh: "必须在用户交互动作中且窗口聚焦时调用（否则报 -32007）；不支持 multiple 参数（传 true 报 -32602）。", En: "Requires an active user interaction with window focus (-32007 otherwise); multiple is rejected with -32602."},
			{Zh: "若插件持有 system:fs，选中路径会自动登记为可写授权路径。", En: "When the plugin holds system:fs, chosen paths are automatically registered as writable grants."},
		},
	},
	{
		Method:     "host.system.trash",
		Permission: "system:trash",
		Summary:    APIText{Zh: "经系统原生确认框后将笔记本内普通文件移入回收站。", En: "Show a native confirmation and move a regular notebook file to Trash."},
		Params: []APIFieldSpec{
			{Name: "rel_path", Type: "string", Required: true, Note: APIText{Zh: "笔记本内可见普通文件的相对 / 路径（禁目录、隐藏段与符号链接）。", En: "Notebook-relative slash path to a visible regular file (no directories, dot-segments, or symlinks)."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径；省略为当前笔记本。", En: "Registered notebook absolute path; defaults to the active notebook."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "可选的笔记本根身份（dev:ino），不匹配时报 -32008。", En: "Optional notebook root identity (dev:ino); mismatch fails with -32008."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "需要同时声明 system:trash 和 notes:write，且必须在用户交互动作中并保持窗口聚焦；用户取消报 -32007。", En: "Requires both system:trash and notes:write, plus an active user interaction with window focus; returns -32007 if canceled."},
			{Zh: "移入回收站前会自动保存脏编辑器并在同卷暂存以保留原路径恢复信息。", En: "Saves dirty editors first and stages on the same volume to preserve restore metadata."},
		},
	},

	// -----------------------------------------------------------------------
	// host.titlebar.*
	{
		Method:     "host.titlebar.set_button",
		Permission: "ui:titlebar",
		Summary:    APIText{Zh: "更新顶栏扩展按钮的角标文字与激活高亮态。", En: "Update the badge text and active highlight of a titlebar button."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.titlebar_buttons 声明。", En: "Must be declared in manifest contributes.titlebar_buttons."}},
			{Name: "badge", Type: "string", Note: APIText{Zh: "最多 3 个字符；传 \".\"、\"•\" 或 \"dot\" 显示 6px 圆点，传 \"\" 清空；省略不变。", En: "At most 3 chars; \".\", \"•\", or \"dot\" renders a 6px dot, \"\" clears; omit to keep."}},
			{Name: "active", Type: "boolean", Note: APIText{Zh: "是否高亮激活；省略不变。", En: "Whether the button is highlighted active; omit to keep."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:titlebar 默认放行，无需在 manifest 声明；但必须先在 contributes.titlebar_buttons 声明该 id。", En: "ui:titlebar is default-allowed, but id must be declared in contributes.titlebar_buttons."},
			{Zh: "仅内存态，切换笔记本时清空。", En: "In-memory only; cleared when switching notebooks."},
		},
		Example: `callHost("host.titlebar.set_button", { id: "sync", badge: "dot", active: true });`,
	},

	// -----------------------------------------------------------------------
	// host.ui.*
	{
		Method:     "host.ui.backdrop",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "读取当前持久化的编辑区或全屏矢量/纸纹背景状态。", En: "Read the persisted editor or window vector/paper backdrop state."},
		Returns:    `{ id?: string; enabled: boolean; pattern?: "scatter" | "grid" | "watermark" | "corners" | "paper_dots" | "paper_grid"; density?: "sparse" | "medium" | "dense"; contrast?: "standard" | "high"; scope?: "editor" | "window"; opacity?: number; tint?: "accent" | "muted" | "warm" | "glow"; dark_glow?: boolean }`,
		Notes: []APIText{
			{Zh: "ui:appearance 默认放行，无需在 manifest 声明；未声明 contributes.backdrops 时返回 { enabled: false }。", En: "ui:appearance is default-allowed; returns { enabled: false } if no contributes.backdrops are declared."},
		},
	},
	{
		Method:  "host.ui.clear_background_error",
		Summary: APIText{Zh: "清除指定或全部插件后台错误告警。", En: "Clear one or all background error indicators for this plugin."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Note: APIText{Zh: "要清除的键名（≤ 1024 字节，禁 NUL）；省略或传空字符串清空全部。", En: "Error key to clear (≤ 1024 bytes, no NUL); omit or pass \"\" to clear all."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "仅内存态，用于在后台同步或任务恢复后移除设置侧栏与顶栏胶囊的错误提示。", En: "In-memory only; call after recovery to dismiss Settings sidebar and titlebar error pills."},
		},
	},
	{
		Method:     "host.ui.close_dialog",
		Permission: "ui:notify",
		Summary:    APIText{Zh: "关闭指定的插件模态对话框。", En: "Close a declared plugin modal dialog."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.dialogs 声明。", En: "Must be declared in manifest contributes.dialogs."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:notify 默认放行，无需声明；但必须先在 manifest contributes.dialogs 声明该 id。", En: "ui:notify is default-allowed, but id must be declared in contributes.dialogs."},
		},
	},
	{
		Method:     "host.ui.close_panel",
		Permission: "ui:panels",
		Summary:    APIText{Zh: "关闭右侧边栏中的插件面板。", En: "Close a declared right-side plugin panel."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.panels 声明。", En: "Must be declared in manifest contributes.panels."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:panels 默认放行，无需声明；但必须先在 manifest contributes.panels 声明该 id；无界面环境报 -32005。", En: "ui:panels is default-allowed, but id must be declared in contributes.panels; headless returns -32005."},
		},
	},
	{
		Method:     "host.ui.open_dialog",
		Permission: "ui:notify",
		Summary:    APIText{Zh: "打开已声明的插件模态对话框并返回 dialog_token。", En: "Open a declared modal dialog and return its dialog_token."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.dialogs 声明。", En: "Must be declared in manifest contributes.dialogs."}},
		},
		Returns: "{ ok: true; dialog_token: string }",
		Notes: []APIText{
			{Zh: "ui:notify 默认放行，无需声明；但必须先在 manifest contributes.dialogs 声明该 id；无界面环境报 -32005。", En: "ui:notify is default-allowed, but id must be declared in contributes.dialogs; headless returns -32005."},
			{Zh: "dialog_token 会随该弹窗触发的 plugin.action 回传，用来区分是否是当前这次弹窗实例。", En: "dialog_token is echoed back in plugin.action calls from that dialog instance."},
		},
	},
	{
		Method:     "host.ui.open_panel",
		Permission: "ui:panels",
		Summary:    APIText{Zh: "打开右侧边栏中的插件面板。", En: "Open a declared right-side plugin panel."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.panels 声明。", En: "Must be declared in manifest contributes.panels."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "ui:panels 默认放行，无需声明；但必须先在 manifest contributes.panels 声明该 id；无界面环境报 -32005。", En: "ui:panels is default-allowed, but id must be declared in contributes.panels; headless returns -32005."},
		},
	},
	{
		Method:  "host.ui.open_settings",
		Summary: APIText{Zh: "跳转打开当前插件的独立设置页。", En: "Navigate directly to this plugin's dedicated Settings page."},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "必须在 manifest.surfaces 声明 \"settings_page\"（否则报 -32602）；调用前可检查 ui_capabilities 的 open_settings；无界面环境报 -32005。", En: "Requires \"settings_page\" in manifest.surfaces (-32602 otherwise); check open_settings in ui_capabilities; headless returns -32005."},
		},
	},
	{
		Method:  "host.ui.refresh",
		Summary: APIText{Zh: "异步触发指定已打开插件表面的 plugin.render 重绘。", En: "Asynchronously trigger plugin.render for an already-open surface."},
		Params: []APIFieldSpec{
			{Name: "surface", Type: "string", Required: true, Note: APIText{Zh: "本插件已声明的表面名（如 `settings_page`、`panel:<id>`、`dialog:<id>`）。", En: "Surface name declared by this plugin (e.g. `settings_page`, `panel:<id>`, `dialog:<id>`)."}},
		},
		Returns: "{ ok: true; skipped?: true }",
		Notes: []APIText{
			{Zh: "只重绘用户已经打开的表面，未打开的表面在首次显示时会自动渲染。", En: "Only re-renders surfaces that are currently open; unopened surfaces render fresh when shown."},
			{Zh: "持有笔记权限且运行期间已切换到其他笔记本时跳过重绘并返回 skipped: true。", En: "Skips with skipped: true when a note-scoped plugin no longer matches the active notebook."},
		},
		Example: `callHost("host.ui.refresh", { surface: "panel:outline" });`,
	},
	{
		Method:     "host.ui.set_backdrop",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "更新并持久化编辑区或全屏矢量/纸纹背景状态。", En: "Update and persist the editor or window vector/paper backdrop state."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "contributes.backdrops 中的背景 id；省略取第一项。", En: "Backdrop id from contributes.backdrops; defaults to the first entry."}},
			{Name: "enabled", Type: "boolean", Note: APIText{Zh: "是否启用；省略默认 true。", En: "Enable or disable the backdrop; defaults to true."}},
			{Name: "pattern", Type: `"scatter" | "grid" | "watermark" | "corners" | "paper_dots" | "paper_grid"`},
			{Name: "density", Type: `"sparse" | "medium" | "dense"`},
			{Name: "contrast", Type: `"standard" | "high"`},
			{Name: "scope", Type: `"editor" | "window" | "fullscreen"`, Note: APIText{Zh: "fullscreen 会归一化为 window。", En: "fullscreen is normalized to window."}},
			{Name: "opacity", Type: "number", Note: APIText{Zh: "自动钳制到 0.03–0.25，默认 0.09；禁 NaN/Infinity。", En: "Clamped to 0.03–0.25, defaults to 0.09; NaN/Infinity rejected."}},
			{Name: "tint", Type: `"accent" | "muted" | "warm" | "glow"`},
			{Name: "dark_glow", Type: "boolean", Note: APIText{Zh: "深色模式柔光效果开关。", En: "Enables subtle glow in dark mode."}},
		},
		Returns: `{ id: string; enabled: boolean; pattern: "scatter" | "grid" | "watermark" | "corners" | "paper_dots" | "paper_grid"; density: "sparse" | "medium" | "dense"; contrast: "standard" | "high"; scope: "editor" | "window"; opacity: number; tint: "accent" | "muted" | "warm" | "glow"; dark_glow?: boolean }`,
		Notes: []APIText{
			{Zh: "ui:appearance 默认放行，无需声明；但必须先在 manifest contributes.backdrops 声明背景，只声明不调用不会生效。", En: "ui:appearance is default-allowed, but contributes.backdrops must be declared in manifest; declaring alone does not activate it."},
			{Zh: "更新后会持久化保存；省略的样式字段沿用同 id 上一次的值或清单默认值。", En: "Persisted across restarts; omitted style fields keep the previous value for that id or the manifest default."},
		},
		Example: `callHost("host.ui.set_backdrop", { id: "grid", enabled: true, opacity: 0.09 });`,
	},
	{
		Method:  "host.ui.set_background_error",
		Summary: APIText{Zh: "注册或更新设置侧栏与顶栏胶囊的后台错误告警。", En: "Register or update a background error indicator in Settings and the titlebar pill."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Note: APIText{Zh: "错误键名，≤ 1024 字节且禁 NUL；省略默认 \"default\"。", En: "Error key, ≤ 1024 bytes without NUL; defaults to \"default\"."}},
			{Name: "label", Type: "string", Required: true, Note: APIText{Zh: "非空，最多 120 字符且禁 Emoji。", En: "Non-empty, at most 120 chars without Emoji."}},
			{Name: "detail", Type: "string", Note: APIText{Zh: "详细说明，最多 2000 字符。", En: "Detailed message, at most 2000 chars."}},
			{Name: "retry_action", Type: "string", Note: APIText{Zh: "重试按钮触发的 action_id，≤ 128 字节，禁换行与 NUL。", En: "action_id invoked on retry, ≤ 128 bytes without newline or NUL."}},
			{Name: "retry_label", Type: "string", Note: APIText{Zh: "重试按钮文案，最多 64 字符且禁 Emoji。", En: "Retry button label, at most 64 chars without Emoji."}},
			{Name: "retry_payload", Type: "Record<string, unknown>", Note: APIText{Zh: "随重试动作传回的键值载荷，最多 64 个键。", En: "Key-value payload passed to retry action, at most 64 keys."}},
			{Name: "severity", Type: `"danger" | "error" | "warning" | "warn"`, Note: APIText{Zh: "默认 danger；error 归一化为 danger，warn 归一化为 warning。", En: "Defaults to danger; error normalizes to danger and warn to warning."}},
		},
		Returns: "{ ok: true; key: string }",
		Notes: []APIText{
			{Zh: "仅内存态，单插件最多同时保留 32 个不同的 key；恢复后请用 host.ui.clear_background_error 清除。", En: "In-memory only, up to 32 distinct keys per plugin; clear with host.ui.clear_background_error once resolved."},
		},
	},
	{
		Method:     "host.ui.set_theme_skin",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "应用或关闭已声明的主题皮肤。", En: "Activate or deactivate a declared theme skin."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "contributes.themes 中的主题 id；省略取第一项。", En: "Theme id from contributes.themes; defaults to the first entry."}},
			{Name: "enabled", Type: "boolean", Note: APIText{Zh: "true 启用、false 关闭；省略默认 true。", En: "true to activate, false to deactivate; defaults to true."}},
		},
		Returns: "{ id: string; enabled: boolean; skin_id?: string }",
		Notes: []APIText{
			{Zh: "ui:appearance 默认放行，无需声明；但必须先在 manifest contributes.themes 声明皮肤文件，只声明不调用不会生效。", En: "ui:appearance is default-allowed, but contributes.themes must be declared; declaring alone does not apply the skin."},
			{Zh: "全局单活互斥并持久化：启用本插件皮肤会自动关闭其他插件已启用的皮肤。", En: "Globally mutually exclusive and persisted: activating this skin deactivates any other plugin's skin."},
		},
		Example: `callHost("host.ui.set_theme_skin", { id: "ocean", enabled: true });`,
	},
	{
		Method:     "host.ui.theme_skin_state",
		Permission: "ui:appearance",
		Summary:    APIText{Zh: "查询本插件主题皮肤的当前启用与激活状态。", En: "Query the active state of this plugin's theme skin."},
		Returns:    "{ id: string; enabled: boolean; skin_id?: string; ui_version?: number }",
		Notes: []APIText{
			{Zh: "ui_version ≥ 1 支持与配色文件同名的 .ui.json，≥ 2 支持插件自带的矢量场景。旧版省略此字段。", En: "ui_version >= 1 supports a matching .ui.json beside the palette. Version 2 adds plugin-defined vector scenes. Older hosts omit this field."},
			{Zh: "ui:appearance 默认放行，无需在 manifest 声明；当其他插件接管全局皮肤时 enabled 返回 false。", En: "ui:appearance is default-allowed; enabled becomes false when another plugin owns the active skin."},
		},
	},
	{
		Method:  "host.ui.toast",
		Summary: APIText{Zh: "在窗口右上角弹出一条应用内提示横幅。", En: "Show an in-app notification banner in the top-right corner."},
		Params: []APIFieldSpec{
			{Name: "message", Type: "string", Required: true, Note: APIText{Zh: "最多 160 字符。", En: "At most 160 chars."}},
			{Name: "body", Type: "string", Note: APIText{Zh: "最多 1000 字符。", En: "At most 1000 chars."}},
			{Name: "tone", Type: `"info" | "success" | "warning" | "error"`, Note: APIText{Zh: "默认 info；warn/danger 自动归一化为 warning/error。", En: "Defaults to info; warn/danger normalize to warning/error."}},
			{Name: "icon", Type: "DuoIconSpec", Note: APIText{Zh: "自定义双色图标，传入后覆盖插件图标。", En: "Custom two-tone icon; overrides the plugin icon."}},
			{Name: "show_plugin_icon", Type: "boolean", Note: APIText{Zh: "未传 icon 时是否显示插件图标，默认 true。", En: "Whether to show the plugin icon when icon is omitted; defaults to true."}},
			{Name: "action", Type: "{ id: string; label: string; payload?: Record<string, unknown> }", Note: APIText{Zh: "id ≤ 64、label ≤ 24 且禁 Emoji、payload 为 JSON 对象且 ≤ 4 KiB；点击回调 plugin.action，surface 为 \"toast\"。", En: "id ≤ 64, label ≤ 24 without Emoji, payload is a JSON object ≤ 4 KiB; clicks invoke plugin.action with surface \"toast\"."}},
		},
		Returns: "{ ok: true; shown: boolean; queued: boolean }",
		Notes: []APIText{
			{Zh: "info/success 显示 4 秒，warning 6 秒，error 或带 action 时常驻。", En: "info/success last 4s, warning 6s, and error or actionable toasts stay open."},
			{Zh: "受 3-6-4-1-2 流控限制（同屏 ≤ 3、总队 ≤ 6、单插件 ≤ 4、单插件常驻 ≤ 1、总常驻 ≤ 2），被限流丢弃时 shown 与 queued 均为 false。", En: "Subject to 3-6-4-1-2 flow caps (3 visible, 6 queued, 4 per plugin, 1 persistent per plugin, 2 persistent total); dropped toasts return shown: false, queued: false."},
		},
		Example: `callHost("host.ui.toast", { message: "Sync complete", tone: "success" });`,
	},
	{
		Method:     "host.ui.toggle_panel",
		Permission: "ui:panels",
		Summary:    APIText{Zh: "原子切换右侧边栏插件面板并返回新的开关态。", En: "Atomically toggle a right-side plugin panel and return its new open state."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "须已在 manifest contributes.panels 声明。", En: "Must be declared in manifest contributes.panels."}},
		},
		Returns: "{ ok: true; open: boolean }",
		Notes: []APIText{
			{Zh: "ui:panels 默认放行，无需声明；但必须先在 manifest contributes.panels 声明该 id；调用前可检查 panel_toggle；无界面环境报 -32005。", En: "ui:panels is default-allowed, but id must be declared in contributes.panels; check panel_toggle in ui_capabilities; headless returns -32005."},
		},
	},
}
