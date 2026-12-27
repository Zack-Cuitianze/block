package editor

import (
	"hash/maphash"
	"math"
	"runtime"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

type cachedTableCols struct {
	docRev   uint64
	tblPtr   *model.TableData
	measured []tableCellWidth
	edited   tableCellKey
	codeFont string
	rows     int
	font     string
	fontSz   float32
	padX     float32
	wantW    []float32
	// Last fitted (non-scrolling) layout; reused while every column's content still fits so
	// inline style or text edits in one cell don't redistribute every column (width jitter).
	fitAvail  float32
	fitPinned []float32
	fitWidths []float32
}

// Keep only a fingerprint and the measured width, never old cell strings
// or native layouts. A new document revision (including undo or a paste)
// can then reuse every unchanged cell, even inside a changed row.
type tableCellWidth struct {
	key        uint64
	width      float32
	singleLine bool
}

var tableWidthSeed = maphash.MakeSeed()

func tableWidthKey(spans []model.Span, weight int) uint64 {
	key := uint64(weight)
	for _, span := range spans {
		key = (key ^ maphash.Comparable(tableWidthSeed, span)) * 1099511628211
	}
	return key
}

type tableGridGeom struct {
	scrollClip     ui.Rect // horizontal viewport of a wide table, in window coordinates
	docY           float32
	screenY        float32
	hasScreenY     bool
	h              float32
	rowH           []float32
	colX           []float32 // fixed-width column starts, including a final end position
	cellOffsetsRev uint64
	cellOffsets    [][]int
	textRunes      int
}

func tableCellTextWeight(tbl *model.TableData, row, col int) int {
	if tbl.IsHeaderCell(row, col) {
		return theme.WeightControl
	}
	return theme.WeightRegular
}

func tableCellTextAlign(tbl *model.TableData, row, col int) ui.Align {
	switch tbl.CellAlign(row, col) {
	case model.ColAlignCenter:
		return ui.Center
	case model.ColAlignRight:
		return ui.End
	}
	return ui.Start
}

// updateEditedWidth runs only on a rectangular table. If the widest
// cell shrinks, measure any previously skipped cells in this column
// until another one reaches the limit.
func (t *cachedTableCols) updateEditedWidth(edit tableCellKey, limit float32, measure func(int, int, tableCellWidth) tableCellWidth) {
	cols := len(t.wantW)
	slot := edit.Row*cols + edit.Col
	prev := t.measured[slot]
	if prev.width == 0 {
		// A fixed width or an earlier cell already determines this column.
		return
	}
	next := measure(edit.Row, edit.Col, prev)
	t.measured[slot] = next
	best := t.wantW[edit.Col]
	if prev.width == best && next.width < best {
		best = next.width
		for i := edit.Col; i < len(t.measured); i += cols {
			if t.measured[i].width == 0 {
				t.measured[i] = measure(i/cols, edit.Col, tableCellWidth{})
			}
			best = max(best, t.measured[i].width)
			if best >= limit {
				break
			}
		}
	}
	t.wantW[edit.Col] = max(best, next.width)
}

// resolveTableColWidths computes shared column widths across all rows of tbl so every row
// aligns to identical column boundaries, returning per-column interior widths and whether
// horizontal scrolling is required.
func (s *Session) resolveTableColWidths(id model.BlockID, tbl *model.TableData, availGrid float32) (colWidths []float32, needHScroll bool) {
	if tbl == nil || len(tbl.Rows) == 0 || len(tbl.Rows[0]) == 0 {
		return nil, false
	}
	cols := len(tbl.Rows[0])
	tFontSz, _, _, tMinColW, tMaxColW, _, tPadX := s.tableMetrics()
	edFont := resolvedEditorFont()
	lhFactor := tableCellLineHeight / tableCellFontSize

	if s.tableColCache == nil {
		s.tableColCache = make(map[model.BlockID]cachedTableCols)
	}
	cached, ok := s.tableColCache[id]
	codeFont := resolvedCodeFont()
	metaMatch := ok && cached.font == edFont && cached.codeFont == codeFont &&
		cached.fontSz == tFontSz && cached.padX == tPadX && len(cached.wantW) == cols
	sameTable := metaMatch && cached.tblPtr == tbl && cached.rows == len(tbl.Rows)
	// A fixed width overrides the contents. Zero in wantW means that
	// column was not measured, so unpinning must restore natural widths
	// even if the caller adjusted Widths without changing the revision.
	fixed := func(col int) bool { return col < len(tbl.Widths) && tbl.Widths[col] > 0 }
	if sameTable {
		for c, w := range cached.wantW {
			if (w == 0) != fixed(c) {
				sameTable = false
				break
			}
		}
	}
	if !sameTable || cached.docRev != s.docRev {
		// Status, category and numeric columns often repeat the same values.
		// Share widths within one measurement pass, with font and zoom fixed.
		var recent map[uint64]tableCellWidth
		var advances bui.ShortTextAdvances
		if runtime.GOOS == "darwin" && edFont == theme.DefaultEditorFontStack() && len(tbl.Rows)*cols >= 1024 {
			advances = make(bui.ShortTextAdvances)
		}
		measure := func(r, c int, prev tableCellWidth) tableCellWidth {
			cell := &tbl.Rows[r][c]
			weight := tableCellTextWeight(tbl, r, c)
			key := tableWidthKey(cell.Spans, weight)
			if prev.width != 0 && prev.key == key {
				return prev
			}
			// An edit normally needs one width. Start sharing only if it
			// exposed an unmeasured tail behind a formerly wide cell.
			if recent == nil && prev.width == 0 && len(tbl.Rows) >= 32 {
				recent = make(map[uint64]tableCellWidth)
			}
			if known, ok := recent[key]; ok {
				return known
			}
			result := tableCellWidth{key: key, width: tMinColW}
			fnt := ui.Font{Family: edFont, Size: tFontSz, Weight: weight, LineHeight: lhFactor}
			// A long, plain run can saturate the column by itself. Only
			// shortcut intrinsic width; wrapping and row height still use
			// the complete cell. Allow room for spacing at the cut.
			for _, span := range cell.Spans {
				if len(span.Text) <= 512 || span != (model.Span{Text: span.Text}) {
					continue
				}
				end := 256
				for end > 0 && !utf8.RuneStart(span.Text[end]) {
					end--
				}
				prefix := span.Text[:end]
				if end == 0 || strings.ContainsAny(prefix, "\t\r\n\v\f\u0085\u2028\u2029") {
					continue
				}
				if w, _ := ui.ShapeText(strings.Clone(prefix), fnt, 0).Size(); w > tMaxColW+2*tFontSz {
					result.width = tMaxColW
					return result
				}
			}
			text := cell.PlainText()
			if text == "" {
				result.singleLine = len(cell.Spans) == 0
				return result
			}
			var lay *ui.TextLayout
			// Width zero measures a single line without retaining a native
			// typesetter per value. Keep the rich path for breaks and styling.
			plain := len(cell.Spans) == 1 && cell.Spans[0] == (model.Span{Text: text}) &&
				len(text) <= 512 && !strings.ContainsAny(text, "\t\r\n\v\f\u0085\u2028\u2029")
			var tw, th float32
			fast := false
			if plain && advances != nil && weight == theme.WeightRegular && prev.width == 0 {
				tw, th, fast = advances.Measure(text, tMinColW-2*tPadX-4, tMaxColW-2*tPadX-4, func(value string) (float32, float32) {
					return ui.ShapeText(value, fnt, 0).Size()
				})
			}
			if !fast {
				if plain {
					lay = ui.ShapeText(text, fnt, 0)
				} else {
					cellBlk := model.Block{ID: id, Kind: model.BlockParagraph, Spans: cell.Spans}
					spans := s.buildPureDisplaySpans(&cellBlk, tFontSz, weight)
					lay = ui.ShapeRichTextWith(spans, fnt, ui.TextShape{Width: 1e5})
				}
				if lay != nil {
					tw, th = lay.Size()
				}
			}
			if fast || lay != nil {
				result.width = max(tMinColW, min(float32(math.Ceil(float64(tw)))+2*tPadX+4, tMaxColW))
				result.singleLine = plain && result.width < tMaxColW && th <= tFontSz*lhFactor+1
			}
			if recent != nil && (!fast || len(recent) < 128) {
				if len(recent) >= 512 {
					clear(recent)
				}
				recent[key] = result
			}
			return result
		}

		// Only a single in-place edit in a rectangular table can use row
		// strides directly. Paste, undo, multiple edits between frames and
		// ragged rows take the general path below.
		edit := cached.edited
		if sameTable && id != 0 && edit.BlockID == id && cached.docRev+1 == s.docRev &&
			edit.Col < cols && len(cached.measured) == cols*len(tbl.Rows) {
			cached.updateEditedWidth(edit, tMaxColW, measure)
		} else {
			// With every width fixed, neither the rows nor a per-cell
			// measurement cache are needed, even after typing.
			var rows [][]model.TableCell
			if len(cached.wantW) != cols {
				cached.wantW = make([]float32, cols)
			}
			for c := range cached.wantW {
				if fixed(c) {
					cached.wantW[c] = 0
					continue
				}
				cached.wantW[c] = tMinColW
				rows = tbl.Rows
			}
			// Flatten only actual cells: a wide header may have many short rows.
			n := 0
			for _, row := range rows {
				n += min(cols, len(row))
			}
			if n >= 32 {
				recent = make(map[uint64]tableCellWidth)
			}
			if !metaMatch || len(cached.measured) != n {
				cached.measured = make([]tableCellWidth, n)
			}
			slot := 0
			var previous []model.TableCell
			for r, row := range rows {
				row = row[:min(cols, len(row))]
				for c := range row {
					// Wider cells cannot change a saturated column.
					if w := cached.wantW[c]; w == 0 || w >= tMaxColW {
						cached.measured[slot] = tableCellWidth{}
					} else if c < len(previous) && cached.measured[slot].width == 0 &&
						slices.Equal(previous[c].Spans, row[c].Spans) && tableCellTextWeight(tbl, r-1, c) == tableCellTextWeight(tbl, r, c) {
						// Adjacent repeated values already contributed their
						// width to this column. Skip hashing every span again.
						cached.measured[slot] = cached.measured[slot-len(previous)]
					} else {
						x := measure(r, c, cached.measured[slot])
						cached.measured[slot] = x
						cached.wantW[c] = max(w, x.width)
					}
					slot++
				}
				previous = row
			}
		}
		cached.edited = tableCellKey{}
		cached.docRev, cached.tblPtr, cached.rows = s.docRev, tbl, len(tbl.Rows)
		cached.font, cached.codeFont, cached.fontSz, cached.padX = edFont, codeFont, tFontSz, tPadX
		s.tableColCache[id] = cached
	}

	borderOverhead := float32(cols+1) * bui.TableGridRuleWidth
	innerAvail := max(availGrid-borderOverhead, float32(cols))
	z := s.zoom()

	want := make([]float32, cols)
	pinned := make([]bool, cols)
	hasPinned := false
	for c := 0; c < cols; c++ {
		want[c] = cached.wantW[c]
		if fixed(c) {
			want[c] = max(tbl.Widths[c]*z, tMinColW)
			pinned[c] = true
			hasPinned = true
		}
		if s.tableResizeBlock == id && s.tableResizeCol == c && s.tableResizeCurW > 0 {
			want[c] = max(s.tableResizeCurW*z, tMinColW)
			pinned[c] = true
			hasPinned = true
		}
	}

	var sumWant, sumMin float32
	for c := 0; c < cols; c++ {
		sumWant += want[c]
		if pinned[c] {
			sumMin += want[c]
		} else {
			sumMin += tMinColW
		}
	}

	pinnedSig := make([]float32, cols)
	for c := 0; c < cols; c++ {
		if pinned[c] {
			pinnedSig[c] = want[c]
		}
	}
	if sumMin <= innerAvail && len(cached.fitWidths) == cols && cached.fitAvail == innerAvail &&
		slices.Equal(cached.fitPinned, pinnedSig) {
		fits := true
		for c := 0; c < cols; c++ {
			if !pinned[c] && want[c] > cached.fitWidths[c] {
				fits = false
				break
			}
		}
		if fits {
			return slices.Clone(cached.fitWidths), false
		}
	}

	colWidths = make([]float32, cols)
	if sumMin > innerAvail {
		for c, w := range want {
			colWidths[c] = float32(math.Round(float64(max(w, tMinColW))))
		}
		return colWidths, true
	}

	raw := make([]float32, cols)
	if !hasPinned {
		if sumWant <= innerAvail {
			extra := innerAvail - sumWant
			for c, w := range want {
				if sumWant > 0 {
					raw[c] = w + extra*(w/sumWant)
				} else {
					raw[c] = innerAvail / float32(cols)
				}
			}
		} else {
			room := innerAvail - sumMin
			flexSpan := max(sumWant-sumMin, 1)
			for c, w := range want {
				raw[c] = tMinColW + room*(max(w-tMinColW, 0)/flexSpan)
			}
		}
	} else {
		var pinnedSum, unpinnedWant, unpinnedMin float32
		unpinnedCount := 0
		for c, w := range want {
			if pinned[c] {
				pinnedSum += w
			} else {
				unpinnedWant += w
				unpinnedMin += tMinColW
				unpinnedCount++
			}
		}
		rem := max(innerAvail-pinnedSum, unpinnedMin)
		for c, w := range want {
			if pinned[c] {
				raw[c] = w
				continue
			}
			if rem >= unpinnedWant {
				extra := rem - unpinnedWant
				if unpinnedWant > 0 {
					raw[c] = w + extra*(w/unpinnedWant)
				} else {
					raw[c] = rem / float32(max(unpinnedCount, 1))
				}
			} else {
				room := max(rem-unpinnedMin, 0)
				flexSpan := max(unpinnedWant-unpinnedMin, 1)
				raw[c] = tMinColW + room*(max(w-tMinColW, 0)/flexSpan)
			}
		}
		if unpinnedCount == 0 && pinnedSum < innerAvail {
			raw[cols-1] += innerAvail - pinnedSum
		}
	}

	var cum, prevEdge float32
	for c := 0; c < cols; c++ {
		cum += raw[c]
		edge := float32(math.Round(float64(cum)))
		if c == cols-1 {
			edge = float32(math.Round(float64(innerAvail)))
		}
		colWidths[c] = max(edge-prevEdge, 1)
		prevEdge = edge
	}
	cached.fitAvail = innerAvail
	cached.fitPinned = pinnedSig
	cached.fitWidths = slices.Clone(colWidths)
	s.tableColCache[id] = cached
	return colWidths, false
}

// Keep a small margin on either side of the viewport. The offsets also
// locate unmounted cells for keyboard navigation and selection geometry.
func tableColumnWindow(widths []float32, scrollX, viewport float32) (starts []float32, first, end int) {
	starts = make([]float32, len(widths)+1)
	for i, w := range widths {
		starts[i+1] = starts[i] + w + bui.TableGridRuleWidth
	}
	first, end = tableVisibleColumns(starts, scrollX, viewport)
	return starts, first, end
}

func tableVisibleColumns(starts []float32, scrollX, viewport float32) (first, end int) {
	cols := len(starts) - 1
	scrollX = clampFloat32(scrollX, 0, max(0, starts[cols]+bui.TableGridRuleWidth-viewport))
	for first < cols && starts[first+1] < scrollX {
		first++
	}
	if scrollX == 0 {
		// At the leading edge there is no pending scroll delta. Leave
		// a small margin for border and subpixel layout differences.
		return 0, sort.Search(cols, func(i int) bool { return starts[i] > viewport+16 })
	}
	end = first
	for end < cols && starts[end] <= scrollX+viewport {
		end++
	}
	return max(0, first-2), min(cols, end+2)
}

type tableColumnSkipKey struct{ row, start int }

func tableColumnSpacer(c *ui.Context, row, start, end int, x []float32) {
	w := x[end] - x[start] - bui.TableGridRuleWidth
	ui.Box(c.Key(tableColumnSkipKey{row, start})).Width(w).Shrink(0)
}

func tableGridCell(c *ui.Context, row, col int, width float32, fixedWidth bool) ui.Element {
	cell := ui.Column(c.Key(tableCellPosKey{row: row, col: col})).
		Justify(ui.Center).AlignItems(ui.Stretch).MinWidth(0)
	if fixedWidth {
		return cell.Width(width).Shrink(0)
	}
	return cell.Basis(width).Grow(width).Shrink(1)
}

// Column widths in a scrolling CSV preview are equal. Cache the height of
// each row, including wrapped cells outside the viewport, for this preview.
type csvPreviewLayout struct {
	x                                  []float32
	font                               string
	epoch                              uint64
	minW, gridW, cellW, docY, viewport float32
	rowH                               []float32
	positioned                         bool
}

type csvViewport struct {
	*csvPreviewLayout
	first, end  int
	top, bottom float32
	measure     []ui.Element
}

// Short numeric fields and identifiers often vary in every row. Reuse
// glyph metrics only for independent digits and Han characters with at
// least half an em to spare. Keep exact shaping near a wrap boundary,
// for other scripts, and for values containing formatting characters.
func csvShortField(value string, f ui.Font, available float32, glyphs map[rune]ui.Rect) float32 {
	var w, h float32
	for _, ch := range value {
		if !(ch >= '0' && ch <= '9' || ch >= 0x4e00 && ch <= 0x9fff) {
			return 0
		}
		m, ok := glyphs[ch]
		if !ok {
			if len(glyphs) >= 64 {
				return 0
			}
			m.W, m.H = ui.ShapeText(string(ch), f, 0).Size()
			glyphs[ch] = m
		}
		w += m.W
		h = max(h, m.H)
		if w+f.Size*.5 > available {
			return 0
		}
	}
	return h
}

func csvSingleLineHeights(rows [][]string, font string, fontSize, z, w float32) []float32 {
	heights := make([]float32, len(rows))
	measured := map[string]float32{}
	glyphs := map[rune]ui.Rect{}
	for r, row := range rows {
		weight := theme.WeightRegular
		if r == 0 {
			weight = theme.WeightControl
		}
		f := ui.Font{Family: font, Weight: weight, Size: fontSize}
		var h float32
		for _, value := range row {
			ch, ok := measured[value]
			if !ok {
				if ch = csvShortField(value, f, w-2*theme.Space8*z, glyphs); ch > 0 {
					h = max(h, ch)
					continue
				}
				if len(measured) >= 64 || len(value) > 512 || strings.ContainsAny(value, "\t\r\n\v\f\u0085\u2028\u2029") {
					return nil
				}
				cw, height := ui.ShapeText(value, f, 0).Size()
				if cw+2*theme.Space8*z+1 > w {
					return nil
				}
				ch = height
				measured[value] = ch
			}
			h = max(h, ch)
		}
		if r == 0 {
			clear(measured)
			clear(glyphs)
		}
		if h <= 0 {
			return nil
		}
		heights[r] = h + 2*theme.Space6*z
	}
	return heights
}

func (s *Session) csvViewport(c *ui.Context, grid ui.Element, id model.BlockID, layout *csvPreviewLayout, rows [][]string, cols int, minW, fontSize float32) *csvViewport {
	if minW <= 0 || cols*len(rows) < 800 || (bui.IsProbeEnabled() && !forceVirtInTests) {
		return nil
	}
	rule := bui.TableGridRuleWidth
	font := c.Theme().Font
	epoch := theme.FontEpoch()
	z := s.zoom()
	if layout.viewport != s.standardWidth() || layout.minW != minW || layout.font != font || layout.epoch != epoch {
		w := (minW - float32(cols+1)*rule) / float32(cols)
		*layout = csvPreviewLayout{minW: minW, gridW: minW, viewport: s.standardWidth(), cellW: w, font: font, epoch: epoch}
		// Short repeated values fit the minimum column width. Otherwise
		// keep the intrinsic grid layout for the first frame.
		layout.rowH = csvSingleLineHeights(rows, font, fontSize, z, w)
	}
	avail := s.standardWidth()
	hs := s.tableHScroll(id)
	if hs.MaxX > 0 {
		avail = max(avail, layout.gridW-hs.MaxX)
	}
	if layout.x == nil && layout.rowH != nil {
		layout.x = make([]float32, cols+1)
		for i := 0; i < cols; i++ {
			layout.x[i+1] = layout.x[i] + layout.cellW + rule
		}
	}
	top := s.bodyScroll.Y - layout.docY
	_, windowH := c.Size()
	view := &csvViewport{csvPreviewLayout: layout, top: top - 96, bottom: top + windowH + 96}
	if !layout.positioned {
		view.bottom = windowH
	}
	if s.bodyScroll.Y == 0 && !s.embedded && !s.notePreview {
		view.bottom = min(view.bottom, windowH-s.canvasTopPad()-s.scale(codeHeaderPad)+16)
	}
	if s.embedded || (!layout.positioned && s.bodyScroll.Y > 0) {
		view.top, view.bottom = 0, math.MaxFloat32
	}
	if layout.rowH == nil {
		view.measure = make([]ui.Element, len(rows))
	} else {
		view.first, view.end = tableVisibleColumns(layout.x, hs.X, avail)
		grid.Width(layout.gridW)
	}
	grid.DrawOver(func(_ *ui.Painter, rect ui.Rect) {
		if view.measure != nil && rect.W >= minW-.1 {
			heights := make([]float32, len(rows))
			for i, el := range view.measure {
				heights[i] = el.LayoutBounds().H
				if heights[i] <= 0 {
					return
				}
			}
			layout.gridW = rect.W
			layout.cellW = (rect.W - float32(cols+1)*rule) / float32(cols)
			layout.rowH = heights
		}
		y := rect.Y - s.scrollRect.Y + s.bodyScroll.Y
		if layout.positioned && math.Abs(float64(y-layout.docY)) > 80 {
			c.Invalidate()
		}
		layout.docY, layout.positioned = y, true
	})
	return view
}

func renderPlainTableRows[T any](c *ui.Context, grid ui.Element, rows [][]T, fontSize, zoom float32, cellText func(T) string) {
	renderPlainTableRowsDecorated(c, grid, rows, fontSize, zoom, cellText, nil, nil)
}

func renderPlainTableRowsDecorated[T any](c *ui.Context, grid ui.Element, rows [][]T, fontSize, zoom float32, cellText func(T) string, view *csvViewport, decorate func(r, col int, cell ui.Element)) {
	cols := 0
	for _, row := range rows {
		cols = max(cols, len(row))
	}
	pal := theme.Ocean()
	grid.Children(func() {
		var y float32
		for r, row := range rows {
			rowKey := c.Key(tableRowUIKey{row: r})
			var h float32
			if view != nil && view.measure == nil {
				h = view.rowH[r]
				prev := y
				y += h + bui.TableGridRuleWidth
				if h > 0 && (prev+h < view.top || prev > view.bottom) {
					ui.Box(rowKey).Height(h).Shrink(0)
					continue
				}
			}
			bg, weight := pal.Paper, theme.WeightRegular
			if r == 0 {
				bg, weight = pal.Table().HeaderBG, theme.WeightControl
			}
			rowEl := bui.TableGridRow(rowKey)
			first, end := 0, cols
			if h > 0 {
				rowEl.MinHeight(h)
				first, end = view.first, view.end
			} else if view != nil {
				view.measure[r] = rowEl
			}
			rowEl.Children(func() {
				if first > 0 {
					tableColumnSpacer(c, r, 0, first, view.x)
				}
				for col := first; col < end; col++ {
					text := ""
					if col < len(row) {
						text = cellText(row[col])
					}
					width := float32(1)
					if h > 0 {
						width = view.cellW
					}
					cellEl := tableGridCell(c, r, col, width, h > 0).Padding(theme.Space6*zoom, theme.Space8*zoom).
						Background(bg)
					if decorate != nil {
						decorate(r, col, cellEl)
					}
					cellEl.Children(func() {
						ui.Text(c, text).FontSize(fontSize).FontWeight(weight).TextColor(pal.Text).FillWidth()
					})
				}
				if end < cols {
					tableColumnSpacer(c, r, end, cols, view.x)
				}
			})
		}
	})
}

// tableAddColIconTop returns the top offset inside table-add-col so the '+' icon stays
// centered within the visible intersection of the table and the editor scroll viewport.
func (s *Session) tableAddColIconTop(id model.BlockID, slotInset, iconSz float32) (top float32, ok bool) {
	geom, hasGeom := s.tableGridGeoms[id]
	if !hasGeom || geom.h <= 0 || s.scrollRect.H <= 0 {
		return 0, false
	}
	slotTop := s.scrollRect.Y + geom.docY - s.bodyScroll.Y + slotInset
	slotH := max(geom.h-2*slotInset, iconSz)
	slotBottom := slotTop + slotH
	vpTop := s.scrollRect.Y
	vpBottom := s.scrollRect.Y + s.scrollRect.H
	visTop := max(slotTop, vpTop)
	visBottom := min(slotBottom, vpBottom)
	if visBottom <= visTop {
		return max((slotH-iconSz)*0.5, 0), true
	}
	pad := min(s.scale(6), max((slotH-iconSz)*0.5, 0))
	rawTop := (visTop+visBottom)*0.5 - slotTop - iconSz*0.5
	return clampFloat32(rawTop, pad, max(slotH-iconSz-pad, 0)), true
}
