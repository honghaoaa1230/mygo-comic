package decode

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"runtime"
	"testing"
	"time"
)

func makeAnimatedGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{
		color.RGBA{R: 0, G: 0, B: 0, A: 0},
		color.RGBA{R: 255, G: 0, B: 0, A: 255},
		color.RGBA{R: 0, G: 0, B: 255, A: 255},
	}

	f0 := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			f0.SetColorIndex(x, y, 1) // solid red
		}
	}

	// Partial update on right half only (disposal none keeps left half red).
	f1 := image.NewPaletted(image.Rect(2, 0, 4, 4), pal)
	for y := 0; y < 4; y++ {
		for x := 2; x < 4; x++ {
			f1.SetColorIndex(x, y, 2) // blue on right half
		}
	}

	g := &gif.GIF{
		Image:    []*image.Paletted{f0, f1},
		Delay:    []int{8, 12}, // 80ms, 120ms
		Disposal: []byte{gif.DisposalNone, gif.DisposalNone},
		Config: image.Config{
			ColorModel: pal,
			Width:      4,
			Height:     4,
		},
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatalf("gif.EncodeAll: %v", err)
	}
	return buf.Bytes()
}

// build1x1VP8L builds a valid 1x1 lossless VP8L bitstream for an opaque RGBA pixel.
func build1x1VP8L(r, g, b, a uint8) []byte {
	var bits uint64
	var nbits uint
	var out []byte
	put := func(val uint64, n uint) {
		bits |= val << nbits
		nbits += n
		for nbits >= 8 {
			out = append(out, byte(bits&0xff))
			bits >>= 8
			nbits -= 8
		}
	}
	// VP8L signature
	out = append(out, 0x2f)
	// Header: width-1=0 (14b), height-1=0 (14b), alpha_is_used=1 (1b), version=0 (3b)
	put(0, 14)
	put(0, 14)
	put(1, 1)
	put(0, 3)
	// No transforms (0), no color cache (0), no meta prefix codes (0)
	put(0, 1)
	put(0, 1)
	put(0, 1)
	// 5 single-symbol simple Huffman trees: Green, Red, Blue, Alpha, Distance
	putSimple1 := func(sym uint8) {
		put(1, 1)         // simple code
		put(0, 1)         // 1 symbol
		put(1, 1)         // 8-bit symbol
		put(uint64(sym), 8)
	}
	putSimple1(g)
	putSimple1(r)
	putSimple1(b)
	putSimple1(a)
	putSimple1(0) // distance
	if nbits > 0 {
		out = append(out, byte(bits&0xff))
	}
	return out
}

func makeAnimatedWebP(t *testing.T) []byte {
	t.Helper()
	writeChunk := func(dst *bytes.Buffer, tag string, payload []byte) {
		dst.WriteString(tag)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
		dst.Write(sz[:])
		dst.Write(payload)
		if len(payload)&1 == 1 {
			dst.WriteByte(0)
		}
	}

	makeANMF := func(vp8l []byte, durationMs uint32) []byte {
		var p bytes.Buffer
		// 16-byte ANMF header: X(3), Y(3), W-1(3), H-1(3), Duration(3), Flags(1)
		p.Write([]byte{0, 0, 0}) // X=0
		p.Write([]byte{0, 0, 0}) // Y=0
		p.Write([]byte{0, 0, 0}) // W-1=0 -> 1px
		p.Write([]byte{0, 0, 0}) // H-1=0 -> 1px
		p.Write([]byte{byte(durationMs), byte(durationMs >> 8), byte(durationMs >> 16)})
		p.WriteByte(0) // flags
		writeChunk(&p, "VP8L", vp8l)
		return p.Bytes()
	}

	var body bytes.Buffer
	body.WriteString("WEBP")

	// VP8X: flags = animation (0x02) | alpha (0x10) = 0x12, canvas 1x1
	vp8x := []byte{0x12, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	writeChunk(&body, "VP8X", vp8x)

	// ANIM: bgColor(4) + loopCount(2)
	anim := []byte{0, 0, 0, 0, 0, 0}
	writeChunk(&body, "ANIM", anim)

	// Frame 0: red, 90ms; Frame 1: green, 150ms
	writeChunk(&body, "ANMF", makeANMF(build1x1VP8L(255, 0, 0, 255), 90))
	writeChunk(&body, "ANMF", makeANMF(build1x1VP8L(0, 255, 0, 255), 150))

	var riff bytes.Buffer
	riff.WriteString("RIFF")
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(body.Len()))
	riff.Write(sz[:])
	riff.Write(body.Bytes())
	return riff.Bytes()
}

func TestDecodeAnimatedGIF(t *testing.T) {
	data := makeAnimatedGIF(t)
	media, err := DecodeMedia(data, "image/gif")
	if err != nil {
		t.Fatalf("DecodeMedia(gif): %v", err)
	}
	if !media.IsAnimated() || len(media.Frames) != 2 {
		t.Fatalf("expected 2-frame animated GIF, got frames=%d", len(media.Frames))
	}
	if media.Delays[0] != 80*time.Millisecond || media.Delays[1] != 120*time.Millisecond {
		t.Fatalf("unexpected GIF delays: %v", media.Delays)
	}

	f0, rem0 := media.FrameAt(10 * time.Millisecond)
	if f0 != media.Frames[0] || rem0 != 70*time.Millisecond {
		t.Fatalf("FrameAt(10ms) got same0=%v rem=%v", f0 == media.Frames[0], rem0)
	}
	f1, rem1 := media.FrameAt(100 * time.Millisecond)
	if f1 != media.Frames[1] || rem1 != 100*time.Millisecond {
		t.Fatalf("FrameAt(100ms) got same1=%v rem=%v", f1 == media.Frames[1], rem1)
	}
	// Wraps cleanly after 200ms total cycle.
	fWrap, _ := media.FrameAt(210 * time.Millisecond)
	if fWrap != media.Frames[0] {
		t.Fatalf("expected wrap-around to frame 0 at 210ms")
	}
}

func TestDecodeAnimatedWebP(t *testing.T) {
	data := makeAnimatedWebP(t)
	if !isAnimatedWebP(data) {
		t.Fatalf("isAnimatedWebP should detect VP8X+ANIM WebP")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("animated WebP ImageIO decoding verified on darwin")
	}

	media, err := DecodeMedia(data, "image/webp")
	if err != nil {
		t.Fatalf("DecodeMedia(animated webp): %v", err)
	}
	if !media.IsAnimated() || len(media.Frames) != 2 {
		t.Fatalf("expected 2-frame animated WebP, got frames=%d", len(media.Frames))
	}
	if media.Delays[0] != 90*time.Millisecond || media.Delays[1] != 150*time.Millisecond {
		t.Fatalf("unexpected WebP delays: %v (want [90ms 150ms])", media.Delays)
	}
}

func TestDecodeStaticPNGNotAnimated(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	media, err := DecodeMedia(buf.Bytes(), "image/png")
	if err != nil {
		t.Fatalf("DecodeMedia(png): %v", err)
	}
	if media.IsAnimated() || len(media.Frames) != 1 {
		t.Fatalf("static PNG should decode as 1 static frame, got %d", len(media.Frames))
	}
}

func TestDecodeThumbnail(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 200))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	bm, err := DecodeThumbnail(buf.Bytes(), "image/png", 100)
	if err != nil {
		t.Fatalf("DecodeThumbnail: %v", err)
	}
	w, h := bm.Size()
	if w != 100 || h != 50 {
		t.Fatalf("unexpected thumbnail dimensions %dx%d, want 100x50", w, h)
	}
}
