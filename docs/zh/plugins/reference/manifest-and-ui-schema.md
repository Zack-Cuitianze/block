<!-- ai-guide:skip-start -->
# 参考 02 · 清单、声明式 UI 与宿主扩展点 Schema

> [← 全量 API 字典](host-api-reference.md) · [L0 总控地图](../00-architecture-and-router.md) · [安装、调试与上架 →](install-debug-and-store.md)

---
<!-- ai-guide:skip-end -->

本文是 `manifest.json`、双轨校验规则、16 种 `UIItem` 原生控件、全部 `manifest.contributes` 宿主挂载点、`plugin.command` 上下文、`window.blockView` 与声明式语言语法的逐字段权威参考。

---

## 1. 目录结构与 `manifest.json` 完整 Schema

插件根目录放 `manifest.json` 及入口或静态资产（原生内容块 `block_types`、语言扩展 `languages`、纯声明式 `file_viewers` 和独立代码块渲染器 `block_decorators`（`block_kind: "code"`）可省略 `entry`；`themes` 皮肤插件**必须**包含 `entry`；单文件工具也可用 `/* @block-plugin {...} */` 内嵌清单粘贴安装）。

```json
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "example-sync",
  "category": "tools",
  "name": { "zh": "示例同步", "en": "Example Sync" },
  "version": "1.0.0",
  "author": "Your Name",
  "repo": "your-org/example-sync",
  "summary": {
    "zh": "把笔记同步到网盘或 Git 仓库，换设备也能接着看。",
    "en": "Sync your notes to WebDAV or Git so they stay up to date across devices."
  },
  "entry": { "js": "main.js" },
  "permissions": ["notes:read", "notes:write", "network", "events:note_saved"],
  "network_domains": ["dav.example.com"],
  "permission_reasons": {
    "notes:read": { "zh": "查看哪些笔记有改动，准备同步。", "en": "Check which notes changed for syncing." },
    "notes:write": { "zh": "把同步过来的新内容存进本地笔记本。", "en": "Save synced updates into local notebooks." },
    "network": { "zh": "连接网盘或 Git 仓库上传和拉取笔记。", "en": "Connect to your WebDAV server or Git repo." }
  },
  "surfaces": ["settings_page"],
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16Z"],
    "stroke_paths": ["M7.5 10.5A5 5 0 0 1 16.2 8.5", "M16.5 13.5A5 5 0 0 1 7.8 15.5"],
    "accent_paths": ["M16.5 5.8V8.8H13.5", "M7.5 18.2V15.2H10.5"]
  }
}
```

### 1.1 `manifest.json` 逐字段约束

| 字段 | 必填（严格轨） | 类型与精确约束 |
| --- | --- | --- |
| `app` | 是 | 固定字符串 `"blockmd"` |
| `schema_version` | 是 | 固定整数 `1` |
| `id` | 是 | 字符串，匹配 `^[a-z0-9][a-z0-9-]{1,47}$`；不可使用保留 ID `block-diagnostics` |
| `version` | 是 | 同时满足 `^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$` 与标准 SemVer（`golang.org/x/mod/semver`，禁 `+build`、前导零与空预发布段） |
| `name` | 是 | `LocalizedText`（`zh` 与 `en` 均非空，禁 Emoji） |
| `author` | 是 | 非空字符串，禁 Emoji |
| `summary` | 是 | `LocalizedText`（`zh <= 80` 字符，`en <= 140` 字符，禁 Emoji）；说大白话描述解决什么问题，禁写内部实现或免责声明 |
| `category` | 推荐（语言包必填） | 商店 5 个展示分类：`"appearance"`（外观）、`"edit"`（编辑）、`"organize"`（整理）、`"ai"`（AI）、`"tools"`（工具，未填默认）；另有 `"language"`（代码高亮，仅搜索或已安装时可见）。已停用的 `"sync"` / `"publish"` 归入 `"tools"`，官方插件须显式填写现行分类 |
| `entry` | 非纯声明式必填 | `{"js": "main.js"}`（`.js`/`.mjs`，内置 `quickjs-ng` ES module + `/runtime/block-sdk.js`）或 `{"wasm": "plugin.wasm"}`（WASI Preview 1，`.wasm <= 32 MiB`），二选一。**已废弃并拒绝 `entry.command`（含 `null`）**。路径须插件内相对路径、无首尾空白、无任意 `..` 子串、无 `\`/`:`/符号链接。仅声明原生内容块、语言扩展、离线或表格 `file_viewers` 与独立代码块渲染器时可省略（`themes` 必填 `entry`） |
| `surfaces` | 否 | 仅允许 `["settings_page"]` 或 `[]`（省略等同 `[]`）；其余表面由 `contributes` 自动派生 |
| `permissions` | 否 | 去重字符串数组，共 **31 项**合法权限（见 §1.2） |
| `network_domains` | 否 | `<= 64` 项（大小写不敏感去重），约束 `host.http.request` 目标主机与重定向：精确主机（`"api.example.com"`）、显式端口（`"127.0.0.1:8080"`）或单前缀通配（`"*.example.com"`，不含裸域），禁协议前缀/路径/空白。运行时始终拦截未指定/链路本地/`0.0.0.0/8`；配置本字段后普通域名解析到私网/回环 IP 也会被拒（显式 IP 与 `localhost`/`*.localhost` 除外） |
| `exec_allowlist` | 否 | `<= 8` 项（区分大小写），限制 `host.exec.run` 从宿主 `PATH` 无 Shell 启动的裸程序名（匹配 `^[a-zA-Z0-9._-]+$`，禁 `.`/`..`/路径分隔符）。硬禁解释器与 Shell（剥 `.exe`/`.cmd`/`.bat`/`.com` 按小写比对）：`sh`、`bash`、`zsh`、`dash`、`fish`、`cmd`、`powershell`、`pwsh`、`python`、`pythonw`、`py`、`pyw`、`node`、`perl`、`ruby`、`osascript` 及 `^(pythonw?\|pyw?)[0-9]+(\.[0-9]+)*$` |
| `contributes` | 否 | 宿主 UI、入站链接路由、文件查看器与语法扩展贡献对象（共 **23 类**，见 §4） |
| `icon` | 是 | `DuoIconSpec`：`view_box` 固定 `"0 0 24 24"`，`stroke_paths` 至少 1 条，可选 `fill_paths`、`accent_paths` 与 `accent_fill_paths`（**4 层合计 `<= 16` 条**、`<= 4096` 字节，每条 path `<= 256` 段且须以 `M`/`m` 开头；注：`UIIcon` 仅前 3 层无 `accent_fill_paths`） |
| `repo` | 否 | GitHub 仓库 `"owner/repo"`（`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`），上架商店时须与实际仓库一致 |
| `permission_reasons` | 否 | `map<Permission, LocalizedText>`，键须已声明在 `permissions` 中；每项 `zh <= 80`、`en <= 140` 字符、禁 Emoji；在权限确认卡与商店权限胶囊悬停中展示 |
| `beta` | 否 | 布尔值，默认 `false`（正式版省略；仅当交互/存储仍可能不兼容大改且未完成真机验证时使用） |

### 可选的 `ai` 能力说明

```json
{"ai":{"capabilities":[{"id":"sync","description":"同步已配置的笔记本","entry":"settings","requires_configuration":true,"side_effects":["network","file_write"]}]}}
```

顶层 `ai.capabilities` 允许 1–32 项。`id` 唯一，和可选 `side_effects` 中的每个标签都匹配 `^[a-z][a-z0-9_-]{0,31}$`，最多 16 个标签。`description` 为 1–240 字单行非空说明。`entry` 为 `settings` 时需声明 `settings_page` 且不填 `command`，为 `command` 时需填 `command` 指向已声明的非隐藏命令。`requires_configuration` 为可选布尔值。说明仅供发现，无法注册或授权操作。旧版宿主严格校验不识别该字段时省略它。

### 1.2 全部 34 项权限三层分类

1. **5 类敏感权限（共 19 项，首次安装或升级新增时弹用户确认卡）**：
   - **笔记与编辑（7 项）**：`table:read`（读取表格）、`table:write`（修改单元格和行列）、`notes:read`（列举/读取/打开笔记及性能快照）、`notes:write`（写入/按版本移入回收站）、`notes:path`（在 `plugin.command` `context.file` 接收本机绝对路径）、`editor:read`（读取编辑器选区）、`editor:write`（向编辑器插入/替换内容）
   - **系统凭据（1 项）**：`system:secrets`（系统钥匙串/凭据管理器中插件隔离凭据）
   - **剪贴板（2 项）**：`system:clipboard_read`、`system:clipboard_write`
   - **系统文件与外部操作（8 项）**：`commands:execute`（调用内置或其他插件的命令）、`system:trash`（经原生确认移入回收站）、`system:open`（打开链接、定位文件或经安全白名单外部打开文档）、`system:dialogs`（系统打开/保存文件与目录选择框）、`system:fs`（`host.fs.*` 授权路径读写与 `create_asset_url`）、`system:exec`（无 Shell 运行 `exec_allowlist` 程序）、`ai:complete`（调用宿主 AI 或打开 AI 面板）、`events:uri`（允许外部网页或应用经 `blockmd://plugin/<id>/<action>` 链接唤起插件并传入参数）
   - **网络访问（1 项）**：`network`（调用 `host.http.request`，配合 `network_domains` 限域）
2. **静默事件订阅（共 3 项，按需声明、不弹确认卡）**：
   - `events:note_saved`（订阅 `note.saved` / `note.deleted` / `note.renamed`）
   - `events:system`（订阅 `system.wake` / `network.changed` / `app.focus` / `notebook.renamed` / `notebook.removed` 及 `host.scheduler.*`）
   - `events:workspace`（订阅 `file.saved` / `note.opened` / `theme.changed` / `locale.changed`，仅投递已运行沙盒）
3. **默认放行权限（共 12 项，全系统统一免显式声明）**：
   - `storage`、`system:notify`、`system:badge`，以及全部 9 项 `ui:*`（`ui:titlebar`、`ui:settings`、`ui:commands`、`ui:panels`、`ui:status`、`ui:notify`、`ui:sidebar`、`ui:appearance`、`ui:menubar`）。
   - **统一免声明**：所有 `ui:*`（含 `stages`、`themes`、`ignored_dirs`、`block_decorators` 对应 UI 权限）在运行期与本地开发轨统一免显式声明；若旧清单已写仍兼容，删除冗余权限时请同步删掉 `permission_reasons` 中对应的键。纯语言扩展必须保持 `permissions: []`。

### 1.3 运行时、超时与体积边界

- **堆外线性内存**：`wazero` 使用 OS 堆外分配器（Unix `mmap`/`mprotect`、Windows `VirtualAlloc`），预留 4 GiB 虚地址按需提交，单实例最高 **3 GiB**（49152 页），仅守 OS 物理防死线（剩余可用物理内存 `>= 1 GiB`）；固定 `--stack-size 1024`（`qjs-wasi.wasm` C 栈 ~2 MiB，**严禁改大或改 `0`**）；QuickJS 单字符串硬顶 `2^30-1`（~1 GiB，Base64+JSON 膨胀 4×–6×）；宿主保持 `GOMEMLIMIT=256 MiB`；普通插件空闲 `50s` 回收，常驻插件堆外 `> 256 MiB` 且空闲 `60s` 静默重建还页（**持有活跃 Stage/Dialog/面板/轮询时受空闲淘汰豁免**，请及时关闭闲置 Stage）。
- **环境变量白名单**：`BLOCK_PLUGIN_ID`、`BLOCK_DATA_DIR`、`BLOCKMD_PLUGIN_ID`、`BLOCKMD_DATA_DIR`、`BLOCKMD_DOWNLOADS_DIR`（均为宿主机绝对路径，供传给 `host.fs.*`，沙盒内无法直接用本地文件 API 打开；宿主仅只读挂载 `/plugin` 与 `/runtime`，`stderr` 保留末 64 KiB）。
- **协议与资源上限**：`stdout` 单行 `128 MiB`；并发在途 `host.*` 上限 `8`（**超限直接 `rt.abort()` 强杀**；无 `id` 的 `host.action.progress` 不占槽位）；`state.json` `32 MiB`；笔记读取/写入 `16 MiB`；`host.editor.insert` `4 MiB`；`host.stage.open/emit` `16 MiB`；`web/` 取消 4 MiB 单文件与 128 文件硬限并采用 `http.ServeContent` 流式直出；`host.fs.read`/`write` 取消 64 MiB 硬限并支持分片，`host.fs.list` 支持游标分页；`manifest.json` 上限 `256 KiB`；安装归档下载 `<= 64 MiB`、单文件 `<= 32 MiB`、解包总计 `<= 256 MiB`（tar 流 `<= 320 MiB`）、条目 `<= 8192`、单路径 `<= 1024` 字节且 `< 32` 级、禁止符号链接。
- **执行超时**：首载 `15s`、编辑预览 `8s`、定时轮询 `5s`、`plugin.command` `30s`、`events:workspace` `5s`、页面 `plugin.action` `120s`（Toast 动作 `30s`）、保存/删除与系统事件 `45s`（`events:note_saved` 含 `network`/`system:fs` 时 `135s`，`events:system` 含 `network`/`system:fs`/`system:exec` 时 `15s+120s`）、宿主回写响应分块写并重置 `5s` 超时、`plugin.shutdown` `2s`（强杀后等管道回收）。

---

## 2. 本地开发轨宽松模式 vs 公开商店严格模式

为消除轻量模型与本地调试的误杀摩擦，Block 在 **本地开发轨**（粘贴安装、`apps-dev/`）启用宽松容错，而在 **公开商店与 `block-plugin-check`** 保持严格门禁：

| 校验项 | 本地开发轨（粘贴安装 / `apps-dev/`） | 公开商店 / `block-plugin-check` |
| --- | --- | --- |
| `manifest.json` 未知字段 / 重复键 / 多余 `permission_reasons` | 降级为 Warning，不拒载 | 严格 `DisallowUnknownFields` 且禁重复键，直接拒载 |
| 静态文案含 Emoji | 降级为 Warning，不拒载 | 严格禁止 Emoji，直接拒载 |
| 单字符串多语言字段 | `name`/`summary`/`contributes.*.title\|tooltip\|text\|empty_placeholder`/`languages[].name`/`permission_reasons` 允许单字符串自动补双语 `{zh: s, en: s}`（单侧缺失自动镜像） | 必须双语对象 `{"zh": "...", "en": "..."}`（`-bilingual` 要求纯英文 `en`） |
| 外部 JSON 资产（`grammars/*.json` / `themes/*.json` / `pack.json`） | **始终严格解码**（`DisallowUnknownFields`，无宽松轨） | 同左，始终严格校验 |
| 缺省元数据与 `entry` 字符串 | 缺 `app`/`schema_version`/`version`/`author`/`summary` 自动补默认；`entry: "main.js"` 自动转 `{js\|wasm}`；缺 `icon` 补内置默认双色图 | 必填全部核心字段，合法 `entry` 对象与 `"0 0 24 24"` SVG 图标 |
| Windows 反斜杠路径（`entry.js`/`web/`） | `\` 自动归一化为 `/` | 严禁出现 `\` 或 `:` |
| `ui:*` 权限声明 | 全部 `ui:*` 统一免显式声明 | 全系统统一免显式声明；删除冗余默认放行权限可消除 `[WARN]` |
| `UIPage` 宽松解码（`DecodePageLenient`） | 忽略未知字段（含 `UIIcon`）；自动补空 `title`/`card.id`/控件默认；按钮缺 `variant` 默认 `"secondary"`；`log_list` 缺 `empty_text` 允许为空；`"true"`/`"false"` 兼容 bool | 严格 `DisallowUnknownFields`，必填字段与 JSON 类型严格匹配 |
| `plugin.action` 返回 `message` | 缺 `status` 时全轨自动将 `message` 回退写入 `status` | 全轨自动回退，但规范仍建议直接写 `status` |
| `serve(async ...)` 异步回调 | 原生支持同步与 `async`（`/runtime/block-sdk.js` 驱动微任务） | 同步与 `async` 均支持 |
| WebView DevTools | `file_viewers` / `stages` 自动开启 DevTools | 禁用 DevTools |
| `README.md` / `README.en.md` | 可省略 | 根目录需 `README.md`（官方/双语同步需 `README.en.md`） |

---

## 3. `UIPage` 与 16 种 `UIItem` 控件

- **同页 ID 唯一**：同一 `UIPage` 内，所有 `card.id`、表单控件 `item.id`、按钮 `button.id`（含 `header_actions` 与 `actions`）均须唯一。
- **宿主全托管红线（严禁自绘）**：标题栏面包屑、Pluck Switch 启停大开关、报错横幅与「复制报错给 AI」、`⋯` 菜单（含重新加载/查看说明/应用商店/卸载）、`settings_section` 单卡同名标题自动去重、双主题与 `appZoom`（70%–130%）均由宿主自动接管；**严禁自绘启停开关、卸载按钮或 `"已就绪"`/`"已启用"` 占位词**。
- **严格字段契约**：页面和控件只认已声明字段（商店严格模式会拒绝未知字段）。全部页面结构与 16 种 `UIItem` 控件的逐项字段见 3.3。

### 3.3 逐项字典（自动生成）

<!-- ui-reference:start -->
> 由 `bun run docs:sync` 从 Go 类型生成，请勿手改。可用下面任一名字（如 `UIPage`、`segmented`）调 MCP `get_plugin_guide` 只取一条。

### 页面结构

#### `UIPage`

插件页面（settings_page / settings_section / 面板 / 弹窗等）的根对象。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | `string` | ✓ | 非空；严格模式禁 Emoji。 |
| `status` | `string` |  | 短状态文本，闲置传 ""，不要写“已就绪”这类占位词。 |
| `progress` | `number` |  | 0–1 后台静态进度。 |
| `refresh_interval_ms` | `number` |  | 500–60000，0 关闭；只在正在查看 settings_page 时轮询。 |
| `header_actions` | `UIButton[]` |  | 插件设置页的首个 primary（无则首个 danger）在顶栏，其余在 ⋯。内嵌设置、侧栏、面板和弹窗在内容顶部显示可换行操作。 |
| `cards` | `UICard[]` | ✓ | 非空，最多 64 张卡，全部顶层 items 合计最多 400 项。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

- 同一页面内，所有 card.id、表单控件 item.id 和按钮 button.id（含 header_actions 与 actions）都必须唯一。
- 宿主全托管顶栏面包屑、启停开关、报错横幅与「复制报错给 AI」、⋯ 菜单、主题与缩放，严禁自绘启停开关或卸载按钮。
- 柔和色板键（用于 metrics[].tone、log_list 状态点/占比条、treemap.tiles[].color）："assets"（绿）、"config"（蓝）、"notes"（靛紫）、"history"（紫）、"recovery"（青）、"logs"（红）、"ai_sessions"（琥珀）。

#### `UICard`

页面中的一张分组卡片。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 页面内唯一；本地开发宽松模式下为空会自动补默认 ID。 |
| `title` | `string` |  | 卡片标题；严格模式禁 Emoji。settings_section 单卡同名标题会自动去重隐藏。 |
| `meta` | `string` |  | 卡片右上角简短说明文本。 |
| `badge` | `string` |  | 卡片右上角胶囊标签。 |
| `collapsible` | `boolean` |  | 为 true 时允许折叠；需 ui_capabilities 含 "card_collapse"。 |
| `default_collapsed` | `boolean` |  | 配合 collapsible: true 使用，初始收起卡片。 |
| `items` | `UIItem[]` | ✓ | 至少 1 项；若所有子项都被 visible_when 隐藏，整张卡片会自动隐藏。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIButton`

顶栏或卡片内的操作按钮，点击触发 plugin.action。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 动作 ID，整页按钮唯一，回调时作为 action_id 传入。 |
| `label` | `string` | ✓ | 按钮文字；严格模式禁 Emoji。 |
| `variant` | `"primary" \| "secondary" \| "danger" \| "link"` | ✓ | 严格模式必填（本地宽松模式缺省为 "secondary"）；"link" 需 ui_capabilities 含 "button_link"。 |
| `busy_label` | `string` |  | 执行中替换显示的文案；严格模式禁 Emoji。 |
| `success_label` | `string` |  | 成功后短暂显示的文案；严格模式禁 Emoji。 |
| `error_label` | `string` |  | 失败时顶栏错误胶囊显示的短文案；严格模式禁 Emoji。 |
| `retry_label` | `string` |  | 失败时顶栏重试按钮的文案；严格模式禁 Emoji。 |
| `icon` | `UIIcon \| string` |  | 按钮前导图标（内置名简写或 UIIcon 对象）；需 ui_capabilities 含 "item_icons"。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIOption`

segmented、select 或 checklist 的单个选项。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `value` | `string` | ✓ | 非空提交值；checklist 内不可重复。 |
| `label` | `string` | ✓ | 非空显示文案（允许动态用户文本）。 |
| `detail` | `string` |  | 右侧等宽说明（如路径）；仅 checklist 渲染。 |
| `badge` | `string` |  | 行内小标签；仅 checklist 渲染，严格模式禁 Emoji。 |
| `tooltip` | `string` |  | 悬停提示；segmented、checklist 渲染。 |
| `tone` | `"" \| "accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error"` |  | 分段选项状态点色调；仅 segmented 渲染（需 "segmented_status"）。 |
| `channel` | `string` |  | 仅 segmented 允许（select 拒绝）；^[a-z0-9_-]{1,64}$，绑定同通道 host.action.progress（需 "segmented_status"）。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIKVRow`

kv 控件的一行只读键值对。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `label` | `string` | ✓ | 键名；严格模式禁 Emoji。 |
| `value` | `string` | ✓ | 值文本，非空（允许动态用户文本）。 |
| `tooltip` | `string` |  | 悬停完整提示；需 ui_capabilities 含 "kv_tooltip"。 |
| `icon` | `UIIcon \| string` |  | 行首图标（内置名简写或 UIIcon 对象）；需 ui_capabilities 含 "item_icons"。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIIcon`

UI 控件图标，支持内置名（含字符串简写）、内联双色矢量或胶囊圆点三种互斥形式。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | `string` |  | 宿主内置图标名（小写字母、数字或 '-'，≤ 64 字符）；也可直接写纯字符串如 "refresh"。 |
| `view_box` | `"" \| "0 0 24 24"` |  | 内联矢量画布，使用路径形式时必须为 "0 0 24 24"。 |
| `fill_paths` | `string[]` |  | 内联矢量填充层 SVG path d 列表。 |
| `stroke_paths` | `string[]` |  | 内联矢量描边层 SVG path d 列表；路径形式至少 1 条。 |
| `accent_paths` | `string[]` |  | 内联矢量强调描边层 SVG path d 列表（不含 DuoIconSpec 的 accent_fill_paths）。 |
| `tooltip` | `string` |  | 悬停提示，三种形式均可附加。 |
| `chip` | `string` |  | 胶囊文字，≤ 16 字符且严格模式禁 Emoji；仅在 icon_strip 中绘制文字。 |
| `dot` | `boolean` |  | 在胶囊或图标位画强调圆点。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

- name、内联路径（view_box/fill_paths/stroke_paths/accent_paths）、chip/dot 三者互斥，不可混用。
- 内联矢量合计最多 16 条路径、≤ 4096 字节，每条最多 256 个绘图段且须以 M/m 开头。
- 用于 UIButton.icon、switch.icon、kv.rows[].icon 和 icon_strip.icons[]；需 ui_capabilities 含 "item_icons"。

#### `UIMetric`

metrics 宫格或 treemap.summary 中的单个数字指标。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `label` | `string` | ✓ | 指标名；严格模式禁 Emoji。 |
| `value` | `string` | ✓ | 指标值，非空（等宽字体展示）。 |
| `tone` | `"" \| "assets" \| "config" \| "notes" \| "history" \| "recovery" \| "logs" \| "ai_sessions"` |  | 可选柔和色板键（仅 metrics 控件生效，treemap.summary.metrics 忽略）；需 "metric_tone"。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UITreemapSummary`

treemap 顶部的总量摘要区。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `total_label` | `string` |  | 总量标题；严格模式禁 Emoji。 |
| `total_value` | `string` | ✓ | 总量显示文案（如 "15 MB"），非空。 |
| `sub_text` | `string` |  | 副说明文案。 |
| `metrics` | `UIMetric[]` |  | 附带小指标列表（仅显示 label 和 value）。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UITreemapEntry`

点击 treemap 某个图块后展开的单条明细。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | `string` | ✓ | 条目名称，非空。 |
| `path` | `string` |  | 可选路径说明。 |
| `bytes` | `number` |  | 无符号整数字节数。 |
| `count` | `number` |  | 可选子项数量。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UITreemapTile`

treemap 中的一个面积图块。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | 图块 ID，同图内唯一；省略 color 时也会用它查色板。 |
| `label` | `string` | ✓ | 图块标题；严格模式禁 Emoji。 |
| `detail` | `string` |  | 补充说明；严格模式禁 Emoji。 |
| `bytes` | `number` |  | 无符号整数字节数，决定图块面积占比。 |
| `file_count` | `number` |  | 可选文件数。 |
| `color` | `"" \| "assets" \| "config" \| "notes" \| "history" \| "recovery" \| "logs" \| "ai_sessions"` |  | 柔和色板键；省略时按 id 匹配，未命中用默认色。 |
| `entries` | `UITreemapEntry[]` |  | 选中此图块时下方展示的明细列表。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UILogEntry`

log_list 的单行记录（支持普通列表、占比条、缩略图、点击动作或时间轴节点/区间）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | `string` | ✓ | 主标题，非空。 |
| `sub_text` | `string` |  | 副标题或补充说明。 |
| `time` | `string` |  | 时间文本；双栏映射模式（全行 status="→"）下显示在右栏。 |
| `status` | `string` |  | 状态短文本；list 模式下全行传 "→" 且无可用 copy_text 时切为双栏映射并隐藏缩略图。 |
| `tone` | `"" \| "accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error" \| "assets" \| "config" \| "notes" \| "history" \| "recovery" \| "logs" \| "ai_sessions"` |  | 状态点支持语义色和柔和色板；ratio 占比条仅认柔和色板；timeline 下 danger/error/warning/warn 画空心点。 |
| `ratio` | `number` |  | 仅 list 模式生效；> 0 时画背景占比条（钳制 0.04–1.0）并隐藏状态点。 |
| `tooltip` | `string` |  | 悬停提示；启用 copy_text 且留空时默认提示 copy_text。 |
| `action_id` | `string` |  | ≤ 128 字节，非空白，严格模式禁 Emoji；需 "log_actions"。点击触发 plugin.action（list 下若同行有 copy_text 则优先复制；timeline 仅 event 行生效）。 |
| `copy_text` | `string` |  | ≤ 16 KiB 合法 UTF-8；仅 list 模式生效；需清单声明 system:clipboard_write，点击复制。 |
| `media_url` | `string` |  | ≤ 16 KiB 合法 UTF-8；仅 list 模式生效；需 "log_media"。仅支持无 userinfo 的 http/https，图片 ≤ 10 MiB 且 ≤ 8M 像素，SVG ≤ 1 MiB，全局缓存 64 项 / 96M 像素。 |
| `file_name` | `string` |  | ≤ 512 字节合法 UTF-8；仅 list 模式生效；用于推断文件图标及缩略图放大标题。 |
| `kind` | `"" \| "event" \| "span"` |  | 仅 timeline 模式生效；默认 "event"，"span" 为虚线可折叠区间。 |
| `badge` | `string` |  | 仅 timeline 的 span 行显示，左侧胶囊标签。 |
| `span` | `string` |  | 仅 timeline 的 span 行显示，右侧时间跨度（如 "16:09 → 16:53"）。 |
| `tags` | `string[]` |  | 仅 timeline 的 event 行显示；最多 24 条，每条非空。 |
| `details` | `string[]` |  | 仅 timeline 的 span 行显示；最多 64 条，每条非空，点击展开。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIPreviewCard`

preview（variant: "cards"）中的单张子卡片。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `badge` | `string` |  | 顶部小标签；严格模式禁 Emoji。 |
| `title` | `string` | ✓ | 卡片标题，非空。 |
| `body` | `string` |  | 卡片正文，最多渲染前 5 个非空行。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIPreview`

preview 控件的配置对象，支持文章、多卡、前后对比和计划列表四种形态。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `variant` | `"" \| "article" \| "cards" \| "diff" \| "plan"` |  | 渲染形态，留空默认 "plan"。 |
| `palette` | `"" \| "ocean" \| "paper" \| "ink" \| "warm"` |  | 预设色板，默认 "ocean"；暗色模式下仅 plan 形态会把 paper/warm 退化为宿主 Card 表面。 |
| `badge` | `string` |  | 右上角胶囊标签；严格模式禁 Emoji。 |
| `title` | `string` | ✓ | 预览标题，非空。 |
| `subtitle` | `string` |  | 等宽副标题（如目标输出路径）。 |
| `before` | `string` |  | 仅 diff 形态使用，最多 6 个非空行。 |
| `after` | `string` |  | 仅 diff 形态使用，最多 6 个非空行。 |
| `body` | `string` |  | 正文内容；article 最多 14 行（支持 # / ## / > / [tag] ），plan 最多 10 行，diff 最多 6 行。 |
| `cards` | `UIPreviewCard[]` |  | 仅 cards 形态使用（最多 3 列，宽 < 820px 时 2 列）；为空时退化按 article 渲染。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `UIVisibleWhen`

根据同页另一表单控件的当前值控制控件显隐。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `control_id` | `string` | ✓ | 监听的表单控件 id；该 id 不在当前 values 中时隐藏。 |
| `equals` | `string \| boolean \| number` |  | 与 in 至少填一个；bool 和 string 按严格 JSON 类型比对。 |
| `in` | `string[]` |  | 与 equals 至少填一个；非空时优先于 equals，按字符串匹配。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

#### `DuoIconSpec`

24×24 Ocean Paper 双色矢量图标，用于 manifest.icon、contributes 与宿主方法参数。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `view_box` | `"0 0 24 24"` | ✓ | 固定 "0 0 24 24"。 |
| `fill_paths` | `string[]` |  | 底层填充 SVG path d 列表（menubar_items 不绘制此层）。 |
| `stroke_paths` | `string[]` | ✓ | 描边 SVG path d 列表，至少 1 条。 |
| `accent_paths` | `string[]` |  | 强调描边 SVG path d 列表。 |
| `accent_fill_paths` | `string[]` |  | 强调填充 SVG path d 列表（仅 DuoIconSpec 支持，UIIcon 无此字段）。 |

只认上表字段，其他字段在商店严格模式下会被拒绝。

- 四层合计最多 16 条路径、总路径文本 ≤ 4096 字节，每条路径最多 256 个绘图段且须以 M/m 开头。

### 控件（按 `kind` 区分的 `UIItem`）

#### `segmented`

分段单选切换（建议 2–3 项）。

提交值类型：`string`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"segmented"` | ✓ |  |
| `id` | `string` | ✓ | 页面内唯一表单控件 ID。 |
| `label` | `string` |  | layout 不是 "full" 时必填；严格模式禁 Emoji。 |
| `value` | `string` | ✓ | 必须等于某个 options[].value。 |
| `options` | `UIOption[]` | ✓ | 至少 2 项（建议 2–3 项）；支持 tone/tooltip/channel（需 "segmented_status"）。 |
| `layout` | `"" \| "stacked" \| "full"` |  | "full" 铺满整行且可省 label；需 "form_layout"。 |
| `autosave` | `string` |  | 动作 ID；切换后立即触发 plugin.action（trigger: "autosave"）；需 "form_autosave"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "segmented",
  "id": "protocol",
  "label": "存储目标",
  "value": "webdav",
  "options": [
    {
      "value": "local",
      "label": "本地"
    },
    {
      "value": "webdav",
      "label": "WebDAV",
      "tone": "success"
    }
  ]
}
```

#### `select`

下拉单选菜单。

提交值类型：`string`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"select"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | 严格模式禁 Emoji。 |
| `value` | `string` | ✓ | 必须等于某个 options[].value。 |
| `options` | `UIOption[]` | ✓ | 至少 1 项；仅渲染 value/label，禁止填 channel。 |
| `placeholder` | `string` |  | 未选中时的占位文案。 |
| `autosave` | `string` |  | 动作 ID；选择后立即触发自动保存；需 "form_autosave"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "select",
  "id": "format",
  "label": "导出格式",
  "value": "pdf",
  "options": [
    {
      "value": "pdf",
      "label": "PDF"
    },
    {
      "value": "html",
      "label": "HTML"
    }
  ]
}
```

#### `input`

文本输入框，默认单行。

提交值类型：`string`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"input"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | 严格模式禁 Emoji。 |
| `value` | `string` | ✓ |  |
| `placeholder` | `string` |  | 严格模式禁 Emoji。 |
| `layout` | `"" \| "stacked"` |  | 设为 "stacked" 改为上下排布；需 "form_layout"。 |
| `autosave` | `string` |  | 动作 ID；失焦或停打 800ms 后触发自动保存；需 "form_autosave"。 |
| `multiline` | `boolean` |  | 设为 true 改为多行输入，值里用真实换行分隔；需 "input_multiline"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "input",
  "id": "endpoint",
  "label": "服务器地址",
  "value": "",
  "placeholder": "https://dav.example.com",
  "autosave": "save"
}
```

#### `folder`

本地文件夹（可选文件）路径选择器。

提交值类型：`string`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"folder"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | 严格模式禁 Emoji。 |
| `value` | `string` | ✓ | 本机绝对路径或 ""。 |
| `layout` | `"" \| "stacked"` |  | 设为 "stacked" 展示完整路径条；需 "form_layout"。 |
| `accept_extensions` | `string[]` |  | 非空时额外显示文件选择按钮（如 [".zip", ".pdf"]）；需 "file_picker"。仅为弹窗过滤提示，插件仍须自行校验文件类型。 |
| `autosave` | `string` |  | 动作 ID；选完路径立即触发自动保存；需 "form_autosave"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

- 用户选中的目录或文件会自动登记该路径的 system:fs 读写授权。

```json
{
  "kind": "folder",
  "id": "source",
  "label": "导入目录或压缩包",
  "layout": "stacked",
  "value": "",
  "accept_extensions": [
    ".zip"
  ]
}
```

#### `secret`

带显示/隐藏切换的密码或令牌输入框。

提交值类型：`string`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"secret"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | 严格模式禁 Emoji。 |
| `value` | `string` | ✓ |  |
| `placeholder` | `string` |  | 严格模式禁 Emoji。 |
| `layout` | `"" \| "stacked"` |  | 设为 "stacked" 改为上下排布；需 "form_layout"。 |
| `autosave` | `string` |  | 动作 ID；失焦或停打 800ms 后触发自动保存；需 "form_autosave"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "secret",
  "id": "api_key",
  "label": "访问令牌",
  "value": "",
  "placeholder": "sk-..."
}
```

#### `switch`

Ocean Paper Pluck Switch 布尔开关。

提交值类型：`boolean`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"switch"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | 严格模式禁 Emoji。 |
| `value` | `boolean` | ✓ | 严格模式须为布尔值（本地宽松模式兼容 "true"/"false"）。 |
| `icon` | `UIIcon \| string` |  | 行首图标；需 ui_capabilities 含 "item_icons"。 |
| `autosave` | `string` |  | 动作 ID；拨动开关立即触发自动保存；需 "form_autosave"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

- 仅用于插件内部功能开关；不要自绘整个插件的启停大开关（由宿主顶栏全托管）。

```json
{
  "kind": "switch",
  "id": "auto_sync",
  "label": "保存后自动同步",
  "value": true
}
```

#### `checklist`

多选勾选列表或可添加/移除目录的文件夹列表。

提交值类型：`string[]` · 需要能力键：`checklist`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"checklist"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` |  | 可选；省略且卡片仅有此一项时，全选/+ 按钮会合并进卡片顶栏。严格模式禁 Emoji。 |
| `value` | `string[]` |  | 已勾选的 options[].value 数组（省略或 null 按 [] 处理）。 |
| `options` | `UIOption[]` |  | 选项列表（value 不可重复）；支持 label/detail/badge/tooltip，为空时展示 empty_text。 |
| `empty_text` | `string` |  | 空列表占位文案；严格模式禁 Emoji。 |
| `add_folder` | `boolean` |  | 为 true 时改为目录添加/移除模式（右上角 + 选目录并自动授权）；需 "checklist_add_folder"。 |
| `autosave` | `string` |  | 动作 ID；勾选或增删后立即触发自动保存；需 "form_autosave"。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

- 只在卡片顶层可用，严禁放进 group.fields。

```json
{
  "kind": "checklist",
  "id": "folders",
  "add_folder": true,
  "value": [
    "/Users/name/Work"
  ],
  "empty_text": "点击 + 添加文件夹",
  "options": [
    {
      "value": "/Users/name/Work",
      "label": "Work",
      "detail": "~/Work"
    }
  ]
}
```

#### `group`

把多个表单控件并排放在同一行，各子项独立写入 values[field.id]。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"group"` | ✓ |  |
| `fields` | `UIItem[]` | ✓ | 至少 2 项；只允许 input、secret、segmented、select、folder、switch。子项未设 layout 时默认 "stacked"（switch 保持横排）。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

- 不可嵌套 group，也不可放入 checklist、actions 或任何展示类控件。

```json
{
  "kind": "group",
  "fields": [
    {
      "kind": "input",
      "id": "host",
      "label": "主机",
      "value": ""
    },
    {
      "kind": "input",
      "id": "port",
      "label": "端口",
      "value": "8080"
    }
  ]
}
```

#### `actions`

卡片底部的操作按钮行（点击触发 plugin.action）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"actions"` | ✓ |  |
| `buttons` | `UIButton[]` | ✓ | 至少 1 个按钮。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

- 只在卡片顶层可用，不可放进 group.fields。

```json
{
  "kind": "actions",
  "buttons": [
    {
      "id": "save",
      "label": "保存",
      "variant": "primary"
    },
    {
      "id": "help",
      "label": "说明",
      "variant": "link"
    }
  ]
}
```

#### `kv`

只读键值对状态行。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"kv"` | ✓ |  |
| `rows` | `UIKVRow[]` | ✓ | 至少 1 行。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "kv",
  "rows": [
    {
      "label": "当前笔记本",
      "value": "工作区",
      "tooltip": "/Users/name/Notes/Work"
    }
  ]
}
```

#### `metrics`

1–4 列数据指标宫格（窄屏 < 760px 自动折为 2 列）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"metrics"` | ✓ |  |
| `metrics` | `UIMetric[]` | ✓ | 至少 1 项。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "metrics",
  "metrics": [
    {
      "label": "笔记",
      "value": "128",
      "tone": "notes"
    },
    {
      "label": "附件",
      "value": "14.2 MB",
      "tone": "assets"
    }
  ]
}
```

#### `treemap`

Bento 空间占比分布图，支持点击图块查看明细。

需要能力键：`treemap`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"treemap"` | ✓ |  |
| `id` | `string` |  | 同页有多个 treemap 时请填不同 id，用来隔离选中态。 |
| `summary` | `UITreemapSummary` |  | 顶部总量摘要区。 |
| `tiles` | `UITreemapTile[]` | ✓ | 至少 1 个图块，id 不可重复。 |
| `total_bytes` | `number` |  | 无符号整数总字节数；为 0 或省略时按 tiles[].bytes 自动求和。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "treemap",
  "id": "disk",
  "total_bytes": 15728640,
  "summary": {
    "total_label": "总计",
    "total_value": "15 MB"
  },
  "tiles": [
    {
      "id": "notes",
      "label": "笔记",
      "bytes": 10485760,
      "color": "notes"
    }
  ]
}
```

#### `preview`

实时视觉预览卡（文章、多卡、前后对比或计划列表）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"preview"` | ✓ |  |
| `preview` | `UIPreview` | ✓ | 预览内容配置，详见 UIPreview。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "preview",
  "preview": {
    "variant": "article",
    "palette": "paper",
    "title": "导出预览",
    "badge": "HTML",
    "body": "# 标题\n> 正文摘要"
  }
}
```

#### `log_list`

运行日志、占比条、可点击/可复制列表或垂直时间轴。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"log_list"` | ✓ |  |
| `id` | `string` |  | 同页有多个 log_list 时建议填写，用来隔离时间轴展开态和行状态。 |
| `label` | `string` |  | 列表上方可选小标题。 |
| `variant` | `"" \| "list" \| "timeline"` |  | 默认 "list"；"timeline" 需 ui_capabilities 含 "log_timeline"。 |
| `empty_text` | `string` | ✓ | 严格模式必填非空且禁 Emoji（本地宽松模式允许留空）；entries 为空时显示。 |
| `entries` | `UILogEntry[]` |  | 记录数组，详见 UILogEntry。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "log_list",
  "empty_text": "暂无记录",
  "entries": [
    {
      "title": "welcome.md",
      "sub_text": "Work",
      "time": "14:20",
      "status": "成功",
      "tone": "success",
      "action_id": "open_0"
    }
  ]
}
```

#### `icon_strip`

横向图标与胶囊预览条。

需要能力键：`item_icons`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"icon_strip"` | ✓ |  |
| `label` | `string` |  | 左侧说明文字；严格模式禁 Emoji。 |
| `icons` | `(UIIcon \| string)[]` |  | 最多 32 个 UIIcon（可写内置名简写）；为空时显示 empty_text。 |
| `empty_text` | `string` |  | icons 为空时的占位文案；严格模式禁 Emoji。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

- 只在卡片顶层可用，不可放进 group.fields。

```json
{
  "kind": "icon_strip",
  "label": "顶栏图标",
  "icons": [
    {
      "name": "message-square",
      "tooltip": "反馈"
    },
    {
      "chip": "同步中",
      "dot": true
    }
  ],
  "empty_text": "无"
}
```

#### `progress`

可绑定独立通道的实时进度条。

需要能力键：`progress_bar`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | `"progress"` | ✓ |  |
| `id` | `string` |  | 可选渲染键；省略时回退使用 channel。 |
| `label` | `string` |  | 与 status 至少填一个；严格模式禁 Emoji。 |
| `status` | `string` |  | 与 label 至少填一个；实时进度下会被通道文案覆盖。 |
| `channel` | `string` |  | 匹配 ^[a-z0-9_-]{1,64}$，绑定同通道 host.action.progress 的实时进度、旋转与色调。 |
| `progress` | `number` |  | 0–1 静态进度比例。 |
| `tone` | `"" \| "accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error"` |  | 进度条与状态点色调。 |
| `tooltip` | `string` |  | 悬停提示；实时进度运行中会被通道进度文本替换。 |
| `visible_when` | `UIVisibleWhen` |  |  |

此控件只认上表字段。

```json
{
  "kind": "progress",
  "id": "p_git",
  "channel": "git",
  "label": "Git 同步",
  "status": "已最新",
  "progress": 1,
  "tone": "success"
}
```
<!-- ui-reference:end -->


## 4. 全部宿主挂载点（`manifest.contributes`）、表面与 `context`

### 4.1 多表面隔离与通用上限

- 表面标识：`"settings_page"`（来自 `manifest.surfaces`）、`"settings_section:<id>"`、`"panel:<id>"`、`"sidebar_section:<id>"`、`"dialog:<id>"`。宿主按 `(plugin_id, notebook_root, surface)` 独立隔离加载态、表单值、忙碌态与定时刷新。
- 所有贡献项 `id` 须匹配 `^[a-z][a-z0-9_-]{0,31}$` 且同类唯一。
- 数量上限：`titlebar_buttons` 3、`settings_sections` 8、`commands` 64、`page_menu` 16、`editor_menu` 16、`slash_menu` 16、`sidebar_menu` 16、`tab_menu` 16、`panels` 8、`sidebar_sections` 4、`file_badges` 4、`file_icons` 1、`ignored_dirs` 32、`backdrops` 8、`block_types` 8、`block_decorators` 8、`themes` 8、`stages` 8、`file_viewers` 16、`status_items` 4、`dialogs` 16、`menubar_items` 2、`languages` 16、`uri_handlers` 16。

### 4.2 全部 24 类 `contributes` 字段速查

> 每一类都有一个可直接安装的最小插件：见 [模板 06 · 挂载点菜谱](../templates/06-contributes-recipes.md)，或用 MCP `get_plugin_guide("<键名>")` 只取那一类。

打开面板、弹窗、设置、工作区页面、笔记或文件，以及插入编辑器内容、预填 AI 草稿，都需要用户主动操作。后台事件、初始化、渲染和自动保存不可触发这些操作，宿主拒绝时返回 `-32007`。

页面、编辑器、文件树、标签页菜单默认各展示前三项插件操作，其余可从「更多插件操作」展开。状态栏在空间不足时自动收纳。侧栏区块始终可以折叠。文件徽标超过两个时，首项旁的 `+N` 汇总其他徽标。用户指定首选主题后，其他主题的 `host.ui.set_theme_skin` 返回未激活状态。用户可单独关闭主题对速记窗口和 AI 状态的外观修改，以及各插件的提示、系统通知和应用图标角标。

| 贡献字段 | 关键字段与行为 |
| --- | --- |
| `titlebar_buttons` | `id`、`icon`、`tooltip`、`command` 与 `panel` **二选一**；可选 `default_pinned`（默认 `true`）、`menu`（`<= 8` 项右键菜单，**工具抽屉列出全部可见按钮，窗口变窄时自动收纳并保留附加操作**）。`host.titlebar.set_button` `badge <= 3` 字符（`"."`/`"•"`/`"dot"` 显 6px 圆点） |
| `settings_sections` | `id`、`title`、`tab`（`"ai"`\|`"appearance"`\|`"folders"`\|`"shortcuts"`）、可选 `icon`；派发表面 `settings_section:<id>`（常规设置优先放 `settings_page`） |
| `commands` | 可用 `allow_plugin_calls: true` 公开某条可见命令，默认仅用户可调用。`id`、`title`、可选 `icon`、`shortcut`（如 `"cmd-alt-p"`，宿主保留键优先）、`hidden`（`true` 时不可配 `shortcut`，不入命令面板/快捷键设置）。非隐藏命令自动托管到「设置 → 快捷键」与插件页底部 |
| `page_menu` | 页面右上角 `…` 菜单（全页面可见）：`id`、`title`、`command`、可选 `icon`（与可见顶栏按钮同命令时自动去重） |
| `editor_menu` | Markdown 正文、源码编辑器及表格单元格的右键菜单。使用 `id`、`title`、`command` 和可选的 `icon`。 |
| `slash_menu` | Markdown 块编辑器空段输入 `/` 或 `、`，也可点空段旁的加号。必填 `id`、`title` 和本插件已声明的 `command`。可选 `icon`、`keywords`（最多 24 个非空单行字符串，每个最多 64 字节）、整数 `order`（−1000 至 1000，默认 0）。负数在内置项之前，其余在之后，按数值升序排列。同值保留插件和清单顺序。搜索按匹配度排序，同分保留原顺序。 |
| `sidebar_menu` | 左侧文件树右键菜单（**仅当前激活笔记本内路径**）：`id`、`title`、`command`、可选 `icon`、`targets`（`["note"]` 默认，或 `["note", "folder"]`） |
| `tab_menu` | 顶部标签页右键菜单（支持笔记本外文件页）：`id`、`title`、`command`、可选 `icon` |
| `panels` | 右侧边栏面板：`id`、`title`、`icon`；表面 `panel:<id>`，经 `host.ui.open_panel`/`toggle_panel` 控开关 |
| `sidebar_sections` | 左侧栏文件树下方折叠卡片：`id`、`title`、`icon`、可选 `collapsible`/`default_collapsed`；表面 `sidebar_section:<id>` |
| `file_badges` | 文件树行尾角标（单行最多占两个位置，每作用域上限 `512` 条，`text <= 4`、`tooltip <= 120` 禁 Emoji）：`id`、`icon`、可选 `tooltip`；经 `host.sidebar.set_badges` 推送 |
| `file_icons` | 自定义图标包（最多 1 个，每作用域上限 `2048` 条、`recent <= 6`）：`id`、`pack`（相对 `.json <= 512 KiB`，严格解码含 `schema_version: 1`、`categories` 1–16、`icons` 1–256 用 `ref` 或 `spec`、`keywords <= 24`）、可选 `title`、`picker`/`sync_tabs`（默认 `false`）、`context_menu`（默认 `true`） |
| `ignored_dirs` | 目录名字符串数组（`<= 32` 项，1–128 字节，非 `.`/`..` 且无 `/`/`\`/NUL，精确匹配），从文件树/扫描/搜索中排除 |
| `backdrops` | 编辑区或全屏背景（全局单活，最多 640 图元；**只声明不会显示，须调 `host.ui.set_backdrop` 启用**）：`id`、`title`、`icon`，可选 `pattern`（`scatter`\|`grid`\|`watermark`\|`corners`\|`paper_dots`\|`paper_grid`；**任何图案的 `icon` 都必须含 `stroke_paths`**）、`density`、`contrast`、`scope`（`editor`\|`window`，兼容 `fullscreen`）、`opacity`（`0.01`–`0.35`，渲染钳制 `0.03`–`0.25` 默认 `0.09`）、`tint`、`dark_glow` |
| `status_items` | 底部状态栏（`text <= 40` 禁 Emoji、`tooltip <= 200`，空 `text` 隐藏，**不支持自绘复杂图标组合**）：`id`、可选 `text`（`LocalizedText`）、`command`、`icon`；经 `host.status.set` 动态更新 |
| `dialogs` | 模态弹窗：`id`、`title`、可选 `width`（`320`–`720`，默认 `460`）、`icon`；表面 `dialog:<id>`，经 `host.ui.open_dialog` 打开并返回 `dialog_token` |
| `menubar_items` | 系统菜单栏图标（**仅绘制 `stroke_paths`/`accent_paths`，只写 `fill_paths` 会隐形！**）：`id`、`icon`、`tooltip` 及 `command`/`menu`（互斥，`menu <= 16`，支持 `separator: true` 与 `input: "clipboard"` 需 `system:clipboard_read`；动态 `host.menubar.set <= 20` 项、`title <= 16`、`payload <= 4096B` 仅内存态）/`drop`（`command`、`accept`、`extensions <= 32`，**拖放仅 macOS 支持**）至少其一。命令触发显 `…`，结束短显 `status` **4 秒**（后台发系统通知，macOS 裸二进制无法发系统通知） |
| `block_types` | 最多 8 种原生块。用 `id`、`language`、`title` 声明，可选 `style`、`template`、`icon`、`keywords`、`order`。[会议清单示例](../templates/06-contributes-recipes.md#block-types-会议清单) |
| `block_decorators` | `block_kind: "code"` 用 `id`、`language`、`renderer` 注册代码块，下文有示例。普通装饰用`id`、`signature_prefix`（`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,63}$`）、`default_callout`（`note`\|`tip`\|`important`\|`warning`\|`caution`）、可选 `block_kind`（`quote`\|`paragraph`\|`callout`）、`legacy_tag_prefix`、`callout_by_kind`、`empty_placeholder` |
| `themes` | 外部 JSON 主题皮肤（**必须搭配 `entry`**，全局单活互斥）：`id`、`title`、`file`（相对 `.json <= 512 KiB`，严格解码禁未知字段，规范见 §4.5）；经 `host.ui.set_theme_skin` 切换 |
| `stages` | 离线 WebView 舞台（全局单活，不随 `appZoom` 缩放，`Esc` 可关闭）：`id`、`title`、`entry`（`web/` 内 HTML）、`full_window`（`true` 时 `:root` 注入 `--stage-titlebar-height`/`--stage-inset-left`/`--stage-inset-right`，顶栏写 `--app-region: drag`、按钮 `no-drag`） |
| `file_viewers` | 原生表格用 `renderer: "table"` 和 `separator`，省略 `entry`，详见[模板 04](../templates/04-large-file-viewer.md)。以下为网页模式。按标签页隔离的离线文件查看器/编辑器（LRU 最多 6 页，独立缩放 `0.25..4.0`；只读零 `main.js` 零权限；文件树遵循用户的「显示非 Markdown 文件」设置）：`id`、`title`、`extensions`（1–32 项）、`entry`（`web/` 内路径）、可选 `icon`、`editable`（`true` 需 `notes:write`/`system:fs` 解锁 `markDirty`/`save`）、`os_assoc`（默认 `true`）、`priority`（`-1000`..`1000`，默认 `85`，宿主将自动匹配优先级限制为最高 `85`） |
| `languages` | 零进程零权限语法高亮（`category: "language"`、`permissions: []`），单行正则超时 `15ms`，详见 §6 |
| `uri_handlers` | 入站 `block://plugin/<id>/<action>?...` 与 `blockmd://plugin/<id>/<action>?...` 链接路由（上限 16，须声明敏感权限 `events:uri`）：`action`（匹配 `^[a-z0-9][a-z0-9_-]{0,47}$`，同插件唯一）、`title`（`LocalizedText`）、可选 `description`（`LocalizedText`）。宿主拒绝含 `user@`、超 32 KiB、含 NUL 及未声明 action，向 `plugin.uri` 投递 `{action, raw_url, path, query, query_all, fragment, timestamp}`（可选返回 `message`/`status`、`body`、`tone`、`open_path`、`reveal_path`） |

### 一个渲染器适配桌面、协同网页和手机

在 `contributes.block_decorators` 中加入 `{"id":"tasks","block_kind":"code","language":"daily","renderer":"render.js"}`。`daily` 对应 Markdown 围栏标签。独立渲染器用 `permissions: []`，可省 `entry` 和 `surfaces`。

```js
// render.js
export default function render({code, language}) {
  return {rows: code.split('\n').map((label, i) => ({label, line: i + 1}))}
}
```

- `language` 用 `^[a-z][a-z0-9_-]{0,47}$`，避开内置预览、别名和 `plaintext`。同名时优先使用首个启用的渲染器。
- `renderer` 指向插件内的 `.js` 或 `.mjs` 文件，最多 2 MiB。默认导出同步函数。每次使用独立 QuickJS 实例，只传本块 `code`（最多 128 KiB）和 `language`。无 `host.*`、网络或笔记本访问。执行限时 3 秒，JSON 结果最多 2 MiB。
- 可返回 `title`、`rows`（最多 256 行）和一张图。`image` 传 PNG 的 Base64 正文，`svg` 传静态 SVG 字符串，两者选一。SVG 用基础形状、路径、文本和颜色属性，省去脚本、样式、事件和外部引用。
- `rows` 每项用 `label`、可选 `value` 展示文字。`line` 从 1 开始，绑定围栏内的原文行。带 `task: true` 时，行内须有 Markdown 任务标记，如 `- [ ] 带相机`。Block 负责更改、撤销、只读权限和协同同步。
- 发起人的 Block 为访客提供加密预览。访客设备只显示结果。未安装、超限或渲染失败时保留源码。

### 4.3 `plugin.command` 的 `context` 全量字段表

| 字段 | 出现条件 | 说明 |
| --- | --- | --- |
| `source` | 始终存在 | `"palette"` \| `"shortcut"` \| `"titlebar"` \| `"page_menu"` \| `"editor_menu"` \| `"slash_menu"` \| `"sidebar_menu"` \| `"tab_menu"` \| `"status"` \| `"menubar"` \| `"menubar_drop"` \| `"plugin"` |
| `caller_plugin_id` | `source` 为 `plugin` 时 | 发起调用的插件 ID。跨插件调用只传这两个上下文字段 |
| `note` | 活动笔记或右键笔记本内文件时 | 相对当前笔记本的 `/` 路径（笔记本外文件或文件夹时为空） |
| `folder` | `sidebar_menu` 右键文件夹时 | 文件夹相对路径（此时 `note` 为空） |
| `file` | 需声明 `"notes:path"` | 目标本机绝对路径（含非 Markdown 文件与笔记本外文件；无打开标签时为空） |
| `selection` | 需声明 `"editor:read"` | 编辑器当前选中文本 |
| `menubar_item` | 菜单栏来源 | 触发的 `menubar_items[].id` |
| `payload` | 动态菜单栏项触发时 | `host.menubar.set` 写入的载荷字符串（`<= 4096` 字节） |
| `kind` | 菜单栏拖放或 `input: "clipboard"` | `"files"` \| `"image"` \| `"text"`（一次只下发一种，按文件 > 图片 > 文本优先） |
| `files` | `kind` 为 `"files"` 或 `"image"` | 本机绝对路径数组（`<= 50` 项；剪贴板图片存为临时 PNG，24 小时后自动清理） |
| `text` | `kind` 为 `"text"` | 文本内容（`<= 64 KiB`） |

`plugin.command` 返回 `result`（均可选）：`ok`、`tone`、`status`（非空时弹右上角 Toast，菜单栏后台态改发系统通知并在图标旁短显 4s）、`body`、`action`、`show_plugin_icon`、`copy_text`（需 `system:clipboard_write`，后台态也能安全写剪贴板）。

选择斜杠命令后，Block 清除触发文字，再发送 `source: "slash_menu"`。该次命令的 `host.editor.insert` 会校验触发时的插入位置。笔记、内容或光标已变时停止写入。多块内容请合并为一次插入。

### 4.4 统一菜单、缩放托管边界与保留快捷键黑名单

- **全托管菜单与缩放边界**：
  - 原生 UI 与 6 类应用内菜单（`editor_menu`、`slash_menu`、`page_menu`、`sidebar_menu`、`tab_menu`、`titlebar_buttons[].menu`）均由宿主统一渲染，**自动随全局窗口缩放 `appZoom`（`70%–130%`）等比缩放**。
  - 当用户在编辑器内调整正文缩放（`70%–130%`）时，**`editor_menu` 与 `slash_menu` 会随正文自动同步缩放**，插件无需任何适配。
  - **3 个不随 `appZoom` 缩放的例外**：① `stages` WebView（独立于 `appZoom`，`full_window: true` 时注入 DIP 尺寸 CSS 变量）；② `file_viewers` WebView（按标签页保存独立缩放 `0.25..4.0` + 双指捏合）；③ `menubar_items`（OS 原生系统菜单）。
  - **应用内菜单硬性限制**：不支持多级子菜单、分组分隔线（仅 `menubar_items` 支持 `separator: true`）、禁用态或自定义材质/字号/颜色样式；`page_menu`/`editor_menu`/`slash_menu`/`sidebar_menu`/`tab_menu` 均**不显示快捷键提示**（`titlebar_buttons[].menu` 附加菜单可以显示快捷键）。
- **宿主保留快捷键黑名单**（命中以下组合键时插件 `commands[].shortcut` 运行期直接被忽略）：
  - 固定应用键：`cmd-,`/`o`/`q`/`s`/`w`、`cmd-shift-p`/`t`、macOS `cmd-alt-f`、非 mac `cmd-h`/`ctrl-f4`；
  - 编辑器与窗口保留键：`f2`、非 mac `f1`/`f3`/`f11`/`shift-f3`、`cmd-a/b/c/d/e/f/g/i/u/v/x/y/z/1..9/=/−/0/\ /[/]`、`cmd-shift-s/v/x/z/=/−/[/]/g`、`cmd-shift-alt-v`、`cmd-alt-c/left/right`、`ctrl-tab`、`ctrl-shift-tab`、`ctrl-pageup/pagedown`。
  - 任意文本输入框聚焦时，无 `Cmd`/`Ctrl`/`Alt` 的裸键、光标/删除键及常用文本编辑键优先归输入框；导图/大纲键盘导航激活时优先截取方向键。

### 4.5 主题皮肤完整规范（`themes/*.json`）

#### 可选的主题界面元素

在 `themes/dawn.json` 旁放置 `themes/dawn.ui.json`。只将 `dawn.json` 登记到 `contributes.themes`。旧版忽略配套文件。`host.ui.theme_skin_state` 返回 `ui_version >= 1` 表示支持此格式。沿用已有的主题设置、权限和单一激活规则。

```json
{
  "schema_version": 1,
  "icons": {"search": {"view_box": "0 0 24 24", "stroke_paths": ["M16 16L21 21M17 10A7 7 0 1 0 3 10A7 7 0 1 0 17 10Z"]}},
  "illustrations": {"no-note": {"light": "art/day.webp", "dark": "art/night.webp"}},
  "sidebar": {"scene": "image", "image": {"light": "art/hills.png"}, "motion": "drift"},
  "start_actions": ["write", "search", "ai"]
}
```

- 只有 `schema_version` 必填，未用的分组可省略。文件上限 512 KiB，拒绝未知字段和重复键。停用主题插件后恢复原有外观。
- `icons` 最多 256 项。用内置图标 ID（`assets/icons/<id>.*.svg`）或 `plugin:<插件ID>/<按钮ID>` 对应 `DuoIconSpec`。顶栏与抽屉共用同一个位置标识。显示、固定、配色、点击范围和命令由 Block 管理。用户指定的文件图标保持原有图形。
- `illustrations` 支持 `no-folder`、`empty-folder`、`no-note`、`read-error`、`ai-greeting`、`ai-disabled`。`no-note` 推荐宽幅，其余推荐 4∶3。每张图必填 `light`，省略 `dark` 时复用 `light`。
- 图片路径相对插件根目录，只接受 PNG 或 WebP 普通文件。单张最多 2 MiB，每边最多 2048 像素。每个预设的图片去重后合计最多 8,388,608 像素。
- `sidebar` 可用示例中的 `image`，`motion` 默认 `still`，可选 `drift`。也可使用下方的矢量场景。关闭装饰时隐藏，滚动、窗口失焦或系统要求减少动态效果时暂停。
- `start_actions` 按顺序列出 1 至 3 个互不重复的 ID，保留 `write`。其余可选 `search`、`ai`、`open-folder`、`new-folder`。Block 提供名称和快捷键，AI 停用时隐藏对应入口。操作由用户触发。

#### 侧栏矢量场景（`ui_version >= 2`）

在 `.ui.json` 中写 `"sidebar":{"scene":"dusk"}`，将 `dusk.scene.json` 放在配色文件旁。旧版 `ocean` 引用缺少场景文件时复用预装包的图层。场景上限 128 KiB，按顺序绘制 1 至 64 层。

```json
{"schema_version":1,"layers":[
  {"kind":"disc","x":0.7,"y":0.35,"radius":10,"light":"#ffd695","dark":"#dae8fa","part":"orb"},
  {"path":"MQ","points":[0,40,120,20,240,40],"to":[0,42,120,50,240,42],"stretch":true,"stroke":2,"light":"#99ccec","dark":"#6284a8","period":10}
]}
```

- 每层至少提供 `light` 或 `dark`，缺色的模式跳过该层。`kind` 支持 `wash`、`glow`、`disc`、`path`（默认）。`x`、`y` 是锚点比例（0–1），`radius` 最多 128。`part` 可选 `orb` 或 `mascot`，跟随对应显示开关。
- `path` 以 `M` 开头，最多 64 个 `M/L/Q/C/Z` 指令，依次从 `points` 取 2/2/4/6/0 个坐标（±512）。默认以高度 60 等比绘制，`stretch` 将 240×60 映射到整条侧栏装饰区。`stroke` 为 0 时填充，上限 16。
- `period` 是往返周期（1–600 秒），`delay` 是相位偏移（0–600 秒）。`to` 与 `points` 等长，`opacity` 和 `end_opacity` 取 0–1。`calm_only` 只在舒缓模式绘制，`calm_motion` 只在舒缓模式运动。
- 界面主题的昼夜配色均指定 `Paper` 且均省略 `Accent` 时，沿用应用强调色。

#### 配色字段

- **全局单活与严格校验**：全应用同一时刻最多激活 1 套皮肤（启用新皮肤自动关闭旧皮肤）；文件 `<= 512 KiB` 且始终严格解码禁未知字段。
- **字段清单**：`id`（必填 `^[a-z][a-z0-9_-]{0,63}$`）、`shell_style`（`""` 默认玻璃 / `"glass"` / `"solid"`；为空时 `light`/`dark`/`surfaces` 至少填一）、`chrome_dark`（bool：浅色下强行用 `OceanDark` 外壳）、`fonts`（`{ "serif": "...", "display": "..." }`，各 `<= 512` 字符无换行/NUL）、`light`/`dark`/`surfaces`（`#rrggbb` 或 `#rrggbbaa`；**暗色模式下若 `surfaces.paper` 感知亮度 `> 0.5` 将自动跳过改用 `dark` 色板**）、`quick_note`（`{ border_accent, header_tint, badge_text: {zh, en}, flash_accent }`）、`ai_indicator`（`{ style, accent, label: {zh, en} }`）。
- **全部 100 个合法 PascalCase 配色 Token 键名**（**严格区分大小写，严禁写小写如 `paper`/`muted`**，否则运行期静默忽略）：
  - **基础与表面（9）**：`Shell`、`Sidebar`、`SettingsBG`、`Paper`、`Card`、`Menu`、`Text`、`TextSecondary`、`Placeholder`
  - **强调与交互（12）**：`Accent`、`AccentHover`、`AccentPressed`、`AccentText`、`Hover`、`Selected`、`SelectedBorder`、`Hairline`、`SidebarBorder`、`BtnBorder`、`ScrollThumb`、`ScrollThumbHover`
  - **图标层（6）**：`IconFill`、`IconShade`、`IconDetail`、`IconLitFill`、`IconLitShade`、`IconLitDetail`
  - **开关（7）**：`SwitchTrackOff`、`SwitchTrackHover`、`SwitchTrackPressed`、`SwitchKnob`、`SwitchKnobOff`、`SwitchKnobBorder`、`SwitchKnobShadow`
  - **菜单与气泡（18）**：`MenuBorder`、`MenuIcon`、`MenuMuted`、`MenuHover`、`MenuSeparator`、`MenuDangerFG`、`MenuDangerHoverBG`、`MenuDangerHoverFG`、`TooltipBG`、`TooltipBorder`、`TooltipDivider`、`TooltipMuted`、`TooltipAccent`、`TooltipDanger`、`TooltipDangerBorder`、`TooltipPillBG`、`TooltipPillBorder`、`TooltipPillFG`
  - **状态与 Diff（10）**：`Danger`、`DangerSurface`、`Warning`、`WarningSurface`、`Success`、`SuccessSurface`、`DiffAddBG`、`DiffAddFG`、`DiffDelBG`、`DiffDelFG`
  - **编辑器正文与语法（38）**：`CodeBG`、`QuoteBar`、`SelectionBG`、`SelectionFG`、`Link`、`InlineCodeFG`、`InlineCodeBG`、`InlineCodeHoverBG`、`InlineCodeEditBG`、`CodeBlockBG`、`HintBand`、`ListGuide`、`ListBullet`、`TodoBG`、`TodoRing`、`TodoRingHover`、`AnnotationBG`、`AnnotationActive`、`AnnotationDone`、`AnnotSendFG`、`AnnotSendDot`、`FindMatch`、`FindActive`、`FindRing`、`SearchHighlight`、`OutlineBarLit`、`OutlineBarDim`、`CodeLine`、`GutterText`、`SyntaxKeyword`、`SyntaxString`、`SyntaxComment`、`SyntaxNumber`、`SyntaxFunction`、`SyntaxType`、`SyntaxKey`、`SyntaxTag`、`SyntaxLiteral`

---

## 5. `window.blockView` 完整方法表与离线 WebView 安全模型

`file_viewers`（按标签页隔离，LRU 缓存最多 6 个活跃页，**同样支持 `/__asset/<token>/<name>`**）与 `stages` 均运行在同源离线协议上（macOS `block-plugin://<id>/`，Windows `http://<id>.block-plugin.localhost/`）：

- **现代离线安全策略**：
  - 已移除误杀 SVG 命名空间与库注释的源码 `https?://` 正则扫描；
  - WebView `ContentRules` + 导航锁（`OnWillNavigate` / 禁弹窗）+ 严格离线 CSP：死锁 **`connect-src 'self' data: blob:`**（彻底封死 Windows WebView2 WebSocket 外泄），放开 `script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; worker-src 'self' blob:; frame-src 'self' blob:; object-src 'self' blob:; media-src 'self' data: blob:`；
  - 同源流响应（`/__block_file__`、`/web/*`、`/__asset/<token>/<name>`）采用 `http.ServeContent` 原生支持 HTTP `Range`，严禁加 `Content-Disposition: attachment`；
  - 自动采集前端 `window.onerror`、`unhandledrejection` 与 `console.error`（每页最多 30 条）上报宿主供「复制报错给 AI」使用；`apps-dev` 插件自动开启 DevTools。
  - `stages` 在 `full_window: true` 时自动往 `:root` 注入 `--stage-titlebar-height`、`--stage-inset-left`、`--stage-inset-right` 三个 CSS 变量（顶栏拖动手柄写 `--app-region: drag`、按钮 `no-drag`）；`Esc` 在无弹窗时直接关闭 Stage。注意 `stages` 不会自动注入 `palette` 或 `dataset.theme`，需自行通过 `getInitState()` 与 `onEvent("theme.changed")` 适配主题。

### 5.1 `window.blockView` 方法全表

| 方法 | 适用表面 | 参数与返回值 | 说明 |
| --- | --- | --- | --- |
| `getFileInfo()` | `file_viewers` | `() => Promise<{ plugin_id, viewer_id, path, name, ext, size, editable, readonly, theme, dark, locale, palette }>` | 笔记本内 `path` 为相对路径，笔记本外仅返回文件名；`palette` 含 `{ theme, dark, bg, fg, cardBg, border }` |
| `getFileUrl()` | `file_viewers` | `() => Promise<string>` | **异步 Promise（必 `await`）**，返回同源 Range 流 URL（`"/__block_file__?v=<rev>"`），大文件/PDF/媒体首选 |
| `readText()` | `file_viewers` | `() => Promise<string>` | 读取当前绑定文件的 UTF-8 文本（已取消 16 MiB 截断，大文件仍建议用 `getFileUrl()` 流式读） |
| `readBase64()` | `file_viewers` | `() => Promise<string>` | 读取当前绑定文件的 Base64 编码（已取消 32 MiB 截断，大二进制仍应走 `getFileUrl()`） |
| `markDirty(bool)` | `file_viewers` | `(dirty: boolean) => Promise<{ ok, dirty }>` | 标记标签页未保存状态（需 `editable: true` + `notes:write` 或 `system:fs`） |
| `save(content)` | `file_viewers` | `(content: string \| { base64: string }) => Promise<{ ok, size }>` | 需 `editable: true` 和写权限。原子写回绑定的普通文件。检测到文件被替换，或与首次读取、上次保存的内容不一致时拒绝写入。请保留编辑内容，提示用户核对外部版本。 |
| `openWithDefaultApp()` | `file_viewers` | `() => Promise<{ ok: true }>` | 窗口聚焦态下用系统默认软件打开当前绑定文件（硬禁可执行与脚本文件；Stage 中请通过 `invoke` 调用 `host.system.open_file`） |
| `revealInFolder()` | `file_viewers` | `() => Promise<{ ok: true }>` | 窗口聚焦态下在 Finder / 资源管理器中高亮定位当前绑定文件（Stage 中请通过 `invoke` 调用 `host.system.reveal`） |
| `reportError(detail)` | `file_viewers` / `stages` | `(detail: string) => Promise<void>` | 主动上报前端错误到宿主（返回 `Promise<void>`，单页自动捕获最多 30 条） |
| `onThemeChange(fn)` | `file_viewers` | `(fn: (palette) => void) => unsub` | 监听亮/暗主题切换；同时支持定义全局回调 `window.__blockSetTheme = (mode, palette) => ...` 与 `document.documentElement.dataset.theme` |
| `getInitState()` | `stages` | `() => Promise<{ plugin_id, stage_id, route, locale, dark, ...stateFields }>` | **将 `host.stage.open` 传入的 `state` 对象直接铺平到顶层**（非对象时放 `value`），并附加 `plugin_id`/`stage_id`/`route`/`locale`/`dark`（**无 `state` 包装层，无 `theme` 字段**） |
| `invoke(action, payload)` | `stages` | `(action: string, payload?: any) => Promise<any>` | 调用后端 `main.js` 的 `plugin.stage_action` 并返回结果 |
| `onEvent(fn)` | `stages` | `(fn: (ev) => void) => unsub` | 监听 `"stage.state"`、`"theme.changed"`、`"locale.changed"` 及 `host.stage.emit` 推送事件 |
| `close()` | `stages` | `() => Promise<void>` | 请求宿主关闭当前舞台 WebView |

---

## 6. 声明式语言语法（`grammars/*.json`）

- **`contributes.languages` 单条字段**（最多 16 条）：`id`（必填 `^[a-z][a-z0-9_-]{0,31}$`）、`name`（必填 `LocalizedText`）、`extensions`（与 `filenames` 至少其一，`<= 16` 项匹配 `^\.[a-z0-9][a-z0-9._-]{0,23}$`，最长后缀优先）、`filenames`（`<= 16` 项基本名 `<= 64` 字节）、`aliases`（`<= 16` 项，代码块围栏标识）、`display_tags`（`<= 8` 项，`<= 24` 字节，禁 Emoji）、`grammar`（必填插件内相对 `.json <= 256 KiB`）。
- **`grammars/*.json` 顶层字段**（严格解码禁未知字段；**Go RE2 引擎无正负前瞻/后顾，且单行分词超时硬限 `15ms` 超时降级纯文本**）：必填 `schema_version: 1` 与 `states`（1–63 个状态 `^[a-zA-Z_][a-zA-Z0-9_-]{0,31}$`，每状态 `<= 128` 规则，总计 `<= 512` 规则，栈深上限 9）；可选 `line_comment`、`block_comment: [open, close]`、`word_chars`、`tab_size`（0–16）、`hard_tabs`、`brackets`、`auto_close`、`initial_state`（默认 `"root"`）、`sample`。
- **`GrammarRule` 字段**：必填 `match`（RE2，自动 `\A(?:...)` 锚定到当前 `line[pos:]`）；可选 `line_start`（仅第 0 列匹配）、`token`（下表 25 合法值之一）、`captures`（`"1"`–`"16"` 映射 token）、`next` / `push` / `pop`（三者至多其一；与 `token`/`captures` 五者至少其一；零宽匹配须伴状态转移且连续上限 8 次）。空行直接返回且行尾不触发零宽 `$` 退栈，单行结构勿压栈，标识符规则请置于关键字规则之后。
- **全部 25 个合法 `token` 名称**：`text`、`keyword`、`type`、`function`、`variable`、`property`、`constant`、`number`、`string`、`escape`、`regexp`、`comment`、`operator`、`punctuation`、`tag`、`attribute`、`meta`、`heading`、`emphasis`、`strong`、`link`、`code`、`inserted`、`deleted`、`invalid`。
- **内置常用语言**（无需重复造轮子，重名时插件优先）：C/C++/C#、Java/Kotlin/Scala/Groovy/Gradle、Swift/Dart、Go（含 `go.mod`/`go.sum`）、Rust、Python、Ruby、PHP、Lua、R、Elixir/HEEx、JS/TS/HTML/Vue/Svelte/Astro/Handlebars/EJS/Go-Helm 模板、CSS/SCSS/Less、JSON/JSONC/JSONL、YAML/TOML/INI/Dotenv、Surge/Nginx/Apache/HAProxy/Caddyfile/SSH/Crontab/Procfile/Ignore/Hosts/HTTP、XML/Plist、SQL/Prisma/GraphQL/Protobuf/Thrift、Shell/PowerShell/Batch、Dockerfile/Makefile/CMake/Justfile/HCL/Nix/Zig、ERB/Jinja/Diff/Markdown。
