<!-- ai-guide:skip-start -->
# Template 01 · Zero-Dependency Single-File Tool (Paste to Install)

> [← L0 Master Map](../00-architecture-and-router.md) · [Template 02: Note & AI →](02-note-editor-ai.md) · [Manifest & UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

This template demonstrates the fastest way to ship a Block plugin: **one `main.js` file** with an embedded `/* @block-plugin { ... } */` header block. No Git, no folder setup, and no build step are required. Users click **Paste Code to Install** in Block's App Store, and Block splits out `manifest.json` + `main.js` and **enables the plugin automatically**.

What it covers:
- Single-file embedded manifest (`/* @block-plugin {...} */`);
- Both synchronous and `async` `serve()` handlers (natively supported by `/runtime/block-sdk.js`);
- Declarative `UIPage` forms (`input`, `segmented`, `switch`, `visible_when`, `autosave`, `kv`, `log_list`, `actions`);
- Private persistence (`host.storage.get` / `host.storage.set`);
- Command Palette invocation + in-app toast banner (`plugin.command` + `host.ui.toast`);
- Bilingual `zh`/`en` locale switching with zero Emoji.

## 1. Complete Runnable Code (Paste Directly into Block)

```javascript
/* @block-plugin
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "quick-snippet-tool",
  "category": "tools",
  "name": {
    "zh": "快捷模板与计数器",
    "en": "Quick Snippet & Counter"
  },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "保存常用短语模板、记录执行历史，并在命令面板一键触发提示。",
    "en": "Store reusable snippet presets, log runs, and trigger them from the Command Palette."
  },
  "entry": {
    "js": "main.js"
  },
  "permissions": [],
  "surfaces": ["settings_page"],
  "contributes": {
    "commands": [
      {
        "id": "run_quick_tool",
        "title": {
          "zh": "执行快捷模板工具",
          "en": "Run Quick Snippet Tool"
        }
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M5 5h14v14H5z"],
    "stroke_paths": ["M5 5h14v14H5z", "M9 9h6", "M9 13h4"],
    "accent_paths": ["M15 13l2 2-2 2"]
  }
}
*/

// Pre-injected globals from /runtime/block-sdk.js:
// serve, callHost, notifyHost, log, HostRPCError
let locale = "en";
let caps = new Set();

const tr = (zh, en) => (locale.toLowerCase().startsWith("en") ? en : zh);

const DEFAULT_CONFIG = {
  mode: "prefix",
  prefix: "[TODO] ",
  tag: "daily",
  show_toast: true,
  run_count: 0,
  history: [],
};

function loadConfig() {
  const res = callHost("host.storage.get", { key: "config" });
  if (res && res.found && res.value && typeof res.value === "object") {
    return { ...DEFAULT_CONFIG, ...res.value };
  }
  return { ...DEFAULT_CONFIG };
}

function saveConfig(cfg) {
  callHost("host.storage.set", { key: "config", value: cfg });
}

function mergeDraft(base, values) {
  if (!values || typeof values !== "object") return base;
  const next = { ...base };
  if (typeof values.mode === "string") next.mode = values.mode;
  if (typeof values.prefix === "string") next.prefix = values.prefix;
  if (typeof values.tag === "string") next.tag = values.tag;
  if (typeof values.show_toast === "boolean") next.show_toast = values.show_toast;
  return next;
}

function buildPage(cfg) {
  const canAutosave = caps.has("form_autosave");
  const autosave = canAutosave ? { autosave: "save_config" } : {};
  const previewText =
    cfg.mode === "prefix"
      ? `${cfg.prefix}${tr("今日计划", "Today Plan")}`
      : `#${cfg.tag} ${tr("今日计划", "Today Plan")}`;

  return {
    title: tr("快捷模板与计数器", "Quick Snippet & Counter"),
    status:
      cfg.run_count > 0
        ? tr(`已执行 ${cfg.run_count} 次`, `Ran ${cfg.run_count} times`)
        : "",
    header_actions: [
      {
        id: "run_now",
        label: tr("立即测试", "Run Now"),
        busy_label: tr("执行中...", "Running..."),
        success_label: tr("已完成", "Done"),
        variant: "primary",
      },
    ],
    cards: [
      {
        id: "settings",
        title: tr("模板配置", "Template Settings"),
        items: [
          {
            kind: "segmented",
            id: "mode",
            label: tr("格式模式", "Format Mode"),
            value: cfg.mode,
            options: [
              { value: "prefix", label: tr("前缀", "Prefix") },
              { value: "tag", label: tr("标签", "Tag") },
            ],
            ...autosave,
          },
          {
            kind: "input",
            id: "prefix",
            label: tr("前缀文本", "Prefix Text"),
            value: cfg.prefix,
            placeholder: "[TODO] ",
            visible_when: { control_id: "mode", equals: "prefix" },
            ...autosave,
          },
          {
            kind: "input",
            id: "tag",
            label: tr("标签名", "Tag Name"),
            value: cfg.tag,
            placeholder: "daily",
            visible_when: { control_id: "mode", equals: "tag" },
            ...autosave,
          },
          {
            kind: "switch",
            id: "show_toast",
            label: tr("执行时弹出通知横幅", "Show Toast Banner on Run"),
            value: Boolean(cfg.show_toast),
            ...autosave,
          },
          {
            kind: "kv",
            rows: [
              { label: tr("当前预览", "Preview"), value: previewText },
              { label: tr("累计次数", "Total Runs"), value: String(cfg.run_count) },
            ],
          },
          {
            kind: "actions",
            buttons: [
              {
                id: "save_config",
                label: tr("保存配置", "Save Settings"),
                success_label: tr("已保存", "Saved"),
                variant: "primary",
              },
              {
                id: "reset_history",
                label: tr("清空记录", "Clear Log"),
                variant: "secondary",
              },
            ],
          },
        ],
      },
      {
        id: "history-card",
        title: tr("最近执行记录", "Recent Runs"),
        items: [
          {
            kind: "log_list",
            empty_text: tr("暂无执行记录", "No runs yet"),
            entries: (cfg.history || []).slice(0, 10),
          },
        ],
      },
    ],
  };
}

function nowHHMM() {
  const d = new Date();
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  return `${hh}:${mm}`;
}

function executeTool(cfg) {
  const output =
    cfg.mode === "prefix"
      ? `${cfg.prefix}${tr("新条目", "New Item")}`
      : `#${cfg.tag} ${tr("新条目", "New Item")}`;
  const next = {
    ...cfg,
    run_count: (cfg.run_count || 0) + 1,
    history: [
      {
        title: output,
        time: nowHHMM(),
        status: tr("成功", "OK"),
        tone: "success",
      },
      ...(cfg.history || []),
    ].slice(0, 20),
  };
  saveConfig(next);
  if (next.show_toast) {
    callHost("host.ui.toast", {
      message: tr("模板已生成", "Snippet Generated"),
      body: output,
      tone: "success",
    });
  }
  return { next, output };
}

// serve() natively supports both sync and async handlers; thrown errors map to JSON-RPC errors
serve(async (method, params) => {
  switch (method) {
    case "plugin.initialize": {
      locale = String(params?.locale || "en");
      caps = new Set(Array.isArray(params?.ui_capabilities) ? params.ui_capabilities : []);
      log("quick-snippet-tool initialized:", locale);
      return { ready: true };
    }

    case "plugin.render": {
      const cfg = mergeDraft(loadConfig(), params?.values);
      return {
        page: buildPage(cfg),
        values: {
          mode: cfg.mode,
          prefix: cfg.prefix,
          tag: cfg.tag,
          show_toast: cfg.show_toast,
        },
      };
    }

    case "plugin.action": {
      const actionId = String(params?.action_id || "");
      let cfg = mergeDraft(loadConfig(), params?.values);

      if (actionId === "save_config") {
        saveConfig(cfg);
        return {
          ok: true,
          tone: "success",
          status: tr("配置已保存", "Settings saved"),
          page: buildPage(cfg),
        };
      }

      if (actionId === "reset_history") {
        cfg = { ...cfg, run_count: 0, history: [] };
        saveConfig(cfg);
        return {
          ok: true,
          tone: "info",
          status: tr("已清空记录", "History cleared"),
          page: buildPage(cfg),
        };
      }

      if (actionId === "run_now") {
        const { next, output } = executeTool(cfg);
        return {
          ok: true,
          tone: "success",
          status: output,
          page: buildPage(next),
        };
      }

      return { ok: false, tone: "warning", status: tr("未知动作", "Unknown action") };
    }

    case "plugin.command": {
      if (params?.command_id === "run_quick_tool") {
        const cfg = loadConfig();
        const { output } = executeTool(cfg);
        callHost("host.ui.refresh", { surface: "settings_page" });
        return { ok: true, tone: "success", status: output };
      }
      return { ok: false, status: tr("未知命令", "Unknown command") };
    }

    case "plugin.event": {
      if (params?.event === "locale.changed" && params?.locale) {
        locale = String(params.locale);
      }
      return { handled: true };
    }

    case "plugin.shutdown": {
      // Never call host.* during shutdown; return cleanly within 2s
      return { ok: true };
    }

    default:
      return {};
  }
});
```

## 2. Graduating to a Multi-File Folder (for Store Publishing)

When you are ready to publish to GitHub, extract the JSON inside `/* @block-plugin {...} */` into `manifest.json` and add `README.md` / `README.en.md`:

```text
quick-snippet-tool/
├── manifest.json   # JSON extracted from the header comment
├── main.js         # Entry script
├── README.md       # Chinese README
└── README.en.md    # English README (required for official/bilingual plugins)
```

## Using the example

1. Follow the [install guide](../reference/install-debug-and-store.md) with one complete example above.
2. **Configure & test in Settings**: Open **Settings → Installed → Quick Snippet & Counter**, adjust the prefix/tag, and click **Run Now** in the titlebar to verify live preview, counter, history log, and toast banner.
3. **Run from anywhere**: Press `Cmd/Ctrl + Shift + P` in any note to open the Command Palette and execute **Run Quick Snippet Tool**.
