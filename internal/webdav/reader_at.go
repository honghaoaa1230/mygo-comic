package webdav

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	lru "github.com/hashicorp/golang-lru/v2"
)

const (
	chunkSize       int64 = 512 * 1024
	defaultMaxChunk       = 32 // 32 * 512KB = 16MB LRU cache per archive reader
)

type chunkCall struct {
	done chan struct{}
	data []byte
	err  error
}

// RangeReaderAt implements io.ReaderAt over a remote WebDAV file using
// 64KB-aligned HTTP Range requests, a bounded LRU chunk cache, and per-chunk
// in-flight deduplication so archive/zip and sevenzip readers perform minimal round-trips.
type RangeReaderAt struct {
	client     *Client
	remotePath string
	size       atomic.Int64
	chunkSize  int64

	cache *lru.Cache[int64, []byte]

	mu       sync.Mutex
	inflight map[int64]*chunkCall
}

func newRangeReaderAt(client *Client, remotePath string, size int64) *RangeReaderAt {
	cache, _ := lru.New[int64, []byte](defaultMaxChunk)
	r := &RangeReaderAt{
		client:     client,
		remotePath: remotePath,
		chunkSize:  chunkSize,
		cache:      cache,
		inflight:   make(map[int64]*chunkCall),
	}
	r.size.Store(size)
	return r
}

// Size returns the known size of the remote file, or -1 if unknown.
func (r *RangeReaderAt) Size() int64 {
	return r.size.Load()
}

// ClearCache drops all cached chunks held by this reader.
func (r *RangeReaderAt) ClearCache() {
	r.cache.Purge()
}

// ReadAt reads len(p) bytes into p starting at byte offset off.
func (r *RangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("webdav: negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}

	knownSize := r.size.Load()
	if knownSize >= 0 && off >= knownSize {
		return 0, io.EOF
	}

	want := len(p)
	hitEOF := false
	if knownSize >= 0 && off+int64(want) > knownSize {
		want = int(knownSize - off)
		hitEOF = true
	}

	n := 0
	curOff := off
	for n < want {
		chunkIdx := curOff / r.chunkSize
		chunkStart := chunkIdx * r.chunkSize
		offsetInChunk := int(curOff - chunkStart)

		chunkData, err := r.getChunk(chunkIdx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return n, io.EOF
			}
			return n, err
		}

		if offsetInChunk >= len(chunkData) {
			return n, io.EOF
		}

		need := want - n
		avail := len(chunkData) - offsetInChunk
		toCopy := need
		if avail < toCopy {
			toCopy = avail
		}

		copy(p[n:n+toCopy], chunkData[offsetInChunk:offsetInChunk+toCopy])
		n += toCopy
		curOff += int64(toCopy)

		// Short chunk before reaching the requested end means EOF was reached.
		if toCopy < need && int64(len(chunkData)) < r.chunkSize {
			return n, io.EOF
		}
	}

	if hitEOF {
		return n, io.EOF
	}
	return n, nil
}

func (r *RangeReaderAt) getChunk(chunkIdx int64) ([]byte, error) {
	if data, ok := r.cache.Get(chunkIdx); ok {
		return data, nil
	}

	r.mu.Lock()
	if data, ok := r.cache.Get(chunkIdx); ok {
		r.mu.Unlock()
		return data, nil
	}
	if call, ok := r.inflight[chunkIdx]; ok {
		r.mu.Unlock()
		<-call.done
		return call.data, call.err
	}

	call := &chunkCall{done: make(chan struct{})}
	r.inflight[chunkIdx] = call
	r.mu.Unlock()

	start := chunkIdx * r.chunkSize
	end := start + r.chunkSize - 1
	if knownSize := r.size.Load(); knownSize > 0 && end >= knownSize {
		end = knownSize - 1
	}

	ctx, cancel := context.WithTimeout(r.client.baseCtx, requestTimeout)
	data, totalSize, err := r.client.GetRange(ctx, r.remotePath, start, end)
	cancel()

	if totalSize >= 0 && r.size.Load() < 0 {
		r.size.Store(totalSize)
	}
	if err == nil {
		r.cache.Add(chunkIdx, data)
	}

	r.mu.Lock()
	delete(r.inflight, chunkIdx)
	r.mu.Unlock()

	call.data = data
	call.err = err
	close(call.done)

	return data, err
}
