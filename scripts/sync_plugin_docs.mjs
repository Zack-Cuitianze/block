#!/usr/bin/env node
/**
 * Single-source synchronization and anti-drift verification for Block's plugin
 * documentation, embedded MCP offline guides, and AI developer prompts:
 *   1. Extracts live source-of-truth facts from Go AST (`scripts/extract_plugin_facts`):
 *      - host_methods (all dispatched `host.*` methods)
 *      - permissions (all valid permissions split by sensitive / events / exempt)
 *      - ui_item_kinds (all `ItemKind` values)
 *      - contributes_keys (all `Contributes` JSON fields)
 *      - block_view_methods (`window.blockView` methods for file_viewers & stages)
 *   2. Auto-generates and verifies:
 *      - via `scripts/gen_api_reference` (spec data in internal/plugins/apiref*.go):
 *        host-api-reference.md §1 index table + per-method dictionary,
 *        manifest-and-ui-schema.md UI field dictionary, reference/block-plugin.d.ts
 *      - docs/plugin-dev-for-ai.md (+ zh) L0 router + 1+6+3 direct links
 *      - docs/llms.txt (+ zh) modular LLM discovery index
 *      - internal/plugins/docs_embed.json.br Brotli-compressed mirror of docs/{,zh/}plugins/**
 *      - internal/plugins/ai_prompt_gen.go (App in-product AI prompt SSOT)
 *      - docs/.vitepress/theme/aiPrompt.ts (Docs site AI prompt SSOT, 100% same source)
 *   3. Enforces anti-drift gates (in both sync and `--check` mode):
 *      - L0 `00-architecture-and-router.md` <= 6 KiB
 *      - Every dispatched `host.*` method, UIPage struct and UIItem kind has a spec
 *        whose fields match the Go types / decode structs (CheckAPIRef)
 *      - Every `contributes` key has a glossary entry and a valid EN/ZH recipe in
 *        `templates/06-contributes-recipes.md` (byte-for-byte code parity, real Go
 *        manifest/resource validator, JS syntax parse, and `host.*` allowlist)
 *      - Zero drift across all generated artifacts & embedded docs mirror
 *      - Zero occurrences of falsified identifiers (`fs:read`, `fs:write`,
 *        `host.storage.delete`, `blockView.writeText`) anywhere in `docs/`
 *
 * Usage:
 *   bun scripts/sync_plugin_docs.mjs          # regenerate all derived outputs
 *   bun scripts/sync_plugin_docs.mjs --check  # exit 1 if any output or gate fails
 */
import { mkdir, mkdtemp, readdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import { execFile, spawn } from "node:child_process";
import { tmpdir } from "node:os";
import { promisify } from "node:util";
import { dirname, posix, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { brotliCompressSync, brotliDecompressSync, constants as zlibConstants } from "node:zlib";

const execFileAsync = promisify(execFile);
const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const TABLE_START = "<!-- host-methods-table:start -->";
const TABLE_END = "<!-- host-methods-table:end -->";
const SKIP_BLOCK_RE = /<!--\s*ai-guide:skip-start\s*-->[\s\S]*?<!--\s*ai-guide:skip-end\s*-->/g;
const L0_MAX_BYTES = 6144;
const RECIPES_REL_PATH = "templates/06-contributes-recipes.md";

const MODULE_FILES = [
  "README.md",
  "catalog.md",
  "00-architecture-and-router.md",
  "templates/01-single-file-tool.md",
  "templates/02-note-editor-ai.md",
  "templates/03-file-tree-and-open.md",
  "templates/04-large-file-viewer.md",
  "templates/05-language-and-theme.md",
  RECIPES_REL_PATH,
  "reference/host-api-reference.md",
  "reference/manifest-and-ui-schema.md",
  "reference/install-debug-and-store.md",
];

// Plain-language glosses for every contributes key (validated against Go AST facts.contributes_keys).
const CONTRIBUTES_GLOSSARY = {
  commands: { zh: "命令/快捷键", en: "commands/shortcuts" },
  titlebar_buttons: { zh: "顶栏按钮", en: "titlebar button" },
  page_menu: { zh: "页面⋯菜单", en: "page ... menu" },
  editor_menu: { zh: "编辑器右键", en: "editor context menu" },
  sidebar_menu: { zh: "文件树右键", en: "file tree context menu" },
  tab_menu: { zh: "标签页右键", en: "tab context menu" },
  menubar_items: { zh: "系统菜单栏图标", en: "OS menubar icon" },
  panels: { zh: "右侧面板", en: "right side panel" },
  sidebar_sections: { zh: "左栏卡片", en: "left sidebar card" },
  dialogs: { zh: "弹窗", en: "modal dialog" },
  settings_sections: { zh: "设置页区块", en: "settings section" },
  status_items: { zh: "底部状态栏", en: "status bar" },
  file_badges: { zh: "文件树角标", en: "file tree badge" },
  file_icons: { zh: "文件图标包", en: "file icon pack" },
  ignored_dirs: { zh: "隐藏目录", en: "hidden dirs" },
  file_viewers: { zh: "打开某种格式", en: "open a file format in a tab" },
  stages: { zh: "全屏网页舞台", en: "full-screen web stage" },
  languages: { zh: "语法高亮", en: "syntax highlighting" },
  themes: { zh: "主题皮肤", en: "theme skin" },
  backdrops: { zh: "编辑区背景", en: "editor background" },
  block_decorators: { zh: "特殊块装饰与跨端渲染", en: "block decorators and cross-platform rendering" },
};

const LOCALES = [
  {
    lang: "en",
    dir: "docs/plugins",
    embedDir: "internal/plugins/docs_embed/en",
    siteBase: "https://docs.block.cooool.top/plugins",
    aiGuideOutput: "docs/plugin-dev-for-ai.md",
    llmsOutput: "docs/llms.txt",
  },
  {
    lang: "zh",
    dir: "docs/zh/plugins",
    embedDir: "internal/plugins/docs_embed/zh",
    siteBase: "https://docs.block.cooool.top/zh/plugins",
    aiGuideOutput: "docs/zh/plugin-dev-for-ai.md",
    llmsOutput: "docs/zh/llms.txt",
  },
];

const FORBIDDEN_DOC_IDENTIFIERS = [
  { label: "fs:read", re: /(?<![a-z0-9_:-])fs:read(?![a-z0-9_:-])/i },
  { label: "fs:write", re: /(?<![a-z0-9_:-])fs:write(?![a-z0-9_:-])/i },
  { label: "host.storage.delete", re: /(?<![a-z0-9_.])host\.storage\.delete(?![a-z0-9_])/i },
  { label: "blockView.writeText", re: /(?<![a-z0-9_.])blockView\.writeText(?![a-z0-9_])/i },
];

async function extractPluginFacts() {
  const { stdout } = await execFileAsync(
    "go",
    ["run", "./scripts/extract_plugin_facts"],
    {
      cwd: ROOT,
      env: { ...process.env, CGO_ENABLED: "0" },
    },
  );
  const facts = JSON.parse(stdout);
  if (!Array.isArray(facts.host_methods) || facts.host_methods.length === 0) {
    throw new Error("extract_plugin_facts returned 0 host_methods");
  }
  if (!facts.permissions || !Array.isArray(facts.permissions.all) || facts.permissions.all.length === 0) {
    throw new Error("extract_plugin_facts returned empty permissions");
  }
  if (!Array.isArray(facts.ui_item_kinds) || facts.ui_item_kinds.length === 0) {
    throw new Error("extract_plugin_facts returned empty ui_item_kinds");
  }
  if (!Array.isArray(facts.contributes_keys) || facts.contributes_keys.length === 0) {
    throw new Error("extract_plugin_facts returned empty contributes_keys");
  }
  if (
    !facts.block_view_methods ||
    !Array.isArray(facts.block_view_methods.file_viewers) ||
    !Array.isArray(facts.block_view_methods.stages)
  ) {
    throw new Error("extract_plugin_facts returned invalid block_view_methods");
  }
  return facts;
}

function rewriteRelativeMdLinks(md, siteBase) {
  return md.replace(/\]\(((?:templates|reference)\/[^)\s]+\.md)(#[^)\s]*)?\)/g, (_, rel, hash = "") => {
    return `](${siteBase}/${rel}${hash})`;
  });
}

function composeAiGuide(locale, l0Raw, facts) {
  const l0Body = rewriteRelativeMdLinks(l0Raw.replace(SKIP_BLOCK_RE, "").trim(), locale.siteBase);
  const base = locale.siteBase;
  const methodCount = facts.host_methods.length;
  const uiCount = facts.ui_item_kinds.length;
  const contribCount = facts.contributes_keys.length;
  const permCount = facts.permissions.all.length;

  if (locale.lang === "zh") {
    return `# Block 插件开发 AI 路由规范（1 + 6 + 3 模块化体系 · \`blockmd\`）

> 本文由 \`bun run docs:sync\` 自动生成，与 [\`docs/zh/plugins/\`](https://github.com/eachann1024/block/tree/main/docs/zh/plugins) 及 [docs.block.cooool.top/zh/plugins/](https://docs.block.cooool.top/zh/plugins/) 保持同源同步（当前 Go AST 校验共 **${methodCount}** 个 \`host.*\` 方法、**${permCount}** 项权限、**${uiCount}** 种 \`UIItem\`、**${contribCount}** 类 \`contributes\`）。英文版见 [plugin-dev-for-ai.md](https://docs.block.cooool.top/plugin-dev-for-ai.md)。

为兼顾轻量模型上下文预算与超详尽权威细节，Block 文档采用 **L0 总控地图 + 6 份 L1 零删节场景模板与菜谱 + 3 份 L2 权威参考**。先读下方 L0 地图定挂载点、选唯一目标模块，再按需单跳拉取对应的原始 Markdown 链接即可，无需一次性灌入整套参考文档。

---

${l0Body}

---

## 6. 快速交付格式与最小起步骨架

- **单文件工具**：输出 1 个 \`main.js\`，顶部写 \`/* @block-plugin {"id":"my-tool","name":{"zh":"工具","en":"Tool"},"summary":{"zh":"简介","en":"Summary"},"permissions":[]} */\`。
- **多文件或带 \`web/\` 资源**：使用严格分隔行 \`=== FILE: manifest.json ===\`、\`=== FILE: main.js ===\`、\`=== FILE: web/viewer.html ===\`（纯声明式 \`file_viewers\`、\`languages\` 与独立代码块渲染器可省略 \`main.js\`）。

\`\`\`javascript
import { serve, callHost } from "/runtime/block-sdk.js";
let loc = "zh";
const tr = (z, e) => (String(loc).startsWith("en") ? e : z);

serve(async (method, params) => {
  if (method === "plugin.initialize") {
    loc = params?.locale || "zh";
    return { ready: true };
  }
  if (method === "plugin.render") {
    const v = params?.values?.k ?? callHost("host.storage.get", { key: "k" })?.value ?? "";
    return {
      page: {
        title: tr("示例", "Demo"),
        cards: [{
          id: "c",
          title: tr("设置", "Settings"),
          items: [
            { kind: "input", id: "k", label: tr("配置", "Config"), value: v },
            { kind: "actions", buttons: [{ id: "run", label: tr("保存并运行", "Save & Run"), variant: "primary" }] },
          ],
        }],
      },
      values: { k: v },
    };
  }
  if (method === "plugin.action" && params?.action_id === "run") {
    callHost("host.storage.set", { key: "k", value: params?.values?.k ?? "" });
    callHost("host.ui.toast", { message: tr("完成", "Done"), tone: "success" });
    return { ok: true, status: tr("完成", "Done") };
  }
  return method === "plugin.shutdown" ? { ok: true } : { handled: false };
});
\`\`\`

## 7. 全部模块化原始 Markdown 直链（1 + 6 + 3）

- 总览目录（README）：${base}/README.md
- 已有插件、调用入口与源码边界（MCP 主题 \`catalog\`）：${base}/catalog.md
- L0 总控地图：${base}/00-architecture-and-router.md
- L1 模板 01（单文件工具）：${base}/templates/01-single-file-tool.md
- L1 模板 02（笔记、选区与 AI）：${base}/templates/02-note-editor-ai.md
- L1 模板 03（文件树与原生/外部打开）：${base}/templates/03-file-tree-and-open.md
- L1 模板 04（自定义文件查看器（任意格式））：${base}/templates/04-large-file-viewer.md
- L1 模板 05（零 JS 语言高亮与主题皮肤）：${base}/templates/05-language-and-theme.md
- L1 模板 06（全部 ${contribCount} 类挂载点最小可跑菜谱）：${base}/templates/06-contributes-recipes.md
- L2 参考 01（全量 \`host.*\` API 字典，${methodCount} 方法）：${base}/reference/host-api-reference.md
- L2 参考 02（清单、宽松/严格对照、${uiCount} 控件、${contribCount} 类 \`contributes\` 与 \`window.blockView\`）：${base}/reference/manifest-and-ui-schema.md
- L2 参考 03（本机 MCP 零手动直连、粘贴安装、调试与公开商店）：${base}/reference/install-debug-and-store.md
`;
  }

  return `# Block Plugin Developer AI Router Spec (1 + 6 + 3 Modular System · \`blockmd\`)

> Generated automatically by \`bun run docs:sync\` from [\`docs/plugins/\`](https://github.com/eachann1024/block/tree/main/docs/plugins) and kept in sync with [docs.block.cooool.top/plugins/](https://docs.block.cooool.top/plugins/) (**${methodCount}** AST-verified \`host.*\` methods, **${permCount}** permissions, **${uiCount}** \`UIItem\` kinds, **${contribCount}** \`contributes\` keys). Chinese version: [zh/plugin-dev-for-ai.md](https://docs.block.cooool.top/zh/plugin-dev-for-ai.md).

To stay lightweight-model friendly while preserving exhaustive technical specs, Block organizes plugin docs into **1 L0 Master Map + 6 Complete L1 Templates & Recipes + 3 Exhaustive L2 References**. Use the L0 map below to pick your mount point and module, then fetch its raw Markdown URL directly.

---

${l0Body}

---

## 6. Delivery Protocol & Minimal Starter Skeleton

- **Single-file tool**: Output one \`main.js\` starting with \`/* @block-plugin {"id":"my-tool","name":{"zh":"工具","en":"Tool"},"summary":{"zh":"简介","en":"Summary"},"permissions":[]} */\`.
- **Multi-file or \`web/\` assets**: Use strict delimiter lines \`=== FILE: manifest.json ===\`, \`=== FILE: main.js ===\`, \`=== FILE: web/viewer.html ===\` (pure \`file_viewers\`, \`languages\` and standalone code renderers may omit \`main.js\`).

\`\`\`javascript
import { serve, callHost } from "/runtime/block-sdk.js";
let loc = "en";
const tr = (z, e) => (String(loc).startsWith("en") ? e : z);

serve(async (method, params) => {
  if (method === "plugin.initialize") {
    loc = params?.locale || "en";
    return { ready: true };
  }
  if (method === "plugin.render") {
    const v = params?.values?.k ?? callHost("host.storage.get", { key: "k" })?.value ?? "";
    return {
      page: {
        title: tr("示例", "Demo"),
        cards: [{
          id: "c",
          title: tr("设置", "Settings"),
          items: [
            { kind: "input", id: "k", label: tr("配置", "Config"), value: v },
            { kind: "actions", buttons: [{ id: "run", label: tr("保存并运行", "Save & Run"), variant: "primary" }] },
          ],
        }],
      },
      values: { k: v },
    };
  }
  if (method === "plugin.action" && params?.action_id === "run") {
    callHost("host.storage.set", { key: "k", value: params?.values?.k ?? "" });
    callHost("host.ui.toast", { message: tr("完成", "Done"), tone: "success" });
    return { ok: true, status: tr("完成", "Done") };
  }
  return method === "plugin.shutdown" ? { ok: true } : { handled: false };
});
\`\`\`

## 7. Direct Raw Markdown URLs (All 1 + 6 + 3 Modules)

- Overview Index (README): ${base}/README.md
- Existing plugins, entry points and host dependencies (MCP topic \`catalog\`): ${base}/catalog.md
- L0 Master Architecture & Router: ${base}/00-architecture-and-router.md
- L1 Template 01 (Single-File Tool): ${base}/templates/01-single-file-tool.md
- L1 Template 02 (Note, Editor & AI): ${base}/templates/02-note-editor-ai.md
- L1 Template 03 (File Tree & Native/External Open): ${base}/templates/03-file-tree-and-open.md
- L1 Template 04 (Custom File Viewer (Any Format)): ${base}/templates/04-large-file-viewer.md
- L1 Template 05 (Zero-JS Language & Theme Skin): ${base}/templates/05-language-and-theme.md
- L1 Template 06 (All ${contribCount} Contributes Mount-Point Recipes): ${base}/templates/06-contributes-recipes.md
- L2 Reference 01 (Full \`host.*\` API Dictionary, ${methodCount} methods): ${base}/reference/host-api-reference.md
- L2 Reference 02 (Manifest, Lenient vs Strict, ${uiCount} \`UIItem\`s, ${contribCount} \`contributes\` & \`window.blockView\`): ${base}/reference/manifest-and-ui-schema.md
- L2 Reference 03 (Local MCP Zero-Manual Flow, Paste Install, Debugging & Public Store): ${base}/reference/install-debug-and-store.md
`;
}

function composeLlmsTxt(locale, facts) {
  const base = locale.siteBase;
  const methodCount = facts.host_methods.length;
  const uiCount = facts.ui_item_kinds.length;
  const contribCount = facts.contributes_keys.length;

  if (locale.lang === "zh") {
    return `# Block 文档中心

> Block（https://block.cooool.top）是一款面向 macOS、Windows 与 Linux 的免费开源（Apache 2.0）本地优先 Markdown 块笔记软件。插件运行在内置 \`wazero\` + \`quickjs-ng\` 堆外沙盒（按需增至 3 GiB，支持同步与 \`async\`）或离线同源 WebView（\`file_viewers\` / \`stages\`，Range 零拷贝流）中；首次安装默认启用，支持本机 MCP 零手动直连安装、无 Git 粘贴 AI 代码一键安装，也可通过 \`blockmd-plugin\` Topic 独立建仓免 PR 上架商店。本文件由 \`bun run docs:sync\` 自动生成（当前 AST 校验 **${methodCount}** 个 \`host.*\` 方法、**${contribCount}** 类 \`contributes\`）。

## 文档中心与总入口

- [文档中心首页（中文）](https://docs.block.cooool.top/zh/): Block 中文文档入口与 1+6+3 插件模块化体系
- [Documentation Center (English)](https://docs.block.cooool.top/): English documentation home
- [English llms.txt](https://docs.block.cooool.top/llms.txt): English index for LLMs and coding agents
- [AI 精简路由规范（zh/plugin-dev-for-ai.md）](https://docs.block.cooool.top/zh/plugin-dev-for-ai.md): L0 架构地图、最小起步骨架与全部模块原始 Markdown 直链

## L0 · 总控地图（≤ 6 KB，AI 首读入口）

- [已有插件、调用入口与源码边界](${base}/catalog.md) 按需求查插件 ID、命令、动作和内置能力
- [00 · 架构总览与按需路由（网页）](${base}/00-architecture-and-router) · [原始 Markdown](${base}/00-architecture-and-router.md): 全景 ASCII 架构图、堆外 3 GiB 与零拷贝流设计、红绿灯能力表、用户意图路由表与 5 条避免安装报错的规则

## L1 · 完整可运行场景模板与菜谱（零删节，直接抄用）

- [模板 01 · 零依赖单文件工具](${base}/templates/01-single-file-tool.md): \`/* @block-plugin {...} */\` 粘贴即装、同步/\`async\`、表单、存储、Toast
- [模板 02 · 笔记、选区与 AI 助手](${base}/templates/02-note-editor-ai.md): 笔记读写（\`expected_revision\` 与脏保护）、选区替换、\`host.ai.complete\`、保存钩子
- [模板 03 · 文件树识别与原生/外部打开](${base}/templates/03-file-tree-and-open.md): 非 Markdown 文件识别、右键菜单、\`host.workspace.open_file\`、\`host.system.open_file\` 与目录分页
- [模板 04 · 自定义文件查看器（任意格式）](${base}/templates/04-large-file-viewer.md): 让 Block 打开任意格式（docx/xlsx/epub/PDF/媒体），零 \`main.js\` 纯声明式 \`contributes.file_viewers\` + \`getFileUrl()\` Range 流 + \`stages\` + \`host.fs.create_asset_url()\`
- [模板 05 · 零 JS 语言高亮与主题皮肤](${base}/templates/05-language-and-theme.md): 声明式 \`contributes.languages\` + \`grammars/*.json\` 与 Ocean Paper \`contributes.themes\`
- [模板 06 · 挂载点菜谱（全 ${contribCount} 类 contributes）](${base}/templates/06-contributes-recipes.md): 全部 ${contribCount} 类挂载点逐一给出最小完整可运行插件（\`manifest.json\` + \`main.js\` + 资源），支持 MCP 按键名切片读取

## L2 · 超详尽权威参考（逐字段写透）

- [参考 01 · 全量 \`host.*\` API 字典（${methodCount} 方法）](${base}/reference/host-api-reference.md): Go AST 自动提取总表、请求/响应 JSON、相对 vs 绝对路径、错误码与最小调用示例
- [参考 02 · 清单、UI 与扩展点 Schema](${base}/reference/manifest-and-ui-schema.md): 完整 \`manifest.json\`、本地宽松 vs 商店严格对照、${uiCount} 种 \`UIItem\` 卡片、全部 ${contribCount} 类 \`contributes\` 与 \`window.blockView\`
- [参考 03 · 安装、调试与公开商店](${base}/reference/install-debug-and-store.md): 本机 MCP 零手动直连、无 Git 粘贴安装、\`.zip\`/目录导入、复制报错给 AI、公开商店 \`blockmd-plugin\` 采集与 \`block-plugin-check\`

## 官网与仓库资源

- [Block 官网](https://block.cooool.top/): 产品概览与下载入口
- [官网 llms.txt](https://block.cooool.top/llms.txt): 官网产品摘要
- [最新版本接口 (latest.json)](https://block.cooool.top/api/latest.json): 各平台最新版本号与下载元数据
- [GitHub 仓库](https://github.com/eachann1024/block): Block 桌面端源码与文档源
`;
  }

  return `# Block Documentation

> Block (https://block.cooool.top) is a free, open-source (Apache 2.0), local-first Markdown block note-taking desktop app for macOS, Windows, and Linux. Plugins run inside an off-heap \`wazero\` + \`quickjs-ng\` sandbox (growing on demand up to 3 GiB; supports sync & \`async\`) or offline same-origin WebViews (\`file_viewers\` / \`stages\` with zero-copy HTTP Range streaming). Newly installed plugins enable automatically, support local MCP zero-manual development and zero-Git paste-to-install directly from AI replies, and publish to the public App Store via independent GitHub repos with the \`blockmd-plugin\` topic (no PR required). Generated automatically by \`bun run docs:sync\` (**${methodCount}** AST-verified \`host.*\` methods, **${contribCount}** \`contributes\` keys).

## Documentation Home & Entry Points

- [Documentation Center (English)](https://docs.block.cooool.top/): Main English entry point and 1+6+3 modular plugin docs
- [文档中心首页（中文）](https://docs.block.cooool.top/zh/): Chinese documentation home
- [Chinese llms.txt](https://docs.block.cooool.top/zh/llms.txt): Chinese index for LLMs and coding agents
- [AI Router Spec (plugin-dev-for-ai.md)](https://docs.block.cooool.top/plugin-dev-for-ai.md): L0 master architecture map, starter skeleton, and direct raw Markdown links to all modules

## L0 · Master Map (<= 6 KB, Read First)

- [Existing plugins and host dependencies](${base}/catalog.md) Find plugin IDs, commands, actions and native features by task
- [00 · Architecture & Router (Web)](${base}/00-architecture-and-router) · [Raw Markdown](${base}/00-architecture-and-router.md): End-to-end ASCII diagram, off-heap 3 GiB & zero-copy streaming model, traffic-light capability matrix, user-intent router, and 5 zero-error rules

## L1 · Complete Runnable Scenario Templates & Recipes (Zero Truncation)

- [Template 01 · Zero-Dependency Single-File Tool](${base}/templates/01-single-file-tool.md): \`/* @block-plugin {...} */\` paste-to-install, sync/\`async\`, forms, storage, toast
- [Template 02 · Note Editor & AI Assistant](${base}/templates/02-note-editor-ai.md): Note CRUD (\`expected_revision\` & dirty guard), selection edit, \`host.ai.complete\`, save hook
- [Template 03 · File Tree & Native/External Open](${base}/templates/03-file-tree-and-open.md): Non-Markdown files in tree, context menus, \`host.workspace.open_file\`, \`host.system.open_file\`, paginated \`host.fs.list\`
- [Template 04 · Custom File Viewer (Any Format)](${base}/templates/04-large-file-viewer.md): Open any custom format (docx/xlsx/epub/PDF/media) in Block tabs; zero-\`main.js\` declarative \`contributes.file_viewers\` + \`getFileUrl()\` Range stream + \`stages\` + \`host.fs.create_asset_url()\`
- [Template 05 · Zero-JS Language & Theme Skin](${base}/templates/05-language-and-theme.md): Declarative \`contributes.languages\` + \`grammars/*.json\` and Ocean Paper \`contributes.themes\`
- [Template 06 · Contributes Recipes (All ${contribCount} Mount Points)](${base}/templates/06-contributes-recipes.md): Minimal complete runnable plugin per \`contributes\` key (\`manifest.json\` + \`main.js\` + assets), sliceable by key via MCP

## L2 · Exhaustive Authoritative References

- [Reference 01 · Full \`host.*\` API Dictionary (${methodCount} methods)](${base}/reference/host-api-reference.md): Go AST auto-synced index table, request/response JSON, relative vs absolute path rules, error codes, and minimal call snippets
- [Reference 02 · Manifest, UI & Contributions Schema](${base}/reference/manifest-and-ui-schema.md): Full \`manifest.json\`, Local Dev Lenient vs Public Store Strict table, ${uiCount} standalone \`UIItem\` cards, all ${contribCount} \`contributes\`, and complete \`window.blockView\` API
- [Reference 03 · Install, Debugging & Public Store](${base}/reference/install-debug-and-store.md): Local MCP zero-manual flow, zero-Git paste install, \`.zip\`/folder import, Copy Error for AI, public Store \`blockmd-plugin\` crawling, and \`block-plugin-check\`

## Website & Repository Resources

- [Block Website](https://block.cooool.top/en/): Product overview and downloads
- [Website llms.txt](https://block.cooool.top/llms.txt): Product overview summary
- [Latest Release Metadata (latest.json)](https://block.cooool.top/api/latest.json): Latest version and download metadata per platform
- [GitHub Repository](https://github.com/eachann1024/block): Desktop source code and documentation source
`;
}

function formatBlockViewList(methods) {
  const syncEvents = new Set(["onThemeChange", "onEvent"]);
  const asyncList = methods.filter((m) => !syncEvents.has(m)).map((m) => `${m}()`);
  const eventList = methods.filter((m) => syncEvents.has(m)).map((m) => `${m}(fn)`);
  const parts = [];
  if (asyncList.length > 0) parts.push(`await ${asyncList.join("|")}`);
  if (eventList.length > 0) parts.push(eventList.join("|"));
  return parts.join(" · ");
}

function formatContributesWithGlossary(keys, lang) {
  const missing = keys.filter((k) => {
    const entry = CONTRIBUTES_GLOSSARY[k];
    return !entry || !entry.zh || !entry.en;
  });
  if (missing.length > 0) {
    throw new Error(
      `contributes-glossary: scripts/sync_plugin_docs.mjs CONTRIBUTES_GLOSSARY is missing gloss(es) for: ${missing.join(", ")}`,
    );
  }
  return keys.map((k) => `${k}(${CONTRIBUTES_GLOSSARY[k][lang]})`).join("|");
}

function buildUnifiedPromptTemplates(facts) {
  const sensitivePerms = facts.permissions.sensitive.join("|");
  const eventPerms = facts.permissions.events.join("|");
  const uiKinds = facts.ui_item_kinds.join("|");
  const contribKeysZh = formatContributesWithGlossary(facts.contributes_keys, "zh");
  const contribKeysEn = formatContributesWithGlossary(facts.contributes_keys, "en");
  const fvMethods = formatBlockViewList(facts.block_view_methods.file_viewers);
  const stageMethods = formatBlockViewList(facts.block_view_methods.stages);
  const methodCount = facts.host_methods.length;

  const mcpHeaderZh = `[本机 Block MCP 运行中] 走通道 ① 或 ②（读 {{MCP_INFO_PATH}}）自动安装并开设置，用户零手动。\n\n`;
  const mcpHeaderEn = `[Local Block MCP Running] Use Channel 1 or 2 (read {{MCP_INFO_PATH}}) to auto-install and open Settings.\n\n`;

  const promptTemplateZh = `你是 Block 插件助手。Block 打开时优先走自动通道，尽量零手动。

## 1. 执行通道（按序选用）
① 已连 block MCP：按需调 get_plugin_guide(topic) -> 写完调 install_dev_plugin(id,files) 直装并自动开设置 -> 调 get_plugin_status(id) 查错修复并 reload_plugin(id)；定位设置调 open_plugin_settings(id)。
② 未连 MCP 但能读本机文件+发 HTTP/跑命令：读 {{MCP_INFO_PATH}}（不要在回复中输出 token：它能直接操控本机插件），running=true 时带 Authorization: Bearer <token> 向 url 发 JSON-RPC tools/call 执行 ① 工具；无法发 HTTP 则直接写入 {{DEV_ROOT}}/<id>/ 由 Block 自动接管。
③ 仅纯网页对话 AI：用户多半没有开发工具，不要求装工具/跑命令，按下方协议输出完整代码，文末仅附 3 步：① 复制回复 ② 应用商店「粘贴代码安装」③ 使用方式。

## 2. 协议与骨架（serve 同步/async 通吃）
单文件：main.js 顶注 /* @block-plugin {"id":"my-tool","name":{"zh":"工具","en":"Tool"},"summary":{"zh":"简介","en":"Summary"},"permissions":[]} */
多文件/web/：=== FILE: manifest.json === / === FILE: main.js === / === FILE: web/viewer.html ===（纯声明式 file_viewers/languages 和独立代码块渲染器可省 main.js）。
import { serve, callHost } from '/runtime/block-sdk.js';
let loc='zh'; const tr=(z,e)=>String(loc).startsWith('en')?e:z;
serve(async(m,p)=>{
  if(m==='plugin.initialize'){loc=p?.locale||'zh';return{ready:true};}
  if(m==='plugin.render'){const v=p?.values?.k??callHost('host.storage.get',{key:'k'})?.value??'';return{page:{title:tr('示例','Demo'),cards:[{id:'c',title:tr('设置','Settings'),items:[{kind:'input',id:'k',label:tr('配置','Config'),value:v},{kind:'actions',buttons:[{id:'run',label:tr('保存','Save'),variant:'primary'}]}]}]},values:{k:v}};}
  if(m==='plugin.action'&&p?.action_id==='run'){callHost('host.storage.set',{key:'k',value:p?.values?.k??''});callHost('host.ui.toast',{message:tr('完成','Done'),tone:'success'});return{ok:true};}
  return m==='plugin.shutdown'?{ok:true}:{handled:false};
});

## 3. 精确词表（AST 注入，词表外的名字会被拒绝，共 ${methodCount} 个 host.*）
- 敏权(${facts.permissions.sensitive.length})：${sensitivePerms}
- 事件(${facts.permissions.events.length})：${eventPerms}（storage/ui:*/system:notify/system:badge 免声明）
- UIItem(${facts.ui_item_kinds.length})：${uiKinds}
- contributes(${facts.contributes_keys.length})：${contribKeysZh}
- blockView(file_viewers)：${fvMethods}
- blockView(stages)：${stageMethods}

## 4. 六条宿主约束（不遵守会安装失败或功能失效）
1. 没有 plugin.change 回调：表单改动走 plugin.render，保存走 plugin.action。
2. 交互式系统 API 须在 plugin.action/command/stage_action 中调用（需要用户手势）。
3. menubar_items 图标须含 stroke_paths。
4. themes 须带 entry 且配色键用 PascalCase。
5. 设置页启停开关与卸载由宿主绘制，插件不要再画一份。
6. WebView 离线运行、CSP 拦截外网 CDN（资产放 web/）；大文件/PDF 走 await getFileUrl()/create_asset_url；严格 JSON，id 仅 [a-z0-9-]。

## 5. 先定挂载点，再取文档
- 使用已有插件或判断是否需改宿主时，查 get_plugin_guide("catalog")。先查 list_installed_plugins 与 get_plugin_status。run_plugin_command 只请求可见命令，用户确认后才运行。
- 挂载点菜谱（MCP 首选）：任一 contributes 键名即 topic，如 get_plugin_guide("panels") 返回该挂载点的最小可跑插件（manifest+main.js），照抄再改。
- 完整场景（get_plugin_guide）：设置页/表单/存储→templates/01-single-file-tool；笔记读写/选区/AI→templates/02-note-editor-ai；文件树右键/内外部打开→templates/03-file-tree-and-open；让 Block 打开任意格式(docx/xlsx/epub/PDF/媒体)→templates/04-large-file-viewer；语法高亮/主题→templates/05-language-and-theme；全部挂载点菜谱→templates/06-contributes-recipes。
- 查准字段（写调用/页面前必做）：接口名即 topic，如 get_plugin_guide("host.notes.write") / ("host.fs") / ("UIPage") / ("kv") 只返回那一条（权限、全部字段、返回类型、坑）；用逗号一次查多个，如 get_plugin_guide("host.notes.read, host.ui.toast, kv")；没列出的字段就不存在，会被拒绝；全量 TS 类型→types。
- 整份字典：host.*→reference/host-api-reference；manifest/控件→reference/manifest-and-ui-schema；安装排错→reference/install-debug-and-store；总览→router。
- 无 MCP 直链：基址 https://docs.block.cooool.top/zh/plugins/ + <topic>.md（如 .../templates/04-large-file-viewer.md）；总入口 https://docs.block.cooool.top/zh/plugin-dev-for-ai.md ；全量菜谱 https://docs.block.cooool.top/zh/plugins/templates/06-contributes-recipes.md

## 6. 最终汇报（通道 ①/② 完成后）
按 install_dev_plugin 返回的 reply_instruction 汇报（≤150字、零代码、大白话，写明插件名 display_name 与设置入口）；待敏权确认时请用户在 Block 弹窗点允许。

需求：`;

  const promptTemplateEn = `You are a Block plugin assistant. While Block is open, prefer automated channels for zero manual steps.

## 1. Execution Channels (Priority Order)
1) Local "block" MCP connected: call get_plugin_guide(topic) -> install_dev_plugin(id,files) (hot-installs & opens Settings) -> get_plugin_status(id) to check/fix & reload_plugin(id); open_plugin_settings(id) focuses settings.
2) No MCP, local file-read + HTTP/shell: read {{MCP_INFO_PATH}} (do not print its token: it controls local plugins). If running=true, POST JSON-RPC tools/call to url with Authorization: Bearer <token> using (1) tools. Else write to {{DEV_ROOT}}/<id>/ for auto-install.
3) Pure web AI: users may lack dev tools, so don't require Git/Go/Node/CLI; output complete code via protocol below, ending with 3 brief steps: (1) Copy reply (2) App Store "Paste Code to Install" (3) How to use.

## 2. Protocol & Skeleton (sync/async serve)
Single file: main.js top /* @block-plugin {"id":"my-tool","name":{"zh":"工具","en":"Tool"},"summary":{"zh":"简介","en":"Summary"},"permissions":[]} */
Multi-file/web/: === FILE: manifest.json === / === FILE: main.js === / === FILE: web/viewer.html === (declarative file_viewers/languages and standalone code renderers may omit main.js).
import { serve, callHost } from '/runtime/block-sdk.js';
let loc='en'; const tr=(z,e)=>String(loc).startsWith('en')?e:z;
serve(async(m,p)=>{
  if(m==='plugin.initialize'){loc=p?.locale||'en';return{ready:true};}
  if(m==='plugin.render'){const v=p?.values?.k??callHost('host.storage.get',{key:'k'})?.value??'';return{page:{title:tr('示例','Demo'),cards:[{id:'c',title:tr('设置','Settings'),items:[{kind:'input',id:'k',label:tr('配置','Config'),value:v},{kind:'actions',buttons:[{id:'run',label:tr('保存','Save'),variant:'primary'}]}]}]},values:{k:v}};}
  if(m==='plugin.action'&&p?.action_id==='run'){callHost('host.storage.set',{key:'k',value:p?.values?.k??''});callHost('host.ui.toast',{message:tr('完成','Done'),tone:'success'});return{ok:true};}
  return m==='plugin.shutdown'?{ok:true}:{handled:false};
});

## 3. Exact Vocabularies (AST-Injected; other names are rejected; ${methodCount} host.* methods)
- Sensitive(${facts.permissions.sensitive.length}): ${sensitivePerms}
- Events(${facts.permissions.events.length}): ${eventPerms} (storage/ui:*/system:notify/system:badge auto-granted)
- UIItem(${facts.ui_item_kinds.length}): ${uiKinds}
- contributes(${facts.contributes_keys.length}): ${contribKeysEn}
- blockView(file_viewers): ${fvMethods}
- blockView(stages): ${stageMethods}

## 4. Six Host Constraints (breaking them fails install or the feature)
1. There is no plugin.change callback: form updates use plugin.render; saving uses plugin.action.
2. Interactive OS APIs must run in plugin.action/command/stage_action (they need a user gesture).
3. menubar_items icons require stroke_paths.
4. themes require entry and PascalCase color token keys.
5. Host draws enable/disable & uninstall in Settings; don't draw a second copy.
6. WebViews run offline and CSP blocks CDNs (assets in web/); large files/PDFs via await getFileUrl()/create_asset_url; strict JSON, id [a-z0-9-].

## 5. Pick Mount Point First, Then Fetch Docs
- For existing plugins or host dependencies use get_plugin_guide("catalog"). Check list_installed_plugins and get_plugin_status. run_plugin_command requires a visible command and user approval.
- Mount-point recipe (MCP first): any contributes key is a topic, e.g. get_plugin_guide("panels") returns a minimal runnable plugin (manifest + main.js) to adapt.
- Full scenarios (get_plugin_guide): settings/forms/storage -> templates/01-single-file-tool; note edit/selection/AI -> templates/02-note-editor-ai; file-tree menu/native or OS open -> templates/03-file-tree-and-open; open any file format in Block (docx/xlsx/epub/PDF/media) -> templates/04-large-file-viewer; syntax/themes -> templates/05-language-and-theme; all mount-point recipes -> templates/06-contributes-recipes.
- Exact fields (do this before writing any call or page): any API name is a topic, e.g. get_plugin_guide("host.notes.write") / ("host.fs") / ("UIPage") / ("kv") returns just that entry (permission, every field, return type, caveats); batch with commas, e.g. get_plugin_guide("host.notes.read, host.ui.toast, kv"); fields not listed do not exist and are rejected; full TS types -> types.
- Full references: host.* -> reference/host-api-reference; manifest/UI -> reference/manifest-and-ui-schema; install/debug -> reference/install-debug-and-store; overview -> router.
- No-MCP direct URLs: base https://docs.block.cooool.top/plugins/ + <topic>.md (e.g. .../templates/04-large-file-viewer.md); router spec https://docs.block.cooool.top/plugin-dev-for-ai.md ; full recipes https://docs.block.cooool.top/plugins/templates/06-contributes-recipes.md

## 6. Final Reply (Channels 1 & 2)
Follow reply_instruction from install_dev_plugin (<=150 chars, no code, plain words, plugin display_name + where it is in Settings); when awaiting approval, ask the user to click Allow in Block's popup.

Idea: `;

  return {
    mcpHeaderZh,
    mcpHeaderEn,
    promptTemplateZh,
    promptTemplateEn,
  };
}

function goStringLiteral(str) {
  if (!str.includes("`") && !str.includes("\r")) {
    return "`" + str + "`";
  }
  return JSON.stringify(str);
}

function tsTemplateLiteral(str) {
  const escaped = str
    .replace(/\\/g, "\\\\")
    .replace(/`/g, "\\`")
    .replace(/\$\{/g, "\\${");
  return "`" + escaped + "`";
}

function renderGoPromptFile(prompts) {
  return `// Code generated by scripts/sync_plugin_docs.mjs; DO NOT EDIT.
// Source of truth: Go AST facts (scripts/extract_plugin_facts) + scripts/sync_plugin_docs.mjs.

package plugins

const (
	aiPromptPlaceholderMCPInfoPath = "{{MCP_INFO_PATH}}"
	aiPromptPlaceholderDevRoot     = "{{DEV_ROOT}}"
)

const aiPluginPromptMCPHeaderTemplateZh = ${goStringLiteral(prompts.mcpHeaderZh)}

const aiPluginPromptMCPHeaderTemplateEn = ${goStringLiteral(prompts.mcpHeaderEn)}

const aiPluginPromptTemplateZh = ${goStringLiteral(prompts.promptTemplateZh)}

const aiPluginPromptTemplateEn = ${goStringLiteral(prompts.promptTemplateEn)}
`;
}

function renderDocsPromptTsFile(prompts) {
  const mcpInfoPathZh = "~/Library/Application Support/Block/mcp-server.json 或 Windows %APPDATA%\\Block\\mcp-server.json";
  const devPluginPathZh = "~/Library/Application Support/Block/apps-dev/<id>/ 或 Windows %APPDATA%\\Block\\apps-dev\\<id>\\";
  const mcpInfoPathEn = "~/Library/Application Support/Block/mcp-server.json or Windows %APPDATA%\\Block\\mcp-server.json";
  const devPluginPathEn = "~/Library/Application Support/Block/apps-dev/<id>/ or Windows %APPDATA%\\Block\\apps-dev\\<id>\\";

  const fill = (tpl, mcpPath, devPluginPath) =>
    tpl
      .replaceAll("{{MCP_INFO_PATH}}", mcpPath)
      .replaceAll("{{DEV_ROOT}}/<id>/", devPluginPath)
      .replaceAll("{{DEV_ROOT}}", devPluginPath);

  const headerZh = fill(prompts.mcpHeaderZh, mcpInfoPathZh, devPluginPathZh);
  const headerEn = fill(prompts.mcpHeaderEn, mcpInfoPathEn, devPluginPathEn);
  const promptZh = fill(prompts.promptTemplateZh, mcpInfoPathZh, devPluginPathZh) + "【写下你想做的插件功能】";
  const promptEn = fill(prompts.promptTemplateEn, mcpInfoPathEn, devPluginPathEn) + "[Describe what you want this plugin to do]";

  return `/**
 * Code generated by scripts/sync_plugin_docs.mjs; DO NOT EDIT.
 * 100% single-source aligned with internal/plugins/ai_prompt_gen.go.
 */

export const AI_PLUGIN_PROMPT_MCP_HEADER_ZH = ${tsTemplateLiteral(headerZh)};

export const AI_PLUGIN_PROMPT_MCP_HEADER_EN = ${tsTemplateLiteral(headerEn)};

export const AI_PLUGIN_PROMPT_ZH = ${tsTemplateLiteral(promptZh)};

export const AI_PLUGIN_PROMPT_EN = ${tsTemplateLiteral(promptEn)};
`;
}

async function listFilesRecursive(dirAbs, baseAbs = dirAbs) {
  let entries;
  try {
    entries = await readdir(dirAbs, { withFileTypes: true });
  } catch (err) {
    if (err.code === "ENOENT") return [];
    throw err;
  }
  const out = [];
  for (const ent of entries) {
    if (ent.name === ".DS_Store") continue;
    const full = resolve(dirAbs, ent.name);
    if (ent.isDirectory()) {
      out.push(...(await listFilesRecursive(full, baseAbs)));
    } else if (ent.isFile()) {
      out.push(relative(baseAbs, full).split("\\").join("/"));
    }
  }
  out.sort();
  return out;
}

async function pruneEmptyDirs(dirAbs) {
  let entries;
  try {
    entries = await readdir(dirAbs, { withFileTypes: true });
  } catch (err) {
    if (err.code === "ENOENT") return;
    throw err;
  }
  for (const ent of entries) {
    if (ent.isDirectory()) {
      await pruneEmptyDirs(resolve(dirAbs, ent.name));
    }
  }
  const remaining = await readdir(dirAbs);
  if (remaining.length === 0) {
    await rm(dirAbs, { recursive: true, force: true });
  }
}

const EMBED_BUNDLE_REL = "internal/plugins/docs_embed.json.br";
const LEGACY_EMBED_DIR_REL = "internal/plugins/docs_embed";

async function syncOrCheckEmbedBundle(locales, checkOnly, errors) {
  const entries = [];
  for (const locale of locales) {
    const srcRoot = resolve(ROOT, locale.dir);
    const srcFiles = await listFilesRecursive(srcRoot);
    for (const rel of srcFiles) {
      const text = await readFile(resolve(srcRoot, rel), "utf8");
      entries.push([posix.join(locale.lang, rel), text]);
    }
  }
  entries.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
  const payload = Object.fromEntries(entries);
  const canonicalJSON = JSON.stringify(payload);
  const bundleAbs = resolve(ROOT, EMBED_BUNDLE_REL);
  const legacyDirAbs = resolve(ROOT, LEGACY_EMBED_DIR_REL);

  if (checkOnly) {
    try {
      await stat(legacyDirAbs);
      errors.push(`docs-embed: legacy uncompressed directory ${LEGACY_EMBED_DIR_REL}/ still exists; run \`bun run docs:sync\``);
    } catch (err) {
      if (err.code !== "ENOENT") throw err;
    }
    let existing = null;
    try {
      existing = await readFile(bundleAbs);
    } catch (err) {
      if (err.code !== "ENOENT") throw err;
    }
    if (!existing) {
      errors.push(`docs-embed: missing ${EMBED_BUNDLE_REL}; run \`bun run docs:sync\``);
      return;
    }
    try {
      const decoded = brotliDecompressSync(existing).toString("utf8");
      if (decoded !== canonicalJSON) {
        errors.push(`docs-embed: ${EMBED_BUNDLE_REL} is out of sync with docs/{,zh/}plugins/**; run \`bun run docs:sync\``);
      }
    } catch {
      errors.push(`docs-embed: ${EMBED_BUNDLE_REL} is corrupt; run \`bun run docs:sync\``);
    }
    return;
  }

  const compressed = brotliCompressSync(Buffer.from(canonicalJSON, "utf8"), {
    params: { [zlibConstants.BROTLI_PARAM_QUALITY]: 11 },
  });
  await mkdir(dirname(bundleAbs), { recursive: true });
  await writeFile(bundleAbs, compressed);
  await rm(legacyDirAbs, { recursive: true, force: true });
  console.log(`Synced ${EMBED_BUNDLE_REL} (${entries.length} files, ${(compressed.length / 1024).toFixed(1)} KiB Brotli)`);
}

async function scanDocsForForbiddenIdentifiers(errors) {
  const docsRoot = resolve(ROOT, "docs");
  const skipDirs = new Set(["node_modules", "dist", "cache", ".git"]);

  async function walk(dirAbs) {
    const entries = await readdir(dirAbs, { withFileTypes: true });
    for (const ent of entries) {
      if (skipDirs.has(ent.name)) continue;
      const full = resolve(dirAbs, ent.name);
      if (ent.isDirectory()) {
        await walk(full);
      } else if (ent.isFile() && /\.(md|ts|vue|js|mjs)$/i.test(ent.name)) {
        const text = await readFile(full, "utf8");
        const rel = relative(ROOT, full).split("\\").join("/");
        for (const rule of FORBIDDEN_DOC_IDENTIFIERS) {
          if (rule.re.test(text)) {
            errors.push(`forbidden-identifier-gate: ${rel} contains falsified identifier "${rule.label}"`);
          }
        }
      }
    }
  }

  await walk(docsRoot);
}

const RECIPE_START_RE = /^<!--\s*recipe:start\s+([a-z0-9_]+)\s*-->$/;
const RECIPE_END_RE = /^<!--\s*recipe:end\s+([a-z0-9_]+)\s*-->$/;
const RECIPE_FILE_RE = /^File:\s*`([^`]+)`\s*$/;
const FENCE_OPEN_RE = /^(`{3,}|~{3,})(.*)$/;
const JS_HOST_QUOTED_RE = /['"`](host\.[a-z0-9_]+(?:\.[a-z0-9_]+)?)['"`]/g;
const JS_HOST_THREE_SEG_RE = /(?<![a-z0-9_.])host\.[a-z0-9_]+\.[a-z0-9_]+(?![a-z0-9_])/g;

function isSafeRecipeRelPath(rawPath) {
  if (!rawPath || rawPath !== rawPath.trim()) return false;
  if (rawPath.includes("\\") || rawPath.startsWith("/")) return false;
  const parts = rawPath.split("/");
  return parts.every((seg) => seg !== "" && seg !== "." && seg !== "..");
}

function parseRecipesDoc(markdown, lang, errors) {
  const lines = markdown.split(/\r?\n/);
  const recipes = new Map();

  let current = null;
  let inFence = false;
  let fenceChar = "";
  let fenceLen = 0;
  let fenceLang = "";
  let fenceLines = [];
  let pendingFile = null;

  const isFenceClose = (trimmed) => {
    if (trimmed.length < fenceLen) return false;
    for (let i = 0; i < trimmed.length; i++) {
      if (trimmed[i] !== fenceChar) return false;
    }
    return true;
  };

  for (let i = 0; i < lines.length; i++) {
    const rawLine = lines[i];
    const trimmed = rawLine.trim();

    if (inFence) {
      if (isFenceClose(trimmed)) {
        const content = fenceLines.join("\n");
        if (current) {
          current.codeBlocks.push({ lang: fenceLang, content });
          if (pendingFile !== null) {
            if (!isSafeRecipeRelPath(pendingFile)) {
              errors.push(
                `[recipe-gate][${lang}][${current.key}][file-path] unsafe relative file path "${pendingFile}" (line ${i + 1})`,
              );
            } else if (current.files.has(pendingFile)) {
              errors.push(
                `[recipe-gate][${lang}][${current.key}][file-duplicate] duplicate file block "${pendingFile}" (line ${i + 1})`,
              );
            } else {
              current.files.set(pendingFile, { lang: fenceLang, content });
              current.fileOrder.push(pendingFile);
            }
            pendingFile = null;
          }
        }
        inFence = false;
        fenceChar = "";
        fenceLen = 0;
        fenceLang = "";
        fenceLines = [];
      } else {
        fenceLines.push(rawLine);
      }
      continue;
    }

    const startMatch = trimmed.match(RECIPE_START_RE);
    if (startMatch) {
      const key = startMatch[1];
      if (current) {
        errors.push(
          `[recipe-gate][${lang}][${current.key}][markers] unclosed recipe:start before nested recipe:start "${key}" (line ${i + 1})`,
        );
      }
      if (recipes.has(key)) {
        errors.push(
          `[recipe-gate][${lang}][${key}][markers] duplicate recipe section "${key}" (line ${i + 1})`,
        );
      }
      current = {
        key,
        codeBlocks: [],
        files: new Map(),
        fileOrder: [],
      };
      pendingFile = null;
      continue;
    }

    const endMatch = trimmed.match(RECIPE_END_RE);
    if (endMatch) {
      const key = endMatch[1];
      if (!current) {
        errors.push(
          `[recipe-gate][${lang}][${key}][markers] orphan recipe:end "${key}" with no matching recipe:start (line ${i + 1})`,
        );
        continue;
      }
      if (pendingFile !== null) {
        errors.push(
          `[recipe-gate][${lang}][${current.key}][file-block] File: \`${pendingFile}\` has no fenced code block before recipe:end (line ${i + 1})`,
        );
        pendingFile = null;
      }
      if (current.key !== key) {
        errors.push(
          `[recipe-gate][${lang}][${current.key}][markers] mismatched recipe:end "${key}" (expected "${current.key}", line ${i + 1})`,
        );
      }
      if (!recipes.has(current.key)) {
        recipes.set(current.key, current);
      }
      current = null;
      continue;
    }

    const fenceMatch = trimmed.match(FENCE_OPEN_RE);
    if (fenceMatch) {
      inFence = true;
      fenceChar = fenceMatch[1][0];
      fenceLen = fenceMatch[1].length;
      fenceLang = fenceMatch[2].trim();
      fenceLines = [];
      continue;
    }

    if (!current) continue;

    const fileMatch = trimmed.match(RECIPE_FILE_RE);
    if (fileMatch) {
      if (pendingFile !== null) {
        errors.push(
          `[recipe-gate][${lang}][${current.key}][file-block] File: \`${pendingFile}\` must be followed by a fenced code block before File: \`${fileMatch[1]}\` (line ${i + 1})`,
        );
      }
      pendingFile = fileMatch[1];
      continue;
    }

    if (pendingFile !== null && trimmed !== "") {
      errors.push(
        `[recipe-gate][${lang}][${current.key}][file-block] File: \`${pendingFile}\` must be immediately followed by a fenced code block (found text on line ${i + 1})`,
      );
      pendingFile = null;
    }
  }

  if (inFence) {
    const scope = current ? current.key : "<top-level>";
    errors.push(`[recipe-gate][${lang}][${scope}][fence] unclosed fenced code block at EOF`);
  }
  if (current) {
    errors.push(
      `[recipe-gate][${lang}][${current.key}][markers] missing recipe:end "${current.key}" at EOF`,
    );
  }

  return recipes;
}

function extractJsHostMethods(code) {
  const found = new Set();
  for (const re of [JS_HOST_QUOTED_RE, JS_HOST_THREE_SEG_RE]) {
    re.lastIndex = 0;
    let m;
    while ((m = re.exec(code)) !== null) {
      found.add(m[1] ?? m[0]);
    }
  }
  return [...found].sort();
}

function runGoRecipeValidator(targets) {
  return new Promise((resolvePromise, rejectPromise) => {
    const child = spawn("go", ["run", "./scripts/check_plugin_recipes"], {
      cwd: ROOT,
      env: { ...process.env, CGO_ENABLED: "0" },
      stdio: ["pipe", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr += chunk;
    });
    child.on("error", (err) => rejectPromise(err));
    child.on("close", (code) => {
      if (code !== 0) {
        rejectPromise(
          new Error(`check_plugin_recipes exited with code ${code}: ${stderr.trim() || stdout.trim()}`),
        );
        return;
      }
      try {
        resolvePromise(JSON.parse(stdout));
      } catch (err) {
        rejectPromise(new Error(`check_plugin_recipes invalid JSON output: ${err.message}\n${stdout}`));
      }
    });
    child.stdin.end(JSON.stringify(targets));
  });
}

async function validateContributesRecipes(facts, dispatchedSet, errors) {
  const expectedKeys = [...facts.contributes_keys].sort();
  const expectedSet = new Set(expectedKeys);
  const parsedByLang = new Map();

  for (const locale of LOCALES) {
    const rel = `${locale.dir}/${RECIPES_REL_PATH}`;
    let raw;
    try {
      raw = await readFile(resolve(ROOT, rel), "utf8");
    } catch (err) {
      if (err.code === "ENOENT") {
        errors.push(`[recipe-gate][${locale.lang}][*][file-missing] missing ${rel}`);
        continue;
      }
      throw err;
    }

    const recipes = parseRecipesDoc(raw, locale.lang, errors);
    parsedByLang.set(locale.lang, recipes);

    const missingKeys = expectedKeys.filter((k) => !recipes.has(k));
    if (missingKeys.length > 0) {
      errors.push(
        `[recipe-gate][${locale.lang}][*][key-coverage] missing recipe(s) for contributes key(s): ${missingKeys.join(", ")}`,
      );
    }
    const extraKeys = [...recipes.keys()].filter((k) => !expectedSet.has(k)).sort();
    if (extraKeys.length > 0) {
      errors.push(
        `[recipe-gate][${locale.lang}][*][key-coverage] unexpected recipe key(s) not in facts.contributes_keys: ${extraKeys.join(", ")}`,
      );
    }
  }

  // Cross-locale byte-for-byte code block & file list parity
  const enRecipes = parsedByLang.get("en");
  const zhRecipes = parsedByLang.get("zh");
  if (enRecipes && zhRecipes) {
    for (const key of expectedKeys) {
      const enR = enRecipes.get(key);
      const zhR = zhRecipes.get(key);
      if (!enR || !zhR) continue;

      if (enR.fileOrder.join("|") !== zhR.fileOrder.join("|")) {
        errors.push(
          `[recipe-gate][en vs zh][${key}][code-parity] File list mismatch (en=[${enR.fileOrder.join(", ")}], zh=[${zhR.fileOrder.join(", ")}])`,
        );
      }

      if (enR.codeBlocks.length !== zhR.codeBlocks.length) {
        errors.push(
          `[recipe-gate][en vs zh][${key}][code-parity] fenced code block count mismatch (en=${enR.codeBlocks.length}, zh=${zhR.codeBlocks.length})`,
        );
      } else {
        for (let idx = 0; idx < enR.codeBlocks.length; idx++) {
          const enBuf = Buffer.from(enR.codeBlocks[idx].content, "utf8");
          const zhBuf = Buffer.from(zhR.codeBlocks[idx].content, "utf8");
          if (!enBuf.equals(zhBuf)) {
            const label = enR.fileOrder[idx] ? ` (${enR.fileOrder[idx]})` : "";
            errors.push(
              `[recipe-gate][en vs zh][${key}][code-parity] fenced code block #${idx + 1}${label} differs between en and zh`,
            );
          }
        }
      }
    }
  }

  // Per-recipe static JS syntax, host.* method allowlist, and Go real validator
  const jsTranspiler = typeof Bun !== "undefined" ? new Bun.Transpiler({ loader: "js" }) : null;
  const tmpRoot = await mkdtemp(resolve(tmpdir(), "block-recipe-gate-"));
  try {
    const goTargets = [];
    for (const [lang, recipes] of parsedByLang.entries()) {
      for (const [key, recipe] of recipes.entries()) {
        if (!recipe.files.has("manifest.json")) {
          errors.push(
            `[recipe-gate][${lang}][${key}][file-block] missing required File: \`manifest.json\` block`,
          );
          continue;
        }

        const recipeDir = resolve(tmpRoot, lang, key);
        await mkdir(recipeDir, { recursive: true });

        for (const [relPath, fileObj] of recipe.files.entries()) {
          const outPath = resolve(recipeDir, relPath);
          await mkdir(dirname(outPath), { recursive: true });
          await writeFile(outPath, fileObj.content, "utf8");

          if (/\.(m?js)$/i.test(relPath)) {
            if (jsTranspiler) {
              try {
                jsTranspiler.transformSync(fileObj.content);
              } catch (err) {
                errors.push(
                  `[recipe-gate][${lang}][${key}][js-syntax] ${relPath}: ${err.message}`,
                );
              }
            }
            for (const method of extractJsHostMethods(fileObj.content)) {
              if (!dispatchedSet.has(method)) {
                errors.push(
                  `[recipe-gate][${lang}][${key}][host-method] ${relPath} references unknown host method "${method}" (not in facts.host_methods)`,
                );
              }
            }
          }
        }

        goTargets.push({ locale: lang, key, dir: recipeDir });
      }
    }

    if (goTargets.length > 0) {
      const result = await runGoRecipeValidator(goTargets);
      for (const err of result.errors ?? []) {
        errors.push(`[recipe-gate][${err.locale}][${err.key}][${err.rule}] ${err.message}`);
      }
    }
  } finally {
    await rm(tmpRoot, { recursive: true, force: true });
  }
}

async function syncOrCheckFile(relPath, expected, checkOnly, errors) {
  const fullPath = resolve(ROOT, relPath);
  if (checkOnly) {
    let existing = "";
    try {
      existing = await readFile(fullPath, "utf8");
    } catch (err) {
      if (err.code !== "ENOENT") throw err;
    }
    if (existing !== expected) {
      errors.push(`docs-sync: ${relPath} is out of sync; run \`bun run docs:sync\``);
    }
  } else {
    await mkdir(dirname(fullPath), { recursive: true });
    await writeFile(fullPath, expected, "utf8");
    console.log(`Synced ${relPath} (${Buffer.byteLength(expected, "utf8")} bytes)`);
  }
}

async function main() {
  const checkOnly = process.argv.includes("--check");
  const errors = [];

  // 1. Extract live facts from Go AST
  const facts = await extractPluginFacts();
  const dispatched = new Set(facts.host_methods);

  // Generated API reference (single source: internal/plugins/apiref*.go): §1 index
  // table, per-method dictionary, UI field dictionary and block-plugin.d.ts.
  // Also fails when the spec data drifts from the Go types / dispatcher.
  try {
    const { stdout } = await execFileAsync(
      "go",
      ["run", "./scripts/gen_api_reference", ...(checkOnly ? ["--check"] : [])],
      { cwd: ROOT, env: { ...process.env, CGO_ENABLED: "0" }, maxBuffer: 16 * 1024 * 1024 },
    );
    if (!checkOnly) process.stdout.write(stdout);
  } catch (err) {
    errors.push(`${(err.stderr || err.message || "").trim()}`);
  }

  // 2. Validate modular layout & L0 size budget + sync/check per locale + mirror docs_embed
  for (const locale of LOCALES) {
    for (const mod of MODULE_FILES) {
      const rel = `${locale.dir}/${mod}`;
      try {
        const st = await stat(resolve(ROOT, rel));
        if (mod === "00-architecture-and-router.md" && st.size > L0_MAX_BYTES) {
          errors.push(
            `l0-size-gate: ${rel} is ${st.size} bytes (exceeds ${L0_MAX_BYTES} bytes / 6 KiB limit)`,
          );
        }
      } catch {
        errors.push(`modular-docs: missing required module ${rel}`);
      }
    }

    const apiRefRel = `${locale.dir}/reference/host-api-reference.md`;
    const updatedApiRef = await readFile(resolve(ROOT, apiRefRel), "utf8");

    // Ensure every dispatched method is documented in the detailed reference body below the table
    const bodyAfterTable = updatedApiRef.slice(updatedApiRef.indexOf(TABLE_END) + TABLE_END.length);
    const undocumentedInBody = [...dispatched]
      .filter((m) => !bodyAfterTable.includes(`\`${m}\``))
      .sort();
    if (undocumentedInBody.length > 0) {
      errors.push(
        `host-methods-body-gate: ${apiRefRel} is missing detailed docs for: ${undocumentedInBody.join(", ")}`,
      );
    }

    // Compose compact AI router spec & llms.txt
    const l0Raw = await readFile(resolve(ROOT, `${locale.dir}/00-architecture-and-router.md`), "utf8");
    const aiGuide = composeAiGuide(locale, l0Raw, facts);
    const llms = composeLlmsTxt(locale, facts);
    await syncOrCheckFile(locale.aiGuideOutput, aiGuide, checkOnly, errors);
    await syncOrCheckFile(locale.llmsOutput, llms, checkOnly, errors);
  }
  // Bundle docs/{,zh/}plugins -> internal/plugins/docs_embed.json.br
  await syncOrCheckEmbedBundle(LOCALES, checkOnly, errors);

  // 3. Generate unified SSOT AI prompts (Go + VitePress TypeScript from the exact same source)
  const prompts = buildUnifiedPromptTemplates(facts);
  const goPromptContent = renderGoPromptFile(prompts);
  const tsPromptContent = renderDocsPromptTsFile(prompts);
  await syncOrCheckFile("internal/plugins/ai_prompt_gen.go", goPromptContent, checkOnly, errors);
  await syncOrCheckFile("docs/.vitepress/theme/aiPrompt.ts", tsPromptContent, checkOnly, errors);

  // 4. Recipe gate: validate EN/ZH templates/06-contributes-recipes.md in both sync and --check modes
  await validateContributesRecipes(facts, dispatched, errors);

  // 5. Anti-hallucination gate: forbid known falsified identifiers across docs/
  await scanDocsForForbiddenIdentifiers(errors);

  if (errors.length > 0) {
    for (const msg of errors) console.error(msg);
    process.exit(1);
  }
  if (checkOnly) {
    console.log(
      `docs:check passed (${facts.host_methods.length} host.*, ${facts.permissions.all.length} perms, ${facts.ui_item_kinds.length} UIItems, ${facts.contributes_keys.length} contributes, recipes verified, docs_embed & prompts in sync).`,
    );
  }
}

await main();
