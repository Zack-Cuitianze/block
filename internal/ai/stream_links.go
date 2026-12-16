package ai

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	aiLinkProbeTTL         = 15 * time.Second
	aiLinkProbeMaxEntries  = 512
	aiLinkProbeMaxInFlight = 8
)

type aiLinkScope struct {
	key            string
	activeNoteDir  string
	activeNotebook string
	notebooks      []string
}

type aiLinkProbeKey struct {
	scope string
	raw   string
}

type aiLinkProbeEntry struct {
	exists    bool
	checkedAt time.Time
}

type aiLinkProbeCache struct {
	mu       sync.Mutex
	entries  map[aiLinkProbeKey]aiLinkProbeEntry
	pending  map[aiLinkProbeKey]bool
	inFlight int
}

type aiHostOpenNoteAt interface {
	OpenNoteAt(absPath string, lineHint, colHint int) error
}

type aiHostRevealPath interface {
	RevealPath(absPath string)
}

type aiHostOpenInBrowser interface {
	OpenInBrowser(absPath string)
}

type aiHostRunOnMain interface {
	RunOnMain(fn func()) bool
}

type aiHostNotifyPathError interface {
	NotifyPathError(msg string)
}

func (c *Controller) currentAILinkScope() aiLinkScope {
	var scope aiLinkScope
	if c.host == nil {
		return scope
	}
	if notePath := strings.TrimSpace(c.host.ActiveNotePath()); notePath != "" {
		scope.activeNoteDir = filepath.Dir(notePath)
	}
	if nb := strings.TrimSpace(c.host.ActiveNotebook()); nb != "" {
		scope.activeNotebook = nb
		scope.notebooks = append(scope.notebooks, nb)
	}
	for _, nb := range c.host.Notebooks() {
		nb = strings.TrimSpace(nb)
		if nb != "" && nb != scope.activeNotebook {
			scope.notebooks = append(scope.notebooks, nb)
		}
	}
	scope.key = scope.activeNoteDir + "\x00" + scope.activeNotebook
	return scope
}

// resolveAICodeLink turns inline code spans that point to an existing local file,
// notebook note, or external URL into clickable links without blocking the UI thread.
func (c *Controller) resolveAICodeLink(code string) (string, bool) {
	s := strings.TrimSpace(code)
	if s == "" || len(s) > 512 || strings.ContainsAny(s, "\r\n\t") {
		return "", false
	}
	if ext, ok := isAIExternalURL(s); ok {
		return ext, true
	}
	if !looksLikeAICodePath(s) {
		return "", false
	}
	scope := c.currentAILinkScope()
	key := aiLinkProbeKey{scope: scope.key, raw: s}

	now := time.Now()
	c.linkProbe.mu.Lock()
	if c.linkProbe.entries == nil {
		c.linkProbe.entries = make(map[aiLinkProbeKey]aiLinkProbeEntry)
	}
	if c.linkProbe.pending == nil {
		c.linkProbe.pending = make(map[aiLinkProbeKey]bool)
	}
	if ent, ok := c.linkProbe.entries[key]; ok && now.Sub(ent.checkedAt) < aiLinkProbeTTL {
		c.linkProbe.mu.Unlock()
		if ent.exists {
			return s, true
		}
		return "", false
	}
	if c.linkProbe.pending[key] || c.linkProbe.inFlight >= aiLinkProbeMaxInFlight {
		c.linkProbe.mu.Unlock()
		return "", false
	}
	c.linkProbe.pending[key] = true
	c.linkProbe.inFlight++
	c.linkProbe.mu.Unlock()

	host := c.host
	go func() {
		_, _, _, _, found := resolveAILocalTarget(s, scope, host)
		c.linkProbe.mu.Lock()
		delete(c.linkProbe.pending, key)
		if c.linkProbe.inFlight > 0 {
			c.linkProbe.inFlight--
		}
		if len(c.linkProbe.entries) >= aiLinkProbeMaxEntries {
			clear(c.linkProbe.entries)
		}
		c.linkProbe.entries[key] = aiLinkProbeEntry{
			exists:    found,
			checkedAt: time.Now(),
		}
		c.linkProbe.mu.Unlock()
		if found && host != nil {
			host.RequestRedraw()
		}
	}()
	return "", false
}

// openAILink opens a clicked link or inline file reference from an AI message:
// - Supported local files open in Block's editor (with line/column hint when present).
// - Web pages, directories, and unsupported local formats open in the OS default app.
// - Programs, scripts Block cannot show, and app bundles are only revealed, never launched.
func (c *Controller) openAILink(raw string) {
	target := strings.TrimSpace(raw)
	if target == "" || strings.HasPrefix(target, "#") {
		return
	}
	if ext, ok := isAIExternalURL(target); ok {
		c.openAIExternalURL(ext)
		return
	}

	scope := c.currentAILinkScope()
	host := c.host
	go func() {
		absPath, isDir, line, col, found := resolveAILocalTarget(target, scope, host)
		if !found {
			if fallback, ok := fallbackAIWebURL(target); ok {
				c.openAIExternalURL(fallback)
				return
			}
			c.runAIMain(func() {
				if nh, ok := host.(aiHostNotifyPathError); ok {
					nh.NotifyPathError(theme.Tr("目标笔记或文件不存在", "Target note or file does not exist"))
				}
			})
			return
		}
		reveal := func() {
			c.runAIMain(func() {
				if rh, ok := host.(aiHostRevealPath); ok {
					rh.RevealPath(absPath)
				}
			})
		}
		// Follow symlinks first so a harmless name cannot hide a program.
		real, err := filepath.EvalSymlinks(absPath)
		if err != nil {
			reveal()
			return
		}
		if isDir && (files.IsPackageBundlePath(absPath) || files.IsPackageBundlePath(real)) {
			reveal()
			return
		}
		if isDir {
			_ = mygo.Shell.OpenPath(absPath)
			return
		}
		info, err := os.Stat(real)
		if err != nil {
			reveal()
			return
		}
		route, _, err := files.RouteOpen(real, info, func() (model.ClassifiedFile, error) {
			return files.ClassifyFile(real)
		})
		switch {
		case err != nil || route == files.RouteReveal:
			reveal()
		case route == files.RouteBrowser:
			if bh, ok := host.(aiHostOpenInBrowser); ok {
				bh.OpenInBrowser(real)
			}
		case route == files.RouteBlock:
			c.runAIMain(func() {
				if c.IsFullscreen() {
					c.SetFullscreen(false)
				}
				var openErr error
				if ph, ok := host.(aiHostOpenNoteAt); ok {
					openErr = ph.OpenNoteAt(absPath, line, col)
				} else if host != nil {
					openErr = host.OpenNote(absPath, line)
				}
				if openErr != nil {
					reveal()
				}
			})
		default:
			if err := mygo.Shell.OpenPath(real); err != nil {
				reveal()
			}
		}
	}()
}

func (c *Controller) openAIExternalURL(u string) {
	if u == "" {
		return
	}
	if ui.SafeToOpen(u) {
		svc := c.services
		go func(target string) {
			if err := mygo.Shell.OpenExternal(target); err != nil {
				c.runAIMain(func() {
					svc.OpenURL(target)
				})
			}
		}(u)
		return
	}
	go func(target string) {
		_ = mygo.Shell.OpenExternal(target)
	}(u)
}

func (c *Controller) runAIMain(fn func()) {
	if fn == nil {
		return
	}
	if rm, ok := c.host.(aiHostRunOnMain); ok && rm.RunOnMain(fn) {
		return
	}
	if mygo.App.IsReady() {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func isAIExternalURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if ch := s[i]; ch < ' ' || ch == 0x7f {
			return "", false
		}
	}
	if ui.SafeToOpen(s) {
		return s, true
	}
	scheme, rest, ok := strings.Cut(s, ":")
	if !ok || len(scheme) < 2 {
		return "", false
	}
	for i := 0; i < len(scheme); i++ {
		ch := scheme[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 && !isAlpha {
			return "", false
		}
		if !isAlpha && !isDigit && ch != '+' && ch != '-' && ch != '.' {
			return "", false
		}
	}
	lower := strings.ToLower(scheme)
	switch lower {
	case "javascript", "vbscript", "data", "blob", "about", "file":
		return "", false
	case "tel", "sms":
		return s, strings.TrimSpace(rest) != ""
	}
	if strings.HasPrefix(rest, "//") {
		return s, true
	}
	return "", false
}

func fallbackAIWebURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "www.") && !strings.ContainsAny(s, " \t\r\n") {
		return "https://" + s, true
	}
	return "", false
}

func looksLikeAICodePath(s string) bool {
	if len(s) < 2 {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "file://") {
		return true
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		return true
	}
	if len(s) >= 3 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
		return true
	}
	if strings.HasPrefix(s, "/") {
		// Avoid probing single-segment slash commands like "/swarm" or "/plan".
		return strings.Count(s, "/") >= 2 || strings.Contains(filepath.Base(s), ".")
	}
	if strings.Contains(s, "/") || strings.Contains(s, `\`) {
		return !strings.Contains(s, "://") && !strings.HasPrefix(s, "http")
	}
	// Bare file name with extension (e.g. "游戏.md", "init_unreal.py", "spec.pdf").
	pathPart, _, _, ok := parseAILocalLinkTarget(s)
	if !ok {
		return false
	}
	ext := filepath.Ext(pathPart)
	if len(ext) < 2 || len(ext) > 12 {
		return false
	}
	stem := strings.TrimSuffix(pathPart, ext)
	if stem == "" || stem == "." {
		return false
	}
	// Reject pure numbers / version strings like "5.9" or "1.0.1085".
	allDigitsDots := true
	for _, r := range pathPart {
		if !unicode.IsDigit(r) && r != '.' && r != 'v' && r != 'V' {
			allDigitsDots = false
			break
		}
	}
	if allDigitsDots {
		return false
	}
	for _, r := range ext[1:] {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func parseAILocalLinkTarget(raw string) (pathPart string, line int, col int, ok bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") && len(s) > 2 {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" || strings.HasPrefix(s, "#") {
		return "", 0, 0, false
	}

	if len(s) >= len("file://") && strings.EqualFold(s[:len("file://")], "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", 0, 0, false
		}
		if u.Fragment != "" {
			line, col = parseAILineFragment(u.Fragment)
		}
		p := u.Path
		if runtime.GOOS == "windows" {
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				p = `\\` + u.Host + filepath.FromSlash(p)
			} else {
				p = filepath.FromSlash(p)
				if len(p) >= 3 && p[0] == '\\' && p[2] == ':' {
					p = p[1:]
				}
			}
		} else {
			p = filepath.FromSlash(p)
		}
		if line == 0 {
			p, line, col = splitAILineColSuffix(p)
		}
		p = strings.TrimSpace(p)
		return p, line, col, p != ""
	}

	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		frag := s[idx+1:]
		s = s[:idx]
		line, col = parseAILineFragment(frag)
	}
	if idx := strings.IndexByte(s, '?'); idx >= 0 {
		s = s[:idx]
	}
	if line == 0 {
		s, line, col = splitAILineColSuffix(s)
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0, 0, false
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			s = filepath.Join(home, s[2:])
		}
	}
	return s, line, col, true
}

func parseAILineFragment(frag string) (line int, col int) {
	f := strings.TrimSpace(frag)
	if f == "" {
		return 0, 0
	}
	// Support GitHub/editor style #L10, #L10-L20, #L10C5, #L10:5.
	if len(f) >= 2 && (f[0] == 'L' || f[0] == 'l') && f[1] >= '0' && f[1] <= '9' {
		rest := f[1:]
		if dash := strings.IndexByte(rest, '-'); dash >= 0 {
			rest = rest[:dash]
		}
		if cIdx := strings.IndexAny(rest, "Cc:"); cIdx >= 0 {
			l, err1 := strconv.Atoi(rest[:cIdx])
			c, err2 := strconv.Atoi(rest[cIdx+1:])
			if err1 == nil && l > 0 {
				if err2 == nil && c > 0 {
					return l, c
				}
				return l, 0
			}
		}
		if l, err := strconv.Atoi(rest); err == nil && l > 0 {
			return l, 0
		}
	}
	return 0, 0
}

func splitAILineColSuffix(s string) (pathPart string, line int, col int) {
	// Parse trailing :line or :line:col while preserving Windows drive letters like C:\foo.
	last := strings.LastIndexByte(s, ':')
	if last < 2 || last == len(s)-1 {
		return s, 0, 0
	}
	n1, err := strconv.Atoi(s[last+1:])
	if err != nil || n1 <= 0 {
		return s, 0, 0
	}
	prefix := s[:last]
	prev := strings.LastIndexByte(prefix, ':')
	if prev >= 2 && prev < len(prefix)-1 {
		if n2, err2 := strconv.Atoi(prefix[prev+1:]); err2 == nil && n2 > 0 {
			return prefix[:prev], n2, n1
		}
	}
	return prefix, n1, 0
}

func resolveAILocalTarget(raw string, scope aiLinkScope, host model.WorkspaceHost) (absPath string, isDir bool, line int, col int, ok bool) {
	pathPart, line, col, parsed := parseAILocalLinkTarget(raw)
	if !parsed {
		return "", false, 0, 0, false
	}

	candidates := []string{pathPart}
	if strings.Contains(pathPart, "%") {
		if unescaped, err := url.PathUnescape(pathPart); err == nil && unescaped != "" && unescaped != pathPart {
			candidates = append(candidates, unescaped)
		}
	}

	statCandidate := func(p string) (string, bool, bool) {
		clean := filepath.Clean(p)
		info, err := os.Stat(clean)
		if err != nil {
			return "", false, false
		}
		return clean, info.IsDir(), true
	}

	// 1. Absolute path directly on disk.
	for _, cand := range candidates {
		if filepath.IsAbs(cand) {
			if p, dir, hit := statCandidate(cand); hit {
				return p, dir, line, col, true
			}
		}
	}

	// 2. Relative to active note directory, active notebook, and other notebooks.
	var baseDirs []string
	if scope.activeNoteDir != "" {
		baseDirs = append(baseDirs, scope.activeNoteDir)
	}
	for _, nb := range scope.notebooks {
		if nb != "" && nb != scope.activeNoteDir {
			baseDirs = append(baseDirs, nb)
		}
	}
	for _, cand := range candidates {
		if filepath.IsAbs(cand) {
			continue
		}
		native := filepath.FromSlash(cand)
		for _, dir := range baseDirs {
			if p, isD, hit := statCandidate(filepath.Join(dir, native)); hit {
				return p, isD, line, col, true
			}
			if filepath.Ext(native) == "" {
				if p, isD, hit := statCandidate(filepath.Join(dir, native+".md")); hit {
					return p, isD, line, col, true
				}
			}
		}
	}

	// 3. Match by relative path, file name, or Markdown note title inside notebooks.
	if host == nil || len(scope.notebooks) == 0 {
		return "", false, 0, 0, false
	}
	for _, cand := range candidates {
		if filepath.IsAbs(cand) {
			continue
		}
		if p, isD, hit := matchAINotebookFile(cand, scope, host); hit {
			return p, isD, line, col, true
		}
	}
	return "", false, 0, 0, false
}

func matchAINotebookFile(cand string, scope aiLinkScope, host model.WorkspaceHost) (string, bool, bool) {
	normCand := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(cand)), "./")
	if normCand == "" || normCand == "." {
		return "", false, false
	}
	normLower := strings.ToLower(normCand)
	hasSlash := strings.Contains(normCand, "/")
	candHasExt := filepath.Ext(normCand) != ""

	bestScore := 0
	bestPath := ""
	bestIsDir := false

	for nbIdx, root := range scope.notebooks {
		entries, err := host.ListNotebookFiles(root)
		if err != nil {
			continue
		}
		var walk func(items []model.FileEntry)
		walk = func(items []model.FileEntry) {
			for _, entry := range items {
				rel := ""
				if r, rErr := filepath.Rel(root, entry.Path); rErr == nil {
					rel = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r)), "./")
				}
				relLower := strings.ToLower(rel)
				base := entry.RawName
				if base == "" {
					base = filepath.Base(entry.Path)
				}
				baseLower := strings.ToLower(base)

				score := 0
				switch {
				case rel != "" && rel == normCand:
					score = 100
				case rel != "" && relLower == normLower:
					score = 95
				case !hasSlash && base == normCand:
					score = 80
				case !hasSlash && baseLower == normLower:
					score = 75
				case !hasSlash && !candHasExt && entry.IsMarkdown && strings.EqualFold(strings.TrimSuffix(base, ".md"), normCand):
					score = 70
				case !hasSlash && !candHasExt && entry.Name != "" && strings.EqualFold(entry.Name, normCand):
					score = 68
				case hasSlash && rel != "" && strings.HasSuffix(relLower, "/"+normLower):
					score = 65
				}

				if score > 0 {
					// Prefer active notebook and files in the active note's directory.
					if nbIdx == 0 {
						score += 10
					}
					if scope.activeNoteDir != "" && filepath.Dir(entry.Path) == scope.activeNoteDir {
						score += 5
					}
					if !entry.IsDir {
						score += 2
					}
					if score > bestScore || (score == bestScore && (bestPath == "" || len(entry.Path) < len(bestPath))) {
						bestScore = score
						bestPath = entry.Path
						bestIsDir = entry.IsDir
					}
				}
				if len(entry.Children) > 0 {
					walk(entry.Children)
				}
			}
		}
		walk(entries)
	}
	if bestPath == "" {
		return "", false, false
	}
	info, err := os.Stat(bestPath)
	if err != nil {
		return "", false, false
	}
	return filepath.Clean(bestPath), info.IsDir() || bestIsDir, true
}
