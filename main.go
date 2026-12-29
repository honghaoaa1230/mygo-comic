package main

import (
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygo-comic/internal/appview"
	"mygo-comic/internal/service"
)

func resolveDataDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "mygo-comic")
	}
	return filepath.Join(os.TempDir(), "mygo-comic-data")
}

func main() {
	svc, err := service.New(resolveDataDir())
	if err != nil {
		log.Fatalf("failed to initialize comic service: %v", err)
	}
	defer svc.Close()

	ctrl := appview.NewAppController(svc)
	defer ctrl.Close()

	var (
		winMu       sync.Mutex
		winStates   = make(map[int]*appview.WindowState)
		winCounter  int
		appReady    bool
		pendingOpen []string
	)

	var openWindow func(serverID, dirPath, bookPath string) *appview.WindowState
	openWindow = func(serverID, dirPath, bookPath string) *appview.WindowState {
		ws := appview.NewWindowState(ctrl, serverID, dirPath, bookPath)

		winMu.Lock()
		winCounter++
		stateKey := ""
		if winCounter == 1 {
			stateKey = "main"
		}
		winMu.Unlock()

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:          "mygo-comic",
			Width:          1340,
			Height:         860,
			MinWidth:       740,
			MinHeight:      480,
			TitleBarStyle:  mygo.TitleBarHiddenInset,
			TitleBarHeight: 46,
			StateKey:       stateKey,
			Content:        ui.View(ws.View),
		})
		ws.Win = win

		winMu.Lock()
		winStates[win.ID()] = ws
		winMu.Unlock()

		win.OnClose(func(_ *mygo.CloseEvent) {
			ws.SaveAllTabsProgress()
			winMu.Lock()
			delete(winStates, win.ID())
			winMu.Unlock()
		})
		return ws
	}

	ctrl.OpenWindowFn = func(serverID, dirPath, bookPath string) {
		openWindow(serverID, dirPath, bookPath)
	}

	activeWS := func(win *mygo.Window) *appview.WindowState {
		if win == nil {
			win = mygo.FocusedWindow()
		}
		if win != nil {
			winMu.Lock()
			ws := winStates[win.ID()]
			winMu.Unlock()
			if ws != nil {
				return ws
			}
		}
		winMu.Lock()
		defer winMu.Unlock()
		for _, ws := range winStates {
			return ws
		}
		return nil
	}

	openLocalFromOS := func(filePath string) {
		if filePath == "" {
			return
		}
		if ws := activeWS(nil); ws != nil {
			ws.Post(func() {
				ws.OpenLocalPathInNewTab(filePath)
				if ws.Win != nil {
					ws.Win.Focus()
				}
			})
			return
		}
		ws := openWindow("local", "", "")
		ws.Post(func() {
			ws.OpenLocalPath(filePath)
		})
	}

	// Register OnOpenFile BEFORE App.Run so cold launches from Finder "Open With" are captured.
	mygo.App.OnOpenFile(func(filePath string) {
		winMu.Lock()
		ready := appReady
		if !ready {
			pendingOpen = append(pendingOpen, filePath)
		}
		winMu.Unlock()
		if ready {
			openLocalFromOS(filePath)
		}
	})

	mygo.App.WhenReady(func() {
		ctrl.ApplyTheme(ctrl.Prefs.Peek().ThemeMode)

		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{
				Label: "mygo-comic",
				Submenu: []*mygo.MenuItem{
					{
						Label:       "设置…",
						Accelerator: "CmdOrCtrl+,",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								ws.SettingsOpen.Set(true)
							}
						},
					},
					mygo.Separator(),
					{Role: mygo.RoleQuit},
				},
			},
			{
				Label: "文件",
				Submenu: []*mygo.MenuItem{
					{
						Label:       "打开本地文件夹…",
						Accelerator: "CmdOrCtrl+O",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								ws.OpenLocalFolderDialog()
							}
						},
					},
					{
						Label:       "打开本地漫画文件…",
						Accelerator: "CmdOrCtrl+Shift+O",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								ws.OpenLocalFileDialog()
							}
						},
					},
					mygo.Separator(),
					{
						Label:       "新建窗口",
						Accelerator: "CmdOrCtrl+N",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							sid, dir := "", ""
							if ws := activeWS(win); ws != nil {
								if t := ws.PeekActiveTab(); t != nil {
									sid = t.ServerID.Peek()
									dir = t.DirPath.Peek()
								}
							}
							openWindow(sid, dir, "")
						},
					},
					{
						Label:       "新建标签页",
						Accelerator: "CmdOrCtrl+T",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								ws.NewTab("", "", "")
							}
						},
					},
					{
						Label:       "关闭标签页",
						Accelerator: "CmdOrCtrl+W",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								if t := ws.PeekActiveTab(); t != nil {
									ws.CloseTab(t.ID)
								}
							}
						},
					},
				},
			},
			{
				Label: "编辑",
				Submenu: []*mygo.MenuItem{
					{Role: mygo.RoleUndo},
					{Role: mygo.RoleRedo},
					mygo.Separator(),
					{Role: mygo.RoleCut},
					{Role: mygo.RoleCopy},
					{Role: mygo.RolePaste},
					{Role: mygo.RoleSelectAll},
				},
			},
			{
				Label: "视图",
				Submenu: []*mygo.MenuItem{
					{
						Label: "切换侧边栏 (B)",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								ws.ToggleSidebar()
							}
						},
					},
					mygo.Separator(),
					{
						Label: "上一章 (↑)",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								if t := ws.PeekActiveTab(); t != nil {
									t.PrevChapter()
								}
							}
						},
					},
					{
						Label: "下一章 (↓)",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if ws := activeWS(win); ws != nil {
								if t := ws.PeekActiveTab(); t != nil {
									t.NextChapter()
								}
							}
						},
					},
				},
			},
			{
				Label: "窗口",
				Submenu: []*mygo.MenuItem{
					{Role: mygo.RoleMinimize},
					{Role: mygo.RoleClose},
				},
			},
		}))

		winMu.Lock()
		appReady = true
		queued := append([]string(nil), pendingOpen...)
		pendingOpen = nil
		winMu.Unlock()

		for _, arg := range os.Args[1:] {
			if arg != "" && arg[0] != '-' {
				if _, err := os.Stat(arg); err == nil {
					queued = append(queued, arg)
				}
			}
		}

		if len(queued) > 0 {
			ws := openWindow("local", "", "")
			ws.Post(func() {
				ws.OpenLocalPath(queued[0])
				for _, p := range queued[1:] {
					ws.OpenLocalPathInNewTab(p)
				}
			})
			return
		}

		openWindow("", "", "")
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
