package archive

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"

	"mygo-comic/internal/model"
)

type zipBook struct {
	path   string
	title  string
	files  []*zip.File
	pages  []BookPage
	closer io.Closer
}

func openZipBook(ctx context.Context, src RemoteSource, remotePath string, size int64) (Book, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	resolvedSize, err := ensureRemoteSize(ctx, src, remotePath, size)
	if err != nil {
		return nil, err
	}

	ra := src.NewReaderAt(remotePath, resolvedSize)
	if ra == nil {
		return nil, errors.New("archive: remote source returned nil ReaderAt")
	}
	closer, _ := ra.(io.Closer)

	zr, err := zip.NewReader(ra, resolvedSize)
	if err != nil {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, fmt.Errorf("archive: open zip %q: %w", remotePath, err)
	}

	files := make([]*zip.File, 0, len(zr.File))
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
			Size:  int64(f.UncompressedSize64),
			MIME:  model.MimeByFilename(f.Name),
		}
	}

	return &zipBook{
		path:   remotePath,
		title:  titleFromRemotePath(remotePath),
		files:  files,
		pages:  pages,
		closer: closer,
	}, nil
}

func (b *zipBook) Kind() model.EntryKind { return model.KindArchive }
func (b *zipBook) Path() string          { return b.path }
func (b *zipBook) Title() string         { return b.title }
func (b *zipBook) Pages() []BookPage     { return slices.Clone(b.pages) }
func (b *zipBook) Close() error {
	if b.closer != nil {
		err := b.closer.Close()
		b.closer = nil
		return err
	}
	return nil
}

func (b *zipBook) ReadPage(ctx context.Context, index int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if index < 0 || index >= len(b.files) {
		return nil, "", fmt.Errorf("archive: page index %d out of range [0, %d)", index, len(b.files))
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
