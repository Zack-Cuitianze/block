<!-- ai-guide:skip-start -->
# Template 04 · Custom File Viewer (Any Format · Zero-Copy Streaming)

> [← Template 03: File Tree & Open](03-file-tree-and-open.md) · [Template 05: Language & Theme →](05-language-and-theme.md) · [Manifest & UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

## Open a custom format in the built-in grid

Add this object to `contributes.file_viewers`. Each `.prices` file opens with pipe-separated columns. A comma, semicolon or tab (`"\t"`) also works. Omit `editable` for read-only access. This requires no HTML, script entry or permissions. Enabling user edits grants no script access to the file.

```json
{"id":"prices","title":{"zh":"价目表","en":"Prices"},"extensions":[".prices"],"renderer":"table","separator":"|","editable":true,"os_assoc":false}
```

## Use an offline web viewer

Follow this template whenever you want Block to open any custom file format in a tab (docx, xlsx, epub, PDF, images, audio/video, 3D models—small or multi-GB), with one golden rule: **never Base64-buffer large files in JS memory—stream them zero-copy over Block's same-origin HTTP Range protocol**.

This template shows both end-to-end patterns:
- **Pattern A (Recommended · Zero `main.js` · Zero Permissions Read-Only)**: Declarative `contributes.file_viewers` + `window.blockView.getFileUrl()` (`/__block_file__` Range stream) + `openWithDefaultApp()` / `revealInFolder()`. File tree visibility follows the user's settings. Extensions can register for OS "Open With".
- **Pattern B (Interactive Full-Canvas Stage)**: `contributes.stages` + `main.js` calling `host.fs.create_asset_url({ path })` → same-origin `/__asset/<token>/<filename>` Range stream.

> **PDF priority note**: Block already ships a native Ocean Paper PDF viewer at `priority: 100`. For custom formats (`.csv`, `.epub`, `.cbz`, `.parquet`), omit `priority` (defaults to `85`). Automatic matching caps plugin priority at `85`, so native PDF wins at `100`. A user preference for a matching viewer plugin raises it to `1000`. Bundle offline libraries (e.g., `pdf.min.mjs` + `pdf.worker.min.mjs`) locally inside `web/` (`web/` has no 4 MiB or 128-file hard cap)—**never** load external CDN `<script src="https://...">`.

---

## Part 1 · Pattern A: Zero-`main.js` Declarative Large-File / PDF Viewer (`contributes.file_viewers`)

Complete runnable viewer with zero external dependencies: fetches `/__block_file__` via `window.blockView.getFileUrl()`, inspects the PDF header using a 1 KiB HTTP `Range` request, streams the file natively inside `<iframe>`, follows light/dark themes automatically, and provides one-click **Reveal in Folder** and **Open in Default App** buttons.

```text
=== FILE: manifest.json ===
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "stream-pdf-viewer",
  "category": "tools",
  "name": {
    "zh": "流式 PDF 与大文件查看器",
    "en": "Streaming PDF & Large File Viewer"
  },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "零拷贝 Range 流式预览大体积 PDF，支持工具栏外开与定位所在文件夹。",
    "en": "Zero-copy Range-streaming viewer for large PDFs with one-click external open and folder reveal."
  },
  "permissions": [],
  "surfaces": [],
  "contributes": {
    "file_viewers": [
      {
        "id": "pdf-stream",
        "title": { "zh": "流式 PDF 查看器", "en": "Streaming PDF Viewer" },
        "extensions": [".pdf"],
        "entry": "web/viewer.html",
        "icon": "book",
        "editable": false,
        "os_assoc": true,
        "priority": 85
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M6 3h9l4 4v14H6z"],
    "stroke_paths": ["M6 3h9l4 4v14H6z", "M15 3v4h4"],
    "accent_paths": ["M9 13h6", "M9 17h4"]
  }
}

=== FILE: web/viewer.html ===
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <link rel="stylesheet" href="viewer.css" />
</head>
<body>
  <header class="bar">
    <div class="meta">
      <strong id="file-name">Loading...</strong>
      <span id="file-meta" class="muted"></span>
    </div>
    <div class="actions">
      <button id="btn-reveal" type="button">Reveal in Folder</button>
      <button id="btn-open-ext" type="button" class="primary">Open in Default App</button>
    </div>
  </header>
  <main class="stage">
    <iframe id="pdf-frame" title="PDF Preview"></iframe>
    <pre id="fallback-box" hidden></pre>
  </main>
  <script src="viewer.js"></script>
</body>
</html>

=== FILE: web/viewer.css ===
:root {
  --bg: #ffffff;
  --fg: #181a1f;
  --card: #f6f7f9;
  --border: #e2e6ec;
  --accent: #3d63dd;
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  height: 100%;
  background: var(--bg);
  color: var(--fg);
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  display: flex;
  flex-direction: column;
}
.bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 14px;
  background: var(--card);
  border-bottom: 1px solid var(--border);
}
.meta { display: flex; align-items: baseline; gap: 10px; min-width: 0; }
.meta strong { font-size: 13px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.muted { font-size: 12px; opacity: 0.68; white-space: nowrap; }
.actions { display: flex; gap: 8px; flex-shrink: 0; }
button {
  height: 28px;
  padding: 0 10px;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: var(--bg);
  color: var(--fg);
  font-size: 12px;
  cursor: pointer;
}
button.primary {
  border-color: var(--accent);
  color: var(--accent);
}
.stage { flex: 1; min-height: 0; display: flex; }
#pdf-frame { width: 100%; height: 100%; border: 0; background: var(--bg); }
#fallback-box { margin: 0; padding: 16px; width: 100%; overflow: auto; font-size: 12px; }

=== FILE: web/viewer.js ===
function applyTheme(_mode, p) {
  if (!p) return;
  const root = document.documentElement.style;
  if (p.bg) root.setProperty("--bg", p.bg);
  if (p.fg) root.setProperty("--fg", p.fg);
  if (p.cardBg) root.setProperty("--card", p.cardBg);
  if (p.border) root.setProperty("--border", p.border);
}

window.__blockSetTheme = applyTheme;

function formatBytes(n) {
  if (n >= 1024 * 1024 * 1024) return `${(n / (1024 ** 3)).toFixed(2)} GB`;
  if (n >= 1024 * 1024) return `${(n / (1024 ** 2)).toFixed(1)} MB`;
  if (n >= 1024) return `${Math.round(n / 1024)} KB`;
  return `${n} B`;
}

(async () => {
  const info = await window.blockView.getFileInfo();
  const isEn = String(info.locale || "").toLowerCase().startsWith("en");
  applyTheme(info.theme, info.palette);
  window.blockView.onThemeChange((t) => applyTheme(t.theme, t));

  document.getElementById("file-name").textContent = info.name;
  document.getElementById("btn-reveal").textContent = isEn ? "Reveal in Folder" : "定位文件";
  document.getElementById("btn-open-ext").textContent = isEn ? "Open in Default App" : "默认应用打开";

  document.getElementById("btn-reveal").addEventListener("click", () => {
    window.blockView.revealInFolder();
  });
  document.getElementById("btn-open-ext").addEventListener("click", () => {
    window.blockView.openWithDefaultApp();
  });

  // Zero-copy same-origin Range URL ("/__block_file__?v=...")
  const fileUrl = await window.blockView.getFileUrl();

  // Example: inspect first 1 KiB via HTTP Range without reading the whole file
  let headerInfo = "";
  try {
    const resp = await fetch(fileUrl, { headers: { Range: "bytes=0-1023" } });
    const headText = new TextDecoder("latin1").decode(await resp.arrayBuffer());
    const verMatch = headText.match(/%PDF-\d\.\d/);
    if (verMatch) headerInfo = ` · ${verMatch[0]}`;
  } catch (_) {}

  document.getElementById("file-meta").textContent =
    `${formatBytes(Number(info.size || 0))}${headerInfo}`;

  // Stream natively in iframe; for custom PDF.js rendering, bundle pdf.min.mjs/worker in web/vendor/ and pass { url: fileUrl }
  const frame = document.getElementById("pdf-frame");
  frame.src = fileUrl;
})();
```

---

## Part 2 · Pattern B: Interactive Stage + `host.fs.create_asset_url` (`contributes.stages`)

When you need a standalone interactive canvas (e.g., side-by-side PDF comparison, local media workstation, data canvas), call `host.fs.create_asset_url({ path })` in `main.js` to mint a page-scoped same-origin Range URL (`/__asset/<token>/<filename>`) and pass it to `host.stage.open`:

```text
=== FILE: manifest.json ===
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "media-asset-stage",
  "category": "tools",
  "name": { "zh": "大文件流式舞台示例", "en": "Large Asset Stream Stage" },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "选择任意本地 PDF 或视频，通过同源零拷贝资源流在独立舞台中打开。",
    "en": "Pick any local PDF or video and stream it zero-copy inside an offline WebView stage."
  },
  "entry": { "js": "main.js" },
  "permissions": ["system:fs", "system:dialogs"],
  "surfaces": [],
  "contributes": {
    "commands": [
      { "id": "open_stage", "title": { "zh": "打开流式媒体舞台", "en": "Open Streaming Media Stage" } }
    ],
    "stages": [
      {
        "id": "player",
        "title": { "zh": "流式预览舞台", "en": "Streaming Stage" },
        "entry": "web/stage.html",
        "full_window": false
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "stroke_paths": ["M4 5h16v14H4z", "M10 9l5 3-5 3V9z"]
  }
}

=== FILE: main.js ===
serve((method, params) => {
  switch (method) {
    case "plugin.initialize":
      return { ready: true };
    case "plugin.command": {
      if (params?.command_id !== "open_stage") return { ok: false };
      const picked = callHost("host.system.open_dialog", {
        title: "Choose PDF / Video / Audio",
        extensions: ["pdf", "mp4", "webm", "mp3", "png", "jpg"],
      });
      if (picked?.canceled || !picked?.paths?.[0]) {
        return { ok: false, tone: "info", status: "Canceled" };
      }
      const filePath = picked.paths[0];
      // Mint a same-origin zero-copy Range URL (/__asset/<token>/<name>) without buffering in JS
      const asset = callHost("host.fs.create_asset_url", { path: filePath });
      callHost("host.stage.open", {
        id: "player",
        state: {
          name: filePath.split(/[\\/]/).pop(),
          assetUrl: asset.url,
          size: asset.size || 0,
          mime: asset.mime_type || "",
        },
      });
      return { ok: true, status: "Stage opened" };
    }
    case "plugin.stage_action": {
      if (params?.action === "ping") return { ok: true, ts: Date.now() };
      return { ok: false };
    }
    case "plugin.shutdown":
      return { ok: true };
    default:
      return {};
  }
});

=== FILE: web/stage.html ===
<!doctype html>
<html>
<head>
  <meta charset="utf-8" />
  <style>
    html, body { margin: 0; height: 100%; display: flex; flex-direction: column; font-family: system-ui, sans-serif; }
    header { padding: 10px 14px; display: flex; justify-content: space-between; border-bottom: 1px solid #ddd; }
    main { flex: 1; min-height: 0; display: flex; align-items: center; justify-content: center; }
    iframe, video, img { width: 100%; height: 100%; border: 0; object-fit: contain; }
  </style>
</head>
<body>
  <header>
    <strong id="title">Stage</strong>
    <button id="close-btn" type="button">Close</button>
  </header>
  <main id="viewport"></main>
  <script>
    (async () => {
      // getInitState() flattens host.stage.open's state object directly onto the top level
      const st = (await window.blockView.getInitState()) || {};
      document.getElementById("title").textContent = st.name || "Asset";
      document.getElementById("close-btn").onclick = () => window.blockView.close();
      const vp = document.getElementById("viewport");
      if (String(st.mime).startsWith("video/")) {
        const v = document.createElement("video");
        v.controls = true;
        v.src = st.assetUrl;
        vp.appendChild(v);
      } else if (String(st.mime).startsWith("image/")) {
        const img = document.createElement("img");
        img.src = st.assetUrl;
        vp.appendChild(img);
      } else {
        const f = document.createElement("iframe");
        f.src = st.assetUrl;
        vp.appendChild(f);
      }
    })();
  </script>
</body>
</html>
```

## Using the example

1. Follow the [install guide](../reference/install-debug-and-store.md) with one complete example above.
2. **Use Pattern A (tab viewer)**: Click a visible `.pdf` in the file tree or drag a PDF into Block. The native viewer opens it by default.
3. **Use Pattern B (stage streaming)**: Press `Cmd/Ctrl + Shift + P`, run **Open Streaming Media Stage**, and select any local PDF or video to stream zero-copy via `/__asset/...`.
