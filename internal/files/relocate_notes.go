package files

import (
	"bytes"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// RelocateNoteBacklinksOptions configures notebook-wide backlink rewriting
// after a single Markdown note has been renamed or moved on disk.
type RelocateNoteBacklinksOptions struct {
	NotebookRoot string
	OldAbs       string
	NewAbs       string
	IgnoredDirs  map[string]struct{}
	// IsDirty reports whether the given absolute note path currently has
	// unsaved or diverged editor state and must not be overwritten on disk.
	IsDirty func(absPath string) bool
}

// RelocateNoteBacklinksResult reports notes whose backlinks were rewritten on
// disk and notes that referenced the renamed note but were skipped because an
// open editor held unsaved or diverged edits.
type RelocateNoteBacklinksResult struct {
	RewrittenNotes map[string]string // clean abs path -> rewritten markdown content
	UpdatedPaths   []string          // sorted notebook-relative slash paths
	SkippedDirty   []string          // sorted notebook-relative slash paths
}

// RelocateHistory moves local version-history entries when a note or folder is
// renamed or moved outside RenameItem/MoveItem (e.g. plugin host.notes.rename).
func RelocateHistory(fromPath, toPath string, isDir bool) error {
	return relocateHistory(fromPath, toPath, isDir)
}

type noteBacklinkEntry struct {
	absPath        string
	dirAbs         string
	relSlash       string
	relNoExt       string
	relSlashLower  string
	relNoExtLower  string
	stem           string
}

type noteBacklinkCtx struct {
	nbRoot           string
	oldAbs           string
	newAbs           string
	oldRel           string
	newRel           string
	oldExt           string
	newExt           string
	oldRelNoExt      string
	newRelNoExt      string
	oldBase          string
	newBase          string
	oldStem          string
	newStem          string
	caseInsensitive  bool
	oldStemAmbiguous bool
	newStemAmbiguous bool
	otherNotes       []noteBacklinkEntry
}

// RelocateNoteBacklinks scans all visible Markdown notes in NotebookRoot and
// updates Markdown links, angle-bracket links, reference definitions, HTML
// <a href> links, and Obsidian wikilinks that pointed to OldAbs so they point
// to NewAbs. Fenced code blocks, inline backtick code spans, and HTML comments
// are strictly skipped. Ambiguous bare wikilinks are left untouched when other
// notes share the old note's stem, and dirty open notes are never overwritten.
func RelocateNoteBacklinks(opts RelocateNoteBacklinksOptions) RelocateNoteBacklinksResult {
	res := RelocateNoteBacklinksResult{
		RewrittenNotes: make(map[string]string),
		UpdatedPaths:   []string{},
		SkippedDirty:   []string{},
	}
	nbRoot := strings.TrimSpace(opts.NotebookRoot)
	oldAbs := strings.TrimSpace(opts.OldAbs)
	newAbs := strings.TrimSpace(opts.NewAbs)
	if nbRoot == "" || oldAbs == "" || newAbs == "" {
		return res
	}
	nbRoot = filepath.Clean(nbRoot)
	oldAbs = filepath.Clean(oldAbs)
	newAbs = filepath.Clean(newAbs)
	if oldAbs == newAbs || !isUnderDir(oldAbs, nbRoot) || !isUnderDir(newAbs, nbRoot) {
		return res
	}
	if !IsMarkdown(oldAbs) || !IsMarkdown(newAbs) {
		return res
	}

	oldRelOS, err := filepath.Rel(nbRoot, oldAbs)
	if err != nil || !filepath.IsLocal(oldRelOS) {
		return res
	}
	newRelOS, err := filepath.Rel(nbRoot, newAbs)
	if err != nil || !filepath.IsLocal(newRelOS) {
		return res
	}

	oldRel := filepath.ToSlash(oldRelOS)
	newRel := filepath.ToSlash(newRelOS)
	oldExt := markdownExtension(oldRel)
	if oldExt == "" {
		oldExt = filepath.Ext(oldRel)
	}
	newExt := markdownExtension(newRel)
	if newExt == "" {
		newExt = filepath.Ext(newRel)
	}
	oldRelNoExt := strings.TrimSuffix(oldRel, oldExt)
	newRelNoExt := strings.TrimSuffix(newRel, newExt)
	oldBase := path.Base(oldRel)
	newBase := path.Base(newRel)
	oldStem := strings.TrimSuffix(oldBase, oldExt)
	newStem := strings.TrimSuffix(newBase, newExt)

	newInfo, _ := os.Lstat(newAbs)
	ctx := noteBacklinkCtx{
		nbRoot:          nbRoot,
		oldAbs:          oldAbs,
		newAbs:          newAbs,
		oldRel:          oldRel,
		newRel:          newRel,
		oldExt:          oldExt,
		newExt:          newExt,
		oldRelNoExt:     oldRelNoExt,
		newRelNoExt:     newRelNoExt,
		oldBase:         oldBase,
		newBase:         newBase,
		oldStem:         oldStem,
		newStem:         newStem,
		caseInsensitive: detectCaseInsensitivePath(newAbs, newInfo),
	}

	// Pass 1: enumerate all other visible Markdown notes in the notebook and
	// detect whether oldStem or newStem collides with any other note's stem.
	_ = filepath.WalkDir(nbRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != nbRoot {
				if strings.HasPrefix(name, ".") || name == "node_modules" {
					return filepath.SkipDir
				}
				if _, ignored := opts.IgnoredDirs[name]; ignored {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || !IsMarkdown(p) {
			return nil
		}
		cleanP := filepath.Clean(p)
		if cleanP == newAbs || cleanP == oldAbs {
			return nil
		}
		if newInfo != nil {
			if fi, serr := os.Lstat(cleanP); serr == nil && os.SameFile(fi, newInfo) {
				return nil
			}
		}
		relOS, rerr := filepath.Rel(nbRoot, cleanP)
		if rerr != nil || !filepath.IsLocal(relOS) {
			return nil
		}
		relSlash := filepath.ToSlash(relOS)
		ext := markdownExtension(relSlash)
		if ext == "" {
			ext = filepath.Ext(relSlash)
		}
		relNoExt := strings.TrimSuffix(relSlash, ext)
		base := path.Base(relSlash)
		stem := strings.TrimSuffix(base, ext)
		if strings.EqualFold(stem, oldStem) {
			ctx.oldStemAmbiguous = true
		}
		if strings.EqualFold(stem, newStem) {
			ctx.newStemAmbiguous = true
		}
		ctx.otherNotes = append(ctx.otherNotes, noteBacklinkEntry{
			absPath:       cleanP,
			dirAbs:        filepath.Dir(cleanP),
			relSlash:      relSlash,
			relNoExt:      relNoExt,
			relSlashLower: strings.ToLower(relSlash),
			relNoExtLower: strings.ToLower(relNoExt),
			stem:          stem,
		})
		return nil
	})

	if len(ctx.otherNotes) == 0 {
		return res
	}

	needles := buildBacklinkNeedles(oldStem)

	// Pass 2: parse candidate notes and rewrite references pointing to OldAbs.
	for _, entry := range ctx.otherNotes {
		raw, err := os.ReadFile(entry.absPath)
		if err != nil || len(raw) == 0 || !utf8.Valid(raw) {
			continue
		}
		if len(needles) > 0 && !containsAnyNeedleFold(raw, needles) {
			continue
		}
		text := string(raw)
		refs := scanMarkdownNoteRefs(text)
		if len(refs) == 0 {
			continue
		}

		var edits []mdTextEdit
		for _, ref := range refs {
			if ref.kind == noteRefWiki {
				nextRaw, changed := rewriteWikiLinkRef(ref.raw, entry.dirAbs, &ctx)
				if changed && nextRaw != ref.raw {
					edits = append(edits, mdTextEdit{start: ref.start, end: ref.end, val: nextRaw})
				}
				continue
			}

			origPathPart, suffix, matched := resolveLocalNoteRef(entry.dirAbs, &ctx, ref.raw)
			if !matched {
				continue
			}
			nextRaw, changed := formatUpdatedNoteLinkRef(entry.dirAbs, &ctx, origPathPart, suffix, ref.kind)
			if changed && nextRaw != ref.raw {
				edits = append(edits, mdTextEdit{start: ref.start, end: ref.end, val: nextRaw})
			}
		}

		if len(edits) == 0 {
			continue
		}
		updated := applyReplacements(text, edits)
		if updated == text {
			continue
		}

		if opts.IsDirty != nil && opts.IsDirty(entry.absPath) {
			res.SkippedDirty = append(res.SkippedDirty, entry.relSlash)
			continue
		}

		if _, err := WriteNoteAtomic(entry.absPath, updated); err != nil {
			LogWarnf("rewrite note backlinks failed %s: %v", entry.absPath, err)
			continue
		}
		res.RewrittenNotes[entry.absPath] = updated
		res.UpdatedPaths = append(res.UpdatedPaths, entry.relSlash)
	}

	sort.Strings(res.UpdatedPaths)
	sort.Strings(res.SkippedDirty)
	return res
}

func detectCaseInsensitivePath(absPath string, info os.FileInfo) bool {
	if info == nil || absPath == "" {
		return false
	}
	dir := filepath.Dir(absPath)
	base := filepath.Base(absPath)
	alt := toggleFirstASCIILetter(base)
	if alt == "" || alt == base {
		return false
	}
	altInfo, err := os.Lstat(filepath.Join(dir, alt))
	if err != nil {
		return false
	}
	return os.SameFile(info, altInfo)
}

func toggleFirstASCIILetter(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 'a' - 'A'
			return string(b)
		}
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
			return string(b)
		}
	}
	return ""
}

func buildBacklinkNeedles(stem string) [][]byte {
	if stem == "" {
		return nil
	}
	seen := make(map[string]bool, 3)
	add := func(s string) {
		low := strings.ToLower(s)
		if low != "" && !seen[low] {
			seen[low] = true
		}
	}
	add(stem)
	add(encodeMarkdownDestPath(stem))
	add(url.PathEscape(stem))
	out := make([][]byte, 0, len(seen))
	for s := range seen {
		out = append(out, []byte(s))
	}
	return out
}

func containsAnyNeedleFold(raw []byte, needles [][]byte) bool {
	lower := bytes.ToLower(raw)
	for _, n := range needles {
		if len(n) > 0 && bytes.Contains(lower, n) {
			return true
		}
	}
	return false
}

func equalNotePath(a, b string, caseInsensitive bool) bool {
	if a == b {
		return true
	}
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}
	return false
}

func resolveLocalNoteRef(noteDir string, ctx *noteBacklinkCtx, raw string) (pathPart, suffix string, matched bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", "", false
	}
	pathPart = trimmed
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		pathPart = trimmed[:idx]
		suffix = trimmed[idx:]
	}
	if pathPart == "" || hasURIScheme(pathPart) || strings.HasPrefix(pathPart, "//") {
		return "", "", false
	}

	decoded := pathPart
	if u, err := url.PathUnescape(pathPart); err == nil {
		decoded = u
	}
	decoded = strings.ReplaceAll(decoded, `\`, "/")
	if decoded == "" || strings.HasPrefix(decoded, "//") || hasURIScheme(decoded) {
		return "", "", false
	}

	var candidate string
	if strings.HasPrefix(decoded, "/") {
		candidate = filepath.Join(ctx.nbRoot, filepath.FromSlash(strings.TrimLeft(decoded, "/")))
	} else {
		if noteDir == "" {
			return "", "", false
		}
		candidate = filepath.Join(noteDir, filepath.FromSlash(decoded))
	}
	candidate = filepath.Clean(candidate)
	if !isUnderDir(candidate, ctx.nbRoot) || !IsMarkdown(candidate) {
		return "", "", false
	}
	if !equalNotePath(candidate, ctx.oldAbs, ctx.caseInsensitive) {
		return "", "", false
	}
	return pathPart, suffix, true
}

func formatUpdatedNoteLinkRef(noteDir string, ctx *noteBacklinkCtx, origPathPart, suffix string, kind noteRefKind) (string, bool) {
	var targetSlash string
	if strings.HasPrefix(origPathPart, "/") {
		targetSlash = "/" + ctx.newRel
	} else {
		rel, err := filepath.Rel(noteDir, ctx.newAbs)
		if err != nil {
			return "", false
		}
		targetSlash = filepath.ToSlash(rel)
		if strings.HasPrefix(origPathPart, "./") && !strings.HasPrefix(targetSlash, "../") && !strings.HasPrefix(targetSlash, "./") {
			targetSlash = "./" + targetSlash
		}
	}

	encoded := encodeNoteRefPath(targetSlash, origPathPart, kind)
	if encoded == origPathPart {
		return "", false
	}
	return encoded + suffix, true
}

func encodeNoteRefPath(targetSlash, origPathPart string, kind noteRefKind) string {
	if usesFullPercentEncoding(origPathPart) {
		return escapePathSegments(targetSlash)
	}
	origUsedPct20 := strings.Contains(strings.ToLower(origPathPart), "%20")
	switch kind {
	case noteRefInline, noteRefDef:
		return encodeMarkdownDestPath(targetSlash)
	case noteRefInlineAngle, noteRefDefAngle:
		if origUsedPct20 {
			return encodeMarkdownDestPath(targetSlash)
		}
		return strings.ReplaceAll(targetSlash, ">", "%3E")
	case noteRefHTMLAttr:
		if origUsedPct20 || (!strings.ContainsAny(origPathPart, " \t") && strings.ContainsAny(targetSlash, " \t")) {
			return encodeMarkdownDestPath(targetSlash)
		}
		return targetSlash
	default:
		return encodeMarkdownDestPath(targetSlash)
	}
}

func usesFullPercentEncoding(orig string) bool {
	if !strings.ContainsRune(orig, '%') {
		return false
	}
	for i := 0; i < len(orig); i++ {
		if orig[i] >= 0x80 {
			return false
		}
	}
	decoded, err := url.PathUnescape(orig)
	if err != nil {
		return false
	}
	for i := 0; i < len(decoded); i++ {
		if decoded[i] >= 0x80 {
			return true
		}
	}
	return false
}

func escapePathSegments(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func rewriteWikiLinkRef(inner, noteDir string, ctx *noteBacklinkCtx) (string, bool) {
	// Split optional alias (`|alias` or escaped `\|alias` inside Markdown tables).
	aliasPart := ""
	beforeAlias := inner
	if pipeIdx := strings.IndexByte(inner, '|'); pipeIdx >= 0 {
		if pipeIdx > 0 && inner[pipeIdx-1] == '\\' {
			aliasPart = inner[pipeIdx-1:]
			beforeAlias = inner[:pipeIdx-1]
		} else {
			aliasPart = inner[pipeIdx:]
			beforeAlias = inner[:pipeIdx]
		}
	}

	// Split optional heading/block anchor (`#Heading` / `#^block`).
	anchorPart := ""
	targetRaw := beforeAlias
	if hashIdx := strings.IndexByte(beforeAlias, '#'); hashIdx >= 0 {
		anchorPart = beforeAlias[hashIdx:]
		targetRaw = beforeAlias[:hashIdx]
	}

	targetTrim := strings.TrimSpace(targetRaw)
	if targetTrim == "" {
		return "", false
	}

	norm := strings.ReplaceAll(targetTrim, `\`, "/")
	hadLeadingSlash := strings.HasPrefix(norm, "/")
	hadDotSlash := strings.HasPrefix(norm, "./")
	isRelPrefix := hadDotSlash || strings.HasPrefix(norm, "../")

	origExt := markdownExtension(norm)
	hadExt := origExt != ""
	normNoExt := norm
	if hadExt {
		normNoExt = strings.TrimSuffix(norm, origExt)
	}

	keepExt := hadExt || (!HasHiddenExtension(ctx.newRel) && !strings.EqualFold(ctx.newExt, ctx.oldExt))
	formatWithExtChoice := func(relSlash string) string {
		if keepExt {
			return relSlash
		}
		ext := markdownExtension(relSlash)
		if ext != "" {
			return strings.TrimSuffix(relSlash, ext)
		}
		return relSlash
	}

	// Case 1: explicit relative wikilink (`[[./foo]]`, `[[../sub/foo]]`).
	if isRelPrefix {
		relCheck := norm
		if !hadExt {
			relCheck = normNoExt + ctx.oldExt
		}
		cand := filepath.Clean(filepath.Join(noteDir, filepath.FromSlash(relCheck)))
		if !isUnderDir(cand, ctx.nbRoot) || !equalNotePath(cand, ctx.oldAbs, ctx.caseInsensitive) {
			return "", false
		}
		nextRelOS, err := filepath.Rel(noteDir, ctx.newAbs)
		if err != nil {
			return "", false
		}
		nextTarget := formatWithExtChoice(filepath.ToSlash(nextRelOS))
		if hadDotSlash && !strings.HasPrefix(nextTarget, "../") && !strings.HasPrefix(nextTarget, "./") {
			nextTarget = "./" + nextTarget
		}
		nextInner := nextTarget + anchorPart + aliasPart
		return nextInner, nextInner != inner
	}

	// Case 2: path-qualified wikilink (`[[sub/foo]]`, `[[/sub/foo.md]]`).
	if strings.Contains(norm, "/") {
		stripped := strings.TrimLeft(norm, "/")
		cleanTarget := path.Clean(stripped)
		if cleanTarget == "." || cleanTarget == ".." || strings.HasPrefix(cleanTarget, "../") {
			return "", false
		}
		cleanNoExt := cleanTarget
		if hadExt {
			cleanNoExt = strings.TrimSuffix(cleanTarget, origExt)
		}

		// 2a. Exact notebook-root-relative path match.
		exactMatch := false
		if hadExt {
			exactMatch = equalNotePath(cleanTarget, ctx.oldRel, ctx.caseInsensitive)
		} else {
			exactMatch = equalNotePath(cleanNoExt, ctx.oldRelNoExt, ctx.caseInsensitive)
		}
		if exactMatch {
			nextTarget := ctx.newRelNoExt
			if keepExt {
				nextTarget = ctx.newRel
			}
			if hadLeadingSlash {
				nextTarget = "/" + nextTarget
			}
			nextInner := nextTarget + anchorPart + aliasPart
			return nextInner, nextInner != inner
		}

		// 2b. Relative subpath from noteDir when note is inside a subfolder and no
		// root-level note claims the same path.
		if !hadLeadingSlash && noteDir != ctx.nbRoot {
			checkRel := cleanTarget
			if !hadExt {
				checkRel = cleanNoExt + ctx.oldExt
			}
			cand := filepath.Clean(filepath.Join(noteDir, filepath.FromSlash(checkRel)))
			if isUnderDir(cand, ctx.nbRoot) && equalNotePath(cand, ctx.oldAbs, ctx.caseInsensitive) && !hasOtherExactPath(ctx, cleanTarget, cleanNoExt, hadExt) {
				nextTarget := ctx.newRelNoExt
				if keepExt {
					nextTarget = ctx.newRel
				}
				if isUnderDir(ctx.newAbs, noteDir) {
					if relOS, err := filepath.Rel(noteDir, ctx.newAbs); err == nil && filepath.IsLocal(relOS) {
						nextTarget = formatWithExtChoice(filepath.ToSlash(relOS))
					}
				}
				nextInner := nextTarget + anchorPart + aliasPart
				return nextInner, nextInner != inner
			}
		}

		// 2c. Unique path-suffix match (e.g. `[[b/foo]]` for `a/b/foo.md`).
		if !hadLeadingSlash && matchesUniquePathSuffix(ctx, cleanTarget, cleanNoExt, hadExt) {
			nextTarget := ctx.newRelNoExt
			if keepExt {
				nextTarget = ctx.newRel
			}
			nextInner := nextTarget + anchorPart + aliasPart
			return nextInner, nextInner != inner
		}
		return "", false
	}

	// Case 3: bare wikilink (`[[foo]]`, `[[foo|Alias]]`, `[[foo.md]]`).
	matched := false
	if hadExt {
		matched = equalNotePath(norm, ctx.oldBase, ctx.caseInsensitive)
	} else {
		matched = equalNotePath(norm, ctx.oldStem, ctx.caseInsensitive)
	}
	if !matched {
		return "", false
	}
	// Same-name disambiguation protection: never rewrite an ambiguous bare
	// wikilink when another note in the notebook shares the old stem.
	if ctx.oldStemAmbiguous {
		return "", false
	}

	var nextTarget string
	if ctx.newStemAmbiguous {
		if keepExt {
			nextTarget = ctx.newRel
		} else {
			nextTarget = ctx.newRelNoExt
		}
	} else {
		if keepExt {
			nextTarget = ctx.newBase
		} else {
			nextTarget = ctx.newStem
		}
	}
	nextInner := nextTarget + anchorPart + aliasPart
	return nextInner, nextInner != inner
}

func hasOtherExactPath(ctx *noteBacklinkCtx, cleanTarget, cleanNoExt string, hadExt bool) bool {
	for _, n := range ctx.otherNotes {
		if hadExt {
			if equalNotePath(n.relSlash, cleanTarget, ctx.caseInsensitive) {
				return true
			}
		} else if equalNotePath(n.relNoExt, cleanNoExt, ctx.caseInsensitive) {
			return true
		}
	}
	return false
}

func matchesUniquePathSuffix(ctx *noteBacklinkCtx, cleanTarget, cleanNoExt string, hadExt bool) bool {
	suffix := "/" + strings.ToLower(cleanNoExt)
	oldVal := strings.ToLower(ctx.oldRelNoExt)
	if hadExt {
		suffix = "/" + strings.ToLower(cleanTarget)
		oldVal = strings.ToLower(ctx.oldRel)
	}
	if !strings.HasSuffix(oldVal, suffix) {
		return false
	}
	for _, n := range ctx.otherNotes {
		cand := n.relNoExtLower
		if hadExt {
			cand = n.relSlashLower
		}
		if cand == strings.TrimPrefix(suffix, "/") || strings.HasSuffix(cand, suffix) {
			return false
		}
	}
	return true
}

// --- Code-fence, inline-code, and HTML-comment aware Markdown note reference scanner ---

type noteRefKind uint8

const (
	noteRefInline noteRefKind = iota
	noteRefInlineAngle
	noteRefDef
	noteRefDefAngle
	noteRefHTMLAttr
	noteRefWiki
)

type noteRefSpan struct {
	start int
	end   int
	raw   string
	kind  noteRefKind
}

func mapMDRefKind(k mdRefKind) noteRefKind {
	switch k {
	case mdRefInlineAngle:
		return noteRefInlineAngle
	case mdRefDef:
		return noteRefDef
	case mdRefDefAngle:
		return noteRefDefAngle
	case mdRefHTMLAttr:
		return noteRefHTMLAttr
	default:
		return noteRefInline
	}
}

func scanMarkdownNoteRefs(text string) []noteRefSpan {
	n := len(text)
	if n == 0 {
		return nil
	}
	var refs []noteRefSpan
	i := skipYAMLFrontmatter(text)

	inFence := false
	var fenceChar byte
	fenceLen := 0

	atLineStart := i == 0 || text[i-1] == '\n'

	for i < n {
		if atLineStart {
			lineEnd := i
			for lineEnd < n && text[lineEnd] != '\n' {
				lineEnd++
			}
			line := text[i:lineEnd]
			trimmed := strings.TrimRight(line, "\r")

			if fc, fl, ok := parseFenceLine(trimmed); ok {
				if !inFence {
					inFence = true
					fenceChar = fc
					fenceLen = fl
				} else if fc == fenceChar && fl >= fenceLen && strings.TrimSpace(strings.TrimLeft(strings.TrimLeft(trimmed, " "), string(fc))) == "" {
					inFence = false
				}
				i = lineEnd
				if i < n && text[i] == '\n' {
					i++
				}
				atLineStart = true
				continue
			}

			if inFence {
				i = lineEnd
				if i < n && text[i] == '\n' {
					i++
				}
				atLineStart = true
				continue
			}

			if span, nextPos, ok := parseMarkdownRefDef(text, i); ok {
				refs = append(refs, noteRefSpan{
					start: span.start,
					end:   span.end,
					raw:   span.raw,
					kind:  mapMDRefKind(span.kind),
				})
				i = nextPos
				atLineStart = i > 0 && text[i-1] == '\n'
				continue
			}
			atLineStart = false
		}

		ch := text[i]
		switch ch {
		case '\n':
			i++
			atLineStart = true
		case '\\':
			if i+1 < n {
				i += 2
			} else {
				i++
			}
		case '`':
			ticks := 0
			for i+ticks < n && text[i+ticks] == '`' {
				ticks++
			}
			closePos := findClosingBackticks(text, i+ticks, ticks)
			if closePos >= 0 {
				i = closePos
			} else {
				i += ticks
			}
		case '!':
			if i+2 < n && text[i+1] == '[' && text[i+2] == '[' {
				if span, nextPos, ok := parseWikiLink(text, i+1); ok {
					refs = append(refs, span)
					i = nextPos
					continue
				}
			}
			if i+1 < n && text[i+1] == '[' {
				if span, _, _, nextPos, ok := parseMarkdownInlineLink(text, i+1); ok {
					refs = append(refs, noteRefSpan{
						start: span.start,
						end:   span.end,
						raw:   span.raw,
						kind:  mapMDRefKind(span.kind),
					})
					i = nextPos
					continue
				}
			}
			i++
		case '[':
			if i+1 < n && text[i+1] == '[' {
				if span, nextPos, ok := parseWikiLink(text, i); ok {
					refs = append(refs, span)
					i = nextPos
					continue
				}
			}
			if span, labelStart, labelEnd, nextPos, ok := parseMarkdownInlineLink(text, i); ok {
				if labelEnd > labelStart {
					inner := scanMarkdownNoteRefs(text[labelStart:labelEnd])
					for _, in := range inner {
						in.start += labelStart
						in.end += labelStart
						refs = append(refs, in)
					}
				}
				refs = append(refs, noteRefSpan{
					start: span.start,
					end:   span.end,
					raw:   span.raw,
					kind:  mapMDRefKind(span.kind),
				})
				i = nextPos
				continue
			}
			i++
		case '<':
			if strings.HasPrefix(text[i:], "<!--") {
				endRel := strings.Index(text[i+4:], "-->")
				if endRel < 0 {
					return refs
				}
				i = i + 4 + endRel + 3
				continue
			}
			if attrSpans, nextPos, ok := parseHTMLMediaTag(text, i); ok {
				for _, span := range attrSpans {
					refs = append(refs, noteRefSpan{
						start: span.start,
						end:   span.end,
						raw:   span.raw,
						kind:  mapMDRefKind(span.kind),
					})
				}
				i = nextPos
				continue
			}
			i++
		default:
			i++
		}
	}
	return refs
}

// parseWikiLink parses Obsidian-style [[target]] / [[target#anchor|alias]] starting at the first '['.
func parseWikiLink(text string, open int) (noteRefSpan, int, bool) {
	n := len(text)
	if open+3 >= n || text[open] != '[' || text[open+1] != '[' {
		return noteRefSpan{}, 0, false
	}
	start := open + 2
	for k := start; k < n; k++ {
		c := text[k]
		if c == '\n' || c == '\r' || c == '[' {
			return noteRefSpan{}, 0, false
		}
		if c == ']' {
			if k+1 < n && text[k+1] == ']' {
				// Avoid misparsing `[[label]](url)` where a markdown link has `[label]` as its text.
				if k+2 < n && text[k+2] == '(' {
					return noteRefSpan{}, 0, false
				}
				inner := text[start:k]
				if strings.TrimSpace(inner) == "" {
					return noteRefSpan{}, 0, false
				}
				return noteRefSpan{
					start: start,
					end:   k,
					raw:   inner,
					kind:  noteRefWiki,
				}, k + 2, true
			}
			return noteRefSpan{}, 0, false
		}
	}
	return noteRefSpan{}, 0, false
}
