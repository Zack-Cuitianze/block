package office

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

func relPart(name string) string {
	if name == "" {
		return "_rels/.rels"
	}
	return path.Join(path.Dir(name), "_rels", path.Base(name)+".rels")
}

// ChangeSlide keeps the slide ID list and the package relationships together.
// A blank slide reuses the current layout, never its notes or embedded data.
func (e *Editor) ChangeSlide(index int, remove bool) error {
	p := e.pkg
	main, err := p.XML(p.Main)
	if err != nil {
		return err
	}
	list := main.Child("sldIdLst")
	ids := list.All("sldId")
	if index < 0 || index >= len(ids) || main.Find("sectionLst") != nil || main.Find("custShowLst") != nil {
		return errInvalid
	}
	rels, err := p.XML(relPart(p.Main))
	if err != nil {
		return err
	}
	types, err := p.XML("[Content_Types].xml")
	if err != nil {
		return err
	}
	if err := e.resizeShowRange(index, len(ids), remove); err != nil {
		return err
	}
	id := ids[index]
	source := p.Rel(p.Main, id.RelID())
	if !p.Has(source) {
		return errInvalid
	}
	if remove {
		if len(ids) < 2 {
			return errInvalid
		}
		if err := e.removeSlide(source, id, types); err != nil {
			return err
		}
		for _, n := range rels.All("Relationship") {
			if n.Attr("Id") == id.RelID() {
				e.Delete(n)
			}
		}
		e.Delete(id)
		return nil
	}
	layout := p.RelType(source, "slideLayout")
	if layout == "" || !p.Has(layout) {
		return errInvalid
	}
	number := 1
	var part string
	for {
		part = path.Join(path.Dir(p.Main), "slides", "slide"+strconv.Itoa(number)+".xml")
		if !p.Has(part) && !p.Has(relPart(part)) {
			break
		}
		number++
	}
	maxID := 255
	for _, x := range ids {
		n, err := strconv.Atoi(x.Attr("id"))
		if err != nil || n < 0 || n >= 2147483647 {
			return errInvalid
		}
		maxID = max(maxID, n)
	}
	used := map[string]bool{}
	for _, n := range rels.All("Relationship") {
		used[n.Attr("Id")] = true
	}
	rid := "rIdBlock"
	for i := 1; used[rid]; i++ {
		rid = "rIdBlock" + strconv.Itoa(i)
	}
	var before *Node
	if index+1 < len(ids) {
		before = ids[index+1]
	}
	n := e.Insert(list, before, "p:sldId")
	e.SetAttr(n, "id", strconv.Itoa(maxID+1))
	e.SetAttr(n, "r:id", rid)
	ns := e.namespace("r")
	// Namespace declarations on package parts may be prefixed or default.
	e.InsertXML(rels, nil, fmt.Sprintf("<Relationship xmlns=%q Id=%q Type=%q Target=\"/%s\"/>", rels.Space, rid, ns+"/slide", escaped(part)))
	e.InsertXML(types, nil, fmt.Sprintf("<Override xmlns=%q PartName=\"/%s\" ContentType=\"application/vnd.openxmlformats-officedocument.presentationml.slide+xml\"/>", types.Space, escaped(part)))
	e.AddPart(part, []byte(fmt.Sprintf("<p:sld xmlns:p=%q xmlns:a=%q xmlns:r=%q><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id=\"1\" name=\"\"/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/></p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>", main.Space, e.namespace("a"), ns)))
	e.AddPart(relPart(part), []byte(fmt.Sprintf("<Relationships xmlns=%q><Relationship Id=\"rId1\" Type=%q Target=\"/%s\"/></Relationships>", rels.Space, ns+"/slideLayout", escaped(layout))))
	return nil
}

// Remove only dependencies unique to the deleted slide. Protect shared
// pictures, master/layout parts, other slides and links from custom content.
func (e *Editor) removeSlide(source string, id, types *Node) error {
	p := e.pkg
	reachable := map[string]bool{"": true}
	queue := []string{""}
	for len(queue) > 0 {
		owner := queue[0]
		queue = queue[1:]
		for _, r := range p.relationships(owner) {
			if r.target == source {
				if owner != p.Main || r.id != id.RelID() {
					return errInvalid
				}
				continue
			}
			if !reachable[r.target] {
				reachable[r.target] = true
				queue = append(queue, r.target)
			}
		}
	}
	queue = []string{source}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if e.removed[name] || reachable[name] || !p.Has(name) {
			continue
		}
		e.RemovePart(name)
		if p.Has(relPart(name)) {
			e.RemovePart(relPart(name))
		}
		for _, r := range p.relationships(name) {
			queue = append(queue, r.target)
		}
	}
	if p.ReadOnly || !e.removed[source] {
		return errInvalid
	}
	for _, over := range types.All("Override") {
		if e.removed[strings.TrimPrefix(over.Attr("PartName"), "/")] {
			e.Delete(over)
		}
	}
	return nil
}

// Keep the section and presentation orders in step. Across a boundary,
// the moved page joins the section of the page it was dropped on.
func (e *Editor) MoveSlide(from, to int) error {
	main, err := e.pkg.XML(e.pkg.Main)
	if err != nil {
		return err
	}
	list := main.Child("sldIdLst")
	ids := list.All("sldId")
	if from < 0 || from >= len(ids) || to < 0 || to >= len(ids) {
		return errInvalid
	}
	if from == to {
		return nil
	}
	next := to
	if from < to {
		next++
	}
	var before *Node
	if next < len(ids) {
		before = ids[next]
	}
	sections := main.Descendants("sectionLst")
	if len(sections) > 0 {
		if len(sections) > 1 {
			return errInvalid
		}
		refs := sections[0].Descendants("sldId")
		if len(ids) != len(refs) {
			return errInvalid
		}
		for i, ref := range refs {
			if ref.Attr("id") != ids[i].Attr("id") || ref.Parent().Local != "sldIdLst" || ref.Space != refs[0].Space {
				return errInvalid
			}
		}
		dst := refs[to].Parent()
		var at *Node
		if next < len(refs) && refs[next].Parent() == dst {
			at = refs[next]
		}
		e.Move(refs[from], dst, at)
	}
	e.Move(ids[from], list, before)
	return nil
}

func (e *Editor) resizeShowRange(index, count int, remove bool) error {
	name := e.pkg.RelType(e.pkg.Main, "presProps")
	if name == "" {
		return nil
	}
	props, err := e.pkg.XML(name)
	if err != nil {
		return err
	}
	for _, rg := range props.Descendants("sldRg") {
		first, a := strconv.Atoi(rg.Attr("st"))
		last, b := strconv.Atoi(rg.Attr("end"))
		if a != nil || b != nil || first < 1 || last < first || last > count {
			return errInvalid
		}
		if remove {
			if index+1 < first {
				first--
			}
			if index+1 <= last {
				last--
			}
			if last < first {
				first = min(first, count-1)
				last = first
			}
		} else {
			if index+1 < first {
				first++
			}
			if index+1 < last {
				last++
			}
		}
		e.SetAttr(rg, "st", strconv.Itoa(first))
		e.SetAttr(rg, "end", strconv.Itoa(last))
	}
	return nil
}
