package app

import (
	"errors"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo"
)

// Whole-file writes must keep the chosen codec even when the new bytes
// also form valid UTF-8 (for example, GBK “茅” and UTF-8 “é”).
func (w *Workspace) writeEncodedSource(target model.VerifiedFileTarget, text string, src *model.SourceFile) error {
	path := target.AbsPath
	params := sourceWriteParams{path: path, bom: src.BOM, encoding: src.Encoding, expectedFP: src.DiskFingerprint,
		binding: target, hasBind: target.ConfineRoot != "" || target.EnforceIdentity}
	fp, info, id, _, _, err := writeSourceTextToDisk(params, text, nil)
	if err != nil {
		return err
	}
	target.FileInfo, target.FileIdentity = info, id
	cf, err := files.ReopenSource(target, src.Encoding)
	if err != nil {
		return err
	}
	if cf.Source.DiskFingerprint != fp {
		return errors.New(theme.Tr("保存后文件已变化，请重新打开", "The file changed after saving. Reopen it."))
	}
	w.installTabSurface(path, NewTabSurfacePreloaded(path, cf), &target)
	w.RescanNotebook()
	w.RequestRedraw()
	return nil
}

func (w *Workspace) sourceEncodingMenu(s *TabSurface) []bui.MenuItemSpec {
	if s == nil || !s.uncertainEncoding && (!s.IsEditableSource() || s.Source.BinaryPlist || s.Source.BOM) {
		return nil
	}
	menu := w.tabMenu
	ic := icons.Code
	items := []bui.MenuItemSpec{{
		ID: "page-reopen-encoding", Label: theme.Tr("按编码重新打开", "Reopen with encoding"), Icon: &ic,
		HasSubmenu: !menu.encodingExpanded,
		OnClick: func() {
			menu.encodingExpanded = !menu.encodingExpanded
			w.RequestRedraw()
		},
	}}
	if menu.encodingExpanded {
		for _, enc := range []model.TextEncoding{model.TextEncodingUTF8, model.TextEncodingGBK, model.TextEncodingUTF16LE, model.TextEncodingUTF16BE} {
			name := sourceEncodingLabel(enc)
			items = append(items, bui.MenuItemSpec{
				ID: "page-encoding-" + name, Label: name, Indent: theme.Space16,
				Checked: s.HasSource && s.Source.Encoding == enc,
				OnClick: func() {
					menu.Close()
					if !s.HasSource || s.Source.Encoding != enc {
						w.reopenSourceEncoding(s, enc)
					}
				},
			})
		}
	}
	return items
}

func (w *Workspace) reopenSourceEncoding(s *TabSurface, enc model.TextEncoding) {
	path, fp := s.Path, s.DiskFingerprint
	dirty := theme.Tr("请先保存或撤销修改，再按其他编码打开", "Save or undo your changes before reopening with another encoding")
	if s.IsDirty() {
		w.setNotice(dirty)
		return
	}
	target, _ := w.tabBinding(path)
	target.AbsPath = path
	async := mygo.App.IsReady()
	load := func() {
		cf, err := files.ReopenSource(target, enc)
		var next *TabSurface
		if err == nil {
			next = NewTabSurfacePreloaded(path, cf)
			if next.Source.Lightweight {
				next.ensureCodeState()
			}
		}
		apply := func() {
			if w.ActiveNotePath() != path || w.SurfaceFor(path) != s {
				return
			}
			switch {
			case err != nil:
				w.setNotice(err.Error())
			case s.IsDirty():
				w.setNotice(dirty)
			case s.DiskFingerprint != fp || fp != 0 && next.DiskFingerprint != fp:
				w.setNotice(theme.Tr("磁盘上的文件已更改，请重新打开", "The file changed on disk. Reopen it."))
			default:
				next.showFileSource = s.showFileSource
				next.HTMLShowSource, next.SVGShowSource = s.HTMLShowSource, s.SVGShowSource
				w.installTabSurface(path, next, &target)
				next.RequestFocus()
				w.RequestRedraw()
			}
		}
		if async {
			w.RunOnMain(apply)
		} else {
			apply()
		}
	}
	if async {
		go load()
	} else {
		load()
	}
}
