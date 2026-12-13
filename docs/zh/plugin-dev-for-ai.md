# Block 插件开发 AI 路由规范（1 + 6 + 3 模块化体系 · `blockmd`）

> 本文由 `bun run docs:sync` 自动生成，与 [`docs/zh/plugins/`](https://github.com/eachann1024/block/tree/main/docs/zh/plugins) 及 [docs.block.cooool.top/zh/plugins/](https://docs.block.cooool.top/zh/plugins/) 保持同源同步（当前 Go AST 校验共 **82** 个 `host.*` 方法、**30** 项权限、**16** 种 `UIItem`、**21** 类 `contributes`）。英文版见 [plugin-dev-for-ai.md](https://docs.block.cooool.top/plugin-dev-for-ai.md)。

为兼顾轻量模型上下文预算与超详尽权威细节，Block 文档采用 **L0 总控地图 + 6 份 L1 零删节场景模板与菜谱 + 3 份 L2 权威参考**。先读下方 L0 地图定挂载点、选唯一目标模块，再按需单跳拉取对应的原始 Markdown 链接即可，无需一次性灌入整套参考文档。

---

## 1. 全景架构与零手动开发流

```text
用户操作（文件树 / 标签页 / 右键 / 命令面板 / 顶栏 / 侧栏 / 设置 / 菜单栏）
                             |
                             v
+-------------------------------------------------------------+
| Block 宿主（Go · Ocean Paper）：类型注册 · 授权 · 原生预览   |
+-------------+---------------------------------+-------------+
              | 双向 JSON-RPC 2.0               | 离线 block-plugin://<id>/
              v                                 v
+---------------------------+  +------------------------------+
| entry.js / entry.wasm     |  | file_viewers / stages        |
| wazero+quickjs-ng 堆外沙盒|<>| 离线 WebView（禁外网与 WS）  |
| - 按需增至 3 GiB          |  | - file_viewers: __block_file |
| - 同步/async serve() 均行 |  |   Range 流（零 main.js）     |
| - 只读 /plugin、/runtime  |  | - stages: create_asset_url() |
+---------------------------+  +------------------------------+
```

- **零手动开发三通道**：
  1. **本机 MCP**：启动即运行 `127.0.0.1` HTTP MCP（Bearer 鉴权），提供 `get_plugin_guide`（直读同源原文）、`list_dev_plugins`、`install_dev_plugin`、`get_plugin_status`、`reload_plugin`、`open_plugin_settings`。
  2. **无 MCP 兜底**：本机 AI 读 `<BlockAppData>/mcp-server.json`（勿打印 token，它能操控本机插件）直调 HTTP MCP，或写入 `<BlockAppData>/apps-dev/<id>/` 由宿主自动接管；网页 AI 兜底输出 `/* @block-plugin */` 或 `=== FILE: ... ===`。
  3. **简短汇报**：按 `install_dev_plugin` 返回的 `reply_instruction` 汇报（≤150 字、零代码）。
- **双轨与启用**：本地轨宽松校验且首装默认启用（敏感权限唤窗 1 键确认）；商店轨严检双语与 0 Emoji。

## 2. 内存与大文件设计

- **堆外沙盒**：独立堆外内存按需至 **3 GiB**，不拖垮宿主（上限见 API 字典）。
- **零拷贝流**：大文件不转 Base64 进 JS（免撑爆沙盒）——`file_viewers` 用 `getFileUrl()`，`stages` 用 `create_asset_url()`，后台分片读写。

## 3. 能力边界与红绿灯速查表

| 灯色 | 场景 / 边界 | 正确方式与红线 |
| --- | --- | --- |
| 绿灯 | 纯声明式（可省 `entry`） | `file_viewers` / `languages` / 独立 `block_decorators(code)` |
| 绿灯 | 表单、笔记、AI、菜单、主题、舞台 | `entry.js`（同步/`async`）+ 16 控件 + 21 扩展点（**`themes` 须带 `entry`**）+ `host.*` |
| 绿灯 | 内开 vs 系统默认软件 | `host.workspace.open_file`（内开）vs `host.system.open_file`（安全白名单） |
| 黄灯 | 外网 HTTP / 本机 CLI | `host.http.request`（`network`+`network_domains`）；`host.exec.run`（`system:exec`+`exec_allowlist`） |
| **红灯** | **禁改文件树与拦截单击** | **不能**改原生树布局/排序或拦截单击（仅 `file_viewers` 接管自声明扩展名） |
| **红灯** | **无 `plugin.change` 回调** | 表单改动走防抖 `plugin.render`（`values`），保存走 `plugin.action`（含 `autosave`） |
| **红灯** | **菜单与设置页全由宿主托管** | **不能**改菜单样式/缩放（5 类应用内菜单无子菜单/分隔线/禁用态），**不能**自绘设置页启停与卸载 |
| **红灯** | **WebView 外链/WS、WASI、Shell** | **禁止**：CSP 锁 `connect-src 'self' data: blob:`；禁读宿主路径；禁 Shell/解释器与 `entry.command` |

## 4. 按用户意图直达（先定挂载点，再取文档）

AI 原文根地址：`https://docs.block.cooool.top/zh/plugins/`

| 用户想做什么 | 挂载点 / 关键 API | 文档 |
| --- | --- | --- |
| 设置页工具、表单、存储、提示 | `surfaces:["settings_page"]` + `UIPage` + `host.storage.*` | [01](https://docs.block.cooool.top/zh/plugins/templates/01-single-file-tool.md) |
| 读写笔记、选区、AI、保存钩子 | `commands`/`editor_menu`/`page_menu` + `host.notes.*`/`host.ai.complete` | [02](https://docs.block.cooool.top/zh/plugins/templates/02-note-editor-ai.md) |
| 文件树认非 MD、右键、内/外开 | `sidebar_menu` + `host.workspace.open_file`/`host.system.open_file` | [03](https://docs.block.cooool.top/zh/plugins/templates/03-file-tree-and-open.md) |
| 打开任意格式(docx/xlsx/epub/PDF/媒体)或舞台 | `file_viewers` + `blockView.getFileUrl()`；`stages` + `create_asset_url()` | [04](https://docs.block.cooool.top/zh/plugins/templates/04-large-file-viewer.md) |
| 加语法高亮或主题皮肤 | `languages`（零 JS）；`themes`（须 `entry`） | [05](https://docs.block.cooool.top/zh/plugins/templates/05-language-and-theme.md) |
| 右侧面板/顶栏/状态栏/左栏卡片/弹窗/菜单栏/角标/背景… | 对应 `contributes` 键名（21 类最小插件） | [06](https://docs.block.cooool.top/zh/plugins/templates/06-contributes-recipes.md)（`get_plugin_guide(键名)`） |
| 查 `host.*` 签名、权限与错误码（MCP 传方法名/`UIPage` 只取一条） | 全量 `host.*` 字典 | [host-api](https://docs.block.cooool.top/zh/plugins/reference/host-api-reference.md) |
| 查 `manifest.json`、16 控件、21 扩展点、`blockView` | 清单与 UI Schema | [manifest-ui](https://docs.block.cooool.top/zh/plugins/reference/manifest-and-ui-schema.md) |
| MCP 自动装、粘贴安装、排错与上架 | 安装、调试与商店 | [install-store](https://docs.block.cooool.top/zh/plugins/reference/install-debug-and-store.md) |

## 5. 5 条避免安装报错的规则

1. **零 Git 交付**：走 MCP `install_dev_plugin`、`apps-dev/<id>/`、`/* @block-plugin */` 或 `=== FILE: 路径 ===`；用户多半没有开发工具，不让其装 Git/Go/Node。
2. **用真 API、不用外链**：未列出的权限/回调/接口会被拒（文件用 `system:fs`，无 `plugin.change`）；CSP 拦截外网 CDN。
3. **交互权限与图标**：剪贴板/弹窗/`open_*`/`reveal`/`trash` 仅在 `action`/`command`/`stage_action` 调用；菜单栏图标必有 `stroke_paths`。
4. **大文件走流**：`file_viewers` 用 `await getFileUrl()`，`stages` 用 `create_asset_url()`。
5. **简短汇报**：按 `reply_instruction` 汇报（≤150 字、零代码、写插件名和设置入口）

---

## 6. 快速交付格式与最小起步骨架

- **单文件工具**：输出 1 个 `main.js`，顶部写 `/* @block-plugin {"id":"my-tool","name":{"zh":"工具","en":"Tool"},"summary":{"zh":"简介","en":"Summary"},"permissions":[]} */`。
- **多文件或带 `web/` 资源**：使用严格分隔行 `=== FILE: manifest.json ===`、`=== FILE: main.js ===`、`=== FILE: web/viewer.html ===`（纯声明式 `file_viewers`、`languages` 与独立代码块渲染器可省略 `main.js`）。

```javascript
import { serve, callHost } from "/runtime/block-sdk.js";
let loc = "zh";
const tr = (z, e) => (String(loc).startsWith("en") ? e : z);

serve(async (method, params) => {
  if (method === "plugin.initialize") {
    loc = params?.locale || "zh";
    return { ready: true };
  }
  if (method === "plugin.render") {
    const v = params?.values?.k ?? callHost("host.storage.get", { key: "k" })?.value ?? "";
    return {
      page: {
        title: tr("示例", "Demo"),
        cards: [{
          id: "c",
          title: tr("设置", "Settings"),
          items: [
            { kind: "input", id: "k", label: tr("配置", "Config"), value: v },
            { kind: "actions", buttons: [{ id: "run", label: tr("保存并运行", "Save & Run"), variant: "primary" }] },
          ],
        }],
      },
      values: { k: v },
    };
  }
  if (method === "plugin.action" && params?.action_id === "run") {
    callHost("host.storage.set", { key: "k", value: params?.values?.k ?? "" });
    callHost("host.ui.toast", { message: tr("完成", "Done"), tone: "success" });
    return { ok: true, status: tr("完成", "Done") };
  }
  return method === "plugin.shutdown" ? { ok: true } : { handled: false };
});
```

## 7. 全部模块化原始 Markdown 直链（1 + 6 + 3）

- 总览目录（README）：https://docs.block.cooool.top/zh/plugins/README.md
- 已有插件、调用入口与源码边界（MCP 主题 `catalog`）：https://docs.block.cooool.top/zh/plugins/catalog.md
- L0 总控地图：https://docs.block.cooool.top/zh/plugins/00-architecture-and-router.md
- L1 模板 01（单文件工具）：https://docs.block.cooool.top/zh/plugins/templates/01-single-file-tool.md
- L1 模板 02（笔记、选区与 AI）：https://docs.block.cooool.top/zh/plugins/templates/02-note-editor-ai.md
- L1 模板 03（文件树与原生/外部打开）：https://docs.block.cooool.top/zh/plugins/templates/03-file-tree-and-open.md
- L1 模板 04（自定义文件查看器（任意格式））：https://docs.block.cooool.top/zh/plugins/templates/04-large-file-viewer.md
- L1 模板 05（零 JS 语言高亮与主题皮肤）：https://docs.block.cooool.top/zh/plugins/templates/05-language-and-theme.md
- L1 模板 06（全部 21 类挂载点最小可跑菜谱）：https://docs.block.cooool.top/zh/plugins/templates/06-contributes-recipes.md
- L2 参考 01（全量 `host.*` API 字典，82 方法）：https://docs.block.cooool.top/zh/plugins/reference/host-api-reference.md
- L2 参考 02（清单、宽松/严格对照、16 控件、21 类 `contributes` 与 `window.blockView`）：https://docs.block.cooool.top/zh/plugins/reference/manifest-and-ui-schema.md
- L2 参考 03（本机 MCP 零手动直连、粘贴安装、调试与公开商店）：https://docs.block.cooool.top/zh/plugins/reference/install-debug-and-store.md
