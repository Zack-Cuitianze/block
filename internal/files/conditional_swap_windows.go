//go:build windows

package files

import (
	"os"

	"golang.org/x/sys/windows"
)

func swapFilesInDir(_ *os.Root, _, _ string) (bool, error) {
	return false, nil
}

func renameExclusive(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFile(src, dst)
}
