# Block 文档中心

> 本地优先的 Markdown 块笔记软件 · Ocean Paper 设计语言 · 模块化开放插件生态

本目录是 **Block** 项目的中文文档总源，同时服务于 GitHub 仓库阅读与在线文档站 [docs.block.cooool.top/zh/](https://docs.block.cooool.top/zh/)（推送 `docs/**` 后由 VitePress 自动构建发布；英文主文档见 [English Documentation](../README.md)）。

---

## 文档导航

### 核心规范
- **[设计语言与配色规范（DESIGN.md）](../../DESIGN.md)**：Ocean Paper 色板、字号与几何尺度、全局 Pluck Switch 与 Scheme A 双色图标体系。
- **[项目主介绍（README.zh-CN.md）](../../README.zh-CN.md)** · **[English README](../../README.md)**：产品特性、下载入口与开源许可说明。
- **[隐私政策](https://block.cooool.top/privacy/)**

### 内置 AI 与本机 Agent

「设置 → AI Agent → 内置 AI」中的系统提示词和 MCP 服务器仅用于内置对话。粘贴 Streamable HTTP 地址（如 `https://example.com/mcp`），如需认证可展开请求头填写 `Authorization` 或 `X-API-Key`。请求头保存在系统钥匙串中，地址保存在本机设置里。请勿把密钥放进地址。启用后全部工具可直接调用，参数会发给对应服务器，结果会发给模型供应商。

模型通过 `searchMCPTools` 分页发现工具，按 `nextOffset` 续查，再用 `callMCPTool` 传入本轮的 `server` 编号、`name` 和 `arguments`。批注与插件的默认模型从 API 供应商选择。本机 Agent 独立配置 MCP 和提示词，聊天栏分别记住各自的模型。

### 插件开发

[开发首页](plugins/README.md) · [插件目录](plugins/catalog.md) · [能力选择](plugins/00-architecture-and-router.md) · [组合与恢复](plugins/reference/workflows.md)

### AI 路由规范与索引（自动同步）
- **[plugin-dev-for-ai.md](plugin-dev-for-ai.md)** · **[English AI Router Spec](../plugin-dev-for-ai.md)** · **[zh/llms.txt](llms.txt)**：由 `bun run docs:sync` 自动生成。请勿只改生成文件，修改源模块后运行 `bun run docs:sync` 即可保持双语严格同步。
