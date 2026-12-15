package assets

import (
	"bytes"
	"embed"
	"io"
	"path"
	"strings"

	"github.com/andybalholm/brotli"
)

//go:embed app-icon/apple-touch-icon.png app-icon/cat-mark.png app-icon/cat-mark-dark.png fonts/*.ttf.br icons/*.svg mascot/*.svg agents/*.svg skills/*.md skills/to-block media/*.mp4
var FS embed.FS

// The tray must work even when the titlebar artwork changes. Bind the icon
// directly so a missing file fails the build instead of disabling the tray.
//
//go:embed app-icon/icon-48.png
var appIcon48 string

// AppIcon48PNG returns the application icon for the tray and titlebar.
func AppIcon48PNG() []byte { return []byte(appIcon48) }

// Read returns the embedded bytes for a relative asset path such as
// "icons/note.fill.svg", "mascot/no-note.1.svg", "agents/codex.svg",
// or "skills/to-block/markdown.md".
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
