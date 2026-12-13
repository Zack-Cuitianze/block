# Existing plugins, entry points and host dependencies

To use a feature, look up its plugin ID and trigger below. To build something similar, request the corresponding `contributes` recipe and `host.*` signatures. Command IDs, actions and stage messages are local to their owning plugin.

## Finding and using a plugin with AI

| Goal | Tool and arguments | Reading the result |
| --- | --- | --- |
| Retrieve this page | `get_plugin_guide` with `{"topic":"catalog","locale":"en"}` | Also available as MCP Resource `block://docs/en/catalog.md` and [raw Markdown](https://docs.block.cooool.top/plugins/catalog.md) |
| Inspect a known ID | `get_plugin_status` with `{"id":"block-sync"}` | Check `installed`, `enabled` and `dev`. Lazy and declarative plugins can have no running sandbox. `list_dev_plugins` covers only `apps-dev/`. Use `list_installed_plugins` for all installations |
| Open settings | `open_plugin_settings` with `{"id":"block-sync"}` | Check `settings_opened` and `settings_path`. Plugins without `settings_page` use store details. For sync the user still configures a target and clicks Sync Now |
| Look up implementation details | `get_plugin_guide` with `{"topic":"commands,plugin.command,host.clipboard.write","locale":"en"}` | Get a recipe, host callbacks and method fields. Individual topics include `panels`, `file_viewers`, `UIPage` and `types` |
| Develop and diagnose | `install_dev_plugin` takes `id` and `files` mapping relative paths to text. Use `reload_plugin` with `id` after edits | Installation returns `errors` and `recent_webview_errors`. Status can include `manifest_error`, `view_error`, `background_errors`, `webview_errors` and `recent_logs`. A dev copy can take over a store ID. Use a fresh ID for independent work |

Choose a visible command from `available_commands` in `get_plugin_status`, then request `run_plugin_command` with `{"id":"block-copy-path","command_id":"copy_path"}`. The user must click Run once in Block. `pending_user_confirmation` only means requested. Settings actions, hidden commands and stage messages cannot be run directly. Block delivers button clicks through `plugin.action` and commands through `plugin.command`. Plugin code calls the host via `callHost`. A stage sends actions back to its own plugin via `window.blockView.invoke`. The IDs below cannot be used as MCP tool names or called directly from another plugin.

The built-in Plugin Workshop direct bridge and external MCP share tool definitions. The direct bridge auto-approves declared sensitive permissions and keeps the result card in the AI pane. External MCP checks permissions and source changes to determine whether to show confirmation. Request minimal permissions. See [installation and debugging](reference/install-debug-and-store.md), `internal/ai/plugin_mode.go`, `internal/app/plugin_ai_bridge.go` and `internal/plugins/mcp_server.go`.

## Find a plugin by task

Snapshot from 2026-12-13. Combining `apps` and `system_apps` in `store/store-index.json` yields 11 unique IDs across 10 official repositories and one third-party repository. `block-sync` occurs twice. For duplicate IDs, `system_apps` takes priority and `apps` fills gaps. Check `get_plugin_status` for the actual installation. Official repositories use the ID under [blockmd-plugins](https://github.com/blockmd-plugins). Start with `manifest.json` and follow `entry.js` to `main.js`. For verification, featuring and removals see `store/verified.json`, `featured.json` and `blocklist.json` respectively.

| Task and ID | Entry points and triggers | Implementation to look up |
| --- | --- | --- |
| Multi-notebook sync `block-sync` | Local mirror, WebDAV and Git start disabled. `auto_sync` defaults to true and controls triggering only. Configure and enable a target, then check its sync and deletion rules. Settings actions `test_conn`, `sync_now`, `sync_local_mirror`, `sync_webdav`, `sync_git`. Save, delete, scheduled jobs, wake and connectivity changes can trigger sync. Conflicts and bulk deletion may await confirmation. For manual sync AI can only open settings via `open_plugin_settings({"id":"block-sync"})`. The user clicks Sync Now. MCP cannot send the internal settings action `sync_now`, even via `run_plugin_command`. MCP receives no completion receipt. `synced_notebooks` is for the host only. Have the user verify the result in settings, then return to the intended file tab before requesting a path copy | `local_mirror.js`, `webdav.js`, `git_sync.js`. See `events:note_saved`, `events:system`, `host.scheduler.register`, `host.secrets.*`, `host.action.progress` and `host.fs.list_grants`. Git requires local Git and `exec_allowlist`. Check `network_domains` for remote access |
| Upload images and rewrite links `block-image-host` | Configure GitHub or S3-compatible storage. Settings actions `rescan`, `test_conn`, `upload_now` or automatic replacement on save preserve originals. Menu bar item `uploader` uses hidden commands `upload-clipboard`, `upload-dropped`, `copy-link` | `menubar_items` with `input: "clipboard"`, `drop` and dynamic history via `host.menubar.set`. Read `context.files` or `payload`, return `copy_text`. Only macOS accepts icon drops. Windows/Linux support the tray menu. See `host.http.request`, `host.crypto.hmac` and `host.notes.write` |
| Copy paths `block-copy-path` | Page, tab or sidebar menu and `copy_path`, default `cmd-shift-c`. Absolute path by default, optionally relative path or name. AI supplies only plugin and command IDs. On approval Block supplies the active file in `context.file` with `notes:path`. Request again if the target changes. The plugin writes with `host.clipboard.write`. MCP only returns a pending approval status. Check Block’s success or failure notice for the actual result | `page_menu`, `tab_menu`, `sidebar_menu`. `notes:path` supplies `context.file`, `system:clipboard_write` enables `host.clipboard.write`. Sidebar directories supply `folder`. External tabs may supply only `file` |
| Notebook, folder and note icons `block-file-icons` | Click an icon or use its context menu. Settings control click, menus and tab sync. `reset_notebook` clears one notebook and `clear_all` clears all | `file_icons` pack `ocean-icons`, `host.sidebar.get_file_icons` and `host.sidebar.set_file_icons`. See `file_icons.go` for host-managed picker data, recents and path mappings |
| Dots or grid `block-canvas-dots` | Choose `paper-dots` or `paper-grid`, intensity and text column or full editor. Restore via `reset_default` | `backdrops`, `host.ui.backdrop`, `host.ui.set_backdrop` with `pattern`, `contrast` and `scope`. A new drawing algorithm requires host support |
| Daily card, spread and deck `block-tarot` | Titlebar `tarot-toggle` or commands `open_table`, `open_daily`, `open_deck`. `toggle_skin` independently toggles `midnight-copperplate` | `host.stage.open` opens `tarot-stage`. `plugin.stage_action` receives `draw_table`, `flip_table_card`, `ai_read_spread`, `draw_daily`, `ai_daily_doubt`, `open_ai_followup` and others. Check `host.ai.status`, generate with `host.ai.complete` or draft a discussion with `host.ai.open_with_prompt` |
| Mark text, count and clean up `block-poop-everywhere` | `drop_here`, `poopify_selection`, `drop_in_note`, `flush_note`, `toggle_panel`, `open_flush_dialog`. Notebook cleanup uses confirmation | Twelve mount points in one plugin. See `host.editor.selection`, `host.editor.insert`, `host.sidebar.set_badges`, `host.status.set`, `host.titlebar.set_button`, `block_decorators`, `sidebar_sections`, panel `poop-board` and dialog `flush-confirm` |
| Browse and edit YAML tags `block-tag-manager` | Third-party [itjun/block-tag-manager](https://github.com/itjun/block-tag-manager). Titlebar button `tags` targets its namesake panel. The page menu and command `show` also open it | `host.ui.open_panel`, `host.notes.list`, `host.notes.read`, `host.notes.active`, `host.notes.open`, `host.notes.write`, save and workspace events. Re-read the active note and check its revision before writing |
| Warm colors `block-warm-paper` | Switch between `warm-paper` and `warm-paper-soft` in settings | `themes`, `host.ui.theme_skin_state`, `host.ui.set_theme_skin` and `host.storage.*` use existing theme fields |
| Ocean illustrations and start page `block-ocean` | `ocean-salt` with day/night artwork, sidebar scene and start actions | `themes/*.ui.json`, `*.scene.json` and images. Assets can ship independently. See below for preinstallation, legacy palette migration and scene fallback |
| Solid shell `block-solid-shell` | Select `classic-solid` for opaque sidebar, panels and menus | `themes` with `shell_style: "solid"` selects an existing layout. Block draws window materials and layout |

## Wiring a new plugin

Each key below works individually as a `get_plugin_guide` topic. Declare contributions in `manifest.json` under `contributes`. Put callbacks in the plugin entry point and reference declarative assets by file.

| Goal | Keys and call sequence |
| --- | --- |
| Reuse a command | Declare an ID in `commands`. Reference it via `command` in `page_menu`, `editor_menu`, `sidebar_menu` and `tab_menu`. In `plugin.command` read `params.command_id`, `params.context.source` and the target. `{"command_id":"copy_path","context":{"source":"sidebar_menu","folder":"Docs"}}` shows folder context only. Absolute paths also need `notes:path` |
| Titlebar, status and OS menu | `titlebar_buttons` can target a `panel` or `command`. Update `status_items` with `host.status.set` and `menubar_items` with `host.menubar.set`. Commands marked `hidden: true` stay out of the palette |
| Forms and confirmation | `settings_sections`, `panels`, `sidebar_sections` and `dialogs` receive `settings_section:<id>`, `panel:<id>`, `sidebar_section:<id>` and `dialog:<id>` respectively. Return `{page}` based on `plugin.render` surface. Read `action_id` and `values` in `plugin.action`. Match `dialog_token` for dialogs. Declare standalone `settings_page` in top-level `surfaces` |
| File tree | Pair `file_badges` with `host.sidebar.set_badges`. Use `file_icons` for icons and `ignored_dirs` for scan exclusions. Sync also sets dynamic exclusions via `host.sidebar.set_ignored_dirs`. `host.sidebar.get_ignored_dirs` returns only dynamic entries |
| Appearance and content | `themes` select skins, `backdrops` draw backgrounds, `block_decorators` decorate blocks or render fences and `languages` provide highlighting. In a `file_viewers` tab use `await window.blockView.getFileUrl()`. Open `stages` via `host.stage.open`. Inside the Tarot stage, `await window.blockView.invoke("draw_daily", {})` reaches its own `plugin.stage_action` |

## Where host source changes are needed

Go paths below default to `internal/plugins/`. Existing public fields, menus, grammars, themes, stages and viewers support standalone plugins. For new host behavior use these entry points.

| Boundary | Behavior and source |
| --- | --- |
| Collaboration `block-collab` | Install and enable the bundled store package, then start from the note titlebar or sidebar. Defaults to LAN with optional self-hosted relay. `collaboration.go` checks built-in origin and enabled state and excludes dev copies. A JS package with the same ID cannot activate it. See `internal/app/workspace.go`, `collab_ui.go`, `collab_sync.go` and `internal/collab/` for transport and encryption |
| Bundling and default shell | `preinstalled.go` and `preinstalled/index.json` handle `block-ocean` installation, upgrades and preference migration. `shell_packages.go` registers `block-solid-shell` and `block-glass-shell` on Windows/Linux, installing the solid default once when eligible and respecting existing choices. `internal/theme/glass.go` selects platform defaults. Store sources and embedded copies update separately |
| Retired examples | `block-titlebar` used obsolete `titlebar_manager`, `host.titlebar.get_items` and `host.titlebar.set_hidden`. For your own button use `titlebar_buttons` and `host.titlebar.set_button`. The Python `entry.command` from `block-mindmap` is retired. Use a built-in `mindmap` fence. `gomod`, `gosum` from `block-lang-gomod` and `plist` from `block-lang-plist` are built in via `builtin_langs.go`. `block-dot-matrix` appears only on the blocklist. For paper patterns see `block-canvas-dots` |
| New controls, command sources, events or permissions | See `manifest.go` and `contrib.go` for schemas and validation, `pluginui/` for controls, `runtime.go` and `supervisor.go` for dispatch. Wire new calls through the relevant `host_*.go` and `internal/app/plugin_host_*.go` and update `apiref*.go`. Find menu and shortcut routing via `RunCommandAsync` in `internal/app/workspace.go` |
| Grammar, fence preview, whole file or full screen | `languages` provides tokenization. `block_decorators` with `block_kind: "code"` uses a dedicated renderer. See `block_renderers.go` for reserved tags and collisions. Use `file_viewers` for whole files, `fileassoc*.go` for OS registration and `stages` for full screen. Native or bridge changes belong in `internal/app/plugin_file_viewer.go`, `plugin_stage_webview.go` or `host_stage.go` |

## When a valid declaration seems ineffective

- **Missing entry**. `display.go` stores visibility, status order and provider preferences separately from the manifest. Hiding a panel hides its direct titlebar shortcut. Hidden settings remain accessible from the store. Automatic viewer priority caps at 85. The preferred plugin's viewers get 1000. Language, viewer and renderer preferences are independent.
- **Wrong command target**. Sidebar and tab commands target the clicked item. Preserve that target. `RunCommandAsync` in `contrib.go` guards queued commands across notebook changes. Background events, initialization, rendering and form autosave cannot open interactive surfaces. `autosave.go` defers layout changes that would move the focused input until blur.
- **Repeated saves or lingering failures**. Events for a path can coalesce or queue. Plugins receive no echo of their own writes. `skipped` keeps an earlier failure. `pending_confirm` transfers confirmation to the plugin and clears stale failure state. System and save events interpret results differently. See [host callbacks and error handling](reference/host-api-reference.md).

Start new work with [mount-point recipes](templates/06-contributes-recipes.md) and the [manifest and UI schema](reference/manifest-and-ui-schema.md). Check older examples against the current API dictionary before reusing them.

<!-- generated:capabilities -->
## Generated capability index

Generated from the store snapshot, bundled manifests and Go source. Store entries expose partial fields. Use `get_plugin_status` for the installed manifest.

| Plugin | Source | Known contributions, surfaces and permissions |
| --- | --- | --- |
| `block-canvas-dots` | blockmd-plugins/block-canvas-dots | `settings_page`, `storage`, `ui:settings`, `ui:appearance` |
| `block-collab` | Bundled | `settings_page` |
| `block-copy-path` | blockmd-plugins/block-copy-path | `settings_page`, `storage`, `ui:commands`, `ui:sidebar`, `notes:path`, `system:clipboard_write` |
| `block-file-icons` | blockmd-plugins/block-file-icons | `settings_page`, `storage`, `ui:sidebar` |
| `block-glass-shell` | Bundled | `themes`, `settings_page` |
| `block-image-host` | blockmd-plugins/block-image-host | `settings_page`, `storage`, `notes:read`, `notes:write`, `network`, `events:note_saved`, `system:fs`, `system:clipboard_read`, `system:clipboard_write`, `ui:menubar`, `ui:commands` |
| `block-ocean` | Bundled | `themes`, `settings_page`, `ui:appearance` |
| `block-poop-everywhere` | blockmd-plugins/block-poop-everywhere | `settings_page`, `storage`, `notes:read`, `notes:write`, `events:note_saved`, `system:fs`, `ui:titlebar`, `ui:commands`, `ui:panels`, `ui:status`, `ui:notify`, `ui:sidebar`, `ui:appearance`, `editor:read`, `editor:write`, `events:workspace` |
| `block-solid-shell` | Bundled | `themes`, `settings_page`, `ui:appearance` |
| `block-sync` | blockmd-plugins/block-sync | `settings_page`, `storage`, `notes:read`, `notes:write`, `network`, `events:note_saved`, `system:notify`, `system:secrets`, `events:system`, `system:fs`, `system:exec`, `ui:sidebar` |
| `block-tag-manager` | itjun/block-tag-manager | `settings_page`, `notes:read`, `notes:write`, `events:note_saved`, `events:workspace` |
| `block-tarot` | blockmd-plugins/block-tarot | `settings_page`, `ui:appearance`, `events:workspace`, `events:note_saved`, `notes:read`, `ai:complete` |
| `block-warm-paper` | blockmd-plugins/block-warm-paper | `settings_page`, `ui:appearance` |

`contributes` · `backdrops`, `block_decorators`, `commands`, `dialogs`, `editor_menu`, `file_badges`, `file_icons`, `file_viewers`, `ignored_dirs`, `languages`, `menubar_items`, `page_menu`, `panels`, `settings_sections`, `sidebar_menu`, `sidebar_sections`, `stages`, `status_items`, `tab_menu`, `themes`, `titlebar_buttons`, `uri_handlers`
