package decode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/gif"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/webp"
)

const (
	defaultAnimFrameDelay = 100 * time.Millisecond
	minAnimFrameDelay     = 16 * time.Millisecond
	maxAnimatedFrames     = 300
	maxAnimatedBytes      = 160 << 20 // 160 MiB decoded RGBA budget per animated page
)

// PageMedia holds a decoded comic page: either a static bitmap or a multi-frame animation.
type PageMedia struct {
	Frames        []*ui.Bitmap
	Delays        []time.Duration
	totalDuration time.Duration
}

// NewStaticMedia wraps a single static bitmap as a PageMedia.
func NewStaticMedia(bm *ui.Bitmap) *PageMedia {
	if bm == nil {
		return nil
	}
	return &PageMedia{Frames: []*ui.Bitmap{bm}}
}

// NewAnimatedMedia wraps multi-frame bitmaps and their per-frame delays.
func NewAnimatedMedia(frames []*ui.Bitmap, delays []time.Duration) *PageMedia {
	if len(frames) == 0 {
		return nil
	}
	if len(frames) == 1 {
		return NewStaticMedia(frames[0])
	}
	norm := make([]time.Duration, len(frames))
	var total time.Duration
	for i := range frames {
		var d time.Duration
		if i < len(delays) {
			d = delays[i]
		}
		d = normalizeFrameDelay(d)
		norm[i] = d
		total += d
	}
	return &PageMedia{
		Frames:        frames,
		Delays:        norm,
		totalDuration: total,
	}
}

func (m *PageMedia) Primary() *ui.Bitmap {
	if m == nil || len(m.Frames) == 0 {
		return nil
	}
	return m.Frames[0]
}

func (m *PageMedia) IsAnimated() bool {
	return m != nil && len(m.Frames) > 1
}

func (m *PageMedia) Size() (int, int) {
	if bm := m.Primary(); bm != nil {
		return bm.Size()
	}
	return 0, 0
}

// FrameAt returns the frame bitmap for elapsed playback time and how long until the next frame.
func (m *PageMedia) FrameAt(elapsed time.Duration) (*ui.Bitmap, time.Duration) {
	if m == nil || len(m.Frames) == 0 {
		return nil, 0
	}
	if len(m.Frames) == 1 || m.totalDuration <= 0 {
		return m.Frames[0], 0
	}
	if elapsed < 0 {
		elapsed = 0
	}
	pos := elapsed % m.totalDuration
	var acc time.Duration
	for i, d := range m.Delays {
		acc += d
		if pos < acc {
			rem := acc - pos
			if rem < time.Millisecond {
				rem = time.Millisecond
			}
			return m.Frames[i], rem
		}
	}
	last := len(m.Frames) - 1
	return m.Frames[last], m.Delays[last]
}

// normalizeFrameDelay applies browser-standard delay clamping:
// delays <= 10ms (such as 0ms in legacy GIFs/WebPs) default to 100ms,
// while valid fast delays are floored at 16ms (~60fps).
func normalizeFrameDelay(d time.Duration) time.Duration {
	if d <= 10*time.Millisecond {
		return defaultAnimFrameDelay
	}
	if d < minAnimFrameDelay {
		return minAnimFrameDelay
	}
	return d
}

// DecodeMedia decodes raster image bytes into a static or animated PageMedia.
// Supports animated GIF (pure Go with full disposal compositing), animated WebP,
// APNG, and animated HEIC (via platform ImageIO on macOS), as well as all static formats.
func DecodeMedia(data []byte, mime string) (*PageMedia, error) {
	if len(data) == 0 {
		return nil, errEmptyImage
	}

	switch detectFormat(data, mime) {
	case formatGIF:
		if media, err := decodeGIFMedia(data); err == nil {
			return media, nil
		}
		if bmp, err := ui.DecodeBitmap(data); err == nil {
			return NewStaticMedia(bmp), nil
		}

	case formatWebP:
		if !isAnimatedWebP(data) {
			if img, err := webp.Decode(bytes.NewReader(data)); err == nil {
				return NewStaticMedia(ui.NewBitmap(img)), nil
			}
		}

	case formatPNG:
		if !isAnimatedPNG(data) {
			if bmp, err := ui.DecodeBitmap(data); err == nil {
				return NewStaticMedia(bmp), nil
			}
		}

	case formatJPEG:
		if bmp, err := ui.DecodeBitmap(data); err == nil {
			return NewStaticMedia(bmp), nil
		}
	}

	imgs, delays, err := decodePlatformMedia(data)
	if err != nil {
		// Fall back to static webp/image decoding if platform decoder isn't available (non-darwin).
		if bmp, berr := DecodeBitmap(data, mime); berr == nil {
			return NewStaticMedia(bmp), nil
		}
		return nil, err
	}
	if len(imgs) == 0 {
		return nil, errors.New("decode: no frames decoded")
	}
	frames := make([]*ui.Bitmap, len(imgs))
	for i, img := range imgs {
		frames[i] = ui.NewBitmap(img)
	}
	if len(frames) == 1 {
		return NewStaticMedia(frames[0]), nil
	}
	return NewAnimatedMedia(frames, delays), nil
}

// isAnimatedWebP inspects the RIFF/WEBP container chunks for an animated WebP
// (VP8X header animation flag bit 0x02 or an ANIM chunk).
func isAnimatedWebP(data []byte) bool {
	if len(data) < 21 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return false
	}
	off := 12
	for off+8 <= len(data) {
		tag := string(data[off : off+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		payload := off + 8
		if tag == "VP8X" && payload < len(data) && (data[payload]&0x02) != 0 {
			return true
		}
		if tag == "ANIM" || tag == "ANMF" {
			return true
		}
		if chunkSize < 0 {
			break
		}
		// Chunks are padded to even byte boundaries.
		next := payload + chunkSize + (chunkSize & 1)
		if next <= off {
			break
		}
		off = next
	}
	return false
}

// isAnimatedPNG checks whether a PNG contains an acTL (animation control) chunk before IDAT.
func isAnimatedPNG(data []byte) bool {
	if len(data) < 16 || !bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}) {
		return false
	}
	off := 8
	for off+8 <= len(data) {
		chunkLen := int(binary.BigEndian.Uint32(data[off : off+4]))
		tag := string(data[off+4 : off+8])
		if tag == "acTL" {
			return true
		}
		if tag == "IDAT" || tag == "IEND" {
			return false
		}
		if chunkLen < 0 {
			break
		}
		next := off + 12 + chunkLen
		if next <= off {
			break
		}
		off = next
	}
	return false
}

func decodeGIFMedia(data []byte) (*PageMedia, error) {
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if len(g.Image) == 0 {
		return nil, errors.New("decode: empty gif")
	}
	if len(g.Image) == 1 {
		return NewStaticMedia(ui.NewBitmap(g.Image[0])), nil
	}

	w, h := g.Config.Width, g.Config.Height
	if w <= 0 || h <= 0 {
		b := g.Image[0].Bounds()
		w, h = b.Max.X, b.Max.Y
	}
	if w <= 0 || h <= 0 {
		return nil, errors.New("decode: invalid gif dimensions")
	}

	frameCount := min(len(g.Image), maxAnimatedFrames)
	canvasRect := image.Rect(0, 0, w, h)
	canvas := image.NewRGBA(canvasRect)

	frames := make([]*ui.Bitmap, 0, frameCount)
	delays := make([]time.Duration, 0, frameCount)

	for i := 0; i < frameCount; i++ {
		src := g.Image[i]
		disposal := byte(gif.DisposalNone)
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}

		var prev []byte
		if disposal == gif.DisposalPrevious {
			prev = make([]byte, len(canvas.Pix))
			copy(prev, canvas.Pix)
		}

		draw.Draw(canvas, src.Bounds(), src, src.Bounds().Min, draw.Over)

		snap := image.NewRGBA(canvasRect)
		copy(snap.Pix, canvas.Pix)
		frames = append(frames, ui.NewBitmap(snap))

		delayCs := 10
		if i < len(g.Delay) {
			delayCs = g.Delay[i]
		}
		delays = append(delays, normalizeFrameDelay(time.Duration(delayCs)*10*time.Millisecond))

		switch disposal {
		case gif.DisposalBackground:
			draw.Draw(canvas, src.Bounds(), image.Transparent, image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			if prev != nil {
				copy(canvas.Pix, prev)
			}
		}
	}

	return NewAnimatedMedia(frames, delays), nil
}

// fitAnimatedTargetDims scales dimensions down proportionally if total animated RGBA memory
// would exceed maxAnimatedBytes, preserving aspect ratio.
func fitAnimatedTargetDims(w, h, frameCount int) (int, int) {
	if w <= 0 || h <= 0 || frameCount <= 1 {
		return w, h
	}
	totalBytes := int64(w) * int64(h) * 4 * int64(frameCount)
	if totalBytes <= maxAnimatedBytes {
		return w, h
	}
	scale := math.Sqrt(float64(maxAnimatedBytes) / float64(totalBytes))
	nw := max(int(math.Floor(float64(w)*scale)), 1)
	nh := max(int(math.Floor(float64(h)*scale)), 1)
	return nw, nh
}

// DecodeThumbnail decodes raster image bytes directly into a downscaled ui.Bitmap
// whose longest edge is at most maxEdge pixels (preserving aspect ratio).
func DecodeThumbnail(data []byte, mime string, maxEdge int) (*ui.Bitmap, error) {
	if len(data) == 0 {
		return nil, errEmptyImage
	}
	if maxEdge <= 0 {
		maxEdge = 128
	}
	if img, err := decodePlatformThumbnail(data, maxEdge); err == nil && img != nil {
		return ui.NewBitmap(img), nil
	}
	img, err := DecodeImage(data, mime)
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(downscaleImageNearest(img, maxEdge)), nil
}

func fitThumbnailDims(w, h, maxEdge int) (int, int) {
	if w <= 0 || h <= 0 || maxEdge <= 0 {
		return w, h
	}
	if w <= maxEdge && h <= maxEdge {
		return w, h
	}
	if w >= h {
		nh := max(int(math.Round(float64(h)*float64(maxEdge)/float64(w))), 1)
		return maxEdge, nh
	}
	nw := max(int(math.Round(float64(w)*float64(maxEdge)/float64(h))), 1)
	return nw, maxEdge
}

func downscaleImageNearest(src image.Image, maxEdge int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	tw, th := fitThumbnailDims(w, h, maxEdge)
	if tw == w && th == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := b.Min.Y + y*h/th
		for x := 0; x < tw; x++ {
			sx := b.Min.X + x*w/tw
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}
