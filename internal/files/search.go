package files

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"block/internal/fuzzy"
	"block/internal/model"
	"block/internal/theme"
)

const (
	maxSearchFileBytes = 4 * 1024 * 1024
	maxSearchHits      = 500
	snippetBeforeRunes = 24
	snippetAfterRunes  = 56
	searchCtxCheckStep = 65536
)

type rankedSearchHit struct {
	hit        model.SearchHit
	titleMatch bool
	titleTier  uint8
	titleStart int
	titleScore int
	bodyTier   uint8
}

type searchQuerySpec struct {
	raw             string
	folded          string
	isASCII         bool
	pinyinBody      bool
	pinyinMatcher   *fuzzy.BodyPinyinMatcher
	kmpLPS          []int
	rawTokens       []string
	foldedTokens    []string
	tokenASCII      []bool
	tokenPinyinBody []bool
	tokenPinyin     []*fuzzy.BodyPinyinMatcher
	tokenLPS        [][]int
}

func compileSearchQuery(q string) searchQuerySpec {
	foldedQ := fuzzy.FoldString(q)
	isASCII := fuzzy.IsASCII(foldedQ)
	pyMatcher, pyOK := fuzzy.CompileBodyPinyin(q)
	spec := searchQuerySpec{
		raw:           q,
		folded:        foldedQ,
		isASCII:       isASCII,
		pinyinBody:    pyOK,
		pinyinMatcher: pyMatcher,
	}
	if isASCII && len(foldedQ) >= 8 {
		spec.kmpLPS = buildKMPTable(foldedQ)
	}
	rawTokens := strings.Fields(q)
	if len(rawTokens) > 1 {
		seen := make(map[string]bool, len(rawTokens))
		for _, rt := range rawTokens {
			ft := fuzzy.FoldString(rt)
			if ft == "" || seen[ft] {
				continue
			}
			seen[ft] = true
			tokASCII := fuzzy.IsASCII(ft)
			tpy, tpyOK := fuzzy.CompileBodyPinyin(rt)
			spec.rawTokens = append(spec.rawTokens, rt)
			spec.foldedTokens = append(spec.foldedTokens, ft)
			spec.tokenASCII = append(spec.tokenASCII, tokASCII)
			spec.tokenPinyinBody = append(spec.tokenPinyinBody, tpyOK)
			spec.tokenPinyin = append(spec.tokenPinyin, tpy)
			if tokASCII && len(ft) >= 8 {
				spec.tokenLPS = append(spec.tokenLPS, buildKMPTable(ft))
			} else {
				spec.tokenLPS = append(spec.tokenLPS, nil)
			}
		}
	}
	return spec
}

func buildKMPTable(pattern string) []int {
	n := len(pattern)
	lps := make([]int, n)
	length := 0
	for i := 1; i < n; {
		if pattern[i] == pattern[length] {
			length++
			lps[i] = length
			i++
		} else if length != 0 {
			length = lps[length-1]
		} else {
			lps[i] = 0
			i++
		}
	}
	return lps
}

// SearchNotebooks walks each root notebook directory and performs a
// case-insensitive search across note titles and bodies while respecting
// ScanOptions and theme.IsSearchFolderIgnored.
func SearchNotebooks(roots []string, query string, opts ScanOptions) ([]model.SearchHit, error) {
	return SearchNotebooksContext(context.Background(), roots, query, opts)
}

// SearchNotebooksContext is like SearchNotebooks but stops walking early when ctx is cancelled.
// It uses the in-memory search index and multi-core SIMD scanning so searches return in milliseconds.
func SearchNotebooksContext(ctx context.Context, roots []string, query string, opts ScanOptions) ([]model.SearchHit, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	spec := compileSearchQuery(q)
	if spec.folded == "" {
		return nil, nil
	}

	seenRoots := make(map[string]bool, len(roots))
	var combined []*indexedFile
	var seenFiles map[string]bool
	multiRoot := len(roots) > 1
	if multiRoot {
		seenFiles = make(map[string]bool)
	}

	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		cleanRoot := filepath.Clean(root)
		if seenRoots[cleanRoot] {
			continue
		}
		seenRoots[cleanRoot] = true
		if theme.IsSearchFolderIgnored(cleanRoot) {
			continue
		}
		rootFiles, err := defaultSearchIdx.getOrBuildRoot(ctx, cleanRoot, opts)
		if err != nil {
			return nil, err
		}
		if !multiRoot {
			combined = rootFiles
			break
		}
		for _, f := range rootFiles {
			if f == nil || seenFiles[f.path] {
				continue
			}
			seenFiles[f.path] = true
			combined = append(combined, f)
		}
	}

	return searchIndexedFiles(ctx, combined, spec)
}

func matchTitleOrPath(stem, relStem string, spec searchQuerySpec) (matched bool, tier uint8, start int, score int) {
	if ranges := fuzzy.FindFoldRanges(stem, spec.raw); len(ranges) > 0 {
		titleStart, titleEnd := ranges[0][0], ranges[0][1]
		if titleStart == 0 && titleEnd == len(stem) {
			return true, 0, 0, 10000
		}
		if titleStart == 0 {
			return true, 1, 0, 8000
		}
		return true, 2, titleStart, 6000
	}

	if sc, ok := fuzzy.Score(spec.raw, []string{stem}, nil, false); ok {
		if sc >= 4900 || (len(spec.foldedTokens) > 1 && sc >= 3500) {
			return true, 3, 0, sc
		}
		return true, 4, 0, sc
	}

	if relStem != stem {
		if ranges := fuzzy.FindFoldRanges(relStem, spec.raw); len(ranges) > 0 {
			// Literal relative-path match (e.g. "path/apple" in "zz/path/apple") ranks above loose fuzzy path hits.
			pos := utf8.RuneCountInString(relStem[:ranges[0][0]])
			return true, 3, 0, 5000 - min(pos*2, 400)
		}
		if len(spec.foldedTokens) > 1 || strings.Contains(spec.raw, "/") || len(fuzzy.FindPinyinRanges(relStem, spec.raw)) > 0 {
			if sc, ok := fuzzy.Score(spec.raw, []string{relStem}, nil, false); ok {
				return true, 5, 0, sc
			}
		}
	}

	return false, 0, 0, 0
}

func inspectSearchDataSlow(
	ctx context.Context,
	data []byte,
	hasASCIIFoldNonASCII, hasCaseFoldNonASCII bool,
	hanInitialMask uint32,
	fullPath, stem, notebook, cachedFirstLine string,
	titleMatched bool,
	titleTier uint8,
	titleStart, titleScore int,
	spec searchQuerySpec,
	skipBody bool,
) (rankedSearchHit, bool, error) {
	if err := ctx.Err(); err != nil {
		return rankedSearchHit{}, false, err
	}
	if !titleMatched && skipBody {
		return rankedSearchHit{}, false, nil
	}

	matchLine, matchColumn := 0, 0
	var lineSnippet string
	var mStart, mEnd int
	bodyMatched := false
	var bodyTier uint8

	if len(data) > 0 && (!skipBody || titleMatched) {
		multiTok := len(spec.foldedTokens) > 1
		canPinyinWhole := spec.pinyinMatcher != nil && spec.pinyinMatcher.CanMatchHanInitialMask(hanInitialMask)
		// Fast whole-file pre-check for multi-token queries: every token must appear
		// somewhere in the file (either literally or via body pinyin when the file has Han).
		canMatchMulti := multiTok
		if multiTok {
			for ti, ft := range spec.foldedTokens {
				rawTok := spec.rawTokens[ti]
				if spec.tokenASCII[ti] && !hasASCIIFoldNonASCII {
					pos, err := indexFoldASCIIBytesCtx(ctx, data, ft, spec.tokenLPS[ti])
					if err != nil {
						return rankedSearchHit{}, false, err
					}
					if pos < 0 && !(spec.tokenPinyin[ti] != nil && spec.tokenPinyin[ti].CanMatchHanInitialMask(hanInitialMask)) {
						canMatchMulti = false
						break
					}
				} else if !spec.tokenASCII[ti] && !hasCaseFoldNonASCII && rawTok == ft {
					if bytes.Index(data, []byte(rawTok)) < 0 {
						canMatchMulti = false
						break
					}
				}
			}
		}
		if !canMatchMulti && !canPinyinWhole {
			goto doneBody
		}
		var (
			hasSameLine    bool
			sameLineNum    int
			sameLineCol    int
			sameLineRanges [][2]int
			sameLineBytes  []byte
			sameLineUsedPy bool

			hasFirstTok   bool
			firstTokLine  int
			firstTokCol   int
			firstTokEnd   int
			firstTokBytes []byte
			seenTokens    []bool
			seenCount     int
			seenUsedPy    bool

			hasPinyinLine  bool
			pinyinLineNum  int
			pinyinLineCol  int
			pinyinLineEnd  int
			pinyinLineByte []byte
		)
		if canMatchMulti {
			seenTokens = make([]bool, len(spec.foldedTokens))
		}

		rest := data
		lineNum := 0
		for {
			lineNum++
			if lineNum&255 == 0 {
				if err := ctx.Err(); err != nil {
					return rankedSearchHit{}, false, err
				}
			}
			var lineBytes []byte
			nl := bytes.IndexByte(rest, '\n')
			if nl >= 0 {
				lineBytes = rest[:nl]
				rest = rest[nl+1:]
			} else {
				lineBytes = rest
			}
			if len(lineBytes) > 0 && lineBytes[len(lineBytes)-1] == '\r' {
				lineBytes = lineBytes[:len(lineBytes)-1]
			}
			if !hasPinyinLine && canPinyinWhole && len(lineBytes) > 0 {
				ps, pe, pok, perr := spec.pinyinMatcher.FindFirstInLine(ctx, lineBytes)
				if perr != nil {
					return rankedSearchHit{}, false, perr
				}
				if pok {
					hasPinyinLine = true
					pinyinLineNum = lineNum
					pinyinLineCol = ps
					pinyinLineEnd = pe
					pinyinLineByte = lineBytes
					if !canMatchMulti {
						break
					}
				}
			}
			if canMatchMulti && len(lineBytes) > 0 {
				lineAll := !hasSameLine || sameLineUsedPy
				lineUsedPy := false
				firstStart, firstEnd := -1, 0
				var curLineRanges [][2]int
				if lineAll {
					curLineRanges = make([][2]int, 0, len(spec.foldedTokens))
				}
				for ti, ft := range spec.foldedTokens {
					var ts, te int
					var tokOK bool
					var tokErr error
					rawTok := spec.rawTokens[ti]
					if spec.tokenASCII[ti] && !hasASCIIFoldNonASCII {
						pos, err := indexFoldASCIIBytesCtx(ctx, lineBytes, ft, spec.tokenLPS[ti])
						if err != nil {
							return rankedSearchHit{}, false, err
						}
						if pos >= 0 {
							ts, te, tokOK = pos, pos+len(ft), true
						}
					} else if !spec.tokenASCII[ti] && !hasCaseFoldNonASCII && rawTok == ft {
						if pos := bytes.Index(lineBytes, []byte(rawTok)); pos >= 0 {
							ts, te, tokOK = pos, pos+len(rawTok), true
						}
					} else {
						ts, te, tokOK, tokErr = findFoldMatchBytesCtx(ctx, lineBytes, rawTok, ft, spec.tokenASCII[ti], spec.tokenLPS[ti])
						if tokErr != nil {
							return rankedSearchHit{}, false, tokErr
						}
					}
					tokPy := false
					if !tokOK && spec.tokenPinyin[ti] != nil && spec.tokenPinyin[ti].CanMatchHanInitialMask(hanInitialMask) {
						ts, te, tokOK, tokErr = spec.tokenPinyin[ti].FindFirstInLine(ctx, lineBytes)
						if tokErr != nil {
							return rankedSearchHit{}, false, tokErr
						}
						tokPy = tokOK
					}
					if tokOK {
						if !seenTokens[ti] {
							seenTokens[ti] = true
							seenCount++
						}
						if tokPy {
							lineUsedPy = true
							seenUsedPy = true
						}
						if firstStart < 0 || ts < firstStart {
							firstStart, firstEnd = ts, te
						}
						if lineAll {
							curLineRanges = append(curLineRanges, [2]int{ts, te})
						}
					} else {
						lineAll = false
					}
				}
				if lineAll && firstStart >= 0 && (!hasSameLine || (sameLineUsedPy && !lineUsedPy)) {
					hasSameLine = true
					sameLineNum = lineNum
					sameLineCol = firstStart
					sameLineRanges = curLineRanges
					sameLineBytes = lineBytes
					sameLineUsedPy = lineUsedPy
					if !sameLineUsedPy {
						// Best possible tier-1 multi-token match found; no need to scan further lines.
						break
					}
				}
				if !hasFirstTok && firstStart >= 0 {
					hasFirstTok = true
					firstTokLine = lineNum
					firstTokCol = firstStart
					firstTokEnd = firstEnd
					firstTokBytes = lineBytes
				}
			}
			if nl < 0 {
				break
			}
		}

		if canMatchMulti && hasSameLine && !sameLineUsedPy {
			bodyMatched = true
			bodyTier = 1
			matchLine, matchColumn = sameLineNum, sameLineCol
			lineSnippet = snippetAroundRanges(string(sameLineBytes), sameLineRanges)
			if ranges := FindBodyHighlights(lineSnippet, spec.raw); len(ranges) > 0 {
				mStart, mEnd = ranges[0][0], ranges[0][1]
			}
		} else if canMatchMulti && seenCount == len(spec.foldedTokens) && hasFirstTok && !seenUsedPy {
			bodyMatched = true
			bodyTier = 2
			matchLine, matchColumn = firstTokLine, firstTokCol
			lineSnippet = snippetAround(string(firstTokBytes), firstTokCol, firstTokEnd)
			if ranges := FindBodyHighlights(lineSnippet, spec.raw); len(ranges) > 0 {
				mStart, mEnd = ranges[0][0], ranges[0][1]
			}
		} else if hasPinyinLine {
			bodyMatched = true
			bodyTier = 3
			matchLine, matchColumn = pinyinLineNum, pinyinLineCol
			lineSnippet = snippetAround(string(pinyinLineByte), pinyinLineCol, pinyinLineEnd)
			if ranges := FindBodyHighlights(lineSnippet, spec.raw); len(ranges) > 0 {
				mStart, mEnd = ranges[0][0], ranges[0][1]
			}
		} else if canMatchMulti && hasSameLine {
			bodyMatched = true
			bodyTier = 3
			matchLine, matchColumn = sameLineNum, sameLineCol
			lineSnippet = snippetAroundRanges(string(sameLineBytes), sameLineRanges)
			if ranges := FindBodyHighlights(lineSnippet, spec.raw); len(ranges) > 0 {
				mStart, mEnd = ranges[0][0], ranges[0][1]
			}
		} else if canMatchMulti && seenCount == len(spec.foldedTokens) && hasFirstTok {
			bodyMatched = true
			bodyTier = 4
			matchLine, matchColumn = firstTokLine, firstTokCol
			lineSnippet = snippetAround(string(firstTokBytes), firstTokCol, firstTokEnd)
			if ranges := FindBodyHighlights(lineSnippet, spec.raw); len(ranges) > 0 {
				mStart, mEnd = ranges[0][0], ranges[0][1]
			}
		}
	}
doneBody:

	if !titleMatched && !bodyMatched {
		return rankedSearchHit{}, false, nil
	}

	if !bodyMatched {
		if cachedFirstLine != "" {
			lineSnippet = cachedFirstLine
		} else {
			lineSnippet = firstContentLineBytes(data)
		}
	}

	return rankedSearchHit{
		hit: model.SearchHit{
			Path:       fullPath,
			Notebook:   notebook,
			Title:      stem,
			TitleMatch: titleMatched,
			Query:      spec.raw,
			Line:       matchLine,
			Column:     matchColumn,
			Snippet:    lineSnippet,
			MatchStart: mStart,
			MatchEnd:   mEnd,
		},
		titleMatch: titleMatched,
		titleTier:  titleTier,
		titleStart: titleStart,
		titleScore: titleScore,
		bodyTier:   bodyTier,
	}, true, nil
}

func firstNonASCIIByte(b []byte) int {
	for i, c := range b {
		if c >= utf8.RuneSelf {
			return i
		}
	}
	return -1
}

func findFoldMatchBytesCtx(ctx context.Context, line []byte, rawNeedle, foldedNeedle string, needleIsASCII bool, lps []int) (int, int, bool, error) {
	if len(foldedNeedle) == 0 || len(line) == 0 {
		return 0, 0, false, nil
	}
	nonASCIIIdx := firstNonASCIIByte(line)
	if nonASCIIIdx < 0 {
		if !needleIsASCII {
			return 0, 0, false, nil
		}
		idx, err := indexFoldASCIIBytesCtx(ctx, line, foldedNeedle, lps)
		if err != nil {
			return 0, 0, false, err
		}
		if idx >= 0 {
			return idx, idx + len(foldedNeedle), true, nil
		}
		return 0, 0, false, nil
	}

	// For ASCII-folded queries, scan the pure-ASCII prefix first in O(N) zero-alloc time:
	// an early match before the first non-ASCII byte is guaranteed to be the earliest match
	// and avoids folding megabytes of trailing text just because a non-ASCII rune appears later.
	if needleIsASCII && nonASCIIIdx >= len(foldedNeedle) {
		idx, err := indexFoldASCIIBytesCtx(ctx, line[:nonASCIIIdx], foldedNeedle, lps)
		if err != nil {
			return 0, 0, false, err
		}
		if idx >= 0 {
			return idx, idx + len(foldedNeedle), true, nil
		}
	}

	// Only fold the tail starting from (nonASCIIIdx - overlap) when the pure-ASCII prefix missed.
	tailStart := 0
	if needleIsASCII && nonASCIIIdx > 0 {
		tailStart = max(0, nonASCIIIdx-len(foldedNeedle)+1)
	}
	s, e, ok, err := fuzzy.FindFirstFoldRangeCtx(ctx, string(line[tailStart:]), rawNeedle)
	if err != nil || !ok {
		return 0, 0, false, err
	}
	return tailStart + s, tailStart + e, true, nil
}

func indexFoldASCIIBytesCtx(ctx context.Context, hay []byte, foldedNeedle string, lps []int) (int, error) {
	nLen := len(foldedNeedle)
	if nLen == 0 {
		return 0, nil
	}
	hLen := len(hay)
	if hLen < nLen {
		return -1, nil
	}

	// Linear-time KMP for longer patterns prevents quadratic slowdown on adversarial long lines.
	if len(lps) == nLen {
		j := 0
		for i := 0; i < hLen; {
			if i&(searchCtxCheckStep-1) == 0 {
				if err := ctx.Err(); err != nil {
					return -1, err
				}
			}
			c := hay[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c == foldedNeedle[j] {
				i++
				j++
				if j == nLen {
					return i - nLen, nil
				}
			} else if j != 0 {
				j = lps[j-1]
			} else {
				i++
			}
		}
		return -1, nil
	}

	firstLo := foldedNeedle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	limit := hLen - nLen
	checkAt := func(i int) bool {
		for j := 1; j < nLen; j++ {
			hc := hay[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 'a' - 'A'
			}
			if hc != foldedNeedle[j] {
				return false
			}
		}
		return true
	}

	// SIMD-accelerated bytes.IndexByte cursor: each byte is scanned at most once per case.
	if firstLo == firstHi {
		pos := 0
		for pos <= limit {
			if err := ctx.Err(); err != nil {
				return -1, err
			}
			rel := bytes.IndexByte(hay[pos:limit+1], firstLo)
			if rel < 0 {
				return -1, nil
			}
			i := pos + rel
			if checkAt(i) {
				return i, nil
			}
			pos = i + 1
		}
		return -1, nil
	}

	scanSlice := hay[:limit+1]
	nextLo := bytes.IndexByte(scanSlice, firstLo)
	nextHi := bytes.IndexByte(scanSlice, firstHi)
	checks := 0
	for nextLo >= 0 || nextHi >= 0 {
		checks++
		if checks&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return -1, err
			}
		}
		var i int
		if nextLo >= 0 && (nextHi < 0 || nextLo <= nextHi) {
			i = nextLo
			if i+1 <= limit {
				if rel := bytes.IndexByte(scanSlice[i+1:], firstLo); rel >= 0 {
					nextLo = i + 1 + rel
				} else {
					nextLo = -1
				}
			} else {
				nextLo = -1
			}
		} else {
			i = nextHi
			if i+1 <= limit {
				if rel := bytes.IndexByte(scanSlice[i+1:], firstHi); rel >= 0 {
					nextHi = i + 1 + rel
				} else {
					nextHi = -1
				}
			} else {
				nextHi = -1
			}
		}
		if checkAt(i) {
			return i, nil
		}
	}
	return -1, nil
}

func nextLineByteSlice(b []byte) (line, rest []byte, hasMore bool) {
	if nl := bytes.IndexByte(b, '\n'); nl >= 0 {
		line = b[:nl]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		return line, b[nl+1:], true
	}
	if len(b) > 0 && b[len(b)-1] == '\r' {
		b = b[:len(b)-1]
	}
	return b, nil, false
}

func firstContentLineBytes(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	rest := data
	if first, afterFirst, hasMore := nextLineByteSlice(data); hasMore && len(bytes.TrimSpace(first)) == 3 && bytes.Equal(bytes.TrimSpace(first), []byte("---")) {
		scan := afterFirst
		for {
			line, next, more := nextLineByteSlice(scan)
			if bytes.Equal(bytes.TrimSpace(line), []byte("---")) {
				if more {
					rest = next
				} else {
					rest = nil
				}
				break
			}
			if !more {
				break
			}
			scan = next
		}
	}
	for len(rest) > 0 {
		line, next, more := nextLineByteSlice(rest)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			trimmed = bytes.TrimSpace(bytes.TrimLeft(trimmed, "#"))
			if len(trimmed) > 0 {
				end := 0
				for count := 0; count < 70 && end < len(trimmed); count++ {
					_, size := utf8.DecodeRune(trimmed[end:])
					end += size
				}
				return string(trimmed[:end])
			}
		}
		if !more {
			break
		}
		rest = next
	}
	return ""
}

// FindFoldMatches returns all non-overlapping case-folded byte ranges [start, end]
// of needle in text that align with UTF-8 rune boundaries.
func FindFoldMatches(text, needle string) [][2]int {
	return fuzzy.FindFoldRanges(text, needle)
}

// FindTitleHighlights returns merged UTF-8 byte ranges in title matching query:
// exact substring first, then multi-token/delimiter substrings, then fuzzy subsequence ranges.
func FindTitleHighlights(title, query string) [][2]int {
	return fuzzy.HighlightRanges(title, query)
}

// FindBodyHighlights returns merged UTF-8 byte ranges in text matching query:
// exact substring first, then multi-token (literal or body-pinyin), then strict body-pinyin
// (never char-level fuzzy).
func FindBodyHighlights(text, query string) [][2]int {
	q := strings.TrimSpace(query)
	if q == "" || text == "" {
		return nil
	}
	if exact := FindFoldMatches(text, q); len(exact) > 0 {
		return exact
	}
	if toks := findTokenFoldMatches(text, q); len(toks) > 0 {
		return toks
	}
	return fuzzy.FindBodyPinyinRanges(text, q)
}

func findTokenFoldMatches(text, query string) [][2]int {
	tokens := strings.Fields(query)
	if len(tokens) <= 1 {
		return nil
	}
	var all [][2]int
	for _, tok := range tokens {
		if r := FindFoldMatches(text, tok); len(r) > 0 {
			all = append(all, r...)
		} else if r := fuzzy.FindBodyPinyinRanges(text, tok); len(r) > 0 {
			all = append(all, r...)
		}
	}
	return fuzzy.MergeRanges(all)
}

// ResolveSearchMatch revalidates a search result against the open note. If edits
// moved the match, prefer the occurrence nearest its original line and column:
// exact phrase first, then lines containing all query tokens, then any token or body-pinyin match.
func ResolveSearchMatch(text string, hit model.SearchHit) (line, column int) {
	if hit.Line <= 0 || hit.Query == "" {
		return hit.Line, hit.Column
	}
	if l, c, ok := resolveSearchMatchWith(text, hit, FindFoldMatches); ok {
		return l, c
	}
	tokens := fuzzy.Tokens(hit.Query)
	if len(tokens) > 1 {
		if l, c, ok := resolveSearchMatchWith(text, hit, func(raw, q string) [][2]int {
			if !containsAllBodyTokens(raw, tokens) {
				return nil
			}
			return FindBodyHighlights(raw, q)
		}); ok {
			return l, c
		}
		if l, c, ok := resolveSearchMatchWith(text, hit, FindBodyHighlights); ok {
			return l, c
		}
	}
	if l, c, ok := resolveSearchMatchWith(text, hit, FindBodyHighlights); ok {
		return l, c
	}
	return hit.Line, hit.Column
}

func containsAllBodyTokens(raw string, tokens []string) bool {
	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		if len(FindFoldMatches(raw, tok)) == 0 && len(fuzzy.FindBodyPinyinRanges(raw, tok)) == 0 {
			return false
		}
	}
	return true
}

func resolveSearchMatchWith(text string, hit model.SearchHit, matcher func(string, string) [][2]int) (line, column int, found bool) {
	bestLineDistance, bestColumnDistance := len(text)+hit.Line, len(text)+hit.Column
	var i int
	for raw := range strings.SplitSeq(text, "\n") {
		i++
		lineDistance := absSearchDistance(i - hit.Line)
		if lineDistance > bestLineDistance {
			if i > hit.Line {
				break
			}
			continue
		}
		for _, match := range matcher(raw, hit.Query) {
			columnDistance := absSearchDistance(match[0] - hit.Column)
			if !found || lineDistance < bestLineDistance || (lineDistance == bestLineDistance && columnDistance < bestColumnDistance) {
				line, column = i, match[0]
				bestLineDistance, bestColumnDistance = lineDistance, columnDistance
				found = true
			}
		}
		if found && bestLineDistance == 0 {
			break
		}
	}
	return line, column, found
}

func absSearchDistance(distance int) int {
	return max(distance, -distance)
}

func snippetAround(text string, matchStart, matchEnd int) string {
	return snippetWindow(text, matchStart, matchEnd, snippetBeforeRunes, snippetAfterRunes)
}

func runeDisplayWidth(r rune) int {
	if r >= utf8.RuneSelf && (unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) || r >= 0xFF00) {
		return 2
	}
	return 1
}

func stringDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeDisplayWidth(r)
	}
	return w
}

func snippetAroundRanges(text string, ranges [][2]int) string {
	merged := fuzzy.MergeRanges(append([][2]int(nil), ranges...))
	if len(merged) == 0 {
		return snippetAround(text, 0, 0)
	}
	if len(merged) == 1 {
		return snippetAround(text, merged[0][0], merged[0][1])
	}
	firstStart := max(0, merged[0][0])
	lastEnd := min(len(text), merged[len(merged)-1][1])
	if stringDisplayWidth(text[firstStart:lastEnd]) <= 56 {
		return snippetWindowWidth(text, firstStart, lastEnd, 14, 18)
	}
	// Group nearby token matches into merged windows and keep separated excerpts within
	// single-line visual width budget (CJK chars count as width 2) so all words remain visible.
	type win struct {
		start int
		end   int
	}
	var wins []win
	for _, r := range merged {
		s, e := max(0, r[0]), min(len(text), r[1])
		if s >= e {
			continue
		}
		if len(wins) > 0 && stringDisplayWidth(text[wins[len(wins)-1].end:s]) <= 16 {
			wins[len(wins)-1].end = e
		} else {
			wins = append(wins, win{start: s, end: e})
			if len(wins) >= 5 {
				break
			}
		}
	}
	if len(wins) == 1 {
		return snippetWindowWidth(text, wins[0].start, wins[0].end, 14, 18)
	}
	beforeW, afterW := 10, 12
	switch {
	case len(wins) >= 4:
		beforeW, afterW = 2, 2
	case len(wins) == 3:
		beforeW, afterW = 4, 4
	}
	parts := make([]string, 0, len(wins))
	for _, w := range wins {
		parts = append(parts, snippetWindowWidth(text, w.start, w.end, beforeW, afterW))
	}
	return strings.Join(parts, " ")
}

func snippetWindowWidth(text string, matchStart, matchEnd, beforeWidth, afterWidth int) string {
	if matchStart < 0 {
		matchStart = 0
	}
	if matchEnd > len(text) {
		matchEnd = len(text)
	}
	start := matchStart
	for used := 0; start > 0 && used < beforeWidth; {
		r, size := utf8.DecodeLastRuneInString(text[:start])
		w := runeDisplayWidth(r)
		if used > 0 && used+w > beforeWidth {
			break
		}
		start -= size
		used += w
	}
	end := matchEnd
	for used := 0; end < len(text) && used < afterWidth; {
		r, size := utf8.DecodeRuneInString(text[end:])
		w := runeDisplayWidth(r)
		if used > 0 && used+w > afterWidth {
			break
		}
		end += size
		used += w
	}
	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	for _, r := range text[start:end] {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	if end < len(text) {
		b.WriteString("…")
	}
	return b.String()
}

func snippetWindow(text string, matchStart, matchEnd, beforeRunes, afterRunes int) string {
	if matchStart < 0 {
		matchStart = 0
	}
	if matchEnd > len(text) {
		matchEnd = len(text)
	}

	start := matchStart
	for count := 0; start > 0 && count < beforeRunes; count++ {
		_, size := utf8.DecodeLastRuneInString(text[:start])
		start -= size
	}

	end := matchEnd
	for count := 0; end < len(text) && count < afterRunes; count++ {
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}

	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	for _, r := range text[start:end] {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	if end < len(text) {
		b.WriteString("…")
	}
	return b.String()
}
