package files

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() {
	archiveReplacedFile = copyReplacedFile
}

// A sync root can be anywhere on the same volume as AppData. Never move a
// backup out of it: iCloud can suspend the rename until the user confirms.
// Deny writers and renames while copying, then delete by the same handle.
// Sharing violations leave the original in place for the existing retry queue.
func copyReplacedFile(dir *os.Root, name string, dst *os.Root, dstName string) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return os.ErrInvalid
	}
	parent, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	leaf, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent.Fd()),
		ObjectName:    leaf,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, windows.FILE_GENERIC_READ|windows.DELETE, &attrs, &status,
		nil, 0, windows.FILE_SHARE_READ, windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return err
	}
	src := os.NewFile(uintptr(h), name)
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrNotRegularFile
	}
	if !copyArchiveSnapshot(src, dst, dstName, info.ModTime()) {
		return errors.New("failed to copy replaced file")
	}
	dispose := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &dispose, 1)
}
