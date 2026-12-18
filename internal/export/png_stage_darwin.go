package export

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// Keep only an anonymous descriptor while the PNG is ready to save. Removing
// its name before writing means even a crash leaves no copy of the note.
func stagePNG(data []byte) *os.File {
	f, err := os.CreateTemp("", "block-export-*")
	if err != nil {
		return nil
	}
	if os.Remove(f.Name()) != nil {
		f.Close()
		return nil
	}
	if _, err := f.Write(data); err != nil || f.Sync() != nil {
		f.Close()
		return nil
	}
	return f
}

// Clone into a sibling before replacing the reserved destination. A different
// volume or a filesystem without cloning falls back to the regular atomic save.
func clonePNG(f *os.File, dst string) bool {
	raw, err := f.SyscallConn()
	if err != nil {
		return false
	}
	tmp := filepath.Join(filepath.Dir(dst), ".block-"+rand.Text()+".tmp")
	var cloneErr error
	err = raw.Control(func(fd uintptr) {
		cloneErr = unix.Fclonefileat(int(fd), unix.AT_FDCWD, tmp, 0)
	})
	if err != nil || cloneErr != nil {
		return false
	}
	now := time.Now()
	if os.Chmod(tmp, 0o644) != nil || os.Chtimes(tmp, now, now) != nil || os.Rename(tmp, dst) != nil {
		os.Remove(tmp)
		return false
	}
	return true
}
