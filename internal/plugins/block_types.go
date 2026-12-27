package plugins

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"block/internal/blockview"
	codeed "github.com/egoist/mygo/ui/editor"
)

// BlockTypeContrib binds a portable Markdown fence to an insertion template
// and host-rendered controls. Rendering never evaluates the note or plugin.
type BlockTypeContrib struct {
	ID       string        `json:"id"`
	Language string        `json:"language"`
	Title    LocalizedText `json:"title"`
	Template LocalizedText `json:"template,omitempty"`
	Style    string        `json:"style,omitempty"`
	Icon     *DuoIconSpec  `json:"icon,omitempty"`
	Order    int           `json:"order,omitempty"`
	Keywords []string      `json:"keywords,omitempty"`
}

func (t BlockTypeContrib) validate(used map[string]bool, checkText func(string, LocalizedText) error) error {
	if !blockLanguage.MatchString(t.Language) || used[t.Language] || reservedPreview(t.Language) ||
		t.Language == "markdown" || codeed.LanguageNamed(t.Language) != nil || builtinLanguages().byTag[t.Language] != nil {
		return fmt.Errorf("contributes.block_types %q needs a unique, non-reserved lowercase language", t.ID)
	}
	switch t.Style {
	case "", "card", "checklist", "fields":
	default:
		return fmt.Errorf("contributes.block_types %q style must be card, checklist or fields", t.ID)
	}
	if err := checkText("contributes.block_types.title", t.Title); err != nil {
		return err
	}
	if !t.Template.IsEmpty() {
		if err := checkText("contributes.block_types.template", t.Template); err != nil {
			return err
		}
	}
	for _, locale := range []string{"zh", "en"} {
		title, code := t.Title.Resolve(locale), t.initialText(locale)
		if len(title) > 512 || strings.ContainsAny(title, "\r\n\x00") {
			return fmt.Errorf("contributes.block_types %q needs a single-line title of at most 512 bytes", t.ID)
		}
		if strings.ContainsAny(code, "\r\x00") || t.view(title, code) == nil {
			return fmt.Errorf("contributes.block_types %q template exceeds preview limits or contains invalid characters", t.ID)
		}
	}
	if t.Icon != nil {
		if err := validateContribIcon("contributes.block_types.icon", *t.Icon); err != nil {
			return err
		}
	}
	return (MenuContrib{ID: t.ID, Order: t.Order, Keywords: t.Keywords}).validateSlashOptions("block_types")
}

// Resolve localized content without trimming indentation or final newlines.
func (t BlockTypeContrib) initialText(locale string) string {
	code := t.Template.Zh
	if code == "" || (strings.HasPrefix(strings.ToLower(locale), "en") && t.Template.En != "") {
		code = t.Template.En
	}
	return strings.ReplaceAll(code, "\r\n", "\n")
}

// The slash menu and the renderer must pick the same provider for a language.
func (s *Supervisor) activeBlockTypes(yield func(*InstalledApp, BlockTypeContrib) bool) {
	seen := make(map[string]bool)
	for _, a := range s.providerContribs("block_types") {
		for _, t := range a.Manifest.Contributes.BlockTypes {
			if !seen[t.Language] {
				seen[t.Language] = true
				if !yield(&a, t) {
					return
				}
			}
		}
	}
}

func (t BlockTypeContrib) renderer(app *InstalledApp, locale string) blockview.Renderer {
	title := t.Title.Resolve(locale)
	return blockview.Renderer{
		ID:          app.Manifest.ID + "/block/" + t.ID + "/" + t.Style + "/" + title,
		NativeTitle: title,
		Render:      func(_ context.Context, code string) *blockview.View { return t.view(title, code) },
	}
}

func (t BlockTypeContrib) view(title, code string) *blockview.View {
	if len(code) > blockview.MaxCode || strings.Count(code, "\n") >= 256 {
		return nil
	}
	view := &blockview.View{Title: title}
	for line := range strings.SplitSeq(code, "\n") {
		row := blockview.Row{Label: line, Line: len(view.Rows) + 1}
		switch t.Style {
		case "checklist":
			if mark := blockview.TaskPattern.FindStringIndex(line); mark != nil {
				row.Task = true
				row.Label = strings.TrimSpace(line[mark[1]:])
			}
		case "fields":
			if sep := strings.IndexAny(line, ":："); sep > 0 && strings.TrimSpace(line[:sep]) != "" {
				row.Label = strings.TrimSpace(line[:sep])
				_, size := utf8.DecodeRuneInString(line[sep:])
				row.Value = strings.TrimLeft(line[sep+size:], " \t")
				row.ValueStart = len(line) - len(row.Value)
			}
		}
		view.Rows = append(view.Rows, row)
	}
	return blockview.ValidatePluginView(view, code)
}
