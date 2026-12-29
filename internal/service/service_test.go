package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"mygo-comic/internal/model"
)

func entryNames(entries []model.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

func assertOrder(t *testing.T, label string, got []model.Entry, want []string) {
	t.Helper()
	gotNames := entryNames(got)
	if len(gotNames) != len(want) {
		t.Fatalf("%s: len=%d (%v), want %d (%v)", label, len(gotNames), gotNames, len(want), want)
	}
	for i := range want {
		if gotNames[i] != want[i] {
			t.Fatalf("%s: index %d got %v, want %v", label, i, gotNames, want)
		}
	}
}

func TestSortEntriesAllModesAscDesc(t *testing.T) {
	base := []model.Entry{
		{Name: "ch10.cbz", Kind: model.KindArchive, Size: 300, ModTime: 200},
		{Name: "note.txt", Kind: model.KindOther, Size: 50, ModTime: 400},
		{Name: "Dir2", Kind: model.KindDir, Size: 0, ModTime: 100},
		{Name: "ch2.cbz", Kind: model.KindArchive, Size: 500, ModTime: 200},
		{Name: "vol.pdf", Kind: model.KindPDF, Size: 500, ModTime: 300},
		{Name: "Dir10", Kind: model.KindDir, Size: 0, ModTime: 300},
		{Name: "cover.png", Kind: model.KindImage, Size: 100, ModTime: 100},
	}

	clone := func() []model.Entry {
		out := make([]model.Entry, len(base))
		copy(out, base)
		return out
	}

	// 1. name asc (dirs first, natural order)
	e := clone()
	SortEntries(e, "name", false)
	assertOrder(t, "name asc", e, []string{
		"Dir2", "Dir10",
		"ch2.cbz", "ch10.cbz", "cover.png", "note.txt", "vol.pdf",
	})

	// 2. name desc (dirs still grouped first, reversed natural order)
	e = clone()
	SortEntries(e, "name", true)
	assertOrder(t, "name desc", e, []string{
		"Dir10", "Dir2",
		"vol.pdf", "note.txt", "cover.png", "ch10.cbz", "ch2.cbz",
	})

	// 3. mtime asc (dirs first, tie-break by NaturalLess)
	e = clone()
	SortEntries(e, "mtime", false)
	assertOrder(t, "mtime asc", e, []string{
		"Dir2", "Dir10",
		"cover.png", "ch2.cbz", "ch10.cbz", "vol.pdf", "note.txt",
	})

	// 4. mtime desc (dirs first, newest first, tie-break by NaturalLess)
	e = clone()
	SortEntries(e, "mtime", true)
	assertOrder(t, "mtime desc", e, []string{
		"Dir10", "Dir2",
		"note.txt", "vol.pdf", "ch2.cbz", "ch10.cbz", "cover.png",
	})

	// 5. size asc (dirs first, smallest first, tie-break by NaturalLess)
	e = clone()
	SortEntries(e, "size", false)
	assertOrder(t, "size asc", e, []string{
		"Dir2", "Dir10",
		"note.txt", "cover.png", "ch10.cbz", "ch2.cbz", "vol.pdf",
	})

	// 6. size desc (dirs first, largest first, tie-break by NaturalLess)
	e = clone()
	SortEntries(e, "size", true)
	assertOrder(t, "size desc", e, []string{
		"Dir2", "Dir10",
		"ch2.cbz", "vol.pdf", "ch10.cbz", "cover.png", "note.txt",
	})

	// 7. kind asc (dir < archive < pdf < image < other, tie-break by NaturalLess)
	e = clone()
	SortEntries(e, "kind", false)
	assertOrder(t, "kind asc", e, []string{
		"Dir2", "Dir10",
		"ch2.cbz", "ch10.cbz",
		"vol.pdf",
		"cover.png",
		"note.txt",
	})

	// 8. kind desc (dirs NOT forced first: other < image < pdf < archive < dir, tie-break by NaturalLess)
	e = clone()
	SortEntries(e, "kind", true)
	assertOrder(t, "kind desc", e, []string{
		"note.txt",
		"cover.png",
		"vol.pdf",
		"ch2.cbz", "ch10.cbz",
		"Dir2", "Dir10",
	})
}

func TestServicePinFolderAndBootstrap(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("service.New failed: %v", err)
	}
	defer svc.Close()

	if srvs := svc.ListServers(); len(srvs) != 0 {
		t.Fatalf("expected 0 default servers from ListServers, got %d", len(srvs))
	}
	prefs := svc.GetPrefs()
	if prefs.ThemeMode != "system" || prefs.SortBy != "name" || !prefs.SliderPinned || prefs.ActiveServerID != model.LocalServerID {
		t.Fatalf("unexpected default prefs: %+v", prefs)
	}

	pinned, err := svc.PinFolder("pc-alist", "/Manga//Series A/", "")
	if err != nil {
		t.Fatalf("PinFolder failed: %v", err)
	}
	if len(pinned) != 1 || pinned[0].Path != "/Manga/Series A" || pinned[0].Name != "Series A" {
		t.Fatalf("unexpected pinned result: %+v", pinned)
	}
	if !svc.IsPinned("pc-alist", "Manga/Series A") {
		t.Fatal("expected IsPinned true")
	}

	if _, err := svc.PinFolder("other-srv", "/Other", "Other"); err != nil {
		t.Fatalf("PinFolder 2 failed: %v", err)
	}
	if list := svc.ListPinned("pc-alist"); len(list) != 1 {
		t.Fatalf("expected 1 pinned for pc-alist, got %+v", list)
	}

	boot, err := svc.Bootstrap()
	if err != nil {
		t.Fatalf("Bootstrap failed: %v", err)
	}
	if len(boot.Pinned) != 2 {
		t.Fatalf("expected 2 pinned folders in Bootstrap, got %+v", boot.Pinned)
	}

	if err := svc.SaveProgress(model.ProgressRecord{
		ServerID:   "pc-alist",
		BookPath:   "/Manga/Series A/ch1.cbz",
		Title:      "ch1.cbz",
		BookKind:   model.KindArchive,
		Page:       7,
		TotalPages: 24,
	}); err != nil {
		t.Fatalf("SaveProgress failed: %v", err)
	}
	if rec, ok := svc.GetBookProgress("pc-alist", "/Manga/Series A/ch1.cbz"); !ok || rec.Page != 7 {
		t.Fatalf("GetBookProgress mismatch: ok=%v rec=%+v", ok, rec)
	}

	pinned, err = svc.UnpinFolder("pc-alist", "/Manga/Series A")
	if err != nil {
		t.Fatalf("UnpinFolder failed: %v", err)
	}
	if len(pinned) != 1 || svc.IsPinned("pc-alist", "/Manga/Series A") {
		t.Fatalf("unexpected state after UnpinFolder: %+v", pinned)
	}
}

func TestReadRemoteBytesInflightAndCache(t *testing.T) {
	var hits atomic.Int32
	payload := []byte("%PDF-1.7\nhello world mock pdf bytes\n")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/dav/book.pdf" {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("service.New failed: %v", err)
	}
	defer svc.Close()

	// Point cacheDir to an isolated test dir so test never collides with host /tmp state.
	svc.cacheDir = t.TempDir()

	srv, err := svc.SaveServer(model.ServerConfig{
		ID:       "mock-dav",
		Name:     "Mock",
		BaseURL:  ts.URL,
		RootPath: "/dav",
	})
	if err != nil {
		t.Fatalf("SaveServer failed: %v", err)
	}

	// Remove cached file after test
	cacheFile := svc.remoteCachePath(svc.bookKey(srv.ID, "/book.pdf"), "/book.pdf")
	_ = os.Remove(cacheFile)

	// Concurrent callers share one in-flight download.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := svc.ReadRemoteBytes(context.Background(), srv.ID, "/book.pdf")
			if err != nil {
				t.Errorf("ReadRemoteBytes failed: %v", err)
				return
			}
			if string(got) != string(payload) {
				t.Errorf("payload mismatch: got %q, want %q", got, payload)
			}
		}()
	}
	wg.Wait()

	if h := hits.Load(); h != 1 {
		t.Fatalf("expected 1 HTTP GET via in-flight dedup, got %d", h)
	}

	// Second call hits disk cache without hitting HTTP server.
	got2, err := svc.ReadRemoteBytes(context.Background(), srv.ID, "/book.pdf")
	if err != nil || string(got2) != string(payload) {
		t.Fatalf("cached ReadRemoteBytes failed: err=%v got=%q", err, got2)
	}
	if h := hits.Load(); h != 1 {
		t.Fatalf("expected still 1 HTTP GET after cache hit, got %d", h)
	}
}
