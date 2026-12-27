package office

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/richardlehane/mscfb"
)

// ConvertLegacy creates a separate text-only OOXML document. Read only the
// root OLE streams for the current document, never embedded objects or macros.
func ConvertLegacy(data []byte, ext string) ([]byte, error) {
	return convertLegacy(data, ext, false)
}

// ConvertLegacyFormatted builds a separate editable OOXML file without
// launching an external program. Read media only for a formatted copy.
func ConvertLegacyFormatted(data []byte, ext string) ([]byte, error) {
	return convertLegacy(data, ext, true)
}

func convertLegacy(data []byte, ext string, formatted bool) (out []byte, err error) {
	defer func() {
		if recover() != nil {
			out, err = nil, errInvalid
		}
	}()
	r, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	parts := make(map[string][]byte)
	budget := int64(len(data))
	for _, f := range r.File {
		if len(f.Path) != 0 {
			continue
		}
		switch f.Name {
		case "WordDocument", "0Table", "1Table", "PowerPoint Document", "Current User":
		case "Pictures", "Data":
			if !formatted {
				continue
			}
		case "EncryptedPackage", "EncryptionInfo":
			return nil, errInvalid
		default:
			continue
		}
		if f.Size < 0 || f.Size > budget || parts[f.Name] != nil {
			return nil, errInvalid
		}
		v, err := io.ReadAll(io.LimitReader(f, f.Size))
		if err != nil || int64(len(v)) != f.Size {
			return nil, errInvalid
		}
		budget -= f.Size
		parts[f.Name] = v
	}
	switch strings.ToLower(ext) {
	case ".doc":
		if formatted {
			return legacyFormattedWord(parts)
		}
		return legacyWord(parts)
	case ".ppt":
		if formatted {
			return legacyFormattedPresentation(parts)
		}
		return legacyPresentation(parts["Current User"], parts["PowerPoint Document"])
	}
	return nil, errInvalid
}

var legacyLE = binary.LittleEndian

func legacyString(chars []uint16) (string, error) {
	// A surrogate pair can cross adjacent text pieces. Validate after joining.
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		if c == 0xfffe || c == 0xffff || c == 0 {
			return "", errInvalid
		}
		if utf16.IsSurrogate(rune(c)) {
			i++
			if i == len(chars) || utf16.DecodeRune(rune(c), rune(chars[i])) == '\ufffd' {
				return "", errInvalid
			}
		}
	}
	return string(utf16.Decode(chars)), nil
}

const legacyRelNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"

// Only fixed paths, namespaces and numerical IDs are passed to these helpers.
func legacyRel(id int, kind, target string) string {
	return fmt.Sprintf(`<Relationship Id="rId%d" Type="%s/%s" Target="%s"/>`, id, legacyRelNS, kind, target)
}

func legacyRels(body string) string {
	return `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + body + `</Relationships>`
}

type legacyArchive struct {
	buf          bytes.Buffer
	z            *zip.Writer
	types        strings.Builder
	total, nodes int
	err          error
}

func (a *legacyArchive) add(name, kind, xml string) {
	if a.err != nil {
		return
	}
	if a.z == nil {
		a.z = zip.NewWriter(&a.buf)
		a.types.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`)
	}
	a.total += len(xml)
	// Every generated part is markup with escaped text, no comments or
	// processing instructions. Include optional notes and themes in the
	// node budget before a viewer could omit an oversized optional part.
	a.nodes += strings.Count(xml, "<") - strings.Count(xml, "</")
	if a.total > maxExpanded || len(xml) > maxXML || a.nodes > maxNodes {
		a.err = errLimit
		return
	}
	if kind != "" {
		fmt.Fprintf(&a.types, `<Override PartName="/%s" ContentType="application/vnd.openxmlformats-officedocument.%s+xml"/>`, name, kind)
	}
	w, err := a.z.Create(name)
	if err == nil {
		_, err = io.WriteString(w, xml)
	}
	a.err = err
}

func (a *legacyArchive) finish(main string) ([]byte, error) {
	a.add("_rels/.rels", "", legacyRels(legacyRel(1, "officeDocument", main)))
	a.add("[Content_Types].xml", "", a.types.String()+"</Types>")
	if a.err != nil {
		return nil, a.err
	}
	if err := a.z.Close(); err != nil {
		return nil, err
	}
	return a.buf.Bytes(), nil
}
