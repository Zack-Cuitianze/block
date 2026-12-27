package office

import (
	"errors"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A category range is normally repeated once per series in the drawing.
// Present it once and edit every copy of its cache together.
type ChartTable struct {
	Columns   []*ChartColumn
	Rows      int
	source    *Package
	workbook  string
	part      string
	Calculate ChartCalculator
}

type ChartColumn struct {
	Name                         string
	Values                       []string
	Numeric, Category, CanRename bool
	role                         string
	heading                      *chartRange
	ranges                       []*chartRange
}

type chartRange struct {
	cache   *Node
	formula string
	points  map[int]*Node
	values  []string
	numeric bool
	heading bool
	round   bool
}

var (
	ErrChartSource   = errors.New("unsupported or protected chart data source")
	ErrChartNegative = errors.New("pie and doughnut charts require nonnegative data")
	ErrChartRecalc   = errors.New("cannot safely refresh dependent formulas")
	ErrChartValue    = errors.New("invalid chart value")
	ErrChartFormula  = errors.New("cannot replace a formula in the embedded worksheet")
)

const MaxChartValue = 1e100

func validNumber(text string) bool {
	v, err := strconv.ParseFloat(text, 64)
	return err == nil && math.Abs(v) <= MaxChartValue && !strings.ContainsAny(text, "xXpP_")
}

func validChartText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	units := 0
	for _, r := range value {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff {
			return false
		}
		units++
		if r > 0xffff {
			units++
		}
		if units > 32767 {
			return false
		}
	}
	return true
}

func chartValues(n *Node) (*chartRange, error) {
	a := &chartRange{points: map[int]*Node{}, heading: n.Local == "tx"}
	if n.Local == "tx" && n.Child("v") != nil {
		a.points[0] = n.Child("v")
		a.values = []string{a.points[0].Text}
		return a, nil
	}
	for _, v := range n.Children {
		switch v.Local {
		case "strRef", "numRef":
			a.numeric = v.Local == "numRef"
			if v.Child("f") == nil || v.Child("f").Text == "" {
				return nil, ErrChartSource
			}
			a.formula = v.Child("f").Text
			a.cache = v.Child(strings.TrimSuffix(v.Local, "Ref") + "Cache")
		case "strLit", "numLit":
			a.numeric = v.Local == "numLit"
			a.cache = v
		}
	}
	if a.cache == nil {
		return nil, ErrChartSource
	}
	count := 0
	if c := a.cache.Child("ptCount"); c != nil {
		num, err := strconv.Atoi(c.Attr("val"))
		if err != nil || num < 0 || num > 8192 {
			return nil, errLimit
		}
		count = num
	}
	for _, p := range a.cache.All("pt") {
		i, err := strconv.Atoi(p.Attr("idx"))
		if err != nil || i < 0 || i >= 8192 || p.Child("v") == nil || a.points[i] != nil {
			return nil, ErrChartSource
		}
		a.points[i] = p.Child("v")
		count = max(count, i+1)
	}
	if count == 0 {
		return nil, ErrChartSource
	}
	a.values = make([]string, count)
	for i, p := range a.points {
		a.values[i] = p.Text
	}
	return a, nil
}

func (p *Package) ChartData(ref *Node) (*ChartTable, error) {
	if ref == nil || p.ReadOnly {
		return nil, ErrChartSource
	}
	name := p.Rel(ref.Part, ref.RelID())
	return p.chartData(name)
}

func (p *Package) chartData(name string) (*ChartTable, error) {
	root, err := p.XML(name)
	if err != nil || root.Local != "chartSpace" || root.Child("pivotSource") != nil || root.Child("protection") != nil {
		return nil, ErrChartSource
	}
	t := &ChartTable{source: p, part: name}
	if ext := root.Child("externalData"); ext != nil {
		t.workbook = p.Rel(name, ext.RelID())
		if !strings.EqualFold(path.Ext(t.workbook), ".xlsx") || !p.Has(t.workbook) || p.RelType(name, "package") != t.workbook {
			return nil, ErrChartSource
		}
	}
	plot := root.Child("chart").Child("plotArea")
	if plot == nil {
		return nil, ErrChartSource
	}
	total := 0
	for _, kind := range plot.Children {
		for _, ser := range kind.All("ser") {
			var heading *chartRange
			if n := ser.Child("tx"); n != nil {
				heading, _ = chartValues(n)
			}
			for _, role := range []string{"cat", "xVal", "val", "yVal", "bubbleSize"} {
				n := ser.Child(role)
				if n == nil {
					continue
				}
				data, err := chartValues(n)
				if err != nil {
					return nil, err
				}
				data.round = role == "val" && (kind.Local == "doughnutChart" || kind.Local == "pieChart")
				total += len(data.values)
				if total > 65536 {
					return nil, errLimit
				}
				category := role == "cat" || role == "xVal"
				if category && t.mergeRange(role, data) {
					continue
				}
				c := &ChartColumn{Category: category, Numeric: data.numeric, role: role, Values: slices.Clone(data.values), ranges: []*chartRange{data}}
				if role == "xVal" {
					c.Name = "X"
				}
				if role == "bubbleSize" {
					c.Name = "Z"
				}
				if (role == "val" || role == "yVal") && heading != nil && len(heading.values) == 1 {
					c.Name, c.heading, c.CanRename = heading.values[0], heading, true
				}
				t.Rows = max(t.Rows, len(data.values))
				t.Columns = append(t.Columns, c)
			}
		}
	}
	if t.Rows == 0 || len(t.Columns) > 128 || p.ReadOnly {
		return nil, ErrChartSource
	}
	return t, nil
}

func (t *ChartTable) mergeRange(role string, data *chartRange) bool {
	for _, c := range t.Columns {
		if c.role == role && c.Numeric == data.numeric && slices.Equal(c.Values, data.values) && c.ranges[0].formula == data.formula {
			c.ranges = append(c.ranges, data)
			return true
		}
	}
	return false
}

func (t *ChartTable) Changed() bool {
	for _, c := range t.Columns {
		if c.CanRename && c.Name != c.heading.values[0] || !slices.Equal(c.Values, c.ranges[0].values) {
			return true
		}
	}
	return false
}

// Apply stages the drawing cache and its actual source range in one outer
// archive transaction. An inner write failure aborts the entire operation.
func (t *ChartTable) Apply(e *Editor) {
	if t.source != e.pkg {
		e.Fail(ErrChartSource)
		return
	}
	changes := map[chartCell]chartEntry{}
	ranges := map[*chartRange][]string{}
	for _, c := range t.Columns {
		if c.CanRename {
			ranges[c.heading] = []string{c.Name}
		}
		for _, a := range c.ranges {
			ranges[a] = c.Values
		}
	}
	// An input cell can appear in several series, even in overlapping ranges.
	// Resolve all edits before touching a cache so every occurrence agrees.
	for a, values := range ranges {
		if err := a.collect(values, t.workbook != "", changes); err != nil {
			e.Fail(err)
			return
		}
	}
	if len(changes) > 0 {
		raw, err := e.pkg.Read(t.workbook)
		if err != nil {
			e.Fail(err)
			return
		}
		out, err := updateEmbeddedSheet(raw, changes, t.Calculate)
		if err != nil {
			e.Fail(err)
			return
		}
		if err = t.includeRelated(ranges); err != nil {
			e.Fail(err)
			return
		}
		e.RemovePart(t.workbook)
		e.added[t.workbook] = out
	}
	for a, values := range ranges {
		a.update(e, values, changes)
		if e.err != nil {
			return
		}
	}
}

// A chart copied within a document may still reference the same workbook.
// Refresh its cache in this transaction too or leave both charts alone.
func (t *ChartTable) includeRelated(ranges map[*chartRange][]string) error {
	for rel := range t.source.files {
		if !strings.HasSuffix(rel, ".xml.rels") || path.Base(path.Dir(rel)) != "_rels" {
			continue
		}
		src := path.Join(path.Dir(path.Dir(rel)), strings.TrimSuffix(path.Base(rel), ".rels"))
		if src == t.part || !strings.Contains(src, "/charts/") || t.source.RelType(src, "package") != t.workbook {
			continue
		}
		other, err := t.source.chartData(src)
		if err != nil || other.workbook != t.workbook {
			return ErrChartSource
		}
		for _, c := range other.Columns {
			if c.heading != nil {
				ranges[c.heading] = c.heading.values
			}
			for _, r := range c.ranges {
				ranges[r] = r.values
			}
		}
	}
	return nil
}

func (a *chartRange) collect(values []string, linked bool, changes map[chartCell]chartEntry) error {
	if len(values) != len(a.values) {
		return ErrChartSource
	}
	for i, value := range values {
		if value == a.values[i] {
			continue
		}
		if a.numeric {
			value = strings.TrimSpace(value)
		}
		if !validChartText(value) || a.numeric && value != "" && !validNumber(value) {
			return ErrChartValue
		}
		if a.formula != "" && strings.ContainsAny(a.formula, "[]") {
			return ErrChartSource
		}
		if linked && a.formula != "" {
			addr, ok := chartAddress(a.formula, i, len(values))
			if !ok {
				return ErrChartSource
			}
			next := chartEntry{value, a.numeric}
			if prev, exists := changes[addr]; exists && prev != next {
				return ErrChartSource
			}
			changes[addr] = next
		}
	}
	return nil
}

func (a *chartRange) update(e *Editor, values []string, changes map[chartCell]chartEntry) {
	for i, value := range values {
		if len(changes) > 0 && a.formula != "" {
			if addr, ok := chartAddress(a.formula, i, len(values)); ok {
				if next, found := changes[addr]; found {
					if next.numeric != a.numeric {
						e.Fail(ErrChartSource)
						return
					}
					value = next.text
				}
			}
		}
		if value == a.values[i] {
			continue
		}
		if a.numeric {
			value = strings.TrimSpace(value)
		}
		if a.round {
			if n, _ := strconv.ParseFloat(value, 64); n < 0 {
				e.Fail(ErrChartNegative)
				return
			}
		}
		v := a.points[i]
		if value == "" && a.cache != nil && !a.heading {
			if v != nil {
				e.Delete(v.Parent())
			}
			continue
		}
		if v == nil {
			var before *Node
			for _, p := range a.cache.Children {
				if p.Local == "extLst" {
					before = p
					break
				}
				if p.Local == "pt" {
					idx, _ := strconv.Atoi(p.Attr("idx"))
					if idx > i {
						before = p
						break
					}
				}
			}
			pt := e.Insert(a.cache, before, "c:pt")
			e.SetAttr(pt, "idx", strconv.Itoa(i))
			v = e.Append(pt, "c:v")
		}
		e.SetText(v, value)
	}
}
