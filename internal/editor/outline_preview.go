package editor

import (
	"cmp"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"block/internal/model"
	"block/internal/theme"
)

// The outline index only needs headings. Build cards on demand, and reuse
// them when the pointer sweeps back across the same headings.
type outlinePreview struct {
	text, detail string
}

type outlinePreviewCache struct {
	revision uint64
	language model.LanguageMode
	cards    map[model.BlockID]outlinePreview
}

func (s *Session) outlinePreviewFor(item model.OutlineItem) outlinePreview {
	cache := &s.outlinePreviews
	lang := theme.Language()
	if cache.revision != s.docRev || cache.language != lang || cache.cards == nil {
		*cache = outlinePreviewCache{revision: s.docRev, language: lang, cards: make(map[model.BlockID]outlinePreview)}
	}
	if card, ok := cache.cards[item.BlockID]; ok {
		return card
	}
	card := s.outlinePreviewAfter(item.BlockIndex)
	if len(cache.cards) >= theme.OutlineMaxTicks {
		clear(cache.cards)
	}
	cache.cards[item.BlockID] = card
	return card
}

// A section ends even at an empty heading, which isn't in the outline index.
// Keep one readable passage, plus counts in order of first appearance. Only
// a single kind of content needs a more detailed preview.
type outlineSection struct {
	paragraph outlinePreview
	groups    []outlineGroup
	first     *model.Block
	labels    []string
	done      int
	next      string
}

type outlineGroup struct {
	name  string
	count int
}

func (a *outlineSection) add(name string, b *model.Block) {
	if a.first == nil {
		a.first = b
	}
	for i := range a.groups {
		if a.groups[i].name == name {
			a.groups[i].count++
			return
		}
	}
	a.groups = append(a.groups, outlineGroup{name: name, count: 1})
}

func (a *outlineSection) addLabel(label string) {
	if len(a.labels) < 3 && label != "" {
		a.labels = append(a.labels, label)
	}
}

func (s *Session) outlinePreviewAfter(heading int) outlinePreview {
	var a outlineSection
	var numbers model.NumberedListMarkers
	for i := heading + 1; i < len(s.doc.Blocks); i++ {
		b := &s.doc.Blocks[i]
		if b.Kind.IsHeading() {
			break
		}
		switch b.Kind {
		case model.BlockDivider:
			continue
		case model.BlockParagraph, model.BlockQuote, model.BlockCallout:
			if b.FootnoteDefinition() != "" {
				continue
			}
			if b.Kind == model.BlockParagraph && len(b.Spans) == 1 && b.Spans[0].Link != "" {
				if name, label := outlineFileLabel(b.Spans[0]); name != "" {
					a.add(name, b)
					a.addLabel(label)
					continue
				}
			}
			if a.paragraph.text == "" {
				a.paragraph.text = outlineSpanText(b.Spans)
				if a.paragraph.text != "" && b.Kind == model.BlockCallout {
					a.paragraph.detail = calloutLabel(b.Callout)
				}
			}
		case model.BlockBullet, model.BlockNumbered:
			a.add(theme.Tr("列表", "List"), b)
			if len(a.labels) < 3 && b.Indent <= a.first.Indent {
				text := outlineSpanText(b.Spans)
				if n := numbers.Next(b); n > 0 && text != "" {
					text = fmt.Sprintf("%d. %s", n, text)
				}
				a.addLabel(text)
			}
		case model.BlockTodo:
			a.add(theme.Tr("待办", "Tasks"), b)
			if b.Checked {
				a.done++
			} else if a.next == "" {
				a.next = outlineSpanText(b.Spans)
			}
		case model.BlockImage:
			name := theme.Tr("图片", "Images")
			if IsSupportedVideoPath(b.ImageSrc) {
				name = theme.Tr("视频", "Videos")
			}
			a.add(name, b)
			if len(a.labels) < 3 {
				a.addLabel(outlinePlainText(cmp.Or(strings.TrimSpace(b.ImageAlt), b.ImageTitle)))
			}
		case model.BlockTable:
			a.add(theme.Tr("表格", "Table"), b)
		case model.BlockRawHTML:
			src := strings.TrimSpace(b.Code)
			if src == "" || strings.HasPrefix(src, "<!--") {
				continue
			}
			if len(src) >= 6 && strings.EqualFold(src[:6], "<table") {
				a.add(theme.Tr("HTML 表格", "HTML table"), b)
			} else {
				a.add("HTML", b)
			}
		case model.BlockCode:
			if strings.TrimSpace(b.Code) != "" && !isFrontmatterBlock(i, b) {
				a.add(s.outlineCodeKind(b.Language), b)
			}
		}
	}
	out := a.paragraph
	switch len(a.groups) {
	case 0:
		return out
	case 1:
		g := a.groups[0]
		summary := s.outlineGroupPreview(&a, g)
		if out.text == "" {
			return summary
		}
		out.detail = outlineJoin(out.detail, summary.detail)
	default:
		// With no prose the counts can wrap across all three lines. Otherwise
		// keep them on one line, leaving the first two lines for the passage.
		parts := make([]string, 0, len(a.groups)+1)
		if out.detail != "" {
			parts = append(parts, out.detail)
		}
		for i, g := range a.groups {
			if i == 3 && out.text != "" {
				parts = append(parts, fmt.Sprintf(theme.Tr("另 %d 类", "+%d"), len(a.groups)-i))
				break
			}
			parts = append(parts, fmt.Sprintf("%s %d", g.name, g.count))
		}
		if out.text == "" {
			return outlinePreview{text: strings.Join(parts, "　")}
		}
		out.detail = strings.Join(parts, "　")
	}
	return out
}

func (s *Session) outlineGroupPreview(a *outlineSection, g outlineGroup) outlinePreview {
	b := a.first
	card := outlinePreview{detail: g.name}
	if g.count > 1 {
		card.detail = fmt.Sprintf("%s %d", g.name, g.count)
	}
	switch b.Kind {
	case model.BlockCode:
		if g.count == 1 {
			return s.outlineCodePreview(b, g.name)
		}
	case model.BlockTable:
		if g.count == 1 {
			return outlineTablePreview(b.Table)
		}
	case model.BlockTodo:
		return outlineTaskPreview(g.name, g.count, a.done, a.next)
	case model.BlockBullet, model.BlockNumbered:
		card.detail = outlineJoin(g.name, outlineCount(g.count, "项", "item"))
	case model.BlockImage:
		if IsSupportedVideoPath(b.ImageSrc) {
			card.detail = outlineCount(g.count, "段视频", "video")
		} else {
			card.detail = outlineCount(g.count, "张图片", "image")
		}
	case model.BlockParagraph:
		if g.count == 1 && a.paragraph.text != "" && len(a.labels) > 0 {
			card.detail = outlineJoin(g.name, a.labels[0])
			return card
		}
	}
	card.text = strings.Join(a.labels, theme.Tr("、", ", "))
	if g.count > len(a.labels) && len(a.labels) == 3 {
		card.text += "…"
	}
	return card
}

func outlineTaskPreview(title string, total, done int, next string) outlinePreview {
	card := outlinePreview{detail: fmt.Sprintf(theme.Tr("%s　已完成 %d/%d", "%s　%d/%d done"), title, done, total)}
	if next != "" {
		card.text = outlineJoin(theme.Tr("下一项", "Next"), next)
	}
	return card
}

func outlineJoin(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "　" + b
}

func outlineCount(n int, zh, en string) string {
	if n != 1 {
		en += "s"
	}
	return fmt.Sprintf("%d %s", n, theme.Tr(zh, en))
}

// Use the link's label without opening the attachment or its embedded viewer.
func outlineFileLabel(sp model.Span) (string, string) {
	link := strings.TrimSpace(sp.Link)
	if strings.HasPrefix(link, "#") || strings.HasPrefix(link, inlinePathLinkPrefix) {
		return "", ""
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", ""
	}
	if (u.Scheme != "" && u.Scheme != "file" && !isWindowsDrivePath(link)) || u.Host != "" {
		if sp.Text == link && u.Hostname() != "" {
			return theme.Tr("网页链接", "Web link"), u.Hostname()
		}
		return "", ""
	}
	file := clipboardFilename(link)
	ext := strings.ToLower(filepath.Ext(file))
	switch ext {
	case "", ".md", ".markdown":
		return "", ""
	}
	name := theme.Tr("附件", "Attachment")
	switch ext {
	case ".html", ".htm":
		name = theme.Tr("HTML 文件", "HTML file")
	case ".pdf":
		name = theme.Tr("PDF 文件", "PDF file")
	}
	label := outlinePlainText(cmp.Or(clipboardLabel(strings.TrimSpace(sp.Text), link), file))
	return name, label
}

// Don't materialize whole paragraphs or very wide table cells just to show
// three lines. Truncate on a UTF-8 boundary before normalizing whitespace.
func outlineSpanText(spans []model.Span) string {
	if len(spans) == 1 {
		return outlinePlainText(spans[0].Text)
	}
	var out strings.Builder
	for _, sp := range spans {
		part, cut := truncatePreviewRunes(sp.Text, 512)
		out.WriteString(part)
		if cut || out.Len() >= 4*180 {
			break
		}
	}
	return outlinePlainText(out.String())
}

func outlinePlainText(src string) string {
	src = strings.TrimSpace(src)
	for strings.HasPrefix(src, "<!--") {
		_, rest, _ := strings.Cut(src, "-->")
		src = strings.TrimSpace(rest)
	}
	src, _ = truncatePreviewRunes(src, 512)
	for {
		before, tail, found := strings.Cut(src, "<!--")
		if !found {
			break
		}
		_, after, _ := strings.Cut(tail, "-->")
		src = before + after
	}
	text, _ := truncatePreviewRunes(strings.Join(strings.Fields(src), " "), 180)
	return text
}
