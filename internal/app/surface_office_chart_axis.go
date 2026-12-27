package app

import (
	"math"
	"strconv"

	"block/internal/office"
)

type chartAxis struct {
	spec                        *office.Node
	lo, hi, positive            float64
	seen, log, reverse, percent bool
}

func (ch *officeChart) round() bool { return ch.kind == "pieChart" || ch.kind == "doughnutChart" }

func chartNumbers(src *office.Node) map[int]float64 {
	values := map[int]float64{}
	for _, pt := range src.Descendants("pt") {
		idx, err := strconv.Atoi(pt.Attr("idx"))
		if err != nil || idx < 0 || idx >= 8192 {
			return nil
		}
		if label := pt.Child("v"); label != nil {
			y, err := strconv.ParseFloat(label.Text, 64)
			if err == nil && !math.IsNaN(y) && math.Abs(y) <= office.MaxChartValue {
				values[idx] = y
			}
		}
	}
	return values
}

// Positive and negative stacks grow from opposite sides of zero. Preserve
// missing values as gaps and normalize per category for percent stacks.
func stackChart(series []officeSeries, count int, percent bool) {
	for j := range series {
		series[j].floor = make(map[int]float64)
	}
	for i := 0; i < count; i++ {
		var positive, negative, total float64
		if percent {
			for _, s := range series {
				total += math.Abs(s.values[i])
			}
		}
		for _, s := range series {
			y, ok := s.values[i]
			if !ok {
				continue
			}
			if total > 0 {
				y /= total
			}
			base := &positive
			if y < 0 {
				base = &negative
			}
			s.floor[i] = *base
			*base += y
			s.values[i] = *base
		}
	}
}

func (a *chartAxis) include(v float64) {
	if !a.seen {
		a.lo = v
		a.hi = v
		a.seen = true
	}
	a.lo = min(a.lo, v)
	a.hi = max(a.hi, v)
	if v > 0 && (a.positive == 0 || a.positive > v) {
		a.positive = v
	}
}

func (a *chartAxis) finish(numericX bool) bool {
	if !a.seen {
		return false
	}
	a.log = a.spec.Child("logBase") != nil
	a.reverse = a.spec.Child("orientation").Attr("val") == "maxMin"
	if a.log {
		if a.positive <= 0 {
			return false
		}
		a.lo = a.positive
	} else if !numericX {
		a.lo = min(0, a.lo)
		a.hi = max(0, a.hi)
	}
	if a.lo == a.hi {
		if a.log {
			a.lo /= 10
		} else if numericX {
			a.lo -= 1
			a.hi += 1
		} else {
			a.hi = 1
		}
	}
	for key, bound := range map[string]*float64{"min": &a.lo, "max": &a.hi} {
		if spec := a.spec.Child(key); spec != nil {
			v, err := strconv.ParseFloat(spec.Attr("val"), 64)
			if err != nil || math.IsNaN(v) || math.Abs(v) > 1e100 {
				return false
			}
			*bound = v
		}
	}
	if a.log {
		if a.lo <= 0 {
			return false
		}
		a.lo, a.hi = math.Log(a.lo), math.Log(a.hi)
	}
	return a.hi > a.lo
}

func (a *chartAxis) ratio(value float64) float32 {
	if a.log {
		value = math.Log(max(value, math.SmallestNonzeroFloat64))
	}
	t := max(0, min(1, (value-a.lo)/(a.hi-a.lo)))
	if a.reverse {
		t = 1 - t
	}
	return float32(t)
}

func (a *chartAxis) label(t float32) string {
	if a.reverse {
		t = 1 - t
	}
	v := a.lo + float64(t)*(a.hi-a.lo)
	if a.log {
		v = math.Exp(v)
	}
	if a.percent {
		return strconv.FormatFloat(v*100, 'f', 0, 64) + "%"
	}
	if v != 0 && math.Abs(v) >= .01 && math.Abs(v) < 100000 {
		scale := math.Pow10(2 - int(math.Floor(math.Log10(math.Abs(v)))))
		return strconv.FormatFloat(math.Round(v*scale)/scale, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'g', 3, 64)
}
