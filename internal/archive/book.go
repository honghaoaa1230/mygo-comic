package archive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"mygo-comic/internal/model"
)

// RemoteSource provides read-only access to remote comic files and directories.
type RemoteSource interface {
	ListDir(ctx context.Context, remotePath string, forceFresh bool) ([]model.Entry, error)
	Stat(ctx context.Context, remotePath string) (model.Entry, error)
	GetBytes(ctx context.Context, remotePath string) ([]byte, error)
	NewReaderAt(remotePath string, size int64) io.ReaderAt
}

// BookPage describes a single readable page inside a comic book or directory.
type BookPage struct {
	Index      int
	Name       string
	Size       int64
	MIME       string
	RemotePath string // non-empty for dirBook image files
}

// Book represents an opened comic source (directory, archive, or PDF).
type Book interface {
	Kind() model.EntryKind
	Path() string
	Title() string
	Pages() []BookPage
	ReadPage(ctx context.Context, index int) ([]byte, string, error)
	Close() error
}

// OpenBook inspects remotePath and opens the appropriate Book implementation.
func OpenBook(ctx context.Context, src RemoteSource, cacheDir string, remotePath string, knownSize int64) (Book, error) {
	if src == nil {
		return nil, errors.New("archive: remote source is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cleaned := model.CleanRemotePath(remotePath)
	kind := model.ClassifyFile(cleaned, cleaned == "/")

	switch kind {
	case model.KindPDF:
		return &pdfBook{
			path:  cleaned,
			title: titleFromRemotePath(cleaned),
		}, nil

	case model.KindArchive:
		ext := strings.ToLower(path.Ext(cleaned))
		switch ext {
		case ".zip", ".cbz":
			return openZipBook(ctx, src, cleaned, knownSize)
		case ".7z", ".cb7":
			return openSevenZipBook(ctx, src, cacheDir, cleaned, knownSize)
		case ".rar", ".cbr":
			return openRarBook(ctx, src, cacheDir, cleaned, knownSize)
		default:
			return nil, fmt.Errorf("archive: unsupported archive extension %q", ext)
		}

	case model.KindImage:
		parent := model.ParentRemotePath(cleaned)
		if parent == "" {
			parent = "/"
		}
		return openDirBook(ctx, src, parent)

	default:
		return openDirBook(ctx, src, cleaned)
	}
}

type dirBook struct {
	src   RemoteSource
	path  string
	title string
	pages []BookPage
}

func openDirBook(ctx context.Context, src RemoteSource, dirPath string) (Book, error) {
	entries, err := src.ListDir(ctx, dirPath, false)
	if err != nil {
		return nil, err
	}

	images := make([]model.Entry, 0, len(entries))
	for _, e := range entries {
		if model.IsIgnoredName(e.Name) {
			continue
		}
		isDir := e.Kind == model.KindDir
		if model.ClassifyFile(e.Name, isDir) != model.KindImage {
			continue
		}
		images = append(images, e)
	}

	sort.Slice(images, func(i, j int) bool {
		return model.NaturalLess(images[i].Name, images[j].Name)
	})

	pages := make([]BookPage, len(images))
	for i, img := range images {
		imgPath := img.Path
		if imgPath == "" {
			imgPath = path.Join(dirPath, img.Name)
		} else {
			imgPath = model.CleanRemotePath(imgPath)
		}
		pages[i] = BookPage{
			Index:      i,
			Name:       img.Name,
			Size:       img.Size,
			MIME:       model.MimeByFilename(img.Name),
			RemotePath: imgPath,
		}
	}

	return &dirBook{
		src:   src,
		path:  dirPath,
		title: titleFromRemotePath(dirPath),
		pages: pages,
	}, nil
}

func (b *dirBook) Kind() model.EntryKind { return model.KindDir }
func (b *dirBook) Path() string          { return b.path }
func (b *dirBook) Title() string         { return b.title }
func (b *dirBook) Pages() []BookPage     { return slices.Clone(b.pages) }
func (b *dirBook) Close() error          { return nil }

func (b *dirBook) ReadPage(ctx context.Context, index int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if index < 0 || index >= len(b.pages) {
		return nil, "", fmt.Errorf("archive: page index %d out of range [0, %d)", index, len(b.pages))
	}
	page := b.pages[index]
	data, err := b.src.GetBytes(ctx, page.RemotePath)
	if err != nil {
		return nil, "", err
	}
	return data, page.MIME, nil
}

type pdfBook struct {
	path  string
	title string
}

func (b *pdfBook) Kind() model.EntryKind { return model.KindPDF }
func (b *pdfBook) Path() string          { return b.path }
func (b *pdfBook) Title() string         { return b.title }
func (b *pdfBook) Pages() []BookPage     { return nil }
func (b *pdfBook) Close() error          { return nil }

func (b *pdfBook) ReadPage(_ context.Context, _ int) ([]byte, string, error) {
	return nil, "", errors.New("archive: pdfBook does not support ReadPage")
}

func titleFromRemotePath(remotePath string) string {
	if remotePath == "" || remotePath == "/" {
		return "/"
	}
	return path.Base(remotePath)
}

func ensureRemoteSize(ctx context.Context, src RemoteSource, remotePath string, knownSize int64) (int64, error) {
	if knownSize > 0 {
		return knownSize, nil
	}
	entry, err := src.Stat(ctx, remotePath)
	if err != nil {
		return 0, err
	}
	if entry.Size <= 0 {
		return 0, fmt.Errorf("archive: %q has invalid size %d", remotePath, entry.Size)
	}
	return entry.Size, nil
}

func isValidArchiveImage(name string, isDir bool) bool {
	if isDir {
		return false
	}
	norm := strings.ReplaceAll(name, "\\", "/")
	if strings.HasSuffix(norm, "/") {
		return false
	}
	parts := strings.Split(norm, "/")
	for i, seg := range parts {
		if seg == "" || seg == "." {
			if i == len(parts)-1 {
				return false
			}
			continue
		}
		if model.IsIgnoredName(seg) {
			return false
		}
	}
	return model.ClassifyFile(path.Base(norm), false) == model.KindImage
}

// ensureCachedFile downloads remotePath into cacheDir (or a temp file if cacheDir is empty)
// and reuses an existing cached file when its size matches the remote file size.
func ensureCachedFile(
	ctx context.Context,
	src RemoteSource,
	cacheDir string,
	remotePath string,
	knownSize int64,
	defaultExt string,
) (localPath string, removeOnClose bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}

	if lp, ok := src.(interface{ LocalPath(string) (string, bool) }); ok {
		if p, ok := lp.LocalPath(remotePath); ok {
			return p, false, nil
		}
	}

	ext := strings.ToLower(path.Ext(remotePath))
	if ext == "" {
		ext = defaultExt
	}

	if cacheDir == "" {
		data, err := src.GetBytes(ctx, remotePath)
		if err != nil {
			return "", false, err
		}
		f, err := os.CreateTemp("", "mygo-comic-*"+ext)
		if err != nil {
			return "", false, err
		}
		tmpPath := f.Name()
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return "", false, err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return "", false, err
		}
		return tmpPath, true, nil
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", false, err
	}

	sum := sha256.Sum256([]byte(remotePath))
	dst := filepath.Join(cacheDir, hex.EncodeToString(sum[:16])+ext)

	if st, statErr := os.Stat(dst); statErr == nil && !st.IsDir() && st.Size() > 0 {
		expectedSize := knownSize
		if expectedSize <= 0 {
			if entry, err := src.Stat(ctx, remotePath); err == nil && entry.Size > 0 {
				expectedSize = entry.Size
			}
		}
		if expectedSize > 0 && st.Size() == expectedSize {
			return dst, false, nil
		}
	}

	data, err := src.GetBytes(ctx, remotePath)
	if err != nil {
		return "", false, err
	}

	tmp, err := os.CreateTemp(cacheDir, ".tmp-*"+ext)
	if err != nil {
		return "", false, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", false, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, err
	}

	return dst, false, nil
}
