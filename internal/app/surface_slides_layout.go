package app

import (
	"strconv"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// The source document's colours are independent of the application theme.
var (
	slideWhite = ui.Hex("#ffffff") // design:allow DrawingML default paper
	slideBlack = ui.Hex("#000000") // design:allow DrawingML default ink
)

type slideCanvas struct {
	masterStyles, defaultStyle *office.Node
	byIndex, byType            map[string]*office.Node
	colorMap                   *office.Node
	colors                     map[string]ui.Color
	background                 slidePaint
	shapes                     []slideShape
	objects                    []*slideObject
}

type slideShape struct {
	node       *office.Node
	object     *slideObject
	box        ui.Rect
	angle      float32
	geometry   string
	flip       bool
	paint      slidePaint
	stroke     ui.Color
	thickness  float32
	alignment  ui.Align
	padding    [4]float32
	paragraphs []slideParagraph
	fallback   string
}

type slidePaint struct {
	color    ui.Color
	gradient *ui.LinearGradient
	image    *office.Node
}

func slideNumber(n *office.Node, key string, fallback float32) float32 {
	i, err := strconv.ParseInt(n.Attr(key), 10, 32)
	if err != nil {
		return fallback
	}
	return float32(i)
}

// OOXML drawing extents use 914400 EMUs per inch, or 12700 per point.
func slidePoints(n *office.Node, key string, fallback float32) float32 {
	return slideNumber(n, key, fallback*12700) / 12700
}

func slideOn(value string) bool { return value == "true" || value == "1" || value == "on" }

func slideFirst(nodes ...*office.Node) *office.Node {
	for _, n := range nodes {
		if n != nil {
			return n
		}
	}
	return nil
}

func slideTree(root *office.Node) *office.Node { return root.Child("cSld").Child("spTree") }

func slidePlaceholder(n *office.Node) *office.Node {
	return n.Child("nvSpPr").Child("nvPr").Child("ph")
}

func slideIndex(ph *office.Node) string {
	if idx := ph.Attr("idx"); idx != "" {
		return idx
	}
	return "0"
}

func slideKind(ph *office.Node) string {
	switch ph.Attr("type") {
	case "ctrTitle", "title":
		return "title"
	case "ftr", "dt", "sldNum", "hdr":
		return ph.Attr("type")
	}
	return "body"
}

func (w *slideDeck) layout(root *office.Node) *slideCanvas {
	related := func(n *office.Node, kind string) *office.Node {
		if n != nil {
			part := w.pkg.RelType(n.Part, kind)
			if part != "" {
				doc, _ := w.pkg.XML(part)
				return doc
			}
		}
		return nil
	}
	layout := related(root, "slideLayout")
	master := related(layout, "slideMaster")
	scheme := related(master, "theme").Find("clrScheme")
	canvas := &slideCanvas{
		masterStyles: master.Child("txStyles"), defaultStyle: w.defaultStyle,
		byIndex: make(map[string]*office.Node), byType: make(map[string]*office.Node),
		colorMap: slideFirst(root.Child("clrMapOvr").Child("overrideClrMapping"),
			layout.Child("clrMapOvr").Child("overrideClrMapping"), master.Child("clrMap")),
		colors: map[string]ui.Color{"dk1": slideBlack, "lt1": slideWhite},
	}
	if scheme != nil {
		for _, entry := range scheme.Children {
			canvas.colors[entry.Local] = canvas.color(entry, canvas.colors[entry.Local])
		}
	}
	for _, n := range slideTree(layout).All("sp") {
		if ph := slidePlaceholder(n); ph != nil {
			canvas.byIndex[slideIndex(ph)] = n
		}
	}
	for _, n := range slideTree(master).All("sp") {
		if ph := slidePlaceholder(n); ph != nil {
			canvas.byType[slideKind(ph)] = n
		}
	}
	for _, n := range []*office.Node{root, layout, master} {
		if bg := n.Child("cSld").Child("bg"); bg != nil {
			canvas.background = canvas.fill(bg.Child("bgPr"), bg.Child("bgRef"))
			break
		}
	}
	showMaster := func(n *office.Node) bool {
		return n.Attr("showMasterSp") == "" || slideOn(n.Attr("showMasterSp"))
	}
	identity := slideTransform{sx: 1, sy: 1}
	if showMaster(root) && showMaster(layout) {
		canvas.collect(slideTree(master), identity, true, nil)
	}
	canvas.collect(slideTree(layout), identity, true, nil)
	canvas.collect(slideTree(root), identity, false, nil)
	return canvas
}

type slideTransform struct{ x, y, sx, sy float32 }

func (t slideTransform) apply(off, ext *office.Node) ui.Rect {
	return ui.Rect{
		X: t.x + t.sx*slidePoints(off, "x", 0), Y: t.y + t.sy*slidePoints(off, "y", 0),
		W: t.sx * slidePoints(ext, "cx", 0), H: t.sy * slidePoints(ext, "cy", 0),
	}
}

func (v *slideCanvas) collect(tree *office.Node, t slideTransform, template bool, group *slideObject) {
	if tree == nil {
		return
	}
	for _, n := range tree.Children {
		switch n.Local {
		case "AlternateContent":
			v.collect(slideFirst(n.Child("Fallback"), n.Child("Choice")), t, template, group)
			continue
		case "grpSp":
			if slideOn(n.Child("nvGrpSpPr").Child("cNvPr").Attr("hidden")) {
				continue
			}
			xf := n.Child("grpSpPr").Child("xfrm")
			r := t.apply(xf.Child("off"), xf.Child("ext"))
			sx, sy := t.sx, t.sy
			if cw := slidePoints(xf.Child("chExt"), "cx", 0); cw > 0 && r.W > 0 {
				sx = r.W / cw
			}
			if ch := slidePoints(xf.Child("chExt"), "cy", 0); ch > 0 && r.H > 0 {
				sy = r.H / ch
			}
			if sx > 0 && sy > 0 && sx < 1e6 && sy < 1e6 {
				owner := group
				if !template && owner == nil {
					owner = v.addObject(n, xf, r)
				}
				first := len(v.shapes)
				v.collect(n, slideTransform{r.X - sx*slidePoints(xf.Child("chOff"), "x", 0),
					r.Y - sy*slidePoints(xf.Child("chOff"), "y", 0), sx, sy}, template, owner)
				// The group transform rotates the child centres about a single
				// pivot. Apply inner groups first, then the outer group.
				if angle := slideNumber(xf, "rot", 0) / 60000; angle != 0 {
					for i := first; i < len(v.shapes); i++ {
						child := &v.shapes[i]
						dx, dy := r.X+(r.W-child.box.W)/2, r.Y+(r.H-child.box.H)/2
						x, y := slideVector(child.box.X-dx, child.box.Y-dy, angle)
						child.box.X, child.box.Y, child.angle = dx+x, dy+y, child.angle+angle
					}
				}
			}
			continue
		case "sp", "pic", "graphicFrame", "cxnSp":
		default:
			continue
		}
		desc := n.Find("cNvPr")
		ph := slidePlaceholder(n)
		if slideOn(desc.Attr("hidden")) || template && ph != nil {
			continue
		}
		kind := "other"
		var layout, master *office.Node
		if ph != nil {
			layout = v.byIndex[slideIndex(ph)]
			kind = slideKind(slideFirst(slidePlaceholder(layout), ph))
			master = v.byType[kind]
		}
		props := n.Child("spPr")
		xf := slideFirst(n.Child("xfrm"), props.Child("xfrm"),
			layout.Child("spPr").Child("xfrm"), master.Child("spPr").Child("xfrm"))
		rect := t.apply(xf.Child("off"), xf.Child("ext"))
		if rect.W < 0 || rect.H < 0 || rect.W+rect.H <= 0 || rect.W+rect.H > 1e6 {
			continue
		}
		owner := group
		if !template && owner == nil {
			owner = v.addObject(n, xf, rect)
		}
		if tbl := n.Find("tbl"); tbl != nil {
			v.table(n, tbl, rect, owner)
			continue
		}
		style := n.Child("style")
		o := slideShape{
			node: n, object: owner, box: rect, angle: slideNumber(xf, "rot", 0) / 60000,
			geometry: props.Child("prstGeom").Attr("prst"),
			flip:     slideOn(xf.Attr("flipH")) != slideOn(xf.Attr("flipV")),
			paint:    v.fill(slideFirst(n.Child("blipFill"), props), style.Child("fillRef")),
		}
		line := props.Child("ln")
		if line.Child("noFill") == nil {
			o.stroke = v.color(line.Child("solidFill"), v.color(style.Child("lnRef"), ui.Transparent))
			o.thickness = slidePoints(line, "w", 1)
		}
		if n.Local == "cxnSp" {
			o.geometry = "line"
		}
		if n.Local == "graphicFrame" || n.Local == "pic" {
			o.fallback = desc.Attr("descr")
			if o.fallback == "" {
				o.fallback = desc.Attr("name")
			}
			if o.fallback == "" {
				o.fallback = theme.Tr("嵌入对象", "Embedded object")
			}
		}
		v.textBody(&o, n, layout, master, kind)
		v.shapes = append(v.shapes, o)
	}
}

// Use the grid dimensions rather than dividing the shape into equal cells.
// Covered cells remain in the XML and in the outline, but are not painted.
func (v *slideCanvas) table(n, tbl *office.Node, box ui.Rect, owner *slideObject) {
	cols, rows := tbl.Child("tblGrid").All("gridCol"), tbl.All("tr")
	edges := func(nodes []*office.Node, key string, size float32) []float32 {
		pos := make([]float32, len(nodes)+1)
		for i, n := range nodes {
			pos[i+1] = pos[i] + max(1, slidePoints(n, key, 1))
		}
		for i := 1; i < len(pos); i++ {
			pos[i] = pos[i] / pos[len(nodes)] * size
		}
		return pos
	}
	x, y := edges(cols, "w", box.W), edges(rows, "h", box.H)
	for i, row := range rows {
		for j, cell := range row.All("tc") {
			if j >= len(cols) || slideOn(cell.Attr("hMerge")) || slideOn(cell.Attr("vMerge")) {
				continue
			}
			props := cell.Child("tcPr")
			right := min(j+max(1, int(slideNumber(cell, "gridSpan", 1))), len(cols))
			bottom := min(i+max(1, int(slideNumber(cell, "rowSpan", 1))), len(rows))
			o := slideShape{node: n, object: owner, geometry: "cell", box: ui.Rect{X: box.X + x[j], Y: box.Y + y[i], W: x[right] - x[j], H: y[bottom] - y[i]},
				paint: v.fill(props, nil), stroke: v.colors["dk1"].Alpha(0.25), thickness: 0.6}
			v.textBody(&o, cell, nil, nil, "other")
			v.shapes = append(v.shapes, o)
		}
	}
}

func (v *slideCanvas) color(parent *office.Node, fallback ui.Color) ui.Color {
	if parent == nil {
		return fallback
	}
	var out ui.Color
	var value *office.Node
	if n := parent.Child("schemeClr"); n != nil {
		key := n.Attr("val")
		if mapped := v.colorMap.Attr(key); mapped != "" {
			key = mapped
		} else {
			switch key {
			case "tx1", "tx2":
				key = "dk" + key[2:]
			case "bg1", "bg2":
				key = "lt" + key[2:]
			}
		}
		var ok bool
		if out, ok = v.colors[key]; !ok {
			return fallback
		}
		value = n
	} else {
		value = slideFirst(parent.Child("srgbClr"), parent.Child("sysClr"))
		hex := value.Attr("val")
		if value.Attr("lastClr") != "" {
			hex = value.Attr("lastClr")
		}
		var err error
		if out, err = theme.ParseHexColor("#" + hex); err != nil {
			return fallback
		}
	}
	for _, adjust := range value.Children {
		ratio := max(0, min(1, slideNumber(adjust, "val", 0)/100000))
		switch adjust.Local {
		case "tint":
			out = out.Mix(slideWhite, 1-ratio)
		case "shade", "lumMod":
			out = out.Mix(slideBlack, 1-ratio)
		case "lumOff":
			out = out.Mix(slideWhite, ratio)
		case "alpha":
			out = out.Alpha(ratio)
		}
	}
	return out
}

func (v *slideCanvas) fill(props, ref *office.Node) slidePaint {
	if props.Child("noFill") != nil {
		return slidePaint{}
	}
	if ref.Attr("idx") == "0" {
		ref = nil
	}
	paint := slidePaint{color: v.color(props.Child("solidFill"), v.color(ref, ui.Transparent))}
	if props != nil && props.Local == "blipFill" {
		paint.image = props
	} else {
		paint.image = props.Child("blipFill")
	}
	if grad := props.Child("gradFill"); grad != nil {
		g := ui.LinearGradient{Angle: 90 + slideNumber(grad.Child("lin"), "ang", 0)/60000}
		for _, stop := range grad.Child("gsLst").All("gs") {
			g.Stops = append(g.Stops, ui.GradientStop{Color: v.color(stop, paint.color),
				At: max(0, min(1, slideNumber(stop, "pos", 0)/100000))})
		}
		if len(g.Stops) >= 2 {
			paint.gradient = &g
		}
	}
	return paint
}
