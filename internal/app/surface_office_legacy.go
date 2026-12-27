package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"block/internal/files"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (s *TabSurface) loadLegacyOffice() error {
	ext := strings.ToLower(filepath.Ext(s.Path))
	original := s.PreviewBytes
	data, err := office.ConvertLegacyFormatted(original, ext)
	if err == nil {
		err = s.readLegacyCopy(data, ext)
	}
	textOnly := err != nil
	if textOnly {
		data, err = office.ConvertLegacy(original, ext)
		if err != nil {
			return err
		}
		if err = s.readLegacyCopy(data, ext); err != nil {
			return err
		}
	}
	s.office.textOnly = textOnly
	s.DiskFingerprint = files.TextFingerprint(string(original), false)
	s.office.legacy = true
	s.office.pkg.ReadOnly = true
	return nil
}

func (s *TabSurface) readLegacyCopy(data []byte, ext string) error {
	if int64(len(data)) > files.PreviewLimit {
		return errors.New("converted Office copy exceeds size limit")
	}
	return s.openOfficeData(data, ext+"x")
}

func legacyPreviewMessage(textOnly bool) string {
	if textOnly {
		return legacyCopyMessage()
	}
	return theme.Tr("这是本机生成的版式预览，复杂对象可能有差异。选择「保留格式编辑」另存可编辑副本。", "This local preview may differ for complex objects. Use Edit with formatting to save an editable copy.")
}

func legacyCopyMessage() string {
	return theme.Tr("只提取正文、脚注、尾注或幻灯片中的文字，可能包含隐藏文字。图片、图表、演讲者备注、宏和原始排版不会复制。原件保持不变。", "Copies body text, footnotes, endnotes or slide text. Hidden text may appear. Images, charts, speaker notes, macros and original formatting are omitted. The original stays unchanged.")
}

func (s *TabSurface) renderLegacyOfficeTools(c *ui.Context, width float32) {
	if width >= 570 {
		label := theme.Tr("版式预览", "Layout preview")
		if s.office.textOnly {
			label = theme.Tr("文字预览", "Text preview")
		}
		ui.Text(c, label).SingleLine().FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
	}
	s.legacyFormatButton(c)
	button := bui.ActionButton(c, "legacy-office-copy", theme.Tr("文字副本", "Text copy"), nil, bui.ButtonGhost, s.OnConvertOffice == nil || s.converting)
	bui.Tooltip(c, button, legacyCopyMessage())
	if button.Clicked() && s.OnConvertOffice != nil {
		s.OnConvertOffice(s)
	}
}

func (s *TabSurface) legacyFormatButton(c *ui.Context) {
	title := theme.Tr("保留格式编辑", "Edit with formatting")
	if s.converting {
		title = theme.Tr("转换中…", "Converting…")
	}
	button := bui.ActionButton(c, "legacy-format-copy", title, nil, bui.ButtonSecondary, s.OnFormatCopy == nil || s.converting)
	bui.Tooltip(c, button, theme.Tr("在本机另存可编辑副本。优先使用已安装的 LibreOffice，也可用内置转换。", "Save an editable copy locally using LibreOffice when installed, otherwise the built-in converter."))
	if button.Clicked() && s.OnFormatCopy != nil && !s.converting {
		s.OnFormatCopy(s, office.LocalConverter())
		c.Invalidate()
	}
}

func (w *Workspace) saveConvertedOffice(s *TabSurface) {
	title, msg := theme.Tr("另存文字副本", "Save text copy"), legacyCopyMessage()
	if strings.EqualFold(filepath.Ext(s.Path), ".xls") {
		title = theme.Tr("另存 XLSX 副本", "Save an XLSX copy")
		msg = theme.Tr("只保留值和基础格式。缺少结果的公式会标为「公式无缓存结果」。原件保持不变。", "Copies values and basic formatting. Missing results are marked “No cached formula result”. The original stays unchanged.")
	}
	w.convertOfficeCopy(s, title, msg, true, "")
}

func (w *Workspace) saveFormattedCopy(s *TabSurface, exe string) {
	msg := theme.Tr("用内置转换保留常用格式并打开副本。复杂对象、宏和动画可能丢失，不支持的公式仅保留已存结果。请保留原件。", "Save a copy with common formatting using the built-in converter. Complex objects, macros and animations may be lost. Unsupported formulas retain only stored results. Keep the original.")
	if exe != "" {
		msg = theme.Tr("用本机 LibreOffice 转换并打开副本。复杂排版、公式或动画可能变化。宏可能丢失，请保留原件。", "Convert and open a copy with local LibreOffice. Complex layouts, formulas or animations may change. Keep the original for macros.")
	}
	w.convertOfficeCopy(s, theme.Tr("保留格式编辑", "Edit with formatting"), msg, false, exe)
}

func (w *Workspace) convertOfficeCopy(s *TabSurface, title, msg string, plain bool, exe string) {
	original, expected := s.Path, s.DiskFingerprint
	s.converting = true
	w.saveOfficeCopy(original, title, msg, func() ([]byte, string, error) {
		return legacyOfficeCopy(original, exe, expected, plain)
	}, func() { s.converting = false; w.RequestRedraw() })
}

func legacyOfficeCopy(original, exe string, expected int64, plain bool) ([]byte, string, error) {
	read := func() ([]byte, error) {
		data, over, err := files.ReadBoundedRegular(original, files.PreviewLimit)
		if err != nil {
			return nil, err
		}
		if over || files.TextFingerprint(string(data), false) != expected {
			return nil, errors.New(theme.Tr("文件已更改，请重新打开后再转换。", "File changed. Reopen it before converting."))
		}
		return data, nil
	}
	input, err := read()
	if err != nil {
		return nil, "", err
	}
	ext := strings.ToLower(filepath.Ext(original))
	var data []byte
	var skipped int
	var examples []string
	switch {
	case ext == ".xls" && bytes.HasPrefix(input, []byte("PK")):
		// An OOXML workbook carrying an old extension is already formatted.
		// Do not label an unmodified file with formulas as a values-only copy.
		if plain {
			return nil, "", errors.New(theme.Tr("这是新版工作簿，请选择「保留格式编辑」。", "This is an OOXML workbook. Choose Edit with formatting."))
		}
		data = input
	case plain && ext == ".xls":
		data, err = convertLegacyWorkbook(input)
	case plain:
		data, err = office.ConvertLegacy(input, ext)
	case exe != "":
		data, err = office.ConvertFormatted(context.Background(), exe, ext, input, files.PreviewLimit)
	case ext == ".xls":
		data, skipped, examples, err = convertXLSWithDetails(input)
	default:
		data, err = office.ConvertLegacyFormatted(input, ext)
	}
	var note string
	if err == nil && int64(len(data)) > files.PreviewLimit {
		err = worksheetLimit()
	}
	if err == nil {
		if ext == ".xls" {
			note, err = verifyConvertedWorkbook(original+"x", data)
			if err != nil {
				return nil, "", err
			}
		} else {
			var pkg *office.Package
			pkg, _, err = readOffice(data, ext+"x")
			if err == nil && pkg.ReadOnly {
				note = theme.Tr("副本受保护或有数字签名，已只读打开。", "The copy opens read-only because it is protected or digitally signed.")
				if pkg.TracksChanges {
					note = theme.Tr("副本已开启修订，已只读打开。", "The copy opens read-only because change tracking is on.")
				}
			}
		}
	}
	if err != nil {
		if !plain && exe == "" {
			return nil, "", errors.New(theme.Tr("内置转换无法完整打开此副本。请尝试本机 LibreOffice 或另存文字、值副本。原件未改动。", "The built-in converter could not open the full copy. Try LibreOffice or save a text or values copy. The original is unchanged."))
		}
		return nil, "", errors.New(theme.Tr("未能完整转换并打开副本。请检查文件和转换工具，原件未改动。", "Could not convert and verify the copy. Check the file and converter. The original is unchanged."))
	}
	if _, err = read(); err != nil {
		return nil, "", err
	}
	if skipped > 0 {
		note = strings.TrimSpace(note + " " + fmt.Sprintf(theme.Tr("有 %d 个公式无法转换，仅保留已有结果或缺失标记。", "%d formulas could not be converted. Only stored results or missing-result labels were kept."), skipped))
		if len(examples) > 0 {
			note += fmt.Sprintf(theme.Tr("请核对 %s。", " Check %s."), strings.Join(examples, theme.Tr("、", ", ")))
		}
	}
	return data, note, nil
}

// Validate every visible tab using the same grid limits as the editor.
// Release each grid as we go so a large workbook need not stay resident.
func verifyConvertedWorkbook(path string, data []byte) (string, error) {
	check := TabSurface{Path: path, PreviewBytes: data}
	if err := check.loadWorkbook(); err != nil {
		if check.book != nil && len(check.book.names) > 0 {
			return "", fmt.Errorf(theme.Tr("无法打开副本的起始工作表。%w", "Cannot open the initial worksheet in the copy. %w"), err)
		}
		return "", err
	}
	b := check.book
	f, err := openWorkbook(data)
	if err != nil {
		return "", err
	}
	defer f.Close()
	first := b.active
	var protected, failed []string
	for _, name := range b.names {
		if name != first {
			if err := check.activateWorksheet(f, name); err != nil {
				failed = append(failed, name)
				continue
			}
		}
		if b.sheets[name].readOnly {
			protected = append(protected, name)
		}
		delete(b.sheets, name)
	}
	if len(failed) > 0 {
		return "", fmt.Errorf(theme.Tr("副本中的工作表超出编辑范围或无法完整打开（%s）。未写入副本，原件未修改。", "Could not open all worksheets within the editing limits (%s). No copy was written. The original is unchanged."), strings.Join(failed, ", "))
	}
	if b.signed {
		return theme.Tr("副本有数字签名，已只读打开。", "The digitally signed copy is read-only."), nil
	}
	if len(protected) > 0 {
		return fmt.Sprintf(theme.Tr("以下工作表受保护，仅供查看（%s）。", "These sheets are protected and read-only (%s)."), strings.Join(protected, ", ")), nil
	}
	return "", nil
}

// Prefer a free sibling name. WriteRecoveryCopy still performs the final
// exclusive creation if a file appears while the chooser is open.
func officeCopyName(original, ext string) string {
	base := strings.TrimSuffix(original, filepath.Ext(original))
	name := base + ext
	for n := 2; n <= 1000; n++ {
		if _, err := os.Lstat(name); err != nil {
			return name
		}
		name = fmt.Sprintf("%s %d%s", base, n, ext)
	}
	return name
}

func (w *Workspace) saveOfficeCopy(original, title, msg string, convert func() ([]byte, string, error), done func()) {
	win := w.Window()
	ext := strings.ToLower(filepath.Ext(original)) + "x"
	kind := strings.ToUpper(ext[1:])
	go func() {
		var note string
		path, err := files.SaveDialog(win, mygo.SaveDialogOptions{
			Title: title, Message: msg, DefaultPath: officeCopyName(original, ext),
			Filters: []mygo.FileFilter{{Name: kind, Extensions: []string{ext[1:]}}}, CreateDirectories: true,
		})
		if path != "" && err == nil {
			if !strings.EqualFold(filepath.Ext(path), ext) {
				path += ext
			}
			var data []byte
			if _, exists := os.Lstat(path); exists == nil {
				err = os.ErrExist
			} else if !errors.Is(exists, os.ErrNotExist) {
				err = exists
			} else {
				data, note, err = convert()
			}
			if err == nil {
				err = files.WriteRecoveryCopy(path, bytes.NewReader(data))
			}
		}
		if errors.Is(err, os.ErrExist) {
			err = errors.New(theme.Tr("文件已存在，请另选文件名。", "File exists. Choose another name."))
		}
		w.RunOnMain(func() {
			if done != nil {
				done()
			}
			if err == nil && path != "" {
				err = w.OpenNote(path, 0)
			}
			if err != nil {
				w.notify(err.Error(), "error")
			} else if note != "" {
				w.notify(note, "info")
			}
		})
	}()
}
