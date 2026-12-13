<!-- ai-guide:skip-start -->
# 模板 05 · 零 JS 语言高亮扩展与 Ocean Paper 主题皮肤

> [← 模板 04：大文件与 PDF 查看器](04-large-file-viewer.md) · [参考 01：全量 API 字典 →](../reference/host-api-reference.md) · [清单与 UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

这两类扩展无需编写后台运行时脚本即可工作（或只需极简控制页），适合作为「零进程、零权限」的高可靠扩展范例。

---

## 一、纯声明式代码高亮语言扩展（零 JS · 零权限）

当 `manifest.category` 为 `"language"`、`permissions` 为 `[]`、`surfaces` 为 `[]`、省略 `entry` 且仅声明 `contributes.languages` 时，Block 以**零子进程、零权限**模式加载语法包：
- 同时作用于**打开文件夹时的源码编辑器**与 **Markdown 围栏代码块**（按 `aliases`/`id` 匹配）；
- 扩展名与内置语言重名时**插件优先**；
- 启用后自动同步扩展名到 macOS / Windows / Linux 系统「打开方式」菜单，卸载/停用实时生效。

> 完整 25 个合法 `token` 名称、`GrammarRule` 扫描器规则与内置语言列表，见 [清单、UI 与扩展点参考](../reference/manifest-and-ui-schema.md#声明式语言语法-grammarsjson)。

### 完整可运行代码（`.logfmt` 日志语言扩展）

```text
=== FILE: manifest.json ===
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "logfmt-lang",
  "category": "language",
  "name": {
    "zh": "Logfmt 结构化日志高亮",
    "en": "Logfmt Structured Log Highlighting"
  },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "为 .logfmt 与 .slog 结构化日志文件提供源码和代码块语法高亮。",
    "en": "Syntax highlighting for .logfmt and .slog structured log files in source editor and code blocks."
  },
  "permissions": [],
  "surfaces": [],
  "contributes": {
    "languages": [
      {
        "id": "logfmt",
        "name": {
          "zh": "Logfmt 日志",
          "en": "Logfmt Log"
        },
        "extensions": [".logfmt", ".slog"],
        "filenames": ["app.logfmt"],
        "aliases": ["logfmt", "slog"],
        "display_tags": [".logfmt", ".slog"],
        "grammar": "grammars/logfmt.json"
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M5.5 3.5h8.5l4.5 4.5v12.5a1.5 1.5 0 0 1-1.5 1.5H7a1.5 1.5 0 0 1-1.5-1.5v-17Z"],
    "stroke_paths": [
      "M5.5 3.5h8.5l4.5 4.5v12.5a1.5 1.5 0 0 1-1.5 1.5H7a1.5 1.5 0 0 1-1.5-1.5v-17Z",
      "M14 3.5V8h4.5"
    ],
    "accent_paths": ["M9 12.5h6", "M9 16h4"]
  }
}

=== FILE: grammars/logfmt.json ===
{
  "schema_version": 1,
  "line_comment": "#",
  "tab_size": 2,
  "brackets": [["[", "]"], ["{", "}"]],
  "auto_close": [["\"", "\""], ["[", "]"]],
  "initial_state": "root",
  "states": {
    "root": [
      { "match": "#.*$", "line_start": true, "token": "comment" },
      { "match": "/\\*", "token": "comment", "push": "block_comment" },
      { "match": "(level)(=)(error|fatal|panic)\\b", "captures": { "1": "property", "2": "operator", "3": "deleted" } },
      { "match": "(level)(=)(warn|warning)\\b", "captures": { "1": "property", "2": "operator", "3": "invalid" } },
      { "match": "(level)(=)(info|debug)\\b", "captures": { "1": "property", "2": "operator", "3": "inserted" } },
      { "match": "([A-Za-z_][A-Za-z0-9_.-]*)(=)", "captures": { "1": "property", "2": "operator" } },
      { "match": "\"(?:\\\\.|[^\"\\\\])*\"", "token": "string" },
      { "match": "\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(?:\\.\\d+)?(?:Z|[+-]\\d{2}:\\d{2})", "token": "constant" },
      { "match": "(?:true|false|null)\\b", "token": "constant" },
      { "match": "-?[0-9]+(?:\\.[0-9]+)?(?:ms|s|m|h|B|KiB|MiB)?\\b", "token": "number" },
      { "match": "[A-Za-z_][A-Za-z0-9_./:-]*", "token": "text" },
      { "match": "[ \\t]+", "token": "text" }
    ],
    "block_comment": [
      { "match": "\\*/", "token": "comment", "pop": true },
      { "match": "[^*]+|\\*", "token": "comment" }
    ]
  },
  "sample": "# Service startup log\ntime=2026-12-09T08:30:00Z level=info msg=\"server ready\" port=8080 latency=12.4ms\ntime=2026-12-09T08:31:02Z level=error msg=\"timeout\" retry=true"
}
```

---

## 二、Ocean Paper 主题皮肤插件（`contributes.themes`，须包含 `entry`）

主题皮肤通过 `contributes.themes` 声明一份或多份 JSON 皮肤文件，支持覆盖 `shell_style`（`"glass"` 液态玻璃浮动外壳 / `"solid"` 经典实心 Ocean Paper 外壳）以及 `light`、`dark`、`surfaces`、`fonts`、`chrome_dark`、`quick_note`、`ai_indicator`。

> 注意：`contributes.themes` **不属于纯声明式扩展，必须在 `manifest.json` 填写 `entry`**（否则校验直接报错）；且皮肤 JSON 中的调色板键名**严格区分大小写（必须 PascalCase）**，写小写键名（如 `"paper"`/`"muted"`）会被静默忽略。`ui:appearance` 属于默认放行权限，全系统免显式声明；完整 100 个合法 Token 键名见 [清单、UI 与扩展点参考 §4.5](../reference/manifest-and-ui-schema.md#45-主题皮肤完整规范-themesjson)。

### 完整可运行代码（暖纸护眼主题皮肤 + 命令快速切换）

```text
=== FILE: manifest.json ===
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "warm-paper-skin",
  "category": "appearance",
  "name": {
    "zh": "暖纸书写主题",
    "en": "Warm Paper Theme"
  },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "提供柔和暖纸护眼浅色与经典实心外壳模式，适合长时间阅读和写作。",
    "en": "Soft warm paper palette with classic solid shell chrome for long writing sessions."
  },
  "entry": {
    "js": "main.js"
  },
  "permissions": [],
  "surfaces": ["settings_page"],
  "contributes": {
    "themes": [
      {
        "id": "warm-paper",
        "title": { "zh": "暖纸护眼", "en": "Warm Paper" },
        "file": "themes/warm-paper.json"
      }
    ],
    "commands": [
      {
        "id": "toggle_warm_paper",
        "title": { "zh": "切换暖纸护眼主题", "en": "Toggle Warm Paper Theme" }
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M12 3a9 9 0 1 0 9 9 3 3 0 0 1-3 3h-1.5a1.5 1.5 0 0 0 0 3 1 1 0 0 1 0 2A9 9 0 0 1 12 3Z"],
    "stroke_paths": ["M12 3a9 9 0 1 0 9 9 3 3 0 0 1-3 3h-1.5a1.5 1.5 0 0 0 0 3 1 1 0 0 1 0 2A9 9 0 0 1 12 3Z"],
    "accent_paths": ["M8.5 10.5h.01", "M12 8h.01", "M15.5 10.5h.01"]
  }
}

=== FILE: themes/warm-paper.json ===
{
  "id": "warm-paper",
  "shell_style": "solid",
  "light": {
    "Paper": "#faf6ef",
    "Shell": "#f3ede2",
    "Sidebar": "#f3ede2",
    "Card": "#ffffff",
    "Text": "#2c2825",
    "TextSecondary": "#726a61",
    "Hairline": "#e2d9c9",
    "Accent": "#4d72bd"
  },
  "dark": {
    "Paper": "#1b1a18",
    "Shell": "#22201d",
    "Sidebar": "#22201d",
    "Card": "#272521",
    "Text": "#ebe6dd",
    "TextSecondary": "#9c9488",
    "Hairline": "#35312b",
    "Accent": "#7da0e8"
  }
}

=== FILE: main.js ===
let locale = "zh";
const tr = (zh, en) => (locale.toLowerCase().startsWith("en") ? en : zh);

function getSkinEnabled() {
  const st = callHost("host.ui.theme_skin_state", {});
  return Boolean(st && st.enabled && st.id === "warm-paper");
}

function setSkin(enabled) {
  callHost("host.ui.set_theme_skin", { id: "warm-paper", enabled: Boolean(enabled) });
}

function buildPage(enabled) {
  return {
    title: tr("暖纸书写主题", "Warm Paper Theme"),
    cards: [
      {
        id: "skin",
        title: tr("外观开关", "Theme Toggle"),
        items: [
          {
            kind: "switch",
            id: "enabled",
            label: tr("启用暖纸护眼主题（实心外壳）", "Enable Warm Paper Theme (Solid Shell)"),
            value: enabled,
          },
          {
            kind: "actions",
            buttons: [
              {
                id: "apply",
                label: tr("应用设置", "Apply"),
                success_label: tr("已更新", "Applied"),
                variant: "primary",
              },
            ],
          },
        ],
      },
    ],
  };
}

serve((method, params) => {
  switch (method) {
    case "plugin.initialize":
      locale = String(params?.locale || "zh");
      return { ready: true };

    case "plugin.render": {
      const enabled =
        typeof params?.values?.enabled === "boolean"
          ? params.values.enabled
          : getSkinEnabled();
      return { page: buildPage(enabled), values: { enabled } };
    }

    case "plugin.action": {
      if (params?.action_id === "apply") {
        const next = Boolean(params?.values?.enabled);
        setSkin(next);
        return {
          ok: true,
          tone: "success",
          status: next
            ? tr("已切换到暖纸护眼主题", "Warm Paper theme enabled")
            : tr("已恢复默认主题", "Restored default theme"),
          page: buildPage(next),
          values: { enabled: next },
        };
      }
      return { ok: false, status: tr("未知操作", "Unknown action") };
    }

    case "plugin.command": {
      if (params?.command_id === "toggle_warm_paper") {
        const next = !getSkinEnabled();
        setSkin(next);
        callHost("host.ui.refresh", { surface: "settings_page" });
        return {
          ok: true,
          tone: "success",
          status: next
            ? tr("已开启暖纸主题", "Warm Paper enabled")
            : tr("已关闭暖纸主题", "Warm Paper disabled"),
        };
      }
      return { ok: false, status: tr("未知命令", "Unknown command") };
    }

    case "plugin.event":
      if (params?.event === "locale.changed" && params?.locale) {
        locale = String(params.locale);
      }
      return { handled: true };

    case "plugin.shutdown":
      return { ok: true };

    default:
      return {};
  }
});
```

## 使用示例

1. 按[安装指南](../reference/install-debug-and-store.md)安装上方一组完整代码。
2. **体验语言高亮**：在任意 Markdown 笔记中输入 ```` ```logfmt ```` 代码块，或在 Block 中打开 `.logfmt` 文件即可看到实时语法着色；同时系统右键「打开方式」会自动同步 `.logfmt` 与 `.slog`。
3. **切换主题皮肤**：打开「设置 → 已安装 → 暖纸书写主题」打开开关并点 **「应用设置」**，或按 `Cmd/Ctrl + Shift + P` 执行 **「切换暖纸护眼主题」** 立即生效；停用或卸载插件时自动恢复默认外观。
