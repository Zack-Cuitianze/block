package office

import "bytes"

const (
	fieldBefore uint8 = 1 << iota
	fieldAfter
)

// Complex fields (for example a table of contents) can span paragraphs and
// tables. An interior paragraph often has no field markers of its own.
// Follow the field depth in document order once per immutable XML part;
// text boxes, footnotes, endnotes and comments each have their own story.
func (p *Package) complexFieldEdges(n *Node) uint8 {
	if n == nil || !isWord(n.Space) {
		return 0
	}
	if p.fieldRanges == nil {
		p.fieldRanges = make(map[string]map[*Node]uint8)
	}
	if cached, ok := p.fieldRanges[n.Part]; ok {
		return cached[n]
	}
	ranges := make(map[*Node]uint8)
	p.fieldRanges[n.Part] = ranges
	root := p.parts[n.Part]
	if root == nil || !bytes.Contains(root.raw, []byte("fldChar")) {
		return 0
	}
	var visit func(*Node, *int)
	visit = func(cur *Node, depth *int) {
		if cur.Local == "Fallback" && cur.Space == "http://schemas.openxmlformats.org/markup-compatibility/2006" {
			return
		}
		word := isWord(cur.Space)
		if word {
			switch cur.Local {
			case "del", "moveFrom", "pPr", "rPr", "tblPr", "trPr", "tcPr", "sectPr":
				// These subtrees do not participate in the live field story.
				// A body child (including the last section marker) can
				// still be an unsafe insertion point.
				if *depth > 0 && cur.parent != nil && cur.parent.Local == "body" {
					ranges[cur] = fieldBefore | fieldAfter
				}
				return
			case "txbxContent", "footnote", "endnote", "comment":
				local := 0
				depth = &local
			}
		}
		var edges uint8
		if *depth > 0 {
			edges = fieldBefore
		}
		if word && cur.Local == "fldChar" {
			switch cur.Attr("fldCharType") {
			case "begin":
				*depth++
			case "end":
				if *depth > 0 {
					*depth--
				}
			}
		}
		for _, child := range cur.Children {
			visit(child, depth)
		}
		if *depth > 0 {
			edges |= fieldAfter
		}
		if word && edges != 0 && (cur.Local == "p" || cur.Local == "tbl" || cur.Local == "body" || cur.parent != nil && cur.parent.Local == "body") {
			ranges[cur] = edges
		}
	}
	depth := 0
	visit(root.root, &depth)
	return ranges[n]
}

// A node crossing a complex field boundary cannot be edited independently,
// even when all of its own text runs look like ordinary paragraphs.
func (p *Package) ComplexFieldCrossing(n *Node) bool {
	return p.complexFieldEdges(n) != 0
}

// Inserting a block before n would split an existing field's result.
func (p *Package) ComplexFieldBefore(n *Node) bool {
	return p.complexFieldEdges(n)&fieldBefore != 0
}

// Appending inside an unclosed field would also change its result.
func (p *Package) ComplexFieldAfter(n *Node) bool {
	return p.complexFieldEdges(n)&fieldAfter != 0
}
