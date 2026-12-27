package app

import (
	"strconv"
	"strings"
)

// The tree indexes the editor snapshot directly. Never materialize a map or
// encode one back to the document: comments, repeated entries and spelling
// belong to the file, even if the parser could normalize them.
type configReader struct {
	*structureTree
	pos int
}

func parseConfigTree(text, format string) *structureTree {
	r := &configReader{structureTree: &structureTree{text: text}}
	if strings.HasPrefix(text, "\ufeff") {
		r.pos = len("\ufeff")
	}
	var ok bool
	switch format {
	case "TOML":
		ok = r.readTOML()
	case "YAML":
		ok = r.readYAML()
	case "JSONC", "JSON5":
		ok = r.readExtendedJSON(format)
	}
	if !ok {
		if r.tooLarge {
			return &structureTree{tooLarge: true}
		}
		if r.badLine == 0 {
			r.badLine = 1 + strings.Count(text[:min(len(text), r.pos)], "\n")
		}
		return &structureTree{badLine: r.badLine}
	}
	return r.structureTree
}

func (r *configReader) addNode(parent, depth int, name string) int {
	id := len(r.nodes)
	if depth > structureMaxDepth || id >= structureMaxNodes {
		r.tooLarge = true
		return -1
	}
	if parent < 0 {
		r.roots = append(r.roots, id)
	} else {
		if r.nodes[parent].array {
			name = "[" + strconv.Itoa(len(r.nodes[parent].children)) + "]"
		}
		r.nodes[parent].children = append(r.nodes[parent].children, id)
	}
	r.nodes = append(r.nodes, structureNode{name: name, start: r.pos})
	return id
}

// YAML and TOML share whitespace and line comment syntax outside values.
func (r *configReader) skipConfigSpace(pos int) int {
	for pos < len(r.text) {
		switch r.text[pos] {
		case ' ', '\t', '\n', '\r':
			pos++
		case '#':
			i := strings.IndexAny(r.text[pos:], "\r\n")
			if i < 0 {
				return len(r.text)
			}
			pos += i
		default:
			return pos
		}
	}
	return pos
}
