package app

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	movePickerWidth     float32 = 280
	movePickerMaxHeight float32 = 468
	movePickerIndent    float32 = 14 // per nesting level
	movePickerChevron   float32 = 16 // chevron slot before the folder icon
	movePickerHeaderH   float32 = 24
	movePickerRecentMax         = 3
)

type moveRowKind int

const (
	moveRowItem moveRowKind = iota
	moveRowSeparator
	moveRowHeader
)

// moveRow is one line of the "Move to…" picker.
type moveRow struct {
	kind    moveRowKind
	spec    blockui.MenuItemSpec
	header  string
	path    string
	depth   int
	tree    bool // part of the folder tree: gets the chevron slot and guides
	hasKids bool
	open    bool
	parent  int // index of the parent tree row, -1 at top level
}

func (r moveRow) selectable() bool {
	return r.kind == moveRowItem && !r.spec.Disabled && r.spec.OnClick != nil
}

// noteRecentMove remembers dst as the latest move destination.
func (s *SidebarUIState) noteRecentMove(dst string) {
	dst = filepath.Clean(dst)
	out := []string{dst}
	for _, d := range s.RecentMoveDirs {
		if d != dst && len(out) < movePickerRecentMax*2 {
			out = append(out, d)
		}
	}
	s.RecentMoveDirs = out
	s.notifyUIStateChanged()
}

// seedMovePicker resets the picker for a fresh open: empty search, and only
// the folders leading to the moved item expanded.
func seedMovePicker(s *SidebarUIState, active string, roots []string) {
	s.moveSeeded = true
	s.MoveQuery = ""
	s.MoveExpanded = make(map[string]bool)
	if active == "" || len(roots) == 0 {
		return
	}
	for dir := filepath.Dir(filepath.Clean(roots[0])); dir != active && isStrictDescendant(dir, active); dir = filepath.Dir(dir) {
		s.MoveExpanded[dir] = true
	}
}

// movePickerRows lists the picker's rows: recents, the folder tree and other
// notebooks while the search is empty, flat name matches otherwise.
func movePickerRows(p SidebarProps, srcPaths []string) []moveRow {
	st := p.State
	roots := pruneDescendantPaths(srcPaths)
	active := ""
	if p.ActiveNotebook != "" {
		active = filepath.Clean(p.ActiveNotebook)
	}
	if !st.moveSeeded {
		seedMovePicker(st, active, roots)
	}
	icFolder := icons.Folder
	icNotebook := icons.FolderOpen

	// The folder every moved item already sits in, when they share one.
	curParent := ""
	for i, r := range roots {
		dir := filepath.Dir(filepath.Clean(r))
		if i == 0 {
			curParent = dir
		} else if dir != curParent {
			curParent = ""
			break
		}
	}
	pick := func(dst string) func() {
		return func() {
			st.noteRecentMove(dst)
			st.ClosePopups()
			sidebarMoveItems(p, roots, dst)
		}
	}
	whereHint := func(dst string) string {
		if active == "" || !isStrictDescendant(dst, active) {
			return ""
		}
		rel, err := filepath.Rel(active, filepath.Dir(dst))
		if err != nil || rel == "." {
			return ""
		}
		return strings.ReplaceAll(filepath.ToSlash(rel), "/", " / ")
	}
	isMoved := func(dir string) bool {
		for _, r := range roots {
			if filepath.Clean(r) == dir {
				return true
			}
		}
		return false
	}
	// usable: the folder is a valid destination, the current location, or leads to one.
	var usable func(e *model.FileEntry) bool
	usable = func(e *model.FileEntry) bool {
		if !e.IsDir {
			return false
		}
		dir := filepath.Clean(e.Path)
		if isMoved(dir) {
			return false
		}
		if dir == curParent || canMovePathsToDir(roots, dir) {
			return true
		}
		for i := range e.Children {
			if usable(&e.Children[i]) {
				return true
			}
		}
		return false
	}

	var notebooks []moveRow
	for _, notebook := range p.Notebooks {
		if notebook == "" {
			continue
		}
		dst := filepath.Clean(notebook)
		if dst == active || !canMovePathsToDir(roots, dst) {
			continue
		}
		notebooks = append(notebooks, moveRow{path: dst, parent: -1, spec: blockui.MenuItemSpec{
			ID:      "move-dest:" + dst,
			Label:   noteDisplayTitle(dst, true),
			Icon:    &icNotebook,
			OnClick: pick(dst),
		}})
	}

	query := strings.ToLower(strings.TrimSpace(st.MoveQuery))
	var rows []moveRow

	if query != "" {
		type hit struct {
			row    moveRow
			prefix bool
			depth  int
		}
		var hits []hit
		match := func(row moveRow, depth int) {
			label := row.spec.Label
			lower := strings.ToLower(label)
			at := strings.Index(lower, query)
			if at < 0 {
				return
			}
			if len(lower) == len(label) {
				row.spec.LabelMarks = [][2]int{{at, at + len(query)}}
			}
			hits = append(hits, hit{row: row, prefix: at == 0, depth: depth})
		}
		var walk func(items []model.FileEntry, depth int)
		walk = func(items []model.FileEntry, depth int) {
			for i := range items {
				e := &items[i]
				if !e.IsDir {
					continue
				}
				dst := filepath.Clean(e.Path)
				if isMoved(dst) {
					continue
				}
				if canMovePathsToDir(roots, dst) {
					hint := whereHint(dst)
					match(moveRow{path: dst, parent: -1, spec: blockui.MenuItemSpec{
						ID:       "move-find:" + dst,
						Label:    e.Name,
						Hint:     hint,
						HintFlex: hint != "",
						Icon:     &icFolder,
						OnClick:  pick(dst),
					}}, depth)
				}
				walk(e.Children, depth+1)
			}
		}
		walk(p.Entries, 0)
		for _, nb := range notebooks {
			match(nb, 0)
		}
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].prefix != hits[j].prefix {
				return hits[i].prefix
			}
			return hits[i].depth < hits[j].depth
		})
		for _, h := range hits {
			rows = append(rows, h.row)
		}
		if len(rows) == 0 {
			rows = append(rows, moveRow{parent: -1, spec: blockui.MenuItemSpec{
				Label:    theme.Tr("没有匹配的文件夹", "No matching folders"),
				Disabled: true,
			}})
		}
		return rows
	}

	// Recents.
	known := map[string]string{}
	var index func(items []model.FileEntry)
	index = func(items []model.FileEntry) {
		for i := range items {
			if items[i].IsDir {
				known[filepath.Clean(items[i].Path)] = items[i].Name
				index(items[i].Children)
			}
		}
	}
	index(p.Entries)
	recents := 0
	for _, dst := range st.RecentMoveDirs {
		if recents >= movePickerRecentMax || !canMovePathsToDir(roots, dst) {
			continue
		}
		label, ok := known[dst]
		icon := &icFolder
		if !ok {
			for _, nb := range p.Notebooks {
				if nb != "" && filepath.Clean(nb) == dst {
					label, ok, icon = noteDisplayTitle(dst, true), true, &icNotebook
					break
				}
			}
		}
		if !ok {
			continue
		}
		if recents == 0 {
			rows = append(rows, moveRow{kind: moveRowHeader, parent: -1, header: theme.Tr("最近移动到", "Recent")})
		}
		hint := whereHint(dst)
		rows = append(rows, moveRow{path: dst, parent: -1, spec: blockui.MenuItemSpec{
			ID:       "move-recent:" + dst,
			Label:    label,
			Hint:     hint,
			HintFlex: hint != "",
			Icon:     icon,
			OnClick:  pick(dst),
		}})
		recents++
	}
	divide := func() {
		if len(rows) > 0 {
			rows = append(rows, moveRow{kind: moveRowSeparator, parent: -1, spec: blockui.MenuItemSpec{Separator: true}})
		}
	}

	// Folder tree of the active notebook.
	currentHint := theme.Tr("当前位置", "Current")
	treeStart := len(rows)
	if active != "" && (curParent == active || canMovePathsToDir(roots, active)) {
		spec := blockui.MenuItemSpec{
			ID:     "move-dest-root:" + active,
			Label:  theme.Tr("根目录", "Notebook Root"),
			Icon:   &icNotebook,
			Indent: movePickerChevron,
		}
		if canMovePathsToDir(roots, active) {
			spec.OnClick = pick(active)
		} else {
			spec.Disabled, spec.Hint = true, currentHint
		}
		rows = append(rows, moveRow{path: active, tree: true, parent: -1, spec: spec})
	}
	var walk func(items []model.FileEntry, depth, parent int)
	walk = func(items []model.FileEntry, depth, parent int) {
		for i := range items {
			e := &items[i]
			if !usable(e) {
				continue
			}
			dst := filepath.Clean(e.Path)
			hasKids := false
			for k := range e.Children {
				if usable(&e.Children[k]) {
					hasKids = true
					break
				}
			}
			spec := blockui.MenuItemSpec{
				ID:     "move-dest-dir:" + dst,
				Label:  e.Name,
				Icon:   &icFolder,
				Indent: movePickerChevron + float32(depth)*movePickerIndent,
			}
			if canMovePathsToDir(roots, dst) {
				spec.OnClick = pick(dst)
			} else {
				spec.Disabled = true
				if dst == curParent {
					spec.Hint = currentHint
				}
			}
			open := hasKids && st.MoveExpanded[dst]
			rows = append(rows, moveRow{path: dst, depth: depth, tree: true, hasKids: hasKids, open: open, parent: parent, spec: spec})
			if open {
				walk(e.Children, depth+1, len(rows)-1)
			}
		}
	}
	walk(p.Entries, 0, -1)
	if treeStart > 0 && len(rows) > treeStart {
		rows = append(rows[:treeStart], append([]moveRow{{kind: moveRowSeparator, parent: -1, spec: blockui.MenuItemSpec{Separator: true}}}, rows[treeStart:]...)...)
		for i := treeStart + 1; i < len(rows); i++ {
			if rows[i].parent >= treeStart {
				rows[i].parent++
			}
		}
	}

	// Other notebooks.
	if len(notebooks) > 0 {
		divide()
		rows = append(rows, notebooks...)
	}
	if len(rows) == 0 {
		rows = append(rows, moveRow{parent: -1, spec: blockui.MenuItemSpec{
			Label:    theme.Tr("没有可移动的目标位置", "No available destinations"),
			Disabled: true,
		}})
	}
	return rows
}

// renderMovePicker draws the cascading "Move to…" panel beside rowRect: a
// search field over a collapsible folder tree. It returns the panel surface.
func renderMovePicker(c *ui.Context, p SidebarProps, srcPaths []string, rowRect ui.Rect, menuW, vpW, vpH float32) ui.Element {
	st := p.State
	pal := theme.Ocean()
	rows := movePickerRows(p, srcPaths)
	searching := strings.TrimSpace(st.MoveQuery) != ""

	if st.MoveCursor >= len(rows) || (st.MoveCursor >= 0 && !rows[st.MoveCursor].selectable()) {
		st.MoveCursor = -1
	}
	first := -1
	for i := range rows {
		if rows[i].selectable() {
			first = i
			break
		}
	}
	step := func(dir int) {
		n := len(rows)
		cur := st.MoveCursor
		if cur < 0 && dir < 0 {
			cur = n
		}
		for range rows {
			cur = (cur + dir + n) % n
			if rows[cur].selectable() {
				st.MoveCursor = cur
				return
			}
		}
	}
	closePicker := func() {
		st.MoveSubmenuOpen = false
		st.MoveHoverHold = true
		st.MoveCursor = -1
	}
	onKey := func(k ui.TextKey) bool {
		cur := st.MoveCursor
		switch k.Key {
		case ui.KeyDown:
			step(1)
			return true
		case ui.KeyUp:
			step(-1)
			return true
		case ui.KeyEnter:
			if cur < 0 && searching {
				cur = first
			}
			if cur >= 0 && cur < len(rows) && rows[cur].selectable() {
				rows[cur].spec.OnClick()
			}
			return true
		case ui.KeyRight:
			if searching || cur < 0 {
				return searching
			}
			if r := rows[cur]; r.tree && r.hasKids {
				if !r.open {
					st.MoveExpanded[r.path] = true
				} else {
					step(1)
				}
			}
			return true
		case ui.KeyLeft:
			if searching {
				return false
			}
			if cur >= 0 {
				if r := rows[cur]; r.tree && r.open {
					st.MoveExpanded[r.path] = false
					return true
				} else if r.tree && r.parent >= 0 && rows[r.parent].selectable() {
					st.MoveCursor = r.parent
					return true
				}
			}
			closePicker()
			return true
		}
		return false
	}

	specs := make([]blockui.MenuItemSpec, 0, len(rows))
	headers := 0
	for _, r := range rows {
		if r.kind == moveRowHeader {
			headers++
		} else {
			specs = append(specs, r.spec)
		}
	}
	gap := blockui.MenuPx(theme.MenuGap)
	searchH := blockui.MenuPx(theme.GlassMenuItemHeight)
	headerH := blockui.MenuPx(movePickerHeaderH)
	sepMargin := blockui.MenuPx(theme.MenuSeparatorMarginY)
	topH := searchH + 1 + 2*sepMargin
	estH := blockui.EstimateMenuHeight(specs) + topH + float32(headers)*(headerH+gap)

	panelW := min(max(menuW, blockui.MenuPx(movePickerWidth)), max(vpW-16, 1))
	spec := blockui.PlaceBelow(rowRect).WithAlignX(blockui.CascadeRightDefault())

	var card ui.Element
	blockui.FloatingMenuPanel(c, blockui.FloatingMenuPanelOptions{
		ID:           "tree-move-pop",
		Spec:         spec,
		Width:        panelW,
		EstHeight:    estH,
		MaxHeightCap: blockui.MenuPx(movePickerMaxHeight),
		Inline:       true,
		DisableEsc:   true,
	}, func(panel ui.Element, layout blockui.FloatingMenuLayout) {
		card = panel
		blockui.ObserveMenuPointer(c, panel, &st.MoveCursor)

		panel.Children(func() {
			var in ui.Element
			ui.Row(c).FillWidth().MinWidth(0).Height(searchH).Shrink(0).PaddingX(blockui.MenuPx(theme.Space10)).Gap(blockui.MenuPx(theme.Space8)).
				AlignItems(ui.Center).Children(func() {
				icons.Draw(c, icons.FindSearch, blockui.MenuPx(theme.IconRow), pal.DuoIconColors(pal.TextSecondary))
				in = ui.TextInputBase(c.Key("tree-move-search"), &st.MoveQuery).
					Grow(1).MinWidth(0).FillHeight().Padding(0).Background(ui.Transparent).BorderWidth(0).FocusRing(false).
					FontSize(blockui.MenuPx(theme.FontBody)).FixedLineHeight(blockui.MenuPx(theme.LineBody)).
					TextColor(pal.Text).CaretColor(pal.Accent).
					Placeholder(theme.Tr("搜索文件夹", "Search folders")).PlaceholderColor(pal.Placeholder).AutoFocus()
				blockui.InputEditMenu(in)
				blockui.Probe(in, "tree-move-search")
				if in.Changed() {
					st.MoveCursor = -1
					if strings.TrimSpace(st.MoveQuery) != "" {
						st.MoveCursor = first
					}
				}
				in.OnTextKey(blockui.WithHostChords(onKey))
			})
			blockui.MenuDivider(c, pal.MenuSeparator, sepMargin)

			blockui.Scroll(c).FillWidth().MaxHeight(max(layout.InnerMaxHeight-topH, 1)).Children(func() {
				ui.Column(c).FillWidth().Gap(gap).Children(func() {
					for i, r := range rows {
						switch r.kind {
						case moveRowHeader:
							ui.Row(c.Key("move-head-" + strconv.Itoa(i))).FillWidth().Height(headerH).Shrink(0).
								PaddingX(blockui.MenuPx(theme.Space10)).AlignItems(ui.Center).Children(func() {
								ui.Text(c, r.header).FontSize(blockui.MenuPx(theme.FontSmall)).FixedLineHeight(blockui.MenuPx(theme.LineSmall)).
									TextColor(pal.TextSecondary).SingleLine()
							})
							continue
						case moveRowSeparator:
							blockui.MenuRow(c, r.spec, false)
							continue
						}
						item := r.spec
						item.HoverScope = "sidebar-ctx-move"
						item.SuppressHover = st.MoveCursor >= 0
						highlighted := i == st.MoveCursor
						if !r.tree {
							blockui.MenuRow(c, item, highlighted)
							continue
						}
						ui.Column(c.Key("move-tree:" + r.path)).FillWidth().Children(func() {
							for d := 0; d < r.depth; d++ {
								x := theme.Space6 + float32(d)*movePickerIndent + movePickerChevron/2
								ui.Box(c.Key("guide-" + strconv.Itoa(d))).Absolute().Left(blockui.MenuPx(x)).Top(-gap).Bottom(0).Width(1).
									Background(pal.MenuSeparator).IgnoreInput(true)
							}
							chevHovered := false
							if r.hasKids {
								tip := theme.Tr("展开", "Expand")
								glyph := icons.ChevronRight
								if r.open {
									tip, glyph = theme.Tr("收起", "Collapse"), icons.ChevronDown
								}
								chev := ui.ButtonBase(c.Key("chev")).Absolute().
									Left(blockui.MenuPx(theme.Space6 + float32(r.depth)*movePickerIndent)).Top(0).Bottom(0).
									Width(blockui.MenuPx(movePickerChevron)).ZIndex(1).
									AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Label(tip + " " + r.spec.Label)
								chevHovered = chev.Hovered()
								chevColor := pal.MenuMuted
								if chevHovered {
									chevColor = pal.Text
								}
								chev.Children(func() {
									icons.Draw(c, glyph, blockui.MenuPx(theme.IconMicro), pal.MinimalIconColors(chevColor))
								})
								if chev.Clicked() {
									st.MoveExpanded[r.path] = !r.open
									in.Focus()
								}
							}
							blockui.MenuRow(c, item, highlighted || (chevHovered && !item.Disabled))
						})
					}
				})
			})
		})
	})
	return card
}
