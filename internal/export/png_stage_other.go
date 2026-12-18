//go:build !darwin

package export

import "os"

func stagePNG([]byte) *os.File       { return nil }
func clonePNG(*os.File, string) bool { return false }
