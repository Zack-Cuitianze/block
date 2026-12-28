package office

import (
	"strings"
	"unicode/utf8"
)

// A paragraph is the editing unit. Only its actual text runs participate in
// the edit. Nested text boxes, field instructions and deleted runs do not.
type paragraph struct {
	original, value string
	runs            []*Node
	locked          bool
}

func (p *Package) paragraph(n *Node) *paragraph {
	if cached := p.paragraphs[n]; cached != nil {
		return cached
	}
	a := &paragraph{}
	p.paragraphs[n] = a
	if n == nil || n.Local != "p" || (!isWord(n.Space) && !officeNamespace(n.Space, "drawingml")) {
		a.locked = true
		return a
	}
	if p.ComplexFieldCrossing(n) {
		a.locked = true
	}
	for parent := n.parent; parent != nil; parent = parent.parent {
		if parent.Local == "sdt" || parent.Local == "del" || parent.Local == "fldSimple" {
			a.locked = true
		}
	}
	var b strings.Builder
	var visit func(*Node)
	visit = func(parent *Node) {
		for _, c := range parent.Children {
			if c.Space != n.Space {
				continue
			}
			switch c.Local {
			case "p", "pPr", "rPr", "endParaRPr", "del", "moveFrom", "drawing", "pict", "object":
				continue
			case "instrText", "fldChar", "fldSimple", "fld", "sdt", "ins", "moveTo":
				a.locked = true
			case "r":
				if hidden := c.Child("rPr").Child("vanish"); hidden != nil && !off(hidden.Attr("val")) {
					continue
				}
			case "t", "br", "cr", "tab":
				if c.Local == "br" && (c.Attr("type") == "page" || c.Attr("type") == "column") {
					continue
				}
				if len(c.Children) > 0 || parent.Local != "r" && c.Local != "br" {
					a.locked = true
				}
				a.runs = append(a.runs, c)
				b.WriteString(runValue(c))
				continue
			}
			visit(c)
		}
	}
	visit(n)
	a.original = b.String()
	a.value = a.original
	return a
}

func runValue(n *Node) string {
	switch n.Local {
	case "br", "cr":
		return "\n"
	case "tab":
		return "\t"
	}
	return n.Text
}

func (p *Package) Text(n *Node) string   { return p.paragraph(n).value }
func (p *Package) Editable(n *Node) bool { return !p.ReadOnly && !p.paragraph(n).locked }
func (p *Package) RunText(n *Node) string {
	if v, ok := p.runs[n]; ok {
		return v
	}
	return runValue(n)
}

// Draft tracks each input change against the previous displayed runs. A user
// may edit both ends of a paragraph before saving. A single prefix/suffix
// comparison at save time would erase the formatting between those edits.
type Draft struct {
	deletedRun, deletedAt int
	node                  *Node
	text                  string
	values                []string
}

// PreferRunStart keeps the first insertion after a page or column break
// on the clicked side. Both sides share a caret offset in the plain input.
// Like a replacement, this preference expires on the first edit.
func (d *Draft) PreferRunStart(p *Package, n *Node, caret int) {
	d.Update(p, n, p.Text(n), -1)
	offset := 0
	for i, text := range d.values {
		if caret == 0 && text != "" {
			d.deletedRun, d.deletedAt = i+1, offset
			return
		}
		caret -= utf8.RuneCountInString(text)
		if caret < 0 {
			return
		}
		offset += len(text)
	}
}

func (d *Draft) Update(p *Package, n *Node, value string, caret int) {
	a := p.paragraph(n)
	if d.node != n {
		*d = Draft{node: n, text: a.value, values: make([]string, len(a.runs))}
		for i, r := range a.runs {
			d.values[i] = p.RunText(r)
		}
	}
	if d.text == value {
		return
	}
	before, after := d.text, value
	d.text = value
	if value == a.value {
		d.deletedRun = 0
		for i, r := range a.runs {
			d.values[i] = p.RunText(r)
		}
		return
	}
	// The caret disambiguates deleting one of two identical characters
	// that have different styles. Offsets in the editor count runes.
	limit := len(after)
	if caret >= 0 {
		for i := range after {
			if caret == 0 {
				limit = i
				break
			}
			caret--
		}
	}
	start := 0
	for start < min(len(before), limit) && before[start] == after[start] {
		start++
	}
	for start > 0 && start < len(before) && !utf8.RuneStart(before[start]) {
		start--
	}
	end, tail := len(before), len(after)
	for end > start && tail > start && before[end-1] == after[tail-1] {
		end--
		tail--
	}
	for end < len(before) && !utf8.RuneStart(before[end]) {
		end++
		tail++
	}
	// A programmatic replacement may leave the old selection in place.
	for start < min(end, tail) && before[start] == after[start] {
		start++
	}
	for start > 0 && start < len(before) && !utf8.RuneStart(before[start]) {
		start--
	}
	pos := 0
	// A deletion followed by typing at the same boundary should retain
	// the erased run's properties, not extend an adjacent hyperlink.
	prefer := -1
	if start == end && d.deletedAt == start {
		prefer = d.deletedRun - 1
	}
	d.deletedRun = 0
	inserted := false
	for i, r := range a.runs {
		old := d.values[i]
		next := pos + len(old)
		left := min(len(old), max(0, start-pos))
		right := min(len(old), max(0, end-pos))
		v := old[:left]
		if !inserted && (i == prefer || prefer < 0 && (next > start || i == len(a.runs)-1 || next == start && r.Local == "t" && end == start)) {
			if tail == start {
				d.deletedRun, d.deletedAt = i+1, start
			}
			v += after[start:tail]
			inserted = true
		}
		d.values[i] = v + old[right:]
		pos = next
	}
}

// Apply returns a rollback for failed validation or a conflicting disk write.
// Keep the draft intact so that retrying it cannot collapse adjacent styles.
func (d *Draft) Apply(p *Package) (func(), error) {
	n, value := d.node, d.text
	if !p.Editable(n) || !utf8.ValidString(value) {
		return nil, errInvalid
	}
	if len(value) > maxXML || strings.Count(value, "\n")+strings.Count(value, "\t") > maxNodes {
		return nil, errLimit
	}
	for _, r := range value {
		if r < 32 && r != '\t' && r != '\n' || r == 0xfffe || r == 0xffff {
			return nil, errInvalid
		}
	}
	a := p.paragraph(n)
	if len(d.values) != len(a.runs) {
		return nil, errInvalid
	}
	prev := Draft{}
	prev.Update(p, n, a.value, -1)
	apply := func(d *Draft) {
		a.value = d.text
		delete(p.changed, n)
		for i, r := range a.runs {
			delete(p.runs, r)
			if d.values[i] != runValue(r) {
				p.runs[r] = d.values[i]
				p.changed[n] = a
			}
		}
		if len(a.runs) == 0 && d.text != a.original {
			p.changed[n] = a
		}
	}
	apply(d)
	return func() { apply(&prev) }, nil
}
func (p *Package) Edit(n *Node, value string) error {
	d := Draft{}
	d.Update(p, n, value, -1)
	_, err := d.Apply(p)
	return err
}

func (p *Package) HasTextChanges() bool { return len(p.changed) > 0 }
