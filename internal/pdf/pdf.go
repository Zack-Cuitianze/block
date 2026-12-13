package pdf

import (
	"errors"
	"image"
)

var (
	// ErrUnsupported indicates that native PDF rendering is unavailable on this platform.
	ErrUnsupported = errors.New("native pdf rendering is not supported on this platform")
	// ErrLocked indicates that the PDF document is encrypted and requires a password.
	ErrLocked = errors.New("pdf document is password-protected")
	// ErrEmpty indicates that the PDF document has no renderable pages.
	ErrEmpty = errors.New("pdf document has no pages")
	// ErrInvalidPage indicates that the requested page index is out of range.
	ErrInvalidPage = errors.New("pdf page index out of range")
	// ErrClosed indicates that the PDF document has already been closed.
	ErrClosed = errors.New("pdf document is closed")
)

// PageSize holds a PDF page's logical dimensions in PDF points (1/72 inch)
// after applying the page's display rotation.
type PageSize struct {
	Width  float32
	Height float32
}

// Document represents an opened native PDF document ready for page rasterization.
type Document interface {
	PageCount() int
	PageSize(index int) (PageSize, error)
	RenderPage(index int, pixelW, pixelH int) (*image.RGBA, error)
	PageText(index int) (string, error)
	FullText() (string, error)
	Close() error
}

// NativeSupported reports whether the current platform supports native PDF rendering.
func NativeSupported() bool {
	return nativeSupported()
}

// Open opens a local PDF file for native rasterization.
func Open(path string) (Document, error) {
	return openNative(path)
}
