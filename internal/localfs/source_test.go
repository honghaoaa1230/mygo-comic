package localfs_test

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"mygo-comic/internal/localfs"
	"mygo-comic/internal/model"
	"mygo-comic/internal/service"
)

func makePNGBytes(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestLocalSourceAndServiceReading(t *testing.T) {
	root := t.TempDir()
	ch1 := filepath.Join(root, "Chapter 1")
	ch2 := filepath.Join(root, "Chapter 2")
	if err := os.MkdirAll(ch1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ch2, 0o755); err != nil {
		t.Fatal(err)
	}
	// Hidden dotfile should be ignored.
	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	redPNG := makePNGBytes(t, color.RGBA{R: 255, A: 255})
	bluePNG := makePNGBytes(t, color.RGBA{B: 255, A: 255})
	if err := os.WriteFile(filepath.Join(ch1, "001.png"), redPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ch1, "002.png"), bluePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ch2, "001.png"), bluePNG, 0o644); err != nil {
		t.Fatal(err)
	}

	// Create a local CBZ archive alongside chapters.
	cbzPath := filepath.Join(root, "Chapter 3.cbz")
	f, err := os.Create(cbzPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w1, err := zw.Create("p1.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w1.Write(redPNG); err != nil {
		t.Fatal(err)
	}
	w2, err := zw.Create("p2.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w2.Write(bluePNG); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// Direct localfs.Source checks.
	src := localfs.NewSource()
	entries, err := src.ListDir(context.Background(), filepath.ToSlash(root), false)
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 non-hidden entries, got %d: %+v", len(entries), entries)
	}
	if lp, ok := src.LocalPath(filepath.ToSlash(cbzPath)); !ok || lp != cbzPath {
		t.Fatalf("LocalPath = (%q, %v), want (%q, true)", lp, ok, cbzPath)
	}

	// Full Service integration with LocalServerID.
	svc, err := service.New(t.TempDir())
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	defer svc.Close()

	listResp, err := svc.ListDir(model.LocalServerID, filepath.ToSlash(root), false)
	if err != nil {
		t.Fatalf("svc.ListDir local: %v", err)
	}
	if len(listResp.Entries) != 3 {
		t.Fatalf("expected 3 sorted entries, got %d", len(listResp.Entries))
	}

	// Open local image directory chapter 1.
	book1, err := svc.OpenBook(model.LocalServerID, filepath.ToSlash(ch1))
	if err != nil {
		t.Fatalf("OpenBook local dir: %v", err)
	}
	if book1.TotalPages != 2 {
		t.Fatalf("expected 2 pages in ch1, got %d", book1.TotalPages)
	}
	if book1.NextChapter != model.CleanRemotePath(filepath.ToSlash(ch2)) {
		t.Fatalf("expected NextChapter=%q, got %q", filepath.ToSlash(ch2), book1.NextChapter)
	}
	pageBytes, mime, err := svc.ReadPageDirect(context.Background(), model.LocalServerID, book1.BookPath, 0)
	if err != nil {
		t.Fatalf("ReadPageDirect local dir: %v", err)
	}
	if mime != "image/png" || !bytes.Equal(pageBytes, redPNG) {
		t.Fatalf("unexpected page 0 bytes/mime: len=%d mime=%q", len(pageBytes), mime)
	}

	// Open local CBZ archive.
	book3, err := svc.OpenBook(model.LocalServerID, filepath.ToSlash(cbzPath))
	if err != nil {
		t.Fatalf("OpenBook local cbz: %v", err)
	}
	if book3.TotalPages != 2 || book3.BookKind != model.KindArchive {
		t.Fatalf("unexpected cbz book: pages=%d kind=%s", book3.TotalPages, book3.BookKind)
	}
	cbzPage1, _, err := svc.ReadPageDirect(context.Background(), model.LocalServerID, book3.BookPath, 1)
	if err != nil {
		t.Fatalf("ReadPageDirect local cbz: %v", err)
	}
	if !bytes.Equal(cbzPage1, bluePNG) {
		t.Fatalf("unexpected cbz page 1 content")
	}
}
