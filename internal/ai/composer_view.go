package ai

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"block/internal/fuzzy"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"

	"github.com/egoist/mygo/ui"
)

func activePickerToken(text string, composing bool, dismissed bool) (string, bool) {
	if composing || dismissed {
		return "", false
	}
	idx := strings.LastIndexAny(text, " \t\n\r")
	tok := text
	if idx >= 0 {
		tok = text[idx+1:]
	}
	if strings.HasPrefix(tok, "@") || strings.HasPrefix(tok, "/") {
		return tok, true
	}
	return "", false
}

type pickerItemsCache struct {
	valid       bool
	token       string
	folder      string
	rawRoot     string
	rawNotePath string
	pickerRoot  string
	backend     model.BackendKind
	foldersHash uint64
	foldersLen  int
	pagesHash   uint64
	pagesLen    int
	skillsHash  uint64
	skillsLen   int
	cmdsHash    uint64
	cmdsLen     int
	refsHash    uint64
	refsLen     int
	localeEn    bool
	items       []pickItem
}

const (
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

func hashString64(h uint64, s string) uint64 {
	for i := range len(s) {
		h ^= uint64(s[i])
		h *= fnvPrime64
	}
	h ^= 0xff
	h *= fnvPrime64
	return h
}

func hashStringSlice64(xs []string) uint64 {
	h := fnvOffset64
	for _, s := range xs {
		h = hashString64(h, s)
	}
	return h
}

func hashSkillSlice64(xs []model.SkillSpec) uint64 {
	h := fnvOffset64
	for i := range xs {
		h = hashString64(h, xs[i].Name)
		h = hashString64(h, xs[i].Description)
	}
	return h
}

func hashModelOptions64(xs []ModelOption) uint64 {
	h := fnvOffset64
	for i := range xs {
		h = hashString64(h, xs[i].Value)
		h = hashString64(h, xs[i].Label)
		h = hashString64(h, xs[i].Group)
	}
	return h
}

func (c *Controller) pickerItemsLocked(token string) []pickItem {
	rawRoot := c.activeRootLocked()
	if strings.HasPrefix(token, "@") && !c.pickerInjected && c.pickerRoot != "" && rawRoot != "" && filepath.Clean(c.pickerRoot) != filepath.Clean(rawRoot) {
		return nil
	}
	rawNotePath := ""
	if c.host != nil {
		rawNotePath = c.host.ActiveNotePath()
	}
	selected := c.selectedBackendLocked()
	foldersHash := hashStringSlice64(c.pickerFolders)
	pagesHash := hashStringSlice64(c.pickerPages)
	skillsHash := hashSkillSlice64(c.pickerSkills)
	cmdsHash, cmdsLen := c.backendCommandsHashLocked(selected)
	refsHash := hashStringSlice64(c.draftRefs)
	localeEn := theme.IsEn()

	if c.pickerCache.valid &&
		c.pickerCache.token == token &&
		c.pickerCache.folder == c.pickerFolder &&
		c.pickerCache.rawRoot == rawRoot &&
		c.pickerCache.rawNotePath == rawNotePath &&
		c.pickerCache.pickerRoot == c.pickerRoot &&
		c.pickerCache.backend == selected &&
		c.pickerCache.foldersLen == len(c.pickerFolders) &&
		c.pickerCache.foldersHash == foldersHash &&
		c.pickerCache.pagesLen == len(c.pickerPages) &&
		c.pickerCache.pagesHash == pagesHash &&
		c.pickerCache.skillsLen == len(c.pickerSkills) &&
		c.pickerCache.skillsHash == skillsHash &&
		c.pickerCache.cmdsLen == cmdsLen &&
		c.pickerCache.cmdsHash == cmdsHash &&
		c.pickerCache.refsLen == len(c.draftRefs) &&
		c.pickerCache.refsHash == refsHash &&
		c.pickerCache.localeEn == localeEn {
		return c.pickerCache.items
	}

	currentPage := c.activePageLocked(rawRoot)
	items := c.computePickerItemsLocked(token, currentPage)
	c.pickerCache = pickerItemsCache{
		valid:       true,
		token:       token,
		folder:      c.pickerFolder,
		rawRoot:     rawRoot,
		rawNotePath: rawNotePath,
		pickerRoot:  c.pickerRoot,
		backend:     selected,
		foldersHash: foldersHash,
		foldersLen:  len(c.pickerFolders),
		pagesHash:   pagesHash,
		pagesLen:    len(c.pickerPages),
		skillsHash:  skillsHash,
		skillsLen:   len(c.pickerSkills),
		cmdsHash:    cmdsHash,
		cmdsLen:     cmdsLen,
		refsHash:    refsHash,
		refsLen:     len(c.draftRefs),
		localeEn:    localeEn,
		items:       items,
	}
	return items
}

func (c *Controller) computePickerItemsLocked(token, currentPage string) []pickItem {
	type scoredPickItem struct {
		item  pickItem
		score int
	}
	if strings.HasPrefix(token, "@") {
		q := strings.TrimSpace(strings.TrimPrefix(token, "@"))
		folder := c.pickerFolder
		if q == "" {
			var items []pickItem
			if folder != "" {
				parent := pathDirSlash(folder)
				items = append(items, pickItem{
					kind:  pickFolder,
					value: parent,
					label: theme.Tr("返回上级", "Parent folder"),
					root:  c.pickerRoot,
				})
			}
			for _, f := range c.pickerFolders {
				if pathDirSlash(f) == folder {
					items = append(items, pickItem{kind: pickFolder, value: f, label: pathBaseSlash(f), root: c.pickerRoot})
				}
			}
			refSet := make(map[string]bool, len(c.draftRefs))
			for _, r := range c.draftRefs {
				refSet[referencePageID(c.pickerRoot, r)] = true
			}
			if currentPage != "" && !refSet[currentPage] && pathDirSlash(currentPage) == folder {
				items = append(items, pickItem{
					kind:  pickPage,
					value: currentPage,
					label: pathBaseSlash(currentPage),
					hint:  theme.Tr("当前文件", "Current file"),
					root:  c.pickerRoot,
				})
			}
			for _, p := range c.pickerPages {
				if p == currentPage || refSet[p] {
					continue
				}
				if pathDirSlash(p) == folder {
					items = append(items, pickItem{kind: pickPage, value: p, label: pathBaseSlash(p), root: c.pickerRoot})
				}
			}
			return items
		}

		var scored []scoredPickItem
		for _, f := range c.pickerFolders {
			if sc, ok := fuzzy.ScoreFields(q, pathBaseSlash(f), f); ok {
				scored = append(scored, scoredPickItem{
					item:  pickItem{kind: pickFolder, value: f, label: f, root: c.pickerRoot},
					score: sc,
				})
			}
		}
		refSet := make(map[string]bool, len(c.draftRefs))
		for _, r := range c.draftRefs {
			refSet[referencePageID(c.pickerRoot, r)] = true
		}
		if currentPage != "" && !refSet[currentPage] {
			if sc, ok := fuzzy.ScoreFields(q, pathBaseSlash(currentPage), currentPage); ok {
				scored = append(scored, scoredPickItem{
					item: pickItem{
						kind:  pickPage,
						value: currentPage,
						label: currentPage,
						hint:  theme.Tr("当前文件", "Current file"),
						root:  c.pickerRoot,
					},
					score: sc + 50,
				})
			}
		}
		for _, p := range c.pickerPages {
			if p == currentPage || refSet[p] {
				continue
			}
			if sc, ok := fuzzy.ScoreFields(q, pathBaseSlash(p), p); ok {
				scored = append(scored, scoredPickItem{
					item:  pickItem{kind: pickPage, value: p, label: p, root: c.pickerRoot},
					score: sc,
				})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		items := make([]pickItem, len(scored))
		for i, s := range scored {
			items[i] = s.item
		}
		return items
	}

	if strings.HasPrefix(token, "/") {
		q := strings.TrimSpace(strings.TrimPrefix(token, "/"))
		createPluginLabel := theme.Tr("/创建插件", "/create-plugin")
		newLabel := theme.Tr("/新会话", "/new")
		all := []pickItem{
			{
				kind:  pickCreatePlugin,
				value: "create-plugin",
				label: createPluginLabel,
				hint:  theme.Tr("用 AI 生成并安装插件", "Build & install a plugin with AI"),
			},
			{
				kind:  pickNewConv,
				value: "",
				label: newLabel,
				hint:  theme.Tr("开启空白对话", "Start a new chat"),
			},
		}
		existingLower := map[string]bool{
			"create-plugin": true,
			"new":           true,
		}
		for _, sk := range c.pickerSkills {
			existingLower[strings.ToLower(strings.TrimSpace(sk.Name))] = true
			all = append(all, pickItem{
				kind:  pickSkill,
				value: sk.Name,
				label: "/" + sk.Name,
				hint:  sk.Description,
			})
		}
		all = append(all, c.pickerBackendCommandItemsLocked(c.selectedBackendLocked(), existingLower)...)
		if q == "" {
			return all
		}
		var scored []scoredPickItem
		for _, it := range all {
			var primary []string
			var secondary []string
			switch it.kind {
			case pickCreatePlugin:
				primary = []string{"plugin", "create-plugin", "create", "创建插件", "插件", it.label}
				secondary = []string{it.hint, "用 AI 生成并安装插件", "Build & install a plugin with AI"}
			case pickNewConv:
				primary = []string{"new", "新会话", it.label}
				secondary = []string{it.hint, "开启空白对话", "Start a new chat"}
			case pickBackendCommand:
				primary = make([]string, 0, 2+len(it.aliases))
				primary = append(primary, it.value, it.label)
				primary = append(primary, it.aliases...)
				secondary = []string{it.hint, it.inputHint}
			default:
				primary = []string{it.value, it.label}
				secondary = []string{it.hint}
			}
			if sc, ok := fuzzy.Score(q, primary, secondary, false); ok {
				scored = append(scored, scoredPickItem{item: it, score: sc})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		out := make([]pickItem, len(scored))
		for i, s := range scored {
			out[i] = s.item
		}
		return out
	}
	return nil
}

func (c *Controller) applyPickerChoiceLocked(it pickItem, token string) (newDraft string, handled bool) {
	if !strings.HasSuffix(c.draftText, token) {
		return c.draftText, false
	}
	rest := c.draftText[:len(c.draftText)-len(token)]
	switch it.kind {
	case pickFolder:
		rawRoot := c.activeRootLocked()
		if it.root != "" && rawRoot != "" && filepath.Clean(it.root) != filepath.Clean(rawRoot) {
			return c.draftText, false
		}
		if it.value != "" {
			if !c.pickerInjected && c.pickerRoot != "" && rawRoot != "" && filepath.Clean(c.pickerRoot) != filepath.Clean(rawRoot) {
				return c.draftText, false
			}
			if !containsString(c.pickerFolders, it.value) {
				return c.draftText, false
			}
		}
		c.pickerFolder = it.value
		c.pickIndex = 0
		c.draftText = rest + "@"
		c.composerSelectEnd = true
		c.persistActiveDraftLocked()
		return c.draftText, true
	case pickPage:
		rawRoot := c.activeRootLocked()
		if it.root != "" && rawRoot != "" && filepath.Clean(it.root) != filepath.Clean(rawRoot) {
			return c.draftText, false
		}
		root, err := AuthorizedNotebookRoot(c.host, rawRoot)
		filename, nameErr := noteFilename(it.value)
		if err != nil || nameErr != nil {
			return c.draftText, false
		}
		if c.pickerRoot != "" {
			cached, err := canonicalNotebook(c.pickerRoot)
			if err != nil || cached != root {
				return c.draftText, false
			}
		}
		ref := filepath.Join(root, filename)
		if !c.pickerInjected {
			info, statErr := os.Stat(ref)
			if statErr != nil || info.IsDir() {
				return c.draftText, false
			}
		}
		if !containsString(c.draftRefs, ref) {
			c.draftRefs = append(c.draftRefs, ref)
		}
	case pickSkill:
		if !containsString(c.draftSkills, it.value) {
			c.draftSkills = append(c.draftSkills, it.value)
		}
	case pickBackendCommand:
		return c.applyBackendCommandPickLocked(it, token)
	case pickNewConv, pickCreatePlugin:
		return "", true
	}
	c.pickIndex = 0
	c.draftText = rest
	c.composerSelectEnd = true
	c.persistActiveDraftLocked()
	return c.draftText, true
}

func (c *Controller) renderPicker(cUI *ui.Context, pal theme.Palette, fullscreen bool, below bool) {
	c.mu.Lock()
	token, open := activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	if open && textEndsInsideAttachmentToken(c.draftText, c.draftAttachments) {
		open = false
	}
	if !open {
		c.mu.Unlock()
		return
	}
	items := c.pickerItemsLocked(token)
	selected := c.pickIndex
	if selected >= len(items) {
		selected = max(len(items)-1, 0)
	}
	loading := c.pickerLoading
	pickerRootSnap := c.pickerRoot
	selectedBackend := c.selectedBackendLocked()
	cmdLoading := c.backendCommandsLoadingLocked(selectedBackend)
	hasBackendCmds := len(c.backendCommandsLocked(selectedBackend)) > 0
	c.mu.Unlock()

	_, winH := cUI.Size()
	if winH <= 0 {
		winH = 760
	}
	pickerMaxH := min(max(winH-260, 80), 236)

	isRef := strings.HasPrefix(token, "@")
	probeID := "ai-skill-picker"
	headerTitle := pickerSlashHeaderTitle(selectedBackend, cmdLoading, hasBackendCmds)
	emptyMsg := theme.Tr("没有匹配的指令或技能", "No matching commands or skills")
	if isRef {
		probeID = "ai-ref-picker"
		headerTitle = theme.Tr("引用文件", "Reference File")
		emptyMsg = theme.Tr("没有匹配的文件", "No matching files")
	} else if cmdLoading && !hasBackendCmds {
		loading = true
	}

	padTop, padBottom := float32(0), theme.PopoverGap
	inset := theme.AIComposerInset
	glassShell := c.panelGlassStyle()
	if glassShell {
		inset = theme.GlassShellPad
	}
	originX, originY := float32(0.5), float32(1)
	pickerTrans := bui.PopoverSpringTransitionDir(0, 5)
	if below {
		padTop, padBottom = theme.PopoverGap, 0
		originX, originY = 0.5, 0
		pickerTrans = bui.PopoverSpringTransitionDir(0, -5)
	}
	wrap := ui.Column(cUI.Key("ai-picker-wrap")).FillWidth().Padding(padTop, inset, padBottom, inset).
		PassThrough().
		TransformOrigin(originX, originY).
		Transition(probeSafeTransition(pickerTrans))
	if fullscreen {
		wrap.MaxWidth(theme.AIComposerColumnMax).Margin(0, ui.Auto)
	}
	wrap.Children(func() {
		card := ui.Column(cUI.Key(probeID)).FillWidth().MaxHeight(pickerMaxH).Padding(0, 0, theme.Space6, 0)
		card = bui.MenuShellSurface(card)
		type pickerNavKey struct{}
		type pickerNavState struct {
			lastSelected int
			pointerMode  bool
		}
		nav := ui.Local(card, pickerNavKey{}, func() pickerNavState {
			return pickerNavState{lastSelected: selected}
		})
		if selected != nav.lastSelected {
			nav.lastSelected = selected
			nav.pointerMode = false
		}
		svc := cUI.Services()
		card.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerMove:
				if !nav.pointerMode {
					nav.pointerMode = true
					return true
				}
			case ui.InputScroll:
				if !nav.pointerMode {
					nav.pointerMode = true
					svc.Invalidate()
				}
			}
			return false
		})
		bui.Probe(card, probeID)
		card.Children(func() {
			ui.Text(cUI, headerTitle).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.TextSecondary).Padding(8, 12, 4, 12)
			if len(items) == 0 {
				msg := emptyMsg
				if loading {
					msg = theme.Tr("正在加载…", "Loading…")
				}
				ui.Text(cUI, msg).FontSize(theme.FontBody).TextColor(pal.TextSecondary).Padding(10, 12)
				return
			}

			listH := min(bui.MenuListHeight(len(items), 36), max(pickerMaxH-38, 36))
			c.pickerList.Key = func(i int) any {
				return fmt.Sprintf("%s:%d:%s", pickerRootSnap, items[i].kind, items[i].value)
			}
			var activeRowEl ui.Element
			var activeItem pickItem
			hasActiveRow := false
			pickerListEl := ui.List(cUI.Key("ai-picker-virtual-list"), &c.pickerList, len(items), func(i int) {
				it := items[i]
				rowID := fmt.Sprintf("ai-pick-%d", i)
				isFeatured := it.kind == pickCreatePlugin
				row := ui.ButtonBase(cUI.Key(fmt.Sprintf("ai-pick-%s:%d:%s", pickerRootSnap, it.kind, it.value))).FillWidth().Height(36).PaddingX(theme.Space12).Gap(theme.Space8).
					AlignItems(ui.Center).Radius(theme.RadiusSM).Cursor(ui.CursorPointer).Label(it.label)
				if it.hint != "" {
					row.Description(it.label + " · " + it.hint)
				}
				isSel := !nav.pointerMode && i == selected
				bui.RevealOnHighlight(row, isSel)
				hovered := nav.pointerMode && row.Hovered()
				pressed := row.Pressed()
				ais := pal.AISurface()
				accentFG := pal.Accent
				type aiComposerPickerSelectionMatch struct{}
				slide := !isFeatured && glassShell && isSel && bui.SlidesSelection(cUI)
				if isFeatured {
					bg := pal.Accent.Alpha(0.10)
					border := pal.Accent.Alpha(0.24)
					if isSel || pressed {
						bg = pal.Accent.Alpha(0.20)
						border = pal.Accent.Alpha(0.46)
					} else if hovered {
						bg = pal.Accent.Alpha(0.15)
						border = pal.Accent.Alpha(0.34)
					}
					if glassShell {
						accentFG = pal.GlassTextColor(pal.Accent, bg.Over(pal.Glass(false).MenuBG))
						row.Radius(theme.RadiusListG).Background(bg).Border(theme.GlassBorderWidth, border)
					} else {
						bui.AnimateSurfaceColors(row, bg, border, true)
					}
				} else {
					bg := ui.Transparent
					if isSel || pressed {
						bg = ais.SelectedBG
					} else if hovered {
						bg = ais.HoverBG
					}
					if slide {
						row.Radius(theme.RadiusListG)
					} else if glassShell && isSel {
						bui.GlassListSelectedSurface(row)
					} else {
						bui.AnimateSurfaceColors(row, bg, ui.Transparent, false)
						if glassShell {
							row.Radius(theme.RadiusListG)
						}
					}
				}
				bui.TactileCard(row, hovered, pressed, false, false)
				bui.Probe(row, rowID)
				if isSel || hovered {
					activeRowEl = row
					activeItem = it
					hasActiveRow = true
				}
				row.Children(func() {
					active := isSel || hovered || pressed
					if it.kind == pickBackendCommand {
						brandTint := pal.TextSecondary
						if active {
							brandTint = pal.Text
						}
						icons.Brand(cUI, it.backend, theme.IconRow, brandTint)
					} else {
						ic := icons.Sparkles
						switch it.kind {
						case pickFolder:
							ic = icons.FolderIcon(it.label, false)
						case pickPage:
							ic = icons.FileIconOrDefault(it.value)
						case pickNewConv:
							ic = icons.AiPlus
						case pickCreatePlugin:
							ic = icons.Sparkles
						}
						iconColors := pal.DuoIconColors(pal.TextSecondary)
						iconLit := active
						if isFeatured {
							iconColors = pal.DuoIconColors(accentFG)
							iconLit = true
						}
						icons.DrawAnimated(cUI, ic, theme.IconRow, iconColors, iconLit).Shrink(0)
					}
					pickQ := strings.TrimSpace(token[1:])
					var labelMarks [][2]int
					if pickQ != "" {
						labelMarks = fuzzy.HighlightRanges(it.label, pickQ)
					}
					labelColor := pal.Text
					labelWeight := 0
					if isFeatured {
						labelColor = accentFG
						labelWeight = theme.WeightControl
					}
					labelEl := bui.HighlightedFadeText(cUI, it.label, labelMarks, theme.FontBody, labelWeight, labelColor, pal.SearchHighlight)
					if it.hint == "" {
						labelEl.Grow(1).Shrink(1).MinWidth(0)
					} else {
						labelEl.Shrink(0).MaxWidthPercent(65).MinWidth(0)
					}
					if it.hint != "" {
						var hintMarks [][2]int
						if pickQ != "" && len(labelMarks) == 0 {
							hintMarks = fuzzy.HighlightRanges(it.hint, pickQ)
						}
						bui.HighlightedText(cUI, it.hint, hintMarks, theme.FontSmall, 0, pal.TextSecondary, pal.SearchHighlight).
							Grow(1).Shrink(1).Basis(0).MinWidth(0).Margin(0, 0, 0, theme.Space8).TextAlign(ui.End)
					}
					if it.kind == pickFolder {
						icons.DrawAnimated(cUI, icons.ChevronRight, theme.IconInline, pal.DuoIconColors(pal.TextSecondary), active).Shrink(0)
					} else if isFeatured {
						icons.DrawAnimated(cUI, icons.ChevronRight, theme.IconMicro, pal.DuoIconColors(accentFG), active).Shrink(0)
					}
					if slide {
						bui.SlidingSelectionPill(cUI, aiComposerPickerSelectionMatch{})
					}
				})
				if row.Clicked() {
					switch it.kind {
					case pickCreatePlugin:
						_ = c.triggerCreatePluginFromPicker(token)
						return
					case pickNewConv:
						c.NewConversation()
						return
					}
					c.mu.Lock()
					_, _ = c.applyPickerChoiceLocked(it, token)
					c.composerHandle.Focus()
					c.mu.Unlock()
				}
			}).FillWidth().Height(listH).Gap(theme.MenuGap)
			if glassShell {
				pickerListEl.PaddingX(theme.MenuPadding)
			}
			bui.AutoHideScrollbars(cUI, pickerListEl)

			if !isRef && hasActiveRow && (strings.TrimSpace(activeItem.hint) != "" || strings.TrimSpace(activeItem.inputHint) != "") {
				showTooltip := true
				if rb, lb := activeRowEl.Bounds(), pickerListEl.Bounds(); rb.H > 0 && lb.H > 0 {
					midY := rb.Y + rb.H*0.5
					if midY < lb.Y-1 || midY > lb.Y+lb.H+1 {
						showTooltip = false
					}
				}
				if showTooltip {
					titleTone := bui.TooltipToneDefault
					if activeItem.kind == pickCreatePlugin {
						titleTone = bui.TooltipToneAccent
					}
					body := pickerTooltipBody(activeItem.hint)
					if activeItem.kind == pickBackendCommand {
						body = formatBackendCommandTooltipBody(activeItem)
					}
					bui.AttachedTooltipCard(cUI, "ai-picker-selection-tooltip", activeRowEl, bui.TooltipCardSpec{
						Title:     activeItem.label,
						TitleTone: titleTone,
						Body:      body,
						Placement: bui.TooltipLeading,
						MaxWidth:  280,
					}, "ai-picker-tooltip")
				}
			}
		})
	})
}

func pickerTooltipBody(hint string) string {
	hint = strings.TrimSpace(hint)
	runes := []rune(hint)
	const maxRunes = 220
	if len(runes) <= maxRunes {
		return hint
	}
	return strings.TrimRight(string(runes[:maxRunes]), " ，,。.;；") + "…"
}

func (c *Controller) renderComposerArea(cUI *ui.Context, pal theme.Palette, fullscreen bool, panelW float32, centered bool) {
	c.mu.RLock()
	draft := c.draftText
	refs := append([]string(nil), c.draftRefs...)
	skills := append([]string(nil), c.draftSkills...)
	atts := append([]model.Attachment(nil), c.draftAttachments...)
	var sel *EditorSelection
	if c.open && !c.fullscreen && c.providerCfg.Enabled && c.draftSelection != nil {
		cp := *c.draftSelection
		sel = &cp
	}
	epoch := c.composerEpoch
	streaming := c.isConvStreamingLocked(c.currentID)
	busy := streaming || c.hasPendingQuestionLocked()
	hasConv := c.currentID != 0
	pluginMode := c.isCurrentPluginModeLocked()
	isDraftPlugin := c.currentID == 0 && c.draftPluginMode
	backend := c.selectedBackendLocked()
	provider := c.effectiveBuiltinExecutionConfigLocked()
	nativeTools := supportsCLI(backend)
	if pluginMode {
		nativeTools = true
	}
	host := c.host
	selectEnd := c.composerSelectEnd
	_, pickerOpen := activePickerToken(c.draftText, c.composerComposing, c.pickerDismissed)
	if pickerOpen && textEndsInsideAttachmentToken(c.draftText, c.draftAttachments) {
		pickerOpen = false
	}
	onPickAttachments := c.onPickAttachments
	c.mu.RUnlock()
	var notebook string
	if host != nil {
		if root := host.ActiveNotebook(); root != "" {
			notebook = filepath.Base(root)
		}
	}

	ph := theme.Tr("向 AI 提问，/ 技能，@ 文件", "Ask AI, / skills, @ files")
	if pluginMode {
		if hasConv {
			ph = theme.Tr("继续调整这个插件…", "Refine this plugin…")
		} else {
			ph = theme.Tr("描述你想做的插件，支持粘贴或拖入截图…", "Describe the plugin, or drop a screenshot…")
		}
	} else if hasConv {
		ph = theme.Tr("继续追问…", "Ask a follow-up…")
	}

	glassShell := c.panelGlassStyle()
	padTop, inset := theme.Space8, theme.AIComposerInset
	if glassShell {
		padTop, inset = theme.GlassGroupGap, theme.GlassShellPad
	}
	if pickerOpen && !centered {
		padTop = 0
	}
	outer := ui.Column(cUI.Key("ai-composer-outer")).FillWidth().Padding(padTop, inset, inset, inset).PassThrough()
	if fullscreen {
		outer.MaxWidth(theme.AIComposerColumnMax).Margin(0, ui.Auto)
	}

	ais := pal.AISurface()
	var deckAnchor ui.Element
	outer.Children(func() {
		shell := ui.Column(cUI.Key("ai-composer-shell")).FillWidth().Padding(theme.Space12).Gap(theme.Space8)
		if glassShell {
			bui.GlassAIInputSurface(shell, shell.FocusWithin())
		} else {
			shell.Radius(theme.RadiusXL).Background(ais.ComposerBG)
		}
		dragOver := shell.FileDragOver()
		var chipOrActionPressed bool
		shell.Children(func() {
			if pluginMode {
				modeRow := ui.Row(cUI.Key("ai-plugin-mode-bar")).FillWidth().AlignItems(ui.Center).Gap(theme.Space4)
				bui.Probe(modeRow, "ai-plugin-mode-bar")
				modeRow.Children(func() {
					icons.Draw(cUI, icons.Sparkles, theme.IconMicro, pal.DuoIconColors(pal.Accent)).Shrink(0)
					ui.Text(cUI, theme.Tr("插件模式", "Plugin mode")).
						FontSize(theme.FontSmall).
						FixedLineHeight(theme.LineSmall).
						FontWeight(theme.WeightControl).
						TextColor(pal.Accent).
						SingleLine().
						Shrink(0)
					if isDraftPlugin {
						exitBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
							ID:       "ai-plugin-mode-exit",
							Label:    theme.Tr("退出插件模式", "Exit plugin mode"),
							Tooltip:  theme.Tr("退出插件模式", "Exit plugin mode"),
							Size:     theme.HeightMicro - theme.Space4,
							IconSize: theme.IconMicro,
							Radius:   theme.RadiusXS,
						}).Shrink(0)
						if exitBtn.Clicked() {
							c.mu.Lock()
							c.draftPluginMode = false
							c.persistActiveDraftLocked()
							c.mu.Unlock()
							c.requestRedraw()
						}
					}
				})
				if modeRow.PressedInside() {
					chipOrActionPressed = true
				}
			}
			if dragOver {
				dropRadius := theme.RadiusSM
				if theme.GlassShellEnabled() {
					dropRadius = theme.RadiusListG
				}
				ui.Row(cUI.Key("ai-composer-drop-hint")).FillWidth().Height(theme.HeightMicro).
					PaddingX(theme.Space8).Gap(theme.Space6).AlignItems(ui.Center).
					Radius(dropRadius).Background(ais.TintedSelectedBG).Children(func() {
					icons.Draw(cUI, icons.Image, theme.IconMicro, pal.DuoIconColors(pal.Accent))
					ui.Text(cUI, theme.Tr("松开以添加图片或文件", "Drop images or files to attach")).
						FontSize(theme.FontMeta).FontWeight(theme.WeightControl).TextColor(pal.Accent).SingleLine()
				})
			}
			if len(atts) > 0 {
				attWrap := ui.Column(cUI.Key("ai-composer-atts")).FillWidth()
				attWrap.Children(func() {
					c.renderComposerAttachments(cUI, pal, atts)
				})
				if attWrap.PressedInside() {
					chipOrActionPressed = true
				}
			}
			if sel != nil || len(refs) > 0 || len(skills) > 0 {
				tagRow := ui.Row(cUI.Key("ai-composer-tags")).FillWidth().Gap(theme.Space6).Wrap()
				tagRow.Children(func() {
					if sel != nil {
						c.renderSelectionChip(cUI, pal, sel)
					}
					for i, r := range refs {
						c.renderDraftChip(cUI, pal, fmt.Sprintf("chip-ref-%d", i), true, r, fullscreen)
					}
					for i, s := range skills {
						c.renderDraftChip(cUI, pal, fmt.Sprintf("chip-skill-%d", i), false, s, fullscreen)
					}
				})
				if tagRow.PressedInside() {
					chipOrActionPressed = true
				}
			}

			c.mu.Lock()
			c.composerMounted = true
			prevDraft := c.draftText
			draft = prevDraft
			atts = append(atts[:0], c.draftAttachments...)
			pendingInsert := c.pendingInlineInsert
			c.pendingInlineInsert = nil
			hasPendingCaret := c.composerHasPendingCaret
			pendingCaret := c.composerPendingCaret
			c.composerHasPendingCaret = false
			selectEnd = c.composerSelectEnd
			c.mu.Unlock()

			m := chatMetricsFor(fullscreen)
			composerKey := fmt.Sprintf("ai-composer-%d", epoch)
			inputEl := ui.TextAreaBase(cUI.Key(composerKey), &draft).
				FillWidth().Lines(1, 6).Padding(0).FontSize(m.font).LineHeight(20.0 / 14.0).TextColor(pal.Text).
				CaretColor(pal.Accent).CaretWidth(2).
				Placeholder(ph).PlaceholderColor(pal.Placeholder).Bind(&c.composerHandle).
				Label(theme.Tr("AI 输入框", "AI composer"))
			bui.AutoHideScrollbars(cUI, inputEl)
			bui.Probe(inputEl, "ai-composer")
			svc := cUI.Services()
			inputEl.OnPaste(func(string) bool {
				return c.handleComposerPaste(svc)
			})
			bui.InputEditMenu(inputEl)

			if len(pendingInsert) > 0 {
				selA, selB := inputEl.TextSelection()
				c.mu.Lock()
				toInsert := c.filterPendingInlineAttachmentsLocked(draft, pendingInsert)
				c.mu.Unlock()
				if len(toInsert) > 0 {
					repStart, repEnd, repText := inlineAttachmentReplacement(draft, selA, selB, toInsert)
					inputEl.ReplaceText(repStart, repEnd, repText)
				}
			}

			composingNow := inputEl.Composing()
			inputEl.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
				c.mu.Lock()
				prevText := c.draftText
				curText := k.Text()
				if curText != prevText {
					if remStart, remEnd, hasRem := c.reconcileDraftAttachmentsLocked(prevText, curText); hasRem {
						bStart := runeOffsetToByteOffset(curText, remStart)
						bEnd := runeOffsetToByteOffset(curText, remEnd)
						curText = curText[:bStart] + curText[bEnd:]
						k.SetText(curText)
					}
					c.draftText = curText
				}
				tok, open := activePickerToken(curText, c.composerComposing, c.pickerDismissed)
				if open && textEndsInsideAttachmentToken(curText, c.draftAttachments) {
					open = false
				}
				var items []pickItem
				if open {
					items = c.pickerItemsLocked(tok)
				}
				switch {
				case k.Key == ui.KeyEscape && open:
					c.pickerDismissed = true
					c.mu.Unlock()
					return true
				case k.Key == ui.KeyUp && open && len(items) > 0:
					if c.pickIndex > 0 {
						c.pickIndex--
					} else {
						c.pickIndex = len(items) - 1
					}
					if first, last := c.pickerList.Visible(); c.pickIndex < first || c.pickIndex > last {
						c.pickerList.ScrollTo(c.pickIndex, ui.Center)
					}
					c.mu.Unlock()
					return true
				case k.Key == ui.KeyDown && open && len(items) > 0:
					c.pickIndex = (c.pickIndex + 1) % len(items)
					if first, last := c.pickerList.Visible(); c.pickIndex < first || c.pickIndex > last {
						c.pickerList.ScrollTo(c.pickIndex, ui.Center)
					}
					c.mu.Unlock()
					return true
				case k.Key == ui.KeyTab && k.Mods == 0 && open && len(items) > 0:
					idx := min(c.pickIndex, len(items)-1)
					it := items[idx]
					switch it.kind {
					case pickCreatePlugin:
						c.mu.Unlock()
						next := c.triggerCreatePluginFromPicker(tok)
						k.SetText(next)
						return true
					case pickNewConv:
						c.mu.Unlock()
						c.NewConversation()
						k.SetText("")
						return true
					}
					next, ok := c.applyPickerChoiceLocked(it, tok)
					c.mu.Unlock()
					if ok {
						k.SetText(next)
					}
					return true
				case k.Key == ui.KeyEnter && k.Mods == 0:
					if open && len(items) == 0 && (c.pickerLoading || (strings.HasPrefix(tok, "@") && !c.pickerInjected && c.pickerRefreshed.IsZero())) {
						c.mu.Unlock()
						return true
					}
					if open && len(items) > 0 {
						idx := min(c.pickIndex, len(items)-1)
						it := items[idx]
						switch it.kind {
						case pickCreatePlugin:
							c.mu.Unlock()
							next := c.triggerCreatePluginFromPicker(tok)
							k.SetText(next)
							return true
						case pickNewConv:
							c.mu.Unlock()
							c.NewConversation()
							k.SetText("")
							return true
						}
						next, ok := c.applyPickerChoiceLocked(it, tok)
						c.mu.Unlock()
						if ok {
							k.SetText(next)
						}
						return true
					}
					if c.isConvStreamingLocked(c.currentID) || (strings.TrimSpace(curText) == "" && len(c.draftAttachments) == 0) {
						c.mu.Unlock()
						return true
					}
					c.mu.Unlock()
					c.SendPrompt(curText)
					c.mu.RLock()
					remainingDraft := c.draftText
					c.mu.RUnlock()
					k.SetText(remainingDraft)
					return true
				}
				c.mu.Unlock()
				return false
			}))

			if selectEnd {
				n := utf8.RuneCountInString(draft)
				inputEl.SetTextSelection(n, n)
				c.mu.Lock()
				c.composerSelectEnd = false
				c.mu.Unlock()
			} else if hasPendingCaret {
				inputEl.SetTextSelection(pendingCaret, pendingCaret)
			}

			if inputEl.Changed() || composingNow != c.composerComposing {
				var remStart, remEnd int
				var hasRemnant bool
				var attChanged bool
				c.mu.Lock()
				c.composerComposing = composingNow
				if inputEl.Changed() {
					prevAttCount := len(c.draftAttachments)
					remStart, remEnd, hasRemnant = c.reconcileDraftAttachmentsLocked(prevDraft, draft)
					attChanged = len(c.draftAttachments) != prevAttCount
					if !hasRemnant {
						c.draftText = draft
						c.pickerDismissed = false
						c.pickIndex = 0
						c.saveTabDraftLocked()
						c.schedulePersistActiveDraftLocked()
					}
				}
				c.mu.Unlock()
				if hasRemnant {
					inputEl.ReplaceText(remStart, remEnd, "")
					c.mu.Lock()
					c.draftText = draft
					c.pickerDismissed = false
					c.pickIndex = 0
					c.saveTabDraftLocked()
					c.schedulePersistActiveDraftLocked()
					c.mu.Unlock()
				}
				if attChanged {
					c.requestRedraw()
				}
			}

			selA, selB := inputEl.TextSelection()
			c.mu.Lock()
			c.composerSelStart, c.composerSelEnd = min(selA, selB), max(selA, selB)
			c.composerSelValid = true
			atts = append(atts[:0], c.draftAttachments...)
			c.mu.Unlock()
			if ranges := composerAttachmentTextRanges(draft, atts, pal); len(ranges) > 0 {
				inputEl.TextRanges(ranges...)
			}

			actionsRow := ui.Row(cUI.Key("ai-composer-actions")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8)
			bui.Probe(actionsRow, "ai-composer-actions")
			actionsRow.Children(func() {
				deckAnchor = c.renderDeckTrigger(cUI, pal)

				actionButtons := ui.Row(cUI).AlignItems(ui.Center).Gap(theme.Space4)
				if glassShell {
					actionButtons.Shrink(0)
				}
				actionButtons.Children(func() {
					if onPickAttachments != nil {
						attachTip := theme.Tr("添加图片或文件", "Attach image or file")
						attachBtn := bui.IconButton(cUI, icons.Image, bui.IconButtonOptions{
							ID:           "ai-attach-file",
							Label:        attachTip,
							Tooltip:      attachTip,
							TooltipAbove: true,
							Size:         theme.AIComposerActionSize,
							IconSize:     theme.IconInline,
							Disabled:     busy,
						})
						if glassShell {
							bui.GlassControlSurface(attachBtn, !busy && attachBtn.Hovered(), !busy && attachBtn.Pressed(), false)
						}
						if attachBtn.Clicked() {
							onPickAttachments()
						}
					}

					if busy {
						stopTip := theme.Tr("停止生成", "Stop generating")
						stopBtn := ui.ButtonBase(cUI.Key("ai-chat-stop")).
							Size(theme.AIComposerActionSize, theme.AIComposerActionSize).Shrink(0).Center().
							Radius(theme.RadiusPill).Cursor(ui.CursorPointer).
							Background(pal.Text).Label(stopTip)
						bui.Tooltip(cUI, stopBtn, stopTip)
						bui.TactileCard(stopBtn, stopBtn.Hovered(), stopBtn.Pressed(), false, false)
						bui.Probe(stopBtn, "ai-chat-stop")
						stopBtn.Children(func() {
							ui.Box(cUI).Size(theme.Space10, theme.Space10).Radius(theme.Space2).Background(pal.Paper)
						})
						if stopBtn.Clicked() {
							c.StopStreaming()
						}
					} else {
						canSend := strings.TrimSpace(draft) != "" || len(atts) > 0
						dest := backend.DisplayName()
						scope := theme.Tr("发送聊天文字与附件", "Sends chat text and attachments")
						if pluginMode {
							scope = theme.Tr("使用无沙箱本机与 Block 插件工具自动构建并安装", "Uses unsandboxed local and Block plugin tools to build and install")
						} else {
							switch backend {
							case model.BackendBuiltin:
								scope = theme.Tr("发送聊天文字、附件、当前页名称与本轮笔记工具结果", "Sends chat text, attachments, the current page name, and this turn’s notebook tool results")
							default:
								if !usesMCPBridge(backend) {
									break
								}
								scope = theme.Tr("发送聊天文字、附件与本轮笔记工具结果", "Sends chat text, attachments, and this turn’s notebook tool results")
							}
						}
						if backend == model.BackendBuiltin {
							if hostLbl := endpointHostLabel(provider.BaseURL); hostLbl != "" {
								dest = hostLbl
							}
						}
						sendTip := bui.TooltipSpec{
							Placement: bui.TooltipAbove,
							Rows: []bui.TooltipRow{
								{
									Trigger:   theme.Tr("发送目标", "Destination"),
									Badge:     dest,
									BadgeTone: bui.TooltipToneAccent,
								},
								{Detail: scope},
								{
									Trigger:     "Enter",
									TriggerTone: bui.TooltipToneAccent,
									Detail:      theme.Tr("发送消息", "to send"),
								},
								{
									Trigger: "⇧ + Enter",
									Detail:  theme.Tr("换行输入", "for new line"),
								},
							},
						}
						if !pluginMode && notebook != "" && (backend == model.BackendBuiltin || usesMCPBridge(backend)) {
							label := fmt.Sprintf(theme.Tr("Block 笔记工具可读取「%s」内已保存的 Markdown", "Block’s note tools may read saved Markdown in %s"), notebook)
							sendTip.Rows = append(sendTip.Rows, bui.TooltipRow{Detail: label})
						}
						if nativeTools {
							sendTip.Rows = append(sendTip.Rows, bui.TooltipRow{
								Detail: theme.Tr("本机工具已启用，可运行命令和访问本机文件。", "Local tools are enabled and can run commands and access local files."),
							})
						}
						sendCursor := ui.CursorDefault
						sendBG := pal.Selected
						sendFG := pal.TextSecondary
						if canSend {
							sendCursor = ui.CursorPointer
							sendBG = pal.Accent
							sendFG = pal.AccentText
						}
						sendBtn := ui.ButtonBase(cUI.Key("ai-chat-send")).
							Size(theme.AIComposerActionSize, theme.AIComposerActionSize).Shrink(0).Center().
							Radius(theme.RadiusPill).Cursor(sendCursor).Disabled(!canSend).DimDisabled(false).
							Background(sendBG).Label(theme.Tr("发送", "Send") + ", " + scope + ", " + dest)
						bui.RichTooltip(cUI, sendBtn, sendTip)
						if canSend {
							if sendBtn.Hovered() {
								sendBtn.Background(pal.AccentHover)
							}
							bui.TactileCard(sendBtn, sendBtn.Hovered(), sendBtn.Pressed(), false, false)
						}
						bui.Probe(sendBtn, "ai-chat-send")
						sendBtn.Children(func() {
							icons.Draw(cUI, icons.ArrowUp, theme.IconMicro, pal.MonoIconColors(sendFG))
						})
						if sendBtn.Clicked() && canSend {
							c.SendPrompt(draft)
						}
					}
				})
			})
			if actionsRow.PressedInside() {
				chipOrActionPressed = true
			}
			applyComposerStreamingRim(cUI, shell, pal, streaming, panelW, glassShell)
		})
		if shell.Clicked() && !chipOrActionPressed {
			c.composerHandle.Focus()
		}
		if dropped := shell.DroppedFiles(); len(dropped) > 0 {
			c.AddAttachmentFiles(dropped)
		}
	})

	if deckAnchor.Valid() {
		c.renderDeckPopover(cUI, pal, deckAnchor, fullscreen, panelW)
	}
}

func (c *Controller) renderSelectionChip(cUI *ui.Context, pal theme.Palette, sel *EditorSelection) {
	if sel == nil {
		return
	}
	glassShell := c.panelGlassStyle()
	label := selectionExcerpt(sel, 16)
	chip := bui.ChipSurface(ui.Row(cUI.Key("ai-selection-chip")), false)
	if glassShell {
		if sel.PlainPreview != "" {
			label = sel.PlainPreview
		}
		bui.GlassControlSurface(chip, chip.Hovered(), false, false).MaxWidthPercent(100).MinWidth(0)
	}
	bui.Probe(chip, "ai-selection-chip")
	tip := sel.Tooltip
	if tip == "" {
		tip = sel.PlainPreview
	}
	if tip != "" {
		bui.Tooltip(cUI, chip, tip)
	}
	chipIcon := icons.Quote
	if sel.IsMindMap {
		chipIcon = icons.Diagram
	}
	chip.Children(func() {
		icons.Draw(cUI, chipIcon, theme.IconMicro, pal.DuoIconColors(pal.TextSecondary))
		bui.FadeText(cUI, label).FontSize(theme.FontMeta).TextColor(pal.TextSecondary)
		if sel.IsMindMap && sel.MindMapDescendantCount > 0 {
			ui.Row(cUI).Shrink(0).AlignItems(ui.Center).Children(func() {
				bui.MetaBadge(cUI, fmt.Sprintf(theme.Tr("+%d 子节点", "+%d children"), sel.MindMapDescendantCount))
			})
		}
		xBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
			ID:       "ai-selection-chip-x",
			Label:    theme.Tr("移除选中内容", "Remove selection"),
			Size:     theme.HeightMicro - theme.Space6,
			IconSize: theme.IconMicro,
			Radius:   theme.RadiusXS,
		})
		if xBtn.Clicked() {
			c.DismissEditorSelection()
		}
	})
}

func (c *Controller) renderDraftChip(cUI *ui.Context, pal theme.Palette, id string, isRef bool, name string, fullscreen bool) {
	ais := pal.AISurface()
	label := name
	ic := icons.Note
	if isRef {
		label = filepath.Base(name)
	} else {
		label = "/" + name
		ic = icons.Sparkles
	}
	chip := ui.Row(cUI.Key(id)).Height(theme.HeightCompact).MaxWidthPercent(100).MinWidth(0).Padding(0, theme.Space4, 0, theme.Space8).Gap(theme.Space4).AlignItems(ui.Center).Radius(theme.RadiusMD)
	hovered := chip.Hovered()
	border := ais.CapsuleBorder
	bg := ais.CapsuleBG
	if hovered {
		border = pal.BtnBorder
		bg = ais.HoverBG
	}
	if c.panelGlassStyle() {
		bui.GlassControlSurface(chip, hovered, false, false)
	} else {
		bui.AnimateSurfaceColors(chip, bg, border, true)
	}
	labelFont := theme.FontSmall
	if fullscreen {
		labelFont = theme.FontBody
	}
	chip.Children(func() {
		icons.DrawAnimated(cUI, ic, theme.IconAction, pal.DuoIconColors(pal.Accent), hovered)
		ui.Text(cUI, label).FontSize(labelFont).FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
		xBtn := bui.IconButton(cUI, icons.Close, bui.IconButtonOptions{
			ID:       id + "-x",
			Label:    theme.Tr("移除 ", "Remove ") + label,
			Size:     theme.HeightMicro - theme.Space2,
			IconSize: theme.IconMicro,
			Radius:   theme.RadiusXS,
		}).Shrink(0)
		if xBtn.Clicked() {
			c.mu.Lock()
			if isRef {
				c.draftRefs = removeString(c.draftRefs, name)
			} else {
				c.draftSkills = removeString(c.draftSkills, name)
			}
			c.saveTabDraftLocked()
			c.persistActiveDraftLocked()
			c.mu.Unlock()
		}
	})
}

func (c *Controller) renderDeckTrigger(cUI *ui.Context, pal theme.Palette) ui.Element {
	c.mu.RLock()
	kind := c.selectedBackendLocked()
	// Reopening a conversation can change the agent without opening the picker.
	needModels := !c.mockResponder && c.modelStatus[kind] == "" && len(c.backendModels[kind]) == 0
	mdl := c.effectiveBackendModelLocked(kind)
	mdlLbl := c.modelLabelLocked(kind, mdl)
	tipGroup, tipModel := c.modelLabelPartsLocked(kind, mdl)
	thinking := c.backendThinkingLocked(kind)
	_, effThinking := c.modelThinkingStateLocked(kind, mdl, thinking)
	open := c.deckOpen
	fullscreen := c.open && c.fullscreen
	panelW := c.renderWidth
	if panelW <= 0 {
		panelW = c.panelWidth
	}
	c.mu.RUnlock()
	if needModels {
		c.probeModelBackendsAsync(kind)
		c.refreshModelsAsync(kind)
	}

	label := backendLabel(kind)
	if mdlLbl != "" {
		label = mdlLbl
	}
	thinkLbl := thinkingDisplayLabel(effThinking)
	if tipModel == "" {
		tipModel = label
	}

	maxTrigW := float32(212)
	if fullscreen {
		maxTrigW = 360
	} else if panelW > 0 {
		maxTrigW = min(max(panelW-68, 140), 340)
	}

	glassShell := c.panelGlassStyle()
	ais := pal.AISurface()
	btn := ui.ButtonBase(cUI.Key("ai-deck-trigger")).Height(theme.AIComposerActionSize).PaddingX(theme.Space6).Gap(theme.Space4).
		Shrink(1).MinWidth(0).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label(label)
	if !glassShell {
		btn.Margin(0, 0, 0, -theme.Space6).MaxWidth(maxTrigW)
	}
	bui.RichTooltip(cUI, btn, bui.TooltipSpec{
		Placement: bui.TooltipAbove,
		Rows: []bui.TooltipRow{
			{
				LeadingBadge: tipGroup,
				Trigger:      tipModel,
				Badge:        thinkLbl,
				BadgeTone:    bui.TooltipToneAccent,
			},
		},
	})
	hovered := btn.Hovered()
	pressed := btn.Pressed()
	bg := ui.Transparent
	if open {
		bg = ais.TintedSelectedBG
	} else if pressed {
		bg = ais.SelectedBG
	} else if hovered {
		bg = ais.HoverBG
	}
	if glassShell {
		bui.GlassControlSurface(btn, hovered, pressed, open).PaddingX(theme.Space8)
	} else {
		bui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	}
	bui.TactileCard(btn, hovered, pressed, false, false)
	if b := btn.Bounds(); b.W > 0 {
		c.mu.Lock()
		c.deckTriggerBox = b
		c.mu.Unlock()
	}
	bui.Probe(btn, "ai-deck-trigger")

	trigFont := theme.FontSmall
	if fullscreen {
		trigFont = theme.FontBody
	}
	btn.Children(func() {
		ui.Row(cUI).Gap(theme.Space6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			icons.Brand(cUI, kind, theme.IconRow, pal.TextSecondary)
			ui.Text(cUI, label).FontSize(trigFont).TextColor(pal.TextSecondary).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
		})
		ui.Row(cUI).Gap(theme.Space4).AlignItems(ui.Center).Shrink(0).Children(func() {
			trailingMetaBadge(cUI, thinkLbl)
			chev := icons.ChevronDown
			if open {
				chev = icons.ChevronUp
			}
			icons.DrawAnimated(cUI, chev, 10, pal.DuoIconColors(pal.Placeholder), hovered || pressed || open)
		})
	})
	if btn.Clicked() {
		c.mu.Lock()
		c.deckOpen = !c.deckOpen
		nextOpen := c.deckOpen
		if nextOpen {
			c.historyOpen = false
			c.pickerDismissed = true
			c.deckSearch = ""
		}
		shouldProbe := nextOpen && !c.mockResponder
		c.mu.Unlock()
		if shouldProbe {
			c.refreshPickerModelsAsync()
		}
	}
	return btn
}
