package plugins

import (
	"fmt"
	"regexp"
	"strings"
)

const guideAPI = "reference/host-api-reference.md"
const guideWorkflows = "reference/workflows.md"

// Pattern headings supply the topic and searchable title. The first quote
// below each heading states the supported scope and its main limitation.
func lookupPatternGuide(doc, name string) (string, bool) {
	var filter *regexp.Regexp
	if name != "patterns" {
		key := strings.TrimSpace(strings.TrimPrefix(name, "patterns/"))
		if key == "" || len(key) > 128 || strings.ContainsAny(key, "/\r\n") {
			return "", false
		}
		if body, ok := sliceMarkdownSection(doc, "## patterns/"+key+" "); ok {
			return body, true
		}
		// Match whole Latin words (AI must not match daily) and Chinese substrings.
		var err error
		filter, err = regexp.Compile(`(?i)(^|[^a-z0-9])` + regexp.QuoteMeta(key) + `($|[^a-z0-9])`)
		if err != nil {
			return "", false
		}
	}
	var rows []string
	var topic string
	inFence, wantSummary := false, false
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
		}
		if inFence || line == "" {
			continue
		}
		if wantSummary {
			wantSummary = false
			if summary, ok := strings.CutPrefix(line, "> "); ok {
				rows[len(rows)-1] += " · " + summary
			}
		}
		if !strings.HasPrefix(line, "## patterns/") {
			continue
		}
		heading := strings.TrimPrefix(line, "## ")
		id, _, ok := strings.Cut(heading, " ")
		target := strings.TrimPrefix(heading, "patterns/")
		if !ok || (filter != nil && !filter.MatchString(target)) {
			continue
		}
		topic, wantSummary = id, true
		rows = append(rows, "- "+heading)
	}
	if filter != nil && len(rows) == 1 {
		return sliceMarkdownSection(doc, "## "+topic+" ")
	}
	return strings.Join(rows, "\n"), len(rows) > 0
}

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
	if name == "patterns" || strings.HasPrefix(name, "patterns/") {
		return lookupPatternGuide(doc(guideWorkflows), name)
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
