package prefetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheHitAndClear(t *testing.T) {
	var fetches atomic.Int32
	mgr := NewManager(1024, 2, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		fetches.Add(1)
		return []byte(fmt.Sprintf("%s:%s:%d", serverID, bookPath, pageIdx)), "image/jpeg", nil
	})
	defer mgr.Close()

	data1, mime1, err := mgr.Get(context.Background(), "s1", "/book1", 0)
	if err != nil {
		t.Fatalf("first Get failed: %v", err)
	}
	if mime1 != "image/jpeg" || string(data1) != "s1:/book1:0" {
		t.Fatalf("unexpected Get result: %q %q", data1, mime1)
	}

	data2, mime2, err := mgr.Get(context.Background(), "s1", "/book1", 0)
	if err != nil {
		t.Fatalf("second Get failed: %v", err)
	}
	if !bytes.Equal(data1, data2) || mime1 != mime2 {
		t.Fatalf("cache hit mismatch")
	}
	if fetches.Load() != 1 {
		t.Fatalf("expected 1 fetch (cache hit on second Get), got %d", fetches.Load())
	}

	items, numBytes := mgr.Stats()
	if items != 1 || numBytes != int64(len(data1)) {
		t.Fatalf("unexpected Stats: items=%d bytes=%d", items, numBytes)
	}

	mgr.Clear()
	items, numBytes = mgr.Stats()
	if items != 0 || numBytes != 0 {
		t.Fatalf("expected Stats (0, 0) after Clear, got (%d, %d)", items, numBytes)
	}
}

func TestByteBudgetEvictionAndOversizedSkip(t *testing.T) {
	var fetches atomic.Int32
	// Budget = 100 bytes. Max single cacheable item = 50 bytes.
	mgr := NewManager(100, 2, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		fetches.Add(1)
		if pageIdx == 99 {
			return bytes.Repeat([]byte("X"), 60), "image/png", nil // > maxBytes/2 (50)
		}
		return bytes.Repeat([]byte{byte('A' + pageIdx)}, 40), "image/webp", nil
	})
	defer mgr.Close()

	// Oversized item (>50) is returned but not cached.
	big, _, err := mgr.Get(context.Background(), "s1", "/b", 99)
	if err != nil || len(big) != 60 {
		t.Fatalf("oversized Get failed: len=%d err=%v", len(big), err)
	}
	if items, b := mgr.Stats(); items != 0 || b != 0 {
		t.Fatalf("expected oversized item not cached, got items=%d bytes=%d", items, b)
	}

	// Insert page 0 (40B) and page 1 (40B) => total 80B.
	if _, _, err := mgr.Get(context.Background(), "s1", "/b", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.Get(context.Background(), "s1", "/b", 1); err != nil {
		t.Fatal(err)
	}

	// Touch page 0 so page 1 becomes LRU.
	if _, _, err := mgr.Get(context.Background(), "s1", "/b", 0); err != nil {
		t.Fatal(err)
	}

	// Insert page 2 (40B) => total would be 120B > 100B, so page 1 (LRU) must be evicted.
	if _, _, err := mgr.Get(context.Background(), "s1", "/b", 2); err != nil {
		t.Fatal(err)
	}

	items, numBytes := mgr.Stats()
	if items != 2 || numBytes != 80 {
		t.Fatalf("expected 2 items / 80 bytes after eviction, got items=%d bytes=%d", items, numBytes)
	}

	before := fetches.Load()
	// Page 0 should still be a cache hit.
	if _, _, err := mgr.Get(context.Background(), "s1", "/b", 0); err != nil {
		t.Fatal(err)
	}
	if fetches.Load() != before {
		t.Fatalf("expected page 0 to remain cached")
	}
	// Page 1 was evicted, so getting it triggers a new fetch.
	if _, _, err := mgr.Get(context.Background(), "s1", "/b", 1); err != nil {
		t.Fatal(err)
	}
	if fetches.Load() != before+1 {
		t.Fatalf("expected evicted page 1 to re-fetch")
	}
}

func TestConcurrentDeduplication(t *testing.T) {
	var fetches atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	mgr := NewManager(1024*1024, 4, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		if fetches.Add(1) == 1 {
			close(started)
		}
		<-release
		return []byte("dedup-payload"), "image/png", nil
	})
	defer mgr.Close()

	const callers = 5
	var wg sync.WaitGroup
	results := make([][]byte, callers)
	mimes := make([]string, callers)
	errs := make([]error, callers)

	// Start first caller and wait until fetcher is actively in-flight.
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0], mimes[0], errs[0] = mgr.Get(context.Background(), "s1", "/comic", 7)
	}()
	<-started

	// Launch remaining 4 callers concurrently while fetch is still in-flight.
	for i := 1; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], mimes[idx], errs[idx] = mgr.Get(context.Background(), "s1", "/comic", 7)
		}(i)
	}

	// Give the 4 goroutines a moment to register as waiters before releasing the fetch.
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := fetches.Load(); got != 1 {
		t.Fatalf("expected 5 concurrent Get calls to trigger 1 fetch, got %d", got)
	}
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if string(results[i]) != "dedup-payload" || mimes[i] != "image/png" {
			t.Fatalf("caller %d unexpected result: %q %q", i, results[i], mimes[i])
		}
	}
}

func TestPrefetchWindowAndGenerationCancellation(t *testing.T) {
	var mu sync.Mutex
	fetchedOrder := make([]int, 0)
	gen1Started := make(chan struct{})
	gen1Canceled := make(chan struct{})
	var gen1Once sync.Once
	var gen1CancelOnce sync.Once

	mgr := NewManager(1024*1024, 1, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		// Simulate slow fetch for page 1 of gen1 so we can cancel it via a new PrefetchWindow call.
		if bookPath == "/gen-test" && pageIdx == 1 {
			gen1Once.Do(func() { close(gen1Started) })
			<-ctx.Done()
			gen1CancelOnce.Do(func() { close(gen1Canceled) })
			return nil, "", ctx.Err()
		}
		mu.Lock()
		fetchedOrder = append(fetchedOrder, pageIdx)
		mu.Unlock()
		return []byte(fmt.Sprintf("p%d", pageIdx)), "image/jpeg", nil
	})
	defer mgr.Close()

	// Test generation cancellation on /gen-test.
	mgr.PrefetchWindow("s1", "/gen-test", 0, 10, 3, 0)
	select {
	case <-gen1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for gen1 prefetch to start")
	}

	// Jump to page 5 -> cancels gen1 immediately and prefetches 6,7,4.
	mgr.PrefetchWindow("s1", "/gen-test", 5, 10, 2, 1)
	select {
	case <-gen1Canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected gen1 prefetch context to be canceled by new PrefetchWindow")
	}

	// Wait until pages 6, 7, 4 are cached.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		items, _ := mgr.Stats()
		if items == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if items, _ := mgr.Stats(); items != 3 {
		t.Fatalf("expected 3 prefetched pages (6,7,4), got %d", items)
	}

	// Verify ordering: ahead (6, 7) before behind (4).
	mu.Lock()
	gotOrder := append([]int(nil), fetchedOrder...)
	mu.Unlock()
	wantOrder := []int{6, 7, 4}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("unexpected fetchedOrder: got %v, want %v", gotOrder, wantOrder)
	}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("unexpected prefetch order: got %v, want %v", gotOrder, wantOrder)
		}
	}
}

func TestPrefetchPagesDoesNotCancelWindowAndCancelBackground(t *testing.T) {
	ch1Started := make(chan struct{})
	ch1Canceled := make(chan struct{})
	ch1Release := make(chan struct{})
	ch2Done := make(chan struct{})

	var ch1Once sync.Once
	var ch1CancelOnce sync.Once
	var ch2Once sync.Once

	mgr := NewManager(1024*1024, 2, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		switch bookPath {
		case "/ch1":
			ch1Once.Do(func() { close(ch1Started) })
			select {
			case <-ch1Release:
				return []byte("ch1"), "image/jpeg", nil
			case <-ctx.Done():
				ch1CancelOnce.Do(func() { close(ch1Canceled) })
				return nil, "", ctx.Err()
			}
		case "/ch2":
			ch2Once.Do(func() { close(ch2Done) })
			return []byte("ch2"), "image/jpeg", nil
		default:
			return nil, "", errors.New("unexpected book")
		}
	})
	defer mgr.Close()

	mgr.PrefetchWindow("s1", "/ch1", 0, 5, 1, 0)
	<-ch1Started

	// Preload next chapter without cancelling ch1's window.
	mgr.PrefetchPages("s1", "/ch2", []int{0})
	select {
	case <-ch2Done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for PrefetchPages /ch2")
	}

	select {
	case <-ch1Canceled:
		t.Fatal("PrefetchPages must not cancel active PrefetchWindow")
	default:
	}

	// CancelBackground cancels active background work.
	mgr.CancelBackground()
	select {
	case <-ch1Canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected CancelBackground to cancel active ch1 prefetch")
	}
	close(ch1Release)
}

func TestForegroundWaiterSurvivesCancelBackground(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var fetches atomic.Int32

	mgr := NewManager(1024*1024, 2, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		fetches.Add(1)
		close(started)
		select {
		case <-release:
			return []byte("ok"), "image/jpeg", nil
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	})
	defer mgr.Close()

	// Background starts fetching page 1.
	mgr.PrefetchWindow("s1", "/book", 0, 5, 1, 0)
	<-started

	// Foreground joins the same in-flight fetch.
	fgDone := make(chan error, 1)
	go func() {
		data, _, err := mgr.Get(context.Background(), "s1", "/book", 1)
		if err == nil && string(data) != "ok" {
			err = fmt.Errorf("unexpected data %q", data)
		}
		fgDone <- err
	}()

	time.Sleep(20 * time.Millisecond)
	mgr.CancelBackground()
	close(release)

	if err := <-fgDone; err != nil {
		t.Fatalf("foreground Get should not fail when background is canceled: %v", err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("expected 1 deduplicated fetch, got %d", fetches.Load())
	}
}

func TestPrefetchRaceConcurrency(t *testing.T) {
	mgr := NewManager(2048, 6, func(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-time.After(2 * time.Millisecond):
			return bytes.Repeat([]byte{byte(pageIdx)}, 256), "image/jpeg", nil
		}
	})
	defer mgr.Close()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				mgr.PrefetchWindow("s1", "/race-book", i, 30, 4, 2)
				mgr.PrefetchPages("s1", "/next-book", []int{0, 1})
				_, _, _ = mgr.Get(context.Background(), "s1", "/race-book", (id+i)%20)
				_, _ = mgr.Stats()
				if i%5 == 0 {
					mgr.CancelBackground()
				}
				if i%7 == 0 {
					mgr.Clear()
				}
			}
		}(g)
	}
	wg.Wait()
}
