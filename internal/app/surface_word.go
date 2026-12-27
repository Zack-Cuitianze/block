package app

import (
	"errors"
	"path"
	"strconv"
	"strings"

	"block/internal/office"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// Word's paragraph nodes stay the source of truth. Indexing table rows along
// with ordinary paragraphs lets the list reveal a match before it is laid out.
type wordDocument struct {
	list                   ui.ListState
	selection              wordSelection
	rows                   []wordRow
	order                  []*office.Node
	anchor                 map[*office.Node]int
	markers                map[*office.Node]string
	styles                 map[string]*office.Node
	defaults               *office.Node
	normal                 string
	body                   *office.Node
	pages                  []wordPage
	cache                  map[wordLineKey]wordLine
	alpha                  map[string]*wordAlpha
	running                map[string][]int
	even, mirror           bool
	hasPageTotals          bool
	editNode               *office.Node
	caretNode              *office.Node
	caretRune              int
	caretAfterBreak        bool
	editPiece, targetPiece int
	editPage               int
	width, zoom            float32
	ink                    ui.Color
	scrollTarget           *office.Node
	match                  []ui.Rect
	targetPage             int
	epoch                  uint64
	pending                *office.Node
	menu, confirm          bool
	menuCursor             int
	menuReveal             bool
	drag                   wordObjectDrag
	pointer                officePointer
	picked                 *office.Node
	pickedAt               ui.Rect
	pickedScale            float32
}

type wordRow struct {
	para, block, section                   *office.Node
	pageIndex                              int
	cells                                  []wordCell
	gridWidth, minHeight                   float32
	first, last, page, column, breakBefore bool
	header, cantSplit, keepLines, keepNext bool
	hasFields                              bool
	aside                                  string
}

type wordCell struct {
	paras []*office.Node
	inner []wordInnerTable
	node  *office.Node
	width float32
	fill  string
}

// Each nested table owns a range of the cell's source paragraphs. Keep
// that flat index for find, editing and numbering, and use its row tree
// only when measuring and painting the table.
type wordInnerTable struct {
	first, end int
	rows       []wordRow
}

func (w *wordDocument) paragraphs() []*office.Node { return w.order }

func (w *wordDocument) takeCaret(p *office.Node) (int, bool) {
	if w.caretNode != p || p == nil {
		return 0, false
	}
	w.caretNode = nil
	return w.caretRune, true
}

func (w *wordDocument) searchable(p *office.Node) bool {
	i, ok := w.anchor[p]
	return ok && (!w.rows[i].running() || w.rows[i].pageIndex >= 0)
}

func (w *wordDocument) reveal(p *office.Node) {
	if _, ok := w.anchor[p]; ok {
		w.pending = p
	}
}

func wordInt(n *office.Node, attr string) int {
	v, _ := strconv.ParseInt(n.Attr(attr), 10, 32)
	return int(v)
}

func wordVal(n *office.Node, field string) string { return n.Child(field).Attr("val") }

func wordOn(n *office.Node) bool {
	switch strings.ToLower(n.Attr("val")) {
	case "false", "0", "off", "none":
		return false
	}
	return n != nil
}

func newWordDocument(pkg *office.Package) (*wordDocument, error) {
	main, err := pkg.XML(pkg.Main)
	if err != nil {
		return nil, err
	}
	body := main.Child("body")
	if body == nil {
		return nil, errors.New(theme.Tr("Word 文件缺少正文。", "The Word document has no body."))
	}
	w := &wordDocument{
		anchor: make(map[*office.Node]int), markers: make(map[*office.Node]string),
		styles: make(map[string]*office.Node), body: body,
	}

	// Styles and numbering are optional even in a valid DOCX.
	optional := func(name string) *office.Node {
		part := pkg.RelType(pkg.Main, name)
		if part == "" {
			part = path.Join(path.Dir(pkg.Main), name+".xml")
		}
		if pkg.Has(part) {
			xml, _ := pkg.XML(part)
			return xml
		}
		return nil
	}
	styles := optional("styles")
	w.defaults = styles.Child("docDefaults")
	for _, st := range styles.All("style") {
		id := st.Attr("styleId")
		w.styles[id] = st
		if st.Attr("type") == "paragraph" && (st.Attr("default") == "1" || st.Attr("default") == "true") {
			w.normal = id
		}
	}
	numbering := optional("numbering")
	settings := optional("settings")
	w.even = wordOn(settings.Child("evenAndOddHeaders"))
	w.mirror = wordOn(settings.Child("mirrorMargins"))
	w.running = make(map[string][]int)
	// Repeated copies share the same source nodes, including across sections.
	parts := map[string][]int{pkg.Main: nil}
	appendPart := func(ref, label string) {
		for _, n := range body.Descendants(ref) {
			part := pkg.Rel(pkg.Main, n.RelID())
			if part == "" {
				continue
			}
			rows, found := parts[part]
			if !found {
				if xml, err := pkg.XML(part); err == nil {
					start := len(w.rows)
					w.collect(xml, label)
					for i := start; i < len(w.rows); i++ {
						rows = append(rows, i)
					}
				}
				parts[part] = rows
			}
			w.running[n.RelID()] = rows
		}
	}
	appendPart("headerReference", "header")
	w.collect(body, "")
	appendPart("footerReference", "footer")
	for _, name := range []string{"footnote", "endnote"} {
		for _, n := range optional(name + "s").All(name) {
			if typ := n.Attr("type"); typ == "" || typ == "normal" {
				w.collect(n, name)
			}
		}
	}

	// Each section is described at its end. Even a new, empty document
	// can omit the last sectPr and rely on Word's default paper.
	section := body.Child("sectPr")
	for i := len(w.rows) - 1; i >= 0; i-- {
		row := &w.rows[i]
		if n := row.para.Child("pPr").Child("sectPr"); n != nil && row.aside == "" {
			section = n
		}
		row.section = section
	}
	w.index(wordNumbers(numbering))
	return w, nil
}

func (w *wordDocument) index(num wordNumbering) {
	var carry string
	for i := range w.rows {
		row := &w.rows[i]
		row.page, row.column = carry == "page", carry == "column"
		carry = ""
		visit := func(p *office.Node) {
			w.order = append(w.order, p)
			w.anchor[p] = i
			row.hasFields = row.hasFields || p.Find("fldChar") != nil || p.Find("fldSimple") != nil
			var np, breakBefore *office.Node
			apply := func(pr *office.Node) {
				if n := pr.Child("numPr"); n != nil {
					np = n
				}
				if n := pr.Child("pageBreakBefore"); n != nil {
					breakBefore = n
				}
				if n := pr.Child("keepNext"); n != nil {
					row.keepNext = wordOn(n)
				}
				if n := pr.Child("keepLines"); n != nil {
					row.keepLines = wordOn(n)
				}
			}
			w.inherit(w.styleID(p), func(style *office.Node) { apply(style.Child("pPr")) })
			apply(p.Child("pPr"))
			if np != nil {
				w.markers[p] = num.marker(np)
			}
			if row.para != nil && row.aside == "" {
				before, after := wordFlowBreaks(p)
				row.breakBefore = before != "" || wordOn(breakBefore)
				row.page = row.page || before == "page" || wordOn(breakBefore)
				row.column = row.column || before == "column"
				carry = after
			}
		}
		if row.para != nil {
			visit(row.para)
		}
		for _, cell := range row.cells {
			for _, p := range cell.paras {
				visit(p)
			}
		}
	}
}

// Word can put a page break at the end of a paragraph, before its first
// run or in a standalone empty paragraph. Mid-paragraph breaks flow inline.
func wordFlowBreaks(p *office.Node) (before, after string) {
	if p.Find("br") != nil {
		content := false
		wordWalk(p, func(n *office.Node) bool {
			switch n.Local {
			case "br":
				if kind := n.Attr("type"); kind == "page" || kind == "column" {
					after = kind
				}
			case "t", "drawing", "pict", "object":
				if n.Local == "t" && n.Text == "" {
					return true
				}
				if !content {
					before = after
				}
				content, after = true, ""
				return true
			}
			return n.Local == "p"
		})
	}
	return
}

// Keep content controls and tracked insertions in reading order. Alternate
// representations and deleted revisions are still kept in the original part.
func wordWalk(n *office.Node, visit func(*office.Node) bool) {
	for _, child := range n.Children {
		switch child.Local {
		case "del", "moveFrom", "Fallback", "pPr", "rPr", "tblPr", "tcPr", "trPr", "sectPr":
			continue
		}
		if !visit(child) {
			wordWalk(child, visit)
		}
	}
}

func (w *wordDocument) collect(n *office.Node, aside string) {
	wordWalk(n, func(block *office.Node) bool {
		switch block.Local {
		case "p":
			w.rows = append(w.rows, wordRow{para: block, block: block, aside: aside})
			// Some drawings have a separate text box. It owns its paragraphs.
			wordWalk(block, func(n *office.Node) bool {
				if n.Local != "txbxContent" {
					return false
				}
				w.collect(n, aside)
				return true
			})
		case "tbl":
			w.rows = append(w.rows, wordTableRows(block, aside)...)
		default:
			return false
		}
		return true
	})
}

func wordTableRows(tbl *office.Node, aside string) []wordRow {
	var rows []wordRow
	grid := tbl.Child("tblGrid").All("gridCol")
	first := true
	var gridWidth float32
	for _, n := range grid {
		gridWidth += float32(max(0, wordInt(n, "w"))) / 15
	}
	wordWalk(tbl, func(tr *office.Node) bool {
		if tr.Local != "tr" {
			return false
		}
		row := wordRow{first: first, block: tbl, aside: aside, gridWidth: gridWidth}
		pr := tr.Child("trPr")
		row.header = wordOn(pr.Child("tblHeader")) && (first || rows[len(rows)-1].header)
		row.cantSplit = wordOn(pr.Child("cantSplit"))
		row.minHeight = float32(max(0, wordInt(pr.Child("trHeight"), "val"))) / 15
		var total float32
		known := 0
		col := 0
		wordWalk(tr, func(tc *office.Node) bool {
			if tc.Local != "tc" {
				return false
			}
			pr := tc.Child("tcPr")
			span := max(1, wordInt(pr.Child("gridSpan"), "val"))
			cell := wordCell{node: tc, fill: pr.Child("shd").Attr("fill")}
			for i := col; i < min(len(grid), col+span); i++ {
				cell.width += float32(wordInt(grid[i], "w"))
			}
			if cell.width <= 0 {
				cell.width = float32(max(0, wordInt(pr.Child("tcW"), "w")))
			}
			if cell.width > 0 {
				known++
			}
			col += span
			total += cell.width
			wordWalk(tc, func(p *office.Node) bool {
				if p.Space != tc.Space {
					return false
				}
				switch p.Local {
				case "p":
					cell.paras = append(cell.paras, p)
				case "tbl":
					nested := wordInnerTable{first: len(cell.paras), rows: wordTableRows(p, aside)}
					for _, child := range nested.rows {
						for _, c := range child.cells {
							cell.paras = append(cell.paras, c.paras...)
						}
					}
					nested.end = len(cell.paras)
					cell.inner = append(cell.inner, nested)
					return true
				}
				return false
			})
			row.cells = append(row.cells, cell)
			return true
		})
		if len(row.cells) > 0 {
			// With no table grid, auto widths are often zero alongside
			// explicitly sized cells. Give those cells their fair share.
			auto := max(1, total/float32(max(1, known)))
			total += auto * float32(len(row.cells)-known)
			for i := range row.cells {
				if row.cells[i].width == 0 {
					row.cells[i].width = auto
				}
				row.cells[i].width /= total
			}
			rows = append(rows, row)
			first = false
		}
		return true
	})
	if len(rows) > 0 {
		rows[len(rows)-1].last = true
	}
	return rows
}

func (w *wordDocument) styleID(p *office.Node) string {
	if id := wordVal(p.Child("pPr"), "pStyle"); id != "" {
		return id
	}
	return w.normal
}

func (w *wordDocument) inherit(id string, apply func(*office.Node)) {
	// Bound broken or cyclic basedOn chains.
	var chain [24]*office.Node
	n := 0
	for id != "" && n < len(chain) {
		st := w.styles[id]
		if st == nil {
			break
		}
		chain[n], n = st, n+1
		id = wordVal(st, "basedOn")
	}
	for i := n - 1; i >= 0; i-- {
		apply(chain[i])
	}
}

// Numbering is computed once in document order. Scrolling into a list midway
// must not start its items at one again.
type wordList struct {
	definition, instance *office.Node
	count                [9]int
}

type wordNumbering map[string]*wordList

func wordNumbers(root *office.Node) wordNumbering {
	defs := make(map[string]*office.Node)
	for _, n := range root.All("abstractNum") {
		defs[n.Attr("abstractNumId")] = n
	}
	out := make(wordNumbering)
	for _, n := range root.All("num") {
		out[n.Attr("numId")] = &wordList{definition: defs[wordVal(n, "abstractNumId")], instance: n}
	}
	return out
}

func (nums wordNumbering) marker(np *office.Node) string {
	id, level := wordVal(np, "numId"), min(8, max(0, wordInt(np.Child("ilvl"), "val")))
	if id == "" || id == "0" {
		return ""
	}
	list := nums[id]
	if list == nil {
		return "•"
	}
	var def, override *office.Node
	for _, n := range list.definition.All("lvl") {
		if wordInt(n, "ilvl") == level {
			def = n
			break
		}
	}
	for _, n := range list.instance.All("lvlOverride") {
		if wordInt(n, "ilvl") == level {
			override = n
			break
		}
	}
	if d := override.Child("lvl"); d != nil {
		def = d
	}
	if list.count[level] == 0 {
		list.count[level] = max(1, wordInt(def.Child("start"), "val"))
		if v := wordInt(override.Child("startOverride"), "val"); v > 0 {
			list.count[level] = v
		}
	} else {
		list.count[level]++
	}
	clear(list.count[level+1:])
	switch wordVal(def, "numFmt") {
	case "none":
		return ""
	case "bullet", "":
		return "•"
	}
	text := wordVal(def, "lvlText")
	if text == "" || len(text) > 512 {
		return strconv.Itoa(list.count[level]) + "."
	}
	for i := 0; i <= level; i++ {
		text = strings.ReplaceAll(text, "%"+strconv.Itoa(i+1), strconv.Itoa(max(1, list.count[i])))
	}
	return text
}
