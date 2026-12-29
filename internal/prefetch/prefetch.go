package prefetch

import (
	"container/list"
	"context"
	"errors"
	"sync"
)

const (
	defaultMaxBytes = 256 << 20 // 256 MB
	defaultWorkers  = 6
)

// ErrClosed is returned when operations are attempted on a closed Manager.
var ErrClosed = errors.New("prefetch: manager closed")

// PageFetcher fetches a single comic page by serverID, bookPath, and 0-based pageIdx.
type PageFetcher func(ctx context.Context, serverID, bookPath string, pageIdx int) (data []byte, mime string, err error)

// CachedPage represents a cached page payload in RAM.
type CachedPage struct {
	Data []byte
	MIME string
}

type pageKey struct {
	serverID string
	bookPath string
	pageIdx  int
}

type lruEntry struct {
	key  pageKey
	page CachedPage
	size int64
}

type inflightCall struct {
	done    chan struct{}
	epoch   uint64
	data    []byte
	mime    string
	err     error
	waiters int
	cancel  context.CancelFunc
}

type prefetchTask struct {
	key      pageKey
	ctx      context.Context
	isWindow bool
}

// Manager provides a byte-budgeted thread-safe LRU page cache paired with
// a bounded prefetch worker pool supporting generation-based cancellation.
type Manager struct {
	maxBytes int64
	fetcher  PageFetcher

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu           sync.Mutex
	cond         *sync.Cond
	closed       bool
	cacheEpoch   uint64
	curBytes     int64
	lruList      *list.List
	lruMap       map[pageKey]*list.Element
	inflight     map[pageKey]*inflightCall
	queue        []prefetchTask
	bgRootCtx    context.Context
	bgRootCancel context.CancelFunc
	winCtx       context.Context
	winCancel    context.CancelFunc

	wg      sync.WaitGroup
	fetchWg sync.WaitGroup
}

// NewManager creates a new prefetch Manager with the given RAM byte budget, worker count, and page fetcher.
func NewManager(maxBytes int64, workers int, fetcher PageFetcher) *Manager {
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	if workers <= 0 {
		workers = defaultWorkers
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	bgRootCtx, bgRootCancel := context.WithCancel(rootCtx)
	winCtx, winCancel := context.WithCancel(bgRootCtx)

	m := &Manager{
		maxBytes:     maxBytes,
		fetcher:      fetcher,
		rootCtx:      rootCtx,
		rootCancel:   rootCancel,
		lruList:      list.New(),
		lruMap:       make(map[pageKey]*list.Element),
		inflight:     make(map[pageKey]*inflightCall),
		bgRootCtx:    bgRootCtx,
		bgRootCancel: bgRootCancel,
		winCtx:       winCtx,
		winCancel:    winCancel,
	}
	m.cond = sync.NewCond(&m.mu)

	m.wg.Add(workers)
	for i := 0; i < workers; i++ {
		go m.workerLoop()
	}

	return m
}

// Get returns the page bytes and MIME type, hitting the LRU cache first or deduplicating
// in-flight fetches for the same (serverID, bookPath, pageIdx).
func (m *Manager) Get(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	key := pageKey{
		serverID: serverID,
		bookPath: bookPath,
		pageIdx:  pageIdx,
	}
	return m.fetchOrJoin(ctx, key)
}

// PrefetchWindow cancels any previous window prefetch generation and enqueues
// currentPage+1..currentPage+ahead first, followed by currentPage-1..currentPage-behind,
// skipping pages already present in the LRU cache.
func (m *Manager) PrefetchWindow(serverID, bookPath string, currentPage, totalPages, ahead, behind int) {
	if totalPages <= 0 {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return
	}

	// Cancel previous window generation and create a fresh one.
	m.winCancel()
	m.winCtx, m.winCancel = context.WithCancel(m.bgRootCtx)
	genCtx := m.winCtx

	// Purge stale window tasks from the queue while keeping non-window (chapter preload) tasks.
	filtered := m.queue[:0]
	for _, t := range m.queue {
		if !t.isWindow && t.ctx.Err() == nil {
			filtered = append(filtered, t)
		}
	}
	m.queue = filtered

	seen := make(map[int]struct{})
	enqueue := func(idx int) {
		if idx < 0 || idx >= totalPages {
			return
		}
		if _, dup := seen[idx]; dup {
			return
		}
		seen[idx] = struct{}{}
		key := pageKey{serverID: serverID, bookPath: bookPath, pageIdx: idx}
		if _, cached := m.lruMap[key]; cached {
			return
		}
		m.queue = append(m.queue, prefetchTask{
			key:      key,
			ctx:      genCtx,
			isWindow: true,
		})
	}

	for i := 1; i <= ahead; i++ {
		enqueue(currentPage + i)
	}
	for i := 1; i <= behind; i++ {
		enqueue(currentPage - i)
	}

	m.cond.Broadcast()
}

// PrefetchPages enqueues specific page indices (for example, the next chapter's resume or first pages)
// without cancelling the current chapter's PrefetchWindow work.
func (m *Manager) PrefetchPages(serverID, bookPath string, indices []int) {
	if len(indices) == 0 {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return
	}

	taskCtx := m.bgRootCtx
	seen := make(map[int]struct{}, len(indices))
	for _, idx := range indices {
		if idx < 0 {
			continue
		}
		if _, dup := seen[idx]; dup {
			continue
		}
		seen[idx] = struct{}{}
		key := pageKey{serverID: serverID, bookPath: bookPath, pageIdx: idx}
		if _, cached := m.lruMap[key]; cached {
			continue
		}
		m.queue = append(m.queue, prefetchTask{
			key:      key,
			ctx:      taskCtx,
			isWindow: false,
		})
	}

	m.cond.Broadcast()
}

// CancelBackground cancels all active and queued background prefetch tasks.
func (m *Manager) CancelBackground() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return
	}

	m.winCancel()
	m.bgRootCancel()
	m.queue = nil

	m.bgRootCtx, m.bgRootCancel = context.WithCancel(m.rootCtx)
	m.winCtx, m.winCancel = context.WithCancel(m.bgRootCtx)
}

// Clear empties the in-memory LRU cache.
func (m *Manager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.lruList.Init()
	m.lruMap = make(map[pageKey]*list.Element)
	m.curBytes = 0
	m.cacheEpoch++
}

// Stats returns the current number of cached pages and total cached payload bytes.
func (m *Manager) Stats() (items int, bytes int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.lruList.Len(), m.curBytes
}

// Close cancels all background and in-flight work and waits for worker goroutines to exit.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.queue = nil
	m.winCancel()
	m.bgRootCancel()
	m.rootCancel()
	m.cond.Broadcast()
	m.mu.Unlock()

	m.wg.Wait()
	m.fetchWg.Wait()
}

func (m *Manager) workerLoop() {
	defer m.wg.Done()

	for {
		task, ok := m.popTask()
		if !ok {
			return
		}
		if task.ctx.Err() != nil {
			continue
		}
		_, _, _ = m.fetchOrJoin(task.ctx, task.key)
	}
}

func (m *Manager) popTask() (prefetchTask, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for len(m.queue) == 0 && !m.closed {
		m.cond.Wait()
	}
	if m.closed {
		return prefetchTask{}, false
	}

	task := m.queue[0]
	// Clear reference in backing array before shifting to avoid retaining contexts.
	m.queue[0] = prefetchTask{}
	m.queue = m.queue[1:]
	if len(m.queue) == 0 {
		m.queue = m.queue[:0]
	}
	return task, true
}

func (m *Manager) fetchOrJoin(ctx context.Context, key pageKey) ([]byte, string, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, "", ErrClosed
	}
	if page, ok := m.getLocked(key); ok {
		m.mu.Unlock()
		return page.Data, page.MIME, nil
	}
	if m.fetcher == nil {
		m.mu.Unlock()
		return nil, "", errors.New("prefetch: nil fetcher")
	}

	call, ok := m.inflight[key]
	if ok {
		call.waiters++
	} else {
		fetchCtx, fetchCancel := context.WithCancel(m.rootCtx)
		call = &inflightCall{
			done:    make(chan struct{}),
			epoch:   m.cacheEpoch,
			waiters: 1,
			cancel:  fetchCancel,
		}
		m.inflight[key] = call
		m.fetchWg.Add(1)
		go m.runFetch(key, call, fetchCtx)
	}
	m.mu.Unlock()

	select {
	case <-call.done:
		return call.data, call.mime, call.err
	case <-ctx.Done():
		m.releaseWaiter(key, call)
		return nil, "", ctx.Err()
	}
}

func (m *Manager) runFetch(key pageKey, call *inflightCall, fetchCtx context.Context) {
	defer m.fetchWg.Done()
	defer call.cancel()

	data, mime, err := m.fetcher(fetchCtx, key.serverID, key.bookPath, key.pageIdx)
	call.data = data
	call.mime = mime
	call.err = err

	m.mu.Lock()
	if err == nil && !m.closed && call.epoch == m.cacheEpoch {
		m.putLocked(key, CachedPage{Data: data, MIME: mime})
	}
	if m.inflight[key] == call {
		delete(m.inflight, key)
	}
	m.mu.Unlock()

	close(call.done)
}

func (m *Manager) releaseWaiter(key pageKey, call *inflightCall) {
	m.mu.Lock()
	call.waiters--
	if call.waiters <= 0 {
		call.cancel()
		if m.inflight[key] == call {
			delete(m.inflight, key)
		}
	}
	m.mu.Unlock()
}

func (m *Manager) getLocked(key pageKey) (CachedPage, bool) {
	elem, ok := m.lruMap[key]
	if !ok {
		return CachedPage{}, false
	}
	m.lruList.MoveToFront(elem)
	return elem.Value.(*lruEntry).page, true
}

func (m *Manager) putLocked(key pageKey, page CachedPage) {
	size := int64(len(page.Data))
	if size > m.maxBytes/2 {
		return
	}

	if elem, ok := m.lruMap[key]; ok {
		entry := elem.Value.(*lruEntry)
		m.curBytes -= entry.size
		entry.page = page
		entry.size = size
		m.curBytes += size
		m.lruList.MoveToFront(elem)
	} else {
		entry := &lruEntry{
			key:  key,
			page: page,
			size: size,
		}
		elem := m.lruList.PushFront(entry)
		m.lruMap[key] = elem
		m.curBytes += size
	}

	for m.curBytes > m.maxBytes && m.lruList.Len() > 0 {
		tail := m.lruList.Back()
		if tail == nil {
			break
		}
		evicted := m.lruList.Remove(tail).(*lruEntry)
		delete(m.lruMap, evicted.key)
		m.curBytes -= evicted.size
	}
}
