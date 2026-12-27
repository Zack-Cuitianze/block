package app

import (
	"slices"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// One cursor drives paragraphs and tables. Columns are consumed in reading
// order. Page breaks skip remaining columns, column breaks use the next one.
type wordFlow struct {
	doc                   *wordDocument
	s                     *TabSurface
	page                  *wordPage
	section               *office.Node
	sectionNumber, number int
	total                 int
	sectionPages          map[int]int
	running               wordRunning
	paper                 wordPaper
	columns               []wordColumn
	col                   int
	top, y, maxY, limit   float32
	floats                []wordExclusion
	headers               []int
	columnStart           int
	reflow                bool
	fixed                 map[int][]wordPlacement
}

func (w *wordDocument) paginate(s *TabSurface, width, z float32) {
	w.hasPageTotals = false
	w.cache = make(map[wordLineKey]wordLine)
	w.width = width
	w.ink, w.zoom, w.epoch = theme.Ocean().Text, z, theme.FontEpoch()
	var running []int
	if s.office.find.query != "" {
		running = w.visibleRunning()
	}
	var total int
	var counts map[int]int
	var plans map[int][]wordPlacement
	for pass := 0; ; pass++ {
		w.pages = nil
		f := wordFlow{doc: w, s: s, number: 1, total: total, sectionPages: counts, fixed: plans}
		f.layout(width, z)
		if f.reflow {
			// A page-relative picture can be dragged above its source run.
			// Freeze the anchors so they cannot chase their own text.
			plans = make(map[int][]wordPlacement)
			for i := range w.pages {
				if len(w.pages[i].placements) > 0 {
					plans[i] = w.pages[i].placements
				}
			}
		}
		total = len(w.pages)
		counts = make(map[int]int)
		for i := range w.pages {
			counts[w.pages[i].folio.section]++
		}
		changed := false
		for i := range w.pages {
			folio := &w.pages[i].folio
			changed = changed || folio.total != total || folio.sectionPages != counts[folio.section]
			folio.total, folio.sectionPages = total, counts[folio.section]
		}
		// An uncached NUMPAGES can turn a narrow cell into a two-line
		// cell. Measure it with the resolved total, allowing a further
		// pass if that reflow changes pagination. Bound cyclic layouts.
		if !f.reflow && (!w.hasPageTotals || !changed || pass >= 2) {
			break
		}
	}
	if s.office.find.query != "" && !slices.Equal(running, w.visibleRunning()) {
		s.office.find.scanned = ""
	}
	if s.office.find.open && w.pending == nil {
		w.pending = s.office.find.match()
	}
	w.relocateEditor(s)
}

func (w *wordDocument) visibleRunning() []int {
	var rows []int
	for i := range w.rows {
		if w.rows[i].running() && w.rows[i].pageIndex >= 0 {
			rows = append(rows, i)
		}
	}
	return rows
}

func (f *wordFlow) layout(width, z float32) {
	w := f.doc
	for i := range w.rows {
		w.rows[i].pageIndex = -1
	}
	for i := range w.rows {
		row := &w.rows[i]
		if row.running() {
			continue
		}
		if f.page == nil || row.section != f.section {
			if wordVal(row.section, "type") != "nextColumn" {
				f.balance()
			}
			f.beginSection(row.section, width, z)
		} else if row.page || row.column {
			f.advance(row.page)
		}
		if row.para != nil {
			f.paragraph(i)
		} else {
			if row.first {
				f.headers = nil
			}
			f.table(i)
			if row.header {
				f.headers = append(f.headers, i)
			}
		}
	}
	if f.page == nil && len(w.rows) > 0 {
		f.beginSection(w.body.Child("sectPr"), width, z)
	}
	f.balance()
}

func (f *wordFlow) advance(page bool) {
	if page || f.col+1 >= len(f.columns) {
		f.startPage(false, false)
		return
	}
	f.col++
	f.y = f.top
}

func (f *wordFlow) add(p wordPiece) {
	row := &f.doc.rows[p.row]
	if row.pageIndex < 0 {
		row.pageIndex = len(f.doc.pages) - 1
	}
	f.page.pieces = append(f.page.pieces, p)
}

func (f *wordFlow) emit(p wordPiece) {
	p.top = f.y
	f.add(p)
	f.y += p.height
	f.maxY = max(f.maxY, f.y)
}

func (f *wordFlow) measure(row int) wordLine {
	area := f.columns[f.col]
	if f.doc.rows[row].para == nil {
		area = f.tableArea()
	}
	return f.doc.lineAt(f.s, f.page, wordPiece{row: row, area: area}, true)
}

// A split table must keep its grid and line breaks in every fragment,
// including a continuation in a narrower custom column.
func (f *wordFlow) tableArea() wordColumn {
	area := f.columns[f.col]
	for _, c := range f.columns {
		area.width = min(area.width, c.width)
	}
	return area
}

// Keep one shaped paragraph across equal-width columns. At an exclusion
// or a change of column width, shape just the remaining UTF-16 suffix.
func (f *wordFlow) paragraph(i int) {
	row := &f.doc.rows[i]
	if f.limit-f.y < theme.LineBody*f.page.scale && f.y > f.top {
		f.advance(false)
	}
	line := f.measure(i)
	t := line.boxes[0].text
	needed := t.format.before + theme.LineBody*f.page.scale
	if row.keepLines || row.keepNext {
		needed = line.height
	}
	if row.keepNext && i+1 < len(f.doc.rows) && f.doc.rows[i+1].section == row.section && !f.doc.rows[i+1].running() {
		needed += min(f.measure(i+1).height, theme.LineBody*f.page.scale)
	}
	if f.y > f.top && f.y+needed > f.limit && needed <= f.limit-f.top {
		f.advance(false)
		line = f.measure(i)
		t = line.boxes[0].text
	}
	width := f.columns[f.col].width
	var anchors []wordGraphic
	for _, g := range t.graphics {
		if !g.inline && f.fixed == nil {
			anchors = append(anchors, g)
		}
	}
	var lines []ui.TextLine
	k, br := 0, 0
	var from float32
	for {
		col := f.columns[f.col]
		if f.y >= f.limit {
			f.advance(false)
			continue
		}
		limit := f.nextFloat()
		if limit <= f.y {
			start := t.start
			if k > 0 {
				start += lines[k].Start
			}
			if br < len(t.breaks) && start-t.start >= t.breaks[br].at {
				f.advance(t.breaks[br].page)
				br++
				continue
			}
			next := f.wrapLine(i, start, &anchors)
			if next < 0 {
				return
			}
			// The final gap may have a different width than the column.
			// Resume from a source offset, never from an old visual line.
			t = wordParagraph{start: next}
			k, br, from, lines, width = 0, 0, 0, nil, -1
			continue
		}
		part := wordPiece{row: i, column: col, area: col, start: t.start, offset: from}
		if width != col.width || t.windowEnd > 0 && k > 0 {
			if k > 0 {
				part.start = t.start + lines[k].Start
			}
			part.offset = 0
			line = f.doc.lineAt(f.s, f.page, part, true)
			t = line.boxes[0].text
			k, br, from, lines, width = 0, 0, 0, nil, col.width
		}
		if len(anchors) == 0 && f.y+line.height-from <= limit+.01 && br == len(t.breaks) {
			part.height = line.height - from
			f.emit(part)
			return
		}
		if lines == nil {
			lines = t.layout.Lines()
		}
		first := k
		hardPage, forced := false, false
		place := false
		for k < len(lines) {
			l := lines[k]
			if br < len(t.breaks) && l.Start >= t.breaks[br].at {
				hardPage, forced = t.breaks[br].page, true
				br++
				break
			}
			bottom := l.Rect.Y + l.Rect.H + t.format.before
			if f.y+bottom-from > limit+.01 {
				if first != k || f.y > f.top || limit < f.limit {
					break
				}
				// An unbreakable inline object must still make progress.
			}
			if len(anchors) > 0 && anchors[0].index <= t.start+l.End {
				place = true
				break
			}
			k++
		}
		if k == len(lines) {
			part.height = line.height - from
			if k > 0 {
				part.height = min(part.height, max(limit-f.y, lines[k-1].Rect.Y+lines[k-1].Rect.H+t.format.before-from))
			}
			f.emit(part)
			return
		}
		if k > first {
			cut := lines[k].Rect.Y + t.format.before
			part.height = cut - from
			from = cut
			f.emit(part)
		}
		if place {
			f.place(wordPlacement{g: anchors[0], row: i, col: col, top: f.y})
			anchors = anchors[1:]
		} else if forced || limit >= f.limit {
			f.advance(hardPage)
		} else {
			f.y = limit
		}
	}
}

// Split a row at a full line in each cell. Different font sizes need
// different cut positions. A single horizontal clip would bisect glyphs.
func wordCellEnds(line wordLine, cells int) [][]float32 {
	if len(line.inner) != 0 {
		return line.nestedCellEnds(cells)
	}
	ends := make([][]float32, cells)
	for _, b := range line.boxes {
		t := b.text
		for _, l := range t.layout.Lines() {
			ends[b.cell] = append(ends[b.cell], b.Y+t.format.before+l.Rect.Y+l.Rect.H)
		}
	}
	return ends
}

// A fixed grid cannot rewrap alongside a picture. Check every destination,
// including a continuation in a second column covered by the same object.
func (f *wordFlow) clearTable(i int, height float32) {
	if len(f.floats) == 0 {
		return
	}
	x, width := f.doc.rows[i].tableBounds(f.tableArea().paper(f.page.wordPaper))
	x += f.columns[f.col].left
	for {
		top := f.y
		for _, obj := range f.floats {
			if obj.X < x+width && obj.X+obj.W > x && obj.Y < f.y+height {
				f.y = max(f.y, min(f.limit, obj.Y+obj.H))
			}
		}
		if f.y == top {
			break
		}
	}
	f.maxY = max(f.y, f.maxY)
}

func (f *wordFlow) nextTable(i int, height float32) {
	for {
		f.advance(false)
		var h float32
		var parts []wordPiece
		one := theme.LineBody * f.page.scale
		row := &f.doc.rows[i]
		if !row.header {
			for _, j := range f.headers {
				line := f.measure(j)
				h += line.height
				if h+one > f.limit-f.top {
					h, parts = 0, nil
					break
				}
				parts = append(parts, wordPiece{row: j, column: f.columns[f.col], area: f.tableArea(), height: line.height, repeated: true})
			}
		}
		f.clearTable(i, h+height)
		need := min(height, one)
		if row.header || row.cantSplit {
			need = height
		}
		if f.y > f.top && f.y+h+need > f.limit {
			continue
		}
		for _, p := range parts {
			f.emit(p)
		}
		return
	}
}

func (f *wordFlow) table(i int) {
	row := &f.doc.rows[i]
	line := f.measure(i)
	f.clearTable(i, line.height)
	usable := f.limit - f.top
	remain := f.limit - f.y
	if f.y > f.top && line.height > remain && (row.cantSplit || row.header || remain < theme.LineBody*f.page.scale*1.5) {
		f.nextTable(i, line.height)
		line = f.measure(i)
	}
	col := f.columns[f.col]
	part := wordPiece{row: i, column: col, area: f.tableArea(), height: line.height}
	if line.height <= f.limit-f.y+.01 {
		f.emit(part)
		return
	}
	ends := wordCellEnds(line, len(row.cells))
	offsets := make([]float32, len(ends))
	for {
		remain = f.limit - f.y
		part.cells = make([]wordSlice, len(ends))
		height := float32(0)
		more := false
		for j, cell := range ends {
			from := offsets[j]
			pos, _ := slices.BinarySearch(cell, from+remain+.01)
			to := from
			if pos > 0 {
				to = max(from, cell[pos-1])
			}
			if pos < len(cell) {
				more = true
			}
			part.cells[j] = wordSlice{from, to}
			height = max(height, to-from)
		}
		if height == 0 && more {
			if remain+1 < usable && part.offset == 0 && f.y > f.top && len(f.headers) == 0 {
				f.nextTable(i, line.height)
				part.column, part.area = f.columns[f.col], f.tableArea()
				continue
			}
			// A single graphic taller than the body is sliced across sheets.
			for j, cell := range ends {
				if len(cell) > 0 {
					to := min(cell[len(cell)-1], offsets[j]+max(1, remain))
					part.cells[j].to = to
					height = max(height, to-offsets[j])
				}
			}
		}
		if !more {
			height = min(remain, max(height+theme.Space4*f.page.scale, line.height-part.offset))
		}
		part.height = height
		if height > 0 {
			f.emit(part)
		}
		if !more {
			return
		}
		for j, c := range part.cells {
			offsets[j] = c.to
		}
		part.offset += height
		f.nextTable(i, line.height)
		part.column = f.columns[f.col]
		part.area.left = part.column.left
	}
}
