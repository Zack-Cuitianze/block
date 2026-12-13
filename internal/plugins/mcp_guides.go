package plugins

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type mcpGuideTopicEntry struct {
	Topic   string
	RelPath string
	Aliases []string
}

const mcpRecipesRelPath = "templates/06-contributes-recipes.md"

// mcpTypesRelPath is the generated TypeScript declaration of every UI structure,
// control kind and host.* method (scripts/gen_api_reference).
const mcpTypesRelPath = "reference/block-plugin.d.ts"

func isMCPTypesTopic(raw string) bool {
	switch normalizeMCPGuideTopicKey(raw) {
	case "types", "type", "dts", "d.ts", "typescript", "block-plugin.d.ts", "block-plugin.d", "reference/block-plugin.d.ts", "reference/block-plugin.d":
		return true
	}
	return false
}

var mcpGuideTopics = []mcpGuideTopicEntry{
	{Topic: "router", RelPath: "00-architecture-and-router.md", Aliases: []string{"", "router", "overview", "00-architecture-and-router"}},
	{Topic: "catalog", RelPath: "catalog.md"},
	{Topic: "README", RelPath: "README.md", Aliases: []string{"readme", "index"}},
	{Topic: "templates/01-single-file-tool", RelPath: "templates/01-single-file-tool.md", Aliases: []string{"ui", "settings", "01-single-file-tool"}},
	{Topic: "templates/02-note-editor-ai", RelPath: "templates/02-note-editor-ai.md", Aliases: []string{"command", "menu", "menus", "editor", "ai", "02-note-editor-ai"}},
	{Topic: "templates/03-file-tree-and-open", RelPath: "templates/03-file-tree-and-open.md", Aliases: []string{"file_tree", "sidebar", "open_file", "03-file-tree-and-open"}},
	{Topic: "templates/04-large-file-viewer", RelPath: "templates/04-large-file-viewer.md", Aliases: []string{"file_viewer", "viewer", "stage", "04-large-file-viewer"}},
	{Topic: "templates/05-language-and-theme", RelPath: "templates/05-language-and-theme.md", Aliases: []string{"language", "theme", "05-language-and-theme"}},
	{Topic: "templates/06-contributes-recipes", RelPath: mcpRecipesRelPath, Aliases: []string{"recipes", "cookbook", "contributes", "06-contributes-recipes"}},
	{Topic: "reference/host-api-reference", RelPath: "reference/host-api-reference.md", Aliases: []string{"host_api", "host", "api", "sdk", "host-api-reference"}},
	{Topic: "reference/manifest-and-ui-schema", RelPath: "reference/manifest-and-ui-schema.md", Aliases: []string{"manifest", "schema", "manifest-and-ui-schema"}},
	{Topic: "reference/workflows", RelPath: guideWorkflows, Aliases: []string{"workflows"}},
	{Topic: "reference/install-debug-and-store", RelPath: "reference/install-debug-and-store.md", Aliases: []string{"install-debug-and-store"}},
}

func normalizeMCPGuideTopicKey(raw string) string {
	key := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	key = strings.TrimPrefix(key, "/")
	key = strings.TrimPrefix(key, "plugins/")
	key = strings.TrimSuffix(key, ".md")
	return strings.ToLower(key)
}

func resolveMCPGuideTopic(raw string) (mcpGuideTopicEntry, bool) {
	lower := normalizeMCPGuideTopicKey(raw)
	for _, entry := range mcpGuideTopics {
		if strings.ToLower(entry.Topic) == lower {
			return entry, true
		}
		for _, alias := range entry.Aliases {
			if alias == lower {
				return entry, true
			}
		}
	}
	return mcpGuideTopicEntry{}, false
}

// normalizeContributesRecipeKey turns a raw topic such as "panels", "panel",
// "contributes/panels", or "contributes.panels" into the candidate recipe key.
func normalizeContributesRecipeKey(raw string) string {
	lower := normalizeMCPGuideTopicKey(raw)
	if lower == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(lower, "contributes/"):
		lower = strings.TrimPrefix(lower, "contributes/")
	case strings.HasPrefix(lower, "contributes."):
		lower = strings.TrimPrefix(lower, "contributes.")
	}
	if lower == "panel" {
		return "panels"
	}
	if lower == "" || strings.ContainsAny(lower, "/. \t\r\n") {
		return ""
	}
	return lower
}

// extractEmbeddedRecipeSection scans the embedded 06-contributes-recipes.md for
// <!-- recipe:start <key> --> ... <!-- recipe:end <key> --> without hardcoding
// the list of contributes keys in Go.
func extractEmbeddedRecipeSection(doc, targetKey string) (string, bool) {
	if doc == "" || targetKey == "" {
		return "", false
	}
	lines := strings.Split(doc, "\n")
	capturing := false
	inFence := false
	var fenceChar byte
	fenceLen := 0
	var body []string

	for _, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)

		if inFence {
			if len(trimmed) >= fenceLen {
				allFence := true
				for i := 0; i < len(trimmed); i++ {
					if trimmed[i] != fenceChar {
						allFence = false
						break
					}
				}
				if allFence {
					inFence = false
					fenceChar = 0
					fenceLen = 0
				}
			}
			if capturing {
				body = append(body, line)
			}
			continue
		}

		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			if n >= 3 {
				inFence = true
				fenceChar = ch
				fenceLen = n
			}
			if capturing {
				body = append(body, line)
			}
			continue
		}

		if markerKind, markerKey, ok := parseRecipeMarkerLine(trimmed); ok {
			if markerKind == "start" && markerKey == targetKey {
				capturing = true
				body = body[:0]
				continue
			}
			if markerKind == "end" && capturing && markerKey == targetKey {
				return strings.TrimSpace(strings.Join(body, "\n")), true
			}
		}

		if capturing {
			body = append(body, line)
		}
	}
	return "", false
}

func parseRecipeMarkerLine(trimmed string) (kind string, key string, ok bool) {
	if !strings.HasPrefix(trimmed, "<!--") || !strings.HasSuffix(trimmed, "-->") {
		return "", "", false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "<!--"), "-->"))
	fields := strings.Fields(inner)
	if len(fields) != 2 {
		return "", "", false
	}
	switch fields[0] {
	case "recipe:start":
		return "start", strings.ToLower(fields[1]), true
	case "recipe:end":
		return "end", strings.ToLower(fields[1]), true
	default:
		return "", "", false
	}
}

func formatRecipeSlice(locale, key, section string) string {
	if normalizeLocale(locale) == "en" {
		return fmt.Sprintf(
			"> Minimal runnable plugin recipe for mount point `contributes.%s` (sliced from `templates/06-contributes-recipes.md`; copy and adapt directly).\n\n%s\n\n---\nTip: Any other `contributes` key can also be passed as `topic` (or `contributes/<key>`) to fetch its minimal runnable example; see `reference/manifest-and-ui-schema` for the complete field reference.\n",
			key, section,
		)
	}
	return fmt.Sprintf(
		"> 以下为挂载点 `contributes.%s` 的最小可运行插件菜谱（切自 `templates/06-contributes-recipes.md`，可直接照抄再改）。\n\n%s\n\n---\n提示：其他挂载点同样可用键名（或 `contributes/<键>`）当 `topic` 取最小可跑示例；字段全表见 `reference/manifest-and-ui-schema`。\n",
		key, section,
	)
}

// mcpPluginGuide returns the single-source embedded Markdown documentation for
// the requested topic and locale ("zh" or "en"). Any contributes key name (or
// contributes/<key>, contributes.<key>, plus singular "panel") slices the
// matching minimal runnable plugin from templates/06-contributes-recipes.md.
func mcpPluginGuide(topic, locale string) (string, string) {
	lang := normalizeLocale(locale)
	if isMCPTypesTopic(topic) {
		if dts, ok := readEmbeddedPluginDoc("en", mcpTypesRelPath); ok {
			return "types", "```ts\n" + strings.TrimRight(dts, "\n") + "\n```\n"
		}
	}
	if entry, ok := resolveMCPGuideTopic(topic); ok {
		doc, found := readEmbeddedPluginDoc(lang, entry.RelPath)
		if !found {
			routerDoc, _ := readEmbeddedPluginDoc(lang, "00-architecture-and-router.md")
			return "router", routerDoc
		}
		return entry.Topic, doc
	}

	if strings.Contains(topic, ",") {
		return "batch", mcpGuideBatch(topic, lang)
	}
	if t, body, ok := resolveGuideName(topic, lang); ok {
		return t, body
	}
	if looksLikeGuideName(topic) || strings.HasPrefix(normalizeMCPGuideTopicKey(topic), "patterns/") {
		return "not_found", formatGuideMiss([]string{strings.TrimSpace(topic)}, lang) + lookupFooter(lang)
	}

	routerDoc, _ := readEmbeddedPluginDoc(lang, "00-architecture-and-router.md")
	unknown := strings.TrimSpace(topic)
	var notice string
	if lang == "en" {
		notice = fmt.Sprintf("Unknown topic `%s`. Falling back to `router`.\n\n", unknown)
	} else {
		notice = fmt.Sprintf("未知主题 `%s`，已返回默认 `router` 路由文档。\n\n", unknown)
	}
	return "router", notice + routerDoc
}

// resolveGuideName resolves one exact name: a contributes mount point (recipe),
// an API entry (host method / namespace / UI structure / control kind), a
// permission key (permissions section) or a plugin.* request (Host -> Plugin
// section).
func resolveGuideName(raw, lang string) (string, string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", "", false
	}
	if body, ok := lookupFocusedGuide(normalizeMCPGuideTopicKey(name), lang); ok {
		return name, body, true
	}
	if recipeKey := normalizeContributesRecipeKey(name); recipeKey != "" {
		if recipesDoc, ok := readEmbeddedPluginDoc(lang, mcpRecipesRelPath); ok {
			if section, found := extractEmbeddedRecipeSection(recipesDoc, recipeKey); found {
				return "contributes/" + recipeKey, formatRecipeSlice(lang, recipeKey, section), true
			}
		}
	}
	if t, body, ok := lookupAPIRef(name, lang); ok {
		return t, body + lookupFooter(lang), true
	}
	return "", "", false
}

// mcpGuideBatch answers "a, b, c" with every resolvable entry in one reply.
func mcpGuideBatch(topic, lang string) string {
	seen := map[string]bool{}
	var parts, missed []string
	for _, raw := range strings.Split(topic, ",") {
		name := strings.TrimSpace(raw)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		if len(seen) > 16 {
			parts = append(parts, LocalizedText{Zh: "本次只处理前 16 个不同条目，请拆分查询。", En: "Only the first 16 distinct entries were processed. Split the query."}.Resolve(lang))
			break
		}
		if _, ok := resolveMCPGuideTopic(name); ok || isMCPTypesTopic(name) {
			if lang == "en" {
				parts = append(parts, fmt.Sprintf("> `%s` is a full document; request it alone.", name))
			} else {
				parts = append(parts, fmt.Sprintf("> `%s` 是整份文档，请单独查。", name))
			}
			continue
		}
		t, body, ok := resolveGuideName(name, lang)
		if !ok {
			missed = append(missed, name)
			continue
		}
		if t == "permissions" || t == "host-to-plugin" {
			if seen["#"+t] {
				continue
			}
			seen["#"+t] = true
		}
		parts = append(parts, strings.TrimSuffix(body, lookupFooter(lang)))
	}
	out := strings.Join(parts, "\n\n---\n\n")
	if len(missed) > 0 {
		if out != "" {
			out += "\n\n---\n\n"
		}
		out += formatGuideMiss(missed, lang)
	}
	return out + lookupFooter(lang)
}

func looksLikeGuideName(raw string) bool {
	t := strings.TrimSpace(raw)
	return t != "" && len(t) <= 80 && !strings.ContainsAny(t, " \t\n")
}

var recipeKeyMarkerRe = regexp.MustCompile(`<!--\s*recipe:start\s+(\S+)\s*-->`)

// guideNameCandidates lists every exact name get_plugin_guide resolves.
func guideNameCandidates(lang string) (namespaces, methods, structs, kinds, recipes []string) {
	nsSeen := map[string]bool{}
	for _, h := range allHostMethodSpecs() {
		methods = append(methods, h.Method)
		if ns := hostNamespace(h.Method); !nsSeen[ns] {
			nsSeen[ns] = true
			namespaces = append(namespaces, ns)
		}
	}
	for _, st := range allUIStructSpecs() {
		structs = append(structs, st.Name)
	}
	for _, k := range allUIKindSpecs() {
		kinds = append(kinds, string(k.Kind))
	}
	if doc, ok := readEmbeddedPluginDoc(lang, mcpRecipesRelPath); ok {
		seen := map[string]bool{}
		for _, m := range recipeKeyMarkerRe.FindAllStringSubmatch(doc, -1) {
			k := strings.ToLower(m[1])
			if !seen[k] {
				seen[k] = true
				recipes = append(recipes, k)
			}
		}
	}
	sort.Strings(namespaces)
	return
}

func guideNameTokens(s string) []string {
	var b strings.Builder
	prevLower := false
	for _, r := range s {
		if unicode.IsUpper(r) && prevLower {
			b.WriteRune(' ')
		}
		prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(' ')
		}
	}
	var out []string
	for _, f := range strings.Fields(b.String()) {
		if len(f) >= 3 && f != "host" {
			out = append(out, f)
		}
	}
	return out
}

// formatGuideMiss returns a short "not found" note with close names and the
// compact index of valid names, instead of the whole router document.
func formatGuideMiss(missed []string, lang string) string {
	namespaces, methods, structs, kinds, recipes := guideNameCandidates(lang)
	all := make([]string, 0, len(methods)+len(structs)+len(kinds)+len(recipes))
	all = append(all, methods...)
	all = append(all, structs...)
	all = append(all, kinds...)
	all = append(all, recipes...)

	var sb strings.Builder
	en := normalizeLocale(lang) == "en"
	for _, name := range missed {
		qt := guideNameTokens(name)
		type cand struct {
			name  string
			score int
		}
		var cs []cand
		for _, c := range all {
			score := 0
			ct := guideNameTokens(c)
			for _, a := range qt {
				for _, b := range ct {
					if a == b {
						score += 2
					} else if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
						score++
					}
				}
			}
			if score > 0 {
				cs = append(cs, cand{c, score})
			}
		}
		sort.SliceStable(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
		var near []string
		for i := 0; i < len(cs) && i < 6; i++ {
			near = append(near, "`"+cs[i].name+"`")
		}
		if en {
			fmt.Fprintf(&sb, "No entry named `%s`.", name)
			if len(near) > 0 {
				fmt.Fprintf(&sb, " Closest: %s.", strings.Join(near, ", "))
			}
		} else {
			fmt.Fprintf(&sb, "没有叫 `%s` 的条目。", name)
			if len(near) > 0 {
				fmt.Fprintf(&sb, "相近的有：%s。", strings.Join(near, "、"))
			}
		}
		sb.WriteString("\n")
	}
	join := func(list []string) string { return "`" + strings.Join(list, "` `") + "`" }
	if en {
		fmt.Fprintf(&sb, "\nValid names:\n- Host namespaces (each lists its methods): %s\n- Page structures: %s\n- Controls: %s\n- Mount points (runnable recipe): %s\n- Use `patterns` to compare workflows or `patterns/Zotero` to search titles.\n- Exact topics: `permission/notes:read`, `plugin.command`, `error/-32006`, `catalog/<id>`, `lifecycle`, `limits`.\n",
			join(namespaces), join(structs), join(kinds), join(recipes))
	} else {
		fmt.Fprintf(&sb, "\n可查的名字：\n- 宿主命名空间（返回其下全部方法）：%s\n- 页面结构：%s\n- 控件：%s\n- 挂载点（返回可跑菜谱）：%s\n- 查 `patterns` 比较方案，或用 `patterns/撤销` 查标题。\n- 精确主题包括 `permission/notes:read`、`plugin.command`、`error/-32006`、`catalog/<id>`、`lifecycle`、`limits`。\n",
			join(namespaces), join(structs), join(kinds), join(recipes))
	}
	return sb.String()
}

// sliceMarkdownSection returns the section starting at the heading line with
// the given prefix (e.g. "### 1.2 ") up to the next heading of the same or a
// higher level, ignoring fenced code.
func sliceMarkdownSection(doc, headingPrefix string) (string, bool) {
	level := strings.IndexFunc(headingPrefix, func(r rune) bool { return r != '#' })
	lines := strings.Split(doc, "\n")
	start := -1
	inFence := false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if start < 0 {
			if strings.HasPrefix(line, headingPrefix) {
				start = i
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			l := strings.IndexFunc(line, func(r rune) bool { return r != '#' })
			if l > 0 && l <= level && strings.HasPrefix(line[l:], " ") {
				return strings.TrimSpace(strings.Join(lines[start:i], "\n")), true
			}
		}
	}
	if start < 0 {
		return "", false
	}
	return strings.TrimSpace(strings.Join(lines[start:], "\n")), true
}
