package app

import (
	"block/internal/codepreview"
	"block/internal/editor"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

type mermaidView struct {
	buffer  *codeed.Buffer
	version uint64
	preview *editor.MermaidPreview
	message string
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
			v.preview, v.message = editor.NewMermaidPreview(snap.Slice(0, snap.Len()))
		}
	}
	if v.preview == nil {
		s.renderFilePreviewError(c, v.message)
		return
	}
	v.preview.Render(c)
}
