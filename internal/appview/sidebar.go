package appview

import (
	"path"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mygo-comic/internal/model"
)

var (
	sidebarRootStyle = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.Background(s.Palette.Surface),
		s.Padding(10, 0, 10, 0),
		s.Gap(8),
		s.Overflow(s.Clip),
	)

	sidebarHeaderWrapStyle = s.Of(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Padding(0, 10),
		s.Gap(8),
	)

	sidebarBreadcrumbWrapStyle = s.Of(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Direction(s.Horizontal),
		s.Wrap(true),
		s.Align(s.Center),
		s.Gap(2),
		s.Padding(6, 7),
		s.Radius(10),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border.Alpha(0.6)),
	)

	sidebarCrumbBtnStyle = s.Of(
		s.Padding(3, 6),
		s.Radius(6),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)

	sidebarListInnerStyle = s.Of(
		s.Width(s.Fill),
		s.Padding(0, 14, 6, 10),
		s.Gap(3),
	)

	sidebarIconBtnStyle = s.Of(
		s.Width(28),
		s.Height(28),
		s.Radius(8),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.35), s.Cursor(s.CursorDefault)),
	)

	sidebarInlineBtnStyle = s.Of(
		s.Width(24),
		s.Height(24),
		s.Radius(6),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)

	sidebarEntryBtnStyle = s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.NoShrink(false),
		s.Justify(s.Start),
		s.Align(s.Center),
		s.Gap(10),
		s.Padding(5, 6),
		s.Radius(8),
		s.Cursor(s.CursorPointer),
	)

	sidebarRowWrapStyle = s.Of(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Align(s.Center),
		s.Gap(4),
		s.Padding(2, 4, 2, 2),
		s.Radius(10),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	sidebarRowActiveStyle = s.Of(
		s.Background(s.Palette.Accent.Alpha(0.14)),
		s.BorderColor(s.Palette.Accent.Alpha(0.32)),
		s.Hover(s.Background(s.Palette.Accent.Alpha(0.18))),
	)

	sidebarThumbBoxStyle = s.Of(
		s.Width(44),
		s.Height(44),
		s.NoShrink(true),
		s.Radius(8),
		s.Overflow(s.Clip),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border.Alpha(0.55)),
	)

	sidebarActiveBarStyle = s.Of(
		s.Width(3),
		s.Height(30),
		s.Radius(2),
		s.NoShrink(true),
		s.Background(s.Transparent),
	)

	sidebarPillBtnStyle = s.Of(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Justify(s.Start),
		s.Align(s.Center),
		s.Gap(8),
		s.Padding(8, 10),
		s.Radius(10),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
)

var sortOptions = []string{"name", "mtime", "size", "kind"}

func sortOptionLabel(value string) string {
	switch value {
	case "mtime":
		return "修改时间"
	case "size":
		return "大小"
	case "kind":
		return "类型"
	default:
		return "名称"
	}
}

func normalizeSortBy(v string) string {
	switch v {
	case "mtime", "size", "kind":
		return v
	default:
		return "name"
	}
}

func entrySymbolName(kind model.EntryKind) string {
	switch kind {
	case model.KindDir:
		return "folder.fill"
	case model.KindArchive:
		return "doc.zipper"
	case model.KindPDF:
		return "doc.richtext"
	case model.KindImage:
		return "photo"
	default:
		return "doc"
	}
}

func formatEntryModTime(unixSec int64) string {
	if unixSec <= 0 {
		return ""
	}
	return time.Unix(unixSec, 0).Format("2006/01/02 15:04")
}

func folderDisplayName(remotePath string) string {
	cleaned := model.CleanRemotePath(remotePath)
	base := path.Base(cleaned)
	if base == "/" || base == "." || base == "" {
		return "根目录"
	}
	return base
}

func isFolderPinned(pinned []model.PinnedFolder, serverID, remotePath string) bool {
	cleaned := model.CleanRemotePath(remotePath)
	for _, p := range pinned {
		if p.ServerID == serverID && model.CleanRemotePath(p.Path) == cleaned {
			return true
		}
	}
	return false
}

// openOrBrowseDir inspects dirPath once: if it contains direct images and zero subdirectories,
// it opens dirPath straight into the reader while keeping the sidebar on its parent directory;
// otherwise it updates the sidebar directory listing to browse into dirPath.
func openOrBrowseDir(tab *TabState, dirPath string) {
	if tab == nil {
		return
	}
	sid := tab.ServerID.Peek()
	if sid == "" {
		servers := tab.Win.App.Servers.Peek()
		if len(servers) > 0 {
			sid = servers[0].ID
		} else {
			sid = model.LocalServerID
		}
		tab.ServerID.Set(sid)
	}
	cleaned := model.CleanRemotePath(dirPath)

	gen := tab.dirGen.Add(1)
	tab.DirLoading.Set(true)
	tab.DirError.Set("")

	prefs := tab.Win.App.Prefs.Peek()
	sortBy := normalizeSortBy(prefs.SortBy)
	sortDesc := prefs.SortDesc

	go func() {
		resp, err := tab.Win.App.Svc.ListDirSorted(sid, cleaned, sortBy, sortDesc, false)
		if err != nil {
			tab.post(func() {
				if tab.dirGen.Load() != gen {
					return
				}
				tab.DirLoading.Set(false)
				tab.DirError.Set(err.Error())
			})
			return
		}

		hasDir := false
		hasImage := false
		for _, e := range resp.Entries {
			switch e.Kind {
			case model.KindDir:
				hasDir = true
			case model.KindImage:
				hasImage = true
			}
		}

		if hasImage && !hasDir {
			tab.post(func() {
				if tab.dirGen.Load() != gen {
					return
				}
				tab.DirLoading.Set(false)
				tab.OpenBook(resp.Path)
			})
			return
		}

		pp, _ := tab.Win.App.Svc.GetParentProgress(sid, cleaned)
		tab.post(func() {
			if tab.dirGen.Load() != gen {
				return
			}
			tab.DirLoading.Set(false)
			tab.resetThumbLoader()
			tab.DirPath.Set(resp.Path)
			tab.ParentPath.Set(resp.Parent)
			tab.Entries.Set(resp.Entries)
			tab.ParentProg.Set(pp)
			if sid == model.LocalServerID && resp.Path != "" {
				if tab.Win.App.Prefs.Peek().LastLocalDir != resp.Path {
					tab.Win.App.UpdatePrefs(func(p *model.UserPrefs) {
						p.LastLocalDir = resp.Path
					})
				}
			}
			if tab.Book.Peek() == nil {
				tab.Title.Set(folderDisplayName(resp.Path))
			}
		})
	}()
}

func (ws *WindowState) togglePinFolder(serverID, remotePath, name string) {
	if serverID == "" || remotePath == "" {
		return
	}
	cleaned := model.CleanRemotePath(remotePath)
	if name == "" {
		name = folderDisplayName(cleaned)
	}
	if ws.App.Svc.IsPinned(serverID, cleaned) {
		if _, err := ws.App.Svc.UnpinFolder(serverID, cleaned); err != nil {
			ws.ShowToast("取消固定失败: " + err.Error())
			return
		}
		ws.App.RefreshPinned()
		ws.ShowToast("已取消固定: " + name)
		return
	}
	if _, err := ws.App.Svc.PinFolder(serverID, cleaned, name); err != nil {
		ws.ShowToast("固定失败: " + err.Error())
		return
	}
	ws.App.RefreshPinned()
	ws.ShowToast("已固定文件夹: " + name)
}

func (ws *WindowState) unpinFolder(serverID, remotePath, name string) {
	if serverID == "" || remotePath == "" {
		return
	}
	cleaned := model.CleanRemotePath(remotePath)
	if name == "" {
		name = folderDisplayName(cleaned)
	}
	if _, err := ws.App.Svc.UnpinFolder(serverID, cleaned); err != nil {
		ws.ShowToast("取消固定失败: " + err.Error())
		return
	}
	ws.App.RefreshPinned()
	ws.ShowToast("已取消固定: " + name)
}

func (ws *WindowState) openEntryInNewWindow(serverID string, entry model.Entry) {
	if ws.App.OpenWindowFn == nil {
		return
	}
	if entry.Kind == model.KindDir {
		ws.App.OpenWindowFn(serverID, entry.Path, "")
		return
	}
	ws.App.OpenWindowFn(serverID, "", entry.Path)
}

func (ws *WindowState) openEntryInNewTab(serverID string, entry model.Entry) {
	if entry.Kind == model.KindDir {
		ws.NewTab(serverID, entry.Path, "")
		return
	}
	ws.NewTab(serverID, "", entry.Path)
}

type pathCrumb struct {
	label string
	path  string
}

func buildPathCrumbs(remotePath string) []pathCrumb {
	cleaned := model.CleanRemotePath(remotePath)
	crumbs := []pathCrumb{{label: "/", path: "/"}}
	if cleaned == "/" {
		return crumbs
	}
	parts := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
	cur := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur += "/" + part
		crumbs = append(crumbs, pathCrumb{label: part, path: cur})
	}
	return crumbs
}

// renderSidebar renders the docked left sidebar with Directory and Pinned Folders modes.
func (ws *WindowState) renderSidebar() {
	ui.Column().Style(sidebarRootStyle).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10)).Children(func() {
			ui.Segmented(ws.SidebarMode, "目录", "固定文件夹").FillEqually().Label("侧栏视图").Style(s.Width(s.Fill))
		})

		ui.Dynamic(func() {
			if ws.SidebarMode.Get() == 1 {
				ws.renderPinnedSidebar()
				return
			}
			tab := ws.ActiveTab()
			if tab == nil {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text("暂无活动标签页").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			ws.renderDirSidebar(tab)
		})
	})
}

func (ws *WindowState) renderDirSidebar(tab *TabState) {
	ui.Column().Style(sidebarHeaderWrapStyle).Children(func() {
		// Source & navigation row
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.SelectNamed(tab.ServerID, func() []string {
				srvs := ws.App.Servers.Get()
				ids := make([]string, 0, len(srvs)+1)
				ids = append(ids, model.LocalServerID)
				for _, srv := range srvs {
					ids = append(ids, srv.ID)
				}
				return ids
			}, func(id string) string {
				if id == model.LocalServerID {
					return "本地文件"
				}
				for _, srv := range ws.App.Servers.Get() {
					if srv.ID == id {
						if srv.Name != "" {
							return srv.Name
						}
						return srv.BaseURL
					}
				}
				if id == "" {
					return "选择来源"
				}
				return id
			}).OnChange(func() {
				sid := tab.ServerID.Peek()
				ws.App.UpdatePrefs(func(p *model.UserPrefs) {
					p.ActiveServerID = sid
				})
				tab.LoadDir(ws.DefaultDirForServer(sid), false)
			}).Label("选择漫画来源").Style(s.Grow(1), s.MinWidth(0))

			ui.ButtonBase().Label("打开本地文件夹").Tooltip("打开本地文件夹 (⌘O)").
				Style(sidebarIconBtnStyle).
				OnClick(ws.OpenLocalFolderDialog).
				Children(func() {
					sfsymbols.Symbol("folder.badge.plus").Size(13).Color(s.Palette.Text).Weight(sfsymbols.Medium)
				})

			ui.ButtonBase().Label("返回上级目录").Tooltip("返回上级目录").
				Disabled(func() bool { return tab.ParentPath.Get() == "" }).
				Style(sidebarIconBtnStyle).
				OnClick(func() {
					if parent := tab.ParentPath.Peek(); parent != "" {
						tab.LoadDir(parent, false)
					}
				}).
				Children(func() {
					sfsymbols.Symbol("chevron.left").Size(13).Color(s.Palette.Text).Weight(sfsymbols.Semibold)
				})

			ui.ButtonBase().Label("刷新目录").Tooltip("刷新当前目录").
				Style(sidebarIconBtnStyle).
				OnClick(func() {
					tab.LoadDir(tab.DirPath.Peek(), true)
				}).
				Children(func() {
					sfsymbols.Symbol("arrow.clockwise").Size(13).Color(s.Palette.Text).Weight(sfsymbols.Medium)
				})

			ui.ButtonBase().Label("固定或取消固定当前目录").
				Tooltip(func() string {
					if isFolderPinned(ws.App.Pinned.Get(), tab.ServerID.Get(), tab.DirPath.Get()) {
						return "取消固定当前目录"
					}
					return "固定当前目录"
				}).
				Style(sidebarIconBtnStyle).
				OnClick(func() {
					dir := tab.DirPath.Peek()
					ws.togglePinFolder(tab.ServerID.Peek(), dir, folderDisplayName(dir))
				}).
				Children(func() {
					ui.Dynamic(func() {
						pinned := isFolderPinned(ws.App.Pinned.Get(), tab.ServerID.Get(), tab.DirPath.Get())
						if pinned {
							sfsymbols.Symbol("pin.fill").Size(13).Color(s.Palette.Accent).Weight(sfsymbols.Semibold)
							return
						}
						sfsymbols.Symbol("pin").Size(13).Color(s.Palette.Text).Weight(sfsymbols.Medium)
					})
				})
		})

		// Filter input (kept outside list Dynamic so typing never loses focus)
		ui.TextInput(tab.FilterText).Search().Placeholder("筛选目录或文件…").Style(s.Width(s.Fill), s.NoShrink(true))

		// Multi-mode Directory Sort row (defaults to Name ascending)
		sortBySig := ui.NewSignal(normalizeSortBy(ws.App.Prefs.Peek().SortBy))
		ui.Watch(func() string {
			return normalizeSortBy(ws.App.Prefs.Get().SortBy)
		}, func(v, _ string) {
			sortBySig.Set(v)
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.Text("排序").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.SelectNamed(sortBySig, sortOptions, sortOptionLabel).
				Label("排序方式").
				OnChange(func() {
					chosen := normalizeSortBy(sortBySig.Peek())
					ws.App.UpdatePrefs(func(p *model.UserPrefs) {
						p.SortBy = chosen
					})
					tab.ReSortEntries()
				}).
				Style(s.Grow(1), s.MinWidth(0))

			ui.ButtonBase().Label("切换升序或降序").
				Tooltip(func() string {
					if ws.App.Prefs.Get().SortDesc {
						return "当前：降序（点击切换升序）"
					}
					return "当前：升序（点击切换降序）"
				}).
				Style(sidebarIconBtnStyle).
				OnClick(func() {
					ws.App.UpdatePrefs(func(p *model.UserPrefs) {
						p.SortDesc = !p.SortDesc
					})
					tab.ReSortEntries()
				}).
				Children(func() {
					ui.Dynamic(func() {
						if ws.App.Prefs.Get().SortDesc {
							sfsymbols.Symbol("arrow.down").Size(12).Color(s.Palette.Text).Weight(sfsymbols.Semibold)
							return
						}
						sfsymbols.Symbol("arrow.up").Size(12).Color(s.Palette.Text).Weight(sfsymbols.Semibold)
					})
				})
		})

		// Interactive clickable path breadcrumb bar
		ui.Row().Label("路径导航").Style(sidebarBreadcrumbWrapStyle).Children(func() {
			ui.Dynamic(func() {
				crumbs := buildPathCrumbs(tab.DirPath.Get())
				lastIdx := len(crumbs) - 1
				for i, cr := range crumbs {
					c := cr
					isLast := i == lastIdx
					if i > 0 {
						sfsymbols.Symbol("chevron.right").Size(9).Color(s.Palette.TextMuted).Weight(sfsymbols.Semibold)
					}
					label := c.label
					if c.path == "/" {
						label = "根目录"
					}
					ui.ButtonBase().
						Label(c.label).
						Tooltip("跳转到 " + c.path).
						Style(sidebarCrumbBtnStyle).
						OnClick(func() {
							tab.LoadDir(c.path, false)
						}).
						Children(func() {
							textCol := s.Palette.TextMuted
							weight := s.Regular
							if isLast {
								textCol = s.Palette.Text
								weight = s.Semibold
							}
							ui.Text(label).Style(
								s.FontSize(12.5),
								s.FontWeight(weight),
								s.TextColor(textCol),
								s.SingleLine(true),
							)
						})
				}
			})
		})

		// "Read current directory" button when current directory has BOTH subdirectories AND direct images
		ui.Dynamic(func() {
			entries := tab.Entries.Get()
			hasDir := false
			hasImage := false
			for _, e := range entries {
				switch e.Kind {
				case model.KindDir:
					hasDir = true
				case model.KindImage:
					hasImage = true
				}
				if hasDir && hasImage {
					break
				}
			}
			if !(hasDir && hasImage) {
				return
			}
			ui.ButtonBase().
				Style(sidebarPillBtnStyle).
				OnClick(func() {
					tab.OpenBook(tab.DirPath.Peek())
				}).
				Children(func() {
					sfsymbols.Symbol("photo").Size(13).Color(s.Palette.Accent).Weight(sfsymbols.Medium)
					ui.Text("阅读当前目录").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.SingleLine(true))
				})
		})
	})

	// Scrollable entry list (flush to sidebar right edge with right gutter on rows so scrollbar never overlaps)
	ui.ScrollView().
		Label("目录列表").
		ScrollbarInsets(s.Pad(2, 2, 2, 0)).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
		Children(func() {
			ui.Dynamic(func() {
				loading := tab.DirLoading.Get()
				dirErr := tab.DirError.Get()
				entries := tab.Entries.Get()
				query := strings.TrimSpace(strings.ToLower(tab.FilterText.Get()))

				if loading && len(entries) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Spinner()
						ui.Text("加载目录中…").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					return
				}

				if dirErr != "" {
					ui.Column().Style(s.Width(s.Fill), s.Padding(16, 10), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(dirErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.TextAlign(s.Center))
						ui.Button("重试").OnClick(func() {
							tab.LoadDir(tab.DirPath.Peek(), true)
						})
					})
					return
				}

				var filtered []model.Entry
				if query == "" {
					filtered = entries
				} else {
					filtered = make([]model.Entry, 0, len(entries))
					for _, e := range entries {
						if strings.Contains(strings.ToLower(e.Name), query) {
							filtered = append(filtered, e)
						}
					}
				}

				if len(filtered) == 0 {
					msg := "目录为空"
					if len(entries) > 0 {
						msg = "无匹配项"
					}
					ui.Column().Style(s.Width(s.Fill), s.Padding(28, 12), s.Align(s.Center)).Children(func() {
						ui.Text(msg).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					return
				}

				ui.Column().Style(sidebarListInnerStyle).Children(func() {
					for _, entry := range filtered {
						ws.renderDirEntryRow(tab, entry)
					}
				})
			})
		})
}

func (ws *WindowState) renderDirEntryRow(tab *TabState, entry model.Entry) {
	isActive := func() bool {
		b := tab.Book.Get()
		if b == nil {
			return false
		}
		if b.BookPath == entry.Path {
			return true
		}
		return entry.Kind == model.KindDir && strings.HasPrefix(b.BookPath, entry.Path+"/")
	}

	openEntry := func() {
		switch entry.Kind {
		case model.KindDir:
			openOrBrowseDir(tab, entry.Path)
		case model.KindArchive, model.KindPDF, model.KindImage:
			tab.OpenBook(entry.Path)
		}
	}

	iconName := entrySymbolName(entry.Kind)
	modText := formatEntryModTime(entry.ModTime)
	thumbSig := tab.GetEntryThumbSignal(entry)

	row := ui.Row().
		Style(sidebarRowWrapStyle, s.When(isActive, sidebarRowActiveStyle)).
		ContextMenu(func(m *ui.Menu) {
			sid := tab.ServerID.Peek()
			if entry.Kind != model.KindOther {
				m.Item("打开").OnClick(openEntry)
				if entry.Kind == model.KindDir {
					m.Item("进入目录").OnClick(func() {
						tab.LoadDir(entry.Path, false)
					})
				}
				m.Separator()
				m.Item("在新标签页打开").OnClick(func() {
					ws.openEntryInNewTab(sid, entry)
				})
				if ws.App.OpenWindowFn != nil {
					m.Item("在新窗口打开").OnClick(func() {
						ws.openEntryInNewWindow(sid, entry)
					})
				}
			}
			if entry.Kind == model.KindDir {
				m.Separator()
				label := "固定到侧栏"
				if ws.App.Svc.IsPinned(sid, entry.Path) {
					label = "取消固定"
				}
				m.Item(label).OnClick(func() {
					ws.togglePinFolder(sid, entry.Path, entry.Name)
				})
			}
		}).
		Children(func() {
			// Active selection indicator bar on the left
			ui.Box().Style(sidebarActiveBarStyle, s.When(isActive, s.Background(s.Palette.Accent)))

			ui.ButtonBase().
				Label(entry.Name).
				Tooltip(entry.Name).
				Disabled(entry.Kind == model.KindOther).
				Style(sidebarEntryBtnStyle).
				OnClick(openEntry).
				Children(func() {
					// Cover thumbnail (or subtle SF Symbol fallback while loading / empty)
					ui.Box().Style(sidebarThumbBoxStyle).Children(func() {
						ui.Dynamic(func() {
							if bm := thumbSig.Get(); bm != nil {
								ui.Image(bm).Fit(ui.Cover).Style(s.Width(44), s.Height(44))
								return
							}
							col := s.Palette.TextMuted
							if entry.Kind == model.KindDir {
								col = s.Palette.Accent
							}
							sfsymbols.Symbol(iconName).Size(18).Color(col).Weight(sfsymbols.Medium)
						})
					})

					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2), s.Justify(s.Center)).Children(func() {
						ui.Text(entry.Name).Style(
							s.Width(s.Fill),
							s.FontSize(13),
							s.SingleLine(true),
							s.TextColor(s.Palette.Text),
							s.When(isActive, s.TextColor(s.Palette.Accent), s.FontWeight(s.Semibold)),
						)
						if modText != "" {
							ui.Text(modText).Style(
								s.FontSize(11),
								s.FontFeatures("tnum"),
								s.SingleLine(true),
								s.TextColor(s.Palette.TextMuted),
							)
						}
					})
				})

			if entry.Kind == model.KindDir {
				ui.ButtonBase().
					Label("固定或取消固定文件夹").
					Tooltip(func() string {
						if isFolderPinned(ws.App.Pinned.Get(), tab.ServerID.Get(), entry.Path) {
							return "取消固定"
						}
						return "固定到侧栏"
					}).
					Style(sidebarInlineBtnStyle).
					OnClick(func() {
						ws.togglePinFolder(tab.ServerID.Peek(), entry.Path, entry.Name)
					}).
					Children(func() {
						ui.Dynamic(func() {
							pinned := isFolderPinned(ws.App.Pinned.Get(), tab.ServerID.Get(), entry.Path)
							if pinned {
								sfsymbols.Symbol("pin.fill").Size(11).Color(s.Palette.Accent).Weight(sfsymbols.Semibold)
								return
							}
							sfsymbols.Symbol("pin").Size(11).Color(s.Palette.TextMuted).Weight(sfsymbols.Regular)
						})
					})
			}
		})

	ui.Effect(func() {
		if isActive() {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})
}

func (ws *WindowState) renderPinnedSidebar() {
	ui.ScrollView().
		Label("固定文件夹列表").
		ScrollbarInsets(s.Pad(2, 2, 2, 0)).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).
		Children(func() {
			ui.Dynamic(func() {
				pinned := ws.App.Pinned.Get()
				if len(pinned) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(36, 16), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
						sfsymbols.Symbol("pin").Size(24).Color(s.Palette.TextMuted).Weight(sfsymbols.Light)
						ui.Text("暂无固定文件夹\n在目录中点击图钉或右键即可固定").Style(
							s.FontSize(12),
							s.TextColor(s.Palette.TextMuted),
							s.TextAlign(s.Center),
						)
					})
					return
				}

				ui.Column().Style(sidebarListInnerStyle).Children(func() {
					for _, pf := range pinned {
						ws.renderPinnedRow(pf)
					}
				})
			})
		})
}

func (ws *WindowState) renderPinnedRow(pf model.PinnedFolder) {
	name := pf.Name
	if name == "" {
		name = folderDisplayName(pf.Path)
	}

	openPinned := func() {
		tab := ws.PeekActiveTab()
		if tab == nil {
			ws.NewTab(pf.ServerID, pf.Path, "")
			ws.SidebarMode.Set(0)
			return
		}
		tab.ServerID.Set(pf.ServerID)
		ws.App.UpdatePrefs(func(p *model.UserPrefs) {
			p.ActiveServerID = pf.ServerID
		})
		ws.SidebarMode.Set(0)
		openOrBrowseDir(tab, pf.Path)
	}

	ui.Row().
		Style(sidebarRowWrapStyle).
		ContextMenu(func(m *ui.Menu) {
			m.Item("打开").OnClick(openPinned)
			m.Item("在新标签页打开").OnClick(func() {
				ws.NewTab(pf.ServerID, pf.Path, "")
			})
			if ws.App.OpenWindowFn != nil {
				m.Item("在新窗口打开").OnClick(func() {
					ws.App.OpenWindowFn(pf.ServerID, pf.Path, "")
				})
			}
			m.Separator()
			m.Item("取消固定").OnClick(func() {
				ws.unpinFolder(pf.ServerID, pf.Path, name)
			})
		}).
		Children(func() {
			ui.ButtonBase().
				Label(name).
				Tooltip(pf.Path).
				Style(sidebarEntryBtnStyle).
				OnClick(openPinned).
				Children(func() {
					sfsymbols.Symbol("pin.fill").Size(13).Color(s.Palette.Accent).Weight(sfsymbols.Semibold)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Text(name).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.SingleLine(true))
						ui.Text(pf.Path).TruncateMiddle().Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
				})

			ui.ButtonBase().
				Label("取消固定").
				Tooltip("取消固定").
				Style(sidebarInlineBtnStyle).
				OnClick(func() {
					ws.unpinFolder(pf.ServerID, pf.Path, name)
				}).
				Children(func() {
					sfsymbols.Symbol("xmark").Size(11).Color(s.Palette.TextMuted).Weight(sfsymbols.Semibold)
				})
		})
}
