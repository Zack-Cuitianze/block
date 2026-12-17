//go:build !windows

package updater

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureDetachedProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func stopWatcherProcess(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func isWindowsDeltaEligible() (string, bool) {
	return "", false
}

func armWindowsExitUpdater(_ string, _ *VerifiedRecord) (preparedStageRecord, error) {
	return preparedStageRecord{}, nil
}

func launchWindowsUpdater(_ string) error {
	return errors.New("windows installer launch is not supported on this platform")
}

func consumeLastUpdateError() string {
	return ""
}
