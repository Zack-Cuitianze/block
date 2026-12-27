<!-- ai-guide:skip-start -->
# 模板 04 · 自定义文件查看器（任意格式 · 零拷贝流式范例）

> [← 模板 03：文件树与打开](03-file-tree-and-open.md) · [模板 05：语言与主题 →](05-language-and-theme.md) · [清单与 UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

## 让自定义格式使用内置表格

将下面的对象放入 `contributes.file_viewers`。每个 `.prices` 文件会按竖线分列。还可指定逗号、分号或制表符（`"\t"`）。省略 `editable` 时只读。无需 HTML、脚本入口或读写权限。启用编辑只允许用户操作表格，脚本访问仍需单独授权。

```json
{"id":"prices","title":{"zh":"价目表","en":"Prices"},"extensions":[".prices"],"renderer":"table","separator":"|","editable":true,"os_assoc":false}
```

## 使用离线网页查看器

想让 Block 在标签页里打开任意自定义格式（如 docx、xlsx、epub、PDF、图片、音视频、3D 模型等，无论小文件还是 GB 级大文件），都照这份模板做；核心原则只有一条：**绝不把大文件 Base64 塞进 JS 内存，而是走同源 HTTP Range 流零拷贝直出**。

本模板提供两种完整范例：
- **方式 A（强烈推荐 · 零 `main.js` · 只读零权限）**：纯声明式 `contributes.file_viewers` + `window.blockView.getFileUrl()`（`/__block_file__` Range 流）+ `openWithDefaultApp()` / `revealInFolder()`。文件树遵循用户的显示设置，扩展名可同步到系统「打开方式」。
- **方式 B（交互式独立大画布）**：`contributes.stages` + `main.js` 调 `host.fs.create_asset_url({ path })` 生成 `/__asset/<token>/<name>` 同源 Range 流。

> **关于 PDF 优先级**：Block 已内置原生 Ocean Paper PDF 阅读器（`priority: 100`）。如果你的查看器面向自定义格式（如 `.csv`、`.epub`、`.cbz`、`.parquet`），省略 `priority`（默认 `85`）即可；自动匹配时插件最高 `85`，内置 PDF 的 `100` 胜出。用户把匹配插件设为首选查看器后，宿主将其优先级提升到 `1000`。三方库（如 `pdf.min.mjs` / `pdf.worker.min.mjs`）必须离线放进插件 `web/` 目录，`web/` 已取消 4 MiB 单文件与 128 文件硬限，**严禁**写外网 CDN `<script src="https://...">`。

---

## 一、方式 A：零 `main.js` 纯声明式大文件/PDF 查看器（`contributes.file_viewers`）

以下示例完整可运行，不依赖任何外部 CDN：通过 `window.blockView.getFileUrl()` 获取同源 `/__block_file__` Range 流，既支持直接在 `<iframe src="...">` 内原生流式渲染 PDF（浏览器/WebView2/WKWebView 内置引擎按需分页拉流，不占 JS 堆），也演示了按字节 Range 读取前 64 KiB 解析文件头信息，并提供 Ocean Paper 顶部工具栏：**缩放、用外部默认应用打开（`openWithDefaultApp`）、在文件夹中定位（`revealInFolder`）与深浅色主题联动**。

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
<html lang="zh-CN">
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
      <button id="btn-reveal" type="button">定位文件</button>
      <button id="btn-open-ext" type="button" class="primary">默认应用打开</button>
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

  // 关键：获取同源 Range 流地址（"/__block_file__?v=..."），绝不把大文件 Base64 读进内存
  const fileUrl = await window.blockView.getFileUrl();

  // 示例：仅通过 HTTP Range 拉取前 1024 字节校验 PDF 头，零内存开销
  let headerInfo = "";
  try {
    const resp = await fetch(fileUrl, { headers: { Range: "bytes=0-1023" } });
    const headText = new TextDecoder("latin1").decode(await resp.arrayBuffer());
    const verMatch = headText.match(/%PDF-\d\.\d/);
    if (verMatch) headerInfo = ` · ${verMatch[0]}`;
  } catch (_) {}

  document.getElementById("file-meta").textContent =
    `${formatBytes(Number(info.size || 0))}${headerInfo}`;

  // 同源 iframe 直接消费 Range 流；如需集成 PDF.js，将 pdf.min.mjs/worker 放入 web/vendor/ 并传入 { url: fileUrl }
  const frame = document.getElementById("pdf-frame");
  frame.src = fileUrl;
})();
```

---

## 二、方式 B：交互舞台 + `host.fs.create_asset_url` 零拷贝流（`contributes.stages`）

当你的插件需要**独立全画布交互舞台**（例如同时对比多份 PDF、本地视频剪辑台、数据集画布），用 `main.js` 调 `host.fs.create_asset_url({ path })` 换取同源相对路径 `/__asset/<token>/<filename>`，再传给 `host.stage.open`：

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
      // 生成同源零拷贝 Range 流 URL（/__asset/<token>/<name>），绝不读取文件字节进 JS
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
      // getInitState() 直接将 host.stage.open 传入的 state 铺平在顶层（无 state 包装层）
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

## 使用示例

1. 按[安装指南](../reference/install-debug-and-store.md)安装上方一组完整代码。
2. **体验方式 A（标签页查看器）**：点击文件树中可见的 `.pdf`，或直接把本地 PDF 拖进 Block，默认由内置阅读器打开。
3. **体验方式 B（舞台流）**：按 `Cmd/Ctrl + Shift + P` 执行 **「打开流式媒体舞台」**，选择任意本地 PDF/视频，舞台即通过同源 `/__asset/...` Range 流直接播放，不占 JS 内存。
