package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"mygo-comic/internal/archive"
	"mygo-comic/internal/localfs"
	"mygo-comic/internal/model"
	"mygo-comic/internal/prefetch"
	"mygo-comic/internal/store"
	"mygo-comic/internal/webdav"
)

const (
	defaultMaxCacheBytes = 256 << 20 // 256 MiB RAM LRU for decoded/raw page bytes
	defaultPrefetchWork  = 8
	defaultOpenBooks     = 8
)

type bytesFlight struct {
	done chan struct{}
	data []byte
	err  error
}

type Service struct {
	store      *store.Store
	local      *localfs.Source
	cacheDir   string
	mediaToken string
	mediaBase  string
	httpServer *http.Server

	mu      sync.RWMutex
	clients map[string]*webdav.Client
	books   *lru.Cache[string, archive.Book]
	pf      *prefetch.Manager

	bytesMu      sync.Mutex
	bytesFlights map[string]*bytesFlight
}

func New(dataDir string) (*Service, error) {
	st, err := store.NewStore(dataDir)
	if err != nil {
		return nil, err
	}

	cacheDir := filepath.Join(os.TempDir(), "mygo-comic-cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}

	tokBytes := make([]byte, 16)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, err
	}

	s := &Service{
		store:        st,
		local:        localfs.NewSource(),
		cacheDir:     cacheDir,
		mediaToken:   hex.EncodeToString(tokBytes),
		clients:      make(map[string]*webdav.Client),
		bytesFlights: make(map[string]*bytesFlight),
	}

	books, err := lru.NewWithEvict[string, archive.Book](defaultOpenBooks, func(_ string, b archive.Book) {
		if b != nil {
			_ = b.Close()
		}
	})
	if err != nil {
		return nil, err
	}
	s.books = books
	s.pf = prefetch.NewManager(defaultMaxCacheBytes, defaultPrefetchWork, s.fetchPageBytes)

	if err := s.startMediaServer(); err != nil {
		s.Close()
		return nil, err
	}

	return s, nil
}

func (s *Service) Close() {
	if s.httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.httpServer.Shutdown(ctx)
		cancel()
	}
	if s.pf != nil {
		s.pf.Close()
	}
	s.mu.Lock()
	if s.books != nil {
		s.books.Purge()
	}
	for id, c := range s.clients {
		c.Close()
		delete(s.clients, id)
	}
	s.mu.Unlock()
}

func (s *Service) MediaBase() string {
	return s.mediaBase
}

func (s *Service) getClient(serverID string) (*webdav.Client, error) {
	s.mu.RLock()
	if c, ok := s.clients[serverID]; ok {
		s.mu.RUnlock()
		return c, nil
	}
	s.mu.RUnlock()

	cfg, ok := s.store.GetServer(serverID)
	if !ok {
		return nil, fmt.Errorf("server not found: %s", serverID)
	}

	client, err := webdav.NewClient(cfg)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if existing, ok := s.clients[serverID]; ok {
		s.mu.Unlock()
		client.Close()
		return existing, nil
	}
	s.clients[serverID] = client
	s.mu.Unlock()

	return client, nil
}

func (s *Service) resetClient(serverID string) {
	s.mu.Lock()
	if c, ok := s.clients[serverID]; ok {
		c.Close()
		delete(s.clients, serverID)
	}
	// Evict open books for this server
	prefix := serverID + "|"
	for _, key := range s.books.Keys() {
		if strings.HasPrefix(key, prefix) {
			s.books.Remove(key)
		}
	}
	s.mu.Unlock()
}

func (s *Service) bookKey(serverID, bookPath string) string {
	return serverID + "|" + model.CleanRemotePath(bookPath)
}

func (s *Service) getSource(serverID string) (archive.RemoteSource, error) {
	if serverID == model.LocalServerID {
		return s.local, nil
	}
	return s.getClient(serverID)
}

func (s *Service) getOrOpenBook(ctx context.Context, serverID, bookPath string, knownSize int64) (archive.Book, error) {
	cleaned := model.CleanRemotePath(bookPath)
	key := s.bookKey(serverID, cleaned)

	s.mu.RLock()
	if b, ok := s.books.Get(key); ok {
		s.mu.RUnlock()
		return b, nil
	}
	s.mu.RUnlock()

	src, err := s.getSource(serverID)
	if err != nil {
		return nil, err
	}

	b, err := archive.OpenBook(ctx, src, s.cacheDir, cleaned, knownSize)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.books.Add(key, b)
	s.mu.Unlock()

	return b, nil
}

func (s *Service) fetchPageBytes(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
	b, err := s.getOrOpenBook(ctx, serverID, bookPath, 0)
	if err != nil {
		return nil, "", err
	}
	return b.ReadPage(ctx, pageIdx)
}

func (s *Service) startMediaServer() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.mediaBase = "http://" + ln.Addr().String()

	mux := http.NewServeMux()
	mux.HandleFunc("/media", s.handleMedia)
	mux.HandleFunc("/pdf", s.handlePDF)

	s.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := s.httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "media server error: %v\n", err)
		}
	}()

	return nil
}

func (s *Service) writeCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
}

func (s *Service) handleMedia(w http.ResponseWriter, r *http.Request) {
	s.writeCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	q := r.URL.Query()
	if q.Get("token") != s.mediaToken {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	sid := q.Get("sid")
	bookPath := q.Get("book")
	idx, err := strconv.Atoi(q.Get("idx"))
	if sid == "" || bookPath == "" || err != nil || idx < 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	data, mime, err := s.pf.Get(ctx, sid, bookPath, idx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Service) handlePDF(w http.ResponseWriter, r *http.Request) {
	s.writeCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	q := r.URL.Query()
	if q.Get("token") != s.mediaToken {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	sid := q.Get("sid")
	remotePath := q.Get("path")
	if sid == "" || remotePath == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	if sid == model.LocalServerID {
		if lp, ok := s.local.LocalPath(remotePath); ok {
			w.Header().Set("Content-Type", "application/pdf")
			http.ServeFile(w, r, lp)
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	client, err := s.getClient(sid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	if r.Method == http.MethodHead {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		entry, err := client.Stat(ctx, remotePath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Accept-Ranges", "bytes")
		if entry.Size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(entry.Size, 10))
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	resp, err := client.OpenRangeStream(r.Context(), remotePath, r.Header.Get("Range"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Accept-Ranges", "bytes")
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Service) buildMediaURL(serverID, bookPath string, idx int) string {
	v := url.Values{}
	v.Set("token", s.mediaToken)
	v.Set("sid", serverID)
	v.Set("book", model.CleanRemotePath(bookPath))
	v.Set("idx", strconv.Itoa(idx))
	return s.mediaBase + "/media?" + v.Encode()
}

func (s *Service) buildPDFURL(serverID, remotePath string) string {
	v := url.Values{}
	v.Set("token", s.mediaToken)
	v.Set("sid", serverID)
	v.Set("path", model.CleanRemotePath(remotePath))
	return s.mediaBase + "/pdf?" + v.Encode()
}

// ---- Bound RPC methods called by MyGo frontend ----

func (s *Service) Bootstrap() (model.AppBootstrap, error) {
	return model.AppBootstrap{
		Servers:   s.store.ListServers(),
		Pinned:    s.store.ListPinned(""),
		Prefs:     s.store.GetPrefs(),
		History:   s.store.GetHistory(50),
		MediaBase: s.mediaBase,
	}, nil
}

func (s *Service) SaveServer(cfg model.ServerConfig) (model.ServerConfig, error) {
	saved, err := s.store.SaveServer(cfg)
	if err != nil {
		return model.ServerConfig{}, err
	}
	s.resetClient(saved.ID)
	return saved, nil
}

func (s *Service) DeleteServer(id string) error {
	s.resetClient(id)
	return s.store.DeleteServer(id)
}

func (s *Service) TestServer(cfg model.ServerConfig) (int64, error) {
	// Normalize URL just like store.SaveServer
	base := strings.TrimSpace(cfg.BaseURL)
	if strings.HasPrefix(strings.ToLower(base), "webdav://") {
		base = "http://" + base[len("webdav://"):]
	} else if strings.HasPrefix(strings.ToLower(base), "webdavs://") {
		base = "https://" + base[len("webdavs://"):]
	}
	cfg.BaseURL = strings.TrimRight(base, "/")
	cfg.RootPath = model.CleanRemotePath(cfg.RootPath)

	client, err := webdav.NewClient(cfg)
	if err != nil {
		return 0, err
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	start := time.Now()
	if _, err := client.ListDir(ctx, "/", true); err != nil {
		return 0, err
	}
	return time.Since(start).Milliseconds(), nil
}

func kindRank(k model.EntryKind) int {
	switch k {
	case model.KindDir:
		return 0
	case model.KindArchive:
		return 1
	case model.KindPDF:
		return 2
	case model.KindImage:
		return 3
	default:
		return 4
	}
}

func naturalCompare(a, b string) int {
	if model.NaturalLess(a, b) {
		return -1
	}
	if model.NaturalLess(b, a) {
		return 1
	}
	return strings.Compare(a, b)
}

// SortEntries sorts directory entries by sortBy ("name", "mtime", "size", "kind"),
// keeping directories grouped first unless sortBy == "kind", and respecting desc.
func SortEntries(entries []model.Entry, sortBy string, desc bool) {
	mode := strings.ToLower(strings.TrimSpace(sortBy))
	slices.SortStableFunc(entries, func(a, b model.Entry) int {
		if mode != "kind" {
			aDir := a.Kind == model.KindDir
			bDir := b.Kind == model.KindDir
			if aDir != bDir {
				if aDir {
					return -1
				}
				return 1
			}
		}

		var c int
		switch mode {
		case "mtime":
			c = cmp.Compare(a.ModTime, b.ModTime)
		case "size":
			c = cmp.Compare(a.Size, b.Size)
		case "kind":
			c = cmp.Compare(kindRank(a.Kind), kindRank(b.Kind))
		default:
			c = naturalCompare(a.Name, b.Name)
		}

		if desc {
			c = -c
		}
		if c != 0 {
			return c
		}
		return naturalCompare(a.Name, b.Name)
	})
}

func (s *Service) ListDir(serverID string, dirPath string, forceFresh bool) (model.ListDirResponse, error) {
	prefs := s.store.GetPrefs()
	return s.ListDirSorted(serverID, dirPath, prefs.SortBy, prefs.SortDesc, forceFresh)
}

func (s *Service) ListDirSorted(serverID, dirPath, sortBy string, sortDesc, forceFresh bool) (model.ListDirResponse, error) {
	src, err := s.getSource(serverID)
	if err != nil {
		return model.ListDirResponse{}, err
	}

	if dirPath == "" {
		if serverID == model.LocalServerID {
			dirPath = localfs.DefaultLocalDir()
		} else {
			dirPath = "/"
		}
	}
	cleaned := model.CleanRemotePath(dirPath)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start := time.Now()
	entries, err := src.ListDir(ctx, cleaned, forceFresh)
	if err != nil {
		return model.ListDirResponse{}, err
	}

	// Enrich entries with saved progress
	progressMap := s.store.GetAllProgressForServer(serverID)
	for i := range entries {
		e := &entries[i]
		if rec, ok := progressMap[e.Path]; ok {
			e.HasProgress = true
			e.LastPage = rec.Page
			e.TotalPages = rec.TotalPages
		} else if e.Kind == model.KindDir {
			if pp, ok := s.store.GetParentProgress(serverID, e.Path); ok {
				e.HasProgress = true
				e.LastPage = pp.LastPage
				e.TotalPages = pp.TotalPages
			}
		}
	}

	SortEntries(entries, sortBy, sortDesc)

	parent := model.ParentRemotePath(cleaned)

	return model.ListDirResponse{
		ServerID:   serverID,
		Path:       cleaned,
		Parent:     parent,
		Entries:    entries,
		DurationMs: time.Since(start).Milliseconds(),
	}, nil
}

func (s *Service) findSiblings(ctx context.Context, src archive.RemoteSource, bookPath string) (prevPath, prevTitle, nextPath, nextTitle string) {
	parent := model.ParentRemotePath(bookPath)
	if parent == "" {
		return "", "", "", ""
	}

	entries, err := src.ListDir(ctx, parent, false)
	if err != nil {
		return "", "", "", ""
	}
	SortEntries(entries, "name", false)

	var chapters []model.Entry
	for _, e := range entries {
		if e.Kind == model.KindDir || e.Kind == model.KindArchive || e.Kind == model.KindPDF {
			chapters = append(chapters, e)
		}
	}

	idx := -1
	for i, ch := range chapters {
		if ch.Path == bookPath {
			idx = i
			break
		}
	}
	if idx == -1 {
		return "", "", "", ""
	}

	if idx > 0 {
		prevPath = chapters[idx-1].Path
		prevTitle = chapters[idx-1].Name
	}
	if idx+1 < len(chapters) {
		nextPath = chapters[idx+1].Path
		nextTitle = chapters[idx+1].Name
	}
	return prevPath, prevTitle, nextPath, nextTitle
}

func (s *Service) OpenBook(serverID string, bookPath string) (model.BookResponse, error) {
	start := time.Now()
	src, err := s.getSource(serverID)
	if err != nil {
		return model.BookResponse{}, err
	}

	cleaned := model.CleanRemotePath(bookPath)
	clickedImageName := ""
	if model.ClassifyFile(path.Base(cleaned), false) == model.KindImage {
		clickedImageName = path.Base(cleaned)
		cleaned = model.ParentRemotePath(cleaned)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Try looking up known size from cached parent listing so ZIP/7z avoids extra Stat round-trip
	var knownSize int64
	var prevPath, prevTitle, nextPath, nextTitle string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		parent := model.ParentRemotePath(cleaned)
		if parent != "" {
			if entries, err := src.ListDir(ctx, parent, false); err == nil {
				for _, e := range entries {
					if e.Path == cleaned {
						knownSize = e.Size
						break
					}
				}
			}
		}
		prevPath, prevTitle, nextPath, nextTitle = s.findSiblings(ctx, src, cleaned)
	}()

	// Wait briefly for sibling/size lookup if it's cached (almost always < 15ms)
	wg.Wait()

	b, err := s.getOrOpenBook(ctx, serverID, cleaned, knownSize)
	if err != nil {
		return model.BookResponse{}, err
	}

	bookPages := b.Pages()

	// If opened a folder that has no direct images but contains chapter subfolders/archives,
	// auto-step into saved last chapter or first chapter cleanly!
	if b.Kind() == model.KindDir && len(bookPages) == 0 {
		if pp, ok := s.store.GetParentProgress(serverID, cleaned); ok && pp.LastBookPath != "" && pp.LastBookPath != cleaned {
			return s.OpenBook(serverID, pp.LastBookPath)
		}
		if entries, err := src.ListDir(ctx, cleaned, false); err == nil {
			SortEntries(entries, "name", false)
			for _, e := range entries {
				if e.Kind == model.KindDir || e.Kind == model.KindArchive || e.Kind == model.KindPDF {
					return s.OpenBook(serverID, e.Path)
				}
			}
		}
	}

	pages := make([]model.PageInfo, len(bookPages))
	for i, bp := range bookPages {
		pages[i] = model.PageInfo{
			Index: i,
			Name:  bp.Name,
			URL:   s.buildMediaURL(serverID, b.Path(), i),
			Size:  bp.Size,
			MIME:  bp.MIME,
		}
	}

	resumePage := 0
	if clickedImageName != "" {
		for i, bp := range bookPages {
			if bp.Name == clickedImageName {
				resumePage = i
				break
			}
		}
	} else if rec, ok := s.store.GetProgress(serverID, b.Path()); ok {
		resumePage = rec.Page
		if b.Kind() != model.KindPDF && len(pages) > 0 && resumePage >= len(pages) {
			resumePage = len(pages) - 1
		}
		if resumePage < 0 {
			resumePage = 0
		}
	}

	pdfURL := ""
	if b.Kind() == model.KindPDF {
		pdfURL = s.buildPDFURL(serverID, b.Path())
	} else if len(pages) > 0 {
		// Immediately start high-speed goroutine prefetch around resumePage!
		s.pf.PrefetchWindow(serverID, b.Path(), resumePage, len(pages), 6, 2)
	}

	// Speculatively pre-warm next chapter (directory or fast Range .zip/.cbz) in background
	// so pressing Down arrow switches chapters in ~0ms!
	if nextPath != "" {
		go s.warmNextChapter(serverID, nextPath)
	}

	return model.BookResponse{
		ServerID:    serverID,
		BookPath:    b.Path(),
		ParentPath:  model.ParentRemotePath(b.Path()),
		Title:       b.Title(),
		BookKind:    b.Kind(),
		Pages:       pages,
		PdfURL:      pdfURL,
		TotalPages:  len(pages),
		ResumePage:  resumePage,
		PrevChapter: prevPath,
		NextChapter: nextPath,
		PrevTitle:   prevTitle,
		NextTitle:   nextTitle,
		DurationMs:  time.Since(start).Milliseconds(),
	}, nil
}

func (s *Service) warmNextChapter(serverID, nextPath string) {
	ext := strings.ToLower(path.Ext(nextPath))
	// Only pre-warm folders or fast HTTP-Range .zip/.cbz (never speculatively download full .rar/.7z)
	kind := model.ClassifyFile(path.Base(nextPath), ext == "")
	if kind != model.KindDir && ext != ".zip" && ext != ".cbz" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	b, err := s.getOrOpenBook(ctx, serverID, nextPath, 0)
	if err != nil || b.Kind() == model.KindPDF {
		return
	}

	total := len(b.Pages())
	if total == 0 {
		return
	}

	startIdx := 0
	if rec, ok := s.store.GetProgress(serverID, b.Path()); ok && rec.Page >= 0 && rec.Page < total {
		startIdx = rec.Page
	}

	indices := []int{startIdx}
	if startIdx+1 < total {
		indices = append(indices, startIdx+1)
	}
	s.pf.PrefetchPages(serverID, b.Path(), indices)
}

func (s *Service) PrefetchAround(serverID string, bookPath string, currentPage int) error {
	key := s.bookKey(serverID, bookPath)
	s.mu.RLock()
	b, ok := s.books.Get(key)
	s.mu.RUnlock()
	if !ok || b.Kind() == model.KindPDF {
		return nil
	}

	total := len(b.Pages())
	if total <= 0 {
		return nil
	}

	s.pf.PrefetchWindow(serverID, b.Path(), currentPage, total, 6, 2)
	return nil
}

func (s *Service) SaveProgress(rec model.ProgressRecord) error {
	return s.store.SaveProgress(rec)
}

func (s *Service) GetParentProgress(serverID string, parentPath string) (*model.ParentProgress, error) {
	pp, ok := s.store.GetParentProgress(serverID, parentPath)
	if !ok {
		return nil, nil
	}
	return &pp, nil
}

func (s *Service) SavePrefs(prefs model.UserPrefs) error {
	return s.store.SavePrefs(prefs)
}

func (s *Service) GetHistory(limit int) ([]model.ProgressRecord, error) {
	return s.store.GetHistory(limit), nil
}

// ---- Pinned folders ----

func (s *Service) ListPinned(serverID string) []model.PinnedFolder {
	return s.store.ListPinned(serverID)
}

func (s *Service) PinFolder(serverID, remotePath, name string) ([]model.PinnedFolder, error) {
	return s.store.PinFolder(model.PinnedFolder{
		ServerID: serverID,
		Path:     remotePath,
		Name:     name,
	})
}

func (s *Service) UnpinFolder(serverID, remotePath string) ([]model.PinnedFolder, error) {
	return s.store.UnpinFolder(serverID, remotePath)
}

func (s *Service) IsPinned(serverID, remotePath string) bool {
	return s.store.IsPinned(serverID, remotePath)
}

// ---- Direct zero-HTTP RAM access for Native UI ----

func (s *Service) ReadPageDirect(ctx context.Context, serverID, bookPath string, pageIdx int) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.pf.Get(ctx, serverID, model.CleanRemotePath(bookPath), pageIdx)
}

func (s *Service) remoteCachePath(key, cleanedPath string) string {
	if s.cacheDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	ext := strings.ToLower(path.Ext(cleanedPath))
	if ext == "" {
		ext = ".bin"
	}
	return filepath.Join(s.cacheDir, "remote-"+hex.EncodeToString(sum[:16])+ext)
}

func (s *Service) ReadRemoteBytes(ctx context.Context, serverID, remotePath string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cleaned := model.CleanRemotePath(remotePath)
	if serverID == model.LocalServerID {
		return s.local.GetBytes(ctx, cleaned)
	}
	key := s.bookKey(serverID, cleaned)
	cachePath := s.remoteCachePath(key, cleaned)

	if cachePath != "" {
		if st, err := os.Stat(cachePath); err == nil && !st.IsDir() && st.Size() > 0 {
			if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
				return data, nil
			}
		}
	}

	s.bytesMu.Lock()
	if cachePath != "" {
		if st, err := os.Stat(cachePath); err == nil && !st.IsDir() && st.Size() > 0 {
			if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
				s.bytesMu.Unlock()
				return data, nil
			}
		}
	}
	if flight, ok := s.bytesFlights[key]; ok {
		s.bytesMu.Unlock()
		select {
		case <-flight.done:
			return flight.data, flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	flight := &bytesFlight{done: make(chan struct{})}
	s.bytesFlights[key] = flight
	s.bytesMu.Unlock()

	go func() {
		data, err := s.fetchAndCacheRemoteBytes(serverID, cleaned, cachePath)

		s.bytesMu.Lock()
		delete(s.bytesFlights, key)
		flight.data = data
		flight.err = err
		close(flight.done)
		s.bytesMu.Unlock()
	}()

	select {
	case <-flight.done:
		return flight.data, flight.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) fetchAndCacheRemoteBytes(serverID, cleanedPath, cachePath string) ([]byte, error) {
	client, err := s.getClient(serverID)
	if err != nil {
		return nil, err
	}
	fetchCtx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	data, err := client.GetBytes(fetchCtx, cleanedPath)
	if err != nil {
		return nil, err
	}

	if cachePath != "" && len(data) > 0 {
		if err := os.MkdirAll(s.cacheDir, 0o755); err == nil {
			if tmp, err := os.CreateTemp(s.cacheDir, ".tmp-remote-*"); err == nil {
				tmpPath := tmp.Name()
				if _, werr := tmp.Write(data); werr == nil && tmp.Close() == nil {
					if rerr := os.Rename(tmpPath, cachePath); rerr != nil {
						_ = os.Remove(tmpPath)
					}
				} else {
					_ = tmp.Close()
					_ = os.Remove(tmpPath)
				}
			}
		}
	}
	return data, nil
}

func (s *Service) GetPrefs() model.UserPrefs {
	return s.store.GetPrefs()
}

func (s *Service) ListServers() []model.ServerConfig {
	return s.store.ListServers()
}

func (s *Service) GetBookProgress(serverID, bookPath string) (model.ProgressRecord, bool) {
	return s.store.GetProgress(serverID, bookPath)
}

// ReadCoverBytes resolves and reads the first representative image bytes for an entry
// (direct image, first image inside a directory or its first child chapter, or first page of a fast archive).
func (s *Service) ReadCoverBytes(ctx context.Context, serverID, entryPath string, entryKind model.EntryKind) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	src, err := s.getSource(serverID)
	if err != nil {
		return nil, "", err
	}
	cleaned := model.CleanRemotePath(entryPath)
	return s.readCoverRecursive(ctx, src, serverID, cleaned, entryKind, 1)
}

func (s *Service) readCoverRecursive(ctx context.Context, src archive.RemoteSource, serverID, cleaned string, kind model.EntryKind, depth int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	switch kind {
	case model.KindImage:
		data, err := src.GetBytes(ctx, cleaned)
		if err != nil {
			return nil, "", err
		}
		return data, model.MimeByFilename(path.Base(cleaned)), nil

	case model.KindArchive:
		ext := strings.ToLower(path.Ext(cleaned))
		// On remote WebDAV, only read fast Range-accessible .zip/.cbz for sidebar thumbnails;
		// avoid downloading entire remote .rar/.7z archives just for a cover preview.
		if serverID != model.LocalServerID && ext != ".zip" && ext != ".cbz" {
			return nil, "", errors.New("cover skipped for remote non-zip archive")
		}
		b, err := s.getOrOpenBook(ctx, serverID, cleaned, 0)
		if err != nil {
			return nil, "", err
		}
		if len(b.Pages()) == 0 {
			return nil, "", errors.New("archive has no images")
		}
		return b.ReadPage(ctx, 0)

	case model.KindDir:
		entries, err := src.ListDir(ctx, cleaned, false)
		if err != nil {
			return nil, "", err
		}
		SortEntries(entries, "name", false)
		for _, e := range entries {
			if e.Kind == model.KindImage {
				data, err := src.GetBytes(ctx, e.Path)
				if err == nil && len(data) > 0 {
					return data, model.MimeByFilename(e.Name), nil
				}
			}
		}
		if depth <= 0 {
			return nil, "", errors.New("no direct cover image in directory")
		}
		tried := 0
		for _, e := range entries {
			if e.Kind != model.KindDir && e.Kind != model.KindArchive {
				continue
			}
			data, mime, err := s.readCoverRecursive(ctx, src, serverID, e.Path, e.Kind, depth-1)
			if err == nil && len(data) > 0 {
				return data, mime, nil
			}
			tried++
			if tried >= 3 {
				break
			}
		}
		return nil, "", errors.New("no cover image found")

	default:
		return nil, "", errors.New("unsupported cover entry kind")
	}
}
