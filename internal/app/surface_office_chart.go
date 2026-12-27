package app

import (
	"math"
	"slices"
	"strconv"
	"unicode/utf8"

	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// Read only the numeric and category caches stored by the Office application.
// Linked data sources and embedded workbook code must never be run to preview.
type officeChart struct {
	kind, title string
	categories  []string
	series      []officeSeries
	axis        [2]chartAxis
	xAxis       chartAxis
	nAxes, bars int
	count       int
	horizontal  bool
}
type officeSeries struct {
	name, kind string
	axis, slot int
	floor, xs  map[int]float64
	connect    bool
	values     map[int]float64
	color      ui.Color
}

func (s *TabSurface) drawOfficeChart(c *ui.Context, frame *office.Node, bounds ui.Rect) bool {
	chart := frame.Find("chart")
	if chart == nil {
		return false
	}
	v := s.office
	if v.charts == nil {
		v.charts = make(map[string]*officeChart)
	}
	name := v.pkg.Rel(chart.Part, chart.RelID())
	data, loaded := v.charts[name]
	if !loaded {
		root, err := v.pkg.XML(name)
		if err == nil {
			data = readOfficeChart(root)
		}
		v.charts[name] = data
	}
	if data == nil {
		return false
	}
	ui.Box(c).Absolute().Top(bounds.Y).Left(bounds.X).Size(bounds.W, bounds.H).Clip().IgnoreInput(true).Label(data.title).Draw(data.draw)
	return true
}

func chartInk(i int) ui.Color {
	// Office default series colours, independent of the current Block theme.
	set := []string{"4472C4", "ED7D31", "70AD47", "A5A5A5", "FFC000", "5B9BD5", "264478", "9E480E", "43682B"}
	color, _ := theme.ParseHexColor("#" + set[i%len(set)])
	return color
}
func readOfficeChart(root *office.Node) *officeChart {
	ch := root.Child("chart")
	data := &officeChart{}
	for _, text := range ch.Child("title").Descendants("t") {
		data.title += text.Text
	}
	plot := ch.Child("plotArea")
	if plot == nil {
		return nil
	}
	axes := map[string]*office.Node{}
	for _, n := range plot.All("valAx") {
		axes[n.Child("axId").Attr("val")] = n.Child("scaling")
	}
	var axisIDs []string
	for _, kind := range plot.Children {
		if kind.Child("ser") == nil {
			continue
		}
		switch kind.Local {
		case "lineChart", "barChart", "areaChart", "scatterChart", "pieChart", "doughnutChart":
		default:
			return nil
		}
		horizontal := kind.Child("barDir").Attr("val") == "bar"
		if data.kind == "" {
			data.kind = kind.Local
			data.horizontal = horizontal
		} else if data.horizontal != horizontal || data.kind != kind.Local && (data.round() || kind.Local == "pieChart" || kind.Local == "doughnutChart" || kind.Local == "scatterChart" || data.kind == "scatterChart") {
			return nil
		}
		grouping := kind.Child("grouping").Attr("val")
		stacked := grouping == "stacked" || grouping == "percentStacked"
		var axisID string
		for i, id := range kind.All("axId") {
			key := id.Attr("val")
			if axes[key] != nil {
				if kind.Local == "scatterChart" && i == 0 {
					data.xAxis.spec = axes[key]
				} else {
					axisID = key
				}
			}
		}
		axis := slices.Index(axisIDs, axisID)
		if axis < 0 {
			axis = len(axisIDs)
			if axis >= len(data.axis) {
				return nil
			}
			axisIDs = append(axisIDs, axisID)
			data.axis[axis].spec = axes[axisID]
			data.nAxes++
		}
		start := len(data.series)
		for i, ser := range kind.All("ser") {
			if len(data.series) >= 64 {
				return nil
			}
			v := officeSeries{kind: kind.Local, axis: axis, color: chartInk(len(data.series))}
			if name := ser.Child("tx").Find("v"); name != nil {
				v.name = name.Text
			}
			sp := ser.Child("spPr")
			if kind.Local == "lineChart" && sp.Child("ln") != nil {
				sp = sp.Child("ln")
			}
			if rgb := sp.Find("srgbClr").Attr("val"); len(rgb) == 6 {
				if ink, err := theme.ParseHexColor("#" + rgb); err == nil {
					v.color = ink
				}
			}
			values := ser.Child("val")
			if kind.Local == "scatterChart" {
				values = ser.Child("yVal")
				v.xs = chartNumbers(ser.Child("xVal"))
				if v.xs == nil {
					return nil
				}
				style := kind.Child("scatterStyle").Attr("val")
				v.connect = style != "marker" && style != "none" && style != ""
			}
			v.values = chartNumbers(values)
			if v.values == nil || values == nil {
				return nil
			}
			for _, src := range []*office.Node{values, ser.Child("cat"), ser.Child("xVal")} {
				if limit := src.Find("ptCount"); limit != nil {
					n, err := strconv.Atoi(limit.Attr("val"))
					if err != nil || n < 0 || n > 8192 {
						return nil
					}
					data.count = max(data.count, n)
				}
			}
			for idx := range v.values {
				data.count = max(data.count, idx+1)
			}
			if i == 0 && len(data.categories) == 0 {
				categories := ser.Child("cat")
				if leaf := categories.Find("lvl"); leaf != nil {
					categories = leaf
				}
				for _, pt := range categories.Descendants("pt") {
					idx, err := strconv.Atoi(pt.Attr("idx"))
					if err != nil || idx < 0 || idx >= 8192 {
						return nil
					}
					for len(data.categories) <= idx {
						data.categories = append(data.categories, "")
					}
					if label := pt.Child("v"); label != nil {
						data.categories[idx] = label.Text
					}
				}
			}
			data.count = max(data.count, len(data.categories))
			if kind.Local == "barChart" {
				if !stacked || i == 0 {
					data.bars++
				}
				v.slot = data.bars - 1
			}
			data.series = append(data.series, v)
			if data.count*len(data.series) > 16384 {
				return nil
			}
		}
		if stacked {
			if data.axis[axis].spec.Child("logBase") != nil {
				return nil
			}
			data.axis[axis].percent = grouping == "percentStacked"
			stackChart(data.series[start:], data.count, data.axis[axis].percent)
		}
	}
	if data.count == 0 {
		return nil
	}
	if data.round() && len(data.series) != 1 {
		return nil
	}
	for _, s := range data.series {
		for i, y := range s.values {
			if data.round() && y < 0 {
				return nil
			}
			if data.kind == "scatterChart" {
				x, ok := s.xs[i]
				if !ok {
					continue
				}
				data.xAxis.include(x)
			}
			data.axis[s.axis].include(y)
		}
	}
	for i := range data.nAxes {
		if !data.axis[i].seen {
			data.axis[i].include(0)
		}
		if !data.axis[i].finish(false) {
			return nil
		}
	}
	if data.kind == "scatterChart" && !data.xAxis.finish(true) {
		return nil
	}
	return data
}

func chartLabel(text string, limit int) string {
	if limit < 1 {
		return ""
	}
	if utf8.RuneCountInString(text) > limit {
		return string([]rune(text)[:limit-1]) + "…"
	}
	return text
}
func (ch *officeChart) draw(p *ui.Painter, r ui.Rect) {
	p.Fill(r, slideWhite, 0)
	if r.W < 16 || r.H < 16 {
		return
	}
	font := min(theme.FontBody, r.H/13, r.W/16)
	left, right, top, bottom := r.X+font*4, r.X+r.W-font, r.Y+font, r.Y+r.H-font*2
	ink := slideBlack.Alpha(.8)
	if ch.title != "" {
		p.Text(r.X+font, r.Y+font*.4, chartLabel(ch.title, int(r.W/font)-2), font, ink)
		top += font * 1.6
	}
	if ch.round() {
		ch.drawPie(p, r, top, font)
		return
	}
	if ch.horizontal {
		left = r.X + r.W*.26
	}
	if ch.nAxes == 2 {
		right -= font * 3
	}
	space := r.W - font*2
	if ch.series[0].name != "" && space > font*4*float32(len(ch.series)) {
		w := space / float32(len(ch.series))
		for i, s := range ch.series {
			x := r.X + font + w*float32(i)
			p.Fill(ui.Rect{X: x, Y: top + font*.2, W: font * .65, H: font * .65}, s.color, 0)
			p.Text(x+font, top, chartLabel(s.name, int(w/font)-1), font*.85, ink)
		}
		top += font * 1.6
	}
	if top >= bottom || right <= left {
		return
	}
	xy := func(x, y float32) (float32, float32) {
		if ch.horizontal {
			return left + y*(right-left), bottom - x*(bottom-top)
		}
		return left + x*(right-left), bottom - y*(bottom-top)
	}
	for i := 0; i <= 4; i++ {
		t := float32(i) / 4
		a, b := xy(0, t)
		d, f := xy(1, t)
		p.Line(a, b, d, f, max(.5, font*.06), slideBlack.Alpha(.12))
		if ch.horizontal {
			b = bottom + font*.3
			a -= font * .6
		} else {
			a = r.X + font*.4
			b -= font * .45
		}
		p.Text(a, b, ch.axis[0].label(t), font*.78, ink)
		if ch.nAxes == 2 && !ch.horizontal {
			p.Text(right+font*.3, b, ch.axis[1].label(t), font*.78, ink)
		}
		if ch.kind == "scatterChart" {
			p.Text(left+t*(right-left)-font*.5, bottom+font*.4, ch.xAxis.label(t), font*.78, ink)
		}
	}
	step := 1 / float32(ch.count)
	every := max(1, int(math.Ceil(float64(font*4/((right-left)*step)))))
	if ch.horizontal {
		every = max(1, int(math.Ceil(float64(font*1.25/((bottom-top)*step)))))
	}
	for i, cat := range ch.categories {
		if i%every != 0 || i >= ch.count {
			continue
		}
		x, y := xy((float32(i)+.5)*step, 0)
		if ch.horizontal {
			x = r.X + font*.3
			y -= font * .45
		} else {
			x -= font * .65
			y = bottom + font*.4
		}
		p.Text(x, y, chartLabel(cat, 5), font*.78, ink)
	}
	// Draw filled regions below bars and markers, even in mixed charts.
	for _, kind := range []string{"areaChart", "barChart", "lineChart", "scatterChart"} {
		for _, s := range ch.series {
			if s.kind != kind {
				continue
			}
			a := ch.axis[s.axis]
			var prevX, prevY, prevBase float32
			connected := false
			for i := 0; i < ch.count; i++ {
				y, ok := s.values[i]
				if !ok || a.log && y <= 0 {
					connected = false
					continue
				}
				top, base := a.ratio(y), a.ratio(s.floor[i])
				if kind == "barChart" {
					w := step * .72 / float32(ch.bars)
					x := (float32(i)+.14)*step + float32(s.slot)*w
					x0, y0 := xy(x, base)
					x1, y1 := xy(x+w*.94, top)
					p.Fill(ui.Rect{X: min(x0, x1), Y: min(y0, y1), W: max(x0, x1) - min(x0, x1), H: max(y0, y1) - min(y0, y1)}, s.color, 0)
					continue
				}
				position := (float32(i) + .5) * step
				if kind == "scatterChart" {
					xv, present := s.xs[i]
					if !present || ch.xAxis.log && xv <= 0 {
						connected = false
						continue
					}
					position = ch.xAxis.ratio(xv)
				}
				x, y1 := xy(position, top)
				_, bottomY := xy(position, base)
				if connected {
					if kind == "areaChart" {
						path := &ui.Path{}
						path.MoveTo(prevX, prevBase)
						path.LineTo(prevX, prevY)
						path.LineTo(x, y1)
						path.LineTo(x, bottomY)
						p.FillPath(path.Close(), s.color.Alpha(.68))
					}
					if kind != "scatterChart" || s.connect {
						p.StrokePath(new(ui.Path).MoveTo(prevX, prevY).LineTo(x, y1), font*.15, s.color)
					}
				}
				if kind != "areaChart" || ch.count == 1 {
					p.Fill(ui.Rect{X: x - font*.16, Y: y1 - font*.16, W: font * .32, H: font * .32}, s.color, font*.16)
				}
				prevX, prevY, prevBase, connected = x, y1, bottomY, true
			}
		}
	}
}
func (ch *officeChart) drawPie(p *ui.Painter, r ui.Rect, top, font float32) {
	series := ch.series[0]
	var total float64
	for _, val := range series.values {
		total += val
	}
	if total <= 0 {
		return
	}
	radius := min(r.W*.28, (r.Y+r.H-top)*.42)
	cx, cy := r.X+r.W*.35, (top+r.Y+r.H)/2
	a := -math.Pi / 2
	for i := 0; i < ch.count; i++ {
		part := series.values[i] / total
		if part <= 0 {
			continue
		}
		arc := math.Pi * 2 * part
		count := max(2, int(arc*18))
		outline := &ui.Path{}
		outline.MoveTo(cx, cy)
		for j := 0; j <= count; j++ {
			t := a + arc*float64(j)/float64(count)
			outline.LineTo(cx+radius*float32(math.Cos(t)), cy+radius*float32(math.Sin(t)))
		}
		p.FillPath(outline.Close(), chartInk(i))
		a += arc
		if i < len(ch.categories) && top+font*1.4 < r.Y+r.H {
			x := r.X + r.W*.68
			p.Fill(ui.Rect{X: x, Y: top + font*.2, W: font * .7, H: font * .7}, chartInk(i), 0)
			p.Text(x+font, top, chartLabel(ch.categories[i], int(r.W*.30/font)-1), font*.85, slideBlack)
			top += font * 1.4
		}
	}
	if ch.kind == "doughnutChart" {
		p.Fill(ui.Rect{X: cx - radius*.5, Y: cy - radius*.5, W: radius, H: radius}, slideWhite, radius*.5)
	}
}
