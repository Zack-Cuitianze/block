package office

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// Byte offsets allow a save to leave unknown namespaces, attributes, and
// extensions exactly where the authoring application put them.
type Node struct {
	Local, Space, Part, Text   string
	Children                   []*Node
	attrs                      []xml.Attr
	parent                     *Node
	start, content, close, end int
}

func parse(name string, raw []byte, count *int) (*Node, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var root, current *Node
	depth := 0
	var text strings.Builder
	flush := func() {
		if current != nil && len(current.Children) == 0 && text.Len() != 0 {
			current.Text = text.String()
		}
		text.Reset()
	}
	for {
		start := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		switch token := tok.(type) {
		case xml.StartElement:
			flush()
			depth++
			*count++
			if depth > 128 || *count > maxNodes {
				return nil, errLimit
			}
			n := &Node{Local: token.Name.Local, Space: token.Name.Space, Part: name, attrs: token.Attr, parent: current, start: start, content: end}
			if current != nil {
				current.Children = append(current.Children, n)
			} else if root == nil {
				root = n
			} else {
				return nil, errInvalid
			}
			current = n
		case xml.CharData:
			if current == nil {
				if len(bytes.TrimSpace(bytes.TrimPrefix(token, []byte{0xef, 0xbb, 0xbf}))) != 0 {
					return nil, errInvalid
				}
			} else if len(current.Children) == 0 {
				text.Write(token)
			}
		case xml.EndElement:
			flush()
			if current == nil {
				return nil, errInvalid
			}
			current.close, current.end = start, end
			current = current.parent
			depth--
		case xml.Directive:
			return nil, errInvalid
		}
	}
	if root == nil || current != nil {
		return nil, errInvalid
	}
	return root, nil
}

func (n *Node) Attr(local string) string {
	var value string
	if n != nil {
		for _, a := range n.attrs {
			if a.Name.Local == local {
				if a.Name.Space == "" {
					return a.Value
				}
				value = a.Value
			}
		}
	}
	return value
}

func (n *Node) RelID() string {
	if n != nil {
		for _, a := range n.attrs {
			if a.Name.Local == "id" && strings.HasSuffix(a.Name.Space, "/relationships") {
				return a.Value
			}
		}
	}
	return ""
}

func (n *Node) Child(local string) *Node {
	if n != nil {
		for _, c := range n.Children {
			if c.Local == local {
				return c
			}
		}
	}
	return nil
}

func (n *Node) All(local string) []*Node {
	var out []*Node
	if n != nil {
		for _, c := range n.Children {
			if c.Local == local {
				out = append(out, c)
			}
		}
	}
	return out
}

func (n *Node) Find(local string) *Node {
	if n != nil {
		for _, c := range n.Children {
			if c.Local == local {
				return c
			}
			if child := c.Find(local); child != nil {
				return child
			}
		}
	}
	return nil
}

func (n *Node) Descendants(local string) []*Node {
	var out []*Node
	var walk func(*Node)
	walk = func(p *Node) {
		for _, c := range p.Children {
			if c.Local == local {
				out = append(out, c)
			}
			walk(c)
		}
	}
	if n != nil {
		walk(n)
	}
	return out
}
