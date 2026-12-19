package plugins

import (
	"encoding/binary"
	"os"
	"runtime"

	"golang.org/x/sys/windows"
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

func noteChangeTime(f *os.File) int64 {
	// FILE_BASIC_INFO stores ChangeTime as its fourth LARGE_INTEGER.
	var basic [40]byte
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, &basic[0], uint32(len(basic)))
	runtime.KeepAlive(f)
	if err != nil {
		return 0
	}
	return int64(binary.LittleEndian.Uint64(basic[24:32]))
}
