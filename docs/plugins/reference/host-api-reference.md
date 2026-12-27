<!-- ai-guide:skip-start -->
# Reference 01 · Bidirectional JSON-RPC 2.0 Protocol & Full `host.*` API Dictionary

> [← L0 Master Map](../00-architecture-and-router.md) · [Manifest & UI Schema →](manifest-and-ui-schema.md) · [Install, Debug & Store](install-debug-and-store.md)

---
<!-- ai-guide:skip-end -->

All host ↔ plugin messages are newline-delimited UTF-8 JSON-RPC 2.0 (`\n`). `entry.js` runs as an ES module inside the built-in `wazero` + `quickjs-ng` off-heap sandbox with `/runtime/block-sdk.js` pre-injected (`BlockSDK`, `serve`, `callHost`, `notifyHost`, `send`, `log`, `HostRPCError` on `globalThis`). **`serve()` natively supports both synchronous and `async` handlers** (thrown/rejected errors automatically map to JSON-RPC errors).

---

## 1. Complete `host.*` Method Index (Auto-Synced from Go AST)

The table below is generated and verified automatically by `bun run docs:sync` via `scripts/extract_host_methods` against `internal/plugins/` Go source AST—eliminating method count drift permanently:

<!-- host-methods-table:start -->
> Generated from Go source by `bun run docs:sync`: **95** dispatched `host.*` methods. Full entries: "Per-Method Dictionary" below.

| Method | Required Permission / Manifest Condition | Purpose | Details |
| --- | --- | --- | --- |
| `host.action.progress` | None (check `action_progress`; channels need `progress_bar`) | Report live progress and per-channel status for an active plugin.action. | [Details](#host-action-progress) |
| `host.ai.complete` | `ai:complete` | Run a single- or multi-turn completion on the configured host AI model with image/audio input, live streaming, optional thinking, and tool calls. | [Details](#host-ai-complete) |
| `host.ai.open_with_prompt` | `ai:complete` | Open the host AI panel with a prompt. | [Details](#host-ai-open-with-prompt) |
| `host.ai.status` | `ai:complete` | Query host AI availability, active protocol, sanitized model name, and multimodal, streaming, and tool capabilities. | [Details](#host-ai-status) |
| `host.clipboard.read` | `system:clipboard_read` + active user action & window focus | Read plain text, rich HTML, Markdown, or images on demand from the OS clipboard. | [Details](#host-clipboard-read) |
| `host.clipboard.write` | `system:clipboard_write` + active user action & window focus | Write plain text, rich HTML (with automatic plain-text fallback), Markdown, or an image to the OS clipboard. | [Details](#host-clipboard-write) |
| `host.commands.execute` | `commands:execute` + foreground user action | Run one allowed command during a user action and wait for completion. | [Details](#host-commands-execute) |
| `host.commands.list` | `commands:execute` | List supported built-ins and visible commands explicitly shared by other plugins. | [Details](#host-commands-list) |
| `host.crypto.decrypt` | None | Decrypt and authenticate AES-256-GCM ciphertext. | [Details](#host-crypto-decrypt) |
| `host.crypto.derive_key` | None | Derive a symmetric key with PBKDF2-SHA256 or HKDF-SHA256. | [Details](#host-crypto-derive-key) |
| `host.crypto.encrypt` | None | Encrypt data with authenticated AES-256-GCM using a host-generated random nonce. | [Details](#host-crypto-encrypt) |
| `host.crypto.hash` | None (`system:fs` when `file_path` is passed) | Compute SHA-1, SHA-256, SHA-512, or MD5 hash of text, Base64, or a granted file. | [Details](#host-crypto-hash) |
| `host.crypto.hmac` | None | Compute a SHA-1, SHA-256, or SHA-512 HMAC signature. | [Details](#host-crypto-hmac) |
| `host.crypto.random_bytes` | None | Generate cryptographically secure random bytes using the host CSPRNG. | [Details](#host-crypto-random-bytes) |
| `host.crypto.random_uuid` | None | Generate a random RFC 4122 version 4 UUID. | [Details](#host-crypto-random-uuid) |
| `host.editor.insert` | `editor:write` | Insert native note blocks or edit the current source or table selection. | [Details](#host-editor-insert) |
| `host.editor.selection` | `editor:read` | Read the active selection in a note, source editor or grid. | [Details](#host-editor-selection) |
| `host.exec.run` | `system:exec` + binary in `manifest.exec_allowlist` | Run an allowlisted executable without a shell and capture its output. | [Details](#host-exec-run) |
| `host.fs.atomic_swap` | `system:fs` | Swap two granted files in the same directory. | [Details](#host-fs-atomic-swap) |
| `host.fs.copy` | `system:fs` | Host-side streaming atomic copy of a regular file bypassing Wasm memory. | [Details](#host-fs-copy) |
| `host.fs.create_asset_url` | `system:fs` | Mint a plugin-scoped same-origin Range stream URL for zero-copy WebView loading. | [Details](#host-fs-create-asset-url) |
| `host.fs.delete` | `system:fs` | Delete a file or directory within an authorized writable scope. | [Details](#host-fs-delete) |
| `host.fs.delete_data` | `system:fs` | Safely delete files or directories strictly under plugin data_dir without following symlinks. | [Details](#host-fs-delete-data) |
| `host.fs.list` | `system:fs` | List files and subdirectories in a granted directory with recursion and cursor pagination. | [Details](#host-fs-list) |
| `host.fs.list_grants` | `system:fs` (notebooks also need `notes:read`/`notes:write`) | List granted filesystem paths, data_dir, downloads_dir, and accessible notebooks. | [Details](#host-fs-list-grants) |
| `host.fs.mkdir` | `system:fs` | Create a directory inside a writable directory grant. | [Details](#host-fs-mkdir) |
| `host.fs.read` | `system:fs` | Read an authorized regular file as UTF-8 or Base64 with optional offset/length chunking. | [Details](#host-fs-read) |
| `host.fs.rename` | `system:fs` | Rename or move a file or directory within writable directory grants. | [Details](#host-fs-rename) |
| `host.fs.save_download` | `system:fs` (`reveal: true` also requires `system:open`) | Save text, Base64, or a granted file to downloads_dir with automatic deduplication. | [Details](#host-fs-save-download) |
| `host.fs.stat` | `system:fs` | Inspect metadata, root_identity, and iCloud placeholder status of a granted path. | [Details](#host-fs-stat) |
| `host.fs.write` | `system:fs` | Write UTF-8 or Base64 data to a granted path with atomic, offset, or append modes. | [Details](#host-fs-write) |
| `host.http.request` | `network` (`network_domains`; file I/O also needs `system:fs`) | Send an HTTP(S) request via the host with optional file streaming. | [Details](#host-http-request) |
| `host.log` | None | Append structured diagnostic log entries to the host logs/block.log. | [Details](#host-log) |
| `host.menubar.set` | `ui:menubar` (default-allowed) + `contributes.menubar_items` | Update a system menu bar item's title, tooltip, and dynamic menu entries. | [Details](#host-menubar-set) |
| `host.mindmap.layout` | `editor:read` + `editor:write` + foreground user action | Change the active sheet layout, record an undo step and return a fresh snapshot. | [Details](#host-mindmap-layout) |
| `host.mindmap.select` | `editor:read` + `editor:write` + foreground user action | Update the active canvas selection and return a fresh snapshot without changing the file. | [Details](#host-mindmap-select) |
| `host.mindmap.selection` | `editor:read` (+ `notes:read` for unselected titles) | Read the selection and layout of the active inline or fullscreen mind map canvas. | [Details](#host-mindmap-selection) |
| `host.notebooks.data_dir` | `notes:read` | Resolve or create a per-notebook data directory under plugin data_dir. | [Details](#host-notebooks-data-dir) |
| `host.notebooks.list` | `notes:read` | List known notebooks with IDs, paths, root identities, and active state. | [Details](#host-notebooks-list) |
| `host.notes.active` | `notes:read` | Get the active tab's notebook-relative note path. | [Details](#host-notes-active) |
| `host.notes.list` | `notes:read` | List visible Markdown notes inside a registered notebook. | [Details](#host-notes-list) |
| `host.notes.open` | `notes:read` (`-32005` headless) | Open a Markdown note inside the desktop editor. | [Details](#host-notes-open) |
| `host.notes.read` | `notes:read` | Read a Markdown note's content and revision. | [Details](#host-notes-read) |
| `host.notes.rename` | `notes:write` | Safely rename or move a Markdown note within a notebook, updating backlinks, attached assets, and open tabs. | [Details](#host-notes-rename) |
| `host.notes.trash` | `notes:write` | Move a regular notebook file to Trash without confirmation using expected_revision. | [Details](#host-notes-trash) |
| `host.notes.write` | `notes:write` | Create or update a Markdown note in a notebook. | [Details](#host-notes-write) |
| `host.perf.snapshot` | `notes:read` (check `host_perf`) | Read a snapshot of host CPU, RSS memory, and 7 disk usage categories. | [Details](#host-perf-snapshot) |
| `host.scheduler.list` | `events:system` | List all registered scheduled jobs for this plugin. | [Details](#host-scheduler-list) |
| `host.scheduler.register` | `events:system` | Register or update a periodic, wake, network-restore, or focus background job. | [Details](#host-scheduler-register) |
| `host.scheduler.unregister` | `events:system` | Unregister a scheduled background job. | [Details](#host-scheduler-unregister) |
| `host.secrets.delete` | `system:secrets` | Delete a plugin-isolated credential from the OS keychain. | [Details](#host-secrets-delete) |
| `host.secrets.get` | `system:secrets` | Read a plugin-isolated credential from the OS keychain. | [Details](#host-secrets-get) |
| `host.secrets.set` | `system:secrets` | Store or update a plugin-isolated credential in the OS keychain. | [Details](#host-secrets-set) |
| `host.sidebar.get_badges` | `ui:sidebar` (default-allowed) | Read file tree trailing badges written by this plugin. | [Details](#host-sidebar-get-badges) |
| `host.sidebar.get_file_icons` | `ui:sidebar` (default-allowed) | Read custom file, folder, and notebook icon mappings and preferences. | [Details](#host-sidebar-get-file-icons) |
| `host.sidebar.get_ignored_dirs` | `ui:sidebar` (default-allowed; check `sidebar_ignored_dirs`) | Read this plugin's runtime ignored directory names. | [Details](#host-sidebar-get-ignored-dirs) |
| `host.sidebar.set_badges` | `ui:sidebar` (default-allowed) + `contributes.file_badges` | Set, patch, or clear trailing file tree badges for notes. | [Details](#host-sidebar-set-badges) |
| `host.sidebar.set_file_icons` | `ui:sidebar` (default-allowed) + `contributes.file_icons` | Update or clear custom file, folder, and notebook icons and preferences. | [Details](#host-sidebar-set-file-icons) |
| `host.sidebar.set_ignored_dirs` | `ui:sidebar` (default-allowed; check `sidebar_ignored_dirs`) | Replace or clear this plugin's runtime ignored directory names. | [Details](#host-sidebar-set-ignored-dirs) |
| `host.stage.close` | `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed) | Close this plugin's currently open WebView stage. | [Details](#host-stage-close) |
| `host.stage.emit` | `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed) + `contributes.stages` | Push an event payload to an open stage WebView. | [Details](#host-stage-emit) |
| `host.stage.open` | `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed) + `contributes.stages` | Open an offline block-plugin:// WebView stage with optional initial state. | [Details](#host-stage-open) |
| `host.stage.state` | `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed) | Query open status, route, and state of this plugin's stage. | [Details](#host-stage-state) |
| `host.status.set` | `ui:status` (default-allowed) + `contributes.status_items` | Update a bottom status bar item's text, tooltip, and icon. | [Details](#host-status-set) |
| `host.storage.get` | `storage` (default-allowed) | Read one key or the entire private persistent storage map. | [Details](#host-storage-get) |
| `host.storage.set` | `storage` (default-allowed) | Write or overwrite a single key in private plugin storage. | [Details](#host-storage-set) |
| `host.storage.set_many` | `storage` (default-allowed) | Atomically write 1–64 keys in private plugin storage. | [Details](#host-storage-set-many) |
| `host.store.changelog` | None (check `store_changelog`) | Fetch structured bilingual release notes for an App Store plugin. | [Details](#host-store-changelog) |
| `host.system.badge` | `system:badge` (default-allowed) | Set or clear this plugin's numeric badge on the app icon. | [Details](#host-system-badge) |
| `host.system.capabilities` | None (check `system_integration`) | Query platform availability for 21 OS integration capabilities. | [Details](#host-system-capabilities) |
| `host.system.notify` | `system:notify` (default-allowed; note link needs `notes:read`) | Send a native OS notification banner. | [Details](#host-system-notify) |
| `host.system.open_dialog` | `system:dialogs` + active user action & window focus | Show a native OS file or folder picker dialog. | [Details](#host-system-open-dialog) |
| `host.system.open_file` | `system:open` + `system:fs` + active user action & window focus | Open an authorized safe document or media file in the OS default application. | [Details](#host-system-open-file) |
| `host.system.open_url` | `system:open` + active user action & window focus | Open an HTTP or HTTPS URL in the OS default browser. | [Details](#host-system-open-url) |
| `host.system.reveal` | `system:open` (+ `notes:read` for notebook, or `system:fs` outside `downloads_dir`) + focus | Reveal a notebook, Downloads, or authorized file in Finder or Explorer. | [Details](#host-system-reveal) |
| `host.system.save_dialog` | `system:dialogs` + active user action & window focus | Show a native OS save-location or directory picker dialog. | [Details](#host-system-save-dialog) |
| `host.system.trash` | `system:trash` + `notes:write` + active user action & window focus | Show a native confirmation and move a regular notebook file to Trash. | [Details](#host-system-trash) |
| `host.table.edit` | `table:read` + `table:write` + foreground user action | Set a range or insert or delete one row or column and save. | [Details](#host-table-edit) |
| `host.table.read` | `table:read` + foreground user action | Read a cell or rectangular range from the active table. | [Details](#host-table-read) |
| `host.titlebar.set_button` | `ui:titlebar` (default-allowed) + `contributes.titlebar_buttons` | Update the badge text and active highlight of a titlebar button. | [Details](#host-titlebar-set-button) |
| `host.ui.backdrop` | `ui:appearance` (default-allowed) | Read the persisted editor or window vector/paper backdrop state. | [Details](#host-ui-backdrop) |
| `host.ui.clear_background_error` | None | Clear one or all background error indicators for this plugin. | [Details](#host-ui-clear-background-error) |
| `host.ui.close_dialog` | `ui:notify` (default-allowed) + `contributes.dialogs` | Close a declared plugin modal dialog. | [Details](#host-ui-close-dialog) |
| `host.ui.close_panel` | `ui:panels` (default-allowed) + `contributes.panels` | Close a declared right-side plugin panel. | [Details](#host-ui-close-panel) |
| `host.ui.open_dialog` | `ui:notify` (default-allowed) + `contributes.dialogs` | Open a declared modal dialog and return its dialog_token. | [Details](#host-ui-open-dialog) |
| `host.ui.open_panel` | `ui:panels` (default-allowed) + `contributes.panels` | Open a declared right-side plugin panel. | [Details](#host-ui-open-panel) |
| `host.ui.open_settings` | None + `surfaces` includes `settings_page` (`open_settings`) | Navigate directly to this plugin's dedicated Settings page. | [Details](#host-ui-open-settings) |
| `host.ui.refresh` | None + declared target `surface` | Asynchronously trigger plugin.render for an already-open surface. | [Details](#host-ui-refresh) |
| `host.ui.set_backdrop` | `ui:appearance` (default-allowed) + `contributes.backdrops` | Update and persist the editor or window vector/paper backdrop state. | [Details](#host-ui-set-backdrop) |
| `host.ui.set_background_error` | None | Register or update a background error indicator in Settings and the titlebar pill. | [Details](#host-ui-set-background-error) |
| `host.ui.set_theme_skin` | `ui:appearance` (default-allowed) + `contributes.themes` | Activate or deactivate a declared theme skin. | [Details](#host-ui-set-theme-skin) |
| `host.ui.theme_skin_state` | `ui:appearance` (default-allowed) | Query the active state of this plugin's theme skin. | [Details](#host-ui-theme-skin-state) |
| `host.ui.toast` | None | Show an in-app notification banner in the top-right corner. | [Details](#host-ui-toast) |
| `host.ui.toggle_panel` | `ui:panels` (default-allowed) + `contributes.panels` | Atomically toggle a right-side plugin panel and return its new open state. | [Details](#host-ui-toggle-panel) |
| `host.workspace.open_file` | `notes:read` or `system:fs` (per path scope) | Open an authorized file in Block's native preview, editor, or plugin file viewer tab. | [Details](#host-workspace-open-file) |
<!-- host-methods-table:end -->

> **Removed legacy RPCs**: `host.ui.editor_background`, `host.ui.set_editor_background`, `host.ui.mindmap_state`, and `host.ui.set_mindmap` have been removed and return `-32601` (replaced by `host.ui.backdrop`/`set_backdrop` and `contributes.block_decorators`).

---

## 2. Error Codes & Path Rules

### 2.1 Standard Error Codes

| Code | Meaning & Typical Cause |
| --- | --- |
| `-32001` | Missing permission, path outside authorized scope, `exec_allowlist`/`network_domains`/`open_file` block, or attempt to modify protected host files (`granted-paths.json`, `scheduler.json`, `state.json`) |
| `-32002` | `host.storage.*` or `host.scheduler.*` persistence failure, storage `> 32 MiB`, `host.clipboard.read` overflow (`text`/`markdown` > `512 KiB`, `html` > `2 MiB`, `image` > `10 MiB`) or invalid UTF-8/image, or general OS failure |
| `-32003` | Note listing failure or unregistered notebook path |
| `-32004` | Filesystem error (not found, I/O error, symlink/junction rejected, note `> 16 MiB`, no active note, missing changelog) |
| `-32005` | Host backend/UI unavailable (e.g., headless CLI calling `host.notes.open`/`host.perf.snapshot`/`host.ui.open_settings`, or missing OS service) |
| `-32006` | Dirty editor / virtual preview, `expected_revision` conflict, stale `expected_selection`, notification rate limit (5 per 10s), native picker busy, or `host.secrets.*` global concurrency slot busy |
| `-32007` | User canceled native picker/trash confirmation, Block window unfocused during interactive call, or called outside interactive context (`plugin.action`/`plugin.command`/`plugin.stage_action`) |
| `-32008` | Notebook or directory root identity mismatch (`expected_root_identity` `dev:ino` failed; refresh via `host.notebooks.list` or `host.fs.stat`) |
| `-32601` | Unknown method (or newer RPC called on an older host) |
| `-32602` | Invalid parameters (missing required field, wrong type, invalid UTF-8 / lone surrogate, illegal path characters, unregistered notebook) |
| `-32603` | Internal/lifecycle error (runtime stopped or replaced by hot-reload, or active notebook switched mid-call invalidating scope) |

### 2.2 Relative vs Absolute Path Rules

| API Group | Path Type | Constraints |
| --- | --- | --- |
| `host.notes.*`, `host.editor.insert`, `host.sidebar.set_badges`/`set_file_icons` | **Notebook-relative `/` path** (e.g. `"notes/daily.md"`) | No `:`, no dot-prefixed segments, no `..`, no symlinks; optional `notebook_root` must be an exact registered notebook absolute path (defaults to active). Supported note extensions: `.md`, `.markdown`, `.mdown`, `.mkd`, `.mkdn`, `.mdwn`, `.mdtxt`, `.mdtext`, `.mdx` |
| `host.fs.*` (except `save_download`), `host.workspace.open_file`, `host.system.open_file`, `host.system.reveal({ path })` | **Host absolute path** (e.g. `data_dir + "/cache.json"` or picker result) | Symlinks resolved and checked via `os.Root` against `data_dir`, `downloads_dir`, `granted-paths.json` (auto-populated by `folder`, `open_dialog`/`save_dialog`, menubar drops), and registered notebooks (`notes:read` for read, `notes:write` for write) |
| `host.fs.save_download` | **Relative filename/subpath under `downloads_dir`** (e.g. `"report.pdf"`) | No `.`/`..`/`\`/`:` or dot-prefixed segments; collisions auto-suffix `" 2"`, `" 3"` |
| `host.system.reveal({ rel_path })`, `host.system.trash` | **Notebook-relative `/` path** (+ optional absolute `notebook_root`) | Visible regular file inside a registered notebook |

---

## 3. Host -> Plugin Requests

1. **`plugin.initialize`**
   - Params: `{"plugin_id", "data_dir", "downloads_dir", "notebook_root", "notebooks", "locale", "theme", "host_version", "ui_capabilities": [...]}`.
     - `notebook_root` is populated only when holding `notes:read`/`notes:write`/`events:note_saved` with an active notebook; `notebooks` only when holding `notes:read`. Default user-facing exports to `downloads_dir`.
   - Result: `{"ready": true}`.
2. **`plugin.render`**
   - Params: `{"surface": "settings_page", "values"?: {...}}`. `values` is omitted on initial open/notebook switch/polling/`note.saved` refresh, and contains only unsynced user edits during interactive editing (25ms discrete / 220ms text debounce). **There is no `plugin.change` callback**—form edits trigger `plugin.render` and saves trigger `plugin.action` (`8s` timeout; `5s` polling).
   - Result: `{"page": <UIPage>, "values"?: {...}}`.
3. **`plugin.action`**
   - Params: `{"surface", "action_id", "values": {...}, "trigger"?: "autosave", "dialog_token"?: "dlg-..."}` (toast actions send `surface: "toast"`, `values: action.payload`; `120s` page timeout, `30s` toast timeout).
   - Result (all optional): `{"ok", "tone": "success"|"warning"|"danger"|"info", "values", "page", "status", "busy_label", "success_label", "error_label", "retry_label", "icon", "open_path", "reveal_path", "synced_notebooks"}`.
     - `message` unconditionally falls back to `status` when `status` is omitted across all tracks; always set `status` explicitly in production plugins.
     - `open_path` / `reveal_path` must exist inside `downloads_dir` with no symlinks; `open_path` blocks `.app` and allows only safe document/image extensions (omit both on failures).
     - `test_conn`, `test_*`, `*_test` buttons stay in success state until the form changes; other buttons show a green check for 2.4s.
4. **`plugin.command`**
   - Params: `{"command_id", "context": {...}}` (30s timeout, auto-starts sandbox; see [Manifest & UI Schema §4.3](manifest-and-ui-schema.md) for all `context` fields).
   - Result (all optional): `{"ok", "tone", "status", "body", "action", "show_plugin_icon", "copy_text"}`.
5. **`plugin.event`**
   - `events:note_saved` (`45s` timeout, or `135s` = `15s` boot + `120s` event when holding `network` or `system:fs`; excludes `system:exec`): `note.saved` / `note.deleted` (`{"event", "notebook_root", "path", "folder"?, "timestamp"}`; directory deletes set `path: ""` and `folder`; excludes plugin's own writes and raw source saves).
   - `events:system` (`15s` boot + `45s` event, or `120s` with `network`/`system:fs`/`system:exec`): `system.wake`, `network.changed`, `app.focus`, `scheduler.tick` (or custom job event), `notebook.renamed` (`{"id","old_path","new_path"}`), `notebook.removed` (`{"id","path"}`). Note: `notebook.renamed` and `notebook.removed` require **both** `events:system` and at least one note permission (`notes:read`, `notes:write`, or `events:note_saved`).
   - `events:workspace` (running sandboxes only, `5s` timeout): `note.opened` (`{"path"}`), `theme.changed` (`{"theme"}`), `locale.changed` (`{"locale"}`).
   - For saves and deletes, `{"handled":true,"outcome":"pending_confirm"}` transfers confirmation to the plugin and clears any previous failure for that path. `outcome: "skipped"` or an unhandled event with no outcome retains it. Other handled results clear it. Return a JSON-RPC `error` to surface a retry. See `NotifyNoteEventResult` in `runtime.go` and `save_events.go`.
   - System events with a nonempty `outcome` other than `skipped` can include `synced_notebooks` (an array of successfully synced notebook root paths). Block clears this plugin's saved failures and pending confirmation records for those roots and refreshes an open, idle settings page. Successful `plugin.action` results also accept this array. System event RPC failures do not enter the save retry queue. See `deliverSystemEvent` in `system.go` and `clearNotebookSaveErrorsLocked` in `supervisor.go`.
6. **`plugin.stage_action`** (`contributes.stages`, eligible for interactive system calls)
   - Params: `{"stage_id", "action", "payload"}`; return value resolves frontend `window.blockView.invoke`.
7. **`plugin.shutdown`**
   - Params: `{}`; **never call `host.*` during shutdown**; return `{"ok": true}` and exit within 2s (timeout force-kills and waits for pipe reap).

---

## 4. Plugin -> Host Complete API Dictionary

> **Concurrency abort redline**: max **`8`** in-flight `host.*` requests—**exceeding 8 immediately triggers `rt.abort()` killing the plugin sandbox** (notification-only `host.action.progress` without `id` does not consume a slot). While `serve(handler)` natively supports `async`, `callHost()` blocks synchronously on `std.in.getline()` (do not `await callHost(...)`), whereas **`window.blockView.*` methods are all async Promises** and must be `await`ed.

### Filesystem and Assets

> All `host.fs.*` methods require `"system:fs"` and take **host absolute paths** (except `host.fs.save_download` which takes a relative filename), resolved past symlinks and verified by `os.Root` against `data_dir`, `downloads_dir`, `granted-paths.json`, and registered notebooks. Write/delete methods support `expected_root_identity` (`dev:ino`; mismatch returns `-32008`) or paired `expected_root` + `expected_root_identity`; for large files in Stage or file viewer WebViews, prefer zero-copy same-origin Range streaming (`/__asset/<token>/<name>`) instead of buffering Base64 in Wasm memory.

### System, Clipboard and Secrets

> Except `capabilities`, `notify`, `badge`, and `secrets.*`, interactive system calls (open URL/file, reveal, file pickers, clipboard, trash) require a user-triggered `plugin.action`, `plugin.command`, or `plugin.stage_action` while Block has window focus (unavailable `-32005`, busy/rate-limited `-32006`, canceled/expired `-32007`). Raw JSON params are capped at **`512 KiB`** for `system.*` / `clipboard.read` / `secrets.*` and **`20 MiB`** for `host.clipboard.write` (supporting rich HTML and Base64 images). See the generated Per-Method Dictionary below for each method's params and return type.

---

### Per-Method Dictionary (Generated)

<!-- host-reference:start -->
> Generated from Go source by `bun run docs:sync`. Do not edit by hand. Ask MCP `get_plugin_guide` with a method name (e.g. `host.notes.read`) or a namespace (e.g. `host.notes`) to fetch only that part.

### `host.action.*`

#### `host.action.progress`

Report live progress and per-channel status for an active plugin.action.

Permission / preconditions: None (check `action_progress`; channels need `progress_bar`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `channel` | `string` |  | At most 64 chars matching [a-z0-9_-]; per-channel status requires progress_bar. |
| `progress` | `number` |  | Number in 0–1; out-of-range values return { ok: false }; total > 0 takes precedence. |
| `done` | `number` |  | Completed count; applied only when total > 0 and clamped to 0..total. |
| `total` | `number` |  | Total count; enables counted progress when > 0. |
| `label` | `string` |  | Short status label, truncated to 32 chars. |
| `tone` | `"accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error"` |  |  |
| `running` | `boolean` |  | Whether work is still running; with channel omitted, defaults to true unless terminal tone or 100%. |

Returns: `{ ok: boolean }`

- Prefer notifyHost (no RPC id) so it does not consume the 8-request concurrency budget; check action_progress (and progress_bar for channels).
- Empty payloads or done without total are ignored with { ok: false }; UI redraws are throttled (~40ms).

```js
notifyHost("host.action.progress", { done: 3, total: 10, label: "Syncing", channel: "main", tone: "accent" });
```

### `host.ai.*`

#### `host.ai.complete`

Run a single- or multi-turn completion on the configured host AI model with image/audio input, live streaming, optional thinking, and tool calls.

Permission / preconditions: `ai:complete`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `system_prompt` | `string` |  | System prompt; usable with user_prompt or messages. Combined text bytes across all fields must not exceed 128 KiB (131072 bytes). |
| `user_prompt` | `string` |  | Single-turn user prompt (mutually exclusive with messages; required when messages and attachments are omitted). |
| `max_tokens` | `number` |  | Deprecated: ignored by the host and not sent to the model; still validated in 0..16384 for old plugins. Omit it in new code. |
| `messages` | `Array<{ role: "system" \| "user" \| "assistant" \| "tool"; content?: string; parts?: Array<{ type: "text"; text: string } \| { type: "image"; data_base64?: string; path?: string; notebook_root?: string; mime_type?: string } \| { type: "audio"; data_base64?: string; path?: string; notebook_root?: string; format?: "wav" \| "mp3" }>; tool_calls?: Array<{ id: string; name: string; arguments: string }>; tool_call_id?: string }>` |  | Multi-turn conversation messages (max 256, mutually exclusive with user_prompt); supports system/user/assistant/tool roles, multimodal parts, and tool-call replay. |
| `attachments` | `Array<{ type: "image"; data_base64?: string; path?: string; notebook_root?: string; mime_type?: string } \| { type: "audio"; data_base64?: string; path?: string; notebook_root?: string; format?: "wav" \| "mp3" }>` |  | Top-level multimodal attachments appended to the last user message. Across attachments and parts: max 8 items, ≤ 10 MiB each, ≤ 20 MiB total raw bytes. |
| `tools` | `Array<{ name: string; description?: string; parameters?: Record<string, unknown> } \| { type: "function"; function: { name: string; description?: string; parameters?: Record<string, unknown> } }>` |  | Callable tool definitions (max 32, accepts flat or OpenAI function wrapper); names must be non-empty and unique, max 32 KiB per schema. |
| `stream` | `boolean` |  | Enable live host.stream notifications (default false); pass a 3rd onEvent callback (or { onEvent }) to callHost to receive { request_id, delta, thinking } chunks. |
| `thinking` | `boolean` |  | Request and forward model reasoning/thinking (default false); when true, stream events include thinking deltas and the result includes thinking. |

Returns: `{ text: string; model?: string; thinking?: string; tool_calls?: Array<{ id: string; name: string; arguments: string }>; finish_reason?: string }`

- Images are magic-byte verified (image/png, image/jpeg, image/webp, image/gif); audio supports wav/mp3 (returns -32005 on Anthropic protocol; check host.ai.status().supports_audio first).
- Attachment path requires notes:read (relative or in-notebook) or system:fs (authorized external absolute paths); path traversal and symlinks are rejected. Tool-call-only responses succeed with empty text and non-empty tool_calls.
- AI calls have a 120s limit; missing or failed AI service returns -32005. The outer callback can expire first: use plugin.command (30s) for short tasks or plugin.action (120s) for slower work.

```js
const ans = callHost("host.ai.complete", { user_prompt: "Summarize in one sentence: " + txt, stream: true }, (ev) => { if (ev.delta) log(ev.delta); });
```

#### `host.ai.open_with_prompt`

Open the host AI panel with a prompt.

Permission / preconditions: `ai:complete`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `prompt` | `string` | ✓ | Required non-blank prompt, max 128 KiB (131072 bytes) after trimming. |
| `note_path` | `string` |  | Associated notebook-relative note path (no :, .., dot-segments, backslashes, or NUL). |

Returns: `{ ok: true }`

- Requires a user action. Prefills an empty composer for the user to review and send. Returns -32005 for a nonempty draft, active generation or unavailable AI.

```js
callHost("host.ai.open_with_prompt", { prompt: "Polish this note", note_path: "Inbox.md" });
```

#### `host.ai.status`

Query host AI availability, active protocol, sanitized model name, and multimodal, streaming, and tool capabilities.

Permission / preconditions: `ai:complete`

Params: none (`{}`)

Returns: `{ enabled: boolean; ready: boolean; streaming: boolean; protocol: "openai" \| "anthropic" \| ""; model: string; supports_images: boolean; supports_audio: boolean; supports_tools: boolean; supports_stream: boolean }`

- When unconfigured or not ready, capability flags are false and protocol/model are empty strings; check enabled && ready before calling host.ai.complete.
- model is a sanitized model ID without API Key or BaseURL; supports_audio is true only when ready on the OpenAI protocol.

```js
const st = callHost("host.ai.status", {});
```

### `host.clipboard.*`

#### `host.clipboard.read`

Read plain text, rich HTML, Markdown, or images on demand from the OS clipboard.

Permission / preconditions: `system:clipboard_read` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `formats` | `Array<"text" \| "html" \| "markdown" \| "image">` |  | Formats to read on demand; defaults to ["text"] when omitted or empty so large images are not pushed into the Wasm sandbox by default. |
| `include_html` | `boolean` |  | Convenience flag: merges "html" into the requested formats when true. |
| `include_image` | `boolean` |  | Convenience flag: merges "image" into the requested formats when true. |

Returns: `{ ok: true; text: string; available_formats: Array<"text" \| "html" \| "markdown" \| "image">; html?: string; markdown?: string; image_base64?: string; image_mime?: string; image_width?: number; image_height?: number; image_bytes?: number }`

- Must run inside a user-triggered plugin.action, plugin.command, or plugin.stage_action while Block has window focus (-32007 otherwise); calling with {} reads plain text only for full backward compatibility.
- Limits: text/markdown ≤ 512 KiB, html ≤ 2 MiB, raw image ≤ 10 MiB (-32002 on overflow or invalid UTF-8/image); requesting only ["image"] on an image-only clipboard returns text: "" with image fields.
- macOS reads public.png and public.tiff (transcoded to PNG), while Windows/Linux read PNG/JPEG/WebP/GIF; check clipboard_html and clipboard_image in host.system.capabilities.

```js
const { text, html, available_formats } = callHost("host.clipboard.read", { include_html: true });
```

#### `host.clipboard.write`

Write plain text, rich HTML (with automatic plain-text fallback), Markdown, or an image to the OS clipboard.

Permission / preconditions: `system:clipboard_write` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `text` | `string` |  | Plain UTF-8 text, at most 512 KiB, no NUL bytes. |
| `html` | `string` |  | Rich HTML markup, valid UTF-8, at most 2 MiB, no NUL bytes; when text is omitted, the host automatically extracts a clean plain-text fallback. |
| `markdown` | `string` |  | Markdown text, valid UTF-8, at most 512 KiB, no NUL bytes. |
| `image_base64` | `string` |  | Base64 image (mutually exclusive with image_path), ≤ 10 MiB decoded; supports PNG/JPEG/WebP/GIF and transcodes non-PNG images to PNG. |
| `image_path` | `string` |  | Local image path (mutually exclusive with image_base64), ≤ 10 MiB; notebook-relative paths also require notes:read, and authorized external absolute paths require system:fs. |
| `notebook_root` | `string` |  | Registered notebook absolute path paired with a notebook-relative image_path; defaults to the active notebook. |

Returns: `{ ok: true; formats: Array<"text" \| "html" \| "markdown" \| "image"> }`

- At least one of text, html, markdown, image_base64, or image_path is required; must run during an active user interaction while Block has focus (-32007 otherwise); legacy { text } calls remain 100% compatible.
- Raw JSON params are capped at 20 MiB; images are verified by magic bytes and full decode (blocking disguised scripts/HTML) and transcoded to PNG for cross-platform pasting; check clipboard_html and clipboard_image in host.system.capabilities.

```js
callHost("host.clipboard.write", { html: "<h1>Title</h1><p>Hello <b>Block</b></p>" });
```

### `host.commands.*`

#### `host.commands.execute`

Run one allowed command during a user action and wait for completion.

Permission / preconditions: `commands:execute` + foreground user action

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `command_id` | `string` | ✓ | Use an available command ID from host.commands.list. |
| `plugin_id` | `string` |  | Omit for a built-in. Use the listed plugin_id to call another plugin. |

Returns: `{ ok: true }`

- Cross-plugin calls receive only context.source = "plugin" and caller_plugin_id. No user gesture is delegated and the target cannot chain commands. The host does not forward arguments, paths, selections, result messages or clipboard actions.
- Target sensitive permissions must be a subset of the caller’s notes:read, notes:write, notes:path, editor:read, editor:write and commands:execute. Self, hidden and unavailable calls are rejected. A busy target returns -32006 without queuing. The cross-plugin deadline is 15 seconds or the caller’s remaining time, whichever is shorter.

```js
callHost("host.commands.execute", { command_id: "find" });
callHost("host.commands.execute", { plugin_id: "my-tool", command_id: "refresh" });
```

#### `host.commands.list`

List supported built-ins and visible commands explicitly shared by other plugins.

Permission / preconditions: `commands:execute`

Params: none (`{}`)

Returns: `{ commands: Array<{ plugin_id?: string; command_id: string; title: string; available: boolean; reason?: string }> }`

- Check host_commands. commands:execute requires consent. Registering menus via ui:commands grants no execution rights. Check reason if available is false. The host rechecks before running.
- Built-ins omit plugin_id. Supported IDs are toggle_sidebar, command_palette, find, zoom_in, zoom_out and zoom_reset. To share a command, set allow_plugin_calls: true on its contributes.commands entry. Hidden, disabled, private and own commands are omitted.

```js
const { commands } = callHost("host.commands.list", {});
```

### `host.crypto.*`

#### `host.crypto.decrypt`

Decrypt and authenticate AES-256-GCM ciphertext.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `algorithm` | `"aes-256-gcm"` |  | Only "aes-256-gcm" is supported (default if omitted). |
| `ciphertext_base64` | `string` | ✓ | Base64 ciphertext including the 16-byte GCM authentication tag. |
| `nonce_base64` | `string` | ✓ | Exact 12-byte Base64 nonce returned by host.crypto.encrypt. |
| `key_base64` | `string` |  | Exact 32-byte Base64 key; provide exactly one of key_base64 or password. |
| `password` | `string` |  | Non-empty password (requires salt_base64 and iterations); exclusive with key_base64. |
| `salt_base64` | `string` |  | Required with password: Base64 salt returned by host.crypto.encrypt. |
| `iterations` | `number` |  | Required with password: PBKDF2 iteration count (10000–600000). |
| `aad_text` | `string` |  | Optional UTF-8 AAD matching encryption (exclusive with aad_base64). |
| `aad_base64` | `string` |  | Optional Base64 AAD matching encryption (exclusive with aad_text). |

Returns: `{ plaintext_base64: string; plaintext_text?: string; is_utf8: boolean }`

- No permission required; any authentication mismatch returns -32004 (decryption failed: authentication failed); plaintext_text is included only when valid UTF-8.

```js
const dec = callHost("host.crypto.decrypt", { ciphertext_base64: enc.ciphertext_base64, nonce_base64: enc.nonce_base64, password: "pass", salt_base64: enc.salt_base64, iterations: enc.iterations });
```

#### `host.crypto.derive_key`

Derive a symmetric key with PBKDF2-SHA256 or HKDF-SHA256.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `algorithm` | `"pbkdf2-sha256" \| "hkdf-sha256"` | ✓ | Key derivation algorithm (case-insensitive). |
| `password` | `string` |  | Password string; provide exactly one of password, key_text, or key_base64. |
| `key_text` | `string` |  | UTF-8 input key; provide exactly one of password, key_text, or key_base64. |
| `key_base64` | `string` |  | Base64 input key; provide exactly one of password, key_text, or key_base64. |
| `salt_base64` | `string` |  | Optional Base64 salt; omitted generates a fresh 16-byte random salt. |
| `info_text` | `string` |  | Optional UTF-8 context info for hkdf-sha256 only (exclusive with info_base64). |
| `info_base64` | `string` |  | Optional Base64 context info for hkdf-sha256 only (exclusive with info_text). |
| `iterations` | `number` |  | Optional PBKDF2 iteration count (10000–600000, default 210000); invalid for hkdf-sha256. |
| `length` | `number` |  | Output key length in bytes (16–64, default 32). |

Returns: `{ algorithm: "pbkdf2-sha256" \| "hkdf-sha256"; key_base64: string; key_hex: string; salt_base64: string; iterations?: number; length: number }`

- No permission required; pbkdf2-sha256 rejects empty salts and returns iterations.

```js
const k = callHost("host.crypto.derive_key", { algorithm: "pbkdf2-sha256", password: "secret", length: 32 });
```

#### `host.crypto.encrypt`

Encrypt data with authenticated AES-256-GCM using a host-generated random nonce.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `algorithm` | `"aes-256-gcm"` |  | Only "aes-256-gcm" is supported (default if omitted). |
| `plaintext_text` | `string` |  | UTF-8 plaintext (<= 16 MiB); provide exactly one of plaintext_text or plaintext_base64. |
| `plaintext_base64` | `string` |  | Base64 plaintext (<= 16 MiB decoded); provide exactly one of plaintext_text or plaintext_base64. |
| `key_base64` | `string` |  | Exact 32-byte Base64 key; provide exactly one of key_base64 or password. |
| `password` | `string` |  | Non-empty password (host generates fresh 16-byte salt and derives via PBKDF2-SHA256); exclusive with key_base64. |
| `iterations` | `number` |  | Optional PBKDF2 iterations for password mode (10000–600000, default 210000). |
| `aad_text` | `string` |  | Optional UTF-8 additional authenticated data (<= 64 KiB, exclusive with aad_base64). |
| `aad_base64` | `string` |  | Optional Base64 additional authenticated data (<= 64 KiB, exclusive with aad_text). |

Returns: `{ algorithm: "aes-256-gcm"; ciphertext_base64: string; nonce_base64: string; kdf?: "pbkdf2-sha256"; salt_base64?: string; iterations?: number }`

- No permission required; rejects caller-supplied nonce/iv and always generates a fresh 12-byte random nonce on host; insecure ECB/CBC modes are forbidden.

```js
const enc = callHost("host.crypto.encrypt", { plaintext_text: "hello", password: "pass" });
```

#### `host.crypto.hash`

Compute SHA-1, SHA-256, SHA-512, or MD5 hash of text, Base64, or a granted file.

Permission / preconditions: None (`system:fs` when `file_path` is passed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `algorithm` | `"sha1" \| "sha256" \| "sha512" \| "md5"` | ✓ | Hash algorithm (case-insensitive). |
| `text` | `string` |  | UTF-8 text; provide exactly one of text, base64, or file_path. |
| `base64` | `string` |  | Base64 bytes; provide exactly one of text, base64, or file_path. |
| `file_path` | `string` |  | Host absolute path to a readable granted regular file (requires system:fs); one of the three inputs. |

Returns: `{ algorithm: "sha1" \| "sha256" \| "sha512" \| "md5"; hex: string; base64: string; size: number }`

- No permission needed for text or base64; file_path hashes on host without buffering in Wasm, but requires system:fs.

```js
const { hex } = callHost("host.crypto.hash", { algorithm: "sha256", text: "abc" });
```

#### `host.crypto.hmac`

Compute a SHA-1, SHA-256, or SHA-512 HMAC signature.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `algorithm` | `"sha1" \| "sha256" \| "sha512"` | ✓ | Does not support md5; case-insensitive. |
| `key_text` | `string` |  | UTF-8 key; provide exactly one of key_text or key_base64. |
| `key_base64` | `string` |  | Base64 key; provide exactly one of key_text or key_base64. |
| `data_text` | `string` |  | UTF-8 message; provide exactly one of data_text or data_base64. |
| `data_base64` | `string` |  | Base64 message; provide exactly one of data_text or data_base64. |

Returns: `{ algorithm: "sha1" \| "sha256" \| "sha512"; hex: string; base64: string }`

- No permission required; provide exactly one key encoding and one data encoding; md5 is unsupported.

```js
const { hex } = callHost("host.crypto.hmac", { algorithm: "sha256", key_text: k, data_text: msg });
```

#### `host.crypto.random_bytes`

Generate cryptographically secure random bytes using the host CSPRNG.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `length` | `number` | ✓ | Number of random bytes (1–4096). |

Returns: `{ base64: string; hex: string; length: number }`

- No permission required; backed by host crypto/rand for keys, salts, and tokens.

```js
const { base64: key } = callHost("host.crypto.random_bytes", { length: 32 });
```

#### `host.crypto.random_uuid`

Generate a random RFC 4122 version 4 UUID.

Permission / preconditions: None

Params: none (`{}`)

Returns: `{ uuid: string }`

- No permission required; returns a lowercase 36-character RFC 4122 v4 UUID.

```js
const { uuid } = callHost("host.crypto.random_uuid", {});
```

### `host.editor.*`

#### `host.editor.insert`

Insert native note blocks or edit the current source or table selection.

Permission / preconditions: `editor:write`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `text` | `string` | ✓ | Required string up to 4 MiB. Pass literal source, one cell value or a TSV matching the selected grid. |
| `expected_selection` | `string` |  | Pass the previous selection_token. Source and grid edits require a token. Slash and file context menus can supply the original token automatically. Stale targets return -32006. |
| `note` | `string` |  | Target note relative path; defaults to the note targeted by the running command. |
| `mode` | `"replace" \| "insert"` |  | "replace" (default) replaces selection; "insert" collapses to selection end and inserts. |

Returns: `{ ok: true }`

- Attempts to save after editing. Conflict returns -32006, invalid or changed target -32004, missing UI backend -32005.
- When a command targets a folder and note is omitted, it refuses to fall back to another tab (-32004).

```js
const sel = callHost("host.editor.selection", {});
if (sel.text && sel.selection_token) {
  callHost("host.editor.insert", { note: sel.note, text: "Updated", mode: "replace", expected_selection: sel.selection_token });
}
```

#### `host.editor.selection`

Read the active selection in a note, source editor or grid.

Permission / preconditions: `editor:read`

Params: none (`{}`)

Returns: `{ kind: 'markdown' \| 'source' \| 'table'; note: string; text: string; has_focus: boolean; selection_token: string; read_only?: boolean; row?: number; column?: number; sheet?: string }`

- Check file_editor. Source selections are literal text. Grids return one displayed value verbatim or multiple cells as TSV in view order. Active row and column use one-based file order. Workbooks also return sheet.
- Keep selection_token before asynchronous work and pass it as expected_selection to host.editor.insert. Preview only when missing.
- editor:read is a sensitive permission requiring manifest declaration; returns -32005 when no editor is available.

```js
const sel = callHost("host.editor.selection", {});
```

### `host.exec.*`

#### `host.exec.run`

Run an allowlisted executable without a shell and capture its output.

Permission / preconditions: `system:exec` + binary in `manifest.exec_allowlist`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `program` | `string` | ✓ | Bare executable name (no path separators), listed in manifest.exec_allowlist (case-sensitive). |
| `args` | `string[]` |  | Up to 256 arguments; must not contain NUL bytes. |
| `cwd` | `string` |  | Working directory absolute path within an authorized grant; defaults to plugin data_dir. |
| `env` | `Record<string, string>` |  | Only allows LANG/LC_*/TZ/TERM/NO_COLOR/CLICOLOR*/GIT_AUTHOR_*/GIT_COMMITTER_* and up to 16 safe GIT_CONFIG_* entries; forces GIT_TERMINAL_PROMPT=0. |
| `stdin` | `string` |  | UTF-8 text written to child stdin. |
| `timeout_ms` | `number` |  | Timeout in ms (>= 0); 0/omitted defaults to 30000, clamped to 120000. |
| `max_output_bytes` | `number` |  | Per-stream cap for stdout and stderr (>= 0); 0/omitted defaults to 1 MiB, clamped to 8 MiB. |

Returns: `{ exit_code: number; stdout: string; stderr: string; stdout_truncated: boolean; stderr_truncated: boolean; timed_out: boolean }`

- Non-zero exit codes and timeouts return normally (timed_out: true, exit_code: -1); -32005 only occurs on lookup/spawn failure.
- exec_allowlist forbids shells and script interpreters (sh, bash, zsh, cmd, powershell, python*, node, perl, ruby, osascript); child processes inherit only host PATH/HOME/LANG/LC_ALL plus allowlisted env overrides.

```js
const out = callHost("host.exec.run", { program: "git", args: ["status", "--short"], cwd: repoDir });
```

### `host.fs.*`

#### `host.fs.atomic_swap`

Swap two granted files in the same directory.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path_a` | `string` | ✓ | Host absolute path to the first file. |
| `path_b` | `string` | ✓ | Host absolute path to the second file (same directory as path_a, different path). |
| `expected_root` | `string` |  | Expected directory grant root; requires expected_root_identity when set. |
| `expected_root_identity` | `string` |  | Expected root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; atomic: boolean; path_a: string; path_b: string }`

- Uses native renameatx_np (macOS) / renameat2 (Linux) with atomic: true, falling back to a 3-step temp rename (atomic: false) when unsupported.

```js
callHost("host.fs.atomic_swap", { path_a: fileA, path_b: fileB });
```

#### `host.fs.copy`

Host-side streaming atomic copy of a regular file bypassing Wasm memory.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `from` | `string` | ✓ | Source absolute path to a regular non-symlink file in a readable grant. |
| `to` | `string` | ✓ | Destination absolute path in a writable directory grant (must differ from from). |
| `overwrite` | `boolean` |  | Overwrite an existing regular destination file (default false). |
| `mkdir_parents` | `boolean` |  | Create missing destination parent directories (default false). |
| `expected_root` | `string` |  | Expected destination directory grant root; requires expected_root_identity when set. |
| `expected_root_identity` | `string` |  | Expected destination root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; from: string; to: string; size: number }`

- Supports regular non-symlink files only (not directories); writes via temp file and atomic rename.

```js
callHost("host.fs.copy", { from: srcPath, to: dstPath, overwrite: true });
```

#### `host.fs.create_asset_url`

Mint a plugin-scoped same-origin Range stream URL for zero-copy WebView loading.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path to a readable granted regular non-symlink file. |
| `mime_type` | `string` |  | Custom Content-Type (≤ 128 chars, no CR/LF/NUL); inferred from extension if omitted. |

Returns: `{ ok: true; url: string; path: string; name: string; size: number; mime_type: string }`

- Returns `/__asset/<token>/<escaped-name>` with HTTP Range support (no Content-Disposition: attachment); capped at 256 tokens per plugin (FIFO) and revoked on stop/unload.
- Protected host files in data_dir are blocked (-32001); returns -32005 if asset streaming is unavailable.

```js
const { url } = callHost("host.fs.create_asset_url", { path: pdfAbsPath });
```

#### `host.fs.delete`

Delete a file or directory within an authorized writable scope.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path to delete (cannot delete an authorized root itself). |
| `recursive` | `boolean` |  | Recursively delete non-empty directories if true (default false). |
| `expected_root` | `string` |  | Expected directory grant root; requires expected_root_identity when set. |
| `expected_root_identity` | `string` |  | Expected root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; path: string }`

- Prefer host.fs.delete_data inside data_dir; grant roots and protected host files cannot be deleted (-32001).

```js
callHost("host.fs.delete", { path: tmpFile });
```

#### `host.fs.delete_data`

Safely delete files or directories strictly under plugin data_dir without following symlinks.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path inside plugin data_dir (no .., cannot be data_dir itself). |
| `recursive` | `boolean` |  | Recursively delete subdirectories (max depth 64, default false). |

Returns: `{ ok: true; deleted: boolean; path: string }`

- Traverses the startup data_dir os.Root handle, rejecting symlinks/junctions (-32004) and protected host files (-32001).
- Returns { ok: true, deleted: false, path } idempotently when absent.

```js
callHost("host.fs.delete_data", { path: cacheDir, recursive: true });
```

#### `host.fs.list`

List files and subdirectories in a granted directory with recursion and cursor pagination.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path to a granted directory (-32602 for file grants). |
| `recursive` | `boolean` |  | Walk subdirectories recursively (defaults to false). |
| `cursor` | `string` |  | Pagination cursor: previous next_cursor index or starting path. |
| `limit` | `number` |  | Page size (>= 0); 0 or omitted returns all entries. |

Returns: `{ path: string; entries: Array<{ exists: true; path: string; name: string; is_dir: boolean; is_regular: boolean; is_symlink: boolean; size: number; mod_time: string; mod_time_ms: number; is_icloud_placeholder: boolean; rel_path?: string }>; total: number; truncated: boolean; has_more: boolean; next_cursor: string }`

- Sorted ascending by path; recursive: true adds slash-separated rel_path to each entry.
- Unlike host.notes.list, this includes dot-prefixed entries (such as .git) and symlinks (is_symlink: true); filter them when scanning notebooks.

```js
const page = callHost("host.fs.list", { path: dir, recursive: true, limit: 200 });
```

#### `host.fs.list_grants`

List granted filesystem paths, data_dir, downloads_dir, and accessible notebooks.

Permission / preconditions: `system:fs` (notebooks also need `notes:read`/`notes:write`)

Params: none (`{}`)

Returns: `{ grants: Array<{ path: string; is_dir: boolean; source?: string; granted_at?: string; read_only?: boolean; strict?: boolean }>; data_dir: string; downloads_dir: string; notebooks: Array<{ path: string; writable: boolean }> }`

- notebooks is populated only when holding notes:read or notes:write (writable is true with notes:write).

```js
const g = callHost("host.fs.list_grants", {});
```

#### `host.fs.mkdir`

Create a directory inside a writable directory grant.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path of the directory to create. |
| `recursive` | `boolean` |  | Create missing parent directories if true (default false). |
| `parents` | `boolean` |  | Alias for recursive (creates parents if either is true). |

Returns: `{ ok: true; path: string }`

- Returns -32602 on single-file grants; returns { ok: true, path } idempotently if path is the grant root.

```js
callHost("host.fs.mkdir", { path: exportDir, recursive: true });
```

#### `host.fs.read`

Read an authorized regular file as UTF-8 or Base64 with optional offset/length chunking.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path to a readable granted regular file. |
| `encoding` | `"utf8" \| "base64"` |  | Defaults to "utf8"; pass "base64" for binary files. |
| `max_bytes` | `number` |  | Size guard (>= 0); errors -32004 if file exceeds this without offset/length. |
| `offset` | `number` |  | Start byte offset (>= 0). |
| `length` | `number` |  | Chunk length in bytes (>= 0). |

Returns: `{ path: string; encoding: "utf8"; content: string; size: number; offset: number; total_size: number; eof: boolean } \| { path: string; encoding: "base64"; content_base64: string; size: number; offset: number; total_size: number; eof: boolean }`

- Single-RPC payload limits are 96 MiB (UTF-8) and 72 MiB (Base64); chunk with offset/length or use host.fs.create_asset_url for large files.
- Returns -32004 if encoding is "utf8" and bytes are not valid UTF-8.

```js
const chunk = callHost("host.fs.read", { path: absPath, encoding: "base64", offset: 0, length: 65536 });
```

#### `host.fs.rename`

Rename or move a file or directory within writable directory grants.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `from` | `string` | ✓ | Source absolute path inside a writable directory grant (not the root itself). |
| `to` | `string` | ✓ | Destination absolute path inside a writable directory grant (not the root itself). |
| `overwrite` | `boolean` |  | Overwrite existing destination (default false; returns -32004 if it exists). |
| `mkdir_parents` | `boolean` |  | Create missing destination parent directories (default false). |
| `expected_root` | `string` |  | Expected destination directory grant root; requires expected_root_identity when set. |
| `expected_root_identity` | `string` |  | Expected destination root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; from: string; to: string }`

- Both paths must be inside directory grants (-32602 for file grants); cross-root moves only support regular non-symlink files (copy + remove).
- Renaming Markdown notes inside a notebook directly bypasses dirty-editor guards, backlink updates, and open-tab tracking; use host.notes.rename instead.

```js
callHost("host.fs.rename", { from: oldPath, to: newPath, overwrite: true });
```

#### `host.fs.save_download`

Save text, Base64, or a granted file to downloads_dir with automatic deduplication.

Permission / preconditions: `system:fs` (`reveal: true` also requires `system:open`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `filename` | `string` |  | Relative filename/subpath under downloads_dir (≤ 512 bytes, no \, :, ., .., or dot-segments); filename or name required. |
| `name` | `string` |  | Alias for filename (used only when filename is empty). |
| `content` | `string` |  | UTF-8 text; provide exactly one of content, content_base64, or from_path. |
| `content_base64` | `string` |  | Base64 data; provide exactly one of content, content_base64, or from_path. |
| `from_path` | `string` |  | Host absolute path to a readable granted regular file (host-side copy); one of the three sources. |
| `reveal` | `boolean` |  | Reveal saved file in file manager (true also requires system:open permission). |

Returns: `{ ok: true; path: string; name: string; size: number; revealed: boolean }`

- Appends " 2", " 3"... on collision (up to 9999 attempts) without overwriting; from_path streams on host bypassing Wasm.
- Passing reveal: true without system:open returns -32001; revealed is false if unfocused or non-interactive.

```js
callHost("host.fs.save_download", { filename: "summary.md", content: md, reveal: true });
```

#### `host.fs.stat`

Inspect metadata, root_identity, and iCloud placeholder status of a granted path.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path within authorized scope. |
| `lstat` | `boolean` |  | Set true to inspect the symlink itself without following (defaults to false). |

Returns: `{ exists: false; path: string } \| { exists: true; path: string; name: string; is_dir: boolean; is_regular: boolean; is_symlink: boolean; size: number; mod_time: string; mod_time_ms: number; is_icloud_placeholder: boolean; root_identity?: string }`

- Missing targets return { exists: false, path } without error; directories also include root_identity ("dev:ino").

```js
const st = callHost("host.fs.stat", { path: absPath });
```

#### `host.fs.write`

Write UTF-8 or Base64 data to a granted path with atomic, offset, or append modes.

Permission / preconditions: `system:fs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path inside a writable grant (cannot overwrite the grant root itself). |
| `content` | `string` |  | UTF-8 text; provide exactly one of content or content_base64. |
| `content_base64` | `string` |  | Base64 data; provide exactly one of content or content_base64. |
| `atomic` | `boolean` |  | Atomic write via temp file (dir grants only, default false); cannot combine with append or offset. |
| `append` | `boolean` |  | Append to end (default false); cannot combine with offset or atomic. |
| `offset` | `number` |  | Write at byte offset (>= 0); cannot combine with append or atomic. |
| `mkdir_parents` | `boolean` |  | Create missing parent directories (dir grants only, default false). |
| `expected_root` | `string` |  | Expected directory grant root; requires expected_root_identity when set. |
| `expected_root_identity` | `string` |  | Expected root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; path: string; size: number; total_size: number }`

- Protected host files in data_dir (granted-paths.json, scheduler.json, state.json) cannot be modified (-32001).

```js
callHost("host.fs.write", { path: outPath, content: "hello\n", append: true, mkdir_parents: true });
```

### `host.http.*`

#### `host.http.request`

Send an HTTP(S) request via the host with optional file streaming.

Permission / preconditions: `network` (`network_domains`; file I/O also needs `system:fs`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `url` | `string` | ✓ | http/https URL; must match manifest.network_domains when set (-32001). |
| `method` | `"GET" \| "POST" \| "PUT" \| "DELETE" \| "HEAD" \| "PATCH" \| "OPTIONS" \| "PROPFIND" \| "MKCOL" \| "MOVE" \| "COPY"` |  | Defaults to "GET". |
| `headers` | `Record<string, string>` |  | No CR/LF/NUL allowed; custom Host headers are silently ignored. |
| `body` | `string` |  | UTF-8 body; at most one of body, body_base64, or body_file_path. |
| `body_base64` | `string` |  | Base64 body; at most one of body, body_base64, or body_file_path. |
| `body_file_path` | `string` |  | Host absolute path to stream as body (also requires system:fs); mutually exclusive with body/body_base64. |
| `save_to_path` | `string` |  | Host absolute path to stream response directly to disk (also requires system:fs). |
| `mkdir_parents` | `boolean` |  | Create missing parent directories for save_to_path (default false). |
| `response_encoding` | `"utf8" \| "base64" \| "none"` |  | Defaults to "none" when save_to_path is set, otherwise "utf8". |
| `timeout_ms` | `number` |  | Timeout in ms (>= 0); 0/omitted defaults to 30000, clamped to 120000. |
| `max_response_bytes` | `number` |  | Max response bytes (>= 0); 0/omitted defaults to 16 MiB, clamped to 64 MiB. |

Returns: `{ status: number; headers: Record<string, string>; bytes: number; final_url: string; body?: string; body_base64?: string; saved_path?: string }`

- Follows up to 9 redirects (10th fails), stripping Authorization/Proxy-Authorization/Cookie cross-origin; non-2xx returns normally with lowercased header keys; buffers full responses with no SSE streaming (pass stream: false to local models).
- SSRF guards always block unspecified/link-local IPs; with network_domains set, external hostnames resolving to private or loopback IPs are blocked, while explicitly listed localhost / *.localhost and literal IPs (e.g. 127.0.0.1:11434) are allowed for local or LAN services; body_file_path and save_to_path also require system:fs.

```js
const r = callHost("host.http.request", { method: "GET", url: "https://api.example.com/v1/items" });
```

### `host.log.*`

#### `host.log`

Append structured diagnostic log entries to the host logs/block.log.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `entries` | `Array<{ level?: "info" \| "warn" \| "warning" \| "error"; event?: string; notebook_root?: string; path?: string; protocol?: string; detail?: string }>` | ✓ | At most 200 entries per call (extras truncated); each field is flattened to one line and capped at 400 bytes. |

Returns: `{ ok: true }`

- Never log note contents, passwords, or tokens.
- Unknown or omitted level defaults to info; notebook-relative path is resolved to an absolute path for host masking.

```js
callHost("host.log", { entries: [{ level: "info", event: "sync.done", detail: "3 files" }] });
```

### `host.menubar.*`

#### `host.menubar.set`

Update a system menu bar item's title, tooltip, and dynamic menu entries.

Permission / preconditions: `ui:menubar` (default-allowed) + `contributes.menubar_items`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.menubar_items. |
| `title` | `string` |  | Short text next to the icon, at most 16 chars without Emoji; "" clears. |
| `tooltip` | `string` |  | Hover tooltip, at most 200 chars; "" restores the manifest default. |
| `menu` | `Array<{ id?: string; title?: string; subtitle?: string; command?: string; payload?: string; disabled?: boolean; separator?: boolean }>` |  | At most 20 entries shown below static menu items; non-separator entries require title (≤ 60 chars), subtitle ≤ 80 chars, UTF-8 string payload ≤ 4096 bytes, and a declared command (omitting command disables the row); separators use { separator: true }. |
| `clear_menu` | `boolean` |  | Clears all dynamic menu entries when true (takes precedence over menu). |

Returns: `{ ok: true }`

- ui:menubar is default-allowed (no manifest permission needed), but id must be declared in contributes.menubar_items.
- In-memory only (resets on restart or reload); raw params capped at 512 KiB; subtitle, payload, and disabled exist only on dynamic entries pushed here.
- Drag-and-drop onto menu bar icons (menubar_drop) is macOS-only.

```js
callHost("host.menubar.set", { id: "quick", title: "3", menu: [{ id: "m1", title: "Recent upload", subtitle: "2m ago", command: "open_item", payload: "abc" }] });
```

### `host.mindmap.*`

#### `host.mindmap.layout`

Change the active sheet layout, record an undo step and return a fresh snapshot.

Permission / preconditions: `editor:read` + `editor:write` + foreground user action

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `expected_selection` | `string` | ✓ | Pass selection_token from the last mind map call. Read again if the session, revision, map, sheet or selection changes. |
| `layout` | `"both" \| "right" \| "left" \| "timeline" \| "org"` | ✓ |  |

Returns: `{ note: string; block: number; sheet: number; layout: "both" \| "right" \| "left" \| "timeline" \| "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

- Updates mind map metadata in Markdown. Drafts stay in the editor. Existing files are saved on change. Read-only, editing and locked canvases reject writes. Re-read after a stale selection or save conflict (-32006).

```js
const map = callHost("host.mindmap.selection", {});
callHost("host.mindmap.layout", { expected_selection: map.selection_token, layout: "org" });
```

#### `host.mindmap.select`

Update the active canvas selection and return a fresh snapshot without changing the file.

Permission / preconditions: `editor:read` + `editor:write` + foreground user action

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `expected_selection` | `string` | ✓ | Pass selection_token from the last mind map call. Read again if the session, revision, map, sheet or selection changes. |
| `node_ids` | `number[]` | ✓ | First ID is primary. Pass [] to clear. Every ID must be visible and unique or the entire request fails. |

Returns: `{ note: string; block: number; sheet: number; layout: "both" \| "right" \| "left" \| "timeline" \| "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

```js
const map = callHost("host.mindmap.selection", {});
callHost("host.mindmap.select", { expected_selection: map.selection_token, node_ids: [map.nodes[0].id] });
```

#### `host.mindmap.selection`

Read the selection and layout of the active inline or fullscreen mind map canvas.

Permission / preconditions: `editor:read` (+ `notes:read` for unselected titles)

Params: none (`{}`)

Returns: `{ note: string; block: number; sheet: number; layout: "both" \| "right" \| "left" \| "timeline" \| "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

- Check mindmap_selection. block and sheet are one-based. nodes lists unfolded visible nodes in document order, with parent_id 0 for central topics. Only selected titles include text unless notes:read also allows other visible titles in a notebook.
- The first selected_ids entry is primary. An empty array means no selection. IDs belong to this canvas snapshot only. No active canvas, source view or outline view returns -32005.

```js
const map = callHost("host.mindmap.selection", {});
```

### `host.notebooks.*`

#### `host.notebooks.data_dir`

Resolve or create a per-notebook data directory under plugin data_dir.

Permission / preconditions: `notes:read`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Notebook ID (highest priority among the 5 selector aliases). |
| `notebook_id` | `string` |  | Alias for id (2nd priority). |
| `path` | `string` |  | Registered notebook absolute path (3rd priority). |
| `notebook_root` | `string` |  | Alias for path (4th priority). |
| `notebook` | `string` |  | Notebook ID or path alias (5th priority). |

Returns: `{ id: string; path: string; previous_paths: string[]; identity_verified: boolean; root_identity?: string }`

- Omitting all selectors targets the active notebook; returns -32003 if none is active or the selector is unregistered.
- Creates and returns `<data_dir>/notebooks/<id>` automatically.

```js
const { path: nbDataDir } = callHost("host.notebooks.data_dir", {});
```

#### `host.notebooks.list`

List known notebooks with IDs, paths, root identities, and active state.

Permission / preconditions: `notes:read`

Params: none (`{}`)

Returns: `{ notebooks: Array<{ id: string; path: string; name: string; active: boolean; previous_paths: string[]; identity_verified: boolean; root_identity?: string }> }`

- root_identity ("dev:ino", omitted if unavailable) can be passed as expected_root_identity to write/trash calls.

```js
const { notebooks } = callHost("host.notebooks.list", {});
```

### `host.notes.*`

#### `host.notes.active`

Get the active tab's notebook-relative note path.

Permission / preconditions: `notes:read`

Params: none (`{}`)

Returns: `{ path: string }`

- Returns "" when no note is currently active.

```js
const { path } = callHost("host.notes.active", {});
```

#### `host.notes.list`

List visible Markdown notes inside a registered notebook.

Permission / preconditions: `notes:read`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Registered notebook root absolute path; defaults to current notebook. |

Returns: `{ notes: Array<{ path: string; size: number; mod_time: string }> }`

- Skips dot-prefixed entries and non-regular files; mod_time is RFC3339 UTC; unregistered notebook_root returns -32003.

```js
const { notes } = callHost("host.notes.list", {});
```

#### `host.notes.open`

Open a Markdown note inside the desktop editor.

Permission / preconditions: `notes:read` (`-32005` headless)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Notebook root; defaults to the current notebook. |
| `path` | `string` | ✓ | Existing visible Markdown path relative to the notebook root. |

Returns: `{ ok: true; path: string }`

- Only supports existing regular Markdown files up to 16 MiB; returns -32005 in headless mode.

```js
callHost("host.notes.open", { path: "welcome.md" });
```

#### `host.notes.read`

Read a Markdown note's content and revision.

Permission / preconditions: `notes:read`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Notebook root; defaults to the current notebook. |
| `path` | `string` | ✓ | Visible Markdown path relative to the notebook root. |

Returns: `{ path: string; content: string; revision: string }`

- revision is the 64-hex SHA-256 of the content; pass it to host.notes.write to avoid overwriting concurrent edits.
- Supports valid UTF-8 Markdown files up to 16 MiB; rejects :, .., dot-prefixed segments, and symlinks.

```js
const { content } = callHost("host.notes.read", { path: "Inbox.md" });
```

#### `host.notes.rename`

Safely rename or move a Markdown note within a notebook, updating backlinks, attached assets, and open tabs.

Permission / preconditions: `notes:write`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Notebook root; defaults to the current notebook. |
| `from_path` | `string` | ✓ | Source visible Markdown path relative to the notebook root. |
| `to_path` | `string` | ✓ | Destination visible Markdown path relative to the notebook root. |
| `expected_revision` | `string` |  | Optional source note SHA-256 digest; returns -32006 on mismatch. |
| `expected_root_identity` | `string` |  | Expected notebook root "dev:ino" identity (-32008 on mismatch). |
| `update_backlinks` | `boolean` |  | Scan the notebook and rewrite Markdown, HTML, and wikilink backlinks to the moved note (default true). |
| `relocate_assets` | `boolean` |  | Relocate local static assets and update relative links on cross-directory moves (default true). |
| `mkdir_parents` | `boolean` |  | Create missing destination parent directories automatically (default false). |

Returns: `{ ok: true; changed: boolean; from_path: string; to_path: string; updated_backlinks: string[]; skipped_dirty_backlinks: string[]; relocated_assets: number }`

- Returns changed: false idempotently when from_path equals to_path; case-only renames (e.g. foo.md -> Foo.md) succeed safely on case-insensitive filesystems.
- Returns -32006 if another file exists at to_path, the source note has unsaved editor edits, or expected_revision mismatches; never overwrites another note.
- Backlink rewriting skips fenced/inline code, HTML comments, and ambiguous bare wikilinks; dirty referencing notes are left untouched and listed in skipped_dirty_backlinks.
- Emits note.deleted, note.saved, and note.renamed to other events:note_saved plugins (the caller does not receive its own echo).

```js
callHost("host.notes.rename", { from_path: "Inbox.md", to_path: "archive/Inbox.md", mkdir_parents: true });
```

#### `host.notes.trash`

Move a regular notebook file to Trash without confirmation using expected_revision.

Permission / preconditions: `notes:write`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Notebook root; defaults to the current notebook. |
| `path` | `string` | ✓ | Visible regular file path relative to notebook root (supports attachments too). |
| `expected_revision` | `string` | ✓ | Required non-empty SHA-256 digest; returns -32006 on mismatch. |
| `expected_root_identity` | `string` |  | Expected notebook root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; trashed: boolean }`

- Returns { ok: true, trashed: false } idempotently if missing; target file size is capped at 16 MiB for revision hashing.

```js
callHost("host.notes.trash", { path: doc.path, expected_revision: doc.revision });
```

#### `host.notes.write`

Create or update a Markdown note in a notebook.

Permission / preconditions: `notes:write`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Notebook root; defaults to the current notebook. |
| `path` | `string` | ✓ | Visible Markdown path relative to the notebook root. |
| `content` | `string` | ✓ | Required valid UTF-8 string, max 16 MiB; pass "" to clear (cannot omit or pass null). |
| `expected_revision` | `string` |  | Checks the SHA-256 revision when content would change. Pass "" for creation only. Mismatches return -32006. |
| `expected_root_identity` | `string` |  | Expected notebook root "dev:ino" identity (-32008 on mismatch). |

Returns: `{ ok: true; changed: boolean }`

- Identical content can return changed: false before expected_revision is checked. Record an edit or creation for undo only on changed: true.
- Does not return a new revision; re-read with host.notes.read before chained writes.
- Returns -32006 on dirty editor or revision conflict, and -32004 if size > 16 MiB or symlinks are encountered.

```js
callHost("host.notes.write", { path: doc.path, content: next, expected_revision: doc.revision });
```

### `host.perf.*`

#### `host.perf.snapshot`

Read a snapshot of host CPU, RSS memory, and 7 disk usage categories.

Permission / preconditions: `notes:read` (check `host_perf`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `refresh_disk` | `boolean` |  | Rescan disk usage when true; defaults to false (cached). |

Returns: `{ cpu_percent: number; rss_bytes: number; total_bytes: number; last_scan: string; scan_error?: string; categories: Array<{ id: string; label: string; detail: string; bytes: number; file_count?: number; entries?: Array<{ name: string; path?: string; bytes: number; count?: number }> }> }`

- Check host_perf in ui_capabilities before calling; unavailable in headless CLI (-32005).
- categories covers 7 buckets: notes, assets, history, recovery, ai_sessions, logs, and config.

```js
const snap = callHost("host.perf.snapshot", { refresh_disk: false });
```

### `host.scheduler.*`

#### `host.scheduler.list`

List all registered scheduled jobs for this plugin.

Permission / preconditions: `events:system`

Params: none (`{}`)

Returns: `{ jobs: Array<{ id: string; interval_sec: number; event: string; require_network?: boolean; run_on_wake?: boolean; run_on_network_restore?: boolean; run_on_focus?: boolean; registered_at?: string; last_run_at?: string }> }`

- Returns { jobs: [] } when no jobs are registered.

```js
const { jobs } = callHost("host.scheduler.list", {});
```

#### `host.scheduler.register`

Register or update a periodic, wake, network-restore, or focus background job.

Permission / preconditions: `events:system`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Matches ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$; updates existing ID; max 32 jobs per plugin. |
| `interval_sec` | `number` |  | Interval in seconds, clamped to 60..86400 (omitted or < 60 becomes 60). |
| `event` | `string` |  | Event name sent to plugin.event (same regex as id); defaults to "scheduler.tick". |
| `require_network` | `boolean` |  | When true, interval/wake/focus triggers run only while online. |
| `run_on_wake` | `boolean` |  | Fire on OS wake from sleep (trigger: "wake"). |
| `run_on_network_restore` | `boolean` |  | Fire when network connectivity returns (trigger: "network"). |
| `run_on_focus` | `boolean` |  | Fire when Block regains window focus (trigger: "focus"). |

Returns: `{ ok: true; id: string }`

- Block checks roughly once a minute while running. Jobs stop on exit and may be delayed during sleep. Reconcile the last successful run on resume. Callback: plugin.event({ event, job_id, trigger, timestamp, online }).
- Persisted in data_dir/scheduler.json (256 KiB cap) and cleared when the plugin is disabled or uninstalled.

```js
callHost("host.scheduler.register", { id: "sync", interval_sec: 900, require_network: true });
```

#### `host.scheduler.unregister`

Unregister a scheduled background job.

Permission / preconditions: `events:system`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Job ID matching ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$. |

Returns: `{ ok: true }`

- Returns { ok: true } idempotently even if the job is absent.

```js
callHost("host.scheduler.unregister", { id: "sync" });
```

### `host.secrets.*`

#### `host.secrets.delete`

Delete a plugin-isolated credential from the OS keychain.

Permission / preconditions: `system:secrets`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | Must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$. |

Returns: `{ ok: true }`

- Isolated by data directory, plugin ID, and provenance; global concurrency is 1 with a 30s timeout (-32006 when busy).

#### `host.secrets.get`

Read a plugin-isolated credential from the OS keychain.

Permission / preconditions: `system:secrets`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | Must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$. |

Returns: `{ ok: true; found: boolean; value?: string }`

- Isolated by data directory, plugin ID, and provenance; value is omitted when found is false; global concurrency is 1 (30s timeout, -32006 when busy).

```js
const { found, value } = callHost("host.secrets.get", { key: "api_token" });
```

#### `host.secrets.set`

Store or update a plugin-isolated credential in the OS keychain.

Permission / preconditions: `system:secrets`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | Must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$. |
| `value` | `string` | ✓ | 1–1536 bytes, no NUL bytes. |

Returns: `{ ok: true }`

- Uses OS credential storage (macOS Keychain, Windows Credential Manager, Linux Secret Service); global concurrency is 1 (30s timeout, -32006 when busy).

```js
callHost("host.secrets.set", { key: "api_token", value: token });
```

### `host.sidebar.*`

#### `host.sidebar.get_badges`

Read file tree trailing badges written by this plugin.

Permission / preconditions: `ui:sidebar` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `badge_id` | `string` |  | Badge id from contributes.file_badges; optional when only one is declared. |
| `notebook_root` | `string` |  | Registered notebook absolute path; defaults to the active notebook. |

Returns: `{ entries: Record<string, { text?: string; tooltip?: string; tone?: string }> }`

- ui:sidebar is default-allowed; omitting badge_id when multiple file_badges are declared returns an empty entries map.

#### `host.sidebar.get_file_icons`

Read custom file, folder, and notebook icon mappings and preferences.

Permission / preconditions: `ui:sidebar` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Registered notebook absolute path; defaults to the active notebook. |

Returns: `{ entries: Record<string, { icon: string; tint?: string }>; recent: string[]; notebook_root: string; prefs: { picker: boolean; sync_tabs: boolean; context_menu: boolean } }`

- ui:sidebar is default-allowed; key "." stores the notebook's own icon and recent holds at most 6 icon IDs.

#### `host.sidebar.get_ignored_dirs`

Read this plugin's runtime ignored directory names.

Permission / preconditions: `ui:sidebar` (default-allowed; check `sidebar_ignored_dirs`)

Params: none (`{}`)

Returns: `{ dirs: string[] }`

- ui:sidebar is default-allowed; check sidebar_ignored_dirs in ui_capabilities before calling.
- Returns only runtime names set via host.sidebar.set_ignored_dirs, excluding static contributes.ignored_dirs.

#### `host.sidebar.set_badges`

Set, patch, or clear trailing file tree badges for notes.

Permission / preconditions: `ui:sidebar` (default-allowed) + `contributes.file_badges`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `badge_id` | `string` |  | Badge id from contributes.file_badges; optional when only one is declared. |
| `notebook_root` | `string` |  | Registered notebook absolute path; defaults to the active notebook. |
| `clear` | `boolean` |  | Clears all badges for this notebook and badge_id when true. |
| `patch` | `boolean` |  | Merges into existing badges when true (null deletes a path); defaults to false (full replace). |
| `entries` | `Record<string, { text?: string; tooltip?: string; tone?: "accent" \| "success" \| "warning" \| "warn" \| "danger" \| "error" } \| null>` |  | Notebook-relative slash paths, at most 512 entries; text ≤ 4 chars and tooltip ≤ 120 chars, both without Emoji. |

Returns: `{ ok: true; count: number }`

- ui:sidebar is default-allowed, but badge_id must be declared in contributes.file_badges; declaring alone renders nothing.
- Persisted across restarts; each sidebar row shows at most 2 badges.

```js
callHost("host.sidebar.set_badges", { patch: true, entries: { "Inbox.md": { text: "NEW", tone: "accent" } } });
```

#### `host.sidebar.set_file_icons`

Update or clear custom file, folder, and notebook icons and preferences.

Permission / preconditions: `ui:sidebar` (default-allowed) + `contributes.file_icons`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `notebook_root` | `string` |  | Registered notebook absolute path; defaults to the active notebook. |
| `clear` | `boolean` |  | Clears all icon entries for this notebook when true. |
| `clear_all` | `boolean` |  | Clears icon entries and recent list across all notebooks when true (overrides clear/patch/entries). |
| `patch` | `boolean` |  | Merges changes when true (null or empty icon deletes); defaults to false (full replace). |
| `entries` | `Record<string, { icon: string; tint?: "none" \| "blue" \| "teal" \| "green" \| "amber" \| "red" \| "purple" } \| null>` |  | Notebook-relative slash paths or "." for the notebook itself, at most 2048 per notebook; icon must exist in the declared pack. |
| `prefs` | `{ picker?: boolean; sync_tabs?: boolean; context_menu?: boolean }` |  | Updates picker, tab sync, and context menu preferences. |

Returns: `{ ok: true; count: number; prefs: { picker: boolean; sync_tabs: boolean; context_menu: boolean } }`

- ui:sidebar is default-allowed, but an icon pack must be declared in contributes.file_icons.
- Persisted across restarts; count is the total cleared count when clear_all is true, otherwise the current notebook's entry count.

#### `host.sidebar.set_ignored_dirs`

Replace or clear this plugin's runtime ignored directory names.

Permission / preconditions: `ui:sidebar` (default-allowed; check `sidebar_ignored_dirs`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `dirs` | `string[]` | ✓ | At most 32 single directory names (1–128 bytes each, no ., .., /, \, or NUL); pass [] to clear. |

Returns: `{ ok: true }`

- ui:sidebar is default-allowed; check sidebar_ignored_dirs in ui_capabilities before calling.
- In-memory only; cleared on plugin disable, reload, or app restart.

```js
callHost("host.sidebar.set_ignored_dirs", { dirs: [".generated"] });
```

### `host.stage.*`

#### `host.stage.close`

Close this plugin's currently open WebView stage.

Permission / preconditions: `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Stage id to close; omit to close whichever stage of this plugin is open. |

Returns: `{ ok: true; closed: boolean }`

- Accepts any of ui:appearance, ui:commands, or ui:panels (all default-allowed, no manifest declaration needed).
- Succeeds with closed: false when no matching stage is open.

#### `host.stage.emit`

Push an event payload to an open stage WebView.

Permission / preconditions: `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed) + `contributes.stages`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Stage id from contributes.stages; optional if only one is declared, required otherwise. |
| `event` | `string` | ✓ | Non-empty event name, at most 128 bytes, no newline or NUL. |
| `payload` | `unknown` |  | Any valid JSON payload, up to 16 MiB serialized. |

Returns: `{ ok: true }`

- Accepts ui:appearance, ui:commands, or ui:panels (all default-allowed), and requires a stage declared in contributes.stages.
- Ignored silently with { ok: true } if the stage is not currently open.

```js
callHost("host.stage.emit", { event: "sync.updated", payload: { count: 5 } });
```

#### `host.stage.open`

Open an offline block-plugin:// WebView stage with optional initial state.

Permission / preconditions: `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed) + `contributes.stages`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Stage id from contributes.stages; optional if only one is declared, required otherwise. |
| `route` | `string` |  | Initial route string, at most 256 bytes, no newline or NUL. |
| `room` | `string` |  | Legacy alias for route, used only when route is omitted. |
| `state` | `unknown` |  | Any valid JSON initial state, up to 16 MiB serialized. |

Returns: `{ ok: true; open: true; stage: { plugin_id: string; plugin_root: string; stage_id: string; title?: string; entry: string; entry_path: string; full_window: boolean; route?: string; state?: unknown } }`

- Accepts ui:appearance, ui:commands, or ui:panels (all default-allowed), and requires contributes.stages with an entry under web/.
- Idle sandbox eviction is paused while a stage is open; call host.stage.close when done.

```js
callHost("host.stage.open", { id: "board", route: "/home", state: { filter: "all" } });
```

#### `host.stage.state`

Query open status, route, and state of this plugin's stage.

Permission / preconditions: `ui:appearance`/`ui:commands`/`ui:panels` (default-allowed)

Params: none (`{}`)

Returns: `{ open: false } \| { open: true; stage_id: string; route: string; state?: unknown }`

- Accepts any of ui:appearance, ui:commands, or ui:panels (all default-allowed, no manifest declaration needed).
- Only reports stages opened by this plugin.

### `host.status.*`

#### `host.status.set`

Update a bottom status bar item's text, tooltip, and icon.

Permission / preconditions: `ui:status` (default-allowed) + `contributes.status_items`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.status_items. |
| `text` | `string` |  | Status text, at most 40 chars without Emoji; "" clears. |
| `tooltip` | `string` |  | Hover tooltip, at most 200 chars. |
| `icon` | `DuoIconSpec` |  | Custom two-tone icon (lower precedence than clear_icon). |
| `show_plugin_icon` | `boolean` |  | Shows the plugin icon when true and neither icon nor clear_icon is set. |
| `clear_icon` | `boolean` |  | Clears the icon when true (highest precedence). |

Returns: `{ ok: true }`

- ui:status is default-allowed, but id must be declared in contributes.status_items.
- In-memory and cleared on notebook switch; text and tooltip are replaced every call, while the previous icon is kept if icon fields are omitted.

```js
callHost("host.status.set", { id: "sync", text: "Synced", tooltip: "Last synced 10:20" });
```

### `host.storage.*`

#### `host.storage.get`

Read one key or the entire private persistent storage map.

Permission / preconditions: `storage` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` |  | Key name; omit or pass "" to return all stored entries. |

Returns: `{ value: unknown; found: boolean } \| { data: Record<string, unknown> }`

- The storage permission is default-allowed and need not be declared in manifest.
- Omitting key returns { data }; passing a non-empty key returns { value, found } (value is null when absent).

```js
const cfg = callHost("host.storage.get", { key: "config" })?.value ?? {};
```

#### `host.storage.set`

Write or overwrite a single key in private plugin storage.

Permission / preconditions: `storage` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` | ✓ | Non-blank key name. |
| `value` | `unknown` |  | Any JSON-serializable value; stores null if omitted. |

Returns: `{ ok: true }`

- storage is default-allowed; persisted to data_dir/state.json with a 32 MiB total cap (-32002 if exceeded).
- Preserves raw JSON numeric precision (safe for 64-bit integers).

```js
callHost("host.storage.set", { key: "config", value: { enabled: true } });
```

#### `host.storage.set_many`

Atomically write 1–64 keys in private plugin storage.

Permission / preconditions: `storage` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `values` | `Record<string, unknown>` | ✓ | 1–64 key-value pairs; keys must not be blank. |

Returns: `{ ok: true }`

- storage is default-allowed; written atomically to state.json with a 32 MiB total cap (-32002 if exceeded).

```js
callHost("host.storage.set_many", { values: { config: cfg, last_run: Date.now() } });
```

### `host.store.*`

#### `host.store.changelog`

Fetch structured bilingual release notes for an App Store plugin.

Permission / preconditions: None (check `store_changelog`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Target plugin ID; defaults to this plugin. |
| `locale` | `string` |  | Preferred locale (e.g. "zh", "en"); defaults to the host locale. |
| `limit` | `number` |  | Maximum release entries to return; defaults to 10, capped at 20. |

Returns: `{ app?: string; schema_version?: number; id: string; repo?: string; updated_at?: string; latest_version?: string; changelog_url?: string; releases: Array<{ version: string; tag?: string; published_at?: string; html_url?: string; body?: string; zh?: { highlights?: string; new?: string[]; improvements?: string[]; fixes?: string[]; other?: string[] }; en?: { highlights?: string; new?: string[]; improvements?: string[]; fixes?: string[]; other?: string[] } }>; markdown?: string; source?: string }`

- Check store_changelog in ui_capabilities before calling; returns -32004 if unavailable and -32005 on fetch errors.
- 10s total timeout (4s per stage), 1 MiB document cap, and 8192-byte release body cap.

### `host.system.*`

#### `host.system.badge`

Set or clear this plugin's numeric badge on the app icon.

Permission / preconditions: `system:badge` (default-allowed)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `count` | `number` | ✓ | Integer 0–999; 0 clears this plugin's count. |

Returns: `{ ok: true }`

- system:badge is default-allowed; both per-plugin and total host counts cap at 999 and auto-clear on plugin exit.
- Platform-dependent; check badge in host.system.capabilities.

#### `host.system.capabilities`

Query platform availability for 21 OS integration capabilities.

Permission / preconditions: None (check `system_integration`)

Params: none (`{}`)

Returns: `{ notify: boolean; notify_click: boolean; secrets: boolean; open_url: boolean; open_file: boolean; workspace_open_file: boolean; reveal: boolean; reveal_path: boolean; open_dialog: boolean; save_dialog: boolean; save_dialog_directory: boolean; save_download: boolean; clipboard_read: boolean; clipboard_write: boolean; clipboard_html: boolean; clipboard_image: boolean; trash: boolean; badge: boolean; wake: boolean; network: boolean; focus: boolean }`

- Check system_integration in ui_capabilities; secrets is forced to false when credential isolation scope is unset.

```js
const caps = callHost("host.system.capabilities", {});
```

#### `host.system.notify`

Send a native OS notification banner.

Permission / preconditions: `system:notify` (default-allowed; note link needs `notes:read`)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `title` | `string` | ✓ | Non-empty, at most 80 chars. |
| `body` | `string` | ✓ | Non-empty, at most 240 chars. |
| `tone` | `"info" \| "success" \| "warning" \| "warn" \| "error" \| "danger"` |  | Defaults to info. |
| `notebook_root` | `string` |  | Notebook absolute path for click-through; passing this or rel_path also requires notes:read. |
| `rel_path` | `string` |  | Notebook-relative Markdown path for click-through; also requires notes:read. |
| `timeout_ms` | `number` |  | Delivery timeout in ms, 0–15000; defaults to 15000. |
| `dedup_key` | `string` |  | Deduplication key, at most 128 bytes; suppresses duplicates for 2 minutes. |

Returns: `{ ok: boolean; suppressed: boolean; delivered: boolean; queued?: boolean }`

- system:notify is default-allowed (note jump additionally needs notes:read); rate-limited to 5 per 10s (-32006) with a 64-slot 2-minute dedup window.
- Returns { ok: false, suppressed: false, queued: true, delivered: false } when queued; unbundled macOS binaries cannot post notifications.

#### `host.system.open_dialog`

Show a native OS file or folder picker dialog.

Permission / preconditions: `system:dialogs` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `title` | `string` |  | Dialog title, at most 80 chars. |
| `default_path` | `string` |  | Initial directory or path, at most 4096 bytes, no NUL. |
| `extensions` | `string[]` |  | Allowed extensions, at most 32 items; forbidden when directory is true. |
| `directory` | `boolean` |  | Pick directories instead of files when true. |
| `multiple` | `boolean` |  | Allow selecting multiple items when true. |

Returns: `{ ok: true; paths: string[]; canceled: boolean }`

- Requires a user-triggered plugin.action, plugin.command, or plugin.stage_action while Block has focus (-32007 otherwise); returns -32006 if another picker is busy.
- When the plugin holds system:fs, chosen paths are automatically registered as read-only grants.

```js
const res = callHost("host.system.open_dialog", { title: "Select file", extensions: ["pdf", "png"] });
```

#### `host.system.open_file`

Open an authorized safe document or media file in the OS default application.

Permission / preconditions: `system:open` + `system:fs` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path to an authorized, readable, regular non-symlink file. |

Returns: `{ ok: true; path: string }`

- Requires both system:open and system:fs, and an active user interaction with window focus (-32007 otherwise).
- Only allowlisted document, office, text, image, and media extensions are permitted; 59 executable/script suffixes and protected data_dir files are blocked (-32001).

```js
callHost("host.system.open_file", { path: absPdfPath });
```

#### `host.system.open_url`

Open an HTTP or HTTPS URL in the OS default browser.

Permission / preconditions: `system:open` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `url` | `string` | ✓ | HTTP/HTTPS URL without credentials, at most 4096 bytes, no backslash, tab, newline, or NUL. |

Returns: `{ ok: true }`

- Requires a user-triggered plugin.action, plugin.command, or plugin.stage_action while Block has focus (-32007 otherwise).

```js
callHost("host.system.open_url", { url: "https://example.com" });
```

#### `host.system.reveal`

Reveal a notebook, Downloads, or authorized file in Finder or Explorer.

Permission / preconditions: `system:open` (+ `notes:read` for notebook, or `system:fs` outside `downloads_dir`) + focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `rel_path` | `string` |  | Notebook-relative slash path (mutually exclusive with path); requires notes:read. |
| `notebook_root` | `string` |  | Registered notebook absolute path used with rel_path (defaults to active; mutually exclusive with path). |
| `path` | `string` |  | Host absolute path (mutually exclusive with rel_path/notebook_root); paths outside downloads_dir also require system:fs. |

Returns: `{ ok: true }`

- Requires an active user interaction with window focus (-32007 otherwise); path and rel_path/notebook_root cannot be mixed.
- Check reveal_path in host.system.capabilities before using absolute path.

#### `host.system.save_dialog`

Show a native OS save-location or directory picker dialog.

Permission / preconditions: `system:dialogs` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `title` | `string` |  | Dialog title, at most 80 chars. |
| `default_path` | `string` |  | Default save path or filename, at most 4096 bytes, no NUL. |
| `extensions` | `string[]` |  | Allowed extensions, at most 32 items; forbidden when directory is true. |
| `directory` | `boolean` |  | Pick a target directory when true (check save_dialog_directory first). |

Returns: `{ ok: true; paths: string[]; canceled: boolean }`

- Requires an active user interaction with window focus (-32007 otherwise); multiple is rejected with -32602.
- When the plugin holds system:fs, chosen paths are automatically registered as writable grants.

#### `host.system.trash`

Show a native confirmation and move a regular notebook file to Trash.

Permission / preconditions: `system:trash` + `notes:write` + active user action & window focus

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `rel_path` | `string` | ✓ | Notebook-relative slash path to a visible regular file (no directories, dot-segments, or symlinks). |
| `notebook_root` | `string` |  | Registered notebook absolute path; defaults to the active notebook. |
| `expected_root_identity` | `string` |  | Optional notebook root identity (dev:ino); mismatch fails with -32008. |

Returns: `{ ok: true }`

- Requires both system:trash and notes:write, plus an active user interaction with window focus; returns -32007 if canceled.
- Saves dirty editors first and stages on the same volume to preserve restore metadata.

### `host.table.*`

#### `host.table.edit`

Set a range or insert or delete one row or column and save.

Permission / preconditions: `table:read` + `table:write` + foreground user action

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `op` | `"set" \| "insert_row" \| "delete_row" \| "insert_column" \| "delete_column"` | ✓ | Insert before the given row or column. Use the current count plus one to append. |
| `expected_selection` | `string` | ✓ | Use selection_token from host.table.read. |
| `row` | `number` |  | One-based row for row operations and set. |
| `column` | `number` |  | One-based column for column operations and set. |
| `values` | `string[][]` |  | Required only for set. Rectangular string array. Empty strings clear cells. |

Returns: `{ ok: true }`

- Declare both table:read and table:write. Requires a foreground user action. Limit each request to 4096 cells and 4 MiB. Read again on -32006 after a sheet, revision or selection change. Read-only files cannot be modified.
- Insert or delete rows and columns in delimited text and simple XLSX files. For workbooks with formulas, merges, hidden rows or columns, charts or other complex structures, these operations return -32004 and leave the file intact. Use set to update editable cells.

```js
const grid = callHost("host.table.read", {});
if (!grid.read_only) callHost("host.table.edit", {
  op: "set", row: grid.row, column: grid.column, values: [["42"]],
  expected_selection: grid.selection_token
});
```

#### `host.table.read`

Read a cell or rectangular range from the active table.

Permission / preconditions: `table:read` + foreground user action

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `row` | `number` |  | First row. Omit both coordinates to start at the active cell. |
| `column` | `number` |  | First column. Coordinates use one-based file order, including the header. |
| `rows` | `number` |  | Height, default 1. |
| `columns` | `number` |  | Width, default 1. |
| `expected_selection` | `string` |  | Pass the previous selection_token when reading more cells. |

Returns: `{ sheet: string; row: number; column: number; row_count: number; column_count: number; has_header: boolean; read_only: boolean; values: string[][]; display: string[][]; selection_token: string }`

- Check table_editor. A user action can read CSV, TSV, workbooks or native plugin grids. values contains edit strings including formulas starting with =. display contains formatted strings. sheet is empty outside workbooks.
- row_count and column_count include blank grid cells. Read at most 4096 cells and 4 MiB of raw and displayed text per call.

```js
const grid = callHost("host.table.read", {row: 1, column: 1, columns: 2});
```

### `host.titlebar.*`

#### `host.titlebar.set_button`

Update the badge text and active highlight of a titlebar button.

Permission / preconditions: `ui:titlebar` (default-allowed) + `contributes.titlebar_buttons`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.titlebar_buttons. |
| `badge` | `string` |  | At most 3 chars; ".", "•", or "dot" renders a 6px dot, "" clears; omit to keep. |
| `active` | `boolean` |  | Whether the button is highlighted active; omit to keep. |

Returns: `{ ok: true }`

- ui:titlebar is default-allowed, but id must be declared in contributes.titlebar_buttons.
- In-memory only; cleared when switching notebooks.

```js
callHost("host.titlebar.set_button", { id: "sync", badge: "dot", active: true });
```

### `host.ui.*`

#### `host.ui.backdrop`

Read the persisted editor or window vector/paper backdrop state.

Permission / preconditions: `ui:appearance` (default-allowed)

Params: none (`{}`)

Returns: `{ id?: string; enabled: boolean; pattern?: "scatter" \| "grid" \| "watermark" \| "corners" \| "paper_dots" \| "paper_grid"; density?: "sparse" \| "medium" \| "dense"; contrast?: "standard" \| "high"; scope?: "editor" \| "window"; opacity?: number; tint?: "accent" \| "muted" \| "warm" \| "glow"; dark_glow?: boolean }`

- ui:appearance is default-allowed; returns { enabled: false } if no contributes.backdrops are declared.

#### `host.ui.clear_background_error`

Clear one or all background error indicators for this plugin.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` |  | Error key to clear (≤ 1024 bytes, no NUL); omit or pass "" to clear all. |

Returns: `{ ok: true }`

- In-memory only; call after recovery to dismiss Settings sidebar and titlebar error pills.

#### `host.ui.close_dialog`

Close a declared plugin modal dialog.

Permission / preconditions: `ui:notify` (default-allowed) + `contributes.dialogs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.dialogs. |

Returns: `{ ok: true }`

- ui:notify is default-allowed, but id must be declared in contributes.dialogs.

#### `host.ui.close_panel`

Close a declared right-side plugin panel.

Permission / preconditions: `ui:panels` (default-allowed) + `contributes.panels`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.panels. |

Returns: `{ ok: true }`

- ui:panels is default-allowed, but id must be declared in contributes.panels; headless returns -32005.

#### `host.ui.open_dialog`

Open a declared modal dialog and return its dialog_token.

Permission / preconditions: `ui:notify` (default-allowed) + `contributes.dialogs`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.dialogs. |

Returns: `{ ok: true; dialog_token: string }`

- ui:notify is default-allowed, but id must be declared in contributes.dialogs; headless returns -32005.
- dialog_token is echoed back in plugin.action calls from that dialog instance.

#### `host.ui.open_panel`

Open a declared right-side plugin panel.

Permission / preconditions: `ui:panels` (default-allowed) + `contributes.panels`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.panels. |

Returns: `{ ok: true }`

- ui:panels is default-allowed, but id must be declared in contributes.panels; headless returns -32005.

#### `host.ui.open_settings`

Navigate directly to this plugin's dedicated Settings page.

Permission / preconditions: None + `surfaces` includes `settings_page` (`open_settings`)

Params: none (`{}`)

Returns: `{ ok: true }`

- Requires "settings_page" in manifest.surfaces (-32602 otherwise); check open_settings in ui_capabilities; headless returns -32005.

#### `host.ui.refresh`

Asynchronously trigger plugin.render for an already-open surface.

Permission / preconditions: None + declared target `surface`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `surface` | `string` | ✓ | Surface name declared by this plugin (e.g. `settings_page`, `panel:<id>`, `dialog:<id>`). |

Returns: `{ ok: true; skipped?: true }`

- Only re-renders surfaces that are currently open; unopened surfaces render fresh when shown.
- Skips with skipped: true when a note-scoped plugin no longer matches the active notebook.

```js
callHost("host.ui.refresh", { surface: "panel:outline" });
```

#### `host.ui.set_backdrop`

Update and persist the editor or window vector/paper backdrop state.

Permission / preconditions: `ui:appearance` (default-allowed) + `contributes.backdrops`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Backdrop id from contributes.backdrops; defaults to the first entry. |
| `enabled` | `boolean` |  | Enable or disable the backdrop; defaults to true. |
| `pattern` | `"scatter" \| "grid" \| "watermark" \| "corners" \| "paper_dots" \| "paper_grid"` |  |  |
| `density` | `"sparse" \| "medium" \| "dense"` |  |  |
| `contrast` | `"standard" \| "high"` |  |  |
| `scope` | `"editor" \| "window" \| "fullscreen"` |  | fullscreen is normalized to window. |
| `opacity` | `number` |  | Clamped to 0.03–0.25, defaults to 0.09; NaN/Infinity rejected. |
| `tint` | `"accent" \| "muted" \| "warm" \| "glow"` |  |  |
| `dark_glow` | `boolean` |  | Enables subtle glow in dark mode. |

Returns: `{ id: string; enabled: boolean; pattern: "scatter" \| "grid" \| "watermark" \| "corners" \| "paper_dots" \| "paper_grid"; density: "sparse" \| "medium" \| "dense"; contrast: "standard" \| "high"; scope: "editor" \| "window"; opacity: number; tint: "accent" \| "muted" \| "warm" \| "glow"; dark_glow?: boolean }`

- ui:appearance is default-allowed, but contributes.backdrops must be declared in manifest; declaring alone does not activate it.
- Persisted across restarts; omitted style fields keep the previous value for that id or the manifest default.

```js
callHost("host.ui.set_backdrop", { id: "grid", enabled: true, opacity: 0.09 });
```

#### `host.ui.set_background_error`

Register or update a background error indicator in Settings and the titlebar pill.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `key` | `string` |  | Error key, ≤ 1024 bytes without NUL; defaults to "default". |
| `label` | `string` | ✓ | Non-empty, at most 120 chars without Emoji. |
| `detail` | `string` |  | Detailed message, at most 2000 chars. |
| `retry_action` | `string` |  | action_id invoked on retry, ≤ 128 bytes without newline or NUL. |
| `retry_label` | `string` |  | Retry button label, at most 64 chars without Emoji. |
| `retry_payload` | `Record<string, unknown>` |  | Key-value payload passed to retry action, at most 64 keys. |
| `severity` | `"danger" \| "error" \| "warning" \| "warn"` |  | Defaults to danger; error normalizes to danger and warn to warning. |

Returns: `{ ok: true; key: string }`

- In-memory only, up to 32 distinct keys per plugin; clear with host.ui.clear_background_error once resolved.

#### `host.ui.set_theme_skin`

Activate or deactivate a declared theme skin.

Permission / preconditions: `ui:appearance` (default-allowed) + `contributes.themes`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` |  | Theme id from contributes.themes; defaults to the first entry. |
| `enabled` | `boolean` |  | true to activate, false to deactivate; defaults to true. |

Returns: `{ id: string; enabled: boolean; skin_id?: string }`

- ui:appearance is default-allowed, but contributes.themes must be declared; declaring alone does not apply the skin.
- Globally mutually exclusive and persisted: activating this skin deactivates any other plugin's skin.

```js
callHost("host.ui.set_theme_skin", { id: "ocean", enabled: true });
```

#### `host.ui.theme_skin_state`

Query the active state of this plugin's theme skin.

Permission / preconditions: `ui:appearance` (default-allowed)

Params: none (`{}`)

Returns: `{ id: string; enabled: boolean; skin_id?: string; ui_version?: number }`

- ui_version >= 1 supports a matching .ui.json beside the palette. Version 2 adds plugin-defined vector scenes. Older hosts omit this field.
- ui:appearance is default-allowed; enabled becomes false when another plugin owns the active skin.

#### `host.ui.toast`

Show an in-app notification banner in the top-right corner.

Permission / preconditions: None

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `message` | `string` | ✓ | At most 160 chars. |
| `body` | `string` |  | At most 1000 chars. |
| `tone` | `"info" \| "success" \| "warning" \| "error"` |  | Defaults to info; warn/danger normalize to warning/error. |
| `icon` | `DuoIconSpec` |  | Custom two-tone icon; overrides the plugin icon. |
| `show_plugin_icon` | `boolean` |  | Whether to show the plugin icon when icon is omitted; defaults to true. |
| `action` | `{ id: string; label: string; payload?: Record<string, unknown> }` |  | id ≤ 64, label ≤ 24 without Emoji, payload is a JSON object ≤ 4 KiB; clicks invoke plugin.action with surface "toast". |

Returns: `{ ok: true; shown: boolean; queued: boolean }`

- info/success last 4s, warning 6s, and error or actionable toasts stay open.
- Subject to 3-6-4-1-2 flow caps (3 visible, 6 queued, 4 per plugin, 1 persistent per plugin, 2 persistent total); dropped toasts return shown: false, queued: false.

```js
callHost("host.ui.toast", { message: "Sync complete", tone: "success" });
```

#### `host.ui.toggle_panel`

Atomically toggle a right-side plugin panel and return its new open state.

Permission / preconditions: `ui:panels` (default-allowed) + `contributes.panels`

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Must be declared in manifest contributes.panels. |

Returns: `{ ok: true; open: boolean }`

- ui:panels is default-allowed, but id must be declared in contributes.panels; check panel_toggle in ui_capabilities; headless returns -32005.

### `host.workspace.*`

#### `host.workspace.open_file`

Open an authorized file in Block's native preview, editor, or plugin file viewer tab.

Permission / preconditions: `notes:read` or `system:fs` (per path scope)

Params:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `path` | `string` | ✓ | Host absolute path, or path relative to notebook_root. |
| `notebook_root` | `string` |  | Used only when path is relative; defaults to the current notebook. |
| `new_tab` | `boolean` |  | Open in a new tab if true (defaults to false). |

Returns: `{ ok: true; path: string; new_tab: boolean }`

- Relative or in-notebook paths require notes:read; external granted paths require system:fs (protected data_dir files are blocked).
- Supports Markdown, native PDF, media, code, and plugin file_viewers; returns -32005 in headless mode.

```js
callHost("host.workspace.open_file", { path: absPdfPath, new_tab: true });
```
<!-- host-reference:end -->


## 5. Runtime & Capability Hard-Limits Quick Reference

| Category | Limit Item | Hard Value / Rule |
| --- | --- | --- |
| **Wasm / JS Memory & Stack** | Per-instance linear memory | Off-heap up to **3 GiB** (`49,152` × `64 KiB` pages); `4 GiB` virtual reserve; refuses growth below **1 GiB** free OS RAM (clean single-plugin OOM); host `GOMEMLIMIT=256 MiB` |
| | JS stack & binary size | Fixed `--stack-size 1024` (~2 MiB Wasm C stack; **never raise or set `0`**); standalone `.wasm <= 32 MiB`; QuickJS single string cap `2^30 - 1` (**~1 GiB**; JSON+Base64 inflates 4×–6×) |
| **Pipes & RPC** | Concurrency & line limits | Max **8** in-flight `host.*` calls (exceeding triggers `rt.abort()` killing sandbox; notification `host.action.progress` excluded); RPC line **128 MiB**; pipe `256 KiB`; chunked write `256 KiB` / `5s`; `stderr` `64 KiB` |
| **Lifecycle & Timeouts** | Idle eviction & rebuild | Normal idle **50s** eviction (`10s` sweep); resident (`events:workspace`) **> 256 MiB** idle **60s** rebuild/reclaim; **exempt while Stage / Dialog / panel / polling is open**—close unused Stages |
| | Callback timeouts | `initialize` **15s**, `render` **8s** (polling **5s**), `action` **120s** (Toast **30s**), `command` **30s**, `events:workspace` **5s**, `events:note_saved` **45s** (**135s** with `network`/`system:fs`), `events:system` **15s+45s/120s**, `shutdown` **2s** + pipe reap |
| **Sync vs `async`** | Execution boundary | `serve(async ...)` supported natively; Host→Plugin calls strictly serialized; **`callHost()` blocks synchronously** (no `await`; optional 3rd `onEvent` callback receives live `host.stream` chunks); **`window.blockView.*` are all async Promises** (must `await`) |
| | QuickJS WASI globals | Provides `BlockSDK` / `callHost` / `serve`, `btoa` / `atob` and host-offset local `Date`; **no `fetch`, `setTimeout`, `setInterval`, `crypto` (`getRandomValues`/`randomUUID`), `TextEncoder`, `URL` or `Intl`** (use `host.http.request`, `host.crypto.*` for hash/CSPRNG/KDF/AES-256-GCM, `host.scheduler.register`; offline WebView stages/viewers have browser DOM APIs) |
| **UI & Rate Limits** | High-frequency caps | `host.ui.toast` **3-6-4-1-2** (`3` visible / `6` total / `4` per plugin / `1` persistent per plugin / `2` persistent total); `notify` **5/10s** (`128` kept); `create_asset_url` **256 FIFO** pool; `secrets` **1** slot / `30s` |

---

## 6. `ui_capabilities` Keys & Platform Notes

- Plugins read `ui_capabilities` in `plugin.initialize`. Request `host-capabilities` alone via `get_plugin_guide` for live platform, version, capability keys, methods and permissions as JSON. `selection_token` signals guarded selection support. Availability does not grant access.
- **Platform notes**: macOS uses Notification Center (click targets persist 7 days across restarts), Keychain, and Dock; Windows uses native notifications, Credential Manager, and taskbar badge; Linux uses desktop notifications (`actions` needed for click-through), Secret Service (must be unlocked), Unity Launcher Dock, and logind wake events. Up to 128 native notifications are tracked per run.
