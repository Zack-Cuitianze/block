<!-- ai-guide:skip-start -->
# Block Plugin Developer Documentation

> [Back to Docs](../README.md) · [L0 Architecture & Router](00-architecture-and-router.md) · [Full Host API Reference](reference/host-api-reference.md) · [Manifest & UI Schema](reference/manifest-and-ui-schema.md) · [Install, Debug & Store](reference/install-debug-and-store.md) · [AI Router Spec](../plugin-dev-for-ai.md)

---
<!-- ai-guide:skip-end -->

Block's plugin documentation follows a **1 + 6 + 3 modular single-source architecture** (1 master architecture map + 6 complete runnable templates & recipes + 3 exhaustive references). Whether you are pasting AI-generated code into Block with zero tooling or publishing a bilingual plugin to the public App Store, jump straight to the exact module you need.

> **Zero-Git Quick Start**: Open **Settings → App Store** in Block, click **✦ Create Plugin** to copy the self-contained AI prompt, paste your idea into any AI assistant, and click **Paste Code to Install**—your plugin installs and **enables automatically on first install** with no Git, Go, or Node required.

For existing features see [plugins, entry points and host dependencies](catalog.md) or call `get_plugin_guide` with `{"topic":"catalog","locale":"en"}`.

## Module Map (1 + 6 + 3)

### L0 · Master Map

| Module | Audience | Contents |
| --- | --- | --- |
| [00 · Architecture & Router](00-architecture-and-router.md) | All developers & AI models | End-to-end ASCII diagram, off-heap 3 GiB memory & zero-copy streaming model, traffic-light capability table, user-intent router, and 5 zero-error rules |

### L1 · Complete Runnable Scenario Templates & Recipes (Zero Truncation)

| Template | Use Case | Key APIs |
| --- | --- | --- |
| [01 · Zero-Dependency Single-File Tool](templates/01-single-file-tool.md) | Paste-to-install utility & settings page | `/* @block-plugin {...} */`, sync & `async` `serve`, `UIPage` forms, `host.storage.*`, `host.ui.toast` |
| [02 · Note Editor & AI Assistant](templates/02-note-editor-ai.md) | Note rewriting, summarization, save automation | `host.notes.read/write` (`expected_revision` & dirty guard), `host.editor.*`, `host.ai.complete`, `events:note_saved` |
| [03 · File Tree & Native / External Open](templates/03-file-tree-and-open.md) | Non-Markdown files (`.pdf`/`.docx`) in tree | Sidebar context menus, `host.workspace.open_file` native preview, `host.system.open_file` OS default app |
| [04 · Custom File Viewer (Any Format)](templates/04-large-file-viewer.md) | Open any format (docx/xlsx/epub/PDF/media) in a Block tab or full-screen stage | Zero-`main.js` declarative `contributes.file_viewers`, `window.blockView.getFileUrl()` Range stream, `openWithDefaultApp()`/`revealInFolder()`, plus `stages` + `host.fs.create_asset_url()` |
| [05 · Zero-JS Language Grammar & Theme Skin](templates/05-language-and-theme.md) | Custom syntax highlighting & Ocean Paper theme skins | `contributes.languages` + `grammars/*.json` (RE2 stateful tokenizer), `contributes.themes` (with `entry`) + `shell_style` |
| [06 · Contributes Recipes (All 21 Mount Points)](templates/06-contributes-recipes.md) | Minimal runnable plugin for every `contributes` key (panels, status bar, titlebar, dialogs, menubar, badges, backdrops…) | Complete minimal `manifest.json` + `main.js` + assets per mount point; sliceable by key via MCP `get_plugin_guide("<key>")` |

### L2 · Exhaustive Authoritative References

| Reference | Contents |
| --- | --- |
| [Reference 01 · Complete `host.*` API Dictionary](reference/host-api-reference.md) | Auto-extracted Go AST method index + per-method permissions, request/response JSON, relative vs absolute path rules, error codes, and hard runtime limits |
| [Reference 02 · Manifest, UI & Contributions Schema](reference/manifest-and-ui-schema.md) | Full `manifest.json` schema, **Local Dev Lenient vs Public Store Strict comparison**, 16 standalone `UIItem` control cards, all 21 `contributes` types, 100 theme tokens, unified menu/zoom boundaries, and complete `window.blockView` API table |
| [Reference 03 · Install, Debug & Public Store](reference/install-debug-and-store.md) | Part 1: Local MCP, `apps-dev/` auto-takeover, zero-Git paste install, `.zip`/folder import, and 1-click "Copy Error for AI"; Part 2: Public Store `blockmd-plugin` crawling, racing COS/edge mirrors, bilingual gate, and `block-plugin-check` |

## Raw Markdown URLs for AI Agents

- Compact AI router & starter spec (backward-compatible URL): `https://docs.block.cooool.top/plugin-dev-for-ai.md`
- Agent index (`llms.txt`): `https://docs.block.cooool.top/llms.txt`
- L0 master map raw Markdown: `https://docs.block.cooool.top/plugins/00-architecture-and-router.md`
