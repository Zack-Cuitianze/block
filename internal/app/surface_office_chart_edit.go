package app

import (
	"errors"
	"fmt"
	"strconv"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	"github.com/xuri/excelize/v2"
)

type chartEditor struct {
	table   *office.ChartTable
	open    bool
	message string
	offset  int
	rows    ui.ListState
}

func (v *officeView) selectedChart() *office.Node {
	if v.active != nil {
		return nil
	}
	switch doc := v.content.(type) {
	case *slideDeck:
		if o := doc.selectedObject(); o != nil && o.node.Local == "graphicFrame" {
			return o.node.Find("chart")
		}
	case *wordDocument:
		if doc.picked != nil && v.selected != nil {
			for p := doc.picked.Parent(); p != nil; p = p.Parent() {
				if p == v.selected {
					return doc.picked.Find("chart")
				}
			}
		}
	}
	return nil
}

func chartEditError(err error) string {
	switch {
	case errors.Is(err, office.ErrChartRecalc):
		return theme.Tr("无法重新计算内嵌工作簿中的公式，未保存修改。请在原应用中编辑。", "The embedded formulas could not be recalculated. No changes were saved. Edit in the original application.")
	case errors.Is(err, office.ErrChartNegative):
		return theme.Tr("饼图和圆环图只能填写零或正数。", "Enter zero or a positive number for pie and doughnut charts.")
	case errors.Is(err, office.ErrChartValue):
		return theme.Tr("请填写绝对值不超过 10¹⁰⁰ 的数字，缺失的数值可留空。", "Enter numbers between −10¹⁰⁰ and 10¹⁰⁰ or leave the cell blank.")
	case errors.Is(err, office.ErrChartFormula):
		return theme.Tr("此数据由公式计算，请在源工作簿中修改。", "This value is calculated. Edit the formula in its source workbook.")
	case errors.Is(err, office.ErrChartSource):
		return theme.Tr("此图表的数据源受保护、链接到外部或引用过于复杂，请在原应用中编辑。", "This chart has a protected, external or complex source. Edit it in the original application.")
	}
	return sourceSaveErrorText(err)
}

func chartCalculation(f *excelize.File) func(string, string) (string, error) {
	calc := newWorksheetCalculation(f)
	return func(sheet, cell string) (string, error) {
		if !calc.local(worksheetRef{sheet, cell}, 0) {
			return "", office.ErrChartRecalc
		}
		return f.CalcCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	}
}

func (s *TabSurface) openChartEditor(ref *office.Node) {
	v := s.office
	if v.pkg.ReadOnly || v.playing || v.legacy || v.active != nil {
		return
	}
	t, err := v.pkg.ChartData(ref)
	edit := &chartEditor{table: t, open: true}
	if err != nil {
		edit.message = chartEditError(err)
	} else {
		t.Calculate = chartCalculation
	}
	v.chartEdit = edit
}

func (s *TabSurface) renderChartEditor(c *ui.Context) {
	edit := s.office.chartEdit
	t := edit.table
	pal := theme.Ocean()
	title := theme.Tr("编辑图表数据", "Edit chart data")
	w, h := c.Size()
	width := min(float32(730), w-2*theme.ModalMarginCentered)
	visible := max(1, int((width-theme.Space24*2-theme.HeightControl)/125))
	if t != nil {
		visible = min(visible, len(t.Columns))
		edit.offset = min(edit.offset, len(t.Columns)-visible)
	}
	discard, submit := false, false
	bui.Dialog(c, "chart-editor", title, &edit.open, bui.ModalLayout{Width: width, Centered: true}, func() {
		ui.Column(c).FillWidth().Padding(theme.Space16).Gap(theme.Space12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
				ui.Text(c, title).FontSize(theme.FontTitle).FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine()
				ui.Box(c).Grow(1)
				if t == nil {
					return
				}
				if visible < len(t.Columns) {
					if bui.IconButton(c, icons.ChevronLeft, bui.IconButtonOptions{ID: "chart-left", Tooltip: theme.Tr("上一组列", "Previous columns"), Disabled: edit.offset == 0}).Clicked() {
						edit.offset = max(0, edit.offset-visible)
						c.Invalidate()
					}
					ui.Text(c, fmt.Sprintf("%d–%d / %d", edit.offset+1, edit.offset+visible, len(t.Columns))).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
					if bui.IconButton(c, icons.ChevronRight, bui.IconButtonOptions{ID: "chart-right", Tooltip: theme.Tr("下一组列", "Next columns"), Disabled: edit.offset+visible >= len(t.Columns)}).Clicked() {
						edit.offset = min(len(t.Columns)-visible, edit.offset+visible)
						c.Invalidate()
					}
				} else {
					ui.Text(c, fmt.Sprintf(theme.Tr("%d 行，%d 列", "%d rows, %d columns"), t.Rows, len(t.Columns))).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
				}
			})
			if t != nil {
				edit.row(c, -1, visible)
				bui.Divider(c)
				rowH := theme.HeightCompact + theme.Space8
				height := min(float32(t.Rows)*rowH, max(rowH*2, min(rowH*12, h-238)))
				list := ui.List(c.Key("chart-data-rows"), &edit.rows, t.Rows, func(i int) { edit.row(c, i, visible) }).Height(height).FillWidth().Label(theme.Tr("图表数据", "Chart data"))
				bui.AutoHideScrollbars(c, list)
				bui.Divider(c)
			}
			if edit.message != "" {
				ui.Text(c, edit.message).TextColor(pal.Danger).FontSize(theme.FontBody).FillWidth().Wrap()
			}
			ui.Row(c).FillWidth().Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				if t == nil {
					if bui.BtnClose(c, "chart-close", bui.PresetOptions{}).Clicked() {
						edit.open = false
					}
					return
				}
				if bui.BtnCancel(c, "chart-cancel", bui.PresetOptions{}).Clicked() {
					discard, edit.open = true, false
				}
				if bui.BtnConfirm(c, "chart-save", bui.PresetOptions{Label: theme.Tr("保存数据", "Save data"), Disabled: !t.Changed()}).Clicked() && edit.open {
					edit.message = ""
					submit = true
				}
			})
		})
	})
	changed := t != nil && t.Changed()
	s.office.dirty.Store(changed)
	if !edit.open {
		if changed && !discard {
			edit.open = true
			edit.message = theme.Tr("有未保存的修改。请保存数据，或点「取消」放弃修改。", "Unsaved changes. Save data or choose Cancel to discard them.")
		} else {
			s.office.chartEdit = nil
			s.office.dirty.Store(false)
		}
		c.Invalidate()
	} else if submit {
		_ = s.saveOffice()
		c.Invalidate()
	}
}

func (edit *chartEditor) row(c *ui.Context, r, count int) {
	pal := theme.Ocean()
	ui.Row(c).FillWidth().Height(theme.HeightCompact + theme.Space8).Gap(theme.Space8).PaddingX(theme.Space4).AlignItems(ui.Center).Children(func() {
		rowLabel := "#"
		if r >= 0 {
			rowLabel = strconv.Itoa(r + 1)
		}
		ui.Text(c, rowLabel).Width(theme.HeightControl).TextColor(pal.TextSecondary).FontSize(theme.FontSmall).SingleLine()
		for i := edit.offset; i < edit.offset+count; i++ {
			col := edit.table.Columns[i]
			title := col.Name
			if title == "" {
				if col.Category {
					title = theme.Tr("分类", "Category")
				} else {
					title = fmt.Sprintf(theme.Tr("系列 %d", "Series %d"), i+1)
				}
			}
			ui.Column(c.Key(i)).Width(0).Grow(1).MinWidth(0).Children(func() {
				if r < 0 && !col.CanRename {
					ui.Text(c, title).FillWidth().TextColor(pal.TextSecondary).FontSize(theme.FontBody).SingleLine()
					return
				}
				if r >= len(col.Values) {
					return
				}
				val := &col.Name
				label := fmt.Sprintf(theme.Tr("第 %d 列名称", "Column %d name"), i+1)
				if r >= 0 {
					val = &col.Values[r]
					label = fmt.Sprintf(theme.Tr("%s，第 %d 行", "%s, row %d"), title, r+1)
				}
				frame, input := bui.TextInput(c, val, bui.TextInputOptions{ID: fmt.Sprintf("chart-cell-%d-%d", r, i), Label: label})
				frame.FillWidth()
				if input.Changed() {
					edit.message = ""
					c.Invalidate()
				}
			})
		}
	})
}
