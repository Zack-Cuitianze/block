package editor

import (
	"strings"

	"block/internal/blockview"
	"block/internal/codepreview"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
)

func outlineTablePreview(t *model.TableData) outlinePreview {
	title := theme.Tr("表格", "Table")
	if t == nil || len(t.Rows) == 0 {
		return outlinePreview{detail: title}
	}
	rows, cols := len(t.Rows), len(t.Rows[0])
	var labels []string
	if !t.NoHeaderRow {
		rows--
		for _, cell := range t.Rows[0][:min(cols, 4)] {
			if v := outlineSpanText(cell.Spans); v != "" {
				labels = append(labels, v)
			}
		}
	}
	return outlineGridPreview(title, labels, rows, cols)
}

func outlineGridPreview(name string, header []string, rows, cols int) outlinePreview {
	info := outlineJoin(name, outlineCount(rows, "行数据", "row")+" × "+outlineCount(cols, "列", "column"))
	return outlinePreview{text: strings.Join(header, "　"), detail: info}
}

func (s *Session) outlineCodeKind(lang string) string {
	switch tag := codepreview.CanonicalLanguage(lang); tag {
	case "csv":
		return "CSV"
	case "mermaid":
		return theme.Tr("图表", "Diagram")
	case "mindmap":
		return theme.Tr("思维导图", "Mind map")
	case "latex":
		return theme.Tr("数学公式", "Formula")
	default:
		if _, ok := s.blockViews.renderers[tag]; ok {
			return theme.Tr("插件块", "Plugin block")
		}
		return theme.Tr("代码", "Code")
	}
}

func (s *Session) outlineCodePreview(b *model.Block, name string) outlinePreview {
	tag := codepreview.CanonicalLanguage(b.Language)
	src := strings.TrimSpace(b.Code)
	card := outlinePreview{detail: name}
	switch tag {
	case "csv":
		// CSV uses the first nonblank line as the header, just like the editor.
		line, _, _ := strings.Cut(src, "\n")
		if len(line) > 16<<10 {
			return card
		}
		header, _ := codepreview.ParseCSVLimited(line, 1)
		if len(header) > 0 {
			rows := 0
			for row := range strings.SplitSeq(src, "\n") {
				if strings.TrimSpace(row) != "" {
					rows++
				}
			}
			cols := len(header[0])
			labels := header[0][:min(cols, 4)]
			for i, label := range labels {
				labels[i] = outlinePlainText(label)
			}
			return outlineGridPreview(name, labels, rows-1, cols)
		}
	case "mindmap":
		return outlineMindMapPreview(src, name)
	case "mermaid":
		// Reuse an already parsed diagram. Never build its layout just to hover.
		if strings.HasPrefix(src, "sequenceDiagram") {
			return outlinePreview{detail: theme.Tr("Mermaid 时序图", "Mermaid sequence diagram")}
		}
		entry := s.codePreviewCache[b.ID]
		graph := entry.mmdGraph
		if entry.code != b.Code || entry.canon != tag {
			if len(src) > 16<<10 {
				return card
			}
			graph, _ = codepreview.ParseMermaidGraph(src)
		}
		if len(graph.Nodes) > 0 {
			card.detail = theme.Tr("流程图", "Flowchart")
			// Use a real connection, since declaration order need not match flow.
			if len(graph.Edges) > 0 {
				edge := graph.Edges[0]
				from, to := outlinePlainText(graph.Labels[edge.From]), outlinePlainText(graph.Labels[edge.To])
				if from != "" && to != "" && (edge.Arrow == codepreview.MermaidArrowForward || edge.Arrow == codepreview.MermaidArrowBoth) {
					arrow := " → "
					if edge.Arrow == codepreview.MermaidArrowBoth {
						arrow = " ↔ "
					}
					card.text = from + arrow + to
					return card
				}
			}
			var labels []string
			for _, id := range graph.Nodes[:min(3, len(graph.Nodes))] {
				if label := outlinePlainText(graph.Labels[id]); label != "" {
					labels = append(labels, label)
				}
			}
			card.text = strings.Join(labels, theme.Tr("、", ", "))
		}
	case "latex":
		if simpleOutlineFormula(src) {
			if text, err := codepreview.FormatMath(src); err == "" && !strings.Contains(text, "^") {
				card.text = text
			}
		}
	default:
		if r, ok := s.blockViews.renderers[tag]; ok {
			return s.outlinePluginPreview(r, tag, b.Code)
		}
		lang := languageDisplayLabel(tag)
		if lang != tag || tag == "plaintext" {
			card.detail = outlineJoin(lang, name)
		}
		card.detail = outlineJoin(card.detail, outlineCount(strings.Count(b.Code, "\n")+1, "行", "line"))
	}
	return card
}

// FormatMath replaces single-character powers. Never show x^23 as x²3.
func simpleOutlineFormula(src string) bool {
	if len(src) > 100 || strings.ContainsAny(src, "\r\n{}\\_$&") {
		return false
	}
	for i, r := range src {
		if r == '^' && i+2 < len(src) && !strings.ContainsRune(" +-*/=,;)", rune(src[i+2])) {
			return false
		}
	}
	return true
}

func outlineMindMapPreview(src, title string) outlinePreview {
	card := outlinePreview{detail: title}
	// Only parse a bounded prefix of complete lines, using the editor's
	// topic parser for links, tasks, indentation and positioned topics.
	const limit = 16 << 10
	if len(src) > limit {
		src = src[:max(0, strings.LastIndexByte(src[:limit], '\n'))]
	}
	if src == "" {
		return card
	}
	root := mindmap.FirstTopic(mindmap.ParseMarkdown(src))
	if root == nil {
		return card
	}
	card.detail = outlineJoin(title, outlinePlainText(root.Text))
	var labels []string
	for _, n := range root.Children[:min(3, len(root.Children))] {
		if text := outlinePlainText(n.Text); text != "" {
			labels = append(labels, text)
		}
	}
	card.text = strings.Join(labels, theme.Tr("、", ", "))
	if len(root.Children) > 3 {
		card.text += "…"
	}
	return card
}

// Consult only published, immutable preview data. A hover must not invoke a
// plugin, block on a pending renderer or fetch a remote card.
func (s *Session) outlinePluginPreview(r blockview.Renderer, tag, code string) outlinePreview {
	card := outlinePreview{detail: theme.Tr("插件块", "Plugin block")}
	if r.NativeTitle != "" {
		card.detail = outlinePlainText(r.NativeTitle)
	}
	if len(code) > blockview.MaxCode {
		return card
	}
	entry := s.blockViews.entries[r.ID+blockview.CodeKey(tag, code)]
	if entry == nil {
		return card
	}
	select {
	case <-entry.done:
	default:
		return card
	}
	v := entry.view
	if v == nil {
		return card
	}
	if v.Title != "" {
		card.detail = outlinePlainText(v.Title)
	}
	var total, done, fields int
	var next string
	var lines []string
	for _, row := range v.Rows {
		if row.Task {
			if lines == nil {
				lines = strings.Split(code, "\n")
			}
			if row.Line < 1 || row.Line > len(lines) {
				continue
			}
			mark := blockview.TaskPattern.FindStringSubmatchIndex(lines[row.Line-1])
			if mark == nil {
				continue
			}
			total++
			if lines[row.Line-1][mark[4]] != ' ' {
				done++
			} else if next == "" {
				next = outlinePlainText(row.Label)
			}
		} else {
			if row.ValueStart > 0 {
				fields++
			}
			if card.text == "" {
				card.text = outlineJoin(outlinePlainText(row.Label), outlinePlainText(row.Value))
			}
		}
	}
	if total > 0 {
		return outlineTaskPreview(card.detail, total, done, next)
	}
	if fields > 0 {
		card.detail = outlineJoin(card.detail, outlineCount(fields, "个字段", "field"))
	}
	return card
}
