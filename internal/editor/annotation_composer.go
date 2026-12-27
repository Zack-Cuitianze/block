package editor

import (
	"strings"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

// On a press in the document the live selection may already have changed.
// Commit against the captured block IDs, without moving the new caret.
func (s *Session) saveCommentOnBlur() {
	if s.toolbarPop != "comment" {
		return
	}
	if strings.TrimSpace(s.commentDraft) != "" && !s.saveComment() {
		return
	}
	s.toolbarPop, s.commentDraft = "", ""
	s.commentFocusPending, s.toolbarInputHidden, s.toolbarTargetChanged = false, false, false
	s.commentAnchor = nil
}

func (s *Session) saveComment() bool {
	ann := s.commentAnchor
	if s.toolbarPop != "comment" || ann == nil || s.readOnly || s.annotationsDisabled || strings.TrimSpace(s.commentDraft) == "" {
		return false
	}
	if _, _, ok := s.annotationEndpoints(ann); !ok || s.toolbarTargetChanged || s.toolbarTarget.rev != s.docRev {
		s.toolbarTargetChanged = true
		return false
	}
	hidden := s.caretHidden
	saved := s.addAnchoredAnnotation(ann, s.commentDraft) != nil
	s.caretHidden = hidden
	return saved
}

// FlushAnnotationDrafts saves valid margin notes locally when leaving a note or quitting.
func (s *Session) FlushAnnotationDrafts() {
	s.saveCommentOnBlur()
	s.flushAnnotationEdit()
}

func annotationQuote(ann *model.Annotation) string {
	if ann == nil || strings.TrimSpace(ann.QuotedText) == "" {
		return theme.Tr("所选内容", "Selection")
	}
	line, _, _ := strings.Cut(strings.TrimSpace(ann.QuotedText), "\n")
	return line
}

func (s *Session) renderCommentInput(c *ui.Context) {
	pal := theme.Ocean()
	if s.commentAnchor != nil {
		s.renderAnnotationHeader(c, s.commentAnchor, false)
	}
	in := ui.TextAreaBase(c.Key("comment-input"), &s.commentDraft).FillWidth().MinWidth(0).Lines(1, 4).
		Padding(0).FontSize(bui.MenuPx(theme.FontBody)).FixedLineHeight(bui.MenuPx(theme.LineBody)).TextColor(pal.Text).CaretColor(pal.Accent).
		Placeholder(theme.Tr("写下批注…", "Write a note…")).PlaceholderColor(pal.Placeholder).Label(theme.Tr("批注", "Annotation")).Bind(&s.commentHandle)
	bui.AutoHideScrollbars(c, in)
	bui.InputEditMenu(in)
	composing := in.Composing()
	submit := func() {
		if !s.saveComment() {
			return
		}
		s.CollapseSelectionToEnd()
		s.finishToolbarInput()
		if s.hasFocusedAtomicBlock() {
			s.ClearFocus()
		}
	}
	in.OnTextKey(bui.WithHostChords(func(k ui.TextKey) bool {
		if composing || s.toolbarPop != "comment" {
			return false
		}
		switch {
		case k.Key == ui.KeyEscape:
			s.finishToolbarInput()
			return true
		case isAnnotationSubmitKey(k):
			s.commentDraft = k.Text()
			submit()
			return true
		}
		return false
	}))
	if in.Focused() {
		s.frameTabChildFocused = true
	}
	if s.commentFocusPending {
		in.Focus()
		s.commentFocusPending = false
	}
	if s.toolbarTargetChanged {
		renderDraftWarning(c, draftTargetChangedMessage())
	}
	annotationEditActions(c, "annotate", s.commentDraft, false, composing || s.toolbarTargetChanged || s.readOnly, submit, s.finishToolbarInput)
}

func annotationEditActions(c *ui.Context, id, draft string, existing, disabled bool, save, cancel func()) {
	empty := strings.TrimSpace(draft) == ""
	hint := theme.Tr("点外部自动保存", "Click outside to save")
	if existing && empty {
		hint = theme.Tr("留空保留原批注", "Blank keeps the original")
	}
	if disabled {
		hint = ""
	}
	ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
		bui.FadeText(c, hint).Grow(1).MinWidth(0).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(theme.Ocean().TextSecondary)
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: id + "-cancel", Label: theme.Tr("取消", "Cancel"), Style: bui.ButtonGhost, Height: theme.HeightCompact, PaddingX: theme.Space8}).Clicked() {
			cancel()
		}
		if bui.ActionButtonWithOptions(c, bui.ActionButtonOptions{ID: id + "-submit", Label: theme.Tr("保存", "Save"), Style: bui.ButtonPrimary, Height: theme.HeightCompact, PaddingX: theme.Space12, Disabled: empty || disabled}).Clicked() && !empty && !disabled {
			save()
		}
	})
}
