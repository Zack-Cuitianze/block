package ai

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"block/internal/files"
	"block/internal/model"
	"block/internal/theme"
)

type directFileOp struct {
	name     string
	page     string
	absPath  string
	isCreate bool
	before   string
	after    string
}

func executeDirectBatchPlan(ctx context.Context, host model.WorkspaceHost, scope notebookScope, root *os.Root, args map[string]any) (string, []model.SourceNote) {
	fail := func(message string) (string, []model.SourceNote) {
		return marshalJSON(map[string]any{"error": message}), nil
	}
	rawOps, _ := args["operations"].([]any)
	if len(rawOps) == 0 {
		return fail(theme.Tr("每份计划至少需要 1 个操作", "Each plan needs at least 1 operation"))
	}

	workspaceRoot := scope.root
	if host != nil {
		if _, resolvedWS, err := resolveNotebook(host, scope.root); err == nil && resolvedWS != "" {
			workspaceRoot = resolvedWS
		}
	}

	var ops []directFileOp
	byPage := make(map[string]int)
	for _, raw := range rawOps {
		if ctx.Err() != nil {
			return fail(theme.Tr("本轮已结束", "This turn has ended"))
		}
		item, ok := raw.(map[string]any)
		if !ok {
			return fail(theme.Tr("无效的计划操作", "Invalid plan operation"))
		}
		kind, _ := item["type"].(string)
		page, _ := item["pageId"].(string)
		if kind == "create" {
			page, _ = item["title"].(string)
			if strings.TrimSpace(page) == "" {
				page = theme.Tr("未命名", "Untitled")
			}
		} else {
			page = strings.TrimSpace(page)
			if page == "" {
				if scope.pageSwitched || scope.page == "" {
					return fail(missingPageIDError(scope))
				}
				page = scope.page
			}
		}
		name, err := noteFilename(page)
		if err != nil {
			return fail(err.Error())
		}
		page = displayPageID(name)
		absPath := filepath.Join(workspaceRoot, name)

		idx, found := byPage[name]
		if !found {
			// Flush any unsaved edits in the open editor session before reading disk.
			if host != nil && kind != "create" {
				host.FlushNoteForExternalWrite(absPath)
			}
			before, exists, err := snapshotNotebookNote(ctx, root, name)
			if err != nil || exists == (kind == "create") {
				return fail(theme.Tr("笔记无法用于该操作，请核对原文及目标是否存在", "This note cannot be used. Check the original text and that the target exists."))
			}
			idx = len(ops)
			byPage[name] = idx
			ops = append(ops, directFileOp{
				name:     name,
				page:     page,
				absPath:  absPath,
				isCreate: !exists,
				before:   before,
				after:    before,
			})
		} else if kind == "create" {
			return fail(theme.Tr("同一笔记只能创建一次", "Each note can only be created once"))
		}

		op := &ops[idx]
		switch kind {
		case "create", "edit":
			md, ok := item["markdown"].(string)
			if !ok {
				return fail(theme.Tr("缺少 Markdown 内容", "Missing Markdown content"))
			}
			op.after = md
		case "search_replace":
			oldText, _ := item["oldString"].(string)
			newText, ok := item["newString"].(string)
			if !ok || oldText == "" {
				return fail(theme.Tr("操作无法按顺序应用，请核对原文", "Operations cannot be applied in order. Check the original text."))
			}
			matches := strings.Count(op.after, oldText)
			if matches == 0 {
				return fail(theme.Tr("操作无法按顺序应用，请核对原文", "Operations cannot be applied in order. Check the original text."))
			}
			all, _ := item["replaceAll"].(bool)
			if !all && matches > 1 {
				return fail(fmt.Sprintf(
					theme.Tr("oldString 在原文中匹配到 %d 处，无法唯一定位；请补充更多上下文，或明确设置 replaceAll: true", "oldString matched %d occurrences; provide more surrounding context or set replaceAll: true"),
					matches,
				))
			}
			count := matches
			if !all {
				count = 1
			}
			op.after = strings.Replace(op.after, oldText, newText, count)
		default:
			return fail(theme.Tr("暂不支持该计划操作", "This plan operation is not supported"))
		}
	}

	for _, op := range ops {
		if err := validateMarkdownPreflight(op.before, op.after); err != nil {
			return fail(err.Error())
		}
	}

	writtenFiles := make([]string, 0, len(ops))
	sources := make([]model.SourceNote, 0, len(ops))
	for i, op := range ops {
		if ctx.Err() != nil {
			return fail(theme.Tr("本轮已结束", "This turn has ended"))
		}
		var writeErr error
		if op.isCreate {
			temp := filepath.Join(filepath.Dir(op.name), ".block-ai-"+rand.Text()+".tmp")
			if err := files.WriteNoteAt(root, temp, op.after); err != nil {
				writeErr = err
			} else {
				writeErr = root.Link(temp, op.name)
				_ = root.Remove(temp)
			}
		} else if op.after != op.before {
			writeErr = files.WriteNoteAt(root, op.name, op.after)
		}
		if writeErr != nil {
			// Roll back earlier writes in this batch.
			for j := i - 1; j >= 0; j-- {
				prev := ops[j]
				if prev.isCreate {
					_ = root.Remove(prev.name)
				} else {
					_ = files.WriteNoteAt(root, prev.name, prev.before)
				}
			}
			return fail(fmt.Sprintf("%s: %v", op.page, writeErr))
		}
		writtenFiles = append(writtenFiles, op.page)
		sources = append(sources, model.SourceNote{Title: op.page, Path: op.absPath})
	}

	if host != nil {
		for _, op := range ops {
			host.NotifyExternalFileChanged(op.absPath)
		}
	}

	return marshalJSON(map[string]any{
		"status": "applied",
		"files":  writtenFiles,
	}), sources
}
