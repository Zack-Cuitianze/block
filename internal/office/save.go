package office

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"path"
	"slices"
	"strings"
)

type patch struct {
	from, to int
	body     []byte
}

// Bytes always patches the immutable input. Repeated edits and undo therefore
// never drift into a different run or rewrite a previously untouched part.
func (p *Package) Bytes() ([]byte, error) {
	if len(p.changed) == 0 {
		return p.data, nil
	}
	if p.ReadOnly {
		return nil, errInvalid
	}
	return p.rewrite(nil)
}

func (p *Package) rewrite(edit *Editor) ([]byte, error) {
	changes := make(map[string][]patch)
	for n, a := range p.changed {
		if edit != nil && edit.parts[n.Part] {
			continue
		}
		raw := p.parts[n.Part].raw
		if len(a.runs) == 0 {
			changes[n.Part] = append(changes[n.Part], insertRun(n, raw, a.value))
			continue
		}
		for _, r := range a.runs {
			value, ok := p.runs[r]
			if !ok {
				continue
			}
			body, err := replaceRun(r, raw, value)
			if err != nil {
				return nil, err
			}
			changes[n.Part] = append(changes[n.Part], patch{r.start, r.end, body})
		}
	}
	if edit != nil {
		for name := range edit.parts {
			root := p.parts[name].root
			var b bytes.Buffer
			edit.write(&b, root, 0)
			if edit.err != nil {
				return nil, edit.err
			}
			changes[name] = []patch{{root.start, root.end, b.Bytes()}}
		}
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	if err := z.SetComment(p.archive.Comment); err != nil {
		return nil, err
	}
	remaining := int64(maxExpanded)
	count := p.nodes
	for _, f := range p.archive.File {
		if edit != nil && edit.removed[f.Name] {
			continue
		}
		list := changes[f.Name]
		if len(list) == 0 {
			remaining -= int64(f.UncompressedSize64)
			if err := z.Copy(f); err != nil {
				return nil, err
			}
			continue
		}
		raw := p.parts[f.Name].raw
		slices.SortFunc(list, func(a, b patch) int { return a.from - b.from })
		var buf bytes.Buffer
		last := 0
		for _, change := range list {
			if change.from < last {
				return nil, errInvalid
			}
			buf.Write(raw[last:change.from])
			buf.Write(change.body)
			if buf.Len() > maxXML {
				return nil, errLimit
			}
			last = change.to
		}
		buf.Write(raw[last:])
		if buf.Len() > maxXML {
			return nil, errLimit
		}
		remaining -= int64(buf.Len())
		// Reject malformed or oversized changes before replacing the disk file.
		count -= nodeCount(p.parts[f.Name].root)
		if _, err := parse(f.Name, buf.Bytes(), &count); err != nil {
			return nil, err
		}
		header := f.FileHeader
		writer, err := z.CreateHeader(&header)
		if err != nil {
			return nil, err
		}
		if _, err = writer.Write(buf.Bytes()); err != nil {
			return nil, err
		}
	}
	if edit != nil {
		for name, data := range edit.added {
			remaining -= int64(len(data))
			switch strings.ToLower(path.Ext(name)) {
			case ".xlsx":
				if !edit.removed[name] {
					return nil, errInvalid
				}
				if _, err := openEmbeddedSheet(data); err != nil {
					return nil, err
				}
			case ".png", ".jpg", ".jpeg", ".gif":
				// Image bytes are validated by the importer, never decoded as XML.
			default:
				if _, err := parse(name, data, &count); err != nil {
					return nil, err
				}
			}
			writer, err := z.Create(name)
			if err != nil {
				return nil, err
			}
			if _, err = writer.Write(data); err != nil {
				return nil, err
			}
		}
	}
	if remaining < 0 {
		return nil, errLimit
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func nodeCount(n *Node) int {
	count := 1
	for _, c := range n.Children {
		count += nodeCount(c)
	}
	return count
}

func qualified(n *Node, raw []byte) string {
	tag := raw[n.start+1 : n.content]
	return string(tag[:bytes.IndexAny(tag, " \n\r\t/>")])
}

func startTag(n *Node, raw []byte) string {
	tag := string(raw[n.start : n.content-1])
	return strings.TrimSuffix(tag, "/")
}

// Generate new elements with an explicit namespace. The original document
// need not use the conventional w: or a: prefixes.
func insertRun(n *Node, raw []byte, value string) patch {
	body := newRuns(n.Space, value)
	at := n.close
	if last := n.Child("endParaRPr"); last != nil {
		at = last.start
	}
	if n.content == n.end {
		return patch{n.start, n.end, []byte(startTag(n, raw) + ">" + body + "</" + qualified(n, raw) + ">")}
	}
	return patch{at, at, []byte(body)}
}

func escaped(value string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}

func newRuns(space, value string) string {
	if value == "" {
		return ""
	}
	open := "<r xmlns=\"" + space + "\">"
	if isWord(space) {
		return open + wordText(value, "") + "</r>"
	}
	return open + "<t>" + strings.ReplaceAll(escaped(value), "&#xA;", "</t></r><br xmlns=\""+space+"\"/>"+open+"<t>") + "</t></r>"
}

func wordText(value, namespace string) string {
	open := "<t" + namespace + " xml:space=\"preserve\">"
	return open + strings.NewReplacer("&#xA;", "</t><br"+namespace+"/>"+open, "&#x9;", "</t><tab"+namespace+"/>"+open).Replace(escaped(value)) + "</t>"
}

func replaceRun(n *Node, raw []byte, value string) ([]byte, error) {
	if n.Local != "t" {
		if value == "" {
			return nil, nil
		}
		if isWord(n.Space) {
			return []byte(wordText(value, " xmlns=\""+n.Space+"\"")), nil
		}
		return []byte(newRuns(n.Space, value)), nil
	}
	tag := startTag(n, raw)
	if isWord(n.Space) && n.Attr("space") == "" {
		tag += " xml:space=\"preserve\""
	}
	close := "</" + qualified(n, raw) + ">"
	text := escaped(value)
	if isWord(n.Space) {
		if int64(strings.Count(value, "\n")+strings.Count(value, "\t"))*int64(len(tag)+len(close)+len(n.Space)+16) > maxXML {
			return nil, errLimit
		}
		text = strings.NewReplacer("&#xA;", close+"<br xmlns=\""+n.Space+"\"/>"+tag+">", "&#x9;", close+"<tab xmlns=\""+n.Space+"\"/>"+tag+">").Replace(text)
	} else if strings.Contains(value, "\n") {
		r := n.parent
		if r.Local != "r" {
			return nil, errInvalid
		}
		properties := ""
		if props := r.Child("rPr"); props != nil {
			properties = string(raw[props.start:props.end])
		}
		br := close + "</" + qualified(r, raw) + "><br xmlns=\"" + n.Space + "\"/>" + startTag(r, raw) + ">" + properties + tag + ">"
		if int64(strings.Count(value, "\n"))*int64(len(br)) > maxXML {
			return nil, errLimit
		}
		text = strings.ReplaceAll(text, "&#xA;", br)
	}
	return []byte(tag + ">" + text + close), nil
}
