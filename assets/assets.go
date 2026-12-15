package assets

import (
	"bytes"
	"embed"
	"io"
	"path"
	"strings"

	"github.com/andybalholm/brotli"
)

//go:embed app-icon/apple-touch-icon.png app-icon/icon-48.png fonts/*.ttf.br icons/*.svg mascot/*.svg agents/*.svg skills/*.md media/*.mp4
var FS embed.FS

// Read returns the embedded bytes for a relative asset path such as
// "icons/note.fill.svg", "mascot/no-note.1.svg", "agents/codex.svg",
// or "skills/markdown.md".
func Read(rel string) ([]byte, error) {
	return FS.ReadFile(path.Clean(rel))
}

// ReadFont returns the uncompressed TrueType bytes for a bundled font path
// such as "fonts/JetBrainsMono-Regular.ttf" (stored Brotli-compressed as .br).
func ReadFont(rel string) ([]byte, error) {
	clean := path.Clean(rel)
	if !strings.HasSuffix(clean, ".br") {
		clean += ".br"
	}
	raw, err := FS.ReadFile(clean)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(brotli.NewReader(bytes.NewReader(raw)))
}

// ReadSkill returns the embedded Markdown text for a built-in AI skill.
func ReadSkill(name string) string {
	b, err := FS.ReadFile("skills/" + name)
	if err != nil {
		return ""
	}
	return string(b)
}
