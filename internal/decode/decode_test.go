package decode

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"runtime"
	"sync"
	"testing"
)

func makePatternImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			switch {
			case x < w/2 && y < h/2:
				img.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255}) // top-left: red
			case x >= w/2 && y < h/2:
				img.SetRGBA(x, y, color.RGBA{R: 0, G: 255, B: 0, A: 255}) // top-right: green
			case x < w/2 && y >= h/2:
				img.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 255, A: 255}) // bottom-left: blue
			default:
				img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 0, A: 255}) // bottom-right: yellow
			}
		}
	}
	return img
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

// encodeTestBMP24 builds an uncompressed 24-bit top-down/bottom-up BMP so DecodeBitmap
// exercises the platform decoder fallback (BMP is not in Go stdlib image.Decode).
func encodeTestBMP24(w, h int, c color.RGBA) []byte {
	rowStride := (w*3 + 3) &^ 3
	pixelSize := rowStride * h
	fileSize := 54 + pixelSize
	out := make([]byte, fileSize)

	// BITMAPFILEHEADER
	out[0], out[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(out[2:6], uint32(fileSize))
	binary.LittleEndian.PutUint32(out[10:14], 54)

	// BITMAPINFOHEADER
	binary.LittleEndian.PutUint32(out[14:18], 40)
	binary.LittleEndian.PutUint32(out[18:22], uint32(w))
	binary.LittleEndian.PutUint32(out[22:26], uint32(h))
	binary.LittleEndian.PutUint16(out[26:28], 1)
	binary.LittleEndian.PutUint16(out[28:30], 24)
	binary.LittleEndian.PutUint32(out[34:38], uint32(pixelSize))

	for y := range h {
		row := out[54+y*rowStride:]
		for x := range w {
			row[x*3+0] = c.B
			row[x*3+1] = c.G
			row[x*3+2] = c.R
		}
	}
	return out
}

func buildMinimalPDF(widthPt, heightPt int) []byte {
	stream := fmt.Sprintf("0 0 0 rg\n%d %d %d %d re f\n", widthPt/4, heightPt/4, widthPt/2, heightPt/2)

	objects := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		fmt.Sprintf("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Contents 4 0 R >>\nendobj\n", widthPt, heightPt),
		fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(stream), stream),
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = buf.Len()
		buf.WriteString(obj)
	}

	xrefStart := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objects)+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefStart)
	return buf.Bytes()
}

func TestDecodeBitmapFormats(t *testing.T) {
	src := makePatternImage(32, 24)
	pngData := encodeTestPNG(t, src)
	jpegData := encodeTestJPEG(t, src)

	// Valid 1x1 VP8 WebP image.
	webpData, err := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA=")
	if err != nil {
		t.Fatalf("decode base64 webp: %v", err)
	}

	tests := []struct {
		name  string
		data  []byte
		mime  string
		wantW int
		wantH int
	}{
		{name: "PNG", data: pngData, mime: "image/png", wantW: 32, wantH: 24},
		{name: "PNG_NoMime", data: pngData, mime: "", wantW: 32, wantH: 24},
		{name: "JPEG", data: jpegData, mime: "image/jpeg", wantW: 32, wantH: 24},
		{name: "JFIF_MIME", data: jpegData, mime: "image/jfif", wantW: 32, wantH: 24},
		{name: "WebP", data: webpData, mime: "image/webp", wantW: 1, wantH: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bmp, err := DecodeBitmap(tc.data, tc.mime)
			if err != nil {
				t.Fatalf("DecodeBitmap(%s): %v", tc.name, err)
			}
			w, h := bmp.Size()
			if w != tc.wantW || h != tc.wantH {
				t.Fatalf("DecodeBitmap(%s) size = %dx%d, want %dx%d", tc.name, w, h, tc.wantW, tc.wantH)
			}

			img, err := DecodeImage(tc.data, tc.mime)
			if err != nil {
				t.Fatalf("DecodeImage(%s): %v", tc.name, err)
			}
			b := img.Bounds()
			if b.Dx() != tc.wantW || b.Dy() != tc.wantH {
				t.Fatalf("DecodeImage(%s) bounds = %dx%d, want %dx%d", tc.name, b.Dx(), b.Dy(), tc.wantW, tc.wantH)
			}
		})
	}

	if _, err := DecodeBitmap(nil, "image/png"); err == nil {
		t.Fatal("expected error for empty image data")
	}
	if _, err := DecodeBitmap([]byte("not an image"), ""); err == nil {
		t.Fatal("expected error for invalid image data")
	}

	if got := detectFormat([]byte("unknown"), "image/jfif"); got != formatJPEG {
		t.Fatalf("detectFormat(image/jfif) = %v, want formatJPEG", got)
	}
	if got := detectFormat([]byte("unknown"), "image/pjpeg"); got != formatJPEG {
		t.Fatalf("detectFormat(image/pjpeg) = %v, want formatJPEG", got)
	}
}

func TestPlatformImageDecodeDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only platform decoder test")
	}

	src := makePatternImage(16, 16)
	pngData := encodeTestPNG(t, src)
	jpegData := encodeTestJPEG(t, src)
	bmpData := encodeTestBMP24(10, 8, color.RGBA{R: 12, G: 34, B: 56, A: 255})

	// Test direct ImageIO + CoreGraphics decoding on PNG (verifies CGRect + upright row order).
	img, err := decodePlatformImage(pngData)
	if err != nil {
		t.Fatalf("decodePlatformImage(PNG): %v", err)
	}
	rgba, ok := img.(*image.RGBA)
	if !ok {
		t.Fatalf("expected *image.RGBA, got %T", img)
	}
	if got := rgba.RGBAAt(2, 2); got != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("top-left pixel = %+v, want red", got)
	}
	if got := rgba.RGBAAt(12, 2); got != (color.RGBA{R: 0, G: 255, B: 0, A: 255}) {
		t.Fatalf("top-right pixel = %+v, want green", got)
	}
	if got := rgba.RGBAAt(2, 12); got != (color.RGBA{R: 0, G: 0, B: 255, A: 255}) {
		t.Fatalf("bottom-left pixel = %+v, want blue", got)
	}

	// Test direct platform decoding on JPEG.
	jImg, err := decodePlatformImage(jpegData)
	if err != nil {
		t.Fatalf("decodePlatformImage(JPEG): %v", err)
	}
	if jImg.Bounds().Dx() != 16 || jImg.Bounds().Dy() != 16 {
		t.Fatalf("JPEG bounds = %v, want 16x16", jImg.Bounds())
	}

	// Test DecodeBitmap fallback path using uncompressed BMP.
	bmp, err := DecodeBitmap(bmpData, "image/bmp")
	if err != nil {
		t.Fatalf("DecodeBitmap(BMP): %v", err)
	}
	if w, h := bmp.Size(); w != 10 || h != 8 {
		t.Fatalf("BMP bitmap size = %dx%d, want 10x8", w, h)
	}
}

func TestPDFDocumentDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only PDF rendering test")
	}

	pdfBytes := buildMinimalPDF(200, 400)
	doc, err := OpenPDF(pdfBytes)
	if err != nil {
		t.Fatalf("OpenPDF: %v", err)
	}
	defer func() {
		if err := doc.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	if got := doc.PageCount(); got != 1 {
		t.Fatalf("PageCount() = %d, want 1", got)
	}

	bmp, err := doc.RenderPage(0, 800)
	if err != nil {
		t.Fatalf("RenderPage(0, 800): %v", err)
	}
	w, h := bmp.Size()
	if w != 800 || h != 1600 {
		t.Fatalf("RenderPage(0, 800) size = %dx%d, want 800x1600", w, h)
	}

	// Inspect actual rendered RGBA pixels: opaque white margin and black inner rect.
	rgba, err := doc.renderPageRGBA(0, 800)
	if err != nil {
		t.Fatalf("renderPageRGBA(0, 800): %v", err)
	}
	hasWhite, hasBlack := false, false
	margin := rgba.RGBAAt(10, 10)
	if margin == (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		hasWhite = true
	}
	center := rgba.RGBAAt(w/2, h/2)
	if center == (color.RGBA{R: 0, G: 0, B: 0, A: 255}) {
		hasBlack = true
	}
	if !hasWhite || !hasBlack {
		t.Fatalf("unexpected PDF pixels: margin=%+v center=%+v", margin, center)
	}

	// Verify height capping when targetWidth would push height past 4096.
	capped, err := doc.RenderPage(0, 4096)
	if err != nil {
		t.Fatalf("RenderPage(0, 4096): %v", err)
	}
	cw, ch := capped.Size()
	if cw > 4096 || ch > 4096 || cw == 0 || ch == 0 {
		t.Fatalf("capped size = %dx%d, want <=4096", cw, ch)
	}

	// Out-of-range page index should return an error.
	if _, err := doc.RenderPage(1, 800); err == nil {
		t.Fatal("expected error for out-of-range page index")
	}

	// Concurrent rendering stress test for -race.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := doc.RenderPage(0, 400)
			if err != nil {
				t.Errorf("concurrent RenderPage: %v", err)
				return
			}
			bw, bh := b.Size()
			if bw != 400 || bh != 800 {
				t.Errorf("concurrent RenderPage size = %dx%d, want 400x800", bw, bh)
			}
		}()
	}
	wg.Wait()

	if err := doc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := doc.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := doc.RenderPage(0, 800); err == nil {
		t.Fatal("expected error calling RenderPage after Close")
	}
}
