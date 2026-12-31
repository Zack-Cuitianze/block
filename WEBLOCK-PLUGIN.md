# Web Block 能否做成官方 Plugin：可行性评估

评估日期：2026-12-31  
评估基线：官方稳定版 `v1.0.1644`（commit `d7fa1c5d840928a40a8e70df3f5163b9d5181ae0`）；另参考预览版 `v1.0.1760`。

## 结论

**目前的 Web Block（笔记正文内嵌、可交互的实时网页）不能做成纯官方 plugin；要保持功能等价，必须保留核心集成。**

原因不是缺少“插件入口”或菜单，而是插件的内联块渲染始终是**静态、无状态、无宿主桥接**的：

- `block_types` 只能把围栏文本排成 `card` / `checklist` / `fields`，由宿主原生绘制成文字行。
- `block_decorators` 的代码块渲染器运行在一次性 QuickJS 中，只能返回文字行和一张静态 PNG/SVG；不能访问 `host.*`、网络或笔记，更不能创建 WebView。
- `stages` 和 `file_viewers` 虽然用 WebView，但只能显示插件自己的**离线页面**，不能加载互联网页面；舞台还是全局单活的全屏层，文件查看器属于独立标签页，都不是正文内联块。
- 官方文档也明确写了：任意内联 HTML、修改原生布局需要修改主程序。

因此这一轮 `v1.0.1645` 继续把 Web Block 作为核心内联块发布，` ```web ` 围栏仍是笔记源文件的一部分，在线页面的 WebView 生命周期、隔离和交互由宿主掌控。

## 官方“新规范”到底新在哪里

插件系统在 `v1.0.1599` 就已经存在。`v1.0.1644` 是在原有 manifest / QuickJS / 权限 / 商店体系上扩展能力，并没有推出另一套插件格式。

`v1.0.1599` → `v1.0.1644` 的主要新增：

| 方向 | 变化 |
| --- | --- |
| 声明式原生块 | 新增 `contributes.block_types`（最多 8 个，样式仅 `card`、`checklist`、`fields`）；只有 `manifest.json`、没有 `entry` 的插件也能生效 |
| 斜杠菜单 | 新增 `contributes.slash_menu`（最多 16 项），可把插件的 `command` 插到 `/`、`、` 或空段加号菜单，并支持负数 `order` 排到内置项之前 |
| 插件间调用 | 新增权限 `commands:execute`、命令的 `allow_plugin_calls`、`host.commands.list/execute`；被调用命令会收到 `source: "plugin"` 和调用方 ID |
| 原生表格 | 新增 `table:read` / `table:write`、`host.table.read/edit`，以及 `file_viewers[].renderer: "table"` |
| 思维导图与编辑器菜单 | 新增 `host.mindmap.*`；`editor_menu` 从 Markdown 扩展到源码编辑器和表格单元格 |
| 其他 | `events:workspace` 新增 `file.saved`；本地开发清单不再接受已退役的 `entry.command`；权限从 31 项扩到 34 项，`contributes` 从 22 类扩到 24 类 |

到预览版 `v1.0.1760`，manifest / 贡献点 / 插件命令 API 没有新的结构性变化，主要是商店、AI 引导和体验打磨。但 `v1.0.1760` 的主程序新增了**核心功能**：普通 HTTPS 链接可在笔记正文内嵌网页、支持 Expand / 右键嵌入、共享持久化会话，并最多保留 3 个隐藏的活动页面。这项能力属于主程序，仍未开放为插件贡献点。

## Web Block 需求与 v1.0.1644 插件能力对照

| Web Block 需要的能力 | v1.0.1644 Plugin API | 结论 |
| --- | --- | --- |
| 在笔记中插入一个可持久化的围栏块 | `block_types` / `block_decorators` / `host.editor.insert` 可以写围栏，` ```web ` 也能保留在 Markdown 中 | 部分可以 |
| 在正文内渲染实时网页 | `block_types` 只返回文字行；`block_decorators` 只返回结构化静态视图；没有内联 WebView 挂载点 | 不可以 |
| 支持互联网 URL、本地 HTML、localhost/本地站点 | 插件舞台/查看器强制离线 CSP，导航只允许同源或插件自己的离线入口；`host.http.request` 只能取数据，不能显示页面 | 不可以 |
| 在正文内控制页面的导航、滚动、刷新、重试、错误态和高度 | 内联渲染器无状态、同步且有 3 秒超时，无法持有 DOM / 控制器 / 宿主回调 | 不可以 |
| 编辑 URL、名称、高度并在正文展开或独立窗口查看 | 插件命令、设置页、面板、对话框可做外围 UI，但不能驱动正文内联块的原生 WebView，也不能决定其行高 | 不可以 |
| 按站点作用域隔离、独立 WebView 生命周期、安全策略 | 没有对应的内联块权限模型和挂载生命周期 | 不可以 |
| 斜杠命令、菜单、设置页、独立面板 | `commands`、`slash_menu`、`editor_menu`、`settings_page`、`panels` 等 | 可以，但只是外围 |

关键证据（均为 `v1.0.1644` 树内文件）：

- `internal/plugins/block_types.go:13-24`：原生块只声明 id、语言、标题、模板、样式、图标等字段；`:31-35` 只允许 `card`、`checklist`、`fields`。
- `internal/plugins/block_types.go:85-118`：渲染器逐行生成 `blockview.View{Title, Rows}`，不执行插件代码，也不产生浏览器视图。
- `docs/zh/plugins/reference/manifest-and-ui-schema.md:942`：`block_types` 是宿主渲染的原生块；`:943` 与 `:961-965`：代码块装饰器只拿到 `code`/`language`，只能返回文字行与静态 SVG/PNG。
- `docs/zh/plugins/reference/manifest-and-ui-schema.md:945`：`stages` 是全局单活的离线 WebView；`:946`：`file_viewers` 是标签页隔离的离线文件查看器，不是正文内联块。
- `docs/zh/plugins/00-architecture-and-router.md:16`：WebView 离线，不可加载 CDN；`:19`：任意内联 HTML、修改原生布局需要修改主程序。
- `docs/zh/plugins/reference/workflows.md:256`：跨笔记查询、正文内嵌 HTML 等需要扩展宿主。

## 可选的交付路线

1. **保留核心补丁（当前方案，功能等价）**  
   `v1.0.1645` 已把现有 ` ```web ` 实现移植到 `v1.0.1644`，完整保留正文内联实时网页、本地文件/本地站点、正文内展开与独立窗口。

2. **纯插件降级方案（不等价）**  
   可以做一个官方 plugin，提供斜杠命令/菜单、一个离线侧栏或舞台来列出和管理“网页书签”，再用系统浏览器打开 URL。它不能把网页真正嵌进笔记正文，也不能在插件 WebView 中加载互联网或 localhost 页面，因此不建议作为 Web Block 的替代品。

3. **官方开放内联网页贡献点后再迁移（长期可行）**  
   需要主程序先公开类似 `contributes.web_blocks` / `inline_embeds` 的宿主贡献点，并由核心提供稳定的 WebView 控制器，插件只负责外围 UI 和内容策略。最小接口应包含：
   - 正文内按块挂载的宿主 WebView，以及 mount / update / resize / destroy / visibility 生命周期；
   - 明确的网络与本地资源权限：`https`、`file://`、localhost / 本地站点，加上域名 allowlist；
   - 按块或站点隔离的 cookie / storage 与导航、弹窗、下载策略；
   - 与现有 Markdown 围栏兼容的元数据 schema（URL、名称、高度），以及停用插件后的只读回退；
   - 宿主拥有安全边界，插件不能直接接触 WebView 内部或获得宿主桥接。

   一旦该接口存在，可以把当前核心实现拆成“核心持有 WebView 控制器 + 第一方 Web Block 插件负责命令、编辑对话框、校验与设置”，从而减少 fork 的长期维护成本。

## 给 Eachan 的反馈要点

可以这样发：

> Eachan 你好，我把基于 Block 的 Web Block 移到了 v1.0.1644，也看了新的插件规范。现在 `block_types`、`block_decorators`、`stages`、`file_viewers` 都很完整，但我还没找到能让插件在笔记正文里挂载一个实时 WebView 的贡献点：内联块渲染器只能返回静态 rows/图，stages/file_viewers 又是离线的。我想问下，后续有没有计划把 v1.0.1760 那种正文内嵌网页能力开放成插件 API，或者允许第三方内联 WebView 块？我们愿意把 Web Block 迁成插件，支持 https、本地 HTML / 本地站点、编辑 URL/名称/高度和正文内/独立窗口展开；如果官方愿意提供宿主 WebView 控制器和网络权限模型，我可以先做一个小原型或 PR。

## 本轮决定

- 保持 Web Block 的核心内联实现，发布 `v1.0.1645`（基于官方稳定版 `v1.0.1644`）。
- 暂不发布“Quasi-Web Block”插件，因为降级后无法满足正文内实时网页这一核心需求。
- 若官方后续开放内联 WebView 贡献点，再把当前宿主实现拆为首方插件，并同步保留对已有 ` ```web ` 笔记的兼容。
