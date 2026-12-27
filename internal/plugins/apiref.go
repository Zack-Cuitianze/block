package plugins

// API reference single source.
//
// Every plugin-facing surface (UIPage family structs, the 16 UIItem kinds and
// every host.* method) is described once here as Go data. scripts/gen_api_reference
// renders it into the reference Markdown (en + zh), block-plugin.d.ts, and the
// MCP get_plugin_guide per-name lookup, and fails `bun run docs:check` when the
// data drifts from the real Go types / dispatcher.
//
// Data lives in apiref_ui.go (UI schema) and apiref_host_*.go (host methods).
// This file only holds the shapes, aggregation, checks, rendering and lookup.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// APIText is a bilingual short text. Keep each side to one or two sentences.
type APIText struct {
	Zh string
	En string
}

func (t APIText) pick(lang string) string {
	if normalizeLocale(lang) == "en" {
		if t.En != "" {
			return t.En
		}
		return t.Zh
	}
	if t.Zh != "" {
		return t.Zh
	}
	return t.En
}

// APIFieldSpec documents one JSON field.
type APIFieldSpec struct {
	Name     string  // exact JSON key
	Type     string  // TypeScript type expression; "" = derive from the Go field (UI structs only)
	Required bool    // must be present / non-empty
	Note     APIText // constraints and caveats (limits, enums, capability gates); may be empty
}

// UIStructSpec documents one UIPage-family Go struct. Fields must list exactly
// the JSON keys of Of (checked by reflection).
type UIStructSpec struct {
	Name    string // TypeScript / lookup name, e.g. "UIPage"
	Of      any    // zero value of the Go struct, e.g. UIPage{}
	Summary APIText
	Fields  []APIFieldSpec
	Notes   []APIText
}

// UIKindSpec documents one UIItem kind. Fields lists the keys valid for this
// kind (excluding "kind"); every key must exist on UIItem, and every UIItem key
// must be used by at least one kind.
type UIKindSpec struct {
	Kind       ItemKind
	Summary    APIText
	Capability string // ui_capabilities key the kind needs; "" if none
	ValueType  string // TS type submitted in plugin.action values[id]; "" if not a form control
	Fields     []APIFieldSpec
	Notes      []APIText
	Example    string // one UIItem JSON object; must pass DecodePageStrict + Validate
}

// HostMethodSpec documents one host.* method.
type HostMethodSpec struct {
	Method     string // e.g. "host.notes.read"
	Permission string // manifest permission key gating the call; "" if none
	Summary    APIText
	Params     []APIFieldSpec // empty = no params ({}); names must match the Go decode struct
	Returns    string         // TypeScript type of the result, e.g. "{ path: string; content: string }"
	Notes      []APIText
	Example    string // optional short JS call snippet
}

func allHostMethodSpecs() []HostMethodSpec {
	out := make([]HostMethodSpec, 0, len(hostMethodSpecsCore)+len(hostMethodSpecsUI))
	out = append(out, hostMethodSpecsCore...)
	out = append(out, hostMethodSpecsCommandsAndMaps...)
	out = append(out, hostMethodSpecsTable...)
	out = append(out, hostMethodSpecsUI...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Method < out[j].Method })
	return out
}

// allUIItemKinds is the authoritative kind list (keep in sync with schema.go consts).
var allUIItemKinds = []ItemKind{
	KindSegmented, KindInput, KindFolder, KindSecret, KindSelect, KindChecklist,
	KindGroup, KindSwitch, KindActions, KindKV, KindMetrics, KindTreemap,
	KindPreview, KindLogList, KindIconStrip, KindProgress,
}

// ---------------------------------------------------------------------------
// Checks

// APIRefFacts is gathered from Go source by scripts/gen_api_reference.
type APIRefFacts struct {
	Dispatched  []string            // every host.* method the dispatcher handles
	ParamFields map[string][]string // method -> JSON keys of its params decode struct (only when found)
	Permissions map[string][]string // method -> permission keys checked in its case clause (only when found)
	// method -> permission keys checked with HasDeclaredPermission (must be declared; never "default-allowed")
	DeclaredPermissions map[string][]string
}

// CheckAPIRef returns every drift between the spec data and the real code.
// Warnings are informational; errors fail docs:check.
func CheckAPIRef(f APIRefFacts) (errs []string, warns []string) {
	e := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	w := func(format string, a ...any) { warns = append(warns, fmt.Sprintf(format, a...)) }

	// UI structs: exact field set via reflection.
	seenStruct := map[string]bool{}
	for _, s := range uiStructSpecs {
		if seenStruct[s.Name] {
			e("ui struct %s: duplicated spec", s.Name)
		}
		seenStruct[s.Name] = true
		goFields := jsonFieldsOf(reflect.TypeOf(s.Of))
		checkFieldSet(e, "ui struct "+s.Name, s.Fields, goFields)
		if s.Summary.Zh == "" || s.Summary.En == "" {
			e("ui struct %s: summary needs zh and en", s.Name)
		}
	}
	for _, name := range []string{"UIPage", "UICard", "UIButton", "UIOption"} {
		if !seenStruct[name] {
			e("ui struct %s: missing spec", name)
		}
	}

	// UI kinds: coverage, field subset, examples through the real strict decoder.
	itemFields := jsonFieldsOf(reflect.TypeOf(UIItem{}))
	usedItemFields := map[string]bool{"kind": true}
	seenKind := map[ItemKind]bool{}
	for _, k := range uiKindSpecs {
		label := "ui kind " + string(k.Kind)
		if seenKind[k.Kind] {
			e("%s: duplicated spec", label)
		}
		seenKind[k.Kind] = true
		if k.Summary.Zh == "" || k.Summary.En == "" {
			e("%s: summary needs zh and en", label)
		}
		seenField := map[string]bool{}
		for _, fs := range k.Fields {
			if seenField[fs.Name] {
				e("%s: field %q listed twice", label, fs.Name)
			}
			seenField[fs.Name] = true
			if fs.Name == "kind" {
				e("%s: do not list \"kind\" in Fields", label)
				continue
			}
			if _, ok := itemFields[fs.Name]; !ok {
				e("%s: field %q does not exist on UIItem", label, fs.Name)
				continue
			}
			usedItemFields[fs.Name] = true
		}
		if strings.TrimSpace(k.Example) == "" {
			e("%s: example missing", label)
		} else if err := checkUIKindExample(k); err != nil {
			e("%s: example rejected by strict validator: %v", label, err)
		}
	}
	for _, kind := range allUIItemKinds {
		if !seenKind[kind] {
			e("ui kind %s: missing spec", kind)
		}
	}
	for name := range itemFields {
		if !usedItemFields[name] {
			e("UIItem field %q is not documented under any kind", name)
		}
	}

	// Host methods: exact coverage, params and permission vs. AST facts.
	dispatched := map[string]bool{}
	for _, m := range f.Dispatched {
		dispatched[m] = true
	}
	seenMethod := map[string]bool{}
	for _, h := range allHostMethodSpecs() {
		label := "host method " + h.Method
		if seenMethod[h.Method] {
			e("%s: duplicated spec", label)
		}
		seenMethod[h.Method] = true
		if !dispatched[h.Method] {
			e("%s: not handled by the dispatcher", label)
		}
		if h.Summary.Zh == "" || h.Summary.En == "" {
			e("%s: summary needs zh and en", label)
		}
		if strings.TrimSpace(h.Returns) == "" {
			e("%s: Returns missing", label)
		}
		for _, p := range h.Params {
			if strings.TrimSpace(p.Type) == "" {
				e("%s: param %q needs a Type", label, p.Name)
			}
		}
		if keys, ok := f.ParamFields[h.Method]; ok {
			goSet := map[string]reflect.Type{}
			for _, k := range keys {
				goSet[k] = nil
			}
			checkFieldSet(e, label+" params", h.Params, goSet)
		} else {
			w("%s: params decode struct not found by AST; params unverified", label)
		}
		// Empty Permission = no mandatory permission; conditional checks in code
		// (e.g. only when switching notebooks) are explained in Notes instead.
		if perms, ok := f.Permissions[h.Method]; ok && len(perms) > 0 && h.Permission != "" {
			found := false
			for _, p := range perms {
				if p == h.Permission {
					found = true
				}
			}
			if !found {
				e("%s: permission %q, code checks %v", label, h.Permission, perms)
			}
		}
	}
	for m := range dispatched {
		if !seenMethod[m] {
			e("host method %s: missing spec", m)
		}
		c, ok := hostMethodConditions[m]
		if !ok || c.Zh == "" || c.En == "" {
			e("host method %s: missing zh/en entry in hostMethodConditions (apiref_host_conditions.go)", m)
			continue
		}
		for _, p := range f.DeclaredPermissions[m] {
			if strings.Contains(c.Zh, "`"+p+"`（默认放行") || strings.Contains(c.En, "`"+p+"` (default-allowed") {
				e("host method %s: code requires %q to be declared (HasDeclaredPermission) but the condition says default-allowed", m, p)
			}
		}
	}
	for m := range hostMethodConditions {
		if !dispatched[m] {
			e("hostMethodConditions: %s is not handled by the dispatcher", m)
		}
	}
	for _, h := range allHostMethodSpecs() {
		if c, ok := hostMethodConditions[h.Method]; ok && h.Permission != "" {
			if !strings.Contains(c.Zh, "`"+h.Permission+"`") || !strings.Contains(c.En, "`"+h.Permission+"`") {
				e("host method %s: condition text does not mention permission %q", h.Method, h.Permission)
			}
		}
	}
	sort.Strings(errs)
	sort.Strings(warns)
	return errs, warns
}

func checkFieldSet(e func(string, ...any), label string, spec []APIFieldSpec, goFields map[string]reflect.Type) {
	seen := map[string]bool{}
	for _, fs := range spec {
		if seen[fs.Name] {
			e("%s: field %q listed twice", label, fs.Name)
		}
		seen[fs.Name] = true
		if _, ok := goFields[fs.Name]; !ok {
			e("%s: field %q does not exist in code", label, fs.Name)
		}
	}
	for name := range goFields {
		if !seen[name] {
			e("%s: field %q exists in code but is undocumented", label, name)
		}
	}
}

func checkUIKindExample(k UIKindSpec) error {
	var probe map[string]any
	if err := json.Unmarshal([]byte(k.Example), &probe); err != nil {
		return fmt.Errorf("not a JSON object: %w", err)
	}
	if probe["kind"] != string(k.Kind) {
		return fmt.Errorf("example kind is %v", probe["kind"])
	}
	page := []byte(`{"title":"Example","cards":[{"id":"example-card","title":"Example","items":[` + k.Example + `]}]}`)
	p, err := DecodePageStrict(page)
	if err != nil {
		return err
	}
	return p.Validate()
}

// jsonFieldsOf returns JSON key -> Go type for a struct type (pointer allowed).
func jsonFieldsOf(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	if t == nil {
		return out
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return out
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" {
			if f.Anonymous {
				for k, v := range jsonFieldsOf(f.Type) {
					out[k] = v
				}
				continue
			}
			name = f.Name
		}
		out[name] = f.Type
	}
	return out
}

// tsTypeOf maps a Go type to a TypeScript type expression.
func tsTypeOf(t reflect.Type) string {
	if t == nil {
		return "unknown"
	}
	switch t {
	case reflect.TypeOf(ButtonVariant("")):
		return `"primary" | "secondary" | "danger" | "link"`
	case reflect.TypeOf(ItemKind("")):
		return "string"
	}
	switch t.Kind() {
	case reflect.Pointer:
		return tsTypeOf(t.Elem())
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		inner := tsTypeOf(t.Elem())
		if strings.ContainsAny(inner, " |") {
			inner = "(" + inner + ")"
		}
		return inner + "[]"
	case reflect.Map:
		return "Record<string, " + tsTypeOf(t.Elem()) + ">"
	case reflect.Interface:
		return "unknown"
	case reflect.Struct:
		return t.Name()
	}
	return "unknown"
}

func uiStructFieldType(s UIStructSpec, f APIFieldSpec) string {
	if f.Type != "" {
		return f.Type
	}
	return tsTypeOf(jsonFieldsOf(reflect.TypeOf(s.Of))[f.Name])
}

func uiKindFieldType(f APIFieldSpec) string {
	if f.Type != "" {
		return f.Type
	}
	return tsTypeOf(jsonFieldsOf(reflect.TypeOf(UIItem{}))[f.Name])
}

// ---------------------------------------------------------------------------
// Markdown rendering

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "\n", " ")
}

func renderFieldTable(sb *strings.Builder, lang string, fields []APIFieldSpec, typeOf func(APIFieldSpec) string) {
	if normalizeLocale(lang) == "en" {
		sb.WriteString("| Field | Type | Required | Notes |\n| --- | --- | --- | --- |\n")
	} else {
		sb.WriteString("| 字段 | 类型 | 必填 | 说明 |\n| --- | --- | --- | --- |\n")
	}
	for _, f := range fields {
		req := ""
		if f.Required {
			req = "✓"
		}
		fmt.Fprintf(sb, "| `%s` | `%s` | %s | %s |\n", f.Name, mdCell(typeOf(f)), req, mdCell(f.Note.pick(lang)))
	}
}

func renderNotes(sb *strings.Builder, lang string, notes []APIText) {
	for _, n := range notes {
		fmt.Fprintf(sb, "- %s\n", n.pick(lang))
	}
}

func renderUIStructEntry(sb *strings.Builder, lang string, s UIStructSpec) {
	fmt.Fprintf(sb, "#### `%s`\n\n%s\n\n", s.Name, s.Summary.pick(lang))
	renderFieldTable(sb, lang, s.Fields, func(f APIFieldSpec) string { return uiStructFieldType(s, f) })
	if normalizeLocale(lang) == "en" {
		sb.WriteString("\nNo other fields are accepted (store strict mode rejects unknown fields).\n")
	} else {
		sb.WriteString("\n只认上表字段，其他字段在商店严格模式下会被拒绝。\n")
	}
	if len(s.Notes) > 0 {
		sb.WriteString("\n")
		renderNotes(sb, lang, s.Notes)
	}
	sb.WriteString("\n")
}

func renderUIKindEntry(sb *strings.Builder, lang string, k UIKindSpec) {
	en := normalizeLocale(lang) == "en"
	fmt.Fprintf(sb, "#### `%s`\n\n%s\n\n", k.Kind, k.Summary.pick(lang))
	var meta []string
	if k.ValueType != "" {
		if en {
			meta = append(meta, fmt.Sprintf("Submitted value: `%s`", k.ValueType))
		} else {
			meta = append(meta, fmt.Sprintf("提交值类型：`%s`", k.ValueType))
		}
	}
	if k.Capability != "" {
		if en {
			meta = append(meta, fmt.Sprintf("Requires capability: `%s`", k.Capability))
		} else {
			meta = append(meta, fmt.Sprintf("需要能力键：`%s`", k.Capability))
		}
	}
	if len(meta) > 0 {
		sb.WriteString(strings.Join(meta, " · ") + "\n\n")
	}
	fields := append([]APIFieldSpec{{Name: "kind", Type: fmt.Sprintf("%q", string(k.Kind)), Required: true}}, k.Fields...)
	renderFieldTable(sb, lang, fields, uiKindFieldType)
	if en {
		sb.WriteString("\nNo other fields are valid for this kind.\n")
	} else {
		sb.WriteString("\n此控件只认上表字段。\n")
	}
	if len(k.Notes) > 0 {
		sb.WriteString("\n")
		renderNotes(sb, lang, k.Notes)
	}
	if k.Example != "" {
		fmt.Fprintf(sb, "\n```json\n%s\n```\n", prettyJSON(k.Example))
	}
	sb.WriteString("\n")
}

func renderHostMethodEntry(sb *strings.Builder, lang string, h HostMethodSpec) {
	en := normalizeLocale(lang) == "en"
	fmt.Fprintf(sb, "#### `%s`\n\n%s\n\n", h.Method, h.Summary.pick(lang))
	perm := h.Permission
	if c, ok := hostMethodConditions[h.Method]; ok && c.pick(lang) != "" {
		perm = c.pick(lang)
	} else if perm == "" {
		if en {
			perm = "none"
		} else {
			perm = "无"
		}
	} else {
		perm = "`" + perm + "`"
	}
	if en {
		fmt.Fprintf(sb, "Permission / preconditions: %s\n\n", perm)
	} else {
		fmt.Fprintf(sb, "权限与前置条件：%s\n\n", perm)
	}
	if len(h.Params) == 0 {
		if en {
			sb.WriteString("Params: none (`{}`)\n\n")
		} else {
			sb.WriteString("参数：无（传 `{}`）\n\n")
		}
	} else {
		if en {
			sb.WriteString("Params:\n\n")
		} else {
			sb.WriteString("参数：\n\n")
		}
		renderFieldTable(sb, lang, h.Params, func(f APIFieldSpec) string { return f.Type })
		sb.WriteString("\n")
	}
	if en {
		fmt.Fprintf(sb, "Returns: `%s`\n", mdCell(h.Returns))
	} else {
		fmt.Fprintf(sb, "返回：`%s`\n", mdCell(h.Returns))
	}
	if len(h.Notes) > 0 {
		sb.WriteString("\n")
		renderNotes(sb, lang, h.Notes)
	}
	if h.Example != "" {
		fmt.Fprintf(sb, "\n```js\n%s\n```\n", strings.TrimSpace(h.Example))
	}
	sb.WriteString("\n")
}

func prettyJSON(raw string) string {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(raw), "", "  "); err != nil {
		return strings.TrimSpace(raw)
	}
	return buf.String()
}

// RenderUIReferenceMarkdown renders all UI structs and kinds (generated block).
func RenderUIReferenceMarkdown(lang string) string {
	var sb strings.Builder
	en := normalizeLocale(lang) == "en"
	if en {
		sb.WriteString("> Generated from Go types by `bun run docs:sync`. Do not edit by hand. Ask MCP `get_plugin_guide` with any name below (e.g. `UIPage`, `segmented`) to fetch one entry.\n\n### Page structures\n\n")
	} else {
		sb.WriteString("> 由 `bun run docs:sync` 从 Go 类型生成，请勿手改。可用下面任一名字（如 `UIPage`、`segmented`）调 MCP `get_plugin_guide` 只取一条。\n\n### 页面结构\n\n")
	}
	for _, s := range uiStructSpecs {
		renderUIStructEntry(&sb, lang, s)
	}
	if en {
		sb.WriteString("### Controls (`UIItem` by `kind`)\n\n")
	} else {
		sb.WriteString("### 控件（按 `kind` 区分的 `UIItem`）\n\n")
	}
	for _, k := range uiKindSpecs {
		renderUIKindEntry(&sb, lang, k)
	}
	return strings.TrimRight(sb.String(), "\n") + "\n"
}

// RenderHostReferenceMarkdown renders every host method grouped by namespace.
func RenderHostReferenceMarkdown(lang string) string {
	var sb strings.Builder
	if normalizeLocale(lang) == "en" {
		sb.WriteString("> Generated from Go source by `bun run docs:sync`. Do not edit by hand. Ask MCP `get_plugin_guide` with a method name (e.g. `host.notes.read`) or a namespace (e.g. `host.notes`) to fetch only that part.\n\n")
	} else {
		sb.WriteString("> 由 `bun run docs:sync` 从 Go 源码生成，请勿手改。可用方法名（如 `host.notes.read`）或命名空间（如 `host.notes`）调 MCP `get_plugin_guide` 只取那部分。\n\n")
	}
	lastNS := ""
	for _, h := range allHostMethodSpecs() {
		ns := hostNamespace(h.Method)
		if ns != lastNS {
			fmt.Fprintf(&sb, "### `%s.*`\n\n", ns)
			lastNS = ns
		}
		renderHostMethodEntry(&sb, lang, h)
	}
	return strings.TrimRight(sb.String(), "\n") + "\n"
}

// RenderHostIndexTable renders the §1 one-line-per-method index. Each row links
// to the generated entry (VitePress slugs `host.x.y_z` to host-x-y-z).
func RenderHostIndexTable(lang string, dispatched []string) string {
	known := map[string]bool{}
	for _, m := range dispatched {
		known[m] = true
	}
	var rows []string
	for _, h := range allHostMethodSpecs() {
		if !known[h.Method] {
			continue
		}
		cond := hostMethodConditions[h.Method].pick(lang)
		anchor := "#" + strings.NewReplacer(".", "-", "_", "-").Replace(h.Method)
		if normalizeLocale(lang) == "en" {
			if cond == "" {
				cond = "None"
			}
			rows = append(rows, fmt.Sprintf("| `%s` | %s | %s | [Details](%s) |", h.Method, mdCell(cond), mdCell(h.Summary.En), anchor))
		} else {
			if cond == "" {
				cond = "无需权限"
			}
			rows = append(rows, fmt.Sprintf("| `%s` | %s | %s | [详情](%s) |", h.Method, mdCell(cond), mdCell(h.Summary.Zh), anchor))
		}
	}
	if normalizeLocale(lang) == "en" {
		return fmt.Sprintf("> Generated from Go source by `bun run docs:sync`: **%d** dispatched `host.*` methods. Full entries: \"Per-Method Dictionary\" below.\n\n| Method | Required Permission / Manifest Condition | Purpose | Details |\n| --- | --- | --- | --- |\n%s\n", len(rows), strings.Join(rows, "\n"))
	}
	return fmt.Sprintf("> 由 `bun run docs:sync` 从 Go 源码生成：宿主实际分发 **%d** 个 `host.*` 方法。完整条目见下方「逐方法字典」。\n\n| 方法 | 所需权限或清单条件 | 一句话用途 | 详细说明 |\n| --- | --- | --- | --- |\n%s\n", len(rows), strings.Join(rows, "\n"))
}

func hostNamespace(method string) string {
	parts := strings.Split(method, ".")
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return method
}

// ---------------------------------------------------------------------------
// TypeScript declarations

// RenderPluginDTS renders block-plugin.d.ts from the same spec data.
func RenderPluginDTS() string {
	var sb strings.Builder
	sb.WriteString("// Block plugin API types. Generated by `bun run docs:sync` from Go source; do not edit.\n")
	sb.WriteString("// Unknown fields are rejected in store strict mode: only the fields below exist.\n\n")
	sb.WriteString("declare namespace BlockPlugin {\n")
	for _, s := range uiStructSpecs {
		writeDTSDoc(&sb, "  ", s.Summary.En)
		fmt.Fprintf(&sb, "  interface %s {\n", s.Name)
		for _, f := range s.Fields {
			writeDTSField(&sb, "    ", f, uiStructFieldType(s, f))
		}
		sb.WriteString("  }\n\n")
	}
	var kindTypes []string
	for _, k := range uiKindSpecs {
		name := "UI" + pascal(string(k.Kind)) + "Item"
		kindTypes = append(kindTypes, name)
		writeDTSDoc(&sb, "  ", k.Summary.En)
		fmt.Fprintf(&sb, "  interface %s {\n    kind: %q;\n", name, string(k.Kind))
		for _, f := range k.Fields {
			writeDTSField(&sb, "    ", f, uiKindFieldType(f))
		}
		sb.WriteString("  }\n\n")
	}
	if len(kindTypes) > 0 {
		fmt.Fprintf(&sb, "  type UIItem =\n    | %s;\n\n", strings.Join(kindTypes, "\n    | "))
	}
	sb.WriteString("  /** callHost(method, params) signatures: params in, result out (synchronous). */\n  interface HostMethods {\n")
	for _, h := range allHostMethodSpecs() {
		writeDTSDoc(&sb, "    ", h.Summary.En+permDoc(h.Permission))
		fmt.Fprintf(&sb, "    %q: {\n      params: {", h.Method)
		if len(h.Params) == 0 {
			sb.WriteString("};\n")
		} else {
			sb.WriteString("\n")
			for _, p := range h.Params {
				writeDTSField(&sb, "        ", p, p.Type)
			}
			sb.WriteString("      };\n")
		}
		fmt.Fprintf(&sb, "      result: %s;\n    };\n", h.Returns)
	}
	sb.WriteString("  }\n}\n")
	return sb.String()
}

func permDoc(p string) string {
	if p == "" {
		return ""
	}
	return " Permission: " + p + "."
}

func writeDTSDoc(sb *strings.Builder, indent, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	fmt.Fprintf(sb, "%s/** %s */\n", indent, strings.ReplaceAll(text, "*/", "*\\/"))
}

func writeDTSField(sb *strings.Builder, indent string, f APIFieldSpec, typ string) {
	writeDTSDoc(sb, indent, f.Note.En)
	opt := "?"
	if f.Required {
		opt = ""
	}
	key := f.Name
	if strings.ContainsAny(key, "-. ") {
		key = fmt.Sprintf("%q", key)
	}
	fmt.Fprintf(sb, "%s%s%s: %s;\n", indent, key, opt, typ)
}

func pascal(s string) string {
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

// ---------------------------------------------------------------------------
// Per-name lookup (MCP get_plugin_guide)

// lookupAPIRef returns the rendered entry for a host method ("host.notes.read"),
// a host namespace ("host.notes"), a UI struct ("UIPage") or a UI kind
// ("segmented", "UIItem.segmented", "ui/segmented").
func lookupAPIRef(raw, lang string) (topic string, body string, ok bool) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", "", false
	}
	lower := strings.ToLower(key)
	var sb strings.Builder

	if strings.HasPrefix(lower, "host.") {
		for _, h := range allHostMethodSpecs() {
			if h.Method == lower {
				renderHostMethodEntry(&sb, lang, h)
				return "api/" + h.Method, strings.TrimSpace(sb.String()), true
			}
		}
		n := 0
		for _, h := range allHostMethodSpecs() {
			if hostNamespace(h.Method) == lower {
				renderHostMethodEntry(&sb, lang, h)
				n++
			}
		}
		if n > 0 {
			return "api/" + lower, strings.TrimSpace(sb.String()), true
		}
		return "", "", false
	}

	for _, s := range uiStructSpecs {
		if strings.ToLower(s.Name) == lower {
			renderUIStructEntry(&sb, lang, s)
			return "api/" + s.Name, strings.TrimSpace(sb.String()), true
		}
	}
	for _, prefix := range []string{"uiitem.", "uiitem/", "ui/", "ui."} {
		lower = strings.TrimPrefix(lower, prefix)
	}
	for _, k := range uiKindSpecs {
		if string(k.Kind) == lower {
			renderUIKindEntry(&sb, lang, k)
			return "api/UIItem." + string(k.Kind), strings.TrimSpace(sb.String()), true
		}
	}
	return "", "", false
}

// APIRefLookup is the exported form of lookupAPIRef for scripts.
func APIRefLookup(name, lang string) (string, bool) {
	_, body, ok := lookupAPIRef(name, lang)
	return body, ok
}

func lookupFooter(lang string) string {
	if normalizeLocale(lang) == "en" {
		return "\n\n---\nTip: any host method, namespace (`host.fs`), UI structure (`UIPage`, `UICard`, `UIButton`), control kind (`segmented`, `kv`...) or mount point (`panels`) works as `topic`; pass several at once separated by commas (`host.notes.read, host.ui.toast, kv`). Topic `types` returns the full `block-plugin.d.ts`.\n"
	}
	return "\n\n---\n提示：任一宿主方法、命名空间（`host.fs`）、页面结构（`UIPage`、`UICard`、`UIButton`）、控件名（`segmented`、`kv`…）或挂载点（`panels`）都能当 `topic` 查；可用逗号一次查多个（`host.notes.read, host.ui.toast, kv`）；`types` 返回完整的 `block-plugin.d.ts`。\n"
}
