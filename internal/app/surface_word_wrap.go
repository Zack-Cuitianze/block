package app

import (
	"cmp"
	"slices"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type wordExclusion struct {
	ui.Rect
	side                     string
	path                     wordContour
	through                  bool
	left, right, top, bottom float32
}

type wordPlacement struct {
	g   wordGraphic
	row int
	col wordColumn
	top float32
}

func (g wordGraphic) at(p *wordPage, col wordColumn, anchorY float32) ui.Rect {
	r := g.box
	fit := min(1, p.width/r.W, p.height/r.H)
	r.W, r.H = r.W*fit, r.H*fit
	x, y := g.frame.Child("positionH"), g.frame.Child("positionV")
	left, right := p.left, p.right
	if x.Attr("relativeFrom") == "column" {
		left, right = col.left, p.width-col.left-col.width
	}
	r.X = wordAnchorPosition(x, col.left, p.left, p.width, left, right, r.W, p.scale)
	r.Y = wordAnchorPosition(y, anchorY, p.top, p.height, p.top, p.bottom, r.H, p.scale)
	if wordOnAttr(g.frame, "simplePos") {
		pos := g.frame.Child("simplePos")
		r.X = float32(wordInt(pos, "x")) * p.scale / 9525
		r.Y = float32(wordInt(pos, "y")) * p.scale / 9525
	}
	r.X = max(0, min(p.width-r.W, r.X))
	r.Y = max(0, min(p.height-r.H, r.Y))
	return r
}

func (f *wordFlow) place(p wordPlacement) {
	g := p.g
	a := g.frame
	if wordOnAttr(a.Child("docPr"), "hidden") {
		return
	}
	f.page.placements = append(f.page.placements, p)
	for _, kind := range []string{"wrapTopAndBottom", "wrapSquare", "wrapTight", "wrapThrough"} {
		n := a.Child(kind)
		if n == nil {
			continue
		}
		r := g.at(f.page, p.col, p.top)
		distance := func(key string) float32 {
			source := a
			if n.Attr(key) != "" {
				source = n
			}
			return float32(max(0, wordInt(source, key))) * f.page.scale / 9525
		}
		left, top := distance("distL"), distance("distT")
		right, bottom := distance("distR"), distance("distB")
		var path wordContour
		if len(g.contour) != 0 && (kind == "wrapTight" || kind == "wrapThrough") {
			path, r = g.contour.project(r)
		}
		r.X -= left
		r.Y -= top
		r.W += left + right
		r.H += top + bottom
		side := n.Attr("wrapText")
		if kind == "wrapTopAndBottom" {
			side = "neither"
		}
		f.floats = append(f.floats, wordExclusion{
			Rect: r, side: side, path: path, through: kind == "wrapThrough",
			left: left, right: right, top: top, bottom: bottom,
		})
		if f.fixed == nil && !f.reflow && (r.Y < f.y || f.col > 0) {
			for _, part := range f.page.pieces {
				if !f.doc.rows[part.row].running() && part.top < r.Y+r.H && r.Y < part.top+part.height && part.area.left < r.X+r.W && r.X < part.area.left+part.area.width {
					f.reflow = true
					break
				}
			}
		}
		break
	}
}

// Keep the ordinary whole-paragraph fast path down to the next picture.
func (f *wordFlow) nextFloat() float32 {
	col := f.columns[f.col]
	stop := f.limit
	for _, a := range f.floats {
		if a.X < col.left+col.width && a.X+a.W > col.left && a.Y+a.H > f.y {
			stop = min(stop, a.Y)
		}
	}
	return stop
}

// Return all usable runs on the same baseline, in reading order. Combining
// exclusions before choosing the gaps also handles two adjacent drawings.
func (f *wordFlow) wrapAreas(height float32, rtl bool) ([]wordColumn, float32) {
	col := f.columns[f.col]
	left, right := col.left, col.left+col.width
	step := f.limit
	var blocked []wordInterval
	for _, a := range f.floats {
		if a.X >= right || a.X+a.W <= left || a.Y+a.H <= f.y || a.Y >= f.y+height {
			continue
		}
		step = min(step, a.Y+a.H)
		if len(a.path) > 0 {
			step = min(step, f.y+height)
		}
		if a.side == "neither" {
			return nil, min(f.limit, a.Y+a.H)
		}
		spans := a.intervals(f.y, f.y+height)
		if len(spans) == 0 {
			continue
		}
		l, r := spans[0].left, spans[len(spans)-1].right
		if l >= right || r <= left {
			continue
		}
		switch a.side {
		case "left":
			blocked = append(blocked, wordInterval{l, right})
		case "right":
			blocked = append(blocked, wordInterval{left, r})
		case "largest":
			if l-left > right-r || l-left == right-r && !rtl {
				blocked = append(blocked, wordInterval{l, right})
			} else {
				blocked = append(blocked, wordInterval{left, r})
			}
		default:
			blocked = append(blocked, spans...)
		}
	}
	slices.SortFunc(blocked, func(a, b wordInterval) int { return cmp.Compare(a.left, b.left) })
	var areas []wordColumn
	gap := func(end float32) {
		if end-left >= min(col.width, theme.Space24*f.page.scale) {
			areas = append(areas, wordColumn{left, end - left})
		}
	}
	for _, span := range blocked {
		gap(min(right, span.left))
		left = max(left, span.right)
		if left >= right {
			break
		}
	}
	gap(right)
	if rtl {
		slices.Reverse(areas)
	}
	return areas, step
}

// Shape one physical line around a floating drawing. Each horizontal run
// keeps its own UTF-16 origin, so find, caret positioning and painting all
// use the same line breaks. A negative result ends the paragraph.
func (f *wordFlow) wrapLine(row, start int, anchors *[]wordGraphic) int {
	col := f.columns[f.col]
	height := theme.LineBody * f.page.scale
	rtl := wordOn(f.section.Child("bidi"))
	if direction := f.doc.rows[row].para.Child("pPr").Child("bidi"); direction != nil {
		rtl = wordOn(direction)
	}
	for {
		areas, step := f.wrapAreas(height, rtl)
		if len(areas) == 0 {
			f.y = step
			f.maxY = max(f.maxY, f.y)
			return start
		}
		next := start
		var pieces []wordPiece
		var before, ascent, descent, advance float32
		var forced, hardPage, retry, clearAll bool
		for slot, area := range areas {
			p := wordPiece{row: row, column: col, area: area, start: next}
			line := f.doc.lineAt(f.s, f.page, p, true)
			t := line.boxes[0].text
			lines := t.layout.Lines()
			if len(lines) == 0 {
				return -1
			}
			first := lines[0]
			// Shaping a too-narrow run can still produce one oversized glyph.
			// Try the next gap without consuming the character. Trailing spaces
			// can also overhang, so test the first grapheme, not the entire line.
			if area.width < col.width && first.Rect.W+t.format.left+t.format.right > area.width+.01 && first.End > first.Start {
				end := t.layout.NextBoundary(first.Start)
				rects := t.layout.SelectionRects(ui.TextInputRange{Start: first.Start, End: end})
				if end >= first.End || len(rects) > 0 && rects[0].W+t.format.left+t.format.right > area.width+.01 {
					continue
				}
			}
			if len(pieces) == 0 {
				before = t.format.before
			}
			// Each run is shaped separately. Align them by a shared baseline
			// and reserve the largest descent, including mixed font sizes.
			ascent = max(ascent, first.Baseline)
			descent = max(descent, first.Rect.Y+first.Rect.H-first.Baseline)
			lineHeight := before + ascent + descent
			if f.y+lineHeight > f.limit+.01 && f.y > f.top {
				f.advance(false)
				return start
			}
			if len(*anchors) > 0 && (*anchors)[0].index <= next+first.End {
				f.place(wordPlacement{g: (*anchors)[0], row: row, col: col, top: f.y})
				*anchors = (*anchors)[1:]
				retry = true
				break
			}
			if lineHeight > height+.01 {
				// A larger font or an inline image may reach further into
				// the contour. Grow the band monotonically until it fits.
				height, retry = lineHeight, true
				break
			}
			p.height = line.height
			if len(lines) > 1 {
				p.height = lines[1].Rect.Y + t.format.before
			}
			p.top = -(first.Baseline + t.format.before)
			pieces = append(pieces, p)
			advance = max(advance, p.top+p.height)
			if len(lines) == 1 {
				next = -1
				break
			}
			next += lines[1].Start
			if len(t.breaks) > 0 && lines[1].Start >= t.breaks[0].at {
				forced, hardPage = true, t.breaks[0].page
				break
			}
			if lines[1].Start > first.End { // explicit line break
				switch t.clear[lines[1].Start] {
				case "all":
					clearAll = true
				case "left":
					// Slots are already in reading order for RTL paragraphs.
					if len(areas) > 1 && slot == 0 {
						continue
					}
					clearAll = len(areas) > 1
				case "right":
					clearAll = slot != len(areas)-1
				}
				break
			}
		}
		if retry {
			continue
		}
		if len(pieces) == 0 {
			// No interval fits even the first glyph. Reconsider the same
			// source offset when the contour changes or the drawing ends.
			f.y = step
			f.maxY = max(f.maxY, f.y)
			return start
		}
		baseline := f.y + before + ascent
		for _, p := range pieces {
			p.top += baseline
			f.add(p)
		}
		f.y = baseline + max(advance, descent)
		if clearAll {
			// Advance until a full line is available. Adjoining drawings may
			// start before the current one's exclusion and spacing expire.
			for f.y < f.limit && f.nextFloat() <= f.y {
				remaining, stop := f.wrapAreas(theme.LineBody*f.page.scale, rtl)
				if len(remaining) == 1 && remaining[0].width >= col.width-.01 {
					break
				}
				f.y = stop
			}
		}
		f.maxY = max(f.maxY, f.y)
		if forced {
			f.advance(hardPage)
		}
		return next
	}
}
