package app

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
	"github.com/xuri/excelize/v2"
)

// The XLSX is the document. Each visited sheet has its own undo history,
// selection and grid buffer. The grid is never a text source for the file.
type workbookView struct {
	next              string
	data              []byte
	names             []string
	active            string
	sheets            map[string]*workbookSheet
	menu              bui.DropdownSelectState
	locked            bool
	adding, focusName bool
	newName           string
}

type workbookSheet struct {
	grid       *csvView
	state      *codeed.State
	saved      *csvSheet
	inputs     [][]worksheetInput
	merges     []worksheetMerge
	hiddenRows map[int]bool
	hiddenCols [csvMaxColumns]bool
	readOnly   bool
}

type worksheetMerge struct{ first, last csvPoint }

// Merged cells all resolve to the top-left address in Excel. A paste or a
// clear over a covered cell must never change the visible value by accident.
func (part *workbookSheet) checkEdit(p csvPoint, value string) (any, error) {
	if part.readOnly {
		return nil, errors.New(theme.Tr("工作表受保护，只能查看。", "This worksheet is protected."))
	}
	if part.hiddenRows[p.row] || part.hiddenCols[p.col] {
		return nil, errors.New(theme.Tr("不能修改隐藏行或隐藏列。", "Cannot edit a hidden row or column."))
	}
	if part.input(p).kind == excelize.CellTypeFormula {
		return nil, errors.New(theme.Tr("公式单元格只读。", "Formula cells are read-only."))
	}
	for _, m := range part.merges {
		if p != m.first && p.row >= m.first.row && p.row <= m.last.row && p.col >= m.first.col && p.col <= m.last.col {
			return nil, errors.New(theme.Tr("请在合并区域的左上角编辑。", "Edit the top-left cell of the merged range."))
		}
	}
	if len(value) > 32767 && len(utf16.Encode([]rune(value))) > 32767 {
		return nil, errors.New(theme.Tr("单元格内容超过 Excel 的长度限制。", "The value exceeds Excel’s cell length limit."))
	}
	return part.input(p).parse(value)
}

func (b *workbookView) current() *workbookSheet { return b.sheets[b.active] }

func openWorkbook(data []byte) (*excelize.File, error) {
	return excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit: 96 << 20, UnzipXMLSizeLimit: 16 << 20,
	})
}

func (s *TabSurface) loadWorkbook() error {
	data := s.PreviewBytes
	f, err := openWorkbook(data)
	if err != nil {
		return err
	}
	defer f.Close()
	b := &workbookView{data: data, sheets: make(map[string]*workbookSheet)}
	for _, name := range f.GetSheetList() {
		visible, err := f.GetSheetVisible(name)
		if err != nil {
			return err
		}
		if visible {
			b.names = append(b.names, name)
		}
	}
	if len(b.names) == 0 {
		return errors.New(theme.Tr("没有可显示的工作表。", "No visible worksheets."))
	}
	b.locked = f.WorkBook.WorkbookProtection != nil && f.WorkBook.WorkbookProtection.LockStructure
	name := f.GetSheetName(f.GetActiveSheetIndex())
	if !slices.Contains(b.names, name) {
		name = b.names[0]
	}
	s.book = b
	s.PreviewBytes = nil
	s.DiskFingerprint = files.TextFingerprint(string(data), false)
	return s.activateWorksheet(f, name)
}

func worksheetLimit() error {
	return errors.New(theme.Tr("工作表超过可编辑范围，请用默认应用打开。", "Worksheet exceeds the editing limits. Open it in the default app."))
}

// Read a complete grid or reject it. Keep formulas visible without evaluating them.
func readWorksheet(f *excelize.File, name string) (*workbookSheet, error) {
	rows, err := f.Rows(name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records [][]string
	fields := 0
	for rows.Next() {
		row, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		fields += len(row)
		if len(records) >= csvMaxRows || len(row) > csvMaxColumns || fields > csvMaxFields {
			return nil, worksheetLimit()
		}
		records = append(records, row)
	}
	if err := rows.Error(); err != nil {
		return nil, err
	}
	protection, err := f.GetSheetProtection(name)
	if err != nil {
		return nil, err
	}
	part := &workbookSheet{
		readOnly:   protection != (excelize.SheetProtectionOptions{}),
		inputs:     make([][]worksheetInput, len(records)),
		hiddenRows: make(map[int]bool),
	}
	// Keep worksheet addresses stable while excluding hidden values from
	// the grid, clipboard and search, including blank cells reached by paste.
	for col := range part.hiddenCols {
		visible, err := f.GetColVisible(name, csvLetter(col))
		if err != nil {
			return nil, err
		}
		part.hiddenCols[col] = !visible
	}
	merges, err := f.GetMergeCells(name, true)
	if err != nil {
		return nil, err
	}
	for _, merge := range merges {
		x, y, err := excelize.CellNameToCoordinates(merge.GetStartAxis())
		if err != nil {
			return nil, err
		}
		endX, endY, err := excelize.CellNameToCoordinates(merge.GetEndAxis())
		if err != nil {
			return nil, err
		}
		part.merges = append(part.merges, worksheetMerge{csvPoint{y - 1, x - 1}, csvPoint{endY - 1, endX - 1}})
	}
	var text strings.Builder
	writer := csv.NewWriter(&text)
	for r := 0; r < max(32, len(records)); r++ {
		var row []string
		if r < len(records) {
			row = records[r]
			visible, err := f.GetRowVisible(name, r+1)
			if err != nil {
				return nil, err
			}
			if !visible {
				part.hiddenRows[r] = true
				row = nil
			}
		}
		if len(row) > 0 {
			part.inputs[r] = make([]worksheetInput, len(row))
		}
		for c := range row {
			if part.hiddenCols[c] {
				row[c] = ""
				continue
			}
			address, _ := excelize.CoordinatesToCellName(c+1, r+1)
			formula, err := f.GetCellFormula(name, address)
			if err != nil {
				return nil, err
			}
			if formula != "" {
				row[c] = "=" + formula
				part.inputs[r][c].kind = excelize.CellTypeFormula
			} else if row[c] != "" {
				part.inputs[r][c], err = readWorksheetInput(f, name, address, row[c])
				if err != nil {
					return nil, err
				}
			}
		}
		// Leave room to type on a new sheet. No empty cells are written.
		if r == 0 && len(row) < 12 {
			row = append(row, make([]string, 12-len(row))...)
		}
		if err := writer.Write(row); err != nil {
			return nil, err
		}
		if int64(text.Len()) > files.PreviewLimit {
			return nil, worksheetLimit()
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	if int64(text.Len()) > files.PreviewLimit {
		return nil, worksheetLimit()
	}
	buf := codeed.NewBuffer(text.String())
	buf.SetLanguage(sourcePlainLanguage)
	sheet := parseDelimitedSheet(buf.Slice(0, buf.Len()), ',')
	if sheet.tooLarge || sheet.badLine != 0 {
		return nil, worksheetLimit()
	}
	part.state = &codeed.State{Buffer: buf, Label: name, ReadOnly: part.readOnly}
	part.grid = &csvView{separator: ',', buffer: buf, version: buf.Version(), ready: sheet, noHeader: true}
	part.saved = &csvSheet{rows: sheet.rows}
	return part, nil
}

func (s *TabSurface) activateWorksheet(f *excelize.File, name string) error {
	b := s.book
	part := b.sheets[name]
	if part == nil {
		if f == nil {
			var err error
			if f, err = openWorkbook(b.data); err != nil {
				return err
			}
			defer f.Close()
		}
		var err error
		if part, err = readWorksheet(f, name); err != nil {
			return err
		}
		b.sheets[name] = part
	}
	b.active = name
	s.csv, s.code, s.Source.ReadOnly = part.grid, part.state, part.readOnly
	s.codeVersion = s.code.Buffer.Version()
	s.RequestFocus()
	return nil
}

func (s *TabSurface) switchWorksheet(name string, create bool) error {
	b := s.book
	if err := s.saveSource(); err != nil {
		return err
	}
	if !create {
		return s.activateWorksheet(nil, name)
	}
	f, err := openWorkbook(b.data)
	if err != nil {
		return err
	}
	defer f.Close()
	if b.locked {
		return errors.New(theme.Tr("工作簿结构受保护。", "Workbook structure is protected."))
	}
	for _, old := range f.GetSheetList() {
		if strings.EqualFold(old, name) {
			return errors.New(theme.Tr("已有同名工作表。", "This worksheet name is in use."))
		}
	}
	if _, err := f.NewSheet(name); err != nil {
		return err
	}
	part, err := readWorksheet(f, name)
	if err != nil {
		return err
	}
	if err := s.writeWorkbook(f); err != nil {
		return err
	}
	b.names = append(b.names, name)
	b.sheets[name] = part
	return s.activateWorksheet(f, name)
}

// A failed save leaves both the last disk image and the editable buffer
// intact. Never advance the baseline until the conditional write succeeds.
func (s *TabSurface) saveWorksheet() error {
	b := s.book
	part := b.current()
	buf := part.state.Buffer
	if !buf.Modified() {
		return nil
	}
	next := s.csv.ready
	if next == nil || s.csv.version != buf.Version() {
		next = parseDelimitedSheet(buf.Slice(0, buf.Len()), ',')
	}
	if next.tooLarge || next.badLine != 0 || int64(buf.Len()) > files.PreviewLimit {
		return worksheetLimit()
	}
	s.csv.ready, s.csv.version = next, buf.Version()
	f, err := openWorkbook(b.data)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := part.changes(part.saved, next, f); err != nil {
		return err
	}
	// A cached result may depend on an edit in any sheet. Excelize clears
	// calculation preferences along with the cache, so restore the user's
	// settings and request a fresh calculation on open.
	calc := f.WorkBook.CalcPr
	if err := f.UpdateLinkedValue(); err != nil {
		return err
	}
	f.WorkBook.CalcPr = calc
	if err := f.SetCalcProps(&excelize.CalcPropsOptions{FullCalcOnLoad: new(true)}); err != nil {
		return err
	}
	if err := s.writeWorkbook(f); err != nil {
		return err
	}
	part.saved = &csvSheet{rows: next.rows}
	buf.MarkSaved()
	return nil
}

func (part *workbookSheet) changes(prev, next *csvSheet, f *excelize.File) error {
	for r := 0; r < max(len(prev.rows), len(next.rows)); r++ {
		var before, after []string
		if r < len(prev.rows) {
			before = prev.rows[r]
		}
		if r < len(next.rows) {
			after = next.rows[r]
		}
		if slices.Equal(before, after) {
			continue
		}
		for c := 0; c < max(len(before), len(after)); c++ {
			v := next.value(r, c)
			if v == prev.value(r, c) {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
			p := csvPoint{r, c}
			value, err := part.checkEdit(p, v)
			if err == nil && f != nil {
				name := part.state.Label
				if v != "" && part.input(p).kind == excelize.CellTypeUnset {
					value, err = emptyWorksheetValue(f, name, cell, v)
				}
				if err == nil {
					err = writeWorksheetValue(f, name, cell, value)
				}
			}
			if err != nil {
				return fmt.Errorf("%s: %w", cell, err)
			}
		}
	}
	return nil
}

func (s *TabSurface) writeWorkbook(f *excelize.File) error {
	out, err := f.WriteToBuffer()
	if err != nil {
		return err
	}
	if int64(out.Len()) > files.PreviewLimit {
		return worksheetLimit()
	}
	p := s.captureWriteParams()
	var fp int64
	var info os.FileInfo
	var id string
	if p.hasBind && p.binding.ConfineRoot != "" {
		fp, info, id, err = files.WriteBytesConditionalFingerprintInRoot(p.binding.ConfineRoot, p.binding.ConfineRel, out.Bytes(), p.expectedFP, p.binding.ConfineRootInfo, p.binding.FileInfo)
	} else {
		fp, info, id, err = files.WriteBytesConditionalFingerprintChecked(p.path, out.Bytes(), p.expectedFP, p.binding.FileInfo)
	}
	if err != nil {
		return err
	}
	s.book.data, s.DiskFingerprint, s.FileSize = out.Bytes(), fp, info.Size()
	if s.OnSavedIdentity != nil {
		s.OnSavedIdentity(info, id)
	}
	return nil
}

// Finish the current grid's entire input frame before switching buffers.
func (s *TabSurface) renderWorkbook(c *ui.Context) {
	b := s.book
	s.renderCSV(c.Key("workbook:" + b.active))
	if name := b.next; name != "" {
		b.next = ""
		if err := s.switchWorksheet(name, b.adding); err != nil {
			if s.OnNotify != nil && s.StatusMsg != err.Error() {
				s.OnNotify(sourceSaveErrorText(err), "error")
			}
			b.focusName = b.adding
		} else {
			b.adding = false
		}
		c.Invalidate()
	}
}

func (b *workbookView) renderTabs(c *ui.Context, width float32) {
	if b.adding {
		frame, in := bui.TextInput(c, &b.newName, bui.TextInputOptions{
			ID: "worksheet-name", Label: theme.Tr("工作表名称", "Worksheet name"),
		})
		frame.Grow(1).MinWidth(0).MaxWidth(240)
		if b.focusName {
			in.Focus().SetTextSelection(0, len([]rune(b.newName)))
			b.focusName = false
		}
		in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				b.adding = false
				c.Invalidate()
				return true
			}
			return false
		}))
		name := strings.TrimSpace(b.newName)
		if bui.IconButton(c, icons.Check, bui.IconButtonOptions{ID: "worksheet-create", Tooltip: theme.Tr("创建工作表", "Create worksheet"), Disabled: name == ""}).Clicked() || in.Submitted() {
			b.next = name
		}
		if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "worksheet-cancel", Tooltip: theme.Tr("取消", "Cancel")}).Clicked() {
			b.adding = false
		}
		return
	}
	// Use a scrollable picker when names do not fit the tab strip.
	var need float32
	for _, name := range b.names {
		need += max(2*theme.HeightCompact, theme.Space24+float32(len([]rune(name)))*theme.FontBody)
	}
	if need+112 <= width && !b.menu.Open {
		opts := make([]bui.SegmentOption, len(b.names))
		for i, name := range b.names {
			opts[i] = bui.SegmentOption{ID: "worksheet-" + strconv.Itoa(i), Label: name}
		}
		active := slices.Index(b.names, b.active)
		if bui.SegmentedControl(c, "workbook-tabs", &active, opts) {
			b.next = b.names[active]
		}
	} else {
		opts := make([]bui.SelectOption, len(b.names))
		for i, name := range b.names {
			opts[i] = bui.SelectOption{ID: "worksheet-" + strconv.Itoa(i), Value: name, Label: name}
		}
		current := b.active
		b.menu.AlignLeft = true
		if bui.DropdownSelect(c, "workbook-picker", &current, opts, &b.menu, theme.Tr("切换工作表", "Switch worksheet")) {
			b.next = current
		}
	}
	if bui.IconButton(c, icons.Plus, bui.IconButtonOptions{ID: "worksheet-add", Tooltip: theme.Tr("新建工作表", "New worksheet"), Disabled: b.locked}).Clicked() {
		for i := len(b.names) + 1; ; i++ {
			b.newName = theme.Tr("工作表", "Sheet") + strconv.Itoa(i)
			if !slices.Contains(b.names, b.newName) {
				break
			}
		}
		b.adding, b.focusName = true, true
		c.Invalidate()
	}
}
