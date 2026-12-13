# 已有插件、调用入口与源码边界

要使用现有功能，先查下面的插件 ID 和触发方式。要开发类似功能，取对应的 `contributes` 示例和 `host.*` 签名。表中的命令、动作和舞台消息都只在所属插件内有效。

## AI 如何找到并使用插件

| 目标 | 工具和参数 | 如何判断结果 |
| --- | --- | --- |
| 查本页 | `get_plugin_guide` 传 `{"topic":"catalog","locale":"zh"}` | 也可读取 MCP Resource `block://docs/zh/catalog.md` 或[原始 Markdown](https://docs.block.cooool.top/zh/plugins/catalog.md) |
| 查已知插件 | `get_plugin_status` 传 `{"id":"block-sync"}` | 先看 `installed`、`enabled`、`dev`。按需启动的插件和纯声明包可以没有运行中的沙盒。`list_dev_plugins` 只扫描 `apps-dev/`，查全部安装项用 `list_installed_plugins` |
| 打开设置 | `open_plugin_settings` 传 `{"id":"block-sync"}` | 核对 `settings_opened` 和 `settings_path`。没有 `settings_page` 时看商店详情。同步仍需用户配置并点击「立即同步」 |
| 查实现 | `get_plugin_guide` 传 `{"topic":"commands,plugin.command,host.clipboard.write","locale":"zh"}` | 返回最小示例、宿主回调和接口字段。也可单查 `panels`、`file_viewers`、`UIPage` 或 `types` |
| 开发和排错 | `install_dev_plugin` 传 `id` 与相对路径到文本的 `files` 映射，修改后可 `reload_plugin` 传 `id` | 安装看 `errors`、`recent_webview_errors`，状态看 `manifest_error`、`view_error`、`background_errors`、`webview_errors`、`recent_logs`。开发版可能接管同 ID 商店版，创建独立插件用新 ID |

先从 `get_plugin_status` 的 `available_commands` 选取可见命令，再向 `run_plugin_command` 传 `{"id":"block-copy-path","command_id":"copy_path"}`。用户在 Block 中点「执行一次」才会运行。`pending_user_confirmation` 仅表示已请求，不能据此报告成功。设置动作、隐藏命令和舞台消息不能直接执行。设置页按钮由宿主投递 `plugin.action`，命令由宿主投递 `plugin.command`。`callHost` 只能在插件里调用宿主，`window.blockView.invoke` 把舞台动作发回自己的插件。不能把下面的 ID 当作 MCP 工具名，也不能跨插件直接调用。

内置 AI 的插件工坊直连工具和外部 MCP 共用工具定义。直连桥接会自动批准声明的敏感权限，并留在 AI 面板显示结果卡。外部 MCP 按权限和来源决定是否弹确认卡。按用途声明最少权限，具体流程见[安装与调试](reference/install-debug-and-store.md)。源码见 `internal/ai/plugin_mode.go`、`internal/app/plugin_ai_bridge.go`、`internal/plugins/mcp_server.go`。

## 按需求找插件

下表按 2026-12-13 的商店索引和源码整理。`store/store-index.json` 的 `apps` 和 `system_apps` 合并后按 ID 去重，`block-sync` 出现两次，同 ID 优先取 `system_apps`，再用 `apps` 补缺。本机实际能力以 `get_plugin_status` 为准。11 个不同 ID 中有 10 个官方仓和 1 个第三方仓。官方源码在 [blockmd-plugins](https://github.com/blockmd-plugins) 下的同名仓，先读 `manifest.json`，再按 `entry.js` 查 `main.js`。认证、推荐、下架分别见 `store/verified.json`、`featured.json`、`blocklist.json`。

| 需求与插件 ID | 实际入口和触发条件 | 开发同类功能时查什么 |
| --- | --- | --- |
| 多笔记本同步 `block-sync` | 初始本地镜像、WebDAV、Git 均未启用。`auto_sync` 默认开启，只控制触发方式。先配置并启用目标，再核对该通道的同步与删除规则。设置页 `test_conn`、`sync_now`，或分通道 `sync_local_mirror`、`sync_webdav`、`sync_git`。保存、删除、定时、唤醒和网络变化也可触发。冲突和批量删除可能等待确认。手动同步时，AI 只能用 `open_plugin_settings({"id":"block-sync"})` 打开设置，由用户点击「立即同步」。`sync_now` 是设置页内部动作，MCP 无法发送，`run_plugin_command` 也无法执行。MCP 没有同步完成回执，`synced_notebooks` 只供宿主处理。让用户在设置页核对同步结果，再回到要复制路径的标签页发起下一步 | `local_mirror.js`、`webdav.js`、`git_sync.js`。`events:note_saved`、`events:system`、`host.scheduler.register`、`host.secrets.*`、`host.action.progress`。目录授权看 `host.fs.list_grants`，Git 需本机 Git 和 `exec_allowlist`，远端访问查 `network_domains` |
| 上传图片并替换链接 `block-image-host` | 配置 GitHub 或 S3 兼容存储后，设置页 `rescan`、`test_conn`、`upload_now` 或保存自动换链，保留原图。菜单栏 `uploader` 的 `upload-clipboard`、`upload-dropped`、`copy-link` 都是隐藏命令 | `menubar_items` 的 `input: "clipboard"`、`drop` 和 `host.menubar.set` 动态历史。取 `context.files` 或 `payload`，返回 `copy_text`。仅 macOS 接收图标拖放，Windows/Linux 可用托盘菜单。上传查 `host.http.request`、`host.crypto.hmac`，回写查 `host.notes.write` |
| 复制路径 `block-copy-path` | 页面、标签页、侧栏菜单或命令 `copy_path`，默认 `cmd-shift-c`。默认复制绝对路径，可改为相对路径或文件名。AI 请求只传插件和命令 ID，确认时宿主按 `notes:path` 权限自动提供当前文件的 `context.file`，目标变化须重新请求。插件调用 `host.clipboard.write` 写入剪贴板。MCP 只返回待确认状态，复制结果看 Block 内的成功或失败提示 | `page_menu`、`tab_menu`、`sidebar_menu`。`notes:path` 提供 `context.file`，`system:clipboard_write` 允许 `host.clipboard.write`。侧栏目录用 `folder`，外部标签页可能只有 `file` |
| 笔记本、文件夹、笔记图标 `block-file-icons` | 点击图标或右键选图标和颜色。设置控制点击、菜单、标签页同步，`reset_notebook` 和 `clear_all` 分别清理当前本和全部 | `file_icons` 图标包 `ocean-icons`、`host.sidebar.get_file_icons` 和 `host.sidebar.set_file_icons`。选择器、最近使用和路径映射由宿主管理，见 `file_icons.go` |
| 点阵或方格纸 `block-canvas-dots` | 设置选 `paper-dots` 或 `paper-grid`，调整强度、正文列或整个编辑区，`reset_default` 恢复默认 | `backdrops`、`host.ui.backdrop`、`host.ui.set_backdrop` 的 `pattern`、`contrast`、`scope`。新增绘制算法需改宿主 |
| 每日一牌、牌桌、牌册 `block-tarot` | 顶栏 `tarot-toggle` 或命令 `open_table`、`open_daily`、`open_deck`，`toggle_skin` 独立切换 `midnight-copperplate` | `host.stage.open` 打开 `tarot-stage`。`plugin.stage_action` 收 `draw_table`、`flip_table_card`、`ai_read_spread`、`draw_daily`、`ai_daily_doubt`、`open_ai_followup` 等。`host.ai.status` 查可用性，`host.ai.complete` 取结果，`host.ai.open_with_prompt` 预填讨论草稿 |
| 标记选区、计数与清理 `block-poop-everywhere` | `drop_here`、`poopify_selection`、`drop_in_note`、`flush_note`、`toggle_panel`、`open_flush_dialog`。整本清理走确认弹窗 | 同一插件联动 12 类入口。看 `host.editor.selection`、`host.editor.insert`、`host.sidebar.set_badges`、`host.status.set`、`host.titlebar.set_button`、`block_decorators`、`sidebar_sections`、`poop-board` 面板和 `flush-confirm` 弹窗 |
| 浏览和修改 YAML 标签 `block-tag-manager` | 第三方 [itjun/block-tag-manager](https://github.com/itjun/block-tag-manager)。顶栏 `tags` 直连同名面板，页面菜单或命令 `show` 也可打开面板 | `host.ui.open_panel`、`host.notes.list`、`host.notes.read`、`host.notes.active`、`host.notes.open`、`host.notes.write`，订阅保存和工作区事件。写入前重读当前笔记并核对修订号 |
| 暖纸配色 `block-warm-paper` | 设置切换 `warm-paper` 和 `warm-paper-soft` | `themes`、`host.ui.theme_skin_state`、`host.ui.set_theme_skin` 和 `host.storage.*`。沿用现有主题字段即可 |
| 海洋插画和起始页 `block-ocean` | `ocean-salt`，配置昼夜插画、侧栏场景和起始页动作 | `themes/*.ui.json`、`*.scene.json` 和图片资源。换素材可独立开发，预装、旧配色迁移和场景回退见下表 |
| 实心外壳 `block-solid-shell` | 选择 `classic-solid`，用不透明侧栏、面板和菜单 | `themes` 的 `shell_style: "solid"`。包选择已有布局，窗口材质和布局由主程序绘制 |

## 创建插件时如何接线

下表的每个键都能单独作为 `get_plugin_guide` 的 `topic`。声明写进 `manifest.json` 的 `contributes`。业务回调写在插件入口，声明式资源按文件加载。

| 需求 | 键与调用顺序 |
| --- | --- |
| 复用同一条命令 | `commands` 声明 ID，`page_menu`、`editor_menu`、`sidebar_menu`、`tab_menu` 用 `command` 引用。`plugin.command` 读 `params.command_id`、`params.context.source` 和目标。例 `{"command_id":"copy_path","context":{"source":"sidebar_menu","folder":"资料"}}` 只展示目录上下文，复制绝对路径另需 `notes:path` |
| 顶栏、底栏、系统菜单 | `titlebar_buttons` 可直连 `panel` 或 `command`，`status_items` 动态文本用 `host.status.set`，`menubar_items` 动态菜单用 `host.menubar.set`。`hidden: true` 的命令只作内部触发，不进命令面板 |
| 表单与确认 | `settings_sections`、`panels`、`sidebar_sections`、`dialogs` 分别收到 `settings_section:<id>`、`panel:<id>`、`sidebar_section:<id>`、`dialog:<id>`。按 `plugin.render` 的 `surface` 返回 `{page}`，在 `plugin.action` 读 `action_id` 和 `values`。弹窗核对 `dialog_token`。独立设置页在顶层 `surfaces` 声明 `settings_page` |
| 文件树 | `file_badges` 配 `host.sidebar.set_badges`，`file_icons` 管自定义图标，`ignored_dirs` 管扫描忽略目录。同步插件还用 `host.sidebar.set_ignored_dirs` 动态设置，`host.sidebar.get_ignored_dirs` 只返回动态部分 |
| 外观和内容 | `themes` 控制主题，`backdrops` 控制底纹，`block_decorators` 装饰块或渲染代码，`languages` 负责高亮。`file_viewers` 在标签页 `await window.blockView.getFileUrl()` 读取文件。`stages` 用 `host.stage.open` 打开，舞台内可用 `await window.blockView.invoke("draw_daily", {})` 调塔罗自己的 `plugin.stage_action` |

## 哪些事情需要主程序源码配合

以下 Go 文件默认相对 `internal/plugins/`。使用已公开的字段、菜单、语言、主题、舞台和查看器可以独立发插件。新增宿主行为时按下表定位。

| 边界 | 当前行为与源码入口 |
| --- | --- |
| 实时协作 `block-collab` | 从商店安装并启用内置包后，从笔记顶栏或侧栏发起协作。默认局域网，也可自建中继。`collaboration.go` 校验内置来源、启用状态并排除开发包。同名 JS 包无法激活。入口见 `internal/app/workspace.go`、`collab_ui.go`、`collab_sync.go`，传输和加密见 `internal/collab/` |
| 内置分发和默认外壳 | `preinstalled.go` 和 `preinstalled/index.json` 管理 `block-ocean` 首装、升级和旧偏好迁移。`shell_packages.go` 在 Windows/Linux 注册 `block-solid-shell` 和 `block-glass-shell`，符合条件时一次性预装实心包，尊重已选主题。`internal/theme/glass.go` 决定平台默认值。商店仓和内嵌副本分开更新 |
| 已下架或失效的示例 | `block-titlebar` 的 `titlebar_manager`、`host.titlebar.get_items`、`host.titlebar.set_hidden` 已不在公开协议中。自己的按钮用 `titlebar_buttons` 和 `host.titlebar.set_button`。`block-mindmap` 的 Python `entry.command` 已退役，直接用内置 `mindmap` 代码块。`block-lang-gomod` 的 `gomod`、`gosum` 和 `block-lang-plist` 的 `plist` 已内置，见 `builtin_langs.go`。`block-dot-matrix` 仅见下架名单，纸纹查 `block-canvas-dots` |
| 新控件、命令来源、事件或权限 | 清单与校验见 `manifest.go`、`contrib.go`，控件见 `pluginui/`，回调和调度见 `runtime.go`、`supervisor.go`。新宿主调用还需在对应 `host_*.go`、`internal/app/plugin_host_*.go` 接线，并更新 `apiref*.go`。菜单或快捷键实际调用见 `internal/app/workspace.go` 的 `RunCommandAsync` |
| 语法、代码预览、整文件查看、全屏交互 | `languages` 只定义分词高亮。`block_decorators` 的 `block_kind: "code"` 用独立渲染器，保留语言和预览冲突看 `block_renderers.go`。整文件用 `file_viewers`，系统打开方式由 `fileassoc*.go` 处理。全屏用 `stages`。新原生能力或 WebView 桥接需改 `internal/app/plugin_file_viewer.go`、`plugin_stage_webview.go` 或 `host_stage.go` |

## 声明正确却没有生效时

- **入口消失**。`display.go` 在清单之外保存隐藏项、状态栏顺序和按类型的首选插件。隐藏面板会连带隐藏直连它的顶栏按钮。隐藏设置侧栏入口仍能从商店打开设置。查看器自动匹配最高 85，用户首选插件的查看器升到 1000。语言、查看器、代码渲染器分别选优先项。
- **命令目标变了**。侧栏和标签页按点击对象执行，别用当前笔记覆盖目标。`contrib.go` 的 `RunCommandAsync` 会防止切换笔记本后误用排队命令。后台事件、初始化、渲染和表单自动保存不能弹出交互界面。`autosave.go` 会把影响当前输入框位置的页面变化推迟到失焦。
- **保存后重复运行或错误不消失**。同一路径的事件可合并或排队，插件自身写入不会回送给自己。`skipped` 保留旧失败，`pending_confirm` 由插件接管确认并清除旧失败。系统事件与保存事件的返回处理不同，详见[宿主回调与错误处理](reference/host-api-reference.md)。

新插件从[挂载点示例](templates/06-contributes-recipes.md)开始，字段和权限查[清单与 UI](reference/manifest-and-ui-schema.md)。复用现有代码时以当前接口字典为准，历史仓里的旧字段可能已移除。

<!-- generated:capabilities -->
## 自动生成的能力索引

由商店快照、内嵌清单和 Go 源码生成。商店只提供部分字段，当前安装的完整声明查 `get_plugin_status`。

| 插件 | 来源 | 已知扩展点、页面与声明权限 |
| --- | --- | --- |
| `block-canvas-dots` | blockmd-plugins/block-canvas-dots | `settings_page`, `storage`, `ui:settings`, `ui:appearance` |
| `block-collab` | 内嵌 | `settings_page` |
| `block-copy-path` | blockmd-plugins/block-copy-path | `settings_page`, `storage`, `ui:commands`, `ui:sidebar`, `notes:path`, `system:clipboard_write` |
| `block-file-icons` | blockmd-plugins/block-file-icons | `settings_page`, `storage`, `ui:sidebar` |
| `block-glass-shell` | 内嵌 | `themes`, `settings_page` |
| `block-image-host` | blockmd-plugins/block-image-host | `settings_page`, `storage`, `notes:read`, `notes:write`, `network`, `events:note_saved`, `system:fs`, `system:clipboard_read`, `system:clipboard_write`, `ui:menubar`, `ui:commands` |
| `block-ocean` | 内嵌 | `themes`, `settings_page`, `ui:appearance` |
| `block-poop-everywhere` | blockmd-plugins/block-poop-everywhere | `settings_page`, `storage`, `notes:read`, `notes:write`, `events:note_saved`, `system:fs`, `ui:titlebar`, `ui:commands`, `ui:panels`, `ui:status`, `ui:notify`, `ui:sidebar`, `ui:appearance`, `editor:read`, `editor:write`, `events:workspace` |
| `block-solid-shell` | 内嵌 | `themes`, `settings_page`, `ui:appearance` |
| `block-sync` | blockmd-plugins/block-sync | `settings_page`, `storage`, `notes:read`, `notes:write`, `network`, `events:note_saved`, `system:notify`, `system:secrets`, `events:system`, `system:fs`, `system:exec`, `ui:sidebar` |
| `block-tag-manager` | itjun/block-tag-manager | `settings_page`, `notes:read`, `notes:write`, `events:note_saved`, `events:workspace` |
| `block-tarot` | blockmd-plugins/block-tarot | `settings_page`, `ui:appearance`, `events:workspace`, `events:note_saved`, `notes:read`, `ai:complete` |
| `block-warm-paper` | blockmd-plugins/block-warm-paper | `settings_page`, `ui:appearance` |

`contributes` · `backdrops`, `block_decorators`, `commands`, `dialogs`, `editor_menu`, `file_badges`, `file_icons`, `file_viewers`, `ignored_dirs`, `languages`, `menubar_items`, `page_menu`, `panels`, `settings_sections`, `sidebar_menu`, `sidebar_sections`, `stages`, `status_items`, `tab_menu`, `themes`, `titlebar_buttons`, `uri_handlers`
