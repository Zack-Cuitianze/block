<!-- ai-guide:skip-start -->
# Reference 02 · Manifest, Declarative UI & Host Contributions Schema

> [← Full Host API Reference](host-api-reference.md) · [L0 Master Map](../00-architecture-and-router.md) · [Install, Debug & Store →](install-debug-and-store.md)

---
<!-- ai-guide:skip-end -->

Exhaustive field-by-field reference for `manifest.json`, local-dev vs public-store validation tracks, all 16 `UIItem` controls, all `manifest.contributes` surfaces, `plugin.command` context fields, `window.blockView`, and declarative language grammars.

---

## 1. Directory Layout & Complete `manifest.json` Schema

Place `manifest.json` at the plugin root alongside the entry file or static assets (pure `block_types`, `languages` packs, offline `file_viewers` and standalone `block_decorators` with `block_kind: "code"` may omit `entry`; **`themes` plugins require `entry`**; single-file tools may embed `/* @block-plugin {...} */` at the top of `main.js` for paste installation).

```json
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "example-sync",
  "category": "tools",
  "name": { "zh": "示例同步", "en": "Example Sync" },
  "version": "1.0.0",
  "author": "Your Name",
  "repo": "your-org/example-sync",
  "summary": {
    "zh": "把笔记同步到网盘或 Git 仓库，换设备也能接着看。",
    "en": "Sync your notes to WebDAV or Git so they stay up to date across devices."
  },
  "entry": { "js": "main.js" },
  "permissions": ["notes:read", "notes:write", "network", "events:note_saved"],
  "network_domains": ["dav.example.com"],
  "permission_reasons": {
    "notes:read": { "zh": "查看哪些笔记有改动，准备同步。", "en": "Check which notes changed for syncing." },
    "notes:write": { "zh": "把同步过来的新内容存进本地笔记本。", "en": "Save synced updates into local notebooks." },
    "network": { "zh": "连接网盘或 Git 仓库上传和拉取笔记。", "en": "Connect to your WebDAV server or Git repo." }
  },
  "surfaces": ["settings_page"],
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16Z"],
    "stroke_paths": ["M7.5 10.5A5 5 0 0 1 16.2 8.5", "M16.5 13.5A5 5 0 0 1 7.8 15.5"],
    "accent_paths": ["M16.5 5.8V8.8H13.5", "M7.5 18.2V15.2H10.5"]
  }
}
```

### 1.1 `manifest.json` Field Constraints

| Field | Required (Strict) | Type & Exact Constraints |
| --- | --- | --- |
| `app` | Yes | Literal `"blockmd"` |
| `schema_version` | Yes | Literal integer `1` |
| `id` | Yes | String matching `^[a-z0-9][a-z0-9-]{1,47}$`; cannot be reserved ID `block-diagnostics` |
| `version` | Yes | Matches `^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$` and valid SemVer (`golang.org/x/mod/semver`; no `+build`, leading zeros, or empty prerelease tags) |
| `name` | Yes | `LocalizedText` (both `zh` and `en` non-empty, zero Emoji) |
| `author` | Yes | Non-empty string, zero Emoji |
| `summary` | Yes | `LocalizedText` (`zh <= 80` runes, `en <= 140` runes, zero Emoji); plain user-facing copy, no internal implementation details or disclaimers |
| `category` | Recommended (required for language) | 5 display tabs: `"appearance"`, `"edit"`, `"organize"`, `"ai"`, `"tools"` (default if omitted); plus `"language"` (hidden from main tabs, shown in search/installed). Retired `"sync"` / `"publish"` map to `"tools"`; official plugins must specify a current category |
| `entry` | Yes unless pure declarative | Exclusively `{"js": "main.js"}` (`.js`/`.mjs`, ES module in embedded `quickjs-ng` + `/runtime/block-sdk.js`) or `{"wasm": "plugin.wasm"}` (WASI Preview 1, `.wasm <= 32 MiB`). **`entry.command` is retired and rejected (including `null`)**. Relative path inside plugin dir, no whitespace, no `..` substring anywhere, no `\`/`:`/symlinks. Pure `block_types`, `languages`, offline `file_viewers` and standalone code renderers may omit it (`themes` requires `entry`) |
| `surfaces` | No | Only `["settings_page"]` or `[]` (other surfaces derive automatically from `contributes`) |
| `permissions` | No | Deduplicated array of **31 valid permissions** across 3 tiers (see §1.2) |
| `network_domains` | No | `<= 64` entries (case-insensitive dedup) restricting `host.http.request` targets and redirects: exact host (`"api.example.com"`), explicit host:port (`"127.0.0.1:8080"`), or single-label wildcard (`"*.example.com"`, subdomains only). No scheme/path/whitespace. Runtime always blocks unspecified, link-local, and `0.0.0.0/8`; when set, non-literal/non-`localhost` domains resolving to private/loopback IPs are also blocked |
| `exec_allowlist` | No | `<= 8` case-sensitive bare binary names from host `PATH` (`^[a-zA-Z0-9._-]+$`, no `.`/`..`/separators). Forbidden shells/interpreters (checked lowercase after stripping `.exe`/`.cmd`/`.bat`/`.com`): `sh`, `bash`, `zsh`, `dash`, `fish`, `cmd`, `powershell`, `pwsh`, `python`, `pythonw`, `py`, `pyw`, `node`, `perl`, `ruby`, `osascript`, and `^(pythonw?\|pyw?)[0-9]+(\.[0-9]+)*$` |
| `contributes` | No | Host UI, URI route, file viewer, and language contributions (**23 types**, see §4) |
| `icon` | Yes | `DuoIconSpec`: `view_box` fixed `"0 0 24 24"`, `>= 1` `stroke_paths`, optional `fill_paths`, `accent_paths` & `accent_fill_paths` (**4 layers `<= 16` paths combined**, `<= 4096` bytes total, `<= 256` commands/path starting with `M`/`m`; note `UIIcon` uses the first 3 layers only) |
| `repo` | No | GitHub slug `"owner/repo"` (`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`), must match actual repo on Store |
| `permission_reasons` | No | `map<Permission, LocalizedText>`, keys must be in `permissions`; `zh <= 80`, `en <= 140` runes, zero Emoji; shown in permission dialogs and Store pills |
| `beta` | No | Boolean, default `false` (omit for stable releases; use only while UX/storage schema is unstable and real-device verification is incomplete) |

### Optional `ai` capability descriptions

```json
{"ai":{"capabilities":[{"id":"sync","description":"Sync configured notebooks","entry":"settings","requires_configuration":true,"side_effects":["network","file_write"]}]}}
```

Top-level `ai.capabilities` accepts 1–32 entries. Unique IDs and up to 16 optional `side_effects` labels match `^[a-z][a-z0-9_-]{0,31}$`. Use a nonblank single-line `description` of up to 240 characters. `entry` accepts `settings` with `settings_page` and no command, or `command` with `command` pointing to a declared non-hidden command. `requires_configuration` is an optional boolean. Metadata cannot register actions or grant permission. Omit `ai` for older strict hosts that reject the field.

### 1.2 All 34 Permissions Across 3 Tiers

1. **5 Sensitive Groups (19 permissions — prompt user on first install or escalation)**:
   - **Notes & Editor (7)**: `table:read` (read grids), `table:write` (edit cells and axes), `notes:read`, `notes:write`, `notes:path` (host absolute path in `plugin.command` `context.file`), `editor:read`, `editor:write`
   - **System Credentials (1)**: `system:secrets` (per-plugin OS keychain / credential store)
   - **Clipboard (2)**: `system:clipboard_read`, `system:clipboard_write`
   - **System Files & External Actions (8)**: `commands:execute` (invoke built-in or shared commands), `system:trash`, `system:open` (open URLs, reveal files, or open safe allowlisted docs externally), `system:dialogs`, `system:fs` (`host.fs.*` & `create_asset_url`), `system:exec`, `ai:complete`, `events:uri` (inbound `blockmd://plugin/<id>/<action>` deep links delivered to `plugin.uri`)
   - **Network (1)**: `network` (`host.http.request`, paired with `network_domains`)
2. **Silent Event Subscriptions (3 permissions — no consent prompt)**:
   - `events:note_saved` (`note.saved` / `note.deleted` / `note.renamed`)
   - `events:system` (`system.wake`, `network.changed`, `app.focus`, `notebook.renamed`, `notebook.removed`, and `host.scheduler.*`)
   - `events:workspace` (`file.saved`, `note.opened`, `theme.changed`, `locale.changed`; delivered only to already-running sandboxes)
3. **Default-Allowed Permissions (12 permissions — uniformly exempted from explicit declaration)**:
   - `storage`, `system:notify`, `system:badge`, and all 9 `ui:*` permissions (`ui:titlebar`, `ui:settings`, `ui:commands`, `ui:panels`, `ui:status`, `ui:notify`, `ui:sidebar`, `ui:appearance`, `ui:menubar`).
   - **Uniform exemption**: All `ui:*` permissions (including `stages`, `themes`, `ignored_dirs`, and `block_decorators`) are uniformly auto-allowed without requiring explicit declaration in `manifest.permissions` (existing declarations remain valid; remove matching `permission_reasons` keys if removing redundant permissions). Pure language extensions require `permissions: []`.

### 1.3 Runtime, Timeouts & Size Limits

- **Off-heap linear memory**: `wazero` allocates OS off-heap linear memory (Unix `mmap`/`mprotect`, Windows `VirtualAlloc`), reserving 4 GiB virtual address space and committing on demand up to **3 GiB** (49,152 pages) per instance, gated by an OS physical headroom guard (`>= 1 GiB` remaining free RAM). Keep `--stack-size 1024` (~2 MiB Wasm C stack—**never raise or set `0`**); QuickJS single string cap `2^30 - 1` (~1 GiB; Base64+JSON inflates 4×–6×); host stays at `GOMEMLIMIT=256 MiB`; normal sandboxes evict after `50s` idle, resident plugins holding `> 256 MiB` idle `60s` recycle silently (**exempt while an active Stage/Dialog/panel/polling is open**—close unused Stages).
- **Allowed env vars**: `BLOCK_PLUGIN_ID`, `BLOCK_DATA_DIR`, `BLOCKMD_PLUGIN_ID`, `BLOCKMD_DATA_DIR`, `BLOCKMD_DOWNLOADS_DIR` (host absolute paths to pass to `host.fs.*`; WASI mounts only read-only `/plugin` and `/runtime`; last 64 KiB of `stderr` kept).
- **Protocol & asset ceilings**: `stdout` line `128 MiB`; max `8` concurrent in-flight `host.*` calls (**exceeding triggers `rt.abort()` killing the sandbox**; notification-only `host.action.progress` excluded); `state.json` `32 MiB`; note read/write `16 MiB`; `host.editor.insert` `4 MiB`; `host.stage.open/emit` `16 MiB`; `web/` streams via `http.ServeContent` with no 4 MiB or 128-file hard cap; `host.fs.read`/`write` remove the 64 MiB cap with chunking and `host.fs.list` supports pagination; `manifest.json <= 256 KiB`; install archive download `<= 64 MiB`, single file `<= 32 MiB`, unpacked total `<= 256 MiB` (`<= 320 MiB` tar stream), `<= 8192` entries, path `<= 1024` bytes / `< 32` depth, no symlinks.
- **Timeouts**: initial render `15s`, edit preview `8s`, polling `5s`, `plugin.command` `30s`, `events:workspace` `5s`, page `plugin.action` `120s` (toast action `30s`), `events:note_saved` `45s` (`135s` with `network`/`system:fs`), `events:system` `15s` boot + `45s` (`120s` with `network`/`system:fs`/`system:exec`), host response chunked write resets `5s` write deadline, `plugin.shutdown` `2s` (+ pipe reap).

---

## 2. Local Dev Lenient Mode vs Public Store Strict Mode

Block applies lenient decoding on the **local development track** (paste install, `apps-dev/`) while preserving strict gates for the **public Store and `block-plugin-check`**:

| Rule | Local Dev Track (Paste / `apps-dev/`) | Public Store / `block-plugin-check` |
| --- | --- | --- |
| Unknown fields / duplicate keys / extra `permission_reasons` | Downgraded to Warning (does not reject) | Strict `DisallowUnknownFields` & no duplicate keys (rejected) |
| Emoji in static UI copy | Downgraded to Warning | Strictly rejected |
| Single-string localized fields | `name`, `summary`, `contributes.*.title\|tooltip\|text\|empty_placeholder`, `languages[].name`, `permission_reasons` accept strings → `{zh: s, en: s}` (missing side mirrored) | Bilingual `{zh, en}` required (`-bilingual` enforces pure English `en`) |
| External JSON assets (`grammars/*.json` / `themes/*.json` / `pack.json`) | **Always strict** (`DisallowUnknownFields`, no lenient track) | Strict |
| Missing metadata & `entry` shorthand | Auto-fills missing `app`/`schema_version`/`version`/`author`/`summary`; string `entry: "main.js"` → `{js\|wasm}`; missing `icon` → built-in default duo icon | All core fields, object `entry`, and `"0 0 24 24"` SVG icon required |
| Windows `\` paths (`entry.js` / `web/`) | Normalized automatically to `/` | Backslashes `\` and `:` rejected |
| `ui:*` permissions | Uniformly exempted from explicit declaration | Uniformly exempted system-wide; omit redundant entries to clear `[WARN]` |
| `UIPage` lenient decoding (`DecodePageLenient`) | Ignores unknown fields (incl. `UIIcon`); fills empty `title`/`card.id`/control defaults; button missing `variant` → `"secondary"`; `log_list` `empty_text` may be empty; `"true"`/`"false"` coerced to bool | Strict `DisallowUnknownFields`, required fields & exact JSON types enforced |
| `plugin.action` `message` field | Falls back to `status` unconditionally across all tracks when `status` is omitted | Falls back automatically, though setting `status` is recommended |
| `serve(async ...)` handlers | Sync and `async` both natively supported | Sync and `async` both supported |
| WebView DevTools | Enabled automatically for `file_viewers` & `stages` | Disabled |
| `README.md` / `README.en.md` | Optional | `README.md` required (+ `README.en.md` for official/bilingual) |

---

## 3. `UIPage` & 16 `UIItem` Controls

- **Unique IDs per page**: within one `UIPage`, every `card.id`, form control `item.id`, and `button.id` (across `header_actions` and `actions`) must be unique.
- **Host-owned UI redline (never draw yourself)**: the host owns breadcrumbs, the Pluck Switch enable toggle, error banner + "Copy Error for AI", the `⋯` menu (reload/details/store/uninstall), `settings_section` duplicate single-card title deduplication, themes, and `appZoom` (70%–130%). **Never draw your own enable switch, uninstall button, or `"Ready"`/`"Enabled"` placeholder status.**
- **Strict field contract**: only documented fields exist (store strict mode rejects unknown fields). See §3.3 below for the field-by-field dictionary of every page structure and all 16 `UIItem` controls.

### 3.3 Field Dictionary (Generated)

<!-- ui-reference:start -->
> Generated from Go types by `bun run docs:sync`. Do not edit by hand. Ask MCP `get_plugin_guide` with any name below (e.g. `UIPage`, `segmented`) to fetch one entry.

### Page structures

#### `UIPage`

Root object of a plugin page (settings_page, settings_section, panels, dialogs...).

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `title` | `string` | ✓ | Non-empty; no Emoji in strict mode. |
| `status` | `string` |  | Short status text; pass "" when idle (never use "Ready"/"Enabled" placeholders). |
| `progress` | `number` |  | Static background progress, 0–1. |
| `refresh_interval_ms` | `number` |  | 500–60000, 0 disables; polls only while settings_page is visible. |
| `header_actions` | `UIButton[]` |  | Plugin settings show the first primary (else danger) action in the header and the rest in ⋯. Embedded settings, sidebar sections, panels and dialogs wrap actions above their content. |
| `cards` | `UICard[]` | ✓ | Non-empty, at most 64 cards and 400 top-level items in total. |

No other fields are accepted (store strict mode rejects unknown fields).

- Within one page, every card.id, form control item.id, and button.id (across header_actions and actions) must be unique.
- The host owns breadcrumbs, enable switch, error banner + "Copy Error for AI", ⋯ menu, themes, and zoom; never draw your own enable switch or uninstall button.
- Soft palette keys (for metrics[].tone, log_list dots/ratio bars, treemap.tiles[].color): "assets" (green), "config" (blue), "notes" (indigo), "history" (purple), "recovery" (cyan), "logs" (red), "ai_sessions" (amber).

#### `UICard`

One grouped section card inside a UIPage.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Unique within the page; auto-filled in local dev lenient mode if omitted. |
| `title` | `string` |  | Card heading; no Emoji in strict mode. Automatically deduped when a single-card settings_section matches the outer title. |
| `meta` | `string` |  | Short trailing metadata text in the card header. |
| `badge` | `string` |  | Small pill badge in the card header. |
| `collapsible` | `boolean` |  | Allows collapsing the card; requires ui_capabilities "card_collapse". |
| `default_collapsed` | `boolean` |  | Starts collapsed when collapsible is true. |
| `items` | `UIItem[]` | ✓ | At least 1 item; the whole card hides automatically if every item is hidden by visible_when. |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIButton`

Action button in header_actions or an actions row; clicks invoke plugin.action.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Unique action ID across the page; sent as action_id in plugin.action. |
| `label` | `string` | ✓ | Button text; no Emoji in strict mode. |
| `variant` | `"primary" \| "secondary" \| "danger" \| "link"` | ✓ | Required in strict mode (defaults to "secondary" in local dev); "link" needs ui_capabilities "button_link". |
| `busy_label` | `string` |  | Temporary label while the action is running; no Emoji in strict mode. |
| `success_label` | `string` |  | Brief label shown on success; no Emoji in strict mode. |
| `error_label` | `string` |  | Short label for the titlebar error pill on failure; no Emoji in strict mode. |
| `retry_label` | `string` |  | Label for the titlebar retry button on failure; no Emoji in strict mode. |
| `icon` | `UIIcon \| string` |  | Leading icon (built-in name shorthand or UIIcon object); requires ui_capabilities "item_icons". |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIOption`

Single option entry for segmented, select, or checklist.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `value` | `string` | ✓ | Non-empty submitted value; must be unique within checklist. |
| `label` | `string` | ✓ | Non-empty display label (user text allowed). |
| `detail` | `string` |  | Trailing monospace detail (e.g. path); rendered by checklist only. |
| `badge` | `string` |  | Inline badge; rendered by checklist only, no Emoji in strict mode. |
| `tooltip` | `string` |  | Hover tooltip; rendered by segmented and checklist. |
| `tone` | `"" \| "accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error"` |  | Status dot tone on segmented options (requires "segmented_status"). |
| `channel` | `string` |  | Allowed on segmented only (rejected on select); ^[a-z0-9_-]{1,64}$ binding live host.action.progress (requires "segmented_status"). |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIKVRow`

One read-only key-value row in a kv item.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `label` | `string` | ✓ | Key label; no Emoji in strict mode. |
| `value` | `string` | ✓ | Non-empty value text (user text allowed). |
| `tooltip` | `string` |  | Hover tooltip for full details; requires ui_capabilities "kv_tooltip". |
| `icon` | `UIIcon \| string` |  | Leading icon (built-in name shorthand or UIIcon object); requires ui_capabilities "item_icons". |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIIcon`

UI control icon supporting three mutually exclusive forms: built-in name (or bare string shorthand), inline two-tone vector, or chip/dot.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `name` | `string` |  | Built-in host icon name (lowercase letters, digits, or '-', <= 64 chars); may also be passed as a bare string like "refresh". |
| `view_box` | `"" \| "0 0 24 24"` |  | Inline vector canvas; must be "0 0 24 24" when using path fields. |
| `fill_paths` | `string[]` |  | Inline vector fill layer SVG path d strings. |
| `stroke_paths` | `string[]` |  | Inline vector stroke layer SVG path d strings; at least 1 required in vector form. |
| `accent_paths` | `string[]` |  | Inline vector accent stroke SVG path d strings (does not include DuoIconSpec.accent_fill_paths). |
| `tooltip` | `string` |  | Optional hover tooltip allowed on all three forms. |
| `chip` | `string` |  | Pill chip text, <= 16 chars, no Emoji in strict mode; text renders only in icon_strip. |
| `dot` | `boolean` |  | Draws an accent dot in the chip or icon slot. |

No other fields are accepted (store strict mode rejects unknown fields).

- name, inline paths (view_box/fill_paths/stroke_paths/accent_paths), and chip/dot are mutually exclusive.
- Inline vectors allow at most 16 paths and 4096 bytes total, <= 256 commands per path starting with M/m.
- Used by UIButton.icon, switch.icon, kv.rows[].icon, and icon_strip.icons[]; requires ui_capabilities "item_icons".

#### `UIMetric`

Single metric tile inside a metrics grid or treemap summary.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `label` | `string` | ✓ | Metric label; no Emoji in strict mode. |
| `value` | `string` | ✓ | Non-empty metric value (rendered in monospace). |
| `tone` | `"" \| "assets" \| "config" \| "notes" \| "history" \| "recovery" \| "logs" \| "ai_sessions"` |  | Optional soft palette key (used by metrics; ignored inside treemap.summary.metrics); requires "metric_tone". |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UITreemapSummary`

Top total-usage summary header for a treemap item.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `total_label` | `string` |  | Label for the total; no Emoji in strict mode. |
| `total_value` | `string` | ✓ | Non-empty formatted total value (e.g. "15 MB"). |
| `sub_text` | `string` |  | Secondary subtitle text. |
| `metrics` | `UIMetric[]` |  | Supplementary metrics (only label and value are rendered). |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UITreemapEntry`

One detail entry shown when a treemap tile is selected.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `name` | `string` | ✓ | Non-empty entry name. |
| `path` | `string` |  | Optional path text. |
| `bytes` | `number` |  | Unsigned integer byte size. |
| `count` | `number` |  | Optional item count. |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UITreemapTile`

One proportional tile inside a treemap item.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `id` | `string` | ✓ | Unique tile ID within the treemap; also used as the fallback color key. |
| `label` | `string` | ✓ | Tile label; no Emoji in strict mode. |
| `detail` | `string` |  | Supplementary detail; no Emoji in strict mode. |
| `bytes` | `number` |  | Unsigned integer byte count determining tile area. |
| `file_count` | `number` |  | Optional file count. |
| `color` | `"" \| "assets" \| "config" \| "notes" \| "history" \| "recovery" \| "logs" \| "ai_sessions"` |  | Soft palette key; falls back to id, then default accent color. |
| `entries` | `UITreemapEntry[]` |  | Detail entries displayed when this tile is selected. |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UILogEntry`

Single entry in a log_list (standard row, ratio bar, media thumbnail, clickable action, or timeline event/span).

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `title` | `string` | ✓ | Non-empty primary title. |
| `sub_text` | `string` |  | Secondary subtitle text. |
| `time` | `string` |  | Timestamp text; shown in the right column when all rows use status "→". |
| `status` | `string` |  | Short status; in list mode, setting "→" on every row (without copy_text) switches to two-column mapping and hides thumbnails. |
| `tone` | `"" \| "accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error" \| "assets" \| "config" \| "notes" \| "history" \| "recovery" \| "logs" \| "ai_sessions"` |  | Dot supports semantic and soft palette tones; ratio bars use soft palette only; timeline danger/error/warning/warn draw a hollow dot. |
| `ratio` | `number` |  | List mode only; > 0 draws a background proportion bar (clamped 0.04–1.0) and hides the status dot. |
| `tooltip` | `string` |  | Hover tooltip; defaults to copy_text when copy_text is active and tooltip is empty. |
| `action_id` | `string` |  | <= 128 bytes, non-blank, no Emoji in strict mode; requires "log_actions". Invokes plugin.action on click (copy_text takes precedence in list mode; event rows only in timeline). |
| `copy_text` | `string` |  | <= 16 KiB valid UTF-8; list mode only; requires system:clipboard_write permission, clicks copy to clipboard. |
| `media_url` | `string` |  | <= 16 KiB valid UTF-8; list mode only; requires "log_media". Only http/https without userinfo; raster <= 10 MiB & <= 8M px, SVG <= 1 MiB, cache cap 64 items / 96M px. |
| `file_name` | `string` |  | <= 512 bytes valid UTF-8; list mode only; infers file icon and zoomed thumbnail caption. |
| `kind` | `"" \| "event" \| "span"` |  | Timeline mode only; defaults to "event", "span" renders a dotted collapsible interval card. |
| `badge` | `string` |  | Leading pill badge on timeline span rows only. |
| `span` | `string` |  | Trailing time range on timeline span rows only (e.g. "16:09 → 16:53"). |
| `tags` | `string[]` |  | Compact chips on timeline event rows only; at most 24 non-empty strings. |
| `details` | `string[]` |  | Expandable detail chips on timeline span rows only; at most 64 non-empty strings. |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIPreviewCard`

One sub-card inside a preview with variant "cards".

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `badge` | `string` |  | Top micro badge; no Emoji in strict mode. |
| `title` | `string` | ✓ | Non-empty card title. |
| `body` | `string` |  | Card body; truncated to the first 5 non-empty lines. |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIPreview`

Configuration object for a preview item supporting article, cards, diff, and plan variants.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `variant` | `"" \| "article" \| "cards" \| "diff" \| "plan"` |  | Layout variant; defaults to "plan" when empty. |
| `palette` | `"" \| "ocean" \| "paper" \| "ink" \| "warm"` |  | Preset palette, defaults to "ocean"; in dark mode only variant "plan" falls back paper/warm to host Card surface. |
| `badge` | `string` |  | Top-right pill badge; no Emoji in strict mode. |
| `title` | `string` | ✓ | Non-empty preview heading. |
| `subtitle` | `string` |  | Monospace subtitle (e.g. target output path). |
| `before` | `string` |  | Used by diff variant only; max 6 non-empty lines. |
| `after` | `string` |  | Used by diff variant only; max 6 non-empty lines. |
| `body` | `string` |  | Body text; max 14 lines for article (supports # / ## / > / [tag] ), 10 for plan, 6 for diff. |
| `cards` | `UIPreviewCard[]` |  | Used by cards variant (up to 3 cols, 2 cols below 820px); falls back to article when empty. |

No other fields are accepted (store strict mode rejects unknown fields).

#### `UIVisibleWhen`

Conditionally shows a UIItem based on another form control's current value.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `control_id` | `string` | ✓ | Target form control id; hidden if absent from values. |
| `equals` | `string \| boolean \| number` |  | At least one of equals or in is required; strict JSON type match for bool and string. |
| `in` | `string[]` |  | At least one of equals or in is required; non-empty in takes precedence over equals (string comparison). |

No other fields are accepted (store strict mode rejects unknown fields).

#### `DuoIconSpec`

24x24 Ocean Paper two-tone vector icon used in manifest.icon, contributes, and host methods.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `view_box` | `"0 0 24 24"` | ✓ | Must be "0 0 24 24". |
| `fill_paths` | `string[]` |  | Base fill SVG path d strings (not drawn in menubar_items). |
| `stroke_paths` | `string[]` | ✓ | Stroke SVG path d strings; at least 1 required. |
| `accent_paths` | `string[]` |  | Accent stroke SVG path d strings. |
| `accent_fill_paths` | `string[]` |  | Accent fill SVG path d strings (DuoIconSpec only; not available on UIIcon). |

No other fields are accepted (store strict mode rejects unknown fields).

- All 4 layers combined allow at most 16 paths and 4096 bytes; each path allows <= 256 segments starting with M/m.

### Controls (`UIItem` by `kind`)

#### `segmented`

Segmented single-choice switch (2–3 options recommended).

Submitted value: `string`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"segmented"` | ✓ |  |
| `id` | `string` | ✓ | Unique form control ID on the page. |
| `label` | `string` |  | Required unless layout is "full"; no Emoji in strict mode. |
| `value` | `string` | ✓ | Must equal one options[].value. |
| `options` | `UIOption[]` | ✓ | At least 2 entries (2–3 recommended); supports tone/tooltip/channel (requires "segmented_status"). |
| `layout` | `"" \| "stacked" \| "full"` |  | "full" spans the row and allows omitting label; requires "form_layout". |
| `autosave` | `string` |  | Action ID; triggers plugin.action (trigger: "autosave") immediately on change; requires "form_autosave". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "segmented",
  "id": "protocol",
  "label": "存储目标",
  "value": "webdav",
  "options": [
    {
      "value": "local",
      "label": "本地"
    },
    {
      "value": "webdav",
      "label": "WebDAV",
      "tone": "success"
    }
  ]
}
```

#### `select`

Dropdown single-select menu.

Submitted value: `string`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"select"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | No Emoji in strict mode. |
| `value` | `string` | ✓ | Must equal one options[].value. |
| `options` | `UIOption[]` | ✓ | At least 1 entry; renders value/label only, channel is rejected. |
| `placeholder` | `string` |  | Placeholder text when nothing is selected. |
| `autosave` | `string` |  | Action ID; triggers autosave immediately on selection; requires "form_autosave". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "select",
  "id": "format",
  "label": "导出格式",
  "value": "pdf",
  "options": [
    {
      "value": "pdf",
      "label": "PDF"
    },
    {
      "value": "html",
      "label": "HTML"
    }
  ]
}
```

#### `input`

Text input, single-line by default.

Submitted value: `string`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"input"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | No Emoji in strict mode. |
| `value` | `string` | ✓ |  |
| `placeholder` | `string` |  | No Emoji in strict mode. |
| `layout` | `"" \| "stacked"` |  | Use "stacked" for label-above-input layout; requires "form_layout". |
| `autosave` | `string` |  | Action ID; triggers autosave on blur or 800ms idle; requires "form_autosave". |
| `multiline` | `boolean` |  | Set true for a multi-line field; lines are separated by real newlines; requires "input_multiline". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "input",
  "id": "endpoint",
  "label": "服务器地址",
  "value": "",
  "placeholder": "https://dav.example.com",
  "autosave": "save"
}
```

#### `folder`

Local folder (and optional file) path picker.

Submitted value: `string`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"folder"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | No Emoji in strict mode. |
| `value` | `string` | ✓ | Host absolute path or "". |
| `layout` | `"" \| "stacked"` |  | Use "stacked" to display a full path bar; requires "form_layout". |
| `accept_extensions` | `string[]` |  | Adds a file picker button when non-empty (e.g. [".zip", ".pdf"]); requires "file_picker". Dialog filter hint only—validate file types in plugin code. |
| `autosave` | `string` |  | Action ID; triggers autosave immediately after picking; requires "form_autosave". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

- Selecting a folder or file automatically registers a system:fs grant for that path.

```json
{
  "kind": "folder",
  "id": "source",
  "label": "导入目录或压缩包",
  "layout": "stacked",
  "value": "",
  "accept_extensions": [
    ".zip"
  ]
}
```

#### `secret`

Masked password or token input with show/hide toggle.

Submitted value: `string`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"secret"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | No Emoji in strict mode. |
| `value` | `string` | ✓ |  |
| `placeholder` | `string` |  | No Emoji in strict mode. |
| `layout` | `"" \| "stacked"` |  | Use "stacked" for label-above-input layout; requires "form_layout". |
| `autosave` | `string` |  | Action ID; triggers autosave on blur or 800ms idle; requires "form_autosave". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "secret",
  "id": "api_key",
  "label": "访问令牌",
  "value": "",
  "placeholder": "sk-..."
}
```

#### `switch`

Ocean Paper Pluck Switch boolean toggle.

Submitted value: `boolean`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"switch"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` | ✓ | No Emoji in strict mode. |
| `value` | `boolean` | ✓ | Boolean in strict mode (local dev lenient mode coerces "true"/"false"). |
| `icon` | `UIIcon \| string` |  | Leading row icon; requires ui_capabilities "item_icons". |
| `autosave` | `string` |  | Action ID; triggers autosave immediately on toggle; requires "form_autosave". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

- Use for feature toggles inside the plugin only; never draw your own plugin enable/disable switch.

```json
{
  "kind": "switch",
  "id": "auto_sync",
  "label": "保存后自动同步",
  "value": true
}
```

#### `checklist`

Multi-select checkbox list or add/remove folder list.

Submitted value: `string[]` · Requires capability: `checklist`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"checklist"` | ✓ |  |
| `id` | `string` | ✓ |  |
| `label` | `string` |  | Optional; when omitted as the card's sole item, Select All/+ merges into the card header. No Emoji in strict mode. |
| `value` | `string[]` |  | Selected options[].value array (omitted or null normalizes to []). |
| `options` | `UIOption[]` |  | Option list (unique value); supports label/detail/badge/tooltip; empty shows empty_text. |
| `empty_text` | `string` |  | Placeholder shown when empty; no Emoji in strict mode. |
| `add_folder` | `boolean` |  | Switches to add/remove folder mode (+ button picks and grants folders); requires "checklist_add_folder". |
| `autosave` | `string` |  | Action ID; triggers autosave immediately on change; requires "form_autosave". |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

- Card top-level only; forbidden inside group.fields.

```json
{
  "kind": "checklist",
  "id": "folders",
  "add_folder": true,
  "value": [
    "/Users/name/Work"
  ],
  "empty_text": "点击 + 添加文件夹",
  "options": [
    {
      "value": "/Users/name/Work",
      "label": "Work",
      "detail": "~/Work"
    }
  ]
}
```

#### `group`

Renders multiple form controls side by side; each child submits its own values[field.id].

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"group"` | ✓ |  |
| `fields` | `UIItem[]` | ✓ | At least 2 items; only input, secret, segmented, select, folder, and switch are allowed. Children default to layout "stacked" (switch stays inline). |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

- Cannot nest group or contain checklist, actions, or display-only items.

```json
{
  "kind": "group",
  "fields": [
    {
      "kind": "input",
      "id": "host",
      "label": "主机",
      "value": ""
    },
    {
      "kind": "input",
      "id": "port",
      "label": "端口",
      "value": "8080"
    }
  ]
}
```

#### `actions`

Card action button row (clicks invoke plugin.action).

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"actions"` | ✓ |  |
| `buttons` | `UIButton[]` | ✓ | At least 1 button. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

- Card top-level only; not allowed inside group.fields.

```json
{
  "kind": "actions",
  "buttons": [
    {
      "id": "save",
      "label": "保存",
      "variant": "primary"
    },
    {
      "id": "help",
      "label": "说明",
      "variant": "link"
    }
  ]
}
```

#### `kv`

Read-only key-value status rows.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"kv"` | ✓ |  |
| `rows` | `UIKVRow[]` | ✓ | At least 1 row. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "kv",
  "rows": [
    {
      "label": "当前笔记本",
      "value": "工作区",
      "tooltip": "/Users/name/Notes/Work"
    }
  ]
}
```

#### `metrics`

1–4 column metric grid (collapses to 2 columns below 760px).

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"metrics"` | ✓ |  |
| `metrics` | `UIMetric[]` | ✓ | At least 1 metric. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "metrics",
  "metrics": [
    {
      "label": "笔记",
      "value": "128",
      "tone": "notes"
    },
    {
      "label": "附件",
      "value": "14.2 MB",
      "tone": "assets"
    }
  ]
}
```

#### `treemap`

Bento storage treemap with click-to-inspect tile details.

Requires capability: `treemap`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"treemap"` | ✓ |  |
| `id` | `string` |  | Set distinct ids when rendering multiple treemaps on one page to isolate selection state. |
| `summary` | `UITreemapSummary` |  | Optional top summary block. |
| `tiles` | `UITreemapTile[]` | ✓ | At least 1 tile with unique ids. |
| `total_bytes` | `number` |  | Unsigned total bytes; when 0 or omitted, summed from tiles[].bytes. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "treemap",
  "id": "disk",
  "total_bytes": 15728640,
  "summary": {
    "total_label": "总计",
    "total_value": "15 MB"
  },
  "tiles": [
    {
      "id": "notes",
      "label": "笔记",
      "bytes": 10485760,
      "color": "notes"
    }
  ]
}
```

#### `preview`

Live visual preview card (article, cards, diff, or plan).

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"preview"` | ✓ |  |
| `preview` | `UIPreview` | ✓ | Preview specification; see UIPreview. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "preview",
  "preview": {
    "variant": "article",
    "palette": "paper",
    "title": "导出预览",
    "badge": "HTML",
    "body": "# 标题\n> 正文摘要"
  }
}
```

#### `log_list`

Activity log, ratio bar, clickable/copyable list, or vertical timeline.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"log_list"` | ✓ |  |
| `id` | `string` |  | Recommended when multiple log_list items share a page to isolate timeline expansion and row state. |
| `label` | `string` |  | Optional heading above the list. |
| `variant` | `"" \| "list" \| "timeline"` |  | Defaults to "list"; "timeline" requires ui_capabilities "log_timeline". |
| `empty_text` | `string` | ✓ | Required non-empty without Emoji in strict mode (may be empty in local dev); shown when entries is empty. |
| `entries` | `UILogEntry[]` |  | Entry array; see UILogEntry. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "log_list",
  "empty_text": "暂无记录",
  "entries": [
    {
      "title": "welcome.md",
      "sub_text": "Work",
      "time": "14:20",
      "status": "成功",
      "tone": "success",
      "action_id": "open_0"
    }
  ]
}
```

#### `icon_strip`

Horizontal preview strip of icons and chips.

Requires capability: `item_icons`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"icon_strip"` | ✓ |  |
| `label` | `string` |  | Optional leading label; no Emoji in strict mode. |
| `icons` | `(UIIcon \| string)[]` |  | At most 32 UIIcon entries (built-in name strings allowed); empty shows empty_text. |
| `empty_text` | `string` |  | Placeholder shown when icons is empty; no Emoji in strict mode. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

- Card top-level only; not allowed inside group.fields.

```json
{
  "kind": "icon_strip",
  "label": "顶栏图标",
  "icons": [
    {
      "name": "message-square",
      "tooltip": "反馈"
    },
    {
      "chip": "同步中",
      "dot": true
    }
  ],
  "empty_text": "无"
}
```

#### `progress`

Progress bar that can bind to a live host.action.progress channel.

Requires capability: `progress_bar`

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `kind` | `"progress"` | ✓ |  |
| `id` | `string` |  | Optional render key; falls back to channel when omitted. |
| `label` | `string` |  | At least one of label or status is required; no Emoji in strict mode. |
| `status` | `string` |  | At least one of label or status is required; overridden by live channel label while running. |
| `channel` | `string` |  | Matches ^[a-z0-9_-]{1,64}$; binds live host.action.progress updates on the same channel. |
| `progress` | `number` |  | Static progress ratio, 0–1. |
| `tone` | `"" \| "accent" \| "info" \| "success" \| "warning" \| "warn" \| "danger" \| "error"` |  | Progress bar and status dot tone. |
| `tooltip` | `string` |  | Hover tooltip; replaced by live channel progress text while running. |
| `visible_when` | `UIVisibleWhen` |  |  |

No other fields are valid for this kind.

```json
{
  "kind": "progress",
  "id": "p_git",
  "channel": "git",
  "label": "Git 同步",
  "status": "已最新",
  "progress": 1,
  "tone": "success"
}
```
<!-- ui-reference:end -->


## 4. Host Contributions (`manifest.contributes`), Surfaces & `context`

### 4.1 Multi-Surface Isolation & Limits

- Surface identifiers: `"settings_page"` (from `manifest.surfaces`), `"settings_section:<id>"`, `"panel:<id>"`, `"sidebar_section:<id>"`, `"dialog:<id>"`. Isolated per `(plugin_id, notebook_root, surface)`.
- Contribution `id` must match `^[a-z][a-z0-9_-]{0,31}$` and be unique within its category.
- Category caps: `titlebar_buttons` 3, `settings_sections` 8, `commands` 64, `page_menu` 16, `editor_menu` 16, `slash_menu` 16, `sidebar_menu` 16, `tab_menu` 16, `panels` 8, `sidebar_sections` 4, `file_badges` 4, `file_icons` 1, `ignored_dirs` 32, `backdrops` 8, `block_types` 8, `block_decorators` 8, `themes` 8, `stages` 8, `file_viewers` 16, `status_items` 4, `dialogs` 16, `menubar_items` 2, `languages` 16, `uri_handlers` 16.

### 4.2 All 24 `contributes` Types

> Every kind has a minimal installable plugin: see [Template 06 · Mount-Point Recipes](../templates/06-contributes-recipes.md), or fetch just one kind with MCP `get_plugin_guide("<key>")`.

Opening a panel, dialog, settings, stage, note or file, inserting editor content and prefilling an AI draft all require a user action. Block rejects these requests from background events, initialization, rendering and autosave with `-32007`.

The page, editor, file tree and tab menus each show three plugin actions inline and group the rest under More plugin actions. The status bar collects overflow items in a menu. Sidebar sections are always collapsible. For more than two file badges, `+N` summarizes the remaining badges next to the first. If the user prefers a theme, other providers receive an inactive state from `host.ui.set_theme_skin`. Users can disable a theme's quick note and AI indicator styling, in-app messages, system notifications and app icon badges independently.

| Contribution | Fields & Behavior |
| --- | --- |
| `titlebar_buttons` | `id`, `icon`, `tooltip`, **exclusively one** of `command` or `panel`; optional `default_pinned` (default `true`), `menu` (`<= 8` items, **the tool drawer lists all visible buttons and retains extra actions when space runs out**). `host.titlebar.set_button` `badge <= 3` runes (`"."`/`"•"`/`"dot"` draws a 6px dot) |
| `settings_sections` | `id`, `title`, `tab` (`"ai"`\|`"appearance"`\|`"folders"`\|`"shortcuts"`), optional `icon`; surface `settings_section:<id>` (prefer dedicated `settings_page` for normal settings) |
| `commands` | Set `allow_plugin_calls: true` on a visible command to opt into calls from other plugins. `id`, `title`, optional `icon`, `shortcut` (e.g. `"cmd-alt-p"`, host-reserved wins), `hidden` (`true` forbids `shortcut` and hides from palette/shortcut settings). Visible commands auto-appear in **Settings → Shortcuts** |
| `page_menu` | Top-right `…` page menu (all page types): `id`, `title`, `command`, optional `icon` (deduped by plugin and command against visible titlebar buttons) |
| `editor_menu` | Context menu for Markdown, source editors and table cells. Supply `id`, `title`, `command` and optionally `icon`. |
| `slash_menu` | In an empty Markdown paragraph, type `/` or `、` or click the plus button. Supply `id`, `title` and a `command` declared by the same plugin. Optional fields are `icon`, `keywords` (up to 24 nonblank single-line strings, 64 bytes each) and integer `order` (−1000 to 1000, default 0). Negative values precede built-ins. The rest follow them. Lower values come first, with ties in plugin and manifest order. Search ranks matches by relevance and preserves order for equal scores. |
| `sidebar_menu` | File tree context menu (**active notebook paths only**): `id`, `title`, `command`, optional `icon`, `targets` (subset of `["note", "folder"]`, default `["note"]`) |
| `tab_menu` | Tab bar right-click menu (works on out-of-notebook file tabs too): `id`, `title`, `command`, optional `icon` |
| `panels` | Right sidebar panel: `id`, `title`, `icon`; surface `panel:<id>` toggled via `host.ui.open_panel`/`toggle_panel` |
| `sidebar_sections` | Collapsible card under the file tree: `id`, `title`, `icon`, optional `collapsible`/`default_collapsed` (user toggle state persists per notebook across restarts); surface `sidebar_section:<id>` |
| `file_badges` | Trailing file tree badges (two slots per row, `<= 512`/scope, `text <= 4`, `tooltip <= 120`, zero Emoji): `id`, `icon`, optional `tooltip`; updated via `host.sidebar.set_badges` |
| `file_icons` | Custom icon pack (max 1, `<= 2048`/scope, `recent <= 6`): `id`, `pack` (relative `.json <= 512 KiB`, always strict: `schema_version: 1`, `categories` 1–16, `icons` 1–256 using `ref` or `spec`, `keywords <= 24`), optional `title`, `picker`/`sync_tabs` (default `false`), `context_menu` (default `true`) |
| `ignored_dirs` | Exact directory name strings (`<= 32`, 1–128 bytes, not `.`/`..`, no `/`/`\`/NUL), excluded from tree, scans, and search |
| `backdrops` | Editor/window vector or paper backdrop (globally single-active, max 640 tiles; **declaring alone shows nothing—call `host.ui.set_backdrop` to enable**): `id`, `title`, `icon`, optional `pattern` (`scatter`\|`grid`\|`watermark`\|`corners`\|`paper_dots`\|`paper_grid`; **`icon.stroke_paths` is required for every pattern**), `density`, `contrast`, `scope` (`editor`\|`window`, alias `fullscreen`), `opacity` (`0.01`–`0.35`, clamped `0.03`–`0.25` default `0.09`), `tint`, `dark_glow` |
| `status_items` | Bottom status bar (`text <= 40` no Emoji, `tooltip <= 200`, empty `text` hides; no custom multi-element SVG layouts): `id`, optional `text` (`LocalizedText`), `command`, `icon`; updated via `host.status.set` |
| `dialogs` | Modal dialog: `id`, `title`, optional `width` (`320`–`720`, default `460`), `icon`; surface `dialog:<id>`, opened via `host.ui.open_dialog` returning `dialog_token` |
| `menubar_items` | OS menu bar icon (**renders `stroke_paths`/`accent_paths` only—`fill_paths` alone will be invisible!**): `id`, `icon`, `tooltip`, plus `command`/`menu` (mutually exclusive, `menu <= 16`, supports `separator: true` & `input: "clipboard"` needing `system:clipboard_read`; dynamic `host.menubar.set <= 20`, `title <= 16`, `payload <= 4096B`, in-memory) or `drop` (`command`, `accept`, `extensions <= 32`; **macOS only**). Shows `…` while running and `status` for **4s** (OS notification when backgrounded; bare macOS binaries cannot post notifications) |
| `block_types` | Up to 8 native blocks. Declare `id`, `language`, `title`. Optional `style`, `template`, `icon`, `keywords` and `order`. [Checklist example](../templates/06-contributes-recipes.md#block-types-meeting-checklist) |
| `block_decorators` | `block_kind: "code"` takes `id`, `language` and `renderer` as described below. Comment-based decorators use `id`, `signature_prefix` (`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,63}$`), `default_callout` (`note`\|`tip`\|`important`\|`warning`\|`caution`), optional `block_kind` (`quote`\|`paragraph`\|`callout`), `legacy_tag_prefix`, `callout_by_kind`, `empty_placeholder` |
| `themes` | External JSON skin (**must pair with `entry`**, globally single-active): `id`, `title`, `file` (relative `.json <= 512 KiB`, always strict; see §4.5); switched via `host.ui.set_theme_skin` |
| `stages` | Offline WebView stage (globally single-active, independent of `appZoom`, `Esc` closes): `id`, `title`, `entry` (relative path under `web/`), `full_window` (`true` injects `--stage-titlebar-height`, `--stage-inset-left`, `--stage-inset-right` on `:root`; style top bar with `--app-region: drag`, buttons `no-drag`) |
| `file_viewers` | For native tables use `renderer: "table"` and `separator` without `entry`. See [template 04](../templates/04-large-file-viewer.md). The following applies to web mode. Per-tab offline WebView viewer/editor (LRU cache of 6, independent zoom `0.25..4.0`; zero `main.js` & zero perms for read-only; the file tree respects the user's non-Markdown visibility setting): `id`, `title`, `extensions` (1–32), `entry` (inside `web/`), optional `icon`, `editable` (`true` needs `notes:write`/`system:fs` for `markDirty`/`save`), `os_assoc` (default `true`), `priority` (`-1000`..`1000`, default `85`, capped at `85` for automatic selection) |
| `languages` | Zero-process, zero-permission syntax highlighting (`category: "language"`, `permissions: []`), `15ms`/line regex cap; see §6 |
| `uri_handlers` | Inbound `block://plugin/<id>/<action>?...` and `blockmd://plugin/<id>/<action>?...` routes (cap: 16; requires sensitive permission `events:uri`): `action` (`^[a-z0-9][a-z0-9_-]{0,47}$`, unique per plugin), `title` (`LocalizedText`), optional `description` (`LocalizedText`). Host rejects userinfo, URLs > 32 KiB, NULs, and undeclared actions, and delivers `{action, raw_url, path, query, query_all, fragment, timestamp}` to `plugin.uri` (optional return: `message`/`status`, `body`, `tone`, `open_path`, `reveal_path`) |

### One renderer for desktop, web and mobile collaboration

Add `{"id":"tasks","block_kind":"code","language":"daily","renderer":"render.js"}` to `contributes.block_decorators`. Use `daily` as the Markdown fence language. Standalone renderers declare `permissions: []` and can omit `entry` and `surfaces`.

```js
// render.js
export default function render({code, language}) {
  return {rows: code.split('\n').map((label, i) => ({label, line: i + 1}))}
}
```

- `language` matches `^[a-z][a-z0-9_-]{0,47}$`. Avoid built-in previews, aliases and `plaintext`. The first enabled renderer for a language wins.
- `renderer` points to a local `.js` or `.mjs` file up to 2 MiB. Export a synchronous default function. Each invocation runs in a fresh QuickJS instance with only `code` (up to 128 KiB) and `language`. No `host.*`, network or notebook access. The time limit is 3 seconds and the JSON result limit is 2 MiB.
- Return `title`, `rows` (up to 256 entries) and optionally one image. Use `image` for raw base64 PNG or `svg` for static SVG text. Use basic shapes, paths, text and color attributes. Omit scripts, styles, events and external references.
- A row displays `label` and optional `value`. Set `line` to the one-based source line inside the fence to bind edits. `task: true` requires a Markdown task mark such as `- [ ] Pack camera` on that line. Block handles updates, undo, permissions and sync.
- The host sends encrypted previews to guests, who only display the results. Missing or failed renderers and oversized blocks fall back to source.

### 4.3 `plugin.command` `context` Fields

| Field | When Present | Description |
| --- | --- | --- |
| `source` | Always | `"palette"` \| `"shortcut"` \| `"titlebar"` \| `"page_menu"` \| `"editor_menu"` \| `"slash_menu"` \| `"sidebar_menu"` \| `"tab_menu"` \| `"status"` \| `"menubar"` \| `"menubar_drop"` \| `"plugin"` |
| `caller_plugin_id` | `source` is `plugin` | Calling plugin ID. Cross-plugin calls include only these two context fields. |
| `note` | Active or right-clicked notebook file | Notebook-relative `/` path (empty for folders or files outside the notebook) |
| `folder` | `sidebar_menu` on a folder row | Notebook-relative folder path (`note` is empty) |
| `file` | Requires `"notes:path"` | Host absolute path (includes non-Markdown and out-of-notebook files; empty if no tab) |
| `selection` | Requires `"editor:read"` | Current editor selection text |
| `menubar_item` | Menubar source | Triggered `menubar_items[].id` |
| `payload` | Dynamic menubar item click | String payload from `host.menubar.set` (`<= 4096` bytes) |
| `kind` | Menubar drop or `input: "clipboard"` | `"files"` \| `"image"` \| `"text"` (one kind per trigger; priority: files > image > text) |
| `files` | `kind` is `"files"` or `"image"` | Host absolute paths (`<= 50`; clipboard images saved as temporary PNGs cleaned after 24h) |
| `text` | `kind` is `"text"` | Text payload (`<= 64 KiB`) |

`plugin.command` optional result fields: `ok`, `tone`, `status` (shows Toast or OS notification when backgrounded, plus 4s menubar label), `body`, `action`, `show_plugin_icon`, `copy_text` (requires `system:clipboard_write`; works even when Block is in the background).

Choosing a slash command clears the trigger text and sends `source: "slash_menu"`. During this command `host.editor.insert` checks the original insertion point and refuses to write if the note, content or caret has changed. Send multiple blocks in one insert.

### 4.4 Unified Menus, Zoom Host Boundaries & Reserved Shortcuts

- **Host-managed menus & zoom scaling**:
  - Native UI and all 6 in-app menus (`editor_menu`, `slash_menu`, `page_menu`, `sidebar_menu`, `tab_menu`, `titlebar_buttons[].menu`) are rendered by the host and **scale automatically with `appZoom` (`70%–130%`)**.
  - When editor zoom (`70%–130%`) changes, **`editor_menu` and `slash_menu` scale automatically with the editor**, requiring zero plugin adaptation.
  - **3 Zoom Exceptions**: (1) `stages` WebView (independent of `appZoom`; `full_window: true` injects DIP CSS variables); (2) `file_viewers` WebView (per-tab `0.25..4.0` zoom + `PinchZoom`); (3) `menubar_items` (OS native menu).
  - **In-app menu limits**: No submenus, dividers (only `menubar_items` supports `separator: true`), disabled states, or custom styles/colors/fonts; `page_menu`/`editor_menu`/`slash_menu`/`sidebar_menu`/`tab_menu` **hide command shortcuts** (`titlebar_buttons[].menu` actions can display shortcuts).
- **Host-reserved shortcut blacklist** (`commands[].shortcut` matching these is silently ignored at runtime):
  - App-wide: `cmd-,`/`o`/`q`/`s`/`w`, `cmd-shift-p`/`t`, macOS `cmd-alt-f`, non-mac `cmd-h`/`ctrl-f4`;
  - Editor & window: `f2`, non-mac `f1`/`f3`/`f11`/`shift-f3`, `cmd-a/b/c/d/e/f/g/i/u/v/x/y/z/1..9/=/−/0/\ /[/]`, `cmd-shift-s/v/x/z/=/−/[/]/g`, `cmd-shift-alt-v`, `cmd-alt-c/left/right`, `ctrl-tab`, `ctrl-shift-tab`, `ctrl-pageup/pagedown`.
  - When any text input is focused, unmodified keys, caret/delete keys, and text-editing chords stay with the input; active MindMap/Outline keyboard navigation also captures arrow navigation first.

### 4.5 Theme Skin Specification (`themes/*.json`)

#### Optional theme elements

Place `themes/dawn.ui.json` beside `themes/dawn.json`. Declare only `dawn.json` under `contributes.themes`. Older clients ignore the companion. Check `host.ui.theme_skin_state` for `ui_version >= 1`. The same settings, permissions and single active theme apply.

```json
{
  "schema_version": 1,
  "icons": {"search": {"view_box": "0 0 24 24", "stroke_paths": ["M16 16L21 21M17 10A7 7 0 1 0 3 10A7 7 0 1 0 17 10Z"]}},
  "illustrations": {"no-note": {"light": "art/day.webp", "dark": "art/night.webp"}},
  "sidebar": {"scene": "image", "image": {"light": "art/hills.png"}, "motion": "drift"},
  "start_actions": ["write", "search", "ai"]
}
```

- Only `schema_version` is required. Omit unused groups. The host rejects unknown fields, duplicate keys and files over 512 KiB. Disabling the theme plugin restores the underlying appearance.
- `icons` maps up to 256 built-in glyph IDs (`assets/icons/<id>.*.svg`) or `plugin:<plugin-id>/<button-id>` slots to `DuoIconSpec`. The toolbar and drawer share the slot. The host owns visibility, pinning, tint, hit targets and commands. Explicit file icons keep their original shapes.
- `illustrations` accepts `no-folder`, `empty-folder`, `no-note`, `read-error`, `ai-greeting` and `ai-disabled`. Prefer a wide image for `no-note` and 4∶3 for the rest. Each image needs `light`. Missing `dark` uses `light`.
- Use regular PNG or WebP files relative to the plugin root. Each is limited to 2 MiB and 2048 pixels per side. Distinct images together can contain at most 8,388,608 pixels per preset.
- `sidebar` accepts an `image` with optional `motion` (`still` by default or `drift`) or a vector scene as described below. The host respects disabled decoration and pauses motion for scrolling, inactive windows and reduced motion.
- `start_actions` lists one to three distinct IDs in order. Include `write`. Other choices are `search`, `ai`, `open-folder` and `new-folder`. Block supplies labels and shortcuts and hides `ai` when disabled. Actions run only on user input.

#### Sidebar vector scenes (`ui_version >= 2`)

Set `"sidebar":{"scene":"dusk"}` in the UI companion and put `dusk.scene.json` beside the palette. Legacy `ocean` references without a scene file use the bundled package's layers. Scene files contain 1–64 ordered layers and are limited to 128 KiB.

```json
{"schema_version":1,"layers":[
  {"kind":"disc","x":0.7,"y":0.35,"radius":10,"light":"#ffd695","dark":"#dae8fa","part":"orb"},
  {"path":"MQ","points":[0,40,120,20,240,40],"to":[0,42,120,50,240,42],"stretch":true,"stroke":2,"light":"#99ccec","dark":"#6284a8","period":10}
]}
```

- Give each layer at least one of `light` and `dark`. Omit a color to skip that mode. `kind` is `wash`, `glow`, `disc` or `path` (default). `x` and `y` are anchor fractions (0–1). `radius` is at most 128. Optional `part` values `orb` and `mascot` respect user visibility settings.
- `path` begins with `M` and contains up to 64 commands. `M/L/Q/C/Z` consume 2/2/4/6/0 values from `points` (±512). Shapes scale uniformly from height 60. `stretch` maps 240×60 to the entire strip. A `stroke` of zero fills the path. Maximum width is 16.
- `period` is the round trip in seconds (1–600). `delay` offsets the phase (0–600 seconds). `to` must match the length of `points`. `opacity` and `end_opacity` range from 0 to 1. `calm_only` limits visibility to Calm. `calm_motion` limits animation to Calm.
- UI themes that set `Paper` in both modes and omit both `Accent` values inherit the app accent.

#### Palette fields

- **Global single-active & strict decode**: Only 1 theme skin can be active globally at a time (activating a new skin disables the previous one); files are `<= 512 KiB` and strictly reject unknown fields even in local dev mode.
- **Fields**: `id` (req `^[a-z][a-z0-9_-]{0,63}$`), `shell_style` (`""` default glass / `"glass"` / `"solid"`; if `""`, at least one of `light`, `dark`, or `surfaces` is required), `chrome_dark` (bool: forces `OceanDark` chrome in light mode), `fonts` (`{ "serif": "...", "display": "..." }`, `<= 512` chars each, no newline/NUL), `light`/`dark`/`surfaces` (`#rrggbb` or `#rrggbbaa`; **in dark mode, if `surfaces.paper` is light with perceived luminance `> 0.5`, the host auto-skips `surfaces.paper` and falls back to `dark`**), `quick_note` (`{ border_accent, header_tint, badge_text: {zh, en}, flash_accent }`), `ai_indicator` (`{ style, accent, label: {zh, en} }`).
- **All 100 valid PascalCase palette token keys** (**strictly case-sensitive—lowercase keys like `paper`/`muted` are silently ignored!**):
  - **Base & Surfaces (9)**: `Shell`, `Sidebar`, `SettingsBG`, `Paper`, `Card`, `Menu`, `Text`, `TextSecondary`, `Placeholder`
  - **Accent & Interaction (12)**: `Accent`, `AccentHover`, `AccentPressed`, `AccentText`, `Hover`, `Selected`, `SelectedBorder`, `Hairline`, `SidebarBorder`, `BtnBorder`, `ScrollThumb`, `ScrollThumbHover`
  - **Icon Layers (6)**: `IconFill`, `IconShade`, `IconDetail`, `IconLitFill`, `IconLitShade`, `IconLitDetail`
  - **Switches (7)**: `SwitchTrackOff`, `SwitchTrackHover`, `SwitchTrackPressed`, `SwitchKnob`, `SwitchKnobOff`, `SwitchKnobBorder`, `SwitchKnobShadow`
  - **Menus & Tooltips (18)**: `MenuBorder`, `MenuIcon`, `MenuMuted`, `MenuHover`, `MenuSeparator`, `MenuDangerFG`, `MenuDangerHoverBG`, `MenuDangerHoverFG`, `TooltipBG`, `TooltipBorder`, `TooltipDivider`, `TooltipMuted`, `TooltipAccent`, `TooltipDanger`, `TooltipDangerBorder`, `TooltipPillBG`, `TooltipPillBorder`, `TooltipPillFG`
  - **Status & Diff (10)**: `Danger`, `DangerSurface`, `Warning`, `WarningSurface`, `Success`, `SuccessSurface`, `DiffAddBG`, `DiffAddFG`, `DiffDelBG`, `DiffDelFG`
  - **Editor & Syntax (38)**: `CodeBG`, `QuoteBar`, `SelectionBG`, `SelectionFG`, `Link`, `InlineCodeFG`, `InlineCodeBG`, `InlineCodeHoverBG`, `InlineCodeEditBG`, `CodeBlockBG`, `HintBand`, `ListGuide`, `ListBullet`, `TodoBG`, `TodoRing`, `TodoRingHover`, `AnnotationBG`, `AnnotationActive`, `AnnotationDone`, `AnnotSendFG`, `AnnotSendDot`, `FindMatch`, `FindActive`, `FindRing`, `SearchHighlight`, `OutlineBarLit`, `OutlineBarDim`, `CodeLine`, `GutterText`, `SyntaxKeyword`, `SyntaxString`, `SyntaxComment`, `SyntaxNumber`, `SyntaxFunction`, `SyntaxType`, `SyntaxKey`, `SyntaxTag`, `SyntaxLiteral`

---

## 5. `window.blockView` Complete API & Offline WebView Security

Both `file_viewers` (isolated per tab, LRU cache of 6, **also supports `/__asset/<token>/<name>`**) and `stages` run on the same-origin offline protocol (`block-plugin://<id>/` on macOS, `http://<id>.block-plugin.localhost/` on Windows):

- **Modern Offline Security**:
  - Legacy raw-byte `https?://` static regex scans (which broke SVG namespaces and bundled comments) are removed;
  - Enforced by WebView `ContentRules` + same-origin navigation lock (`OnWillNavigate`, popups blocked) + strict offline CSP: locks **`connect-src 'self' data: blob:`** (eliminating Windows WebView2 WebSocket exfiltration) while permitting `script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; worker-src 'self' blob:; frame-src 'self' blob:; object-src 'self' blob:; media-src 'self' data: blob:`;
  - Same-origin streams (`/__block_file__`, `web/*`, `/__asset/<token>/<name>`) use `http.ServeContent` with native HTTP `Range` support and never send `Content-Disposition: attachment`;
  - Captures `window.onerror`, `unhandledrejection`, and `console.error` (up to 30/page) into the host for "Copy Error for AI"; `apps-dev` plugins automatically enable DevTools.
  - For `stages` with `full_window: true`, the host injects `--stage-titlebar-height`, `--stage-inset-left`, and `--stage-inset-right` CSS vars on `:root` (`--app-region: drag` / `no-drag`), and `Esc` closes the stage when no modal is open. Note `stages` does not auto-inject `palette` or `dataset.theme`; listen via `getInitState()` + `onEvent("theme.changed")`.

### 5.1 Complete `window.blockView` Method Table

| Method | Surface | Signature | Notes |
| --- | --- | --- | --- |
| `getFileInfo()` | `file_viewers` | `() => Promise<{ plugin_id, viewer_id, path, name, ext, size, editable, readonly, theme, dark, locale, palette }>` | `path` is notebook-relative inside a notebook, or basename only otherwise; `palette` has `{ theme, dark, bg, fg, cardBg, border }` |
| `getFileUrl()` | `file_viewers` | `() => Promise<string>` | **Async Promise (must `await`)** returning same-origin Range stream URL (`"/__block_file__?v=<rev>"`); preferred for large files/PDFs/media |
| `readText()` | `file_viewers` | `() => Promise<string>` | Reads bound file as UTF-8 text (artificial 16 MiB cap removed; still prefer `getFileUrl()` for huge files) |
| `readBase64()` | `file_viewers` | `() => Promise<string>` | Reads bound file as Base64 (artificial 32 MiB cap removed; still prefer `getFileUrl()` for large binaries) |
| `markDirty(bool)` | `file_viewers` | `(dirty: boolean) => Promise<{ ok, dirty }>` | Marks tab dirty/clean (requires `editable: true` + `notes:write` or `system:fs`) |
| `save(content)` | `file_viewers` | `(content: string \| { base64: string }) => Promise<{ ok, size }>` | Requires `editable: true` and write permission. Saves the bound regular file atomically. If the file was replaced or its contents changed since the first read or last save, the write is rejected. Keep the local edits and ask the user to compare versions. |
| `openWithDefaultApp()` | `file_viewers` | `() => Promise<{ ok: true }>` | Opens the bound file in OS default app while focused (blocks executables/scripts; in `stages`, call `host.system.open_file` via `invoke`) |
| `revealInFolder()` | `file_viewers` | `() => Promise<{ ok: true }>` | Highlights the bound file in Finder / Explorer while focused (in `stages`, call `host.system.reveal` via `invoke`) |
| `reportError(detail)` | `file_viewers` / `stages` | `(detail: string) => Promise<void>` | Reports a frontend error string to the host (returns `Promise<void>`; preload auto-captures up to 30/page) |
| `onThemeChange(fn)` | `file_viewers` | `(fn: (palette) => void) => unsub` | Fires on light/dark switches; also invokes `window.__blockSetTheme(mode, palette)` and sets `document.documentElement.dataset.theme` |
| `getInitState()` | `stages` | `() => Promise<{ plugin_id, stage_id, route, locale, dark, ...stateFields }>` | **Flattens `host.stage.open` `state` keys onto the top level** (non-objects use `value`), adding `plugin_id`, `stage_id`, `route`, `locale`, `dark` (**no `state` wrapper, no `theme` key**) |
| `invoke(action, payload)` | `stages` | `(action: string, payload?: any) => Promise<any>` | Invokes `plugin.stage_action` in `main.js` and resolves with its return value |
| `onEvent(fn)` | `stages` | `(fn: (ev) => void) => unsub` | Receives `"stage.state"`, `"theme.changed"`, `"locale.changed"`, and `host.stage.emit` payloads |
| `close()` | `stages` | `() => Promise<void>` | Requests the host to close the stage WebView |

---

## 6. Declarative Language Grammars (`grammars/*.json`)

- **`contributes.languages` entry** (max 16): `id` (req `^[a-z][a-z0-9_-]{0,31}$`), `name` (req `LocalizedText`), `extensions` (at least one of `extensions`/`filenames`; `<= 16` matching `^\.[a-z0-9][a-z0-9._-]{0,23}$`, longest suffix wins), `filenames` (`<= 16`, `<= 64` bytes), `aliases` (`<= 16`), `display_tags` (`<= 8`, `<= 24` bytes, zero Emoji), `grammar` (req relative `.json <= 256 KiB`).
- **`grammars/*.json` top-level** (strict, no unknown fields; **Go RE2 has no lookahead/lookbehind, and per-line tokenization times out at `15ms` falling back to plain text**): req `schema_version: 1` and `states` (1–63 states `^[a-zA-Z_][a-zA-Z0-9_-]{0,31}$`, `<= 128` rules/state, `<= 512` total, max stack depth 9); optional `line_comment`, `block_comment: [open, close]`, `word_chars`, `tab_size` (0–16), `hard_tabs`, `brackets`, `auto_close`, `initial_state` (default `"root"`), `sample`.
- **`GrammarRule`**: req `match` (RE2 anchored `\A(?:...)` at `line[pos:]`); optional `line_start` (column 0 only), `token` (25 valid names below), `captures` (`"1"`–`"16"` → token), `next`/`push`/`pop` (at most one; at least one of the 5 action fields; zero-width matches require a state transition, max 8 consecutive). Empty lines skip rules and end-of-line does not run zero-width `$` pops; place identifier catch-alls after keyword rules.
- **All 25 valid `token` names**: `text`, `keyword`, `type`, `function`, `variable`, `property`, `constant`, `number`, `string`, `escape`, `regexp`, `comment`, `operator`, `punctuation`, `tag`, `attribute`, `meta`, `heading`, `emphasis`, `strong`, `link`, `code`, `inserted`, `deleted`, `invalid`.
- **Built-in languages** (plugins take precedence on overlap): C/C++/C#, Java/Kotlin/Scala/Groovy/Gradle, Swift/Dart, Go (incl. `go.mod`/`go.sum`), Rust, Python, Ruby, PHP, Lua, R, Elixir/HEEx, JS/TS/HTML/Vue/Svelte/Astro/Handlebars/EJS/Go-Helm templates, CSS/SCSS/Less, JSON/JSONC/JSONL, YAML/TOML/INI/Dotenv, Surge/Nginx/Apache/HAProxy/Caddyfile/SSH/Crontab/Procfile/Ignore/Hosts/HTTP, XML/Plist, SQL/Prisma/GraphQL/Protobuf/Thrift, Shell/PowerShell/Batch, Dockerfile/Makefile/CMake/Justfile/HCL/Nix/Zig, ERB/Jinja/Diff/Markdown.
