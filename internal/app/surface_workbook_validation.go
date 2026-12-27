package app

import (
	"errors"
	"html"
	"math"
	"strconv"
	"strings"

	"block/internal/theme"
	"github.com/xuri/excelize/v2"
)

type worksheetValidation struct {
	span        worksheetRange
	rule        *excelize.DataValidation
	unsupported bool
}

func (part *workbookSheet) readValidations(f *excelize.File, name string) error {
	rules, err := f.GetDataValidations(name)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		stop := rule.ShowErrorMessage
		if rule.ErrorStyle != nil {
			stop = *rule.ErrorStyle == "stop"
		}
		if !stop || rule.Type == "" || rule.Type == "none" {
			continue
		}
		// Excelize leaves numeric XML character references in list labels.
		if rule.Type == "list" && strings.Contains(rule.Formula1, "&#") {
			rule.Formula1 = html.UnescapeString(rule.Formula1)
		}
		v := worksheetValidation{rule: rule}
		_, known := v.accepts("1", float64(1))
		v.unsupported = !known
		for _, ref := range strings.Fields(rule.Sqref) {
			start, end, ok := strings.Cut(strings.ReplaceAll(ref, "$", ""), ":")
			if !ok {
				end = start
			}
			span, err := worksheetBounds(start, end)
			if err != nil {
				return err
			}
			v.span = span
			part.validations = append(part.validations, v)
		}
	}
	return nil
}

// Enforce Stop rules locally only when the constraint is self-contained.
func (part *workbookSheet) validate(p csvPoint, text string, typed any) error {
	for _, v := range part.validations {
		if !v.span.contains(p) {
			continue
		}
		ok, known := v.accepts(text, typed)
		if !known {
			return errors.New(theme.Tr("无法核对该单元格的数据验证规则，请在 Excel 中编辑。", "Edit this cell in Excel to validate its rule."))
		}
		if !ok {
			if msg := v.rule.Error; msg != nil && *msg != "" {
				return errors.New(*msg)
			}
			return errors.New(theme.Tr("输入不符合单元格的数据验证规则。", "The value violates the cell’s data validation rule."))
		}
	}
	return nil
}

func (v worksheetValidation) accepts(text string, typed any) (bool, bool) {
	rule := v.rule
	if text == "" {
		return rule.AllowBlank, true
	}
	if _, formula := typed.(worksheetFormula); formula {
		return false, false
	}
	var number float64
	switch rule.Type {
	case "list":
		list := rule.Formula1
		if len(list) < 2 || list[0] != '"' || list[len(list)-1] != '"' {
			return false, false
		}
		for _, option := range strings.Split(list[1:len(list)-1], ",") {
			if strings.EqualFold(text, option) {
				return true, true
			}
		}
		return false, true
	case "whole", "decimal":
		n, ok := typed.(float64)
		if !ok || rule.Type == "whole" && math.Trunc(n) != n {
			return false, true
		}
		number = n
	default:
		return false, false
	}
	a, err := strconv.ParseFloat(rule.Formula1, 64)
	if err != nil {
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
		b, err := strconv.ParseFloat(rule.Formula2, 64)
		if err != nil {
			return false, false
		}
		return (number >= a && number <= b) != (rule.Operator == "notBetween"), true
	}
	return false, false
}
