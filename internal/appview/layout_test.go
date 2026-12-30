package appview

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mygo-comic/internal/decode"
	"mygo-comic/internal/model"
	"mygo-comic/internal/service"

	lru "github.com/hashicorp/golang-lru/v2"
)

func newTestWindowState(t *testing.T) *WindowState {
	t.Helper()
	svc, err := service.New(t.TempDir())
	if err != nil {
		t.Fatalf("service.New: %v", err)
	}
	t.Cleanup(func() {
		time.Sleep(50 * time.Millisecond)
		svc.Close()
	})

	mCache, _ := lru.New[string, *decode.PageMedia](maxDecodedMedia)
	tCache, _ := lru.New[string, thumbCacheEntry](maxDecodedThumb)
	pdfCache, _ := lru.New[string, *decode.PDFDocument](maxOpenPDFs)
	prefs := svc.GetPrefs()
	ctrl := &AppController{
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
	t.Cleanup(ctrl.Close)

	ws := NewWindowState(ctrl, "", "/", "")
	ws.SidebarOpen.Set(true)
	return ws
}

func TestDockedSidebarAndScrolling(t *testing.T) {
	ws := newTestWindowState(t)
	tab := ws.PeekActiveTab()

	tt := ui.NewTester(ws.View, 1200, 800)
	tt.Frame()

	// Cancel any initial async LoadDir from NewTab and inject 60 test entries.
	tab.dirGen.Add(1)
	tab.DirLoading.Set(false)
	tab.DirError.Set("")
	entries := make([]model.Entry, 60)
	for i := range entries {
		entries[i] = model.Entry{
			Name:        fmt.Sprintf("Chapter %03d", i+1),
			Path:        fmt.Sprintf("/manga/ch-%03d", i+1),
			Kind:        model.KindDir,
			HasProgress: true,
			LastPage:    4,
			TotalPages:  20,
		}
	}
	tab.ParentProg.Set(&model.ParentProgress{
		ServerID:     tab.ServerID.Peek(),
		ParentPath:   "/manga",
		LastBookPath: "/manga/ch-001",
		LastTitle:    "Chapter 001",
		LastPage:     4,
		TotalPages:   20,
	})
	tab.Entries.Set(entries)
	tt.Frame()

	// Ensure neither "继续阅读" nor per-folder reading history badges appear in the sidebar.
	for _, txt := range tt.Texts() {
		if txt == "5/20" || (len(txt) >= 12 && txt[:12] == "继续阅读") {
			t.Fatalf("unexpected reading history/continue pill in sidebar: %q", txt)
		}
	}

	// 1. Sidebar is docked on the left (non-popup), separated by a split divider at x=268.
	divRect, ok := tt.Find("侧栏宽度")
	if !ok {
		t.Fatalf("expected split divider '侧栏宽度' to exist")
	}
	if divRect.X < 260 || divRect.X > 275 {
		t.Fatalf("unexpected docked sidebar divider X=%v (want ~268)", divRect.X)
	}

	listRect, ok := tt.Find("目录列表")
	if !ok {
		t.Fatalf("expected sidebar scroll list '目录列表' to exist")
	}
	if listRect.X >= divRect.X || listRect.X+listRect.W > divRect.X+2 {
		t.Fatalf("sidebar list %+v should stay inside left pane before divider X=%v", listRect, divRect.X)
	}
	// ScrollView should extend flush to the sidebar's right edge (near divider) so the scrollbar hugs the right border.
	if divRect.X-(listRect.X+listRect.W) > 2 {
		t.Fatalf("sidebar scroll list right edge %v should be flush against divider X=%v", listRect.X+listRect.W, divRect.X)
	}
	if listRect.H <= 100 || listRect.H >= 750 {
		t.Fatalf("sidebar list height %v should be bounded inside window (800px)", listRect.H)
	}

	// 1b. Clickable breadcrumb segments navigate directly to ancestor folders.
	tab.DirPath.Set("/ssd/animate/manga/Ann")
	tt.Frame()
	for _, seg := range []string{"根目录", "ssd", "animate", "manga", "Ann"} {
		if _, ok := tt.Find(seg); !ok {
			t.Fatalf("expected clickable breadcrumb segment %q in sidebar", seg)
		}
	}

	// 2. Sidebar directory list actually scrolls when receiving wheel events.
	firstBefore, ok := tt.Find("Chapter 001")
	if !ok {
		t.Logf("listRect=%+v, texts=%v", listRect, tt.Texts())
		t.Fatalf("expected Chapter 001 in sidebar")
	}
	scrollCenter := ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}
	tt.Scroll(scrollCenter, 0, 240)
	tt.Frame()

	firstAfter, ok := tt.Find("Chapter 001")
	if !ok {
		t.Fatalf("expected Chapter 001 to remain in tree after scroll")
	}
	if firstAfter.Y >= firstBefore.Y-50 {
		t.Fatalf("sidebar did not scroll! Chapter 001 Y before=%v, after=%v", firstBefore.Y, firstAfter.Y)
	}

	// 2b. Selecting a folder far down the list automatically scrolls it into view in the sidebar.
	tab.Book.Set(&model.BookResponse{
		ServerID:   tab.ServerID.Peek(),
		BookPath:   "/manga/ch-050",
		ParentPath: "/manga",
		Title:      "Chapter 050",
		BookKind:   model.KindDir,
		TotalPages: 10,
	})
	tt.Frame()
	tt.Frame()
	ch50Rect, ok := tt.Find("Chapter 050")
	if !ok {
		t.Fatalf("expected Chapter 050 in sidebar")
	}
	if ch50Rect.Y < listRect.Y-2 || ch50Rect.Y+ch50Rect.H > listRect.Y+listRect.H+2 {
		t.Fatalf("selected Chapter 050 %+v was not scrolled into sidebar viewport %+v", ch50Rect, listRect)
	}

	// 3. Pinned folders list also scrolls cleanly.
	pinned := make([]model.PinnedFolder, 40)
	for i := range pinned {
		pinned[i] = model.PinnedFolder{
			ServerID: "s1",
			Path:     fmt.Sprintf("/pinned/folder-%02d", i+1),
			Name:     fmt.Sprintf("Pinned %02d", i+1),
		}
	}
	ws.App.Pinned.Set(pinned)
	ws.SidebarMode.Set(1)
	tt.Frame()

	pinListRect, ok := tt.Find("固定文件夹列表")
	if !ok {
		t.Fatalf("expected pinned scroll list '固定文件夹列表' to exist")
	}
	pinBefore, ok := tt.Find("Pinned 01")
	if !ok {
		t.Fatalf("expected Pinned 01 in pinned sidebar")
	}
	tt.Scroll(ui.Point{X: pinListRect.X + pinListRect.W/2, Y: pinListRect.Y + pinListRect.H/2}, 0, 200)
	tt.Frame()
	pinAfter, ok := tt.Find("Pinned 01")
	if !ok {
		t.Fatalf("expected Pinned 01 to remain in tree after scroll")
	}
	if pinAfter.Y >= pinBefore.Y-50 {
		t.Fatalf("pinned sidebar did not scroll! Pinned 01 Y before=%v, after=%v", pinBefore.Y, pinAfter.Y)
	}

	// 4. Toggling sidebar with B collapses the docked pane completely.
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if ws.SidebarOpen.Peek() {
		t.Fatalf("expected KeyB to close sidebar")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("unexpected static effects: %v", st)
	}
}

func TestSlimBottomProgressBar(t *testing.T) {
	ws := newTestWindowState(t)
	tab := ws.PeekActiveTab()

	tt := ui.NewTester(ws.View, 1200, 800)
	tt.Frame()

	// Hidden when no book is open.
	if _, ok := tt.Find("阅读进度"); ok {
		t.Fatalf("bottom progress slider should be hidden when no book is open")
	}

	// Open a mock 20-page book.
	tab.Book.Set(&model.BookResponse{
		ServerID:   "s1",
		BookPath:   "/manga/vol1.cbz",
		Title:      "Volume 1",
		BookKind:   model.KindArchive,
		TotalPages: 20,
	})
	tab.TotalPages.Set(20)
	tab.CurrentPage.Set(0)
	ws.SyncSliderFromTab(tab)
	tt.Frame()

	sliderRect, ok := tt.Find("阅读进度")
	if !ok {
		t.Fatalf("expected slim bottom progress slider '阅读进度' when book is open")
	}
	if sliderRect.H > 22 {
		t.Fatalf("bottom progress slider is too thick: H=%v (want <= 22)", sliderRect.H)
	}
	// Placed cleanly in the right reader pane, right at the bottom edge of the 800px window.
	if sliderRect.X < 268 {
		t.Fatalf("bottom progress slider overlaps sidebar: X=%v (want >= 268)", sliderRect.X)
	}
	if sliderRect.Y < 770 {
		t.Fatalf("bottom progress slider not tucked at bottom edge: Y=%v (window H=800)", sliderRect.Y)
	}

	// Clicking middle of slider jumps to roughly middle page.
	mid := ui.Point{X: sliderRect.X + sliderRect.W*0.5, Y: sliderRect.Y + sliderRect.H/2}
	tt.ClickAt(mid)
	tt.Frame()
	if cur := tab.CurrentPage.Peek(); cur < 7 || cur > 12 {
		t.Fatalf("expected clicking middle of progress bar to jump near middle page, got page=%d", cur)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("unexpected static effects: %v", st)
	}
}

func TestLocalFolderAndAnimatedCanvasPlayback(t *testing.T) {
	ws := newTestWindowState(t)
	tt := ui.NewTester(ws.View, 1200, 800)
	tt.Frame()

	// Create a local library folder with 2 chapter subdirectories.
	localRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localRoot, "Vol 01"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(localRoot, "Vol 02"), 0o755); err != nil {
		t.Fatal(err)
	}

	initialTabs := len(ws.Tabs.Peek())
	ws.OpenLocalPathInNewTab(localRoot)
	if gotTabs := len(ws.Tabs.Peek()); gotTabs != initialTabs+1 {
		t.Fatalf("expected OpenLocalPathInNewTab to open a new tab: before=%d after=%d", initialTabs, gotTabs)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if _, ok := tt.Find("Vol 01"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, ok := tt.Find("Vol 01"); !ok {
		t.Fatalf("expected local folder entry 'Vol 01' in sidebar, texts=%v", tt.Texts())
	}
	tab := ws.PeekActiveTab()
	if tab.ServerID.Peek() != model.LocalServerID {
		t.Fatalf("expected active tab ServerID=%q, got %q", model.LocalServerID, tab.ServerID.Peek())
	}

	// Render a 2-frame animated PageMedia in the reader canvas and advance frames.
	img0 := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img1 := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img0.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
			img1.SetRGBA(x, y, color.RGBA{G: 255, A: 255})
		}
	}
	anim := decode.NewAnimatedMedia(
		[]*ui.Bitmap{ui.NewBitmap(img0), ui.NewBitmap(img1)},
		[]time.Duration{80 * time.Millisecond, 120 * time.Millisecond},
	)
	tab.Book.Set(&model.BookResponse{
		ServerID:   model.LocalServerID,
		BookPath:   "/local/anim.gif",
		Title:      "anim.gif",
		BookKind:   model.KindDir,
		TotalPages: 1,
	})
	tab.TotalPages.Set(1)
	tab.PrimaryMedia.Set(anim)
	tt.Frame()

	if _, ok := tt.Find("动图页面"); !ok {
		t.Fatalf("expected animated canvas element '动图页面'")
	}
	tt.Advance(100 * time.Millisecond)
	tt.Advance(140 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("unexpected static effects: %v", st)
	}
}

func TestTopRightReadingToolbarControls(t *testing.T) {
	ws := newTestWindowState(t)
	tab := ws.PeekActiveTab()
	tt := ui.NewTester(ws.View, 1200, 800)
	tt.Frame()

	// Reading mode cycles single -> double -> scroll -> single
	if err := tt.Click("切换阅读模式"); err != nil {
		t.Fatalf("click reading mode: %v", err)
	}
	tt.Frame()
	if got := ws.App.Prefs.Peek().ViewMode; got != "double" {
		t.Fatalf("expected ViewMode=double, got %q", got)
	}
	if err := tt.Click("切换阅读模式"); err != nil {
		t.Fatalf("click reading mode 2: %v", err)
	}
	tt.Frame()
	if got := ws.App.Prefs.Peek().ViewMode; got != "scroll" {
		t.Fatalf("expected ViewMode=scroll, got %q", got)
	}

	// RTL toggle
	wasRTL := ws.App.Prefs.Peek().MangaRTL
	if err := tt.Click("切换日漫方向"); err != nil {
		t.Fatalf("click RTL: %v", err)
	}
	tt.Frame()
	if ws.App.Prefs.Peek().MangaRTL == wasRTL {
		t.Fatalf("expected MangaRTL to toggle")
	}

	// Fit mode cycles contain -> width -> height -> original
	if err := tt.Click("切换画面适应"); err != nil {
		t.Fatalf("click fit mode: %v", err)
	}
	tt.Frame()
	if got := ws.App.Prefs.Peek().FitMode; got != "width" {
		t.Fatalf("expected FitMode=width, got %q", got)
	}

	// Zoom + / rotate 90° / reset
	if err := tt.Click("放大"); err != nil {
		t.Fatalf("click zoom in: %v", err)
	}
	if err := tt.Click("旋转 90°"); err != nil {
		t.Fatalf("click rotate: %v", err)
	}
	tt.Frame()
	if tab.Zoom.Peek() <= 1.01 || tab.Rotation.Peek() != 90 {
		t.Fatalf("expected zoom>1 and rotation=90, got zoom=%v rot=%d", tab.Zoom.Peek(), tab.Rotation.Peek())
	}
	if err := tt.Click("重置缩放与旋转"); err != nil {
		t.Fatalf("click reset: %v", err)
	}
	tt.Frame()
	if tab.Zoom.Peek() != 1.0 || tab.Rotation.Peek() != 0 {
		t.Fatalf("expected reset zoom=1 rot=0, got zoom=%v rot=%d", tab.Zoom.Peek(), tab.Rotation.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("unexpected static effects: %v", st)
	}
}

func TestDoublePageSpreadLayout(t *testing.T) {
	ws := newTestWindowState(t)
	tab := ws.PeekActiveTab()
	ws.App.Prefs.Set(func() model.UserPrefs {
		p := ws.App.Prefs.Peek()
		p.ViewMode = "double"
		p.FitMode = "contain"
		return p
	}())

	// Create two large portrait bitmaps (1200x1800, larger than the 900x730 reader canvas)
	img1 := image.NewRGBA(image.Rect(0, 0, 1200, 1800))
	img2 := image.NewRGBA(image.Rect(0, 0, 1200, 1800))
	m1 := decode.NewStaticMedia(ui.NewBitmap(img1))
	m2 := decode.NewStaticMedia(ui.NewBitmap(img2))

	tab.Book.Set(&model.BookResponse{
		ServerID:   model.LocalServerID,
		BookPath:   "/local/book",
		Title:      "Book",
		BookKind:   model.KindDir,
		TotalPages: 4,
	})
	tab.TotalPages.Set(4)
	tab.PrimaryMedia.Set(m1)
	tab.SecondaryMedia.Set(m2)

	tt := ui.NewTester(ws.View, 1200, 800)
	for _, fit := range []string{"contain", "width", "height", "original"} {
		p := ws.App.Prefs.Peek()
		p.FitMode = fit
		ws.App.Prefs.Set(p)
		tt.Frame()
		rL, okL := tt.Find("双页左页")
		rR, okR := tt.Find("双页右页")
		t.Logf("double fit=%-8s left=(%v,%+v) right=(%v,%+v)", fit, okL, rL, okR, rR)
		if !okL || !okR {
			t.Fatalf("fit=%s: expected both spread halves to exist", fit)
		}
		if rL.X+rL.W > rR.X+0.5 {
			t.Fatalf("fit=%s: spread halves overlap! left=%+v right=%+v", fit, rL, rR)
		}
		switch fit {
		case "contain":
			if rL.W < 300 || rR.W < 300 || rR.X+rR.W > 1200 {
				t.Fatalf("contain double bounds invalid: left=%+v right=%+v", rL, rR)
			}
		case "width":
			// Combined width fits viewport; height proportional to halfW / (1200/1800)
			if rL.W < 300 || rR.X+rR.W > 1200 || rL.H < 600 {
				t.Fatalf("width double bounds invalid: left=%+v right=%+v", rL, rR)
			}
		case "height":
			// Each half fills viewport height (~716) with proportional width (~477.33)
			if rL.H < 700 || rL.W < 450 || rR.H < 700 {
				t.Fatalf("height double bounds invalid: left=%+v right=%+v", rL, rR)
			}
		case "original":
			// Exact 1:1 native pixel size 1200x1800 inside 2D scrollable container
			if rL.W != 1200 || rL.H != 1800 || rR.W != 1200 || rR.H != 1800 {
				t.Fatalf("original double expected 1200x1800, got left=%+v right=%+v", rL, rR)
			}
		}
	}

	// Verify single-page FitMode across all 4 modes + scrolling in width/original without flipping page.
	p := ws.App.Prefs.Peek()
	p.ViewMode = "single"
	ws.App.Prefs.Set(p)
	tab.SecondaryMedia.Set(nil)

	for _, fit := range []string{"contain", "width", "height", "original"} {
		p := ws.App.Prefs.Peek()
		p.FitMode = fit
		ws.App.Prefs.Set(p)
		tt.Frame()
		r, ok := tt.Find("单页页面")
		t.Logf("single fit=%-8s rect=(%v,%+v)", fit, ok, r)
		if !ok {
			t.Fatalf("single fit=%s: expected 单页页面", fit)
		}
		switch fit {
		case "width":
			// 1200x1800 scaled to ~899px wide -> ~1348px tall, scrollable vertically!
			if r.W < 850 || r.H < 1200 {
				t.Fatalf("single width expected full-width tall page, got %+v", r)
			}
			scRect, _ := tt.Find("画面滚动区")
			beforeY := r.Y
			tt.Scroll(ui.Point{X: scRect.X + scRect.W/2, Y: scRect.Y + scRect.H/2}, 0, 200)
			tt.Frame()
			afterR, _ := tt.Find("单页页面")
			if afterR.Y >= beforeY-50 {
				t.Fatalf("single width did not scroll vertically: beforeY=%v afterY=%v", beforeY, afterR.Y)
			}
			if tab.CurrentPage.Peek() != 0 {
				t.Fatalf("scrolling in fit=width must not flip page! got page=%d", tab.CurrentPage.Peek())
			}
		case "height":
			if r.H < 700 || r.W < 450 {
				t.Fatalf("single height expected full-height page, got %+v", r)
			}
		case "original":
			if r.W != 1200 || r.H != 1800 {
				t.Fatalf("single original expected 1200x1800, got %+v", r)
			}
		}
	}

	// Restore double mode to check bottom counter
	p = ws.App.Prefs.Peek()
	p.ViewMode = "double"
	p.FitMode = "contain"
	ws.App.Prefs.Set(p)
	tab.SecondaryMedia.Set(m2)
	tt.Frame()
	if _, ok := tt.Find("1-2/4"); !ok {
		t.Fatalf("expected double-page bottom counter '1-2/4', texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("unexpected static effects: %v", st)
	}
}

func writeTestPNG(t *testing.T, path string, col color.RGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func waitForBookTitle(t *testing.T, tt *ui.Tester, tab *TabState, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if b := tab.Book.Peek(); b != nil && b.Title == want && !tab.BookLoading.Peek() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	got := "<nil>"
	if b := tab.Book.Peek(); b != nil {
		got = b.Title
	}
	t.Fatalf("timed out waiting for book %q, current=%q (loading=%v, err=%q)", want, got, tab.BookLoading.Peek(), tab.BookError.Peek())
}

func TestArrowKeysSwitchChapterAfterSliderAndReading(t *testing.T) {
	ws := newTestWindowState(t)
	tt := ui.NewTester(ws.View, 1200, 800)
	tt.Frame()

	root := t.TempDir()
	ch1 := filepath.Join(root, "Chapter 01")
	ch2 := filepath.Join(root, "Chapter 02")
	for i := 1; i <= 5; i++ {
		writeTestPNG(t, filepath.Join(ch1, fmt.Sprintf("%02d.png", i)), color.RGBA{R: 200, A: 255})
		writeTestPNG(t, filepath.Join(ch2, fmt.Sprintf("%02d.png", i)), color.RGBA{B: 200, A: 255})
	}

	ws.OpenLocalPath(root)
	tab := ws.PeekActiveTab()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if _, ok := tt.Find("Chapter 01"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Click Chapter 01 in sidebar to open it.
	if err := tt.Click("Chapter 01"); err != nil {
		t.Fatalf("click Chapter 01: %v", err)
	}
	waitForBookTitle(t, tt, tab, "Chapter 01")

	// Space immediately after clicking sidebar entry advances page instead of re-clicking the sidebar button.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if got := tab.CurrentPage.Peek(); got != 1 {
		t.Fatalf("expected Space after opening comic to advance to page 1, got %d", got)
	}

	// Click bottom progress bar to seek to a middle page, then press Down arrow:
	// must switch to Chapter 02 instead of stepping pages inside Chapter 01.
	sliderRect, ok := tt.Find("阅读进度")
	if !ok {
		t.Fatalf("expected bottom progress slider '阅读进度'")
	}
	tt.ClickAt(ui.Point{X: sliderRect.X + sliderRect.W*0.5, Y: sliderRect.Y + sliderRect.H/2})
	tt.Frame()
	if cur := tab.CurrentPage.Peek(); cur < 1 || cur > 3 {
		t.Fatalf("expected slider click to seek near middle page, got %d", cur)
	}

	tt.Key(0, ui.KeyDown)
	waitForBookTitle(t, tt, tab, "Chapter 02")

	// Even when the progress slider explicitly holds keyboard focus (e.g. via Tab),
	// Up/Down must switch folders rather than stepping pages.
	if err := tt.Focus("阅读进度"); err != nil {
		t.Fatalf("focus slider: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyUp)
	waitForBookTitle(t, tt, tab, "Chapter 01")

	if err := tt.Focus("阅读进度"); err != nil {
		t.Fatalf("focus slider 2: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	waitForBookTitle(t, tt, tab, "Chapter 02")

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("unexpected untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Errorf("unexpected static effects: %v", st)
	}
}

