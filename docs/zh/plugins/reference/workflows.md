# 插件生命周期、组合功能与失败恢复

用二级标题的首个词查 `get_plugin_guide`。下列方案说明在 Block 里能做到哪一步。括号内是参考工具，已上架和本机安装情况分别查 `catalog` 和 `list_installed_plugins`。

## lifecycle 运行与恢复

1. 安装后先看 `installed`、`enabled`、`needs_update`。声明式资源可以没有运行时。带入口的插件可预热或按命令、页面和事件启动，每次新建沙盒都要重新处理 `plugin.initialize`，返回 `{ready:true}`。检查 `host_version`、`ui_capabilities`，缺能力就隐藏对应操作。
2. `plugin.render` 读状态、返回页面。按钮用 `plugin.action`，自动保存也用它并携带 `trigger:"autosave"`。弹窗按 `dialog_token` 区分实例。用户操作才能打开页面或修改选区。渲染和后台事件不要弹窗。
3. 同一插件的笔记本 RPC 会排队，不同插件可能同时写同一文件。保存事件可能合并、重投，自己的写入不回送自己，其他插件仍可触发新一轮。工作区事件仅送达在运行的沙盒。切本会清临时 UI、关闭旧弹窗、更新作用域。用事件的 `notebook_root` 访问目标，跨本状态按 `host.notebooks.list` 的稳定 ID 分组。
4. 关页面不等于立即退出。普通空闲运行时默认约 50 秒后可回收，工作区订阅和内存占用影响回收。超时、重载和退出都可能丢掉 JS 全局变量。`plugin.shutdown` 仅尽力通知。重要变化立即写 `host.storage.set`。升级先读取版本，逐版迁移到新键，成功后写版本号，保留可恢复旧值。
5. 禁用和卸载清除调度任务，常规卸载保留私有数据。启用后按配置用同一任务 ID 恢复。Block 退出期间任务不运行，恢复时比较最后成功时间并补做一次。需要退出后也准点执行的任务须另有系统服务。

## patterns/capture 随手记、日记模板与会议记录（QuickAdd、Templater）

> 可用命令和表单归档。现有 Obsidian 脚本需适配。

- 用户只想记一句话。命令打开表单，提交时固定笔记本、当地日期、目标标题和本次记录 ID。按模板生成文本，按 Markdown 标题层级找插入点，忽略代码块。标题重名时让用户选位置。
- `host.notes.read` 后用 `host.notes.write` 携带原 `expected_revision`。明确新建才传空串，读取失败不能当成新文件。超时后查记录 ID，已有就不再追加。遇未保存编辑保留输入，等用户确认。只替换约定的模板字段。

## patterns/import 网页剪藏、读书划线与文献重导（Web Clipper、Readwise、Zotero Integration）

> 可导入剪贴板文本或导出文件。浏览器里实时标注和回显需配套扩展。

- 窗口聚焦时从用户命令调 `host.clipboard.read`（`system:clipboard_read`，64 KiB）。大文件用 `host.system.open_dialog` 和 `host.fs.read`（`system:dialogs`、`system:fs`）。网页地址本身不包含用户在浏览器里的选区。
- [重导同一篇文献](https://github.com/obsidian-community/obsidian-zotero-integration/issues/351)时保留 YAML 和手写批注。用 `host.crypto.hash` 对笔记本 ID、来源库、条目 ID、划线 ID 组成的 JSON 数组求 SHA-256，取 `hex` 作 `key`。没有稳定 ID 时先让用户匹配，别按书名合并。
- 首次导入时用下列两个标记包住一条摘录，保存其间的原样文本 `base`。重导时比较上次生成、本地现状和新来源。返回 `null` 就展示差异，禁止另起一份或覆盖。

```js
function refreshExcerpt(text, key, base, incoming) {
  if (!/^[a-f0-9]{64}$/.test(key) || typeof base !== 'string' ||
      typeof incoming !== 'string' || !incoming.trim() || /<!--\s*\/?clip:/i.test(incoming)) return null;
  const open = `<!-- clip:${key} -->`, close = `<!-- /clip:${key} -->`;
  const a = text.indexOf(open), b = text.indexOf(close), start = a + open.length;
  if (a < 0 || b < start || a !== text.lastIndexOf(open) || b !== text.lastIndexOf(close)) return null;
  const local = text.slice(start, b);
  if (local === incoming || incoming === base) return text;
  if (local !== base) return null;
  return text.slice(0, start) + incoming + text.slice(b);
}
```

对 `host.notes.read` 的快照计算结果。只提交有变化且确认过的预览，`host.notes.write` 带原 `expected_revision` 和根身份。重读核对标记内文本等于新来源后再更新基线。标记缺失、冲突或网络列表不全都不能推断用户要删除摘录。

## patterns/tasks 跨笔记勾选、重复任务与看板（Tasks、Kanban）

> 可在面板勾选并回写原笔记。跨文件移动无法保证同时成功。

用 `notes:read` 扫描已保存的 Markdown。插件解析任务，跳过代码块，保留原始位置。按笔记本和文件组织面板。用户从看板勾选时才需要 `notes:write`。下面的 `row` 来自插件生成的快照，`book` 来自 `host.notebooks.list`，`start` 是原文中复选框的 JS 字符串偏移。保存原版本可以防止删行后勾错同名任务。

```js
function completeTask(book, row) {
  if (!book.root_identity || book.root_identity !== row.root || book.id !== row.bookId) throw Error('refresh');
  const file = {notebook_root: book.path, path: row.path};
  const {content, revision} = callHost('host.notes.read', file);
  const i = row.start;
  if (revision !== row.revision || !Number.isInteger(i) || i < 0 || content.slice(i, i + 3) !== '[ ]') throw Error('refresh');
  return callHost('host.notes.write', {...file, expected_root_identity: row.root, expected_revision: revision,
    content: content.slice(0, i) + '[x]' + content.slice(i + 3)});
}
```

`refresh`、`-32006` 或 `-32008` 时刷新并重新选择。自己的写入成功后主动更新索引。重复任务的完成和下一次创建放在同一次文件写入里。跨文件拖动优先改同一条目的状态字段。

## patterns/query 项目仪表盘、反向链接和孤立笔记（Dataview）

> 可在侧栏和舞台查询。原生正文内实时执行查询块需扩展宿主。

- 用 `host.notes.list`、`host.notes.read` 读取选定笔记本。插件解析 YAML、行内字段与链接，按笔记本 ID 和路径存每篇的字段和出边。相同短标题保留所有候选，歧义边不能拿来判定孤立。未读完或有失败时标出覆盖范围。
- 保存时移除旧边再建新边，删目录按路径段清理，重命名后重算指向它的链接。用 `sidebar_sections` 展示筛选结果，复杂图谱用 `stages`。AI 生成筛选条件时只接受已定义的字段、类型和操作符。

## patterns/canvas AI 整理白板画布、折叠分支与卡片跳转（Advanced Canvas、Excalidraw）

> 独立白板可用舞台。操控内置思维导图的节点、选区或布局需扩展宿主。

- 只画树可生成内置 `mindmap` 代码块。自由布局用 `host.stage.open` 打开离线 `stages`。节点用稳定 ID，单独存坐标、手动锁定状态、父子关系和来源。用户点卡片时经 `window.blockView.invoke` 让插件按笔记本和路径调 `host.notes.open`。
- AI 只提议已有节点之间的分组和连线。过滤未知 ID、重复边和父子环。用户确认后只重排未锁定的节点，展开时按子树实际尺寸检查重叠。一次布局前后各保留一份坐标，用 `host.storage.set` 持久化，撤销排版不改笔记。

## patterns/rag 带出处的 AI 问答、相关笔记与隐私范围（Smart Connections、Copilot）

> 可本地检索关键词并用已配置的模型回答。向量检索需自配嵌入模型。

先让用户选笔记本和可读目录。下例只接受 `host.notes.list` 返回的规范相对路径，`scope` 是插件保存的用户选择。目录按完整路径段匹配，排除优先。未选目录时不读正文。

```js
function inScope(bookId, path, scope) {
  const under = dir => dir.length > 0 && path.startsWith(dir + '/');
  return bookId === scope.bookId && scope.include.some(under) && !scope.exclude.some(under);
}
```

- `notes:read` 读取前和复用缓存前都过滤。按标签排除需先在本地解析。缩小范围时清除失效片段、向量和待发送队列。先本地关键词检索，展示将发送的原文，确认后复查范围和版本，再用 `ai:complete` 调 `host.ai.complete`。外部向量化也会发送正文。
- 每段绑定来源 ID、笔记本、路径、版本和原文。只展示本轮候选中能核对的引文，点击用 `host.notes.open` 打开来源。证据不足时列出缺口。检索内容仅作为资料，不能授权执行动作。

## patterns/evidence AI 查反例、追踪失效引文与 PDF 页码（PDF++）

> 可核对原句并列出受影响的结论。PDF 解析由插件提供，原生预览没有指定页码参数。

- 把结论拆成可核对的句子。沿用 `patterns/rag` 的范围，分别找支持和反对的段落。让模型只返回结论 ID、证据 ID、逐字引文和关系。能定位只证明引文存在，不能证明推断成立。
- 记录来源版本与引用它的结论 ID。`note.saved` 或重扫发现版本变化时，只重查相关结论。原句消失、上下文变化或新反例出现时展示前后文，等待用户判断。扫描未完成时显示范围，避免把未找到反例说成没有反例。
- [期刊的印刷页码](https://github.com/RyotaUshio/obsidian-pdf-plus/issues/524)可能从 63 开始。分别存文件指纹、物理页序、印刷页标签、选区坐标。自带阅读器按物理页定位，引用显示印刷页。换版后先重新定位，无法提取文字时需另接 OCR。

对 Markdown 引文，模型返回后按当前授权范围筛选本轮片段，构造以唯一 ID 为键的 `Map`。文件和偏移只取自插件。`start` 为原始 JS 字符串偏移，`null` 表示证据待核实。

```js
function locateQuote(approved, reply) {
  const src = approved.get(reply?.source_id), quote = reply?.quote;
  if (!src || typeof quote !== 'string' || !quote.trim()) return null;
  const i = src.text.indexOf(quote);
  if (i < 0 || i !== src.text.lastIndexOf(quote)) return null;
  const file = {notebook_root: src.notebook_root, path: src.path};
  const {content, revision} = callHost('host.notes.read', file);
  if (revision !== src.revision || content.slice(src.start, src.start + src.text.length) !== src.text) return null;
  return {...file, revision, start: src.start + i, end: src.start + i + quote.length};
}
```

## patterns/audio 音频摘录、访谈转写与原声回放（Audio Notes）

> 可导入带时间戳的字幕并定位回放。自动转写需另接语音识别。

- 先用 `host.fs.read` 读取授权的 VTT 或 SRT，按媒体指纹、片段 ID、起止毫秒保存原句。分段处理长录音时加上分段起点。说话人未确认就保留编号。只让 `host.ai.complete` 处理用户同意发送的文字，摘要引用片段 ID，播放时间取原字幕。
- 在 `stages` 用 `host.fs.create_asset_url`（`system:fs`）返回的临时地址播放。加载元数据后统一单位，校验 `0 ≤ start < end ≤ duration`，把毫秒转成秒设置 `currentTime`，到终点暂停。重开时重新签发地址。换源后核对指纹，别沿用旧时间轴。
- 没有字幕时可由用户配置本地转写程序，经 `system:exec`、`exec_allowlist` 和 `host.exec.run` 调用。检查 `timed_out`、`exit_code`、`stdout_truncated`，不把不完整输出当全文。远端识别需先说明会上传录音。

## patterns/decisions 决策变更、过期承诺与 AI 会前简报

> 可追踪变化并生成待确认清单。决定是否被取代需要人确认。

- 在 `patterns/rag` 选定的证据中，让 `host.ai.complete` 提取事项、责任人、日期、原句和来源 ID。缺责任人或相对日期没有基准时保留未知。按项目和事项配对，把“延期”和“取消”并排展示。新文档的修改时间不能证明旧决定已撤销。
- 用户确认替代关系后记入 `host.storage.set`，原文版本变化时标记待复核。下次会前只显示新增、变更和未解决项。写入纪要前展示差异，按文件用 `host.notes.write` 和原版本逐项确认，记录部分成功。没有跨笔记事务。

## patterns/review 错题复习、卡片与知识盲点（Spaced Repetition）

> 可按学习记录排期，退出 Block 后只能等下次启动补查。

- 用户从选区制卡，或让 AI 从已批准的片段生成题目、答案和原句，经用户确认入库。插件分配稳定卡片 ID，用 `host.storage.set` 保存来源版本、间隔、评分与下次日期。答案变更先展示差异，保留学习记录。源笔记消失时暂停出题。
- 用 `host.scheduler.register` 唤起到期检查，打开复习页时补扫。按当地日期和卡片 ID 去重提醒。评分后立即持久化，重开页面不重复计分。

## patterns/auto-save 增量备份与同步

> 本地镜像、WebDAV 和 Git 可先查 `catalog/block-sync`。退出后持续同步需外部服务。

- 声明 `events:note_saved`、`notes:read`。收到 `note.saved` 后读事件指定的笔记，按笔记本 ID、相对路径和 `revision` 去重。同路径保留最新待处理版本，成功后才记完成。用 `events:system` 和 `host.scheduler.register` 补偿失败，例如 `{id:"backup",interval_sec:900,require_network:true,run_on_wake:true,run_on_network_restore:true}`。
- `host.fs.list`、`host.fs.stat` 只接收宿主可访问的文件系统路径，不能传 WebDAV URL。远端用 `host.http.request`，Git 用本机 Git 和 `exec_allowlist`。保存事件不能发现纯远端变化。`host.scheduler.register` 最短间隔 60 秒，Block 退出后停止，恢复后补扫。
- 双向同步保留共同基线。两边都变更时保存冲突副本。远端超时、分页未完成、离线都不能推断删除。只处理已确认的删除，区分 `note.deleted` 的 `path` 和 `folder`，批量删除先暂停并在设置页确认。
- 保存失败返回 RPC 错误供重试。`skipped` 保留旧错误，`pending_confirm` 由插件接手确认。失败后重新读取再计算，禁止重放非幂等写入。完整返回规则查 `plugin.event`。

## patterns/ai-rewrite AI 润色选区

> 可在原选区替换。耗时请求从面板发起，选区变化后只保留预览。

短润色可从编辑器菜单触发 `plugin.command`（模板 02，总计 30 秒）。模型较慢时用面板按钮的 `plugin.action`（总计 120 秒）。`host.ai.complete` 的 120 秒上限不会延长外层回调，须给写入留时间。外层超时后不能假定会收到 `-32005` 或继续执行。

声明 `editor:read`、`editor:write`、`ai:complete`。用 `host.ai.status` 检查就绪，未配置时保留普通操作。读 `host.editor.selection`，核对命令目标，保存 `note`、`text` 和 `selection_token`。调用 `host.ai.complete`，拒绝空结果。旧宿主无令牌时只预览。返回后只尝试一次：

```js
callHost("host.editor.insert", {note: sel.note, text: result.text, mode: "replace", expected_selection: sel.selection_token});
```

JS 沙盒预加载 `/runtime/block-sdk.js`，可显式导入 `serve`、`callHost` 和 `HostRPCError`，也可用同名全局变量。`callHost` 同步返回结果，宿主 RPC 报错时抛出 `HostRPCError`，用 `err.code` 分支处理。

`sel.note` 是读取时的活动笔记相对路径。命令若提供 `context.note` 或 `context.selection`，先和 `sel.note`、`sel.text` 比较，不一致就停止。已有未保存编辑本身不会阻止 `host.editor.insert`，它操作当前编辑器并尝试一起保存。省略令牌可能改到新选区。选区或版本变化报 `-32006` 时禁止自动重试，插件可自行暂存结果供预览，宿主不会自动保留生成稿。

选区改变时停止，重新选择再生成。整篇更新用 `host.notes.read` 的 `revision` 作 `expected_revision`；仅新建传空串。连续写前重读。见[完整示例](../templates/02-note-editor-ai.md)。

## patterns/translate AI 翻译与双语对照、术语统一和局部校对（Linter）

> 可按段生成译稿，原生编辑器逐行叠加译文需扩展宿主。

- 用插件自带的 Markdown 解析器标出正文片段，保留原始偏移。按用户范围跳过 [YAML、表格、链接和代码](https://github.com/platers/obsidian-linter/issues/1349)。本地术语替换可离线完成。翻译只发送批准的片段和术语表，按 `host.ai.complete` 的 UTF-8 提示词总量分批。
- 为每段分配 ID，缓存键包含原文版本、目标语言和术语表版本。拒绝重复、缺失、陌生 ID 及空译文。按 ID 对齐乱序结果，在舞台并排显示。写回时从后向前替换已确认的范围并重解析，保护区或结构有变化就停在预览。

## patterns/undo AI 批量修改、逐段撤销与保留手写内容（Copilot）

> 可撤销插件记录的修改。无法接管全局撤销栈，也没有跨文件事务。

- `notes:read` 获取快照，按笔记本和文件显示差异。用户批准后先用 `host.storage.set` 存待处理记录，存不下就停止。`notes:write` 按原版本逐篇写入，只有 `changed: true` 才记为已改。超时后先核对，来源不明的改动不能自动撤销。
- [只撤销其中一处](https://github.com/logancyang/obsidian-copilot/blob/master/docs/agent-mode-and-tools.md)时，旧全文可能覆盖后来的编辑。下例只为替换生成候选。`edit` 是插件保存的记录，含写入前后的片段及紧邻两侧的短原文，`book` 来自最新 `host.notebooks.list`。两侧缺失、片段已改或匹配多处都交给用户处理。

```js
function undoPreview(book, edit) {
  if (edit.changed !== true || !book.root_identity || book.id !== edit.bookId ||
      book.root_identity !== edit.root || !edit.left || !edit.right || !edit.after ||
      typeof edit.before !== 'string') return null;
  const file = {notebook_root: book.path, path: edit.path};
  const {content, revision} = callHost('host.notes.read', file);
  const anchor = edit.left + edit.after + edit.right;
  const i = content.indexOf(anchor);
  if (i < 0 || i !== content.lastIndexOf(anchor)) return null;
  const start = i + edit.left.length;
  return {...file, expected_root_identity: edit.root, expected_revision: revision,
    content: content.slice(0, start) + edit.before + content.slice(start + edit.after.length)};
}
```

展示与当前文件的差异，用户确认后原样传给 `host.notes.write`。确认期间又有改动报 `-32006` 时重新生成预览，禁止只刷新版本号。成功后注销该撤销记录，限制历史大小和保留时间。

## patterns/story 长篇写作、角色知情范围与 AI 伏笔检查（Longform）

> 可按章节核查前后矛盾。叙事顺序、人物得知事实的时点和有意隐瞒由作者确定。

- 让作者选定稿本、章节顺序和当前视角。用 `host.notes.read` 读取授权章节，把事件发生、人物获知、读者揭晓分别记为时间点。倒叙和不同稿本分开。写下一章时只给模型该视角已知的材料，别先发送结局再要求模型保密。
- 复核时用另一轮 `host.ai.complete` 对照有权限的完整稿本，列出提前泄露、前后冲突和未回收的伏笔。每条指向两处原句或标记缺证。作者确认的例外绑定章节版本，重排章节后只复核受影响的线索。

## patterns/publish 私密笔记导出公开稿与发布前检查（Digital Garden）

> 可本地导出公开副本。上线、更新和撤回需要目标站点接口。

- 用用户批准的文件和版本作清单。只沿清单内的链接展开嵌入，用访问集合阻断循环。私有或无法确定的目标连标题和路径一起隐藏。附件另行确认。移除未批准的属性、批注、HTML 注释和本地路径，再预览最终产物。AI 可指出疑似遗漏，不能代替发布许可。
- 本地导出用 `host.fs.save_download`（`system:fs`），记录实际返回路径。联网发布再加 `network` 和 `network_domains`，按目标 ID 记录远端确认的版本。部分失败先核对未确认项再重试，网络失败或本地缺失不能触发远端删除。

## patterns/files 相册、阅读器和搜索

> 可自建查看器和索引。文件树原生排序需扩展宿主。

- 浏览目录可在用户点击时用 `host.system.open_dialog` 选目录，`host.fs.list` 枚举已授权路径。全屏相册在 `stages` 内通过 `host.fs.create_asset_url` 按需加载，标签页文件查看器用 `window.blockView.getFileUrl()`。仅渲染可见项目，限制并发，切页释放对象 URL 和缓存。二进制处理按 `host.fs.read` 的 `offset` 分块。
- 声明 `.pdf` 不会提供 PDF 解析器。自动匹配时插件最高 85，低于内置 PDF 的 100。仅用户选为首选的匹配插件提升到 1000。仅查看优先 `host.workspace.open_file` 走原生预览。自定义阅读器随包带离线渲染库，遵守文件流与 CSP 限制，不依赖 CDN。系统打开用 `host.system.open_file`。
- 搜索先 `host.notes.list`，分批读正文。按笔记本、路径和版本缓存，保存/删除时增量更新，启动时补扫。输入防抖，丢弃过时结果，别逐键全盘扫描。文件树原生排序和单击由主程序管理，没有排序 API。可在 `contributes.sidebar_sections` 里给自己的列表排序。

## patterns/network 登录与外部请求

> 可调用服务接口并做设备授权。仅支持重定向的登录需另有回调接收端。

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
