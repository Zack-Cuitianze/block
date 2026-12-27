package app

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"block/internal/icons"
	"block/internal/office"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// Keep the presentation in points. The main canvas and thumbnails use the
// same transform, including the hit regions of overlapping text boxes.
type slideDeck struct {
	pkg            *office.Package
	defaultStyle   *office.Node
	width, height  float32
	pages          []slidePage
	all            []*office.Node
	current, mode  int
	rail, outline  ui.ListState
	viewport       ui.Rect
	pointer        officePointer
	awaitingLayout bool
	selected       string
	gesture        slideGesture
	panel          slideAnimationPanel
	scale          float32
}

type slidePage struct {
	ref              *office.Node
	root             *office.Node
	paragraphs       []*office.Node
	canvas           *slideCanvas
	timeline         *office.Timeline
	transitionLocked bool
}

func newSlideDeck(pkg *office.Package) (*slideDeck, error) {
	doc, err := pkg.XML(pkg.Main)
	if err != nil {
		return nil, err
	}
	size := doc.Child("sldSz")
	w := &slideDeck{pkg: pkg, defaultStyle: doc.Child("defaultTextStyle"),
		width: slidePoints(size, "cx", 720), height: slidePoints(size, "cy", 540)}
	if w.width <= 0 || w.height <= 0 {
		return nil, errors.New(theme.Tr("幻灯片尺寸无效。", "Invalid slide size."))
	}
	seen := make(map[string]bool)
	for i, id := range doc.Child("sldIdLst").All("sldId") {
		part := pkg.Rel(pkg.Main, id.RelID())
		root, err := pkg.XML(part)
		if err != nil || root == nil || root.Local != "sld" || seen[part] {
			return nil, fmt.Errorf(theme.Tr("无法读取第 %d 张幻灯片。", "Cannot read slide %d."), i+1)
		}
		seen[part] = true
		page := slidePage{ref: id, root: root}
		// Search and edit every DrawingML paragraph, including text that is
		// hidden, outside the page, clipped or in an unsupported object.
		for _, p := range root.Descendants("p") {
			if p.Space == "" || strings.Contains(p.Space, "/drawingml/") {
				page.paragraphs = append(page.paragraphs, p)
			}
		}
		w.pages = append(w.pages, page)
		w.all = append(w.all, page.paragraphs...)
	}
	if len(w.pages) == 0 {
		return nil, errors.New(theme.Tr("演示文稿中没有幻灯片。", "No slides in this presentation."))
	}
	return w, nil
}

func (w *slideDeck) paragraphs() []*office.Node { return w.all }

func (w *slideDeck) selectPage(index int) {
	if index != w.current {
		w.current = index
		w.panel = slideAnimationPanel{open: w.panel.open}
		w.clearObject()
		w.rail.ScrollIntoView(index)
		w.outline = ui.ListState{}
	}
}

func (w *slideDeck) reveal(p *office.Node) {
	for i, page := range w.pages {
		if page.root.Part == p.Part {
			if row := slices.Index(page.paragraphs, p); row >= 0 {
				w.selectPage(i)
				// A text match may be hidden beneath a picture or outside
				// the slide. Its row is always reachable in the outline.
				w.mode = 1
				w.outline.ScrollIntoView(row)
				return
			}
		}
	}
}

func (p *slidePage) hidden() bool {
	switch p.root.Attr("show") {
	case "0", "false", "off":
		return true
	}
	return false
}

// Keep slide numbers, search hits and edit targets stable. Only playback
// traverses the visible subset, including reverse and timed navigation.
func (w *slideDeck) visiblePage(index, step int) int {
	for index >= 0 && index < len(w.pages) {
		if !w.pages[index].hidden() {
			return index
		}
		index += step
	}
	return -1
}

func (w *slideDeck) navigate(c *ui.Context, s *TabSurface, index int) {
	if s.office.playing && index != w.current {
		step := 1
		if index < w.current {
			step = -1
		}
		index = w.visiblePage(index, step)
	}
	if index >= 0 && index < len(w.pages) && index != w.current && s.finishOfficeEdit() {
		s.office.selected = nil
		w.selectPage(index)
		if s.office.playing {
			w.startPreview(c, s.office)
		}
		c.Invalidate()
	}
}

func (w *slideDeck) render(c *ui.Context, s *TabSurface) {
	pal := theme.Ocean()
	if s.office.playing {
		w.gesture = slideGesture{}
	} else if w.mode != 0 || !w.editEnabled(s) {
		w.clearObject()
	} else {
		w.syncSelection(s.office.selected)
		w.objectKeys(c, s)
	}
	body := ui.Row(c.Key("slides-body")).FillWidth().Grow(1).MinHeight(0).Clip().Background(pal.Shell)
	showPanel := w.panel.open && w.mode == 0 && w.editEnabled(s)
	compact := false
	body.Children(func() {
		bounds := body.LayoutBounds()
		if bounds.W == 0 || bounds.H == 0 {
			bounds.W, bounds.H = c.Size()
			bounds.W = min(bounds.W, theme.EditorStandardWidth)
		}
		compact = showPanel && bounds.W < 550
		if showPanel && !compact {
			bounds.W -= animationPanelWidth
		}
		if len(w.pages) > 1 && bounds.W >= 540 {
			bounds.W -= slideRailWidth
			w.renderRail(c, s)
		}
		if w.mode == 1 {
			w.renderOutline(c, s)
			return
		}
		stage := ui.Column(c.Key("slides-stage")).Grow(1).FillHeight().MinWidth(0).Clip().Center()
		stage.Children(func() {
			b := stage.LayoutBounds()
			// A newly mounted stage has no measured size yet. Use the
			// available content area on the first frame so switching from
			// Outline can never leave an empty slide until the next click.
			if b.W <= 0 || b.H <= 0 {
				b = bounds
				if !w.awaitingLayout {
					w.awaitingLayout = true
					c.AnimationFrame()
				}
			} else if w.awaitingLayout || w.viewport.W != b.W || w.viewport.H != b.H {
				w.awaitingLayout = false
				w.viewport = b
				c.AnimationFrame()
			}
			if b.W <= theme.Space24 || b.H <= theme.Space24 {
				return
			}
			scale := min((b.W-theme.Space24)/w.width, (b.H-theme.Space24)/w.height)
			w.scale = scale
			w.drawPage(c, s, w.current, scale, false)
		})
		if showPanel && !compact {
			bui.VDivider(c, bounds.H)
			w.renderAnimationPanel(c, s, false, bounds.H)
		}
	})
	if compact {
		bui.Divider(c)
		w.renderAnimationPanel(c, s, true, body.Bounds().H)
	}
	if p := s.office.active; p != nil {
		ui.Column(c.Key("slides-edit")).FillWidth().Shrink(0).Padding(theme.Space8).Children(func() {
			s.office.editor(c, p)
		})
	}
	bui.Divider(c)
	ui.Row(c.Key("slides-controls")).FillWidth().Shrink(0).Padding(theme.Space4, theme.Space8).
		Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
		if bui.IconButton(c, icons.ChevronLeft, bui.IconButtonOptions{
			ID: "slides-prev", Tooltip: theme.Tr("上一张", "Previous slide"), Disabled: w.current == 0 || s.office.playing && w.visiblePage(w.current-1, -1) < 0,
		}).Clicked() {
			w.navigate(c, s, w.current-1)
		}
		ui.Text(c, fmt.Sprintf("%d / %d", w.current+1, len(w.pages))).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
		if bui.IconButton(c, icons.ChevronRight, bui.IconButtonOptions{
			ID: "slides-next", Tooltip: theme.Tr("下一张", "Next slide"), Disabled: w.current+1 == len(w.pages) || s.office.playing && w.visiblePage(w.current+1, 1) < 0,
		}).Clicked() {
			w.navigate(c, s, w.current+1)
		}
		ui.Box(c).Grow(1)
		if s.office.playing {
			return
		}
		if w.editEnabled(s) {
			if bui.ActionButton(c, "ppt-toggle-animations", theme.Tr("动画", "Animations"), nil, bui.ButtonGhost, false).KeepFocus().Clicked() {
				w.panel.open = !showPanel
				w.mode = 0
				c.Invalidate()
			}
		}
		mode := w.mode
		if bui.SegmentedControl(c, "slides-mode", &mode, []bui.SegmentOption{
			{ID: "slides-canvas", Label: theme.Tr("幻灯片", "Slide")},
			{ID: "slides-outline", Label: theme.Tr("大纲", "Outline")},
		}) && s.finishOfficeEdit() {
			w.mode = mode
			c.Invalidate()
		}
	})
}

const slideRailWidth float32 = 128

func (w *slideDeck) renderRail(c *ui.Context, s *TabSurface) {
	pal := theme.Ocean()
	const width = slideRailWidth
	scale := min((width-theme.Space24)/w.width, width/w.height)
	// The list may measure a large batch of rows before it knows their height.
	// Only resolve pictures and text for visible slides and immediate neighbours.
	first, last := w.rail.Visible()
	list := ui.List(c.Key("slides-thumbnails"), &w.rail, len(w.pages), func(i int) {
		id := "slides-page-" + strconv.Itoa(i+1)
		ui.Column(c).FillWidth().Padding(theme.Space4, theme.Space6).Children(func() {
			hidden := w.pages[i].hidden()
			label := fmt.Sprintf(theme.Tr("第 %d 张幻灯片", "Slide %d"), i+1)
			number := strconv.Itoa(i + 1)
			if hidden {
				label += theme.Tr("，放映时隐藏", ", hidden in slide show")
				number += theme.Tr("  隐藏", "  Hidden")
			}
			button := ui.ButtonBase(c.Key(id)).FillWidth().Padding(theme.Space6).Radius(theme.RadiusSM).Center().
				Cursor(ui.CursorPointer).Label(label).Disabled(hidden && s.office.playing)
			bui.ListRowSurface(button, i == w.current, button.Hovered())
			bui.Probe(button, id)
			button.Children(func() {
				ui.Column(c).Center().Gap(theme.Space4).IgnoreInput(true).AccessHidden(true).Children(func() {
					if i == w.current || i >= first-1 && i <= last+1 {
						w.drawPage(c, s, i, scale, true)
					} else {
						ui.Box(c).Size(w.width*scale, w.height*scale).Shrink(0).Background(pal.Shell)
					}
					color := pal.TextSecondary
					if i == w.current {
						color = pal.Accent
					}
					ui.Text(c, number).FontSize(theme.FontSmall).TextColor(color)
				})
			})
			if w.editEnabled(s) {
				w.slideDropTarget(c, s, button, i)
			}
			if button.Clicked() {
				w.navigate(c, s, i)
			}
		})
	}).Width(width).Shrink(0).FillHeight().Background(pal.Paper).Label(theme.Tr("幻灯片缩略图", "Slide thumbnails"))
	bui.AutoHideScrollbars(c, list)
}

func (w *slideDeck) renderOutline(c *ui.Context, s *TabSurface) {
	pal := theme.Ocean()
	paras := w.pages[w.current].paragraphs
	if len(paras) == 0 {
		ui.Column(c).Grow(1).FillHeight().Center().Background(pal.Paper).Children(func() {
			bui.EmptyLead(c, theme.Tr("此页没有可编辑文字。", "This slide has no editable text."))
		})
		return
	}
	list := ui.List(c.Key("slides-lines-"+strconv.Itoa(w.current)), &w.outline, len(paras), func(i int) {
		p := paras[i]
		s.office.paragraph(c, p).FillWidth().Padding(theme.Space8, theme.Space16).Children(func() {
			text, color := s.office.text(p), pal.Text
			if text == "" {
				text, color = theme.Tr("空段落", "Empty paragraph"), pal.TextSecondary
			}
			label := ui.Text(c, text).FillWidth().FontSize(theme.FontBody).TextColor(color).FixedLineHeight(theme.LineBody).Wrap()
			if s.office.pkg.ReadOnly {
				label.Selectable()
			} else {
				label.IgnoreInput(true)
			}
		})
	}).Grow(1).MinWidth(0).FillHeight().Background(pal.Paper).Label(theme.Tr("幻灯片大纲", "Slide outline"))
	bui.AutoHideScrollbars(c, list)
}
