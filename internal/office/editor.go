package office

import (
	"bytes"
	"path"
	"slices"
	"strings"
)

// Editor describes one operation on the immutable document tree. Layout and
// text edits share the same original byte offsets until the new file validates.
type Editor struct {
	pkg            *Package
	parts, removed map[string]bool
	added          map[string][]byte
	changes        map[*Node]*nodeChange
	omit           map[*Node]bool
	anchor         *Node
	offset         int
	err            error
}
type nodeChange struct {
	filled  bool
	name    string
	attrs   map[string]*string
	scope   map[string]string // inherited namespaces preserved on reparenting
	text    *string
	inserts map[*Node][]insertion
}
type insertion struct {
	node *Node
	raw  string
}

func (n *Node) Parent() *Node {
	if n == nil {
		return nil
	}
	return n.parent
}

// Layout also returns a position resolver for the selected paragraph. Text and
// paragraph indices cannot identify a relocated duplicate paragraph.
func (p *Package) Layout(anchor *Node, apply func(*Editor)) ([]byte, func(*Package) *Node, error) {
	if p.ReadOnly || apply == nil {
		return nil, nil, errInvalid
	}
	e := &Editor{pkg: p, parts: map[string]bool{}, removed: map[string]bool{}, added: map[string][]byte{}, changes: map[*Node]*nodeChange{}, omit: map[*Node]bool{}, anchor: anchor, offset: -1}
	apply(e)
	if e.err != nil {
		return nil, nil, e.err
	}
	if anchor != nil && !e.removed[anchor.Part] {
		e.parts[anchor.Part] = true
	}
	data, err := p.rewrite(e)
	if err != nil {
		return nil, nil, err
	}
	return data, func(next *Package) *Node {
		if anchor == nil || e.offset < 0 {
			return nil
		}
		part := next.parts[anchor.Part]
		if part == nil {
			return nil
		}
		n := part.root
		for n != nil && n.start < e.offset {
			i, _ := slices.BinarySearchFunc(n.Children, e.offset, func(n *Node, pos int) int { return n.end - pos - 1 })
			if i == len(n.Children) {
				return nil
			}
			n = n.Children[i]
		}
		if n != nil && n.start == e.offset && n.Local == anchor.Local {
			return n
		}
		return nil
	}, nil
}
func (e *Editor) Fail(err error) {
	if e.err == nil {
		e.err = err
	}
}
func (e *Editor) change(n *Node) *nodeChange {
	if c := e.changes[n]; c != nil {
		return c
	}
	if n == nil || e.pkg.parts[n.Part] == nil {
		e.Fail(errInvalid)
		return &nodeChange{}
	}
	c := &nodeChange{}
	e.changes[n] = c
	e.parts[n.Part] = true
	return c
}
func (e *Editor) SetAttr(n *Node, name, value string) { e.attr(n, name, &value) }
func (e *Editor) RemoveAttr(n *Node, name string)     { e.attr(n, name, nil) }
func (e *Editor) attr(n *Node, name string, value *string) {
	c := e.change(n)
	if c.attrs == nil {
		c.attrs = map[string]*string{}
	}
	c.attrs[name] = value
}
func (e *Editor) Rename(n *Node, name string) { e.change(n).name = name }
func (e *Editor) SetText(n *Node, value string) {
	if n == nil || len(n.Children) > 0 {
		e.Fail(errInvalid)
		return
	}
	e.change(n).text = &value
}
func (e *Editor) Delete(n *Node) {
	if n == nil {
		return
	}
	if n.parent == nil {
		e.Fail(errInvalid)
		return
	}
	e.change(n.parent)
	e.omit[n] = true
}
func (e *Editor) insert(parent, before *Node, ins insertion) {
	if parent == nil || before != nil && before.parent != parent {
		e.Fail(errInvalid)
		return
	}
	c := e.change(parent)
	if c.inserts == nil {
		c.inserts = map[*Node][]insertion{}
	}
	c.inserts[before] = append(c.inserts[before], ins)
}
func (e *Editor) Move(n, parent, before *Node) {
	if n == nil || parent == nil || parent.Part != n.Part || e.omit[n] {
		e.Fail(errInvalid)
		return
	}
	for v := parent; v != nil; v = v.parent {
		if v == n {
			e.Fail(errInvalid)
			return
		}
	}
	if n != before {
		if n.parent != parent {
			// A moved section member or timing subtree may use vendor
			// prefixes inherited from its original parent. Reparenting
			// bytes without those bindings can silently change unknown XML.
			if scope := movedScope(n, parent); len(scope) > 0 {
				e.change(n).scope = scope
			}
		}
		e.Delete(n)
		e.insert(parent, before, insertion{node: n})
	}
}
func (e *Editor) InsertXML(parent, before *Node, raw string) {
	e.insert(parent, before, insertion{raw: raw})
}
func (e *Editor) Insert(parent, before *Node, name string) *Node {
	if parent == nil {
		e.Fail(errInvalid)
		return nil
	}
	prefix, local := splitName(name)
	n := &Node{Local: local, Space: e.namespace(prefix), parent: parent, Part: parent.Part}
	e.change(n).name = name
	e.insert(parent, before, insertion{node: n})
	return n
}
func (e *Editor) Append(parent *Node, name string) *Node { return e.Insert(parent, nil, name) }
func (e *Editor) Ensure(parent *Node, name string, before ...string) *Node {
	if parent == nil {
		e.Fail(errInvalid)
		return nil
	}
	pref, local := splitName(name)
	matches := func(n *Node) bool {
		return n != nil && n.Local == local && (pref == "" || e.namespace(pref) == n.Space) && !e.omit[n]
	}
	var at *Node
	for _, n := range parent.Children {
		if matches(n) {
			return n
		}
		if at == nil && slices.Contains(before, n.Local) {
			at = n
		}
	}
	if c := e.changes[parent]; c != nil {
		for _, list := range c.inserts {
			for _, i := range list {
				if matches(i.node) {
					return i.node
				}
			}
		}
	}
	return e.Insert(parent, at, name)
}
func (e *Editor) AddPart(name string, data []byte) {
	if e.pkg.Has(name) || e.added[name] != nil || name == "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || strings.Contains(name, "\\") || path.Clean(name) != name || len(data) > maxXML {
		e.Fail(errInvalid)
		return
	}
	e.added[name] = data
}
func (e *Editor) RemovePart(name string) {
	if !e.pkg.Has(name) || name == e.pkg.Main {
		e.Fail(errInvalid)
		return
	}
	e.removed[name] = true
}

func splitName(name string) (string, string) {
	if prefix, local, ok := strings.Cut(name, ":"); ok {
		return prefix, local
	}
	return "", name
}
func (e *Editor) namespace(prefix string) string {
	if prefix == "" {
		return ""
	}
	if prefix == "xml" {
		return "http://www.w3.org/XML/1998/namespace"
	}
	strict := strings.HasPrefix(e.pkg.parts[e.pkg.Main].root.Space, "http://purl.oclc.org/")
	space := map[string]string{"c": "drawingml/chart", "x": "spreadsheetml/main", "w": "wordprocessingml/main", "p": "presentationml/main", "a": "drawingml/main", "wp": "drawingml/wordprocessingDrawing", "r": "officeDocument/relationships", "pic": "drawingml/picture"}[prefix]
	if strict {
		return "http://purl.oclc.org/ooxml/" + space
	}
	return "http://schemas.openxmlformats.org/" + strings.Replace(space, "/", "/2006/", 1)
}
func binding(n *Node, prefix string) string {
	for ; n != nil; n = n.parent {
		for _, a := range n.attrs {
			if a.Name.Space == "xmlns" && a.Name.Local == prefix {
				return a.Value
			}
		}
	}
	return ""
}

// Resolve declarations by nearest scope, including an empty default namespace.
func namespaceScope(n *Node, parents bool) map[string]string {
	scope := make(map[string]string)
	for ; n != nil; n = n.parent {
		for _, a := range n.attrs {
			prefix := a.Name.Local
			switch {
			case a.Name.Space == "xmlns":
			case a.Name.Space == "" && prefix == "xmlns":
				prefix = ""
			default:
				continue
			}
			if _, ok := scope[prefix]; !ok {
				scope[prefix] = a.Value
			}
		}
		if !parents {
			break
		}
	}
	return scope
}

func movedScope(n, parent *Node) map[string]string {
	origin, target := namespaceScope(n.parent, true), namespaceScope(parent, true)
	local := namespaceScope(n, false)
	needed := make(map[string]string)
	// The old parent can have no default namespace while the new one
	// supplies one. Explicitly reset it rather than requalifying children.
	if _, ok := origin[""]; !ok {
		origin[""] = ""
	}
	for prefix, uri := range origin {
		if _, ok := local[prefix]; !ok && uri != target[prefix] {
			needed[prefix] = uri
		}
	}
	return needed
}

// Keep the spelling, escaping and whitespace of untouched attributes, even
// when the document uses custom prefixes or the strict OOXML namespace.
func (e *Editor) start(n *Node, raw []byte, c *nodeChange) (string, string) {
	name := c.name
	var tail string
	if n.end != 0 {
		original := qualified(n, raw)
		if name == "" {
			name = original
		}
		tail = startTag(n, raw)[1+len(original):]
	}
	attrs := make(map[string]*string, len(c.attrs))
	for k, v := range c.attrs {
		attrs[k] = v
	}
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(name)
	for _, a := range n.attrs {
		i := strings.IndexByte(tail, '=')
		if i < 0 {
			e.Fail(errInvalid)
			return "", ""
		}
		j := strings.IndexAny(tail[i+1:], "\"'") + i + 1
		if j <= i {
			e.Fail(errInvalid)
			return "", ""
		}
		end := j + 2 + strings.IndexByte(tail[j+1:], tail[j])
		if end <= j+1 {
			e.Fail(errInvalid)
			return "", ""
		}
		replaced := false
		for k, v := range attrs {
			prefix, local := splitName(k)
			if a.Name.Local == local && a.Name.Space == e.namespace(prefix) {
				replaced = true
				delete(attrs, k)
				if v != nil {
					b.WriteString(tail[:j+1])
					b.WriteString(escaped(*v))
					b.WriteByte(tail[j])
				}
				break
			}
		}
		if !replaced {
			b.WriteString(tail[:end])
		}
		tail = tail[end:]
	}
	b.WriteString(tail)
	declared := map[string]bool{}
	var prefixes []string
	for prefix := range c.scope {
		prefixes = append(prefixes, prefix)
	}
	slices.Sort(prefixes)
	for _, prefix := range prefixes {
		declared[prefix] = true
		b.WriteString(" xmlns")
		if prefix != "" {
			b.WriteString(":" + prefix)
		}
		b.WriteString("=\"" + escaped(c.scope[prefix]) + "\"")
	}
	declare := func(key string) {
		pref, _ := splitName(key)
		if pref == "" || pref == "xml" || declared[pref] {
			return
		}
		declared[pref] = true
		uri := e.namespace(pref)
		if binding(n, pref) != uri {
			b.WriteString(" xmlns:" + pref + "=\"" + uri + "\"")
		}
	}
	if c.name != "" {
		declare(c.name)
	}
	var keys []string
	for k, v := range attrs {
		if v != nil {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		declare(k)
		b.WriteString(" " + k + "=\"" + escaped(*attrs[k]) + "\"")
	}
	return b.String(), name
}

func (e *Editor) write(b *bytes.Buffer, n *Node, depth int) {
	if e.err != nil {
		return
	}
	if depth > 128 || b.Len() > maxXML {
		e.Fail(errLimit)
		return
	}
	raw := e.pkg.parts[n.Part].raw
	if n == e.anchor {
		e.offset = e.pkg.parts[n.Part].root.start + b.Len()
	}
	if ch := e.changes[n]; n.Local == "t" && ch != nil && ch.text != nil {
		if n.end == 0 {
			if isWord(n.Space) {
				b.WriteString(wordText(*ch.text, " xmlns=\""+n.Space+"\""))
				return
			}
		} else {
			data, err := replaceRun(n, raw, *ch.text)
			if err != nil {
				e.Fail(err)
				return
			}
			b.Write(data)
			return
		}
	}
	if value, ok := e.pkg.runs[n]; ok {
		data, err := replaceRun(n, raw, value)
		if err != nil {
			e.Fail(err)
			return
		}
		b.Write(data)
		return
	}
	c := e.changes[n]
	if c == nil {
		c = &nodeChange{}
	}
	a := e.pkg.changed[n]
	empty := !c.filled && a != nil && len(a.runs) == 0
	if n.content == n.end && c.text == nil && len(c.inserts) == 0 && !empty {
		if c.name == "" && len(c.attrs) == 0 && len(c.scope) == 0 {
			b.Write(raw[n.start:n.end])
			return
		}
		open, _ := e.start(n, raw, c)
		b.WriteString(open + "/>")
		return
	}
	var closeTag string
	if c.name != "" || len(c.attrs) != 0 || len(c.scope) != 0 || n.content == n.end {
		open, name := e.start(n, raw, c)
		b.WriteString(open + ">")
		closeTag = "</" + name + ">"
	} else {
		b.Write(raw[n.start:n.content])
	}
	ins := func(at *Node) {
		for _, item := range c.inserts[at] {
			if item.node != nil {
				e.write(b, item.node, depth+1)
			} else {
				b.WriteString(item.raw)
			}
		}
	}
	if c.text != nil {
		b.WriteString(escaped(*c.text))
	} else {
		last := n.content
		for _, child := range n.Children {
			b.Write(raw[last:child.start])
			ins(child)
			if empty && child.Local == "endParaRPr" {
				b.WriteString(newRuns(n.Space, a.value))
				empty = false
			}
			if !e.omit[child] {
				e.write(b, child, depth+1)
			}
			last = child.end
		}
		if n.close > last {
			b.Write(raw[last:n.close])
		}
		ins(nil)
		if empty {
			b.WriteString(newRuns(n.Space, a.value))
		}
	}
	if closeTag != "" {
		b.WriteString(closeTag)
	} else {
		b.Write(raw[n.close:n.end])
	}
}
