<!-- ai-guide:skip-start -->
# Template 02 · Note CRUD, Selection Edit, AI Completion & Save Hook

> [← Template 01: Single-File Tool](01-single-file-tool.md) · [Template 03: File Tree & Open →](03-file-tree-and-open.md) · [Full Host API Reference](../reference/host-api-reference.md)

---
<!-- ai-guide:skip-end -->

This template covers the core "note + AI assistant" workflow:
- **Safe note read/write**: Read a note with `host.notes.read` to obtain its SHA-256 `revision`, pass `expected_revision` to `host.notes.write`, and handle `-32006` (unsaved editor changes or concurrent modification) cleanly;
- **Editor selection editing**: Read selection with `host.editor.selection` and replace/insert native Markdown blocks with `host.editor.insert`;
- **Host AI integration**: Check `host.ai.status`, generate with `host.ai.complete`, and guide users clearly if no model is configured;
- **Save event hook**: Subscribe to `events:note_saved` for `note.saved` / `note.deleted` (Block excludes a plugin's own writes to prevent feedback loops).

## 1. Complete Runnable Code (Multi-File Paste-to-Install)

> Copy the entire block below (including `=== FILE: ... ===` markers) into Block's **Paste AI Code to Install…** dialog.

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
let locale = "en";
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
    // -32006 indicates unsaved editor changes, virtual preview, or revision mismatch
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
      locale = String(params?.locale || "en");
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

## 2. Important Safeguards

- **Optimistic concurrency & dirty protection**: `expected_revision` is optional. Pass the last read revision for updates or an empty string for create-only writes. When the editor has unsaved edits or the file changed on disk, Block returns `-32006` so you never clobber user work.
- **Re-read before chained writes**: `host.notes.write` returns `{"ok": true, "changed": true|false}` without a new `revision`—re-read with `host.notes.read` before a second write.
- After AI generation pass `expected_selection` to guard the original range. On `-32006` stop, preserve edits and reselect before regenerating.
- **AI API notes**: `host.ai.complete`'s `max_tokens` is deprecated and ignored by the host, so omit it; `host.ai.open_with_prompt` fills an empty draft for the user to review and send.

## Using the example

1. Follow the [install guide](../reference/install-debug-and-store.md) with one complete example above.
2. **Verify AI configuration**: Make sure an AI model is configured under **Settings → AI**.
3. **Use it**:
   - Highlight text in any note and right-click **AI Polish Selection** (or press `Cmd/Ctrl + Alt + R`);
   - Click the page `…` menu → **Prepend AI Summary**;
   - Save any note and open **Settings → Installed → AI Selection Polisher & Summary** to inspect the word-count log.
