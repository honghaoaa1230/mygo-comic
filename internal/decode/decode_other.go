//go:build !darwin

package decode

import (
	"errors"
	"image"
	"time"
)

func decodePlatformImage(_ []byte) (image.Image, error) {
	return nil, errors.New("unsupported image format")
}

func decodePlatformMedia(_ []byte) ([]image.Image, []time.Duration, error) {
	return nil, nil, errors.New("unsupported image format")
}

func decodePlatformThumbnail(_ []byte, _ int) (image.Image, error) {
	return nil, errors.New("unsupported image format")
}
