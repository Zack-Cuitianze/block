package office

import (
	"fmt"
	"strings"
)

// Include a blank layout, master and theme so other presentation editors can
// edit the resulting slides without depending on the source binary document.
const pptNamespaces = ` xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="` + legacyRelNS + `"`
const pptTree = `<p:cSld>` + pptShapeTree
const pptShapeTree = `<p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`
const pptEndTree = `</p:spTree></p:cSld>`

func legacyPPTX(pages []pptPage, width, height int) ([]byte, error) {
	var a legacyArchive
	if len(pages) != 0 && pages[0].format != nil {
		// Slide + relationships per page, plus nine fixed package parts.
		pages[0].format.parts = 2*len(pages) + 9
	}
	const master = "slideMaster"
	const layout = "slideLayout"
	a.add("ppt/slideMasters/slideMaster1.xml", "presentationml.slideMaster", `<p:sldMaster`+pptNamespaces+`>`+pptTree+pptEndTree+
		`<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`+
		`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`)
	a.add("ppt/slideMasters/_rels/slideMaster1.xml.rels", "", legacyRels(legacyRel(1, layout, "../slideLayouts/slideLayout1.xml")+legacyRel(2, "theme", "../theme/theme1.xml")))
	a.add("ppt/slideLayouts/slideLayout1.xml", "presentationml.slideLayout", `<p:sldLayout`+pptNamespaces+` type="blank" preserve="1">`+pptTree+pptEndTree+`</p:sldLayout>`)
	a.add("ppt/slideLayouts/_rels/slideLayout1.xml.rels", "", legacyRels(legacyRel(1, master, "../slideMasters/slideMaster1.xml")))
	a.add("ppt/theme/theme1.xml", "theme", legacyTheme())
	var doc, rels strings.Builder
	doc.WriteString(`<p:presentation` + pptNamespaces + `><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>`)
	rels.WriteString(legacyRel(1, master, "slideMasters/slideMaster1.xml"))
	rels.WriteString(legacyRel(2, "theme", "theme/theme1.xml"))
	for i, page := range pages {
		name := fmt.Sprintf("slide%d.xml", i+1)
		fmt.Fprintf(&doc, `<p:sldId id="%d" r:id="rId%d"/>`, i+256, i+3)
		rels.WriteString(legacyRel(i+3, "slide", "slides/"+name))
		links := legacyRel(1, layout, "../slideLayouts/slideLayout1.xml")
		var xml string
		var err error
		if page.format == nil {
			xml, err = page.slideXML(width, height)
		} else {
			var images string
			xml, images, err = page.formattedSlide(&a, width, height, i)
			links += images
		}
		if err != nil {
			return nil, err
		}
		a.add("ppt/slides/"+name, "presentationml.slide", xml)
		a.add("ppt/slides/_rels/"+name+".rels", "", legacyRels(links))
		if a.err != nil {
			return nil, a.err
		}
	}
	fmt.Fprintf(&doc, `</p:sldIdLst><p:sldSz cx="%d" cy="%d" type="custom"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`, pptEMU(width), pptEMU(height))
	a.add("ppt/presentation.xml", "presentationml.presentation.main", doc.String())
	a.add("ppt/_rels/presentation.xml.rels", "", legacyRels(rels.String()))
	return a.finish("ppt/presentation.xml")
}

func legacyTheme() string {
	const fill = `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	const fonts = `<a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/>`
	var b strings.Builder
	b.WriteString(`<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Basic"><a:themeElements><a:clrScheme name="Basic">`)
	colors := []string{"000000", "FFFFFF", "263750", "E7E9ED", "416B98", "D97E43", "718F67", "B55F63", "856AA4", "5B989C", "1C53B3", "685196"}
	for i, name := range []string{"dk1", "lt1", "dk2", "lt2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink"} {
		fmt.Fprintf(&b, `<a:%s><a:srgbClr val="%s"/></a:%s>`, name, colors[i], name)
	}
	b.WriteString(`</a:clrScheme><a:fontScheme name="Basic"><a:majorFont>` + fonts + `</a:majorFont><a:minorFont>` + fonts + `</a:minorFont></a:fontScheme>`)
	b.WriteString(`<a:fmtScheme name="Basic"><a:fillStyleLst>` + strings.Repeat(fill, 3) + `</a:fillStyleLst><a:lnStyleLst>` +
		strings.Repeat(`<a:ln w="12700">`+fill+`</a:ln>`, 3) + `</a:lnStyleLst><a:effectStyleLst>` +
		strings.Repeat(`<a:effectStyle><a:effectLst/></a:effectStyle>`, 3) + `</a:effectStyleLst><a:bgFillStyleLst>` +
		strings.Repeat(fill, 3) + `</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`)
	return b.String()
}

func (p *pptPage) slideStart() string {
	if p.layout.hidden {
		return `<p:sld` + pptNamespaces + ` show="0"><p:cSld>`
	}
	return `<p:sld` + pptNamespaces + `><p:cSld>`
}

func (p *pptPage) slideXML(width, height int) (string, error) {
	var out strings.Builder
	out.WriteString(p.slideStart() + pptShapeTree)
	for i, b := range p.boxes {
		// Grouped shapes may lack an absolute page anchor. Give those boxes
		// individual rows without cutting any text from the outline.
		if b.w <= 0 || b.h <= 0 || b.x < 0 || b.y < 0 || b.x >= width || b.y >= height || b.w > width*2 || b.h > height*2 {
			h := max(1, height*9/10/len(p.boxes))
			b.x, b.y, b.w, b.h = width/20, height/20+i*h, width*9/10, h
		}
		fmt.Fprintf(&out, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Text %d"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr>`+
			`<a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr>`+
			`<p:txBody><a:bodyPr wrap="square" anchor="t"><a:normAutofit/></a:bodyPr><a:lstStyle/>`, i+2, i+1, pptEMU(b.x), pptEMU(b.y), pptEMU(b.w), pptEMU(b.h))
		size := 1800
		if b.title() {
			size = 2800
		}
		// Estimate a readable size in the original box. Text that overflows
		// its bounds remains available in the outline and the editable copy.
		for size > 800 {
			rows, columns := 1, 0
			for _, c := range b.text {
				if rows*size*10 > b.h*100 {
					break
				}
				if c == '\r' || c == '\v' || c == '\n' {
					rows++
					columns = 0
					continue
				}
				columns += size * 4
				if c > 255 {
					columns += size * 4
				}
				if columns > b.w*100 {
					rows++
					columns = 0
				}
			}
			if rows*size*10 <= b.h*100 {
				break
			}
			size -= 100
		}
		for line := range strings.SplitSeq(strings.ReplaceAll(b.text, "\r\n", "\r"), "\r") {
			if out.Len() > maxXML {
				return "", errLimit
			}
			out.WriteString(`<a:p>`)
			first := true
			for part := range strings.SplitSeq(strings.ReplaceAll(line, "\v", "\n"), "\n") {
				if !first {
					out.WriteString(`<a:br/>`)
				}
				first = false
				fmt.Fprintf(&out, `<a:r><a:rPr sz="%d"/><a:t>%s</a:t></a:r>`, size, escaped(part))
				if out.Len() > maxXML {
					return "", errLimit
				}
			}
			out.WriteString(`</a:p>`)
		}
		out.WriteString(`</p:txBody></p:sp>`)
	}
	out.WriteString(pptEndTree + `</p:sld>`)
	return out.String(), nil
}
