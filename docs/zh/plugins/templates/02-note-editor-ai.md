<!-- ai-guide:skip-start -->
# 模板 02 · 笔记读写、选区编辑、AI 生成与保存钩子

> [← 模板 01：单文件工具](01-single-file-tool.md) · [模板 03：文件树与打开 →](03-file-tree-and-open.md) · [全量 API 字典](../reference/host-api-reference.md)

---
<!-- ai-guide:skip-end -->

本模板演示最常见的「笔记 + AI 助手」插件：
- **读取与乐观并发写入笔记**：`host.notes.read` 获取 `revision`（64 位小写 SHA-256），写入 `host.notes.write` 时携带 `expected_revision`，正确捕获 `-32006`（编辑器存在未保存修改或并发版本冲突）；
- **编辑器选区读写**：`host.editor.selection` 读取当前选中正文，`host.editor.insert` 按 `mode: "replace"` 或 `"insert"` 原生插块并立即落盘；
- **调用宿主已配置 AI 模型**：先调 `host.ai.status` 检查就绪态，再调 `host.ai.complete` 生成结果（不可用时提示用户前往 AI 设置或用 `host.ai.open_with_prompt` 打开面板）；
- **保存自动触发钩子**：订阅 `events:note_saved` 接收 `note.saved` / `note.deleted`（宿主不会把插件自己写入的事件回投给插件，天然防死循环）。

## 1. 完整可运行代码（多文件直接粘贴安装）

> 多文件代码使用 `=== FILE: 相对路径 ===` 分隔，用户整段复制到 Block「粘贴代码安装」即可自动拆盘安装。

```text
=== FILE: manifest.json ===
{
  "app": "blockmd",
  "schema_version": 1,
  "id": "ai-note-polisher",
  "category": "ai",
  "name": {
    "zh": "AI 选区润色与摘要",
    "en": "AI Selection Polisher & Summary"
  },
  "version": "1.0.0",
  "author": "Your Name",
  "summary": {
    "zh": "右键一键润色选中段落、为当前笔记顶部补充摘要，并在保存时自动统计字数。",
    "en": "Polish selected text from the editor menu, prepend AI summaries, and log word counts on save."
  },
  "entry": {
    "js": "main.js"
  },
  "permissions": [
    "notes:read",
    "notes:write",
    "editor:read",
    "editor:write",
    "ai:complete",
    "events:note_saved"
  ],
  "permission_reasons": {
    "notes:read": {
      "zh": "读取当前笔记正文以生成摘要与统计字数。",
      "en": "Read the active note body to generate summaries and count words."
    },
    "notes:write": {
      "zh": "把生成的摘要安全写回笔记顶部（带版本冲突保护）。",
      "en": "Safely prepend generated summaries back to the note with revision checks."
    },
    "editor:read": {
      "zh": "读取你在编辑器中选中的段落文本。",
      "en": "Read the text you selected in the editor."
    },
    "editor:write": {
      "zh": "将润色后的文本替换回当前选区。",
      "en": "Replace the active selection with the polished text."
    },
    "ai:complete": {
      "zh": "调用 Block 已配置的 AI 模型完成润色和摘要。",
      "en": "Call Block's configured AI model to polish text and summarize notes."
    }
  },
  "surfaces": ["settings_page"],
  "contributes": {
    "commands": [
      {
        "id": "polish_selection",
        "title": { "zh": "AI 润色选中内容", "en": "AI Polish Selection" },
        "shortcut": "cmd-alt-r"
      },
      {
        "id": "prepend_summary",
        "title": { "zh": "为当前笔记生成摘要", "en": "Prepend AI Summary to Note" }
      }
    ],
    "editor_menu": [
      {
        "id": "editor_polish",
        "title": { "zh": "AI 润色选区", "en": "AI Polish Selection" },
        "command": "polish_selection"
      }
    ],
    "page_menu": [
      {
        "id": "page_summary",
        "title": { "zh": "在顶部生成 AI 摘要", "en": "Prepend AI Summary" },
        "command": "prepend_summary"
      }
    ]
  },
  "icon": {
    "view_box": "0 0 24 24",
    "fill_paths": ["M6 4h12v16H6z"],
    "stroke_paths": ["M6 4h12v16H6z", "M9 9h6", "M9 13h4"],
    "accent_paths": ["M16 14l1 2 2 1-2 1-1 2-1-2-2-1 2-1 1-2z"]
  }
}

=== FILE: main.js ===
import { serve, callHost, HostRPCError } from '/runtime/block-sdk.js';
let locale = "zh";
let notebookRoot = "";

const tr = (zh, en) => (locale.toLowerCase().startsWith("en") ? en : zh);

const DEFAULTS = {
  tone: "concise",
  auto_log_save: true,
  recent_saves: [],
};

function loadConfig() {
  const res = callHost("host.storage.get", { key: "config" });
  return res?.found && res.value ? { ...DEFAULTS, ...res.value } : { ...DEFAULTS };
}

function saveConfig(cfg) {
  callHost("host.storage.set", { key: "config", value: cfg });
}

function ensureAIReady() {
  const st = callHost("host.ai.status", {});
  if (!st || !st.enabled || !st.ready) {
    return {
      ok: false,
      status: tr("请先在「设置 → AI」配置可用模型", "Configure an AI model in Settings -> AI first"),
    };
  }
  return { ok: true };
}

function polishSelection(context) {
  const ready = ensureAIReady();
  if (!ready.ok) return { ok: false, tone: "warning", status: ready.status };

  const sel = callHost("host.editor.selection", {});
  const raw = String(sel?.text || "").trim();
  if (!sel?.selection_token || (context?.note && context.note !== sel.note) ||
      (context?.selection && context.selection !== sel.text)) {
    return { ok: false, tone: "warning", status: tr("无法确认原选区，请重新选择或更新 Block", "Reselect the text or update Block") };
  }
  if (!raw) {
    return {
      ok: false,
      tone: "warning",
      status: tr("请先在编辑器中选中一段文字", "Select some text in the editor first"),
    };
  }

  const cfg = loadConfig();
  const styleHint =
    cfg.tone === "formal"
      ? tr("专业、书面、逻辑清晰", "formal, clear, and structured")
      : tr("简洁、自然、保留原意", "concise, natural, preserving original meaning");

  const ai = callHost("host.ai.complete", {
    system_prompt: `Rewrite the user's Markdown snippet in a ${styleHint} style. Return only the rewritten Markdown without extra fences or commentary.`,
    user_prompt: raw,
  });

  const rewritten = String(ai?.text || "").trim();
  if (!rewritten) {
    return { ok: false, tone: "danger", status: tr("AI 未返回内容", "AI returned empty text") };
  }

  try {
    callHost("host.editor.insert", {
      text: rewritten, note: sel.note, expected_selection: sel.selection_token, mode: "replace",
    });
  } catch (err) {
    if (!(err instanceof HostRPCError) || ![-32004, -32006].includes(err.code)) throw err;
    return { ok: false, tone: "warning", status: tr("请检查当前笔记和选区，确认后重新润色", "Check the note and selection before trying again") };
  }
  return {
    ok: true,
    tone: "success",
    status: tr("已替换选中文本", "Selection polished and replaced"),
  };
}

function prependSummary(context) {
  const ready = ensureAIReady();
  if (!ready.ok) return { ok: false, tone: "warning", status: ready.status };

  const active = callHost("host.notes.active", {});
  const notePath = String(context?.note || active?.path || "").trim();
  if (!notePath) {
    return { ok: false, tone: "warning", status: tr("当前没有打开的 Markdown 笔记", "No active Markdown note") };
  }

  const doc = callHost("host.notes.read", { path: notePath });
  const content = String(doc?.content || "");
  if (!content.trim()) {
    return { ok: false, tone: "warning", status: tr("笔记内容为空", "Note is empty") };
  }

  const ai = callHost("host.ai.complete", {
    system_prompt: "Summarize the Markdown note into 2-3 concise bullet points in the same language as the note. Output Markdown bullet list only.",
    user_prompt: content.slice(0, 12000),
  });
  const summary = String(ai?.text || "").trim();
  if (!summary) {
    return { ok: false, tone: "danger", status: tr("AI 摘要生成为空", "Empty summary returned") };
  }

  const block = `> **${tr("摘要", "Summary")}**\n>\n${summary
    .split(/\r?\n/)
    .map((line) => `> ${line}`)
    .join("\n")}\n\n`;

  try {
    const res = callHost("host.notes.write", {
      path: notePath,
      content: block + content,
      expected_revision: doc.revision,
    });
    return {
      ok: true,
      tone: "success",
      status: res?.changed
        ? tr("已将摘要写入笔记顶部", "Summary prepended to note")
        : tr("内容无变化", "No changes needed"),
    };
  } catch (err) {
    // -32006 表示编辑器有未保存修改、处于虚拟预览，或磁盘版本已变更
    if (err instanceof HostRPCError && err.code === -32006) {
      return {
        ok: false,
        tone: "warning",
        status: tr(
          "请先按 Cmd/Ctrl+S 保存当前笔记后再写入摘要",
          "Save unsaved edits (Cmd/Ctrl+S) before prepending the summary",
        ),
      };
    }
    throw err;
  }
}

function buildPage(cfg) {
  return {
    title: tr("AI 选区润色与摘要", "AI Selection Polisher & Summary"),
    cards: [
      {
        id: "prefs",
        title: tr("润色偏好", "Polishing Preferences"),
        items: [
          {
            kind: "segmented",
            id: "tone",
            label: tr("默认语气", "Default Tone"),
            value: cfg.tone,
            options: [
              { value: "concise", label: tr("简洁自然", "Concise") },
              { value: "formal", label: tr("书面专业", "Formal") },
            ],
          },
          {
            kind: "switch",
            id: "auto_log_save",
            label: tr("保存笔记时记录字数统计", "Log word count when a note is saved"),
            value: Boolean(cfg.auto_log_save),
          },
          {
            kind: "actions",
            buttons: [
              { id: "save_prefs", label: tr("保存设置", "Save"), variant: "primary" },
            ],
          },
        ],
      },
      {
        id: "saves",
        title: tr("最近保存记录", "Recent Saved Notes"),
        items: [
          {
            kind: "log_list",
            empty_text: tr("保存任意笔记后自动记录", "Save any note to record stats"),
            entries: (cfg.recent_saves || []).slice(0, 10),
          },
        ],
      },
    ],
  };
}

serve(async (method, params) => {
  switch (method) {
    case "plugin.initialize":
      locale = String(params?.locale || "zh");
      notebookRoot = String(params?.notebook_root || "");
      return { ready: true };

    case "plugin.render": {
      const cfg = { ...loadConfig(), ...(params?.values || {}) };
      return {
        page: buildPage(cfg),
        values: { tone: cfg.tone, auto_log_save: cfg.auto_log_save },
      };
    }

    case "plugin.action": {
      if (params?.action_id === "save_prefs") {
        const cfg = { ...loadConfig(), ...(params?.values || {}) };
        saveConfig(cfg);
        return {
          ok: true,
          tone: "success",
          status: tr("偏好已保存", "Preferences saved"),
          page: buildPage(cfg),
        };
      }
      return { ok: false, status: tr("未知操作", "Unknown action") };
    }

    case "plugin.command": {
      const id = String(params?.command_id || "");
      if (id === "polish_selection") return polishSelection(params?.context);
      if (id === "prepend_summary") return prependSummary(params?.context);
      return { ok: false, status: tr("未知命令", "Unknown command") };
    }

    case "plugin.event": {
      if (params?.event === "note.saved" && params?.path) {
        const cfg = loadConfig();
        if (!cfg.auto_log_save) return { handled: false };
        const doc = callHost("host.notes.read", {
          notebook_root: params.notebook_root || notebookRoot,
          path: params.path,
        });
        const chars = String(doc?.content || "").replace(/\s+/g, "").length;
        const ts = String(params.timestamp || "").slice(11, 16) || "--:--";
        cfg.recent_saves = [
          {
            title: params.path,
            time: ts,
            status: tr(`${chars} 字`, `${chars} chars`),
            tone: "success",
          },
          ...(cfg.recent_saves || []),
        ].slice(0, 20);
        saveConfig(cfg);
        return { handled: true };
      }
      if (params?.event === "locale.changed" && params?.locale) {
        locale = String(params.locale);
      }
      return { handled: true };
    }

    case "plugin.shutdown":
      return { ok: true };

    default:
      return {};
  }
});
```

## 2. 关键避坑说明

- **乐观并发与脏保护**：`expected_revision` 是可选字段。更新已读笔记时传入 `host.notes.read` 返回的 `revision`，只允许新建时传空串；若编辑器存在未保存修改或磁盘内容已被改写，宿主返回 `-32006`，提醒用户保存后重试，绝不默默覆盖用户稿件。
- **连续写入须重新读取**：`host.notes.write` 返回 `{"ok": true, "changed": true|false}`，不返回新 `revision`；连续二次写盘前务必重新 `host.notes.read`。
- AI 返回后用 `expected_selection` 校验原选区。发生 `-32006` 时停止替换，保留用户修改，重新选取后再生成。
- **AI 接口行为提示**：`host.ai.complete` 的 `max_tokens` 已废弃、宿主会忽略，新代码不要传；调用 `host.ai.open_with_prompt` 会在空输入框预填草稿，由用户确认发送。

## 使用示例

1. 按[安装指南](../reference/install-debug-and-store.md)安装上方一组完整代码。
2. **确认已配置 AI**：前往「设置 → AI」确保已填写可用的模型 Key 或本地模型。
3. **触发使用**：
   - 在编辑器里选中任意段落，**右键 →「AI 润色选区」**（或按快捷键 `Cmd/Ctrl + Alt + R`）原地润色替换；
   - 点击笔记右上角 **「…」→「在顶部生成 AI 摘要」**；
   - 平时保存笔记后，可在「设置 → 已安装 → AI 选区润色与摘要」看到自动统计的字数流水。
