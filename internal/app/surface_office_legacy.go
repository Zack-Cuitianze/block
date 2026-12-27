package app

import (
	"bytes"
	"errors"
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
	kind := strings.ToUpper(strings.TrimPrefix(filepath.Ext(s.Path), ".")) + "X"
	if width >= 380 {
		ui.Text(c, theme.Tr("仅预览文字", "Text preview only")).SingleLine().FontSize(theme.FontSmall).TextColor(theme.Ocean().TextSecondary)
	}
	title := theme.Tr("另存为 ", "Save as ") + kind
	if width < 380 {
		title = theme.Tr("另存文字副本", "Save text copy")
	}
	button := bui.ActionButton(c, "legacy-office-copy", title, nil, bui.ButtonGhost, s.OnConvertOffice == nil)
	bui.Tooltip(c, button, legacyCopyMessage())
	if button.Clicked() && s.OnConvertOffice != nil {
		s.OnConvertOffice(s.Path, s.office.data)
	}
}

func (w *Workspace) saveConvertedOffice(original string, data []byte) {
	win := w.Window()
	ext := strings.ToLower(filepath.Ext(original)) + "x"
	kind := strings.ToUpper(ext[1:])
	go func() {
		path, err := files.SaveDialog(win, mygo.SaveDialogOptions{
			Title: theme.Tr("另存文字副本", "Save text copy"), Message: legacyCopyMessage(),
			DefaultPath: strings.TrimSuffix(original, filepath.Ext(original)) + ext,
			Filters:     []mygo.FileFilter{{Name: kind, Extensions: []string{ext[1:]}}}, CreateDirectories: true,
		})
		if err == nil {
			if path == "" {
				return
			}
			if !strings.EqualFold(filepath.Ext(path), ext) {
				path += ext
			}
			err = files.WriteRecoveryCopy(path, bytes.NewReader(data))
		}
		if errors.Is(err, os.ErrExist) {
			err = errors.New(theme.Tr("文件已存在，请另选文件名。", "File exists. Choose another name."))
		}
		w.RunOnMain(func() {
			if err == nil {
				err = w.OpenNote(path, 0)
			}
			if err != nil {
				w.notify(err.Error(), "error")
			}
		})
	}()
}
