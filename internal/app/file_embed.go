package app

import (
	"os"
	"path/filepath"

	"block/internal/editor"
	"block/internal/files"
	"block/internal/model"
	"block/internal/pdf"
	"block/internal/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type inlineFilePreview struct {
	surface *TabSurface
	web     *htmlPreviewEntry
}

func (w *Workspace) PickEmbedFile(done func(string)) {
	win := w.Window()
	go func() {
		paths, err := files.OpenDialog(win, mygo.OpenDialogOptions{
			Title:   theme.Tr("重新选择文件", "Choose replacement file"),
			Filters: []mygo.FileFilter{{Name: "HTML / PDF", Extensions: []string{"html", "htm", "xhtml", "pdf"}}},
		})
		if err == nil && len(paths) > 0 {
			w.RunOnMain(func() { done(paths[0]) })
		}
	}()
}

func (w *Workspace) NewFilePreview(target model.VerifiedFileTarget) editor.FilePreview {
	return w.NewFilePreviewWithState("", "", target)
}

func (w *Workspace) NewFilePreviewWithState(notePath, embedKey string, target model.VerifiedFileTarget) editor.FilePreview {
	isPDF := files.IsPDFPath(target.AbsPath)
	if isPDF && pdf.NativeSupported() {
		surf := &TabSurface{
			Path:           target.AbsPath,
			IsPDF:          true,
			OnRedraw:       w.RequestRedraw,
			inlinePDF:      true,
			inlineNotePath: notePath,
			inlineEmbedKey: embedKey,
		}
		surf.restoreViewState()
		return &inlineFilePreview{surface: surf}
	}
	win := w.Window()
	if win == nil || win.IsDestroyed() || RegisterHTMLPreviewRuntime() != nil {
		return nil
	}
	token, err := newHTMLPreviewToken()
	if err != nil {
		return nil
	}
	kind := previewKindHTML
	if isPDF {
		kind = previewKindPDF
	}
	wv, err := win.NewWebView(mygo.WebViewOptions{BackgroundColor: stagePaletteHex(theme.Ocean().Paper), Page: mygo.PageOptions{DevTools: mygo.DevToolsDisabled}})
	if err != nil {
		return nil
	}
	entry := &htmlPreviewEntry{wv: wv, page: wv.Page(), token: token, entryName: filepath.Base(target.AbsPath), kind: kind}
	if entry.page == nil {
		entry.destroy()
		return nil
	}
	entry.page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	entry.page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if isExternalHTTPURL(req.URL) || (req.UserInitiated && isHTMLPreviewAppScheme(req.URL)) {
			go func(u string) { _ = mygo.Shell.OpenExternal(u) }(req.URL)
		}
		return nil
	})
	entry.unsubNav = entry.page.OnWillNavigate(func(ev *mygo.NavigateEvent) {
		if ev != nil && !isAllowedHTMLPreviewNavigation(ev.URL, token) {
			ev.PreventDefault()
			if ev.UserInitiated && (isExternalHTTPURL(ev.URL) || isHTMLPreviewAppScheme(ev.URL)) {
				go func(u string) { _ = mygo.Shell.OpenExternal(u) }(ev.URL)
			}
		}
	})
	registerHTMLPreviewSession(token, &htmlPreviewSession{page: entry.page, entryName: entry.entryName, kind: kind, inlineTarget: &target})
	if err := entry.page.LoadURL(htmlPreviewEntryURL(token, entry.entryName, kind, 0)); err != nil {
		entry.destroy()
		return nil
	}
	return &inlineFilePreview{web: entry}
}

// Resolve subresources relative to the attachment, never the volume root used by a full tab.
func openInlineAsset(target *model.VerifiedFileTarget, rel string) (*os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(target.ConfineRoot)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	info, _, err := files.RootDirIdentityToken(root)
	if err != nil || !os.SameFile(info, target.ConfineRootInfo) {
		return nil, nil, errHTMLPreviewPathBlocked
	}
	dir, err := root.OpenRoot(filepath.Dir(target.ConfineRel))
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	name, err := filepath.Localize(rel)
	if err != nil || (!files.IsHTMLPath(target.AbsPath) && name != filepath.Base(target.ConfineRel)) {
		return nil, nil, errHTMLPreviewPathBlocked
	}
	f, fi, err := files.OpenRootRegularNonBlockNoFollow(dir, name)
	if err != nil {
		return nil, nil, err
	}
	if name == filepath.Base(target.ConfineRel) && !os.SameFile(fi, target.FileInfo) {
		f.Close()
		return nil, nil, errHTMLPreviewPathBlocked
	}
	return f, fi, nil
}

func (p *inlineFilePreview) Render(c *ui.Context) {
	if p.surface != nil {
		p.surface.renderPDFPreview(c, 0, nil, nil)
		return
	}
	ui.WebView(c.Key("inline-web"), p.web.wv).Fill()
}

func (p *inlineFilePreview) Pages() (int, int) {
	if p.surface == nil {
		return 0, 0
	}
	st := &p.surface.pdf
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.currentPage + 1, len(st.pageSizes)
}

func (p *inlineFilePreview) FlushViewState() {
	if p != nil && p.surface != nil {
		p.surface.persistViewState()
	}
}

func (p *inlineFilePreview) Close() {
	if p.surface != nil {
		p.surface.releasePDF()
	}
	if p.web != nil {
		p.web.destroy()
	}
}
