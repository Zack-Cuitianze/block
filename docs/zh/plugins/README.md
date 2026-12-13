<!-- ai-guide:skip-start -->
# Block 插件开发文档

> [返回文档中心](../README.md) · [L0 架构总控地图](00-architecture-and-router.md) · [全量 `host.*` API 字典](reference/host-api-reference.md) · [清单与 UI Schema](reference/manifest-and-ui-schema.md) · [安装、调试与上架](reference/install-debug-and-store.md) · [AI 路由规范](../plugin-dev-for-ai.md)

---
<!-- ai-guide:skip-end -->

Block 插件体系采用 **1 + 6 + 3 模块化单源结构**（1 份总控地图 + 6 份零删节可运行模板与菜谱 + 3 份权威参考）。无论你是零基础用户让 AI 生成插件并一键粘贴安装，还是专业开发者准备发布到公开商店，都可以按需直达对应模块。

> **免 Git 零环境起步**：在 Block 桌面端打开「设置 → 应用商店」，点击页头 **「✦ 创建插件」** 一键复制提示词发给任意 AI，再点 **「粘贴代码安装」** 即可立刻生效（首次安装默认启用，无需安装 Git、Go 或 Node）。

已有功能先查[插件目录、调用入口与源码边界](catalog.md)。本机 MCP 用 `get_plugin_guide` 传 `{"topic":"catalog","locale":"zh"}`。

## 模块地图（1 + 6 + 3）

### L0 · 总控地图（读完这一页就知道怎么拆）

| 模块 | 适用对象 | 核心内容 |
| --- | --- | --- |
| [00 · 架构总览与按需路由](00-architecture-and-router.md) | 所有开发者与 AI | 全景模块关系图、堆外 3 GiB 内存与大文件零拷贝设计、红绿灯能力速查表、按用户意图路由表与 5 条避免安装报错的规则 |

### L1 · 完整可运行场景模板与菜谱（零删节，直接抄用）

| 模板 | 典型场景 | 关键能力 |
| --- | --- | --- |
| [01 · 零依赖单文件工具](templates/01-single-file-tool.md) | 粘贴即装的小工具与配置页 | `/* @block-plugin {...} */`、同步/`async` `serve`、`UIPage` 表单、`host.storage.*`、`host.ui.toast` |
| [02 · 笔记、选区与 AI 助手](templates/02-note-editor-ai.md) | 笔记润色、总结、保存自动处理 | `host.notes.read/write`（`expected_revision` 与脏状态）、`host.editor.*`、`host.ai.complete`、`events:note_saved` |
| [03 · 文件树识别与原生/外部打开](templates/03-file-tree-and-open.md) | 识别 `.pdf`/`.docx` 等非 Markdown 文件 | 文件树右键菜单、`host.workspace.open_file` 原生预览、`host.system.open_file` 系统默认软件打开 |
| [04 · 自定义文件查看器（任意格式）](templates/04-large-file-viewer.md) | 让 Block 在标签页打开任意格式（docx/xlsx/epub/PDF/媒体）或做全屏交互画布 | 零 `main.js` 纯声明式 `contributes.file_viewers`、`window.blockView.getFileUrl()` Range 流、`openWithDefaultApp()`/`revealInFolder()`，及 `stages` + `host.fs.create_asset_url()` |
| [05 · 零 JS 语言高亮与主题皮肤](templates/05-language-and-theme.md) | 小众语言语法高亮 & Ocean Paper 主题皮肤 | `contributes.languages` + `grammars/*.json`（RE2 有状态分词）、`contributes.themes`（需带 `entry`）+ `shell_style` |
| [06 · 挂载点菜谱（全 21 类 contributes）](templates/06-contributes-recipes.md) | 右侧面板、顶栏按钮、状态栏、左栏卡片、弹窗、菜单栏、角标、背景、块装饰等 | 21 类挂载点逐一提供最小完整可运行插件（`manifest.json` + `main.js` + 资源），支持 MCP 按键名切片读取 |

### L2 · 超详尽权威参考（逐字段写透）

| 参考文档 | 核心内容 |
| --- | --- |
| [参考 01 · 全量 `host.*` API 字典](reference/host-api-reference.md) | 由 Go AST 自动提取校验的全量 `host.*` 索引表 + 每个接口的权限、请求/响应 JSON、相对/绝对路径要求、错误码与运行时硬上限速查 |
| [参考 02 · 清单、UI 与扩展点 Schema](reference/manifest-and-ui-schema.md) | 完整 `manifest.json` Schema、**本地开发轨宽松模式 vs 公开商店严格模式对照表**、16 种 `UIItem` 控件卡片、全部 21 类 `contributes`、100 个主题 Token、统一菜单缩放边界与 `window.blockView` 完整方法表 |
| [参考 03 · 安装、调试与公开商店](reference/install-debug-and-store.md) | 前半段：本机 MCP、`apps-dev/` 自动接管、零 Git 粘贴安装与报错「一键复制给 AI」；后半段：公开商店 `blockmd-plugin` 采集、COS/边缘赛马、双语门禁与 `block-plugin-check` |

## AI 原始 Markdown 直链

- 精简路由与骨架总入口（兼容旧链接）：`https://docs.block.cooool.top/zh/plugin-dev-for-ai.md`
- 模块索引（llms.txt）：`https://docs.block.cooool.top/zh/llms.txt`
- L0 总控地图原文：`https://docs.block.cooool.top/zh/plugins/00-architecture-and-router.md`
