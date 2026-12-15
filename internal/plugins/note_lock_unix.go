//go:build darwin || linux

package plugins

import (
	"golang.org/x/sys/unix"
	"os"
)

func lockNotes(f *os.File, desktop bool) error {
	mode := unix.LOCK_EX | unix.LOCK_NB
	if desktop {
		mode = unix.LOCK_SH | unix.LOCK_NB
	}
	return unix.Flock(int(f.Fd()), mode)
}

func desktopGone(pid int) bool { return pid > 0 && unix.Kill(pid, 0) == unix.ESRCH }
