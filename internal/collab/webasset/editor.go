// Package webasset defines the reproducible gzip member shared by the
// collaboration editor build and the desktop updater.
package webasset

import (
	"compress/gzip"
	"io"
	"runtime"
)

// The name also identifies a build that can apply editor-aware patches.
// A toolchain change can change deflate output, so keep those updates on
// the ordinary byte-for-byte patch path.
func EditorName() string { return "block-editor-v1-" + runtime.Version() + ".wasm" }

func EditorWriter(dst io.Writer) *gzip.Writer {
	w := gzip.NewWriter(dst)
	w.Name = EditorName()
	return w
}
