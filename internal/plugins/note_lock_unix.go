//go:build darwin || linux

package plugins

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func lockNotes(f *os.File, desktop bool) error {
	mode := unix.LOCK_EX | unix.LOCK_NB
	if desktop {
		mode = unix.LOCK_SH | unix.LOCK_NB
	}
	return unix.Flock(int(f.Fd()), mode)
}

func desktopGone(pid int) bool { return pid > 0 && unix.Kill(pid, 0) == unix.ESRCH }

// The change time also changes when a writer restores an old modification
// time. A missing token disables indexed reads.
func noteChangeTime(f *os.File) int64 {
	var st unix.Stat_t
	err := unix.Fstat(int(f.Fd()), &st)
	runtime.KeepAlive(f)
	if err != nil {
		return 0
	}
	return st.Ctim.Nano()
}
