package plugins

// Host method spec data, part 1 (storage, notes, notebooks, workspace, editor,
// fs, crypto, http, exec, scheduler, ai). Owned by the host-core lane.
// Shapes and checks: apiref.go. Params must match the Go decode struct of the
// method's case clause; `bun run docs:check` verifies coverage and fields.

var hostMethodSpecsCore = []HostMethodSpec{
	// -------------------------------------------------------------------------
	// storage
	{
		Method:     "host.storage.get",
		Permission: "storage",
		Summary:    APIText{Zh: "读取插件私有持久化存储的单个键或全量键值表。", En: "Read one key or the entire private persistent storage map."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Note: APIText{Zh: "键名；省略或传 \"\" 时返回全量存储对象。", En: "Key name; omit or pass \"\" to return all stored entries."}},
		},
		Returns: "{ value: unknown; found: boolean } | { data: Record<string, unknown> }",
		Notes: []APIText{
			{Zh: "storage 权限默认放行，无需在 manifest 中声明。", En: "The storage permission is default-allowed and need not be declared in manifest."},
			{Zh: "省略或传空 key 返回 { data }；传非空 key 返回 { value, found }（键不存在时 value 为 null）。", En: "Omitting key returns { data }; passing a non-empty key returns { value, found } (value is null when absent)."},
		},
		Example: `const cfg = callHost("host.storage.get", { key: "config" })?.value ?? {};`,
	},
	{
		Method:     "host.storage.set",
		Permission: "storage",
		Summary:    APIText{Zh: "写入或覆盖插件私有存储中的单个键。", En: "Write or overwrite a single key in private plugin storage."},
		Params: []APIFieldSpec{
			{Name: "key", Type: "string", Required: true, Note: APIText{Zh: "非空白键名。", En: "Non-blank key name."}},
			{Name: "value", Type: "unknown", Note: APIText{Zh: "任意可序列化 JSON 值；省略时写入 null。", En: "Any JSON-serializable value; stores null if omitted."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "storage 权限默认放行；数据保存在 data_dir/state.json，总大小上限 32 MiB（超限报 -32002）。", En: "storage is default-allowed; persisted to data_dir/state.json with a 32 MiB total cap (-32002 if exceeded)."},
			{Zh: "按原始 JSON 精度保存数值，不会丢失 64 位整数精度。", En: "Preserves raw JSON numeric precision (safe for 64-bit integers)."},
		},
		Example: `callHost("host.storage.set", { key: "config", value: { enabled: true } });`,
	},
	{
		Method:     "host.storage.set_many",
		Permission: "storage",
		Summary:    APIText{Zh: "一次原子写入 1–64 个插件私有存储键。", En: "Atomically write 1–64 keys in private plugin storage."},
		Params: []APIFieldSpec{
			{Name: "values", Type: "Record<string, unknown>", Required: true, Note: APIText{Zh: "1–64 个键值对，键名不能为空白字符串。", En: "1–64 key-value pairs; keys must not be blank."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "storage 权限默认放行；整批写入同一个 state.json，总上限 32 MiB（超限报 -32002）。", En: "storage is default-allowed; written atomically to state.json with a 32 MiB total cap (-32002 if exceeded)."},
		},
		Example: `callHost("host.storage.set_many", { values: { config: cfg, last_run: Date.now() } });`,
	},

	// -------------------------------------------------------------------------
	// notes & notebooks & workspace
	{
		Method:     "host.notes.active",
		Permission: "notes:read",
		Summary:    APIText{Zh: "获取当前活动标签的笔记本相对路径。", En: "Get the active tab's notebook-relative note path."},
		Returns:    "{ path: string }",
		Notes: []APIText{
			{Zh: "当前没有打开笔记时返回空字符串 \"\"。", En: "Returns \"\" when no note is currently active."},
		},
		Example: `const { path } = callHost("host.notes.active", {});`,
	},
	{
		Method:     "host.notebooks.list",
		Permission: "notes:read",
		Summary:    APIText{Zh: "列举已知笔记本的 ID、路径、根身份与激活状态。", En: "List known notebooks with IDs, paths, root identities, and active state."},
		Returns:    "{ notebooks: Array<{ id: string; path: string; name: string; active: boolean; previous_paths: string[]; identity_verified: boolean; root_identity?: string }> }",
		Notes: []APIText{
			{Zh: "root_identity 为 \"dev:ino\" 字符串（不可用时省略），可传给 host.notes.write/trash 的 expected_root_identity。", En: "root_identity (\"dev:ino\", omitted if unavailable) can be passed as expected_root_identity to write/trash calls."},
		},
		Example: `const { notebooks } = callHost("host.notebooks.list", {});`,
	},
	{
		Method:     "host.notebooks.data_dir",
		Permission: "notes:read",
		Summary:    APIText{Zh: "获取或创建指定笔记本在插件 data_dir 下的专属目录。", En: "Resolve or create a per-notebook data directory under plugin data_dir."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Note: APIText{Zh: "笔记本 ID（5 个选择器参数任传其一，优先级最高）。", En: "Notebook ID (highest priority among the 5 selector aliases)."}},
			{Name: "notebook_id", Type: "string", Note: APIText{Zh: "id 的兼容别名（第 2 优先级）。", En: "Alias for id (2nd priority)."}},
			{Name: "path", Type: "string", Note: APIText{Zh: "已注册笔记本绝对路径（第 3 优先级）。", En: "Registered notebook absolute path (3rd priority)."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "path 的兼容别名（第 4 优先级）。", En: "Alias for path (4th priority)."}},
			{Name: "notebook", Type: "string", Note: APIText{Zh: "笔记本 ID 或路径别名（第 5 优先级）。", En: "Notebook ID or path alias (5th priority)."}},
		},
		Returns: "{ id: string; path: string; previous_paths: string[]; identity_verified: boolean; root_identity?: string }",
		Notes: []APIText{
			{Zh: "所有选择器都省略时解析当前活动笔记本；无活动笔记本或选择器未注册报 -32003。", En: "Omitting all selectors targets the active notebook; returns -32003 if none is active or the selector is unregistered."},
			{Zh: "返回的 path 为 `<data_dir>/notebooks/<id>`，宿主会自动创建该目录。", En: "Creates and returns `<data_dir>/notebooks/<id>` automatically."},
		},
		Example: `const { path: nbDataDir } = callHost("host.notebooks.data_dir", {});`,
	},
	{
		Method:     "host.notes.list",
		Permission: "notes:read",
		Summary:    APIText{Zh: "列出已注册笔记本内全部可见 Markdown 笔记。", En: "List visible Markdown notes inside a registered notebook."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "已注册笔记本根目录绝对路径；省略为当前笔记本。", En: "Registered notebook root absolute path; defaults to current notebook."}},
		},
		Returns: "{ notes: Array<{ path: string; size: number; mod_time: string }> }",
		Notes: []APIText{
			{Zh: "自动跳过 . 开头的隐藏项及非普通文件；mod_time 为 RFC3339 UTC；传入未注册笔记本报 -32003。", En: "Skips dot-prefixed entries and non-regular files; mod_time is RFC3339 UTC; unregistered notebook_root returns -32003."},
		},
		Example: `const { notes } = callHost("host.notes.list", {});`,
	},
	{
		Method:     "host.notes.read",
		Permission: "notes:read",
		Summary:    APIText{Zh: "读取一篇 Markdown 笔记的正文和版本号。", En: "Read a Markdown note's content and revision."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "笔记本根目录；省略为当前笔记本。", En: "Notebook root; defaults to the current notebook."}},
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "相对笔记本根目录的可见 Markdown 路径。", En: "Visible Markdown path relative to the notebook root."}},
		},
		Returns: "{ path: string; content: string; revision: string }",
		Notes: []APIText{
			{Zh: "revision 是正文的 64 位小写 SHA-256，可传给 host.notes.write 防止覆盖别人的改动。", En: "revision is the 64-hex SHA-256 of the content; pass it to host.notes.write to avoid overwriting concurrent edits."},
			{Zh: "仅支持 ≤ 16 MiB 的合法 UTF-8 Markdown 文件；禁止 :、..、点开头段与符号链接。", En: "Supports valid UTF-8 Markdown files up to 16 MiB; rejects :, .., dot-prefixed segments, and symlinks."},
		},
		Example: `const { content } = callHost("host.notes.read", { path: "Inbox.md" });`,
	},
	{
		Method:     "host.notes.write",
		Permission: "notes:write",
		Summary:    APIText{Zh: "创建或更新笔记本内的 Markdown 笔记。", En: "Create or update a Markdown note in a notebook."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "笔记本根目录；省略为当前笔记本。", En: "Notebook root; defaults to the current notebook."}},
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "相对笔记本根目录的可见 Markdown 路径。", En: "Visible Markdown path relative to the notebook root."}},
			{Name: "content", Type: "string", Required: true, Note: APIText{Zh: "必填有效 UTF-8 字符串，上限 16 MiB；清空笔记传 \"\"（不可省略或传 null）。", En: "Required valid UTF-8 string, max 16 MiB; pass \"\" to clear (cannot omit or pass null)."}},
			{Name: "expected_revision", Type: "string", Note: APIText{Zh: "内容需要变更时核对 SHA-256 版本，传 \"\" 只允许新建。不匹配报 -32006。", En: "Checks the SHA-256 revision when content would change. Pass \"\" for creation only. Mismatches return -32006."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望的笔记本根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected notebook root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; changed: boolean }",
		Notes: []APIText{
			{Zh: "目标已是相同内容时，可能在核对 expected_revision 前返回 changed: false。只有 changed: true 才能记为本次修改或创建，供后续撤销。", En: "Identical content can return changed: false before expected_revision is checked. Record an edit or creation for undo only on changed: true."},
			{Zh: "不返回新 revision，连续写入同一笔记前必须重调 host.notes.read 获取最新 revision。", En: "Does not return a new revision; re-read with host.notes.read before chained writes."},
			{Zh: "编辑器有未保存修改或并发冲突报 -32006；超 16 MiB 或遇到符号链接报 -32004。", En: "Returns -32006 on dirty editor or revision conflict, and -32004 if size > 16 MiB or symlinks are encountered."},
		},
		Example: `callHost("host.notes.write", { path: doc.path, content: next, expected_revision: doc.revision });`,
	},
	{
		Method:     "host.notes.trash",
		Permission: "notes:write",
		Summary:    APIText{Zh: "按指定 revision 无弹窗将笔记本普通文件移入回收站。", En: "Move a regular notebook file to Trash without confirmation using expected_revision."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "笔记本根目录；省略为当前笔记本。", En: "Notebook root; defaults to the current notebook."}},
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "相对笔记本根目录的可见普通文件路径（支持附件等非 Markdown 文件）。", En: "Visible regular file path relative to notebook root (supports attachments too)."}},
			{Name: "expected_revision", Type: "string", Required: true, Note: APIText{Zh: "必填非空 SHA-256 校验值；不匹配报 -32006。", En: "Required non-empty SHA-256 digest; returns -32006 on mismatch."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望的笔记本根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected notebook root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; trashed: boolean }",
		Notes: []APIText{
			{Zh: "文件不存在时幂等返回 { ok: true, trashed: false }；因校验内容哈希，目标文件大小上限为 16 MiB。", En: "Returns { ok: true, trashed: false } idempotently if missing; target file size is capped at 16 MiB for revision hashing."},
		},
		Example: `callHost("host.notes.trash", { path: doc.path, expected_revision: doc.revision });`,
	},
	{
		Method:     "host.notes.rename",
		Permission: "notes:write",
		Summary:    APIText{Zh: "安全重命名或同笔记本内移动 Markdown 笔记，同步更新反链、随行附件与打开标签页。", En: "Safely rename or move a Markdown note within a notebook, updating backlinks, attached assets, and open tabs."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "笔记本根目录；省略为当前笔记本。", En: "Notebook root; defaults to the current notebook."}},
			{Name: "from_path", Type: "string", Required: true, Note: APIText{Zh: "源笔记相对笔记本根目录的可见 Markdown 路径。", En: "Source visible Markdown path relative to the notebook root."}},
			{Name: "to_path", Type: "string", Required: true, Note: APIText{Zh: "目标笔记相对笔记本根目录的可见 Markdown 路径。", En: "Destination visible Markdown path relative to the notebook root."}},
			{Name: "expected_revision", Type: "string", Note: APIText{Zh: "可选源笔记 SHA-256 校验值；不匹配报 -32006。", En: "Optional source note SHA-256 digest; returns -32006 on mismatch."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望的笔记本根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected notebook root \"dev:ino\" identity (-32008 on mismatch)."}},
			{Name: "update_backlinks", Type: "boolean", Note: APIText{Zh: "是否扫描同笔记本重写指向旧笔记的 Markdown 链接、HTML 链接与双链（默认 true）。", En: "Scan the notebook and rewrite Markdown, HTML, and wikilink backlinks to the moved note (default true)."}},
			{Name: "relocate_assets", Type: "boolean", Note: APIText{Zh: "跨目录移动时是否迁移随行静态附件并同步相对路径（默认 true）。", En: "Relocate local static assets and update relative links on cross-directory moves (default true)."}},
			{Name: "mkdir_parents", Type: "boolean", Note: APIText{Zh: "目标父目录不存在时是否自动创建（默认 false）。", En: "Create missing destination parent directories automatically (default false)."}},
		},
		Returns: "{ ok: true; changed: boolean; from_path: string; to_path: string; updated_backlinks: string[]; skipped_dirty_backlinks: string[]; relocated_assets: number }",
		Notes: []APIText{
			{Zh: "from_path 与 to_path 精确相等时无害返回 changed: false；仅改大小写（如 foo.md -> Foo.md）在大小写不敏感文件系统上安全生效，不会误报冲突。", En: "Returns changed: false idempotently when from_path equals to_path; case-only renames (e.g. foo.md -> Foo.md) succeed safely on case-insensitive filesystems."},
			{Zh: "目标已存在其他文件、源笔记在编辑器中有未保存改动、或 expected_revision 不匹配均报 -32006，绝不覆盖已有笔记。", En: "Returns -32006 if another file exists at to_path, the source note has unsaved editor edits, or expected_revision mismatches; never overwrites another note."},
			{Zh: "反链更新会跳过代码块、行内代码、HTML 注释和同名歧义裸双链；若引用笔记处于未保存脏态则不写盘并记入 skipped_dirty_backlinks。", En: "Backlink rewriting skips fenced/inline code, HTML comments, and ambiguous bare wikilinks; dirty referencing notes are left untouched and listed in skipped_dirty_backlinks."},
			{Zh: "成功后向其他订阅 events:note_saved 的插件发送 note.deleted、note.saved 及 note.renamed 事件（发起插件自身不收回声）。", En: "Emits note.deleted, note.saved, and note.renamed to other events:note_saved plugins (the caller does not receive its own echo)."},
		},
		Example: `callHost("host.notes.rename", { from_path: "Inbox.md", to_path: "archive/Inbox.md", mkdir_parents: true });`,
	},
	{
		Method:     "host.notes.open",
		Permission: "notes:read",
		Summary:    APIText{Zh: "在桌面编辑器中打开指定的 Markdown 笔记。", En: "Open a Markdown note inside the desktop editor."},
		Params: []APIFieldSpec{
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "笔记本根目录；省略为当前笔记本。", En: "Notebook root; defaults to the current notebook."}},
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "相对笔记本根目录的既有可见 Markdown 路径。", En: "Existing visible Markdown path relative to the notebook root."}},
		},
		Returns: "{ ok: true; path: string }",
		Notes: []APIText{
			{Zh: "仅支持 ≤ 16 MiB 的既有普通 Markdown 文件；无界面环境报 -32005。", En: "Only supports existing regular Markdown files up to 16 MiB; returns -32005 in headless mode."},
		},
		Example: `callHost("host.notes.open", { path: "welcome.md" });`,
	},
	{
		Method:     "host.workspace.open_file",
		Permission: "notes:read",
		Summary:    APIText{Zh: "在 Block 原生预览器、编辑器或文件查看器标签页中打开授权文件。", En: "Open an authorized file in Block's native preview, editor, or plugin file viewer tab."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "宿主机绝对路径，或相对 notebook_root 的路径。", En: "Host absolute path, or path relative to notebook_root."}},
			{Name: "notebook_root", Type: "string", Note: APIText{Zh: "仅 path 为相对路径时生效；省略为当前笔记本。", En: "Used only when path is relative; defaults to the current notebook."}},
			{Name: "new_tab", Type: "boolean", Note: APIText{Zh: "是否在新标签页中打开（默认 false）。", En: "Open in a new tab if true (defaults to false)."}},
		},
		Returns: "{ ok: true; path: string; new_tab: boolean }",
		Notes: []APIText{
			{Zh: "传相对路径或已注册笔记本内绝对路径需 notes:read；传笔记本外授权绝对路径需 system:fs（data_dir 受保护宿主文件被禁止）。", En: "Relative or in-notebook paths require notes:read; external granted paths require system:fs (protected data_dir files are blocked)."},
			{Zh: "覆盖 Markdown、原生 PDF、图片、音视频、源码与插件 file_viewers；无界面环境报 -32005。", En: "Supports Markdown, native PDF, media, code, and plugin file_viewers; returns -32005 in headless mode."},
		},
		Example: `callHost("host.workspace.open_file", { path: absPdfPath, new_tab: true });`,
	},

	// -------------------------------------------------------------------------
	// editor
	{
		Method:     "host.editor.selection",
		Permission: "editor:read",
		Summary:    APIText{Zh: "读取当前 Markdown 正文、源码或表格选区。", En: "Read the active selection in a note, source editor or grid."},
		Returns:    "{ kind: 'markdown' | 'source' | 'table'; note: string; text: string; has_focus: boolean; selection_token: string; read_only?: boolean; row?: number; column?: number; sheet?: string }",
		Notes: []APIText{
			{Zh: "检查 file_editor。源码返回所选原文。表格单格直接返回显示值，多格按显示顺序组成 TSV。活动单元格的 row、column 按文件顺序从 1 起算。工作簿另有 sheet。", En: "Check file_editor. Source selections are literal text. Grids return one displayed value verbatim or multiple cells as TSV in view order. Active row and column use one-based file order. Workbooks also return sheet."},
			{Zh: "异步改写前保存 selection_token，替换时作为 host.editor.insert 的 expected_selection 传回。没有令牌时只预览。", En: "Keep selection_token before asynchronous work and pass it as expected_selection to host.editor.insert. Preview only when missing."},
			{Zh: "editor:read 属于敏感权限须在 manifest 声明；编辑器不可用或无界面环境报 -32005。", En: "editor:read is a sensitive permission requiring manifest declaration; returns -32005 when no editor is available."},
		},
		Example: `const sel = callHost("host.editor.selection", {});`,
	},
	{
		Method:     "host.editor.insert",
		Permission: "editor:write",
		Summary:    APIText{Zh: "在笔记中插入原生块，或修改当前源码和表格选区。", En: "Insert native note blocks or edit the current source or table selection."},
		Params: []APIFieldSpec{
			{Name: "text", Type: "string", Required: true, Note: APIText{Zh: "必填字符串，上限 4 MiB。源码按原文写入，表格单格传字符串，多格传形状完全一致的 TSV。", En: "Required string up to 4 MiB. Pass literal source, one cell value or a TSV matching the selected grid."}},
			{Name: "expected_selection", Type: "string", Note: APIText{Zh: "使用上次读取的 selection_token。源码和表格必须有令牌，斜杠和文件右键命令可使用触发时绑定的令牌。目标变化报 -32006。", En: "Pass the previous selection_token. Source and grid edits require a token. Slash and file context menus can supply the original token automatically. Stale targets return -32006."}},
			{Name: "note", Type: "string", Note: APIText{Zh: "目标笔记相对路径；省略时默认指向触发当前命令的笔记。", En: "Target note relative path; defaults to the note targeted by the running command."}},
			{Name: "mode", Type: `"replace" | "insert"`, Note: APIText{Zh: "默认 \"replace\" 替换选区；\"insert\" 折叠到选区末尾插入。", En: "\"replace\" (default) replaces selection; \"insert\" collapses to selection end and inserts."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "插入后尝试保存。冲突报 -32006，目标不可用或活动笔记已改变报 -32004，无 UI 后端报 -32005。", En: "Attempts to save after editing. Conflict returns -32006, invalid or changed target -32004, missing UI backend -32005."},
			{Zh: "若命令上下文目标是文件夹且未显式传 note，不会回退到其他标签页，直接报 -32004。", En: "When a command targets a folder and note is omitted, it refuses to fall back to another tab (-32004)."},
		},
		Example: `const sel = callHost("host.editor.selection", {});
if (sel.text && sel.selection_token) {
  callHost("host.editor.insert", { note: sel.note, text: "Updated", mode: "replace", expected_selection: sel.selection_token });
}`,
	},

	// -------------------------------------------------------------------------
	// fs
	{
		Method:     "host.fs.list_grants",
		Permission: "system:fs",
		Summary:    APIText{Zh: "列举插件当前已授权目录、data_dir、downloads_dir 与可访问笔记本。", En: "List granted filesystem paths, data_dir, downloads_dir, and accessible notebooks."},
		Returns:    "{ grants: Array<{ path: string; is_dir: boolean; source?: string; granted_at?: string; read_only?: boolean; strict?: boolean }>; data_dir: string; downloads_dir: string; notebooks: Array<{ path: string; writable: boolean }> }",
		Notes: []APIText{
			{Zh: "notebooks 仅在同时持有 notes:read 或 notes:write 权限时填充（持 notes:write 时 writable 为 true）。", En: "notebooks is populated only when holding notes:read or notes:write (writable is true with notes:write)."},
		},
		Example: `const g = callHost("host.fs.list_grants", {});`,
	},
	{
		Method:     "host.fs.stat",
		Permission: "system:fs",
		Summary:    APIText{Zh: "查询授权路径的文件元数据、root_identity 与 iCloud 占位状态。", En: "Inspect metadata, root_identity, and iCloud placeholder status of a granted path."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "授权范围内的宿主机绝对路径。", En: "Host absolute path within authorized scope."}},
			{Name: "lstat", Type: "boolean", Note: APIText{Zh: "设为 true 时不跟随末尾符号链接（默认 false）。", En: "Set true to inspect the symlink itself without following (defaults to false)."}},
		},
		Returns: "{ exists: false; path: string } | { exists: true; path: string; name: string; is_dir: boolean; is_regular: boolean; is_symlink: boolean; size: number; mod_time: string; mod_time_ms: number; is_icloud_placeholder: boolean; root_identity?: string }",
		Notes: []APIText{
			{Zh: "目标不存在时不报错，返回 { exists: false, path }；目标为目录时额外返回 root_identity（\"dev:ino\"）。", En: "Missing targets return { exists: false, path } without error; directories also include root_identity (\"dev:ino\")."},
		},
		Example: `const st = callHost("host.fs.stat", { path: absPath });`,
	},
	{
		Method:     "host.fs.list",
		Permission: "system:fs",
		Summary:    APIText{Zh: "列出授权目录内的文件与子目录（支持递归与游标分页）。", En: "List files and subdirectories in a granted directory with recursion and cursor pagination."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "授权目录的宿主机绝对路径（单文件授权报 -32602）。", En: "Host absolute path to a granted directory (-32602 for file grants)."}},
			{Name: "recursive", Type: "boolean", Note: APIText{Zh: "是否递归遍历子目录（默认 false）。", En: "Walk subdirectories recursively (defaults to false)."}},
			{Name: "cursor", Type: "string", Note: APIText{Zh: "分页游标：传上次返回的 next_cursor 数字下标或路径起点。", En: "Pagination cursor: previous next_cursor index or starting path."}},
			{Name: "limit", Type: "number", Note: APIText{Zh: "单页条数（>= 0）；0 或省略表示返回全量。", En: "Page size (>= 0); 0 or omitted returns all entries."}},
		},
		Returns: "{ path: string; entries: Array<{ exists: true; path: string; name: string; is_dir: boolean; is_regular: boolean; is_symlink: boolean; size: number; mod_time: string; mod_time_ms: number; is_icloud_placeholder: boolean; rel_path?: string }>; total: number; truncated: boolean; has_more: boolean; next_cursor: string }",
		Notes: []APIText{
			{Zh: "结果按 path 升序排列；recursive: true 时每项附带相对目录路径 rel_path（\"/\" 分隔）。", En: "Sorted ascending by path; recursive: true adds slash-separated rel_path to each entry."},
			{Zh: "与 host.notes.list 不同，本方法不会跳过 .git 等点开头目录和符号链接（is_symlink: true）；扫描笔记本附件时须自行过滤。", En: "Unlike host.notes.list, this includes dot-prefixed entries (such as .git) and symlinks (is_symlink: true); filter them when scanning notebooks."},
		},
		Example: `const page = callHost("host.fs.list", { path: dir, recursive: true, limit: 200 });`,
	},
	{
		Method:     "host.fs.read",
		Permission: "system:fs",
		Summary:    APIText{Zh: "读取授权普通文件的内容（支持 UTF-8/Base64 与 offset/length 分片）。", En: "Read an authorized regular file as UTF-8 or Base64 with optional offset/length chunking."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "授权可读普通文件的宿主机绝对路径。", En: "Host absolute path to a readable granted regular file."}},
			{Name: "encoding", Type: `"utf8" | "base64"`, Note: APIText{Zh: "默认 \"utf8\"；二进制文件须传 \"base64\"。", En: "Defaults to \"utf8\"; pass \"base64\" for binary files."}},
			{Name: "max_bytes", Type: "number", Note: APIText{Zh: "上限保护（>= 0）；未传 offset/length 且文件超过此值报 -32004。", En: "Size guard (>= 0); errors -32004 if file exceeds this without offset/length."}},
			{Name: "offset", Type: "number", Note: APIText{Zh: "起始字节偏移（>= 0）。", En: "Start byte offset (>= 0)."}},
			{Name: "length", Type: "number", Note: APIText{Zh: "本次读取字节长度（>= 0）。", En: "Chunk length in bytes (>= 0)."}},
		},
		Returns: `{ path: string; encoding: "utf8"; content: string; size: number; offset: number; total_size: number; eof: boolean } | { path: string; encoding: "base64"; content_base64: string; size: number; offset: number; total_size: number; eof: boolean }`,
		Notes: []APIText{
			{Zh: "单次 RPC 负载上限为 UTF-8 96 MiB / Base64 72 MiB；大文件请用 offset/length 分块或用 host.fs.create_asset_url。", En: "Single-RPC payload limits are 96 MiB (UTF-8) and 72 MiB (Base64); chunk with offset/length or use host.fs.create_asset_url for large files."},
			{Zh: "encoding 为 \"utf8\" 时若内容含非法 UTF-8 字节会报 -32004。", En: "Returns -32004 if encoding is \"utf8\" and bytes are not valid UTF-8."},
		},
		Example: `const chunk = callHost("host.fs.read", { path: absPath, encoding: "base64", offset: 0, length: 65536 });`,
	},
	{
		Method:     "host.fs.write",
		Permission: "system:fs",
		Summary:    APIText{Zh: "向授权路径写入文本或二进制数据（支持原子替换、偏移覆盖与追加）。", En: "Write UTF-8 or Base64 data to a granted path with atomic, offset, or append modes."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "可写授权范围内的宿主机绝对路径（不能覆盖授权根目录本身）。", En: "Host absolute path inside a writable grant (cannot overwrite the grant root itself)."}},
			{Name: "content", Type: "string", Note: APIText{Zh: "UTF-8 文本；与 content_base64 必须且只能传其一。", En: "UTF-8 text; provide exactly one of content or content_base64."}},
			{Name: "content_base64", Type: "string", Note: APIText{Zh: "Base64 数据；与 content 必须且只能传其一。", En: "Base64 data; provide exactly one of content or content_base64."}},
			{Name: "atomic", Type: "boolean", Note: APIText{Zh: "通过临时文件原子替换（仅目录授权有效，默认 false）；不可与 append/offset 同用。", En: "Atomic write via temp file (dir grants only, default false); cannot combine with append or offset."}},
			{Name: "append", Type: "boolean", Note: APIText{Zh: "追加到末尾（默认 false）；不可与 offset/atomic 同用。", En: "Append to end (default false); cannot combine with offset or atomic."}},
			{Name: "offset", Type: "number", Note: APIText{Zh: "从指定字节偏移（>= 0）覆盖写入；不可与 append/atomic 同用。", En: "Write at byte offset (>= 0); cannot combine with append or atomic."}},
			{Name: "mkdir_parents", Type: "boolean", Note: APIText{Zh: "自动创建缺失父目录（仅目录授权有效，默认 false）。", En: "Create missing parent directories (dir grants only, default false)."}},
			{Name: "expected_root", Type: "string", Note: APIText{Zh: "期望授权目录根路径；传入时必须同时传 expected_root_identity。", En: "Expected directory grant root; requires expected_root_identity when set."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望目录根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; path: string; size: number; total_size: number }",
		Notes: []APIText{
			{Zh: "禁止修改 data_dir 下的 granted-paths.json、scheduler.json、state.json（报 -32001）。", En: "Protected host files in data_dir (granted-paths.json, scheduler.json, state.json) cannot be modified (-32001)."},
		},
		Example: `callHost("host.fs.write", { path: outPath, content: "hello\n", append: true, mkdir_parents: true });`,
	},
	{
		Method:     "host.fs.create_asset_url",
		Permission: "system:fs",
		Summary:    APIText{Zh: "为舞台或查看器 WebView 签发同源零拷贝 Range 流式 URL。", En: "Mint a plugin-scoped same-origin Range stream URL for zero-copy WebView loading."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "授权可读普通非符号链接文件的宿主机绝对路径。", En: "Host absolute path to a readable granted regular non-symlink file."}},
			{Name: "mime_type", Type: "string", Note: APIText{Zh: "自定义 Content-Type（≤ 128 字符，无 CR/LF/NUL）；省略时按后缀推断。", En: "Custom Content-Type (≤ 128 chars, no CR/LF/NUL); inferred from extension if omitted."}},
		},
		Returns: "{ ok: true; url: string; path: string; name: string; size: number; mime_type: string }",
		Notes: []APIText{
			{Zh: "返回 `/__asset/<token>/<escaped-name>`，支持 HTTP Range 且无 Content-Disposition: attachment；每插件池上限 256 个（FIFO），停用/卸载自动吊销。", En: "Returns `/__asset/<token>/<escaped-name>` with HTTP Range support (no Content-Disposition: attachment); capped at 256 tokens per plugin (FIFO) and revoked on stop/unload."},
			{Zh: "禁止为 data_dir 下受保护宿主文件签发链接（-32001）；无资产服务环境报 -32005。", En: "Protected host files in data_dir are blocked (-32001); returns -32005 if asset streaming is unavailable."},
		},
		Example: `const { url } = callHost("host.fs.create_asset_url", { path: pdfAbsPath });`,
	},
	{
		Method:     "host.fs.save_download",
		Permission: "system:fs",
		Summary:    APIText{Zh: "把文本、Base64 或授权文件保存到 downloads_dir，重名自动编号。", En: "Save text, Base64, or a granted file to downloads_dir with automatic deduplication."},
		Params: []APIFieldSpec{
			{Name: "filename", Type: "string", Note: APIText{Zh: "相对 downloads_dir 的文件名或子路径（≤ 512 字节，禁 \\/:/./../点开头段）；与 name 二选一必填。", En: "Relative filename/subpath under downloads_dir (≤ 512 bytes, no \\, :, ., .., or dot-segments); filename or name required."}},
			{Name: "name", Type: "string", Note: APIText{Zh: "filename 的兼容别名（仅 filename 为空时生效）。", En: "Alias for filename (used only when filename is empty)."}},
			{Name: "content", Type: "string", Note: APIText{Zh: "UTF-8 文本；与 content_base64、from_path 三选一必填。", En: "UTF-8 text; provide exactly one of content, content_base64, or from_path."}},
			{Name: "content_base64", Type: "string", Note: APIText{Zh: "Base64 内容；与 content、from_path 三选一必填。", En: "Base64 data; provide exactly one of content, content_base64, or from_path."}},
			{Name: "from_path", Type: "string", Note: APIText{Zh: "授权可读普通文件的宿主机绝对路径（宿主机直拷）；与 content、content_base64 三选一必填。", En: "Host absolute path to a readable granted regular file (host-side copy); one of the three sources."}},
			{Name: "reveal", Type: "boolean", Note: APIText{Zh: "保存后是否在文件管理器中高亮定位（为 true 时须额外声明 system:open 权限）。", En: "Reveal saved file in file manager (true also requires system:open permission)."}},
		},
		Returns: "{ ok: true; path: string; name: string; size: number; revealed: boolean }",
		Notes: []APIText{
			{Zh: "重名时自动加 \" 2\"、\" 3\" 后缀（最多尝试 9999 次）绝不覆盖；from_path 不经 Wasm 内存。", En: "Appends \" 2\", \" 3\"... on collision (up to 9999 attempts) without overwriting; from_path streams on host bypassing Wasm."},
			{Zh: "传 reveal: true 但未声明 system:open 报 -32001；非交互或未聚焦时 revealed 为 false。", En: "Passing reveal: true without system:open returns -32001; revealed is false if unfocused or non-interactive."},
		},
		Example: `callHost("host.fs.save_download", { filename: "summary.md", content: md, reveal: true });`,
	},
	{
		Method:     "host.fs.mkdir",
		Permission: "system:fs",
		Summary:    APIText{Zh: "在可写目录授权范围内创建目录。", En: "Create a directory inside a writable directory grant."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "要创建的目录宿主机绝对路径。", En: "Host absolute path of the directory to create."}},
			{Name: "recursive", Type: "boolean", Note: APIText{Zh: "为 true 时递归创建父目录（默认 false）。", En: "Create missing parent directories if true (default false)."}},
			{Name: "parents", Type: "boolean", Note: APIText{Zh: "recursive 的兼容别名（任一为 true 即递归创建）。", En: "Alias for recursive (creates parents if either is true)."}},
		},
		Returns: "{ ok: true; path: string }",
		Notes: []APIText{
			{Zh: "单文件授权报 -32602；若 path 本身就是授权根目录则直接返回 { ok: true, path }。", En: "Returns -32602 on single-file grants; returns { ok: true, path } idempotently if path is the grant root."},
		},
		Example: `callHost("host.fs.mkdir", { path: exportDir, recursive: true });`,
	},
	{
		Method:     "host.fs.delete",
		Permission: "system:fs",
		Summary:    APIText{Zh: "删除授权范围内的文件或目录。", En: "Delete a file or directory within an authorized writable scope."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "目标文件或目录的宿主机绝对路径（禁删授权根目录本身）。", En: "Host absolute path to delete (cannot delete an authorized root itself)."}},
			{Name: "recursive", Type: "boolean", Note: APIText{Zh: "为 true 时递归删除非空目录（默认 false）。", En: "Recursively delete non-empty directories if true (default false)."}},
			{Name: "expected_root", Type: "string", Note: APIText{Zh: "期望授权目录根路径；传入时必须同时传 expected_root_identity。", En: "Expected directory grant root; requires expected_root_identity when set."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望目录根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; path: string }",
		Notes: []APIText{
			{Zh: "删除插件 data_dir 内文件建议优先用 host.fs.delete_data；禁止删除授权根目录或受保护宿主文件（-32001）。", En: "Prefer host.fs.delete_data inside data_dir; grant roots and protected host files cannot be deleted (-32001)."},
		},
		Example: `callHost("host.fs.delete", { path: tmpFile });`,
	},
	{
		Method:     "host.fs.delete_data",
		Permission: "system:fs",
		Summary:    APIText{Zh: "不跟随符号链接地安全删除插件 data_dir 内的文件或目录。", En: "Safely delete files or directories strictly under plugin data_dir without following symlinks."},
		Params: []APIFieldSpec{
			{Name: "path", Type: "string", Required: true, Note: APIText{Zh: "插件 data_dir 内的宿主机绝对路径（禁含 .. 及 data_dir 本身）。", En: "Host absolute path inside plugin data_dir (no .., cannot be data_dir itself)."}},
			{Name: "recursive", Type: "boolean", Note: APIText{Zh: "为 true 时递归删除目录树（深度上限 64 层，默认 false）。", En: "Recursively delete subdirectories (max depth 64, default false)."}},
		},
		Returns: "{ ok: true; deleted: boolean; path: string }",
		Notes: []APIText{
			{Zh: "沿启动时打开的 data_dir 句柄逐级校验并拒绝符号链接/junction（-32004）与受保护宿主文件（-32001）。", En: "Traverses the startup data_dir os.Root handle, rejecting symlinks/junctions (-32004) and protected host files (-32001)."},
			{Zh: "目标不存在时幂等返回 { ok: true, deleted: false, path }。", En: "Returns { ok: true, deleted: false, path } idempotently when absent."},
		},
		Example: `callHost("host.fs.delete_data", { path: cacheDir, recursive: true });`,
	},
	{
		Method:     "host.fs.rename",
		Permission: "system:fs",
		Summary:    APIText{Zh: "在可写目录授权范围内重命名或移动文件与目录。", En: "Rename or move a file or directory within writable directory grants."},
		Params: []APIFieldSpec{
			{Name: "from", Type: "string", Required: true, Note: APIText{Zh: "源路径（须在可写目录授权内，不能是根目录本身）。", En: "Source absolute path inside a writable directory grant (not the root itself)."}},
			{Name: "to", Type: "string", Required: true, Note: APIText{Zh: "目标路径（须在可写目录授权内，不能是根目录本身）。", En: "Destination absolute path inside a writable directory grant (not the root itself)."}},
			{Name: "overwrite", Type: "boolean", Note: APIText{Zh: "是否覆盖已存在目标（默认 false，存在时报 -32004）。", En: "Overwrite existing destination (default false; returns -32004 if it exists)."}},
			{Name: "mkdir_parents", Type: "boolean", Note: APIText{Zh: "是否自动创建缺失的目标父目录（默认 false）。", En: "Create missing destination parent directories (default false)."}},
			{Name: "expected_root", Type: "string", Note: APIText{Zh: "期望目标授权目录根路径；传入时必须同时传 expected_root_identity。", En: "Expected destination directory grant root; requires expected_root_identity when set."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望目标目录根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected destination root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; from: string; to: string }",
		Notes: []APIText{
			{Zh: "两端都必须位于目录授权内（单文件授权报 -32602）；跨授权根移动仅支持普通非符号链接文件（流式复制后删源）。", En: "Both paths must be inside directory grants (-32602 for file grants); cross-root moves only support regular non-symlink files (copy + remove)."},
			{Zh: "直接重命名笔记本内 .md 笔记会绕过脏编辑器校验、反链更新和打开标签追踪；改名或移动笔记请改用 host.notes.rename。", En: "Renaming Markdown notes inside a notebook directly bypasses dirty-editor guards, backlink updates, and open-tab tracking; use host.notes.rename instead."},
		},
		Example: `callHost("host.fs.rename", { from: oldPath, to: newPath, overwrite: true });`,
	},
	{
		Method:     "host.fs.copy",
		Permission: "system:fs",
		Summary:    APIText{Zh: "宿主机流式原子复制普通文件（不经过 Wasm 内存）。", En: "Host-side streaming atomic copy of a regular file bypassing Wasm memory."},
		Params: []APIFieldSpec{
			{Name: "from", Type: "string", Required: true, Note: APIText{Zh: "源普通非符号链接文件的宿主机绝对路径（可读授权即可）。", En: "Source absolute path to a regular non-symlink file in a readable grant."}},
			{Name: "to", Type: "string", Required: true, Note: APIText{Zh: "目标路径（须在可写目录授权内，且不能等于 from）。", En: "Destination absolute path in a writable directory grant (must differ from from)."}},
			{Name: "overwrite", Type: "boolean", Note: APIText{Zh: "是否覆盖已存在的目标普通文件（默认 false）。", En: "Overwrite an existing regular destination file (default false)."}},
			{Name: "mkdir_parents", Type: "boolean", Note: APIText{Zh: "是否自动创建缺失的目标父目录（默认 false）。", En: "Create missing destination parent directories (default false)."}},
			{Name: "expected_root", Type: "string", Note: APIText{Zh: "期望目标授权目录根路径；传入时必须同时传 expected_root_identity。", En: "Expected destination directory grant root; requires expected_root_identity when set."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望目标目录根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected destination root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; from: string; to: string; size: number }",
		Notes: []APIText{
			{Zh: "仅支持普通非符号链接文件，不支持复制目录；通过临时文件写后原子重命名落地。", En: "Supports regular non-symlink files only (not directories); writes via temp file and atomic rename."},
		},
		Example: `callHost("host.fs.copy", { from: srcPath, to: dstPath, overwrite: true });`,
	},
	{
		Method:     "host.fs.atomic_swap",
		Permission: "system:fs",
		Summary:    APIText{Zh: "交换同一目录下两个授权文件的内容。", En: "Swap two granted files in the same directory."},
		Params: []APIFieldSpec{
			{Name: "path_a", Type: "string", Required: true, Note: APIText{Zh: "第一个文件的宿主机绝对路径。", En: "Host absolute path to the first file."}},
			{Name: "path_b", Type: "string", Required: true, Note: APIText{Zh: "第二个文件的宿主机绝对路径（须与 path_a 同目录且不同）。", En: "Host absolute path to the second file (same directory as path_a, different path)."}},
			{Name: "expected_root", Type: "string", Note: APIText{Zh: "期望授权目录根路径；传入时必须同时传 expected_root_identity。", En: "Expected directory grant root; requires expected_root_identity when set."}},
			{Name: "expected_root_identity", Type: "string", Note: APIText{Zh: "期望目录根 \"dev:ino\" 标识；不匹配报 -32008。", En: "Expected root \"dev:ino\" identity (-32008 on mismatch)."}},
		},
		Returns: "{ ok: true; atomic: boolean; path_a: string; path_b: string }",
		Notes: []APIText{
			{Zh: "macOS 用 renameatx_np、Linux 用 renameat2 原生原子交换（atomic: true）；不支持时退化为三步临时文件重命名（atomic: false）。", En: "Uses native renameatx_np (macOS) / renameat2 (Linux) with atomic: true, falling back to a 3-step temp rename (atomic: false) when unsupported."},
		},
		Example: `callHost("host.fs.atomic_swap", { path_a: fileA, path_b: fileB });`,
	},

	// -------------------------------------------------------------------------
	// crypto
	{
		Method:  "host.crypto.hash",
		Summary: APIText{Zh: "计算文本、Base64 或授权文件的 SHA/MD5 哈希摘要。", En: "Compute SHA-1, SHA-256, SHA-512, or MD5 hash of text, Base64, or a granted file."},
		Params: []APIFieldSpec{
			{Name: "algorithm", Type: `"sha1" | "sha256" | "sha512" | "md5"`, Required: true, Note: APIText{Zh: "哈希算法（大小写不敏感）。", En: "Hash algorithm (case-insensitive)."}},
			{Name: "text", Type: "string", Note: APIText{Zh: "UTF-8 文本；与 base64、file_path 三选一必填。", En: "UTF-8 text; provide exactly one of text, base64, or file_path."}},
			{Name: "base64", Type: "string", Note: APIText{Zh: "Base64 数据；与 text、file_path 三选一必填。", En: "Base64 bytes; provide exactly one of text, base64, or file_path."}},
			{Name: "file_path", Type: "string", Note: APIText{Zh: "授权可读普通文件绝对路径（传此项须具备 system:fs）；与 text、base64 三选一必填。", En: "Host absolute path to a readable granted regular file (requires system:fs); one of the three inputs."}},
		},
		Returns: `{ algorithm: "sha1" | "sha256" | "sha512" | "md5"; hex: string; base64: string; size: number }`,
		Notes: []APIText{
			{Zh: "传 text 或 base64 时免权限；传 file_path 时在宿主机流式计算（不占 Wasm 内存），但须声明 system:fs。", En: "No permission needed for text or base64; file_path hashes on host without buffering in Wasm, but requires system:fs."},
		},
		Example: `const { hex } = callHost("host.crypto.hash", { algorithm: "sha256", text: "abc" });`,
	},
	{
		Method:  "host.crypto.hmac",
		Summary: APIText{Zh: "计算 SHA-1 / SHA-256 / SHA-512 HMAC 签名。", En: "Compute a SHA-1, SHA-256, or SHA-512 HMAC signature."},
		Params: []APIFieldSpec{
			{Name: "algorithm", Type: `"sha1" | "sha256" | "sha512"`, Required: true, Note: APIText{Zh: "不支持 md5；大小写不敏感。", En: "Does not support md5; case-insensitive."}},
			{Name: "key_text", Type: "string", Note: APIText{Zh: "UTF-8 密钥；与 key_base64 二选一必填。", En: "UTF-8 key; provide exactly one of key_text or key_base64."}},
			{Name: "key_base64", Type: "string", Note: APIText{Zh: "Base64 密钥；与 key_text 二选一必填。", En: "Base64 key; provide exactly one of key_text or key_base64."}},
			{Name: "data_text", Type: "string", Note: APIText{Zh: "UTF-8 消息；与 data_base64 二选一必填。", En: "UTF-8 message; provide exactly one of data_text or data_base64."}},
			{Name: "data_base64", Type: "string", Note: APIText{Zh: "Base64 消息；与 data_text 二选一必填。", En: "Base64 message; provide exactly one of data_text or data_base64."}},
		},
		Returns: `{ algorithm: "sha1" | "sha256" | "sha512"; hex: string; base64: string }`,
		Notes: []APIText{
			{Zh: "免权限；密钥与消息各自必须且只能提供一种编码，且不支持 md5。", En: "No permission required; provide exactly one key encoding and one data encoding; md5 is unsupported."},
		},
		Example: `const { hex } = callHost("host.crypto.hmac", { algorithm: "sha256", key_text: k, data_text: msg });`,
	},
	{
		Method:  "host.crypto.random_bytes",
		Summary: APIText{Zh: "使用系统安全随机源生成指定长度的随机字节。", En: "Generate cryptographically secure random bytes using the host CSPRNG."},
		Params: []APIFieldSpec{
			{Name: "length", Type: "number", Required: true, Note: APIText{Zh: "字节数，范围 1–4096。", En: "Number of random bytes (1–4096)."}},
		},
		Returns: `{ base64: string; hex: string; length: number }`,
		Notes: []APIText{
			{Zh: "免权限；由宿主机 crypto/rand 生成，适合密钥、盐值与随机令牌。", En: "No permission required; backed by host crypto/rand for keys, salts, and tokens."},
		},
		Example: `const { base64: key } = callHost("host.crypto.random_bytes", { length: 32 });`,
	},
	{
		Method:  "host.crypto.random_uuid",
		Summary: APIText{Zh: "生成随机 RFC 4122 v4 UUID。", En: "Generate a random RFC 4122 version 4 UUID."},
		Returns: `{ uuid: string }`,
		Notes: []APIText{
			{Zh: "免权限；格式为小写 36 字符 UUID v4（如 xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx）。", En: "No permission required; returns a lowercase 36-character RFC 4122 v4 UUID."},
		},
		Example: `const { uuid } = callHost("host.crypto.random_uuid", {});`,
	},
	{
		Method:  "host.crypto.derive_key",
		Summary: APIText{Zh: "使用 PBKDF2-SHA256 或 HKDF-SHA256 派生对称密钥。", En: "Derive a symmetric key with PBKDF2-SHA256 or HKDF-SHA256."},
		Params: []APIFieldSpec{
			{Name: "algorithm", Type: `"pbkdf2-sha256" | "hkdf-sha256"`, Required: true, Note: APIText{Zh: "派生算法（大小写不敏感）。", En: "Key derivation algorithm (case-insensitive)."}},
			{Name: "password", Type: "string", Note: APIText{Zh: "口令明文；与 key_text、key_base64 三选一必填。", En: "Password string; provide exactly one of password, key_text, or key_base64."}},
			{Name: "key_text", Type: "string", Note: APIText{Zh: "UTF-8 输入密钥；与 password、key_base64 三选一必填。", En: "UTF-8 input key; provide exactly one of password, key_text, or key_base64."}},
			{Name: "key_base64", Type: "string", Note: APIText{Zh: "Base64 输入密钥；与 password、key_text 三选一必填。", En: "Base64 input key; provide exactly one of password, key_text, or key_base64."}},
			{Name: "salt_base64", Type: "string", Note: APIText{Zh: "可选 Base64 盐值；省略时宿主自动生成 16 字节随机盐并返回。", En: "Optional Base64 salt; omitted generates a fresh 16-byte random salt."}},
			{Name: "info_text", Type: "string", Note: APIText{Zh: "仅 hkdf-sha256 可选，UTF-8 上下文信息（与 info_base64 互斥）。", En: "Optional UTF-8 context info for hkdf-sha256 only (exclusive with info_base64)."}},
			{Name: "info_base64", Type: "string", Note: APIText{Zh: "仅 hkdf-sha256 可选，Base64 上下文信息（与 info_text 互斥）。", En: "Optional Base64 context info for hkdf-sha256 only (exclusive with info_text)."}},
			{Name: "iterations", Type: "number", Note: APIText{Zh: "仅 pbkdf2-sha256 可选，迭代次数 10000–600000，默认 210000。", En: "Optional PBKDF2 iteration count (10000–600000, default 210000); invalid for hkdf-sha256."}},
			{Name: "length", Type: "number", Note: APIText{Zh: "输出密钥字节数 16–64，默认 32。", En: "Output key length in bytes (16–64, default 32)."}},
		},
		Returns: `{ algorithm: "pbkdf2-sha256" | "hkdf-sha256"; key_base64: string; key_hex: string; salt_base64: string; iterations?: number; length: number }`,
		Notes: []APIText{
			{Zh: "免权限；pbkdf2-sha256 不允许空盐，iterations 仅在 pbkdf2-sha256 时返回。", En: "No permission required; pbkdf2-sha256 rejects empty salts and returns iterations."},
		},
		Example: `const k = callHost("host.crypto.derive_key", { algorithm: "pbkdf2-sha256", password: "secret", length: 32 });`,
	},
	{
		Method:  "host.crypto.encrypt",
		Summary: APIText{Zh: "使用 AES-256-GCM 认证加密明文（随机 nonce 由宿主强制生成）。", En: "Encrypt data with authenticated AES-256-GCM using a host-generated random nonce."},
		Params: []APIFieldSpec{
			{Name: "algorithm", Type: `"aes-256-gcm"`, Note: APIText{Zh: "仅支持 \"aes-256-gcm\"（省略默认）。", En: "Only \"aes-256-gcm\" is supported (default if omitted)."}},
			{Name: "plaintext_text", Type: "string", Note: APIText{Zh: "UTF-8 明文（≤ 16 MiB）；与 plaintext_base64 二选一必填。", En: "UTF-8 plaintext (<= 16 MiB); provide exactly one of plaintext_text or plaintext_base64."}},
			{Name: "plaintext_base64", Type: "string", Note: APIText{Zh: "Base64 明文（解码后 ≤ 16 MiB）；与 plaintext_text 二选一必填。", En: "Base64 plaintext (<= 16 MiB decoded); provide exactly one of plaintext_text or plaintext_base64."}},
			{Name: "key_base64", Type: "string", Note: APIText{Zh: "严格 32 字节 Base64 密钥；与 password 二选一必填。", En: "Exact 32-byte Base64 key; provide exactly one of key_base64 or password."}},
			{Name: "password", Type: "string", Note: APIText{Zh: "非空口令（宿主自动生成 16 字节随机盐并经 PBKDF2-SHA256 派生）；与 key_base64 二选一必填。", En: "Non-empty password (host generates fresh 16-byte salt and derives via PBKDF2-SHA256); exclusive with key_base64."}},
			{Name: "iterations", Type: "number", Note: APIText{Zh: "仅 password 模式可选，PBKDF2 轮数 10000–600000，默认 210000。", En: "Optional PBKDF2 iterations for password mode (10000–600000, default 210000)."}},
			{Name: "aad_text", Type: "string", Note: APIText{Zh: "可选 UTF-8 附加认证数据（≤ 64 KiB，与 aad_base64 互斥）。", En: "Optional UTF-8 additional authenticated data (<= 64 KiB, exclusive with aad_base64)."}},
			{Name: "aad_base64", Type: "string", Note: APIText{Zh: "可选 Base64 附加认证数据（≤ 64 KiB，与 aad_text 互斥）。", En: "Optional Base64 additional authenticated data (<= 64 KiB, exclusive with aad_text)."}},
		},
		Returns: `{ algorithm: "aes-256-gcm"; ciphertext_base64: string; nonce_base64: string; kdf?: "pbkdf2-sha256"; salt_base64?: string; iterations?: number }`,
		Notes: []APIText{
			{Zh: "免权限；绝不接受外部传入 nonce/iv，每次调用都由宿主机 crypto/rand 生成全新 12 字节 nonce；禁止 ECB/CBC 等不安全模式。", En: "No permission required; rejects caller-supplied nonce/iv and always generates a fresh 12-byte random nonce on host; insecure ECB/CBC modes are forbidden."},
		},
		Example: `const enc = callHost("host.crypto.encrypt", { plaintext_text: "hello", password: "pass" });`,
	},
	{
		Method:  "host.crypto.decrypt",
		Summary: APIText{Zh: "使用 AES-256-GCM 解密并校验认证标签。", En: "Decrypt and authenticate AES-256-GCM ciphertext."},
		Params: []APIFieldSpec{
			{Name: "algorithm", Type: `"aes-256-gcm"`, Note: APIText{Zh: "仅支持 \"aes-256-gcm\"（省略默认）。", En: "Only \"aes-256-gcm\" is supported (default if omitted)."}},
			{Name: "ciphertext_base64", Type: "string", Required: true, Note: APIText{Zh: "含 16 字节 GCM 标签的 Base64 密文。", En: "Base64 ciphertext including the 16-byte GCM authentication tag."}},
			{Name: "nonce_base64", Type: "string", Required: true, Note: APIText{Zh: "严格 12 字节的 Base64 nonce。", En: "Exact 12-byte Base64 nonce returned by host.crypto.encrypt."}},
			{Name: "key_base64", Type: "string", Note: APIText{Zh: "严格 32 字节 Base64 密钥；与 password 二选一必填。", En: "Exact 32-byte Base64 key; provide exactly one of key_base64 or password."}},
			{Name: "password", Type: "string", Note: APIText{Zh: "非空口令（须配合 salt_base64 与 iterations）；与 key_base64 二选一必填。", En: "Non-empty password (requires salt_base64 and iterations); exclusive with key_base64."}},
			{Name: "salt_base64", Type: "string", Note: APIText{Zh: "password 模式必填，加密时返回的 Base64 盐值。", En: "Required with password: Base64 salt returned by host.crypto.encrypt."}},
			{Name: "iterations", Type: "number", Note: APIText{Zh: "password 模式必填，PBKDF2 轮数 10000–600000。", En: "Required with password: PBKDF2 iteration count (10000–600000)."}},
			{Name: "aad_text", Type: "string", Note: APIText{Zh: "可选 UTF-8 附加认证数据（须与加密一致，与 aad_base64 互斥）。", En: "Optional UTF-8 AAD matching encryption (exclusive with aad_base64)."}},
			{Name: "aad_base64", Type: "string", Note: APIText{Zh: "可选 Base64 附加认证数据（须与加密一致，与 aad_text 互斥）。", En: "Optional Base64 AAD matching encryption (exclusive with aad_text)."}},
		},
		Returns: `{ plaintext_base64: string; plaintext_text?: string; is_utf8: boolean }`,
		Notes: []APIText{
			{Zh: "免权限；密钥/口令错误、密文或 AAD 任意篡改均统一返回 -32004（decryption failed: authentication failed）；仅当明文为有效 UTF-8 时提供 plaintext_text。", En: "No permission required; any authentication mismatch returns -32004 (decryption failed: authentication failed); plaintext_text is included only when valid UTF-8."},
		},
		Example: `const dec = callHost("host.crypto.decrypt", { ciphertext_base64: enc.ciphertext_base64, nonce_base64: enc.nonce_base64, password: "pass", salt_base64: enc.salt_base64, iterations: enc.iterations });`,
	},

	// -------------------------------------------------------------------------
	// http
	{
		Method:     "host.http.request",
		Permission: "network",
		Summary:    APIText{Zh: "由宿主代发 HTTP(S) 请求，支持文件流式上传与落盘。", En: "Send an HTTP(S) request via the host with optional file streaming."},
		Params: []APIFieldSpec{
			{Name: "url", Type: "string", Required: true, Note: APIText{Zh: "http/https URL；若配置了 manifest.network_domains 则须匹配白名单（-32001）。", En: "http/https URL; must match manifest.network_domains when set (-32001)."}},
			{Name: "method", Type: `"GET" | "POST" | "PUT" | "DELETE" | "HEAD" | "PATCH" | "OPTIONS" | "PROPFIND" | "MKCOL" | "MOVE" | "COPY"`, Note: APIText{Zh: "默认 \"GET\"。", En: "Defaults to \"GET\"."}},
			{Name: "headers", Type: "Record<string, string>", Note: APIText{Zh: "禁含 CR/LF/NUL；自定义 Host 头会被静默忽略。", En: "No CR/LF/NUL allowed; custom Host headers are silently ignored."}},
			{Name: "body", Type: "string", Note: APIText{Zh: "UTF-8 请求体；与 body_base64、body_file_path 最多传其一。", En: "UTF-8 body; at most one of body, body_base64, or body_file_path."}},
			{Name: "body_base64", Type: "string", Note: APIText{Zh: "Base64 请求体；与 body、body_file_path 最多传其一。", En: "Base64 body; at most one of body, body_base64, or body_file_path."}},
			{Name: "body_file_path", Type: "string", Note: APIText{Zh: "待流式上传文件的绝对路径（须另具 system:fs）；与前两项互斥。", En: "Host absolute path to stream as body (also requires system:fs); mutually exclusive with body/body_base64."}},
			{Name: "save_to_path", Type: "string", Note: APIText{Zh: "响应体直接流式写入该授权绝对路径（须另具 system:fs）。", En: "Host absolute path to stream response directly to disk (also requires system:fs)."}},
			{Name: "mkdir_parents", Type: "boolean", Note: APIText{Zh: "搭配 save_to_path 创建缺失父目录（默认 false）。", En: "Create missing parent directories for save_to_path (default false)."}},
			{Name: "response_encoding", Type: `"utf8" | "base64" | "none"`, Note: APIText{Zh: "传 save_to_path 时默认 \"none\"，否则默认 \"utf8\"。", En: "Defaults to \"none\" when save_to_path is set, otherwise \"utf8\"."}},
			{Name: "timeout_ms", Type: "number", Note: APIText{Zh: "超时毫秒（>= 0）；0/省略取 30000，上限钳制 120000。", En: "Timeout in ms (>= 0); 0/omitted defaults to 30000, clamped to 120000."}},
			{Name: "max_response_bytes", Type: "number", Note: APIText{Zh: "最大响应字节数（>= 0）；0/省略取 16 MiB，上限钳制 64 MiB。", En: "Max response bytes (>= 0); 0/omitted defaults to 16 MiB, clamped to 64 MiB."}},
		},
		Returns: "{ status: number; headers: Record<string, string>; bytes: number; final_url: string; body?: string; body_base64?: string; saved_path?: string }",
		Notes: []APIText{
			{Zh: "最多跟随 9 次重定向（第 10 次失败），跨源会剥离 Authorization/Proxy-Authorization/Cookie；非 2xx 状态码照常返回，headers 键全部转小写；整包缓冲返回，不支持流式 SSE（调用本地模型请传 stream: false）。", En: "Follows up to 9 redirects (10th fails), stripping Authorization/Proxy-Authorization/Cookie cross-origin; non-2xx returns normally with lowercased header keys; buffers full responses with no SSE streaming (pass stream: false to local models)."},
			{Zh: "SSRF 防线永禁未指定/链路本地 IP；配置 network_domains 时禁止外部域名解析到私网或回环 IP，但清单显式允许的 localhost / *.localhost 与字面 IP（如 127.0.0.1:11434）可用于本地或局域网服务；使用 body_file_path 或 save_to_path 须额外声明 system:fs。", En: "SSRF guards always block unspecified/link-local IPs; with network_domains set, external hostnames resolving to private or loopback IPs are blocked, while explicitly listed localhost / *.localhost and literal IPs (e.g. 127.0.0.1:11434) are allowed for local or LAN services; body_file_path and save_to_path also require system:fs."},
		},
		Example: `const r = callHost("host.http.request", { method: "GET", url: "https://api.example.com/v1/items" });`,
	},

	// -------------------------------------------------------------------------
	// exec
	{
		Method:     "host.exec.run",
		Permission: "system:exec",
		Summary:    APIText{Zh: "无 Shell 运行白名单命令行程序并捕获输出。", En: "Run an allowlisted executable without a shell and capture its output."},
		Params: []APIFieldSpec{
			{Name: "program", Type: "string", Required: true, Note: APIText{Zh: "裸可执行文件名（无路径分隔符），须在 manifest.exec_allowlist 中（区分大小写）。", En: "Bare executable name (no path separators), listed in manifest.exec_allowlist (case-sensitive)."}},
			{Name: "args", Type: "string[]", Note: APIText{Zh: "最多 256 项，不能包含 NUL 字节。", En: "Up to 256 arguments; must not contain NUL bytes."}},
			{Name: "cwd", Type: "string", Note: APIText{Zh: "授权目录内的工作目录绝对路径；省略默认为插件 data_dir。", En: "Working directory absolute path within an authorized grant; defaults to plugin data_dir."}},
			{Name: "env", Type: "Record<string, string>", Note: APIText{Zh: "仅透传 LANG/LC_*/TZ/TERM/NO_COLOR/CLICOLOR*/GIT_AUTHOR_*/GIT_COMMITTER_* 及最多 16 条安全 GIT_CONFIG_*；强制 GIT_TERMINAL_PROMPT=0。", En: "Only allows LANG/LC_*/TZ/TERM/NO_COLOR/CLICOLOR*/GIT_AUTHOR_*/GIT_COMMITTER_* and up to 16 safe GIT_CONFIG_* entries; forces GIT_TERMINAL_PROMPT=0."}},
			{Name: "stdin", Type: "string", Note: APIText{Zh: "写入子进程标准输入的文本。", En: "UTF-8 text written to child stdin."}},
			{Name: "timeout_ms", Type: "number", Note: APIText{Zh: "超时毫秒（>= 0）；0/省略取 30000，上限钳制 120000。", En: "Timeout in ms (>= 0); 0/omitted defaults to 30000, clamped to 120000."}},
			{Name: "max_output_bytes", Type: "number", Note: APIText{Zh: "stdout/stderr 各自截断上限（>= 0）；0/省略取 1 MiB，上限钳制 8 MiB。", En: "Per-stream cap for stdout and stderr (>= 0); 0/omitted defaults to 1 MiB, clamped to 8 MiB."}},
		},
		Returns: "{ exit_code: number; stdout: string; stderr: string; stdout_truncated: boolean; stderr_truncated: boolean; timed_out: boolean }",
		Notes: []APIText{
			{Zh: "非零退出码或超时都会正常返回对象（超时时 timed_out: true, exit_code: -1），仅找不到程序或启动失败报 -32005。", En: "Non-zero exit codes and timeouts return normally (timed_out: true, exit_code: -1); -32005 only occurs on lookup/spawn failure."},
			{Zh: "exec_allowlist 禁止 Shell 与脚本解释器（sh、bash、zsh、cmd、powershell、python*、node、perl、ruby、osascript）；子进程仅继承宿主的 PATH/HOME/LANG/LC_ALL 与允许的 env 覆盖项。", En: "exec_allowlist forbids shells and script interpreters (sh, bash, zsh, cmd, powershell, python*, node, perl, ruby, osascript); child processes inherit only host PATH/HOME/LANG/LC_ALL plus allowlisted env overrides."},
		},
		Example: `const out = callHost("host.exec.run", { program: "git", args: ["status", "--short"], cwd: repoDir });`,
	},

	// -------------------------------------------------------------------------
	// scheduler
	{
		Method:     "host.scheduler.register",
		Permission: "events:system",
		Summary:    APIText{Zh: "注册或更新周期、唤醒、联网或聚焦触发的后台任务。", En: "Register or update a periodic, wake, network-restore, or focus background job."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$；同 ID 覆盖更新；最多 32 个任务。", En: "Matches ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$; updates existing ID; max 32 jobs per plugin."}},
			{Name: "interval_sec", Type: "number", Note: APIText{Zh: "轮询间隔秒数，自动钳制在 60..86400（省略或 < 60 按 60 秒）。", En: "Interval in seconds, clamped to 60..86400 (omitted or < 60 becomes 60)."}},
			{Name: "event", Type: "string", Note: APIText{Zh: "投递给 plugin.event 的事件名（同 id 正则）；省略默认 \"scheduler.tick\"。", En: "Event name sent to plugin.event (same regex as id); defaults to \"scheduler.tick\"."}},
			{Name: "require_network", Type: "boolean", Note: APIText{Zh: "为 true 时仅在宿主机在线时触发定时/唤醒/聚焦任务。", En: "When true, interval/wake/focus triggers run only while online."}},
			{Name: "run_on_wake", Type: "boolean", Note: APIText{Zh: "系统从休眠唤醒时触发一次（trigger: \"wake\"）。", En: "Fire on OS wake from sleep (trigger: \"wake\")."}},
			{Name: "run_on_network_restore", Type: "boolean", Note: APIText{Zh: "网络恢复在线时触发一次（trigger: \"network\"）。", En: "Fire when network connectivity returns (trigger: \"network\")."}},
			{Name: "run_on_focus", Type: "boolean", Note: APIText{Zh: "Block 窗口重新聚焦时触发一次（trigger: \"focus\"）。", En: "Fire when Block regains window focus (trigger: \"focus\")."}},
		},
		Returns: "{ ok: true; id: string }",
		Notes: []APIText{
			{Zh: "宿主运行时约每分钟巡检一次，退出后不执行，休眠期间不保证准时。恢复后核对最后成功时间，按需补做。回调为 plugin.event({ event, job_id, trigger, timestamp, online })。", En: "Block checks roughly once a minute while running. Jobs stop on exit and may be delayed during sleep. Reconcile the last successful run on resume. Callback: plugin.event({ event, job_id, trigger, timestamp, online })."},
			{Zh: "持久保存在 data_dir/scheduler.json（上限 256 KiB），停用或卸载插件时自动清除。", En: "Persisted in data_dir/scheduler.json (256 KiB cap) and cleared when the plugin is disabled or uninstalled."},
		},
		Example: `callHost("host.scheduler.register", { id: "sync", interval_sec: 900, require_network: true });`,
	},
	{
		Method:     "host.scheduler.unregister",
		Permission: "events:system",
		Summary:    APIText{Zh: "注销指定的后台定时任务。", En: "Unregister a scheduled background job."},
		Params: []APIFieldSpec{
			{Name: "id", Type: "string", Required: true, Note: APIText{Zh: "任务 ID，匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$。", En: "Job ID matching ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "任务不存在时同样返回 { ok: true }（幂等）。", En: "Returns { ok: true } idempotently even if the job is absent."},
		},
		Example: `callHost("host.scheduler.unregister", { id: "sync" });`,
	},
	{
		Method:     "host.scheduler.list",
		Permission: "events:system",
		Summary:    APIText{Zh: "列出当前插件已注册的全部后台定时任务。", En: "List all registered scheduled jobs for this plugin."},
		Returns:    "{ jobs: Array<{ id: string; interval_sec: number; event: string; require_network?: boolean; run_on_wake?: boolean; run_on_network_restore?: boolean; run_on_focus?: boolean; registered_at?: string; last_run_at?: string }> }",
		Notes: []APIText{
			{Zh: "无任务时返回 { jobs: [] }。", En: "Returns { jobs: [] } when no jobs are registered."},
		},
		Example: `const { jobs } = callHost("host.scheduler.list", {});`,
	},

	// -------------------------------------------------------------------------
	// ai
	{
		Method:     "host.ai.status",
		Permission: "ai:complete",
		Summary:    APIText{Zh: "查询宿主 AI 的启用状态、就绪状态、当前协议、模型名与多模态/流式/工具能力。", En: "Query host AI availability, active protocol, sanitized model name, and multimodal, streaming, and tool capabilities."},
		Returns:    `{ enabled: boolean; ready: boolean; streaming: boolean; protocol: "openai" | "anthropic" | ""; model: string; supports_images: boolean; supports_audio: boolean; supports_tools: boolean; supports_stream: boolean }`,
		Notes: []APIText{
			{Zh: "未挂载 AI 服务或未就绪时能力布尔项全为 false、protocol 与 model 为空字符串；调用 host.ai.complete 前建议检查 enabled && ready。", En: "When unconfigured or not ready, capability flags are false and protocol/model are empty strings; check enabled && ready before calling host.ai.complete."},
			{Zh: "model 为脱敏纯模型名（绝不暴露 API Key 或 BaseURL）；supports_audio 仅在 OpenAI 协议且就绪时为 true。", En: "model is a sanitized model ID without API Key or BaseURL; supports_audio is true only when ready on the OpenAI protocol."},
		},
		Example: `const st = callHost("host.ai.status", {});`,
	},
	{
		Method:     "host.ai.complete",
		Permission: "ai:complete",
		Summary:    APIText{Zh: "调用宿主已配置的 AI 模型执行单轮或多轮生成（支持图片/音频、实时流式、思考过程与工具调用）。", En: "Run a single- or multi-turn completion on the configured host AI model with image/audio input, live streaming, optional thinking, and tool calls."},
		Params: []APIFieldSpec{
			{Name: "system_prompt", Type: "string", Note: APIText{Zh: "系统提示词；可与 user_prompt 或 messages 配合使用。所有文本合计上限 128 KiB（131072 字节）。", En: "System prompt; usable with user_prompt or messages. Combined text bytes across all fields must not exceed 128 KiB (131072 bytes)."}},
			{Name: "user_prompt", Type: "string", Note: APIText{Zh: "单轮用户提示词（与 messages 二选一，不能同时传非空值；未传 messages 且无 attachments 时必填）。", En: "Single-turn user prompt (mutually exclusive with messages; required when messages and attachments are omitted)."}},
			{Name: "max_tokens", Type: "number", Note: APIText{Zh: "已废弃：宿主忽略该值，不传给模型；为兼容旧插件仍校验 0..16384。新代码不要传。", En: "Deprecated: ignored by the host and not sent to the model; still validated in 0..16384 for old plugins. Omit it in new code."}},
			{Name: "messages", Type: `Array<{ role: "system" | "user" | "assistant" | "tool"; content?: string; parts?: Array<{ type: "text"; text: string } | { type: "image"; data_base64?: string; path?: string; notebook_root?: string; mime_type?: string } | { type: "audio"; data_base64?: string; path?: string; notebook_root?: string; format?: "wav" | "mp3" }>; tool_calls?: Array<{ id: string; name: string; arguments: string }>; tool_call_id?: string }>`, Note: APIText{Zh: "多轮对话消息数组（最多 256 条，与 user_prompt 二选一）；支持 system/user/assistant/tool 角色、多模态 parts 与工具调用回放。", En: "Multi-turn conversation messages (max 256, mutually exclusive with user_prompt); supports system/user/assistant/tool roles, multimodal parts, and tool-call replay."}},
			{Name: "attachments", Type: `Array<{ type: "image"; data_base64?: string; path?: string; notebook_root?: string; mime_type?: string } | { type: "audio"; data_base64?: string; path?: string; notebook_root?: string; format?: "wav" | "mp3" }>`, Note: APIText{Zh: "顶层便捷多模态附件，附加到最后一条 user 消息。全请求（含 parts）最多 8 个附件，单个 ≤ 10 MiB，总原始字节 ≤ 20 MiB。", En: "Top-level multimodal attachments appended to the last user message. Across attachments and parts: max 8 items, ≤ 10 MiB each, ≤ 20 MiB total raw bytes."}},
			{Name: "tools", Type: `Array<{ name: string; description?: string; parameters?: Record<string, unknown> } | { type: "function"; function: { name: string; description?: string; parameters?: Record<string, unknown> } }>`, Note: APIText{Zh: "供模型调用的工具定义（最多 32 个，同时兼容扁平结构与 OpenAI function 包装）；名称非空且唯一，单个 schema ≤ 32 KiB。", En: "Callable tool definitions (max 32, accepts flat or OpenAI function wrapper); names must be non-empty and unique, max 32 KiB per schema."}},
			{Name: "stream", Type: "boolean", Note: APIText{Zh: "是否开启流式增量推送（默认 false）；为 true 时宿主发送 host.stream 通知（含 request_id、delta、thinking），通过 callHost 第 3 参 onEvent（或 { onEvent }）接收。", En: "Enable live host.stream notifications (default false); pass a 3rd onEvent callback (or { onEvent }) to callHost to receive { request_id, delta, thinking } chunks."}},
			{Name: "thinking", Type: "boolean", Note: APIText{Zh: "是否请求并透传推理思考过程（默认 false）；为 true 时流式事件含 thinking 增量且最终结果返回 thinking 字段。", En: "Request and forward model reasoning/thinking (default false); when true, stream events include thinking deltas and the result includes thinking."}},
		},
		Returns: `{ text: string; model?: string; thinking?: string; tool_calls?: Array<{ id: string; name: string; arguments: string }>; finish_reason?: string }`,
		Notes: []APIText{
			{Zh: "图片按魔数校验真实格式（image/png、image/jpeg、image/webp、image/gif）；音频支持 wav/mp3（Anthropic 协议不支持音频，会报 -32005，调用前可先查 host.ai.status().supports_audio）。", En: "Images are magic-byte verified (image/png, image/jpeg, image/webp, image/gif); audio supports wav/mp3 (returns -32005 on Anthropic protocol; check host.ai.status().supports_audio first)."},
			{Zh: "附件传 path 时：相对或笔记本内路径需 notes:read，笔记本外授权绝对路径需 system:fs，禁止路径穿越与符号链接。仅返回 tool_calls 时 text 为空串且正常返回。", En: "Attachment path requires notes:read (relative or in-notebook) or system:fs (authorized external absolute paths); path traversal and symlinks are rejected. Tool-call-only responses succeed with empty text and non-empty tool_calls."},
			{Zh: "单次 AI 调用上限 120 秒，未配置或服务失败报 -32005。外层回调可更早超时：短任务用 plugin.command（30 秒），慢任务用面板按钮的 plugin.action（120 秒）。", En: "AI calls have a 120s limit; missing or failed AI service returns -32005. The outer callback can expire first: use plugin.command (30s) for short tasks or plugin.action (120s) for slower work."},
		},
		Example: `const ans = callHost("host.ai.complete", { user_prompt: "Summarize in one sentence: " + txt, stream: true }, (ev) => { if (ev.delta) log(ev.delta); });`,
	},
	{
		Method:     "host.ai.open_with_prompt",
		Permission: "ai:complete",
		Summary:    APIText{Zh: "携带提示词打开宿主 AI 面板。", En: "Open the host AI panel with a prompt."},
		Params: []APIFieldSpec{
			{Name: "prompt", Type: "string", Required: true, Note: APIText{Zh: "必填非空白提示词，trim 后上限 128 KiB（131072 字节）。", En: "Required non-blank prompt, max 128 KiB (131072 bytes) after trimming."}},
			{Name: "note_path", Type: "string", Note: APIText{Zh: "关联笔记的笔记本相对路径（禁 :、..、点开头段、反斜杠与 NUL）。", En: "Associated notebook-relative note path (no :, .., dot-segments, backslashes, or NUL)."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "仅允许用户触发。打开空白输入框并填入草稿，由用户发送。已有草稿、正在生成或 AI 不可用时报 -32005。", En: "Requires a user action. Prefills an empty composer for the user to review and send. Returns -32005 for a nonempty draft, active generation or unavailable AI."},
		},
		Example: `callHost("host.ai.open_with_prompt", { prompt: "Polish this note", note_path: "Inbox.md" });`,
	},
}
