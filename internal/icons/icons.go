package icons

import (
	"bytes"
	"fmt"
	"sync"
	"time"

	"block/assets"
	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type Layer uint8

const (
	LayerGrid Layer = iota
	LayerFill
	LayerShade
	LayerLine
	LayerDetail
	LayerAccent
)

// Icon enumerates every Scheme A Duo two-color icon in Block.
type Icon string

const (
	Folder           Icon = "folder"
	FolderOpen       Icon = "folder-open"
	Note             Icon = "note"
	ChevronRight     Icon = "chevron-right"
	ChevronLeft      Icon = "chevron-left"
	ChevronDown      Icon = "chevron-down"
	ChevronUp        Icon = "chevron-up"
	FoldAll          Icon = "fold-all"
	UnfoldAll        Icon = "unfold-all"
	Download         Icon = "download"
	Copy             Icon = "copy"
	Check            Icon = "check"
	Plus             Icon = "plus"
	Drag             Icon = "drag"
	Code             Icon = "code"
	Heading          Icon = "heading"
	Eraser           Icon = "eraser"
	Image            Icon = "image"
	AlignLeft        Icon = "align-left"
	AlignCenter      Icon = "align-center"
	AlignRight       Icon = "align-right"
	Crop             Icon = "crop"
	Trash            Icon = "trash"
	Text             Icon = "text"
	Heading1         Icon = "heading-1"
	Heading2         Icon = "heading-2"
	Heading3         Icon = "heading-3"
	ListBullet       Icon = "list-bullet"
	ListNumbered     Icon = "list-numbered"
	Todo             Icon = "todo"
	Quote            Icon = "quote"
	Callout          Icon = "callout"
	CalloutNote      Icon = "callout-note"
	CalloutTip       Icon = "callout-tip"
	CalloutImportant Icon = "callout-important"
	CalloutWarning   Icon = "callout-warning"
	CalloutCaution   Icon = "callout-caution"
	Columns          Icon = "columns"
	Table            Icon = "table"
	Divider          Icon = "divider"
	Diagram          Icon = "diagram"
	Math             Icon = "math"
	ArrowUp          Icon = "arrow-up"
	ArrowDown        Icon = "arrow-down"
	ArrowLeft        Icon = "arrow-left"
	ArrowRight       Icon = "arrow-right"
	Wrap             Icon = "wrap"
	SelectAll        Icon = "select-all"
	Source           Icon = "source"
	Duplicate        Icon = "duplicate"
	Cut              Icon = "cut"
	NotePlus         Icon = "note-plus"
	FolderPlus       Icon = "folder-plus"
	Pencil           Icon = "pencil"
	Sparkles         Icon = "sparkles"
	AIAssistant      Icon = "ai-assistant"
	Star             Icon = "star"
	Pin              Icon = "pin"
	Close            Icon = "close"
	More             Icon = "more"
	FindSearch       Icon = "search"
	Sliders          Icon = "sliders"
	SortFilter       Icon = "sort-filter"
	Stop             Icon = "stop"
	MessageSquare    Icon = "message-square"
	History          Icon = "history"
	AiPlus           Icon = "ai-plus"
	TbComment        Icon = "tb-comment"
	TbReaction       Icon = "tb-reaction"
	TbType           Icon = "tb-type"
	TbBold           Icon = "tb-bold"
	TbItalic         Icon = "tb-italic"
	TbUnderline      Icon = "tb-underline"
	TbStrike         Icon = "tb-strike"
	TbCode           Icon = "tb-code"
	TbPalette        Icon = "tb-palette"
	TbList           Icon = "tb-list"
	TbLink           Icon = "tb-link"
	TbChevron        Icon = "tb-chevron"
	TbChevronRight   Icon = "tb-chevron-right"
	LinkOpen         Icon = "link-open"
	Globe            Icon = "globe"
	LinkCopy         Icon = "link-copy"
	LinkEdit         Icon = "link-edit"
	LinkOff          Icon = "link-off"
	TbMinus          Icon = "tb-minus"
	TbPlus           Icon = "tb-plus"
	TbReset          Icon = "tb-reset"
	NoteCheck        Icon = "note-check"
	ToolDrawer       Icon = "tool-drawer"
	Collab           Icon = "collab"
	TrayIn           Icon = "tray-in"
	HelpCircle       Icon = "help-circle"
	PauseCircle      Icon = "pause-circle"
	FolderReveal     Icon = "folder-reveal"
	SidebarCollapse  Icon = "sidebar-collapse"
	SidebarExpand    Icon = "sidebar-expand"
	ColInsertLeft    Icon = "col-insert-left"
	ColInsertRight   Icon = "col-insert-right"
	ColDelete        Icon = "col-delete"
	RowInsertAbove   Icon = "row-insert-above"
	RowInsertBelow   Icon = "row-insert-below"
	RowDelete        Icon = "row-delete"
	Minus            Icon = "minus"
	WindowMax        Icon = "window-max"
	WindowRestore    Icon = "window-restore"
	LangPlain        Icon = "lang-plain"
	LangBash         Icon = "lang-bash"
	LangCss          Icon = "lang-css"
	LangHtml         Icon = "lang-html"
	LangJs           Icon = "lang-js"
	LangJson         Icon = "lang-json"
	LangLean         Icon = "lang-lean"
	LangPython       Icon = "lang-python"
	LangRust         Icon = "lang-rust"
	LangSql          Icon = "lang-sql"
	LangTs           Icon = "lang-ts"
	LangXml          Icon = "lang-xml"
	LangYaml         Icon = "lang-yaml"
	TabClose         Icon = "tab-close"
	TabCloseOthers   Icon = "tab-close-others"
	TabCloseRight    Icon = "tab-close-right"
	TabCloseAll      Icon = "tab-close-all"
	AiPolish         Icon = "ai-polish"
	AiSimplify       Icon = "ai-simplify"
	AiTransEn        Icon = "ai-trans-en"
	AiTransZh        Icon = "ai-trans-zh"
	AiJargon         Icon = "ai-jargon"
	AiColloquial     Icon = "ai-colloquial"
	AiList           Icon = "ai-list"
	AiTasks          Icon = "ai-tasks"
	ProvOpenai       Icon = "prov-openai"
	ProvAnthropic    Icon = "prov-anthropic"
	ProvDeepseek     Icon = "prov-deepseek"
	Github           Icon = "github"
	KeyCommand       Icon = "key-command"
	KeyOption        Icon = "key-option"
	KeyReturn        Icon = "key-return"
	KeyShift         Icon = "key-shift"
	KeyControl       Icon = "key-control"
	KeyBackspace     Icon = "key-backspace"
	KeyPlus          Icon = "key-plus"
	Refresh          Icon = "refresh"
	Spinner          Icon = "spinner"
	ToolThink        Icon = "tool-think"
	ToolWrite        Icon = "tool-write"
	ToolRun          Icon = "tool-run"
	ToolRead         Icon = "tool-read"
	ToolThinkDot     Icon = "tool-think-dot"
	ToolWeb          Icon = "tool-web"
	ToolTerminal     Icon = "tool-terminal"
	ToolSkill        Icon = "tool-skill"
	Upload           Icon = "upload"
	Eye              Icon = "eye"
	EyeOff           Icon = "eye-off"
	Send             Icon = "send"
	Plug             Icon = "plug"
	Package          Icon = "package"
	Zap              Icon = "zap"
	Video            Icon = "video"
	Paperclip        Icon = "paperclip"
	ShieldCheck      Icon = "shield-check"
	FilePdf          Icon = "file-pdf"
	FileWord         Icon = "file-word"
	FileSheet        Icon = "file-sheet"
	FileSlides       Icon = "file-slides"
	FileLog          Icon = "file-log"
	FileBook         Icon = "file-book"
	LangReact        Icon = "lang-react"
	LangGo           Icon = "lang-go"
	LangJava         Icon = "lang-java"
	LangKotlin       Icon = "lang-kotlin"
	LangSwift        Icon = "lang-swift"
	LangC            Icon = "lang-c"
	LangCpp          Icon = "lang-cpp"
	LangCsharp       Icon = "lang-csharp"
	LangRuby         Icon = "lang-ruby"
	LangPhp          Icon = "lang-php"
	LangLua          Icon = "lang-lua"
	LangVue          Icon = "lang-vue"
	FileConfig       Icon = "file-config"
	FileEnv          Icon = "file-env"
	FileLock         Icon = "file-lock"
	FileSvg          Icon = "file-svg"
	FileAudio        Icon = "file-audio"
	FileFont         Icon = "file-font"
	FileArchive      Icon = "file-archive"
	FileBinary       Icon = "file-binary"
	FileReadme       Icon = "file-readme"
	FileLicense      Icon = "file-license"
	FileDocker       Icon = "file-docker"
	FileGit          Icon = "file-git"
	Wrench           Icon = "wrench"
	Tag              Icon = "tag"
	FolderSrc        Icon = "folder-src"
	FolderDocs       Icon = "folder-docs"
	FolderAssets     Icon = "folder-assets"
	FolderTests      Icon = "folder-tests"
	FolderGit        Icon = "folder-git"
	FolderDeps       Icon = "folder-deps"
	Clock            Icon = "clock"
	SkipForward      Icon = "skip-forward"
	Maximize         Icon = "maximize"

	// Settings sidebar categories: one 24 grid, 1.5 stroke, optical centre on (12, 12).
	SettingsAppearance Icon = "settings-appearance"
	SettingsAI         Icon = "settings-ai"
	SettingsFolder     Icon = "settings-folder"
	SettingsShortcuts  Icon = "settings-shortcuts"
	SettingsInstalled  Icon = "settings-installed"

	// MindMap canvas toolbar and context menu icons.
	MapHand     Icon = "map-hand"
	MapMouse    Icon = "map-mouse"
	MapFit      Icon = "map-fit"
	MapRelation Icon = "map-relation"
	MapSummary  Icon = "map-summary"
	MapFrame    Icon = "map-frame"
	MapBrush    Icon = "map-brush"
	MapChild    Icon = "map-child"
	MapSibling  Icon = "map-sibling"
)

type MascotState string

const (
	MascotNoFolder    MascotState = "no-folder"
	MascotEmptyFolder MascotState = "empty-folder"
	MascotNoNote      MascotState = "no-note"
	MascotReadError   MascotState = "read-error"
	MascotAIDisabled  MascotState = "ai-disabled"
	MascotAIGreeting  MascotState = "ai-greeting"
)

type iconLayers struct {
	fill   *ui.SVG
	shade  *ui.SVG
	line   *ui.SVG
	detail *ui.SVG
	accent *ui.SVG
}

// strokeBucket selects optical stroke compensation for small 24-grid icons
// (authored at 1.5 primary / 1.0 detail stroke) so 14–16px icons render with
// ~1.28–1.33px primary stroke instead of thinning out to <=1.0px.
type strokeBucket uint8

const (
	strokeBucketDefault strokeBucket = iota // > 16.5px: 1.5 / 1.0 as authored
	strokeBucket16                          // 14.5..16.5px: 2.0 / 1.33 (~1.33px at 16px)
	strokeBucket14                          // 12.5..14.5px: 2.2 / 1.45 (~1.28px at 14px)
	strokeBucket12                          // <= 12.5px: 2.4 / 1.6 (~1.20px at 12px)
)

func strokeBucketForSize(size float32) strokeBucket {
	switch {
	case size <= 12.5:
		return strokeBucket12
	case size <= 14.5:
		return strokeBucket14
	case size <= 16.5:
		return strokeBucket16
	default:
		return strokeBucketDefault
	}
}

var (
	svgStroke15 = []byte(`stroke-width="1.5"`)
	svgStroke10 = []byte(`stroke-width="1"`)
)

func compensateSVGStroke(raw []byte, bucket strokeBucket) []byte {
	var primary, detail []byte
	switch bucket {
	case strokeBucket16:
		primary = []byte(`stroke-width="2"`)
		detail = []byte(`stroke-width="1.33"`)
	case strokeBucket14:
		primary = []byte(`stroke-width="2.2"`)
		detail = []byte(`stroke-width="1.45"`)
	case strokeBucket12:
		primary = []byte(`stroke-width="2.4"`)
		detail = []byte(`stroke-width="1.6"`)
	default:
		return raw
	}
	if !bytes.Contains(raw, svgStroke15) && !bytes.Contains(raw, svgStroke10) {
		return raw
	}
	out := bytes.ReplaceAll(raw, svgStroke15, primary)
	out = bytes.ReplaceAll(out, svgStroke10, detail)
	return out
}

type svgCacheKey struct {
	rel    string
	bucket strokeBucket
}

type layerCacheKey struct {
	glyph  Icon
	bucket strokeBucket
}

var (
	svgMu      sync.RWMutex
	svgCache   = make(map[svgCacheKey]*ui.SVG)
	layerMu    sync.RWMutex
	layerCache = make(map[layerCacheKey]iconLayers)
)

func loadSVG(rel string) *ui.SVG {
	return loadSVGWithStroke(rel, strokeBucketDefault)
}

func mapGlyph(path string) []byte {
	return []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><path fill="none" stroke="black" stroke-linejoin="round" stroke-linecap="round" stroke-width="1.5" d="` + path + `"/></svg>`)
}

var inlineIconSVGs = map[string][]byte{
	"icons/map-hand.line.svg":     mapGlyph("M7 12V5a1.7 1.7 0 0 1 3.4 0v5M10.4 7V3.8a1.7 1.7 0 0 1 3.4 0V10M13.8 7V5a1.7 1.7 0 0 1 3.4 0v6M17.2 9V8a1.7 1.7 0 0 1 3.4 0v6q0 8-7 8-4 0-6-3l-5-7q-1-3 2-2L7 13"),
	"icons/map-mouse.line.svg":    mapGlyph("M5 9a7 7 0 0 1 14 0v6a7 7 0 0 1-14 0zM12 2v9M5 11h14"),
	"icons/map-fit.line.svg":      mapGlyph("M3 8V5q0-2 2-2h3M16 3h3q2 0 2 2v3M21 16v3q0 2-2 2h-3M8 21H5q-2 0-2-2v-3M7 8h10v8H7z"),
	"icons/map-relation.line.svg": mapGlyph("M2 11h3v3H2zM4 10C5 1 19 2 19 15M15 12l4 5 4-5"),
	"icons/map-summary.line.svg":  mapGlyph("M3 3q4 0 4 4v2q0 3 3 3-3 0-3 3v2q0 4-4 4M13 9h8v7h-8z"),
	"icons/map-frame.line.svg":    mapGlyph("M7 4H5q-3 0-3 3M10 4h4M17 4h2q3 0 3 3M22 10v4M22 17q0 3-3 3h-2M14 20h-4M7 20H5q-3 0-3-3M2 14v-4"),
	"icons/map-brush.line.svg":    mapGlyph("M14 3l7 7-4 4-7-7zM11 6l-6 6 2 2-4 4q-1 3 2 3l5-4 2 2 6-6M10 9l5 5"),
	"icons/map-child.line.svg":    mapGlyph("M5 3v11q0 3 3 3h12M16 12l5 5-5 5"),
	"icons/map-sibling.line.svg":  mapGlyph("M3 6h18M3 16h10M19 13v6M16 16h6"),
	"icons/pin.fill.svg":          []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><g fill="black" fill-rule="evenodd" stroke="none"><path d="M14.5 3.5L20.5 9.5L19 11L15.5 12.5L14.5 16.5L7.5 9.5L11.5 8.5L13 5Z"/></g></svg>`),
	"icons/pin.line.svg":          []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><g fill="none" stroke="black" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M14.5 3.5L20.5 9.5L19 11L15.5 12.5L14.5 16.5L7.5 9.5L11.5 8.5L13 5Z"/><path d="M11 13L4.5 19.5"/></g></svg>`),
}

func loadSVGWithStroke(rel string, bucket strokeBucket) *ui.SVG {
	key := svgCacheKey{rel: rel, bucket: bucket}
	svgMu.RLock()
	cached, ok := svgCache[key]
	svgMu.RUnlock()
	if ok {
		return cached
	}
	raw, err := assets.Read(rel)
	if err != nil || len(raw) == 0 {
		if inline, ok := inlineIconSVGs[rel]; ok {
			raw = inline
			err = nil
		}
	}
	var parsed *ui.SVG
	if err == nil && len(raw) > 0 {
		data := compensateSVGStroke(raw, bucket)
		parsed, _ = ui.ParseSVG(data)
	}
	svgMu.Lock()
	svgCache[key] = parsed
	svgMu.Unlock()
	return parsed
}

func loadIconLayers(glyph Icon) iconLayers {
	return loadIconLayersForBucket(glyph, strokeBucketDefault)
}

func loadIconLayersForBucket(glyph Icon, bucket strokeBucket) iconLayers {
	if custom := theme.SkinIcon(string(glyph)); custom != nil {
		return productLayers(custom)
	}
	return builtinLayers(glyph, bucket)
}

func productLayers(custom *theme.ProductIcon) iconLayers {
	return iconLayers{fill: custom.Fill, line: custom.Line, accent: custom.Accent}
}

func DrawProductIcon(c *ui.Context, custom *theme.ProductIcon, size float32, colors theme.IconColors, active bool) ui.Element {
	return drawAnimatedLayers(c, productLayers(custom), size, colors, active)
}

func builtinLayers(glyph Icon, bucket strokeBucket) iconLayers {
	key := layerCacheKey{glyph: glyph, bucket: bucket}
	layerMu.RLock()
	cached, ok := layerCache[key]
	layerMu.RUnlock()
	if ok {
		return cached
	}
	prefix := "icons/" + string(glyph)
	layers := iconLayers{
		fill:   loadSVG(prefix + ".fill.svg"),
		shade:  loadSVG(prefix + ".shade.svg"),
		line:   loadSVGWithStroke(prefix+".line.svg", bucket),
		detail: loadSVGWithStroke(prefix+".detail.svg", bucket),
		accent: loadSVGWithStroke(prefix+".accent.svg", bucket),
	}
	layerMu.Lock()
	layerCache[key] = layers
	layerMu.Unlock()
	return layers
}

// LineSVG returns the single-layer .line.svg for native menus or single-color icons,
// falling back to .accent.svg for solid brand marks that carry no stroke layer.
func LineSVG(glyph Icon) *ui.SVG {
	layers := loadIconLayers(glyph)
	if layers.line != nil {
		return layers.line
	}
	return layers.accent
}

// AgentBrandSVG returns the SVG logo for an AI agent backend.
func AgentBrandSVG(kind model.BackendKind) *ui.SVG {
	return loadSVG(kind.AssetPath())
}

// Color-only staggered layer transitions: geometry never moves.
// Lighting up staggers fill -> shade (+40ms) -> detail (+80ms) -> accent (+120ms);
// extinguishing returns all layers together with zero delay.
var (
	iconColorEase = ui.CubicBezier(0.25, 0.1, 0.25, 1)

	IconFadeOut = ui.Animation{
		Duration:  200 * time.Millisecond,
		Ease:      iconColorEase,
		Oklab:     true,
		NonMotion: true,
	}
	IconLitFill = ui.Animation{
		Duration:  200 * time.Millisecond,
		Ease:      iconColorEase,
		Oklab:     true,
		NonMotion: true,
	}
	IconLitShade = ui.Animation{
		Duration:  200 * time.Millisecond,
		Delay:     40 * time.Millisecond,
		Ease:      iconColorEase,
		Oklab:     true,
		NonMotion: true,
	}
	IconLitDetail = ui.Animation{
		Duration:  200 * time.Millisecond,
		Delay:     80 * time.Millisecond,
		Ease:      iconColorEase,
		Oklab:     true,
		NonMotion: true,
	}
	IconLitAccent = ui.Animation{
		Duration:  200 * time.Millisecond,
		Delay:     120 * time.Millisecond,
		Ease:      iconColorEase,
		Oklab:     true,
		NonMotion: true,
	}
)

// Draw stacks the 5 SVG layers (.fill, .shade, .line, .detail, .accent) of an icon.
func Draw(c *ui.Context, glyph Icon, size float32, colors theme.IconColors) ui.Element {
	if size <= 0 {
		return ui.Box(c).Size(0, 0).Shrink(0)
	}
	return drawLayers(c, loadIconLayersForBucket(glyph, strokeBucketForSize(size)), size, colors)
}

// DrawFileRef preserves explicit user assignments across product icon themes.
func DrawFileRef(c *ui.Context, glyph Icon, size float32, colors theme.IconColors, animated, active bool) ui.Element {
	layers := builtinLayers(glyph, strokeBucketForSize(size))
	if animated {
		return drawAnimatedLayers(c, layers, size, colors, active)
	}
	return drawLayers(c, layers, size, colors)
}

func drawLayers(c *ui.Context, layers iconLayers, size float32, colors theme.IconColors) ui.Element {
	root := ui.Box(c).Size(size, size).Shrink(0)
	v := ui.Local(root, "icoPaint", func() iconPaint { return iconPaint{} })
	if v == nil {
		return root
	}
	if v.draw == nil {
		v.draw = v.paint
	}
	v.set(layers, colors)
	return root.Draw(v.draw)
}

// The layers share a rectangle. Paint them in the same order as the
// animated path, without laying out five absolute children per icon.
type iconPaint struct {
	slots [5]*ui.SVG
	rest  [5]ui.Color
	draw  func(*ui.Painter, ui.Rect)
}

func (v *iconPaint) paint(p *ui.Painter, r ui.Rect) {
	for i, svg := range v.slots {
		if svg != nil && v.rest[i].A > 0 {
			p.Icon(svg, r, v.rest[i])
		}
	}
}

func (v *iconPaint) set(layers iconLayers, colors theme.IconColors) {
	v.slots = [5]*ui.SVG{layers.fill, layers.shade, layers.line, layers.detail, layers.accent}
	v.rest = [5]ui.Color{colors.Fill, colors.Shade, colors.Line, colors.Detail, colors.Accent}
}

// DrawStroke renders only the line and accent SVG layers of an icon in a single tint,
// skipping fill, shade, and detail layers for clean monochrome stroke glyphs.
func DrawStroke(c *ui.Context, glyph Icon, size float32, tint ui.Color) ui.Element {
	if size <= 0 {
		return ui.Box(c).Size(0, 0).Shrink(0)
	}
	layers := loadIconLayersForBucket(glyph, strokeBucketForSize(size))
	return drawLayers(c, layers, size, theme.IconColors{Line: tint, Accent: tint})
}

type iconAnimState struct {
	iconPaint
	engaged bool
	ch      [5]iconColorChannel
}

// DrawAnimated renders a 5-layer icon whose geometry stays fixed while its semantic
// layers light up in staggered Ocean-blue order on active/hover and fade back together.
func DrawAnimated(c *ui.Context, glyph Icon, size float32, colors theme.IconColors, active bool) ui.Element {
	if size <= 0 {
		return ui.Box(c).Size(0, 0).Shrink(0)
	}
	return drawAnimatedLayers(c, loadIconLayersForBucket(glyph, strokeBucketForSize(size)), size, colors, active)
}

func drawAnimatedLayers(c *ui.Context, layers iconLayers, size float32, colors theme.IconColors, active bool) ui.Element {
	root := ui.Box(c).Size(size, size).Shrink(0)

	lit := active && colors.Lit
	state := ui.Local(root, "icoAnimState", func() iconAnimState { return iconAnimState{} })
	if state == nil {
		return root
	}
	if state.draw == nil {
		state.draw = state.paint
		// A newly mounted selected icon already has its final color. Let
		// retarget initialize from that color without scheduling a fade.
		// Later hover and selection changes still animate from the prior state.
		state.engaged = lit
	}
	state.set(layers, colors)
	root.Draw(state.draw)
	if !state.engaged && !lit {
		return root
	}
	now := c.Now()
	rest := state.rest
	if !state.engaged && lit {
		// Light up from the resting colors as they are now, without fading
		// in from whatever the icon showed before a theme change.
		for i := range state.ch {
			state.ch[i] = iconColorChannel{from: rest[i], to: rest[i], ready: true}
		}
		state.engaged = true
	}
	targets := rest
	anims := [5]ui.Animation{IconFadeOut, IconFadeOut, IconFadeOut, IconFadeOut, IconFadeOut}
	if lit {
		targets = [5]ui.Color{colors.LitFill, colors.LitShade, colors.Line, colors.LitDetail, colors.LitAccent}
		anims = [5]ui.Animation{IconLitFill, IconLitShade, IconFadeOut, IconLitDetail, IconLitAccent}
	}
	allSettled := true
	for i := range state.ch {
		state.ch[i].retarget(now, targets[i], anims[i])
		if state.slots[i] != nil && !state.ch[i].settled(now) {
			allSettled = false
		}
	}
	if !lit && allSettled {
		state.engaged = false
	}

	return root
}

// The colors move as the icon paints: a hover fade repaints the icon
// alone instead of building the whole window anew every frame.
func (state *iconAnimState) paint(p *ui.Painter, r ui.Rect) {
	if !state.engaged {
		state.iconPaint.paint(p, r)
		return
	}
	at := p.Now()
	moving := false
	for i, svg := range state.slots {
		if svg == nil {
			continue
		}
		ch := &state.ch[i]
		if !ch.settled(at) {
			moving = true
		}
		if col := ch.at(at); col.A > 0 {
			p.Icon(svg, r, col)
		}
	}
	if moving {
		p.AnimationFrame()
	}
}

// iconColorChannel is one layer's color fading from from to to, as
// AnimateColor would, but read while painting.
type iconColorChannel struct {
	from, to ui.Color
	start    time.Time
	anim     ui.Animation
	ready    bool
}

func (ch *iconColorChannel) at(now time.Time) ui.Color {
	if !ch.ready || ch.anim.Duration <= 0 {
		return ch.to
	}
	t := now.Sub(ch.start) - ch.anim.Delay
	if t <= 0 {
		return ch.from
	}
	if t >= ch.anim.Duration {
		return ch.to
	}
	k := float32(t) / float32(ch.anim.Duration)
	if ch.anim.Ease != nil {
		k = ch.anim.Ease(k)
	}
	return ch.from.MixOklab(ch.to, k)
}

func (ch *iconColorChannel) settled(now time.Time) bool {
	return !ch.ready || ch.anim.Duration <= 0 || now.Sub(ch.start) >= ch.anim.Delay+ch.anim.Duration
}

func (ch *iconColorChannel) retarget(now time.Time, to ui.Color, anim ui.Animation) {
	if !ch.ready {
		*ch = iconColorChannel{from: to, to: to, ready: true}
		return
	}
	if ch.to == to {
		return
	}
	ch.from = ch.at(now)
	ch.to = to
	ch.start = now
	ch.anim = anim
}

// Duo renders a 5-layer icon using Ocean Paper's neutral resting depth and
// staggered Ocean-blue color lighting when active.
func Duo(c *ui.Context, glyph Icon, size float32, active bool) ui.Element {
	pal := theme.Ocean()
	if active {
		return DrawAnimated(c, glyph, size, pal.DuoIconColors(pal.Text), true)
	}
	return DrawAnimated(c, glyph, size, pal.DuoIconColors(pal.TextSecondary), false)
}

// Brand renders an AI backend brand mark at `size`.
func Brand(c *ui.Context, kind model.BackendKind, size float32, tint ui.Color) ui.Element {
	if size <= 0 {
		return ui.Box(c).Size(0, 0).Shrink(0)
	}
	s := AgentBrandSVG(kind)
	if s == nil {
		return Duo(c, Sparkles, size, true)
	}
	return ui.Icon(c, s).Size(size, size).Shrink(0).TextColor(tint)
}

type mascotRole uint8

const (
	mascotFill  mascotRole = iota // soft tinted surface (pal.Selected)
	mascotSoft                    // secondary strokes (pal.IconFill)
	mascotPaper                   // occluding paper (pal.Paper)
	mascotLine                    // primary accent strokes (pal.Accent)
)

// mascotLayers lists each illustration's layers back to front; layer i is
// assets/mascot/<state>.<i+1>.svg drawn in black and tinted by its role.
var mascotLayers = map[MascotState][]mascotRole{
	MascotNoNote:      {mascotFill, mascotSoft, mascotPaper, mascotSoft, mascotLine},
	MascotEmptyFolder: {mascotPaper, mascotSoft, mascotFill, mascotSoft, mascotPaper, mascotLine, mascotSoft},
	MascotNoFolder:    {mascotFill, mascotSoft, mascotLine, mascotPaper},
	MascotReadError:   {mascotFill, mascotSoft, mascotLine, mascotPaper, mascotLine},
	MascotAIGreeting:  {mascotFill, mascotLine, mascotPaper, mascotLine},
	MascotAIDisabled:  {mascotFill, mascotLine, mascotSoft, mascotPaper, mascotLine},
}

func IsMascot(state MascotState) bool {
	_, ok := mascotLayers[state]
	return ok
}

func HasIllustration(state MascotState, p theme.Palette) bool {
	return p.SkinIllustration(string(state)) != nil
}

func Illustration(state MascotState, p theme.Palette) ui.ImageSource {
	return p.SkinIllustration(string(state))
}

// Mascot uses the compact line illustration as the fallback for every theme.
func Mascot(c *ui.Context, state MascotState, size float32) ui.Element {
	size = max(size, 1)
	pal := theme.Ocean()
	if img := Illustration(state, pal); img != nil {
		width := size * 2.5
		return ui.Image(c, img).Size(width, width*3/4).Fit(ui.Contain).Shrink(0).IgnoreInput(true)
	}
	root := ui.Box(c).Size(size, size).Shrink(0)
	root.Children(func() {
		for i, role := range mascotLayers[state] {
			col := pal.Accent
			switch role {
			case mascotFill:
				col = pal.Selected
			case mascotSoft:
				col = pal.IconFill
			case mascotPaper:
				col = pal.Paper
			}
			if s := loadSVG(fmt.Sprintf("mascot/%s.%d.svg", state, i+1)); s != nil {
				ui.Icon(c, s).Absolute().Top(0).Left(0).Size(size, size).TextColor(col)
			}
		}
	})
	return root
}
