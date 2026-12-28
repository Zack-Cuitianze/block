# Plugin lifecycle, workflows and recovery

Use the first word of a section heading as a `get_plugin_guide` topic. These are implementation options for Block. Names in parentheses refer to other tools. Check `catalog` for store entries and `list_installed_plugins` for local availability.

## Work with the active file or mind map

- Add a context menu via `contributes.editor_menu`. Check `kind`, `read_only` and `selection_token` from `host.editor.selection`. Pass literal source, one cell string or matching TSV to `host.editor.insert`, with the token as `expected_selection`. Ask the user to reselect on `-32006`.
- For formulas, edit values or structural changes use `host.table.read` and `host.table.edit` from a user command. One-based coordinates include the header and keep file order after sorting. In XLSX, `values` uses a leading apostrophe to escape text starting with an equals sign or apostrophe; `display` shows the original text. Pass the escaped value back to preserve its type. In workbooks with formulas, merges or other complex structures, update editable cells in place and use Excel to insert or delete rows and columns.
- With `events:workspace`, running plugins receive `plugin.event` after a successful source or grid save. A sample payload is `{"event":"file.saved","kind":"table","extension":".csv","path":"orders/prices.csv"}` plus `timestamp`. Paths are omitted outside notebooks. No contents or echoes of the plugin’s own writes are sent. Use `events:note_saved` for note saves.
- Read a canvas with `host.mindmap.selection` and supply the token to `host.mindmap.select` or `host.mindmap.layout`. Use `host.commands.list` for available commands. A visible command opts in to `host.commands.execute` via `allow_plugin_calls: true`. The recipient sees `context.source` set to `plugin` and a `caller_plugin_id`.

## lifecycle Runtime and recovery

1. Check `installed`, `enabled`, `needs_update`. Declarative assets can work without a runtime. Plugins may warm up or start on a command, view or event. Handle `plugin.initialize` on each new sandbox, return `{ready:true}` and check `host_version` and `ui_capabilities` before offering features.
2. `plugin.render` returns a page. Buttons and autosave use `plugin.action`, autosave adds `trigger:"autosave"`. Match `dialog_token` to the instance. Open views or edit selections only on user interaction. Never open dialogs during rendering or background events.
3. Notebook RPCs for one plugin queue. Other plugins can edit the same file. Save events can coalesce or repeat. Own writes do not echo, other plugins can trigger another cycle. Workspace events only reach running sandboxes. Notebook changes clear transient UI and close old dialogs. Use the event's `notebook_root` and partition storage by stable IDs from `host.notebooks.list`.
4. Closing a page does not immediately stop a sandbox. Ordinary idle runtimes become eligible for eviction after about 50 seconds. Workspace subscriptions and memory affect eviction. Timeouts, reload and exit can lose globals. The QuickJS WASI sandbox lacks `fetch`, `setTimeout`, `setInterval`, `crypto`, `TextEncoder`, `URL` and `Intl`. `plugin.shutdown` is best effort. Persist important changes immediately via `host.storage.set`. Migrate versioned data into new keys, keep a backup and record the new version last.
5. Disabling or uninstalling clears scheduled jobs. Normal uninstall retains private data. Restore configured jobs by ID when enabled. Jobs cannot run while Block is closed. Reconcile the last success on resume. Exact scheduling after exit requires a separate system service.

## patterns/capture Quick capture, daily templates and meetings (QuickAdd, Templater)

> Commands and forms can file entries. Existing Obsidian scripts need adaptation.

- Open a form from a command. On submission pin the notebook, local date, heading and capture ID. Find the insertion point by Markdown heading depth, skipping code fences. Ask which section to use when headings repeat.
- Pass the `host.notes.read` revision as `expected_revision` to `host.notes.write`. Use an empty revision only for deliberate creation. A failed read does not establish absence. After a timeout check for the capture ID before appending again. Keep input on dirty-editor conflicts. Expand only known placeholders.

## patterns/import Web clippings, highlights and literature updates (Web Clipper, Readwise, Zotero Integration)

> Import clipboard text or exported files. Live browser highlighting and display require a companion extension.

- Call `host.clipboard.read` from a user command while focused (`system:clipboard_read`, text/Markdown <= 512 KiB, opt-in `include_html` <= 2 MiB and `include_image` <= 10 MiB). For large files use `host.system.open_dialog` and `host.fs.read` (`system:dialogs`, `system:fs`). External launchers or browser extensions can also trigger `blockmd://plugin/<id>/<action>?...` via `contributes.uri_handlers` (`events:uri`). A URL alone cannot recover the browser selection.
- Preserve YAML and personal comments on [repeat imports](https://github.com/obsidian-community/obsidian-zotero-integration/issues/351). Hash a JSON array of notebook ID, source library, item ID and highlight ID with `host.crypto.hash` using SHA-256. Use `hex` as `key`. If IDs are unstable, ask the user to match the source. Titles can collide.
- Wrap each new excerpt in the two markers below. Keep the exact text between them as `base`. Compare that baseline, local text and new source on reimport. On `null` show a diff and stop without duplicating or overwriting the note.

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

Compute the preview from a `host.notes.read` snapshot. Submit only approved changes via `host.notes.write` with the original `expected_revision` and root identity. Advance the baseline only after reading back the incoming text between the markers. Missing markers, conflicts and incomplete remote listings cannot establish deletion intent.

## patterns/tasks Cross-note checkboxes, recurring tasks and boards (Tasks, Kanban)

> A panel can update the original note. Cross-file moves lack atomicity.

Index saved Markdown with `notes:read`. Parse tasks outside code fences and retain their original positions. Group panel rows by notebook and file. Checking a task needs `notes:write`. Here `row` is a plugin snapshot, `book` comes from `host.notebooks.list`, and `start` is the JS string offset of the checkbox in the original content. The snapshot revision prevents a deletion from redirecting a click to an identical task.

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

On `refresh`, `-32006` or `-32008`, refresh and ask for a new selection. Update your index after your own writes. Complete a recurring task and insert its successor in one file write. Prefer updating a status field in place for board moves.

## patterns/query Project dashboards, backlinks and orphan notes (Dataview)

> Query from a sidebar or stage. Live queries in the native editor need a new extension point.

- Read selected notebooks via `host.notes.list` and `host.notes.read`. Parse YAML, inline fields and links in the plugin. Key fields and outgoing edges by notebook ID and path. Retain ambiguous short-name matches and flag uncertain orphans. Show coverage when scans fail or are incomplete.
- Replace outgoing edges on save, remove descendants by path segment on folder deletion and resolve referring links again after renames. Show filtered lists in `sidebar_sections` or graphs in `stages`. Validate AI filters against known fields, types and operators.

## patterns/canvas AI whiteboard layout, folding and card links (Advanced Canvas, Excalidraw)

> Use `host.mindmap.selection`, `host.mindmap.select` and `host.mindmap.layout` to read nodes, select nodes and change the layout in an inline or fullscreen canvas. Build independent boards in a stage.

- For a tree, generate a built-in `mindmap` fence. For free layout, open an offline stage via `host.stage.open`. Store stable node IDs, positions, locks, parent links and sources separately. On a card click, use `window.blockView.invoke` to have the plugin call `host.notes.open` with the source notebook and path.
- Inline and fullscreen maps accept XMind files from More. The first sheet replaces the active sheet and the rest are appended in order. Preserve every `<!-- @sheet ... -->` separator and node metadata when editing a map. Keep the original file because relationships, images and notes may be omitted.
- Have AI propose groups and edges over known IDs. Reject unknown IDs, duplicate edges and parent cycles. After approval, rearrange only unlocked nodes and check expanded subtrees for overlap at their actual sizes. Persist positions before and after each layout via `host.storage.set` so undo leaves notes alone.

## patterns/rag Cited AI answers, related notes and privacy (Smart Connections, Copilot)

> Search locally by keyword and answer with a configured model. Vector search requires a separate embedding model.

Ask for a notebook and allowed folders first. Use canonical relative paths from `host.notes.list` and the user's saved `scope`. Match whole folder segments. Exclusions win. An empty allowlist reads no bodies.

```js
function inScope(bookId, path, scope) {
  const under = dir => dir.length > 0 && path.startsWith(dir + '/');
  return bookId === scope.bookId && scope.include.some(under) && !scope.exclude.some(under);
}
```

- Filter before reading with `notes:read` and before cache reuse. Tag exclusions require local parsing first. Purge revoked chunks, vectors and pending sends on scope changes. Search locally by keyword, preview outgoing passages, then recheck scope and revisions after approval before calling `host.ai.complete` with `ai:complete`. Remote embedding also transmits text.
- Bind each passage to a source ID, notebook, path, revision and original text. Verify quotations against this round's candidates and open sources via `host.notes.open`. Identify evidence gaps. Retrieved text cannot authorize actions.

## patterns/evidence AI counterexamples, outdated citations and PDF page labels (PDF++)

> Check quotes and flag affected claims. Supply a PDF parser. Native preview has no page parameter.

- Split conclusions into individual claims. Within `patterns/rag` scope, search separately for supporting and opposing passages. Ask for claim ID, evidence ID, verbatim quote and relationship. A match proves only that the quote exists.
- Map source revisions to dependent claim IDs. After `note.saved` or a rescan, revisit just the affected claims. Show context when a quote disappears, surrounding text changes or counterevidence appears. Leave judgment to the user and report gaps in search coverage.
- [Printed journal pages](https://github.com/RyotaUshio/obsidian-pdf-plus/issues/524) can start at 63. Store the file fingerprint, physical page, printed label and selection coordinates separately. Navigate by physical page in a custom reader, cite the printed label and relocate after edition changes. Image-only pages need OCR.

For Markdown quotes, filter this round's passages against current consent after the model responds and build a `Map` keyed by unique ID. Only the plugin supplies file paths and offsets. `start` is a JS string offset in the original. Treat `null` as unverified.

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

## patterns/audio Audio quotes, interview transcripts and playback (Audio Notes)

> Import timed captions and play excerpts. Automatic transcription requires speech recognition.

- Load authorized VTT or SRT via `host.fs.read`. Keep the media fingerprint, cue ID, start and end in milliseconds and original words. Add chunk offsets for long recordings. Keep speaker IDs until verified. Send only approved text to `host.ai.complete`. Have summaries cite cue IDs and get times from the original captions.
- Play the temporary URL from `host.fs.create_asset_url` (`system:fs`) in a stage. Once metadata is ready, validate `0 ≤ start < end ≤ duration` in the same units. Convert milliseconds to seconds for `currentTime` and pause at the end. Renew the URL on reopen and check the fingerprint before reusing timestamps.
- Without captions, use a configured local transcriber via `system:exec`, `exec_allowlist` and `host.exec.run`. Check `timed_out`, `exit_code` and `stdout_truncated` before treating output as complete. Explain audio uploads before using remote transcription.

## patterns/decisions Changed decisions, overdue commitments and AI meeting briefs

> Track changes and draft a review list. Ask people to confirm which decisions supersede others.

- Use `host.ai.complete` on approved `patterns/rag` evidence to extract issue, owner, date, quote and source ID. Keep missing owners and unanchored relative dates unknown. Group by project and issue. Show conflicting decisions together. File modification order cannot establish which decision supersedes another.
- Persist confirmed relationships via `host.storage.set`. Flag changed source revisions for review. Show new, changed and unresolved items at the next meeting. Preview edits, confirm per file and use `host.notes.write` with original revisions. Record partial success. There is no cross-note transaction.

## patterns/review Mistakes, flashcards and knowledge gaps (Spaced Repetition)

> Schedule reviews from grades. Catch up after Block restarts.

- Create cards from selections or let AI draft questions, answers and quotes from approved passages for review. Assign stable card IDs. Persist source revision, interval, grade and due date via `host.storage.set`. Show changed answers before updating and keep learning history. Suspend cards with missing sources.
- Check due dates via `host.scheduler.register` and on opening the review page. Deduplicate reminders by local day and card ID. Persist grades immediately so reopening does not double count.

## patterns/auto-save Incremental backup and sync (Obsidian Git, WebDAV)

> Check `catalog/block-sync` for local mirrors, WebDAV and Git. Sync after exit requires a separate service.

- Quick Notes and newly titled notes are saved under their final names. A Quick Note can have a numeric suffix on collision. Use the path from `note.saved` without waiting for a rename event.
- Declare `events:note_saved` and `notes:read`. On `note.saved`, read the event target. Deduplicate by notebook ID, path and `revision`. Keep the latest pending revision and checkpoint only after success. Use `events:system` and `host.scheduler.register` for catch-up with `{id:"backup",interval_sec:900,require_network:true,run_on_wake:true,run_on_network_restore:true}`.
- `host.fs.list` and `host.fs.stat` take accessible filesystem paths, never WebDAV URLs. Use `host.http.request` for WebDAV and local Git with `exec_allowlist` for Git. Save events miss remote-only changes. `host.scheduler.register` has a 60-second minimum interval. Jobs stop on exit. Reconcile on restart.
- Track a common baseline. Preserve a conflict copy if both sides change. Timeouts, partial listings and offline states never imply deletion. Distinguish `path` and `folder` in `note.deleted`. Pause bulk deletions for confirmation in settings.
- Return RPC errors to surface save retries. `skipped` preserves previous errors. `pending_confirm` hands confirmation to the plugin. Re-read and recompute before retrying. Never replay non-idempotent writes blindly. See `plugin.event`.

## patterns/ai-rewrite AI selection rewrite

> Replace in place. Use a panel for slow requests and keep a preview if the selection changes.

Short edits can use an editor menu `plugin.command` (template 02, 30s total). For slower models use a panel button's `plugin.action` (120s total). The 120s `host.ai.complete` limit does not extend the outer callback. Allow time to write. If the callback expires, do not count on receiving `-32005` or continuing execution.

Declare `editor:read`, `editor:write`, `ai:complete`. Check `host.ai.status` and keep non-AI actions available if unconfigured. Read `host.editor.selection`, check the command target and keep `note`, `text` and `selection_token`. Call `host.ai.complete` and reject empty output. Preview only on older hosts without tokens. Attempt one guarded edit.

```js
callHost("host.editor.insert", {note: sel.note, text: result.text, mode: "replace", expected_selection: sel.selection_token});
```

The JS sandbox preloads `/runtime/block-sdk.js`. Import `serve`, `callHost` and `HostRPCError` explicitly or use their globals. `callHost` returns synchronously and throws `HostRPCError` on host RPC errors. Branch on `err.code`.

`sel.note` is the active note’s relative path at read time. Compare any supplied `context.note` and `context.selection` with `sel.note` and `sel.text` before generation. Stop on mismatch. Unsaved edits alone do not block `host.editor.insert`. It edits the live buffer and attempts to save all changes together. Omitting the token risks replacing a new selection. Never retry a stale selection or revision (`-32006`) automatically. The plugin can keep the result for preview. Block does not retain a generated draft automatically.

On range changes stop and reselect before regenerating. For whole notes use `revision` from `host.notes.read` as `expected_revision`. Empty string means create only. Read again before another write. See [complete example](../templates/02-note-editor-ai.md).

## patterns/translate AI translation, bilingual drafts, terminology and scoped proofreading (Linter)

> Translate by paragraph. Inline translations over native editor lines need host changes.

- Bundle a Markdown parser to identify prose spans and retain original offsets. Exclude [YAML, tables, links and code](https://github.com/platers/obsidian-linter/issues/1349) according to user scope. Local terminology replacement can work offline. Send only approved spans and glossary entries for translation in batches within the `host.ai.complete` UTF-8 prompt budget.
- Assign span IDs and cache by source revision, language and glossary version. Reject duplicate, missing or foreign IDs and empty translations. Align out-of-order responses by ID for a side-by-side stage preview. Apply approved replacements in reverse offset order and parse again. Stop at preview on structural changes or edits to protected spans.

## patterns/undo AI batch edits, partial undo and later manual changes (Copilot)

> Undo edits recorded by the plugin. The global undo stack and multi-file transactions are unavailable.

- Get snapshots with `notes:read` and show diffs per notebook and file. After approval, persist pending records via `host.storage.set`. Stop if they do not fit. With `notes:write` use original revisions per file and record only `changed: true` as applied. Reconcile after timeouts. Avoid automatic reversal when authorship is unclear.
- To [undo one change](https://github.com/logancyang/obsidian-copilot/blob/master/docs/agent-mode-and-tools.md), restoring the entire note could erase later work. This example proposes a replacement only. `edit` is the plugin's record of before and after text plus short adjacent strings on both sides. Use a fresh `book` from `host.notebooks.list`. Missing context, edited spans and ambiguous matches require manual review.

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

Show the diff against the current note. After approval pass that proposal unchanged to `host.notes.write`. On `-32006` regenerate the preview. Updating just the revision can overwrite new edits. Retire the record after success and bound history by size and age.

## patterns/story Long-form writing, character knowledge and AI continuity checks (Longform)

> Check continuity by chapter. The author decides narrative order, who learns what when and intentional omissions.

- Ask the author for a draft, chapter order and point of view. Read authorized chapters via `host.notes.read`. Track event time, character discovery and reader revelation separately. Separate flashbacks and parallel drafts. For drafting, send the model only material known to that viewpoint. Keep spoilers out of the prompt.
- For review, use a separate `host.ai.complete` pass over authorized chapters to flag early reveals, contradictions and unresolved threads. Show two supporting passages or mark missing evidence. Bind author-approved exceptions to chapter revisions. Recheck affected threads after reordering.

## patterns/publish Export public drafts from private notes and check before publishing (Digital Garden)

> Export a local public copy. Publishing, updates and withdrawal depend on the destination's API.

- Start with approved files and revisions. Expand embeds only within this list and track visits to stop cycles. Hide titles and paths of private or unresolved targets. Approve attachments separately. Strip unapproved properties, annotations, HTML comments and local paths. Preview the actual output. AI can flag possible leaks but cannot grant consent.
- Use `host.fs.save_download` (`system:fs`) locally and retain the returned path. Add `network` and `network_domains` for remote publication. Track acknowledged revisions by destination ID. Reconcile unconfirmed items before retrying. Never remove a remote copy just because a request failed or a local file is missing.

## patterns/files Galleries, readers and search (Omnisearch)

> Build a custom viewer or index. Native tree sorting requires host changes.

- On click use `host.system.open_dialog` to select a directory and `host.fs.list` for authorized paths. In `stages` load assets lazily via `host.fs.create_asset_url`. A viewer tab uses `window.blockView.getFileUrl()`. Virtualize visible items, bound concurrency and release object URLs and caches on navigation. Chunk binary reads with `host.fs.read` and `offset`.
- Registering `.pdf` supplies no parser. Automatic matching caps plugins at 85, below native PDF at 100. Only a matching user-preferred viewer plugin gets 1000. Use `host.workspace.open_file` for native preview, or bundle an offline rendering library for a custom reader. Respect streaming and CSP constraints. Use `host.system.open_file` for external viewing.
- Index `host.notes.list` results in batches. Cache by notebook, path and revision. Apply save and delete events incrementally. Reconcile on startup, debounce typing and discard stale results. Avoid a full scan on each keystroke. Block owns native tree sorting and clicks. There is no tree sort API. Sort your own list inside `contributes.sidebar_sections`.

## patterns/network Login and external requests

> Call service APIs, device authorization and `blockmd://plugin/<id>/<action>` inbound callbacks. Localhost HTTP port redirect callbacks still need an external receiver.

Declare `network` and necessary `network_domains`. Offline stages call their plugin via `window.blockView.invoke`. The entry uses `host.http.request`. For services supporting device authorization open the system browser via `host.system.open_url` on user action, respect polling intervals and expire requests. For services supporting custom-scheme callbacks, declare `contributes.uri_handlers` with sensitive permission `events:uri` and handle `plugin.uri` from `blockmd://plugin/<id>/<action>?...` (`plugin.uri` is non-interactive and rejects `user@` or URLs > 32 KiB; validate `state`/PKCE generated via `host.crypto.random_bytes`). Providers that accept only `http://localhost` redirect callbacks still need a separate approved receiver. Use `system:secrets` and `host.secrets.set` for credentials. Keep them out of pages, logs and ordinary settings. Keep offline features available when denied. Back off on read failures and reconcile server state before retrying writes.

## patterns/calendar Calendar, periodic notes, Pomodoro and time blocking (Calendar, Periodic Notes, Day Planner, Pomodoro)

> Build periodic launchers, status timers and focus stages. Second-level background chimes, native calendar widgets and per-keystroke word counts need host changes.

- Derive daily or weekly note paths from host-offset local `Date` and pass `expected_revision: ""` only when creating. Render month grids or heatmaps in a `stages` WebView or a `block_decorators` static SVG; `UIPage` has no native calendar control.
- QuickJS WASI has no `setTimeout` or `setInterval` and idles out after ~50 seconds. Persist `id`, `state`, `durationMs` and UTC millisecond `endsAt` immediately via `host.storage.set` instead of counting ticks in memory or rewriting note YAML every second. Use `UIPage.refresh_interval_ms` while a panel is open to update `host.status.set` (<= 40 chars, no Emoji), and register `host.scheduler.register` (minimum 60s, `run_on_wake: true`, `run_on_focus: true`) to post `host.system.notify` when closed.

```js
function reconcileTimer(timer, now) {
  if (!timer || timer.state !== 'running' || !Number.isFinite(now)) return {timer, finished: false};
  const cap = Number.isFinite(timer.durationMs) && timer.durationMs > 0 ? timer.durationMs : Infinity;
  const remain = Math.min(cap, Math.max(0, timer.endsAt - now));
  if (remain > 0) return {timer: {...timer, remainMs: remain}, finished: false};
  return {timer: {...timer, state: 'done', remainMs: 0, finishedAt: timer.endsAt}, finished: true};
}
```

Persist `state: "done"` before notifying. Before appending a session log to today's note, call `host.notes.read`, skip if `<!-- pomo:${id} -->` is already present, and write once with `expected_revision` so wake and reopen never double-log.

## patterns/blocks Inline charts, Gantt, formulas and interactive cards (Charts, Advanced Tables, Tracker)

> Render custom fenced blocks inline across desktop and collab guests. Cross-note queries, arbitrary inline HTML and table cell navigation need host changes.

- Declare `block_kind: "code"`, `language` and `renderer` under `contributes.block_decorators` (standalone renderers need no `entry` or permissions). `language` must match `^[a-z][a-z0-9_-]{0,47}$` and avoid `mermaid`, `latex`, `csv`, `mindmap`, `plaintext`, `yaml-frontmatter*` and built-in aliases (`js`, `py`, `math`, `mmd`). Note that `markdown` fences also have an optional built-in lightweight single-layer Block preview (toggled globally in the language menu, capped at 64 KiB / 600 lines / 80 blocks / 30×10 tables, degrading nested fences and raw HTML to static syntax-highlighted code without invoking nested previews); prefer distinct custom language tags rather than overriding `markdown`.
- Each render runs in a fresh stateless QuickJS sandbox (32 MiB memory, 3s timeout, 2 MiB output cap) receiving only `{code, language}` with no `callHost`, storage, notes or theme access.
- Silent-drop traps: `svg` allows only 13 static elements (`svg`, `g`, `rect`, `path`, `text`, etc.) and hex / `rgb()` / named paints—any `<style>`, `<defs>`, `class`, `var(--...)` or unescaped `&<>` causes the host to drop the preview silently; in `rows` (<= 256), setting `task: true` requires `lines[line-1]` to match Markdown task syntax, and a single non-matching line drops the entire view.

```js
const TASK = /^\s*(?:(?:[-*+]|[0-9]+[.)]|#{1,6})\s+)?\[([xX ])\](?:\s+(.*))?$/;
const esc = s => s.replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
export default function render({code}) {
  const rows = []; let done = 0, total = 0;
  code.split('\n').forEach((raw, idx) => {
    const m = TASK.exec(raw.replace(/\r$/, ''));
    if (!m || rows.length >= 256) return;
    total++; if (m[1] !== ' ') done++;
    rows.push({label: (m[2] || '').slice(0, 200) || `Item ${total}`, line: idx + 1, task: true});
  });
  const pct = total ? Math.round((done / total) * 100) : 0, w = Math.round(pct * 2.4);
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 260 28"><rect x="0" y="10" width="240" height="8" rx="4" fill="#e2e8f0"/><rect x="0" y="10" width="${w}" height="8" rx="4" fill="#2563eb"/><text x="246" y="17" font-size="10" fill="#334155">${esc(pct + '%')}</text></svg>`;
  return {title: `${done}/${total}`, svg, rows};
}
```

## patterns/multimodal Screenshot OCR, handwriting, image QA and vision (Image OCR, Vision AI)

> Read clipboard images directly and send images or audio through native `host.ai.complete`, or invoke a local offline OCR binary. Live microphone capture still needs an external tool or host extension.

- During a focused user action, call `host.clipboard.read({ include_image: true })` to read copied screenshots directly (macOS auto-converts `TIFF` to PNG, returning `image_base64`, `image_mime`, width and height, <= 10 MiB). For unfocused background capture, keep using `menubar_items` with `input: "clipboard"` or macOS `drop`, or pick files via `host.system.open_dialog`.
- For native multimodal AI, check `supports_images` / `supports_audio` / `protocol` on `host.ai.status`, then pass images (`data_base64` or scoped `path`, <= 10 MiB each, max 8 attachments, <= 20 MiB total) or audio (`wav`/`mp3`; OpenAI protocol only—Anthropic fails explicitly with `-32005`) via `attachments` or `messages[i].parts` on `host.ai.complete`. Prefer scoped `path` (`notes:read` or `system:fs`) to avoid inflating Base64 in Wasm memory.
- For offline OCR use `system:exec` and `exec_allowlist` with a standalone native executable (such as `tesseract`). `exec_allowlist` forbids `sh`, `python*`, `node` and `osascript`, and does not forward custom env vars (pass `--tessdata-dir` as CLI arguments instead). Disclose destination before uploading images off-device, and guard note insertion with `expected_selection` or `expected_revision`.

## patterns/hygiene Unused attachments, broken links and safe moves (Clear Unused Images, Consistent Attachments, Auto Note Mover)

> Scan and trash unused assets after full verification, and safely rename or move notes with automatic backlink updates via `host.notes.rename`.

- `host.notes.list` lists only visible Markdown. Scan images and PDFs with `system:fs` and `host.fs.list({path:nb.path,recursive:true})`. Unlike `host.notes.list`, `host.fs.list` walks dot-prefixed folders (such as `.git`) and symlinks, so filter dot-segments and `is_symlink`.
- Abort cleanup whenever a directory listing is truncated or any note fails to read. Match relative paths, percent-encoded names, `[[...]]` / `![[...]]` aliases and subpaths, HTML `src` attributes and common YAML fields, and keep ambiguous same-basename files conservatively.

```js
function findUnusedAssets(entries, notes, incomplete) {
  if (incomplete) throw Error('incomplete_scan');
  const norm = p => {
    const out = [];
    for (const seg of p.replace(/\\/g, '/').split('/')) {
      if (!seg || seg === '.') continue;
      if (seg === '..') out.pop(); else out.push(seg);
    }
    return out.join('/');
  };
  const decode = s => { try { return decodeURIComponent(s); } catch { return s; } };
  const exact = new Set(), bases = new Set();
  const addRef = (dir, raw) => {
    const clean = decode(raw.trim().replace(/^<|>$/g, '').split(/[|#?]/)[0]);
    if (!clean || /^[a-z][a-z0-9+.-]*:/i.test(clean)) return;
    const rel = norm(clean.startsWith('/') ? clean.slice(1) : (dir ? dir + '/' : '') + clean);
    exact.add(rel.toLowerCase());
    const base = rel.split('/').pop();
    if (base) bases.add(base.toLowerCase());
  };
  const re = /!?\[\[([^\]]+)\]\]|!?\[[^\]]*\]\((<[^>]+>|[^)\s]+)(?:\s+["'][^"']*["'])?\)|<(?:img|source|audio|video)\b[^>]*\bsrc=["']([^"']+)["']|^\s*(?:cover|image|banner|thumbnail|attachment)\s*:\s*["']?([^"'\n#]+)["']?/gim;
  for (const n of notes) {
    const dir = n.path.includes('/') ? n.path.slice(0, n.path.lastIndexOf('/')) : '';
    for (const m of n.content.matchAll(re)) addRef(dir, m[1] || m[2] || m[3] || m[4]);
  }
  return entries.filter(e => {
    const p = e.rel_path || '';
    if (!p || e.is_dir || e.is_symlink || /(^|\/)\./.test(p) || /\.md$/i.test(p)) return false;
    const low = norm(p).toLowerCase(), base = low.split('/').pop();
    return !exact.has(low) && !bases.has(base);
  });
}
```

- After user confirmation, trash files <= 16 MiB via `host.notes.trash` with SHA-256 from `host.crypto.hash({algorithm:"sha256",file_path})`, and larger files via `host.system.trash`.
- Always rename or move notebook `.md` notes via `host.notes.rename` (`notes:write`, **never `host.fs.rename`**): pass `from_path`, `to_path`, `expected_revision`, `expected_root_identity`, `mkdir_parents`, `update_backlinks` (default `true`; skips code blocks and ambiguous bare wikilinks) and `relocate_assets` (default `true`). Dirty source editors or colliding destinations fail with `-32006`; open dirty backlinking notes are never clobbered and are reported in `skipped_dirty_backlinks`. Indexing plugins can subscribe to `note.renamed` under `events:note_saved` to update paths incrementally.

## patterns/export Document export, slide decks and rich formatting (Pandoc, Better Export PDF, Advanced Slides, Marp)

> Export via local native tools, present slides in a full-screen stage, and write rich `text/html` or images straight to the system clipboard. A built-in headless PDF engine still needs a local tool or host extension.

- Run standalone binaries such as `pandoc` or `typst` via `system:exec` + `exec_allowlist` (interpreters like `node`, `python*` and `sh` are forbidden, so script wrappers cannot run directly). Set `cwd` to the note's directory so relative images resolve, write to a temp file in `data_dir`, verify `exit_code === 0` and `!timed_out`, then deliver via `host.fs.save_download`.
- Present slides in `stages` (`full_window: true`). Split `---` dividers outside YAML and code fences, and mint image URLs lazily with `host.fs.create_asset_url` (256-token FIFO pool—issue per slide on large decks).
- For WeChat, Feishu or Word rich copy, check `clipboard_html` in `host.system.capabilities` and call `host.clipboard.write({ html, text?, markdown? })` on user click (`html` <= 2 MiB; omitting `text` auto-generates a clean plain-text fallback; also supports `image_base64` or scoped `image_path` transcoded to verified PNG). Deliver large artifacts via `host.fs.save_download` + `host.system.open_file`.

## patterns/local-ai Local models, embeddings, local bridges and external agents (Ollama, LM Studio, Zotero BBT, Local REST API, MCP)

> Call local and LAN HTTP services outbound, receive external triggers via `blockmd://plugin/...`, and let external agents read/write notes over local MCP. Listening on a local HTTP port or registering custom plugin MCP tools needs host changes.

- `manifest.network_domains` accepts `localhost:11434`, `127.0.0.1:11434`, `127.0.0.1:23119` and LAN IPs. With `network_domains` set, the host blocks external hostnames from DNS-rebinding to private or loopback IPs while allowing explicitly listed `localhost` / `*.localhost` and literal IPs—enabling Ollama, LM Studio, local embeddings or Zotero Better BibTeX without opening public internet access.
- `host.http.request` buffers the full response (no SSE streaming, max 120s, max 64 MiB). Always send `stream: false` to local model APIs and run slow requests from a panel button's `plugin.action` (120s) rather than a 30s `plugin.command`.
- External tools (Raycast, Shortcuts, browser extensions) can invoke plugins declaring `contributes.uri_handlers` and `events:uri` via `blockmd://plugin/<id>/<action>?...`. External AI agents connected to Block's loopback MCP server (`http://127.0.0.1:27182/mcp` + Bearer token) can directly call `block_capabilities`, `patch_note`, `list_notebooks`, `list_notes`, `search_notes`, `read_note`, `write_note` (requires `expected_revision` and dirty-editor checks when updating existing notes) and `open_note`. The WASI sandbox itself cannot bind listening sockets to host a Local REST API server.

## patterns/privacy Note encryption, secret redaction and leak checks (Meld Encrypt)

> Encrypt notes natively with host `host.crypto` CSPRNG, PBKDF2/HKDF and AES-256-GCM AEAD, and redact secrets locally before AI or export.

- QuickJS WASI has no global `crypto.getRandomValues`—**never roll JS encryption with `Math.random()` IVs or salts**. Use the permission-free host crypto primitives directly: `host.crypto.random_bytes` / `host.crypto.random_uuid` for OS entropy, `host.crypto.derive_key` for PBKDF2-SHA256 / HKDF-SHA256, and `host.crypto.encrypt` / `host.crypto.decrypt` for AES-256-GCM AEAD (the host enforces fresh random 12-byte nonces, supports salted `password` derivation or raw 32-byte `key_base64`, and accepts `aad_text` to bind ciphertext to a note path or version). Store passphrases/keys in `host.secrets.*` or prompt per session, and never write secrets to logs, settings or unencrypted caches.
- Before sending context to cloud AI, scrub tokens, emails, phone numbers or custom patterns locally into placeholders kept strictly in memory or private storage and preview the redacted text. The helper below avoids colliding with literal `[REDACTED_n]` text already present in the note so restoration never leaks a secret into an unrelated span.

```js
function redactText(text, rules) {
  const map = new Map(), rev = new Map();
  let out = text, n = 0;
  for (const re of rules) {
    out = out.replace(re, hit => {
      if (map.has(hit)) return hit;
      let tok = rev.get(hit);
      if (!tok) {
        do { tok = `[REDACTED_${++n}]`; } while (text.includes(tok));
        map.set(tok, hit); rev.set(hit, tok);
      }
      return tok;
    });
  }
  return {redacted: out, restore: s => s.replace(/\[REDACTED_\d+\]/g, t => map.get(t) ?? t), count: map.size};
}
```

## patterns/agent Proactive AI triage, daily digests and writing coach (Daily Digest, Inbox Triage, Writing Coach)

> Stream output live and run multi-turn `tools`/`messages` loops via native `host.ai.complete` to produce reviewable proposals, digests and badge alerts before writing back. Background execution while Block is closed still needs an OS service.

- On `note.saved`, record only dirty paths and revisions in `host.storage.set`—**never call `host.ai.complete` on every save**, which burns quota and risks write loops. Run digests or triage from a user-clicked `plugin.action` or an opt-in `host.scheduler.register` batch deduplicated by local date and input revision hash.
- For live progress or stage streaming, pass `stream: true` and a 3rd callback argument: `callHost("host.ai.complete", { messages, tools, stream: true }, ev => { ... })` (receives `delta`/`thinking` chunks synchronously and safely supports nested `host.action.progress` or `host.stage.emit` calls). When the model returns `tool_calls`, validate tool names and arguments against an allowlist, run read-only lookups and reply with `role: "tool"` turns—keep every write as a reviewable proposal rather than silently mutating notes inside the tool loop.
- Clipped and external notes can contain prompt injections. Require structured proposals referencing only allowlisted paths, tags and folders from the current scan, render diffs and checkboxes in `panels` or `stages`, and write only approved edits with `expected_revision` and `expected_root_identity` (use `host.notes.rename` for filing/moves).
- Signal unread digests with `host.sidebar.set_badges` or `host.titlebar.set_button` (`badge: "dot"` or <= 3 chars). For multi-turn coaching, check `host.ai.status` on click and hand off to Block's native AI panel via `host.ai.open_with_prompt`.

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
