// Package office reads Word and PowerPoint parts without extracting archive
// members to disk, running embedded code or following external references.
package office

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/url"
	"path"
	"strings"
)

const (
	maxExpanded = 96 << 20
	maxXML      = 24 << 20
	maxNodes    = 450000
)

var (
	errInvalid = errors.New("invalid Office document")
	errLimit   = errors.New("Office document exceeds the preview limit")
)

type Package struct {
	Main                string
	ReadOnly            bool
	TracksChanges       bool
	data                []byte
	archive             *zip.Reader
	files               map[string]*zip.File
	parts               map[string]*part
	rels                map[string][]relation
	nodes               int
	paragraphs, changed map[*Node]*paragraph
	runs                map[*Node]string
	fieldRanges         map[string]map[*Node]uint8
}

type part struct {
	raw  []byte
	root *Node
}

type relation struct{ id, kind, target string }

func openArchive(data []byte) (*Package, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(z.File) > 10000 {
		return nil, errLimit
	}
	p := &Package{
		data: data, archive: z,
		files: make(map[string]*zip.File), parts: make(map[string]*part), rels: make(map[string][]relation),
		paragraphs: make(map[*Node]*paragraph), changed: make(map[*Node]*paragraph), runs: make(map[*Node]string),
	}
	remaining := uint64(maxExpanded)
	for _, f := range z.File {
		if f.UncompressedSize64 > remaining {
			return nil, errLimit
		}
		remaining -= f.UncompressedSize64
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		if p.Has(f.Name) || f.Name == "" || path.Clean(f.Name) != f.Name || strings.HasPrefix(f.Name, "/") || strings.HasPrefix(f.Name, "../") || strings.Contains(f.Name, "\\") {
			return nil, errInvalid
		}
		p.files[f.Name] = f
		if strings.HasPrefix(strings.ToLower(f.Name), "_xmlsignatures/") {
			p.ReadOnly = true
		}
	}
	if types, e := p.XML("[Content_Types].xml"); e != nil || types.Local != "Types" {
		return nil, errInvalid
	}
	if _, err = p.XML("_rels/.rels"); err != nil {
		return nil, err
	}
	p.Main = p.RelType("", "officeDocument")
	if p.Main == "" {
		return nil, errInvalid
	}
	_, err = p.XML(p.Main)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func Open(data []byte, ext string) (*Package, error) {
	p, err := openArchive(data)
	if err != nil {
		return nil, err
	}
	root := p.parts[p.Main].root
	switch strings.ToLower(ext) {
	case ".docx":
		if root.Local != "document" || !isWord(root.Space) || root.Child("body") == nil {
			return nil, errInvalid
		}
		settings := p.RelType(p.Main, "settings")
		if settings == "" && p.Has("word/settings.xml") {
			settings = "word/settings.xml"
		}
		if settings != "" {
			n, err := p.XML(settings)
			if err != nil {
				return nil, err
			}
			if protection := n.Find("documentProtection"); protection != nil && !off(protection.Attr("enforcement")) {
				p.ReadOnly = true
			}
			if changes := n.Find("trackRevisions"); changes != nil && !off(changes.Attr("val")) {
				p.ReadOnly, p.TracksChanges = true, true
			}
			if n.Find("writeProtection") != nil {
				p.ReadOnly = true
			}
		}
	case ".pptx":
		if root.Local != "presentation" || !officeNamespace(root.Space, "presentationml") {
			return nil, errInvalid
		}
		if root.Find("modifyVerifier") != nil {
			p.ReadOnly = true
		}
	default:
		return nil, errInvalid
	}
	return p, nil
}

func off(v string) bool {
	switch strings.ToLower(v) {
	case "false", "off", "0":
		return true
	}
	return false
}

func officeNamespace(uri, kind string) bool {
	return uri == "http://schemas.openxmlformats.org/"+kind+"/2006/main" || uri == "http://purl.oclc.org/ooxml/"+kind+"/main"
}

func isWord(uri string) bool { return officeNamespace(uri, "wordprocessingml") }

func (p *Package) Has(name string) bool { return p.files[name] != nil }

func (p *Package) Read(name string) ([]byte, error) {
	f := p.files[name]
	if f == nil {
		return nil, errInvalid
	}
	reader, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, int64(f.UncompressedSize64)+1))
	if err != nil {
		return nil, err
	}
	if uint64(len(data)) != f.UncompressedSize64 {
		return nil, errInvalid
	}
	return data, nil
}

func (p *Package) XML(name string) (*Node, error) {
	if current, ok := p.parts[name]; ok {
		if current == nil {
			return nil, errInvalid
		}
		return current.root, nil
	}
	f := p.files[name]
	if f == nil {
		return nil, errInvalid
	}
	if f.UncompressedSize64 > maxXML {
		return nil, errLimit
	}
	p.parts[name] = nil
	raw, err := p.Read(name)
	if err != nil {
		return nil, err
	}
	root, err := parse(name, raw, &p.nodes)
	if err != nil {
		return nil, err
	}
	p.parts[name] = &part{raw, root}
	return root, nil
}

func (p *Package) relationships(name string) []relation {
	if refs, ok := p.rels[name]; ok {
		return refs
	}
	p.rels[name] = nil
	target := "_rels/.rels"
	if name != "" {
		target = path.Join(path.Dir(name), "_rels", path.Base(name)+".rels")
	}
	if !p.Has(target) {
		return nil
	}
	root, err := p.XML(target)
	if err != nil {
		p.ReadOnly = true
		return nil
	}
	for _, n := range root.All("Relationship") {
		if strings.EqualFold(n.Attr("TargetMode"), "External") {
			continue
		}
		u, err := url.Parse(n.Attr("Target"))
		if err != nil || u.IsAbs() || u.Host != "" || u.Path == "" {
			continue
		}
		resolved := u.Path
		if !path.IsAbs(resolved) {
			resolved = path.Join(path.Dir(name), resolved)
		}
		resolved = strings.TrimPrefix(path.Clean(resolved), "/")
		if strings.HasPrefix(resolved, "../") {
			continue
		}
		kind := path.Base(n.Attr("Type"))
		if kind == "origin" && strings.Contains(n.Attr("Type"), "digital-signature") {
			p.ReadOnly = true
		}
		p.rels[name] = append(p.rels[name], relation{n.Attr("Id"), kind, resolved})
	}
	return p.rels[name]
}

func (p *Package) Rel(name, id string) string {
	if id != "" {
		for _, r := range p.relationships(name) {
			if r.id == id {
				return r.target
			}
		}
	}
	return ""
}

func (p *Package) RelType(name, kind string) string {
	for _, r := range p.relationships(name) {
		if r.kind == kind {
			return r.target
		}
	}
	return ""
}
