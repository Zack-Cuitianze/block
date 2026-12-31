# Web Block 能否做成官方 Plugin：可行性评估

评估日期：2026-12-31  
评估基线：官方稳定版 `v1.0.1644`（commit `d7fa1c5d840928a40a8e70df3f5163b9d5181ae0`）；另参考预览版 `v1.0.1760` 与 [官方 issue #26「Web Block」](https://github.com/eachann1024/block/issues/26)。

## 结论

**目前的 Web Block（笔记正文内嵌、可交互的实时网页）不能做成纯官方 plugin；要保持功能等价，必须保留核心集成。**

原因不是缺少“插件入口”或菜单，而是插件的内联块渲染始终是**静态、无状态、无宿主桥接**的：

- `block_types` 只能把围栏文本排成 `card` / `checklist` / `fields`，由宿主原生绘制成文字行。
- `block_decorators` 的代码块渲染器运行在一次性 QuickJS 中，只能返回文字行和一张静态 PNG/SVG；不能访问 `host.*`、网络或笔记，更不能创建 WebView。
- `stages` 和 `file_viewers` 虽然用 WebView，但只能显示插件自己的**离线页面**（HTML/JS 等资源必须随插件打包），不能直接加载互联网页面；舞台还是全局单活的全屏层，文件查看器属于独立标签页，都不是正文内联块。
- 官方文档也明确写了：任意内联 HTML、修改原生布局需要修改主程序。
- 这不是只靠读代码得出的推断：项目所有者已经在 issue #26 中确认，当前插件 API **不能把实时计算器嵌进笔记，也不能创建独立原生窗口**；在笔记内嵌网站需要修改 Block 本身。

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

到预览版 `v1.0.1760`，manifest / 贡献点 / 插件命令 API 没有新的结构性变化，主要是商店、AI 引导和体验打磨。但 `v1.0.1760` 的主程序新增了**核心功能**：普通 HTTPS 链接可在笔记正文内嵌网页、支持 Expand / 右键嵌入、共享持久化会话，并最多保留 3 个隐藏的活动页面。这项能力属于主程序，仍未开放为插件贡献点。项目所有者在 issue #26 中说明，这是收到 Desmos 例子后直接加到官方 `main` 的方案。

## Web Block 需求与 v1.0.1644 插件能力对照

| Web Block 需要的能力 | v1.0.1644 Plugin API | 结论 |
| --- | --- | --- |
| 在笔记中插入一个可持久化的围栏块 | `block_types` / `block_decorators` / `host.editor.insert` 可以写围栏，` ```web ` 也能保留在 Markdown 中 | 部分可以 |
| 在正文内渲染实时网页 | `block_types` 只返回文字行；`block_decorators` 只返回结构化静态视图；没有内联 WebView 挂载点 | 不可以 |
| 支持互联网 URL、本地 HTML、localhost/本地站点 | 插件舞台/查看器只加载插件自己的离线资源；可通过 `network` 权限和 `host.http.request` 拉取在线数据，再由 Stage 展示数据，但不能直接导航或显示第三方网页、localhost 页面 | 不可以直接显示 |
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
   可以做一个官方 plugin，提供斜杠命令/菜单、一个离线侧栏或舞台来列出和管理“网页书签”，用 `host.http.request` 获取在线数据，再用系统浏览器打开 URL。它不能把第三方网页真正嵌进笔记正文，也不能在插件 WebView 中直接加载互联网或 localhost 页面，因此不建议作为 Web Block 的替代品。

3. **官方开放内联网页贡献点后再迁移（长期可行）**  
   需要主程序先公开类似 `contributes.web_blocks` / `inline_embeds` 的宿主贡献点，并由核心提供稳定的 WebView 控制器，插件只负责外围 UI 和内容策略。最小接口应包含：
   - 正文内按块挂载的宿主 WebView，以及 mount / update / resize / destroy / visibility 生命周期；
   - 明确的网络与本地资源权限：`https`、`file://`、localhost / 本地站点，加上域名 allowlist；
   - 按块或站点隔离的 cookie / storage 与导航、弹窗、下载策略；
   - 与现有 Markdown 围栏兼容的元数据 schema（URL、名称、高度），以及停用插件后的只读回退；
   - 宿主拥有安全边界，插件不能直接接触 WebView 内部或获得宿主桥接。

   一旦该接口存在，可以把当前核心实现拆成“核心持有 WebView 控制器 + 第一方 Web Block 插件负责命令、编辑对话框、校验与设置”，从而减少 fork 的长期维护成本。

## Issue #26 的对话进展与后续沟通

截至 2026-12-31 核对，[issue #26「Web Block」](https://github.com/eachann1024/block/issues/26) 是开放中的功能讨论；仓库里其余近期 issue 多为发版/CI 机器人记录。

- **2026-12-26，所有者最初建议插件路线**：为了保持核心笔记体验简洁，他希望把 Web Block 作为可选插件，建议用 Create Plugin，发布到单独的公开仓库并加上 `blockmd-plugin` topic，不需要向 Block 提 PR。
- **2026-12-29，所有者承认插件无法覆盖完整工作流**：在你解释 Desmos 内联计算器和独立窗口需求后，他回复“之前太快地暗示插件能复现完整 Desmos 工作流”，明确说当前插件 API 不能把实时计算器嵌进笔记，也不能创建独立原生窗口；当时给出的临时替代是用 `system:open` / `host.system.open_url` 在系统浏览器打开 Desmos，再把浏览器放在笔记旁边。
- **插件联网范围被官方澄清**：插件可以在声明 `network` 权限后通过 `host.http.request` 访问网络（所有者实测本地服务、文档站和 GitHub API 均成功；不授权时请求被拦截）。离线 Stage 虽然不能直接加载第三方页面，但可以调用 `window.blockView.invoke` 请求插件的 `plugin.stage_action` 拉取实时数据再展示；官方指南和 AI 提示词已补充示例。因此准确说法是“Stage 不能直接显示实时网页”，不是“插件不能联网”。
- **2026-12-29，官方把内嵌网页做进主程序**：所有者被 Desmos 例子说服后，在官方 `main` 加入 **inline web pages**：把 `https://www.desmos.com/calculator` 这类 HTTPS 地址单独放一行，点 Expand 即可在笔记内展开、拖底边调整大小、在默认浏览器打开，点 Link 收起，Markdown 仍是普通链接，无需插件或本地补丁。他实测 Desmos 在 macOS 上可内嵌并在重启后恢复；登录态按设备共享，未保存的图仍可能丢失。
- **Bilibili 兼容问题仍在**：所有者复现了内嵌视图提示浏览器需要升级的问题，说明这项仍然开放，未随内嵌网页功能一起解决。
- **2026-12-30，转入微信沟通**：你已发送好友申请（用户名 Zack）；所有者给出的是 WeChat `each1026`，先等他通过。

### 这些回复对我们的意义

1. **插件不可行的判断已被项目所有者亲口确认**，并且你的具体反馈直接促使官方把 HTTPS 正文内嵌做成核心功能。之后不必再论证“能不能用现有插件实现完整版”，可以把问题推进到“官方是否愿意公开内联 WebView 的插件贡献点”。
2. **官方核心功能已经覆盖了一大部分通用场景**（HTTPS 链接、Expand 展开、重启恢复、共享登录态）。我们的核心补丁目前仍有明确差异化价值的部分是：本地 HTML、localhost/本地站点、自有 `web` 围栏与 URL/名称/高度元数据、独立窗口、按实例的隔离与细粒度控制。后续同步官方稳定版时应重点评估如何与 inline web pages 共存，避免同一个页面出现两套冲突的入口。
3. **Bilibili 兼容性是官方也已知的问题**，不是我们 fork 独有的回归；如果要继续做网页内嵌体验，可以把它作为与官方共同排查的案例，而不是承诺已经兼容所有现代网站。
4. **你之前计划提供的 Markdown 总结现在可以更聚焦**：总结现状与剩余 API 缺口即可，同时直接反馈官方 inline web pages 在你保存的 Desmos 图上的实际表现。

### 后续可发给 Eachan 的要点（尚未发送）

> Eachan，谢谢！我看到你把 inline web pages 加到了 main，也谢谢澄清插件联网的边界——Stage 可以通过 `host.http.request` 拉数据，但不能直接显示第三方网页。我这边会拿保存的 Desmos 图测试 main 上的内嵌网页并把结果反馈给你；Bilibili 的兼容问题我也看到了。等微信通过后我们再细聊。我想确认一下：正文内联 WebView 以后有没有可能开放成插件 API？目前我的原型相比官方 HTTPS 内嵌主要多了本地 HTML、本地站点、自定义 `web` 围栏/尺寸和独立窗口这些能力；如果官方愿意提供宿主侧的内联挂载点和网络权限模型，我可以整理成插件或提出更具体的 API 建议。

## 本轮决定

- 保持 Web Block 的核心内联实现，发布 `v1.0.1645`（基于官方稳定版 `v1.0.1644`）。
- 暂不发布“Quasi-Web Block”插件，因为降级后无法满足正文内实时网页这一核心需求。
- 将官方 inline web pages 视为后续稳定版必须评估的宿主能力；在此之前保留本地 HTML、本地站点和独立窗口等官方尚未覆盖的能力。
- 若官方后续开放内联 WebView 贡献点，再把当前宿主实现拆为首方插件，并同步保留对已有 ` ```web ` 笔记的兼容。
