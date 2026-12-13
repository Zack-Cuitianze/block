# Block Plugin Developer AI Router Spec (1 + 6 + 3 Modular System · `blockmd`)

> Generated automatically by `bun run docs:sync` from [`docs/plugins/`](https://github.com/eachann1024/block/tree/main/docs/plugins) and kept in sync with [docs.block.cooool.top/plugins/](https://docs.block.cooool.top/plugins/) (**82** AST-verified `host.*` methods, **30** permissions, **16** `UIItem` kinds, **21** `contributes` keys). Chinese version: [zh/plugin-dev-for-ai.md](https://docs.block.cooool.top/zh/plugin-dev-for-ai.md).

To stay lightweight-model friendly while preserving exhaustive technical specs, Block organizes plugin docs into **1 L0 Master Map + 6 Complete L1 Templates & Recipes + 3 Exhaustive L2 References**. Use the L0 map below to pick your mount point and module, then fetch its raw Markdown URL directly.

---

## 1. Architecture & Zero-Manual Flow

```text
User Action (Tree/Tab/Menu/Palette/Titlebar/Settings/Menubar)
                             |
                             v
+-------------------------------------------------------------+
| Block Host (Go · Ocean Paper): Registry · Grants · Viewer   |
+-------------+---------------------------------+-------------+
              | Bidirectional JSON-RPC 2.0      | Offline block-plugin://<id>/
              v                                 v
+---------------------------+  +------------------------------+
| entry.js / entry.wasm     |  | file_viewers / stages        |
| wazero+quickjs-ng sandbox |<>| Offline WebView (No Net/WS)  |
| - Off-heap up to 3 GiB    |  | - file_viewers: __block_file |
| - Sync & async serve() OK |  |   Range (zero main.js OK)    |
| - Read-only /plugin, /rt  |  | - stages: create_asset_url() |
+---------------------------+  +------------------------------+
```

- **Zero-Manual Flow**:
  1. **Local MCP**: Block auto-serves `127.0.0.1` HTTP MCP (`get_plugin_guide` reads SSOT docs, `list_dev_plugins`, `install_dev_plugin`, `get_plugin_status`, `reload_plugin`, `open_plugin_settings`).
  2. **No MCP Mounted**: Read `<BlockAppData>/mcp-server.json` (don't print its token: it controls local plugins) to call HTTP MCP directly, or write `<BlockAppData>/apps-dev/<id>/` for host auto-takeover; web AI falls back to `/* @block-plugin */` / `=== FILE: ... ===`.
  3. **Short Reply**: Follow `reply_instruction` from `install_dev_plugin` (`<= 150` chars, no code).
- **Tracks & Auto-Enable**: Local dev is lenient and auto-enables (sensitive perms pop 1-click native card); Store enforces strict bilingual + 0 Emoji.

## 2. Memory & Large-File Design

- **Off-heap sandbox**: Up to **3 GiB** linear memory off-heap without risking host stability (limits in `reference/host-api-reference.md`).
- **Zero-copy streams**: No Base64 of large files in JS (keeps the sandbox small)—use `await blockView.getFileUrl()` (`file_viewers`), `host.fs.create_asset_url()` (`stages`), or chunked `host.fs.read/write`.

## 3. Capability Boundaries (Traffic Light)

| Status | Scenario / Boundary | Rule / Correct Approach |
| --- | --- | --- |
| Green | Pure declarative (omit `entry`) | `file_viewers`, `languages`, standalone `block_decorators(code)` |
| Green | UI, notes, AI, menus, themes, stages | `entry.js` (sync/`async`) + 16 `UIPage` controls + 21 `contributes` (**`themes` requires `entry`**) |
| Green | Open inside Block vs OS app | `host.workspace.open_file` (Block tab) vs `host.system.open_file` (OS safe allowlist) |
| Yellow | HTTP / local CLI | `host.http.request` (`network`+`network_domains`); `host.exec.run` (`system:exec`+`exec_allowlist`) |
| **Red** | **No tree layout / click hijack** | **Cannot** alter native file-tree layout/sort or intercept single-click (`file_viewers` opens its extensions only) |
| **Red** | **No `plugin.change` callback** | Form edits debounce to `plugin.render` (`values`); saves use `plugin.action` (incl. `autosave`) |
| **Red** | **Host-owned UI & menus** | **Cannot** customize menu styles/zoom (5 in-app menus lack submenus/dividers/disabled) or draw Settings toggle/uninstall |
| **Red** | **WebView CDN/WS, WASI I/O, shells** | **Blocked**: CSP `connect-src 'self' data: blob:`; no host path I/O in WASI; no shells/interpreters/`entry.command` |

## 4. Intent → Module Router (Pick Mount Point First)

Raw Markdown base URL: `https://docs.block.cooool.top/plugins/`

| What the User Wants | Mount Point / Key API | Doc |
| --- | --- | --- |
| Settings tool, form, storage, toast | `surfaces:["settings_page"]` + `UIPage` + `host.storage.*` | [templates/01](https://docs.block.cooool.top/plugins/templates/01-single-file-tool.md) |
| Read/rewrite notes, selection, AI, save hook | `commands`/`editor_menu`/`page_menu` + `host.notes.*`/`host.ai.complete` | [templates/02](https://docs.block.cooool.top/plugins/templates/02-note-editor-ai.md) |
| Non-MD files in tree, context menu, Block/OS open | `sidebar_menu` + `host.workspace.open_file`/`host.system.open_file` | [templates/03](https://docs.block.cooool.top/plugins/templates/03-file-tree-and-open.md) |
| Open any format (docx/xlsx/epub/PDF/media) or stage | `file_viewers` + `blockView.getFileUrl()`; `stages` + `create_asset_url()` | [templates/04](https://docs.block.cooool.top/plugins/templates/04-large-file-viewer.md) |
| Syntax highlighting or theme skins | `languages` (zero-JS); `themes` (`entry` req) | [templates/05](https://docs.block.cooool.top/plugins/templates/05-language-and-theme.md) |
| Right panel / titlebar / status bar / left card / dialog / menubar / badge / icon / backdrop / decorator | Matching `contributes` key (21 minimal plugins) | [templates/06](https://docs.block.cooool.top/plugins/templates/06-contributes-recipes.md) (`get_plugin_guide(key)`) |
| Look up `host.*` signatures, perms, errors (MCP: pass a name like `UIPage`) | Full `host.*` API dictionary | [host-api](https://docs.block.cooool.top/plugins/reference/host-api-reference.md) |
| Look up `manifest.json`, 16 `UIItem`, 21 `contributes`, `blockView` | Manifest & UI schema | [manifest-ui](https://docs.block.cooool.top/plugins/reference/manifest-and-ui-schema.md) |
| MCP auto-install, paste install, debug & Store | Install, debug & Store | [install-store](https://docs.block.cooool.top/plugins/reference/install-debug-and-store.md) |

## 5. Five Rules That Prevent Install Errors

1. **Zero-Git delivery**: Use MCP `install_dev_plugin`, `apps-dev/<id>/`, `/* @block-plugin */`, or `=== FILE: path ===`. Users may lack dev tools: don't ask for `git`/`go`/`node`.
2. **Real APIs & zero CDN**: Unlisted permissions/callbacks/methods are rejected (`system:fs`, no `plugin.change`); CSP blocks `<script src="https://...">` in `web/`.
3. **Interactive OS calls & icons**: Call `clipboard`/`dialogs`/`open_*`/`reveal`/`trash` only in `action`/`command`/`stage_action`; `menubar_items` needs `stroke_paths`.
4. **Stream large files**: `await window.blockView.getFileUrl()` in `file_viewers`, `host.fs.create_asset_url()` in `stages`.
5. **Short reply**: Follow `reply_instruction` (`<= 150` chars, no code, plugin name + Settings path).

---

## 6. Delivery Protocol & Minimal Starter Skeleton

- **Single-file tool**: Output one `main.js` starting with `/* @block-plugin {"id":"my-tool","name":{"zh":"工具","en":"Tool"},"summary":{"zh":"简介","en":"Summary"},"permissions":[]} */`.
- **Multi-file or `web/` assets**: Use strict delimiter lines `=== FILE: manifest.json ===`, `=== FILE: main.js ===`, `=== FILE: web/viewer.html ===` (pure `file_viewers`, `languages` and standalone code renderers may omit `main.js`).

```javascript
import { serve, callHost } from "/runtime/block-sdk.js";
let loc = "en";
const tr = (z, e) => (String(loc).startsWith("en") ? e : z);

serve(async (method, params) => {
  if (method === "plugin.initialize") {
    loc = params?.locale || "en";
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

## 7. Direct Raw Markdown URLs (All 1 + 6 + 3 Modules)

- Overview Index (README): https://docs.block.cooool.top/plugins/README.md
- Existing plugins, entry points and host dependencies (MCP topic `catalog`): https://docs.block.cooool.top/plugins/catalog.md
- L0 Master Architecture & Router: https://docs.block.cooool.top/plugins/00-architecture-and-router.md
- L1 Template 01 (Single-File Tool): https://docs.block.cooool.top/plugins/templates/01-single-file-tool.md
- L1 Template 02 (Note, Editor & AI): https://docs.block.cooool.top/plugins/templates/02-note-editor-ai.md
- L1 Template 03 (File Tree & Native/External Open): https://docs.block.cooool.top/plugins/templates/03-file-tree-and-open.md
- L1 Template 04 (Custom File Viewer (Any Format)): https://docs.block.cooool.top/plugins/templates/04-large-file-viewer.md
- L1 Template 05 (Zero-JS Language & Theme Skin): https://docs.block.cooool.top/plugins/templates/05-language-and-theme.md
- L1 Template 06 (All 21 Contributes Mount-Point Recipes): https://docs.block.cooool.top/plugins/templates/06-contributes-recipes.md
- L2 Reference 01 (Full `host.*` API Dictionary, 82 methods): https://docs.block.cooool.top/plugins/reference/host-api-reference.md
- L2 Reference 02 (Manifest, Lenient vs Strict, 16 `UIItem`s, 21 `contributes` & `window.blockView`): https://docs.block.cooool.top/plugins/reference/manifest-and-ui-schema.md
- L2 Reference 03 (Local MCP Zero-Manual Flow, Paste Install, Debugging & Public Store): https://docs.block.cooool.top/plugins/reference/install-debug-and-store.md
