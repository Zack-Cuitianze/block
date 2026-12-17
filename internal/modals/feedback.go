package modals

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"block/internal/feedback"
	"block/internal/files"
	"block/internal/icons"
	"block/internal/model"
	"block/internal/theme"
	internalui "block/internal/ui"
	"block/internal/updater"
)

// Feedback is a chat with the author in the right-hand dock: the thread the
// service keeps for this device, the report being sent as a pending bubble,
// and a composer that takes text, pasted or picked files and the masked log.

const (
	feedbackLogLines         = 300
	feedbackTileSize float32 = 32
)

type feedbackView uint8

const (
	feedbackViewForm feedbackView = iota
	feedbackViewLog
)

// feedbackUI is the dialog state beyond the text draft: attachments, the
// diagnostic log choice and the upload in flight. Attachments live for the
// session only; the text draft is what persists.
type feedbackUI struct {
	view        feedbackView
	attachments []feedback.Attachment
	pending     []string // paths being probed / compressed
	notice      string   // why some picked files were not added
	includeLog  bool
	log         files.DiagnosticLog
	logScroll   ui.ScrollState
	copiedAt    time.Time

	sender        *feedback.Sender
	sendContact   string
	sendText      string                // message of the report in flight, shown as a pending bubble
	sendAtts      []feedback.Attachment // attachments the report in flight owns
	sendLog       bool
	failToasted   bool
	lastRequestID string // reused when resending identical content after cancel
	lastSubmitKey string

	// The thread with the author, refreshed by the sync loop.
	conv        feedback.Conversation
	convLoaded  bool
	convFailed  bool
	echo        []feedback.Message // sent here, not yet in conv
	markingRead bool
	chatScroll  ui.ScrollState
	scrollToEnd bool
	lastCount   int
	media       map[string]*feedbackMedia
	lightbox    internalui.LightboxState
	lightboxKey string
	panelOpen   atomic.Bool
	wake        chan struct{}

	// Isolated state when opened from the updater diagnostics feedback flow so
	// ordinary user feedback drafts and personal attachments are never clobbered
	// or accidentally attached.
	updaterMode         bool
	updaterDraftMsg     string
	stashedAttachments  []feedback.Attachment
	stashedIncludeLog   bool
	stashedIncludeSaved bool

	mu    sync.Mutex
	inbox []func() // worker results, applied on the UI thread by pumpFeedback
}

// postFeedback hands a worker's result to the UI thread.
func (m *Manager) postFeedback(fn func()) {
	m.fb.mu.Lock()
	m.fb.inbox = append(m.fb.inbox, fn)
	m.fb.mu.Unlock()
	m.requestRedraw()
}

// pumpFeedback applies worker results and settles an upload that finished,
// whether or not the dialog is showing. It runs every frame.
func (m *Manager) pumpFeedback() {
	m.fb.mu.Lock()
	inbox := m.fb.inbox
	m.fb.inbox = nil
	m.fb.mu.Unlock()
	for _, fn := range inbox {
		fn()
	}
	s := m.fb.sender
	if s == nil {
		return
	}
	switch s.Snapshot().Phase {
	case feedback.PhaseDone:
		m.finishFeedbackSent(s.ReportID())
		if !m.feedbackOpen && m.FeedbackNoticeFn != nil {
			m.FeedbackNoticeFn(theme.Tr("反馈已发送，谢谢你", "Feedback sent, thank you"), "success")
		}
	case feedback.PhaseFailed:
		if !m.feedbackOpen && !m.fb.failToasted && m.FeedbackNoticeFn != nil {
			// The pending bubble in the panel carries the retry.
			m.fb.failToasted = true
			m.FeedbackNoticeFn(theme.Tr("反馈没有发出去，打开反馈重试", "Feedback was not sent; open Feedback to retry"), "error")
		}
	case feedback.PhaseCanceled:
		m.fb.sender = nil
	}
}

// OpenFeedback opens the feedback panel, restoring any saved FeedbackDraft
// into the composer and refreshing the thread.
func (m *Manager) OpenFeedback() {
	if m.fb.sender == nil && strings.TrimSpace(m.feedbackMessage) == "" {
		if m.fb.updaterMode {
			m.leaveUpdaterFeedbackModeLocked()
		}
		st := m.currentState()
		if st.FeedbackDraft != nil {
			m.feedbackCategory = normalizeFeedbackCat(st.FeedbackDraft.Category)
			m.feedbackMessage = st.FeedbackDraft.Message
			m.feedbackContact = st.FeedbackDraft.Contact
		} else {
			m.feedbackCategory = "bug"
			m.feedbackMessage = ""
			m.feedbackContact = ""
		}
	}
	m.showFeedbackPanel()
}

// showFeedbackPanel opens the panel on the composer, scrolled to the newest
// message, and loads the log the composer can attach.
func (m *Manager) showFeedbackPanel() {
	m.feedbackErr = ""
	m.fb.view = feedbackViewForm
	m.fb.notice = ""
	m.fb.scrollToEnd = true
	m.feedbackOpen = true
	m.fb.panelOpen.Store(true)
	m.pokeFeedbackSync()
	var env []string
	if m.DiagnosticSummaryFn != nil {
		env = m.DiagnosticSummaryFn()
	}
	go func() {
		log := files.ReadDiagnosticLog(feedbackLogLines, env)
		m.postFeedback(func() {
			if log.Text != m.fb.log.Text {
				m.fb.logScroll = ui.ScrollState{}
			}
			m.fb.log = log
		})
	}()
	m.requestRedraw()
}

func (m *Manager) leaveUpdaterFeedbackModeLocked() {
	for _, a := range m.fb.attachments {
		a.Discard()
	}
	m.fb.attachments = m.fb.stashedAttachments
	m.fb.stashedAttachments = nil
	if m.fb.stashedIncludeSaved {
		m.fb.includeLog = m.fb.stashedIncludeLog
		m.fb.stashedIncludeSaved = false
	}
	m.fb.updaterMode = false
}

// OpenFeedbackWithCategory opens the Feedback modal pre-selecting category
// ("bug", "idea", or "other") when no non-empty draft is currently in progress.
func (m *Manager) OpenFeedbackWithCategory(category string) {
	m.OpenFeedback()
	if strings.TrimSpace(m.feedbackMessage) == "" {
		m.feedbackCategory = normalizeFeedbackCat(category)
	}
}

const updaterDiagMarker = "--- Updater Diagnostics ---"

func mergeUpdaterFeedbackMessage(existingDraft, freshDiagnostics string) string {
	existing := strings.TrimSpace(existingDraft)
	if existing == "" {
		return freshDiagnostics
	}
	userPrefix := ""
	if idx := strings.Index(existing, updaterDiagMarker); idx >= 0 {
		rawPrefix := strings.TrimSpace(existing[:idx])
		if rawPrefix != "" && rawPrefix != "（可在上方补充问题描述）" && rawPrefix != "(Optional: add details above)" {
			userPrefix = rawPrefix
		}
	} else {
		userPrefix = existing
	}
	if userPrefix == "" {
		return freshDiagnostics
	}
	diagBody := freshDiagnostics
	if idx := strings.Index(freshDiagnostics, updaterDiagMarker); idx >= 0 {
		diagBody = freshDiagnostics[idx:]
	}
	const maxTotalRunes = 3900
	const maxPrefixRunes = 1000
	if utf8.RuneCountInString(userPrefix) > maxPrefixRunes {
		userPrefix = string([]rune(userPrefix)[:maxPrefixRunes])
	}
	combined := userPrefix + "\n\n" + diagBody
	if utf8.RuneCountInString(combined) <= maxTotalRunes {
		return combined
	}
	budget := maxTotalRunes - utf8.RuneCountInString(userPrefix) - 5
	if budget < 200 {
		return userPrefix + "\n\n" + updaterDiagMarker
	}
	runes := []rune(diagBody)
	if len(runes) > budget {
		diagBody = string(runes[:budget]) + "..."
	}
	return userPrefix + "\n\n" + diagBody
}

// OpenFeedbackForUpdater opens the Feedback modal in an isolated updater-diagnostics
// session: selects "bug", stashes unrelated drafts/attachments without overwriting
// AppState.FeedbackDraft, defaults includeLog off (the scrubbed updater report and
// updater.log tail are already embedded), and preserves user text above the marker.
func (m *Manager) OpenFeedbackForUpdater(diagnostics string) {
	{
		if !m.fb.updaterMode {
			m.fb.stashedAttachments = m.fb.attachments
			m.fb.attachments = nil
			m.fb.stashedIncludeLog = m.fb.includeLog
			m.fb.stashedIncludeSaved = true
			m.fb.updaterMode = true
		}
		st := m.currentState()
		if st.FeedbackDraft != nil && strings.TrimSpace(m.feedbackContact) == "" {
			m.feedbackContact = st.FeedbackDraft.Contact
		}
		m.feedbackCategory = "bug"
		m.fb.includeLog = false
		m.feedbackMessage = mergeUpdaterFeedbackMessage(m.fb.updaterDraftMsg, diagnostics)
		m.fb.updaterDraftMsg = m.feedbackMessage
	}
	m.showFeedbackPanel()
}

// CloseFeedback closes the feedback panel, persisting the composer draft.
// An upload in flight keeps running in the background.
func (m *Manager) CloseFeedback() {
	if !m.feedbackOpen {
		return
	}
	m.persistFeedbackDraft()
	if m.fb.updaterMode && m.fb.sender == nil && strings.TrimSpace(m.feedbackMessage) == "" {
		m.leaveUpdaterFeedbackModeLocked()
	}
	m.feedbackOpen = false
	m.fb.panelOpen.Store(false)
	m.fb.view = feedbackViewForm
	m.requestRedraw()
}

// IsFeedbackOpen reports whether the feedback panel is open.
func (m *Manager) IsFeedbackOpen() bool {
	return m.feedbackOpen
}

// IsFeedbackLightboxOpen reports whether the feedback image lightbox is open.
func (m *Manager) IsFeedbackLightboxOpen() bool {
	return m != nil && m.feedbackOpen && m.fb.lightbox.Open
}

// IsFeedbackViewingLog reports whether the feedback panel is showing the
// diagnostic log preview subview.
func (m *Manager) IsFeedbackViewingLog() bool {
	return m.feedbackOpen && m.fb.view == feedbackViewLog
}

// IsFeedbackLogIncluded reports whether the next report will attach the
// diagnostic log.
func (m *Manager) IsFeedbackLogIncluded() bool {
	return m.feedbackLogAttached()
}

// CloseFeedbackLog leaves the diagnostic log preview and returns to the
// feedback chat view.
func (m *Manager) CloseFeedbackLog() {
	if m.fb.view == feedbackViewForm {
		return
	}
	m.fb.view = feedbackViewForm
	m.requestRedraw()
}

func normalizeFeedbackCat(raw string) string {
	switch raw {
	case "idea", "other":
		return raw
	default:
		return "bug"
	}
}

func (m *Manager) persistFeedbackDraft() {
	if m.fb.updaterMode {
		m.fb.updaterDraftMsg = m.feedbackMessage
		return
	}
	msg := m.feedbackMessage
	contact := m.feedbackContact
	cat := normalizeFeedbackCat(m.feedbackCategory)
	nonEmpty := strings.TrimSpace(msg) != "" || strings.TrimSpace(contact) != "" || cat != "bug"
	m.mutateState(func(s *model.AppState) {
		if !nonEmpty {
			s.FeedbackDraft = nil
			return
		}
		s.FeedbackDraft = &model.FeedbackDraft{
			Category: cat,
			Message:  msg,
			Contact:  contact,
		}
	})
}

func validFeedbackEmail(s string) bool {
	if strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	at := strings.IndexByte(s, '@')
	if at <= 0 || at >= len(s)-1 {
		return false
	}
	domain := s[at+1:]
	dot := strings.LastIndexByte(domain, '.')
	return dot > 0 && dot < len(domain)-1
}

// --- Attachments ---

func (m *Manager) feedbackOverLimit() int {
	n := 0
	for _, a := range m.fb.attachments {
		if a.OverLimit() {
			n++
		}
	}
	return n
}

// feedbackBlocked reports whether the attachments keep the report from
// being sent: one is too large, they are too large together, or one is
// still being prepared.
func (m *Manager) feedbackBlocked() bool {
	return m.feedbackOverLimit() > 0 || len(m.fb.pending) > 0 ||
		feedback.TotalBytes(m.fb.attachments) > feedback.MaxTotalBytes
}

func (m *Manager) feedbackHasPath(path string) bool {
	for _, a := range m.fb.attachments {
		if a.Path == path {
			return true
		}
	}
	for _, p := range m.fb.pending {
		if p == path {
			return true
		}
	}
	return false
}

// addFeedbackFiles probes picked or dropped files off the UI thread (images
// are compressed there) and adds them as they come back.
func (m *Manager) addFeedbackFiles(paths []string) {
	fb := &m.fb
	fb.notice = ""
	m.feedbackErr = ""
	full, dup := 0, 0
	for _, rawPath := range paths {
		path := filepath.Clean(rawPath)
		switch {
		case m.feedbackHasPath(path):
			dup++
			continue
		case len(fb.attachments)+len(fb.pending) >= feedback.MaxAttachments:
			full++
			continue
		}
		fb.pending = append(fb.pending, path)
		go func() {
			att, err := feedback.Probe(path)
			m.postFeedback(func() {
				for i, p := range fb.pending {
					if p == path {
						fb.pending = append(fb.pending[:i], fb.pending[i+1:]...)
						break
					}
				}
				if err != nil {
					files.LogWarnf("feedback attachment rejected: %v", err)
					fb.notice = theme.Tr("有文件读不了，没有加入。", "A file could not be read and was not added.")
					return
				}
				fb.attachments = append(fb.attachments, att)
			})
		}()
	}
	switch {
	case full > 0:
		fb.notice = fmt.Sprintf(theme.Tr("最多 %d 个附件，多出的 %d 个没有加入。", "Up to %d attachments; %d more were not added."),
			feedback.MaxAttachments, full)
	case dup > 0:
		fb.notice = theme.Tr("这个文件已经在附件里了。", "That file is already attached.")
	}
}

func (m *Manager) pickFeedbackFiles(media bool) {
	if !mygo.App.IsReady() {
		return
	}
	opts := mygo.OpenDialogOptions{Title: theme.Tr("添加附件", "Add attachments"), Multiple: true}
	if media {
		opts.Filters = []mygo.FileFilter{{
			Name:       theme.Tr("图片或视频", "Images or videos"),
			Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "bmp", "heic", "tiff", "mp4", "mov", "m4v", "webm", "mkv", "avi"},
		}}
	}
	go func() {
		paths, err := files.OpenDialog(nil, opts)
		if err != nil || len(paths) == 0 {
			return
		}
		m.postFeedback(func() { m.addFeedbackFiles(paths) })
	}()
}

func (m *Manager) removeFeedbackAttachment(id string) {
	fb := &m.fb
	for i, a := range fb.attachments {
		if a.ID == id {
			a.Discard()
			fb.attachments = append(fb.attachments[:i], fb.attachments[i+1:]...)
			break
		}
	}
	fb.notice = ""
}

func (m *Manager) removeFeedbackOverLimit() {
	fb := &m.fb
	kept := fb.attachments[:0]
	for _, a := range fb.attachments {
		if a.OverLimit() {
			a.Discard()
			continue
		}
		kept = append(kept, a)
	}
	fb.attachments = kept
	fb.notice = ""
}

func (m *Manager) feedbackLogAttached() bool {
	return m.fb.includeLog && len(m.fb.log.Lines) > 0
}

// --- Sending ---

// feedbackCanSend reports whether the composer holds something to send and
// nothing else is on its way.
func (m *Manager) feedbackCanSend() bool {
	return m.fb.sender == nil && strings.TrimSpace(m.feedbackMessage) != "" && !m.feedbackBlocked()
}

func (m *Manager) submitFeedback() {
	if m.fb.sender != nil {
		return
	}
	msg := strings.TrimSpace(m.feedbackMessage)
	if msg == "" {
		m.feedbackErr = theme.Tr("写几个字再发送吧。", "Write a few words first.")
		return
	}
	if utf8.RuneCountInString(msg) > 4000 || len(msg) > 16_000 {
		m.feedbackErr = theme.Tr("内容最多 4000 字，精简一下再发吧。", "Messages can be up to 4,000 characters.")
		return
	}
	// The reply now comes back here; a saved email still rides along.
	contact := strings.TrimSpace(m.feedbackContact)
	if contact != "" && (len(contact) > 254 || !validFeedbackEmail(contact)) {
		contact = ""
	}
	if m.feedbackBlocked() {
		return
	}
	m.feedbackErr = ""
	cat := normalizeFeedbackCat(m.feedbackCategory)
	atts := append([]feedback.Attachment(nil), m.fb.attachments...)
	logText := ""
	if m.feedbackLogAttached() {
		logText = m.fb.log.Text
	}
	m.fb.sendText = msg
	m.fb.sendAtts = atts
	m.fb.sendLog = logText != ""
	m.fb.sendContact = contact
	m.fb.attachments = nil
	m.fb.notice = ""
	m.feedbackMessage = ""
	m.fb.scrollToEnd = true
	if m.FeedbackSubmitFn != nil {
		if err := m.FeedbackSubmitFn(cat, msg, contact); err != nil {
			m.feedbackErr = err.Error()
			m.restoreFeedbackComposer()
			return
		}
		m.finishFeedbackSent("")
		return
	}
	submitKey := feedbackSubmitKey(cat, msg, contact, atts, logText)
	reqID := m.fb.lastRequestID
	if reqID == "" || m.fb.lastSubmitKey != submitKey {
		reqID = feedback.NewClientRequestID()
		m.fb.lastRequestID = reqID
		m.fb.lastSubmitKey = submitKey
	}
	report := feedback.Report{
		ClientRequestID: reqID,
		Category:        cat,
		Message:         msg,
		Contact:         contact,
		AppVersion:      updater.CurrentVersion(),
		Lang:            string(theme.Language()),
		Attachments:     atts,
		Log:             logText,
	}
	m.fb.failToasted = false
	m.fb.sender = feedback.NewSender(report, m.requestRedraw)
	m.fb.sender.Start()
}

func feedbackSubmitKey(category, msg, contact string, atts []feedback.Attachment, logText string) string {
	h := sha256.New()
	writeField := func(s string) {
		h.Write([]byte(strconv.Itoa(len(s))))
		h.Write([]byte{':'})
		h.Write([]byte(s))
		h.Write([]byte{'\n'})
	}
	writeField(category)
	writeField(msg)
	writeField(contact)
	writeField(strconv.Itoa(len(atts)))
	for _, a := range atts {
		writeField(a.ID)
		writeField(a.Path)
		writeField(a.UploadPath)
		writeField(a.Name)
		writeField(strconv.FormatInt(a.Bytes, 10))
	}
	writeField(logText)
	return hex.EncodeToString(h.Sum(nil))
}

// finishFeedbackSent turns the pending bubble into a sent message, drops
// what the report carried and fetches the thread so it shows the service's
// copy.
func (m *Manager) finishFeedbackSent(reportID string) {
	if reportID == "" {
		reportID = "local-" + feedback.NewClientRequestID()
	}
	parts := make([]feedback.MessageFile, 0, len(m.fb.sendAtts)+1)
	for i, a := range m.fb.sendAtts {
		parts = append(parts, feedback.MessageFile{Index: -1 - i, Name: a.Name, Size: a.Bytes, Kind: feedbackKindName(a.Kind)})
	}
	if m.fb.sendLog {
		parts = append(parts, feedback.MessageFile{Index: -1 - len(parts), Name: "block.log", Kind: "log"})
	}
	m.fb.echo = append(m.fb.echo, feedback.Message{
		ID:      reportID,
		Role:    feedback.RoleUser,
		Message: m.fb.sendText,
		At:      time.Now().UTC().Format(time.RFC3339Nano),
		Files:   parts,
	})
	m.fb.sender = nil
	m.fb.lastRequestID = ""
	m.fb.lastSubmitKey = ""
	for _, a := range m.fb.sendAtts {
		a.Discard()
	}
	m.fb.sendAtts = nil
	m.fb.sendText = ""
	// The author has the log now; later replies go without it unless the
	// user turns it back on.
	if m.fb.sendLog && !m.fb.updaterMode {
		m.fb.includeLog = false
	}
	m.fb.sendLog = false
	m.fb.scrollToEnd = true
	if m.fb.updaterMode {
		m.fb.updaterDraftMsg = ""
		m.leaveUpdaterFeedbackModeLocked()
	} else if strings.TrimSpace(m.feedbackMessage) == "" {
		m.mutateState(func(s *model.AppState) {
			s.FeedbackDraft = nil
		})
	}
	m.pokeFeedbackSync()
}

// backToFeedbackForm abandons the upload and puts its text and attachments
// back in the composer.
func (m *Manager) backToFeedbackForm() {
	if s := m.fb.sender; s != nil {
		s.Cancel()
	}
	m.fb.sender = nil
	m.restoreFeedbackComposer()
}

func (m *Manager) restoreFeedbackComposer() {
	if strings.TrimSpace(m.feedbackMessage) == "" {
		m.feedbackMessage = m.fb.sendText
	} else if m.fb.sendText != "" {
		m.feedbackMessage = m.fb.sendText + "\n\n" + m.feedbackMessage
	}
	m.fb.attachments = append(m.fb.sendAtts, m.fb.attachments...)
	m.fb.sendAtts = nil
	m.fb.sendText = ""
	m.fb.sendLog = false
	m.fb.view = feedbackViewForm
}

func feedbackKindName(k feedback.Kind) string {
	switch k {
	case feedback.KindImage:
		return "image"
	case feedback.KindVideo:
		return "video"
	}
	return "file"
}

// feedbackSendErrorText says what went wrong in terms of what to do next.
func feedbackSendErrorText(e *feedback.SendError) string {
	if e == nil {
		return ""
	}
	switch e.Kind {
	case feedback.ErrNotConfigured:
		return theme.Tr("反馈服务还没有开通，这次什么都没有发出去。你写的内容已留作草稿。",
			"The feedback service is not live yet, so nothing was sent. Your text is kept as a draft.")
	case feedback.ErrOffline:
		return theme.Tr("连不上反馈服务。检查网络后重试，已传完的部分不会重传。",
			"Could not reach the feedback service. Check your connection and retry; finished parts are not sent again.")
	case feedback.ErrServer:
		return fmt.Sprintf(theme.Tr("反馈服务暂时出了问题（%d）。稍后重试，已传完的部分不会重传。",
			"The feedback service had a problem (%d). Retry in a moment; finished parts are not sent again."), e.Status)
	case feedback.ErrRateLimited:
		if secs := int((e.RetryAfter + time.Second - 1) / time.Second); secs > 0 {
			return fmt.Sprintf(theme.Tr("提交太频繁，请约 %d 秒后再重试，已传完的部分不会重传。",
				"Too many requests. Wait about %d seconds and retry; finished parts are not sent again."), secs)
		}
		return theme.Tr("提交太频繁，请稍后再重试，已传完的部分不会重传。",
			"Too many requests. Retry in a moment; finished parts are not sent again.")
	case feedback.ErrTooLarge:
		return theme.Tr("服务端拒收：内容超出大小上限。返回移除较大的附件再发。",
			"The service refused the size. Go back and remove the larger attachments.")
	case feedback.ErrLocalFile:
		return theme.Tr("有附件已经读不到了，可能被移动或删除。返回移除它再发。",
			"An attachment can no longer be read; it may have been moved or deleted. Go back and remove it.")
	default:
		return fmt.Sprintf(theme.Tr("服务端没有接受这次反馈（%d）。", "The service did not accept this report (%d)."), e.Status)
	}
}

func feedbackRetryable(e *feedback.SendError) bool {
	return e != nil && (e.Kind == feedback.ErrOffline || e.Kind == feedback.ErrServer || e.Kind == feedback.ErrRateLimited)
}

func feedbackProgressPair(sent, total int64) string {
	const mb = 1 << 20
	if total >= mb {
		return fmt.Sprintf("%.1f / %.1f MB", float64(sent)/mb, float64(total)/mb)
	}
	totalKB := max((total+512)/1024, 1)
	sentKB := (sent + 512) / 1024
	if sent >= total && total > 0 {
		sentKB = totalKB
	} else if sentKB > totalKB {
		sentKB = totalKB
	}
	return fmt.Sprintf("%d / %d KB", sentKB, totalKB)
}

// --- Rendering helpers ---

func feedbackMeta(c *ui.Context, text string, color ui.Color) ui.Element {
	return ui.Text(c, text).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
		FontFeatures(append(theme.UIFontFeatures(), "tnum")...).TextColor(color).SingleLine().Shrink(0)
}

func feedbackTile(c *ui.Context, glyph icons.Icon, fg, bg ui.Color) {
	ui.Box(c).Size(feedbackTileSize, feedbackTileSize).Shrink(0).Radius(theme.RadiusSM).Background(bg).Center().
		Children(func() {
			icons.Draw(c, glyph, 16, theme.Ocean().DuoIconColors(fg))
		})
}

func feedbackAttachmentIcon(k feedback.Kind, name string) icons.Icon {
	switch k {
	case feedback.KindImage:
		if strings.EqualFold(filepath.Ext(name), ".svg") {
			return icons.FileSvg
		}
		return icons.Image
	case feedback.KindVideo:
		return icons.Video
	}
	if name != "" {
		if ic, ok := icons.FileIcon(name); ok {
			return ic
		}
	}
	return icons.Note
}

// feedbackBand is a one-paragraph notice with an optional action: danger
// for something that blocks sending, neutral otherwise.
func feedbackBand(c *ui.Context, key, text string, danger bool, action func()) {
	pal := theme.Ocean()
	bg, bd, fg := pal.HintBand, pal.Hairline, pal.TextSecondary
	if danger {
		bg, bd, fg = pal.DangerSurface, pal.Danger.Alpha(0.35), pal.MenuDangerFG
	}
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Padding(theme.Space8, theme.Space12).Gap(theme.Space12).
		AlignItems(ui.Center).Radius(theme.RadiusMD).Background(bg).Border(1, bd).
		Transition(internalui.CascadeRowTransition(0)).Children(func() {
		ui.Text(c, text).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			TextColor(fg).Grow(1).MinWidth(0)
		if action != nil {
			action()
		}
	})
}

func feedbackLogSectionTitle(raw string) string {
	switch {
	case raw == "environment":
		return theme.Tr("运行环境", "Environment")
	case raw == "earlier runs, problems only":
		return theme.Tr("早先运行的异常记录", "Earlier runs, problems only")
	case raw == "previous run, crashed":
		return theme.Tr("上次运行（发生崩溃）", "Previous run (crashed)")
	case raw == "previous run, last steps":
		return theme.Tr("上次运行的最后步骤", "Previous run, last steps")
	case strings.HasPrefix(raw, "this run, started "):
		return theme.Tr("本次运行，始于 ", "This run, started ") + strings.TrimPrefix(raw, "this run, started ")
	case strings.HasPrefix(raw, "previous run, started "):
		rest := strings.TrimPrefix(raw, "previous run, started ")
		if strings.HasSuffix(rest, ", crashed") {
			rest = strings.TrimSuffix(rest, ", crashed") + theme.Tr("（发生崩溃）", " (crashed)")
		}
		return theme.Tr("上次运行，始于 ", "Previous run, started ") + rest
	case raw == "this run":
		return theme.Tr("本次运行", "This run")
	case raw == "previous run":
		return theme.Tr("上次运行", "Previous run")
	default:
		return raw
	}
}

// feedbackLogLine draws one masked log line with its mask tags highlighted.
func feedbackLogLine(c *ui.Context, line files.DiagnosticLine) {
	pal := theme.Ocean()
	if line.IsHeading() {
		ui.Text(c, feedbackLogSectionTitle(line.Message)).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
			FontWeight(theme.WeightTitle).TextColor(pal.Text).SingleLine().Ellipsis("…").
			FillWidth().MinWidth(0).Shrink(0).Margin(theme.Space6, 0, theme.Space2, 0)
		return
	}
	span := func(text string, fg, bg ui.Color) ui.Span {
		return ui.Span{Text: text, Font: "monospace", Size: theme.FontMeta, Weight: theme.WeightMono, Color: fg, Background: bg}
	}
	levelFG := pal.TextSecondary
	switch line.Level {
	case "ERROR", "CRASH":
		levelFG = pal.Danger
	case "WARN":
		levelFG = pal.Text
	case "ACT":
		levelFG = pal.Accent
	}
	var spans []ui.Span
	if line.Time != "" {
		spans = append(spans, span(line.Time+" ", pal.Placeholder, ui.Transparent))
	}
	spans = append(spans, span(line.Level+" ", levelFG, ui.Transparent))
	prev := 0
	for _, loc := range files.RedactionTagSpans(line.Message) {
		if loc[0] > prev {
			spans = append(spans, span(line.Message[prev:loc[0]], pal.TextSecondary, ui.Transparent))
		}
		spans = append(spans, span(line.Message[loc[0]:loc[1]], pal.SelectionFG, pal.SelectionBG))
		prev = loc[1]
	}
	if prev < len(line.Message) {
		spans = append(spans, span(line.Message[prev:], pal.TextSecondary, ui.Transparent))
	}
	if line.Count > 1 {
		spans = append(spans, span(fmt.Sprintf(" ×%d", line.Count), pal.Placeholder, ui.Transparent))
	}
	ui.RichText(c, spans...).FixedLineHeight(theme.LineSmall).FillWidth().MinWidth(0).Shrink(0)
}
