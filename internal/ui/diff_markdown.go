package ui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	notemd "block/internal/markdown"
	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	mdparser "github.com/egoist/mygo/ui/markdown/parser"
)

// DiffLineStyle is the look of one rendered line in an AI diff review.
type DiffLineStyle struct {
	// Text colors the line: the diff add/delete foreground or the muted context color.
	Text ui.Color
	// CodeBG sits behind inline code spans.
	CodeBG ui.Color
	// Code marks a line inside a fenced code block (see DiffFenceMask): shown verbatim
	// in the code font, since alone it would parse as a heading or list.
	Code bool
	// Setext is DiffSetextLevels for the line: 1 or 2 shows paragraph text as that
	// heading level, -1 hides the "===" or "---" underline below it.
	Setext int
	// ListNum is DiffListNumbers for the line: the number an ordered item shows
	// ("1." "1." "1." count 1, 2, 3 as in the note); 0 keeps its own.
	ListNum int
	// Refs is DiffRefLabels of the diff: "[部署手册][deploy]" shows its text when
	// "deploy" is defined there.
	Refs map[string]bool
	// Aligns is DiffTableAligns for a table row: each column's alignment from its
	// table's separator ("---:" is right-aligned).
	Aligns []ui.Align
	// Math marks a line of a multi-line display math block (see DiffMathMask): its
	// text shows as math, a delimiter alone as a spacer.
	Math bool
	// RefDef marks a link reference definition's line (see DiffRefDefs), which the
	// note does not show.
	RefDef bool
	// Alert is the title a GitHub alert marker shows ("Note").
	Alert string
	// AlertBody is the number of quote markers before an alert's inline body.
	AlertBody int
	// Fence marks a code fence's opening or closing line (see DiffFenceLines), which
	// the note shows as the block's edge: an opener shows only its language.
	Fence bool
	// Quote is the quote depth of a code line's block (see DiffFenceLines): in
	// "> ```sh" the code shows without its ">" markers.
	Quote int
	// Break is DiffHardBreaks for the line: its trailing "\" breaks the line.
	Break bool
}

// diffSource builds one side's note text and maps its source lines to diff rows.
func diffSource(lines []string, change []int, side int) (string, []int) {
	var source strings.Builder
	var rows []int
	for i, line := range lines {
		if change[i] != -side {
			source.WriteString(strings.TrimRight(line, "\r\n"))
			source.WriteByte('\n')
			rows = append(rows, i)
		}
	}
	return source.String(), rows
}

// DiffListNumbers gives ordered items their note's display numbers. An ordered
// marker read as literal text gets -1, and other lines get 0. Deleted lines use
// the old text, and inserted and unchanged lines use the new text.
func DiffListNumbers(lines []string, change []int) []int {
	out := make([]int, len(lines))
	for _, side := range [2]int{-1, 1} {
		source, rows := diffSource(lines, change, side)
		if !diffOrderedLineRE.MatchString(source) {
			continue
		}
		for _, row := range rows {
			if change[row] == 0 && side < 0 {
				continue
			}
			t := strings.TrimSpace(lines[row])
			t = strings.TrimSpace(diffStripQuotes(t, diffQuoteDepth(t)))
			if diffCellListRE.MatchString(t) {
				out[row] = -1
			}
		}
		var numbering model.NumberedListMarkers
		blocks := notemd.ParseMarkdown(source).Blocks
		for i := range blocks {
			block := &blocks[i]
			num := numbering.Next(block)
			if num > 0 && block.SourceLine > 0 && block.SourceLine <= len(rows) {
				row := rows[block.SourceLine-1]
				if out[row] == -1 && (change[row] != 0 || side > 0) {
					out[row] = num
				}
			}
		}
	}
	return out
}

var diffOrderedLineRE = regexp.MustCompile(`(?m)^[ \t>]*[0-9]{1,9}[.)](?:[ \t]|$)`)

// DiffRefLabels reports the reference labels available on each line's side.
func DiffRefLabels(lines []string, change []int) []map[string]bool {
	labels, _ := DiffReferences(lines, change)
	return labels
}

// DiffRefDefs marks definition lines consumed by the note parser on each side.
func DiffRefDefs(lines []string, change []int) []bool {
	_, defs := DiffReferences(lines, change)
	return defs
}

// DiffReferences reports the available labels and consumed definition lines.
// Deleted rows use the old text and other rows use the new text.
func DiffReferences(lines []string, change []int) (labels []map[string]bool, defs []bool) {
	labels, defs = make([]map[string]bool, len(lines)), make([]bool, len(lines))
	for _, side := range [2]int{-1, 1} {
		source, rows := diffSource(lines, change, side)
		refs, hidden := notemd.LinkReferenceLines(source)
		for _, row := range rows {
			if change[row] != 0 || side > 0 {
				labels[row] = refs
			}
		}
		for _, line := range hidden {
			row := rows[line-1]
			if change[row] != 0 || side > 0 {
				defs[row] = true
			}
		}
	}
	return labels, defs
}

// diffRefLabel normalizes a reference label: case-folded, inner whitespace collapsed.
func diffRefLabel(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// diffFenceTaskPrefix matches the bullet and checkbox of a task carrying a fence.
const diffFenceTaskPrefix = `[-*+] \[[ xX]\] `

// diffContainerRE matches the blockquote and list markers a fence may sit behind.
var diffContainerRE = regexp.MustCompile(`^(?:>\s*|` + diffFenceTaskPrefix + `\s*|(?:[-*+]|\d{1,9}[.)])\s+)+`)

// diffTaskMarkRE matches a task list item's check box with the space after it.
var diffTaskMarkRE = regexp.MustCompile(`^\[[ xX]\][ \t]+`)

// diffItemMarkRE matches a list item marker and the spaces after it.
var diffItemMarkRE = regexp.MustCompile(`^(?:[-*+]|\d{1,9}[.)])[ \t]*`)

// diffItemCol gives the column a list item's content starts at, from its marker
// at the start of t: right behind the marker's spaces, so a quote in it ("1. > 备份")
// is content; an empty item ("1.") takes one space after its marker.
func diffItemCol(t string) int {
	m := diffItemMarkRE.FindString(t)
	if m == t {
		return len(strings.TrimRight(m, " \t")) + 1
	}
	return len(m)
}

// diffListItemRE matches a list item marker at the start of a trimmed line.
var diffListItemRE = regexp.MustCompile(`^(?:[-*+]|\d{1,9}[.)])(?:\s|$)`)

// diffItemInterrupts reports whether a list item marker on a trimmed line may
// interrupt a paragraph: a bullet or "1." with text after it, not "2." or a bare "-".
func diffItemInterrupts(t string) bool {
	m := diffItemStartRE.FindStringSubmatch(t)
	return m != nil && (m[1] == "" || m[1] == "1")
}

// diffItemStartRE matches a list item with text; group 1 is an ordered item's number.
var diffItemStartRE = regexp.MustCompile(`^(?:[-*+]|(\d{1,9})[.)])[ \t]+\S`)

// diffRuleRE matches a thematic break such as "* * *" or "---".
var diffRuleRE = regexp.MustCompile(`^(?:\*[ \t]*){3,}$|^(?:-[ \t]*){3,}$|^(?:_[ \t]*){3,}$`)

// diffHeadingRE matches an ATX heading such as "## Title".
var diffHeadingRE = regexp.MustCompile(`^#{1,6}(?:\s|$)`)

// diffSetextRE matches a setext heading underline ("===" or "--" of any length).
var diffSetextRE = regexp.MustCompile(`^(?:=+|-+)$`)

// diffQuoteRE matches the blockquote markers in front of a fence closer.
var diffQuoteRE = regexp.MustCompile(`^(?:>\s*)+`)

// diffQuoteDepth counts the blockquote markers a trimmed line opens with.
func diffQuoteDepth(t string) int {
	return strings.Count(diffQuoteRE.FindString(t), ">")
}

// diffStripQuotes removes n blockquote markers, each with one optional space after
// it, from the start of a trimmed line; the indent of what follows is kept.
func diffStripQuotes(t string, n int) string {
	for ; n > 0; n-- {
		u := strings.TrimLeft(t, " \t")
		if !strings.HasPrefix(u, ">") {
			break
		}
		t = strings.TrimPrefix(u[1:], " ")
	}
	return t
}

// diffFenceOpen returns the fence run ("```", "~~~~"…) a trimmed line opens, or "".
// A backtick fence's info string may not hold a backtick, so "```x```" is inline code.
func diffFenceOpen(t string) string {
	t = diffContainerRE.ReplaceAllString(t, "")
	for _, f := range [2]string{"```", "~~~"} {
		if strings.HasPrefix(t, f) {
			n := len(t) - len(strings.TrimLeft(t, f[:1]))
			if f[0] == '`' && strings.Contains(t[n:], "`") {
				return ""
			}
			return strings.Repeat(f[:1], n)
		}
	}
	return ""
}

// DiffFenceMask reports, per line, whether it opens, closes or sits inside a fenced
// code block, so diff rows rendered one by one keep the fence's context. A diff mixes
// the old and new text, so each side is scanned on its own: change < 0 lines belong to
// the old text, > 0 to the new one, 0 to both; a line is code if its side says so,
// an unchanged one if the new text does ("# 部署" freed from its fence is a heading).
func DiffFenceMask(lines []string, change []int) []bool {
	old, cur := diffFenceSides(lines, change)
	for i := range old {
		if change[i] >= 0 {
			old[i] = cur[i]
		}
	}
	return old
}

// DiffHardBreaks marks the lines whose trailing "\" is a hard line break: outside
// code, with a line of text after it in the line's own text (an unchanged line: the
// new one). At the end of a paragraph ("备份目录 C:\backup\") the "\" is text.
func DiffHardBreaks(lines []string, change []int) []bool {
	masks, _ := diffScan(lines, change)
	math := diffMathSides(lines, change)
	out := make([]bool, len(lines))
	for si, side := range [2]int{-1, 1} {
		for i, l := range lines {
			if change[i] == -side || side < 0 && change[i] == 0 || masks[si][i] || math[si][i] {
				continue
			}
			l = strings.TrimRight(l, "\r\n")
			if !strings.HasSuffix(l, `\`) || diffEscaped(l, len(l)-1) {
				continue
			}
			// A heading's "\" is text: "## 备份目录 C:\backup\" keeps it.
			lt := strings.TrimSpace(l)
			own := strings.TrimSpace(diffStripQuotes(lt, diffQuoteDepth(lt)))
			if diffHeadingRE.MatchString(own) {
				continue
			}
			// Inside a list a new item ends the paragraph; outside one only an item that
			// may interrupt a paragraph does, so "先备份\" over "2. 验证服务" breaks.
			inItem := diffListItemRE.MatchString(own) || len(l) > len(strings.TrimLeft(l, " \t"))
			for k := i + 1; k < len(lines); k++ {
				if change[k] != -side {
					t := strings.TrimSpace(lines[k])
					in := strings.TrimSpace(diffStripQuotes(t, diffQuoteDepth(t)))
					// A rule, heading, fence or list item below starts a block of its own:
					// over "***" the "\" of "C:\backup\" is text.
					out[i] = in != "" && !masks[si][k] && diffQuoteDepth(t) == diffQuoteDepth(strings.TrimSpace(l)) &&
						!diffRuleRE.MatchString(in) && !diffHeadingRE.MatchString(in) && !diffSetextRE.MatchString(in) &&
						!(inItem && diffListItemRE.MatchString(in) || diffItemInterrupts(in)) && diffFenceOpen(in) == ""
					break
				}
			}
		}
	}
	return out
}

// diffFenceLineRE matches a code fence line ("```sh", "> ~~~", "- ```sh") behind
// quote and list markers; group 1 is the markers, 2 the fence run, 3 its info string.
var diffFenceLineRE = regexp.MustCompile("^((?:>\\s*)*(?:" + diffFenceTaskPrefix + "\\s*|(?:[-*+]|\\d{1,9}[.)])\\s+)?)(`{3,}|~{3,})(.*)$")

// DiffFenceLines marks the opening and closing fence lines of the code blocks in
// DiffFenceMask, each side read on its own (an unchanged line: the new text); "~~~ 输出"
// inside a "~~~" block is a line of code, since a closing fence takes no text. quote
// gives each code line its block's quote depth.
func DiffFenceLines(lines []string, change []int) (fence []bool, quote []int) {
	masks, _, kinds := diffScanFences(lines, change)
	fence, quote = make([]bool, len(lines)), make([]int, len(lines))
	for si, side := range [2]int{-1, 1} {
		depth := 0
		for i, l := range lines {
			if change[i] == -side {
				continue
			}
			k := kinds[si][i]
			if !masks[si][i] {
				depth = 0
			} else if k == 1 {
				depth = diffQuoteDepth(strings.TrimSpace(l))
			}
			// The new text has the last word on a line both sides share.
			if change[i] != 0 || side > 0 {
				fence[i], quote[i] = k != 0, depth
			}
			if k == 2 {
				depth = 0
			}
		}
	}
	return fence, quote
}

// diffFenceSides is DiffFenceMask for the old and the new text separately; a line
// absent from a side is false there.
func diffFenceSides(lines []string, change []int) (old, cur []bool) {
	masks, _ := diffScan(lines, change)
	return masks[0], masks[1]
}

// DiffParaText is the DiffSetextLevels value of a line indented four columns under
// paragraph text: it continues the paragraph, so "    # 打印当前目录" keeps its "#".
const DiffParaText = 3

// DiffSetextLevels reports, per line, the setext heading it belongs to: 1 or 2 for
// its paragraph text, -1 for the underline, DiffParaText for indented paragraph text,
// 0 otherwise. Rendered one by one, "Title"
// would read as a paragraph and "---" as a rule. A changed line takes its own side,
// an unchanged one the new text.
func DiffSetextLevels(lines []string, change []int) []int {
	_, heads := diffScan(lines, change)
	out := make([]int, len(lines))
	for i := range lines {
		out[i] = heads[1][i]
		if change[i] < 0 {
			out[i] = heads[0][i]
		}
	}
	return out
}

// diffScan reads the old and the new text of a diff block by block: masks are the
// diffFenceSides code masks, heads the per-side DiffSetextLevels.
func diffScan(lines []string, change []int) (masks [2][]bool, heads [2][]int) {
	masks, heads, _ = diffScanFences(lines, change)
	return masks, heads
}

// diffScanFences is diffScan that also gives, per side, each fence line: 1 for an
// opener, 2 for a closer, as the scan reads them (indent and quote depth included).
func diffScanFences(lines []string, change []int) (masks [2][]bool, heads [2][]int, fences [2][]int8) {
	for si, side := range [2]int{-1, 1} {
		mask, head := make([]bool, len(lines)), make([]int, len(lines))
		fl := make([]int8, len(lines))
		fence, fenceList, fenceQuote := "", false, 0
		// qCol: behind the quote markers, the content column of the quoted list item
		// the line sits in (0: none); without one, a quoted "```" four columns in is
		// indented code, not a fence.
		qCol := 0
		var paraLines []int
		var parsedSetext map[int]bool
		var refDefs map[int]bool
		var parsedTables map[int]int
		tableID := 0
		// Indented code: four columns in after a blank line (or the start); in a list,
		// four past the item's content column (listCol), since its nested content is
		// indented too.
		// para: the line above is paragraph text, which a "===" underline turns into a heading.
		inIndented, prevBlank, inList, para, listCol := false, true, false, false, 0
		// cols: the content columns of the open list items, innermost last.
		var cols []int
		// mathClose: the delimiter that ends the open display math block ("": none).
		mathClose := ""
		for i, l := range lines {
			if change[i] == -side {
				continue
			}
			t := strings.TrimSpace(l)
			if refDefs == nil && strings.Contains(t, "]:") {
				source, rows := diffSource(lines, change, side)
				_, hidden := notemd.LinkReferenceLines(source)
				refDefs = make(map[int]bool, len(hidden))
				for _, line := range hidden {
					refDefs[rows[line-1]] = true
				}
			}
			if refDefs[i] {
				// A consumed definition cannot be the text of a setext heading.
				prevBlank, inIndented, para, paraLines = true, false, false, nil
				continue
			}
			lead := len(strings.ReplaceAll(l[:len(l)-len(strings.TrimLeft(l, " \t"))], "\t", "    "))
			// A fence opened in a blockquote ends with the quote: at a blank or a line
			// with fewer ">" markers, which is read as ordinary text again. A list fence
			// can contain outdented code and closes at any indentation.
			if fence != "" && fenceQuote > 0 && diffQuoteDepth(t) < fenceQuote {
				fence = ""
			}
			qLead := 0
			if q := diffQuoteDepth(t); fence == "" && q > 0 {
				r := diffStripQuotes(t, q)
				in := strings.TrimLeft(r, " \t")
				qLead = len(strings.ReplaceAll(r[:len(r)-len(in)], "\t", "    "))
				if diffListItemRE.MatchString(in) {
					qCol = qLead + diffItemCol(in)
				} else if in != "" && qLead < qCol {
					qCol = 0
				}
			} else if fence == "" && t != "" {
				qCol = 0
			}
			// A display math block is a block of its own to its closer: "x^2$$" over
			// "---" is no heading.
			if fence == "" && mathClose != "" {
				if strings.HasSuffix(t, mathClose) {
					mathClose = ""
				}
				prevBlank, para, paraLines = false, false, nil
				continue
			}
			if fence == "" {
				if t == "" {
					prevBlank, para, paraLines = true, false, nil
					continue
				}
				ind := len(strings.ReplaceAll(l[:len(l)-len(strings.TrimLeft(l, " \t"))], "\t", "    "))
				if c := diffMathOpen(t); ind < 4 && !inIndented && c != "" {
					mathClose, prevBlank, para, paraLines = c, false, false, nil
					continue
				}
				wasBlank := prevBlank
				prevBlank = false
				// A line left of a nested item's content that does not continue a paragraph
				// (after a blank or a heading, or a fence or quote: "   > 回滚步骤" past
				// "   - 检查环境") belongs to an outer item, and one left of every item's
				// ends the list.
				if len(cols) > 0 && (wasBlank || !para || diffFenceOpen(t) != "" || strings.HasPrefix(t, ">")) &&
					!diffListItemRE.MatchString(t) {
					for len(cols) > 0 && ind < cols[len(cols)-1] {
						cols = cols[:len(cols)-1]
					}
					if len(cols) == 0 {
						inList, listCol = false, 0
					} else {
						listCol = cols[len(cols)-1]
					}
				}
				need := 4
				if inList {
					need += listCol
				}
				indentedCode := ind >= need && (inIndented || wasBlank)
				if indentedCode && IsDiffTableRow(t) {
					if parsedTables == nil {
						parsedTables = diffParsedTableIDs(lines, change, side)
					}
					tableID = parsedTables[i]
				}
				if tableID != 0 && parsedTables[i] == tableID {
					// The note recognizes a pipe table before considering indented code.
					prevBlank, inIndented, para, paraLines = true, false, false, nil
					continue
				}
				tableID = 0
				if indentedCode {
					mask[i], inIndented, para, paraLines = true, true, false, nil
					continue
				}
				if ind >= need && para {
					head[i], paraLines = DiffParaText, append(paraLines, i)
					continue
				}
				inIndented = false
				// In a blockquote the block is read behind its markers: "> 标题" over "> ---"
				// is a heading in the quote.
				inner := t
				q := diffQuoteDepth(t)
				if q > 0 {
					inner = strings.TrimSpace(diffStripQuotes(t, q))
				}
				// A quote line with nothing behind its ">" ends the paragraph above it:
				// "> 原因" over ">" over "> ---" is a rule, not a heading.
				if inner == "" {
					prevBlank, para, paraLines = true, false, nil
					continue
				}
				// A deeper quote starts a paragraph of its own: "   > 回滚步骤" under an
				// item's text.
				if n := len(paraLines); n > 0 && diffQuoteDepth(strings.TrimSpace(lines[paraLines[n-1]])) < q {
					paraLines = nil
				}
				// Under paragraph text "-" or "==" is a setext underline, not an empty list
				// item, which may not interrupt a paragraph; in a list item's content too
				// ("   > 回滚步骤" over "   > ---"), though never under the item's own text.
				inItem := inList && ind >= listCol && ind < listCol+4 ||
					qCol > 0 && q > 0 && qLead >= qCol && qLead < qCol+4
				setext := para && (ind < 4 && !inList || inItem) && diffSetextRE.MatchString(inner)
				var previous string
				if n := len(paraLines); setext && refDefs != nil && n > 0 {
					previous = strings.TrimSpace(lines[paraLines[n-1]])
					previous = strings.TrimSpace(diffStripQuotes(previous, diffQuoteDepth(previous)))
				}
				// The note keeps unused definitions and plain quoted "===" as text.
				// Confirm these candidates before hiding the underline.
				if setext && (q > 0 && inner[0] == '=' || strings.HasPrefix(previous, "[") && strings.Contains(previous, "]:")) {
					if parsedSetext == nil {
						parsedSetext = make(map[int]bool)
						source, rows := diffSource(lines, change, side)
						for _, block := range notemd.ParseMarkdown(source).Blocks {
							if (block.Kind == model.BlockHeading1 || block.Kind == model.BlockHeading2) &&
								block.SourceLine > 0 && block.SourceEndLine > block.SourceLine && block.SourceEndLine <= len(rows) {
								parsedSetext[rows[block.SourceEndLine-1]] = true
							}
						}
					}
					setext = parsedSetext[i]
				}
				item := !setext && diffListItemRE.MatchString(t) && !diffRuleRE.MatchString(t)
				// blk: the line's block behind its markers. An item's text is inline only in
				// the note: "- ### 安装" shows its "###" and ends no block.
				blk, itemLine := inner, false
				if item || !setext && inner != t && diffListItemRE.MatchString(inner) && !diffRuleRE.MatchString(inner) {
					blk = strings.TrimSpace(diffContainerRE.ReplaceAllString(inner, ""))
					if diffListItemRE.FindString(blk) == blk {
						blk = "" // an empty item ("-")
					}
					// The item's text starts a paragraph of its own.
					paraLines, itemLine = nil, true
				}
				if item {
					for len(cols) > 0 && cols[len(cols)-1] > ind {
						cols = cols[:len(cols)-1]
					}
					listCol = ind + diffItemCol(t)
					cols = append(cols, listCol)
				}
				// Paragraph text at the margin continues the item's paragraph lazily
				// ("1. 部署" over "补充说明："), so the list stays open.
				lazy := para && !setext && !item && !strings.HasPrefix(t, ">") && diffFenceOpen(t) == "" &&
					!diffRuleRE.MatchString(t) && !diffHeadingRE.MatchString(t) && !diffMathStart(t)
				inList = item || (!setext || inItem) && inList && (ind > 0 || lazy)
				if !inList {
					cols = nil
				}
				// A rule, heading or setext underline ends its block on that line, so code
				// may follow at once. Indented four or more, such a line is paragraph text.
				ends := setext || !itemLine && (ind < 4 || inList && ind < listCol+4) && (diffRuleRE.MatchString(blk) || diffHeadingRE.MatchString(blk) || diffMathStart(blk))
				prevBlank, para = ends, !ends && blk != ""
				if setext && diffSetextText(lines, paraLines, q) {
					for _, p := range paraLines {
						head[p] = 2 - min(1, strings.Count(t, "="))
					}
					head[i] = -1
				}
				paraLines = append(paraLines, i)
				if !para {
					paraLines = nil
				}
			}
			if fence != "" {
				mask[i] = true
				// A quoted fence closes at its own quote depth; a plain fence
				// treats a leading ">" as code. The note allows any closer indent.
				if fenceQuote > 0 {
					t = strings.TrimLeft(diffStripQuotes(t, fenceQuote), " \t")
				}
				if strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
					// Code may follow at once, unless the fence sat in a list item, whose
					// content is indented the same way.
					fence, prevBlank, inIndented = "", !fenceList, false
					fl[i] = 2
				}
				continue
			}
			// Indented four columns (past a list item's content) "```" is paragraph text
			// or code, never a fence.
			lim := 4
			if inList {
				lim += listCol
			}
			if fence = diffFenceOpen(t); fence != "" && (lead >= lim || diffQuoteDepth(t) > 0 && qLead >= 4+qCol) {
				fence = ""
			}
			if fence != "" {
				mask[i], para, paraLines = true, false, nil
				fl[i] = 1
				fenceQuote = diffQuoteDepth(t)
				fenceList = inList || diffListItemRE.MatchString(diffQuoteRE.ReplaceAllString(t, ""))
			}
		}
		masks[si], heads[si], fences[si] = mask, head, fl
	}
	return masks, heads, fences
}

// diffMathOpen gives the closer of a display math block a trimmed line opens and
// leaves open ("$$" or "\\[" with no closer after it), or "".
func diffMathOpen(t string) string {
	for _, d := range [2][2]string{{"$$", "$$"}, {`\[`, `\]`}} {
		if strings.HasPrefix(t, d[0]) && !strings.Contains(t[len(d[0]):], d[1]) {
			return d[1]
		}
	}
	return ""
}

// diffMathStart reports whether a trimmed line opens display math ("$$" or "\["),
// which is a block of its own: a "---" under "$$x^2$$" is a rule, not an underline.
// A closing delimiter with text after it makes the line inline math in a paragraph.
func diffMathStart(t string) bool {
	for _, d := range [2][2]string{{"$$", "$$"}, {`\[`, `\]`}} {
		if strings.HasPrefix(t, d[0]) {
			body := t[len(d[0]):]
			j := strings.Index(body, d[1])
			return j < 0 || strings.TrimSpace(body[j+len(d[1]):]) == ""
		}
	}
	return false
}

// diffSetextText reports whether the paragraph lines above an underline form a plain
// setext heading: not a list item or table, and in the underline's blockquote depth
// q, since a quoted paragraph over a bare "---" is a rule (no lazy underline). Bar
// lines are paragraph text until a separator row makes them a table: "| A |" over
// "---" is a heading, since the underline is read first.
func diffSetextText(lines []string, para []int, q int) bool {
	for j, p := range para {
		t := strings.TrimSpace(lines[p])
		if diffQuoteDepth(t) != q {
			return false
		}
		t = strings.TrimSpace(diffStripQuotes(t, q))
		if diffListItemRE.MatchString(t) || j > 0 && IsDiffTableSep(t) {
			return false
		}
	}
	return len(para) > 0
}

// SyncDiffTableSeps decides each changed table separator row, which the review views
// hide, by checking the text the selection would write: in every table that results,
// exactly one separator sits right under the header row and none anywhere else, so a
// partial accept never leaves an orphan "| --- |" nor turns a table into a paragraph
// by accident. applied[i] says whether changed line i is taken; unchanged lines are
// ignored. A line the selection drops (a deleted blank, or a rejected inserted one)
// that would merge two tables is kept as well. When the table has visible changed
// rows, its new separator is used only if one of them is taken; a table shown
// unchanged (an alignment change, or a table turned into text) follows the AI's text.
func SyncDiffTableSeps(lines []string, change []int, applied []bool) {
	shown := DiffFenceMask(lines, change)
	_, seps := DiffTableRoles(lines, change)
	cand := func(k int) bool { return change[k] != 0 && !shown[k] && seps[k] }
	kept := func(k int) bool { return change[k] == 0 || (change[k] < 0) != applied[k] }
	take := func(k int, in bool) { applied[k] = (change[k] > 0) == in }
	tables, members := diffTableMembership(lines, change)
	for diffSepPass(lines, change, applied, cand, kept, take, tables, members, seps) {
	}
}

// diffSepPass is one pass of SyncDiffTableSeps over the written text. It reports
// whether it had to keep a dropped line that would merge two tables (losing the
// blank between them leaves a second separator as a data row); the next pass then
// sees them apart.
func diffSepPass(lines []string, change []int, applied []bool, cand, kept func(int) bool,
	take func(int, bool), tables [2][]int, members [2][]bool, seps []bool) bool {
	trim := func(k int) string { return strings.TrimSpace(lines[k]) }
	oldTable, newTable := tables[0], tables[1]
	// Read rows in the text that would be written. Include a fitting separator
	// under an indented row in this scan: without it, the note can read the
	// prospective table as indented code.
	var res []int
	var resText []string
	for k := range lines {
		if cand(k) {
			if len(res) == 0 {
				continue
			}
			h := res[len(res)-1]
			if cand(h) || diffTableIndent(lines[h]) == 0 && diffTableIndent(lines[k]) == 0 ||
				!IsDiffTableRow(trim(h)) || len(ParseDiffTableCells(trim(h))) != len(ParseDiffTableCells(trim(k))) {
				continue
			}
		} else if !kept(k) {
			continue
		}
		res, resText = append(res, k), append(resText, lines[k])
	}
	resCode, _ := diffFenceSides(resText, make([]int, len(resText)))
	row := make([]bool, len(lines))
	for j, k := range res {
		row[k] = !cand(k) && !resCode[j] && IsDiffTableRow(trim(k))
	}

	for i := 0; i < len(lines); {
		if !cand(i) && !row[i] && (kept(i) || oldTable[i] == 0) {
			i++
			continue
		}
		// A run is one block of rows in the result: kept rows plus the hidden separators
		// among them (and the deleted rows around them). Dropped lines are see-through;
		// any other kept line ends it.
		var rows, cands, dels, ins, drops []int
	run:
		for ; i < len(lines); i++ {
			switch {
			case cand(i):
				cands = append(cands, i)
			case !kept(i):
				switch {
				case oldTable[i] > 0:
					dels = append(dels, i)
				case newTable[i] > 0:
					ins = append(ins, i)
				default:
					drops = append(drops, i)
				}
			case row[i]:
				if len(rows) > 0 {
					prev := rows[len(rows)-1]
					if diffTableIndent(lines[prev]) != diffTableIndent(lines[i]) &&
						!(members[0][prev] && members[0][i] && oldTable[prev] == oldTable[i]) &&
						!(members[1][prev] && members[1][i] && newTable[prev] == newTable[i]) {
						break run
					}
				}
				rows = append(rows, i)
			default:
				break run
			}
		}
		for _, k := range cands {
			take(k, false)
		}
		if len(rows) == 0 {
			continue
		}
		// A separator already kept below the first row fixes the table; a data row that
		// merely looks like one ("| --- |" under other rows) does not.
		fixed := false
		for _, r := range rows[1:] {
			fixed = fixed || seps[r]
		}
		// Two rows that meet here but were one table in neither text were split by a
		// line the selection drops (the blank between two tables): keep it. Rows with
		// no separator among them are paragraph text, which may merge.
		sep := fixed || len(cands) > 0 || IsDiffTableSep(trim(rows[0]))
		again := false
		for j := 1; j < len(rows) && sep; j++ {
			a, b := rows[j-1], rows[j]
			sameOld := change[a] <= 0 && change[b] <= 0 && oldTable[a] != 0 && oldTable[a] == oldTable[b]
			sameNew := change[a] >= 0 && change[b] >= 0 && newTable[a] != 0 && newTable[a] == newTable[b]
			if sameOld || sameNew {
				continue
			}
			// One line is enough: a blank first, else what the old text had there.
			best := -1
			for _, d := range drops {
				if a < d && d < b && (best < 0 || diffGapRank(lines[d], change[d]) < diffGapRank(lines[best], change[best])) {
					best = d
				}
			}
			if best >= 0 {
				applied[best], again = change[best] > 0, true
			}
		}
		if again {
			return true
		}
		// A block holds one table: the row right above its separator is the header (rows
		// above that are paragraph text) and every row after it is data.
		if fixed {
			continue
		}
		// taken: a visible change of this very table (a row from its header down in
		// that text, not paragraph text above it) is accepted, so its new form wins;
		// touched: it has one at all. A table the review shows unchanged follows the
		// AI's text, so a separator removed to turn it into text stays removed.
		taken, touched := false, false
		oldIDs, newIDs := map[int]bool{}, map[int]bool{}
		for _, r := range rows {
			taken = taken || change[r] > 0 && members[1][r]
			touched = touched || change[r] != 0
			if change[r] <= 0 {
				oldIDs[oldTable[r]] = true
			}
			if change[r] >= 0 {
				newIDs[newTable[r]] = true
			}
		}
		for _, d := range dels {
			taken = taken || oldIDs[oldTable[d]] && members[0][d]
			touched = touched || oldIDs[oldTable[d]]
		}
		for _, n := range ins {
			touched = touched || newIDs[newTable[n]]
		}
		newSide := taken || !touched
		// fits: k can sit under its header, the last row above it. A header of k's own
		// side must be the very row k sat under in its text, so a separator never turns
		// a row that was text in that version into a header (both headers dropped leave
		// text); and the cell counts must match, or the result reads as text.
		fits := func(k int) (bool, int) {
			h := rows[0]
			for _, r := range rows {
				if r < k {
					h = r
				}
			}
			own := change[h] == 0 || (change[h] > 0) == (change[k] > 0)
			above := k - 1
			for above >= 0 && change[above] == -change[k] {
				above--
			}
			cols := len(ParseDiffTableCells(trim(h))) == len(ParseDiffTableCells(trim(k)))
			return k > rows[0] && cols && !(own && h != above), h
		}
		pick := -1
		for _, k := range cands {
			// A changed header keeps its own version's separator (and alignment); under
			// an unchanged one the winning side's is used. None there reads as text.
			ok, h := fits(k)
			side := newSide
			if change[h] != 0 {
				side = change[h] > 0
			}
			if ok && (change[k] > 0) == side {
				pick = k
				break
			}
		}
		// Both versions have a separator, but the chosen one would land under a row of
		// the other version (kept old rows sit above the new separator): one that sits
		// under its own header keeps the table, with the other alignment.
		var sides [2]bool
		for _, k := range cands {
			sides[(change[k]+1)/2] = true
		}
		for _, k := range cands {
			if ok, h := fits(k); pick < 0 && sides[0] && sides[1] && ok &&
				(change[h] == 0 || (change[h] > 0) == (change[k] > 0)) {
				pick = k
			}
		}
		if pick >= 0 {
			take(pick, true)
		}
	}
	return false
}

// DiffTableRoles reports, per line, whether it is a table's header row or its
// separator in its own text (the old one for change < 0, the new one for > 0 and 0:
// a table wrapped in a fence shows its "| --- |" as code). A separator must follow a row of as many cells, and
// only the first one does: a later "| --- |" is a data row and stays visible.
func DiffTableRoles(lines []string, change []int) (header, sep []bool) {
	header, sep = make([]bool, len(lines)), make([]bool, len(lines))
	diffTableRuns(lines, change, func(si int, run []int, h int) {
		if h >= 0 {
			// An unchanged header is the new text's: with the separator gone it is text.
			header[run[h]] = header[run[h]] || si == 1 || change[run[h]] < 0
			sep[run[h+1]] = sep[run[h+1]] || si == 1 || change[run[h+1]] < 0
		}
	})
	return header, sep
}

// diffTableMembership gives each run an ID and marks the rows from its header
// onward as table members. Rows before the header are paragraph text.
func diffTableMembership(lines []string, change []int) (ids [2][]int, members [2][]bool) {
	ids = [2][]int{make([]int, len(lines)), make([]int, len(lines))}
	members = [2][]bool{make([]bool, len(lines)), make([]bool, len(lines))}
	diffTableRuns(lines, change, func(si int, run []int, h int) {
		for j, k := range run {
			ids[si][k] = run[0] + 1
			members[si][k] = h >= 0 && j >= h
		}
	})
	return ids, members
}

func diffTableIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// diffTableRuns visits contiguous pipe rows outside code, on the old side and then
// the new side. An indent change splits a run unless both rows are in one note table.
// h is the index of the run's header or -1 for a run of plain text.
func diffTableRuns(lines []string, change []int, fn func(side int, run []int, h int)) {
	old, cur := diffFenceSides(lines, change)
	trim := func(k int) string { return strings.TrimSpace(lines[k]) }
	for si, side := range [2]int{-1, 1} {
		code := [2][]bool{old, cur}[si]
		var run []int
		var parsedIDs map[int]int
		flush := func() {
			h := -1
			for j := 1; j < len(run) && h < 0; j++ {
				if IsDiffTableSep(trim(run[j])) &&
					len(ParseDiffTableCells(trim(run[j-1]))) == len(ParseDiffTableCells(trim(run[j]))) {
					h = j - 1
				}
			}
			if len(run) > 0 {
				fn(si, run, h)
			}
			run = nil
		}
		for k := range lines {
			if change[k] == -side {
				continue
			}
			if code[k] || !IsDiffTableRow(trim(k)) {
				flush()
				continue
			}
			if end := len(run) - 1; end >= 0 && diffTableIndent(lines[run[end]]) != diffTableIndent(lines[k]) {
				if parsedIDs == nil {
					parsedIDs = diffParsedTableIDs(lines, change, side)
				}
				if id := parsedIDs[k]; id == 0 || parsedIDs[run[end]] != id {
					flush()
				}
			}
			run = append(run, k)
		}
		flush()
	}
}

func diffParsedTableIDs(lines []string, change []int, side int) map[int]int {
	source, rows := diffSource(lines, change, side)
	ids := make(map[int]int)
	for _, block := range notemd.ParseMarkdown(source).Blocks {
		if block.Kind == model.BlockTable && block.SourceLine > 0 && block.SourceEndLine <= len(rows) {
			for _, row := range rows[block.SourceLine-1 : block.SourceEndLine] {
				ids[row] = block.SourceLine
			}
		}
	}
	return ids
}

// diffGapRank orders the dropped lines that could keep two tables apart: a blank,
// then a deleted line (the old text had it), then a rejected inserted one.
func diffGapRank(line string, change int) int {
	switch {
	case strings.TrimSpace(line) == "":
		return 0
	case change < 0:
		return 1
	}
	return 2
}

// diffLinkDest matches a link destination: <with spaces> or bare, with balanced
// parentheses nested up to eight deep; "\(" or "\)" is an ordinary character.
var diffLinkDest = func() string {
	unit := `(?:\\\S|[^()\s\\])`
	paren := `\(` + unit + `*\)`
	for range 7 {
		paren = `\((?:` + unit + `|` + paren + `)*\)`
	}
	return `(?:<[^<>\n]*>|(?:` + unit + `|` + paren + `)*)`
}()

// diffLinkTitle matches an optional link title: "t", 't' or (t), where a backslash
// escapes the closing mark ("版本 \"Beta\"").
const diffLinkTitle = `(?:\s+(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\((?:\\.|[^)\\])*\)))?`

var (
	// Spaces may pad the destination: "[Docs]( /docs )" is a link too. In the text an
	// escaped bracket ("\]") is literal, and two levels of brackets may nest
	// ("![构建状态 [CI]](…)", "[app/[[...slug]]/page.tsx](…)").
	diffImageRE    = regexp.MustCompile(`!\[((?:\\.|[^\[\]\\]|\[(?:[^\[\]]|\[[^\[\]]*\])*\])*)\]\(\s*(` + diffLinkDest + `)` + diffLinkTitle + `\s*\)`)
	diffLinkRE     = regexp.MustCompile(`\[((?:\\.|[^\[\]\\]|\[(?:[^\[\]]|\[[^\[\]]*\])*\])+)\]\(\s*` + diffLinkDest + diffLinkTitle + `\s*\)`)
	diffRefLinkRE  = regexp.MustCompile(`!?\[((?:\\.|[^\[\]\\]|\[(?:[^\[\]]|\[[^\[\]]*\])*\])+)\](?:\[((?:\\.|[^\[\]\\])*)\])?`)
	diffAutolinkRE = regexp.MustCompile(`<([A-Za-z][A-Za-z0-9+.-]{1,31}:[^<>\s]*|[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*)>`)
)

// CodeSpans returns the [start, end) byte ranges of the code spans in s, each
// delimited by equal backtick runs.
func CodeSpans(s string) [][2]int {
	var spans [][2]int
	for i := 0; i < len(s); {
		// A backslash-escaped backtick is literal and opens nothing.
		if s[i] != '`' || diffEscaped(s, i) {
			i++
			continue
		}
		run := len(s[i:]) - len(strings.TrimLeft(s[i:], "`"))
		end := -1
		for j := i + run; j < len(s); {
			if s[j] != '`' {
				j++
				continue
			}
			r := len(s[j:]) - len(strings.TrimLeft(s[j:], "`"))
			if r == run {
				end = j + r
				break
			}
			j += r
		}
		if end < 0 {
			i += run
			continue
		}
		spans = append(spans, [2]int{i, end})
		i = end
	}
	return spans
}

// diffLiteralEscaper backslash-escapes the inline Markdown markers in plain text.
var diffLiteralEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "~", `\~`, "[", `\[`, "]", `\]`, "$", `\$`, "&", `\&`)

// diffAutolinkEscaper is diffLiteralEscaper with brackets as entities.
var diffAutolinkEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "~", `\~`, "[", "&#91;", "]", "&#93;", "$", `\$`, "&", `\&`)

// diffEscaped reports whether the byte at i follows an odd run of backslashes.
func diffEscaped(s string, i int) bool {
	n := 0
	for i-n > 0 && s[i-n-1] == '\\' {
		n++
	}
	return n%2 == 1
}

// PlainLinks turns the links, images and autolinks in s into their text; refs are
// the defined reference labels (see DiffRefLabels).
func PlainLinks(refs map[string]bool, s string) string { return diffPlainLinks(s, refs) }

// diffPlainLinks turns links into their text: a link inside a diff row would take the
// click (opening a browser) instead of the row's accept toggle. Links are found with
// code spans blanked out, so code is never rewritten and brackets inside it don't
// hide a link.
func diffPlainLinks(s string, refs map[string]bool) string {
	for _, re := range []*regexp.Regexp{diffImageRE, diffLinkRE, diffAutolinkRE, diffRefLinkRE} {
		if re == diffRefLinkRE && len(refs) == 0 {
			continue
		}
		masked := []byte(s)
		for _, sp := range CodeSpans(s) {
			for k := sp[0]; k < sp[1]; k++ {
				masked[k] = 'x'
			}
		}
		var b strings.Builder
		last := 0
		for _, m := range re.FindAllSubmatchIndex(masked, -1) {
			if diffEscaped(s, m[0]) {
				// "\<…>" or "\[…](…)" is literal text, not a link.
				continue
			}
			text := s[m[2]:m[3]]
			if re == diffRefLinkRE {
				// "[text][label]", "[label][]" or "[label]" links only when the label is
				// defined; "[label]: …" is the definition itself.
				label := text
				if m[4] >= 0 && m[5] > m[4] {
					label = s[m[4]:m[5]]
				}
				// Only a lone "[label]" at the start may be a definition or inline link.
				short := m[4] < 0
				if !refs[diffRefLabel(label)] || short && m[1] < len(s) && (s[m[1]] == '(' || s[m[1]] == ':' && m[0] == 0) {
					continue
				}
				b.WriteString(s[last:m[0]])
				b.WriteString(diffUnlinkURLs(diffInlineStart(text)))
				last = m[1]
				continue
			}
			b.WriteString(s[last:m[0]])
			if text == "" && len(m) > 4 && m[4] >= 0 {
				// An image without alt text shows its path, as code so "_" stays literal.
				if p := strings.Trim(s[m[4]:m[5]], "<>"); p != "" && !strings.Contains(p, "`") {
					text = "`" + p + "`"
				}
			}
			if re == diffAutolinkRE {
				// An autolink shows its address verbatim, so "__tests__" is not bold;
				// brackets go as entities, since "\[status\]" would read as math.
				text = diffAutolinkEscaper.Replace(text)
			} else {
				// Link text is inline: "[# Release](…)" must not become a heading.
				text = diffUnlinkURLs(diffInlineStart(text))
			}
			b.WriteString(text)
			last = m[1]
		}
		b.WriteString(s[last:])
		s = b.String()
	}
	return s
}

type diffMDKey struct{ text, code ui.Color }

var diffMDOpts = map[diffMDKey]*markdown.Options{}

func diffMarkdownOptions(st DiffLineStyle) *markdown.Options {
	k := diffMDKey{st.Text, st.CodeBG}
	if o, ok := diffMDOpts[k]; ok {
		return o
	}
	hs := func(size float32) markdown.HeadingStyle {
		return markdown.HeadingStyle{Size: size, Weight: theme.WeightTitle, Color: st.Text}
	}
	// ShareSelection: no per-line selectable, so clicks still reach the row toggles.
	// No bare autolinks (they would take the click) and no tables (rows are split
	// into cells by DiffTableRow).
	ext := mdparser.ExtTaskLists | mdparser.ExtStrikethrough | mdparser.ExtMath | mdparser.ExtAlerts
	o := &markdown.Options{ShareSelection: true, Extensions: ext, Theme: &markdown.Theme{
		FontSize:       theme.FontBody,
		LineHeight:     1.5,
		Text:           st.Text,
		Muted:          st.Text,
		Link:           st.Text,
		Strong:         st.Text,
		StrongWeight:   theme.WeightTitle,
		Code:           st.Text,
		CodeBackground: st.CodeBG,
		BlockSpacing:   0.01,
		ItemSpacing:    0.01,
		Headings:       [6]markdown.HeadingStyle{hs(1.3), hs(1.18), hs(1.08), hs(1), hs(1), hs(1)},
		QuoteText:      st.Text,
	}}
	diffMDOpts[k] = o
	return o
}

// DiffMarkdownLine renders one Markdown source line of a diff the way the note shows
// it (headings, emphasis, inline code, list markers) instead of as raw source.
// Blank lines collapse to a thin spacer so paragraphs keep their rhythm.
func DiffMarkdownLine(c *ui.Context, line string, st DiffLineStyle) ui.Element {
	line = strings.TrimRight(line, "\r\n")
	if st.Alert != "" || st.AlertBody > 0 {
		trimmed := strings.TrimLeft(line, " \t")
		body := "**" + st.Alert + "**"
		depth := 1
		if st.AlertBody > 0 {
			depth = st.AlertBody
			body = strings.TrimLeft(diffStripQuotes(trimmed, depth), " \t")
			body = diffInlineStart(diffLiteralStart(diffEscapeURLs(diffPlainLinks(body, st.Refs))))
		}
		if body == "" {
			return ui.Box(c).FillWidth().Height(theme.Space4)
		}
		indent := len(strings.ReplaceAll(line[:len(line)-len(trimmed)], "\t", "    "))
		return ui.Box(c).Grow(1).MinWidth(0).Padding(0, 0, 0, float32(indent/2)*theme.Space8).Children(func() {
			markdown.View(c, strings.Repeat("> ", depth)+body, diffMarkdownOptions(st))
		})
	}
	if strings.TrimSpace(line) == "" || (st.Setext < 0 || st.RefDef) && !st.Code {
		return ui.Box(c).FillWidth().Height(theme.Space4)
	}
	if st.Fence {
		// The language is the info string's first word: "```sh title=x" shows sh.
		info := strings.Fields(strings.TrimLeft(diffFenceLineRE.ReplaceAllString(strings.TrimSpace(line), "$3"), "`~"))
		// A fence opening a list item ("1. ```bash") keeps the item's marker.
		if lead := diffFenceLineRE.ReplaceAllString(strings.TrimSpace(line), "$1"); strings.ContainsAny(lead, "-*+.)") {
			if m := diffCellListRE.FindStringSubmatchIndex(lead[len(diffQuoteRE.FindString(lead)):]); m != nil && st.ListNum > 0 {
				q := diffQuoteRE.FindString(lead)
				lead = q + strconv.Itoa(st.ListNum) + lead[len(q)+m[3]:]
			}
			label := ""
			if len(info) > 0 {
				label = "`" + info[0] + "`"
			}
			return ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				markdown.View(c, lead+label, diffMarkdownOptions(st))
			})
		}
		if len(info) == 0 {
			return ui.Box(c).FillWidth().Height(theme.Space4)
		}
		return ui.Text(c, info[0]).Font("monospace").FontSize(theme.FontBody).TextColor(st.Text).Grow(1).MinWidth(0)
	}
	if st.Math {
		t := strings.TrimSpace(line)
		for _, d := range [2][2]string{{"$$", "$$"}, {`\[`, `\]`}} {
			if strings.HasPrefix(t, d[0]) {
				t = t[len(d[0]):]
			}
			t = strings.TrimSuffix(t, d[1])
		}
		if t = strings.TrimSpace(t); t == "" {
			return ui.Box(c).FillWidth().Height(theme.Space4)
		}
		return ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			markdown.View(c, "$$"+t+"$$", diffMarkdownOptions(st))
		})
	}
	if st.Code {
		if st.Quote > 0 {
			line = diffStripQuotes(line, st.Quote)
		}
		return ui.Text(c, strings.ReplaceAll(line, "\t", "    ")).Font("monospace").FontSize(theme.FontBody).
			TextColor(st.Text).Grow(1).MinWidth(0)
	}
	// A hard line break's "\" is no text: "安装完成\" shows 安装完成.
	if st.Break {
		line = line[:len(line)-1]
	}
	// Leading spaces become padding: four of them alone would parse as a code block,
	// and a nested list item keeps its depth.
	body := strings.TrimLeft(line, " \t")
	indent := len(strings.ReplaceAll(line[:len(line)-len(body)], "\t", "    "))
	return ui.Box(c).Grow(1).MinWidth(0).Padding(0, 0, 0, float32(indent/2)*theme.Space8).Children(func() {
		// Links turn into their text first, so "[\[ A \]](…)" or "[v2 #](…)" is guarded too.
		// A line of its own starting with "\[" is display math, as in the note.
		math := strings.HasPrefix(body, `\[`)
		// An ordered item shows the number it has in its list, not the one written.
		// A marker that is paragraph text there (-1) gets its delimiter escaped.
		q := diffQuoteRE.FindString(body)
		if m := diffCellListRE.FindStringSubmatchIndex(body[len(q):]); m != nil && st.ListNum != 0 {
			rest := body[len(q):]
			if st.ListNum > 0 {
				body = q + strconv.Itoa(st.ListNum) + rest[m[3]:]
			} else {
				body = q + rest[:m[3]] + `\` + rest[m[3]:]
			}
		}
		// An item's text is inline only in the note: "- ### 安装" and "1. > 保留配置"
		// show their "###" and ">", behind a task's check box too.
		if rest := body[len(q):]; st.ListNum >= 0 && diffListItemRE.MatchString(rest) && !diffRuleRE.MatchString(rest) {
			k := len(q) + len(diffItemMarkRE.FindString(rest))
			k += len(diffTaskMarkRE.FindString(body[k:]))
			if after := body[k:]; strings.HasPrefix(after, ">") || diffHeadingRE.MatchString(after) {
				body = body[:k] + `\` + after
			}
		}
		body = diffEscapeURLs(diffPlainLinks(body, st.Refs))
		// Only bullet items become tasks in the note. An entity keeps the
		// ordered item's opening bracket visible without triggering mygo's checkbox.
		if marker := diffCellListRE.FindString(body[len(q):]); marker != "" {
			k := len(q) + len(marker)
			after := strings.TrimLeft(body[k:], " \t")
			if diffTaskMarkRE.MatchString(after) || after == "[ ]" || after == "[x]" || after == "[X]" {
				k = len(body) - len(after)
				body = body[:k] + "&#91;" + after[1:]
			}
		}
		if !math {
			body = diffLiteralStart(body)
		}
		if st.Setext == DiffParaText {
			body = diffInlineStart(body)
		} else if st.Setext > 0 && !st.Code {
			// As an ATX heading a trailing "#" run would read as a closing sequence,
			// unless it is escaped already ("Title \#").
			if h := strings.TrimRight(body, " \t"); strings.HasSuffix(h, "#") {
				if k := len(strings.TrimRight(h, "#")); !diffEscaped(h, k) {
					body = h[:k] + `\` + h[k:]
				}
			}
			// In a blockquote the heading marker goes behind the quote markers.
			q := diffQuoteRE.FindString(body)
			body = q + strings.Repeat("#", st.Setext) + " " + body[len(q):]
		}
		markdown.View(c, body, diffMarkdownOptions(st))
	})
}

// DiffAlertTitles gives each GitHub alert marker its title, using the note's
// callout boundaries. Deleted lines use the old text and other lines use the new text.
func DiffAlertTitles(lines []string, change []int) []string {
	titles, _ := DiffAlerts(lines, change)
	return titles
}

// DiffAlerts gives the title of each GitHub alert and the quote depth of its body.
func DiffAlerts(lines []string, change []int) (titles []string, bodies []int) {
	titles, bodies = make([]string, len(lines)), make([]int, len(lines))
	for _, side := range [2]int{-1, 1} {
		source, rows := diffSource(lines, change, side)
		if !strings.Contains(source, "[!") {
			continue
		}
		for _, block := range notemd.ParseMarkdown(source).Blocks {
			if block.Kind != model.BlockCallout || block.SourceLine < 1 || block.SourceLine > len(rows) {
				continue
			}
			row := rows[block.SourceLine-1]
			t := strings.TrimSpace(lines[row])
			depth := diffQuoteDepth(t)
			// Custom callouts use different markers; this view renders GitHub alerts.
			if depth == 0 || !strings.HasPrefix(strings.TrimSpace(diffStripQuotes(t, depth)), "[!") {
				continue
			}
			if change[row] != 0 || side > 0 {
				title := string(block.Callout)
				titles[row] = title[:1] + strings.ToLower(title[1:])
			}
			for _, row := range rows[block.SourceLine:min(block.SourceEndLine, len(rows))] {
				if change[row] != 0 || side > 0 {
					bodies[row] = depth
				}
			}
		}
	}
	return titles, bodies
}

// diffLiteralStart keeps a line or cell start the parser would swallow: a link
// reference definition renders as nothing (its colon gets escaped), and an escaped
// "\[" would open display math (it becomes an entity, shown as a bracket).
func diffLiteralStart(s string) string {
	if q := diffQuoteRE.FindString(s); diffLinkDefRE.MatchString(s[len(q):]) {
		s = strings.Replace(s, "]:", `]\:`, 1)
	}
	if strings.HasPrefix(s, `\[`) {
		return "&#91;" + s[2:]
	}
	return s
}

// diffBareURLRE matches the start of a bare link the note turns into a link:
// "https://", "http://", "ftp://" or "www.".
var diffBareURLRE = regexp.MustCompile(`(?i)(?:https?|ftp)://[^\s<]|www\.[^\s<]`)

// BareURLs gives the spans of the bare links in s outside code spans, as the note
// reads them: to a space, "<" or punctuation beyond ASCII, less trailing
// punctuation and unbalanced ")". Inside one "_" or "*" is no emphasis.
func BareURLs(s string) [][2]int {
	masked := []byte(s)
	for _, sp := range CodeSpans(s) {
		for k := sp[0]; k < sp[1]; k++ {
			masked[k] = ' '
		}
	}
	var out [][2]int
	for _, m := range diffBareURLRE.FindAllIndex(masked, -1) {
		if len(out) > 0 && m[0] < out[len(out)-1][1] {
			continue
		}
		end := m[0]
		for end < len(s) {
			r, n := utf8.DecodeRuneInString(s[end:])
			if unicode.IsSpace(r) || r == '<' || r >= utf8.RuneSelf && unicode.IsPunct(r) || masked[end] == ' ' {
				break
			}
			end += n
		}
		for end > m[0] {
			c := s[end-1]
			if strings.IndexByte("?!.,:*_~'\"", c) >= 0 ||
				c == ')' && strings.Count(s[m[0]:end], ")") > strings.Count(s[m[0]:end], "(") {
				end--
				// An escaped mark goes with its backslash: "init\_\_" ends at "init".
				if end > m[0] && diffEscaped(s, end) {
					end--
				}
				continue
			}
			break
		}
		out = append(out, [2]int{m[0], end})
	}
	return out
}

// diffURLStartRE matches what makes text a bare link: "https://", "ftp://", "www.".
var diffURLStartRE = regexp.MustCompile(`(?i)(?:https?|ftp)://|www\.`)

// diffUnlinkURLs keeps a link's text that reads as an address ("[https://x](/docs)")
// from being taken for a bare link, whose markers and entities stay as written: in
// the note it is link text, so "&amp;" shows "&". An escape it shows without
// ("https:\//", "www\.") breaks the match; code spans keep their text.
func diffUnlinkURLs(s string) string {
	spans := CodeSpans(s)
	ms := diffURLStartRE.FindAllStringIndex(s, -1)
	for k := len(ms) - 1; k >= 0; k-- {
		if slices.ContainsFunc(spans, func(sp [2]int) bool { return sp[0] <= ms[k][0] && ms[k][0] < sp[1] }) {
			continue
		}
		at := ms[k][1] - 1
		if s[at] == '/' {
			at--
		}
		s = s[:at] + `\` + s[at:]
	}
	return s
}

// diffEscapeURLs escapes the emphasis markers inside bare links, so
// "https://example.com/_draft_/index" keeps its underscores, and their "&", so
// "?q=go&amp;page=2" shows its entity as written, as the note's link does.
// One escaped already ("<https://x/api_v2>" made text) stays as it is, and so does
// a bracket entity an autolink's text was given ("tags&#91;&#93;").
func diffEscapeURLs(s string) string {
	spans := BareURLs(s)
	for k := len(spans) - 1; k >= 0; k-- {
		for j := spans[k][1] - 1; j >= spans[k][0]; j-- {
			if strings.IndexByte("_*~&", s[j]) >= 0 && !diffEscaped(s, j) &&
				!strings.HasPrefix(s[j:], "&#91;") && !strings.HasPrefix(s[j:], "&#93;") {
				s = s[:j] + `\` + s[j:]
			}
		}
	}
	return s
}

// diffLinkDefRE matches a link reference definition such as "[api]: https://…".
var diffLinkDefRE = regexp.MustCompile(`^\[[^\]]+\]:`)

// diffCellBlockRE matches a leading marker that would make a cell parse as a block
// (heading, quote, bullet, thematic break); a backslash in front keeps it literal.
var diffCellBlockRE = regexp.MustCompile("^(?:#{1,6}(?:\\s|$)|>|[-+*](?:\\s|$)|[-*_](?:\\s*[-*_]){2,}\\s*$)")

// diffCellListRE matches an ordered-list marker; its "." or ")" gets the backslash.
var diffCellListRE = regexp.MustCompile(`^(\d{1,9})([.)])(\s|$)`)

// StarFlanks reports whether a run of "*" between the runes before and after it
// can open or close emphasis, as in the note: CommonMark's flanking rules, which
// mygo loosens next to CJK text ("**结论。**后文" is bold). A line edge is a space.
func StarFlanks(before, after rune) (open, close bool) {
	space := func(r rune) bool { return unicode.IsSpace(r) }
	punct := func(r rune) bool {
		if r < utf8.RuneSelf {
			return r > ' ' && r < 0x7f && !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}
		return unicode.IsPunct(r) || unicode.IsSymbol(r)
	}
	cjk := func(r rune) bool {
		if r < 0x2E80 {
			return r >= 0x2018 && r <= 0x201F
		}
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
			r >= 0x3000 && r <= 0x303F || r >= 0xFF00 && r <= 0xFFEF
	}
	as, bs := space(after), space(before)
	if cjk(before) || cjk(after) {
		return !as, !bs
	}
	ap, bp := punct(after), punct(before)
	return !as && (!ap || bs || bp), !bs && (!bp || as || ap)
}

// InlineStart is diffInlineStart for callers outside the package.
func InlineStart(s string) string { return diffInlineStart(s) }

// diffInlineStart escapes a leading marker that would make inline text parse as a
// block: a heading, quote, list item, thematic break or code fence ("```x```" is
// inline code and stays).
func diffInlineStart(s string) string {
	switch {
	case diffCellListRE.MatchString(s):
		return diffCellListRE.ReplaceAllString(s, "$1\\$2$3")
	case diffCellBlockRE.MatchString(s), diffFenceOpen(s) != "" && !diffContainerRE.MatchString(s):
		return `\` + s
	}
	return s
}

// DiffMarkdownCell renders one table cell's inline Markdown (code spans, emphasis).
func DiffMarkdownCell(c *ui.Context, cell string, st DiffLineStyle, header bool) ui.Element {
	// A cell holds inline content only; links turn into their text first, so their
	// start is guarded too.
	// A cell starting with a closed "\[…\]" is math, as in the note.
	s := diffInlineStart(diffEscapeURLs(diffPlainLinks(cell, st.Refs)))
	if t := strings.TrimSpace(cell); !strings.HasPrefix(t, `\[`) || !strings.Contains(t[2:], `\]`) {
		s = diffLiteralStart(s)
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ui.Box(c)
	}
	// An unclosed "$$" opening a cell ("$$$" for a price) is text in the note's
	// row; alone it would open display math.
	if strings.HasPrefix(s, "$$") && !strings.Contains(s[2:], "$$") {
		s = `\` + s
	}
	// Bare "**" or "__" is text, not an empty emphasis.
	if strings.Trim(s, "*_") == "" {
		s = diffLiteralEscaper.Replace(s)
	}
	if header {
		s = diffUnbold(s)
		// A star run at an edge that can't open or close ("字段 *" for a required
		// field) is text; unescaped it would merge with the bold markers around it.
		if t := strings.TrimRight(s, "*"); t != s && strings.HasSuffix(t, " ") {
			s = t + strings.Repeat(`\*`, len(s)-len(t))
		}
		if t := strings.TrimLeft(s, "*"); t != s && strings.HasPrefix(t, " ") {
			s = strings.Repeat(`\*`, len(s)-len(t)) + t
		}
		// A trailing lone backslash ("C:\") would escape the closing star.
		if n := len(s) - len(strings.TrimRight(s, `\`)); n%2 == 1 {
			s += `\`
		}
		s = "**" + s + "**"
	}
	return markdown.View(c, s, diffMarkdownOptions(st))
}

// diffUnbold drops the "**" pairs outside code spans: a header cell is bold all
// through, and markers nested in it would turn their text back to regular weight.
func diffUnbold(s string) string {
	spans := CodeSpans(s)
	inCode := func(i int) bool {
		for _, sp := range spans {
			if sp[0] <= i && i < sp[1] {
				return true
			}
		}
		return false
	}
	// A pair is an opener with text right after it and a closer with text right
	// before it; "m ** 2" has neither and stays literal.
	space := func(i int) bool { return i < 0 || i >= len(s) || s[i] == ' ' || s[i] == '\t' }
	var at []int
	open := -1
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '*' || s[i+1] != '*' || inCode(i) || diffEscaped(s, i) {
			continue
		}
		switch {
		case open >= 0 && !space(i-1):
			at, open = append(at, open, i), -1
		case open < 0 && !space(i+2):
			open = i
		}
		i++
	}
	// A "**" left over ("2**3") is escaped: inside the bold wrapper it would close it.
	var b strings.Builder
	last := 0
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '*' || s[i+1] != '*' || inCode(i) || diffEscaped(s, i) {
			continue
		}
		b.WriteString(s[last:i])
		if !slices.Contains(at, i) {
			b.WriteString(`\*\*`)
		}
		last = i + 2
		i++
	}
	b.WriteString(s[last:])
	return b.String()
}

// IsDiffTableRow reports whether a trimmed Markdown line is a table row.
func IsDiffTableRow(trimmed string) bool {
	return strings.HasPrefix(trimmed, "|") && strings.Count(trimmed, "|") >= 2
}

// IsDiffTableSep reports whether a trimmed line is a table separator such as "| --- | :-: |".
func IsDiffTableSep(trimmed string) bool {
	if !IsDiffTableRow(trimmed) {
		return false
	}
	// One bar comes off each end: in "| --- ||" the last cell is empty, not a separator.
	inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "|"), "|")
	if strings.TrimSpace(inner) == "" {
		return false
	}
	for _, cell := range strings.Split(inner, "|") {
		t := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(cell), ":"), ":")
		if t == "" || strings.Trim(t, "-") != "" {
			return false
		}
	}
	return true
}

// ParseDiffTableCells splits a trimmed table row into its trimmed cells. A backslash
// escapes the next character, so "\\|" is a literal bar inside its cell while "\\\\|"
// is a backslash followed by a cell boundary.
func ParseDiffTableCells(trimmed string) []string {
	s := strings.TrimSpace(trimmed)
	if !strings.HasPrefix(s, "|") {
		return nil
	}
	s = s[1:]
	var cells []string
	var cur strings.Builder
	endedOnBar := false
	for i := 0; i < len(s); i++ {
		endedOnBar = false
		switch {
		case s[i] == '\\' && i+1 < len(s) && s[i+1] == '|':
			cur.WriteByte('|')
			i++
		case s[i] == '\\' && i+1 < len(s):
			cur.WriteString(s[i : i+2])
			i++
		case s[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			endedOnBar = true
		default:
			cur.WriteByte(s[i])
		}
	}
	if !endedOnBar || strings.TrimSpace(cur.String()) != "" {
		cells = append(cells, strings.TrimSpace(cur.String()))
	}
	return cells
}

// DiffTableCols gives each table row the width of its widest row on the same
// side of the diff, so shorter rows still line up with it.
// Other lines get 0, and so do rows above the header and runs that no separator of
// as many cells makes a table, which are plain text with bars.
func DiffTableCols(lines []string, change []int) []int {
	var side [2][]int
	side[0], side[1] = make([]int, len(lines)), make([]int, len(lines))
	diffTableRuns(lines, change, func(si int, run []int, h int) {
		if h < 0 {
			return
		}
		n := 0
		for _, k := range run[h:] {
			n = max(n, len(ParseDiffTableCells(lines[k])))
		}
		for _, k := range run[h:] {
			side[si][k] = n
		}
	})
	// Deleted rows use the old table width. Other rows use the new width.
	cols := side[1]
	for k := range lines {
		// An unchanged row is read in the new text only: with the separator deleted,
		// "| 名称 |" is a paragraph with bars there.
		if cols[k] == 0 && change[k] < 0 {
			cols[k] = side[0][k]
		}
	}
	return cols
}

// DiffTableAligns gives each table row its columns' alignment, read from its
// table's separator in the row's own text (an unchanged row: the new one), so a
// "---" turned "---:" shows the column right-aligned. Other lines get nil.
func DiffTableAligns(lines []string, change []int) [][]ui.Align {
	var side [2][][]ui.Align
	side[0], side[1] = make([][]ui.Align, len(lines)), make([][]ui.Align, len(lines))
	diffTableRuns(lines, change, func(si int, run []int, h int) {
		if h < 0 {
			return
		}
		var al []ui.Align
		for _, cell := range ParseDiffTableCells(strings.TrimSpace(lines[run[h+1]])) {
			cell = strings.TrimSpace(cell)
			a := ui.Start
			switch l, r := strings.HasPrefix(cell, ":"), strings.HasSuffix(cell, ":"); {
			case l && r:
				a = ui.Center
			case r:
				a = ui.End
			}
			al = append(al, a)
		}
		for _, k := range run[h:] {
			side[si][k] = al
		}
	})
	out := side[1]
	for k := range lines {
		if change[k] < 0 || out[k] == nil {
			out[k] = side[0][k]
		}
	}
	return out
}

// DiffMathMask marks, per line, the lines of a display math block that spans lines
// ("$$" … "$$" or "\[" … "\]") in the line's own text (an unchanged line: the new
// one). Alone each would show as source; DiffMarkdownLine draws them as math.
func DiffMathMask(lines []string, change []int) []bool {
	side := diffMathSides(lines, change)
	out := side[1]
	for k := range lines {
		if change[k] < 0 {
			out[k] = side[0][k]
		}
	}
	return out
}

// diffMathSides marks the display math block lines of the old (0) and new (1) text.
// A block left open runs to the end, as in the note.
func diffMathSides(lines []string, change []int) (side [2][]bool) {
	old, cur := diffFenceSides(lines, change)
	for si, sd := range [2]int{-1, 1} {
		code := [2][]bool{old, cur}[si]
		mask := make([]bool, len(lines))
		closer, open := "", -1
		for i, l := range lines {
			// Inside a block, an indented line is formula text, not code.
			if change[i] == -sd || code[i] && open < 0 {
				continue
			}
			t := strings.TrimSpace(l)
			if open >= 0 {
				mask[i] = true
				if strings.HasSuffix(t, closer) {
					open = -1
				}
				continue
			}
			if c := diffMathOpen(t); c != "" {
				closer, open, mask[i] = c, i, true
			}
		}
		side[si] = mask
	}
	return side
}

// DiffTableRow draws one table row as cells split by hairlines, padded to cols cells.
func DiffTableRow(c *ui.Context, trimmed string, cols int, st DiffLineStyle, header bool, divider ui.Color) ui.Element {
	cells := ParseDiffTableCells(trimmed)
	for len(cells) < cols {
		cells = append(cells, "")
	}
	return ui.Row(c).Grow(1).MinWidth(0).Children(func() {
		for ci, cell := range cells {
			ui.Box(c).Grow(1).Shrink(1).Basis(0).MinWidth(0).Padding(theme.Space4, theme.Space8).
				BorderWidth(0, boolBorder(ci+1 < len(cells)), 0, 0).BorderColor(divider).
				TextAlign(diffCellAlign(st.Aligns, ci)).
				Children(func() {
					DiffMarkdownCell(c, cell, st, header)
				})
		}
	})
}

func diffCellAlign(al []ui.Align, ci int) ui.Align {
	if ci < len(al) {
		return al[ci]
	}
	return ui.Start
}

func boolBorder(b bool) float32 {
	if b {
		return 1
	}
	return 0
}
