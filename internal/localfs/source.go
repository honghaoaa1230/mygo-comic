package localfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"mygo-comic/internal/model"
)

// DefaultLocalDir returns the user's home directory, falling back to "/".
func DefaultLocalDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return model.CleanRemotePath(filepath.ToSlash(home))
	}
	return "/"
}

// Source implements archive.RemoteSource over the local filesystem (read-only).
type Source struct{}

func NewSource() *Source {
	return &Source{}
}

func (s *Source) toOSPath(remotePath string) string {
	cleaned := model.CleanRemotePath(remotePath)
	return filepath.FromSlash(cleaned)
}

// LocalPath exposes the underlying local filesystem path so archive readers
// (e.g. .rar / .7z) can open local files directly without copying them to cacheDir.
func (s *Source) LocalPath(remotePath string) (string, bool) {
	p := s.toOSPath(remotePath)
	if p == "" {
		return "", false
	}
	return p, true
}

func (s *Source) ListDir(ctx context.Context, remotePath string, _ bool) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cleaned := model.CleanRemotePath(remotePath)
	osDir := s.toOSPath(cleaned)

	dirEntries, err := os.ReadDir(osDir)
	if err != nil {
		return nil, fmt.Errorf("localfs: read dir %q: %w", cleaned, err)
	}

	entries := make([]model.Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if strings.HasPrefix(name, ".") || model.IsIgnoredName(name) {
			continue
		}

		childRemote := path.Join(cleaned, name)
		childOS := filepath.Join(osDir, name)

		var (
			info  os.FileInfo
			isDir bool
		)
		if de.Type()&os.ModeSymlink != 0 {
			st, err := os.Stat(childOS)
			if err != nil {
				continue
			}
			info = st
			isDir = st.IsDir()
		} else {
			st, err := de.Info()
			if err != nil {
				continue
			}
			info = st
			isDir = de.IsDir()
		}

		kind := model.ClassifyFile(name, isDir)
		// Keep directories and readable comic/image files in local browsing; hide unrelated files
		// only if desired? No: match WebDAV behavior (classify as KindOther and disable), or keep
		// all non-hidden entries so users see what is inside folders, matching WebDAV.
		size := int64(0)
		if !isDir {
			size = info.Size()
		}
		entries = append(entries, model.Entry{
			Name:    name,
			Path:    childRemote,
			Kind:    kind,
			Size:    size,
			ModTime: info.ModTime().Unix(),
		})
	}
	return entries, nil
}

func (s *Source) Stat(ctx context.Context, remotePath string) (model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return model.Entry{}, err
	}
	cleaned := model.CleanRemotePath(remotePath)
	osPath := s.toOSPath(cleaned)

	info, err := os.Stat(osPath)
	if err != nil {
		return model.Entry{}, fmt.Errorf("localfs: stat %q: %w", cleaned, err)
	}
	isDir := info.IsDir()
	name := path.Base(cleaned)
	if name == "." || name == "/" {
		name = "/"
	}
	size := int64(0)
	if !isDir {
		size = info.Size()
	}
	return model.Entry{
		Name:    name,
		Path:    cleaned,
		Kind:    model.ClassifyFile(name, isDir),
		Size:    size,
		ModTime: info.ModTime().Unix(),
	}, nil
}

func (s *Source) GetBytes(ctx context.Context, remotePath string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	osPath := s.toOSPath(remotePath)
	data, err := os.ReadFile(osPath)
	if err != nil {
		return nil, fmt.Errorf("localfs: read %q: %w", remotePath, err)
	}
	return data, nil
}

func (s *Source) NewReaderAt(remotePath string, _ int64) io.ReaderAt {
	osPath := s.toOSPath(remotePath)
	f, err := os.Open(osPath)
	if err != nil {
		return &errReaderAt{err: err}
	}
	return f
}

type errReaderAt struct {
	err error
}

func (e *errReaderAt) ReadAt(_ []byte, _ int64) (int, error) {
	if e.err == nil {
		return 0, errors.New("localfs: open failed")
	}
	return 0, e.err
}
