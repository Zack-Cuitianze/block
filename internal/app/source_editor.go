package app

import (
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/model"
	"block/internal/plugins"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// sourceSoftWrap mirrors AppState.SourceSoftWrap (persisted) for the source editor
// (titlebar "Wrap" button). Off by default: long lines scroll sideways.
var sourceSoftWrap bool

func (s *TabSurface) sourceWrap() bool {
	if s != nil && s.longLineWrap != nil {
		return *s.longLineWrap
	}
	return sourceSoftWrap
}

// A line longer than the budget necessarily covers a probe. Use the rope's
// line index so a multiline paste is checked even when its last line is short.
// No bytes are flattened and short lines between probes can be skipped.
func sourceHasLongLine(snap codeed.Snapshot) bool {
	for pos := files.RichLineBytes; pos < snap.Len(); {
		line := snap.LineOf(pos)
		end := snap.LineEnd(line)
		if end-snap.LineStart(line) > files.RichLineBytes {
			return true
		}
		pos = end + 1 + files.RichLineBytes
	}
	return false
}

// A nil language still scans whole lines for matching brackets on every
// caret move. Supply an explicit plain-text matcher to keep this work off
// the input path, including for a single line hundreds of MiB long.
type sourcePlainText struct{}

func (sourcePlainText) Edit(codeed.Snapshot, codeed.Snapshot, []codeed.Change) {}
func (sourcePlainText) Highlight(int, time.Duration) bool                      { return true }
func (sourcePlainText) Tokens(_ int, _ string, dst []codeed.Token) ([]codeed.Token, bool) {
	return dst, true
}
func (sourcePlainText) EnclosingBrackets(int, int) (codeed.Range, codeed.Range, bool) {
	return codeed.Range{}, codeed.Range{}, false
}

var sourcePlainLanguage = &codeed.Language{
	Name:        "plaintext",
	Highlighter: func(codeed.Snapshot, func()) codeed.Highlighter { return sourcePlainText{} },
}

func (s *TabSurface) configureLargeSource(longLine bool) {
	if s.code.Buffer.Language() != sourcePlainLanguage {
		s.code.Buffer.SetLanguage(sourcePlainLanguage)
	}
	s.code.NoFolding, s.code.NoIndentGuides = true, true
	// Soft wrapping measures every character of a logical line on each
	// keystroke. Start horizontally, but honor an explicit choice in this tab.
	if !longLine {
		s.longLineWrap = nil
	} else if s.longLineWrap == nil {
		s.longLineWrap = new(bool)
	}
}

var (
	sourceThemeCache    *codeed.Theme
	sourceThemeCachePal theme.Palette
	sourceThemeCacheSet bool
)

// sourceEditorTheme maps the Ocean Paper palette onto the code editor theme.
func sourceEditorTheme(pal theme.Palette) *codeed.Theme {
	// Key on the exact palette used to build the theme so a skin swap or an
	// in-place recolor can never leave stale token colors cached.
	if sourceThemeCacheSet && sourceThemeCache != nil && sourceThemeCachePal == pal {
		return sourceThemeCache
	}
	ct := &codeed.Theme{
		Background:        pal.Paper,
		Text:              pal.Text,
		LineNumber:        pal.GutterText,
		ActiveLineNumber:  pal.Text,
		ActiveLine:        pal.CodeLine,
		Selection:         pal.SelectionBG,
		InactiveSelection: pal.SelectionBG.Alpha(0.55),
		Cursor:            pal.Accent,
		Match:             pal.FindMatch,
		CurrentMatch:      pal.FindActive,
		IndentGuide:       pal.Hairline,
		ActiveIndentGuide: pal.BtnBorder,
		WrapGuide:         pal.Hairline,
		Error:             pal.Danger,
		Warning:           pal.Warning,
		Info:              pal.Accent,
		Added:             pal.Success,
		Deleted:           pal.Danger,
		Modified:          pal.Accent,
	}
	set := func(c ui.Color, kinds ...codeed.TokenKind) {
		for _, k := range kinds {
			ct.Tokens[k].Color = c
		}
	}
	set(pal.SyntaxKeyword, codeed.TokenKeyword, codeed.TokenOperator)
	set(pal.SyntaxType, codeed.TokenType)
	set(pal.SyntaxFunction, codeed.TokenFunction, codeed.TokenMeta)
	set(pal.SyntaxKey, codeed.TokenProperty, codeed.TokenAttribute, codeed.TokenHeading)
	set(pal.SyntaxLiteral, codeed.TokenConstant)
	set(pal.SyntaxNumber, codeed.TokenNumber)
	set(pal.SyntaxString, codeed.TokenString, codeed.TokenEscape, codeed.TokenRegexp, codeed.TokenLink, codeed.TokenCode)
	set(pal.SyntaxTag, codeed.TokenTag)
	set(pal.SyntaxComment, codeed.TokenComment)
	set(pal.DiffAddFG, codeed.TokenInserted)
	set(pal.DiffDelFG, codeed.TokenDeleted)
	set(pal.Danger, codeed.TokenInvalid)
	ct.Tokens[codeed.TokenComment].Italic = false
	ct.Tokens[codeed.TokenHeading].Bold = true
	ct.Tokens[codeed.TokenStrong].Bold = true
	ct.Tokens[codeed.TokenEmphasis].Italic = true
	sourceThemeCache, sourceThemeCachePal, sourceThemeCacheSet = ct, pal, true
	return ct
}

func resolveSourceLanguage(filePath, text string) (*codeed.Language, string) {
	if lang, tag := plugins.ResolvePluginCodeLanguageForFile(filePath); lang != nil {
		if tag == "plist" {
			lang = plistSourceLanguage(lang, text)
		}
		return lang, tag
	}
	if lang, tag := resolveBuiltinConfigByPathOrContent(filePath, text); lang != nil {
		return lang, tag
	}
	if lang, tag := plugins.ResolveBuiltinCodeLanguageForFile(filePath); lang != nil {
		if tag == "plist" {
			lang = plistSourceLanguage(lang, text)
		}
		return lang, tag
	}
	lang := codeed.LanguageForText(filepath.Base(filePath), text)
	tag := files.LanguageTagForPath(filePath)
	if tag == "plaintext" && lang != nil {
		tag = sourceTagForLanguage(lang.Name)
	}
	return lang, tag
}

// resolveBuiltinConfigByPathOrContent handles ambiguous config filenames
// (such as .conf, ~/.ssh/config, ghostty/config, .git/config) and extra
// YAML/JSON/Shell config extensions that MyGo does not list directly.
func resolveBuiltinConfigByPathOrContent(filePath, text string) (*codeed.Language, string) {
	norm := strings.ToLower(filepath.ToSlash(filePath))
	base := strings.ToLower(filepath.Base(filePath))
	ext := strings.ToLower(filepath.Ext(base))

	switch base {
	case ".tmux.conf", "tmux.conf", ".zprofile", ".zshenv", ".zlogin", ".bash_aliases", ".bash_logout":
		if l := codeed.LanguageNamed("shell"); l != nil {
			return l, "bash"
		}
	case ".clang-tidy":
		if l := codeed.LanguageNamed("yaml"); l != nil {
			return l, "yaml"
		}
	case ".prettierrc", "jsconfig.json", "deno.jsonc":
		if l := codeed.LanguageNamed("json"); l != nil {
			return l, "json"
		}
	}

	switch ext {
	case ".stoverride":
		if l := codeed.LanguageNamed("yaml"); l != nil {
			return l, "yaml"
		}
	case ".jsonl", ".ndjson":
		if l := codeed.LanguageNamed("json"); l != nil {
			return l, "json"
		}
	case ".ps1xml":
		if l := codeed.LanguageNamed("xml"); l != nil {
			return l, "xml"
		}
	}

	switch {
	case strings.HasSuffix(norm, "/.ssh/config") || strings.Contains(norm, "/.ssh/config.d/"):
		return plugins.ResolveCodeLanguageByTag("sshconfig")
	case strings.HasSuffix(norm, "/ghostty/config") || strings.HasSuffix(norm, "/git/config") || strings.HasSuffix(norm, "/.git/config"):
		return plugins.ResolveCodeLanguageByTag("ini")
	case strings.HasSuffix(norm, "/git/ignore"):
		return plugins.ResolveCodeLanguageByTag("ignore")
	case strings.HasPrefix(base, "procfile."):
		return plugins.ResolveCodeLanguageByTag("procfile")
	case strings.HasPrefix(base, "jenkinsfile."):
		return plugins.ResolveCodeLanguageByTag("groovy")
	case isRequirementsFilename(base, ext):
		return plugins.ResolveCodeLanguageByTag("requirements")
	case (strings.Contains(norm, "/cron.d/") || strings.HasPrefix(norm, "cron.d/")) && ext == "":
		return plugins.ResolveCodeLanguageByTag("crontab")
	}

	if ext == ".conf" {
		// Exact built-in filenames (e.g. nginx.conf, httpd.conf, haproxy.conf, pip.conf, Surge.conf) take precedence.
		if lang, tag := plugins.ResolveBuiltinCodeLanguageForFile(filePath); lang != nil {
			return lang, tag
		}
		if isSurgeConfSource(text) {
			return plugins.ResolveCodeLanguageByTag("surge")
		}
		if isNginxConfSource(text) {
			return plugins.ResolveCodeLanguageByTag("nginx")
		}
		if isApacheConfSource(text) {
			return plugins.ResolveCodeLanguageByTag("apache")
		}
		if isHAProxyConfSource(text) {
			return plugins.ResolveCodeLanguageByTag("haproxy")
		}
		return plugins.ResolveCodeLanguageByTag("ini")
	}
	return nil, ""
}

func isRequirementsFilename(base, ext string) bool {
	if ext != ".txt" && ext != ".in" {
		return false
	}
	stem := strings.TrimSuffix(base, ext)
	if stem == "requirements" || stem == "constraints" {
		return true
	}
	for _, prefix := range []string{"requirements-", "requirements.", "constraints-", "constraints."} {
		if strings.HasPrefix(stem, prefix) {
			return true
		}
	}
	return false
}

func isSurgeConfSource(text string) bool {
	const maxScan = 8192
	sample := text
	if len(sample) > maxScan {
		sample = sample[:maxScan]
	}
	for line := range strings.SplitSeq(sample, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#!name=") || strings.HasPrefix(t, "#!desc=") || strings.HasPrefix(t, "#!category=") {
			return true
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			sec := strings.ToLower(strings.TrimSpace(t[1 : len(t)-1]))
			switch sec {
			case "general", "proxy", "proxy group", "rule", "url rewrite", "header rewrite",
				"body rewrite", "mitm", "script", "host", "panel", "map local", "replica",
				"ssid setting", "rewrite", "filter_local", "rewrite_local", "server_local", "task_local":
				return true
			}
			if strings.HasPrefix(sec, "wireguard ") {
				return true
			}
		}
		for _, prefix := range []string{"DOMAIN-SUFFIX,", "DOMAIN-KEYWORD,", "DOMAIN,", "IP-CIDR,", "RULE-SET,", "GEOIP,", "FINAL,"} {
			if strings.HasPrefix(t, prefix) {
				return true
			}
		}
	}
	return false
}

func isNginxConfSource(text string) bool {
	const maxScan = 8192
	sample := text
	if len(sample) > maxScan {
		sample = sample[:maxScan]
	}
	for line := range strings.SplitSeq(sample, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasSuffix(t, "{") {
			for _, kw := range []string{"server", "http", "events", "upstream", "location", "stream"} {
				if t == kw+"{" || strings.HasPrefix(t, kw+" ") || strings.HasPrefix(t, kw+"\t") {
					return true
				}
			}
		}
		if strings.HasSuffix(t, ";") {
			for _, dir := range []string{"proxy_pass ", "server_name ", "listen ", "fastcgi_pass ", "try_files ", "ssl_certificate "} {
				if strings.HasPrefix(t, dir) {
					return true
				}
			}
		}
	}
	return false
}

func isApacheConfSource(text string) bool {
	const maxScan = 8192
	sample := text
	if len(sample) > maxScan {
		sample = sample[:maxScan]
	}
	for line := range strings.SplitSeq(sample, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		low := strings.ToLower(t)
		for _, tag := range []string{"<virtualhost", "<directory", "<location", "<files", "<ifmodule", "<proxy"} {
			if strings.HasPrefix(low, tag) {
				return true
			}
		}
		for _, dir := range []string{"rewriteengine ", "rewriterule ", "rewritecond ", "documentroot ", "proxypass ", "allowoverride "} {
			if strings.HasPrefix(low, dir) {
				return true
			}
		}
	}
	return false
}

func isHAProxyConfSource(text string) bool {
	const maxScan = 8192
	sample := text
	if len(sample) > maxScan {
		sample = sample[:maxScan]
	}
	sectionSeen := false
	for line := range strings.SplitSeq(sample, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		low := strings.ToLower(t)
		if low == "global" || low == "defaults" ||
			strings.HasPrefix(low, "frontend ") || strings.HasPrefix(low, "backend ") || strings.HasPrefix(low, "listen ") {
			sectionSeen = true
			continue
		}
		if sectionSeen {
			for _, dir := range []string{"bind ", "default_backend ", "use_backend ", "balance ", "server ", "option ", "mode http", "mode tcp"} {
				if strings.HasPrefix(low, dir) {
					return true
				}
			}
		}
	}
	return false
}

// plistSourceLanguage preserves the highlighter and uses the source format's comment delimiters.
func plistSourceLanguage(lang *codeed.Language, text string) *codeed.Language {
	line := "//"
	block := [2]string{"/*", "*/"}
	if isXMLPlistSource(text) {
		line = ""
		block = [2]string{"<!--", "-->"}
	}
	if lang.LineComment == line && lang.BlockComment == block {
		return lang
	}
	configured := *lang
	configured.LineComment = line
	configured.BlockComment = block
	return &configured
}

func isXMLPlistSource(text string) bool {
	markup, ok := strings.CutPrefix(strings.TrimSpace(text), "<")
	if !ok {
		return false
	}
	if strings.HasPrefix(markup, "?") || strings.HasPrefix(markup, "!") {
		return true
	}
	if end := strings.IndexAny(markup, " \t\r\n/>"); end >= 0 {
		markup = markup[:end]
	}
	switch markup {
	case "plist", "array", "dict", "key", "string", "integer", "real", "date", "data", "true", "false":
		return true
	default:
		return false
	}
}

// sourceTagForLanguage turns a MyGo language name into the fence tag Markdown
// code blocks use, e.g. "C++" -> "cpp".
func sourceTagForLanguage(name string) string {
	switch n := strings.ToLower(name); n {
	case "c++":
		return "cpp"
	case "c#":
		return "csharp"
	case "shell":
		return "bash"
	default:
		return n
	}
}

// ensureCodeState creates the editor state from the surface's source text once
// and refreshes its syntax language whenever enabled language plugins change.
func (s *TabSurface) ensureCodeState() *codeed.State {
	langGen := plugins.LanguageGeneration()
	if s.code != nil {
		if !s.Source.ReadOnly && !s.Source.Lightweight && s.codeLangGen != langGen {
			lang, tag := resolveSourceLanguage(s.Path, s.Source.Text)
			s.code.Buffer.SetLanguage(lang)
			if tag != "" {
				s.Source.Language = tag
			}
			s.codeLangGen = langGen
		}
		return s.code
	}
	buf := codeed.NewBuffer(s.Source.Text)
	if s.Source.ReadOnly || s.Source.Lightweight {
		s.code = &codeed.State{Buffer: buf, Label: filepath.Base(s.Path), ReadOnly: s.Source.ReadOnly}
		if s.Source.Lightweight {
			s.configureLargeSource(sourceHasLongLine(buf.Snapshot()))
		}
		if s.Source.Lightweight && !s.Source.ReadOnly {
			// The rope and its saved root now own all text, including offscreen
			// chunks. CurrentText and saves must read the buffer from here on.
			s.Source.Text, s.SavedText = "", ""
		}
		s.Source.Language = "plaintext"
		s.codeVersion = buf.Version()
		s.codeLangGen = langGen
		return s.code
	}
	lang, tag := resolveSourceLanguage(s.Path, s.Source.Text)
	buf.SetLanguage(lang)
	if tag != "" {
		s.Source.Language = tag
	}
	s.code = &codeed.State{Buffer: buf, Label: filepath.Base(s.Path)}
	s.codeVersion = buf.Version()
	s.codeLangGen = langGen
	return s.code
}

// JumpToLine moves the source editor caret to a 1-based line (and optional 1-based rune column)
// and schedules centering the viewport on that line.
func (s *TabSurface) JumpToLine(line, col int) {
	s.jumpToSourceLine(line, col, false)
}

// Search returns a zero-based byte offset in the source file. Other jump
// commands take a one-based rune column. Neither needs a full buffer copy.
func (s *TabSurface) jumpToSourceLine(line, col int, searchHit bool) {
	if s == nil || !s.HasSource || s.Kind != model.OpenKindSource || line <= 0 {
		return
	}
	if s.IsHTML && !s.HTMLShowSource {
		s.HTMLShowSource = true
	}
	st := s.ensureCodeState()
	if st == nil || st.Buffer == nil {
		return
	}
	snap := st.Buffer.Snapshot()
	lineCount := snap.LineCount()
	if lineCount <= 0 {
		return
	}
	line0 := line - 1
	if line0 >= lineCount {
		line0 = lineCount - 1
	}
	byteCol := 0
	if searchHit {
		if line0 == 0 && s.Source.BOM {
			col -= len("\ufeff")
		}
		start, end := snap.LineStart(line0), snap.LineEnd(line0)
		byteCol = min(max(col, 0), end-start)
		// The file may have changed since the hit was indexed. Never put
		// the caret inside a multi-byte rune, even on a very long line.
		if byteCol > 0 && start+byteCol < end {
			lo := max(0, byteCol-utf8.UTFMax+1)
			window := snap.Slice(start+lo, start+byteCol+1)
			for byteCol > lo && !utf8.RuneStart(window[byteCol-lo]) {
				byteCol--
			}
		}
	} else if col > 1 {
		remaining := col - 1
		snap.Chunks(snap.LineStart(line0), snap.LineEnd(line0), func(piece string) bool {
			for off := range piece {
				if remaining == 0 {
					byteCol += off
					return false
				}
				remaining--
			}
			byteCol += len(piece)
			return remaining > 0
		})
	}
	st.GoTo(codeed.Pos{Line: line0, Col: byteCol})
	s.focusPending = true
}

// RequestFocus schedules focusing the surface's code editor or WebView on the next frame
// when no modal, overlay, or sidebar tree owns keyboard focus.
func (s *TabSurface) RequestFocus() {
	if s != nil {
		s.focusPending = true
	}
}

// SetShortcutsAllowed updates whether window-level surface shortcuts may run this frame.
func (s *TabSurface) SetShortcutsAllowed(allowed bool) {
	if s != nil {
		s.shortcutsAllowed = allowed
	}
}

func sourceFindBindings(bindings []codeed.Binding) []codeed.Binding {
	mods, key, ok := bui.ParseShortcut(editor.FindShortcut())
	out := bindings[:0]
	if ok && !(mods == ui.Cmd && key == ui.KeyF) {
		out = append(out,
			codeed.Binding{Mods: mods, Key: key, Command: codeed.Find},
			codeed.Binding{Mods: ui.Cmd, Key: ui.KeyF, Command: codeed.NoCommand},
		)
	}
	// Support cross-platform plain-text paste chords and universal Redo across macOS/Windows/Linux.
	out = append(out,
		codeed.Binding{Mods: ui.Cmd | ui.Shift, Key: ui.KeyV, Command: codeed.Paste},
		codeed.Binding{Mods: ui.Cmd | ui.Shift | ui.Alt, Key: ui.KeyV, Command: codeed.Paste},
	)
	if runtime.GOOS == "darwin" {
		out = append(out,
			codeed.Binding{Mods: ui.Cmd, Key: ui.KeyY, Command: codeed.Redo},
		)
	}
	// The titlebar wrap button is the only wrap control. The editor's own
	// toggle flips an internal flag that is XOR'd with SoftWrap, so after one
	// press the button lights up while the lines stay unwrapped.
	if runtime.GOOS == "darwin" {
		out = append(out, codeed.Binding{Mods: ui.Cmd, Key: ui.KeyK, ThenKey: ui.KeyZ, Command: codeed.NoCommand})
	} else {
		out = append(out, codeed.Binding{Mods: ui.Alt, Key: ui.KeyZ, Command: codeed.NoCommand})
	}
	return out
}

// handleCodeEditorFallbackShortcuts delivers standard OS edit commands (Select All,
// Copy, Cut, Paste, Undo, Redo, and Find Next/Prev) to a visible codeed.View when
// neither the editor nor any other text input / sidebar / modal holds focus.
// Registering these shortcuts also enables native macOS Edit menu items before the
// user clicks into the document.
func handleCodeEditorFallbackShortcuts(c *ui.Context, ed ui.Element, st *codeed.State, findOpen, allowFallback bool) {
	if c == nil || st == nil || !allowFallback {
		return
	}
	if ed.Valid() && ed.Focused() {
		return
	}
	if c.FocusTakesText() {
		return
	}
	mac := theme.IsMacOS()
	if findOpen {
		if mac {
			if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyG) {
				st.Run(codeed.FindPrevious)
				c.Invalidate()
				return
			}
			if c.Shortcut(ui.Cmd, ui.KeyG) {
				st.Run(codeed.FindNext)
				c.Invalidate()
				return
			}
		} else {
			if c.Shortcut(ui.Shift, ui.KeyF3) {
				st.Run(codeed.FindPrevious)
				c.Invalidate()
				return
			}
			if c.Shortcut(0, ui.KeyF3) {
				st.Run(codeed.FindNext)
				c.Invalidate()
				return
			}
		}
	}
	focusEd := func() {
		if ed.Valid() {
			ed.Focus()
		}
	}
	if c.Shortcut(ui.Cmd, ui.KeyA) {
		focusEd()
		st.Run(codeed.SelectAll)
		c.Invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyC) || (!mac && c.Shortcut(ui.Ctrl, ui.KeyInsert)) {
		st.Run(codeed.Copy)
		c.Invalidate()
		return
	}
	if st.ReadOnly {
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyX) || (!mac && c.Shortcut(ui.Shift, ui.KeyDelete)) {
		focusEd()
		st.Run(codeed.Cut)
		c.Invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyV) ||
		c.Shortcut(ui.Cmd|ui.Shift, ui.KeyV) ||
		c.Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyV) ||
		(!mac && c.Shortcut(ui.Shift, ui.KeyInsert)) {
		focusEd()
		st.Run(codeed.Paste)
		c.Invalidate()
		return
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Cmd, ui.KeyY) {
		focusEd()
		st.Run(codeed.Redo)
		c.Invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyZ) {
		focusEd()
		st.Run(codeed.Undo)
		c.Invalidate()
		return
	}
}

// OpenFind opens the source editor's find (or find-and-replace) bar and focuses its query input.
// For editable SVG files currently in preview mode, it switches to source mode first.
func (s *TabSurface) OpenFind(replace bool) bool {
	if s == nil || (!s.IsEditableSource() && !(s.HasSource && s.Source.ReadOnly)) {
		return false
	}
	if s.IsSVG && !s.SVGShowSource {
		s.SVGShowSource = true
	}
	if s.IsHTML && !s.HTMLShowSource {
		s.HTMLShowSource = true
	}
	st := s.ensureCodeState()
	if st == nil {
		return false
	}
	if replace && !st.ReadOnly {
		if st.Run(codeed.FindReplace) {
			s.findOpen = true
			return true
		}
		return false
	}
	if st.Run(codeed.Find) {
		s.findOpen = true
		return true
	}
	return false
}

func sourceCodeFont() string {
	return theme.ResolvedCodeFont()
}

// renderSourceEditor shows non-Markdown text as a full-bleed code editor (Zed/VS Code
// style): gutter flush left, current-line band, syntax colors, no paper margins.
func (s *TabSurface) renderSourceEditor(c *ui.Context, findHost *TitlebarProps) {
	s.applyPendingSaveResult()
	pal := theme.Ocean()
	st := s.ensureCodeState()

	z := theme.Zoom()
	if z <= 0 {
		z = 1.0
	}
	st.Font = ui.Font{Family: sourceCodeFont(), Size: 13 * z}
	st.LineHeight = 1.54
	st.SoftWrap = s.sourceWrap()
	st.Theme = sourceEditorTheme(pal)
	find := sourceFindFrame{inCapsule: findHost != nil}
	st.Bindings = sourceFindBindings(st.Bindings)
	st.RenderFindBar = find.render

	right, bottom := s.scrollbars.Prepare(c, st, s.findOpen && !find.inCapsule)
	if !s.Source.Lightweight {
		s.tabArrows.Prepare(c, st)
	}
	c.Key("source-surface:" + s.Path)
	outer := ui.Column(c).Fill().Background(pal.Paper).Padding(0, right, bottom, 0)
	bui.Probe(outer, "source-surface")
	var ed ui.Element
	outer.Children(func() {
		c.Key("source-editor-wrap:" + s.Path)
		edWrap := ui.Box(c).Fill()
		bui.Probe(edWrap, "source-editor")
		edWrap.Children(func() {
			bui.WithMenuScale(z, func() {
				bui.MenuThemed(c).Fill().Children(func() {
					c.Key("source-editor:" + s.Path)
					ed = codeed.View(c, st).Fill()
				})
			})
		})
		if s.focusPending {
			s.focusPending = false
			if s.shortcutsAllowed && ed.Valid() {
				ed.Focus()
			}
		}
	})
	find.attach(outer, findHost)
	if find.open != s.findOpen {
		s.findOpen = find.open
		c.Invalidate()
	}
	handleCodeEditorFallbackShortcuts(c, ed, st, s.findOpen, s.shortcutsAllowed)
	s.scrollbars.Observe(c, outer, ed, st)
	if !s.Source.Lightweight {
		s.tabArrows.Observe(c, ed, st, find.bounds)
	}

	if v := st.Buffer.Version(); v != s.codeVersion {
		s.codeVersion = v
		if s.Source.ReadOnly {
			return
		}
		if !s.Source.BinaryPlist {
			snap := st.Buffer.Snapshot()
			longLine := sourceHasLongLine(snap)
			if s.Source.Lightweight || snap.Len() > files.RichTextBytes || longLine {
				s.Source.Lightweight = true
				s.Kind = model.OpenKindSource
				s.Source.Highlight, s.IsHTML, s.IsSVG = false, false, false
				s.Source.Text, s.SavedText = "", ""
				s.Source.Language = "plaintext"
				s.configureLargeSource(longLine)
			}
		}
		if s.Source.Lightweight || st.Buffer.Len() > sourceAsyncSaveThreshold || len(s.Source.Text) > sourceAsyncSaveThreshold {
			snap := st.Buffer.Snapshot()
			if s.IsHTML {
				s.BumpHTMLPreviewRev()
			}
			s.scheduleAsyncSourceSave(snap, v)
		} else {
			var sb strings.Builder
			_, _ = st.Buffer.WriteTo(&sb)
			s.Source.Text = sb.String()
			if s.Source.Language == "plist" {
				st.Buffer.SetLanguage(plistSourceLanguage(st.Buffer.Language(), s.Source.Text))
			} else if strings.EqualFold(filepath.Ext(s.Path), ".conf") {
				if lang, tag := resolveSourceLanguage(s.Path, s.Source.Text); lang != nil && tag != s.Source.Language {
					st.Buffer.SetLanguage(lang)
					s.Source.Language = tag
				}
			}
			if s.IsSVG {
				s.reparseSVG()
			}
			if s.IsHTML {
				s.BumpHTMLPreviewRev()
			}
			_ = s.saveSource()
		}
	}
}

func (s *TabSurface) saveSource() error {
	if s == nil || s.Source.ReadOnly {
		return nil
	}
	s.cancelAndWaitAsyncSave()
	if !s.IsDirty() {
		s.setSourceSaveStatus("")
		return nil
	}
	params := s.captureWriteParams()
	var stream *codeed.Snapshot
	if params.stream && s.code != nil && s.code.Buffer != nil {
		snap := s.code.Buffer.Snapshot()
		stream = &snap
		s.Source.Text = ""
	} else {
		s.syncBufferToSource()
	}
	newFP, newInfo, newID, writtenSize, statusMsg, err := writeSourceTextToDisk(params, s.Source.Text, stream)
	if err != nil {
		s.setSourceSaveStatus(statusMsg)
		return err
	}
	if newInfo != nil && s.OnSavedIdentity != nil {
		s.OnSavedIdentity(newInfo, newID)
	}
	s.setSaveDiverged(false)
	s.SavedText = s.Source.Text
	s.DiskFingerprint = newFP
	s.Source.DiskFingerprint = newFP
	s.FileSize = writtenSize
	if s.code != nil {
		s.code.Buffer.MarkSaved()
	}
	s.setSourceSaveStatus("")
	return nil
}
