package plugins

import (
	"fmt"
	"strings"
)

const guideAPI = "reference/host-api-reference.md"
const guideWorkflows = "reference/workflows.md"

func lookupFocusedGuide(name, lang string) (string, bool) {
	doc := func(path string) string { v, _ := readEmbeddedPluginDoc(lang, path); return v }
	section := func(path, heading string) (string, bool) { return sliceMarkdownSection(doc(path), heading) }
	row := func(path, key string) string {
		for _, line := range strings.Split(doc(path), "\n") {
			if strings.HasPrefix(line, "| `"+key+"` |") {
				return line
			}
		}
		return ""
	}
	switch name {
	case "capabilities":
		return section("00-architecture-and-router.md", "## capabilities")
	case "limits":
		return section(guideAPI, "## 5. ")
	case "patterns":
		var topics []string
		for _, line := range strings.Split(doc(guideWorkflows), "\n") {
			if strings.HasPrefix(line, "## patterns/") {
				topics = append(topics, "- "+strings.TrimPrefix(line, "## "))
			}
		}
		return strings.Join(topics, "\n"), len(topics) > 0
	case "lifecycle", "recovery", "platform/windows", "platform/linux", "platform/macos":
		return section(guideWorkflows, "## "+name+" ")
	case "install", "debug", "store", "publish":
		body := doc("reference/install-debug-and-store.md")
		prefix := "## Part 1 "
		if lang == "zh" {
			prefix = "## 第一部分"
		}
		if name == "store" || name == "publish" {
			prefix = "## Part 2 "
			if lang == "zh" {
				prefix = "## 第二部分"
			}
		}
		return sliceMarkdownSection(body, prefix)
	}
	if key, ok := strings.CutPrefix(name, "patterns/"); ok && key != "" && !strings.ContainsAny(key, " \t\r\n") {
		return section(guideWorkflows, "## "+name+" ")
	}
	if id, ok := strings.CutPrefix(name, "catalog/"); ok && pluginIDRe.MatchString(id) {
		var matches []string
		catalog := doc("catalog.md")
		// Only the generated inventory identifies plugins. Other rows also quote commands and permissions.
		if !strings.Contains(catalog, "\n| `"+id+"` |") {
			return "", false
		}
		for _, line := range strings.Split(catalog, "\n") {
			if strings.HasPrefix(line, "| ") && strings.Contains(line, "`"+id+"`") {
				matches = append(matches, line)
			}
		}
		if len(matches) > 0 {
			return "# " + id + "\n\n" + strings.Join(matches, "\n\n"), true
		}
	}
	if code, ok := strings.CutPrefix(name, "error/"); ok && strings.HasPrefix(code, "-") {
		if cause := row(guideAPI, code); cause != "" {
			return cause + "\n\n" + row(guideWorkflows, code), true
		}
	}
	if strings.HasPrefix(name, "plugin.") {
		body, _ := section(guideAPI, "## 3. ")
		var lines []string
		for _, l := range strings.Split(body, "\n") {
			if strings.Contains(l, ". **`plugin.") && len(l) > 0 && l[0] >= '0' && l[0] <= '9' {
				if len(lines) > 0 {
					break
				}
				if !strings.Contains(l, "**`"+name+"`**") {
					continue
				}
				lines = append(lines, l)
				continue
			}
			if len(lines) > 0 && l != "---" {
				lines = append(lines, l)
			}
		}
		if len(lines) > 0 {
			return strings.TrimSpace(strings.Join(lines, "\n")), true
		}
	}
	if strings.HasPrefix(name, "permission/") || strings.Contains(name, ":") || name == "network" {
		p := Permission(strings.TrimPrefix(name, "permission/"))
		if validPermissions[p] {
			var methods []string
			for _, spec := range allHostMethodSpecs() {
				if spec.Permission == string(p) {
					methods = append(methods, spec.Method)
				}
			}
			text := fmt.Sprintf("`%s` · %s\n\n%s\n\nrequired_in_manifest=%t · user_consent=%t", p, PermissionLabel(p, lang), PermissionDescription(p, lang), !IsExemptPermission(p), IsSensitivePermission(p))
			if len(methods) > 0 {
				text += "\n\n" + strings.Join(methods, ", ")
			}
			if p == PermNetwork {
				text += "\n\nnetwork_domains"
			}
			if p == PermSystemExec {
				text += "\n\nexec_allowlist"
			}
			return text, true
		}
	}
	return "", false
}
