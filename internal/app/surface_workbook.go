package app

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	guards                                map[string][]byte
	axis                                  *worksheetAxis
	list                                  worksheetList
	clipboard                             *worksheetClipboard
	next                                  string
	data                                  []byte
	names                                 []string
	active                                string
	sheets                                map[string]*workbookSheet
	menu                                  bui.DropdownSelectState
	locked, signed                        bool
	adding, renaming, deleting, focusName bool
	legacy, binaryXLS                     bool
	undo, redo                            []*workbookView
	newName                               string
	positions                             map[string]csvPoint
}

type workbookSheet struct {
	grid            *csvView
	state           *codeed.State
	saved           *csvSheet
	inputs          [][]worksheetInput
	styles          worksheetStyles
	guard           *worksheetGuard
	concealed       map[csvPoint]worksheetFormula
	spills          map[csvPoint]csvPoint
	merges, grouped []worksheetRange
	hiddenRows      map[int]bool
	hiddenCols      [csvMaxColumns]bool
	readOnly        bool
	cellRedos       int
	replaying       bool
	inferred        map[csvPoint]worksheetFormat
	display         map[csvPoint]string
	formulas        map[csvPoint]bool
	rich            map[csvPoint][]excelize.RichTextRun
	validations     []worksheetValidation
}

type worksheetRange struct{ first, last csvPoint }

func (r worksheetRange) contains(p csvPoint) bool {
	return p.row >= r.first.row && p.row <= r.last.row && p.col >= r.first.col && p.col <= r.last.col
}

func worksheetBounds(start, end string) (worksheetRange, error) {
	x, y, err := excelize.CellNameToCoordinates(start)
	if err != nil {
		return worksheetRange{}, err
	}
	endX, endY, err := excelize.CellNameToCoordinates(end)
	if err != nil {
		return worksheetRange{}, err
	}
	return worksheetRange{csvPoint{y - 1, x - 1}, csvPoint{endY - 1, endX - 1}}, nil
}

// Merged cells all resolve to the top-left address in Excel. A paste or a
// clear over a covered cell must never change the visible value by accident.
func (part *workbookSheet) canEditCell(p csvPoint) error {
	if part.readOnly {
		return errors.New(theme.Tr("工作表受保护，只能查看。", "This worksheet is protected."))
	}
	if p.col < 0 || p.col >= csvMaxColumns || p.row < 0 || p.row >= csvMaxRows {
		return worksheetLimit()
	}
	if !part.formInput(p) {
		return protectedEditError()
	}
	if part.hiddenRows[p.row] || part.hiddenCols[p.col] {
		return errors.New(theme.Tr("不能修改隐藏行或隐藏列。", "Cannot edit a hidden row or column."))
	}

	for _, m := range part.merges {
		if p != m.first && m.contains(p) {
			return errors.New(theme.Tr("请在合并区域的左上角编辑。", "Edit the top-left cell of the merged range."))
		}
	}
	// Undo can put the original input back into a cell that only became
	// a calculated child when that input was deleted. It will block the
	// array again on recalculation. All other edit checks still apply.
	if !part.replaying {
		if err := part.checkSpill(p); err != nil {
			return err
		}
	}
	for _, span := range part.grouped {
		if span.contains(p) {
			return errors.New(theme.Tr("请在 Excel 里编辑共享公式或数组公式区域。", "Edit shared and array formula ranges in Excel."))
		}
	}
	return nil
}

func (part *workbookSheet) checkEdit(p csvPoint, value string) (any, error) {
	if err := part.canEditCell(p); err != nil {
		return nil, err
	}
	plain := strings.TrimPrefix(value, "'")
	if len(plain) > 32767 && len(utf16.Encode([]rune(plain))) > 32767 {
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
	legacy := strings.EqualFold(filepath.Ext(s.Path), ".xls")
	binaryXLS := legacy && !bytes.HasPrefix(data, []byte("PK"))
	if binaryXLS {
		// BIFF writers may omit cached results. Use the same formula reader
		// for preview and the formatted copy so supported cells agree.
		converted, _, err := convertFormattedXLS(data)
		if err != nil {
			converted, err = convertLegacyWorkbook(data)
		}
		if err != nil {
			return err
		}
		data = converted
	}
	f, err := openWorkbook(data)
	if err != nil {
		return err
	}
	defer f.Close()
	b := &workbookView{data: data, legacy: legacy, binaryXLS: binaryXLS, sheets: make(map[string]*workbookSheet)}
	links, err := workbookLinks(data)
	if err != nil {
		return err
	}
	if err = b.readProtection(f, links); err != nil {
		return err
	}
	for i, name := range f.GetSheetList() {
		// A chart sheet may be active, but it has no editable grid.
		if !strings.HasSuffix(links[f.WorkBook.Sheets.Sheet[i].ID].Type, "/worksheet") {
			continue
		}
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
	// Saving a workbook would invalidate the package signature, even if
	// the change were confined to a single cell.
	f.Pkg.Range(func(key, _ any) bool {
		name, _ := key.(string)
		b.signed = strings.HasPrefix(strings.ToLower(name), "_xmlsignatures/")
		return !b.signed
	})
	b.locked = legacy || b.signed || f.WorkBook.WorkbookProtection != nil && f.WorkBook.WorkbookProtection.LockStructure
	name := f.GetSheetName(f.GetActiveSheetIndex())
	if !slices.Contains(b.names, name) {
		name = b.names[0]
	}
	s.book = b
	s.DiskFingerprint = files.TextFingerprint(string(s.PreviewBytes), false)
	s.PreviewBytes = nil
	return s.activateWorksheet(f, name)
}

func worksheetLimit() error {
	return errors.New(theme.Tr("工作表超过可编辑范围，请用默认应用打开。", "Worksheet exceeds the editing limits. Open it in the default app."))
}

const (
	worksheetMinRows    = 32
	worksheetMinColumns = 12
)

// Rows() omits empty trailing cells. Use the native dimension to retain
// explicitly added blank space without writing placeholder cells. A stale
// dimension must never truncate data or allocate an entire Excel grid.
func worksheetGridSize(f *excelize.File, name string) (int, int) {
	ref, err := f.GetSheetDimension(name)
	if err == nil && ref != "" {
		if _, last, multi := strings.Cut(ref, ":"); multi {
			ref = last
		}
		col, row, err := excelize.CellNameToCoordinates(ref)
		if err == nil && row <= csvMaxRows && col <= csvMaxColumns {
			return max(worksheetMinRows, row), max(worksheetMinColumns, col)
		}
	}
	return worksheetMinRows, worksheetMinColumns
}

// The editable buffer keeps expressions. The grid also owns a separate result view.
func readWorksheet(data []byte, f *excelize.File, name string) (*workbookSheet, error) {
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
	raw, err := worksheetXML(data, f, name)
	if err != nil {
		return nil, err
	}
	part := &workbookSheet{
		inputs:     make([][]worksheetInput, len(records)),
		hiddenRows: make(map[int]bool),
		display:    make(map[csvPoint]string),
		formulas:   make(map[csvPoint]bool),
	}
	if err = part.readGuard(raw); err != nil {
		return nil, err
	}
	if err = part.readCellStyles(raw, f); err != nil {
		return nil, err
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
		bounds, err := worksheetBounds(merge.GetStartAxis(), merge.GetEndAxis())
		if err != nil {
			return nil, err
		}
		part.merges = append(part.merges, bounds)
	}
	var text strings.Builder
	writer := csv.NewWriter(&text)
	height, width := worksheetGridSize(f, name)
	height = max(height, part.styles.height)
	width = max(width, part.styles.width)
	if err := part.readSpillCells(data, f, name, records); err != nil {
		return nil, err
	}
	for r := 0; r < max(height, len(records)); r++ {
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
				// Keep protected expressions in the workbook, never in searchable text.
				p := csvPoint{r, c}
				if part.hiddenInput(p) {
					row[c] = ""
					if part.formInput(p) {
						// An unlocked but hidden expression is replaceable. Keep its
						// undo value private and distinguish it from a blank input.
						if part.concealed == nil {
							part.concealed = make(map[csvPoint]worksheetFormula)
						}
						part.concealed[p] = worksheetFormula(formula)
						row[c] = hiddenFormulaMarker
					}
				}
				part.inputs[r][c] = worksheetInput{kind: excelize.CellTypeFormula, sample: row[c]}
				part.formulas[csvPoint{r, c}] = true
			} else if row[c] != "" {
				in, err := readWorksheetInput(f, name, address, row[c])
				if err != nil {
					return nil, err
				}
				// A t="str" cell without an expression is a string, not a
				// formula. Literal equal signs and apostrophes must round-trip.
				if in.kind == excelize.CellTypeFormula {
					in.kind = excelize.CellTypeInlineString
				}
				if in.kind == excelize.CellTypeInlineString || in.kind == excelize.CellTypeSharedString {
					if encoded := worksheetTextInput(row[c]); encoded != row[c] {
						part.display[csvPoint{r, c}] = row[c]
						row[c], in.sample = encoded, encoded
					}
				}
				part.inputs[r][c] = in
			}
		}
		// Leave room to type on a new sheet. No empty cells are written.
		if r == 0 && len(row) < width {
			row = append(row, make([]string, width-len(row))...)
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
	part.calculate(newWorksheetCalculation(f))
	sheet.display = part.display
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
		if part, err = readWorksheet(b.data, f, name); err != nil {
			return err
		}

		if b.legacy || b.signed {
			part.readOnly, part.state.ReadOnly = true, true
		} else if !part.readOnly {
			if err = part.readRestrictions(b.data, f, name); err != nil {
				return err
			}
		}
		b.sheets[name] = part
		if p, ok := b.positions[name]; ok {
			part.grid.target = &p
			delete(b.positions, name)
		}
	}
	b.active = name
	s.csv, s.code, s.Source.ReadOnly = part.grid, part.state, part.readOnly
	s.codeVersion = s.code.Buffer.Version()
	s.RequestFocus()
	return nil
}

func (s *TabSurface) switchWorksheet(name string, create bool) error {
	if !create {
		if err := s.saveSource(); err != nil {
			return err
		}
		return s.activateWorksheet(nil, name)
	}
	return s.changeWorkbookStructure("create", name, 0)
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
	if err := b.invalidateChangedResults(f, next); err != nil {
		return err
	}
	if err := s.writeWorkbook(f); err != nil {
		return err
	}
	if !part.replaying {
		b.redo = nil
		part.cellRedos = 0
	}
	part.refreshValues(f, next)
	part.saved = &csvSheet{rows: next.rows}
	// A prepared formula may be reached from two different sheets. Lower
	// it only once, including the date epoch of a Mac workbook.
	calc := newWorksheetCalculation(f)
	part.calculate(calc)
	for _, name := range b.names {
		if sheet := b.sheets[name]; sheet != nil && sheet != part {
			sheet.calculate(calc)
		}
	}
	next.display = part.display
	buf.MarkSaved()
	return nil
}

func invalidateWorksheetResults(f *excelize.File) error {
	// A cached result may depend on an edit in any sheet. Excelize clears
	// calculation preferences along with the cache, so restore the user's
	// settings and request a fresh calculation on open.
	calc := f.WorkBook.CalcPr
	if err := f.UpdateLinkedValue(); err != nil {
		return err
	}
	f.WorkBook.CalcPr = calc
	return f.SetCalcProps(&excelize.CalcPropsOptions{FullCalcOnLoad: new(true)})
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
				if old, ok := part.concealed[p]; ok && part.replaying && v == hiddenFormulaMarker {
					value = old
				}
				if prior, ok := part.inferred[p]; ok && part.replaying && prior.value == v {
					if err = f.SetCellStyle(name, cell, cell, prior.id); err != nil {
						return err
					}
				}
				if _, formula := value.(worksheetFormula); !formula && v != "" && !strings.HasPrefix(v, "'") && (part.input(p).kind == excelize.CellTypeUnset || part.input(p).kind == excelize.CellTypeFormula) {
					value, err = part.emptyWorksheetValue(f, name, cell, p, v)
				}
				if err == nil {
					err = part.writeCell(f, name, cell, p, v, value)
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
	data, err := s.book.writeSpillCells(out.Bytes())
	if err != nil {
		return err
	}
	data, err = s.book.keepProtection(data)
	if err != nil {
		return err
	}
	return s.writeWorkbookBytes(data)
}

func (s *TabSurface) writeWorkbookBytes(data []byte) error {
	if int64(len(data)) > files.PreviewLimit {
		return worksheetLimit()
	}
	if err := s.writeOfficeBytes(data); err != nil {
		return err
	}
	s.book.data = data
	s.book.list = worksheetList{}
	return nil
}

func (s *TabSurface) writeOfficeBytes(data []byte) error {
	p := s.captureWriteParams()
	var err error
	var fp int64
	var info os.FileInfo
	var id string
	if p.hasBind && p.binding.ConfineRoot != "" {
		fp, info, id, err = files.WriteBytesConditionalFingerprintInRoot(p.binding.ConfineRoot, p.binding.ConfineRel, data, p.expectedFP, p.binding.ConfineRootInfo, p.binding.FileInfo)
	} else {
		fp, info, id, err = files.WriteBytesConditionalFingerprintChecked(p.path, data, p.expectedFP, p.binding.FileInfo)
	}
	if err != nil {
		return err
	}
	s.DiskFingerprint, s.FileSize = fp, info.Size()
	if s.OnSavedIdentity != nil {
		s.OnSavedIdentity(info, id)
	}
	return nil
}

// Finish the current grid's entire input frame before switching buffers.
func (s *TabSurface) renderWorkbook(c *ui.Context) {
	b := s.book
	s.renderCSV(c.Key("workbook:" + b.active))
	if axis := b.axis; axis != nil {
		b.axis = nil
		if err := s.changeWorkbookStructureAt(axis.op, "", axis.at, axis.from); err != nil {
			s.setSourceSaveStatus(err.Error())
		} else {
			s.setSourceSaveStatus("")
		}
		c.Invalidate()
		return
	}
	if name := b.next; name != "" {
		b.next = ""
		var err error
		switch {
		case b.renaming:
			err = s.renameWorksheet(name)
		case b.deleting:
			err = s.deleteWorksheet()
		default:
			err = s.switchWorksheet(name, b.adding)
		}
		if err != nil {
			if s.OnNotify != nil && s.StatusMsg != err.Error() {
				s.OnNotify(sourceSaveErrorText(err), "error")
			}
			b.focusName = b.adding || b.renaming
			b.deleting = false
		} else {
			b.adding, b.renaming = false, false
		}
		c.Invalidate()
	}
}

func (s *TabSurface) renderWorksheetTabs(c *ui.Context, width float32) {
	b := s.book
	if b.deleting {
		ui.Text(c, fmt.Sprintf(theme.Tr("删除工作表“%s”？", "Delete worksheet “%s”?"), b.active)).FontSize(theme.FontBody).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
		confirmed, cancelled := bui.InlineConfirm(c, bui.InlineConfirmOptions{ID: "worksheet-remove", ConfirmLabel: theme.Tr("确认删除", "Delete"), Danger: true})
		if confirmed {
			b.next = b.active
		}
		if cancelled || c.Shortcut(0, ui.KeyEscape) {
			b.deleting = false
			s.RequestFocus()
			c.Invalidate()
		}
		return
	}
	if b.adding || b.renaming {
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
				b.adding, b.renaming = false, false
				s.RequestFocus()
				c.Invalidate()
				return true
			}
			return false
		}))
		name := strings.TrimSpace(b.newName)
		label := theme.Tr("创建工作表", "Create worksheet")
		if b.renaming {
			label = theme.Tr("确认重命名", "Confirm rename")
		}
		if bui.IconButton(c, icons.Check, bui.IconButtonOptions{ID: "worksheet-create", Tooltip: label, Disabled: name == ""}).Clicked() || in.Submitted() {
			b.next = name
		}
		if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "worksheet-cancel", Tooltip: theme.Tr("取消", "Cancel")}).Clicked() {
			b.adding, b.renaming = false, false
			s.RequestFocus()
		}
		return
	}
	// Use a scrollable picker when names do not fit the tab strip.
	var need float32
	for _, name := range b.names {
		need += max(2*theme.HeightCompact, theme.Space24+float32(len([]rune(name)))*theme.FontBody)
	}
	reserve := float32(194)
	if b.legacy {
		reserve += theme.Space16 * 6
	}
	if need+reserve <= width && !b.menu.Open {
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
	if b.legacy {
		s.legacyFormatButton(c)
		if b.binaryXLS && bui.ActionButton(c, "xls-convert", theme.Tr("仅存值", "Values only"), nil, bui.ButtonGhost, s.OnConvertOffice == nil || s.converting).Clicked() && s.OnConvertOffice != nil {
			s.OnConvertOffice(s)
		}
		return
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
	disabled := b.locked || s.Source.ReadOnly || b.current().guard != nil
	if bui.IconButton(c, icons.Pencil, bui.IconButtonOptions{ID: "worksheet-rename", Tooltip: theme.Tr("重命名工作表", "Rename worksheet"), Disabled: disabled}).Clicked() {
		b.renaming, b.focusName, b.newName = true, true, b.active
		c.Invalidate()
	}
	if bui.IconButton(c, icons.Trash, bui.IconButtonOptions{ID: "worksheet-delete", Tooltip: theme.Tr("删除工作表", "Delete worksheet"), Disabled: disabled || len(b.names) < 2}).Clicked() {
		b.deleting = true
		c.Invalidate()
	}
}
