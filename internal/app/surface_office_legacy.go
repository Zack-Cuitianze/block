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
	data, err := office.ConvertLegacy(original, ext)
	if err != nil {
		return err
	}
	if int64(len(data)) > files.PreviewLimit {
		return errors.New("converted Office copy exceeds size limit")
	}
	if err = s.openOfficeData(data, ext+"x"); err != nil {
		return err
	}
	s.DiskFingerprint = files.TextFingerprint(string(original), false)
	s.office.legacy = true
	s.office.pkg.ReadOnly = true
	return nil
}

func legacyCopyMessage() string {
	return theme.Tr("只提取正文、脚注、尾注或幻灯片中的文字，可能包含隐藏文字。图片、图表、演讲者备注、宏和原始排版不会复制。原件保持不变。", "Copies body text, footnotes, endnotes or slide text. Hidden text may appear. Images, charts, speaker notes, macros and original formatting are omitted. The original stays unchanged.")
}

func (s *TabSurface) renderLegacyOfficeTools(c *ui.Context, width float32) {
	if width >= 570 {
		ui.Text(c, theme.Tr("文字预览", "Text preview")).SingleLine().FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
	}
	s.legacyFormatButton(c)
	button := bui.ActionButton(c, "legacy-office-copy", theme.Tr("文字副本", "Text copy"), nil, bui.ButtonGhost, s.OnConvertOffice == nil || s.converting)
	bui.Tooltip(c, button, legacyCopyMessage())
	if button.Clicked() && s.OnConvertOffice != nil {
		s.OnConvertOffice(s.Path, s.office.data)
	}
}

func (s *TabSurface) legacyFormatButton(c *ui.Context) {
	title := theme.Tr("保留格式编辑", "Edit with formatting")
	if s.converting {
		title = theme.Tr("转换中…", "Converting…")
	}
	button := bui.ActionButton(c, "legacy-format-copy", title, nil, bui.ButtonSecondary, s.OnFormatCopy == nil || s.converting)
	bui.Tooltip(c, button, theme.Tr("用本机 LibreOffice 转为可编辑副本，保留原文件。", "Convert to an editable copy with local LibreOffice. The original stays unchanged."))
	if button.Clicked() && s.OnFormatCopy != nil && !s.converting {
		if exe := office.LocalConverter(); exe != "" {
			s.OnFormatCopy(s, exe)
		} else {
			s.converterHelp = true
		}
		c.Invalidate()
	}
	ok, _ := bui.ConfirmDialog(c, &s.converterHelp, bui.ConfirmDialogOptions{
		ID: "office-local-engine", Title: theme.Tr("需要 LibreOffice", "LibreOffice required"),
		Description:  theme.Tr("未找到本机 LibreOffice。安装后再点「保留格式编辑」，即可在本机转换旧版文件。原件不会被修改。", "Install LibreOffice and choose Edit with formatting again. Conversion runs locally and leaves the original unchanged."),
		ConfirmLabel: theme.Tr("打开下载页", "Open download page"),
	})
	if ok {
		c.OpenURL("https://www.libreoffice.org/download/download-libreoffice/")
	}
}

func (w *Workspace) saveConvertedOffice(original string, data []byte) {
	title, msg := theme.Tr("另存文字副本", "Save text copy"), legacyCopyMessage()
	if strings.EqualFold(filepath.Ext(original), ".xls") {
		title = theme.Tr("另存 XLSX 副本", "Save an XLSX copy")
		msg = theme.Tr("只保留值和基础格式。缺少结果的公式会标为「公式无缓存结果」。原件保持不变。", "Copies values and basic formatting. Missing results are marked “No cached formula result”. The original stays unchanged.")
	}
	w.saveOfficeCopy(original, title, msg, func() ([]byte, string, error) { return data, "", nil }, nil)
}

func (w *Workspace) saveFormattedCopy(s *TabSurface, exe string) {
	original, expected := s.Path, s.DiskFingerprint
	s.converting = true
	w.saveOfficeCopy(original, theme.Tr("保留格式编辑", "Edit with formatting"),
		theme.Tr("用本机 LibreOffice 转换并打开副本。复杂排版、公式或动画可能变化。宏可能丢失，请保留原件。", "Convert and open a copy with local LibreOffice. Complex layouts, formulas or animations may change. Keep the original for macros."),
		func() ([]byte, string, error) { return formattedCopy(original, exe, expected) }, func() { s.converting = false; w.RequestRedraw() })
}

func formattedCopy(original, exe string, expected int64) ([]byte, string, error) {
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
	data, err := office.ConvertFormatted(context.Background(), exe, ext, input, files.PreviewLimit)
	var note string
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
		return nil, "", errors.New(theme.Tr("未能完整转换并打开副本。请检查文件内容、大小和 LibreOffice 安装。原件未改动。", "Could not convert and verify the copy. Check the file, size and LibreOffice installation. The original is unchanged."))
	}
	if _, err = read(); err != nil {
		return nil, "", err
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
