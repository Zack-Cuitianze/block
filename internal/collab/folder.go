package collab

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"block/internal/theme"
)

const (
	ScopeFolder            = "folder"
	maxFolderManifestFiles = 500
	folderManifestMaxDepth = 12
)

// FolderEntry describes one directory or Markdown note inside a shared folder manifest.
type FolderEntry struct {
	RelPath     string `json:"relPath"`
	Name        string `json:"name"`
	IsDir       bool   `json:"isDir,omitempty"`
	UpdatedAtMs int64  `json:"updatedAtMs,omitempty"`
}

// FolderManifest is end-to-end encrypted inside the folder root room and pushed to guests.
type FolderManifest struct {
	RootName    string        `json:"rootName"`
	Version     int64         `json:"version"`
	DefaultRole RoomRole      `json:"defaultRole"`
	Entries     []FolderEntry `json:"entries"`
}

// FolderOpenRequest is sent encrypted by a guest to open a specific Markdown file in the folder.
type FolderOpenRequest struct {
	RelPath string `json:"relPath"`
}

// FolderOpenResponse returns the child note's room credentials encrypted with the folder room key.
type FolderOpenResponse struct {
	RelPath string   `json:"relPath"`
	Title   string   `json:"title,omitempty"`
	RoomID  string   `json:"roomId,omitempty"`
	Key     string   `json:"key,omitempty"`
	Role    RoomRole `json:"role,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// GenerateFolderRoomID returns a URL-safe compact random room identifier for folder shares.
func GenerateFolderRoomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "dir-" + hex.EncodeToString(b[:])
}

func isMarkdownFileName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func displayMarkdownName(name string) string {
	ext := filepath.Ext(name)
	if isMarkdownFileName(name) && len(name) > len(ext) {
		return name[:len(name)-len(ext)]
	}
	return name
}

func shouldSkipFolderEntry(name string, isDir bool) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	if isDir {
		lower := strings.ToLower(name)
		switch lower {
		case "assets", "node_modules", ".git", ".block", ".trash", "dist", "build":
			return true
		}
	}
	return false
}

// ScanFolderManifest walks rootDir and builds a deterministic manifest of all Markdown notes
// and non-empty directories beneath it.
func ScanFolderManifest(rootDir string, defaultRole RoomRole) (FolderManifest, string, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(rootDir))
	if cleanRoot == "" {
		return FolderManifest{}, "", errors.New(theme.Tr("文件夹路径不能为空", "Folder path is required"))
	}
	info, err := os.Stat(cleanRoot)
	if err != nil || !info.IsDir() {
		return FolderManifest{}, "", errors.New(theme.Tr("目标不是有效的文件夹", "That isn’t a valid folder"))
	}

	var filesList []FolderEntry
	dirHasNote := make(map[string]bool)

	walkErr := filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		if path == cleanRoot {
			return nil
		}
		rel, err := filepath.Rel(cleanRoot, path)
		if err != nil || rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		depth := strings.Count(slashRel, "/")
		if depth > folderManifestMaxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if shouldSkipFolderEntry(d.Name(), d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !isMarkdownFileName(d.Name()) {
			return nil
		}
		if len(filesList) >= maxFolderManifestFiles {
			return nil
		}
		var modMs int64
		if fi, iErr := d.Info(); iErr == nil {
			modMs = fi.ModTime().UnixMilli()
		}
		filesList = append(filesList, FolderEntry{
			RelPath:     slashRel,
			Name:        displayMarkdownName(d.Name()),
			IsDir:       false,
			UpdatedAtMs: modMs,
		})
		// Mark ancestor directories as having at least one note
		parent := filepath.ToSlash(filepath.Dir(rel))
		for parent != "." && parent != "" && parent != "/" {
			dirHasNote[parent] = true
			next := filepath.ToSlash(filepath.Dir(filepath.FromSlash(parent)))
			if next == parent {
				break
			}
			parent = next
		}
		return nil
	})
	if walkErr != nil {
		return FolderManifest{}, "", walkErr
	}

	entries := make([]FolderEntry, 0, len(dirHasNote)+len(filesList))
	for relDir := range dirHasNote {
		entries = append(entries, FolderEntry{
			RelPath: relDir,
			Name:    filepath.Base(filepath.FromSlash(relDir)),
			IsDir:   true,
		})
	}
	entries = append(entries, filesList...)
	sort.Slice(entries, func(i, j int) bool {
		pi := filepath.Dir(entries[i].RelPath)
		pj := filepath.Dir(entries[j].RelPath)
		if pi == pj && entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].RelPath) < strings.ToLower(entries[j].RelPath)
	})

	if defaultRole != RoleView {
		defaultRole = RoleEdit
	}
	var sig strings.Builder
	sig.WriteString(string(defaultRole))
	for _, e := range entries {
		sig.WriteByte('|')
		if e.IsDir {
			sig.WriteByte('D')
		} else {
			sig.WriteByte('F')
		}
		sig.WriteByte(':')
		sig.WriteString(e.RelPath)
	}

	return FolderManifest{
		RootName:    filepath.Base(cleanRoot),
		Version:     time.Now().UnixMilli(),
		DefaultRole: defaultRole,
		Entries:     entries,
	}, sig.String(), nil
}

// SafeJoinFolderRel strictly validates relPath inside rootDir and verifies it points to a Markdown file.
// Its errors answer a remote guest, so they stay in the wire language (see wireTextEN).
func SafeJoinFolderRel(rootDir, relPath string) (string, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(rootDir))
	relPath = strings.TrimSpace(relPath)
	if cleanRoot == "" || relPath == "" {
		return "", errors.New("文件路径无效")
	}
	nativeRel := filepath.Clean(filepath.FromSlash(relPath))
	if !filepath.IsLocal(nativeRel) || nativeRel == "." || strings.HasPrefix(nativeRel, "..") {
		return "", errors.New("不允许访问文件夹外的路径")
	}
	for _, part := range strings.Split(filepath.ToSlash(nativeRel), "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return "", errors.New("不允许访问隐藏路径")
		}
	}
	abs := filepath.Clean(filepath.Join(cleanRoot, nativeRel))
	if abs == cleanRoot || !strings.HasPrefix(abs, cleanRoot+string(filepath.Separator)) {
		return "", errors.New("路径超出共享文件夹范围")
	}
	if !isMarkdownFileName(filepath.Base(abs)) {
		return "", errors.New("仅支持协同编辑 Markdown 笔记")
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return "", errors.New("笔记不存在或已被移除")
	}
	return abs, nil
}
