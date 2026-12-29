package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"sync"

	"github.com/nwaples/rardecode/v2"

	"mygo-comic/internal/model"
)

type rarBook struct {
	path          string
	title         string
	localPath     string
	removeOnClose bool
	files         []*rardecode.File
	pages         []BookPage
	indexByName   map[string][]int

	mu        sync.Mutex
	closed    bool
	extracted map[int][]byte
	seqReader *rardecode.ReadCloser
}

func openRarBook(ctx context.Context, src RemoteSource, cacheDir string, remotePath string, size int64) (Book, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	localPath, removeOnClose, err := ensureCachedFile(ctx, src, cacheDir, remotePath, size, ".rar")
	if err != nil {
		return nil, fmt.Errorf("archive: cache rar %q: %w", remotePath, err)
	}

	listed, err := rardecode.List(localPath)
	if err != nil {
		if removeOnClose {
			_ = os.Remove(localPath)
		}
		return nil, fmt.Errorf("archive: list rar %q: %w", remotePath, err)
	}

	files := make([]*rardecode.File, 0, len(listed))
	for _, f := range listed {
		if isValidArchiveImage(f.Name, f.IsDir) {
			files = append(files, f)
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return model.NaturalLess(files[i].Name, files[j].Name)
	})

	pages := make([]BookPage, len(files))
	indexByName := make(map[string][]int, len(files))
	for i, f := range files {
		pages[i] = BookPage{
			Index: i,
			Name:  f.Name,
			Size:  f.UnPackedSize,
			MIME:  model.MimeByFilename(f.Name),
		}
		indexByName[f.Name] = append(indexByName[f.Name], i)
	}

	return &rarBook{
		path:          remotePath,
		title:         titleFromRemotePath(remotePath),
		localPath:     localPath,
		removeOnClose: removeOnClose,
		files:         files,
		pages:         pages,
		indexByName:   indexByName,
		extracted:     make(map[int][]byte, len(files)),
	}, nil
}

func (b *rarBook) Kind() model.EntryKind { return model.KindArchive }
func (b *rarBook) Path() string          { return b.path }
func (b *rarBook) Title() string         { return b.title }
func (b *rarBook) Pages() []BookPage     { return slices.Clone(b.pages) }

func (b *rarBook) ReadPage(ctx context.Context, index int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if index < 0 || index >= len(b.pages) {
		return nil, "", fmt.Errorf("archive: page index %d out of range [0, %d)", index, len(b.pages))
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if b.closed {
		return nil, "", errors.New("archive: rar book is closed")
	}

	if data, ok := b.extracted[index]; ok {
		return data, b.pages[index].MIME, nil
	}

	target := b.files[index]
	if !target.Solid {
		if rc, err := target.Open(); err == nil {
			data, readErr := io.ReadAll(rc)
			closeErr := rc.Close()
			if readErr != nil {
				return nil, "", readErr
			}
			if closeErr != nil {
				return nil, "", closeErr
			}
			b.extracted[index] = data
			return data, b.pages[index].MIME, nil
		}
	}

	data, err := b.extractSequentialLocked(ctx, index)
	if err != nil {
		return nil, "", err
	}
	return data, b.pages[index].MIME, nil
}

func (b *rarBook) extractSequentialLocked(ctx context.Context, targetIndex int) ([]byte, error) {
	startedFromBeginning := false
	if b.seqReader == nil {
		rc, err := rardecode.OpenReader(b.localPath)
		if err != nil {
			return nil, err
		}
		b.seqReader = rc
		startedFromBeginning = true
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		hdr, err := b.seqReader.Next()
		if err == io.EOF {
			_ = b.seqReader.Close()
			b.seqReader = nil
			if !startedFromBeginning {
				rc, openErr := rardecode.OpenReader(b.localPath)
				if openErr != nil {
					return nil, openErr
				}
				b.seqReader = rc
				startedFromBeginning = true
				continue
			}
			return nil, fmt.Errorf("archive: rar entry %q not found", b.pages[targetIndex].Name)
		}
		if err != nil {
			_ = b.seqReader.Close()
			b.seqReader = nil
			return nil, err
		}
		if hdr.IsDir {
			continue
		}

		indices, needed := b.indexByName[hdr.Name]
		if !needed {
			continue
		}

		allCached := true
		for _, idx := range indices {
			if _, ok := b.extracted[idx]; !ok {
				allCached = false
				break
			}
		}
		if !allCached {
			data, readErr := io.ReadAll(b.seqReader)
			if readErr != nil {
				_ = b.seqReader.Close()
				b.seqReader = nil
				return nil, readErr
			}
			for _, idx := range indices {
				b.extracted[idx] = data
			}
		}

		if data, ok := b.extracted[targetIndex]; ok {
			return data, nil
		}
	}
}

func (b *rarBook) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil
	}
	b.closed = true

	var closeErr error
	if b.seqReader != nil {
		closeErr = b.seqReader.Close()
		b.seqReader = nil
	}
	b.extracted = nil
	if b.removeOnClose && b.localPath != "" {
		_ = os.Remove(b.localPath)
	}
	return closeErr
}
