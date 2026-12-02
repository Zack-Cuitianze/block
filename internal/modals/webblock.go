package modals

import (
	"strings"

	"block/internal/icons"
	"block/internal/theme"
	internalui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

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
	Links  bool
	Height float32
}

// OpenWebBlockPicker asks what kind of website the new block should show.
// pick opens the native file dialog; submit receives the finished answer.
func (m *Manager) OpenWebBlockPicker(pick func(func(string)), submit func(WebBlockResult)) {
	m.webBlockEditing = false
	m.webBlockHeight = 0
	m.webBlockOpen = true
	m.webBlockKind = WebBlockInternet
	m.webBlockPath = ""
	m.webBlockHost = "127.0.0.1:3000"
	m.webBlockURL = ""
	m.webBlockName = ""
	m.webBlockLinks = false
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
	m.webBlockLinks = current.Links
	switch {
	case current.Kind == WebBlockLocalFile:
		m.webBlockKind = WebBlockLocalFile
		m.webBlockPath = current.Path
	case current.Kind == WebBlockLocalSite:
		m.webBlockKind = WebBlockLocalSite
		m.webBlockHost = current.Host
	default:
		m.webBlockKind = WebBlockInternet
		// A file or local page edited as a URL: show what it points at.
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
	title := theme.Tr("你想展示什么类型的网站？", "What kind of website do you want to display?")
	if m.webBlockEditing {
		title = theme.Tr("编辑这个网页块", "Edit this web block")
	}
	internalui.ModalCard(c, "web-block-modal", title, &open, 460, 0, func() {
		ui.Column(c).FillWidth().Padding(theme.Space20).Gap(theme.Space12).Children(func() {
			ui.Text(c, title).FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
				FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine().Ellipsis("…")
			m.webBlockOptionRow(c, pal, WebBlockLocalFile, icons.Code,
				theme.Tr("本地 HTML 文件", "Local HTML file"),
				theme.Tr("选一个 .html 文件，它只能读到同目录里的文件。", "Pick an .html file; it can only reach files beside it."))
			m.webBlockOptionRow(c, pal, WebBlockLocalSite, icons.WindowMax,
				theme.Tr("本地已部署网站", "Local hosted site"),
				theme.Tr("这台电脑上跑着的站点，比如 127.0.0.1:3000。", "A site running on this machine, e.g. 127.0.0.1:3000."))
			m.webBlockOptionRow(c, pal, WebBlockInternet, icons.Globe,
				theme.Tr("互联网网站", "Internet"),
				theme.Tr("网上的任何页面。", "Any page on the web."))

			switch m.webBlockKind {
			case WebBlockLocalFile:
				m.renderWebBlockFileField(c, pal)
			case WebBlockLocalSite:
				m.renderWebBlockHostField(c, pal)
			default:
				m.renderWebBlockInternetFields(c, pal)
			}

			if m.webBlockErr != "" {
				ui.Text(c, m.webBlockErr).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					TextColor(pal.Danger).SingleLine()
			}

			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.End).Gap(theme.Space8).Children(func() {
				if internalui.ActionButton(c, "web-block-cancel", theme.Tr("取消", "Cancel"), nil, internalui.ButtonGhost, false).Clicked() {
					m.CloseWebBlockPicker()
					return
				}
				label := theme.Tr("添加", "Add")
				if m.webBlockEditing {
					label = theme.Tr("保存", "Save")
				}
				add := internalui.ActionButton(c, "web-block-add", label, nil, internalui.ButtonPrimary, false)
				if add.Clicked() {
					m.submitWebBlock()
				}
			})
		})
	})
	if !open {
		m.CloseWebBlockPicker()
	}
}

func (m *Manager) webBlockOptionRow(c *ui.Context, pal theme.Palette, kind WebBlockKind, glyph icons.Icon, label, detail string) {
	selected := m.webBlockKind == kind
	bg := ui.Transparent
	border := ui.Transparent
	if selected {
		bg = pal.Selected
		border = pal.Accent
	}
	row := ui.ButtonBase(c.Key("web-block-kind-"+kindID(kind))).FillWidth().Padding(theme.Space10, theme.Space12).
		Radius(theme.RadiusMD).AlignItems(ui.Center).Gap(theme.Space10).
		Border(1, border).Cursor(ui.CursorPointer).Background(bg)
	hovered := row.Hovered()
	if hovered && !selected {
		internalui.AnimateSurfaceColors(row, pal.Hover, ui.Transparent, false)
	} else {
		internalui.AnimateSurfaceColors(row, bg, border, selected)
	}
	internalui.Probe(row, "web-block-kind-"+kindID(kind))
	row.Children(func() {
		iconBox := ui.Box(c).Size(theme.FontPage, theme.FontPage).Shrink(0).Center()
		iconBox.Children(func() {
			icons.Draw(c, glyph, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
		})
		ui.Column(c).MinWidth(0).Grow(1).Gap(theme.Space2).Children(func() {
			ui.Text(c, label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine().Ellipsis("…")
			ui.Text(c, detail).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
				TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
		})
	})
	if row.Clicked() {
		m.webBlockKind = kind
		m.webBlockErr = ""
	}
}

func (m *Manager) renderWebBlockFileField(c *ui.Context, pal theme.Palette) {
	label := m.webBlockPath
	if label == "" {
		label = theme.Tr("还没有选择文件", "No file chosen")
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
		ui.Text(c, label).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
			TextColor(pal.TextSecondary).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
		if internalui.ActionButton(c, "web-block-pick-file", theme.Tr("选择文件…", "Choose file…"), nil, internalui.ButtonSecondary, false).Clicked() {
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
	ui.Column(c).FillWidth().Gap(theme.Space6).Children(func() {
		ui.Text(c, theme.Tr("站点地址", "Address")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.Space4).Children(func() {
			ui.Text(c, "http://").FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
				TextColor(pal.TextSecondary).SingleLine()
			in := ui.TextInput(c.Key("web-block-host"), &m.webBlockHost).
				Placeholder("127.0.0.1:3000").PlaceholderColor(pal.Placeholder).
				Label(theme.Tr("站点地址", "Address")).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
				Height(theme.HeightControl).Grow(1).Radius(theme.RadiusMD).
				Background(pal.Shell).Border(1, pal.Hairline)
			internalui.Probe(in, "web-block-host")
			if in.Changed() {
				m.webBlockErr = ""
			}
		})
	})
}

func (m *Manager) renderWebBlockInternetFields(c *ui.Context, pal theme.Palette) {
	ui.Column(c).FillWidth().Gap(theme.Space6).Children(func() {
		ui.Text(c, theme.Tr("网址", "URL")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
		in := ui.TextInput(c.Key("web-block-url"), &m.webBlockURL).
			Placeholder("https://example.com").PlaceholderColor(pal.Placeholder).
			Label(theme.Tr("网址", "URL")).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
			Height(theme.HeightControl).Radius(theme.RadiusMD).
			Background(pal.Shell).Border(1, pal.Hairline)
		internalui.Probe(in, "web-block-url")
		if in.Changed() || in.Submitted() {
			m.webBlockErr = ""
		}
	})
	ui.Column(c).FillWidth().Gap(theme.Space6).Children(func() {
		ui.Text(c, theme.Tr("网页块名称", "Block name")).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).SingleLine()
		nameIn := ui.TextInput(c.Key("web-block-name"), &m.webBlockName).
			Placeholder(theme.Tr("可选，显示在块顶部", "Optional, shown on the block")).PlaceholderColor(pal.Placeholder).
			Label(theme.Tr("网页块名称", "Block name")).
			FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).
			Height(theme.HeightControl).Radius(theme.RadiusMD).
			Background(pal.Shell).Border(1, pal.Hairline)
		internalui.Probe(nameIn, "web-block-name")
	})
	internalui.SettingsRow(c, theme.Tr("允许网页自己跳去外站", "Let the page jump to other sites"), func() {
		links := m.webBlockLinks
		if internalui.Switch(c, "web-block-links", theme.Tr("允许网页自己跳去外站", "Let the page jump to other sites"), &links) {
			m.webBlockLinks = links
		}
	})
}

func (m *Manager) submitWebBlock() {
	var result WebBlockResult
	switch m.webBlockKind {
	case WebBlockLocalFile:
		path := strings.TrimSpace(m.webBlockPath)
		if path == "" {
			m.webBlockErr = theme.Tr("先选一个 HTML 文件", "Choose an HTML file first")
			return
		}
		result.Kind = WebBlockLocalFile
		result.Path = path
	case WebBlockLocalSite:
		host := strings.TrimSpace(m.webBlockHost)
		host = strings.TrimPrefix(host, "http://")
		host = strings.TrimPrefix(host, "https://")
		host = strings.TrimRight(host, "/")
		if host == "" {
			m.webBlockErr = theme.Tr("填一个地址，比如 127.0.0.1:3000", "Enter an address such as 127.0.0.1:3000")
			return
		}
		result.Kind = WebBlockLocalSite
		result.Host = host
		result.URL = "http://" + host
	default:
		url := strings.TrimSpace(m.webBlockURL)
		if url == "" {
			m.webBlockErr = theme.Tr("填一个网址", "Enter a URL")
			return
		}
		result.Kind = WebBlockInternet
		result.URL = url
		result.Name = strings.TrimSpace(m.webBlockName)
		result.Links = m.webBlockLinks
	}
	result.Height = m.webBlockHeight
	if m.webBlockSubmit != nil {
		m.webBlockSubmit(result)
	}
	m.CloseWebBlockPicker()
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
