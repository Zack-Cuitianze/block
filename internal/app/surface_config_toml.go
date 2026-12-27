package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	ast "github.com/pelletier/go-toml/v2/unstable"
)

// A section occupies one contiguous source range. Keep dotted keys and
// repeated [[tables]] in document order instead of merging disjoint ranges.
func (r *configReader) readTOML() bool {
	base := r.pos
	data := []byte(r.text[base:])
	var p ast.Parser
	p.Reset(data)
	parent, depth := -1, 1
	for p.NextExpression() {
		if parent < 0 {
			parent = r.addNode(-1, 0, "TOML")
			r.nodes[parent].end = len(r.text)
		}
		n := p.Expression()
		r.pos = r.skipConfigSpace(r.pos)
		switch n.Kind {
		case ast.Table, ast.ArrayTable:
			end := tomlKeyEnd(n, base)
			end = len(r.text) - len(strings.TrimLeft(r.text[end:], " \t")) + 1
			if n.Kind == ast.ArrayTable {
				end++
			}
			parent = r.addNode(0, 1, r.text[r.pos:end])
			if parent < 0 {
				return false
			}
			r.pos = end
			depth = 2
		case ast.KeyValue:
			if !r.tomlValue(n, base, parent, depth) {
				return false
			}
		}
		if parent != 0 {
			r.nodes[parent].end = r.pos
		}
	}
	if err := p.Error(); err != nil {
		if e, ok := err.(*ast.ParserError); ok && len(e.Highlight) > 0 {
			r.pos = base + int(p.Range(e.Highlight).Offset)
		}
		return false
	}
	// Validate key and table definitions without retaining a decoded map.
	if err := toml.Unmarshal(data, &struct{}{}); err != nil {
		if e, ok := err.(*toml.DecodeError); ok {
			r.badLine, _ = e.Position()
		}
		return false
	}
	return true
}

func tomlKeyEnd(n *ast.Node, base int) int {
	keys := n.Key()
	end := base
	for keys.Next() {
		raw := keys.Node().Raw
		end = base + int(raw.Offset+raw.Length)
	}
	return end
}

// The TOML AST records the exact spelling of scalars but no end offsets
// for nested arrays and inline tables. Only walk trivia between AST nodes.
func (r *configReader) tomlValue(n *ast.Node, base, parent, depth int) bool {
	key := ""
	if n.Kind == ast.KeyValue {
		end := tomlKeyEnd(n, base)
		key = r.text[base+int(n.Raw.Offset) : end]
		r.pos = r.skipConfigSpace(end)
		if r.pos == len(r.text) || r.text[r.pos] != '=' {
			return false
		}
		r.pos = r.skipConfigSpace(r.pos + 1)
		n = n.Value()
	}
	id := r.addNode(parent, depth, key)
	if id < 0 {
		return false
	}
	if n.Kind == ast.Array || n.Kind == ast.InlineTable {
		r.nodes[id].array = n.Kind == ast.Array
		r.pos++
		children := n.Children()
		for children.Next() {
			r.pos = r.skipConfigSpace(r.pos)
			if !r.tomlValue(children.Node(), base, id, depth+1) {
				return false
			}
			r.pos = r.skipConfigSpace(r.pos)
			if r.pos < len(r.text) && r.text[r.pos] == ',' {
				r.pos++
			}
		}
		r.pos = r.skipConfigSpace(r.pos)
		if r.pos >= len(r.text) || r.text[r.pos] != ']' && r.text[r.pos] != '}' {
			return false
		}
		r.pos++
	} else {
		if !validTOMLScalar(n) {
			return false
		}
		r.pos = base + int(n.Raw.Offset+n.Raw.Length)
	}
	r.nodes[id].end = r.pos
	return true
}

// Unknown fields in the empty struct above skip value decoding. Validate
// ranges at the AST leaf so a large file never needs a second object tree.
func validTOMLScalar(n *ast.Node) bool {
	switch n.Kind {
	case ast.Integer:
		_, err := strconv.ParseInt(string(n.Data), 0, 64)
		return err == nil
	case ast.Float:
		if string(n.Data) == "+nan" || string(n.Data) == "-nan" {
			return true
		}
		_, err := strconv.ParseFloat(string(n.Data), 64)
		return err == nil
	case ast.LocalDate:
		return new(toml.LocalDate).UnmarshalText(n.Data) == nil
	case ast.LocalTime:
		return new(toml.LocalTime).UnmarshalText(n.Data) == nil
	case ast.LocalDateTime:
		return new(toml.LocalDateTime).UnmarshalText(n.Data) == nil
	case ast.DateTime:
		// TOML also accepts offsets written with a space or lowercase t/z.
		var stamp struct{ Value time.Time }
		return toml.Unmarshal(append([]byte("value="), n.Data...), &stamp) == nil
	}
	return true
}
