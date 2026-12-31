package modals

import (
	"net/url"
	"path/filepath"
	"strings"

	"block/internal/icons"
	"block/internal/theme"
	internalui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// A web block is created and edited in one dialog. Three sources — a file, a
// site running on this Mac, or a page on the web — share a URL field, a name,
// and one switch. The dialog validates on submit, so a half-typed address is
// not scolded at while it is still being typed.

// WebBlockKind is the sort of page a new web block will show.
type WebBlockKind int

const (
	// WebBlockLocalFile shows an .html file from disk.
	WebBlockLocalFile WebBlockKind = iota
	// WebBlockLocalSite shows a site already running on this machine.
	WebBlockLocalSite
	// WebBlockInternet shows a page from the internet.
	WebBlockInternet
)

// WebBlockResult is what the insert dialog returns to the workspace.
type WebBlockResult struct {
	Kind   WebBlockKind
	Path   string
	Host   string
	URL    string
	Name   string
	Height float32
}

// OpenWebBlockPicker opens the dialog for a new block. pick opens the native
// file dialog; submit receives the finished answer.
func (m *Manager) OpenWebBlockPicker(pick func(func(string)), submit func(WebBlockResult)) {
	m.webBlockEditing = false
	m.webBlockHeight = 0
	m.webBlockOpen = true
	m.webBlockKind = WebBlockInternet
	m.webBlockPath = ""
	m.webBlockHost = "127.0.0.1:3000"
	m.webBlockURL = ""
	m.webBlockName = ""
	m.webBlockErr = ""
	m.webBlockSubmit = submit
	m.webBlockPick = pick
}

// OpenWebBlockEditor reopens the same dialog for an existing block: the fields
// start from its current fence, and saving rewrites that fence in place.
func (m *Manager) OpenWebBlockEditor(current WebBlockResult, pick func(func(string)), submit func(WebBlockResult)) {
	m.OpenWebBlockPicker(pick, submit)
	m.webBlockEditing = true
	m.webBlockHeight = current.Height
	m.webBlockURL = current.URL
	m.webBlockName = current.Name
	switch {
	case current.Kind == WebBlockLocalFile:
		m.webBlockKind = WebBlockLocalFile
		m.webBlockPath = current.Path
	case current.Kind == WebBlockLocalSite:
		m.webBlockKind = WebBlockLocalSite
		m.webBlockHost = current.Host
	default:
		m.webBlockKind = WebBlockInternet
		if strings.TrimSpace(m.webBlockURL) == "" {
			m.webBlockURL = current.URL
		}
	}
}

// CloseWebBlockPicker dismisses the dialog without inserting anything.
func (m *Manager) CloseWebBlockPicker() {
	m.webBlockOpen = false
	m.webBlockSubmit = nil
	m.webBlockPick = nil
}

// IsWebBlockPickerOpen reports whether the insert dialog is up.
func (m *Manager) IsWebBlockPickerOpen() bool { return m.webBlockOpen }

func (m *Manager) renderWebBlockModal(c *ui.Context) {
	pal := theme.Ocean()
	open := true
	title := theme.Tr("添加网页块", "Add a Web Block")
	submitLabel := theme.Tr("添加", "Add")
	if m.webBlockEditing {
		title = theme.Tr("编辑网页块", "Edit Web Block")
		submitLabel = theme.Tr("保存", "Save")
	}
	internalui.ModalCard(c, "web-block-modal", title, &open, 480, 0, func() {
		internalui.ModalBody(c, func() {
			internalui.ModalTitle(c, title)
			internalui.ModalDescription(c, theme.Tr("网页块把真实网页放进笔记里，和笔记本身互不相通。",
				"A web block shows a real page inside the note, separate from the note itself."))

			m.renderWebBlockKindRow(c, pal, WebBlockLocalFile, icons.Code,
				theme.Tr("本地 HTML 文件", "Local HTML File"),
				theme.Tr("只能读到同目录里的文件。", "It can only read files beside it."))
			m.renderWebBlockKindRow(c, pal, WebBlockLocalSite, icons.WindowMax,
				theme.Tr("本机上的网站", "Site on This Mac"),
				theme.Tr("比如 127.0.0.1:3000。", "For example 127.0.0.1:3000."))
			m.renderWebBlockKindRow(c, pal, WebBlockInternet, icons.Globe,
				theme.Tr("互联网网页", "Page on the Web"),
				theme.Tr("任何公开页面。", "Any public page."))

			switch m.webBlockKind {
			case WebBlockLocalFile:
				m.renderWebBlockFileField(c, pal)
			case WebBlockLocalSite:
				m.renderWebBlockHostField(c, pal)
			default:
				m.renderWebBlockURLField(c, pal)
			}

			m.renderWebBlockNameField(c, pal)

			if m.webBlockErr != "" {
				ui.Text(c, m.webBlockErr).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.Danger).SingleLine().Ellipsis("…")
			}
		})

		internalui.ModalFooter(c, func() {
			if internalui.ActionButton(c, "web-block-cancel", theme.Tr("取消", "Cancel"), nil, internalui.ButtonGhost, false).Clicked() {
				m.CloseWebBlockPicker()
				return
			}
			if internalui.ActionButton(c, "web-block-add", submitLabel, nil, internalui.ButtonPrimary, false).Clicked() {
				m.submitWebBlock()
			}
		})
	})
	if !open {
		m.CloseWebBlockPicker()
	}
}

// renderWebBlockKindRow is one choice: a radio dot, a name, and one line that
// says what picking it means. Rows, not a segmented control: the choice has
// consequences, and each choice needs its sentence.
func (m *Manager) renderWebBlockKindRow(c *ui.Context, pal theme.Palette, kind WebBlockKind, glyph icons.Icon, label, detail string) {
	selected := m.webBlockKind == kind
	bg := ui.Transparent
	border := ui.Transparent
	if selected {
		bg = pal.Selected
		border = pal.SelectedBorder
	}
	row := ui.ButtonBase(c.Key("web-block-kind-"+kindID(kind))).FillWidth().
		Padding(theme.Space10, theme.Space12).Radius(theme.RadiusMD).
		AlignItems(ui.Center).Gap(theme.Space10).
		Border(1, border).Cursor(ui.CursorPointer).Background(bg)
	if row.Hovered() && !selected {
		row.Background(pal.Hover)
	}
	internalui.Probe(row, "web-block-kind-"+kindID(kind))
	row.Children(func() {
		dot := ui.Box(c).Size(16, 16).Shrink(0).Center().Radius(8).Border(1, pal.BtnBorder)
		if selected {
			dot.Border(1.5, pal.Accent)
			dot.Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(pal.Accent)
			})
		}
		iconBox := ui.Box(c).Size(theme.IconRow, theme.IconRow).Shrink(0).Center()
		iconBox.Children(func() {
			icons.Draw(c, glyph, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
		})
		ui.Column(c).MinWidth(0).Grow(1).Gap(theme.Space2).Children(func() {
			ui.Text(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().Ellipsis("…")
			ui.Text(c, detail).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
				TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
		})
	})
	if row.Clicked() {
		m.webBlockKind = kind
		m.webBlockErr = ""
	}
}

func (m *Manager) renderWebBlockURLField(c *ui.Context, pal theme.Palette) {
	ui.Text(c, theme.Tr("网页地址", "Web address")).FontSize(theme.FontSmall).
		FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).
		TextColor(pal.TextSecondary).SingleLine()
	frame, in := internalui.TextInput(c, &m.webBlockURL, internalui.TextInputOptions{
		ID:          "web-block-url",
		Placeholder: "https://example.com",
		Label:       theme.Tr("网页地址", "Web address"),
		AutoFocus:   true,
	})
	frame.FillWidth()
	if in.Changed() {
		m.webBlockErr = ""
	}
	if in.Submitted() {
		m.submitWebBlock()
	}
}

func (m *Manager) renderWebBlockFileField(c *ui.Context, pal theme.Palette) {
	label := filepath.Base(m.webBlockPath)
	if strings.TrimSpace(m.webBlockPath) == "" {
		label = theme.Tr("还没有选择文件", "No file chosen")
	}
	ui.Row(c).FillWidth().Height(theme.HeightControl).AlignItems(ui.Center).
		Gap(theme.Space8).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(pal.TextSecondary).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
		if internalui.ActionButton(c, "web-block-pick-file",
			theme.Tr("选择文件…", "Choose File…"), nil, internalui.ButtonSecondary, false).Clicked() {
			if m.webBlockPick != nil {
				m.webBlockPick(func(path string) {
					if strings.TrimSpace(path) == "" {
						return
					}
					m.webBlockPath = path
					m.webBlockErr = ""
				})
			}
		}
	})
}

func (m *Manager) renderWebBlockHostField(c *ui.Context, pal theme.Palette) {
	ui.Text(c, theme.Tr("站点地址", "Site address")).FontSize(theme.FontSmall).
		FixedLineHeight(theme.LineSmall).FontWeight(theme.WeightControl).
		TextColor(pal.TextSecondary).SingleLine()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space6).Children(func() {
		ui.Text(c, "http://").FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
			TextColor(pal.TextSecondary).Shrink(0)
		frame, in := internalui.TextInput(c, &m.webBlockHost, internalui.TextInputOptions{
			ID:          "web-block-host",
			Placeholder: "127.0.0.1:3000",
			Label:       theme.Tr("站点地址", "Site address"),
			AutoFocus:   true,
		})
		frame.Grow(1)
		if in.Changed() {
			m.webBlockErr = ""
		}
		if in.Submitted() {
			m.submitWebBlock()
		}
	})
}

func (m *Manager) renderWebBlockNameField(c *ui.Context, pal theme.Palette) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		frame, _ := internalui.TextInput(c, &m.webBlockName, internalui.TextInputOptions{
			ID:          "web-block-name",
			Placeholder: theme.Tr("名称（可选）", "Name (optional)"),
			Label:       theme.Tr("网页块名称", "Block name"),
		})
		frame.Grow(1)
		ui.Text(c, theme.Tr("显示在块顶部的名称", "Shown at the top of the block")).
			FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(pal.Placeholder).SingleLine().Shrink(0)
	})
}

// submitWebBlock validates and hands the answer to the workspace. One message
// per problem, next to the field that caused it, and the dialog stays open.
func (m *Manager) submitWebBlock() {
	var result WebBlockResult
	switch m.webBlockKind {
	case WebBlockLocalFile:
		path := strings.TrimSpace(m.webBlockPath)
		if path == "" {
			m.webBlockErr = theme.Tr("先选一个 HTML 文件。", "Choose an HTML file first.")
			return
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".html", ".htm":
		default:
			m.webBlockErr = theme.Tr("选一个 .html 或 .htm 文件。", "Choose an .html or .htm file.")
			return
		}
		result.Kind = WebBlockLocalFile
		result.Path = path
		result.URL = fileURL(path)
	case WebBlockLocalSite:
		host := strings.TrimSpace(m.webBlockHost)
		host = strings.TrimPrefix(strings.TrimPrefix(host, "http://"), "https://")
		host = strings.TrimRight(host, "/")
		if host == "" || host != "localhost" && !strings.Contains(host, ".") && !strings.Contains(host, ":") {
			m.webBlockErr = theme.Tr("填一个本机地址，比如 127.0.0.1:3000。",
				"Enter an address on this Mac, such as 127.0.0.1:3000.")
			return
		}
		result.Kind = WebBlockLocalSite
		result.Host = host
		result.URL = "http://" + host
	default:
		raw := strings.TrimSpace(m.webBlockURL)
		if raw == "" {
			m.webBlockErr = theme.Tr("填一个网页地址。", "Enter a web address.")
			return
		}
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			m.webBlockErr = theme.Tr("这个地址不完整。试试 https://example.com 这样的写法。",
				"That address isn’t complete. Try something like https://example.com.")
			return
		}
		if u.User != nil {
			m.webBlockErr = theme.Tr("地址里不能带用户名或密码。", "Addresses with a username or password aren’t allowed here.")
			return
		}
		result.Kind = WebBlockInternet
		result.URL = raw
	}
	// The name belongs to the block, not to one kind of address: local files
	// and local sites get one too.
	result.Name = strings.TrimSpace(m.webBlockName)
	result.Height = m.webBlockHeight
	if m.webBlockSubmit != nil {
		m.webBlockSubmit(result)
	}
	m.CloseWebBlockPicker()
}

func fileURL(path string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	return u.String()
}

func kindID(kind WebBlockKind) string {
	switch kind {
	case WebBlockLocalFile:
		return "file"
	case WebBlockLocalSite:
		return "local"
	default:
		return "internet"
	}
}
