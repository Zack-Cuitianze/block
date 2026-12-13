<!-- ai-guide:skip-start -->
# Template 05 · Zero-JS Language Highlighting & Ocean Paper Theme Skin

> [← Template 04: Large File & PDF Viewer](04-large-file-viewer.md) · [Ref 01: Full Host API →](../reference/host-api-reference.md) · [Manifest & UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

Both extension types work with minimal or zero background code, making them fast, safe, and zero-permission starting points.

---

## Part 1 · Pure Declarative Language Extension (Zero JS · Zero Permissions)

When `manifest.category` is `"language"`, `permissions` is `[]`, `surfaces` is `[]`, `entry` is omitted, and only `contributes.languages` is declared, Block loads the grammar directly in-host with **zero sandbox process and zero permissions**:
- Highlights both **the source code editor** and **Markdown fenced code blocks** (matched by `aliases` / `id`);
- Takes precedence over built-in grammars on matching extensions, filenames, or aliases;
- Automatically registers file extensions into macOS, Windows, and Linux "Open With" menus and removes them cleanly on disable/uninstall.

> For all 25 valid `token` names, `GrammarRule` scanner semantics, and the built-in language list, see [Manifest, UI & Contributions Reference](../reference/manifest-and-ui-schema.md#declarative-language-grammars-grammarsjson).

### Complete Runnable Code (`.logfmt` Structured Log Language)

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

## Part 2 · Ocean Paper Theme Skin (`contributes.themes`, Requires `entry`)

Theme skins declare one or more JSON skin files under `contributes.themes`. A skin JSON can set `shell_style` (`"glass"` Liquid Glass floating shell or `"solid"` classic Ocean Paper shell) alongside optional `light`, `dark`, `surfaces`, `fonts`, `chrome_dark`, `quick_note`, and `ai_indicator` tokens.

> Note: `contributes.themes` **is NOT pure declarative—`manifest.json` must provide `entry`** (omitting `entry` fails validation). Palette token keys in skin JSONs are **strictly case-sensitive PascalCase** (lowercase keys like `"paper"`/`"muted"` are silently ignored). `ui:appearance` is default-allowed and exempted system-wide; see [Manifest, UI & Contributions Reference §4.5](../reference/manifest-and-ui-schema.md#45-theme-skin-specification-themesjson) for all 100 valid token keys.

### Complete Runnable Code (Warm Paper Theme + Quick Command Toggle)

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
let locale = "en";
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
      locale = String(params?.locale || "en");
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

## Using the example

1. Follow the [install guide](../reference/install-debug-and-store.md) with one complete example above.
2. **Test syntax highlighting**: Type a ```` ```logfmt ```` fenced code block in any note or open a `.logfmt` file in Block; `.logfmt` and `.slog` also sync into your OS "Open With" menu automatically.
3. **Toggle the theme skin**: Open **Settings → Installed → Warm Paper Theme**, flip the switch, and click **Apply**—or press `Cmd/Ctrl + Shift + P` and run **Toggle Warm Paper Theme**. Disabling or uninstalling restores the default theme immediately.
