package app

import (
	"regexp"
	"strconv"
	"strings"

	"block/internal/files"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

type patchView struct {
	buffer   *codeed.Buffer
	version  uint64
	rows     []patchRow
	list     ui.ListState
	selected int
	tooLarge bool
}

type patchRow struct {
	text     string
	old, new int // zero means this side has no corresponding line
}

var unifiedHeader = regexp.MustCompile("^@@ -([0-9]{1,9})(?:,([0-9]{1,9}))? [+]([0-9]{1,9})(?:,([0-9]{1,9}))? @@")

func patchRange(start, count string) (int, int) {
	first, _ := strconv.Atoi(start)
	if count == "" {
		return first, 1
	}
	n, _ := strconv.Atoi(count)
	return first, n
}

// Count both sides of each hunk. This keeps file headers, commit messages
// and trailing signatures distinct from lines of code starting with + or -.
func parsePatch(text string, lines int) []patchRow {
	rows := make([]patchRow, 0, lines)
	var old, left, next, right int
	// In format-patch mail, lines beginning with @@ can occur in
	// the commit message. Keep the preamble in the list for source mapping.
	mail := strings.HasPrefix(text, "From ") && strings.Contains(text, "\ndiff --git ")
	found := false
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		r := patchRow{text: line}
		switch {
		case mail:
			mail = !strings.HasPrefix(line, "diff --git ")
		case strings.HasPrefix(line, "@@"):
			m := unifiedHeader.FindStringSubmatch(line)
			if m == nil || left != 0 || right != 0 {
				return nil
			}
			old, left = patchRange(m[1], m[2])
			next, right = patchRange(m[3], m[4])
			if old == 0 && left != 0 || next == 0 && right != 0 {
				return nil
			}
			found = true
		case left > 0 || right > 0:
			switch {
			case strings.HasPrefix(line, "\\ "): // No newline at end of file.
			case strings.HasPrefix(line, "-"):
				r.old, old, left = old, old+1, left-1
			case strings.HasPrefix(line, "+"):
				r.new, next, right = next, next+1, right-1
			case line == "" || line[0] == ' ':
				r.old, old, left = old, old+1, left-1
				r.new, next, right = next, next+1, right-1
			default:
				return nil
			}
			if left < 0 || right < 0 {
				return nil
			}
		}
		rows = append(rows, r)
	}
	if !found || left != 0 || right != 0 {
		return nil
	}
	return rows
}

func (s *TabSurface) renderChanges(c *ui.Context) {
	s.applyPendingSaveResult()
	v := s.changes
	buf := s.ensureCodeState().Buffer
	snap := buf.Snapshot()
	if v.buffer != buf || v.version != snap.Version() {
		if v.buffer != buf {
			*v = patchView{buffer: buf, selected: -1}
			v.list.Selected = &v.selected
		}
		v.version, v.rows = snap.Version(), nil
		v.tooLarge = snap.Len() > files.RichTextBytes || snap.LineCount() > 200_000 || sourceHasLongLine(snap)
		if !v.tooLarge {
			v.rows = parsePatch(snap.Slice(0, snap.Len()), snap.LineCount())
			if len(v.rows) > 0 && v.selected >= len(v.rows) {
				v.selected = len(v.rows) - 1
			}
		}
	}
	if len(v.rows) == 0 {
		msg := theme.Tr("未找到完整的统一差异片段。", "No complete unified diff hunks found.")
		if v.tooLarge {
			msg = theme.Tr("文件超出差异预览范围。", "This file exceeds the diff preview limits.")
		}
		s.renderFilePreviewError(c, msg)
		return
	}
	pal, font, z := theme.Ocean(), sourceCodeFont(), theme.Zoom()
	list := ui.List(c.Key("patch:"+s.Path), &v.list, len(v.rows), func(i int) {
		r := v.rows[i]
		fg, bg := pal.Text, ui.Transparent
		switch {
		case r.old == 0 && r.new == 0:
			fg, bg = pal.TextSecondary, pal.Shell
			if unifiedHeader.MatchString(r.text) {
				fg = pal.Accent
			}
		case r.old == 0:
			fg, bg = pal.DiffAddFG, pal.DiffAddBG
		case r.new == 0:
			fg, bg = pal.DiffDelFG, pal.DiffDelBG
		}
		if i == v.selected {
			fg, bg = pal.SelectionFG, pal.SelectionBG
		}
		ui.Row(c).FillWidth().MinWidth(0).Background(bg).PaddingX(theme.Space8).Gap(theme.Space8).Children(func() {
			if r.old != 0 || r.new != 0 {
				for _, n := range []int{r.old, r.new} {
					num := ""
					if n != 0 {
						num = strconv.Itoa(n)
					}
					ui.Text(c, num).Width(64 * z).Shrink(0).Font(font).FontSize(theme.FontSmall * z).FixedLineHeight(theme.LineBody * z).TextAlign(ui.End).TextColor(pal.TextSecondary)
				}
			}
			ui.Text(c, r.text).Grow(1).MinWidth(0).Font(font).FontSize(theme.FontBody * z).FixedLineHeight(theme.LineBody * z).TextColor(fg)
		})
	}).Fill().Background(pal.Paper).Label(theme.Tr("文件差异", "File changes"))
	bui.AutoHideScrollbars(c, list)
	if s.focusPending && s.shortcutsAllowed {
		s.focusPending = false
		list.Focus()
	}
	svc := c.Services()
	list.HandleInput(func(ev ui.InputEvent) bool {
		if filePreviewCopy(ev) && v.selected >= 0 && v.selected < len(v.rows) {
			svc.WriteClipboard(v.rows[v.selected].text)
			return true
		}
		return false
	})
	if list.Submitted() && v.selected >= 0 {
		s.JumpToLine(v.selected+1, 1)
		c.Invalidate()
	}
}
