package plugins

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"block/internal/blockview"
	"block/internal/codepreview"
)

var blockLanguage = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

func reservedPreview(tag string) bool {
	lang := codepreview.CanonicalLanguage(tag)
	return lang != tag || lang == "mindmap" || lang == "plaintext" || codepreview.IsPreviewLanguage(lang) || strings.HasPrefix(lang, "yaml-frontmatter")
}

func (s *Supervisor) BlockRenderers() map[string]blockview.Renderer {
	if s == nil {
		return nil
	}
	var out map[string]blockview.Renderer
	for app, t := range s.activeBlockTypes {
		if out == nil {
			out = make(map[string]blockview.Renderer)
		}
		out[t.Language] = t.renderer(app, s.Locale())
	}
	if s.wasmEngine == nil {
		return out
	}
	for _, app := range s.providerContribs("decorators") {
		for _, d := range app.Manifest.Contributes.BlockDecorators {
			if d.BlockKind != "code" || out[d.Language].Render != nil {
				continue
			}
			if out == nil {
				out = make(map[string]blockview.Renderer)
			}
			id := app.Manifest.ID + "/" + app.Manifest.Version + "/" + d.Renderer + "/" + app.InstalledAt.String()
			out[d.Language] = blockview.Renderer{ID: id, Render: func(ctx context.Context, code string) *blockview.View {
				if len(code) > blockview.MaxCode {
					return nil
				}
				input, _ := json.Marshal(map[string]string{"code": code, "language": d.Language})
				raw, err := s.wasmEngine.RenderBlock(ctx, app.InstallDir, d.Renderer, input)
				if err != nil {
					return nil
				}
				return blockview.PluginView(raw, code)
			}}
		}
	}
	return out
}
