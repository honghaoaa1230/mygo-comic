//go:build darwin

package decode

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

const (
	kCGPDFMediaBox int32 = 0
	kCGPDFCropBox  int32 = 1

	defaultPDFWidth = 1600
	maxPDFDimension = 4096
)

// PDFDocument wraps a macOS CGPDFDocumentRef for thread-safe, zero-CGO page rendering.
type PDFDocument struct {
	mu       sync.Mutex
	cfData   uintptr
	provider uintptr
	doc      uintptr
	pages    int
	closed   bool
}

// OpenPDF parses in-memory PDF bytes using CoreGraphics.
func OpenPDF(data []byte) (*PDFDocument, error) {
	if len(data) == 0 {
		return nil, errors.New("decode: empty PDF data")
	}
	if err := ensurePlatformLoaded(); err != nil {
		return nil, err
	}

	cfData := cfDataCreate(0, &data[0], len(data))
	runtime.KeepAlive(data)
	if cfData == 0 {
		return nil, errors.New("decode: CFDataCreate failed")
	}

	provider := cgDataProviderCreateWithCFData(cfData)
	if provider == 0 {
		cfRelease(cfData)
		return nil, errors.New("decode: CGDataProviderCreateWithCFData failed")
	}

	doc := cgPDFDocumentCreateWithProvider(provider)
	if doc == 0 {
		cgDataProviderRelease(provider)
		cfRelease(cfData)
		return nil, errors.New("decode: invalid PDF document")
	}

	pages := int(cgPDFDocumentGetNumberOfPages(doc))
	return &PDFDocument{
		cfData:   cfData,
		provider: provider,
		doc:      doc,
		pages:    pages,
	}, nil
}

// PageCount returns the number of pages in the PDF document.
func (d *PDFDocument) PageCount() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.doc == 0 {
		return 0
	}
	return d.pages
}

// RenderPage rasterizes the 0-based pageIdx onto an opaque white background scaled to targetWidth.
func (d *PDFDocument) RenderPage(pageIdx int, targetWidth int) (*ui.Bitmap, error) {
	rgba, err := d.renderPageRGBA(pageIdx, targetWidth)
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(rgba), nil
}

func (d *PDFDocument) renderPageRGBA(pageIdx int, targetWidth int) (*image.RGBA, error) {
	if d == nil {
		return nil, errors.New("decode: nil PDF document")
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.closed || d.doc == 0 {
		return nil, errors.New("decode: PDF document is closed")
	}
	if pageIdx < 0 || pageIdx >= d.pages {
		return nil, fmt.Errorf("decode: PDF page index %d out of range [0, %d)", pageIdx, d.pages)
	}

	page := cgPDFDocumentGetPage(d.doc, uint(pageIdx+1))
	if page == 0 {
		return nil, fmt.Errorf("decode: CGPDFDocumentGetPage(%d) returned nil", pageIdx+1)
	}

	box := cgPDFPageGetBoxRect(page, kCGPDFCropBox)
	if box.Size.W <= 0 || box.Size.H <= 0 {
		box = cgPDFPageGetBoxRect(page, kCGPDFMediaBox)
	}
	if box.Size.W <= 0 || box.Size.H <= 0 {
		return nil, fmt.Errorf("decode: invalid PDF page box dimensions %gx%g", box.Size.W, box.Size.H)
	}

	if targetWidth <= 0 {
		targetWidth = defaultPDFWidth
	}
	if targetWidth > maxPDFDimension {
		targetWidth = maxPDFDimension
	}

	scale := float64(targetWidth) / box.Size.W
	w := max(1, int(math.Round(box.Size.W*scale)))
	h := max(1, int(math.Round(box.Size.H*scale)))
	if h > maxPDFDimension {
		scale = float64(maxPDFDimension) / box.Size.H
		w = max(1, int(math.Round(box.Size.W*scale)))
		h = maxPDFDimension
	}

	rgba := image.NewRGBA(image.Rect(0, 0, w, h))

	cs := cgColorSpaceCreateDeviceRGB()
	if cs == 0 {
		return nil, errors.New("decode: CGColorSpaceCreateDeviceRGB failed")
	}
	defer cgColorSpaceRelease(cs)

	ctx := cgBitmapContextCreate(
		unsafe.Pointer(&rgba.Pix[0]),
		uint(w),
		uint(h),
		8,
		uint(rgba.Stride),
		cs,
		cgBitmapInfoRGBA,
	)
	if ctx == 0 {
		return nil, errors.New("decode: CGBitmapContextCreate failed")
	}
	defer cgContextRelease(ctx)

	cgContextSetRGBFillColor(ctx, 1, 1, 1, 1)
	cgContextFillRect(ctx, cgRect{
		Origin: cgPoint{X: 0, Y: 0},
		Size:   cgSize{W: float64(w), H: float64(h)},
	})

	cgContextScaleCTM(ctx, scale, scale)
	cgContextTranslateCTM(ctx, -box.Origin.X, -box.Origin.Y)
	cgContextDrawPDFPage(ctx, page)
	runtime.KeepAlive(rgba)

	return rgba, nil
}

// Close releases all underlying CoreGraphics and CoreFoundation resources.
func (d *PDFDocument) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.closed {
		return nil
	}
	d.closed = true

	if d.doc != 0 {
		cgPDFDocumentRelease(d.doc)
		d.doc = 0
	}
	if d.provider != 0 {
		cgDataProviderRelease(d.provider)
		d.provider = 0
	}
	if d.cfData != 0 {
		cfRelease(d.cfData)
		d.cfData = 0
	}
	return nil
}
