package modals

import (
	"path/filepath"
	"sort"
	"strings"

	"block/internal/fuzzy"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	quickOpenWidth        float32 = 560
	quickOpenHeaderHeight float32 = 60
	quickOpenRowHeight    float32 = 48
	quickOpenVisibleRows          = 6
)

type quickOpenFile struct {
	path, name, folder string
	recent, score      int
}

type quickOpenState struct {
	open                        bool
	query, lastQuery, root, err string
	files, matches              []quickOpenFile
	selected                    int
	reveal                      bool
	scroll                      ui.ScrollState
	input                       ui.Handle
	refresh                     func()
}

// OpenQuickOpen uses the workspace's existing file tree; it never reads file contents.
func (m *Manager) OpenQuickOpen(root string, entries []model.FileEntry, recent []string, refresh func()) {
	if m.quickOpen.open {
		m.quickOpen.input.SelectAll()
		m.requestRedraw()
		return
	}
	m.CloseSearch()
	q := &m.quickOpen
	*q = quickOpenState{open: true, root: root, refresh: refresh}
	m.UpdateQuickOpen(root, entries, recent)
	m.requestRedraw()
}

// UpdateQuickOpen refreshes candidates without losing the query or surviving selection.
func (m *Manager) UpdateQuickOpen(root string, entries []model.FileEntry, recent []string) {
	q := &m.quickOpen
	if !q.open {
		return
	}
	if root != q.root {
		m.CloseQuickOpen()
		return
	}
	selectedPath := ""
	if q.selected >= 0 && q.selected < len(q.matches) {
		selectedPath = q.matches[q.selected].path
	}
	oldIndex, oldY, oldError := q.selected, q.scroll.Y, q.err
	q.files = q.files[:0]
	ranks := make(map[string]int, len(recent))
	for i, path := range recent {
		ranks[filepath.Clean(path)] = i + 1
	}
	for _, entry := range entries {
		if entry.IsDir {
			continue
		}
		rel, err := filepath.Rel(root, entry.Path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		folder := filepath.Dir(rel)
		if folder == "." {
			folder = filepath.Base(root)
		}
		q.files = append(q.files, quickOpenFile{path: entry.Path, name: filepath.Base(entry.Path), folder: filepath.ToSlash(folder), recent: ranks[filepath.Clean(entry.Path)]})
	}
	q.filter()
	q.err = oldError
	q.scroll.Y = oldY
	q.selected = max(0, min(oldIndex, len(q.matches)-1))
	for i, file := range q.matches {
		if file.path == selectedPath {
			q.selected = i
			break
		}
	}
	q.reveal = selectedPath != "" && (q.selected >= len(q.matches) || q.matches[q.selected].path != selectedPath || q.selected != oldIndex)
}

func (m *Manager) IsQuickOpen() bool { return m.quickOpen.open }
func (m *Manager) CloseQuickOpen() {
	if !m.quickOpen.open {
		return
	}
	m.quickOpen.open = false
	m.quickOpen.refresh = nil
	m.requestRedraw()
}

func (q *quickOpenState) filter() {
	q.matches = q.matches[:0]
	query := strings.TrimSpace(q.query)
	for _, file := range q.files {
		if query == "" {
			if file.recent > 0 {
				q.matches = append(q.matches, file)
			}
		} else if score, ok := fuzzy.ScoreFields(query, file.name); ok {
			file.score = score
			q.matches = append(q.matches, file)
		}
	}
	sort.SliceStable(q.matches, func(i, j int) bool {
		a, b := q.matches[i], q.matches[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.recent != b.recent {
			if a.recent == 0 {
				return false
			}
			if b.recent == 0 {
				return true
			}
			return a.recent < b.recent
		}
		return a.path < b.path
	})
	q.lastQuery, q.selected, q.reveal = q.query, 0, true
	q.scroll.Y = 0
	q.err = ""
}

func (m *Manager) openQuickOpenFile(index int) {
	q := &m.quickOpen
	if !q.open {
		return
	}
	// A key event can arrive before the next render has applied the input change.
	if q.query != q.lastQuery {
		q.filter()
		index = q.selected
	}
	if index < 0 || index >= len(q.matches) || m.host == nil {
		return
	}
	q.err = ""
	if err := m.host.OpenNote(q.matches[index].path, 0); err != nil {
		q.err = theme.Tr("无法打开文件，请检查文件是否仍然存在", "Unable to open this file. Check that it still exists.")
		m.requestRedraw()
		return
	}
	m.CloseQuickOpen()
}

func (m *Manager) renderQuickOpen(c *ui.Context) {
	bui.WithMenuScale(1, func() {
		q := &m.quickOpen
		if q.refresh != nil {
			q.refresh()
		}
		if !q.open {
			return
		}
		if q.query != q.lastQuery {
			q.filter()
		}
		pal := theme.Ocean()
		vpW, vpH := bui.MenuViewport(c)
		width := min(quickOpenWidth, max(vpW-theme.Space16*2, 1))
		top := min(float32(100), vpH/5)
		labelH := theme.LineSmall + theme.Space16
		listH := min(bui.MenuListHeight(max(1, min(len(q.matches), quickOpenVisibleRows)), quickOpenRowHeight), max(vpH-top-quickOpenHeaderHeight-labelH-theme.Space24, quickOpenRowHeight))
		height := quickOpenHeaderHeight + labelH + listH + theme.Space8
		bui.FloatingMenuPanel(c, bui.FloatingMenuPanelOptions{
			ID: "quick-open", Spec: bui.PlaceAtPoint((vpW-width)/2, top).WithGap(0), Width: width, EstHeight: height, MaxHeightCap: height,
			NoPadding: true, Role: ui.RoleDialog, OnClose: m.CloseQuickOpen,
		}, func(panel ui.Element, layout bui.FloatingMenuLayout) {
			panel.Label(theme.Tr("快速打开", "Quick Open")).Modal().TabStop(false).FocusRing(false).Clip()
			move := func(delta int) {
				if q.query != q.lastQuery {
					q.filter()
				}
				if len(q.matches) == 0 {
					return
				}
				if q.selected < 0 {
					if delta > 0 {
						q.selected = 0
					} else {
						q.selected = len(q.matches) - 1
					}
				} else {
					q.selected = (q.selected + delta + len(q.matches)) % len(q.matches)
				}
				q.reveal = true
				q.err = ""
				m.requestRedraw()
			}
			var input ui.Element
			panel.Children(func() {
				ui.Row(c.Key("quick-open-header")).FillWidth().Height(quickOpenHeaderHeight).Shrink(0).PaddingX(theme.Space16).Gap(theme.Space10).AlignItems(ui.Center).Children(func() {
					icons.Draw(c, icons.FindSearch, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
					well, in := bui.InputWell(c, "quick-open-input-well", 0, 0, func() ui.Element {
						return ui.TextInputBase(c.Key("quick-open-input"), &q.query).Label(theme.Tr("快速打开", "Quick Open")).Placeholder(theme.Tr("输入文件名…", "Type a filename…")).PlaceholderColor(pal.Placeholder).FontSize(theme.FontEditor).FixedLineHeight(theme.LineTitle).TextColor(pal.Text).CaretColor(pal.Accent).Bind(&q.input).AutoFocus()
					})
					well.Grow(1).MinWidth(0).Height(theme.HeightControl)
					input = in
					bui.InputEditMenu(in)
					bui.Probe(in, "quick-open-input")
					composing := in.Composing()
					in.OnTextKey(func(k ui.TextKey) bool {
						if composing {
							return false
						}
						switch {
						case k.Mods == 0 && k.Key == ui.KeyDown:
							move(1)
							return true
						case k.Mods == 0 && k.Key == ui.KeyUp:
							move(-1)
							return true
						case k.Mods == 0 && k.Key == ui.KeyEnter:
							m.openQuickOpenFile(q.selected)
							return true
						case k.Mods == 0 && k.Key == ui.KeyEscape:
							m.CloseQuickOpen()
							return true
						case k.Mods == ui.Cmd && k.Key == ui.KeyW:
							m.CloseQuickOpen()
							return true
						}
						return bui.TakeHostChord(k)
					})
					if in.Changed() || q.query != q.lastQuery {
						q.filter()
					}
					if bui.IconButton(c, icons.Close, bui.IconButtonOptions{ID: "quick-open-close", Label: theme.Tr("关闭", "Close")}).Clicked() {
						m.CloseQuickOpen()
					}
				})
				bui.MenuDivider(c, pal.MenuSeparator, 0)
				label := theme.Tr("最近打开", "Recently Opened")
				if strings.TrimSpace(q.query) != "" {
					label = theme.Tr("匹配文件", "Matching Files")
				}
				labelColor := pal.TextSecondary
				if q.err != "" {
					label, labelColor = q.err, pal.Danger
				}
				ui.Row(c).FillWidth().Height(labelH).PaddingX(theme.Space16).AlignItems(ui.Center).Children(func() {
					ui.Text(c, label).FontSize(theme.FontSmall).TextColor(labelColor).SingleLine().Ellipsis("…")
				})
				empty := theme.Tr("还没有最近打开的文件", "No recently opened files")
				if q.query != "" {
					empty = theme.Tr("没有找到匹配的文件", "No matching files")
				}
				if q.root == "" {
					empty = theme.Tr("请先打开一个工作区", "Open a workspace first")
				}
				count := len(q.matches)
				ui.Column(c).FillWidth().Padding(0, theme.Space8, theme.Space8, theme.Space8).Children(func() {
					bui.VirtualMenuList(c, bui.VirtualMenuListOptions{ID: "quick-open-list", Scroll: &q.scroll, Count: count, RowHeight: quickOpenRowHeight, Height: listH, Cursor: q.selected, RevealCursor: &q.reveal, EmptyText: empty, Row: func(i int) {
						file := q.matches[i]
						row := ui.ButtonBase(c.Key("quick-open-file:" + file.path)).FillWidth().Height(quickOpenRowHeight).PaddingX(theme.Space10).Gap(theme.Space10).AlignItems(ui.Center).Radius(theme.RadiusSM).Label(file.name + " " + file.folder)
						row.HandleInput(func(ev ui.InputEvent) bool {
							if ev.Kind == ui.InputPointerMove && q.selected != i {
								q.selected, q.reveal, q.err = i, false, ""
								m.requestRedraw()
							}
							return false
						})
						bui.ListRowSurface(row, q.selected == i, false)
						row.Children(func() {
							icons.Draw(c, icons.Note, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
							ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
								bui.HighlightedText(c, file.name, fuzzy.HighlightRanges(file.name, q.query), theme.FontBody, theme.WeightRegular, pal.Text, pal.SearchHighlight).SingleLine().Ellipsis("…")
								ui.Text(c, file.folder).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary).SingleLine().Ellipsis("…")
							})
						})
						bui.Probe(row, "quick-open-file:"+file.path)
						if row.Clicked() {
							m.openQuickOpenFile(i)
						}
					}})
				})
			})
			if input.Valid() && !input.Composing() {
				if panel.OverlayShortcut(0, ui.KeyDown) {
					move(1)
				}
				if panel.OverlayShortcut(0, ui.KeyUp) {
					move(-1)
				}
				if panel.OverlayShortcut(0, ui.KeyEnter) {
					m.openQuickOpenFile(q.selected)
				}
			}
			if panel.OverlayShortcut(ui.Cmd, ui.KeyW) || (!theme.IsMacOS() && panel.OverlayShortcut(ui.Ctrl, ui.KeyF4)) {
				m.CloseQuickOpen()
			}
		})
	})
}
