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

// Edit retains the original styling on the unchanged prefix and suffix.
// Replacement text inherits the first affected run's style. A reverted edit
// removes the patch entirely, including when the original paragraph was empty.
func (p *Package) Edit(n *Node, value string) error {
	if !p.Editable(n) || !utf8.ValidString(value) {
		return errInvalid
	}
	if len(value) > maxXML || strings.Count(value, "\n")+strings.Count(value, "\t") > maxNodes {
		return errLimit
	}
	for _, r := range value {
		if r < 32 && r != '\t' && r != '\n' || r == 0xfffe || r == 0xffff {
			return errInvalid
		}
	}
	a := p.paragraph(n)
	a.value = value
	for _, r := range a.runs {
		delete(p.runs, r)
	}
	if value == a.original {
		delete(p.changed, n)
		return nil
	}
	p.changed[n] = a
	before, after := a.original, value
	start := 0
	for start < min(len(before), len(after)) && before[start] == after[start] {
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
	pos := 0
	inserted := false
	for i, r := range a.runs {
		old := runValue(r)
		next := pos + len(old)
		left := min(len(old), max(0, start-pos))
		right := min(len(old), max(0, end-pos))
		v := old[:left]
		if !inserted && (next > start || i == len(a.runs)-1 || next == start && r.Local == "t" && end == start) {
			v += after[start:tail]
			inserted = true
		}
		v += old[right:]
		if v != old {
			p.runs[r] = v
		}
		pos = next
	}
	return nil
}
