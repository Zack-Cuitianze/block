package office

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// A collapsed selection formats the paragraph. For a selection inside a text
// run keep both outer fragments, including their original properties.
func (e *Editor) Format(p *Node, start, end int, key, value string) {
	if !e.pkg.Editable(p) {
		e.Fail(errInvalid)
		return
	}
	word := isWord(p.Space)
	prefix := "a:"
	if word {
		prefix = "w:"
	}
	if key == "align" || key == "spacing" {
		pr := e.Ensure(p, prefix+"pPr", "r", "br", "hyperlink", "bookmarkStart", "endParaRPr", "fld", "sdt", "proofErr", "commentRangeStart")
		if word {
			attr := e.Ensure(pr, "w:jc", "textDirection", "textAlignment", "outlineLvl", "rPr", "sectPr", "pPrChange")
			e.SetAttr(attr, "w:val", value)
		} else if key == "spacing" {
			sp := e.Ensure(pr, "a:lnSpc", "spcBef", "spcAft", "buClr", "buNone", "buChar", "buAutoNum", "tabLst", "defRPr", "extLst")
			e.Delete(sp.Child("spcPts"))
			e.SetAttr(e.Ensure(sp, "a:spcPct"), "val", value)
		} else {
			e.SetAttr(pr, "algn", map[string]string{"left": "l", "center": "ctr", "right": "r", "both": "just"}[value])
		}
		return
	}
	par := e.pkg.paragraph(p)
	if len(par.runs) == 0 {
		r := e.Insert(p, p.Child("endParaRPr"), prefix+"r")
		props := e.Append(r, prefix+"rPr")
		e.style(props, word, key, value)
		e.SetText(e.Append(r, prefix+"t"), par.value)
		e.change(p).filled = true
		return
	}
	pos := 0
	for i := 0; i < len(par.runs); {
		leaf := par.runs[i]
		r := leaf.parent
		if r.Local != "r" {
			pos += utf8.RuneCountInString(e.pkg.RunText(leaf))
			i++
			continue
		}
		first, from := i, pos
		for i < len(par.runs) && par.runs[i].parent == r {
			pos += utf8.RuneCountInString(e.pkg.RunText(par.runs[i]))
			i++
		}
		if start < end {
			if pos <= start || from >= end {
				continue
			}
			if start > from || end < pos {
				e.splitSelection(r, par.runs[first:i], max(0, start-from), min(pos, end)-from)
			}
		}
		pr := e.Ensure(r, prefix+"rPr", "t", "tab", "br", "cr", "drawing", "pict", "lastRenderedPageBreak")
		e.style(pr, word, key, value)
	}
}

// A Word run can contain several text nodes, tabs, breaks and pictures.
// Move the untouched ends into siblings with the original properties.
// Non-text children must appear exactly once and in the original order.
func (e *Editor) splitSelection(r *Node, leaves []*Node, start, end int) {
	raw := e.pkg.parts[r.Part].raw
	var prefix, suffix strings.Builder
	pos, i := 0, 0
	for _, child := range r.Children {
		if child == r.Child("rPr") {
			continue
		}
		if i == len(leaves) || leaves[i] != child {
			if pos < start {
				prefix.Write(raw[child.start:child.end])
				e.Delete(child)
			} else if pos >= end {
				suffix.Write(raw[child.start:child.end])
				e.Delete(child)
			}
			continue
		}
		i++
		text := e.pkg.RunText(child)
		size := utf8.RuneCountInString(text)
		if pos+size <= start {
			prefix.Write(raw[child.start:child.end])
			e.Delete(child)
		} else if pos >= end {
			suffix.Write(raw[child.start:child.end])
			e.Delete(child)
		} else if pos < start || pos+size > end {
			if child.Local != "t" {
				e.Fail(errInvalid)
				return
			}
			runes := []rune(text)
			low, high := max(0, start-pos), min(size, end-pos)
			emit := func(dst *strings.Builder, chars []rune) {
				if len(chars) == 0 {
					return
				}
				body, err := replaceRun(child, raw, string(chars))
				if err != nil {
					e.Fail(err)
					return
				}
				dst.Write(body)
			}
			emit(&prefix, runes[:low])
			emit(&suffix, runes[high:])
			e.SetText(child, string(runes[low:high]))
		}
		pos += size
	}
	open := string(raw[r.start:r.content])
	if props := r.Child("rPr"); props != nil {
		open += string(raw[props.start:props.end])
	}
	close := string(raw[r.close:r.end])
	if prefix.Len() > 0 {
		e.InsertXML(r.parent, r, open+prefix.String()+close)
	}
	if suffix.Len() > 0 {
		var next *Node
		siblings := r.parent.Children
		if k := slices.Index(siblings, r); k+1 < len(siblings) {
			next = siblings[k+1]
		}
		e.InsertXML(r.parent, next, open+suffix.String()+close)
	}
}

func (e *Editor) style(pr *Node, word bool, key, value string) {
	if word {
		order := strings.Fields("rFonts b bCs i iCs caps smallCaps strike dstrike outline shadow emboss imprint noProof snapToGrid vanish webHidden color spacing w kern position sz szCs highlight u effect bdr shd fitText vertAlign rtl cs em lang eastAsianLayout specVanish oMath rPrChange")
		prop := func(k string) *Node { return e.Ensure(pr, "w:"+k, order[slices.Index(order, k)+1:]...) }
		if key == "font" {
			fonts := prop("rFonts")
			for _, k := range []string{"asciiTheme", "hAnsiTheme", "eastAsiaTheme"} {
				e.RemoveAttr(fonts, "w:"+k)
			}
			for _, k := range []string{"ascii", "hAnsi", "eastAsia"} {
				e.SetAttr(fonts, "w:"+k, value)
			}
			return
		}
		if key == "u" {
			if value == "1" {
				value = "single"
			} else {
				value = "none"
			}
		}
		n := prop(key)
		if key == "color" {
			for _, k := range []string{"themeColor", "themeTint", "themeShade"} {
				e.RemoveAttr(n, "w:"+k)
			}
		}
		e.SetAttr(n, "w:val", value)
		return
	}
	switch key {
	case "color":
		for _, k := range []string{"noFill", "solidFill", "gradFill", "blipFill", "pattFill", "grpFill"} {
			e.Delete(pr.Child(k))
		}
		fill := e.Ensure(pr, "a:solidFill", "effectLst", "effectDag", "highlight", "uLn", "uFill", "latin", "ea", "cs", "sym", "hlinkClick", "hlinkMouseOver", "extLst")
		e.SetAttr(e.Append(fill, "a:srgbClr"), "val", value)
	case "font":
		e.SetAttr(e.Ensure(pr, "a:latin", "ea", "cs", "sym", "hlinkClick", "hlinkMouseOver", "extLst"), "typeface", value)
		e.SetAttr(e.Ensure(pr, "a:ea", "cs", "sym", "hlinkClick", "hlinkMouseOver", "extLst"), "typeface", value)
	case "u", "strike":
		variant := "sng"
		if value == "0" {
			variant = "none"
		}
		if key == "strike" {
			variant += "Strike"
			if value == "0" {
				variant = "noStrike"
			}
		}
		e.SetAttr(pr, key, variant)
	default:
		e.SetAttr(pr, key, value)
	}
}
