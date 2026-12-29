package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"mygo-comic/internal/model"
)

func TestNewStoreDefaultSeed(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, stateFileName)); err != nil {
		t.Fatalf("expected state.json to exist: %v", err)
	}

	servers := st.ListServers()
	if len(servers) != 0 {
		t.Fatalf("expected 0 seeded servers by default, got %d", len(servers))
	}

	prefs := st.GetPrefs()
	wantPrefs := model.DefaultPrefs()
	wantPrefs.ActiveServerID = model.LocalServerID
	if prefs != wantPrefs {
		t.Fatalf("unexpected default prefs: got %+v, want %+v", prefs, wantPrefs)
	}
}

func TestSaveAndDeleteServerNormalization(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	// webdav:// -> http://, trailing slashes trimmed, RootPath cleaned, generated ID.
	s1, err := st.SaveServer(model.ServerConfig{
		Name:     "  NAS1  ",
		BaseURL:  "webdav://10.0.0.2:8080///",
		RootPath: "comics//manga/",
		Username: "u1",
		Password: "p1",
	})
	if err != nil {
		t.Fatalf("SaveServer s1 failed: %v", err)
	}
	if s1.ID == "" {
		t.Fatal("expected generated ID to be non-empty")
	}
	if s1.Name != "NAS1" {
		t.Fatalf("expected trimmed name 'NAS1', got %q", s1.Name)
	}
	if s1.BaseURL != "http://10.0.0.2:8080" {
		t.Fatalf("expected normalized BaseURL, got %q", s1.BaseURL)
	}
	if s1.RootPath != "/comics/manga" {
		t.Fatalf("expected cleaned RootPath '/comics/manga', got %q", s1.RootPath)
	}

	// webdavs:// -> https://, update existing by ID.
	s1Updated, err := st.SaveServer(model.ServerConfig{
		ID:       s1.ID,
		Name:     "NAS1-TLS",
		BaseURL:  "WebDAVS://nas.example.com/",
		RootPath: "",
		Username: "u1",
		Password: "p2",
	})
	if err != nil {
		t.Fatalf("SaveServer update failed: %v", err)
	}
	if s1Updated.BaseURL != "https://nas.example.com" || s1Updated.RootPath != "/" {
		t.Fatalf("unexpected updated server: %+v", s1Updated)
	}
	if len(st.ListServers()) != 1 {
		t.Fatalf("expected 1 server after update, got %d", len(st.ListServers()))
	}

	s2, err := st.SaveServer(model.ServerConfig{
		Name:     "NAS2",
		BaseURL:  "http://10.0.0.3:5244",
		RootPath: "/dav",
	})
	if err != nil {
		t.Fatalf("SaveServer s2 failed: %v", err)
	}
	prefs := st.GetPrefs()
	prefs.ActiveServerID = s1.ID
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("SavePrefs failed: %v", err)
	}

	// Deleting active server updates ActiveServerID to remaining server.
	if err := st.DeleteServer(s1.ID); err != nil {
		t.Fatalf("DeleteServer failed: %v", err)
	}
	if _, ok := st.GetServer(s1.ID); ok {
		t.Fatalf("expected %s to be deleted", s1.ID)
	}
	if st.GetPrefs().ActiveServerID != s2.ID {
		t.Fatalf("expected ActiveServerID fallback to %q, got %q", s2.ID, st.GetPrefs().ActiveServerID)
	}

	// Deleting non-existent server is a no-op.
	if err := st.DeleteServer("does-not-exist"); err != nil {
		t.Fatalf("DeleteServer non-existent failed: %v", err)
	}
}

func TestSaveProgressChapterParentAndHistory(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	// Save chapter a1 under /A
	err = st.SaveProgress(model.ProgressRecord{
		ServerID:   "pc-alist",
		BookPath:   "/A/a1/",
		Title:      "a1",
		BookKind:   model.KindDir,
		Page:       5,
		TotalPages: 20,
		UpdatedAt:  1000,
	})
	if err != nil {
		t.Fatalf("SaveProgress a1 failed: %v", err)
	}

	// Save chapter a2 under /A (ParentPath auto-computed)
	err = st.SaveProgress(model.ProgressRecord{
		ServerID:   "pc-alist",
		BookPath:   "A/a2.cbz",
		Title:      "a2.cbz",
		BookKind:   model.KindArchive,
		Page:       12,
		TotalPages: 30,
		UpdatedAt:  2000,
	})
	if err != nil {
		t.Fatalf("SaveProgress a2 failed: %v", err)
	}

	// Re-open a1 later: should deduplicate in history and move to front, and update parent progress to a1.
	err = st.SaveProgress(model.ProgressRecord{
		ServerID:   "pc-alist",
		BookPath:   "/A/a1",
		Title:      "a1",
		BookKind:   model.KindDir,
		Page:       8,
		TotalPages: 20,
		UpdatedAt:  3000,
	})
	if err != nil {
		t.Fatalf("SaveProgress a1 update failed: %v", err)
	}

	p1, ok := st.GetProgress("pc-alist", "A/a1")
	if !ok || p1.Page != 8 || p1.ParentPath != "/A" {
		t.Fatalf("unexpected GetProgress a1: ok=%v, rec=%+v", ok, p1)
	}

	parent, ok := st.GetParentProgress("pc-alist", "/A")
	if !ok {
		t.Fatal("expected parent progress for /A")
	}
	if parent.LastBookPath != "/A/a1" || parent.LastTitle != "a1" || parent.LastPage != 8 || parent.TotalPages != 20 {
		t.Fatalf("unexpected parent progress: %+v", parent)
	}

	all := st.GetAllProgressForServer("pc-alist")
	if len(all) != 2 {
		t.Fatalf("expected 2 progress records for pc-alist, got %d", len(all))
	}
	if all["/A/a2.cbz"].Page != 12 {
		t.Fatalf("unexpected a2 record in GetAllProgressForServer: %+v", all["/A/a2.cbz"])
	}

	hist := st.GetHistory(0)
	if len(hist) != 2 {
		t.Fatalf("expected 2 deduplicated history items, got %d", len(hist))
	}
	if hist[0].BookPath != "/A/a1" || hist[1].BookPath != "/A/a2.cbz" {
		t.Fatalf("unexpected history ordering: %+v", hist)
	}
	if limited := st.GetHistory(1); len(limited) != 1 || limited[0].BookPath != "/A/a1" {
		t.Fatalf("unexpected limited history: %+v", limited)
	}

	// Verify history cap at 100.
	for i := 0; i < 120; i++ {
		if err := st.SaveProgress(model.ProgressRecord{
			ServerID:   "pc-alist",
			BookPath:   fmt.Sprintf("/Cap/ch-%03d", i),
			Title:      fmt.Sprintf("ch-%03d", i),
			BookKind:   model.KindDir,
			Page:       1,
			TotalPages: 10,
		}); err != nil {
			t.Fatalf("SaveProgress %d failed: %v", i, err)
		}
	}
	hist = st.GetHistory(0)
	if len(hist) != maxHistory {
		t.Fatalf("expected history capped at %d, got %d", maxHistory, len(hist))
	}
	if hist[0].BookPath != "/Cap/ch-119" {
		t.Fatalf("expected newest item first, got %q", hist[0].BookPath)
	}
}

func TestPersistenceAcrossReload(t *testing.T) {
	dir := t.TempDir()
	st1, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore 1 failed: %v", err)
	}

	srv, err := st1.SaveServer(model.ServerConfig{
		ID:       "custom",
		Name:     "Custom",
		BaseURL:  "http://127.0.0.1:9000/",
		RootPath: "/books",
	})
	if err != nil {
		t.Fatalf("SaveServer failed: %v", err)
	}

	prefs := st1.GetPrefs()
	prefs.ViewMode = "double"
	prefs.MangaRTL = true
	prefs.ActiveServerID = srv.ID
	if err := st1.SavePrefs(prefs); err != nil {
		t.Fatalf("SavePrefs failed: %v", err)
	}

	if err := st1.SaveProgress(model.ProgressRecord{
		ServerID:   srv.ID,
		BookPath:   "/Series/Vol1",
		Title:      "Vol1",
		BookKind:   model.KindDir,
		Page:       15,
		TotalPages: 42,
		UpdatedAt:  5555,
	}); err != nil {
		t.Fatalf("SaveProgress failed: %v", err)
	}

	// Reload in a brand new Store instance.
	st2, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore 2 failed: %v", err)
	}

	gotSrv, ok := st2.GetServer("custom")
	if !ok || gotSrv.BaseURL != "http://127.0.0.1:9000" {
		t.Fatalf("reloaded server mismatch: ok=%v, got=%+v", ok, gotSrv)
	}
	if gotPrefs := st2.GetPrefs(); gotPrefs != prefs {
		t.Fatalf("reloaded prefs mismatch: got=%+v, want=%+v", gotPrefs, prefs)
	}
	gotProg, ok := st2.GetProgress("custom", "/Series/Vol1")
	if !ok || gotProg.Page != 15 || gotProg.UpdatedAt != 5555 {
		t.Fatalf("reloaded progress mismatch: ok=%v, got=%+v", ok, gotProg)
	}
	gotParent, ok := st2.GetParentProgress("custom", "/Series")
	if !ok || gotParent.LastBookPath != "/Series/Vol1" || gotParent.LastPage != 15 {
		t.Fatalf("reloaded parent progress mismatch: ok=%v, got=%+v", ok, gotParent)
	}
	if hist := st2.GetHistory(10); len(hist) != 1 || hist[0].BookPath != "/Series/Vol1" {
		t.Fatalf("reloaded history mismatch: %+v", hist)
	}
}

func TestStoreConcurrencyRace(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				if err := st.SaveProgress(model.ProgressRecord{
					ServerID:   "pc-alist",
					BookPath:   fmt.Sprintf("/Manga/Vol%d/Ch%d", worker, i),
					Title:      fmt.Sprintf("Ch%d", i),
					BookKind:   model.KindArchive,
					Page:       i,
					TotalPages: 25,
				}); err != nil {
					t.Errorf("SaveProgress error: %v", err)
				}
				_ = st.GetAllProgressForServer("pc-alist")
				_ = st.GetHistory(10)
				_, _ = st.GetParentProgress("pc-alist", fmt.Sprintf("/Manga/Vol%d", worker))
				_ = st.ListServers()
				_ = st.GetPrefs()
				_ = st.ListPinned("pc-alist")
				_ = st.IsPinned("pc-alist", "/Manga")
			}
		}(g)
	}
	wg.Wait()
}

func TestPinnedFoldersCRUDAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	if got := st.ListPinned(""); len(got) != 0 {
		t.Fatalf("expected initially 0 pinned folders, got %d", len(got))
	}

	// Pin with uncleaned path and empty name -> cleaned path and path.Base name, AddedAt set.
	list, err := st.PinFolder(model.PinnedFolder{
		ServerID: "pc-alist",
		Path:     "Manga//One Piece/",
	})
	if err != nil {
		t.Fatalf("PinFolder 1 failed: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 pinned folder, got %d", len(list))
	}
	if list[0].Path != "/Manga/One Piece" || list[0].Name != "One Piece" || list[0].AddedAt == 0 {
		t.Fatalf("unexpected pinned folder 1: %+v", list[0])
	}
	if !st.IsPinned("pc-alist", "/Manga/One Piece") || !st.IsPinned("pc-alist", "Manga/One Piece/") {
		t.Fatal("expected IsPinned to return true for normalized path")
	}
	if st.IsPinned("other-srv", "/Manga/One Piece") {
		t.Fatal("expected IsPinned to return false for different serverID")
	}

	// Pin same serverID|path again with custom name -> deduplicate (count remains 1).
	list, err = st.PinFolder(model.PinnedFolder{
		ServerID: "pc-alist",
		Path:     "/Manga/One Piece",
		Name:     "OP Custom",
		AddedAt:  4242,
	})
	if err != nil {
		t.Fatalf("PinFolder dedup failed: %v", err)
	}
	if len(list) != 1 || list[0].Name != "OP Custom" || list[0].AddedAt != 4242 {
		t.Fatalf("expected deduplicated update, got %+v", list)
	}

	// Pin a second folder on another server.
	_, err = st.PinFolder(model.PinnedFolder{
		ServerID: "nas-2",
		Path:     "/Comics/Batman",
		Name:     "Batman",
	})
	if err != nil {
		t.Fatalf("PinFolder 2 failed: %v", err)
	}

	if all := st.ListPinned(""); len(all) != 2 {
		t.Fatalf("expected 2 total pinned folders, got %d", len(all))
	}
	if s1List := st.ListPinned("pc-alist"); len(s1List) != 1 || s1List[0].ServerID != "pc-alist" {
		t.Fatalf("expected 1 pinned folder for pc-alist, got %+v", s1List)
	}
	if s2List := st.ListPinned("nas-2"); len(s2List) != 1 || s2List[0].Path != "/Comics/Batman" {
		t.Fatalf("expected 1 pinned folder for nas-2, got %+v", s2List)
	}

	// Reload store from disk and verify persistence.
	stReload, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore reload failed: %v", err)
	}
	if len(stReload.ListPinned("")) != 2 || !stReload.IsPinned("nas-2", "/Comics/Batman") {
		t.Fatalf("expected pinned folders to persist across reload, got %+v", stReload.ListPinned(""))
	}

	// Unpin first folder.
	list, err = stReload.UnpinFolder("pc-alist", "Manga/One Piece/")
	if err != nil {
		t.Fatalf("UnpinFolder failed: %v", err)
	}
	if len(list) != 1 || list[0].ServerID != "nas-2" {
		t.Fatalf("expected only nas-2 remaining after unpin, got %+v", list)
	}
	if stReload.IsPinned("pc-alist", "/Manga/One Piece") {
		t.Fatal("expected IsPinned to be false after unpin")
	}

	// Unpinning non-existent folder is a no-op.
	list, err = stReload.UnpinFolder("pc-alist", "/DoesNotExist")
	if err != nil || len(list) != 1 {
		t.Fatalf("expected no-op unpin to leave 1 item, err=%v list=%+v", err, list)
	}
}

func TestUserPrefsDefaultUpgradeOnLegacyState(t *testing.T) {
	dir := t.TempDir()
	// Simulate an older state.json missing themeMode, sortBy, sliderPinned, and pinnedFolders.
	legacyJSON := `{
  "servers": [
    {
      "id": "pc-alist",
      "name": "PC-Alist",
      "baseUrl": "http://192.168.1.50:5244",
      "rootPath": "/dav"
    }
  ],
  "prefs": {
    "viewMode": "double",
    "mangaRtl": true,
    "fitMode": "width",
    "sidebarPinned": false,
    "activeServerId": "pc-alist"
  }
}`
	if err := os.WriteFile(filepath.Join(dir, stateFileName), []byte(legacyJSON), 0o644); err != nil {
		t.Fatalf("write legacy state.json: %v", err)
	}

	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore on legacy state failed: %v", err)
	}

	prefs := st.GetPrefs()
	if prefs.ThemeMode != "system" {
		t.Fatalf("expected ThemeMode default 'system', got %q", prefs.ThemeMode)
	}
	if prefs.SortBy != "name" {
		t.Fatalf("expected SortBy default 'name', got %q", prefs.SortBy)
	}
	if !prefs.SliderPinned {
		t.Fatal("expected SliderPinned default true when missing in legacy state.json")
	}
	if prefs.ViewMode != "double" || !prefs.MangaRTL || prefs.FitMode != "width" || prefs.SidebarPinned {
		t.Fatalf("expected existing legacy prefs preserved, got %+v", prefs)
	}
	if pinned := st.ListPinned(""); pinned == nil || len(pinned) != 0 {
		t.Fatalf("expected empty non-nil pinned slice, got %#v", pinned)
	}

	// Explicitly saving SliderPinned=false must persist as false across reload.
	prefs.SliderPinned = false
	prefs.ThemeMode = "dark"
	prefs.SortBy = "mtime"
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("SavePrefs failed: %v", err)
	}

	st2, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore reload failed: %v", err)
	}
	got2 := st2.GetPrefs()
	if got2.SliderPinned {
		t.Fatal("expected explicitly saved SliderPinned=false to remain false after reload")
	}
	if got2.ThemeMode != "dark" || got2.SortBy != "mtime" {
		t.Fatalf("expected updated themeMode/sortBy persisted, got %+v", got2)
	}
}
