package files

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo"
)

const (
	seqNoteLimit   = 1000
	seqFolderLimit = 100
)

var opsSeq atomic.Uint64

// CreateNewNote exclusively creates a new Markdown note in dir using
// "Untitled.md"/"Untitled 2.md" (when isEn) or "未命名.md"/"未命名 2.md".
func CreateNewNote(dir string, isEn bool) (string, error) {
	base := "未命名"
	if isEn {
		base = "Untitled"
	}
	stamp := time.Now().UnixNano()
	for attempt := range seqNoteLimit + 16 {
		var name string
		switch {
		case attempt == 0:
			name = base + ".md"
		case attempt < seqNoteLimit:
			name = fmt.Sprintf("%s %d.md", base, attempt+1)
		default:
			name = fmt.Sprintf("%s %x-%x.md", base, stamp, opsSeq.Add(1))
		}
		candidate := filepath.Join(dir, name)
		f, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_ = f.Close()
			NotifySearchIndexFileChanged(candidate, nil)
			return candidate, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("%w: %s", os.ErrExist, theme.Tr("无法分配唯一笔记名称，请重试", "Could not allocate a unique note name; please retry"))
}

// CreateTitledNote publishes the final name directly. O_EXCL also protects
// against another app creating the same name after validation.
func CreateTitledNote(dir, title string) (string, error) {
	name, err := validateItemName(title)
	if err != nil {
		return "", err
	}
	if !HasHiddenExtension(name) {
		name += ".md"
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return "", alreadyExistsError{msg: theme.Tr("当前文件夹已存在同名项目", "An item with this name already exists")}
	}
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	NotifySearchIndexFileChanged(path, nil)
	return path, nil
}

// CreateNewFolder exclusively creates a new folder in dir using
// "New Folder"/"New Folder 2" (when isEn) or "新建文件夹"/"新建文件夹 2".
func CreateNewFolder(dir string, isEn bool) (string, error) {
	base := "新建文件夹"
	if isEn {
		base = "New Folder"
	}
	for attempt := range seqFolderLimit {
		name := base
		if attempt > 0 {
			name = fmt.Sprintf("%s %d", base, attempt+1)
		}
		candidate := filepath.Join(dir, name)
		err := os.Mkdir(candidate, 0o755)
		if err == nil {
			return candidate, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("%w: %s", os.ErrExist, theme.Tr("无法分配唯一文件夹名称", "Could not allocate a unique folder name"))
}

func isReservedName(name string) bool {
	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		return stem[3] >= '1' && stem[3] <= '9'
	}
	return false
}

func validateItemName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New(theme.Tr("名称不能为空", "Name cannot be empty"))
	}
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "", errors.New(theme.Tr("名称不能包含 / \\ : * ? \" < > |，不能以 . 开头，也不能以点或空格结尾", "Name cannot contain / \\ : * ? \" < > |, start with ., or end with a dot or space"))
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return "", errors.New(theme.Tr("名称不能包含 / \\ : * ? \" < > |，不能以 . 开头，也不能以点或空格结尾", "Name cannot contain / \\ : * ? \" < > |, start with ., or end with a dot or space"))
		}
	}
	if isReservedName(name) {
		return "", errors.New(theme.Tr("该名称是系统保留名称", "This name is reserved by the system"))
	}
	return name, nil
}

// alreadyExistsError carries a clean user-facing message while still matching os.ErrExist via errors.Is.
type alreadyExistsError struct {
	msg string
}

func (e alreadyExistsError) Error() string { return e.msg }
func (e alreadyExistsError) Unwrap() error { return os.ErrExist }

// ValidateRenameTarget checks whether oldPath can be renamed to newName
// without mutating disk, returning the resolved target path.
func ValidateRenameTarget(oldPath, newName string) (string, error) {
	name, err := validateItemName(newName)
	if err != nil {
		return "", err
	}

	info, statErr := os.Lstat(oldPath)
	fileName := name
	switch {
	case statErr == nil:
		base := filepath.Base(oldPath)
		if !info.IsDir() && HasHiddenExtension(base) && !HasHiddenExtension(name) {
			fileName = name + filepath.Ext(base)
		}
	case os.IsNotExist(statErr):
		if !HasHiddenExtension(name) {
			fileName = name + ".md"
		}
	default:
		return "", statErr
	}

	target := filepath.Join(filepath.Dir(oldPath), fileName)
	if target == oldPath {
		return target, nil
	}

	if existing, err := os.Lstat(target); err == nil {
		if statErr != nil || !strings.EqualFold(oldPath, target) || !os.SameFile(info, existing) {
			return "", alreadyExistsError{msg: theme.Tr("当前文件夹已存在同名项目", "An item with this name already exists")}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	return target, nil
}

// RenameItem validates newName and renames oldPath on disk, preserving the
// hidden ".md" extension for canonical Markdown notes and updating history and
// file_order.
func RenameItem(oldPath, newName string) (string, error) {
	info, err := os.Lstat(oldPath)
	if err != nil {
		return "", err
	}
	isDir := info.IsDir()

	target, err := ValidateRenameTarget(oldPath, newName)
	if err != nil {
		return "", err
	}
	if target == oldPath {
		return target, nil
	}

	if err := renameItemExclusive(oldPath, target, info); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", alreadyExistsError{msg: theme.Tr("当前文件夹已存在同名项目", "An item with this name already exists")}
		}
		return "", &os.LinkError{Op: "rename", Old: oldPath, New: target, Err: err}
	}
	if err := relocateHistory(oldPath, target, isDir); err != nil {
		LogWarnf("history relocate failed %s -> %s: %v", oldPath, target, err)
	}
	RebaseFileOrder(oldPath, target)
	NotifySearchIndexPathMoved(oldPath, target)
	return target, nil
}

// Some case-insensitive filesystems reject even a case-only exclusive rename.
// Use a private intermediate name only for that same entry. Both publication
// and rollback must still refuse a name claimed by another writer.
func renameItemExclusive(oldPath, target string, info os.FileInfo) error {
	err := renameExclusive(oldPath, target)
	if !errors.Is(err, os.ErrExist) || !strings.EqualFold(oldPath, target) {
		return err
	}
	existing, statErr := os.Lstat(target)
	if statErr != nil || !os.SameFile(info, existing) {
		return err
	}
	if err := checkBatchSource(oldPath, info); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(oldPath), ".block-rename-*")
	if err != nil {
		return err
	}
	defer os.Remove(stage)
	tmp := filepath.Join(stage, filepath.Base(oldPath))
	if err := renameExclusive(oldPath, tmp); err != nil {
		return err
	}
	if err := renameExclusive(tmp, target); err != nil {
		if rollbackErr := renameExclusive(tmp, oldPath); rollbackErr != nil {
			return fmt.Errorf(theme.Tr("改名失败，原件保留在 %s（%v）", "Rename failed, original kept at %s (%v)"), tmp, rollbackErr)
		}
		return err
	}
	return nil
}

// Recheck the batch snapshot immediately before mutating a path. A
// replacement at the same name belongs to a different operation.
func checkBatchSource(path string, expected os.FileInfo) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if expected == nil || !os.SameFile(expected, info) || info.Mode() != expected.Mode() ||
		info.Size() != expected.Size() || !info.ModTime().Equal(expected.ModTime()) {
		return fmt.Errorf(theme.Tr("文件已变化，已跳过 %s", "Skipped %s because it changed"), filepath.Base(path))
	}
	return nil
}

// MoveItem moves srcPath into dstDir, rejecting moves into itself or collisions.
func (batch *FileOrderBatch) MoveItem(srcPath, dstDir string, expected os.FileInfo) (string, error) {
	src := filepath.Clean(srcPath)
	dst := filepath.Clean(dstDir)

	dstInfo, err := os.Stat(dst)
	if err != nil {
		return "", err
	}
	if !dstInfo.IsDir() {
		return "", errors.New("destination is not a directory")
	}

	if dst == src || strings.HasPrefix(dst, src+string(filepath.Separator)) {
		return "", errors.New(theme.Tr("不能移动到自身内部", "Cannot move into itself"))
	}

	target := filepath.Join(dst, filepath.Base(src))
	if target == src {
		return target, nil
	}
	if _, err := os.Lstat(target); err == nil {
		return "", alreadyExistsError{msg: theme.Tr("目标位置已存在同名项目", "Destination already has an item with this name")}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	if err := checkBatchSource(src, expected); err != nil {
		return "", err
	}
	isDir := expected.IsDir()
	if err := renameExclusive(src, target); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", alreadyExistsError{msg: theme.Tr("目标位置已存在同名项目", "Destination already has an item with this name")}
		}
		return "", &os.LinkError{Op: "move", Old: src, New: target, Err: err}
	}
	if err := relocateHistory(src, target, isDir); err != nil {
		LogWarnf("history relocate failed %s -> %s: %v", src, target, err)
	}
	batch.Rebase(src, target)
	NotifySearchIndexPathMoved(src, target)
	return target, nil
}

// CopyItem copies srcPath (file or folder) into dstDir, allocating a unique
// non-colliding name ("Name 副本.md" / "Name Copy.md") if needed and updating
// persisted manual file_order.
func (batch *FileOrderBatch) CopyItem(srcPath, dstDir string) (string, error) {
	src := filepath.Clean(srcPath)
	dst := filepath.Clean(dstDir)

	info, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		return "", err
	}
	if !dstInfo.IsDir() {
		return "", errors.New("destination is not a directory")
	}
	if info.IsDir() && (dst == src || strings.HasPrefix(dst, src+string(filepath.Separator))) {
		return "", errors.New(theme.Tr("不能复制到自身内部", "Cannot copy into itself"))
	}

	target, err := allocateCopyTarget(dst, filepath.Base(src), info.IsDir())
	if err != nil {
		return "", err
	}

	switch {
	case info.Mode()&os.ModeSymlink != 0:
		linkTarget, lerr := os.Readlink(src)
		if lerr != nil {
			return "", lerr
		}
		if serr := os.Symlink(linkTarget, target); serr != nil {
			return "", serr
		}
	case info.IsDir():
		perm := info.Mode().Perm()
		if perm == 0 {
			perm = 0o755
		}
		// A directory alias can bypass the lexical descendant check.
		realSrc, err := filepath.EvalSymlinks(src)
		if err != nil {
			return "", err
		}
		realDst, err := filepath.EvalSymlinks(dst)
		if err != nil {
			return "", err
		}
		if os.SameFile(info, dstInfo) || isPathWithinCleanRoot(realDst, realSrc) {
			return "", errors.New(theme.Tr("不能复制到自身内部", "Cannot copy into itself"))
		}
		// Never clean up a user-visible destination. Another writer may
		// have won the name or added files during a large directory copy.
		stage, err := os.MkdirTemp(dst, ".block-copy-*.tmp")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(stage)
		tmp := filepath.Join(stage, "contents")
		if err := os.Mkdir(tmp, perm); err != nil {
			return "", err
		}
		if err := copyDirContents(src, tmp, dstInfo); err != nil {
			return "", err
		}
		if err := renameExclusive(tmp, target); err != nil {
			return "", &os.LinkError{Op: "copy", Old: src, New: target, Err: err}
		}
	default:
		perm := info.Mode().Perm()
		if perm == 0 {
			perm = 0o644
		}
		if cerr := copySingleFile(src, target, perm); cerr != nil {
			return "", cerr
		}
	}

	afterBase := ""
	if filepath.Dir(src) == dst {
		afterBase = filepath.Base(src)
	}
	batch.updates = append(batch.updates, func(st *model.AppState) bool {
		return insertCopiedIntoFileOrder(st, dst, afterBase, filepath.Base(target))
	})
	return target, nil
}

// DuplicateItem creates a copy of srcPath right beside it in the same directory.
func (batch *FileOrderBatch) DuplicateItem(srcPath string) (string, error) {
	clean := filepath.Clean(srcPath)
	return batch.CopyItem(clean, filepath.Dir(clean))
}

func allocateCopyTarget(dstDir, base string, isDir bool) (string, error) {
	direct := filepath.Join(dstDir, base)
	if _, err := os.Lstat(direct); errors.Is(err, os.ErrNotExist) {
		return direct, nil
	} else if err != nil {
		return "", err
	}

	stem, ext := base, ""
	if !isDir {
		if e := filepath.Ext(base); e != "" && len(e) < len(base) {
			stem = strings.TrimSuffix(base, e)
			ext = e
		}
	}
	copyTag := theme.Tr("副本", "Copy")
	stamp := time.Now().UnixNano()
	for attempt := range seqNoteLimit + 16 {
		var name string
		switch {
		case attempt == 0:
			name = fmt.Sprintf("%s %s%s", stem, copyTag, ext)
		case attempt < seqNoteLimit:
			name = fmt.Sprintf("%s %s %d%s", stem, copyTag, attempt+1, ext)
		default:
			name = fmt.Sprintf("%s %s %x-%x%s", stem, copyTag, stamp, opsSeq.Add(1), ext)
		}
		candidate := filepath.Join(dstDir, name)
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%w: %s", os.ErrExist, theme.Tr("无法分配唯一副本名称，请重试", "Could not allocate a unique copy name; please retry"))
}

func copySingleFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	parent, err := os.OpenRoot(filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer parent.Close()
	return copyNewFileIn(in, parent, filepath.Base(dst), perm)
}

func copyNewFileIn(in *os.File, parent *os.Root, name string, perm os.FileMode) error {
	out, err := parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		owned, statErr := out.Stat()
		_ = out.Close()
		if statErr == nil {
			_ = removeVerifiedEntryInRoot(parent, name, owned)
		}
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return nil
}

func copyDirContents(src, dst string, destinationParent os.FileInfo) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcChild := filepath.Join(src, entry.Name())
		dstChild := filepath.Join(dst, entry.Name())
		info, err := os.Lstat(srcChild)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(srcChild)
			if err != nil {
				return err
			}
			if err := os.Symlink(linkTarget, dstChild); err != nil {
				return err
			}
		case info.IsDir():
			// EvalSymlinks can preserve different spelling on a case-insensitive
			// volume. Never descend into the directory containing our own stage.
			if os.SameFile(info, destinationParent) {
				return errors.New(theme.Tr("不能复制到自身内部", "Cannot copy into itself"))
			}
			childPerm := info.Mode().Perm()
			if childPerm == 0 {
				childPerm = 0o755
			}
			if err := os.Mkdir(dstChild, childPerm); err != nil {
				return err
			}
			if err := copyDirContents(srcChild, dstChild, destinationParent); err != nil {
				return err
			}
		default:
			childPerm := info.Mode().Perm()
			if childPerm == 0 {
				childPerm = 0o644
			}
			if err := copySingleFile(srcChild, dstChild, childPerm); err != nil {
				return err
			}
		}
	}
	return nil
}

// FileOrderBatch records only successful filesystem operations. Persist
// replays them in order against the latest preferences, under one lock.
// Filesystem I/O and plugin calls never run under that preferences lock.
type FileOrderBatch struct {
	updates []func(*model.AppState) bool
}

func (batch *FileOrderBatch) Rebase(from, to string) {
	batch.updates = append(batch.updates, func(st *model.AppState) bool {
		return rebaseFileOrder(st, from, to)
	})
}

func (batch *FileOrderBatch) SetSiblings(dir string, names []string) {
	batch.updates = append(batch.updates, func(st *model.AppState) bool {
		if st.FileOrder == nil {
			st.FileOrder = make(map[string][]string)
		}
		st.FileOrder[dir] = names
		return true
	})
}

func (batch *FileOrderBatch) Persist() (map[string][]string, error) {
	stateMu.Lock()
	defer stateMu.Unlock()
	path := stateFilePath()
	st, err := loadStateLocked(path)
	if err != nil {
		return nil, err
	}
	changed := false
	for _, update := range batch.updates {
		if update(&st) {
			changed = true
		}
	}
	if changed {
		if err := writeStateAtomicLocked(path, &st); err != nil {
			return nil, err
		}
	}
	batch.updates = nil
	return st.FileOrder, nil
}

func insertCopiedIntoFileOrder(st *model.AppState, dstDir, afterBase, newBase string) bool {
	cleanDst := filepath.Clean(dstDir)
	for key, children := range st.FileOrder {
		if filepath.Clean(key) != cleanDst {
			continue
		}
		next := make([]string, 0, len(children)+1)
		inserted := false
		for _, child := range children {
			base := child
			if filepath.IsAbs(child) {
				base = filepath.Base(child)
			}
			if base == newBase {
				continue
			}
			next = append(next, child)
			if afterBase != "" && base == afterBase {
				next = append(next, newBase)
				inserted = true
			}
		}
		if !inserted {
			next = append(next, newBase)
		}
		st.FileOrder[key] = next
		return true
	}
	return false
}

func rebasePath(p, from, to string) (string, bool) {
	cleanP := filepath.Clean(p)
	cleanFrom := filepath.Clean(from)
	cleanTo := filepath.Clean(to)
	if cleanP == cleanFrom {
		return cleanTo, true
	}
	prefix := cleanFrom + string(filepath.Separator)
	if strings.HasPrefix(cleanP, prefix) {
		return filepath.Join(cleanTo, strings.TrimPrefix(cleanP, prefix)), true
	}
	return p, false
}

// RebaseFileOrder updates persisted custom file_order entries after a file or
// directory moves from from to to.
func RebaseFileOrder(from, to string) {
	var batch FileOrderBatch
	batch.Rebase(from, to)
	if _, err := batch.Persist(); err != nil {
		LogWarnf("could not update file order after moving %s: %v", from, err)
	}
}

func rebaseFileOrder(st *model.AppState, from, to string) bool {
	if len(st.FileOrder) == 0 {
		return false
	}
	cleanFrom := filepath.Clean(from)
	cleanTo := filepath.Clean(to)
	sameParent := filepath.Dir(cleanFrom) == filepath.Dir(cleanTo)
	moved := make(map[string][]string, len(st.FileOrder))
	changed := false

	for parent, children := range st.FileOrder {
		cleanParent := filepath.Clean(parent)
		newParent := parent
		if rebased, ok := rebasePath(cleanParent, cleanFrom, cleanTo); ok {
			newParent = rebased
			changed = true
		}
		nextChildren := make([]string, 0, len(children))
		for _, child := range children {
			if child == "" {
				continue
			}
			relChild := !filepath.IsAbs(child)
			fullChild := child
			if relChild {
				fullChild = filepath.Join(cleanParent, child)
			} else {
				fullChild = filepath.Clean(child)
			}
			if !sameParent && fullChild == cleanFrom {
				changed = true
				continue
			}
			if rebased, ok := rebasePath(fullChild, cleanFrom, cleanTo); ok {
				nextItem := rebased
				if relChild {
					if rel, relErr := filepath.Rel(filepath.Clean(newParent), rebased); relErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
						nextItem = rel
					} else {
						nextItem = filepath.Base(rebased)
					}
				}
				if nextItem != child {
					changed = true
				}
				nextChildren = append(nextChildren, nextItem)
			} else {
				nextChildren = append(nextChildren, child)
			}
		}
		moved[newParent] = nextChildren
	}

	if !sameParent {
		dstParent := filepath.Dir(cleanTo)
		for key, children := range moved {
			if filepath.Clean(key) != dstParent {
				continue
			}
			filtered := make([]string, 0, len(children)+1)
			for _, child := range children {
				fullChild := child
				if !filepath.IsAbs(fullChild) {
					fullChild = filepath.Join(dstParent, child)
				}
				if filepath.Clean(fullChild) != cleanTo {
					filtered = append(filtered, child)
				}
			}
			filtered = append(filtered, filepath.Base(cleanTo))
			moved[key] = filtered
			changed = true
		}
	}

	if changed {
		st.FileOrder = moved
	}
	return changed
}

// TrashItem moves path to the system Trash via mygo.Shell.TrashItem when the
// desktop app loop is running, or moves it to the per-user fallback Trash.
func TrashItem(path string) (err error) {
	defer func() {
		if err == nil {
			NotifySearchIndexFileRemoved(path)
		}
	}()
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	if mygo.App.IsReady() {
		err := mygo.Shell.TrashItem(path)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			return err
		}
	}
	return trashFallback(path)
}

// TrashItemUndoable moves path to Trash like TrashItem and also returns where
// it landed so the caller can put it back. landed is "" when the platform
// trashes the item without telling where (then undo is not possible).
func TrashItemUndoable(path string, expected os.FileInfo) (landed string, err error) {
	defer func() {
		if err == nil {
			NotifySearchIndexFileRemoved(path)
		}
	}()
	if err := checkBatchSource(path, expected); err != nil {
		return "", err
	}
	if mygo.App.IsReady() {
		landed, err := mygo.Shell.TrashItemResult(path)
		if err == nil {
			return landed, nil
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			return "", err
		}
		err = mygo.Shell.TrashItem(path)
		if err == nil {
			return "", nil
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			return "", err
		}
	}
	return trashFallbackResult(path)
}

// RestoreTrashedItem moves a trashed item at landed back to original. It
// refuses to overwrite anything that now sits at original.
func RestoreTrashedItem(landed, original string) error {
	if landed == "" || original == "" {
		return os.ErrInvalid
	}
	if _, err := os.Lstat(landed); err != nil {
		return err
	}
	if _, err := os.Lstat(original); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(original), 0o755); err != nil {
		return err
	}
	if err := renameExclusive(landed, original); err != nil {
		if errors.Is(err, os.ErrExist) {
			return os.ErrExist
		}
		return &os.LinkError{Op: "restore", Old: landed, New: original, Err: err}
	}
	// The fallback Trash wraps each item in its own item-* dir; drop it.
	if parent := filepath.Dir(landed); strings.HasPrefix(filepath.Base(parent), "item-") &&
		filepath.Dir(parent) == filepath.Join(AppDataDir(), "Trash") {
		_ = os.Remove(parent)
	}
	return nil
}

func trashFallback(path string) error {
	_, err := trashFallbackResult(path)
	return err
}

func trashFallbackResult(path string) (string, error) {
	trashDir := filepath.Join(AppDataDir(), "Trash")
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return "", err
	}
	recoveryDir, err := os.MkdirTemp(trashDir, "item-")
	if err != nil {
		return "", err
	}
	landed := filepath.Join(recoveryDir, filepath.Base(path))
	if err := os.Rename(path, landed); err != nil {
		_ = os.Remove(recoveryDir)
		return "", err
	}
	return landed, nil
}

// TrashVerifiedItemAt moves name inside an already-verified parent dir handle
// to the system Trash (or per-user fallback Trash via handle-based rename),
// checking target identity against expectedInfo without re-traversing paths.
func TrashVerifiedItemAt(dir *os.Root, name string, expectedInfo os.FileInfo) error {
	if dir == nil || name == "" || name == "." || name == ".." {
		return os.ErrInvalid
	}
	linfo, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if isSymlinkOrReparseInfo(linfo) || !linfo.Mode().IsRegular() {
		return errors.New("refusing to trash non-regular file or symlink")
	}
	if expectedInfo != nil && !os.SameFile(expectedInfo, linfo) {
		return os.ErrInvalid
	}
	if mygo.App.IsReady() {
		liveDir := liveRootDirPath(dir)
		if liveDir == "" || IsTrashPath(liveDir) {
			return errors.New("invalid live notebook directory for trash")
		}
		target := filepath.Join(liveDir, name)
		cur, statErr := os.Lstat(target)
		if statErr != nil {
			return statErr
		}
		if isSymlinkOrReparseInfo(cur) || !cur.Mode().IsRegular() || !os.SameFile(linfo, cur) {
			return errors.New("target changed before moving to trash")
		}
		// OS Trash API requires a filesystem path; sub-ms swap after Lstat is outside threat model (不在威胁模型内).
		err := mygo.Shell.TrashItem(target)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			return err
		}
	}
	return trashFallbackAt(dir, name, linfo)
}

func trashFallbackAt(dir *os.Root, name string, expectedInfo os.FileInfo) error {
	trashDir := filepath.Join(AppDataDir(), "Trash")
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return err
	}
	recoveryDir, err := os.MkdirTemp(trashDir, "item-")
	if err != nil {
		return err
	}
	dstRoot, err := os.OpenRoot(recoveryDir)
	if err != nil {
		_ = os.Remove(recoveryDir)
		return err
	}
	cur, statErr := dir.Lstat(name)
	if statErr != nil || isSymlinkOrReparseInfo(cur) || !cur.Mode().IsRegular() ||
		(expectedInfo != nil && !os.SameFile(expectedInfo, cur)) {
		_ = dstRoot.Close()
		_ = os.Remove(recoveryDir)
		if statErr != nil {
			return statErr
		}
		return os.ErrInvalid
	}
	renameErr := renameFileAcrossRoots(dir, name, dstRoot, name)
	_ = dstRoot.Close()
	if renameErr != nil {
		_ = os.Remove(recoveryDir)
		return renameErr
	}
	return nil
}

func fingerprintBytes(data []byte) int64 {
	h := fnv.New64a()
	_, _ = h.Write(data)
	return int64(h.Sum64())
}

// TextFingerprint identifies the exact UTF-8 bytes of a file, including its BOM.
func TextFingerprint(text string, bom bool) int64 {
	return SourceTextFingerprint(text, bom, model.TextEncodingUTF8)
}

// SourceTextFingerprint identifies the exact disk bytes of a source file
// including its original encoding and optional BOM.
func SourceTextFingerprint(text string, bom bool, enc model.TextEncoding) int64 {
	data := EncodeSourceText(text, bom, enc)
	if data == nil {
		return 0
	}
	return fingerprintBytes(data)
}

// CheckTextVersion detects an external modification before replacing a file.
func CheckTextVersion(path string, expected int64) error {
	before, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return errors.New(theme.Tr("文件类型或大小已变化，无法覆盖", "File type or size has changed"))
	}
	f, err := os.OpenFile(path, os.O_RDONLY|oNonBlockFlag, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return errors.New(theme.Tr("文件类型或大小已变化，无法覆盖", "File type or size has changed"))
	}
	hash := fnv.New64a()
	n, err := io.Copy(hash, f)
	if err != nil {
		return err
	}
	if n != info.Size() || int64(hash.Sum64()) != expected {
		return errors.New(theme.Tr("磁盘上的文件已修改，未覆盖", "The file changed on disk and was not overwritten"))
	}
	return nil
}

// ReadNote reads a complete UTF-8 note and its on-disk fingerprint.
func ReadNote(path string) (string, int64, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|oNonBlockFlag, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, ErrNotRegularFile
	}
	return readVerifiedNote(f, info)
}

// WriteNoteAtomic atomically writes content to path via a temp file in the same
// directory and returns the new content fingerprint.
func WriteNoteAtomic(path, content string) (int64, error) {
	fp, err := WriteRawFileAtomic(path, content, false)
	if err == nil {
		NotifySearchIndexFileChanged(path, []byte(content))
	}
	return fp, err
}

// WriteRawFileAtomic atomically writes text to path via a temp file in the same
// directory, prepending a UTF-8 BOM (0xEF 0xBB 0xBF) when bom is true, and
// returns the written byte fingerprint.
func WriteRawFileAtomic(path, text string, bom bool) (int64, error) {
	fp, _, err := WriteSourceFileAtomic(path, text, bom, model.TextEncodingUTF8)
	return fp, err
}

// WriteSourceFileAtomic atomically writes text to path preserving its original
// BOM and text encoding, returning the new
// fingerprint and exact written byte size.
func WriteSourceFileAtomic(path, text string, bom bool, enc model.TextEncoding) (int64, int64, error) {
	data, err := encodeSourceText(text, bom, enc)
	if err != nil {
		return 0, 0, err
	}
	fp, err := WriteBytesAtomic(path, data)
	if err != nil {
		return 0, 0, err
	}
	return fp, int64(len(data)), nil
}

// WriteFileAtomic writes data to an exclusive sibling temp file in path's
// directory, syncs it, sets perm, and atomically renames it into place.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o600
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".block-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// WriteBytesAtomic atomically writes raw bytes to path via a temp file in the
// same directory, preserving existing file permissions, and returns the written
// byte fingerprint.
func WriteBytesAtomic(path string, data []byte) (int64, error) {
	if err := writeBytesAtomic(path, data, true); err != nil {
		return 0, err
	}
	return fingerprintBytes(data), nil
}

func writeBytesAtomic(path string, data []byte, preservePerms bool) error {
	if lstat, err := os.Lstat(path); err == nil && lstat.Mode()&os.ModeSymlink != 0 {
		if realPath, evalErr := filepath.EvalSymlinks(path); evalErr == nil && realPath != "" {
			path = realPath
		}
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	return writeBytesAtomicIn(dir, filepath.Base(path), data, preservePerms)
}

// WriteNoteAt atomically writes a note within an open notebook root.
func WriteNoteAt(root *os.Root, name, content string) error {
	parent := filepath.Dir(name)
	if err := root.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	return writeBytesAtomicIn(dir, filepath.Base(name), []byte(content), true)
}

func writeBytesAtomicIn(dir *os.Root, name string, data []byte, preservePerms bool) error {
	return writeAtomicIn(dir, name, preservePerms, false, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

func writeAtomicIn(dir *os.Root, name string, preservePerms, newOnly bool, fill func(*os.File) error) error {
	perm := os.FileMode(0o600)
	if preservePerms {
		perm = 0o644
		if info, err := dir.Stat(name); err == nil {
			perm = info.Mode().Perm()
		}
	}

	var (
		tmpPath  string
		tmpFile  *os.File
		leaseTmp *activeTempLease
	)
	pid := os.Getpid()
	for range 100 {
		seq := opsSeq.Add(1)
		candidate := fmt.Sprintf(".block-%d-%d.tmp", pid, seq)
		candLease := acquireActiveConditionalTemp(dir, candidate)
		f, openErr := dir.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if openErr == nil {
			tmpPath = candidate
			tmpFile = f
			leaseTmp = candLease
			break
		}
		candLease.release()
		if !errors.Is(openErr, os.ErrExist) {
			return openErr
		}
	}
	if tmpFile == nil {
		return errors.New(theme.Tr("无法创建临时文件", "Cannot allocate temporary file"))
	}

	commitErr := func() error {
		if err := fill(tmpFile); err != nil {
			_ = tmpFile.Close()
			return err
		}
		if err := tmpFile.Sync(); err != nil {
			_ = tmpFile.Close()
			return err
		}
		if err := tmpFile.Close(); err != nil {
			return err
		}
		if newOnly {
			// Publish without ever replacing an existing destination, including
			// a file created after the user chose a name in the save dialog.
			if err := dir.Link(tmpPath, name); err != nil {
				return err
			}
			_ = dir.Remove(tmpPath)
		} else if err := dir.Rename(tmpPath, name); err != nil {
			return err
		}
		if file, err := dir.Open("."); err == nil {
			_ = file.Sync()
			_ = file.Close()
		}
		return nil
	}()
	if commitErr != nil {
		_ = dir.Remove(tmpPath)
		leaseTmp.release()
		return commitErr
	}
	leaseTmp.release()
	return nil
}

// RecoveryDraft holds the complete UTF-8 source, original disk version and encoding.
type RecoveryDraft struct {
	Path        string             `json:"path"`
	Source      string             `json:"source"`
	DiskVersion *int64             `json:"disk_version,omitempty"`
	Encoding    model.TextEncoding `json:"encoding,omitempty"`
	SHA256      string             `json:"source_sha256,omitempty"`
	file        string
	info        os.FileInfo
}

func recoveryDraftPath(notePath string) (string, string) {
	abs, err := normalizeAbsPath(notePath)
	if err != nil {
		abs = filepath.Clean(notePath)
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(abs))
	name := fmt.Sprintf("%016x.json", h.Sum64())
	return filepath.Join(AppDataDir(), "Recovery", name), abs
}

// SaveRecovery persists an atomic crash-recovery draft for notePath.
func SaveRecovery(notePath, content string) error {
	_, version, err := ReadNote(notePath)
	if err == nil {
		return SaveRecoveryForVersion(notePath, content, version)
	}
	return saveRecovery(notePath, content, nil)
}

func SaveRecoveryForVersion(notePath, content string, version int64) error {
	return saveRecovery(notePath, content, &version)
}

func saveRecovery(notePath, content string, version *int64) error {
	target, abs := recoveryDraftPath(notePath)
	draft := RecoveryDraft{Path: abs, Source: content, DiskVersion: version}
	data, err := marshalJSON(draft, false)
	if err != nil {
		return err
	}
	defer lockConditionalWritePath(filepath.Dir(target), filepath.Base(target))()
	return writeBytesAtomic(target, data, false)
}

// Save streams UTF-8 into the existing recovery format. It avoids a
// second full-size copy of both the snapshot and its JSON after a failed save.
func (r *RecoveryDraft) Save(notePath string, source io.WriterTo, version int64, encoding model.TextEncoding) error {
	target, abs := recoveryDraftPath(notePath)
	parent := filepath.Dir(target)
	defer lockConditionalWritePath(parent, filepath.Base(target))()
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(target)
	newOnly := true
	if prev, err := dir.Lstat(name); err == nil {
		newOnly = false
		if !r.matches(prev) {
			return errors.New(theme.Tr("已保留此前的恢复草稿", "An earlier recovery draft has been preserved"))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var info os.FileInfo
	err = writeAtomicIn(dir, name, false, newOnly, func(f *os.File) error {
		out := bufio.NewWriterSize(f, 64<<10)
		path, err := json.Marshal(abs)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(out, `{"path":%s,"disk_version":%d,"encoding":%d,"source":"`, path, version, encoding); err != nil {
			return err
		}
		body := &recoveryText{out: out}
		hash := sha256.New()
		n, err := source.WriteTo(io.MultiWriter(body, hash))
		if err != nil {
			return err
		}
		if n != body.n {
			return io.ErrShortWrite
		}
		if _, err := fmt.Fprintf(out, `","source_sha256":"%x"}`, hash.Sum(nil)); err != nil {
			return err
		}
		if err := out.Flush(); err != nil {
			return err
		}
		info, err = f.Stat()
		return err
	})
	if err == nil {
		r.file, r.info = target, info
	}
	return err
}

// WriteRecoveryCopy stages the encoded bytes and verifies them before
// exposing the new file. A failure must leave the recovery draft intact.
func WriteRecoveryCopy(path string, source io.WriterTo) error {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return writeAtomicIn(dir, filepath.Base(path), false, true, func(f *os.File) error {
		hash := sha256.New()
		n, err := source.WriteTo(io.MultiWriter(f, hash))
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if n != info.Size() {
			return io.ErrShortWrite
		}
		_, got, err := digestInDir(dir, filepath.Base(f.Name()), info)
		if err != nil {
			return err
		}
		if got != fmt.Sprintf("%x", hash.Sum(nil)) {
			return errors.New(theme.Tr("恢复副本校验失败", "Recovery copy verification failed"))
		}
		return nil
	})
}

func (r *RecoveryDraft) matches(current os.FileInfo) bool {
	return r.info != nil && os.SameFile(current, r.info) && r.info.Size() == current.Size() && r.info.ModTime().Equal(current.ModTime())
}

// Clear only removes this exact draft, leaving a newer replacement untouched.
func (r *RecoveryDraft) Clear() {
	if r == nil || r.info == nil {
		return
	}
	defer lockConditionalWritePath(filepath.Dir(r.file), filepath.Base(r.file))()
	if current, err := os.Lstat(r.file); err == nil && r.matches(current) {
		if err := os.Remove(r.file); err != nil && !errors.Is(err, os.ErrNotExist) {
			LogWarnf("clear source recovery %s failed: %v", r.file, err)
			return
		}
	}
}

type recoveryText struct {
	out *bufio.Writer
	n   int64
}

// Only ASCII bytes require JSON escaping. A multi-byte rune split across
// two writes is copied byte for byte without decoding either partial rune.
func (w *recoveryText) Write(p []byte) (int, error) {
	start := 0
	for i, b := range p {
		if b >= ' ' && b != '"' && b != '\\' {
			continue
		}
		if _, err := w.out.Write(p[start:i]); err != nil {
			return start, err
		}
		const hex = "0123456789abcdef"
		esc := [6]byte{'\\', 'u', '0', '0', hex[b>>4], hex[b&15]}
		if _, err := w.out.Write(esc[:]); err != nil {
			return i, err
		}
		start = i + 1
	}
	n, err := w.out.Write(p[start:])
	w.n += int64(start + n)
	return start + n, err
}

// ClearRecovery removes any saved crash-recovery draft for notePath.
func ClearRecovery(notePath string) {
	target, _ := recoveryDraftPath(notePath)
	defer lockConditionalWritePath(filepath.Dir(target), filepath.Base(target))()
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		LogWarnf("clear recovery %s failed: %v", target, err)
	}
}

// LatestRecoveryDraft scans AppDataDir()/Recovery and returns the newest
// valid crash-recovery draft by modification time.
func LatestRecoveryDraft() (notePath string, content string, ok bool) {
	path, source, _, ok := LatestVersionedRecoveryDraft()
	return path, source, ok
}

func LatestVersionedRecoveryDraft() (notePath string, content string, version *int64, ok bool) {
	if d := LatestPendingRecovery(); d != nil {
		return d.Path, d.Source, d.DiskVersion, true
	}
	return "", "", nil, false
}

// LatestPendingRecovery retains the identity used to clear a recovered draft.
func LatestPendingRecovery() *RecoveryDraft {
	recoveryDir := filepath.Join(AppDataDir(), "Recovery")
	entries, err := os.ReadDir(recoveryDir)
	if err != nil {
		return nil
	}

	type candidate struct {
		path    string
		name    string
		modTime time.Time
	}
	var candidates []candidate
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		candidates = append(candidates, candidate{
			path:    filepath.Join(recoveryDir, entry.Name()),
			name:    entry.Name(),
			modTime: info.ModTime(),
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.After(candidates[j].modTime)
		}
		return candidates[i].name > candidates[j].name
	})

	for _, c := range candidates {
		f, info, readErr := OpenRegularNonBlockNoFollow(c.path)
		if readErr != nil {
			continue
		}
		data, readErr := readFileSnapshot(f, info)
		_ = f.Close()
		if readErr != nil {
			continue
		}
		var draft RecoveryDraft
		if utf8.Valid(data) && json.Unmarshal(data, &draft) == nil && filepath.IsAbs(draft.Path) {
			if draft.Encoding > model.TextEncodingGBK {
				continue
			}
			if draft.SHA256 != "" {
				hash := sha256.New()
				_, _ = io.Copy(hash, io.LimitReader(strings.NewReader(draft.Source), int64(len(draft.Source))))
				if fmt.Sprintf("%x", hash.Sum(nil)) != draft.SHA256 {
					continue
				}
			}
			expected, _ := recoveryDraftPath(draft.Path)
			if c.path == expected {
				draft.file, draft.info = c.path, info
				return &draft
			}
		}
	}
	return nil
}

func normalizeAbsPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func marshalJSON(v any, pretty bool) ([]byte, error) {
	if pretty {
		return json.MarshalIndent(v, "", "  ")
	}
	return json.Marshal(v)
}

// DownloadsDir returns the user's Downloads directory, falling back to fallback when unavailable.
func DownloadsDir(fallback string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Downloads")
	}
	return fallback
}

// SuffixedFilename inserts " <n>" before the file extension when n >= 2.
func SuffixedFilename(name string, n int) string {
	if n < 2 {
		return name
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	return fmt.Sprintf("%s %d%s", base, n, ext)
}

// ReserveUniqueFile atomically creates an empty placeholder at p, or at p with
// " 2", " 3", ... before the extension when taken, and returns the reserved path.
// Callers replace it (e.g. via atomic rename) and remove it on failure.
func ReserveUniqueFile(p string) (string, error) {
	dir := filepath.Dir(p)
	base := filepath.Base(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for i := 1; i < 10000; i++ {
		cand := filepath.Join(dir, SuffixedFilename(base, i))
		f, err := os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_ = f.Close()
		return cand, nil
	}
	return "", errors.New("could not allocate unique filename")
}
