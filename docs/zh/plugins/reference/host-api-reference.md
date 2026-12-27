<!-- ai-guide:skip-start -->
# 参考 01 · 双向 JSON-RPC 2.0 协议与全量 `host.*` API 字典

> [← L0 总控地图](../00-architecture-and-router.md) · [清单、UI 与扩展点 Schema →](manifest-and-ui-schema.md) · [安装、调试与上架](install-debug-and-store.md)

---
<!-- ai-guide:skip-end -->

所有插件与宿主之间的通信均为按行分隔（末尾 `\n`）的 UTF-8 JSON-RPC 2.0。`entry.js` 由内置 `wazero` + `quickjs-ng` 沙盒以 ES module 加载，自动注入 `/runtime/block-sdk.js`（同时挂到 `globalThis`：`BlockSDK`、`serve`、`callHost`、`notifyHost`、`send`、`log`、`HostRPCError`）。**`serve` 原生支持同步与 `async` 处理函数**（`async` 抛错会自动转为 JSON-RPC error）。

---

## 1. 全量 `host.*` 宿主方法总表（Go AST 自动同步校验）

下方总表由 `bun run docs:sync` 调用 `scripts/extract_host_methods` 解析 `internal/plugins/` Go 源码 AST 自动统计并生成，确保与宿主真实分发代码零漂移：

<!-- host-methods-table:start -->
> 由 `bun run docs:sync` 从 Go 源码生成：宿主实际分发 **95** 个 `host.*` 方法。完整条目见下方「逐方法字典」。

| 方法 | 所需权限或清单条件 | 一句话用途 | 详细说明 |
| --- | --- | --- | --- |
| `host.action.progress` | 无需权限（检查 `action_progress`；分通道需 `progress_bar`） | 上报正在执行的 plugin.action 进度与分通道状态。 | [详情](#host-action-progress) |
| `host.ai.complete` | `ai:complete` | 调用宿主已配置的 AI 模型执行单轮或多轮生成（支持图片/音频、实时流式、思考过程与工具调用）。 | [详情](#host-ai-complete) |
| `host.ai.open_with_prompt` | `ai:complete` | 携带提示词打开宿主 AI 面板。 | [详情](#host-ai-open-with-prompt) |
| `host.ai.status` | `ai:complete` | 查询宿主 AI 的启用状态、就绪状态、当前协议、模型名与多模态/流式/工具能力。 | [详情](#host-ai-status) |
| `host.clipboard.read` | `system:clipboard_read` + 用户交互动作且窗口聚焦 | 按需读取系统剪贴板中的纯文本、富文本 HTML、Markdown 或图片。 | [详情](#host-clipboard-read) |
| `host.clipboard.write` | `system:clipboard_write` + 用户交互动作且窗口聚焦 | 向系统剪贴板写入纯文本、富文本 HTML（自动配纯文本兜底）、Markdown 或图片。 | [详情](#host-clipboard-write) |
| `host.commands.execute` | `commands:execute` + 前台用户操作 | 在用户触发的操作中执行一条允许的命令，等到命令完成。 | [详情](#host-commands-execute) |
| `host.commands.list` | `commands:execute` | 列出可调用的内置命令和其他插件主动开放的可见命令。 | [详情](#host-commands-list) |
| `host.crypto.decrypt` | 无需权限 | 使用 AES-256-GCM 解密并校验认证标签。 | [详情](#host-crypto-decrypt) |
| `host.crypto.derive_key` | 无需权限 | 使用 PBKDF2-SHA256 或 HKDF-SHA256 派生对称密钥。 | [详情](#host-crypto-derive-key) |
| `host.crypto.encrypt` | 无需权限 | 使用 AES-256-GCM 认证加密明文（随机 nonce 由宿主强制生成）。 | [详情](#host-crypto-encrypt) |
| `host.crypto.hash` | 无需权限（传 `file_path` 需 `system:fs`） | 计算文本、Base64 或授权文件的 SHA/MD5 哈希摘要。 | [详情](#host-crypto-hash) |
| `host.crypto.hmac` | 无需权限 | 计算 SHA-1 / SHA-256 / SHA-512 HMAC 签名。 | [详情](#host-crypto-hmac) |
| `host.crypto.random_bytes` | 无需权限 | 使用系统安全随机源生成指定长度的随机字节。 | [详情](#host-crypto-random-bytes) |
| `host.crypto.random_uuid` | 无需权限 | 生成随机 RFC 4122 v4 UUID。 | [详情](#host-crypto-random-uuid) |
| `host.editor.insert` | `editor:write` | 在笔记中插入原生块，或修改当前源码和表格选区。 | [详情](#host-editor-insert) |
| `host.editor.selection` | `editor:read` | 读取当前 Markdown 正文、源码或表格选区。 | [详情](#host-editor-selection) |
| `host.exec.run` | `system:exec` + 程序须在 `manifest.exec_allowlist` | 无 Shell 运行白名单命令行程序并捕获输出。 | [详情](#host-exec-run) |
| `host.fs.atomic_swap` | `system:fs` | 交换同一目录下两个授权文件的内容。 | [详情](#host-fs-atomic-swap) |
| `host.fs.copy` | `system:fs` | 宿主机流式原子复制普通文件（不经过 Wasm 内存）。 | [详情](#host-fs-copy) |
| `host.fs.create_asset_url` | `system:fs` | 为舞台或查看器 WebView 签发同源零拷贝 Range 流式 URL。 | [详情](#host-fs-create-asset-url) |
| `host.fs.delete` | `system:fs` | 删除授权范围内的文件或目录。 | [详情](#host-fs-delete) |
| `host.fs.delete_data` | `system:fs` | 不跟随符号链接地安全删除插件 data_dir 内的文件或目录。 | [详情](#host-fs-delete-data) |
| `host.fs.list` | `system:fs` | 列出授权目录内的文件与子目录（支持递归与游标分页）。 | [详情](#host-fs-list) |
| `host.fs.list_grants` | `system:fs`（笔记本列表另需 `notes:read`/`notes:write`） | 列举插件当前已授权目录、data_dir、downloads_dir 与可访问笔记本。 | [详情](#host-fs-list-grants) |
| `host.fs.mkdir` | `system:fs` | 在可写目录授权范围内创建目录。 | [详情](#host-fs-mkdir) |
| `host.fs.read` | `system:fs` | 读取授权普通文件的内容（支持 UTF-8/Base64 与 offset/length 分片）。 | [详情](#host-fs-read) |
| `host.fs.rename` | `system:fs` | 在可写目录授权范围内重命名或移动文件与目录。 | [详情](#host-fs-rename) |
| `host.fs.save_download` | `system:fs`（传 `reveal: true` 另需 `system:open`） | 把文本、Base64 或授权文件保存到 downloads_dir，重名自动编号。 | [详情](#host-fs-save-download) |
| `host.fs.stat` | `system:fs` | 查询授权路径的文件元数据、root_identity 与 iCloud 占位状态。 | [详情](#host-fs-stat) |
| `host.fs.write` | `system:fs` | 向授权路径写入文本或二进制数据（支持原子替换、偏移覆盖与追加）。 | [详情](#host-fs-write) |
| `host.http.request` | `network`（受 `network_domains` 约束；文件流转另需 `system:fs`） | 由宿主代发 HTTP(S) 请求，支持文件流式上传与落盘。 | [详情](#host-http-request) |
| `host.log` | 无需权限 | 追加结构化诊断日志到宿主 logs/block.log。 | [详情](#host-log) |
| `host.menubar.set` | `ui:menubar`（默认放行，免声明）+ `contributes.menubar_items` | 更新系统菜单栏图标的文字、提示与动态菜单项。 | [详情](#host-menubar-set) |
| `host.mindmap.layout` | `editor:read` + `editor:write` + 前台用户操作 | 更改当前画布页的布局，记录撤销并返回新快照。 | [详情](#host-mindmap-layout) |
| `host.mindmap.select` | `editor:read` + `editor:write` + 前台用户操作 | 更新活动导图的选区并返回新快照，不修改文件。 | [详情](#host-mindmap-select) |
| `host.mindmap.selection` | `editor:read`（读取未选中节点文字另需 `notes:read`） | 读取当前内嵌或全屏思维导图画布的选区和布局。 | [详情](#host-mindmap-selection) |
| `host.notebooks.data_dir` | `notes:read` | 获取或创建指定笔记本在插件 data_dir 下的专属目录。 | [详情](#host-notebooks-data-dir) |
| `host.notebooks.list` | `notes:read` | 列举已知笔记本的 ID、路径、根身份与激活状态。 | [详情](#host-notebooks-list) |
| `host.notes.active` | `notes:read` | 获取当前活动标签的笔记本相对路径。 | [详情](#host-notes-active) |
| `host.notes.list` | `notes:read` | 列出已注册笔记本内全部可见 Markdown 笔记。 | [详情](#host-notes-list) |
| `host.notes.open` | `notes:read`（无 UI 环境报 `-32005`） | 在桌面编辑器中打开指定的 Markdown 笔记。 | [详情](#host-notes-open) |
| `host.notes.read` | `notes:read` | 读取一篇 Markdown 笔记的正文和版本号。 | [详情](#host-notes-read) |
| `host.notes.rename` | `notes:write` | 安全重命名或同笔记本内移动 Markdown 笔记，同步更新反链、随行附件与打开标签页。 | [详情](#host-notes-rename) |
| `host.notes.trash` | `notes:write` | 按指定 revision 无弹窗将笔记本普通文件移入回收站。 | [详情](#host-notes-trash) |
| `host.notes.write` | `notes:write` | 创建或更新笔记本内的 Markdown 笔记。 | [详情](#host-notes-write) |
| `host.perf.snapshot` | `notes:read`（检查 `host_perf`） | 获取宿主 CPU、内存占用与 7 类磁盘空间快照。 | [详情](#host-perf-snapshot) |
| `host.scheduler.list` | `events:system` | 列出当前插件已注册的全部后台定时任务。 | [详情](#host-scheduler-list) |
| `host.scheduler.register` | `events:system` | 注册或更新周期、唤醒、联网或聚焦触发的后台任务。 | [详情](#host-scheduler-register) |
| `host.scheduler.unregister` | `events:system` | 注销指定的后台定时任务。 | [详情](#host-scheduler-unregister) |
| `host.secrets.delete` | `system:secrets` | 从系统凭据库删除一条插件专属凭据。 | [详情](#host-secrets-delete) |
| `host.secrets.get` | `system:secrets` | 从系统凭据库读取一条插件专属凭据。 | [详情](#host-secrets-get) |
| `host.secrets.set` | `system:secrets` | 向系统凭据库写入或更新一条插件专属凭据。 | [详情](#host-secrets-set) |
| `host.sidebar.get_badges` | `ui:sidebar`（默认放行，免声明） | 读取本插件写入的文件树行尾角标映射。 | [详情](#host-sidebar-get-badges) |
| `host.sidebar.get_file_icons` | `ui:sidebar`（默认放行，免声明） | 读取当前笔记本的自定义文件/文件夹图标映射与偏好。 | [详情](#host-sidebar-get-file-icons) |
| `host.sidebar.get_ignored_dirs` | `ui:sidebar`（默认放行，免声明；检查 `sidebar_ignored_dirs`） | 读取本插件当前设置的运行时目录忽略列表。 | [详情](#host-sidebar-get-ignored-dirs) |
| `host.sidebar.set_badges` | `ui:sidebar`（默认放行，免声明）+ `contributes.file_badges` | 写入、局部修补或清空文件树笔记行尾角标。 | [详情](#host-sidebar-set-badges) |
| `host.sidebar.set_file_icons` | `ui:sidebar`（默认放行，免声明）+ `contributes.file_icons` | 更新或清空自定义文件、文件夹与笔记本图标及偏好。 | [详情](#host-sidebar-set-file-icons) |
| `host.sidebar.set_ignored_dirs` | `ui:sidebar`（默认放行，免声明；检查 `sidebar_ignored_dirs`） | 替换或清空本插件的运行时目录忽略列表。 | [详情](#host-sidebar-set-ignored-dirs) |
| `host.stage.close` | `ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明） | 关闭本插件当前打开的 WebView 舞台。 | [详情](#host-stage-close) |
| `host.stage.emit` | `ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明）+ `contributes.stages` | 向打开中的舞台 WebView 推送事件载荷。 | [详情](#host-stage-emit) |
| `host.stage.open` | `ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明）+ `contributes.stages` | 打开离线 block-plugin:// WebView 舞台并传入初始状态。 | [详情](#host-stage-open) |
| `host.stage.state` | `ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明） | 查询本插件舞台的当前打开态、路由与状态。 | [详情](#host-stage-state) |
| `host.status.set` | `ui:status`（默认放行，免声明）+ `contributes.status_items` | 更新底部状态栏条目的文案、提示与图标。 | [详情](#host-status-set) |
| `host.storage.get` | `storage`（默认放行，免声明） | 读取插件私有持久化存储的单个键或全量键值表。 | [详情](#host-storage-get) |
| `host.storage.set` | `storage`（默认放行，免声明） | 写入或覆盖插件私有存储中的单个键。 | [详情](#host-storage-set) |
| `host.storage.set_many` | `storage`（默认放行，免声明） | 一次原子写入 1–64 个插件私有存储键。 | [详情](#host-storage-set-many) |
| `host.store.changelog` | 无需权限（检查 `store_changelog`） | 查询应用商店插件的结构化双语更新日志。 | [详情](#host-store-changelog) |
| `host.system.badge` | `system:badge`（默认放行，免声明） | 设置或清除应用图标上的数字角标。 | [详情](#host-system-badge) |
| `host.system.capabilities` | 无需权限（检查 `system_integration`） | 查询当前平台 21 项系统集成能力的可用性布尔表。 | [详情](#host-system-capabilities) |
| `host.system.notify` | `system:notify`（默认放行，免声明；笔记跳转需 `notes:read`） | 发送操作系统原生通知中心横幅。 | [详情](#host-system-notify) |
| `host.system.open_dialog` | `system:dialogs` + 用户交互动作且窗口聚焦 | 弹出系统原生文件或文件夹选择框。 | [详情](#host-system-open-dialog) |
| `host.system.open_file` | `system:open` + `system:fs` + 用户交互动作且窗口聚焦 | 用系统默认外部软件打开已授权的安全文档或媒体文件。 | [详情](#host-system-open-file) |
| `host.system.open_url` | `system:open` + 用户交互动作且窗口聚焦 | 在系统默认浏览器中打开 HTTP(S) 链接。 | [详情](#host-system-open-url) |
| `host.system.reveal` | `system:open`（笔记本内需 `notes:read`，下载目录外需 `system:fs`）+ 窗口聚焦 | 在系统文件管理器中高亮定位笔记本、下载或已授权文件。 | [详情](#host-system-reveal) |
| `host.system.save_dialog` | `system:dialogs` + 用户交互动作且窗口聚焦 | 弹出系统原生保存位置或目录选择框。 | [详情](#host-system-save-dialog) |
| `host.system.trash` | `system:trash` + `notes:write` + 用户交互动作且窗口聚焦 | 经系统原生确认框后将笔记本内普通文件移入回收站。 | [详情](#host-system-trash) |
| `host.table.edit` | `table:read` + `table:write` + 前台用户操作 | 改写一个矩形区域，或插入、删除单行或单列并保存。 | [详情](#host-table-edit) |
| `host.table.read` | `table:read` + 前台用户操作 | 读取活动表格的单元格或矩形区域。 | [详情](#host-table-read) |
| `host.titlebar.set_button` | `ui:titlebar`（默认放行，免声明）+ `contributes.titlebar_buttons` | 更新顶栏扩展按钮的角标文字与激活高亮态。 | [详情](#host-titlebar-set-button) |
| `host.ui.backdrop` | `ui:appearance`（默认放行，免声明） | 读取当前持久化的编辑区或全屏矢量/纸纹背景状态。 | [详情](#host-ui-backdrop) |
| `host.ui.clear_background_error` | 无需权限 | 清除指定或全部插件后台错误告警。 | [详情](#host-ui-clear-background-error) |
| `host.ui.close_dialog` | `ui:notify`（默认放行，免声明）+ `contributes.dialogs` | 关闭指定的插件模态对话框。 | [详情](#host-ui-close-dialog) |
| `host.ui.close_panel` | `ui:panels`（默认放行，免声明）+ `contributes.panels` | 关闭右侧边栏中的插件面板。 | [详情](#host-ui-close-panel) |
| `host.ui.open_dialog` | `ui:notify`（默认放行，免声明）+ `contributes.dialogs` | 打开已声明的插件模态对话框并返回 dialog_token。 | [详情](#host-ui-open-dialog) |
| `host.ui.open_panel` | `ui:panels`（默认放行，免声明）+ `contributes.panels` | 打开右侧边栏中的插件面板。 | [详情](#host-ui-open-panel) |
| `host.ui.open_settings` | 无需权限 + `surfaces` 含 `settings_page`（检查 `open_settings`） | 跳转打开当前插件的独立设置页。 | [详情](#host-ui-open-settings) |
| `host.ui.refresh` | 无需权限 + 目标 `surface` 须已在本插件声明 | 异步触发指定已打开插件表面的 plugin.render 重绘。 | [详情](#host-ui-refresh) |
| `host.ui.set_backdrop` | `ui:appearance`（默认放行，免声明）+ `contributes.backdrops` | 更新并持久化编辑区或全屏矢量/纸纹背景状态。 | [详情](#host-ui-set-backdrop) |
| `host.ui.set_background_error` | 无需权限 | 注册或更新设置侧栏与顶栏胶囊的后台错误告警。 | [详情](#host-ui-set-background-error) |
| `host.ui.set_theme_skin` | `ui:appearance`（默认放行，免声明）+ `contributes.themes` | 应用或关闭已声明的主题皮肤。 | [详情](#host-ui-set-theme-skin) |
| `host.ui.theme_skin_state` | `ui:appearance`（默认放行，免声明） | 查询本插件主题皮肤的当前启用与激活状态。 | [详情](#host-ui-theme-skin-state) |
| `host.ui.toast` | 无需权限 | 在窗口右上角弹出一条应用内提示横幅。 | [详情](#host-ui-toast) |
| `host.ui.toggle_panel` | `ui:panels`（默认放行，免声明）+ `contributes.panels` | 原子切换右侧边栏插件面板并返回新的开关态。 | [详情](#host-ui-toggle-panel) |
| `host.workspace.open_file` | `notes:read` 或 `system:fs`（按路径归属） | 在 Block 原生预览器、编辑器或文件查看器标签页中打开授权文件。 | [详情](#host-workspace-open-file) |
<!-- host-methods-table:end -->

> **已移除旧接口提示**：早期测试版存在过的 `host.ui.editor_background`、`host.ui.set_editor_background`、`host.ui.mindmap_state`、`host.ui.set_mindmap` 已移除，调用统一返回 `-32601`（分别由 `host.ui.backdrop`/`set_backdrop` 与 `contributes.block_decorators` 替代）。

---

## 2. 通用错误码与路径规范

### 2.1 错误码速查

| 错误码 | 含义与典型触发原因 |
| --- | --- |
| `-32001` | 缺少权限、路径越界、`exec_allowlist`/`network_domains`/`open_file` 白名单拦截或尝试修改受保护宿主文件（`granted-paths.json`、`scheduler.json`、`state.json`） |
| `-32002` | `host.storage.*` 或 `host.scheduler.*` 持久化失败、存储超过 `32 MiB` 上限、`host.clipboard.read` 内容超限（文本/Markdown > `512 KiB`、HTML > `2 MiB`、图片 > `10 MiB`）或非合法 UTF-8/图片、或系统操作一般失败 |
| `-32003` | 列举笔记失败或传入未注册笔记本路径 |
| `-32004` | 文件系统错误（不存在、读写失败、遇到符号链接/junction、笔记超 `16 MiB`、无活动笔记、无变更日志等） |
| `-32005` | 宿主后端/UI 回调不可用（如无界面 CLI 环境下调用 `host.notes.open`/`host.perf.snapshot`/`host.ui.open_settings`，或系统服务不可用） |
| `-32006` | 编辑器存在未保存修改或虚拟预览、乐观并发 `expected_revision` 冲突、`expected_selection` 与当前选区或文档版本不符、系统通知限流（10 秒内最多 5 条）、选择框或 `host.secrets.*` 全局单槽正忙 |
| `-32007` | 用户取消原生选择框/回收站确认、Block 窗口未聚焦、或在非交互上下文（非 `plugin.action`/`plugin.command`/`plugin.stage_action`）调用交互式系统 API |
| `-32008` | 笔记本或目录根身份不匹配（`expected_root_identity` `dev:ino` 校验失败；请重调 `host.notebooks.list` 或 `host.fs.stat` 刷新） |
| `-32601` | 未知方法名（或旧宿主不支持的新接口） |
| `-32602` | 参数格式无效（必填缺失、类型错误、非法 UTF-8 或孤立代理转义、非法路径字符、未注册笔记本等） |
| `-32603` | 内部/生命周期错误（运行时已停用或被热重载替换、或执行期间用户切换了笔记本导致作用域失效） |

### 2.2 相对路径 vs 绝对路径铁律（务必分清）

| API 分组 | 路径要求 | 说明 |
| --- | --- | --- |
| `host.notes.*`、`host.editor.insert`、`host.sidebar.set_badges`/`set_file_icons` | **相对当前笔记本的 `/` 路径**（如 `"notes/daily.md"`） | 禁止 `:`、禁止 `.` 开头段、禁止 `..` 与符号链接；`notebook_root` 可选（传时须为已注册笔记本绝对路径，省略用当前笔记本）。笔记后缀支持 `.md`/`.markdown`/`.mdown`/`.mkd`/`.mkdn`/`.mdwn`/`.mdtxt`/`.mdtext`/`.mdx` |
| `host.fs.*`（除 `save_download`）、`host.workspace.open_file`、`host.system.open_file`、`host.system.reveal({ path })` | **宿主机绝对路径**（如 `params.data_dir + "/cache.json"` 或选择器返回路径） | 解析符号链接后经 `os.Root` 校验授权范围：包含 `data_dir`、`downloads_dir`、`granted-paths.json`（含表单 `folder`、`open_dialog`/`save_dialog`、菜单栏拖放自动登记）以及已注册笔记本（读需 `notes:read`，写需 `notes:write`） |
| `host.fs.save_download` | **相对 `downloads_dir` 的文件名或子路径**（如 `"report.pdf"`） | 禁止 `.`/`..`/`\`/`:`/点开头隐藏段；重名自动加 `" 2"`、`" 3"` |
| `host.system.reveal({ rel_path })`、`host.system.trash` | **笔记本相对 `/` 路径**（搭配可选绝对 `notebook_root`） | 指向笔记本内可见普通文件 |

---

## 3. 宿主调用插件（Host -> Plugin）

1. **`plugin.initialize`**
   - 请求 `params`：`{"plugin_id", "data_dir", "downloads_dir", "notebook_root", "notebooks", "locale", "theme", "host_version", "ui_capabilities": [...]}`。
     - `notebook_root` 仅在声明 `notes:read`/`notes:write`/`events:note_saved` 且有打开笔记本时非空；`notebooks` 仅在声明 `notes:read` 时填充。导出与用户可见产物一律默认写入 `downloads_dir`。
   - 返回：`{"ready": true}`。
2. **`plugin.render`**
   - 请求 `params`：`{"surface": "settings_page", "values"?: {...}}`。首次打开/切本/轮询/`note.saved` 刷新时省略 `values`；用户编辑控件（离散 25ms / 文本 220ms 防抖）时仅携带未同步改动字段。**宿主没有 `plugin.change` 回调**，表单联动走 `plugin.render`、保存走 `plugin.action`（8s 超时，定时轮询 5s）。
   - 返回：`{"page": <UIPage>, "values"?: {...}}`。
3. **`plugin.action`**
   - 请求 `params`：`{"surface", "action_id", "values": {...}, "trigger"?: "autosave", "dialog_token"?: "dlg-..."}`（点击 Toast 动作按钮时 `surface: "toast"`，`values: action.payload`；页面动作 120s 超时，Toast 动作 30s 超时）。
   - 返回（均可选）：`{"ok", "tone": "success"|"warning"|"danger"|"info", "values", "page", "status", "busy_label", "success_label", "error_label", "retry_label", "icon", "open_path", "reveal_path", "synced_notebooks"}`。
     - 无论本地开发轨还是商店轨，若省略 `status` 但返回 `message`，宿主都会无条件回退写入 `status`；正式插件仍建议直接写 `status`。
     - `open_path` / `reveal_path` 仅允许位于 `downloads_dir` 内且无符号链接的既有文件；`open_path` 禁 `.app` 且仅允许安全文档/图片后缀，失败动作请省略。
     - `test_conn` / `test_*` / `*_test` 按钮保持成功态直至改表单，其余成功按钮显示绿色勾选 2.4s。
4. **`plugin.command`**
   - 请求 `params`：`{"command_id", "context": {...}}`（30s 超时，未启动时自动拉起；完整 `context` 字段表见 [清单与 UI Schema §4.3](manifest-and-ui-schema.md)）。
   - 返回（均可选）：`{"ok", "tone", "status", "body", "action", "show_plugin_icon", "copy_text"}`。
5. **`plugin.event`**
   - `events:note_saved`（默认 45s 超时；若插件持有 `network` 或 `system:fs` 则为 135s，含 15s 启动 + 120s 事件；不含 `system:exec`）：`note.saved` / `note.deleted`（`{"event", "notebook_root", "path", "folder"?, "timestamp"}`，目录删改时 `path` 为 `""`、`folder` 为斜杠相对路径；不含插件自身写入，源码编辑器保存不触发）。
   - `events:system`（15s 启动 + 45s 事件，持 `network`/`system:fs`/`system:exec` 时事件 120s）：`system.wake`、`network.changed`、`app.focus`、`scheduler.tick`（及自定义事件名）、`notebook.renamed`（`{"id","old_path","new_path"}`）、`notebook.removed`（`{"id","path"}`）。注意 `notebook.renamed`/`notebook.removed` 除了 `events:system` 外，还必须同时持有 `notes:read`、`notes:write` 或 `events:note_saved` 之一才会投递。
   - `events:workspace`（仅投递已运行沙盒，5s 超时）：`note.opened`（`{"path"}`）、`theme.changed`（`{"theme"}`）、`locale.changed`（`{"locale"}`）。
   - 保存和删除事件返回 `{"handled":true,"outcome":"pending_confirm"}` 时，插件接管确认流程，宿主清掉该路径此前的失败。`outcome: "skipped"` 或未处理且无结果时保留旧失败。其他正常处理结果清掉该路径的失败。需要宿主提供重试入口时返回 JSON-RPC `error`。见 `runtime.go` 的 `NotifyNoteEventResult` 和 `save_events.go`。
   - 系统事件返回非空且非 `skipped` 的 `outcome` 时，可带 `synced_notebooks`（已成功同步的笔记本根路径数组），清除本插件在这些笔记本的保存失败和待确认记录，并在设置页已打开且空闲时刷新。成功的 `plugin.action` 也可返回该数组。系统事件 RPC 失败不会进入保存重试队列。见 `system.go` 的 `deliverSystemEvent` 和 `supervisor.go` 的 `clearNotebookSaveErrorsLocked`。
6. **`plugin.stage_action`**（`contributes.stages`，具备交互式系统调用资格）
   - 请求：`{"stage_id", "action", "payload"}`；返回值直接 resolve 前端 `window.blockView.invoke`。
7. **`plugin.shutdown`**
   - 请求：`{}`；**关闭阶段严禁调用任何 `host.*`**，返回 `{"ok": true}` 并在 2s 内退出（超时强杀并等管道回收）。

---

## 4. 插件调用宿主全量接口详解（Plugin -> Host）

> **并发强杀红线**：同时在途最多 **`8`** 个 `host.*` 请求——**超出 8 个将直接触发 `rt.abort()` 强杀整个插件沙盒**（无 `id` 的 `host.action.progress` 通知不占槽）。另外，`serve(handler)` 原生支持 `async`，但 `callHost()` 本身同步阻塞在 `std.in.getline()`，无需也不应 `await callHost(...)`；而离线网页中的 `window.blockView.*` 全是异步 Promise，必须 `await`。

### 受控文件系统与零拷贝资源流

> 所有 `host.fs.*` 均需 `"system:fs"`，除 `host.fs.save_download` 传相对文件名外**一律接收宿主机绝对路径**，并在解析符号链接后由 `os.Root` 校验授权作用域（`data_dir`、`downloads_dir`、`granted-paths.json` 与已注册笔记本）。写删类方法支持传入 `expected_root_identity`（`dev:ino`，不匹配报 `-32008`）或成对传入 `expected_root` + `expected_root_identity`；在舞台或文件查看器 WebView 中加载大文件时，优先通过零拷贝同源 Range 流（`/__asset/<token>/<name>`）按需读取，避免经由 Wasm 内存整文件 Base64 中转。

### 系统集成、剪贴板与凭据

> 除 `capabilities`/`notify`/`badge`/`secrets.*` 外，交互式系统接口（打开链接/文件、定位、选择框、剪贴板、回收站）均要求处于用户触发的 `plugin.action`、`plugin.command` 或 `plugin.stage_action` 中且 Block 窗口聚焦（不可用 `-32005`、繁忙/限流 `-32006`、取消/失效 `-32007`）。`system.*` / `clipboard.read` / `secrets.*` 单次原始 JSON 入参上限 **`512 KiB`**，`host.clipboard.write` 支持富文本与图片 Base64 入参，单次上限 **`20 MiB`**。各方法参数与返回值见下方「逐方法字典」。

---

### 逐方法字典（自动生成）

<!-- host-reference:start -->
> 由 `bun run docs:sync` 从 Go 源码生成，请勿手改。可用方法名（如 `host.notes.read`）或命名空间（如 `host.notes`）调 MCP `get_plugin_guide` 只取那部分。

### `host.action.*`

#### `host.action.progress`

上报正在执行的 plugin.action 进度与分通道状态。

权限与前置条件：无需权限（检查 `action_progress`；分通道需 `progress_bar`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `channel` | `string` |  | 最多 64 字符，仅允许小写字母、数字、-、_；分通道状态需支持 progress_bar。 |
| `progress` | `number` |  | 0–1 小数；超出范围返回 { ok: false }；传 total > 0 时优先使用 done/total。 |
| `done` | `number` |  | 已完成数，仅在 total > 0 时生效并钳制在 0..total。 |
| `total` | `number` |  | 总数，大于 0 时启用计数进度。 |
| `label` | `string` |  | 状态短文案，最多 32 字符（超出截断）。 |
| `tone` | `"accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error"` |  |  |
| `running` | `boolean` |  | 是否仍在运行；带 channel 且省略时，除终态色调或进度达 100% 外默认 true。 |

返回：`{ ok: boolean }`

- 推荐用 notifyHost 发送无 id 通知，不占用 8 个并发请求槽；调用前可检查 ui_capabilities 的 action_progress（分通道查 progress_bar）。
- 空载荷或仅传 done 未传 total 会被忽略并返回 { ok: false }；界面重绘节流约 40ms。

```js
notifyHost("host.action.progress", { done: 3, total: 10, label: "Syncing", channel: "main", tone: "accent" });
```

### `host.ai.*`

#### `host.ai.complete`

调用宿主已配置的 AI 模型执行单轮或多轮生成（支持图片/音频、实时流式、思考过程与工具调用）。

权限与前置条件：`ai:complete`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `system_prompt` | `string` |  | 系统提示词；可与 user_prompt 或 messages 配合使用。所有文本合计上限 128 KiB（131072 字节）。 |
| `user_prompt` | `string` |  | 单轮用户提示词（与 messages 二选一，不能同时传非空值；未传 messages 且无 attachments 时必填）。 |
| `max_tokens` | `number` |  | 已废弃：宿主忽略该值，不传给模型；为兼容旧插件仍校验 0..16384。新代码不要传。 |
| `messages` | `Array<{ role: "system" \| "user" \| "assistant" \| "tool"; content?: string; parts?: Array<{ type: "text"; text: string } \| { type: "image"; data_base64?: string; path?: string; notebook_root?: string; mime_type?: string } \| { type: "audio"; data_base64?: string; path?: string; notebook_root?: string; format?: "wav" \| "mp3" }>; tool_calls?: Array<{ id: string; name: string; arguments: string }>; tool_call_id?: string }>` |  | 多轮对话消息数组（最多 256 条，与 user_prompt 二选一）；支持 system/user/assistant/tool 角色、多模态 parts 与工具调用回放。 |
| `attachments` | `Array<{ type: "image"; data_base64?: string; path?: string; notebook_root?: string; mime_type?: string } \| { type: "audio"; data_base64?: string; path?: string; notebook_root?: string; format?: "wav" \| "mp3" }>` |  | 顶层便捷多模态附件，附加到最后一条 user 消息。全请求（含 parts）最多 8 个附件，单个 ≤ 10 MiB，总原始字节 ≤ 20 MiB。 |
| `tools` | `Array<{ name: string; description?: string; parameters?: Record<string, unknown> } \| { type: "function"; function: { name: string; description?: string; parameters?: Record<string, unknown> } }>` |  | 供模型调用的工具定义（最多 32 个，同时兼容扁平结构与 OpenAI function 包装）；名称非空且唯一，单个 schema ≤ 32 KiB。 |
| `stream` | `boolean` |  | 是否开启流式增量推送（默认 false）；为 true 时宿主发送 host.stream 通知（含 request_id、delta、thinking），通过 callHost 第 3 参 onEvent（或 { onEvent }）接收。 |
| `thinking` | `boolean` |  | 是否请求并透传推理思考过程（默认 false）；为 true 时流式事件含 thinking 增量且最终结果返回 thinking 字段。 |

返回：`{ text: string; model?: string; thinking?: string; tool_calls?: Array<{ id: string; name: string; arguments: string }>; finish_reason?: string }`

- 图片按魔数校验真实格式（image/png、image/jpeg、image/webp、image/gif）；音频支持 wav/mp3（Anthropic 协议不支持音频，会报 -32005，调用前可先查 host.ai.status().supports_audio）。
- 附件传 path 时：相对或笔记本内路径需 notes:read，笔记本外授权绝对路径需 system:fs，禁止路径穿越与符号链接。仅返回 tool_calls 时 text 为空串且正常返回。
- 单次 AI 调用上限 120 秒，未配置或服务失败报 -32005。外层回调可更早超时：短任务用 plugin.command（30 秒），慢任务用面板按钮的 plugin.action（120 秒）。

```js
const ans = callHost("host.ai.complete", { user_prompt: "Summarize in one sentence: " + txt, stream: true }, (ev) => { if (ev.delta) log(ev.delta); });
```

#### `host.ai.open_with_prompt`

携带提示词打开宿主 AI 面板。

权限与前置条件：`ai:complete`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `prompt` | `string` | ✓ | 必填非空白提示词，trim 后上限 128 KiB（131072 字节）。 |
| `note_path` | `string` |  | 关联笔记的笔记本相对路径（禁 :、..、点开头段、反斜杠与 NUL）。 |

返回：`{ ok: true }`

- 仅允许用户触发。打开空白输入框并填入草稿，由用户发送。已有草稿、正在生成或 AI 不可用时报 -32005。

```js
callHost("host.ai.open_with_prompt", { prompt: "Polish this note", note_path: "Inbox.md" });
```

#### `host.ai.status`

查询宿主 AI 的启用状态、就绪状态、当前协议、模型名与多模态/流式/工具能力。

权限与前置条件：`ai:complete`

参数：无（传 `{}`）

返回：`{ enabled: boolean; ready: boolean; streaming: boolean; protocol: "openai" \| "anthropic" \| ""; model: string; supports_images: boolean; supports_audio: boolean; supports_tools: boolean; supports_stream: boolean }`

- 未挂载 AI 服务或未就绪时能力布尔项全为 false、protocol 与 model 为空字符串；调用 host.ai.complete 前建议检查 enabled && ready。
- model 为脱敏纯模型名（绝不暴露 API Key 或 BaseURL）；supports_audio 仅在 OpenAI 协议且就绪时为 true。

```js
const st = callHost("host.ai.status", {});
```

### `host.clipboard.*`

#### `host.clipboard.read`

按需读取系统剪贴板中的纯文本、富文本 HTML、Markdown 或图片。

权限与前置条件：`system:clipboard_read` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `formats` | `Array<"text" \| "html" \| "markdown" \| "image">` |  | 按需读取的格式列表；省略或为空时默认 ["text"]，不会将大图片默认写入 Wasm 沙盒。 |
| `include_html` | `boolean` |  | 便捷开关：为 true 时将 "html" 合并进读取格式列表。 |
| `include_image` | `boolean` |  | 便捷开关：为 true 时将 "image" 合并进读取格式列表。 |

返回：`{ ok: true; text: string; available_formats: Array<"text" \| "html" \| "markdown" \| "image">; html?: string; markdown?: string; image_base64?: string; image_mime?: string; image_width?: number; image_height?: number; image_bytes?: number }`

- 必须在用户触发的 plugin.action、plugin.command 或 plugin.stage_action 中调用，且 Block 窗口处于聚焦态，否则报 -32007；无参或传 {} 仅读纯文本，完全兼容旧调用。
- 上限：text/markdown ≤ 512 KiB、html ≤ 2 MiB、image 原始字节 ≤ 10 MiB，超限或非合法 UTF-8/图片时报 -32002；仅请求 ["image"] 且剪贴板无文本时正常返回 text: "" 与图片字段。
- macOS 兼容 public.png 与 public.tiff（自动转 PNG），Windows/Linux 支持 PNG/JPEG/WebP/GIF；调用前可查 host.system.capabilities 的 clipboard_html 与 clipboard_image。

```js
const { text, html, available_formats } = callHost("host.clipboard.read", { include_html: true });
```

#### `host.clipboard.write`

向系统剪贴板写入纯文本、富文本 HTML（自动配纯文本兜底）、Markdown 或图片。

权限与前置条件：`system:clipboard_write` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `text` | `string` |  | 纯文本，合法 UTF-8，最多 512 KiB，禁止 NUL。 |
| `html` | `string` |  | 富文本 HTML，合法 UTF-8，最多 2 MiB，禁止 NUL；未同时传 text 时宿主会自动提取干净纯文本兜底配对写入。 |
| `markdown` | `string` |  | Markdown 文本，合法 UTF-8，最多 512 KiB，禁止 NUL。 |
| `image_base64` | `string` |  | 图片 Base64（与 image_path 互斥），解码后 ≤ 10 MiB，仅支持 PNG/JPEG/WebP/GIF，非 PNG 自动转标准 PNG 写入。 |
| `image_path` | `string` |  | 本地图片路径（与 image_base64 互斥），≤ 10 MiB；笔记本相对路径另需 notes:read，外部已授权绝对路径另需 system:fs。 |
| `notebook_root` | `string` |  | 配合笔记本相对 image_path 使用的已注册笔记本绝对路径；省略为当前笔记本。 |

返回：`{ ok: true; formats: Array<"text" \| "html" \| "markdown" \| "image"> }`

- 至少提供 text、html、markdown、image_base64、image_path 之一；必须在用户交互动作且窗口聚焦时调用（否则报 -32007）；旧的 { text } 调用 100% 兼容。
- 单次原始 JSON 入参上限 20 MiB；图片经魔数与完整图像解码校验（拒绝伪装脚本/HTML），非 PNG 统一转 PNG 保证跨端可粘贴；调用前可查 host.system.capabilities 的 clipboard_html 与 clipboard_image。

```js
callHost("host.clipboard.write", { html: "<h1>Title</h1><p>Hello <b>Block</b></p>" });
```

### `host.commands.*`

#### `host.commands.execute`

在用户触发的操作中执行一条允许的命令，等到命令完成。

权限与前置条件：`commands:execute` + 前台用户操作

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `command_id` | `string` | ✓ | 使用 host.commands.list 返回的可用命令 ID。 |
| `plugin_id` | `string` |  | 内置命令省略此项，调用其他插件时使用列表里的 plugin_id。 |

返回：`{ ok: true }`

- 跨插件调用只传 context.source = "plugin" 和 caller_plugin_id。目标不继承用户交互授权，不能继续调用命令。宿主不转交参数、路径、选区、命令结果中的消息和剪贴板操作。
- 目标的敏感权限只能是调用方也有的 notes:read、notes:write、notes:path、editor:read、editor:write、commands:execute。拒绝自调用、隐藏或不可用命令。目标繁忙报 -32006，不排队。跨插件最多 15 秒，仍受调用方剩余时间限制。

```js
callHost("host.commands.execute", { command_id: "find" });
callHost("host.commands.execute", { plugin_id: "my-tool", command_id: "refresh" });
```

#### `host.commands.list`

列出可调用的内置命令和其他插件主动开放的可见命令。

权限与前置条件：`commands:execute`

参数：无（传 `{}`）

返回：`{ commands: Array<{ plugin_id?: string; command_id: string; title: string; available: boolean; reason?: string }> }`

- 检查 host_commands。commands:execute 需要用户授权，注册菜单的 ui:commands 不授予执行权。available 为 false 时查看 reason，执行时再次检查。
- 内置命令没有 plugin_id，支持 toggle_sidebar、command_palette、find、zoom_in、zoom_out、zoom_reset。其他插件须在 contributes.commands 对应项声明 allow_plugin_calls: true。隐藏、禁用、未开放和自己的命令不列出。

```js
const { commands } = callHost("host.commands.list", {});
```

### `host.crypto.*`

#### `host.crypto.decrypt`

使用 AES-256-GCM 解密并校验认证标签。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `algorithm` | `"aes-256-gcm"` |  | 仅支持 "aes-256-gcm"（省略默认）。 |
| `ciphertext_base64` | `string` | ✓ | 含 16 字节 GCM 标签的 Base64 密文。 |
| `nonce_base64` | `string` | ✓ | 严格 12 字节的 Base64 nonce。 |
| `key_base64` | `string` |  | 严格 32 字节 Base64 密钥；与 password 二选一必填。 |
| `password` | `string` |  | 非空口令（须配合 salt_base64 与 iterations）；与 key_base64 二选一必填。 |
| `salt_base64` | `string` |  | password 模式必填，加密时返回的 Base64 盐值。 |
| `iterations` | `number` |  | password 模式必填，PBKDF2 轮数 10000–600000。 |
| `aad_text` | `string` |  | 可选 UTF-8 附加认证数据（须与加密一致，与 aad_base64 互斥）。 |
| `aad_base64` | `string` |  | 可选 Base64 附加认证数据（须与加密一致，与 aad_text 互斥）。 |

返回：`{ plaintext_base64: string; plaintext_text?: string; is_utf8: boolean }`

- 免权限；密钥/口令错误、密文或 AAD 任意篡改均统一返回 -32004（decryption failed: authentication failed）；仅当明文为有效 UTF-8 时提供 plaintext_text。

```js
const dec = callHost("host.crypto.decrypt", { ciphertext_base64: enc.ciphertext_base64, nonce_base64: enc.nonce_base64, password: "pass", salt_base64: enc.salt_base64, iterations: enc.iterations });
```

#### `host.crypto.derive_key`

使用 PBKDF2-SHA256 或 HKDF-SHA256 派生对称密钥。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `algorithm` | `"pbkdf2-sha256" \| "hkdf-sha256"` | ✓ | 派生算法（大小写不敏感）。 |
| `password` | `string` |  | 口令明文；与 key_text、key_base64 三选一必填。 |
| `key_text` | `string` |  | UTF-8 输入密钥；与 password、key_base64 三选一必填。 |
| `key_base64` | `string` |  | Base64 输入密钥；与 password、key_text 三选一必填。 |
| `salt_base64` | `string` |  | 可选 Base64 盐值；省略时宿主自动生成 16 字节随机盐并返回。 |
| `info_text` | `string` |  | 仅 hkdf-sha256 可选，UTF-8 上下文信息（与 info_base64 互斥）。 |
| `info_base64` | `string` |  | 仅 hkdf-sha256 可选，Base64 上下文信息（与 info_text 互斥）。 |
| `iterations` | `number` |  | 仅 pbkdf2-sha256 可选，迭代次数 10000–600000，默认 210000。 |
| `length` | `number` |  | 输出密钥字节数 16–64，默认 32。 |

返回：`{ algorithm: "pbkdf2-sha256" \| "hkdf-sha256"; key_base64: string; key_hex: string; salt_base64: string; iterations?: number; length: number }`

- 免权限；pbkdf2-sha256 不允许空盐，iterations 仅在 pbkdf2-sha256 时返回。

```js
const k = callHost("host.crypto.derive_key", { algorithm: "pbkdf2-sha256", password: "secret", length: 32 });
```

#### `host.crypto.encrypt`

使用 AES-256-GCM 认证加密明文（随机 nonce 由宿主强制生成）。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `algorithm` | `"aes-256-gcm"` |  | 仅支持 "aes-256-gcm"（省略默认）。 |
| `plaintext_text` | `string` |  | UTF-8 明文（≤ 16 MiB）；与 plaintext_base64 二选一必填。 |
| `plaintext_base64` | `string` |  | Base64 明文（解码后 ≤ 16 MiB）；与 plaintext_text 二选一必填。 |
| `key_base64` | `string` |  | 严格 32 字节 Base64 密钥；与 password 二选一必填。 |
| `password` | `string` |  | 非空口令（宿主自动生成 16 字节随机盐并经 PBKDF2-SHA256 派生）；与 key_base64 二选一必填。 |
| `iterations` | `number` |  | 仅 password 模式可选，PBKDF2 轮数 10000–600000，默认 210000。 |
| `aad_text` | `string` |  | 可选 UTF-8 附加认证数据（≤ 64 KiB，与 aad_base64 互斥）。 |
| `aad_base64` | `string` |  | 可选 Base64 附加认证数据（≤ 64 KiB，与 aad_text 互斥）。 |

返回：`{ algorithm: "aes-256-gcm"; ciphertext_base64: string; nonce_base64: string; kdf?: "pbkdf2-sha256"; salt_base64?: string; iterations?: number }`

- 免权限；绝不接受外部传入 nonce/iv，每次调用都由宿主机 crypto/rand 生成全新 12 字节 nonce；禁止 ECB/CBC 等不安全模式。

```js
const enc = callHost("host.crypto.encrypt", { plaintext_text: "hello", password: "pass" });
```

#### `host.crypto.hash`

计算文本、Base64 或授权文件的 SHA/MD5 哈希摘要。

权限与前置条件：无需权限（传 `file_path` 需 `system:fs`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `algorithm` | `"sha1" \| "sha256" \| "sha512" \| "md5"` | ✓ | 哈希算法（大小写不敏感）。 |
| `text` | `string` |  | UTF-8 文本；与 base64、file_path 三选一必填。 |
| `base64` | `string` |  | Base64 数据；与 text、file_path 三选一必填。 |
| `file_path` | `string` |  | 授权可读普通文件绝对路径（传此项须具备 system:fs）；与 text、base64 三选一必填。 |

返回：`{ algorithm: "sha1" \| "sha256" \| "sha512" \| "md5"; hex: string; base64: string; size: number }`

- 传 text 或 base64 时免权限；传 file_path 时在宿主机流式计算（不占 Wasm 内存），但须声明 system:fs。

```js
const { hex } = callHost("host.crypto.hash", { algorithm: "sha256", text: "abc" });
```

#### `host.crypto.hmac`

计算 SHA-1 / SHA-256 / SHA-512 HMAC 签名。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `algorithm` | `"sha1" \| "sha256" \| "sha512"` | ✓ | 不支持 md5；大小写不敏感。 |
| `key_text` | `string` |  | UTF-8 密钥；与 key_base64 二选一必填。 |
| `key_base64` | `string` |  | Base64 密钥；与 key_text 二选一必填。 |
| `data_text` | `string` |  | UTF-8 消息；与 data_base64 二选一必填。 |
| `data_base64` | `string` |  | Base64 消息；与 data_text 二选一必填。 |

返回：`{ algorithm: "sha1" \| "sha256" \| "sha512"; hex: string; base64: string }`

- 免权限；密钥与消息各自必须且只能提供一种编码，且不支持 md5。

```js
const { hex } = callHost("host.crypto.hmac", { algorithm: "sha256", key_text: k, data_text: msg });
```

#### `host.crypto.random_bytes`

使用系统安全随机源生成指定长度的随机字节。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `length` | `number` | ✓ | 字节数，范围 1–4096。 |

返回：`{ base64: string; hex: string; length: number }`

- 免权限；由宿主机 crypto/rand 生成，适合密钥、盐值与随机令牌。

```js
const { base64: key } = callHost("host.crypto.random_bytes", { length: 32 });
```

#### `host.crypto.random_uuid`

生成随机 RFC 4122 v4 UUID。

权限与前置条件：无需权限

参数：无（传 `{}`）

返回：`{ uuid: string }`

- 免权限；格式为小写 36 字符 UUID v4（如 xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx）。

```js
const { uuid } = callHost("host.crypto.random_uuid", {});
```

### `host.editor.*`

#### `host.editor.insert`

在笔记中插入原生块，或修改当前源码和表格选区。

权限与前置条件：`editor:write`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `text` | `string` | ✓ | 必填字符串，上限 4 MiB。源码按原文写入，表格单格传字符串，多格传形状完全一致的 TSV。 |
| `expected_selection` | `string` |  | 使用上次读取的 selection_token。源码和表格必须有令牌，斜杠和文件右键命令可使用触发时绑定的令牌。目标变化报 -32006。 |
| `note` | `string` |  | 目标笔记相对路径；省略时默认指向触发当前命令的笔记。 |
| `mode` | `"replace" \| "insert"` |  | 默认 "replace" 替换选区；"insert" 折叠到选区末尾插入。 |

返回：`{ ok: true }`

- 插入后尝试保存。冲突报 -32006，目标不可用或活动笔记已改变报 -32004，无 UI 后端报 -32005。
- 若命令上下文目标是文件夹且未显式传 note，不会回退到其他标签页，直接报 -32004。

```js
const sel = callHost("host.editor.selection", {});
if (sel.text && sel.selection_token) {
  callHost("host.editor.insert", { note: sel.note, text: "Updated", mode: "replace", expected_selection: sel.selection_token });
}
```

#### `host.editor.selection`

读取当前 Markdown 正文、源码或表格选区。

权限与前置条件：`editor:read`

参数：无（传 `{}`）

返回：`{ kind: 'markdown' \| 'source' \| 'table'; note: string; text: string; has_focus: boolean; selection_token: string; read_only?: boolean; row?: number; column?: number; sheet?: string }`

- 检查 file_editor。源码返回所选原文。表格单格直接返回显示值，多格按显示顺序组成 TSV。活动单元格的 row、column 按文件顺序从 1 起算。工作簿另有 sheet。
- 异步改写前保存 selection_token，替换时作为 host.editor.insert 的 expected_selection 传回。没有令牌时只预览。
- editor:read 属于敏感权限须在 manifest 声明；编辑器不可用或无界面环境报 -32005。

```js
const sel = callHost("host.editor.selection", {});
```

### `host.exec.*`

#### `host.exec.run`

无 Shell 运行白名单命令行程序并捕获输出。

权限与前置条件：`system:exec` + 程序须在 `manifest.exec_allowlist`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `program` | `string` | ✓ | 裸可执行文件名（无路径分隔符），须在 manifest.exec_allowlist 中（区分大小写）。 |
| `args` | `string[]` |  | 最多 256 项，不能包含 NUL 字节。 |
| `cwd` | `string` |  | 授权目录内的工作目录绝对路径；省略默认为插件 data_dir。 |
| `env` | `Record<string, string>` |  | 仅透传 LANG/LC_*/TZ/TERM/NO_COLOR/CLICOLOR*/GIT_AUTHOR_*/GIT_COMMITTER_* 及最多 16 条安全 GIT_CONFIG_*；强制 GIT_TERMINAL_PROMPT=0。 |
| `stdin` | `string` |  | 写入子进程标准输入的文本。 |
| `timeout_ms` | `number` |  | 超时毫秒（>= 0）；0/省略取 30000，上限钳制 120000。 |
| `max_output_bytes` | `number` |  | stdout/stderr 各自截断上限（>= 0）；0/省略取 1 MiB，上限钳制 8 MiB。 |

返回：`{ exit_code: number; stdout: string; stderr: string; stdout_truncated: boolean; stderr_truncated: boolean; timed_out: boolean }`

- 非零退出码或超时都会正常返回对象（超时时 timed_out: true, exit_code: -1），仅找不到程序或启动失败报 -32005。
- exec_allowlist 禁止 Shell 与脚本解释器（sh、bash、zsh、cmd、powershell、python*、node、perl、ruby、osascript）；子进程仅继承宿主的 PATH/HOME/LANG/LC_ALL 与允许的 env 覆盖项。

```js
const out = callHost("host.exec.run", { program: "git", args: ["status", "--short"], cwd: repoDir });
```

### `host.fs.*`

#### `host.fs.atomic_swap`

交换同一目录下两个授权文件的内容。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path_a` | `string` | ✓ | 第一个文件的宿主机绝对路径。 |
| `path_b` | `string` | ✓ | 第二个文件的宿主机绝对路径（须与 path_a 同目录且不同）。 |
| `expected_root` | `string` |  | 期望授权目录根路径；传入时必须同时传 expected_root_identity。 |
| `expected_root_identity` | `string` |  | 期望目录根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; atomic: boolean; path_a: string; path_b: string }`

- macOS 用 renameatx_np、Linux 用 renameat2 原生原子交换（atomic: true）；不支持时退化为三步临时文件重命名（atomic: false）。

```js
callHost("host.fs.atomic_swap", { path_a: fileA, path_b: fileB });
```

#### `host.fs.copy`

宿主机流式原子复制普通文件（不经过 Wasm 内存）。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `from` | `string` | ✓ | 源普通非符号链接文件的宿主机绝对路径（可读授权即可）。 |
| `to` | `string` | ✓ | 目标路径（须在可写目录授权内，且不能等于 from）。 |
| `overwrite` | `boolean` |  | 是否覆盖已存在的目标普通文件（默认 false）。 |
| `mkdir_parents` | `boolean` |  | 是否自动创建缺失的目标父目录（默认 false）。 |
| `expected_root` | `string` |  | 期望目标授权目录根路径；传入时必须同时传 expected_root_identity。 |
| `expected_root_identity` | `string` |  | 期望目标目录根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; from: string; to: string; size: number }`

- 仅支持普通非符号链接文件，不支持复制目录；通过临时文件写后原子重命名落地。

```js
callHost("host.fs.copy", { from: srcPath, to: dstPath, overwrite: true });
```

#### `host.fs.create_asset_url`

为舞台或查看器 WebView 签发同源零拷贝 Range 流式 URL。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 授权可读普通非符号链接文件的宿主机绝对路径。 |
| `mime_type` | `string` |  | 自定义 Content-Type（≤ 128 字符，无 CR/LF/NUL）；省略时按后缀推断。 |

返回：`{ ok: true; url: string; path: string; name: string; size: number; mime_type: string }`

- 返回 `/__asset/<token>/<escaped-name>`，支持 HTTP Range 且无 Content-Disposition: attachment；每插件池上限 256 个（FIFO），停用/卸载自动吊销。
- 禁止为 data_dir 下受保护宿主文件签发链接（-32001）；无资产服务环境报 -32005。

```js
const { url } = callHost("host.fs.create_asset_url", { path: pdfAbsPath });
```

#### `host.fs.delete`

删除授权范围内的文件或目录。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 目标文件或目录的宿主机绝对路径（禁删授权根目录本身）。 |
| `recursive` | `boolean` |  | 为 true 时递归删除非空目录（默认 false）。 |
| `expected_root` | `string` |  | 期望授权目录根路径；传入时必须同时传 expected_root_identity。 |
| `expected_root_identity` | `string` |  | 期望目录根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; path: string }`

- 删除插件 data_dir 内文件建议优先用 host.fs.delete_data；禁止删除授权根目录或受保护宿主文件（-32001）。

```js
callHost("host.fs.delete", { path: tmpFile });
```

#### `host.fs.delete_data`

不跟随符号链接地安全删除插件 data_dir 内的文件或目录。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 插件 data_dir 内的宿主机绝对路径（禁含 .. 及 data_dir 本身）。 |
| `recursive` | `boolean` |  | 为 true 时递归删除目录树（深度上限 64 层，默认 false）。 |

返回：`{ ok: true; deleted: boolean; path: string }`

- 沿启动时打开的 data_dir 句柄逐级校验并拒绝符号链接/junction（-32004）与受保护宿主文件（-32001）。
- 目标不存在时幂等返回 { ok: true, deleted: false, path }。

```js
callHost("host.fs.delete_data", { path: cacheDir, recursive: true });
```

#### `host.fs.list`

列出授权目录内的文件与子目录（支持递归与游标分页）。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 授权目录的宿主机绝对路径（单文件授权报 -32602）。 |
| `recursive` | `boolean` |  | 是否递归遍历子目录（默认 false）。 |
| `cursor` | `string` |  | 分页游标：传上次返回的 next_cursor 数字下标或路径起点。 |
| `limit` | `number` |  | 单页条数（>= 0）；0 或省略表示返回全量。 |

返回：`{ path: string; entries: Array<{ exists: true; path: string; name: string; is_dir: boolean; is_regular: boolean; is_symlink: boolean; size: number; mod_time: string; mod_time_ms: number; is_icloud_placeholder: boolean; rel_path?: string }>; total: number; truncated: boolean; has_more: boolean; next_cursor: string }`

- 结果按 path 升序排列；recursive: true 时每项附带相对目录路径 rel_path（"/" 分隔）。
- 与 host.notes.list 不同，本方法不会跳过 .git 等点开头目录和符号链接（is_symlink: true）；扫描笔记本附件时须自行过滤。

```js
const page = callHost("host.fs.list", { path: dir, recursive: true, limit: 200 });
```

#### `host.fs.list_grants`

列举插件当前已授权目录、data_dir、downloads_dir 与可访问笔记本。

权限与前置条件：`system:fs`（笔记本列表另需 `notes:read`/`notes:write`）

参数：无（传 `{}`）

返回：`{ grants: Array<{ path: string; is_dir: boolean; source?: string; granted_at?: string; read_only?: boolean; strict?: boolean }>; data_dir: string; downloads_dir: string; notebooks: Array<{ path: string; writable: boolean }> }`

- notebooks 仅在同时持有 notes:read 或 notes:write 权限时填充（持 notes:write 时 writable 为 true）。

```js
const g = callHost("host.fs.list_grants", {});
```

#### `host.fs.mkdir`

在可写目录授权范围内创建目录。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 要创建的目录宿主机绝对路径。 |
| `recursive` | `boolean` |  | 为 true 时递归创建父目录（默认 false）。 |
| `parents` | `boolean` |  | recursive 的兼容别名（任一为 true 即递归创建）。 |

返回：`{ ok: true; path: string }`

- 单文件授权报 -32602；若 path 本身就是授权根目录则直接返回 { ok: true, path }。

```js
callHost("host.fs.mkdir", { path: exportDir, recursive: true });
```

#### `host.fs.read`

读取授权普通文件的内容（支持 UTF-8/Base64 与 offset/length 分片）。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 授权可读普通文件的宿主机绝对路径。 |
| `encoding` | `"utf8" \| "base64"` |  | 默认 "utf8"；二进制文件须传 "base64"。 |
| `max_bytes` | `number` |  | 上限保护（>= 0）；未传 offset/length 且文件超过此值报 -32004。 |
| `offset` | `number` |  | 起始字节偏移（>= 0）。 |
| `length` | `number` |  | 本次读取字节长度（>= 0）。 |

返回：`{ path: string; encoding: "utf8"; content: string; size: number; offset: number; total_size: number; eof: boolean } \| { path: string; encoding: "base64"; content_base64: string; size: number; offset: number; total_size: number; eof: boolean }`

- 单次 RPC 负载上限为 UTF-8 96 MiB / Base64 72 MiB；大文件请用 offset/length 分块或用 host.fs.create_asset_url。
- encoding 为 "utf8" 时若内容含非法 UTF-8 字节会报 -32004。

```js
const chunk = callHost("host.fs.read", { path: absPath, encoding: "base64", offset: 0, length: 65536 });
```

#### `host.fs.rename`

在可写目录授权范围内重命名或移动文件与目录。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `from` | `string` | ✓ | 源路径（须在可写目录授权内，不能是根目录本身）。 |
| `to` | `string` | ✓ | 目标路径（须在可写目录授权内，不能是根目录本身）。 |
| `overwrite` | `boolean` |  | 是否覆盖已存在目标（默认 false，存在时报 -32004）。 |
| `mkdir_parents` | `boolean` |  | 是否自动创建缺失的目标父目录（默认 false）。 |
| `expected_root` | `string` |  | 期望目标授权目录根路径；传入时必须同时传 expected_root_identity。 |
| `expected_root_identity` | `string` |  | 期望目标目录根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; from: string; to: string }`

- 两端都必须位于目录授权内（单文件授权报 -32602）；跨授权根移动仅支持普通非符号链接文件（流式复制后删源）。
- 直接重命名笔记本内 .md 笔记会绕过脏编辑器校验、反链更新和打开标签追踪；改名或移动笔记请改用 host.notes.rename。

```js
callHost("host.fs.rename", { from: oldPath, to: newPath, overwrite: true });
```

#### `host.fs.save_download`

把文本、Base64 或授权文件保存到 downloads_dir，重名自动编号。

权限与前置条件：`system:fs`（传 `reveal: true` 另需 `system:open`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `filename` | `string` |  | 相对 downloads_dir 的文件名或子路径（≤ 512 字节，禁 \/:/./../点开头段）；与 name 二选一必填。 |
| `name` | `string` |  | filename 的兼容别名（仅 filename 为空时生效）。 |
| `content` | `string` |  | UTF-8 文本；与 content_base64、from_path 三选一必填。 |
| `content_base64` | `string` |  | Base64 内容；与 content、from_path 三选一必填。 |
| `from_path` | `string` |  | 授权可读普通文件的宿主机绝对路径（宿主机直拷）；与 content、content_base64 三选一必填。 |
| `reveal` | `boolean` |  | 保存后是否在文件管理器中高亮定位（为 true 时须额外声明 system:open 权限）。 |

返回：`{ ok: true; path: string; name: string; size: number; revealed: boolean }`

- 重名时自动加 " 2"、" 3" 后缀（最多尝试 9999 次）绝不覆盖；from_path 不经 Wasm 内存。
- 传 reveal: true 但未声明 system:open 报 -32001；非交互或未聚焦时 revealed 为 false。

```js
callHost("host.fs.save_download", { filename: "summary.md", content: md, reveal: true });
```

#### `host.fs.stat`

查询授权路径的文件元数据、root_identity 与 iCloud 占位状态。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 授权范围内的宿主机绝对路径。 |
| `lstat` | `boolean` |  | 设为 true 时不跟随末尾符号链接（默认 false）。 |

返回：`{ exists: false; path: string } \| { exists: true; path: string; name: string; is_dir: boolean; is_regular: boolean; is_symlink: boolean; size: number; mod_time: string; mod_time_ms: number; is_icloud_placeholder: boolean; root_identity?: string }`

- 目标不存在时不报错，返回 { exists: false, path }；目标为目录时额外返回 root_identity（"dev:ino"）。

```js
const st = callHost("host.fs.stat", { path: absPath });
```

#### `host.fs.write`

向授权路径写入文本或二进制数据（支持原子替换、偏移覆盖与追加）。

权限与前置条件：`system:fs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 可写授权范围内的宿主机绝对路径（不能覆盖授权根目录本身）。 |
| `content` | `string` |  | UTF-8 文本；与 content_base64 必须且只能传其一。 |
| `content_base64` | `string` |  | Base64 数据；与 content 必须且只能传其一。 |
| `atomic` | `boolean` |  | 通过临时文件原子替换（仅目录授权有效，默认 false）；不可与 append/offset 同用。 |
| `append` | `boolean` |  | 追加到末尾（默认 false）；不可与 offset/atomic 同用。 |
| `offset` | `number` |  | 从指定字节偏移（>= 0）覆盖写入；不可与 append/atomic 同用。 |
| `mkdir_parents` | `boolean` |  | 自动创建缺失父目录（仅目录授权有效，默认 false）。 |
| `expected_root` | `string` |  | 期望授权目录根路径；传入时必须同时传 expected_root_identity。 |
| `expected_root_identity` | `string` |  | 期望目录根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; path: string; size: number; total_size: number }`

- 禁止修改 data_dir 下的 granted-paths.json、scheduler.json、state.json（报 -32001）。

```js
callHost("host.fs.write", { path: outPath, content: "hello\n", append: true, mkdir_parents: true });
```

### `host.http.*`

#### `host.http.request`

由宿主代发 HTTP(S) 请求，支持文件流式上传与落盘。

权限与前置条件：`network`（受 `network_domains` 约束；文件流转另需 `system:fs`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `url` | `string` | ✓ | http/https URL；若配置了 manifest.network_domains 则须匹配白名单（-32001）。 |
| `method` | `"GET" \| "POST" \| "PUT" \| "DELETE" \| "HEAD" \| "PATCH" \| "OPTIONS" \| "PROPFIND" \| "MKCOL" \| "MOVE" \| "COPY"` |  | 默认 "GET"。 |
| `headers` | `Record<string, string>` |  | 禁含 CR/LF/NUL；自定义 Host 头会被静默忽略。 |
| `body` | `string` |  | UTF-8 请求体；与 body_base64、body_file_path 最多传其一。 |
| `body_base64` | `string` |  | Base64 请求体；与 body、body_file_path 最多传其一。 |
| `body_file_path` | `string` |  | 待流式上传文件的绝对路径（须另具 system:fs）；与前两项互斥。 |
| `save_to_path` | `string` |  | 响应体直接流式写入该授权绝对路径（须另具 system:fs）。 |
| `mkdir_parents` | `boolean` |  | 搭配 save_to_path 创建缺失父目录（默认 false）。 |
| `response_encoding` | `"utf8" \| "base64" \| "none"` |  | 传 save_to_path 时默认 "none"，否则默认 "utf8"。 |
| `timeout_ms` | `number` |  | 超时毫秒（>= 0）；0/省略取 30000，上限钳制 120000。 |
| `max_response_bytes` | `number` |  | 最大响应字节数（>= 0）；0/省略取 16 MiB，上限钳制 64 MiB。 |

返回：`{ status: number; headers: Record<string, string>; bytes: number; final_url: string; body?: string; body_base64?: string; saved_path?: string }`

- 最多跟随 9 次重定向（第 10 次失败），跨源会剥离 Authorization/Proxy-Authorization/Cookie；非 2xx 状态码照常返回，headers 键全部转小写；整包缓冲返回，不支持流式 SSE（调用本地模型请传 stream: false）。
- SSRF 防线永禁未指定/链路本地 IP；配置 network_domains 时禁止外部域名解析到私网或回环 IP，但清单显式允许的 localhost / *.localhost 与字面 IP（如 127.0.0.1:11434）可用于本地或局域网服务；使用 body_file_path 或 save_to_path 须额外声明 system:fs。

```js
const r = callHost("host.http.request", { method: "GET", url: "https://api.example.com/v1/items" });
```

### `host.log.*`

#### `host.log`

追加结构化诊断日志到宿主 logs/block.log。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `entries` | `Array<{ level?: "info" \| "warn" \| "warning" \| "error"; event?: string; notebook_root?: string; path?: string; protocol?: string; detail?: string }>` | ✓ | 单次最多 200 条（超出截断）；每个字段压成单行并截断至 400 字节。 |

返回：`{ ok: true }`

- 严禁把笔记正文、密码或 Token 等敏感内容写进日志。
- level 省略或未知时按 info 记录；传笔记本相对 path 时会自动解析为绝对路径参与脱敏。

```js
callHost("host.log", { entries: [{ level: "info", event: "sync.done", detail: "3 files" }] });
```

### `host.menubar.*`

#### `host.menubar.set`

更新系统菜单栏图标的文字、提示与动态菜单项。

权限与前置条件：`ui:menubar`（默认放行，免声明）+ `contributes.menubar_items`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.menubar_items 声明。 |
| `title` | `string` |  | 图标旁短文字，最多 16 字符且禁 Emoji；传 "" 清空。 |
| `tooltip` | `string` |  | 悬停提示，最多 200 字符；传 "" 恢复清单默认值。 |
| `menu` | `Array<{ id?: string; title?: string; subtitle?: string; command?: string; payload?: string; disabled?: boolean; separator?: boolean }>` |  | 最多 20 项，显示在静态菜单下方；普通项 title 必填（≤ 60 字）、subtitle ≤ 80 字、payload 为 UTF-8 字符串且 ≤ 4096 字节，command 须已声明（省略自动置灰）；分隔线传 { separator: true }。 |
| `clear_menu` | `boolean` |  | 为 true 时清空全部动态菜单项（优先于 menu）。 |

返回：`{ ok: true }`

- ui:menubar 默认放行，无需在 manifest 声明；但必须先在 contributes.menubar_items 声明该 id。
- 仅内存态，应用重启或插件重载后重置；单次入参上限 512 KiB；动态菜单项的 subtitle/payload/disabled 仅本方法支持，静态清单菜单没有。
- 拖放文件或图片到菜单栏图标（menubar_drop）仅 macOS 支持。

```js
callHost("host.menubar.set", { id: "quick", title: "3", menu: [{ id: "m1", title: "Recent upload", subtitle: "2m ago", command: "open_item", payload: "abc" }] });
```

### `host.mindmap.*`

#### `host.mindmap.layout`

更改当前画布页的布局，记录撤销并返回新快照。

权限与前置条件：`editor:read` + `editor:write` + 前台用户操作

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `expected_selection` | `string` | ✓ | 传回上次导图调用的 selection_token。会话、版本、活动导图、画布页或选区变化时重新读取。 |
| `layout` | `"both" \| "right" \| "left" \| "timeline" \| "org"` | ✓ |  |

返回：`{ note: string; block: number; sheet: number; layout: "both" \| "right" \| "left" \| "timeline" \| "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

- 写入 Markdown 导图元数据。草稿留在编辑器内，已有文件会尝试保存。只读、正在编辑或协作锁定时拒绝。选区过期或保存冲突报 -32006，请重新读取。

```js
const map = callHost("host.mindmap.selection", {});
callHost("host.mindmap.layout", { expected_selection: map.selection_token, layout: "org" });
```

#### `host.mindmap.select`

更新活动导图的选区并返回新快照，不修改文件。

权限与前置条件：`editor:read` + `editor:write` + 前台用户操作

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `expected_selection` | `string` | ✓ | 传回上次导图调用的 selection_token。会话、版本、活动导图、画布页或选区变化时重新读取。 |
| `node_ids` | `number[]` | ✓ | 首项为主选。传 [] 清空。节点必须可见且不重复，否则整次拒绝。 |

返回：`{ note: string; block: number; sheet: number; layout: "both" \| "right" \| "left" \| "timeline" \| "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

```js
const map = callHost("host.mindmap.selection", {});
callHost("host.mindmap.select", { expected_selection: map.selection_token, node_ids: [map.nodes[0].id] });
```

#### `host.mindmap.selection`

读取当前内嵌或全屏思维导图画布的选区和布局。

权限与前置条件：`editor:read`（读取未选中节点文字另需 `notes:read`）

参数：无（传 `{}`）

返回：`{ note: string; block: number; sheet: number; layout: "both" \| "right" \| "left" \| "timeline" \| "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

- 检查 mindmap_selection。block 和 sheet 从 1 起算。nodes 按文档顺序列出未被折叠隐藏的节点，中心主题的 parent_id 为 0。只返回选中节点的 text，另有 notes:read 时可读笔记本内该画布的其他可见标题。
- selected_ids 首项为主选，空数组表示未选。ID 只在当前画布快照内有效。无活动画布、源码或大纲视图报 -32005。

```js
const map = callHost("host.mindmap.selection", {});
```

### `host.notebooks.*`

#### `host.notebooks.data_dir`

获取或创建指定笔记本在插件 data_dir 下的专属目录。

权限与前置条件：`notes:read`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | 笔记本 ID（5 个选择器参数任传其一，优先级最高）。 |
| `notebook_id` | `string` |  | id 的兼容别名（第 2 优先级）。 |
| `path` | `string` |  | 已注册笔记本绝对路径（第 3 优先级）。 |
| `notebook_root` | `string` |  | path 的兼容别名（第 4 优先级）。 |
| `notebook` | `string` |  | 笔记本 ID 或路径别名（第 5 优先级）。 |

返回：`{ id: string; path: string; previous_paths: string[]; identity_verified: boolean; root_identity?: string }`

- 所有选择器都省略时解析当前活动笔记本；无活动笔记本或选择器未注册报 -32003。
- 返回的 path 为 `<data_dir>/notebooks/<id>`，宿主会自动创建该目录。

```js
const { path: nbDataDir } = callHost("host.notebooks.data_dir", {});
```

#### `host.notebooks.list`

列举已知笔记本的 ID、路径、根身份与激活状态。

权限与前置条件：`notes:read`

参数：无（传 `{}`）

返回：`{ notebooks: Array<{ id: string; path: string; name: string; active: boolean; previous_paths: string[]; identity_verified: boolean; root_identity?: string }> }`

- root_identity 为 "dev:ino" 字符串（不可用时省略），可传给 host.notes.write/trash 的 expected_root_identity。

```js
const { notebooks } = callHost("host.notebooks.list", {});
```

### `host.notes.*`

#### `host.notes.active`

获取当前活动标签的笔记本相对路径。

权限与前置条件：`notes:read`

参数：无（传 `{}`）

返回：`{ path: string }`

- 当前没有打开笔记时返回空字符串 ""。

```js
const { path } = callHost("host.notes.active", {});
```

#### `host.notes.list`

列出已注册笔记本内全部可见 Markdown 笔记。

权限与前置条件：`notes:read`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 已注册笔记本根目录绝对路径；省略为当前笔记本。 |

返回：`{ notes: Array<{ path: string; size: number; mod_time: string }> }`

- 自动跳过 . 开头的隐藏项及非普通文件；mod_time 为 RFC3339 UTC；传入未注册笔记本报 -32003。

```js
const { notes } = callHost("host.notes.list", {});
```

#### `host.notes.open`

在桌面编辑器中打开指定的 Markdown 笔记。

权限与前置条件：`notes:read`（无 UI 环境报 `-32005`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 笔记本根目录；省略为当前笔记本。 |
| `path` | `string` | ✓ | 相对笔记本根目录的既有可见 Markdown 路径。 |

返回：`{ ok: true; path: string }`

- 仅支持 ≤ 16 MiB 的既有普通 Markdown 文件；无界面环境报 -32005。

```js
callHost("host.notes.open", { path: "welcome.md" });
```

#### `host.notes.read`

读取一篇 Markdown 笔记的正文和版本号。

权限与前置条件：`notes:read`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 笔记本根目录；省略为当前笔记本。 |
| `path` | `string` | ✓ | 相对笔记本根目录的可见 Markdown 路径。 |

返回：`{ path: string; content: string; revision: string }`

- revision 是正文的 64 位小写 SHA-256，可传给 host.notes.write 防止覆盖别人的改动。
- 仅支持 ≤ 16 MiB 的合法 UTF-8 Markdown 文件；禁止 :、..、点开头段与符号链接。

```js
const { content } = callHost("host.notes.read", { path: "Inbox.md" });
```

#### `host.notes.rename`

安全重命名或同笔记本内移动 Markdown 笔记，同步更新反链、随行附件与打开标签页。

权限与前置条件：`notes:write`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 笔记本根目录；省略为当前笔记本。 |
| `from_path` | `string` | ✓ | 源笔记相对笔记本根目录的可见 Markdown 路径。 |
| `to_path` | `string` | ✓ | 目标笔记相对笔记本根目录的可见 Markdown 路径。 |
| `expected_revision` | `string` |  | 可选源笔记 SHA-256 校验值；不匹配报 -32006。 |
| `expected_root_identity` | `string` |  | 期望的笔记本根 "dev:ino" 标识；不匹配报 -32008。 |
| `update_backlinks` | `boolean` |  | 是否扫描同笔记本重写指向旧笔记的 Markdown 链接、HTML 链接与双链（默认 true）。 |
| `relocate_assets` | `boolean` |  | 跨目录移动时是否迁移随行静态附件并同步相对路径（默认 true）。 |
| `mkdir_parents` | `boolean` |  | 目标父目录不存在时是否自动创建（默认 false）。 |

返回：`{ ok: true; changed: boolean; from_path: string; to_path: string; updated_backlinks: string[]; skipped_dirty_backlinks: string[]; relocated_assets: number }`

- from_path 与 to_path 精确相等时无害返回 changed: false；仅改大小写（如 foo.md -> Foo.md）在大小写不敏感文件系统上安全生效，不会误报冲突。
- 目标已存在其他文件、源笔记在编辑器中有未保存改动、或 expected_revision 不匹配均报 -32006，绝不覆盖已有笔记。
- 反链更新会跳过代码块、行内代码、HTML 注释和同名歧义裸双链；若引用笔记处于未保存脏态则不写盘并记入 skipped_dirty_backlinks。
- 成功后向其他订阅 events:note_saved 的插件发送 note.deleted、note.saved 及 note.renamed 事件（发起插件自身不收回声）。

```js
callHost("host.notes.rename", { from_path: "Inbox.md", to_path: "archive/Inbox.md", mkdir_parents: true });
```

#### `host.notes.trash`

按指定 revision 无弹窗将笔记本普通文件移入回收站。

权限与前置条件：`notes:write`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 笔记本根目录；省略为当前笔记本。 |
| `path` | `string` | ✓ | 相对笔记本根目录的可见普通文件路径（支持附件等非 Markdown 文件）。 |
| `expected_revision` | `string` | ✓ | 必填非空 SHA-256 校验值；不匹配报 -32006。 |
| `expected_root_identity` | `string` |  | 期望的笔记本根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; trashed: boolean }`

- 文件不存在时幂等返回 { ok: true, trashed: false }；因校验内容哈希，目标文件大小上限为 16 MiB。

```js
callHost("host.notes.trash", { path: doc.path, expected_revision: doc.revision });
```

#### `host.notes.write`

创建或更新笔记本内的 Markdown 笔记。

权限与前置条件：`notes:write`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 笔记本根目录；省略为当前笔记本。 |
| `path` | `string` | ✓ | 相对笔记本根目录的可见 Markdown 路径。 |
| `content` | `string` | ✓ | 必填有效 UTF-8 字符串，上限 16 MiB；清空笔记传 ""（不可省略或传 null）。 |
| `expected_revision` | `string` |  | 内容需要变更时核对 SHA-256 版本，传 "" 只允许新建。不匹配报 -32006。 |
| `expected_root_identity` | `string` |  | 期望的笔记本根 "dev:ino" 标识；不匹配报 -32008。 |

返回：`{ ok: true; changed: boolean }`

- 目标已是相同内容时，可能在核对 expected_revision 前返回 changed: false。只有 changed: true 才能记为本次修改或创建，供后续撤销。
- 不返回新 revision，连续写入同一笔记前必须重调 host.notes.read 获取最新 revision。
- 编辑器有未保存修改或并发冲突报 -32006；超 16 MiB 或遇到符号链接报 -32004。

```js
callHost("host.notes.write", { path: doc.path, content: next, expected_revision: doc.revision });
```

### `host.perf.*`

#### `host.perf.snapshot`

获取宿主 CPU、内存占用与 7 类磁盘空间快照。

权限与前置条件：`notes:read`（检查 `host_perf`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `refresh_disk` | `boolean` |  | 为 true 时重新扫描磁盘占用；默认 false 返回缓存。 |

返回：`{ cpu_percent: number; rss_bytes: number; total_bytes: number; last_scan: string; scan_error?: string; categories: Array<{ id: string; label: string; detail: string; bytes: number; file_count?: number; entries?: Array<{ name: string; path?: string; bytes: number; count?: number }> }> }`

- 调用前可检查 ui_capabilities 的 host_perf；无界面（CLI）环境不可用，返回 -32005。
- categories 固定包含 7 类：notes、assets、history、recovery、ai_sessions、logs、config。

```js
const snap = callHost("host.perf.snapshot", { refresh_disk: false });
```

### `host.scheduler.*`

#### `host.scheduler.list`

列出当前插件已注册的全部后台定时任务。

权限与前置条件：`events:system`

参数：无（传 `{}`）

返回：`{ jobs: Array<{ id: string; interval_sec: number; event: string; require_network?: boolean; run_on_wake?: boolean; run_on_network_restore?: boolean; run_on_focus?: boolean; registered_at?: string; last_run_at?: string }> }`

- 无任务时返回 { jobs: [] }。

```js
const { jobs } = callHost("host.scheduler.list", {});
```

#### `host.scheduler.register`

注册或更新周期、唤醒、联网或聚焦触发的后台任务。

权限与前置条件：`events:system`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$；同 ID 覆盖更新；最多 32 个任务。 |
| `interval_sec` | `number` |  | 轮询间隔秒数，自动钳制在 60..86400（省略或 < 60 按 60 秒）。 |
| `event` | `string` |  | 投递给 plugin.event 的事件名（同 id 正则）；省略默认 "scheduler.tick"。 |
| `require_network` | `boolean` |  | 为 true 时仅在宿主机在线时触发定时/唤醒/聚焦任务。 |
| `run_on_wake` | `boolean` |  | 系统从休眠唤醒时触发一次（trigger: "wake"）。 |
| `run_on_network_restore` | `boolean` |  | 网络恢复在线时触发一次（trigger: "network"）。 |
| `run_on_focus` | `boolean` |  | Block 窗口重新聚焦时触发一次（trigger: "focus"）。 |

返回：`{ ok: true; id: string }`

- 宿主运行时约每分钟巡检一次，退出后不执行，休眠期间不保证准时。恢复后核对最后成功时间，按需补做。回调为 plugin.event({ event, job_id, trigger, timestamp, online })。
- 持久保存在 data_dir/scheduler.json（上限 256 KiB），停用或卸载插件时自动清除。

```js
callHost("host.scheduler.register", { id: "sync", interval_sec: 900, require_network: true });
```

#### `host.scheduler.unregister`

注销指定的后台定时任务。

权限与前置条件：`events:system`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 任务 ID，匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$。 |

返回：`{ ok: true }`

- 任务不存在时同样返回 { ok: true }（幂等）。

```js
callHost("host.scheduler.unregister", { id: "sync" });
```

### `host.secrets.*`

#### `host.secrets.delete`

从系统凭据库删除一条插件专属凭据。

权限与前置条件：`system:secrets`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | 须匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$。 |

返回：`{ ok: true }`

- 按数据目录 + 插件 ID + 安装来源隔离；全局凭据操作并发上限为 1（超时 30 秒，繁忙报 -32006）。

#### `host.secrets.get`

从系统凭据库读取一条插件专属凭据。

权限与前置条件：`system:secrets`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | 须匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$。 |

返回：`{ ok: true; found: boolean; value?: string }`

- 按数据目录 + 插件 ID + 安装来源隔离；found 为 false 时省略 value；全局并发上限为 1（超时 30 秒，繁忙报 -32006）。

```js
const { found, value } = callHost("host.secrets.get", { key: "api_token" });
```

#### `host.secrets.set`

向系统凭据库写入或更新一条插件专属凭据。

权限与前置条件：`system:secrets`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | 须匹配 ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$。 |
| `value` | `string` | ✓ | 1–1536 字节，禁止 NUL 字符。 |

返回：`{ ok: true }`

- 写入系统凭据库（macOS 钥匙串 / Windows 凭据管理器 / Linux Secret Service）；全局并发上限为 1（超时 30 秒，繁忙报 -32006）。

```js
callHost("host.secrets.set", { key: "api_token", value: token });
```

### `host.sidebar.*`

#### `host.sidebar.get_badges`

读取本插件写入的文件树行尾角标映射。

权限与前置条件：`ui:sidebar`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `badge_id` | `string` |  | contributes.file_badges 中声明的 id；仅声明 1 个时可省略。 |
| `notebook_root` | `string` |  | 已注册笔记本绝对路径；省略为当前笔记本。 |

返回：`{ entries: Record<string, { text?: string; tooltip?: string; tone?: string }> }`

- ui:sidebar 默认放行，无需声明；声明多个 file_badges 时省略 badge_id 会返回空 entries。

#### `host.sidebar.get_file_icons`

读取当前笔记本的自定义文件/文件夹图标映射与偏好。

权限与前置条件：`ui:sidebar`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 已注册笔记本绝对路径；省略为当前笔记本。 |

返回：`{ entries: Record<string, { icon: string; tint?: string }>; recent: string[]; notebook_root: string; prefs: { picker: boolean; sync_tabs: boolean; context_menu: boolean } }`

- ui:sidebar 默认放行，无需声明；键 "." 表示笔记本本身的图标，recent 最多保留 6 项。

#### `host.sidebar.get_ignored_dirs`

读取本插件当前设置的运行时目录忽略列表。

权限与前置条件：`ui:sidebar`（默认放行，免声明；检查 `sidebar_ignored_dirs`）

参数：无（传 `{}`）

返回：`{ dirs: string[] }`

- ui:sidebar 默认放行，无需声明；调用前可检查 ui_capabilities 的 sidebar_ignored_dirs。
- 仅返回通过 host.sidebar.set_ignored_dirs 写入的运行时列表，不含清单里静态声明的 ignored_dirs。

#### `host.sidebar.set_badges`

写入、局部修补或清空文件树笔记行尾角标。

权限与前置条件：`ui:sidebar`（默认放行，免声明）+ `contributes.file_badges`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `badge_id` | `string` |  | contributes.file_badges 中声明的 id；仅声明 1 个时可省略。 |
| `notebook_root` | `string` |  | 已注册笔记本绝对路径；省略为当前笔记本。 |
| `clear` | `boolean` |  | 为 true 时清空当前笔记本和 badge_id 的全部角标。 |
| `patch` | `boolean` |  | 为 true 时局部更新（条目传 null 表示删除）；默认 false 整表替换。 |
| `entries` | `Record<string, { text?: string; tooltip?: string; tone?: "accent" \| "success" \| "warning" \| "warn" \| "danger" \| "error" } \| null>` |  | 键为笔记本相对 / 路径，最多 512 项；text ≤ 4 字符、tooltip ≤ 120 字符，均禁 Emoji。 |

返回：`{ ok: true; count: number }`

- ui:sidebar 默认放行，无需声明；但必须先在 manifest contributes.file_badges 声明对应 id，只声明不调用不会显示。
- 会持久化保存；文件树每行最多同时展示 2 个角标。

```js
callHost("host.sidebar.set_badges", { patch: true, entries: { "Inbox.md": { text: "NEW", tone: "accent" } } });
```

#### `host.sidebar.set_file_icons`

更新或清空自定义文件、文件夹与笔记本图标及偏好。

权限与前置条件：`ui:sidebar`（默认放行，免声明）+ `contributes.file_icons`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | 已注册笔记本绝对路径；省略为当前笔记本。 |
| `clear` | `boolean` |  | 为 true 时清空当前笔记本的全部图标映射。 |
| `clear_all` | `boolean` |  | 为 true 时清空所有笔记本的图标映射及 recent 列表（优先于 clear/patch/entries）。 |
| `patch` | `boolean` |  | 为 true 时局部更新（条目传 null 或空 icon 删除）；默认 false 整表替换。 |
| `entries` | `Record<string, { icon: string; tint?: "none" \| "blue" \| "teal" \| "green" \| "amber" \| "red" \| "purple" } \| null>` |  | 键为笔记本相对 / 路径或 "."（笔记本本身），单笔记本最多 2048 项；icon 必须在图标包中定义。 |
| `prefs` | `{ picker?: boolean; sync_tabs?: boolean; context_menu?: boolean }` |  | 更新选择器、标签页同步、右键菜单开关偏好。 |

返回：`{ ok: true; count: number; prefs: { picker: boolean; sync_tabs: boolean; context_menu: boolean } }`

- ui:sidebar 默认放行，无需声明；但必须先在 manifest contributes.file_icons 声明图标包。
- 会持久化保存；clear_all 为 true 时 count 返回被清空的条目总数，其余情况返回当前笔记本剩余条目数。

#### `host.sidebar.set_ignored_dirs`

替换或清空本插件的运行时目录忽略列表。

权限与前置条件：`ui:sidebar`（默认放行，免声明；检查 `sidebar_ignored_dirs`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `dirs` | `string[]` | ✓ | 最多 32 个单层目录名，每项 1–128 字节，不能为 . / .. 或含 /、\、NUL；传 [] 清空。 |

返回：`{ ok: true }`

- ui:sidebar 默认放行，无需声明；调用前可检查 ui_capabilities 的 sidebar_ignored_dirs。
- 仅内存态，插件停用、重载或应用重启后自动清空。

```js
callHost("host.sidebar.set_ignored_dirs", { dirs: [".generated"] });
```

### `host.stage.*`

#### `host.stage.close`

关闭本插件当前打开的 WebView 舞台。

权限与前置条件：`ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | 目标舞台 id；省略时关闭本插件当前打开的任意舞台。 |

返回：`{ ok: true; closed: boolean }`

- 需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行，无需在 manifest 声明）。
- 没有匹配的打开舞台时不会报错，返回 closed: false。

#### `host.stage.emit`

向打开中的舞台 WebView 推送事件载荷。

权限与前置条件：`ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明）+ `contributes.stages`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | contributes.stages 中的舞台 id；仅声明 1 个时可省略，多个时必填。 |
| `event` | `string` | ✓ | 事件名，非空且最多 128 字节，禁换行与 NUL。 |
| `payload` | `unknown` |  | 任意合法 JSON 载荷，序列化后上限 16 MiB。 |

返回：`{ ok: true }`

- 需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行），且必须先在 manifest contributes.stages 声明舞台。
- 若舞台当前未打开，推送会被忽略且仍返回 { ok: true }。

```js
callHost("host.stage.emit", { event: "sync.updated", payload: { count: 5 } });
```

#### `host.stage.open`

打开离线 block-plugin:// WebView 舞台并传入初始状态。

权限与前置条件：`ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明）+ `contributes.stages`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | contributes.stages 中的舞台 id；仅声明 1 个时可省略，多个时必填。 |
| `route` | `string` |  | 初始路由字符串，最多 256 字节，禁换行与 NUL。 |
| `room` | `string` |  | route 的兼容别名，仅在省略 route 时生效。 |
| `state` | `unknown` |  | 任意合法 JSON 初始状态，序列化后上限 16 MiB。 |

返回：`{ ok: true; open: true; stage: { plugin_id: string; plugin_root: string; stage_id: string; title?: string; entry: string; entry_path: string; full_window: boolean; route?: string; state?: unknown } }`

- 需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行），但必须先在 manifest contributes.stages 声明舞台且入口文件位于 web/ 下。
- 舞台打开期间沙盒不会空闲回收，不用时请及时调用 host.stage.close。

```js
callHost("host.stage.open", { id: "board", route: "/home", state: { filter: "all" } });
```

#### `host.stage.state`

查询本插件舞台的当前打开态、路由与状态。

权限与前置条件：`ui:appearance`/`ui:commands`/`ui:panels`（默认放行，免声明）

参数：无（传 `{}`）

返回：`{ open: false } \| { open: true; stage_id: string; route: string; state?: unknown }`

- 需要 ui:appearance、ui:commands 或 ui:panels 任一权限（均默认放行，无需在 manifest 声明）。
- 只能看到本插件自己打开的舞台状态。

### `host.status.*`

#### `host.status.set`

更新底部状态栏条目的文案、提示与图标。

权限与前置条件：`ui:status`（默认放行，免声明）+ `contributes.status_items`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.status_items 声明。 |
| `text` | `string` |  | 状态文案，最多 40 字符且禁 Emoji；传 "" 清空。 |
| `tooltip` | `string` |  | 悬停提示，最多 200 字符。 |
| `icon` | `DuoIconSpec` |  | 自定义双色图标（优先级低于 clear_icon）。 |
| `show_plugin_icon` | `boolean` |  | 为 true 且未传 icon/clear_icon 时显示插件图标。 |
| `clear_icon` | `boolean` |  | 为 true 时清除图标（优先级最高）。 |

返回：`{ ok: true }`

- ui:status 默认放行，无需声明；但必须先在 manifest contributes.status_items 声明该 id。
- 仅内存态，切换笔记本时清空；每次调用都会覆盖 text 和 tooltip，但省略图标字段时会保留上次图标。

```js
callHost("host.status.set", { id: "sync", text: "Synced", tooltip: "Last synced 10:20" });
```

### `host.storage.*`

#### `host.storage.get`

读取插件私有持久化存储的单个键或全量键值表。

权限与前置条件：`storage`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` |  | 键名；省略或传 "" 时返回全量存储对象。 |

返回：`{ value: unknown; found: boolean } \| { data: Record<string, unknown> }`

- storage 权限默认放行，无需在 manifest 中声明。
- 省略或传空 key 返回 { data }；传非空 key 返回 { value, found }（键不存在时 value 为 null）。

```js
const cfg = callHost("host.storage.get", { key: "config" })?.value ?? {};
```

#### `host.storage.set`

写入或覆盖插件私有存储中的单个键。

权限与前置条件：`storage`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | 非空白键名。 |
| `value` | `unknown` |  | 任意可序列化 JSON 值；省略时写入 null。 |

返回：`{ ok: true }`

- storage 权限默认放行；数据保存在 data_dir/state.json，总大小上限 32 MiB（超限报 -32002）。
- 按原始 JSON 精度保存数值，不会丢失 64 位整数精度。

```js
callHost("host.storage.set", { key: "config", value: { enabled: true } });
```

#### `host.storage.set_many`

一次原子写入 1–64 个插件私有存储键。

权限与前置条件：`storage`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `values` | `Record<string, unknown>` | ✓ | 1–64 个键值对，键名不能为空白字符串。 |

返回：`{ ok: true }`

- storage 权限默认放行；整批写入同一个 state.json，总上限 32 MiB（超限报 -32002）。

```js
callHost("host.storage.set_many", { values: { config: cfg, last_run: Date.now() } });
```

### `host.store.*`

#### `host.store.changelog`

查询应用商店插件的结构化双语更新日志。

权限与前置条件：无需权限（检查 `store_changelog`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | 目标插件 ID；省略时查询当前插件自己。 |
| `locale` | `string` |  | 首选语言（如 "zh"、"en"）；省略跟随宿主语言。 |
| `limit` | `number` |  | 最多返回的版本数；默认 10，上限 20。 |

返回：`{ app?: string; schema_version?: number; id: string; repo?: string; updated_at?: string; latest_version?: string; changelog_url?: string; releases: Array<{ version: string; tag?: string; published_at?: string; html_url?: string; body?: string; zh?: { highlights?: string; new?: string[]; improvements?: string[]; fixes?: string[]; other?: string[] }; en?: { highlights?: string; new?: string[]; improvements?: string[]; fixes?: string[]; other?: string[] } }>; markdown?: string; source?: string }`

- 调用前可检查 ui_capabilities 的 store_changelog；没有更新日志时报 -32004，拉取失败报 -32005。
- 总超时 10 秒（单阶段 4 秒），文档上限 1 MiB，单条 release body 上限 8192 字节。

### `host.system.*`

#### `host.system.badge`

设置或清除应用图标上的数字角标。

权限与前置条件：`system:badge`（默认放行，免声明）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `count` | `number` | ✓ | 整数 0–999；传 0 清除本插件计数。 |

返回：`{ ok: true }`

- system:badge 默认放行，无需在 manifest 声明；单插件与全宿主合计上限均为 999，插件退出时自动扣减。
- 可用性因平台而异，调用前可检查 host.system.capabilities 的 badge。

#### `host.system.capabilities`

查询当前平台 21 项系统集成能力的可用性布尔表。

权限与前置条件：无需权限（检查 `system_integration`）

参数：无（传 `{}`）

返回：`{ notify: boolean; notify_click: boolean; secrets: boolean; open_url: boolean; open_file: boolean; workspace_open_file: boolean; reveal: boolean; reveal_path: boolean; open_dialog: boolean; save_dialog: boolean; save_dialog_directory: boolean; save_download: boolean; clipboard_read: boolean; clipboard_write: boolean; clipboard_html: boolean; clipboard_image: boolean; trash: boolean; badge: boolean; wake: boolean; network: boolean; focus: boolean }`

- 调用前可检查 ui_capabilities 的 system_integration；缺少凭据隔离作用域时 secrets 恒为 false。

```js
const caps = callHost("host.system.capabilities", {});
```

#### `host.system.notify`

发送操作系统原生通知中心横幅。

权限与前置条件：`system:notify`（默认放行，免声明；笔记跳转需 `notes:read`）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | `string` | ✓ | 非空，最多 80 字符。 |
| `body` | `string` | ✓ | 非空，最多 240 字符。 |
| `tone` | `"info" \| "success" \| "warning" \| "warn" \| "error" \| "danger"` |  | 默认 info。 |
| `notebook_root` | `string` |  | 点击跳转的目标笔记本绝对路径；传此项或 rel_path 需额外声明 notes:read。 |
| `rel_path` | `string` |  | 点击跳转的笔记本相对 Markdown 路径；传此项需额外声明 notes:read。 |
| `timeout_ms` | `number` |  | 投递超时毫秒数，0–15000；默认 15000。 |
| `dedup_key` | `string` |  | 去重键，最多 128 字节；2 分钟内相同内容与去重键不重复弹出。 |

返回：`{ ok: boolean; suppressed: boolean; delivered: boolean; queued?: boolean }`

- system:notify 默认放行，无需声明（仅跳笔记需额外声明 notes:read）；限流 10 秒最多 5 条（超限报 -32006），2 分钟去重槽 64 条。
- 被系统排队等待时返回 { ok: false, suppressed: false, queued: true, delivered: false }；macOS 未打包成 .app 的裸二进制无法发系统通知。

#### `host.system.open_dialog`

弹出系统原生文件或文件夹选择框。

权限与前置条件：`system:dialogs` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | `string` |  | 选择框标题，最多 80 字符。 |
| `default_path` | `string` |  | 默认打开路径，最多 4096 字节，禁 NUL。 |
| `extensions` | `string[]` |  | 后缀过滤列表，最多 32 项；directory 为 true 时禁传。 |
| `directory` | `boolean` |  | 为 true 时改为选择文件夹。 |
| `multiple` | `boolean` |  | 为 true 时允许多选。 |

返回：`{ ok: true; paths: string[]; canceled: boolean }`

- 必须在用户触发的 plugin.action、plugin.command 或 plugin.stage_action 中且窗口聚焦时调用（否则报 -32007）；已有选择框打开时报 -32006。
- 若插件持有 system:fs，选中路径会自动登记为只读授权路径。

```js
const res = callHost("host.system.open_dialog", { title: "Select file", extensions: ["pdf", "png"] });
```

#### `host.system.open_file`

用系统默认外部软件打开已授权的安全文档或媒体文件。

权限与前置条件：`system:open` + `system:fs` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 宿主机绝对路径，须在已授权可读范围内且为普通非符号链接文件。 |

返回：`{ ok: true; path: string }`

- 需要同时声明 system:open 和 system:fs，且必须在用户交互动作中并保持窗口聚焦（否则报 -32007）。
- 仅放行安全文档/办公/文本/图片/音视频白名单后缀，硬性拦截 59 种可执行文件与脚本以及 data_dir 内受保护文件（报 -32001）。

```js
callHost("host.system.open_file", { path: absPdfPath });
```

#### `host.system.open_url`

在系统默认浏览器中打开 HTTP(S) 链接。

权限与前置条件：`system:open` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `url` | `string` | ✓ | 仅限 http/https 且无账号密码，最多 4096 字节，禁反斜杠/制表符/换行/NUL。 |

返回：`{ ok: true }`

- 必须在用户触发的 plugin.action、plugin.command 或 plugin.stage_action 中且窗口聚焦时调用（否则报 -32007）。

```js
callHost("host.system.open_url", { url: "https://example.com" });
```

#### `host.system.reveal`

在系统文件管理器中高亮定位笔记本、下载或已授权文件。

权限与前置条件：`system:open`（笔记本内需 `notes:read`，下载目录外需 `system:fs`）+ 窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `rel_path` | `string` |  | 笔记本相对 / 路径（与 path 互斥）；使用此模式需额外声明 notes:read。 |
| `notebook_root` | `string` |  | 已注册笔记本绝对路径（搭配 rel_path，省略为当前笔记本；与 path 互斥）。 |
| `path` | `string` |  | 宿主机绝对路径（与 rel_path/notebook_root 互斥）；downloads_dir 内免 system:fs，其余路径需额外声明 system:fs。 |

返回：`{ ok: true }`

- 必须在用户交互动作中且窗口聚焦时调用（否则报 -32007）；两套路径参数不可混传。
- 传绝对 path 前可检查 host.system.capabilities 的 reveal_path。

#### `host.system.save_dialog`

弹出系统原生保存位置或目录选择框。

权限与前置条件：`system:dialogs` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | `string` |  | 选择框标题，最多 80 字符。 |
| `default_path` | `string` |  | 默认保存路径或文件名，最多 4096 字节，禁 NUL。 |
| `extensions` | `string[]` |  | 后缀过滤列表，最多 32 项；directory 为 true 时禁传。 |
| `directory` | `boolean` |  | 为 true 时改为选择保存目录（调用前可查 save_dialog_directory）。 |

返回：`{ ok: true; paths: string[]; canceled: boolean }`

- 必须在用户交互动作中且窗口聚焦时调用（否则报 -32007）；不支持 multiple 参数（传 true 报 -32602）。
- 若插件持有 system:fs，选中路径会自动登记为可写授权路径。

#### `host.system.trash`

经系统原生确认框后将笔记本内普通文件移入回收站。

权限与前置条件：`system:trash` + `notes:write` + 用户交互动作且窗口聚焦

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `rel_path` | `string` | ✓ | 笔记本内可见普通文件的相对 / 路径（禁目录、隐藏段与符号链接）。 |
| `notebook_root` | `string` |  | 已注册笔记本绝对路径；省略为当前笔记本。 |
| `expected_root_identity` | `string` |  | 可选的笔记本根身份（dev:ino），不匹配时报 -32008。 |

返回：`{ ok: true }`

- 需要同时声明 system:trash 和 notes:write，且必须在用户交互动作中并保持窗口聚焦；用户取消报 -32007。
- 移入回收站前会自动保存脏编辑器并在同卷暂存以保留原路径恢复信息。

### `host.table.*`

#### `host.table.edit`

改写一个矩形区域，或插入、删除单行或单列并保存。

权限与前置条件：`table:read` + `table:write` + 前台用户操作

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `op` | `"set" \| "insert_row" \| "delete_row" \| "insert_column" \| "delete_column"` | ✓ | 插入位置在指定行或列之前。末尾追加时传总数加 1。 |
| `expected_selection` | `string` | ✓ | 传入 host.table.read 的 selection_token。 |
| `row` | `number` |  | 行操作和 set 必填，从 1 起算。 |
| `column` | `number` |  | 列操作和 set 必填，从 1 起算。 |
| `values` | `string[][]` |  | 仅 set 必填。矩形字符串数组，空串清空单元格。 |

返回：`{ ok: true }`

- 同时声明 table:read 和 table:write。仅前台用户操作可用，一次最多 4096 格，请求不超过 4 MiB。工作表、版本或选区变化报 -32006，请重新读取。不可编辑只读文件。
- 增删行列适用于分隔文本和简单 XLSX。工作簿含公式、合并区域、隐藏行列或图表等结构时，增删行列返回 -32004，保留原文件。仍可用 set 修改可编辑单元格。

```js
const grid = callHost("host.table.read", {});
if (!grid.read_only) callHost("host.table.edit", {
  op: "set", row: grid.row, column: grid.column, values: [["42"]],
  expected_selection: grid.selection_token
});
```

#### `host.table.read`

读取活动表格的单元格或矩形区域。

权限与前置条件：`table:read` + 前台用户操作

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `row` | `number` |  | 首行。行列同时省略时从活动单元格开始。 |
| `column` | `number` |  | 首列。行列按文件顺序从 1 起算，包含表头。 |
| `rows` | `number` |  | 行数，默认 1。 |
| `columns` | `number` |  | 列数，默认 1。 |
| `expected_selection` | `string` |  | 续读时传回上次的 selection_token。 |

返回：`{ sheet: string; row: number; column: number; row_count: number; column_count: number; has_header: boolean; read_only: boolean; values: string[][]; display: string[][]; selection_token: string }`

- 检查 table_editor。用户触发命令后可读取 CSV、TSV、工作簿和原生插件表格。values 是编辑值，公式以 = 开头。display 是显示值。工作簿外 sheet 为空字符串。
- row_count 和 column_count 为当前网格大小，包含空白格。一次最多 4096 格，编辑值和显示值合计不超过 4 MiB。

```js
const grid = callHost("host.table.read", {row: 1, column: 1, columns: 2});
```

### `host.titlebar.*`

#### `host.titlebar.set_button`

更新顶栏扩展按钮的角标文字与激活高亮态。

权限与前置条件：`ui:titlebar`（默认放行，免声明）+ `contributes.titlebar_buttons`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.titlebar_buttons 声明。 |
| `badge` | `string` |  | 最多 3 个字符；传 "."、"•" 或 "dot" 显示 6px 圆点，传 "" 清空；省略不变。 |
| `active` | `boolean` |  | 是否高亮激活；省略不变。 |

返回：`{ ok: true }`

- ui:titlebar 默认放行，无需在 manifest 声明；但必须先在 contributes.titlebar_buttons 声明该 id。
- 仅内存态，切换笔记本时清空。

```js
callHost("host.titlebar.set_button", { id: "sync", badge: "dot", active: true });
```

### `host.ui.*`

#### `host.ui.backdrop`

读取当前持久化的编辑区或全屏矢量/纸纹背景状态。

权限与前置条件：`ui:appearance`（默认放行，免声明）

参数：无（传 `{}`）

返回：`{ id?: string; enabled: boolean; pattern?: "scatter" \| "grid" \| "watermark" \| "corners" \| "paper_dots" \| "paper_grid"; density?: "sparse" \| "medium" \| "dense"; contrast?: "standard" \| "high"; scope?: "editor" \| "window"; opacity?: number; tint?: "accent" \| "muted" \| "warm" \| "glow"; dark_glow?: boolean }`

- ui:appearance 默认放行，无需在 manifest 声明；未声明 contributes.backdrops 时返回 { enabled: false }。

#### `host.ui.clear_background_error`

清除指定或全部插件后台错误告警。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` |  | 要清除的键名（≤ 1024 字节，禁 NUL）；省略或传空字符串清空全部。 |

返回：`{ ok: true }`

- 仅内存态，用于在后台同步或任务恢复后移除设置侧栏与顶栏胶囊的错误提示。

#### `host.ui.close_dialog`

关闭指定的插件模态对话框。

权限与前置条件：`ui:notify`（默认放行，免声明）+ `contributes.dialogs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.dialogs 声明。 |

返回：`{ ok: true }`

- ui:notify 默认放行，无需声明；但必须先在 manifest contributes.dialogs 声明该 id。

#### `host.ui.close_panel`

关闭右侧边栏中的插件面板。

权限与前置条件：`ui:panels`（默认放行，免声明）+ `contributes.panels`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.panels 声明。 |

返回：`{ ok: true }`

- ui:panels 默认放行，无需声明；但必须先在 manifest contributes.panels 声明该 id；无界面环境报 -32005。

#### `host.ui.open_dialog`

打开已声明的插件模态对话框并返回 dialog_token。

权限与前置条件：`ui:notify`（默认放行，免声明）+ `contributes.dialogs`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.dialogs 声明。 |

返回：`{ ok: true; dialog_token: string }`

- ui:notify 默认放行，无需声明；但必须先在 manifest contributes.dialogs 声明该 id；无界面环境报 -32005。
- dialog_token 会随该弹窗触发的 plugin.action 回传，用来区分是否是当前这次弹窗实例。

#### `host.ui.open_panel`

打开右侧边栏中的插件面板。

权限与前置条件：`ui:panels`（默认放行，免声明）+ `contributes.panels`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.panels 声明。 |

返回：`{ ok: true }`

- ui:panels 默认放行，无需声明；但必须先在 manifest contributes.panels 声明该 id；无界面环境报 -32005。

#### `host.ui.open_settings`

跳转打开当前插件的独立设置页。

权限与前置条件：无需权限 + `surfaces` 含 `settings_page`（检查 `open_settings`）

参数：无（传 `{}`）

返回：`{ ok: true }`

- 必须在 manifest.surfaces 声明 "settings_page"（否则报 -32602）；调用前可检查 ui_capabilities 的 open_settings；无界面环境报 -32005。

#### `host.ui.refresh`

异步触发指定已打开插件表面的 plugin.render 重绘。

权限与前置条件：无需权限 + 目标 `surface` 须已在本插件声明

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `surface` | `string` | ✓ | 本插件已声明的表面名（如 `settings_page`、`panel:<id>`、`dialog:<id>`）。 |

返回：`{ ok: true; skipped?: true }`

- 只重绘用户已经打开的表面，未打开的表面在首次显示时会自动渲染。
- 持有笔记权限且运行期间已切换到其他笔记本时跳过重绘并返回 skipped: true。

```js
callHost("host.ui.refresh", { surface: "panel:outline" });
```

#### `host.ui.set_backdrop`

更新并持久化编辑区或全屏矢量/纸纹背景状态。

权限与前置条件：`ui:appearance`（默认放行，免声明）+ `contributes.backdrops`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | contributes.backdrops 中的背景 id；省略取第一项。 |
| `enabled` | `boolean` |  | 是否启用；省略默认 true。 |
| `pattern` | `"scatter" \| "grid" \| "watermark" \| "corners" \| "paper_dots" \| "paper_grid"` |  |  |
| `density` | `"sparse" \| "medium" \| "dense"` |  |  |
| `contrast` | `"standard" \| "high"` |  |  |
| `scope` | `"editor" \| "window" \| "fullscreen"` |  | fullscreen 会归一化为 window。 |
| `opacity` | `number` |  | 自动钳制到 0.03–0.25，默认 0.09；禁 NaN/Infinity。 |
| `tint` | `"accent" \| "muted" \| "warm" \| "glow"` |  |  |
| `dark_glow` | `boolean` |  | 深色模式柔光效果开关。 |

返回：`{ id: string; enabled: boolean; pattern: "scatter" \| "grid" \| "watermark" \| "corners" \| "paper_dots" \| "paper_grid"; density: "sparse" \| "medium" \| "dense"; contrast: "standard" \| "high"; scope: "editor" \| "window"; opacity: number; tint: "accent" \| "muted" \| "warm" \| "glow"; dark_glow?: boolean }`

- ui:appearance 默认放行，无需声明；但必须先在 manifest contributes.backdrops 声明背景，只声明不调用不会生效。
- 更新后会持久化保存；省略的样式字段沿用同 id 上一次的值或清单默认值。

```js
callHost("host.ui.set_backdrop", { id: "grid", enabled: true, opacity: 0.09 });
```

#### `host.ui.set_background_error`

注册或更新设置侧栏与顶栏胶囊的后台错误告警。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | `string` |  | 错误键名，≤ 1024 字节且禁 NUL；省略默认 "default"。 |
| `label` | `string` | ✓ | 非空，最多 120 字符且禁 Emoji。 |
| `detail` | `string` |  | 详细说明，最多 2000 字符。 |
| `retry_action` | `string` |  | 重试按钮触发的 action_id，≤ 128 字节，禁换行与 NUL。 |
| `retry_label` | `string` |  | 重试按钮文案，最多 64 字符且禁 Emoji。 |
| `retry_payload` | `Record<string, unknown>` |  | 随重试动作传回的键值载荷，最多 64 个键。 |
| `severity` | `"danger" \| "error" \| "warning" \| "warn"` |  | 默认 danger；error 归一化为 danger，warn 归一化为 warning。 |

返回：`{ ok: true; key: string }`

- 仅内存态，单插件最多同时保留 32 个不同的 key；恢复后请用 host.ui.clear_background_error 清除。

#### `host.ui.set_theme_skin`

应用或关闭已声明的主题皮肤。

权限与前置条件：`ui:appearance`（默认放行，免声明）+ `contributes.themes`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` |  | contributes.themes 中的主题 id；省略取第一项。 |
| `enabled` | `boolean` |  | true 启用、false 关闭；省略默认 true。 |

返回：`{ id: string; enabled: boolean; skin_id?: string }`

- ui:appearance 默认放行，无需声明；但必须先在 manifest contributes.themes 声明皮肤文件，只声明不调用不会生效。
- 全局单活互斥并持久化：启用本插件皮肤会自动关闭其他插件已启用的皮肤。

```js
callHost("host.ui.set_theme_skin", { id: "ocean", enabled: true });
```

#### `host.ui.theme_skin_state`

查询本插件主题皮肤的当前启用与激活状态。

权限与前置条件：`ui:appearance`（默认放行，免声明）

参数：无（传 `{}`）

返回：`{ id: string; enabled: boolean; skin_id?: string; ui_version?: number }`

- ui_version ≥ 1 支持与配色文件同名的 .ui.json，≥ 2 支持插件自带的矢量场景。旧版省略此字段。
- ui:appearance 默认放行，无需在 manifest 声明；当其他插件接管全局皮肤时 enabled 返回 false。

#### `host.ui.toast`

在窗口右上角弹出一条应用内提示横幅。

权限与前置条件：无需权限

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `message` | `string` | ✓ | 最多 160 字符。 |
| `body` | `string` |  | 最多 1000 字符。 |
| `tone` | `"info" \| "success" \| "warning" \| "error"` |  | 默认 info；warn/danger 自动归一化为 warning/error。 |
| `icon` | `DuoIconSpec` |  | 自定义双色图标，传入后覆盖插件图标。 |
| `show_plugin_icon` | `boolean` |  | 未传 icon 时是否显示插件图标，默认 true。 |
| `action` | `{ id: string; label: string; payload?: Record<string, unknown> }` |  | id ≤ 64、label ≤ 24 且禁 Emoji、payload 为 JSON 对象且 ≤ 4 KiB；点击回调 plugin.action，surface 为 "toast"。 |

返回：`{ ok: true; shown: boolean; queued: boolean }`

- info/success 显示 4 秒，warning 6 秒，error 或带 action 时常驻。
- 受 3-6-4-1-2 流控限制（同屏 ≤ 3、总队 ≤ 6、单插件 ≤ 4、单插件常驻 ≤ 1、总常驻 ≤ 2），被限流丢弃时 shown 与 queued 均为 false。

```js
callHost("host.ui.toast", { message: "Sync complete", tone: "success" });
```

#### `host.ui.toggle_panel`

原子切换右侧边栏插件面板并返回新的开关态。

权限与前置条件：`ui:panels`（默认放行，免声明）+ `contributes.panels`

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 须已在 manifest contributes.panels 声明。 |

返回：`{ ok: true; open: boolean }`

- ui:panels 默认放行，无需声明；但必须先在 manifest contributes.panels 声明该 id；调用前可检查 panel_toggle；无界面环境报 -32005。

### `host.workspace.*`

#### `host.workspace.open_file`

在 Block 原生预览器、编辑器或文件查看器标签页中打开授权文件。

权限与前置条件：`notes:read` 或 `system:fs`（按路径归属）

参数：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | 宿主机绝对路径，或相对 notebook_root 的路径。 |
| `notebook_root` | `string` |  | 仅 path 为相对路径时生效；省略为当前笔记本。 |
| `new_tab` | `boolean` |  | 是否在新标签页中打开（默认 false）。 |

返回：`{ ok: true; path: string; new_tab: boolean }`

- 传相对路径或已注册笔记本内绝对路径需 notes:read；传笔记本外授权绝对路径需 system:fs（data_dir 受保护宿主文件被禁止）。
- 覆盖 Markdown、原生 PDF、图片、音视频、源码与插件 file_viewers；无界面环境报 -32005。

```js
callHost("host.workspace.open_file", { path: absPdfPath, new_tab: true });
```
<!-- host-reference:end -->


## 5. 运行时与能力硬性上限速查表

| 类别 | 约束项 | 硬性数值 / 边界规则 |
| --- | --- | --- |
| **Wasm / JS 内存与栈** | 单实例线性内存 | 堆外按需增至 **3 GiB**（`49152` 页 × `64 KiB`）；虚地址预留 `4 GiB`；宿主机剩余物理内存 **< 1 GiB** 时拒绝增页（单插件干净 OOM）；宿主维持 `GOMEMLIMIT=256 MiB` |
| | JS 栈与体积 | 固定 `--stack-size 1024`（`qjs-wasi.wasm` C 栈 ~2 MiB，**严禁改大或改 `0`**）；独立 `.wasm <= 32 MiB`；QuickJS 单字符串硬顶 `2^30 - 1`（**~1 GiB**，JSON + Base64 膨胀约 4×–6×） |
| **管道与 RPC** | 并发与单行上限 | 在途 `host.*` 最多 **8 个**（超限立即 `rt.abort()` 强杀；无 `id` `host.action.progress` 不占槽）；单行 RPC 上限 **128 MiB**；内存管道上限 `256 KiB`；分片回写每块 `256 KiB` / `5s` 超时；`stderr` 环形缓冲 `64 KiB` |
| **生命周期与超时** | 空闲回收与重建 | 普通空闲 **50s** 回收（10s 巡检）；常驻沙盒（`events:workspace`）堆外 **> 256 MiB** 且空闲 **60s** 重建还页；**持有活跃 Stage / Dialog / 面板 / 轮询时豁免**，请及时关闭闲置 Stage |
| | 回调超时窗口 | `initialize` **15s**、`render` **8s**（轮询 **5s**）、`action` **120s**（Toast **30s**）、`command` **30s**、`events:workspace` **5s**、`events:note_saved` **45s**（含 `network`/`system:fs` **135s**）、`events:system` **15s+45s/120s**、`shutdown` **2s** + 管道回收 |
| **同步 vs `async`** | 调度边界 | `serve(async ...)` 原生支持；宿主→插件严格串行；**`callHost()` 同步阻塞**（无需 `await`，`Promise.all` 仍串行；支持第 3 参 `onEvent` 接收 `host.stream` 在途流式块）；**`window.blockView.*` 全异步 Promise**（必 `await`） |
| | QuickJS WASI 全局环境 | 提供 `BlockSDK` / `callHost` / `serve`、`btoa` / `atob` 与按宿主时区偏移修补的本地 `Date`；**无 `fetch`、`setTimeout`、`setInterval`、`crypto`（含 `getRandomValues`/`randomUUID`）、`TextEncoder`、`URL`、`Intl`**（联网用 `host.http.request`，哈希/随机数/KDF/AES-256-GCM 用 `host.crypto.*`，定时用 `host.scheduler.register`；WebView 舞台/查看器拥有离线浏览器 DOM API） |
| **UI 与流控** | 高频限流上限 | `host.ui.toast` **3-6-4-1-2**（同屏 `3` / 总队 `6` / 单插件 `4` / 单常驻 `1` / 总常驻 `2`）；`host.system.notify` **10s 最多 5 条**（运行保留 `128` 条）；`create_asset_url` **256 令牌 FIFO 池**；`host.secrets.*` 全局并发 **1** / `30s` |

---

## 6. `ui_capabilities` 渐进能力键与平台细节

- 插件以 `plugin.initialize.ui_capabilities` 为准。AI 用 `get_plugin_guide` 单查 `host-capabilities` 获取当前平台、宿主版本、能力键、方法和权限 JSON。`selection_token` 表示支持原选区校验。声明支持不代表插件已获得权限。
- **平台系统集成差异**：macOS 走通知中心（点击目标跨重启保留 7 天）、钥匙串与 Dock；Windows 走系统通知、凭据管理器与任务栏角标；Linux 走桌面通知服务（支持 `actions` 才可点击）、Secret Service（需先解锁）、Unity Launcher Dock 与 logind 唤醒事件。单次运行最多保留最近 128 条插件原生通知。
