package editor

import (
	"fmt"
	"net/url"
	"strings"

	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// FilePreview owns one independently scrollable instance, even for duplicate links.
type FilePreview interface {
	Render(*ui.Context)
	Pages() (current, total int)
	Close()
}

type fileEmbedHost interface {
	pathAsyncHost
	NewFilePreview(model.VerifiedFileTarget) FilePreview
	PickEmbedFile(func(string))
}

const (
	defaultEmbedHeight         = 480
	embedTitleHeight   float32 = 44
)

// embedLinkRowHeight fits the link/expand switch at every zoom, so the row
// does not grow when the switch appears on hover.
func (s *Session) embedLinkRowHeight() float32 {
	return max(s.scale(36), theme.HeightCompact)
}

type fileEmbed struct {
	link                                     string
	height                                   float32
	open, active, loading, missing, resizing bool
	preview                                  FilePreview
}

func (s *Session) embedLink(b *model.Block) string {
	if b == nil || b.Kind != model.BlockParagraph || b.QuoteDepth != 0 || s.minimal || s.previewMedia != nil || len(b.Spans) != 1 {
		return ""
	}
	sp := b.Spans[0]
	if sp.Link == "" || sp.ImageSrc != "" || strings.Contains(sp.Text, "\n") {
		return ""
	}
	raw := strings.TrimSpace(sp.Link)
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, inlinePathLinkPrefix) {
		return ""
	}
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "" && u.Scheme != "file" && !isWindowsDrivePath(raw)) {
		return ""
	}
	path, err := url.PathUnescape(raw)
	if err != nil || (!files.IsHTMLPath(path) && !files.IsPDFPath(path)) {
		return ""
	}
	if _, ok := s.host.(fileEmbedHost); !ok {
		return ""
	}
	return raw
}

func (st *fileEmbed) release() {
	if st.preview != nil {
		st.preview.Close()
		st.preview = nil
	}
	st.active = false
}

func (s *Session) releaseEmbeds() {
	for id, st := range s.fileEmbeds {
		st.release()
		// Detach pending loads from a parked or closed session.
		s.fileEmbeds[id] = &fileEmbed{link: st.link, height: st.height, open: st.open}
	}
}

func (s *Session) pruneEmbeds() {
	for id, st := range s.fileEmbeds {
		i := s.blockIndexByID(id)
		if i < 0 || s.embedLink(&s.doc.Blocks[i]) != st.link {
			st.release()
			delete(s.fileEmbeds, id)
		}
	}
}

func (s *Session) toggleEmbed(id model.BlockID, link string) {
	if s.fileEmbeds == nil {
		s.fileEmbeds = make(map[model.BlockID]*fileEmbed)
	}
	old := s.fileEmbeds[id]
	st := &fileEmbed{link: link, height: defaultEmbedHeight, open: true}
	if old != nil {
		old.release()
		if old.link == link {
			st.height = old.height
			st.open = !old.open
		}
	}
	s.fileEmbeds[id] = st
	if st.open && s.focusedBlock == s.blockIndexByID(id) {
		s.ClearFocus()
	}
	s.persistEmbedState(id, st)
	s.requestRedraw()
}

func prepareEmbed(link, dir, root string, anchor pathScopeAnchor) preparedPathAction {
	res := resolveMarkdownLocalTarget(link, dir, root, anchor)
	act := prepareConfinedTargetAction(res, openFileEmbed, true)
	if act.kind != pathActionOpenClassified {
		if res.permErr || act.kind == pathActionPermissionDenied {
			return preparedPathAction{kind: pathActionPermissionDenied}
		}
		return preparedPathAction{kind: pathActionNotFound}
	}
	return act
}

func (s *Session) openEmbedTab(svc ui.Services, link string) {
	s.runPathAction(svc, func(dir, root string, anchor pathScopeAnchor, _ bool) preparedPathAction {
		return prepareEmbed(link, dir, root, anchor)
	})
}

func (s *Session) loadEmbed(id model.BlockID, st *fileEmbed) {
	host := s.host.(fileEmbedHost)
	statefulHost, hasStatefulHost := s.host.(StatefulFileEmbedHost)
	notePath := ""
	embedKey := ""
	if hasStatefulHost && s.persistsViewState() {
		notePath = s.notePath
		embedKey = s.embedStateKeyForBlock(id)
	}
	dir, root := s.mediaDir(), s.projectRootDir()
	anchor := s.pathScopeSnapshot(dir, root)
	st.loading = true
	go func() {
		act := prepareEmbed(st.link, dir, root, anchor)
		host.RunOnMain(func() {
			if s.fileEmbeds[id] != st || !st.open || s.blockIndexByID(id) < 0 {
				return
			}
			st.loading = false
			if act.kind == pathActionOpenClassified {
				if hasStatefulHost && notePath != "" && embedKey != "" {
					st.preview = statefulHost.NewFilePreviewWithState(notePath, embedKey, act.target)
				} else {
					st.preview = host.NewFilePreview(act.target)
				}
			}
			st.missing = st.preview == nil
			s.requestRedraw()
		})
	}()
}

func (s *Session) replaceEmbed(id model.BlockID, st *fileEmbed) {
	s.host.(fileEmbedHost).PickEmbedFile(func(path string) {
		if s.readOnly || s.fileEmbeds[id] != st || (!files.IsHTMLPath(path) && !files.IsPDFPath(path)) {
			return
		}
		i := s.blockIndexByID(id)
		if i < 0 || s.embedLink(&s.doc.Blocks[i]) != st.link {
			return
		}
		blocks := s.copyFileAssets([]string{path}, false, false)
		if len(blocks) != 1 || len(blocks[0].Spans) != 1 {
			if host, ok := s.host.(pathNotifyHost); ok {
				host.NotifyPathError(theme.Tr("无法导入所选文件", "Could not import the selected file"))
			}
			return
		}
		if s.sharedBlocks != nil {
			eachAsset(blocks[0], s.sharedBlocks.allow)
		}
		oldKey := s.embedStateKeyForBlock(id)
		s.pushUndo()
		b := &s.doc.Blocks[i]
		sp := b.Spans[0]
		if files.IsHTMLPath(sp.Text) || files.IsPDFPath(sp.Text) {
			sp.Text = blocks[0].Spans[0].Text
		}
		sp.Link = blocks[0].Spans[0].Link
		b.Spans = []model.Span{sp}
		b.Dirty = true
		b.CleanSource = ""
		nextSt := &fileEmbed{link: sp.Link, open: true, height: st.height}
		s.fileEmbeds[id] = nextSt
		s.migrateEmbedStateKey(oldKey, s.embedStateKeyForBlock(id), nextSt)
		s.markDirty()
		s.requestRedraw()
	})
}

func (s *Session) embedSwitch(c *ui.Context, id model.BlockID, link string, open bool) {
	active := 0
	if open {
		active = 1
	}
	if bui.SegmentedControlWithOptions(c, "embed-mode", &active, []bui.SegmentOption{
		{ID: "link", Label: theme.Tr("链接", "Link")}, {ID: "expand", Label: theme.Tr("展开", "Expand")},
	}, bui.SegmentedControlOptions{TrackHeight: theme.HeightCompact}) {
		s.toggleEmbed(id, link)
		c.Invalidate()
	}
}

func (s *Session) renderFileEmbed(c *ui.Context, line ui.Element, idx int, b *model.Block, link string, focused, hovered, readOnly, deleteArmed bool) {
	id := b.ID
	st := s.fileEmbeds[id]
	if st != nil && st.open && focused && s.focusPending && !readOnly {
		s.toggleEmbed(id, link)
		st = s.fileEmbeds[id]
	}
	if st == nil || !st.open {
		ui.Row(c.Key("file-link")).FillWidth().MinHeight(s.embedLinkRowHeight()).AlignItems(ui.Center).Padding(0, theme.Space8, 0, 0).Gap(theme.Space8).Children(func() {
			text := ui.Column(c.Key("file-link-text")).Grow(1).Shrink(1).MinWidth(0)

			text.Children(func() {
				s.renderRichTextBlock(c, line, idx, b, focused, hovered, readOnly, deleteArmed)
			})
			// Keep the link's text layout stable while the switch appears.
			ui.Row(c.Key("embed-actions")).Width(2*theme.HeightCompact*2 + theme.Space4).Shrink(0).Justify(ui.End).Children(func() {
				if hovered {
					s.embedSwitch(c, id, link, false)
				}
			})
		})
		return
	}
	if st.preview == nil && !st.loading && !st.missing {
		s.loadEmbed(id, st)
	}
	pal := theme.Ocean()
	radius := theme.RadiusMenuG
	card := ui.Column(c.Key("file-preview")).FillWidth().Radius(radius).ClipInset(0, 0, 0, 0, radius).Background(pal.Card).Opacity(1)
	if !card.Hovered() {
		st.active = false
	}
	border := pal.Hairline
	if st.active {
		border = pal.Accent.Alpha(0.55)
	}
	card.Border(1, border)
	card.Children(func() {
		ui.Row(c.Key("embed-title")).FillWidth().Height(embedTitleHeight).Padding(0, theme.Space8, 0, theme.Space12).AlignItems(ui.Center).Gap(theme.Space8).Children(func() {
			bui.FadeText(c.Key("name"), b.PlainText()).FontSize(theme.FontBody).FontWeight(theme.WeightControl).TextColor(pal.Text).Grow(1).MinWidth(0).Shrink(1)
			if st.missing {
				ui.Text(c, theme.Tr("文件不可用", "File unavailable")).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
				if !readOnly && bui.ActionButton(c, "relink", theme.Tr("重新选择", "Choose file"), nil, bui.ButtonSecondary, false).Clicked() {
					s.replaceEmbed(id, st)
				}
			} else {
				if st.preview != nil {
					if page, total := st.preview.Pages(); total > 0 {
						ui.Text(c, fmt.Sprintf("%d / %d", page, total)).FontSize(theme.FontSmall).TextColor(pal.TextSecondary)
					}
				}
				if bui.IconButton(c, icons.LinkOpen, bui.IconButtonOptions{ID: "open-tab", Tooltip: theme.Tr("在标签页打开", "Open in tab"), Size: theme.HeightCompact}).Clicked() {
					s.openEmbedTab(c.Services(), link)
				}
			}
			s.embedSwitch(c, id, link, true)
		})
		if st.missing || st != s.fileEmbeds[id] {
			return
		}
		ui.Box(c.Key("embed-content")).FillWidth().Height(s.scale(st.height)).Clip().Children(func() {
			if st.preview != nil {
				st.preview.Render(c)
			}
			if !st.active {
				cover := ui.Box(c.Key("activate")).Absolute().Left(0).Right(0).Top(0).Bottom(0).Label(theme.Tr("点击后在页面内滚动", "Click to scroll inside the preview")).Cursor(ui.CursorDefault)
				if cover.Clicked() {
					st.active = true
					c.Invalidate()
				}
			}
		})
		grip := ui.Box(c.Key("embed-height")).FillWidth().Height(14).Cursor(ui.CursorResizeNS).Focusable().Label(theme.Tr("拖动调整高度，双击恢复默认", "Drag to resize, double-click to reset"))
		if grip.Focused() {
			if c.Shortcut(0, ui.KeyDown) {
				st.height = min(maxEmbedHeight, st.height+20)
				s.persistEmbedState(id, st)
				c.Invalidate()
			}
			if c.Shortcut(0, ui.KeyUp) {
				st.height = max(minEmbedHeight, st.height-20)
				s.persistEmbedState(id, st)
				c.Invalidate()
			}
		}
		_, dy, held := grip.Dragged()
		if held {
			st.resizing = true
			if dy != 0 {
				st.height = max(minEmbedHeight, min(maxEmbedHeight, st.height+dy/s.scale(1)))
				c.Invalidate()
			}
		} else if st.resizing {
			st.resizing = false
			s.persistEmbedState(id, st)
		}
		if grip.DoubleClicked() {
			st.height = defaultEmbedHeight
			st.resizing = false
			s.persistEmbedState(id, st)
			c.Invalidate()
		}
		color := pal.TextSecondary
		if held || grip.Hovered() {
			color = pal.Accent
		}
		grip.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X + (r.W-theme.Space24)/2, Y: r.Y + (r.H-theme.Space4)/2, W: theme.Space24, H: theme.Space4}, color, theme.RadiusPill)
		})
	})
}
