# Plugin lifecycle, workflows and recovery

Use the first word of a section heading as a `get_plugin_guide` topic.

## lifecycle Runtime and recovery

1. Check `installed`, `enabled`, `needs_update`. Declarative assets can work without a runtime. Plugins may warm up or start on a command, view or event. Handle `plugin.initialize` on each new sandbox, return `{ready:true}` and check `host_version` and `ui_capabilities` before offering features.
2. `plugin.render` returns a page. Buttons and autosave use `plugin.action`, autosave adds `trigger:"autosave"`. Match `dialog_token` to the instance. Open views or edit selections only on user interaction. Never open dialogs during rendering or background events.
3. Notebook RPCs for one plugin queue. Other plugins can edit the same file. Save events can coalesce or repeat. Own writes do not echo, other plugins can trigger another cycle. Workspace events only reach running sandboxes. Notebook changes clear transient UI and close old dialogs. Use the event's `notebook_root` and partition storage by stable IDs from `host.notebooks.list`.
4. Closing a page does not immediately stop a sandbox. Ordinary idle runtimes become eligible for eviction after about 50 seconds. Workspace subscriptions and memory affect eviction. Timeouts, reload and exit can lose globals. `plugin.shutdown` is best effort. Persist important changes immediately via `host.storage.set`. Migrate versioned data into new keys, keep a backup and record the new version last.
5. Disabling or uninstalling clears scheduled jobs. Normal uninstall retains private data. Restore configured jobs by ID when enabled. Jobs cannot run while Block is closed. Reconcile the last success on resume. Exact scheduling after exit requires a separate system service.

## patterns/auto-save Incremental backup and sync

- Declare `events:note_saved` and `notes:read`. On `note.saved`, read the event target. Deduplicate by notebook ID, path and `revision`. Keep the latest pending revision and checkpoint only after success. Use `events:system` and `host.scheduler.register` for catch-up with `{id:"backup",interval_sec:900,require_network:true,run_on_wake:true,run_on_network_restore:true}`.
- `host.fs.list` and `host.fs.stat` take accessible filesystem paths, never WebDAV URLs. Use `host.http.request` for WebDAV and local Git with `exec_allowlist` for Git. Save events miss remote-only changes. `host.scheduler.register` has a 60-second minimum interval. Jobs stop on exit. Reconcile on restart.
- Track a common baseline. Preserve a conflict copy if both sides change. Timeouts, partial listings and offline states never imply deletion. Distinguish `path` and `folder` in `note.deleted`. Pause bulk deletions for confirmation in settings.
- Return RPC errors to surface save retries. `skipped` preserves previous errors. `pending_confirm` hands confirmation to the plugin. Re-read and recompute before retrying. Never replay non-idempotent writes blindly. See `plugin.event`.

## patterns/ai-rewrite Rewrite selection

Short edits can use an editor menu `plugin.command` (template 02, 30s total). For slower models use a panel button's `plugin.action` (120s total). The 120s `host.ai.complete` limit does not extend the outer callback. Allow time to write. If the callback expires, do not count on receiving `-32005` or continuing execution.

Declare `editor:read`, `editor:write`, `ai:complete`. Check `host.ai.status` and keep non-AI actions available if unconfigured. Read `host.editor.selection`, check the command target and keep `note`, `text` and `selection_token`. Call `host.ai.complete` and reject empty output. Preview only on older hosts without tokens. Attempt one guarded edit.

```js
callHost("host.editor.insert", {note: sel.note, text: result.text, mode: "replace", expected_selection: sel.selection_token});
```

The JS sandbox preloads `/runtime/block-sdk.js`. Import `serve`, `callHost` and `HostRPCError` explicitly or use their globals. `callHost` returns synchronously and throws `HostRPCError` on host RPC errors. Branch on `err.code`.

`sel.note` is the active note’s relative path at read time. Compare any supplied `context.note` and `context.selection` with `sel.note` and `sel.text` before generation. Stop on mismatch. Unsaved edits alone do not block `host.editor.insert`. It edits the live buffer and attempts to save all changes together. Omitting the token risks replacing a new selection. Never retry a stale selection or revision (`-32006`) automatically. The plugin can keep the result for preview. Block does not retain a generated draft automatically.

On range changes stop and reselect before regenerating. For whole notes use `revision` from `host.notes.read` as `expected_revision`. Empty string means create only. Read again before another write. See [complete example](../templates/02-note-editor-ai.md).

## patterns/files Galleries, readers and search

- On click use `host.system.open_dialog` to select a directory and `host.fs.list` for authorized paths. In `stages` load assets lazily via `host.fs.create_asset_url`. A viewer tab uses `window.blockView.getFileUrl()`. Virtualize visible items, bound concurrency and release object URLs and caches on navigation. Chunk binary reads with `host.fs.read` and `offset`.
- Registering `.pdf` supplies no parser. Automatic matching caps plugins at 85, below native PDF at 100. Only a matching user-preferred viewer plugin gets 1000. Use `host.workspace.open_file` for native preview, or bundle an offline rendering library for a custom reader. Respect streaming and CSP constraints. Use `host.system.open_file` for external viewing.
- Index `host.notes.list` results in batches. Cache by notebook, path and revision. Apply save and delete events incrementally. Reconcile on startup, debounce typing and discard stale results. Avoid a full scan on each keystroke. Block owns native tree sorting and clicks. There is no tree sort API. Sort your own list inside `contributes.sidebar_sections`.

## patterns/network Login and external requests

Declare `network` and necessary `network_domains`. Offline stages call their plugin via `window.blockView.invoke`. The entry uses `host.http.request`. For services supporting device authorization open the system browser via `host.system.open_url` on user action, respect polling intervals and expire requests. There is no generic OAuth callback route. Redirect-only providers require a separate approved callback endpoint or a host extension. Device authorization needs no such callback. Use `system:secrets` and `host.secrets.set` for credentials. Keep them out of pages, logs and ordinary settings. Keep offline features available when denied. Back off on read failures and reconcile server state before retrying writes.

## platform/windows Windows

Declare Windows tray menus with `menubar_items` and update them with `host.menubar.set`. Icons cannot receive drops. Use `input: "clipboard"` with `system:clipboard_read` or let users pick images via `host.system.open_dialog` on a click in a focused window (`system:dialogs`). Windows provides notifications, Credential Manager and taskbar badges. Solid shell is the default. Respect shortcut overrides, focused inputs and IME, keeping a palette fallback.

## platform/linux Linux

Tray menus work without icon drops. Notification clicks depend on desktop `actions`. Secret Service must be available and unlocked. Badge support varies. Solid shell is the default. Keep settings buttons and in-app feedback.

## platform/macos macOS

Check `menubar_drop` before accepting icon drops. System integrations include Notification Center, Keychain and Dock. Materials depend on system settings. Probe `host.system.capabilities` and keep menu alternatives.

## recovery Error handling

| Code | Next step |
| --- | --- |
| `-32001` | Check permissions and grants, degrade on denial |
| `-32002` | Check quota, clipboard and OS services before retrying |
| `-32003` | Refresh registered notebooks and select the target again |
| `-32004` | Check file, active tab, path and size. Stop if target changed |
| `-32005` | Backend unavailable, offer preview or manual action |
| `-32006` | Re-read and recompute on revision conflict, stop on range changes, wait for dirty edits to save, back off when busy or throttled |
| `-32007` | Stop on cancellation. Move background interactions to a foreground click |
| `-32008` | Refresh root identity and confirm the target again |
| `-32601` | Check spelling and host support, fall back on older hosts |
| `-32602` | Correct parameter types and required fields before retrying |
| `-32603` | Check reload and notebook changes, discard stale work |
