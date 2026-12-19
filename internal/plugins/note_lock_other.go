//go:build !windows && !darwin && !linux

package plugins

import "os"

func lockNotes(f *os.File, desktop bool) error { return os.ErrInvalid }
func desktopGone(pid int) bool                 { return false }

func noteChangeTime(*os.File) int64 { return 0 }
