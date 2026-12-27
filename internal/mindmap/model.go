package mindmap

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"block/internal/theme"
)

// LayoutMode selects the branch expansion geometry.
type LayoutMode string

const (
	LayoutRight    LayoutMode = "right"
	LayoutBoth     LayoutMode = "both"
	LayoutLeft     LayoutMode = "left"
	LayoutTimeline LayoutMode = "timeline"
	LayoutOrg      LayoutMode = "org"
)

func (m LayoutMode) Valid() bool {
	return m == LayoutBoth || m == LayoutRight || m == LayoutLeft || m.columns()
}

func (m LayoutMode) columns() bool {
	return m == LayoutTimeline || m == LayoutOrg
}

func sheetLayout(root *Node, fallback LayoutMode) LayoutMode {
	if topic := FirstTopic(root); topic != nil && topic.Decor.Layout.Valid() {
		return topic.Decor.Layout
	}
	return fallback
}

// ViewMode selects the active mindmap block view tab.
type ViewMode string

const (
	ViewMap     ViewMode = "map"
	ViewOutline ViewMode = "out"
	ViewSource  ViewMode = "src"
)

// HeightMode selects the inline canvas height preset.
type HeightMode string

const (
	HeightCompact  HeightMode = "compact"
	HeightStandard HeightMode = "standard"
	HeightTall     HeightMode = "tall"
)

// LinkKind classifies a node's link target.
type LinkKind uint8

const (
	LinkNone LinkKind = iota
	LinkLocal
	LinkWeb
)

// ClassifyLink classifies raw into LinkNone, LinkWeb (http/https/mailto), or LinkLocal.
func ClassifyLink(raw string) LinkKind {
	s := strings.TrimSpace(raw)
	if s == "" {
		return LinkNone
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return LinkWeb
	}
	return LinkLocal
}

// LinkStatus describes the resolved visual state of a node's link.
type LinkStatus uint8

const (
	LinkStatusNone LinkStatus = iota
	LinkStatusValid
	LinkStatusExternal
	LinkStatusBroken
)

// ExportTheme chooses the palette used when exporting raster/PDF snapshots.
type ExportTheme string

const (
	ExportThemeAuto  ExportTheme = "auto"
	ExportThemeLight ExportTheme = "light"
	ExportThemeDark  ExportTheme = "dark"
)

// ResolveExportPalette maps an ExportTheme to a concrete Ocean Paper palette.
func ResolveExportPalette(mode ExportTheme) theme.Palette {
	switch mode {
	case ExportThemeLight:
		return theme.OceanLight
	case ExportThemeDark:
		return theme.OceanDark
	default:
		return theme.Ocean()
	}
}

// Config controls native mindmap rendering.
type Config struct {
	Enabled            bool
	DefaultLayout      LayoutMode
	Height             HeightMode
	ShowHints          bool
	TutorialSeen       bool
	ShortcutsSeen      bool
	InitialExportTheme string
}

// DefaultConfig returns the standard enabled mindmap configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:       false,
		DefaultLayout: LayoutBoth,
		Height:        HeightStandard,
		ShowHints:     false, // shortcuts live in the header ? button, no permanent hint strip
		TutorialSeen:  true,
		ShortcutsSeen: false,
	}
}

// InlineHeightDIP returns the inline block canvas height in DIPs.
func (cfg Config) InlineHeightDIP() float32 {
	switch cfg.Height {
	case HeightCompact:
		return 310
	case HeightTall:
		return 480
	default:
		return 370
	}
}

// Node represents a single topic in a mind map tree.
type Node struct {
	Decor    decoration `json:"decor,omitempty"`
	group      bool
	customTone bool
	combinedSheets bool // static Markdown rendering stacks independently styled sheets
	layoutLook     mapLook
	layoutMode     LayoutMode         // actual geometry, including temporary panel previews
	branchInset    float32            // inward extent of frames in this sibling column
	markWidths     map[string]float32 // measured label widths on the central topic
	progress       float32
	ID             int     `json:"id"`
	Text           string  `json:"t"`
	Link           string  `json:"l,omitempty"`
	Task           *bool   `json:"k,omitempty"`
	Folded         bool    `json:"fold,omitempty"`
	Children       []*Node `json:"c,omitempty"`
	// Virtual marks the invisible forest container that holds several central topics
	// (one per top-level "# " heading). It is never drawn, selected, or edited.
	Virtual bool `json:"v,omitempty"`
	// PosX/PosY pin a central topic's center on a multi-topic canvas after the user drags it.
	PosX   float32 `json:"px,omitempty"`
	PosY   float32 `json:"py,omitempty"`
	HasPos bool    `json:"hp,omitempty"`

	// Runtime layout fields (not serialized).
	TopicBounds Bounds  `json:"-"` // laid-out extent of a central topic's tree (multi-topic maps)
	Parent      *Node   `json:"-"`
	Depth       int     `json:"-"`
	Branch      int     `json:"-"`
	Dir         int     `json:"-"` // +1 right, -1 left
	X           float32 `json:"-"`
	Y           float32 `json:"-"`
	W           float32 `json:"-"`
	H           float32 `json:"-"`
	SubH        float32 `json:"-"`
}

// ImportReport summarizes an external mind map file import, including any
// unsupported features that could not be represented in Markdown.
type ImportReport struct {
	FileName      string
	Format        string // "md" | "opml" | "mm" | "xmind"
	Nodes         int
	Tasks         int
	Links         int
	Relationships int // Dropped cross-node relationship arrows
	Summaries     int // Dropped brace summaries
	Boundaries    int // Dropped visual boundaries/frames
	Notes         int // Dropped long rich-text topic notes
	Callouts      int // Dropped floating callouts / detached topics
	Images        int // Dropped embedded images
	additionalSheets []sheet // Serialized off the UI thread, appended when the import is accepted.
}

// HasDropped reports whether any unsupported elements were omitted during import.
func (r ImportReport) HasDropped() bool {
	return r.Relationships > 0 || r.Summaries > 0 || r.Boundaries > 0 ||
		r.Notes > 0 || r.Callouts > 0 || r.Images > 0
}

// BoolPtr returns a newly allocated pointer to v.
func BoolPtr(v bool) *bool {
	b := v
	return &b
}

// Clone deep-copies the tree and repairs Parent back-pointers.
func (n *Node) Clone() *Node {
	if n == nil {
		return nil
	}
	cp := &Node{
		Decor:   n.Decor.clone(),
		ID:      n.ID,
		Text:    n.Text,
		Link:    n.Link,
		Folded:  n.Folded,
		Virtual: n.Virtual,
		combinedSheets: n.combinedSheets,
		PosX:    n.PosX,
		PosY:    n.PosY,
		HasPos:  n.HasPos,
	}
	if n.Task != nil {
		cp.Task = BoolPtr(*n.Task)
	}
	if len(n.Children) > 0 {
		cp.Children = make([]*Node, len(n.Children))
		for i, ch := range n.Children {
			child := ch.Clone()
			child.Parent = cp
			cp.Children[i] = child
		}
	}
	return cp
}

// RepairParents refreshes Parent pointers across the entire subtree.
func (n *Node) RepairParents(parent *Node) {
	if n == nil {
		return
	}
	n.Parent = parent
	for _, ch := range n.Children {
		ch.RepairParents(n)
	}
}

// AssignIDs ensures every node in the tree has a unique positive ID and returns the max ID.
func (n *Node) AssignIDs(start int) int {
	if n == nil {
		return start
	}
	cur := start
	var walk func(x *Node)
	walk = func(x *Node) {
		cur++
		x.ID = cur
		for _, ch := range x.Children {
			walk(ch)
		}
	}
	walk(n)
	return cur
}

// FindByID locates a visible (non-virtual) node in the subtree by ID.
func (n *Node) FindByID(id int) *Node {
	if n == nil {
		return nil
	}
	if !n.Virtual && n.ID == id {
		return n
	}
	for _, ch := range n.Children {
		if found := ch.FindByID(id); found != nil {
			return found
		}
	}
	return nil
}

// IsAncestorOf reports whether n is an ancestor of (or identical to) target.
func (n *Node) IsAncestorOf(target *Node) bool {
	for cur := target; cur != nil; cur = cur.Parent {
		if cur == n {
			return true
		}
	}
	return false
}

// DescendantCount returns the number of descendants below n (excluding n itself).
func (n *Node) DescendantCount() int {
	if n == nil {
		return 0
	}
	total := 0
	for _, ch := range n.Children {
		total += 1 + ch.DescendantCount()
	}
	return total
}

// CountStats counts nodes, tasks, and links across the entire tree (including root).
func (n *Node) CountStats() (nodes, tasks, links int) {
	if n == nil {
		return 0, 0, 0
	}
	var walk func(x *Node)
	walk = func(x *Node) {
		nodes++
		if x.Task != nil {
			tasks++
		}
		if strings.TrimSpace(x.Link) != "" {
			links++
		}
		for _, ch := range x.Children {
			walk(ch)
		}
	}
	walk(n)
	return
}

// ExpandAncestors unfolds every collapsed ancestor above n so n becomes visible.
func ExpandAncestors(n *Node) {
	if n == nil {
		return
	}
	for p := n.Parent; p != nil; p = p.Parent {
		p.Folded = false
	}
}

// FindMatches returns all nodes whose Text or Link matches query (case-insensitive) in DFS order.
func FindMatches(root *Node, query string) []*Node {
	return findMatches(root, query, false)
}

func findMatches(root *Node, query string, expand bool) []*Node {
	q := strings.ToLower(strings.TrimSpace(query))
	if root == nil || q == "" {
		return nil
	}
	var hits []*Node
	var walk func(x *Node)
	walk = func(x *Node) {
		if strings.Contains(strings.ToLower(x.Text), q) || strings.Contains(strings.ToLower(x.Link), q) {
			hits = append(hits, x)
		}
		// Count only descendant hits. Matching a folded topic alone must not open it.
		beforeChildren := len(hits)
		for _, ch := range x.Children {
			walk(ch)
		}
		if expand && len(hits) > beforeChildren {
			x.Folded = false
		}
	}
	walk(root)
	return hits
}

// SourceIssue describes a syntax warning detected in mindmap Markdown source.
type SourceIssue struct {
	Line    int
	Message string
}

// CheckSourceSyntax inspects raw mindmap Markdown source for common authoring mistakes
// such as missing root topic, truncated metadata comments, unclosed Markdown links, or
// malformed task markers.
func CheckSourceSyntax(src string) []SourceIssue {
	return checkSourceSyntax(src, true)
}

// ValidateSourceSyntax performs lightweight preflight validation on mindmap Markdown source,
// rejecting empty maps, truncated/malformed <!-- @sheet/@map/@pos annotations, unclosed links,
// and invalid task checkbox syntax. Soft authoring tips are not treated as errors.
func ValidateSourceSyntax(src string) error {
	issues := checkSourceSyntax(src, false)
	if len(issues) == 0 {
		return nil
	}
	limit := min(len(issues), 3)
	parts := make([]string, 0, limit)
	for i := range limit {
		parts = append(parts, fmt.Sprintf("L%d: %s", issues[i].Line, issues[i].Message))
	}
	if len(issues) > limit {
		parts = append(parts, fmt.Sprintf("(+%d)", len(issues)-limit))
	}
	return fmt.Errorf("%s", strings.Join(parts, "; "))
}

func checkSourceSyntax(src string, includeTips bool) []SourceIssue {
	norm := strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	if inner, ok := extractFencedMindMap(norm); ok {
		norm = inner
	}
	lines := strings.Split(norm, "\n")
	var issues []SourceIssue
	hasContent := false
	hasRootHeading := false
	rootResolved := false
	emptyRootReported := false

	for idx, raw := range lines {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		// Check @sheet metadata header lines (and catch truncated/malformed ones).
		if strings.Contains(trimmed, "<!-- @sheet") {
			if IsSheetHeader(trimmed) {
				rootResolved = false
				continue
			}
			issues = append(issues, SourceIssue{
				Line:    lineNo,
				Message: theme.Tr("画布元数据注释 <!-- @sheet ... --> 已损坏或被截断", "Malformed or truncated <!-- @sheet ... --> comment"),
			})
			continue
		}
		// Check @map metadata annotations and strip valid ones before checking link syntax.
		lineClean := raw
		if strings.Contains(lineClean, "<!-- @map") {
			stripped, _ := splitDecoration(lineClean)
			if stripped == lineClean {
				issues = append(issues, SourceIssue{
					Line:    lineNo,
					Message: theme.Tr("节点元数据注释 <!-- @map ... --> 已损坏或被截断", "Malformed or truncated <!-- @map ... --> comment"),
				})
				if i := strings.LastIndex(lineClean, "<!-- @map"); i >= 0 {
					lineClean = strings.TrimRight(lineClean[:i], " \t")
				}
			} else {
				lineClean = stripped
			}
		}
		trimmedClean := strings.TrimSpace(lineClean)
		// Check @pos metadata annotations on headings and strip valid ones.
		if strings.Contains(trimmedClean, "<!-- @pos") {
			rest, _, _, ok := splitTopicPos(trimmedClean)
			if !ok {
				issues = append(issues, SourceIssue{
					Line:    lineNo,
					Message: theme.Tr("主题坐标注释 <!-- @pos ... --> 已损坏或被截断", "Malformed or truncated <!-- @pos ... --> comment"),
				})
				if i := strings.LastIndex(trimmedClean, "<!-- @pos"); i >= 0 {
					trimmedClean = strings.TrimSpace(trimmedClean[:i])
				}
			} else {
				trimmedClean = rest
			}
		}

		hasContent = true
		content := trimmedClean
		if lvl, text, ok := parseHeadingLine(trimmedClean); ok {
			if !rootResolved {
				rootResolved = true
				_, restText := parseTaskPrefix(text)
				rootTitle, _ := parseInlineLink(restText)
				if strings.TrimSpace(rootTitle) == "" {
					emptyRootReported = true
					issues = append(issues, SourceIssue{
						Line:    lineNo,
						Message: theme.Tr("中心主题标题为空，请在 # 后输入主题文字", "Central topic title is empty; add text after '#'"),
					})
				}
			}
			if lvl == 1 {
				hasRootHeading = true
			}
			content = text
		} else if _, item, ok := parseListLine(lineClean); ok {
			if !rootResolved {
				rootResolved = true
			}
			content = item
			// Detect malformed task prefixes like "[] foo" or "[?] foo".
			if strings.HasPrefix(content, "[]") && (len(content) == 2 || content[2] == ' ' || content[2] == '\t') {
				issues = append(issues, SourceIssue{
					Line:    lineNo,
					Message: theme.Tr("任务语法缺少空格，应写为 [ ]", "Task checkbox needs a space: use [ ]"),
				})
			} else if len(content) >= 4 && content[0] == '[' && content[2] == ']' && (content[3] == ' ' || content[3] == '\t') {
				ch := content[1]
				if ch != ' ' && ch != 'x' && ch != 'X' {
					issues = append(issues, SourceIssue{
						Line:    lineNo,
						Message: theme.Tr("无效任务标记，仅支持 [ ] 或 [x]", "Invalid task marker; use [ ] or [x]"),
					})
				}
			}
			_, content = parseTaskPrefix(content)
		} else if !rootResolved {
			rootResolved = true
		}

		// Detect unclosed Markdown link syntax like "[标题](路径" or "[标题](".
		cTrim := strings.TrimSpace(content)
		if strings.HasPrefix(cTrim, "[") {
			if sep := strings.Index(cTrim, "]("); sep > 0 {
				if !strings.HasSuffix(cTrim, ")") {
					issues = append(issues, SourceIssue{
						Line:    lineNo,
						Message: theme.Tr("链接缺少闭合括号 )", "Unclosed link parenthesis ')'"),
					})
				} else if strings.TrimSpace(cTrim[sep+2:len(cTrim)-1]) == "" {
					issues = append(issues, SourceIssue{
						Line:    lineNo,
						Message: theme.Tr("链接目标为空", "Link target is empty"),
					})
				}
			} else if !strings.Contains(cTrim, "]") {
				issues = append(issues, SourceIssue{
					Line:    lineNo,
					Message: theme.Tr("方括号 [ 未闭合", "Unclosed bracket '['"),
				})
			}
		}
	}

	if !hasContent {
		issues = append(issues, SourceIssue{
			Line:    1,
			Message: theme.Tr("内容为空，缺少中心主题（如 # 中心主题）", "Source is empty; add a root topic like # Central topic"),
		})
	} else if includeTips && !hasRootHeading && !emptyRootReported {
		issues = append(issues, SourceIssue{
			Line:    1,
			Message: theme.Tr("建议第一行使用 # 标题 作为中心主题", "Tip: start with '# Topic' as the central root"),
		})
	}
	return issues
}

// IsTopic reports whether n is a central topic: a tree root, or a direct child of the
// invisible forest container when the map holds several central topics.
func (n *Node) IsTopic() bool {
	return n != nil && !n.Virtual && (n.Parent == nil || n.Parent.Virtual)
}

// TopicOf returns the central topic that owns n (n itself when n is a central topic).
func (n *Node) TopicOf() *Node {
	cur := n
	for cur != nil && !cur.IsTopic() {
		cur = cur.Parent
	}
	return cur
}

// Topics lists the central topics of the map rooted at root.
func Topics(root *Node) []*Node {
	if root == nil {
		return nil
	}
	if root.Virtual {
		return root.Children
	}
	return []*Node{root}
}

// FirstTopic returns the first visible central topic of the map.
func FirstTopic(root *Node) *Node {
	if t := Topics(root); len(t) > 0 {
		return t[0]
	}
	return nil
}

// defaultCentralTopicText returns the localized fallback title for any unnamed
// central topic (first or newly created).
// defaultTopicText names a new branch, and one that an import left blank.
func defaultTopicText() string {
	return theme.Tr("新节点", "New node")
}

func defaultCentralTopicText() string {
	return theme.Tr("中心主题", "Central topic")
}

// ensureTopicNames guarantees every central topic has a non-empty name
// (optionally skipping skipID while an outline title input is actively focused).
func ensureTopicNames(root *Node, skipID int) bool {
	changed := false
	for _, t := range Topics(root) {
		if t == nil || (skipID != 0 && t.ID == skipID) {
			continue
		}
		if strings.TrimSpace(t.Text) == "" {
			t.Text = defaultCentralTopicText()
			changed = true
		}
	}
	return changed
}

// NormalizeForest collapses a forest container with a single central topic back into
// a plain tree and returns the effective root. Empty forests get a default topic.
func NormalizeForest(root *Node) *Node {
	if root == nil || !root.Virtual {
		return root
	}
	if len(root.Children) == 0 {
		root.Children = []*Node{{Text: defaultCentralTopicText(), Parent: root}}
	}
	if len(root.Children) == 1 {
		only := root.Children[0]
		only.Parent = nil
		only.HasPos = false
		return only
	}
	root.Folded = false
	return root
}

// IsOpen reports whether node n has visible children.
func (n *Node) IsOpen() bool {
	return n != nil && len(n.Children) > 0 && !n.Folded
}

// IndexInParent returns n's index in n.Parent.Children or -1.
func (n *Node) IndexInParent() int {
	if n == nil || n.Parent == nil {
		return -1
	}
	for i, ch := range n.Parent.Children {
		if ch == n {
			return i
		}
	}
	return -1
}

// --- Pure Markdown Codec (Single Source of Truth) ---

// ParseMarkdown parses a ```mindmap code block or Markdown outline into a Node tree.
// Supports:
//   - `# Root Title` (and nested `##`, `###` headings when importing regular Markdown docs)
//   - Indented `- `, `* `, `+ `, `1. ` lists (2-space, 4-space, or tab indentation)
//   - Task checkboxes `- [ ] ...` and `- [x] ...`
//   - Standard Markdown links `[label](target)` (including inside task items)
func ParseMarkdown(src string) *Node {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	if inner, ok := extractFencedMindMap(src); ok {
		src = inner
	}
	// Static renderers (whole-note export and shared previews) have no sheet
	// selector. Stack all topics in order and isolate IDs of duplicated marks.
	sheets := splitSheets(src)
	if len(sheets) > 1 {
		forest := &Node{Virtual: true, combinedSheets: true}
		for i, s := range sheets {
			root := ParseMarkdown(s.Source)
			walkMap(root, func(n *Node) {
				for j := range n.Decor.Marks {
					n.Decor.Marks[j].ID = strconv.Itoa(i) + ":" + n.Decor.Marks[j].ID
				}
			})
			for _, topic := range Topics(root) {
				topic.HasPos = false
				forest.Children = append(forest.Children, topic)
			}
		}
		forest.RepairParents(nil)
		forest.AssignIDs(0)
		return forest
	}
	lines := strings.Split(sheets[0].Source, "\n")

	type stackEntry struct {
		node    *Node
		indent  int // -1 for headings, >=0 for list indentation columns
		heading int // heading level (1..6) for heading entries, 0 for list entries
	}

	var root *Node
	var stack []stackEntry
	topLevel := 0 // heading level of the first central topic; 0 = root came from a list/plain line

	ensureRoot := func(title string) {
		if root != nil {
			return
		}
		t := strings.TrimSpace(title)
		if t == "" {
			t = defaultCentralTopicText()
		}
		text, link := parseInlineLink(t)
		if strings.TrimSpace(text) == "" {
			text = defaultCentralTopicText()
		}
		root = &Node{Text: text, Link: link}
		stack = []stackEntry{{node: root, indent: -1, heading: 1}}
	}

	for _, rawLine := range lines {
		if strings.TrimSpace(rawLine) == "" {
			continue
		}
		rawLine, decor := splitDecoration(rawLine)
		trimmed := strings.TrimSpace(rawLine)

		// Heading line: # ...
		headLine, posX, posY, hasPos := splitTopicPos(trimmed)
		if lvl, rest, ok := parseHeadingLine(headLine); ok {
			task, restText := parseTaskPrefix(rest)
			if root == nil {
				text, link := parseInlineLink(restText)
				if strings.TrimSpace(text) == "" {
					text = defaultCentralTopicText()
				}
				root = &Node{Decor: decor, Text: text, Link: link, Task: task, PosX: posX, PosY: posY, HasPos: hasPos}
				stack = []stackEntry{{node: root, indent: -1, heading: lvl}}
				topLevel = lvl
				continue
			}
			// Another heading at (or above) the first topic's level starts a new central topic.
			if lvl <= topLevel {
				if !root.Virtual {
					forest := &Node{Virtual: true, Children: []*Node{root}}
					root.Parent = forest
					root = forest
				}
				stack = []stackEntry{{node: root, indent: -1, heading: 0}}
				text, link := parseInlineLink(restText)
				if strings.TrimSpace(text) == "" {
					text = defaultCentralTopicText()
				}
				node := &Node{Decor: decor, Text: text, Link: link, Task: task, Parent: root, PosX: posX, PosY: posY, HasPos: hasPos}
				root.Children = append(root.Children, node)
				stack = append(stack, stackEntry{node: node, indent: -1, heading: lvl})
				continue
			}
			// Pop back to a heading strictly shallower than lvl.
			for len(stack) > 1 && (stack[len(stack)-1].heading == 0 || stack[len(stack)-1].heading >= lvl) {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].node
			text, link := parseInlineLink(restText)
			node := &Node{Decor: decor, Text: text, Link: link, Task: task, Parent: parent}
			parent.Children = append(parent.Children, node)
			stack = append(stack, stackEntry{node: node, indent: -1, heading: lvl})
			continue
		}

		// List item line: optional indent + (- | * | + | 1.) + space + content
		indent, content, ok := parseListLine(rawLine)
		if ok {
			ensureRoot(defaultCentralTopicText())
			task, rest := parseTaskPrefix(content)
			text, link := parseInlineLink(rest)
			// Pop list entries with indent >= current indent; keep heading ancestors intact.
			for len(stack) > 1 && stack[len(stack)-1].heading == 0 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].node
			node := &Node{
				Decor:  decor,
				Text:   text,
				Link:   link,
				Task:   task,
				Parent: parent,
			}
			parent.Children = append(parent.Children, node)
			stack = append(stack, stackEntry{node: node, indent: indent, heading: 0})
			continue
		}

		// Bare text line before any root becomes the root title; otherwise honor indentation
		// so plain indented outlines (without "- ") also form a proper hierarchy.
		if root == nil {
			ensureRoot(trimmed)
			root.Decor = decor
		} else {
			indent := countLeadingIndent(rawLine)
			for len(stack) > 1 && stack[len(stack)-1].heading == 0 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].node
			task, rest := parseTaskPrefix(trimmed)
			text, link := parseInlineLink(rest)
			if text == "" {
				text = defaultTopicText()
			}
			node := &Node{Text: text, Link: link, Task: task, Parent: parent}
			parent.Children = append(parent.Children, node)
			stack = append(stack, stackEntry{node: node, indent: indent, heading: 0})
		}
	}

	ensureRoot(defaultCentralTopicText())
	ensureTopicNames(root, 0)
	if !root.Virtual {
		root.HasPos = false // a lone central topic has nowhere to be pinned against
	}
	root.RepairParents(nil)
	root.AssignIDs(0)
	updateProgress(root)
	return root
}

// topicPosPrefix marks the invisible position comment trailing a central topic heading:
// "# 我的 <!-- @pos 120,340 -->". Markdown renderers hide it; Block reads it back.
const topicPosPrefix = "<!-- @pos "

func IsSheetHeader(line string) bool {
	var label string
	return decodeAnnotation(strings.TrimSpace(line), sheetPrefix, &label) && strings.TrimSpace(label) != ""
}

func stripTopicPos(line string) string {
	rest, _, _, _ := splitTopicPos(line)
	return rest
}

// splitTopicPos strips a trailing position comment from a heading line.
func splitTopicPos(line string) (rest string, x, y float32, ok bool) {
	i := strings.LastIndex(line, topicPosPrefix)
	if i < 0 || !strings.HasSuffix(line, "-->") {
		return line, 0, 0, false
	}
	body := strings.TrimSpace(strings.TrimSuffix(line[i+len(topicPosPrefix):], "-->"))
	parts := strings.Split(body, ",")
	if len(parts) != 2 {
		return line, 0, 0, false
	}
	fx, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 32)
	fy, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 32)
	if err1 != nil || err2 != nil {
		return line, 0, 0, false
	}
	return strings.TrimSpace(line[:i]), float32(fx), float32(fy), true
}

// SerializeMarkdown renders a Node tree into clean, round-trip Markdown.
func SerializeMarkdown(root *Node) string {
	if root == nil {
		return "# " + defaultCentralTopicText() + "\n"
	}
	var b strings.Builder
	if root.Virtual {
		for i, topic := range root.Children {
			if i > 0 {
				b.WriteString("\n")
			}
			md := SerializeMarkdown(topic)
			if topic.HasPos {
				head, tail, _ := strings.Cut(md, "\n")
				head, decor := splitDecoration(head)
				md = fmt.Sprintf("%s %s%d,%d -->", head, topicPosPrefix, int(math.Round(float64(topic.PosX))), int(math.Round(float64(topic.PosY))))
				md += decor.suffix()
				if tail != "" {
					md += "\n" + tail
				}
			}
			b.WriteString(md)
			b.WriteString("\n")
		}
		return strings.TrimRight(b.String(), "\n")
	}
	writeNodeMarkdown(&b, "#", root)

	var writeChildren func(parent *Node, depth int)
	writeChildren = func(parent *Node, depth int) {
		for _, ch := range parent.Children {
			b.WriteString(strings.Repeat("  ", depth))
			writeNodeMarkdown(&b, "-", ch)
			writeChildren(ch, depth+1)
		}
	}
	writeChildren(root, 0)
	return strings.TrimRight(b.String(), "\n")
}

// SerializeSubtreeMarkdown serializes a single node (and its descendants) for clipboard copy.
// A plain leaf without task/link/children is copied as plain text for easy pasting elsewhere;
// structured subtrees, tasks, or links are serialized as clean Markdown list items.
func SerializeSubtreeMarkdown(n *Node) string {
	if n == nil {
		return ""
	}
	if len(n.Children) == 0 && n.Task == nil && strings.TrimSpace(n.Link) == "" && n.Decor.suffix() == "" {
		return encodeNodeLineBreaks(n.Text)
	}
	return SerializeSubtreeListItemMarkdown(n)
}

// SerializeSubtreeListItemMarkdown always serializes n (and its descendants) as
// Markdown list items so multi-node copy/cut encodes plain leaves, empty leaves,
// and structured subtrees uniformly.
func SerializeSubtreeListItemMarkdown(n *Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var writeNode func(cur *Node, depth int)
	writeNode = func(cur *Node, depth int) {
		b.WriteString(strings.Repeat("  ", depth))
		writeNodeMarkdown(&b, "-", cur)
		for _, ch := range cur.Children {
			writeNode(ch, depth+1)
		}
	}
	writeNode(n, 0)
	return strings.TrimRight(b.String(), "\n")
}

// ParseClipboardNodes parses plain text, indented outlines, or Markdown lists/headings
// from the clipboard into one or more top-level Node subtrees without wrapping them
// in a synthetic root node.
func ParseClipboardNodes(src string) []*Node {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	if inner, ok := extractFencedMindMap(src); ok {
		src = inner
	}
	type stackEntry struct {
		node    *Node
		indent  int
		heading int
	}
	virtualRoot := &Node{}
	stack := []stackEntry{{node: virtualRoot, indent: -1, heading: 0}}

	for _, rawLine := range strings.Split(splitSheets(src)[0].Source, "\n") {
		rawLine, decor := splitDecoration(rawLine)
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if lvl, rest, ok := parseHeadingLine(stripTopicPos(trimmed)); ok {
			task, restText := parseTaskPrefix(rest)
			text, link := parseInlineLink(restText)
			for len(stack) > 1 && (stack[len(stack)-1].heading == 0 || stack[len(stack)-1].heading >= lvl) {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].node
			node := &Node{Decor: decor, Text: text, Link: link, Task: task, Parent: parent}
			parent.Children = append(parent.Children, node)
			stack = append(stack, stackEntry{node: node, indent: -1, heading: lvl})
			continue
		}
		if indent, content, ok := parseListLine(rawLine); ok {
			task, rest := parseTaskPrefix(content)
			text, link := parseInlineLink(rest)
			for len(stack) > 1 && stack[len(stack)-1].heading == 0 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].node
			node := &Node{Decor: decor, Text: text, Link: link, Task: task, Parent: parent}
			parent.Children = append(parent.Children, node)
			stack = append(stack, stackEntry{node: node, indent: indent, heading: 0})
			continue
		}
		indent := countLeadingIndent(rawLine)
		task, rest := parseTaskPrefix(trimmed)
		text, link := parseInlineLink(rest)
		if text == "" {
			continue
		}
		for len(stack) > 1 && stack[len(stack)-1].heading == 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		parent := stack[len(stack)-1].node
		node := &Node{Text: text, Link: link, Task: task, Parent: parent}
		parent.Children = append(parent.Children, node)
		stack = append(stack, stackEntry{node: node, indent: indent, heading: 0})
	}
	for _, ch := range virtualRoot.Children {
		ch.RepairParents(nil)
	}
	rekeyMarkers(virtualRoot)
	return virtualRoot.Children
}

var brTagRe = regexp.MustCompile(`(?i)<br\s*/?>`)

func normalizeNodeLineEndings(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func normalizeNodeText(s string) string {
	return strings.TrimSpace(normalizeNodeLineEndings(s))
}

func encodeNodeLineBreaks(s string) string {
	s = strings.TrimFunc(normalizeNodeLineEndings(s), func(r rune) bool {
		return r != '\n' && unicode.IsSpace(r)
	})
	return strings.ReplaceAll(s, "\n", "<br>")
}

func decodeNodeLineBreaks(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	return brTagRe.ReplaceAllString(s, "\n")
}

func writeNodeMarkdown(b *strings.Builder, marker string, n *Node) {
	b.WriteString(marker)
	if n.Task != nil {
		if *n.Task {
			b.WriteString(" [x]")
		} else {
			b.WriteString(" [ ]")
		}
	}
	if text := formatNodeText(n); text != "" {
		b.WriteByte(' ')
		b.WriteString(text)
	}
	b.WriteString(n.Decor.suffix())
	b.WriteByte('\n')
}

func (d decoration) clone() decoration {
	d.Marks = append([]mark(nil), d.Marks...)
	return d
}

func (d decoration) suffix() string {
	if d.Layout == "" && d.Look == 0 && d.Split == 0 && d.Style == 0 && d.Tone == 0 && len(d.Marks) == 0 {
		return ""
	}
	return " " + annotation(nodePrefix, d)
}

func formatNodeText(n *Node) string {
	text := encodeNodeLineBreaks(n.Text)
	link := strings.TrimSpace(n.Link)
	if link == "" {
		return text
	}
	escapedText := strings.ReplaceAll(text, "]", `\]`)
	escapedLink := strings.ReplaceAll(link, ")", `\)`)
	return "[" + escapedText + "](" + escapedLink + ")"
}

func parseHeadingLine(trimmed string) (level int, text string, ok bool) {
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	i := 0
	for i < len(trimmed) && i < 6 && trimmed[i] == '#' {
		i++
	}
	if i == len(trimmed) {
		return i, "", true
	}
	if trimmed[i] != ' ' && trimmed[i] != '\t' {
		return 0, "", false
	}
	return i, strings.TrimSpace(trimmed[i+1:]), true
}

// extractFencedMindMap extracts the inner content of a ```mindmap fenced code block
// when importing a Markdown document that wraps its mind map in a code fence.
func extractFencedMindMap(src string) (string, bool) {
	lines := strings.Split(src, "\n")
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	var body []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if ch, n, info, ok := parseFenceOpen(trimmed); ok {
				lang := strings.ToLower(strings.TrimSpace(info))
				if lang == "mindmap" || lang == "mind-map" {
					inFence = true
					fenceChar = ch
					fenceLen = n
					body = body[:0]
				}
			}
			continue
		}
		if isFenceClose(trimmed, fenceChar, fenceLen) {
			return strings.Join(body, "\n"), true
		}
		body = append(body, line)
	}
	if inFence {
		return strings.Join(body, "\n"), true
	}
	return "", false
}

func parseFenceOpen(trimmed string) (ch byte, count int, info string, ok bool) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, "", false
	}
	ch = trimmed[0]
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, trimmed[n:], true
}

func isFenceClose(trimmed string, ch byte, minLen int) bool {
	if len(trimmed) < minLen {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	return n >= minLen && strings.TrimSpace(trimmed[n:]) == ""
}

func countLeadingIndent(raw string) int {
	cols := 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case ' ':
			cols++
		case '\t':
			cols += 2
		default:
			return cols
		}
	}
	return cols
}

func parseListLine(raw string) (indent int, content string, ok bool) {
	i := 0
	cols := 0
	for i < len(raw) {
		switch raw[i] {
		case ' ':
			cols++
			i++
		case '\t':
			cols += 2
			i++
		default:
			goto marker
		}
	}
marker:
	rest := raw[i:]
	if len(rest) > 0 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') {
		if len(rest) == 1 {
			return cols, "", true
		}
		if rest[1] == ' ' || rest[1] == '\t' {
			return cols, strings.TrimSpace(rest[2:]), true
		}
	}
	// Ordered list marker: digits + '.' + space
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j > 0 && j+1 < len(rest) && (rest[j] == '.' || rest[j] == ')') && (rest[j+1] == ' ' || rest[j+1] == '\t') {
		return cols, strings.TrimSpace(rest[j+2:]), true
	}
	return 0, "", false
}

func parseTaskPrefix(s string) (*bool, string) {
	if len(s) >= 3 && s[0] == '[' && s[2] == ']' && (len(s) == 3 || s[3] == ' ' || s[3] == '\t') {
		text := strings.TrimSpace(s[3:])
		switch s[1] {
		case ' ':
			return BoolPtr(false), text
		case 'x', 'X':
			return BoolPtr(true), text
		}
	}
	return nil, s
}

func parseInlineLink(s string) (text, link string) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, ")") {
		return decodeNodeLineBreaks(s), ""
	}
	// Find matching unescaped "]("
	closeIdx := -1
	for i := 1; i+1 < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == ']' && s[i+1] == '(' {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return decodeNodeLineBreaks(s), ""
	}
	rawText := s[1:closeIdx]
	rawLink := s[closeIdx+2 : len(s)-1]
	rawText = strings.ReplaceAll(rawText, `\]`, "]")
	rawLink = strings.ReplaceAll(rawLink, `\)`, ")")
	return decodeNodeLineBreaks(strings.TrimSpace(rawText)), strings.TrimSpace(rawLink)
}

// --- Fold State Preservation ---

// Preserve the persisted slash-joined keys without copying every prefix
// at every level. Only folded nodes need to keep their own path.
func captureFoldPaths(root *Node) map[string]bool {
	out := make(map[string]bool)
	if root == nil {
		return out
	}
	var path []byte
	var walk func(*Node)
	walk = func(n *Node) {
		if !n.Folded && len(n.Children) == 0 {
			return
		}
		start := len(path)
		path = append(append(path, '/'), n.Text...)
		if n.Folded {
			out[string(path)] = true
		}
		for _, ch := range n.Children {
			walk(ch)
		}
		path = path[:start]
	}
	walk(root)
	return out
}

func restoreFoldPaths(root *Node, paths map[string]bool) {
	if root == nil || len(paths) == 0 {
		return
	}
	// No descendant can match once its prefix is already as long as
	// the longest saved path. Skip hashing intermediate lengths too.
	lengths := make(map[int]bool)
	longest := 0
	for key := range paths {
		lengths[len(key)] = true
		longest = max(longest, len(key))
	}
	var path []byte
	var walk func(*Node)
	walk = func(n *Node) {
		start := len(path)
		if len(n.Children) == 0 || start+1+len(n.Text) > longest {
			return
		}
		path = append(append(path, '/'), n.Text...)
		if !n.Virtual && lengths[len(path)] && paths[string(path)] {
			n.Folded = true
		}
		for _, ch := range n.Children {
			walk(ch)
		}
		path = path[:start]
	}
	walk(root)
}
