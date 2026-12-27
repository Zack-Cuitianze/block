package codepreview

import (
	"block/internal/theme"
	"strings"
)

func CanonicalLanguage(tag string) string {
	var lang string
	for word := range strings.FieldsSeq(tag) {
		lang = strings.ToLower(word)
		break
	}
	switch lang {
	case "", "auto", "plaintext", "text", "plain", "txt":
		return "plaintext"
	case "csv":
		return "csv"
	case "latex", "math", "tex", "katex":
		return "latex"
	case "markdown", "md":
		return "markdown"
	case "mermaid", "mmd":
		return "mermaid"
	case "mindmap", "mind-map":
		return "mindmap"
	case "bash", "sh", "shell", "zsh":
		return "bash"
	case "css":
		return "css"
	case "go", "golang":
		return "go"
	case "html", "htm":
		return "html"
	case "javascript", "js", "jsx":
		return "javascript"
	case "json", "jsonc", "json5", "jsonl", "ndjson", "singbox", "sing-box", "v2ray", "xray":
		return "json"
	case "lean", "lean4":
		return "lean"
	case "python", "py":
		return "python"
	case "rust", "rs":
		return "rust"
	case "sql":
		return "sql"
	case "typescript", "ts", "tsx":
		return "typescript"
	case "xml", "svg", "ps1xml":
		return "xml"
	case "yaml", "yml", "yaml-frontmatter", "frontmatter", "clash", "mihomo", "stash", "stoverride":
		return "yaml"
	default:
		return lang
	}
}

func IsPreviewLanguage(lang string) bool {
	c := CanonicalLanguage(lang)
	return c == "mermaid" || c == "latex" || c == "csv"
}

var mathPreviewReplacer = strings.NewReplacer(
	`\alpha`, "α", `\beta`, "β", `\gamma`, "γ", `\delta`, "δ", `\theta`, "θ", `\lambda`, "λ", `\pi`, "π", `\sigma`, "σ", `\omega`, "ω",
	`\sum`, "∑", `\prod`, "∏", `\int`, "∫", `\infty`, "∞", `\sqrt`, "√", `\pm`, "±", `\times`, "×", `\div`, "÷",
	`\leq`, "≤", `\geq`, "≥", `\neq`, "≠", `\approx`, "≈", `\rightarrow`, "→", `\Rightarrow`, "⇒", `\in`, "∈",
	`\partial`, "∂", `\nabla`, "∇", `^2`, "²", `^3`, "³", `^n`, "ⁿ",
	`$$`, "", `$`, "",
)

// --- Preview Parsers (CSV, Mermaid, LaTeX) ---

func ParseCSV(src string) [][]string {
	rows, _ := ParseCSVLimited(src, 0)
	return rows
}

func ParseCSVLimited(src string, maxRows int) (rows [][]string, truncated bool) {
	for line := range strings.SplitSeq(src, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if maxRows > 0 && len(rows) >= maxRows {
			return rows, true
		}
		if !strings.ContainsRune(line, '"') {
			cells := strings.Split(line, ",")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			rows = append(rows, cells)
			continue
		}
		var cells []string
		var cur strings.Builder
		inQuotes := false
		for i := 0; i < len(line); i++ {
			ch := line[i]
			switch {
			case ch == '"' && inQuotes && i+1 < len(line) && line[i+1] == '"':
				cur.WriteByte('"')
				i++
			case ch == '"':
				inQuotes = !inQuotes
			case ch == ',' && !inQuotes:
				cells = append(cells, strings.TrimSpace(cur.String()))
				cur.Reset()
			default:
				cur.WriteByte(ch)
			}
		}
		cells = append(cells, strings.TrimSpace(cur.String()))
		rows = append(rows, cells)
	}
	return rows, false
}

func FormatMath(src string) (string, string) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return "", theme.Tr("数学公式为空", "Math formula is empty")
	}
	out := strings.TrimSpace(mathPreviewReplacer.Replace(trimmed))
	// Balance braces check for basic error bar feedback.
	depth := 0
	for _, ch := range trimmed {
		if ch == '{' {
			depth++
		} else if ch == '}' {
			depth--
			if depth < 0 {
				return out, theme.Tr("LaTeX 花括号不匹配", "Unbalanced LaTeX braces")
			}
		}
	}
	if depth != 0 {
		return out, theme.Tr("LaTeX 花括号未闭合", "Unclosed LaTeX brace")
	}
	return out, ""
}
