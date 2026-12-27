package app

import (
	"encoding/xml"
	"io"
	"strings"
)

// Keep the original byte ranges, including namespace prefixes, attributes,
// comments and CDATA. Never fetch a DTD or expand user-defined entities.
func parseXMLTree(text string) *structureTree {
	t := &structureTree{text: text}
	raw := strings.TrimPrefix(text, "\ufeff")
	base := len(text) - len(raw)
	d := xml.NewDecoder(strings.NewReader(raw))
	// The source editor has already decoded the file (including UTF-16).
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var stack []int
	hasRoot := false
	invalid := func() *structureTree {
		line, _ := d.InputPos()
		return &structureTree{badLine: line}
	}
	for {
		start := base + int(d.InputOffset())
		tok, err := d.RawToken()
		if err == io.EOF {
			if len(stack) != 0 || !hasRoot && len(t.nodes) > 0 {
				return invalid()
			}
			return t
		}
		if err != nil {
			return invalid()
		}
		end := base + int(d.InputOffset())
		var name string
		var branch bool
		switch v := tok.(type) {
		case xml.StartElement:
			if len(stack) == 0 {
				if hasRoot {
					return invalid()
				}
				hasRoot = true
			}
			if len(v.Attr) > 1 {
				seen := make(map[xml.Name]bool, len(v.Attr))
				for _, attr := range v.Attr {
					if seen[attr.Name] {
						return invalid()
					}
					seen[attr.Name] = true
				}
			}
			name, branch = xmlTag(v.Name), true
		case xml.EndElement:
			// RawToken leaves matching qualified names to the caller.
			if len(stack) == 0 {
				return invalid()
			}
			n := &t.nodes[stack[len(stack)-1]]
			if n.name != xmlTag(v.Name) {
				return invalid()
			}
			n.end = end
			stack = stack[:len(stack)-1]
			continue
		case xml.CharData:
			if strings.Trim(text[start:end], " \t\r\n") == "" {
				continue
			}
			if len(stack) == 0 {
				return invalid()
			}
			name = "#text"
			if strings.HasPrefix(text[start:end], "<![CDATA[") {
				name = "CDATA"
			}
		case xml.Comment:
			name = "#comment"
		case xml.ProcInst:
			name = "?" + v.Target
		case xml.Directive:
			if !hasRoot && strings.HasPrefix(string(v), "DOCTYPE") {
				d.Entity = literalXMLEntities(string(v))
			}
			name = "<!>"
		}
		id := len(t.nodes)
		if id >= structureMaxNodes || len(stack) > structureMaxDepth {
			return &structureTree{tooLarge: true}
		}
		t.nodes = append(t.nodes, structureNode{name: name, start: start, end: end})
		if len(stack) == 0 {
			t.roots = append(t.roots, id)
		} else {
			parent := &t.nodes[stack[len(stack)-1]]
			parent.children = append(parent.children, id)
		}
		if branch {
			stack = append(stack, id)
		}
	}
}

func xmlTag(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

// Accept internal entity *names* without substituting their declarations.
// The tree and clipboard always read their ranges from the original text.
// The inner decoder handles quotes and comments without resolving a DTD.
func literalXMLEntities(doctype string) map[string]string {
	_, body, ok := strings.Cut(doctype, "[")
	if !ok {
		return nil
	}
	body, ok = strings.CutSuffix(strings.TrimSpace(body), "]")
	if !ok {
		return nil
	}
	d := xml.NewDecoder(strings.NewReader(body))
	names := make(map[string]string)
	for {
		tok, err := d.RawToken()
		if err != nil {
			break
		}
		directive, ok := tok.(xml.Directive)
		if !ok {
			continue
		}
		rest, ok := strings.CutPrefix(string(directive), "ENTITY")
		if !ok || len(rest) == 0 || !strings.ContainsRune(" \t\n\r", rune(rest[0])) {
			continue
		}
		rest = strings.TrimSpace(rest)
		i := strings.IndexAny(rest, " \t\n\r")
		if i < 1 || rest[0] == '%' {
			continue
		}
		literal := strings.TrimSpace(rest[i:])
		if len(literal) < 2 || literal[0] != '"' && literal[0] != '\'' || literal[len(literal)-1] != literal[0] {
			continue
		}
		name := rest[:i]
		names[name] = "&" + name + ";"
	}
	return names
}
