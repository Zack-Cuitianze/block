package ai

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

type attachmentTokenSpan struct {
	att       model.Attachment
	token     string
	byteStart int
	byteEnd   int
	runeStart int
	runeEnd   int
}

func sanitizeAttachmentInlineLabel(name string, isImage bool) string {
	var b strings.Builder
	b.Grow(len(name))
	prevSpace := false
	for _, r := range name {
		switch r {
		case '[', ']', ';', '\r', '\n', '\t':
			r = ' '
		}
		if unicode.IsSpace(r) {
			if b.Len() > 0 && !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	clean := strings.TrimSpace(b.String())
	if clean != "" {
		return clean
	}
	if isImage {
		return "image"
	}
	return "file"
}

// attachmentInlineToken returns the canonical inline annotation shown in the
// composer and sent in prompt text for att (e.g. "[Image: image.png]" or
// "[File: report.pdf]").
func attachmentInlineToken(att model.Attachment) string {
	kind := "File"
	if att.IsImage() {
		kind = "Image"
	}
	return fmt.Sprintf("[%s: %s]", kind, sanitizeAttachmentInlineLabel(att.Name, att.IsImage()))
}

func (c *Controller) uniqueDraftAttachmentNameLocked(name string, isImage bool) string {
	name = strings.TrimSpace(name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		if isImage {
			base = "image"
		} else {
			base = "file"
		}
	}
	usedNames := make(map[string]bool, len(c.draftAttachments))
	usedTokens := make(map[string]bool, len(c.draftAttachments))
	for _, a := range c.draftAttachments {
		usedNames[a.Name] = true
		usedTokens[attachmentInlineToken(a)] = true
	}
	mime := ""
	if isImage {
		mime = "image/png"
	}
	matchesUsed := func(cand string) bool {
		if usedNames[cand] {
			return true
		}
		return usedTokens[attachmentInlineToken(model.Attachment{Name: cand, Mime: mime})]
	}
	cand := base + ext
	if !matchesUsed(cand) {
		return cand
	}
	for n := 2; ; n++ {
		cand = fmt.Sprintf("%s-%d%s", base, n, ext)
		if !matchesUsed(cand) {
			return cand
		}
	}
}

func findAttachmentTokenRanges(text string, atts []model.Attachment) []attachmentTokenSpan {
	if text == "" || len(atts) == 0 || !strings.Contains(text, "[") {
		return nil
	}
	type candidate struct {
		att   model.Attachment
		token string
	}
	cands := make([]candidate, 0, len(atts))
	seen := make(map[string]bool, len(atts))
	for _, a := range atts {
		tok := attachmentInlineToken(a)
		if tok == "" || seen[tok] {
			continue
		}
		seen[tok] = true
		cands = append(cands, candidate{att: a, token: tok})
	}
	if len(cands) == 0 {
		return nil
	}
	// Prefer longer tokens first when two tokens start at the exact same offset.
	slices.SortFunc(cands, func(a, b candidate) int {
		if len(a.token) != len(b.token) {
			if len(a.token) > len(b.token) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.token, b.token)
	})

	var spans []attachmentTokenSpan
	pos := 0
	runePos := 0
	for pos < len(text) {
		rel := strings.IndexByte(text[pos:], '[')
		if rel < 0 {
			break
		}
		candPos := pos + rel
		runePos += utf8.RuneCountInString(text[pos:candPos])
		pos = candPos

		matched := false
		for _, cand := range cands {
			if strings.HasPrefix(text[pos:], cand.token) {
				tokRunes := utf8.RuneCountInString(cand.token)
				spans = append(spans, attachmentTokenSpan{
					att:       cand.att,
					token:     cand.token,
					byteStart: pos,
					byteEnd:   pos + len(cand.token),
					runeStart: runePos,
					runeEnd:   runePos + tokRunes,
				})
				pos += len(cand.token)
				runePos += tokRunes
				matched = true
				break
			}
		}
		if !matched {
			_, sz := utf8.DecodeRuneInString(text[pos:])
			pos += sz
			runePos++
		}
	}
	return spans
}

func runeOffsetToByteOffset(s string, runeOff int) int {
	if runeOff <= 0 {
		return 0
	}
	i := 0
	for byteIdx := range s {
		if i == runeOff {
			return byteIdx
		}
		i++
	}
	return len(s)
}

func isInlineBoundaryByte(b byte) bool {
	return b == ' ' || b == '\n' || b == '\t' || b == '\r'
}

// inlineAttachmentReplacement computes a rune-range replacement in text at
// [selA, selB) that inserts inline tokens for atts with clean surrounding spaces.
func inlineAttachmentReplacement(text string, selA, selB int, atts []model.Attachment) (startRune, endRune int, replacement string) {
	totalRunes := utf8.RuneCountInString(text)
	lo := min(max(min(selA, selB), 0), totalRunes)
	hi := min(max(max(selA, selB), lo), totalRunes)
	if len(atts) == 0 {
		return lo, hi, ""
	}
	startByte := runeOffsetToByteOffset(text, lo)
	endByte := runeOffsetToByteOffset(text, hi)

	tokens := make([]string, 0, len(atts))
	for _, a := range atts {
		tokens = append(tokens, attachmentInlineToken(a))
	}
	joined := strings.Join(tokens, " ")

	needLeading := startByte > 0 && !isInlineBoundaryByte(text[startByte-1])
	consumeTrailingSpace := endByte < len(text) && text[endByte] == ' '
	if consumeTrailingSpace {
		hi++
	}
	var b strings.Builder
	if needLeading {
		b.WriteByte(' ')
	}
	b.WriteString(joined)
	b.WriteByte(' ')
	return lo, hi, b.String()
}

func insertInlineAttachmentsIntoText(text string, selA, selB int, atts []model.Attachment) (string, int) {
	if len(atts) == 0 {
		return text, min(max(max(selA, selB), 0), utf8.RuneCountInString(text))
	}
	lo, hi, rep := inlineAttachmentReplacement(text, selA, selB, atts)
	startByte := runeOffsetToByteOffset(text, lo)
	endByte := runeOffsetToByteOffset(text, hi)
	next := text[:startByte] + rep + text[endByte:]
	return next, lo + utf8.RuneCountInString(rep)
}

// removeInlineAttachmentToken removes all occurrences of tok from text,
// collapsing redundant spaces without touching surrounding prose.
func removeInlineAttachmentToken(text string, tok string, caretRune int) (string, int, bool) {
	if text == "" || tok == "" || !strings.Contains(text, tok) {
		return text, min(max(caretRune, 0), utf8.RuneCountInString(text)), false
	}
	var starts []int
	from := 0
	for {
		rel := strings.Index(text[from:], tok)
		if rel < 0 {
			break
		}
		starts = append(starts, from+rel)
		from += rel + len(tok)
	}
	if len(starts) == 0 {
		return text, min(max(caretRune, 0), utf8.RuneCountInString(text)), false
	}

	result := text
	nextCaret := min(max(caretRune, 0), utf8.RuneCountInString(text))
	for i := len(starts) - 1; i >= 0; i-- {
		bStart := starts[i]
		bEnd := bStart + len(tok)
		if bStart > 0 && result[bStart-1] == ' ' && bEnd < len(result) && result[bEnd] == ' ' {
			bEnd++
		} else if bEnd < len(result) && result[bEnd] == ' ' {
			bEnd++
		} else if bStart > 0 && result[bStart-1] == ' ' {
			bStart--
		}
		rStart := utf8.RuneCountInString(result[:bStart])
		rEnd := utf8.RuneCountInString(result[:bEnd])
		if nextCaret > rEnd {
			nextCaret -= rEnd - rStart
		} else if nextCaret > rStart {
			nextCaret = rStart
		}
		result = result[:bStart] + result[bEnd:]
	}
	if strings.TrimSpace(result) == "" {
		return "", 0, true
	}
	nextCaret = min(max(nextCaret, 0), utf8.RuneCountInString(result))
	return result, nextCaret, true
}

func stripInlineAttachmentTokens(text string, atts []model.Attachment) string {
	if text == "" || len(atts) == 0 {
		return text
	}
	s := text
	for _, a := range atts {
		s, _, _ = removeInlineAttachmentToken(s, attachmentInlineToken(a), 0)
	}
	return strings.TrimSpace(s)
}

// titleTextFromInlineAttachments produces clean sidebar title text: leading and
// trailing attachment tokens are stripped, while mid-sentence tokens become bare
// filenames so the title reads naturally.
func titleTextFromInlineAttachments(text string, atts []model.Attachment) string {
	if text == "" || len(atts) == 0 {
		return text
	}
	s := strings.TrimSpace(text)
	// Strip leading and trailing tokens first.
	for {
		changed := false
		for _, a := range atts {
			tok := attachmentInlineToken(a)
			if rest, ok := strings.CutPrefix(s, tok); ok {
				s = strings.TrimSpace(rest)
				changed = true
			}
			if rest, ok := strings.CutSuffix(s, tok); ok {
				s = strings.TrimSpace(rest)
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	if s == "" {
		return ""
	}
	// Replace any remaining mid-sentence tokens with their clean filename.
	spans := findAttachmentTokenRanges(s, atts)
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	cursor := 0
	for _, sp := range spans {
		b.WriteString(s[cursor:sp.byteStart])
		b.WriteString(sanitizeAttachmentInlineLabel(sp.att.Name, sp.att.IsImage()))
		cursor = sp.byteEnd
	}
	b.WriteString(s[cursor:])
	return strings.TrimSpace(b.String())
}

func composerAttachmentTextRanges(text string, atts []model.Attachment, pal theme.Palette) []ui.TextRange {
	spans := findAttachmentTokenRanges(text, atts)
	if len(spans) == 0 {
		return nil
	}
	ranges := make([]ui.TextRange, len(spans))
	for i, sp := range spans {
		ranges[i] = ui.TextRange{
			Start:  sp.runeStart,
			End:    sp.runeEnd,
			Color:  pal.Accent,
			Weight: theme.WeightControl,
		}
	}
	return ranges
}

func userMessageAttachmentSpans(text string, atts []model.Attachment, pal theme.Palette) ([]ui.Span, bool) {
	spans := findAttachmentTokenRanges(text, atts)
	if len(spans) == 0 {
		return nil, false
	}
	out := make([]ui.Span, 0, len(spans)*2+1)
	cursor := 0
	pillBG := pal.Accent.Alpha(0.12)
	for _, sp := range spans {
		if sp.byteStart > cursor {
			out = append(out, ui.Span{Text: text[cursor:sp.byteStart]})
		}
		out = append(out, ui.Span{
			Text:       sp.token,
			Color:      pal.Accent,
			Weight:     theme.WeightControl,
			Background: pillBG,
			Radius:     theme.RadiusXS,
			PaddingX:   theme.Space4,
			PaddingY:   theme.Space2 / 2,
		})
		cursor = sp.byteEnd
	}
	if cursor < len(text) {
		out = append(out, ui.Span{Text: text[cursor:]})
	}
	return out, true
}

func textEndsInsideAttachmentToken(text string, atts []model.Attachment) bool {
	if text == "" || len(atts) == 0 {
		return false
	}
	spans := findAttachmentTokenRanges(text, atts)
	for _, sp := range spans {
		if sp.byteEnd == len(text) {
			return true
		}
	}
	return false
}

// commonPrefixSuffixBytes returns rune-aligned longest common prefix and suffix
// lengths in bytes between prev and next without overlapping.
func commonPrefixSuffixBytes(prev, next string) (lcp, lcs int) {
	limit := min(len(prev), len(next))
	for lcp < limit {
		r1, s1 := utf8.DecodeRuneInString(prev[lcp:])
		r2, s2 := utf8.DecodeRuneInString(next[lcp:])
		if r1 != r2 || s1 != s2 {
			break
		}
		lcp += s1
	}
	prevRem := len(prev) - lcp
	nextRem := len(next) - lcp
	for lcs < prevRem && lcs < nextRem {
		r1, s1 := utf8.DecodeLastRuneInString(prev[lcp : len(prev)-lcs])
		r2, s2 := utf8.DecodeLastRuneInString(next[lcp : len(next)-lcs])
		if r1 != r2 || s1 != s2 {
			break
		}
		lcs += s1
	}
	return lcp, lcs
}

func (c *Controller) resetInlineAttachmentStateLocked() {
	c.pendingInlineInsert = nil
	c.recentlyRemovedAtts = nil
	c.composerHasPendingCaret = false
	c.composerPendingCaret = 0
	c.composerSelStart = 0
	c.composerSelEnd = 0
	c.composerSelValid = false
}

func (c *Controller) queueInlineAttachmentLocked(att model.Attachment) {
	tok := attachmentInlineToken(att)
	if strings.Contains(c.draftText, tok) {
		return
	}
	if slices.ContainsFunc(c.pendingInlineInsert, func(existing model.Attachment) bool {
		return existing.Path == att.Path || attachmentInlineToken(existing) == tok
	}) {
		return
	}
	if c.composerMounted {
		c.pendingInlineInsert = append(c.pendingInlineInsert, att)
		return
	}
	selA, selB := utf8.RuneCountInString(c.draftText), utf8.RuneCountInString(c.draftText)
	if c.composerSelValid {
		selA, selB = c.composerSelStart, c.composerSelEnd
	}
	next, caret := insertInlineAttachmentsIntoText(c.draftText, selA, selB, []model.Attachment{att})
	c.draftText = next
	c.composerSelStart = caret
	c.composerSelEnd = caret
	c.composerSelValid = true
	c.composerHasPendingCaret = true
	c.composerPendingCaret = caret
}

func (c *Controller) filterPendingInlineAttachmentsLocked(draft string, pending []model.Attachment) []model.Attachment {
	if len(pending) == 0 {
		return nil
	}
	out := make([]model.Attachment, 0, len(pending))
	seen := make(map[string]bool, len(pending))
	for _, cand := range pending {
		if !slices.ContainsFunc(c.draftAttachments, func(a model.Attachment) bool {
			return a.Path == cand.Path && a.Name == cand.Name
		}) {
			continue
		}
		tok := attachmentInlineToken(cand)
		if seen[tok] || strings.Contains(draft, tok) {
			continue
		}
		seen[tok] = true
		out = append(out, cand)
	}
	return out
}

func (c *Controller) draftTextWithPendingAttachmentsLocked() string {
	if len(c.pendingInlineInsert) == 0 {
		return c.draftText
	}
	toInsert := c.filterPendingInlineAttachmentsLocked(c.draftText, c.pendingInlineInsert)
	if len(toInsert) == 0 {
		return c.draftText
	}
	selA, selB := utf8.RuneCountInString(c.draftText), utf8.RuneCountInString(c.draftText)
	if c.composerSelValid {
		selA, selB = c.composerSelStart, c.composerSelEnd
	}
	next, _ := insertInlineAttachmentsIntoText(c.draftText, selA, selB, toInsert)
	return next
}

func (c *Controller) flushPendingInlineInsertLocked() {
	if len(c.pendingInlineInsert) == 0 {
		return
	}
	pending := c.pendingInlineInsert
	c.pendingInlineInsert = nil
	toInsert := c.filterPendingInlineAttachmentsLocked(c.draftText, pending)
	if len(toInsert) == 0 {
		return
	}
	selA, selB := utf8.RuneCountInString(c.draftText), utf8.RuneCountInString(c.draftText)
	if c.composerSelValid {
		selA, selB = c.composerSelStart, c.composerSelEnd
	}
	next, caret := insertInlineAttachmentsIntoText(c.draftText, selA, selB, toInsert)
	c.draftText = next
	c.composerSelStart = caret
	c.composerSelEnd = caret
	c.composerSelValid = true
	c.composerHasPendingCaret = true
	c.composerPendingCaret = caret
}

func (c *Controller) ensureDraftAttachmentTokensLocked() {
	if len(c.draftAttachments) == 0 {
		return
	}
	var missing []model.Attachment
	for _, a := range c.draftAttachments {
		if !strings.Contains(c.draftText, attachmentInlineToken(a)) {
			missing = append(missing, a)
		}
	}
	if len(missing) == 0 {
		return
	}
	end := utf8.RuneCountInString(c.draftText)
	c.draftText, _ = insertInlineAttachmentsIntoText(c.draftText, end, end, missing)
}

// reconcileDraftAttachmentsLocked keeps c.draftAttachments synchronized when
// the user edits text inside the composer. If a pure deletion (e.g. Backspace,
// Delete, Opt+Backspace) partially damaged one or more inline tokens, it
// returns the rune range [remStart, remEnd) of the broken remnant in nextText
// so the caller can strip it atomically on the same frame.
func (c *Controller) reconcileDraftAttachmentsLocked(prevText, nextText string) (remStartRune, remEndRune int, hasRemnant bool) {
	if prevText == nextText {
		return 0, 0, false
	}

	// 1. Restore any recently removed attachment whose exact token reappeared
	//    (e.g. via Undo / Redo) if its cached file is still present.
	if len(c.recentlyRemovedAtts) > 0 {
		for tok, att := range c.recentlyRemovedAtts {
			if !strings.Contains(nextText, tok) {
				continue
			}
			if slices.ContainsFunc(c.draftAttachments, func(existing model.Attachment) bool {
				return existing.Path == att.Path || attachmentInlineToken(existing) == tok
			}) {
				delete(c.recentlyRemovedAtts, tok)
				continue
			}
			if info, err := os.Lstat(att.Path); err == nil && info.Mode().IsRegular() && info.Size() == att.Size {
				c.draftAttachments = append(c.draftAttachments, att)
			}
			delete(c.recentlyRemovedAtts, tok)
		}
	}

	if len(c.draftAttachments) == 0 {
		return 0, 0, false
	}

	prevSpans := findAttachmentTokenRanges(prevText, c.draftAttachments)
	lcp, lcs := commonPrefixSuffixBytes(prevText, nextText)
	prevEditStart := lcp
	prevEditEnd := len(prevText) - lcs
	nextEditEnd := len(nextText) - lcs
	pureDeletion := nextEditEnd == lcp && prevEditEnd > prevEditStart

	remByteStart := lcp
	remByteEnd := lcp
	brokenRemnant := false

	kept := c.draftAttachments[:0]
	for _, att := range c.draftAttachments {
		tok := attachmentInlineToken(att)
		hadInPrev := strings.Contains(prevText, tok)
		hasInNext := strings.Contains(nextText, tok)
		if hadInPrev && !hasInNext {
			if c.recentlyRemovedAtts == nil {
				c.recentlyRemovedAtts = make(map[string]model.Attachment)
			}
			c.recentlyRemovedAtts[tok] = att
			if pureDeletion {
				for _, sp := range prevSpans {
					if sp.token != tok {
						continue
					}
					if sp.byteStart < prevEditEnd && sp.byteEnd > prevEditStart {
						if sp.byteStart < lcp {
							remByteStart = min(remByteStart, sp.byteStart)
							brokenRemnant = true
						}
						if sp.byteEnd > prevEditEnd {
							remByteEnd = max(remByteEnd, lcp+(sp.byteEnd-prevEditEnd))
							brokenRemnant = true
						}
					}
				}
			}
			continue
		}
		kept = append(kept, att)
	}
	clear(c.draftAttachments[len(kept):])
	c.draftAttachments = kept

	if !brokenRemnant || remByteStart >= remByteEnd {
		return 0, 0, false
	}
	// Cleanly collapse a redundant space left beside the stripped remnant.
	if remByteStart > 0 && nextText[remByteStart-1] == ' ' && remByteEnd < len(nextText) && nextText[remByteEnd] == ' ' {
		remByteEnd++
	} else if remByteStart == 0 && remByteEnd < len(nextText) && nextText[remByteEnd] == ' ' {
		remByteEnd++
	} else if remByteEnd == len(nextText) && remByteStart > 0 && nextText[remByteStart-1] == ' ' {
		remByteStart--
	}
	return utf8.RuneCountInString(nextText[:remByteStart]), utf8.RuneCountInString(nextText[:remByteEnd]), true
}
