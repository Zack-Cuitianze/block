package app

import (
	"slices"
	"strconv"
	"strings"

	"block/internal/office"
	"github.com/egoist/mygo/ui"
)

type wordColumn struct{ left, width float32 }

func (a wordColumn) paper(p wordPaper) wordPaper {
	p.left = a.left
	p.right = p.width - a.left - a.width
	return p
}

func wordColumns(section *office.Node, p wordPaper) []wordColumn {
	spec := section.Child("cols")
	cells := spec.All("col")
	custom := len(cells) > 0 && spec.Attr("equalWidth") != "" && !wordOnAttr(spec, "equalWidth")
	n := wordInt(spec, "num")
	if custom {
		n = len(cells)
	}
	n = min(45, max(1, n))
	width := p.bodyWidth()
	if n == 1 {
		return []wordColumn{{p.left, width}}
	}
	cols := make([]wordColumn, n)
	space := float32(wordInt(spec, "space")) * p.scale / 15
	if spec.Attr("space") == "" {
		space = 48 * p.scale
	}
	space = max(0, min(space, width*.65/float32(n-1)))
	unit := (width - space*float32(n-1)) / float32(n)
	var x float32
	for i := range cols {
		cw, gap := unit, space
		if custom {
			if n := wordInt(cells[i], "w"); n > 0 {
				cw = float32(n) * p.scale / 15
			}
			if cells[i].Attr("space") != "" {
				gap = max(0, float32(wordInt(cells[i], "space"))*p.scale/15)
			}
		}
		cols[i] = wordColumn{x, cw}
		x += cw
		if i+1 < n {
			x += gap
		}
	}
	for i := range cols {
		cols[i].left = p.left + cols[i].left*width/x
		cols[i].width *= width / x
	}
	if wordOn(section.Child("bidi")) {
		slices.Reverse(cols)
	}
	return cols
}

func wordOnAttr(n *office.Node, name string) bool {
	switch n.Attr(name) {
	case "true", "1", "on":
		return true
	}
	return false
}

// A section inherits header and footer relationships independently. A first
// or even page with no corresponding reference is intentionally blank.
type wordRunning struct{ header, footer [3][]int }

func (w *wordDocument) inheritPages(section *office.Node, r *wordRunning) {
	for _, name := range []string{"headerReference", "footerReference"} {
		targets := &r.header
		if name == "footerReference" {
			targets = &r.footer
		}
		for _, n := range section.All(name) {
			kind := 0
			switch n.Attr("type") {
			case "first":
				kind = 1
			case "even":
				kind = 2
			}
			targets[kind] = w.running[n.RelID()]
		}
	}
}

type wordFolio struct{ number, total, section, sectionPages int }

// Compute page fields for display only. Never write cached field text to
// the shared XML, as one header part can serve several different pages.
func (w *wordDocument) fields(f wordFolio, p *office.Node) map[*office.Node]string {
	if p.Find("fldChar") == nil && p.Find("fldSimple") == nil {
		return nil
	}
	var result map[*office.Node]string
	value := func(instr string) int {
		a := strings.Fields(instr)
		if len(a) == 0 {
			return 0
		}
		switch strings.ToUpper(a[0]) {
		case "PAGE":
			return f.number
		case "NUMPAGES":
			w.hasPageTotals = true
			return f.total
		case "SECTION":
			return f.section
		case "SECTIONPAGES":
			w.hasPageTotals = true
			return f.sectionPages
		}
		return 0
	}
	write := func(n *office.Node, num int) {
		if result == nil {
			result = make(map[*office.Node]string)
		}
		if num > 0 {
			result[n] = strconv.Itoa(num)
		} else {
			result[n] = ""
		}
	}
	var instr strings.Builder
	var num, depth int
	wordWalk(p, func(n *office.Node) bool {
		switch n.Local {
		case "fldSimple":
			if v := value(n.Attr("instr")); v > 0 && !wordOnAttr(n, "fldLock") {
				cache := n.Descendants("t")
				if len(cache) == 0 {
					write(n, v)
				}
				for _, t := range cache {
					write(t, v)
					v = 0
				}
			}
			return true
		case "fldChar":
			switch n.Attr("fldCharType") {
			case "begin":
				depth++
				instr.Reset()
				num = 0
				if wordOnAttr(n, "fldLock") {
					instr.WriteString("locked ")
				}
			case "separate":
				if depth == 1 {
					num = value(instr.String())
				}
			case "end":
				// Newly generated fields often omit the result run, and
				// sometimes even the separator. Render at the end marker.
				if depth == 1 && num >= 0 {
					if v := value(instr.String()); v > 0 {
						write(n, v)
					}
				}
				num = 0
				depth = max(0, depth-1)
			}
		case "instrText":
			if depth == 1 {
				instr.WriteString(n.Text)
			}
		case "t":
			if num != 0 {
				write(n, num)
				num = -1
			}
		}
		return n.Local == "p"
	})
	return result
}

func (f *wordFlow) startPage(first, blank bool) {
	if first && f.section.Child("pgNumType").Attr("start") != "" {
		f.number = max(1, wordInt(f.section.Child("pgNumType"), "start"))
	}
	w := f.doc
	paper := f.paper
	if w.mirror && f.number%2 == 0 {
		paper.left, paper.right = paper.right, paper.left
	}
	folio := wordFolio{
		number: f.number, section: f.sectionNumber,
		total: max(1, f.total), sectionPages: max(1, f.sectionPages[f.sectionNumber]),
	}
	w.pages = append(w.pages, wordPage{wordPaper: paper, section: f.section, folio: folio})
	f.page = &w.pages[len(w.pages)-1]
	f.number++
	f.floats = nil
	f.top, f.limit = paper.top, paper.height-paper.bottom
	if blank {
		return
	}
	kind := 0
	if first && wordOn(f.section.Child("titlePg")) {
		kind = 1
	} else if w.even && f.page.folio.number%2 == 0 {
		kind = 2
	}
	margin := f.section.Child("pgMar")
	full := wordColumn{paper.left, paper.bodyWidth()}
	band := func(rows []int, side string) float32 {
		if len(rows) == 0 {
			return 0
		}
		gap := float32(48) * paper.scale
		if margin.Attr(side) != "" {
			gap = max(0, float32(wordInt(margin, side))*paper.scale/15)
		}
		gap = min(paper.height*.3, gap)
		var h float32
		start := len(f.page.pieces)
		for _, r := range rows {
			part := wordPiece{row: r, column: full, area: full, top: h}
			part.height = w.lineAt(f.s, f.page, part, true).height
			h += part.height
			f.add(part)
		}
		y := gap
		if side == "footer" {
			y = max(0, paper.height-gap-h)
		}
		for i := start; i < len(f.page.pieces); i++ {
			p := &f.page.pieces[i]
			p.top += y
			p.anchorY = p.top
		}
		return min(paper.height*.4, h+gap)
	}
	f.top = max(f.top, band(f.running.header[kind], "header"))
	f.limit = min(f.limit, paper.height-band(f.running.footer[kind], "footer"))
	f.beginColumns(f.top)
	for _, placement := range f.fixed[len(w.pages)-1] {
		f.place(placement)
	}
}

func (f *wordFlow) beginColumns(top float32) {
	f.columnStart = len(f.page.pieces)
	f.columns = wordColumns(f.section, f.page.wordPaper)
	f.col = 0
	f.y, f.top, f.maxY = top, top, top
	if wordOnAttr(f.section.Child("cols"), "sep") {
		f.columnRules(1)
	}
}

func (f *wordFlow) columnRules(from int) {
	for i := from; i < len(f.columns); i++ {
		a, b := f.columns[i-1], f.columns[i]
		if a.left > b.left {
			a, b = b, a
		}
		f.page.rules = append(f.page.rules, ui.Rect{X: (a.left + a.width + b.left) / 2, Y: f.top, W: 1, H: f.limit - f.top})
	}
}

func (f *wordFlow) beginSection(section *office.Node, width, z float32) {
	f.section = section
	f.sectionNumber++
	f.doc.inheritPages(section, &f.running)
	paper := wordPaperFor(section, width, z)
	kind := wordVal(section, "type")
	if f.page != nil && paper == f.paper {
		if kind == "continuous" && f.maxY < f.limit-1 {
			for i := range f.page.rules {
				r := &f.page.rules[i]
				r.H = min(r.H, f.maxY-r.Y)
			}
			f.beginColumns(f.maxY)
			return
		}
		if kind == "nextColumn" {
			cols := wordColumns(section, f.page.wordPaper)
			next := f.col + 1
			if next < len(cols) {
				// A change of column count also changes the horizontal
				// intervals. Leave occupied space clear where grids cross.
				col := cols[next]
				start := f.top
				for _, p := range f.page.pieces[f.columnStart:] {
					if col.left < p.column.left+p.column.width && p.column.left < col.left+col.width {
						start = max(start, p.top+p.height)
					}
				}
				for i := range f.page.rules {
					r := &f.page.rules[i]
					if r.X > col.left {
						r.H = min(r.H, start-r.Y)
					}
				}
				f.columns, f.col, f.y = cols, next, start
				f.columnStart = len(f.page.pieces)
				if wordOnAttr(section.Child("cols"), "sep") {
					f.columnRules(next + 1)
				}
				return
			}
		}
	}
	f.paper = paper
	if f.page != nil && (kind == "oddPage" && (len(f.doc.pages)+1)%2 == 0 || kind == "evenPage" && (len(f.doc.pages)+1)%2 == 1) {
		f.startPage(false, true)
	}
	f.startPage(true, false)
}

// Word balances the last set of equal columns. Use a line-height budget
// rather than an equal character count so headings, CJK and inline styles
// keep their original wrapping. Explicit breaks and positioned content win.
func (f *wordFlow) balance() {
	if len(f.columns) < 2 || len(f.floats) > 0 || wordVal(f.section, "type") == "nextColumn" {
		return
	}
	dst := f.page.pieces[f.columnStart:]
	if len(dst) == 0 {
		return
	}
	width := f.columns[0].width
	for _, c := range f.columns[1:] {
		if c.width != width {
			return
		}
	}
	type band struct {
		row            int
		offset, height float32
	}
	var lines []band
	var sum float32
	for _, part := range dst {
		row := &f.doc.rows[part.row]
		if row.column || row.para == nil || row.aside != "" || part.start != 0 || part.area != part.column {
			return
		}
		line := f.doc.lineAt(f.s, f.page, part, true)
		t := line.boxes[0].text
		if len(t.breaks) > 0 || len(t.graphics) > 0 {
			return
		}
		start, end := part.offset, part.offset+part.height
		if !row.keepLines {
			for _, l := range t.layout.Lines() {
				y := l.Rect.Y + t.format.before
				if y >= end-.01 {
					break
				}
				if y > start+.01 && l.Start > 0 {
					lines = append(lines, band{part.row, start, y - start})
					start = y
				}
			}
		}
		lines = append(lines, band{part.row, start, end - start})
		sum += part.height
	}
	if len(lines) < 2 {
		return
	}
	// Search the shortest fill that fits; keep a heading with its next line.
	place := func(h float32, write bool) bool {
		col := 0
		var y float32
		for i, b := range lines {
			need := b.height
			if i+1 < len(lines) && lines[i+1].row != b.row && f.doc.rows[b.row].keepNext {
				need += lines[i+1].height
			}
			if need > h+.01 {
				return false
			}
			if y+need > h+.01 {
				col++
				y = 0
			}
			if col >= len(f.columns) {
				return false
			}
			if write {
				last := len(f.page.pieces) - 1
				if y > 0 && last >= f.columnStart && f.page.pieces[last].row == b.row {
					f.page.pieces[last].height += b.height
				} else {
					c := f.columns[col]
					f.add(wordPiece{row: b.row, column: c, area: c, top: f.top + y, offset: b.offset, height: b.height})
				}
				f.maxY = max(f.maxY, f.top+y+b.height)
			}
			y += b.height
		}
		return true
	}
	lo, hi := sum/float32(len(f.columns)), f.maxY-f.top
	if !place(hi, false) {
		return
	}
	for range 16 {
		mid := (lo + hi) / 2
		if place(mid, false) {
			hi = mid
		} else {
			lo = mid
		}
	}
	f.page.pieces = f.page.pieces[:f.columnStart]
	f.maxY = f.top
	place(hi, true)
}
