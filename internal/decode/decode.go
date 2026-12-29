package decode

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/webp"
)

type imageFormat uint8

const (
	formatUnknown imageFormat = iota
	formatJPEG
	formatPNG
	formatGIF
	formatWebP
)

var errEmptyImage = errors.New("decode: empty image data")

// DecodeBitmap decodes raster image bytes into a mygo ui.Bitmap.
// JPEG, PNG, and GIF take ui.DecodeBitmap's fast path (preserving EXIF orientation);
// WebP tries golang.org/x/image/webp; animated WebP, AVIF, HEIC, BMP, TIFF, JXL,
// or any decode error falls back to the platform decoder.
func DecodeBitmap(data []byte, mime string) (*ui.Bitmap, error) {
	if len(data) == 0 {
		return nil, errEmptyImage
	}

	switch detectFormat(data, mime) {
	case formatJPEG, formatPNG, formatGIF:
		if bmp, err := ui.DecodeBitmap(data); err == nil {
			return bmp, nil
		}
	case formatWebP:
		if img, err := webp.Decode(bytes.NewReader(data)); err == nil {
			return ui.NewBitmap(img), nil
		}
	}

	img, err := decodePlatformImage(data)
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(img), nil
}

// DecodeImage decodes raster image bytes into a standard Go image.Image.
func DecodeImage(data []byte, mime string) (image.Image, error) {
	if len(data) == 0 {
		return nil, errEmptyImage
	}

	switch detectFormat(data, mime) {
	case formatJPEG, formatPNG, formatGIF:
		if img, _, err := image.Decode(bytes.NewReader(data)); err == nil {
			return img, nil
		}
	case formatWebP:
		if img, err := webp.Decode(bytes.NewReader(data)); err == nil {
			return img, nil
		}
	}

	return decodePlatformImage(data)
}

func detectFormat(data []byte, mime string) imageFormat {
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return formatJPEG
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}) {
		return formatPNG
	}
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))) {
		return formatGIF
	}
	if len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return formatWebP
	}

	if base, _, ok := strings.Cut(mime, ";"); ok {
		mime = base
	}
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/jpg", "image/jfif", "image/pjpeg":
		return formatJPEG
	case "image/png":
		return formatPNG
	case "image/gif":
		return formatGIF
	case "image/webp":
		return formatWebP
	default:
		return formatUnknown
	}
}
