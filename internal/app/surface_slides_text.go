package app

import (
	"strconv"
	"strings"

	"block/internal/office"
	"github.com/egoist/mygo/ui"
)

type slideParagraph struct {
	node                       *office.Node
	base                       ui.Span
	align                      ui.Align
	left, right, before, after float32
	line                       float32
	marker                     string
	runs                       []slideRun
	wrap                       bool
}

type slideRun struct {
	node *office.Node
	span ui.Span
}

func (v *slideCanvas) textBody(shape *slideShape, n, layout, master *office.Node, kind string) {
	body := n.Child("txBody")
	if body == nil {
		return
	}
	shape.padding = [4]float32{3.6, 7.2, 3.6, 7.2}
	wrap, scale := true, float32(1)
	for _, pr := range []*office.Node{master.Child("txBody").Child("bodyPr"),
		layout.Child("txBody").Child("bodyPr"), body.Child("bodyPr"), n.Child("tcPr")} {
		if pr == nil {
			continue
		}
		switch pr.Attr("anchor") {
		case "ctr":
			shape.alignment = ui.Center
		case "b":
			shape.alignment = ui.End
		case "t":
			shape.alignment = ui.Start
		}
		if pr.Attr("wrap") != "" {
			wrap = pr.Attr("wrap") != "none"
		}
		if fit := pr.Child("normAutofit"); fit != nil {
			scale = min(1, max(0.01, slideNumber(fit, "fontScale", 100000)/100000))
		}
		names := [4]string{"tIns", "rIns", "bIns", "lIns"}
		if pr.Local == "tcPr" {
			names = [4]string{"marT", "marR", "marB", "marL"}
		}
		for i, key := range names {
			shape.padding[i] = max(0, slidePoints(pr, key, shape.padding[i]))
		}
	}
	for i, p := range body.All("p") {
		props := p.Child("pPr")
		level := "lvl" + strconv.Itoa(1+int(min(8, max(0, slideNumber(props, "lvl", 0))))) + "pPr"
		tx := slideParagraph{node: p, wrap: wrap, line: 1.15, base: ui.Span{Size: 18, Color: v.colors["dk1"]}}
		if kind == "title" {
			tx.base.Size = 32
		}
		// Apply less specific defaults first. A layout can change just one
		// property (e.g. alignment) and inherit everything else.
		for _, style := range []*office.Node{v.defaultStyle, v.masterStyles.Child(kind + "Style"),
			master.Child("txBody").Child("lstStyle"), layout.Child("txBody").Child("lstStyle"), body.Child("lstStyle")} {
			v.paragraphStyle(&tx, style.Child("defPPr"), i)
			v.paragraphStyle(&tx, style.Child(level), i)
		}
		tx.base.Color = v.color(n.Child("style").Child("fontRef"), tx.base.Color)
		v.paragraphStyle(&tx, props, i)
		for _, run := range p.Children {
			var leaf *office.Node
			switch run.Local {
			case "r", "fld":
				leaf = run.Child("t")
			case "br", "tab":
				leaf = run
			}
			if leaf != nil {
				span := tx.base
				v.runStyle(&span, run.Child("rPr"))
				span.Size *= scale
				tx.runs = append(tx.runs, slideRun{leaf, span})
			}
		}
		if len(tx.runs) == 0 {
			v.runStyle(&tx.base, p.Child("endParaRPr"))
			tx.base.Size *= scale
		} else {
			tx.base.Size = tx.runs[0].span.Size
		}
		shape.paragraphs = append(shape.paragraphs, tx)
	}
	if shape.geometry == "cell" && len(shape.paragraphs) == 1 {
		// The padding belongs to the click target in a single-paragraph cell.
		tx := &shape.paragraphs[0]
		tx.before += shape.padding[0]
		tx.right += shape.padding[1]
		tx.after += shape.padding[2]
		tx.left += shape.padding[3]
		shape.padding = [4]float32{}
	}
}

func (v *slideCanvas) paragraphStyle(tx *slideParagraph, pr *office.Node, index int) {
	if pr == nil {
		return
	}
	v.runStyle(&tx.base, pr.Child("defRPr"))
	switch pr.Attr("algn") {
	case "ctr":
		tx.align = ui.Center
	case "r":
		tx.align = ui.End
	case "l", "just":
		tx.align = ui.Start
	}
	tx.left = max(0, slidePoints(pr, "marL", tx.left))
	tx.right = max(0, slidePoints(pr, "marR", tx.right))
	switch {
	case pr.Child("buNone") != nil:
		tx.marker = ""
	case pr.Child("buChar") != nil:
		tx.marker = pr.Child("buChar").Attr("char") + " "
	case pr.Child("buAutoNum") != nil:
		tx.marker = strconv.Itoa(index+int(slideNumber(pr.Child("buAutoNum"), "startAt", 1))) + ". "
	}
	spacing := func(key string, fallback float32) float32 {
		if val := pr.Child(key).Child("spcPts"); val != nil {
			return max(0, slideNumber(val, "val", 0)/100)
		}
		if val := pr.Child(key).Child("spcPct"); val != nil {
			return max(0, slideNumber(val, "val", 0)*tx.base.Size/100000)
		}
		return fallback
	}
	tx.before = spacing("spcBef", tx.before)
	tx.after = spacing("spcAft", tx.after)
	tx.line = min(10, max(0.5, spacing("lnSpc", tx.line*tx.base.Size)/tx.base.Size))
}

func (v *slideCanvas) runStyle(span *ui.Span, pr *office.Node) {
	if pr == nil {
		return
	}
	if family := pr.Child("latin").Attr("typeface"); family != "" && !strings.HasPrefix(family, "+") {
		span.Font = family
	}
	span.Size = min(4000, max(1, slideNumber(pr, "sz", span.Size*100)/100))
	span.Color = v.color(pr.Child("solidFill"), span.Color)
	span.Background = v.color(pr.Child("highlight"), span.Background)
	if b := pr.Attr("b"); b != "" {
		span.Weight = 400
		if slideOn(b) {
			span.Weight = 700
		}
	}
	if i := pr.Attr("i"); i != "" {
		span.Italic = slideOn(i)
	}
	if u := pr.Attr("u"); u != "" {
		span.Underline = u != "none"
	}
	if strike := pr.Attr("strike"); strike != "" {
		span.Strikethrough = strike != "noStrike"
	}
	if shift := pr.Attr("baseline"); shift != "" {
		span.BaselineShift = span.Size * slideNumber(pr, "baseline", 0) / 100000
	}
}

func (o *slideShape) drawParagraph(c *ui.Context, s *TabSurface, w *slideDeck, tx *slideParagraph, interactive bool) {
	var line ui.Element
	if interactive {
		line = s.office.paragraph(c, tx.node)
		w.track(c, s, line, o.object, tx.node, 0, 0, o.angle)
	} else {
		line = ui.Column(c)
	}
	if o.geometry == "cell" && len(o.paragraphs) == 1 {
		line.Grow(1).Justify(o.alignment)
	}
	line.FillWidth().MinWidth(0).Shrink(0).Padding(tx.before, tx.right, tx.after, tx.left).
		Children(func() {
			spans := make([]ui.Span, 0, len(tx.runs)+1)
			if tx.marker != "" {
				span := tx.base
				span.Text = tx.marker
				spans = append(spans, span)
			}
			for _, r := range tx.runs {
				span := r.span
				span.Text = s.office.runText(r.node)
				spans = append(spans, span)
			}
			if len(tx.runs) == 0 {
				span := tx.base
				span.Text = s.office.text(tx.node)
				spans = append(spans, span)
			}
			txt := ui.RichText(c, spans...).FillWidth().MinWidth(0).MinHeight(tx.base.Size).
				FontSize(tx.base.Size).TextColor(tx.base.Color).PreserveSpaces().
				TextAlign(tx.align).LineHeight(tx.line).IgnoreInput(true)
			if tx.wrap {
				txt.Wrap()
			}
		})
}
