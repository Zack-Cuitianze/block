package ai

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"block/internal/files"
	"block/internal/model"
	"block/internal/textmerge"
	"block/internal/theme"
)

var (
	ErrPlanContentChanged  = errors.New("plan content changed")
	ErrPlanLocationChanged = errors.New("plan location changed")
	ErrPlanUndoConflict    = errors.New("plan undo conflict")
)

type planError struct {
	sentinel error
	msg      string
}

func (e *planError) Error() string { return e.msg }
func (e *planError) Unwrap() error { return e.sentinel }

func wrapPlanError(name string, sentinel error, msg string) error {
	return fmt.Errorf("%s: %w", displayPageID(name), &planError{sentinel: sentinel, msg: msg})
}

// ApplyPlanResult reports final per-op contents and merge/idempotency stats after ApplyPlanFiles.
type ApplyPlanResult struct {
	Contents            []string
	ActualBefores       []string
	MergedCount         int
	AlreadyAppliedCount int
}

type planFileChange struct {
	name            string
	before, after   string
	existed, exists bool
}

type resolvedPlanChange struct {
	change         planFileChange
	actualBefore   string
	diskExisted    bool
	targetContent  string
	skipWrite      bool
	merged         bool
	alreadyApplied bool
}

func normalizeLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func usesCRLF(s string) bool {
	crlf := strings.Count(s, "\r\n")
	return crlf > 0 && crlf*2 >= strings.Count(s, "\n")
}

func matchLineEndings(content, reference string) string {
	lf := normalizeLF(content)
	if usesCRLF(reference) {
		return strings.ReplaceAll(lf, "\n", "\r\n")
	}
	return lf
}

func planFileChanges(plan *model.BatchPlan, undo bool) ([]planFileChange, error) {
	if plan == nil || len(plan.Ops) == 0 {
		return nil, errors.New(theme.Tr("无效的 AI 修改计划", "Invalid AI edit plan"))
	}
	var changes []planFileChange
	seen := make(map[string]bool)
	for _, op := range plan.Ops {
		name, err := noteFilename(op.Page)
		if err != nil {
			return nil, err
		}
		expected, ok := plan.Expected[op.Page]
		if !ok || expected != op.Old || seen[name] ||
			(op.Kind != model.PlanOpReplace && op.Kind != model.PlanOpCreateNote) {
			return nil, errors.New(theme.Tr("计划缺少可验证的原文", "The plan is missing verifiable original text"))
		}
		seen[name] = true
		create := op.Kind == model.PlanOpCreateNote
		if create && expected != "" {
			return nil, errors.New(theme.Tr("新建笔记计划包含原文", "A create-note plan includes original text"))
		}
		if !undo && !checkMarkdownPreflight(expected, op.New) {
			return nil, errors.New(theme.Tr("所选修改包含新增的不支持 Markdown 结构，请调整后重试。", "Selected changes introduce unsupported Markdown."))
		}
		change := planFileChange{name: name, before: expected, after: op.New, existed: !create, exists: true}
		if undo {
			change = change.reverse()
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func (c planFileChange) reverse() planFileChange {
	return planFileChange{name: c.name, before: c.after, after: c.before, existed: c.exists, exists: c.existed}
}

func (c planFileChange) resolve(dir *os.Root, undo, forceUndo bool) (resolvedPlanChange, error) {
	text, exists, err := snapshotNotebookNote(context.Background(), dir, c.name)
	if err != nil {
		return resolvedPlanChange{}, fmt.Errorf("%s: %w", displayPageID(c.name), err)
	}

	// Fast path: disk exactly matches expected pre-state.
	if exists == c.existed {
		if !exists {
			return resolvedPlanChange{
				change:        c,
				actualBefore:  "",
				diskExisted:   false,
				targetContent: c.after,
			}, nil
		}
		if text == c.before {
			if c.exists && c.before == c.after {
				return resolvedPlanChange{
					change:        c,
					actualBefore:  text,
					diskExisted:   true,
					targetContent: text,
					skipWrite:     true,
				}, nil
			}
			return resolvedPlanChange{
				change:        c,
				actualBefore:  text,
				diskExisted:   true,
				targetContent: c.after,
			}, nil
		}
	}

	// Idempotency: disk is already in the target state (e.g. undone via Cmd+Z or created note already deleted).
	if exists == c.exists && (!exists || text == c.after || normalizeLF(text) == normalizeLF(c.after)) {
		return resolvedPlanChange{
			change:         c,
			actualBefore:   text,
			diskExisted:    exists,
			targetContent:  text,
			skipWrite:      true,
			alreadyApplied: true,
		}, nil
	}

	// File presence mismatch (moved, deleted, or unexpected existing note on create).
	if exists != c.existed {
		if undo {
			return resolvedPlanChange{}, wrapPlanError(
				c.name,
				ErrPlanLocationChanged,
				theme.Tr("笔记文件已被移动或删除，无法自动撤回", "The note file was moved or deleted and cannot be undone automatically"),
			)
		}
		if !c.existed && exists {
			return resolvedPlanChange{}, wrapPlanError(
				c.name,
				ErrPlanLocationChanged,
				theme.Tr("目标位置已存在同名笔记，请重新审阅", "A note already exists at this location. Review it again."),
			)
		}
		return resolvedPlanChange{}, wrapPlanError(
			c.name,
			ErrPlanLocationChanged,
			theme.Tr("笔记文件已被移动或删除，请重新审阅", "The note file was moved or deleted. Review it again."),
		)
	}

	// From here on, exists == c.existed == true and text != c.before.

	// Explicit force restore on undo skips content comparison (still records snapshot before writing).
	if undo && forceUndo {
		target := c.after
		if !c.exists {
			target = ""
		}
		return resolvedPlanChange{
			change:        c,
			actualBefore:  text,
			diskExisted:   true,
			targetContent: target,
		}, nil
	}

	// Pure CRLF / LF line-ending difference: adapt target to disk line endings and proceed.
	if normalizeLF(text) == normalizeLF(c.before) {
		if !c.exists {
			return resolvedPlanChange{
				change:        c,
				actualBefore:  text,
				diskExisted:   true,
				targetContent: "",
			}, nil
		}
		adapted := matchLineEndings(c.after, text)
		return resolvedPlanChange{
			change:        c,
			actualBefore:  text,
			diskExisted:   true,
			targetContent: adapted,
			skipWrite:     adapted == text,
		}, nil
	}

	// Undoing a created note whose content changed after creation cannot be 3-way merged with deletion.
	if !c.exists {
		return resolvedPlanChange{}, wrapPlanError(
			c.name,
			ErrPlanUndoConflict,
			theme.Tr("笔记在应用后已发生改动，无法自动撤回", "The note changed after applying and cannot be undone automatically"),
		)
	}

	// Three-way merge fallback: combine (c.before -> text) with (c.before -> c.after).
	res := textmerge.Merge3(c.before, text, c.after, textmerge.Options{})
	if res.Conflicts == 0 {
		mergedText := res.Text
		if strings.Contains(text, "\n") {
			mergedText = matchLineEndings(mergedText, text)
		}
		if !undo && !checkMarkdownPreflight(text, mergedText) {
			return resolvedPlanChange{}, wrapPlanError(
				c.name,
				ErrPlanContentChanged,
				theme.Tr("笔记原文已变化，请重新审阅", "Note content changed. Review it again."),
			)
		}
		if mergedText == text {
			return resolvedPlanChange{
				change:         c,
				actualBefore:   text,
				diskExisted:    true,
				targetContent:  text,
				skipWrite:      true,
				alreadyApplied: true,
			}, nil
		}
		return resolvedPlanChange{
			change:        c,
			actualBefore:  text,
			diskExisted:   true,
			targetContent: mergedText,
			merged:        true,
		}, nil
	}

	if undo {
		return resolvedPlanChange{}, wrapPlanError(
			c.name,
			ErrPlanUndoConflict,
			theme.Tr("笔记在应用后与此次修改的重叠区域发生了改动，无法自动撤回", "The note changed in overlapping areas after applying and cannot be undone automatically"),
		)
	}
	return resolvedPlanChange{}, wrapPlanError(
		c.name,
		ErrPlanContentChanged,
		theme.Tr("笔记原文已变化，请重新审阅", "Note content changed. Review it again."),
	)
}

func (r resolvedPlanChange) write(dir *os.Root, undo bool) error {
	// Guard against concurrent modification between phase-1 resolve and phase-3 write.
	text, exists, err := snapshotNotebookNote(context.Background(), dir, r.change.name)
	if err != nil {
		return fmt.Errorf("%s: %w", displayPageID(r.change.name), err)
	}
	if exists != r.diskExisted {
		if undo {
			return wrapPlanError(
				r.change.name,
				ErrPlanLocationChanged,
				theme.Tr("笔记文件已被移动或删除，无法自动撤回", "The note file was moved or deleted and cannot be undone automatically"),
			)
		}
		return wrapPlanError(
			r.change.name,
			ErrPlanLocationChanged,
			theme.Tr("笔记文件已被移动或删除，请重新审阅", "The note file was moved or deleted. Review it again."),
		)
	}
	if exists && text != r.actualBefore {
		if undo {
			return wrapPlanError(
				r.change.name,
				ErrPlanUndoConflict,
				theme.Tr("笔记在应用后与此次修改的重叠区域发生了改动，无法自动撤回", "The note changed in overlapping areas after applying and cannot be undone automatically"),
			)
		}
		return wrapPlanError(
			r.change.name,
			ErrPlanContentChanged,
			theme.Tr("笔记原文已变化，请重新审阅", "Note content changed. Review it again."),
		)
	}

	if !r.change.exists {
		return dir.Remove(r.change.name)
	}
	if r.diskExisted {
		return files.WriteNoteAt(dir, r.change.name, r.targetContent)
	}

	// Link a complete temporary file into place without replacing any existing target.
	temp := filepath.Join(filepath.Dir(r.change.name), ".block-ai-"+rand.Text()+".tmp")
	if err := files.WriteNoteAt(dir, temp, r.targetContent); err != nil {
		return err
	}
	defer dir.Remove(temp)
	return dir.Link(temp, r.change.name)
}

func (r resolvedPlanChange) rollback(dir *os.Root) error {
	if !r.diskExisted {
		if err := dir.Remove(r.change.name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return files.WriteNoteAt(dir, r.change.name, r.actualBefore)
}

// ApplyPlanFiles validates every page before writing and conditionally rolls back a partial batch.
func ApplyPlanFiles(host model.WorkspaceHost, plan *model.BatchPlan, undo bool, saveOriginal func(index int, content string) error) (*ApplyPlanResult, error) {
	changes, err := planFileChanges(plan, undo)
	if err != nil {
		return nil, err
	}
	root, err := AuthorizedNotebookRoot(host, plan.Root)
	if err != nil || root != plan.Root {
		return nil, errors.New(theme.Tr("计划的笔记本已失去授权", "The plan's notebook is no longer authorized"))
	}
	dir, err := openNotebook(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	forceUndo := undo && plan.ForceUndo
	resolved := make([]resolvedPlanChange, len(changes))
	result := &ApplyPlanResult{
		Contents:      make([]string, len(changes)),
		ActualBefores: make([]string, len(changes)),
	}
	for i, change := range changes {
		r, err := change.resolve(dir, undo, forceUndo)
		if err != nil {
			return nil, err
		}
		resolved[i] = r
		result.ActualBefores[i] = r.actualBefore
		result.Contents[i] = r.targetContent
		if r.merged {
			result.MergedCount++
		}
		if r.alreadyApplied {
			result.AlreadyAppliedCount++
		}
	}

	// Secure every original before the first write, even for multi-note plans.
	for i, r := range resolved {
		if r.skipWrite || !r.diskExisted {
			continue
		}
		if saveOriginal != nil {
			if err := saveOriginal(i, r.actualBefore); err != nil {
				return nil, fmt.Errorf("%s: %w", displayPageID(r.change.name), err)
			}
		}
	}

	for i, r := range resolved {
		if r.skipWrite {
			continue
		}
		if err := r.write(dir, undo); err != nil {
			var rollbackErr error
			for j := i - 1; j >= 0; j-- {
				prev := resolved[j]
				if prev.skipWrite {
					continue
				}
				rollbackErr = errors.Join(rollbackErr, prev.rollback(dir))
			}
			if rollbackErr != nil {
				return nil, errors.Join(err, fmt.Errorf("%s: %w", theme.Tr("部分笔记无法撤回，请检查文件", "Some notes could not be reverted. Check the files."), rollbackErr))
			}
			return nil, err
		}
	}
	return result, nil
}

// LocatePlanNote returns the validated absolute note path and whether it exists.
func LocatePlanNote(host model.WorkspaceHost, root string, page string) (string, bool, error) {
	canonical, workspaceRoot, err := resolveNotebook(host, root)
	if err != nil || canonical != root {
		return "", false, errors.New(theme.Tr("计划的笔记本已失去授权", "The plan's notebook is no longer authorized"))
	}
	name, err := noteFilename(page)
	if err != nil {
		return "", false, err
	}
	dir, err := openNotebook(root)
	if err != nil {
		return "", false, err
	}
	defer dir.Close()
	_, err = inspectNote(dir, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	return filepath.Join(workspaceRoot, name), err == nil, nil
}

// ReadPlanPreview checks the original before the editor opens a plan's first note.
func ReadPlanPreview(ctx context.Context, host model.WorkspaceHost, plan *model.BatchPlan) (string, string, bool, error) {
	return ReadPlanPreviewPage(ctx, host, plan, 0)
}

// ReadPlanPreviewPage checks the original before the editor opens a plan's opIdx-th note.
func ReadPlanPreviewPage(ctx context.Context, host model.WorkspaceHost, plan *model.BatchPlan, opIdx int) (string, string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", "", false, err
	}
	changes, err := planFileChanges(plan, false)
	if err != nil {
		return "", "", false, err
	}
	if opIdx < 0 || opIdx >= len(changes) {
		return "", "", false, errors.New(theme.Tr("无效的 AI 修改页面索引", "Invalid AI edit plan page index"))
	}
	root, workspaceRoot, err := resolveNotebook(host, plan.Root)
	if err != nil || root != plan.Root {
		return "", "", false, errors.New(theme.Tr("计划的笔记本已失去授权", "The plan's notebook is no longer authorized"))
	}
	dir, err := openNotebook(root)
	if err != nil {
		return "", "", false, err
	}
	defer dir.Close()
	target := changes[opIdx]
	text, exists, err := snapshotNotebookNote(ctx, dir, target.name)
	if err != nil {
		return "", "", false, fmt.Errorf("%s: %w", displayPageID(target.name), err)
	}
	if exists != target.existed {
		if !target.existed && exists {
			return "", "", false, wrapPlanError(
				target.name,
				ErrPlanLocationChanged,
				theme.Tr("目标位置已存在同名笔记，请重新审阅", "A note already exists at this location. Review it again."),
			)
		}
		return "", "", false, wrapPlanError(
			target.name,
			ErrPlanLocationChanged,
			theme.Tr("笔记文件已被移动或删除，请重新审阅", "The note file was moved or deleted. Review it again."),
		)
	}
	if exists && text != target.before && normalizeLF(text) != normalizeLF(target.before) {
		return "", "", false, wrapPlanError(
			target.name,
			ErrPlanContentChanged,
			theme.Tr("笔记原文已变化，请重新审阅", "Note content changed. Review it again."),
		)
	}
	return filepath.Join(workspaceRoot, target.name), text, exists, nil
}
