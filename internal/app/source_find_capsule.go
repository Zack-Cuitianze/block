package app

import (
	"block/internal/theme"
	blockui "block/internal/ui"
	"github.com/egoist/mygo/ui"
	codeed "github.com/egoist/mygo/ui/editor"
)

// The editor builds before the titlebar. Hand this frame's FindBar to
// the header, never copy it to another frame or another tab.
type sourceFindFrame struct {
	inCapsule, open bool
	bounds          ui.Rect
	bar             *codeed.FindBar
}

func (frame *sourceFindFrame) render(c *ui.Context, bar ui.Element, f *codeed.FindBar) {
	frame.open = true
	if frame.inCapsule {
		bar.Hidden(true)
		frame.bar = f
		return
	}
	frame.bounds = bar.Bounds()
	blockui.WithMenuScale(1, func() { renderSourceFindBar(c, bar, f) })
}

// Only presentation survives closing, scoped to the originating editor.
type sourceFindView struct {
	query, status, compose   string
	composing, invalid       bool
	sensitive, regex         bool
	canReplace, replacing    bool
	matches                  int
	focusReplace, focusQuery bool
}

func (frame *sourceFindFrame) attach(outer ui.Element, host *TitlebarProps) {
	if host == nil {
		return
	}
	view := ui.Local(outer, "source-find-view", func() sourceFindView { return sourceFindView{} })
	f := frame.bar
	frame.bar = nil
	if f != nil {
		view.query = *f.Query()
		view.canReplace, view.replacing = f.CanReplace(), f.Replacing()
		view.sensitive, view.regex = *f.CaseSensitive(), *f.Regexp()
		view.status, view.matches, view.invalid = sourceFindStatus(f)
	} else {
		view.compose, view.composing = "", false
		view.focusReplace, view.focusQuery = false, false
	}
	host.findSource, host.findOpen = true, f != nil
	host.find = func(c *ui.Context) blockui.TitlebarFind { return view.titlebarFind(c, f) }
}

func (v *sourceFindView) titlebarFind(c *ui.Context, f *codeed.FindBar) blockui.TitlebarFind {
	return blockui.TitlebarFind{
		Query: v.query, Compose: v.compose, Composing: v.composing,
		Status: v.status, Invalid: v.invalid, HasMatches: v.matches > 0,
		CanReplace: v.canReplace, Replacing: v.replacing,
		Bind: func(row ui.Element) { sourceFindShortcuts(row, f) },
		ToggleReplace: func() {
			v.focusReplace, v.focusQuery = !f.Replacing(), f.Replacing()
			f.SetReplacing(v.focusReplace)
		},
		RenderInput: func(width float32) { v.renderInput(c, f, width) },
		RenderOptions: func() {
			sensitive, regex := &v.sensitive, &v.regex
			if f != nil {
				sensitive, regex = f.CaseSensitive(), f.Regexp()
			}
			ui.Row(c).PaddingX(theme.Space4).Gap(theme.Space2).Shrink(0).Children(func() {
				sourceFindOptions(c, sensitive, regex)
			})
			if f != nil && (*sensitive != v.sensitive || *regex != v.regex) {
				c.Invalidate()
			}
		},
		Previous: func() { f.Previous() },
		Next:     func() { f.Next() },
		Close:    func() { f.Close() },
		RenderReplace: func() {
			if !v.canReplace || !f.Replacing() {
				return
			}
			blockui.RegisterCornerDockItem(c, blockui.CornerDockEditor, blockui.CornerDockItem{
				Key: "source-find-replace", Order: blockui.CornerDockOrderFindBar,
				UnderlayHeight: func(float32) float32 { return blockui.TitlebarReplaceHeight() },
				Render: func(c *ui.Context) {
					bar := blockui.TitlebarReplaceBar(c, "source-find-replace-bar")
					blockui.Probe(bar, "source-find-replace-bar")
					bar.Children(func() { renderSourceReplaceRow(c, f, v) })
				},
			})
		},
	}
}

func (v *sourceFindView) renderInput(c *ui.Context, f *codeed.FindBar, width float32) {
	in := sourceQueryInput(c, f, width).Shrink(0)
	// Observe sees pre-edit text and host shortcuts even when the native
	// text field consumes them before an OnTextKey handler could run.
	canReplace := f.CanReplace()
	in.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputCompose:
			v.compose = ev.Text
		case ui.InputText:
			v.compose = ""
		case ui.InputKeyDown:
			if canReplace && !v.composing &&
				((theme.IsMacOS() && ev.Key == ui.KeyF && ev.Mods == ui.Cmd|ui.Alt) ||
					(!theme.IsMacOS() && ev.Key == ui.KeyH && ev.Mods == ui.Cmd)) {
				v.focusReplace = true
			}
		}
	})
	if v.composing = in.Composing(); !v.composing {
		v.compose = ""
	}
	in.OnTextKey(blockui.WithHostChords(func(k ui.TextKey) bool {
		if !v.composing && k.Key == ui.KeyTab && k.Mods == 0 {
			v.focusReplace = canReplace
			return true
		}
		return false
	}))
	if v.focusReplace && canReplace {
		f.SetReplacing(true)
	}
	if v.focusQuery {
		in.Focus()
		v.focusQuery = false
	}
	if in.Changed() || in.Submitted() {
		// The source view already observed the buffer earlier in this frame.
		c.Invalidate()
	}
}
