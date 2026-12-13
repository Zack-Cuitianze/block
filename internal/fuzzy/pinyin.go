package fuzzy

import (
	"context"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type pinyinMatchMode uint8

const (
	pinyinModeExactFull pinyinMatchMode = iota
	pinyinModeFullPrefix
	pinyinModeMixed
	pinyinModeAcronym
	pinyinModeFuzzyFull
	pinyinModeSubseqAcronym
)

type pinyinRune struct {
	r        rune
	lower    rune
	bytePos  int
	byteEnd  int
	boundary bool
	hanID    uint16
}

type compiledPinyinQuery struct {
	runes        []rune
	mustBoundary []bool
	hasAlpha     bool
}

type pinyinContigHit struct {
	mode     pinyinMatchMode
	startIdx int // index in []pinyinRune
	endIdx   int // exclusive index in []pinyinRune
	startB   int // UTF-8 byte start
	endB     int // UTF-8 byte end
	hanCount int
	litCount int
	boundary bool
}

// lookupHanEntry returns the raw table entry for r (0 if r has no pinyin reading).
func lookupHanEntry(r rune) uint16 {
	if r < pinyinRangeStart || r > pinyinRangeEnd {
		return 0
	}
	return pinyinCharTable[r-pinyinRangeStart]
}

// hanSyllableIDs appends the syllable IDs for a non-zero table entry into dst.
func hanSyllableIDs(entry uint16, dst *[8]uint16) int {
	if entry == 0 {
		return 0
	}
	if entry&pinyinPolyFlag == 0 {
		dst[0] = entry
		return 1
	}
	off := int(entry &^ pinyinPolyFlag)
	n := int(pinyinPolyPool[off])
	if n > len(dst) {
		n = len(dst)
	}
	for i := range n {
		dst[i] = pinyinPolyPool[off+1+i]
	}
	return n
}

var (
	validPinyinFuzzySet  map[string]struct{}
	validPinyinPrefixSet map[string]struct{}
)

func init() {
	validPinyinFuzzySet = make(map[string]struct{}, len(pinyinSyllables)*2)
	validPinyinPrefixSet = make(map[string]struct{}, len(pinyinSyllables)*4)
	for i := 1; i < len(pinyinSyllables); i++ {
		s := pinyinSyllables[i]
		if s == "" {
			continue
		}
		validPinyinFuzzySet[s] = struct{}{}
		for k := 1; k < len(s); k++ {
			validPinyinPrefixSet[s[:k]] = struct{}{}
		}
	}
	for _, fvs := range pinyinFuzzyVariants {
		for _, fv := range fvs {
			validPinyinFuzzySet[fv] = struct{}{}
		}
	}
}

func isASCIIAlphaRune(r rune) bool {
	return r >= 'a' && r <= 'z'
}

func isPinyinBridgeDelim(r rune) bool {
	return r == ' ' || r == '-' || r == '_' || r == '/' || r == '.'
}

func compilePinyinQuery(raw string) (compiledPinyinQuery, bool) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return compiledPinyinQuery{}, false
	}
	var cq compiledPinyinQuery
	cq.runes = make([]rune, 0, len(q))
	cq.mustBoundary = make([]bool, 0, len(q))
	mustB := false
	for _, r := range q {
		if unicode.IsSpace(r) {
			return compiledPinyinQuery{}, false
		}
		if r == '\'' {
			mustB = true
			continue
		}
		lr := unicode.ToLower(r)
		if lr >= 'a' && lr <= 'z' {
			cq.hasAlpha = true
		}
		cq.runes = append(cq.runes, lr)
		cq.mustBoundary = append(cq.mustBoundary, mustB)
		mustB = false
	}
	if !cq.hasAlpha || len(cq.runes) < 2 || len(cq.runes) > maxDPNeedle {
		return compiledPinyinQuery{}, false
	}
	return cq, true
}

// computeBodyEligibility checks whether query can be segmented into a valid body-pinyin
// sequence (at least 2 Han syllables, optionally preceded/followed by non-Han literal runes
// such as digits or mixed English prefixes like "ai" in "aizhanghao"). This lets body search
// reject pure English words like "http", "json", "code", "main", "go" upfront in microseconds.
func computeBodyEligibility(runes []rune, mustB []bool) bool {
	n := len(runes)

	// Check if runes[i:j] is an all-ASCII string matching a valid exact/fuzzy syllable or prefix.
	sliceASCII := func(i, j int) (string, bool) {
		var buf [8]byte
		if j-i <= 0 || j-i > len(buf) {
			return "", false
		}
		for k := i; k < j; k++ {
			if runes[k] < 'a' || runes[k] > 'z' {
				return "", false
			}
			if k > i && mustB[k] {
				return "", false
			}
			buf[k-i] = byte(runes[k])
		}
		return string(buf[:j-i]), true
	}

	// A literal prefix may occupy at most eight runes. Seed all possible
	// starts together instead of solving the same suffix once per start.
	var dp [maxDPNeedle + 1][3]bool
	for i := 0; i <= min(n-2, 8); i++ {
		dp[i][0] = true
	}
	for i := 0; i < n; i++ {
		cur := dp[i]
		if !cur[0] && !cur[1] && !cur[2] {
			continue
		}
		for length := 1; length <= min(7, n-i); length++ {
			part, ok := sliceASCII(i, i+length)
			if !ok {
				break
			}
			if _, valid := validPinyinFuzzySet[part]; valid {
				if cur[0] {
					dp[i+length][1] = true
				}
				if cur[1] || cur[2] {
					dp[i+length][2] = true
				}
			}
			if (cur[1] || cur[2]) && i+length == n && length <= 6 {
				if _, ok := validPinyinPrefixSet[part]; ok {
					return true
				}
			}
		}
	}
	return dp[n][2]
}

// CanMatchBodyPinyin reports whether query can produce a high-confidence body pinyin match
// (at least 2 contiguous Han syllables). Pure English words like "http", "json", "go", "main"
// return false so body scanning incurs zero pinyin overhead on them.
func CanMatchBodyPinyin(query string) bool {
	cq, ok := compilePinyinQuery(query)
	return ok && computeBodyEligibility(cq.runes, cq.mustBoundary)
}

func hasHanString(s string) bool {
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r >= pinyinRangeStart && r <= pinyinRangeEnd {
			return true
		}
		i += sz
	}
	return false
}

func decodePinyinRunes(text string, out []pinyinRune) []pinyinRune {
	if len(text) > cap(out) {
		if n := utf8.RuneCountInString(text); n > cap(out) {
			out = make([]pinyinRune, 0, n)
		}
	}
	var prev rune
	for bytePos, r := range text {
		sz := utf8.RuneLen(r)
		if sz < 0 {
			sz = 1
		}
		out = append(out, pinyinRune{
			r:        r,
			lower:    unicode.ToLower(r),
			bytePos:  bytePos,
			byteEnd:  bytePos + sz,
			boundary: bytePos == 0 || isRuneBoundary(prev, r),
			hanID:    lookupHanEntry(r),
		})
		prev = r
	}
	return out
}

type pyState struct {
	ok          bool
	fullCount   uint8
	initCount   uint8
	trailPrefix uint8
	fuzzyCount  uint8
	hanCount    uint8
	litCount    uint8
	endIdx      int
}

func betterPyState(a, b pyState) pyState {
	if !a.ok {
		return b
	}
	if !b.ok {
		return a
	}
	// Prefer: fewer fuzzies, no initials over having initials, no trailing prefix, fewer initials, more Han chars, tighter end.
	if a.fuzzyCount != b.fuzzyCount {
		if a.fuzzyCount < b.fuzzyCount {
			return a
		}
		return b
	}
	aHasInit := a.initCount > 0
	bHasInit := b.initCount > 0
	if aHasInit != bHasInit {
		if !aHasInit {
			return a
		}
		return b
	}
	if a.trailPrefix != b.trailPrefix {
		if a.trailPrefix < b.trailPrefix {
			return a
		}
		return b
	}
	if a.initCount != b.initCount {
		if a.initCount < b.initCount {
			return a
		}
		return b
	}
	if a.hanCount != b.hanCount {
		if a.hanCount > b.hanCount {
			return a
		}
		return b
	}
	if a.endIdx < b.endIdx {
		return a
	}
	return b
}

func runesHasPrefixASCII(runes []rune, s string) bool {
	if len(runes) < len(s) {
		return false
	}
	for i := range len(s) {
		if runes[i] != rune(s[i]) {
			return false
		}
	}
	return true
}

func asciiHasPrefixRunes(s string, runes []rune) bool {
	if len(s) < len(runes) {
		return false
	}
	for i := range len(runes) {
		if rune(s[i]) != runes[i] {
			return false
		}
	}
	return true
}

func hasInternalBoundary(mustB []bool, from, to int) bool {
	for i := from; i < to; i++ {
		if mustB[i] {
			return true
		}
	}
	return false
}

// A query can start many times on a single line. Stamp memo entries so a
// fresh attempt doesn't allocate or clear a full dynamic programming table.
// Each concurrent search borrows separate storage.
type pinyinMemo struct {
	epoch  uint32
	seen   []uint32
	states []pyState
}

var pinyinMemos = sync.Pool{New: func() any { return new(pinyinMemo) }}

func (m *pinyinMemo) begin(size int) {
	if len(m.seen) < size {
		m.seen = make([]uint32, size)
		m.states = make([]pyState, size)
	}
	m.epoch++
	if m.epoch == 0 {
		clear(m.seen)
		m.epoch++
	}
}

func matchPinyinAt(
	pr []pinyinRune,
	start int,
	cq compiledPinyinQuery,
	allowAcronym bool,
	allowFuzzy bool,
	bodyOnly bool,
) (pinyinContigHit, bool) {
	qn := len(cq.runes)
	n := len(pr)
	// Bound search window from start: each query rune consumes at most 1 Han/lit rune plus occasional bridge delimiters.
	maxEnd := min(n, start+qn*2+4)
	winLen := maxEnd - start
	// Memo table indexed by (pos-start)*(qn+1) + qi
	stride := qn + 1
	memo := pinyinMemos.Get().(*pinyinMemo)
	defer pinyinMemos.Put(memo)
	memo.begin(winLen * stride)

	var dfs func(pos, qi int) pyState
	dfs = func(pos, qi int) pyState {
		if qi == qn {
			return pyState{ok: true, endIdx: pos}
		}
		if pos >= maxEnd {
			return pyState{}
		}
		mi := (pos-start)*stride + qi
		if memo.seen[mi] == memo.epoch {
			return memo.states[mi]
		}

		var best pyState
		cur := pr[pos]
		rem := cq.runes[qi:]
		remN := len(rem)

		if cur.hanID != 0 {
			var sids [8]uint16
			scnt := hanSyllableIDs(cur.hanID, &sids)
			for si := range scnt {
				sid := sids[si]
				syl := pinyinSyllables[sid]
				sl := len(syl)
				if sl == 0 {
					continue
				}
				// 1. Exact full syllable
				if remN >= sl && runesHasPrefixASCII(rem, syl) && !hasInternalBoundary(cq.mustBoundary, qi+1, qi+sl) {
					sub := dfs(pos+1, qi+sl)
					if sub.ok {
						cand := sub
						cand.fullCount++
						cand.hanCount++
						best = betterPyState(best, cand)
					}
				} else if remN < sl && asciiHasPrefixRunes(syl, rem) && !hasInternalBoundary(cq.mustBoundary, qi+1, qn) {
					// 2. Trailing typing prefix (consumes the rest of the query).
					// Reject standalone <3-letter incomplete prefixes at qi==0 (prevents "go" -> "工", "zh" -> "整"
					// and ensures "zh" picks 2-char acronym "账号" instead of 1-char prefix "账").
					if qi > 0 || (!bodyOnly && remN >= 3) {
						cand := pyState{
							ok:          true,
							trailPrefix: 1,
							hanCount:    1,
							endIdx:      pos + 1,
						}
						best = betterPyState(best, cand)
					}
				}

				// 3. Initial / 声母 (only when more query chars remain)
				if allowAcronym && qi+1 < qn {
					if rem[0] == rune(syl[0]) {
						sub := dfs(pos+1, qi+1)
						if sub.ok {
							cand := sub
							cand.initCount++
							cand.hanCount++
							best = betterPyState(best, cand)
						}
					}
					// Multi-letter initial zh/ch/sh
					if sl >= 2 && (syl[:2] == "zh" || syl[:2] == "ch" || syl[:2] == "sh") &&
						qi+2 < qn && !cq.mustBoundary[qi+1] && rem[0] == rune(syl[0]) && rem[1] == rune(syl[1]) {
						sub := dfs(pos+1, qi+2)
						if sub.ok {
							cand := sub
							cand.initCount++
							cand.hanCount++
							best = betterPyState(best, cand)
						}
					}
				}

				// 4. Fuzzy phonetic full syllable (never applied to single-letter initials)
				if allowFuzzy {
					for _, fs := range pinyinFuzzyVariants[sid] {
						fl := len(fs)
						if remN >= fl && runesHasPrefixASCII(rem, fs) && !hasInternalBoundary(cq.mustBoundary, qi+1, qi+fl) {
							sub := dfs(pos+1, qi+fl)
							if sub.ok {
								cand := sub
								cand.fuzzyCount++
								cand.hanCount++
								best = betterPyState(best, cand)
							}
						}
					}
				}
			}
		} else {
			if cur.lower == rem[0] {
				sub := dfs(pos+1, qi+1)
				if sub.ok {
					cand := sub
					cand.litCount++
					best = betterPyState(best, cand)
				}
			} else if qi > 0 && isPinyinBridgeDelim(cur.r) && !cq.mustBoundary[qi] {
				sub := dfs(pos+1, qi)
				if sub.ok {
					best = betterPyState(best, sub)
				}
			}
		}

		memo.states[mi] = best
		memo.seen[mi] = memo.epoch
		return best
	}

	ans := dfs(start, 0)
	if !ans.ok || ans.hanCount == 0 {
		return pinyinContigHit{}, false
	}

	// Enforce rationality & anti-noise guards.
	if bodyOnly {
		if ans.initCount > 0 || ans.hanCount < 2 {
			return pinyinContigHit{}, false
		}
		if ans.trailPrefix > 0 && ans.fullCount == 0 && ans.fuzzyCount == 0 {
			return pinyinContigHit{}, false
		}
	} else {
		// Title / short-field mode guards:
		// 1) Never allow fuzzy phonetic on a single Han char (e.g. "zang" -> "账" or "in" -> "英").
		if ans.fuzzyCount > 0 && ans.hanCount < 2 {
			return pinyinContigHit{}, false
		}
		// 2) Single Han char without literal context:
		//    - reject 1-char acronym
		//    - reject 2-letter incomplete trailing prefix (prevents "go" -> "工", "zh" -> "整")
		if ans.hanCount == 1 && ans.litCount == 0 {
			if ans.initCount > 0 {
				return pinyinContigHit{}, false
			}
			if ans.trailPrefix > 0 && qn < 3 {
				return pinyinContigHit{}, false
			}
		}
		// 3) Trailing 1-letter prefix combined with acronym-only prefix on 2 Han chars is actually pure acronym
		//    (e.g. "zh" -> z(init of 账) + h(trailPrefix of 号) == 2-char acronym).
	}

	var mode pinyinMatchMode
	switch {
	case ans.fuzzyCount > 0:
		mode = pinyinModeFuzzyFull
	case ans.initCount == 0 && ans.trailPrefix == 0:
		mode = pinyinModeExactFull
	case ans.initCount == 0 && ans.trailPrefix > 0:
		mode = pinyinModeFullPrefix
	case ans.fullCount > 0:
		mode = pinyinModeMixed
	default:
		mode = pinyinModeAcronym
	}

	return pinyinContigHit{
		mode:     mode,
		startIdx: start,
		endIdx:   ans.endIdx,
		startB:   pr[start].bytePos,
		endB:     pr[ans.endIdx-1].byteEnd,
		hanCount: int(ans.hanCount),
		litCount: int(ans.litCount),
		boundary: pr[start].boundary,
	}, true
}

func canStartPinyinRune(r pinyinRune, q0 rune) bool {
	if r.hanID == 0 {
		return r.lower == q0
	}
	if !isASCIIAlphaRune(q0) {
		return false
	}
	var sids [8]uint16
	n := hanSyllableIDs(r.hanID, &sids)
	for i := range n {
		syl := pinyinSyllables[sids[i]]
		if len(syl) > 0 && rune(syl[0]) == q0 {
			return true
		}
	}
	return false
}

func betterContigHit(a, b pinyinContigHit, totalRunes int) bool {
	if a.mode != b.mode {
		return a.mode < b.mode
	}
	aFull := a.startIdx == 0 && a.endIdx == totalRunes
	bFull := b.startIdx == 0 && b.endIdx == totalRunes
	if aFull != bFull {
		return aFull
	}
	aPref := a.startIdx == 0
	bPref := b.startIdx == 0
	if aPref != bPref {
		return aPref
	}
	if a.boundary != b.boundary {
		return a.boundary
	}
	if a.hanCount != b.hanCount && a.mode == pinyinModeExactFull {
		return a.hanCount > b.hanCount
	}
	if a.startIdx != b.startIdx {
		return a.startIdx < b.startIdx
	}
	return (a.endIdx - a.startIdx) < (b.endIdx - b.startIdx)
}

func findBestPinyinContig(pr []pinyinRune, cq compiledPinyinQuery, allowAcronym, allowFuzzy, bodyOnly bool) (pinyinContigHit, bool) {
	var best pinyinContigHit
	found := false
	q0 := cq.runes[0]
	for i := range pr {
		if !canStartPinyinRune(pr[i], q0) {
			continue
		}
		hit, ok := matchPinyinAt(pr, i, cq, allowAcronym, allowFuzzy, bodyOnly)
		if !ok {
			continue
		}
		if !found || betterContigHit(hit, best, len(pr)) {
			best = hit
			found = true
		}
	}
	return best, found
}

// matchTightSubseqAcronym matches non-contiguous Han initials / literal word starts in short titles
// (e.g. "zhgd" -> "账号安全归档"), guarded by a tight span cap so random scattered chars never match.
func matchTightSubseqAcronym(pr []pinyinRune, cq compiledPinyinQuery) ([][2]int, int, bool) {
	qn := len(cq.runes)
	if qn < 3 || len(pr) > 96 || qn > len(pr) {
		return nil, 0, false
	}
	// Each rune in pr contributes its initial letter(s): Han -> distinct reading initials; non-Han boundary -> lower.
	type slot struct {
		idx      int
		han      bool
		boundary bool
		chars    [4]rune
		cnt      int
	}
	var local [32]slot
	slots := local[:0]
	for i, r := range pr {
		if r.hanID != 0 {
			var sids [8]uint16
			n := hanSyllableIDs(r.hanID, &sids)
			var sl slot
			sl.idx = i
			sl.han = true
			sl.boundary = r.boundary
			for k := range n {
				syl := pinyinSyllables[sids[k]]
				if len(syl) == 0 {
					continue
				}
				c := rune(syl[0])
				dup := false
				for j := range sl.cnt {
					if sl.chars[j] == c {
						dup = true
						break
					}
				}
				if !dup && sl.cnt < len(sl.chars) {
					sl.chars[sl.cnt] = c
					sl.cnt++
				}
			}
			if sl.cnt > 0 {
				slots = append(slots, sl)
			}
		} else if r.boundary && (unicode.IsLetter(r.lower) || unicode.IsDigit(r.lower)) {
			slots = append(slots, slot{
				idx:      i,
				han:      false,
				boundary: true,
				chars:    [4]rune{r.lower},
				cnt:      1,
			})
		}
	}
	if len(slots) < qn {
		return nil, 0, false
	}
	slotMatches := func(sl slot, want rune) bool {
		for i := range sl.cnt {
			if sl.chars[i] == want {
				return true
			}
		}
		return false
	}

	// Find tightest span subsequence across slots (backward from each matching end slot).
	maxAllowedSpan := qn*2 + 2
	bestSpan := len(pr) + 1
	var bestSlots []int
	cur := make([]int, qn)
	for end := qn - 1; end < len(slots); end++ {
		if !slotMatches(slots[end], cq.runes[qn-1]) {
			continue
		}
		cur[qn-1] = end
		qi := qn - 2
		pos := end - 1
		for qi >= 0 && pos >= 0 {
			if slotMatches(slots[pos], cq.runes[qi]) {
				cur[qi] = pos
				qi--
			}
			pos--
		}
		if qi >= 0 {
			continue
		}
		span := slots[cur[qn-1]].idx - slots[cur[0]].idx + 1
		if span > maxAllowedSpan {
			continue
		}
		hanHits := 0
		for _, si := range cur {
			if slots[si].han {
				hanHits++
			}
		}
		if hanHits == 0 {
			continue
		}
		if span < bestSpan {
			bestSpan = span
			bestSlots = append(bestSlots[:0], cur...)
		}
	}
	if len(bestSlots) == 0 {
		return nil, 0, false
	}

	ranges := make([][2]int, 0, len(bestSlots))
	for _, si := range bestSlots {
		r := pr[slots[si].idx]
		ranges = append(ranges, [2]int{r.bytePos, r.byteEnd})
	}
	firstIdx := slots[bestSlots[0]].idx
	score := 2640 - min((bestSpan-qn)*18, 120) - min(firstIdx*4, 80)
	if firstIdx == 0 {
		score += 40
	}
	return MergeRanges(ranges), score, true
}

func scorePinyinHit(hit pinyinContigHit, totalRunes int) int {
	extra := max(0, totalRunes-(hit.endIdx-hit.startIdx))
	bndBonus := 0
	if hit.boundary {
		bndBonus = 70
	}
	switch hit.mode {
	case pinyinModeExactFull:
		if hit.startIdx == 0 && hit.endIdx == totalRunes {
			return 5500
		}
		if hit.startIdx == 0 {
			return 5350 - min(extra*4, 150) + min(hit.hanCount*10, 40)
		}
		return 5060 + bndBonus - min(hit.startIdx*3, 180) + min(hit.hanCount*10, 40)
	case pinyinModeFullPrefix:
		if hit.startIdx == 0 {
			return 3600 + min(hit.hanCount*15, 60) - min(extra*2, 80)
		}
		return 3450 + bndBonus - min(hit.startIdx*2, 120)
	case pinyinModeMixed:
		if hit.startIdx == 0 {
			return 3320 - min(extra*2, 80)
		}
		return 3200 + bndBonus - min(hit.startIdx*2, 100)
	case pinyinModeAcronym:
		if hit.startIdx == 0 && hit.endIdx == totalRunes {
			return 3350
		}
		if hit.startIdx == 0 {
			return 3220 - min(extra*3, 120)
		}
		return 3050 + bndBonus - min(hit.startIdx*2, 100)
	case pinyinModeFuzzyFull:
		if hit.startIdx == 0 {
			return 2920 - min(extra*2, 80)
		}
		return 2780 + bndBonus/2 - min(hit.startIdx*2, 100)
	default:
		return 2500
	}
}

// scorePinyinPrimary scores a single query token against a primary field (title/command/setting).
// Returns (score, mode, ok). Scores are strictly bounded below literal matches (<= 5500).
func scorePinyinPrimary(text, query string) (int, pinyinMatchMode, bool) {
	if !hasHanString(text) {
		return 0, 0, false
	}
	cq, ok := compilePinyinQuery(query)
	if !ok {
		return 0, 0, false
	}
	var local [48]pinyinRune
	pr := decodePinyinRunes(text, local[:0])
	if hit, matched := findBestPinyinContig(pr, cq, true, true, false); matched {
		return scorePinyinHit(hit, len(pr)), hit.mode, true
	}
	if _, sc, matched := matchTightSubseqAcronym(pr, cq); matched {
		return sc, pinyinModeSubseqAcronym, true
	}
	return 0, 0, false
}

// FindPinyinRanges returns merged UTF-8 byte ranges in text matched via pinyin (title/short-field mode).
func FindPinyinRanges(text, query string) [][2]int {
	if !hasHanString(text) {
		return nil
	}
	cq, ok := compilePinyinQuery(query)
	if !ok {
		return nil
	}
	var local [48]pinyinRune
	pr := decodePinyinRunes(text, local[:0])
	best, matched := findBestPinyinContig(pr, cq, true, true, false)
	if matched {
		// Collect all non-overlapping matches of the same best mode (or better).
		var out [][2]int
		q0 := cq.runes[0]
		for i := 0; i < len(pr); {
			if !canStartPinyinRune(pr[i], q0) {
				i++
				continue
			}
			hit, ok := matchPinyinAt(pr, i, cq, true, true, false)
			if ok && hit.mode <= best.mode {
				out = append(out, [2]int{hit.startB, hit.endB})
				i = max(hit.endIdx, i+1)
				continue
			}
			i++
		}
		if len(out) > 0 {
			return MergeRanges(out)
		}
		return [][2]int{{best.startB, best.endB}}
	}
	if ranges, _, ok := matchTightSubseqAcronym(pr, cq); ok {
		return ranges
	}
	return nil
}

// FindBodyPinyinRanges returns all non-overlapping UTF-8 byte ranges in text matching query
// under strict body-pinyin rules (contiguous full pinyin / full+trailing prefix covering >= 2 Han chars).
func FindBodyPinyinRanges(text, query string) [][2]int {
	if text == "" || !hasHanString(text) {
		return nil
	}
	cq, ok := compilePinyinQuery(query)
	if !ok || !computeBodyEligibility(cq.runes, cq.mustBoundary) {
		return nil
	}
	var local [48]pinyinRune
	pr := decodePinyinRunes(text, local[:0])
	q0 := cq.runes[0]
	var out [][2]int
	for i := 0; i < len(pr); {
		if !canStartPinyinRune(pr[i], q0) {
			i++
			continue
		}
		hit, matched := matchPinyinAt(pr, i, cq, false, true, true)
		if matched {
			out = append(out, [2]int{hit.startB, hit.endB})
			i = max(hit.endIdx, i+1)
			continue
		}
		i++
	}
	return MergeRanges(out)
}

// HanInitialMask returns a 26-bit mask of ASCII pinyin starting letters ('a'..'z')
// for a CJK Unified Ideograph rune r, or 0 if r has no pinyin entry.
func HanInitialMask(r rune) uint32 {
	return IndexHan(r, nil)
}

// HanReadings represents all possible syllables of a set of Han characters,
// including alternate pronunciations.
type HanReadings [(len(pinyinSyllables) + 63) / 64]uint64

func (h *HanReadings) add(id uint16)      { h[id/64] |= 1 << (id % 64) }
func (h *HanReadings) has(id uint16) bool { return h[id/64]&(1<<(id%64)) != 0 }

// IndexHan returns the initial mask and optionally records the syllables
// during the same lookup.
func IndexHan(r rune, readings *HanReadings) uint32 {
	if r < pinyinRangeStart || r > pinyinRangeEnd {
		return 0
	}
	hid := lookupHanEntry(r)
	if hid == 0 {
		return 0
	}
	if hid&pinyinPolyFlag == 0 {
		if readings != nil {
			readings.add(hid)
		}
		return 1 << (pinyinSyllables[hid][0] - 'a')
	}
	var sids [8]uint16
	n := hanSyllableIDs(hid, &sids)
	var mask uint32
	for i := range n {
		if readings != nil {
			readings.add(sids[i])
		}
		syl := pinyinSyllables[sids[i]]
		if len(syl) > 0 && syl[0] >= 'a' && syl[0] <= 'z' {
			mask |= 1 << (syl[0] - 'a')
		}
	}
	return mask
}

// BodyPinyinMatcher holds a pre-compiled strict body-pinyin query so scanning
// thousands of lines does not re-compile the query per line.
type BodyPinyinMatcher struct {
	cq             compiledPinyinQuery
	q0             rune
	starts         HanReadings
	needHanInitial uint32 // non-zero when a match MUST start with one of these Han initials
}

// CompileBodyPinyin compiles query for repeated line-level body-pinyin scans.
func CompileBodyPinyin(query string) (*BodyPinyinMatcher, bool) {
	cq, ok := compilePinyinQuery(query)
	if !ok || !computeBodyEligibility(cq.runes, cq.mustBoundary) {
		return nil, false
	}
	m := &BodyPinyinMatcher{cq: cq, q0: cq.runes[0]}
	// A strict match starting with Han must consume an entire syllable
	// (exact or fuzzy), and leave room for at least one more Han.
	fits := func(s string) bool {
		return len(s) > 0 && len(s) < len(cq.runes) && runesHasPrefixASCII(cq.runes, s) &&
			!hasInternalBoundary(cq.mustBoundary, 1, len(s))
	}
	for sid, syl := range pinyinSyllables {
		if fits(syl) {
			m.starts.add(uint16(sid))
			continue
		}
		for _, alt := range pinyinFuzzyVariants[uint16(sid)] {
			if fits(alt) {
				m.starts.add(uint16(sid))
				break
			}
		}
	}
	// When the query is only 2 runes long, strict body-pinyin requires >= 2 Han
	// syllables, so there is no room for a leading literal character (litEnd must be 0).
	if len(cq.runes) <= 2 && cq.runes[0] >= 'a' && cq.runes[0] <= 'z' {
		m.needHanInitial = 1 << (cq.runes[0] - 'a')
	}
	return m, true
}

// CanMatchHanInitialMask reports whether a file whose Han characters have the
// given 26-bit initial mask could possibly match this query.
func (m *BodyPinyinMatcher) CanMatchHanInitialMask(mask uint32) bool {
	if m == nil || mask == 0 {
		return false
	}
	if m.needHanInitial != 0 && (mask&m.needHanInitial) == 0 {
		return false
	}
	return true
}

// CanStartWithHan checks only matches starting on a Han character.
// Callers must separately consider a literal prefix such as "AI账号".
func (m *BodyPinyinMatcher) CanStartWithHan(h *HanReadings) bool {
	for i, mask := range m.starts {
		if h[i]&mask != 0 {
			return true
		}
	}
	return false
}

// FindFirstInLine finds the first strict body-pinyin byte range [start, end) in line.
func (m *BodyPinyinMatcher) FindFirstInLine(ctx context.Context, line []byte) (int, int, bool, error) {
	if m == nil || len(line) == 0 || !hasHanBytesFast(line) {
		return 0, 0, false, nil
	}
	if m.needHanInitial != 0 && !lineHasHanInitialBit(line, m.needHanInitial) {
		return 0, 0, false, nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, 0, false, err
		}
	}
	// The matcher examines at most 2*query+4 runes. Decode just that
	// window at viable start positions, even on a megabyte-long line.
	limit := 2*len(m.cq.runes) + 4
	// Most queries are short. Keep the stack window small on those
	// lines instead of clearing space for the longest possible query.
	const shortWindow = 2*10 + 4
	if limit <= shortWindow {
		var short [shortWindow]pinyinRune
		return m.findInLine(ctx, line, short[:limit])
	}
	var full [2*maxDPNeedle + 4]pinyinRune
	return m.findInLine(ctx, line, full[:limit])
}

func (m *BodyPinyinMatcher) findInLine(ctx context.Context, line []byte, window []pinyinRune) (int, int, bool, error) {
	nextCheck := 4096
	for i := 0; i < len(line); {
		if i >= nextCheck && ctx != nil {
			if err := ctx.Err(); err != nil {
				return 0, 0, false, err
			}
			nextCheck = i + 4096
		}
		start := i
		r := rune(line[i])
		var hid uint16
		if r < utf8.RuneSelf {
			i++
			if r != m.q0 && (r < 'A' || r > 'Z' || r+('a'-'A') != m.q0) {
				continue
			}
		} else {
			var sz int
			r, sz = utf8.DecodeRune(line[i:])
			i += sz
			hid = lookupHanEntry(r)
		}
		if hid != 0 {
			if !m.canStartHan(hid) {
				continue
			}
		} else {
			// The ASCII branch has already compared the first letter.
			// Only dotted I and the Kelvin sign lowercase to ASCII.
			if r >= utf8.RuneSelf {
				if m.q0 < utf8.RuneSelf && r != '\u0130' && r != '\u212A' {
					continue
				}
				if unicode.ToLower(r) != m.q0 {
					continue
				}
			}
			// A literal start still needs room for at least two Han.
			if len(m.cq.runes) < 3 || i == len(line) {
				continue
			}
			if c := rune(line[i]); c < utf8.RuneSelf && unicode.ToLower(c) != m.cq.runes[1] && !isPinyinBridgeDelim(c) {
				continue
			}
		}
		window[0] = pinyinRune{r: r, lower: m.q0, hanID: hid, bytePos: start, byteEnd: i}
		n := 1
		for j := i; j < len(line) && n < len(window); n++ {
			ch, size := utf8.DecodeRune(line[j:])
			entry := lookupHanEntry(ch)
			lower := ch
			if entry == 0 {
				lower = unicode.ToLower(ch)
			}
			window[n] = pinyinRune{r: ch, lower: lower, hanID: entry, bytePos: j, byteEnd: j + size}
			j += size
		}
		if hit, ok := matchPinyinAt(window[:n], 0, m.cq, false, true, true); ok {
			return hit.startB, hit.endB, true, nil
		}
	}
	return 0, 0, false, nil
}

func (m *BodyPinyinMatcher) canStartHan(entry uint16) bool {
	if entry&pinyinPolyFlag == 0 {
		return m.starts.has(entry) && rune(pinyinSyllables[entry][0]) == m.q0
	}
	var ids [8]uint16
	n := hanSyllableIDs(entry, &ids)
	possible, initial := false, false
	for _, id := range ids[:n] {
		possible = possible || m.starts.has(id)
		initial = initial || len(pinyinSyllables[id]) > 0 && rune(pinyinSyllables[id][0]) == m.q0
	}
	return possible && initial
}

// hasHanBytesFast checks whether b contains any U+4E00..U+9FFF rune using UTF-8 lead bytes
// (0xE4..0xE9) to skip ASCII, Hangul (0xEA..0xED), and other scripts without decoding.
func hasHanBytesFast(b []byte) bool {
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			i++
			continue
		}
		if c >= 0xE4 && c <= 0xE9 {
			r, sz := utf8.DecodeRune(b[i:])
			if r >= pinyinRangeStart && r <= pinyinRangeEnd {
				return true
			}
			i += sz
			continue
		}
		switch {
		case c < 0xE0:
			i += 2
		case c < 0xF0:
			i += 3
		default:
			i += 4
		}
	}
	return false
}

func lineHasHanInitialBit(b []byte, bit uint32) bool {
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			i++
			continue
		}
		if c >= 0xE4 && c <= 0xE9 {
			r, sz := utf8.DecodeRune(b[i:])
			if HanInitialMask(r)&bit != 0 {
				return true
			}
			i += sz
			continue
		}
		switch {
		case c < 0xE0:
			i += 2
		case c < 0xF0:
			i += 3
		default:
			i += 4
		}
	}
	return false
}

// FindFirstBodyPinyinRangeCtx finds the first strict body-pinyin byte range [start, end)
// in line, skipping pure-ASCII and non-Han lines without allocation.
func FindFirstBodyPinyinRangeCtx(ctx context.Context, line []byte, query string) (int, int, bool, error) {
	m, ok := CompileBodyPinyin(query)
	if !ok {
		return 0, 0, false, nil
	}
	return m.FindFirstInLine(ctx, line)
}
