import { copyFile, mkdir, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { defineConfig } from "vitepress";
import { sourceLinks } from "./source-links.mjs";

const docsRoot = resolve(__dirname, "..");
const repo = "https://github.com/eachann1024/block";
const aiGuide = "plugin-dev-for-ai.md";
const zhAiGuide = "zh/plugin-dev-for-ai.md";
const llmsTxt = "llms.txt";
const zhLlmsTxt = "zh/llms.txt";

const MODULAR_RAW_MD_FILES = [
  "README.md",
  "catalog.md",
  "00-architecture-and-router.md",
  "templates/01-single-file-tool.md",
  "templates/02-note-editor-ai.md",
  "templates/03-file-tree-and-open.md",
  "templates/04-large-file-viewer.md",
  "templates/05-language-and-theme.md",
  "templates/06-contributes-recipes.md",
  "reference/host-api-reference.md",
  "reference/manifest-and-ui-schema.md",
  "reference/workflows.md",
  "reference/install-debug-and-store.md",
];

const LEGACY_REDIRECTS: Array<[string, string]> = [
  // Legacy /en/* URLs
  ["en/index.html", "/"],
  ["en/plugins/index.html", "/plugins/"],
  ["en/plugins/manifest.html", "/plugins/reference/manifest-and-ui-schema"],
  ["en/plugins/protocol-and-ui.html", "/plugins/reference/host-api-reference"],
  ["en/plugins/ui-contributions.html", "/plugins/reference/manifest-and-ui-schema"],
  ["en/plugins/languages.html", "/plugins/templates/05-language-and-theme"],
  ["en/plugins/check-and-store.html", "/plugins/reference/install-debug-and-store"],
  // Legacy 6-chapter EN URLs
  ["plugins/manifest.html", "/plugins/reference/manifest-and-ui-schema"],
  ["plugins/protocol-and-ui.html", "/plugins/reference/host-api-reference"],
  ["plugins/ui-contributions.html", "/plugins/reference/manifest-and-ui-schema"],
  ["plugins/languages.html", "/plugins/templates/05-language-and-theme"],
  ["plugins/check-and-store.html", "/plugins/reference/install-debug-and-store"],
  // Legacy 6-chapter ZH URLs
  ["zh/plugins/manifest.html", "/zh/plugins/reference/manifest-and-ui-schema"],
  ["zh/plugins/protocol-and-ui.html", "/zh/plugins/reference/host-api-reference"],
  ["zh/plugins/ui-contributions.html", "/zh/plugins/reference/manifest-and-ui-schema"],
  ["zh/plugins/languages.html", "/zh/plugins/templates/05-language-and-theme"],
  ["zh/plugins/check-and-store.html", "/zh/plugins/reference/install-debug-and-store"],
];

function redirectHtml(target: string): string {
  const url = `https://docs.block.cooool.top${target}`;
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta http-equiv="refresh" content="0; url=${target}">
<link rel="canonical" href="${url}">
<title>Redirecting…</title>
<script>location.replace(${JSON.stringify(target)} + location.hash);</script>
</head>
<body>
<p>Redirecting to <a href="${target}">${url}</a>…</p>
</body>
</html>
`;
}

export default defineConfig({
  title: "Block Docs",
  titleTemplate: ":title · Block",
  base: "/",
  cleanUrls: true,
  lastUpdated: true,
  srcExclude: [aiGuide, zhAiGuide, llmsTxt, zhLlmsTxt, "node_modules/**"],
  rewrites: {
    "README.md": "index.md",
    "plugins/README.md": "plugins/index.md",
    "zh/README.md": "zh/index.md",
    "zh/plugins/README.md": "zh/plugins/index.md",
  },
  transformPageData(pageData) {
    if (pageData.relativePath === "index.md" || pageData.relativePath === "zh/index.md") {
      pageData.frontmatter.layout = "DocsHome";
      pageData.frontmatter.sidebar = false;
      pageData.frontmatter.aside = false;
    }
  },
  head: [["link", { rel: "icon", href: "https://block.cooool.top/favicon.ico" }]],
  vite: {
    plugins: [sourceLinks(docsRoot, [aiGuide, zhAiGuide])],
  },
  markdown: {
    lineNumbers: false,
  },
  locales: {
    root: {
      label: "English",
      lang: "en-US",
      title: "Block Docs",
      description: "Block modular plugin developer docs: L0 architecture map, 6 runnable templates & recipes, full host.* API dictionary, UI schema, and zero-Git install guide.",
      themeConfig: {
        siteTitle: "Block Docs",
        nav: [
          { text: "Plugin Guide", link: "/plugins/" },
          { text: "L0 Router", link: "/plugins/00-architecture-and-router" },
          { text: "AI Router Spec", link: `https://docs.block.cooool.top/${aiGuide}`, target: "_blank" },
          { text: "Website", link: "https://block.cooool.top/en/" },
        ],
        sidebar: {
          "/": [
            { text: "Documentation Home", link: "/" },
            {
              text: "L0 · Start Here",
              items: [
                { text: "Plugin Docs Index", link: "/plugins/" },
                { text: "Existing Plugins & Host Dependencies", link: "/plugins/catalog" },
                { text: "00 · Architecture & Router", link: "/plugins/00-architecture-and-router" },
              ],
            },
            {
              text: "L1 · Runnable Templates & Recipes",
              items: [
                { text: "01 · Single-File Tool", link: "/plugins/templates/01-single-file-tool" },
                { text: "02 · Note, Editor & AI", link: "/plugins/templates/02-note-editor-ai" },
                { text: "03 · File Tree & Open", link: "/plugins/templates/03-file-tree-and-open" },
                { text: "04 · Custom File Viewer (Any Format)", link: "/plugins/templates/04-large-file-viewer" },
                { text: "05 · Language & Theme Skin", link: "/plugins/templates/05-language-and-theme" },
                { text: "06 · Contributes Recipes (21 Mount Points)", link: "/plugins/templates/06-contributes-recipes" },
              ],
            },
            {
              text: "L2 · Authoritative Reference",
              items: [
                { text: "01 · Full Host API Dictionary", link: "/plugins/reference/host-api-reference" },
                { text: "02 · Manifest & UI Schema", link: "/plugins/reference/manifest-and-ui-schema" },
                { text: "Lifecycle & Recovery", link: "/plugins/reference/workflows" },
                { text: "03 · Install, Debug & Store", link: "/plugins/reference/install-debug-and-store" },
              ],
            },
          ],
        },
        outline: { level: [2, 3], label: "On this page" },
        editLink: { pattern: `${repo}/edit/main/docs/:path`, text: "Edit this page on GitHub" },
        lastUpdated: { text: "Last updated", formatOptions: { dateStyle: "medium", timeStyle: "short" } },
        docFooter: { prev: "Previous", next: "Next" },
        darkModeSwitchLabel: "Appearance",
        lightModeSwitchTitle: "Switch to light theme",
        darkModeSwitchTitle: "Switch to dark theme",
        sidebarMenuLabel: "Menu",
        returnToTopLabel: "Return to top",
        langMenuLabel: "Language",
        notFound: {
          title: "Page not found",
          quote: "This page may have been moved or renamed.",
          linkText: "Back to documentation",
        },
      },
    },
    zh: {
      label: "简体中文",
      lang: "zh-CN",
      link: "/zh/",
      title: "Block 文档",
      description: "Block 插件开发指南、示例、接口、安装和发布。",
      themeConfig: {
        siteTitle: "Block 文档",
        nav: [
          { text: "插件开发", link: "/zh/plugins/" },
          { text: "L0 总控地图", link: "/zh/plugins/00-architecture-and-router" },
          { text: "AI 路由规范", link: `https://docs.block.cooool.top/${zhAiGuide}`, target: "_blank" },
          { text: "官网", link: "https://block.cooool.top" },
        ],
        sidebar: {
          "/zh/": [
            { text: "文档中心", link: "/zh/" },
            {
              text: "L0 · 总控入口",
              items: [
                { text: "插件开发总览", link: "/zh/plugins/" },
                { text: "已有插件、调用入口与源码边界", link: "/zh/plugins/catalog" },
                { text: "00 · 架构总览与按需路由", link: "/zh/plugins/00-architecture-and-router" },
              ],
            },
            {
              text: "L1 · 可运行场景模板与菜谱",
              items: [
                { text: "01 · 零依赖单文件工具", link: "/zh/plugins/templates/01-single-file-tool" },
                { text: "02 · 笔记、选区与 AI", link: "/zh/plugins/templates/02-note-editor-ai" },
                { text: "03 · 文件树与原生/外部打开", link: "/zh/plugins/templates/03-file-tree-and-open" },
                { text: "04 · 自定义文件查看器（任意格式）", link: "/zh/plugins/templates/04-large-file-viewer" },
                { text: "05 · 语言高亮与主题皮肤", link: "/zh/plugins/templates/05-language-and-theme" },
                { text: "06 · 挂载点菜谱（全 21 类）", link: "/zh/plugins/templates/06-contributes-recipes" },
              ],
            },
            {
              text: "L2 · 权威参考字典",
              items: [
                { text: "01 · 全量 host.* API 字典", link: "/zh/plugins/reference/host-api-reference" },
                { text: "02 · 清单、UI 与扩展点", link: "/zh/plugins/reference/manifest-and-ui-schema" },
                { text: "生命周期与失败恢复", link: "/zh/plugins/reference/workflows" },
                { text: "03 · 安装、调试与公开商店", link: "/zh/plugins/reference/install-debug-and-store" },
              ],
            },
          ],
        },
        outline: { level: [2, 3], label: "本页目录" },
        editLink: { pattern: `${repo}/edit/main/docs/:path`, text: "在 GitHub 上编辑此页" },
        lastUpdated: { text: "最后更新", formatOptions: { dateStyle: "medium", timeStyle: "short" } },
        docFooter: { prev: "上一章", next: "下一章" },
        darkModeSwitchLabel: "外观",
        lightModeSwitchTitle: "切换到浅色",
        darkModeSwitchTitle: "切换到深色",
        sidebarMenuLabel: "菜单",
        returnToTopLabel: "回到顶部",
        langMenuLabel: "语言",
        notFound: { title: "页面不存在", quote: "这一页可能已被移动或改名。", linkText: "回到文档中心" },
      },
    },
  },
  themeConfig: {
    socialLinks: [{ icon: "github", link: repo }],
    search: {
      provider: "local",
      options: {
        locales: {
          zh: {
            translations: {
              button: { buttonText: "搜索文档", buttonAriaLabel: "搜索文档" },
              modal: {
                noResultsText: "没有找到相关结果",
                resetButtonTitle: "清除",
                footer: { selectText: "打开", navigateText: "切换", closeText: "关闭" },
              },
            },
          },
        },
      },
    },
  },
  async buildEnd(site) {
    const rawCopies: Array<[string, string]> = [
      [aiGuide, aiGuide],
      ["plugins/reference/block-plugin.d.ts", "plugins/reference/block-plugin.d.ts"],
      [llmsTxt, llmsTxt],
      [zhAiGuide, zhAiGuide],
      [zhLlmsTxt, zhLlmsTxt],
      // Legacy /en/* raw files
      [aiGuide, `en/${aiGuide}`],
      [llmsTxt, `en/${llmsTxt}`],
      // Serve raw Markdown directly for all modular docs (EN & ZH) so AI models can fetch .md URLs
      ...MODULAR_RAW_MD_FILES.flatMap((rel): Array<[string, string]> => [
        [`plugins/${rel}`, `plugins/${rel}`],
        [`zh/plugins/${rel}`, `zh/plugins/${rel}`],
      ]),
    ];

    const dirs = new Set<string>();
    for (const [, dest] of rawCopies) dirs.add(dirname(resolve(site.outDir, dest)));
    for (const [file] of LEGACY_REDIRECTS) dirs.add(dirname(resolve(site.outDir, file)));
    await Promise.all([...dirs].map((d) => mkdir(d, { recursive: true })));

    await Promise.all([
      ...rawCopies.map(([src, dest]) =>
        copyFile(resolve(docsRoot, src), resolve(site.outDir, dest)),
      ),
      ...LEGACY_REDIRECTS.map(([file, target]) =>
        writeFile(resolve(site.outDir, file), redirectHtml(target), "utf8"),
      ),
    ]);
  },
});
