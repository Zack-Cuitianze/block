//go:build darwin

package pdf

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"
)

const (
	pdfDisplayBoxMediaBox int64 = 0
	pdfDisplayBoxCropBox  int64 = 1

	// kCGImageAlphaPremultipliedLast (1) with default byte order produces
	// byte-ordered R, G, B, A matching Go's image.RGBA layout.
	cgBitmapInfoRGBA uint32 = 1

	// kCGInterpolationHigh = 3.
	cgInterpolationHigh int32 = 3

	// Cap single-page rasterization to prevent extreme memory usage on huge zooms.
	maxRenderPixelEdge = 4096
)

type cgPoint struct {
	X float64
	Y float64
}

type cgSize struct {
	Width  float64
	Height float64
}

type cgRect struct {
	Origin cgPoint
	Size   cgSize
}

var (
	darwinPDFOnce  sync.Once
	darwinPDFReady bool

	clsNSAutoreleasePool objc.Class
	clsNSString          objc.Class
	clsNSURL             objc.Class
	clsPDFDocument       objc.Class

	selNew                 objc.SEL
	selDrain               objc.SEL
	selAlloc               objc.SEL
	selRelease             objc.SEL
	selStringWithUTF8      objc.SEL
	selFileURLWithPath     objc.SEL
	selInitWithURL         objc.SEL
	selIsLocked            objc.SEL
	selPageCount           objc.SEL
	selPageAtIndex         objc.SEL
	selBoundsForBox        objc.SEL
	selRotation            objc.SEL
	selDrawWithBoxToCtx    objc.SEL
	selRespondsToSelector  objc.SEL
	selString              objc.SEL
	selUTF8String          objc.SEL

	cgColorSpaceCreateDeviceRGB     func() uintptr
	cgColorSpaceRelease             func(cs uintptr)
	cgBitmapContextCreate           func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow, space uintptr, bitmapInfo uint32) uintptr
	cgContextRelease                func(ctx uintptr)
	cgContextSaveGState             func(ctx uintptr)
	cgContextRestoreGState          func(ctx uintptr)
	cgContextSetRGBFillColor        func(ctx uintptr, r, g, b, a float64)
	cgContextFillRect               func(ctx uintptr, rect cgRect)
	cgContextScaleCTM               func(ctx uintptr, sx, sy float64)
	cgContextSetInterpolationQual   func(ctx uintptr, quality int32)
	cgContextSetAllowsAntialiasing  func(ctx uintptr, allows bool)
	cgContextSetShouldAntialias     func(ctx uintptr, should bool)
	cgContextSetAllowsFontSmoothing func(ctx uintptr, allows bool)
	cgContextSetShouldSmoothFonts   func(ctx uintptr, should bool)
)

func ensureDarwinPDF() bool {
	darwinPDFOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
		if err != nil {
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/PDFKit.framework/PDFKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
			return
		}

		bind := func(fnPtr any, sym string) bool {
			addr, err := purego.Dlsym(cg, sym)
			if err != nil || addr == 0 {
				return false
			}
			purego.RegisterFunc(fnPtr, addr)
			return true
		}

		if !bind(&cgColorSpaceCreateDeviceRGB, "CGColorSpaceCreateDeviceRGB") ||
			!bind(&cgColorSpaceRelease, "CGColorSpaceRelease") ||
			!bind(&cgBitmapContextCreate, "CGBitmapContextCreate") ||
			!bind(&cgContextRelease, "CGContextRelease") ||
			!bind(&cgContextSaveGState, "CGContextSaveGState") ||
			!bind(&cgContextRestoreGState, "CGContextRestoreGState") ||
			!bind(&cgContextSetRGBFillColor, "CGContextSetRGBFillColor") ||
			!bind(&cgContextFillRect, "CGContextFillRect") ||
			!bind(&cgContextScaleCTM, "CGContextScaleCTM") ||
			!bind(&cgContextSetInterpolationQual, "CGContextSetInterpolationQuality") ||
			!bind(&cgContextSetAllowsAntialiasing, "CGContextSetAllowsAntialiasing") ||
			!bind(&cgContextSetShouldAntialias, "CGContextSetShouldAntialias") ||
			!bind(&cgContextSetAllowsFontSmoothing, "CGContextSetAllowsFontSmoothing") ||
			!bind(&cgContextSetShouldSmoothFonts, "CGContextSetShouldSmoothFonts") {
			return
		}

		clsNSAutoreleasePool = objc.GetClass("NSAutoreleasePool")
		clsNSString = objc.GetClass("NSString")
		clsNSURL = objc.GetClass("NSURL")
		clsPDFDocument = objc.GetClass("PDFDocument")
		if clsNSAutoreleasePool == 0 || clsNSString == 0 || clsNSURL == 0 || clsPDFDocument == 0 {
			return
		}

		selNew = objc.RegisterName("new")
		selDrain = objc.RegisterName("drain")
		selAlloc = objc.RegisterName("alloc")
		selRelease = objc.RegisterName("release")
		selStringWithUTF8 = objc.RegisterName("stringWithUTF8String:")
		selFileURLWithPath = objc.RegisterName("fileURLWithPath:")
		selInitWithURL = objc.RegisterName("initWithURL:")
		selIsLocked = objc.RegisterName("isLocked")
		selPageCount = objc.RegisterName("pageCount")
		selPageAtIndex = objc.RegisterName("pageAtIndex:")
		selBoundsForBox = objc.RegisterName("boundsForBox:")
		selRotation = objc.RegisterName("rotation")
		selDrawWithBoxToCtx = objc.RegisterName("drawWithBox:toContext:")
		selRespondsToSelector = objc.RegisterName("respondsToSelector:")
		selString = objc.RegisterName("string")
		selUTF8String = objc.RegisterName("UTF8String")

		darwinPDFReady = true
	})
	return darwinPDFReady
}

func nativeSupported() bool {
	return ensureDarwinPDF()
}

type darwinPageMeta struct {
	size PageSize
	box  int64
}

type darwinDocument struct {
	mu     sync.Mutex
	doc    objc.ID
	pages  []darwinPageMeta
	closed bool
}

func openNative(path string) (Document, error) {
	if !ensureDarwinPDF() {
		return nil, ErrUnsupported
	}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("pdf path cannot be empty")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, errors.New("pdf path is a directory")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pool := objc.Send[objc.ID](objc.ID(clsNSAutoreleasePool), selNew)
	if pool != 0 {
		defer objc.Send[uintptr](pool, selDrain)
	}

	nsPath := objc.Send[objc.ID](objc.ID(clsNSString), selStringWithUTF8, absPath)
	if nsPath == 0 {
		return nil, errors.New("failed to construct NSString for pdf path")
	}
	nsURL := objc.Send[objc.ID](objc.ID(clsNSURL), selFileURLWithPath, nsPath)
	if nsURL == 0 {
		return nil, errors.New("failed to construct NSURL for pdf path")
	}
	allocDoc := objc.Send[objc.ID](objc.ID(clsPDFDocument), selAlloc)
	if allocDoc == 0 {
		return nil, errors.New("failed to allocate PDFDocument")
	}
	doc := objc.Send[objc.ID](allocDoc, selInitWithURL, nsURL)
	if doc == 0 {
		return nil, errors.New("unable to open pdf document")
	}

	if objc.Send[bool](doc, selIsLocked) {
		objc.Send[uintptr](doc, selRelease)
		return nil, ErrLocked
	}

	count := int(objc.Send[uint64](doc, selPageCount))
	if count <= 0 {
		objc.Send[uintptr](doc, selRelease)
		return nil, ErrEmpty
	}

	pages := make([]darwinPageMeta, count)
	for i := 0; i < count; i++ {
		page := objc.Send[objc.ID](doc, selPageAtIndex, uint64(i))
		if page == 0 {
			pages[i] = darwinPageMeta{size: PageSize{Width: 612, Height: 792}, box: pdfDisplayBoxCropBox}
			continue
		}
		boxKind := pdfDisplayBoxCropBox
		rect := objc.Send[cgRect](page, selBoundsForBox, boxKind)
		if rect.Size.Width <= 0 || rect.Size.Height <= 0 {
			boxKind = pdfDisplayBoxMediaBox
			rect = objc.Send[cgRect](page, selBoundsForBox, boxKind)
		}
		w, h := rect.Size.Width, rect.Size.Height
		if w <= 0 {
			w = 612
		}
		if h <= 0 {
			h = 792
		}
		rot := objc.Send[int64](page, selRotation)
		normRot := ((rot % 360) + 360) % 360
		if normRot == 90 || normRot == 270 {
			w, h = h, w
		}
		pages[i] = darwinPageMeta{
			size: PageSize{Width: float32(w), Height: float32(h)},
			box:  boxKind,
		}
	}

	d := &darwinDocument{
		doc:   doc,
		pages: pages,
	}
	runtime.SetFinalizer(d, func(doc *darwinDocument) {
		_ = doc.Close()
	})
	return d, nil
}

func (d *darwinDocument) PageCount() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0
	}
	return len(d.pages)
}

func (d *darwinDocument) PageSize(index int) (PageSize, error) {
	if d == nil {
		return PageSize{}, ErrClosed
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return PageSize{}, ErrClosed
	}
	if index < 0 || index >= len(d.pages) {
		return PageSize{}, ErrInvalidPage
	}
	return d.pages[index].size, nil
}

func (d *darwinDocument) RenderPage(index int, pixelW, pixelH int) (*image.RGBA, error) {
	if d == nil {
		return nil, ErrClosed
	}
	if pixelW <= 0 || pixelH <= 0 {
		return nil, fmt.Errorf("invalid render pixel size %dx%d", pixelW, pixelH)
	}
	if pixelW > maxRenderPixelEdge || pixelH > maxRenderPixelEdge {
		scale := float64(maxRenderPixelEdge) / float64(max(pixelW, pixelH))
		pixelW = max(int(float64(pixelW)*scale+0.5), 1)
		pixelH = max(int(float64(pixelH)*scale+0.5), 1)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.doc == 0 {
		return nil, ErrClosed
	}
	if index < 0 || index >= len(d.pages) {
		return nil, ErrInvalidPage
	}
	meta := d.pages[index]

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pool := objc.Send[objc.ID](objc.ID(clsNSAutoreleasePool), selNew)
	if pool != 0 {
		defer objc.Send[uintptr](pool, selDrain)
	}

	page := objc.Send[objc.ID](d.doc, selPageAtIndex, uint64(index))
	if page == 0 {
		return nil, ErrInvalidPage
	}
	if !objc.Send[bool](page, selRespondsToSelector, selDrawWithBoxToCtx) {
		return nil, ErrUnsupported
	}

	img := image.NewRGBA(image.Rect(0, 0, pixelW, pixelH))
	cs := cgColorSpaceCreateDeviceRGB()
	if cs == 0 {
		return nil, errors.New("CGColorSpaceCreateDeviceRGB failed")
	}
	defer cgColorSpaceRelease(cs)

	ctx := cgBitmapContextCreate(
		unsafe.Pointer(&img.Pix[0]),
		uintptr(pixelW),
		uintptr(pixelH),
		8,
		uintptr(img.Stride),
		cs,
		cgBitmapInfoRGBA,
	)
	if ctx == 0 {
		return nil, errors.New("CGBitmapContextCreate failed")
	}
	defer cgContextRelease(ctx)

	// Fill crisp white paper background before drawing the PDF page.
	cgContextSetRGBFillColor(ctx, 1, 1, 1, 1)
	cgContextFillRect(ctx, cgRect{
		Origin: cgPoint{X: 0, Y: 0},
		Size:   cgSize{Width: float64(pixelW), Height: float64(pixelH)},
	})

	cgContextSaveGState(ctx)
	cgContextSetInterpolationQual(ctx, cgInterpolationHigh)
	cgContextSetAllowsAntialiasing(ctx, true)
	cgContextSetShouldAntialias(ctx, true)
	cgContextSetAllowsFontSmoothing(ctx, true)
	cgContextSetShouldSmoothFonts(ctx, true)

	sx := float64(pixelW) / float64(meta.size.Width)
	sy := float64(pixelH) / float64(meta.size.Height)
	cgContextScaleCTM(ctx, sx, sy)

	objc.Send[uintptr](page, selDrawWithBoxToCtx, meta.box, ctx)
	cgContextRestoreGState(ctx)

	runtime.KeepAlive(img)
	return img, nil
}

func nsStringToGo(nsStr objc.ID) string {
	if nsStr == 0 {
		return ""
	}
	ptr := objc.Send[*byte](nsStr, selUTF8String)
	if ptr == nil {
		return ""
	}
	return unix.BytePtrToString(ptr)
}

func (d *darwinDocument) PageText(index int) (string, error) {
	if d == nil {
		return "", ErrClosed
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.doc == 0 {
		return "", ErrClosed
	}
	if index < 0 || index >= len(d.pages) {
		return "", ErrInvalidPage
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pool := objc.Send[objc.ID](objc.ID(clsNSAutoreleasePool), selNew)
	if pool != 0 {
		defer objc.Send[uintptr](pool, selDrain)
	}
	page := objc.Send[objc.ID](d.doc, selPageAtIndex, uint64(index))
	if page == 0 {
		return "", ErrInvalidPage
	}
	if !objc.Send[bool](page, selRespondsToSelector, selString) {
		return "", nil
	}
	return nsStringToGo(objc.Send[objc.ID](page, selString)), nil
}

func (d *darwinDocument) FullText() (string, error) {
	if d == nil {
		return "", ErrClosed
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.doc == 0 {
		return "", ErrClosed
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pool := objc.Send[objc.ID](objc.ID(clsNSAutoreleasePool), selNew)
	if pool != 0 {
		defer objc.Send[uintptr](pool, selDrain)
	}
	if !objc.Send[bool](d.doc, selRespondsToSelector, selString) {
		return "", nil
	}
	return nsStringToGo(objc.Send[objc.ID](d.doc, selString)), nil
}

func (d *darwinDocument) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	doc := d.doc
	d.doc = 0
	d.pages = nil
	d.closed = true
	d.mu.Unlock()

	runtime.SetFinalizer(d, nil)
	if doc != 0 {
		runtime.LockOSThread()
		pool := objc.Send[objc.ID](objc.ID(clsNSAutoreleasePool), selNew)
		objc.Send[uintptr](doc, selRelease)
		if pool != 0 {
			objc.Send[uintptr](pool, selDrain)
		}
		runtime.UnlockOSThread()
	}
	return nil
}
