<!-- ai-guide:skip-start -->
# 模板 01 · 零依赖单文件工具插件（粘贴即装）

> [← L0 总控地图](../00-architecture-and-router.md) · [模板 02：笔记与 AI →](02-note-editor-ai.md) · [清单与 UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

本模板展示最轻量的 Block 插件形态：**仅需 1 个 `main.js` 文件**（顶部内嵌 `/* @block-plugin { ... } */` 元数据注释），无需 Git、无需建目录、无需构建工具。用户在 Block 应用商店点击 **「粘贴代码安装」** 即可自动拆出 `manifest.json` + `main.js` 并**立即启用**。

涵盖能力：
- 单文件元数据声明（`/* @block-plugin {...} */`）；
- `serve` 同步与 `async` 回调通吃（`/runtime/block-sdk.js` 原生驱动微任务）；
- 声明式 `UIPage` 表单（`input`、`segmented`、`switch`、`visible_when`、`autosave`、`kv`、`log_list`、`actions`）；
- 插件私有存储（`host.storage.get` / `host.storage.set`）；
- 命令面板调用与右上角通知横幅（`plugin.command` + `host.ui.toast`）；
- 中英双语切换与零 Emoji 规范。

## 1. 完整可运行代码（单文件直接粘贴安装）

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

// Block 自动注入全局工具：serve / callHost / notifyHost / log / HostRPCError
let locale = "zh";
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

// serve 同时支持同步函数与 async 函数；报错会自动包装为 JSON-RPC error
serve(async (method, params) => {
  switch (method) {
    case "plugin.initialize": {
      locale = String(params?.locale || "zh");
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
      // 关闭阶段严禁调用任何 host.* RPC，2 秒内直接返回即可
      return { ok: true };
    }

    default:
      return {};
  }
});
```

## 2. 拆分为多文件目录（准备公开发布时）

当你要把单文件插件发布到 GitHub 商店时，只需把顶部 `/* @block-plugin {...} */` 里的 JSON 另存为独立 `manifest.json`，并补齐 `README.md` / `README.en.md`：

```text
quick-snippet-tool/
├── manifest.json   # 顶部注释块内的 JSON 原样拷贝
├── main.js         # 去掉顶部注释块（保留亦可）
├── README.md       # 中文说明
└── README.en.md    # 英文说明（可选，官方/双语插件必填）
```

## 使用示例

1. 按[安装指南](../reference/install-debug-and-store.md)安装上方一组完整代码。
2. **在设置页配置与测试**：在「设置」左侧 **「已安装」** 分组下点开 **「快捷模板与计数器」**，修改前缀/标签并点击顶栏 **「立即测试」**，即可看到预览、计数、记录列表与右上角 Toast 反馈。
3. **随手命令调用**：在任意笔记页按 `Cmd/Ctrl + Shift + P` 打开命令面板，搜索并执行 **「执行快捷模板工具」** 即可立刻触发并同步刷新记录。
