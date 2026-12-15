package plugins

import (
	"golang.org/x/sys/windows"
	"os"
)

func lockNotes(f *os.File, desktop bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !desktop {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
}

func desktopGone(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err == windows.ERROR_INVALID_PARAMETER
	}
	defer windows.CloseHandle(h)
	result, err := windows.WaitForSingleObject(h, 0)
	return err == nil && result == windows.WAIT_OBJECT_0
}
