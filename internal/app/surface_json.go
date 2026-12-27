package app

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Decode tokens in source order. Node identity is the byte range in the
// original snapshot, even for duplicate keys and numbers too large for float64.
func parseJSONTree(text string, lines bool) *structureTree {
	t := &structureTree{text: text}
	raw := strings.TrimPrefix(text, "\ufeff")
	base := len(text) - len(raw)
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	// Keep physical line numbers even across blank JSON Lines records.
	line := 1
	for {
		pos := int(d.InputOffset())
		rest := strings.TrimLeft(raw[pos:], " \r\n\t")
		if rest == "" {
			break
		}
		start := len(raw) - len(rest)
		breaks := strings.Count(raw[pos:start], "\n")
		line += breaks
		if pos > 0 && (!lines || breaks == 0) {
			return &structureTree{badLine: line}
		}
		name := "JSON"
		if lines {
			name = "#" + strconv.Itoa(line)
		}
		t.roots = append(t.roots, len(t.nodes))
		if !t.readJSONValue(d, base, name, 0) {
			if t.tooLarge {
				return &structureTree{tooLarge: true}
			}
			return &structureTree{badLine: line + strings.Count(raw[start:max(start, int(d.InputOffset()))], "\n")}
		}
		breaks = strings.Count(raw[start:int(d.InputOffset())], "\n")
		if lines && breaks != 0 {
			return &structureTree{badLine: line}
		}
		line += breaks
	}
	return t
}

func (t *structureTree) readJSONValue(d *json.Decoder, base int, name string, depth int) bool {
	if len(t.nodes) >= structureMaxNodes || depth > structureMaxDepth {
		t.tooLarge = true
		return false
	}
	start := base + int(d.InputOffset())
	tok, err := d.Token()
	if err != nil {
		return false
	}
	end := base + int(d.InputOffset())
	start = end - len(strings.TrimLeft(t.text[start:end], " \t\r\n:,"))
	id := len(t.nodes)
	t.nodes = append(t.nodes, structureNode{name: name, start: start, end: end})
	open, branch := tok.(json.Delim)
	if !branch {
		return true
	}
	if open != '{' && open != '[' {
		return false
	}
	t.nodes[id].array = open == '['
	for d.More() {
		var key string
		if open == '{' {
			keyStart := base + int(d.InputOffset())
			k, err := d.Token()
			if err != nil {
				return false
			}
			var ok bool
			if key, ok = k.(string); !ok {
				return false
			}
			// Keep escapes visible, especially for tabs and newlines in a key.
			literal := strings.TrimLeft(t.text[keyStart:base+int(d.InputOffset())], " \t\r\n,")
			if strings.Contains(literal, "\\") || strings.TrimSpace(key) != key {
				key = literal
			}
		} else {
			key = "[" + strconv.Itoa(len(t.nodes[id].children)) + "]"
		}
		child := len(t.nodes)
		if !t.readJSONValue(d, base, key, depth+1) {
			return false
		}
		t.nodes[id].children = append(t.nodes[id].children, child)
	}
	if _, err := d.Token(); err != nil {
		return false
	}
	t.nodes[id].end = base + int(d.InputOffset())
	return true
}
