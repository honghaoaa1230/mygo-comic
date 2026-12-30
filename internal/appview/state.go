package appview

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	lru "github.com/hashicorp/golang-lru/v2"

	"mygo-comic/internal/decode"
	"mygo-comic/internal/localfs"
	"mygo-comic/internal/model"
	"mygo-comic/internal/service"
)

const (
	maxDecodedMedia = 48
	maxDecodedThumb = 512
	maxOpenPDFs     = 4
	thumbMaxEdge    = 128
	thumbWorkers    = 4
)

type thumbCacheEntry struct {
	bm *ui.Bitmap
}

type thumbFlight struct {
	done chan struct{}
	bm   *ui.Bitmap
}

// AppController holds shared cross-window backend state, preferences, and GPU bitmap caches.
type AppController struct {
	Svc          *service.Service
	Prefs        *ui.Signal[model.UserPrefs]
	Servers      *ui.Signal[[]model.ServerConfig]
	Pinned       *ui.Signal[[]model.PinnedFolder]
	OpenWindowFn func(serverID, dirPath, bookPath string)

	mu           sync.Mutex
	mediaCache   *lru.Cache[string, *decode.PageMedia]
	thumbCache   *lru.Cache[string, thumbCacheEntry]
	thumbFlights map[string]*thumbFlight
	thumbSem     chan struct{}
	pdfCache     *lru.Cache[string, *decode.PDFDocument]
	nextTabID    atomic.Int64
}

func NewAppController(svc *service.Service) *AppController {
	mCache, _ := lru.New[string, *decode.PageMedia](maxDecodedMedia)
	tCache, _ := lru.New[string, thumbCacheEntry](maxDecodedThumb)
	pdfCache, _ := lru.NewWithEvict[string, *decode.PDFDocument](maxOpenPDFs, func(_ string, doc *decode.PDFDocument) {
		if doc != nil {
			_ = doc.Close()
		}
	})

	prefs := svc.GetPrefs()
	ac := &AppController{
		Svc:          svc,
		Prefs:        ui.NewSignalFunc(prefs, func(a, b model.UserPrefs) bool { return a == b }),
		Servers:      ui.NewSignalFunc(svc.ListServers(), nil),
		Pinned:       ui.NewSignalFunc(svc.ListPinned(""), nil),
		mediaCache:   mCache,
		thumbCache:   tCache,
		thumbFlights: make(map[string]*thumbFlight),
		thumbSem:     make(chan struct{}, thumbWorkers),
		pdfCache:     pdfCache,
	}
	ac.ApplyTheme(prefs.ThemeMode)
	return ac
}

func (ac *AppController) Close() {
	ac.mu.Lock()
	if ac.pdfCache != nil {
		ac.pdfCache.Purge()
	}
	if ac.mediaCache != nil {
		ac.mediaCache.Purge()
	}
	if ac.thumbCache != nil {
		ac.thumbCache.Purge()
	}
	ac.mu.Unlock()
}

func (ac *AppController) ApplyTheme(mode string) {
	switch mode {
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

func (ac *AppController) UpdatePrefs(fn func(*model.UserPrefs)) {
	prev := ac.Prefs.Peek()
	p := prev
	fn(&p)
	ac.Prefs.Set(p)
	if p.ThemeMode != prev.ThemeMode {
		ac.ApplyTheme(p.ThemeMode)
	}
	go func(prefs model.UserPrefs) {
		_ = ac.Svc.SavePrefs(prefs)
	}(p)
}

func (ac *AppController) RefreshServers() {
	ac.Servers.Set(ac.Svc.ListServers())
}

func (ac *AppController) RefreshPinned() {
	ac.Pinned.Set(ac.Svc.ListPinned(""))
}

func (ac *AppController) bitmapKey(serverID, bookPath string, pageIdx int) string {
	return fmt.Sprintf("%s|%s|%d", serverID, model.CleanRemotePath(bookPath), pageIdx)
}

func (ac *AppController) pdfKey(serverID, bookPath string) string {
	return serverID + "|" + model.CleanRemotePath(bookPath)
}

func (ac *AppController) thumbKey(serverID, entryPath string) string {
	return serverID + "|" + model.CleanRemotePath(entryPath)
}

func (ac *AppController) PeekThumbnail(serverID, entryPath string) (*ui.Bitmap, bool) {
	key := ac.thumbKey(serverID, entryPath)
	ac.mu.Lock()
	defer ac.mu.Unlock()
	if ac.thumbCache == nil {
		return nil, false
	}
	entry, ok := ac.thumbCache.Get(key)
	return entry.bm, ok
}

func (ac *AppController) GetOrDecodeThumbnail(ctx context.Context, serverID string, entry model.Entry) *ui.Bitmap {
	if serverID == "" || entry.Path == "" || entry.Kind == model.KindOther {
		return nil
	}
	key := ac.thumbKey(serverID, entry.Path)

	ac.mu.Lock()
	if ac.thumbCache != nil {
		if cached, ok := ac.thumbCache.Get(key); ok {
			ac.mu.Unlock()
			return cached.bm
		}
	}
	if ac.thumbFlights == nil {
		ac.thumbFlights = make(map[string]*thumbFlight)
	}
	if flight, ok := ac.thumbFlights[key]; ok {
		ac.mu.Unlock()
		select {
		case <-flight.done:
			return flight.bm
		case <-ctx.Done():
			return nil
		}
	}
	flight := &thumbFlight{done: make(chan struct{})}
	ac.thumbFlights[key] = flight
	sem := ac.thumbSem
	ac.mu.Unlock()

	defer func() {
		ac.mu.Lock()
		delete(ac.thumbFlights, key)
		close(flight.done)
		ac.mu.Unlock()
	}()

	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return nil
		}
	}

	var bm *ui.Bitmap
	if entry.Kind == model.KindPDF {
		// Only render cover thumbnails for local PDFs so remote WebDAV PDFs aren't downloaded eagerly.
		if serverID == model.LocalServerID {
			if doc, err := ac.GetOrOpenPDF(ctx, serverID, entry.Path); err == nil && doc.PageCount() > 0 {
				if rendered, err := doc.RenderPage(0, thumbMaxEdge); err == nil {
					bm = rendered
				}
			}
		}
	} else {
		if data, mime, err := ac.Svc.ReadCoverBytes(ctx, serverID, entry.Path, entry.Kind); err == nil && len(data) > 0 {
			if decoded, err := decode.DecodeThumbnail(data, mime, thumbMaxEdge); err == nil {
				bm = decoded
			}
		}
	}

	flight.bm = bm
	if ctx.Err() == nil {
		ac.mu.Lock()
		if ac.thumbCache != nil {
			ac.thumbCache.Add(key, thumbCacheEntry{bm: bm})
		}
		ac.mu.Unlock()
	}
	return bm
}

func (ac *AppController) GetOrOpenPDF(ctx context.Context, serverID, bookPath string) (*decode.PDFDocument, error) {
	key := ac.pdfKey(serverID, bookPath)
	ac.mu.Lock()
	if doc, ok := ac.pdfCache.Get(key); ok {
		ac.mu.Unlock()
		return doc, nil
	}
	ac.mu.Unlock()

	raw, err := ac.Svc.ReadRemoteBytes(ctx, serverID, bookPath)
	if err != nil {
		return nil, err
	}
	doc, err := decode.OpenPDF(raw)
	if err != nil {
		return nil, err
	}

	ac.mu.Lock()
	if existing, ok := ac.pdfCache.Get(key); ok {
		ac.mu.Unlock()
		_ = doc.Close()
		return existing, nil
	}
	ac.pdfCache.Add(key, doc)
	ac.mu.Unlock()
	return doc, nil
}

func (ac *AppController) GetOrDecodePage(ctx context.Context, serverID, bookPath string, bookKind model.EntryKind, pageIdx int) (*decode.PageMedia, error) {
	key := ac.bitmapKey(serverID, bookPath, pageIdx)
	ac.mu.Lock()
	if ac.mediaCache != nil {
		if media, ok := ac.mediaCache.Get(key); ok {
			ac.mu.Unlock()
			return media, nil
		}
	}
	ac.mu.Unlock()

	var media *decode.PageMedia

	if bookKind == model.KindPDF {
		doc, err := ac.GetOrOpenPDF(ctx, serverID, bookPath)
		if err != nil {
			return nil, err
		}
		bm, err := doc.RenderPage(pageIdx, 1800)
		if err != nil {
			return nil, err
		}
		media = decode.NewStaticMedia(bm)
	} else {
		data, mime, err := ac.Svc.ReadPageDirect(ctx, serverID, bookPath, pageIdx)
		if err != nil {
			return nil, err
		}
		media, err = decode.DecodeMedia(data, mime)
		if err != nil {
			return nil, err
		}
	}

	ac.mu.Lock()
	if ac.mediaCache != nil {
		ac.mediaCache.Add(key, media)
	}
	ac.mu.Unlock()
	return media, nil
}

func (ac *AppController) PreDecodeAround(serverID, bookPath string, bookKind model.EntryKind, currentPage, totalPages int) {
	if bookKind != model.KindPDF {
		_ = ac.Svc.PrefetchAround(serverID, bookPath, currentPage)
	}
	candidates := []int{currentPage + 1, currentPage + 2, currentPage - 1}
	for _, idx := range candidates {
		if idx < 0 || idx >= totalPages {
			continue
		}
		key := ac.bitmapKey(serverID, bookPath, idx)
		ac.mu.Lock()
		exists := false
		if ac.mediaCache != nil {
			_, exists = ac.mediaCache.Peek(key)
		}
		ac.mu.Unlock()
		if exists {
			continue
		}
		go func(pageIdx int) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = ac.GetOrDecodePage(ctx, serverID, bookPath, bookKind, pageIdx)
		}(idx)
	}
}

// TabState holds the independent browsing and reading state of one tab.
type TabState struct {
	ID  int
	Win *WindowState

	Title      *ui.Signal[string]
	ServerID   *ui.Signal[string]
	DirPath    *ui.Signal[string]
	ParentPath *ui.Signal[string]
	Entries    *ui.Signal[[]model.Entry]
	DirLoading *ui.Signal[bool]
	DirError   *ui.Signal[string]
	ParentProg *ui.Signal[*model.ParentProgress]
	FilterText *ui.Signal[string]

	Book           *ui.Signal[*model.BookResponse]
	BookLoading    *ui.Signal[bool]
	BookError      *ui.Signal[string]
	CurrentPage    *ui.Signal[int]
	TotalPages     *ui.Signal[int]
	PrimaryMedia   *ui.Signal[*decode.PageMedia]
	SecondaryMedia *ui.Signal[*decode.PageMedia]
	PageLoading    *ui.Signal[bool]
	Zoom           *ui.Signal[float64]
	Rotation       *ui.Signal[int]
	PanOffset      *ui.Signal[ui.Point]

	pageGen      atomic.Int64
	dirGen       atomic.Int64
	bookGen      atomic.Int64
	saveTimerMu  sync.Mutex
	saveTimer    *time.Timer
	scrollBitMu  sync.Mutex
	scrollLoaded map[int]*ui.Signal[*decode.PageMedia]
	thumbMu      sync.Mutex
	thumbCtx     context.Context
	thumbCancel  context.CancelFunc
	thumbSigs    map[string]*ui.Signal[*ui.Bitmap]
}

func newTabState(win *WindowState, serverID, dirPath string) *TabState {
	id := int(win.App.nextTabID.Add(1))
	if dirPath == "" {
		dirPath = win.DefaultDirForServer(serverID)
	}
	tCtx, tCancel := context.WithCancel(context.Background())
	return &TabState{
		ID:             id,
		Win:            win,
		Title:          ui.NewSignal("新标签页"),
		ServerID:       ui.NewSignal(serverID),
		DirPath:        ui.NewSignal(dirPath),
		ParentPath:     ui.NewSignal(""),
		Entries:        ui.NewSignalFunc([]model.Entry(nil), nil),
		DirLoading:     ui.NewSignal(false),
		DirError:       ui.NewSignal(""),
		ParentProg:     ui.NewSignalFunc[*model.ParentProgress](nil, nil),
		FilterText:     ui.NewSignal(""),
		Book:           ui.NewSignalFunc[*model.BookResponse](nil, nil),
		BookLoading:    ui.NewSignal(false),
		BookError:      ui.NewSignal(""),
		CurrentPage:    ui.NewSignal(0),
		TotalPages:     ui.NewSignal(0),
		PrimaryMedia:   ui.NewSignalFunc[*decode.PageMedia](nil, nil),
		SecondaryMedia: ui.NewSignalFunc[*decode.PageMedia](nil, nil),
		PageLoading:    ui.NewSignal(false),
		Zoom:           ui.NewSignal(1.0),
		Rotation:       ui.NewSignal(0),
		PanOffset:      ui.NewSignalFunc(ui.Point{}, func(a, b ui.Point) bool { return a == b }),
		scrollLoaded:   make(map[int]*ui.Signal[*decode.PageMedia]),
		thumbCtx:       tCtx,
		thumbCancel:    tCancel,
		thumbSigs:      make(map[string]*ui.Signal[*ui.Bitmap]),
	}
}

func (t *TabState) resetThumbLoader() {
	t.thumbMu.Lock()
	if t.thumbCancel != nil {
		t.thumbCancel()
	}
	t.thumbCtx, t.thumbCancel = context.WithCancel(context.Background())
	t.thumbSigs = make(map[string]*ui.Signal[*ui.Bitmap])
	t.thumbMu.Unlock()
}

// GetEntryThumbSignal returns a reactive thumbnail bitmap signal for a sidebar entry,
// populating it synchronously from cache or decoding it asynchronously in a bounded pool.
func (t *TabState) GetEntryThumbSignal(entry model.Entry) *ui.Signal[*ui.Bitmap] {
	sid := t.ServerID.Peek()
	key := sid + "|" + model.CleanRemotePath(entry.Path)

	t.thumbMu.Lock()
	if sig, ok := t.thumbSigs[key]; ok {
		t.thumbMu.Unlock()
		return sig
	}
	cachedBM, cached := t.Win.App.PeekThumbnail(sid, entry.Path)
	sig := ui.NewSignalFunc[*ui.Bitmap](cachedBM, nil)
	t.thumbSigs[key] = sig
	ctx := t.thumbCtx
	t.thumbMu.Unlock()

	if cached || entry.Kind == model.KindOther {
		return sig
	}

	go func() {
		reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		bm := t.Win.App.GetOrDecodeThumbnail(reqCtx, sid, entry)
		if bm == nil || ctx.Err() != nil {
			return
		}
		t.post(func() {
			if ctx.Err() == nil {
				sig.Set(bm)
			}
		})
	}()
	return sig
}

func (t *TabState) post(fn func()) {
	t.Win.Post(fn)
}

// GetScrollPageSignal returns a reactive PageMedia signal for a given page index in vertical scroll mode.
func (t *TabState) GetScrollPageSignal(pageIdx int) *ui.Signal[*decode.PageMedia] {
	t.scrollBitMu.Lock()
	sig, ok := t.scrollLoaded[pageIdx]
	if !ok {
		sig = ui.NewSignalFunc[*decode.PageMedia](nil, nil)
		t.scrollLoaded[pageIdx] = sig
		t.scrollBitMu.Unlock()

		b := t.Book.Peek()
		if b != nil {
			gen := t.bookGen.Load()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				media, err := t.Win.App.GetOrDecodePage(ctx, b.ServerID, b.BookPath, b.BookKind, pageIdx)
				if err != nil || t.bookGen.Load() != gen {
					return
				}
				t.post(func() {
					if t.bookGen.Load() == gen {
						sig.Set(media)
					}
				})
			}()
		}
		return sig
	}
	t.scrollBitMu.Unlock()
	return sig
}

func (t *TabState) LoadDir(dirPath string, forceFresh bool) {
	sid := t.ServerID.Peek()
	if sid == "" {
		servers := t.Win.App.Servers.Peek()
		if len(servers) > 0 {
			sid = servers[0].ID
		} else {
			sid = model.LocalServerID
		}
		t.ServerID.Set(sid)
	}
	if dirPath == "" {
		dirPath = t.Win.DefaultDirForServer(sid)
	}
	gen := t.dirGen.Add(1)
	t.DirLoading.Set(true)
	t.DirError.Set("")

	prefs := t.Win.App.Prefs.Peek()
	sortBy := prefs.SortBy
	if sortBy == "" {
		sortBy = "name"
	}
	sortDesc := prefs.SortDesc

	go func() {
		resp, err := t.Win.App.Svc.ListDirSorted(sid, dirPath, sortBy, sortDesc, forceFresh)
		pp, _ := t.Win.App.Svc.GetParentProgress(sid, model.CleanRemotePath(dirPath))
		t.post(func() {
			if t.dirGen.Load() != gen {
				return
			}
			t.DirLoading.Set(false)
			if err != nil {
				t.DirError.Set(err.Error())
				return
			}
			t.resetThumbLoader()
			t.DirPath.Set(resp.Path)
			t.ParentPath.Set(resp.Parent)
			t.Entries.Set(resp.Entries)
			t.ParentProg.Set(pp)
			if sid == model.LocalServerID && resp.Path != "" {
				if t.Win.App.Prefs.Peek().LastLocalDir != resp.Path {
					t.Win.App.UpdatePrefs(func(p *model.UserPrefs) {
						p.LastLocalDir = resp.Path
					})
				}
			}
			if t.Book.Peek() == nil {
				base := path.Base(resp.Path)
				if base == "/" || base == "." || base == "" {
					base = "根目录"
				}
				t.Title.Set(base)
			}
		})
	}()
}

func (t *TabState) ReSortEntries() {
	prefs := t.Win.App.Prefs.Peek()
	entries := append([]model.Entry(nil), t.Entries.Peek()...)
	service.SortEntries(entries, prefs.SortBy, prefs.SortDesc)
	t.Entries.Set(entries)
}

func (t *TabState) OpenBook(bookPath string) {
	t.SaveProgressNow()
	t.Win.ClearNonTextFocus()

	sid := t.ServerID.Peek()
	if sid == "" {
		servers := t.Win.App.Servers.Peek()
		if len(servers) > 0 {
			sid = servers[0].ID
		} else {
			sid = model.LocalServerID
		}
		t.ServerID.Set(sid)
	}

	gen := t.bookGen.Add(1)
	t.BookLoading.Set(true)
	t.BookError.Set("")

	go func() {
		resp, err := t.Win.App.Svc.OpenBook(sid, bookPath)
		if err != nil {
			t.post(func() {
				if t.bookGen.Load() != gen {
					return
				}
				t.BookLoading.Set(false)
				t.BookError.Set(err.Error())
			})
			return
		}

		if resp.BookKind == model.KindPDF {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			doc, pdfErr := t.Win.App.GetOrOpenPDF(ctx, sid, resp.BookPath)
			cancel()
			if pdfErr != nil {
				t.post(func() {
					if t.bookGen.Load() != gen {
						return
					}
					t.BookLoading.Set(false)
					t.BookError.Set("PDF 打开失败: " + pdfErr.Error())
				})
				return
			}
			resp.TotalPages = doc.PageCount()
			if resp.ResumePage >= resp.TotalPages && resp.TotalPages > 0 {
				resp.ResumePage = resp.TotalPages - 1
			}
		}

		bookCopy := resp
		t.post(func() {
			if t.bookGen.Load() != gen {
				return
			}
			t.scrollBitMu.Lock()
			t.scrollLoaded = make(map[int]*ui.Signal[*decode.PageMedia])
			t.scrollBitMu.Unlock()

			t.BookLoading.Set(false)
			t.Book.Set(&bookCopy)
			t.Title.Set(bookCopy.Title)
			t.TotalPages.Set(bookCopy.TotalPages)
			t.Zoom.Set(1.0)
			t.Rotation.Set(0)
			t.PanOffset.Set(ui.Point{})
			if bookCopy.ParentPath != "" && bookCopy.ParentPath != t.DirPath.Peek() {
				t.LoadDir(bookCopy.ParentPath, false)
			}
			t.Win.ClearNonTextFocus()
			t.GoToPage(bookCopy.ResumePage)
		})
	}()
}

func (t *TabState) GoToPage(page int) {
	b := t.Book.Peek()
	if b == nil {
		return
	}
	total := t.TotalPages.Peek()
	if total <= 0 {
		t.CurrentPage.Set(0)
		t.PrimaryMedia.Set(nil)
		t.SecondaryMedia.Set(nil)
		return
	}
	if page < 0 {
		page = 0
	}
	if page >= total {
		page = total - 1
	}

	t.CurrentPage.Set(page)
	t.PanOffset.Set(ui.Point{})
	t.Win.SyncSliderFromTab(t)
	t.scheduleSaveProgress()

	gen := t.pageGen.Add(1)
	t.PageLoading.Set(true)
	prefs := t.Win.App.Prefs.Peek()
	wantDouble := prefs.ViewMode == "double" && page+1 < total

	t.Win.App.PreDecodeAround(b.ServerID, b.BookPath, b.BookKind, page, total)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		m1, err1 := t.Win.App.GetOrDecodePage(ctx, b.ServerID, b.BookPath, b.BookKind, page)
		var m2 *decode.PageMedia
		if err1 == nil && wantDouble && m1 != nil {
			w, h := m1.Size()
			// Only show a second page if the first page is portrait (not a wide spread)
			if w <= h {
				if candidate, err2 := t.Win.App.GetOrDecodePage(ctx, b.ServerID, b.BookPath, b.BookKind, page+1); err2 == nil && candidate != nil {
					w2, h2 := candidate.Size()
					if w2 <= h2 {
						m2 = candidate
					}
				}
			}
		}

		t.post(func() {
			if t.pageGen.Load() != gen {
				return
			}
			t.PageLoading.Set(false)
			if err1 != nil {
				t.BookError.Set(err1.Error())
				return
			}
			t.BookError.Set("")
			t.PrimaryMedia.Set(m1)
			t.SecondaryMedia.Set(m2)
		})
	}()
}

func (t *TabState) pageStep() int {
	if t.Win.App.Prefs.Peek().ViewMode == "double" && t.SecondaryMedia.Peek() != nil {
		return 2
	}
	return 1
}

func (t *TabState) NextPage() {
	b := t.Book.Peek()
	if b == nil {
		return
	}
	total := t.TotalPages.Peek()
	cur := t.CurrentPage.Peek()
	next := cur + t.pageStep()
	if next < total {
		t.GoToPage(next)
	} else if b.NextChapter != "" {
		t.NextChapter()
	}
}

func (t *TabState) PrevPage() {
	b := t.Book.Peek()
	if b == nil {
		return
	}
	cur := t.CurrentPage.Peek()
	if cur > 0 {
		step := 1
		if t.Win.App.Prefs.Peek().ViewMode == "double" {
			step = 2
			// If the immediately preceding page is already cached as a wide landscape spread,
			// step back by 1 so it is never skipped.
			if cur >= 2 {
				prevKey := t.Win.App.bitmapKey(b.ServerID, b.BookPath, cur-1)
				t.Win.App.mu.Lock()
				var prevMedia *decode.PageMedia
				if t.Win.App.mediaCache != nil {
					prevMedia, _ = t.Win.App.mediaCache.Peek(prevKey)
				}
				t.Win.App.mu.Unlock()
				if prevMedia != nil {
					if w, h := prevMedia.Size(); w > h {
						step = 1
					}
				}
			}
		}
		prev := cur - step
		if prev < 0 {
			prev = 0
		}
		t.GoToPage(prev)
	} else if b.PrevChapter != "" {
		t.PrevChapter()
	}
}

func (t *TabState) NextChapter() {
	b := t.Book.Peek()
	if b == nil || b.NextChapter == "" {
		return
	}
	t.OpenBook(b.NextChapter)
}

func (t *TabState) PrevChapter() {
	b := t.Book.Peek()
	if b == nil || b.PrevChapter == "" {
		return
	}
	t.OpenBook(b.PrevChapter)
}

func (t *TabState) scheduleSaveProgress() {
	t.saveTimerMu.Lock()
	if t.saveTimer != nil {
		t.saveTimer.Stop()
	}
	t.saveTimer = time.AfterFunc(350*time.Millisecond, func() {
		t.SaveProgressNow()
	})
	t.saveTimerMu.Unlock()
}

func (t *TabState) SaveProgressNow() {
	t.saveTimerMu.Lock()
	if t.saveTimer != nil {
		t.saveTimer.Stop()
		t.saveTimer = nil
	}
	t.saveTimerMu.Unlock()

	b := t.Book.Peek()
	if b == nil {
		return
	}
	total := t.TotalPages.Peek()
	if total <= 0 {
		return
	}
	rec := model.ProgressRecord{
		ServerID:   b.ServerID,
		BookPath:   b.BookPath,
		ParentPath: b.ParentPath,
		Title:      b.Title,
		BookKind:   b.BookKind,
		Page:       t.CurrentPage.Peek(),
		TotalPages: total,
		UpdatedAt:  time.Now().UnixMilli(),
	}
	go func() {
		_ = t.Win.App.Svc.SaveProgress(rec)
	}()
}

// WindowState represents one independent native macOS window with its own tabs, sidebar, and settings modal.
type WindowState struct {
	App *AppController
	Win *mygo.Window

	ctxMu sync.Mutex
	uiCtx *ui.Context

	Tabs         *ui.Signal[[]*TabState]
	ActiveTabID  *ui.Signal[int]
	SidebarOpen  *ui.Signal[bool]
	SidebarWidth *ui.Signal[float32]
	SidebarMode  *ui.Signal[int] // 0 = 目录, 1 = 固定文件夹
	SettingsOpen *ui.Signal[bool]
	SliderValue  *ui.Signal[float64]

	syncingSlider bool
}

func NewWindowState(app *AppController, initialServerID, initialDir, initialBook string) *WindowState {
	prefs := app.Prefs.Peek()
	if initialServerID == "" {
		initialServerID = prefs.ActiveServerID
	}
	if initialServerID == "" {
		if srvs := app.Servers.Peek(); len(srvs) > 0 {
			initialServerID = srvs[0].ID
		} else {
			initialServerID = model.LocalServerID
		}
	}

	ws := &WindowState{
		App:          app,
		Tabs:         ui.NewSignalFunc([]*TabState(nil), nil),
		ActiveTabID:  ui.NewSignal(0),
		SidebarOpen:  ui.NewSignal(prefs.SidebarPinned),
		SidebarWidth: ui.NewSignal[float32](268),
		SidebarMode:  ui.NewSignal(0),
		SettingsOpen: ui.NewSignal(false),
		SliderValue:  ui.NewSignal(0.0),
	}

	first := ws.NewTab(initialServerID, initialDir, initialBook)
	ws.ActiveTabID.Set(first.ID)
	return ws
}

func (ws *WindowState) DefaultDirForServer(serverID string) string {
	if serverID == model.LocalServerID {
		if dir := strings.TrimSpace(ws.App.Prefs.Peek().LastLocalDir); dir != "" {
			if st, err := os.Stat(filepath.FromSlash(dir)); err == nil && st.IsDir() {
				return model.CleanRemotePath(dir)
			}
		}
		return localfs.DefaultLocalDir()
	}
	return "/"
}

// OpenLocalPath opens a local comic folder, archive, PDF, or image in the active tab.
func (ws *WindowState) OpenLocalPath(osPath string) {
	ws.openLocalPath(osPath, false)
}

// OpenLocalPathInNewTab opens a local comic folder, archive, PDF, or image in a new tab.
func (ws *WindowState) OpenLocalPathInNewTab(osPath string) {
	ws.openLocalPath(osPath, true)
}

func (ws *WindowState) openLocalPath(osPath string, inNewTab bool) {
	if strings.TrimSpace(osPath) == "" {
		return
	}
	absPath, err := filepath.Abs(osPath)
	if err != nil {
		absPath = osPath
	}
	st, err := os.Stat(absPath)
	if err != nil {
		ws.ShowToast("无法打开本地路径: " + err.Error())
		return
	}
	cleaned := model.CleanRemotePath(filepath.ToSlash(absPath))

	ws.SidebarMode.Set(0)
	ws.App.UpdatePrefs(func(p *model.UserPrefs) {
		p.ActiveServerID = model.LocalServerID
		if st.IsDir() {
			p.LastLocalDir = cleaned
		} else if parent := model.ParentRemotePath(cleaned); parent != "" {
			p.LastLocalDir = parent
		}
	})

	var tab *TabState
	if inNewTab {
		if st.IsDir() {
			// Create a fresh tab without double-loading; openOrBrowseDir will populate it.
			tab = newTabState(ws, model.LocalServerID, cleaned)
			tab.Title.Set(folderDisplayName(cleaned))
			tabs := append(append([]*TabState(nil), ws.Tabs.Peek()...), tab)
			ws.Tabs.Set(tabs)
			ws.ActiveTabID.Set(tab.ID)
			ws.SyncSliderFromTab(tab)
			openOrBrowseDir(tab, cleaned)
			return
		}
		parent := model.ParentRemotePath(cleaned)
		ws.NewTab(model.LocalServerID, parent, cleaned)
		return
	}

	tab = ws.PeekActiveTab()
	if tab == nil {
		if st.IsDir() {
			tab = newTabState(ws, model.LocalServerID, cleaned)
			tab.Title.Set(folderDisplayName(cleaned))
			tabs := append(append([]*TabState(nil), ws.Tabs.Peek()...), tab)
			ws.Tabs.Set(tabs)
			ws.ActiveTabID.Set(tab.ID)
			ws.SyncSliderFromTab(tab)
			openOrBrowseDir(tab, cleaned)
			return
		}
		ws.NewTab(model.LocalServerID, model.ParentRemotePath(cleaned), cleaned)
		return
	}

	tab.ServerID.Set(model.LocalServerID)
	if st.IsDir() {
		openOrBrowseDir(tab, cleaned)
		return
	}

	if parent := model.ParentRemotePath(cleaned); parent != "" {
		tab.LoadDir(parent, false)
	}
	tab.OpenBook(cleaned)
}

func (ws *WindowState) OpenLocalFolderDialog() {
	defaultDir := filepath.FromSlash(ws.DefaultDirForServer(model.LocalServerID))
	win := ws.Win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "选择本地漫画文件夹",
			ButtonLabel: "打开",
			DefaultPath: defaultDir,
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := paths[0]
		ws.Post(func() {
			ws.OpenLocalPathInNewTab(chosen)
		})
	}()
}

func (ws *WindowState) OpenLocalFileDialog() {
	defaultDir := filepath.FromSlash(ws.DefaultDirForServer(model.LocalServerID))
	win := ws.Win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      win,
			Title:       "打开本地漫画或图片",
			ButtonLabel: "打开",
			DefaultPath: defaultDir,
			Filters: []mygo.FileFilter{
				{
					Name: "漫画与图片",
					Extensions: []string{
						"cbz", "zip", "cbr", "rar", "cb7", "7z", "pdf",
						"jpg", "jpeg", "jfif", "png", "webp", "gif", "avif", "heic", "heif", "bmp", "tif", "tiff",
					},
				},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := paths[0]
		ws.Post(func() {
			ws.OpenLocalPath(chosen)
		})
	}()
}

func (ws *WindowState) SetUIContext(c *ui.Context) {
	ws.ctxMu.Lock()
	ws.uiCtx = c
	ws.ctxMu.Unlock()
}

// ClearNonTextFocus releases keyboard focus from non-text controls (e.g. progress
// slider, sidebar buttons) so reader shortcuts work without disturbing active text
// inputs or the settings modal.
func (ws *WindowState) ClearNonTextFocus() {
	ws.ctxMu.Lock()
	c := ws.uiCtx
	ws.ctxMu.Unlock()
	if c == nil || c.FocusTakesText() || ws.SettingsOpen.Peek() {
		return
	}
	c.Blur()
}

func (ws *WindowState) Post(fn func()) {
	ws.ctxMu.Lock()
	c := ws.uiCtx
	ws.ctxMu.Unlock()
	if c != nil {
		c.Post(fn)
		return
	}
	mygo.RunOnMain(fn)
}

func (ws *WindowState) ShowToast(msg string) {
	ws.Post(func() {
		ws.ctxMu.Lock()
		c := ws.uiCtx
		ws.ctxMu.Unlock()
		if c != nil {
			c.Toast(msg)
		}
	})
}

func (ws *WindowState) ActiveTab() *TabState {
	id := ws.ActiveTabID.Get()
	tabs := ws.Tabs.Get()
	for _, t := range tabs {
		if t.ID == id {
			return t
		}
	}
	if len(tabs) > 0 {
		return tabs[0]
	}
	return nil
}

func (ws *WindowState) PeekActiveTab() *TabState {
	id := ws.ActiveTabID.Peek()
	tabs := ws.Tabs.Peek()
	for _, t := range tabs {
		if t.ID == id {
			return t
		}
	}
	if len(tabs) > 0 {
		return tabs[0]
	}
	return nil
}

func (ws *WindowState) NewTab(serverID, dirPath, bookPath string) *TabState {
	if serverID == "" {
		if cur := ws.PeekActiveTab(); cur != nil {
			serverID = cur.ServerID.Peek()
		}
	}
	if serverID == "" {
		if srvs := ws.App.Servers.Peek(); len(srvs) > 0 {
			serverID = srvs[0].ID
		} else {
			serverID = model.LocalServerID
		}
	}
	if dirPath == "" && bookPath == "" {
		if cur := ws.PeekActiveTab(); cur != nil && cur.ServerID.Peek() == serverID {
			dirPath = cur.DirPath.Peek()
		}
	}
	if dirPath == "" {
		dirPath = ws.DefaultDirForServer(serverID)
	}

	tab := newTabState(ws, serverID, dirPath)
	tabs := append(append([]*TabState(nil), ws.Tabs.Peek()...), tab)
	ws.Tabs.Set(tabs)
	ws.ActiveTabID.Set(tab.ID)
	ws.SyncSliderFromTab(tab)

	if bookPath != "" {
		tab.OpenBook(bookPath)
	} else {
		tab.LoadDir(dirPath, false)
	}
	return tab
}

func (ws *WindowState) CloseTab(tabID int) {
	tabs := ws.Tabs.Peek()
	idx := -1
	for i, t := range tabs {
		if t.ID == tabID {
			idx = i
			t.SaveProgressNow()
			t.resetThumbLoader()
			break
		}
	}
	if idx == -1 {
		return
	}
	if len(tabs) == 1 {
		if ws.Win != nil {
			ws.Win.Close()
		}
		return
	}

	nextTabs := make([]*TabState, 0, len(tabs)-1)
	nextTabs = append(nextTabs, tabs[:idx]...)
	nextTabs = append(nextTabs, tabs[idx+1:]...)
	ws.Tabs.Set(nextTabs)

	if ws.ActiveTabID.Peek() == tabID {
		newIdx := idx
		if newIdx >= len(nextTabs) {
			newIdx = len(nextTabs) - 1
		}
		ws.SelectTab(nextTabs[newIdx].ID)
	}
}

func (ws *WindowState) SelectTab(tabID int) {
	ws.ActiveTabID.Set(tabID)
	if t := ws.PeekActiveTab(); t != nil {
		ws.SyncSliderFromTab(t)
		// If view mode changed while this tab was inactive, ensure SecondaryMedia matches.
		if t.Book.Peek() != nil {
			mode := ws.App.Prefs.Peek().ViewMode
			if mode == "double" && t.SecondaryMedia.Peek() == nil && t.CurrentPage.Peek()+1 < t.TotalPages.Peek() {
				t.GoToPage(t.CurrentPage.Peek())
			} else if mode != "double" && t.SecondaryMedia.Peek() != nil {
				t.SecondaryMedia.Set(nil)
			}
		}
	}
}

func (ws *WindowState) SelectTabByIndex(index int) {
	tabs := ws.Tabs.Peek()
	if index >= 0 && index < len(tabs) {
		ws.SelectTab(tabs[index].ID)
	}
}

func (ws *WindowState) CycleTab(delta int) {
	tabs := ws.Tabs.Peek()
	if len(tabs) <= 1 {
		return
	}
	curID := ws.ActiveTabID.Peek()
	for i, t := range tabs {
		if t.ID == curID {
			next := (i + delta + len(tabs)) % len(tabs)
			ws.SelectTab(tabs[next].ID)
			return
		}
	}
}

func (ws *WindowState) ToggleSidebar() {
	open := !ws.SidebarOpen.Peek()
	ws.SidebarOpen.Set(open)
	ws.App.UpdatePrefs(func(p *model.UserPrefs) {
		p.SidebarPinned = open
	})
}

func (ws *WindowState) SyncSliderFromTab(t *TabState) {
	if t == nil || ws.ActiveTabID.Peek() != t.ID {
		return
	}
	total := t.TotalPages.Peek()
	cur := t.CurrentPage.Peek()
	val := float64(cur)
	if ws.App.Prefs.Peek().MangaRTL && total > 1 {
		val = float64(total - 1 - cur)
	}
	ws.syncingSlider = true
	ws.SliderValue.Set(val)
	ws.syncingSlider = false
}

func (ws *WindowState) OnSliderChanged() {
	if ws.syncingSlider {
		return
	}
	t := ws.PeekActiveTab()
	if t == nil {
		return
	}
	total := t.TotalPages.Peek()
	if total <= 1 {
		return
	}
	v := int(ws.SliderValue.Peek() + 0.5)
	if ws.App.Prefs.Peek().MangaRTL {
		v = (total - 1) - v
	}
	if v != t.CurrentPage.Peek() {
		t.GoToPage(v)
	}
}

func (ws *WindowState) SaveAllTabsProgress() {
	for _, t := range ws.Tabs.Peek() {
		t.SaveProgressNow()
	}
}
