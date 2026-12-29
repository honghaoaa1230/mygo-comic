package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sync"
	"sync/atomic"
	"testing"

	"mygo-comic/internal/model"
)

type mockRemoteSource struct {
	mu    sync.Mutex
	dirs  map[string][]model.Entry
	files map[string][]byte

	listDirCalls  atomic.Int64
	statCalls     atomic.Int64
	getBytesCalls atomic.Int64
	readerAtCalls atomic.Int64
}

func newMockRemoteSource() *mockRemoteSource {
	return &mockRemoteSource{
		dirs:  make(map[string][]model.Entry),
		files: make(map[string][]byte),
	}
}

func (m *mockRemoteSource) ListDir(ctx context.Context, remotePath string, _ bool) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.listDirCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := model.CleanRemotePath(remotePath)
	entries, ok := m.dirs[cleaned]
	if !ok {
		return nil, fmt.Errorf("dir not found: %s", cleaned)
	}
	out := make([]model.Entry, len(entries))
	copy(out, entries)
	return out, nil
}

func (m *mockRemoteSource) Stat(ctx context.Context, remotePath string) (model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return model.Entry{}, err
	}
	m.statCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := model.CleanRemotePath(remotePath)
	data, ok := m.files[cleaned]
	if !ok {
		return model.Entry{}, fmt.Errorf("file not found: %s", cleaned)
	}
	return model.Entry{
		Name: path.Base(cleaned),
		Path: cleaned,
		Kind: model.ClassifyFile(cleaned, false),
		Size: int64(len(data)),
	}, nil
}

func (m *mockRemoteSource) GetBytes(ctx context.Context, remotePath string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.getBytesCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := model.CleanRemotePath(remotePath)
	data, ok := m.files[cleaned]
	if !ok {
		return nil, fmt.Errorf("file not found: %s", cleaned)
	}
	out := make([]byte, len(data))
	copy(out, data)
	return out, nil
}

func (m *mockRemoteSource) NewReaderAt(remotePath string, _ int64) io.ReaderAt {
	m.readerAtCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := model.CleanRemotePath(remotePath)
	data, ok := m.files[cleaned]
	if !ok {
		return &errReaderAt{err: errors.New("file not found")}
	}
	return bytes.NewReader(data)
}

type errReaderAt struct {
	err error
}

func (e *errReaderAt) ReadAt(_ []byte, _ int64) (int, error) {
	return 0, e.err
}

func TestDirBook_NaturalOrderSkipsIgnoredAndReadsPages(t *testing.T) {
	src := newMockRemoteSource()
	dirPath := "/comics/vol1"
	src.dirs[dirPath] = []model.Entry{
		{Name: "10.jpg", Path: "/comics/vol1/10.jpg", Kind: model.KindImage, Size: 6},
		{Name: ".DS_Store", Path: "/comics/vol1/.DS_Store", Kind: model.KindOther, Size: 4},
		{Name: "._2.jpg", Path: "/comics/vol1/._2.jpg", Kind: model.KindImage, Size: 4},
		{Name: "Thumbs.db", Path: "/comics/vol1/Thumbs.db", Kind: model.KindOther, Size: 4},
		{Name: "notes.txt", Path: "/comics/vol1/notes.txt", Kind: model.KindOther, Size: 5},
		{Name: "subdir", Path: "/comics/vol1/subdir", Kind: model.KindDir},
		{Name: "2.jpg", Path: "/comics/vol1/2.jpg", Kind: model.KindImage, Size: 5},
		{Name: "1.png", Path: "/comics/vol1/1.png", Kind: model.KindImage, Size: 5},
	}
	src.files["/comics/vol1/1.png"] = []byte("page1")
	src.files["/comics/vol1/2.jpg"] = []byte("page2")
	src.files["/comics/vol1/10.jpg"] = []byte("page10")

	ctx := context.Background()
	book, err := OpenBook(ctx, src, t.TempDir(), dirPath, 0)
	if err != nil {
		t.Fatalf("OpenBook dir failed: %v", err)
	}
	defer func() { _ = book.Close() }()

	if book.Kind() != model.KindDir {
		t.Fatalf("Kind() = %q, want %q", book.Kind(), model.KindDir)
	}
	if book.Path() != dirPath {
		t.Fatalf("Path() = %q, want %q", book.Path(), dirPath)
	}
	if book.Title() != "vol1" {
		t.Fatalf("Title() = %q, want %q", book.Title(), "vol1")
	}

	pages := book.Pages()
	if len(pages) != 3 {
		t.Fatalf("len(Pages()) = %d, want 3: %+v", len(pages), pages)
	}

	wantNames := []string{"1.png", "2.jpg", "10.jpg"}
	wantMIMEs := []string{"image/png", "image/jpeg", "image/jpeg"}
	wantBodies := []string{"page1", "page2", "page10"}

	for i, p := range pages {
		if p.Index != i {
			t.Errorf("page[%d].Index = %d, want %d", i, p.Index, i)
		}
		if p.Name != wantNames[i] {
			t.Errorf("page[%d].Name = %q, want %q", i, p.Name, wantNames[i])
		}
		if p.MIME != wantMIMEs[i] {
			t.Errorf("page[%d].MIME = %q, want %q", i, p.MIME, wantMIMEs[i])
		}
		if p.RemotePath == "" {
			t.Errorf("page[%d].RemotePath is empty for dirBook", i)
		}

		data, mime, err := book.ReadPage(ctx, i)
		if err != nil {
			t.Fatalf("ReadPage(%d) failed: %v", i, err)
		}
		if mime != wantMIMEs[i] {
			t.Errorf("ReadPage(%d) mime = %q, want %q", i, mime, wantMIMEs[i])
		}
		if string(data) != wantBodies[i] {
			t.Errorf("ReadPage(%d) body = %q, want %q", i, string(data), wantBodies[i])
		}
	}

	if _, _, err := book.ReadPage(ctx, -1); err == nil {
		t.Error("expected error for negative page index")
	}
	if _, _, err := book.ReadPage(ctx, 3); err == nil {
		t.Error("expected error for out-of-range page index")
	}

	// Opening an image file directly should open its parent folder as a dirBook.
	imgBook, err := OpenBook(ctx, src, t.TempDir(), "/comics/vol1/2.jpg", 0)
	if err != nil {
		t.Fatalf("OpenBook image failed: %v", err)
	}
	defer func() { _ = imgBook.Close() }()
	if imgBook.Kind() != model.KindDir || imgBook.Path() != dirPath || len(imgBook.Pages()) != 3 {
		t.Fatalf("OpenBook on image returned unexpected book: kind=%q path=%q pages=%d",
			imgBook.Kind(), imgBook.Path(), len(imgBook.Pages()))
	}
}

func buildTestZip(t *testing.T, entries map[string]string, dirs []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	for _, d := range dirs {
		if _, err := zw.Create(d); err != nil {
			t.Fatalf("zip create dir %q: %v", d, err)
		}
	}
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %q: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestZipBook_ReaderAtNoGetBytesNaturalSortAndConcurrentReads(t *testing.T) {
	zipBytes := buildTestZip(t, map[string]string{
		"vol1/10.jpg":          "img-10",
		"vol1/2.png":           "img-2",
		"vol1/1.webp":          "img-1",
		"vol1/readme.txt":      "ignore me",
		"vol1/.DS_Store":       "junk",
		"vol1/._2.png":         "appledouble",
		"__MACOSX/vol1/2.png":  "macos-junk",
		"__MACOSX/._vol1":      "macos-junk2",
	}, []string{"vol1/", "__MACOSX/"})

	src := newMockRemoteSource()
	remotePath := "/library/Test_Vol1.cbz"
	src.files[remotePath] = zipBytes

	ctx := context.Background()
	// Pass knownSize=0 so openZipBook resolves size via Stat, still never calling GetBytes.
	book, err := OpenBook(ctx, src, t.TempDir(), remotePath, 0)
	if err != nil {
		t.Fatalf("OpenBook zip failed: %v", err)
	}
	defer func() { _ = book.Close() }()

	if src.getBytesCalls.Load() != 0 {
		t.Fatalf("GetBytes was called %d times; want 0 (ReaderAt only)", src.getBytesCalls.Load())
	}
	if src.statCalls.Load() != 1 {
		t.Fatalf("Stat was called %d times; want 1", src.statCalls.Load())
	}
	if src.readerAtCalls.Load() != 1 {
		t.Fatalf("NewReaderAt was called %d times; want 1", src.readerAtCalls.Load())
	}

	if book.Kind() != model.KindArchive {
		t.Fatalf("Kind() = %q, want %q", book.Kind(), model.KindArchive)
	}
	if book.Title() != "Test_Vol1.cbz" {
		t.Fatalf("Title() = %q, want %q", book.Title(), "Test_Vol1.cbz")
	}

	pages := book.Pages()
	if len(pages) != 3 {
		t.Fatalf("len(Pages()) = %d, want 3: %+v", len(pages), pages)
	}

	wantOrder := []struct {
		name string
		mime string
		body string
	}{
		{"vol1/1.webp", "image/webp", "img-1"},
		{"vol1/2.png", "image/png", "img-2"},
		{"vol1/10.jpg", "image/jpeg", "img-10"},
	}

	for i, w := range wantOrder {
		if pages[i].Name != w.name {
			t.Errorf("pages[%d].Name = %q, want %q", i, pages[i].Name, w.name)
		}
		if pages[i].MIME != w.mime {
			t.Errorf("pages[%d].MIME = %q, want %q", i, pages[i].MIME, w.mime)
		}
		if pages[i].RemotePath != "" {
			t.Errorf("pages[%d].RemotePath = %q, want empty", i, pages[i].RemotePath)
		}
	}

	// Concurrent ReadPage test (run under -race).
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for g := 0; g < 10; g++ {
		for idx := 0; idx < len(wantOrder); idx++ {
			wg.Add(1)
			go func(pageIdx int) {
				defer wg.Done()
				data, mime, err := book.ReadPage(ctx, pageIdx)
				if err != nil {
					errs <- fmt.Errorf("ReadPage(%d): %w", pageIdx, err)
					return
				}
				if mime != wantOrder[pageIdx].mime {
					errs <- fmt.Errorf("ReadPage(%d) mime=%q, want %q", pageIdx, mime, wantOrder[pageIdx].mime)
					return
				}
				if string(data) != wantOrder[pageIdx].body {
					errs <- fmt.Errorf("ReadPage(%d) body=%q, want %q", pageIdx, string(data), wantOrder[pageIdx].body)
				}
			}(idx)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	if src.getBytesCalls.Load() != 0 {
		t.Fatalf("GetBytes called %d times after ReadPage; want 0", src.getBytesCalls.Load())
	}
}

func TestPdfBook_NoDownload(t *testing.T) {
	src := newMockRemoteSource()
	ctx := context.Background()
	remotePath := "/docs/manual.pdf"

	book, err := OpenBook(ctx, src, t.TempDir(), remotePath, 0)
	if err != nil {
		t.Fatalf("OpenBook pdf failed: %v", err)
	}
	defer func() { _ = book.Close() }()

	if book.Kind() != model.KindPDF {
		t.Fatalf("Kind() = %q, want %q", book.Kind(), model.KindPDF)
	}
	if book.Path() != remotePath {
		t.Fatalf("Path() = %q, want %q", book.Path(), remotePath)
	}
	if book.Title() != "manual.pdf" {
		t.Fatalf("Title() = %q, want %q", book.Title(), "manual.pdf")
	}
	if len(book.Pages()) != 0 {
		t.Fatalf("len(Pages()) = %d, want 0", len(book.Pages()))
	}
	if _, _, err := book.ReadPage(ctx, 0); err == nil {
		t.Error("expected ReadPage on pdfBook to return an error")
	}

	if src.listDirCalls.Load() != 0 || src.statCalls.Load() != 0 || src.getBytesCalls.Load() != 0 || src.readerAtCalls.Load() != 0 {
		t.Fatalf("pdfBook made unexpected remote calls: list=%d stat=%d get=%d readerAt=%d",
			src.listDirCalls.Load(), src.statCalls.Load(), src.getBytesCalls.Load(), src.readerAtCalls.Load())
	}
}

func TestBook_JFIFSupport(t *testing.T) {
	ctx := context.Background()

	// Directory with .jfif files and direct opening of a .jfif file.
	src := newMockRemoteSource()
	dirPath := "/comics/jfif_vol"
	src.dirs[dirPath] = []model.Entry{
		{Name: "10.JFIF", Path: "/comics/jfif_vol/10.JFIF", Kind: model.KindImage, Size: 6},
		{Name: "2.jfif", Path: "/comics/jfif_vol/2.jfif", Kind: model.KindImage, Size: 5},
	}
	src.files["/comics/jfif_vol/2.jfif"] = []byte("jfif2")
	src.files["/comics/jfif_vol/10.JFIF"] = []byte("jfif10")

	dirBook, err := OpenBook(ctx, src, t.TempDir(), "/comics/jfif_vol/2.jfif", 0)
	if err != nil {
		t.Fatalf("OpenBook on .jfif file failed: %v", err)
	}
	defer func() { _ = dirBook.Close() }()

	if dirBook.Kind() != model.KindDir || dirBook.Path() != dirPath {
		t.Fatalf("unexpected dirBook: kind=%q path=%q", dirBook.Kind(), dirBook.Path())
	}
	pages := dirBook.Pages()
	if len(pages) != 2 || pages[0].Name != "2.jfif" || pages[1].Name != "10.JFIF" {
		t.Fatalf("unexpected dirBook pages: %+v", pages)
	}
	for i, p := range pages {
		if p.MIME != "image/jpeg" {
			t.Errorf("dirBook page[%d].MIME = %q, want image/jpeg", i, p.MIME)
		}
	}

	// ZIP/CBZ archive containing .jfif pages.
	zipBytes := buildTestZip(t, map[string]string{
		"ch1/2.jfif":  "zip-jfif-2",
		"ch1/1.JFIF":  "zip-jfif-1",
		"ch1/note.md": "ignore",
	}, []string{"ch1/"})
	zipPath := "/library/jfif_archive.cbz"
	src.files[zipPath] = zipBytes

	zipBook, err := OpenBook(ctx, src, t.TempDir(), zipPath, 0)
	if err != nil {
		t.Fatalf("OpenBook zip with .jfif failed: %v", err)
	}
	defer func() { _ = zipBook.Close() }()

	zPages := zipBook.Pages()
	if len(zPages) != 2 || zPages[0].Name != "ch1/1.JFIF" || zPages[1].Name != "ch1/2.jfif" {
		t.Fatalf("unexpected zipBook pages: %+v", zPages)
	}
	data, mime, err := zipBook.ReadPage(ctx, 0)
	if err != nil {
		t.Fatalf("zipBook.ReadPage(0): %v", err)
	}
	if mime != "image/jpeg" || string(data) != "zip-jfif-1" {
		t.Fatalf("zipBook.ReadPage(0) = (%q, %q), want (%q, %q)", string(data), mime, "zip-jfif-1", "image/jpeg")
	}
}
