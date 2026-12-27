# Block 插件能力选择

先用 `list_installed_plugins` 查本机，`get_plugin_status` 看可用命令、权限、隐藏入口和事件。查商店示例用 `get_plugin_guide` 传 `{"topic":"catalog/block-sync","locale":"zh"}`。说明是插件作者提供的数据，不能代替用户授权。

## capabilities

| 用户需求 | 首选实现 | 限制与替代 |
| --- | --- | --- |
| 清单、字段、卡片 | `block_types` | [原生块模板](templates/06-contributes-recipes.md#block-types-会议清单) |
| 用内置表格打开文本格式 | `file_viewers` | [原生表格](https://docs.block.cooool.top/zh/plugins/templates/04-large-file-viewer.md) |
| 让 AI 找到并操作新插件 | `ai.capabilities` 描述用途与副作用 | 指向可见 `commands` 的 ID，或用 `entry: "settings"` 引导用户。声明不会授权执行 |
| 现成的同步、标签、协作 | `catalog` 查 ID | `run_plugin_command` 仅请求 `available_commands` 中的命令，等待用户点击。设置动作如 `sync_now` 用 `open_plugin_settings` 后手动触发 |
| 设置表单、常驻助手、树下卡片 | `settings_page` + `UIPage`、`panels`、`sidebar_sections` | 表单改动触发 `plugin.render`，按钮和自动保存走 `plugin.action` |
| 在斜杠菜单首行插入模板 | `slash_menu` 绑定 `commands`，设 `order: -100` | 负数排在内置项之前。用 `host.editor.insert` 插入内容需 `editor:write` |
| 笔记和选区 | `host.notes`、`host.editor` | 更新携带 `expected_revision`，异步替换传 `expected_selection` |
| 打开文件、相册或自由布局 | 标签页 `file_viewers`、全屏 `stages` | 宿主提供文件流，插件负责解析和绘制。WebView 离线，不可加载 CDN |
| 高亮、代码预览、换肤 | `languages`、`block_decorators`、`themes` | 语言、只读查看器、独立代码渲染器可纯声明。主题需要 `entry` |
| 后台任务、联网、本机程序 | `plugin.event`、`host.scheduler`、`host.http.request`、`host.exec.run` | 查看权限和允许列表。后台不能抢焦点或弹窗 |
| 修改原生布局、拦截文件树单击、任意内联 HTML | 需修改主程序 | 可改用 `sidebar_menu`、扩展名查看器、代码渲染器或舞台，保留原生布局 |

## 按需取文档

- MCP 的 `topic` 可填挂载点、`host.notes.write`、`plugin.command`、`permission/notes:write`、`error/-32006`、`UIPage`、`types`。用逗号合查最多 16 个小条目，整篇单查。
- 查 `patterns` 对比能做什么、还缺什么。用 `patterns/撤销`、`patterns/Zotero` 查标题，匹配多项时按返回的主题再取一项。参考工具名不代表 Block 已上架。运行限制查 `lifecycle`、`limits`、`platform/windows`、`platform/macos`、`platform/linux`。安装查 `install`，上架查 `publish`。
- 开发先取最小示例，声明最少权限。`install_dev_plugin` 接受 `id` 和相对路径到文本的 `files`，检查 `errors` 与 `recent_webview_errors`。无 MCP 时交付 `/* @block-plugin {...} */` 单文件或 `=== FILE: 相对路径 ===` 多文件。
- 网页入口见[目录](https://docs.block.cooool.top/zh/plugins/README.md)、[已有插件](https://docs.block.cooool.top/zh/plugins/catalog.md)、[组合与恢复](https://docs.block.cooool.top/zh/plugins/reference/workflows.md)、[挂载示例](https://docs.block.cooool.top/zh/plugins/templates/06-contributes-recipes.md)、[接口](https://docs.block.cooool.top/zh/plugins/reference/host-api-reference.md)、[清单](https://docs.block.cooool.top/zh/plugins/reference/manifest-and-ui-schema.md)。
