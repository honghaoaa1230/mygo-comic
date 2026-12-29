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

	"github.com/bodgit/sevenzip"

	"mygo-comic/internal/model"
)

type sevenZipBook struct {
	path          string
	title         string
	files         []*sevenzip.File
	pages         []BookPage
	rc            *sevenzip.ReadCloser
	raCloser      io.Closer
	localPath     string
	removeOnClose bool

	mu     sync.Mutex
	closed bool
}

func openSevenZipBook(ctx context.Context, src RemoteSource, cacheDir string, remotePath string, size int64) (Book, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		zr            *sevenzip.Reader
		rc            *sevenzip.ReadCloser
		raCloser      io.Closer
		localPath     string
		removeOnClose bool
	)

	resolvedSize, sizeErr := ensureRemoteSize(ctx, src, remotePath, size)
	if sizeErr == nil && resolvedSize > 0 {
		if ra := src.NewReaderAt(remotePath, resolvedSize); ra != nil {
			if reader, err := sevenzip.NewReader(ra, resolvedSize); err == nil {
				zr = reader
				raCloser, _ = ra.(io.Closer)
			} else if c, ok := ra.(io.Closer); ok {
				_ = c.Close()
			}
		}
	}

	// Fallback to caching the archive locally if ReaderAt failed or size was unavailable.
	if zr == nil {
		var err error
		localPath, removeOnClose, err = ensureCachedFile(ctx, src, cacheDir, remotePath, resolvedSize, ".7z")
		if err != nil {
			return nil, fmt.Errorf("archive: cache 7z %q: %w", remotePath, err)
		}
		rc, err = sevenzip.OpenReader(localPath)
		if err != nil {
			if removeOnClose {
				_ = os.Remove(localPath)
			}
			return nil, fmt.Errorf("archive: open 7z %q: %w", remotePath, err)
		}
		zr = &rc.Reader
	}

	files := make([]*sevenzip.File, 0, len(zr.File))
	for _, f := range zr.File {
		if isValidArchiveImage(f.Name, f.FileInfo().IsDir()) {
			files = append(files, f)
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return model.NaturalLess(files[i].Name, files[j].Name)
	})

	pages := make([]BookPage, len(files))
	for i, f := range files {
		pages[i] = BookPage{
			Index: i,
			Name:  f.Name,
			Size:  int64(f.UncompressedSize),
			MIME:  model.MimeByFilename(f.Name),
		}
	}

	return &sevenZipBook{
		path:          remotePath,
		title:         titleFromRemotePath(remotePath),
		files:         files,
		pages:         pages,
		rc:            rc,
		raCloser:      raCloser,
		localPath:     localPath,
		removeOnClose: removeOnClose,
	}, nil
}

func (b *sevenZipBook) Kind() model.EntryKind { return model.KindArchive }
func (b *sevenZipBook) Path() string          { return b.path }
func (b *sevenZipBook) Title() string         { return b.title }
func (b *sevenZipBook) Pages() []BookPage     { return slices.Clone(b.pages) }

func (b *sevenZipBook) ReadPage(ctx context.Context, index int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if index < 0 || index >= len(b.files) {
		return nil, "", fmt.Errorf("archive: page index %d out of range [0, %d)", index, len(b.files))
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if b.closed {
		return nil, "", errors.New("archive: 7z book is closed")
	}

	rc, err := b.files[index].Open()
	if err != nil {
		return nil, "", err
	}
	data, readErr := io.ReadAll(rc)
	closeErr := rc.Close()
	if readErr != nil {
		return nil, "", readErr
	}
	if closeErr != nil {
		return nil, "", closeErr
	}

	return data, b.pages[index].MIME, nil
}

func (b *sevenZipBook) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil
	}
	b.closed = true

	var closeErr error
	if b.rc != nil {
		closeErr = b.rc.Close()
		b.rc = nil
	}
	if b.raCloser != nil {
		if err := b.raCloser.Close(); closeErr == nil {
			closeErr = err
		}
		b.raCloser = nil
	}
	if b.removeOnClose && b.localPath != "" {
		_ = os.Remove(b.localPath)
	}
	return closeErr
}
