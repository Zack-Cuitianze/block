package app

import (
	"math"
	"strconv"
	"strings"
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
	lo, hi      float64
	count       int
	horizontal  bool
}
type officeSeries struct {
	name   string
	values map[int]float64
	color  ui.Color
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
	if plot == nil || plot.Find("logBase") != nil {
		return nil
	}
	for _, kind := range plot.Children {
		if kind.Child("ser") == nil {
			continue
		}
		// Avoid drawing a different chart for combination/stacked charts.
		if data.kind != "" || strings.Contains(strings.ToLower(kind.Child("grouping").Attr("val")), "stacked") {
			return nil
		}
		switch kind.Local {
		case "lineChart", "barChart", "pieChart", "doughnutChart":
			data.kind = kind.Local
		default:
			return nil
		}
		data.horizontal = kind.Child("barDir").Attr("val") == "bar"
		for i, ser := range kind.All("ser") {
			if i >= 64 {
				return nil
			}
			v := officeSeries{color: chartInk(i), values: map[int]float64{}}
			if name := ser.Child("tx").Find("v"); name != nil {
				v.name = name.Text
			}
			if rgb := ser.Child("spPr").Find("srgbClr").Attr("val"); len(rgb) == 6 {
				if ink, err := theme.ParseHexColor("#" + rgb); err == nil {
					v.color = ink
				}
			}
			for _, pt := range ser.Child("val").Descendants("pt") {
				idx, err := strconv.Atoi(pt.Attr("idx"))
				if err != nil || idx < 0 || idx > 8191 {
					return nil
				}
				value := pt.Child("v")
				if value == nil {
					continue
				}
				y, err := strconv.ParseFloat(value.Text, 64)
				if err != nil || math.IsNaN(y) || math.IsInf(y, 0) || math.Abs(y) > 1e100 {
					continue
				}
				data.count = max(data.count, idx+1)
				data.lo = min(data.lo, y)
				data.hi = max(data.hi, y)
				v.values[idx] = y
			}
			if len(v.values) == 0 {
				return nil
			}
			if i == 0 {
				categories := ser.Child("cat")
				if leaf := categories.Find("lvl"); leaf != nil {
					categories = leaf
				}
				for _, pt := range categories.Descendants("pt") {
					idx, err := strconv.Atoi(pt.Attr("idx"))
					if err != nil || idx < 0 || idx > 8191 {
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
			data.series = append(data.series, v)
		}
	}
	if data.count == 0 || data.count*len(data.series) > 16384 {
		return nil
	}
	if data.kind == "pieChart" || data.kind == "doughnutChart" {
		if len(data.series) != 1 || data.lo < 0 || data.hi == 0 {
			return nil
		}
	}
	if data.lo == data.hi {
		data.hi = 1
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
	if ch.kind == "pieChart" || ch.kind == "doughnutChart" {
		ch.drawPie(p, r, top, font)
		return
	}
	if ch.horizontal {
		left = r.X + r.W*.26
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
	xy := func(x float32, y float64) (float32, float32) {
		f := float32((y - ch.lo) / (ch.hi - ch.lo))
		if ch.horizontal {
			return left + f*(right-left), top + x*(bottom-top)
		}
		return left + x*(right-left), bottom - f*(bottom-top)
	}
	for i := 0; i <= 4; i++ {
		value := ch.lo + (ch.hi-ch.lo)*float64(i)/4
		a, b := xy(0, value)
		d, f := xy(1, value)
		p.Line(a, b, d, f, max(.5, font*.06), slideBlack.Alpha(.12))
		if ch.horizontal {
			b = bottom + font*.3
			a -= font * .6
		} else {
			a = r.X + font*.4
			b -= font * .45
		}
		p.Text(a, b, strconv.FormatFloat(value, 'g', 3, 64), font*.78, ink)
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
	for j, s := range ch.series {
		var prevX, prevY float32
		connected := false
		for i := 0; i < ch.count; i++ {
			value, present := s.values[i]
			if !present {
				connected = false
				continue
			}
			if ch.kind == "lineChart" {
				x, y := xy((float32(i)+.5)*step, value)
				if connected {
					p.Line(prevX, prevY, x, y, font*.15, s.color)
				}
				p.Fill(ui.Rect{X: x - font*.15, Y: y - font*.15, W: font * .3, H: font * .3}, s.color, font*.15)
				prevX, prevY, connected = x, y, true
			} else {
				w := step * .72 / float32(len(ch.series))
				x := (float32(i)+.14)*step + float32(j)*w
				a, b := xy(x, 0)
				d, f := xy(x+w*.94, value)
				p.Fill(ui.Rect{X: min(a, d), Y: min(b, f), W: max(a, d) - min(a, d), H: max(b, f) - min(b, f)}, s.color, 0)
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
