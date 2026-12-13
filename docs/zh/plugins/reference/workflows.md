# 插件生命周期、组合功能与失败恢复

二级标题首个词可作为 `get_plugin_guide` 的 `topic`。每个方案标明需要插件自己完成的部分。

## lifecycle 运行与恢复

1. 安装后先看 `installed`、`enabled`、`needs_update`。声明式资源可以没有运行时。带入口的插件可预热或按命令、页面和事件启动，每次新建沙盒都要重新处理 `plugin.initialize`，返回 `{ready:true}`。检查 `host_version`、`ui_capabilities`，缺能力就隐藏对应操作。
2. `plugin.render` 读状态、返回页面。按钮用 `plugin.action`，自动保存也用它并携带 `trigger:"autosave"`。弹窗按 `dialog_token` 区分实例。用户操作才能打开页面或修改选区。渲染和后台事件不要弹窗。
3. 同一插件的笔记本 RPC 会排队，不同插件可能同时写同一文件。保存事件可能合并、重投，自己的写入不回送自己，其他插件仍可触发新一轮。工作区事件仅送达在运行的沙盒。切本会清临时 UI、关闭旧弹窗、更新作用域。用事件的 `notebook_root` 访问目标，跨本状态按 `host.notebooks.list` 的稳定 ID 分组。
4. 关页面不等于立即退出。普通空闲运行时默认约 50 秒后可回收，工作区订阅和内存占用影响回收。超时、重载和退出都可能丢掉 JS 全局变量。`plugin.shutdown` 仅尽力通知。重要变化立即写 `host.storage.set`。升级先读取版本，逐版迁移到新键，成功后写版本号，保留可恢复旧值。
5. 禁用和卸载清除调度任务，常规卸载保留私有数据。启用后按配置用同一任务 ID 恢复。Block 退出期间任务不运行，恢复时比较最后成功时间并补做一次。需要退出后也准点执行的任务须另有系统服务。

## patterns/auto-save 增量备份与同步

- 声明 `events:note_saved`、`notes:read`。收到 `note.saved` 后读事件指定的笔记，按笔记本 ID、相对路径和 `revision` 去重。同路径保留最新待处理版本，成功后才记完成。用 `events:system` 和 `host.scheduler.register` 补偿失败，例如 `{id:"backup",interval_sec:900,require_network:true,run_on_wake:true,run_on_network_restore:true}`。
- `host.fs.list`、`host.fs.stat` 只接收宿主可访问的文件系统路径，不能传 WebDAV URL。远端用 `host.http.request`，Git 用本机 Git 和 `exec_allowlist`。保存事件不能发现纯远端变化。`host.scheduler.register` 最短间隔 60 秒，Block 退出后停止，恢复后补扫。
- 双向同步保留共同基线。两边都变更时保存冲突副本。远端超时、分页未完成、离线都不能推断删除。只处理已确认的删除，区分 `note.deleted` 的 `path` 和 `folder`，批量删除先暂停并在设置页确认。
- 保存失败返回 RPC 错误供重试。`skipped` 保留旧错误，`pending_confirm` 由插件接手确认。失败后重新读取再计算，禁止重放非幂等写入。完整返回规则查 `plugin.event`。

## patterns/ai-rewrite 润色选区

短润色可从编辑器菜单触发 `plugin.command`（模板 02，总计 30 秒）。模型较慢时用面板按钮的 `plugin.action`（总计 120 秒）。`host.ai.complete` 的 120 秒上限不会延长外层回调，须给写入留时间。外层超时后不能假定会收到 `-32005` 或继续执行。

声明 `editor:read`、`editor:write`、`ai:complete`。用 `host.ai.status` 检查就绪，未配置时保留普通操作。读 `host.editor.selection`，核对命令目标，保存 `note`、`text` 和 `selection_token`。调用 `host.ai.complete`，拒绝空结果。旧宿主无令牌时只预览。返回后只尝试一次：

```js
callHost("host.editor.insert", {note: sel.note, text: result.text, mode: "replace", expected_selection: sel.selection_token});
```

JS 沙盒预加载 `/runtime/block-sdk.js`，可显式导入 `serve`、`callHost` 和 `HostRPCError`，也可用同名全局变量。`callHost` 同步返回结果，宿主 RPC 报错时抛出 `HostRPCError`，用 `err.code` 分支处理。

`sel.note` 是读取时的活动笔记相对路径。命令若提供 `context.note` 或 `context.selection`，先和 `sel.note`、`sel.text` 比较，不一致就停止。已有未保存编辑本身不会阻止 `host.editor.insert`，它操作当前编辑器并尝试一起保存。省略令牌可能改到新选区。选区或版本变化报 `-32006` 时禁止自动重试，插件可自行暂存结果供预览，宿主不会自动保留生成稿。

选区改变时停止，重新选择再生成。整篇更新用 `host.notes.read` 的 `revision` 作 `expected_revision`；仅新建传空串。连续写前重读。见[完整示例](../templates/02-note-editor-ai.md)。

## patterns/files 相册、阅读器和搜索

- 浏览目录可在用户点击时用 `host.system.open_dialog` 选目录，`host.fs.list` 枚举已授权路径。全屏相册在 `stages` 内通过 `host.fs.create_asset_url` 按需加载，标签页文件查看器用 `window.blockView.getFileUrl()`。仅渲染可见项目，限制并发，切页释放对象 URL 和缓存。二进制处理按 `host.fs.read` 的 `offset` 分块。
- 声明 `.pdf` 不会提供 PDF 解析器。自动匹配时插件最高 85，低于内置 PDF 的 100。仅用户选为首选的匹配插件提升到 1000。仅查看优先 `host.workspace.open_file` 走原生预览。自定义阅读器随包带离线渲染库，遵守文件流与 CSP 限制，不依赖 CDN。系统打开用 `host.system.open_file`。
- 搜索先 `host.notes.list`，分批读正文。按笔记本、路径和版本缓存，保存/删除时增量更新，启动时补扫。输入防抖，丢弃过时结果，别逐键全盘扫描。文件树原生排序和单击由主程序管理，没有排序 API。可在 `contributes.sidebar_sections` 里给自己的列表排序。

## patterns/network 登录与外部请求

声明 `network` 和必需的 `network_domains`。离线舞台通过 `window.blockView.invoke` 请求插件，入口用 `host.http.request` 联网。支持设备授权的服务可由用户点击后 `host.system.open_url` 打开系统浏览器，按服务要求轮询并设过期时间。没有通用 OAuth 回调入口。服务若只支持重定向，需另有服务认可的回调接收端或扩展宿主。设备授权无需该回调。凭据用 `system:secrets` 与 `host.secrets.set`，不进网页、日志或普通配置。拒权时保留离线功能。读取失败退避重试，写入先核对服务端结果。

## platform/windows Windows

Windows 托盘用 `menubar_items` 声明菜单，`host.menubar.set` 更新。图标不接收拖放。可用 `input: "clipboard"` 配 `system:clipboard_read`，或在用户点击后用 `host.system.open_dialog` 选图（`system:dialogs`，要求窗口聚焦）。用系统通知、凭据管理器和任务栏角标。默认实心外壳。快捷键尊重用户改键，输入框和输入法优先，保留命令面板入口。

## platform/linux Linux

托盘支持菜单，无图标拖放。通知点击依赖桌面 `actions`，Secret Service 需可用且已解锁，角标依赖桌面支持。默认实心外壳。保留设置按钮和应用内提示。

## platform/macos macOS

`menubar_drop` 可用时接受菜单栏图标拖放。系统集成包括通知中心、钥匙串和 Dock。材质受系统设置影响。用 `host.system.capabilities` 探测能力，保留菜单操作。

## recovery 错误处理

| 错误码 | 下一步 |
| --- | --- |
| `-32001` | 核对权限与路径授权，拒权时降级 |
| `-32002` | 检查存储配额、剪贴板和系统服务，避免写入循环 |
| `-32003` | 刷新笔记本列表，再选目标 |
| `-32004` | 核对文件、活动标签、授权路径和体积，目标已变则停止 |
| `-32005` | 后端不可用，改用预览或手动操作 |
| `-32006` | 版本冲突重读并重算，选区改变停止替换，编辑未保存时等待保存，限流或忙时延后 |
| `-32007` | 取消即结束。后台交互改为前台用户点击 |
| `-32008` | 刷新根目录身份并重新确认目标 |
| `-32601` | 查方法拼写和宿主能力，旧版降级 |
| `-32602` | 查方法字段类型和必填参数，修正后再调 |
| `-32603` | 检查运行时是否重载或切本，丢弃旧任务 |
