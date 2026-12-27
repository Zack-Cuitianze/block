# Block 文档中心

> 本地优先的 Markdown 块笔记软件 · Ocean Paper 设计语言 · 模块化开放插件生态

本目录是 **Block** 项目的中文文档总源，同时服务于 GitHub 仓库阅读与在线文档站 [docs.block.cooool.top/zh/](https://docs.block.cooool.top/zh/)（推送 `docs/**` 后由 VitePress 自动构建发布；英文主文档见 [English Documentation](../README.md)）。

---

## 文档导航

### 核心规范
- **[设计语言与配色规范（DESIGN.md）](../../DESIGN.md)**：Ocean Paper 色板、字号与几何尺度、全局 Pluck Switch 与 Scheme A 双色图标体系。
- **[项目主介绍（README.zh-CN.md）](../../README.zh-CN.md)** · **[English README](../../README.md)**：产品特性、下载入口与开源许可说明。
- **[隐私政策](https://block.cooool.top/privacy/)**

### 粘贴和编辑 Markdown

带标题、合并单元格或嵌套表格的 HTML 表格按源码保留。嵌套列表后的文字、手工指定的跳号和代码示例的内外围栏也会保留。普通表格仍可直接编辑。

多处使用 `[资料][来源]` 时，可在源码里修改 `[来源]: https://example.org`，所有引用一起更新。标题可以写在网址后面，也可以单独写在下一行。重复定义采用第一条，后面的定义留在原文。粘贴到已有笔记时，重名的引用标签会自动加编号，避免改变原有链接。复制局部选区时，引用可能转成能独立使用的行内链接。

### CSV 和 TSV 文件

独立的 `.csv` 和 `.tsv` 文件默认以表格打开。双击或按 Enter 编辑单元格，直接输入可覆盖选中的值。Enter 保存，Shift+Enter 换行，Esc 取消。用工具栏或右键菜单插入、删除行列，拖选区域后可复制、剪切、粘贴或清空。右键列标题可编辑表头。

拖动行号旁的手柄或列标题会修改文件顺序。点击列标题只对视图排序，恢复原始顺序后可再次拖动行。按 ⌘F 或 Ctrl+F 在表格中查找和替换。要包含首行，请关闭「首行作表头」。表格与「原文」共用撤销和重做。

CSV 按逗号分列，TSV 按制表符分列。双引号内可包含分隔符、换行和成对双引号。例如 `001,"甲,乙"` 保留为两个字段。超过 16 MiB、25 万行、256 列、100 万个字段或达到 100 万个分隔符时，使用原文查看完整内容。笔记内的 CSV 代码块和插件查看器沿用各自的规则。

### Excel 多工作表

打开 `.xlsx` 后，点表名切换工作表。标签放不下时，用下拉菜单选表。点「＋」输入表名，按 Enter 创建。双击单元格编辑，Enter 保存，Esc 取消。每张表分别保留选区和撤销记录。外部程序改过文件时，Block 会保留当前修改并停止覆盖。

隐藏的表和行列内容不会显示。受保护的表和公式只读，合并区域只能改左上角。金额和日期尽量沿用原格式。百分比格输入 `9` 或 `9%` 都表示 9%。修改数据后，Block 清除旧计算结果，公式由 Excel 打开时重算。新增公式、调整表结构或处理旧版 `.xls` 请用 Excel。

工作簿限 16 MiB，解压后限 96 MiB。单表沿用上面列出的表格容量限制。已启用的同格式文件查看插件优先。CSV 和 TSV 仍是单表文件。

### 结构与差异

`.json`、`.jsonl`、`.ndjson` 和 `.xml` 默认打开「结构」。点箭头展开，选中节点可复制完整片段或在原文中定位。逐行 JSON 按实际行号显示，空行跳过。JSON 对象保留键的顺序和重复键，XML 显示属性、注释和文本。超过 16 MiB、25 万个节点或 512 层嵌套时请使用「原文」。JSONC 和 JSON5 仍按源码打开。

`.diff` 和 `.patch` 的「差异」视图按统一差异格式显示旧行号、新行号和增删标记。双击一行或选中后按 Enter 可跳到对应原文。超过 5 MiB、20 万行、单行超过 200 KiB 或不支持的补丁可直接查看原文。打开文件不会应用补丁。

结构、差异和图表都可从标题栏切到「原文」编辑。⌘F 或 Ctrl+F 会搜索完整原文，包括折叠部分。格式错误或预览超限时可点「查看原文」。

### Mermaid 流程图

独立的 `.mmd`、`.mermaid` 文件和笔记中的 `mermaid` 围栏代码块会预览为原生流程图，同一个节点只画一次，分支标签与返回连线清晰可见。宽图可横向滚动，文字保持编辑器的正常字号。切换到源码即可查看或编辑未改写的 Markdown。支持常见流程方向、节点形状、子图与连线样式，不执行图中的点击动作。不支持的图表类型或超过 256 KiB、256 个节点、512 条连接的图仍保留源码。导出格式无法准确表达图形语义时回退为源码。

### 图标与网页

ICO 预览和复制会选取尺寸最大的可用图像，支持常见的 PNG、DIB 图像。XHTML 文件编辑前后都以 XHTML 预览。HTML、XHTML 和 SVG 预览会识别带字节序标记的 UTF-16 文件。

### 内置 AI 与本机 Agent

「设置 → AI Agent → 内置 AI」中的系统提示词和 MCP 服务器仅用于内置对话。粘贴 Streamable HTTP 地址（如 `https://example.com/mcp`），如需认证可展开请求头填写 `Authorization` 或 `X-API-Key`。请求头保存在系统钥匙串中，地址保存在本机设置里。请勿把密钥放进地址。启用后全部工具可直接调用，参数会发给对应服务器，结果会发给模型供应商。

模型通过 `searchMCPTools` 分页发现工具，按 `nextOffset` 续查，再用 `callMCPTool` 传入本轮的 `server` 编号、`name` 和 `arguments`。批注与插件的默认模型从 API 供应商选择。本机 Agent 独立配置 MCP 和提示词，聊天栏分别记住各自的模型。

行内 AI 会发送指令、选区或当前块（空白时为草稿），以及紧邻目标之前最多 1,000 个字符。响应流中断或数据无法解析时，本轮不会执行待完成的工具调用。

- 内置 AI 整篇更新已有笔记时，先用 `readPage` 取得 `revision`，再作为 `executeBatchPlan` 中该项 `edit` 的 `expectedRevision` 传回。若编辑器有未保存的修改，Block 会先尝试保存。版本不一致或保存失败时停止写入，重新读取并核对差异。
- 插件模式的 `readLocalFile` 每次最多返回 48 KiB。若 `hasMore` 为真，下一次传入 `startByte=nextByte` 和首段的 `expectedRevision=revision`，按原样拼接 `content`。字节位置从 1 开始，不与行号混用。`partialLine` 表示当前行还没读完。外部 Agent 的 `read_note` 仍使用 `next_offset` 和 `expected_revision`。

### 插件开发

[开发首页](plugins/README.md) · [插件目录](plugins/catalog.md) · [能力选择](plugins/00-architecture-and-router.md) · [组合与恢复](plugins/reference/workflows.md)

### AI 路由规范与索引（自动同步）
- **[plugin-dev-for-ai.md](plugin-dev-for-ai.md)** · **[English AI Router Spec](../plugin-dev-for-ai.md)** · **[zh/llms.txt](llms.txt)**：由 `bun run docs:sync` 自动生成。请勿只改生成文件，修改源模块后运行 `bun run docs:sync` 即可保持双语严格同步。
