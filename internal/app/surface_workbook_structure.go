package app

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"block/internal/files"
	"block/internal/theme"
	"github.com/xuri/excelize/v2"
)

func (s *TabSurface) renameWorksheet(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New(theme.Tr("请填写工作表名称。", "Enter a worksheet name."))
	}
	return s.changeWorkbookStructure("rename", name, 0)
}

func (s *TabSurface) deleteWorksheet() error {
	return s.changeWorkbookStructure("delete", "", 0)
}

// A plugin supplies the physical, one-based index, regardless of sort order.
func (s *TabSurface) changeWorksheetAxis(op string, index int) error {
	switch op {
	case "insert_row", "delete_row", "insert_column", "delete_column":
		return s.changeWorkbookStructure(op, "", index)
	}
	return errors.New("invalid worksheet operation")
}

func (s *TabSurface) changeWorkbookStructure(op, target string, index int) error {
	return s.changeWorkbookStructureAt(op, target, index, 0)
}

func (s *TabSurface) changeWorkbookStructureAt(op, target string, index, from int) error {
	b := s.book
	if b == nil || b.locked || op != "create" && (s.Source.ReadOnly || b.current().readOnly) {
		return errors.New(theme.Tr("此工作簿或工作表受保护。", "Workbook or worksheet is protected."))
	}
	if err := s.saveSource(); err != nil {
		return err
	}
	f, err := openWorkbook(b.data)
	if err != nil {
		return err
	}
	defer f.Close()
	active := b.active
	switch op {
	case "rename", "create":
		if op == "rename" && target == active {
			return nil
		}
		for _, name := range f.GetSheetList() {
			if (op == "create" || name != active) && strings.EqualFold(name, target) {
				return errors.New(theme.Tr("已有同名工作表。", "This worksheet name is in use."))
			}
		}
		if op == "create" {
			_, err = f.NewSheet(target)
		} else {
			// Rewrite defined names and cell expressions together below. Excelize's
			// built-in replacement treats some string constants as cell references.
			defined := f.WorkBook.DefinedNames
			f.WorkBook.DefinedNames = nil
			err = f.SetSheetName(active, target)
			f.WorkBook.DefinedNames = defined
		}
		if err != nil {
			return err
		}
		active = target
	case "delete":
		if len(b.names) < 2 {
			return errors.New(theme.Tr("至少保留一张可见的工作表。", "Keep at least one visible worksheet."))
		}
		i := slices.Index(b.names, active)
		if err = f.DeleteSheet(active); err != nil {
			return err
		}
		if i == len(b.names)-1 {
			active = b.names[i-1]
		} else {
			active = b.names[i+1]
		}
	default:
		if from > 0 {
			shift := worksheetShift{sheet: active, row: op == "move_row", at: index, from: from}
			moved, err := shift.move(b.data, f)
			if err != nil {
				return err
			}
			f, err = openWorkbook(moved)
			if err != nil {
				return err
			}
			defer f.Close()
		}
		if err = s.editWorksheetAxis(f, op, index, from); err != nil {
			return err
		}
	}
	idx, err := f.GetSheetIndex(active)
	if err != nil || idx < 0 {
		return errors.New("worksheet unavailable")
	}
	f.SetActiveSheet(idx)
	out, err := f.WriteToBuffer()
	if err != nil {
		return err
	}
	data := out.Bytes()
	if op == "rename" || op == "delete" {
		data, err = adjustWorkbookReferences(data, b.active, target)
		if err != nil {
			return err
		}
	}
	// Reopen before writing, so failure cannot leave a blank tab or half-applied
	// sheet list. Existing sheets and their individual undo stacks remain live
	// until the conditional write commits.
	next := &TabSurface{PreviewBytes: data}
	if err = next.loadWorkbook(); err != nil {
		return err
	}
	if next.book.active != active {
		return errors.New("worksheet reload failed")
	}
	// A new history checkpoint must not share editable buffers with the
	// preceding one. Restore each inactive sheet's cursor when first opened.
	next.book.positions = make(map[string]csvPoint)
	for name, p := range b.positions {
		if name != active && slices.Contains(next.book.names, name) {
			next.book.positions[name] = p
		}
	}
	for name, sheet := range b.sheets {
		if name == active || !slices.Contains(next.book.names, name) || sheet.grid.sheet == nil {
			continue
		}
		if r, c, ok := sheet.grid.sheet.activeCell(); ok {
			next.book.positions[name] = csvPoint{r, c}
		}
	}
	if sheet := b.sheets[active]; sheet != nil && sheet.grid.sheet != nil {
		if r, c, ok := sheet.grid.sheet.activeCell(); ok {
			next.csv.target = &csvPoint{r, c}
		}
	}
	if op != "delete" && op != "create" {
		sel := b.current().grid.sheet
		if sel != nil {
			point := sel.point()
			if strings.HasSuffix(op, "_row") {
				point.row = index - 1
			}
			if strings.HasSuffix(op, "_column") {
				point.col = index - 1
			}
			next.csv.target = &point
		}
	}
	return s.replaceWorkbook(next.book, false, true)
}

func (s *TabSurface) editWorksheetAxis(f *excelize.File, op string, index, from int) error {
	b := s.book
	sheet := b.current().saved
	height, width := len(sheet.rows), 0
	for _, row := range sheet.rows {
		width = max(width, len(row))
	}
	row := strings.HasSuffix(op, "_row")
	n, limit := width, csvMaxColumns
	if row {
		n, limit = height, csvMaxRows
	}
	insert := strings.HasPrefix(op, "insert_")
	if index < 1 || index > n && !(insert && index == n+1) || index > limit || insert && n == limit {
		return worksheetLimit()
	}
	if from > n || from < 0 {
		return worksheetLimit()
	}
	plan, err := (worksheetShift{sheet: b.active, row: row, insert: insert, at: index, from: from}).plan(b.data, f)
	if err != nil {
		return err
	}
	switch op {
	case "move_row", "move_column":
		if from == 0 {
			return unsafeWorksheetAxis()
		}
	case "insert_row":
		err = f.InsertRows(b.active, index, 1)
		height++
	case "delete_row":
		err = f.RemoveRow(b.active, index)
		height--
	case "insert_column":
		err = f.InsertCols(b.active, csvLetter(index-1), 1)
		width++
	case "delete_column":
		err = f.RemoveCol(b.active, csvLetter(index-1))
		width--
	default:
		return unsafeWorksheetAxis()
	}
	if err != nil {
		return err
	}
	if err = plan.apply(f); err != nil {
		return err
	}
	last, err := excelize.CoordinatesToCellName(max(worksheetMinColumns, width), max(worksheetMinRows, height))
	if err != nil {
		return err
	}
	return f.SetSheetDimension(b.active, "A1:"+last)
}

func unsafeWorksheetAxis() error {
	return errors.New(theme.Tr("此工作簿包含引用或复杂结构，请在 Excel 中调整行列。", "Adjust rows or columns of this workbook in Excel to preserve references and layout."))
}

var complexWorksheet = regexp.MustCompile(`<(?:[\w.-]+:)?(?:mergeCell|hyperlink|conditionalFormatting|autoFilter|sheetProtection|drawing|legacyDrawing|extLst|rowBreaks|colBreaks|protectedRange)\b|\bhidden="(?:1|true)"`)

func (s *TabSurface) restoreWorkbook(redo bool) error {
	b := s.book
	part := b.current()
	buf := part.state.Buffer
	// A structure checkpoint sits between two sets of per-sheet edits.
	// Replay the current set before crossing that boundary in either direction.
	if !part.readOnly && (!redo && buf.CanUndo() || redo && part.cellRedos > 0) {
		if redo {
			if !buf.Redo() {
				return nil
			}
			part.cellRedos--
		} else {
			if !buf.Undo() {
				return nil
			}
			part.cellRedos++
		}
		part.replaying = true
		defer func() { part.replaying = false }()
		s.saveChangedBuffer()
		s.RequestFocus()
		return nil
	}
	list := b.undo
	if redo {
		list = b.redo
	}
	if len(list) == 0 {
		return nil
	}
	for _, part := range b.sheets {
		if redo && part.cellRedos > 0 {
			return errors.New(theme.Tr("请先重做其他工作表中的单元格编辑。", "Redo pending cell edits on other worksheets first."))
		}
		if part.state.Buffer.Modified() || !redo && part.state.Buffer.CanUndo() {
			return errors.New(theme.Tr("请先撤销其他工作表中的后续编辑。", "Undo later cell edits on other worksheets first."))
		}
	}
	return s.replaceWorkbook(list[len(list)-1], redo, false)
}

func (s *TabSurface) replaceWorkbook(next *workbookView, redo, newEdit bool) error {
	b := s.book
	prior := &workbookView{data: b.data, active: b.active, names: b.names, sheets: b.sheets, locked: b.locked, positions: b.positions}
	if err := s.writeWorkbookBytes(next.data); err != nil {
		return err
	}
	if redo {
		next.undo = append(b.undo, prior)
		next.redo = b.redo[:len(b.redo)-1]
	} else if newEdit {
		// A new structural edit forks history. Discard any previous redo
		// branch even though the old text buffers still retain those edits.
		for _, sheet := range prior.sheets {
			sheet.cellRedos = 0
		}
		next.undo = append(b.undo, prior)
		// Bound the retained worksheet images. Buffers themselves own the normal
		// per-cell undo history and do not create copies of the entire workbook.
		if len(next.undo) > 4 {
			next.undo = slices.Clone(next.undo[len(next.undo)-4:])
		}
	} else {
		next.undo = b.undo[:len(b.undo)-1]
		next.redo = append(b.redo, prior)
	}
	s.book = next
	return s.activateWorksheet(nil, next.active)
}

func workbookPart(entry *zip.File) ([]byte, error) {
	r, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, (96<<20)+1))
	if len(data) > 96<<20 {
		return nil, worksheetLimit()
	}
	return data, err
}

// SetSheetName does not adjust formulas. Work at the XML token boundary to
// preserve shared/array formula attributes, chart series and unrelated parts.
func adjustWorkbookReferences(data []byte, old, name string) ([]byte, error) {
	return rewriteWorkbookXML(data, "", func(raw []byte) ([]byte, error) { return adjustWorksheetXML(raw, old, name) })
}

func rewriteWorkbookXML(data []byte, target string, rewrite func([]byte) ([]byte, error)) ([]byte, error) {
	if int64(len(data)) > files.PreviewLimit {
		return nil, worksheetLimit()
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zipOut := zip.NewWriter(&out)
	changed := false
	for _, entry := range archive.File {
		if (target == "" || target == entry.Name) && strings.HasPrefix(entry.Name, "xl/") && strings.HasSuffix(entry.Name, ".xml") && entry.Name != "xl/sharedStrings.xml" {
			raw, err := workbookPart(entry)
			if err != nil {
				return nil, err
			}
			rewritten, err := rewrite(raw)
			if err != nil {
				return nil, err
			}
			if rewritten != nil {
				changed = true
				w, err := zipOut.Create(entry.Name)
				if err != nil {
					return nil, err
				}
				if _, err = w.Write(rewritten); err != nil {
					return nil, err
				}
				continue
			}
		}
		if err = zipOut.Copy(entry); err != nil {
			return nil, err
		}
	}
	if err = zipOut.Close(); err != nil {
		return nil, err
	}
	if !changed {
		return data, nil
	}
	return out.Bytes(), nil
}

func adjustWorksheetXML(data []byte, old, name string) ([]byte, error) {
	if !bytes.Contains(data, []byte("!")) && !bytes.Contains(data, []byte("worksheetSource")) && !indirectReference.Match(data) {
		return nil, nil
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	var out bytes.Buffer
	var formula bool
	var last int64
	for {
		start := d.InputOffset()
		token, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "f", "formula", "formula1", "formula2", "definedName", "calculatedColumnFormula", "totalsRowFormula":
				formula = true
			case "hyperlink", "worksheetSource":
				for _, a := range t.Attr {
					if a.Name.Local == "sheet" && strings.EqualFold(a.Value, old) || a.Name.Local == "location" && renameFormulaReferences(a.Value, old, name) != a.Value {
						return nil, errors.New(theme.Tr("其他对象引用此表，请在 Excel 里修改。", "Other objects reference this sheet. Make the change in Excel."))
					}
				}
			}
		case xml.EndElement:
			formula = false
		case xml.CharData:
			if !formula {
				continue
			}
			text := string(t)
			// A 3D sheet range can include the sheet between two other names.
			// INDIRECT can assemble its name from arbitrary text at run time.
			if indirectReference.MatchString(text) || sheetSpanReference.MatchString(text) {
				return nil, errors.New(theme.Tr("工作簿包含间接或跨多表区域引用，请在 Excel 里修改工作表。", "This workbook uses indirect or 3D references. Change worksheets in Excel."))
			}
			updated := renameFormulaReferences(text, old, name)
			if text == updated {
				continue
			}
			if name == "" {
				return nil, fmt.Errorf(theme.Tr("其他公式仍引用“%s”，请先移除引用。", "Other formulas still use “%s”. Remove those references first."), old)
			}
			out.Write(data[last:start])
			if err = xml.EscapeText(&out, []byte(updated)); err != nil {
				return nil, err
			}
			last = d.InputOffset()
		}
	}
	if last == 0 {
		return nil, nil
	}
	out.Write(data[last:])
	return out.Bytes(), nil
}

// Skip Excel's double-quoted string literals and escape apostrophes in sheet
// names. A name in an external [workbook]Sheet! qualifier is unrelated.
var indirectReference = regexp.MustCompile(`(?i)\bINDIRECT\s*\(`)
var sheetSpanReference = regexp.MustCompile(`(?:'[^'!]*:[^'!]*'|(?:'[^'!]*'|[\pL\pM\pN_.\\]+):(?:'[^'!]*'|[\pL\pM\pN_.\\]+))!`)
var worksheetNames = regexp.MustCompile(`"(?:[^"]|"")*"|'(?:[^']|'')*'!|[\pL\pM\pN_.\\]+!`)

func renameFormulaReferences(formula, old, name string) string {
	var b strings.Builder
	off := 0
	for _, match := range worksheetNames.FindAllStringIndex(formula, -1) {
		i, j := match[0], match[1]
		if formula[i] == '"' || i > 0 && formula[i-1] == ']' {
			continue
		}
		label := formula[i : j-1]
		if label[0] == '\'' {
			label = strings.ReplaceAll(label[1:len(label)-1], "''", "'")
		}
		if strings.EqualFold(label, old) {
			b.WriteString(formula[off:i])
			b.WriteString("'" + strings.ReplaceAll(name, "'", "''") + "'!")
			off = j
		}
	}
	if off == 0 {
		return formula
	}
	b.WriteString(formula[off:])
	return b.String()
}

type workbookLink struct {
	ID     string `xml:"Id,attr"`
	Target string `xml:"Target,attr"`
	Type   string `xml:"Type,attr"`
}

func workbookLinks(data []byte) (map[string]workbookLink, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	rels, err := archive.Open("xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, err
	}
	defer rels.Close()
	var links struct {
		Items []workbookLink `xml:"Relationship"`
	}
	if err = xml.NewDecoder(rels).Decode(&links); err != nil {
		return nil, err
	}
	result := make(map[string]workbookLink)
	for _, link := range links.Items {
		if !path.IsAbs(link.Target) {
			link.Target = path.Join("xl", link.Target)
		}
		link.Target = strings.TrimPrefix(link.Target, "/")
		result[link.ID] = link
	}
	return result, nil
}

// Resolve the actual worksheet part via its relationship. IDs can have gaps,
// and sheets larger than the XML cache limit are not in memory.
func worksheetXML(data []byte, f *excelize.File, name string) ([]byte, error) {
	idx, err := f.GetSheetIndex(name)
	if err != nil || idx < 0 {
		return nil, errors.New("worksheet unavailable")
	}
	links, err := workbookLinks(data)
	if err != nil {
		return nil, err
	}
	target := links[f.WorkBook.Sheets.Sheet[idx].ID].Target
	if cached, ok := f.Pkg.Load(target); ok {
		if raw, ok := cached.([]byte); ok {
			return raw, nil
		}
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	sheet, err := archive.Open(target)
	if err != nil {
		return nil, err
	}
	defer sheet.Close()
	return io.ReadAll(io.LimitReader(sheet, 96<<20))
}

func (part *workbookSheet) readRestrictions(data []byte, f *excelize.File, name string) error {
	raw, err := worksheetXML(data, f, name)
	if err != nil {
		return err
	}
	if err := part.readValidations(f, name, raw); err != nil {
		return err
	}
	// GetSheetProtection also returns a zero value when every permission is
	// disabled. Treat any remaining protection record as read-only.
	if !bytes.Contains(raw, []byte("sheetProtection")) && !bytes.Contains(raw, []byte("shared")) && !bytes.Contains(raw, []byte("array")) && !bytes.Contains(raw, []byte("dataTable")) {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		t, err := dec.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		elem, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		if elem.Name.Local == "sheetProtection" {
			part.readOnly, part.state.ReadOnly = true, true
			return nil
		}
		// Excelize clears an entire shared formula when its first cell is edited.
		if elem.Name.Local != "f" {
			continue
		}
		for _, a := range elem.Attr {
			if a.Name.Local != "ref" {
				continue
			}
			start, end, ok := strings.Cut(a.Value, ":")
			if !ok {
				end = start
			}
			span, err := worksheetBounds(start, end)
			if err != nil {
				return err
			}
			part.grouped = append(part.grouped, span)
		}
	}
}
