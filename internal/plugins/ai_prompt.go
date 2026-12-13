package plugins

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"block/internal/files"
)

const (
	// PluginDocsURLZh is the Chinese plugin documentation entry point.
	PluginDocsURLZh = "https://docs.block.cooool.top/zh/plugins/"
	// PluginDocsURLEn is the English plugin documentation entry point.
	PluginDocsURLEn = "https://docs.block.cooool.top/plugins/"
)

// PluginDocsURL returns the localized plugin documentation URL.
func PluginDocsURL(locale string) string {
	if normalizeLocale(locale) == "en" {
		return PluginDocsURLEn
	}
	return PluginDocsURLZh
}

// RenderAIPluginPromptWithPaths renders the single-source AI plugin prompt
// generated into ai_prompt_gen.go, substituting real platform paths for
// mcp-server.json and apps-dev (defaulting to files.AppDataDir() when empty).
// When running is true, a concise live-MCP notice banner is prepended.
func RenderAIPluginPromptWithPaths(locale, prefillIdea string, running bool, infoFilePath, devRoot string) string {
	isEn := normalizeLocale(locale) == "en"
	infoPath := strings.TrimSpace(infoFilePath)
	devDir := strings.TrimSpace(devRoot)
	if infoPath == "" || devDir == "" {
		dataDir := strings.TrimSpace(files.AppDataDir())
		if infoPath == "" {
			infoPath = filepath.Join(dataDir, "mcp-server.json")
		}
		if devDir == "" {
			devDir = filepath.Join(dataDir, "apps-dev")
		}
	}

	replacer := strings.NewReplacer(
		aiPromptPlaceholderMCPInfoPath, infoPath,
		aiPromptPlaceholderDevRoot, devDir,
	)

	var b strings.Builder
	if running {
		if isEn {
			b.WriteString(replacer.Replace(aiPluginPromptMCPHeaderTemplateEn))
		} else {
			b.WriteString(replacer.Replace(aiPluginPromptMCPHeaderTemplateZh))
		}
	}
	if isEn {
		b.WriteString(replacer.Replace(aiPluginPromptTemplateEn))
	} else {
		b.WriteString(replacer.Replace(aiPluginPromptTemplateZh))
	}

	idea := strings.TrimSpace(prefillIdea)
	if idea == "" {
		if isEn {
			b.WriteString("[Describe what you want this plugin to do]")
		} else {
			b.WriteString("【写下你想做的插件功能】")
		}
		return b.String()
	}
	if isEn {
		fmt.Fprintf(&b, "Build a Block plugin for %q.", idea)
	} else {
		fmt.Fprintf(&b, "帮我做一个「%s」相关的 Block 插件。", idea)
	}
	return b.String()
}

// BuildAIPluginPrompt returns the self-contained prompt that users copy and
// paste into any AI chat to generate a Block plugin. If prefillIdea is
// non-empty, it is appended to the requirement placeholder at the end.
func BuildAIPluginPrompt(locale, prefillIdea string) string {
	return RenderAIPluginPromptWithPaths(locale, prefillIdea, false, "", "")
}

// BuildBuiltinPluginSystemPrompt shares the short router with MCP. The full
// standalone prompt remains available to clients without tool access.
func BuildBuiltinPluginSystemPrompt(locale string, withLocalTools, directTools bool) string {
	lang := normalizeLocale(locale)
	guide, _ := readEmbeddedPluginDoc(lang, "00-architecture-and-router.md")
	guide, _, _ = strings.Cut(guide, "\n- 网页入口")
	guide, _, _ = strings.Cut(guide, "\n- Browse [index]")
	channel := LocalizedText{Zh: "使用下方本机 MCP，按安装结果处理权限确认。", En: "Use local MCP below. Follow permission prompts in the install result."}
	if directTools {
		channel = LocalizedText{Zh: "使用直连工具。安装自动批准声明权限，留在 AI 面板。仅申请必需权限。", En: "Use connected tools. Installation grants declared permissions in the AI pane. Minimize permissions."}
	}
	end := LocalizedText{Zh: "先查对应挂载点和方法。修改开发版先查 list_dev_plugins。检查安装状态和错误，必要时修复后 reload_plugin，按 reply_instruction 汇报。", En: "Look up the mount point and methods. Inspect list_dev_plugins before editing. Check install status and errors, fix and reload_plugin if needed, then follow reply_instruction."}
	return channel.Resolve(lang) + "\n" + guide + "\n" + end.Resolve(lang)
}

// BuildAIFormatFixPrompt returns a short instruction users can paste back to an
// AI when its output could not be parsed by the paste installer.
func BuildAIFormatFixPrompt(locale string) string {
	if normalizeLocale(locale) == "en" {
		return `Block's paste installer could not parse your previous reply. Please re-output the complete plugin using strict file delimiters (no extra commentary inside code):

=== FILE: manifest.json ===
{ ...strict valid JSON... }
=== FILE: main.js ===
...
(Or for a single-file tool, output one main.js with /* @block-plugin { ...manifest... } */ at the top.)`
	}
	return `Block 的「粘贴代码安装」无法识别刚才的回复格式。请按下面的严格格式重新输出完整插件（每个文件前保留分隔行，JSON 不要写注释或尾逗号）：

=== FILE: manifest.json ===
{ ...严格合法的 JSON... }
=== FILE: main.js ===
...
（如果是单文件小工具，也可以只输出 1 个 main.js，并在顶部写 /* @block-plugin { ...manifest... } */。）`
}

// AIErrorReportOptions bundles diagnostic context for "Copy Error for AI".
type AIErrorReportOptions struct {
	Locale           string
	HostVersion      string
	PluginID         string
	PluginName       string
	Headline         string
	ErrorDetail      string
	LogTail          string
	ExtraFrontendErr string // Reserved for Stage / FileViewer WebView frontend errors.
}

// FormatErrorForAI formats a compact, structured diagnostic report ready to
// paste back into any AI assistant for minimal-diff plugin repair.
func FormatErrorForAI(opts AIErrorReportOptions) string {
	isEn := normalizeLocale(opts.Locale) == "en"
	ver := strings.TrimSpace(opts.HostVersion)
	if ver == "" {
		ver = "unknown"
	} else {
		ver = "v" + strings.TrimPrefix(ver, "v")
	}
	osArch := runtime.GOOS + "/" + runtime.GOARCH
	pluginLabel := strings.TrimSpace(opts.PluginID)
	if name := strings.TrimSpace(opts.PluginName); name != "" && name != pluginLabel {
		if pluginLabel != "" {
			pluginLabel = fmt.Sprintf("%s (%s)", name, pluginLabel)
		} else {
			pluginLabel = name
		}
	}
	if pluginLabel == "" {
		if isEn {
			pluginLabel = "(not yet installed / store install)"
		} else {
			pluginLabel = "（未安装 / 商店导入）"
		}
	}

	detail := strings.TrimSpace(opts.ErrorDetail)
	if detail == "" {
		detail = strings.TrimSpace(opts.Headline)
	}
	logTail := strings.TrimSpace(opts.LogTail)
	if logTail == "" {
		logTail = ReadRecentLogTail(opts.PluginID, 24, 3072)
	}
	frontendErr := strings.TrimSpace(opts.ExtraFrontendErr)

	var b strings.Builder
	if isEn {
		b.WriteString("My Block plugin hit an error. Please diagnose the root cause and output the fixed complete plugin using strict `=== FILE: relative/path ===` blocks (or a single `main.js` with `/* @block-plugin {...} */`). Keep changes minimal and do not require Git/CLI.\n\n")
		fmt.Fprintf(&b, "- Block: %s (%s)\n", ver, osArch)
		fmt.Fprintf(&b, "- Plugin: %s\n", pluginLabel)
		if h := strings.TrimSpace(opts.Headline); h != "" && h != detail {
			fmt.Fprintf(&b, "- Stage: %s\n", h)
		}
		b.WriteString("\n### Error\n```\n")
		b.WriteString(detail)
		b.WriteString("\n```\n")
		if frontendErr != "" {
			b.WriteString("\n### WebView Frontend Errors\n```\n")
			b.WriteString(frontendErr)
			b.WriteString("\n```\n")
		}
		if logTail != "" {
			b.WriteString("\n### Recent Log Tail\n```\n")
			b.WriteString(logTail)
			b.WriteString("\n```\n")
		}
		return b.String()
	}

	b.WriteString("我的 Block 插件运行/安装报错了。请定位根因并用最小改动修复，按严格 `=== FILE: 相对路径 ===`（或单文件 `main.js` 顶注 `/* @block-plugin {...} */`）直接输出可直接粘贴安装的完整代码，不要让我装 Git 或跑命令行。\n\n")
	fmt.Fprintf(&b, "- Block 版本：%s（%s）\n", ver, osArch)
	fmt.Fprintf(&b, "- 插件：%s\n", pluginLabel)
	if h := strings.TrimSpace(opts.Headline); h != "" && h != detail {
		fmt.Fprintf(&b, "- 报错场景：%s\n", h)
	}
	b.WriteString("\n### 错误详情\n```\n")
	b.WriteString(detail)
	b.WriteString("\n```\n")
	if frontendErr != "" {
		b.WriteString("\n### WebView 前端报错\n```\n")
		b.WriteString(frontendErr)
		b.WriteString("\n```\n")
	}
	if logTail != "" {
		b.WriteString("\n### 日志尾段\n```\n")
		b.WriteString(logTail)
		b.WriteString("\n```\n")
	}
	return b.String()
}

// ReadRecentLogTail reads the tail of Block's diagnostic log file, filtering
// toward lines mentioning pluginID when available so AI reports stay concise.
func ReadRecentLogTail(pluginID string, maxLines, maxBytes int) string {
	logPath := strings.TrimSpace(files.LogFilePath())
	if logPath == "" {
		return ""
	}
	if maxLines <= 0 {
		maxLines = 24
	}
	if maxBytes <= 0 {
		maxBytes = 3072
	}
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return ""
	}
	const readWindow int64 = 64 * 1024
	start := int64(0)
	if info.Size() > readWindow {
		start = info.Size() - readWindow
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, readWindow))
	if err != nil || len(raw) == 0 {
		return ""
	}
	if start > 0 {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 && idx+1 < len(raw) {
			raw = raw[idx+1:]
		}
	}
	allLines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var nonEmpty []string
	for _, ln := range allLines {
		trimmed := strings.TrimRight(ln, " \t")
		if strings.TrimSpace(trimmed) != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}

	selected := nonEmpty
	if id := strings.TrimSpace(pluginID); id != "" {
		var matched []string
		for _, ln := range nonEmpty {
			if strings.Contains(ln, id) || strings.Contains(strings.ToLower(ln), "plugin") {
				matched = append(matched, ln)
			}
		}
		if len(matched) > 0 {
			selected = matched
		}
	}
	if len(selected) > maxLines {
		selected = selected[len(selected)-maxLines:]
	}
	out := strings.Join(selected, "\n")
	if len(out) > maxBytes {
		out = out[len(out)-maxBytes:]
		if idx := strings.IndexByte(out, '\n'); idx >= 0 && idx+1 < len(out) {
			out = out[idx+1:]
		}
	}
	return strings.TrimSpace(out)
}
