package editorkit

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"block/internal/editor"
	"block/internal/icons"
	"block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const editorkitSkinOwner = "editorkit"

// Appearance configures the editor's color mode, UI language, and optional accent/paper colors.
type Appearance struct {
	Dark   bool
	Lang   string // "zh" or "en"
	Accent string // optional "#rrggbb"; empty = Block default
	Paper  string // optional editor paper background "#rrggbb"; empty = default
}

var (
	appearanceMu      sync.Mutex
	appearanceApplied bool
	lastAppearance    Appearance
	sessionSeq        atomic.Uint64
)

// SetAppearance applies dark mode, language, and optional accent/paper overrides
// to the embedded editor's internal theme. It is idempotent and safe to call every frame.
func SetAppearance(a Appearance) {
	norm := Appearance{
		Dark:   a.Dark,
		Lang:   normalizeLang(a.Lang),
		Accent: strings.TrimSpace(a.Accent),
		Paper:  strings.TrimSpace(a.Paper),
	}

	appearanceMu.Lock()
	defer appearanceMu.Unlock()
	if appearanceApplied && lastAppearance == norm {
		return
	}

	theme.SetDark(norm.Dark)
	if norm.Lang == "en" {
		theme.SetLanguage(model.LangEn)
	} else {
		theme.SetLanguage(model.LangZh)
	}

	overrides := make(map[string]string)
	if norm.Accent != "" {
		if _, err := theme.ParseHexColor(norm.Accent); err == nil {
			overrides["Accent"] = norm.Accent
			overrides["AccentHover"] = norm.Accent
			overrides["Link"] = norm.Accent
			overrides["OutlineBarLit"] = norm.Accent
			overrides["FindRing"] = norm.Accent
			overrides["TodoRingHover"] = norm.Accent
			overrides["IconDetail"] = norm.Accent
			overrides["IconLitDetail"] = norm.Accent
		}
	}
	if norm.Paper != "" {
		if _, err := theme.ParseHexColor(norm.Paper); err == nil {
			overrides["Paper"] = norm.Paper
		}
	}

	if len(overrides) == 0 {
		theme.ClearActiveSkin(editorkitSkinOwner)
	} else {
		theme.SetActiveSkin(editorkitSkinOwner, &theme.ThemeSkinSpec{
			ID:    editorkitSkinOwner,
			Light: overrides,
			Dark:  overrides,
		})
	}

	lastAppearance = norm
	appearanceApplied = true
}

func normalizeLang(lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en") {
		return "en"
	}
	return "zh"
}

// EnsureFonts registers the bundled editor fonts (such as JetBrains Mono) on demand.
// Calling it multiple times is safe and cheap.
func EnsureFonts() {
	theme.EnsureBuiltinCodeFonts()
}

// BookmarkHit represents a bookmark candidate returned by Options.SearchBookmarks.
type BookmarkHit struct {
	ID    string
	Title string
	URL   string
}

// Options configures a newly created embedded editor Session.
type Options struct {
	OnRedraw        func()                                      // required: request host window redraw
	SearchBookmarks func(query string, limit int) []BookmarkHit // optional; enables "Insert Bookmark" in "/" menu
	OpenURL         func(url string)                            // optional; handles link clicks (nil = system default)
	Placeholder     string                                      // optional; empty-document placeholder text
}

// Session manages an embedded Block Markdown editor instance.
// Calling any method on a nil or closed Session is safe and returns the zero value.
type Session struct {
	id     uint64
	sess   *editor.Session
	closed bool
}

// Editor returns the underlying editor for in-module hosts that supply collaboration services.
func (s *Session) Editor() *editor.Session {
	if s == nil || s.closed {
		return nil
	}
	return s.sess
}

// New creates a new embedded editor Session initialized with the given Markdown text.
func New(md string, opts Options) *Session {
	codec := markdown.NewCodec()
	doc := codec.Parse(md)
	host := &embedHost{onRedraw: opts.OnRedraw}
	inner := editor.NewSession("", doc, codec, host)
	inner.SetAIEnabled(false)
	inner.SetAnnotationsEnabled(false)
	// The host already draws its own top bar above the editor.
	inner.SetCanvasTopPad(24)
	if opts.Placeholder != "" {
		inner.SetPlaceholder(opts.Placeholder)
	}
	if opts.OpenURL != nil {
		inner.OnOpenURL = opts.OpenURL
	}
	if opts.SearchBookmarks != nil {
		searchFn := opts.SearchBookmarks
		inner.SlashExtensions = func() []editor.SlashExtension {
			return []editor.SlashExtension{
				{
					ID:       "insert-bookmark",
					Label:    theme.Tr("插入书签", "Insert Bookmark"),
					Keywords: "bookmark link url shuqian lianjie wangzhi 书签 链接 网址",
					Hint:     "[]()",
					Icon:     icons.LinkOpen,
					OnChoose: func(blockIdx int, triggerRect ui.Rect) {
						inner.OpenSearchPicker(editor.SearchPickerSpec{
							BlockIdx:    blockIdx,
							TriggerRect: triggerRect,
							Placeholder: theme.Tr("搜索书签…", "Search bookmarks…"),
							EmptyText:   theme.Tr("没有匹配的书签", "No matching bookmarks"),
							Limit:       20,
							Search: func(query string, limit int) []editor.SearchPickerItem {
								hits := searchFn(query, limit)
								items := make([]editor.SearchPickerItem, 0, len(hits))
								for _, h := range hits {
									if strings.TrimSpace(h.URL) == "" {
										continue
									}
									items = append(items, editor.SearchPickerItem{
										ID:       h.ID,
										Title:    h.Title,
										Subtitle: h.URL,
									})
								}
								return items
							},
							OnSelect: func(item editor.SearchPickerItem) {
								inner.InsertLinkInBlock(blockIdx, item.Title, item.Subtitle)
							},
						})
					},
				},
			}
		}
	}
	return &Session{
		id:   sessionSeq.Add(1),
		sess: inner,
	}
}

// Render draws the full block editor (including internal scrolling and overlays)
// inside the width × height region provided by the host.
func (s *Session) Render(c *ui.Context, width, height float32) {
	if s == nil || s.closed || s.sess == nil || c == nil {
		return
	}
	theme.WithSurface("paper", func() {
		pal := theme.Ocean()
		paperTheme := pal.ToUITheme("")
		paperTheme.ScrollbarStyle = appUi.StandardScrollbarStyle(pal)
		c.SetMenuPresentation(ui.PopoverMenus)

		container := ui.Box(c.Key(fmt.Sprintf("editorkit-session-%d", s.id))).Clip()
		if width > 0 {
			container.Width(width)
		} else {
			container.FillWidth()
		}
		if height > 0 {
			container.Height(height)
		} else {
			container.FillHeight()
		}
		container.Children(func() {
			ui.Themed(c, &paperTheme).Fill().Background(pal.Paper).Clip().Children(func() {
				s.sess.SetMinCanvasHeight(max(height, 0))
				s.sess.Render(c, width, s.sess.IsCollabReadOnly())
			})
		})
	})
}

// Preview is a read-only rendering of Markdown that looks exactly like the editor.
// It has no scroll of its own: the host places it inside its own scroll view.
type Preview struct {
	id   uint64
	sess *editor.Session
}

// NewPreview parses md into a read-only preview. openURL handles link clicks (nil = ignore).
func NewPreview(md string, openURL func(url string)) *Preview {
	codec := markdown.NewCodec()
	inner := editor.NewReadOnlyPreview(codec.Parse(md), codec, nil)
	inner.SetAIEnabled(false)
	inner.SetAnnotationsEnabled(false)
	inner.SetFlushRows(true)
	if openURL != nil {
		inner.OnOpenURL = openURL
	}
	return &Preview{id: sessionSeq.Add(1), sess: inner}
}

// Render draws the preview at width, growing to its content height.
func (p *Preview) Render(c *ui.Context, width float32) {
	if p == nil || p.sess == nil || c == nil {
		return
	}
	theme.WithSurface("paper", func() {
		pal := theme.Ocean()
		paperTheme := pal.ToUITheme("")
		// 不铺纸面底色，文字直接落在宿主的浮层上。
		paperTheme.Background = ui.Transparent
		ui.Column(c.Key(fmt.Sprintf("editorkit-preview-%d", p.id))).FillWidth().MinWidth(0).Children(func() {
			ui.Themed(c, &paperTheme).FillWidth().MinWidth(0).Children(func() {
				p.sess.Render(c, width, true)
			})
		})
	})
}

// Markdown serializes the current document to Markdown text.
func (s *Session) Markdown() string {
	if s == nil || s.closed || s.sess == nil {
		return ""
	}
	return s.sess.Markdown()
}

// Dirty reports whether the document has unsaved edits.
func (s *Session) Dirty() bool {
	if s == nil || s.closed || s.sess == nil {
		return false
	}
	return s.sess.Dirty()
}

// Revision returns the monotonic document revision counter.
func (s *Session) Revision() uint64 {
	if s == nil || s.closed || s.sess == nil {
		return 0
	}
	return s.sess.DocRev()
}

// MarkSaved clears the dirty flag only if the document revision has not changed since rev.
func (s *Session) MarkSaved(rev uint64, md string) {
	if s == nil || s.closed || s.sess == nil {
		return
	}
	s.sess.MarkSavedIfUnchanged(rev, md)
}

// Focus moves keyboard focus into the editor (at the last caret position, or the end of the document).
func (s *Session) Focus() {
	if s == nil || s.closed || s.sess == nil {
		return
	}
	s.sess.FocusEndOrLast()
}

// FocusStart moves keyboard focus to the start of the document and resets scroll to the top.
func (s *Session) FocusStart() {
	if s == nil || s.closed || s.sess == nil {
		return
	}
	s.sess.FocusStart()
}

// HasFocus reports whether the editor or any of its floating overlay inputs currently holds keyboard focus.
func (s *Session) HasFocus(c *ui.Context) bool {
	if s == nil || s.closed || s.sess == nil || c == nil {
		return false
	}
	return s.sess.HasAnyFocus(c)
}

// DismissOverlay closes the topmost transient overlay ("/" menu, search picker, selection toolbar, find bar, etc.).
// It returns true if anything was dismissed.
func (s *Session) DismissOverlay() bool {
	if s == nil || s.closed || s.sess == nil {
		return false
	}
	return s.sess.DismissTransientOverlay()
}

// OpenFind opens the floating find bar, optionally expanding the replace row.
func (s *Session) OpenFind(replace bool) {
	if s == nil || s.closed || s.sess == nil {
		return
	}
	if replace {
		s.sess.OpenFindReplace()
		return
	}
	s.sess.OpenFind()
}

// Close releases resources held by the editor Session. Subsequent calls on s are safe no-ops.
func (s *Session) Close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.sess != nil {
		s.sess.Close()
		s.sess = nil
	}
}

type embedHost struct {
	onRedraw func()
}

func (h *embedHost) ActiveNotebook() string                                  { return "" }
func (h *embedHost) Notebooks() []string                                     { return nil }
func (h *embedHost) ActiveNotePath() string                                  { return "" }
func (h *embedHost) ListNotebookFiles(string) ([]model.FileEntry, error)     { return nil, nil }
func (h *embedHost) SearchWorkspace(string, bool) ([]model.SearchHit, error) { return nil, nil }
func (h *embedHost) ReadNote(string) (string, error)                         { return "", nil }
func (h *embedHost) WriteNote(string, string) error                          { return nil }
func (h *embedHost) OpenNote(string, int) error                              { return nil }
func (h *embedHost) PreviewPlanInEditor(*model.BatchPlan) error              { return nil }
func (h *embedHost) ApplyBatchPlan(*model.BatchPlan) error                   { return nil }
func (h *embedHost) RejectBatchPlan(string) error                            { return nil }
func (h *embedHost) UndoLastPlan(*model.BatchPlan) error                     { return nil }
func (h *embedHost) OpenSettings(string)                                     {}
func (h *embedHost) RequestRedraw() {
	if h != nil && h.onRedraw != nil {
		h.onRedraw()
	}
}
