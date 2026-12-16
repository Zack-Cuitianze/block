package modals

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"block/internal/feedback"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/theme"
	internalui "block/internal/ui"
)

// feedbackMedia is a picture of the thread or the composer, decoded off the
// UI thread.
type feedbackMedia struct {
	loading bool
	failed  bool
	img     ui.ImageSource
	w, h    float32
}

// feedbackShot is the region screenshot: the window is captured first, then
// the user drags a box over the note area and the box is cut from the capture.
// --- Sync ---

// StartFeedbackSync starts the loop that keeps the thread and its unread
// count fresh: every 20 seconds while the panel is open, else every minute
// once this device has ever sent feedback, so an author reply lights the
// titlebar dot soon after it lands.
func (m *Manager) StartFeedbackSync() {
	if m.fb.wake != nil {
		return
	}
	m.fb.wake = make(chan struct{}, 1)
	go m.feedbackSyncLoop(m.fb.wake)
}

func (m *Manager) pokeFeedbackSync() {
	if m.fb.wake == nil {
		return
	}
	select {
	case m.fb.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) feedbackSyncLoop(wake chan struct{}) {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
		case <-wake:
		}
		if feedback.Endpoint() != "" && (m.fb.panelOpen.Load() || feedback.HasOwner()) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			conv, err := feedback.LoadConversation(ctx)
			cancel()
			m.postFeedback(func() { m.applyFeedbackConversation(conv, err) })
		}
		next := time.Minute
		if m.fb.panelOpen.Load() {
			next = 20 * time.Second
		}
		timer.Reset(next)
	}
}

func (m *Manager) applyFeedbackConversation(conv feedback.Conversation, err error) {
	fb := &m.fb
	if err != nil {
		if !fb.convLoaded {
			fb.convFailed = true
		}
		files.LogWarnf("feedback conversation load failed: %v", err)
		return
	}
	// An ongoing thread already gave the author a log, so replies start
	// with it off; only the first message attaches it by default.
	if !fb.convLoaded && len(conv.Messages) > 0 && !fb.updaterMode {
		fb.includeLog = false
	}
	fb.convLoaded, fb.convFailed = true, false
	known := make(map[string]bool, len(conv.Messages))
	for _, msg := range conv.Messages {
		known[msg.ID] = true
	}
	kept := fb.echo[:0]
	for _, msg := range fb.echo {
		if !known[msg.ID] {
			kept = append(kept, msg)
		}
	}
	fb.echo = kept
	if n := len(conv.Messages) + len(fb.echo); n != fb.lastCount {
		fb.lastCount = n
		fb.scrollToEnd = true
	}
	fb.conv = conv
	if m.feedbackOpen {
		m.markFeedbackRead()
	}
}

// PreviewFeedbackConversation shows conv as the thread without the service,
// for offscreen snapshots.
func (m *Manager) PreviewFeedbackConversation(conv feedback.Conversation) {
	m.applyFeedbackConversation(conv, nil)
}

// markFeedbackRead clears the unread count here at once and tells the
// service in the background.
func (m *Manager) markFeedbackRead() {
	fb := &m.fb
	if fb.conv.UnreadCount == 0 || fb.markingRead || len(fb.conv.Messages) == 0 {
		return
	}
	last := fb.conv.Messages[len(fb.conv.Messages)-1].ID
	fb.conv.UnreadCount = 0
	fb.markingRead = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := feedback.MarkRead(ctx, last)
		cancel()
		m.postFeedback(func() {
			fb.markingRead = false
			if err != nil {
				files.LogWarnf("feedback mark read failed: %v", err)
			}
		})
	}()
}

// FeedbackUnread reports whether the author replied since the panel was
// last open.
func (m *Manager) FeedbackUnread() bool {
	return !m.feedbackOpen && m.fb.conv.UnreadCount > 0
}

func (m *Manager) feedbackMessages() []feedback.Message {
	if len(m.fb.echo) == 0 {
		return m.fb.conv.Messages
	}
	out := make([]feedback.Message, 0, len(m.fb.conv.Messages)+len(m.fb.echo))
	out = append(out, m.fb.conv.Messages...)
	return append(out, m.fb.echo...)
}

func (m *Manager) feedbackMediaFor(key string, load func() ([]byte, error)) *feedbackMedia {
	if m.fb.media == nil {
		m.fb.media = map[string]*feedbackMedia{}
	}
	if med, ok := m.fb.media[key]; ok {
		return med
	}
	med := &feedbackMedia{loading: true}
	m.fb.media[key] = med
	go func() {
		data, err := load()
		var src ui.ImageSource
		if err == nil {
			src, err = ui.DecodeImage(data)
		}
		m.postFeedback(func() {
			med.loading = false
			if err != nil {
				med.failed = true
				return
			}
			med.img = src
			med.w, med.h = ui.ImageSize(src)
		})
	}()
	return med
}

// --- Panel ---

// RenderFeedbackPanel draws the feedback chat below the dock's header;
// padTop clears a header that floats over the content.
func (m *Manager) RenderFeedbackPanel(c *ui.Context, padTop float32) {
	if m.fb.view == feedbackViewLog {
		m.renderFeedbackLogPane(c, padTop)
		return
	}
	pad := theme.Space12
	if theme.GlassShellEnabled() {
		pad = theme.GlassShellPad
	}
	if m.fb.scrollToEnd {
		m.fb.chatScroll.Y = math.MaxFloat32
		m.fb.scrollToEnd = false
	}
	list := internalui.Scroll(c.Key("feedback-chat-scroll"), &m.fb.chatScroll).Column().
		Grow(1).MinHeight(0).FillWidth()
	internalui.ScrollEdgeFade(list, &m.fb.chatScroll, 0)
	list.Children(func() {
		ui.Column(c.Key("feedback-chat-list")).FillWidth().MinWidth(0).
			Padding(padTop+theme.Space8, pad, theme.Space12, pad).Gap(theme.Space10).
			Children(func() { m.renderFeedbackThread(c) })
	})
	m.renderFeedbackComposer(c, pad)
}

func (m *Manager) renderFeedbackThread(c *ui.Context) {
	pal := theme.Ocean()
	msgs := m.feedbackMessages()
	if len(msgs) == 0 && m.fb.sender == nil {
		if !m.fb.convLoaded && !m.fb.convFailed && feedback.Endpoint() != "" {
			ui.Box(c.Key("feedback-chat-loading")).FillWidth().Padding(theme.Space24, 0).Center().Children(func() {
				ui.Spinner(c).FontSize(theme.FontTitle).TextColor(pal.TextSecondary)
			})
			return
		}
		ui.Column(c.Key("feedback-empty")).FillWidth().Padding(theme.Space24, theme.Space8).
			Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
			icons.Draw(c, icons.MessageSquare, 28, pal.DuoIconColors(pal.TextSecondary))
			internalui.EmptyHeading(c, theme.Tr("直接跟作者说", "Talk to the author"))
			internalui.EmptyLead(c, theme.Tr("截图和日志可以一起发，作者的回复会出现在这里。",
				"Send screenshots and logs along. The author's replies show up here.")).TextAlign(ui.Center)
		})
		return
	}
	var prev time.Time
	for i, msg := range msgs {
		t := msg.Time().Local()
		if i == 0 || t.Sub(prev) > 15*time.Minute {
			ui.Text(c.Key("feedback-time-"+msg.ID), feedbackTimeLabel(t)).FontSize(theme.FontMeta).
				FixedLineHeight(theme.LineMeta).TextColor(pal.TextSecondary).AlignSelf(ui.Center).SingleLine()
		}
		prev = t
		if msg.Recalled {
			ui.Text(c.Key("feedback-msg-"+msg.ID), theme.Tr("作者撤回了一条消息", "The author recalled a message")).
				FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.TextSecondary).
				AlignSelf(ui.Center).SingleLine()
			continue
		}
		if msg.Role == feedback.RoleAuthor {
			m.renderFeedbackAuthorMessage(c, msg)
		} else {
			m.renderFeedbackUserMessage(c, msg)
		}
	}
	if m.fb.sender != nil {
		m.renderFeedbackPending(c, m.fb.sender.Snapshot())
	}
}

func feedbackTimeLabel(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return theme.Tr("今天 ", "Today ") + t.Format("15:04")
	case y1 == y2 && now.Sub(t) < 48*time.Hour && now.AddDate(0, 0, -1).Day() == d2:
		return theme.Tr("昨天 ", "Yesterday ") + t.Format("15:04")
	case y1 == y2:
		return fmt.Sprintf(theme.Tr("%d月%d日 %s", "%[1]d/%[2]d %[3]s"), int(m2), d2, t.Format("15:04"))
	}
	return t.Format("2006-01-02 15:04")
}

func feedbackUserBubble(c *ui.Context, key, text string) {
	pal := theme.Ocean()
	bubble := ui.Box(c.Key(key)).MaxWidthPercent(theme.AIChatBubbleMaxPct).Padding(theme.Space8, theme.Space12)
	if theme.GlassShellEnabled() {
		internalui.GlassUserBubbleSurface(bubble)
		if theme.GlassUsesOpaqueSurface(c.Preferences()) {
			bubble.Background(pal.Glass(false).AIUserBubbleBG.Over(pal.Sidebar))
		}
	} else {
		bubble.Radius(theme.RadiusXL).Background(pal.AISurface().UserBubbleBG)
	}
	bubble.Children(func() {
		ui.Text(c, text).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
	})
}

func (m *Manager) renderFeedbackUserMessage(c *ui.Context, msg feedback.Message) {
	ui.Column(c.Key("feedback-msg-" + msg.ID)).FillWidth().MinWidth(0).AlignItems(ui.End).Gap(theme.Space6).
		Transition(internalui.CascadeRowTransition(0)).Children(func() {
		m.renderFeedbackMessageFiles(c, msg, ui.End)
		if strings.TrimSpace(msg.Message) != "" {
			feedbackUserBubble(c, "feedback-msg-text-"+msg.ID, msg.Message)
		}
	})
}

func (m *Manager) renderFeedbackAuthorMessage(c *ui.Context, msg feedback.Message) {
	pal := theme.Ocean()
	ui.Column(c.Key("feedback-msg-" + msg.ID)).FillWidth().MinWidth(0).AlignItems(ui.Start).Gap(theme.Space6).
		Transition(internalui.CascadeRowTransition(0)).Children(func() {
		if strings.TrimSpace(msg.Message) != "" {
			bubble := ui.Box(c.Key("feedback-msg-text-"+msg.ID)).MaxWidthPercent(theme.AIChatBubbleMaxPct).
				Padding(theme.Space8, theme.Space12)
			if theme.GlassShellEnabled() {
				internalui.GroupCardSurface(bubble)
			} else {
				bubble.Radius(theme.RadiusXL).Background(pal.Paper).Border(1, pal.Hairline)
			}
			internalui.Probe(bubble, "feedback-author-message")
			bubble.Children(func() {
				ui.Text(c, msg.Message).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text)
			})
		}
		m.renderFeedbackMessageFiles(c, msg, ui.Start)
	})
}

func (m *Manager) renderFeedbackMessageFiles(c *ui.Context, msg feedback.Message, align ui.Align) {
	if len(msg.Files) == 0 {
		return
	}
	ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(align).Children(func() {
		for _, f := range msg.Files {
			if f.Kind == "image" && f.Index >= 0 {
				m.renderFeedbackRemoteImage(c, msg.ID, f)
				continue
			}
			feedbackFileChip(c, "feedback-file-"+msg.ID+"-"+strconv.Itoa(f.Index), f)
		}
	})
}

func feedbackFileChip(c *ui.Context, key string, f feedback.MessageFile) {
	pal := theme.Ocean()
	glyph := feedbackAttachmentIcon(feedbackKindOf(f.Kind), f.Name)
	label := f.Name
	if f.Kind == "log" {
		glyph = icons.ShieldCheck
		label = theme.Tr("已附诊断日志", "Diagnostic log attached")
	}
	chip := ui.Row(c.Key(key)).Height(theme.HeightCompact).MaxWidthPercent(theme.AIChatBubbleMaxPct).MinWidth(0).
		PaddingX(theme.Space10).Gap(theme.Space6).AlignItems(ui.Center).Radius(theme.RadiusPill)
	if theme.GlassShellEnabled() {
		chip.Background(pal.Hover)
	} else {
		chip.Background(pal.Shell)
	}
	chip.Children(func() {
		icons.Draw(c, glyph, theme.IconMicro, pal.DuoIconColors(pal.TextSecondary))
		ui.Text(c, label).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.TextSecondary).
			SingleLine().Ellipsis("…").TruncateMiddle().Shrink(1).MinWidth(0)
	})
}

func feedbackKindOf(kind string) feedback.Kind {
	switch kind {
	case "image":
		return feedback.KindImage
	case "video":
		return feedback.KindVideo
	}
	return feedback.KindFile
}

func (m *Manager) renderFeedbackRemoteImage(c *ui.Context, messageID string, f feedback.MessageFile) {
	key := messageID + "/" + strconv.Itoa(f.Index)
	med := m.feedbackMediaFor(key, func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return feedback.FetchMedia(ctx, messageID, f.Index, feedback.MaxImageBytes)
	})
	if feedbackImageThumb(c, "feedback-img-"+key, f.Name, med, 180, 220) && med.img != nil {
		m.fb.lightboxKey = key
		m.fb.lightbox = internalui.LightboxState{Open: true, FitMode: true}
	}
}

// feedbackImageThumb draws a picture scaled into maxW×maxH (a placeholder
// while it loads) and reports a click on it.
func feedbackImageThumb(c *ui.Context, key, name string, med *feedbackMedia, maxW, maxH float32) bool {
	pal := theme.Ocean()
	w, h := maxW, maxH*0.6
	if med.img != nil && med.w > 0 && med.h > 0 {
		w = min(maxW, med.w)
		h = w * med.h / med.w
		if h > maxH {
			h = maxH
			w = h * med.w / med.h
		}
	}
	btn := ui.ButtonBase(c.Key(key)).Size(w, h).Shrink(0).Radius(theme.RadiusMD).Clip().
		Background(pal.Shell).Label(name)
	if med.img != nil {
		btn.Cursor(ui.CursorPointer)
	}
	btn.Children(func() {
		switch {
		case med.img != nil:
			ui.Image(c, med.img).Size(w, h).Fit(ui.Cover)
		case med.failed:
			ui.Box(c).Size(w, h).Center().Children(func() {
				icons.Draw(c, icons.Image, theme.IconRow, pal.DuoIconColors(pal.TextSecondary))
			})
		default:
			ui.Box(c).Size(w, h).Center().Children(func() {
				ui.Spinner(c).FontSize(theme.FontBody).TextColor(pal.TextSecondary)
			})
		}
	})
	return btn.Clicked()
}

func (m *Manager) renderFeedbackPending(c *ui.Context, snap feedback.Snapshot) {
	pal := theme.Ocean()
	failed := snap.Phase == feedback.PhaseFailed
	ui.Column(c.Key("feedback-pending")).FillWidth().MinWidth(0).AlignItems(ui.End).Gap(theme.Space6).
		Transition(internalui.CascadeRowTransition(0)).Children(func() {
		for i, a := range m.fb.sendAtts {
			feedbackFileChip(c, "feedback-pending-att-"+a.ID, feedback.MessageFile{Index: i, Name: a.Name, Kind: feedbackKindName(a.Kind)})
		}
		if m.fb.sendLog {
			feedbackFileChip(c, "feedback-pending-log", feedback.MessageFile{Name: "block.log", Kind: "log"})
		}
		feedbackUserBubble(c, "feedback-pending-text", m.fb.sendText)
		if !failed {
			ui.Spinner(c).FontSize(theme.FontMeta).TextColor(pal.TextSecondary)
			return
		}
		feedbackBand(c, "feedback-send-error", feedbackSendErrorText(snap.Err), true, nil)
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			if internalui.BtnBack(c, "feedback-send-back", internalui.PresetOptions{
				Label:  theme.Tr("撤回编辑", "Edit again"),
				Style:  internalui.StyleRef(internalui.ButtonSecondary),
				Height: theme.HeightCompact,
			}).Clicked() {
				m.backToFeedbackForm()
			}
			if feedbackRetryable(snap.Err) {
				if internalui.BtnRetry(c, "feedback-send-retry", internalui.PresetOptions{
					Style:  internalui.StyleRef(internalui.ButtonPrimary),
					Height: theme.HeightCompact,
				}).Clicked() {
					m.fb.failToasted = false
					m.fb.sender.Retry()
				}
			}
		})
	})
}

// --- Composer ---

func (m *Manager) renderFeedbackComposer(c *ui.Context, pad float32) {
	pal := theme.Ocean()
	fb := &m.fb
	glass := theme.GlassShellEnabled()
	outer := ui.Column(c.Key("feedback-composer-outer")).FillWidth().MinWidth(0).Shrink(0).
		Padding(theme.Space4, pad, pad, pad).Gap(theme.Space8)
	outer.Children(func() {
		total := feedback.TotalBytes(fb.attachments)
		switch {
		case m.feedbackErr != "":
			feedbackBand(c, "feedback-error", m.feedbackErr, true, nil)
		case m.feedbackOverLimit() > 0:
			feedbackBand(c, "feedback-limit", fmt.Sprintf(theme.Tr(
				"视频最大 %s，其他文件最大 %s。把录屏剪短到出问题的那几秒再试。",
				"Videos up to %s, other files up to %s. Trim the recording to the few seconds that show the problem."),
				feedback.FormatBytes(feedback.MaxVideoBytes), feedback.FormatBytes(feedback.MaxFileBytes)), true, func() {
				if internalui.BtnDelete(c, "feedback-remove-over", internalui.PresetOptions{
					Label:  theme.Tr("移除超限项", "Remove oversized"),
					Style:  internalui.StyleRef(internalui.ButtonSecondary),
					Height: theme.HeightCompact,
				}).Clicked() {
					m.removeFeedbackOverLimit()
				}
			})
		case total > feedback.MaxTotalBytes:
			feedbackBand(c, "feedback-limit", fmt.Sprintf(theme.Tr(
				"附件合计最多 %s，现在是 %s。移除一些再发。",
				"Attachments can total %s; these total %s. Remove some to send."),
				feedback.FormatBytes(feedback.MaxTotalBytes), feedback.FormatBytes(total)), true, nil)
		case fb.notice != "":
			feedbackBand(c, "feedback-notice", fb.notice, false, nil)
		}

		shell := ui.Column(c.Key("feedback-composer")).FillWidth().MinWidth(0).Padding(theme.Space12).Gap(theme.Space8)
		if glass {
			internalui.GlassAIInputSurface(shell, shell.FocusWithin())
		} else {
			shell.Radius(theme.RadiusXL).Background(pal.AISurface().ComposerBG)
		}
		if dropped := shell.DroppedFiles(); len(dropped) > 0 {
			m.addFeedbackFiles(dropped)
		}
		shell.Children(func() {
			if len(fb.attachments) > 0 || len(fb.pending) > 0 {
				ui.Row(c.Key("feedback-composer-atts")).FillWidth().MinWidth(0).Gap(theme.Space6).Wrap().Children(func() {
					for _, a := range fb.attachments {
						m.renderFeedbackComposerAtt(c, a)
					}
					if len(fb.pending) > 0 {
						ui.Box(c.Key("feedback-att-pending")).Size(64, 44).Radius(theme.RadiusSM).Background(pal.Shell).Center().Children(func() {
							ui.Spinner(c).FontSize(theme.FontBody).TextColor(pal.Accent)
						})
					}
				})
			}

			ph := theme.Tr("说说遇到的问题或想法", "Describe a problem or an idea")
			if len(fb.conv.Messages) > 0 || len(fb.echo) > 0 {
				ph = theme.Tr("回复作者", "Reply to the author")
			}
			in := ui.TextAreaBase(c.Key("feedback-message"), &m.feedbackMessage).
				FillWidth().MinWidth(0).Lines(1, 8).Padding(0).
				FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).TextColor(pal.Text).CaretColor(pal.Accent).
				Placeholder(ph).PlaceholderColor(pal.Placeholder).Label(theme.Tr("反馈内容", "Feedback message"))
			internalui.AutoHideScrollbars(c, in)
			internalui.Probe(in, "feedback-message")
			svc := c.Services()
			in.OnPaste(func(string) bool { return m.handleFeedbackPaste(svc) })
			internalui.InputEditMenu(in)
			in.OnTextKey(internalui.WithHostChords(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEnter || k.Mods != 0 {
					return false
				}
				m.feedbackMessage = k.Text()
				if m.feedbackCanSend() {
					m.submitFeedback()
					k.SetText(m.feedbackMessage)
				}
				return true
			}))
			if in.Changed() {
				m.feedbackErr = ""
				m.persistFeedbackDraft()
			}

			full := len(fb.attachments)+len(fb.pending) >= feedback.MaxAttachments
			ui.Row(c.Key("feedback-composer-actions")).FillWidth().MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				attach := internalui.IconButton(c, icons.Paperclip, internalui.IconButtonOptions{
					ID:           "feedback-add-file",
					Label:        theme.Tr("添加图片或文件", "Add images or files"),
					Tooltip:      theme.Tr("添加图片或文件", "Add images or files"),
					TooltipAbove: true,
					Size:         theme.AIComposerActionSize,
					IconSize:     theme.IconInline,
					Disabled:     full,
				})
				if glass {
					internalui.GlassControlSurface(attach, !full && attach.Hovered(), !full && attach.Pressed(), false)
				}
				if attach.Clicked() {
					m.pickFeedbackFiles(false)
				}
				canSend := m.feedbackCanSend()
				send := internalui.SendButton(c, internalui.SendButtonOptions{
					ID:      "feedback-send",
					Label:   theme.Tr("发送", "Send"),
					Enabled: canSend,
				})
				internalui.TrackClick(send, "feedback-send", !canSend)
				if send.Clicked() && canSend {
					m.submitFeedback()
				}
			})
		})

		m.renderFeedbackLogStrip(c)
	})
}

// renderFeedbackLogStrip pairs the privacy commitment, direct log inspection
// link with exact size, and an explicit switch right below the composer so
// users know what is masked and can inspect every line before sending.
func (m *Manager) renderFeedbackLogStrip(c *ui.Context) {
	pal := theme.Ocean()
	fb := &m.fb
	hasLog := len(fb.log.Lines) > 0
	logOn := fb.includeLog && hasLog

	ui.Row(c.Key("feedback-log-strip")).FillWidth().MinWidth(0).Padding(0, theme.Space4, 0, theme.Space2).
		Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
		btn := ui.ButtonBase(c.Key("feedback-log-view")).Grow(1).MinWidth(0).Height(theme.HeightCompact).
			Padding(0, theme.Space6, 0, theme.Space6).Gap(theme.Space6).AlignItems(ui.Center).
			Radius(theme.RadiusSM).Disabled(!hasLog).DimDisabled(false).
			Label(theme.Tr("查看将要发送的日志", "View the log that will be sent"))
		if hasLog {
			btn.Cursor(ui.CursorPointer)
		}
		hovered, pressed := hasLog && btn.Hovered(), hasLog && btn.Pressed()
		bg := ui.Transparent
		if pressed {
			bg = pal.Selected
		} else if hovered {
			bg = pal.Hover
		}
		internalui.AnimateSurfaceColors(btn, bg, ui.Transparent, false)
		internalui.Probe(btn, "feedback-log-view")
		internalui.TrackClick(btn, "feedback-log-view", !hasLog)
		if hasLog {
			internalui.RichTooltip(c, btn, internalui.TooltipSpec{
				Placement: internalui.TooltipAbove,
				Rows: []internalui.TooltipRow{{
					Trigger: theme.Tr("点击查看将要发送的日志", "Inspect the log before sending"),
					Detail: theme.Tr("用户名、路径、标题、密钥与邮箱均已打码，从不含笔记正文、AI 对话与剪贴板。",
						"Names, paths, titles, keys and emails are masked. Never includes note text, AI chats or clipboard."),
				}},
			})
		}
		iconFG, labelFG := pal.TextSecondary, pal.TextSecondary
		if logOn {
			iconFG, labelFG = pal.Accent, pal.Text
		}
		viewFG := pal.TextSecondary
		if hovered {
			viewFG = pal.Text
		}
		btn.Children(func() {
			icons.Draw(c, icons.ShieldCheck, theme.IconInline, pal.DuoIconColors(iconFG))
			ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, theme.Tr("附带脱敏日志", "Masked log")).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightControl).TextColor(labelFG).SingleLine().Shrink(0)
				ui.Text(c, theme.Tr("· 不含笔记", "· No notes")).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
			if hasLog {
				ui.Row(c).Shrink(0).Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
					ui.Text(c, theme.Tr("查看", "View")).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(viewFG).SingleLine()
					icons.Draw(c, icons.ChevronRight, theme.IconMicro, pal.MonoIconColors(viewFG))
				})
			}
		})
		if btn.Clicked() && hasLog {
			fb.view = feedbackViewLog
		}
		internalui.SwitchWithOptions(c, internalui.SwitchOptions{
			ID:       "feedback-log-check",
			Label:    theme.Tr("附带脱敏日志", "Attach masked log"),
			Value:    &fb.includeLog,
			Size:     internalui.SwitchCompact,
			Disabled: !hasLog,
		})
	})
}

func (m *Manager) renderFeedbackComposerAtt(c *ui.Context, a feedback.Attachment) {
	pal := theme.Ocean()
	over := a.OverLimit()
	box := ui.Box(c.Key("feedback-att-" + a.ID)).Shrink(0).Transition(internalui.CascadeRowTransition(0))
	box.Children(func() {
		if a.Kind == feedback.KindImage {
			path := a.UploadPath
			med := m.feedbackMediaFor("local/"+a.ID, func() ([]byte, error) {
				st, err := os.Stat(path)
				if err != nil {
					return nil, err
				}
				if st.Size() > feedback.MaxImageBytes {
					return nil, fmt.Errorf("feedback: preview too large")
				}
				return os.ReadFile(path)
			})
			tw, th := float32(64), float32(44)
			if med.img != nil && med.w > 0 && med.h > 0 {
				tw = min(max(th*med.w/med.h, th), 2*th+th/4)
			}
			thumb := ui.Box(c).Size(tw, th).Radius(theme.RadiusSM).Clip().Background(pal.Shell).Border(1, pal.Hairline)
			if over {
				thumb.Border(1.5, pal.Danger)
			}
			thumb.Children(func() {
				if med.img != nil {
					ui.Image(c, med.img).Size(tw, th).Fit(ui.Cover)
				}
			})
		} else {
			chip := ui.Row(c).Height(44).MaxWidth(180).PaddingX(theme.Space10).Gap(theme.Space6).
				AlignItems(ui.Center).Radius(theme.RadiusSM).Background(pal.Shell)
			if over {
				chip.Background(pal.DangerSurface)
			}
			chip.Children(func() {
				icons.Draw(c, feedbackAttachmentIcon(a.Kind, a.Name), theme.IconMicro, pal.DuoIconColors(pal.TextSecondary))
				ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, a.Name).FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).TextColor(pal.Text).
						SingleLine().Ellipsis("…").TruncateMiddle()
					color := pal.TextSecondary
					if over {
						color = pal.MenuDangerFG
					}
					if a.Kind == feedback.KindVideo && a.Duration > 0 {
						tagTone := internalui.TagNeutral
						if over {
							tagTone = internalui.TagDanger
						}
						ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).MinWidth(0).Children(func() {
							internalui.SemanticTag(c, internalui.TagOptions{
								Label:   feedback.FormatDuration(a.Duration),
								Tone:    tagTone,
								Mono:    true,
								Compact: true,
							})
							feedbackMeta(c, feedback.FormatBytes(a.Bytes), color)
						})
					} else {
						feedbackMeta(c, feedback.FormatBytes(a.Bytes), color)
					}
				})
			})
		}
		ui.Box(c).Absolute().Top(-6).Right(-6).Children(func() {
			rm := internalui.IconButton(c, icons.Close, internalui.IconButtonOptions{
				ID:         "feedback-att-remove-" + a.ID,
				Label:      fmt.Sprintf(theme.Tr("移除 %s", "Remove %s"), a.Name),
				Size:       18,
				IconSize:   10,
				Radius:     theme.RadiusPill,
				CardBorder: true,
			})
			if rm.Clicked() {
				delete(m.fb.media, "local/"+a.ID)
				m.removeFeedbackAttachment(a.ID)
			}
		})
	})
}

// --- Log preview ---

func (m *Manager) renderFeedbackLogPane(c *ui.Context, padTop float32) {
	pal := theme.Ocean()
	fb := &m.fb
	pad := theme.Space12
	if theme.GlassShellEnabled() {
		pad = theme.GlassShellPad
	}
	ui.Column(c.Key("feedback-logview")).FillWidth().Grow(1).MinHeight(0).
		Padding(padTop+theme.Space4, pad, pad, pad).Gap(theme.Space10).
		Transition(internalui.SurfaceStageTransition()).Children(func() {
		privacy := ui.Row(c.Key("feedback-log-privacy")).FillWidth().MinWidth(0).
			Padding(theme.Space10, theme.Space12).Gap(theme.Space10).AlignItems(ui.Start).
			Radius(theme.RadiusMD)
		if theme.GlassShellEnabled() {
			privacy.Background(pal.Hover)
		} else {
			privacy.Background(pal.HintBand).Border(1, pal.Hairline)
		}
		privacy.Children(func() {
			ui.Box(c).Padding(theme.Space2, 0, 0, 0).Shrink(0).Children(func() {
				icons.Draw(c, icons.ShieldCheck, theme.IconRow, pal.DuoIconColors(pal.Accent))
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space2).Children(func() {
				ui.Text(c, theme.Tr("不含笔记正文、AI 对话与剪贴板内容",
					"Never includes note text, AI chats, or clipboard")).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					FontWeight(theme.WeightControl).TextColor(pal.Text).FillWidth().MinWidth(0)
				ui.Text(c, theme.Tr("用户名、路径、标题、密钥、邮箱与网址已替换为打码标签，以下就是将要发送的全部内容。",
					"User names, paths, titles, keys, emails, and URLs are replaced with mask tags. Everything below is all that will be sent.")).
					FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary).FillWidth().MinWidth(0)
			})
		})
		box := internalui.Scroll(c.Key("feedback-log-lines"), &fb.logScroll).Column().FillWidth().MinWidth(0).
			Grow(1).MinHeight(0).Padding(theme.Space8, theme.Space10)
		if theme.GlassShellEnabled() {
			internalui.GroupCardSurface(box)
		} else {
			box.Radius(theme.RadiusMD).Background(pal.Shell).Border(1, pal.Hairline)
		}
		box.Children(func() {
			for _, line := range fb.log.Lines {
				feedbackLogLine(c, line)
			}
		})
		ui.Row(c.Key("feedback-log-footer")).FillWidth().MinWidth(0).Gap(theme.Space12).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(theme.Space8).AlignItems(ui.Center).Children(func() {
				internalui.SwitchWithOptions(c, internalui.SwitchOptions{
					ID:    "feedback-log-include",
					Label: theme.Tr("随反馈附带", "Include with report"),
					Value: &fb.includeLog,
					Size:  internalui.SwitchCompact,
				})
				toggleLabel := theme.Tr("随反馈附带", "Include with report")
				if !fb.includeLog {
					toggleLabel = theme.Tr("暂不附带", "Not included")
				}
				ui.Text(c, toggleLabel).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
			copied := time.Since(fb.copiedAt) < 1500*time.Millisecond
			label, glyph := theme.Tr("复制", "Copy"), icons.Copy
			if copied {
				label, glyph = theme.Tr("已复制", "Copied"), icons.Check
			}
			if internalui.ActionButton(c, "feedback-log-copy", label, &glyph, internalui.ButtonSecondary, false).Clicked() {
				c.Services().WriteClipboard(fb.log.Text)
				fb.copiedAt = time.Now()
				time.AfterFunc(1600*time.Millisecond, m.requestRedraw)
			}
		})
	})
}

// --- Overlays: picture viewer and pasted images ---

func (m *Manager) renderFeedbackOverlays(c *ui.Context) {
	if m.fb.lightbox.Open {
		m.renderFeedbackLightbox(c)
	}
}

// handleFeedbackPaste turns a pasted file list or bitmap into attachments.
// It reports false for ordinary text so the input pastes it as usual.
func (m *Manager) handleFeedbackPaste(svc ui.Services) bool {
	if data := svc.ReadClipboardData(transfer.FileList); len(data.Items()) > 0 {
		if paths, _ := data.Files(); len(paths) > 0 {
			files.LogActionf("feedback paste files=%d", len(paths))
			m.addFeedbackFiles(paths)
			return true
		}
	}
	// Browsers can put an image and its URL on the clipboard together.
	data := svc.ReadClipboardData(transfer.PNG, "image/jpeg", "image/webp", "image/gif")
	for _, f := range []struct {
		format transfer.Format
		ext    string
	}{{transfer.PNG, "png"}, {"image/jpeg", "jpg"}, {"image/webp", "webp"}, {"image/gif", "gif"}} {
		if raw, err := data.Read(f.format); err == nil && len(raw) > 0 {
			files.LogActionf("feedback paste image=%s bytes=%d", f.ext, len(raw))
			m.addFeedbackImageBytes(raw, f.ext)
			return true
		}
	}
	return false
}

func (m *Manager) addFeedbackImageBytes(raw []byte, ext string) {
	fb := &m.fb
	fb.notice = ""
	m.feedbackErr = ""
	if len(fb.attachments)+len(fb.pending) >= feedback.MaxAttachments {
		fb.notice = fmt.Sprintf(theme.Tr("最多 %d 个附件。", "Up to %d attachments."), feedback.MaxAttachments)
		return
	}
	token := "paste:" + strconv.FormatInt(time.Now().UnixNano(), 36)
	fb.pending = append(fb.pending, token)
	go func() {
		att, err := feedback.PastedImage(raw, ext)
		m.postFeedback(func() {
			for i, p := range fb.pending {
				if p == token {
					fb.pending = append(fb.pending[:i], fb.pending[i+1:]...)
					break
				}
			}
			if err != nil {
				files.LogWarnf("feedback pasted image rejected: ext=%s bytes=%d err=%v", ext, len(raw), err)
				fb.notice = theme.Tr("这张图片读不了，没有加入。", "That image could not be read and was not added.")
				return
			}
			fb.attachments = append(fb.attachments, att)
		})
	}()
}

func (m *Manager) renderFeedbackLightbox(c *ui.Context) {
	med := m.fb.media[m.fb.lightboxKey]
	if med == nil || med.img == nil {
		m.fb.lightbox.Open = false
		return
	}
	items := []internalui.LightboxItem{{
		ID:      m.fb.lightboxKey,
		Name:    theme.Tr("图片", "Image"),
		IsImage: true,
		Image:   med.img,
		ImageW:  int(med.w),
		ImageH:  int(med.h),
	}}
	internalui.RenderLightbox(c, "feedback-lightbox", &m.fb.lightbox, items, internalui.LightboxCallbacks{
		OnClose: func() { m.fb.lightbox.Open = false },
	})
}
