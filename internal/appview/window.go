package appview

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// View is the root native UI view of a WindowState.
func (ws *WindowState) View() {
	c := ui.Current()
	ws.SetUIContext(c)

	// Place toasts cleanly below the top bar so they never overlap reading controls.
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.Center), s.Margin(52, 0, 0, 0))
	})

	ws.registerShortcuts(c)

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		// Top multi-tab titlebar
		ws.renderTopBar()

		// Docked resizable left sidebar + main comic reader pane
		ui.Split(ws.SidebarWidth,
			func() {
				ws.renderSidebar()
			},
			func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.MinHeight(0),
					s.Overflow(s.Clip),
				).Children(func() {
					ws.renderCanvas()
					ws.renderBottomBar()
				})
			},
		).
			Limits(ui.SplitLimits{FirstMin: 210, FirstMax: 420, SecondMin: 360}).
			Reset(268).
			Collapsed(func() bool { return !ws.SidebarOpen.Get() }).
			Label("侧栏宽度").
			Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))

		// Settings dialog
		ws.renderSettingsDialog()
	})
}

func (ws *WindowState) handleReaderNavKey(key ui.Key) bool {
	t := ws.PeekActiveTab()
	if t == nil {
		return false
	}
	switch key {
	case ui.KeyUp:
		t.PrevChapter()
	case ui.KeyDown:
		t.NextChapter()
	case ui.KeyRight:
		if ws.App.Prefs.Peek().MangaRTL {
			t.PrevPage()
		} else {
			t.NextPage()
		}
	case ui.KeyLeft:
		if ws.App.Prefs.Peek().MangaRTL {
			t.NextPage()
		} else {
			t.PrevPage()
		}
	case ui.KeySpace, ui.KeyPageDown:
		t.NextPage()
	case ui.KeyPageUp, ui.KeyBackspace:
		t.PrevPage()
	case ui.KeyHome:
		t.GoToPage(0)
	case ui.KeyEnd:
		if total := t.TotalPages.Peek(); total > 0 {
			t.GoToPage(total - 1)
		}
	default:
		return false
	}
	return true
}

func (ws *WindowState) registerShortcuts(c *ui.Context) {
	guardText := func(fn func()) func() {
		return func() {
			if c.FocusTakesText() || ws.SettingsOpen.Peek() {
				return
			}
			fn()
		}
	}

	// Sidebar toggle: B
	ui.Shortcut(0, ui.KeyB, guardText(func() {
		ws.ToggleSidebar()
	}))

	// Chapter switching (Up / Down, never flipped by RTL) & page navigation
	for _, k := range []ui.Key{
		ui.KeyUp, ui.KeyDown,
		ui.KeyRight, ui.KeyLeft,
		ui.KeySpace, ui.KeyPageDown, ui.KeyPageUp, ui.KeyBackspace,
		ui.KeyHome, ui.KeyEnd,
	} {
		key := k
		ui.Shortcut(0, key, guardText(func() {
			ws.handleReaderNavKey(key)
		}))
	}

	// Local folder / comic open shortcuts
	ui.Shortcut(ui.Cmd, ui.KeyO, func() {
		ws.OpenLocalFolderDialog()
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyO, func() {
		ws.OpenLocalFileDialog()
	})

	// Multi-Tab & Multi-Window shortcuts
	ui.Shortcut(ui.Cmd, ui.KeyT, func() {
		ws.NewTab("", "", "")
	})
	ui.Shortcut(ui.Cmd, ui.KeyW, func() {
		if t := ws.PeekActiveTab(); t != nil {
			ws.CloseTab(t.ID)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if ws.App.OpenWindowFn != nil {
			sid, dir := "", ""
			if t := ws.PeekActiveTab(); t != nil {
				sid = t.ServerID.Peek()
				dir = t.DirPath.Peek()
			}
			ws.App.OpenWindowFn(sid, dir, "")
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		ws.SettingsOpen.Set(!ws.SettingsOpen.Peek())
	})
	ui.Shortcut(ui.Ctrl, ui.KeyTab, func() {
		ws.CycleTab(1)
	})
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, func() {
		ws.CycleTab(-1)
	})

	digitKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for i, k := range digitKeys {
		idx := i
		ui.Shortcut(ui.Cmd, k, func() {
			ws.SelectTabByIndex(idx)
		})
	}

	ui.Shortcut(0, ui.KeyEscape, func() {
		if ws.SettingsOpen.Peek() {
			ws.SettingsOpen.Set(false)
		}
	})
}
