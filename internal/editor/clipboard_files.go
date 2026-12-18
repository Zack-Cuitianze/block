package editor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"block/internal/media"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// FileData also advertises text/uri-list. Expose only the actual file
// objects, plus any alternative representations for the whole selection.
func clipboardFiles(paths []string, reps []transfer.Representation, filesFirst bool) transfer.Data {
	files, err := transfer.FileData(paths...)
	if err != nil {
		return transfer.Data{}
	}
	items := files.Items()
	for i, item := range items {
		list, err := item.Read(transfer.FileList)
		if err != nil {
			return transfer.Data{}
		}
		entry := []transfer.Representation{transfer.Bytes(transfer.FileList, list)}
		if i == 0 {
			if filesFirst {
				entry = append(entry, reps...)
			} else {
				entry = append(reps, entry...)
			}
		}
		items[i] = transfer.NewItem(entry...)
	}
	return transfer.New(items...)
}

// Guest and inline images need real files for Finder, Explorer and file-only
// paste targets. Never use a name, extension or path supplied by a guest.
type clipboardBatch struct {
	dir   string
	paths []string
	size  int
}

func (b *clipboardBatch) add(token string, raw []byte, mime string) bool {
	if len(token) < 12 || len(b.paths) >= maxImportedFiles || b.size+len(raw) > 64<<20 {
		return false
	}
	_, format, err := media.ImageConfig(raw)
	if err != nil || media.ImageMIME(format) != mime {
		return false
	}
	if b.dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return false
		}
		root := filepath.Join(base, "Block", "clipboard-images")
		if os.MkdirAll(root, 0700) != nil {
			return false
		}
		b.dir, err = os.MkdirTemp(root, "batch-")
		if err != nil {
			return false
		}
	}
	// The web editor can recognize its own paste even when the browser
	// suppresses all non-file formats. Each occurrence gets a unique name.
	name := fmt.Sprintf("image-%d-%s.%s", len(b.paths)+1, token[:12], format)
	path := filepath.Join(b.dir, name)
	if os.WriteFile(path, raw, 0600) != nil {
		return false
	}
	b.size += len(raw)
	b.paths = append(b.paths, path)
	return true
}

func (b *clipboardBatch) discard() {
	if b.dir != "" {
		_ = os.RemoveAll(b.dir)
	}
}

func (b clipboardBatch) publish(data transfer.Data) error {
	if b.dir == "" {
		return mygo.Clipboard.Write(data)
	}
	// Give consumers that already read the file list time to open the files.
	return mygo.Clipboard.Write(data, mygo.ClipboardOptions{OnRelease: func() {
		time.AfterFunc(5*time.Minute, b.discard)
	}})
}

// A quit or crash can leave the last clipboard alive beyond our process.
func pruneClipboardBatches() {
	base, err := os.UserCacheDir()
	if err != nil {
		return
	}
	root := filepath.Join(base, "Block", "clipboard-images")
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "batch-") {
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.RemoveAll(filepath.Join(root, entry.Name()))
			}
		}
	}
}
