package app

import (
	"strings"

	"block/internal/codepreview"
	"block/internal/editor"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

type mermaidView struct {
	buffer  *codeed.Buffer
	version uint64
	preview *editor.MermaidPreview
	message string
	title   string
}

func (s *TabSurface) renderMermaid(c *ui.Context) {
	s.applyPendingSaveResult()
	v := s.mermaid
	buf := s.ensureCodeState().Buffer
	snap := buf.Snapshot()
	if v.buffer != buf || v.version != snap.Version() {
		v.buffer, v.version = buf, snap.Version()
		if snap.Len() > codepreview.MaxMermaidSourceBytes {
			v.preview, v.message = nil, theme.Tr("Mermaid 内容过大，请查看原文。", "This Mermaid file is too large to preview.")
		} else {
			src := snap.Slice(0, snap.Len())
			v.preview, v.message = editor.NewMermaidPreview(src)
			v.title = mermaidTitle(codepreview.MermaidFrontMatter(src))
		}
	}
	if v.preview == nil {
		s.renderFilePreviewError(c, v.message)
		return
	}
	if v.title == "" {
		v.preview.Render(c)
		return
	}
	ui.Column(c).Fill().Background(theme.Ocean().Paper).Children(func() {
		ui.Text(c, v.title).FillWidth().TextAlign(ui.Center).FontSize(theme.FontBody*theme.Zoom()).FontWeight(theme.WeightTitle).TextColor(theme.Ocean().Text).SingleLine().Ellipsis("…").Padding(theme.Space12, theme.Space16)
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() { v.preview.Render(c) })
	})
}

// Only read a literal title. Never resolve aliases or merge configuration.
func mermaidTitle(meta string) string {
	if meta == "" {
		return ""
	}
	var doc yaml.Node
	loader, err := yaml.NewLoader(strings.NewReader(meta), yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(structureMaxDepth))))
	if err != nil || loader.Load(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return ""
	}
	nodes := doc.Content[0].Content
	for i := 0; i+1 < len(nodes); i += 2 {
		if nodes[i].Value == "title" && nodes[i+1].Kind == yaml.ScalarNode {
			return structureExcerpt(nodes[i+1].Value)
		}
	}
	return ""
}
