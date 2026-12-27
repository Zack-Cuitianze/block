package app

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

// YAML marks count Unicode code points, whereas the editor uses byte offsets.
// Visit marks in source order so even a long single-line flow sequence is linear.
type yamlReader struct {
	*configReader
	offset, line, column int
}

func (r *configReader) readYAML() bool {
	limits := loaderlimits.New(loaderlimits.DepthFunc(func(depth int, _ *yaml.DepthContext) error {
		if depth > structureMaxDepth {
			r.tooLarge = true
			return errors.New("YAML nesting exceeds preview limit")
		}
		return nil
	}))
	d, err := yaml.NewLoader(strings.NewReader(r.text[r.pos:]), yaml.WithPlugin(limits))
	if err != nil {
		return false
	}
	y := yamlReader{configReader: r, offset: r.pos, line: 1, column: 1}
	for {
		var doc yaml.Node
		err = d.Load(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			if e, ok := errors.AsType[*yaml.LoadError](err); ok {
				r.badLine = e.Mark.Line
			}
			return false
		}
		if len(doc.Content) != 1 || !y.value(doc.Content[0], -1, 0, "YAML") {
			return false
		}
	}
	if len(r.roots) > 1 {
		for i, id := range r.roots {
			r.nodes[id].name += " #" + strconv.Itoa(i+1)
		}
	}
	return true
}

func (y *yamlReader) seek(n *yaml.Node) bool {
	for y.offset < len(y.text) && (y.line < n.Line || y.line == n.Line && y.column < n.Column) {
		c, w := utf8.DecodeRuneInString(y.text[y.offset:])
		y.offset += w
		switch c {
		case '\r', '\n', '\u0085', '\u2028', '\u2029':
			if c == '\r' && y.offset < len(y.text) && y.text[y.offset] == '\n' {
				y.offset++
			}
			y.line++
			y.column = 1
		default:
			y.column++
		}
	}
	y.pos = y.offset
	// A final empty document (just "---") has a virtual line at EOF.
	if y.offset == len(y.text) && n.Kind == yaml.ScalarNode && n.Value == "" {
		return true
	}
	return y.line == n.Line && y.column == n.Column
}

func (y *yamlReader) value(n *yaml.Node, parent, depth int, name string) bool {
	if !y.seek(n) {
		return false
	}
	id := y.addNode(parent, depth, name)
	if id < 0 {
		return false
	}
	y.nodes[id].array = n.Kind == yaml.SequenceNode
	pos := y.bodyStart(n)
	end := pos
	switch n.Kind {
	case yaml.AliasNode:
		// Don't expand aliases. A target can even refer back to itself.
		end += 1 + len(n.Value)
	case yaml.ScalarNode:
		end = y.scalarEnd(n, pos)
	case yaml.SequenceNode, yaml.MappingNode:
		// A flow sequence may contain unbraced mappings, as in [a: 1, b: 2].
		flow := n.Style&yaml.FlowStyle != 0 && pos < len(y.text) && (y.text[pos] == '{' || y.text[pos] == '[')
		if flow {
			end++
		}
		for i := 0; i < len(n.Content); i++ {
			key := ""
			if n.Kind == yaml.MappingNode {
				k := n.Content[i]
				if !y.seek(k) || i+1 >= len(n.Content) {
					return false
				}
				i++
				key = k.Value
				if k.Kind != yaml.ScalarNode {
					start := y.pos
					if !y.seek(n.Content[i]) {
						return false
					}
					key = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(y.text[start:y.pos]), ":"))
				} else if k.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
					keyEnd := y.scalarEnd(k, y.bodyStart(k))
					if keyEnd < y.pos {
						return false
					}
					key = y.text[y.pos:keyEnd]
				}
			}
			child := len(y.nodes)
			if !y.value(n.Content[i], id, depth+1, key) {
				return false
			}
			end = y.nodes[child].end
		}
		if flow {
			end = y.skipSpace(end)
			if end < len(y.text) && y.text[end] == ',' {
				end = y.skipSpace(end + 1)
			}
			close := byte('}')
			if y.text[pos] == '[' {
				close = ']'
			}
			if end >= len(y.text) || y.text[end] != close {
				return false
			}
			end++
		}
	default:
		return false
	}
	if end < y.nodes[id].start || end > len(y.text) {
		return false
	}
	y.nodes[id].end = end
	return true
}

// Include tags and anchors in the copied range, but start scanning the
// scalar after them. An empty anchored value ends at its last property.
func (y *yamlReader) bodyStart(n *yaml.Node) int {
	pos := y.pos
	hasAnchor, hasTag := n.Anchor != "", n.Style&yaml.TaggedStyle != 0
	for pos < len(y.text) && (y.text[pos] == '!' || y.text[pos] == '&') {
		if y.text[pos] == '&' {
			hasAnchor = false
		} else {
			hasTag = false
		}
		if strings.HasPrefix(y.text[pos:], "!<") {
			i := strings.IndexByte(y.text[pos:], '>')
			if i < 0 {
				return len(y.text)
			}
			pos += i + 1
		} else {
			i := strings.IndexAny(y.text[pos:], " \t,[]{}"+yamlBreaks)
			if i < 0 {
				return len(y.text)
			}
			pos += i
		}
		if !hasAnchor && !hasTag && n.Kind == yaml.ScalarNode && n.Value == "" && n.Style&^yaml.TaggedStyle == 0 {
			break
		}
		pos = y.skipSpace(pos)
	}
	return pos
}

// YAML nodes carry only a start mark. Locate the end of a scalar against
// the original snapshot, never by using the length of a decoded string.
func (y *yamlReader) scalarEnd(n *yaml.Node, pos int) int {
	if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		if pos >= len(y.text) || (y.text[pos] != '"' && y.text[pos] != '\'') {
			return -1
		}
		quote := y.text[pos]
		for i := pos + 1; i < len(y.text); i++ {
			switch {
			case quote == '"' && y.text[i] == '\\':
				i++
			case quote == '\'' && y.text[i] == '\'' && i+1 < len(y.text) && y.text[i+1] == '\'':
				i++
			case y.text[i] == quote:
				return i + 1
			}
		}
		return -1
	}
	block := n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0
	if block {
		// The first line can contain a chomping indicator and a comment.
		i := strings.IndexAny(y.text[pos:], yamlBreaks)
		if i < 0 {
			return len(y.text)
		}
		pos += i
	}
	// Plain and block scalars preserve non-whitespace verbatim. Folding,
	// indentation, line endings and chomping can change the whitespace.
	for _, c := range n.Value {
		if yamlSpace(c) {
			continue
		}
		for pos < len(y.text) {
			r, size := utf8.DecodeRuneInString(y.text[pos:])
			if !yamlSpace(r) {
				break
			}
			pos += size
		}
		r, size := utf8.DecodeRuneInString(y.text[pos:])
		if pos == len(y.text) || r != c {
			return -1
		}
		pos += size
	}
	if block {
		// Include trailing spaces and empty lines, leaving the line break before
		// the next field in place if the selected value is replaced.
		end := pos
		for i, c := range y.text[pos:] {
			if !yamlSpace(c) {
				break
			}
			if c != ' ' && c != '\t' && !(c == '\n' && i > 0 && y.text[pos+i-1] == '\r') {
				end = pos + i
			}
			if pos+i+utf8.RuneLen(c) == len(y.text) {
				return len(y.text)
			}
		}
		return end
	}
	return pos
}

const yamlBreaks = "\r\n\u0085\u2028\u2029"

func yamlSpace(c rune) bool { return c == ' ' || c == '\t' || strings.ContainsRune(yamlBreaks, c) }

func (y *yamlReader) skipSpace(pos int) int {
	for pos < len(y.text) {
		c, size := utf8.DecodeRuneInString(y.text[pos:])
		if c == '#' {
			i := strings.IndexAny(y.text[pos:], yamlBreaks)
			if i < 0 {
				return len(y.text)
			}
			pos += i
		} else if yamlSpace(c) {
			pos += size
		} else {
			break
		}
	}
	return pos
}
