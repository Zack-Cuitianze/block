<!-- ai-guide:skip-start -->
# Template 03 · File Tree Non-Markdown Files & Native / External Open

> [← Template 02: Note & AI](02-note-editor-ai.md) · [Template 04: Large File & PDF Viewer →](04-large-file-viewer.md) · [Full Host API Reference](../reference/host-api-reference.md)

---
<!-- ai-guide:skip-end -->

This template solves a common workflow: **discovering non-Markdown files (`.pdf`, `.docx`, `.xlsx`, etc.) in the file tree or local folders and opening them either inside Block's native preview or in the OS default external application**.

Keep these three host rules clear:
1. **File tree visibility**: Block natively recognizes PDF, images, audio, video, and code files. `contributes.file_viewers` respects **Show Non-Markdown Files**. Block's file tree right-click menu also includes a built-in **Open with Default App** action.
2. **Open inside Block (native preview / editor / plugin file viewer)**: Call **`host.workspace.open_file({ path, new_tab })`**.
3. **Open in OS default external software**: Call **`host.system.open_file({ path })`** (requires `system:open` + `system:fs` + focused user action; restricted to authorized directories and a safe document/media allowlist—executables like `.exe`, `.bat`, `.cmd`, `.ps1`, `.sh`, `.app` and scripts inside `data_dir` are strictly blocked). Reveal in Finder/Explorer via **`host.system.reveal({ path })`**.

## 1. Complete Runnable Code (Multi-File Paste-to-Install)

This plugin demonstrates:
- File tree (`sidebar_menu`) and tab (`tab_menu`) context menu actions using `context.file` (requires `notes:path`);
- One-click **Preview in New Block Tab** (`host.workspace.open_file`), **Open in Default External App** (`host.system.open_file`), and **Reveal in File Manager** (`host.system.reveal`);
- Picking any local directory via `host.system.open_dialog` (auto-grants `system:fs`) and paginating with `host.fs.list({ path, recursive: true, limit, cursor })` to render clickable document rows.

```text
=== FILE: manifest.json ===
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "doc-launcher",
  "category": "organize",
  "name": {
    "zh": "文档识别与快速打开",
    "en": "Document Scanner & Quick Opener"
  },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "扫描笔记本或文件夹中的 PDF 与办公文档，支持在 Block 内原生预览或调用外部默认软件打开。",
    "en": "Scan PDF and office documents in notebooks or folders and open them in Block or external default apps."
  },
  "entry": {
    "js": "main.js"
  },
  "permissions": [
    "notes:read",
    "notes:path",
    "system:fs",
    "system:open",
    "system:dialogs"
  ],
  "permission_reasons": {
    "notes:read": {
      "zh": "列出当前笔记本目录中的文档文件。",
      "en": "List document files inside the active notebook."
    },
    "notes:path": {
      "zh": "在右键文件树或标签页时获知目标文件的本机路径。",
      "en": "Receive the target file path from file tree or tab context menus."
    },
    "system:fs": {
      "zh": "分页扫描你选择的目录并核验待打开的文档路径。",
      "en": "Paginate and scan selected directories for documents."
    },
    "system:open": {
      "zh": "调用系统默认软件打开文档或在文件管理器中定位文件。",
      "en": "Open documents in the OS default app or reveal them in the file manager."
    },
    "system:dialogs": {
      "zh": "弹出系统文件夹选择框让你指定要扫描的文档目录。",
      "en": "Show a native folder picker to choose a document directory."
    }
  },
  "surfaces": ["settings_page"],
  "contributes": {
    "commands": [
      {
        "id": "open_in_block",
        "title": { "zh": "在 Block 新标签页预览", "en": "Preview in New Block Tab" }
      },
      {
        "id": "open_external",
        "title": { "zh": "用外部默认软件打开", "en": "Open in Default External App" }
      },
      {
        "id": "reveal_file",
        "title": { "zh": "在文件管理器中定位", "en": "Reveal in File Manager" }
      }
    ],
    "sidebar_menu": [
      {
        "id": "ctx_open_block",
        "title": { "zh": "在 Block 新标签页打开", "en": "Open in New Block Tab" },
        "command": "open_in_block",
        "targets": ["note"]
      },
      {
        "id": "ctx_open_ext",
        "title": { "zh": "用外部默认软件打开", "en": "Open in External App" },
        "command": "open_external",
        "targets": ["note"]
      }
    ],
    "tab_menu": [
      {
        "id": "tab_open_ext",
        "title": { "zh": "用外部默认软件打开", "en": "Open in External App" },
        "command": "open_external"
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M5 4h9l5 5v11H5z"],
    "stroke_paths": ["M5 4h9l5 5v11H5z", "M14 4v5h5"],
    "accent_paths": ["M10 14l4-4", "M11 10h3v3"]
  }
}

=== FILE: main.js ===
let locale = "en";
let notebookRoot = "";

const tr = (zh, en) => (locale.toLowerCase().startsWith("en") ? en : zh);
const TARGET_EXTS = new Set([".pdf", ".docx", ".xlsx", ".pptx", ".csv", ".txt", ".epub"]);

function extOf(name) {
  const idx = name.lastIndexOf(".");
  return idx >= 0 ? name.slice(idx).toLowerCase() : "";
}

function loadState() {
  const res = callHost("host.storage.get", { key: "state" });
  return res?.found && res.value
    ? res.value
    : { scan_dir: "", open_mode: "workspace", files: [] };
}

function saveState(st) {
  callHost("host.storage.set", { key: "state", value: st });
}

function scanDocuments(dirPath) {
  if (!dirPath) return [];
  const found = [];
  let cursor = "";
  for (let page = 0; page < 10; page += 1) {
    const params = { path: dirPath, recursive: true, limit: 200 };
    if (cursor) params.cursor = cursor;
    const res = callHost("host.fs.list", params);
    const entries = Array.isArray(res?.entries) ? res.entries : [];
    for (const ent of entries) {
      if (ent.is_dir) continue;
      if (TARGET_EXTS.has(extOf(String(ent.name || "")))) {
        found.push({
          name: ent.name,
          rel: ent.rel_path || ent.name,
          path: ent.path,
          size: Number(ent.size || 0),
        });
      }
    }
    if (!res?.next_cursor || found.length >= 200) break;
    cursor = String(res.next_cursor);
  }
  return found.slice(0, 100);
}

function formatSize(bytes) {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${bytes} B`;
}

function openFileByMode(absPath, mode) {
  if (!absPath) {
    return { ok: false, tone: "warning", status: tr("未获取到有效文件路径", "No valid file path") };
  }
  if (mode === "external") {
    callHost("host.system.open_file", { path: absPath });
    return { ok: true, tone: "success", status: tr("已调用外部默认软件打开", "Opened in default external app") };
  }
  if (mode === "reveal") {
    callHost("host.system.reveal", { path: absPath });
    return { ok: true, tone: "info", status: tr("已在文件管理器中定位", "Revealed in file manager") };
  }
  callHost("host.workspace.open_file", { path: absPath, new_tab: true });
  return { ok: true, tone: "success", status: tr("已在 Block 标签页打开", "Opened in Block tab") };
}

function buildPage(st) {
  const activeDir = st.scan_dir || notebookRoot;
  const entries = (st.files || []).map((f, idx) => ({
    title: f.name,
    sub_text: f.rel,
    status: formatSize(f.size),
    tone: extOf(f.name) === ".pdf" ? "logs" : "config",
    tooltip: f.path,
    action_id: `open_idx_${idx}`,
  }));

  return {
    title: tr("文档识别与快速打开", "Document Scanner & Quick Opener"),
    status:
      st.files && st.files.length > 0
        ? tr(`发现 ${st.files.length} 份文档`, `${st.files.length} documents found`)
        : "",
    header_actions: [
      {
        id: "scan_now",
        label: tr("扫描目录", "Scan Folder"),
        busy_label: tr("扫描中...", "Scanning..."),
        variant: "primary",
      },
    ],
    cards: [
      {
        id: "scope",
        title: tr("扫描范围与打开方式", "Scope & Open Mode"),
        items: [
          {
            kind: "kv",
            rows: [
              {
                label: tr("目标目录", "Target Folder"),
                value: activeDir || tr("未选择（默认当前笔记本）", "Not set (active notebook)"),
                tooltip: activeDir,
              },
            ],
          },
          {
            kind: "segmented",
            id: "open_mode",
            label: tr("点击列表项时", "When Clicking a Document"),
            value: st.open_mode || "workspace",
            options: [
              { value: "workspace", label: tr("Block 内原生打开", "Open in Block") },
              { value: "external", label: tr("外部默认软件", "External App") },
              { value: "reveal", label: tr("定位文件夹", "Reveal") },
            ],
          },
          {
            kind: "actions",
            buttons: [
              { id: "pick_dir", label: tr("选择目录...", "Choose Folder..."), variant: "secondary" },
              { id: "save_mode", label: tr("保存打开方式", "Save Mode"), variant: "primary" },
            ],
          },
        ],
      },
      {
        id: "docs-list",
        title: tr("已识别的 PDF 与办公文档（点击直接打开）", "Detected PDFs & Documents (Click to Open)"),
        items: [
          {
            kind: "log_list",
            empty_text: tr("点击顶栏「扫描目录」列出文档", "Click 'Scan Folder' above to list documents"),
            entries,
          },
        ],
      },
    ],
  };
}

serve(async (method, params) => {
  switch (method) {
    case "plugin.initialize":
      locale = String(params?.locale || "en");
      notebookRoot = String(params?.notebook_root || "");
      return { ready: true };

    case "plugin.render": {
      const st = loadState();
      if (typeof params?.values?.open_mode === "string") {
        st.open_mode = params.values.open_mode;
      }
      return { page: buildPage(st), values: { open_mode: st.open_mode || "workspace" } };
    }

    case "plugin.action": {
      const actionId = String(params?.action_id || "");
      const st = loadState();
      if (typeof params?.values?.open_mode === "string") {
        st.open_mode = params.values.open_mode;
      }

      if (actionId === "pick_dir") {
        const picked = callHost("host.system.open_dialog", {
          title: tr("选择文档目录", "Select Document Folder"),
          directory: true,
        });
        if (!picked?.canceled && Array.isArray(picked?.paths) && picked.paths[0]) {
          st.scan_dir = picked.paths[0];
          st.files = scanDocuments(st.scan_dir);
          saveState(st);
          return {
            ok: true,
            tone: "success",
            status: tr(`已扫描 ${st.files.length} 份文档`, `Scanned ${st.files.length} documents`),
            page: buildPage(st),
          };
        }
        return { ok: false, tone: "info", status: tr("已取消选择", "Canceled") };
      }

      if (actionId === "save_mode") {
        saveState(st);
        return { ok: true, tone: "success", status: tr("已保存默认打开方式", "Saved open mode"), page: buildPage(st) };
      }

      if (actionId === "scan_now") {
        const targetDir = st.scan_dir || notebookRoot;
        if (!targetDir) {
          return { ok: false, tone: "warning", status: tr("请先打开笔记本或选择一个目录", "Open a notebook or pick a folder first") };
        }
        st.files = scanDocuments(targetDir);
        saveState(st);
        return {
          ok: true,
          tone: "success",
          status: tr(`共找到 ${st.files.length} 份文档`, `Found ${st.files.length} documents`),
          page: buildPage(st),
        };
      }

      if (actionId.startsWith("open_idx_")) {
        const idx = Number(actionId.slice("open_idx_".length));
        const item = st.files && st.files[idx];
        if (!item) return { ok: false, tone: "warning", status: tr("文档已过期，请重新扫描", "Stale entry, scan again") };
        return openFileByMode(item.path, st.open_mode || "workspace");
      }

      return { ok: false, status: tr("未知操作", "Unknown action") };
    }

    case "plugin.command": {
      const id = String(params?.command_id || "");
      const filePath = String(params?.context?.file || "");
      if (id === "open_in_block") return openFileByMode(filePath, "workspace");
      if (id === "open_external") return openFileByMode(filePath, "external");
      if (id === "reveal_file") return openFileByMode(filePath, "reveal");
      return { ok: false, status: tr("未知命令", "Unknown command") };
    }

    case "plugin.event":
      if (params?.event === "locale.changed" && params?.locale) locale = String(params.locale);
      return { handled: true };

    case "plugin.shutdown":
      return { ok: true };

    default:
      return {};
  }
});
```

## Using the example

1. Follow the [install guide](../reference/install-debug-and-store.md) with one complete example above.
2. **Right-click in file tree or tabs**: Right-click any PDF or document in the file tree or tab bar and choose **Open in New Block Tab** (Block's native preview) or **Open in External App** (OS default reader).
3. **Scan external folders**: Open **Settings → Installed → Document Scanner & Quick Opener**, click **Choose Folder…** or **Scan Folder**, and click any listed document row to launch it.
