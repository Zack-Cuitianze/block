package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// Tiny nested values can need much more index space than plain strings.
// Decline the entire preview on overflow, never expose a partial document.
const (
	structureMaxNodes = 250_000
	structureMaxDepth = 512
)

type structureView struct {
	format   string
	buffer   *codeed.Buffer
	version  uint64
	pending  <-chan *structureTree
	tree     *structureTree
	previous *structureTree
}

func newStructureView(path string) *structureView {
	switch ext := strings.ToLower(filepath.Ext(path)); ext {
	case ".yml":
		return &structureView{format: "YAML"}
	case ".json", ".jsonl", ".ndjson", ".xml", ".yaml", ".toml", ".jsonc", ".json5":
		return &structureView{format: strings.ToUpper(ext[1:])}
	}
	return nil
}

type structureNode struct {
	name       string
	start, end int
	children   []int
	array      bool
}

type structureTree struct {
	text     string
	nodes    []structureNode
	roots    []int
	outline  ui.OutlineState[int]
	selected int
	badLine  int
	tooLarge bool
}

func (s *TabSurface) structureSnapshot() *structureTree {
	v := s.structureView
	buf := s.ensureCodeState().Buffer
	snap := buf.Snapshot()
	if buf != v.buffer || snap.Version() != v.version {
		if v.buffer != buf {
			v.previous = nil
		} else if v.tree != nil && len(v.tree.roots) > 0 {
			v.previous = v.tree
		}
		v.buffer, v.version, v.tree, v.pending = buf, snap.Version(), nil, nil
		format := v.format
		parse := func() *structureTree {
			text := snap.Slice(0, snap.Len())
			switch format {
			case "YAML", "TOML", "JSONC", "JSON5":
				return parseConfigTree(text, format)
			case "XML":
				return parseXMLTree(text)
			}
			return parseJSONTree(text, format != "JSON")
		}
		switch {
		case int64(snap.Len()) > files.PreviewLimit:
			v.tree = &structureTree{tooLarge: true}
		case snap.Len() > files.HighlightLimit && s.OnRedraw != nil:
			// An obsolete parse only writes to its own buffered channel.
			done, redraw := make(chan *structureTree, 1), s.OnRedraw
			v.pending = done
			go func() { done <- parse(); redraw() }()
		default:
			v.tree = parse()
		}
	}
	if v.pending != nil {
		select {
		case v.tree = <-v.pending:
			v.pending = nil
		default:
			return nil
		}
	}
	t := v.tree
	if t.outline.Generation == 0 {
		t.selected = -1
		if v.previous != nil && len(t.roots) > 0 {
			t.restoreOutline(v.previous)
			v.previous = nil
		} else if len(t.roots) == 1 || v.format == "XML" {
			for _, id := range t.roots {
				if len(t.nodes[id].children) > 0 {
					t.outline.Open.Add(id)
				}
			}
		}
		t.outline.List.Selected = &t.selected
		t.outline.Generation = 1
	}
	return t
}

// Node IDs are local to a parse. Match each sibling by name and occurrence
// under the same parent, including array indices and repeated XML elements.
func (t *structureTree) restoreOutline(old *structureTree) {
	selected := -1
	if old.selection() != nil {
		selected = old.outline.Item(old.selected)
	}
	row := 0
	var walk func([]int, []int, bool)
	walk = func(before, after []int, visible bool) {
		var byName map[string][]int
		for i, id := range after {
			n := &t.nodes[id]
			prev := -1
			if byName == nil && i < len(before) && old.nodes[before[i]].name == n.name {
				prev = before[i]
			} else if i < len(before) || byName != nil {
				if byName == nil {
					byName = make(map[string][]int)
					for _, k := range before[i:] {
						name := old.nodes[k].name
						byName[name] = append(byName[name], k)
					}
				}
				if matches := byName[n.name]; len(matches) > 0 {
					prev, byName[n.name] = matches[0], matches[1:]
				}
			}
			if visible {
				if prev >= 0 && prev == selected {
					t.selected = row
				}
				row++
			}
			if prev >= 0 && len(n.children) > 0 {
				open := old.outline.Open.Has(prev)
				if open {
					t.outline.Open.Add(id)
				}
				walk(old.nodes[prev].children, n.children, visible && open)
			}
		}
	}
	walk(old.roots, t.roots, true)
	if t.selected >= 0 {
		t.outline.List.ScrollIntoView(t.selected)
	}
}

func (t *structureTree) selection() *structureNode {
	if t.selected < 0 || t.selected >= t.outline.Rows() {
		return nil
	}
	return &t.nodes[t.outline.Item(t.selected)]
}

func (s *TabSurface) revealStructure(c *ui.Context, n *structureNode) {
	// Place the caret at the start, even on very large nested objects.
	s.code.Select(n.end, n.start)
	s.selectFileSource(c, true)
}

func (s *TabSurface) renderStructure(c *ui.Context) {
	s.applyPendingSaveResult()
	pal := theme.Ocean()
	t := s.structureSnapshot()
	format := s.structureView.format
	if t == nil {
		ui.Box(c).Fill().Center().Children(func() { bui.SparkleLoader(c, theme.IconRow, pal.TextSecondary, pal.Accent) })
		return
	}
	if len(t.roots) == 0 {
		msg := theme.Tr("文件内容为空", "The file is empty.")
		if strings.TrimSpace(strings.TrimPrefix(t.text, "\ufeff")) != "" {
			msg = theme.Tr("文件中没有可显示的结构。", "No structured values to show.")
		}
		if t.tooLarge {
			msg = theme.Tr("文件大小或嵌套结构超出预览范围。", "The document exceeds the structure preview limits.")
		}
		if t.badLine > 0 {
			msg = fmt.Sprintf(theme.Tr("%s 第 %d 行附近格式有误。", "Invalid %s near line %d."), format, t.badLine)
		}
		s.renderFilePreviewError(c, msg)
		return
	}
	stage := ui.Column(c.Key("structure:" + s.Path)).Fill().MinWidth(0).Clip().Background(pal.Paper)
	stage.Children(func() {
		width, z := stage.LayoutBounds().W, theme.Zoom()
		t.outline.List.RowHeight = theme.HeightCompact * z
		t.outline.Prefix = func(r ui.OutlineRow) {
			// Cap the indent so even a deeply nested key has space on screen.
			x := min(float32(r.Depth)*theme.Space16*z, max(0, width/3))
			arrow := r.Arrow().Margin(0, 0, 0, x+theme.Space4).Size(theme.HeightMicro*z, t.outline.List.RowHeight).Center()
			if r.Branch {
				glyph := icons.ChevronRight
				if r.Open {
					glyph = icons.ChevronDown
				}
				arrow.Cursor(ui.CursorPointer).Children(func() { icons.Duo(c, glyph, theme.IconInline*z, false) })
			}
		}
		tree := ui.Outline(c.Key("structure-tree"), &t.outline, t.roots, func(id int) []int { return t.nodes[id].children }, func(id int) {
			t.renderRow(c, id, width, z, format == "XML")
		}).FillWidth().Grow(1).MinHeight(0).MinWidth(0).Label(format + theme.Tr(" 结构", " structure"))
		t.outline.Prefix = nil
		bui.AutoHideScrollbars(c, tree)
		bui.Probe(tree, "structure-tree")
		if s.focusPending && s.shortcutsAllowed {
			s.focusPending = false
			tree.Focus()
		}
		svc := c.Services()
		tree.HandleInput(func(ev ui.InputEvent) bool {
			if filePreviewCopy(ev) {
				if n := t.selection(); n != nil {
					svc.WriteClipboard(t.text[n.start:n.end])
					return true
				}
			}
			return false
		})
		n := t.selection()
		if tree.Submitted() && n != nil {
			id := t.outline.Item(t.selected)
			switch {
			case len(n.children) == 0:
				s.revealStructure(c, n)
			case t.outline.Open.Has(id):
				t.outline.Open.Remove(id)
			default:
				t.outline.Open.Add(id)
			}
			c.Invalidate()
		}
		bui.Divider(c)
		ui.Row(c).FillWidth().Height(theme.HeightControl + theme.Space4).Shrink(0).PaddingX(theme.Space8).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
			if bui.IconButton(c, icons.UnfoldAll, bui.IconButtonOptions{ID: "structure-expand", Tooltip: theme.Tr("全部展开", "Expand all")}).KeepFocus().Clicked() {
				for i, node := range t.nodes {
					if len(node.children) > 0 {
						t.outline.Open.Add(i)
					}
				}
				c.Invalidate()
			}
			if bui.IconButton(c, icons.FoldAll, bui.IconButtonOptions{ID: "structure-collapse", Tooltip: theme.Tr("全部折叠", "Collapse all")}).KeepFocus().Clicked() {
				t.outline.Open.Clear()
				c.Invalidate()
			}
			ui.Box(c).Grow(1)
			if bui.IconButton(c, icons.Copy, bui.IconButtonOptions{ID: "structure-copy", Tooltip: theme.Tr("复制完整片段", "Copy fragment"), Disabled: n == nil}).KeepFocus().Clicked() && n != nil {
				svc.WriteClipboard(t.text[n.start:n.end])
			}
			if bui.IconButton(c, icons.Source, bui.IconButtonOptions{ID: "structure-reveal", Tooltip: theme.Tr("在原文中定位", "Reveal in source"), Disabled: n == nil}).Clicked() && n != nil {
				s.revealStructure(c, n)
			}
		})
	})
}

// Keep full values out of one-line layout. Reveal and copy use the original
// range, including the quotes of strings and the whitespace of a subtree.
func structureExcerpt(s string) string {
	if len(s) > 512 {
		end := 512
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		s = s[:end] + "…"
	}
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\t", " ")
}

func (t *structureTree) renderRow(c *ui.Context, id int, width, z float32, xml bool) {
	n := t.nodes[id]
	pal := theme.Ocean()
	raw := t.text[n.start:n.end]
	ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).PaddingX(theme.Space4).Gap(theme.Space8).Children(func() {
		key := structureExcerpt(n.name)
		if strings.TrimSpace(key) == "" {
			key = strconv.Quote(key)
		}
		ui.Text(c, key).FontWeight(theme.WeightControl).FontSize(theme.FontBody * z).SingleLine().Ellipsis("…").MaxWidth(max(theme.Space24, width/3)).TextColor(pal.Text)
		if count := len(n.children); count > 0 {
			label := strconv.Itoa(count)
			if !xml {
				if n.array {
					label = "[" + label + "]"
				} else {
					label = "{" + label + "}"
				}
			}
			bui.MetaBadge(c, label)
			if t.outline.Open.Has(id) {
				if !xml {
					return
				}
				// Keep attributes visible when the children replace the XML excerpt.
				raw = t.text[n.start:t.nodes[n.children[0]].start]
			}
		}
		color := pal.TextSecondary
		if !xml && len(raw) > 0 && raw[0] != '{' && raw[0] != '[' && raw[0] != '"' {
			color = pal.Accent
		}
		ui.Text(c, structureExcerpt(raw)).FontSize(theme.FontBody * z).SingleLine().Ellipsis("…").MinWidth(0).TextColor(color)
	})
}
