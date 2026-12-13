# Block 插件开发

在「设置 → 应用商店」选择「创建插件」获取 AI 提示词，或从「导入与开发」粘贴代码安装。

- 想找现有功能，查[插件目录及源码依赖](catalog.md)。
- 准备开发，先[选实现方式](00-architecture-and-router.md)，再看[生命周期、组合功能与失败恢复](reference/workflows.md)。
- 查字段用[清单和控件](reference/manifest-and-ui-schema.md)，查调用用[接口字典](reference/host-api-reference.md)。
- 安装与排错、公开发布分别见[安装指南](reference/install-debug-and-store.md)上下篇。MCP 可分开查 `install` 和 `publish`。
- 给 AI 的[起步指引](../plugin-dev-for-ai.md)与[按需索引](../llms.txt)。

## 可运行示例

[单文件工具](templates/01-single-file-tool.md) · [笔记和 AI](templates/02-note-editor-ai.md) · [文件树](templates/03-file-tree-and-open.md) · [文件查看器和舞台](templates/04-large-file-viewer.md) · [语言和主题](templates/05-language-and-theme.md) · [按扩展点查示例](templates/06-contributes-recipes.md)
