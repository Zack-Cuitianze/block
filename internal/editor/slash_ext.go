package editor

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// SlashExtension registers a host-supplied command in the "/" block menu.
type SlashExtension struct {
	ID       string
	Label    string
	Keywords string
	Hint     string
	Icon     icons.Icon
	OnChoose func(blockIdx int, triggerRect ui.Rect)
}

// SearchPickerItem is a single selectable entry in the editor's floating search picker.
type SearchPickerItem struct {
	ID       string
	Title    string
	Subtitle string
}

// SearchPickerSpec configures the editor's generic searchable floating picker overlay.
type SearchPickerSpec struct {
	BlockIdx    int
	TriggerRect ui.Rect
	Placeholder string
	EmptyText   string
	Limit       int
	Search      func(query string, limit int) []SearchPickerItem
	OnSelect    func(item SearchPickerItem)
	OnCancel    func()
}

type searchPickerState struct {
	mu            sync.Mutex
	spec          SearchPickerSpec
	query         string
	lastQuery     string
	hasSearched   bool
	searching     bool
	searchGen     uint64
	cache         map[string][]SearchPickerItem
	items         []SearchPickerItem
	activeIndex   int
	pointerActive bool
	scroll        ui.ScrollState
	inputHandle   ui.Handle
	focusPending  bool
}

// OpenSearchPicker opens the floating searchable picker anchored near spec.TriggerRect.
func (s *Session) OpenSearchPicker(spec SearchPickerSpec) {
	if s == nil || spec.Search == nil {
		return
	}
	if spec.Limit <= 0 {
		spec.Limit = 20
	}
	s.closeTransientOverlays()
	s.searchPicker = &searchPickerState{
		spec:         spec,
		focusPending: true,
	}
	s.requestRedraw()
}

// CloseSearchPicker closes any active floating search picker without invoking OnCancel.
func (s *Session) CloseSearchPicker() {
	if s == nil || s.searchPicker == nil {
		return
	}
	s.searchPicker = nil
	s.requestRedraw()
}

func (s *Session) searchPickerFocused(c *ui.Context) bool {
	return s != nil && c != nil && s.searchPicker != nil && s.searchPicker.inputHandle.Focused(c)
}

func (s *Session) cancelSearchPicker() {
	if s == nil || s.searchPicker == nil {
		return
	}
	st := s.searchPicker
	s.searchPicker = nil
	if st.spec.OnCancel != nil {
		st.spec.OnCancel()
	}
	if s.doc != nil && st.spec.BlockIdx >= 0 && st.spec.BlockIdx < len(s.doc.Blocks) {
		s.focusedBlock = st.spec.BlockIdx
		s.focusPending = true
		s.selSyncPending = true
	}
}

func (s *Session) executeSlashExtension(idx int, mode blockMenuMode, extIdx int, triggerRect ui.Rect) {
	s.blockMenu = nil
	if s.SlashExtensions == nil {
		return
	}
	exts := s.SlashExtensions()
	if extIdx < 0 || extIdx >= len(exts) {
		return
	}
	ext := exts[extIdx]
	if s.doc != nil && idx >= 0 && idx < len(s.doc.Blocks) {
		b := &s.doc.Blocks[idx]
		isSlashClear := mode == menuSlash && b.Kind == model.BlockParagraph &&
			(b.PlainText() == "" || strings.HasPrefix(b.PlainText(), "/") || strings.HasPrefix(b.PlainText(), "、"))
		if isSlashClear && b.PlainText() != "" {
			b.Spans = nil
			b.Code = ""
			b.Dirty = true
			b.CleanSource = ""
			if st, ok := s.richInputs[b.ID]; ok && st != nil {
				st.Sync("", 0, 0)
			}
			s.selAnchor = Position{Block: idx, Offset: 0}
			s.selHead = s.selAnchor
			s.markDirty()
		}
		if triggerRect.W <= 0 {
			if tr, ok := s.blockTextRect(b.ID); ok && tr.W > 0 {
				triggerRect = tr
			} else if r, ok := s.blockRect(b.ID); ok && r.W > 0 {
				triggerRect = r
			}
		}
	}
	if ext.OnChoose != nil {
		ext.OnChoose(idx, triggerRect)
	}
}

// InsertLinkInBlock inserts an inline link span at the current caret/selection in blockIdx
// (or appends a new paragraph if blockIdx is not a text block). Markdown escaping of link
// text and URL destinations is handled by the Markdown serializer on round-trip.
func (s *Session) InsertLinkInBlock(blockIdx int, title, rawURL string) {
	if s == nil || s.doc == nil {
		return
	}
	href := strings.TrimSpace(rawURL)
	if href == "" {
		return
	}
	label := sanitizeLinkLabel(title)
	if label == "" {
		label = href
	}
	if len(s.doc.Blocks) == 0 {
		s.doc = model.NewEmptyDoc()
	}
	idx := clampInt(blockIdx, 0, len(s.doc.Blocks)-1)
	b := &s.doc.Blocks[idx]
	s.pushUndo()
	if !isRichTextBlockKind(b.Kind) {
		nb := model.Block{
			ID:    model.NewBlockID(),
			Kind:  model.BlockParagraph,
			Spans: []model.Span{{Text: label, Link: href}},
			Dirty: true,
		}
		s.spliceBlocks(idx+1, idx+1, []model.Block{nb})
		idx++
		caret := utf8.RuneCountInString(label)
		s.focusedBlock = idx
		s.selAnchor = Position{Block: idx, Offset: caret}
		s.selHead = s.selAnchor
		s.focusPending = true
		s.selSyncPending = true
		s.markDirty()
		return
	}

	curText := b.PlainText()
	curLen := utf8.RuneCountInString(curText)
	a, endPos := s.orderedSelection()
	lo, hi := curLen, curLen
	if a.Block == idx && endPos.Block == idx {
		lo = clampInt(a.Offset, 0, curLen)
		hi = clampInt(endPos.Offset, lo, curLen)
	}
	nextSpans, nextCaret := replaceSpanRange(b.Spans, lo, hi, []model.Span{{Text: label, Link: href}})
	b.Spans = nextSpans
	b.Dirty = true
	b.CleanSource = ""
	if st, ok := s.richInputs[b.ID]; ok && st != nil {
		st.Sync(b.PlainText(), nextCaret, nextCaret)
	}
	s.focusedBlock = idx
	s.selAnchor = Position{Block: idx, Offset: nextCaret}
	s.selHead = s.selAnchor
	s.focusPending = true
	s.selSyncPending = true
	s.markDirty()
}

func isRichTextBlockKind(k model.BlockKind) bool {
	switch k {
	case model.BlockParagraph,
		model.BlockHeading1, model.BlockHeading2, model.BlockHeading3,
		model.BlockHeading4, model.BlockHeading5, model.BlockHeading6,
		model.BlockBullet, model.BlockNumbered, model.BlockTodo,
		model.BlockQuote, model.BlockCallout:
		return true
	default:
		return false
	}
}

func sanitizeLinkLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.ContainsAny(s, "\r\n\t") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			if b.Len() > 0 && !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = r == ' '
	}
	return strings.TrimSpace(b.String())
}

func (s *Session) renderSearchPickerOverlay(c *ui.Context) {
	if s.searchPicker == nil {
		return
	}
	st := s.searchPicker
	st.mu.Lock()
	needSearch := !st.hasSearched || st.query != st.lastQuery
	if needSearch {
		q := st.query
		st.lastQuery = q
		st.hasSearched = true
		if cached, ok := st.cache[q]; ok {
			st.items = cached
			st.searching = false
			st.activeIndex = 0
			st.pointerActive = false
			st.scroll.ScrollTo(0, 0, ui.Animation{})
			st.scroll.Y = 0
		} else if s.host != nil && !appUi.IsProbeEnabled() {
			st.searchGen++
			gen := st.searchGen
			st.searching = true
			searchFn := st.spec.Search
			limit := st.spec.Limit
			go func() {
				res := searchFn(q, limit)
				st.mu.Lock()
				if st.cache == nil {
					st.cache = make(map[string][]SearchPickerItem, 16)
				}
				if len(st.cache) >= 32 {
					clear(st.cache)
				}
				st.cache[q] = res
				if st.searchGen == gen {
					st.items = res
					st.searching = false
					st.activeIndex = 0
					st.pointerActive = false
					st.scroll.ScrollTo(0, 0, ui.Animation{})
					st.scroll.Y = 0
				}
				st.mu.Unlock()
				s.requestRedraw()
			}()
		} else {
			searchFn := st.spec.Search
			limit := st.spec.Limit
			st.mu.Unlock()
			res := searchFn(q, limit)
			st.mu.Lock()
			if st.cache == nil {
				st.cache = make(map[string][]SearchPickerItem, 16)
			}
			st.cache[q] = res
			st.items = res
			st.searching = false
			st.activeIndex = 0
			st.pointerActive = false
			st.scroll.ScrollTo(0, 0, ui.Animation{})
			st.scroll.Y = 0
		}
	}
	items := st.items
	if len(items) == 0 {
		st.activeIndex = -1
	} else {
		st.activeIndex = clampInt(st.activeIndex, 0, len(items)-1)
	}
	st.mu.Unlock()

	pal := theme.Ocean()
	glassShell := theme.GlassShellEnabled()
	vp, _, _ := s.overlayViewport(c)
	margin := appUi.MenuPx(theme.PopoverMargin)
	panelW := clampOverlayExtent(appUi.MenuPx(340), vp.W, margin)

	trigger := st.spec.TriggerRect
	if trigger.W <= 0 && s.doc != nil && st.spec.BlockIdx >= 0 && st.spec.BlockIdx < len(s.doc.Blocks) {
		bid := s.doc.Blocks[st.spec.BlockIdx].ID
		if tr, ok := s.blockTextRect(bid); ok && tr.W > 0 {
			trigger = tr
		} else if r, ok := s.blockRect(bid); ok && r.W > 0 {
			trigger = r
		}
	}
	if trigger.W <= 0 {
		trigger = ui.Rect{X: vp.X + 80, Y: vp.Y + 80, W: 200, H: 28}
	}

	capH := clampOverlayExtent(appUi.MenuPx(340), vp.H, margin)
	spec := appUi.PlaceBelow(trigger).WithViewport(vp).WithReserveHeight(capH)
	rowH := appUi.MenuPx(44)
	headerH := appUi.MenuPx(46)
	listEstH := appUi.MenuPx(44)
	if len(st.items) > 0 {
		listEstH = float32(len(st.items))*rowH + appUi.MenuPx(8)
	}

	space6 := appUi.MenuPx(theme.Space6)
	space8 := appUi.MenuPx(theme.Space8)
	space10 := appUi.MenuPx(theme.Space10)
	inputH := appUi.MenuPx(theme.HeightCompact)

	commitItem := func(idx int) {
		if idx < 0 || idx >= len(st.items) {
			return
		}
		picked := st.items[idx]
		onSelect := st.spec.OnSelect
		s.searchPicker = nil
		if onSelect != nil {
			onSelect(picked)
		}
		c.Invalidate()
	}

	ui.Overlay(c, func() {
		appUi.FloatingMenuPanel(c, appUi.FloatingMenuPanelOptions{
			ID:           "search-picker",
			Spec:         spec,
			Width:        panelW,
			EstHeight:    headerH + listEstH,
			MaxHeightCap: capH,
			NoPadding:    true,
			Role:         ui.RoleDialog,
			Inline:       true,
		}, func(shell ui.Element, layout appUi.FloatingMenuLayout) {
			shell.Padding(space8, space8).Gap(space6)
			listMaxH := max(layout.MaxHeight-headerH-appUi.MenuPx(10), appUi.MenuPx(64))
			svc := c.Services()
			shell.HandleInput(func(ev ui.InputEvent) bool {
				switch ev.Kind {
				case ui.InputPointerMove:
					if !st.pointerActive {
						st.pointerActive = true
						return false
					}
				case ui.InputScroll:
					if !st.pointerActive {
						st.pointerActive = true
						svc.Invalidate()
					}
				}
				return false
			})
			s.recordOverlayPanel("search-picker", shell)

			placeholder := st.spec.Placeholder
			if placeholder == "" {
				placeholder = theme.Tr("搜索…", "Search…")
			}
			emptyText := st.spec.EmptyText
			if emptyText == "" {
				emptyText = theme.Tr("没有匹配项", "No matches")
			}

			shell.Children(func() {
				padX := space8
				if glassShell {
					padX = space10
				}
				well, in := appUi.InputWell(c, "search-picker-input-well", padX, padX, func() ui.Element {
					return ui.TextInputBase(c.Key("search-picker-input"), &st.query).
						FontSize(appUi.MenuPx(theme.FontBody)).FixedLineHeight(appUi.MenuPx(theme.LineBody)).
						TextColor(pal.Text).Placeholder(placeholder).PlaceholderColor(pal.Placeholder).Label("search-picker").
						Bind(&st.inputHandle)
				})
				well.FillWidth().MinWidth(0).Height(inputH).Radius(appUi.MenuPx(theme.RadiusSM)).Border(1, pal.BtnBorder)
				appUi.InputEditMenu(in)
				if glassShell {
					appUi.GlassControlSurface(well, well.Hovered(), false, false)
					if in.Focused() {
						well.Border(0.5, pal.Accent)
					}
				}
				in.OnTextKey(appUi.WithHostChords(func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEscape:
						s.cancelSearchPicker()
						c.Invalidate()
						return true
					case ui.KeyDown:
						if len(st.items) > 0 {
							st.activeIndex = (st.activeIndex + 1) % len(st.items)
							st.pointerActive = false
							c.Invalidate()
						}
						return true
					case ui.KeyUp:
						if len(st.items) > 0 {
							st.activeIndex = (st.activeIndex - 1 + len(st.items)) % len(st.items)
							st.pointerActive = false
							c.Invalidate()
						}
						return true
					case ui.KeyEnter:
						if len(st.items) > 0 && st.activeIndex >= 0 && st.activeIndex < len(st.items) {
							commitItem(st.activeIndex)
							return true
						}
						return true
					case ui.KeyTab:
						return true
					}
					return false
				}))
				if st.focusPending {
					in.Focus()
					st.focusPending = false
				}
				if in.Submitted() {
					if len(st.items) > 0 && st.activeIndex >= 0 && st.activeIndex < len(st.items) {
						commitItem(st.activeIndex)
						return
					}
				}

				ui.Box(c.Key("search-picker-sep")).FillWidth().Height(1).Background(pal.Hairline)

				sc := appUi.Scroll(c.Key("search-picker-scroll"), &st.scroll).FillWidth().MaxHeight(listMaxH)
				sc.Children(func() {
					list := ui.Column(c.Key("search-picker-list")).FillWidth().Gap(appUi.MenuPx(theme.MenuGap))
					list.Children(func() {
						if len(items) == 0 {
							ui.Box(c.Key("search-picker-empty")).FillWidth().Padding(space10, space8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, emptyText).FontSize(appUi.MenuPx(theme.FontSmall)).TextColor(pal.TextSecondary).SingleLine()
							})
							return
						}
						rowGap := appUi.MenuPx(theme.MenuGap)
						pitch := rowH + rowGap
						total := len(items)
						startIdx, endIdx := 0, total
						if total > 30 && !appUi.IsProbeEnabled() {
							scrollY := max(st.scroll.Y, 0)
							overscan := max(listMaxH*0.5, pitch*4)
							startIdx = max(int((scrollY-overscan)/pitch), 0)
							endIdx = min(int((scrollY+listMaxH+overscan)/pitch)+1, total)
							if st.activeIndex >= 0 && st.activeIndex < total {
								if st.activeIndex < startIdx {
									startIdx = st.activeIndex
								}
								if st.activeIndex >= endIdx {
									endIdx = st.activeIndex + 1
								}
							}
						}
						if startIdx > 0 {
							ui.Box(c.Key("search-picker-top-spacer")).FillWidth().Height(max(float32(startIdx)*pitch-rowGap, 0)).Shrink(0)
						}
						for i := startIdx; i < endIdx; i++ {
							item := items[i]
							idx := i
							selected := idx == st.activeIndex
							row := ui.Column(c.Key(fmt.Sprintf("search-picker-item-%d", idx))).
								FillWidth().Padding(appUi.MenuPx(theme.Space6), space8).Gap(appUi.MenuPx(2)).
								Radius(appUi.MenuPx(theme.RadiusSM)).Cursor(ui.CursorPointer)
							appUi.RevealOnHighlight(row, selected && !st.pointerActive)
							hovered := st.pointerActive && row.Hovered()
							appUi.ListRowSurface(row, selected, hovered)
							if hovered && st.activeIndex != idx {
								st.activeIndex = idx
							}
							if row.Clicked() {
								commitItem(idx)
								return
							}
							titleText := strings.TrimSpace(item.Title)
							if titleText == "" {
								titleText = strings.TrimSpace(item.Subtitle)
							}
							row.Children(func() {
								ui.Text(c, titleText).FontSize(appUi.MenuPx(theme.FontBody)).FontWeight(theme.WeightControl).
									TextColor(pal.Text).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
								if sub := strings.TrimSpace(item.Subtitle); sub != "" && sub != titleText {
									ui.Text(c, sub).FontSize(appUi.MenuPx(theme.FontSmall)).
										TextColor(pal.TextSecondary).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
								}
							})
						}
						if endIdx < total {
							ui.Box(c.Key("search-picker-bot-spacer")).FillWidth().Height(max(float32(total-endIdx)*pitch-rowGap, 0)).Shrink(0)
						}
					})
				})
			})

			if shell.PressedOutside() {
				s.cancelSearchPicker()
				c.Invalidate()
			}
		})
	})
}
