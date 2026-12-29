//go:build darwin

package decode

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cgImageAlphaPremultipliedLast = 1
	cgBitmapByteOrder32Big        = 4 << 12
	cgBitmapInfoRGBA              = cgImageAlphaPremultipliedLast | cgBitmapByteOrder32Big

	cfStringEncodingUTF8 = 0x08000100
	cfNumberFloat64Type  = 6

	maxPlatformImageDim = 32768
)

type cgPoint struct {
	X, Y float64
}

type cgSize struct {
	W, H float64
}

type cgRect struct {
	Origin cgPoint
	Size   cgSize
}

var (
	platformOnce sync.Once
	platformErr  error

	// CoreFoundation
	cfDataCreate              func(allocator uintptr, bytes *byte, length int) uintptr
	cfRelease                 func(cf uintptr)
	cfStringCreateWithCString func(alloc uintptr, cstr *byte, encoding uint32) uintptr
	cfDictionaryGetValue      func(dict uintptr, key uintptr) uintptr
	cfNumberGetValue          func(num uintptr, numType int, valuePtr unsafe.Pointer) bool

	// ImageIO
	cgImageSourceCreateWithData        func(data uintptr, options uintptr) uintptr
	cgImageSourceGetCount              func(isrc uintptr) uint
	cgImageSourceCreateImageAtIndex    func(isrc uintptr, index uint, options uintptr) uintptr
	cgImageSourceCopyPropertiesAtIndex func(isrc uintptr, index uint, options uintptr) uintptr

	// Cached CFStringRef property keys for animated frame delays
	cfKeyDicts           []uintptr
	cfKeyUnclampedDelay  uintptr
	cfKeyDelay           uintptr

	// CoreGraphics - Image & BitmapContext
	cgImageGetWidth           func(img uintptr) uint
	cgImageGetHeight          func(img uintptr) uint
	cgImageRelease            func(img uintptr)
	cgColorSpaceCreateDeviceRGB func() uintptr
	cgColorSpaceRelease       func(space uintptr)
	cgBitmapContextCreate     func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow uint, space uintptr, bitmapInfo uint32) uintptr
	cgContextRelease          func(ctx uintptr)
	cgContextDrawImage        func(ctx uintptr, rect cgRect, img uintptr)
	cgContextSetRGBFillColor  func(ctx uintptr, r, g, b, a float64)
	cgContextFillRect         func(ctx uintptr, rect cgRect)
	cgContextScaleCTM         func(ctx uintptr, sx, sy float64)
	cgContextTranslateCTM     func(ctx uintptr, tx, ty float64)
	cgContextDrawPDFPage      func(ctx uintptr, page uintptr)

	// CoreGraphics - PDF
	cgDataProviderCreateWithCFData  func(data uintptr) uintptr
	cgDataProviderRelease           func(provider uintptr)
	cgPDFDocumentCreateWithProvider func(provider uintptr) uintptr
	cgPDFDocumentRelease            func(doc uintptr)
	cgPDFDocumentGetNumberOfPages   func(doc uintptr) uint
	cgPDFDocumentGetPage            func(doc uintptr, pageNumber uint) uintptr
	cgPDFPageGetBoxRect             func(page uintptr, box int32) cgRect
)

func ensurePlatformLoaded() error {
	platformOnce.Do(func() {
		defer func() {
			if r := recover(); r != nil {
				platformErr = fmt.Errorf("decode: load macOS frameworks: %v", r)
			}
		}()

		openFramework := func(path string) uintptr {
			h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil {
				panic(err)
			}
			return h
		}

		cf := openFramework("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
		cg := openFramework("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
		iio := openFramework("/System/Library/Frameworks/ImageIO.framework/ImageIO")

		purego.RegisterLibFunc(&cfDataCreate, cf, "CFDataCreate")
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfDictionaryGetValue, cf, "CFDictionaryGetValue")
		purego.RegisterLibFunc(&cfNumberGetValue, cf, "CFNumberGetValue")

		purego.RegisterLibFunc(&cgImageSourceCreateWithData, iio, "CGImageSourceCreateWithData")
		purego.RegisterLibFunc(&cgImageSourceGetCount, iio, "CGImageSourceGetCount")
		purego.RegisterLibFunc(&cgImageSourceCreateImageAtIndex, iio, "CGImageSourceCreateImageAtIndex")
		purego.RegisterLibFunc(&cgImageSourceCopyPropertiesAtIndex, iio, "CGImageSourceCopyPropertiesAtIndex")

		makeCFStr := func(s string) uintptr {
			b := append([]byte(s), 0)
			ref := cfStringCreateWithCString(0, &b[0], cfStringEncodingUTF8)
			runtime.KeepAlive(b)
			return ref
		}
		cfKeyDicts = []uintptr{
			makeCFStr("{WebP}"),
			makeCFStr("{GIF}"),
			makeCFStr("{PNG}"),
			makeCFStr("{HEICS}"),
		}
		cfKeyUnclampedDelay = makeCFStr("UnclampedDelayTime")
		cfKeyDelay = makeCFStr("DelayTime")

		purego.RegisterLibFunc(&cgImageGetWidth, cg, "CGImageGetWidth")
		purego.RegisterLibFunc(&cgImageGetHeight, cg, "CGImageGetHeight")
		purego.RegisterLibFunc(&cgImageRelease, cg, "CGImageRelease")
		purego.RegisterLibFunc(&cgColorSpaceCreateDeviceRGB, cg, "CGColorSpaceCreateDeviceRGB")
		purego.RegisterLibFunc(&cgColorSpaceRelease, cg, "CGColorSpaceRelease")
		purego.RegisterLibFunc(&cgBitmapContextCreate, cg, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&cgContextRelease, cg, "CGContextRelease")
		purego.RegisterLibFunc(&cgContextDrawImage, cg, "CGContextDrawImage")
		purego.RegisterLibFunc(&cgContextSetRGBFillColor, cg, "CGContextSetRGBFillColor")
		purego.RegisterLibFunc(&cgContextFillRect, cg, "CGContextFillRect")
		purego.RegisterLibFunc(&cgContextScaleCTM, cg, "CGContextScaleCTM")
		purego.RegisterLibFunc(&cgContextTranslateCTM, cg, "CGContextTranslateCTM")
		purego.RegisterLibFunc(&cgContextDrawPDFPage, cg, "CGContextDrawPDFPage")

		purego.RegisterLibFunc(&cgDataProviderCreateWithCFData, cg, "CGDataProviderCreateWithCFData")
		purego.RegisterLibFunc(&cgDataProviderRelease, cg, "CGDataProviderRelease")
		purego.RegisterLibFunc(&cgPDFDocumentCreateWithProvider, cg, "CGPDFDocumentCreateWithProvider")
		purego.RegisterLibFunc(&cgPDFDocumentRelease, cg, "CGPDFDocumentRelease")
		purego.RegisterLibFunc(&cgPDFDocumentGetNumberOfPages, cg, "CGPDFDocumentGetNumberOfPages")
		purego.RegisterLibFunc(&cgPDFDocumentGetPage, cg, "CGPDFDocumentGetPage")
		purego.RegisterLibFunc(&cgPDFPageGetBoxRect, cg, "CGPDFPageGetBoxRect")
	})
	return platformErr
}

func renderCGImage(cgImg uintptr, targetW, targetH int) (*image.RGBA, error) {
	uw := cgImageGetWidth(cgImg)
	uh := cgImageGetHeight(cgImg)
	if uw == 0 || uh == 0 || uw > maxPlatformImageDim || uh > maxPlatformImageDim {
		return nil, fmt.Errorf("decode: invalid image dimensions %dx%d", uw, uh)
	}
	w, h := int(uw), int(uh)
	if targetW > 0 && targetH > 0 {
		w, h = targetW, targetH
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

	rect := cgRect{
		Origin: cgPoint{X: 0, Y: 0},
		Size:   cgSize{W: float64(w), H: float64(h)},
	}
	cgContextDrawImage(ctx, rect, cgImg)
	runtime.KeepAlive(rgba)
	return rgba, nil
}

func extractCGFrameDelay(src uintptr, index uint) time.Duration {
	props := cgImageSourceCopyPropertiesAtIndex(src, index, 0)
	if props == 0 {
		return defaultAnimFrameDelay
	}
	defer cfRelease(props)

	readDelay := func(subDict uintptr, key uintptr) (float64, bool) {
		if subDict == 0 || key == 0 {
			return 0, false
		}
		valRef := cfDictionaryGetValue(subDict, key)
		if valRef == 0 {
			return 0, false
		}
		var sec float64
		if cfNumberGetValue(valRef, cfNumberFloat64Type, unsafe.Pointer(&sec)) && sec > 0 {
			return sec, true
		}
		return 0, false
	}

	for _, dictKey := range cfKeyDicts {
		if dictKey == 0 {
			continue
		}
		sub := cfDictionaryGetValue(props, dictKey)
		if sub == 0 {
			continue
		}
		if sec, ok := readDelay(sub, cfKeyUnclampedDelay); ok {
			return normalizeFrameDelay(time.Duration(sec * float64(time.Second)))
		}
		if sec, ok := readDelay(sub, cfKeyDelay); ok {
			return normalizeFrameDelay(time.Duration(sec * float64(time.Second)))
		}
	}
	return defaultAnimFrameDelay
}

func decodePlatformImage(data []byte) (image.Image, error) {
	if len(data) == 0 {
		return nil, errEmptyImage
	}
	if err := ensurePlatformLoaded(); err != nil {
		return nil, err
	}

	cfData := cfDataCreate(0, &data[0], len(data))
	runtime.KeepAlive(data)
	if cfData == 0 {
		return nil, errors.New("decode: CFDataCreate failed")
	}
	defer cfRelease(cfData)

	src := cgImageSourceCreateWithData(cfData, 0)
	if src == 0 {
		return nil, errors.New("decode: CGImageSourceCreateWithData failed")
	}
	defer cfRelease(src)

	cgImg := cgImageSourceCreateImageAtIndex(src, 0, 0)
	if cgImg == 0 {
		return nil, errors.New("decode: unsupported or corrupt image")
	}
	defer cgImageRelease(cgImg)

	return renderCGImage(cgImg, 0, 0)
}

func decodePlatformThumbnail(data []byte, maxEdge int) (image.Image, error) {
	if len(data) == 0 {
		return nil, errEmptyImage
	}
	if err := ensurePlatformLoaded(); err != nil {
		return nil, err
	}

	cfData := cfDataCreate(0, &data[0], len(data))
	runtime.KeepAlive(data)
	if cfData == 0 {
		return nil, errors.New("decode: CFDataCreate failed")
	}
	defer cfRelease(cfData)

	src := cgImageSourceCreateWithData(cfData, 0)
	if src == 0 {
		return nil, errors.New("decode: CGImageSourceCreateWithData failed")
	}
	defer cfRelease(src)

	cgImg := cgImageSourceCreateImageAtIndex(src, 0, 0)
	if cgImg == 0 {
		return nil, errors.New("decode: unsupported or corrupt image")
	}
	defer cgImageRelease(cgImg)

	tw, th := fitThumbnailDims(int(cgImageGetWidth(cgImg)), int(cgImageGetHeight(cgImg)), maxEdge)
	return renderCGImage(cgImg, tw, th)
}

func decodePlatformMedia(data []byte) ([]image.Image, []time.Duration, error) {
	if len(data) == 0 {
		return nil, nil, errEmptyImage
	}
	if err := ensurePlatformLoaded(); err != nil {
		return nil, nil, err
	}

	cfData := cfDataCreate(0, &data[0], len(data))
	runtime.KeepAlive(data)
	if cfData == 0 {
		return nil, nil, errors.New("decode: CFDataCreate failed")
	}
	defer cfRelease(cfData)

	src := cgImageSourceCreateWithData(cfData, 0)
	if src == 0 {
		return nil, nil, errors.New("decode: CGImageSourceCreateWithData failed")
	}
	defer cfRelease(src)

	count := int(cgImageSourceGetCount(src))
	if count <= 0 {
		return nil, nil, errors.New("decode: unsupported or corrupt image")
	}

	if count == 1 {
		cgImg := cgImageSourceCreateImageAtIndex(src, 0, 0)
		if cgImg == 0 {
			return nil, nil, errors.New("decode: unsupported or corrupt image")
		}
		defer cgImageRelease(cgImg)
		img, err := renderCGImage(cgImg, 0, 0)
		if err != nil {
			return nil, nil, err
		}
		return []image.Image{img}, nil, nil
	}

	if count > maxAnimatedFrames {
		count = maxAnimatedFrames
	}

	firstImg := cgImageSourceCreateImageAtIndex(src, 0, 0)
	if firstImg == 0 {
		return nil, nil, errors.New("decode: failed to decode first animation frame")
	}
	fw := int(cgImageGetWidth(firstImg))
	fh := int(cgImageGetHeight(firstImg))
	targetW, targetH := fitAnimatedTargetDims(fw, fh, count)
	firstRGBA, err := renderCGImage(firstImg, targetW, targetH)
	cgImageRelease(firstImg)
	if err != nil {
		return nil, nil, err
	}

	frames := make([]image.Image, 0, count)
	delays := make([]time.Duration, 0, count)
	frames = append(frames, firstRGBA)
	delays = append(delays, extractCGFrameDelay(src, 0))

	for i := 1; i < count; i++ {
		cgImg := cgImageSourceCreateImageAtIndex(src, uint(i), 0)
		if cgImg == 0 {
			continue
		}
		rgba, rerr := renderCGImage(cgImg, targetW, targetH)
		cgImageRelease(cgImg)
		if rerr != nil {
			continue
		}
		frames = append(frames, rgba)
		delays = append(delays, extractCGFrameDelay(src, uint(i)))
	}

	return frames, delays, nil
}
