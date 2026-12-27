package codepreview

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"block/internal/theme"
)

const (
	MaxMermaidNodes       = 256
	MaxMermaidEdges       = 512
	MaxMermaidSourceBytes = 256 * 1024
	maxMermaidLabelRunes  = 2048
	maxMermaidGroups      = 64
)

type MermaidShape uint8

const (
	MermaidShapeRect MermaidShape = iota
	MermaidShapeRound
	MermaidShapeDiamond
	MermaidShapeCircle
)

type MermaidArrow uint8

const (
	MermaidArrowForward MermaidArrow = iota
	MermaidArrowNone
	MermaidArrowBoth
	MermaidArrowCircle
	MermaidArrowCross
)

type MermaidStyle struct {
	Fill, Stroke, Text string
	StrokeWidth        float32
	Dashed             bool
}

func mergeMermaidStyle(a, b MermaidStyle) MermaidStyle {
	if b.Fill != "" {
		a.Fill = b.Fill
	}
	if b.Stroke != "" {
		a.Stroke = b.Stroke
	}
	if b.Text != "" {
		a.Text = b.Text
	}
	if b.StrokeWidth > 0 {
		a.StrokeWidth = b.StrokeWidth
	}
	a.Dashed = a.Dashed || b.Dashed
	return a
}

type MermaidEdge struct {
	From, To, Label string
	Arrow           MermaidArrow
	Style           MermaidStyle
	Line            int // 1-based source line for collaborative cursor projection
}

type MermaidGroup struct {
	ID, Label, Parent, Direction string
}

type MermaidGraph struct {
	Direction  string
	Nodes      []string
	Labels     map[string]string
	Shapes     map[string]MermaidShape
	Edges      []MermaidEdge
	Groups     []MermaidGroup
	Membership map[string]string
	Styles     map[string]MermaidStyle
	NodeLines  map[string][]int
	Warnings   []string
}

type mermaidStatement struct {
	text string
	line int
}

// MermaidFrontMatter returns the fenced metadata as written. Do not feed
// it to the graph grammar, or apply any renderer configuration from it.
func MermaidFrontMatter(src string) string {
	first, rest, ok := strings.Cut(src, "\n")
	if !ok || strings.TrimSpace(strings.TrimPrefix(first, "\ufeff")) != "---" {
		return ""
	}
	for len(rest) > 0 {
		line, next, _ := strings.Cut(rest, "\n")
		switch strings.TrimRight(line, " \t\r") {
		case "---", "...":
			return src[:len(src)-len(next)]
		}
		rest = next
	}
	return ""
}

// Split semicolon-separated statements and remove comments only outside
// node/edge labels. Literal brackets and arrows inside quoted labels remain text.
func mermaidStatements(src string) []mermaidStatement {
	var out []mermaidStatement
	meta := MermaidFrontMatter(src)
	start, line := len(meta), 1+strings.Count(meta, "\n")
	startLine := line
	var quote bool
	var stack []byte
	var pipe bool
	flush := func(end int) {
		if text := strings.TrimSpace(src[start:end]); text != "" {
			out = append(out, mermaidStatement{text, startLine})
		}
	}
	for i := start; i < len(src); i++ {
		ch := src[i]
		if ch == '\\' && quote && i+1 < len(src) {
			i++
			continue
		}
		if ch == '"' {
			quote = !quote
			continue
		}
		if !quote {
			if len(stack) == 0 && ch == '|' {
				pipe = !pipe
				continue
			}
			if !pipe {
				switch ch {
				case '[', '(', '{':
					stack = append(stack, ch)
				case ']', ')', '}':
					if len(stack) > 0 {
						stack = stack[:len(stack)-1]
					}
				}
			}
			if len(stack) == 0 && !pipe {
				if ch == '%' && i+1 < len(src) && src[i+1] == '%' {
					flush(i)
					for i < len(src) && src[i] != '\n' {
						i++
					}
					if i < len(src) {
						line++
						start = i + 1
						startLine = line
					} else {
						start = i
					}
					continue
				}
				if ch == ';' || ch == '\n' {
					flush(i)
					if ch == '\n' {
						line++
					}
					start = i + 1
					startLine = line
					continue
				}
			}
		}
		if ch == '\n' {
			line++
		}
	}
	if start < len(src) {
		flush(len(src))
	}
	return out
}

func validMermaidDirection(s string) bool {
	switch strings.ToUpper(s) {
	case "TD", "TB", "BT", "LR", "RL":
		return true
	}
	return false
}

func MermaidDirection(src string) string {
	for _, st := range mermaidStatements(src) {
		fields := strings.Fields(st.text)
		if len(fields) >= 2 && (fields[0] == "graph" || fields[0] == "flowchart") && validMermaidDirection(fields[1]) {
			return strings.ToUpper(fields[1])
		}
		break
	}
	return "TD"
}

type mermaidReader struct {
	s   string
	pos int
}

func (r *mermaidReader) skip() {
	for r.pos < len(r.s) {
		ch, n := utf8.DecodeRuneInString(r.s[r.pos:])
		if !unicode.IsSpace(ch) {
			break
		}
		r.pos += n
	}
}
func (r *mermaidReader) rest() string { r.skip(); return r.s[r.pos:] }
func (r *mermaidReader) take(s string) bool {
	if strings.HasPrefix(r.s[r.pos:], s) {
		r.pos += len(s)
		return true
	}
	return false
}
func (r *mermaidReader) id() string {
	r.skip()
	start := r.pos
	for r.pos < len(r.s) {
		ch, n := utf8.DecodeRuneInString(r.s[r.pos:])
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || unicode.IsMark(ch) || ch == '_' {
			r.pos += n
			continue
		}
		if r.pos > start && (ch == '-' || ch == '.') {
			if r.pos+1 < len(r.s) && !strings.ContainsRune("-.:=>|&[({", rune(r.s[r.pos+1])) {
				r.pos += n
				continue
			}
		}
		break
	}
	return r.s[start:r.pos]
}

var mermaidBreak = regexp.MustCompile("(?i)<br\\s*/?>")

func cleanMermaidLabel(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	s = strings.ReplaceAll(s, "\\\"", "\"")
	s = mermaidBreak.ReplaceAllString(s, "\n")
	return html.UnescapeString(s)
}

type mermaidNodeToken struct {
	id, label string
	shape     MermaidShape
	explicit  bool
	approx    bool
	classes   []string
}

func (r *mermaidReader) node() (mermaidNodeToken, bool) {
	t := mermaidNodeToken{id: r.id()}
	if t.id == "" {
		return t, false
	}
	t.label = t.id
	r.skip()
	// Match the entire balanced node shape, rather than splitting labels on
	// arrow tokens. Stadium, subroutine and cylinder remain simple shapes.
	if r.pos < len(r.s) && strings.ContainsRune("[({", rune(r.s[r.pos])) {
		start := r.pos
		var stack []byte
		quoted := false
		done := false
		for r.pos < len(r.s) {
			ch := r.s[r.pos]
			r.pos++
			if ch == '\\' && quoted && r.pos < len(r.s) {
				r.pos++
				continue
			}
			if ch == '"' {
				quoted = !quoted
				continue
			}
			if quoted {
				continue
			}
			switch ch {
			case '[', '(', '{':
				stack = append(stack, ch)
			case ']', ')', '}':
				if len(stack) == 0 || (ch == ']' && stack[len(stack)-1] != '[') || (ch == ')' && stack[len(stack)-1] != '(') || (ch == '}' && stack[len(stack)-1] != '{') {
					return t, false
				}
				stack = stack[:len(stack)-1]
				if len(stack) == 0 {
					done = true
				}
			}
			if done {
				break
			}
		}
		if !done {
			return t, false
		}
		raw := r.s[start:r.pos]
		left, right := 1, 1
		switch {
		case strings.HasPrefix(raw, "((") && strings.HasSuffix(raw, "))"):
			t.shape = MermaidShapeCircle
			left, right = 2, 2
		case strings.HasPrefix(raw, "([") && strings.HasSuffix(raw, "])"):
			t.shape = MermaidShapeRound
			left, right = 2, 2
		case strings.HasPrefix(raw, "[[") && strings.HasSuffix(raw, "]]"):
			left, right = 2, 2
			t.approx = true
		case strings.HasPrefix(raw, "[(") && strings.HasSuffix(raw, ")]"):
			left, right = 2, 2
			t.approx = true
		case strings.HasPrefix(raw, "{{") && strings.HasSuffix(raw, "}}"):
			t.shape = MermaidShapeDiamond
			t.approx = true
			left, right = 2, 2
		case raw[0] == '(':
			t.shape = MermaidShapeRound
		case raw[0] == '{':
			t.shape = MermaidShapeDiamond
		}
		t.label = cleanMermaidLabel(raw[left : len(raw)-right])
		t.explicit = true
	}
	r.skip()
	for r.take(":::") {
		if cls := r.id(); cls != "" {
			t.classes = append(t.classes, cls)
		} else {
			return t, false
		}
		r.skip()
	}
	return t, true
}

func (r *mermaidReader) nodes() ([]mermaidNodeToken, bool) {
	t, ok := r.node()
	if !ok {
		return nil, false
	}
	out := []mermaidNodeToken{t}
	for {
		r.skip()
		if !r.take("&") {
			break
		}
		t, ok = r.node()
		if !ok {
			return nil, false
		}
		out = append(out, t)
	}
	return out, true
}

// A link token may be solid/dotted/thick, directed/undirected/bidirectional
// or use the native circle/cross heads. Inline and pipe labels are both legal.
var mermaidLongArrow = regexp.MustCompile(`^(<)?(-{2,}|={2,}|-\.+-)([>ox])`)

func (r *mermaidReader) edge() (e MermaidEdge, ok bool) {
	r.skip()
	start := r.pos
	if m := mermaidLongArrow.FindStringSubmatch(r.s[start:]); len(m) > 0 && (m[1] == "" || m[3] == ">") {
		r.pos += len(m[0])
		ok = true
		e.Style.Dashed = strings.Contains(m[2], ".")
		if strings.HasPrefix(m[2], "=") {
			e.Style.StrokeWidth = 2
		}
		switch {
		case m[1] == "<":
			e.Arrow = MermaidArrowBoth
		case m[3] == "o":
			e.Arrow = MermaidArrowCircle
		case m[3] == "x":
			e.Arrow = MermaidArrowCross
		}
	}
	specs := []struct {
		token  string
		arrow  MermaidArrow
		dashed bool
		thick  bool
	}{
		{"<-.->", MermaidArrowBoth, true, false}, {"<==>", MermaidArrowBoth, false, true}, {"<-->", MermaidArrowBoth, false, false},
		{"-.->", MermaidArrowForward, true, false}, {"-.o", MermaidArrowCircle, true, false}, {"-.x", MermaidArrowCross, true, false},
		{"==>", MermaidArrowForward, false, true}, {"==o", MermaidArrowCircle, false, true}, {"==x", MermaidArrowCross, false, true},
		{"-->", MermaidArrowForward, false, false}, {"--o", MermaidArrowCircle, false, false}, {"--x", MermaidArrowCross, false, false},
		{"---", MermaidArrowNone, false, false}, {"-.-", MermaidArrowNone, true, false}, {"===", MermaidArrowNone, false, true},
		{"->", MermaidArrowForward, false, false},
	}
	for _, sp := range specs {
		if ok {
			break
		}
		if r.take(sp.token) {
			e.Arrow = sp.arrow
			e.Style.Dashed = sp.dashed
			if sp.thick {
				e.Style.StrokeWidth = 2
			}
			ok = true
			break
		}
	}
	if !ok {
		for _, form := range []struct {
			start, end    string
			dashed, thick bool
		}{{"--", "-->", false, false}, {"-.", " .->", true, false}, {"==", "==>", false, true}} {
			r.pos = start
			if !r.take(form.start) {
				continue
			}
			from := r.pos
			quoted := false
			for r.pos < len(r.s) {
				ch := r.s[r.pos]
				if ch == '\\' && quoted && r.pos+1 < len(r.s) {
					r.pos += 2
					continue
				}
				if ch == '"' {
					quoted = !quoted
				}
				if !quoted && strings.HasPrefix(r.s[r.pos:], strings.TrimSpace(form.end)) {
					e.Label = cleanMermaidLabel(r.s[from:r.pos])
					r.pos += len(strings.TrimSpace(form.end))
					e.Style.Dashed = form.dashed
					if form.thick {
						e.Style.StrokeWidth = 2
					}
					ok = true
					break
				}
				r.pos++
			}
			if ok {
				break
			}
		}
	}
	if !ok {
		r.pos = start
		return e, false
	}
	if r.rest() != "" && r.take("|") {
		from := r.pos
		quoted := false
		found := false
		for r.pos < len(r.s) {
			ch := r.s[r.pos]
			if ch == '\\' && quoted && r.pos+1 < len(r.s) {
				r.pos += 2
				continue
			}
			if ch == '"' {
				quoted = !quoted
			}
			if ch == '|' && !quoted {
				found = true
				break
			}
			r.pos++
		}
		if !found {
			r.pos = start
			return e, false
		}
		e.Label = cleanMermaidLabel(r.s[from:r.pos])
		r.pos++
	}
	return e, true
}

var mermaidColor = regexp.MustCompile("^#[0-9a-fA-F]{3}([0-9a-fA-F]{3})?$")

func supportedMermaidColor(s string) bool {
	if mermaidColor.MatchString(s) {
		return true
	}
	switch strings.ToLower(s) {
	case "black", "white", "red", "blue", "green", "gray", "grey", "yellow", "orange", "purple", "transparent":
		return true
	}
	return false
}

func parseMermaidStyle(s string) (MermaidStyle, bool) {
	var st MermaidStyle
	ignored := false
	for _, part := range strings.Split(s, ",") {
		prop, value, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			if strings.TrimSpace(part) != "" {
				ignored = true
			}
			continue
		}
		prop, value = strings.TrimSpace(prop), strings.TrimSpace(value)
		switch prop {
		case "fill", "stroke", "color":
			if !supportedMermaidColor(value) {
				ignored = true
				continue
			}
			switch prop {
			case "fill":
				st.Fill = value
			case "stroke":
				st.Stroke = value
			case "color":
				st.Text = value
			}
		case "stroke-width":
			n, err := strconv.ParseFloat(strings.TrimSuffix(value, "px"), 32)
			if err == nil && n > 0 && n <= 6 {
				st.StrokeWidth = float32(n)
			} else {
				ignored = true
			}
		case "stroke-dasharray":
			if value != "" && value != "none" && value != "0" {
				st.Dashed = true
			}
		default:
			ignored = true
		}
	}
	return st, ignored
}

func ParseMermaidGraph(src string) (MermaidGraph, string) {
	g := MermaidGraph{Direction: "TD", Labels: map[string]string{}, Shapes: map[string]MermaidShape{}, Membership: map[string]string{}, Styles: map[string]MermaidStyle{}, NodeLines: map[string][]int{}}
	fail := func(line int) (MermaidGraph, string) {
		return MermaidGraph{}, fmt.Sprintf(theme.Tr("Mermaid 第 %d 行暂无法解析，请查看源码", "Mermaid syntax on line %d is not supported; see source"), line)
	}
	if len(src) > MaxMermaidSourceBytes {
		return MermaidGraph{}, theme.Tr("Mermaid 内容过大，请查看源码", "Mermaid source is too large; see source")
	}
	statements := mermaidStatements(src)
	if len(statements) == 0 {
		return MermaidGraph{}, theme.Tr("Mermaid 图表内容为空或无法解析", "Empty or unrecognized Mermaid diagram")
	}
	kind := strings.Fields(statements[0].text)[0]
	switch strings.ToLower(kind) {
	case "sequencediagram", "classdiagram", "classdiagram-v2", "statediagram", "statediagram-v2", "erdiagram", "gantt", "pie", "journey", "gitgraph", "mindmap", "timeline", "sankey-beta", "xychart-beta", "quadrantchart", "requirementdiagram", "block-beta", "architecture-beta", "kanban", "packet-beta", "c4context", "c4container", "c4component", "c4dynamic", "c4deployment", "radar-beta", "treemap-beta":
		return MermaidGraph{}, theme.Tr("此 Mermaid 图表类型暂不支持原生预览，源码已保留", "This Mermaid diagram type does not yet have a native preview; source is preserved")
	}
	classes := map[string][]string{}
	defs := map[string]MermaidStyle{}
	direct := map[string]MermaidStyle{}
	groupIndex := map[string]int{}
	var stack []string
	var warnings = map[string]bool{}
	warn := func(msg string) {
		if !warnings[msg] {
			g.Warnings = append(g.Warnings, msg)
			warnings[msg] = true
		}
	}
	type edgeStyleSpec struct {
		ids   string
		style MermaidStyle
	}
	var linkStyles []edgeStyleSpec
	add := func(t mermaidNodeToken, line int) {
		if _, exists := g.Labels[t.id]; !exists {
			g.Nodes = append(g.Nodes, t.id)
			g.Labels[t.id] = t.id
			g.Shapes[t.id] = MermaidShapeRect
		}
		if t.approx {
			warn(theme.Tr("部分 Mermaid 节点形状以简化形状显示", "Some Mermaid node shapes use a simplified shape"))
		}
		if t.explicit {
			g.Labels[t.id] = t.label
			g.Shapes[t.id] = t.shape
		}
		if len(stack) > 0 && g.Membership[t.id] == "" {
			g.Membership[t.id] = stack[len(stack)-1]
		}
		for _, cl := range t.classes {
			classes[t.id] = append(classes[t.id], cl)
		}
		ls := g.NodeLines[t.id]
		if len(ls) == 0 || ls[len(ls)-1] != line {
			g.NodeLines[t.id] = append(ls, line)
		}
	}
	for index, statement := range statements {
		s, line := statement.text, statement.line
		fields := strings.Fields(s)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "graph", "flowchart":
			if index != 0 || len(fields) != 2 || !validMermaidDirection(fields[1]) {
				return fail(line)
			}
			g.Direction = strings.ToUpper(fields[1])
			continue
		case "subgraph":
			raw := strings.TrimSpace(strings.TrimPrefix(s, "subgraph"))
			if raw == "" || len(stack) >= 8 || len(g.Groups) >= maxMermaidGroups {
				return fail(line)
			}
			r := mermaidReader{s: raw}
			tok, ok := r.node()
			id, title := "", ""
			if ok && r.rest() == "" {
				id, title = tok.id, tok.label
			} else {
				title = cleanMermaidLabel(raw)
				id = fmt.Sprintf("subgraph-%d", line)
			}
			if _, ok := groupIndex[id]; ok {
				return fail(line)
			}
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			groupIndex[id] = len(g.Groups)
			g.Groups = append(g.Groups, MermaidGroup{ID: id, Label: title, Parent: parent})
			stack = append(stack, id)
			continue
		case "end":
			if len(fields) != 1 || len(stack) == 0 {
				return fail(line)
			}
			stack = stack[:len(stack)-1]
			continue
		case "direction":
			if len(stack) == 0 || len(fields) != 2 || !validMermaidDirection(fields[1]) {
				return fail(line)
			}
			g.Groups[groupIndex[stack[len(stack)-1]]].Direction = strings.ToUpper(fields[1])
			continue
		case "classDef", "style", "linkStyle":
			if len(fields) < 3 {
				return fail(line)
			}
			head := strings.TrimSpace(strings.TrimPrefix(s, fields[0]))
			split := strings.IndexFunc(head, unicode.IsSpace)
			if split < 0 {
				return fail(line)
			}
			name, body := head[:split], strings.TrimSpace(head[split:])
			st, ignored := parseMermaidStyle(body)
			if ignored {
				warn(theme.Tr("部分 Mermaid 样式暂未显示", "Some Mermaid styles are not rendered"))
			}
			switch fields[0] {
			case "classDef":
				for _, cl := range strings.Split(name, ",") {
					defs[cl] = mergeMermaidStyle(defs[cl], st)
				}
			case "style":
				direct[name] = mergeMermaidStyle(direct[name], st)
			case "linkStyle":
				linkStyles = append(linkStyles, edgeStyleSpec{name, st})
			}
			continue
		case "class":
			if len(fields) != 3 {
				return fail(line)
			}
			for _, id := range strings.Split(fields[1], ",") {
				classes[id] = append(classes[id], strings.Split(fields[2], ",")...)
			}
			continue
		case "click", "callback":
			// Deliberately do not execute diagram-provided commands or URLs.
			warn(theme.Tr("Mermaid 点击动作未启用", "Mermaid click actions are disabled"))
			continue
		}
		r := mermaidReader{s: s}
		left, ok := r.nodes()
		if !ok {
			return fail(line)
		}
		for _, t := range left {
			add(t, line)
		}
		for r.rest() != "" {
			edge, ok := r.edge()
			if !ok {
				return fail(line)
			}
			right, ok := r.nodes()
			if !ok {
				return fail(line)
			}
			for _, t := range right {
				add(t, line)
			}
			for _, a := range left {
				for _, b := range right {
					if len(g.Edges) >= MaxMermaidEdges {
						return MermaidGraph{}, theme.Tr("Mermaid 连接过多，请查看源码", "Too many Mermaid connections; see source")
					}
					e := edge
					e.From, e.To, e.Line = a.id, b.id, line
					g.Edges = append(g.Edges, e)
				}
			}
			left = right
		}
		if len(g.Nodes) > MaxMermaidNodes {
			return MermaidGraph{}, theme.Tr("Mermaid 节点过多，请查看源码", "Too many Mermaid nodes; see source")
		}
	}
	if len(stack) != 0 {
		return fail(statements[len(statements)-1].line)
	}
	if len(g.Nodes) == 0 {
		return MermaidGraph{}, theme.Tr("Mermaid 图表内容为空或无法解析", "Empty or unrecognized Mermaid diagram")
	}
	labelTooLong := func(s string) bool { return utf8.RuneCountInString(s) > maxMermaidLabelRunes }
	for _, id := range g.Nodes {
		if labelTooLong(g.Labels[id]) {
			return MermaidGraph{}, theme.Tr("Mermaid 标签过长，请查看源码", "Mermaid label is too long; see source")
		}
		if _, ok := groupIndex[id]; ok {
			return MermaidGraph{}, theme.Tr("暂不支持连接到子图的边，请查看源码", "Edges connected directly to subgraphs are not yet supported; see source")
		}
		st := defs["default"]
		for _, cl := range classes[id] {
			st = mergeMermaidStyle(st, defs[cl])
		}
		st = mergeMermaidStyle(st, direct[id])
		g.Styles[id] = st
	}
	for _, e := range g.Edges {
		if labelTooLong(e.Label) {
			return MermaidGraph{}, theme.Tr("Mermaid 标签过长，请查看源码", "Mermaid label is too long; see source")
		}
	}
	for _, gr := range g.Groups {
		if labelTooLong(gr.Label) {
			return MermaidGraph{}, theme.Tr("Mermaid 标签过长，请查看源码", "Mermaid label is too long; see source")
		}
	}
	for _, spec := range linkStyles {
		for _, i := range strings.Split(spec.ids, ",") {
			if i == "default" {
				for ei := range g.Edges {
					g.Edges[ei].Style = mergeMermaidStyle(g.Edges[ei].Style, spec.style)
				}
				continue
			}
			n, err := strconv.Atoi(i)
			if err == nil && n >= 0 && n < len(g.Edges) {
				g.Edges[n].Style = mergeMermaidStyle(g.Edges[n].Style, spec.style)
			} else {
				warn(theme.Tr("部分 Mermaid 样式暂未显示", "Some Mermaid styles are not rendered"))
			}
		}
	}
	return g, ""
}

// All consumers use the same node identity/labels instead of parsing edge rows
// separately. Unsupported diagrams are preserved as source, not invented nodes.
func ParseMermaid(src string) ([]string, map[string]string, []MermaidEdge, string) {
	g, err := ParseMermaidGraph(src)
	return g.Nodes, g.Labels, g.Edges, err
}
