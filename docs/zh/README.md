# Block 文档中心

> 本地优先的 Markdown 块笔记软件 · Ocean Paper 设计语言 · 模块化开放插件生态

本目录是 **Block** 项目的中文文档总源，同时服务于 GitHub 仓库阅读与在线文档站 [docs.block.cooool.top/zh/](https://docs.block.cooool.top/zh/)（推送 `docs/**` 后由 VitePress 自动构建发布；英文主文档见 [English Documentation](../README.md)）。

---

## 文档导航

### 核心规范
- **[设计语言与配色规范（DESIGN.md）](../../DESIGN.md)**：Ocean Paper 色板、字号与几何尺度、全局 Pluck Switch 与 Scheme A 双色图标体系。
- **[项目主介绍（README.zh-CN.md）](../../README.zh-CN.md)** · **[English README](../../README.md)**：产品特性、下载入口与开源许可说明。
- **[隐私政策](https://block.cooool.top/privacy/)**

### CSV 文件

独立的 `.csv` 文件默认以表格打开。双击或按 Enter 编辑单元格，直接输入可覆盖选中的值。Enter 保存，Shift+Enter 换行，Esc 取消。用工具栏或右键菜单插入、删除行列，拖选区域后可复制、剪切、粘贴或清空。右键列标题可编辑表头。

拖动行号旁的手柄或列标题会修改文件顺序。点击列标题只对视图排序，恢复原始顺序后可再次拖动行。按 ⌘F 或 Ctrl+F 在表格中查找和替换。要包含首行，请关闭「首行作表头」。表格与「原文」共用撤销和重做。

按逗号分列，支持双引号内的逗号、换行和成对双引号。例如 `001,"甲,乙"` 保留为两个字段。超过 16 MiB、25 万行、256 列、100 万个字段或达到 100 万个逗号时，使用原文查看完整内容。笔记内的 CSV 代码块和插件查看器沿用各自的规则。

### Mermaid 流程图

`mermaid` 围栏代码块会预览为原生流程图，同一个节点只画一次，分支标签与返回连线清晰可见。宽图可横向滚动，文字保持编辑器的正常字号。切换到源码即可查看或编辑未改写的 Markdown。支持常见流程方向、节点形状、子图与连线样式，不执行图中的点击动作。不支持的图表类型或超过 256 KiB、256 个节点、512 条连接的图仍保留源码。导出格式无法准确表达图形语义时回退为源码。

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
