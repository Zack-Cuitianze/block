package app

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/xuri/efp"
	"github.com/xuri/excelize/v2"
)

type worksheetValidation struct {
	span   worksheetRange
	origin csvPoint
	rule   *excelize.DataValidation
	stop   bool
}

// GetDataValidations decodes the predefined XML entities but leaves numeric
// ones encoded, making a literal "&amp;#65;" indistinguishable from "&#65;".
// Read the formula text from the original XML so it is decoded exactly once.
func worksheetValidationRules(f *excelize.File, name string, raw []byte) ([]*excelize.DataValidation, error) {
	rules, err := f.GetDataValidations(name)
	if err != nil || len(rules) == 0 {
		return rules, err
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	index := 0
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		el, ok := token.(xml.StartElement)
		if !ok || el.Name.Local != "dataValidation" {
			continue
		}
		type operand struct {
			Text   string `xml:",chardata"`
			Nested string `xml:"f"`
		}
		var rule struct {
			First  operand `xml:"formula1"`
			Second operand `xml:"formula2"`
		}
		if err := d.DecodeElement(&rule, &el); err != nil {
			return nil, err
		}
		if index >= len(rules) {
			return nil, unresolvedValidation()
		}
		value := func(o operand) string {
			if o.Nested != "" {
				return o.Nested
			}
			return o.Text
		}
		rules[index].Formula1, rules[index].Formula2 = value(rule.First), value(rule.Second)
		index++
	}
	if index != len(rules) {
		return nil, unresolvedValidation()
	}
	return rules, nil
}

func (part *workbookSheet) readValidations(f *excelize.File, name string, raw []byte) error {
	rules, err := worksheetValidationRules(f, name, raw)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		stop := rule.ShowErrorMessage && (rule.ErrorStyle == nil || *rule.ErrorStyle == "stop")
		if (!stop && rule.Type != "list") || rule.Type == "" || rule.Type == "none" {
			continue
		}
		var origin csvPoint
		for i, ref := range strings.Fields(rule.Sqref) {
			start, end, ok := strings.Cut(strings.ReplaceAll(ref, "$", ""), ":")
			if !ok {
				end = start
			}
			span, err := worksheetBounds(start, end)
			if err != nil {
				return err
			}
			if i == 0 {
				origin = span.first
			}
			part.validations = append(part.validations, worksheetValidation{span, origin, rule, stop})
		}
	}
	return nil
}

func (part *workbookSheet) hasValidation(p csvPoint) bool {
	for _, v := range part.validations {
		if v.stop && v.span.contains(p) {
			return true
		}
	}
	return false
}

func (b *workbookView) validateEdit(p csvPoint, value string) error {
	part := b.current()
	if _, err := part.checkEdit(p, value); err != nil {
		return err
	}
	if !part.hasValidation(p) {
		return nil
	}
	base := part.grid.sheet
	if base == nil {
		base = part.saved
	}
	next := &csvSheet{rows: slices.Clone(base.rows)}
	row := slices.Clone(next.rows[p.row])
	if p.col >= len(row) {
		row = append(row, make([]string, p.col+1-len(row))...)
	}
	row[p.col] = value
	next.rows[p.row] = row
	return b.validateChanges(next)
}

// Validate the entire proposed paste against a private workbook before any
// edits enter the undo stack. A rule may depend on another cell in the paste.
func (b *workbookView) validateChanges(next *csvSheet) (err error) {
	part := b.current()
	prev := part.saved
	if len(part.validations) == 0 {
		return part.changes(prev, next, nil)
	}
	var pending []csvPoint
	for i, row := range next.rows {
		if i < len(prev.rows) && slices.Equal(prev.rows[i], row) {
			continue
		}
		width := len(row)
		if i < len(prev.rows) {
			width = max(width, len(prev.rows[i]))
		}
		for j := 0; j < width; j++ {
			p := csvPoint{i, j}
			if prev.value(i, j) != next.value(i, j) && part.hasValidation(p) {
				pending = append(pending, p)
			}
		}
	}
	if len(pending) == 0 {
		return part.changes(prev, next, nil)
	}
	defer func() {
		if recover() != nil {
			err = unresolvedValidation()
		}
	}()
	f, err := openWorkbook(b.data)
	if err != nil {
		return err
	}
	defer f.Close()
	draft := *part
	draft.rich, draft.inferred = nil, nil
	if err = draft.changes(prev, next, f); err != nil {
		return err
	}
	calc := newWorksheetCalculation(f)
	for _, p := range pending {
		addr, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
		for _, v := range part.validations {
			if !v.stop || !v.span.contains(p) {
				continue
			}
			ok, known := v.accepts(calc, worksheetRef{b.active, addr}, p, next.value(p.row, p.col))
			if !known {
				return fmt.Errorf("%s: %w", addr, unresolvedValidation())
			}
			if !ok {
				msg := theme.Tr("输入不符合单元格的数据验证规则。", "The value violates the cell’s data validation rule.")
				if v.rule.Error != nil && *v.rule.Error != "" {
					msg = *v.rule.Error
				}
				return fmt.Errorf("%s: %s", addr, msg)
			}
		}
	}
	return nil
}

func unresolvedValidation() error {
	return errors.New(theme.Tr("无法核对该单元格的数据验证规则，请在 Excel 中编辑。", "Edit this cell in Excel to validate its rule."))
}

func (c *worksheetCalculation) raw(ref worksheetRef) (string, bool) {
	if !c.local(ref, 0) {
		return "", false
	}
	opts := excelize.Options{RawCellValue: true}
	if expr, err := c.f.GetCellFormula(ref.sheet, ref.cell); err != nil {
		return "", false
	} else if expr != "" {
		value, err := c.f.CalcCellValue(ref.sheet, ref.cell, opts)
		return value, err == nil
	}
	value, err := c.f.GetCellValue(ref.sheet, ref.cell, opts)
	return value, err == nil
}

func (c *worksheetCalculation) evaluate(ref worksheetRef, expr string, offset csvPoint) (string, bool) {
	return c.evaluateAt(ref, expr, offset, 0)
}

// The scratch sheet only exists in a throwaway calculation image. Qualify
// relative references so they keep pointing at the proposed input sheet.
func (c *worksheetCalculation) evaluateAt(ref worksheetRef, expr string, offset csvPoint, depth int) (string, bool) {
	expr = strings.TrimPrefix(strings.TrimSpace(expr), "=")
	if n, err := strconv.ParseFloat(expr, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
		return expr, true
	}
	prepared, ok := c.prepare(ref, expr, depth, offset)
	if !ok {
		return "", false
	}
	tokens := worksheetTokens(prepared)
	if len(tokens) == 0 {
		return "", false
	}
	body := make([]efp.Token, 0, len(tokens))
	for i, t := range tokens {
		if t.TSubType == efp.TokenSubTypeRange && !strings.Contains(t.TValue, "!") {
			t.TValue = ref.sheet + "!" + t.TValue
		}
		body = append(body, t)
		if t.TType == efp.TokenTypeFunction && t.TSubType == efp.TokenSubTypeStart {
			switch functionName(t) {
			case "ARRAY", "ARRAYROW":
				return "", false
			case "ROW", "COLUMN":
				if tokens[i+1].TSubType == efp.TokenSubTypeStop {
					body = append(body, efp.Token{TType: efp.TokenTypeOperand, TSubType: efp.TokenSubTypeRange, TValue: ref.sheet + "!" + ref.cell})
				}
			}
		}
	}
	if c.scratch == "" {
		for i := 0; ; i++ {
			sheet := "_BlockRule" + strconv.Itoa(i)
			if idx, _ := c.f.GetSheetIndex(sheet); idx >= 0 {
				continue
			}
			if _, err := c.f.NewSheet(sheet); err != nil {
				return "", false
			}
			c.scratch = sheet
			break
		}
	}
	if c.f.SetCellFormula(c.scratch, "A1", formulaText(body)) != nil {
		return "", false
	}
	v, err := c.f.CalcCellValue(c.scratch, "A1", excelize.Options{RawCellValue: true})
	return v, err == nil
}

func (v worksheetValidation) accepts(c *worksheetCalculation, ref worksheetRef, p csvPoint, text string) (bool, bool) {
	rule := v.rule
	text = strings.TrimPrefix(text, "'")
	if text == "" {
		return rule.AllowBlank, true
	}
	offset := csvPoint{p.row - v.origin.row, p.col - v.origin.col}
	if rule.Type == "custom" {
		res, ok := c.evaluate(ref, rule.Formula1, offset)
		if !ok {
			return false, false
		}
		if n, err := strconv.ParseFloat(res, 64); err == nil {
			return n != 0, true
		}
		return strings.EqualFold(res, "TRUE"), true
	}
	raw, ok := c.raw(ref)
	if !ok {
		return false, false
	}
	var number float64
	switch rule.Type {
	case "list":
		return v.visitList(c, ref, offset, func(label string) bool { return strings.EqualFold(label, text) || strings.EqualFold(label, raw) })
	case "textLength":
		number = float64(utf8.RuneCountInString(raw))
	case "whole", "decimal", "date", "time":
		kind, err := c.f.GetCellType(ref.sheet, ref.cell)
		if err != nil {
			return false, false
		}
		if kind == excelize.CellTypeInlineString || kind == excelize.CellTypeSharedString {
			return false, true
		}
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || rule.Type == "whole" && math.Trunc(n) != n {
			return false, true
		}
		number = n
	default:
		return false, false
	}
	operand := func(expr string) (float64, bool) {
		raw, ok := c.evaluate(ref, expr, offset)
		n, e := strconv.ParseFloat(raw, 64)
		return n, ok && e == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	a, ok := operand(rule.Formula1)
	if !ok {
		return false, false
	}
	switch rule.Operator {
	case "equal":
		return number == a, true
	case "notEqual":
		return number != a, true
	case "greaterThan":
		return number > a, true
	case "lessThan":
		return number < a, true
	case "greaterThanOrEqual":
		return number >= a, true
	case "lessThanOrEqual":
		return number <= a, true
	case "", "between", "notBetween":
		b, ok := operand(rule.Formula2)
		if !ok {
			return false, false
		}
		return (number >= a && number <= b) != (rule.Operator == "notBetween"), true
	}
	return false, false
}

func (v worksheetValidation) visitList(c *worksheetCalculation, ref worksheetRef, offset csvPoint, matches func(string) bool) (bool, bool) {
	source := strings.TrimPrefix(v.rule.Formula1, "=")
	if len(source) >= 2 && source[0] == '"' && source[len(source)-1] == '"' {
		for _, label := range strings.Split(strings.ReplaceAll(source[1:len(source)-1], `""`, `"`), ",") {
			if matches(label) {
				return true, true
			}
		}
		return false, true
	}
	prepared, ok := c.prepare(ref, source, 0, offset)
	if !ok {
		return false, false
	}
	tokens := worksheetTokens(prepared)
	if len(tokens) != 1 || tokens[0].TSubType != efp.TokenSubTypeRange {
		return false, false
	}
	r, ok := parseWorksheetSpan(tokens[0].TValue)
	if !ok || r.first.col != r.last.col && r.first.row != r.last.row {
		return false, false
	}
	if r.sheet == "" {
		r.sheet = ref.sheet
	}
	for i := r.first.row; i <= r.last.row; i++ {
		for j := r.first.col; j <= r.last.col; j++ {
			cell, _ := excelize.CoordinatesToCellName(j, i)
			label, ok := c.raw(worksheetRef{r.sheet, cell})
			if !ok {
				return false, false
			}
			if matches(label) {
				return true, true
			}
		}
	}
	return false, true
}

// Resolve list data lazily on click, never in the grid's frame loop.
type worksheetList struct {
	sheet string
	cell  csvPoint
	menu  bui.DropdownSelectState
	items []bui.SelectOption
}

func (b *workbookView) listItems(v worksheetValidation, p csvPoint) (items []bui.SelectOption) {
	defer func() {
		if recover() != nil {
			items = nil
		}
	}()
	f, err := openWorkbook(b.data)
	if err != nil {
		return nil
	}
	defer f.Close()
	addr, _ := excelize.CoordinatesToCellName(p.col+1, p.row+1)
	ref := worksheetRef{b.active, addr}
	seen := make(map[string]bool)
	_, known := v.visitList(newWorksheetCalculation(f), ref, csvPoint{p.row - v.origin.row, p.col - v.origin.col}, func(label string) bool {
		if label == "" || seen[label] {
			return false
		}
		if strings.HasPrefix(label, "=") || len(items) >= 8192 {
			items = nil
			return true
		}
		seen[label] = true
		items = append(items, bui.SelectOption{ID: "worksheet-option-" + strconv.Itoa(len(items)), Label: csvLine(label), Value: label})
		return false
	})
	if !known {
		return nil
	}
	return items
}

func (s *TabSurface) renderWorksheetList(c *ui.Context, g *csvSheet, p csvPoint) {
	b := s.book
	list := &b.list
	if list.cell != p || list.sheet != b.active {
		*list = worksheetList{cell: p, sheet: b.active}
	}
	for _, v := range b.current().validations {
		if v.rule.Type != "list" || v.rule.ShowDropDown || !v.span.contains(p) {
			continue
		}
		btn := bui.DropdownTrigger(c, bui.DropdownTriggerOptions{ID: "worksheet-options", Label: theme.Tr("可选值", "Choices"), Open: list.menu.Open, Borderless: true}).Shrink(0)
		if btn.Clicked() {
			if list.menu.Open {
				list.menu.Open = false
				return
			}
			list.items = b.listItems(v, p)
			if len(list.items) == 0 {
				s.setSourceSaveStatus(theme.Tr("无法显示该列表，请直接输入。", "Cannot show this list. Enter a value directly."))
				return
			}
			list.menu = bui.DropdownSelectState{Open: true, PreferAbove: true, Cursor: -1}
		}
		if list.menu.Open {
			list.menu.TriggerRect = btn.LayoutBounds()
			if i := bui.SelectMenu(c, "worksheet-list", list.items, &list.menu, strings.TrimPrefix(g.value(p.row, p.col), "'")); i >= 0 {
				// Use the same commit path as typing, including Stop rules and undo.
				if edit := s.startCSVEdit(g); edit != nil {
					edit.value, edit.submit, edit.refocus = worksheetTextInput(list.items[i].Value), true, true
				}
			}
		}
		return
	}
}
