//go:build !darwin && !linux && !windows

package files

import "os"

func swapFilesInDir(_ *os.Root, _, _ string) (bool, error) {
	return false, nil
}

func renameExclusive(from, to string) error {
	// Platforms without a native no-replace rename retain the original
	// existence check immediately before the move.
	if _, err := os.Lstat(to); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return os.ErrExist
	}
	return os.Rename(from, to)
}
